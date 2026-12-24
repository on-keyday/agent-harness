package tui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

const (
	gridPerPage = 6 // panes shown per page (3x2)
	// gridMaxAttached bounds the panes attached at once, not the panes: the
	// grid lists every live session and attaches those around the page on
	// screen (attachWindow).
	gridMaxAttached = 24
	// gridStagger spaces the attaches of panes started together; see
	// PaneStreamer.Start.
	gridStagger = 60 * time.Millisecond
)

// gridDiag: when on, each pane renders its DiagLine as the first body row so a
// black pane reveals its own state (bytes received, arrival rate, emulator size,
// content row) in a screenshot.
//
// HARNESS_GRID_DIAG seeds it at startup and the `diag` cmdline verb flips it at
// runtime. Both exist because they answer different situations: the env var is
// the only way to have it on for the FIRST paint (a pane that is black from the
// start), while a grid that goes wrong after ten minutes cannot be given a new
// launch environment without losing the state being diagnosed.
//
// A package var rather than GridModel state because the grid is opened and
// closed repeatedly and the setting has to outlive one opening — and it is
// read and written only from bubbletea's single Update/View goroutine.
var gridDiag = os.Getenv("HARNESS_GRID_DIAG") != ""

// SetGridDiag turns the per-pane diagnostic overlay on or off and reports the
// new state, so a caller renders what it actually set rather than what it asked
// for.
func SetGridDiag(on bool) bool { gridDiag = on; return gridDiag }

// GridDiagEnabled reports whether the overlay is on (for a toggle).
func GridDiagEnabled() bool { return gridDiag }

type gridTickMsg struct{}

func gridTick() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return gridTickMsg{} })
}

// GridModel is a full-screen bubbletea overlay tiling live panes, one per
// session — a PaneStreamer for a PTY session, a StreamPane for an event-stream
// one (the connsModal/boardModal template — a normal
// overlay whose Update/View are dispatched from App, NOT a tea.Exec suspend;
// tea.Exec would freeze the Update loop and only one live pane could ever be
// shown at a time).
//
// Panes form one ordered list; a page shows a gridPerPage-sized window of it.
// h/l move focus along that list and flip the page at a boundary, so left/right
// and paging are one motion; [ ] still jump a whole page at a time. k/j move
// focus within the current page. Shift+H/J/K/L reorder the focused pane
// (crossing page boundaries), so specific sessions can be grouped onto one page.
type GridModel struct {
	// lowBandwidth is the App's setting when the grid opened (see Open).
	lowBandwidth bool
	open         bool
	width        int
	height       int
	panes        []gridPane
	focus        int // global index into panes
	page         int
	input        bool // input mode: keystrokes go to the focused pane (cowrite)
	client       *cli.Client
	// scope is cli.GridSet's label for the set these panes were built from
	// ("all", "<id8>+desc", "ids×3", …). Display only — the caller has already
	// filtered — but it is what the status bar reports, because a grid showing
	// four of twelve sessions with no word about why is indistinguishable from
	// eight dead ones.
	scope string
	// repos is each pane's task repo, by task id, for the pane header.
	repos map[string]string
	// life is each pane's lifecycle badge (cli.LifecycleBadge), by task id,
	// refreshed by the App on every grid tick (SetLifecycle).
	life map[string]string
	// about is each pane's About text (gridPaneAbouts), by task id, refreshed
	// with life.
	about map[string]string
	// ctx is what panes are started under; attached is the panes started and
	// not suspended since (syncAttached).
	ctx      context.Context
	attached map[gridPane]bool
}

// SetLifecycle replaces the panes' lifecycle badges (gridLifecycleBadges).
func (m *GridModel) SetLifecycle(badges map[string]string) { m.life = badges }

// SetAbout replaces the panes' About texts (gridPaneAbouts).
func (m *GridModel) SetAbout(about map[string]string) { m.about = about }

// gridPaneAbouts is each task's About text for its pane header, by task id:
// the task table's About cell (aboutCell: the progress line, else the window
// title), skipping the <interactive> / <stream> placeholders, which say
// nothing a pane does not.
func gridPaneAbouts(tasks []protocol.TaskInfo) map[string]string {
	out := make(map[string]string, len(tasks))
	for i := range tasks {
		if a := aboutCell(tasks[i]); a != "" && !strings.HasPrefix(a, "<") {
			out[FormatTaskID(tasks[i].Id)] = a
		}
	}
	return out
}

// gridLifecycleBadges is each task's state badge, by task id: its lifecycle
// badge, or for an agent with no hooks its program's report (lifeCell, the task
// table's rule). A task with neither gets none: in a pane header `lc:-` would
// only take room from the repo name.
func gridLifecycleBadges(tasks []protocol.TaskInfo) map[string]string {
	out := make(map[string]string, len(tasks))
	for i := range tasks {
		if b := lifeCell(tasks[i]); b != "" && b != "lc:-" {
			out[FormatTaskID(tasks[i].Id)] = b
		}
	}
	return out
}

func NewGridModel() GridModel { return GridModel{} }

// gridLiveTasks selects the tasks a grid can tile — live (Running/Detached)
// sessions of either kind — most-recently-active first.
//
// Separate from Open because a caller has to know whether opening is worth a
// full-screen overlay BEFORE it opens one (the subtree entry point refuses on
// an empty result), and that decision has to use the same predicate the panes
// do. Two copies of "what counts as tileable" is how a key that reports
// "nothing here" ends up opening a grid with two panes in it.
//
// Activity-desc: TaskInfo carries no single "last activity" timestamp;
// LastOutputAt (the same field the task list's idle/busy badge reads, see
// refreshTasksTable) is the closest analog — higher (more recent) first, with
// never-yet-active (0) sessions sinking to the end.
func gridLiveTasks(tasks []protocol.TaskInfo) []protocol.TaskInfo {
	live := make([]protocol.TaskInfo, 0, len(tasks))
	for _, t := range tasks {
		// IsSessionKind: a PTY session tiles as a terminal pane, an
		// event-stream session as its transcript (StreamPane).
		if protocol.IsSessionKind(t.Kind) && taskSessionAlive(t.Status) {
			live = append(live, t)
		}
	}
	sort.Slice(live, func(i, j int) bool {
		return live[i].LastOutputAt > live[j].LastOutputAt
	})
	return live
}

func (m GridModel) IsOpen() bool { return m.open }

func (m *GridModel) SetSize(w, h int) { m.width, m.height = w, h }

// gridCols picks a column count so panes stay roughly square-ish: 1 for ≤1,
// 2 for ≤4, 3 for ≤9. Applied per page (a page holds ≤gridPerPage panes).
func gridCols(n int) int {
	switch {
	case n <= 1:
		return 1
	case n <= 4:
		return 2
	default:
		return 3
	}
}

func (m GridModel) pageCount() int {
	if len(m.panes) == 0 {
		return 1
	}
	return (len(m.panes) + gridPerPage - 1) / gridPerPage
}

func (m GridModel) pageStart() int { return m.page * gridPerPage }

func (m GridModel) pageEnd() int {
	end := m.pageStart() + gridPerPage
	if end > len(m.panes) {
		end = len(m.panes)
	}
	return end
}

// pageCols is the column count of the current page's tiling.
func (m GridModel) pageCols() int { return gridCols(m.pageEnd() - m.pageStart()) }

// Open builds panes for the live (Running/Detached) sessions in tasks,
// ordered most-recently-active first, and starts those around the first page
// streaming over the shared client c. It never
// dials a fresh connection and never sends a PTY size — the grid has no size
// authority (Global Constraint); each PaneStreamer sizes its own emulator to
// whatever the server replays.
//
// scope is cli.GridSet's label for how tasks was chosen. Both the set and its
// label come from that one call rather than being re-derived here: the WebUI has
// to be able to print the same words for the same choice.
//
// lowBandwidth is the App's setting when the grid opened: every pane asks for
// the screen without history, and so does leaving the grid into a session.
// The panes keep it for their life; toggling changes the next grid.
func (m *GridModel) Open(ctx context.Context, c *cli.Client, tasks []protocol.TaskInfo, scope string, lowBandwidth bool) {
	live := gridLiveTasks(tasks)
	m.panes = m.panes[:0]
	m.repos = make(map[string]string, len(live))
	for _, t := range live {
		m.repos[FormatTaskID(t.Id)] = string(t.RepoPath)
	}
	for _, t := range live {
		if protocol.IsPTYKind(t.Kind) {
			p := NewPaneStreamer(FormatTaskID(t.Id), 24, 80)
			p.replay = cli.ReplayFor(lowBandwidth, cli.GridPaneReplayLimit)
			m.panes = append(m.panes, p)
			continue
		}
		p := NewStreamPane(FormatTaskID(t.Id))
		p.replay = cli.ReplayFor(lowBandwidth, cli.GridPaneReplayLimit)
		m.panes = append(m.panes, p)
	}
	m.open = true
	m.focus = 0
	m.page = 0
	m.client = c
	m.scope = scope
	m.lowBandwidth = lowBandwidth
	m.ctx = ctx
	m.attached = make(map[gridPane]bool)
	m.syncAttached()
}

// attachWindow is the range of panes kept attached: every pane when they fit in
// gridMaxAttached, else that many from one page before the current one, so the
// next pages are already drawn when they are flipped to.
func (m GridModel) attachWindow() (start, end int) {
	n := len(m.panes)
	if n <= gridMaxAttached {
		return 0, n
	}
	start = max(0, min(m.pageStart()-gridPerPage, n-gridMaxAttached))
	return start, start + gridMaxAttached
}

// syncAttached attaches the panes in attachWindow and suspends the others, the
// page on screen first. Called after anything that moves the page or the panes.
func (m *GridModel) syncAttached() {
	if m.client == nil || m.attached == nil {
		return
	}
	start, end := m.attachWindow()
	for i, p := range m.panes {
		if (i < start || i >= end) && m.attached[p] {
			p.Suspend()
			delete(m.attached, p)
		}
	}
	var delay time.Duration
	attach := func(from, to int) {
		for _, p := range m.panes[from:to] {
			if m.attached[p] {
				continue
			}
			p.Start(m.ctx, m.client, delay)
			m.attached[p] = true
			delay += gridStagger
		}
	}
	attach(m.pageStart(), m.pageEnd())
	attach(start, end)
}

// Close stops every pane (idempotent — safe even if some panes already
// errored) and closes the overlay.
func (m *GridModel) Close() {
	for _, p := range m.panes {
		p.Stop()
	}
	m.panes = nil
	m.attached = nil
	m.open = false
	m.focus = 0
	m.page = 0
	m.input = false
	m.scope = ""
}

// attachFocused closes the grid and returns a cmd that attaches the focused
// session in the given mode (Control = takeover, View = read-only), drawn
// through a local terminal model when render (the a key). No-op if
// no pane is focused or there is no client. An event-stream pane has no
// terminal to attach: both modes open its chat instead.
func (m GridModel) attachFocused(mode protocol.AttachMode, render bool) (GridModel, tea.Cmd) {
	id := m.FocusedTaskID()
	if id == "" || m.client == nil {
		return m, nil
	}
	if p := m.focusedPane(); p != nil && p.OpensChat() {
		m.Close()
		return m, func() tea.Msg { return GridOpenChatMsg{TaskID: id} }
	}
	cmd := attachSession(m.client, id, mode, cli.ReplayFor(m.lowBandwidth, 0), render)
	m.Close()
	return m, cmd
}

// PaneTaskIDs is the task id of every pane, in pane order.
func (m GridModel) PaneTaskIDs() []string {
	ids := make([]string, len(m.panes))
	for i, p := range m.panes {
		ids[i] = p.TaskID()
	}
	return ids
}

func (m GridModel) FocusedTaskID() string {
	if p := m.focusedPane(); p != nil {
		return p.TaskID()
	}
	return ""
}

func (m GridModel) focusedPane() gridPane {
	if m.focus < 0 || m.focus >= len(m.panes) {
		return nil
	}
	return m.panes[m.focus]
}

// keyToBytes encodes a bubbletea key event into the raw PTY bytes to forward to
// a session in input mode. Printable runes and the common control/navigation
// keys are covered; an unmapped exotic key returns nil (silently dropped —
// acceptable for in-grid typing). Alt prefixes ESC.
func keyToBytes(m tea.KeyMsg) []byte {
	var b []byte
	switch m.Type {
	case tea.KeyRunes:
		b = []byte(string(m.Runes))
	case tea.KeySpace:
		b = []byte(" ")
	case tea.KeyUp:
		b = []byte("\x1b[A")
	case tea.KeyDown:
		b = []byte("\x1b[B")
	case tea.KeyRight:
		b = []byte("\x1b[C")
	case tea.KeyLeft:
		b = []byte("\x1b[D")
	case tea.KeyHome:
		b = []byte("\x1b[H")
	case tea.KeyEnd:
		b = []byte("\x1b[F")
	case tea.KeyPgUp:
		b = []byte("\x1b[5~")
	case tea.KeyPgDown:
		b = []byte("\x1b[6~")
	case tea.KeyDelete:
		b = []byte("\x1b[3~")
	default:
		// The C0/named-control KeyTypes (Enter=CR, Tab=HT, Esc=ESC, Backspace=DEL,
		// Ctrl+A..Z, …) hold the raw control byte as their value. Start at 1: a
		// bare Ctrl / Ctrl+Space reports Type 0 (NUL / Ctrl+@) on some terminals,
		// and forwarding that spurious ^@ into the session is just noise.
		if m.Type > 0 && m.Type <= 127 {
			b = []byte{byte(m.Type)}
		} else {
			return nil
		}
	}
	// Drop NUL wherever it came from, BEFORE the Alt prefix. The Type==0 guard
	// above only catches a bare Ctrl reported as KeyCtrlAt; terminals that
	// report modifier presses (kitty keyboard protocol, modifyOtherKeys) can
	// instead deliver it as KeyRunes carrying a NUL rune, which walked straight
	// past that guard and put a ^@ in the pane. No keypress worth forwarding
	// encodes to NUL, so filter it here rather than guessing which shape it
	// arrives in. A literal NUL can still be sent deliberately with
	// `harness-cli session send -e <id> '\x00'`.
	//
	// Order matters: prefixing first would turn Alt+NUL into a lone ESC, which
	// is worse than the ^@ — an agent TUI reads a stray Esc as "cancel".
	b = bytes.ReplaceAll(b, []byte{0}, nil)
	if len(b) == 0 {
		return nil
	}
	if m.Alt {
		b = append([]byte{0x1b}, b...)
	}
	return b
}

func (m GridModel) Update(msg tea.Msg) (GridModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Input mode: every keystroke is forwarded to the focused pane's session
		// (cowrite), EXCEPT Ctrl+] which exits back to navigation. Esc is passed
		// through so it still reaches apps in the pane (vim, claude, …).
		if m.input {
			if msg.String() == "ctrl+]" {
				m.input = false
				if p := m.focusedPane(); p != nil {
					p.SetInputActive(false)
				}
				return m, nil
			}
			if p := m.focusedPane(); p != nil {
				p.Key(msg)
			}
			return m, nil
		}
		switch msg.String() {
		case "esc", "q":
			m.Close()
			return m, nil
		case "i":
			// Enter input mode on the focused pane (type into it in place).
			if p := m.focusedPane(); p != nil {
				m.input = true
				p.SetInputActive(true)
			}
			return m, nil
		case "enter":
			// Enter = control (takeover) attach: go from monitoring straight to
			// interacting, mirroring the task list's r/R. Use v for read-only.
			return m.attachFocused(protocol.AttachMode_Control, false)
		case "a":
			// a = Enter's control attach, drawn through a local terminal model
			// (rendered-attach spec): for a terminal that mis-draws the session.
			return m.attachFocused(protocol.AttachMode_Control, true)
		case "v":
			// v = read-only view attach (mirrors the task list's v key).
			return m.attachFocused(protocol.AttachMode_View, false)
		case "x":
			m.dismissFocused()
			return m, nil
		case "E":
			// Switch the focused session's run mode (A-D19); the App decides
			// which way and draws the form over the grid.
			if id := m.FocusedTaskID(); id != "" {
				return m, func() tea.Msg { return GridRunModeMsg{TaskID: id} }
			}
			return m, nil
		case "[":
			m.setPage(m.page - 1)
			return m, nil
		case "]":
			m.setPage(m.page + 1)
			return m, nil
		// h/l (+ arrows): move focus left/right across the whole pane list,
		// flipping the page at a boundary so left/right and paging are one
		// motion ([ ] still jumps a whole page). k/j stay within the page.
		case "left", "h":
			m.moveFocusLinear(-1)
		case "right", "l":
			m.moveFocusLinear(1)
		case "up", "k":
			m.moveFocus(-m.pageCols())
		case "down", "j":
			m.moveFocus(m.pageCols())
		// Shift+H/J/K/L: move (reorder) the focused pane, crossing page bounds.
		case "H":
			m.movePane(-1)
		case "L":
			m.movePane(1)
		case "K":
			m.movePane(-m.pageCols())
		case "J":
			m.movePane(m.pageCols())
		// Shift+arrows pan the FOCUSED pane's view within its own cell. Up/Down
		// pins a full-screen app's TOP rows (htop's CPU meters over its process
		// list) above the auto-followed bottom; Left/Right reveals the columns
		// the cell cuts off — the cell is a small crop of the session's FULL
		// terminal width, so even a width-filling app is cut on the right. `0`
		// drops both axes back to following. Per-pane, so each cell holds its own
		// offset. Distinct from k/j (move focus) and K/J (reorder pane): those
		// move BETWEEN cells, these move WITHIN one.
		case "shift+up":
			if p := m.focusedPane(); p != nil {
				p.ScrollBy(1)
			}
		case "shift+down":
			if p := m.focusedPane(); p != nil {
				p.ScrollBy(-1)
			}
		case "shift+right":
			if p := m.focusedPane(); p != nil {
				p.ScrollHBy(1)
			}
		case "shift+left":
			if p := m.focusedPane(); p != nil {
				p.ScrollHBy(-1)
			}
		case "0":
			if p := m.focusedPane(); p != nil {
				p.ResetScroll()
			}
		}
	case gridTickMsg:
		if !m.open {
			return m, nil
		}
		return m, gridTick()
	}
	return m, nil
}

// moveFocus shifts focus by delta but clamps to the current page. Used by
// vertical (k/j) movement: the delta is the current page's column count, which
// need not match the destination page's tiling, so a cross-page vertical jump
// would be ill-defined.
func (m *GridModel) moveFocus(delta int) {
	if len(m.panes) == 0 {
		return
	}
	j := m.focus + delta
	if j < m.pageStart() || j >= m.pageEnd() {
		return
	}
	m.focus = j
}

// moveFocusLinear shifts focus by delta across the whole ordered pane list,
// flipping the page to keep focus visible. Used by horizontal (h/l) movement so
// that pressing right on a page's last pane lands on the next page's first pane
// — left/right and page switching become one motion. [ ] still jumps a page.
func (m *GridModel) moveFocusLinear(delta int) {
	if len(m.panes) == 0 {
		return
	}
	j := m.focus + delta
	if j < 0 || j >= len(m.panes) {
		return
	}
	m.focus = j
	m.page = m.focus / gridPerPage
	m.syncAttached()
}

// movePane swaps the focused pane with the one delta positions away in the
// ordered list, following the moved pane (and its page). Crossing a page
// boundary is intentional — it is how a session is pushed onto another page to
// sit beside specific others.
func (m *GridModel) movePane(delta int) {
	j := m.focus + delta
	if j < 0 || j >= len(m.panes) {
		return
	}
	m.panes[m.focus], m.panes[j] = m.panes[j], m.panes[m.focus]
	m.focus = j
	m.page = m.focus / gridPerPage
	m.syncAttached()
}

func (m *GridModel) setPage(p int) {
	if p < 0 || p >= m.pageCount() {
		return
	}
	m.page = p
	m.focus = p * gridPerPage // land focus on the page's first pane
	m.syncAttached()
}

func (m *GridModel) dismissFocused() {
	if m.focus < 0 || m.focus >= len(m.panes) {
		return
	}
	m.panes[m.focus].Stop()
	delete(m.attached, m.panes[m.focus])
	m.panes = append(m.panes[:m.focus], m.panes[m.focus+1:]...)
	if m.focus >= len(m.panes) {
		m.focus = len(m.panes) - 1
	}
	if m.focus < 0 {
		m.focus = 0
	}
	// Keep the page in range and containing focus.
	if m.page >= m.pageCount() {
		m.page = m.pageCount() - 1
	}
	if m.page < 0 {
		m.page = 0
	}
	if len(m.panes) > 0 && (m.focus < m.pageStart() || m.focus >= m.pageEnd()) {
		m.page = m.focus / gridPerPage
	}
	m.syncAttached()
}

// scopeLabel is what the bar prints for the set on screen. It falls back to
// "all" rather than to a blank: a blank would read as "no narrowing is in
// effect", which is exactly what a narrowed grid missing its label also looks
// like — and the difference between "eight sessions" and "eight of twenty" is
// the whole point of the bar.
func (m GridModel) scopeLabel() string {
	if m.scope == "" {
		return string(cli.GridAll)
	}
	return m.scope
}

// statusLine is the one-row header: scope, page position, session count, and
// key hints. In input mode it flips to an INPUT bar so it is obvious keystrokes
// go to the pane, not the grid.
func (m GridModel) statusLine() string {
	bg, fg := lipgloss.Color("236"), lipgloss.Color("252")
	txt := fmt.Sprintf(" grid  scope:%s · page %d/%d · %d sessions   [ ]:page  ⇧HJKL:move  hjkl:focus  ⇧↑↓←→:scroll  0:reset  i:input  ⏎:attach  v:view  a:attach (rendered)  E:run mode  x:close  q:quit ",
		m.scopeLabel(), m.page+1, m.pageCount(), len(m.panes))
	if m.input {
		bg, fg = lipgloss.Color("22"), lipgloss.Color("231") // green bar
		id := m.FocusedTaskID()
		if len(id) > 8 {
			id = id[:8]
		}
		txt = fmt.Sprintf(" ● INPUT → %s   (keys go to this session · Ctrl+]:exit input) ", id)
	}
	// MaxHeight(1) keeps the bar a single row even when the hint text is wider
	// than the terminal (Width would otherwise wrap it and steal a pane row,
	// overflowing the grid).
	return lipgloss.NewStyle().
		Width(m.width).MaxWidth(m.width).MaxHeight(1).
		Background(bg).Foreground(fg).
		Render(txt)
}

func (m GridModel) View() string {
	if len(m.panes) == 0 {
		// Reachable by dismissing (`x`) every pane — the narrowed entry points
		// refuse to open an empty grid in the first place. Name the scope
		// anyway: "no live interactive sessions" is a different claim about
		// the whole fleet than about one subtree.
		return PanelStyleFocused.Padding(0, 1).Render(
			"grid: no live sessions in scope " + m.scopeLabel() + " (esc to close)")
	}
	status := m.statusLine()

	start, end := m.pageStart(), m.pageEnd()
	page := m.panes[start:end]
	cols := gridCols(len(page))
	rows := (len(page) + cols - 1) / cols

	// Reserve the top row for the status line; panes tile the rest.
	gridH := m.height - 1
	if gridH < 4 {
		gridH = 4
	}
	cellW := m.width/cols - 2
	cellH := gridH/rows - 3
	if cellW < 8 {
		cellW = 8
	}
	if cellH < 2 {
		cellH = 2
	}
	var rowsOut []string
	for r := 0; r < rows; r++ {
		var cells []string
		for c := 0; c < cols; c++ {
			li := r*cols + c
			if li >= len(page) {
				break
			}
			cells = append(cells, m.renderPane(start+li, cellW, cellH))
		}
		rowsOut = append(rowsOut, lipgloss.JoinHorizontal(lipgloss.Top, cells...))
	}
	grid := lipgloss.JoinVertical(lipgloss.Left, rowsOut...)
	return lipgloss.JoinVertical(lipgloss.Left, status, grid)
}

func (m GridModel) renderPane(idx, w, h int) string {
	p := m.panes[idx]
	id := p.TaskID()
	if len(id) > 8 {
		id = id[:8]
	}
	tail := p.Badge()
	if b := m.life[p.TaskID()]; b != "" {
		tail += " " + b
	}
	if err := p.Err(); err != nil {
		tail += " (ended)"
	}
	// Render FIRST: it clamps-and-stores the scroll offsets against the live
	// content, so the markers below show the offset actually IN EFFECT (↑N up,
	// →M right), not the raw request a held key inflated past the limit. A
	// scrolled pane no longer auto-follows, so the marker keeps a parked pane
	// from reading as stuck; `0` clears both axes.
	body := p.Render(w, h)
	if off := p.ScrollOffset(); off > 0 {
		tail += fmt.Sprintf(" ↑%d", off)
	}
	if off := p.ColOffset(); off > 0 {
		tail += fmt.Sprintf(" →%d", off)
	}
	// The repo's last path element sits between the id and the markers and is
	// the part that gives way in a narrow cell: the id is what keys and the other
	// surfaces refer to, and the markers describe this pane's state.
	head := id
	if repo := path.Base(m.repos[p.TaskID()]); repo != "." && repo != "/" {
		if room := w - runewidth.StringWidth(id) - runewidth.StringWidth(tail) - 1; room >= 2 {
			head += " " + runewidth.Truncate(repo, room, "…")
		}
	}
	head += tail
	// The About text takes what is left, cut with an ellipsis; it is the first
	// thing to go in a narrow cell.
	if a := m.about[p.TaskID()]; a != "" {
		if room := w - runewidth.StringWidth(head) - 1; room >= 4 {
			head += " " + runewidth.Truncate(a, room, "…")
		}
	}
	// Truncate the header to the cell width so a long id + markers can never wrap
	// onto a second line (which would push the pane past its budgeted height and
	// overflow the grid).
	// By display width, not bytes: the header carries the stream badge's
	// non-ASCII marks, and a byte cut would split one.
	head = runewidth.Truncate(head, w, "")
	if gridDiag {
		// Overlay the pane's own state on its first row (truncated to width) so a
		// black pane shows WHY. Replaces the top body row rather than adding one,
		// keeping the pane within its budgeted height.
		diag := p.DiagLine()
		diag = runewidth.Truncate(diag, w, "")
		if nl := strings.IndexByte(body, '\n'); nl >= 0 {
			body = diag + body[nl:]
		} else {
			body = diag
		}
	}
	style := PanelStyle
	if idx == m.focus {
		style = PanelStyleFocused
		if m.input {
			// Green border on the focused pane while typing into it, matching the
			// INPUT status bar.
			style = PanelStyle.BorderForeground(lipgloss.Color("42"))
			head = "● " + head
			head = runewidth.Truncate(head, w, "")
		}
	}
	// MaxHeight/MaxWidth are a belt-and-suspenders clamp: even if some content
	// still rendered taller/wider than the cell, the pane can never exceed its
	// border-inclusive budget (w+2 × h+3), so the grid total stays within the
	// terminal and lipgloss.Place cannot clip the header row.
	// Coloured last, after every truncation, so no cut can split the sequence.
	head = colorStateBadges(head)
	return style.Width(w).Height(h + 1).MaxWidth(w + 2).MaxHeight(h + 3).Render(head + "\n" + body)
}

// GridRunModeMsg asks the App to switch a grid pane's run mode.
type GridRunModeMsg struct{ TaskID string }
