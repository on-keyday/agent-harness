package server

import (
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// `issue stats` (docs/superpowers/specs/2026-12-09-issue-tracker-design.md,
// Amendment 10): one row per issue the caller sees, with when it was filed and,
// for a closed one, when it last closed. Bucketing, --since and --repo are the
// client's (cli/issue_stats.go), as `issue ls --state` filters on the client.

// issueClosedAt is when i last moved to closed, the zero time when it is not
// closed. The move is the first `closed` or `ended` entry after the last
// `reopened`: an issue leaves closed only by reopen, so every later entry of
// that stretch is not a move — in particular the `ended` entry
// applyIssueTaskEnd adds when a run's final status replaces a provisional
// task_cancelled reason on an issue that is already closed. A history trimmed
// past that entry (issueHistoryMax) leaves none to read; EditedAt, which every
// close writes, stands in.
func issueClosedAt(i Issue) time.Time {
	if i.State != protocol.IssueState_Closed {
		return time.Time{}
	}
	from := 0
	for n := len(i.History) - 1; n >= 0; n-- {
		if i.History[n].Kind == protocol.IssueHistoryKind_Reopened {
			from = n + 1
			break
		}
	}
	for _, e := range i.History[from:] {
		if e.Kind == protocol.IssueHistoryKind_Closed || e.Kind == protocol.IssueHistoryKind_Ended {
			return e.At
		}
	}
	return i.EditedAt
}

func issueStatsRow(i Issue) protocol.IssueStatsRow {
	row := protocol.IssueStatsRow{Id: issueIDFromHex(i.ID), IssueState: i.State, CreatedAt: unixNano(i.CreatedAt)}
	if at := issueClosedAt(i); !at.IsZero() {
		row.ClosedAt = unixNano(at)
	}
	row.SetRepo([]byte(i.Repo))
	return row
}

// issueStatsBody is every issue who can see (ls's reach) as a stats row.
func (h *TaskHandler) issueStatsBody(who caller) protocol.IssueStatsBody {
	reach := h.issueReadReacher(who)
	var rows []protocol.IssueStatsRow
	// The archive is counted too: archiving moves an issue, it does not unfile
	// it, so a bucket's totals must not change when the sweep runs.
	for _, i := range append(h.Issues.Store.List(), h.Issues.Store.ListArchived()...) {
		if reach(i) {
			rows = append(rows, issueStatsRow(i))
		}
	}
	var body protocol.IssueStatsBody
	body.SetRows(rows)
	return body
}
