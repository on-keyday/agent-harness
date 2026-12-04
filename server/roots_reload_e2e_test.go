package server

import (
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner"
)

// A reread's failure reason that is pending when the runner connects is sent
// after the hello, never before it: the server closes a connection whose
// first message is not its authentication, so a reason sent early cost every
// reconnect — and, after a deliberate server restart, every held agent once
// the hold expired. Found by review; the unit tests faked the send.
func TestPendingRootsErrorSentAfterHello(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, key, _ := ed25519.GenerateKey(nil)
	keys, _ := LoadRunnerKeyStore("", []RunnerKeyRecord{{Key: key.Public().(ed25519.PublicKey)}})
	s := New(Config{RunnerKeys: keys, Addr: "127.0.0.1:18697", DataDir: t.TempDir()})
	go func() { _ = s.Run(ctx) }()
	time.Sleep(300 * time.Millisecond)

	repo := t.TempDir()
	file := filepath.Join(t.TempDir(), "roots.json")
	good := `{"roots":[{"path":"` + filepath.ToSlash(repo) + `","worktree":false}]}`
	if err := os.WriteFile(file, []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	rc, err := runner.ParseRootsConfig([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	tasks := runner.NewTaskRegistry()
	st := runner.NewRootsState(rc, 1)
	w := runner.NewRootsWatcher(file, st, tasks.SendRunnerConfig, nil)
	w.Prime()
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(file, []byte(`{"roots":[`), 0o644); err != nil {
		t.Fatal(err)
	}
	w.Poll()
	w.Poll() // the failure is in force, not sent: no connection yet

	cands, _ := runner.ParseServerCandidates("ws:127.0.0.1:18697-*")
	cfg := runner.Config{RunnerKey: key, RunnerID: runner.NewRunnerID(), ServerCandidates: cands,
		RootsState: st, RootsWatcher: w, MaxTasks: 1, Hostname: "pending-roots-err", Tasks: tasks}
	ep, err := runner.NewDialEndpoint(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	go connauth.PersistLoop(ctx,
		func(dctx context.Context) (connauth.PersistHandle, error) {
			attempts.Add(1)
			return runner.ConnectWith(dctx, ep, cfg)
		},
		func(rc context.Context, h connauth.PersistHandle) error {
			return runner.OnConnect(rc, h.(*runner.RunHandle))
		},
		connauth.PersistConfig{Enabled: true, InitialBackoff: 50 * time.Millisecond})

	deadline := time.Now().Add(6 * time.Second)
	sawErr := false
	for time.Now().Before(deadline) && !sawErr {
		for _, r := range s.registry.List() {
			if r.Hostname == "pending-roots-err" && r.RootsFileError != "" {
				sawErr = true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond) // a closed connection would have retried by now
	if n := attempts.Load(); !sawErr || n != 1 {
		t.Fatalf("pending reason: connect attempts=%d (want 1) reason registered=%v", n, sawErr)
	}
}
