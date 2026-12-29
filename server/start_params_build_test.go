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

func (p grantParts) block() protocol.GrantBlock {
	var g protocol.GrantBlock
	if p.caps != nil {
		g.PutCaps(*p.caps)
	}
	if p.scope != nil {
		g.PutScope(p.scope.ToWire(), p.scope.OverridesToWire())
	}
	if p.dcaps != nil {
		g.PutDelegateCaps(*p.dcaps)
	}
	if p.dscope != nil {
		g.PutDelegateScope(p.dscope.ToWire())
	}
	if p.depth != nil {
		g.PutSpawnDepth(*p.depth)
	}
	if p.max != nil {
		g.PutMaxDescendants(*p.max)
	}
	return g
}

func (p grantParts) onOpen(r *protocol.OpenInteractiveRequest)  { r.Grant = p.block() }
func (p grantParts) onSpec(r *protocol.ScheduleSpec)            { r.Grant = p.block() }
func (p grantParts) onDecide(r *protocol.IssueDecideRequest)    { r.Grant = p.block() }
func (p grantParts) onSetCaps(r *protocol.SetCapsRequest)       { r.Grant = p.block() }
func (p grantParts) onIssue(r *protocol.CredentialIssueRequest) { r.Grant = p.block() }
func (p grantParts) onRekey(r *protocol.CredentialRekeyRequest) { r.Grant = p.block() }

// put writes the named parts onto r, leaving what is there otherwise.
func (p runParts) put(r *protocol.RunOptions) {
	if p.kind != nil {
		r.PutKind(*p.kind)
	}
	if p.size != nil {
		r.PutSize(p.size[0], p.size[1])
	}
	if p.record != nil {
		r.PutRecord(*p.record)
	}
	if p.pty != nil {
		r.PutPty(*p.pty)
	}
	if p.worktree != nil || p.inject != nil {
		var l protocol.OpenLayout
		if p.worktree != nil {
			l.SetWorktreeSet(true)
			l.SetWorktree(*p.worktree)
		}
		if p.inject != nil {
			l.SetInjectSet(true)
			l.SetInject(*p.inject)
		}
		r.PutLayout(l)
	}
	if p.deadline != nil {
		r.PutDeadlineMs(*p.deadline)
	}
	if p.quiet != nil {
		r.PutQuietMs(*p.quiet)
	}
	if p.blocked != nil {
		r.PutBlockedMs(*p.blocked)
	}
	if p.queueMs != nil {
		r.PutQueueTimeoutMs(*p.queueMs)
	}
	if p.turnEnd != nil {
		r.PutTurnEnd(*p.turnEnd)
	}
}

func (p runParts) onOpen(r *protocol.OpenInteractiveRequest) { p.put(&r.Run) }
func (p runParts) onSpec(r *protocol.ScheduleSpec)           { p.put(&r.Run) }
func (p runParts) onDecide(r *protocol.IssueDecideRequest)   { p.put(&r.Run) }

// putConditions makes c's non-zero conditions the ones r names, and no others.
func putConditions(r *protocol.RunOptions, c protocol.BackgroundConditions) {
	for _, f := range []struct {
		ms   uint64
		put  func(uint64)
		drop func(bool) bool
	}{
		{c.DeadlineMs, r.PutDeadlineMs, r.SetDeadlinePresent},
		{c.QuietMs, r.PutQuietMs, r.SetQuietPresent},
		{c.BlockedMs, r.PutBlockedMs, r.SetBlockedPresent},
		{c.QueueTimeoutMs, r.PutQueueTimeoutMs, r.SetQueueTimeoutPresent},
	} {
		if f.ms != 0 {
			f.put(f.ms)
		} else {
			f.drop(false)
		}
	}
	if c.TurnEnd != protocol.TurnEndSignal_Unset {
		r.PutTurnEnd(c.TurnEnd)
	} else {
		r.SetTurnEndPresent(false)
	}
}
