package server

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

func (f *usersFixture) operator(t *testing.T) *fakeConn {
	t.Helper()
	usersPort++
	c := &fakeConn{id: objproto.MustParseConnectionID(fmt.Sprintf("ws:127.0.0.1:%d-1", usersPort)), autoSendStreams: true}
	recordOperator(f.s.taskHandler, c.id)
	return c
}

func (f *usersFixture) reparent(t *testing.T, id, parent string) protocol.SetParentStatus {
	t.Helper()
	return sendSetParent(t, f.s.taskHandler, f.operator(t),
		protocol.SetParentRequest{TaskId: taskIDFromHex(id), ParentId: taskIDFromHex(parent)}).Status
}

// A schedule goes with the task it hangs from (spec §4.3): its owner, whether it
// may fire, and whose task it makes; one storing what a user's may not hold
// stops the move.
func TestAMovedTasksSchedulesChangeOwnerWithIt(t *testing.T) {
	f := newUsersFixture(t)
	alice := taskIDFromHex(f.alice)
	mk := func(n int, g authority.Grant) (task string, sc Schedule) {
		task = f.taskOf(t, "")
		f.s.tasks.Finish(task, 0, nil)
		sc = fireTestSchedule(n, protocol.ScheduleTaskState_PendingCreate, "")
		sc.Creator, sc.Grant = task, g
		putSchedule(t, f.s, sc)
		return task, sc
	}
	plain := authority.Grant{Caps: protocol.Capability_FileRead, Scope: authority.DefaultScope()}

	for name, g := range map[string]authority.Grant{
		"a masked bit":   {Caps: authority.UserMaskedCaps, Scope: authority.DefaultScope()},
		"a global scope": {Caps: protocol.Capability_FileRead, Scope: authority.Scope{Base: protocol.ScopeBase_Global}},
	} {
		task, sc := mk(1, g)
		if st := f.reparent(t, task, f.alice); st != protocol.SetParentStatus_OwnerRefused {
			t.Errorf("%s: %v, want owner_refused", name, st)
		}
		if !isZeroOwner(f.s.tasks.OwnerOf(task)) || !isZeroOwner(scheduleOwner(f.s.tasks, getSched(t, f.s, sc.ID))) {
			t.Errorf("%s: a refused move changed an owner", name)
		}
	}

	task, sc := mk(2, plain)
	if st := f.reparent(t, task, f.alice); st != protocol.SetParentStatus_Ok {
		t.Fatalf("move: %v", st)
	}
	if got := getSched(t, f.s, sc.ID); got.Owner != alice || scheduleOwner(f.s.tasks, got) != alice {
		t.Errorf("the schedule's owner is %x, recorded %x", scheduleOwner(f.s.tasks, got).Id, got.Owner.Id)
	}
	if n, _, _ := f.s.tasks.PruneByIDs(nil, []string{task}); n != 1 {
		t.Fatal("the creator was not pruned")
	}
	if scheduleOwner(f.s.tasks, getSched(t, f.s, sc.ID)) != alice {
		t.Error("its creator pruned, the schedule is no longer hers")
	}
	if got := f.s.fireSchedule(sc.ID, sc.NextAt, false); got != protocol.ScheduleOutcome_Fired {
		t.Fatalf("fire: %v", got)
	}
	if made := getSched(t, f.s, sc.ID).TaskID; f.s.tasks.OwnerOf(made) != alice {
		t.Error("the task it made is not hers")
	}

	_, off := mk(3, plain)
	if st := f.reparent(t, off.Creator, f.alice); st != protocol.SetParentStatus_Ok {
		t.Fatalf("move: %v", st)
	}
	f.s.tasks.Cancel(f.alice, protocol.EndReason_Cancelled, protocol.TaskID{})
	if got := f.s.fireSchedule(off.ID, off.NextAt, false); got != protocol.ScheduleOutcome_SkippedOwnerDisabled {
		t.Errorf("alice disabled: %v, want skipped_owner_disabled", got)
	}
}

func TestOnlyTheOperatorMovesATaskBetweenOwners(t *testing.T) {
	f := newUsersFixture(t)
	id := f.taskOf(t, f.bob)
	move := func(by string) error {
		_, err := f.s.tasks.SetParent(gate.TestPermit[gate.Reparent]("", 0), id, taskIDFromHex(f.alice), taskIDFromHex(by))
		return err
	}
	if err := move(f.bob); !errors.Is(err, ErrOwnerRefused) || f.s.tasks.OwnerOf(id) != taskIDFromHex(f.bob) {
		t.Errorf("by bob: %v", err)
	}
	if err := move(""); err != nil || f.s.tasks.OwnerOf(id) != taskIDFromHex(f.alice) {
		t.Errorf("by the operator: %v", err)
	}
}

// `runner serves` leaves a running task on its runner and takes an ended one's
// away: exec --host and every read of the task resolve through these two.
func TestAnEndedTaskLosesARunnerThatNoLongerServesItsOwner(t *testing.T) {
	f := newUsersFixture(t)
	h := f.s.taskHandler
	check := func(when, id string, want bool) {
		t.Helper()
		p := gate.TestPermit[gate.Condition](id, 0)
		e, _ := h.Tasks.Get(id)
		if _, ok := runnerOf(h, p, e); ok != want {
			t.Errorf("%s: runner to act on found %v, want %v", when, ok, want)
		}
		if rs, a := readRunnersOf(h, p, e); (len(rs) == 1) != want || (a == ReadOwn) != want {
			t.Errorf("%s: %d runners to read from (%v), want one %v", when, len(rs), a, want)
		}
	}
	check("ended, served", f.his.ended, true)
	hers := ed25519.PublicKey(slices.Repeat([]byte{1}, 32))
	if err := f.s.cfg.RunnerKeys.SetServes(hers, servedOwners{notOperator: true, users: []protocol.TaskID{taskIDFromHex(f.bob)}}); err != nil {
		t.Fatal(err)
	}
	check("ended, no longer served", f.his.ended, false)
	check("running, no longer served", f.his.task, true)
}

// Records pruned before their tree changed hands: each user gets back their own
// and nothing of the other's, and no parent and child end up with two owners.
func TestARestoreKeepsToItsOwner(t *testing.T) {
	f := newUsersFixture(t)
	h, s := f.s.taskHandler, f.s.tasks
	ended := func(creator string) string {
		id := f.taskOf(t, creator)
		s.Finish(id, 0, nil)
		return id
	}
	prune := func(id string) {
		t.Helper()
		if n, _, _ := s.PruneByIDs(nil, []string{id}); n != 1 {
			t.Fatalf("%s was not pruned", id[:8])
		}
	}
	parentIs := func(st *TaskStore, id, want string) {
		t.Helper()
		if e, ok := st.Get(id); !ok || e.CreatorTaskID != taskIDFromHex(want) {
			t.Errorf("%s is under %s (known %v), want %s", id[:8], hexOrRoot(e.CreatorTaskID), ok, want[:8])
		}
	}
	listed := func(c *fakeConn, id string) bool {
		h.Handle(c, restoreRequest(t, 1))
		resp := lastTaskControlResponse(t, c)
		return slices.ContainsFunc(resp.RestoreTasks().Candidates, func(r protocol.RestorableTask) bool { return hex.EncodeToString(r.TaskId.Id[:]) == id })
	}
	restore := func(c *fakeConn, id string) bool {
		h.Handle(c, restoreRequest(t, 0, taskIDFromHex(id)))
		resp := lastTaskControlResponse(t, c)
		return resp.RestoreTasks().Restored == 1
	}
	alice, bob := f.conn(t, f.alice, f.aliceKey), f.conn(t, f.bob, f.bobKey)

	// Alice's task became bob's, then was pruned.
	moved := ended(f.alice)
	if st := f.reparent(t, moved, f.bob); st != protocol.SetParentStatus_Ok {
		t.Fatal(st)
	}
	prune(moved)
	if listed(alice, moved) || restore(alice, moved) {
		t.Error("alice reaches a task that is bob's since the move")
	}
	if !listed(bob, moved) || !restore(bob, moved) {
		t.Error("control: bob does not reach it")
	}

	// p > m > c, all alice's; p becomes bob's while m is pruned.
	p := ended(f.alice)
	m := ended(p)
	c := ended(m)
	prune(m)
	if st := f.reparent(t, p, f.bob); st != protocol.SetParentStatus_Ok {
		t.Fatal(st)
	}
	if listed(bob, m) || restore(bob, m) {
		t.Error("bob reaches alice's pruned task through its old parent")
	}
	if !restore(f.operator(t), m) {
		t.Fatal("the operator could not restore it")
	}
	parentIs(s, m, f.alice)
	parentIs(s, c, m)

	// The child comes back first, while its parent, bob's by now, is pruned.
	q := ended(f.alice)
	k := ended(q)
	prune(k)
	if st := f.reparent(t, q, f.bob); st != protocol.SetParentStatus_Ok {
		t.Fatal(st)
	}
	prune(q)
	if !restore(f.operator(t), k) || !restore(f.operator(t), q) {
		t.Fatal("the operator could not restore them")
	}
	parentIs(s, k, f.alice)
	parentIs(s, q, f.bob)

	again := replayInto(t, filepath.Join(f.s.cfg.DataDir, "events.log"))
	for id, want := range map[string]string{m: f.alice, c: m, k: f.alice, q: f.bob} {
		parentIs(again, id, want)
	}
}

// Spec §5: a pin to a runner that does not serve the task's owner tells the
// operator so, and a user no more than that there is no such runner.
func TestAPinToARunnerNotServingTheOwnerIsExplainedToTheOperatorOnly(t *testing.T) {
	f := newUsersFixture(t)
	h := f.s.taskHandler
	open := func(c *fakeConn, host string) (protocol.OpenInteractiveStatus, string) {
		req := &protocol.OpenInteractiveRequest{Selector: hostSel(t, host), Kind: protocol.TaskKind_Interactive, ResumeTaskId: taskIDFromHex(f.his.ended)}
		p := pOf(h, c.id)
		resp, _ := h.handleOpenInteractive(p, p.Held(), nil, req, protocol.CallerOf(protocol.CallerKind_Unspecified), "")
		return resp.Status, string(resp.ErrorMsg)
	}
	st, msg := open(f.operator(t), "bobs")
	if st != protocol.OpenInteractiveStatus_PinnedNotFound || !strings.Contains(msg, "runner bobs is connected but does not take the tasks of user alice") {
		t.Errorf("the operator: %v %q", st, msg)
	}
	if st, msg := open(f.operator(t), "nowhere"); st != protocol.OpenInteractiveStatus_PinnedNotFound || msg != "" {
		t.Errorf("the operator, no such runner: %v %q", st, msg)
	}
	if st, msg := open(f.conn(t, f.alice, f.aliceKey), "bobs"); st != protocol.OpenInteractiveStatus_PinnedNotFound || msg != "" {
		t.Errorf("alice: %v %q", st, msg)
	}
}
