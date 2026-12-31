package tui

import (
	"context"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/table"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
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
	// all is the list answer; filter (the s key) and repo (the R key, a repo
	// word or "" for every repo) pick the rows shown, and group (the g key)
	// lists them under one heading per repo or key prefix (verb.GroupIssueRows).
	// rows[i] is the full IssueRow for table row i, mirrored for the keys
	// (which act on the full 32-hex id); a heading row is a zero IssueRow
	// with header[i] its text, and the cursor never rests on one
	// (skipHeader), so SelectedRow only ever sees an issue.
	all []protocol.IssueRow
	// liveAll and archAll are the two list answers; all is the one the open
	// view shows. archived is the A key: the archive view (issue ls
	// --archived), where an issue is read, brought back (u) or deleted (x).
	liveAll, archAll []protocol.IssueRow
	archived         bool
	filter           verb.IssueStateFilter
	repo             string
	group            verb.IssueGroupBy
	rows             []protocol.IssueRow
	header           []string
	shown            int // issues among rows (headings not counted)
	now              func() time.Time
}

// issueWideMinWidth is the panel width from which Repo and Filed join the
// table. Below it the table is ID, State, Title, Props, Tasks: the title is
// the one cell that says what the issue is, so it is the flex column.
const issueWideMinWidth = 100

// issueKeyMinWidth is the panel width from which Key joins them: a key starts
// with its kind ("ux:"), so a cut one still tells the kind, and at this width
// the title still has 40 cells.
const issueKeyMinWidth = 150

// issueColsFor is the ONE place the column set is decided; the row builder
// asks the same question through showsWide and showsKey (see schedColsFor for why).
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
	if width >= issueKeyMinWidth {
		cols = append(cols, table.Column{Title: "Key", Width: 20})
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
	// The modal always opens on the live list: the archive view is a mode the
	// operator asked for with A, not one to find again later.
	if m.archived {
		m.archived, m.all = false, m.liveAll
		m.applyFilter()
	}
	m.open = true
	m.Resize(w, h)
	m.Focus()
}

// Resize fits the modal to a w x h screen.
func (m *IssuesModel) Resize(w, h int) {
	m.w, m.h = w, h
	m.SetSize(modalTableWidth(w), modalTableHeight(h))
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
	foot := "N new · enter decide (starts a task) · E edit · p propose · c close · r reopen · a archive · x delete · d detail · A archive view · S stats · esc close"
	if m.archived {
		foot = "u unarchive · x delete · d detail · N new · A back to the live list · esc close"
	}
	if rmID != "" {
		foot = issueRmPrompt(rmID)
	}
	title := "Issues"
	if m.archived {
		title = "Issues — archive"
	}
	head := FocusedStyle.Render(title) + "  " + MutedStyle.Render(m.filterLine())
	body := head + "\n" + m.headerLines(m.table.View()) + "\n" + MutedStyle.Render(foot)
	switch {
	case len(m.all) == 0:
		empty := "no issues — N files one"
		if m.archived {
			empty = "the archive is empty — a closed issue moves here with a, or by itself a week after it closed"
		}
		body = head + "\n" + MutedStyle.Render(empty) + "\n" + MutedStyle.Render(foot)
	case m.shown == 0:
		body = head + "\n" + MutedStyle.Render("none match state: "+m.filter.String()+" · repo: "+m.repoLabel()+" — s / R show the next") + "\n" + MutedStyle.Render(foot)
	}
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1).Render(body)
}

func (m *IssuesModel) showsWide() bool { return m.width >= issueWideMinWidth }
func (m *IssuesModel) showsKey() bool  { return m.width >= issueKeyMinWidth }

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
	m.skipHeader(+1)
}

// SetRows takes the issues of a list answer. The order is the server's.
func (m *IssuesModel) SetRows(rs []protocol.IssueRow) {
	m.liveAll = rs
	if !m.archived {
		m.all = rs
		m.applyFilter()
	}
}

// SetArchiveRows takes the archive's list answer.
func (m *IssuesModel) SetArchiveRows(rs []protocol.IssueRow) {
	m.archAll = rs
	if m.archived {
		m.all = rs
		m.applyFilter()
	}
}

// ToggleArchived is the A key: the archive view, or the live list again. The
// archive's rows are whatever was last read; the caller asks for a fresh list.
func (m *IssuesModel) ToggleArchived() {
	m.archived = !m.archived
	m.all = m.liveAll
	if m.archived {
		m.all = m.archAll
	}
	m.repo = ""
	m.applyFilter()
	m.table.SetCursor(0)
	m.skipHeader(+1)
}

// filterLine is the modal's heading beside "Issues": the state and repo
// filters, how many of the issues they show, and the keys that change them.
// Every count is printed, 0 included.
func (m *IssuesModel) filterLine() string {
	group := "g ungroup"
	switch m.group.Next() {
	case verb.IssueGroupRepo:
		group = "g group by repo"
	case verb.IssueGroupKeyPrefix:
		group = "g group by key"
	}
	return fmt.Sprintf("state: %s · repo: %s · %d of %d · s next state · R next repo · %s", m.filter, m.repoLabel(), m.shown, len(m.all), group)
}

func (m *IssuesModel) repoLabel() string {
	if m.repo == "" {
		return verb.IssueStateAll
	}
	return cli.IssueOneLine(m.repo)
}

// action is the list the modal shows, as `issue ls` flags would name it: the
// state filter and the repo filter (verb.IssueLsAction.Admits).
func (m *IssuesModel) action() verb.IssueLsAction {
	a := verb.IssueLsAction{State: m.filter, Archived: m.archived, Group: m.group}
	if m.repo != "" {
		a.Repos = []string{m.repo}
	}
	return a
}

// NextFilter is the s key: the next of verb.IssueStateChoices (all → open →
// running → closed → all), the cursor back on the first row.
func (m *IssuesModel) NextFilter() {
	m.filter = m.filter.Next()
	m.applyFilter()
	m.table.SetCursor(0)
	m.skipHeader(+1)
}

// NextRepo is the R key: all, then each repo present in the list answer
// (verb.IssueRepoChoices: byte order, - for no repo last), then all again. A
// repo no longer in the list steps to all.
func (m *IssuesModel) NextRepo() {
	choices := append([]string{""}, verb.IssueRepoChoices(m.all)...)
	next := ""
	for i, c := range choices {
		if c == m.repo {
			next = choices[(i+1)%len(choices)]
			break
		}
	}
	m.repo = next
	m.applyFilter()
	m.table.SetCursor(0)
	m.skipHeader(+1)
}

// NextGroup is the g key: a heading per repo above its rows, then one per key
// prefix, then none.
// The cursor stays on the issue it was on.
func (m *IssuesModel) NextGroup() {
	keep := m.SelectedID()
	m.group = m.group.Next()
	m.applyFilter()
	m.table.SetCursor(0)
	for i, r := range m.rows {
		if !m.isHeader(i) && hex.EncodeToString(r.Id.Id[:]) == keep {
			m.table.MoveDown(i)
			break
		}
	}
	m.skipHeader(+1)
}

// applyFilter derives the shown rows from the list answer and the filters,
// with a heading row before each group's rows when grouped, keeping the cursor
// inside the shorter list and off a heading.
func (m *IssuesModel) applyFilter() {
	a := m.action()
	shown := a.Filter(m.all)
	m.shown = len(shown)
	m.rows, m.header = shown, nil
	if m.group != verb.IssueGroupNone && len(shown) > 0 {
		m.rows, m.header = nil, nil
		for _, g := range verb.GroupIssueRows(shown, m.group) {
			m.rows = append(m.rows, protocol.IssueRow{})
			m.header = append(m.header, cli.IssueGroupHeading(g))
			for _, r := range g.Rows {
				m.rows = append(m.rows, r)
				m.header = append(m.header, "")
			}
		}
	}
	m.rebuild()
	if c := m.table.Cursor(); c >= len(m.rows) && len(m.rows) > 0 {
		m.table.SetCursor(len(m.rows) - 1)
	}
	m.skipHeader(-1)
}

// isHeader reports whether table row i is a repo heading.
func (m *IssuesModel) isHeader(i int) bool {
	return i >= 0 && i < len(m.header) && m.header[i] != ""
}

// skipHeader moves the cursor off a heading row: to the nearest issue in the
// direction dir (+1 down, -1 up), or the other way when there is none that way
// (the top heading). TasksModel.skipHeader's rule, for this table.
func (m *IssuesModel) skipHeader(dir int) {
	c := m.table.Cursor()
	if !m.isHeader(c) {
		return
	}
	for _, d := range []int{dir, -dir} {
		for j := c + d; j >= 0 && j < len(m.rows); j += d {
			if m.isHeader(j) {
				continue
			}
			if j > c {
				m.table.MoveDown(j - c)
			} else {
				m.table.MoveUp(c - j)
			}
			return
		}
	}
}

// headerLines replaces each rendered heading row (its ID cell holds
// headerMarker and the row index) with the heading across the whole line, as
// TasksModel.headerLines does. A heading is never selected, so the line is
// plain text and its width is the table's.
func (m *IssuesModel) headerLines(v string) string {
	if len(m.header) == 0 {
		return v
	}
	lines := strings.Split(v, "\n")
	for k, l := range lines {
		rest, ok := strings.CutPrefix(strings.TrimLeft(l, " "), headerMarker)
		if !ok {
			continue
		}
		n := 0
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		i, err := strconv.Atoi(rest[:n])
		if err != nil || !m.isHeader(i) {
			continue
		}
		w := runewidth.StringWidth(l)
		h := runewidth.Truncate(" "+m.header[i], w, "…")
		lines[k] = h + strings.Repeat(" ", max(0, w-runewidth.StringWidth(h)))
	}
	return strings.Join(lines, "\n")
}

// rebuild is the only place issue cells are produced.
func (m *IssuesModel) rebuild() {
	now := time.Now()
	if m.now != nil {
		now = m.now()
	}
	rows := make([]table.Row, 0, len(m.rows))
	ncols := len(issueColsFor(m.width))
	for i, r := range m.rows {
		if m.isHeader(i) {
			// The ID cell carries the marker headerLines finds; no issue's ID
			// cell (8 hex) can start with it.
			row := make(table.Row, ncols)
			row[0] = headerMarker + strconv.Itoa(i)
			rows = append(rows, row)
			continue
		}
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
		if m.showsKey() {
			row = append(row, cli.IssueOneLine(string(r.Key)))
		}
		rows = append(rows, row)
	}
	setTableRows(&m.table, rows)
}

// SelectedRow is the full row under the cursor, nil when there is none.
func (m *IssuesModel) SelectedRow() *protocol.IssueRow {
	idx := m.table.Cursor()
	if idx < 0 || idx >= len(m.rows) || m.isHeader(idx) {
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
	before := m.table.Cursor()
	m.table, cmd = m.table.Update(msg)
	dir := +1
	if m.table.Cursor() < before {
		dir = -1
	}
	m.skipHeader(dir)
	return m, cmd
}

func (m IssuesModel) View() string { return m.headerLines(m.table.View()) }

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

// IssueArchiveListMsg is the answer of DoIssueArchiveList.
type IssueArchiveListMsg struct {
	Rows []protocol.IssueRow
	Err  error
}

// DoIssueArchiveList fetches the archive's list (issue ls --archived) through
// the long-lived client.
func DoIssueArchiveList(c *cli.Client) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		rows, err := c.IssueListArchived(ctx)
		return IssueArchiveListMsg{Rows: rows, Err: err}
	}
}

// requestIssueArchiveList is requestIssueList for the archive's list, and only
// while the archive view is the one open: nothing else shows those rows.
func (a *App) requestIssueArchiveList() tea.Cmd {
	if a.client == nil || !a.issues.IsOpen() || !a.issues.archived {
		return nil
	}
	if a.issueArchInFlight {
		a.issueArchPending = true
		return nil
	}
	a.issueArchInFlight = true
	return DoIssueArchiveList(a.client)
}

func (a *App) onIssueArchiveListMsg(msg IssueArchiveListMsg) tea.Cmd {
	a.issueArchInFlight = false
	if msg.Err != nil {
		a.cmdresult.Append(WarnStyle.Render("issues: could not list the archive: " + msg.Err.Error()))
	} else {
		a.issues.SetArchiveRows(msg.Rows)
	}
	if a.issueArchPending {
		a.issueArchPending = false
		return a.requestIssueArchiveList()
	}
	return nil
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
	a.fitIssueList()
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
	case "A":
		a.issues.ToggleArchived()
		cmd = a.requestIssueArchiveList()
	case "a":
		cmd, _ = a.onIssueArchive(msg)
	case "u":
		cmd, _ = a.onIssueUnarchive(msg)
	case "N":
		cmd, _ = a.onIssueNew()
	case "E", "p", "enter", "c", "r":
		if a.issues.archived {
			// The server would answer no_such_issue (an acting verb reaches the
			// live list); say what to do instead.
			a.cmdresult.Append(WarnStyle.Render("an archived issue is read-only: u brings it back to the live list, x deletes it"))
			return nil
		}
		switch msg.String() {
		case "E":
			cmd, _ = a.onIssueEdit(msg)
		case "p":
			cmd, _ = a.onIssuePropose(msg)
		case "enter":
			cmd, _ = a.onIssueDecide(msg)
		case "c":
			cmd, _ = a.onIssueClose(msg)
		case "r":
			cmd, _ = a.onIssueReopen(msg)
		}
	case "d":
		cmd, _ = a.onIssueDetail()
	case "s":
		a.issues.NextFilter()
	case "R":
		a.issues.NextRepo()
	case "g":
		a.issues.NextGroup()
	case "S":
		cmd = a.onIssueStatsKey()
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

// onIssueArchive (a, live view) moves the selected closed issue into the
// archive; the server refuses an issue that is not closed.
func (a *App) onIssueArchive(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.issues.archived {
		a.cmdresult.Append(WarnStyle.Render("issue archive: this issue is already archived (u brings it back)"))
		return nil, true
	}
	id, ok := a.issueNeedID("issue archive")
	if !ok {
		return nil, true
	}
	return a.issueIDCmd(verb.SubArchive, id), true
}

// onIssueUnarchive (u, archive view) moves the selected archived issue back
// into the live list, closed.
func (a *App) onIssueUnarchive(msg tea.KeyMsg) (tea.Cmd, bool) {
	if !a.issues.archived {
		a.cmdresult.Append(WarnStyle.Render("issue unarchive: open the archive view first (A)"))
		return nil, true
	}
	id, ok := a.issueNeedID("issue unarchive")
	if !ok {
		return nil, true
	}
	return a.issueIDCmd(verb.SubUnarchive, id), true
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
