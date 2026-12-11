package cli

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// auditSchedule is a schedule detail whose stored grant carries caps over a
// subtree scope, bound to task (zero = its first firing creates the task).
func auditSchedule(first byte, state protocol.ScheduleTaskState, task protocol.TaskID, caps protocol.Capability) protocol.ScheduleDetail {
	d := protocol.ScheduleDetail{Caps: caps}
	d.Row.Id = schedID(first)
	d.Row.TaskState = state
	d.Row.TaskId = task
	d.Scope.Base = protocol.ScopeBase_Subtree
	return d
}

func holderOf(r *AuditRow, schedule string) *AuditHolder {
	for i := range r.Holders {
		if r.Holders[i].Schedule == schedule {
			return &r.Holders[i]
		}
	}
	return nil
}

// The incident: spawn was taken off a task bound to a schedule whose stored
// grant still carries spawn. The audit must not say nobody holds spawn: the
// schedule is a holder, whether or not its task is live, and its line says
// what the firing does and how to take the bit out of the stored grant.
func TestCapsAuditScheduleHoldsWhatItWritesBack(t *testing.T) {
	task := auditTask(0xa1, protocol.TaskStatus_Succeeded, protocol.Capability_FileRead, protocol.ScopeBase_Subtree)
	task.SetSchedulePresent(true)
	task.SetScheduleId(schedID(0xab))
	sc := auditSchedule(0xab, protocol.ScheduleTaskState_Bound, task.Id, protocol.Capability_Spawn|protocol.Capability_FileRead)
	rows := CapsAudit([]protocol.TaskInfo{task}, []protocol.ScheduleDetail{sc}, false, false)
	sp := rowFor(rows, protocol.Capability_Spawn)
	if sp == nil || len(sp.Holders) != 1 {
		t.Fatalf("spawn row = %+v, want the schedule as its one holder", sp)
	}
	sid := hex.EncodeToString(sc.Row.Id.Id[:])
	tid := hex.EncodeToString(task.Id.Id[:])
	h := sp.Holders[0]
	if h.Schedule != sid || h.TaskID != tid || !h.Live {
		t.Fatalf("schedule holder = %+v", h)
	}
	if h.Writes != "every firing writes this onto task "+tid[:8] {
		t.Fatalf("writes = %q", h.Writes)
	}
	if h.Revoke != "schedule edit "+sid+" --caps file_read" {
		t.Fatalf("revoke = %q", h.Revoke)
	}
	// A scope-bounded bit's holder carries the stored grant's scope.
	if fr := holderOf(rowFor(rows, protocol.Capability_FileRead), sid); fr == nil || fr.Scope != "subtree" {
		t.Fatalf("file_read schedule holder = %+v, want the stored subtree scope", fr)
	}
	var buf bytes.Buffer
	if err := WriteCapsAudit(&buf, rows, protocol.Capability_Spawn); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"1 holder(s)", "schedule " + sid[:8] + " → task " + tid[:8] + "[" + UnboundedScopeLabel + "]",
		"(every firing writes this onto task " + tid[:8] + ")", "revoke: harness-cli schedule edit " + sid + " --caps file_read"} {
		if !strings.Contains(out, want) {
			t.Fatalf("focus text lacks %q:\n%s", want, out)
		}
	}
}

// The bound task's own line: marked when the schedule stores other caps,
// and its revoke line then writes the task alone (the schedule has its own
// line); with the same caps, one --also-schedule line revokes both.
func TestCapsAuditMarksABoundTaskTheScheduleOverwrites(t *testing.T) {
	task := auditTask(0xa1, protocol.TaskStatus_Running, protocol.Capability_Spawn|protocol.Capability_FileRead, protocol.ScopeBase_Subtree)
	task.SetSchedulePresent(true)
	task.SetScheduleId(schedID(0xab))
	tid := hex.EncodeToString(task.Id.Id[:])
	sidv := schedID(0xab)
	sid := hex.EncodeToString(sidv.Id[:])

	differ := auditSchedule(0xab, protocol.ScheduleTaskState_Bound, task.Id, protocol.Capability_FileRead)
	h := holderOf(rowFor(CapsAudit([]protocol.TaskInfo{task}, []protocol.ScheduleDetail{differ}, false, false), protocol.Capability_Spawn), "")
	if h == nil || h.OverwrittenBy != sid || OverwriteMarker(*h) != "overwritten at every firing by schedule "+sid[:8] {
		t.Fatalf("task holder = %+v, want the overwrite marker", h)
	}
	if h.Revoke != "caps set "+tid+" --caps file_read --task-only" {
		t.Fatalf("revoke = %q", h.Revoke)
	}
	var buf bytes.Buffer
	_ = WriteCapsAuditJSON(&buf, CapsAudit([]protocol.TaskInfo{task}, []protocol.ScheduleDetail{differ}, false, false))
	if !strings.Contains(buf.String(), `"overwritten_by":"`+sid+`"`) || !strings.Contains(buf.String(), `"marker":"overwritten at every firing by schedule `+sid[:8]+`"`) {
		t.Fatalf("json lacks the marker:\n%s", buf.String())
	}

	same := auditSchedule(0xab, protocol.ScheduleTaskState_Bound, task.Id, task.Capabilities)
	rows := CapsAudit([]protocol.TaskInfo{task}, []protocol.ScheduleDetail{same}, false, false)
	h = holderOf(rowFor(rows, protocol.Capability_Spawn), "")
	if h == nil || h.OverwrittenBy != "" || h.Revoke != "caps set "+tid+" --caps file_read --also-schedule" {
		t.Fatalf("task holder with the schedule's caps = %+v", h)
	}
	if sh := holderOf(rowFor(rows, protocol.Capability_Spawn), sid); sh == nil {
		t.Fatalf("the schedule is not a holder beside its task: %+v", rowFor(rows, protocol.Capability_Spawn))
	}

	// A bound task whose schedule the caller cannot read: no marker (nothing
	// to compare), and the revoke line still names the binding.
	h = holderOf(rowFor(CapsAudit([]protocol.TaskInfo{task}, nil, false, false), protocol.Capability_Spawn), "")
	if h == nil || h.OverwrittenBy != "" || !strings.HasSuffix(h.Revoke, " --also-schedule") {
		t.Fatalf("task holder, schedule unread = %+v", h)
	}
}

// A schedule whose first firing has not created its task yet holds its bits
// too; an unbound one fires nothing and holds nothing.
func TestCapsAuditPendingAndUnboundSchedules(t *testing.T) {
	pending := auditSchedule(0xab, protocol.ScheduleTaskState_PendingCreate, protocol.TaskID{}, protocol.Capability_Spawn)
	unbound := auditSchedule(0xcd, protocol.ScheduleTaskState_Unbound, protocol.TaskID{}, protocol.Capability_Spawn)
	sp := rowFor(CapsAudit(nil, []protocol.ScheduleDetail{pending, unbound}, false, false), protocol.Capability_Spawn)
	if sp == nil || len(sp.Holders) != 1 {
		t.Fatalf("spawn row = %+v, want the pending schedule alone", sp)
	}
	h := sp.Holders[0]
	if h.TaskID != "" || h.Writes != "its first firing creates a task with this" || !strings.Contains(h.Label, "task not created yet") {
		t.Fatalf("pending holder = %+v", h)
	}
}

// Every revoke line the audit prints is a command the CLI and the TUI command
// line accept as written: a task, a bound task each way, a schedule.
func TestCapsAuditRevokeLinesParse(t *testing.T) {
	plain := auditTask(0xa1, protocol.TaskStatus_Running, protocol.Capability_Spawn|protocol.Capability_FileRead, protocol.ScopeBase_Subtree)
	bound := auditTask(0xb2, protocol.TaskStatus_Running, protocol.Capability_Spawn, protocol.ScopeBase_Subtree)
	bound.SetSchedulePresent(true)
	bound.SetScheduleId(schedID(0xab))
	other := auditTask(0xc3, protocol.TaskStatus_Running, protocol.Capability_Spawn, protocol.ScopeBase_Subtree)
	other.SetSchedulePresent(true)
	other.SetScheduleId(schedID(0xcd))
	scheds := []protocol.ScheduleDetail{
		auditSchedule(0xab, protocol.ScheduleTaskState_Bound, bound.Id, protocol.Capability_Spawn|protocol.Capability_FileRead),
		auditSchedule(0xcd, protocol.ScheduleTaskState_Bound, other.Id, protocol.Capability_Spawn),
	}
	sp := rowFor(CapsAudit([]protocol.TaskInfo{plain, bound, other}, scheds, false, false), protocol.Capability_Spawn)
	if sp == nil || len(sp.Holders) != 5 {
		t.Fatalf("spawn row = %+v, want three tasks and two schedules", sp)
	}
	for _, h := range sp.Holders {
		tokens := strings.Fields(h.Revoke)
		if _, handled, err := verb.ParseCLICommand(tokens, nil); !handled || err != nil {
			t.Errorf("CLI does not take %q: handled=%v err=%v", h.Revoke, handled, err)
		}
		if _, handled, err := verb.ParseTUICommand(tokens, nil); !handled || err != nil {
			t.Errorf("TUI does not take %q: handled=%v err=%v", h.Revoke, handled, err)
		}
	}
}
