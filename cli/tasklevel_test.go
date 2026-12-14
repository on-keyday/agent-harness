package cli

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func lvlTask(id, creator byte) protocol.TaskInfo {
	var t protocol.TaskInfo
	t.Id.Id[0] = id
	t.CreatorTaskId.Id[0] = creator
	return t
}

func lvlHex(id byte) string {
	var t protocol.TaskID
	t.Id[0] = id
	return hex.EncodeToString(t.Id[:])
}

func TestTaskLevels(t *testing.T) {
	// 1 root; 2 <- 1; 3 <- 2; 5 <- 9 (9 not in the set); 7 <-> 8 cycle.
	tasks := []protocol.TaskInfo{
		lvlTask(1, 0), lvlTask(2, 1), lvlTask(3, 2), lvlTask(5, 9),
		lvlTask(7, 8), lvlTask(8, 7),
	}
	got := TaskLevels(tasks)
	want := map[byte]string{1: "0", 2: "1", 3: "2", 5: "1+"}
	for id, w := range want {
		if g := got[lvlHex(id)].String(); g != w {
			t.Errorf("task %d: level %q, want %q", id, g, w)
		}
	}
	for _, id := range []byte{7, 8} {
		if l := got[lvlHex(id)]; !l.AtLeast {
			t.Errorf("task %d on a cycle: %v, want a lower bound", id, l)
		}
	}
	if len(got) != len(tasks) {
		t.Errorf("TaskLevels has %d entries, want %d", len(got), len(tasks))
	}
}

func TestTaskLevelOfMissingTask(t *testing.T) {
	tasks := []protocol.TaskInfo{lvlTask(1, 0), lvlTask(2, 1)}
	if _, ok := TaskLevelOf(lvlHex(9), tasks); ok {
		t.Fatal("a task outside the set must have no level, not level 0")
	}
	if l, ok := TaskLevelOf(lvlHex(2), tasks); !ok || l.String() != "1" {
		t.Fatalf("TaskLevelOf(2) = %v %v, want 1", l, ok)
	}
}

func TestLsRowAndJSONCarryLevel(t *testing.T) {
	lr := &protocol.ListResultBody{Tasks: []protocol.TaskInfo{lvlTask(1, 0), lvlTask(2, 1), lvlTask(5, 9)}}
	var b strings.Builder
	renderList(lr, listWanted{}, &b)
	out := b.String()
	for _, want := range []string{" level=0", " level=1 ", " level=1+ "} {
		if !strings.Contains(out, want) {
			t.Errorf("ls output lacks %q:\n%s", want, out)
		}
	}
	b.Reset()
	renderListJSON(lr, listWanted{}, &b)
	var doc struct {
		Tasks []struct {
			Id         string `json:"id"`
			Level      *uint32
			LowerBound *bool `json:"level_lower_bound"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(b.String()), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Tasks) != 3 || doc.Tasks[1].Level == nil || *doc.Tasks[1].Level != 1 ||
		doc.Tasks[2].LowerBound == nil || !*doc.Tasks[2].LowerBound || *doc.Tasks[0].LowerBound {
		t.Errorf("json levels wrong: %s", b.String())
	}
}
