package authority

import (
	"errors"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

const forwardLocal = protocol.Capability_ForwardLocal

// condScope is a subtree scope with cond on bit, or none when cond is nil.
func condScope(bit protocol.Capability, cond *Condition) Scope {
	s := Scope{Base: protocol.ScopeBase_Subtree}
	if cond == nil {
		return s
	}
	o := ScopeOverride{Caps: bit, Base: protocol.ScopeBase_Subtree, Cond: cond}
	if bit == protocol.Capability_Spawn {
		o.Base = protocol.ScopeBase_None
	}
	s.Overrides = []ScopeOverride{o}
	return s
}

// A task writing a scope onto its child, over the condition the child holds
// now: refused where it widens a bit the writer could not grant, warned of
// where it narrows one the writer could not put back.
func TestRegrantAgainstTheKeptCondition(t *testing.T) {
	const resume = protocol.Capability_Resume
	p22, wide, narrow := ports(PortSpan{22, 22}), ports(PortSpan{1, 65535}), ports(PortSpan{22, 23})
	agent, err := NewAgentSetCondition([]string{"bash"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		actor    Grant
		bit      protocol.Capability
		was, now *Condition
		refused  bool
		warned   bool
		after    *Condition
	}{
		{"unheld, dropped", Grant{Caps: resume}, forwardLocal, p22, nil, true, false, nil},
		{"unheld, wider", Grant{Caps: resume}, forwardLocal, p22, wide, true, false, nil},
		{"unheld, moved aside", Grant{Caps: resume}, forwardLocal, p22, ports(PortSpan{80, 80}), true, false, nil},
		{"unheld, agents dropped", Grant{Caps: resume}, protocol.Capability_Spawn, agent, nil, true, false, nil},
		{"unheld, same", Grant{Caps: resume}, forwardLocal, p22, p22, false, false, p22},
		{"unheld, narrowed", Grant{Caps: resume}, forwardLocal, narrow, p22, false, true, p22},
		{"unheld, added", Grant{Caps: resume}, forwardLocal, nil, p22, false, true, p22},
		{"unheld, none before or after", Grant{Caps: resume}, forwardLocal, nil, nil, false, false, nil},
		{"held but not delegable, dropped", Grant{Caps: resume | forwardLocal}, forwardLocal, p22, nil, true, false, nil},
		{"held but not delegable, narrowed", Grant{Caps: resume | forwardLocal}, forwardLocal, nil, p22, false, true, p22},
		{"grantable, dropped", Grant{Caps: resume | forwardLocal, DelegateCaps: forwardLocal}, forwardLocal, p22, nil, false, false, nil},
		{"grantable, narrowed", Grant{Caps: resume | forwardLocal, DelegateCaps: forwardLocal}, forwardLocal, nil, p22, false, false, p22},
		{"grantable under a condition, inherited onto an unconditioned bit",
			Grant{Caps: resume | forwardLocal, DelegateCaps: forwardLocal, Scope: condScope(forwardLocal, p22)}, forwardLocal, nil, nil, false, true, p22},
	} {
		t.Run(c.name, func(t *testing.T) {
			actor := Task{ID: viewP, Caps: c.actor.Caps, DelegateCaps: c.actor.DelegateCaps, Scope: c.actor.Scope}
			child := Task{ID: viewC, Creator: viewP, Caps: c.bit, Scope: condScope(c.bit, c.was)}
			req := condScope(c.bit, c.now)
			req.VisBasePresent, req.VisBase = true, protocol.ScopeBase_None // a change in every case
			tasks := []Task{actor, child}
			out, err := WhatIf(tasks, Regrant{Actor: viewP, Target: viewC, Scope: &req})
			if c.refused {
				var w *WidenedConditionError
				if !errors.As(err, &w) || !strings.Contains(err.Error(), CapsLabel(c.bit)+" "+c.was.Label()+" → ") {
					t.Fatalf("err = %v, want a refusal naming %s and %s", err, c.bit, c.was.Label())
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				d := diffFor(t, out, viewC)
				if got := d.After.Scope.CondFor(c.bit); !got.Equal(c.after) {
					t.Errorf("after = %s, want %s", conditionText(got), conditionText(c.after))
				}
				w := UnrestorableWarning(d.Unrestorable)
				if (w != "") != c.warned || c.warned && !strings.Contains(w, CapsLabel(c.bit)+" "+conditionText(c.was)+" → "+conditionText(c.after)) {
					t.Errorf("warning = %q, warned want %v", w, c.warned)
				}
			}
			// The operator is refused nothing and warned of nothing.
			out, err = WhatIf(tasks, Regrant{Target: viewC, Scope: &req})
			if err != nil {
				t.Fatalf("operator: %v", err)
			}
			if d := diffFor(t, out, viewC); d.Unrestorable != nil || !d.After.Scope.CondFor(c.bit).Equal(c.now) {
				t.Errorf("operator: %+v", d)
			}
		})
	}
}

// A bit the write takes away is no kept bit: dropping both it and its
// condition only narrows.
func TestDroppingTheBitWithItsConditionIsAllowed(t *testing.T) {
	tasks := []Task{{ID: viewP, Caps: protocol.Capability_Resume},
		{ID: viewC, Creator: viewP, Caps: forwardLocal, Scope: condScope(forwardLocal, ports(PortSpan{22, 22}))}}
	none, sub := protocol.Capability_None, DefaultScope()
	if _, err := WhatIf(tasks, Regrant{Actor: viewP, Target: viewC, Caps: &none, Scope: &sub}); err != nil {
		t.Fatal(err)
	}
}

// A cascade narrows a grandchild's condition as well, and the caller is told
// on that task's own diff.
func TestCascadeWarnsOfAGrandchild(t *testing.T) {
	p22 := ports(PortSpan{22, 22})
	tasks := []Task{{ID: viewP, Caps: protocol.Capability_Resume},
		{ID: viewC, Creator: viewP, Caps: forwardLocal}, {ID: viewG, Creator: viewC, Caps: forwardLocal}}
	sc := condScope(forwardLocal, p22)
	out, err := WhatIf(tasks, Regrant{Actor: viewP, Target: viewC, Scope: &sc, Cascade: true})
	if err != nil {
		t.Fatal(err)
	}
	if d := diffFor(t, out, viewG); len(d.Unrestorable) != 1 || !d.Unrestorable[0].Now.Equal(p22) {
		t.Errorf("grandchild: %+v", d.Unrestorable)
	}
}

// The texts ride in a response that is one datagram (about 1170 bytes at the
// smallest path MTU), so many long conditions are cut, and the cut is said.
func TestConditionTextsFitADatagram(t *testing.T) {
	ids := make([]byte, MaxConditionActions)
	for i := range ids {
		ids[i] = byte(i + 1)
	}
	long := actions(ids...)
	var changes []ConditionChange
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		changes = append(changes, ConditionChange{Caps: bit, Was: long})
	}
	refusal, warning := (&WidenedConditionError{Changes: changes}).Error(), UnrestorableWarning(changes)
	for _, s := range []string{refusal, warning} {
		if len(s) > 1000 || !strings.Contains(s, "more") {
			t.Errorf("%d bytes: %s", len(s), s)
		}
	}
	// One change over every bit a kind applies to, both sides cut.
	for k := protocol.ConditionKind_ActionSet; k <= protocol.ConditionKind_StoreSet; k++ {
		one := []ConditionChange{{Caps: ApplicableBits(k), Was: long, Now: long}}
		for _, s := range []string{(&WidenedConditionError{Changes: one}).Error(), UnrestorableWarning(one)} {
			if len(s) > 1000 {
				t.Errorf("%s: %d bytes: %s", k, len(s), s)
			}
		}
	}
}
