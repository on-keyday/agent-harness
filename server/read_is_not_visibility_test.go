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

// The notifications topic is read through notify_view, not through a
// visibility rank and not through board_observe (another power: the board) or
// notify (sending). The operator holds every bit. What a joined reader is then
// sent is notify_view_test.go's.
func TestNotificationsJoinNeedsNotifyViewNotVisibilityOrBoardObserve(t *testing.T) {
	s := New(Config{})
	h := s.taskHandler
	global := authority.Scope{Base: protocol.ScopeBase_Subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_Global}
	subtree := authority.Scope{Base: protocol.ScopeBase_Subtree}

	join := func(t *testing.T, label string, g authority.Grant) bool {
		t.Helper()
		id := h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
			protocol.RunnerSelector{}, nil, g, "claude")
		cid := tcid(label)
		recordTask(t, h, cid, id)
		return s.authorizeJoin(h.identityOf(cid), topics.Notifications()).Allow
	}

	if join(t, "rank", authority.Grant{Caps: protocol.Capability_BoardSend, Scope: global}) {
		t.Error("a global visibility rank joined notifications without notify_view")
	}
	if join(t, "nothing", authority.Grant{Caps: protocol.Capability_BoardSend, Scope: subtree}) {
		t.Error("a task holding neither joined notifications")
	}
	if join(t, "observe-global", authority.Grant{Caps: protocol.Capability_BoardObserve, Scope: global}) {
		t.Error("board_observe joined notifications without notify_view")
	}
	if join(t, "every-other-bit", authority.Grant{Caps: protocol.Capability_All &^ protocol.Capability_NotifyView, Scope: authority.Scope{Base: protocol.ScopeBase_Global}}) {
		t.Error("every bit but notify_view joined notifications")
	}
	if !join(t, "view", authority.Grant{Caps: protocol.Capability_NotifyView, Scope: subtree}) {
		t.Error("notify_view did not join notifications")
	}
	op := tcid("operator")
	recordOperator(h, op)
	if !s.authorizeJoin(h.identityOf(op), topics.Notifications()).Allow {
		t.Error("the operator did not join notifications")
	}
}

// A forward row names where the forward goes (target host and port), who
// opened it and how much crossed it; seeing the task is not a grant to read
// that. `forward ls` is read through the scope of the bit that holds the
// forward (forward_local / forward_remote / forward_link, by its direction —
// the bit `forward kill` needs) or of forward_tap.
func forwardRows(e *schedEnv, conn *fakeConn) []protocol.PortForwardInfo {
	return e.h.visiblePortForwards(pOf(e.h, e.connIDOf(conn)), protocol.TaskID{})
}

func TestForwardLsIsNotOpenedByVisibility(t *testing.T) {
	e := newSchedEnv(t)
	other := e.running(t, protocol.RunMode_Background, "") // a forward of an ended task is reaped by the listing
	pf := &portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: other,
		bindAddr: "127.0.0.1", bindPort: 8080, targetHost: "internal-db", targetPort: 5432}
	e.h.pforwards().add(pf)

	for name, c := range visibilityOnlyScopes(other) {
		t.Run(name, func(t *testing.T) {
			conn, _ := e.agent(t, authority.Grant{Caps: c.caps, Scope: c.scope})
			if !pOf(e.h, e.connIDOf(conn)).Visibility().Has(other) {
				t.Fatalf("test setup: the task is not visible to the caller")
			}
			if rows := forwardRows(e, conn); len(rows) != 0 {
				t.Errorf("forward ls returned %d row(s) (target %q) to a caller holding no forward bit over the task", len(rows), rows[0].TargetHost)
			}
			if e.h.forwardVisibleTo(pOf(e.h, e.connIDOf(conn)), pf) {
				t.Errorf("forwards.status would tell this caller about the forward")
			}
		})
	}
}

// Control: the bit of the forward's direction, or forward_tap, with the task in
// its scope, lists it; the bit of another direction does not.
func TestForwardLsIsOpenedByTheDirectionsBitOrTap(t *testing.T) {
	e := newSchedEnv(t)
	other := e.running(t, protocol.RunMode_Background, "") // a forward of an ended task is reaped by the listing
	e.h.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: other,
		bindAddr: "127.0.0.1", bindPort: 8080, targetHost: "internal-db", targetPort: 5432})

	over := func(bit protocol.Capability) authority.Scope {
		return authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
			{Caps: bit, Base: protocol.ScopeBase_Subtree, IDs: []string{other}}}}
	}
	for _, c := range []struct {
		bit  protocol.Capability
		want int
	}{
		{protocol.Capability_ForwardLocal, 1},
		{protocol.Capability_ForwardTap, 1},
		{protocol.Capability_ForwardRemote, 0}, // not this forward's direction
		{protocol.Capability_ForwardLink, 0},
	} {
		t.Run(c.bit.String(), func(t *testing.T) {
			conn, _ := e.agent(t, authority.Grant{Caps: c.bit, Scope: over(c.bit)})
			if rows := forwardRows(e, conn); len(rows) != c.want {
				t.Errorf("rows = %d, want %d", len(rows), c.want)
			}
		})
	}
}

// The other direction (operator, 2026-12-25): a task inside the bit's scope
// that the caller does not SEE is tapped, and its forward stopped, all the same.
func TestTapsAndForwardKillDoNotAskVisibility(t *testing.T) {
	e := newSchedEnv(t)
	stranger := e.running(t, protocol.RunMode_Background, "")
	bits := protocol.Capability_ForwardTap | protocol.Capability_ExecTap | protocol.Capability_ForwardLocal
	for _, vis := range []protocol.ScopeBase{protocol.ScopeBase_None, protocol.ScopeBase_Global} {
		t.Run("visibility "+vis.String(), func(t *testing.T) {
			agent, id := e.agent(t, authority.Grant{Caps: bits, Scope: authority.Scope{Base: protocol.ScopeBase_None}})
			// In range as its child, not as an ids: entry: an id a grant names
			// is in the visible set whatever the rank.
			other := e.running(t, protocol.RunMode_Background, id)
			setScope(t, e.h, id, authority.Scope{Base: protocol.ScopeBase_None, VisBase: vis, VisBasePresent: true,
				Overrides: []authority.ScopeOverride{{Caps: bits, Base: protocol.ScopeBase_Subtree}}})
			p := pOf(e.h, e.connIDOf(agent))
			if p.Visibility().Has(other) != (vis == protocol.ScopeBase_Global) {
				t.Fatal("test setup: the visibility rank does not decide whether the task is seen")
			}
			for task, reached := range map[string]bool{other: true, stranger: false} {
				pf := &portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: task,
					control: newRecordingBidiStream(10), clientCxn: &fakeConn{nextStreamID: 700}}
				fid := e.h.pforwards().add(pf)
				run := &execRun{taskIDHex: task, argv: []string{"cat"}, control: newRecordingBidiStream(1)}
				e.h.execs().add(run)

				if _, ok := e.h.tappableForward(p, fid); ok != reached {
					t.Errorf("forward tap: in reach = %v, want %v", ok, reached)
				}
				if _, ok := e.h.tappableExec(p, run.execID); ok != reached {
					t.Errorf("exec tap: in reach = %v, want %v", ok, reached)
				}
				want := protocol.KillPortForwardStatus_NoSuchForward
				if reached {
					want = protocol.KillPortForwardStatus_Ok
				}
				if st := e.h.killPortForward(forwardPermit(p, fid), fid); st != want {
					t.Errorf("forward kill: %v, want %v", st, want)
				}
			}
		})
	}
}
