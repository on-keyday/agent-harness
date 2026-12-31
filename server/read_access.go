package server

import (
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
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
	return h.Registry.lastRunner(cur)
}

// readRunnersOf is the runners a READ-ONLY query about the task p names is
// sent to: its assigned runner while that is connected (ReadOwn), else every
// runner an unflagged resume would place it on (Registry.ReadCandidates,
// pillar B spec Amendment 2; ReadOther). None is ReadOffline. More than
// readFanoutMax is ReadAmbiguous, and so is a task read in the repo itself
// (no worktree) whose candidates are on more than one host: that directory
// holds each host's own sessions and checkout, which a runner on another host
// would return as the task's (operator, 2026-12-11). Every read relayed to a
// runner about a task resolves here — transcripts, git, file ls and the
// reading file directions — and nothing else may: runnerOf is for requests
// that write or run. A task that has not run (queued, or resumed and not yet
// placed) names no runner and has nothing to read.
func readRunnersOf[L gate.TaskRead](h *TaskHandler, p gate.Permit[L], t TaskEntry) ([]RunnerEntry, ReadAnswer) {
	cur, ok := taskFor(h, p)
	if !ok || cur.ID != t.ID || cur.AssignedTo.IsZero() {
		return nil, ReadOffline
	}
	if own, ok := h.Registry.lastRunner(cur); ok && own.Conn != nil {
		return []RunnerEntry{own}, ReadOwn
	}
	cands := h.Registry.ReadCandidates(cur)
	switch {
	case len(cands) == 0:
		return nil, ReadOffline
	case len(cands) > readFanoutMax:
		return nil, ReadAmbiguous
	case readsRepoItself(cur, cands) && hostCount(cands) > 1:
		return nil, ReadAmbiguous
	}
	return cands, ReadOther
}

// readRunnerOf is readRunnersOf for a read that one runner answers whole (git,
// file ls, pull): several candidates are ReadAmbiguous, since two runners'
// answers for one task could not be merged or told apart.
func readRunnerOf[L gate.TaskRead](h *TaskHandler, p gate.Permit[L], t TaskEntry) (RunnerEntry, ReadAnswer) {
	rs, a := readRunnersOf(h, p, t)
	switch {
	case len(rs) > 1:
		return RunnerEntry{}, ReadAmbiguous
	case len(rs) == 0:
		return RunnerEntry{}, a
	}
	return rs[0], a
}

// readsRepoItself reports whether t is read in its repo rather than in a
// worktree of its own: its recorded mode says no worktree, or, with none
// recorded, any candidate's mode for the repo does (or is unknown: a runner
// from before per-root modes), since that runner then reads the repo.
func readsRepoItself(t TaskEntry, cands []RunnerEntry) bool {
	if m := t.recordedMode(); m != nil {
		return m.NoWorktree
	}
	for _, c := range cands {
		if m, ok := c.rootMode(t.RepoPath); !ok || m.NoWorktree() {
			return true
		}
	}
	return false
}

// hostCount is how many hosts cands are on: one per enrolled key and
// hostname. A runner whose host is not known (test wiring) counts as a host
// of its own.
func hostCount(cands []RunnerEntry) int {
	seen := map[string]bool{}
	n := 0
	for _, c := range cands {
		h := c.Host()
		if !h.Known() {
			n++
			continue
		}
		k := string(h.Key) + "\x00" + h.Hostname
		if !seen[k] {
			seen[k] = true
			n++
		}
	}
	return n
}

// answeredBy is the ReadRunnerAnswer a read's response carries: other_runner
// and the runners asked when the named runner was not the one asked.
func answeredBy(a ReadAnswer, asked ...RunnerEntry) protocol.ReadRunnerAnswer {
	var r protocol.ReadRunnerAnswer
	if a != ReadOther {
		return r
	}
	r.SetOtherRunner(true)
	ids := make([]protocol.RunnerID, len(asked))
	for i, e := range asked {
		ids[i] = e.Identity
	}
	r.SetAsked(ids)
	return r
}

// withholdAsked zeroes the runners an answer names that the caller's runner
// view does not show: it is told how many were asked and not which (runner-view
// spec §5.2). Every read's response passes through it before it is sent. The
// key is the one the identity registered with, which the registry keeps after
// the runner is gone; one it does not know is withheld from a limited view.
func (h *TaskHandler) withholdAsked(rv gate.RunnerView, a *protocol.ReadRunnerAnswer) {
	if rv.All() {
		return
	}
	for i, id := range a.Asked {
		if !rv.Shows(h.runnerKeyOf(id)) {
			a.Asked[i] = protocol.RunnerID{}
		}
	}
}

// showsEach reports whether rv shows every one of rs: the test of an answer
// that rests on all of them and is wrong or telling about the rest when it
// names some.
func showsEach(rv gate.RunnerView, rs []RunnerEntry) bool {
	return !slices.ContainsFunc(rs, func(r RunnerEntry) bool { return !rv.Shows(r.Key) })
}

// runnerConnShown reports whether rv shows the runner registered on cid. A
// connection no runner is registered on is not shown to a limited view.
func (h *TaskHandler) runnerConnShown(rv gate.RunnerView, cid objproto.ConnectionID) bool {
	if rv.All() {
		return true
	}
	e, ok := h.Registry.Get(cid)
	return ok && rv.Shows(e.Key)
}

// runnerKeyOf is the enrollment key the runner identity id registered with
// since the server started, connected or not; nil when unknown.
func (h *TaskHandler) runnerKeyOf(id protocol.RunnerID) []byte {
	host, ok := h.Registry.HostOf(id)
	if !ok {
		return nil
	}
	return host.Key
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

// runnersFor is the runner rows a listing shows: every registered runner the
// caller's runner view shows, with its enrollment key's label, whatever its
// visibility of tasks (runner-view spec D1, D3). A row also names other
// runners, its updater and its relay: those the view does not show are left
// out of it (runner-view condition spec V4).
func (h *TaskHandler) runnersFor(rv gate.RunnerView) []protocol.RunnerInfo {
	out, _ := h.runnersAndOrdersFor(rv)
	return out
}

// runnersAndOrdersFor is runnersFor with each row's BuildOrder beside it, in
// the rows' order (ListResultBody.runner_build_orders): what the runner's
// hello carried, stamped 0 for a runner whose hello carried none.
func (h *TaskHandler) runnersAndOrdersFor(rv gate.RunnerView) ([]protocol.RunnerInfo, []protocol.BuildOrder) {
	if rv.None() {
		return nil, nil
	}
	every := h.Registry.List()
	var keys []RunnerKeyRecord
	if h.RunnerKeys != nil {
		keys = h.RunnerKeys.List() // the labels it looks up below, whole, for the updaters
	}
	// Over every runner: a machine's updater is what it is whether or not the
	// caller is shown it.
	rows := maintUpdaterRows(every, keys)
	var runners []RunnerEntry
	for _, r := range every {
		if rv.Shows(r.Key) {
			runners = append(runners, r)
		}
	}
	out := make([]protocol.RunnerInfo, len(runners))
	orders := make([]protocol.BuildOrder, len(runners))
	for i, r := range runners {
		out[i] = toRunnerInfo(r)
		out[i].Serves = h.Registry.serves(r.Key).shownTo(rv.Owner())
		if !r.LinkVia.IsZero() && !rv.Shows(h.runnerKeyOf(r.LinkVia)) {
			out[i].LinkVia = protocol.RunnerID{}
		}
		if r.BuildOrder != nil {
			orders[i] = *r.BuildOrder
		}
		if r.Key != nil && h.RunnerKeys != nil {
			if rec, ok := h.RunnerKeys.Lookup(r.Key); ok {
				out[i].SetKeyLabel([]byte(rec.Label))
			}
		}
		if r.Key != nil {
			row, hasRow := rows[hex.EncodeToString(r.Key)]
			records := h.maintRecords(r.Key)
			if hasRow || len(records) > 0 {
				var info protocol.MaintenanceInfo
				if hasRow {
					// The operations are this machine's; the updater is
					// another runner's name.
					if rv.Shows(row.updater.Key) {
						info.SetUpdaterPresent(true)
						info.SetUpdater(keyUser(row.updater))
					}
					info.SetOps(maintOps(row.entries))
				}
				info.SetRecords(records)
				out[i].SetMaintenancePresent(true)
				out[i].SetMaintenance(info)
			}
			// The fields of runner update, for clients from before
			// maintenance operations: the updater when it offers "update".
			if hasRow && rv.Shows(row.updater.Key) {
				for _, x := range row.entries {
					if x.Name == protocol.DefaultMaintenanceName {
						out[i].SetUpdaterPresent(true)
						out[i].SetUpdater(keyUser(row.updater))
						break
					}
				}
			}
			if rec, ok := h.lastUpdate(r.Key); ok {
				out[i].SetLastUpdatePresent(true)
				out[i].SetLastUpdate(rec)
			}
		}
	}
	return out, orders
}

// notServedRefusal tells the operator that every connected runner sel names is
// passed over because it does not take the tasks of t's owner (users spec §5).
// A caller that belongs to a user gets false, and so the answer for no runner.
func (h *TaskHandler) notServedRefusal(p gate.Principal, sel protocol.RunnerSelector, t placedTask) (string, bool) {
	if h.actorHasOwner(p) || !h.Registry.selectedNotServing(sel, t) {
		return "", false
	}
	whose := "the operator's tasks"
	if !isZeroOwner(t.owner) {
		whose = "the tasks of user " + h.Tasks.UserName(t.owner)
	}
	return "runner " + sel.Target() + " is connected but does not take " + whose + " (runner serves changes that)", true
}

// lacksRootRefusal is why an open or a schedule naming runners finds no
// candidate when the runners the selector picks are connected and none has
// repo as a root (runnersLackingRoot): "runner <target> is connected but does
// not serve <repo>". The runner is named by the caller's own selector; the
// roots those runners do serve are added only when the caller's runner view
// shows every one of them: the roots of some would read as all of them. ok is
// false when the selector is any or picks no connected runner that would take
// t — pinned_not_found's case.
// Asked only once Candidates found none for repo.
func (h *TaskHandler) lacksRootRefusal(p gate.Principal, sel protocol.RunnerSelector, repo string, t placedTask) (string, bool) {
	picked := h.runnersLackingRoot(sel, t)
	if len(picked) == 0 {
		return "", false
	}
	msg := "runner " + sel.Target() + " is connected but does not serve " + repo
	if showsEach(p.RunnerView(), picked) {
		var roots []string
		seen := map[string]bool{}
		for _, r := range picked {
			for _, root := range r.AllowedRoots {
				if !seen[root] {
					seen[root] = true
					roots = append(roots, root)
				}
			}
		}
		if len(roots) == 0 {
			msg += " (it serves no root)"
		} else {
			msg += " (its roots: " + strings.Join(roots, ", ") + ")"
		}
	}
	return msg, true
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

// issuesFor is the issue whose decision started each row a listing may show.
func (h *TaskHandler) issuesFor(v gate.VisibleSet, hop gate.ParentRead) map[string]string {
	out := map[string]string{}
	if h.Issues == nil || h.Issues.Store == nil {
		return out
	}
	for task, issue := range h.Issues.Store.TaskIssueIDs() {
		if shown(v, hop, task) {
			out[task] = issue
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
	scope                      authority.Scope // read only to bound caps added over it and the conditions and ranges a written scope changes
	spawnDepth, maxDescendants protocol.SpawnLimit
	owner                      protocol.TaskID // the user it belongs to, zero for the operator
}

func grantBaseOf(id string, t TaskEntry, found bool) grantBase {
	if !found {
		return grantBase{id: id}
	}
	return grantBase{id: id, found: true, caps: t.Capabilities, scope: t.Scope, spawnDepth: t.SpawnDepth, maxDescendants: t.MaxDescendants, owner: t.Owner}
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

// scheduleOf is the schedule a ScheduleReadable permit names.
func scheduleOf[L gate.ScheduleReadable](h *TaskHandler, p gate.Permit[L]) (Schedule, bool) {
	id, ok := gate.ReadSchedule(p)
	if !ok || h.Sched == nil || h.Sched.Store == nil {
		return Schedule{}, false
	}
	return h.Sched.Store.Get(id)
}

// readableSchedules is every schedule p may read, in the store's order.
func (h *TaskHandler) readableSchedules(p gate.Principal) []Schedule {
	var out []Schedule
	for _, sc := range h.Sched.Store.List() {
		if p.ScheduleReadable(scheduleTarget(sc)) {
			out = append(out, sc)
		}
	}
	return out
}

// boundTaskStatus is the status of the task sc is bound to, for a schedule p
// may read (F7 of the spec's §6.2: the bound task need not be visible).
func (h *TaskHandler) boundTaskStatus(p gate.Principal, sc Schedule) (protocol.TaskStatus, bool) {
	if sc.State != protocol.ScheduleTaskState_Bound || !p.ScheduleReadable(scheduleTarget(sc)) {
		return 0, false
	}
	t, ok := h.Tasks.Get(sc.TaskID)
	return t.Status, ok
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

// tappableForward is forward id when its task is in the scope of the caller's
// forward_tap. What the caller sees of tasks is not asked (operator,
// 2026-12-25). An id outside that scope is false like an unknown one: ids come
// from a dense next++ counter, so the two must not be told apart.
func (h *TaskHandler) tappableForward(p gate.Principal, id uint64) (*portForward, bool) {
	pf, ok := h.pforwards().get(id)
	if !ok || !p.InScope(requiredCentral(protocol.TaskControlKind_OpenForwardTap), pf.taskIDHex) {
		return nil, false
	}
	return pf, true
}

// tappableExec is tappableForward for an exec and exec_tap.
func (h *TaskHandler) tappableExec(p gate.Principal, id uint64) (*execRun, bool) {
	e, ok := h.execs().get(id)
	if !ok || !p.InScope(requiredCentral(protocol.TaskControlKind_OpenExecTap), e.taskIDHex) {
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

// forwardForOpen is the registration a -L connection's open names, when it
// is the registration of the task the open's Condition permit admitted: a
// connection is counted and tapped on its own task's forward only (F13, D19).
func (h *TaskHandler) forwardForOpen(p gate.Permit[gate.Condition], id uint64) (*portForward, bool) {
	target, ok := gate.ReadTarget(p)
	if !ok {
		return nil, false
	}
	pf, ok := h.pforwards().get(id)
	if !ok || pf.taskIDHex != target {
		return nil, false
	}
	return pf, true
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

// reachableRunnerKeys is every enrolled key r covers, in the store's order.
func (h *TaskHandler) reachableRunnerKeys(r gate.RunnerReach) []RunnerKeyRecord {
	var out []RunnerKeyRecord
	for _, rec := range h.RunnerKeys.List() {
		if r.Covers(rec.Bound) {
			out = append(out, rec)
		}
	}
	return out
}

// reachableRunnerKey is the enrolled key prefix names among those r covers:
// a key out of reach can neither be named nor make a prefix ambiguous.
func (h *TaskHandler) reachableRunnerKey(r gate.RunnerReach, prefix string) (RunnerKeyRecord, error) {
	return h.RunnerKeys.ResolveIn(prefix, func(rec RunnerKeyRecord) bool { return r.Covers(rec.Bound) })
}

// reachableRunners is every connected runner whose binding r covers.
func (h *TaskHandler) reachableRunners(r gate.RunnerReach) []RunnerEntry {
	var out []RunnerEntry
	for _, e := range h.Registry.List() {
		if r.Covers(e.boundTaskIDs()) {
			out = append(out, e)
		}
	}
	return out
}

// liveTasksInRoot is how many live tasks the runner on cid has in root, a
// runner r covers; 0 for one it does not. The number only, whether or not the
// caller sees the tasks: it is about the runner it may change.
func (h *TaskHandler) liveTasksInRoot(r gate.RunnerReach, cid objproto.ConnectionID, root string) int {
	n := 0
	for _, e := range h.reachableRunners(r) {
		if e.ID != cid {
			continue
		}
		for id := range e.ActiveTasks {
			if t, ok := h.Tasks.Get(id); ok && protocol.RootMatches(root, t.RepoPath) {
				n++
			}
		}
	}
	return n
}

// maintRunners is what a maintenance request reads: the connected runners m
// reaches, every connected runner and every enrolled key. The last two are for
// what the caller does not choose and its answer must not depend on: the
// updater, which a roots file names, and the live tasks a restart ends
// (runner-maint-bit spec §5). Nothing for a caller without the bit.
func (h *TaskHandler) maintRunners(m gate.MaintReach) (reached, every []RunnerEntry, keys []RunnerKeyRecord) {
	if !m.Valid() {
		return nil, nil, nil
	}
	every = h.Registry.List()
	for _, e := range every {
		if m.Covers(e.Key, e.boundTaskIDs()) {
			reached = append(reached, e)
		}
	}
	if h.RunnerKeys != nil {
		keys = h.RunnerKeys.List()
	}
	return reached, every, keys
}

// runnerNamer turns a runner entry of a grant condition p writes, an
// enrollment label or the first 8-63 hex of a key, into the key. It looks only
// among the keys p may name, so a task learns nothing about the others: a name
// outside them answers as one that does not exist. A label and a prefix are
// one search, so a label spelled like another key's prefix is ambiguous rather
// than preferred. The kind says which keys p may name: a runner_op_set's from
// its runner_maint reach, a runner_set's from its runner view.
func (h *TaskHandler) runnerNamer(p gate.Principal) authority.RunnerNamer {
	return func(kind protocol.ConditionKind, text string) ([]byte, error) {
		mayName := p.MaintReach().MayName
		if kind == protocol.ConditionKind_RunnerSet {
			mayName = p.RunnerView().Shows
		}
		prefix := strings.ToLower(text)
		var hits [][]byte
		if h.RunnerKeys != nil {
			for _, rec := range h.RunnerKeys.List() {
				if !mayName(rec.Key) {
					continue
				}
				if rec.Label == text || (len(text) >= 8 && strings.HasPrefix(hex.EncodeToString(rec.Key), prefix)) {
					hits = append(hits, rec.Key)
				}
			}
		}
		switch len(hits) {
		case 1:
			return hits[0], nil
		case 0:
			return nil, fmt.Errorf("no enrolled runner key you may name has the label or key prefix %q", text)
		}
		return nil, fmt.Errorf("%d enrolled runner keys match %q by label or key prefix; name one by more of its key (runner keys --json prints it whole)", len(hits), text)
	}
}

// runnerConnected reports whether runner connection cid, admitted through r,
// is still registered.
func (h *TaskHandler) runnerConnected(r gate.RunnerReach, cid objproto.ConnectionID) bool {
	if !r.Valid() {
		return false
	}
	_, ok := h.Registry.Get(cid)
	return ok
}

// runnerKeyForDial is the enrolled key a dial record names, among the keys
// d covers (runner_admin by scope, R1): a key out of reach can neither be
// named nor make a prefix ambiguous, and answers as unknown (R11).
func (h *TaskHandler) runnerKeyForDial(d gate.DialReach, prefix string) (RunnerKeyRecord, error) {
	return h.RunnerKeys.ResolveIn(prefix, func(rec RunnerKeyRecord) bool { return d.Covers(rec.Bound) })
}

// dialRecordInReach reports whether d reaches rec: its key's binding is
// covered and, under a condition, the record is not relayed and
// every candidate is admitted. A
// record whose key is no longer enrolled is reached only by an unrestricted
// holder, as an unbound key would be. One predicate for add's relay, ls and
// rm, so a record the caller may add is one it can list and remove.
func (h *TaskHandler) dialRecordInReach(d gate.DialReach, rec RunnerDialRecord) bool {
	key, ok := h.RunnerKeys.Lookup(rec.Key)
	if !ok {
		return d.Unrestricted()
	}
	if !d.Covers(key.Bound) {
		return false
	}
	if d.Conditioned() {
		// A relayed record is outside every condition, as add refuses it (R10).
		if rec.ViaRecord != 0 {
			return false
		}
		for _, c := range rec.Candidates {
			obj, ok := dialCandidateObject(c)
			if !ok || !d.Admits(obj) {
				return false
			}
		}
	}
	return true
}

// dialCandidateObject is the object a runner_admin condition is checked
// against for one candidate: its canonical host (a name, or an address,
// R13-R15) and port. A host with no canonical form is admitted only by a pair
// naming every host (authority.AnyHost). False for a candidate that does not
// parse, which no condition admits.
func dialCandidateObject(text string) (authority.Object, bool) {
	host, port, _, err := connauth.CandidateHostPort(text)
	if err != nil {
		return authority.Object{}, false
	}
	return authority.HostPortObject(host, port), true
}

// runnerForHostLog is the runner a host log request naming rid is sent to
// (Registry.ReadRunner): rid while it is connected, else the one connected
// runner on the host rid ran on, which writes the same log. host_log's
// central bit covers every runner, so p must hold it.
func (h *TaskHandler) runnerForHostLog(p gate.Principal, rid protocol.RunnerID) (RunnerEntry, ReadAnswer) {
	// The log names the runner's host and roots, so it is a runner answer as
	// well: one the caller's runner view does not show reads as unknown
	// (runner-view spec §5.2).
	rv := p.RunnerView()
	if !p.Has(requiredCentral(protocol.TaskControlKind_HostLog)) || rv.None() {
		return RunnerEntry{}, ReadOffline
	}
	// Where rid ran: as it registered since the server started, else as a
	// task assigned to it recorded it (a task outlives a server restart; the
	// registry's memory does not). An identity is one process, so every such
	// record names the same host. Only the host is read off the task.
	host, ok := h.Registry.HostOf(rid)
	if !ok {
		for _, t := range h.Tasks.List(0) {
			if t.AssignedTo == rid && t.AssignedHost.Known() {
				host = t.AssignedHost
				break
			}
		}
	}
	e, ans := h.Registry.ReadRunner(rid, host)
	// The host decides, before the answer is looked at: ambiguous is an answer
	// about runners on it too. A runner that is not connected and left no
	// record of its host has no key to show, and reads as unknown as well.
	key := []byte(host.Key)
	if ans == ReadOwn || ans == ReadOther {
		key = e.Key
	}
	if !rv.Shows(key) {
		return RunnerEntry{}, ReadOffline
	}
	return e, ans
}

// actionDefinitions is every action definition, for the action_list request
// c the router admitted: a definition is server configuration, which every
// caller the list's clause admits (action_admin or exec_run) may read whole.
func (h *TaskHandler) actionDefinitions(c *call) []protocol.ActionRecord {
	if h.Actions == nil || c.Req().Header.Kind != protocol.TaskControlKind_ActionList {
		return nil
	}
	return h.Actions.List()
}

// actionFor is the definition an exec names, for the open the router
// admitted on its target (an OpenExecRun admission).
func (h *TaskHandler) actionFor(admitted gate.TaskPermit, id [16]byte) (protocol.ActionRecord, bool) {
	target, ok := gate.ReadTarget(admitted)
	if !ok || !admitted.Covers(target, uint64(protocol.TaskControlKind_OpenExecRun)) || h.Actions == nil {
		return protocol.ActionRecord{}, false
	}
	return h.Actions.Get(id)
}

// actionHolders is every task and schedule whose grant names action id, for
// an edit of it by a caller holding action_admin (F8 of the spec's §6.2:
// counted over every task and schedule, seen or not). false when the caller
// does not hold it (revoked since dispatch): the edit is then refused.
func (h *TaskHandler) actionHolders(p gate.Principal, id [16]byte) ([]TaskEntry, []Schedule, bool) {
	if !p.Has(requiredCentral(protocol.TaskControlKind_ActionPut)) {
		return nil, nil, false
	}
	var tasks []TaskEntry
	for _, t := range h.Tasks.List(0) {
		if t.Scope.NamesAction(id) {
			tasks = append(tasks, t)
		}
	}
	var schedules []Schedule
	if h.Sched != nil && h.Sched.Store != nil {
		for _, sc := range h.Sched.Store.List() {
			if sc.Grant.Scope.NamesAction(id) {
				schedules = append(schedules, sc)
			}
		}
	}
	return tasks, schedules, true
}

// runnerOnRoute is the connected runner id for a caller who may name a
// data-plane route to it: the operator, or the holder of a capability that
// names one over a task running there (gate.Principal.RequireRoute).
func (h *TaskHandler) runnerOnRoute(p gate.Principal, id protocol.RunnerID) (RunnerEntry, bool) {
	e, ok := h.Registry.GetByIdentity(id)
	if !ok || id.IsZero() {
		return RunnerEntry{}, false
	}
	if p.IsOperator() {
		return e, true
	}
	for task := range e.ActiveTasks {
		if _, ok := p.RequireRoute(task); ok {
			return e, true
		}
	}
	return RunnerEntry{}, false
}

// observingRunners are the runners whose owner offers them as observers of a
// direct attempt, one per address, in a fixed order. except is the attempt's
// own runner, which pathObservers treats apart. No reach is asked: the address is
// in a roots file to be told to whoever may begin an attempt.
func (h *TaskHandler) observingRunners(except protocol.RunnerID) []RunnerEntry {
	var out []RunnerEntry
	for _, e := range h.Registry.List() {
		if e.DirectSocket && e.Observer != "" && e.Conn != nil && e.Identity != except {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b RunnerEntry) int {
		return strings.Compare(a.Observer+a.Identity.Hex(), b.Observer+b.Identity.Hex())
	})
	return slices.CompactFunc(out, func(a, b RunnerEntry) bool { return a.Observer == b.Observer })
}

// directForwardOf is the forward id when conn registered it with route direct.
func (h *TaskHandler) directForwardOf(conn ConnHandle, id uint64) (*portForward, bool) {
	pf, ok := h.pforwards().get(id)
	if !ok || pf.route != protocol.DataPlaneRoute_Direct || pf.clientCID != conn.ConnectionID() || pf.clientGen != h.connGenFor(conn) {
		return nil, false
	}
	return pf, true
}
