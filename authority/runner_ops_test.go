package authority

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

var (
	keyA = strings.Repeat("a1", 32)
	keyB = strings.Repeat("b2", 32)
)

const rm = protocol.Capability_RunnerMaint

// runnerCond is runners:ITEM,… with a and b for keyA and keyB.
func runnerCond(t *testing.T, items string) *Condition {
	t.Helper()
	var pairs []RunnerOps
	for _, it := range strings.Split(items, ",") {
		name, op, _ := strings.Cut(it, ":")
		name = map[string]string{"a": keyA, "b": keyB, "*": "*"}[name]
		pairs = append(pairs, RunnerOps{Runner: name, Ops: []string{op}})
	}
	c, err := NewRunnerOpCondition(pairs)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// maintScope is a scope whose runner_maint override has base and condition
// items ("" = none).
func maintScope(t *testing.T, base protocol.ScopeBase, items string) Scope {
	o := ScopeOverride{Caps: rm, Base: base}
	if items != "" {
		o.Cond = runnerCond(t, items)
	}
	return Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{o}}
}

func condText(c *Condition) string {
	if c == nil {
		return "none"
	}
	s := strings.TrimPrefix(c.Spec(), "runners:")
	return strings.NewReplacer(keyA, "a", keyB, "b").Replace(s)
}

func TestRunnerOpConditionNormalises(t *testing.T) {
	c := runnerCond(t, "b:update,a:probe,a:build,b:*")
	if got := condText(c); got != "a:build,a:probe,b:*" {
		t.Fatalf("Spec = %q", got)
	}
	if got, want := c.Label(), "runners:"+keyA[:16]+":build,"+keyA[:16]+":probe,"+keyB[:16]+":*"; got != want {
		t.Fatalf("Label = %q, want %q", got, want)
	}
	many := make([]RunnerOps, MaxConditionRunners+1)
	for i := range many {
		many[i] = RunnerOps{Runner: strings.Repeat("x", i+1), Ops: []string{"update"}}
	}
	var ops []string
	for i := 0; i <= MaxConditionRunnerOps; i++ {
		ops = append(ops, "op"+string(rune('a'+i)))
	}
	for name, pairs := range map[string][]RunnerOps{
		"too many runners":   many,
		"too many ops":       {{Runner: keyA, Ops: ops}},
		"a bad op name":      {{Runner: keyA, Ops: []string{"Up date"}}},
		"no runner":          {{Runner: " ", Ops: []string{"update"}}},
		"a runner with a ',": {{Runner: "a,b", Ops: []string{"update"}}},
	} {
		if _, err := NewRunnerOpCondition(pairs); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRunnerOpConditionRoundTripsAndResolves(t *testing.T) {
	c := runnerCond(t, "a:update,*:probe")
	back, err := ConditionFromWire(c.ToWire(rm))
	if err != nil || !back.Contains(c) || !c.Contains(back) || back.Spec() != c.Spec() {
		t.Fatalf("round trip = %v, %v", back, err)
	}
	w := c.ToWire(rm)
	w.Caps = protocol.Capability_RunnerEnroll
	if _, err := ConditionFromWire(w); err == nil {
		t.Fatal("a runner_op_set on runner_enroll was accepted")
	}

	typed, err := NewRunnerOpCondition([]RunnerOps{{Runner: "lab", Ops: []string{"update"}},
		{Runner: strings.ToUpper(keyB), Ops: []string{"*"}}, {Runner: "*", Ops: []string{"probe"}}})
	if err != nil || typed.RunnersResolved() {
		t.Fatalf("typed = %v, %v", typed, err)
	}
	var asked []string
	got, err := typed.ResolveRunners(func(_ protocol.ConditionKind, s string) ([]byte, error) {
		asked = append(asked, s)
		return []byte(strings.Repeat("\xa1", 32)), nil
	})
	if err != nil || condText(got) != "*:probe,a:update,b:*" || !got.RunnersResolved() || !reflect.DeepEqual(asked, []string{"lab"}) {
		t.Fatalf("resolved = %v, asked %q, %v", got, asked, err)
	}
	if _, err := typed.ResolveRunners(func(protocol.ConditionKind, string) ([]byte, error) { return nil, errors.New("none") }); err == nil {
		t.Fatal("an unresolved name was kept")
	}
}

// attenuate is a child of a holder over scope p asking for scope c.
func attenuate(p, c Scope) (Scope, bool) {
	out, _, ok := Attenuate(c, rm, NewReach("p", p, nil))
	return out, ok
}

// Naming a runner reaches it whatever the scope, so a child may name only what
// its granter reaches by itself (runner-maint-bit spec §4's table).
func TestRunnerOpsAttenuation(t *testing.T) {
	const global, subtree = protocol.ScopeBase_Global, protocol.ScopeBase_Subtree
	for _, tc := range []struct {
		name         string
		pBase, cBase protocol.ScopeBase
		parent       string
		child, want  string // want "" = refused
	}{
		{"global names any", global, subtree, "", "a:update", "a:update"},
		{"global any-runner op admits a named key", global, subtree, "*:update", "a:update", "a:update"},
		{"but not another op", global, subtree, "*:update", "a:probe", ""},
		{"nor every op", global, subtree, "*:update", "a:*", ""},
		{"a narrower scope names no key", subtree, subtree, "", "a:update", ""},
		{"it may bound the op", subtree, subtree, "", "*:update", "*:update"},
		{"a scoped * names no key", subtree, subtree, "*:update", "a:update", ""},
		{"a named key is handed down", subtree, subtree, "a:*", "a:update", "a:update"},
		{"not another key", subtree, subtree, "a:*", "b:update", ""},
		{"nor any runner", subtree, subtree, "a:*", "*:update", ""},
		{"none given: the granter's", subtree, subtree, "a:update", "", "a:update"},
	} {
		out, ok := attenuate(maintScope(t, tc.pBase, tc.parent), maintScope(t, tc.cBase, tc.child))
		if ok != (tc.want != "") {
			t.Errorf("%s: ok = %v", tc.name, ok)
			continue
		}
		if ok && condText(out.CondFor(rm)) != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, condText(out.CondFor(rm)), tc.want)
		}
	}
	// The override is written whether or not the child holds the bit now: a
	// later re-grant of the bit alone must not find a key slipped in.
	r := NewReach("p", maintScope(t, subtree, ""), nil)
	if _, _, ok := Attenuate(maintScope(t, subtree, "a:update"), protocol.Capability_Spawn, r); ok {
		t.Error("a named key was accepted beside caps without runner_maint")
	}
}

func TestMeetRunnerOpsNeverAddsReach(t *testing.T) {
	for _, tc := range []struct {
		name       string
		c          string
		cGlobal    bool
		d          string
		dGlobal    bool
		wantAdmits string
	}{
		{"both name it", "a:update,a:probe", false, "a:update", false, "a:update"},
		{"the other is a scoped none", "a:update", false, "", false, ""},
		{"the other is a global none", "a:update", false, "", true, "a:update"},
		{"the other is a scoped *", "a:update", false, "*:*", false, ""},
		{"the other is a global *", "a:*", false, "*:probe", true, "a:probe"},
		{"* with *", "*:update,*:probe", true, "*:update", true, "*:update"},
		{"disjoint", "a:update", true, "b:update", true, ""},
	} {
		var c, d *Condition
		if tc.c != "" {
			c = runnerCond(t, tc.c)
		}
		if tc.d != "" {
			d = runnerCond(t, tc.d)
		}
		for i, m := range []*Condition{meetRunnerOps(c, tc.cGlobal, d, tc.dGlobal), meetRunnerOps(d, tc.dGlobal, c, tc.cGlobal)} {
			if got := condText(m); got != tc.wantAdmits {
				t.Errorf("%s (order %d): %q, want %q", tc.name, i, got, tc.wantAdmits)
			}
			if m == nil {
				t.Errorf("%s: a meet that admits nothing became unconditioned", tc.name)
			}
		}
	}
}

func TestRunnerOpsClampNarrowingAndWider(t *testing.T) {
	const global, subtree = protocol.ScopeBase_Global, protocol.ScopeBase_Subtree
	children := map[string][]string{"p": {"c"}}
	clamp := func(parent, child Scope) string {
		return condText(ClampUnder(child, rm, NewReach("p", parent, children)).CondFor(rm))
	}
	if got := clamp(maintScope(t, subtree, ""), maintScope(t, subtree, "a:update")); got != "" {
		t.Errorf("a cascade kept a key its new parent does not reach: %q", got)
	}
	if got := clamp(maintScope(t, global, ""), maintScope(t, subtree, "a:update")); got != "a:update" {
		t.Errorf("a cascade dropped a key its parent reaches: %q", got)
	}
	if got := clamp(maintScope(t, subtree, "a:update"), maintScope(t, subtree, "")); got != "" {
		t.Errorf("a cascade gave a scoped child a named key: %q", got)
	}

	for _, tc := range []struct {
		name          string
		before, after Scope
		want          bool
	}{
		{"a named key dropped", maintScope(t, subtree, "a:update"), maintScope(t, subtree, ""), true},
		{"a key added", maintScope(t, subtree, "a:update"), maintScope(t, subtree, "a:update,b:update"), false},
		{"the same", maintScope(t, subtree, "a:update"), maintScope(t, subtree, "a:update"), false},
		{"an operation dropped", maintScope(t, global, "a:*"), maintScope(t, global, "a:update"), true},
	} {
		if got := IsNarrowing(rm, tc.before, rm, tc.after); got != tc.want {
			t.Errorf("IsNarrowing, %s: %v", tc.name, got)
		}
	}
}

// A re-grant of the caps alone keeps the recorded scope, which was written when
// the task did not hold the bit: the granter's condition on an added bit must
// not be lost that way, for any kind of condition.
func TestAddedBitKeepsTheGrantersCondition(t *testing.T) {
	const global, subtree, none = protocol.ScopeBase_Global, protocol.ScopeBase_Subtree, protocol.ScopeBase_None
	plain := Scope{Base: global}
	granter := func(s Scope) *Granter {
		return NewGranter("p", Grant{Caps: protocol.Capability_All, Scope: s, DelegateCaps: protocol.Capability_All, DelegateScope: plain}, nil)
	}
	bounded := granter(maintScope(t, none, "a:update"))
	for _, tc := range []struct {
		name    string
		g       *Granter
		before  protocol.Capability
		kept    Scope
		refused bool
	}{
		{"no condition recorded", bounded, 0, plain, true},
		{"a wider one recorded", bounded, 0, maintScope(t, none, "a:*"), true},
		{"the same recorded", bounded, 0, maintScope(t, none, "a:update"), false},
		{"the bit was held already", bounded, rm, plain, false},
		{"an unconditioned granter: the scope is kept (R11)", granter(Scope{Base: subtree}), 0, plain, false},
		{"the operator", nil, 0, plain, false},
	} {
		err := tc.g.RefuseKeptScope(tc.before, tc.before|rm, tc.kept)
		if (err != nil) != tc.refused {
			t.Errorf("%s: %v", tc.name, err)
		}
	}

	// caps what-if predicts the same.
	tasks := []Task{
		{ID: "p", Caps: rm | protocol.Capability_Resume, DelegateCaps: rm, DelegateScope: plain,
			Scope: Scope{Base: subtree, Overrides: maintScope(t, none, "a:update").Overrides}},
		{ID: "c", Creator: "p", Scope: plain},
	}
	caps := rm
	if _, err := WhatIf(tasks, Regrant{Actor: "p", Target: "c", Caps: &caps}); err == nil {
		t.Error("what-if accepted a caps-only grant that loses the condition")
	}
	inherit := Scope{Base: subtree}
	diffs, err := WhatIf(tasks, Regrant{Actor: "p", Target: "c", Caps: &caps, Scope: &inherit})
	if err != nil || len(diffs) != 1 || condText(diffs[0].After.Scope.CondFor(rm)) != "a:update" {
		t.Errorf("with a scope written the condition is inherited: %+v, %v", diffs, err)
	}
}

// A delegation ceiling below global has no way to name a runner: only a key the
// granter's own condition names goes down, although its scope reaches every one.
func TestRunnerOpsUnderACeiling(t *testing.T) {
	const global, subtree = protocol.ScopeBase_Global, protocol.ScopeBase_Subtree
	granter := func(own string, ceiling protocol.ScopeBase) *Granter {
		return NewGranter("p", Grant{Caps: rm, Scope: maintScope(t, global, own), DelegateCaps: rm, DelegateScope: Scope{Base: ceiling}},
			map[string][]string{"p": {"c"}})
	}
	req := maintScope(t, subtree, "a:update")
	for _, tc := range []struct {
		name string
		g    *Granter
		want string // "" = refused, and dropped by a cascade
	}{
		{"not named by the granter", granter("", subtree), ""},
		{"named by the granter", granter("a:update", subtree), "a:update"},
		{"a global ceiling", granter("", global), "a:update"},
	} {
		out, err := tc.g.ChildScope(req, rm)
		if (err == nil) != (tc.want != "") || (err == nil && condText(out.CondFor(rm)) != tc.want) {
			t.Errorf("%s: ChildScope = %q, %v", tc.name, condText(out.CondFor(rm)), err)
		}
		d := tc.g.ClampDescendant(Grant{Caps: rm, Scope: req}, "c")
		if c := d.Scope.CondFor(rm); c == nil || condText(c) != tc.want {
			t.Errorf("%s: cascade left %q", tc.name, condText(c))
		}
	}
}

func TestWiderThanParentSeesANamedRunner(t *testing.T) {
	tasks := func(parent string) []Task {
		return []Task{
			{ID: "p", Caps: rm, Scope: maintScope(t, protocol.ScopeBase_Subtree, parent)},
			{ID: "c", Creator: "p", Caps: rm, Scope: maintScope(t, protocol.ScopeBase_Subtree, "a:update")},
		}
	}
	if w := WiderThanParent(tasks(""), "c"); w.Bits&rm == 0 {
		t.Error("a key the parent does not reach is not marked wider")
	}
	if w := WiderThanParent(tasks("a:update"), "c"); w.Bits&rm != 0 {
		t.Error("a key the parent names is marked wider")
	}
}

// Two conditions inside the limits may meet in one over them, which would be
// stored and then read back as reaching nothing.
func TestMeetRunnerOpsStaysInsideTheLimits(t *testing.T) {
	key := func(i int) string { return RunnerKeyName(append(make([]byte, 31), byte(i))) }
	side := func(from int, star, named string) *Condition {
		pairs := []RunnerOps{{Runner: AnyRunner, Ops: []string{star}}}
		for i := from; i < from+7; i++ {
			pairs = append(pairs, RunnerOps{Runner: key(i), Ops: []string{named}})
		}
		c, err := NewRunnerOpCondition(pairs)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	m := meetRunnerOps(side(0, "x", "y"), true, side(7, "y", "x"), true)
	if err := m.check(); err != nil || len(m.Runners) != MaxConditionRunners {
		t.Errorf("meet holds %d runners: %v", len(m.Runners), err)
	}
}
