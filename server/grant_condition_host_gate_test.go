package server

import (
	"encoding/json"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The host half of a forward's grant condition (grant conditions C14, amended
// 2026-12-22): forward_local is bounded on the host and port the runner
// dials, forward_remote on the address and port it binds. Each refusal below
// sits beside the same call that the condition admits.

func toCond(t *testing.T, pairs ...authority.HostPorts) *authority.Condition {
	t.Helper()
	c, err := authority.NewHostPortCondition(pairs)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func span(lo, hi uint16) []authority.PortSpan { return []authority.PortSpan{{Lo: lo, Hi: hi}} }

func localTo(t *testing.T) []authority.ScopeOverride {
	return []authority.ScopeOverride{{Caps: protocol.Capability_ForwardLocal, Base: protocol.ScopeBase_Subtree,
		Cond: toCond(t, authority.HostPorts{Host: "db.internal", Spans: span(5432, 5432)},
			authority.HostPorts{Host: "127.0.0.1", Spans: span(8000, 8100)})}}
}

func TestForwardLocalHostHoldsOnEachOpen(t *testing.T) {
	e := newCondGateEnv(t, localTo(t))
	reg := e.registerAt(t, protocol.PortForwardDirection_Local, "db.internal", 5432, "127.0.0.1", 18080)
	if reg.Status != protocol.OpenPortForwardStatus_Ok {
		t.Fatalf("register -L to an admitted host and port: %v", reg.Status)
	}
	for _, tc := range []struct {
		host string
		port uint16
		want protocol.OpenPortForwardStatus
	}{
		{"db.internal", 5432, protocol.OpenPortForwardStatus_Ok},
		{"DB.Internal.", 5432, protocol.OpenPortForwardStatus_Ok}, // one canonical form
		{"127.0.0.1", 8050, protocol.OpenPortForwardStatus_Ok},
		// The registration named an admitted host; a connection naming
		// another is refused on its own open.
		{"other.internal", 5432, protocol.OpenPortForwardStatus_OutsideCondition},
		{"x.db.internal", 5432, protocol.OpenPortForwardStatus_OutsideCondition},
		{"db.internal", 5433, protocol.OpenPortForwardStatus_OutsideCondition},
		// Pairs, not hosts x ports.
		{"127.0.0.1", 5432, protocol.OpenPortForwardStatus_OutsideCondition},
		{"db.internal", 8050, protocol.OpenPortForwardStatus_OutsideCondition},
		// A name entry admits no address and an address entry no name.
		{"localhost", 8050, protocol.OpenPortForwardStatus_OutsideCondition},
		{"10.0.0.1", 5432, protocol.OpenPortForwardStatus_OutsideCondition},
		// Texts with no canonical form: the runner would dial its own host
		// for "", and the C resolver reads 127.1 as 127.0.0.1.
		{"", 8050, protocol.OpenPortForwardStatus_OutsideCondition},
		{"127.1", 8050, protocol.OpenPortForwardStatus_OutsideCondition},
		{"2130706433", 8050, protocol.OpenPortForwardStatus_OutsideCondition},
	} {
		if st := e.openAt(t, reg.ForwardId, tc.host, tc.port); st != tc.want {
			t.Errorf("open %q:%d = %v, want %v", tc.host, tc.port, st, tc.want)
		}
	}
}

func TestForwardLocalRegistrationHost(t *testing.T) {
	e := newCondGateEnv(t, localTo(t))
	if st := e.registerAt(t, protocol.PortForwardDirection_Local, "other.internal", 5432, "127.0.0.1", 18080).Status; st != protocol.OpenPortForwardStatus_OutsideCondition {
		t.Fatalf("register -L to a host outside: %v, want outside_condition", st)
	}
	if st := e.registerAt(t, protocol.PortForwardDirection_Local, "db.internal", 5432, "127.0.0.1", 18080).Status; st != protocol.OpenPortForwardStatus_Ok {
		t.Fatalf("register -L to the admitted host: %v, want ok", st)
	}
	// The condition is forward_local's: the client-side bind of a -L is not
	// the runner's and is not looked at.
	if st := e.registerAt(t, protocol.PortForwardDirection_Local, "db.internal", 5432, "0.0.0.0", 18080).Status; st != protocol.OpenPortForwardStatus_Ok {
		t.Fatalf("register -L with a client bind on every interface: %v, want ok", st)
	}
}

// forward_remote bounded to loopback listening: the hole a port-only
// condition left open (a runner-side listener on every interface).
func TestForwardRemoteBindAddress(t *testing.T) {
	loopback := []authority.ScopeOverride{{Caps: protocol.Capability_ForwardRemote, Base: protocol.ScopeBase_Subtree,
		Cond: toCond(t, authority.HostPorts{Host: "127.0.0.0/8", Spans: span(9000, 9000)})}}
	for _, tc := range []struct {
		bind string
		port uint16
		want protocol.OpenPortForwardStatus
	}{
		{"127.0.0.1", 9000, protocol.OpenPortForwardStatus_Ok},
		{"", 9000, protocol.OpenPortForwardStatus_Ok}, // the runner binds 127.0.0.1
		{"127.0.0.2", 9000, protocol.OpenPortForwardStatus_Ok},
		{"0.0.0.0", 9000, protocol.OpenPortForwardStatus_OutsideCondition},
		{"::", 9000, protocol.OpenPortForwardStatus_OutsideCondition},
		{"::1", 9000, protocol.OpenPortForwardStatus_OutsideCondition}, // another family
		{"localhost", 9000, protocol.OpenPortForwardStatus_OutsideCondition},
		{"10.0.0.5", 9000, protocol.OpenPortForwardStatus_OutsideCondition},
		{"", 9001, protocol.OpenPortForwardStatus_OutsideCondition},
	} {
		e := newCondGateEnv(t, loopback)
		// The target of a -R is the client's side and is not looked at.
		if st := e.registerAt(t, protocol.PortForwardDirection_Remote, "elsewhere.example", 80, tc.bind, tc.port).Status; st != tc.want {
			t.Errorf("register -R binding %q:%d = %v, want %v", tc.bind, tc.port, st, tc.want)
		}
	}
	// The other way round: a grant for every interface does not cover the
	// default bind, which is 127.0.0.1.
	every := []authority.ScopeOverride{{Caps: protocol.Capability_ForwardRemote, Base: protocol.ScopeBase_Subtree,
		Cond: toCond(t, authority.HostPorts{Host: "0.0.0.0", Spans: span(9000, 9000)})}}
	e := newCondGateEnv(t, every)
	if st := e.registerAt(t, protocol.PortForwardDirection_Remote, "x", 80, "0.0.0.0", 9000).Status; st != protocol.OpenPortForwardStatus_Ok {
		t.Errorf("register -R binding 0.0.0.0 under to:0.0.0.0:9000 = %v, want ok", st)
	}
	if st := newCondGateEnv(t, every).registerAt(t, protocol.PortForwardDirection_Remote, "x", 80, "", 9000).Status; st != protocol.OpenPortForwardStatus_OutsideCondition {
		t.Errorf("register -R with no bind address under to:0.0.0.0:9000 = %v, want outside_condition", st)
	}
}

func TestKillPortForwardUsesTheRegistrationHost(t *testing.T) {
	e := newCondGateEnv(t, []authority.ScopeOverride{{Caps: fwdBoth, Base: protocol.ScopeBase_Subtree,
		Cond: toCond(t, authority.HostPorts{Host: "127.0.0.0/8", Spans: span(8000, 8100)})}})
	if st := e.killAt(t, protocol.PortForwardDirection_Local, "db.internal", 8050, "127.0.0.1", 9000); st != protocol.KillPortForwardStatus_OutsideCondition {
		t.Errorf("kill -L to a host outside: %v, want outside_condition", st)
	}
	if st := e.killAt(t, protocol.PortForwardDirection_Local, "127.0.0.1", 8050, "0.0.0.0", 9000); st != protocol.KillPortForwardStatus_Ok {
		t.Errorf("kill -L to the admitted host: %v, want ok", st)
	}
	if st := e.killAt(t, protocol.PortForwardDirection_Remote, "x", 80, "0.0.0.0", 8050); st != protocol.KillPortForwardStatus_OutsideCondition {
		t.Errorf("kill -R bound on every interface: %v, want outside_condition", st)
	}
	if st := e.killAt(t, protocol.PortForwardDirection_Remote, "x", 80, "", 8050); st != protocol.KillPortForwardStatus_Ok {
		t.Errorf("kill -R bound on the default address: %v, want ok", st)
	}
}

// ports:P is every host on those ports, as it was before the host was
// looked at: no host text is refused, a canonical form or not.
func TestPortsConditionStillAdmitsEveryHostText(t *testing.T) {
	e := newCondGateEnv(t, conditionedForwards(t))
	reg := e.registerAt(t, protocol.PortForwardDirection_Local, "my_db", 8050, "127.0.0.1", 18080)
	if reg.Status != protocol.OpenPortForwardStatus_Ok {
		t.Fatalf("register -L to a host with no canonical form under ports: = %v, want ok", reg.Status)
	}
	for _, host := range []string{"my_db", "", "db.internal", "10.0.0.1", "fe80::1%eth0"} {
		if st := e.openAt(t, reg.ForwardId, host, 8050); st != protocol.OpenPortForwardStatus_Ok {
			t.Errorf("open %q:8050 under ports:8000-8100 = %v, want ok", host, st)
		}
		if st := e.openAt(t, reg.ForwardId, host, 9000); st != protocol.OpenPortForwardStatus_OutsideCondition {
			t.Errorf("open %q:9000 under ports:8000-8100 = %v, want outside_condition", host, st)
		}
	}
	if st := newCondGateEnv(t, conditionedForwards(t)).registerAt(t, protocol.PortForwardDirection_Remote, "x", 80, "0.0.0.0", 8050).Status; st != protocol.OpenPortForwardStatus_Ok {
		t.Errorf("register -R on every interface under ports: = %v, want ok (ports: does not bound the address)", st)
	}
}

// Records written before host_port_set: kind 2 (port_range) and kind 3
// (host_set) replay as the host_port_set admitting the same objects, and are
// written back as kind 4.
func TestWALOldConditionKindsReplayAsHostPortSets(t *testing.T) {
	for name, tc := range map[string]struct {
		stored string
		want   *authority.Condition
	}{
		"port_range": {`{"kind":2,"spans":[[8000,8100],[22,22]]}`,
			toCond(t, authority.HostPorts{Host: authority.AnyHost, Spans: []authority.PortSpan{{Lo: 22, Hi: 22}, {Lo: 8000, Hi: 8100}}})},
		"host_set with ports": {`{"kind":3,"spans":[[8540,8541]],"hosts":[".example.com","10.0.0.0/24"]}`,
			toCond(t, authority.HostPorts{Host: ".example.com", Spans: span(8540, 8541)}, authority.HostPorts{Host: "10.0.0.0/24", Spans: span(8540, 8541)})},
		"host_set, every port": {`{"kind":3,"hosts":["vm1.other"]}`,
			toCond(t, authority.HostPorts{Host: "vm1.other", Spans: span(0, 65535)})},
		"host_port_set": {`{"kind":4,"pairs":[{"host":"*","spans":[[80,80]]},{"host":"db.internal","spans":[[5432,5432]]}]}`,
			toCond(t, authority.HostPorts{Host: authority.AnyHost, Spans: span(80, 80)}, authority.HostPorts{Host: "db.internal", Spans: span(5432, 5432)})},
	} {
		var ev WALEvent
		if err := json.Unmarshal([]byte(`{"type":"task_created","task_id":"`+boundX+
			`","repo_path":"/r","ts":1,"capabilities":32,"scope_overrides":[{"caps":32,"base":2,"cond":`+tc.stored+`}]}`), &ev); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		fresh := NewTaskStore()
		fresh.ReplayEvents([]WALEvent{ev})
		got, ok := fresh.Get(boundX)
		if !ok {
			t.Fatalf("%s: record lost", name)
		}
		c := got.Scope.CondFor(protocol.Capability_ForwardLocal)
		if !c.Equal(tc.want) {
			t.Errorf("%s: replayed as %s, want %s", name, c.Spec(), tc.want.Spec())
		}
		raw, err := json.Marshal(conditionToWAL(c))
		if err != nil {
			t.Fatal(err)
		}
		var w WALCondition
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatal(err)
		}
		if w.Kind != uint8(protocol.ConditionKind_HostPortSet) || len(w.Spans) != 0 || len(w.Hosts) != 0 {
			t.Errorf("%s: written back as %s, want kind 4 with pairs only", name, raw)
		}
		if back := conditionFromWAL(&w); !back.Equal(tc.want) {
			t.Errorf("%s: second replay = %s, want %s", name, back.Spec(), tc.want.Spec())
		}
	}
	// What a build from before host_port_set makes of a kind 4 record: its
	// NewCondition refuses the kind, so the record reaches nothing (C7). This
	// build's reader of an unknown kind is the same code path.
	var w WALCondition
	if err := json.Unmarshal([]byte(`{"kind":99,"pairs":[{"host":"*","spans":[[80,80]]}]}`), &w); err != nil {
		t.Fatal(err)
	}
	if c := conditionFromWAL(&w); c == nil || c.Kind != 0 {
		t.Errorf("an unknown kind with pairs replayed as %+v, want kind 0", c)
	}
	for name, stored := range map[string]string{
		"bad host":       `{"kind":4,"pairs":[{"host":"bad host","spans":[[1,1]]}]}`,
		"backwards span": `{"kind":4,"pairs":[{"host":"*","spans":[[9,8]]}]}`,
	} {
		var w WALCondition
		if err := json.Unmarshal([]byte(stored), &w); err != nil {
			t.Fatal(err)
		}
		if c := conditionFromWAL(&w); c == nil || c.Kind != 0 {
			t.Errorf("%s: replayed as %+v, want kind 0", name, c)
		}
	}
}

// A runner_admin condition is checked against a dial candidate's host as
// written and its port, pair by pair: a host of one pair on the port of
// another is refused, and a candidate that does not parse is admitted by none.
func TestDialCandidateObjectAgainstPairs(t *testing.T) {
	pairs, err := authority.NewHostPortCondition([]authority.HostPorts{
		{Host: ".example.com", Spans: []authority.PortSpan{{Lo: 8540, Hi: 8540}}},
		{Host: "10.0.0.0/24", Spans: []authority.PortSpan{{Lo: 9000, Hi: 9000}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	anyHost, err := authority.NewHostPortCondition([]authority.HostPorts{
		{Host: authority.AnyHost, Spans: []authority.PortSpan{{Lo: 8540, Hi: 8540}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		text         string
		pairs, every bool
	}{
		{"ws:VM1.example.com:8540-*", true, true},
		{"ws:vm1.example.com:9000-*", false, false}, // the other pair's port
		{"ws:10.0.0.7:9000-*", true, false},
		{"ws:10.0.0.7:8540-*", false, true}, // the other pair's port; * looks at no host
		{"ws:vm1.other.com:8540-*", false, true},
	} {
		obj, ok := dialCandidateObject(tc.text)
		if !ok {
			t.Errorf("%s: no object", tc.text)
			continue
		}
		if got := pairs.Allows(obj); got != tc.pairs {
			t.Errorf("%s under %s: allowed = %v, want %v", tc.text, pairs.Label(), got, tc.pairs)
		}
		if got := anyHost.Allows(obj); got != tc.every {
			t.Errorf("%s under %s: allowed = %v, want %v", tc.text, anyHost.Label(), got, tc.every)
		}
	}
	if _, ok := dialCandidateObject("ws:vm1.example.com"); ok {
		t.Error("a candidate that does not parse yielded an object")
	}
}
