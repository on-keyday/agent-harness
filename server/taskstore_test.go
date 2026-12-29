package server

import (
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

var hexRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

func TestTaskStoreCreate(t *testing.T) {
	s := NewTaskStore()
	before := time.Now()
	id := s.Create("/repo", "prompt", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	after := time.Now()

	if len(id) != 32 {
		t.Fatalf("expected id length 32, got %d", len(id))
	}
	if !hexRE.MatchString(id) {
		t.Fatalf("expected 32 lowercase hex chars, got %q", id)
	}

	entry, ok := s.Get(id)
	if !ok {
		t.Fatalf("Get(%q) returned ok=false, want true", id)
	}
	if entry.Status != protocol.TaskStatus_Queued {
		t.Fatalf("expected Status=Queued, got %v", entry.Status)
	}
	if entry.Prompt != "prompt" {
		t.Fatalf("expected Prompt=%q, got %q", "prompt", entry.Prompt)
	}
	if entry.RepoPath != "/repo" {
		t.Fatalf("expected RepoPath=%q, got %q", "/repo", entry.RepoPath)
	}
	// CreatedAt must fall within the before/after sandwich around Create.
	if entry.CreatedAt.Before(before) || entry.CreatedAt.After(after) {
		t.Fatalf("CreatedAt %v not in [%v, %v]", entry.CreatedAt, before, after)
	}
}

// TestTaskStoreCreateStoresAgentProfile verifies Create records the
// resolved agent profile on the TaskEntry.
func TestTaskStoreCreateStoresAgentProfile(t *testing.T) {
	s := NewTaskStore()
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "codex")

	entry, ok := s.Get(id)
	if !ok {
		t.Fatalf("Get(%q) returned ok=false, want true", id)
	}
	if entry.AgentProfile != "codex" {
		t.Fatalf("AgentProfile=%q want codex", entry.AgentProfile)
	}
}

// TestTaskStoreWALReplayRestoresAgentProfile verifies that AgentProfile
// survives a WAL persist -> ReadWAL -> ReplayEvents round-trip, and that a
// legacy (pre-field) task_created event with no agent_profile key replays
// to the empty-string default.
func TestTaskStoreWALReplayRestoresAgentProfile(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "profile.log")
	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}

	s := NewTaskStore()
	s.SetWAL(wal)
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "codex")
	if err := wal.Close(); err != nil {
		t.Fatalf("wal.Close: %v", err)
	}

	events, _, err := ReadWAL(walPath)
	if err != nil {
		t.Fatalf("ReadWAL: %v", err)
	}
	s2 := NewTaskStore()
	s2.ReplayEvents(events)
	got, ok := s2.Get(id)
	if !ok {
		t.Fatalf("replay: task %q not found", id)
	}
	if got.AgentProfile != "codex" {
		t.Fatalf("replayed AgentProfile=%q want codex", got.AgentProfile)
	}

	// Legacy event: no AgentProfile field set at all (as a pre-Task-4 WAL
	// entry would decode). Must default to "".
	legacyID := "legacy0000000000000000000000001"
	s3 := NewTaskStore()
	s3.ReplayEvents([]WALEvent{{Type: "task_created", TaskID: legacyID, RepoPath: "/repo", Prompt: "p"}})
	gotLegacy, ok := s3.Get(legacyID)
	if !ok {
		t.Fatalf("replay: legacy task %q not found", legacyID)
	}
	if gotLegacy.AgentProfile != "" {
		t.Fatalf("legacy replayed AgentProfile=%q want empty", gotLegacy.AgentProfile)
	}
}

func TestTaskStoreAssignAndFinish(t *testing.T) {
	s := NewTaskStore()
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")

	s.Assign(id, testRunnerID("runner-1"), RunnerHost{}, "/tmp/wt", nil, false)

	entry, ok := s.Get(id)
	if !ok {
		t.Fatal("Get after Assign returned ok=false")
	}
	if entry.Status != protocol.TaskStatus_Running {
		t.Fatalf("expected Status=Running, got %v", entry.Status)
	}
	if entry.AssignedTo != testRunnerID("runner-1") {
		t.Fatalf("expected AssignedTo=%q, got %q", "runner-1", entry.AssignedTo)
	}
	if entry.WorktreeDir != "/tmp/wt" {
		t.Fatalf("expected WorktreeDir=%q, got %q", "/tmp/wt", entry.WorktreeDir)
	}
	if entry.StartedAt == nil {
		t.Fatal("expected StartedAt non-nil after Assign")
	}

	s.Finish(id, 0, []byte{})

	entry, ok = s.Get(id)
	if !ok {
		t.Fatal("Get after Finish returned ok=false")
	}
	if entry.Status != protocol.TaskStatus_Succeeded {
		t.Fatalf("expected Status=Succeeded, got %v", entry.Status)
	}
	if entry.ExitCode == nil {
		t.Fatal("expected ExitCode non-nil after Finish")
	}
	if *entry.ExitCode != 0 {
		t.Fatalf("expected *ExitCode=0, got %d", *entry.ExitCode)
	}
	if entry.EndedAt == nil {
		t.Fatal("expected EndedAt non-nil after Finish")
	}
}

func TestTaskStoreFinishNonZero(t *testing.T) {
	s := NewTaskStore()
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.Assign(id, testRunnerID("r"), RunnerHost{}, "/wt", nil, false)
	s.Finish(id, 7, nil)

	entry, ok := s.Get(id)
	if !ok {
		t.Fatal("Get returned ok=false")
	}
	if entry.Status != protocol.TaskStatus_Failed {
		t.Fatalf("expected Status=Failed, got %v", entry.Status)
	}
	if entry.ExitCode == nil {
		t.Fatal("expected ExitCode non-nil")
	}
	if *entry.ExitCode != 7 {
		t.Fatalf("expected *ExitCode=7, got %d", *entry.ExitCode)
	}
}

func TestTaskStoreCancel(t *testing.T) {
	s := NewTaskStore()
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")

	s.Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{})

	entry, ok := s.Get(id)
	if !ok {
		t.Fatal("Get after Cancel returned ok=false")
	}
	if entry.Status != protocol.TaskStatus_Cancelled {
		t.Fatalf("expected Status=Cancelled, got %v", entry.Status)
	}
	if entry.EndedAt == nil {
		t.Fatal("expected EndedAt non-nil after Cancel")
	}

	// Idempotent: second Cancel must not panic and status stays Cancelled.
	s.Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{})
	entry2, _ := s.Get(id)
	if entry2.Status != protocol.TaskStatus_Cancelled {
		t.Fatalf("expected Status=Cancelled after second Cancel, got %v", entry2.Status)
	}
}

// TestTaskStoreFinishAsymmetricIdempotency captures the intentional
// asymmetric idempotency of Finish: Cancelled IS overwritten (because
// Cancel is just a "SIGTERM in flight" marker — the runner's actual
// exit code is the real outcome), but Succeeded/Failed are NOT
// overwritten (those are final outcomes set by a prior Finish, and a
// duplicate or late-arriving Finish must not corrupt them).
func TestTaskStoreFinishAsymmetricIdempotency(t *testing.T) {
	t.Run("overwrites_Cancelled", func(t *testing.T) {
		s := NewTaskStore()
		id := s.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
		s.Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{})
		s.Finish(id, 0, nil)
		entry, _ := s.Get(id)
		if entry.Status != protocol.TaskStatus_Succeeded {
			t.Fatalf("Cancelled→Finish(0): want Succeeded, got %v", entry.Status)
		}
	})

	t.Run("noop_after_Succeeded", func(t *testing.T) {
		s := NewTaskStore()
		id := s.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
		s.Finish(id, 0, nil)
		// Late-arriving Finish with non-zero exit must NOT corrupt the real outcome.
		s.Finish(id, 1, []byte("late"))
		entry, _ := s.Get(id)
		if entry.Status != protocol.TaskStatus_Succeeded {
			t.Fatalf("Succeeded→Finish(1): want Succeeded, got %v", entry.Status)
		}
		if entry.ExitCode == nil || *entry.ExitCode != 0 {
			t.Fatalf("ExitCode should still be 0, got %v", entry.ExitCode)
		}
	})

	t.Run("noop_after_Failed", func(t *testing.T) {
		s := NewTaskStore()
		id := s.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
		s.Finish(id, 1, []byte("first"))
		s.Finish(id, 0, nil)
		entry, _ := s.Get(id)
		if entry.Status != protocol.TaskStatus_Failed {
			t.Fatalf("Failed→Finish(0): want Failed, got %v", entry.Status)
		}
	})
}

// TestTaskStoreTerminalClearsIsAttached verifies that transitioning to a
// terminal state clears IsAttached so `session ls` doesn't show stale
// attached=true on dead sessions.
func TestTaskStoreTerminalClearsIsAttached(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   func(*TaskStore, string)
	}{
		{"Finish_zero", func(s *TaskStore, id string) { s.Finish(id, 0, nil) }},
		{"Finish_nonzero", func(s *TaskStore, id string) { s.Finish(id, 1, nil) }},
		{"Cancel", func(s *TaskStore, id string) { s.Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{}) }},
		{"MarkFailed", func(s *TaskStore, id string) { s.MarkFailed(id, "x") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewTaskStore()
			id := s.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
			s.MarkAttached(id, true)
			tc.op(s, id)
			entry, _ := s.Get(id)
			if entry.IsAttached {
				t.Fatalf("IsAttached should be false after %s, got true", tc.name)
			}
		})
	}
}

// QueuedTasks is what Scheduler.Tick walks: every Queued task, whatever its
// repo, in creation order.
func TestTaskStoreQueuedTasksInCreationOrder(t *testing.T) {
	s := NewTaskStore()
	g := authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}
	a := s.Create("/x", "a", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, g, "")
	b := s.Create("/y", "b", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, g, "")
	c := s.Create("/x", "c", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, g, "")
	s.Assign(b, testRunnerID("r"), RunnerHost{}, "/wt", nil, false)

	got := s.QueuedTasks()
	if len(got) != 2 || got[0].ID != a || got[1].ID != c {
		ids := make([]string, len(got))
		for i, e := range got {
			ids[i] = e.ID
		}
		t.Fatalf("QueuedTasks = %v, want [%s %s]", ids, a, c)
	}
}

func TestTaskStoreListLimit(t *testing.T) {
	s := NewTaskStore()
	ids := make([]string, 5)
	for i := 0; i < 5; i++ {
		ids[i] = s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	}

	all := s.List(0)
	if len(all) != 5 {
		t.Fatalf("List(0) expected 5 entries, got %d", len(all))
	}
	// Verify insertion order.
	for i, e := range all {
		if e.ID != ids[i] {
			t.Fatalf("List(0)[%d]: expected id %q, got %q", i, ids[i], e.ID)
		}
	}

	recent := s.List(3)
	if len(recent) != 3 {
		t.Fatalf("List(3) expected 3 entries, got %d", len(recent))
	}
	// Most-recent 3 in insertion order = ids[2], ids[3], ids[4].
	expected := ids[2:]
	for i, e := range recent {
		if e.ID != expected[i] {
			t.Fatalf("List(3)[%d]: expected id %q, got %q", i, expected[i], e.ID)
		}
	}
}

// PruneByIDs must fire OnPrune for each removed task (so the server can publish
// a TaskPruned event and clients drop the row). PruneTerminal shares the same
// capture-then-fire-after-unlock code path.
func TestTaskStore_PruneByIDsFiresOnPrune(t *testing.T) {
	s := NewTaskStore()
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.MarkFailed(id, "done") // terminal, so prune removes it

	var pruned []string
	s.OnPrune = func(pid string) { pruned = append(pruned, pid) }

	removed, _, _ := s.PruneByIDs(nil, []string{id})
	if removed != 1 {
		t.Fatalf("removed=%d want 1", removed)
	}
	if len(pruned) != 1 || pruned[0] != id {
		t.Fatalf("OnPrune fired %v, want [%s]", pruned, id)
	}
	if _, ok := s.Get(id); ok {
		t.Fatal("task still present after prune")
	}
}

// An active (non-terminal) task skipped by PruneByIDs must NOT fire OnPrune.
func TestTaskStore_PruneSkipsActiveNoOnPrune(t *testing.T) {
	s := NewTaskStore()
	id := s.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	// left Queued (non-terminal)

	fired := false
	s.OnPrune = func(string) { fired = true }

	removed, skippedActive, _ := s.PruneByIDs(nil, []string{id})
	if removed != 0 || skippedActive != 1 {
		t.Fatalf("removed=%d skippedActive=%d want 0/1", removed, skippedActive)
	}
	if fired {
		t.Fatal("OnPrune must not fire for a skipped active task")
	}
}

func TestTaskStoreCancelRunning(t *testing.T) {
	s := NewTaskStore()
	id := s.Create("/r", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.Assign(id, testRunnerID("runner-x"), RunnerHost{}, "/wt", nil, false)
	// sanity: now Running
	if got, _ := s.Get(id); got.Status != protocol.TaskStatus_Running {
		t.Fatalf("expected Running, got %v", got.Status)
	}
	s.Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{})
	got, _ := s.Get(id)
	if got.Status != protocol.TaskStatus_Cancelled {
		t.Fatalf("expected Cancelled after cancelling a Running task, got %v", got.Status)
	}
	if got.EndedAt == nil {
		t.Fatalf("EndedAt should be set after Cancel")
	}
}

func TestTaskStoreSetWorktreeDir(t *testing.T) {
	s := NewTaskStore()
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")

	ok := s.SetWorktreeDir(id, "/new/wt")
	if !ok {
		t.Fatal("expected SetWorktreeDir to return true for existing task, got false")
	}

	entry, _ := s.Get(id)
	if entry.WorktreeDir != "/new/wt" {
		t.Fatalf("expected WorktreeDir=%q after SetWorktreeDir, got %q", "/new/wt", entry.WorktreeDir)
	}

	// Returns false for unknown task.
	if s.SetWorktreeDir("nonexistent", "/wt") {
		t.Fatal("expected SetWorktreeDir to return false for unknown task, got true")
	}
}

func TestTaskStoreReadIsSnapshot(t *testing.T) {
	s := NewTaskStore()
	id := s.Create("/original", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")

	got, ok := s.Get(id)
	if !ok {
		t.Fatal("expected Get ok=true")
	}

	// Mutate the returned value snapshot; the store must not be affected.
	got.RepoPath = "/poison"

	second, _ := s.Get(id)
	if second.RepoPath != "/original" {
		t.Fatalf("store was poisoned by mutating returned snapshot: got RepoPath=%q, want \"/original\"", second.RepoPath)
	}
}

func TestTaskStoreWALWriteAndReplay(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "events.log")
	wal, _ := OpenWAL(walPath)

	s := NewTaskStore()
	s.SetWAL(wal)
	id := s.Create("/r", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	before := time.Now()
	s.Assign(id, testRunnerID("runner-x"), RunnerHost{}, "/tmp/wt", nil, false)
	s.Finish(id, 0, []byte("done"))
	after := time.Now()
	wal.Close() //nolint:errcheck

	// Re-open and replay
	events, _, _ := ReadWAL(walPath)
	s2 := NewTaskStore()
	s2.ReplayEvents(events)
	got, ok := s2.Get(id)
	if !ok || got.Status != protocol.TaskStatus_Succeeded {
		t.Fatalf("replay: %+v ok=%v", got, ok)
	}
	if string(got.ErrorMsg) != "done" {
		t.Fatalf("DiffInfo lost: %q", got.ErrorMsg)
	}
	if got.StartedAt == nil {
		t.Fatal("StartedAt lost in replay")
	}
	if got.StartedAt.Before(before) || got.StartedAt.After(after) {
		t.Fatalf("StartedAt %v not in [%v, %v]", got.StartedAt, before, after)
	}
}

func TestTaskStoreOnCreateFires(t *testing.T) {
	s := NewTaskStore()
	var got []string
	s.OnCreate = func(id string) { got = append(got, id) }
	a := s.Create("/r", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	b := s.Create("/r", "q", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	if len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("got %v, expected [%s, %s]", got, a, b)
	}
}

func TestTaskStoreReplayMarksRunningAsFailed(t *testing.T) {
	s := NewTaskStore()
	events := []WALEvent{
		{Type: "task_created", TaskID: "abc", RepoPath: "/r", Prompt: "p", Ts: 100},
		{Type: "task_assigned", TaskID: "abc", RunnerID: "r1", WorktreeDir: "/wt", Ts: 200},
		// No task_finished — simulates server-restart while task was running
	}
	s.ReplayEvents(events)
	got, _ := s.Get("abc")
	if got.Status != protocol.TaskStatus_Failed {
		t.Fatalf("expected Failed, got %v", got.Status)
	}
	if string(got.ErrorMsg) != "server_restart" {
		t.Fatalf("expected ErrorMsg=server_restart, got %q", got.ErrorMsg)
	}
}

func TestTaskStorePruneTerminal(t *testing.T) {
	s := NewTaskStore()

	// 1: queued (still active — must NOT be pruned)
	idQueued := s.Create("/r", "still-queued", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")

	// 2: succeeded long ago (should be pruned)
	idOldSucc := s.Create("/r", "old-success", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.Assign(idOldSucc, testRunnerID("runner-x"), RunnerHost{}, "/wt-1", nil, false)
	s.Finish(idOldSucc, 0, nil)
	oldTime := time.Now().Add(-48 * time.Hour)
	got, _ := s.Get(idOldSucc)
	*s.tasks[got.ID].EndedAt = oldTime

	// 3: failed recently (must NOT be pruned)
	idRecentFail := s.Create("/r", "recent-fail", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.Assign(idRecentFail, testRunnerID("runner-x"), RunnerHost{}, "/wt-2", nil, false)
	s.Finish(idRecentFail, 7, nil)

	// 4: cancelled long ago (should be pruned)
	idOldCancel := s.Create("/r", "old-cancel", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.Cancel(idOldCancel, protocol.EndReason_Cancelled, protocol.TaskID{})
	*s.tasks[idOldCancel].EndedAt = oldTime

	cutoff := time.Now().Add(-24 * time.Hour)
	removed := s.PruneTerminal(nil, cutoff)
	if removed != 2 {
		t.Fatalf("removed=%d, want 2", removed)
	}
	if _, ok := s.Get(idOldSucc); ok {
		t.Errorf("old-succeeded task should be gone")
	}
	if _, ok := s.Get(idOldCancel); ok {
		t.Errorf("old-cancelled task should be gone")
	}
	if _, ok := s.Get(idQueued); !ok {
		t.Errorf("queued task should be retained")
	}
	if _, ok := s.Get(idRecentFail); !ok {
		t.Errorf("recent failed task should be retained")
	}
	if got := len(s.List(0)); got != 2 {
		t.Errorf("List(0) length=%d, want 2", got)
	}
}

func TestTaskStorePruneByIDs(t *testing.T) {
	s := NewTaskStore()

	// One running, one terminal, one we'll request that doesn't exist.
	idActive := s.Create("/r", "still-running", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.Assign(idActive, testRunnerID("runner-x"), RunnerHost{}, "/wt-1", nil, false)
	// Status stays Running

	idTerminal := s.Create("/r", "done", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.Assign(idTerminal, testRunnerID("runner-x"), RunnerHost{}, "/wt-2", nil, false)
	s.Finish(idTerminal, 0, nil)

	// Keepalive task that shouldn't be touched.
	idKeep := s.Create("/r", "untouched", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.Assign(idKeep, testRunnerID("runner-x"), RunnerHost{}, "/wt-3", nil, false)
	s.Finish(idKeep, 0, nil)

	missingID := "deadbeefdeadbeefdeadbeefdeadbeef"

	// Pass 1: the active task is refused and the missing id reported.
	removed, active, missing := s.PruneByIDs(nil, []string{idActive, idTerminal, missingID})
	if removed != 1 || active != 1 || missing != 1 {
		t.Fatalf("PruneByIDs: removed=%d active=%d missing=%d, want 1/1/1", removed, active, missing)
	}
	if _, ok := s.Get(idActive); !ok {
		t.Errorf("active task should be retained")
	}
	if _, ok := s.Get(idTerminal); ok {
		t.Errorf("terminal task should be pruned")
	}
	if _, ok := s.Get(idKeep); !ok {
		t.Errorf("unrelated task should be retained")
	}

	// Pass 2: forgetting a live task leaves its agent running with no record
	// the server could manage it by, so prune never does it; cancel first.
	removed, active, missing = s.PruneByIDs(nil, []string{idActive})
	if removed != 0 || active != 1 || missing != 0 {
		t.Fatalf("PruneByIDs(active): removed=%d active=%d missing=%d, want 0/1/0", removed, active, missing)
	}
	if _, ok := s.Get(idActive); !ok {
		t.Errorf("a live task was pruned")
	}

	// Pass 3: cancelled, it is terminal and prunes like any other.
	s.Cancel(idActive, protocol.EndReason_Cancelled, protocol.TaskID{})
	removed, active, missing = s.PruneByIDs(nil, []string{idActive})
	if removed != 1 || active != 0 || missing != 0 {
		t.Fatalf("PruneByIDs(cancelled): removed=%d active=%d missing=%d, want 1/0/0", removed, active, missing)
	}
	if got := len(s.List(0)); got != 1 {
		t.Errorf("List(0) length=%d, want 1 (only %s remains)", got, idKeep)
	}
}

func TestReplayHandlesPruned(t *testing.T) {
	s := NewTaskStore()
	exit := int32(0)
	events := []WALEvent{
		{Type: "task_created", TaskID: "abc", RepoPath: "/r", Prompt: "p", Ts: 100},
		{Type: "task_finished", TaskID: "abc", ExitCode: &exit, Ts: 200},
		{Type: "task_pruned", TaskID: "abc", Ts: 300},
		{Type: "task_created", TaskID: "xyz", RepoPath: "/r", Prompt: "q", Ts: 400},
	}
	s.ReplayEvents(events)
	if _, ok := s.Get("abc"); ok {
		t.Errorf("pruned task abc should not survive replay")
	}
	if _, ok := s.Get("xyz"); !ok {
		t.Errorf("xyz should survive replay")
	}
	if got := len(s.List(0)); got != 1 {
		t.Errorf("List(0) length=%d, want 1", got)
	}
}

// mustHostname is a test helper that builds a protocol.Hostname from a plain string.
func mustHostname(t *testing.T, s string) protocol.Hostname {
	t.Helper()
	var h protocol.Hostname
	if !h.SetName([]byte(s)) {
		t.Fatalf("SetName(%q) failed", s)
	}
	return h
}

func TestTaskStoreAddCarriesSelectorAndBoundRunner(t *testing.T) {
	ts := NewTaskStore()
	sel := protocol.RunnerSelector{Kind: protocol.RunnerSelectorKind_ByHostname}
	sel.SetHostname(mustHostname(t, "host1"))
	taskID := ts.Create("/x/repo", "hello", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified),
		protocol.TaskID{}, "runner-A", sel, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
		"")

	got, ok := ts.Get(taskID)
	if !ok {
		t.Fatal("Get failed")
	}
	if got.BoundRunnerID != "runner-A" {
		t.Fatalf("BoundRunnerID=%q want runner-A", got.BoundRunnerID)
	}
	if got.Selector.Kind != protocol.RunnerSelectorKind_ByHostname {
		t.Fatalf("Selector.Kind=%v want ByHostname", got.Selector.Kind)
	}
}

func TestTaskStoreMarkFailedTransitions(t *testing.T) {
	ts := NewTaskStore()
	id := ts.Create("/x", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
		"")

	ts.Assign(id, testRunnerID("runner-x"), RunnerHost{}, "/wt", nil, false)
	ts.MarkFailed(id, "runner_disconnected")
	got, _ := ts.Get(id)
	if got.Status != protocol.TaskStatus_Failed {
		t.Fatalf("status=%v want Failed", got.Status)
	}
	if string(got.ErrorMsg) != "runner_disconnected" {
		t.Fatalf("DiffInfo=%q want runner_disconnected", string(got.ErrorMsg))
	}
}

func TestTaskStoreMarkFailedIdempotentOnTerminal(t *testing.T) {
	ts := NewTaskStore()
	id := ts.Create("/x", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
		"")

	ts.Finish(id, 0, nil) // already terminal (Succeeded)
	ts.MarkFailed(id, "runner_disconnected")
	got, _ := ts.Get(id)
	if got.Status != protocol.TaskStatus_Succeeded {
		t.Fatalf("MarkFailed should be no-op on terminal state, got %v", got.Status)
	}
}

// createSessionTask is a helper that creates an interactive task and assigns
// it to a runner (transitioning it to Running).
func createSessionTask(ts *TaskStore) string {
	id := ts.Create("/repo", "detach-test", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Unspecified),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
		"")

	ts.Assign(id, testRunnerID("runner-det"), RunnerHost{}, "/wt/det", nil, false)
	return id
}

func TestTaskStore_DetachedTransitions(t *testing.T) {
	t.Run("Running_to_Detached", func(t *testing.T) {
		ts := NewTaskStore()
		id := createSessionTask(ts)

		if err := ts.SetDetached(id); err != nil {
			t.Fatalf("SetDetached: %v", err)
		}
		info, ok := ts.Get(id)
		if !ok {
			t.Fatal("Get returned ok=false after SetDetached")
		}
		if info.Status != protocol.TaskStatus_Detached {
			t.Fatalf("expected Detached, got %v", info.Status)
		}
		if info.DetachedAt == 0 {
			t.Fatal("DetachedAt should be set after SetDetached")
		}
		if info.IsAttached {
			t.Fatal("IsAttached should be false after SetDetached")
		}
	})

	t.Run("SetDetached_requires_Running", func(t *testing.T) {
		ts := NewTaskStore()
		id := ts.Create("/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Unspecified),
			protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
			"")

		// Task is Queued, not Running — must fail.
		if err := ts.SetDetached(id); err == nil {
			t.Fatal("SetDetached on Queued task should return error, got nil")
		}
	})

	t.Run("SetDetached_unknown_task", func(t *testing.T) {
		ts := NewTaskStore()
		if err := ts.SetDetached("nonexistent"); err == nil {
			t.Fatal("SetDetached on unknown task should return error, got nil")
		}
	})

	t.Run("Detached_to_Running_via_Assign", func(t *testing.T) {
		ts := NewTaskStore()
		id := createSessionTask(ts)
		ts.SetDetached(id) //nolint:errcheck

		// Re-attach: Assign from Detached state.
		ts.Assign(id, testRunnerID("runner-det"), RunnerHost{}, "/wt/det", nil, false)
		info, ok := ts.Get(id)
		if !ok {
			t.Fatal("Get returned ok=false")
		}
		if info.Status != protocol.TaskStatus_Running {
			t.Fatalf("expected Running after re-attach, got %v", info.Status)
		}
		if info.DetachedAt != 0 {
			t.Fatalf("DetachedAt should be cleared on re-attach, got %d", info.DetachedAt)
		}
		if !info.IsAttached {
			t.Fatal("IsAttached should be true after re-attach via Assign")
		}
	})

	t.Run("MarkAttached_Detached_to_Running", func(t *testing.T) {
		ts := NewTaskStore()
		id := createSessionTask(ts)
		ts.SetDetached(id) //nolint:errcheck

		// MarkAttached on a Detached task transitions it to Running.
		if !ts.MarkAttached(id, true) {
			t.Fatal("MarkAttached returned false for existing task")
		}
		info, _ := ts.Get(id)
		if info.Status != protocol.TaskStatus_Running {
			t.Fatalf("expected Running after MarkAttached, got %v", info.Status)
		}
		if info.DetachedAt != 0 {
			t.Fatalf("DetachedAt should be cleared, got %d", info.DetachedAt)
		}
	})

	t.Run("Detached_to_Cancelled", func(t *testing.T) {
		ts := NewTaskStore()
		id := createSessionTask(ts)
		ts.SetDetached(id) //nolint:errcheck

		ts.Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{})
		info, _ := ts.Get(id)
		if info.Status != protocol.TaskStatus_Cancelled {
			t.Fatalf("expected Cancelled, got %v", info.Status)
		}
		if info.EndedAt == nil {
			t.Fatal("EndedAt should be set after Cancel")
		}
	})

	t.Run("Detached_to_Succeeded", func(t *testing.T) {
		ts := NewTaskStore()
		id := createSessionTask(ts)
		ts.SetDetached(id) //nolint:errcheck

		ts.Finish(id, 0, nil)
		info, _ := ts.Get(id)
		if info.Status != protocol.TaskStatus_Succeeded {
			t.Fatalf("expected Succeeded, got %v", info.Status)
		}
	})

	t.Run("Detached_to_Failed_via_Finish", func(t *testing.T) {
		ts := NewTaskStore()
		id := createSessionTask(ts)
		ts.SetDetached(id) //nolint:errcheck

		ts.Finish(id, 1, []byte("timeout"))
		info, _ := ts.Get(id)
		if info.Status != protocol.TaskStatus_Failed {
			t.Fatalf("expected Failed, got %v", info.Status)
		}
	})

	t.Run("Detached_to_Failed_via_MarkFailed", func(t *testing.T) {
		ts := NewTaskStore()
		id := createSessionTask(ts)
		ts.SetDetached(id) //nolint:errcheck

		ts.MarkFailed(id, "runner_unreachable")
		info, _ := ts.Get(id)
		if info.Status != protocol.TaskStatus_Failed {
			t.Fatalf("expected Failed, got %v", info.Status)
		}
		if string(info.ErrorMsg) != "runner_unreachable" {
			t.Fatalf("ErrorMsg=%q want runner_unreachable", string(info.ErrorMsg))
		}
	})
}

func TestTaskStore_SetRingBufferBytes(t *testing.T) {
	ts := NewTaskStore()
	id := ts.Create("/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Unspecified),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
		"")

	if !ts.SetRingBufferBytes(id, 4096) {
		t.Fatal("SetRingBufferBytes returned false for existing task")
	}
	got, _ := ts.Get(id)
	if got.RingBufferBytes != 4096 {
		t.Fatalf("RingBufferBytes=%d want 4096", got.RingBufferBytes)
	}

	if ts.SetRingBufferBytes("nope", 100) {
		t.Fatal("SetRingBufferBytes should return false for unknown task")
	}
}

func TestTaskStore_MarkAttached(t *testing.T) {
	ts := NewTaskStore()
	id := createSessionTask(ts)

	// Default: not attached (task just assigned, no explicit mark).
	got, _ := ts.Get(id)
	if got.IsAttached {
		t.Fatal("IsAttached should be false by default")
	}

	// Mark attached.
	if !ts.MarkAttached(id, true) {
		t.Fatal("MarkAttached returned false")
	}
	got, _ = ts.Get(id)
	if !got.IsAttached {
		t.Fatal("IsAttached should be true after MarkAttached(true)")
	}
	// Status must remain Running (was already Running, not Detached).
	if got.Status != protocol.TaskStatus_Running {
		t.Fatalf("status should stay Running, got %v", got.Status)
	}

	// Mark detached via MarkAttached (does NOT change status from Running).
	if !ts.MarkAttached(id, false) {
		t.Fatal("MarkAttached(false) returned false")
	}
	got, _ = ts.Get(id)
	if got.IsAttached {
		t.Fatal("IsAttached should be false after MarkAttached(false)")
	}
	// Status stays Running — MarkAttached(false) does not transition to Detached;
	// use SetDetached for that.
	if got.Status != protocol.TaskStatus_Running {
		t.Fatalf("status should still be Running after MarkAttached(false), got %v", got.Status)
	}

	// Unknown task.
	if ts.MarkAttached("nope", true) {
		t.Fatal("MarkAttached should return false for unknown task")
	}
}

func TestResumeRecordsResumedByKind(t *testing.T) {
	s := NewTaskStore()
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "runner1", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.Assign(id, testRunnerID("runner1"), RunnerHost{}, "/wt", nil, false)
	s.Finish(id, 0, nil)
	if _, err := s.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "p2", nil, protocol.RunnerSelector{}, "runner1", protocol.CallerOf(protocol.CallerKind_Agent), GrantUpdate{Caps: false, Scope: false, To: authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got, _ := s.Get(id)
	if got.Origin != protocol.OperatorOn(protocol.ClientSurface_Cli) {
		t.Fatalf("origin should stay cli, got %v", got.Origin)
	}
	if got.ResumedBy.Kind != protocol.CallerKind_Agent {
		t.Fatalf("resumed_by should be agent, got %v", got.ResumedBy)
	}
}

// TestWALReplayRestoresAttribution verifies that CreatorTaskID and
// ResumedBy survive a full WAL persist → ReadWAL → ReplayEvents
// round-trip. CreatorTaskID must be non-zero and unchanged after a
// resume; ResumedBy must reflect the most recent resumer.
func TestWALReplayRestoresAttribution(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "attr.log")
	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}

	// Build a non-zero creator task ID.
	var creatorID protocol.TaskID
	creatorID.Id[0] = 0xCA
	creatorID.Id[1] = 0xFE

	s := NewTaskStore()
	s.SetWAL(wal)

	// Create a task with kind=agent and a non-zero creator task id.
	id := s.Create("/repo", "agent-prompt",
		protocol.TaskKind_Oneshot,
		protocol.CallerOf(protocol.CallerKind_Agent),
		creatorID,
		"",
		protocol.RunnerSelector{},
		nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},

		"")

	// Finish it (terminal state is required before Resume).
	s.Assign(id, testRunnerID("runner-x"), RunnerHost{}, "/wt/x", nil, false)
	s.Finish(id, 0, nil)

	// Resume with the operator on the TUI as the resumer.
	if _, err := s.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "agent-prompt-v2", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Tui), GrantUpdate{Caps: false, Scope: false, To: authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
		t.Fatalf("Resume: %v", err)
	}

	wal.Close() //nolint:errcheck

	// Read and replay into a fresh store.
	events, _, readErr := ReadWAL(walPath)
	if readErr != nil {
		t.Fatalf("ReadWAL: %v", readErr)
	}

	s2 := NewTaskStore()
	s2.ReplayEvents(events)

	got, ok := s2.Get(id)
	if !ok {
		t.Fatalf("task %q not found after replay", id)
	}

	// CreatorTaskID must be non-zero and match the original.
	if got.CreatorTaskID.Id == ([16]byte{}) {
		t.Fatal("CreatorTaskID is zero after WAL replay — not persisted or not restored")
	}
	if got.CreatorTaskID.Id != creatorID.Id {
		t.Fatalf("CreatorTaskID mismatch: got %x, want %x", got.CreatorTaskID.Id, creatorID.Id)
	}

	// ResumedBy must reflect the resumer set during Resume.
	if got.ResumedBy != protocol.OperatorOn(protocol.ClientSurface_Tui) {
		t.Fatalf("ResumedBy=%v after replay, want Tui", got.ResumedBy)
	}
}

func TestCreateRecordsCreatorTaskID(t *testing.T) {
	s := NewTaskStore()
	var creator protocol.TaskID
	creator.Id = [16]byte{0xAA, 0xBB}
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), creator, "runner1", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	got, _ := s.Get(id)
	if got.CreatorTaskID.Id != creator.Id {
		t.Fatalf("creator = %x, want %x", got.CreatorTaskID.Id, creator.Id)
	}
	var zero protocol.TaskID
	id2 := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), zero, "runner1", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	got2, _ := s.Get(id2)
	if got2.CreatorTaskID.Id != ([16]byte{}) {
		t.Fatalf("operator creator should be zero, got %x", got2.CreatorTaskID.Id)
	}
	s.Assign(id, testRunnerID("runner1"), RunnerHost{}, "/wt", nil, false)
	s.Finish(id, 0, nil)
	if _, err := s.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "p2", nil, protocol.RunnerSelector{}, "runner1", protocol.CallerOf(protocol.CallerKind_Agent), GrantUpdate{Caps: false, Scope: false, To: authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got3, _ := s.Get(id)
	if got3.CreatorTaskID.Id != creator.Id {
		t.Fatalf("resume changed creator: %x", got3.CreatorTaskID.Id)
	}
}

func TestCapabilitiesPersistAndReplay(t *testing.T) {
	caps := protocol.Capability_Spawn | protocol.Capability_FileRead
	ev := WALEvent{Type: "task_created", TaskID: "abc", Capabilities: uint64(caps)}
	b, err := ev.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var got WALEvent
	if err := got.UnmarshalJSON(b); err != nil {
		t.Fatal(err)
	}
	if protocol.Capability(got.Capabilities) != caps {
		t.Fatalf("caps round-trip = %#x, want %#x", got.Capabilities, caps)
	}
}

// TestTaskCapsChangedWALRoundTrip verifies that task_caps_changed WAL events
// round-trip the Capabilities field correctly, including the zero value (override-to-None).
func TestTaskCapsChangedWALRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		caps protocol.Capability
	}{
		{"nonzero", protocol.Capability_FileRead | protocol.Capability_Spawn},
		{"zero_override_to_none", protocol.Capability_None},
		{"all", protocol.Capability_All},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := WALEvent{Type: "task_caps_changed", TaskID: "deadbeef", Capabilities: uint64(tc.caps)}
			b, err := ev.MarshalJSON()
			if err != nil {
				t.Fatalf("MarshalJSON: %v", err)
			}
			var got WALEvent
			if err := got.UnmarshalJSON(b); err != nil {
				t.Fatalf("UnmarshalJSON: %v", err)
			}
			if got.Type != "task_caps_changed" {
				t.Fatalf("Type = %q, want task_caps_changed", got.Type)
			}
			if protocol.Capability(got.Capabilities) != tc.caps {
				t.Fatalf("Capabilities = %#x, want %#x", got.Capabilities, tc.caps)
			}
		})
	}
}

// TestTaskCapsChangedReplayEvents verifies that ReplayEvents applies a
// task_caps_changed event to the in-memory task entry.
func TestTaskCapsChangedReplayEvents(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "caps_changed.log")
	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}

	s := NewTaskStore()
	s.SetWAL(wal)

	// Create a task with initial caps.
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: authority.Scope{}},
		"")

	s.Assign(id, testRunnerID("runner-x"), RunnerHost{}, "/wt/x", nil, false)
	s.Finish(id, 0, nil)

	// Resume with caps override to FileRead (override-to-None is also tested below).
	newCaps := protocol.Capability_FileRead
	if _, err := s.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "p2", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli), GrantUpdate{Caps: true, Scope: false, To: authority.Grant{Caps: newCaps, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
		t.Fatalf("Resume: %v", err)
	}

	wal.Close() //nolint:errcheck

	events, _, readErr := ReadWAL(walPath)
	if readErr != nil {
		t.Fatalf("ReadWAL: %v", readErr)
	}

	// Verify that a task_caps_changed event was written.
	var found bool
	for _, ev := range events {
		if ev.Type == "task_caps_changed" && ev.TaskID == id {
			found = true
			if protocol.Capability(ev.Capabilities) != newCaps {
				t.Fatalf("WAL event caps = %#x, want %#x", ev.Capabilities, newCaps)
			}
		}
	}
	if !found {
		t.Fatal("task_caps_changed WAL event not written")
	}

	// Replay into a fresh store and verify caps.
	s2 := NewTaskStore()
	s2.ReplayEvents(events)
	got, ok := s2.Get(id)
	if !ok {
		t.Fatalf("task %q not found after replay", id)
	}
	if got.Capabilities != newCaps {
		t.Fatalf("caps after replay = %#x, want %#x", got.Capabilities, newCaps)
	}

	// Now test override-to-None (Capabilities=0): write a task_caps_changed event directly.
	s3 := NewTaskStore()
	var zeroCreator protocol.TaskID
	id3 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa0" // 32 hex chars
	s3.mu.Lock()
	s3.tasks[id3] = &TaskEntry{ID: id3, RepoPath: "/r", Capabilities: protocol.Capability_Spawn}
	s3.order = append(s3.order, id3)
	s3.mu.Unlock()
	_ = zeroCreator
	zeroEv := []WALEvent{{Type: "task_caps_changed", TaskID: id3, Capabilities: uint64(protocol.Capability_None)}}
	s3.ReplayEvents(zeroEv)
	got3, _ := s3.Get(id3)
	if got3.Capabilities != protocol.Capability_None {
		t.Fatalf("override-to-None replay: caps = %#x, want None", got3.Capabilities)
	}
}

// TestResumeSwitchesKindAndReplays verifies spec §4c: mode (Kind) and
// AgentProfile are per-open, latest-recorded attributes, not
// creation-immutable. A task created Interactive and resumed with
// newKind=Oneshot + a different agentProfile must reflect BOTH the new Kind
// and the new profile immediately after Resume, and both must survive a
// WAL persist → ReadWAL → ReplayEvents round-trip (mirrors the
// OpenWAL/SetWAL/ReadWAL/ReplayEvents pattern used by
// TestWALReplayRestoresAttribution above).
func TestResumeSwitchesKindAndReplays(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "kind_switch.log")
	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}

	s := NewTaskStore()
	s.SetWAL(wal)

	id := s.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Tui),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
		"claude")

	s.Assign(id, testRunnerID("runner-x"), RunnerHost{}, "/wt/x", nil, false)
	s.Finish(id, 0, nil)

	if _, err := s.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "prompt", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli), GrantUpdate{Caps: false, Scope: false, To: authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "codex", protocol.TaskID{}, false, RunSpec{}); err != nil {
		t.Fatalf("Resume: %v", err)
	}

	got, ok := s.Get(id)
	if !ok {
		t.Fatalf("task %q not found after resume", id)
	}
	if got.Kind != protocol.TaskKind_Oneshot {
		t.Fatalf("Kind after resume = %v, want Oneshot", got.Kind)
	}
	if got.AgentProfile != "codex" {
		t.Fatalf("AgentProfile after resume = %q, want codex", got.AgentProfile)
	}

	wal.Close() //nolint:errcheck

	events, _, readErr := ReadWAL(walPath)
	if readErr != nil {
		t.Fatalf("ReadWAL: %v", readErr)
	}

	s2 := NewTaskStore()
	s2.ReplayEvents(events)

	got2, ok := s2.Get(id)
	if !ok {
		t.Fatalf("task %q not found after replay", id)
	}
	if got2.Kind != protocol.TaskKind_Oneshot {
		t.Fatalf("Kind after replay = %v, want Oneshot", got2.Kind)
	}
	if got2.AgentProfile != "codex" {
		t.Fatalf("AgentProfile after replay = %q, want codex", got2.AgentProfile)
	}
}

// --- task reparenting (set_parent) ---

// reparentCreate creates a minimal task under the given creator and returns
// its store key plus the same id decoded as a wire TaskID.
func reparentCreate(t *testing.T, s *TaskStore, creator protocol.TaskID) (string, protocol.TaskID) {
	t.Helper()
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
		creator, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
		"")

	return id, taskIDFromHex(id)
}

func TestSetParentRepoints(t *testing.T) {
	s := NewTaskStore()
	a, aID := reparentCreate(t, s, protocol.TaskID{})
	b, _ := reparentCreate(t, s, aID)

	// detach
	got, err := s.SetParent(gate.TestPermit[gate.Reparent]("", 0), b, protocol.TaskID{}, protocol.TaskID{})
	if err != nil || got.CreatorTaskID.Id != ([16]byte{}) {
		t.Fatalf("detach: err=%v creator=%x", err, got.CreatorTaskID.Id)
	}
	// re-point a under b
	got, err = s.SetParent(gate.TestPermit[gate.Reparent]("", 0), a, taskIDFromHex(b), protocol.TaskID{})
	if err != nil || got.CreatorTaskID != taskIDFromHex(b) {
		t.Fatalf("repoint: err=%v creator=%x", err, got.CreatorTaskID.Id)
	}
	if _, err := s.SetParent(gate.TestPermit[gate.Reparent]("", 0), "00000000000000000000000000000000", protocol.TaskID{}, protocol.TaskID{}); err == nil {
		t.Fatal("missing task should return ok=false")
	}
}

func TestSwapWithParent(t *testing.T) {
	s := NewTaskStore()
	p, pID := reparentCreate(t, s, protocol.TaskID{})
	a, aID := reparentCreate(t, s, pID)
	b, bID := reparentCreate(t, s, aID)
	c, _ := reparentCreate(t, s, aID) // sibling stays under a

	target, former, err := s.SwapWithParent(gate.TestPermit[gate.Reparent]("", 0), b, protocol.TaskID{})
	if err != nil {
		t.Fatal(err)
	}
	if target.CreatorTaskID != pID {
		t.Fatalf("b's parent = %x, want p", target.CreatorTaskID.Id)
	}
	if former.CreatorTaskID != bID {
		t.Fatalf("a's parent = %x, want b", former.CreatorTaskID.Id)
	}
	sib, _ := s.Get(c)
	if sib.CreatorTaskID != aID {
		t.Fatal("sibling c moved; must stay under a")
	}
	// error paths
	if _, _, err := s.SwapWithParent(gate.TestPermit[gate.Reparent]("", 0), p, protocol.TaskID{}); err != ErrSwapNoParent {
		t.Fatalf("root swap: %v", err)
	}
	if _, _, err := s.SwapWithParent(gate.TestPermit[gate.Reparent]("", 0), "00000000000000000000000000000000", protocol.TaskID{}); err != ErrSwapNotFound {
		t.Fatalf("missing: %v", err)
	}
	// dangling parent link: point c at a pruned id, then swap
	var ghost protocol.TaskID
	ghost.Id[15] = 0xEE
	if _, err := s.SetParent(gate.TestPermit[gate.Reparent]("", 0), c, ghost, protocol.TaskID{}); err != nil {
		t.Fatal("SetParent to dangling id must succeed at the store layer")
	}
	if _, _, err := s.SwapWithParent(gate.TestPermit[gate.Reparent]("", 0), c, protocol.TaskID{}); err != ErrSwapParentMissing {
		t.Fatalf("dangling parent swap: %v", err)
	}
	_ = a
}

func TestWALReplayRestoresParentChange(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "parent.log")
	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	s := NewTaskStore()
	s.SetWAL(wal)

	_, pID := reparentCreate(t, s, protocol.TaskID{})
	a, aID := reparentCreate(t, s, pID)
	b, _ := reparentCreate(t, s, aID)
	d, _ := reparentCreate(t, s, aID)

	// swap b with a, then detach d.
	if _, _, err := s.SwapWithParent(gate.TestPermit[gate.Reparent]("", 0), b, protocol.TaskID{}); err != nil {
		t.Fatalf("SwapWithParent: %v", err)
	}
	if _, err := s.SetParent(gate.TestPermit[gate.Reparent]("", 0), d, protocol.TaskID{}, protocol.TaskID{}); err != nil {
		t.Fatal("SetParent detach failed")
	}
	wal.Close() //nolint:errcheck

	events, _, readErr := ReadWAL(walPath)
	if readErr != nil {
		t.Fatalf("ReadWAL: %v", readErr)
	}
	s2 := NewTaskStore()
	s2.ReplayEvents(events)

	gotB, _ := s2.Get(b)
	if gotB.CreatorTaskID != pID {
		t.Fatalf("b after replay: %x, want p", gotB.CreatorTaskID.Id)
	}
	gotA, _ := s2.Get(a)
	if gotA.CreatorTaskID != taskIDFromHex(b) {
		t.Fatalf("a after replay: %x, want b", gotA.CreatorTaskID.Id)
	}
	gotD, _ := s2.Get(d)
	if gotD.CreatorTaskID.Id != ([16]byte{}) {
		t.Fatalf("d after replay: %x, want zero (detached via ABSENT creator_task_id key)", gotD.CreatorTaskID.Id)
	}
}

// The exec place a runner reported for a run survives a WAL round trip (a
// deliberate restart re-adopts the run and the runner does not report again),
// a task recorded before the field replays unknown, and a resume resets it:
// the next run's runner reports its own (exec-place spec P10).
func TestTaskStoreExecRunPlaceReplayAndResume(t *testing.T) {
	walPath := filepath.Join(t.TempDir(), "place.log")
	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	s := NewTaskStore()
	s.SetWAL(wal)
	id := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	legacy := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	s.Assign(id, testRunnerID("runner1"), RunnerHost{}, "/wt", nil, false)
	if !s.SetExecRunPlace(id, protocol.ExecRunPlace_Sandbox) {
		t.Fatal("SetExecRunPlace on a known task failed")
	}
	if s.SetExecRunPlace("00000000000000000000000000000000", protocol.ExecRunPlace_Host) {
		t.Fatal("SetExecRunPlace on an unknown task succeeded")
	}
	// A value the store does not keep — one a later runner knows, or
	// withheld, which only the server says — is kept as unknown, from a
	// report and from a replayed event alike; host is the control.
	odd := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	for _, p := range []protocol.ExecRunPlace{protocol.ExecRunPlace_Withheld, protocol.ExecRunPlace(200)} {
		s.SetExecRunPlace(odd, protocol.ExecRunPlace_Host)
		s.SetExecRunPlace(odd, p)
		if e, _ := s.Get(odd); e.ExecRunPlace != protocol.ExecRunPlace_Unknown {
			t.Fatalf("a report of %d is kept as %v, want unknown", p, e.ExecRunPlace)
		}
	}
	raw := s.Create("/repo", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()}, "")
	if err := wal.Write(WALEvent{Type: "task_exec_place", TaskID: raw, ExecRunPlace: 200, Ts: time.Now().UnixNano()}); err != nil {
		t.Fatalf("wal.Write: %v", err)
	}
	replay := func() *TaskStore {
		t.Helper()
		events, _, err := ReadWAL(walPath)
		if err != nil {
			t.Fatalf("ReadWAL: %v", err)
		}
		s2 := NewTaskStore()
		s2.ReplayEvents(events)
		return s2
	}
	place := func(st *TaskStore, id string) protocol.ExecRunPlace {
		t.Helper()
		e, ok := st.Get(id)
		if !ok {
			t.Fatalf("task %q not found", id)
		}
		return e.ExecRunPlace
	}
	if got := place(replay(), id); got != protocol.ExecRunPlace_Sandbox {
		t.Fatalf("replayed place %v, want sandbox", got)
	}
	if got := place(replay(), raw); got != protocol.ExecRunPlace_Unknown {
		t.Fatalf("a stored value this build does not know replays %v, want unknown", got)
	}
	if got := place(replay(), legacy); got != protocol.ExecRunPlace_Unknown {
		t.Fatalf("a task with no report replays %v, want unknown", got)
	}

	s.Finish(id, 0, nil)
	if got := place(s, id); got != protocol.ExecRunPlace_Sandbox {
		t.Fatalf("an ended task's place %v, want it kept (sandbox)", got)
	}
	if _, err := s.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "p2", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli), GrantUpdate{To: authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := place(s, id); got != protocol.ExecRunPlace_Unknown {
		t.Fatalf("a resumed task's place %v, want unknown until its new run reports", got)
	}
	if err := wal.Close(); err != nil {
		t.Fatalf("wal.Close: %v", err)
	}
	if got := place(replay(), id); got != protocol.ExecRunPlace_Unknown {
		t.Fatalf("a resumed task replays %v, want unknown", got)
	}
}
