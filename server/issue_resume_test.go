package server

import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// decide --task: a decision that resumes an ended task instead of creating one
// (docs/superpowers/specs/2026-12-09-issue-tracker-design.md, Amendment 4).

// resumeDecideInput is an operator's decision naming task, with the permit
// minted as the handler mints it: the operator's resume target check on task.
func resumeDecideInput(t *testing.T, s *Server, task, text string) IssueDecideInput {
	t.Helper()
	p := gate.Resolve(gateFacts{s.taskHandler}, gate.OperatorIdentity())
	target, ok := p.RequireResumeTarget(false, task)
	if !ok {
		t.Fatal("the operator has no resume target permit")
	}
	permit, ok := gate.FromResumeDecision(target, authority.Grant{Caps: protocol.Capability_FileRead, Scope: authority.DefaultScope()}, false)
	if !ok {
		t.Fatal("the operator could not mint a resuming IssueStart")
	}
	return IssueDecideInput{Proposal: -1, Text: text, Permit: permit, DeciderCaller: protocol.OperatorOn(protocol.ClientSurface_Webui), Task: task}
}

func endedRunEvent(taskHex string, st protocol.TaskStatus, run uint32) protocol.TaskStatusEvent {
	ev := endedEvent(taskHex, st)
	ev.Run = run
	return ev
}

func TestDecideTaskResumesTheEndedTask(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	task := terminalTask(t, s) // /repo, claude, run 1, ended
	id := putIssue(t, s, Issue{Repo: "-"})
	if err := s.cfg.Issues.Update(id, func(i *Issue) error { i.Repo = ""; return nil }); err != nil {
		t.Fatal(err)
	}

	got, st, msg := s.decideIssue(id, resumeDecideInput(t, s, task, "carry on"))
	if st != protocol.IssueStatus_Ok || got != task {
		t.Fatalf("decide --task = %q, %v, %q; want the named task", got, st, msg)
	}
	e, _ := s.tasks.Get(task)
	if e.Run != 2 || e.Status != protocol.TaskStatus_Queued || e.ResumedBy.Kind != protocol.CallerKind_Issue ||
		e.RunMode != protocol.RunMode_Background || e.Cond.Deadline != defaultIssueDeadline || e.ResumeConversation {
		t.Errorf("task = run %d status %v resumed_by %v mode %v deadline %v conversation %v; want run 2, queued, by issue, background, 1h, no conversation",
			e.Run, e.Status, e.ResumedBy, e.RunMode, e.Cond.Deadline, e.ResumeConversation)
	}
	if !strings.Contains(e.Prompt, "carry on") || !strings.Contains(e.Prompt, "Repo: /repo") || !strings.Contains(e.Prompt, "<<<ISSUE "+id) {
		t.Errorf("the prompt is not the decide template with the task's repo:\n%s", e.Prompt)
	}
	if e.Capabilities != protocol.Capability_FileRead {
		t.Errorf("caps = %v, want the decided grant (file_read)", e.Capabilities)
	}
	i := getIssue(t, s, id)
	if i.State != protocol.IssueState_Running || len(i.TaskIDs) != 1 || i.TaskIDs[0] != task || i.newestRun() != 2 {
		t.Fatalf("issue = %v tasks %v runs %v, want running run 2 of the task", i.State, i.TaskIDs, i.TaskRuns)
	}
	wantKinds(t, i, protocol.IssueHistoryKind_Decided, protocol.IssueHistoryKind_Started)

	// The end of the run before ours is not ours: the issue stays running.
	s.issueTaskEvent(endedRunEvent(task, protocol.TaskStatus_Succeeded, 1))
	if i := getIssue(t, s, id); i.State != protocol.IssueState_Running {
		t.Fatalf("run 1's end closed the issue: %v / %v", i.State, i.CloseReason)
	}
	// Ours: the issue closes with the mapped reason (D18).
	s.issueTaskEvent(endedRunEvent(task, protocol.TaskStatus_Succeeded, 2))
	if i := getIssue(t, s, id); i.State != protocol.IssueState_Closed || i.CloseReason != protocol.IssueCloseReason_TaskSucceeded {
		t.Fatalf("run 2's end: issue = %v / %v, want closed / task_succeeded", i.State, i.CloseReason)
	}
	// The task id stays in the issue's record, and the task's row names it.
	if iid, ok := s.cfg.Issues.IssueOfTask(task); !ok || iid != id {
		t.Errorf("IssueOfTask = %q %v, want %s", iid, ok, id)
	}
}

func TestDecideTaskCarriesResumeConversation(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	task := terminalTask(t, s)
	id := putIssue(t, s, Issue{})
	in := resumeDecideInput(t, s, task, "go")
	in.ResumeConversation = true
	if _, st, msg := s.decideIssue(id, in); st != protocol.IssueStatus_Ok {
		t.Fatalf("decide: %v %q", st, msg)
	}
	if e, _ := s.tasks.Get(task); !e.ResumeConversation {
		t.Error("resume_conversation did not reach the task")
	}
}

func TestDecideTaskRefusals(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	live := s.tasks.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Unspecified),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Scope: authority.DefaultScope()}, "claude")
	ended := terminalTask(t, s)
	for _, c := range []struct {
		name  string
		task  string
		repo  string
		want  protocol.IssueStatus
		match string
	}{
		{"a queued task is live", live, "", protocol.IssueStatus_TaskRunning, "only an ended task"},
		{"no such task", strings.Repeat("ef", 16), "", protocol.IssueStatus_NoSuchTask, "no task"},
		{"the issue names another repo", ended, "/other", protocol.IssueStatus_BadBody, "runs in /repo"},
	} {
		id := putIssue(t, s, Issue{Repo: c.repo})
		_, st, msg := s.decideIssue(id, resumeDecideInput(t, s, c.task, "go"))
		if st != c.want || !strings.Contains(msg, c.match) {
			t.Errorf("%s: %v %q, want %v containing %q", c.name, st, msg, c.want, c.match)
		}
		if i := getIssue(t, s, id); i.State != protocol.IssueState_Open || len(i.TaskIDs) != 0 || i.Decision != nil {
			t.Errorf("%s: a refused decide left %v tasks %v", c.name, i.State, i.TaskIDs)
		}
	}
	if e, _ := s.tasks.Get(ended); e.Run != 1 {
		t.Errorf("a refused decide resumed the task: run %d", e.Run)
	}
}

// A permit for one task resumes only that task.
func TestDecideTaskPermitCoversOnlyItsTask(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	a, b := terminalTask(t, s), terminalTask(t, s)
	id := putIssue(t, s, Issue{})
	in := resumeDecideInput(t, s, a, "go")
	in.Task = b
	if _, st, _ := s.decideIssue(id, in); st != protocol.IssueStatus_InternalError {
		t.Fatalf("a permit for %s resumed %s: %v", a[:8], b[:8], st)
	}
	if e, _ := s.tasks.Get(b); e.Run != 1 {
		t.Errorf("task b was resumed: run %d", e.Run)
	}
}

// A crash between the intent and the resume leaves the issue naming run 2 of a
// task still at run 1: start-up reads that as a start that never happened, and
// does not close the issue on the previous run's end.
func TestSettleAResumeThatNeverHappened(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	task := terminalTask(t, s)
	id := putIssue(t, s, Issue{State: protocol.IssueState_Running, TaskIDs: []string{task}, TaskRuns: []uint32{2},
		Decision: &IssueDecision{Proposal: -1, Text: "go", At: issueNow.Add(-time.Minute)}})
	s.startIssues()
	i := getIssue(t, s, id)
	if i.State != protocol.IssueState_Open || len(i.TaskIDs) != 0 || len(i.TaskRuns) != 0 || i.Decision != nil {
		t.Fatalf("issue = %v tasks %v runs %v, want open with nothing started", i.State, i.TaskIDs, i.TaskRuns)
	}
	wantKinds(t, i, protocol.IssueHistoryKind_StartLost)
	if !strings.Contains(i.History[0].Message, "not resumed") {
		t.Errorf("start_lost message = %q", i.History[0].Message)
	}
}

// The run the issue started ended while the server was down: closed.
func TestSettleAResumedRunThatEnded(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	task := terminalTask(t, s)
	id := putIssue(t, s, Issue{})
	if _, st, msg := s.decideIssue(id, resumeDecideInput(t, s, task, "go")); st != protocol.IssueStatus_Ok {
		t.Fatalf("decide: %v %q", st, msg)
	}
	s.tasks.Finish(task, 1, nil)
	s.startIssues()
	if i := getIssue(t, s, id); i.State != protocol.IssueState_Closed || i.CloseReason != protocol.IssueCloseReason_TaskFailed {
		t.Fatalf("issue = %v / %v, want closed / task_failed", i.State, i.CloseReason)
	}
}

// issues.json written before decide --task has no task_runs: every entry reads
// as run 1, and a round trip keeps the runs a resume wrote.
func TestIssueTaskRunsPersist(t *testing.T) {
	dir := t.TempDir()
	s := newIssueServer(t, dir)
	task := terminalTask(t, s)
	id := putIssue(t, s, Issue{TaskIDs: []string{strings.Repeat("ab", 16)}})
	if i := getIssue(t, s, id); i.newestRun() != 1 {
		t.Fatalf("an entry with no recorded run reads as run %d, want 1", i.newestRun())
	}
	if _, st, msg := s.decideIssue(id, resumeDecideInput(t, s, task, "go")); st != protocol.IssueStatus_Ok {
		t.Fatalf("decide: %v %q", st, msg)
	}
	re := newIssueServer(t, dir)
	i := getIssue(t, re, id)
	if len(i.TaskIDs) != 2 || i.runOf(0) != 1 || i.runOf(1) != 2 {
		t.Fatalf("reloaded tasks %v runs %v, want [old, task] at runs [1, 2]", i.TaskIDs, i.TaskRuns)
	}
}

// --- the handler: needs, reach and the fields beside it ---

// A decide --task is a resume: it needs resume, not spawn, and the target must
// be in the decider's resume scope.
func TestIssueDecideTaskNeedsResumeAndReach(t *testing.T) {
	e := newIssueEnv(t)
	id := e.seedIssue(t, "t", "")

	conn, me := e.agent(t, protocol.Capability_IssueDecide|protocol.Capability_Spawn, "")
	_, child := e.agent(t, protocol.Capability_None, me)
	e.h.Tasks.Finish(child, 0, nil)
	resp := e.decideTask(t, conn, id, child, false)
	if pd := resp.PermissionDenied(); pd == nil || pd.RequiredCap != protocol.Capability_Resume {
		t.Fatalf("decide --task without resume: want a denial naming resume, got %+v", pd)
	}

	conn, me = e.agent(t, protocol.Capability_IssueDecide|protocol.Capability_Resume, "")
	_, mine := e.agent(t, protocol.Capability_None, me)
	e.h.Tasks.Finish(mine, 0, nil)
	_, other := e.agent(t, protocol.Capability_None, "") // not in this decider's subtree
	e.h.Tasks.Finish(other, 0, nil)
	_, filer := e.agent(t, protocol.Capability_IssueEdit, me) // an issue the decider reaches
	id = e.seedIssue(t, "child's", filer)
	_, live := e.agent(t, protocol.Capability_None, me) // in reach, still queued
	if r := issueResp(t, e.decideTask(t, conn, id, live, false)); r.Status != protocol.IssueStatus_TaskRunning ||
		!strings.Contains(string(r.Message), "only an ended task") {
		t.Errorf("decide --task on a live task: %v %q, want task_running naming its status", r.Status, r.Message)
	}
	if r := issueResp(t, e.decideTask(t, conn, id, other, false)); r.Status != protocol.IssueStatus_NoSuchTask {
		t.Errorf("decide --task out of resume reach: %v %q, want no_such_task", r.Status, r.Message)
	}
	if r := issueResp(t, e.decideTask(t, conn, id, mine, true)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("decide --task in reach (resume, no spawn): %v %q", r.Status, r.Message)
	}
	e.mu.Lock()
	in := e.decided[len(e.decided)-1]
	e.mu.Unlock()
	if in.Task != mine || !in.ResumeConversation || !in.Permit.CoversResume(mine) || in.Permit.CoversResume(other) {
		t.Errorf("decide input task %q conversation %v; covers mine %v other %v", in.Task, in.ResumeConversation,
			in.Permit.CoversResume(mine), in.Permit.CoversResume(other))
	}
	if in.Permit.Grant().Caps != protocol.Capability_None {
		t.Errorf("a decide --task naming no caps granted %v: absent authority is the least, not the task's previous", in.Permit.Grant().Caps)
	}
}

func TestIssueDecideTaskShapeRefusals(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := e.seedIssue(t, "t", "")
	send := func(fill func(*protocol.IssueDecideRequest)) protocol.IssueResponse {
		req := protocol.IssueDecideRequest{Id: issueIDOf(t, id), BodyStreamId: issueBodyID}
		fill(&req)
		return issueResp(t, e.send(t, op, protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) { r.SetIssueDecide(req) },
			issueBody("", "", "", "reason")))
	}
	if r := send(func(d *protocol.IssueDecideRequest) { d.SetResumeConversation(true) }); r.Status != protocol.IssueStatus_BadBody {
		t.Errorf("resume_conversation without a task: %v %q, want bad_body", r.Status, r.Message)
	}
	if r := send(func(d *protocol.IssueDecideRequest) {
		d.SetDrop(true)
		d.SetTaskPresent(true)
		d.SetTaskId(taskIDFromHex(strings.Repeat("ab", 16)))
	}); r.Status != protocol.IssueStatus_BadBody || !strings.Contains(string(r.Message), "resumes none") {
		t.Errorf("drop with a task: %v %q, want bad_body", r.Status, r.Message)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 0 {
		t.Errorf("%d refused decides reached the server", len(e.decided))
	}
}

func (e *issueEnv) decideTask(t *testing.T, conn *fakeConn, id, task string, conversation bool) protocol.TaskControlResponse {
	t.Helper()
	req := protocol.IssueDecideRequest{Id: issueIDOf(t, id), BodyStreamId: issueBodyID}
	req.SetTaskPresent(true)
	req.SetTaskId(taskIDFromHex(task))
	req.SetResumeConversation(conversation)
	return e.send(t, conn, protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) { r.SetIssueDecide(req) },
		issueBody("", "", "", "go"))
}
