package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The decision form's task row (issue-tracker spec, Amendment 4): empty starts
// a new task; an id or prefix of an ended task in the list resumes that task,
// and conv also resumes its conversation.

func taskInfo(b byte, st protocol.TaskStatus, endedAt uint64) protocol.TaskInfo {
	var t protocol.TaskInfo
	for i := range t.Id.Id {
		t.Id.Id[i] = b
	}
	t.Status, t.EndedAt = st, endedAt
	t.SetRepoPath([]byte("/repo"))
	t.SetPrompt([]byte("the earlier work"))
	return t
}

func toRow(f *IssueFormModel, label string) {
	for f.rows[f.cur].label != label {
		f.Update(tea.KeyMsg{Type: tea.KeyTab})
	}
}

func TestIssueDecideFormResumesANamedEndedTask(t *testing.T) {
	ended, live, other := taskInfo(0xab, protocol.TaskStatus_Succeeded, 2), taskInfo(0xac, protocol.TaskStatus_Running, 0), taskInfo(0xcd, protocol.TaskStatus_Failed, 1)
	f := NewIssueForm()
	f.OpenIssueDecide(issueFixDetail(9, "retry it"), Authority{}, []protocol.TaskInfo{live, other, ended})
	f.SetSize(120, 40)
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // proposal 0
	if o := f.DecideOpts(); o.Task != "" || o.ResumeConversation {
		t.Fatalf("an empty task row named task %q", o.Task)
	}
	if v := f.View(); !strings.Contains(v, "a new task (2 ended tasks can be named)") {
		t.Errorf("the form does not say an empty row starts a new task, or offered the live task:\n%s", v)
	}

	toRow(&f, issueLblTask)
	typeIntoIssueForm(&f, "ac") // the live task: not offered
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "no ended task") {
		t.Errorf("a live task's prefix passed Check: %v", err)
	}
	f.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	typeIntoIssueForm(&f, "b") // "ab": the ended one
	toRow(&f, issueLblConv)
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // conv on
	if err := f.Check(); err != nil {
		t.Fatalf("Check: %v", err)
	}
	o := f.DecideOpts()
	if o.Task != strings.Repeat("ab", 16) || !o.ResumeConversation || !o.ProposalPresent || o.Proposal != 0 {
		t.Errorf("opts task %q conv %v proposal %d/%v, want the ended task with its conversation", o.Task, o.ResumeConversation, o.Proposal, o.ProposalPresent)
	}
	if v := f.View(); !strings.Contains(v, "resume abababab") || !strings.Contains(v, "needs issue_decide and resume") {
		t.Errorf("the form does not show what it resumes:\n%s", v)
	}
}

// conv without a task, and a drop with one, are refused before anything is sent.
func TestIssueDecideFormTaskRowRefusals(t *testing.T) {
	f := NewIssueForm()
	f.OpenIssueDecide(issueFixDetail(9, "retry it"), Authority{}, []protocol.TaskInfo{taskInfo(0xab, protocol.TaskStatus_Succeeded, 1)})
	f.Update(tea.KeyMsg{Type: tea.KeyRight})
	toRow(&f, issueLblConv)
	f.Update(tea.KeyMsg{Type: tea.KeyRight})
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "name the task") {
		t.Errorf("conv with no task: %v", err)
	}
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // conv off
	toRow(&f, issueLblTask)
	typeIntoIssueForm(&f, "ab")
	toAction(&f)
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // drop
	toRow(&f, issueLblText)
	typeIntoIssueForm(&f, "no")
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "a drop starts no task") {
		t.Errorf("a drop naming a task: %v", err)
	}
}
