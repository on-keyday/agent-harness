package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The routes of a port forward, and a runner's file_and_forward_routes, as the
// surfaces show them
// (docs/superpowers/specs/2026-12-31-runner-data-routes-design.md).

func TestSplitForwardOptions(t *testing.T) {
	const direct, forwarded = protocol.DataPlaneRoute_Direct, protocol.DataPlaneRoute_Forwarded
	for _, tc := range []struct {
		in, spec string
		want     ForwardOptions
	}{
		{"3000", "3000", ForwardOptions{}},
		{"3000/udp --host", "3000/udp", ForwardOptions{Host: true}},
		{"3000 --route direct", "3000", ForwardOptions{Route: direct}},
		{"3000 --route=forwarded --host", "3000", ForwardOptions{Host: true, Route: forwarded}},
		{"3000 --host --route direct", "3000", ForwardOptions{Host: true, Route: direct}},
	} {
		spec, o, err := SplitForwardOptions(tc.in)
		if err != nil || spec != tc.spec || o != tc.want {
			t.Errorf("%q: %q %+v %v", tc.in, spec, o, err)
		}
		// What Suffix writes reads back as itself.
		if _, again, err := SplitForwardOptions(spec + o.Suffix()); err != nil || again != o {
			t.Errorf("%q: %q read back as %+v, %v", tc.in, o.Suffix(), again, err)
		}
	}
	if _, _, err := SplitForwardOptions("3000 --route drect"); err == nil {
		t.Error("a route that is none was taken")
	}
}

// A count the server cannot make is unknown on every surface, never 0.
func TestUnseenForwardReadsUnknown(t *testing.T) {
	counts := []string{"bytes_to_target", "bytes_from_target", "conns_total", "conns_open", "last_activity_unix_ms"}
	for _, route := range []protocol.DataPlaneRoute{protocol.DataPlaneRoute_Splice, protocol.DataPlaneRoute_Forwarded, protocol.DataPlaneRoute_Direct} {
		seen := route == protocol.DataPlaneRoute_Splice
		fi := &protocol.PortForwardInfo{ForwardId: 1, Route: route, ClientEndpoint: protocol.ClientEndpointKind_OsSocket,
			BindAddr: []byte("127.0.0.1"), BindPort: 80, TargetHost: []byte("127.0.0.1"), TargetPort: 80}
		line := PortForwardTrafficLine(fi)
		if !strings.Contains(line, "route="+route.String()) || strings.Contains(line, "to-target=0") != seen || strings.Contains(line, "traffic=unknown") == seen {
			t.Errorf("%v: %s", route, line)
		}
		var js map[string]any
		if err := json.Unmarshal([]byte(PortForwardInfoJSONLine(fi)), &js); err != nil {
			t.Fatal(err)
		}
		row := ForwardSnapshotRow(fi)
		for _, k := range counts {
			if v, there := js[k]; !there || (v == nil) == seen {
				t.Errorf("%v: json %s = %v (present %v)", route, k, v, there)
			}
			if v, there := row[k]; !there || (v == nil) == seen {
				t.Errorf("%v: browser row %s = %v (present %v)", route, k, v, there)
			}
		}
		spec, ok := PortForwardConfigSpec(fi)
		if _, o, err := SplitForwardOptions(spec); !ok || err != nil || o.Route != route {
			t.Errorf("%v: saved as %q, read back as %v, %v", route, spec, o.Route, err)
		}
	}
}

func TestRouteRefusedText(t *testing.T) {
	var d protocol.DataRoutes
	if got := routeRefusedText(d); !strings.Contains(got, "no other route") || strings.Contains(got, "setting") {
		t.Errorf("nothing left: %s", got)
	}
	d.SetBySetting(true)
	d.SetForwardedOk(true)
	d.SetDirectOk(true)
	if got := routeRefusedText(d); !strings.Contains(got, "file_and_forward_routes") || !strings.HasSuffix(got, "usable instead: --route forwarded, --route direct") {
		t.Errorf("by the setting: %s", got)
	}
}

// What direct needs is said only where it may be the reason, not when the
// runner's owner refused it or it can be taken.
func TestFileRefusalSaysWhatDirectNeeds(t *testing.T) {
	for _, c := range []struct{ setting, direct, want bool }{{false, false, true}, {true, false, false}, {false, true, false}} {
		var d protocol.DataRoutes
		d.SetBySetting(c.setting)
		d.SetSpliceOk(true)
		d.SetDirectOk(c.direct)
		for _, err := range []error{
			openFileTransferStatusError(protocol.OpenFileTransferStatus_RouteUnavailable, d),
			listFilesStatusError(protocol.ListFilesStatus_RouteUnavailable, d)} {
			if got := strings.Contains(err.Error(), "direct needs udp"); got != c.want {
				t.Errorf("%+v: %v", c, err)
			}
		}
	}
}

func TestRunnerDataRoutesShown(t *testing.T) {
	var old protocol.RunnerInfo
	if RunnerDataRoutesStr(old) != "unsupported" || !strings.Contains(RunnerDataRoutesHelp(old), "from before the setting") {
		t.Errorf("a build without it: %s, %s", RunnerDataRoutesStr(old), RunnerDataRoutesHelp(old))
	}
	for _, p := range []protocol.DataRoutePolicy{protocol.DataRoutesAny, protocol.DataRoutesNoDirect, protocol.DataRoutesNoSplice} {
		var r protocol.RunnerInfo
		r.SetRefuseDirect(p.RefuseDirect)
		r.SetRefuseSplice(p.RefuseSplice)
		r.SetDataRoutesKnown(true)
		if RunnerDataRoutesStr(r) != p.String() || !strings.Contains(RunnerDataRoutesHelp(r), "terminals, exec and git still pass through the server") {
			t.Errorf("%v: %s, %s", p, RunnerDataRoutesStr(r), RunnerDataRoutesHelp(r))
		}
	}
}
