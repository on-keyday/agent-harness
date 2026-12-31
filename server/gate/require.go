package gate

import (
	"encoding/hex"
	"log/slog"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The checks a requirement decided after a lookup needs (spec §5.4). Each
// runs the check its handler ran inline before phase 2, in the same order,
// and answers with a Verdict the handler maps to its kind's own answer; an
// allowed check also returns the permit the guarded effect takes. Most are
// the Principal's, taking what they check against as arguments (a Principal
// exists only from the Router or a Resolve caller listed in callers.go);
// TargetPermit and RequireClause read the Call's admitted target or request.

// TargetPermit is the task the Router admitted, as a permit whose object is
// the request's kind: an effect asks Covers(task, uint64(kind)) for the kind
// whose route admitted it, so another route's admission (one that checked
// different clauses, or only visibility) does not stand in for it. It panics
// on a route whose target names no task, as Target does.
func (c *Call[C]) TargetPermit() TaskPermit {
	return permitFor[Admitted](c.Target(), uint64(c.req.Header.Kind))
}

// admittedTarget is the task admitted names when it is the Router's admission
// for kind; "" otherwise.
func admittedTarget(admitted TaskPermit, kind protocol.TaskControlKind) string {
	if admitted.target == "" || !admitted.Covers(admitted.target, uint64(kind)) {
		return ""
	}
	return admitted.target
}

// ForwardObject is the object a forward's grant condition is checked against:
// the host text and port the runner is handed. The host is compared as the
// request wrote it, in canonical form and unresolved, so what the server
// admits is the text the runner dials or binds.
func ForwardObject(host string, port uint16) authority.Object {
	return authority.HostPortObject(host, port)
}

// RegistrationObject is what a forward registration's grant condition bounds
// (grant conditions C14, amended 2026-12-22): the host and port the runner
// dials for -L (target_host, target_port), the address and port the runner
// listens on for -R (bind_addr, bind_port). A -R registration naming no
// address is checked as 127.0.0.1, which is where the runner binds it
// (runner/port_forward.go startRemoteForwardListener, and the udp sibling in
// runner/forward_datagram.go). A link has neither and its bit carries no
// host_port_set; the zero object is returned and no condition admits it.
func RegistrationObject(d protocol.PortForwardDirection, targetHost string, targetPort uint16, bindAddr string, bindPort uint16) authority.Object {
	switch d {
	case protocol.PortForwardDirection_Local:
		return ForwardObject(targetHost, targetPort)
	case protocol.PortForwardDirection_Remote:
		if bindAddr == "" {
			bindAddr = "127.0.0.1"
		}
		return ForwardObject(bindAddr, bindPort)
	}
	return authority.Object{}
}

// forwardFactsObject is RegistrationObject for a registered forward.
func forwardFactsObject(f ForwardFacts) authority.Object {
	return RegistrationObject(f.Direction, f.TargetHost, f.TargetPort, f.BindAddr, f.BindPort)
}

// RequireForward is KillPortForward's check of the forward it names.
// What the caller sees of tasks is not asked (operator, 2026-12-25): the
// range of the bit decides, as it does for a row of `forward ls`.
//
// Out of that range answers NotFound, a missing bit included, as RequireExec
// does: ids come from a dense next++ counter, so any other answer would say
// "exists, but not yours" and enumerate them. The range is checked with the
// bit's condition left out, then the condition against the registration's host
// and port (grant conditions C14), so a forward outside the condition on a
// task in reach is answered as that.
func (p Principal) RequireForward(id uint64) (Permit[ForwardDirection], Verdict) {
	f, ok := p.f.ForwardOf(id)
	if !ok {
		return Permit[ForwardDirection]{}, notFound()
	}
	need := authority.ForwardCap(f.Direction, f.Host)
	if !p.Has(need) || !p.InScopeIgnoringCondition(need, f.TaskHex) {
		return Permit[ForwardDirection]{}, notFound()
	}
	if !p.AuthorizeObject(need, f.TaskHex, forwardFactsObject(f)) {
		return Permit[ForwardDirection]{}, outsideCondition()
	}
	return permitFor[ForwardDirection](f.TaskHex, id), allowed()
}

// RequireExec is ExecRunKill's check of the exec it names: the bit of the
// exec's place (authority.ExecPlaceCap: exec_host for one opened on the host,
// exec_run otherwise) against the exec's TASK rather than who started it (the
// bit that runs commands in a tree stops them), and the object is what the
// exec was started with (grant conditions C7): an ActionSet-conditioned bit
// stops the actions it may run, and an exec started from a raw argv only
// through an unconditioned one. Every refusal is NotFound, so an exec the
// caller may not see is not confirmed to exist.
func (p Principal) RequireExec(id uint64) (Permit[ExecKill], Verdict) {
	e, ok := p.f.ExecOf(id)
	if !ok {
		return Permit[ExecKill]{}, notFound()
	}
	want := authority.ExecPlaceCap(e.Host)
	var admitted bool
	if e.HasAction {
		admitted = p.AuthorizeObject(want, e.TaskHex, authority.Object{Kind: protocol.ConditionKind_ActionSet, Action: e.Action})
	} else {
		admitted = p.Authorize(want, e.TaskHex)
	}
	if !admitted {
		return Permit[ExecKill]{}, notFound()
	}
	return permitFor[ExecKill](e.TaskHex, id), allowed()
}

// RequireRoute is what a direct attempt toward taskHex's runner takes: any bit
// whose requests name a data-plane route (authority.RouteCaps), over the task.
// A bit's condition is left out: it bounds what a forward connects, which the
// attempt does not name and the forward's own request is checked for.
func (p Principal) RequireRoute(taskHex string) (Permit[RouteReach], bool) {
	for b := protocol.Capability(1); b != 0 && b <= authority.RouteCaps; b <<= 1 {
		if authority.RouteCaps&b != 0 && p.Has(b) && p.InScopeIgnoringCondition(b, taskHex) {
			return permitFor[RouteReach](taskHex, 0), true
		}
	}
	return Permit[RouteReach]{}, false
}

// RequireObject admits obj inside the task a ConditionedTarget route of kind
// admitted (Call.TargetPermit): the Router admitted it with bit's condition
// left out, so this is the check the condition gets. A refusal is about an
// object on a target already in reach, so it is named (OutsideCondition)
// rather than hidden. An admission of another kind admits nothing here. The
// permit covers the admitted task for kind alone (object = kind), so another
// kind's effect does not take it.
func (p Principal) RequireObject(admitted TaskPermit, kind protocol.TaskControlKind, bit protocol.Capability, obj authority.Object) (Permit[Condition], Verdict) {
	target := admittedTarget(admitted, kind)
	if target == "" {
		slog.Error("gate: RequireObject without the admission of its kind", "kind", kind)
		return Permit[Condition]{}, outsideCondition()
	}
	if !p.AuthorizeObject(bit, target, obj) {
		return Permit[Condition]{}, outsideCondition()
	}
	return permitFor[Condition](target, uint64(kind)), allowed()
}

// RequireUnconditioned admits a request of kind that names no object, on the
// task the Router admitted for it: only an unconditioned bit reaches the
// target (InScope reaches nothing through a conditioned one), so an
// object-bounded holder is refused OutsideCondition. bit is the one the
// Router scoped the admission by (the request's authority.ScopeBit) and
// checked as a clause. It is checked again here, so a caller naming another
// bit gains nothing by it: that bit must be held and reach the target too.
func (p Principal) RequireUnconditioned(admitted TaskPermit, kind protocol.TaskControlKind, bit protocol.Capability) (Permit[Condition], Verdict) {
	target := admittedTarget(admitted, kind)
	if target == "" || bit == 0 {
		slog.Error("gate: RequireUnconditioned without the admission of its kind", "kind", kind)
		return Permit[Condition]{}, outsideCondition()
	}
	if !p.Has(bit) {
		return Permit[Condition]{}, denied(bit)
	}
	if !p.InScope(bit, target) {
		return Permit[Condition]{}, outsideCondition()
	}
	return permitFor[Condition](target, uint64(kind)), allowed()
}

// RequireClause checks the clause the route deferred to its handler (D11),
// where the handler checked it before phase 2: a missing bit is Denied naming
// the clause's Report; with targetHex set, the target must be in the scope of
// a bit of the clause the caller holds, else NotFound. "" checks the bit
// alone, and the permit then covers no target: it is only an input to a
// further Require that checks one (RequireRetention).
func RequireClause[M ClauseMarker, C Conn](c *Call[C], targetHex string) (Permit[M], Verdict) {
	var m M
	for _, cl := range authority.RequestNeed(c.req).Clauses {
		if cl.ID != m.clauseID() {
			continue
		}
		if !c.HasAny(cl.AnyOf) {
			return Permit[M]{}, denied(cl.Report)
		}
		if targetHex == "" {
			return Permit[M]{ok: true}, allowed()
		}
		held := c.Held()
		for b := protocol.Capability(1); b != 0 && b <= cl.AnyOf; b <<= 1 {
			if cl.AnyOf&b != 0 && held.Has(b) && c.InScope(b, targetHex) {
				return permitFor[M](targetHex, 0), allowed()
			}
		}
		return Permit[M]{}, notFound()
	}
	slog.Error("gate: RequireClause of a clause the request does not need", "kind", c.req.Header.Kind, "clause", m.clauseID())
	return Permit[M]{}, notFound()
}

// RequireRetention is RecordKeep's lookup, after its clause: the caller must
// act on the task with a bit it holds before the record is looked at —
// otherwise which denial comes back tells an out-of-scope caller whether a
// record exists and how long it is kept. Then the direction decides the bit:
// a later expiry keeps (record_persist), an earlier one deletes sooner
// (record_delete).
func (p Principal) RequireRetention(k Permit[RecordKeepClause], req *protocol.TaskControlRequest, taskHex string, run uint32, forever bool, ttl time.Duration) (Permit[RecordRetention], Verdict) {
	if !k.ok {
		slog.Error("gate: RequireRetention without the record keep clause's permit")
		return Permit[RecordRetention]{}, notFound()
	}
	held := p.Held()
	reach := false
	scopes, _ := authority.ScopeBit(req, held.Caps()) // RecordKeep: always answered
	for b := protocol.Capability(1); b != 0 && b <= scopes; b <<= 1 {
		if scopes&b != 0 && held.Has(b) && p.InScope(b, taskHex) {
			reach = true
		}
	}
	if !reach {
		return Permit[RecordRetention]{}, notFound()
	}
	curForever, curTTL, resolved, ok := p.f.RecordRetention(taskHex, run)
	if !ok {
		return Permit[RecordRetention]{}, notFound()
	}
	bit := authority.RecordKeepCap(forever, ttl, curForever, curTTL)
	if !p.Has(bit) {
		return Permit[RecordRetention]{}, denied(bit)
	}
	if !p.InScope(bit, taskHex) {
		return Permit[RecordRetention]{}, notFound()
	}
	// The run the check resolved, so a run 0 ("latest") request cannot write
	// a newer run opened after the check.
	return permitFor[RecordRetention](taskHex, uint64(resolved)), allowed()
}

// RequireUnbind is S-D15's requirement for a switch of taskHex that unbinds
// it from its schedule: the schedule bit in held, and the task within that
// bit's reach. Both facts are returned so each kind keeps its own answer
// order; the permit is valid only when both hold.
func (p Principal) RequireUnbind(held Held, taskHex string) (permit Permit[ScheduleBinding], hasBit, reach bool) {
	hasBit = held.Has(authority.UnbindCap)
	reach = p.InScope(authority.UnbindCap, taskHex)
	if hasBit && reach {
		permit = permitFor[ScheduleBinding](taskHex, 0)
	}
	return permit, hasBit, reach
}

// actorHex is the hex of the task the caller acts as, "" for the operator
// and for no identity.
func (p Principal) actorHex() string {
	if p.id.kind != identityTask {
		return ""
	}
	return hex.EncodeToString(p.id.task.Id[:])
}

// RequireRegrant is R1 of delegated re-grant (SetCaps, TaskRename): the
// operator may, and a task only on a STRICT descendant — never itself, an
// ancestor or a task outside its subtree, which would let it act through that
// task's tree position (credential D18a) — and only one inside the scope of
// its resume bit, the power a re-granting resume already exercises.
// Descendants are read from the live creator index.
func (p Principal) RequireRegrant(targetHex string) (Permit[Regrant], bool) {
	if p.IsOperator() {
		return permitFor[Regrant](targetHex, 0), true
	}
	self := p.actorHex()
	if self == "" || self == targetHex || !p.ResumeTargetAllowed(false, targetHex) {
		return Permit[Regrant]{}, false
	}
	descendants := map[string]bool{}
	authority.DescendantsOf(p.f.Children(), self, descendants)
	if !descendants[targetHex] {
		return Permit[Regrant]{}, false
	}
	return permitFor[Regrant](targetHex, 0), true
}

// RequireRekey is a credential re-key's reach: idHex in credential_rekey's
// scope, and the creator tree. The operator always; a task only when idHex is
// its descendant in the live creator index. A fresh issue makes the credential
// the issuer's child, so the issuer's own reach covers the credential's
// subtree and its spawn limits count the credential's spawns. A caller that
// reaches the credential only through an id in its scope has neither: holding
// the new key would hand it the credential's subtree reach and spawn room. No
// exception for a global scope: the spawn limits are counts, which no scope
// covers. An operator hands someone else's credential over by reparenting it.
// Out of reach answers no_such_task, as an id outside the scope does.
func (p Principal) RequireRekey(idHex string) (Permit[Rekey], bool) {
	central, ok := authority.CentralCap(protocol.TaskControlKind_CredentialRekey)
	if !ok {
		panic("gate: CredentialRekey has no central capability")
	}
	if !p.InScope(central, idHex) {
		return Permit[Rekey]{}, false
	}
	if !p.IsOperator() {
		self := p.actorHex()
		if self == "" {
			return Permit[Rekey]{}, false
		}
		descendants := map[string]bool{}
		authority.DescendantsOf(p.f.Children(), self, descendants)
		if !descendants[idHex] {
			return Permit[Rekey]{}, false
		}
	}
	return permitFor[Rekey](idHex, 0), true
}

// strictDescendantInReparentScope is the target half of a task's reparent:
// targetHex is a STRICT descendant of the caller (never itself or an ancestor,
// which would let it act through that task's tree position) and inside the
// reparent bit's scope. Descendants are read from the live creator index.
func (p Principal) strictDescendantInReparentScope(targetHex string) (self string, descendants map[string]bool, ok bool) {
	central, found := authority.CentralCap(protocol.TaskControlKind_SetParent)
	if !found {
		panic("gate: SetParent has no central capability")
	}
	self = p.actorHex()
	if self == "" || self == targetHex || !p.InScope(central, targetHex) {
		return "", nil, false
	}
	descendants = map[string]bool{}
	authority.DescendantsOf(p.f.Children(), self, descendants)
	if !descendants[targetHex] {
		return "", nil, false
	}
	return self, descendants, true
}

// RequireReparent is set_parent's reach for a move of targetHex under
// newParentHex ("" = the operator root). The operator may move any task
// anywhere. A task may move only a strict descendant of itself inside the
// reparent bit's scope, and only under itself or one of its descendants: both
// ends then lie in its own subtree, so the set of tasks it reaches is the same
// before and after. A caller that could name a target or a parent outside
// that subtree could adopt a task from elsewhere and gain its whole subtree,
// which is why the bit was operator-only until it carried this bound.
// Out of reach answers the kind's not_found / parent_not_found, as an id
// outside any scope does.
func (p Principal) RequireReparent(targetHex, newParentHex string) (Permit[Reparent], bool) {
	if p.IsOperator() {
		return Permit[Reparent]{anyTarget: true, ok: true}, true
	}
	self, descendants, ok := p.strictDescendantInReparentScope(targetHex)
	if !ok || newParentHex == "" || (newParentHex != self && !descendants[newParentHex]) {
		return Permit[Reparent]{}, false
	}
	return permitFor[Reparent](targetHex, 0), true
}

// RequireReparentSwap is set_parent's reach for inverting targetHex with its
// current parent: the target takes the parent's own parent and the parent
// becomes the target's child. For a task the target must be a strict
// descendant in the bit's scope as for RequireReparent, and its parent a
// STRICT descendant of the caller too: a parent that is the caller itself
// would carry the target above the caller, out of its subtree.
func (p Principal) RequireReparentSwap(targetHex string) (Permit[Reparent], bool) {
	if p.IsOperator() {
		return Permit[Reparent]{anyTarget: true, ok: true}, true
	}
	self, descendants, ok := p.strictDescendantInReparentScope(targetHex)
	if !ok {
		return Permit[Reparent]{}, false
	}
	for parent, kids := range p.f.Children() {
		for _, k := range kids {
			if k == targetHex {
				// descendants holds the caller itself too (DescendantsOf
				// seeds the walk with its root), so strictness is checked here.
				if parent == self || !descendants[parent] {
					return Permit[Reparent]{}, false
				}
				return permitFor[Reparent](targetHex, 0), true
			}
		}
	}
	return Permit[Reparent]{}, false
}

// RequireResumeTarget is a resume's target check (ResumeTargetAllowed): some
// held bit that permits this resume has the target in its own scope. Its
// permit is what the resume effect takes (ResumeBy).
func (p Principal) RequireResumeTarget(exact bool, idHex string) (Permit[ResumeTarget], bool) {
	if idHex == "" || !p.ResumeTargetAllowed(exact, idHex) {
		return Permit[ResumeTarget]{}, false
	}
	permit := permitFor[ResumeTarget](idHex, 0)
	permit.starts = func(st authority.AgentStart) error { return p.RefuseResumeStart(exact, idHex, st) }
	return permit, true
}

// RequireControlSeat is an attached open's seat: the seat bit in held (the
// dispatch-time snapshot the dispatch checked it in) and ControlSeatAllowed.
// resumeHex "" is a fresh open, whose task does not exist yet: the permit then
// names no task, and BindNewChild names the created one.
func (p Principal) RequireControlSeat(held Held, resumeHex string) (Permit[ControlSeatClause], bool) {
	if !held.HasAny(authority.AttachModeCap(protocol.AttachMode_Control)) || !p.ControlSeatAllowed(resumeHex) {
		return Permit[ControlSeatClause]{}, false
	}
	return permitFor[ControlSeatClause](resumeHex, 0), true
}

// BindNewChild is a fresh open's seat for the task it created: seat must have
// been minted for a new child, and the created task must be in the seat
// bit's scope (CoversNewChild said a new child would be).
func (p Principal) BindNewChild(seat Permit[ControlSeatClause], createdHex string) (Permit[ControlSeatClause], bool) {
	if !seat.ok || seat.target != "" || seat.anyTarget || createdHex == "" {
		return Permit[ControlSeatClause]{}, false
	}
	if !p.InScope(authority.AttachModeScopeCap(protocol.AttachMode_Control), createdHex) {
		return Permit[ControlSeatClause]{}, false
	}
	return permitFor[ControlSeatClause](createdHex, 0), true
}

// RequireRecordOn is "record this session" asked by an open or a schedule:
// record_persist in held and, for an existing task, the task in its scope.
// targetHex "" is a task being created.
func (p Principal) RequireRecordOn(held Held, targetHex string) (Permit[RecordOnClause], bool) {
	if !held.Has(authority.RecordOnCap) {
		return Permit[RecordOnClause]{}, false
	}
	if targetHex != "" && !p.InScope(authority.RecordOnCap, targetHex) {
		return Permit[RecordOnClause]{}, false
	}
	return permitFor[RecordOnClause](targetHex, 0), true
}

// RequireSchedulePower is S-D17a for new and edit (the server's
// schedulePower): besides the schedule bit, a verb needs the power it
// exercises. Each need is a clause of authority.SchedulePower against held (a
// missing one is Denied naming its Report) and, for resume, the bound task and
// the task being bound inside the resume bit's scope (a target outside is
// NotFound, and unreachable names it). It runs after reach and self, so a
// missing bit tells a caller nothing about a schedule it cannot see.
//
// The state permit covers scheduleHex ("" for a create); the bind permit
// covers bindTask (none when the verb binds nothing).
func (p Principal) RequireSchedulePower(held Held, pendingOrNew, bound bool, boundTask, bindTask, scheduleHex string) (state Permit[ScheduleState], bind Permit[ScheduleBind], v Verdict, unreachable string) {
	for _, c := range authority.SchedulePower(pendingOrNew, bound, bindTask != "") {
		if !held.HasAny(c.AnyOf) {
			return state, bind, denied(c.Report), ""
		}
	}
	// The task bound or being bound is reached through the bit that binding
	// needs: the one clause a bound schedule carries.
	var over []string
	if bound {
		over = append(over, boundTask)
	}
	if bindTask != "" {
		over = append(over, bindTask)
	}
	for _, t := range over {
		if !p.scheduleTaskReached(t) {
			return state, bind, notFound(), t
		}
	}
	if bindTask != "" {
		bind = permitFor[ScheduleBind](bindTask, 0)
	}
	return permitFor[ScheduleState](scheduleHex, 0), bind, allowed(), ""
}

// RequireScheduleRunPower is S-D17a for `schedule run` (amended 2026-11-22):
// a pending_create schedule needs spawn, an unbound one needs nothing, and
// one bound to T needs resume OR resume_exact with T inside the scope of a bit
// the caller holds (ResumeTargetAllowed). A missing bit is Denied naming the
// mask a resume of that exactness needs; a target out of scope is NotFound.
// Its permit, for scheduleHex, is what a manual firing needs (P2b Q2).
func (p Principal) RequireScheduleRunPower(held Held, st protocol.ScheduleTaskState, boundTask, scheduleHex string) (Permit[ScheduleState], Verdict) {
	for _, c := range authority.ScheduleRunPower(st) {
		if !held.HasAny(c.AnyOf) {
			return Permit[ScheduleState]{}, denied(c.Report)
		}
	}
	if st == protocol.ScheduleTaskState_Bound && !p.ResumeTargetAllowed(true, boundTask) {
		return Permit[ScheduleState]{}, notFound()
	}
	return permitFor[ScheduleState](scheduleHex, 0), allowed()
}
