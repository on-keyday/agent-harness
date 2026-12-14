package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/cli/workspace"
)

// WorkspaceCopiesModal is the TUI's screen for the server-kept workspace
// copies (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md):
// every workspace in the local file and every copy on the server, side by
// side, with push, pull, rename and remove on a key. Opened by `workspace ls
// --server`. Each key runs the same verb the command line would, so the
// result lines and the refusals are the command line's.
type WorkspaceCopiesModal struct {
	open bool
	rows []workspaceCopyRow
	cur  int
	w, h int
	now  func() time.Time

	// renaming is set while the name input is up; renameServer says which
	// side the rename is for.
	renaming     bool
	renameServer bool
	input        textinput.Model

	// rmArmed is the name a first `x` armed: removing a server copy takes
	// a second `x` on the same row, since nothing brings it back.
	rmArmed string

	// status is the outcome of the last key's verb: the screen covers the
	// results pane, so a refusal would otherwise be invisible until it closes.
	status    string
	statusErr bool
}

// SetStatus records a verb's outcome for the status line: the error line when
// it failed (line, else err), its last output line when it succeeded.
func (m *WorkspaceCopiesModal) SetStatus(text, line string, err error) {
	switch {
	case err != nil && line != "":
		m.status, m.statusErr = line, true
	case err != nil:
		m.status, m.statusErr = err.Error(), true
	default:
		lines := strings.Split(strings.TrimSpace(text), "\n")
		m.status, m.statusErr = lines[len(lines)-1], false
	}
}

type workspaceCopyRow struct {
	Name       string
	Local      bool
	LocalRev   uint64 // its server-rev, 0 = never pulled or pushed
	LocalTasks int
	Server     *cli.WorkspaceCopyRow
}

// WorkspaceCopiesMsg carries the server's rows (and the local file read
// beside them) to the modal.
type WorkspaceCopiesMsg struct {
	Rows []cli.WorkspaceCopyRow
	File *workspace.File
	Err  error
}

func (m *WorkspaceCopiesModal) IsOpen() bool     { return m.open }
func (m *WorkspaceCopiesModal) Close()           { m.open, m.renaming, m.rmArmed = false, false, "" }
func (m *WorkspaceCopiesModal) SetSize(w, h int) { m.w, m.h = w, h }
func (m *WorkspaceCopiesModal) IsRenaming() bool { return m.renaming }
func (m *WorkspaceCopiesModal) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// Open shows (or refreshes) the merged list, keeping the cursor on the row it
// was on when that row still exists.
func (m *WorkspaceCopiesModal) Open(f *workspace.File, server []cli.WorkspaceCopyRow) {
	keep := ""
	if m.open && m.cur < len(m.rows) {
		keep = m.rows[m.cur].Name
	}
	byName := map[string]*workspaceCopyRow{}
	for _, n := range f.Names() {
		ws, _ := f.Workspace(n)
		byName[n] = &workspaceCopyRow{Name: n, Local: true, LocalRev: ws.ServerRev, LocalTasks: len(ws.Tasks)}
	}
	for i := range server {
		r := &server[i]
		row, ok := byName[r.Name]
		if !ok {
			row = &workspaceCopyRow{Name: r.Name}
			byName[r.Name] = row
		}
		row.Server = r
	}
	m.rows = m.rows[:0]
	for _, r := range byName {
		m.rows = append(m.rows, *r)
	}
	sort.Slice(m.rows, func(i, j int) bool { return m.rows[i].Name < m.rows[j].Name })
	m.cur = 0
	for i, r := range m.rows {
		if r.Name == keep {
			m.cur = i
		}
	}
	m.open, m.renaming, m.rmArmed = true, false, ""
}

func (m *WorkspaceCopiesModal) Move(d int) {
	m.rmArmed = ""
	if len(m.rows) == 0 {
		return
	}
	m.cur = max(0, min(len(m.rows)-1, m.cur+d))
}

// Selected is the row under the cursor.
func (m *WorkspaceCopiesModal) Selected() (workspaceCopyRow, bool) {
	if m.cur < len(m.rows) {
		return m.rows[m.cur], true
	}
	return workspaceCopyRow{}, false
}

// BeginRename opens the name input, pre-filled with the current name.
func (m *WorkspaceCopiesModal) BeginRename(server bool) bool {
	r, ok := m.Selected()
	if !ok || (server && r.Server == nil) || (!server && !r.Local) {
		return false
	}
	m.input = textinput.New()
	m.input.CharLimit = 64
	m.input.Width = 40
	m.input.SetValue(r.Name)
	m.input.Focus()
	m.renaming, m.renameServer, m.rmArmed = true, server, ""
	return true
}

func (m *WorkspaceCopiesModal) CancelRename() { m.renaming = false }

func (m *WorkspaceCopiesModal) UpdateInput(msg tea.KeyMsg) tea.Cmd {
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return cmd
}

// ArmRm reports whether this `x` is the confirming one.
func (m *WorkspaceCopiesModal) ArmRm(name string) bool {
	if m.rmArmed == name {
		m.rmArmed = ""
		return true
	}
	m.rmArmed = name
	return false
}

func (m *WorkspaceCopiesModal) visibleRows() int { return max(3, m.h-12) }

func (m *WorkspaceCopiesModal) View() string {
	if !m.open {
		return ""
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorFocused).Padding(1, 2)
	var b strings.Builder
	b.WriteString("workspaces — this file and the server's copies\n\n")
	if len(m.rows) == 0 {
		b.WriteString("  (no workspace in the local file, none on the server)\n")
	}
	width := 4
	for _, r := range m.rows {
		width = max(width, len(r.Name))
	}
	n := m.visibleRows()
	start := 0
	if len(m.rows) > n {
		start = max(0, min(m.cur-n/2, len(m.rows)-n))
	}
	end := min(len(m.rows), start+n)
	if start > 0 {
		b.WriteString(FooterStyle.Render(fmt.Sprintf("  ↑ %d more\n", start)))
	}
	now := m.clock()
	for i := start; i < end; i++ {
		r := m.rows[i]
		cursor := "  "
		if i == m.cur {
			cursor = "> "
		}
		local := "local: -"
		if r.Local {
			rev := "never pushed or pulled"
			if r.LocalRev != 0 {
				rev = fmt.Sprintf("server-rev %d", r.LocalRev)
			}
			local = fmt.Sprintf("local: %d task(s), %s", r.LocalTasks, rev)
		}
		server := "server: -"
		if r.Server != nil {
			server = "server: " + r.Server.Summary(now)
		}
		fmt.Fprintf(&b, "%s%-*s  %s  |  %s\n", cursor, width, r.Name, local, server)
	}
	if end < len(m.rows) {
		b.WriteString(FooterStyle.Render(fmt.Sprintf("  ↓ %d more\n", len(m.rows)-end)))
	}
	b.WriteString("\n")
	if m.status != "" {
		st := m.status
		if r, lim := []rune(st), max(40, m.w-12); m.w > 0 && len(r) > lim {
			st = string(r[:lim-1]) + "…"
		}
		if m.statusErr {
			b.WriteString(ErrorStyle.Render(st) + "\n")
		} else {
			b.WriteString(st + "\n")
		}
	}
	switch {
	case m.renaming:
		side := "local"
		if m.renameServer {
			side = "server copy"
		}
		b.WriteString("rename " + side + " to: " + m.input.View() + "\n")
		b.WriteString(FooterStyle.Render("enter renames · esc cancels"))
	case m.rmArmed != "":
		b.WriteString(WarnStyle.Render("x again removes the server copy of " + m.rmArmed + " (the local file is untouched); any other key cancels"))
	default:
		b.WriteString(FooterStyle.Render("p push · P push --force · l pull · L pull --force · n rename · N rename on server · x rm server copy · r refresh · esc"))
	}
	return box.Render(b.String())
}

// openWorkspaceCopies fetches the server's rows and reads the local file, off
// the update loop; WorkspaceCopiesMsg opens or refreshes the modal.
func (a *App) openWorkspaceCopies() tea.Cmd {
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render("workspace ls --server: not connected to server"))
		return nil
	}
	c, load := a.client, a.loadWorkspaceFile
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rows, err := c.WorkspaceList(ctx)
		if err != nil {
			return WorkspaceCopiesMsg{Err: err}
		}
		f, _, err := load()
		return WorkspaceCopiesMsg{Rows: rows, File: f, Err: err}
	}
}

func (a *App) onWorkspaceCopies(msg WorkspaceCopiesMsg) {
	if msg.Err != nil {
		a.cmdresult.Append(ErrorStyle.Render("workspace ls --server: " + msg.Err.Error()))
		return
	}
	a.workspaceCopies.Open(msg.File, msg.Rows)
	a.workspaceCopies.SetSize(a.width, a.overlayHeight())
}

// inWorkspaceCopies: j/k move; p/P push, l/L pull, n/N rename (local / on
// the server), x x removes the server copy, r refreshes, esc closes. Every
// action is the verb the command line runs, then a refresh.
func (a *App) inWorkspaceCopies(msg tea.KeyMsg) tea.Cmd {
	m := &a.workspaceCopies
	if m.IsRenaming() {
		switch msg.Type {
		case tea.KeyEsc:
			m.CancelRename()
			return nil
		case tea.KeyEnter:
			r, _ := m.Selected()
			to := strings.TrimSpace(m.input.Value())
			server := m.renameServer
			m.CancelRename()
			if to == "" || to == r.Name {
				return nil
			}
			return a.workspaceCopiesThen(verb.WorkspaceAction{Sub: verb.SubRename, Name: r.Name, NewName: to, Server: server})
		}
		return m.UpdateInput(msg)
	}
	switch msg.Type {
	case tea.KeyEsc:
		m.Close()
		return nil
	case tea.KeyUp:
		m.Move(-1)
		return nil
	case tea.KeyDown:
		m.Move(1)
		return nil
	case tea.KeyRunes:
	default:
		return nil
	}
	for _, ch := range msg.Runes {
		r, ok := m.Selected()
		if ch != 'x' {
			m.rmArmed = ""
		}
		switch ch {
		case 'j':
			m.Move(1)
		case 'k':
			m.Move(-1)
		case 'r':
			return a.openWorkspaceCopies()
		case 'p', 'P':
			if !ok || !r.Local {
				a.workspaceCopiesWarn("workspace push: the selected row has no local workspace")
				return nil
			}
			return a.workspaceCopiesThen(verb.WorkspaceAction{Sub: verb.SubPush, Name: r.Name, Force: ch == 'P'})
		case 'l', 'L':
			if !ok || r.Server == nil {
				a.workspaceCopiesWarn("workspace pull: the selected row has no server copy")
				return nil
			}
			return a.workspaceCopiesThen(verb.WorkspaceAction{Sub: verb.SubPull, Name: r.Name, Force: ch == 'L'})
		case 'n', 'N':
			if !m.BeginRename(ch == 'N') {
				a.workspaceCopiesWarn("workspace rename: the selected row has nothing on that side to rename")
			}
			return nil
		case 'x':
			if !ok || r.Server == nil {
				a.workspaceCopiesWarn("workspace rm --server: the selected row has no server copy")
				return nil
			}
			if m.ArmRm(r.Name) {
				return a.workspaceCopiesThen(verb.WorkspaceAction{Sub: verb.SubRm, Name: r.Name, Server: true})
			}
		}
	}
	return nil
}

// workspaceCopiesThen runs v as the command line would, then refreshes the
// modal — in sequence, so the refresh reads what the verb wrote.
func (a *App) workspaceCopiesThen(v verb.WorkspaceAction) tea.Cmd {
	cmd := a.runWorkspaceAction(v)
	if cmd == nil {
		return a.openWorkspaceCopies()
	}
	return tea.Sequence(cmd, a.openWorkspaceCopies())
}

// workspaceCopiesWarn reports a key the selected row cannot take, on the
// screen's status line as well as in the results pane it covers.
func (a *App) workspaceCopiesWarn(line string) {
	a.cmdresult.Append(WarnStyle.Render(line))
	a.workspaceCopies.status, a.workspaceCopies.statusErr = line, true
}
