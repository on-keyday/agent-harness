package server

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func statsAt(m int) time.Time { return issueNow.Add(time.Duration(m) * time.Minute) }

func hist(kinds ...any) []IssueHistoryEntry {
	var out []IssueHistoryEntry
	for n := 0; n < len(kinds); n += 2 {
		out = append(out, IssueHistoryEntry{Kind: kinds[n].(protocol.IssueHistoryKind), At: statsAt(kinds[n+1].(int))})
	}
	return out
}

// TestIssueClosedAtIsTheLatestMoveToClosed: the definition `issue stats`
// counts a close by (Amendment 10), entry kind by entry kind.
func TestIssueClosedAtIsTheLatestMoveToClosed(t *testing.T) {
	const (
		filed    = protocol.IssueHistoryKind_Filed
		decided  = protocol.IssueHistoryKind_Decided
		started  = protocol.IssueHistoryKind_Started
		ended    = protocol.IssueHistoryKind_Ended
		closed   = protocol.IssueHistoryKind_Closed
		reopened = protocol.IssueHistoryKind_Reopened
		lost     = protocol.IssueHistoryKind_StartLost
	)
	for _, c := range []struct {
		name  string
		state protocol.IssueState
		h     []IssueHistoryEntry
		want  time.Time
	}{
		{"open: none", protocol.IssueState_Open, hist(filed, 0), time.Time{}},
		{"running: none", protocol.IssueState_Running, hist(filed, 0, decided, 1, started, 2), time.Time{}},
		{"issue close", protocol.IssueState_Closed, hist(filed, 0, closed, 5), statsAt(5)},
		{"the run's end", protocol.IssueState_Closed, hist(filed, 0, decided, 1, started, 2, ended, 9), statsAt(9)},
		// The first end closed it as task_cancelled; the second only replaced the reason.
		{"final status after a cancel", protocol.IssueState_Closed, hist(filed, 0, decided, 1, started, 2, ended, 9, ended, 12), statsAt(9)},
		{"a start lost, then decided again", protocol.IssueState_Closed, hist(filed, 0, decided, 1, lost, 2, decided, 3, started, 4, ended, 7), statsAt(7)},
		{"reopened and closed again: the latest", protocol.IssueState_Closed, hist(filed, 0, closed, 5, reopened, 6, decided, 7, started, 8, ended, 20), statsAt(20)},
		{"reopened, still open: none", protocol.IssueState_Open, hist(filed, 0, closed, 5, reopened, 6), time.Time{}},
	} {
		got := issueClosedAt(Issue{State: c.state, History: c.h, EditedAt: statsAt(99)})
		if !got.Equal(c.want) {
			t.Errorf("%s: closed at %v, want %v", c.name, got, c.want)
		}
	}
	// A history trimmed past the close (issueHistoryMax): EditedAt stands in.
	if got := issueClosedAt(Issue{State: protocol.IssueState_Closed, EditedAt: statsAt(99)}); !got.Equal(statsAt(99)) {
		t.Errorf("no history: %v, want EditedAt", got)
	}
}

// TestIssueStatsAnswersOnAStreamWithinReach: the verb end to end through the
// handler — the operator sees every issue, a task only its subtree's, as ls.
func TestIssueStatsAnswersOnAStreamWithinReach(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	open := e.seedIssue(t, "open", "")
	gone := e.seedIssue(t, "closed", "")
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueClose, gone)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("close: %v", r.Status)
	}
	agent, agentID := e.agent(t, issueEditBit, "")
	own := e.seedIssue(t, "the agent's", agentID)

	stats := func(conn *fakeConn) map[string]protocol.IssueStatsRow {
		t.Helper()
		r := issueResp(t, e.send(t, conn, protocol.TaskControlKind_IssueStats, func(r *protocol.TaskControlRequest) {
			r.SetIssueStats(protocol.IssueStatsRequest{})
		}, nil))
		if r.Status != protocol.IssueStatus_Ok || r.StreamId == 0 {
			t.Fatalf("stats: %v stream %d", r.Status, r.StreamId)
		}
		var body protocol.IssueStatsBody
		conn.streamBody(t, r.StreamId, &body)
		out := map[string]protocol.IssueStatsRow{}
		for _, row := range body.Rows {
			out[issueHex(row.Id)] = row
		}
		return out
	}
	all := stats(op)
	if len(all) != 3 {
		t.Fatalf("operator sees %d rows, want 3", len(all))
	}
	if r := all[open]; r.IssueState != protocol.IssueState_Open || r.ClosedAt != 0 || r.CreatedAt != unixNano(issueNow) || string(r.Repo) != "/r" {
		t.Errorf("open row: %+v", r)
	}
	if r := all[gone]; r.IssueState != protocol.IssueState_Closed || r.ClosedAt != unixNano(issueNow) {
		t.Errorf("closed row: closed_at %d, want %d", r.ClosedAt, unixNano(issueNow))
	}
	mine := stats(agent)
	if _, ok := mine[own]; len(mine) != 1 || !ok {
		t.Errorf("the agent sees %d rows (own present: %v), want only its own", len(mine), ok)
	}
}
