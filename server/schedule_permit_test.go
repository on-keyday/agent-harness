package server

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// Review Focus 3 / P2b Q2: a manual firing needs its caller's check permit
// for the schedule, besides the firing's own. A check that allows without one
// (or no check) is refused inside the decision write: nothing is recorded and
// the task is not resumed.
func TestManualRunNeedsItsCheckPermit(t *testing.T) {
	s, _ := newFireServer(t, t.TempDir())
	taskID := terminalTask(t, s)
	sc := fireTestSchedule(1, protocol.ScheduleTaskState_Bound, taskID)
	putSchedule(t, s, sc)
	for name, check := range map[string]FireCheck{
		"no check": nil,
		"a check with no permit": func(Schedule) (gate.Permit[gate.ScheduleState], *FireVeto) {
			return gate.Permit[gate.ScheduleState]{}, nil
		},
		"another schedule's permit": func(Schedule) (gate.Permit[gate.ScheduleState], *FireVeto) {
			return gate.TestPermit[gate.ScheduleState]("ffff", 0), nil
		},
	} {
		got, v := s.fireScheduleChecked(sc.ID, sc.NextAt, true, check)
		if v == nil || got != protocol.ScheduleOutcome_Pending {
			t.Fatalf("%s: outcome %v veto %v, want a veto", name, got, v)
		}
	}
	if h := getSched(t, s, sc.ID).History; len(h) != 0 {
		t.Fatalf("a refused manual firing recorded %+v", h)
	}
	if tk, _ := s.tasks.Get(taskID); tk.Run != 1 {
		t.Fatalf("a refused manual firing resumed the task: run %d", tk.Run)
	}
	// The timer needs no caller's check.
	if got := s.fireSchedule(sc.ID, sc.NextAt, false); got != protocol.ScheduleOutcome_Fired {
		t.Fatalf("a timer firing: %v, want fired", got)
	}
}

// A binding writes the task's mode only under the bind permit for that task.
func TestBindingWriteNeedsTheBindPermit(t *testing.T) {
	h := newTestHandler(t)
	taskHex := createTask(h.Tasks, protocol.TaskID{})
	before, _ := h.Tasks.Get(taskHex)
	if r := h.writeBindingMode(gate.TestPermit[gate.ScheduleBind]("ffff", 0), taskHex, RunConditions{Deadline: time.Hour}, time.Now()); r == nil {
		t.Fatal("another task's bind permit wrote the binding")
	}
	if r := h.writeBindingMode(gate.Permit[gate.ScheduleBind]{}, taskHex, RunConditions{Deadline: time.Hour}, time.Now()); r == nil {
		t.Fatal("no bind permit wrote the binding")
	}
	if after, _ := h.Tasks.Get(taskHex); after.RunMode != before.RunMode {
		t.Fatalf("the task's mode changed: %v → %v", before.RunMode, after.RunMode)
	}
}
