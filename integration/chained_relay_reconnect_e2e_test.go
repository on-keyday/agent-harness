//go:build integration

package integration

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server"
	"github.com/on-keyday/objtrsf/objproto"
)

// The server's connection to a relay runner is re-made while the runner behind
// the relay keeps its own. An agent there reaches the server before and after.
//
// The server dials the relay, so the new connection rides the same WebSocket
// at the same address as the old one, which is what lets the other runner's
// connection, relayed at that address, live on.
func TestChainedRelay_AfterTheRelayReconnects_E2E(t *testing.T) {
	if testing.Short() {
		t.Skip("E2E test skipped in -short mode")
	}
	const (
		serverAddr   = "127.0.0.1:18652"
		relayListen  = "127.0.0.1:18653"
		targetListen = "127.0.0.1:18654"
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	parse := func(addr string) objproto.ConnectionID {
		t.Helper()
		c, err := objproto.ParseConnectionID("ws:"+addr+"-*",
			objproto.ParseOption_AllowRandomID|objproto.ParseOption_ResolveAddr)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	srv := server.New(server.Config{RunnerKeys: testRunnerKeys(), Addr: serverAddr, DataDir: t.TempDir()})
	done := []chan error{goServer(t, ctx, srv)}
	for host, listen := range map[string]string{"re-relay": relayListen, "re-target": targetListen} {
		done = append(done, goListenRunner(t, ctx, runner.ListenConfig{
			Config: runner.Config{RunnerKey: testRunnerKey, RunnerID: runner.NewRunnerID(),
				AllowedRoots: []string{t.TempDir()}, MaxTasks: 1, Hostname: host},
			WSListen: listen,
		}))
	}
	time.Sleep(300 * time.Millisecond)
	serverCID := parse(serverAddr)

	dial := func(listen string, via protocol.RunnerID) {
		t.Helper()
		dctx, dcancel := context.WithTimeout(ctx, 15*time.Second)
		defer dcancel()
		resp, err := cli.ServerDialRunner(dctx, serverCID, parse(listen), via)
		if err != nil || resp.Status != protocol.DialRunnerStatus_Ok {
			t.Fatalf("dial %s: %v, %v", listen, resp.Status, err)
		}
	}
	dial(relayListen, protocol.RunnerID{})
	relay := waitForRunnerByHostname(t, srv, "re-relay", 5*time.Second)
	dial(targetListen, relay.Identity)
	target := waitForRunnerByHostname(t, srv, "re-target", 5*time.Second)

	// What `harness-cli ls` does in a task on the target's machine.
	listFromTheTarget := func(when string) {
		t.Helper()
		t.Setenv("HARNESS_PROXY_VIA_RUNNER", "ws:"+targetListen+"-*")
		t.Setenv("HARNESS_TASK_ID", "000102030405060708090a0b0c0d0e0f")
		defer t.Setenv("HARNESS_PROXY_VIA_RUNNER", "")
		defer t.Setenv("HARNESS_TASK_ID", "")
		lctx, lcancel := context.WithTimeout(ctx, 20*time.Second)
		defer lcancel()
		var out bytes.Buffer
		if err := cli.List(lctx, serverCID, &out, verb.FinishedDefault); err != nil {
			t.Fatalf("list from the target %s: %v", when, err)
		}
	}
	listFromTheTarget("before the relay reconnects")

	dial(relayListen, protocol.RunnerID{})
	deadline := time.Now().Add(10 * time.Second)
	for {
		now := waitForRunnerByHostname(t, srv, "re-relay", 5*time.Second)
		if now.ID != relay.ID {
			if now.ID.Addr != relay.ID.Addr || now.Identity != relay.Identity {
				t.Fatalf("the relay came back as %v at %v, was %v at %v", now.Identity, now.ID, relay.Identity, relay.ID)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the relay's connection was not replaced")
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(time.Second) // the old connection's end reaches the server
	if now := waitForRunnerByHostname(t, srv, "re-target", 5*time.Second); now.ID != target.ID {
		t.Fatalf("the target reconnected too (%v, was %v): this no longer tests a kept connection", now.ID, target.ID)
	}
	listFromTheTarget("after the relay reconnected")

	cancel()
	for _, ch := range done {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
		}
	}
}
