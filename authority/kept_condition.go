package authority

import (
	"fmt"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A scope is written whole, conditions included, so a re-grant that names a
// scope also rewrites the condition on every bit the task keeps — the bits the
// granter could not grant among them, on which it has no condition of its own
// for Attenuate to compare with. The comparisons here are with the condition
// the task holds now.

// ConditionChange is one condition a re-grant changes: Was and Now are the
// conditions on Caps before and after, nil for none.
type ConditionChange struct {
	Caps     protocol.Capability
	Was, Now *Condition
	// tasks is how many tasks UnrestorableWarning found it on.
	tasks int
}

// maxConditionLabel cuts one condition in a message, and conditionTextBudget
// stops listing changes: a refusal and a warning ride in a response that is
// one datagram.
const (
	maxConditionLabel   = 120
	conditionTextBudget = 480
)

func conditionText(c *Condition) string {
	if c == nil {
		return "(none)"
	}
	l := c.Label()
	if len(l) > maxConditionLabel {
		l = strings.ToValidUTF8(l[:maxConditionLabel], "") + "…"
	}
	return l
}

func (c ConditionChange) String() string {
	s := CapsLabel(c.Caps) + " " + conditionText(c.Was) + " → " + conditionText(c.Now)
	if c.tasks > 1 {
		s += fmt.Sprintf(" (on %d tasks)", c.tasks)
	}
	return s
}

// changesText lists changes up to conditionTextBudget bytes, at least one, and
// says how many it left out.
func changesText(changes []ConditionChange) string {
	var b strings.Builder
	for i, c := range changes {
		s := c.String()
		if i > 0 && b.Len()+len(s) > conditionTextBudget {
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

// WidenedConditionError is a written scope that would drop or widen conditions
// on bits the granter could not grant the task itself.
type WidenedConditionError struct{ Changes []ConditionChange }

func (e *WidenedConditionError) Error() string {
	return "scope refused: it widens a condition on a capability you cannot grant: " + changesText(e.Changes) +
		"; write that condition as it is or narrower (--scope-for with --grant-condition), or ask the operator"
}

// keptConditionChanges is every bit exercised both before and after whose
// condition differs and that pick selects, bits with the same change together.
func keptConditionChanges(before, after Grant, pick func(bit protocol.Capability, was, now *Condition) bool) []ConditionChange {
	kept := ExercisedBits(before.Caps) & ExercisedBits(after.Caps)
	var out []ConditionChange
next:
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		if kept&bit == 0 {
			continue
		}
		was, now := before.Scope.CondFor(bit), after.Scope.CondFor(bit)
		if was.Equal(now) || !pick(bit, was, now) {
			continue
		}
		for i := range out {
			if out[i].Was.Equal(was) && out[i].Now.Equal(now) {
				out[i].Caps |= bit
				continue next
			}
		}
		out = append(out, ConditionChange{Caps: bit, Was: was, Now: now})
	}
	return out
}

// grantable reports whether g could write bit onto a task: it holds the bit
// and may hand it down.
func (g *Granter) grantable(bit protocol.Capability) bool {
	return ExercisedBits(g.Delegable())&bit != 0
}

// RefuseWidenedConditions is nil when, on every bit the task keeps that g could
// not grant it, the condition after stays inside the one before; else a
// *WidenedConditionError naming each bit and its condition. A bit g may grant
// is left to Attenuate, which bounds it by g's own condition: g could write
// that bit there anyway. nil g (the operator) is refused nothing.
func (g *Granter) RefuseWidenedConditions(before, after Grant) error {
	if g == nil {
		return nil
	}
	changes := keptConditionChanges(before, after, func(bit protocol.Capability, _, now *Condition) bool {
		return !g.grantable(bit) && !before.Scope.coversCond(bit, now)
	})
	if len(changes) == 0 {
		return nil
	}
	return &WidenedConditionError{Changes: changes}
}

// Unrestorable is the conditions a write by g narrows on bits the task keeps
// and that g could not put back: a bit g cannot grant
// (RefuseWidenedConditions), or an earlier condition wider than g's own. It is
// nil for the operator, who can write any condition.
func (g *Granter) Unrestorable(before, after Grant) []ConditionChange {
	if g == nil {
		return nil
	}
	return keptConditionChanges(before, after, func(bit protocol.Capability, was, _ *Condition) bool {
		return !after.Scope.coversCond(bit, was) && !(g.grantable(bit) && g.held.Scope.coversCond(bit, was))
	})
}

// UnrestorableWarning is what the granter is told about changes it cannot
// undo, "" for none. The same change on several tasks (a cascade) is one, with
// their number.
func UnrestorableWarning(changes []ConditionChange) string {
	if len(changes) == 0 {
		return ""
	}
	var merged []ConditionChange
next:
	for _, c := range changes {
		c.tasks = 1
		for i := range merged {
			if m := &merged[i]; m.Caps == c.Caps && m.Was.Equal(c.Was) && m.Now.Equal(c.Now) {
				m.tasks++
				continue next
			}
		}
		merged = append(merged, c)
	}
	changes = merged
	return "warning: you cannot undo this condition change yourself, only the operator or a task that may grant the capability can: " +
		changesText(changes)
}
