package verb

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

const gcActionHex = "0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a"

func TestParseGrantCondition(t *testing.T) {
	p, err := ParseGrantCondition("forward_local,forward_remote=ports:8000-8100,22")
	if err != nil {
		t.Fatal(err)
	}
	// ports: is every host on those ports, written as a host_port_set.
	if p.Caps != protocol.Capability_ForwardLocal|protocol.Capability_ForwardRemote || p.Kind != protocol.ConditionKind_HostPortSet ||
		p.HostPortSet() == nil || len(p.HostPortSet().Pairs) != 1 || string(p.HostPortSet().Pairs[0].Host.Bytes) != "*" ||
		len(p.HostPortSet().Pairs[0].Spans) != 2 {
		t.Fatalf("ports = %+v", p)
	}
	// ':' in place of '=', as ConditionsLabel prints it.
	if q, err := ParseGrantCondition("forward_local:ports:8000"); err != nil || q.HostPortSet().Pairs[0].Spans[0] != (protocol.PortSpan{Lo: 8000, Hi: 8000}) {
		t.Fatalf("label spelling: %+v %v", q, err)
	}
	// hosts: on a forward bit is the same kind: that host, every port.
	if h, err := ParseGrantCondition("forward_local=hosts:x"); err != nil || specOf(t, h) != "to:x:*" {
		t.Fatalf("forward_local=hosts:x: %+v %v", h, err)
	}
	a, err := ParseGrantCondition("exec_run=actions:" + gcActionHex + "," + strings.ToUpper(gcActionHex))
	if err != nil {
		t.Fatal(err)
	}
	if a.Kind != protocol.ConditionKind_ActionSet || a.ActionSet() == nil || len(a.ActionSet().Actions) != 1 {
		t.Fatalf("actions (one, deduped) = %+v", a)
	}
	for _, bad := range []string{
		"forward_local=ports:65536",
		"forward_local=ports:0",
		"forward_local=ports:9000-8000",
		"forward_local=ports:",
		"exec_run=actions:abc",
		"exec_run=ports:22",                         // a kind on a bit it does not apply to
		"forward_local,cancel=ports:22",             // part of the mask is not a forward bit
		"forward_link=ports:22",                     // ip forwards carry no host and port condition
		"forward_local",                             // no '='
		"=ports:22",                                 // no caps
		"forward_local=ports:1,3,5,7,9,11,13,15,17", // over 8 spans (not adjacent, so they do not merge)
	} {
		if _, err := ParseGrantCondition(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestGrantConditionNeedsMatchingScopeFor(t *testing.T) {
	cond, err := ParseGrantCondition("forward_local=ports:8000-8100")
	if err != nil {
		t.Fatal(err)
	}
	_, exact, _ := ParseScopeFor("forward_local=global")
	marked, err := MarkGrantConditions([]protocol.ScopeOverride{exact}, []protocol.GrantCondition{cond})
	if err != nil || !marked[0].Conditioned() {
		t.Fatalf("exact mask: %v %+v", err, marked)
	}
	if exact.Conditioned() {
		t.Fatal("MarkGrantConditions marked its input instead of a copy")
	}
	_, wider, _ := ParseScopeFor("forward_local,forward_remote=global")
	for name, ovs := range map[string][]protocol.ScopeOverride{"none": nil, "a wider mask": {wider}} {
		_, err := MarkGrantConditions(ovs, []protocol.GrantCondition{cond})
		if err == nil || !strings.Contains(err.Error(), "--scope-for forward_local=") {
			t.Errorf("%s: err = %v, want one naming --scope-for forward_local=", name, err)
		}
	}
	if _, err := parseGrantConditionList([]string{"forward_local=ports:1", "forward_local=ports:2"}); err == nil {
		t.Error("two conditions for one mask accepted")
	}
}

func TestConditionsLabel(t *testing.T) {
	cond, _ := ParseGrantCondition("forward_local=ports:8000-8100")
	_, ov, _ := ParseScopeFor("forward_local=ids:" + strings.Repeat("ab", 16))
	_, other, _ := ParseScopeFor("cancel=none")
	marked, _ := MarkGrantConditions([]protocol.ScopeOverride{ov, other}, []protocol.GrantCondition{cond})
	if got := ConditionsLabel(marked, []protocol.GrantCondition{cond}); got != "forward_local:ports:8000-8100" {
		t.Errorf("label = %q", got)
	}
	// The marker without its body (whoami's inline form, a client that did not
	// fetch it): shown as unknown, never as unconditioned.
	if got := ConditionsLabel(marked, nil); got != "forward_local:(condition unknown)" {
		t.Errorf("label without body = %q", got)
	}
	// What ConditionsLabel prints parses back.
	if _, err := ParseGrantCondition(ConditionsLabel(marked, []protocol.GrantCondition{cond})); err != nil {
		t.Errorf("label does not parse back: %v", err)
	}
	by := ConditionsByCap(protocol.Capability_ForwardLocal|protocol.Capability_ForwardRemote|protocol.Capability_Cancel, marked, []protocol.GrantCondition{cond})
	if len(by) != 1 || by["forward_local"] != "ports:8000-8100" {
		t.Errorf("by cap = %v, want forward_local only (forward_remote is unconditioned)", by)
	}
}

func specOf(t *testing.T, g protocol.GrantCondition) string {
	t.Helper()
	c, err := authority.ConditionFromWire(g)
	if err != nil {
		t.Fatal(err)
	}
	return c.Spec()
}

// to: bounds host and port together; ports: and hosts: are short spellings of
// the same kind (C14's amendment of 2026-12-22).
func TestParseGrantConditionTo(t *testing.T) {
	for in, want := range map[string]string{
		"forward_local=to:db.internal:5432":                "to:db.internal:5432",
		"forward_local=to:DB.Internal.:5432,a.example:80":  "to:a.example:80,db.internal:5432",
		"forward_local=to:a:80,a:443,a:81":                 "to:a:80-81,a:443",
		"forward_remote=to:127.0.0.0/8:9000-9010":          "to:127.0.0.0/8:9000-9010",
		"forward_remote=to:[::1]:9000,[2001:db8::/32]:22":  "to:[2001:db8::/32]:22,[::1]:9000",
		"forward_remote=to:[2001:DB8::]/32:22":             "to:[2001:db8::/32]:22",
		"forward_local=to:*:8000-8100":                     "to:*:8000-8100",
		"forward_local=to:.internal:*":                     "to:.internal:*",
		"forward_local,forward_remote,runner_admin=to:*:*": "to:*:*",
		"runner_admin=to:.runners.example.com:8540-8541":   "to:.runners.example.com:8540-8541",
		"forward_local: to: a:80 , b:5432 ":                "to:a:80,b:5432",
		// The short spellings.
		"forward_local=ports:8000-8100,22":                       "to:*:22,*:8000-8100",
		"runner_admin=ports:8540":                                "to:*:8540",
		"forward_local=hosts:db.internal,10.0.0.0/24+ports:5432": "to:10.0.0.0/24:5432,db.internal:5432",
		"forward_remote=hosts:127.0.0.1":                         "to:127.0.0.1:*",
		"runner_admin=hosts:2001:db8::/32,vm1.other+ports:1-2,5": "to:[2001:db8::/32]:1-2,[2001:db8::/32]:5,vm1.other:1-2,vm1.other:5",
	} {
		g, err := ParseGrantCondition(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if g.Kind != protocol.ConditionKind_HostPortSet {
			t.Errorf("%q: kind %s, want host_port_set", in, g.Kind)
		}
		if got := specOf(t, g); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
		// Both spellings a condition is printed in parse back to it.
		c, _ := authority.ConditionFromWire(g)
		for _, printed := range []string{c.Label(), c.Spec()} {
			back, err := ParseGrantCondition(CapsLabel(g.Caps) + ":" + printed)
			if err != nil || specOf(t, back) != want {
				t.Errorf("%q printed as %q parsed back to %+v, %v", in, printed, back, err)
			}
		}
	}
	for _, bad := range []string{
		"forward_local=to:",
		"forward_local=to:db.internal",                             // no port
		"forward_local=to:db.internal:",                            // empty port
		"forward_local=to::80",                                     // no host
		"forward_local=to:a:80,443",                                // a bare port is not an item
		"forward_local=to:a:0",                                     // port 0 is written only as part of *
		"forward_local=to:a:9000-8000",                             // backwards
		"forward_local=to:a:65536",                                 // out of range
		"forward_local=to:2001:db8::1:443",                         // an address holding ':' without brackets
		"forward_local=to:[::1:443",                                // '[' without ']'
		"forward_local=to:[10.0.0.1]5:80",                          // text after ']' is not part of the host
		"forward_local=to:[db].internal:80",                        // the same, on a name
		"forward_local=to:[::1]x/128:22",                           // only /LEN may follow
		"forward_local=to:[*]:80",                                  // every host is * as it is
		"forward_local=to:a_b:80",                                  // no canonical form
		"forward_local=to:127.1:80",                                // a numeric last label (R15)
		"forward_local=to:10.0.0.1/24:80",                          // bits below the range's length
		"forward_local=to:fe80::1%eth0:80",                         // unbracketed, and a zone
		"forward_local=to:[fe80::1%eth0]:80",                       // a zone
		"forward_local=to:*.example.com:80",                        // no patterns (C5); .example.com is the suffix
		"forward_local=hosts:*",                                    // every host is ports:, or to:*:…
		"exec_run=to:a:80",                                         // a kind on a bit it does not apply to
		"forward_link=to:a:80",                                     // ip forwards carry no host and port condition
		"forward_local,cancel=to:a:80",                             // part of the mask is outside the kind's bits
		"forward_local=to:a:1,b:1,c:1,d:1,e:1,f:1,g:1,h:1,i:1",     // over 8 hosts
		"forward_local=to:a:1,a:3,a:5,a:7,a:9,a:11,a:13,a:15,a:17", // over 8 spans on one host
		// ';' ends a shell command: an unquoted one would send the grant
		// with what came before it. It is not part of the grammar.
		"forward_local=to:a:80;b:5432",
	} {
		if g, err := ParseGrantCondition(bad); err == nil {
			t.Errorf("%q accepted as %s", bad, specOf(t, g))
		}
	}
}

// runners: names a runner by label, key prefix or key, and operations of its
// machine (runner-maint-bit spec §3); the last ':' separates the two.
func TestParseGrantConditionRunners(t *testing.T) {
	key := strings.Repeat("ab", 32)
	for in, want := range map[string]string{
		"runner_maint=runners:gate-1:update":                         "runners:gate-1:update",
		"runner_maint=runners:gate-1:update,gate-1:helpers":          "runners:gate-1:helpers,gate-1:update",
		"runner_maint=runners:gate:1:update":                         "runners:gate:1:update", // a label holding ':'
		"runner_maint=runners:" + strings.ToUpper(key) + ":update":   "runners:" + key + ":update",
		"runner_maint=runners:" + key + ":*,*:probe":                 "runners:*:probe," + key + ":*",
		"runner_maint: runners: gate-1:update , ab12cd34:restart-it": "runners:ab12cd34:restart-it,gate-1:update",
	} {
		g, err := ParseGrantCondition(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if g.Kind != protocol.ConditionKind_RunnerOpSet || g.Caps != protocol.Capability_RunnerMaint {
			t.Errorf("%q: %+v", in, g)
		}
		if got := specOf(t, g); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
		if back, err := ParseGrantCondition("runner_maint=" + want); err != nil || specOf(t, back) != want {
			t.Errorf("%q parsed back to %+v, %v", want, back, err)
		}
	}
	for _, bad := range []string{
		"runner_maint=runners:",
		"runner_maint=runners:gate-1",         // no operation
		"runner_maint=runners:gate-1:",        // an empty one
		"runner_maint=runners::update",        // no runner
		"runner_maint=runners:gate-1:Up date", // not an operation's name
		"runner_enroll=runners:gate-1:update", // a bit it does not apply to
		"runner_maint=to:a:80",                // a kind runner_maint does not take
	} {
		if g, err := ParseGrantCondition(bad); err == nil {
			t.Errorf("%q accepted as %s", bad, specOf(t, g))
		}
	}
}

// runner_view=runners:RUNNER,… : the item is the runner, with no operation
// (runner-view condition spec V9), where runner_maint's holds one.
func TestParseGrantConditionShownRunners(t *testing.T) {
	key := strings.Repeat("ab", 32)
	for in, want := range map[string]string{
		"runner_view=runners:gate-1,gate-2":               "runners:gate-1,gate-2",
		"runner_view=runners:gate:1":                      "runners:gate:1", // a label holding ':'
		"runner_view: runners: gate-1 , gate-1":           "runners:gate-1",
		"runner_view=runners:" + strings.ToUpper(key):     "runners:" + key,
		"runner_view=runners:" + key[:16] + ",ab12cd34ef": "runners:ab12cd34ef," + key[:16], // sorted
	} {
		g, err := ParseGrantCondition(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if g.Kind != protocol.ConditionKind_RunnerSet || g.Caps != protocol.Capability_RunnerView {
			t.Errorf("%q: %+v", in, g)
		}
		if got := specOf(t, g); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
		if back, err := ParseGrantCondition("runner_view=" + want); err != nil || specOf(t, back) != want {
			t.Errorf("%q parsed back to %+v, %v", want, back, err)
		}
	}
	for _, bad := range []string{
		"runner_view=runners:",
		"runner_view=runners:*",
		"runner_view=runners:gate-1,,gate-2",
		"runner_view=runners:a,b,c,d,e,f,g,h,i", // nine
		"runner_view=to:a:80",
		"runner_view,runner_maint=runners:gate-1:update", // the two read it differently
		"runner_view,host_log=runners:gate-1",
		"host_log=runners:gate-1:update",
	} {
		if g, err := ParseGrantCondition(bad); err == nil {
			t.Errorf("%q accepted as %s", bad, specOf(t, g))
		}
	}
	if _, err := ParseGrantCondition("runner_view=runners:a,b,c,d,e,f,g,h"); err != nil {
		t.Errorf("eight runners: %v", err)
	}
}

func TestParseGrantConditionAgents(t *testing.T) {
	for in, want := range map[string]string{
		"spawn=agents:sandbox-claude,bash.exe,bash":   "agents:bash,sandbox-claude",
		"resume,resume_exact=agents:a+args:--m:x,-v":  "agents:a+args:--m:x,-v",
		"resume=agents:my%20agent+args:--k%3av":       "agents:my%20agent+args:--k%3Av",
		"transcript_read=agents:codex,claude":         "agents:claude,codex",
		"transcript_read:agents:harness-agent,claude": "agents:claude,harness-agent",
	} {
		p, err := ParseGrantCondition(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if got := specOf(t, p); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
		wantKind := protocol.ConditionKind_AgentSet
		if p.Caps == protocol.Capability_TranscriptRead {
			wantKind = protocol.ConditionKind_StoreSet
		}
		if p.Kind != wantKind {
			t.Errorf("%q: kind %v, want %v", in, p.Kind, wantKind)
		}
	}
	for _, bad := range []string{
		"cancel=agents:bash",                  // not a bit that starts an agent
		"spawn,transcript_read=agents:claude", // two meanings of the word
		"transcript_read=agents:claude+args:x",
		"spawn=agents:", "spawn=agents:*", "spawn=agents:a+args:", "spawn=agents:a+b",
		"spawn=ports:22",
	} {
		if _, err := ParseGrantCondition(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// spawn's override exists only for its condition: alone, base none, with one.
func TestSpawnOverrideNeedsItsCondition(t *testing.T) {
	const base = "session new --repo /r "
	for _, ok := range []string{
		"--scope-for spawn=none --grant-condition spawn=agents:bash",
		"--scope-for spawn=none --scope-for resume=subtree --grant-condition spawn=agents:bash --grant-condition resume=agents:bash",
	} {
		if _, _, err := ParseCLICommand(strings.Fields(base+ok), nil); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"--scope-for spawn=none",
		"--scope-for spawn=none --scope-for resume=subtree --grant-condition resume=agents:bash",
		"--scope-for spawn=subtree --grant-condition spawn=agents:bash",
		"--scope-for spawn,resume=none --grant-condition spawn,resume=agents:bash",
	} {
		if _, _, err := ParseCLICommand(strings.Fields(base+bad), nil); err == nil || !strings.Contains(err.Error(), "resume / resume_exact") {
			t.Errorf("%q: %v, want a refusal that says what to write", bad, err)
		}
	}
}
