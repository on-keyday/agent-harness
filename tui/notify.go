package tui

import (
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/vtgrid"
)

// NotifyModel is a bounded-scroll pane displaying the last ~200 notification
// events received via the notifications pubsub topic, one line each. It keeps
// the events themselves: while focused, ↑/↓ select one, and the App opens the
// selection whole (renderNotifyDetail). An event already shown -- the ring's
// replay after a reconnect -- is dropped by its identity (server_epoch, seq),
// never by its content (notify long-text spec, L11).
type NotifyModel struct {
	vp       viewport.Model
	events   []protocol.NotifyEvent
	selected int // index into events; -1 = none yet
	focused  bool
	epoch    uint64 // the epoch of the events shown last
	maxSeq   uint64 // the highest seq shown for epoch
}

// notifyPaneMax is how many events the pane keeps.
const notifyPaneMax = 200

func NewNotify() NotifyModel {
	vp := viewport.New(80, 5)
	vp.SetContent("(no notifications yet)")
	return NotifyModel{vp: vp, selected: -1}
}

func (m *NotifyModel) Focus()         { m.focused = true; m.render() }
func (m *NotifyModel) Blur()          { m.focused = false; m.render() }
func (m NotifyModel) IsFocused() bool { return m.focused }

func (m *NotifyModel) SetSize(w, h int) {
	m.vp.Width = w
	m.vp.Height = h
}

// Append adds a NotifyEvent to the pane, capping at notifyPaneMax entries,
// and reports false for one already shown: a seq at or below the highest seen
// for its epoch. An event of another epoch (the server restarted) is shown
// and its epoch becomes the current one.
func (m *NotifyModel) Append(ev protocol.NotifyEvent) bool {
	if ev.ServerEpoch == m.epoch && ev.Seq <= m.maxSeq && m.epoch != 0 {
		return false
	}
	m.epoch, m.maxSeq = ev.ServerEpoch, ev.Seq
	// An unfocused pane shows no selection, so it follows the feed: a
	// selection left on an older entry would otherwise hold the view while
	// new notifications land below it unseen.
	following := !m.focused || m.selected < 0 || m.selected == len(m.events)-1
	m.events = append(m.events, ev)
	if over := len(m.events) - notifyPaneMax; over > 0 {
		m.events = m.events[over:]
		m.selected -= over
	}
	if following || m.selected < 0 {
		// A selection on the newest entry follows the feed; one the
		// operator moved up stays on its entry.
		m.selected = len(m.events) - 1
	}
	m.render()
	if following {
		m.vp.GotoBottom()
	}
	return true
}

// Selected is the selected event, false when the pane is empty.
func (m NotifyModel) Selected() (protocol.NotifyEvent, bool) {
	if m.selected < 0 || m.selected >= len(m.events) {
		return protocol.NotifyEvent{}, false
	}
	return m.events[m.selected], true
}

// render sets the viewport's content: one line an event, the selection
// highlighted while the pane is focused.
func (m *NotifyModel) render() {
	lines := make([]string, len(m.events))
	for i, ev := range m.events {
		lines[i] = renderNotifyEvent(ev)
		if m.focused && i == m.selected {
			lines[i] = notifySelectedStyle.Render(lines[i])
		}
	}
	m.vp.SetContent(strings.Join(lines, "\n"))
}

var notifySelectedStyle = lipgloss.NewStyle().Reverse(true)

// renderNotifyDetail is one event whole, for the popup Enter opens: when,
// how severe, who sent it, its title, and its text with the line breaks kept.
// Each line is sanitized as renderNotifyEvent sanitizes the pane's line.
func renderNotifyDetail(ev protocol.NotifyEvent) string {
	clean := func(s string) string {
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			lines[i] = vtgrid.SanitizeTitle(l, len(l))
		}
		return strings.Join(lines, "\n")
	}
	from := ev.Origin.String()
	if w := ev.Worker(); w != nil {
		if len(w.Hostname) > 0 {
			from += "/" + vtgrid.SanitizeTitle(string(w.Hostname), len(w.Hostname))
		}
		if id := string(w.TaskId); len(id) > 0 {
			from += " " + vtgrid.SanitizeTitle(id, len(id))
		}
	}
	var sb strings.Builder
	sb.WriteString("time:  " + time.Unix(int64(ev.Ts), 0).Local().Format("2006-01-02 15:04:05") + "\n")
	sb.WriteString("level: " + ev.Level.String() + "\n")
	sb.WriteString("from:  " + from + "\n")
	if ev.Seq != 0 {
		sb.WriteString("id:    " + strconv.FormatUint(ev.ServerEpoch, 10) + "#" + strconv.FormatUint(ev.Seq, 10) + "\n")
	}
	if len(ev.Title) > 0 {
		sb.WriteString("title: " + clean(string(ev.Title)) + "\n")
	}
	sb.WriteString("\n" + clean(string(ev.Text)))
	return sb.String()
}

// renderNotifyEvent formats a single event as:
// 15:04:05 [level] title — text  (origin[/hostname][ taskid])
func renderNotifyEvent(ev protocol.NotifyEvent) string {
	ts := time.Unix(int64(ev.Ts), 0).Local().Format("15:04:05") // ev.Ts is unix seconds
	level := ev.Level.String()
	origin := ev.Origin.String()
	if w := ev.Worker(); w != nil {
		if len(w.Hostname) > 0 {
			origin += "/" + string(w.Hostname)
		}
		if id := string(w.TaskId); len(id) > 0 {
			origin += " " + id // full id — copy-pasteable for task addressing
		}
	}
	// Task-written text going straight to the terminal: control characters
	// are stripped here, not trusted to whoever published the event.
	// One line an event: a line break becomes a space, or the sanitizer
	// would drop it and run the lines together (Enter shows them whole).
	title := vtgrid.SanitizeTitle(strings.ReplaceAll(string(ev.Title), "\n", " "), len(ev.Title))
	text := vtgrid.SanitizeTitle(strings.ReplaceAll(string(ev.Text), "\n", " "), len(ev.Text))
	// body: "title — text" with both; just "text" or "title" alone — no dangling
	// separator when one side is empty (untitled notifications are common).
	body := title
	if text != "" {
		if body != "" {
			body += " — " + text
		} else {
			body = text
		}
	}
	var sb strings.Builder
	sb.WriteString(ts)
	sb.WriteString(" [")
	sb.WriteString(level)
	sb.WriteString("] ")
	sb.WriteString(body)
	sb.WriteString("  (")
	sb.WriteString(origin)
	sb.WriteString(")")
	if ev.Seq != 0 {
		// The server's seq: two equal lines with two seqs were two
		// notifications, not one shown twice.
		sb.WriteString(" #" + strconv.FormatUint(ev.Seq, 10))
	}
	return sb.String()
}

// Update moves the selection on ↑/↓ (k/j) and forwards other key/mouse
// events to the embedded viewport, when focused.
func (m NotifyModel) Update(msg tea.Msg) (NotifyModel, tea.Cmd) {
	if !m.focused {
		return m, nil
	}
	if k, ok := msg.(tea.KeyMsg); ok && len(m.events) > 0 {
		switch k.String() {
		case "up", "k":
			if m.selected > 0 {
				m.selected--
			}
			m.render()
			if m.selected < m.vp.YOffset {
				m.vp.SetYOffset(m.selected)
			}
			return m, nil
		case "down", "j":
			if m.selected < len(m.events)-1 {
				m.selected++
			}
			m.render()
			if m.selected >= m.vp.YOffset+m.vp.Height {
				m.vp.SetYOffset(m.selected - m.vp.Height + 1)
			}
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(msg)
	return m, cmd
}

// View renders the viewport (caller adds panel border).
func (m NotifyModel) View() string { return m.vp.View() }

// onNotifyDetail opens the selected notification whole (Enter on the focused
// notifications pane).
func (a *App) onNotifyDetail(tea.KeyMsg) (tea.Cmd, bool) {
	ev, ok := a.notify.Selected()
	if !ok {
		return nil, true
	}
	a.detail.OpenWrapped("notification", renderNotifyDetail(ev))
	return nil, true
}
