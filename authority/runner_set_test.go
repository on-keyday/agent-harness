package authority

import (
	"errors"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

const rv = protocol.Capability_RunnerView

// shownCond is a runner_set of a and b's keys, "" for one naming none.
func shownCond(t *testing.T, items string) *Condition {
	t.Helper()
	var names []string
	for _, it := range strings.Fields(strings.ReplaceAll(items, ",", " ")) {
		names = append(names, map[string]string{"a": keyA, "b": keyB}[it])
	}
	c, err := NewRunnerSetCondition(names)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// viewScope is a scope whose runner_view override has condition items; "-"
// is no override at all.
func viewScope(t *testing.T, items string) Scope {
	s := Scope{Base: protocol.ScopeBase_Subtree}
	if items != "-" {
		s.Overrides = []ScopeOverride{{Caps: rv, Base: protocol.ScopeBase_None, Cond: shownCond(t, items)}}
	}
	return s
}

func TestRunnerSetNormalisesAndRefuses(t *testing.T) {
	c, err := NewRunnerSetCondition([]string{" " + strings.ToUpper(keyB) + " ", keyA, keyB})
	if err != nil || condText(c) != "a,b" || !c.RunnersResolved() {
		t.Fatalf("%v, %v", c, err)
	}
	if got, want := c.Label(), "runners:"+keyA[:16]+","+keyB[:16]; got != want {
		t.Fatalf("Label = %q, want %q", got, want)
	}
	var many []string
	for i := range MaxConditionRunners + 1 {
		many = append(many, strings.Repeat("x", i+1))
	}
	if _, err := NewRunnerSetCondition(many[:MaxConditionRunners]); err != nil {
		t.Fatalf("%d runners: %v", MaxConditionRunners, err)
	}
	for name, names := range map[string][]string{
		"too many": many, "every runner": {"*"}, "an empty name": {" "}, "a name with a ','": {"a,b"},
	} {
		if _, err := NewRunnerSetCondition(names); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRunnerSetAdmits(t *testing.T) {
	ka := shownCond(t, "a")
	for _, tc := range []struct {
		name string
		c    *Condition
		key  string
		want bool
	}{
		{"named", ka, keyA, true},
		{"not named", ka, keyB, false},
		{"a runner without a key", ka, "", false},
		{"no condition", nil, keyB, true},
		{"no condition, no key", nil, "", true},
		{"an empty set", shownCond(t, ""), keyA, false},
		{"an unreadable condition", &Condition{}, keyA, false},
		{"another kind", runnerCond(t, "a:*"), keyA, false},
	} {
		if got := tc.c.AdmitsRunner(tc.key); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

func TestRunnerSetRoundTripsAndResolves(t *testing.T) {
	c := shownCond(t, "a,b")
	w := c.ToWire(rv)
	back, err := ConditionFromWire(w)
	if err != nil || back.Kind != protocol.ConditionKind_RunnerSet || back.Spec() != c.Spec() {
		t.Fatalf("round trip = %v, %v", back, err)
	}
	for _, caps := range []protocol.Capability{rm, rv | rm} {
		w.Caps = caps
		if _, err := ConditionFromWire(w); err == nil {
			t.Errorf("a runner_set on %v was accepted", caps)
		}
	}
	typed, err := NewRunnerSetCondition([]string{"gate:1", keyB})
	if err != nil || typed.RunnersResolved() {
		t.Fatalf("typed = %v, %v", typed, err)
	}
	got, err := typed.ResolveRunners(func(k protocol.ConditionKind, s string) ([]byte, error) {
		if k != protocol.ConditionKind_RunnerSet || s != "gate:1" {
			t.Errorf("asked %v %q", k, s)
		}
		return []byte(strings.Repeat("\xa1", 32)), nil
	})
	if err != nil || condText(got) != "a,b" || !got.RunnersResolved() {
		t.Fatalf("resolved = %v, %v", got, err)
	}
	if _, err := typed.ResolveRunners(func(protocol.ConditionKind, string) ([]byte, error) { return nil, errors.New("none") }); err == nil {
		t.Fatal("an unresolved name was kept")
	}
}

// A child's set is inside its granter's, whatever the scope's base: naming a
// runner adds nothing the granter did not see.
func TestRunnerSetAttenuationAndCascade(t *testing.T) {
	for _, tc := range []struct{ name, parent, child, want, clamped string }{
		{"an unconditioned holder names any", "-", "a", "a", "a"},
		{"a named one is handed down", "a,b", "a", "a", "a"},
		{"not another", "a", "b", "refused", ""},
		{"nor one more", "a", "a,b", "refused", "a"},
		{"none given: the granter's", "a", "-", "a", "a"},
	} {
		p, c := viewScope(t, tc.parent), viewScope(t, tc.child)
		out, _, ok := Attenuate(c, rv, NewReach("p", p, nil))
		got := "refused"
		if ok {
			got = condText(out.CondFor(rv))
		}
		if got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
		clamped := ClampUnder(c, rv, NewReach("p", p, map[string][]string{"p": {"c"}})).CondFor(rv)
		if clamped == nil || condText(clamped) != tc.clamped {
			t.Errorf("%s: a cascade left %q, want %q", tc.name, condText(clamped), tc.clamped)
		}
	}
	// An unreadable condition in the parent hands nothing down.
	broken := viewScope(t, "a")
	broken.Overrides[0].Cond = &Condition{}
	if got := ClampUnder(viewScope(t, "a"), rv, NewReach("p", broken, nil)).CondFor(rv); got.AdmitsRunner(keyA) {
		t.Errorf("a cascade under an unreadable condition still shows a runner: %v", got)
	}
}

func TestRunnerSetWiderThanParentAndNarrowing(t *testing.T) {
	wide := func(parent, child string) bool {
		return WiderThanParent([]Task{{ID: "p", Caps: rv, Scope: viewScope(t, parent)},
			{ID: "c", Creator: "p", Caps: rv, Scope: viewScope(t, child)}}, "c").Bits&rv != 0
	}
	if wide("a,b", "a") || !wide("a", "a,b") || !wide("a", "-") {
		t.Error("wider-than-parent does not follow the sets")
	}
	if !IsNarrowing(rv, viewScope(t, "a,b"), rv, viewScope(t, "a")) || !IsNarrowing(rv, viewScope(t, "-"), rv, viewScope(t, "a")) ||
		IsNarrowing(rv, viewScope(t, "a"), rv, viewScope(t, "a,b")) {
		t.Error("IsNarrowing does not follow the sets")
	}
}
