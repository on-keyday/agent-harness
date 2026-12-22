package runner

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/claudedir"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func usageLine(id string, n int) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"id":"%s","model":"m","usage":{"input_tokens":%d}}}`+"\n", id, n)
}

// usageFixture is a transcriptFixture whose task runs in its worktree, with a
// server that reads task_usage unless told otherwise.
func usageFixture(t *testing.T) (*transcriptFixture, protocol.TaskID, string) {
	t.Helper()
	f := newTranscriptFixture(t)
	f.s.reg = NewTaskRegistry()
	var id protocol.TaskID
	for i := range id.Id {
		id.Id[i] = 0xab
	}
	f.claudeSession(t, f.worktree(), "s1", usageLine("r1", 5))
	return f, id, filepath.Join(f.claude, "projects", claudedir.ProjectDirName(f.worktree()), "s1.jsonl")
}

func answeringServer(r *TaskRegistry, readsUsage bool) *mockSender {
	m := &mockSender{}
	r.setSender(m)
	r.mu.Lock()
	r.answered = m
	r.mu.Unlock()
	if readsUsage {
		r.setServerReadsTaskUsage(m)
	}
	return m
}

// reports is what m was sent of task_usage: "agent status input" each.
func (m *mockSender) reports(t *testing.T) []string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []string{}
	for _, b := range m.sent {
		var msg protocol.RunnerMessage
		if b[0] != byte(appwire.AppKind_RunnerControl) || msg.DecodeExact(b[1:]) != nil {
			t.Fatalf("not a runner message: %x", b)
		}
		if u := msg.TaskUsage(); u != nil {
			out = append(out, fmt.Sprintf("%s %s %d", u.Agent, u.Status, u.Total.InputTokens))
		}
	}
	return out
}

func wantReports(t *testing.T, what string, m *mockSender, want ...string) {
	t.Helper()
	if got := m.reports(t); fmt.Sprint(got) != fmt.Sprint(append([]string{}, want...)) {
		t.Errorf("%s: sent %q, want %q", what, got, want)
	}
}

// Turns that end together are read once; each read goes on from the last; the
// end of the run is read without being asked, and a resume goes on from it.
func TestUsageReadAtATurnsEndAndAtTheRuns(t *testing.T) {
	defer func(d time.Duration) { usageSettle = d }(usageSettle)
	usageSettle = 50 * time.Millisecond
	f, id, file := usageFixture(t)
	m := answeringServer(f.s.reg, true)
	ctx := context.Background()
	f.s.startUsage(id, f.repo, false)

	done := make(chan struct{})
	for range 3 {
		go func() {
			f.s.handleSampleUsage(ctx, &protocol.SampleUsageRequest{TaskId: id})
			done <- struct{}{}
		}()
	}
	for range 3 {
		<-done
	}
	wantReports(t, "one turn, asked three times", m, "claude measured 5")

	// The part already read is made to say something else: a read of the whole
	// file would see it, one that goes on does not. (Past the first KiB, which
	// tells the file from another.)
	pad := strings.Repeat(`{"type":"pad"}`+"\n", 100)
	writeFile(t, file, `{"cwd":"`+inJSON(f.worktree())+`"}`+"\n"+pad+usageLine("r1", 5))
	f.s.handleSampleUsage(ctx, &protocol.SampleUsageRequest{TaskId: id})
	writeFile(t, file, `{"cwd":"`+inJSON(f.worktree())+`"}`+"\n"+pad+usageLine("r9", 7)+usageLine("r2", 10))
	f.s.handleSampleUsage(ctx, &protocol.SampleUsageRequest{TaskId: id})
	wantReports(t, "read on", m, "claude measured 5", "claude measured 5", "claude measured 15")

	fh, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fh.WriteString(usageLine("r3", 100)); err != nil {
		t.Fatal(err)
	}
	fh.Close()
	f.s.endUsage(ctx, id)
	if got := m.reports(t); got[len(got)-1] != "claude measured 115" {
		t.Errorf("at the end: %q", got)
	}
	n := len(m.reports(t))
	f.s.handleSampleUsage(ctx, &protocol.SampleUsageRequest{TaskId: id})
	if len(m.reports(t)) != n {
		t.Error("a task that has no run here was read")
	}

	// The agent deletes the old transcript; the task still used it.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	f.claudeSession(t, f.worktree(), "s2", usageLine("n1", 1))
	f.s.startUsage(id, f.repo, false)
	f.s.endUsage(ctx, id)
	if got := m.reports(t); got[len(got)-1] != "claude measured 116" {
		t.Errorf("after a resume: %q", got)
	}
}

// A read that failed leaves the last total marked as less than all of it; one
// that waited for others' reads is made all the same.
func TestUsageReadThatFailsOrWaits(t *testing.T) {
	f, id, _ := usageFixture(t)
	m := answeringServer(f.s.reg, true)
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	f.s.startUsage(id, f.repo, false)
	f.s.reg.usage.reading.Lock()
	read := make(chan struct{})
	go func() { f.s.reg.readUsage(context.Background(), f.task, log); close(read) }()
	time.Sleep(50 * time.Millisecond)
	f.s.reg.usage.reading.Unlock()
	<-read
	wantReports(t, "after the wait", m, "claude measured 5")

	stopping, cancel := context.WithCancel(context.Background())
	cancel()
	f.s.reg.readUsage(stopping, f.task, log)
	wantReports(t, "a runner that is stopping", m, "claude measured 5", "claude measured 5")
	if logs.Len() != 0 {
		t.Errorf("logged: %s", logs.String())
	}
	var last protocol.RunnerMessage
	if err := last.DecodeExact(m.sent[len(m.sent)-1][1:]); err != nil || !last.TaskUsage().Incomplete() {
		t.Errorf("the last total is not marked incomplete (%v)", err)
	}
	f.s.reg.readUsage(context.Background(), f.task, log)
	if err := last.DecodeExact(m.sent[len(m.sent)-1][1:]); err != nil || last.TaskUsage().Incomplete() {
		t.Errorf("a read after it is still marked incomplete (%v)", err)
	}
}

// Ended tasks are kept up to a bound, the oldest dropped; live and unsent ones
// are not counted.
func TestUsageOfEndedTasksIsBounded(t *testing.T) {
	u := &usageReports{tasks: map[string]*usageTrack{}}
	rows := []protocol.TaskUsage{{}}
	for i := 1; i <= usageEndedKept+3; i++ {
		u.tasks[fmt.Sprintf("ended%d", i)] = &usageTrack{rows: rows, ended: i}
	}
	u.tasks["live"] = &usageTrack{runs: 1}
	u.tasks["unsent"] = &usageTrack{rows: rows, unsent: true}
	u.tasks["empty"] = &usageTrack{ended: 99}
	u.forgetLocked()
	if len(u.tasks) != usageEndedKept+2 || u.tasks["ended3"] != nil || u.tasks["ended4"] == nil || u.tasks["live"] == nil || u.tasks["unsent"] == nil {
		t.Errorf("%d tasks kept", len(u.tasks))
	}
}

// Toward a server from before task_usage nothing is sent or read. A reading a
// lost connection kept back goes out on the next one, and every live task's
// is sent again to a server that may be a new process.
func TestUsageAcrossConnections(t *testing.T) {
	f, id, _ := usageFixture(t)
	ctx, log := context.Background(), slog.New(slog.DiscardHandler)
	old := answeringServer(f.s.reg, false)
	f.s.startUsage(id, f.repo, false)
	f.s.reg.readUsage(ctx, f.task, log)
	wantReports(t, "an old server", old)
	if len(old.sent) != 0 || f.s.reg.usage.tasks[f.task].state != nil {
		t.Errorf("an old server: %d messages, state %q", len(old.sent), f.s.reg.usage.tasks[f.task].state)
	}

	m := answeringServer(f.s.reg, true)
	f.s.reg.readUsage(ctx, f.task, log)
	again := answeringServer(f.s.reg, true)
	f.s.reg.resendUsage(log)
	wantReports(t, "the first connection", m, "claude measured 5")
	wantReports(t, "the next one", again, "claude measured 5")

	// The run ends between two connections.
	f.s.reg.setSender(nil)
	gone := &mockSender{}
	f.s.reg.setSender(gone) // connected, its hello not answered yet
	f.s.endUsage(ctx, id)
	wantReports(t, "before the hello is answered", gone)
	if len(f.s.reg.usage.tasks) != 1 {
		t.Fatal("a reading not sent was dropped")
	}
	last := answeringServer(f.s.reg, true)
	f.s.reg.resendUsage(log)
	wantReports(t, "after it", last, "claude measured 5")
	// That connection may have died with the reading on it.
	next := answeringServer(f.s.reg, true)
	f.s.reg.resendUsage(log)
	wantReports(t, "an ended task's, on the one after", next, "claude measured 5")
}

// A task in a shared directory is said to be, unread; one whose agent records
// no counts likewise; a failed read sends nothing rather than a 0.
func TestUsageThatHasNoNumbers(t *testing.T) {
	f, id, _ := usageFixture(t)
	ctx := context.Background()
	m := answeringServer(f.s.reg, true)
	f.claudeSession(t, f.repo, "other", usageLine("x", 1))
	f.s.startUsage(id, f.repo, true)
	f.s.endUsage(ctx, id)
	wantReports(t, "shared", m, " shared_directory 0")

	f.s.TranscriptHelper = fakeHelper(t, `cat >/dev/null; echo '{"v":1,"status":"ok","usage":{"read_ns":1,"sessions":[{"agent":"kiro","id":"k","unsupported":true}]}}'`+"\n")
	m = answeringServer(f.s.reg, true)
	f.s.startUsage(id, f.repo, false)
	f.s.endUsage(ctx, id)
	wantReports(t, "unsupported", m, "kiro agent_unsupported 0")

	f.s.TranscriptHelper = filepath.Join(t.TempDir(), "none")
	m = answeringServer(f.s.reg, true)
	f.s.reg.usage.tasks = nil
	f.s.startUsage(id, f.repo, false)
	f.s.endUsage(ctx, id)
	wantReports(t, "no helper", m)
	if len(f.s.reg.usage.tasks) != 0 {
		t.Error("an ended task whose read failed is kept")
	}
}

// A task whose agent leaves no transcript (bash) reports nothing, and that is
// no failure to log.
func TestUsageWithoutASession(t *testing.T) {
	f, id, _ := usageFixture(t)
	if err := os.RemoveAll(filepath.Join(f.claude, "projects")); err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	f.s.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	m := answeringServer(f.s.reg, true)
	f.s.startUsage(id, f.repo, false)
	f.s.endUsage(context.Background(), id)
	wantReports(t, "no session", m)
	if logs.Len() != 0 {
		t.Errorf("logged: %s", logs.String())
	}
}

// One report is one datagram, whatever the agent's name.
func TestTaskUsageFitsADatagram(t *testing.T) {
	big := protocol.TokenCounts{Requests: 1 << 63, InputTokens: 1 << 63, OutputTokens: 1 << 63, CacheReadTokens: 1 << 63, CacheCreationTokens: 1 << 63}
	u := protocol.TaskUsage{Status: protocol.TaskUsageStatus_Measured, ReadAt: 1 << 63, Total: big, Subagents: big}
	if !u.SetAgent([]byte(strings.Repeat("a", 255))) {
		t.Fatal("255 bytes refused")
	}
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_TaskUsage}
	m.SetTaskUsage(u)
	if n := len(m.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)})); n > 1170 {
		t.Errorf("%d bytes", n)
	}
}
