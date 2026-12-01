package gate

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A schedule is reached through its target: the bound task, or its creator
// while unbound, or (neither) only by the operator.
func TestScheduleReachFollowsTheTarget(t *testing.T) {
	f, _, c, g, u := family()
	edit := centralBit(protocol.TaskControlKind_ScheduleEdit)
	run := centralBit(protocol.TaskControlKind_ScheduleRun)
	// c manages its subtree (it holds every bit over subtree).
	f.schedules["s-sub"] = StoredSchedule{BoundTask: hexOf(g)}
	f.schedules["s-out"] = StoredSchedule{BoundTask: hexOf(u)}
	f.schedules["s-creator"] = StoredSchedule{Creator: hexOf(c)}
	f.schedules["s-operator"] = StoredSchedule{}
	p := Resolve(f, TaskIdentity(c, noKey))
	for id, want := range map[string]bool{"s-sub": true, "s-out": false, "s-creator": true, "s-operator": false, "missing": false} {
		if _, ok := p.RequireScheduleManage(id); ok != want {
			t.Errorf("manage %s = %v, want %v", id, ok, want)
		}
		if _, ok := p.RequireScheduleRead(id); ok != want {
			t.Errorf("read %s = %v, want %v", id, ok, want)
		}
	}
	if _, ok := Resolve(f, OperatorIdentity()).RequireScheduleManage("s-operator"); !ok {
		t.Error("the operator does not manage its own schedule")
	}
	// Run-only reach reads but does not manage; without the run bit it
	// does not widen reading.
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: edit, Base: protocol.ScopeBase_None},
	}})
	if _, ok := p.RequireScheduleManage("s-sub"); ok {
		t.Error("schedule_edit narrowed to none still manages")
	}
	if _, ok := p.RequireScheduleRunReach("s-sub"); !ok {
		t.Error("schedule_run's reach over the subtree does not reach")
	}
	if _, ok := p.RequireScheduleRead("s-sub"); !ok {
		t.Error("a run holder cannot read a schedule it can fire")
	}
	ct := f.tasks[hexOf(c)]
	ct.rec.Grant.Caps &^= run
	f.tasks[hexOf(c)] = ct
	if _, ok := p.RequireScheduleRead("s-sub"); ok {
		t.Error("without the run bit, run's default scope widened reading")
	}
}

func TestReadScheduleAndTaskTargets(t *testing.T) {
	f, _, c, g, u := family()
	f.schedules["s"] = StoredSchedule{BoundTask: hexOf(g)}
	p := Resolve(f, TaskIdentity(c, noKey))
	if id, ok := ReadSchedule(Permit[ScheduleRead]{}); ok || id != "" {
		t.Error("the zero permit names a schedule")
	}
	if pm, _ := p.RequireScheduleRead("s"); func() bool { id, ok := ReadSchedule(pm); return !ok || id != "s" }() {
		t.Error("a read permit does not name its schedule")
	}
	if _, ok := p.RequireScheduleEditTarget(hexOf(u)); ok {
		t.Error("a task outside schedule_edit's scope is admitted for a binding")
	}
	if pm, ok := p.RequireScheduleEditTarget(hexOf(g)); !ok || pm.Target() != hexOf(g) {
		t.Error("a task inside schedule_edit's scope is refused")
	}
	if _, ok := p.RequireScheduleBound(hexOf(u)); ok {
		t.Error("a bound task out of the resume reach is admitted")
	}
	if _, ok := p.RequireScheduleBound(hexOf(g)); !ok {
		t.Error("a bound task inside the resume reach is refused")
	}
}

func TestRunnerReachCovers(t *testing.T) {
	f, _, c, g, u := family()
	enroll := centralBit(protocol.TaskControlKind_RunnerEnroll)
	if (RunnerReach{}).Covers(nil) || (RunnerReach{}).Valid() {
		t.Error("the zero RunnerReach covers something")
	}
	confined := Resolve(f, TaskIdentity(c, noKey)).RunnerReach(enroll)
	switch {
	case !confined.Valid():
		t.Error("a principal's reach is not valid")
	case confined.Covers(nil):
		t.Error("a confined reach covers an unbound runner, which takes any task")
	case !confined.Covers([]protocol.TaskID{g}):
		t.Error("a binding inside the reach is not covered")
	case confined.Covers([]protocol.TaskID{g, u}):
		t.Error("a binding partly outside the reach is covered")
	}
	if !Resolve(f, OperatorIdentity()).RunnerReach(enroll).Covers(nil) {
		t.Error("the operator's reach does not cover an unbound runner")
	}
}

// The bound task's read for a stored grant is no binding authority: its
// permit is not the type the binding-mode write takes.
func TestScheduleBoundReadIsNotABindPermit(t *testing.T) {
	f, _, c, g, _ := family()
	pm, ok := Resolve(f, TaskIdentity(c, noKey)).RequireScheduleBound(hexOf(g))
	if !ok {
		t.Fatal("fixture: bound task out of reach")
	}
	var asAny any = pm
	if _, isBind := asAny.(Permit[ScheduleBind]); isBind {
		t.Error("RequireScheduleBound mints a ScheduleBind permit, which a binding write accepts")
	}
}
