package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// deliveryIssue is an issue running task, decided with deliver d.
func deliveryIssue(t *testing.T, s *Server, task string, d protocol.IssueDeliver) string {
	t.Helper()
	return putIssue(t, s, Issue{State: protocol.IssueState_Running, TaskIDs: []string{task},
		Decision: &IssueDecision{Proposal: -1, Text: "go", Deliver: d, At: issueNow.Add(-time.Minute)}})
}

// fakeDelivery answers the delivery check with dirty / err and counts the calls.
type fakeDelivery struct {
	mu    sync.Mutex
	calls int
	dirty []string
	err   error
}

func (f *fakeDelivery) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func installDelivery(s *Server, f *fakeDelivery) {
	s.iss.deliveryRetry = time.Millisecond
	s.iss.deliveryDirty = func(string) ([]string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls++
		return f.dirty, f.err
	}
}

// waitClosed waits for the asynchronous check to close the issue.
func waitClosed(t *testing.T, s *Server, id string) Issue {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if i := getIssue(t, s, id); i.State == protocol.IssueState_Closed {
			return i
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("issue %s still %v", id, getIssue(t, s, id).State)
	return Issue{}
}

func TestDeliveryCheckOnSucceededEnd(t *testing.T) {
	task := strings.Repeat("cd", 16)
	for _, c := range []struct {
		name       string
		deliver    protocol.IssueDeliver
		dirty      []string
		err        error
		wantReason protocol.IssueCloseReason
		wantCalls  int
		wantNote   string
	}{
		{"commit, dirty", protocol.IssueDeliver_Commit, []string{"a.go", "b.go"}, nil, protocol.IssueCloseReason_Unfinished, 1, "uncommitted changes remain (2): a.go, b.go"},
		{"land, dirty", protocol.IssueDeliver_Land, []string{"x"}, nil, protocol.IssueCloseReason_Unfinished, 1, "uncommitted changes remain (1): x"},
		{"commit, clean", protocol.IssueDeliver_Commit, nil, nil, protocol.IssueCloseReason_TaskSucceeded, 1, ""},
		{"none is not checked", protocol.IssueDeliver_None, []string{"a.go"}, nil, protocol.IssueCloseReason_TaskSucceeded, 0, ""},
		{"no answer", protocol.IssueDeliver_Commit, nil, errors.New("the task's runner is offline"), protocol.IssueCloseReason_TaskSucceeded,
			issueDeliveryAttempts, "uncommitted changes not checked: the task's runner is offline"},
		{"no worktree", protocol.IssueDeliver_Commit, nil, errIssueDeliveryNoWorktree, protocol.IssueCloseReason_TaskSucceeded,
			1, "uncommitted changes not checked: the task ran without a worktree of its own"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newIssueServer(t, t.TempDir())
			f := &fakeDelivery{dirty: c.dirty, err: c.err}
			installDelivery(s, f)
			id := deliveryIssue(t, s, task, c.deliver)
			s.issueTaskEvent(endedEvent(task, protocol.TaskStatus_Succeeded))
			i := waitClosed(t, s, id)
			if i.CloseReason != c.wantReason {
				t.Errorf("close reason = %v, want %v", i.CloseReason, c.wantReason)
			}
			if n := f.count(); n != c.wantCalls {
				t.Errorf("checks = %d, want %d", n, c.wantCalls)
			}
			wantKinds(t, i, protocol.IssueHistoryKind_Ended)
			msg := i.History[0].Message
			if c.wantNote == "" && strings.Contains(msg, "uncommitted") || c.wantNote != "" && !strings.HasSuffix(msg, "; "+c.wantNote) {
				t.Errorf("ended entry = %q, want the note %q", msg, c.wantNote)
			}
		})
	}
}

// Only a succeeded end is checked: failed and cancelled already say the task
// did not finish.
func TestDeliveryCheckOnlyOnSuccess(t *testing.T) {
	task := strings.Repeat("cd", 16)
	for _, st := range []protocol.TaskStatus{protocol.TaskStatus_Failed, protocol.TaskStatus_Cancelled} {
		s := newIssueServer(t, t.TempDir())
		f := &fakeDelivery{dirty: []string{"a.go"}}
		installDelivery(s, f)
		id := deliveryIssue(t, s, task, protocol.IssueDeliver_Commit)
		s.issueTaskEvent(endedEvent(task, st))
		if i := getIssue(t, s, id); i.State != protocol.IssueState_Closed || i.CloseReason == protocol.IssueCloseReason_Unfinished {
			t.Errorf("%v: issue = %v / %v", st, i.State, i.CloseReason)
		}
		if n := f.count(); n != 0 {
			t.Errorf("%v: checked %d times", st, n)
		}
	}
}

// The final status after a provisional cancel is checked too: a run the
// harness ends at a turn end is Cancelled first, then Succeeded.
func TestDeliveryCheckAfterACancel(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	installDelivery(s, &fakeDelivery{dirty: []string{"half.go"}})
	task := strings.Repeat("cd", 16)
	id := deliveryIssue(t, s, task, protocol.IssueDeliver_Commit)
	s.issueTaskEvent(endedEvent(task, protocol.TaskStatus_Cancelled))
	first := endedEvent(task, protocol.TaskStatus_Succeeded)
	first.Run = 1
	s.issueTaskEvent(first)
	deadline := time.Now().Add(5 * time.Second)
	for getIssue(t, s, id).CloseReason != protocol.IssueCloseReason_Unfinished {
		if time.Now().After(deadline) {
			t.Fatalf("close reason = %v, want unfinished", getIssue(t, s, id).CloseReason)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A task found succeeded at server start is checked as well, once the pass is over.
func TestDeliveryCheckAtServerStart(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	installDelivery(s, &fakeDelivery{dirty: []string{"a.go"}})
	task := s.tasks.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Issue), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_FileRead, Scope: authority.DefaultScope()}, "claude")
	s.tasks.Finish(task, 0, nil)
	id := deliveryIssue(t, s, task, protocol.IssueDeliver_Commit)
	s.startIssues()
	i := waitClosed(t, s, id)
	if i.CloseReason != protocol.IssueCloseReason_Unfinished || !strings.Contains(i.History[0].Message, "found ended at server start; uncommitted") {
		t.Errorf("issue = %v %+v", i.CloseReason, i.History)
	}
}

func TestIssueDirtyNoteBoundsThePaths(t *testing.T) {
	got := issueDirtyNote([]string{"1", "2", "3", "4", "5", "6", "7"})
	if got != "uncommitted changes remain (7): 1, 2, 3, 4, 5, ..." {
		t.Errorf("note = %q", got)
	}
}

func TestDecideStoresDeliverAndSaysItInThePrompt(t *testing.T) {
	dir := t.TempDir()
	s := newIssueServer(t, dir)
	id := putIssue(t, s, Issue{})
	in := decideInput(t, s, -1, "go")
	in.Deliver = protocol.IssueDeliver_Land
	task, st, msg := s.decideIssue(id, in)
	if st != protocol.IssueStatus_Ok {
		t.Fatalf("decide: %v %q", st, msg)
	}
	i := getIssue(t, s, id)
	if i.Decision.Deliver != protocol.IssueDeliver_Land {
		t.Errorf("decision deliver = %v", i.Decision.Deliver)
	}
	if i.History[0].Kind != protocol.IssueHistoryKind_Decided || i.History[0].Message != "deliver: land" {
		t.Errorf("decided entry = %+v", i.History[0])
	}
	e, _ := s.tasks.Get(task)
	if !strings.Contains(e.Prompt, "\nDelivery: land. ") {
		t.Errorf("prompt has no land delivery:\n%s", e.Prompt)
	}
	// The file keeps it by name, and a reload reads it back.
	raw, _ := os.ReadFile(filepath.Join(dir, "issues.json"))
	if !strings.Contains(string(raw), `"deliver": "land"`) {
		t.Errorf("issues.json:\n%s", raw)
	}
	re, err := LoadIssueStore(filepath.Join(dir, "issues.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := re.Get(id); got.Decision.Deliver != protocol.IssueDeliver_Land {
		t.Errorf("reloaded deliver = %v", got.Decision.Deliver)
	}
}

// A decision written before deliver existed reads as none: its prompt said
// nothing about delivery, so its end is not checked.
func TestIssueFileWithoutDeliverReadsAsNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "issues.json")
	file := `{"version":1,"issues":[{"id":"` + strings.Repeat("ab", 16) + `","state":"running","close_reason":"none",` +
		`"decision":{"proposal":-1,"text":"go","by_kind":0,"by":"","at":"2026-12-09T10:00:00Z"},"task_ids":["` + strings.Repeat("cd", 16) + `"]}]}`
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := LoadIssueStore(path)
	if err != nil {
		t.Fatal(err)
	}
	i, _ := st.Get(strings.Repeat("ab", 16))
	if i.Decision == nil || i.Decision.Deliver != protocol.IssueDeliver_None {
		t.Errorf("decision = %+v", i.Decision)
	}
	bad := strings.Replace(file, `"text":"go"`, `"text":"go","deliver":"ship"`, 1)
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadIssueStore(path); err == nil || !strings.Contains(err.Error(), "ship") {
		t.Errorf("an unknown deliver loaded: %v", err)
	}
}

func TestIssueDeliverySectionPerDeliver(t *testing.T) {
	for d, want := range map[protocol.IssueDeliver]string{
		protocol.IssueDeliver_None:   "Delivery: none. This is an investigation",
		protocol.IssueDeliver_Commit: "Delivery: commit. ",
		protocol.IssueDeliver_Land:   "Delivery: land. ",
	} {
		got := issueDeliverySection(d)
		if !strings.HasPrefix(got, want) {
			t.Errorf("%v: %q", d, got)
		}
		checked := strings.Contains(got, "unfinished")
		if checked != issueDeliveryChecked(d) {
			t.Errorf("%v: the section says checked=%v, the check runs=%v", d, checked, issueDeliveryChecked(d))
		}
	}
}

// The handler: a request naming no deliver decides commit; a named one is
// passed on; a value the enum lacks is refused.
func TestIssueDecideHandlerDeliver(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	send := func(tweak func(*protocol.IssueDecideRequest)) protocol.IssueResponse {
		id := issueHex(e.newIssue(t, op, "t", "b", "").Id)
		req := protocol.IssueDecideRequest{Id: issueIDOf(t, id)}
		req.BodyStreamId = issueBodyID
		if tweak != nil {
			tweak(&req)
		}
		return issueResp(t, e.send(t, op, protocol.TaskControlKind_IssueDecide,
			func(r *protocol.TaskControlRequest) { r.SetIssueDecide(req) }, issueBody("", "", "", "go")))
	}
	if r := send(nil); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("decide: %v %q", r.Status, r.Message)
	}
	if r := send(func(r *protocol.IssueDecideRequest) {
		r.SetDeliverPresent(true)
		r.SetDeliver(protocol.IssueDeliver_None)
	}); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("decide --deliver none: %v %q", r.Status, r.Message)
	}
	if r := send(func(r *protocol.IssueDecideRequest) {
		r.SetDeliverPresent(true)
		r.SetDeliver(protocol.IssueDeliver(9))
	}); r.Status != protocol.IssueStatus_BadBody {
		t.Errorf("an unknown deliver: %v, want bad_body", r.Status)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 2 || e.decided[0].Deliver != protocol.IssueDeliver_Commit || e.decided[1].Deliver != protocol.IssueDeliver_None {
		t.Errorf("decide inputs = %+v, want commit (the default) then none", e.decided)
	}
}

// The check runs off the hook's goroutine: issueTaskEvent (called from the
// TaskStore's event hook) returns while the runner has not answered, and the
// start-up pass returns while a check it queued is still waiting.
func TestDeliveryCheckDoesNotBlockTheHook(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	release := make(chan struct{})
	s.iss.deliveryDirty = func(string) ([]string, error) { <-release; return nil, nil }
	task := strings.Repeat("cd", 16)
	id := deliveryIssue(t, s, task, protocol.IssueDeliver_Commit)

	returned := make(chan struct{})
	go func() { s.issueTaskEvent(endedEvent(task, protocol.TaskStatus_Succeeded)); close(returned) }()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("issueTaskEvent waited for the delivery check")
	}
	if i := getIssue(t, s, id); i.State != protocol.IssueState_Running {
		t.Errorf("before the answer: %v, want running", i.State)
	}

	s2 := newIssueServer(t, t.TempDir())
	s2.iss.deliveryDirty = s.iss.deliveryDirty
	t2 := s2.tasks.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Issue), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_FileRead, Scope: authority.DefaultScope()}, "claude")
	s2.tasks.Finish(t2, 0, nil)
	deliveryIssue(t, s2, t2, protocol.IssueDeliver_Commit)
	started := make(chan struct{})
	go func() { s2.startIssues(); close(started) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("startIssues waited for the delivery check")
	}
	close(release)
	if i := waitClosed(t, s, id); i.CloseReason != protocol.IssueCloseReason_TaskSucceeded {
		t.Errorf("after a clean answer: %v", i.CloseReason)
	}
}
