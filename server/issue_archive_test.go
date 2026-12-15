package server

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The issue archive (docs/superpowers/specs/2026-12-16-issue-archive-design.md).

// closedIssue is an issue closed at `at`, with the history entry issueClosedAt
// reads.
func closedIssue(title, key string, at time.Time) Issue {
	i := testIssue(title, key)
	i.State, i.CloseReason, i.EditedAt = protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped, at
	i.History = []IssueHistoryEntry{{Kind: protocol.IssueHistoryKind_Closed, At: at}}
	return i
}

func isClosed(i Issue) bool { return i.State == protocol.IssueState_Closed }

func TestIssueArchiveMovesOnlyClosed(t *testing.T) {
	st, _ := LoadIssueStore("")
	open, _ := st.Add(testIssue("open", ""))
	closed, _ := st.Add(closedIssue("closed", "", time.Now()))
	if err := st.Archive(open.ID, isClosed); !errors.Is(err, ErrIssueNotArchivable) {
		t.Fatalf("archive of an open issue: %v, want ErrIssueNotArchivable", err)
	}
	if _, ok := st.Get(open.ID); !ok {
		t.Fatal("the refused archive removed the issue from the live list")
	}
	// the control: the same call on a closed issue moves it
	if err := st.Archive(closed.ID, isClosed); err != nil {
		t.Fatalf("archive of a closed issue: %v", err)
	}
	if _, ok := st.Get(closed.ID); ok {
		t.Error("the archived issue is still in the live list")
	}
	if i, archived, ok := st.GetAny(closed.ID); !ok || !archived || i.Title != "closed" {
		t.Errorf("GetAny = %+v archived=%v ok=%v, want the archived issue", i, archived, ok)
	}
	if got := st.ListArchived(); len(got) != 1 || got[0].ID != closed.ID {
		t.Errorf("ListArchived = %+v, want only the archived issue", got)
	}
	if got := st.List(); len(got) != 1 || got[0].ID != open.ID {
		t.Errorf("List = %+v, want only the open issue", got)
	}
}

// A8/A7: an archived issue's key still answers `exists`, or a watcher files the
// same finding again the day after it was archived.
func TestIssueArchivedKeyStillAnswersExists(t *testing.T) {
	st, _ := LoadIssueStore("")
	a, _ := st.Add(closedIssue("flaky", "flaky:X", time.Now()))
	if err := st.Archive(a.ID, isClosed); err != nil {
		t.Fatal(err)
	}
	var exists *ErrIssueKeyExists
	if _, err := st.Add(testIssue("again", "flaky:X")); !errors.As(err, &exists) || exists.ID != a.ID {
		t.Fatalf("add of an archived key: %v, want ErrIssueKeyExists naming %s", err, a.ID)
	}
	if i, ok := st.ByKey("flaky:X"); !ok || i.ID != a.ID {
		t.Errorf("ByKey = %+v %v, want the archived issue", i, ok)
	}
	// the control: once the archived issue is removed the key is free
	if err := st.RemoveArchived(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Add(testIssue("again", "flaky:X")); err != nil {
		t.Errorf("add after the archived issue was removed: %v", err)
	}
}

func TestIssueArchiveDueByAge(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	st, _ := LoadIssueStore("")
	old, _ := st.Add(closedIssue("old", "", now.Add(-8*24*time.Hour)))
	young, _ := st.Add(closedIssue("young", "", now.Add(-6*24*time.Hour)))
	open := testIssue("open and old", "")
	open.CreatedAt = now.Add(-30 * 24 * time.Hour)
	openAdded, _ := st.Add(open)
	running := testIssue("running", "")
	running.State = protocol.IssueState_Running
	runAdded, _ := st.Add(running)

	// the control: before anything is a week old, nothing moves
	if moved, err := st.ArchiveDue(now.Add(-3 * 24 * time.Hour)); err != nil || len(moved) != 0 {
		t.Fatalf("sweep at an earlier time moved %v (err %v), want nothing", moved, err)
	}
	moved, err := st.ArchiveDue(now)
	if err != nil || len(moved) != 1 || moved[0] != old.ID {
		t.Fatalf("sweep moved %v (err %v), want only the issue closed 8 days ago", moved, err)
	}
	for _, id := range []string{young.ID, openAdded.ID, runAdded.ID} {
		if _, ok := st.Get(id); !ok {
			t.Errorf("issue %s left the live list: only a closed issue past its week is archived", id)
		}
	}
}

// A live list at its cap makes room by the sweep's rule before it refuses.
func TestIssueAddAtTheCapArchivesDueIssuesFirst(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	fill := func(closedAgo time.Duration) *IssueStore {
		st, _ := LoadIssueStore("")
		st.now = func() time.Time { return now }
		for n := 0; n < issueMax; n++ {
			if _, err := st.Add(closedIssue("c", "", now.Add(-closedAgo))); err != nil {
				t.Fatal(err)
			}
		}
		return st
	}
	// the control: closed yesterday, nothing is due, the store is full
	if _, err := fill(24 * time.Hour).Add(testIssue("new", "")); !errors.Is(err, ErrIssueFull) {
		t.Fatalf("add to a full store of recent closed issues: %v, want ErrIssueFull", err)
	}
	st := fill(8 * 24 * time.Hour)
	if _, err := st.Add(testIssue("new", "")); err != nil {
		t.Fatalf("add to a full store of issues closed a week ago: %v, want it to archive them and succeed", err)
	}
	if n := len(st.ListArchived()); n != issueMax {
		t.Errorf("archive holds %d, want %d", n, issueMax)
	}
}

func TestIssueArchiveFileRoundTripAndKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "issues.json")
	st, err := LoadIssueStore(path)
	if err != nil {
		t.Fatal(err)
	}
	keep, _ := st.Add(testIssue("keep", ""))
	gone, _ := st.Add(closedIssue("gone", "k1", time.Now()))
	if err := st.Archive(gone.ID, isClosed); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, issueArchiveFileName)); err != nil {
		t.Fatalf("the archive file was not written: %v", err)
	}
	back, err := LoadIssueStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := back.Get(keep.ID); !ok {
		t.Error("the live issue did not survive a reload")
	}
	if _, archived, ok := back.GetAny(gone.ID); !ok || !archived {
		t.Errorf("the archived issue after a reload: archived=%v ok=%v", archived, ok)
	}
	if _, ok := back.Get(gone.ID); ok {
		t.Error("the archived issue came back into the live list")
	}
	if _, err := back.Add(testIssue("dup", "k1")); err == nil {
		t.Error("a key archived before a reload was free after it")
	}
}

// A crash between the two writes of a move leaves the issue in both files; Load
// keeps the archived copy (the move back is lost, the issue is not).
func TestIssueLoadKeepsTheArchivedCopyOfAnIdInBothFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "issues.json")
	st, _ := LoadIssueStore(path)
	a, _ := st.Add(closedIssue("both", "", time.Now()))
	before, err := os.ReadFile(path) // issues.json while the issue is still live
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Archive(a.ID, isClosed); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, before, 0o600); err != nil { // the live write that never happened
		t.Fatal(err)
	}
	back, err := LoadIssueStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := back.Get(a.ID); ok {
		t.Error("an id in both files is live after Load")
	}
	if _, archived, ok := back.GetAny(a.ID); !ok || !archived {
		t.Errorf("the archived copy is gone: archived=%v ok=%v", archived, ok)
	}
}

func TestIssueArchiveSaveFailureRestores(t *testing.T) {
	st, _ := LoadIssueStore(filepath.Join(t.TempDir(), "issues.json"))
	a, _ := st.Add(closedIssue("c", "", time.Now()))
	good := st.writeFn
	fail := errors.New("disk full")
	st.writeFn = func(string, []byte) error { return fail }
	if err := st.Archive(a.ID, isClosed); !errors.Is(err, fail) {
		t.Fatalf("archive with a failing write: %v, want the write error", err)
	}
	if _, ok := st.Get(a.ID); !ok {
		t.Error("a failed archive removed the issue from the live list")
	}
	if len(st.ListArchived()) != 0 {
		t.Error("a failed archive left the issue in the archive")
	}
	st.writeFn = good
	if err := st.Archive(a.ID, isClosed); err != nil {
		t.Errorf("the control, the same archive with a working write: %v", err)
	}
}

func TestIssueUnarchive(t *testing.T) {
	st, _ := LoadIssueStore("")
	a, _ := st.Add(closedIssue("c", "", time.Now()))
	if err := st.Unarchive(a.ID); !errors.Is(err, ErrIssueNotFound) {
		t.Fatalf("unarchive of a live issue: %v, want ErrIssueNotFound", err)
	}
	if err := st.Archive(a.ID, isClosed); err != nil {
		t.Fatal(err)
	}
	if err := st.Unarchive(a.ID); err != nil {
		t.Fatalf("unarchive: %v", err)
	}
	if i, ok := st.Get(a.ID); !ok || i.State != protocol.IssueState_Closed {
		t.Errorf("after unarchive: %+v %v, want the issue live and closed", i, ok)
	}
	if len(st.ListArchived()) != 0 {
		t.Error("the issue is in both sets")
	}
}

func TestIssueUnarchiveRefusedWhenTheLiveListIsFull(t *testing.T) {
	st, _ := LoadIssueStore("")
	a, _ := st.Add(closedIssue("c", "", time.Now()))
	if err := st.Archive(a.ID, isClosed); err != nil {
		t.Fatal(err)
	}
	var fill []string
	for n := 0; n < issueMax; n++ {
		i, err := st.Add(testIssue("f", ""))
		if err != nil {
			t.Fatal(err)
		}
		fill = append(fill, i.ID)
	}
	if err := st.Unarchive(a.ID); !errors.Is(err, ErrIssueFull) {
		t.Fatalf("unarchive into a full list: %v, want ErrIssueFull", err)
	}
	if _, archived, ok := st.GetAny(a.ID); !ok || !archived {
		t.Error("the refused unarchive lost the archived issue")
	}
	// the control: with room, the same call works
	if err := st.Remove(fill[0]); err != nil {
		t.Fatal(err)
	}
	if err := st.Unarchive(a.ID); err != nil {
		t.Errorf("unarchive with room: %v", err)
	}
}

func TestIssueArchiveCap(t *testing.T) {
	st, _ := LoadIssueStore("")
	for n := 0; n < issueArchiveMax; n++ {
		id := newIssueID()
		st.arch[id] = Issue{ID: id, Title: "a", State: protocol.IssueState_Closed}
	}
	a, _ := st.Add(closedIssue("c", "", time.Now()))
	if err := st.Archive(a.ID, isClosed); !errors.Is(err, ErrIssueArchiveFull) {
		t.Fatalf("archive into a full archive: %v, want ErrIssueArchiveFull", err)
	}
	if _, ok := st.Get(a.ID); !ok {
		t.Error("the refused archive removed the issue from the live list")
	}
	// the sweep stops at the cap too, without error
	old, _ := st.Add(closedIssue("old", "", time.Now().Add(-30*24*time.Hour)))
	if moved, err := st.ArchiveDue(time.Now()); err != nil || len(moved) != 0 {
		t.Errorf("sweep into a full archive moved %v (err %v), want nothing", moved, err)
	}
	// the control: one removal makes room for exactly one
	for id := range st.arch {
		if err := st.RemoveArchived(id); err != nil {
			t.Fatal(err)
		}
		break
	}
	if moved, err := st.ArchiveDue(time.Now()); err != nil || len(moved) != 1 || moved[0] != old.ID {
		t.Errorf("sweep with room for one moved %v (err %v), want %s", moved, err, old.ID)
	}
}

// --- the verbs ---

func (e *issueEnv) closedSeed(t *testing.T, title, filer string) string {
	t.Helper()
	id := e.seedIssue(t, title, filer)
	if err := e.store.Update(id, func(i *Issue) error {
		i.State, i.CloseReason = protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *issueEnv) listArchived(t *testing.T, conn *fakeConn) []protocol.IssueRow {
	t.Helper()
	var req protocol.IssueListRequest
	req.SetArchived(true)
	r := issueResp(t, e.send(t, conn, protocol.TaskControlKind_IssueList, func(q *protocol.TaskControlRequest) { q.SetIssueList(req) }, nil))
	if r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("list --archived: %v", r.Status)
	}
	var body protocol.IssueListBody
	conn.streamBody(t, r.StreamId, &body)
	return body.Rows
}

func (e *issueEnv) detail(t *testing.T, conn *fakeConn, id string) (protocol.IssueDetail, protocol.IssueStatus) {
	t.Helper()
	r := issueResp(t, e.byID(t, conn, protocol.TaskControlKind_IssueShow, id))
	if r.Status != protocol.IssueStatus_Ok {
		return protocol.IssueDetail{}, r.Status
	}
	var d protocol.IssueDetail
	conn.streamBody(t, r.StreamId, &d)
	return d, r.Status
}

func TestIssueArchiveVerbs(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	open := e.seedIssue(t, "open", "")
	closed := e.closedSeed(t, "closed", "")

	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueArchive, open)); r.Status != protocol.IssueStatus_NotClosed {
		t.Errorf("archive of an open issue: %v, want not_closed", r.Status)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueArchive, closed)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("archive of a closed issue: %v", r.Status)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueArchive, closed)); r.Status != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("archive twice: %v, want no_such_issue", r.Status)
	}

	if rows := e.list(t, op); len(rows) != 1 || issueHex(rows[0].Id) != open {
		t.Errorf("issue ls = %d rows, want only the open issue", len(rows))
	}
	if rows := e.listArchived(t, op); len(rows) != 1 || issueHex(rows[0].Id) != closed {
		t.Errorf("issue ls --archived = %d rows, want only the archived issue", len(rows))
	}
	if d, st := e.detail(t, op, closed); st != protocol.IssueStatus_Ok || !d.Archived() || string(d.Row.Title) != "closed" {
		t.Errorf("show of an archived issue: status %v archived=%v title=%q", st, d.Archived(), d.Row.Title)
	}
	if d, st := e.detail(t, op, open); st != protocol.IssueStatus_Ok || d.Archived() {
		t.Errorf("show of a live issue: status %v archived=%v, want ok and not archived", st, d.Archived())
	}

	// a verb that acts on a live issue does not reach an archived one
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueReopen, closed)); r.Status != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("reopen of an archived issue: %v, want no_such_issue (unarchive it first)", r.Status)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueUnarchive, open)); r.Status != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("unarchive of a live issue: %v, want no_such_issue", r.Status)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueUnarchive, closed)); r.Status != protocol.IssueStatus_Ok || r.IssueState != protocol.IssueState_Closed {
		t.Fatalf("unarchive: %v state %v", r.Status, r.IssueState)
	}
	if i := e.stored(t, closed); i.State != protocol.IssueState_Closed {
		t.Errorf("an unarchived issue is %v, want closed", i.State)
	}

	// rm removes an archived issue where it is
	e.byID(t, op, protocol.TaskControlKind_IssueArchive, closed)
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueRm, closed)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("rm of an archived issue: %v", r.Status)
	}
	if _, _, ok := e.store.GetAny(closed); ok {
		t.Error("the removed archived issue is still stored")
	}
	if len(e.changed) == 0 {
		t.Error("no change was announced")
	}
}

// Reach is issue_rm's: an agent archives what its own subtree filed and gets
// no_such_issue for anything else, never a denial.
func TestIssueArchiveFollowsActReach(t *testing.T) {
	e := newIssueEnv(t)
	agent, agentID := e.agent(t, issueEditBit, "")
	_, otherID := e.agent(t, issueEditBit, "")
	mine := e.closedSeed(t, "mine", agentID)
	theirs := e.closedSeed(t, "theirs", otherID)
	operators := e.closedSeed(t, "operator's", "")

	for name, id := range map[string]string{"another task's": theirs, "the operator's": operators} {
		if r := issueResp(t, e.byID(t, agent, protocol.TaskControlKind_IssueArchive, id)); r.Status != protocol.IssueStatus_NoSuchIssue {
			t.Errorf("archive of %s issue: %v, want no_such_issue", name, r.Status)
		}
		if i := e.stored(t, id); i.State != protocol.IssueState_Closed {
			t.Errorf("%s issue changed", name)
		}
	}
	// the control: its own
	if r := issueResp(t, e.byID(t, agent, protocol.TaskControlKind_IssueArchive, mine)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("archive of its own issue: %v", r.Status)
	}
	// an archived issue stays out of reach of whoever could not reach it live
	if d, st := e.detail(t, agent, mine); st != protocol.IssueStatus_Ok || !d.Archived() {
		t.Errorf("show of its own archived issue: %v archived=%v", st, d.Archived())
	}
	if _, st := e.detail(t, agent, theirs); st != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("show of another task's issue: %v, want no_such_issue", st)
	}
	e.store.Archive(theirs, isClosed)
	if _, st := e.detail(t, agent, theirs); st != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("show of another task's archived issue: %v, want no_such_issue", st)
	}
	if rows := e.listArchived(t, agent); len(rows) != 1 || issueHex(rows[0].Id) != mine {
		t.Errorf("ls --archived for the agent = %d rows, want only its own", len(rows))
	}
}

func TestIssueArchiveNeedsIssueEdit(t *testing.T) {
	e := newIssueEnv(t)
	viewer, id := e.agent(t, protocol.Capability_IssueView, "")
	closed := e.closedSeed(t, "c", id)
	for _, k := range []protocol.TaskControlKind{protocol.TaskControlKind_IssueArchive, protocol.TaskControlKind_IssueUnarchive} {
		resp := e.byID(t, viewer, k, closed)
		if pd := resp.PermissionDenied(); resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil || pd.RequiredCap != protocol.Capability_IssueEdit {
			t.Errorf("%v with issue_view only: %+v, want permission_denied issue_edit", k, resp)
		}
	}
	if i := e.stored(t, closed); i.ID == "" {
		t.Error("the issue was moved by a refused verb")
	}
	// the control: the bit the refusal names lets it through
	editor, eid := e.agent(t, issueEditBit, "")
	mine := e.closedSeed(t, "m", eid)
	if r := issueResp(t, e.byID(t, editor, protocol.TaskControlKind_IssueArchive, mine)); r.Status != protocol.IssueStatus_Ok {
		t.Errorf("archive with issue_edit: %v", r.Status)
	}
}

// `issue new --key K` answers exists for a key whose issue was archived, with
// its id when the caller reaches it.
func TestIssueNewAnswersExistsForAnArchivedKey(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	first := e.newIssue(t, op, "t", "b", "flaky:Y")
	id := issueHex(first.Id)
	e.byID(t, op, protocol.TaskControlKind_IssueClose, id)
	e.byID(t, op, protocol.TaskControlKind_IssueArchive, id)
	r := e.newIssue(t, op, "t2", "b", "flaky:Y")
	if r.Status != protocol.IssueStatus_Exists || issueHex(r.Id) != id {
		t.Errorf("new with an archived key: %v id %s, want exists naming %s", r.Status, issueHex(r.Id), id)
	}
	_ = authority.DefaultScope
}
