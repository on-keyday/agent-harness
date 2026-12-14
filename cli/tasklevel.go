package cli

import (
	"encoding/hex"
	"strconv"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// TaskLevel is how many generations a task sits below a root task: the number
// of ancestors along its creator links (TaskInfo.CreatorTaskId, the link
// set-parent moves), a root being 0.
//
// It is computed by the viewer from the task set it holds, not carried on the
// wire. A chain that leaves the set at a creator that is not the zero id — the
// creator is outside the viewer's reach, or pruned — has at least that many
// ancestors, so N is then a lower bound (AtLeast) and renders as "N+".
//
// It is NOT spawn-depth. spawn-depth is how many more generations may be
// created below the task (stamped parent-1 at creation); level is how many
// generations the task sits below a root. TaskLevelHelp says so where a value
// is shown.
type TaskLevel struct {
	N       int
	AtLeast bool
}

// The two halves of the help every surface shows beside a level, separately
// because a narrow surface (the TUI picker) wants two lines.
const (
	TaskLevelHelpSpawnDepth = "spawn-depth is how many more generations may be created below this task"
	TaskLevelHelpLevel      = "level is how many generations this task sits below a root"
	// TaskLevelHelp is both, as a tooltip.
	TaskLevelHelp = TaskLevelHelpSpawnDepth + "; " + TaskLevelHelpLevel
)

// String is "2" or, for a lower bound, "2+".
func (l TaskLevel) String() string {
	s := strconv.Itoa(l.N)
	if l.AtLeast {
		s += "+"
	}
	return s
}

// TaskLevels is the level of every task in tasks, keyed by hex task id. It is
// the one place the creator chain is counted: every surface that shows a level
// takes it from here (the browser through the wasm bridge's snapshot).
//
// Each walk stops after len(tasks) steps, so a creator cycle (which the server
// refuses to build but a replayed record could carry) terminates; a task on a
// cycle reports the steps taken as a lower bound.
func TaskLevels(tasks []protocol.TaskInfo) TaskLevelSet {
	byID := make(map[string]protocol.TaskInfo, len(tasks))
	for _, t := range tasks {
		byID[hex.EncodeToString(t.Id.Id[:])] = t
	}
	out := make(TaskLevelSet, len(tasks))
	for id := range byID {
		out[id] = taskLevelOf(id, byID)
	}
	return out
}

// TaskLevelOf is the level of the task with hex id id within tasks, and false
// when tasks does not hold it: a task outside the snapshot has no level, and
// 0 would read as "a root".
func TaskLevelOf(id string, tasks []protocol.TaskInfo) (TaskLevel, bool) {
	byID := make(map[string]protocol.TaskInfo, len(tasks))
	for _, t := range tasks {
		byID[hex.EncodeToString(t.Id.Id[:])] = t
	}
	if _, ok := byID[id]; !ok {
		return TaskLevel{}, false
	}
	return taskLevelOf(id, byID), true
}

func taskLevelOf(id string, byID map[string]protocol.TaskInfo) TaskLevel {
	var zero protocol.TaskID
	n := 0
	cur := byID[id]
	for step := 0; step < len(byID); step++ {
		if cur.CreatorTaskId == zero {
			return TaskLevel{N: n}
		}
		n++
		next, ok := byID[hex.EncodeToString(cur.CreatorTaskId.Id[:])]
		if !ok {
			return TaskLevel{N: n, AtLeast: true}
		}
		cur = next
	}
	return TaskLevel{N: n, AtLeast: true}
}

// TaskLevelSet is TaskLevels' result.
type TaskLevelSet map[string]TaskLevel

// Of is the task's level in the set, nil when the set does not hold it.
func (s TaskLevelSet) Of(t *protocol.TaskInfo) *TaskLevel {
	if l, ok := s[hex.EncodeToString(t.Id.Id[:])]; ok {
		return &l
	}
	return nil
}
