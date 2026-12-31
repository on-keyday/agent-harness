//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server"
	"github.com/on-keyday/objtrsf/objproto"
)

// syncBuffer is a log sink shared by the runner's goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) count(sub string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Count(s.b.String(), sub)
}

// awaitSlowAgentStarted waits for fake-claude-slow.sh's first line on the
// task's screen. Detached is the server's view and can land before the runner
// has started the process, and a hold covers only tasks whose child is live
// (runner taskEntry.childLive), so a hold sent on Detached alone holds 0..N of
// them depending on how fast the host spawns — every CI failure of the hold
// tests had that shape, and pinning the test to one CPU made it fail 10 of 10.
func awaitSlowAgentStarted(t *testing.T, c *cli.Client, id string) {
	t.Helper()
	eventually(t, func() bool {
		screen, err := c.SessionSnapshot(context.Background(), id, 40, 120, 200*time.Millisecond, false, os.Stderr)
		return err == nil && strings.Contains(screen, "slow claude starting")
	}, 20*time.Second, 100*time.Millisecond, "the agent is running before the hold")
}

// docs/superpowers/specs/2026-12-04-runner-control-bodies-streamed-design.md:
// a runner whose hello does not fit one datagram still registers, holds its
// tasks across a deliberate server restart, and is re-adopted by the next
// server. The budgets are test overrides over ws: 300 B pushes the hello
// (6 roots) onto a stream while its streamed form still fits, and 50 B does
// the same to the configuration that follows the hello and to a 3-task hold ack,
// which inline is 68 B.
func TestStreamedHelloReadoptsHeldTasksAcrossDeliberateRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake-claude scripts require bash")
	}
	serverAddr := freePort(t)
	dataDir := t.TempDir()
	repo := tempRepo(t)
	roots := []string{repo}
	base := t.TempDir()
	for i := 1; i < 6; i++ {
		p := filepath.Join(base, fmt.Sprintf("root-%02d-%s", i, strings.Repeat("x", 20)))
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, p)
	}

	startServer := func() (*server.Server, context.CancelFunc, chan error) {
		s := server.New(server.Config{RunnerKeys: testRunnerKeys(),
			Addr: serverAddr, DataDir: dataDir, HoldWindow: 30 * time.Second})
		ctx, cancel := context.WithCancel(context.Background())
		done := goServer(t, ctx, s)
		return s, cancel, done
	}
	s1, cancel1, done1 := startServer()
	time.Sleep(300 * time.Millisecond)

	serverCID, err := objproto.ParseConnectionID("ws:"+serverAddr+"-*",
		objproto.ParseOption_AllowRandomID|objproto.ParseOption_ResolveAddr)
	if err != nil {
		t.Fatal(err)
	}
	var logs syncBuffer
	rctx, rcancel := context.WithCancel(context.Background())
	defer rcancel()
	cfg := runner.Config{RunnerKey: testRunnerKey, RunnerID: runner.NewRunnerID(),
		ServerCandidates: runner.CandidatesOf(serverCID),
		Tasks:            runner.NewTaskRegistry(), ProcessCtx: rctx,
		AllowedRoots: roots, MaxTasks: 3, Hostname: "streamed-hello",
		Profiles:                singleAgentProfile(fakeClaudeSlowPath(t)),
		Logger:                  slog.New(slog.NewTextHandler(&logs, nil)),
		ControlBudgetOverride:   300,
		PostHelloBudgetOverride: 50,
		PingInterval:            2 * time.Second,
	}
	goUntilDone(t, rctx, "persist loop", func(ctx context.Context) error {
		err := connauth.PersistLoop(ctx,
			func(dialCtx context.Context) (connauth.PersistHandle, error) { return runner.Connect(dialCtx, cfg) },
			func(runCtx context.Context, ph connauth.PersistHandle) error {
				return runner.OnConnect(runCtx, ph.(*runner.RunHandle))
			},
			connauth.PersistConfig{Enabled: true, InitialBackoff: 200 * time.Millisecond, MaxBackoff: 2 * time.Second})
		endTasks(t, cfg.Tasks)
		return err
	})

	registeredWithAllRoots := func(s *server.Server) bool {
		for _, e := range s.RegisteredRunners() {
			if e.Hostname == "streamed-hello" {
				return len(e.AllowedRoots) == len(roots)
			}
		}
		return false
	}
	eventually(t, func() bool { return registeredWithAllRoots(s1) }, 15*time.Second, 100*time.Millisecond,
		"the streamed hello registers the runner with its 6 roots")
	// The runner sends its configuration once its hello is answered, which can be
	// after the server lists it.
	eventually(t, func() bool { return logs.count("control message streamed") >= 2 }, 10*time.Second, 20*time.Millisecond,
		"the hello and the runner's configuration are streamed")
	if n := logs.count("control message streamed"); n != 2 {
		t.Fatalf("%d streamed control messages before the hold, want 2 (the hello, then the configuration):\n%s", n, logs.b.String())
	}

	c1, err := cli.Dial(context.Background(), serverCID, protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatal(err)
	}
	taskIDs := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		stream, id, err := c1.OpenInteractive(context.Background(), repo,
			cli.SessionOpts{Selector: protocol.RunnerSelector{Kind: protocol.RunnerSelectorKind_Any}})
		if err != nil {
			t.Fatalf("open interactive %d: %v", i, err)
		}
		stream.Close()
		taskIDs = append(taskIDs, id)
	}
	for _, id := range taskIDs {
		eventually(t, func() bool {
			return getTask(t, c1, id).Status == protocol.TaskStatus_Detached
		}, 10*time.Second, 100*time.Millisecond, "the session runs, detached")
		awaitSlowAgentStarted(t, c1, id)
	}
	c1.Close()

	// Deliberate stop: hold first, then cancel.
	if held := s1.RunHoldSequence(); held != 3 {
		t.Fatalf("held %d task(s), want 3", held)
	}
	if n := logs.count("control message streamed"); n != 3 {
		t.Fatalf("%d streamed control messages, want 3 (the hello, the configuration, then the hold ack):\n%s", n, logs.b.String())
	}
	cancel1()
	select {
	case <-done1:
	case <-time.After(10 * time.Second):
		t.Fatal("first server did not stop")
	}

	s2, cancel2, done2 := startServer()
	defer func() {
		cancel2()
		select {
		case <-done2:
		case <-time.After(5 * time.Second):
		}
	}()
	eventually(t, func() bool { return registeredWithAllRoots(s2) }, 15*time.Second, 100*time.Millisecond,
		"the runner reconnects to the restarted server with a streamed hello")
	c2, err := cli.Dial(context.Background(), serverCID, protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	for _, id := range taskIDs {
		eventually(t, func() bool {
			return getTask(t, c2, id).Status == protocol.TaskStatus_Detached
		}, 10*time.Second, 100*time.Millisecond, "the held task is re-adopted, not Failed")
	}
}
