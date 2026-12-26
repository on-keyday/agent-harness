package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

func usageReport(id, agent string, readAt, n uint64) *protocol.TaskUsage {
	m := &protocol.TaskUsage{TaskId: taskIDFromHex(id), Status: protocol.TaskUsageStatus_Measured, ReadAt: readAt,
		Total:     protocol.TokenCounts{Requests: 1, InputTokens: n, OutputTokens: n, CacheReadTokens: n, CacheCreationTokens: n},
		Subagents: protocol.TokenCounts{Requests: 1, OutputTokens: 1}}
	m.SetAgent([]byte(agent))
	return m
}

func usageHostOf(name string) RunnerHost {
	return RunnerHost{Key: make([]byte, 32), Hostname: name}
}

func usageTask(s *TaskStore) string {
	return s.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{}, "")
}

func resumeForUsage(t *testing.T, s *TaskStore, id string) {
	t.Helper()
	if _, err := s.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "p2", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli), GrantUpdate{}, protocol.TaskKind_Interactive, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
		t.Fatal(err)
	}
}

// A report replaces the one of the same host and agent, whatever slot of the
// host it came from; other agents and hosts add up; one read earlier than the
// held one changes nothing. What is held survives a resume and a WAL replay,
// whether it was reported before the run ended or after.
func TestTaskUsageAccumulatesAndReplays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal")
	wal, err := OpenWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewTaskStore()
	s.SetWAL(wal)
	id, silent := usageTask(s), usageTask(s)
	input := func(s *TaskStore) (uint64, protocol.TaskUsageInfo) {
		e, _ := s.Get(id)
		info := usageInfo(&e)
		return info.Total.InputTokens, info
	}
	replayed := func() *TaskStore {
		t.Helper()
		events, _, err := ReadWAL(path)
		if err != nil {
			t.Fatal(err)
		}
		r := NewTaskStore()
		r.ReplayEvents(events)
		return r
	}

	if _, info := input(s); info.Status != protocol.TaskUsageStatus_Unreported || info.ReportedAt != 0 {
		t.Fatalf("before any report: %+v", info)
	}
	if s.SetUsage(id, usageReport(id, "claude", 1, 1)); func() bool { e, _ := s.Get(id); return len(e.Usage) != 1 }() {
		t.Fatal("a report was not kept")
	}
	s.Assign(id, testRunnerID("slot1"), usageHostOf("h1"), "/wt", nil, false)
	e, _ := s.Get(id)
	before := e.Usage
	s.SetUsage(id, usageReport(id, "claude", 10, 5))
	s.SetUsage(id, usageReport(id, "claude", 20, 100))
	if s.SetUsage(id, usageReport(id, "claude", 15, 7)) {
		t.Fatal("a report read before the held one was taken")
	}
	s.SetUsage(id, usageReport(id, "codex", 5, 10))
	if n, info := input(s); n != 1+100+10 || info.Status != protocol.TaskUsageStatus_Measured || info.Incomplete() || info.Cost.Present() || info.ReportedAt == 0 {
		t.Fatalf("one host, two agents: %d %+v", n, info)
	}
	if len(before) != 1 {
		t.Fatal("an entry handed out changed under its reader")
	}
	if n, _ := input(replayed()); n != 0 {
		t.Fatalf("a live run's reading is in the WAL: %d", n)
	}
	if err := s.MarkHold(id, "", "h", 1); err != nil {
		t.Fatal(err)
	}
	if n, _ := input(replayed()); n != 111 {
		t.Fatalf("held by a stopping server: replayed %d, want 111", n)
	}
	if err := s.MarkReadopted(id, "", "h", false); err != nil {
		t.Fatal(err)
	}
	if s.SetUsage(id, usageReport(id, "claude", 20, 100)) {
		t.Fatal("the held reading again was taken for a new one")
	}
	s.Finish(id, 0, nil)
	if n, _ := input(replayed()); n != 111 {
		t.Fatalf("after the end: replayed %d, want 111", n)
	}
	s.SetUsage(id, usageReport(id, "claude", 30, 200)) // the reading at the end
	if n, info := input(replayed()); n != 211 || info.Subagents.OutputTokens != 3 || info.ReportedAt == 0 {
		t.Fatalf("a report after the end: replayed %d %+v, want 211", n, info)
	}

	resumeForUsage(t, s, id)
	if s.SetUsage(id, usageReport(id, "claude", 35, 1)); func() bool { n, _ := input(s); return n < 211 }() {
		t.Fatal("a resume lost what the task had used")
	}
	s.Assign(id, testRunnerID("slot2"), usageHostOf("h1"), "/wt", nil, false)
	s.SetUsage(id, usageReport(id, "claude", 40, 300)) // the same files, from another slot
	e, _ = s.Get(id)
	var h1 uint64
	for _, r := range e.Usage {
		if r.Agent == "claude" && r.Host == usageHost(usageHostOf("h1"), protocol.RunnerID{}) {
			h1 += r.Total.Input
		}
	}
	if h1 != 300 {
		t.Fatalf("two slots of one host: %d, want 300 (counted once)", h1)
	}
	n1, _ := input(s)
	s.Finish(id, 0, nil)
	resumeForUsage(t, s, id)
	s.Assign(id, testRunnerID("other"), usageHostOf("h2"), "/wt", nil, false)
	s.SetUsage(id, usageReport(id, "claude", 1, 1000)) // another host's clock may be behind
	n2, _ := input(s)
	if n2 != n1+1000 {
		t.Fatalf("another host: %d, want %d", n2, n1+1000)
	}
	if s.Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{}); func() bool { n, _ := input(replayed()); return n != n2 }() {
		t.Fatal("a cancelled task's usage is not in the WAL")
	}
	if e, _ := replayed().Get(silent); len(e.Usage) != 0 || usageInfo(&e).Status != protocol.TaskUsageStatus_Unreported {
		t.Fatalf("a task with no record of it: %+v", e.Usage)
	}
}

// The listing's status says which of "not reported", "records none" and
// "shared directory" it is; a sum with something missing says so; a cost some
// agent did not report is partial.
func TestTaskUsageStatusAndCost(t *testing.T) {
	s := NewTaskStore()
	set := func(id, agent string, st protocol.TaskUsageStatus, cost uint64) bool {
		m := usageReport(id, agent, 1, 2)
		m.Status = st
		if cost > 0 {
			m.Cost.SetPresent(true)
			m.Cost.MicroUsd = cost
		}
		return s.SetUsage(id, m)
	}
	info := func(id string) protocol.TaskUsageInfo { e, _ := s.Get(id); return usageInfo(&e) }
	id := usageTask(s)
	for _, st := range []protocol.TaskUsageStatus{protocol.TaskUsageStatus_Unreported, protocol.TaskUsageStatus_Withheld, 200} {
		if set(id, "x", st, 0) {
			t.Errorf("a runner's report of status %d was taken", st)
		}
	}
	whole := usageTask(s)
	set(whole, "pi", protocol.TaskUsageStatus_Measured, 7)
	if i := info(whole); i.Incomplete() || !i.Cost.Present() || i.Cost.Partial() {
		t.Errorf("one agent, all of it: %+v", i)
	}
	set(id, "kiro", protocol.TaskUsageStatus_AgentUnsupported, 0)
	if i := info(id); i.Status != protocol.TaskUsageStatus_AgentUnsupported || i.Total != (protocol.TokenCounts{}) {
		t.Errorf("an agent that records none: %+v", i)
	}
	set(id, "pi", protocol.TaskUsageStatus_Measured, 7)
	if i := info(id); i.Status != protocol.TaskUsageStatus_Measured || !i.Incomplete() || i.Cost.MicroUsd != 7 || !i.Cost.Partial() {
		t.Errorf("with one that does: %+v", i)
	}
	set(id, "codex", protocol.TaskUsageStatus_Measured, 0)
	if i := info(id); !i.Cost.Present() || !i.Cost.Partial() {
		t.Errorf("one of two agents reported a cost: %+v", i.Cost)
	}
	shared := usageTask(s)
	set(shared, "", protocol.TaskUsageStatus_SharedDirectory, 0)
	if i := info(shared); i.Status != protocol.TaskUsageStatus_SharedDirectory {
		t.Errorf("shared: %+v", i)
	}
	if s.SetUsage("00000000000000000000000000000000", usageReport(id, "pi", 1, 1)) {
		t.Error("a report for an unknown task was taken")
	}
	for i := 0; i < maxUsageRows+5; i++ {
		set(shared, string(rune('a'+i/26))+string(rune('a'+i%26)), protocol.TaskUsageStatus_Measured, 0)
	}
	if e, _ := s.Get(shared); len(e.Usage) != maxUsageRows {
		t.Errorf("%d rows held, want the bound %d", len(e.Usage), maxUsageRows)
	}
}

// Usage is read after the run ended, so it is taken from the runner that ran
// the task last, its reservation gone; from no other connection.
func TestTaskUsageOnlyFromTheRunnerThatRanIt(t *testing.T) {
	for sender, want := range map[string]bool{"owner": true, "no reservation": true, "other runner": false, "unregistered": false, "displaced": false, "resumed": false} {
		reg, tasks := NewRegistry(), NewTaskStore()
		conn := &fakeConn{id: tcid("usage-owner")}
		identity := testRunnerID("usage-owner")
		id := usageTask(tasks)
		tasks.Assign(id, identity, RunnerHost{}, "/wt", nil, false)
		reg.Add(&RunnerEntry{ID: conn.id, Identity: identity, MaxTasks: 1, ActiveTasks: map[string]struct{}{id: {}}, Conn: conn})
		switch sender {
		case "no reservation":
			tasks.Finish(id, 0, nil)
			reg.UnbindTask(conn.id, id)
		case "other runner":
			conn = &fakeConn{id: tcid("usage-other")}
			reg.Add(&RunnerEntry{ID: conn.id, Identity: testRunnerID("other"), MaxTasks: 1, Conn: conn})
		case "unregistered":
			conn = &fakeConn{id: tcid("usage-unknown")}
		case "displaced":
			r := &fakeConn{id: tcid("usage-replacement")}
			reg.Add(&RunnerEntry{ID: r.id, Identity: identity, MaxTasks: 1, Conn: r})
		case "resumed":
			// Queued again, on no runner yet: the next run's reading is of
			// the same files.
			tasks.Finish(id, 0, nil)
			resumeForUsage(t, tasks, id)
		}
		published := 0
		h := &RunnerHandler{Registry: reg, Tasks: tasks, Now: time.Now, OnTaskUsage: func(string) { published++ }}
		msg := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_TaskUsage}
		msg.SetTaskUsage(*usageReport(id, "claude", 9, 3))
		h.Handle(conn, encodeRunnerMessage(t, msg))
		h.Handle(conn, encodeRunnerMessage(t, msg))
		e, _ := tasks.Get(id)
		if got := len(e.Usage) == 1; got != want || (published > 0) != want {
			t.Errorf("%s: taken %v (published %d), want %v", sender, got, published, want)
		}
	}
}

// A runner is asked to read at the end of a turn, not when a turn waits for an
// answer or begins, and only one whose hello says it answers.
func TestUsageSampleAtATurnsEnd(t *testing.T) {
	hello := protocol.RunnerHello{Version: 3}
	var ft protocol.RunnerFeatures
	hello.SetFeatures(ft)
	if runnerEntryFromHello(tcid("R"), hello, 1, time.Now()).UsageSamples {
		t.Fatal("no feature reads as usage_samples")
	}
	ft.SetUsageSamples(true)
	hello.SetFeatures(ft)
	if !runnerEntryFromHello(tcid("R"), hello, 1, time.Now()).UsageSamples {
		t.Fatal("RunnerEntry.UsageSamples not set from the hello")
	}

	f := newProgressFixture(t)
	var ended []string
	f.h.OnTurnEnded = func(id string) { ended = append(ended, id) }
	for i, st := range []protocol.LifecycleState{protocol.LifecycleState_Working, protocol.LifecycleState_Waiting, protocol.LifecycleState_Working, protocol.LifecycleState_Idle, protocol.LifecycleState_Working, protocol.LifecycleState_Error} {
		lifecycleSetAs(t, f.h, f.conn, st, uint64(100+i))
	}
	lifecycleSetAs(t, f.h, f.conn, protocol.LifecycleState_Idle, 1) // stale
	if len(ended) != 2 || ended[0] != f.tHex {
		t.Fatalf("turn ends %v, want the idle and the error", ended)
	}

	for _, able := range []bool{false, true} {
		s := &Server{tasks: NewTaskStore(), registry: NewRegistry()}
		id := usageTask(s.tasks)
		s.requestUsageSample(id) // on no runner: nothing to ask
		conn := &fakeConn{id: tcid("sampled")}
		s.registry.Add(&RunnerEntry{ID: conn.id, Identity: testRunnerID("sampled"), MaxTasks: 1, Conn: conn, UsageSamples: able})
		s.tasks.Assign(id, testRunnerID("sampled"), RunnerHost{}, "/wt", nil, false)
		s.requestUsageSample(id)
		if !able {
			if len(conn.sent) != 0 {
				t.Fatalf("a runner from before the request was sent %d messages", len(conn.sent))
			}
			continue
		}
		var req protocol.RunnerRequest
		if len(conn.sent) != 1 {
			t.Fatalf("%d messages, want 1", len(conn.sent))
		}
		if _, err := req.Decode(conn.sent[0][1:]); err != nil || req.SampleUsage() == nil || req.SampleUsage().TaskId != taskIDFromHex(id) {
			t.Fatalf("sent %+v, %v", req, err)
		}
	}
}
