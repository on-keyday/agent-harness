package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// tuiVerbs implements verb.TUIDispatch: one method per verb the declaration
// gives this surface.
//
// The assertion below is the point of the whole shape. Go has no exhaustive
// switch, so "the TUI answers every declared verb" used to be a TEST -- and a
// test only sees what it was told to look at, which is how `session attach
// <id> --view` came to answer "too many arguments" on the one surface where
// --view is declared, and how twelve declared paths sat behind hand-written
// token walks nothing checked. A type that misses a method does not build.
//
// What it does NOT unify is the bodies: D3 keeps execute per-surface, and
// these return a tea.Cmd because that is what this surface answers with.
type tuiVerbs struct{ a *App }

var _ verb.TUIDispatch[tea.Cmd] = tuiVerbs{}

func (h tuiVerbs) Prune(v verb.PruneAction) tea.Cmd {
	a := h.a
	if len(v.TaskIDs) > 0 {
		a.cmdresult.Append(fmt.Sprintf("prune: asking server to forget %d task id(s)", len(v.TaskIDs)))
	} else {
		a.cmdresult.Append(fmt.Sprintf("prune: cutoff = %s; asking server to forget terminal tasks", cli.FormatPruneCutoff(v.Before)))
	}
	return DoPruneTasks(a.client, v.Before, v.TaskIDs)
}

func (h tuiVerbs) Cancel(v verb.CancelAction) tea.Cmd {
	a := h.a
	// The declaration carries the id as typed; resolving a half-typed one
	// against the live task list is this surface's job, not the grammar's.
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return DoCancel(a.client, v.TaskID, full)
}

func (h tuiVerbs) Restore(v verb.RestoreAction) tea.Cmd {
	a := h.a
	// Ids as typed, not prefix-resolved: a pruned task is not in the list
	// a prefix would be resolved against, which is the whole reason this
	// verb exists.
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render("restore: not connected to server"))
		return nil
	}
	ids := v.TaskIDs
	if v.List {
		ids = nil // the bare form lists; --list says so out loud
	}
	return DoRestore(a.client, ids)
}

func (h tuiVerbs) CapsSet(v verb.SetCapsAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return DoSetCaps(a.client, cli.SetCapsOpts{
		TaskID: full,
		GrantOpts: cli.GrantOpts{Caps: v.Caps, Scope: v.Scope, Overrides: v.Overrides, GrantConditions: v.GrantConditions,
			DelegateCaps: v.DelegateCaps, DelegateScope: v.DelegateScope,
			SpawnDepth: v.SpawnDepth, MaxDescendants: v.MaxDescendants},
		Cascade: v.Cascade, KeepConns: v.KeepConns,
		ScheduleWrite: cli.ScheduleWriteOf(v.AlsoSchedule, v.TaskOnly),
	})
}

func (h tuiVerbs) CapsSetParent(v verb.SetParentAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	// An empty ParentID IS the detach request, which is why the
	// declaration refuses `--parent ""` at the value: no condition here
	// could tell it from --none, since the presence rule has already
	// decided which of the three was picked.
	parentFull := ""
	if v.ParentID != "" {
		parentFull, errStr = a.resolveTaskIDPrefix(v.ParentID)
		if errStr != "" {
			a.cmdresult.Append(ErrorStyle.Render(errStr))
			return nil
		}
	}
	return DoSetParent(a.client, cli.SetParentOpts{
		TaskID: full, ParentID: parentFull, Swap: v.Swap,
	})
}

func (h tuiVerbs) Grid(v verb.GridAction) tea.Cmd {
	a := h.a
	// Prefixes are resolved HERE, before the set is built: cli.GridSet
	// compares full ids, and a half-typed one must be reported as
	// ambiguous rather than silently matching nothing.
	anchor := ""
	if v.Anchor != "" {
		full, errStr := a.resolveTaskIDPrefix(v.Anchor)
		if errStr != "" {
			a.cmdresult.Append(ErrorStyle.Render("grid: " + errStr))
			return nil
		}
		anchor = full
	}
	var ids []string
	for _, p := range v.IDs {
		full, errStr := a.resolveTaskIDPrefix(p)
		if errStr != "" {
			a.cmdresult.Append(ErrorStyle.Render("grid: " + errStr))
			return nil
		}
		ids = append(ids, full)
	}
	return a.openGrid(v.Mode, anchor, ids)
}

func (h tuiVerbs) Notify(v verb.NotifyAction) tea.Cmd {
	a := h.a
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render("notify: not connected to server"))
		return nil
	}
	return DoNotify(a.client, v.Level, v.Title, v.Text)
}

func (h tuiVerbs) RunnerEnroll(v verb.RunnerEnrollAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner enroll: not connected to server"))
		return nil
	}
	return DoRunnerEnroll(h.a.client, v.PubKey, v.Label, v.Bind, v.Serves)
}

func (h tuiVerbs) RunnerKeys(verb.RunnerKeysAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner keys: not connected to server"))
		return nil
	}
	return DoRunnerKeys(h.a.client)
}

func (h tuiVerbs) RunnerUnenroll(v verb.RunnerUnenrollAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner unenroll: not connected to server"))
		return nil
	}
	return DoRunnerUnenroll(h.a.client, v.Prefix, v.Force)
}

func (h tuiVerbs) RunnerDialAdd(v verb.RunnerDialAddAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner dial add: not connected to server"))
		return nil
	}
	return DoRunnerDialAdd(h.a.client, v.Candidates, v.Key, v.Label, v.ViaRecord)
}

func (h tuiVerbs) RunnerDialLs(verb.RunnerDialListAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner dial ls: not connected to server"))
		return nil
	}
	return DoRunnerDialList(h.a.client)
}

func (h tuiVerbs) RunnerDialRm(v verb.RunnerDialRemoveAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner dial rm: not connected to server"))
		return nil
	}
	return DoRunnerDialRemove(h.a.client, v.ID)
}

func (h tuiVerbs) RunnerKick(v verb.RunnerKickAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner kick: not connected to server"))
		return nil
	}
	return DoRunnerKick(h.a.client, v.RunnerID, v.Force)
}

func (h tuiVerbs) RunnerDrain(v verb.RunnerDrainAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner drain: not connected to server"))
		return nil
	}
	return runnerDrainCmd(h.a.client, v.RunnerID, v.Off)
}

func (h tuiVerbs) RunnerReach(v verb.RunnerReachAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner reach: not connected to server"))
		return nil
	}
	return runnerReachCmd(h.a.client, v.Runners)
}

func (h tuiVerbs) RunnerMaint(v verb.RunnerMaintAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner maint: not connected to server"))
		return nil
	}
	return maintCmd(h.a.client, false, v.RunnerID, v.Name, v.Force)
}

func (h tuiVerbs) RunnerRootsAdd(v verb.RunnerRootsAddAction) tea.Cmd {
	e, err := cli.RootsAdd(v.Path, v.Worktree, v.Inject)
	return h.editRoots(v.Runner, e, err)
}

func (h tuiVerbs) RunnerRootsSet(v verb.RunnerRootsSetAction) tea.Cmd {
	e, err := cli.RootsSet(v.Path, v.Worktree, v.Inject)
	return h.editRoots(v.Runner, e, err)
}

func (h tuiVerbs) RunnerRootsRm(v verb.RunnerRootsRemoveAction) tea.Cmd {
	e, err := cli.RootsRemove(v.Path)
	return h.editRoots(v.Runner, e, err)
}

func (h tuiVerbs) RunnerMaxTasks(v verb.RunnerMaxTasksAction) tea.Cmd {
	e, err := cli.MaxTasksEdit(v.N)
	return h.editRoots(v.Runner, e, err)
}

func (h tuiVerbs) RunnerFileAndForwardRoutes(v verb.RunnerDataRoutesAction) tea.Cmd {
	e, err := cli.DataRoutesEdit(v.Routes)
	return h.editRoots(v.Runner, e, err)
}

// editRoots sends one change of a runner's roots file; err is what building e
// refused.
func (h tuiVerbs) editRoots(target string, e protocol.RootsEdit, err error) tea.Cmd {
	if err != nil {
		h.a.cmdresult.Append(ErrorStyle.Render(fmt.Sprintf("%s: %v", cli.RootsEditVerb(e.Op), err)))
		return nil
	}
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render(cli.RootsEditVerb(e.Op) + ": not connected to server"))
		return nil
	}
	return rootsEditCmd(h.a.client, target, e)
}

func (h tuiVerbs) ServerMaint(v verb.ServerMaintAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("server maint: not connected to server"))
		return nil
	}
	return maintCmd(h.a.client, true, "", v.Name, v.Force)
}

func (h tuiVerbs) RunnerUpdate(v verb.RunnerUpdateAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner update: not connected to server"))
		return nil
	}
	return runnerUpdateCmd(h.a.client, v.RunnerID, v.Force)
}

func (h tuiVerbs) ServerDialRunner(v verb.ServerDialRunnerAction) tea.Cmd {
	a := h.a
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render("server dial-runner: not connected to server"))
		return nil
	}
	return DoServerDialRunner(a.client, v.RunnerCID, v.Via)
}

func (h tuiVerbs) ServerLog(v verb.ServerLogAction) tea.Cmd {
	a := h.a
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render("server log: not connected to server"))
		return nil
	}
	opts := cli.HostLogOpts{HasOffset: v.HasOffset, Offset: v.Offset, MaxBytes: v.MaxBytes}
	a.hostLogModal.SetSize(a.width, a.overlayHeight())
	a.hostLogModal.OpenLoading("server", "", opts)
	return DoHostLogServer(a.client, opts)
}

func (h tuiVerbs) RunnerLog(v verb.RunnerLogAction) tea.Cmd {
	a := h.a
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render("runner log: not connected to server"))
		return nil
	}
	opts := cli.HostLogOpts{HasOffset: v.HasOffset, Offset: v.Offset, MaxBytes: v.MaxBytes}
	a.hostLogModal.SetSize(a.width, a.overlayHeight())
	a.hostLogModal.OpenLoading("runner "+v.RunnerID, v.RunnerID, opts)
	return DoHostLogRunner(a.client, v.RunnerID, opts)
}

// Conns opens the connections modal — the same overlay `C` opens, because the
// key and the verb ask the same question. --trsf opens it on the transport
// reading instead, --runner aims that at a runner's own transport and --watch
// sets how often it re-reads.
//
// Not the `trsf` verb further down: that one dumps THIS client's own link to
// the server, out of the transport object in this process. This one is every
// connection the answerer can see, and the answerer can be a runner.
// Overview opens the overview overlay, as V does.
func (h tuiVerbs) Overview(verb.OverviewAction) tea.Cmd { return h.a.openOverview() }

func (h tuiVerbs) Topology(verb.TopologyAction) tea.Cmd { return h.a.openTopology() }

func (h tuiVerbs) Conns(v verb.ConnsAction) tea.Cmd {
	a := h.a
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("conns: not connected"))
		return nil
	}
	a.connsModal.Open()
	a.connsModal.SetSize(a.width, a.overlayHeight())
	if !v.Trsf {
		// --runner / --watch cannot reach here: the declaration's Requires
		// refuses them without --trsf, on every surface at once.
		return DoConnSnapshot(a.client)
	}
	if v.Watch != "" {
		every, err := time.ParseDuration(v.Watch)
		if err != nil || every <= 0 {
			a.cmdresult.Append(ErrorStyle.Render(fmt.Sprintf("conns --watch %q: want a positive duration, e.g. 200ms", v.Watch)))
			return nil
		}
		a.connsModal.SetTrsfEvery(every)
	}
	peer, perr := cli.TrsfPeerFor(v.Runner, v.Client)
	if perr != nil {
		a.cmdresult.Append(ErrorStyle.Render(perr.Error()))
		return nil
	}
	a.connsModal.EnterTrsf(peer)
	// The identity rows are fetched too: 't' switches back to them, and they
	// are what the conns.status subscription keeps current.
	return tea.Batch(DoConnSnapshot(a.client), a.startTrsfPoll())
}

func (h tuiVerbs) ForwardLs(v verb.ForwardLsAction) tea.Cmd {
	a := h.a
	// true: this IS `forward ls` — the text dump is the whole point.
	// TaskFilter was declared for this surface and dropped here, so
	// `forward ls --task <id>` listed every forward.
	filter := ""
	if v.TaskFilter != "" {
		full, errStr := a.resolveTaskIDPrefix(v.TaskFilter)
		if errStr != "" {
			a.cmdresult.Append(ErrorStyle.Render("forward ls: " + errStr))
			return nil
		}
		filter = full
	}
	return DoListForwards(a.client, true, cli.ForwardListQuery{Task: filter, AskEndpoints: v.Drops})
}

func (h tuiVerbs) ForwardKill(v verb.ForwardKillAction) tea.Cmd {
	a := h.a
	// EVERY id, as on the CLI. No task/spec context: the operator supplied
	// bare ids. This killed ForwardIDs[0] and said nothing about the rest,
	// so one declared verb meant two things depending on where it was
	// typed.
	var cmds []tea.Cmd
	for _, id := range v.ForwardIDs {
		cmds = append(cmds, DoKillForward(a.client, id, "", ""))
	}
	return tea.Batch(cmds...)
}

func (h tuiVerbs) ForwardTap(v verb.ForwardTapAction) tea.Cmd {
	a := h.a
	return a.startForwardTap(v)
}

func (h tuiVerbs) FileLs(v verb.FileLsAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return DoFileLs(a.client, full, v.RelPath, mustRoute(v.Route))
}

func (h tuiVerbs) FilePush(v verb.FilePushAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return DoFilePush(a.client, full, v.LocalSrc, v.RemoteDst, v.Recursive, v.Force, v.Parents, mustRoute(v.Route))
}

func (h tuiVerbs) FilePull(v verb.FilePullAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return DoFilePull(a.client, full, v.RemoteSrc, v.LocalDst, v.Recursive, v.Force, mustRoute(v.Route),
		cli.FileTransferRange{Offset: v.Offset, Length: v.Length})
}

func (h tuiVerbs) FileMkdir(v verb.FileMkdirAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return DoFileMkdir(a.client, full, v.RelPath, v.Parents, mustRoute(v.Route))
}

func (h tuiVerbs) FileDelete(v verb.FileDeleteAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return DoFileDelete(a.client, full, v.RelPath, v.Recursive, v.Force, mustRoute(v.Route))
}

func (h tuiVerbs) FileEdit(v verb.FileEditAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	rel := v.RelPath
	return func() tea.Msg { return FileEditRequestMsg{TaskID: full, Rel: rel} }
}

func (h tuiVerbs) FileNew(v verb.FileNewAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	// OpenNew seeds a directory; this caller knows the whole path.
	a.fileEditor.SetSize(a.width, a.overlayHeight())
	a.fileEditor.OpenNew(full, "")
	a.fileEditor.SetName(v.RelPath)
	return nil
}

// --- git ---------------------------------------------------------------
//
// One case with an inner switch became six methods. The declaration already
// fixes the sub-verb (Const "Sub"), so re-deciding it here was a second copy
// of a choice the table had made -- and the copy is where `--max` went
// unread, because the shared prologue built the query from the modal's state.

// gitOpen is everything the six share: resolve the id, open the modal at the
// command line's root, and build the limits the line asked for. Each caller
// then issues the panel queries with ONE content query of its own
// (gitReloadWith): the default diff sent beside a file/show/diff raced it.
func (h tuiVerbs) gitOpen(v verb.GitAction) (full string, limits func(cli.GitQuery) cli.GitQuery, ok bool) {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return "", nil, false
	}
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("git: not connected"))
		return "", nil, false
	}
	// The cmdline route lands in the same modal the G key opens, rather than
	// dumping a diff into the result pane where it cannot be scrolled.
	a.gitModal.Open(full)
	a.gitModal.SetSize(a.width, a.overlayHeight())
	a.gitStatusToContent = v.Sub == "status"
	// Root and submodule come from the command line here, and everything
	// below reads them back off the modal — so the keyboard route and the
	// cmdline route cannot drift apart.
	a.gitModal.SetRoot(v.Subrepo, v.Submodule)
	if v.BaseRev != "" && v.Sub == "diff" {
		a.gitModal.SetBaseRev(v.BaseRev)
	}
	limits = func(q cli.GitQuery) cli.GitQuery {
		if v.Max > 0 {
			q.MaxCommits = uint32(v.Max)
		}
		if v.MaxBytes > 0 {
			q.MaxBytes = uint32(v.MaxBytes)
		}
		return q
	}
	return full, limits, true
}

// GitLog, GitStatus and GitSubrepos are answered by gitReload's three queries.
func (h tuiVerbs) GitLog(v verb.GitAction) tea.Cmd      { return h.gitPanelOnly(v) }
func (h tuiVerbs) GitStatus(v verb.GitAction) tea.Cmd   { return h.gitPanelOnly(v) }
func (h tuiVerbs) GitSubrepos(v verb.GitAction) tea.Cmd { return h.gitPanelOnly(v) }

func (h tuiVerbs) gitPanelOnly(v verb.GitAction) tea.Cmd {
	full, limits, ok := h.gitOpen(v)
	if !ok {
		return nil
	}
	return h.a.gitReload(full, limits)
}

func (h tuiVerbs) GitFile(v verb.GitAction) tea.Cmd {
	full, limits, ok := h.gitOpen(v)
	if !ok {
		return nil
	}
	q := limits(h.a.gitModal.Query())
	q.Path = v.Path
	switch {
	case v.TargetRev != "":
		q.Target = protocol.GitDiffTarget_Rev
		q.TargetRev = v.TargetRev
	case v.Staged:
		q.Target = protocol.GitDiffTarget_Index
	default:
		q.Target = protocol.GitDiffTarget_Worktree
	}
	// Leaving the file view goes back to the default diff.
	h.a.gitModal.RecordContentQuery(h.a.gitDefaultDiff(limits))
	return h.a.gitReloadWith(full, limits, DoGitFile(h.a.client, full, q))
}

func (h tuiVerbs) GitShow(v verb.GitAction) tea.Cmd {
	full, limits, ok := h.gitOpen(v)
	if !ok {
		return nil
	}
	q := limits(h.a.gitModal.Query())
	q.BaseRev = v.BaseRev
	q.Path = v.Path
	q.Kind = protocol.GitQueryKind_Show
	h.a.gitModal.RecordContentQuery(q)
	return h.a.gitReloadWith(full, limits, DoGitShow(h.a.client, full, q))
}

func (h tuiVerbs) GitDiff(v verb.GitAction) tea.Cmd {
	full, limits, ok := h.gitOpen(v)
	if !ok {
		return nil
	}
	q := limits(h.a.gitModal.Query())
	q.BaseRev = v.BaseRev
	q.TargetRev = v.TargetRev
	q.Path = v.Path
	q.Target = protocol.GitDiffTarget_Worktree
	switch {
	case v.Staged:
		q.Target = protocol.GitDiffTarget_Index
	case v.TargetRev != "":
		q.Target = protocol.GitDiffTarget_Rev
	}
	q.Kind = protocol.GitQueryKind_Diff
	h.a.gitModal.RecordContentQuery(q)
	return h.a.gitReloadWith(full, limits, DoGitDiff(h.a.client, full, q))
}

// --- exec --------------------------------------------------------------

func (h tuiVerbs) Exec(v verb.ExecRunAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render("exec: " + errStr))
		return nil
	}
	what := execArgvLabel(v.Argv)
	if v.Action != "" {
		what = "action " + v.Action
	}
	a.cmdresult.Append(fmt.Sprintf("exec %s: %s …", pfShortID(full), what))
	return DoExecRun(a.client, full, v.Argv, ExecRunFlags{Shell: v.Shell, SshdParent: v.SshdParent, Host: v.Host, Action: v.Action, Values: v.Values}, a.program)
}

func (h tuiVerbs) ExecLs(v verb.ExecRunAction) tea.Cmd {
	a := h.a
	// TaskFilter, not TaskID: `exec ls --task <id>` NARROWS a listing, where
	// every other exec verb's id names the task to act on.
	filter := ""
	if v.TaskFilter != "" {
		full, errStr := a.resolveTaskIDPrefix(v.TaskFilter)
		if errStr != "" {
			a.cmdresult.Append(ErrorStyle.Render("exec ls: " + errStr))
			return nil
		}
		filter = full
	}
	// true: this is the cmdline verb, so its text belongs in the result pane.
	return DoExecRunList(a.client, filter, true)
}

func (h tuiVerbs) ExecKill(v verb.ExecRunAction) tea.Cmd {
	var cmds []tea.Cmd
	for _, id := range v.ExecIDs {
		cmds = append(cmds, DoExecRunKill(h.a.client, id))
	}
	return tea.Batch(cmds...)
}

func (h tuiVerbs) ExecTap(v verb.ExecTapAction) tea.Cmd {
	return h.a.startExecTap(v)
}

// --- spawn -------------------------------------------------------------
//
// Three verbs, one action, and the Kind the declaration fixes. The prologue
// (repo default, caps resolution, the authority half) is what they share; the
// call they end in is what they do not.

func (h tuiVerbs) spawnPrologue(v verb.SpawnAction) (repo string, auth Authority, capsOverride bool) {
	a := h.a
	repo = v.Repo
	if repo == "" {
		repo = a.defaultRepo
	}
	caps, capsOverride := a.resolveSpawnCaps(v.Caps, v.ResumeTaskID != "")
	return repo, a.spawnAuthority(v, caps), capsOverride
}

func (h tuiVerbs) SessionNew(v verb.SpawnAction) tea.Cmd {
	a := h.a
	repo, auth, capsOverride := h.spawnPrologue(v)
	sel := cli.SelectorOpts{Host: v.Host, Runner: v.Runner, IP: v.IP}
	if v.X11 {
		n, ok := a.pickX11Display(int(v.X11Display))
		if !ok {
			a.cmdresult.Append(ErrorStyle.Render(fmt.Sprintf("x11: no free display number from %d to %d in this TUI", v.X11Display, x11DisplayMax)))
			return nil
		}
		fid := a.allocForwardID()
		return openX11Session(a.client, repo, sel, false, v.ExtraArgs, v.ResumeTaskID, n, fid, a.program, auth, capsOverride, v.ResumeConversation, v.Exact, v.Agent, spawnRunMode(v), v.Render)
	}
	if v.Detach || v.Background {
		return startDetachedWithRetry(a.client, repo, sel, v.ExtraArgs, v.ResumeTaskID, auth, capsOverride, v.ResumeConversation, v.Exact, v.Agent, TermSize{Rows: uint16(a.height), Cols: uint16(a.width)}, v.Stream, spawnRunMode(v))
	}
	// Stream without Detach cannot reach here: the declaration refuses it.
	return openAttachedSession(a.client, repo, sel, v.ExtraArgs, v.ResumeTaskID, auth, capsOverride, v.ResumeConversation, v.Exact, v.Agent, spawnRunMode(v), v.Render)
}

// --- session -----------------------------------------------------------
//
// Eleven verbs shared one action and one inner switch. `session attach <id>
// --view` answered "too many arguments" on the one surface where --view is
// declared, because five of these were TUI-local action types with five
// hand-written parsers before the migration.

// sessionTask resolves the id every one of these needs but `ls`.
func (h tuiVerbs) sessionTask(v verb.SessionAction) (string, bool) {
	full, errStr := h.a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		h.a.cmdresult.Append(ErrorStyle.Render(errStr))
		return "", false
	}
	return full, true
}

func (h tuiVerbs) SessionLs(v verb.SessionAction) tea.Cmd { return DoSessionList(h.a.client) }

func (h tuiVerbs) SessionAttach(v verb.SessionAction) tea.Cmd {
	full, ok := h.sessionTask(v)
	if !ok {
		return nil
	}
	mode := protocol.AttachMode_Control
	if v.View {
		mode = protocol.AttachMode_View
	}
	return attachSession(h.a.client, full, mode, cli.ReplayFor(v.NoScrollback || h.a.lowBandwidthNow(), 0), v.Render)
}

func (h tuiVerbs) SessionMode(v verb.SessionAction) tea.Cmd {
	full, ok := h.sessionTask(v)
	if !ok {
		return nil
	}
	background, err := verb.ParseRunModeWord(v.Mode)
	if err != nil {
		h.a.cmdresult.Append(ErrorStyle.Render(err.Error()))
		return nil
	}
	var cond *protocol.BackgroundConditions
	if background {
		turnEnd, err := verb.ParseTurnEnd(v.TurnEnd)
		if err != nil {
			h.a.cmdresult.Append(ErrorStyle.Render(err.Error()))
			return nil
		}
		cond = cli.RunModeFlags{Deadline: v.Deadline, Quiet: v.QuietFor, Blocked: v.BlockedFor, TurnEnd: turnEnd}.Conditions()
	}
	return DoSessionMode(h.a.client, full, background, cond)
}

// SessionRename runs on the long-lived client (pitfall 3); the result line
// names the target and the new name.
func (h tuiVerbs) SessionRename(v verb.SessionRenameAction) tea.Cmd {
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("session rename: not connected to server"))
		return nil
	}
	return DoRecord(h.a.client, "session rename", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.TaskRenameWith(ctx, c, v.TaskID, v.Name, out)
	})
}

func (h tuiVerbs) SessionKill(v verb.SessionAction) tea.Cmd {
	full, ok := h.sessionTask(v)
	if !ok {
		return nil
	}
	return DoCancel(h.a.client, v.TaskID, full)
}

func (h tuiVerbs) SessionStreamAttach(v verb.SessionAction) tea.Cmd {
	full, ok := h.sessionTask(v)
	if !ok {
		return nil
	}
	// The chat IS the TUI's follower for this kind: it reads the stream the
	// CLI's `session stream attach` reads; there is no task log (A3).
	return h.a.openChat(full, cli.ReplayFor(v.NoScrollback || h.a.lowBandwidthNow(), 0))
}

func (h tuiVerbs) SessionStreamTurn(v verb.SessionAction) tea.Cmd      { return h.streamWrite(v) }
func (h tuiVerbs) SessionStreamApprove(v verb.SessionAction) tea.Cmd   { return h.streamWrite(v) }
func (h tuiVerbs) SessionStreamAnswer(v verb.SessionAction) tea.Cmd    { return h.streamWrite(v) }
func (h tuiVerbs) SessionStreamInterrupt(v verb.SessionAction) tea.Cmd { return h.streamWrite(v) }
func (h tuiVerbs) SessionStreamFinish(v verb.SessionAction) tea.Cmd    { return h.streamWrite(v) }

func (h tuiVerbs) streamWrite(v verb.SessionAction) tea.Cmd {
	full, ok := h.sessionTask(v)
	if !ok {
		return nil
	}
	return DoStreamWrite(h.a.client, v, full)
}

func (h tuiVerbs) SessionAwaitIdle(v verb.SessionAction) tea.Cmd {
	a := h.a
	full, ok := h.sessionTask(v)
	if !ok {
		return nil
	}
	signal, err := protocol.ParseAwaitIdleSignal(v.Signal)
	if err != nil {
		a.cmdresult.Append("await-idle: " + err.Error())
		return nil
	}
	sink := protocol.AwaitSink_Reply
	switch {
	case v.Notify:
		sink = protocol.AwaitSink_Notify
	case v.Topic != "":
		sink = protocol.AwaitSink_Board
	}
	if sink == protocol.AwaitSink_Reply {
		a.cmdresult.Append(fmt.Sprintf("await-idle %s: watching (result lands here when the session goes idle)…", shortTaskID(full)))
	}
	// appCtx, not a round-trip timeout: the reply sink long-polls until the
	// session actually goes idle. The cmd goroutine carries it; the UI stays
	// interactive meanwhile.
	return DoAwaitIdle(a.appCtx, a.client, full, uint32(v.ThresholdMs), sink, v.Topic, signal)
}

func (h tuiVerbs) SessionAwaitIdleLs(v verb.SessionAction) tea.Cmd {
	a := h.a
	// TaskFilter narrows a listing, as `exec ls --task` does.
	filter := ""
	if v.TaskFilter != "" {
		full, errStr := a.resolveTaskIDPrefix(v.TaskFilter)
		if errStr != "" {
			a.cmdresult.Append(ErrorStyle.Render("await-idle ls: " + errStr))
			return nil
		}
		filter = full
	}
	idle := protocol.AwaitCondition_Idle
	return DoIdleWatcherList(a.client, filter, true, &idle)
}

// AwaitProgress arms a progress watcher. The baseline is the row's current
// progress_at, so a line the operator has not seen yet fires at once.
func (h tuiVerbs) AwaitProgress(v verb.AwaitProgressAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	sink := protocol.AwaitSink_Reply
	switch {
	case v.Notify:
		sink = protocol.AwaitSink_Notify
	case v.Topic != "":
		sink = protocol.AwaitSink_Board
	}
	if sink == protocol.AwaitSink_Reply {
		a.cmdresult.Append(fmt.Sprintf("await-progress %s: watching (result lands here on the next progress line)…", shortTaskID(full)))
	}
	return DoAwaitProgress(a.appCtx, a.client, full, uint64(v.Since), sink, v.Topic)
}

func (h tuiVerbs) AwaitProgressLs(v verb.AwaitProgressAction) tea.Cmd {
	a := h.a
	filter := ""
	if v.TaskFilter != "" {
		full, errStr := a.resolveTaskIDPrefix(v.TaskFilter)
		if errStr != "" {
			a.cmdresult.Append(ErrorStyle.Render("await-progress ls: " + errStr))
			return nil
		}
		filter = full
	}
	progress := protocol.AwaitCondition_Progress
	return DoIdleWatcherList(a.client, filter, true, &progress)
}

func (h tuiVerbs) AwaitProgressKill(v verb.AwaitProgressAction) tea.Cmd {
	return h.SessionAwaitIdleKill(verb.SessionAction{WatcherIDs: v.WatcherIDs})
}

func (h tuiVerbs) SessionAwaitIdleKill(v verb.SessionAction) tea.Cmd {
	var cmds []tea.Cmd
	for _, id := range v.WatcherIDs {
		cmds = append(cmds, DoIdleWatcherKill(h.a.client, id))
	}
	return tea.Batch(cmds...)
}

// --- ssh-gateway and workspace -----------------------------------------
//
// Both still route through one helper each, because their inner switches are
// the BODIES rather than a choice the declaration already made -- each branch
// is a different operation on this process's own state. What the split buys
// here is that the method exists at all, so a new sub-verb in the table
// cannot be dispatched to nothing.

func (h tuiVerbs) SshGatewayStart(v verb.SSHGatewayAction) tea.Cmd { return h.a.runSSHGatewayAction(v) }
func (h tuiVerbs) SshGatewayStop(v verb.SSHGatewayAction) tea.Cmd  { return h.a.runSSHGatewayAction(v) }
func (h tuiVerbs) SshGatewayStatus(v verb.SSHGatewayAction) tea.Cmd {
	return h.a.runSSHGatewayAction(v)
}

func (h tuiVerbs) WorkspaceSave(v verb.WorkspaceAction) tea.Cmd   { return h.a.runWorkspaceAction(v) }
func (h tuiVerbs) WorkspaceRm(v verb.WorkspaceAction) tea.Cmd     { return h.a.runWorkspaceAction(v) }
func (h tuiVerbs) WorkspaceLs(v verb.WorkspaceAction) tea.Cmd     { return h.a.runWorkspaceAction(v) }
func (h tuiVerbs) WorkspaceShow(v verb.WorkspaceAction) tea.Cmd   { return h.a.runWorkspaceAction(v) }
func (h tuiVerbs) WorkspaceApply(v verb.WorkspaceAction) tea.Cmd  { return h.a.runWorkspaceAction(v) }
func (h tuiVerbs) WorkspaceDetach(v verb.WorkspaceAction) tea.Cmd { return h.a.runWorkspaceAction(v) }
func (h tuiVerbs) WorkspaceForwardAdd(v verb.WorkspaceAction) tea.Cmd {
	return h.a.runWorkspaceAction(v)
}
func (h tuiVerbs) WorkspaceForwardRm(v verb.WorkspaceAction) tea.Cmd {
	return h.a.runWorkspaceAction(v)
}
func (h tuiVerbs) WorkspacePush(v verb.WorkspaceAction) tea.Cmd   { return h.a.runWorkspaceAction(v) }
func (h tuiVerbs) WorkspacePull(v verb.WorkspaceAction) tea.Cmd   { return h.a.runWorkspaceAction(v) }
func (h tuiVerbs) WorkspaceRename(v verb.WorkspaceAction) tea.Cmd { return h.a.runWorkspaceAction(v) }

// --- the screen-state family -------------------------------------------
//
// clear / quit / help / refresh / trsf / diag / repo. They were the TUI's
// hand-written switch, kept out of the table on the grounds that only this
// surface has them -- but "only this surface" is what Surfaces says, and
// every verb here already has a surface-local BODY. What they got by staying
// out was a second parse, a second name list in the help test, and no way for
// anything else to know the words exist.
//
// One ScreenAction carries all of them, keyed by a declared Const, so the
// generated dispatcher routes on a value the table fixes rather than on a
// type each file spells for itself.

func (h tuiVerbs) Clear(v verb.ScreenAction) tea.Cmd {
	a := h.a
	a.cmdresult.Clear()
	return nil
}

// Quit also answers `exit`: two declared paths, one Const, one method.
func (h tuiVerbs) Quit(v verb.ScreenAction) tea.Cmd {
	a := h.a
	return a.quit()
}

func (h tuiVerbs) Help(v verb.ScreenAction) tea.Cmd {
	a := h.a
	a.help.Open(helpCommands, a.focus, strings.Join(v.Words, " "))
	return nil
}

// Refresh also answers `sync`.
func (h tuiVerbs) Refresh(v verb.ScreenAction) tea.Cmd {
	a := h.a
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("refresh: not connected"))
		return nil
	}
	a.cmdresult.Append("refreshing snapshot…")
	return a.refreshSnapshot()
}

// Reconnect forces the client↔server link to re-dial NOW instead of waiting out
// a dead path's idle timeout (a dropped UDP route can hang for tens of seconds
// before the transport gives up). It closes the current connection's PEER only —
// not the *Client — so PersistLoop's watcher sees Peer().Done() fire, tears the
// iteration down and re-dials on its own; the normal ConnectionMsg flow then
// repaints the badge and re-runs the subscriptions. Closing the *Client here
// instead would double with the loop's own h.Close() on teardown.
func (h tuiVerbs) Reconnect(v verb.ScreenAction) tea.Cmd {
	a := h.a
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("reconnect: not connected"))
		return nil
	}
	a.cmdresult.Append("reconnecting…")
	client := a.client
	return func() tea.Msg {
		client.Peer().Close()
		return nil
	}
}

func (h tuiVerbs) Trsf(v verb.ScreenAction) tea.Cmd {
	a := h.a
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("trsf: not connected"))
		return nil
	}
	st := a.client.Transport().GetInternalState()
	if st == nil {
		a.cmdresult.Append(WarnStyle.Render("trsf: no internal state"))
		return nil
	}
	a.cmdresult.Append(OKStyle.Render("trsf internal state (client↔server):"))
	a.cmdresult.Append(fmt.Sprintf("  streams: send=%d recv=%d   mtu=%d", st.ActiveSendStreams, st.ActiveReceiveStreams, st.CurrentMTU))
	a.cmdresult.Append(fmt.Sprintf("  queues: send=%d recv=%d   triggers: sendAction=%d updateWin=%d cancel=%d",
		st.SendQueueLength, st.ReceiveQueueLength, st.SendActionCount, st.UpdateWindowCount, st.CancelStreamCount))
	a.cmdresult.Append(fmt.Sprintf("  cc: inflight=%dB cwnd=%dB rtt=%v (var %v, min %v) sentPkts=%d",
		st.BytesInFlight, st.CongestionWindow, st.SmoothedRTT, st.RTTVariance, st.MinRTT, len(st.SentPackets)))
	// rtt - min is queueing delay. The window's own drain time can BE the srtt,
	// and then cwnd/srtt equals the delivered rate for any cwnd and says
	// nothing; this is the reading that tells those apart.
	//
	// Gated on MinRTTValid and never on the value: a host whose clock is coarser
	// than the path measures a legitimate zero, and `> 0` reported that as if
	// nothing had been measured. Same bug as the wire projection had, one
	// surface over.
	if st.MinRTTValid && st.SmoothedRTT > st.MinRTT {
		a.cmdresult.Append(fmt.Sprintf("  queue: %v of the round trip is queueing delay", st.SmoothedRTT-st.MinRTT))
	} else if !st.MinRTTValid {
		a.cmdresult.Append("  queue: unknown — no round trip this clock could resolve")
	}
	// spurious counts packets given up on and then acked: those cuts to
	// the window were taken on nothing.
	a.cmdresult.Append(fmt.Sprintf("  loss: events=%d packets=%d spurious=%d",
		st.Loss.Events, st.Loss.Packets, st.Loss.Spurious))
	// Only meaningful as a delta between two dumps: frozen = the run loop
	// is blocked (nothing is demuxed, so no stream ever becomes visible),
	// exploding = busy-spin, advancing slowly = congestion-blocked.
	a.cmdresult.Append(fmt.Sprintf("  loop: iterations=%d (run `trsf` twice — the delta is the signal)", st.LoopIterations))
	// What the loop is WAITING for, which the iteration count alone cannot say.
	// blocks counts parks ENTERED; blocked includes the park in progress, so a
	// loop still parked keeps accruing. timer vs send vs the remainder names
	// the CHANNEL that ended each park, and armedPacer splits the first because
	// the pacer's floor is 1ms and loss detection's is not.
	a.cmdresult.Append(fmt.Sprintf("  waits: blocked=%v blocks=%d timer=%d send=%d peer=%d armedPacer=%d",
		time.Duration(st.BlockedNs), st.Blocks, st.WakeTimer, st.WakeSend,
		st.Blocks-st.WakeTimer-st.WakeSend, st.ArmedPacer))
	// The send channel is many-to-one, so the wake above cannot say WHY it
	// fired. These count the pushes where each is made: app means the transport
	// was waiting on its caller, ack means the window was the constraint, self
	// means it was cycling and not waiting at all. Event counts -- they do not
	// sum to blocks.
	a.cmdresult.Append(fmt.Sprintf("  sendPush: app=%d ack=%d self=%d cwnd=%d loss=%d other=%d",
		st.SendPushApp, st.SendPushACK, st.SendPushSelf, st.SendPushCwnd,
		st.SendPushLoss, st.SendPushOther))
	return nil
}

func (h tuiVerbs) Diag(v verb.ScreenAction) tea.Cmd {
	a := h.a
	// Bare `diag` toggles; `diag on` / `diag off` assert. The declaration
	// restricts the word to on|off (Arg.OneOfArg), so a third one is refused
	// at the parse instead of silently toggling.
	want := !GridDiagEnabled()
	if v.Arg != "" {
		want = v.Arg == "on"
	}
	// Report the state that was actually SET, not the one requested: the two
	// can only differ if this ever stops being a plain assignment, and a
	// result line that echoes the request cannot say so.
	if SetGridDiag(want) {
		a.cmdresult.Append(OKStyle.Render("grid diag: on — panes show rx/rate/size on their first row"))
	} else {
		a.cmdresult.Append(OKStyle.Render("grid diag: off"))
	}
	return nil
}

// Display shows or sets DISPLAY for this TUI process, which its X11 opens
// read (D and `session new --x11`). A value is checked the way D checks one
// before it is set; nothing outside this process changes.
func (h tuiVerbs) Display(v verb.ScreenAction) tea.Cmd {
	a := h.a
	if v.Arg == "" {
		cur := os.Getenv("DISPLAY")
		if cur == "" {
			cur = "(unset; on Windows D looks for an X server on localhost:6000-6009)"
		}
		a.cmdresult.Append("display: DISPLAY=" + cur)
		return nil
	}
	if err := cli.CheckX11Display(v.Arg); err != nil {
		a.cmdresult.Append(ErrorStyle.Render(fmt.Sprintf("display %s: %v", v.Arg, err)))
		return nil
	}
	_ = os.Setenv("DISPLAY", v.Arg)
	a.cmdresult.Append(fmt.Sprintf("display: DISPLAY=%s for this TUI's X11 opens (this process only)", v.Arg))
	return nil
}

func (h tuiVerbs) Repo(v verb.ScreenAction) tea.Cmd {
	a := h.a
	// The repo string is treated as an opaque identifier — server
	// matches it byte-for-byte against runner-registered AllowedRoots.
	// We cannot filepath.Abs() here because the TUI host and runner
	// host may have different OSes (e.g. Windows TUI + Linux runner),
	// where local Abs would mangle a valid runner path into a
	// meaningless drive-prefixed one.
	path := v.Arg
	hasRunner := false
outer:
	for _, r := range a.runnersSnapshot {
		for _, root := range r.AllowedRoots {
			if string(root.Path) == path {
				hasRunner = true
				break outer
			}
		}
	}
	if !hasRunner {
		a.cmdresult.Append(WarnStyle.Render(fmt.Sprintf("repo: no runner currently registered for %s — session opens will fail with NoRunnerForRepo until one connects", path)))
	}
	a.defaultRepo = path
	a.cmdresult.Append(fmt.Sprintf("default repo set to %s", path))
	return nil
}

// --- the session's authority defaults -----------------------------------

// Caps prints the capability catalog: every grantable capability with the
// sentence describing what it actually gates, plus the scope grammar.
//
// It was `harness-cli caps` alone. An operator picking chips in this surface
// had the NAMES and none of the sentences, which is how `forward_tap` reads
// as "part of forwarding" rather than "reads the cleartext crossing it".
func (h tuiVerbs) Caps(v verb.CatalogAction) tea.Cmd {
	a := h.a
	var buf strings.Builder
	if err := verb.WriteCaps(&buf, v.JSON); err != nil {
		a.cmdresult.Append(ErrorStyle.Render("caps: " + err.Error()))
		return nil
	}
	for _, l := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
		a.cmdresult.Append(l)
	}
	return nil
}

// CapsAudit opens the caps audit modal; --all / --empty / --cap set its
// starting toggles and the expanded bit.
func (h tuiVerbs) CapsAudit(v verb.CapsAuditAction) tea.Cmd {
	var focus protocol.Capability
	if v.Cap != "" {
		focus, _ = verb.ParseCaps(v.Cap) // Validate already proved it one bit
	}
	// A named bit is shown even with no holder, as the CLI shows it.
	return h.a.openCapsAudit(v.All, v.Empty || focus != 0, focus)
}

// CapsReach prints `caps reach` for one task into the command output, over
// the listing this session already holds; --around opens the influence screen.
func (h tuiVerbs) CapsReach(v verb.CapsReachAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	var focus protocol.Capability
	if v.Cap != "" {
		focus, _ = verb.ParseCaps(v.Cap) // Validate already proved it one bit
	}
	if v.Around {
		return a.openInfluence(full, focus)
	}
	// The aged listing, as every view reads it, so granter=… (age) advances
	// between snapshots.
	r, err := cli.BuildReachReport(a.auditTasks(), full, focus, listingComplete())
	if err != nil {
		a.cmdresult.Append(ErrorStyle.Render(err.Error()))
		return nil
	}
	var b strings.Builder
	_ = cli.WriteReachReport(&b, r, cli.ReachFormatOf(false, v.Tree, false))
	for _, l := range strings.Split(strings.TrimRight(b.String(), "\n"), "\n") {
		a.cmdresult.Append(l)
	}
	return nil
}

func (h tuiVerbs) CapsWhatIf(v verb.CapsWhatIfAction) tea.Cmd {
	a := h.a
	full, errStr := a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	v.TaskID = full
	if v.ParentID != "" {
		if v.ParentID, errStr = a.resolveTaskIDPrefix(v.ParentID); errStr != "" {
			a.cmdresult.Append(ErrorStyle.Render(errStr))
			return nil
		}
	}
	var r cli.WhatIfReport
	change, err := cli.WhatIfChangeAs(v, cli.WhatIfActor())
	if err == nil {
		r, err = cli.BuildWhatIf(a.auditTasks(), change)
	}
	if err != nil {
		a.cmdresult.Append(ErrorStyle.Render(err.Error()))
		return nil
	}
	kind, _ := connauth.EffectiveCaller()
	r.Partial = kind.ActsAsTask()
	var b strings.Builder
	_ = cli.WriteWhatIf(&b, r, false)
	for _, l := range strings.Split(strings.TrimRight(b.String(), "\n"), "\n") {
		a.cmdresult.Append(l)
	}
	return nil
}

// CapsSetDefaults sets what a spawn from THIS session carries when its own
// line names no --caps / --scope. Also answers the shorter `scope`.
//
// Naming nothing opens the picker rather than printing: the picker shows the
// current value AND edits it, so "show me" and "change it" are one door. The
// flags exist for the half of the time the operator already knows the mask.
func (h tuiVerbs) CapsSetDefaults(v verb.SetDefaultsAction) tea.Cmd {
	a := h.a
	if v.Caps == nil && v.Scope == nil && v.Overrides == nil && v.DelegateCaps == nil && v.DelegateScope == nil &&
		v.SpawnDepth == nil && v.MaxDescendants == nil {
		a.authorityPicker.SetSize(a.width, a.overlayHeight())
		a.authorityPicker.OpenSession(a.authority(), a.tasks.Rows())
		if a.client != nil {
			return DoActionViews(a.client, "picker")
		}
		return nil
	}
	if v.SpawnDepth != nil {
		a.sessionSpawnDepth = *v.SpawnDepth
		a.cmdresult.Append(OKStyle.Render("spawn-depth set: ") + authority.LimitLabel(a.sessionSpawnDepth))
	}
	if v.MaxDescendants != nil {
		a.sessionMaxDescendants = *v.MaxDescendants
		a.cmdresult.Append(OKStyle.Render("max-descendants set: ") + authority.LimitLabel(a.sessionMaxDescendants))
	}
	if v.DelegateCaps != nil {
		a.sessionDelegateCaps = *v.DelegateCaps
		a.cmdresult.Append(OKStyle.Render("delegate set: ") + capsLabel(a.sessionDelegateCaps))
	}
	if v.DelegateScope != nil {
		a.sessionDelegateScope = *v.DelegateScope
		a.cmdresult.Append(OKStyle.Render("delegate-scope set: ") + cli.ScopeLabel(a.sessionDelegateScope))
	}
	if v.Caps != nil {
		a.sessionCaps = *v.Caps
		a.cmdresult.Append(OKStyle.Render("caps set: ") + capsLabel(a.sessionCaps))
	}
	if v.Scope != nil {
		a.sessionScope = *v.Scope
		// Overrides travel WITH the scope they narrow: a --scope-for without
		// --scope is refused at the parse, so a call that carries a base is
		// the only one that can replace the narrowings under it. Clearing
		// them here is what keeps a stale narrowing from surviving onto a
		// base it was never written against.
		a.sessionOverrides = v.Overrides
		// Their condition bodies go with them: a body left from the picker
		// would mark (or refuse, naming flags nobody typed) the new ones.
		a.sessionGrantConditions = nil
		label := cli.ScopeLabel(a.sessionScope)
		if ov := cli.OverridesLabel(a.sessionOverrides); ov != "" {
			label += " +" + ov
		}
		a.cmdresult.Append(OKStyle.Render("scope set: ") + label)
	}
	return nil
}

// mustRoute parses the verb's route word for the TUI's command line. A typo
// takes the default rather than aborting the keystroke, and says so -- the
// alternative is a cmdline that swallows the line with no output.
func mustRoute(s string) protocol.DataPlaneRoute {
	r, err := verb.ParseDataPlaneRoute(s)
	if err != nil {
		return protocol.DataPlaneRoute_Splice
	}
	return r
}

// spawnRunMode is a `session new` line's run-mode flags (pillar A spec,
// A-D15); an unparsable --turn-end was already refused by the declaration.
func spawnRunMode(v verb.SpawnAction) cli.RunModeFlags {
	turnEnd, _ := verb.ParseTurnEnd(v.TurnEnd)
	return cli.RunModeFlags{
		Background: v.Background, Foreground: v.Foreground, Prompt: v.Prompt,
		Deadline: v.Deadline, Quiet: v.QuietFor, Blocked: v.BlockedFor, QueueTimeout: v.QueueTimeout,
		TurnEnd: turnEnd, RecordSet: v.Record || v.NoRecord, Record: v.Record, Oneshot: v.Oneshot,
		PtySet: v.Pty || v.NoPty, Pty: v.Pty,
		WorktreeSet: v.Worktree || v.NoWorktree, Worktree: v.Worktree,
		InjectSet: v.Inject || v.NoInject, Inject: v.Inject,
	}
}

// --- PTY records (pillar A spec, A1) -----------------------------------------

// recordCmd resolves a typed task-id prefix in a record ref, then runs fn.
func (h tuiVerbs) recordCmd(verbName string, fn func(ctx context.Context, c *cli.Client, out io.Writer) error) tea.Cmd {
	a := h.a
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render(verbName + ": not connected to server"))
		return nil
	}
	return DoRecord(a.client, verbName, fn)
}

// resolveRecordRef turns `<prefix>[#n]` into `<full-id>[#n]`.
func (h tuiVerbs) resolveRecordRef(ref string) (string, bool) {
	id, run, hasRun := strings.Cut(ref, "#")
	full, errStr := h.a.resolveTaskIDPrefix(id)
	if errStr != "" {
		h.a.cmdresult.Append(ErrorStyle.Render(errStr))
		return "", false
	}
	if hasRun {
		return full + "#" + run, true
	}
	return full, true
}

func (h tuiVerbs) RecordLs(v verb.RecordLsAction) tea.Cmd {
	task := ""
	if v.TaskID != "" {
		full, ok := h.resolveRecordRef(v.TaskID)
		if !ok {
			return nil
		}
		task = full
	}
	return h.recordCmd("record ls", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.RecordLsWith(ctx, c, task, out)
	})
}

// RecordGet needs -o here for raw and asciicast: raw terminal bytes written
// into the results pane would draw into the TUI itself. --format text holds no
// escape sequence, so without -o it is printed in the pane.
func (h tuiVerbs) RecordGet(v verb.RecordGetAction) tea.Cmd {
	if v.Output == "" && v.Format != "text" {
		h.a.cmdresult.Append(ErrorStyle.Render("record get: give -o <file>, or --format text — a record's raw bytes would draw over the TUI"))
		return nil
	}
	ref, ok := h.resolveRecordRef(v.Ref)
	if !ok {
		return nil
	}
	return h.recordCmd("record get", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		if v.Output == "" {
			return cli.RecordGetWith(ctx, c, ref, v.Format, !v.WithoutSynth, int(v.Tail), out)
		}
		f, err := os.Create(v.Output)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := cli.RecordGetWith(ctx, c, ref, v.Format, !v.WithoutSynth, int(v.Tail), f); err != nil {
			return err
		}
		fmt.Fprintf(out, "record get: %s written to %s", ref, v.Output)
		return nil
	})
}

func (h tuiVerbs) RecordRm(v verb.RecordRmAction) tea.Cmd {
	ref, ok := h.resolveRecordRef(v.Ref)
	if !ok {
		return nil
	}
	if err := cli.CheckRecordRm(ref, v.AllRuns); err != nil {
		h.a.cmdresult.Append(ErrorStyle.Render(err.Error()))
		return nil
	}
	return h.recordCmd("record rm", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.RecordRmWith(ctx, c, ref, v.AllRuns, out)
	})
}

func (h tuiVerbs) RecordKeep(v verb.RecordKeepAction) tea.Cmd {
	ref, ok := h.resolveRecordRef(v.Ref)
	if !ok {
		return nil
	}
	return h.recordCmd("record keep", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.RecordKeepWith(ctx, c, ref, v.Forever, v.For, out)
	})
}

// --- Agent transcripts (pillar B) ---------------------------------------------

func (h tuiVerbs) TranscriptLs(v verb.TranscriptLsAction) tea.Cmd {
	full, errStr := h.a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		h.a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return h.recordCmd("transcript ls", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.TranscriptLsWith(ctx, c, full, v.Session, out)
	})
}

// TranscriptTime prints where a session's time went into the results pane
// (issue 8e590833); its text is the CLI's, control characters dropped.
func (h tuiVerbs) TranscriptTime(v verb.TranscriptTimeAction) tea.Cmd {
	full, errStr := h.a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		h.a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return h.recordCmd("transcript time", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.TranscriptTimeWith(ctx, c, full, v.Session, v.Top, false, out)
	})
}

// TranscriptUsage prints the tokens a task used into the results pane.
func (h tuiVerbs) TranscriptUsage(v verb.TranscriptUsageAction) tea.Cmd {
	full, errStr := h.a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		h.a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return h.recordCmd("transcript usage", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.TranscriptUsageWith(ctx, c, full, v.Session, false, out)
	})
}

// TranscriptGet needs -o here: a transcript's bytes (or a tar) written into
// the results pane would draw into the TUI itself. -o is written through
// cli.TranscriptToFile, as on the CLI. The last entries (--last, or no
// session) are text and go to the results pane, with their control
// characters dropped (cli.RenderTranscriptMessages), so -o is optional there.
func (h tuiVerbs) TranscriptGet(v verb.TranscriptGetAction) tea.Cmd {
	if last, ok, err := cli.TranscriptLastMode(v.Last, v.Session, v.File, v.Roles); ok || err != nil {
		if err != nil {
			h.a.cmdresult.Append(ErrorStyle.Render(err.Error()))
			return nil
		}
		full, errStr := h.a.resolveTaskIDPrefix(v.TaskID)
		if errStr != "" {
			h.a.cmdresult.Append(ErrorStyle.Render(errStr))
			return nil
		}
		return h.recordCmd("transcript get", func(ctx context.Context, c *cli.Client, out io.Writer) error {
			if v.Output == "" {
				return cli.TranscriptLastWith(ctx, c, full, v.Session, last, v.Roles, out)
			}
			err := cli.TranscriptToFile(v.Output, func(w io.Writer) error {
				return cli.TranscriptLastWith(ctx, c, full, v.Session, last, v.Roles, w)
			})
			if err == nil {
				fmt.Fprintf(out, "transcript get --last: written to %s\n", v.Output)
			}
			return err
		})
	}
	if v.Output == "" {
		h.a.cmdresult.Append(ErrorStyle.Render("transcript get: give -o <file> — a transcript's bytes would draw over the TUI"))
		return nil
	}
	full, errStr := h.a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		h.a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	a := h.a
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render("transcript get: not connected to server"))
		return nil
	}
	c := a.client
	return func() tea.Msg {
		// No overall bound: a whole session's tar may take long to come, and
		// the answer itself is bounded inside the client.
		var note string
		err := cli.TranscriptToFile(v.Output, func(w io.Writer) error {
			var err error
			note, err = cli.TranscriptGetWith(context.Background(), c, full, v.Session, v.File, w)
			return err
		})
		what := v.Session
		if v.File != "" {
			what += "/" + v.File
		}
		text := "transcript get: " + what + " written to " + v.Output
		if note != "" {
			text += " (" + note + ")"
		}
		return RecordResultMsg{Verb: "transcript get", Text: text, Err: err}
	}
}

func (h tuiVerbs) RecordOn(v verb.RecordSwitchAction) tea.Cmd  { return h.recordSwitch(v, true) }
func (h tuiVerbs) RecordOff(v verb.RecordSwitchAction) tea.Cmd { return h.recordSwitch(v, false) }

func (h tuiVerbs) recordSwitch(v verb.RecordSwitchAction, on bool) tea.Cmd {
	full, errStr := h.a.resolveTaskIDPrefix(v.TaskID)
	if errStr != "" {
		h.a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	word := "off"
	if on {
		word = "on"
	}
	return h.recordCmd("record "+word, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.RecordSwitchWith(ctx, c, full, on, out)
	})
}

// --- Schedules (pillar S) ------------------------------------------------------
//
// The command line reaches the shared cli.Schedule*With functions through the
// long-lived client, as the record verbs do. The Schedules table, its keys and
// the detail popup are pillar S Task 6's.

// scheduleTarget resolves a typed schedule id prefix, saying why on failure.
func (h tuiVerbs) scheduleTarget(prefix string) (string, bool) {
	full, errStr := h.a.resolveSchedulePrefix(prefix)
	if errStr != "" {
		h.a.cmdresult.Append(ErrorStyle.Render(errStr))
		return "", false
	}
	return full, true
}

// scheduleRecord is recordCmd for a verb on one schedule: a failure names the
// target and keeps the server's status words ("schedule run <id8>:
// no_such_schedule: …"), not "schedule run failed: schedule run: …".
func (h tuiVerbs) scheduleRecord(verbName, id string, fn func(ctx context.Context, c *cli.Client, out io.Writer) error) tea.Cmd {
	a := h.a
	if a.client == nil && a.schedExec == nil {
		a.cmdresult.Append(ErrorStyle.Render(verbName + ": not connected to server"))
		return nil
	}
	return DoRecord(a.client, verbName, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return fn(ctx, c, out)
	}, scheduleFailureLine(verbName, id))
}

// scheduleFailureLine builds a RecordResultMsg.Line for a failed schedule verb.
func scheduleFailureLine(verbName, id string) func(error) string {
	return func(err error) string {
		return fmt.Sprintf("%s %s: %s", verbName, schedShort(id), strings.TrimPrefix(err.Error(), verbName+": "))
	}
}

func (h tuiVerbs) scheduleSpec(v verb.ScheduleSpecAction) tea.Cmd {
	id := ""
	if v.Sub == verb.SubEdit {
		full, ok := h.scheduleTarget(v.ID)
		if !ok {
			return nil
		}
		id = full
		v.ID = full
	}
	return h.scheduleRecord("schedule "+v.Sub, id, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.ScheduleSpecWith(ctx, c, v, out)
	})
}

func (h tuiVerbs) scheduleID(v verb.ScheduleIDAction) tea.Cmd {
	full, ok := h.scheduleTarget(v.ID)
	if !ok {
		return nil
	}
	v.ID = full
	return h.a.scheduleIDCmd(v)
}

func (h tuiVerbs) ScheduleNew(v verb.ScheduleSpecAction) tea.Cmd  { return h.scheduleSpec(v) }
func (h tuiVerbs) ScheduleEdit(v verb.ScheduleSpecAction) tea.Cmd { return h.scheduleSpec(v) }
func (h tuiVerbs) ScheduleRun(v verb.ScheduleIDAction) tea.Cmd    { return h.scheduleID(v) }
func (h tuiVerbs) ScheduleRm(v verb.ScheduleIDAction) tea.Cmd     { return h.scheduleID(v) }

func (h tuiVerbs) ScheduleLs(v verb.ScheduleLsAction) tea.Cmd {
	return h.recordCmd("schedule ls", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.ScheduleLsWith(ctx, c, v.JSON, out)
	})
}

func (h tuiVerbs) ScheduleShow(v verb.ScheduleShowAction) tea.Cmd {
	full, ok := h.scheduleTarget(v.ID)
	if !ok {
		return nil
	}
	return h.scheduleRecord("schedule show", full, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.ScheduleShowWith(ctx, c, full, v.JSON, out)
	})
}

// --- Issues (docs/superpowers/specs/2026-12-09-issue-tracker-design.md) ---
//
// The command line reaches cli's issue functions through the long-lived client
// (recordCmd -> DoRecord), as the schedule verbs do; the ids are the full 32
// hex the verb table already checked.

func (h tuiVerbs) IssueNew(v verb.IssueNewAction) tea.Cmd {
	return h.recordCmd("issue new", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.IssueNewWith(ctx, c, v, out)
	})
}

func (h tuiVerbs) IssueEdit(v verb.IssueEditAction) tea.Cmd {
	return h.recordCmd("issue edit", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.IssueEditWith(ctx, c, v, out)
	})
}

func (h tuiVerbs) IssuePropose(v verb.IssueProposeAction) tea.Cmd {
	return h.recordCmd("issue propose", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.IssueProposeWith(ctx, c, v, out)
	})
}

func (h tuiVerbs) IssueDecide(v verb.IssueDecideAction) tea.Cmd {
	return h.recordCmd("issue decide", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.IssueDecideWith(ctx, c, v, out)
	})
}

// issueDecideOpts is issue decide for a caller that holds the options (the
// decision form), through the same cli function the typed verb reaches.
func (h tuiVerbs) issueDecideOpts(id string, o cli.IssueOpts) tea.Cmd {
	return h.recordCmd("issue decide", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.IssueDecideOptsWith(ctx, c, id, o, out)
	})
}

func (h tuiVerbs) issueID(verbName string, v verb.IssueIDAction) tea.Cmd {
	return h.recordCmd(verbName, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.IssueIDWith(ctx, c, v, out)
	})
}

func (h tuiVerbs) IssueClose(v verb.IssueIDAction) tea.Cmd  { return h.issueID("issue close", v) }
func (h tuiVerbs) IssueReopen(v verb.IssueIDAction) tea.Cmd { return h.issueID("issue reopen", v) }
func (h tuiVerbs) IssueRm(v verb.IssueIDAction) tea.Cmd     { return h.issueID("issue rm", v) }
func (h tuiVerbs) IssueArchive(v verb.IssueIDAction) tea.Cmd {
	return h.issueID("issue archive", v)
}
func (h tuiVerbs) IssueUnarchive(v verb.IssueIDAction) tea.Cmd {
	return h.issueID("issue unarchive", v)
}

func (h tuiVerbs) IssueLs(v verb.IssueLsAction) tea.Cmd {
	return h.recordCmd("issue ls", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.IssueLsWith(ctx, c, v, out)
	})
}

func (h tuiVerbs) IssueShow(v verb.IssueShowAction) tea.Cmd {
	return h.recordCmd("issue show", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.IssueShowWith(ctx, c, v.ID, v.JSON, out)
	})
}

func (h tuiVerbs) IssueStats(v verb.IssueStatsAction) tea.Cmd {
	return h.recordCmd("issue stats", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.IssueStatsWith(ctx, c, v, out)
	})
}

// --- Caps requests (docs/superpowers/specs/2026-12-10-caps-request-design.md) ---
//
// Through the long-lived client, as the issue verbs. `caps request` is CLI
// only: this program speaks as the operator, who has nothing to ask for.

func (h tuiVerbs) CapsRequests(v verb.CapsRequestsAction) tea.Cmd {
	return h.recordCmd("caps requests", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.CapsRequestsWith(ctx, c, v, out)
	})
}

// capsForget is `caps requests --forget` for the modal's f key, through the
// verb's own function: the list re-reads on the result, as after a decision.
func (h tuiVerbs) capsForget(v verb.CapsRequestsAction) tea.Cmd {
	return h.recordCmd("caps forget", func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.CapsRequestsWith(ctx, c, v, out)
	})
}

func (h tuiVerbs) capsDecide(verbName string, v verb.CapsDecideAction) tea.Cmd {
	return h.recordCmd(verbName, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.CapsDecideWith(ctx, c, v, out)
	})
}

func (h tuiVerbs) CapsApprove(v verb.CapsDecideAction) tea.Cmd {
	return h.capsDecide("caps approve", v)
}
func (h tuiVerbs) CapsReject(v verb.CapsDecideAction) tea.Cmd { return h.capsDecide("caps reject", v) }

// --- Credentials (docs/superpowers/specs/2026-11-21-credential-tasks-design.md) ---
//
// The command line reaches cli's credential functions through the long-lived
// client (credentialRecord -> DoRecord), as the schedule verbs do. keygen and
// bind are CLI only: they write a secret file on the host that will use it.
// Issue and re-key go through cli.CredentialIssueWith, so a generated secret
// is printed once, into the results pane (in memory, never a log or history
// file), or written to --out on this host.

func (h tuiVerbs) credentialIssue(verbName string, v verb.CredentialIssueAction) tea.Cmd {
	return h.a.credentialRecord(verbName, v, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.CredentialIssueWith(ctx, c, v, out)
	})
}

func (h tuiVerbs) CredentialNew(v verb.CredentialIssueAction) tea.Cmd {
	return h.credentialIssue("credential new", v)
}

func (h tuiVerbs) CredentialRekey(v verb.CredentialIssueAction) tea.Cmd {
	return h.credentialIssue("credential rekey", v)
}

func (h tuiVerbs) CredentialLs(v verb.CredentialLsAction) tea.Cmd {
	return h.a.credentialRecord("credential ls", v, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.CredentialLsWith(ctx, c, v.JSON, out)
	})
}

// CredentialRevoke takes an id prefix, as the other TUI verbs do, resolved
// over the snapshot's tasks; cli.CredentialRevokeWith then checks the id is a
// credential in reach before the cancel.
func (h tuiVerbs) CredentialRevoke(v verb.CredentialRevokeAction) tea.Cmd {
	full, errStr := h.a.resolveCredentialPrefix(v.ID)
	if errStr != "" {
		h.a.cmdresult.Append(ErrorStyle.Render(errStr))
		return nil
	}
	return h.a.credentialRevokeCmd(full)
}
