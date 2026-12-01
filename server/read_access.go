package server

import (
	"encoding/hex"
	"os"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// The accessors a request path reads stores through (authz gate spec §5.6).
// Each takes the gate value that admitted the read and reads only what that
// value covers; G2 (server/gate/storeaccess.go) keeps the raw reads they
// make out of request handlers.

// taskFor is the record of the task a task-bound permit was checked against
// (gate.ReadTarget); none for a permit that names no task.
func taskFor[L gate.TaskRead](h *TaskHandler, p gate.Permit[L]) (TaskEntry, bool) {
	id, ok := gate.ReadTarget(p)
	if !ok {
		return TaskEntry{}, false
	}
	return h.Tasks.Get(id)
}

// runnerOf is the registry entry of the runner t is assigned to, where t is
// the task p names (read through taskFor): a task entry read for one permit
// is no runner lookup for another.
func runnerOf[L gate.TaskRead](h *TaskHandler, p gate.Permit[L], t TaskEntry) (RunnerEntry, bool) {
	// The assignment is read through the permit again, not taken from t: a
	// TaskEntry is any value the caller built.
	cur, ok := taskFor(h, p)
	if !ok || cur.ID != t.ID {
		return RunnerEntry{}, false
	}
	return h.Registry.GetByIdentity(cur.AssignedTo)
}

// visibleTasks is every task in v, in the store's order.
func (h *TaskHandler) visibleTasks(v gate.VisibleSet) []TaskEntry {
	var out []TaskEntry
	for _, t := range h.Tasks.List(0) {
		if v.Has(t.ID) {
			out = append(out, t)
		}
	}
	return out
}

// runnersFor is the runner rows a listing shows: every registered runner, with
// its enrollment key's label, for a caller that sees every task, and none
// otherwise -- a confined caller cannot enumerate the operator's runner
// topology (hostnames, dial addresses, allowed roots; I2).
func (h *TaskHandler) runnersFor(v gate.VisibleSet) []protocol.RunnerInfo {
	if !v.All() {
		return nil
	}
	runners := h.Registry.List()
	out := make([]protocol.RunnerInfo, len(runners))
	for i, r := range runners {
		out[i] = toRunnerInfo(r)
		if r.Key != nil && h.RunnerKeys != nil {
			if rec, ok := h.RunnerKeys.Lookup(r.Key); ok {
				out[i].SetKeyLabel([]byte(rec.Label))
			}
		}
	}
	return out
}

// parentEntry is the record of the caller's parent hop, for the projected
// row (parentRow) a listing shows of it and nothing else.
func (h *TaskHandler) parentEntry(r gate.ParentRead) (TaskEntry, bool) {
	if r.Task() == "" {
		return TaskEntry{}, false
	}
	return h.Tasks.Get(r.Task())
}

// visibleTask is the record of id when it is in v.
func (h *TaskHandler) visibleTask(v gate.VisibleSet, id string) (TaskEntry, bool) {
	if !v.Has(id) {
		return TaskEntry{}, false
	}
	return h.Tasks.Get(id)
}

// shown reports whether a listing may show a row for id: a task in v, or the
// parent hop.
func shown(v gate.VisibleSet, hop gate.ParentRead, id string) bool {
	return v.Has(id) || (id != "" && id == hop.Task())
}

// descendantsFor is the descendant count of every row a listing may show.
// Each counts the records under that task, including ones the caller cannot
// see: a number, never an id.
func (h *TaskHandler) descendantsFor(v gate.VisibleSet, hop gate.ParentRead) map[string]uint32 {
	out := map[string]uint32{}
	for id, n := range h.Tasks.DescendantCounts() {
		if shown(v, hop, id) {
			out[id] = n
		}
	}
	return out
}

// schedulesFor is the schedule bound to each row a listing may show.
func (h *TaskHandler) schedulesFor(v gate.VisibleSet, hop gate.ParentRead) map[string]string {
	out := map[string]string{}
	if h.Sched == nil || h.Sched.Store == nil {
		return out
	}
	for id, sid := range h.Sched.Store.BoundIDs() {
		if shown(v, hop, id) {
			out[id] = sid
		}
	}
	return out
}

// execCountFor is how many execs run in id's worktree, for a row a listing
// may show; 0 otherwise.
func (h *TaskHandler) execCountFor(v gate.VisibleSet, hop gate.ParentRead, id string) uint16 {
	if !shown(v, hop, id) {
		return 0
	}
	return h.execs().countForTask(id)
}

// grantBase is what a grant written onto an existing task keeps of that task:
// its caps (a resume that does not re-grant them) and its spawn limits (a
// re-grant only tightens them). id is "" for a task the grant creates; found
// is false for an id with no record, which keeps nothing.
type grantBase struct {
	id                         string
	found                      bool
	caps                       protocol.Capability
	spawnDepth, maxDescendants protocol.SpawnLimit
}

func grantBaseOf(id string, t TaskEntry, found bool) grantBase {
	if !found {
		return grantBase{id: id}
	}
	return grantBase{id: id, found: true, caps: t.Capabilities, spawnDepth: t.SpawnDepth, maxDescendants: t.MaxDescendants}
}

// grantOnto is the grant base of idHex, read through the permit that admitted
// writing a grant onto it. A permit that does not name idHex reads nothing:
// the base is then an id with no record, never a fresh task.
func grantOnto[L gate.TaskRead](h *TaskHandler, p gate.Permit[L], idHex string) grantBase {
	if id, ok := gate.ReadTarget(p); !ok || id != idHex {
		return grantBase{id: idHex}
	}
	t, ok := h.Tasks.Get(idHex)
	return grantBaseOf(idHex, t, ok)
}

// boundGrantBase is the grant base of a schedule's bound task, for the grant
// a schedule stores: the schedule's own admission (schedulePower,
// scheduleReach) has checked the task's reach, and has no task-bound permit
// for a binding it leaves unchanged. Three bounds, not the record.
func (h *TaskHandler) boundGrantBase(idHex string) grantBase {
	if idHex == "" {
		return grantBase{}
	}
	t, ok := h.Tasks.Get(idHex)
	return grantBaseOf(idHex, t, ok)
}

// peekResume is the repo and kind of the task a resume permit names.
func peekResume(h *TaskHandler, p gate.Permit[gate.ResumeTarget]) (repo string, kind protocol.TaskKind, ok bool) {
	id, ok := gate.ReadTarget(p)
	if !ok {
		return "", 0, false
	}
	return h.Tasks.PeekRepo(id)
}

// boundScheduleOf is the schedule the task a permit names is bound to, ""
// for none.
func boundScheduleOf[L gate.TaskRead](h *TaskHandler, p gate.Permit[L]) string {
	id, ok := gate.ReadTarget(p)
	if !ok || h.Sched == nil || h.Sched.Store == nil {
		return ""
	}
	sid, _ := h.Sched.Store.BoundTo(id)
	return sid
}

// runnerBound reports whether a runner still holds the task a resume permit
// names (its previous run has not stopped).
func runnerBound(h *TaskHandler, p gate.Permit[gate.ResumeTarget]) bool {
	id, ok := gate.ReadTarget(p)
	return ok && h.Registry != nil && h.Registry.TaskBound(id)
}

// spawnRoomOf checks the spawn limits a creation by p would meet: its own and
// its ancestors' (spawn_limit.go). A dry run; the creation re-checks.
func (h *TaskHandler) spawnRoomOf(p gate.Principal) error {
	return h.Tasks.CheckSpawnLimits(p.Actor())
}

// ownTask is the record of the task the caller acts as: what whoami reports
// and a notify is signed with. None for the operator and for no identity.
func (h *TaskHandler) ownTask(p gate.Principal) (TaskEntry, bool) {
	a := p.Actor()
	if a.Id == ([16]byte{}) {
		return TaskEntry{}, false
	}
	return h.Tasks.Get(hex.EncodeToString(a.Id[:]))
}

// ownSpawnStatus is the caller's own descendants and spawn room.
func (h *TaskHandler) ownSpawnStatus(p gate.Principal) (uint32, protocol.SpawnLimit) {
	a := p.Actor()
	return h.Tasks.SpawnStatus(hex.EncodeToString(a.Id[:]))
}

// ownRunner is the runner the caller's own task is assigned to.
func (h *TaskHandler) ownRunner(p gate.Principal, t TaskEntry) (RunnerEntry, bool) {
	cur, ok := h.ownTask(p)
	if h.Registry == nil || !ok || cur.ID != t.ID {
		return RunnerEntry{}, false
	}
	return h.Registry.GetByIdentity(cur.AssignedTo)
}

// visibleForward is forward id when its task is in the caller's visible set.
func (h *TaskHandler) visibleForward(p gate.Principal, id uint64) (*portForward, bool) {
	pf, ok := h.pforwards().get(id)
	if !ok || !p.Visibility().Has(pf.taskIDHex) {
		return nil, false
	}
	return pf, true
}

// visibleExec is exec id when its task is in the caller's visible set.
func (h *TaskHandler) visibleExec(p gate.Principal, id uint64) (*execRun, bool) {
	e, ok := h.execs().get(id)
	if !ok || !p.Visibility().Has(e.taskIDHex) {
		return nil, false
	}
	return e, true
}

// forwardRegistered reports whether the forward by covers is still
// registered: an open checking that its own registration was not torn down
// while it waited.
func (h *TaskHandler) forwardRegistered(by gate.ForwardEnd, id uint64) bool {
	pf, ok := h.pforwards().get(id)
	return ok && by.CoversForward(forwardFacts(pf))
}

// execRegistered is forwardRegistered for an exec.
func (h *TaskHandler) execRegistered(by gate.ExecEnd, id uint64) bool {
	e, ok := h.execs().get(id)
	return ok && by.CoversExec(execFacts(e))
}

// forwardForOpen is the registration a -L connection's open names, on the
// task its Condition permit admitted. It is not checked to belong to that
// task (P3 plan, Task 3 record: kept as found).
func (h *TaskHandler) forwardForOpen(p gate.Permit[gate.Condition], id uint64) (*portForward, bool) {
	if _, ok := gate.ReadTarget(p); !ok {
		return nil, false
	}
	return h.pforwards().get(id)
}

// recordsIn is the records of task ("" = every task) whose task is in p's
// action set for bit, each with its run's end reason filled from the task
// when the record has none yet.
func (h *TaskHandler) recordsIn(p gate.Principal, bit protocol.Capability, task string) []protocol.RecordInfo {
	all, allowed := p.ActionSet(bit)
	var out []protocol.RecordInfo
	for _, info := range h.Records.List(task) {
		id := hex.EncodeToString(info.TaskId.Id[:])
		if !all && !allowed[id] {
			continue
		}
		t, ok := h.Tasks.Get(id)
		out = append(out, withRunEnd(info, t, ok))
	}
	return out
}

// recordRetention is the retention of the record of the permit's task's run.
func recordRetention[L gate.TaskRead](h *TaskHandler, p gate.Permit[L], run uint32) (forever bool, ttl time.Duration, ok bool) {
	id, ok := gate.ReadTarget(p)
	if !ok {
		return false, 0, false
	}
	return h.Records.Retention(id, run)
}

// readRecord streams the record of the permit's task's run to fn.
func readRecord[L gate.TaskRead](h *TaskHandler, p gate.Permit[L], run uint32, fn func(protocol.RecordEntry) error) error {
	id, ok := gate.ReadTarget(p)
	if !ok {
		return os.ErrNotExist
	}
	return h.Records.Read(id, run, fn)
}

// latestRecordedRun is the newest run of the permit's task with a record,
// 0 = none.
func latestRecordedRun[L gate.TaskRead](h *TaskHandler, p gate.Permit[L]) uint32 {
	id, ok := gate.ReadTarget(p)
	if !ok {
		return 0
	}
	var run uint32
	for _, info := range h.Records.List(id) {
		if info.Run > run {
			run = info.Run
		}
	}
	return run
}

// scheduleBindingOf is the schedule taskHex is bound to, read through the permit that
// admitted binding or unbinding it. admitted is false when the permit does not
// name taskHex: the caller then reads nothing and decides fail-closed.
func scheduleBindingOf[L gate.TaskRead](h *TaskHandler, p gate.Permit[L], taskHex string) (other string, bound, admitted bool) {
	if id, ok := gate.ReadTarget(p); !ok || id != taskHex || h.Sched == nil || h.Sched.Store == nil {
		return "", false, false
	}
	other, bound = h.Sched.Store.BoundTo(taskHex)
	return other, bound, true
}
