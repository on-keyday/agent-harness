package server

import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// Refusal-order pins for the read paths authz gate P3 moves behind gate
// accessors (P3 plan, Task 1). Each asserts that what a target looks like
// once admitted -- its kind, binding, mode, the grant it would give -- does not
// reach a caller the target is outside of.

// scheduleBinding reads the task before its reach check: a task outside the
// caller's schedule_edit reach answers task_not_reachable whatever it is, with
// the same message as an id that names nothing. The caller's resume bit
// reaches every task, so the schedule power's own reach check (on the resume
// bit) passes and scheduleBinding is the one that answers.
func TestP3PinScheduleBindingReachPrecedesTaskFacts(t *testing.T) {
	e := newSchedEnv(t)
	conn, _ := e.agent(t, authority.Grant{
		Caps: protocol.Capability_ScheduleRun | protocol.Capability_ScheduleEdit | protocol.Capability_Spawn | protocol.Capability_Resume,
		Scope: authority.Scope{Base: protocol.ScopeBase_Global, Overrides: []authority.ScopeOverride{
			{Caps: protocol.Capability_ScheduleEdit, Base: protocol.ScopeBase_None},
		}},
	})
	cid := e.connIDOf(conn)

	plain := e.terminal(t, protocol.RunMode_Background, "")
	bound := e.terminal(t, protocol.RunMode_Background, "")
	e.seed(t, 1, protocol.ScheduleTaskState_Bound, bound, "")
	foreground := e.running(t, protocol.RunMode_Foreground, "")
	_, pub := newCredentialKey(t)
	credential, err := e.h.Tasks.CreateCredential(protocol.TaskID{}, protocol.OperatorOn(protocol.ClientSurface_Cli), authority.Grant{}, pub, time.Now().Add(time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	missing := "ff" + strings.Repeat("0", 30)

	for _, c := range []struct{ name, task string }{
		{"plain", plain}, {"bound to another schedule", bound}, {"running in foreground", foreground},
		{"credential", credential}, {"missing", missing},
	} {
		r := e.create(t, cid, bindSpec(t, createSpec(), c.task), "go")
		if r.Status != protocol.ScheduleStatus_TaskNotReachable {
			t.Errorf("%s: status %v, want task_not_reachable", c.name, r.Status)
		}
		if got, want := strings.ReplaceAll(string(r.Message), short(c.task), "<id>"), "no task <id> within your reach"; got != want {
			t.Errorf("%s: message %q, want %q", c.name, got, want)
		}
	}
}

// Open-resume of a target the resume gate admits answers the grant's own
// refusal (here: a requested scope id outside the caller's reach), while an
// unreachable target answers resume_not_found (TestAuthzFindingF3ResumeGateBeforeGrant).
func TestP3PinResumeGrantErrorAfterAdmission(t *testing.T) {
	h := newTestHandler(t)
	actor := findingTask(t, h, protocol.TaskID{}, authority.Grant{
		Caps:  protocol.Capability_Resume | protocol.Capability_FileRead,
		Scope: authority.Scope{}, DelegateCaps: protocol.Capability_All,
		DelegateScope: authority.Scope{Base: protocol.ScopeBase_Global},
	})
	cid := bindPrincipal(t, h, actor)
	viewOnly := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), actor, GrantUpdate{Scope: true, To: authority.Grant{Scope: authority.Scope{VisIDs: []string{viewOnly}}}}, AuthorityWrite{})
	// The actor's own child: inside its resume scope.
	child := findingTask(t, h, hexToTaskID(t, actor), authority.Grant{Caps: protocol.Capability_FileRead})

	r := protocol.OpenInteractiveRequest{Kind: protocol.TaskKind_Interactive, ResumeTaskId: hexToTaskID(t, child)}
	r.SetDetached(true)
	r.SetInitialRows(0)
	r.SetInitialCols(0)
	r.SetScopePresent(true)
	r.Scope = (authority.Scope{IDs: []string{viewOnly}}).ToWire()
	conn := &fakeConn{id: cid}
	request := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenInteractive}}
	request.SetOpenInteractive(r)
	h.Handle(conn, encodeTaskControlRequest(t, request))
	wire := lastTaskControlResponse(t, conn)
	resp := wire.OpenInteractive()
	if resp == nil || resp.Status != protocol.OpenInteractiveStatus_ScopeNotPermitted {
		t.Fatalf("admitted resume target with an unreachable scope id: %+v, want scope_not_permitted", resp)
	}
}
