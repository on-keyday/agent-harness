package authority

import (
	"fmt"
	"slices"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A scope is written whole, so a re-grant that names a scope also rewrites, on
// every bit the task keeps, the condition and the range (which tasks the bit
// reaches) — the bits the granter could not grant among them, on which it has
// nothing of its own for Attenuate to compare with. The comparisons here are
// with what the task holds now.

// KeptChange is one thing a re-grant changes on Caps, bits the task holds
// before and after: the condition, from Was to Now (nil for none), or, when
// WasRange and NowRange are set, the range.
type KeptChange struct {
	Caps               protocol.Capability
	Was, Now           *Condition
	WasRange, NowRange *Range
	// tasks is how many tasks UnrestorableWarning found it on.
	tasks int
}

// IsRange reports whether the change is of the range, not of the condition.
func (c KeptChange) IsRange() bool { return c.NowRange != nil }

// same reports whether c and d are the same change, whatever their bits.
func (c KeptChange) same(d KeptChange) bool {
	if c.IsRange() != d.IsRange() {
		return false
	}
	if c.IsRange() {
		return c.WasRange.Label() == d.WasRange.Label() && c.NowRange.Label() == d.NowRange.Label()
	}
	return c.Was.Equal(d.Was) && c.Now.Equal(d.Now)
}

// Range is the part of a scope one bit's targets come from (Scope.ForCap).
type Range struct {
	Base        protocol.ScopeBase
	ExcludeSelf bool
	IDs         []string
}

func rangeOf(s Scope, bit protocol.Capability) *Range {
	base, excl, ids := s.ForCap(bit)
	return &Range{Base: base, ExcludeSelf: excl, IDs: ids}
}

// Label is the range as --scope-for takes it.
func (r *Range) Label() string {
	return ScopeLabel(Scope{Base: r.Base, ExcludeSelf: r.ExcludeSelf, IDs: r.IDs}.ToWire())
}

// maxChangeLabel cuts one condition or range in a message, and
// changesTextBudget stops listing changes: a refusal and a warning ride in a
// response that is one datagram.
const (
	maxChangeLabel    = 120
	changesTextBudget = 480
)

func cutLabel(l string) string {
	if len(l) > maxChangeLabel {
		l = strings.ToValidUTF8(l[:maxChangeLabel], "") + "…"
	}
	return l
}

func conditionText(c *Condition) string {
	if c == nil {
		return "(none)"
	}
	return cutLabel(c.Label())
}

// rangesText is "was → now". When either is too long to print whole, the ids
// in both are counted instead of listed: cut from the end, two long lists that
// differ late would read the same.
func rangesText(was, now *Range) string {
	w, n, shared := *was, *now, ""
	if len(w.Label()) > maxChangeLabel || len(n.Label()) > maxChangeLabel {
		w.IDs, n.IDs = idsNotIn(was.IDs, now.IDs), idsNotIn(now.IDs, was.IDs)
		if k := len(was.IDs) - len(w.IDs); k > 0 {
			shared = fmt.Sprintf(" (and %d ids in both)", k)
		}
	}
	return cutLabel(w.Label()) + " → " + cutLabel(n.Label()) + shared
}

func idsNotIn(ids, other []string) []string {
	var out []string
	for _, id := range ids {
		if !slices.Contains(other, id) {
			out = append(out, id)
		}
	}
	return out
}

func (c KeptChange) String() string {
	s := CapsLabel(c.Caps)
	if c.IsRange() {
		s += " range " + rangesText(c.WasRange, c.NowRange)
	} else {
		s += " " + conditionText(c.Was) + " → " + conditionText(c.Now)
	}
	if c.tasks > 1 {
		s += fmt.Sprintf(" (on %d tasks)", c.tasks)
	}
	return s
}

// ChangeKinds says what changes are of: "condition", "range" or "condition and
// range".
func ChangeKinds(changes []KeptChange) string {
	var conds, ranges bool
	for _, c := range changes {
		conds, ranges = conds || !c.IsRange(), ranges || c.IsRange()
	}
	switch {
	case conds && ranges:
		return "condition and range"
	case ranges:
		return "range"
	}
	return "condition"
}

// changesText lists changes up to changesTextBudget bytes, at least one, and
// says how many it left out.
func changesText(changes []KeptChange) string {
	var b strings.Builder
	for i, c := range changes {
		s := c.String()
		if i > 0 && b.Len()+len(s) > changesTextBudget {
			fmt.Fprintf(&b, "; and %d more", len(changes)-i)
			break
		}
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(s)
	}
	return b.String()
}

// WidenedError is a written scope that would drop or widen conditions, or widen
// ranges, on bits the granter could not grant the task itself.
type WidenedError struct{ Changes []KeptChange }

func (e *WidenedError) Error() string {
	what, how := "a condition on a capability", "write that condition as it is or narrower (--scope-for with --grant-condition)"
	switch ChangeKinds(e.Changes) {
	case "range":
		what, how = "the range of a capability", "write that range as it is or narrower (--scope-for), leave --scope out"
	case "condition and range":
		what, how = "a condition on and the range of a capability", "write both as they are or narrower (--scope-for with --grant-condition), leave --scope out"
	}
	return "scope refused: it widens " + what + " you cannot grant: " + changesText(e.Changes) + "; " + how + ", or ask the operator"
}

// keptChanges is, on every bit exercised both before and after, the condition
// that differs and that cond selects, and the range that differs and that rng
// selects, bits with the same change together. A bit no task scope bounds
// (UnscopedCaps) has no range.
func keptChanges(before, after Grant, cond func(bit protocol.Capability, was, now *Condition) bool, rng func(bit protocol.Capability) bool) []KeptChange {
	kept := ExercisedBits(before.Caps) & ExercisedBits(after.Caps)
	var out []KeptChange
	add := func(c KeptChange) {
		for i := range out {
			if out[i].same(c) {
				out[i].Caps |= c.Caps
				return
			}
		}
		out = append(out, c)
	}
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		if kept&bit == 0 {
			continue
		}
		if was, now := before.Scope.CondFor(bit), after.Scope.CondFor(bit); !was.Equal(now) && cond(bit, was, now) {
			add(KeptChange{Caps: bit, Was: was, Now: now})
		}
		if UnscopedCaps&bit != 0 {
			continue
		}
		if was, now := rangeOf(before.Scope, bit), rangeOf(after.Scope, bit); was.Label() != now.Label() && rng(bit) {
			add(KeptChange{Caps: bit, WasRange: was, NowRange: now})
		}
	}
	return out
}

// grantable reports whether g could write bit onto a task: it holds the bit
// and may hand it down.
func (g *Granter) grantable(bit protocol.Capability) bool {
	return ExercisedBits(g.Delegable())&bit != 0
}

// rangeInside reports whether everything the task id reaches through bit under
// inner it reaches under outer. The target sets are compared, not the way they
// are written: an id already in the task's subtree adds nothing to a subtree.
// The ranks are compared too, because the sets are today's: a task with no
// descendants reaches itself alone under none and under subtree, until it has
// some. As in Attenuate, an id is judged by the tree as it is now.
func (g *Granter) rangeInside(id string, bit protocol.Capability, inner, outer Scope) bool {
	outAll, outSet := ActionSet(id, outer, bit, g.own.children)
	if outAll {
		return true
	}
	inAll, inSet := ActionSet(id, inner, bit, g.own.children)
	if inAll || BaseRank(rangeOf(inner, bit).Base) > BaseRank(rangeOf(outer, bit).Base) {
		return false
	}
	for x := range inSet {
		if !outSet[x] {
			return false
		}
	}
	return true
}

// couldWriteRange reports whether g, writing on the task id the range s gives
// bit, would get all of it: the grant's own checks are asked, for that bit
// alone.
func (g *Granter) couldWriteRange(id string, bit protocol.Capability, s Scope) bool {
	if !g.grantable(bit) {
		return false
	}
	r := rangeOf(s, bit)
	req := Scope{Base: protocol.ScopeBase_None, Overrides: []ScopeOverride{{Caps: bit, Base: r.Base, ExcludeSelf: r.ExcludeSelf, IDs: r.IDs}}}
	if g.RefuseScopeRanks(req) != nil {
		return false
	}
	got, err := g.ChildScope(req, bit)
	return err == nil && g.rangeInside(id, bit, req, got)
}

// RefuseWidened is nil when, on every bit the task id keeps that g could not
// grant it, the condition and the range after stay inside those before; else a
// *WidenedError naming each bit with both. A bit g may grant is left to
// Attenuate, which bounds it by g's own condition and range: g could write that
// bit there anyway. What the task sees is no bit's range, and is bounded by
// what g sees. nil g (the operator) is refused nothing.
func (g *Granter) RefuseWidened(id string, before, after Grant) error {
	if g == nil {
		return nil
	}
	changes := keptChanges(before, after, func(bit protocol.Capability, _, now *Condition) bool {
		return !g.grantable(bit) && !before.Scope.coversCond(bit, now)
	}, func(bit protocol.Capability) bool {
		return !g.grantable(bit) && !g.rangeInside(id, bit, after.Scope, before.Scope)
	})
	if len(changes) == 0 {
		return nil
	}
	return &WidenedError{Changes: changes}
}

// Unrestorable is the conditions and ranges a write by g narrows on bits the
// task id keeps and that g could not put back: a bit g cannot grant
// (RefuseWidened), or an earlier condition or range wider than g may write. It
// is nil for the operator, who can write any.
func (g *Granter) Unrestorable(id string, before, after Grant) []KeptChange {
	if g == nil {
		return nil
	}
	return keptChanges(before, after, func(bit protocol.Capability, was, _ *Condition) bool {
		return !after.Scope.coversCond(bit, was) && !(g.grantable(bit) && g.held.Scope.coversCond(bit, was))
	}, func(bit protocol.Capability) bool {
		return !g.rangeInside(id, bit, before.Scope, after.Scope) && !g.couldWriteRange(id, bit, before.Scope)
	})
}

// UnrestorableWarning is what the granter is told about changes it cannot
// undo, "" for none. The same change on several tasks (a cascade) is one, with
// their number.
func UnrestorableWarning(changes []KeptChange) string {
	if len(changes) == 0 {
		return ""
	}
	var merged []KeptChange
next:
	for _, c := range changes {
		c.tasks = 1
		for i := range merged {
			if m := &merged[i]; m.Caps == c.Caps && m.same(c) {
				m.tasks++
				continue next
			}
		}
		merged = append(merged, c)
	}
	changes = merged
	return "warning: you cannot undo this " + ChangeKinds(changes) + " change yourself, only the operator or a task that may grant the capability can: " +
		changesText(changes)
}
