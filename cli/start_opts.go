package cli

import (
	"fmt"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// GrantOpts is the authority a request names, as `session new`, a schedule, an
// issue decision, `caps set` and a credential all take it: nil = not named,
// and what that means is the server's per request (a new task: the zero value;
// a resume, an edit, a caps set or a re-key: what is recorded). A named zero
// (`--caps none`) is an answer of its own.
//
// block is the one writer from it to the wire
// (docs/superpowers/specs/2026-12-30-shared-start-parameters-design.md).
type GrantOpts struct {
	Caps *protocol.Capability
	// Scope gates Overrides and GrantConditions too: they are one half of the
	// authority, so naming --scope-for alone still names a Scope (its zero, the
	// default), and a non-nil Scope with no Overrides clears them.
	Scope     *protocol.TaskScope
	Overrides []protocol.ScopeOverride
	// GrantConditions bound which object an override's bits reach (grant
	// conditions C4): each names one of Overrides by its exact capability
	// list. The bodies travel on their own stream (withConditionsBody).
	GrantConditions []protocol.GrantCondition
	DelegateCaps    *protocol.Capability
	DelegateScope   *protocol.TaskScope
	SpawnDepth      *protocol.SpawnLimit
	MaxDescendants  *protocol.SpawnLimit

	// conditionsStream is the stream the GrantConditions bodies ride, 0 = none:
	// known only when the request is sent.
	conditionsStream uint64
}

// named reports whether o names any part of the authority.
func (o GrantOpts) named() bool {
	return o.Caps != nil || o.Scope != nil || len(o.GrantConditions) != 0 || o.DelegateCaps != nil || o.DelegateScope != nil ||
		o.SpawnDepth != nil || o.MaxDescendants != nil
}

// withConditionsBody is o with the overrides its GrantConditions belong to
// marked, and the conditions encoded for their stream (nil: none to send). A
// condition that matches no --scope-for is refused here, before anything is
// sent.
func (o GrantOpts) withConditionsBody() (GrantOpts, []byte, error) {
	if len(o.GrantConditions) != 0 && o.Scope == nil {
		return o, nil, fmt.Errorf("--grant-condition attaches to a --scope-for override, which is written with --scope")
	}
	body, overrides, err := grantConditionsBody(o.Overrides, o.GrantConditions)
	if err != nil {
		return o, nil, err
	}
	o.Overrides = overrides
	return o, body, nil
}

// block writes the named parts, each with its presence bit.
func (o GrantOpts) block() protocol.GrantBlock {
	var g protocol.GrantBlock
	if o.Caps != nil {
		g.PutCaps(*o.Caps)
	}
	if o.Scope != nil {
		g.PutScope(*o.Scope, o.Overrides)
	}
	if o.DelegateCaps != nil {
		g.PutDelegateCaps(*o.DelegateCaps)
	}
	if o.DelegateScope != nil {
		g.PutDelegateScope(*o.DelegateScope)
	}
	if o.SpawnDepth != nil {
		g.PutSpawnDepth(*o.SpawnDepth)
	}
	if o.MaxDescendants != nil {
		g.PutMaxDescendants(*o.MaxDescendants)
	}
	g.PutConditionsStream(o.conditionsStream)
	return g
}

// RunOpts is how a run is started and when it ends, shared by `session new`, a
// schedule and an issue decision: nil (SizeSet false) = not named, and the
// server's default for that request applies. A named zero duration is sent.
type RunOpts struct {
	Kind *protocol.TaskKind
	// SizeSet: Rows and Cols name the initial terminal size, one value.
	SizeSet    bool
	Rows, Cols uint16
	Record     *bool // --record / --no-record (A-D22)
	Pty        *bool // --pty / --no-pty (A-D33)
	Worktree   *bool // --worktree / --no-worktree (roots-file spec D10)
	Inject     *bool // --inject / --no-inject

	// The background end conditions.
	Deadline, Quiet, Blocked, QueueTimeout *time.Duration
	TurnEnd                                *protocol.TurnEndSignal
}

// named reports whether o names any part of the run.
func (o RunOpts) named() bool { return o != (RunOpts{Rows: o.Rows, Cols: o.Cols}) }

// conditionsNamed reports whether o names any end condition.
func (o RunOpts) conditionsNamed() bool {
	return o.Deadline != nil || o.Quiet != nil || o.Blocked != nil || o.QueueTimeout != nil || o.TurnEnd != nil
}

// block writes the named parts, each with its presence bit.
func (o RunOpts) block() protocol.RunOptions {
	var r protocol.RunOptions
	if o.Kind != nil {
		r.PutKind(*o.Kind)
	}
	if o.SizeSet {
		r.PutSize(o.Rows, o.Cols)
	}
	if o.Record != nil {
		r.PutRecord(*o.Record)
	}
	if o.Pty != nil {
		r.PutPty(*o.Pty)
	}
	if o.Worktree != nil || o.Inject != nil {
		var l protocol.OpenLayout
		if o.Worktree != nil {
			l.SetWorktreeSet(true)
			l.SetWorktree(*o.Worktree)
		}
		if o.Inject != nil {
			l.SetInjectSet(true)
			l.SetInject(*o.Inject)
		}
		r.PutLayout(l)
	}
	// A negative duration wraps to a value the server refuses as out of range.
	for _, c := range []struct {
		d   *time.Duration
		put func(uint64)
	}{{o.Deadline, r.PutDeadlineMs}, {o.Quiet, r.PutQuietMs}, {o.Blocked, r.PutBlockedMs}, {o.QueueTimeout, r.PutQueueTimeoutMs}} {
		if c.d != nil {
			c.put(uint64(*c.d / time.Millisecond))
		}
	}
	if o.TurnEnd != nil {
		r.PutTurnEnd(*o.TurnEnd)
	}
	return r
}
