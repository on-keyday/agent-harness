package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The audit counts a schedule's stored grant as a holder: until the details
// arrive the modal says so, then the bit no task holds lists the schedule,
// with what its firing writes and the line that revokes it; the bound task
// whose caps differ carries the overwrite marker.
func TestCapsAuditModalListsScheduleHolders(t *testing.T) {
	a, _ := auditApp(t)
	var tid protocol.TaskID
	tid.Id[0] = 0x77
	bound := protocol.TaskInfo{Id: tid, Status: protocol.TaskStatus_Running, Capabilities: protocol.Capability_FileRead}
	bound.SetSchedulePresent(true)
	var sid protocol.ScheduleID
	sid.Id[0] = 0x5c
	bound.SetScheduleId(sid)
	setAuditTasks(a, bound)
	var d protocol.ScheduleDetail
	d.Row.Id, d.Row.TaskState, d.Row.TaskId = sid, protocol.ScheduleTaskState_Bound, tid
	d.Caps = protocol.Capability_FileRead | protocol.Capability_Notify
	d.Scope.Base = protocol.ScopeBase_Subtree
	a.auditSched = func(context.Context) ([]protocol.ScheduleDetail, error) { return []protocol.ScheduleDetail{d}, nil }

	cmd := a.openCapsAudit(false, true, protocol.Capability_Notify) // as `caps audit --cap notify`
	if cmd == nil {
		t.Fatal("opening the audit asked for no schedules")
	}
	if v := a.capsAuditModal.View(); !strings.Contains(v, "schedules: loading") {
		t.Fatalf("before the details arrive the modal does not say so:\n%s", v)
	}
	m, _ := a.Update(cmd())
	a = m.(*App)
	v := a.capsAuditModal.View()
	for _, want := range []string{"sched:5c000000", "schedule 5c000000 → task 77000000", "every firing writes this onto task 77000000"} {
		if !strings.Contains(v, want) {
			t.Fatalf("notify row lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "schedules: loading") {
		t.Fatalf("still loading after the answer:\n%s", v)
	}
	a = press(t, a, down) // onto the schedule holder
	if v := a.capsAuditModal.View(); !strings.Contains(v, "revoke: schedule edit 5c000000000000000000000000000000 --caps file_read") {
		t.Fatalf("the holder under the cursor has no revoke line:\n%s", v)
	}

	// The bound task's own line, under file_read: the schedule writes other
	// caps over it.
	a.capsAuditModal.Open(a.auditTasks(), false, true, protocol.Capability_FileRead)
	a.capsAuditModal.SetSchedules([]protocol.ScheduleDetail{d}, nil)
	if v := a.capsAuditModal.View(); !strings.Contains(v, "overwritten at every firing by schedule 5c000000") {
		t.Fatalf("the bound task lacks the overwrite marker:\n%s", v)
	}

	// A failed fetch is said, never shown as "nobody holds it".
	a.capsAuditModal.SetSchedules(nil, errors.New("boom"))
	if v := a.capsAuditModal.View(); !strings.Contains(v, "schedules: boom") {
		t.Fatalf("a failed schedule fetch is not said:\n%s", v)
	}
}
