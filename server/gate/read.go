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

// RunnerView is whether the caller may be told about runners, as a closed
// value: every answer that lists or describes a runner (the runner rows of a
// listing and of conns, the runners stream, a runner's trsf state and process
// log, an ambiguous open's candidates, a wait reason) reads it, so they cannot
// disagree (runner-view spec D1, D2). It is independent of the visibility of
// tasks: a global view of tasks shows no runner without it. The zero
// RunnerView sees nothing.
type RunnerView struct{ sees bool }

// RunnerView is the caller's RunnerView: the operator and a holder of
// runner_view see every runner.
func (p Principal) RunnerView() RunnerView {
	return RunnerView{sees: p.Has(authority.RunnerViewCap)}
}

// Sees reports whether runners may be shown.
func (r RunnerView) Sees() bool { return r.sees }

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
