package gate

import "github.com/on-keyday/agent-harness/runner/protocol"

// Issue reach. An issue is reached through the task that filed it (its filer;
// "" is the operator's own), in a task scope, as a schedule is reached through
// its target (schedule_read.go). Two reaches, kept apart:
//
//   - Acting on an issue (edit, propose, close, reopen, rm, decide) is the
//     bit's OWN action scope: issue_edit's for the first five, issue_decide's
//     for decide. The default scope is the caller's subtree, so a task that
//     was granted nothing special acts on what it and its descendants filed.
//   - Seeing an issue (ls, show, the events stream) is what the caller may
//     see: its visibility rank, or either held issue bit's action scope. So
//     `--scope global/subtree` lets a task read every issue and still act on
//     its own subtree's, as it lets it read every task.
//
// A filer of "" (an operator-filed issue) is in no task's subtree; only a
// global rank reaches it.

// IssueActReach is bit's action scope over the filer of an issue, for the
// verbs bit gates: IssueEdit or IssueDecide. A bit the caller does not hold
// reaches nothing, whatever scope it would have had.
func (p Principal) IssueActReach(bit protocol.Capability) func(filer string) bool {
	if !p.Has(bit) {
		return func(string) bool { return false }
	}
	all, allowed := p.ActionSet(bit)
	return func(filer string) bool { return all || allowed[filer] }
}

// IssueReadReach is what the caller may see of an issue by its filer: the
// visibility rank, plus the action scope of each of the bits in readBits that
// it holds. The bit that opens the tracker is checked by the request's gate,
// not here.
func (p Principal) IssueReadReach(readBits ...protocol.Capability) func(filer string) bool {
	seeAll, seen := p.VisibleSet()
	acts := make([]func(string) bool, 0, len(readBits))
	for _, b := range readBits {
		acts = append(acts, p.IssueActReach(b))
	}
	return func(filer string) bool {
		if seeAll || seen[filer] {
			return true
		}
		for _, act := range acts {
			if act(filer) {
				return true
			}
		}
		return false
	}
}
