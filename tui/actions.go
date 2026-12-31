package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// dispatchMainKey runs the mainKeyBindings row that names msg, when that row
// applies to the focused pane. It reports false when no row claims the key, or
// the row's handler declines it, and the key then goes on to the pane.
//
// A row's Scope IS the guard: the key fires only in a pane its bits name.
// Pressed elsewhere it is not consumed — except that a row with an OutsideHint
// says why it did nothing, unless the focus is the command line, which types
// the letter.
func (a *App) dispatchMainKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	key := msg.String()
	scope := scopeForFocus(a.focus)
	// The row for this key whose scope holds the focused pane runs. A letter
	// may have one row per table (x deletes a schedule and revokes a
	// credential), so a row whose scope misses is not the answer yet: only
	// when no row matches is the first one's OutsideHint said.
	var outside *keyBinding
	for i := range mainKeyBindings {
		b := &mainKeyBindings[i]
		if b.Do == nil || !slices.Contains(b.Keys, key) {
			continue
		}
		if b.Scope&scope == 0 {
			if outside == nil {
				outside = b
			}
			continue
		}
		return b.Do(a, msg)
	}
	if outside != nil && outside.OutsideHint != "" && a.focus != focusCmdline {
		a.cmdresult.Append(WarnStyle.Render(outside.OutsideHint))
		return nil, true
	}
	return nil, false
}

// `s` opens the one-shot popup (a detached `session new --oneshot`, A3)
// when not in cmdline focus / filter edit.
func (a *App) onSubmit(msg tea.KeyMsg) (tea.Cmd, bool) {
	a.popup.SetRepoChoices(uniqueRepoPaths(a.runnersSnapshot), a.defaultRepo)
	a.popup.SetHostChoices(uniqueHostnames(a.runnersSnapshot))
	a.popup.SetAgentChoices(uniqueAgentProfiles(a.runnersSnapshot))
	a.popup.Open()
	return nil, true
}

// `C` (capital) opens the live connections view. It fetches the
// initial snapshot via ConnListWith (long-lived client, no new dial)
// and subscribes to conns.status for live updates. Esc closes.
func (a *App) onConns(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("conns: not connected"))
		return nil, true
	}
	a.connsModal.Open()
	a.connsModal.SetSize(a.width, a.overlayHeight())
	return DoConnSnapshot(a.client), true
}

// `f` opens the full-screen port-forward list: every forward visible to
// this operator on the server (DoListForwards / ForwardsSnapshotMsg),
// not just ones this TUI process started. Esc closes; `x` (then y/n)
// kills the selected row (inForwardsModal). The tasks pane's P/B keys
// remain a shortcut for stopping
// this TUI's own forwards, now routed through the same DoKillForward
// RPC. false: this is the modal-refresh path, not `forward ls` — no
// text dump into cmdresult (see ForwardsSnapshotMsg).
func (a *App) onForwards(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("forwards: not connected"))
		return nil, true
	}
	a.forwardsModal.SetSize(a.width, a.overlayHeight())
	a.tap.SetSize(a.width, a.overlayHeight())
	a.forwardsModal.Open()
	return DoListForwards(a.client, false, cli.ForwardListQuery{}), true
}

// `e` opens the full-screen running-exec list: every exec visible to
// this operator on the server, not just ones this TUI started. Esc
// closes; `x` (then y/n) kills the selected row through the same
// DoExecRunKill the cmdline verb uses. The task pane's Obs cell says
// HOW MANY are running; this is the one surface that says WHICH.
// false: the modal-refresh path, not `exec ls` — no text dump.
func (a *App) onExecs(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("execs: not connected"))
		return nil, true
	}
	a.execsModal.SetSize(a.width, a.overlayHeight())
	a.execsModal.Open()
	return DoExecRunList(a.client, "", false), true
}

// `M` opens the Actions screen: the server's actions, with define / edit /
// delete. The list is fetched on opening and after every change.
func (a *App) onActions(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("actions: not connected"))
		return nil, true
	}
	a.actionsModal.SetSize(a.width, a.overlayHeight())
	a.actionsModal.Open()
	return DoActionViews(a.client, "modal"), true
}

// `K` opens the Runner keys screen.
func (a *App) onRunnerKeys(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("runner keys: not connected"))
		return nil, true
	}
	a.runnerKeysModal.SetSize(a.width, a.overlayHeight())
	a.runnerKeysModal.Open(a.tasks.Rows(), a.runners.rowRunners)
	return DoRunnerKeyViews(a.client), true
}

// `x` on the runners table asks to kick the selected runner.
func (a *App) onRunnerKick(msg tea.KeyMsg) (tea.Cmd, bool) {
	r := a.runners.SelectedRunner()
	if r == nil {
		a.cmdresult.Append(WarnStyle.Render("no runner selected"))
		return nil, true
	}
	a.askKick(*r)
	return nil, true
}

// `D` on the runners table drains the selected runner, or undrains one that is
// draining (runner drain). No question first: the same key takes it back.
func (a *App) onRunnerDrain(msg tea.KeyMsg) (tea.Cmd, bool) {
	r := a.runners.SelectedRunner()
	if r == nil {
		a.cmdresult.Append(WarnStyle.Render("no runner selected"))
		return nil, true
	}
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render("runner drain: not connected to server"))
		return nil, true
	}
	return runnerDrainCmd(a.client, r.Id.Hex(), r.Status == protocol.RunnerStatus_Draining), true
}

// `u` on the runners table updates the selected runner's machine (runner
// update), after one question that lists the tasks that end.
func (a *App) onRunnerMaint(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.runners.SelectedServer() {
		return a.startMaint(true, nil, a.runners.rowRunners), true
	}
	r := a.runners.SelectedRunner()
	if r == nil {
		a.cmdresult.Append(WarnStyle.Render("no runner selected"))
		return nil, true
	}
	return a.startMaint(false, r, a.runners.rowRunners), true
}

// `l` on the runners table opens the selected runner's process log.
func (a *App) onRunnerLog(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("runner log: not connected"))
		return nil, true
	}
	r := a.runners.SelectedRunner()
	if r == nil {
		a.cmdresult.Append(WarnStyle.Render("no runner selected"))
		return nil, true
	}
	idHex := fmt.Sprintf("%x", r.Id.Id[:])
	opts := cli.HostLogOpts{}
	a.hostLogModal.SetSize(a.width, a.overlayHeight())
	a.hostLogModal.OpenLoading("runner "+idHex[:8], idHex, opts)
	return DoHostLogRunner(a.client, idHex, opts), true
}

// `!` on the tasks table runs an action against the selected task.
func (a *App) onRunAction(msg tea.KeyMsg) (tea.Cmd, bool) {
	id := a.tasks.SelectedID()
	if id == "" {
		a.cmdresult.Append(WarnStyle.Render("no task selected"))
		return nil, true
	}
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("action: not connected"))
		return nil, true
	}
	a.actionRunForm.SetSize(a.width, a.overlayHeight())
	a.actionRunForm.OpenFor(id)
	return DoActionViews(a.client, "run"), true
}

// `I` opens the armed await-idle watcher list.
func (a *App) onIdleWatchers(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("watchers: not connected"))
		return nil, true
	}
	a.idleWatchersModal.SetSize(a.width, a.overlayHeight())
	a.idleWatchersModal.Open()
	return DoIdleWatcherList(a.client, "", false, nil), true
}

// `i` opens the caps audit over every listed task and the readable
// schedules' stored grants.
func (a *App) onCapsAudit(msg tea.KeyMsg) (tea.Cmd, bool) {
	cmd := a.openCapsAudit(false, false, 0)
	// The open audit widens the snapshot to the whole history
	// (snapshotFinished); fetch it now rather than at the next event.
	return tea.Batch(cmd, a.refreshSnapshot()), true
}

// `@` puts the selected task in the middle of the influence screen.
func (a *App) onInfluence(msg tea.KeyMsg) (tea.Cmd, bool) {
	t := a.tasks.SelectedTask()
	if t == nil {
		return nil, true
	}
	return a.openInfluence(FormatTaskID(t.Id), 0), true
}

// openInfluence opens the screen over the listing held now, and fetches the
// whole history (snapshotFinished) for the finished tasks on either side.
func (a *App) openInfluence(id string, focus protocol.Capability) tea.Cmd {
	a.influence.SetSize(a.width, a.overlayHeight())
	a.influence.Open(a.auditTasks(), id, focus, listingComplete())
	return a.refreshSnapshot()
}

// listingComplete reports whether this TUI's listing is everything: an agent's
// or a credential's holds only what it may see.
func listingComplete() bool {
	kind, _ := connauth.EffectiveCaller()
	return !kind.ActsAsTask()
}

// onFinishedAll is H: every finished task in the list, or the newest
// verb.FinishedDefault again. Fetched at once, since the server holds the rows.
// replayFor is what an attach from this TUI asks the server to replay: limit
// is the call site's own cap (0 for a full terminal, cli.GridPaneReplayLimit
// for a pane), overridden by the low-bandwidth setting.
func (a *App) replayFor(limit uint32) cli.Replay {
	return cli.ReplayFor(a.lowBandwidthNow(), limit)
}

// lowBandwidthNow reports the setting; the hosted ssh gateway calls it at each
// attach (sshgw.Options.LowBandwidth).
func (a *App) lowBandwidthNow() bool { return a.lowBandwidth != nil && a.lowBandwidth.Load() }

// `h` toggles low-bandwidth mode. It changes the NEXT attach: sessions and
// grid panes already streaming keep what they asked for.
func (a *App) onLowBandwidth(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.lowBandwidth == nil {
		a.lowBandwidth = new(atomic.Bool)
	}
	on := !a.lowBandwidth.Load()
	a.lowBandwidth.Store(on)
	if on {
		a.cmdresult.Append("low-bandwidth: on — attaches send the current screen without the scrollback")
	} else {
		a.cmdresult.Append("low-bandwidth: off — attaches replay the scrollback")
	}
	return nil, true
}

func (a *App) onFinishedAll(msg tea.KeyMsg) (tea.Cmd, bool) {
	a.allFinished = !a.allFinished
	if a.allFinished {
		a.cmdresult.Append("tasks: every finished task")
	} else {
		a.cmdresult.Append(fmt.Sprintf("tasks: the newest %d finished tasks", verb.FinishedDefault))
	}
	return a.refreshSnapshot(), true
}

// openCapsAudit opens the audit over the listing and asks for the schedules'
// details, whose stored grants are holders too; until they arrive the modal
// says it is waiting for them.
func (a *App) openCapsAudit(includeEnded, includeEmpty bool, focus protocol.Capability) tea.Cmd {
	a.capsAuditModal.SetSize(a.width, a.overlayHeight())
	a.capsAuditModal.Open(a.auditTasks(), includeEnded, includeEmpty, focus)
	return a.requestAuditSchedules()
}

// DoAuditSchedules fetches the caps audit's schedule details as a command of
// its own, with its own budget, as DoScheduleList does.
func DoAuditSchedules(fetch func(context.Context) ([]protocol.ScheduleDetail, error)) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		d, err := fetch(ctx)
		return AuditSchedulesMsg{Details: d, Err: err}
	}
}

// requestAuditSchedules re-reads the schedules' details while the caps audit
// is open (on opening and with each snapshot, as the WebUI's audit re-reads
// with each snapshot), one fetch at a time: one asked for while another is
// out runs when that one lands. nil when the audit is closed or there is no
// client.
func (a *App) requestAuditSchedules() tea.Cmd {
	if !a.capsAuditModal.IsOpen() {
		return nil
	}
	fetch := a.auditSched
	if fetch == nil {
		if a.client == nil {
			return nil
		}
		fetch = a.client.AuditSchedules
	}
	if a.auditSchedInFlight {
		a.auditSchedPending = true
		return nil
	}
	a.auditSchedInFlight = true
	return DoAuditSchedules(fetch)
}

func (a *App) onAuditSchedules(msg AuditSchedulesMsg) tea.Cmd {
	a.auditSchedInFlight = false
	if a.capsAuditModal.IsOpen() {
		a.capsAuditModal.SetSchedules(msg.Details, msg.Err)
	}
	if a.auditSchedPending {
		a.auditSchedPending = false
		return a.requestAuditSchedules()
	}
	return nil
}

// setTreeMode switches the task table's order. Same geometry the layout pass
// uses; the column set changed, so the widths are refitted before the rows are
// rebuilt.
func (a *App) setTreeMode(on bool) {
	a.tasks.SetTree(on)
	a.layout()
}

// jumpToTask is the caps audit's enter on a holder: show that task in the
// creator tree, where it can be recognised by its place, and focus it there so
// `a` re-grants it.
func (a *App) jumpToTask(id string) {
	a.capsAuditModal.Close()
	// A mark still showing keeps its holders pinned: its header claims every
	// holder is marked, so none may drop out of the table under it.
	ids := []string{id}
	if c := a.tasks.mark; c != 0 {
		ids = append(ids, a.holdersOf(c)...)
	}
	a.auditPins = a.withCreatorChains(ids)
	a.tasks.SetParentsOnly(false)
	if !a.tasks.TreeMode() {
		a.setTreeMode(true)
	}
	a.refreshTasksTable()
	a.tasks.SelectID(id)
	a.setFocus(focusTasks)
}

// markBit is the caps audit's t: mark every holder of c in the creator tree,
// ended ones included — a resume brings their recorded caps back.
func (a *App) markBit(c protocol.Capability) {
	a.capsAuditModal.Close()
	a.auditPins = a.withCreatorChains(a.holdersOf(c))
	// The mark's header claims every holder, a childless root included.
	a.tasks.SetParentsOnly(false)
	if !a.tasks.TreeMode() {
		a.setTreeMode(true)
	}
	a.tasks.SetMark(c)
	a.refreshTasksTable()
	a.setFocus(focusTasks)
}

// holdersOf is every listed task holding c, ended ones included.
func (a *App) holdersOf(c protocol.Capability) []string {
	var ids []string
	for id, t := range a.tasksByID {
		if t.Capabilities&c == c {
			ids = append(ids, id)
		}
	}
	return ids
}

// withCreatorChains is ids plus every creator above each, up to a root, a
// creator no longer listed, or one already seen. These are the rows the table
// keeps past its 100-row cut, so a pinned task sits under its real creator
// rather than as an orphan.
func (a *App) withCreatorChains(ids []string) map[string]bool {
	pins := map[string]bool{}
	for _, id := range ids {
		for !pins[id] {
			t, ok := a.tasksByID[id]
			if !ok {
				break
			}
			pins[id] = true
			if t.CreatorTaskId == (protocol.TaskID{}) {
				break
			}
			id = FormatTaskID(t.CreatorTaskId)
		}
	}
	return pins
}

// auditTasks is the whole listing, not the task table's 100 newest rows: a
// long-lived task still holding spawn is the oldest one, which is the case the
// audit exists for.
func (a *App) auditTasks() []protocol.TaskInfo {
	all := make([]protocol.TaskInfo, 0, len(a.tasksByID))
	now := time.Now()
	for id, t := range a.tasksByID {
		all = append(all, a.agedTask(id, t, now))
	}
	return all
}

// `g` opens the live session viewer grid: a full-screen overlay
// tiling read-only PaneStreamers for the live interactive sessions,
// replacing the task-list view (task-list model state is preserved
// and restored on Esc/q — this is a full-screen takeover, not a
// split). Reuses the long-lived client (no fresh dial) and never
// sends a PTY size (the grid has no size authority).
func (a *App) onGrid(msg tea.KeyMsg) (tea.Cmd, bool) {
	return a.openGrid(cli.GridAll, "", nil), true
}

// `z` / `Z` open the same grid narrowed to the SELECTED task's subtree —
// itself plus every task it spawned (z), or only what it spawned (Z),
// for when that one session is already on screen in another terminal
// and its workers are what is missing. Both narrow through cli.GridSet,
// the same call behind the `grid` verb and the WebUI's button, so no
// two surfaces can disagree about who is whose child.
func (a *App) onGridSubtree(msg tea.KeyMsg) (tea.Cmd, bool) {
	mode := cli.GridSubtree
	if msg.String() == mainKeys.GridDescendants {
		mode = cli.GridDescendants
	}
	anchor := a.tasks.SelectedID()
	if anchor == "" {
		a.cmdresult.Append(WarnStyle.Render("grid: no task selected"))
		return nil, true
	}
	return a.openGrid(mode, anchor, nil), true
}

// `O` (capital) opens the agentboard topics view. Fetches the topic
// list on open via DoBoardTopics (long-lived client, no new dial).
// Enter drills into a topic; Esc closes or returns to the topic list.
func (a *App) onBoard(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("board: not connected"))
		return nil, true
	}
	a.boardModal.Open()
	a.boardModal.SetSize(a.width, a.overlayHeight())
	return DoBoardTopics(a.client), true
}

// `T` flips the task table between flat order and creator-tree order.
// Purely local: the rows are already in hand, so it re-renders from the
// last snapshot instead of waiting for the next poll — a toggle that
// visibly does nothing for five seconds reads as broken.
func (a *App) onTree(msg tea.KeyMsg) (tea.Cmd, bool) {
	// The toggle also ends what the caps audit set up in the tree.
	a.auditPins = nil
	a.tasks.SetMark(0)
	// The cursor follows the task, not its row number: the reorder moves every
	// row, and T on a selected task is how it is found in the tree.
	sel := a.tasks.SelectedID()
	on := !a.tasks.TreeMode()
	a.setTreeMode(on)
	a.refreshTasksTable()
	a.tasks.SelectID(sel)
	mode := "flat"
	if on {
		mode = "creator tree"
	}
	a.cmdresult.Append("tasks: " + mode + " order")
	return nil, true
}

// onParents is `^`: the task table narrowed to the parents, or every task
// again. Applied from the last snapshot like T.
func (a *App) onParents(msg tea.KeyMsg) (tea.Cmd, bool) {
	sel := a.tasks.SelectedID()
	a.tasks.SetParentsOnly(!a.tasks.ParentsOnly())
	a.refreshTasksTable()
	a.tasks.SelectID(sel)
	if a.tasks.ParentsOnly() {
		a.cmdresult.Append("tasks: parents only")
	} else {
		a.cmdresult.Append("tasks: every task")
	}
	return nil, true
}

// selectTask puts the cursor on a task another view pointed at, dropping the
// parents filter when that is what hides it.
func (a *App) selectTask(id string) {
	on, _ := a.tasks.UserFilter()
	if a.tasks.SelectID(id) || (!on && !a.tasks.ParentsOnly()) {
		return
	}
	a.tasks.SetUserFilter(false, protocol.TaskID{}, "")
	a.tasks.SetParentsOnly(false)
	a.refreshTasksTable()
	a.tasks.SelectID(id)
}

// onOrder is `o`: the next flat order (cli.TaskOrders' cycle), applied from
// the last snapshot like T. The tree is its own order, so there it only says
// so.
func (a *App) onOrder(msg tea.KeyMsg) (tea.Cmd, bool) {
	if a.tasks.TreeMode() {
		a.cmdresult.Append("order: not with the tree view (" + mainKeys.Tree + ")")
		return nil, true
	}
	sel := a.tasks.SelectedID()
	o := a.tasks.SetOrder(a.tasks.Order().Next())
	a.refreshTasksTable()
	a.tasks.SelectID(sel)
	a.cmdresult.Append("order: " + string(o))
	return nil, true
}

// `S` (capital) opens a new detachable interactive PTY session in the
// default repo (equivalent to `harness-cli session new`).
func (a *App) onSession(msg tea.KeyMsg) (tea.Cmd, bool) {
	repo, auth := a.defaultRepo, a.authority()
	return withRetry(DoOpenDetachableSession(a.client, repo, cli.SelectorOpts{}, nil, "", auth, false, false, false, "", cli.RunModeFlags{}, false),
		func(c *cli.Client, sel cli.SelectorOpts, agent string) tea.Cmd {
			return DoOpenDetachableSession(c, repo, sel, nil, "", auth, false, false, false, agent, cli.RunModeFlags{}, false)
		}), true
}

// `G` opens the read-only git view for the selected task: its commit
// list, its uncommitted diff, and a baseline the operator can move.
// Unlike the file picker this does NOT require a live worktree — a
// finished task still answers through its retained harness/<id>
// branch (server/git_query.go). Pressed outside the tasks pane, the
// row's OutsideHint says so.
func (a *App) onGit(msg tea.KeyMsg) (tea.Cmd, bool) {
	taskID := a.tasks.SelectedID()
	if taskID == "" {
		a.cmdresult.Append(WarnStyle.Render("git: no task selected"))
		return nil, true
	}
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("git: not connected"))
		return nil, true
	}
	a.gitModal.Open(taskID)
	a.gitModal.SetSize(a.width, a.overlayHeight())
	a.gitStatusToContent = false
	return a.gitReload(taskID, nil), true
}

// `F` opens the file picker for the selected task. No-op when no task is
// selected or its worktree is gone (the cmdresult line explains); pressed
// outside the tasks pane, the row's OutsideHint says so.
func (a *App) onFilePicker(msg tea.KeyMsg) (tea.Cmd, bool) {
	taskID := a.tasks.SelectedID()
	if taskID == "" {
		a.cmdresult.Append(WarnStyle.Render("file picker: no task selected"))
		return nil, true
	}
	// Only a Running or Detached task has a worktree the runner can
	// reach; the server answers NoSuchTask for anything else
	// (server/file_transfer.go). Say so here rather than opening a
	// picker whose first listing fails.
	if t := a.tasks.SelectedTask(); t != nil && !taskSessionAlive(t.Status) {
		a.cmdresult.Append(WarnStyle.Render(
			"file picker: task is " + taskStatusStr(t.Status) + " — only Running or Detached tasks have a worktree"))
		return nil, true
	}
	cmd := a.filepicker.OpenFor(a.client, taskID, a.widgetFileRoute(taskID))
	a.filepicker.SetSize(a.width, a.overlayHeight())
	return cmd, true
}

// `w` / `W` open the watch picker on the selected task: what to wake on —
// output quiet, the hooks' lifecycle, the program's status, any of them, or the
// task's next progress line. `w` lands the fire here as a result line, `W`
// routes it through the operator-notification egress (notify feed +
// --notify-hook, e.g. the phone) — for when you are about to walk away.
func (a *App) onAwaitIdle(msg tea.KeyMsg) (tea.Cmd, bool) {
	t := a.tasks.SelectedTask()
	if t == nil {
		a.cmdresult.Append(WarnStyle.Render("watch: no task selected"))
		return nil, true
	}
	sink := protocol.AwaitSink_Reply
	if msg.String() == mainKeys.AwaitIdleNotify {
		sink = protocol.AwaitSink_Notify
	}
	a.watchPicker.Open(a.tasks.SelectedID(), sink, watchChoices(watchLive(t)), a.lastWatch)
	// The await-progress baseline is the row as drawn when the picker opened:
	// a line written since then fires at once.
	a.watchPicker.progressAt = t.ProgressAt
	return nil, true
}

// armWatch arms what the watch picker chose.
func (a *App) armWatch(taskID string, sink protocol.AwaitSink, c watchChoice, progressAt uint64) tea.Cmd {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("watch: not connected"))
		return nil
	}
	short := shortTaskID(taskID)
	if c.progress {
		if sink == protocol.AwaitSink_Reply {
			a.cmdresult.Append(fmt.Sprintf("await-progress %s: watching (result lands here on the next progress line)…", short))
		}
		return DoAwaitProgress(a.appCtx, a.client, taskID, progressAt, sink, "")
	}
	if sink == protocol.AwaitSink_Reply {
		a.cmdresult.Append(fmt.Sprintf("await-idle %s: watching for %s (result lands here when it fires)…", short, c.key))
	}
	return DoAwaitIdle(a.appCtx, a.client, taskID, 0, sink, "", c.signal)
}

// `X` empties the selected task's progress line — for a stale line its task
// will not replace. The server checks cancel and its scope; a refusal lands
// as a result line.
func (a *App) onProgressClear(msg tea.KeyMsg) (tea.Cmd, bool) {
	taskID := a.tasks.SelectedID()
	if taskID == "" {
		a.cmdresult.Append(WarnStyle.Render("clear progress: no task selected"))
		return nil, true
	}
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("clear progress: not connected"))
		return nil, true
	}
	return DoProgressClear(a.client, taskID), true
}

// `d` opens the detail popup for the focused row (runners, tasks or schedules).
func (a *App) onDetail(msg tea.KeyMsg) (tea.Cmd, bool) {
	switch a.focus {
	case focusRunners:
		if a.runners.SelectedServer() {
			a.detail.Open("Server machine", formatServerHostDetail(a.runners.ServerReading(), a.runners.ServerBuildDetail(), a.runners.ServerBuildOrderDetail(), a.serverMaint))
		} else if r := a.runners.SelectedRunner(); r != nil {
			a.detail.OpenRunner(r.Id.Hex(), formatRunnerDetailVs(*r, a.runners.RunnerBuild(*r), a.runners.RunnerBuildRelation(*r), a.userNames()))
		} else {
			a.cmdresult.Append(WarnStyle.Render("no runner selected"))
		}
		return nil, true
	case focusTasks:
		if t := a.tasks.SelectedTask(); t != nil {
			a.detail.Open("Task detail", formatTaskDetail(*t, runnerIndex(a.runnersSnapshot), a.levelOf(t.Id), a.userNames()))
			// The task's PTY records arrive after the popup opens (A-D28).
			id := a.tasks.SelectedID()
			// The agents' transcripts are read from the task's runner (pillar B),
			// which runs each agent's own lister — opencode's for up to a minute
			// — so they are listed only when asked, with s in the popup.
			a.detail.WatchTranscripts(id, transcriptsOnS)
			if a.client == nil {
				a.detail.WatchLastMessage("\nlast message:  (not connected)")
				a.detail.WatchTiming("\ntime spent:    (not connected)")
				a.detail.WatchUsage("\ntokens:        (not connected)")
				a.detail.WatchRecords(id, "records:       (not connected)")
				return nil, true
			}
			// The task's last assistant text, read once now and again on s
			// (issue b3f4bca4): one request, not a poll.
			a.detail.WatchLastMessage("\nlast message:  loading…")
			a.detail.WatchTiming("\ntime spent:    loading…")
			a.detail.WatchUsage("\ntokens:        loading…")
			a.detail.WatchRecords(id, "records:       loading…")
			return tea.Batch(DoRecordList(a.client, id), DoTranscriptLastMessage(a.client, id), DoTranscriptTiming(a.client, id), DoTranscriptUsage(a.client, id)), true
		}
		a.cmdresult.Append(WarnStyle.Render("no task selected"))
		return nil, true
	case focusSchedules:
		return a.onScheduleDetail()
	case focusCredentials:
		return a.onCredentialDetail()
	}
	return nil, false
}

// transcriptsOnS is the d popup's transcripts line until s asks for them.
const transcriptsOnS = "transcripts:   " + "s: list (read from the task's runner)"

// listTranscripts is s in a task's d popup: it asks the task's runner for the
// agents' sessions (pillar B) and the last assistant text again; s again
// asks again.
func (a *App) listTranscripts() tea.Cmd {
	id := a.detail.TranscriptsFor()
	if a.client == nil {
		a.detail.WatchTranscripts(id, "transcripts:   (not connected)")
		return nil
	}
	a.detail.WatchTranscripts(id, "transcripts:   loading…")
	a.detail.WatchLastMessage("\nlast message:  loading…")
	a.detail.WatchTiming("\ntime spent:    loading…")
	a.detail.WatchUsage("\ntokens:        loading…")
	return tea.Batch(DoTranscriptList(a.client, id), DoTranscriptLastMessage(a.client, id), DoTranscriptTiming(a.client, id), DoTranscriptUsage(a.client, id))
}

// `c` cancels the selected task when tasks panel is focused.
func (a *App) onCancel(msg tea.KeyMsg) (tea.Cmd, bool) {
	id := a.tasks.SelectedID()
	if id == "" {
		a.cmdresult.Append(WarnStyle.Render("no task selected"))
		return nil, true
	}
	return DoCancel(a.client, id, id), true
}

// `a` re-grants the selected task's authority: it opens the authority
// picker prefilled from the task's stored caps/scope. Opening needs
// no client; applying goes through the picker's Enter handler.
// Unconditionally available — a TUI connection is an operator
// connection by construction (spec §7). The typed
// `caps set <id> --caps/--scope` cmdline form remains for scripting.
func (a *App) onReGrant(msg tea.KeyMsg) (tea.Cmd, bool) {
	t := a.tasks.SelectedTask()
	if t == nil {
		a.cmdresult.Append(WarnStyle.Render("no task selected"))
		return nil, true
	}
	a.authorityPicker.SetSize(a.width, a.overlayHeight())
	a.authorityPicker.OpenRegrant(*t, a.tasks.Rows())
	if a.client != nil {
		return DoActionViews(a.client, "picker"), true
	}
	return nil, true
}

// `A` opens the same picker as a parent chooser: re-point the selected
// task's parent link (root / swap / another task). The server bounds a task
// caller to its own subtree; applying goes through the picker's
// Enter handler.
func (a *App) onSetParent(msg tea.KeyMsg) (tea.Cmd, bool) {
	t := a.tasks.SelectedTask()
	if t == nil {
		a.cmdresult.Append(WarnStyle.Render("no task selected"))
		return nil, true
	}
	a.authorityPicker.SetSize(a.width, a.overlayHeight())
	a.authorityPicker.OpenParent(*t, a.tasks.Rows())
	return nil, true
}

// openChat opens the event-stream kind's conversation view on taskID: the one
// way the TUI follows and drives that kind, whether reached by r or by
// `session stream attach` on the command line.
func (a *App) openChat(taskID string, r cli.Replay) tea.Cmd {
	a.chat.Open(a.appCtx, a.client, a.program, taskID, r)
	a.chat.SetSize(a.width, a.overlayHeight())
	return chatTickCmd()
}

// `r` / `R` re-enter the selected session: reattach a live Detached
// session, or resume a finished task into a new detachable session.
// r resumes with --continue (keep claude's memory); R resumes fresh.
// `u` / `U` are the same resume variants but intentionally skip the
// assigned-runner preference so ambiguous runner selection can be
// reopened even when the previous runner is still available.
func (a *App) onResume(msg tea.KeyMsg) (tea.Cmd, bool) {
	t := a.tasks.SelectedTask()
	unpinnedResume := msg.String() == mainKeys.ResumeAnyContinue || msg.String() == mainKeys.ResumeAnyFresh
	act := resumeReattachAction(t, msg.String() == mainKeys.ResumeAssignedContinue || msg.String() == mainKeys.ResumeAnyContinue)
	switch act.Kind {
	case actionReattach:
		if unpinnedResume {
			a.cmdresult.Append(WarnStyle.Render("u/U: pick a finished task to resume without assigned runner"))
			return nil, true
		}
		return DoAttachSession(a.client, a.tasks.SelectedID(), protocol.AttachMode_Control, a.replayFor(0), false), true
	case actionChat:
		// The event-stream kind's take-over-equivalent. Pinning is
		// meaningless here: the task is already RUNNING on a runner and
		// this attaches to it, so u/U (whose whole point is to leave the
		// runner unpinned for a fresh spawn) has nothing to offer.
		if unpinnedResume {
			a.cmdresult.Append(WarnStyle.Render("u/U: pick a finished task to resume without assigned runner"))
			return nil, true
		}
		return a.openChat(a.tasks.SelectedID(), a.replayFor(0)), true
	case actionResume:
		// A background task resumes in background, and the server reuses
		// nothing of its last run (A-D7): open the form prefilled from it
		// rather than send a request that would be refused prompt_required.
		if t != nil && t.RunMode == protocol.RunMode_Background {
			// r/R pin to where the task last ran, as below — but only while
			// that runner is connected: a background open is never refused
			// for no runner, so a dead pin would queue it forever.
			var pin protocol.RunnerID
			if !unpinnedResume && a.runners.Connected(t.AssignedTo) {
				pin = t.AssignedTo
			}
			a.bgform.OpenResume(*t, a.tasks.SelectedID(), act.ResumeConversation, pin)
			return nil, true
		}
		// repo is irrelevant on resume — the server reuses the task's
		// RepoPath and worktree branch. Prefer the runner the task last
		// ran on (t.AssignedTo) so resume stays one keypress even when
		// another runner ties on this repo's roots score. u/U deliberately
		// use Any instead, which can reopen the ambiguous runner picker.
		c, id, auth, conv := a.client, a.tasks.SelectedID(), a.authority(), act.ResumeConversation
		if resumeKind(t) == protocol.TaskKind_Stream {
			retry := func(c *cli.Client, sel cli.SelectorOpts, agent string) tea.Cmd {
				return resumeStream(c, sel, resumeArgs(t, agent), id, auth, conv, agent)
			}
			// The pin and the profile as for a terminal, below.
			sel, agent := resumeSelectorOpts(t.AssignedTo), string(t.AgentProfile)
			if unpinnedResume {
				sel, agent = cli.SelectorOpts{}, ""
			}
			return withRetry(retry(c, sel, agent), retry), true
		}
		retry := func(c *cli.Client, sel cli.SelectorOpts, agent string) tea.Cmd {
			return DoOpenDetachableSession(c, "", sel, resumeArgs(t, agent), id, auth, false, conv, false, agent, cli.RunModeFlags{}, false)
		}
		if unpinnedResume {
			// Unpinned (u/U): leave agentProfile unresolved — the
			// (runner, profile) picker (§4a) supplies both when the
			// combo set is ambiguous, exactly like the Any-selector
			// runner pin above.
			return withRetry(DoOpenDetachableSession(c, "", cli.SelectorOpts{}, resumeArgs(t, ""), id, auth, false, conv, false, "", cli.RunModeFlags{}, false), retry), true
		}
		// Pinned (r/R): default to the task's own recorded profile
		// (§4b) so the pinned path stays one keypress — no picker.
		return withRetry(DoResumeSession(c, t.AssignedTo, resumeArgs(t, string(t.AgentProfile)), id, auth, false, conv, false, string(t.AgentProfile)), retry), true
	case actionNone:
		a.cmdresult.Append(WarnStyle.Render(act.Hint))
		return nil, true
	}
	return nil, false
}

// onResumeEdit is y: r's resume as a command line to edit. r sends the task's
// agent args as they are (resumeArgs); changing them used to mean typing the
// whole `session new --resume` by hand, so this writes it out — the agent and,
// while it is connected, the runner r would pin to, the conversation kept, and
// one --agent-arg per recorded arg, shell-quoted for the command line's
// splitter. An event-stream task's line carries --stream -d; taking both out
// resumes it on a terminal. A background task's resume needs a prompt and a deadline, which
// its form has fields for, so y opens that form, as r does.
func (a *App) onResumeEdit(msg tea.KeyMsg) (tea.Cmd, bool) {
	t := a.tasks.SelectedTask()
	act := resumeReattachAction(t, true)
	if act.Kind != actionResume {
		a.cmdresult.Append(WarnStyle.Render("y: pick a finished task to resume with edited args"))
		return nil, true
	}
	if t.RunMode == protocol.RunMode_Background {
		var pin protocol.RunnerID
		if a.runners.Connected(t.AssignedTo) {
			pin = t.AssignedTo
		}
		a.bgform.OpenResume(*t, a.tasks.SelectedID(), true, pin)
		return nil, true
	}
	var pin protocol.RunnerID
	if a.runners.Connected(t.AssignedTo) {
		pin = t.AssignedTo
	}
	a.prefillCmdline(resumeEditLine(t, a.tasks.SelectedID(), pin))
	return nil, true
}

// resumeEditLine is the `session new` line y prefills for t. pin is zero when
// the task's runner is not connected, leaving placement to the server.
func resumeEditLine(t *protocol.TaskInfo, id string, pin protocol.RunnerID) string {
	var sb strings.Builder
	sb.WriteString("session new --resume " + id + " --resume-conversation")
	if resumeKind(t) == protocol.TaskKind_Stream {
		sb.WriteString(" --stream -d") // --stream needs the -d
	}
	if len(t.AgentProfile) > 0 {
		sb.WriteString(" --agent " + cli.ShellQuoteArgs([]string{string(t.AgentProfile)}))
	}
	if pin != (protocol.RunnerID{}) {
		sb.WriteString(" --runner " + pin.Hex())
	}
	for _, arg := range t.ExtraArgs.AsStrings() {
		sb.WriteString(" --agent-arg " + cli.ShellQuoteArgs([]string{arg}))
	}
	return sb.String() + " "
}

// `v` view-attaches the selected live session in read-only mode (no input sent).
func (a *App) onViewOnly(msg tea.KeyMsg) (tea.Cmd, bool) {
	act := resumeReattachAction(a.tasks.SelectedTask(), true)
	if act.Kind == actionReattach {
		return DoAttachSession(a.client, a.tasks.SelectedID(), protocol.AttachMode_View, a.replayFor(0), false), true
	}
	return nil, false
}

// onForward is the Do of the two forward rows, which pair start and stop by
// DIRECTION (p/P local, b/B remote) because that is how the help reads; the
// handlers below split by what the key does.
func (a *App) onForward(msg tea.KeyMsg) (tea.Cmd, bool) {
	switch msg.String() {
	case mainKeys.ForwardLocal, mainKeys.ForwardRemote, mainKeys.ForwardLink:
		return a.onForwardStart(msg)
	}
	return a.onForwardStop(msg)
}

// `p` / `b` / `L` open the local / remote / ip-link forward modal for the
// selected task. A link has no stop key: the forwards modal (`f`, `x`) already
// picks among a task's registrations.
func (a *App) onForwardStart(msg tea.KeyMsg) (tea.Cmd, bool) {
	taskID := a.tasks.SelectedID()
	if taskID == "" {
		a.cmdresult.Append(WarnStyle.Render("forward: no task selected"))
		return nil, true
	}
	dir := ForwardLocal
	switch msg.String() {
	case mainKeys.ForwardRemote:
		dir = ForwardRemote
	case mainKeys.ForwardLink:
		dir = ForwardLink
	}
	a.openForwardModal(taskID, dir)
	return nil, true
}

// openForwardModal opens the start modal with the installed workspace as its
// keep target, so Tab can offer "keep in workspace <name>".
func (a *App) openForwardModal(taskID string, dir ForwardDirection) {
	a.portForwardModal.OpenMode(taskID, dir)
	if a.workspace != nil {
		a.portForwardModal.SetKeepTarget(a.workspace.Name)
	}
}

// `P` / `B` stop a local / remote forward for the selected task. With more
// than one active, a digit picker is shown; with exactly one, kill now.
// Both route through DoKillForward (killLocalForward) — the same RPC
// the forwards modal's `x` (then y/n) and `forward kill` use, so there is
// exactly one way to stop a forward.
func (a *App) onForwardStop(msg tea.KeyMsg) (tea.Cmd, bool) {
	taskID := a.tasks.SelectedID()
	if taskID == "" {
		a.cmdresult.Append(WarnStyle.Render("forward: no task selected"))
		return nil, true
	}
	dir := ForwardLocal
	if msg.String() == mainKeys.ForwardRemoteStop {
		dir = ForwardRemote
	}
	sel := selectForwards(a.activeForwards, taskID, dir)
	switch len(sel) {
	case 0:
		a.cmdresult.Append(WarnStyle.Render("forward: no active " + dir.flag() + " forward for selected task"))
	case 1:
		return a.killLocalForward(sel[0]), true
	default:
		a.forwardPicker.Open(dir, sel)
	}
	return nil, true
}

// `t` opens the raw-connect modal for the selected task: a third way to
// start a forward, alongside `p` (-L) and `b` (-R) above, for a client
// endpoint that lives inside this TUI process rather than a socket. It
// belongs beside the start keys, not behind `f` (the registry listing,
// whose per-row action is kill) — see RawConnectModal's doc comment and
// the rawModal field comment for why P/B don't apply to it.
func (a *App) onRawConnect(msg tea.KeyMsg) (tea.Cmd, bool) {
	taskID := a.tasks.SelectedID()
	if taskID == "" {
		a.cmdresult.Append(WarnStyle.Render("raw connect: no task selected"))
		return nil, true
	}
	a.rawModal.Show(taskID)
	a.rawModal.SetSize(a.width, a.overlayHeight())
	return nil, true
}

// `N` opens the background form for a new session on the default repo.
func (a *App) onBackgroundOpen(msg tea.KeyMsg) (tea.Cmd, bool) {
	repo := a.defaultRepo
	if repo == "" {
		if rs := uniqueRepoPaths(a.runnersSnapshot); len(rs) > 0 {
			repo = rs[0]
		}
	}
	// In the Schedules table `N` is a new schedule: same letter, the table it
	// is pressed in says which new thing.
	if a.focus == focusSchedules {
		a.bgform.OpenSchedule(repo, a.authority())
		return nil, true
	}
	// In the Credentials table it is a new credential, issued from the
	// command line: the ttl (and a --pubkey, or none to generate) is the
	// operator's to type.
	if a.focus == focusCredentials {
		a.prefillCmdline("credential new --ttl ")
		return nil, true
	}
	if repo == "" {
		a.cmdresult.Append(WarnStyle.Render("background: no repo — wait for a runner to register, or use `session new --background --repo ...`"))
		return nil, true
	}
	a.bgform.OpenNew(repo, "")
	return nil, true
}

// resolveTaskPrefix is resolveTaskIDPrefix for the schedule form's task field,
// whose resolver returns an error.
func (a *App) resolveTaskPrefix(s string) (string, error) {
	full, reason := a.resolveTaskIDPrefix(strings.TrimSpace(s))
	if reason != "" {
		return "", errors.New(reason)
	}
	return full, nil
}

// `E` switches the selected running session's run mode (A-D19): to
// foreground at once, to background through the form (it needs a deadline).
func (a *App) onRunMode(msg tea.KeyMsg) (tea.Cmd, bool) {
	return a.switchRunMode(a.tasks.SelectedTask(), a.tasks.SelectedID()), true
}

// switchRunMode is E on the task row and in the grid.
func (a *App) switchRunMode(t *protocol.TaskInfo, id string) tea.Cmd {
	if t == nil || !taskSessionAlive(t.Status) || !protocol.IsSessionKind(t.Kind) {
		a.cmdresult.Append(WarnStyle.Render("E: pick a running session"))
		return nil
	}
	if t.RunMode == protocol.RunMode_Background {
		return DoSessionMode(a.client, id, false, nil)
	}
	a.bgform.OpenSwitch(id)
	return nil
}
