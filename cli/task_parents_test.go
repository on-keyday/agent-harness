package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// a has b, b has c; s is alone; o's creator is gone and it has p; q's creator
// is gone and it has nothing.
func parentsFixture() []protocol.TaskInfo {
	return []protocol.TaskInfo{
		treeTask('c', 'b', 30, "grandchild"),
		treeTask('s', 0, 15, "single"),
		treeTask('a', 0, 10, "root"),
		treeTask('p', 'o', 60, "orphan-child"),
		treeTask('b', 'a', 20, "child"),
		treeTask('o', 'x', 50, "orphan-parent"),
		treeTask('q', 'x', 55, "orphan-single"),
	}
}

func idBytes(ts []protocol.TaskInfo) string {
	var b strings.Builder
	for _, t := range ts {
		b.WriteByte(t.Id.Id[0])
	}
	return b.String()
}

func TestParentRootTasks(t *testing.T) {
	roots, n := ParentRootTasks(parentsFixture())
	if got := idBytes(roots); got != "ao" {
		t.Errorf("roots = %q, want ao (input order, no single, no child)", got)
	}
	for i, want := range []int{2, 1} {
		if got := n[taskHexOf(roots[i])]; got != want {
			t.Errorf("descendants of %c = %d, want %d", roots[i].Id.Id[0], got, want)
		}
	}
	if len(n) != 2 {
		t.Errorf("counts = %v, want the two parents only", n)
	}
}

func taskHexOf(t protocol.TaskInfo) string { return taskIDHexOrEmpty(t.Id.Id[:]) }

func TestParentTreeTasksKeepsWholeTrees(t *testing.T) {
	if got := idBytes(ParentTreeTasks(parentsFixture())); got != "capbo" {
		t.Errorf("tasks = %q, want capbo", got)
	}
	if got := ParentTreeTasks([]protocol.TaskInfo{treeTask('s', 0, 1, "x")}); len(got) != 0 {
		t.Errorf("a lone task was kept: %q", idBytes(got))
	}
}

func renderParents(o ListParentsOpts) string {
	var b bytes.Buffer
	renderListParents(&protocol.ListResultBody{Tasks: parentsFixture()}, listWanted{}, &b, o, time.Unix(100, 0))
	return b.String()
}

func TestRenderListParents(t *testing.T) {
	for name, o := range map[string]ListParentsOpts{"flat": {}, "ordered": {Order: OrderRepo}} {
		out := renderParents(o)
		for _, want := range []string{`prompt="root"`, `prompt="orphan-parent"`, "parents: 2 of the 7 tasks listed\n"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: missing %q:\n%s", name, want, out)
			}
		}
		for _, not := range []string{`"child"`, `"grandchild"`, `"single"`, `"orphan-single"`} {
			if strings.Contains(out, not) {
				t.Errorf("%s: %s is listed:\n%s", name, not, out)
			}
		}
	}
}

// The server counts every record, so a parent whose children the finished
// bound left out of the listing is still one.
func TestParentRootsCountsUnlistedChildren(t *testing.T) {
	root := treeTask('a', 0, 10, "root")
	root.Descendants = 4
	child := treeTask('b', 'x', 20, "orphan")
	ts := []protocol.TaskInfo{root, child}
	roots, n := ParentRootTasks(ts)
	if idBytes(roots) != "a" || n[taskHexOf(root)] != 4 {
		t.Errorf("roots = %q, counts = %v; want a with 4", idBytes(roots), n)
	}
	if got := idBytes(ParentTreeTasks(ts)); got != "a" {
		t.Errorf("tree = %q, want a", got)
	}
	// A child's own count does not make it a root.
	mid := treeTask('c', 'a', 30, "mid")
	mid.Descendants = 2
	if roots, _ := ParentRootTasks([]protocol.TaskInfo{root, mid}); idBytes(roots) != "a" {
		t.Errorf("roots = %q, want a alone", idBytes(roots))
	}
}

func TestRenderListParentsTree(t *testing.T) {
	out := renderParents(ListParentsOpts{Tree: true})
	for _, want := range []string{`"root"`, `"child"`, `"grandchild"`, `"orphan-parent"`, `"orphan-child"`, "└─ "} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	for _, not := range []string{`"single"`, `"orphan-single"`} {
		if strings.Contains(out, not) {
			t.Errorf("%s is drawn:\n%s", not, out)
		}
	}
}

func TestRenderListParentsJSON(t *testing.T) {
	var doc struct {
		Tasks []struct {
			Prompt string  `json:"prompt"`
			Group  *string `json:"group"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(renderParents(ListParentsOpts{JSON: true})), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Tasks) != 2 || doc.Tasks[0].Prompt != "root" || doc.Tasks[1].Prompt != "orphan-parent" || doc.Tasks[0].Group != nil {
		t.Errorf("tasks = %+v", doc.Tasks)
	}
}
