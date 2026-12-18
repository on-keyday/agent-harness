package gate

import (
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// ExecListed reports whether the caller's `exec ls` (and the execs.status
// stream) may describe e. A row carries the argv — a value passed on the
// command line, a token among them — and the origin of the exec, so it is read
// through the bit that acts on the exec, not through task visibility (the
// issue tracker's reads follow the same rule; issue_reach.go):
//
//   - exec_run, admitted as ExecRunKill admits it: an action's exec only where
//     the caller's condition admits that action, a raw argv's only through an
//     unconditioned bit;
//   - exec_tap, over the exec's task: tapping reads more than the row does,
//     and it needs the id.
//
// A visibility rank, a view-only id and an id another bit's grant names are
// none of these.
func (p Principal) ExecListed(e ExecFacts) bool {
	if e.HasAction {
		if p.AuthorizeObject(authority.ExecListRunCap, e.TaskHex, authority.Object{Kind: protocol.ConditionKind_ActionSet, Action: e.Action}) {
			return true
		}
	} else if p.Authorize(authority.ExecListRunCap, e.TaskHex) {
		return true
	}
	return p.Authorize(authority.ExecListTapCap, e.TaskHex)
}
