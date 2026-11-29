package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// S-D17a: a schedule verb also needs the power it exercises.

func powerGrant(caps protocol.Capability, resumeBase protocol.ScopeBase) authority.Grant {
	g := authority.Grant{
		Caps:  caps | protocol.Capability_ScheduleEdit | protocol.Capability_ScheduleRun | protocol.Capability_FileRead,
		Scope: authority.Scope{Base: protocol.ScopeBase_Global}, DelegateCaps: protocol.Capability_All,
		DelegateScope: authority.Scope{Base: protocol.ScopeBase_Global},
	}
	g.Scope.Overrides = []authority.ScopeOverride{{Caps: protocol.Capability_Resume, Base: resumeBase}}
	return g
}

func wantDenied(t *testing.T, what string, r protocol.ScheduleResponse, c, want protocol.Capability) {
	t.Helper()
	if c != want {
		t.Errorf("%s: denied for %v (status %v), want %v", what, c, r.Status, want)
	}
}

func wantAllowed(t *testing.T, what string, r protocol.ScheduleResponse, c protocol.Capability, want protocol.ScheduleStatus) {
	t.Helper()
	if c != 0 || r.Status != want {
		t.Errorf("%s: denied %v, status %v (%s), want %v", what, c, r.Status, r.Message, want)
	}
}

func TestSchedulePowerCreate(t *testing.T) {
	e := newSchedEnv(t)
	e.addCandidate("claude")
	task := e.terminal(t, protocol.RunMode_Background, "")

	// No --task: spawn.
	conn, _ := e.agent(t, powerGrant(0, protocol.ScopeBase_Global))
	r, c := e.createDeny(e.connIDOf(conn), createSpec(), "go")
	wantDenied(t, "create without spawn", r, c, protocol.Capability_Spawn)
	conn, _ = e.agent(t, powerGrant(protocol.Capability_Spawn, protocol.ScopeBase_Global))
	r, c = e.createDeny(e.connIDOf(conn), createSpec(), "go")
	wantAllowed(t, "create with spawn", r, c, protocol.ScheduleStatus_Ok)

	// --task T: resume, not spawn, and not resume_exact.
	for name, caps := range map[string]protocol.Capability{
		"spawn only":   protocol.Capability_Spawn,
		"resume_exact": protocol.Capability_ResumeExact,
	} {
		conn, _ = e.agent(t, powerGrant(caps, protocol.ScopeBase_Global))
		r, c = e.createDeny(e.connIDOf(conn), bindSpec(t, createSpec(), e.terminal(t, protocol.RunMode_Background, "")), "go")
		wantDenied(t, "create --task, "+name, r, c, protocol.Capability_Resume)
	}
	// resume scoped so T is outside.
	conn, _ = e.agent(t, powerGrant(protocol.Capability_Resume, protocol.ScopeBase_None))
	r, c = e.createDeny(e.connIDOf(conn), bindSpec(t, createSpec(), task), "go")
	if c != 0 || r.Status != protocol.ScheduleStatus_TaskNotReachable {
		t.Errorf("create --task outside resume scope: denied %v status %v, want task_not_reachable", c, r.Status)
	}
	conn, _ = e.agent(t, powerGrant(protocol.Capability_Resume, protocol.ScopeBase_Global))
	r, c = e.createDeny(e.connIDOf(conn), bindSpec(t, createSpec(), task), "go")
	wantAllowed(t, "create --task with resume over T", r, c, protocol.ScheduleStatus_Ok)
}

func TestSchedulePowerEdit(t *testing.T) {
	e := newSchedEnv(t)
	maker := e.terminal(t, protocol.RunMode_Background, "") // creator of the seeded schedules
	e.addCandidate("claude")
	task := e.terminal(t, protocol.RunMode_Background, "")
	other := e.terminal(t, protocol.RunMode_Background, "")
	cronSpec := func() *protocol.ScheduleSpec {
		sp := &protocol.ScheduleSpec{}
		sp.SetCronPresent(true)
		sp.SetCron([]byte("0 10 * * *"))
		return sp
	}
	bind := func() *protocol.ScheduleSpec {
		sp := &protocol.ScheduleSpec{}
		sp.SetTaskPresent(true)
		sp.SetTaskId(hexToTaskID(t, other))
		return sp
	}
	schedOnly, _ := e.agent(t, powerGrant(0, protocol.ScopeBase_Global))
	sid := e.connIDOf(schedOnly)

	// Bound schedule: every edit needs resume over its task.
	bound := e.seed(t, 1, protocol.ScheduleTaskState_Bound, task, "")
	r, c := e.editDeny(t, sid, bound.ID, cronSpec(), "")
	wantDenied(t, "edit --cron of a bound schedule without resume", r, c, protocol.Capability_Resume)
	outside, _ := e.agent(t, powerGrant(protocol.Capability_Resume, protocol.ScopeBase_None))
	r, c = e.editDeny(t, e.connIDOf(outside), bound.ID, cronSpec(), "")
	if c != 0 || r.Status != protocol.ScheduleStatus_TaskNotReachable {
		t.Errorf("edit of a bound schedule, task outside resume scope: %v %v", c, r.Status)
	}
	withResume, _ := e.agent(t, powerGrant(protocol.Capability_Resume, protocol.ScopeBase_Global))
	r, c = e.editDeny(t, e.connIDOf(withResume), bound.ID, cronSpec(), "")
	wantAllowed(t, "edit --cron of a bound schedule with resume", r, c, protocol.ScheduleStatus_Ok)

	// A rebind needs resume over the new task too (here: over T only).
	oneTask, _ := e.agent(t, powerGrant(protocol.Capability_Resume, protocol.ScopeBase_Global))
	oneTask2 := e.connIDOf(oneTask)
	un := e.seed(t, 2, protocol.ScheduleTaskState_Unbound, "", maker)
	r, c = e.editDeny(t, sid, un.ID, bind(), "")
	wantDenied(t, "edit binding T without resume", r, c, protocol.Capability_Resume)
	r, c = e.editDeny(t, oneTask2, un.ID, bind(), "")
	wantAllowed(t, "edit binding T with resume", r, c, protocol.ScheduleStatus_Ok)

	// Pending create: spawn.
	pend := e.seed(t, 3, protocol.ScheduleTaskState_PendingCreate, "", maker)
	r, c = e.editDeny(t, sid, pend.ID, cronSpec(), "")
	wantDenied(t, "edit of a pending_create schedule without spawn", r, c, protocol.Capability_Spawn)
	withSpawn, _ := e.agent(t, powerGrant(protocol.Capability_Spawn, protocol.ScopeBase_Global))
	r, c = e.editDeny(t, e.connIDOf(withSpawn), pend.ID, cronSpec(), "")
	wantAllowed(t, "edit of a pending_create schedule with spawn", r, c, protocol.ScheduleStatus_Ok)

	// Unbound, nothing bound: schedule alone.
	un2 := e.seed(t, 4, protocol.ScheduleTaskState_Unbound, "", maker)
	r, c = e.editDeny(t, sid, un2.ID, cronSpec(), "")
	wantAllowed(t, "edit of an unbound schedule with only schedule", r, c, protocol.ScheduleStatus_Ok)
}

func TestSchedulePowerRun(t *testing.T) {
	e := newSchedEnv(t)
	maker := e.terminal(t, protocol.RunMode_Background, "") // creator of the seeded schedules
	task := e.terminal(t, protocol.RunMode_Background, "")
	schedOnly, _ := e.agent(t, powerGrant(0, protocol.ScopeBase_Global))
	sid := e.connIDOf(schedOnly)
	run := func(cid objproto.ConnectionID, id string) (protocol.ScheduleResponse, protocol.Capability) {
		return e.h.scheduleRun(callerFor(e.h, cid), schedHexID(t, id))
	}
	bound := e.seed(t, 1, protocol.ScheduleTaskState_Bound, task, "")
	r, c := run(sid, bound.ID)
	wantDenied(t, "run of a bound schedule without resume", r, c, protocol.Capability_Resume|protocol.Capability_ResumeExact)
	withResume, _ := e.agent(t, powerGrant(protocol.Capability_Resume, protocol.ScopeBase_Global))
	r, c = run(e.connIDOf(withResume), bound.ID)
	wantAllowed(t, "run of a bound schedule with resume", r, c, protocol.ScheduleStatus_Ok)

	pend := e.seed(t, 2, protocol.ScheduleTaskState_PendingCreate, "", maker)
	r, c = run(sid, pend.ID)
	wantDenied(t, "run of a pending_create schedule without spawn", r, c, protocol.Capability_Spawn)
	withSpawn, _ := e.agent(t, powerGrant(protocol.Capability_Spawn, protocol.ScopeBase_Global))
	r, c = run(e.connIDOf(withSpawn), pend.ID)
	wantAllowed(t, "run of a pending_create schedule with spawn", r, c, protocol.ScheduleStatus_Ok)

	un := e.seed(t, 3, protocol.ScheduleTaskState_Unbound, "", maker)
	r, c = run(sid, un.ID)
	wantAllowed(t, "run of an unbound schedule with only schedule", r, c, protocol.ScheduleStatus_Ok)
}

// An out-of-reach schedule answers no_such_schedule before any bit is looked
// at, and the schedule's own task is refused (S-D20) before it too: neither
// reveals which bit is missing.
func TestSchedulePowerAfterReachAndSelf(t *testing.T) {
	e := newSchedEnv(t)
	maker := e.terminal(t, protocol.RunMode_Background, "") // creator of the seeded schedules
	task := e.terminal(t, protocol.RunMode_Background, "")
	none, _ := e.agent(t, authority.Grant{Caps: protocol.Capability_ScheduleEdit, Scope: authority.Scope{Base: protocol.ScopeBase_None}})
	sc := e.seed(t, 1, protocol.ScheduleTaskState_Bound, task, "")
	pend := e.seed(t, 2, protocol.ScheduleTaskState_PendingCreate, "", maker)
	cid := e.connIDOf(none)
	for _, id := range []string{sc.ID, pend.ID} {
		if r, c := e.editDeny(t, cid, id, &protocol.ScheduleSpec{}, ""); c != 0 || r.Status != protocol.ScheduleStatus_NoSuchSchedule {
			t.Errorf("edit out of reach: %v %v", c, r.Status)
		}
		if r, c := e.h.scheduleRun(callerFor(e.h, cid), schedHexID(t, id)); c != 0 || r.Status != protocol.ScheduleStatus_NoSuchSchedule {
			t.Errorf("run out of reach: %v %v", c, r.Status)
		}
	}
	selfConn, self := e.agent(t, powerGrant(0, protocol.ScopeBase_Global))
	own := e.seed(t, 3, protocol.ScheduleTaskState_Bound, self, "")
	if r, c := e.editDeny(t, e.connIDOf(selfConn), own.ID, &protocol.ScheduleSpec{}, ""); c != 0 || r.Status != protocol.ScheduleStatus_SelfRefused {
		t.Errorf("own-task edit: %v %v", c, r.Status)
	}
	if r, c := e.h.scheduleRun(callerFor(e.h, e.connIDOf(selfConn)), schedHexID(t, own.ID)); c != 0 || r.Status != protocol.ScheduleStatus_SelfRefused {
		t.Errorf("own-task run: %v %v", c, r.Status)
	}
}

// The S-D20 gap: a bound scheduled task holding schedule but not spawn cannot
// leave a new schedule behind, over the wire as well.
func TestSchedulePowerBoundTaskCannotCreate(t *testing.T) {
	e := newSchedEnv(t)
	e.addCandidate("claude")
	conn, self := e.agent(t, powerGrant(0, protocol.ScopeBase_Global))
	e.seed(t, 1, protocol.ScheduleTaskState_Bound, self, "")
	e.send(t, conn, protocol.TaskControlKind_ScheduleCreate, func(r *protocol.TaskControlRequest) {
		r.SetScheduleCreate(protocol.ScheduleCreateRequest{Spec: *createSpec()})
	})
	resp := lastTaskControlResponse(t, conn)
	pd := resp.PermissionDenied()
	if resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil ||
		pd.RequestedKind != protocol.TaskControlKind_ScheduleCreate || pd.RequiredCap != protocol.Capability_Spawn {
		t.Fatalf("create by a bound task without spawn: %+v", resp)
	}
	if n := len(e.store.List()); n != 1 {
		t.Fatalf("%d schedules stored, want the one seeded", n)
	}
}

// resumeOver is a grant whose resume reaches only the named tasks.
func resumeOver(caps protocol.Capability, ids ...string) authority.Grant {
	g := powerGrant(caps, protocol.ScopeBase_None)
	g.Scope.Overrides = []authority.ScopeOverride{{Caps: protocol.Capability_Resume, Base: protocol.ScopeBase_None, IDs: ids}}
	return g
}

// bound(T) -> T2: the edit needs resume over both.
func TestSchedulePowerRebindNeedsBothTasks(t *testing.T) {
	e := newSchedEnv(t)
	for _, c := range []struct {
		name         string
		oldIn, newIn bool
		want         protocol.ScheduleStatus
	}{
		{"old inside, new outside", true, false, protocol.ScheduleStatus_TaskNotReachable},
		{"old outside, new inside", false, true, protocol.ScheduleStatus_TaskNotReachable},
		{"both inside", true, true, protocol.ScheduleStatus_Ok},
	} {
		t1 := e.terminal(t, protocol.RunMode_Background, "")
		t2 := e.terminal(t, protocol.RunMode_Background, "")
		sp := &protocol.ScheduleSpec{}
		sp.SetTaskPresent(true)
		sp.SetTaskId(hexToTaskID(t, t2))
		var ids []string
		if c.oldIn {
			ids = append(ids, t1)
		}
		if c.newIn {
			ids = append(ids, t2)
		}
		sc := e.seed(t, 1, protocol.ScheduleTaskState_Bound, t1, "")
		conn, _ := e.agent(t, resumeOver(protocol.Capability_Resume, ids...))
		r, d := e.editDeny(t, e.connIDOf(conn), sc.ID, sp, "")
		wantAllowed(t, c.name, r, d, c.want)
		if c.want == protocol.ScheduleStatus_Ok {
			if got := e.stored(t, sc.ID); got.TaskID != t2 {
				t.Errorf("%s: bound to %s", c.name, got.TaskID)
			}
		}
		if err := e.store.Delete(sc.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// Binding a pending_create schedule creates nothing, so it needs no spawn.
func TestSchedulePowerBindPendingNeedsNoSpawn(t *testing.T) {
	e := newSchedEnv(t)
	maker := e.terminal(t, protocol.RunMode_Background, "")
	task := e.terminal(t, protocol.RunMode_Background, "")
	pend := e.seed(t, 1, protocol.ScheduleTaskState_PendingCreate, "", maker)
	sp := &protocol.ScheduleSpec{}
	sp.SetTaskPresent(true)
	sp.SetTaskId(hexToTaskID(t, task))
	conn, _ := e.agent(t, powerGrant(protocol.Capability_Resume, protocol.ScopeBase_Global))
	r, d := e.editDeny(t, e.connIDOf(conn), pend.ID, sp, "")
	wantAllowed(t, "bind a pending schedule with resume only", r, d, protocol.ScheduleStatus_Ok)
}

// resume_exact alone does not satisfy edit or bind of a bound schedule (a
// firing passes the schedule's prompt, which an editor chose), but it does
// satisfy run: the firer picks timing only.
func TestSchedulePowerResumeExactRunsButDoesNotEdit(t *testing.T) {
	e := newSchedEnv(t)
	task := e.terminal(t, protocol.RunMode_Background, "")
	sc := e.seed(t, 1, protocol.ScheduleTaskState_Bound, task, "")
	conn, _ := e.agent(t, powerGrant(protocol.Capability_ResumeExact, protocol.ScopeBase_Global))
	cron := &protocol.ScheduleSpec{}
	cron.SetCronPresent(true)
	cron.SetCron([]byte("0 10 * * *"))
	r, d := e.editDeny(t, e.connIDOf(conn), sc.ID, cron, "")
	wantDenied(t, "edit with resume_exact only", r, d, protocol.Capability_Resume)
	r, d = e.h.scheduleRun(callerFor(e.h, e.connIDOf(conn)), schedHexID(t, sc.ID))
	wantAllowed(t, "run with resume_exact only", r, d, protocol.ScheduleStatus_Ok)
}

// The run target gate reads resume_exact's own scope: a holder whose
// resume_exact reaches task A only cannot run a schedule bound to B.
func TestScheduleRunExactOutOfScopeIsNotReachable(t *testing.T) {
	e := newSchedEnv(t)
	a := e.terminal(t, protocol.RunMode_Background, "")
	b := e.terminal(t, protocol.RunMode_Background, "")
	scB := e.seed(t, 1, protocol.ScheduleTaskState_Bound, b, "")
	scA := e.seed(t, 2, protocol.ScheduleTaskState_Bound, a, "")
	g := powerGrant(protocol.Capability_ResumeExact, protocol.ScopeBase_Global)
	g.Scope.Overrides = append(g.Scope.Overrides, authority.ScopeOverride{
		Caps: protocol.Capability_ResumeExact, Base: protocol.ScopeBase_None, IDs: []string{a},
	})
	conn, _ := e.agent(t, g)
	r, d := e.h.scheduleRun(callerFor(e.h, e.connIDOf(conn)), schedHexID(t, scB.ID))
	if d != 0 || r.Status != protocol.ScheduleStatus_TaskNotReachable {
		t.Errorf("run bound to B: denied %v status %v, want task_not_reachable", d, r.Status)
	}
	r, d = e.h.scheduleRun(callerFor(e.h, e.connIDOf(conn)), schedHexID(t, scA.ID))
	wantAllowed(t, "run bound to A", r, d, protocol.ScheduleStatus_Ok)
}

// The denials reach the caller as the task-control permission denial, over
// handleSchedule, not only from the cores.
func TestSchedulePowerDenialsOverTheWire(t *testing.T) {
	e := newSchedEnv(t)
	maker := e.terminal(t, protocol.RunMode_Background, "")
	task := e.terminal(t, protocol.RunMode_Background, "")
	bound := e.seed(t, 1, protocol.ScheduleTaskState_Bound, task, "")
	pend := e.seed(t, 2, protocol.ScheduleTaskState_PendingCreate, "", maker)
	conn, _ := e.agent(t, powerGrant(0, protocol.ScopeBase_Global))
	denied := func(what string, kind protocol.TaskControlKind, fill func(*protocol.TaskControlRequest), want protocol.Capability) {
		t.Helper()
		e.send(t, conn, kind, fill)
		resp := lastTaskControlResponse(t, conn)
		pd := resp.PermissionDenied()
		if resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil || pd.RequestedKind != kind || pd.RequiredCap != want {
			t.Errorf("%s: %+v", what, resp)
		}
	}
	cron := &protocol.ScheduleSpec{}
	cron.SetCronPresent(true)
	cron.SetCron([]byte("0 10 * * *"))
	edit := func(id string) func(*protocol.TaskControlRequest) {
		return func(r *protocol.TaskControlRequest) {
			r.SetScheduleEdit(protocol.ScheduleEditRequest{Id: schedHexID(t, id), Spec: *cron})
		}
	}
	run := func(id string) func(*protocol.TaskControlRequest) {
		return func(r *protocol.TaskControlRequest) {
			r.SetScheduleRun(protocol.ScheduleIDRequest{Id: schedHexID(t, id)})
		}
	}
	denied("edit bound", protocol.TaskControlKind_ScheduleEdit, edit(bound.ID), protocol.Capability_Resume)
	denied("edit pending", protocol.TaskControlKind_ScheduleEdit, edit(pend.ID), protocol.Capability_Spawn)
	denied("run bound", protocol.TaskControlKind_ScheduleRun, run(bound.ID), protocol.Capability_Resume|protocol.Capability_ResumeExact)
	denied("run pending", protocol.TaskControlKind_ScheduleRun, run(pend.ID), protocol.Capability_Spawn)
	if len(e.fires) != 0 {
		t.Fatalf("a denied run fired: %v", e.fires)
	}
}

// S-D17a, run: the caller is checked against the state the firing acts on. A
// run read while the schedule was unbound (no bit needed) must be refused when
// a bind lands before the firing takes its mutex.
func TestSchedulePowerRunChecksStateAtFiring(t *testing.T) {
	e := newSchedEnv(t)
	maker := e.terminal(t, protocol.RunMode_Background, "")
	task := e.terminal(t, protocol.RunMode_Background, "")
	sc := e.seed(t, 1, protocol.ScheduleTaskState_Unbound, "", maker)
	conn, _ := e.agent(t, powerGrant(0, protocol.ScopeBase_Global))
	e.beforeFire = func(id string) {
		if err := e.store.Update(id, func(s *Schedule) error {
			s.State, s.TaskID = protocol.ScheduleTaskState_Bound, task
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	r, d := e.h.scheduleRun(callerFor(e.h, e.connIDOf(conn)), schedHexID(t, sc.ID))
	wantDenied(t, "run of a schedule bound after the first read", r, d, protocol.Capability_Resume|protocol.Capability_ResumeExact)
	if len(e.fires) != 0 {
		t.Fatalf("fired: %v", e.fires)
	}
}
