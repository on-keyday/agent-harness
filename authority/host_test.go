package authority

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// hostSet builds a normalised host_set condition, failing the test on error.
func hostSet(t *testing.T, spans []PortSpan, entries ...string) *Condition {
	t.Helper()
	c, err := NewCondition(protocol.ConditionKind_HostSet, nil, spans, entries)
	if err != nil {
		t.Fatalf("NewCondition(%v, %v): %v", entries, spans, err)
	}
	return c
}

func hostObj(host string, port uint16) Object {
	return Object{Kind: protocol.ConditionKind_HostSet, Host: host, Port: port}
}

func TestCanonicalHost(t *testing.T) {
	got, err := CanonicalHost("VM1.Example.COM.")
	if err != nil || got != "vm1.example.com" {
		t.Fatalf("CanonicalHost = %q, %v; want vm1.example.com", got, err)
	}
	for _, bad := range []string{
		"", "a..b", "-a.com", "a-.com", strings.Repeat("a", 64) + ".com",
		strings.Repeat("a.", 126) + "ab", "é.com", "a_b.com", ".a.com",
	} {
		if got, err := CanonicalHost(bad); err == nil {
			t.Errorf("CanonicalHost(%q) = %q, want an error", bad, got)
		}
	}
}

func TestCanonicalHostEntryRefusesIP(t *testing.T) {
	for _, ip := range []string{"10.0.0.1", "::1", "[::1]"} {
		if got, err := CanonicalHostEntry(ip); err == nil {
			t.Errorf("CanonicalHostEntry(%q) = %q, want an error", ip, got)
		}
	}
	got, err := CanonicalHostEntry(".Example.com")
	if err != nil || got != ".example.com" {
		t.Fatalf("CanonicalHostEntry = %q, %v; want .example.com", got, err)
	}
}

func TestHostSetLabelBoundary(t *testing.T) {
	c := hostSet(t, nil, ".example.com")
	for host, want := range map[string]bool{
		"a.example.com":   true,
		"b.a.example.com": true,
		"example.com":     false,
		"badexample.com":  false,
	} {
		if got := c.Allows(hostObj(host, 1)); got != want {
			t.Errorf("Allows(%s) = %v, want %v", host, got, want)
		}
	}
}

func TestHostSetCanonicalCaseAndDot(t *testing.T) {
	c := hostSet(t, nil, "VM1.Example.com.")
	if !c.Allows(hostObj("vm1.example.com", 1)) {
		t.Error("an exact entry written in mixed case with a dot must admit its canonical name")
	}
	if c.Allows(hostObj("vm2.example.com", 1)) {
		t.Error("an exact entry admitted another name")
	}
}

func TestHostSetPorts(t *testing.T) {
	c := hostSet(t, []PortSpan{{8540, 8541}}, "vm1.example.com")
	if !c.Allows(hostObj("vm1.example.com", 8540)) || c.Allows(hostObj("vm1.example.com", 22)) {
		t.Error("spans must bound the port")
	}
	if !hostSet(t, nil, "vm1.example.com").Allows(hostObj("vm1.example.com", 22)) {
		t.Error("no spans must admit every port")
	}
	if c.Allows(Object{Kind: protocol.ConditionKind_PortRange, Port: 8540}) {
		t.Error("an object of another kind was admitted")
	}
}

func TestHostSetContainsSpans(t *testing.T) {
	c := hostSet(t, []PortSpan{{8540, 8541}}, ".example.com")
	if !c.Contains(hostSet(t, []PortSpan{{8540, 8540}}, "vm1.example.com")) {
		t.Error("a narrower name and span must be contained")
	}
	if c.Contains(hostSet(t, nil, "vm1.example.com")) {
		t.Error("a child with no spans (every port) must not be contained by a granter with spans")
	}
	if !hostSet(t, nil, ".example.com").Contains(hostSet(t, []PortSpan{{1, 2}}, "vm1.example.com")) {
		t.Error("a granter with no spans contains a child with spans")
	}
}

func TestHostSetContainsSuffix(t *testing.T) {
	c := hostSet(t, nil, ".example.com")
	if !c.Contains(hostSet(t, nil, ".a.example.com", "x.example.com")) {
		t.Error("a sub-suffix and a name below must be contained")
	}
	if hostSet(t, nil, "x.example.com").Contains(c) {
		t.Error("an exact entry must not contain a suffix")
	}
	if c.Contains(hostSet(t, nil, ".example.com", "other.org")) {
		t.Error("an entry outside must make the whole set uncontained")
	}
}

func TestHostSetIntersect(t *testing.T) {
	a := hostSet(t, []PortSpan{{8540, 8545}}, ".example.com")
	b := hostSet(t, []PortSpan{{8544, 9000}}, ".a.example.com", "y.other")
	got := a.Intersect(b)
	want := hostSet(t, []PortSpan{{8544, 8545}}, ".a.example.com")
	if !got.Equal(want) {
		t.Fatalf("Intersect = %s, want %s", got.Label(), want.Label())
	}
	none := hostSet(t, []PortSpan{{1, 2}}, ".example.com").Intersect(hostSet(t, []PortSpan{{3, 4}}, ".example.com"))
	if none.Allows(hostObj("x.example.com", 1)) || none.Allows(hostObj("x.example.com", 3)) {
		t.Error("disjoint spans on both sides must admit nothing")
	}
	open := hostSet(t, nil, ".example.com").Intersect(hostSet(t, []PortSpan{{3, 4}}, ".example.com"))
	if !open.Allows(hostObj("x.example.com", 3)) || open.Allows(hostObj("x.example.com", 5)) {
		t.Errorf("no spans on one side must take the other's: %s", open.Label())
	}
}

func TestHostSetLabelRoundTrip(t *testing.T) {
	if got := hostSet(t, []PortSpan{{8540, 8541}}, "vm1.other", ".example.com").Label(); got != "hosts:.example.com,vm1.other+ports:8540-8541" {
		t.Errorf("Label = %q", got)
	}
	if got := hostSet(t, nil, ".example.com").Label(); got != "hosts:.example.com" {
		t.Errorf("Label = %q", got)
	}
}

func TestHostSetWireRoundTrip(t *testing.T) {
	c := hostSet(t, []PortSpan{{8540, 8541}}, ".example.com", "vm1.other")
	back, err := ConditionFromWire(c.ToWire(protocol.Capability_RunnerAdmin))
	if err != nil || !back.Equal(c) {
		t.Fatalf("round trip = %v, %v; want %s", back, err, c.Label())
	}
	if _, err := ConditionFromWire(c.ToWire(protocol.Capability_ExecRun)); err == nil || !strings.Contains(err.Error(), "does not apply") {
		t.Fatalf("a host_set on exec_run: %v, want 'does not apply'", err)
	}
	if ApplicableBits(protocol.ConditionKind_HostSet) != protocol.Capability_RunnerAdmin {
		t.Fatal("host_set must apply to runner_admin only")
	}
}

func TestHostSetLimits(t *testing.T) {
	var entries []string
	for i := 0; i < 9; i++ {
		entries = append(entries, string(rune('a'+i))+".example.com")
	}
	if _, err := NewCondition(protocol.ConditionKind_HostSet, nil, nil, entries); err == nil {
		t.Error("9 entries accepted")
	}
	var spans []PortSpan
	for i := uint16(0); i < 9; i++ {
		spans = append(spans, PortSpan{10 * (i + 1), 10*(i+1) + 1})
	}
	if _, err := NewCondition(protocol.ConditionKind_HostSet, nil, spans, []string{"a.example.com"}); err == nil {
		t.Error("9 spans accepted")
	}
}

// An empty host_set — what Intersect makes of disjoint names or spans — admits
// nothing and must survive the wire and the WAL as that, not turn into an
// unreadable body that a client then shows as no condition (final review).
func TestHostSetEmptyAdmitsNothingAndRoundTrips(t *testing.T) {
	empty := hostSet(t, []PortSpan{{1, 2}}, ".example.com").Intersect(hostSet(t, []PortSpan{{3, 4}}, ".example.com"))
	if empty.Allows(hostObj("x.example.com", 1)) {
		t.Fatal("an empty host_set admitted something")
	}
	back, err := ConditionFromWire(empty.ToWire(protocol.Capability_RunnerAdmin))
	if err != nil || back.Kind != protocol.ConditionKind_HostSet || back.Allows(hostObj("x.example.com", 1)) {
		t.Fatalf("round trip = %+v, %v; want a host_set admitting nothing", back, err)
	}
}

// The label is pasted back into shells as a --grant-condition value: it must
// hold no character a shell splits or interprets unquoted (final review).
func TestHostSetLabelIsShellInert(t *testing.T) {
	l := hostSet(t, []PortSpan{{8540, 8541}}, ".example.com", "vm1.other").Label()
	if i := strings.IndexAny(l, ";&|<>`$()*?[]{}!# \t'\""); i >= 0 {
		t.Fatalf("label %q holds %q, which a shell would act on", l, l[i])
	}
}
