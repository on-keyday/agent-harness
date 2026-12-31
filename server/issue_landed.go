package server

import (
	"errors"
	"fmt"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// `issue landed` (docs/superpowers/specs/2026-12-09-issue-tracker-design.md,
// amendment of 2026-12-31): whatever pushed a run's work to the trunk says so,
// and the issue's history keeps when. The server looks at no repository, so the
// entry is the sender's word.

// issueCommitMax bounds the commit a landing names: a SHA-256 hash in hex.
const issueCommitMax = 64

// issueLandedTarget is the issue a landing names (32 hex): the one its task's
// row names, or its id; "" for a task no decision started.
func (h *TaskHandler) issueLandedTarget(r *protocol.IssueLandedRequest) string {
	if !r.TaskPresent() {
		return issueHexOf(r.Id)
	}
	if r.TaskId() == nil {
		return ""
	}
	id, _ := h.Issues.Store.IssueOfTask(hexTaskIDProto(*r.TaskId()))
	return id
}

// ownNewestIssue is the issue who speaks for with no issue bit when reporting a
// landing: its own (gate.Principal.OwnIssue), while the newest run is its. Once
// another task has the issue's newest run, a landing is that one's to report.
func (h *TaskHandler) ownNewestIssue(who caller, id string) bool {
	if own, ok := who.OwnIssue(); !ok || own != id {
		return false
	}
	i, _, ok := h.Issues.Store.GetAny(id)
	return ok && i.newestTask() == actorHex(who.Principal)
}

func issueCommitOK(s string) bool {
	if len(s) > issueCommitMax {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// newestTask is the task of i's newest run, "" when no decision started one.
func (i *Issue) newestTask() string {
	if len(i.TaskIDs) == 0 {
		return ""
	}
	return i.TaskIDs[len(i.TaskIDs)-1]
}

// landedSinceStart is the landing already kept for the newest run: a `landed`
// entry after the newest `started` one (anywhere in the kept history when that
// has been dropped).
func (i *Issue) landedSinceStart() (IssueHistoryEntry, bool) {
	for n := len(i.History) - 1; n >= 0; n-- {
		switch e := i.History[n]; e.Kind {
		case protocol.IssueHistoryKind_Landed:
			return e, true
		case protocol.IssueHistoryKind_Started:
			return IssueHistoryEntry{}, false
		}
	}
	return IssueHistoryEntry{}, false
}

// issueLanded records that issue id's newest run reached the trunk now. One a
// run: a repeat keeps the first and says so, which also bounds what a task with
// no issue bit can add to its own issue's history (50 entries, the oldest
// dropped). Any state and the archive: the push may come while the run is
// still going or weeks after it. edited_at stays: nothing a decider reads
// before deciding has changed.
//
// task, when set, is the one whose work landed. If it is not the newest run's,
// the landing is refused: kept on the newest run, it would be a wrong time there
// and would turn that run's own report away as a repeat.
func (h *TaskHandler) issueLanded(who caller, reach func(Issue) bool, id, task, commit string) protocol.IssueResponse {
	if !issueCommitOK(commit) {
		return issueRefusal(protocol.IssueStatus_BadBody, "a commit is at most %d lowercase hex digits", issueCommitMax)
	}
	cur, _, ok := h.Issues.Store.GetAny(id)
	if !ok || !reach(cur) {
		return issueRefusal(protocol.IssueStatus_NoSuchIssue, "")
	}
	entry := IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Landed, At: h.Issues.now(),
		ByCaller: h.lookupCaller(who.cid), By: actorHex(who.Principal)}
	if commit != "" {
		entry.Message = "commit " + commit
	}
	var refuse *protocol.IssueResponse
	var kept string
	err := h.Issues.Store.UpdateAny(id, func(i *Issue) error {
		newest := i.newestTask()
		if newest == "" {
			r := issueRefusal(protocol.IssueStatus_NoRun, "no decision has started a task for this issue, so it has no run to land")
			refuse = &r
			return errIssueRefused
		}
		if task != "" && task != newest {
			r := issueRefusal(protocol.IssueStatus_NoRun, "the issue's newest run is task %s's, so this one's landing is not kept", short(newest))
			refuse = &r
			return errIssueRefused
		}
		if e, done := i.landedSinceStart(); done {
			kept = fmt.Sprintf("this run was already reported at %s; the first report is kept", e.At.UTC().Format(time.RFC3339))
			return errIssueRefused
		}
		entry.TaskID = newest
		i.appendHistory(entry)
		return nil
	})
	switch {
	case refuse != nil:
		return *refuse
	case kept != "":
		r := issueOK(cur)
		r.SetMessage([]byte(kept))
		return r
	case errors.Is(err, ErrIssueNotFound):
		return issueRefusal(protocol.IssueStatus_NoSuchIssue, "")
	case err != nil:
		return issueRefusal(protocol.IssueStatus_InternalError, "could not save the issue: %v", err)
	}
	h.Issues.changed(id)
	return issueOK(cur)
}
