package server

import (
	"encoding/hex"
	"fmt"
	"log/slog"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// handleSetCaps rewrites a live task's authority.
//
// The operator (a caller with NO principal task) may write anything. A bit
// authorising "rewrite capabilities" freely would be self-amplifying: whoever
// held it would grant itself all on first use. Operator identity is the only
// ungrantable predicate the server has, established at the PSK gate
// (server/psk.go) where a non-agent client must prove operatorPSK.
//
// A TASK caller gets the bounded re-grant a re-granting resume already gives it
// (docs/superpowers/specs/2026-11-22-delegated-regrant-and-rename-design.md):
// only on a strict descendant inside its resume scope (RequireRegrant, R1), and
// the update is grantFor's with the caller as granter (R2) — its own caps and
// delegation bound bound every half, so nothing here lets a task raise itself
// or anyone outside its subtree. Every refusal of R1 is not_found, so the
// answer is no existence oracle (R4).
func (h *TaskHandler) handleSetCaps(conn ConnHandle, requestID uint32, cid objproto.ConnectionID, p gate.Principal, req *protocol.SetCapsRequest, conds protocol.GrantConditions) {
	respondMsg := func(status protocol.SetCapsStatus, affected []string, connsClosed uint32, msg string) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_SetCaps, RequestId: requestID}
		body := protocol.SetCapsResponse{Status: status, ConnsClosed: connsClosed}
		body.SetMessage([]byte(msg))
		for _, hexID := range affected {
			raw, err := hex.DecodeString(hexID)
			if err != nil || len(raw) != authority.TaskIDHexLen/2 {
				continue
			}
			var tid protocol.TaskID
			copy(tid.Id[:], raw)
			body.Affected = append(body.Affected, tid)
		}
		body.AffectedLen = uint16(len(body.Affected))
		resp.SetSetCaps(body)
		out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
		conn.SendMessage(out) //nolint:errcheck
	}
	deny := func(c protocol.Capability) {
		h.denyTaskControl(conn, protocol.TaskControlKind_SetCaps, requestID, c)
	}
	h.applySetCaps(conn, cid, p, req, conds, 0, respondMsg, deny)
}

// setCapsSink receives a caps set's answer: the wire response for set_caps,
// the caps-request decision's own for an approval.
type setCapsSink = func(status protocol.SetCapsStatus, affected []string, connsClosed uint32, msg string)

// applySetCaps is handleSetCaps's body with the answer left to respondMsg.
// add, when non-zero, makes it the approval of a caps request (caps-request
// spec D9): the caps written are the target's current caps with add, read
// under the same permit, and nothing else is written -- unless the approval
// carries --scope-for overrides in req.Overrides (with their bodies in
// conds): then the scope half is written too, as the target's current scope
// with those overrides added (approvalScope). An approval that would
// leave the target without any of those bits -- a regranter whose own bound
// does not cover them, whose grant would clamp them away -- is refused before
// anything is written. It returns the target's caps after a write, 0 when
// it answered a refusal. deny answers a missing capability the way every
// task-control verb does (the schedule edit --also-schedule makes needs
// schedule_edit); nil answers it as schedule_refused.
func (h *TaskHandler) applySetCaps(conn ConnHandle, cid objproto.ConnectionID, p gate.Principal, req *protocol.SetCapsRequest, conds protocol.GrantConditions, add protocol.Capability, respondMsg setCapsSink, deny func(protocol.Capability)) (after protocol.Capability) {
	respond := func(status protocol.SetCapsStatus, affected []string, connsClosed uint32) {
		respondMsg(status, affected, connsClosed, "")
	}

	caller := p.Actor()
	operator := p.IsOperator()
	targetHex := hex.EncodeToString(req.TaskId.Id[:])
	if !(gateFacts{h}).TaskExists(targetHex) {
		respond(protocol.SetCapsStatus_NotFound, nil, 0)
		return 0
	}
	permit, ok := p.RequireRegrant(targetHex)
	if !ok {
		respond(protocol.SetCapsStatus_NotFound, nil, 0)
		return 0
	}
	before, ok := taskFor(h, permit)
	if !ok {
		respond(protocol.SetCapsStatus_NotFound, nil, 0)
		return 0
	}
	if add != 0 {
		req.SetCapsPresent(true)
		req.Caps = before.Capabilities | add
		if len(req.Overrides) != 0 {
			var msg string
			if conds, msg = approvalScope(req, before.Capabilities, before.Scope, conds); msg != "" {
				slog.Warn("caps request approval refused: its scope", "cid", cid, "task", targetHex, "err", msg)
				respondMsg(protocol.SetCapsStatus_InvalidScope, nil, 0, msg)
				return 0
			}
		}
	}
	// A credential can never hold credential_issue or schedule_edit (D14).
	// Naming one is refused rather than left to the store's mask, which would
	// answer ok to a grant that did not take effect.
	if before.Kind == protocol.TaskKind_Credential && !before.IsUser {
		var named protocol.Capability
		if req.CapsPresent() {
			named |= req.Caps
		}
		if req.DelegateCapsPresent() {
			named |= req.DelegateCaps
		}
		if named&CredentialMaskedCaps != 0 {
			slog.Warn("set_caps denied: a masked bit on a credential", "cid", cid, "task", targetHex,
				"masked", authority.CapsLabel(named&CredentialMaskedCaps))
			respond(protocol.SetCapsStatus_MaskedCap, nil, 0)
			return 0
		}
	}

	// A user, and every task a user owns, is bounded whoever grants (users §4.2).
	if !isZeroOwner(before.Owner) {
		masked, why := ownedGrantProblem(orZero(req.CapsPresent(), req.Caps), orZero(req.DelegateCapsPresent(), req.DelegateCaps),
			orZero(req.ScopePresent(), authority.ScopeFromWire(req.Scope, req.Overrides)),
			orZero(req.DelegateScopePresent(), authority.ScopeFromWire(req.DelegateScope, nil)))
		if why != "" {
			slog.Warn("set_caps denied: not for a user's task", "cid", cid, "task", targetHex, "why", why)
			st := protocol.SetCapsStatus_InvalidScope
			if masked != 0 {
				st = protocol.SetCapsStatus_MaskedCap
			}
			respondMsg(st, nil, 0, why)
			return 0
		}
	}

	// A task bound to a schedule is written over by each of its firings, so
	// a caps set says what to do about the schedule (ScheduleGrantWrite). An
	// approval (add) carries no such choice and is not asked.
	var schedHex string
	if add == 0 {
		var refused bool
		if schedHex, refused = setCapsScheduleChoice(h, permit, targetHex, req.ScheduleWrite, respondMsg); refused {
			return 0
		}
	}

	by := AuthorityWrite{Source: protocol.AuthoritySource_OperatorCapsSet}
	var u GrantUpdate
	var granter *authority.Granter // nil for the operator
	if operator {
		var refused bool
		if u, refused = h.operatorCapsUpdate(cid, p, req, conds, respondMsg); refused {
			return 0
		}
	} else {
		greq, err := setCapsGrantRequest(req, conds, h.runnerNamer(p))
		if err != nil {
			slog.Warn("set_caps denied: grant conditions", "cid", cid, "task", targetHex, "err", err)
			respondMsg(protocol.SetCapsStatus_BadGrantConditions, nil, 0, err.Error())
			return 0
		}
		granter = p.Granter(p.Held())
		u, err = h.grantFor(granter, greq, grantOnto(h, permit, targetHex))
		if err != nil {
			slog.Warn("set_caps denied: re-grant outside the caller's bound", "cid", cid, "task", targetHex, "err", err)
			respondMsg(protocol.SetCapsStatus_InvalidScope, nil, 0, err.Error())
			return 0
		}
		by = AuthorityWrite{Source: protocol.AuthoritySource_TaskCapsSet, Actor: caller}
	}
	if want := before.Capabilities | add; add != 0 && u.To.Caps&want != want {
		missing := want &^ u.To.Caps
		slog.Warn("caps request approval refused: outside the approver's bound", "cid", cid, "task", targetHex,
			"missing", authority.CapsLabel(missing))
		respondMsg(protocol.SetCapsStatus_InvalidScope, nil, 0,
			"approving would leave the task without "+authority.CapsLabel(missing)+": outside what you may grant")
		return 0
	}

	// The schedule first: a refused edit leaves both as they were.
	if schedHex != "" && h.setCapsScheduleEdit(scheduleEditor(p, cid), schedHex, req, conds, respondMsg, deny) {
		return 0
	}

	written, ok := h.Tasks.SetCaps(permit, targetHex, u, by)

	if !ok {
		respond(protocol.SetCapsStatus_NotFound, nil, 0)
		return 0
	}
	h.finishSetCaps(permit, conn, req, before, written, u, granter, respondMsg)
	return written.Capabilities
}

// approvalScope turns an approval's --scope-for overrides (req.Overrides,
// their bodies in conds) into a scope write: the target's current scope with
// them added, its own overrides and their condition bodies kept as they are.
// The write then goes through the caps set's own checks -- Validate for the
// operator, grantFor's bound for a task -- like any scope a caps set names.
// An override meeting one the target already has is refused here, naming
// both: masks must be disjoint, and replacing the target's own rule is caps
// set's job. So is an override on a bit the target already exercises (held,
// or implied by a held bit: authority.ExercisedBits): an approval of an entry
// rejected earlier may name a bit the task has been given since, and an
// override there would narrow authority it holds -- and close its
// connections, finishSetCaps reading the write as a narrowing. msg is the
// refusal, "" when the request was rewritten.
func approvalScope(req *protocol.SetCapsRequest, held protocol.Capability, cur authority.Scope, conds protocol.GrantConditions) (protocol.GrantConditions, string) {
	exercised := authority.ExercisedBits(held)
	for _, o := range req.Overrides {
		if meet := o.Caps & exercised; meet != 0 {
			return conds, fmt.Sprintf("the task already holds %s: an approval's override narrows only bits it grants; `caps set` narrows a held one",
				authority.CapsLabel(meet))
		}
		for _, have := range cur.Overrides {
			if meet := o.Caps & have.Caps; meet != 0 {
				return conds, fmt.Sprintf("the task already narrows %s with its own override (%s); `caps set` rewrites that one",
					authority.CapsLabel(meet), authority.CapsLabel(have.Caps))
			}
		}
	}
	req.SetScopePresent(true)
	req.Scope = cur.ToWire()
	if !req.SetOverrides(append(cur.OverridesToWire(), req.Overrides...)) {
		return conds, fmt.Sprintf("the task's overrides and the approval's are %d, more than one scope holds", len(cur.Overrides)+len(req.Overrides))
	}
	all := protocol.GrantConditions{}
	all.SetConditions(append(cur.ConditionsToWire(), conds.Conditions...))
	return all, ""
}

// scheduleEditor is the caller a caps set's --also-schedule edits the schedule
// as: the caps set's own principal and connection.
func scheduleEditor(p gate.Principal, cid objproto.ConnectionID) caller { return caller{p, cid} }

// setCapsScheduleChoice reads a caps set's schedule_write against the schedule
// the target is bound to. It answers the schedule to write too ("" for none),
// or refused once a refusal was sent: bound with no choice named, a choice
// named for a task bound to none, or a value this server does not know.
func setCapsScheduleChoice(h *TaskHandler, permit gate.Permit[gate.Regrant], targetHex string, w protocol.ScheduleGrantWrite, respondMsg setCapsSink) (schedHex string, refused bool) {
	sched, bound, _ := scheduleBindingOf(h, permit, targetHex)
	switch {
	case w > protocol.ScheduleGrantWrite_TaskOnly:
		respondMsg(protocol.SetCapsStatus_ScheduleBound, nil, 0, fmt.Sprintf("unknown schedule_write %d", w))
		return "", true
	case bound && w == protocol.ScheduleGrantWrite_Unspecified:
		respondMsg(protocol.SetCapsStatus_ScheduleBound, nil, 0, fmt.Sprintf(
			"task %s is bound to schedule %s, and each firing writes the schedule's grant over the task: "+
				"say --also-schedule to write the schedule's grant too, or --task-only to write the task alone until the next firing",
			short(targetHex), short(sched)))
		return "", true
	case !bound && w != protocol.ScheduleGrantWrite_Unspecified:
		respondMsg(protocol.SetCapsStatus_NotScheduleBound, nil, 0, fmt.Sprintf(
			"task %s is bound to no schedule: --also-schedule / --task-only do not apply", short(targetHex)))
		return "", true
	case bound && w == protocol.ScheduleGrantWrite_AlsoSchedule:
		return sched, false
	}
	return "", false
}

// setCapsScheduleEdit is --also-schedule's write: `schedule edit <schedHex>`
// naming the halves the caps set names, through the schedule edit itself, so
// it needs what that edit needs (schedule_edit) and is bounded as it is. It
// reports refused once a refusal (or a denial) was sent.
func (h *TaskHandler) setCapsScheduleEdit(who caller, schedHex string, req *protocol.SetCapsRequest, conds protocol.GrantConditions,
	respondMsg setCapsSink, deny func(protocol.Capability)) (refused bool) {
	var spec protocol.ScheduleSpec
	if req.CapsPresent() {
		spec.SetRequestedCapsPresent(true)
		spec.SetRequestedCaps(req.Caps)
	}
	if req.ScopePresent() {
		spec.SetScopePresent(true)
		spec.SetScope(req.Scope)
		spec.SetOverrides(req.Overrides)
	}
	if req.DelegateCapsPresent() {
		spec.SetDelegateCapsPresent(true)
		spec.SetDelegateCaps(req.DelegateCaps)
	}
	if req.DelegateScopePresent() {
		spec.SetDelegateScopePresent(true)
		spec.SetDelegateScope(req.DelegateScope)
	}
	if req.SpawnDepthPresent() {
		spec.SetSpawnDepthPresent(true)
		spec.SetSpawnDepth(req.SpawnDepth)
	}
	if req.MaxDescendantsPresent() {
		spec.SetMaxDescendantsPresent(true)
		spec.SetMaxDescendants(req.MaxDescendants)
	}
	id := scheduleIDFromHex(schedHex)
	// The bits the router checks before a schedule edit's handler (the
	// central schedule_edit first): scheduleEdit itself checks only what is
	// left after them.
	edit := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ScheduleEdit}}
	edit.SetScheduleEdit(protocol.ScheduleEditRequest{Id: id, Spec: spec})
	var c protocol.Capability
	for _, cl := range authority.RequestNeed(edit).Clauses {
		if who.HasAny(cl.AnyOf) {
			continue
		}
		if cl.Report == 0 { // the router's out-of-reach answer
			respondMsg(protocol.SetCapsStatus_ScheduleRefused, nil, 0, "schedule "+short(schedHex)+": not within your reach")
			return true
		}
		c = cl.Report
		break
	}
	var resp protocol.ScheduleResponse
	if c == 0 {
		resp, c = h.scheduleEdit(who, id, &spec, "", conds)
	}
	switch {
	case c != 0 && deny != nil:
		deny(c)
		return true
	case c != 0:
		respondMsg(protocol.SetCapsStatus_ScheduleRefused, nil, 0, "editing schedule "+short(schedHex)+" needs "+authority.CapsLabel(c))
		return true
	case resp.Status != protocol.ScheduleStatus_Ok:
		msg := string(resp.Message)
		if msg == "" {
			msg = resp.Status.String()
		}
		slog.Warn("set_caps --also-schedule: the schedule edit was refused", "schedule", schedHex, "status", resp.Status, "msg", msg)
		respondMsg(protocol.SetCapsStatus_ScheduleRefused, nil, 0, "schedule "+short(schedHex)+": "+msg)
		return true
	}
	return false
}

// operatorCapsUpdate builds the operator's update: every present half written
// as given, after validation only (no attenuation — the operator may widen
// past its own reach). refused reports that a response was already sent.
func (h *TaskHandler) operatorCapsUpdate(cid objproto.ConnectionID, p gate.Principal, req *protocol.SetCapsRequest, conds protocol.GrantConditions,
	respondMsg func(protocol.SetCapsStatus, []string, uint32, string)) (GrantUpdate, bool) {
	// The spawn limits are written on the target only: the cascade below
	// never sets their bits, so no descendant's limits change (spec D13).
	u := GrantUpdate{
		Caps: req.CapsPresent(), Scope: req.ScopePresent(),
		DelegateCaps: req.DelegateCapsPresent(), DelegateScope: req.DelegateScopePresent(),
		SpawnDepth: req.SpawnDepthPresent(), MaxDescendants: req.MaxDescendantsPresent(),
		To: authority.Grant{Caps: req.Caps, DelegateCaps: req.DelegateCaps,
			SpawnDepth: req.SpawnDepth, MaxDescendants: req.MaxDescendants},
	}
	newScope := authority.ScopeFromWire(req.Scope, req.Overrides)
	if err := conditionsOnto(&newScope, conds, req.ScopePresent(), h.runnerNamer(p)); err != nil {
		slog.Warn("set_caps denied: grant conditions", "cid", cid, "err", err)
		respondMsg(protocol.SetCapsStatus_BadGrantConditions, nil, 0, err.Error())
		return GrantUpdate{}, true
	}
	if req.ScopePresent() {
		// Operator identity is a licence to grant any AUTHORITY, not to store
		// an incoherent value: an empty or overlapping override mask would
		// make ForCap's "at most one entry matches" false, and a non-canonical
		// vis_base gives one authority two encodings. Attenuation is still
		// skipped here on purpose — an operator may widen past its own reach.
		//
		// This path had no validation at all, which is how live tasks ended up
		// carrying scopes the spawn path would have refused.
		if err := authority.Validate(newScope); err != nil {
			slog.Warn("set_caps denied: inconsistent scope", "cid", cid, "err", err)
			respondMsg(protocol.SetCapsStatus_InvalidScope, nil, 0, "")
			return GrantUpdate{}, true
		}
		u.To.Scope = newScope
	}
	// The bound is validated like any scope and otherwise written as given:
	// the operator may grant any bound. It carries no overrides on the wire.
	if req.DelegateScopePresent() {
		bound := authority.ScopeFromWire(req.DelegateScope, nil)
		if err := authority.Validate(bound); err != nil {
			slog.Warn("set_caps denied: inconsistent delegate scope", "cid", cid, "err", err)
			respondMsg(protocol.SetCapsStatus_InvalidScope, nil, 0, "")
			return GrantUpdate{}, true
		}
		u.To.DelegateScope = bound
	}
	return u, false
}

// setCapsGrantRequest reads a set_caps request as the re-grant request a
// resume carries: each half behind its own presence bit, the grant conditions
// on the scope when scope_present writes it. A refused body is a
// *BadGrantConditionsError.
func setCapsGrantRequest(req *protocol.SetCapsRequest, conds protocol.GrantConditions, namer authority.RunnerNamer) (grantRequest, error) {
	r := grantRequest{
		Caps: req.Caps, Scope: authority.ScopeFromWire(req.Scope, req.Overrides),
		DelegateCaps: req.DelegateCaps, DelegateScope: authority.ScopeFromWire(req.DelegateScope, nil),
		CapsPresent: req.CapsPresent(), ScopePresent: req.ScopePresent(),
		DelegateCapsPresent: req.DelegateCapsPresent(), DelegateScopePresent: req.DelegateScopePresent(),
		SpawnDepth: req.SpawnDepth, MaxDescendants: req.MaxDescendants,
		SpawnDepthPresent: req.SpawnDepthPresent(), MaxDescendantsPresent: req.MaxDescendantsPresent(),
	}
	if err := conditionsOnto(&r.Scope, conds, req.ScopePresent(), namer); err != nil {
		return grantRequest{}, err
	}
	return r, nil
}

// setCapsWarning is the warning of an ok answer. The answer is one datagram and
// lists every affected task (16 bytes each), so on a wide cascade the warning
// gives way to a count rather than cost the caller the answer.
func setCapsWarning(changes []authority.KeptChange, affected int) string {
	const room = 1000
	w := authority.UnrestorableWarning(changes)
	if len(w)+affected*len(protocol.TaskID{}.Id) > room && len(changes) > 0 {
		return fmt.Sprintf("warning: you cannot undo %d %s change(s) yourself; ls shows what the tasks hold now", len(changes), authority.ChangeKinds(changes))
	}
	return w
}

// finishSetCaps runs everything after the target's write, for either caller:
// the cascade, the narrowing teardown and the answer. p is the permit the
// target was written under; each cascade write derives its own from it
// (gate.CascadeFrom: a strict descendant of the target, read live). An ok
// answer to a task carries the warning about the conditions and ranges granter narrowed,
// on the target or through the cascade, and could not put back.
func (h *TaskHandler) finishSetCaps(p gate.Permit[gate.Regrant], conn ConnHandle, req *protocol.SetCapsRequest, before, after TaskEntry, u GrantUpdate,
	granter *authority.Granter, respondMsg setCapsSink) {
	targetHex := after.ID
	affected := []string{targetHex}
	unrestorable := u.Unrestorable
	// However the bit got there, a pending request for it is answered.
	if h.CapsRequests != nil {
		h.CapsRequests.Held(targetHex, after.Capabilities)
	}
	// Over caps and scope only: the bound is exercised over no connection, so
	// a change to it alone tears nothing down.
	narrowed := authority.IsNarrowing(before.Capabilities, before.Scope, after.Capabilities, after.Scope)

	if req.Cascade() {
		// Attenuation happens at spawn, so a task already spawned keeps what it
		// was given: revoking a parent without cascading leaves it able to act
		// through a child it created while still wide. The cascade re-imposes
		// the monotonic invariant over the whole subtree.
		children := h.childIndex()
		// Only a call that writes the bound clamps descendants to it. Every
		// task recorded before the bound replays with the empty one, so
		// clamping on every cascade would turn the first ordinary
		// `caps set <supervisor> --caps … --cascade` into caps=none for all its
		// workers.
		boundWritten := u.DelegateCaps || u.DelegateScope
		target := authority.Task{ID: after.ID, Caps: after.Capabilities, Scope: after.Scope,
			DelegateCaps: after.DelegateCaps, DelegateScope: after.DelegateScope}
		descendants := make(map[string]bool)
		authority.DescendantsOf(children, targetHex, descendants)
		for childHex := range descendants {
			if childHex == targetHex {
				continue
			}
			if !(gateFacts{h}).TaskExists(childHex) {
				continue
			}
			cp, ok := gate.CascadeFrom(gateFacts{h}, p, childHex)
			if !ok {
				// Reparented out of the target's subtree since the index
				// above was read: no longer the target's descendant.
				slog.Error("set_caps: cascade skips a task no longer under the target", "task", childHex, "target", targetHex)
				continue
			}
			cBefore, ok := taskFor(h, cp)
			if !ok {
				continue
			}
			cu := GrantUpdate{Caps: true, Scope: true, DelegateCaps: boundWritten, DelegateScope: boundWritten,
				To: authority.CascadeClamp(target, cBefore.Grant(), childHex, boundWritten, children)}
			cAfter, ok := h.Tasks.SetCaps(cp, childHex, cu, AuthorityWrite{Source: protocol.AuthoritySource_Cascade, Actor: req.TaskId})

			if !ok {
				continue
			}
			affected = append(affected, childHex)
			unrestorable = append(unrestorable, granter.Unrestorable(childHex, cBefore.Grant(), cAfter.Grant())...)
			narrowed = narrowed || authority.IsNarrowing(cBefore.Capabilities, cBefore.Scope, cAfter.Capabilities, cAfter.Scope)
		}
	}

	// A narrowing has to reach in-flight work or it is advisory: an attach, a
	// file transfer and a port forward opened under the old grant all outlive
	// it. Closing the connection tears down every stream on it at once, which
	// is why this is done at the connection layer rather than per stream type.
	// The blast radius is correct by construction — these are the connections
	// the revoked task opened OUTWARD; its own PTY rides the runner connection
	// and survives. A pure widening drops nothing.
	var connsClosed uint32
	if narrowed && !req.KeepConns() {
		for _, id := range affected {
			if h.DropConnsForPrincipal != nil {
				connsClosed += uint32(h.DropConnsForPrincipal(id))
			}
			// A data-plane transfer is not among those connections: it runs
			// between the client and the RUNNER, with this process forwarding
			// packets it cannot read. Dropping the task's outward connections
			// leaves it running, so it is withdrawn explicitly.
			if h.RevokeDataPlaneForTask != nil {
				connsClosed += uint32(h.RevokeDataPlaneForTask(id))
			}
		}
	}

	slog.Info("set_caps applied", "task", targetHex, "caps", after.Capabilities.String(),
		"scope", after.Scope.String(), "cascade", req.Cascade(),
		"affected", len(affected), "conns_closed", connsClosed, "narrowed", narrowed)
	respondMsg(protocol.SetCapsStatus_Ok, affected, connsClosed, setCapsWarning(unrestorable, len(affected)))

	if h.OnChange != nil {
		h.OnChange()
	}
}
