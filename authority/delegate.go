package authority

import (
	"errors"
	"fmt"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Grant is the authority written onto one task: what it may do (Caps, Scope)
// and what it may hand to the tasks it grants to (DelegateCaps,
// DelegateScope — its delegation bound).
//
// The zero bound delegates no bits and reads its ids as a subtree around the
// holder: its own id and its descendants'. That is the default every task
// gets, a legacy record included, because both zero values already mean it.
//
// DelegateScope never carries Overrides: the bound is one ceiling for every
// bit, and a per-capability bound is deliberately not expressible.
//
// SpawnDepth and MaxDescendants are the task's spawn limits (spawn_limit.go);
// their zero value is unbounded.
type Grant struct {
	Caps           protocol.Capability
	Scope          Scope
	DelegateCaps   protocol.Capability
	DelegateScope  Scope
	SpawnDepth     protocol.SpawnLimit
	MaxDescendants protocol.SpawnLimit
}

// Granter is one task about to write a Grant onto another, measured twice:
// by its own scope, as Attenuate and ClampUnder measure a creator, and by its
// delegation bound read as a scope AROUND IT. The second reading is the
// ceiling — the ids it names are the ones this task may write into a child's
// scope, so a subtree ceiling admits the granter's own id and its
// descendants' with no list, which is what the supervisor recipes need.
//
// A nil *Granter is an operator connection: unbounded, as its own caps are.
type Granter struct {
	held Grant
	own  *Reach
	ceil *Reach
}

// ceilingBit is the bit the ceiling's action set is asked about. Any single
// bit gives the same answer: the ceiling carries no overrides, so ForCap
// returns its base for every bit.
const ceilingBit = protocol.Capability_FileRead

// NewGranter measures the task hex, holding held, over the creator index
// children.
func NewGranter(hex string, held Grant, children map[string][]string) *Granter {
	return &Granter{
		held: held,
		own:  NewReach(hex, held.Scope, children),
		ceil: NewReach(hex, held.DelegateScope, children),
	}
}

// InvalidScopeError is a scope inconsistent on its own terms (Validate).
type InvalidScopeError struct{ Err error }

func (e *InvalidScopeError) Error() string { return "invalid scope: " + e.Err.Error() }
func (e *InvalidScopeError) Unwrap() error { return e.Err }

// OutOfReachError is an id outside the granter's own scope.
type OutOfReachError struct{ ID string }

func (e *OutOfReachError) Error() string { return "scope id " + e.ID + " is outside your own scope" }

// OutOfDelegationError is an id the granter could name for itself but may not
// hand down: outside its delegation bound. Kept apart from OutOfReachError
// because an agent told "outside your own scope" about an id it can act on
// would go and look at the wrong field. Field is the flag the id came in:
// "scope" or "delegate-scope".
type OutOfDelegationError struct {
	ID    string
	Field string
}

func (e *OutOfDelegationError) Error() string {
	return e.Field + " id " + e.ID + " is outside what you may delegate (see whoami: delegate-scope)"
}

// ChildCaps is the mask a task granted by g holds: g's caps, inside what g may
// delegate, inside the request. It is the mask a grant would WRITE; a request
// naming a bit it drops is refused by RefuseCaps before this is used, so a
// bit is never lost without a word. Capability_All is every bit, like any
// other mask: it is no shorthand for "what g may delegate" (Delegable is).
func (g *Granter) ChildCaps(requested protocol.Capability) protocol.Capability {
	if g == nil {
		return requested
	}
	return g.held.Caps & g.held.DelegateCaps & requested
}

// Delegable is the bits g could hand to a task it creates: what it holds, inside
// what it may delegate. An internal question ("what could a child receive"),
// not something a request can spell with an alias.
func (g *Granter) Delegable() protocol.Capability {
	return g.ChildCaps(protocol.Capability_All)
}

// CapsNotGrantableError is a request naming bits g cannot write onto the task:
// NotHeld are bits g does not hold, NotDelegable bits it holds but may not
// hand down (its delegation bound). Field is the flag the mask came in, "caps"
// or "delegate-caps". A delegation bound may name a bit its writer does not
// hold, so only NotDelegable is ever set for "delegate-caps".
type CapsNotGrantableError struct {
	Field                 string
	NotHeld, NotDelegable protocol.Capability
	Delegate              protocol.Capability // g's own bound, for the message
}

func (e *CapsNotGrantableError) Error() string {
	var parts []string
	if e.NotHeld != 0 {
		parts = append(parts, CapsLabel(e.NotHeld)+" not held by you")
	}
	if e.NotDelegable != 0 {
		parts = append(parts, CapsLabel(e.NotDelegable)+" outside what you may delegate (whoami: delegate="+CapsLabel(e.Delegate)+")")
	}
	return e.Field + " refused: " + strings.Join(parts, "; ") + "; narrow the request, or ask the operator to widen your delegate"
}

// RefuseCaps is nil when g can write every bit of requested as the task's caps,
// else a *CapsNotGrantableError naming what it cannot and why.
func (g *Granter) RefuseCaps(requested protocol.Capability) error {
	if g == nil {
		return nil
	}
	missing := requested &^ g.ChildCaps(requested)
	if missing == 0 {
		return nil
	}
	return &CapsNotGrantableError{Field: "caps", NotHeld: missing &^ g.held.Caps,
		NotDelegable: missing & g.held.Caps, Delegate: g.held.DelegateCaps}
}

// RefuseDelegateCaps is nil when requested lies inside g's own delegation
// bound, which is the only ceiling a bound has (ChildBound).
func (g *Granter) RefuseDelegateCaps(requested protocol.Capability) error {
	if g == nil {
		return nil
	}
	if missing := requested &^ g.held.DelegateCaps; missing != 0 {
		return &CapsNotGrantableError{Field: "delegate-caps", NotDelegable: missing, Delegate: g.held.DelegateCaps}
	}
	return nil
}

// ScopeNotGrantableError is a requested scope whose ranks reach above g's
// delegation ceiling: Ranks names each one the way the request spelled it
// (the action base, the visibility rank, a --scope-for entry's rank). Field
// is the flag the scope came in, "scope" or "delegate-scope"; Ceiling is g's
// own delegate-scope, for the message.
type ScopeNotGrantableError struct {
	Field   string
	Ranks   []string
	Ceiling Scope
}

func (e *ScopeNotGrantableError) Error() string {
	return e.Field + " refused: " + strings.Join(e.Ranks, "; ") +
		" above what you may delegate (whoami: delegate-scope=" + rankPair(e.Ceiling) +
		"); narrow the request, or ask the operator to widen your delegate-scope"
}

// rankPair is a scope's two ranks as the --scope grammar writes them,
// visibility first: "subtree", or "none/subtree" (visibility none, action
// subtree) when the two differ.
func rankPair(s Scope) string {
	if v := s.VisRank(); v != s.Base {
		return v.String() + "/" + s.Base.String()
	}
	return s.Base.String()
}

// RefuseScopeRanks is nil when no rank of the requested scope reaches above
// g's delegation ceiling, else a *ScopeNotGrantableError naming every one
// that does. It is RefuseCaps for scope: the ceiling's ranks are what g may
// hand down, and a grant past them used to be narrowed without a word. Ids
// are not this check's: an id outside the ceiling is refused by ChildScope.
// The default scope (DefaultScope, what an omitted --scope sends: the wire
// does not tell it from a typed `subtree`) is never refused; under a ceiling
// below it, it is still narrowed to the ceiling, as an omitted --caps is none.
func (g *Granter) RefuseScopeRanks(req Scope) error {
	return g.refuseRanks(req, "scope")
}

// RefuseDelegateScopeRanks is RefuseScopeRanks for the delegation bound a
// grant writes (--delegate-scope), whose ceiling is the same (ChildBound).
func (g *Granter) RefuseDelegateScopeRanks(req Scope) error {
	return g.refuseRanks(req, "delegate-scope")
}

func (g *Granter) refuseRanks(req Scope, field string) error {
	if g == nil || isDefaultScope(req) {
		return nil
	}
	c := g.held.DelegateScope
	above := func(b, ceiling protocol.ScopeBase) bool { return BaseRank(b) > BaseRank(ceiling) }
	var ranks []string
	baseAbove := above(req.Base, c.Base)
	if baseAbove {
		ranks = append(ranks, "action base "+req.Base.String())
	}
	// A visibility rank the request did not spell follows its base: that one
	// typed value is reported once, as the base.
	if above(req.VisRank(), c.VisRank()) && (req.VisBasePresent || !baseAbove) {
		ranks = append(ranks, "visibility "+req.VisRank().String())
	}
	for _, o := range req.Overrides {
		if above(o.Base, c.Base) {
			ranks = append(ranks, "--scope-for "+CapsLabel(o.Caps)+"="+o.Base.String())
		}
	}
	if len(ranks) == 0 {
		return nil
	}
	return &ScopeNotGrantableError{Field: field, Ranks: ranks, Ceiling: c}
}

// RefuseGrant is every reason g may not write the halves of a grant a request
// writes, in one error (nil when there is none): each bit outside what g holds
// or may delegate, and each scope rank above g's delegation ceiling, for the
// caps, the scope and the two halves of the bound. A nil half is one the
// request does not write. The server's grant sites (grantFor) and caps
// what-if both ask this, so a what-if refuses exactly what the server does.
func (g *Granter) RefuseGrant(caps, delegateCaps *protocol.Capability, scope, delegateScope *Scope) error {
	var refusals []error
	if caps != nil {
		refusals = append(refusals, g.RefuseCaps(*caps))
	}
	if delegateCaps != nil {
		refusals = append(refusals, g.RefuseDelegateCaps(*delegateCaps))
	}
	if scope != nil {
		refusals = append(refusals, g.RefuseScopeRanks(*scope))
	}
	if delegateScope != nil {
		refusals = append(refusals, g.RefuseDelegateScopeRanks(*delegateScope))
	}
	return errors.Join(refusals...)
}

// isDefaultScope reports whether s is exactly DefaultScope: no visibility
// rank of its own, no exclude_self, no ids, no overrides.
func isDefaultScope(s Scope) bool {
	return s.Base == protocol.ScopeBase_Subtree && !s.VisBasePresent && !s.ExcludeSelf &&
		len(s.IDs) == 0 && len(s.VisIDs) == 0 && len(s.Overrides) == 0
}

// ChildScope is the scope a task granted by g gets: Attenuate against g's own
// scope, then the ceiling. held is the mask the task will hold. An id must
// pass both — inside g's own reach and inside what g may delegate.
func (g *Granter) ChildScope(req Scope, held protocol.Capability) (Scope, error) {
	if g == nil {
		out, offender, ok := Attenuate(req, held, nil)
		if !ok {
			return Scope{}, attenuateError(offender)
		}
		return out, nil
	}
	out, offender, ok := Attenuate(req, held, g.own)
	if !ok {
		return Scope{}, attenuateError(offender)
	}
	return g.ceiling(out, "scope", false)
}

// KeptScopeError is a grant that adds Caps without writing the scope, onto a
// task whose recorded scope does not carry the granter's condition on them.
type KeptScopeError struct{ Caps protocol.Capability }

func (e *KeptScopeError) Error() string {
	return "you hold " + CapsLabel(e.Caps) + " under a condition the task's recorded scope does not carry, and this grant keeps that scope; " +
		"write the scope too (--scope), or approve with --scope-for and --grant-condition"
}

// RefuseKeptScope is nil when g may add the bits after has over before to a
// task whose scope, kept, stays as recorded. The recorded ranks and ids are
// kept even where they are wider than g's (delegated-regrant spec R11); g's
// condition on a bit is not dropped that way: the scope may have been written
// when the task did not hold the bit, so nothing put the condition on it.
func (g *Granter) RefuseKeptScope(before, after protocol.Capability, kept Scope) error {
	if g == nil {
		return nil
	}
	var wider protocol.Capability
	added := ExercisedBits(after) &^ ExercisedBits(before)
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		if added&bit != 0 && g.held.Scope.CondFor(bit) != nil && !g.held.Scope.coversCond(bit, kept.CondFor(bit)) {
			wider |= bit
		}
	}
	if wider != 0 {
		return &KeptScopeError{Caps: wider}
	}
	return nil
}

// attenuateError types Attenuate's offender: a consistency failure arrives
// prefixed, anything else is an id.
func attenuateError(offender string) error {
	const prefix = "invalid scope: "
	if len(offender) >= len(prefix) && offender[:len(prefix)] == prefix {
		return &InvalidScopeError{Err: fmt.Errorf("%s", offender[len(prefix):])}
	}
	if len(offender) >= len(widerPrefix) && offender[:len(widerPrefix)] == widerPrefix {
		return &WiderConditionError{Caps: capsFromLabel(offender[len(widerPrefix):])}
	}
	return &OutOfReachError{ID: offender}
}

// ChildBound is the delegation bound a task granted by g gets: the request
// inside g's own bound, so the limit carries down the chain. childHex is the
// task's id, "" for one not yet created.
//
// The caps are intersected with g's bound only, not with g's caps: the bound
// is kept as written and every use intersects with the holder's caps, so a
// bit granted to the child later is delegable if its bound still names it.
//
// exclude_self is forced on when the child is not among the action ids g may
// hand down: otherwise, under a none ceiling, the child could hand its own id
// to a grandchild although g may not hand that id to anyone.
//
// The caps come back even when the scope half is refused: the two halves are
// re-granted independently on a resume, so a refusal of the one not being
// written must not change the one that is.
func (g *Granter) ChildBound(reqCaps protocol.Capability, req Scope, childHex string) (protocol.Capability, Scope, error) {
	caps := reqCaps
	if g != nil {
		caps &= g.held.DelegateCaps
	}
	if len(req.Overrides) != 0 {
		return caps, Scope{}, &InvalidScopeError{Err: fmt.Errorf("a delegation bound carries no per-capability overrides")}
	}
	if err := Validate(req); err != nil {
		return caps, Scope{}, &InvalidScopeError{Err: err}
	}
	req.IDs, req.VisIDs = NormalizeIDs(req.IDs), NormalizeIDs(req.VisIDs)
	if g == nil {
		return caps, req, nil
	}
	out, err := g.ceiling(req, "delegate-scope", false)
	if err != nil {
		return caps, Scope{}, err
	}
	out.ExcludeSelf = out.ExcludeSelf || !g.coversChild(childHex)
	return caps, out, nil
}

// ClampDescendant re-imposes g's whole grant on a descendant d after g's
// bound was rewritten: caps and scope as a cascade clamps them today, then
// the ceiling, then d's own bound inside g's. A cascade has no caller to
// refuse, so an id outside the ceiling is dropped. d's spawn limits are
// carried over unchanged: no cascade changes them. g must not be nil.
func (g *Granter) ClampDescendant(d Grant, dHex string) Grant {
	caps := d.Caps & g.held.Caps & g.held.DelegateCaps
	scope, _ := g.ceiling(ClampUnder(d.Scope, caps, g.own), "scope", true)
	bound, _ := g.ceiling(d.DelegateScope, "delegate-scope", true)
	bound.ExcludeSelf = bound.ExcludeSelf || !g.coversChild(dHex)
	return Grant{Caps: caps, Scope: scope, DelegateCaps: d.DelegateCaps & g.held.DelegateCaps, DelegateScope: bound,
		SpawnDepth: d.SpawnDepth, MaxDescendants: d.MaxDescendants}
}

// coversChild reports whether a task is among the action ids g may hand
// down. A task not yet created has no id an id list could name, so the
// ceiling's ranks decide: its base must reach a new child AND its visibility
// rank must see one, since an action id must also be visible (Reach.Reaches).
// A `subtree/none` ceiling reaches the child by base and does not see it.
func (g *Granter) coversChild(childHex string) bool {
	if childHex == "" {
		c := g.held.DelegateScope
		return CoversNewChild(c, ceilingBit) && BaseRank(c.VisRank()) >= BaseRank(protocol.ScopeBase_Subtree)
	}
	return g.ceil.Reaches(childHex, ceilingBit)
}

// ceiling bounds s by g's delegation bound C: every rank at most C's, every
// action id inside the ids C lets g hand down as action ids, every view-only
// id inside those it may hand down at all. A refused id is an
// OutOfDelegationError naming field, or with drop it is left out.
// exclude_self only ever narrows and is left alone.
func (g *Granter) ceiling(s Scope, field string, drop bool) (Scope, error) {
	c := g.held.DelegateScope
	var refused string
	keep := func(ids []string, bits protocol.Capability) []string {
		if refused != "" {
			return nil
		}
		out := ids[:0:0]
		for _, id := range ids {
			if g.ceil.Reaches(id, bits) {
				out = append(out, id)
			} else if !drop {
				refused = id
				return nil
			}
		}
		return out
	}

	out := Scope{
		Base:        MinBase(s.Base, c.Base),
		ExcludeSelf: s.ExcludeSelf,
		IDs:         keep(s.IDs, ceilingBit),
	}
	// Written explicitly only once the rank no longer follows the clamped
	// base, so the result has the one encoding Validate accepts.
	if vis := MinBase(s.VisRank(), c.VisRank()); vis != out.Base {
		out.VisBasePresent, out.VisBase = true, vis
	}
	for _, o := range s.Overrides {
		o.Base = MinBase(o.Base, c.Base)
		o.IDs = keep(o.IDs, ceilingBit)
		// A runner a condition names is reached whatever the scope, so under a
		// ceiling that is not global g hands down only the runners its own
		// condition names.
		if c.Base != protocol.ScopeBase_Global && o.Cond != nil && o.Cond.Kind == protocol.ConditionKind_RunnerOpSet {
			own := g.held.Scope.CondFor(protocol.Capability_RunnerMaint)
			if !own.coversNamed(o.Cond) {
				if !drop {
					return Scope{}, &WiderConditionError{Caps: o.Caps}
				}
				o.Cond = meetRunnerOps(o.Cond, false, own, false)
			}
		}
		out.Overrides = append(out.Overrides, o)
	}
	out.VisIDs = keep(s.VisIDs, protocol.Capability_None)
	if refused != "" {
		return Scope{}, &OutOfDelegationError{ID: refused, Field: field}
	}
	return out, nil
}
