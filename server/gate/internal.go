package gate

import (
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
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
// connection that no longer carries a current runner, and the execs opened on
// such a connection.
type RunnerEnd struct {
	cid string
	ok  bool
}

func (r RunnerEnd) CoversForward(f ForwardFacts) bool { return r.ok && f.RunnerCID == r.cid }
func (r RunnerEnd) CoversExec(e ExecFacts) bool       { return r.ok && e.RunnerCID == r.cid }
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

// ResumeAuth may resume the tasks it covers: a request's resume target permit
// (ResumeBy), a schedule firing (ScheduleFire) or a decision that names an
// ended task (IssueStart from FromResumeDecision). RefuseStart is why it may
// not resume a task running st, nil when it may; the task store asks both.
type ResumeAuth interface {
	CoversResume(taskHex string) bool
	RefuseStart(st authority.AgentStart) error
	sealed()
}

type resumeBy struct{ p Permit[ResumeTarget] }

func (r resumeBy) CoversResume(taskHex string) bool { return r.p.Covers(taskHex, 0) }
func (r resumeBy) RefuseStart(st authority.AgentStart) error {
	return r.p.refuseStart(st)
}
func (resumeBy) sealed() {}

// ResumeBy is a resume target permit as what resumes the task.
func ResumeBy(p Permit[ResumeTarget]) ResumeAuth { return resumeBy{p} }

// RecordAuth may store "record this run" on the tasks it covers; taskHex ""
// is a task being created.
type RecordAuth interface {
	CoversRecord(taskHex string) bool
	sealed()
}

type recordOnBy struct{ p Permit[RecordOnClause] }

func (r recordOnBy) CoversRecord(taskHex string) bool { return r.p.Covers(taskHex, 0) }
func (recordOnBy) sealed()                            {}

// RecordOnBy is an open's record permit as what stores the record flag.
func RecordOnBy(p Permit[RecordOnClause]) RecordAuth { return recordOnBy{p} }

// RecordDefaultOn records a session that said nothing, under the server's
// own --record, for the one task the open checked it for ("" a creation).
type RecordDefaultOn struct {
	task string
	ok   bool
}

func (r RecordDefaultOn) CoversRecord(taskHex string) bool { return r.ok && taskHex == r.task }
func (RecordDefaultOn) sealed()                            {}

// RequireRecordDefault is the server's own --record for an open that says
// nothing: minted only while the server records by default and, for a resume
// (taskHex not ""), with the task in record_persist's scope -- the scope a
// recorded resume needs whoever asked for the recording.
func (p Principal) RequireRecordDefault(taskHex string) (RecordDefaultOn, bool) {
	if !p.f.RecordDefault() {
		return RecordDefaultOn{}, false
	}
	if taskHex != "" && !p.InScope(authority.RecordOnCap, taskHex) {
		return RecordDefaultOn{}, false
	}
	return RecordDefaultOn{task: taskHex, ok: true}, true
}

// TaskCreatePermit is the authority a creation without a request acts on: the
// grant the new task gets and whether it may record. A schedule firing and an
// issue's start are the two kinds; the interface is sealed, so no other
// package makes a third.
type TaskCreatePermit interface {
	Valid() bool
	CoversRecord(taskHex string) bool
	Grant() authority.Grant
	// StartAdmitted: what it starts was judged before it was minted. False =
	// the store judges it by the creator's spawn condition.
	StartAdmitted() bool
	sealed()
}

var (
	_ TaskCreatePermit = ScheduleFire{}
	_ TaskCreatePermit = IssueStart{}
)

// ScheduleFire is a schedule firing's authority: the grant, record flag and
// bound task the store holds for the schedule, read when it is minted. It
// resumes only the schedule's bound task and creates with the stored grant;
// the creator bounded that grant when the schedule was created or edited.
type ScheduleFire struct {
	stored StoredSchedule
	ok     bool
}

func (s ScheduleFire) CoversResume(taskHex string) bool {
	return s.ok && taskHex != "" && taskHex == s.stored.BoundTask
}
func (s ScheduleFire) CoversRecord(string) bool { return s.ok && s.stored.Record }
func (ScheduleFire) sealed()                    {}

// A firing starts what the schedule stores, which was judged when it was
// created or edited, and by a run by hand (agents-condition spec A11). The
// creator's present condition does not bind it, as its present grant does not.
func (s ScheduleFire) StartAdmitted() bool { return s.ok }
func (s ScheduleFire) RefuseStart(authority.AgentStart) error {
	if !s.ok {
		return errNoStart
	}
	return nil
}

// Grant is the stored grant a firing creates or resumes with.
func (s ScheduleFire) Grant() authority.Grant { return s.stored.Grant }

// Valid reports whether the firing was minted (a zero ScheduleFire acts on
// nothing).
func (s ScheduleFire) Valid() bool { return s.ok }

// FromSchedule is minted for a schedule the store holds.
func FromSchedule(f Facts, id string) (ScheduleFire, bool) {
	sc, ok := f.Schedule(id)
	if !ok {
		return ScheduleFire{}, false
	}
	return ScheduleFire{stored: sc, ok: true}, true
}

// IssueStart is the authority an issue's decision starts a task with: the grant
// computed for the decider as granter and the record flag, both fixed when it
// is minted (docs/superpowers/specs/2026-12-09-issue-tracker-design.md, D20).
// Unlike a schedule's, it is not read from a store: nothing about it persists.
// Minted by FromDecision it creates and resumes nothing; minted by
// FromResumeDecision it resumes the one task its resume target permit named
// (Amendment 4).
type IssueStart struct {
	grant  authority.Grant
	record bool
	starts func(authority.AgentStart) error // what a resume may run; nil on a creation
	resume string                           // the task it may resume, "" = none
	ok     bool
}

var _ ResumeAuth = IssueStart{}

func (s IssueStart) CoversRecord(string) bool { return s.ok && s.record }
func (s IssueStart) CoversResume(taskHex string) bool {
	return s.ok && s.resume != "" && taskHex == s.resume
}
func (IssueStart) sealed() {}

// Grant is the grant the started task is created with.
func (s IssueStart) Grant() authority.Grant { return s.grant }

// Valid reports whether the start was minted (a zero IssueStart acts on
// nothing).
func (s IssueStart) Valid() bool { return s.ok }

// FromDecision mints the start for a decision by p. It is a creation, so p
// must hold spawn (S-D17a); the caller computed g with p as granter, and
// record is whether the decider may record the new task.
func FromDecision(p Principal, g authority.Grant, record bool) (IssueStart, bool) {
	if !p.Has(protocol.Capability_Spawn) {
		return IssueStart{}, false
	}
	return IssueStart{grant: g, record: record, ok: true}, true
}

// FromResumeDecision mints the start for a decision by p that resumes an ended
// task instead of creating one: target is p's resume target check on that
// task (RequireResumeTarget), so the bit and its scope were checked there. g
// was computed with p as granter onto the target, and record is whether p may
// record the run.
func FromResumeDecision(target Permit[ResumeTarget], g authority.Grant, record bool) (IssueStart, bool) {
	id, ok := ReadTarget(target)
	if !ok {
		return IssueStart{}, false
	}
	return IssueStart{grant: g, record: record, resume: id, starts: target.refuseStart, ok: true}, true
}

// StartAdmitted is false: the store judges a decision's new task by the
// decider's spawn condition, the decider being its creator.
func (IssueStart) StartAdmitted() bool { return false }

func (s IssueStart) RefuseStart(st authority.AgentStart) error {
	if !s.ok || s.starts == nil {
		return errNoStart
	}
	return s.starts(st)
}
