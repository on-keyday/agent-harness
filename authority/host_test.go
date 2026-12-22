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
	return Object{Kind: protocol.ConditionKind_HostPortSet, Host: host, Port: port}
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

func TestCanonicalHostEntryAddresses(t *testing.T) {
	for in, want := range map[string]string{
		"10.0.0.1":         "10.0.0.1",
		"2001:DB8:0::1":    "2001:db8::1",
		"[::1]":            "::1",
		"10.0.0.0/24":      "10.0.0.0/24",
		"2001:db8::/32":    "2001:db8::/32",
		"10.0.0.5/32":      "10.0.0.5",
		"2001:db8::1/128":  "2001:db8::1",
		".Example.com":     ".example.com",
		"vm1.example.com.": "vm1.example.com",
	} {
		got, err := CanonicalHostEntry(in)
		if err != nil || got != want {
			t.Errorf("CanonicalHostEntry(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// R14 refuses, not coerces; R15 refuses a numeric last label.
	for _, bad := range []string{
		"10.0.0.1/24", "fe80::1%eth0", "::ffff:10.0.0.5", "::ffff:10.0.0.0/120",
		"10.0.0.0/33", "010.0.0.1", "127.1", "2130706433", "0x7f000001", "a.0x7f",
		".127.1", "a.b.10",
	} {
		if got, err := CanonicalHostEntry(bad); err == nil {
			t.Errorf("CanonicalHostEntry(%q) = %q, want an error", bad, got)
		}
	}
	// A label that only starts like a number is a name.
	for _, ok := range []string{"a.0xg", "a.10a", "0x7f.example"} {
		if _, err := CanonicalHostEntry(ok); err != nil {
			t.Errorf("CanonicalHostEntry(%q): %v", ok, err)
		}
	}
}

func TestCanonicalCandidateHost(t *testing.T) {
	for in, want := range map[string]string{
		"::ffff:10.0.0.5":  "10.0.0.5",
		"[2001:DB8::1]":    "2001:db8::1",
		"VM1.example.com.": "vm1.example.com",
	} {
		got, err := CanonicalCandidateHost(in)
		if err != nil || got != want {
			t.Errorf("CanonicalCandidateHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"fe80::1%eth0", "127.1", "2130706433"} {
		if got, err := CanonicalCandidateHost(bad); err == nil {
			t.Errorf("CanonicalCandidateHost(%q) = %q, want an error", bad, got)
		}
	}
}

// R13: a name entry admits no address and an address entry no name.
func TestHostSetNamesAndAddressesApart(t *testing.T) {
	c := hostSet(t, nil, "localhost", ".example.com", "10.0.0.0/24", "2001:db8::1")
	for host, want := range map[string]bool{
		"localhost":     true,
		"a.example.com": true,
		"10.0.0.7":      true,
		"10.0.1.7":      false,
		"2001:db8::1":   true,
		"2001:db8::2":   false,
		"127.0.0.1":     false,
		"::1":           false,
	} {
		if got := c.Allows(hostObj(host, 1)); got != want {
			t.Errorf("Allows(%s) = %v, want %v", host, got, want)
		}
	}
	if hostSet(t, nil, "0.0.0.0/0", "::/0").Allows(hostObj("localhost", 1)) {
		t.Error("an address range admitted a name")
	}
	if hostSet(t, nil, "::/0").Allows(hostObj("10.0.0.1", 1)) {
		t.Error("an IPv6 range admitted an IPv4 address")
	}
}

func TestHostSetAddressContainsAndIntersect(t *testing.T) {
	c := hostSet(t, []PortSpan{{8540, 8541}}, "10.0.0.0/16")
	if !c.Contains(hostSet(t, []PortSpan{{8540, 8540}}, "10.0.3.0/24", "10.0.9.9")) {
		t.Error("a narrower range and an address inside must be contained")
	}
	for _, d := range []string{"10.0.0.0/8", "10.1.0.0/24", "::/0", ".example.com", "localhost"} {
		if c.Contains(hostSet(t, []PortSpan{{8540, 8540}}, d)) {
			t.Errorf("10.0.0.0/16 contains %s", d)
		}
	}
	if hostSet(t, nil, ".example.com").Contains(hostSet(t, nil, "10.0.0.1")) {
		t.Error("a name suffix contains an address")
	}
	got := hostSet(t, nil, "10.0.0.0/16", ".example.com").Intersect(hostSet(t, nil, "10.0.5.0/24", "10.9.0.1", "a.example.com"))
	want := hostSet(t, nil, "10.0.5.0/24", "a.example.com")
	if !got.Equal(want) {
		t.Fatalf("Intersect = %s, want %s", got.Label(), want.Label())
	}
}

func TestHostSetAddressLabelRoundTrip(t *testing.T) {
	c := hostSet(t, []PortSpan{{8540, 8541}}, "2001:db8::/32", "10.0.0.5")
	if got := c.Label(); got != "hosts:10.0.0.5,2001:db8::/32+ports:8540-8541" {
		t.Errorf("Label = %q", got)
	}
	back, err := ConditionFromWire(c.ToWire(protocol.Capability_RunnerAdmin))
	if err != nil || !back.Equal(c) {
		t.Fatalf("round trip = %v, %v; want %s", back, err, c.Label())
	}
	if i := strings.IndexAny(c.Label(), ";&|<>`$()*?[]{}!# \t'\""); i >= 0 {
		t.Fatalf("label %q holds %q, which a shell would act on", c.Label(), c.Label()[i])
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
	if err != nil || back.Kind != protocol.ConditionKind_HostPortSet || back.Allows(hostObj("x.example.com", 1)) {
		t.Fatalf("round trip = %+v, %v; want a host_port_set admitting nothing", back, err)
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
