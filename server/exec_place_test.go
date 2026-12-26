package server

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// exec's place picks the bit (2026-12-22-exec-place-design.md, P1): exec_run
// runs where the task's agent runs, exec_host on the runner's host, and
// neither admits the other.

// setCallerCaps replaces the caller's held bits and its per-bit overrides.
func (e *execActEnv) setCallerCaps(caps protocol.Capability, overrides ...authority.ScopeOverride) {
	e.h.Tasks.mu.Lock()
	e.h.Tasks.tasks[e.caller].Capabilities = caps
	e.h.Tasks.tasks[e.caller].Scope = authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: overrides}
	e.h.Tasks.mu.Unlock()
}

// dispatchExec sends an open_exec_run through the whole dispatch, so the
// Router's clause (the bit of the place) is part of what is tested.
func (e *execActEnv) dispatchExec(t *testing.T, host bool, body []byte) protocol.TaskControlResponse {
	t.Helper()
	e.execs++
	e.conn.nextStreamID = trsf.StreamID(50 + 2*e.execs)
	e.runner.nextStreamID = trsf.StreamID(100 + 2*e.execs)
	c := gcConn{fakeConn: e.conn, streams: map[trsf.StreamID]trsf.ReceiveStream{execBodyStreamID: &fakeRecv{data: body}}}
	er := protocol.ExecRunRequest{TaskId: e.tid, PayloadStreamId: execBodyStreamID}
	er.SetHost(host)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenExecRun, RequestId: uint32(100 + e.execs)}}
	req.SetOpenExecRun(er)
	before := len(e.conn.Sent())
	e.h.Handle(c, encodeTaskControlRequest(t, req))
	deadline := time.Now().Add(2 * time.Second)
	for len(e.conn.Sent()) == before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(e.conn.Sent()) == before {
		t.Fatal("no answer to open_exec_run")
	}
	return lastTaskControlResponse(t, e.conn)
}

func wantExecDenied(t *testing.T, what string, resp protocol.TaskControlResponse, bit protocol.Capability) {
	t.Helper()
	if pd := resp.PermissionDenied(); resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil || pd.RequiredCap != bit {
		t.Fatalf("%s: %+v, want permission_denied naming %v", what, resp, bit)
	}
}

func wantExecOK(t *testing.T, what string, resp protocol.TaskControlResponse) {
	t.Helper()
	if r := resp.OpenExecRun(); r == nil || r.Status != protocol.ExecRunStatus_Ok {
		t.Fatalf("%s: %+v, want ok", what, resp)
	}
}

func TestExecPlacePicksTheBit(t *testing.T) {
	e := newExecActEnv(t)

	// exec_run alone: the task's own environment, not the host.
	e.setCallerCaps(protocol.Capability_ExecRun)
	wantExecDenied(t, "--host with exec_run alone", e.dispatchExec(t, true, rawArgv("echo", "x")), protocol.Capability_ExecHost)
	if len(e.runner.Sent()) != 0 {
		t.Fatal("a refused host exec reached the runner")
	}
	wantExecOK(t, "exec with exec_run", e.dispatchExec(t, false, rawArgv("echo", "x")))
	if rr, _ := e.sentToRunner(t); rr.Host() {
		t.Fatal("an exec admitted through exec_run was sent to the runner as a host exec")
	}

	// exec_host alone: the host, not the task's own environment.
	e.setCallerCaps(protocol.Capability_ExecHost)
	sent := len(e.runner.Sent())
	wantExecDenied(t, "exec with exec_host alone", e.dispatchExec(t, false, rawArgv("echo", "x")), protocol.Capability_ExecRun)
	if len(e.runner.Sent()) != sent {
		t.Fatal("a refused exec reached the runner")
	}
	wantExecOK(t, "--host with exec_host", e.dispatchExec(t, true, rawArgv("echo", "x")))
	if rr, _ := e.sentToRunner(t); !rr.Host() {
		t.Fatal("an exec admitted through exec_host was not sent to the runner as a host exec")
	}
}

// exec_host=actions:<id> opens the host to the named actions alone, while an
// unconditioned exec_run beside it still runs anything where the task's agent
// runs: each bit's condition bounds its own place.
func TestExecHostConditionBoundsTheHostAlone(t *testing.T) {
	e := newExecActEnv(t)
	a := e.define(t, "a", nil, "true")
	b := e.define(t, "b", nil, "false")
	e.setCallerCaps(protocol.Capability_ExecRun|protocol.Capability_ExecHost,
		authority.ScopeOverride{Caps: protocol.Capability_ExecHost, Base: protocol.ScopeBase_Subtree, Cond: actionCond(a)})

	status := func(resp protocol.TaskControlResponse) protocol.ExecRunStatus {
		t.Helper()
		r := resp.OpenExecRun()
		if r == nil {
			t.Fatalf("not an open_exec_run answer: %+v", resp)
		}
		return r.Status
	}
	if got := status(e.dispatchExec(t, true, rawArgv("echo", "raw"))); got != protocol.ExecRunStatus_OutsideCondition {
		t.Fatalf("raw argv on the host: %v, want outside_condition", got)
	}
	if got := status(e.dispatchExec(t, true, invoke(b))); got != protocol.ExecRunStatus_OutsideCondition {
		t.Fatalf("another action on the host: %v, want outside_condition", got)
	}
	if len(e.runner.Sent()) != 0 {
		t.Fatal("a refused host exec reached the runner")
	}
	if got := status(e.dispatchExec(t, true, invoke(a))); got != protocol.ExecRunStatus_Ok {
		t.Fatalf("the named action on the host: %v, want ok", got)
	}
	if rr, _ := e.sentToRunner(t); !rr.Host() {
		t.Fatal("the named action was not sent as a host exec")
	}
	if got := status(e.dispatchExec(t, false, rawArgv("echo", "raw"))); got != protocol.ExecRunStatus_Ok {
		t.Fatalf("raw argv where the agent runs, through the unconditioned exec_run: %v, want ok", got)
	}
}

// The runner is told the task's recorded agent profile: it reads where that
// profile's agent runs from its own configuration (P3), so the server never
// states a place it could be wrong about.
func TestExecCarriesTheTasksAgentProfile(t *testing.T) {
	e := newExecActEnv(t)
	e.h.Tasks.mu.Lock()
	e.h.Tasks.tasks[e.target].AgentProfile = "sandbox-agent"
	e.h.Tasks.mu.Unlock()
	e.setCallerCaps(protocol.Capability_ExecRun)
	wantExecOK(t, "exec", e.dispatchExec(t, false, rawArgv("echo", "x")))
	if _, body := e.sentToRunner(t); string(body.AgentProfile) != "sandbox-agent" {
		t.Fatalf("agent profile sent to the runner = %q, want sandbox-agent", body.AgentProfile)
	}
}

// exec ls and exec kill follow the place too: a row is listed, and stopped,
// through the bit of the place it runs in.
func TestExecListAndKillFollowThePlace(t *testing.T) {
	e := newExecActEnv(t)
	e.setCallerCaps(protocol.Capability_ExecRun | protocol.Capability_ExecHost)
	inTask := e.dispatchExec(t, false, rawArgv("sleep", "60"))
	wantExecOK(t, "start where the agent runs", inTask)
	onHost := e.dispatchExec(t, true, rawArgv("sleep", "60"))
	wantExecOK(t, "start on the host", onHost)
	taskID, hostID := inTask.OpenExecRun().ExecId, onHost.OpenExecRun().ExecId

	listed := func() map[uint64]bool {
		out := map[uint64]bool{}
		for _, r := range e.h.visibleExecRuns(pOf(e.h, e.cid), protocol.TaskID{}) {
			out[r.ExecId] = r.Host()
		}
		return out
	}
	if got := listed(); len(got) != 2 || got[taskID] || !got[hostID] {
		t.Fatalf("both bits held: rows (id → host) = %v", got)
	}

	e.setCallerCaps(protocol.Capability_ExecRun)
	if got := listed(); len(got) != 1 || got[taskID] {
		t.Fatalf("exec_run alone lists %v, want only exec %d", got, taskID)
	}
	if r := e.h.handleExecRunKill(pOf(e.h, e.cid), &protocol.ExecRunKillRequest{ExecId: hostID}); r.Status != protocol.ExecRunStatus_NotFound {
		t.Fatalf("exec_run alone stopping a host exec: %v, want not_found", r.Status)
	}

	e.setCallerCaps(protocol.Capability_ExecHost)
	if got := listed(); len(got) != 1 || !got[hostID] {
		t.Fatalf("exec_host alone lists %v, want only exec %d", got, hostID)
	}
	if r := e.h.handleExecRunKill(pOf(e.h, e.cid), &protocol.ExecRunKillRequest{ExecId: taskID}); r.Status != protocol.ExecRunStatus_NotFound {
		t.Fatalf("exec_host alone stopping an exec in the task's place: %v, want not_found", r.Status)
	}
	if r := e.h.handleExecRunKill(pOf(e.h, e.cid), &protocol.ExecRunKillRequest{ExecId: hostID}); r.Status != protocol.ExecRunStatus_Ok {
		t.Fatalf("exec_host stopping its own place's exec: %v, want ok", r.Status)
	}
	e.setCallerCaps(protocol.Capability_ExecRun)
	if r := e.h.handleExecRunKill(pOf(e.h, e.cid), &protocol.ExecRunKillRequest{ExecId: taskID}); r.Status != protocol.ExecRunStatus_Ok {
		t.Fatalf("exec_run stopping its own place's exec: %v, want ok", r.Status)
	}
}

// An action a holder may run on the host (exec_host=actions:<id>) is edited
// only by a caller whose own exec_host is held, unconditioned and covers the
// holder's (P6): exec_run does not decide what runs on the host.
func TestActionEditOfAHostActionNeedsExecHost(t *testing.T) {
	hostHolder := func(e *actEnv, id [16]byte) {
		t.Helper()
		scope := authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
			{Caps: protocol.Capability_ExecHost, Base: protocol.ScopeBase_Subtree, Cond: actionCond(id)}}}
		e.h.Tasks.Create("/r", "h", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), hexToTaskID(t, e.editor), "",
			protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_ExecRun | protocol.Capability_ExecHost, Scope: scope}, "")
	}

	e := newActEnv(t, actAll, authority.Scope{Base: protocol.ScopeBase_Subtree})
	id := e.create(t, "a")
	hostHolder(e, id)
	actRefusedWith(t, e.edit(t, id), 1)
	e.unchanged(t, id)

	// The editor's exec_host bounded to another action: still refused.
	other := [16]byte{0xee}
	e = newActEnv(t, actAll|protocol.Capability_ExecHost, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: protocol.Capability_ExecHost, Base: protocol.ScopeBase_Subtree, Cond: actionCond(other)}}})
	id = e.create(t, "a")
	hostHolder(e, id)
	actRefusedWith(t, e.edit(t, id), 1)
	e.unchanged(t, id)

	// The positive control: an unconditioned exec_host beside the rest.
	e = newActEnv(t, actAll|protocol.Capability_ExecHost, authority.Scope{Base: protocol.ScopeBase_Subtree})
	id = e.create(t, "a")
	hostHolder(e, id)
	if r := e.edit(t, id); r.Status != protocol.ActionStatus_Ok || r.Revision != 2 {
		t.Fatalf("edit by a holder of unconditioned exec_host: %v %q", r.Status, r.Message)
	}
}

// exec_run is bound to the task's run (P11): on a task that is neither
// running nor detached it is refused task_ended, a raw command and an action
// alike, and nothing reaches the runner. exec_host still reaches the same
// task's worktree. The control is the same request on the same task while it
// is live.
func TestExecRunIsRefusedOnATaskThatIsNotLive(t *testing.T) {
	e := newExecActEnv(t)
	a := e.define(t, "a", nil, "true")
	e.setCallerCaps(protocol.Capability_ExecRun | protocol.Capability_ExecHost)
	setStatus := func(s protocol.TaskStatus) {
		e.h.Tasks.mu.Lock()
		e.h.Tasks.tasks[e.target].Status = s
		e.h.Tasks.mu.Unlock()
	}
	status := func(resp protocol.TaskControlResponse) protocol.ExecRunStatus {
		t.Helper()
		r := resp.OpenExecRun()
		if r == nil {
			t.Fatalf("not an open_exec_run answer: %+v", resp)
		}
		return r.Status
	}

	for _, live := range []protocol.TaskStatus{protocol.TaskStatus_Running, protocol.TaskStatus_Detached} {
		setStatus(live)
		wantExecOK(t, "exec on a "+live.String()+" task", e.dispatchExec(t, false, rawArgv("echo", "x")))
		wantExecOK(t, "an action on a "+live.String()+" task", e.dispatchExec(t, false, invoke(a)))
	}
	for _, ended := range []protocol.TaskStatus{protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed,
		protocol.TaskStatus_Cancelled, protocol.TaskStatus_Queued, protocol.TaskStatus_Held} {
		setStatus(ended)
		sent := len(e.runner.Sent())
		if got := status(e.dispatchExec(t, false, rawArgv("echo", "x"))); got != protocol.ExecRunStatus_TaskEnded {
			t.Fatalf("exec on a %v task: %v, want task_ended", ended, got)
		}
		if got := status(e.dispatchExec(t, false, invoke(a))); got != protocol.ExecRunStatus_TaskEnded {
			t.Fatalf("an action through exec_run on a %v task: %v, want task_ended", ended, got)
		}
		if len(e.runner.Sent()) != sent {
			t.Fatalf("a refused exec on a %v task reached the runner", ended)
		}
		wantExecOK(t, "--host on a "+ended.String()+" task", e.dispatchExec(t, true, rawArgv("echo", "x")))
		if rr, _ := e.sentToRunner(t); !rr.Host() {
			t.Fatalf("the host exec on a %v task was not sent as a host exec", ended)
		}
	}
	// The same task, live again: the refusal was the status and nothing else.
	setStatus(protocol.TaskStatus_Running)
	wantExecOK(t, "exec once the task runs again", e.dispatchExec(t, false, rawArgv("echo", "x")))
}

// A caller without exec_run learns nothing of the task's status from the
// refusal: the dispatch answers permission_denied before the run-bound check.
func TestExecRunOnAnEndedTaskWithoutTheBitIsStillPermissionDenied(t *testing.T) {
	e := newExecActEnv(t)
	e.setCallerCaps(protocol.Capability_ExecHost)
	e.h.Tasks.mu.Lock()
	e.h.Tasks.tasks[e.target].Status = protocol.TaskStatus_Failed
	e.h.Tasks.mu.Unlock()
	wantExecDenied(t, "exec on an ended task with exec_host alone", e.dispatchExec(t, false, rawArgv("echo", "x")), protocol.Capability_ExecRun)
}
