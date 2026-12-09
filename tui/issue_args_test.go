package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The issue's own agent args in the new and edit forms (`issue new / edit
// --agent-arg`), typed with real keystrokes.

func TestIssueNewFormAgentArgs(t *testing.T) {
	f := NewIssueForm()
	f.OpenIssueNew("/r")
	typeIntoIssueForm(&f, "t")
	toRow(&f, issueLblArgs)
	typeIntoIssueForm(&f, `--model "o 3"`)
	if err := f.Check(); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if a := f.NewAction(); !reflect.DeepEqual(a.ExtraArgs, []string{"--model", "o 3"}) {
		t.Errorf("new args = %q", a.ExtraArgs)
	}
	typeIntoIssueForm(&f, ` "open`)
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "args") {
		t.Errorf("an unparsable args row passed Check: %v", err)
	}
}

func issueWithArgs(args ...string) protocol.IssueDetail {
	d := issueFixDetail(9, "retry it")
	d.SetAgent([]byte("claude"))
	d.AgentArgs = protocol.AgentArgsFromStrings(args)
	return d
}

func TestIssueEditFormAgentArgs(t *testing.T) {
	// Opened with the stored list, unchanged: nothing about args is sent.
	f := NewIssueForm()
	f.OpenIssueEdit(issueWithArgs("--model", "o 3"))
	if v := f.View(); !strings.Contains(v, `--model "o 3"`) && !strings.Contains(v, `--model 'o 3'`) {
		t.Errorf("the edit form does not show the stored args:\n%s", v)
	}
	toRow(&f, issueLblTitle)
	typeIntoIssueForm(&f, "x")
	if a := f.EditAction(); a.ExtraArgs != nil {
		t.Errorf("an untouched args row sent %q", a.ExtraArgs)
	}

	// Changed: the whole list.
	f = NewIssueForm()
	f.OpenIssueEdit(issueWithArgs("-a"))
	toRow(&f, issueLblArgs)
	typeIntoIssueForm(&f, " -b")
	if a := f.EditAction(); !reflect.DeepEqual(a.ExtraArgs, []string{"-a", "-b"}) {
		t.Errorf("changed args = %q", a.ExtraArgs)
	}

	// Emptied: the lone "" that clears.
	f = NewIssueForm()
	f.OpenIssueEdit(issueWithArgs("-a"))
	toRow(&f, issueLblArgs)
	for range "-a" {
		f.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	if err := f.Check(); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if a := f.EditAction(); !reflect.DeepEqual(a.ExtraArgs, []string{""}) {
		t.Errorf("emptied args = %q, want the clearing [\"\"]", a.ExtraArgs)
	}
}

// The decision form names the issue's args where they apply.
func TestIssueDecideFormShowsTheIssuesArgs(t *testing.T) {
	f := NewIssueForm()
	f.OpenIssueDecide(issueWithArgs("--model", "o3"), Authority{}, nil)
	f.SetSize(120, 40)
	if v := f.View(); !strings.Contains(v, "the issue's (--model o3)") {
		t.Errorf("the decision form does not name the issue's args:\n%s", v)
	}
	if o := f.DecideOpts(); o.AgentArgs != nil {
		t.Errorf("an empty args row named %q (it must leave the issue's to apply)", o.AgentArgs)
	}
}
