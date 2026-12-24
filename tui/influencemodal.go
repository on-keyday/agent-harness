package tui

import (
	"fmt"

	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// influenceRow is one line of the modal's list: a task (peer), a group that
// unfolds (fold), the middle task's own line (mid), or text the cursor skips.
// key tells apart lines that name the same task.
type influenceRow struct {
	text string
	peer string
	key  string
	fold bool
	mid  bool
}

func (r influenceRow) selectable() bool { return r.peer != "" || r.fold || r.mid }

// InfluenceModal is the TUI face of `caps reach --around`: the tasks that act
// on one task above it, the tasks it acts on below. Enter moves the middle to
// the task under the cursor, backspace goes back.
type InfluenceModal struct {
	open     bool
	tasks    []protocol.TaskInfo
	complete bool
	focus    protocol.Capability
	in       cli.Influence
	err      error
	// trail is the tasks the middle was on before, oldest first.
	trail         []string
	expanded      map[string]bool
	rows          []influenceRow
	cursor        int
	width, height int
}

func (m *InfluenceModal) IsOpen() bool     { return m.open }
func (m *InfluenceModal) Close()           { m.open = false }
func (m *InfluenceModal) SetSize(w, h int) { m.width, m.height = w, h }

// Open shows the picture around id. complete is cli.BuildReachReport's; focus,
// when non-zero, keeps one capability.
func (m *InfluenceModal) Open(tasks []protocol.TaskInfo, id string, focus protocol.Capability, complete bool) {
	*m = InfluenceModal{open: true, tasks: tasks, complete: complete, focus: focus, width: m.width, height: m.height}
	m.center(id)
}

// SetTasks rebuilds over a fresh listing, keeping the cursor on its line.
func (m *InfluenceModal) SetTasks(tasks []protocol.TaskInfo) {
	m.tasks = tasks
	m.load(m.in.TaskID)
}

func (m *InfluenceModal) center(id string) {
	m.expanded = map[string]bool{}
	m.rows = nil
	m.load(id)
	for i, r := range m.rows {
		if r.mid {
			m.cursor = i
		}
	}
}

func (m *InfluenceModal) load(id string) {
	in, err := cli.BuildInfluence(m.tasks, id, m.focus, m.complete)
	m.err = err
	if err != nil {
		in = cli.Influence{TaskID: id}
	}
	m.in = in
	m.rebuild()
}

func (m *InfluenceModal) rebuild() {
	var keep influenceRow
	if m.cursor < len(m.rows) {
		keep = m.rows[m.cursor]
	}
	m.rows = nil
	add := func(r influenceRow) { m.rows = append(m.rows, r) }
	side := func(name string, s cli.InfluenceSide, seeOnly string) {
		group := func(key, head string, peers []cli.InfluencePeer) {
			mark := "▸"
			if m.expanded[key] {
				mark = "▾"
			}
			add(influenceRow{key: key, fold: true, text: "  " + mark + " " + head})
			if m.expanded[key] {
				for _, p := range peers {
					add(influenceRow{peer: p.ID, key: key, text: "      " + p.Label})
				}
			}
		}
		for _, g := range s.Groups {
			if len(g.Peers) == 1 {
				add(influenceRow{peer: g.Peers[0].ID, key: name, text: "  " + g.Peers[0].Label + "  " + OKStyle.Render(g.LinksText())})
				continue
			}
			group(name+":"+g.LinksText(), fmt.Sprintf("%d finished  %s", len(g.Peers), g.LinksText()), g.Peers)
		}
		if len(s.Groups) == 0 {
			add(influenceRow{text: MutedStyle.Render("  (none)")})
		}
		if n := len(s.SeeOnly); n > 0 {
			group(name+":see", MutedStyle.Render(fmt.Sprintf("+ %d %s", n, seeOnly)), s.SeeOnly)
		}
	}
	if m.err == nil {
		add(influenceRow{text: HeaderStyle.Render(fmt.Sprintf("acts on this task: %d", m.in.By.Count()))})
		side("by", m.in.By, "only see it")
		if !m.in.Complete {
			add(influenceRow{text: WarnStyle.Render("  (" + cli.PartialNote + ")")})
		}
		add(influenceRow{text: "      ▼"})
		add(influenceRow{mid: true, text: "★ " + m.in.Label + "  granter=" + m.in.Granter})
		if m.in.Untargeted != 0 {
			add(influenceRow{text: MutedStyle.Render("  also holds (no per-task reach): " + cli.CapsLabel(m.in.Untargeted))})
		}
		add(influenceRow{text: "      ▼"})
		add(influenceRow{text: HeaderStyle.Render(fmt.Sprintf("this task acts on: %d", m.in.On.Count()))})
		side("on", m.in.On, "only seen")
	}
	// The line the cursor was on, by what it names: a task ending above it
	// must not hand enter to a neighbour. Gone → the middle.
	at := -1
	for i, r := range m.rows {
		if r.peer == keep.peer && r.key == keep.key && r.mid == keep.mid {
			at = i
			break
		}
		if r.mid && at < 0 {
			at = i
		}
	}
	m.cursor = max(at, 0)
}

// Move steps the cursor to the next line in delta's direction (+1 or -1) that
// enter does something on; it stays when there is none.
func (m *InfluenceModal) Move(delta int) {
	for i := m.cursor + delta; i >= 0 && i < len(m.rows); i += delta {
		if m.rows[i].selectable() {
			m.cursor = i
			return
		}
	}
}

// Selected is the task under the cursor, the middle one included; "" on a
// group.
func (m *InfluenceModal) Selected() string {
	if m.cursor >= len(m.rows) {
		return ""
	}
	if r := m.rows[m.cursor]; r.mid {
		return m.in.TaskID
	} else {
		return r.peer
	}
}

// Enter moves the middle to the task under the cursor, or folds a group.
func (m *InfluenceModal) Enter() {
	if id := m.Selected(); id != "" {
		if id != m.in.TaskID {
			m.trail = append(m.trail, m.in.TaskID)
			m.center(id)
		}
		return
	}
	if m.cursor < len(m.rows) && m.rows[m.cursor].fold {
		k := m.rows[m.cursor].key
		m.expanded[k] = !m.expanded[k]
		m.rebuild()
	}
}

// Back returns the middle to the task it was on before; false when there is
// none.
func (m *InfluenceModal) Back() bool {
	if len(m.trail) == 0 {
		return false
	}
	id := m.trail[len(m.trail)-1]
	m.trail = m.trail[:len(m.trail)-1]
	m.center(id)
	return true
}

func (m InfluenceModal) View() string {
	clip := lipgloss.NewStyle().MaxWidth(m.width - 4) // border + padding
	title := "who acts on a task, and whom it acts on"
	if m.focus != 0 {
		title += " (only " + m.focus.String() + ")"
	}
	header := clip.Render(HeaderStyle.Render(title))
	footer := clip.Render(FooterStyle.Render("enter: put in the middle / unfold · backspace: back · t: show in tree · Esc: close"))
	box := PanelStyleFocused.Padding(0, 1).Width(m.width - 2)
	if m.err != nil {
		return box.Render(header + "\n" + clip.Render(ErrorStyle.Render(m.err.Error())) + "\n" + footer)
	}
	lines := make([]string, 0, len(m.rows))
	for i, r := range m.rows {
		s := r.text
		if i == m.cursor {
			s = CursorStyle.Render(s)
		}
		lines = append(lines, clip.Render(s))
	}
	body := header
	for _, l := range visibleWindow(lines, m.cursor, m.height-6) {
		body += "\n" + l
	}
	return box.Render(body + "\n" + footer)
}
