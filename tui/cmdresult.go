package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// cmdResultMax is how many appended lines the panel keeps. It counts what was
// appended, not the rows a line folds into, so a narrow terminal does not
// shorten the history.
const cmdResultMax = 200

type CmdResultModel struct {
	vp viewport.Model
	// lines is what was appended; folded[i] is lines[i] at the panel's width,
	// kept so that an Append folds one line and not all of them.
	lines, folded []string
	focused       bool
}

func NewCmdResult() CmdResultModel {
	vp := viewport.New(80, 5)
	vp.SetContent("(no command yet)")
	return CmdResultModel{vp: vp}
}

func (m *CmdResultModel) Focus()         { m.focused = true }
func (m *CmdResultModel) Blur()          { m.focused = false }
func (m CmdResultModel) IsFocused() bool { return m.focused }

// SetSize folds the lines again when the width changed. A panel showing the
// end keeps showing the end; one scrolled up keeps the line at its top.
func (m *CmdResultModel) SetSize(w, h int) {
	atBottom := m.vp.AtBottom()
	top, row, rows := m.topLine()
	refold := w != m.vp.Width
	m.vp.Width = w
	m.vp.Height = h
	if len(m.lines) == 0 {
		return // the placeholder, or nothing after Clear
	}
	if refold {
		for i, l := range m.lines {
			m.folded[i] = m.fold(l)
		}
		m.vp.SetContent(strings.Join(m.folded, "\n"))
	}
	if atBottom {
		m.vp.GotoBottom()
		return
	}
	// Rounded, not cut: cutting would move back a row at each of the many
	// resizes that dragging a window's edge sends.
	now := lipgloss.Height(m.folded[top])
	y := min((2*row*now+rows)/(2*rows), now-1)
	for _, f := range m.folded[:top] {
		y += lipgloss.Height(f)
	}
	m.vp.SetYOffset(y)
}

// topLine is the line the panel's first row belongs to, which of its rows that
// is, and how many it has.
func (m *CmdResultModel) topLine() (line, row, rows int) {
	row = m.vp.YOffset
	for i, f := range m.folded {
		rows = lipgloss.Height(f)
		if row < rows {
			return i, row, rows
		}
		row -= rows
	}
	return 0, 0, 1
}

// fold breaks line into rows of the panel's width, at a space where there is
// one. lipgloss closes the colour at the end of each row and opens it again on
// the next, so a row keeps its colour when the one above is scrolled away.
func (m *CmdResultModel) fold(line string) string {
	return lipgloss.NewStyle().Width(m.vp.Width).Render(line)
}

// Width is how wide a line may be before this panel folds it. Exported because
// the help block wraps to the width of whatever shows it, and this panel is
// narrower than the terminal it sits in.
func (m CmdResultModel) Width() int { return m.vp.Width }

// Append adds a line the operator asked for, a command's or a key's answer, and
// shows it.
func (m *CmdResultModel) Append(line string) {
	m.add(line)
	m.vp.GotoBottom()
}

// AppendLog adds a line nobody asked for. It is shown too, except while the
// operator reads further up: a focused panel that is scrolled keeps its rows,
// or a log record would take a long refusal away halfway through.
func (m *CmdResultModel) AppendLog(line string) {
	following := !m.focused || m.vp.AtBottom()
	y := m.vp.YOffset - m.add(line)
	if following {
		m.vp.GotoBottom()
		return
	}
	m.vp.SetYOffset(y)
}

// add appends line and returns how many rows went out at the top for it.
func (m *CmdResultModel) add(line string) (evicted int) {
	m.lines = append(m.lines, line)
	m.folded = append(m.folded, m.fold(line))
	if over := len(m.lines) - cmdResultMax; over > 0 {
		for _, f := range m.folded[:over] {
			evicted += lipgloss.Height(f)
		}
		m.lines, m.folded = m.lines[over:], m.folded[over:]
	}
	m.vp.SetContent(strings.Join(m.folded, "\n"))
	return evicted
}

func (m *CmdResultModel) Clear() {
	m.lines, m.folded = nil, nil
	m.vp.SetContent("")
}

// View renders the viewport (the caller adds the panel border).
func (m CmdResultModel) View() string { return m.vp.View() }

// Update forwards key/mouse events to the embedded viewport when focused, so
// scroll bindings (up/down, pgup/pgdn) reach the result log only while the
// panel holds focus. Unfocused, the viewport ignores keys but still re-renders
// when Append/Clear mutate state.
func (m CmdResultModel) Update(msg tea.Msg) (CmdResultModel, tea.Cmd) {
	if !m.focused {
		return m, nil
	}
	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(msg)
	return m, cmd
}
