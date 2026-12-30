package tui

import (
	"fmt"
	"github.com/on-keyday/agent-harness/cli/verb"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/sshgw"
	"github.com/on-keyday/agent-harness/cli/workspace"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// SetWorkspace installs the workspace an apply works from. Nil disables every
// apply path.
func (a *App) SetWorkspace(ws *workspace.Workspace) { a.workspace = ws }

// ArmWorkspace asks for one apply on the next snapshot. The snapshot is where
// an apply must run — deciding whether a task needs resuming requires its
// status — and arming is how the three entry points (first join, rejoin, and
// the `workspace apply` command) all reach that one place.
func (a *App) ArmWorkspace() { a.workspaceArmed = true }

// workspaceWantsResume reports whether this task, as the snapshot shows it, is
// one the workspace should bring back. A task that is alive is left alone,
// which is what keeps a reconnect after a network blip from spawning anything:
// the blip does not end the task, so the snapshot still shows it Running or
// Detached. A server restart does end it — the WAL replay marks an interrupted
// Running task Failed — and that is the case this exists for.
//
// t is nil when the task is not in the visible set at all.
func workspaceWantsResume(t *protocol.TaskInfo, decl workspace.Task) bool {
	if t == nil || decl.Resume == workspace.ResumeNo || decl.Resume == "" {
		return false
	}
	switch t.Status {
	case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed, protocol.TaskStatus_Cancelled:
		return true
	}
	return false
}

// applyWorkspace reconciles the live client to the installed workspace. Every
// step reports its own outcome and none aborts the others: a port already bound
// must not cost the operator the resume or the grid.
func (a *App) applyWorkspace() tea.Cmd {
	if a.workspace == nil || a.client == nil {
		return nil
	}
	if !a.reloadWorkspace("workspace apply") {
		return nil
	}
	ws := a.workspace
	if ws == nil {
		return nil
	}
	var cmds []tea.Cmd
	acted := 0 // things done that issue no tea.Cmd (releases)
	for _, decl := range ws.Tasks {
		// a.tasksByID is map[string]protocol.TaskInfo — VALUES, not pointers. A
		// missing task reads back as the zero TaskInfo, whose Status is Queued,
		// so "absent" has to be carried separately rather than read off it.
		var info *protocol.TaskInfo
		if t, ok := a.tasksByID[decl.ID]; ok {
			info = &t
		}

		resuming := workspaceWantsResume(info, decl)
		switch {
		case resuming:
			line := fmt.Sprintf("workspace %s: resuming %s (%s, %s)",
				ws.Name, pfShortID(decl.ID), decl.Resume, decl.Runner)
			switch {
			case decl.ResumePrompt != "" && workspacePromptRefused(info):
				line = fmt.Sprintf("workspace %s: %s: resumed without its resume-prompt (the profile takes no prompt) (%s, %s)",
					ws.Name, pfShortID(decl.ID), decl.Resume, decl.Runner)
			case decl.ResumePrompt != "":
				line = fmt.Sprintf("workspace %s: resuming %s (%s, %s, with its resume-prompt)",
					ws.Name, pfShortID(decl.ID), decl.Resume, decl.Runner)
			}
			a.cmdresult.Append(line)
			cmds = append(cmds, DoResumeSessionDetached(a.client, info.AssignedTo,
				decl.Runner == workspace.RunnerAny,
				workspaceResumeRequest(info, decl, TermSize{Rows: uint16(a.height), Cols: uint16(a.width)}),
				a.authority()))
		case info == nil && decl.Resume != workspace.ResumeNo && decl.Resume != "":
			a.cmdresult.Append(WarnStyle.Render(fmt.Sprintf(
				"workspace %s: task %s is not in the visible task set — not resumed",
				ws.Name, pfShortID(decl.ID))))
		}

		// A task being resumed gets NO forwards in this pass. tea.Batch runs its
		// commands concurrently, so a forward registered here would race the
		// resume that makes the task exist and lose — the server answers "no such
		// task (id unknown or task not running)", which is what a live reconnect
		// after a server restart actually printed. The SessionStartedMsg handler
		// re-arms, and the snapshot that follows reconciles with the task alive.
		if !resuming {
			fwdCmds, released := a.applyWorkspaceForwards(ws.Name, decl)
			cmds = append(cmds, fwdCmds...)
			acted += released
		}
	}

	if ws.GridSet {
		if cmd, err := a.workspaceGridCmd(ws); err != nil {
			a.cmdresult.Append(ErrorStyle.Render(fmt.Sprintf("workspace %s: %v", ws.Name, err)))
		} else if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if cmd := a.applyWorkspaceGateway(ws); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if len(cmds) == 0 && acted == 0 {
		// An apply that had nothing to do must SAY so. Reconciling to a no-op is
		// the healthy steady state and the expected answer to `workspace apply`
		// after fixing a port conflict that turned out not to need fixing —
		// silence there reads as a command that did not run.
		a.cmdresult.Append(fmt.Sprintf("workspace %s: already reconciled (nothing to start, resume or stop)", ws.Name))
		return nil
	}
	return tea.Batch(cmds...)
}

// applyWorkspaceForwards releases the workspace-owned forwards this task no
// longer declares — they keep running, unmanaged — and starts the declared ones
// that are not running. It returns the starts and how many it released.
func (a *App) applyWorkspaceForwards(wsName string, decl workspace.Task) ([]tea.Cmd, int) {
	plan := planForwards(decl.Forwards, a.activeForwards, decl.ID)
	for _, s := range plan.Release {
		s.FromWorkspace = false
		a.cmdresult.Append(fmt.Sprintf("workspace %s: %s %s on %s no longer declared; left running (x stops it)",
			wsName, s.Direction.flag(), s.Spec, pfShortID(decl.ID)))
	}
	var cmds []tea.Cmd
	for _, value := range plan.Start {
		// NOTE two similarly named constant pairs are in play here:
		// workspace.ForwardLocal/ForwardRemote (workspace.ForwardDir, what
		// ParseForwardValue returns) and this package's own pair
		// (ForwardDirection, what a session records). Different types.
		dir, _, _, err := workspace.ParseForwardValue(value)
		if err != nil {
			a.cmdresult.Append(ErrorStyle.Render(fmt.Sprintf("workspace %s: %v", wsName, err)))
			continue
		}
		_, spec, _ := strings.Cut(strings.TrimSpace(value), " ")
		spec = strings.TrimSpace(spec)
		id := a.allocForwardID()
		// One call per spec: cli.RunForward aborts every spec in a call when
		// any one of them fails to listen, so batching would let a conflict on
		// 3000 take 8080 down with it.
		if dir == workspace.ForwardRemote {
			cmds = append(cmds, DoStartRemoteForward(a.client, decl.ID, spec, id, a.program, true))
		} else {
			cmds = append(cmds, DoStartPortForward(a.client, decl.ID, spec, id, a.program, true))
		}
	}
	return cmds, len(plan.Release)
}

// applyWorkspaceGateway reconciles the ssh gateway toward what the workspace
// declares — the same shape applyWorkspaceForwards has, and for the same
// reason: an apply makes the world match the declaration, it does not merely
// add to it.
//
// An absent key means "do not touch the gateway", which is why SSHGatewaySet
// gates everything here: a workspace that never mentioned the gateway must not
// stop one the operator started by hand.
//
// A MISMATCH cannot stop-and-start in one batch. Cancel() only signals; the
// listener is released when the serve goroutine returns and sends
// SSHGatewayStoppedMsg, so a start issued alongside the stop would race it for
// the port and lose. The restart is therefore parked in gatewayRestartTo and
// fired by that handler — the same deferral applyWorkspace already makes for a
// resuming task's forwards.
func (a *App) applyWorkspaceGateway(ws *workspace.Workspace) tea.Cmd {
	if !ws.SSHGatewaySet || a.client == nil {
		return nil
	}
	// The empty value means "wherever the gateway defaults to". Resolved HERE
	// rather than in cli/workspace: DefaultListen lives in cli/sshgw, which is
	// //go:build !js while that package compiles for js/wasm.
	want := strings.TrimSpace(ws.SSHGateway)
	if want == "" {
		want = sshgw.DefaultListen
	}
	if a.sshGateway == nil {
		a.cmdresult.Append(fmt.Sprintf("workspace %s: starting ssh-gateway on %s", ws.Name, want))
		return DoStartSSHGateway(a.client, want, sshgw.DefaultHostKeyPath(a.configPath), "", a.program, a.lowBandwidthNow)
	}
	if a.sshGateway.Listen == want {
		return nil
	}
	a.cmdresult.Append(fmt.Sprintf("workspace %s: stopping ssh-gateway %s (declares %s)",
		ws.Name, a.sshGateway.Listen, want))
	a.gatewayRestartTo = want
	a.sshGateway.Cancel()
	return nil
}

// workspaceGridCmd turns the workspace's grid value into the openGrid call the
// g / z / Z keys make. The value is the `grid` command's argument string and is
// parsed by that command's own parser.
func (a *App) workspaceGridCmd(ws *workspace.Workspace) (tea.Cmd, error) {
	args, err := ws.GridArgs()
	if err != nil {
		return nil, fmt.Errorf("grid: %w", err)
	}
	mode, anchor, ids, err := cli.ParseGridArgs(args)
	if err != nil {
		return nil, err
	}
	return a.openGrid(mode, anchor, ids), nil
}

// gridArgsString renders the open grid's selection back into the `grid`
// command's argument string. It reads the selection App recorded at openGrid
// rather than GridModel's scope field, which holds a display label with a
// truncated anchor id and cannot be parsed back.
func (a *App) gridArgsString() string {
	return cli.GridArgsString(a.gridSelMode, a.gridSelAnchor, a.gridSelIDs)
}

// runWorkspaceAction handles the `workspace` verb. save and apply act on the
// live client; ls and show read the file.
func (a *App) runWorkspaceAction(v verb.WorkspaceAction) tea.Cmd {
	if handled, cmd := a.runWorkspaceServerAction(v); handled {
		return cmd
	}
	switch v.Sub {
	case verb.SubApply:
		if !a.reloadWorkspace("workspace apply") {
			return nil
		}
		if v.Name != "" {
			ws, ok := a.workspaceFile.Workspace(v.Name)
			if !ok {
				a.cmdresult.Append(ErrorStyle.Render("workspace apply: no workspace named " + v.Name))
				return nil
			}
			if err := workspace.Validate(ws); err != nil {
				a.cmdresult.Append(ErrorStyle.Render(err.Error()))
				return nil
			}
			a.SetWorkspace(ws)
		}
		if a.workspace == nil {
			a.cmdresult.Append(WarnStyle.Render("workspace apply: no workspace installed (start with --workspace <name>, or name one here)"))
			return nil
		}
		return a.applyWorkspace()

	case verb.SubDetach:
		if a.workspace == nil {
			a.cmdresult.Append(WarnStyle.Render("workspace detach: no workspace installed"))
			return nil
		}
		name := a.workspace.Name
		declaredGateway := a.workspace.SSHGatewaySet
		// Cleared BEFORE anything is stopped: this is what detach is for. An
		// installed workspace re-applies on every reconnect, and until now
		// nothing took it back off — `apply` installed and no verb uninstalled.
		a.workspace = nil
		a.workspaceRetryOnRunner = false

		if !v.Stop {
			a.cmdresult.Append(fmt.Sprintf(
				"workspace %s: detached — forwards and sessions left running (`workspace detach --stop` also stops them)", name))
			return nil
		}
		stopped := 0
		for _, f := range a.activeForwards {
			// FromWorkspace is the whole selector: a forward the operator
			// started by hand is not this workspace's to stop, and the
			// server-side registry has no notion of a workspace to ask.
			if f == nil || !f.FromWorkspace || f.Cancel == nil {
				continue
			}
			a.cmdresult.Append(fmt.Sprintf("workspace %s: stopping %s %s on %s",
				name, f.Direction.flag(), f.Spec, pfShortID(f.TaskID)))
			f.Cancel()
			stopped++
		}
		if declaredGateway && a.sshGateway != nil {
			a.cmdresult.Append(fmt.Sprintf("workspace %s: stopping ssh-gateway %s", name, a.sshGateway.Listen))
			a.sshGateway.Cancel()
		}
		// Sessions are NOT touched, and the line says so rather than leaving it
		// to be discovered: a resume has no inverse — the session exists, and
		// killing it would be a different and much larger action than undoing
		// an apply.
		a.cmdresult.Append(fmt.Sprintf(
			"workspace %s: detached — %d forward(s) stopped; resumed sessions left running", name, stopped))
		return nil

	case verb.SubLs:
		if !a.reloadWorkspace("workspace ls") {
			return nil
		}
		names := a.workspaceFile.Names()
		if len(names) == 0 {
			a.cmdresult.Append("workspace ls: no workspaces in " + a.workspaceConfigPath())
			return nil
		}
		for _, n := range names {
			mark := "  "
			if a.workspace != nil && a.workspace.Name == n {
				mark = "* "
			}
			a.cmdresult.Append(mark + n)
		}
		return nil

	case verb.SubShow:
		if !a.reloadWorkspace("workspace show") {
			return nil
		}
		name := v.Name
		if name == "" && a.workspace != nil {
			name = a.workspace.Name
		}
		ws, ok := a.workspaceFile.Workspace(name)
		if !ok {
			a.cmdresult.Append(ErrorStyle.Render("workspace show: no workspace named " + name))
			return nil
		}
		for _, line := range strings.Split(strings.TrimRight(string(workspace.Block(ws)), "\n"), "\n") {
			a.cmdresult.Append(line)
		}
		return nil

	case verb.SubRm:
		if !a.reloadWorkspace("workspace rm") {
			return nil
		}
		if a.workspaceFile == nil || !a.workspaceFile.Remove(v.Name) {
			a.cmdresult.Append(ErrorStyle.Render("workspace rm: no workspace named " + v.Name))
			return nil
		}
		path := a.workspaceConfigPath()
		a.workspacePath = path
		if err := a.workspaceFile.Save(path); err != nil {
			a.cmdresult.Append(ErrorStyle.Render("workspace rm: " + err.Error()))
			return nil
		}
		// Uninstall it if it was the one being applied: leaving it installed
		// would keep re-applying a workspace the file no longer describes, and
		// the next reconnect would look like the delete had not happened.
		if a.workspace != nil && a.workspace.Name == v.Name {
			a.SetWorkspace(nil)
			a.cmdresult.Append(OKStyle.Render("workspace " + v.Name + " removed from " + path + " (it was the installed one; nothing is installed now)"))
			return nil
		}
		a.cmdresult.Append(OKStyle.Render("workspace " + v.Name + " removed from " + path))
		return nil

	case verb.SubSave:
		return a.saveWorkspace(v.Name, v.All)

	case verb.SubForwardAdd, verb.SubForwardRm:
		// The same edit `w` makes, one value at a time through keepForward —
		// which adopts / releases a running forward only when v.Name is the
		// installed workspace.
		op := "workspace forward add"
		keep := v.Sub == verb.SubForwardAdd
		if !keep {
			op = "workspace forward rm"
		}
		route, _ := verb.ParseDataPlaneRoute(v.Route) // validated at bind
		suffix := cli.ForwardOptions{Host: v.Host, Route: route}.Suffix()
		var values []string
		for _, s := range v.L {
			values = append(values, "-L "+s+suffix)
		}
		for _, s := range v.R {
			values = append(values, "-R "+s+suffix)
		}
		for _, value := range values {
			a.keepForward(op, v.Name, v.TaskID, value, keep)
		}
		return nil
	}
	return nil
}

// workspaceDeclares reports whether the installed workspace names this task.
// Used to decide whether a session start belongs to the workspace: an operator
// running `session new -d` by hand must not trigger an apply.
func (a *App) workspaceDeclares(taskID string) bool {
	if a.workspace == nil || taskID == "" {
		return false
	}
	for _, t := range a.workspace.Tasks {
		if t.ID == taskID {
			return true
		}
	}
	return false
}

// reloadWorkspace re-reads .harness/config before a workspace operation acts.
// Reading it once at start made a hand edit invisible until restart, and the
// next TUI write then overwrote the edit with the stale copy.
//
// A file that does not parse refuses this one operation and touches nothing —
// the start-up parse error stays fatal, but an edit in progress while the TUI
// runs must not cost the operator the client. On success the installed
// workspace becomes the file's version of the same name; one removed from the
// file by hand is uninstalled, as `workspace rm` would.
func (a *App) reloadWorkspace(op string) bool {
	f, path, err := a.loadWorkspaceFile()
	if err != nil {
		a.cmdresult.Append(ErrorStyle.Render(op + ": " + err.Error()))
		return false
	}
	// Parse keeps `forward` / `grid` values verbatim; Validate is what hands
	// them to their parsers. Start-up and `apply <name>` both validate, so a
	// reload must too: installing a typo'd value makes the next apply stop the
	// forward it replaced and start nothing.
	if a.workspace != nil {
		if ws, ok := f.Workspace(a.workspace.Name); ok {
			if err := workspace.Validate(ws); err != nil {
				a.cmdresult.Append(ErrorStyle.Render(op + ": " + err.Error()))
				return false
			}
		}
	}
	a.workspaceFile = f
	if path != "" {
		a.workspacePath = path
	}
	if a.workspace == nil {
		return true
	}
	name := a.workspace.Name
	if ws, ok := f.Workspace(name); ok {
		a.SetWorkspace(ws)
		return true
	}
	a.SetWorkspace(nil)
	a.cmdresult.Append(WarnStyle.Render(fmt.Sprintf(
		"workspace %s: no longer in %s; nothing is installed now", name, a.workspaceConfigPath())))
	return true
}

// workspaceConfigPath is where a save would write and where a load came from.
func (a *App) workspaceConfigPath() string {
	if a.workspacePath != "" {
		return a.workspacePath
	}
	return workspace.DefaultPath
}

// saveWorkspace starts a save by asking the server which forwards exist. The
// write happens in finishWorkspaceSave when the snapshot arrives.
//
// The registry is the source rather than a.activeForwards, so a forward the
// operator established from a `harness-cli forward` in another terminal is
// captured too. What must NOT be written is an in-process forward — a raw `t`
// pane, a WebUI preview pin — and cli.PortForwardConfigSpec is where that test
// lives, once, for this path and the CLI's alike.
func (a *App) saveWorkspace(name string, all bool) tea.Cmd {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("workspace save: not connected"))
		return nil
	}
	if !a.reloadWorkspace("workspace save") {
		return nil
	}
	a.workspaceSaveName = name
	a.workspaceSaveAll = all
	return DoListForwards(a.client, false, cli.ForwardListQuery{})
}

// finishWorkspaceSave has the forward snapshot a save was waiting for. Unless
// --all was given it OPENS THE PICKER rather than writing: which tasks belong
// in a workspace is the operator's statement, and every automatic rule tried
// before this was a guess wearing a criterion.
func (a *App) finishWorkspaceSave(forwards []protocol.PortForwardInfo) {
	name := a.workspaceSaveName
	all := a.workspaceSaveAll
	a.workspaceSaveName, a.workspaceSaveAll = "", false

	byTaskFwd := map[string][]string{}
	skippedFwd := 0
	for i := range forwards {
		spec, ok := cli.PortForwardConfigSpec(&forwards[i])
		if !ok {
			skippedFwd++
			continue
		}
		id := FormatTaskID(forwards[i].TaskId)
		byTaskFwd[id] = append(byTaskFwd[id], spec)
	}

	if !all {
		existing, _ := a.workspaceFile.Workspace(name)
		a.workspacePickerBase = nil
		if existing != nil {
			a.workspacePickerBase = workspace.Block(existing)
		}
		gwAddr, gwHave := "", false
		if a.sshGateway != nil {
			gwAddr, gwHave = a.sshGateway.Listen, true
		}
		a.workspacePicker.Open(name, gridLiveTasks(a.visibleTasks()),
			a.resumableTasks(), existing, byTaskFwd, a.gridArgsString(), a.gridSelSet,
			gwAddr, gwHave)
		a.workspacePicker.SetSize(a.width, a.overlayHeight())
		if skippedFwd > 0 {
			a.cmdresult.Append(fmt.Sprintf(
				"workspace %s: %d in-process forward(s) cannot be written down and are not listed", name, skippedFwd))
		}
		return
	}
	a.writeWorkspaceAll(name, forwards)
}

// writeWorkspaceAll is `workspace save <name> --all`: every live session, no
// questions. Kept for the scripted case and as the escape hatch when the picker
// would only be pressing enter.
func (a *App) writeWorkspaceAll(name string, forwards []protocol.PortForwardInfo) {
	byTask := map[string]*workspace.Task{}
	var order []string
	add := func(id string) *workspace.Task {
		if t, ok := byTask[id]; ok {
			return t
		}
		t := &workspace.Task{ID: id, Resume: workspace.ResumeContinue, Runner: workspace.RunnerAssigned}
		byTask[id] = t
		order = append(order, id)
		return t
	}
	// --all's rule: every LIVE interactive session, by the same predicate the
	// grid uses, plus every task with a savable forward. It is a defensible
	// default and still only a default — which is why it is not what a bare
	// `workspace save` does any more.
	live := gridLiveTasks(a.visibleTasks())
	for i := range live {
		add(FormatTaskID(live[i].Id))
	}
	skipped := 0
	for i := range forwards {
		spec, ok := cli.PortForwardConfigSpec(&forwards[i])
		if !ok {
			skipped++ // in-process: no local address to write down
			continue
		}
		t := add(FormatTaskID(forwards[i].TaskId))
		t.Forwards = append(t.Forwards, spec)
	}

	// tui.New copies cfg.Server into a.server and cfg.DefaultRepo into
	// a.defaultRepo; the App does not keep the Config itself.
	ws := &workspace.Workspace{Name: name, ServerCID: a.server, Repo: a.defaultRepo}
	// --all records the session's grid selection if there was one. Same reason
	// as the picker path: a.grid.IsOpen() is always false here.
	if a.gridSelSet {
		ws.Grid, ws.GridSet = a.gridArgsString(), true
	}
	for _, id := range order {
		ws.Tasks = append(ws.Tasks, *byTask[id])
	}

	// --all states nothing: it drops no block, sets no policy, and only ADDS the
	// running forwards — a declared forward that is down right now is still
	// wanted, so it is not removed. Nor does it decide either workspace-level
	// line; Merge carries both forward.
	a.writeWorkspace(ws, workspace.MergeDecisions{}, 0, skipped, workspaceDecided{})
}

func countWorkspaceForwards(ws *workspace.Workspace) int {
	n := 0
	for _, t := range ws.Tasks {
		n += len(t.Forwards)
	}
	return n
}

// commitWorkspacePicker writes the workspace the picker was filled in for.
//
// The picker's rows are decisions: an unticked row drops its block and a
// ticked one's resume / runner are what the screen showed.
func (a *App) commitWorkspacePicker() tea.Cmd {
	name := a.workspacePicker.Name()
	tasks, _ := a.workspacePicker.Result()
	decisions := a.workspacePicker.Decisions()
	dropped := len(a.workspacePicker.ExcludedIDs())
	a.workspacePicker.Close()

	// The rows were built from the file as it was when the picker opened, and
	// every ticked row is now a decision — so a change that landed meanwhile
	// (a CLI `workspace forward add`, a hand edit) would be reverted silently.
	if !a.reloadWorkspace("workspace save") {
		return nil
	}
	var now []byte
	if cur, ok := a.workspaceFile.Workspace(name); ok {
		now = workspace.Block(cur)
	}
	if string(now) != string(a.workspacePickerBase) {
		a.cmdresult.Append(ErrorStyle.Render("workspace save: " + name + " changed in " + a.workspaceConfigPath() +
			" while the picker was open; nothing written — reopen `workspace save " + name + "`"))
		return nil
	}

	ws := &workspace.Workspace{
		Name: name, ServerCID: a.server, Repo: a.defaultRepo, Tasks: tasks,
	}
	// The grid comes from the picker's row, not from a.grid.IsOpen(): the grid
	// overlay intercepts every key, so it is always CLOSED by the time a save
	// runs and that gate could never fire.
	gridVal, gridSet, gridKeep := a.workspacePicker.GridResult()
	if !gridKeep {
		ws.Grid, ws.GridSet = gridVal, true
		if !gridSet {
			// "none": write nothing, and tell Merge not to carry the old value.
			ws.Grid, ws.GridSet = "", false
		}
	}
	gwVal, gwSet, gwKeep := a.workspacePicker.GatewayResult()
	if !gwKeep {
		ws.SSHGateway, ws.SSHGatewaySet = gwVal, true
		if !gwSet {
			ws.SSHGateway, ws.SSHGatewaySet = "", false
		}
	}
	a.writeWorkspace(ws, decisions, dropped, 0, workspaceDecided{Grid: !gridKeep, Gateway: !gwKeep})
	return nil
}

// workspaceDecided records which workspace-level lines the caller made an
// explicit choice about, so Merge does not carry the file's old value forward
// over an explicit "none".
//
// A struct rather than two positional bools: they are added one per
// workspace-level key, and `writeWorkspace(ws, observed, 0, skipped, false, false)`
// says nothing at a call site about which false is which.
type workspaceDecided struct {
	Grid    bool
	Gateway bool
}

// writeWorkspace merges ws into the file and reports what it wrote. Both save
// paths — the picker and --all — end here, so the merge rules and the result
// line cannot differ between them.
// decided says which workspace-level lines the caller chose explicitly, so
// Merge must not carry the file's old value forward for those.
func (a *App) writeWorkspace(ws *workspace.Workspace, d workspace.MergeDecisions, dropped, skipped int, decided workspaceDecided) {
	if !a.reloadWorkspace("workspace save") {
		return
	}
	f := a.workspaceFile
	if f == nil {
		f = workspace.New()
		a.workspaceFile = f
	}
	existing, _ := f.Workspace(ws.Name)
	if (decided.Grid || decided.Gateway) && existing != nil {
		// Merge keeps the existing value when the observed workspace does not
		// set one; an explicit "none" has to survive that, so the old value is
		// dropped from the copy Merge reads — per key, so deciding about the
		// grid does not silently erase an ssh-gateway line nobody touched.
		clone := *existing
		if decided.Grid {
			clone.Grid, clone.GridSet = "", false
		}
		if decided.Gateway {
			clone.SSHGateway, clone.SSHGatewaySet = "", false
		}
		existing = &clone
	}
	merged := workspace.Merge(existing, ws, d)
	f.Set(merged)

	path := a.workspaceConfigPath()
	a.workspacePath = path
	if err := f.Save(path); err != nil {
		a.cmdresult.Append(ErrorStyle.Render("workspace save: " + err.Error()))
		return
	}
	line := fmt.Sprintf("workspace %s saved to %s: %d task(s), %d forward(s)",
		merged.Name, path, len(merged.Tasks), countWorkspaceForwards(merged))
	// Zeros are printed: "0 dropped" and a missing clause are different
	// statements, and an operator who unticked a row needs to see it counted.
	line += fmt.Sprintf(", %d dropped, %d in-process skipped", dropped, skipped)
	a.cmdresult.Append(OKStyle.Render(line))
	a.SetWorkspace(merged)
}

// resumableTasks are the tasks a workspace could bring back: the ones the r/R
// keys would RESUME rather than reattach, most recent first.
//
// The predicate is resumeReattachAction's own verdict rather than a status list
// written out again here — the picker must offer exactly what an apply can
// actually do, and that decision already exists in one place.
func (a *App) resumableTasks() []protocol.TaskInfo {
	var out []protocol.TaskInfo
	for _, t := range a.visibleTasks() {
		ti := t
		if resumeReattachAction(&ti, true).Kind == actionResume {
			out = append(out, ti)
		}
	}
	// Most recent first: the task just finished is the one most likely wanted,
	// and it is what the listing cap keeps when there are more than fit.
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}
