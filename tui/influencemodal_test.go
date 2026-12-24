package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func influenceApp(t *testing.T) (*App, func(byte) string) {
	t.Helper()
	a := New(Config{})
	a.width, a.height = 160, 40
	id := func(b byte) (x protocol.TaskID) { x.Id[0] = b; return x }
	setAuditTasks(a,
		protocol.TaskInfo{Id: id(0xaa), Status: protocol.TaskStatus_Running, Capabilities: protocol.Capability_Cancel},
		protocol.TaskInfo{Id: id(0xbb), CreatorTaskId: id(0xaa), Status: protocol.TaskStatus_Running, CreatedAt: 3},
		protocol.TaskInfo{Id: id(0xc1), CreatorTaskId: id(0xaa), Status: protocol.TaskStatus_Failed, CreatedAt: 2},
		protocol.TaskInfo{Id: id(0xc2), CreatorTaskId: id(0xaa), Status: protocol.TaskStatus_Failed, CreatedAt: 1})
	return a, func(b byte) string { return FormatTaskID(id(b)) }
}

// Enter on a child puts it in the middle, where its parent is above it;
// backspace comes back; enter on a finished group unfolds it.
func TestInfluenceModalMovesTheMiddle(t *testing.T) {
	a, hex := influenceApp(t)
	tuiVerbs{a: a}.CapsReach(verb.CapsReachAction{TaskID: hex(0xaa), Around: true})
	if !a.influence.IsOpen() || a.influence.Selected() != hex(0xaa) {
		t.Fatalf("not open on the task:\n%s", a.influence.View())
	}
	if v := a.influence.View(); !strings.Contains(v, "this task acts on: 3") || !strings.Contains(v, "2 finished  cancel (parent)") {
		t.Fatalf("picture:\n%s", v)
	}
	for a.influence.Selected() != hex(0xbb) {
		a = press(t, a, runes("j"))
	}
	a = press(t, a, enter)
	if v := a.influence.View(); a.influence.in.TaskID != hex(0xbb) || !strings.Contains(v, "acts on this task: 1") {
		t.Fatalf("child in the middle:\n%s", v)
	}
	a = press(t, a, tea.KeyMsg{Type: tea.KeyBackspace})
	if a.influence.in.TaskID != hex(0xaa) {
		t.Fatal("backspace did not go back")
	}
	a = press(t, a, runes("jjjjjjjj"), enter) // stops on the last line, the group
	if v := a.influence.View(); !strings.Contains(v, "c1000000") || !strings.Contains(v, "c2000000") {
		t.Fatalf("group did not unfold:\n%s", v)
	}
	a = press(t, a, tea.KeyMsg{Type: tea.KeyEsc})
	if a.influence.IsOpen() {
		t.Fatal("esc did not close")
	}
}

// A task that ends above the cursor must not hand enter to its neighbour, and
// a middle that left the listing says so instead of drawing an empty picture.
func TestInfluenceModalKeepsItsPlace(t *testing.T) {
	a, hex := influenceApp(t)
	a.openInfluence(hex(0xbb), 0)
	for a.influence.Selected() != hex(0xaa) {
		a = press(t, a, runes("k"))
	}
	a.influence.SetTasks(a.auditTasks())
	if a.influence.Selected() != hex(0xaa) {
		t.Errorf("cursor moved to %q", a.influence.Selected())
	}
	a.influence.SetTasks(nil)
	if v := a.influence.View(); !strings.Contains(v, "no such task") {
		t.Errorf("gone middle:\n%s", v)
	}
}
