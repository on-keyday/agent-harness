package gate

import (
	"encoding/hex"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Reads (spec §5.6). A request handler reads another task's record only
// through a server accessor that takes one of the values below, so it has no
// way to read a row the gate did not first admit.

// VisibleSet is the tasks a caller may see, as a closed value: a listing
// filters by it and nothing can add to it. The zero VisibleSet contains
// nothing.
type VisibleSet struct {
	all bool
	ids map[string]bool
}

// All reports whether the set is every task (the operator, a global
// visibility rank).
func (v VisibleSet) All() bool { return v.all }

// Has reports whether taskHex is in the set.
func (v VisibleSet) Has(taskHex string) bool { return v.all || v.ids[taskHex] }

// Visibility is the caller's VisibleSet, from the calculation VisibleSet's
// (all, allowed) form makes.
func (p Principal) Visibility() VisibleSet {
	all, ids := p.VisibleSet()
	return VisibleSet{all: all, ids: ids}
}

// RunnerView is which runners the caller may be told about, as a closed
// value: every runner, the ones its runner_view condition names, or none.
// Every answer that lists or describes a runner (the runner rows of a listing
// and of conns, the runners stream, a runner's trsf state and process log, an
// ambiguous open's candidates, a wait reason) asks it about each runner it
// would name, so they cannot disagree (runner-view spec D2, runner-view
// condition spec V2). It is independent of the visibility of tasks: a global
// view of tasks shows no runner without it. The zero RunnerView shows nothing.
type RunnerView struct {
	held bool
	cond *authority.Condition // nil: every runner
	// serving is nil for a caller no user owns; else whether the runner on key
	// serves the caller's user (users spec §5): one that does not is not shown.
	serving func(key []byte) bool
	owner   protocol.TaskID
}

// RunnerView is the caller's RunnerView: every runner for the operator and an
// unconditioned holder of runner_view; the runners the condition names for a
// conditioned one, none when the condition cannot be read (C7).
func (p Principal) RunnerView() RunnerView {
	if p.IsOperator() {
		return RunnerView{held: true}
	}
	// One reading of the record: the bit and its condition from two could
	// show every runner while a grant is being narrowed.
	r, ok := p.record()
	if !ok || r.Grant.Caps&authority.RunnerViewCap == 0 {
		return RunnerView{}
	}
	v := RunnerView{held: true, cond: r.Grant.Scope.CondFor(authority.RunnerViewCap)}
	if r.Owner.Id != ([16]byte{}) {
		v.owner = r.Owner
		v.serving = func(key []byte) bool { return p.f.RunnerServes(key, r.Owner) }
	}
	return v
}

// Owner is the user the caller belongs to, zero for the operator's side.
func (r RunnerView) Owner() protocol.TaskID { return r.owner }

// All reports whether every runner is shown.
func (r RunnerView) All() bool { return r.held && r.cond == nil && r.serving == nil }

// None reports whether the caller does not hold the bit, so no runner is shown.
func (r RunnerView) None() bool { return !r.held }

// Limited reports whether the bit is held under a condition, or by a user's
// task, which is shown the runners serving that user: some runners may
// be shown, and the caller is to be told that others are not.
func (r RunnerView) Limited() bool { return r.held && (r.cond != nil || r.serving != nil) }

// Shows reports whether the runner registered with key may be named or
// described. A runner without a key is shown only by All.
func (r RunnerView) Shows(key []byte) bool {
	if !r.held || (r.serving != nil && !r.serving(key)) {
		return false
	}
	return r.cond.AdmitsRunner(authority.RunnerKeyName(key))
}

// NotifyView is which notifications the caller may read, as a closed value:
// the live feed and the backlog replay both ask it about each one. The zero
// NotifyView reads nothing.
type NotifyView struct {
	held  bool
	tasks VisibleSet // notify_view's action set, not what the caller sees
}

// NotifyView is the caller's NotifyView: every notification for the operator
// and a global notify_view, else the ones from tasks in the bit's scope.
func (p Principal) NotifyView() NotifyView {
	if p.IsOperator() {
		return NotifyView{held: true, tasks: VisibleSet{all: true}}
	}
	// One reading of the record, as RunnerView's: the bit from one and the
	// scope from another could join a bit just revoked to a scope just widened.
	r, ok := p.record()
	if !ok || r.Grant.Caps&authority.NotifyViewCap == 0 {
		return NotifyView{}
	}
	if r.Grant.Scope.CondFor(authority.NotifyViewCap) != nil {
		return NotifyView{held: true} // no condition kind is this bit's: it admits nothing
	}
	all, ids := authority.ActionSet(hex.EncodeToString(p.id.task.Id[:]), r.Grant.Scope, authority.NotifyViewCap, p.f.Children())
	return NotifyView{held: true, tasks: VisibleSet{all: all, ids: ids}}
}

// Held reports whether the caller holds the bit: what joining takes. The
// scope may still cover no notification yet.
func (v NotifyView) Held() bool { return v.held }

// Shows reports whether a notification from the task sourceHex may be read.
// One from no task ("") is shown only by a view of every task.
func (v NotifyView) Shows(sourceHex string) bool {
	if sourceHex == "" {
		return v.tasks.All()
	}
	return v.tasks.Has(sourceHex)
}

// ParentRead names the caller's direct creator when that creator is outside
// the caller's visible set: the one upward hop a listing shows as a projected
// row (ListVisible's parentHex). It names exactly one task, is not in the
// VisibleSet, and is no Permit, so nothing that acts on a task accepts it.
// The zero ParentRead names no task.
type ParentRead struct{ task string }

// Task is the creator's hex id, "" for the zero ParentRead.
func (r ParentRead) Task() string { return r.task }

// Listing is the caller's VisibleSet and parent hop from one reading of its
// grant, so a list built from both cannot show the hop twice or lose it when
// the grant changes between two readings.
func (p Principal) Listing() (VisibleSet, ParentRead) {
	all, ids, parent := p.ListVisible()
	return VisibleSet{all: all, ids: ids}, ParentRead{task: parent}
}

// RedactedParent is the caller's parent hop, false when it has none: the
// operator, a global visibility rank, a task with no creator, a creator
// already visible (then its row is a full one), or a caller that holds
// nothing.
func (p Principal) RedactedParent() (ParentRead, bool) {
	_, _, parent := p.ListVisible()
	if parent == "" {
		return ParentRead{}, false
	}
	return ParentRead{task: parent}, true
}

// TaskRead marks a permit that lets its holder read the record of the task
// it was checked against. Its method is unexported, so only the markers
// below satisfy it (a Condition permit is checked against its task as well
// as its object): a permit about a schedule, a forward or a record run
// names an object that is not a task, and cannot be used to read one.
type TaskRead interface{ taskRead() }

func (Admitted) taskRead()     {}
func (ResumeTarget) taskRead() {}
func (Regrant) taskRead()      {}
func (Rekey) taskRead()        {}
func (Condition) taskRead()    {}

// RouteReach is checked against the task a direct attempt is prepared for.
func (RouteReach) taskRead() {}

// RecordSwitchClause is checked against the task whose recording it switches.
func (RecordSwitchClause) taskRead() {}

// ScheduleBind and ScheduleBinding are checked against the task a schedule
// binds or unbinds.
func (ScheduleBind) taskRead()    {}
func (ScheduleBinding) taskRead() {}

// ReadTarget is the task a TaskRead permit lets its holder read, false for
// the zero permit and for a test permit that covers every target (which
// names no task to read).
func ReadTarget[L TaskRead](p Permit[L]) (string, bool) {
	if !p.ok || p.anyTarget || p.target == "" {
		return "", false
	}
	return p.target, true
}

// RunnerReach is a bit's reach over runner bindings, as a closed value: the
// runner verbs (keys, unenroll, kick) read runner and key records through it.
// A key or runner bound to tasks is covered when every bound task is in the
// bit's action set; an unbound one only by a reach over every task, since an
// unbound runner takes any task. The zero RunnerReach covers nothing.
type RunnerReach struct {
	all     bool
	allowed map[string]bool
	ok      bool
}

// RunnerReach is bit's reach over runner bindings.
func (p Principal) RunnerReach(bit protocol.Capability) RunnerReach {
	all, allowed := p.ActionSet(bit)
	return RunnerReach{all: all, allowed: allowed, ok: true}
}

// Covers reports whether a key or runner bound to bound is in reach.
func (r RunnerReach) Covers(bound []protocol.TaskID) bool {
	if !r.ok {
		return false
	}
	if r.all {
		return true
	}
	if len(bound) == 0 {
		return false
	}
	for _, id := range bound {
		if !r.allowed[hex.EncodeToString(id.Id[:])] {
			return false
		}
	}
	return true
}

// Valid reports whether r came from a principal (the zero RunnerReach did not).
func (r RunnerReach) Valid() bool { return r.ok }

// DialReach is runner_admin's reach over dial records
// (docs/superpowers/specs/2026-12-21-runner-admin-scope-and-host-conditions-design.md):
// a record is reached through the binding of the key it dials (as RunnerReach
// reads runner_enroll), and, when the bit carries a host_set condition, only
// for candidates the condition admits. Unlike RunnerReach it keeps the
// condition instead of reaching nothing (C7): every dial verb checks its
// objects through Admits. The zero DialReach covers nothing.
type DialReach struct {
	reach RunnerReach
	cond  *authority.Condition
}

// DialReach is the caller's runner_admin reach; zero when it does not hold
// the bit.
func (p Principal) DialReach() DialReach {
	if !p.Has(protocol.Capability_RunnerAdmin) {
		return DialReach{}
	}
	all, allowed, cond := p.ConditionedActionSet(protocol.Capability_RunnerAdmin, p.f.Children())
	return DialReach{reach: RunnerReach{all: all, allowed: allowed, ok: true}, cond: cond}
}

// Covers reports whether a record on a key bound to bound is in reach, the
// condition aside.
func (d DialReach) Covers(bound []protocol.TaskID) bool { return d.reach.Covers(bound) }

// Admits reports whether the condition admits obj; true when unconditioned.
func (d DialReach) Admits(obj authority.Object) bool { return d.reach.ok && d.cond.Allows(obj) }

// Conditioned reports whether runner_admin carries a condition here.
func (d DialReach) Conditioned() bool { return d.cond != nil }

// Unrestricted reports a reach over every task with no condition: what a
// single server dial-runner, which names no key, needs (R9).
func (d DialReach) Unrestricted() bool { return d.reach.ok && d.reach.all && d.cond == nil }

// MaintReach is runner_maint's reach over runners' machines
// (docs/superpowers/specs/2026-12-22-runner-maint-bit-design.md §5): a runner
// whose key the bit's runner_op_set condition names is reached whatever the
// scope; any other through its key's binding, as RunnerReach reads
// runner_enroll, when the bit is unconditioned or the condition holds an entry
// for any runner. Like DialReach it keeps the condition, so every caller asks
// Admits for the operation. The zero MaintReach covers nothing.
type MaintReach struct {
	reach RunnerReach
	cond  *authority.Condition
}

// MaintReach is the caller's runner_maint reach; zero when it does not hold
// the bit.
func (p Principal) MaintReach() MaintReach {
	if !p.Has(protocol.Capability_RunnerMaint) {
		return MaintReach{}
	}
	all, allowed, cond := p.ConditionedActionSet(protocol.Capability_RunnerMaint, p.f.Children())
	return MaintReach{reach: RunnerReach{all: all, allowed: allowed, ok: true}, cond: cond}
}

// Valid reports whether m came from a holder of runner_maint.
func (m MaintReach) Valid() bool { return m.reach.ok }

// Everything reports a reach that covers every runner by its scope.
func (m MaintReach) Everything() bool {
	return m.reach.ok && m.reach.all && len(m.cond.ScopedRunnerOps()) > 0
}

// named and scoped are the operations admitted on the runner key (nil for a
// runner that registered without one) by naming it, and through the scope.
func (m MaintReach) named(key []byte) []string {
	if !m.reach.ok || len(key) == 0 {
		return nil
	}
	return m.cond.NamedRunnerOps(authority.RunnerKeyName(key))
}

func (m MaintReach) scoped(bound []protocol.TaskID) []string {
	if !m.reach.Covers(bound) {
		return nil
	}
	return m.cond.ScopedRunnerOps()
}

// Covers reports whether the runner on key, bound to bound, is in reach for
// some operation.
func (m MaintReach) Covers(key []byte, bound []protocol.TaskID) bool {
	return len(m.named(key)) > 0 || len(m.scoped(bound)) > 0
}

// Admits reports whether the operation name may be run on the machine of the
// runner on key, bound to bound.
func (m MaintReach) Admits(key []byte, bound []protocol.TaskID, name string) bool {
	return authority.AdmitsOp(m.named(key), name) || authority.AdmitsOp(m.scoped(bound), name)
}

// MayName reports whether a grant this reach's holder writes may name key: it
// reaches every runner, or its own condition names that key. What the grant
// may then hold is authority.Attenuate's.
func (m MaintReach) MayName(key []byte) bool {
	return m.Everything() || len(m.named(key)) > 0
}
