package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/cli"
)

// HostLogResultMsg delivers the answer to `server log` or `runner log`.
type HostLogResultMsg struct {
	Target   string // "server" or "runner <prefix>"
	RunnerID string // empty for server log
	Opts     cli.HostLogOpts
	Snap     cli.HostLogSnapshot
	Err      error
}

// DoHostLogServer fetches the server's process log using the long-lived client.
func DoHostLogServer(c *cli.Client, opts cli.HostLogOpts) tea.Cmd {
	return func() tea.Msg {
		snap, err := cli.HostLogServerWith(context.Background(), c, opts)
		return HostLogResultMsg{Target: "server", Opts: opts, Snap: snap, Err: err}
	}
}

// DoHostLogRunner fetches a connected runner's process log using the long-lived client.
func DoHostLogRunner(c *cli.Client, runnerID string, opts cli.HostLogOpts) tea.Cmd {
	return func() tea.Msg {
		snap, err := cli.HostLogRunnerWith(context.Background(), c, runnerID, opts)
		return HostLogResultMsg{Target: "runner " + runnerID, RunnerID: runnerID, Opts: opts, Snap: snap, Err: err}
	}
}

// HostLogOlderMsg delivers the part of a log just before what the modal shows
// (`o` in the modal; cli.HostLogBeforeWith).
type HostLogOlderMsg struct {
	RunnerID string // empty for server log
	Asked    uint64 // the byte the modal's text started at when it asked
	Snap     cli.HostLogSnapshot
	Oldest   bool
	Err      error
}

// DoHostLogOlder reads the part of the server's (runnerID "") or a runner's
// log that ends at before.
func DoHostLogOlder(c *cli.Client, runnerID string, before uint64) tea.Cmd {
	return func() tea.Msg {
		snap, oldest, err := cli.HostLogBeforeWith(context.Background(), c, runnerID, before)
		return HostLogOlderMsg{RunnerID: runnerID, Asked: before, Snap: snap, Oldest: oldest, Err: err}
	}
}

// HostLogModal is a scrollable modal displaying server or runner process logs
// (pillar C, docs/superpowers/specs/2026-11-28-pillar-c-host-logs-design.md).
// `o` prepends the part of the log before what it shows (raw keeps the bytes,
// so a line cut by a read joins its other half), until oldest: the log's
// start, or what a 1 MiB ring still holds.
type HostLogModal struct {
	open     bool
	width    int
	height   int
	title    string
	header   string
	runnerID string
	opts     cli.HostLogOpts
	raw      []byte
	start    uint64
	oldest   bool
	older    bool // an older read is in flight
	olderErr string
	lines    []string
	errText  string
	loading  bool
	scroll   int
}

func NewHostLogModal() HostLogModal { return HostLogModal{} }

func (m *HostLogModal) IsOpen() bool { return m.open }

func (m *HostLogModal) SetSize(w, h int) {
	m.width, m.height = w, h
}

func (m *HostLogModal) OpenLoading(target, runnerID string, opts cli.HostLogOpts) {
	m.open = true
	m.title = target + " log"
	m.runnerID = runnerID
	m.opts = opts
	m.header = "loading..."
	m.raw, m.start, m.oldest, m.older, m.olderErr = nil, 0, false, false, ""
	m.lines = nil
	m.errText = ""
	m.loading = true
	m.scroll = 0
}

func (m *HostLogModal) Close() { m.open = false }

func (m *HostLogModal) RunnerID() string      { return m.runnerID }
func (m *HostLogModal) Opts() cli.HostLogOpts { return m.opts }

func (m *HostLogModal) SetResult(msg HostLogResultMsg) {
	m.loading = false
	m.title = msg.Target + " log"
	m.runnerID = msg.RunnerID
	m.opts = msg.Opts
	if msg.Err != nil {
		m.errText = msg.Err.Error()
		m.header = ""
		m.lines = nil
		m.scroll = 0
		return
	}
	m.errText = ""
	snap := msg.Snap
	if !msg.Opts.HasOffset {
		// A tail starts at a line boundary, as each older read does.
		snap = cli.AlignHostLogToLine(snap)
	}
	m.header = cli.FormatHostLogHeader(msg.Target, snap)
	m.raw, m.start, m.oldest, m.older, m.olderErr = snap.Data, snap.StartOffset, snap.StartOffset == 0, false, ""
	m.splitLines()
	// Start at bottom on tail reads so newest lines are immediately visible.
	if !msg.Opts.HasOffset {
		m.ScrollBottom()
	} else {
		m.scroll = 0
	}
}

func (m *HostLogModal) splitLines() {
	raw := strings.ReplaceAll(string(m.raw), "\r\n", "\n")
	if raw == "" {
		m.lines = []string{"(empty)"}
	} else {
		m.lines = strings.Split(strings.TrimRight(raw, "\n"), "\n")
	}
}

// CanReadOlder reports whether `o` has something to read.
func (m *HostLogModal) CanReadOlder() bool {
	return m.open && !m.loading && m.errText == "" && !m.oldest && !m.older
}

// StartOlder marks an older read in flight and returns the byte it ends at.
func (m *HostLogModal) StartOlder() uint64 {
	m.older, m.olderErr = true, ""
	return m.start
}

// SetOlder prepends an older read, keeping the line at the top of the view in
// place. An answer for a view that moved on (reloaded, another log) is dropped.
func (m *HostLogModal) SetOlder(msg HostLogOlderMsg) {
	if !m.open || msg.RunnerID != m.runnerID || msg.Asked != m.start || !m.older {
		return
	}
	m.older = false
	if msg.Err != nil {
		m.olderErr = msg.Err.Error()
		return
	}
	before := len(m.lines)
	if len(m.raw) == 0 {
		before = 0 // the "(empty)" placeholder
	}
	m.raw = append(append([]byte{}, msg.Snap.Data...), m.raw...)
	m.start, m.oldest = msg.Snap.StartOffset, msg.Oldest
	m.splitLines()
	m.ScrollBy(len(m.lines) - before)
}

// olderNote says where the view starts and what `o` would do.
func (m *HostLogModal) olderNote() string {
	switch {
	case m.older:
		return "reading older..."
	case !m.oldest:
		return fmt.Sprintf("from byte %d; o reads 64 KiB older", m.start)
	case m.start == 0:
		return "the start of the log"
	default:
		return fmt.Sprintf("nothing older than byte %d is kept (a process without --log-file keeps its last 1 MiB)", m.start)
	}
}

func (m *HostLogModal) bodyHeight() int {
	h := m.height - 10
	if h < 6 {
		h = 6
	}
	return h
}

func (m *HostLogModal) maxScroll() int {
	max := len(m.lines) - m.bodyHeight()
	if max < 0 {
		return 0
	}
	return max
}

func (m *HostLogModal) ScrollBy(delta int) {
	m.scroll += delta
	if m.scroll < 0 {
		m.scroll = 0
	}
	if max := m.maxScroll(); m.scroll > max {
		m.scroll = max
	}
}

func (m *HostLogModal) ScrollTop()    { m.scroll = 0 }
func (m *HostLogModal) ScrollBottom() { m.scroll = m.maxScroll() }

func (m *HostLogModal) View() string {
	w := m.width - 8
	if w < 44 {
		w = 44
	}
	if w > 120 {
		w = 120
	}
	bh := m.bodyHeight()
	var body string
	switch {
	case m.loading:
		body = MutedStyle.Render("Fetching process log...")
	case m.errText != "":
		body = ErrorStyle.Render(m.errText)
	default:
		end := m.scroll + bh
		if end > len(m.lines) {
			end = len(m.lines)
		}
		visible := make([]string, 0, end-m.scroll)
		innerW := w - 4
		if innerW < 20 {
			innerW = 20
		}
		for _, ln := range m.lines[m.scroll:end] {
			if len(ln) > innerW {
				ln = ln[:innerW-1] + "…"
			}
			visible = append(visible, ln)
		}
		body = strings.Join(visible, "\n")
	}

	title := HeaderStyle.Render(m.title)
	meta := ""
	if m.header != "" {
		meta = MutedStyle.Render(m.header) + "\n"
	}
	if !m.loading && m.errText == "" {
		meta += MutedStyle.Render(m.olderNote()) + "\n"
		if m.olderErr != "" {
			meta += ErrorStyle.Render(m.olderErr) + "\n"
		}
	}
	pos := ""
	if len(m.lines) > 0 {
		pos = fmt.Sprintf("  [%d/%d]", m.scroll+1, len(m.lines))
	}
	footer := MutedStyle.Render("j/k scroll  g/G top/bottom  o older  r refresh  s server log  Esc close" + pos)
	content := title + "\n" + meta + "\n" + body + "\n\n" + footer
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("62")).
		Padding(1, 2).
		Width(w).
		Render(content)
}

func (a *App) inHostLogModal(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q":
		a.hostLogModal.Close()
		return nil
	case "j", "down":
		a.hostLogModal.ScrollBy(1)
		return nil
	case "k", "up":
		a.hostLogModal.ScrollBy(-1)
		return nil
	case "pgdown", "ctrl+d":
		a.hostLogModal.ScrollBy(a.hostLogModal.bodyHeight() / 2)
		return nil
	case "pgup", "ctrl+u":
		a.hostLogModal.ScrollBy(-a.hostLogModal.bodyHeight() / 2)
		return nil
	case "g":
		a.hostLogModal.ScrollTop()
		return nil
	case "G":
		a.hostLogModal.ScrollBottom()
		return nil
	case "o":
		if a.client == nil || !a.hostLogModal.CanReadOlder() {
			return nil
		}
		rid := a.hostLogModal.RunnerID()
		return DoHostLogOlder(a.client, rid, a.hostLogModal.StartOlder())
	case "r":
		if a.client == nil {
			return nil
		}
		rid := a.hostLogModal.RunnerID()
		opts := a.hostLogModal.Opts()
		if rid == "" {
			a.hostLogModal.OpenLoading("server", "", opts)
			return DoHostLogServer(a.client, opts)
		}
		a.hostLogModal.OpenLoading("runner "+rid[:min(8, len(rid))], rid, opts)
		return DoHostLogRunner(a.client, rid, opts)
	case "s":
		if a.client == nil {
			return nil
		}
		opts := cli.HostLogOpts{}
		a.hostLogModal.OpenLoading("server", "", opts)
		return DoHostLogServer(a.client, opts)
	}
	return nil
}
