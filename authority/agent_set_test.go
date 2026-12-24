package authority

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

const (
	capSpawn  = protocol.Capability_Spawn
	capResume = protocol.Capability_Resume
	capExact  = protocol.Capability_ResumeExact
	capTR     = protocol.Capability_TranscriptRead
)

// agentsCond is the condition "agents:"+list writes on a start bit; "-" is none.
func agentsCond(t *testing.T, list string) *Condition {
	t.Helper()
	if list == "-" {
		return nil
	}
	c, err := ParseAgentSet(list)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func storesCond(t *testing.T, list string) *Condition {
	t.Helper()
	if list == "-" {
		return nil
	}
	c, err := ParseStoreSet(list)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// startScope is a subtree scope whose spawn / resume overrides carry the lists.
func startScope(t *testing.T, spawn, resume string) Scope {
	t.Helper()
	s := Scope{Base: protocol.ScopeBase_Subtree}
	if c := agentsCond(t, spawn); c != nil {
		s.Overrides = append(s.Overrides, ScopeOverride{Caps: capSpawn, Base: protocol.ScopeBase_None, Cond: c})
	}
	if c := agentsCond(t, resume); c != nil {
		s.Overrides = append(s.Overrides, ScopeOverride{Caps: capResume, Base: protocol.ScopeBase_Subtree, Cond: c})
	}
	return s
}

func TestAgentSetRefuseStart(t *testing.T) {
	c := agentsCond(t, "sandbox-claude,bash+args:--model:opus,--verbose")
	for _, tc := range []struct {
		name string
		c    *Condition
		st   AgentStart
		want string // "" = admitted, else what the refusal names
	}{
		{"a named agent", c, AgentStart{Agent: "sandbox-claude", Prompt: "do it"}, ""},
		{"named with a Windows extension", c, AgentStart{Agent: "bash.exe"}, ""},
		{"another agent", c, AgentStart{Agent: "claude"}, `"claude"`},
		{"no name to check", c, AgentStart{}, "no agent name"},
		{"one sequence", c, AgentStart{Agent: "bash", Args: []string{"--model", "opus"}}, ""},
		{"sequences in any order, repeated", c, AgentStart{Agent: "bash", Args: []string{"--verbose", "--model", "opus", "--verbose"}}, ""},
		{"half a sequence", c, AgentStart{Agent: "bash", Args: []string{"--model"}}, "--model"},
		{"another value", c, AgentStart{Agent: "bash", Args: []string{"--model", "haiku"}}, "haiku"},
		{"a sequence as one word", c, AgentStart{Agent: "bash", Args: []string{"--model=opus"}}, "--model=opus"},
		{"an arg beside allowed ones", c, AgentStart{Agent: "bash", Args: []string{"--verbose", "--yolo"}}, "--yolo"},
		{"no args written: none passes", agentsCond(t, "bash"), AgentStart{Agent: "bash", Args: []string{"--verbose"}}, "--verbose"},
		{"a prompt read as a flag", c, AgentStart{Agent: "bash", Prompt: "--no-firewall"}, "begin it with a word"},
		{"no condition", nil, AgentStart{Agent: "claude", Args: []string{"--x"}, Prompt: "-p"}, ""},
		{"an empty set", &Condition{Kind: protocol.ConditionKind_AgentSet}, AgentStart{Agent: "bash"}, `"bash"`},
		{"an unreadable condition", &Condition{}, AgentStart{Agent: "bash"}, "cannot be read"},
		{"another kind", storesCond(t, "claude"), AgentStart{Agent: "claude"}, "cannot be read"},
	} {
		err := tc.c.RefuseStart(tc.st)
		if tc.want == "" && err != nil {
			t.Errorf("%s: refused: %v", tc.name, err)
		}
		if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want a refusal naming %q", tc.name, err, tc.want)
		}
	}
}

func TestStoreSetReadable(t *testing.T) {
	for _, tc := range []struct {
		name    string
		c       *Condition
		want    string
		limited bool
	}{
		{"no condition", nil, "", false},
		{"named", storesCond(t, "codex,claude"), "claude,codex", true},
		{"unreadable", &Condition{}, "", true},
		{"another kind", agentsCond(t, "claude"), "", true},
	} {
		kinds, limited := tc.c.ReadableStores()
		if strings.Join(kinds, ",") != tc.want || limited != tc.limited {
			t.Errorf("%s: %q limited=%v", tc.name, kinds, limited)
		}
	}
}

func TestAgentAndStoreTextRoundTrips(t *testing.T) {
	c, err := NewAgentSetCondition([]string{" b x ", "a,c", "a,c"}, [][]string{{"--k:v", "100%"}, {"é"}, {"é"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "agents:a%2Cc,b%20x+args:--k%3Av:100%25,%C3%A9"; c.Spec() != want {
		t.Fatalf("spec %q, want %q", c.Spec(), want)
	}
	back, err := ParseAgentSet(strings.TrimPrefix(c.Spec(), "agents:"))
	if err != nil || !back.Contains(c) || !c.Contains(back) || back.Spec() != c.Spec() {
		t.Fatalf("text round trip: %v, %v", back, err)
	}
	w := c.ToWire(capSpawn | capResume)
	raw, err := w.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	var dec protocol.GrantCondition
	if err := dec.DecodeExact(raw); err != nil {
		t.Fatal(err)
	}
	if back, err := ConditionFromWire(dec); err != nil || back.Spec() != c.Spec() {
		t.Fatalf("wire round trip: %v, %v", back, err)
	}
	s := storesCond(t, "codex,claude")
	if back, err := ConditionFromWire(s.ToWire(capTR)); err != nil || back.Spec() != "agents:claude,codex" || back.Kind != protocol.ConditionKind_StoreSet {
		t.Fatalf("store_set round trip: %v, %v", back, err)
	}
	// Each kind only on its own bits.
	for _, bad := range []protocol.GrantCondition{c.ToWire(capTR), s.ToWire(capSpawn), c.ToWire(capSpawn | protocol.Capability_Cancel)} {
		if _, err := ConditionFromWire(bad); err == nil {
			t.Errorf("kind %v accepted on %v", bad.Kind, bad.Caps)
		}
	}
}

func TestAgentSetLimitsAndBadText(t *testing.T) {
	many := func(n int, sep string) string {
		var out []string
		for i := range n {
			out = append(out, "x"+string(rune('a'+i)))
		}
		return strings.Join(out, sep)
	}
	for _, ok := range []string{many(8, ","), "a+args:" + many(8, ","), "a+args:" + many(8, ":")} {
		if _, err := ParseAgentSet(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{many(9, ","), "a+args:" + many(9, ","), "a+args:" + many(9, ":"), "", "*", "a,", "a+x:b",
		"a+args:", "a+args:b::c", "a%2", "a%zz", "a+args:" + strings.Repeat("y", MaxConditionAgentBytes)} {
		if _, err := ParseAgentSet(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, bad := range []string{"*", "", "claude+args:x", many(9, ",")} {
		if _, err := ParseStoreSet(bad); err == nil {
			t.Errorf("stores %q accepted", bad)
		}
	}
}

func TestSpawnOverrideOnlyCarriesACondition(t *testing.T) {
	c := agentsCond(t, "bash")
	ov := func(f func(*ScopeOverride)) error {
		o := ScopeOverride{Caps: capSpawn, Base: protocol.ScopeBase_None, Cond: c}
		f(&o)
		return Validate(Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{o}})
	}
	if err := ov(func(*ScopeOverride) {}); err != nil {
		t.Fatalf("the one accepted form: %v", err)
	}
	for name, f := range map[string]func(*ScopeOverride){
		"no condition":     func(o *ScopeOverride) { o.Cond = nil },
		"beside resume":    func(o *ScopeOverride) { o.Caps |= capResume },
		"a base":           func(o *ScopeOverride) { o.Base = protocol.ScopeBase_Subtree },
		"exclude-self":     func(o *ScopeOverride) { o.ExcludeSelf = true },
		"ids":              func(o *ScopeOverride) { o.IDs = []string{strings.Repeat("a", 32)} },
		"another bit kind": func(o *ScopeOverride) { o.Cond = storesCond(t, "claude") },
	} {
		if err := ov(f); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A child's condition is inside its granter's, one it does not write is the
// granter's, and a cascade leaves what both admit.
func TestAgentSetAttenuationAndCascade(t *testing.T) {
	for _, tc := range []struct{ name, parent, child, want, clamped string }{
		{"an unconditioned holder names any", "-", "bash", "agents:bash", "agents:bash"},
		{"neither", "-", "-", "none", "none"},
		{"one of the named", "bash,claude", "bash", "agents:bash", "agents:bash"},
		{"not another", "bash", "claude", "refused", "agents:"},
		{"nor one more", "bash", "bash,claude", "refused", "agents:bash"},
		{"none given: the granter's", "bash+args:-v", "-", "agents:bash+args:-v", "agents:bash+args:-v"},
		{"fewer args", "bash+args:-v,--m:x", "bash+args:-v", "agents:bash+args:-v", "agents:bash+args:-v"},
		{"args made of the granter's", "bash+args:-v,--m:x", "bash+args:-v:--m:x", "agents:bash+args:-v:--m:x", "agents:bash+args:-v:--m:x"},
		{"half a granter's sequence", "bash+args:--m:x", "bash+args:--m", "refused", "agents:bash"},
		{"args where the granter has none", "bash", "bash+args:-v", "refused", "agents:bash"},
	} {
		for _, bit := range []protocol.Capability{capSpawn, capResume} {
			scope := func(list string) Scope {
				if bit == capSpawn {
					return startScope(t, list, "-")
				}
				return startScope(t, "-", list)
			}
			text := func(c *Condition) string {
				if c == nil {
					return "none"
				}
				return c.Spec()
			}
			p, c := scope(tc.parent), scope(tc.child)
			out, _, ok := Attenuate(c, bit, NewReach("p", p, nil))
			got := "refused"
			if ok {
				got = text(out.CondFor(bit))
			}
			if got != tc.want {
				t.Errorf("%v %s: %s, want %s", bit, tc.name, got, tc.want)
			}
			if ok && Validate(out) != nil {
				t.Errorf("%v %s: the result does not validate: %v", bit, tc.name, Validate(out))
			}
			if got := text(ClampUnder(c, bit, NewReach("p", p, map[string][]string{"p": {"c"}})).CondFor(bit)); got != tc.clamped {
				t.Errorf("%v %s: a cascade left %s, want %s", bit, tc.name, got, tc.clamped)
			}
			wide := WiderThanParent([]Task{{ID: "p", Caps: bit, Scope: p}, {ID: "c", Creator: "p", Caps: bit, Scope: c}}, "c").Bits&bit != 0
			if want := tc.want == "refused" || (tc.child == "-" && tc.parent != "-"); wide != want {
				t.Errorf("%v %s: wider than parent = %v, want %v", bit, tc.name, wide, want)
			}
		}
	}
	// An unreadable parent condition hands nothing down.
	broken := startScope(t, "bash", "-")
	broken.Overrides[0].Cond = &Condition{}
	if got := ClampUnder(startScope(t, "bash", "-"), capSpawn, NewReach("p", broken, nil)).CondFor(capSpawn); got.RefuseStart(AgentStart{Agent: "bash"}) == nil {
		t.Errorf("a cascade under an unreadable condition still starts bash: %v", got)
	}
	if !IsNarrowing(capSpawn, startScope(t, "-", "-"), capSpawn, startScope(t, "bash", "-")) ||
		IsNarrowing(capSpawn, startScope(t, "bash", "-"), capSpawn, startScope(t, "bash,claude", "-")) {
		t.Error("IsNarrowing does not follow the condition on spawn")
	}
}

func TestStoreSetAttenuation(t *testing.T) {
	scope := func(list string) Scope {
		s := Scope{Base: protocol.ScopeBase_Subtree}
		if c := storesCond(t, list); c != nil {
			s.Overrides = []ScopeOverride{{Caps: capTR, Base: protocol.ScopeBase_Subtree, Cond: c}}
		}
		return s
	}
	for _, tc := range []struct{ parent, child, want string }{
		{"claude,codex", "claude", "agents:claude"},
		{"claude", "codex", "refused"},
		{"claude", "-", "agents:claude"},
	} {
		out, _, ok := Attenuate(scope(tc.child), capTR, NewReach("p", scope(tc.parent), nil))
		got := "refused"
		if ok {
			got = out.CondFor(capTR).Spec()
		}
		if got != tc.want {
			t.Errorf("%s under %s: %s, want %s", tc.child, tc.parent, got, tc.want)
		}
	}
}

// The intersection is never wider than either side, also where it must drop
// sequences to stay inside the limits.
func TestMeetAgentsStaysInsideBothSides(t *testing.T) {
	a := agentsCond(t, "x+args:"+"a,b,c,d,e,f,g,h")
	b := agentsCond(t, "x+args:a:b,a:c,a:d,a:e,a:f,a:g,a:h,a")
	m := meetAgents(a, b)
	if err := m.check(); err != nil {
		t.Fatal(err)
	}
	if !a.Contains(m) || !b.Contains(m) || len(m.ArgSequences) == 0 {
		t.Errorf("meet %s is outside a side, or empty", m.Spec())
	}
}

func TestUnboundStartCaps(t *testing.T) {
	all := capSpawn | capResume | capExact
	for _, tc := range []struct {
		name          string
		caps          protocol.Capability
		spawn, resume string
		base          protocol.ScopeBase
		noSelf        bool
		want          protocol.Capability
	}{
		{"no condition at all", all, "-", "-", protocol.ScopeBase_Subtree, false, 0},
		{"spawn conditioned, both resumes open", all, "bash", "-", protocol.ScopeBase_Subtree, false, capResume | capExact},
		{"resume conditioned, spawn open", capSpawn | capResume, "-", "bash", protocol.ScopeBase_Subtree, false, capSpawn},
		{"both conditioned", capSpawn | capResume, "bash", "bash", protocol.ScopeBase_Subtree, false, 0},
		{"the open bit is not held", capSpawn, "bash", "-", protocol.ScopeBase_Subtree, false, 0},
		{"the conditioned bit is not held", capResume, "bash", "-", protocol.ScopeBase_Subtree, false, 0},
		{"a resume of the task itself", capSpawn | capResume, "bash", "-", protocol.ScopeBase_None, false, capResume},
		{"a resume that names no task", capSpawn | capResume, "bash", "-", protocol.ScopeBase_None, true, 0},
	} {
		s := startScope(t, tc.spawn, tc.resume)
		s.Base, s.ExcludeSelf = tc.base, tc.noSelf
		if got := UnboundStartCaps(tc.caps, s); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
