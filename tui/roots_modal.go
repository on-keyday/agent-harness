package tui

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// RootsModal is E on the runners table: the selected runner's roots with
// their two switches, its max_tasks and its file_and_forward_routes, changed from here
// (docs/superpowers/specs/2026-12-24-runner-roots-remote-edit-design.md §7).
// A runner that does not take edits gets the list and what to do about it.
type RootsModal struct {
	open   bool
	id     protocol.RunnerID
	host   string
	mode   rootsMode
	cursor int // in the list
	row    int // in the form
	path   textinput.Model
	num    textinput.Model
	// The form's switches. injectSet is whether inject was chosen: until it
	// is, a new root's follows worktree, as the file's default does.
	worktree, inject, injectSet bool
	was                         cli.RootSwitches         // rootsChange: the root as the form was opened
	question                    string                   // rootsRemove
	routes                      protocol.DataRoutePolicy // rootsRoutes: the one chosen
	sending                     bool
	sent                        int    // the edit it waits for (RootsEditedMsg.From)
	status                      string // the last answer: the results pane is hidden behind this
	failed                      bool
	w, h                        int
}

type rootsMode int

const (
	rootsList rootsMode = iota
	rootsAdd
	rootsChange
	rootsRemove
	rootsMax
	rootsRoutes
)

func (m *RootsModal) IsOpen() bool { return m.open }
func (m *RootsModal) Close()       { m.open = false }

// SetSize gives the modal the space it is drawn in.
func (m *RootsModal) SetSize(w, h int) { m.w, m.h = w, h }

func (m *RootsModal) openFor(r *protocol.RunnerInfo, w, h int) {
	in := func(limit int) textinput.Model {
		t := textinput.New()
		t.Prompt, t.CharLimit = "", limit
		return t
	}
	*m = RootsModal{open: true, id: r.Id, host: string(r.Hostname), path: in(protocol.MaxRootsEditPathLen), num: in(4), w: w, h: h}
}

// RootsEditedMsg is an edit's answer.
type RootsEditedMsg struct {
	Text string
	OK   bool
	// From is the modal's edit this answers; 0 for one typed as a command.
	// The modal can be closed and opened on another runner meanwhile.
	From int
}

// DoRootsEdit sends one change to the runner target names.
func DoRootsEdit(c *cli.Client, target string, e protocol.RootsEdit) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := runnerKeyCtx()
		defer cancel()
		st, res, err := cli.EditRunnerRootsWith(ctx, c, target, e)
		if err != nil {
			return RootsEditedMsg{Text: fmt.Sprintf("%s: %v", cli.RootsEditVerb(e.Op), err)}
		}
		text, ok := cli.FormatRootsEdit(target, e, st, res)
		return RootsEditedMsg{Text: text, OK: ok}
	}
}

// rootsEditCmd is DoRootsEdit, a variable so a test sees what a key or a typed
// line hands it.
var rootsEditCmd = DoRootsEdit

// `E` on the runners table opens the selected runner's roots.
func (a *App) onRunnerRoots(msg tea.KeyMsg) (tea.Cmd, bool) {
	r := a.runners.SelectedRunner()
	if r == nil {
		a.cmdresult.Append(WarnStyle.Render("no runner selected"))
		return nil, true
	}
	a.rootsModal.openFor(r, a.width, a.overlayHeight())
	return nil, true
}

// rootsRunner is the runner the modal is about, as the table lists it now.
func (a *App) rootsRunner() *protocol.RunnerInfo {
	for i := range a.runners.rowRunners {
		if a.runners.rowRunners[i].Id == a.rootsModal.id {
			return &a.runners.rowRunners[i]
		}
	}
	return nil
}

// rootsEdited is an edit's answer: said in the results pane and, when the
// modal is up, in it; made, the form goes back to the list.
func (a *App) rootsEdited(msg RootsEditedMsg) tea.Cmd {
	style := OKStyle
	if !msg.OK {
		style = ErrorStyle
	}
	a.cmdresult.Append(style.Render(msg.Text))
	m := &a.rootsModal
	if m.open && m.sending && msg.From == m.sent {
		m.sending, m.status, m.failed = false, msg.Text, !msg.OK
		if msg.OK || m.mode == rootsRemove {
			m.mode = rootsList
		}
	}
	return a.refreshSnapshot()
}

// liveTasksInRoot is the live tasks of runner id in root that rows hold.
func liveTasksInRoot(rows []protocol.TaskInfo, r *protocol.RunnerInfo, root string) int {
	active := map[protocol.TaskID]bool{}
	for _, t := range r.ActiveTasks {
		active[t.TaskId] = true
	}
	n := 0
	for i := range rows {
		if active[rows[i].Id] && protocol.RootMatches(root, string(rows[i].RepoPath)) {
			n++
		}
	}
	return n
}

// View draws the modal over r, the runner as listed now; nil once it left.
func (m *RootsModal) View(r *protocol.RunnerInfo) string {
	width := max(min(m.w-4, 96), 30)
	inner := width - 6
	var sb strings.Builder
	sb.WriteString(HeaderStyle.Render(fmt.Sprintf("%s (%s): roots", m.host, hex.EncodeToString(m.id.Id[:])[:8])) + "\n\n")
	wrap := lipgloss.NewStyle().Width(inner)
	foot := "Esc close"
	switch {
	case r == nil:
		sb.WriteString(WarnStyle.Render("this runner is not connected any more") + "\n")
	case m.mode == rootsList:
		roots := cli.RunnerRootSwitches(*r)
		// The list may have got shorter since the last key.
		cursor := max(min(m.cursor, len(roots)-1), 0)
		// What fits: the frame, the title, max_tasks, the status and the footer
		// take the rest.
		rows := max(m.h-14, 3)
		start := max(0, min(cursor-rows+1, len(roots)-rows))
		for i := start; i < len(roots) && i < start+rows; i++ {
			sw := "(modes not reported)"
			if roots[i].Known {
				sw = fmt.Sprintf("worktree=%-3s inject=%-3s", onOffWord(roots[i].Worktree), onOffWord(roots[i].Inject))
			}
			line := clipLine(sw+"  "+roots[i].Path, 0, inner-2)
			if i == cursor {
				sb.WriteString(CursorStyle.Render("▸ "+line) + "\n")
			} else {
				sb.WriteString("  " + line + "\n")
			}
		}
		if len(roots) > rows {
			sb.WriteString(MutedStyle.Render(fmt.Sprintf("  %d of %d", cursor+1, len(roots))) + "\n")
		}
		fmt.Fprintf(&sb, "\nmax tasks: %d (%d running)\n", r.MaxTasks, len(r.ActiveTasks))
		sb.WriteString(wrap.Render("file/forward routes: "+cli.RunnerDataRoutesStr(*r)+MutedStyle.Render("  "+cli.RunnerDataRoutesHelp(*r))) + "\n")
		if help := cli.RunnerRemoteEditHelp(*r); help != "" {
			sb.WriteString("\n" + wrap.Render(WarnStyle.Render(help)) + "\n")
		} else {
			foot = "j/k move  a add  Enter change  x remove  m max tasks  f file/forward routes  Esc close"
		}
	case m.mode == rootsRemove:
		sb.WriteString(wrap.Render(m.question) + "\n")
		foot = "y remove  any other key: keep it"
	case m.mode == rootsMax:
		fmt.Fprintf(&sb, "max tasks (1-%d): %s\n", protocol.MaxRunnerTasks, m.num.View())
		foot = "Enter send  Esc back"
	case m.mode == rootsRoutes:
		sb.WriteString("routes for file transfers and port forwards\n\n")
		for _, p := range dataRouteChoices {
			line := fmt.Sprintf("%-10s %s", p, cli.DataRoutesMeaning(p))
			if p == m.routes {
				sb.WriteString(wrap.Render(CursorStyle.Render("▸ "+line)) + "\n")
			} else {
				sb.WriteString(wrap.Render("  "+line) + "\n")
			}
		}
		sb.WriteString("\n" + wrap.Render(MutedStyle.Render(protocol.DataRoutesOutOfScope)) + "\n")
		foot = "j/k move  Enter send  Esc back"
	default:
		at := func(row int, s string) {
			if m.row == row {
				sb.WriteString(CursorStyle.Render("▸ ") + s + "\n")
			} else {
				sb.WriteString("  " + s + "\n")
			}
		}
		if m.mode == rootsAdd {
			m.path.Width = max(inner-12, 10)
			at(0, "path      "+m.path.View())
		} else {
			sb.WriteString("  path      " + clipLine(m.was.Path, 0, inner-12) + "\n")
		}
		at(1, "worktree  "+onOffWord(m.worktree)+MutedStyle.Render("  (on: a task gets a git worktree of its own; off: it runs in the directory)"))
		at(2, "inject    "+onOffWord(m.inject)+MutedStyle.Render("  (on: a task gets the harness settings and skills)"))
		foot = "Tab/↑↓ move  Space switch  Enter send  Esc back"
	}
	if m.sending {
		sb.WriteString("\n" + MutedStyle.Render("sent; waiting for the runner") + "\n")
	} else if m.status != "" {
		style := OKStyle
		if m.failed {
			style = ErrorStyle
		}
		sb.WriteString("\n" + wrap.Render(style.Render(m.status)) + "\n")
	}
	sb.WriteString("\n" + MutedStyle.Render(foot))
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("62")).
		Padding(1, 2).Width(width).Render(sb.String())
}

func onOffWord(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// dataRouteChoices are the settings the form offers, in its order.
var dataRouteChoices = []protocol.DataRoutePolicy{protocol.DataRoutesAny, protocol.DataRoutesNoDirect, protocol.DataRoutesNoSplice}

// moveRoutes steps the chosen setting by d, stopping at the ends.
func (m *RootsModal) moveRoutes(d int) {
	at := max(slices.Index(dataRouteChoices, m.routes), 0)
	m.routes = dataRouteChoices[max(min(at+d, len(dataRouteChoices)-1), 0)]
}

func (m *RootsModal) form(mode rootsMode, sw cli.RootSwitches) {
	m.mode, m.status, m.was = mode, "", sw
	m.worktree, m.inject, m.injectSet = sw.Worktree, sw.Inject, mode == rootsChange
	m.path.SetValue(sw.Path)
	m.path.CursorEnd()
	m.row = 1
	if mode == rootsAdd {
		m.row = 0
		m.path.Focus()
	}
}

func (m *RootsModal) fail(text string) { m.status, m.failed = text, true }

// inRootsModal is a key on the modal.
func (a *App) inRootsModal(msg tea.KeyMsg) tea.Cmd {
	m := &a.rootsModal
	if m.sending { // one change at a time; Esc still closes
		if msg.Type == tea.KeyEsc {
			m.Close()
		}
		return nil
	}
	r := a.rootsRunner()
	if r == nil {
		if msg.Type == tea.KeyEsc || msg.String() == "q" {
			m.Close()
		}
		return nil
	}
	send := func(e protocol.RootsEdit, err error) tea.Cmd {
		switch {
		case err != nil:
			m.fail(err.Error())
			return nil
		case a.client == nil:
			m.fail("not connected")
			return nil
		}
		a.rootsSent++
		from := a.rootsSent
		m.sending, m.sent = true, from
		ask := rootsEditCmd(a.client, m.id.Hex(), e)
		return func() tea.Msg {
			msg := ask()
			if ed, ok := msg.(RootsEditedMsg); ok {
				ed.From = from
				return ed
			}
			return msg
		}
	}
	roots := cli.RunnerRootSwitches(*r)
	m.cursor = max(min(m.cursor, len(roots)-1), 0)

	switch m.mode {
	case rootsList:
		return a.inRootsList(msg, r, roots)
	case rootsRemove:
		if msg.String() == modalKeys.ConfirmYes || msg.String() == modalKeys.ConfirmYesUpper {
			return send(cli.RootsRemove(m.was.Path))
		}
		m.mode, m.status, m.failed = rootsList, "nothing removed", false
		return nil
	case rootsMax:
		switch msg.Type {
		case tea.KeyEsc:
			m.mode, m.status = rootsList, ""
			return nil
		case tea.KeyEnter:
			n, err := strconv.ParseUint(strings.TrimSpace(m.num.Value()), 10, 32)
			if err != nil {
				m.fail(fmt.Sprintf("max tasks %q, want 1-%d", m.num.Value(), protocol.MaxRunnerTasks))
				return nil
			}
			return send(cli.MaxTasksEdit(n))
		}
		var cmd tea.Cmd
		m.num, cmd = m.num.Update(msg)
		return cmd
	}

	if m.mode == rootsRoutes {
		switch msg.Type {
		case tea.KeyEsc:
			m.mode, m.status = rootsList, ""
		case tea.KeyDown, tea.KeyTab:
			m.moveRoutes(1)
		case tea.KeyUp, tea.KeyShiftTab:
			m.moveRoutes(-1)
		case tea.KeyEnter:
			return send(cli.DataRoutesEdit(m.routes.String()))
		case tea.KeyRunes: // a fast jj is one message
			for _, c := range msg.Runes {
				switch c {
				case 'j':
					m.moveRoutes(1)
				case 'k':
					m.moveRoutes(-1)
				}
			}
		}
		return nil
	}

	first := 1
	if m.mode == rootsAdd {
		first = 0
	}
	move := func(d int) {
		n := 3 - first
		m.row = first + (m.row-first+d+n)%n
		if m.row == 0 {
			m.path.Focus()
		} else {
			m.path.Blur()
		}
	}
	switch msg.Type {
	case tea.KeyEsc:
		m.mode, m.status = rootsList, ""
		return nil
	case tea.KeyTab, tea.KeyDown:
		move(1)
		return nil
	case tea.KeyShiftTab, tea.KeyUp:
		move(-1)
		return nil
	case tea.KeyEnter:
		if m.mode == rootsAdd {
			return send(cli.RootsAdd(strings.TrimSpace(m.path.Value()), onOffWord(m.worktree), onOffWord(m.inject)))
		}
		// Only what was changed here, so a switch somebody else changed
		// meanwhile is not put back.
		wt, inj := "", ""
		if m.worktree != m.was.Worktree {
			wt = onOffWord(m.worktree)
		}
		if m.inject != m.was.Inject {
			inj = onOffWord(m.inject)
		}
		return send(cli.RootsSet(m.was.Path, wt, inj))
	}
	if m.row == 0 {
		var cmd tea.Cmd
		m.path, cmd = m.path.Update(msg)
		return cmd
	}
	if msg.String() == " " {
		if m.row == 1 {
			m.worktree = !m.worktree
			if !m.injectSet {
				m.inject = m.worktree
			}
		} else {
			m.inject, m.injectSet = !m.inject, true
		}
	}
	return nil
}

// inRootsList is a key on the list of roots. A fast jj arrives as one KeyRunes
// message, so every rune of it moves.
func (a *App) inRootsList(msg tea.KeyMsg, r *protocol.RunnerInfo, roots []cli.RootSwitches) tea.Cmd {
	m := &a.rootsModal
	editable := cli.RunnerRemoteEditHelp(*r) == ""
	change := func() {
		if !editable || len(roots) == 0 {
			return
		}
		m.form(rootsChange, roots[m.cursor])
	}
	switch msg.Type {
	case tea.KeyEsc:
		m.Close()
	case tea.KeyDown:
		m.cursor = min(m.cursor+1, max(len(roots)-1, 0))
	case tea.KeyUp:
		m.cursor = max(m.cursor-1, 0)
	case tea.KeyEnter:
		change()
	case tea.KeyRunes:
		for _, c := range msg.Runes {
			switch {
			case c == 'q':
				m.Close()
				return nil
			case c == 'j':
				m.cursor = min(m.cursor+1, max(len(roots)-1, 0))
			case c == 'k':
				m.cursor = max(m.cursor-1, 0)
			case !editable:
			case c == 'a':
				m.form(rootsAdd, cli.RootSwitches{Worktree: true, Inject: true})
				return nil
			case c == 'x' && len(roots) > 0:
				p := roots[m.cursor].Path
				m.was, m.mode, m.status = roots[m.cursor], rootsRemove, ""
				m.question = fmt.Sprintf("Remove %s from %s? %d live task(s) there go on; no new one opens. The directory is not touched. (y/n)",
					p, m.host, liveTasksInRoot(a.tasks.Rows(), r, p))
				return nil
			case c == 'm':
				m.mode, m.status = rootsMax, ""
				m.num.SetValue(strconv.Itoa(int(r.MaxTasks)))
				m.num.CursorEnd()
				m.num.Focus()
				return nil
			case c == 'f':
				p, known := r.DataRoutes()
				if !known {
					m.fail(cli.RunnerDataRoutesHelp(*r) + "; update the runner first")
					return nil
				}
				m.mode, m.status, m.routes = rootsRoutes, "", p
				return nil
			}
		}
	}
	return nil
}
