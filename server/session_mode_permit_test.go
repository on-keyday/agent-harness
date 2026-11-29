package server

import (
	"errors"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// A session-mode switch acts only on the task the Router admitted: another
// task's permit is answered as a missing task and nothing is written.
func TestSwitchRunModeRefusesAnotherTasksPermit(t *testing.T) {
	s := NewTaskStore()
	t1 := createTask(s, protocol.TaskID{})
	t2 := createTask(s, protocol.TaskID{})
	before, _ := s.Get(t2)
	_, err := s.SwitchRunMode(gate.TestPermit[gate.Admitted](t1, 0), t2, protocol.RunMode_Background,
		RunConditions{Deadline: time.Hour}, time.Now().UnixNano())
	if !errors.Is(err, ErrSwitchNotFound) {
		t.Fatalf("T1's permit on T2: err %v, want ErrSwitchNotFound", err)
	}
	if after, _ := s.Get(t2); after.RunMode != before.RunMode || after.DeadlineAt != before.DeadlineAt {
		t.Fatalf("T2's mode changed: %v/%d → %v/%d", before.RunMode, before.DeadlineAt, after.RunMode, after.DeadlineAt)
	}
}
