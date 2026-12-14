package server

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A task started or resumed by an issue decision shows the issue its task row
// names with no bit and through no scope; any other issue still needs an issue
// bit, and that refusal is still a caps request.

// linkTask records task as started (or resumed, when appended to existing
// TaskIDs) by issue id's decision, which is what the task row's issue_id reads.
func (e *issueEnv) linkTask(t *testing.T, id string, tasks ...string) {
	t.Helper()
	if err := e.store.Update(id, func(i *Issue) error {
		i.State, i.TaskIDs = protocol.IssueState_Running, append(i.TaskIDs, tasks...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *issueEnv) showDenied(t *testing.T, conn *fakeConn, id string) *protocol.PermissionDeniedResponse {
	t.Helper()
	resp := e.byID(t, conn, protocol.TaskControlKind_IssueShow, id)
	if resp.Kind != protocol.TaskControlKind_PermissionDenied {
		return nil
	}
	return resp.PermissionDenied()
}

func TestIssueShowOwnIssueNeedsNoBit(t *testing.T) {
	e := newCapsReqEnv(t)
	own := e.seedIssue(t, "mine", "") // operator-filed: no task scope reaches it
	other := e.seedIssue(t, "not mine", "")
	conn, task := e.agent(t, 0, "")
	e.linkTask(t, own, task)

	r := issueResp(t, e.byID(t, conn, protocol.TaskControlKind_IssueShow, own))
	if r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("show of the task's own issue: %v", r.Status)
	}
	var d protocol.IssueDetail
	conn.streamBody(t, r.StreamId, &d)
	if issueHex(d.Row.Id) != own || string(d.Body) != "body" {
		t.Errorf("detail = %+v", d.Row)
	}
	if p := e.h.CapsRequests.Pending(task); p != 0 {
		t.Errorf("the own-issue show was recorded as a caps request: %#x", uint64(p))
	}

	// Another issue: refused naming issue_view, and recorded, as before.
	pd := e.showDenied(t, conn, other)
	if pd == nil || pd.RequiredCap != protocol.Capability_IssueView || pd.RecordedCap != protocol.Capability_IssueView {
		t.Fatalf("show of another issue: %+v, want permission_denied issue_view recorded", pd)
	}
	if p := e.h.CapsRequests.Pending(task); p != protocol.Capability_IssueView {
		t.Errorf("pending = %#x, want issue_view", uint64(p))
	}
	// Nor does the own issue open ls.
	resp := e.send(t, conn, protocol.TaskControlKind_IssueList, func(r *protocol.TaskControlRequest) {
		r.SetIssueList(protocol.IssueListRequest{})
	}, nil)
	if resp.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Errorf("ls without a bit: %v, want permission_denied", resp.Kind)
	}
}

func TestIssueShowRefusedToATaskNoDecisionStarted(t *testing.T) {
	e := newCapsReqEnv(t)
	id := e.seedIssue(t, "t", "")
	conn, task := e.agent(t, 0, "")
	_, startedID := e.agent(t, 0, "")
	e.linkTask(t, id, startedID)
	if pd := e.showDenied(t, conn, id); pd == nil || pd.RequiredCap != protocol.Capability_IssueView {
		t.Fatalf("show by a task no decision started: %+v, want permission_denied issue_view", pd)
	}
	if p := e.h.CapsRequests.Pending(task); p != protocol.Capability_IssueView {
		t.Errorf("pending = %#x, want issue_view", uint64(p))
	}
}

// A task resumed by a second decision reads the issue its row now names.
func TestIssueShowResumedTaskReadsTheIssueItsRowNames(t *testing.T) {
	e := newCapsReqEnv(t)
	first := e.seedIssue(t, "first", "")
	// Both name the task as their newest entry; the row names the one whose
	// decision started it last (IssueStore.TaskIssueIDs), here the second.
	added, err := e.store.Add(Issue{Title: "second", Body: "body", Repo: "/r", Agent: "claude", CreatedAt: issueNow.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	second := added.ID
	conn, task := e.agent(t, 0, "")
	e.linkTask(t, first, task)
	e.linkTask(t, second, task)
	if row, _ := e.store.IssueOfTask(task); row != second {
		t.Fatalf("the row names %s, want the second issue", row)
	}
	if r := issueResp(t, e.byID(t, conn, protocol.TaskControlKind_IssueShow, second)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("show of the resuming issue: %v", r.Status)
	}
	if pd := e.showDenied(t, conn, first); pd == nil {
		t.Fatal("the issue the row no longer names was shown without a bit")
	}
}

// Holding an issue bit adds the own issue to the bit's reach; it never takes
// it away. An operator-filed issue is outside every subtree scope.
func TestIssueShowOwnIssueWithABitOutsideItsReach(t *testing.T) {
	e := newCapsReqEnv(t)
	own := e.seedIssue(t, "mine", "")
	other := e.seedIssue(t, "not mine", "")
	conn, task := e.agent(t, issueEditBit, "")
	e.linkTask(t, own, task)
	if r := issueResp(t, e.byID(t, conn, protocol.TaskControlKind_IssueShow, own)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("own issue with issue_edit: %v", r.Status)
	}
	if r := issueResp(t, e.byID(t, conn, protocol.TaskControlKind_IssueShow, other)); r.Status != protocol.IssueStatus_NoSuchIssue {
		t.Fatalf("an out-of-reach issue with issue_edit: %v, want no_such_issue", r.Status)
	}
	if p := e.h.CapsRequests.Pending(task); p != 0 {
		t.Errorf("pending = %#x, want none", uint64(p))
	}
}

// A task resumed for an issue created BEFORE one it served earlier names the
// issue it was just resumed for, not the later-created one.
func TestIssueShowResumedForAnOlderIssueReadsThatIssue(t *testing.T) {
	e := newCapsReqEnv(t)
	older := e.seedIssue(t, "older", "")
	added, err := e.store.Add(Issue{Title: "younger", Body: "body", Repo: "/r", Agent: "claude", CreatedAt: issueNow.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	younger := added.ID
	conn, task := e.agent(t, 0, "")
	e.linkTask(t, younger, task) // served the younger issue first
	e.linkTask(t, older, task)   // then resumed for the older one
	if err := e.store.Update(older, func(i *Issue) error {
		i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Started, At: issueNow.Add(2 * time.Hour), TaskID: task})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if row, _ := e.store.IssueOfTask(task); row != older {
		t.Fatalf("the row names %s, want the issue it was resumed for last", row)
	}
	if r := issueResp(t, e.byID(t, conn, protocol.TaskControlKind_IssueShow, older)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("show of the issue it was resumed for: %v", r.Status)
	}
}
