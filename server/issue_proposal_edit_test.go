package server

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// issue edit's proposal rewrite (issue-tracker spec Amendment 11) at the
// handler: what a request the CLI never builds is answered, who the rewritten
// proposal names, and the history entry and edited_at it leaves.
func TestIssueEditRewritesAProposalInPlace(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := issueHex(e.newIssue(t, op, "t", "b", "", "a", "b", "c").Id)
	agent, agentID := e.agent(t, issueEditBit, "")
	// The agent reaches the operator's issue only through a global rank; file
	// the issue under the agent instead so its edit is in reach.
	own := issueHex(e.newIssue(t, agent, "t2", "", "", "x", "y").Id)

	later := issueNow.Add(time.Minute)
	e.h.Issues.Now = func() time.Time { return later }

	edit := func(conn *fakeConn, issue string, proposal int, body *protocol.IssueBody) protocol.IssueResponse {
		t.Helper()
		req := protocol.IssueEditRequest{Id: issueIDOf(t, issue), BodyStreamId: issueBodyID}
		if proposal >= 0 {
			req.SetProposalPresent(true)
			req.SetProposal(uint8(proposal))
		}
		return issueResp(t, e.send(t, conn, protocol.TaskControlKind_IssueEdit, func(r *protocol.TaskControlRequest) { r.SetIssueEdit(req) }, body))
	}

	for _, c := range []struct {
		name     string
		proposal int
		body     *protocol.IssueBody
	}{
		{"a text naming no proposal", -1, issueBody("", "", "", "new")},
		{"a proposals list (that is new / propose)", -1, issueBody("", "", "", "", "added")},
		{"a rewrite with no text", 1, issueBody("", "", "", "")},
		{"a number past the last proposal", 3, issueBody("", "", "", "new")},
	} {
		if r := edit(op, id, c.proposal, c.body); r.Status != protocol.IssueStatus_BadBody {
			t.Errorf("%s: %v %q, want bad_body", c.name, r.Status, r.Message)
		}
	}
	if i := e.stored(t, id); len(i.Proposals) != 3 || !i.EditedAt.Equal(issueNow) {
		t.Fatalf("a refused edit changed the issue: %d proposals, edited_at %v", len(i.Proposals), i.EditedAt)
	}

	if r := edit(agent, own, 0, issueBody("", "", "", "x, rewritten")); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("rewrite: %v %q", r.Status, r.Message)
	}
	i := e.stored(t, own)
	if len(i.Proposals) != 2 || i.Proposals[0].Text != "x, rewritten" || i.Proposals[1].Text != "y" {
		t.Errorf("proposals = %+v, want [0] rewritten and [1] untouched", i.Proposals)
	}
	if p := i.Proposals[0]; p.By != agentID || p.ByCaller.Kind != protocol.CallerKind_Agent {
		t.Errorf("the rewritten proposal names %v:%q, want the agent that rewrote it", p.ByCaller, p.By)
	}
	if !i.EditedAt.Equal(later) {
		t.Errorf("edited_at = %v, want %v", i.EditedAt, later)
	}
	last := i.History[len(i.History)-1]
	if last.Kind != protocol.IssueHistoryKind_Edited || last.Message != "proposal [0] rewritten" || last.By != agentID {
		t.Errorf("history entry = %+v, want edited by the agent naming proposal [0]", last)
	}
}
