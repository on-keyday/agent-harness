package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The decision form's action row: start a task (the default) or drop the issue.
// A drop keeps the text as its reason and sends nothing the task would hold.

func toAction(f *IssueFormModel) {
	for f.rows[f.cur].kind != issueRowMode {
		f.Update(tea.KeyMsg{Type: tea.KeyTab})
	}
}

func TestIssueDecideFormDropSendsTheReasonAndNoAuthority(t *testing.T) {
	au := Authority{Caps: protocol.Capability_Spawn | protocol.Capability_FileRead, Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}}
	f := decideForm(au, "retry it")
	f.seen = 777                             // the issue's edited_at as the form read it
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // a proposal is picked, then the drop must ignore it
	f.Update(tea.KeyMsg{Type: tea.KeyTab})   // text
	typeIntoIssueForm(&f, "fixed on main already")
	toAction(&f)
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // drop
	if !strings.Contains(f.View(), "closes the issue as dropped") {
		t.Errorf("the form does not say a drop starts no task:\n%s", f.View())
	}
	f.Update(tea.KeyMsg{Type: tea.KeyTab}) // submit
	if !f.Update(tea.KeyMsg{Type: tea.KeyEnter}) {
		t.Fatalf("enter on [ submit ] did not submit a drop; err=%q", f.err)
	}
	o := f.DecideOpts()
	if !o.Drop || o.Text != "fixed on main already" {
		t.Errorf("opts = drop %v text %q, want a drop with the reason", o.Drop, o.Text)
	}
	if o.ProposalPresent || o.Deadline != nil || o.Caps != nil || o.Scope != nil || o.DelegateCaps != nil {
		t.Errorf("a drop carried what a task would hold: %+v", o)
	}
	if o.SeenEditedAt != 777 {
		t.Error("a drop lost the staleness check: an issue edited since it was read must refuse it")
	}
}

func TestIssueDecideFormDropNeedsAReason(t *testing.T) {
	f := decideForm(Authority{}, "retry it")
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // a proposal alone is enough to START a task…
	toAction(&f)
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // …but not to drop
	if err := f.Check(); err == nil {
		t.Error("a drop with no reason passed Check: the reason is what a drop keeps")
	}
	// Toggling back makes it a start again, and the picked proposal is still there.
	f.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if err := f.Check(); err != nil {
		t.Errorf("back to starting a task: %v", err)
	}
	if o := f.DecideOpts(); o.Drop || !o.ProposalPresent {
		t.Errorf("opts after toggling back = %+v, want a start with the proposal", o)
	}
}
