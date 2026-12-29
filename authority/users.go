package authority

import "github.com/on-keyday/agent-harness/runner/protocol"

// Users (docs/superpowers/specs/2026-12-29-users-design.md §4.2). A user is a
// person's own root of tasks. What it and every task it owns may hold is
// bounded here, once, for the server's writes and the clients' defaults.

// UserMaskedCaps are the bits neither a user nor a task a user owns can hold.
// Each acts on something that is not one owner's: every topic of the board, the
// operator's name, the server itself, or which runners exist and whom they
// serve. The workspace bits and board_persist are here until workspaces and
// topics are kept per owner (stage 2).
const UserMaskedCaps = protocol.Capability_BoardObserve | protocol.Capability_BoardPurge | protocol.Capability_BoardSend |
	protocol.Capability_HostLog | protocol.Capability_ServerMaint | protocol.Capability_ActionAdmin |
	protocol.Capability_RunnerAdmin | protocol.Capability_RunnerEnroll | protocol.Capability_RunnerEdit | protocol.Capability_RunnerMaint |
	protocol.Capability_WorkspaceView | protocol.Capability_WorkspaceEdit | protocol.Capability_BoardPersist

// UserDefaultCaps is what a user is added with when nothing narrower is asked.
const UserDefaultCaps = protocol.Capability_All &^ UserMaskedCaps

// ReachesEveryone reports a scope that acts on or sees every task: the base,
// the visibility rank or an override is global.
func (s Scope) ReachesEveryone() bool {
	if s.Base == protocol.ScopeBase_Global || (s.VisBasePresent && s.VisBase == protocol.ScopeBase_Global) {
		return true
	}
	for _, o := range s.Overrides {
		if o.Base == protocol.ScopeBase_Global {
			return true
		}
	}
	return false
}

// WithinOwner is s with every global rank lowered to subtree: the most a user
// or a task a user owns may reach (U7). Ids stay as written; naming one is how
// the operator shares a task on purpose. s is not changed.
func (s Scope) WithinOwner() Scope {
	if !s.ReachesEveryone() {
		return s
	}
	low := func(b protocol.ScopeBase) protocol.ScopeBase {
		if b == protocol.ScopeBase_Global {
			return protocol.ScopeBase_Subtree
		}
		return b
	}
	s.Base = low(s.Base)
	if s.VisBasePresent {
		s.VisBase = low(s.VisBase)
	}
	over := make([]ScopeOverride, len(s.Overrides))
	for i, o := range s.Overrides {
		o.Base = low(o.Base)
		over[i] = o
	}
	s.Overrides = over
	return s
}
