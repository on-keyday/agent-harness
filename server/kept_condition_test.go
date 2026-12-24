package server

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func portScope(t *testing.T, lo, hi uint16) authority.Scope {
	t.Helper()
	c, err := authority.NewCondition(protocol.ConditionKind_PortRange, nil, []authority.PortSpan{{Lo: lo, Hi: hi}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: protocol.Capability_ForwardLocal, Base: protocol.ScopeBase_Subtree, Cond: c}}}
}

// keptConditionEnv is a caller holding resume alone and its child, which holds
// forward_local under ports:20-30.
func keptConditionEnv(t *testing.T) (h *TaskHandler, caller *fakeConn, op *fakeConn, child string) {
	t.Helper()
	h = newTestHandler(t)
	p := h.Tasks.Create("/r", "p", protocol.TaskKind_Oneshot, protocol.ClientKind_Agent, protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Resume}, "")
	child = h.Tasks.Create("/r", "c", protocol.TaskKind_Oneshot, protocol.ClientKind_Agent, hexToTaskID(t, p), "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_ForwardLocal, Scope: portScope(t, 20, 30)}, "claude")
	return h, taskCaller(t, h, p, protocol.Capability_None), gcOpConn(h, 9790), child
}

func TestSetCapsAgainstTheKeptCondition(t *testing.T) {
	h, caller, op, child := keptConditionEnv(t)
	send := func(conn *fakeConn, s authority.Scope) protocol.SetCapsResponse {
		t.Helper()
		conds := s.ConditionsToWire()
		req := protocol.SetCapsRequest{TaskId: hexToTaskID(t, child)}
		req.SetScopePresent(true)
		req.Scope = s.ToWire()
		req.SetOverrides(s.OverridesToWire())
		var out protocol.SetCapsResponse
		h.applySetCaps(conn, conn.ConnectionID(), pOf(h, conn.ConnectionID()), &req, protocol.GrantConditions{ConditionsLen: uint8(len(conds)), Conditions: conds}, 0,
			func(st protocol.SetCapsStatus, _ []string, _ uint32, msg string) {
				out.Status = st
				out.SetMessage([]byte(msg))
			}, nil)
		return out
	}
	ports := func() string {
		e, _ := h.Tasks.Get(child)
		if c := e.Scope.CondFor(protocol.Capability_ForwardLocal); c != nil {
			return c.Label()
		}
		return ""
	}
	for name, s := range map[string]authority.Scope{"dropped": authority.DefaultScope(), "wider": portScope(t, 1, 65535)} {
		r := send(caller, s)
		if r.Status != protocol.SetCapsStatus_InvalidScope || !strings.Contains(string(r.Message), "forward_local ports:20-30") {
			t.Errorf("%s: %v (%s), want a refusal naming the condition", name, r.Status, r.Message)
		}
		if ports() != "ports:20-30" {
			t.Fatalf("%s: a refused write left %q", name, ports())
		}
	}
	if r := send(caller, portScope(t, 20, 30)); r.Status != protocol.SetCapsStatus_Ok || len(r.Message) != 0 {
		t.Errorf("the same condition: %v (%s)", r.Status, r.Message)
	}
	if r := send(caller, portScope(t, 22, 22)); r.Status != protocol.SetCapsStatus_Ok || ports() != "ports:22" ||
		!strings.Contains(string(r.Message), "forward_local ports:20-30 → ports:22") {
		t.Errorf("narrowed: %v (%s), stored %s", r.Status, r.Message, ports())
	}
	// The operator widens, narrows and drops freely and is told nothing.
	for _, s := range []authority.Scope{portScope(t, 1, 100), portScope(t, 22, 22), authority.DefaultScope()} {
		if r := send(op, s); r.Status != protocol.SetCapsStatus_Ok || len(r.Message) != 0 {
			t.Errorf("operator: %v (%s)", r.Status, r.Message)
		}
	}
	if ports() != "" {
		t.Errorf("the operator's drop left %s", ports())
	}
}

func TestResumeAgainstTheKeptCondition(t *testing.T) {
	for _, c := range []struct {
		name    string
		scope   authority.Scope
		op      bool
		status  protocol.OpenInteractiveStatus
		message string
	}{
		{"dropped", authority.DefaultScope(), false, protocol.OpenInteractiveStatus_ScopeNotPermitted, "forward_local ports:20-30 → (none)"},
		{"narrowed", portScope(t, 22, 22), false, protocol.OpenInteractiveStatus_Ok, "forward_local ports:20-30 → ports:22"},
		{"same", portScope(t, 20, 30), false, protocol.OpenInteractiveStatus_Ok, ""},
		{"operator drops", authority.DefaultScope(), true, protocol.OpenInteractiveStatus_Ok, ""},
	} {
		for mode, oi := range map[string]*protocol.OpenInteractiveRequest{"background": bgOpen("claude"), "foreground": detachedOpen(0, 0)} {
			t.Run(c.name+"/"+mode, func(t *testing.T) {
				h, conn, op, child := keptConditionEnv(t)
				if c.op {
					conn = op
				}
				h.Tasks.Cancel(child, protocol.EndReason_Cancelled, protocol.TaskID{})
				prompt := "p"
				if mode == "foreground" {
					prompt = "" // the fixture runner takes no prompt stream
					openRunner(t, h)
				}
				oi.ResumeTaskId = hexToTaskID(t, child)
				oi.SetScopePresent(true)
				oi.Scope = c.scope.ToWire()
				oi.SetOverrides(c.scope.OverridesToWire())
				conds := c.scope.ConditionsToWire()
				p := pOf(h, conn.ConnectionID())
				r, _ := h.handleOpenInteractiveWith(p, p.Held(), conn, oi, protocol.ClientKind_Agent, prompt,
					protocol.GrantConditions{ConditionsLen: uint8(len(conds)), Conditions: conds})
				if r.Status != c.status || !strings.Contains(string(r.ErrorMsg), c.message) || (c.message == "") != (len(r.ErrorMsg) == 0) {
					t.Errorf("%v (%s), want %v with %q", r.Status, r.ErrorMsg, c.status, c.message)
				}
			})
		}
	}
}

// A cascade's narrowings reach the caller's answer, merged; the operator's
// carries none, and a wide one gives way to a count.
func TestSetCapsCascadeWarnsOfTheKeptCondition(t *testing.T) {
	h, caller, op, child := keptConditionEnv(t)
	for i := 0; i < 2; i++ {
		h.Tasks.Create("/r", "g", protocol.TaskKind_Oneshot, protocol.ClientKind_Agent, hexToTaskID(t, child), "",
			protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_ForwardLocal, Scope: portScope(t, 20, 25)}, "claude")
	}
	send := func(conn *fakeConn, port uint16) string {
		t.Helper()
		s := portScope(t, port, 22)
		conds := s.ConditionsToWire()
		req := protocol.SetCapsRequest{TaskId: hexToTaskID(t, child)}
		req.SetScopePresent(true)
		req.SetCascade(true)
		req.Scope = s.ToWire()
		req.SetOverrides(s.OverridesToWire())
		var got string
		h.applySetCaps(conn, conn.ConnectionID(), pOf(h, conn.ConnectionID()), &req, protocol.GrantConditions{ConditionsLen: uint8(len(conds)), Conditions: conds}, 0,
			func(st protocol.SetCapsStatus, affected []string, _ uint32, msg string) {
				if st != protocol.SetCapsStatus_Ok || len(affected) != 3 {
					t.Fatalf("%v, %d affected (%s)", st, len(affected), msg)
				}
				got = msg
			}, nil)
		return got
	}
	if got := send(caller, 21); !strings.Contains(got, "ports:20-30 → ports:21-22") || !strings.Contains(got, "ports:20-25 → ports:21-22 (on 2 tasks)") {
		t.Errorf("task: %q", got)
	}
	if got := send(op, 22); got != "" {
		t.Errorf("operator: %q", got)
	}
	changes := []authority.ConditionChange{{Caps: protocol.Capability_ForwardLocal}}
	if w := setCapsWarning(changes, 60); !strings.Contains(w, "1 condition change(s)") || len(w) > 100 {
		t.Errorf("wide: %q", w)
	}
}
