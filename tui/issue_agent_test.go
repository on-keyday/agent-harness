package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// The decision form's agent and args rows: `--agent` and `--agent-arg` for this
// decision only. Typed with real keystrokes.

func TestIssueDecideFormAgentAndArgs(t *testing.T) {
	f := NewIssueForm()
	f.OpenIssueDecide(issueFixDetail(9, "retry it"), Authority{}, nil)
	f.SetSize(120, 40)
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // proposal 0
	if o := f.DecideOpts(); o.Agent != "" || o.AgentArgs != nil {
		t.Fatalf("untouched rows sent agent %q args %q", o.Agent, o.AgentArgs)
	}

	toRow(&f, issueLblAgent)
	typeIntoIssueForm(&f, "codex")
	toRow(&f, issueLblArgs)
	typeIntoIssueForm(&f, `--model o3 --add-dir "C:/a b"`)
	if err := f.Check(); err != nil {
		t.Fatalf("Check: %v", err)
	}
	o := f.DecideOpts()
	if o.Agent != "codex" || !reflect.DeepEqual(o.AgentArgs, []string{"--model", "o3", "--add-dir", "C:/a b"}) {
		t.Errorf("opts agent %q args %q", o.Agent, o.AgentArgs)
	}

	typeIntoIssueForm(&f, ` "unclosed`)
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "args") {
		t.Errorf("an unparsable args row passed Check: %v", err)
	}
}

func TestIssueDecideFormDropRefusesAgent(t *testing.T) {
	f := NewIssueForm()
	f.OpenIssueDecide(issueFixDetail(9, "retry it"), Authority{}, nil)
	toRow(&f, issueLblAgent)
	typeIntoIssueForm(&f, "codex")
	toAction(&f)
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // drop
	toRow(&f, issueLblText)
	typeIntoIssueForm(&f, "no")
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "agent and args") {
		t.Errorf("a drop naming an agent: %v", err)
	}
}
