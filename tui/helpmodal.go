package tui

import (
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/on-keyday/agent-harness/cli/verb"
)

// helpView is one of the help window's three lists.
type helpView int

const (
	helpHere     helpView = iota // keys that work in the focused pane
	helpAllKeys                  // every key, whatever the pane
	helpCommands                 // every command the command line takes
	helpViewCount
)

// helpRow is one line of a list. The line shows where, name, label and the
// start of text, clipped to the window; text is shown in full for the selected
// row, and Enter opens full in a window of its own.
type helpRow struct {
	where string
	name  string
	label string
	text  string
	// keys are the exact key values, or the command's path: a filter equal to
	// one ranks the row first.
	keys []string
	// search is matched by the filter besides the shown columns.
	search string
	// full renders the row's complete help; nil means text is all there is.
	full func(width int) []string
}

// HelpModal is the `?` window and the `help` command: one line per key or
// command, a filter typed directly, and the selected row's text underneath.
// Its rows come from mainKeyBindings and the verb declaration, so it holds no
// list of its own to fall behind them.
type HelpModal struct {
	open   bool
	view   helpView
	filter textinput.Model
	cursor int
	top    int
	w, h   int
	// all holds each view's rows, built once by Open. textH is what textRows
	// answers for each view at width textW; 0 is not measured yet.
	all   [helpViewCount][]helpRow
	textH [helpViewCount]int
	textW int
}

func NewHelpModal() HelpModal {
	ti := textinput.New()
	ti.Prompt = "filter: "
	ti.Placeholder = "type a key, a name or a word"
	ti.CharLimit = 200
	ti.Cursor.SetMode(cursor.CursorStatic)
	return HelpModal{filter: ti, w: 80, h: 23}
}

func (m *HelpModal) IsOpen() bool { return m.open }
func (m *HelpModal) Close()       { m.open = false; m.filter.Blur() }

// Open shows view v for the pane f, filtered by filter ("" for everything).
func (m *HelpModal) Open(v helpView, f focus, filter string) {
	m.open, m.view = true, v
	m.cursor, m.top = 0, 0
	m.all = [helpViewCount][]helpRow{helpHere: keyHelpRows(f), helpAllKeys: allKeyHelpRows(), helpCommands: commandHelpRows()}
	m.textH = [helpViewCount]int{}
	m.filter.SetValue(filter)
	m.filter.CursorEnd()
	m.filter.Focus()
}

func (m *HelpModal) SetSize(w, h int) { m.w, m.h = w, h }

// keyScopeNames words a pane bit for the help's where column.
var keyScopeNames = []struct {
	scope keyScope
	name  string
}{
	{scopeRunners, "runners"},
	{scopeTasks, "tasks"},
	{scopeSchedules, "sched"},
	{scopeCredentials, "creds"},
	{scopeNotify, "notify"},
	{scopeCmdresult, "results"},
	{scopeCmdline, "cmdline"},
}

func scopeLabel(s keyScope) string {
	switch s {
	case scopeGlobal:
		return "any pane"
	case scopeTables:
		return "any table"
	}
	var names []string
	for _, n := range keyScopeNames {
		if s&n.scope != 0 {
			names = append(names, n.name)
		}
	}
	return strings.Join(names, "/")
}

// keyGlyphs is how the help spells a key whose value is a word.
var keyGlyphs = map[string]string{"up": "↑", "down": "↓", "left": "←", "right": "→"}

func keyRow(b keyBinding, where string) helpRow {
	shown := make([]string, len(b.Keys))
	for i, k := range b.Keys {
		shown[i] = k
		if g, ok := keyGlyphs[k]; ok {
			shown[i] = g
		}
	}
	// Short is "<keys> <label>" for the footer; the keys have their own column.
	_, label, _ := strings.Cut(b.Short, " ")
	return helpRow{where: where, name: strings.Join(shown, "/"), label: label, text: b.Long, keys: b.Keys}
}

// windowKeyHelp describes keys that work inside a window rather than in the
// main view, for the windows whose own footer is not enough. They are not
// mainKeyBindings rows: each window dispatches its own.
var windowKeyHelp = []struct{ key, window, text string }{
	{mainKeys.Forwards, "forwards", "x kill (y/n confirms)"},
	{mainKeys.Board, "board", "r reload, s subscribers, x purge topic, X purge message, w retract message, m send as operator, a reply as operator, p wake topic"},
	{mainKeys.Conns, "conns", "t trsf reading (cwnd/srtt/loss and where the run loop's time goes), then enter reads the selected runner's own transport and s the server's"},
	{mainKeys.FilePicker, "files", "enter/→ descend a dir, backspace/← go back, e edit, n new, u push, g pull, G git diff of the entry, d delete, D rm -rf"},
	{mainKeys.FilePicker, "files: push/pull", "tab toggles the local file browser, and tab back to typing fills in the selected file's path; enter commits. Onto an existing file the first try fails and asks overwrite? (y/n); y sends it again with force"},
}

// keyHelpRows lists the bindings of the pane f, its own keys before the ones
// that work anywhere.
func keyHelpRows(f focus) []helpRow {
	scope := scopeForFocus(f)
	var out []helpRow
	for _, global := range []bool{false, true} {
		for _, b := range mainKeyBindings {
			if b.Scope&scope == 0 || b.isGlobal() != global {
				continue
			}
			where := scopeLabel(scope)
			if global {
				where = scopeLabel(scopeGlobal)
			}
			out = append(out, keyRow(b, where))
		}
	}
	return out
}

// allKeyHelpRows lists every binding once, then the windows' own keys.
func allKeyHelpRows() []helpRow {
	var out []helpRow
	for _, b := range mainKeyBindings {
		out = append(out, keyRow(b, scopeLabel(b.Scope)))
	}
	for _, w := range windowKeyHelp {
		out = append(out, helpRow{where: "in a window", name: w.key, label: w.window, text: w.text, keys: []string{w.key}})
	}
	return out
}

// commandHelpRows lists every verb the command line takes, from the
// declaration it is parsed with.
func commandHelpRows() []helpRow {
	var out []helpRow
	for _, path := range verb.PathsForSurface(verb.TUI) {
		sp, ok := verb.Lookup(strings.Fields(path)...)
		if !ok {
			continue
		}
		v := sp.For(verb.TUI)
		lines := v.UsageLines()
		out = append(out, helpRow{
			name:   path,
			keys:   []string{path},
			text:   strings.Join(lines[1:], " · "),
			search: lines[0],
			full:   v.HelpBlock,
		})
	}
	return out
}

// matchRows keeps the rows holding every word of filter, ignoring case. A row
// whose key or command IS the filter comes first, then rows matching by name, then the
// rest; the order is otherwise the list's own.
func matchRows(rows []helpRow, filter string) []helpRow {
	filter = strings.TrimSpace(filter)
	words := strings.Fields(strings.ToLower(filter))
	if len(words) == 0 {
		return rows
	}
	holds := func(s string) bool {
		s = strings.ToLower(s)
		for _, w := range words {
			if !strings.Contains(s, w) {
				return false
			}
		}
		return true
	}
	type ranked struct {
		row  helpRow
		rank int
	}
	var hits []ranked
	for _, r := range rows {
		rank := 3
		for _, k := range r.keys {
			if k == filter {
				rank = 0
			}
		}
		switch {
		case rank == 0:
		case holds(r.name + " " + r.label):
			rank = 1
		case holds(strings.Join([]string{r.where, r.name, r.label, r.text, r.search}, " ")):
			rank = 2
		default:
			continue
		}
		hits = append(hits, ranked{r, rank})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].rank < hits[j].rank })
	out := make([]helpRow, len(hits))
	for i, h := range hits {
		out[i] = h.row
	}
	return out
}

func (m *HelpModal) rows(v helpView) []helpRow { return matchRows(m.all[v], m.filter.Value()) }

// Selected is the highlighted row; false when the filter matches none.
func (m *HelpModal) Selected() (helpRow, bool) {
	rows := m.rows(m.view)
	if m.cursor < 0 || m.cursor >= len(rows) {
		return helpRow{}, false
	}
	return rows[m.cursor], true
}

func (m *HelpModal) inner() int { return max(m.w-4, 20) } // border + padding

// textRows is how many rows the selected row's text gets: enough for the
// longest text of the list, so the list does not jump as the cursor moves,
// and at most a third of the window or seven rows; Enter shows the rest.
func (m *HelpModal) textRows() int {
	if m.textW != m.inner() {
		m.textW, m.textH = m.inner(), [helpViewCount]int{}
	}
	if m.textH[m.view] == 0 {
		n := 1
		for _, r := range m.all[m.view] {
			n = max(n, lipgloss.Height(wrapBody(r.text, m.inner())))
		}
		m.textH[m.view] = n
	}
	return min(m.textH[m.view], max(min(m.h/3, 7), 1))
}

// listRows is the list's height: the window less its border, the view line,
// the filter, two rules, the text and the footer.
func (m *HelpModal) listRows() int { return max(m.h-7-m.textRows(), 1) }

// Update handles every key the window does not close or open something with.
func (m *HelpModal) Update(msg tea.KeyMsg) tea.Cmd {
	move := 0
	switch msg.Type {
	case tea.KeyTab:
		m.view, m.cursor, m.top = (m.view+1)%helpViewCount, 0, 0
		return nil
	case tea.KeyShiftTab:
		m.view, m.cursor, m.top = (m.view+helpViewCount-1)%helpViewCount, 0, 0
		return nil
	case tea.KeyUp:
		move = -1
	case tea.KeyDown:
		move = 1
	case tea.KeyPgUp:
		move = -m.listRows()
	case tea.KeyPgDown:
		move = m.listRows()
	default:
		before := m.filter.Value()
		var cmd tea.Cmd
		m.filter, cmd = m.filter.Update(msg)
		if m.filter.Value() != before {
			m.cursor, m.top = 0, 0
		}
		return cmd
	}
	m.cursor = max(min(m.cursor+move, len(m.rows(m.view))-1), 0)
	return nil
}

func (m *HelpModal) View() string {
	if !m.open {
		return ""
	}
	inner := m.inner()
	rows := m.rows(m.view)

	// Each view's match count, so a filter that finds nothing here shows
	// where it does.
	tabs := make([]string, 0, helpViewCount)
	for v, name := range []string{"Keys here", "All keys", "Commands"} {
		n := len(rows)
		if helpView(v) != m.view {
			n = len(m.rows(helpView(v)))
		}
		t := name + " " + strconv.Itoa(n)
		if helpView(v) == m.view {
			t = "[" + t + "]"
		}
		tabs = append(tabs, t)
	}

	height := m.listRows()
	if m.cursor < m.top {
		m.top = m.cursor
	}
	if m.cursor >= m.top+height {
		m.top = m.cursor - height + 1
	}
	m.top = max(min(m.top, len(rows)-height), 0)

	var whereW, nameW, labelW int
	for _, r := range rows {
		whereW = max(whereW, runewidth.StringWidth(r.where))
		nameW = max(nameW, runewidth.StringWidth(r.name))
		labelW = max(labelW, runewidth.StringWidth(r.label))
	}
	list := make([]string, 0, height)
	for i := m.top; i < len(rows) && i < m.top+height; i++ {
		r := rows[i]
		var sb strings.Builder
		if whereW > 0 {
			// Named once per run of rows, and again at the top of the window.
			where := r.where
			if i > m.top && rows[i-1].where == where {
				where = ""
			}
			sb.WriteString(runewidth.FillRight(where, whereW) + "  ")
		}
		sb.WriteString(runewidth.FillRight(r.name, nameW) + "  ")
		if labelW > 0 {
			sb.WriteString(runewidth.FillRight(r.label, labelW) + "  ")
		}
		sb.WriteString(r.text)
		line := clipCells(sb.String(), inner)
		if i == m.cursor {
			line = CursorStyle.Render(line)
		}
		list = append(list, line)
	}
	if len(rows) == 0 {
		list = append(list, MutedStyle.Render("nothing here matches the filter"))
	}
	for len(list) < height {
		list = append(list, "")
	}

	textRows := m.textRows()
	var text []string
	if r, ok := m.Selected(); ok {
		text = strings.Split(wrapBody(r.text, inner), "\n")
		if len(text) > textRows {
			text = text[:textRows]
			text[textRows-1] = clipCells(text[textRows-1], inner-2) + "…"
		}
	}
	for len(text) < textRows {
		text = append(text, "")
	}

	rule := MutedStyle.Render(strings.Repeat("-", inner))
	enter := "enter: full text"
	if m.view == helpCommands {
		enter = "enter: flags"
	}
	footer := clipCells("tab: next list · ↑/↓ pgup/pgdn: move · "+enter+" · esc: clear, close", inner)
	m.filter.Width = max(inner-runewidth.StringWidth(m.filter.Prompt)-1, 1)
	lines := []string{HeaderStyle.Render(clipCells(strings.Join(tabs, "  "), inner)), m.filter.View(), rule}
	lines = append(lines, list...)
	lines = append(lines, rule)
	lines = append(lines, text...)
	lines = append(lines, FooterStyle.Render(footer))
	return PanelStyleFocused.Padding(0, 1).Width(inner + 2).Render(strings.Join(lines, "\n"))
}

// clipCells cuts s to width cells, counting ambiguous-width runes as wide for
// footerWidth's reason: too short is safe, too long wraps the window.
func clipCells(s string, width int) string { return footerWidth.Truncate(s, width, "") }

// inHelp: Esc clears a filter first, then closes; `?` closes at once. Enter
// opens the selected row's complete help over the list.
func (a *App) inHelp(msg tea.KeyMsg) tea.Cmd {
	switch {
	case msg.Type == tea.KeyEsc && a.help.filter.Value() != "":
		a.help.filter.SetValue("")
		a.help.cursor, a.help.top = 0, 0
		return nil
	case msg.Type == tea.KeyEsc, msg.String() == mainKeys.Help:
		a.help.Close()
		return nil
	case msg.Type == tea.KeyEnter:
		r, ok := a.help.Selected()
		if !ok {
			return nil
		}
		body := r.text
		if r.full != nil {
			body = strings.Join(r.full(max(a.width-6, 20)), "\n")
		}
		a.detail.OpenWrapped(strings.TrimSpace(r.name+"  "+r.label), body)
		return nil
	}
	return a.help.Update(msg)
}
