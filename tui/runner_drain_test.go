package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

type drainCall struct {
	prefix string
	off    bool
}

func recordDrain(t *testing.T) *[]drainCall {
	t.Helper()
	var got []drainCall
	old := runnerDrainCmd
	runnerDrainCmd = func(_ *cli.Client, prefix string, off bool) tea.Cmd {
		got = append(got, drainCall{prefix, off})
		return nil
	}
	t.Cleanup(func() { runnerDrainCmd = old })
	return &got
}

// D on the runners table drains the selected runner, and undrains it when its
// row reads Draining; no runner sends nothing.
func TestRunnerDrainKey(t *testing.T) {
	got := recordDrain(t)
	a := New(Config{})
	a.client = &cli.Client{}
	a.onRunnerDrain(keyMsg("D"))
	if len(*got) != 0 {
		t.Fatalf("no runner selected: sent %+v", *got)
	}
	r := mRunner(0xaa, "lab", 7, "gmk", nil, 0xcd)
	for _, c := range []struct {
		status protocol.RunnerStatus
		off    bool
	}{{protocol.RunnerStatus_Idle, false}, {protocol.RunnerStatus_Busy, false}, {protocol.RunnerStatus_Draining, true}} {
		*got = nil
		r.Status = c.status
		a.runners.SetRows([]protocol.RunnerInfo{r})
		a.onRunnerDrain(keyMsg("D"))
		if len(*got) != 1 || !strings.HasPrefix((*got)[0].prefix, "aa") || (*got)[0].off != c.off {
			t.Errorf("%v: sent %+v, want off=%v", c.status, *got, c.off)
		}
	}
	if v := a.runners.View(); !strings.Contains(v, "Draining") {
		t.Errorf("the table does not say Draining:\n%s", v)
	}
}

func TestCmdlineRunnerDrain(t *testing.T) {
	got := recordDrain(t)
	a := New(Config{})
	a.client = &cli.Client{}
	_ = (tuiVerbs{a}).RunnerDrain(verb.RunnerDrainAction{RunnerID: "aabbccdd"})
	_ = (tuiVerbs{a}).RunnerDrain(verb.RunnerDrainAction{RunnerID: "aabbccdd", Off: true})
	if len(*got) != 2 || (*got)[0] != (drainCall{"aabbccdd", false}) || (*got)[1] != (drainCall{"aabbccdd", true}) {
		t.Fatalf("sent %+v", *got)
	}
}
