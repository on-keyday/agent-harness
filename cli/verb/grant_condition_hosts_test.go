package verb

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// --grant-condition runner_admin=hosts:… (runner_admin by scope spec, R3-R7, R13-R15).

func TestParseGrantConditionHosts(t *testing.T) {
	g, err := ParseGrantCondition("runner_admin=hosts:.Example.com,vm1.other+ports:8540-8541")
	if err != nil {
		t.Fatal(err)
	}
	// hosts:…+ports:… is one pair per entry, each carrying the spans.
	h := g.HostPortSet()
	if g.Caps != protocol.Capability_RunnerAdmin || g.Kind != protocol.ConditionKind_HostPortSet || h == nil ||
		len(h.Pairs) != 2 || string(h.Pairs[0].Host.Bytes) != ".example.com" || string(h.Pairs[1].Host.Bytes) != "vm1.other" {
		t.Fatalf("hosts = %+v", g)
	}
	for _, pair := range h.Pairs {
		if len(pair.Spans) != 1 || pair.Spans[0] != (protocol.PortSpan{Lo: 8540, Hi: 8541}) {
			t.Fatalf("hosts = %+v", g)
		}
	}
	// The spelling ConditionsLabel prints parses to the same body.
	label := ConditionsLabel([]protocol.ScopeOverride{conditioned(protocol.Capability_RunnerAdmin)}, []protocol.GrantCondition{g})
	back, err := ParseGrantCondition(label)
	if label != "runner_admin:hosts:.example.com,vm1.other+ports:8540-8541" {
		t.Fatalf("label = %q", label)
	}
	if err != nil || specOf(t, back) != specOf(t, g) {
		t.Fatalf("label %q parsed to %+v, %v", label, back, err)
	}
	// No ports is every port.
	if g, err := ParseGrantCondition("runner_admin=hosts:vm1.example.com"); err != nil || specOf(t, g) != "to:vm1.example.com:*" {
		t.Fatalf("no ports: %+v %v", g, err)
	}
	// Addresses and ranges (R13, R14), IPv6 colons included, and in the label
	// spelling ("runner_admin:hosts:…") too.
	for _, in := range []string{"runner_admin=hosts:2001:DB8::/32,10.0.0.5+ports:8540", "runner_admin:hosts:2001:db8::/32,10.0.0.5+ports:8540"} {
		g, err := ParseGrantCondition(in)
		if err != nil || specOf(t, g) != "to:10.0.0.5:8540,[2001:db8::/32]:8540" {
			t.Fatalf("%q: %+v, %v", in, g, err)
		}
	}
	for _, bad := range []string{
		"exec_run=hosts:a.com", "runner_admin=hosts:10.0.0.1/24", "runner_admin=hosts:127.1",
		"runner_admin=hosts:::ffff:10.0.0.1", "runner_admin=hosts:a.com+ports:0",
		"runner_admin=hosts:", "runner_admin=hosts:a.com+ports:", "runner_admin=hosts:a.com+port:1",
		// ';' separates commands in every shell: an unquoted one would grant
		// hosts:a.com on every port. It is not part of the grammar.
		"runner_admin=hosts:a.com;ports:1",
	} {
		if _, err := ParseGrantCondition(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func conditioned(caps protocol.Capability) protocol.ScopeOverride {
	o := protocol.ScopeOverride{Caps: caps, Base: protocol.ScopeBase_Global}
	o.SetConditioned(true)
	return o
}
