package tui

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/on-keyday/agent-harness/cli"
)

// runnerReachTimeout is over the 6 s an attempt may take, for a fleet that
// takes turns (cli.ReachRunnersWith).
const runnerReachTimeout = time.Minute

// RunnerReachMsg is `runner reach`'s answer; ID is the one runner it was for,
// "" for several. Addresses is what the runner's detail shows below Text.
type RunnerReachMsg struct {
	ID        string
	Text      string
	Addresses string
	Err       error
}

// DoRunnerReach is `runner reach`, from the command line, the runners table
// and a runner's detail.
func DoRunnerReach(c *cli.Client, names []string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), runnerReachTimeout)
		defer cancel()
		var id string
		if len(names) == 1 {
			id = names[0]
		}
		rows, err := c.ReachRunnersWith(ctx, names)
		if err != nil {
			return RunnerReachMsg{ID: id, Err: err}
		}
		var sb strings.Builder
		cli.WriteRunnerReach(&sb, rows)
		msg := RunnerReachMsg{ID: id, Text: strings.TrimRight(sb.String(), "\n")}
		if len(rows) == 1 {
			sb.Reset()
			cli.WriteReachAddresses(&sb, rows[0])
			msg.Addresses = strings.TrimRight(sb.String(), "\n")
		}
		return msg
	}
}

// runnerReachCmd is DoRunnerReach, a variable so a test sees what a key or a
// typed line hands it.
var runnerReachCmd = DoRunnerReach

// `r` on the runners table tries the routes to the selected runner.
func (a *App) onRunnerReach(msg tea.KeyMsg) (tea.Cmd, bool) {
	r := a.runners.SelectedRunner()
	if r == nil {
		a.cmdresult.Append(WarnStyle.Render("no runner selected"))
		return nil, true
	}
	return a.reachRunner(r.Id.Hex()), true
}

func (a *App) reachRunner(id string) tea.Cmd {
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render("runner reach: not connected to server"))
		a.detail.SetReach(id, "(not connected)")
		return nil
	}
	a.cmdresult.Append(MutedStyle.Render("runner reach: trying the routes to " + id[:8] + "…"))
	a.detail.SetReach(id, "trying…")
	return runnerReachCmd(a.client, []string{id})
}

// runnerReached shows the answer in the results pane and in that runner's
// detail when it is still open, there with the addresses tried. The listing has the outcome too, so it is
// read again.
func (a *App) runnerReached(msg RunnerReachMsg) tea.Cmd {
	text := msg.Text
	if msg.Err != nil {
		text = msg.Err.Error()
		a.cmdresult.Append(ErrorStyle.Render(text))
	} else {
		a.cmdresult.Append(text)
	}
	if msg.Addresses != "" {
		text += "\n\naddresses tried:\n" + msg.Addresses
	}
	a.detail.SetReach(msg.ID, text)
	return a.refreshSnapshot()
}
