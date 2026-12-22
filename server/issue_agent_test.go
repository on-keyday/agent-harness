package server

import (
	"reflect"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// decide --agent / --agent-arg: the run's agent profile and per-task agent args
// are chosen per decision, and the decision records what its run was given.

// wantRun checks the decision and its `decided` history entry record agent and args.
func wantRun(t *testing.T, i Issue, agent string, args []string) {
	t.Helper()
	if d := i.Decision; d == nil || d.Agent != agent || !reflect.DeepEqual(d.AgentArgs, args) {
		t.Errorf("decision = %+v, want agent %q args %q", i.Decision, agent, args)
	}
	for _, h := range i.History {
		if h.Kind == protocol.IssueHistoryKind_Decided {
			if h.Agent != agent || !reflect.DeepEqual(h.AgentArgs, args) {
				t.Errorf("decided entry agent %q args %q, want %q %q", h.Agent, h.AgentArgs, agent, args)
			}
			return
		}
	}
	t.Error("no decided entry in the history")
}

func TestDecideAgentReplacesTheIssuesForThisDecision(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	id := putIssue(t, s, Issue{}) // agent claude
	in := decideInput(t, s, -1, "look into it")
	in.Agent, in.AgentArgs, in.AgentArgsPresent = "codex", []string{"--model", "o3"}, true
	taskHex, st, msg := s.decideIssue(id, in)
	if st != protocol.IssueStatus_Ok {
		t.Fatalf("decide = %v %q", st, msg)
	}
	task, _ := s.tasks.Get(taskHex)
	if task.AgentProfile != "codex" || !reflect.DeepEqual(task.ExtraArgs, []string{"--model", "o3"}) {
		t.Errorf("task agent %q args %q, want codex [--model o3]", task.AgentProfile, task.ExtraArgs)
	}
	i := getIssue(t, s, id)
	wantRun(t, i, "codex", []string{"--model", "o3"})
	if i.Agent != "claude" {
		t.Errorf("the issue's own agent became %q: the override is for the decision only", i.Agent)
	}

	// Naming none: the issue's agent, no args, and the record says so.
	id2 := putIssue(t, s, Issue{})
	taskHex2, st, msg := s.decideIssue(id2, decideInput(t, s, -1, "do it"))
	if st != protocol.IssueStatus_Ok {
		t.Fatalf("second decide = %v %q", st, msg)
	}
	if task2, _ := s.tasks.Get(taskHex2); task2.AgentProfile != "claude" || len(task2.ExtraArgs) != 0 {
		t.Errorf("task agent %q args %q, want the issue's claude and none", task2.AgentProfile, task2.ExtraArgs)
	}
	wantRun(t, getIssue(t, s, id2), "claude", nil)
}

// With --task, the decision's agent replaces the task's recorded one, as a
// prompt-carrying `session new --resume --agent` does; the args are the run's.
func TestDecideTaskAgentReplacesTheRecordedOne(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	task := terminalTask(t, s) // recorded agent claude
	id := putIssue(t, s, Issue{})
	in := resumeDecideInput(t, s, task, "again")
	in.Agent, in.AgentArgs, in.AgentArgsPresent = "bash", []string{"-x"}, true
	if _, st, msg := s.decideIssue(id, in); st != protocol.IssueStatus_Ok {
		t.Fatalf("decide --task = %v %q", st, msg)
	}
	e, _ := s.tasks.Get(task)
	if e.AgentProfile != "bash" || !reflect.DeepEqual(e.ExtraArgs, []string{"-x"}) || e.Run != 2 {
		t.Errorf("resumed task agent %q args %q run %d, want bash [-x] run 2", e.AgentProfile, e.ExtraArgs, e.Run)
	}
	wantRun(t, getIssue(t, s, id), "bash", []string{"-x"})
}

// A profile no connected runner for the repo advertises is refused as
// `session new --agent` refuses it in the background (profile_unavailable),
// and the issue stays open with start_refused; with no runner connected at all
// the run queues, as there.
func TestDecideRefusesAProfileNoRunnerOffers(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	now := time.Now()
	s.registry.Add(&RunnerEntry{ID: tcid("R"), Identity: testRunnerID("R"), Hostname: "h", AllowedRoots: []string{"/repo"},
		AgentProfiles: []string{"claude", "codex"}, MaxTasks: 1, ActiveTasks: map[string]struct{}{},
		ConnectedAt: now, LastTaskActivity: now, Conn: &fakeConn{}})
	before := len(s.tasks.List(0))

	id := putIssue(t, s, Issue{})
	in := decideInput(t, s, -1, "go")
	in.Agent = "no-such-agent"
	taskHex, st, msg := s.decideIssue(id, in)
	if st != protocol.IssueStatus_ProfileUnavailable || taskHex != "" {
		t.Fatalf("decide with an unknown agent = %q %v %q, want profile_unavailable", taskHex, st, msg)
	}
	if after := len(s.tasks.List(0)); after != before {
		t.Errorf("%d tasks after a refused decide, %d before", after, before)
	}
	i := getIssue(t, s, id)
	if i.State != protocol.IssueState_Open || i.Decision != nil || len(i.TaskIDs) != 0 {
		t.Errorf("issue = %v decision %+v tasks %v, want open again", i.State, i.Decision, i.TaskIDs)
	}
	wantKinds(t, i, protocol.IssueHistoryKind_Decided, protocol.IssueHistoryKind_StartRefused)

	// The issue's own agent is checked the same way.
	if err := s.cfg.Issues.Update(id, func(i *Issue) error { i.Agent = "gone"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, st, _ := s.decideIssue(id, decideInput(t, s, -1, "go")); st != protocol.IssueStatus_ProfileUnavailable {
		t.Errorf("issue agent no runner offers: %v, want profile_unavailable", st)
	}

	// A name the runner advertises starts.
	in = decideInput(t, s, -1, "go")
	in.Agent = "codex"
	if _, st, msg := s.decideIssue(id, in); st != protocol.IssueStatus_Ok {
		t.Fatalf("decide with an advertised agent = %v %q", st, msg)
	}
	// The decide also ran the scheduler on a goroutine of its own, and there is
	// a runner here to start the task on. Its fakeConn opens no stream, so the
	// start fails and that end is saved in the issue file: wait for it, or the
	// save lands while the test's directory is being removed. The store reads
	// under the lock it saves under, so once closed shows the file is written.
	waitForWithin(t, 10*time.Second, func() bool { return getIssue(t, s, id).State == protocol.IssueState_Closed })
	if i := getIssue(t, s, id); i.CloseReason != protocol.IssueCloseReason_TaskFailed {
		t.Errorf("close reason = %v, want task_failed (the fake runner opens no stream)", i.CloseReason)
	}
}

func TestIssueDecisionAgentPersists(t *testing.T) {
	dir := t.TempDir()
	s := newIssueServer(t, dir)
	id := putIssue(t, s, Issue{})
	in := decideInput(t, s, -1, "x")
	in.Agent, in.AgentArgs, in.AgentArgsPresent = "codex", []string{"--model", "o3"}, true
	if _, st, msg := s.decideIssue(id, in); st != protocol.IssueStatus_Ok {
		t.Fatalf("decide = %v %q", st, msg)
	}
	wantRun(t, getIssue(t, newIssueServer(t, dir), id), "codex", []string{"--model", "o3"})
}

// The handler reads both fields into the decision input.
func TestIssueDecideHandlerCarriesAgentAndArgs(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := e.seedIssue(t, "t", "")
	req := protocol.IssueDecideRequest{Id: issueIDOf(t, id), BodyStreamId: issueBodyID}
	req.SetAgentPresent(true)
	req.SetAgentProfile([]byte("codex"))
	req.SetAgentArgsPresent(true)
	req.SetAgentArgs(protocol.AgentArgsFromStrings([]string{"--model", "o3"}))
	r := issueResp(t, e.send(t, op, protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) { r.SetIssueDecide(req) },
		issueBody("", "", "", "go")))
	if r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("decide = %v %q", r.Status, r.Message)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 1 || e.decided[0].Agent != "codex" || !reflect.DeepEqual(e.decided[0].AgentArgs, []string{"--model", "o3"}) {
		t.Errorf("decided = %+v, want agent codex args [--model o3]", e.decided)
	}
}

// issue show carries what the run was given on the decision and on its
// `decided` entry, and nothing on the others.
func TestIssueDetailCarriesTheRunsAgent(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := e.seedIssue(t, "t", "")
	if err := e.store.Update(id, func(i *Issue) error {
		i.Decision = &IssueDecision{Proposal: -1, Text: "go", Agent: "codex", AgentArgs: []string{"-m", "o3"}}
		i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Decided, Agent: "codex", AgentArgs: []string{"-m", "o3"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	d, refusal := e.h.issueDetail(callerFor(e.h, op.ConnectionID()), issueIDOf(t, id))
	if refusal != nil {
		t.Fatalf("show refused: %v", refusal.Status)
	}
	dec := d.Decision()
	if dec == nil || string(dec.Agent) != "codex" || !reflect.DeepEqual(dec.AgentArgs.AsStrings(), []string{"-m", "o3"}) {
		t.Errorf("decision = %+v", dec)
	}
	var sawRun bool
	for _, h := range d.History {
		switch h.Kind {
		case protocol.IssueHistoryKind_Decided:
			sawRun = string(h.Agent) == "codex" && reflect.DeepEqual(h.AgentArgs.AsStrings(), []string{"-m", "o3"})
		default:
			if len(h.Agent) != 0 || len(h.AgentArgs.Args) != 0 {
				t.Errorf("%v entry carries agent %q args %q", h.Kind, h.Agent, h.AgentArgs.AsStrings())
			}
		}
	}
	if !sawRun {
		t.Error("the decided entry does not carry the run's agent and args")
	}
}
