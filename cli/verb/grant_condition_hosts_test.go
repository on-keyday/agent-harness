package verb

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// --grant-condition runner_admin=hosts:… (runner_admin by scope spec, R3-R7).

func TestParseGrantConditionHosts(t *testing.T) {
	g, err := ParseGrantCondition("runner_admin=hosts:.Example.com,vm1.other+ports:8540-8541")
	if err != nil {
		t.Fatal(err)
	}
	h := g.HostSet()
	if g.Caps != protocol.Capability_RunnerAdmin || g.Kind != protocol.ConditionKind_HostSet || h == nil ||
		len(h.Entries) != 2 || string(h.Entries[0].Bytes) != ".example.com" || string(h.Entries[1].Bytes) != "vm1.other" ||
		len(h.Spans) != 1 || h.Spans[0] != (protocol.PortSpan{Lo: 8540, Hi: 8541}) {
		t.Fatalf("hosts = %+v", g)
	}
	// The spelling ConditionsLabel prints parses to the same body.
	label := ConditionsLabel([]protocol.ScopeOverride{conditioned(protocol.Capability_RunnerAdmin)}, []protocol.GrantCondition{g})
	back, err := ParseGrantCondition(label)
	if err != nil || back.HostSet() == nil || len(back.HostSet().Entries) != 2 || len(back.HostSet().Spans) != 1 {
		t.Fatalf("label %q parsed to %+v, %v", label, back, err)
	}
	if g, err := ParseGrantCondition("runner_admin=hosts:vm1.example.com"); err != nil || len(g.HostSet().Spans) != 0 {
		t.Fatalf("no ports: %+v %v", g, err)
	}
	for _, bad := range []string{
		"exec_run=hosts:a.com", "runner_admin=hosts:10.0.0.1", "runner_admin=hosts:a.com+ports:0",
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
