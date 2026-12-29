package tui

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func levelTask(id, creator byte, descendants uint32) protocol.TaskInfo {
	var t protocol.TaskInfo
	t.Id.Id[0] = id
	t.CreatorTaskId.Id[0] = creator
	t.Descendants = descendants
	return t
}

// The re-grant picker shows the target's current descendants and level beside
// the spawn limits, and omits the line (not "level 0") when the target is not
// in the snapshot it was handed.
func TestPickerShowsCurrentDescendantsAndLevel(t *testing.T) {
	root, mid, leaf := levelTask(1, 0, 2), levelTask(2, 1, 1), levelTask(3, 2, 0)
	all := []protocol.TaskInfo{root, mid, leaf}

	var m AuthorityPickerModel
	m.SetSize(200, 80)
	m.OpenRegrant(mid, all)
	cursorTo(t, &m, rowMaxDescendants)
	if v := m.View(); !strings.Contains(v, "now: descendants 1, level 1") {
		t.Errorf("mid task: no now: line in\n%s", v)
	}

	m.OpenRegrant(leaf, all)
	cursorTo(t, &m, rowMaxDescendants)
	if v := m.View(); !strings.Contains(v, "now: descendants 0, level 2") {
		t.Errorf("leaf: no now: line (a zero descendants is a measurement) in\n%s", v)
	}

	// A hidden ancestor makes the level a lower bound.
	m.OpenRegrant(leaf, []protocol.TaskInfo{leaf})
	cursorTo(t, &m, rowMaxDescendants)
	if v := m.View(); !strings.Contains(v, "level 1+") {
		t.Errorf("missing ancestor: want level 1+ in\n%s", v)
	}

	m.OpenRegrant(mid, nil)
	cursorTo(t, &m, rowMaxDescendants)
	if v := m.View(); strings.Contains(v, "now:") {
		t.Errorf("target not in the snapshot: the now: line must be absent:\n%s", v)
	}
}

func TestTaskDetailShowsLevel(t *testing.T) {
	task := levelTask(3, 2, 0)
	l := cli.TaskLevel{N: 2}
	if got := formatTaskDetail(task, nil, &l, nil); !strings.Contains(got, "level:         2") {
		t.Errorf("no level line:\n%s", got)
	}
	l = cli.TaskLevel{N: 2, AtLeast: true}
	if got := formatTaskDetail(task, nil, &l, nil); !strings.Contains(got, "level:         2+") {
		t.Errorf("no 2+ line:\n%s", got)
	}
	if got := formatTaskDetail(task, nil, nil, nil); strings.Contains(got, "level:") {
		t.Errorf("level line printed with no level:\n%s", got)
	}
}
