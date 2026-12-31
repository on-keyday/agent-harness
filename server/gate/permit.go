package gate

import (
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Permit is the gate's word that one lookup-decided requirement was checked,
// for one target (and object, when the requirement is about one). L is a
// marker naming the requirement, so an effect states in its signature which
// check must have run before it, and a permit for a different requirement
// does not compile there. Only this package makes a valid Permit: the server
// gets one from a Call's Require method, and the effect checks Covers against
// the object it is about to touch (spec §5.4). The zero Permit covers nothing.
type Permit[L any] struct {
	target    string
	object    uint64
	topic     string // the board topic a board permit covers; "" for none
	anyTarget bool
	anyObject bool
	anyTopic  bool
	ok        bool
	// starts judges what a resume under this permit will run (ResumeTarget
	// only); nil admits nothing unless anyStart, a TestPermit's.
	starts   func(authority.AgentStart) error
	anyStart bool
}

// Covers reports whether the permit was checked against target and object.
// A permit about a whole task covers object 0.
func (p Permit[L]) Covers(target string, object uint64) bool {
	return p.ok && (p.anyTarget || p.target == target) && (p.anyObject || p.object == object)
}

// Target is the task hex the permit was checked against ("" for one that
// covers every target, or none).
func (p Permit[L]) Target() string { return p.target }

// Object is the object the permit was checked against (a forward, exec or
// record run), so an effect acts on that one rather than resolving it again.
func (p Permit[L]) Object() uint64 { return p.object }

// CoversTopic reports whether the permit was checked against this board
// topic. The empty topic is a topic like any other here: the board answers
// for it, as it did before the permits.
func (p Permit[L]) CoversTopic(topic string) bool {
	return p.ok && (p.anyTopic || p.topic == topic)
}

// refuseStart is why a resume under the permit may not run st.
func (p Permit[L]) refuseStart(st authority.AgentStart) error {
	switch {
	case p.ok && p.starts != nil:
		return p.starts(st)
	case p.ok && p.anyStart:
		return nil
	}
	return errNoStart
}

func permitFor[L any](target string, object uint64) Permit[L] {
	return Permit[L]{target: target, object: object, ok: true}
}

// TestPermit is for tests that call an effect as setup. "" covers every
// target and 0 every object. The server's guard test (G4) refuses a call to
// it from any non-test server file.
func TestPermit[L any](target string, object uint64) Permit[L] {
	return Permit[L]{target: target, object: object, anyTarget: target == "", anyObject: object == 0, ok: true, anyStart: true}
}

// TestTopicPermit is TestPermit for a board permit: "" covers every actor and
// every topic. The server's guard test (G4) refuses a call to it from any
// non-test server file.
func TestTopicPermit[L any](actor, topic string) Permit[L] {
	return Permit[L]{target: actor, topic: topic, anyTarget: actor == "", anyObject: true, anyTopic: topic == "", ok: true}
}

// Markers named after the later requirement (authority.LaterID) they
// discharge.
type (
	ForwardDirection struct{}
	RecordRetention  struct{}
	ScheduleBinding  struct{}
	// ScheduleState: the power a schedule's state needs (SchedulePower,
	// ScheduleRunPower) was held, for the schedule it names.
	ScheduleState struct{}
	// RouteReach: a capability that names a data-plane route was held over the
	// task (Principal.RequireRoute).
	RouteReach struct{}
	// BoardReach: the acting task may publish on the topic (agentboard's
	// Publishable / PublishableBy), or the caller is the operator.
	BoardReach struct{}
	// GrantReach: the acting task may hand out publishing on the topic
	// (agentboard's GrantableBy), or the caller is the operator.
	GrantReach struct{}
)

// Markers for the clauses a route defers to its handler (D11): the handler
// obtains the permit through RequireClause where it checks the clause today.
type (
	ControlSeatClause    struct{}
	RecordOnClause       struct{}
	RecordKeepClause     struct{}
	RecordSwitchClause   struct{}
	ScheduleSpawnClause  struct{}
	ScheduleResumeClause struct{}
	IssueReadClause      struct{}
	IssueLandedClause    struct{}
)

// ClauseMarker is a deferred clause's marker. Its method is unexported, so
// only the markers above satisfy it.
type ClauseMarker interface{ clauseID() authority.ClauseID }

func (ControlSeatClause) clauseID() authority.ClauseID    { return authority.ClauseControlSeat }
func (RecordOnClause) clauseID() authority.ClauseID       { return authority.ClauseRecordOn }
func (RecordKeepClause) clauseID() authority.ClauseID     { return authority.ClauseRecordKeep }
func (RecordSwitchClause) clauseID() authority.ClauseID   { return authority.ClauseRecordSwitch }
func (ScheduleSpawnClause) clauseID() authority.ClauseID  { return authority.ClauseScheduleSpawn }
func (ScheduleResumeClause) clauseID() authority.ClauseID { return authority.ClauseScheduleResume }
func (IssueReadClause) clauseID() authority.ClauseID      { return authority.ClauseIssueRead }
func (IssueLandedClause) clauseID() authority.ClauseID    { return authority.ClauseIssueLanded }

// HasClauseMarker reports whether a deferred clause has a marker, so a route
// cannot defer a clause no permit discharges (G5).
func HasClauseMarker(id authority.ClauseID) bool {
	for _, m := range []ClauseMarker{ControlSeatClause{}, RecordOnClause{}, RecordKeepClause{},
		RecordSwitchClause{}, ScheduleSpawnClause{}, ScheduleResumeClause{}, IssueReadClause{}, IssueLandedClause{}} {
		if m.clauseID() == id {
			return true
		}
	}
	return false
}

// The other markers: a requirement that is neither a later requirement nor a
// deferred clause, but still decided after a lookup.
type (
	// Condition: the object inside a ConditionedTarget is admitted by the
	// scope bit's grant condition (D12).
	Condition struct{}
	// ExecKill: the exec's task is in exec_run's reach for what the exec runs.
	ExecKill struct{}
	// Regrant: the operator, or a strict descendant in the caller's resume
	// scope (SetCaps, TaskRename).
	Regrant struct{}
	// Rekey: the operator, or a descendant in credential_rekey's scope.
	Rekey struct{}
	// Reparent: the operator, or a task moving a strict descendant in the
	// reparent bit's scope under itself or one of its descendants (SetParent).
	Reparent struct{}
	// Admitted: the task the Router admitted for a task-bearing route.
	Admitted struct{}
	// ResumeTarget: a resume's target is in the scope of a resume bit the
	// caller holds (OpenInteractive).
	ResumeTarget struct{}
	// ScheduleBind: a task is in the reach a schedule's binding of it needs.
	ScheduleBind struct{}
)

// TaskPermit is the target the Router admitted.
type TaskPermit = Permit[Admitted]

type VerdictKind uint8

const (
	verdictUnset VerdictKind = iota // never returned; reads as a refusal
	Allowed
	// NotFound: answer the kind's own "no such …"; nothing about the target
	// may be told apart from absence.
	NotFound
	// Denied: answer permission_denied naming Report.
	Denied
	// OutsideCondition: in reach, outside the grant condition.
	OutsideCondition
)

// Verdict is how a Require call answered. Report is set only for Denied.
type Verdict struct {
	Kind   VerdictKind
	Report protocol.Capability
}

func allowed() Verdict                          { return Verdict{Kind: Allowed} }
func notFound() Verdict                         { return Verdict{Kind: NotFound} }
func denied(report protocol.Capability) Verdict { return Verdict{Kind: Denied, Report: report} }
func outsideCondition() Verdict                 { return Verdict{Kind: OutsideCondition} }
