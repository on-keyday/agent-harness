package server

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func (e *issueEnv) landedByTask(t *testing.T, conn *fakeConn, task, commit string) protocol.TaskControlResponse {
	t.Helper()
	return e.send(t, conn, protocol.TaskControlKind_IssueLanded, func(r *protocol.TaskControlRequest) {
		var l protocol.IssueLandedRequest
		l.SetTaskPresent(true)
		l.SetTaskId(taskIDFromHex(task))
		l.SetCommit([]byte(commit))
		r.SetIssueLanded(l)
	}, nil)
}

func (e *issueEnv) landed(t *testing.T, id string) []IssueHistoryEntry {
	t.Helper()
	i, _, ok := e.store.GetAny(id)
	if !ok {
		t.Fatalf("issue %s is gone", id)
	}
	var out []IssueHistoryEntry
	for _, h := range i.History {
		if h.Kind == protocol.IssueHistoryKind_Landed {
			out = append(out, h)
		}
	}
	return out
}

// ranIssue is an issue whose decision started task, and whose run ended.
func (e *issueEnv) ranIssue(t *testing.T, filer, task string) string {
	t.Helper()
	id := e.seedIssue(t, "ran", filer)
	e.linkTask(t, id, task)
	if err := e.store.Update(id, func(i *Issue) error {
		i.State, i.CloseReason = protocol.IssueState_Closed, protocol.IssueCloseReason_TaskSucceeded
		i.History = hist(protocol.IssueHistoryKind_Filed, 0, protocol.IssueHistoryKind_Decided, 1,
			protocol.IssueHistoryKind_Started, 2, protocol.IssueHistoryKind_Ended, 9)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// The operator reports a landing by the task: one entry, with the server's
// time, the commit and the run's task; nothing else about the issue changes,
// and a repeat keeps the first.
func TestIssueLandedRecordsOnePerRun(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	task := newTaskID()
	id := e.ranIssue(t, "", task)
	before, _ := e.store.Get(id)

	if r := issueResp(t, e.landedByTask(t, op, task, "0123abcd")); r.Status != protocol.IssueStatus_Ok || len(r.Message) != 0 || issueHex(r.Id) != id {
		t.Fatalf("landed: %v %q on %s", r.Status, r.Message, issueHex(r.Id))
	}
	got := e.landed(t, id)
	if len(got) != 1 || !got[0].At.Equal(issueNow) || got[0].Message != "commit 0123abcd" || got[0].TaskID != task {
		t.Fatalf("history = %+v", got)
	}
	after, _ := e.store.Get(id)
	if after.State != before.State || after.CloseReason != before.CloseReason || !after.EditedAt.Equal(before.EditedAt) {
		t.Errorf("the landing changed the issue: %+v", after)
	}
	if len(e.changed) != 1 || e.changed[0] != id {
		t.Errorf("changed = %v, want the watchers told once", e.changed)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueLanded, id)); r.Status != protocol.IssueStatus_Ok || !strings.Contains(string(r.Message), "already reported") {
		t.Errorf("a repeat: %v %q", r.Status, r.Message)
	}
	if got := e.landed(t, id); len(got) != 1 {
		t.Errorf("a repeat added an entry: %+v", got)
	}
	// Another run may land again.
	if err := e.store.Update(id, func(i *Issue) error {
		i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Started, At: statsAt(20)})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueLanded, id)); r.Status != protocol.IssueStatus_Ok || len(e.landed(t, id)) != 2 {
		t.Errorf("the next run's landing: %v, %d entries, want 2", r.Status, len(e.landed(t, id)))
	}
}

func TestIssueLandedRefusals(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	never := e.seedIssue(t, "never ran", "")
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueLanded, never)); r.Status != protocol.IssueStatus_NoRun {
		t.Errorf("an issue no decision started: %v, want no_run", r.Status)
	}
	if r := issueResp(t, e.landedByTask(t, op, newTaskID(), "")); r.Status != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("a task of no issue: %v, want no_such_issue", r.Status)
	}
	task := newTaskID()
	id := e.ranIssue(t, "", task)
	for _, bad := range []string{"HEAD", "0123ABCD", "ab\ncd", strings.Repeat("a", 65)} {
		if r := issueResp(t, e.landedByTask(t, op, task, bad)); r.Status != protocol.IssueStatus_BadBody {
			t.Errorf("commit %q: %v, want bad_body", bad, r.Status)
		}
	}
	if got := e.landed(t, id); len(got) != 0 {
		t.Errorf("a refused landing was recorded: %+v", got)
	}
}

// An archived issue takes a landing, stays archived, and both survive a reload.
func TestIssueLandedOnAnArchivedIssueIsSaved(t *testing.T) {
	e := newIssueEnv(t)
	path := filepath.Join(t.TempDir(), "issues.json")
	st, err := LoadIssueStore(path)
	if err != nil {
		t.Fatal(err)
	}
	e.store, e.h.Issues.Store = st, st
	op := e.operator()
	task := newTaskID()
	id := e.ranIssue(t, "", task)
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueArchive, id)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("archive: %v", r.Status)
	}
	if r := issueResp(t, e.landedByTask(t, op, task, "")); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("landed on an archived issue: %v %q", r.Status, r.Message)
	}
	again, err := LoadIssueStore(path)
	if err != nil {
		t.Fatal(err)
	}
	e.store = again
	if _, archived, ok := again.GetAny(id); !ok || !archived || len(e.landed(t, id)) != 1 {
		t.Errorf("after a reload: present %v, archived %v, landings %+v", ok, archived, e.landed(t, id))
	}
}

// issue_edit within its scope, or the task on its own issue with no bit.
func TestIssueLandedNeedsIssueEditExceptOnTheOwnIssue(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, task := e.agent(t, 0, "")
	own, other := e.ranIssue(t, "", task), e.ranIssue(t, "", newTaskID())
	if r := issueResp(t, e.byID(t, conn, protocol.TaskControlKind_IssueLanded, own)); r.Status != protocol.IssueStatus_Ok || len(e.landed(t, own)) != 1 {
		t.Fatalf("the task's own issue: %v", r.Status)
	}
	denied := func(conn *fakeConn, what string) {
		t.Helper()
		resp := e.byID(t, conn, protocol.TaskControlKind_IssueLanded, other)
		if pd := resp.PermissionDenied(); resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil || pd.RequiredCap != issueEditBit {
			t.Errorf("%s: %+v, want permission_denied issue_edit", what, resp)
		}
	}
	denied(conn, "another issue with no bit")
	decider, _ := e.agent(t, protocol.Capability_IssueDecide|protocol.Capability_IssueView, "")
	denied(decider, "issue_decide and issue_view")

	// issue_edit reaches the issues its scope reaches, and no others.
	editor, editorID := e.agent(t, issueEditBit, "")
	if r := issueResp(t, e.byID(t, editor, protocol.TaskControlKind_IssueLanded, other)); r.Status != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("an out-of-reach issue with issue_edit: %v, want no_such_issue", r.Status)
	}
	if got := e.landed(t, other); len(got) != 0 {
		t.Errorf("a refused landing was recorded: %+v", got)
	}
	mine := e.ranIssue(t, editorID, newTaskID())
	if r := issueResp(t, e.byID(t, editor, protocol.TaskControlKind_IssueLanded, mine)); r.Status != protocol.IssueStatus_Ok {
		t.Errorf("the editor's own filing: %v", r.Status)
	}
}

// The stats row carries the history as kinds and times without the edits, and
// says when the oldest entries are gone.
func TestIssueStatsRowCarriesTheHistory(t *testing.T) {
	i := Issue{Title: "a title", Key: "bug:x", State: protocol.IssueState_Closed, CloseReason: protocol.IssueCloseReason_TaskSucceeded,
		CreatedAt: statsAt(0), Decision: &IssueDecision{Deliver: protocol.IssueDeliver_Land},
		History: hist(protocol.IssueHistoryKind_Filed, 0, protocol.IssueHistoryKind_Edited, 1, protocol.IssueHistoryKind_Proposed, 2,
			protocol.IssueHistoryKind_Decided, 3, protocol.IssueHistoryKind_Started, 4, protocol.IssueHistoryKind_Ended, 5, protocol.IssueHistoryKind_Landed, 6)}
	r := issueStatsRow(i)
	var got []protocol.IssueHistoryKind
	for _, e := range r.Events {
		got = append(got, e.Kind)
	}
	want := []protocol.IssueHistoryKind{protocol.IssueHistoryKind_Filed, protocol.IssueHistoryKind_Decided, protocol.IssueHistoryKind_Started,
		protocol.IssueHistoryKind_Ended, protocol.IssueHistoryKind_Landed}
	if len(got) != len(want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	for n := range want {
		if got[n] != want[n] {
			t.Fatalf("events %v, want %v", got, want)
		}
	}
	if r.Events[4].At != unixNano(statsAt(6)) || r.HistoryTrimmed() || string(r.Key) != "bug:x" || len(r.Title) != 0 ||
		r.CloseReason != protocol.IssueCloseReason_TaskSucceeded || r.Deliver() == nil || *r.Deliver() != protocol.IssueDeliver_Land {
		t.Errorf("closed row: %+v", r)
	}
	// Enough edits push the filing out of the 50 kept.
	i.State = protocol.IssueState_Open
	i.Decision = nil
	for n := 0; n < issueHistoryMax; n++ {
		i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Edited, At: statsAt(10 + n)})
	}
	if r := issueStatsRow(i); !r.HistoryTrimmed() || r.DecisionPresent() || string(r.Title) != "a title" {
		t.Errorf("trimmed open row: trimmed %v decision %v title %q", r.HistoryTrimmed(), r.DecisionPresent(), r.Title)
	}
}

// A task whose run is no longer the issue's newest speaks for neither: named, it
// is refused, and its own issue is no longer one it reports on without a bit.
func TestIssueLandedByAnEarlierRunsTask(t *testing.T) {
	e := newCapsReqEnv(t)
	op := e.operator()
	conn, first := e.agent(t, 0, "")
	id := e.ranIssue(t, "", first)
	second := newTaskID()
	if err := e.store.Update(id, func(i *Issue) error {
		i.TaskIDs = append(i.TaskIDs, second)
		i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Started, At: statsAt(20), TaskID: second})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := issueResp(t, e.landedByTask(t, op, first, "")); r.Status != protocol.IssueStatus_NoRun || !strings.Contains(string(r.Message), second[:8]) {
		t.Errorf("--task with the earlier run's task: %v %q, want no_run naming %s", r.Status, r.Message, second[:8])
	}
	if r := e.byID(t, conn, protocol.TaskControlKind_IssueLanded, id); r.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Errorf("the earlier task with no bit: %v, want permission_denied", r.Kind)
	}
	if got := e.landed(t, id); len(got) != 0 {
		t.Fatalf("recorded on the wrong run: %+v", got)
	}
	if r := issueResp(t, e.landedByTask(t, op, second, "")); r.Status != protocol.IssueStatus_Ok || len(e.landed(t, id)) != 1 {
		t.Errorf("the newest run's task: %v %q", r.Status, r.Message)
	}
}

// An end the server only found when it started again has no time of its own.
func TestIssueStatsRowLeavesOutTheTimeOfAnUnseenEnd(t *testing.T) {
	for msg, seen := range map[string]bool{"ProcessExit": true, issueEndPruned: false, issueEndFoundAtStart: false, issueEndFoundAtStart + "; uncommitted changes not checked: x": false} {
		i := Issue{State: protocol.IssueState_Closed, CreatedAt: statsAt(0), History: hist(protocol.IssueHistoryKind_Filed, 0, protocol.IssueHistoryKind_Ended, 5)}
		i.History[1].Message = msg
		r := issueStatsRow(i)
		if got := r.Events[1].At != 0; got != seen || r.ClosedAt != unixNano(statsAt(5)) {
			t.Errorf("%q: event at %d, closed at %d; want a time: %v", msg, r.Events[1].At, r.ClosedAt, seen)
		}
	}
}

// A task reused for a second issue is still the first one's newest run, but
// speaks with no bit only for the issue its row names now.
func TestIssueLandedByAReusedTask(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, task := e.agent(t, 0, "")
	before := e.ranIssue(t, "", task)
	now := e.ranIssue(t, "", task)
	if err := e.store.Update(now, func(i *Issue) error {
		i.TaskRuns = []uint32{2}
		// Its start is what makes it the task's current issue.
		i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Started, At: i.CreatedAt.Add(time.Hour), TaskID: task})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if id, ok := e.store.IssueOfTask(task); !ok || id != now {
		t.Fatalf("the task's row names %q, want the second issue %q", id, now)
	}
	if r := e.byID(t, conn, protocol.TaskControlKind_IssueLanded, before); r.Kind != protocol.TaskControlKind_PermissionDenied || len(e.landed(t, before)) != 0 {
		t.Errorf("the issue before, with no bit: %v, recorded %d; want permission_denied and none", r.Kind, len(e.landed(t, before)))
	}
	if r := issueResp(t, e.byID(t, conn, protocol.TaskControlKind_IssueLanded, now)); r.Status != protocol.IssueStatus_Ok || len(e.landed(t, now)) != 1 {
		t.Errorf("the issue it has now: %v", r.Status)
	}
}
