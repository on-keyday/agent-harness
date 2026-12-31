//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// `runner reach`, and what a listing says of the routes before and after
// something was tried
// (docs/superpowers/specs/2026-12-31-direct-route-nat-traversal-design.md §4).
func TestRunnerReachE2E(t *testing.T) {
	r := newRouteRig(t)
	routes := func(c *cli.Client) (string, protocol.RunnerInfo) {
		t.Helper()
		s, err := c.Snapshot(r.ctx)
		if err != nil || len(s.Runners) != 1 {
			t.Fatalf("%v, %d runners", err, len(s.Runners))
		}
		return cli.RunnerRoutesStr(s.Runners[0]), s.Runners[0]
	}
	waitUntil(t, "the runner's direct socket", func() bool {
		s, _ := routes(r.c)
		return s == "splice=ok,forwarded=ok,direct=untried"
	})
	_, info := routes(r.c)

	for name, cid := range map[string]*cli.Client{"udp": r.c, "ws": func() *cli.Client {
		c, err := cli.Dial(r.ctx, r.ws, protocol.ClientSurface_Cli)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}()} {
		for _, names := range [][]string{nil, {info.Id.Hex()[:8]}, {string(info.KeyLabel), info.Id.Hex()}} {
			if len(names) == 2 && names[0] == "" {
				names = names[1:]
			}
			rows, err := cid.ReachRunnersWith(r.ctx, names)
			if err != nil || len(rows) != 1 {
				t.Fatalf("%s %q: %v, %d rows", name, names, err, len(rows))
			}
			x := rows[0]
			if x.Splice != "ok" || x.Forwarded != "ok" || x.Direct != "ok" || x.Path.RTT <= 0 {
				t.Fatalf("%s: %+v", name, x)
			}
			// 333 ms is what a connection assumes before it measured anything.
			if x.ForwardedRTT <= 0 || x.ForwardedRTT >= 300*time.Millisecond {
				t.Errorf("%s: forwarded in %v on one host", name, x.ForwardedRTT)
			}
			var out bytes.Buffer
			if err := cli.WriteRunnerReachJSON(&out, rows); err != nil {
				t.Fatal(err)
			}
			var j struct {
				Direct string   `json:"direct"`
				RTT    *float64 `json:"direct_rtt_ms"`
				Pairs  []struct {
					Address, Kind string
					RTT           *float64 `json:"rtt_ms"`
				}
			}
			if err := json.Unmarshal(out.Bytes(), &j); err != nil || j.Direct != "ok" || j.RTT == nil || len(j.Pairs) == 0 || j.Pairs[0].Address == "" || j.Pairs[0].Kind == "" {
				t.Fatalf("%v: %s", err, out.String())
			}
		}
	}
	if s, _ := routes(r.c); !strings.HasPrefix(s, "splice=ok,forwarded=ok,direct=ok(") || strings.Contains(s, "another host") {
		t.Errorf("after reach: %s", s)
	}

	r.state.Store(runner.RootsConfig{Roots: r.roots, DataRoutes: protocol.DataRoutesNoDirect})
	rows, err := r.c.ReachRunnersWith(r.ctx, nil)
	if err != nil || rows[0].Direct != "refused" || rows[0].Forwarded != "ok" || rows[0].Note == "" {
		t.Errorf("under no-direct: %v %+v", err, rows)
	}
	r.state.Store(runner.RootsConfig{Roots: r.roots})
	if _, err := r.c.ReachRunnersWith(r.ctx, []string{"nobody"}); err == nil || !strings.Contains(err.Error(), `"nobody"`) {
		t.Errorf("a name nobody has: %v", err)
	}
	rows, err = r.c.ReachRunnersWith(r.ctx, []string{strings.Repeat("9", 32)})
	if err != nil || rows[0].Direct != "not-found" {
		t.Errorf("an id nobody has: %v %+v", err, rows)
	}
}

// A real transfer leaves its outcome in the listing, though its client is gone
// as soon as it is done.
func TestTransferLeavesItsOutcomeE2E(t *testing.T) {
	r := newRouteRig(t)
	src := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(src, []byte("bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := cli.Dial(r.ctx, r.ws, protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(r.ctx, 20*time.Second)
	defer cancel()
	if err := c.FilePush(ctx, r.taskID, src, "f", cli.FilePushOpts{Route: protocol.DataPlaneRoute_Direct}); err != nil {
		t.Fatal(err)
	}
	c.Close()
	s, err := r.c.Snapshot(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := cli.RunnerRoutesStr(s.Runners[0]); !strings.Contains(got, "direct=ok(") {
		t.Errorf("%s", got)
	}
}
