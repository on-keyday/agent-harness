package tui

import (
	"errors"
	"fmt"
	"math"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
	"github.com/on-keyday/agent-harness/cli"
)

// TopologyModal is the TUI face of `topology`: server → machine → runner →
// task, drawn from cli.TopologyLines. Enter opens a line where the TUI shows
// it, or unfolds a runner's remaining tasks.
type TopologyModal struct {
	open bool
	top  cli.Topology
	// all holds the runners whose tasks are listed to the last one ("" for the
	// tasks on no listed runner).
	all           map[string]bool
	lines         []cli.TopologyLine
	cursor        int
	width, height int
}

func (m *TopologyModal) IsOpen() bool     { return m.open }
func (m *TopologyModal) Close()           { m.open = false }
func (m *TopologyModal) SetSize(w, h int) { m.width, m.height = w, h }

func (m *TopologyModal) Open(top cli.Topology) {
	*m = TopologyModal{open: true, all: map[string]bool{}, width: m.width, height: m.height}
	m.Set(top)
}

// Set redraws over a fresh listing, keeping the cursor on what it names. When
// that is gone the cursor stays at its place, on the nearest line enter works
// on.
func (m *TopologyModal) Set(top cli.Topology) {
	kind, key := m.Selected()
	m.top = top
	m.lines = cli.TopologyLines(top, func(runner string) int {
		if m.all[runner] {
			return math.MaxInt
		}
		return cli.TopologyTaskRows
	})
	for i, l := range m.lines {
		if kind != "" && l.Kind == kind && l.Key == key {
			m.cursor = i
			return
		}
	}
	m.cursor = max(min(m.cursor, len(m.lines)-1), 0)
	if !m.selectable(m.cursor) {
		m.Move(1)
	}
	if !m.selectable(m.cursor) {
		m.Move(-1)
	}
}

func (m *TopologyModal) selectable(i int) bool {
	if i < 0 || i >= len(m.lines) {
		return false
	}
	switch m.lines[i].Kind {
	case "machine", "runner", "task", "more", "client":
		return true
	}
	return false
}

// Move steps to the next line in delta's direction (+1 or -1) that enter works
// on; it stays when there is none.
func (m *TopologyModal) Move(delta int) {
	for i := m.cursor + delta; i >= 0 && i < len(m.lines); i += delta {
		if m.selectable(i) {
			m.cursor = i
			return
		}
	}
}

// Selected is what the cursor's line is about: cli.TopologyLine's Kind and
// Key, "" and "" when it is on none.
func (m *TopologyModal) Selected() (kind, key string) {
	if !m.selectable(m.cursor) {
		return "", ""
	}
	l := m.lines[m.cursor]
	return l.Kind, l.Key
}

// Unfold lists every task of runner.
func (m *TopologyModal) Unfold(runner string) {
	m.all[runner] = true
	m.Set(m.top)
}

// topologyFullRows is the space under the list for the selected line's text,
// whose end (a relay, a doubt about the box) a narrow terminal cuts off above.
const topologyFullRows = 2

func (m TopologyModal) full() []string {
	out := make([]string, topologyFullRows)
	if !m.selectable(m.cursor) {
		return out
	}
	w := m.width - 4
	if text := m.lines[m.cursor].Text; runewidth.StringWidth(text) > w {
		text = strings.TrimLeft(text, "│├└─ ")
		for i := range out {
			out[i] = runewidth.Truncate(text, w, "")
			text = text[len(out[i]):]
		}
		if text != "" {
			out[len(out)-1] = runewidth.Truncate(out[len(out)-1], w-1, "") + "…"
		}
	}
	return out
}

func (m TopologyModal) View() string {
	clip := lipgloss.NewStyle().MaxWidth(m.width - 4) // border + padding
	title := fmt.Sprintf("machines: %d · runners: %d", len(m.top.Machines), m.top.RunnerCount)
	if m.top.RunnersWithheld {
		title = "machines"
	}
	lines := make([]string, 0, len(m.lines))
	for i, l := range m.lines {
		s := fitCells(l.Text, m.width-4)
		switch {
		case i == m.cursor && m.selectable(i):
			s = CursorStyle.Render(s)
		case l.Kind == "note" || l.Kind == "agents" || l.Kind == "more":
			s = MutedStyle.Render(s)
		case l.Kind == "machine" || l.Kind == "server":
			s = HeaderStyle.Render(s)
		}
		lines = append(lines, s)
	}
	body := clip.Render(HeaderStyle.Render(title))
	// Beside the list: the box's two border lines, the title, the selected
	// line in full, the arrows' line and the footer.
	for _, l := range visibleWindow(lines, m.cursor, max(m.height-5-topologyFullRows, 1)) {
		body += "\n" + l
	}
	body += "\n" + strings.Join(m.full(), "\n")
	body += "\n" + clip.Render(MutedStyle.Render("← runner dialed, → server side dialed; under ← agents go direct (inferred)"))
	body += "\n" + clip.Render(FooterStyle.Render("↑↓: select · enter: open / more tasks · Esc: close"))
	return PanelStyleFocused.Padding(0, 1).Width(m.width - 2).Render(body)
}

func (a *App) buildTopology() cli.Topology {
	return cli.BuildTopology(cli.TopologyInput{Runners: a.runnersSnapshot, RunnersWithheld: a.runnersWithheld,
		RunnersLimited: a.runnersLimited, Tasks: a.auditTasks(), Conns: a.connsModal.rowConns, ConnsErr: a.connsErr})
}

// errConnsUnread stands for the connections until a snapshot of them arrives.
var errConnsUnread = errors.New("not read yet")

// openTopology draws the listing held now; the snapshot and the task events
// redraw it (refreshTasksTable). The connections are the conns modal's rows,
// which the conns.status events keep current from a snapshot on.
func (a *App) openTopology() tea.Cmd {
	a.topology.SetSize(a.width, a.overlayHeight())
	a.topology.Open(a.buildTopology())
	return a.readTopologyConns()
}

func (a *App) readTopologyConns() tea.Cmd {
	if a.client == nil {
		return nil
	}
	return DoConnSnapshot(a.client)
}

// redrawTopology is for a change of the connections; a listing's goes through
// refreshTasksTable.
func (a *App) redrawTopology() {
	if a.topology.IsOpen() {
		a.topology.Set(a.buildTopology())
	}
}

func (a *App) onTopology(tea.KeyMsg) (tea.Cmd, bool) { return a.openTopology(), true }

func (a *App) inTopology(msg tea.KeyMsg) tea.Cmd {
	// A fast `jj` arrives as one KeyRunes message; take it a key at a time.
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 {
		for _, r := range msg.Runes {
			if a.topology.IsOpen() {
				a.inTopology(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			}
		}
		return nil
	}
	switch msg.String() {
	case "esc", "q":
		a.topology.Close()
	case "up", "k":
		a.topology.Move(-1)
	case "down", "j":
		a.topology.Move(1)
	case "enter":
		switch kind, key := a.topology.Selected(); kind {
		case "more":
			a.topology.Unfold(key)
		case "task":
			a.topology.Close()
			a.selectTask(key)
			a.setFocus(focusTasks)
		case "client":
			a.topology.Close()
			cmd, _ := a.onConns(tea.KeyMsg{})
			a.connsModal.SelectCID(key)
			return cmd
		case "machine", "runner":
			a.topology.Close()
			a.runners.SelectID(topologyRunnerOf(a.topology.top, kind, key))
			a.setFocus(focusRunners)
		}
	}
	return nil
}

// topologyRunnerOf is the runner a line is about: its own, or a machine's first.
func topologyRunnerOf(top cli.Topology, kind, key string) string {
	if kind == "machine" {
		for _, m := range top.Machines {
			if m.Key == key {
				return m.Runners[0].ID
			}
		}
	}
	return key
}
