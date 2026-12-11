package tui

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A re-grant of a task bound to a schedule opens on the schedule choice,
// which has no default: apply waits (Problem) until one is chosen, and space
// cycles also-schedule / task-only. An unbound task has no such row.
func TestAuthorityPickerScheduleChoice(t *testing.T) {
	target := pickerTask(0xaa, "t")
	target.SetSchedulePresent(true)
	var sid protocol.ScheduleID
	sid.Id[0] = 0x5c
	target.SetScheduleId(sid)

	var m AuthorityPickerModel
	m.SetSize(120, 40)
	m.OpenRegrant(target, nil)
	if m.rows[0].kind != rowScheduleWrite || m.cursor != 0 {
		t.Fatalf("first row %v (cursor %d), want the schedule choice under the cursor", m.rows[0].kind, m.cursor)
	}
	if p := m.Problem(); !strings.Contains(p, "5c000000") {
		t.Fatalf("Problem() = %q, want the unchosen schedule named", p)
	}
	if !strings.Contains(m.View(), "schedule 5c000000: (choose") {
		t.Error("the view does not show the unchosen schedule row")
	}
	m.Toggle()
	if m.ScheduleWrite() != protocol.ScheduleGrantWrite_AlsoSchedule || m.Problem() != "" {
		t.Fatalf("after one toggle: %v %q, want also_schedule and nothing in the way", m.ScheduleWrite(), m.Problem())
	}
	m.Toggle()
	if m.ScheduleWrite() != protocol.ScheduleGrantWrite_TaskOnly || !strings.Contains(m.View(), "--task-only") {
		t.Fatalf("after two toggles: %v, want task_only shown", m.ScheduleWrite())
	}
	m.Toggle()
	if m.ScheduleWrite() != protocol.ScheduleGrantWrite_AlsoSchedule {
		t.Fatalf("after three toggles: %v, want also_schedule again (no way back to unchosen)", m.ScheduleWrite())
	}

	// Reopened on an unbound task: no row, nothing chosen, nothing in the way.
	m.OpenRegrant(pickerTask(0xbb, "u"), nil)
	if m.rows[0].kind == rowScheduleWrite || m.ScheduleWrite() != protocol.ScheduleGrantWrite_Unspecified || m.Problem() != "" {
		t.Errorf("unbound: first row %v, choice %v, problem %q", m.rows[0].kind, m.ScheduleWrite(), m.Problem())
	}
}
