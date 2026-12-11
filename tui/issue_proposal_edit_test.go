package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// The edit form's proposal rows (`issue edit --proposal N --text T`), typed
// with real keystrokes.

func TestIssueEditFormRewritesOneProposal(t *testing.T) {
	f := NewIssueForm()
	f.OpenIssueEdit(issueFixDetail(9, "retry it", "pin the seed"))
	if v := f.View(); !strings.Contains(v, "proposal [1]") || !strings.Contains(v, "pin the seed") {
		t.Fatalf("the edit form does not show the proposals by number:\n%s", v)
	}
	toRow(&f, issueEditProposalLabel(1))
	typeIntoIssueForm(&f, " to 42")
	if err := f.Check(); err != nil {
		t.Fatalf("Check: %v", err)
	}
	a := f.EditAction()
	if !a.ProposalPresent || a.Proposal != 1 || a.Text != "pin the seed to 42" {
		t.Errorf("action = present %v [%d] %q, want [1] %q", a.ProposalPresent, a.Proposal, a.Text, "pin the seed to 42")
	}
	if a.Title != "" || a.BodyPresent || a.ExtraArgs != nil {
		t.Errorf("an untouched row was sent: %+v", a)
	}

	// A second changed proposal: one per edit.
	toRow(&f, issueEditProposalLabel(0))
	typeIntoIssueForm(&f, "!")
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "one proposal") {
		t.Errorf("two changed proposals passed Check: %v", err)
	}

	// Emptied: there is no removing a proposal.
	f = NewIssueForm()
	f.OpenIssueEdit(issueFixDetail(9, "ab"))
	toRow(&f, issueEditProposalLabel(0))
	f.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	f.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "cannot be emptied") {
		t.Errorf("an emptied proposal passed Check: %v", err)
	}
}

// A row holds one line: a stored body or proposal with a newline must not read
// as changed when untouched (it would be sent back flattened).
func TestIssueEditFormUntouchedMultiLineIsNotChanged(t *testing.T) {
	d := issueFixDetail(9, "line one\nline two")
	d.SetBody([]byte("para one\n\npara two"))
	f := NewIssueForm()
	f.OpenIssueEdit(d)
	toRow(&f, issueLblTitle)
	typeIntoIssueForm(&f, "x")
	a := f.EditAction()
	if a.BodyPresent || a.ProposalPresent {
		t.Errorf("untouched multi-line rows were sent: body %v proposal %v", a.BodyPresent, a.ProposalPresent)
	}
}
