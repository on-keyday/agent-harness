package server

import (
	"context"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// TestOnRemoveMarks verifies that removing a runner from the registry marks all
// tasks in its ActiveTasks snapshot as Failed with reason "runner_disconnected",
// using MarkFailed (idempotent on already-terminal tasks).
func TestOnRemoveMarks_ActiveTasksMarkedFailed(t *testing.T) {
	reg := NewRegistry()
	tasks := NewTaskStore()

	fc := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:8539-30")}
	runnerID := fc.id

	// Create two tasks and manually set them to Running (simulating dispatch).
	taskA := tasks.Create("/repo", "a", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}}, "")
	taskB := tasks.Create("/repo", "b", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}}, "")
	tasks.Assign(taskA, testRunnerID(runnerID.String()), RunnerHost{}, "", nil, false)
	tasks.Assign(taskB, testRunnerID(runnerID.String()), RunnerHost{}, "", nil, false)

	// Register runner with both tasks active.
	reg.Add(&RunnerEntry{
		ID:               runnerID,
		Identity:         testRunnerID(runnerID.String()),
		Hostname:         "host",
		AllowedRoots:     []string{"/repo"},
		MaxTasks:         2,
		ActiveTasks:      map[string]struct{}{taskA: {}, taskB: {}},
		ConnectedAt:      time.Unix(1, 0),
		LastTaskActivity: time.Unix(1, 0),
		Conn:             fc,
	})

	offlineEvents := 0
	// Wire OnRemove as server.go should: mark tasks failed, then publish event.
	reg.OnRemove = func(id objproto.ConnectionID, snap RunnerEntry) {
		for taskID := range snap.ActiveTasks {
			tasks.MarkFailed(taskID, "runner_disconnected")
		}
		offlineEvents++
	}

	// Trigger removal.
	reg.Remove(runnerID)

	if offlineEvents != 1 {
		t.Errorf("expected OnRemove called once, got %d", offlineEvents)
	}

	// Both tasks must be Failed with reason "runner_disconnected".
	for _, taskID := range []string{taskA, taskB} {
		te, ok := tasks.Get(taskID)
		if !ok {
			t.Fatalf("task %q not found after runner removal", taskID)
		}
		if te.Status != protocol.TaskStatus_Failed {
			t.Errorf("task %q: expected Failed status, got %v", taskID, te.Status)
		}
		if string(te.ErrorMsg) != "runner_disconnected" {
			t.Errorf("task %q: expected reason 'runner_disconnected', got %q", taskID, te.ErrorMsg)
		}
	}
}

// TestOnRemoveMarks_AlreadyTerminalIsIdempotent verifies that MarkFailed is
// idempotent: tasks already in a terminal state (Succeeded/Failed/Cancelled)
// are not overwritten.
func TestOnRemoveMarks_AlreadyTerminalIsIdempotent(t *testing.T) {
	reg := NewRegistry()
	tasks := NewTaskStore()

	fc := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:8539-31")}
	runnerID := fc.id

	// Create a task and manually mark it Succeeded (terminal).
	taskID := tasks.Create("/repo", "c", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Unspecified), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}}, "")
	tasks.Assign(taskID, testRunnerID(runnerID.String()), RunnerHost{}, "", nil, false)
	tasks.Finish(taskID, 0, nil) // exit 0 → Succeeded

	// Register runner with the already-finished task still in ActiveTasks
	// (race condition snapshot).
	reg.Add(&RunnerEntry{
		ID:               runnerID,
		Identity:         testRunnerID(runnerID.String()),
		Hostname:         "host",
		AllowedRoots:     []string{"/repo"},
		MaxTasks:         1,
		ActiveTasks:      map[string]struct{}{taskID: {}},
		ConnectedAt:      time.Unix(1, 0),
		LastTaskActivity: time.Unix(1, 0),
		Conn:             fc,
	})

	reg.OnRemove = func(id objproto.ConnectionID, snap RunnerEntry) {
		for tid := range snap.ActiveTasks {
			tasks.MarkFailed(tid, "runner_disconnected")
		}
	}

	reg.Remove(runnerID)

	// Task must remain Succeeded (MarkFailed is idempotent on terminal tasks).
	te, _ := tasks.Get(taskID)
	if te.Status != protocol.TaskStatus_Succeeded {
		t.Errorf("expected task to remain Succeeded (terminal), got %v", te.Status)
	}
}

// TestOnRemoveMarks_EmptyActiveTasks verifies that removal of a runner with no
// active tasks is a no-op for the task store.
func TestOnRemoveMarks_EmptyActiveTasks(t *testing.T) {
	reg := NewRegistry()
	tasks := NewTaskStore()

	fc := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:8539-32")}
	runnerID := fc.id

	reg.Add(&RunnerEntry{
		ID:               runnerID,
		Identity:         testRunnerID(runnerID.String()),
		Hostname:         "host",
		AllowedRoots:     []string{"/repo"},
		MaxTasks:         1,
		ActiveTasks:      map[string]struct{}{}, // no active tasks
		ConnectedAt:      time.Unix(1, 0),
		LastTaskActivity: time.Unix(1, 0),
		Conn:             fc,
	})

	markFailedCalled := 0
	reg.OnRemove = func(id objproto.ConnectionID, snap RunnerEntry) {
		for tid := range snap.ActiveTasks {
			tasks.MarkFailed(tid, "runner_disconnected")
			markFailedCalled++
		}
	}

	reg.Remove(runnerID)

	if markFailedCalled != 0 {
		t.Errorf("expected MarkFailed not called for empty ActiveTasks, got %d calls", markFailedCalled)
	}
	// Task store must be empty.
	if len(tasks.List(0)) != 0 {
		t.Errorf("expected no tasks, got %d", len(tasks.List(0)))
	}
}

// TestAfterMuxStopped_DetachedStaysBoundUntilOnRemove verifies the
// runner-death-while-detached path: when a Detached session's mux stops
// (runner died without sending TaskFinished), afterMuxStopped must NOT
// release the registry slot — the task has to stay in ActiveTasks so the
// later Registry.Remove → OnRemove sweep can MarkFailed it
// "runner_disconnected". Regression: an unconditional UnbindTask emptied the
// OnRemove snapshot and the task stayed Detached forever.
func TestAfterMuxStopped_DetachedStaysBoundUntilOnRemove(t *testing.T) {
	reg := NewRegistry()
	tasks := NewTaskStore()
	h := &TaskHandler{Tasks: tasks, Registry: reg, Sessions: NewSessionRegistry()}
	recordOperator(h, objproto.ConnectionID{})

	fc := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:8539-31")}
	runnerID := fc.id

	id := tasks.Create("/repo", "", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, runnerID.String(), protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}}, "")
	tasks.Assign(id, testRunnerID(runnerID.String()), RunnerHost{}, "", nil, false)
	if err := tasks.SetDetached(id); err != nil {
		t.Fatalf("SetDetached: %v", err)
	}

	reg.Add(&RunnerEntry{
		ID:               runnerID,
		Identity:         testRunnerID(runnerID.String()),
		MaxTasks:         2,
		ActiveTasks:      map[string]struct{}{id: {}},
		ConnectedAt:      time.Unix(1, 0),
		LastTaskActivity: time.Unix(1, 0),
		Conn:             fc,
	})
	reg.OnRemove = func(_ objproto.ConnectionID, snap RunnerEntry) {
		for taskID := range snap.ActiveTasks {
			tasks.MarkFailed(taskID, "runner_disconnected")
		}
	}

	// Mux teardown fires first (observed ordering on abrupt runner death:
	// the stream dies before the conn-GC deregisters the runner).
	h.afterMuxStopped(id, 1, runnerID, nil)

	if e, ok := reg.Get(runnerID); !ok || len(e.ActiveTasks) != 1 {
		t.Fatalf("detached task must stay bound after afterMuxStopped; ActiveTasks=%v", e.ActiveTasks)
	}

	// Conn GC deregisters the runner ~a minute later.
	reg.Remove(runnerID)

	te, ok := tasks.Get(id)
	if !ok {
		t.Fatal("task vanished")
	}
	if te.Status != protocol.TaskStatus_Failed {
		t.Errorf("status = %v, want Failed", te.Status)
	}
	if string(te.ErrorMsg) != "runner_disconnected" {
		t.Errorf("reason = %q, want runner_disconnected", te.ErrorMsg)
	}
}

// TestAfterMuxStopped_RunningIsCancelledAndUnbound preserves the existing
// attached-session semantics: mux stop while the task is Running cancels it
// (a provisional terminal state a late TaskFinished may overwrite) and
// releases the slot immediately.
func TestAfterMuxStopped_RunningIsCancelledAndUnbound(t *testing.T) {
	reg := NewRegistry()
	tasks := NewTaskStore()
	h := &TaskHandler{Tasks: tasks, Registry: reg, Sessions: NewSessionRegistry()}
	recordOperator(h, objproto.ConnectionID{})

	fc := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:8539-32")}
	runnerID := fc.id

	id := tasks.Create("/repo", "", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, runnerID.String(), protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}}, "")
	tasks.Assign(id, testRunnerID(runnerID.String()), RunnerHost{}, "", nil, false)

	reg.Add(&RunnerEntry{
		ID:               runnerID,
		Identity:         testRunnerID(runnerID.String()),
		MaxTasks:         2,
		ActiveTasks:      map[string]struct{}{id: {}},
		ConnectedAt:      time.Unix(1, 0),
		LastTaskActivity: time.Unix(1, 0),
		Conn:             fc,
	})

	h.afterMuxStopped(id, 1, runnerID, nil)

	te, _ := tasks.Get(id)
	if te.Status != protocol.TaskStatus_Cancelled {
		t.Errorf("status = %v, want Cancelled", te.Status)
	}
	if e, _ := reg.Get(runnerID); len(e.ActiveTasks) != 0 {
		t.Errorf("slot must be released for a terminal task; ActiveTasks=%v", e.ActiveTasks)
	}
}

// TestFailAndRevokeTasksOf_RevokesBoardEntries exercises the REAL disconnect
// cleanup (Server.failAndRevokeTasksOf), not a copy of it written in the test.
// The neighbouring test above re-implements the OnRemove body, which is exactly
// why the missing Board.Revoke went unnoticed: it asserted what the test itself
// had written.
//
// A runner going away kills the processes it spawned. If its tasks keep their
// agentboard taskStates, those keep matching the tasks' topics forever — Send
// goes on firing task_wake at dead processes, and a later resume registers the
// same task again under the new runner id, so one task shows up twice.
func TestFailAndRevokeTasksOf_RevokesBoardEntries(t *testing.T) {
	board := newTestBoard(t)
	s := &Server{tasks: NewTaskStore(), registry: NewRegistry(), Board: board}

	runnerID := buildTestCID("ws:127.0.0.1:8539-77")
	taskHex := "aabbccddeeff00112233445566778899"
	// The identity comes from the SNAPSHOT the cleanup is handed, not from a
	// lookup: by the time a disconnect is processed the identity may already
	// belong to the connection that took it over.
	rid := protocol.RunnerID{Id: [16]byte{0x77}}
	tid := taskIDFromHex(taskHex)

	// The task is on the board exactly as a dispatched task would be: a ticket
	// registered and its chat.<short-id> seeded.
	board.RegisterTask(rid, tid, [16]byte{1}, "bash")
	if got := len(board.ListSubscribers("")); got != 1 {
		t.Fatalf("precondition: subscribers = %d, want 1", got)
	}

	s.failAndRevokeTasksOf(runnerID, RunnerEntry{
		ID:          runnerID,
		Identity:    rid,
		ActiveTasks: map[string]struct{}{taskHex: {}},
	})

	if got := len(board.ListSubscribers("")); got != 0 {
		t.Errorf("subscribers after disconnect = %d, want 0 — the taskState leaked", got)
	}
	if _, ok := board.Registry().Ticket(rid, tid); ok {
		t.Error("the auth ticket is still registered after the runner disconnected")
	}
}

// A one-shot's runner reports the end of its run before the run's stream
// closes, so a resume can be in place when the old session's cleanup runs. The
// cleanup must leave the new run its session, its status and its slot;
// without its session, an attach answers runner_unreachable for a live agent.
func TestAfterMuxStopped_LeavesALaterRunAlone(t *testing.T) {
	reg := NewRegistry()
	tasks := NewTaskStore()
	h := &TaskHandler{Tasks: tasks, Registry: reg, Sessions: NewSessionRegistry()}
	recordOperator(h, objproto.ConnectionID{})
	fc := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:8539-33")}
	id := tasks.Create("/repo", "", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, fc.id.String(), protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}}, "")
	tasks.Assign(id, testRunnerID(fc.id.String()), RunnerHost{}, "", nil, false)
	reg.Add(&RunnerEntry{ID: fc.id, Identity: testRunnerID(fc.id.String()), MaxTasks: 1,
		ActiveTasks: map[string]struct{}{id: {}}, ConnectedAt: time.Unix(1, 0), LastTaskActivity: time.Unix(1, 0), Conn: fc})
	old := NewSessionMux(context.Background(), id, protocol.TaskKind_Oneshot, newFakeStream(t), NewRingBuffer(4096), h.sessionHooks())
	h.Sessions.Add(id, old)

	// The run's end is reported, and the task resumed at once.
	tasks.Finish(id, 0, nil)
	reg.UnbindTask(fc.id, id)
	if _, err := tasks.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), nil, id, "", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli), GrantUpdate{}, protocol.TaskKind_Interactive, "", protocol.TaskID{}, true, RunSpec{}); err != nil {
		t.Fatal(err)
	}
	tasks.Assign(id, testRunnerID(fc.id.String()), RunnerHost{}, "", nil, false)
	if !reg.BindTask(fc.id, id) {
		t.Fatal("the resume did not get the slot")
	}
	fresh := NewSessionMux(context.Background(), id, protocol.TaskKind_Interactive, newFakeStream(t), NewRingBuffer(4096), h.sessionHooks())
	t.Cleanup(fresh.Stop)
	h.Sessions.Add(id, fresh)

	old.Stop() // OnStop runs here
	h.afterMuxStopped(id, 1, fc.id, old)

	if got := h.Sessions.Get(id); got != fresh {
		t.Errorf("the new run's session was dropped: %p, want %p", got, fresh)
	}
	if e, _ := tasks.Get(id); e.Status != protocol.TaskStatus_Running {
		t.Errorf("the new run reads %v, want Running", e.Status)
	}
	if !reg.TaskBound(id) {
		t.Error("the new run lost its runner slot")
	}
}
