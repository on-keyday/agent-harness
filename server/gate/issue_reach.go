package gate

import "github.com/on-keyday/agent-harness/runner/protocol"

// Issue reach. An issue is reached through the task that filed it (its filer;
// "" is the operator's own), in the task scope of an issue bit. Two reaches,
// kept apart, and neither one is the caller's visibility:
//
//   - Acting on an issue (edit, propose, close, reopen, rm, decide) is the
//     bit's OWN action scope: issue_edit's for the first five, issue_decide's
//     for decide. The default scope is the caller's subtree, so a task that
//     was granted nothing special acts on what it and its descendants filed.
//   - Reading an issue (ls, show, stats, the events stream) is the scope of
//     any held issue bit (issue_view, issue_edit, issue_decide), and nothing
//     else. The visibility half of a scope, and every id a grant names for
//     another bit (board_peer's, a view-only extra), say which TASKS the
//     caller may see; an issue's body, proposals and history are a record
//     the issue bits are granted over, not a property of seeing its filer's
//     row. Reading what a wider scope reaches is `--scope-for
//     issue_view=global`, not `--scope global/...`.
//
// A filer of "" (an operator-filed issue) is in no task's subtree; only an
// issue bit whose scope is global reaches it.
//
// One read is not a scope at all: a task started or resumed by an issue
// decision may show the issue it was started for, with no bit (OwnIssue).

// IssueActReach is bit's action scope over the filer of an issue, for the
// verbs bit gates: IssueEdit or IssueDecide, and IssueView's reads (through
// IssueReadReach). A bit the caller does not hold reaches nothing, whatever
// scope it would have had.
func (p Principal) IssueActReach(bit protocol.Capability) func(filer string) bool {
	if !p.Has(bit) {
		return func(string) bool { return false }
	}
	all, allowed := p.ActionSet(bit)
	return func(filer string) bool { return all || allowed[filer] }
}

// IssueReadReach is what the caller may read of an issue by its filer: the
// action scope of each of the bits in readBits that it holds. The bit that
// opens the tracker is checked by the request's gate, not here. The caller's
// visibility is not consulted (see the file's head).
func (p Principal) IssueReadReach(readBits ...protocol.Capability) func(filer string) bool {
	acts := make([]func(string) bool, 0, len(readBits))
	for _, b := range readBits {
		acts = append(acts, p.IssueActReach(b))
	}
	return func(filer string) bool {
		for _, act := range acts {
			if act(filer) {
				return true
			}
		}
		return false
	}
}

// OwnIssue is the issue a decision started or resumed the caller for: the
// issue_id its task row carries (Facts.IssueOfTask). False for the operator,
// for a caller whose record is not live, and for a task no decision started.
//
// The caller may show that issue, and only that one, with no bit and whatever
// its scope: the prompt a decision builds carries the filer's body and the
// decision text, not the other proposals or the history, and the worker it
// starts is often told to read the issue. Reach is the task row, so a task in
// several issues reads the one its row names. Holding an issue bit adds this
// issue to what the bit's reach shows; it never removes
// it, so an operator-filed issue, which no task scope reaches, stays readable.
//
// The same task may also report that this issue's work landed (issue_landed):
// a word about its own work, which changes the record and nothing else.
func (p Principal) OwnIssue() (string, bool) {
	if _, ok := p.record(); !ok {
		return "", false
	}
	return p.f.IssueOfTask(p.actorHex())
}
