package gate

import (
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Schedule reach (S-D17). Who may manage, run or read a schedule is decided
// by its target task -- the bound task, or while it has none its creator; a
// schedule with neither is the operator's -- in the scope of the
// schedule_edit or schedule_run bit. The server's read of a schedule takes a
// permit for one of these (server/read_access.go).

// Markers for a schedule a permit admits reading: managed (schedule_edit),
// run (schedule_run) or read (either).
type (
	ScheduleManage   struct{}
	ScheduleRunReach struct{}
	ScheduleRead     struct{}
	// ScheduleEditTarget: a task in schedule_edit's scope, as a binding of
	// it is checked (scheduleBinding).
	ScheduleEditTarget struct{}
	// ScheduleBoundRead: a schedule's bound task, read for the grant the
	// schedule stores. A read only: no binding write takes it.
	ScheduleBoundRead struct{}
)

// ScheduleReadable marks a permit that lets its holder read the schedule it
// was checked against. Its method is unexported: only the markers below.
type ScheduleReadable interface{ scheduleRead() }

func (ScheduleManage) scheduleRead()   {}
func (ScheduleRunReach) scheduleRead() {}
func (ScheduleRead) scheduleRead()     {}

func (ScheduleEditTarget) taskRead() {}
func (ScheduleBoundRead) taskRead()  {}

func centralBit(kind protocol.TaskControlKind) protocol.Capability {
	c, _ := authority.CentralCap(kind)
	return c
}

// ScheduleManaged reports schedule_edit's reach over a schedule whose target
// is target ("" = the operator's schedule).
func (p Principal) ScheduleManaged(target string) bool {
	if target == "" {
		return p.IsOperator()
	}
	return p.InScope(centralBit(protocol.TaskControlKind_ScheduleEdit), target)
}

// ScheduleRunReached is schedule_run's own reach, apart from management.
func (p Principal) ScheduleRunReached(target string) bool {
	if target == "" {
		return p.IsOperator()
	}
	return p.InScope(centralBit(protocol.TaskControlKind_ScheduleRun), target)
}

// ScheduleReadable is reading's reach: management, or a schedule_run
// holder's run reach. An absent run bit never widens it through its default
// scope. Never an authorization for a mutation.
func (p Principal) ScheduleReadable(target string) bool {
	return p.ScheduleManaged(target) ||
		(p.Has(centralBit(protocol.TaskControlKind_ScheduleRun)) && p.ScheduleRunReached(target))
}

func scheduleTarget(s StoredSchedule) string {
	if s.BoundTask != "" {
		return s.BoundTask
	}
	return s.Creator
}

func requireSchedule[M ScheduleReadable](p Principal, id string, reach func(string) bool) (Permit[M], bool) {
	s, ok := p.f.Schedule(id)
	if !ok || !reach(scheduleTarget(s)) {
		return Permit[M]{}, false
	}
	return permitFor[M](id, 0), true
}

// RequireScheduleManage admits schedule id through schedule_edit's reach;
// an unknown id and one out of reach answer alike.
func (p Principal) RequireScheduleManage(id string) (Permit[ScheduleManage], bool) {
	return requireSchedule[ScheduleManage](p, id, p.ScheduleManaged)
}

// RequireScheduleRunReach admits schedule id through schedule_run's reach.
func (p Principal) RequireScheduleRunReach(id string) (Permit[ScheduleRunReach], bool) {
	return requireSchedule[ScheduleRunReach](p, id, p.ScheduleRunReached)
}

// RequireScheduleRead admits schedule id for reading.
func (p Principal) RequireScheduleRead(id string) (Permit[ScheduleRead], bool) {
	return requireSchedule[ScheduleRead](p, id, p.ScheduleReadable)
}

// ReadSchedule is the schedule a ScheduleReadable permit lets its holder
// read, false for the zero permit and an every-target test permit.
func ReadSchedule[L ScheduleReadable](p Permit[L]) (string, bool) {
	if !p.ok || p.anyTarget || p.target == "" {
		return "", false
	}
	return p.target, true
}

// RequireScheduleEditTarget admits a task in schedule_edit's scope, for a
// binding's checks (scheduleBinding): an unknown task and one out of scope
// answer alike once the caller reads it through the permit.
func (p Principal) RequireScheduleEditTarget(taskHex string) (Permit[ScheduleEditTarget], bool) {
	if taskHex == "" || !p.InScope(centralBit(protocol.TaskControlKind_ScheduleEdit), taskHex) {
		return Permit[ScheduleEditTarget]{}, false
	}
	return permitFor[ScheduleEditTarget](taskHex, 0), true
}

// scheduleTaskReached is the reach a schedule's bound or binding task needs:
// the bit a bound schedule's one power clause names (RequireSchedulePower). A
// condition on which agent it starts is judged apart, on the schedule as it
// would be stored (RefuseScheduleStart).
func (p Principal) scheduleTaskReached(taskHex string) bool {
	return p.InScopeIgnoringCondition(authority.SchedulePower(false, true, false)[0].AnyOf, taskHex)
}

// RequireScheduleBound admits reading the task a schedule is bound to, for
// the grant the schedule stores: the reach RequireSchedulePower checks it in.
func (p Principal) RequireScheduleBound(boundTask string) (Permit[ScheduleBoundRead], bool) {
	if boundTask == "" || !p.scheduleTaskReached(boundTask) {
		return Permit[ScheduleBoundRead]{}, false
	}
	return permitFor[ScheduleBoundRead](boundTask, 0), true
}

// RefuseScheduleStart is why the caller may not have a schedule in state st,
// bound to boundTask, run start; nil when it may (agents-condition spec A11).
// An unbound schedule starts nothing. run is a firing by hand, which either
// resume bit allows; storing the schedule takes resume, as
// RequireSchedulePower does.
func (p Principal) RefuseScheduleStart(state protocol.ScheduleTaskState, boundTask string, run bool, start authority.AgentStart) error {
	switch state {
	case protocol.ScheduleTaskState_Unbound:
		return nil
	case protocol.ScheduleTaskState_Bound:
		return p.RefuseResumeStart(run, boundTask, start)
	}
	return p.RefuseCreateStart(start)
}
