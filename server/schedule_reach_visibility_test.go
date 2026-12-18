package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A schedule is read through the action scope of schedule_edit or schedule_run
// over its target task, and nothing else. What a caller may SEE (a visibility
// rank, a view-only id) and an id a grant names for another bit (board_peer's)
// make a task visible; they are not a grant to read the schedule bound to it.
// (The issue tracker once read through visibility; issue_reach_scope_test.go.)

func (e *schedEnv) listedSchedules(t *testing.T, conn *fakeConn) int {
	t.Helper()
	e.send(t, conn, protocol.TaskControlKind_ScheduleList, func(r *protocol.TaskControlRequest) { r.SetScheduleList(protocol.ScheduleListRequest{}) })
	var list protocol.ScheduleListBody
	conn.streamBody(t, scheduleResp(t, conn, protocol.TaskControlKind_ScheduleList).StreamId, &list)
	return len(list.Rows)
}

func TestScheduleReadIsNotOpenedByVisibilityOrByAnotherBitsIDs(t *testing.T) {
	e := newSchedEnv(t)
	child := e.terminal(t, protocol.RunMode_Background, "") // not in any caller's subtree
	sc := e.seed(t, 1, protocol.ScheduleTaskState_Bound, child, "")

	caps := protocol.Capability_ScheduleEdit | protocol.Capability_BoardPeer | protocol.Capability_Cancel
	for name, scope := range map[string]authority.Scope{
		"global visibility rank": {Base: protocol.ScopeBase_Subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_Global},
		"view-only ids":          {Base: protocol.ScopeBase_Subtree, VisIDs: []string{child}},
		"board_peer override ids": {Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
			{Caps: protocol.Capability_BoardPeer, Base: protocol.ScopeBase_Subtree, IDs: []string{child}}}},
		"action ids of another bit": {Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
			{Caps: protocol.Capability_Cancel, Base: protocol.ScopeBase_Subtree, IDs: []string{child}}}},
	} {
		t.Run(name, func(t *testing.T) {
			conn, _ := e.agent(t, authority.Grant{Caps: caps, Scope: scope})
			if all, allowed := pOf(e.h, e.connIDOf(conn)).VisibleSet(); !all && !allowed[child] {
				t.Fatalf("test setup: the bound task is not visible (%v %v)", all, allowed)
			}
			if n := e.listedSchedules(t, conn); n != 0 {
				t.Errorf("lists %d schedules, want 0: seeing the task is not a grant to read its schedule", n)
			}
			r := e.call(t, conn, protocol.TaskControlKind_ScheduleShow, sc.ID)
			if r.Status != protocol.ScheduleStatus_NoSuchSchedule {
				t.Errorf("show: %v, want no_such_schedule", r.Status)
			}
		})
	}
}

// Control for the above: the same task id in schedule_edit's own scope reads
// the schedule, so the refusals are about which grant names the task.
func TestScheduleReadIsOpenedByScheduleEditsScopeOverTheTask(t *testing.T) {
	e := newSchedEnv(t)
	child := e.terminal(t, protocol.RunMode_Background, "")
	sc := e.seed(t, 1, protocol.ScheduleTaskState_Bound, child, "")

	conn, _ := e.agent(t, authority.Grant{Caps: protocol.Capability_ScheduleEdit, Scope: authority.Scope{
		Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
			{Caps: protocol.Capability_ScheduleEdit, Base: protocol.ScopeBase_Subtree, IDs: []string{child}}}}})
	if n := e.listedSchedules(t, conn); n != 1 {
		t.Errorf("lists %d schedules, want 1", n)
	}
	if r := e.call(t, conn, protocol.TaskControlKind_ScheduleShow, sc.ID); r.Status != protocol.ScheduleStatus_Ok {
		t.Errorf("show: %v, want ok", r.Status)
	}
}
