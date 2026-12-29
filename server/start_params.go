package server

import (
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// grantFromBlock reads a request's authority block as a grant request: a part
// the block does not name is zero with its presence bit off. What an absent
// part means is the caller's: grantFor writes the zero on a fresh task and
// keeps the recorded value on an existing one, grantRequestOver keeps the
// stored one. conds attach to the scope the block writes; a refused body is a
// *BadGrantConditionsError.
func grantFromBlock(g *protocol.GrantBlock, conds protocol.GrantConditions, namer authority.RunnerNamer) (grantRequest, error) {
	r := grantRequest{
		Caps: part(g.Caps()), CapsPresent: g.CapsPresent(),
		Scope: blockScope(g), ScopePresent: g.ScopePresent(),
		DelegateCaps: part(g.DelegateCaps()), DelegateCapsPresent: g.DelegateCapsPresent(),
		DelegateScopePresent: g.DelegateScopePresent(),
		SpawnDepth:           part(g.SpawnDepth()), SpawnDepthPresent: g.SpawnDepthPresent(),
		MaxDescendants: part(g.MaxDescendants()), MaxDescendantsPresent: g.MaxDescendantsPresent(),
	}
	if s := g.DelegateScope(); s != nil {
		r.DelegateScope = authority.ScopeFromWire(*s, nil)
	}
	if err := conditionsOnto(&r.Scope, conds, r.ScopePresent, namer); err != nil {
		return grantRequest{}, err
	}
	return r, nil
}

// blockScope is the scope half a block names, without its grant conditions;
// the zero scope when it names none.
func blockScope(g *protocol.GrantBlock) authority.Scope {
	s := g.Scope()
	if s == nil {
		return authority.Scope{}
	}
	return authority.ScopeFromWire(*s, part(g.Overrides()))
}

// overlayConditions is base with the end conditions run names written over it.
// A named zero is written: what zero means is the condition's own rule
// (WithDefaults).
func overlayConditions(base protocol.BackgroundConditions, run *protocol.RunOptions) protocol.BackgroundConditions {
	over := func(to *uint64, v *uint64) {
		if v != nil {
			*to = *v
		}
	}
	over(&base.DeadlineMs, run.DeadlineMs())
	over(&base.QuietMs, run.QuietMs())
	over(&base.BlockedMs, run.BlockedMs())
	over(&base.QueueTimeoutMs, run.QueueTimeoutMs())
	if te := run.TurnEnd(); te != nil {
		base.TurnEnd = *te
	}
	return base
}

// part is a block's value, zero when the block does not carry it (the
// generated accessors answer nil then).
func part[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// namedCaps is every capability a block names, as the grant or as the
// delegation bound.
func namedCaps(g *protocol.GrantBlock) protocol.Capability {
	return part(g.Caps()) | part(g.DelegateCaps())
}
