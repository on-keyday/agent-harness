package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// r on the runners table and in a runner's detail, and the typed line, all ask
// for the same; the answer shows in the detail it was asked from and in no
// other.
func TestRunnerReach(t *testing.T) {
	var got [][]string
	old := runnerReachCmd
	runnerReachCmd = func(_ *cli.Client, names []string) tea.Cmd { got = append(got, names); return nil }
	t.Cleanup(func() { runnerReachCmd = old })
	a := New(Config{})
	a.width, a.height = 120, 60
	a.client = &cli.Client{}
	a.onRunnerReach(keyMsg("r"))
	if len(got) != 0 {
		t.Fatalf("no runner selected: %v", got)
	}
	r := mRunner(0xaa, "lab", 7, "gmk", nil, 0xcd)
	a.runners.SetRows([]protocol.RunnerInfo{r})
	a.focus = focusRunners
	a.updateKey(keyMsg("r"))
	a.updateKey(keyMsg("d"))
	if !a.detail.IsOpen() || !strings.Contains(a.detail.body, "routes:") {
		t.Fatalf("the detail does not say the routes:\n%s", a.detail.body)
	}
	a.detail.SetSize(120, 60)
	if !strings.Contains(a.detail.View(), "r: reach") {
		t.Error("the detail does not offer r")
	}
	a.updateKey(keyMsg("r"))
	_ = (tuiVerbs{a}).RunnerReach(verb.RunnerReachAction{})
	if len(got) != 3 || got[0][0] != r.Id.Hex() || got[1][0] != r.Id.Hex() || len(got[2]) != 0 {
		t.Fatalf("asked %v", got)
	}
	long := "alpha  ok  none  " + strings.Repeat("tried this and that ", 12) + "END"
	a.runnerReached(RunnerReachMsg{ID: strings.Repeat("b", 32), Text: "of another"})
	if strings.Contains(a.detail.View(), "of another") {
		t.Error("another runner's answer is shown")
	}
	a.runnerReached(RunnerReachMsg{ID: r.Id.Hex(), Text: long})
	if v := a.detail.View(); !strings.Contains(v, "reach from here") || !strings.Contains(v, "END") {
		t.Errorf("the answer is not shown whole:\n%s", v)
	}
	was := strings.Join(a.cmdresult.lines, "\n")
	a.runnerReached(RunnerReachMsg{ID: r.Id.Hex(), Text: "none", Addresses: "runner  192.0.2.7:4  local  no answer"})
	if v := a.detail.View(); !strings.Contains(v, "addresses tried:") || !strings.Contains(v, "192.0.2.7:4  local  no answer") {
		t.Errorf("the detail does not show the addresses:\n%s", v)
	}
	if now := strings.Join(a.cmdresult.lines, "\n"); now == was || strings.Contains(now, "192.0.2.7") {
		t.Errorf("the results pane has the addresses, or no answer:\n%s", now)
	}
	a.detail.Open("Task detail", "x")
	a.runnerReached(RunnerReachMsg{ID: r.Id.Hex(), Text: "late"})
	if strings.Contains(a.detail.View(), "late") {
		t.Error("a late answer went to another popup")
	}
}

// The key hint is no wider than the popup's body: it once pushed the frame past
// an 80-column terminal. The block of `r` is wrapped again on a resize.
func TestDetailFitsTheTerminal(t *testing.T) {
	long := strings.Repeat("a line\n", 60)
	reach := "host1 ok ok ok " + strings.Repeat("word ", 30) + "END"
	for name, open := range map[string]func(*DetailPopup){
		"runner": func(d *DetailPopup) { d.OpenRunner("ab", long); d.SetReach("ab", reach) },
		"task":   func(d *DetailPopup) { d.Open("Task detail", long); d.WatchTranscripts("cd", "block") },
	} {
		d := NewDetailPopup()
		d.SetSize(200, 40)
		open(&d)
		for _, w := range []int{120, 80, 60} {
			d.SetSize(w, 24)
			v := d.View()
			if got := lipgloss.Width(v); got > w {
				t.Errorf("%s: %d columns wide on a terminal of %d", name, got, w)
			}
			if name == "runner" && !strings.Contains(v, "END") {
				t.Errorf("%d columns: the end of the reach block is cut off", w)
			}
		}
	}
}
