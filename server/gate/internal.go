package gate

import (
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/objtrsf/objproto"
)

// An effect reached both from a request and from paths no request starts
// (a task ending, a connection closing, a runner's report) takes one of these
// sealed interfaces. Each implementation says which forwards or execs it may
// end, and the effect asks it about the one it is about to touch. The
// implementations are the request's permit (through EndForward / EndExec) and
// the internal permits below, each minted from a fact this package checks
// against Facts, never from a reason (D6). Which server functions may mint
// them is listed in callers.go and enforced by the server's guard test (G4).

// ForwardEnd may end the forwards it covers.
type ForwardEnd interface {
	CoversForward(ForwardFacts) bool
	sealed()
}

// ExecEnd may end the execs it covers.
type ExecEnd interface {
	CoversExec(ExecFacts) bool
	sealed()
}

// killForward is a KillPortForward's permit as a ForwardEnd: the one forward
// it was checked against.
type killForward struct{ p Permit[ForwardDirection] }

func (k killForward) CoversForward(f ForwardFacts) bool { return k.p.Covers(f.TaskHex, f.ID) }
func (killForward) sealed()                             {}

// EndForward is a kill's permit as what ends the forward.
func EndForward(p Permit[ForwardDirection]) ForwardEnd { return killForward{p} }

type killExec struct{ p Permit[ExecKill] }

func (k killExec) CoversExec(e ExecFacts) bool { return k.p.Covers(e.TaskHex, e.ID) }
func (killExec) sealed()                       {}

// EndExec is an exec kill's permit as what ends the exec.
func EndExec(p Permit[ExecKill]) ExecEnd { return killExec{p} }

// TaskEnd ends the forwards one run of a task registered, once that run has
// ended.
type TaskEnd struct {
	task string
	run  uint32
	ok   bool
}

func (t TaskEnd) CoversForward(f ForwardFacts) bool {
	return t.ok && f.TaskHex == t.task && f.Run == t.run
}
func (TaskEnd) sealed() {}

// OnRunEnded is minted only for a run that has ended (Facts.RunEnded): a
// resume that starts the next run before the reap does not keep the previous
// run's forwards alive.
func OnRunEnded(f Facts, taskHex string, run uint32) (TaskEnd, bool) {
	if taskHex == "" || !f.RunEnded(taskHex, run) {
		return TaskEnd{}, false
	}
	return TaskEnd{task: taskHex, run: run, ok: true}, true
}

// ConnEnd ends what one generation of a client connection registered, once
// that generation is gone.
type ConnEnd struct {
	cid objproto.ConnectionID
	gen uint64
	ok  bool
}

func (c ConnEnd) CoversForward(f ForwardFacts) bool {
	return c.ok && f.ClientCID == c.cid && f.ClientGen == c.gen
}
func (c ConnEnd) CoversExec(e ExecFacts) bool {
	return c.ok && e.ClientCID == c.cid && e.ClientGen == c.gen
}
func (ConnEnd) sealed() {}

// OnConnGone is minted only for a connection generation whose identity is no
// longer recorded: every connection that can register a forward or an exec
// has one, and its teardown forgets it before it drops what it held. A new
// connection on the same id is another generation, so its identity does not
// keep the old one's forwards and execs alive.
func OnConnGone(f Facts, cid objproto.ConnectionID, gen uint64) (ConnEnd, bool) {
	if cur, ok := f.ConnGeneration(cid); ok && cur == gen {
		return ConnEnd{}, false
	}
	return ConnEnd{cid: cid, gen: gen, ok: true}, true
}

// RunnerEnd ends the forwards whose runner-side state lived on a runner
// connection that no longer carries a current runner.
type RunnerEnd struct {
	cid string
	ok  bool
}

func (r RunnerEnd) CoversForward(f ForwardFacts) bool { return r.ok && f.RunnerCID == r.cid }
func (RunnerEnd) sealed()                             {}

// OnRunnerGone is minted only when no current runner is registered on cid:
// the connection ended (its registration is removed first) or a newer
// connection of the same runner displaced it.
func OnRunnerGone(f Facts, cid objproto.ConnectionID) (RunnerEnd, bool) {
	if f.RunnerConnCurrent(cid) {
		return RunnerEnd{}, false
	}
	return RunnerEnd{cid: cid.String(), ok: true}, true
}

// RunnerForwardReport ends one forward its own runner connection reported
// ended.
type RunnerForwardReport struct {
	cid string
	id  uint64
	ok  bool
}

func (r RunnerForwardReport) CoversForward(f ForwardFacts) bool {
	return r.ok && f.ID == r.id && f.RunnerCID == r.cid
}
func (RunnerForwardReport) sealed() {}

// OnRunnerForward is minted only when cid is the connection holding the
// forward's runner-side state: a forward id is an identifier, not an
// authorisation.
func OnRunnerForward(f Facts, cid objproto.ConnectionID, id uint64) (RunnerForwardReport, bool) {
	fw, ok := f.ForwardOf(id)
	if !ok || fw.RunnerCID == "" || fw.RunnerCID != cid.String() {
		return RunnerForwardReport{}, false
	}
	return RunnerForwardReport{cid: cid.String(), id: id, ok: true}, true
}

// RunnerExecReport ends one exec its current runner reported finished.
type RunnerExecReport struct {
	id uint64
	ok bool
}

func (r RunnerExecReport) CoversExec(e ExecFacts) bool { return r.ok && e.ID == r.id }
func (RunnerExecReport) sealed()                       {}

// OnRunnerExec is minted only when cid is the current connection of the
// runner the exec was assigned to: a displaced connection reports nothing.
func OnRunnerExec(f Facts, cid objproto.ConnectionID, id uint64) (RunnerExecReport, bool) {
	e, ok := f.ExecOf(id)
	if !ok || !f.RunnerCurrentFor(cid, e.RunnerID) {
		return RunnerExecReport{}, false
	}
	return RunnerExecReport{id: id, ok: true}, true
}

// ForwardOwner ends the one forward its registration made: the registering
// client withdrawing it by closing its control stream, while its connection
// may still be up. It is bound to the task the registration was checked
// against as well as the id, so it ends nothing on another task.
type ForwardOwner struct {
	task    string
	anyTask bool // a TestPermit's owner
	id      uint64
	ok      bool
}

func (o ForwardOwner) CoversForward(f ForwardFacts) bool {
	return o.ok && f.ID == o.id && (o.anyTask || f.TaskHex == o.task)
}
func (ForwardOwner) sealed() {}

// RegisteredBy is the owner of the forward id that a registration admitted
// by p made on p's target. An invalid p gives an owner that covers nothing.
func RegisteredBy(p Permit[Condition], forwardID uint64) ForwardOwner {
	if !p.ok || (p.target == "" && !p.anyTarget) {
		return ForwardOwner{}
	}
	return ForwardOwner{task: p.target, anyTask: p.anyTarget, id: forwardID, ok: true}
}

// ExecRollback ends the exec an open admitted by a Condition permit just
// registered, when the open cannot complete.
type ExecRollback struct {
	task string
	id   uint64
	ok   bool
}

func (r ExecRollback) CoversExec(e ExecFacts) bool {
	return r.ok && e.ID == r.id && e.TaskHex == r.task
}
func (ExecRollback) sealed() {}

// RollbackOf is the rollback of exec id, which an open admitted by p on its
// target registered.
func RollbackOf(p Permit[Condition], execID uint64) ExecRollback {
	if !p.ok || p.target == "" {
		return ExecRollback{}
	}
	return ExecRollback{task: p.target, id: execID, ok: true}
}

// CascadeFrom is a cascade's write over childHex, derived from the permit the
// SetCaps target was written under: only a strict descendant of that target,
// read from the live creator index.
func CascadeFrom(f Facts, p Permit[Regrant], childHex string) (Permit[Regrant], bool) {
	if !p.ok || p.target == "" || childHex == p.target {
		return Permit[Regrant]{}, false
	}
	descendants := map[string]bool{}
	authority.DescendantsOf(f.Children(), p.target, descendants)
	if !descendants[childHex] {
		return Permit[Regrant]{}, false
	}
	return permitFor[Regrant](childHex, 0), true
}
