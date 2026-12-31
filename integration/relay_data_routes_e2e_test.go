//go:build integration

package integration

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server"
	"github.com/on-keyday/objtrsf/objproto"
)

// A runner the server reaches through another runner has that runner's address
// in every table the server holds. A data plane to it needs the relay to pass
// its slot on as well; without that the packets end at the relay.
//
// Both transports for the leg behind the relay: they differ in packet size, and
// a relay passes a packet on as it is.
func TestDataRoutesToARelayedRunnerE2E(t *testing.T) {
	for _, behind := range []string{"ws", "udp"} {
		t.Run(behind, func(t *testing.T) { testDataRoutesThroughRelay(t, behind) })
	}
}

func testDataRoutesThroughRelay(t *testing.T, behind string) {
	clearAgentEnv(t)
	repo := initRepo(t)
	agent, err := filepath.Abs("../testdata/fake-claude-slow.sh")
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := bringUpServerOnFreePorts(t, func() server.Config {
		return server.Config{RunnerKeys: testRunnerKeys(), Addr: freePort(t), UDPAddr: freeUDPPort(t), DataDir: t.TempDir()}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	targetWS, targetUDP := freePort(t), freeUDPPort(t)
	ws := serverCIDAt(t, "ws", cfg.Addr)
	// The relay dials the server; it does not listen. Runners that listen keep
	// their session in one variable of the process, so a relay that listened
	// would find the grant of the runner behind it there and take the bytes
	// itself: the push would arrive with nothing relayed.
	//
	// It has both transports, for either kind of leg behind it.
	goRunner(t, ctx, runner.Config{RunnerKey: testRunnerKey, RunnerID: runner.NewRunnerID(),
		ServerCandidates: runner.CandidatesOf(ws, serverCIDAt(t, "udp", cfg.UDPAddr)), AllowedRoots: []string{t.TempDir()},
		MaxTasks: 1, Hostname: "relay", Tasks: runner.NewTaskRegistry()})
	target := runner.ListenConfig{Config: runner.Config{
		RunnerKey: testRunnerKey, RunnerID: runner.NewRunnerID(), AllowedRoots: []string{repo}, MaxTasks: 1, Hostname: "behind",
		Tasks: runner.NewTaskRegistry(), Profiles: singleAgentProfile(agent)}}
	at := targetWS
	if behind == "udp" {
		at, target.UDPListen = targetUDP, targetUDP
	} else {
		target.WSListen = targetWS
	}
	goListenRunner(t, ctx, target)

	cid := func(s string) objproto.ConnectionID {
		c, err := objproto.ParseConnectionID(s+"-*", objproto.ParseOption_AllowRandomID|objproto.ParseOption_ResolveAddr)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	dial := func(what string, to objproto.ConnectionID, via protocol.RunnerID) {
		waitUntil(t, "dial "+what, func() bool {
			dctx, done := context.WithTimeout(ctx, 10*time.Second)
			defer done()
			resp, err := cli.ServerDialRunner(dctx, ws, to, via)
			return err == nil && resp.Status == protocol.DialRunnerStatus_Ok
		})
	}
	c, err := cli.Dial(ctx, ws, protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	registered := func(host string) (id protocol.RunnerID) {
		waitUntil(t, host+" registered", func() bool {
			s, err := c.Snapshot(ctx)
			if err != nil {
				return false
			}
			for _, r := range s.Runners {
				if string(r.Hostname) == host {
					id = r.Id
					return true
				}
			}
			return false
		})
		return id
	}
	dial("the runner behind it", cid(behind+":"+at), registered("relay"))
	registered("behind")

	taskID, err := openOneshotWith(ctx, c, repo, "relayed", cli.SessionOpts{})
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(repo, ".harness-worktrees", taskID)
	waitUntil(t, "the task's worktree", func() bool { _, err := os.Stat(tree); return err == nil })

	// Large enough for many full packets, whichever leg sizes them.
	want := bytes.Repeat([]byte("relayed "), 64<<10)
	for _, route := range []protocol.DataPlaneRoute{protocol.DataPlaneRoute_Splice, protocol.DataPlaneRoute_Forwarded} {
		pctx, done := context.WithTimeout(ctx, 25*time.Second)
		err := c.FilePushBytes(pctx, taskID, want, "got-"+route.String(), cli.FilePushOpts{Route: route}, nil)
		done()
		if err != nil {
			t.Errorf("push by %v: %v", route, err)
			continue
		}
		// Then a listing: the bytes of one flow the other way.
		if _, err := c.ListFiles(ctx, taskID, ".", route); err != nil {
			t.Errorf("list by %v: %v", route, err)
		}
		if got, err := os.ReadFile(filepath.Join(tree, "got-"+route.String())); err != nil || !bytes.Equal(got, want) {
			t.Errorf("push by %v: %d bytes arrived, %v; want %d", route, len(got), err, len(want))
		}
	}

	// The only address the server has is the relay's, but direct does not use
	// it: the runner behind the relay names its own.
	udp, err := cli.Dial(ctx, serverCIDAt(t, "udp", cfg.UDPAddr), protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	for over, c := range map[string]*cli.Client{"ws": c, "udp": udp} {
		if err := c.FilePushBytes(ctx, taskID, want, "got-direct-"+over, cli.FilePushOpts{Route: protocol.DataPlaneRoute_Direct}, nil); err != nil {
			t.Errorf("push by direct over %s: %v", over, err)
			continue
		}
		if got, err := os.ReadFile(filepath.Join(tree, "got-direct-"+over)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("push by direct over %s: %d bytes arrived, %v", over, len(got), err)
		}
	}
}
