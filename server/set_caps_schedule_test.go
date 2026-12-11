package server

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// caps set on a task bound to a schedule (SetCapsRequest.schedule_write): each
// firing writes the schedule's stored grant over the task, so the caps set
// says whether the schedule's grant is written too.

func boundCapsReq(t *testing.T, task string, w protocol.ScheduleGrantWrite) protocol.SetCapsRequest {
	t.Helper()
	req := limitReq(t, task, nil, limitPtr(authority.LimitOf(1)))
	req.Caps = protocol.Capability_FileRead | protocol.Capability_FileWrite
	req.SetCapsPresent(true)
	req.ScheduleWrite = w
	return req
}

func TestSetCapsOnABoundTask(t *testing.T) {
	e := newSchedEnv(t)
	op := schedOpConn(e.h)
	task := e.terminal(t, protocol.RunMode_Background, "")
	sc := e.seed(t, 1, protocol.ScheduleTaskState_Bound, task, "")
	before, _ := e.h.Tasks.Get(task)

	// No choice named: refused, naming the schedule; nothing written.
	got := sendSetCaps(t, e.h, op, boundCapsReq(t, task, protocol.ScheduleGrantWrite_Unspecified))
	if got.Status != protocol.SetCapsStatus_ScheduleBound || !strings.Contains(string(got.Message), sc.ID[:8]) {
		t.Fatalf("unspecified on a bound task: %v %q, want schedule_bound naming %s", got.Status, got.Message, sc.ID[:8])
	}
	if after, _ := e.h.Tasks.Get(task); after.Capabilities != before.Capabilities || after.MaxDescendants.Limited() {
		t.Fatal("a refused caps set wrote the task")
	}

	// --task-only: the task alone.
	if got := sendSetCaps(t, e.h, op, boundCapsReq(t, task, protocol.ScheduleGrantWrite_TaskOnly)); got.Status != protocol.SetCapsStatus_Ok {
		t.Fatalf("task_only: %v %q", got.Status, got.Message)
	}
	if after, _ := e.h.Tasks.Get(task); !sameSpawnLimit(after.MaxDescendants, authority.LimitOf(1)) ||
		after.Capabilities != protocol.Capability_FileRead|protocol.Capability_FileWrite {
		t.Errorf("task_only did not write the task: caps %v max %s", after.Capabilities, authority.LimitLabel(after.MaxDescendants))
	}
	if st := e.stored(t, sc.ID); st.Grant.Caps != sc.Grant.Caps || !sameSpawnLimit(st.Grant.MaxDescendants, sc.Grant.MaxDescendants) {
		t.Errorf("task_only wrote the schedule: caps %v max %s", st.Grant.Caps, authority.LimitLabel(st.Grant.MaxDescendants))
	}

	// --also-schedule: the named halves land in the stored grant too; the
	// halves it does not name stay the schedule's.
	req := boundCapsReq(t, task, protocol.ScheduleGrantWrite_AlsoSchedule)
	req.Caps = protocol.Capability_FileRead
	if got := sendSetCaps(t, e.h, op, req); got.Status != protocol.SetCapsStatus_Ok {
		t.Fatalf("also_schedule: %v %q", got.Status, got.Message)
	}
	st := e.stored(t, sc.ID)
	if st.Grant.Caps != protocol.Capability_FileRead || !sameSpawnLimit(st.Grant.MaxDescendants, authority.LimitOf(1)) {
		t.Errorf("also_schedule: stored caps %v max %s, want file_read 1", st.Grant.Caps, authority.LimitLabel(st.Grant.MaxDescendants))
	}
	if !sameSpawnLimit(st.Grant.SpawnDepth, sc.Grant.SpawnDepth) {
		t.Errorf("also_schedule changed the unnamed depth: %s", authority.LimitLabel(st.Grant.SpawnDepth))
	}
	if after, _ := e.h.Tasks.Get(task); after.Capabilities != protocol.Capability_FileRead {
		t.Errorf("also_schedule did not write the task: caps %v", after.Capabilities)
	}
}

// A choice named for a task bound to no schedule is refused: a typed option
// takes effect or errors.
func TestSetCapsScheduleChoiceOnAnUnboundTask(t *testing.T) {
	e := newSchedEnv(t)
	op := schedOpConn(e.h)
	task := e.terminal(t, protocol.RunMode_Background, "")
	for _, w := range []protocol.ScheduleGrantWrite{protocol.ScheduleGrantWrite_AlsoSchedule, protocol.ScheduleGrantWrite_TaskOnly} {
		if got := sendSetCaps(t, e.h, op, boundCapsReq(t, task, w)); got.Status != protocol.SetCapsStatus_NotScheduleBound {
			t.Errorf("%v on an unbound task: %v %q, want not_schedule_bound", w, got.Status, got.Message)
		}
	}
	if got := sendSetCaps(t, e.h, op, boundCapsReq(t, task, protocol.ScheduleGrantWrite_Unspecified)); got.Status != protocol.SetCapsStatus_Ok {
		t.Errorf("unspecified on an unbound task: %v %q, want ok (unchanged behaviour)", got.Status, got.Message)
	}
}

// --also-schedule from a task is the schedule edit itself: without
// schedule_edit it is denied as that edit is, and nothing is written.
func TestSetCapsAlsoScheduleNeedsScheduleEdit(t *testing.T) {
	e := newSchedEnv(t)
	g := schedAgentGrant
	g.Caps &^= protocol.Capability_ScheduleEdit
	conn, me := e.agent(t, g)
	child := e.terminal(t, protocol.RunMode_Background, me)
	sc := e.seed(t, 1, protocol.ScheduleTaskState_Bound, child, me)

	req := limitReq(t, child, nil, limitPtr(authority.LimitOf(1)))
	req.ScheduleWrite = protocol.ScheduleGrantWrite_AlsoSchedule
	tc := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_SetCaps, RequestId: 1}}
	tc.SetSetCaps(req)
	e.h.Handle(conn, encodeTaskControlRequest(t, tc))
	resp := lastTaskControlResponse(t, conn)
	if pd := resp.PermissionDenied(); pd == nil || pd.RequiredCap != protocol.Capability_ScheduleEdit || pd.RequestedKind != protocol.TaskControlKind_SetCaps {
		t.Fatalf("also_schedule without schedule_edit: want a denial naming schedule_edit, got %+v %+v", resp, resp.SetCaps())
	}
	if after, _ := e.h.Tasks.Get(child); after.MaxDescendants.Limited() {
		t.Error("a denied caps set wrote the task")
	}
	if st := e.stored(t, sc.ID); !sameSpawnLimit(st.Grant.MaxDescendants, sc.Grant.MaxDescendants) {
		t.Error("a denied caps set wrote the schedule")
	}

	// With the bit, the same call writes both.
	conn2, me2 := e.agent(t, schedAgentGrant)
	child2 := e.terminal(t, protocol.RunMode_Background, me2)
	sc2 := e.seed(t, 2, protocol.ScheduleTaskState_Bound, child2, me2)
	req = limitReq(t, child2, nil, limitPtr(authority.LimitOf(1)))
	req.ScheduleWrite = protocol.ScheduleGrantWrite_AlsoSchedule
	if got := sendSetCaps(t, e.h, conn2, req); got.Status != protocol.SetCapsStatus_Ok {
		t.Fatalf("also_schedule with schedule_edit: %v %q", got.Status, got.Message)
	}
	if st := e.stored(t, sc2.ID); !sameSpawnLimit(st.Grant.MaxDescendants, authority.LimitOf(1)) {
		t.Errorf("stored max %s, want 1", authority.LimitLabel(st.Grant.MaxDescendants))
	}
	if after, _ := e.h.Tasks.Get(child2); !sameSpawnLimit(after.MaxDescendants, authority.LimitOf(1)) {
		t.Errorf("task max %s, want 1", authority.LimitLabel(after.MaxDescendants))
	}
}
