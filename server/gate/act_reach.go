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
//   - the bit of the exec's place (exec_host for one opened on the host,
//     exec_run otherwise), admitted as ExecRunKill admits it: an action's
//     exec only where the caller's condition admits that action, a raw
//     argv's only through an unconditioned bit;
//   - exec_tap, over the exec's task: tapping reads more than the row does,
//     and it needs the id.
//
// A visibility rank, a view-only id and an id another bit's grant names are
// none of these.
func (p Principal) ExecListed(e ExecFacts) bool {
	place := authority.ExecPlaceCap(e.Host)
	if e.HasAction {
		if p.AuthorizeObject(place, e.TaskHex, authority.Object{Kind: protocol.ConditionKind_ActionSet, Action: e.Action}) {
			return true
		}
	} else if p.Authorize(place, e.TaskHex) {
		return true
	}
	return p.Authorize(authority.ExecListTapCap, e.TaskHex)
}

// ForwardListed reports whether the caller's `forward ls` (and the
// forwards.status stream) may describe f. A row names the target host and port
// and who opened the forward, so it is read through the bit that acts on the
// forward, not through task visibility:
//
//   - the bit of the forward's direction and place, as `forward kill` checks it: the task
//     in its scope and the registration's host and port inside its condition;
//   - forward_tap, over the forward's task: a tap needs the id.
//
// A visibility rank, a view-only id and an id another bit's grant names are
// none of these.
func (p Principal) ForwardListed(f ForwardFacts) bool {
	need := authority.ForwardCap(f.Direction, f.Host)
	if p.AuthorizeObject(need, f.TaskHex, forwardFactsObject(f)) {
		return true
	}
	return p.Authorize(authority.ForwardListTapCap, f.TaskHex)
}
