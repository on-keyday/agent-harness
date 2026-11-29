package server

import (
	"encoding/hex"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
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
