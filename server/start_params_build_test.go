package server

import (
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// How start_params_test.go writes the parts a case names onto each request.
// Only this file knows the wire layout; the expectations are in the other.

// grantParts is the authority a request names; nil = not named.
type grantParts struct {
	caps, dcaps   *protocol.Capability
	scope, dscope *authority.Scope
	depth, max    *protocol.SpawnLimit
}

// runParts is the run options a request names; nil = not named.
type runParts struct {
	kind                              *protocol.TaskKind
	size                              *[2]uint16
	record, pty, worktree, inject     *bool
	deadline, quiet, blocked, queueMs *uint64
	turnEnd                           *protocol.TurnEndSignal
}

func (p runParts) layout() *protocol.OpenLayout {
	if p.worktree == nil && p.inject == nil {
		return nil
	}
	var l protocol.OpenLayout
	if p.worktree != nil {
		l.SetWorktreeSet(true)
		l.SetWorktree(*p.worktree)
	}
	if p.inject != nil {
		l.SetInjectSet(true)
		l.SetInject(*p.inject)
	}
	return &l
}

func (p grantParts) onOpen(r *protocol.OpenInteractiveRequest) {
	if p.caps != nil {
		r.SetResumeCapsOverride(true)
		r.RequestedCaps = *p.caps
	}
	if p.scope != nil {
		r.SetScopePresent(true)
		r.Scope = p.scope.ToWire()
		r.SetOverrides(p.scope.OverridesToWire())
	}
	if p.dcaps != nil {
		r.SetDelegateCapsPresent(true)
		r.DelegateCaps = *p.dcaps
	}
	if p.dscope != nil {
		r.SetDelegateScopePresent(true)
		r.DelegateScope = p.dscope.ToWire()
	}
	if p.depth != nil {
		r.SetSpawnDepthPresent(true)
		r.SpawnDepth = *p.depth
	}
	if p.max != nil {
		r.SetMaxDescendantsPresent(true)
		r.MaxDescendants = *p.max
	}
}

func (p grantParts) onSpec(r *protocol.ScheduleSpec) {
	if p.caps != nil {
		r.SetRequestedCapsPresent(true)
		r.SetRequestedCaps(*p.caps)
	}
	if p.scope != nil {
		r.SetScopePresent(true)
		r.SetScope(p.scope.ToWire())
		r.SetOverrides(p.scope.OverridesToWire())
	}
	if p.dcaps != nil {
		r.SetDelegateCapsPresent(true)
		r.SetDelegateCaps(*p.dcaps)
	}
	if p.dscope != nil {
		r.SetDelegateScopePresent(true)
		r.SetDelegateScope(p.dscope.ToWire())
	}
	if p.depth != nil {
		r.SetSpawnDepthPresent(true)
		r.SetSpawnDepth(*p.depth)
	}
	if p.max != nil {
		r.SetMaxDescendantsPresent(true)
		r.SetMaxDescendants(*p.max)
	}
}

func (p grantParts) onDecide(r *protocol.IssueDecideRequest) {
	if p.caps != nil {
		r.SetRequestedCapsPresent(true)
		r.SetRequestedCaps(*p.caps)
	}
	if p.scope != nil {
		r.SetScopePresent(true)
		r.SetScope(p.scope.ToWire())
		r.SetOverrides(p.scope.OverridesToWire())
	}
	if p.dcaps != nil {
		r.SetDelegateCapsPresent(true)
		r.SetDelegateCaps(*p.dcaps)
	}
	if p.dscope != nil {
		r.SetDelegateScopePresent(true)
		r.SetDelegateScope(p.dscope.ToWire())
	}
	if p.depth != nil {
		r.SetSpawnDepthPresent(true)
		r.SetSpawnDepth(*p.depth)
	}
	if p.max != nil {
		r.SetMaxDescendantsPresent(true)
		r.SetMaxDescendants(*p.max)
	}
}

func (p grantParts) onSetCaps(r *protocol.SetCapsRequest) {
	if p.caps != nil {
		r.SetCapsPresent(true)
		r.Caps = *p.caps
	}
	if p.scope != nil {
		r.SetScopePresent(true)
		r.Scope = p.scope.ToWire()
		r.SetOverrides(p.scope.OverridesToWire())
	}
	if p.dcaps != nil {
		r.SetDelegateCapsPresent(true)
		r.DelegateCaps = *p.dcaps
	}
	if p.dscope != nil {
		r.SetDelegateScopePresent(true)
		r.DelegateScope = p.dscope.ToWire()
	}
	if p.depth != nil {
		r.SetSpawnDepthPresent(true)
		r.SpawnDepth = *p.depth
	}
	if p.max != nil {
		r.SetMaxDescendantsPresent(true)
		r.MaxDescendants = *p.max
	}
}

func (p grantParts) onIssue(r *protocol.CredentialIssueRequest) {
	if p.caps != nil {
		r.RequestedCaps = *p.caps
	}
	if p.scope != nil {
		r.Scope = p.scope.ToWire()
		r.SetOverrides(p.scope.OverridesToWire())
	}
	if p.dcaps != nil {
		r.DelegateCaps = *p.dcaps
	}
	if p.dscope != nil {
		r.DelegateScope = p.dscope.ToWire()
	}
	if p.depth != nil {
		r.SpawnDepth = *p.depth
	}
	if p.max != nil {
		r.MaxDescendants = *p.max
	}
}

func (p grantParts) onRekey(r *protocol.CredentialRekeyRequest) {
	if p.caps != nil {
		r.SetCapsPresent(true)
		r.RequestedCaps = *p.caps
	}
	if p.scope != nil {
		r.SetScopePresent(true)
		r.Scope = p.scope.ToWire()
		r.SetOverrides(p.scope.OverridesToWire())
	}
	if p.dcaps != nil {
		r.SetDelegateCapsPresent(true)
		r.DelegateCaps = *p.dcaps
	}
	if p.dscope != nil {
		r.SetDelegateScopePresent(true)
		r.DelegateScope = p.dscope.ToWire()
	}
	if p.depth != nil {
		r.SetSpawnDepthPresent(true)
		r.SpawnDepth = *p.depth
	}
	if p.max != nil {
		r.SetMaxDescendantsPresent(true)
		r.MaxDescendants = *p.max
	}
}

func (p runParts) onOpen(r *protocol.OpenInteractiveRequest) {
	if p.kind != nil {
		r.Kind = *p.kind
	}
	if p.size != nil {
		r.SetInitialRows(p.size[0])
		r.SetInitialCols(p.size[1])
	}
	var ext protocol.OpenInteractiveExt
	if p.record != nil {
		ext.SetRecordSet(true)
		ext.SetRecord(*p.record)
	}
	if p.pty != nil {
		ext.SetPtySet(true)
		ext.SetPty(*p.pty)
	}
	if l := p.layout(); l != nil {
		ext.SetLayoutPresent(true)
		ext.SetLayout(*l)
	}
	if ext != (protocol.OpenInteractiveExt{}) {
		r.SetExtPresent(true)
		r.SetExt(ext)
	}
	if p.deadline != nil || p.quiet != nil || p.blocked != nil || p.queueMs != nil || p.turnEnd != nil {
		var c protocol.BackgroundConditions
		for _, f := range []struct {
			to   *uint64
			from *uint64
		}{{&c.DeadlineMs, p.deadline}, {&c.QuietMs, p.quiet}, {&c.BlockedMs, p.blocked}, {&c.QueueTimeoutMs, p.queueMs}} {
			if f.from != nil {
				*f.to = *f.from
			}
		}
		if p.turnEnd != nil {
			c.TurnEnd = *p.turnEnd
		}
		r.SetConditionsPresent(true)
		r.SetConditions(c)
	}
}

func (p runParts) onSpec(r *protocol.ScheduleSpec) {
	if p.kind != nil {
		r.SetKindPresent(true)
		r.SetKind(*p.kind)
	}
	if p.size != nil {
		r.SetSizePresent(true)
		r.SetInitialRows(p.size[0])
		r.SetInitialCols(p.size[1])
	}
	if p.record != nil {
		r.SetRecordSet(true)
		r.SetRecord(*p.record)
	}
	if p.pty != nil {
		r.SetPtySet(true)
		r.SetPty(*p.pty)
	}
	if l := p.layout(); l != nil {
		r.SetLayoutPresent(true)
		r.SetLayout(*l)
	}
	if p.deadline != nil {
		r.SetDeadlinePresent(true)
		r.SetDeadlineMs(*p.deadline)
	}
	if p.quiet != nil {
		r.SetQuietPresent(true)
		r.SetQuietMs(*p.quiet)
	}
	if p.blocked != nil {
		r.SetBlockedPresent(true)
		r.SetBlockedMs(*p.blocked)
	}
	if p.queueMs != nil {
		r.SetQueueTimeoutPresent(true)
		r.SetQueueTimeoutMs(*p.queueMs)
	}
	if p.turnEnd != nil {
		r.SetTurnEndPresent(true)
		r.SetTurnEnd(*p.turnEnd)
	}
}

func (p runParts) onDecide(r *protocol.IssueDecideRequest) {
	if p.kind != nil {
		r.SetKindPresent(true)
		r.SetKind(*p.kind)
	}
	if p.size != nil {
		r.SetSizePresent(true)
		r.SetInitialRows(p.size[0])
		r.SetInitialCols(p.size[1])
	}
	if p.record != nil {
		r.SetRecordSet(true)
		r.SetRecord(*p.record)
	}
	if p.pty != nil {
		r.SetPtySet(true)
		r.SetPty(*p.pty)
	}
	if l := p.layout(); l != nil {
		r.SetLayoutPresent(true)
		r.SetLayout(*l)
	}
	if p.deadline != nil {
		r.SetDeadlinePresent(true)
		r.SetDeadlineMs(*p.deadline)
	}
	if p.quiet != nil {
		r.SetQuietPresent(true)
		r.SetQuietMs(*p.quiet)
	}
	if p.blocked != nil {
		r.SetBlockedPresent(true)
		r.SetBlockedMs(*p.blocked)
	}
	if p.queueMs != nil {
		r.SetQueueTimeoutPresent(true)
		r.SetQueueTimeoutMs(*p.queueMs)
	}
	if p.turnEnd != nil {
		r.SetTurnEndPresent(true)
		r.SetTurnEnd(*p.turnEnd)
	}
}
