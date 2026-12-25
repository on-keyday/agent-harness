package authority

import (
	"errors"
	"fmt"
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
				var w *WidenedError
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
	var changes []KeptChange
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		changes = append(changes, KeptChange{Caps: bit, Was: long})
	}
	refusal, warning := (&WidenedError{Changes: changes}).Error(), UnrestorableWarning(changes)
	for _, s := range []string{refusal, warning} {
		if len(s) > 1000 || !strings.Contains(s, "more") {
			t.Errorf("%d bytes: %s", len(s), s)
		}
	}
	// One change over every bit a kind applies to, both sides cut.
	for k := protocol.ConditionKind_ActionSet; k <= protocol.ConditionKind_StoreSet; k++ {
		one := []KeptChange{{Caps: ApplicableBits(k), Was: long, Now: long}}
		for _, s := range []string{(&WidenedError{Changes: one}).Error(), UnrestorableWarning(one)} {
			if len(s) > 1000 {
				t.Errorf("%s: %d bytes: %s", k, len(s), s)
			}
		}
	}
}

// The same for the range: which tasks a bit the writer could not grant reaches.
func TestRegrantAgainstTheKeptRange(t *testing.T) {
	const (
		none, sub, global = protocol.ScopeBase_None, protocol.ScopeBase_Subtree, protocol.ScopeBase_Global
		resume            = protocol.Capability_Resume
		control, view     = protocol.Capability_ExecControl, protocol.Capability_ExecView
		boardSend         = protocol.Capability_BoardSend
	)
	base := func(b protocol.ScopeBase) Scope { return Scope{Base: b} }
	// on is a subtree scope with bit over its own range.
	on := func(bit protocol.Capability, b protocol.ScopeBase, ids ...string) Scope {
		return Scope{Base: sub, Overrides: []ScopeOverride{{Caps: bit, Base: b, IDs: ids}}}
	}
	fwd := func(b protocol.ScopeBase, ids ...string) Scope { return on(forwardLocal, b, ids...) }
	noSelf := Scope{Base: sub, Overrides: []ScopeOverride{{Caps: forwardLocal, Base: sub, ExcludeSelf: true}}}
	vis := func(s Scope, b protocol.ScopeBase) Scope { s.VisBasePresent, s.VisBase = true, b; return s }

	unheld := Grant{Caps: resume}
	grantable := Grant{Caps: resume | forwardLocal, DelegateCaps: forwardLocal}
	narrowGrantable := grantable
	narrowGrantable.Scope = fwd(none)
	for _, c := range []struct {
		name            string
		actor           Grant
		caps            protocol.Capability
		was, now        Scope
		refused, warned string
	}{
		{"override unwritten, the base is wider", unheld, forwardLocal, fwd(none), base(sub), "forward_local range none → subtree", ""},
		{"base widened", unheld, forwardLocal, base(none), base(sub), "forward_local range none → subtree", ""},
		{"id added", unheld, forwardLocal, fwd(none), fwd(none, viewP), "forward_local range none → ids:" + viewP, ""},
		{"self added", unheld, forwardLocal, noSelf, base(sub), "forward_local range descendants → subtree", ""},
		{"every descendant named, then the subtree", unheld, forwardLocal, fwd(none, viewG), base(sub), "forward_local range ids:" + viewG + " → subtree", ""},
		{"one of the ids swapped", unheld, forwardLocal, fwd(none, viewG), fwd(none, viewP), "forward_local range ids:" + viewG + " → ids:" + viewP, ""},
		{"held but not delegable", Grant{Caps: resume | forwardLocal}, forwardLocal, fwd(none), base(sub), "forward_local range none → subtree", ""},
		{"through a stronger bit", unheld, control, on(view, none), base(sub), "exec_view range none → subtree", ""},

		{"written again", unheld, forwardLocal, fwd(none), fwd(none), "", ""},
		{"the same range, by the base", unheld, forwardLocal, Scope{Base: none, Overrides: fwd(sub).Overrides}, base(sub), "", ""},
		{"an id of its own subtree added", unheld, forwardLocal, base(sub), fwd(sub, viewG), "", ""},
		{"only what it sees widened", unheld, forwardLocal, vis(fwd(none), none), fwd(none), "", ""},
		{"a bit no scope bounds", unheld, boardSend, on(boardSend, none), base(sub), "", ""},
		{"grantable, widened", grantable, forwardLocal, fwd(none), base(sub), "", ""},

		{"narrowed", unheld, forwardLocal, base(sub), fwd(none), "", "forward_local range subtree → none"},
		{"narrowed to a descendant", unheld, forwardLocal, base(sub), fwd(none, viewG), "", "forward_local range subtree → ids:" + viewG},
		{"global narrowed", unheld, forwardLocal, base(global), base(sub), "", "forward_local range global → subtree"},
		{"id dropped", unheld, forwardLocal, fwd(none, viewX), fwd(none), "", "forward_local range ids:" + viewX + " → none"},
		{"grantable, narrowed", grantable, forwardLocal, base(sub), fwd(none), "", ""},
		{"grantable, narrowed from past its own range", narrowGrantable, forwardLocal, base(sub), fwd(none), "", "forward_local range subtree → none"},
		{"grantable, an id it cannot name dropped", grantable, forwardLocal, fwd(none, viewX), fwd(none), "", "forward_local range ids:" + viewX + " → none"},
	} {
		t.Run(c.name, func(t *testing.T) {
			actor := Task{ID: viewP, Caps: c.actor.Caps, DelegateCaps: c.actor.DelegateCaps, Scope: c.actor.Scope}
			tasks := []Task{actor, {ID: viewC, Creator: viewP, Caps: c.caps, Scope: c.was}, {ID: viewG, Creator: viewC}, {ID: viewX}}
			out, err := WhatIf(tasks, Regrant{Actor: viewP, Target: viewC, Scope: &c.now})
			var w *WidenedError
			if c.refused != "" {
				if !errors.As(err, &w) || !strings.Contains(err.Error(), "widens the range of a capability you cannot grant: "+c.refused+";") {
					t.Fatalf("err = %v, want a refusal naming %q", err, c.refused)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				got := ""
				for _, d := range out {
					if d.ID == viewC {
						got = UnrestorableWarning(d.Unrestorable)
					}
				}
				if (got != "") != (c.warned != "") || !strings.Contains(got, c.warned) || c.warned != "" && !strings.Contains(got, "cannot undo this range change") {
					t.Errorf("warning = %q, want %q", got, c.warned)
				}
			}
			// The operator is refused nothing and warned of nothing.
			out, err = WhatIf(tasks, Regrant{Target: viewC, Scope: &c.now})
			if err != nil {
				t.Fatalf("operator: %v", err)
			}
			for _, d := range out {
				if d.Unrestorable != nil {
					t.Errorf("operator warned: %+v", d)
				}
			}
		})
	}
}

// One write that widens a condition and a range is refused once, naming both.
func TestRefusalNamesConditionAndRange(t *testing.T) {
	was := Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{
		{Caps: forwardLocal, Base: protocol.ScopeBase_None, Cond: ports(PortSpan{22, 22})}}}
	now := DefaultScope()
	_, err := WhatIf([]Task{{ID: viewP, Caps: protocol.Capability_Resume}, {ID: viewC, Creator: viewP, Caps: forwardLocal, Scope: was}},
		Regrant{Actor: viewP, Target: viewC, Scope: &now})
	if err == nil || !strings.Contains(err.Error(), "a condition on and the range of a capability you cannot grant: "+
		"forward_local ports:22 → (none); forward_local range none → subtree;") {
		t.Fatal(err)
	}
}

// Two long lists that differ in a late id must not read the same.
func TestLongRangesNameTheIDsThatDiffer(t *testing.T) {
	ids := []string{fmt.Sprintf("%032x", 1), fmt.Sprintf("%032x", 2), fmt.Sprintf("%032x", 3), fmt.Sprintf("%032x", 4)}
	added := fmt.Sprintf("%032x", 5)
	c := KeptChange{Caps: forwardLocal, WasRange: &Range{Base: protocol.ScopeBase_None, IDs: ids},
		NowRange: &Range{Base: protocol.ScopeBase_None, IDs: append(ids[:4:4], added)}}
	if got, want := c.String(), "forward_local range none → ids:"+added+" (and 4 ids in both)"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// A cascade never widens, and the ranges it narrows below the target are told.
func TestCascadeWarnsOfAGrandchildsRange(t *testing.T) {
	tasks := []Task{{ID: viewP, Caps: protocol.Capability_Resume},
		{ID: viewC, Creator: viewP, Caps: forwardLocal}, {ID: viewG, Creator: viewC, Caps: forwardLocal}}
	sc := Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{{Caps: forwardLocal, Base: protocol.ScopeBase_None}}}
	out, err := WhatIf(tasks, Regrant{Actor: viewP, Target: viewC, Scope: &sc, Cascade: true})
	if err != nil {
		t.Fatal(err)
	}
	if d := diffFor(t, out, viewG); len(d.Unrestorable) != 1 || d.Unrestorable[0].String() != "forward_local range subtree → none" {
		t.Errorf("grandchild: %+v", d.Unrestorable)
	}
}

// As TestConditionTextsFitADatagram, for one range change over every bit that
// has a range, long on both sides and beside a condition change.
func TestRangeTextsFitADatagram(t *testing.T) {
	// Four ids of its own on each side, and twelve in both.
	was, now := &Range{Base: protocol.ScopeBase_Subtree}, &Range{Base: protocol.ScopeBase_Subtree}
	for i := range 20 {
		id := fmt.Sprintf("%032x", i)
		if i < 16 {
			was.IDs = append(was.IDs, id)
		}
		if i >= 4 {
			now.IDs = append(now.IDs, id)
		}
	}
	changes := []KeptChange{{Caps: protocol.Capability_All &^ UnscopedCaps, WasRange: was, NowRange: now}}
	// The long one first: after it the budget leaves no room, before it it is cut.
	both := append(changes[:1:1], KeptChange{Caps: forwardLocal, Was: ports(PortSpan{22, 22})})
	for _, c := range [][]KeptChange{changes, both} {
		for _, s := range []string{(&WidenedError{Changes: c}).Error(), UnrestorableWarning(c)} {
			if len(s) > 1000 {
				t.Errorf("%d bytes: %s", len(s), s)
			}
		}
	}
}
