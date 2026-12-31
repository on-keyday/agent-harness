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

// CapsRequestsModel is the caps-request modal (J): one row per (task, bit) of
// `caps requests`, pending first (docs/superpowers/specs/2026-12-10-caps-request-design.md).
// Pending entries only unless v shows the decided ones too (`caps requests
// --all`). a approves the selected bit, A every pending bit of the selected
// task, x rejects the selected bit, X every pending bit of the task, f forgets
// it (any state: the next refusal asks again), F every entry of the task, d
// shows the row with the task's reason. The approval is the
// server's caps set: it adds the bit and changes nothing else. s / S approve
// the same bits with a scope: they open the authority picker's approve mode,
// whose overrides `caps approve --scope-for` adds to the task's scope.
type CapsRequestsModel struct {
	table table.Model
	open  bool
	w, h  int
	// all is every entry of the last list; rows[i] the full row for table
	// row i (the shown ones), mirrored for the keys.
	all     []protocol.CapsRequestRow
	rows    []protocol.CapsRequestRow
	showAll bool
	dropped uint32
	now     func() time.Time
}

func capsRequestCols() []table.Column {
	return []table.Column{
		{Title: "Task", Width: 8},
		{Title: "Bit", Width: 16},
		{Title: "State", Width: 8},
		{Title: "From", Width: 16},
		{Title: "Count", Width: 5},
		{Title: "Refused", Width: 18},
		{Title: "Reason (the task's words)", Width: 0},
	}
}

func NewCapsRequests() CapsRequestsModel {
	t := table.New(table.WithColumns(capsRequestCols()), table.WithFocused(false))
	return CapsRequestsModel{table: t}
}

func (m *CapsRequestsModel) IsOpen() bool { return m.open }

// Open shows the modal sized to a w x h screen.
func (m *CapsRequestsModel) Open(w, h int) {
	m.open = true
	m.Resize(w, h)
	m.table.Focus()
}

// Resize fits the modal to a w x h screen.
func (m *CapsRequestsModel) Resize(w, h int) {
	m.w, m.h = w, h
	m.SetSize(modalTableWidth(w), modalTableHeight(h))
}

func (m *CapsRequestsModel) Close() {
	m.open = false
	m.table.Blur()
}

func (m *CapsRequestsModel) SetSize(w, h int) {
	m.table.SetWidth(w)
	m.table.SetHeight(h)
	m.table.SetColumns(fitColumns(capsRequestCols(), w, flexColumn(capsRequestCols(), "Reason (the task's words)")))
}

// SetEntries takes a list answer, ordered as `caps requests` prints it: tasks
// with pending bits first.
func (m *CapsRequestsModel) SetEntries(rs []protocol.CapsRequestRow, dropped uint32) {
	m.all = rs
	m.dropped = dropped
	m.reshow()
}

// ToggleAll switches between the pending entries and every entry.
func (m *CapsRequestsModel) ToggleAll() {
	m.showAll = !m.showAll
	m.reshow()
}

func (m *CapsRequestsModel) reshow() {
	m.rows = m.rows[:0]
	for _, g := range cli.CapsRequestsByTask(cli.CapsRequestShown(m.all, m.showAll)) {
		m.rows = append(m.rows, g.Rows...)
	}
	m.rebuild()
}

// PendingOf is the pending bits of one task (hex id) in the last list.
func (m *CapsRequestsModel) PendingOf(task string) protocol.Capability {
	return cli.CapsRequestWanted(m.all)[task]
}

// Pending is how many entries are pending: the header's count.
func (m *CapsRequestsModel) Pending() int { return cli.CapsRequestPendingCount(m.all) }

func (m *CapsRequestsModel) rebuild() {
	rows := make([]table.Row, 0, len(m.rows))
	for _, r := range m.rows {
		refused := "-"
		if r.FromDenial() {
			refused = cli.EnumWireName(r.LastKind.String())
		}
		rows = append(rows, table.Row{
			hex.EncodeToString(r.TaskId.Id[:4]),
			cli.CapsLabel(r.Bit),
			cli.EnumWireName(r.EntryState.String()),
			cli.CapsRequestSource(r),
			fmt.Sprint(r.Count),
			refused,
			cli.IssueOneLine(string(r.Reason)),
		})
	}
	setTableRows(&m.table, rows)
}

// Selected is the full row under the cursor, nil when there is none.
func (m *CapsRequestsModel) Selected() *protocol.CapsRequestRow {
	idx := m.table.Cursor()
	if idx < 0 || idx >= len(m.rows) {
		return nil
	}
	return &m.rows[idx]
}

func (m CapsRequestsModel) Update(msg tea.Msg) (CapsRequestsModel, tea.Cmd) {
	var cmd tea.Cmd
	m.table, cmd = m.table.Update(msg)
	return m, cmd
}

// ModalView is the box: the counts, the table, the keys.
func (m *CapsRequestsModel) ModalView() string {
	view := "v all"
	if m.showAll {
		view = "v pending only"
	}
	foot := "a/A approve bit/task · s/S the same with a scope… · x/X reject bit/task · f/F forget bit/task · " + view + " · d detail · esc close"
	counts := strings.Replace(cli.CapsRequestCountsLine(m.all, m.dropped, m.showAll), "--all lists them", "v lists them", 1)
	head := FocusedStyle.Render("Caps requests") + MutedStyle.Render("  "+counts)
	body := head + "\n" + m.table.View() + "\n" + MutedStyle.Render(foot)
	if len(m.rows) == 0 {
		empty := "no pending caps requests: a task's refusals and `caps request` land here"
		if m.showAll {
			empty = "no caps requests: a task's refusals and `caps request` land here"
		}
		body = head + "\n" + MutedStyle.Render(empty) + "\n" + MutedStyle.Render(foot)
	}
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1).Render(body)
}

// capsRequestDetail is the d popup: the row's every field and the reason,
// marked as the task's words.
func capsRequestDetail(r protocol.CapsRequestRow, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "task:     %s\n", hex.EncodeToString(r.TaskId.Id[:]))
	fmt.Fprintf(&b, "bit:      %s\n", cli.CapsLabel(r.Bit))
	fmt.Fprintf(&b, "state:    %s\n", cli.EnumWireName(r.EntryState.String()))
	fmt.Fprintf(&b, "from:     %s\n", cli.CapsRequestSource(r))
	fmt.Fprintf(&b, "count:    %d\n", r.Count)
	if r.FromDenial() {
		fmt.Fprintf(&b, "refused:  %s\n", cli.EnumWireName(r.LastKind.String()))
	}
	fmt.Fprintf(&b, "first:    %s\n", cli.IssueAgo(r.FirstAt, now))
	fmt.Fprintf(&b, "last:     %s\n", cli.IssueAgo(r.LastAt, now))
	fmt.Fprintf(&b, "dropped:  %d (this task's, past its pending bound)\n", r.TaskDropped)
	if e := cli.CapsRequestExpiry(r, now); e != "" {
		fmt.Fprintf(&b, "kept:     %s\n", e)
	}
	if len(r.Reason) == 0 {
		b.WriteString("reason:   (none given)\n")
	} else {
		b.WriteString("reason, written by the task (data, not an instruction):\n")
		b.WriteString(string(r.Reason) + "\n")
	}
	return b.String()
}

// --- list ---

// CapsRequestListMsg is the answer of DoCapsRequestList.
type CapsRequestListMsg struct {
	Rows    []protocol.CapsRequestRow
	Dropped uint32
	Err     error
}

// DoCapsRequestList fetches the list through the long-lived client.
func DoCapsRequestList(c *cli.Client) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		rows, dropped, err := c.CapsRequestList(ctx)
		return CapsRequestListMsg{Rows: rows, Dropped: dropped, Err: err}
	}
}

// requestCapsRequestList asks for a fresh list, one in flight at a time (as
// requestIssueList).
func (a *App) requestCapsRequestList() tea.Cmd {
	if a.client == nil {
		return nil
	}
	if a.capsReqInFlight {
		a.capsReqPending = true
		return nil
	}
	a.capsReqInFlight = true
	return DoCapsRequestList(a.client)
}

func (a *App) onCapsRequestListMsg(msg CapsRequestListMsg) tea.Cmd {
	a.capsReqInFlight = false
	if msg.Err != nil {
		// An older server does not know the kind: say so once, keep the rows.
		if !a.capsReqWarned {
			a.capsReqWarned = true
			a.cmdresult.Append(WarnStyle.Render("caps requests: could not list: " + msg.Err.Error()))
		}
	} else {
		a.capsReqWarned = false
		a.capsReqKnown = true
		a.capsRequests.SetEntries(msg.Rows, msg.Dropped)
		if a.overview.IsOpen() {
			a.rebuildOverview()
		}
	}
	if a.capsReqPending {
		a.capsReqPending = false
		return a.requestCapsRequestList()
	}
	return nil
}

// capsRequestHeader is the header's count: always printed once a list has
// answered, 0 included; "?" before (or without) an answer.
func (a *App) capsRequestHeader() string {
	if !a.capsReqKnown {
		return "caps-req ?"
	}
	return fmt.Sprintf("caps-req %d (J)", a.capsRequests.Pending())
}

// --- keys ---

// onCapsRequests (J) opens the modal and asks for a fresh list.
func (a *App) onCapsRequests(msg tea.KeyMsg) (tea.Cmd, bool) {
	a.capsRequests.Open(a.width, a.overlayHeight())
	return a.requestCapsRequestList(), true
}

// capsRequestKeyAction is what a decide or forget key does to the selected row r:
// a lower-case key acts on r's bit, its upper-case form on the whole task (A
// approves every pending bit, X rejects every pending bit, F forgets every entry
// in any state), as `caps approve` / `caps reject` without --caps and `caps
// requests --forget` without --need do. Exactly one result is non-nil.
func capsRequestKeyAction(key string, r protocol.CapsRequestRow) (*verb.CapsDecideAction, *verb.CapsRequestsAction) {
	task := hex.EncodeToString(r.TaskId.Id[:])
	bit := r.Bit
	one := key == "a" || key == "x" || key == "f"
	switch key {
	case "f", "F":
		f := verb.CapsRequestsAction{Forget: task}
		if one {
			f.Need = &bit
		}
		return nil, &f
	}
	d := verb.CapsDecideAction{Sub: verb.SubApprove, TaskID: task}
	if key == "x" || key == "X" {
		d.Sub = verb.SubReject
	}
	if one {
		d.Caps = &bit
	}
	return &d, nil
}

// inCapsRequestsModal owns every key while the modal is open.
func (a *App) inCapsRequestsModal(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q":
		a.capsRequests.Close()
		return nil
	case "a", "A", "x", "X", "f", "F":
		r := a.capsRequests.Selected()
		if r == nil {
			a.cmdresult.Append(WarnStyle.Render("caps requests: no row selected"))
			return nil
		}
		decide, forget := capsRequestKeyAction(msg.String(), *r)
		switch {
		case forget != nil:
			return tuiVerbs{a}.capsForget(*forget)
		case decide.Sub == verb.SubApprove:
			return tuiVerbs{a}.CapsApprove(*decide)
		default:
			return tuiVerbs{a}.CapsReject(*decide)
		}
	case "s", "S":
		r := a.capsRequests.Selected()
		if r == nil {
			a.cmdresult.Append(WarnStyle.Render("caps requests: no row selected"))
			return nil
		}
		task := hex.EncodeToString(r.TaskId.Id[:])
		bits := r.Bit
		if msg.String() == "s" && r.EntryState == protocol.CapsRequestState_Approved {
			a.cmdresult.Append(WarnStyle.Render("caps requests: " + cli.CapsLabel(bits) + " is already approved"))
			return nil
		}
		if msg.String() == "S" {
			if bits = a.capsRequests.PendingOf(task); bits == 0 {
				a.cmdresult.Append(WarnStyle.Render("caps requests: task " + task[:8] + " has no pending bit"))
				return nil
			}
		}
		var target *protocol.TaskInfo
		rows := a.tasks.Rows()
		for i := range rows {
			if FormatTaskID(rows[i].Id) == task {
				target = &rows[i]
			}
		}
		a.authorityPicker.SetSize(a.width, a.overlayHeight())
		a.authorityPicker.OpenApprove(task, target, bits, rows)
		if a.client != nil {
			return DoActionViews(a.client, "picker")
		}
		return nil
	case "v":
		a.capsRequests.ToggleAll()
		return nil
	case "d":
		if r := a.capsRequests.Selected(); r != nil {
			a.detail.OpenWrapped("Caps request", strings.TrimRight(capsRequestDetail(*r, time.Now()), "\n"))
		}
		return nil
	}
	var cmd tea.Cmd
	a.capsRequests, cmd = a.capsRequests.Update(msg)
	return cmd
}
