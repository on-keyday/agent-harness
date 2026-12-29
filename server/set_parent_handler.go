package server

import (
	"encoding/hex"
	"errors"
	"log/slog"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// handleSetParent re-points a task's parent link (running or ended) (its creator_task_id),
// or — swap — inverts the task with its current parent.
//
// The reach is gate.Principal.RequireReparent / RequireReparentSwap: the
// operator may move any task anywhere; a task holding the reparent bit only a
// strict descendant of itself inside the bit's scope, and only under itself or
// one of its descendants. Both ends then lie in the caller's own subtree, so
// the set of tasks it reaches is the same before and after. What an unbounded
// bit would allow — adopting a task from elsewhere under itself and gaining
// that victim's whole subtree, which spawn-time intersection can never claw
// back — is exactly what a target or a parent outside the subtree is, and is
// refused. A caller without the bit never gets here: the central gate answers
// permission_denied.
//
// Deliberately NOT here (spec 2026-08-14-task-reparent-design, Amendment):
//   - no caps/scope mutation — reparenting moves the target set, not the
//     granted verbs; `caps set` is the verb that changes authority
//   - no connection teardown — nothing is revoked, and the primary use case
//     (role inversion) wants the former parent's live attach kept
//   - no spawn-limit check — counts follow the current links and a subtree
//     moved into a full one leaves it over its limit (spawn-limits D4), and a
//     task keeps its own spawn_depth (D5), for a task's move as for the
//     operator's; the caller's own subtree is the same size either way
//   - no descendant list in the response — descendants follow implicitly,
//     their own links are untouched
//
// The mover (the caller's task, zero for the operator) is recorded with the
// time beside the link (TaskEntry.ParentChangedBy), not in the authority
// record: a move grants nothing.
func (h *TaskHandler) handleSetParent(conn ConnHandle, requestID uint32, cid objproto.ConnectionID, p gate.Principal, req *protocol.SetParentRequest) {
	respond := func(status protocol.SetParentStatus, oldP, newP, swapped protocol.TaskID) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_SetParent, RequestId: requestID}
		resp.SetSetParent(protocol.SetParentResponse{Status: status, OldParent: oldP, NewParent: newP, SwappedId: swapped})
		out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
		conn.SendMessage(out) //nolint:errcheck
	}
	var zero protocol.TaskID

	by := p.Actor()
	targetHex := hex.EncodeToString(req.TaskId.Id[:])

	if req.Swap() {
		if req.ParentId.Id != ([16]byte{}) {
			respond(protocol.SetParentStatus_SwapTakesNoParent, zero, zero, zero)
			return
		}
		permit, ok := p.RequireReparentSwap(targetHex)
		if !ok {
			respond(protocol.SetParentStatus_NotFound, zero, zero, zero)
			return
		}
		target, former, err := h.Tasks.SwapWithParent(permit, targetHex, by)
		switch err {
		case nil:
		case ErrSwapNotFound:
			respond(protocol.SetParentStatus_NotFound, zero, zero, zero)
			return
		case ErrSwapNoParent:
			respond(protocol.SetParentStatus_NoParent, zero, zero, zero)
			return
		case ErrSwapParentMissing:
			respond(protocol.SetParentStatus_ParentNotFound, zero, zero, zero)
			return
		case ErrMoveUser:
			respond(protocol.SetParentStatus_UserRoot, zero, zero, zero)
			return
		default:
			respond(protocol.SetParentStatus_InternalError, zero, zero, zero)
			return
		}
		formerID := taskIDFromHex(former.ID)
		slog.Info("set_parent swap applied", "task", targetHex, "by", hexOrRoot(by),
			"now_under", hexOrRoot(target.CreatorTaskID), "former_parent", former.ID)
		respond(protocol.SetParentStatus_Ok, formerID, target.CreatorTaskID, formerID)
		if h.OnChange != nil {
			h.OnChange()
		}
		return
	}

	parentHex := ""
	if req.ParentId.Id != ([16]byte{}) {
		parentHex = hex.EncodeToString(req.ParentId.Id[:])
	}
	permit, ok := p.RequireReparent(targetHex, parentHex)
	if !ok {
		// Which half failed decides the answer. A task as the new parent
		// always passes the parent half, so a refusal that survives it is the
		// target's: the same not_found as an id outside any scope.
		if self := hexOrEmpty(by); self != "" {
			if _, targetOK := p.RequireReparent(targetHex, self); !targetOK {
				respond(protocol.SetParentStatus_NotFound, zero, zero, zero)
				return
			}
		}
		respond(protocol.SetParentStatus_ParentNotFound, zero, zero, zero)
		return
	}
	before, ok := h.visibleTask(p.Visibility(), targetHex)
	if !ok {
		respond(protocol.SetParentStatus_NotFound, zero, zero, zero)
		return
	}
	if parentHex != "" {
		if !(gateFacts{h}).TaskExists(parentHex) {
			respond(protocol.SetParentStatus_ParentNotFound, zero, zero, zero)
			return
		}
		// Cycle check — this is what keeps listVisibleToCaller's "only
		// reachable through a creator cycle, which task creation cannot
		// produce" true. authority.DescendantsOf seeds the walk with the root it is
		// asked about (allowed[targetHex] = true), so parent == target is
		// inside this predicate too; no separate self-parent branch.
		descendants := make(map[string]bool)
		authority.DescendantsOf(h.childIndex(), targetHex, descendants)
		if descendants[parentHex] {
			respond(protocol.SetParentStatus_WouldCycle, zero, zero, zero)
			return
		}
	}
	// A move to another owner takes the schedules along (users spec §4.3).
	var moved map[string]bool
	owner := h.Tasks.OwnerOf(parentHex)
	if owner != before.Owner {
		moved = map[string]bool{}
		authority.DescendantsOf(h.childIndex(), targetHex, moved)
		if why := h.scheduleMoveProblem(moved, owner); why != "" {
			slog.Warn("set_parent refused", "task", targetHex, "by", hexOrRoot(by), "err", why)
			respond(protocol.SetParentStatus_OwnerRefused, zero, zero, zero)
			return
		}
	}
	after, err := h.Tasks.SetParent(permit, targetHex, req.ParentId, by)
	switch {
	case errors.Is(err, ErrMoveUser):
		respond(protocol.SetParentStatus_UserRoot, zero, zero, zero)
		return
	case errors.Is(err, ErrOwnerRefused):
		slog.Warn("set_parent refused", "task", targetHex, "by", hexOrRoot(by), "err", err)
		respond(protocol.SetParentStatus_OwnerRefused, zero, zero, zero)
		return
	case err != nil:
		respond(protocol.SetParentStatus_NotFound, zero, zero, zero)
		return
	}
	if after.Owner != before.Owner {
		h.recordScheduleOwner(moved, after.Owner)
	}
	slog.Info("set_parent applied", "task", targetHex, "by", hexOrRoot(by),
		"old", hexOrRoot(before.CreatorTaskID), "new", hexOrRoot(after.CreatorTaskID))
	respond(protocol.SetParentStatus_Ok, before.CreatorTaskID, after.CreatorTaskID, zero)
	if h.OnChange != nil {
		h.OnChange()
	}
}

// hexOrEmpty is the hex of a task id, "" for the zero id (the operator).
func hexOrEmpty(id protocol.TaskID) string {
	if id.Id == ([16]byte{}) {
		return ""
	}
	return hex.EncodeToString(id.Id[:])
}

// hexOrRoot renders a parent link for logs: "(root)" for the zero id.
func hexOrRoot(id protocol.TaskID) string {
	if id.Id == ([16]byte{}) {
		return "(root)"
	}
	return hex.EncodeToString(id.Id[:])
}
