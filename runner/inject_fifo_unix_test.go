//go:build unix

package runner

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A FIFO left where the runner reads settings must not hold up the task's
// start: opening one blocks until someone writes to it.
func TestInjectionDoesNotBlockOnAFifo(t *testing.T) {
	wt := t.TempDir()
	if err := os.Mkdir(filepath.Join(wt, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(wt, ".claude", "settings.json"), 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- WriteAgentSettings(wt) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a FIFO in place of settings.json was not reported")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WriteAgentSettings blocked on a FIFO")
	}
	if _, err := os.Stat(filepath.Join(wt, ".codex", "hooks.json")); err != nil {
		t.Errorf("the other hooks were not injected: %v", err)
	}
}
