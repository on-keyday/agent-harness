package server

import (
	"path/filepath"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// bootFrom is the store half of Server.Run's startup: replay the WAL, attach
// it, then persist what the replay decided on its own.
func bootFrom(t *testing.T, path string) (*TaskStore, int) {
	t.Helper()
	events, _, err := ReadWAL(path)
	if err != nil {
		t.Fatalf("ReadWAL: %v", err)
	}
	s := NewTaskStore()
	s.ReplayEvents(events)
	wal, err := OpenWAL(path)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	t.Cleanup(func() { _ = wal.Close() })
	s.SetWAL(wal)
	return s, s.PersistReplaySweep()
}

// A crash leaves a Running task with no end record, and replay fails it with
// server_restart. That verdict is written once, so the next boot reads it
// back instead of sweeping the task again with a fresh EndedAt -- which made
// a task dead for months show as "ended a minute ago" after every restart and
// kept it out of the retention prune.
func TestReplaySweepIsPersistedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	wal, err := OpenWAL(path)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	crashed := NewTaskStore()
	crashed.SetWAL(wal)
	var rid protocol.RunnerID
	rid.Id[0] = 1
	id := runningTask(t, crashed, rid)
	_ = wal.Close() // the crash: no end record for id

	first, n := bootFrom(t, path)
	if n != 1 {
		t.Fatalf("first boot persisted %d swept task(s), want 1", n)
	}
	e1, _ := first.Get(id)
	if e1.Status != protocol.TaskStatus_Failed || string(e1.ErrorMsg) != "server_restart" || e1.EndedAt == nil {
		t.Fatalf("first boot: %v %q ended=%v, want Failed server_restart with an end time", e1.Status, e1.ErrorMsg, e1.EndedAt)
	}

	second, n := bootFrom(t, path)
	if n != 0 {
		t.Fatalf("second boot persisted %d swept task(s), want 0: the first verdict was not read back", n)
	}
	e2, _ := second.Get(id)
	if e2.Status != protocol.TaskStatus_Failed || string(e2.ErrorMsg) != "server_restart" {
		t.Fatalf("second boot: %v %q, want Failed server_restart", e2.Status, e2.ErrorMsg)
	}
	if e2.EndedAt == nil || e2.EndedAt.UnixNano() != e1.EndedAt.UnixNano() {
		t.Fatalf("second boot EndedAt %v, want the first boot's %v", e2.EndedAt, e1.EndedAt)
	}
}
