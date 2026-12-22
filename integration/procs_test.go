package integration

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/internal/freeport"
	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/server"
)

// freePort asks the OS for an available TCP port on localhost.
func freePort(t testing.TB) string {
	t.Helper()
	addr, err := freeport.TCP()
	if err != nil {
		t.Fatalf("freePort: %v", err)
	}
	return addr
}

// portNum is the port of a "host:port".
func portNum(t testing.TB, addr string) int {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// freeUDPPort is freePort for UDP.
func freeUDPPort(t testing.TB) string {
	t.Helper()
	addr, err := freeport.UDP()
	if err != nil {
		t.Fatalf("freeUDPPort: %v", err)
	}
	return addr
}

// goUntilDone runs f until ctx or the test ends, and makes the test wait for f
// before its temp dirs, made earlier, are removed. The channel gets f's result.
func goUntilDone(t testing.TB, ctx context.Context, what string, f func(context.Context) error) chan error {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		err := f(ctx)
		if errors.Is(err, runner.ErrTasksLeft) {
			t.Errorf("%s: %v", what, err)
		}
		result <- err
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-returned:
		case <-time.After(40 * time.Second): // past Run's own 30 s wait for its tasks
			t.Errorf("%s still running 40s after its cancel", what)
		}
	})
	return result
}

// goRunner runs a dial-mode runner. runner.Run returns only once its tasks have
// ended, worktree cleanup included, so the test waits for those too.
func goRunner(t testing.TB, ctx context.Context, cfg runner.Config) chan error {
	t.Helper()
	return goUntilDone(t, ctx, "runner", func(ctx context.Context) error { return runner.Run(ctx, cfg) })
}

// goListenRunner is goRunner for a listen-mode runner.
func goListenRunner(t testing.TB, ctx context.Context, cfg runner.ListenConfig) chan error {
	t.Helper()
	return goUntilDone(t, ctx, "listen runner", func(ctx context.Context) error { return runner.ListenAndServe(ctx, cfg) })
}

// endTasks is what agent-runner's main does once its persist loop has returned.
func endTasks(t testing.TB, tasks *runner.TaskRegistry) {
	t.Helper()
	if left := tasks.EndTasks(30 * time.Second); left > 0 {
		t.Errorf("%d tasks still running 30s after the persist loop ended", left)
	}
}

// goServer runs a server.
func goServer(t testing.TB, ctx context.Context, s *server.Server) chan error {
	t.Helper()
	return goUntilDone(t, ctx, "server", s.Run)
}

// bringUpServer runs a server with cfg and gives it 300 ms to bind. A server
// that returned by then could not, and its error is returned.
func bringUpServer(t testing.TB, cfg server.Config) (context.CancelFunc, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := goServer(t, ctx, server.New(cfg))
	select {
	case err := <-done:
		cancel()
		return nil, fmt.Errorf("server returned before the test used it: %w", err)
	case <-time.After(300 * time.Millisecond):
		return cancel, nil
	}
}

// bringUpServerOnFreePorts is bringUpServer with newCfg's ports chosen again
// when the server could not bind them: another process may take a port between
// its choice and the bind.
func bringUpServerOnFreePorts(t testing.TB, newCfg func() server.Config) (server.Config, context.CancelFunc) {
	t.Helper()
	for try := 1; ; try++ {
		cfg := newCfg()
		cancel, err := bringUpServer(t, cfg)
		if err == nil {
			return cfg, cancel
		}
		if try == 3 {
			t.Fatalf("no server after %d choices of ports: %v", try, err)
		}
		t.Logf("choosing new ports: %v", err)
	}
}
