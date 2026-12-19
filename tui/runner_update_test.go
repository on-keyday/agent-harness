package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
)

// runner update from the TUI (runner-update spec §7): one confirmation that
// lists the tasks that end, then force.

type updateCall struct {
	ref   string
	force bool
}

func recordUpdates(t *testing.T) *[]updateCall {
	t.Helper()
	var got []updateCall
	old := runnerUpdateCmd
	t.Cleanup(func() { runnerUpdateCmd = old })
	runnerUpdateCmd = func(c *cli.Client, ref string, force bool) tea.Cmd {
		got = append(got, updateCall{ref, force})
		return func() tea.Msg { return nil }
	}
	return &got
}

func TestCmdlineRunnerUpdateForce(t *testing.T) {
	got := recordUpdates(t)
	a := New(Config{})
	a.client = &cli.Client{}
	_ = (tuiVerbs{a}).RunnerUpdate(verb.RunnerUpdateAction{RunnerID: "aabbccdd", Force: true})
	if len(*got) != 1 || !(*got)[0].force || (*got)[0].ref != "aabbccdd" {
		t.Fatalf("sent %+v", *got)
	}
}
