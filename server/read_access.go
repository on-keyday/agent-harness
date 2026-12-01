package server

import (
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// The accessors a request path reads stores through (authz gate spec §5.6).
// Each takes the gate value that admitted the read and reads only what that
// value covers; G2 (server/gate/storeaccess.go) keeps the raw reads they
// make out of request handlers.

// taskFor is the record of the task a task-bound permit was checked against
// (gate.ReadTarget); none for a permit that names no task.
func taskFor[L gate.TaskRead](h *TaskHandler, p gate.Permit[L]) (TaskEntry, bool) {
	id, ok := gate.ReadTarget(p)
	if !ok {
		return TaskEntry{}, false
	}
	return h.Tasks.Get(id)
}

// runnerOf is the registry entry of the runner t is assigned to, where t is
// the task p names (read through taskFor): a task entry read for one permit
// is no runner lookup for another.
func runnerOf[L gate.TaskRead](h *TaskHandler, p gate.Permit[L], t TaskEntry) (RunnerEntry, bool) {
	id, ok := gate.ReadTarget(p)
	if !ok || id != t.ID {
		return RunnerEntry{}, false
	}
	return h.Registry.GetByIdentity(t.AssignedTo)
}

// visibleTasks is every task in v, in the store's order.
func (h *TaskHandler) visibleTasks(v gate.VisibleSet) []TaskEntry {
	var out []TaskEntry
	for _, t := range h.Tasks.List(0) {
		if v.Has(t.ID) {
			out = append(out, t)
		}
	}
	return out
}

// runnersFor is the runner rows a listing shows: every registered runner, with
// its enrollment key's label, for a caller that sees every task, and none
// otherwise -- a confined caller cannot enumerate the operator's runner
// topology (hostnames, dial addresses, allowed roots; I2).
func (h *TaskHandler) runnersFor(v gate.VisibleSet) []protocol.RunnerInfo {
	if !v.All() {
		return nil
	}
	runners := h.Registry.List()
	out := make([]protocol.RunnerInfo, len(runners))
	for i, r := range runners {
		out[i] = toRunnerInfo(r)
		if r.Key != nil && h.RunnerKeys != nil {
			if rec, ok := h.RunnerKeys.Lookup(r.Key); ok {
				out[i].SetKeyLabel([]byte(rec.Label))
			}
		}
	}
	return out
}

// parentEntry is the record of the caller's parent hop, for the projected
// row (parentRow) a listing shows of it and nothing else.
func (h *TaskHandler) parentEntry(r gate.ParentRead) (TaskEntry, bool) {
	if r.Task() == "" {
		return TaskEntry{}, false
	}
	return h.Tasks.Get(r.Task())
}
