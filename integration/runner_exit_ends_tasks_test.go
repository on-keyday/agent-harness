//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A runner that has returned has nothing left of its tasks: the agent is dead,
// one that ignores SIGTERM too, and its clean worktree is gone. Both used to be
// left to goroutines that end with the runner's process.
func TestRunnerReturnsOnlyAfterItsTasksEnded(t *testing.T) {
	if testing.Short() {
		t.Skip("E2E test skipped in -short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the agent is a shell script that ignores SIGTERM; Windows ends the job at once")
	}
	for _, mode := range []string{"dial", "listen"} {
		t.Run(mode, func(t *testing.T) {
			clearAgentEnv(t)
			repo := tempRepo(t)
			dir := t.TempDir()
			// The agent touches beat for as long as it lives.
			beat := filepath.Join(dir, "beat")
			agent := filepath.Join(dir, "agent.sh")
			script := "#!/bin/sh\ntrap '' TERM\nwhile :; do echo x >>'" + beat + "'; sleep 0.05; done\n"
			if err := os.WriteFile(agent, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			serverCID := startServer(t)
			c := dialClient(t, serverCID)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cfg := runner.Config{RunnerKey: testRunnerKey, RunnerID: runner.NewRunnerID(),
				AllowedRoots: []string{repo}, MaxTasks: 1, Hostname: "exit-" + mode,
				Profiles: singleAgentProfile(agent)}
			var done chan error
			if mode == "dial" {
				cfg.ServerCandidates = runner.CandidatesOf(serverCID)
				done = goRunner(t, ctx, cfg)
			} else {
				addr := freePort(t)
				done = goListenRunner(t, ctx, runner.ListenConfig{Config: cfg, WSListen: addr})
				time.Sleep(300 * time.Millisecond)
				resp, err := cli.ServerDialRunner(ctx, serverCID, serverCIDAt(t, "ws", addr), protocol.RunnerID{})
				if err != nil || resp.Status != protocol.DialRunnerStatus_Ok {
					t.Fatalf("dial-runner: %+v %v", resp, err)
				}
			}
			if !waitForRunnerWithRoot(t, serverCID, repo, 5*time.Second) {
				t.Fatal("the runner did not register")
			}
			taskID := mustOpenOneshot(t, c, repo, "run until killed")
			size := func() int64 {
				st, err := os.Stat(beat)
				if err != nil {
					return 0
				}
				return st.Size()
			}
			eventually(t, func() bool { return size() > 0 }, 15*time.Second, 50*time.Millisecond, "the agent runs")
			worktree := filepath.Join(repo, ".harness-worktrees", taskID)
			if _, err := os.Stat(worktree); err != nil {
				t.Fatalf("no worktree while the agent runs: %v", err)
			}

			cancel()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("the runner did not return")
			}
			if _, err := os.Stat(worktree); !os.IsNotExist(err) {
				t.Errorf("the runner returned with the task's clean worktree still there (stat: %v)", err)
			}
			before := size()
			time.Sleep(500 * time.Millisecond)
			if after := size(); after != before {
				t.Errorf("the agent outlived its runner: it wrote %d bytes in the 500ms after", after-before)
			}
		})
	}
}
