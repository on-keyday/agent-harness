package tui

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/table"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// IssuesModel is the issue list modal (Y): the server-kept issues, the rows
// `issue ls` prints. A modal rather than a fifth table because the tab bar
// names every table in full and must fit 80 cells with the fleet summary. Its state cell is cli's (IssueStateWord), so the TUI and
// the command line cannot word the same issue differently; "closed" always
// carries its reason, and a count of zero is printed as 0 (checklist 31).
type IssuesModel struct {
	table    table.Model
	baseCols []table.Column
	open     bool
	focused  bool
	width    int
	w, h     int // the screen, for the modal box
	// all is the list answer; filter (the s key) picks the rows shown, and
	// rows[i] is the full IssueRow for table row i, mirrored for the keys
	// (which act on the full 32-hex id).
	all    []protocol.IssueRow
	filter verb.IssueStateFilter
	rows   []protocol.IssueRow
	now    func() time.Time
}

// issueWideMinWidth is the panel width from which Repo and Filed join the
// table. Below it the table is ID, State, Title, Props, Tasks: the title is
// the one cell that says what the issue is, so it is the flex column.
const issueWideMinWidth = 100

// issueColsFor is the ONE place the column set is decided; the row builder
// asks the same question through showsWide (see schedColsFor for why).
func issueColsFor(width int) []table.Column {
	cols := []table.Column{
		{Title: "ID", Width: 8},
		{Title: "State", Width: 22}, // closed:task_succeeded
		{Title: "Title", Width: 0},
		{Title: "Props", Width: 5},
		{Title: "Tasks", Width: 5},
	}
	if width >= issueWideMinWidth {
		cols = append(cols,
			table.Column{Title: "Repo", Width: 24},
			table.Column{Title: "Filed", Width: 10})
	}
	return cols
}

func fitIssueColumns(base []table.Column, w int) []table.Column {
	return fitColumns(base, w, flexColumn(base, "Title"))
}

func NewIssues() IssuesModel {
	cols := issueColsFor(0)
	t := table.New(table.WithColumns(cols), table.WithFocused(false))
	return IssuesModel{table: t, baseCols: cols}
}

func (m *IssuesModel) Focus() {
	m.focused = true
	m.table.Focus()
}

func (m *IssuesModel) Blur() {
	m.focused = false
	m.table.Blur()
}

func (m *IssuesModel) IsFocused() bool { return m.focused }

func (m *IssuesModel) IsOpen() bool { return m.open }

// Open shows the modal sized to a w x h screen.
func (m *IssuesModel) Open(w, h int) {
	m.open = true
	m.w, m.h = w, h
	m.SetSize(modalTableWidth(w), modalTableHeight(h))
	m.Focus()
}

func (m *IssuesModel) Close() {
	m.open = false
	m.Blur()
}

func modalTableWidth(w int) int {
	if w < 80 {
		return 76
	}
	return w - 8
}

func modalTableHeight(h int) int {
	if h < 24 {
		return 10
	}
	return h - 12
}

// ModalView is the box the modal draws: the table, then the keys (or, while a
// delete awaits its answer, the question: the screen is the modal's, so the
// question has no other place to be seen).
func (m *IssuesModel) ModalView(rmID string) string {
	foot := "N new · enter decide (starts a task) · E edit · p propose · c close · r reopen · x delete · d detail · esc close"
	if rmID != "" {
		foot = issueRmPrompt(rmID)
	}
	head := FocusedStyle.Render("Issues") + "  " + MutedStyle.Render(m.filterLine())
	body := head + "\n" + m.table.View() + "\n" + MutedStyle.Render(foot)
	switch {
	case len(m.all) == 0:
		body = head + "\n" + MutedStyle.Render("no issues — N files one") + "\n" + MutedStyle.Render(foot)
	case len(m.rows) == 0:
		body = head + "\n" + MutedStyle.Render("none in state "+m.filter.String()+" — s shows the next state") + "\n" + MutedStyle.Render(foot)
	}
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1).Render(body)
}

func (m *IssuesModel) showsWide() bool { return m.width >= issueWideMinWidth }

// SetSize fits the columns to w. A change of the column set rebuilds the rows
// under the new columns: bubbles indexes row[i] per COLUMN.
func (m *IssuesModel) SetSize(w, h int) {
	m.table.SetWidth(w)
	m.table.SetHeight(h)
	m.width = w
	m.baseCols = issueColsFor(w)
	cols := fitIssueColumns(m.baseCols, w)
	if len(cols) == len(m.table.Columns()) {
		m.table.SetColumns(cols)
		return
	}
	cursor := m.table.Cursor()
	m.table.SetRows(nil)
	m.table.SetColumns(cols)
	m.rebuild()
	if cursor > 0 && cursor < len(m.rows) {
		m.table.SetCursor(0)
		m.table.MoveDown(cursor)
	}
}

// SetRows takes the issues of a list answer. The order is the server's.
func (m *IssuesModel) SetRows(rs []protocol.IssueRow) {
	m.all = rs
	m.applyFilter()
}

// filterLine is the modal's heading beside "Issues": the state filter and
// how many of the issues it shows. Every count is printed, 0 included.
func (m *IssuesModel) filterLine() string {
	return fmt.Sprintf("state: %s · %d of %d · s next state", m.filter, len(m.rows), len(m.all))
}

// NextFilter is the s key: the next of verb.IssueStateChoices (all → open →
// running → closed → all), the cursor back on the first row.
func (m *IssuesModel) NextFilter() {
	m.filter = m.filter.Next()
	m.applyFilter()
	m.table.SetCursor(0)
}

// applyFilter derives the shown rows from the list answer and the filter,
// keeping the cursor inside the shorter list.
func (m *IssuesModel) applyFilter() {
	m.rows = verb.FilterIssueRows(m.all, m.filter)
	m.rebuild()
	if c := m.table.Cursor(); c >= len(m.rows) && len(m.rows) > 0 {
		m.table.SetCursor(len(m.rows) - 1)
	}
}

// rebuild is the only place issue cells are produced.
func (m *IssuesModel) rebuild() {
	now := time.Now()
	if m.now != nil {
		now = m.now()
	}
	rows := make([]table.Row, 0, len(m.rows))
	for _, r := range m.rows {
		row := table.Row{
			hex.EncodeToString(r.Id.Id[:4]),
			cli.IssueStateWord(r.IssueState, r.CloseReason),
			cli.IssueOneLine(string(r.Title)),
			fmt.Sprint(r.ProposalCount),
			fmt.Sprint(r.TaskCount),
		}
		if m.showsWide() {
			repo := cli.IssueOneLine(string(r.Repo))
			if repo == "" {
				repo = "-"
			}
			row = append(row, repo, cli.IssueAgo(r.CreatedAt, now))
		}
		rows = append(rows, row)
	}
	setTableRows(&m.table, rows)
}

// SelectedRow is the full row under the cursor, nil when there is none.
func (m *IssuesModel) SelectedRow() *protocol.IssueRow {
	idx := m.table.Cursor()
	if idx < 0 || idx >= len(m.rows) {
		return nil
	}
	return &m.rows[idx]
}

// SelectedID is the 32-hex id under the cursor ("" when none): the argument
// the issue verbs take.
func (m *IssuesModel) SelectedID() string {
	if r := m.SelectedRow(); r != nil {
		return hex.EncodeToString(r.Id.Id[:])
	}
	return ""
}

func (m IssuesModel) Update(msg tea.Msg) (IssuesModel, tea.Cmd) {
	if !m.focused {
		return m, nil
	}
	var cmd tea.Cmd
	m.table, cmd = m.table.Update(msg)
	return m, cmd
}

func (m IssuesModel) View() string { return m.table.View() }

// --- list, detail ---

// IssueListMsg is the answer of DoIssueList.
type IssueListMsg struct {
	Rows []protocol.IssueRow
	Err  error
}

// DoIssueList fetches the issue list through the long-lived client, as a
// command of its own with its own budget (see DoScheduleList).
func DoIssueList(c *cli.Client) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		rows, err := c.IssueList(ctx)
		return IssueListMsg{Rows: rows, Err: err}
	}
}

// requestIssueList asks for a fresh list, one in flight at a time: a request
// made while one is out only marks a follow-up, so a burst of events costs at
// most two lists. nil when there is no client or a list is already out.
func (a *App) requestIssueList() tea.Cmd {
	if a.client == nil {
		return nil
	}
	if a.issueListInFlight {
		a.issueListPending = true
		return nil
	}
	a.issueListInFlight = true
	return DoIssueList(a.client)
}

func (a *App) onIssueListMsg(msg IssueListMsg) tea.Cmd {
	a.issueListInFlight = false
	if msg.Err != nil {
		// An agent without issue authority, or an older server, answers
		// refused: say so once, keep the rows that were there.
		if !a.issueListWarned {
			a.issueListWarned = true
			a.cmdresult.Append(WarnStyle.Render("issues: could not list: " + msg.Err.Error()))
		}
	} else {
		a.issueListWarned = false
		a.issues.SetRows(msg.Rows)
	}
	if a.issueListPending {
		a.issueListPending = false
		return a.requestIssueList()
	}
	return nil
}

// IssueShowMsg carries `issue show`'s answer. Purpose says what asked: the
// detail popup, or one of the forms that is filled from the issue.
type IssueShowMsg struct {
	ID      string
	Purpose issueFormPurpose
	// Popup is true for the d popup (Purpose is then unused).
	Popup  bool
	Detail protocol.IssueDetail
	Err    error
}

// DoIssueShow fetches one issue's detail through the long-lived client for
// the d popup.
func DoIssueShow(c *cli.Client, id string) tea.Cmd {
	return doIssueShow(c, id, IssueShowMsg{Popup: true})
}

// DoIssueFormData fetches the issue a form is filled from (the edit form's
// stored values, the decision form's proposal list).
func DoIssueFormData(c *cli.Client, id string, p issueFormPurpose) tea.Cmd {
	return doIssueShow(c, id, IssueShowMsg{Purpose: p})
}

func doIssueShow(c *cli.Client, id string, base IssueShowMsg) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		d, err := c.IssueShow(ctx, id)
		base.ID, base.Detail, base.Err = id, d, err
		return base
	}
}

func (a *App) onIssueShowMsg(msg IssueShowMsg) {
	if msg.Err != nil {
		a.cmdresult.Append(ErrorStyle.Render("issue show " + schedShort(msg.ID) + " failed: " + msg.Err.Error()))
		return
	}
	if msg.Popup {
		a.detail.OpenWrapped("Issue detail", strings.TrimRight(cli.IssueDetailText(msg.Detail, time.Now()), "\n"))
		return
	}
	a.issueForm.SetSize(a.width, a.height)
	switch msg.Purpose {
	case issueFormEdit:
		a.issueForm.OpenIssueEdit(msg.Detail)
	case issueFormDecide:
		a.issueForm.OpenIssueDecide(msg.Detail, a.authority(), a.tasks.Rows())
	}
}

// --- keys ---

// onIssues (Y) opens the issue list modal and asks for a fresh list.
func (a *App) onIssues(msg tea.KeyMsg) (tea.Cmd, bool) {
	a.issues.Open(a.width, a.height)
	return a.requestIssueList(), true
}

// inIssuesModal owns every key while the issue list is open. The letters are
// the modal's own (the main view's keys do not apply under it); an overlay
// above it — the issue form, the authority picker, a pending delete — comes
// first in appOverlays.
func (a *App) inIssuesModal(msg tea.KeyMsg) tea.Cmd {
	var cmd tea.Cmd
	handled := true
	switch msg.String() {
	case "esc", "q":
		a.issues.Close()
		return nil
	case "N":
		cmd, _ = a.onIssueNew()
	case "E":
		cmd, _ = a.onIssueEdit(msg)
	case "p":
		cmd, _ = a.onIssuePropose(msg)
	case "enter":
		cmd, _ = a.onIssueDecide(msg)
	case "d":
		cmd, _ = a.onIssueDetail()
	case "s":
		a.issues.NextFilter()
	case "c":
		cmd, _ = a.onIssueClose(msg)
	case "r":
		cmd, _ = a.onIssueReopen(msg)
	case "x":
		cmd, _ = a.onIssueRm(msg)
	default:
		handled = false
	}
	if handled {
		return cmd
	}
	a.issues, cmd = a.issues.Update(msg)
	return cmd
}

// issueNeedID is the selected issue's id, or a warning naming the verb.
func (a *App) issueNeedID(verbName string) (string, bool) {
	id := a.issues.SelectedID()
	if id == "" {
		a.cmdresult.Append(WarnStyle.Render(verbName + ": no issue selected"))
		return "", false
	}
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render(verbName + ": not connected"))
		return "", false
	}
	return id, true
}

// onIssueNew (N in the issues table) opens the new-issue form.
func (a *App) onIssueNew() (tea.Cmd, bool) {
	repo := a.defaultRepo
	if repo == "" {
		if rs := uniqueRepoPaths(a.runnersSnapshot); len(rs) > 0 {
			repo = rs[0]
		}
	}
	a.issueForm.SetSize(a.width, a.height)
	a.issueForm.OpenIssueNew(repo)
	return nil, true
}

func (a *App) onIssueEdit(msg tea.KeyMsg) (tea.Cmd, bool) {
	id, ok := a.issueNeedID("issue edit")
	if !ok {
		return nil, true
	}
	return DoIssueFormData(a.client, id, issueFormEdit), true
}

func (a *App) onIssuePropose(msg tea.KeyMsg) (tea.Cmd, bool) {
	id, ok := a.issueNeedID("issue propose")
	if !ok {
		return nil, true
	}
	a.issueForm.SetSize(a.width, a.height)
	a.issueForm.OpenIssuePropose(id)
	return nil, true
}

// onIssueDecide (Enter in the issues table) reads the issue, then opens the
// decision form on its proposals.
func (a *App) onIssueDecide(msg tea.KeyMsg) (tea.Cmd, bool) {
	id, ok := a.issueNeedID("issue decide")
	if !ok {
		return nil, true
	}
	return DoIssueFormData(a.client, id, issueFormDecide), true
}

func (a *App) onIssueDetail() (tea.Cmd, bool) {
	id, ok := a.issueNeedID("issue show")
	if !ok {
		return nil, true
	}
	return DoIssueShow(a.client, id), true
}

func (a *App) issueIDCmd(sub, id string) tea.Cmd {
	return tuiVerbs{a}.issueID("issue "+sub, verb.IssueIDAction{Sub: sub, ID: id})
}

func (a *App) onIssueClose(msg tea.KeyMsg) (tea.Cmd, bool) {
	id, ok := a.issueNeedID("issue close")
	if !ok {
		return nil, true
	}
	return a.issueIDCmd(verb.SubClose, id), true
}

func (a *App) onIssueReopen(msg tea.KeyMsg) (tea.Cmd, bool) {
	id, ok := a.issueNeedID("issue reopen")
	if !ok {
		return nil, true
	}
	return a.issueIDCmd(verb.SubReopen, id), true
}

// onIssueRm only ASKS: it arms issueRmID, and inIssueRmConfirm (the first
// overlay) takes the next key.
func (a *App) onIssueRm(msg tea.KeyMsg) (tea.Cmd, bool) {
	id := a.issues.SelectedID()
	if id == "" {
		a.cmdresult.Append(WarnStyle.Render("issue rm: no issue selected"))
		return nil, true
	}
	a.issueRmID = id
	a.cmdresult.Append(WarnStyle.Render(issueRmPrompt(id)))
	return nil, true
}

func issueRmPrompt(id string) string {
	return fmt.Sprintf("issue rm %s: delete it? y deletes, any other key keeps it", schedShort(id))
}

// inIssueRmConfirm owns the keys while a delete awaits its answer: y deletes,
// anything else — q included — keeps the issue.
func (a *App) inIssueRmConfirm(msg tea.KeyMsg) tea.Cmd {
	id := a.issueRmID
	a.issueRmID = ""
	if msg.String() == "y" || msg.String() == "Y" {
		return a.issueIDCmd(verb.SubRm, id)
	}
	a.cmdresult.Append(fmt.Sprintf("issue rm %s: cancelled; nothing deleted", schedShort(id)))
	return nil
}
