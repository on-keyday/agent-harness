package cli

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/directpath"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func routedRunner(p protocol.DataRoutePolicy, known, socket, relayed bool) protocol.RunnerInfo {
	r := protocol.RunnerInfo{Hostname: []byte("alpha")}
	r.SetDataRoutesKnown(known)
	r.SetRefuseDirect(p.RefuseDirect)
	r.SetRefuseSplice(p.RefuseSplice)
	r.Direct.SetHasSocket(socket)
	r.Direct.SetRelayed(relayed)
	return r
}

func tried(r protocol.RunnerInfo, o protocol.DirectOutcome, age time.Duration, same bool, from string) protocol.RunnerInfo {
	r.Direct.SetOutcomePresent(true)
	r.Direct.SetSameHost(same)
	r.Direct.SetOutcome(o)
	r.Direct.SetOutcomeAgeMs(uint64(age.Milliseconds()))
	r.Direct.SetFromHost([]byte(from))
	return r
}

func TestRunnerRoutesShown(t *testing.T) {
	any := routedRunner(protocol.DataRoutesAny, true, true, false)
	ok := protocol.DirectOutcome{Result: protocol.DirectResult_Ok, Kind: protocol.CandidateKind_Observed, RttUs: 9000}
	none := protocol.DirectOutcome{Result: protocol.DirectResult_NoPath, Ours: 3, Theirs: 2}
	for _, c := range []struct {
		name    string
		r       protocol.RunnerInfo
		browser bool
		row     string
		lines   string // one line that has to be among them
	}{
		{"nothing tried", any, false, "splice=ok,forwarded=ok,direct=untried", "direct: untried — "},
		{"no-direct", routedRunner(protocol.DataRoutesNoDirect, true, true, false), false, "splice=ok,forwarded=ok,direct=refused", "direct: refused — its file_and_forward_routes is no-direct"},
		{"no-splice", routedRunner(protocol.DataRoutesNoSplice, true, true, false), false, "splice=refused,forwarded=ok,direct=untried", "splice: refused — its file_and_forward_routes is no-splice"},
		{"a build before the checks", routedRunner(protocol.DataRoutesAny, true, false, false), false, "splice=ok,forwarded=ok,direct=old-build", "direct: old-build — "},
		{"such a build behind a relay", routedRunner(protocol.DataRoutesAny, true, false, true), false, "splice=ok,forwarded=ok,direct=old-build", "behind another runner"},
		{"a build before the setting", routedRunner(protocol.DataRoutesAny, false, false, false), false, "splice=ok,forwarded=old-build,direct=old-build", "for files only"},
		{"from here", tried(any, ok, 3*time.Minute, true, ""), false, "splice=ok,forwarded=ok,direct=ok(9ms, 3m ago)", "direct: ok(9ms, 3m ago) — observed"},
		{"from a host not named", tried(any, ok, 3*time.Minute, false, ""), false, "splice=ok,forwarded=ok,direct=ok(9ms, 3m ago, from another host)", ""},
		{"from a host named to the operator", tried(any, none, 5*time.Second, false, "192.0.2.7"), false, "splice=ok,forwarded=ok,direct=none(5s ago, from 192.0.2.7)", "no path: 3 addresses of the client x 2 of the runner"},
		{"refused since", tried(routedRunner(protocol.DataRoutesNoDirect, true, true, false), ok, time.Minute, true, ""), false, "splice=ok,forwarded=ok,direct=refused", "direct, last tried: ok(9ms, 1m ago)"},
		{"in a browser", tried(any, ok, 3*time.Minute, false, ""), true, "splice=ok,forwarded=ok,direct=not-from-a-browser", "direct, last tried: ok(9ms, 3m ago, from another host)"},
	} {
		if got := routesStr(c.r, c.browser); got != c.row {
			t.Errorf("%s: %s, want %s", c.name, got, c.row)
		}
		if got := strings.Join(routesLines(c.r, c.browser), "\n"); !strings.Contains(got, c.lines) {
			t.Errorf("%s: %q is not in\n%s", c.name, c.lines, got)
		}
	}
	any.Direct.SetObserver([]byte("out.example:8540"))
	if got := strings.Join(RunnerRoutesLines(any), "\n"); !strings.Contains(got, "observer: out.example:8540") {
		t.Errorf("%s", got)
	}
	b, err := json.Marshal(routesJSON(tried(any, ok, 3*time.Minute, true, "")))
	if want := `{"splice":"ok","forwarded":"ok","direct":"ok","direct_last":{"result":"ok","kind":"observed","rtt_ms":9,"age_ms":180000,"same_host":true,"client_addresses":0,"runner_addresses":0},"observer":"out.example:8540"}`; err != nil || string(b) != want {
		t.Errorf("%v\n got %s\nwant %s", err, b, want)
	}
}

func TestReachTargets(t *testing.T) {
	id := func(b byte) (x protocol.RunnerID) { x.Id[0], x.Id[15] = b, 1; return }
	rs := []protocol.RunnerInfo{{Id: id(0xaa), Hostname: []byte("alpha"), KeyLabel: []byte("gate")}, {Id: id(0xbb), Hostname: []byte("beta"), KeyLabel: []byte("two")}, {Id: id(0xcc), KeyLabel: []byte("two")}}
	other := id(0xdd)
	for _, c := range []struct {
		names []string
		want  int
		err   string
	}{
		{nil, 3, ""}, {[]string{"gate"}, 1, ""}, {[]string{"AA000000"}, 1, ""}, {[]string{"gate", "aa000000"}, 1, ""},
		{[]string{"gate", "bb000000"}, 2, ""}, {[]string{other.Hex()}, 1, ""},
		{[]string{"aa"}, 0, `no connected runner "aa"`}, {[]string{"alpha"}, 0, "no connected runner"}, {[]string{"two"}, 0, "names 2 runners"}, {[]string{""}, 0, "no connected runner"},
	} {
		got, err := reachTargets(rs, c.names)
		if len(got) != c.want || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%q: %d rows, %v", c.names, len(got), err)
		}
	}
}

// An old build takes no forwarded port forward: the listing says so, and
// `runner reach`, whose attempt does not, says it from there.
func TestReachTargetsKeepsWhatTheListingKnows(t *testing.T) {
	old := routedRunner(protocol.DataRoutesAny, false, false, false)
	old.Id.Id[0] = 1
	rows, err := reachTargets([]protocol.RunnerInfo{old, routedRunner(protocol.DataRoutesAny, true, true, false)}, nil)
	if err != nil || rows[0].Forwarded != routeOldBuild || rows[1].Forwarded != routeOK {
		t.Errorf("%v %+v", err, rows)
	}
}

func TestWriteRunnerReach(t *testing.T) {
	addr := netip.MustParseAddrPort("192.0.2.1:5000")
	path := directpath.Path{Addr: addr, Kind: protocol.CandidateKind_Local, RTT: 2 * time.Millisecond}
	rows := []RunnerReach{
		{Name: "alpha", Splice: "ok", Forwarded: "ok", ForwardedRTT: 41 * time.Millisecond, Direct: "ok", Path: path, Note: "local", Pairs: []directpath.Pair{{Path: path, Answered: true}, {Path: directpath.Path{Addr: addr}}}},
		{Splice: "refused", Forwarded: "ok", Direct: "none", Note: "tried 3 of ours x 2 of theirs"},
	}
	var out bytes.Buffer
	WriteRunnerReach(&out, rows)
	want := "RUNNER  ID        splice   forwarded  direct  \n" +
		"alpha   00000000  ok       ok 41ms    ok 2ms  local\n" +
		"?       00000000  refused  ok         none    tried 3 of ours x 2 of theirs\n"
	if out.String() != want {
		t.Errorf("\n%q\nwant\n%q", out.String(), want)
	}
	out.Reset()
	mine, _ := protocol.NewPathCandidate(protocol.CandidateKind_Observed, netip.MustParseAddrPort("198.51.100.4:6000"))
	rows[0].Ours.SetCandidates([]protocol.PathCandidate{mine})
	WriteReachAddresses(&out, rows[0])
	WriteReachAddresses(&out, rows[1]) // not exchanged: nothing
	want = "this end  198.51.100.4:6000  observed\n" +
		"runner    192.0.2.1:5000     local     answered in 2ms\n" +
		"runner    192.0.2.1:5000     observed  no answer\n"
	if out.String() != want {
		t.Errorf("\n%q\nwant\n%q", out.String(), want)
	}
	rows[0].Ours = protocol.PathEnd{}
	out.Reset()
	if err := WriteRunnerReachJSON(&out, rows); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`"direct_rtt_ms":2`, `"pairs":[{"address":"192.0.2.1:5000","kind":"local","rtt_ms":2},{"address":"192.0.2.1:5000","kind":"observed","rtt_ms":null}]`, `"client":null,"runner":null,"pairs":[]`} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("no %s in\n%s", w, out.String())
		}
	}
}

func TestDirectForwardNamesItsPath(t *testing.T) {
	fi := &protocol.PortForwardInfo{Route: protocol.DataPlaneRoute_Direct}
	if got := PortForwardTrafficLine(fi); !strings.Contains(got, "path=unknown") {
		t.Errorf("%s", got)
	}
	fi.SetCounters([]protocol.ForwardCounter{{Key: protocol.ForwardCounterKey_DirectPathKind, Value: uint64(protocol.CandidateKind_Observed)}, {Key: protocol.ForwardCounterKey_DirectPathRttUs, Value: 9000}})
	if got := PortForwardTrafficLine(fi); !strings.Contains(got, "path=observed(9ms)") {
		t.Errorf("%s", got)
	}
	fi.Route = protocol.DataPlaneRoute_Forwarded
	if got := PortForwardTrafficLine(fi); strings.Contains(got, "path=") {
		t.Errorf("a forwarded one has a path: %s", got)
	}
}
