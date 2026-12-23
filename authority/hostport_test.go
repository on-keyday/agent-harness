package authority

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// to builds a normalised host_port_set from host, spans pairs.
func to(t *testing.T, pairs ...HostPorts) *Condition {
	t.Helper()
	c, err := NewHostPortCondition(pairs)
	if err != nil {
		t.Fatalf("NewHostPortCondition(%v): %v", pairs, err)
	}
	return c
}

func hp(host string, spans ...PortSpan) HostPorts { return HostPorts{Host: host, Spans: spans} }

// The case C14 left out: a:80 and b:5432, and neither a:5432 nor b:80.
func TestHostPortSetPairsAreNotAProduct(t *testing.T) {
	c := to(t, hp("a.example", PortSpan{80, 80}), hp("b.example", PortSpan{5432, 5432}))
	for _, tc := range []struct {
		host string
		port uint16
		want bool
	}{
		{"a.example", 80, true}, {"b.example", 5432, true},
		{"a.example", 5432, false}, {"b.example", 80, false}, {"c.example", 80, false},
	} {
		if got := c.Allows(hostObj(tc.host, tc.port)); got != tc.want {
			t.Errorf("Allows(%s:%d) = %v, want %v", tc.host, tc.port, got, tc.want)
		}
	}
}

// AnyHost does not look at the host: a name, an address, and a text with no
// canonical form are admitted; every other entry refuses the last.
func TestAnyHostAdmitsEveryHostText(t *testing.T) {
	c := to(t, hp(AnyHost, PortSpan{8000, 8100}))
	for _, host := range []string{"db.internal", "10.0.0.1", "::1", "fe80::1%eth0", "127.1", "my_db", ""} {
		if !c.Allows(HostPortObject(host, 8000)) {
			t.Errorf("*:8000-8100 refused host %q", host)
		}
		if c.Allows(HostPortObject(host, 8101)) {
			t.Errorf("*:8000-8100 admitted %q on port 8101", host)
		}
	}
	for _, entry := range []string{"my-db", ".internal", "0.0.0.0/0", "::/0"} {
		for _, host := range []string{"fe80::1%eth0", "127.1", "my_db", ""} {
			if to(t, hp(entry, everyPort)).Allows(HostPortObject(host, 1)) {
				t.Errorf("entry %s admitted host text %q, which has no canonical form", entry, host)
			}
		}
	}
}

// HostPortObject canonicalises as an entry is: case, one trailing dot,
// brackets, an IPv4-mapped address.
func TestHostPortObjectCanonicalForm(t *testing.T) {
	c := to(t, hp("db.internal", PortSpan{5432, 5432}), hp("127.0.0.0/8", everyPort), hp("::1", everyPort))
	for host, want := range map[string]bool{
		"DB.Internal.": true, "db.internal": true, "x.db.internal": false,
		"127.0.0.1": true, "::ffff:127.0.0.1": true, "[::1]": true, "::1": true,
		"0.0.0.0": false, "::": false, "localhost": false,
	} {
		if got := c.Allows(HostPortObject(host, 5432)); got != want {
			t.Errorf("Allows(%q) = %v, want %v", host, got, want)
		}
	}
}

// port_range and host_set are read as the host_port_set admitting the same
// objects: ports:S = *:S, hosts:E+ports:S = E:S per entry, hosts:E = E:*.
func TestLegacyKindsBecomeHostPortSets(t *testing.T) {
	pr, err := NewCondition(protocol.ConditionKind_PortRange, nil, []PortSpan{{8000, 8100}, {22, 22}}, nil)
	if err != nil || !pr.Equal(to(t, hp(AnyHost, PortSpan{22, 22}, PortSpan{8000, 8100}))) {
		t.Fatalf("port_range = %v, %v", pr, err)
	}
	hs, err := NewCondition(protocol.ConditionKind_HostSet, nil, []PortSpan{{8540, 8541}}, []string{".Example.com", "10.0.0.5"})
	if err != nil || !hs.Equal(to(t, hp(".example.com", PortSpan{8540, 8541}), hp("10.0.0.5", PortSpan{8540, 8541}))) {
		t.Fatalf("host_set with spans = %v, %v", hs, err)
	}
	open, err := NewCondition(protocol.ConditionKind_HostSet, nil, nil, []string{"vm1.example.com"})
	if err != nil || !open.Equal(to(t, hp("vm1.example.com", everyPort))) {
		t.Fatalf("host_set without spans = %v, %v", open, err)
	}
	none, err := NewCondition(protocol.ConditionKind_PortRange, nil, nil, nil)
	if err != nil || none.Kind != protocol.ConditionKind_HostPortSet || none.Allows(HostPortObject("a", 1)) {
		t.Fatalf("an empty port_range must stay a condition admitting nothing: %+v, %v", none, err)
	}
	// "*" is not a host_set entry: only a host_port_set names it.
	if _, err := NewCondition(protocol.ConditionKind_HostSet, nil, nil, []string{"*"}); err == nil {
		t.Fatal("host_set accepted *")
	}
	// Both old wire bodies decode to it, under the bits their own kind had.
	var p protocol.PortRangeCondition
	p.SetSpans([]protocol.PortSpan{{Lo: 22, Hi: 22}})
	w := protocol.GrantCondition{Caps: protocol.Capability_ForwardLocal, Kind: protocol.ConditionKind_PortRange}
	w.SetPortRange(p)
	if c, err := ConditionFromWire(w); err != nil || !c.Equal(to(t, hp(AnyHost, PortSpan{22, 22}))) {
		t.Fatalf("a port_range body = %v, %v", c, err)
	}
	w.Caps = protocol.Capability_RunnerAdmin
	if _, err := ConditionFromWire(w); err == nil || !strings.Contains(err.Error(), "does not apply") {
		t.Fatalf("a port_range body on runner_admin: %v, want 'does not apply'", err)
	}
}

func TestHostPortSetAppliesToForwardsAndRunnerAdmin(t *testing.T) {
	c := to(t, hp("db.internal", PortSpan{5432, 5432}))
	for _, bit := range []protocol.Capability{protocol.Capability_ForwardLocal, protocol.Capability_ForwardRemote,
		protocol.Capability_ForwardLocalHost, protocol.Capability_ForwardRemoteHost, ForwardPortCaps,
		protocol.Capability_RunnerAdmin, protocol.Capability_ForwardLocal | protocol.Capability_RunnerAdmin} {
		back, err := ConditionFromWire(c.ToWire(bit))
		if err != nil || !back.Equal(c) {
			t.Errorf("%s: round trip = %v, %v", CapsLabel(bit), back, err)
		}
	}
	for _, bit := range []protocol.Capability{protocol.Capability_ExecRun, protocol.Capability_ForwardLink, protocol.Capability_ForwardLocal | protocol.Capability_ExecRun} {
		if _, err := ConditionFromWire(c.ToWire(bit)); err == nil || !strings.Contains(err.Error(), "does not apply") {
			t.Errorf("%s: %v, want 'does not apply'", CapsLabel(bit), err)
		}
	}
}

func TestHostPortSetContains(t *testing.T) {
	granter := to(t, hp(AnyHost, PortSpan{80, 80}), hp(".example.com", PortSpan{8000, 8100}), hp("10.0.0.0/16", PortSpan{22, 22}))
	for _, tc := range []struct {
		name  string
		child *Condition
		want  bool
	}{
		{"a name on the any-host port", to(t, hp("other.org", PortSpan{80, 80})), true},
		{"any host on the any-host port", to(t, hp(AnyHost, PortSpan{80, 80})), true},
		{"any host on a wider port list", to(t, hp(AnyHost, PortSpan{80, 81})), false},
		{"any host on a suffix's ports", to(t, hp(AnyHost, PortSpan{8000, 8000})), false},
		{"a name below the suffix, its ports and the any-host port", to(t, hp("a.example.com", PortSpan{80, 80}, PortSpan{8000, 8050})), true},
		{"a name below the suffix on another port", to(t, hp("a.example.com", PortSpan{22, 22})), false},
		{"the apex of the suffix", to(t, hp("example.com", PortSpan{8000, 8000})), false},
		{"a narrower range", to(t, hp("10.0.3.0/24", PortSpan{22, 22})), true},
		{"a wider range", to(t, hp("10.0.0.0/8", PortSpan{22, 22})), false},
		{"one pair inside and one outside", to(t, hp("a.example.com", PortSpan{8000, 8000}), hp("b.other", PortSpan{8000, 8000})), false},
		{"no pairs", to(t), true},
	} {
		if got := granter.Contains(tc.child); got != tc.want {
			t.Errorf("%s: Contains(%s) = %v, want %v", tc.name, tc.child.Spec(), got, tc.want)
		}
	}
	// A pair's ports may come from two pairs of the granter that both contain
	// its host: the spans meet end to end.
	joined := to(t, hp(".example.com", PortSpan{1, 100}), hp(AnyHost, PortSpan{101, 200}))
	if !joined.Contains(to(t, hp("a.example.com", PortSpan{50, 150}))) {
		t.Error("spans of two containing pairs must add up")
	}
	// Two ranges that together cover a wider one are not seen to contain it:
	// refused, never admitted wider (the one inexact case).
	halves := to(t, hp("10.0.0.0/25", everyPort), hp("10.0.0.128/25", everyPort))
	if halves.Contains(to(t, hp("10.0.0.0/24", everyPort))) {
		t.Error("the split-range case changed: update Contains' comment and C14's amendment")
	}
	if to(t, hp("a.example", everyPort)).Contains(to(t, hp(AnyHost, PortSpan{1, 1}))) {
		t.Error("an entry contained AnyHost")
	}
}

func TestHostPortSetIntersect(t *testing.T) {
	a := to(t, hp(AnyHost, PortSpan{80, 80}), hp("a.example", PortSpan{443, 443}))
	b := to(t, hp("a.example", PortSpan{80, 443}), hp(".internal", PortSpan{1, 100}))
	got := a.Intersect(b)
	want := to(t, hp("a.example", PortSpan{80, 80}, PortSpan{443, 443}), hp(".internal", PortSpan{80, 80}))
	if !got.Equal(want) {
		t.Fatalf("Intersect = %s, want %s", got.Spec(), want.Spec())
	}
	if !a.Contains(got) || !b.Contains(got) {
		t.Fatal("an intersection must be contained by both sides")
	}
	none := to(t, hp("a.example", PortSpan{1, 2})).Intersect(to(t, hp("a.example", PortSpan{3, 4})))
	if none.Kind != protocol.ConditionKind_HostPortSet || len(none.Pairs) != 0 || none.Allows(hostObj("a.example", 1)) {
		t.Fatalf("disjoint ports = %+v, want a host_port_set with no pairs", none)
	}
	back, err := ConditionFromWire(none.ToWire(protocol.Capability_ForwardLocal))
	if err != nil || back.Kind != protocol.ConditionKind_HostPortSet || back.Allows(HostPortObject("a.example", 1)) {
		t.Fatalf("an empty host_port_set over the wire = %+v, %v", back, err)
	}
}

func TestHostPortSetNormalises(t *testing.T) {
	c := to(t, hp("B.example.", PortSpan{90, 100}), hp(AnyHost, PortSpan{1, 1}), hp("b.example", PortSpan{80, 89}), hp("a.example"))
	want := []HostPorts{{AnyHost, []PortSpan{{1, 1}}}, {"b.example", []PortSpan{{80, 100}}}}
	if len(c.Pairs) != len(want) {
		t.Fatalf("pairs = %+v, want %+v", c.Pairs, want)
	}
	for i := range want {
		if c.Pairs[i].Host != want[i].Host || len(c.Pairs[i].Spans) != 1 || c.Pairs[i].Spans[0] != want[i].Spans[0] {
			t.Fatalf("pairs = %+v, want %+v", c.Pairs, want)
		}
	}
	if _, err := NewHostPortCondition([]HostPorts{hp("a.example", PortSpan{2, 1})}); err == nil {
		t.Error("a backwards span accepted")
	}
	if _, err := NewHostPortCondition([]HostPorts{hp("a_b", PortSpan{1, 1})}); err == nil {
		t.Error("a host with no canonical form accepted as an entry")
	}
	var many []HostPorts
	for i := 0; i < MaxConditionPairs+1; i++ {
		many = append(many, hp(string(rune('a'+i))+".example", PortSpan{1, 1}))
	}
	if _, err := NewHostPortCondition(many); err == nil {
		t.Error("9 pairs accepted")
	}
	var spans []PortSpan
	for i := uint16(0); i < MaxConditionSpans+1; i++ {
		spans = append(spans, PortSpan{10 * (i + 1), 10*(i+1) + 1})
	}
	if _, err := NewHostPortCondition([]HostPorts{hp("a.example", spans...)}); err == nil {
		t.Error("9 spans on one host accepted")
	}
}

// Label is the shortest spelling, Spec the one full spelling.
func TestHostPortSetLabelAndSpec(t *testing.T) {
	for _, tc := range []struct {
		c           *Condition
		label, spec string
	}{
		{to(t, hp(AnyHost, PortSpan{8000, 8100}, PortSpan{22, 22})), "ports:22,8000-8100", "to:*:22,*:8000-8100"},
		{to(t, hp(AnyHost, everyPort)), "to:*:*", "to:*:*"},
		{to(t, hp("vm1.other", PortSpan{8540, 8541}), hp(".example.com", PortSpan{8540, 8541})),
			"hosts:.example.com,vm1.other+ports:8540-8541", "to:.example.com:8540-8541,vm1.other:8540-8541"},
		{to(t, hp("db.internal", everyPort)), "hosts:db.internal", "to:db.internal:*"},
		{to(t, hp("a.example", PortSpan{80, 80}), hp("b.example", PortSpan{5432, 5432})),
			"to:a.example:80,b.example:5432", "to:a.example:80,b.example:5432"},
		{to(t, hp(AnyHost, PortSpan{80, 80}), hp("2001:db8::/32", PortSpan{443, 443}), hp("::1", everyPort)),
			"to:*:80,[2001:db8::/32]:443,[::1]:*", "to:*:80,[2001:db8::/32]:443,[::1]:*"},
		{to(t), "to:", "to:"},
	} {
		if got := tc.c.Label(); got != tc.label {
			t.Errorf("Label = %q, want %q", got, tc.label)
		}
		if got := tc.c.Spec(); got != tc.spec {
			t.Errorf("Spec = %q, want %q", got, tc.spec)
		}
		// Unquoted in a shell, a spelling may glob ('*', '[') and so fail or
		// stay as written; it must hold nothing that cuts the word short and
		// sends a wider grant (R7's ';').
		for _, s := range []string{tc.c.Label(), tc.c.Spec()} {
			if i := strings.IndexAny(s, ";&|<>`$(){}!# \t'\""); i >= 0 {
				t.Errorf("%q holds %q, which ends or rewrites a shell word", s, s[i])
			}
		}
	}
}
