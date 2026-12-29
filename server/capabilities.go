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

// walChildIndex adds the parent links of tasks the live store no longer
// holds: the last one the WAL recorded for each (task_created, then any
// task_parent_changed), as a replay reads it. That is the only place the edge
// survives -- and without it a restore could never be
// scope-gated, because the subtree walk would stop at the hole the prune left.
func walChildIndex(base map[string][]string, events []WALEvent, live func(id string) bool) map[string][]string {
	out := make(map[string][]string, len(base))
	for k, v := range base {
		out[k] = append([]string(nil), v...)
	}
	parent := map[string]string{}
	var order []string
	for _, ev := range events {
		if ev.TaskID == "" || (ev.Type != "task_created" && ev.Type != "task_parent_changed") {
			continue
		}
		if _, seen := parent[ev.TaskID]; !seen {
			order = append(order, ev.TaskID)
		}
		parent[ev.TaskID] = ev.CreatorTaskID
	}
	for _, id := range order {
		if p := parent[id]; p != "" && !live(id) { // a live task's link is the store's
			out[p] = append(out[p], id)
		}
	}
	return out
}

// resumedCaps is the capability mask a resumed task will hold: re-granted by
// the resumer when the request overrides it, the record's otherwise — which may
// exceed the resumer's own (the resume bit's documented behaviour).
func resumedCaps(base grantBase, override bool, g *authority.Granter, requested protocol.Capability) protocol.Capability {
	if override {
		return g.ChildCaps(requested)
	}
	return base.caps
}
