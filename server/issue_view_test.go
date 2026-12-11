package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// issue_view reads the tracker with the reach of the other two issue bits and
// acts on nothing.

func TestIssueViewReadsAndActsOnNothing(t *testing.T) {
	e := newIssueEnv(t)
	viewer, task := e.agent(t, protocol.Capability_IssueView, "")
	child, _ := e.agent(t, issueEditBit, task) // files inside the viewer's subtree
	mine := issueHex(e.newIssue(t, child, "child's", "b", "").Id)
	outside := e.seedIssue(t, "operator's", "")

	if rows := e.list(t, viewer); len(rows) != 1 || issueHex(rows[0].Id) != mine {
		t.Fatalf("ls = %d rows, want only the subtree's issue", len(rows))
	}
	r := issueResp(t, e.byID(t, viewer, protocol.TaskControlKind_IssueShow, mine))
	if r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("show: %v", r.Status)
	}
	var d protocol.IssueDetail
	viewer.streamBody(t, r.StreamId, &d)
	if string(d.Row.Title) != "child's" {
		t.Errorf("detail = %+v", d.Row)
	}
	if r := issueResp(t, e.byID(t, viewer, protocol.TaskControlKind_IssueShow, outside)); r.Status != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("show outside the reach: %v, want no_such_issue", r.Status)
	}
	stats := e.send(t, viewer, protocol.TaskControlKind_IssueStats, func(r *protocol.TaskControlRequest) {
		r.SetIssueStats(protocol.IssueStatsRequest{})
	}, nil)
	if s := issueResp(t, stats); s.Status != protocol.IssueStatus_Ok {
		t.Errorf("stats: %v", s.Status)
	}

	denied := func(name string, resp protocol.TaskControlResponse, want protocol.Capability) {
		t.Helper()
		pd := resp.PermissionDenied()
		if resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil || pd.RequiredCap != want {
			t.Errorf("%s with issue_view only: %+v, want permission_denied %v", name, resp, want)
		}
	}
	id := issueIDOf(t, mine)
	newReq := protocol.IssueNewRequest{BodyStreamId: issueBodyID}
	denied("new", e.send(t, viewer, protocol.TaskControlKind_IssueNew, func(r *protocol.TaskControlRequest) { r.SetIssueNew(newReq) },
		issueBody("t", "b", "", "")), protocol.Capability_IssueEdit)
	denied("edit", e.send(t, viewer, protocol.TaskControlKind_IssueEdit, func(r *protocol.TaskControlRequest) {
		r.SetIssueEdit(protocol.IssueEditRequest{Id: id, BodyStreamId: issueBodyID})
	}, issueBody("t2", "", "", "")), protocol.Capability_IssueEdit)
	denied("close", e.byID(t, viewer, protocol.TaskControlKind_IssueClose, mine), protocol.Capability_IssueEdit)
	denied("decide", e.decide(t, viewer, mine, -1, "go"), protocol.Capability_IssueDecide)
	if st := e.stored(t, mine); st.Title != "child's" || st.State != protocol.IssueState_Open {
		t.Errorf("the issue changed: %+v", st)
	}
}

// issue_view's own scope widens what it sees, as issue_edit's does.
func TestIssueViewScopeWidensItsRead(t *testing.T) {
	e := newIssueEnv(t)
	id := e.seedIssue(t, "operator's", "")
	scope := authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: authority.IssueViewCap, Base: protocol.ScopeBase_Global},
	}}
	viewer, _ := e.agentScoped(t, protocol.Capability_IssueView, scope, "")
	if r := issueResp(t, e.byID(t, viewer, protocol.TaskControlKind_IssueShow, id)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("show with --scope-for issue_view=global: %v", r.Status)
	}
}

// A refusal to read records issue_view, the bit that reads and does nothing
// else, not a bit that would also let the task file or decide.
func TestIssueReadRefusalRecordsIssueView(t *testing.T) {
	e := newCapsReqEnv(t)
	id := e.seedIssue(t, "t", "")
	conn, task := e.agent(t, 0, "")
	pd := e.showDenied(t, conn, id)
	if pd == nil || pd.RequiredCap != protocol.Capability_IssueView || pd.RecordedCap != protocol.Capability_IssueView {
		t.Fatalf("show without a bit: %+v, want issue_view named and recorded", pd)
	}
	if p := e.h.CapsRequests.Pending(task); p != protocol.Capability_IssueView {
		t.Errorf("pending = %#x, want issue_view", uint64(p))
	}
}
