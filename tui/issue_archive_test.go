package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The issues modal's archive view (docs/superpowers/specs/2026-12-16-issue-archive-design.md):
// A switches to it, a archives the selected closed issue, u brings one back,
// and the keys that act on a live issue say so instead of sending a request
// the server would answer no_such_issue.

func closedRow(b byte, title string) protocol.IssueRow {
	return issueFixRow(b, title, protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped)
}

func TestIssuesArchiveViewShowsTheArchiveNotTheLiveList(t *testing.T) {
	a := issuesApp(t, closedRow(1, "live closed"), issueFixRow(2, "live open", protocol.IssueState_Open, protocol.IssueCloseReason_None))
	a.client = &cli.Client{}
	a.Update(IssueArchiveListMsg{Rows: []protocol.IssueRow{closedRow(7, "archived one")}})
	if v := a.issues.ModalView(""); strings.Contains(v, "archived one") {
		t.Fatalf("the live view shows an archived row:\n%s", v)
	}
	a = press(t, a, runes("A"))
	if !a.issues.archived {
		t.Fatal("A did not open the archive view")
	}
	v := a.issues.ModalView("")
	if !strings.Contains(v, "archived one") || strings.Contains(v, "live closed") || strings.Contains(v, "live open") {
		t.Errorf("the archive view lists the wrong rows:\n%s", v)
	}
	if !strings.Contains(v, "u unarchive") || strings.Contains(v, "E edit") {
		t.Errorf("the archive view's keys are the live view's:\n%s", v)
	}
	if got := a.issues.SelectedID(); !strings.HasPrefix(got, "07070707") {
		t.Errorf("selected %q, want the archived issue", got)
	}
	// a live list that arrives while the archive view is open does not replace its rows
	a.Update(IssueListMsg{Rows: []protocol.IssueRow{closedRow(9, "late live")}})
	if v := a.issues.ModalView(""); strings.Contains(v, "late live") || !strings.Contains(v, "archived one") {
		t.Errorf("a live answer overwrote the archive view:\n%s", v)
	}
	a = press(t, a, runes("A"))
	if v := a.issues.ModalView(""); !strings.Contains(v, "late live") || strings.Contains(v, "archived one") {
		t.Errorf("A did not return to the live list (with the answer that arrived meanwhile):\n%s", v)
	}
}

func TestIssuesArchiveAndUnarchiveKeysSendTheirVerbs(t *testing.T) {
	a := issuesApp(t, closedRow(1, "done"))
	a.client = &cli.Client{}
	// the live view: a sends issue archive (a command to the server, not a
	// warning); u is not offered here
	n := len(a.cmdresult.lines)
	m, cmd := a.Update(runes("a"))
	a = m.(*App)
	if cmd == nil || len(a.cmdresult.lines) != n {
		t.Errorf("a in the live view: cmd=%v new lines %v, want the verb sent with no warning", cmd != nil, a.cmdresult.lines[n:])
	}
	m, cmd = a.Update(runes("u"))
	a = m.(*App)
	if got := strings.Join(a.cmdresult.lines[n:], "\n"); cmd != nil || !strings.Contains(got, "open the archive view first") {
		t.Errorf("u in the live view: cmd=%v lines:\n%s", cmd != nil, got)
	}

	a.Update(IssueArchiveListMsg{Rows: []protocol.IssueRow{closedRow(7, "archived one")}})
	a = press(t, a, runes("A"))
	n = len(a.cmdresult.lines)
	m, cmd = a.Update(runes("u"))
	a = m.(*App)
	if cmd == nil || len(a.cmdresult.lines) != n {
		t.Errorf("u in the archive view: cmd=%v new lines %v, want the verb sent with no warning", cmd != nil, a.cmdresult.lines[n:])
	}
	m, cmd = a.Update(runes("a"))
	a = m.(*App)
	if got := strings.Join(a.cmdresult.lines[n:], "\n"); cmd != nil || !strings.Contains(got, "already archived") {
		t.Errorf("a in the archive view: cmd=%v lines:\n%s", cmd != nil, got)
	}
	for _, k := range []string{"E", "p", "c", "r"} {
		n = len(a.cmdresult.lines)
		m, cmd = a.Update(runes(k))
		a = m.(*App)
		if got := strings.Join(a.cmdresult.lines[n:], "\n"); cmd != nil || !strings.Contains(got, "archived issue is read-only") {
			t.Errorf("%s in the archive view: cmd=%v lines:\n%s", k, cmd != nil, got)
		}
	}
	// the control: c acts in the live view
	a = press(t, a, runes("A"))
	n = len(a.cmdresult.lines)
	m, cmd = a.Update(runes("c"))
	a = m.(*App)
	if cmd == nil || strings.Contains(strings.Join(a.cmdresult.lines[n:], "\n"), "read-only") {
		t.Errorf("c in the live view: cmd=%v, want the close sent", cmd != nil)
	}
}

func TestIssuesModalOpensOnTheLiveList(t *testing.T) {
	a := issuesApp(t, closedRow(1, "done"))
	a.client = &cli.Client{}
	a = press(t, a, runes("A"))
	a = press(t, a, tea.KeyMsg{Type: tea.KeyEsc})
	a = press(t, a, runes("Y"))
	if a.issues.archived {
		t.Error("the modal reopened on the archive view")
	}
}

// An issue event re-reads the archive's list too while its view is open, and
// only then.
func TestIssueEventRereadsTheArchiveOnlyInItsView(t *testing.T) {
	a := issuesApp(t, closedRow(1, "done"))
	a.client = &cli.Client{}
	a.Update(IssueListMsg{})
	if cmd := a.requestIssueArchiveList(); cmd != nil || a.issueArchInFlight {
		t.Fatal("the archive list was requested from the live view")
	}
	a = press(t, a, runes("A"))
	if !a.issueArchInFlight {
		t.Fatal("opening the archive view asked for no list")
	}
}
