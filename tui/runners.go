package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/table"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

type RunnersModel struct {
	table table.Model
	// baseCols is the natural sizing; SetSize re-derives the rendered widths
	// from it so a resize never compounds the previous one (see fitColumns).
	baseCols []table.Column
	// width decides the column SET as well as the widths (see idColumnMinWidth),
	// so the row builder has to ask the same question the columns did.
	width   int
	focused bool
	// rowRunners[i] is the full RunnerInfo for table row i; mirrored alongside
	// the bubbles/table rows so the detail popup can show fields the row
	// truncates (full repo path, full current task id, timestamps).
	rowRunners []protocol.RunnerInfo
	// server is the server's reading of its own machine; when reported it is
	// the table's FIRST row, ahead of rowRunners (see serverRows).
	server cli.HostReading
	// serverRev / serverRevDetail are the server's build (SetServerBuild);
	// serverBuild its value, nil when the listing carried none.
	serverRev, serverRevDetail string
	serverBuild                *protocol.RunnerBuild
	// serverOrder / runnerOrders are each build's place in the history
	// (SetBuildOrders): nil / no entry for a build with none.
	serverOrder  *protocol.BuildOrder
	runnerOrders map[protocol.RunnerID]*protocol.BuildOrder
}

// idColumnMinWidth is the PANEL width at which the runners table can afford the
// identity column. Set from measurement, not arithmetic: fitColumns shrinks
// every column proportionally against a per-column floor of its header width,
// and this table is already over-subscribed (79 natural cells before the ID
// column), so the id got 3 cells at an 80-column terminal — two hex digits and
// an ellipsis, which identifies nothing while taking 5 cells from the columns
// that are most starved at exactly that width. At a 70-cell panel it keeps 6,
// which does distinguish the slots on one host. Below that the table keeps the
// five columns it had, and the full identity is still one `d` away in the
// detail popup.
//
// 72 is where fitColumns first hands the column 6 cells — measured, and pinned
// by TestIDColumnIsWideEnoughToIdentifyWhenShown so a later width change to any
// NEIGHBOURING column cannot quietly push it back under.
const idColumnMinWidth = 72

// keyColumnMinWidth is where the Key column joins: the enrolled key's label,
// or its prefix. It sits before Roots, the flex column, so Roots
// keeps absorbing the slack. Below it the key is in the detail popup.
// 129 since the machine column (hostColumnMinWidth) joined ahead of it: where
// every column gets at least what it had at the old 100 (116 until the column
// grew a temp dir figure, 120 until it grew the CPU usage, 8 cells).
const keyColumnMinWidth = 129

// linkColumnMinWidth is where the Link column joins: how the runner is
// connected (cli.RunnerLinkStr — in / out / dial:<id> / via:<id>). Before
// Roots, like Key, so Roots keeps absorbing the slack. Below it the link is in
// the detail popup.
//
// 159 is where fitColumns first hands the column its 13 cells (129 before the
// machine column joined ahead of it, 147 before it grew the temp dir figure, 151 before the CPU usage) — measured, the widest value being
// dial:<8 hex>. Below that it cut the record id, which then
// could not be typed into `runner dial rm` (seen live at 12). Pinned by
// TestRunnerTableLinkColumnAtItsThreshold. The panel is the terminal's full
// width (one table at a time), so this is a terminal of about 131 cells.
const linkColumnMinWidth = 159

// revColumnMinWidth is where the Rev column joins: the commit the runner
// process was built from (cli.RunnerRevisionStr, 8 hex), the question being
// which slots still need a restart for a landed change. Before Roots, after
// Link. Its widest value is <8 hex>+dirty (14 cells). 175 is where
// fitColumns first hands it 14 while Link keeps its 13 (145 before the
// machine column joined ahead of it, 163 before it grew the temp dir figure, 167 before the CPU usage) — measured, pinned by
// TestRunnerTableRevColumnAtItsThreshold. Below it the full commit is in the
// detail popup.
const revColumnMinWidth = 175

// hostColumnMinWidth is where the machine column joins (cli.HostCellTitle:
// load1/CPUs, the CPUs' average and busiest percent, memory, disk and temp dir
// used percent, cli.HostReading.Cell), after Tasks. Its header is as wide as
// its common value ("1.20/8 23/100% 87% 74% 64%", 26), and fitColumns never cuts a column below its header. It joins
// after ID and ahead of Key, Link and Rev: 92 is where ID first keeps the 6
// cells it has at idColumnMinWidth with this column beside it — measured
// (84 before the column grew the temp dir figure, 86 before the CPU usage), pinned by
// TestRunnerTableHostColumnAtItsThreshold. Below it the reading is in the
// detail popup (d), the server's on its row's.
const hostColumnMinWidth = 92

// runnerColsFor is the column set for a panel of the given width. One function
// so NewRunners, SetSize and the row builder cannot disagree about how many
// cells a row has: bubbles indexes row[i] per COLUMN and panics on a mismatch,
// and the ID column is not last — a stale extra cell would render every
// following value under the wrong header, silently.
func runnerColsFor(width int) []table.Column {
	cols := []table.Column{
		{Title: "Status", Width: 8},
		{Title: "Host", Width: 20},
		{Title: "Tasks", Width: 7},
		{Title: "Agent", Width: 14},
		{Title: "Roots", Width: 30},
	}
	if width >= keyColumnMinWidth {
		cols = append(cols[:4:4], table.Column{Title: "Key", Width: 12}, cols[4])
	}
	if width >= linkColumnMinWidth {
		roots := cols[len(cols)-1]
		cols = append(cols[:len(cols)-1:len(cols)-1], table.Column{Title: "Link", Width: 13}, roots)
	}
	if width >= revColumnMinWidth {
		roots := cols[len(cols)-1]
		cols = append(cols[:len(cols)-1:len(cols)-1], table.Column{Title: "Rev", Width: 14}, roots)
	}
	if width >= hostColumnMinWidth {
		// After Tasks (index 2 before ID joins): what the machine carries
		// beside what the harness put on it.
		rest := append([]table.Column{{Title: cli.HostCellTitle, Width: 28}}, cols[3:]...)
		cols = append(cols[:3:3], rest...)
	}
	if width < idColumnMinWidth {
		return cols
	}
	// Second, right after Status: it is the row's identity, and Host is not a
	// key — two slots on one machine share a hostname by design (the eBPF guest
	// runs exactly that pair), so without it the rows differ only by Agent. It
	// is also the value TaskInfo.assigned_to carries, so it is what joins a
	// task row to the runner running it.
	out := make([]table.Column, 0, len(cols)+1)
	out = append(out, cols[0], table.Column{Title: "ID", Width: 9})
	return append(out, cols[1:]...)
}

// showsID reports whether the current column set includes ID.
func (m *RunnersModel) showsID() bool { return m.width >= idColumnMinWidth }

// showsKey reports whether the current column set includes Key.
func (m *RunnersModel) showsKey() bool { return m.width >= keyColumnMinWidth }

// showsLink reports whether the current column set includes Link.
func (m *RunnersModel) showsLink() bool { return m.width >= linkColumnMinWidth }

// showsRev reports whether the current column set includes Rev.
func (m *RunnersModel) showsRev() bool { return m.width >= revColumnMinWidth }

// showsHost reports whether the current column set includes the machine
// column.
func (m *RunnersModel) showsHost() bool { return m.width >= hostColumnMinWidth }

// serverRows is how many rows precede the runners: 1 when the snapshot carried
// the server's reading, which is then row 0.
func (m *RunnersModel) serverRows() int {
	if m.server.Reported() {
		return 1
	}
	return 0
}

// SetServer sets the server's reading (cli.ServerHostReading); one not
// reported removes the server row.
func (m *RunnersModel) SetServer(h cli.HostReading) {
	m.server = h
	m.rebuild()
}

// SetServerBuild sets the server row's Rev cell (cli.ServerRevisionStr), the
// detail popup's long form (cli.ServerRevisionDetail) and the build the
// runner rows' Rev cells are compared with (nil: none to compare with).
func (m *RunnersModel) SetServerBuild(rev, detail string, b *protocol.RunnerBuild) {
	m.serverRev, m.serverRevDetail, m.serverBuild = rev, detail, b
	m.rebuild()
}

// runnerRevCell is a runner's Rev cell: its build, led by how it stands to
// the server's -- "↓3 " three commits older, "↑2 " two newer, "≠" diverged
// or differing with no known order (the detail popup says which). Nothing
// leads the server's own build or one that cannot be compared. In front, so a
// cut cell keeps it.
func (m *RunnersModel) runnerRevCell(r protocol.RunnerInfo) string {
	rev := cli.RunnerRevisionStr(r, 8)
	rel := m.RunnerBuildRelation(r)
	switch rel.Kind {
	case cli.BuildOlderThanServer:
		return fmt.Sprintf("↓%d %s", rel.Commits, rev)
	case cli.BuildNewerThanServer:
		return fmt.Sprintf("↑%d %s", rel.Commits, rev)
	case cli.BuildDivergedFromServer, cli.BuildDiffersFromServer:
		return "≠" + rev
	}
	return rev
}

// SetBuildOrders sets each build's place in the history (cli.BuildOrders),
// which the Rev cells' direction and the detail popups are read from.
func (m *RunnersModel) SetBuildOrders(server *protocol.BuildOrder, runners map[protocol.RunnerID]*protocol.BuildOrder) {
	m.serverOrder, m.runnerOrders = server, runners
	m.rebuild()
}

// RunnerBuild / ServerBuild are a runner's and the server's build with its
// order, as the last SetServerBuild and SetBuildOrders left them.
func (m *RunnersModel) RunnerBuild(r protocol.RunnerInfo) cli.Build {
	return cli.BuildOfRunner(r, m.runnerOrders[r.Id])
}

func (m *RunnersModel) ServerBuild() cli.Build {
	return cli.Build{Reported: m.serverBuild != nil, B: m.serverBuild, Order: m.serverOrder}
}

// RunnerBuildRelation is r's build against the server's.
func (m *RunnersModel) RunnerBuildRelation(r protocol.RunnerInfo) cli.BuildRelation {
	return m.RunnerBuild(r).Vs(m.ServerBuild())
}

// ServerBuildOrderDetail is the server's place in the history, in the detail
// popup's form (cli.Build.OrderDetail).
func (m *RunnersModel) ServerBuildOrderDetail() string { return m.ServerBuild().OrderDetail() }

// ServerBuildDetail is the server's build in the detail popup's form.
func (m *RunnersModel) ServerBuildDetail() string { return m.serverRevDetail }

// SelectedServer reports whether the cursor is on the server row.
func (m *RunnersModel) SelectedServer() bool {
	return m.serverRows() == 1 && m.table.Cursor() == 0
}

// ServerReading is the server row's reading.
func (m *RunnersModel) ServerReading() cli.HostReading { return m.server }

func NewRunners() RunnersModel {
	cols := runnerColsFor(0)
	t := table.New(table.WithColumns(cols), table.WithFocused(false))
	return RunnersModel{table: t, baseCols: cols}
}

func (m *RunnersModel) Focus() {
	m.focused = true
	m.table.Focus()
}

func (m *RunnersModel) Blur() {
	m.focused = false
	m.table.Blur()
}

func (m *RunnersModel) IsFocused() bool { return m.focused }

// SetSize fits the columns to w. Roots is the flex column: it is the only
// unbounded field here, so it both absorbs slack on a wide terminal and is the
// one worth truncating on a narrow one.
func (m *RunnersModel) SetSize(w, h int) {
	m.table.SetWidth(w)
	m.table.SetHeight(h)
	m.width = w
	m.baseCols = runnerColsFor(w)
	cols := fitColumns(m.baseCols, w, flexColumn(m.baseCols, "Roots"))
	// A width-only change keeps the column SET, and must not disturb the rows:
	// bubbles keeps the scroll offset unexported and SetCursor does not restore
	// it, so rebuilding on every resize leaves the selection highlighted
	// off-screen. Same split, and same reason, as TasksModel.SetSize.
	if len(cols) == len(m.table.Columns()) {
		m.table.SetColumns(cols)
		return
	}
	m.swapColumnsAndRebuild(cols)
}

// swapColumnsAndRebuild swaps columns and rows together. The order is
// load-bearing: bubbles re-renders on each of SetRows and SetColumns and
// indexes row[i] per column, so a moment holding N columns against
// N-1-cell rows panics. Empty first, then the columns, then rebuild.
func (m *RunnersModel) swapColumnsAndRebuild(cols []table.Column) {
	cursor := m.table.Cursor()
	m.table.SetRows(nil)
	m.table.SetColumns(cols)
	m.rebuild()
	if cursor >= 0 && cursor < m.serverRows()+len(m.rowRunners) {
		m.table.SetCursor(cursor)
	}
}

// SetRows updates the runner rows from a snapshot.
// Connected reports whether id is among the runners the last snapshot listed.
func (m *RunnersModel) Connected(id protocol.RunnerID) bool {
	if id.IsZero() {
		return false
	}
	for _, r := range m.rowRunners {
		if r.Id == id {
			return true
		}
	}
	return false
}

// SelectID puts the cursor on the row of the runner whose full hex id is id.
func (m *RunnersModel) SelectID(id string) bool {
	for i, r := range m.rowRunners {
		if r.Id.Hex() == id {
			// MoveDown keeps the row on screen, as in TasksModel.SelectID.
			m.table.SetCursor(0)
			m.table.MoveDown(m.serverRows() + i)
			return true
		}
	}
	return false
}

func (m *RunnersModel) SetRows(rs []protocol.RunnerInfo) {
	m.rowRunners = rs
	m.rebuild()
}

// rebuild is the ONLY place runner cells are produced, so the cell count cannot
// disagree with runnerColsFor's column count.
func (m *RunnersModel) rebuild() {
	rows := make([]table.Row, 0, m.serverRows()+len(m.rowRunners))
	if m.serverRows() == 1 {
		// The server is not a runner: its row carries the machine reading and
		// a dash in every runner-only cell. Host says "(server)" because the
		// snapshot names no server hostname.
		row := table.Row{"server"}
		if m.showsID() {
			row = append(row, "-")
		}
		row = append(row, "(server)", "-")
		if m.showsHost() {
			row = append(row, m.server.Cell())
		}
		row = append(row, "-")
		if m.showsKey() {
			row = append(row, "-")
		}
		if m.showsLink() {
			row = append(row, "-")
		}
		if m.showsRev() {
			row = append(row, m.serverRev)
		}
		row = append(row, "-")
		rows = append(rows, row)
	}
	for _, r := range m.rowRunners {
		row := table.Row{cli.RunnerStatusWord(r.Status)}
		if m.showsID() {
			row = append(row, cli.PrincipalShort(r.Id.Id[:]))
		}
		row = append(row,
			string(r.Hostname),
			runnerTasksCell(r),
		)
		if m.showsHost() {
			row = append(row, cli.RunnerHostReading(r).Cell())
		}
		row = append(row, runnerAgentCell(r))
		if m.showsKey() {
			row = append(row, cli.RunnerKeyStr(r))
		}
		if m.showsLink() {
			row = append(row, cli.RunnerLinkStr(r))
		}
		if m.showsRev() {
			row = append(row, m.runnerRevCell(r))
		}
		row = append(row, runnerRootsCell(r))
		rows = append(rows, row)
	}
	setTableRows(&m.table, rows)
}

// SelectedRunner returns the full RunnerInfo for the focused row, or nil
// when the table is empty / cursor out of range.
func (m *RunnersModel) SelectedRunner() *protocol.RunnerInfo {
	if len(m.rowRunners) == 0 {
		return nil
	}
	idx := m.table.Cursor() - m.serverRows()
	if idx < 0 || idx >= len(m.rowRunners) {
		return nil
	}
	return &m.rowRunners[idx]
}

func (m RunnersModel) Update(msg tea.Msg) (RunnersModel, tea.Cmd) {
	if !m.focused {
		return m, nil
	}
	var cmd tea.Cmd
	m.table, cmd = m.table.Update(msg)
	return m, cmd
}

func (m RunnersModel) View() string {
	return m.table.View()
}

// truncateLeft keeps the right-most part of s within max terminal cells
// (left side gets "…"). Repo paths are most informative on the right (the last
// directory). Measured with go-runewidth, as bubbles' table measures the cell
// it then truncates at the END: under a CJK locale "…" is two cells, and a
// cell one over its column loses the repo name's last character to a second
// "…".
func truncateLeft(s string, max int) string {
	if runewidth.StringWidth(s) <= max {
		return s
	}
	rs := []rune(s)
	w := runewidth.StringWidth("…")
	i := len(rs)
	for i > 0 && w+runewidth.RuneWidth(rs[i-1]) <= max {
		i--
		w += runewidth.RuneWidth(rs[i])
	}
	return "…" + string(rs[i:])
}

// formatTaskID is a small helper used by tests / debug.
func formatTaskID(b []byte) string { return fmt.Sprintf("%x", b) }

// runnerTasksCell renders "active/max" for the Tasks column.
func runnerTasksCell(r protocol.RunnerInfo) string {
	return fmt.Sprintf("%d/%d", r.ActiveTasksLen, r.MaxTasks)
}

// agentDescriptor renders an agent identity (a runner's binary basename, or a
// task's resolved profile name) plus a skill marker, for tables / detail.
// "?" for an unknown binary. Injection is cross-tool — CLAUDE.md/AGENTS.md/
// GEMINI.md pointers plus the skill under both .claude/skills/ and
// .agents/skills/ — so "+skills" means a skill-aware peer whatever the agent
// is. The claude-only piece is the auto-inbox hook in .claude/settings.json,
// which this marker does NOT report.
func agentDescriptor(bin string, injected bool) string {
	if bin == "" {
		bin = "?"
	}
	if injected {
		return bin + "+skills"
	}
	return bin
}

// taskAgentCell renders a TASK's agent identity — its resolved profile plus the
// "+skills" marker read off the task itself. Returns "" when the task carries
// no profile (legacy WAL rows), leaving the placeholder to the caller: the
// table falls back to its runner and then to "-", the authority picker leaves
// the slot blank. Shared so the table and the picker cannot drift into showing
// the same task differently — which is how the marker got lost in the first
// place, by one renderer building the string by hand.
func taskAgentCell(t protocol.TaskInfo) string {
	if len(t.AgentProfile) == 0 {
		return ""
	}
	return agentDescriptor(string(t.AgentProfile), t.SkillsInjected())
}

// runnerAgentCell renders the Agent column for a runner row.
func runnerAgentCell(r protocol.RunnerInfo) string {
	return agentProfilesDescriptor(r.AgentProfiles, string(r.AgentBin))
}

// agentProfilesDescriptor renders a runner's agent identity, extended to the
// full profile set (§6 of the multi-agent-profile design): a multi-profile
// runner shows "claude,codex" instead of just its process-level AgentBin; a
// legacy runner that never advertised AgentProfiles shows its bin. No
// +skills: whether a task gets the skills is its root's setting, marked on
// each root (cli.RunnerRootLabels).
func agentProfilesDescriptor(profiles []protocol.AgentProfileName, bin string) string {
	if len(profiles) == 0 {
		return agentDescriptor(bin, false)
	}
	names := make([]string, len(profiles))
	for i, p := range profiles {
		names[i] = string(p.Name)
	}
	return strings.Join(names, ",")
}

// runnerRootsCell renders the first AllowedRoot path (truncated) for the table.
// When multiple roots exist, the count is appended so the user knows to check detail.
func runnerRootsCell(r protocol.RunnerInfo) string {
	return runnerRefusedRoutes(r) + runnerRootsText(r)
}

// runnerRefusedRoutes marks a runner whose file_and_forward_routes refuses a
// route, ahead of its roots: there a file transfer or port forward can fail
// for that alone. The table has no room for a column of its own; the detail
// popup (d) and ls carry the value on every runner, "any" included.
func runnerRefusedRoutes(r protocol.RunnerInfo) string {
	if p, known := r.DataRoutes(); known && p != protocol.DataRoutesAny {
		return "[" + p.String() + "] "
	}
	return ""
}

func runnerRootsText(r protocol.RunnerInfo) string {
	if len(r.AllowedRoots) == 0 {
		return "(any)"
	}
	// The path is truncated, never its mark (cli.RootLabel).
	labels := cli.RunnerRootLabels(r)
	path := string(r.AllowedRoots[0].Path)
	first := truncateLeft(path, 24) + strings.TrimPrefix(labels[0], path)
	// "!": the last reread of the roots or the agents file failed; the detail
	// (d) says which and why.
	if r.RootsFileErrorPresent() || r.AgentsFileErrorPresent() {
		first = "! " + first
	}
	if len(r.AllowedRoots) > 1 {
		return fmt.Sprintf("%s (+%d)", first, len(r.AllowedRoots)-1)
	}
	return first
}
