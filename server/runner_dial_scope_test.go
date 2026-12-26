package server

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// runner_admin by scope and the host_set condition
// (docs/superpowers/specs/2026-12-21-runner-admin-scope-and-host-conditions-design.md,
// R1, R3-R7, R9-R11): a dial record is reached through the binding of the key
// it dials, a conditioned holder only for candidates its condition admits, and
// a single server dial-runner needs runner_admin global and unconditioned.

// dialAdmin is a task principal holding runner_admin with scope.
func dialAdmin(t *testing.T, h *TaskHandler, scope authority.Scope) *fakeConn {
	t.Helper()
	id := h.Tasks.Create("r", "dialer", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil,
		authority.Grant{Caps: protocol.Capability_RunnerAdmin, Scope: scope}, "")
	conn := keyVerbConn(h)
	h.recordIdentity(conn.ConnectionID(), h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, id), [32]byte{}))
	return conn
}

// hostScope is runner_admin global, conditioned by a host_set.
func hostScope(t *testing.T, spans []authority.PortSpan, entries ...string) authority.Scope {
	t.Helper()
	c, err := authority.NewCondition(protocol.ConditionKind_HostSet, nil, spans, entries)
	if err != nil {
		t.Fatal(err)
	}
	return authority.Scope{Base: protocol.ScopeBase_Global, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_RunnerAdmin, Base: protocol.ScopeBase_Global, Cond: c}}}
}

// boundKey enrolls a fresh key bound to bound (none = unbound) as the operator.
func boundKey(t *testing.T, f *keyVerbFixture, bound ...protocol.TaskID) string {
	t.Helper()
	k, _, _ := ed25519.GenerateKey(nil)
	if st := f.enrollBound(t, keyVerbConn(f.h), k, "", bound...); st != protocol.RunnerKeyStatus_Ok {
		t.Fatalf("enroll: %v", st)
	}
	return hex.EncodeToString(k)
}

func TestDialAddScopedToBoundKey(t *testing.T) {
	f := newDialVerbFixture(t)
	T, U := boundTarget(t, f.h), boundTarget(t, f.h)
	keyT, keyU, unbound := boundKey(t, f, T), boundKey(t, f, U), boundKey(t, f)
	scoped := dialAdmin(t, f.h, idsScope(T))
	if st, _ := dialAdd(t, f, scoped, keyT, "", "ws:127.0.0.1:9401-*"); st != protocol.RunnerDialStatus_Ok {
		t.Fatalf("a key bound to T: %v", st)
	}
	for name, key := range map[string]string{"bound to U": keyU, "unbound": unbound} {
		if st, _ := dialAdd(t, f, scoped, key, "", "ws:127.0.0.1:9402-*"); st != protocol.RunnerDialStatus_KeyNotFound {
			t.Errorf("a key %s: %v, want key_not_found", name, st)
		}
	}
	if n := len(f.h.RunnerDials.List()); n != 1 {
		t.Fatalf("%d records stored, want 1", n)
	}
	global := dialAdmin(t, f.h, authority.Scope{Base: protocol.ScopeBase_Global})
	if st, _ := dialAdd(t, f, global, unbound, "", "ws:127.0.0.1:9403-*"); st != protocol.RunnerDialStatus_Ok {
		t.Fatalf("global on an unbound key: %v", st)
	}
}

func TestDialAddViaNeedsRelayInReach(t *testing.T) {
	f := newDialVerbFixture(t)
	T, U := boundTarget(t, f.h), boundTarget(t, f.h)
	keyT, keyU := boundKey(t, f, T), boundKey(t, f, U)
	_, relay := dialAdd(t, f, keyVerbConn(f.h), keyU, "relay", "ws:127.0.0.1:9411-*")
	scoped := dialAdmin(t, f.h, idsScope(T))
	if st, _ := dialAddVia(t, f, scoped, keyT, "", relay, "ws:127.0.0.1:9412-*"); st != protocol.RunnerDialStatus_ViaRecordNotFound {
		t.Fatalf("through a relay out of reach: %v, want via_record_not_found", st)
	}
	_, own := dialAdd(t, f, scoped, keyT, "own", "ws:127.0.0.1:9413-*")
	keyT2 := boundKey(t, f, T)
	if st, _ := dialAddVia(t, f, scoped, keyT2, "", own, "ws:127.0.0.1:9414-*"); st != protocol.RunnerDialStatus_Ok {
		t.Fatalf("through its own relay: %v", st)
	}
}

func TestDialAddUnderHostCondition(t *testing.T) {
	f := newDialVerbFixture(t)
	key := boundKey(t, f)
	c := dialAdmin(t, f.h, hostScope(t, []authority.PortSpan{{Lo: 8540, Hi: 8541}}, ".example.com"))
	for _, ok := range []string{"ws:vm1.example.com:8540-*", "ws:VM2.Example.COM.:8541-*"} {
		if st, _ := dialAdd(t, f, c, key, "", ok); st != protocol.RunnerDialStatus_Ok {
			t.Errorf("%s: %v", ok, st)
		}
	}
	before := len(f.h.RunnerDials.List())
	for _, out := range []string{"ws:vm1.other.com:8540-*", "ws:vm1.example.com:22-*", "ws:127.0.0.1:8540-*",
		"ws:vm1.example.com:8540-*,ws:10.0.0.1:8540-*"} {
		if st, _ := dialAdd(t, f, c, key, "", strings.Split(out, ",")...); st != protocol.RunnerDialStatus_OutsideCondition {
			t.Errorf("%s: %v, want outside_condition", out, st)
		}
	}
	_, relay := dialAdd(t, f, keyVerbConn(f.h), key, "relay", "ws:127.0.0.1:9421-*")
	if st, _ := dialAddVia(t, f, c, key, "", relay, "ws:127.0.0.1:9422-*"); st != protocol.RunnerDialStatus_OutsideCondition {
		t.Errorf("a relayed record under a condition: %v, want outside_condition", st)
	}
	if n := len(f.h.RunnerDials.List()); n != before+1 {
		t.Fatalf("%d records, want %d (only the operator's relay added)", n, before+1)
	}
}

// Address entries (R13, R14): an address or range admits addresses inside it
// and no name; a name entry admits no address (TestDialAddUnderHostCondition).
// A relayed record stays outside the condition for add, ls and rm alike (R10),
// even when its addresses are inside.
func TestDialAddAddressUnderHostCondition(t *testing.T) {
	f := newDialVerbFixture(t)
	key := boundKey(t, f)
	c := dialAdmin(t, f.h, hostScope(t, []authority.PortSpan{{Lo: 8540, Hi: 8541}}, "10.0.0.0/24", "127.0.0.1"))
	for _, ok := range []string{"ws:10.0.0.7:8540-*", "ws:127.0.0.1:8541-*"} {
		if st, _ := dialAdd(t, f, c, key, "", ok); st != protocol.RunnerDialStatus_Ok {
			t.Errorf("%s: %v", ok, st)
		}
	}
	for _, out := range []string{"ws:10.0.1.7:8540-*", "ws:10.0.0.7:22-*", "ws:localhost:8540-*", "ws:127.0.0.2:8540-*"} {
		if st, _ := dialAdd(t, f, c, key, "", out); st != protocol.RunnerDialStatus_OutsideCondition {
			t.Errorf("%s: %v, want outside_condition", out, st)
		}
	}
	op := keyVerbConn(f.h)
	_, relay := dialAdd(t, f, op, key, "relay", "ws:10.0.0.20:8540-*")
	if st, _ := dialAddVia(t, f, c, key, "", relay, "ws:10.0.0.21:8540-*"); st != protocol.RunnerDialStatus_OutsideCondition {
		t.Errorf("a relayed record under a condition: %v, want outside_condition", st)
	}
	_, relayed := dialAddVia(t, f, op, key, "relayed", relay, "ws:10.0.0.22:8540-*")
	rows := map[uint32]bool{}
	for _, r := range dialList(t, f, c) {
		rows[r.Id] = true
	}
	if !rows[relay] || rows[relayed] {
		t.Errorf("conditioned list = %v, want the relay %d and not the relayed %d", rows, relay, relayed)
	}
	if st := dialRemove(t, f, c, relayed); st != protocol.RunnerDialStatus_NotFound {
		t.Errorf("remove a relayed record under a condition: %v, want not_found", st)
	}
}

func TestDialAddURLUnderCondition(t *testing.T) {
	f := newDialVerbFixture(t)
	f.h.DialLegs = func(string) bool { return true }
	key := boundKey(t, f)
	c := dialAdmin(t, f.h, hostScope(t, []authority.PortSpan{{Lo: 8540, Hi: 8541}}, ".example.com"))
	if st, _ := dialAdd(t, f, c, key, "", "wss://vm1.example.com/h"); st != protocol.RunnerDialStatus_OutsideCondition {
		t.Errorf("443 outside the spans: %v", st)
	}
	open := dialAdmin(t, f.h, hostScope(t, []authority.PortSpan{{Lo: 443, Hi: 443}}, ".example.com"))
	if st, _ := dialAdd(t, f, open, key, "", "wss://vm1.example.com/h"); st != protocol.RunnerDialStatus_Ok {
		t.Errorf("443 inside the spans: %v", st)
	}
}

func TestDialListOnlyReachable(t *testing.T) {
	f := newDialVerbFixture(t)
	T := boundTarget(t, f.h)
	keyT, unbound := boundKey(t, f, T), boundKey(t, f)
	op := keyVerbConn(f.h)
	_, mine := dialAdd(t, f, op, keyT, "mine", "ws:vm1.example.com:8540-*")
	_, theirs := dialAdd(t, f, op, unbound, "theirs", "ws:127.0.0.1:9431-*")
	ids := func(rows []protocol.RunnerDialRow) map[uint32]bool {
		out := map[uint32]bool{}
		for _, r := range rows {
			out[r.Id] = true
		}
		return out
	}
	if got := ids(dialList(t, f, dialAdmin(t, f.h, idsScope(T)))); !got[mine] || got[theirs] {
		t.Errorf("scoped list = %v, want only %d", got, mine)
	}
	cond := dialAdmin(t, f.h, hostScope(t, nil, ".example.com"))
	if got := ids(dialList(t, f, cond)); !got[mine] || got[theirs] {
		t.Errorf("conditioned list = %v, want only %d", got, mine)
	}
	if got := ids(dialList(t, f, op)); !got[mine] || !got[theirs] {
		t.Errorf("operator list = %v, want both", got)
	}
}

func TestDialRemoveOutOfReachIsNotFound(t *testing.T) {
	f := newDialVerbFixture(t)
	T := boundTarget(t, f.h)
	unbound := boundKey(t, f)
	_, theirs := dialAdd(t, f, keyVerbConn(f.h), unbound, "theirs", "ws:127.0.0.1:9441-*")
	if st := dialRemove(t, f, dialAdmin(t, f.h, idsScope(T)), theirs); st != protocol.RunnerDialStatus_NotFound {
		t.Fatalf("remove out of reach: %v, want not_found", st)
	}
	if _, ok := f.h.RunnerDials.Get(theirs); !ok {
		t.Fatal("the record was removed")
	}
	if st := dialRemove(t, f, dialAdmin(t, f.h, authority.Scope{Base: protocol.ScopeBase_Global}), theirs); st != protocol.RunnerDialStatus_Ok {
		t.Fatalf("remove by a global holder: %v", st)
	}
}

// dialRunnerAnswer is what a single server dial-runner answers conn: the
// response kind, and the dial status when it is a dial_runner answer.
func dialRunnerAnswer(t *testing.T, f *keyVerbFixture, conn *fakeConn) (protocol.TaskControlKind, protocol.DialRunnerStatus) {
	t.Helper()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_DialRunner, RequestId: 9}}
	req.SetDialRunner(protocol.DialRunnerRequest{})
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	resp := lastTaskControlResponse(t, conn)
	if d := resp.DialRunner(); d != nil {
		return resp.Kind, d.Status
	}
	return resp.Kind, 0
}

// A holder of runner_admin that is not global, or carries a condition, is
// told the reach it lacks (outside_reach), not that it lacks the bit: a
// permission_denied would tell it to ask for runner_admin, which it holds,
// and would record a caps request for it (R9).
func TestDialRunnerRefusedToConditionedGlobal(t *testing.T) {
	f := newDialVerbFixture(t)
	if k, st := dialRunnerAnswer(t, f, dialAdmin(t, f.h, hostScope(t, nil, ".example.com"))); k != protocol.TaskControlKind_DialRunner || st != protocol.DialRunnerStatus_OutsideReach {
		t.Fatalf("a conditioned global holder: %v %v, want dial_runner outside_reach", k, st)
	}
	if k, st := dialRunnerAnswer(t, f, dialAdmin(t, f.h, authority.Scope{Base: protocol.ScopeBase_Global})); k != protocol.TaskControlKind_DialRunner || st == protocol.DialRunnerStatus_OutsideReach {
		t.Fatalf("an unconditioned global holder: %v %v, want a dial attempted", k, st)
	}
}

func TestDialRunnerRefusedToScoped(t *testing.T) {
	f := newDialVerbFixture(t)
	if k, st := dialRunnerAnswer(t, f, dialAdmin(t, f.h, idsScope(boundTarget(t, f.h)))); k != protocol.TaskControlKind_DialRunner || st != protocol.DialRunnerStatus_OutsideReach {
		t.Fatalf("a scoped holder: %v %v, want dial_runner outside_reach", k, st)
	}
}
