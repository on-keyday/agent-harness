package server

import (
	"encoding/hex"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// requiredCentral is the bit the central gate checked for kind, for a handler
// that holds only the decoded body and scopes its target by that same bit. A
// kind the central gate does not check has no such bit: asking is a bug.
func requiredCentral(kind protocol.TaskControlKind) protocol.Capability {
	c, ok := authority.CentralCap(kind)
	if !ok {
		panic("requiredCentral: " + kind.String() + " is not gated centrally")
	}
	return c
}

// The check helpers below delegate to the caller's gate.Principal, where each
// decision and its reasoning now live (server/gate/principal.go). They go once
// every handler takes its principal from the gate.

func (h *TaskHandler) resumeTargetAllowed(cid objproto.ConnectionID, exact bool, targetHex string) bool {
	return h.principalOf(cid).ResumeTargetAllowed(exact, targetHex)
}

func (h *TaskHandler) controlSeatAllowed(cid objproto.ConnectionID, resumeHex string) bool {
	return h.principalOf(cid).ControlSeatAllowed(resumeHex)
}

func (h *TaskHandler) resizeAllowed(cid objproto.ConnectionID, targetHex string) bool {
	return h.principalOf(cid).ResizeAllowed(targetHex)
}

// hasAnyCap reports whether have includes AT LEAST ONE bit of want.
func hasAnyCap(have, want protocol.Capability) bool {
	return have&want != 0
}

// hasCap reports whether have includes every bit in want.
func hasCap(have, want protocol.Capability) bool {
	return have&want == want
}

func (h *TaskHandler) callerCaps(cid objproto.ConnectionID) protocol.Capability {
	return h.principalOf(cid).Held().Caps()
}

// childIndex builds the creatorHex → []childHex map used by the subtree walk
// and by the cascade in set_caps.
func (h *TaskHandler) childIndex() map[string][]string {
	return childIndexOf(h.Tasks)
}

// childIndexOf is childIndex over a store, for callers that hold one without
// a handler — the board's reach source.
func childIndexOf(s *TaskStore) map[string][]string {
	allTasks := s.List(0)
	children := make(map[string][]string, len(allTasks))
	for _, t := range allTasks {
		if t.CreatorTaskID.Id != ([16]byte{}) {
			pHex := hex.EncodeToString(t.CreatorTaskID.Id[:])
			children[pHex] = append(children[pHex], t.ID)
		}
	}
	return children
}

// walChildIndex adds the creator links of tasks the live store no longer
// holds. A pruned task's task_created still names its creator, which is the
// only place that edge survives -- and without it a restore could never be
// scope-gated, because the subtree walk would stop at the hole the prune left.
func walChildIndex(base map[string][]string, events []WALEvent) map[string][]string {
	out := make(map[string][]string, len(base))
	for k, v := range base {
		out[k] = append([]string(nil), v...)
	}
	seen := map[string]bool{}
	for k, v := range base {
		_ = k
		for _, c := range v {
			seen[c] = true
		}
	}
	for _, ev := range events {
		if ev.Type != "task_created" || ev.TaskID == "" || ev.CreatorTaskID == "" {
			continue
		}
		if seen[ev.TaskID] {
			continue // the live index already carries this edge
		}
		seen[ev.TaskID] = true
		out[ev.CreatorTaskID] = append(out[ev.CreatorTaskID], ev.TaskID)
	}
	return out
}

func (h *TaskHandler) scopeSet(cid objproto.ConnectionID, want protocol.Capability) (all bool, allowed map[string]bool) {
	return h.principalOf(cid).ActionSet(want)
}

func (h *TaskHandler) scopeSetWith(cid objproto.ConnectionID, want protocol.Capability, children map[string][]string) (all bool, allowed map[string]bool) {
	return h.principalOf(cid).ActionSetWith(want, children)
}

func (h *TaskHandler) conditionedScopeSet(cid objproto.ConnectionID, want protocol.Capability, children map[string][]string) (all bool, allowed map[string]bool, cond *authority.Condition) {
	return h.principalOf(cid).ConditionedActionSet(want, children)
}

func (h *TaskHandler) inScope(cid objproto.ConnectionID, want protocol.Capability, targetHex string) bool {
	return h.principalOf(cid).InScope(want, targetHex)
}

func (h *TaskHandler) authorize(cid objproto.ConnectionID, want protocol.Capability, targetHex string) bool {
	return h.principalOf(cid).Authorize(want, targetHex)
}

func (h *TaskHandler) authorizeObject(cid objproto.ConnectionID, want protocol.Capability, targetHex string, obj authority.Object) bool {
	return h.principalOf(cid).AuthorizeObject(want, targetHex, obj)
}

func (h *TaskHandler) inScopeIgnoringCondition(cid objproto.ConnectionID, want protocol.Capability, targetHex string) bool {
	return h.principalOf(cid).InScopeIgnoringCondition(want, targetHex)
}

// granter ignores callerCaps: the principal's held bits now are what every
// production caller passes (callerCaps(cid), or the open's capture of it at
// dispatch). The open's snapshot becomes an explicit gate.Held when its
// handler takes its principal from the gate.
func (h *TaskHandler) granter(cid objproto.ConnectionID, _ protocol.Capability) *authority.Granter {
	p := h.principalOf(cid)
	return p.Granter(p.Held())
}

// resumedCaps is the capability mask a resumed task will hold: re-granted by
// the resumer when the request overrides it, the record's otherwise — which may
// exceed the resumer's own (the resume bit's documented behaviour).
func (h *TaskHandler) resumedCaps(idHex string, override bool, g *authority.Granter, requested protocol.Capability) protocol.Capability {
	if override {
		return g.ChildCaps(requested)
	}
	rec, _ := h.Tasks.Get(idHex)
	return rec.Capabilities
}

func (h *TaskHandler) visibleToCaller(cid objproto.ConnectionID) (all bool, allowed map[string]bool) {
	return h.principalOf(cid).VisibleSet()
}

func (h *TaskHandler) listVisibleToCaller(cid objproto.ConnectionID) (all bool, allowed map[string]bool, parentHex string) {
	return h.principalOf(cid).ListVisible()
}
