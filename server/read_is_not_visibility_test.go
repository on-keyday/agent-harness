package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/topics"
)

// Seeing a task (a visibility rank, a view-only id, an id another bit's grant
// names) is not a grant to read what is kept about it. Two reads once followed
// the visible set and nothing else:
//
//   - `exec ls` returned another task's argv — a value passed on the command
//     line, a token among them — to a caller that held no exec bit;
//   - the notifications topic delivered every task's `notify` text to any
//     caller whose visibility rank was global.
//
// Issue reading (issue_reach_scope_test.go) and schedule reading
// (schedule_reach_visibility_test.go) are pinned the same way.

// What makes a task visible without granting anything on it.
func visibilityOnlyScopes(other string) map[string]struct {
	caps  protocol.Capability
	scope authority.Scope
} {
	type g = struct {
		caps  protocol.Capability
		scope authority.Scope
	}
	return map[string]g{
		"global visibility rank": {protocol.Capability_BoardSend, authority.Scope{Base: protocol.ScopeBase_Subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_Global}},
		"view-only id":           {protocol.Capability_BoardSend, authority.Scope{Base: protocol.ScopeBase_Subtree, VisIDs: []string{other}}},
		"board_peer override id": {protocol.Capability_BoardPeer, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
			{Caps: protocol.Capability_BoardPeer, Base: protocol.ScopeBase_Subtree, IDs: []string{other}}}}},
		"exec_view only, global rank": {protocol.Capability_ExecView, authority.Scope{Base: protocol.ScopeBase_Subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_Global}},
	}
}

func execArgv(rows []protocol.ExecRunInfo) string {
	argv := ""
	for _, r := range rows {
		for _, a := range r.Argv.Argv {
			argv += string(a.Arg) + " "
		}
	}
	return argv
}

func TestExecLsIsNotOpenedByVisibility(t *testing.T) {
	e := newSchedEnv(t)
	other := e.terminal(t, protocol.RunMode_Background, "") // in no caller's subtree
	run := &execRun{taskIDHex: other, argv: []string{"deploy", "--token=SECRET"}}
	e.h.execs().add(run)

	for name, c := range visibilityOnlyScopes(other) {
		t.Run(name, func(t *testing.T) {
			conn, _ := e.agent(t, authority.Grant{Caps: c.caps, Scope: c.scope})
			p := pOf(e.h, e.connIDOf(conn))
			if v := p.Visibility(); !v.Has(other) {
				t.Fatalf("test setup: the task is not visible to the caller")
			}
			if rows := e.h.visibleExecRuns(p, protocol.TaskID{}); len(rows) != 0 {
				t.Errorf("exec ls returned %d row(s), argv %q, to a caller holding no exec_run / exec_tap: seeing the task is not a grant to read what it runs", len(rows), execArgv(rows))
			}
			if e.h.execVisibleTo(p, run) {
				t.Errorf("execs.status would tell this caller about the exec")
			}
		})
	}
}

// Control for the above: the same task named in exec_run's or exec_tap's own
// scope lists it, so the refusals are about which grant names the task.
func TestExecLsIsOpenedByExecRunOrExecTapScope(t *testing.T) {
	e := newSchedEnv(t)
	other := e.terminal(t, protocol.RunMode_Background, "")
	e.h.execs().add(&execRun{taskIDHex: other, argv: []string{"deploy", "--token=SECRET"}})

	for _, bit := range []protocol.Capability{protocol.Capability_ExecRun, protocol.Capability_ExecTap} {
		t.Run(bit.String(), func(t *testing.T) {
			conn, _ := e.agent(t, authority.Grant{Caps: bit, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
				{Caps: bit, Base: protocol.ScopeBase_Subtree, IDs: []string{other}}}}})
			rows := e.h.visibleExecRuns(pOf(e.h, e.connIDOf(conn)), protocol.TaskID{})
			if len(rows) != 1 || execArgv(rows) != "deploy --token=SECRET " {
				t.Errorf("rows = %d, argv %q; want the one exec in %v's scope", len(rows), execArgv(rows), bit)
			}
		})
	}
}

// The notifications topic is read through board_observe (the bit that reads
// another task's direct messages and the operator's chat), not through a
// visibility rank. The operator holds every bit.
func TestNotificationsJoinNeedsBoardObserveNotVisibility(t *testing.T) {
	s := New(Config{})
	h := s.taskHandler
	global := authority.Scope{Base: protocol.ScopeBase_Subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_Global}
	subtree := authority.Scope{Base: protocol.ScopeBase_Subtree}

	join := func(t *testing.T, label string, g authority.Grant) bool {
		t.Helper()
		id := h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.ClientKind_Agent, protocol.TaskID{}, "",
			protocol.RunnerSelector{}, nil, g, "claude")
		cid := tcid(label)
		recordTask(t, h, cid, id)
		return s.authorizeJoin(h.identityOf(cid), topics.Notifications()).Allow
	}

	if join(t, "rank", authority.Grant{Caps: protocol.Capability_BoardSend, Scope: global}) {
		t.Error("a global visibility rank joined notifications without board_observe")
	}
	if join(t, "nothing", authority.Grant{Caps: protocol.Capability_BoardSend, Scope: subtree}) {
		t.Error("a task holding neither joined notifications")
	}
	if !join(t, "observe", authority.Grant{Caps: protocol.Capability_BoardObserve, Scope: subtree}) {
		t.Error("board_observe did not join notifications")
	}
	if !join(t, "observe-global", authority.Grant{Caps: protocol.Capability_BoardObserve, Scope: global}) {
		t.Error("board_observe with a global rank did not join notifications")
	}
	op := tcid("operator")
	recordOperator(h, op)
	if !s.authorizeJoin(h.identityOf(op), topics.Notifications()).Allow {
		t.Error("the operator did not join notifications")
	}
}
