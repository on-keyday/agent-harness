package tui

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// overlay is a surface that owns every key while it is open. updateKey hands
// the key to the FIRST open entry of appOverlays and nothing below it sees it,
// so the order of that table is the stacking order: an overlay drawn on top of
// another must come before it.
type overlay struct {
	open func(*App) bool
	key  func(*App, tea.KeyMsg) tea.Cmd
}

var appOverlays = []overlay{
	// A pending schedule delete owns the next key, whatever else is open: the
	// question is asked from the main view, with nothing above it.
	{func(a *App) bool { return a.schedDeleteID != "" }, (*App).inSchedDeleteConfirm},
	// A pending credential revoke, likewise: asked from the main view.
	{func(a *App) bool { return a.credRevokeID != "" }, (*App).inCredRevokeConfirm},
	// A pending issue delete, likewise: asked from the issues table.
	{func(a *App) bool { return a.issueRmID != "" }, (*App).inIssueRmConfirm},
	// A pending runner kick, likewise: asked from the runners table.
	{func(a *App) bool { return a.kickAsk != nil }, (*App).inKickConfirm},
	{func(a *App) bool { return a.maintAsk != nil }, (*App).inMaintConfirm},
	// A pending D restart, likewise: asked from the main view.
	{func(a *App) bool { return a.x11RestartAsk != "" }, (*App).inX11RestartConfirm},
	// Opened from the d popup and drawn over it, so it comes first.
	{func(a *App) bool { return a.recordKeep.IsOpen() }, (*App).inRecordKeep},
	{func(a *App) bool { return a.detail.IsOpen() }, (*App).inDetail},
	// Enter in the help opens the detail popup over it.
	{func(a *App) bool { return a.help.IsOpen() }, (*App).inHelp},
	{func(a *App) bool { return a.connsModal.IsOpen() }, (*App).inConnsModal},
	{func(a *App) bool { return a.overview.IsOpen() }, (*App).inOverview},
	// Opened from the forwards pane or the execs modal and drawn over both,
	// so it comes before both.
	{func(a *App) bool { return a.tap.IsOpen() }, (*App).inTap},
	{func(a *App) bool { return a.execsModal.IsOpen() }, (*App).inExecsModal},
	{func(a *App) bool { return a.actionRunForm.IsOpen() }, (*App).inActionRunForm},
	{func(a *App) bool { return a.actionsModal.IsOpen() }, (*App).inActionsModal},
	// Opened from the Runner keys screen too, and drawn over it.
	{func(a *App) bool { return a.serves.IsOpen() }, (*App).inServes},
	// Opened from the Users screen and drawn over it.
	{func(a *App) bool { return a.oidc.IsOpen() }, (*App).inOIDC},
	{func(a *App) bool { return a.users.IsOpen() }, (*App).inUsers},
	{func(a *App) bool { return a.runnerKeysModal.IsOpen() }, (*App).inRunnerKeysModal},
	{func(a *App) bool { return a.hostLogModal.IsOpen() }, (*App).inHostLogModal},
	{func(a *App) bool { return a.maintModal.IsOpen() }, (*App).inMaintModal},
	{func(a *App) bool { return a.rootsModal.IsOpen() }, (*App).inRootsModal},
	{func(a *App) bool { return a.idleWatchersModal.IsOpen() }, (*App).inIdleWatchersModal},
	{func(a *App) bool { return a.capsAuditModal.IsOpen() }, (*App).inCapsAuditModal},
	{func(a *App) bool { return a.influence.IsOpen() }, (*App).inInfluence},
	{func(a *App) bool { return a.topology.IsOpen() }, (*App).inTopology},
	{func(a *App) bool { return a.forwardsModal.IsOpen() }, (*App).inForwardsModal},
	// Opened from the grid (E) and drawn over it, so it comes first.
	{func(a *App) bool { return a.bgform.IsOpen() }, (*App).inBgForm},
	{func(a *App) bool { return a.issueForm.IsOpen() }, (*App).inIssueForm},
	{func(a *App) bool { return a.grid.IsOpen() }, (*App).inGrid},
	{func(a *App) bool { return a.chat.IsOpen() }, (*App).inChat},
	{func(a *App) bool { return a.boardModal.IsOpen() }, (*App).inBoardModal},
	{func(a *App) bool { return a.gitModal.IsOpen() }, (*App).inGitModal},
	// Opened from the file picker and drawn over it, so it comes first.
	{func(a *App) bool { return a.fileEditor.IsOpen() }, (*App).inFileEditor},
	{func(a *App) bool { return a.filepicker.IsOpen() }, (*App).inFilePicker},
	{func(a *App) bool { return a.popup.IsOpen() }, (*App).inSubmitPopup},
	{func(a *App) bool { return a.workspacePicker.IsOpen() }, (*App).inWorkspacePicker},
	{func(a *App) bool { return a.workspaceCopies.IsOpen() }, (*App).inWorkspaceCopies},
	{func(a *App) bool { return a.authorityPicker.IsOpen() }, (*App).inAuthorityPicker},
	// The issue list: the issue form and the authority picker are opened from
	// it and drawn over it, so they come first.
	{func(a *App) bool { return a.issues.IsOpen() }, (*App).inIssuesModal},
	// The caps-request modal; its detail popup is drawn over it.
	{func(a *App) bool { return a.capsRequests.IsOpen() }, (*App).inCapsRequestsModal},
	{func(a *App) bool { return a.runnerPicker.IsOpen() }, (*App).inRunnerPicker},
	{func(a *App) bool { return a.forwardPicker.IsOpen() }, (*App).inForwardPicker},
	{func(a *App) bool { return a.watchPicker.IsOpen() }, (*App).inWatchPicker},
	{func(a *App) bool { return a.portForwardModal.IsOpen() }, (*App).inPortForwardModal},
	{func(a *App) bool { return a.rawModal.IsOpen() }, (*App).inRawModal},
}

// Detail popup is read-only — Esc closes, all other keys swallowed
// so cursor movement / 'q' / etc. don't leak through.
func (a *App) inDetail(msg tea.KeyMsg) tea.Cmd {
	if msg.Type == tea.KeyEsc {
		a.detail.Close()
		return nil
	}
	if msg.String() == modalKeys.DetailRecordKeep {
		if id, rs := a.detail.Records(); len(rs) > 0 {
			a.recordKeep.Open(id, rs)
			return nil
		}
	}
	if msg.String() == modalKeys.DetailTranscripts && a.detail.TranscriptsFor() != "" {
		return a.listTranscripts()
	}
	if msg.String() == modalKeys.DetailRunnerReach && a.detail.ReachFor() != "" {
		return a.reachRunner(a.detail.ReachFor())
	}
	// Everything else scrolls: the body can be taller than the screen, and a
	// popup you cannot scroll hides its own top.
	var cmd tea.Cmd
	a.detail, cmd = a.detail.Update(msg)
	return cmd
}

// Connections modal: Esc closes; `t` switches between the two questions about
// the same rows — which connections exist, and what each one's transport is
// doing. In the reading, enter aims it at the selected runner and `s` back at
// the server. Arrow keys scroll the table; all other keys (q, etc.) are
// swallowed so they don't leak through.
func (a *App) inConnsModal(msg tea.KeyMsg) tea.Cmd {
	if msg.Type == tea.KeyEsc {
		a.connsModal.Close()
		return nil
	}
	switch msg.String() {
	case modalKeys.ConnsTrsf:
		if !a.connsModal.ToggleTrsf() {
			// Back to the identity rows. The poll stops with the mode — the
			// tick handler drops any that is still in flight.
			return nil
		}
		return a.startTrsfPoll()
	case modalKeys.ConnsReadRunner:
		// Only in the reading, and only on a runner row: any other role has no
		// separate transport to ask about. Elsewhere it falls through to the
		// table rather than looking like it did something.
		if a.connsModal.IsTrsf() && a.connsModal.TargetSelectedPeer() {
			return a.readTrsfOnce()
		}
	case modalKeys.ConnsReadServer:
		if a.connsModal.IsTrsf() {
			a.connsModal.TargetServer()
			return a.readTrsfOnce()
		}
	}
	var cmd tea.Cmd
	a.connsModal, cmd = a.connsModal.Update(msg)
	return cmd
}

// startTrsfPoll takes the first reading and arms the ticker for the rest,
// under a fresh generation so any chain from an earlier visit to this mode
// stops rescheduling. readTrsfOnce is the first half alone, for a retarget:
// the chain in flight keeps the cadence, so arming a second one would double
// it.
func (a *App) startTrsfPoll() tea.Cmd {
	a.trsfGen++
	return tea.Batch(a.readTrsfOnce(), trsfTick(a.connsModal.TrsfEvery(), a.trsfGen))
}

func (a *App) readTrsfOnce() tea.Cmd {
	if a.client == nil {
		a.connsModal.SetTrsfError(errNotConnected)
		return nil
	}
	return DoTrsfState(a.client, a.connsModal.TrsfPeer())
}

// Running-exec list: Esc closes; `x` arms a y/n kill confirmation for the
// selected row, through the same DoExecRunKill the cmdline verb uses. While
// the confirmation is up every other key is swallowed, as in inForwardsModal.
func (a *App) inExecsModal(msg tea.KeyMsg) tea.Cmd {
	if a.execsModal.IsConfirming() {
		switch msg.String() {
		case modalKeys.ConfirmYes, modalKeys.ConfirmYesUpper:
			if id, ok := a.execsModal.ConfirmKill(); ok {
				return DoExecRunKill(a.client, id)
			}
			return nil
		case modalKeys.ConfirmNo, modalKeys.ConfirmNoUpper, modalKeys.Escape:
			a.execsModal.CancelKillConfirm()
			return nil
		}
		// Swallow everything else so the table cannot move under the
		// operator mid-confirm, as inForwardsModal does.
		return nil
	}
	if msg.Type == tea.KeyEsc {
		a.execsModal.Close()
		return nil
	}
	if msg.String() == modalKeys.ForwardKill {
		a.execsModal.BeginKillConfirm()
		return nil
	}
	if msg.String() == modalKeys.ExecTap {
		if id, ok := a.execsModal.SelectedID(); ok {
			return a.startExecTap(verb.ExecTapAction{ExecID: id, Chan: "all"})
		}
		return nil
	}
	var cmd tea.Cmd
	a.execsModal, cmd = a.execsModal.Update(msg)
	return cmd
}

// Actions screen (M): the list's keys, the form's while it is open, and a y/n
// for delete that swallows everything else, as inExecsModal's kill does.
func (a *App) inActionsModal(msg tea.KeyMsg) tea.Cmd {
	m := &a.actionsModal
	switch m.mode {
	case actionsConfirmDelete:
		switch msg.String() {
		case modalKeys.ConfirmYes, modalKeys.ConfirmYesUpper:
			v := m.selected()
			m.mode = actionsList
			if v != nil && a.client != nil {
				return tea.Sequence(DoActionRemove(a.client, v.ID), DoActionViews(a.client, "modal"))
			}
		case modalKeys.ConfirmNo, modalKeys.ConfirmNoUpper, modalKeys.Escape:
			m.mode = actionsList
		}
		return nil
	case actionsForm:
		if msg.Type == tea.KeyEsc {
			m.mode = actionsList
			return nil
		}
		if m.form.Update(msg) && a.client != nil {
			return DoActionPutForm(a.client, m.form.Form())
		}
		return nil
	}
	switch msg.String() {
	case modalKeys.Escape:
		m.Close()
	case "up":
		if m.cur > 0 {
			m.cur--
		}
	case "down":
		if m.cur < len(m.views)-1 {
			m.cur++
		}
	case modalKeys.ActionNew:
		m.OpenForm(false)
	case modalKeys.ActionEdit, "enter":
		m.OpenForm(true)
	case modalKeys.ActionDelete:
		if m.selected() != nil {
			m.mode = actionsConfirmDelete
		}
	case modalKeys.ActionRefresh:
		if a.client != nil {
			return DoActionViews(a.client, "modal")
		}
	}
	return nil
}

// Runner keys screen (K): the list's keys, the open form's, and a y/n that
// swallows everything else while it is up.
func (a *App) inRunnerKeysModal(msg tea.KeyMsg) tea.Cmd {
	m := &a.runnerKeysModal
	switch m.mode {
	case rkConfirm:
		switch msg.String() {
		case modalKeys.ConfirmYes, modalKeys.ConfirmYesUpper:
			req := m.Confirm()
			m.mode = rkList
			return a.sendRunnerKeyRequest(req)
		case modalKeys.ConfirmNo, modalKeys.ConfirmNoUpper, modalKeys.Escape:
			m.mode, m.force = rkList, false
		}
		return nil
	case rkEnroll, rkDialAdd, rkDialOnce:
		if msg.Type == tea.KeyEsc {
			m.mode = rkList
			return nil
		}
		if req := m.UpdateForm(msg); req.kind != "" {
			return a.sendRunnerKeyRequest(req)
		}
		return nil
	}
	switch msg.String() {
	case modalKeys.Escape:
		m.Close()
	case "up":
		m.Move(-1)
	case "down":
		m.Move(1)
	case modalKeys.RunnerKeysRemove:
		m.BeginRemove()
	case modalKeys.RunnerKeysEnroll:
		m.OpenEnrollForm()
	case modalKeys.RunnerKeysServes:
		if m.cur < len(m.keys) {
			k := m.keys[m.cur]
			title := k.Prefix
			if k.Label != "" {
				title = k.Label + " (" + k.Prefix + ")"
			}
			a.openServes(k.Key, title, k.Serves)
		}
	case modalKeys.RunnerKeysDialAdd:
		m.OpenDialForm()
	case modalKeys.RunnerKeysDialOnce:
		m.OpenDialOnceForm()
	case modalKeys.RunnerKeysRefresh:
		if a.client != nil {
			return DoRunnerKeyViews(a.client)
		}
	}
	return nil
}

// sendRunnerKeyRequest sends what the Runner keys screen asked for, through
// the functions the command line's verbs use.
func (a *App) sendRunnerKeyRequest(r rkRequest) tea.Cmd {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("runner keys: not connected"))
		return nil
	}
	switch r.kind {
	case "unenroll":
		return DoRunnerUnenrollOffer(a.client, r.ref, r.force)
	case "dial rm":
		return DoRunnerDialRemove(a.client, r.ref)
	case "enroll":
		return DoRunnerEnroll(a.client, r.pubkey, r.label, r.bound, nil)
	case "dial add":
		return DoRunnerDialAdd(a.client, r.cands, r.ref, r.label, r.viaRecord)
	case "dial once":
		return DoServerDialRunner(a.client, r.ref, r.via)
	}
	return nil
}

// The runners table's kick question: y sends it (forced only when the server
// already answered in_use and this is the second question), anything else
// drops it.
func (a *App) inKickConfirm(msg tea.KeyMsg) tea.Cmd {
	q := a.kickAsk
	if msg.String() != modalKeys.ConfirmYes && msg.String() != modalKeys.ConfirmYesUpper {
		a.kickAsk = nil
		a.cmdresult.Append(fmt.Sprintf("runner kick %s: cancelled; nothing sent", q.ref[:8]))
		return nil
	}
	if a.client == nil {
		a.kickAsk = nil
		a.cmdresult.Append(WarnStyle.Render("runner kick: not connected"))
		return nil
	}
	a.kickAsk = nil
	return DoRunnerKickOffer(a.client, q.ref, q.force)
}

// Run-an-action form (!): enter on [ run ] runs it on the exec path
// `exec --action` takes, its closing line labelled with the action.
func (a *App) inActionRunForm(msg tea.KeyMsg) tea.Cmd {
	if msg.Type == tea.KeyEsc {
		a.actionRunForm.Close()
		return nil
	}
	if !a.actionRunForm.Update(msg) {
		return nil
	}
	name, values, err := a.actionRunForm.Request()
	if err != nil {
		return nil
	}
	id, host := a.actionRunForm.taskID, a.actionRunForm.Host()
	a.actionRunForm.Close()
	where := ""
	if host {
		where = " (on the host)"
	}
	a.cmdresult.Append(fmt.Sprintf("exec %s: action %s%s …", pfShortID(id), name, where))
	return DoExecRun(a.client, id, nil, ExecRunFlags{Action: name, Values: values, Host: host}, a.program)
}

// Armed await-idle watcher list: inExecsModal's keys, against
// DoIdleWatcherKill.
func (a *App) inIdleWatchersModal(msg tea.KeyMsg) tea.Cmd {
	if a.idleWatchersModal.IsConfirming() {
		switch msg.String() {
		case modalKeys.ConfirmYes, modalKeys.ConfirmYesUpper:
			if id, ok := a.idleWatchersModal.ConfirmKill(); ok {
				return DoIdleWatcherKill(a.client, id)
			}
			return nil
		case modalKeys.ConfirmNo, modalKeys.ConfirmNoUpper, modalKeys.Escape:
			a.idleWatchersModal.CancelKillConfirm()
			return nil
		}
		return nil
	}
	if msg.Type == tea.KeyEsc {
		a.idleWatchersModal.Close()
		return nil
	}
	if msg.String() == modalKeys.ForwardKill {
		a.idleWatchersModal.BeginKillConfirm()
		return nil
	}
	var cmd tea.Cmd
	a.idleWatchersModal, cmd = a.idleWatchersModal.Update(msg)
	return cmd
}

// The tap view is opened from the forwards pane or the execs modal and drawn
// on top of either, so appOverlays lists it BEFORE both and it owns the keys
// while it is up.
func (a *App) inTap(msg tea.KeyMsg) tea.Cmd {
	if msg.Type == tea.KeyEsc {
		a.stopTap()
		// Straight back onto a pane whose counters moved while the tap
		// was up — refetch rather than show the numbers from before. The
		// execs modal is push-fed (exec_stats), so it needs no refetch.
		if a.forwardsModal.IsOpen() {
			return DoListForwards(a.client, false, cli.ForwardListQuery{})
		}
		return nil
	}
	cmd := a.tap.Update(msg)
	return cmd
}

// Forwards list modal: Esc closes; `x` arms a y/n kill confirmation
// for the selected row (server RPC via DoKillForward — works on any
// visible forward, not just this TUI's own; the target may belong to
// another operator's `harness-cli forward` session, so it is
// deliberately not a direct kill — see BeginKillConfirm's doc
// comment for the confirm-gate precedent). `j`/`k` are intentionally
// left alone here so they reach the embedded table's own
// LineDown/LineUp navigation instead of colliding with a destructive
// action (this repo's convention: destructive full-screen-overlay
// actions use x/X, e.g. the grid's dismiss and the file picker's
// delete — never k, which is universally "up" in this layer).
func (a *App) inForwardsModal(msg tea.KeyMsg) tea.Cmd {
	if a.forwardsModal.IsConfirming() {
		switch msg.String() {
		case modalKeys.ConfirmYes, modalKeys.ConfirmYesUpper:
			if id, taskID, spec, ok := a.forwardsModal.ConfirmKill(); ok {
				return DoKillForward(a.client, id, taskID, spec)
			}
			return nil
		case modalKeys.ConfirmNo, modalKeys.ConfirmNoUpper, modalKeys.Escape:
			a.forwardsModal.CancelKillConfirm()
			return nil
		}
		// Swallow every other key while a kill is pending so the
		// table (and its j/k navigation) can't move — and nothing
		// else can be triggered — mid-confirm.
		return nil
	}
	if msg.Type == tea.KeyEsc {
		a.forwardsModal.Close()
		return nil
	}
	if msg.String() == modalKeys.ForwardKill {
		a.forwardsModal.BeginKillConfirm()
		return nil
	}
	if msg.String() == modalKeys.ForwardKeep {
		return a.toggleKeepSelected()
	}
	if msg.String() == modalKeys.ForwardTap {
		if id, ok := a.forwardsModal.SelectedID(); ok {
			return a.startForwardTap(verb.ForwardTapAction{ForwardID: id, Dir: "both"})
		}
		return nil
	}
	// The pane fetches once on open and forwards have no push
	// subscription, so its rows age in place. That was harmless while a
	// row was pure configuration; now it carries counters, and a stale
	// pane shows 0/0 while bytes are crossing — which reads as "this
	// forward is idle", the one thing the counters exist to answer.
	if msg.String() == modalKeys.ForwardRefresh {
		return DoListForwards(a.client, false, cli.ForwardListQuery{})
	}
	var cmd tea.Cmd
	a.forwardsModal, cmd = a.forwardsModal.Update(msg)
	return cmd
}

// Live session viewer grid: full-screen overlay, intercepts ALL
// keys when open (focus movement / Enter / x / Esc-q are handled
// inside GridModel.Update).
func (a *App) inGrid(msg tea.KeyMsg) tea.Cmd {
	var cmd tea.Cmd
	a.grid, cmd = a.grid.Update(msg)
	return cmd
}

// Chat: the event-stream kind's full-screen driving surface. Like the
// grid it intercepts ALL keys — the text input is focused, so anything
// not claimed by ChatModel.Update is a character being typed.
func (a *App) inChat(msg tea.KeyMsg) tea.Cmd {
	var cmd tea.Cmd
	a.chat, cmd = a.chat.Update(msg)
	return cmd
}

// Board modal: two-mode overlay (topics / messages).
// The App dispatches Do* cmds for Enter/r/x/X; the modal handles
// table/viewport navigation itself.
func (a *App) inBoardModal(msg tea.KeyMsg) tea.Cmd {
	// The send/reply editor owns every key while it is open -- Esc included,
	// which leaves the editor rather than the view -- so a typed letter never
	// reaches the board's own bindings.
	if a.boardModal.Composing() {
		if send, p, body := a.boardModal.HandleComposeKey(msg); send {
			return DoBoardSend(a.client, p, body)
		}
		return nil
	}
	if a.boardModal.Retaining() {
		if submit, topic, ttl, forever := a.boardModal.HandleRetainKey(msg); submit {
			return DoBoardRetain(a.client, topic, ttl, forever, false)
		}
		return nil
	}
	if a.boardModal.OpeningTopic() {
		if open, topic := a.boardModal.HandleOpenTopicKey(msg); open {
			return DoBoardRead(a.client, topic)
		}
		return nil
	}
	if a.boardModal.EditingMember() {
		if submit, op, prefix, topic := a.boardModal.HandleMemberKey(msg); submit {
			task, why := a.resolveTaskIDPrefix(prefix)
			if task == "" {
				a.boardModal.SetStatus(op.String() + ": " + why)
				return nil
			}
			return DoBoardMembership(a.client, task, topic, op)
		}
		return nil
	}
	if msg.Type == tea.KeyEsc {
		// The chain view is list -> detail like the topic one, so Esc walks back
		// one level rather than all the way out.
		if a.boardModal.Mode() == boardChains {
			a.boardModal.PopToChainList()
			return nil
		}
		if a.boardModal.Mode() == boardMessages && a.boardModal.CurArchive() != "" {
			a.boardModal.PopToArchives()
			return nil
		}
		if m := a.boardModal.Mode(); m == boardMessages || m == boardSubscribers || m == boardChainList || m == boardArchives {
			a.boardModal.PopToTopics()
			return nil
		}
		a.boardModal.Close()
		return nil
	}
	if a.boardModal.Mode() == boardTopics {
		switch msg.Type {
		case tea.KeyEnter:
			topic := a.boardModal.SelectedTopicName()
			if topic != "" {
				return DoBoardRead(a.client, topic)
			}
			return nil
		}
		switch msg.String() {
		case modalKeys.BoardRefresh:
			return DoBoardTopics(a.client)
		case modalKeys.BoardPurgeTopic:
			topic := a.boardModal.SelectedTopicName()
			if topic != "" {
				return DoBoardPurge(a.client, topic, 0)
			}
			return nil
		case modalKeys.BoardRetain:
			a.boardModal.BeginRetain(a.boardModal.SelectedTopicName())
			return nil
		case modalKeys.BoardOpenTopic:
			a.boardModal.BeginOpenTopic()
			return nil
		case modalKeys.BoardUnretain:
			if topic := a.boardModal.SelectedTopicName(); a.boardModal.Unretain(topic) {
				return DoBoardRetain(a.client, topic, 0, false, true)
			}
			return nil
		case modalKeys.BoardSubscribers:
			topic := a.boardModal.SelectedTopicName()
			if topic != "" {
				return DoBoardSubscribers(a.client, topic)
			}
			return nil
		case modalKeys.BoardChains:
			// No topic argument: the chain view reads every topic, because a
			// conversation is split across them.
			return DoBoardChains(a.client)
		case modalKeys.BoardWake:
			if topic := a.boardModal.SelectedTopicName(); topic != "" {
				return DoBoardWake(a.client, topic)
			}
			return nil
		case modalKeys.BoardFlush:
			if topic := a.boardModal.SelectedTopicName(); a.boardModal.Flushable(topic) {
				return DoBoardFlush(a.client, topic)
			}
			return nil
		case modalKeys.BoardArchive:
			if topic := a.boardModal.SelectedTopicName(); a.boardModal.Archivable(topic) {
				return DoBoardArchive(a.client, topic)
			}
			return nil
		case modalKeys.BoardArchives:
			// From the list, every archive: the topic an archive came from may
			// be gone from the board.
			return DoBoardArchives(a.client, "")
		}
	} else if a.boardModal.Mode() == boardArchives {
		if msg.Type == tea.KeyEnter {
			if r, ok := a.boardModal.SelectedArchive(); ok {
				return DoBoardArchiveRead(a.client, r.ID, r.Topic, 0)
			}
			return nil
		}
		switch msg.String() {
		case modalKeys.BoardRefresh, modalKeys.BoardArchives:
			return DoBoardArchives(a.client, a.boardModal.ArchivesTopic())
		case modalKeys.BoardForgetContact:
			if r, ok := a.boardModal.SelectedArchive(); ok {
				return DoBoardArchivePurge(a.client, r.ID, 0)
			}
			return nil
		}
	} else if a.boardModal.Mode() == boardMessages && a.boardModal.CurArchive() != "" {
		// An archive's messages: read-only but for purge.
		id := a.boardModal.CurArchive()
		switch msg.String() {
		case modalKeys.BoardPurgeMsg:
			if seq := a.boardModal.SelectedMsgSeq(); seq != 0 {
				return DoBoardArchivePurge(a.client, id, seq)
			}
			return nil
		case modalKeys.BoardRefresh:
			return DoBoardArchiveRead(a.client, id, a.boardModal.CurTopic(), 0)
		case modalKeys.BoardOlder:
			if seq := a.boardModal.OldestSeq(); seq != 0 {
				return DoBoardArchiveRead(a.client, id, a.boardModal.CurTopic(), seq)
			}
			return nil
		case modalKeys.BoardCompose, modalKeys.BoardReply, modalKeys.BoardWake, modalKeys.BoardRetain,
			modalKeys.BoardUnretain, modalKeys.BoardRetractMsg, modalKeys.BoardFlush, modalKeys.BoardArchive:
			a.boardModal.SetStatus("archive " + id + " is read-only: purge (X) is the one change it takes")
			return nil
		}
	} else if a.boardModal.Mode() == boardSubscribers {
		switch msg.String() {
		case modalKeys.BoardSubscribers:
			return DoBoardSubscribers(a.client, a.boardModal.CurTopic())
		case modalKeys.BoardForgetContact:
			if task, topic, ok := a.boardModal.SelectedContactTarget(); ok {
				return DoBoardContactsClear(a.client, task, topic, a.boardModal.CurTopic())
			}
			return nil
		case modalKeys.BoardSubscribeTask:
			a.boardModal.BeginMemberEdit(protocol.BoardMembershipOp_Subscribe)
			return nil
		case modalKeys.BoardJoinTask:
			a.boardModal.BeginMemberEdit(protocol.BoardMembershipOp_Join)
			return nil
		case modalKeys.BoardUnsubscribeTask:
			if task, ok := a.boardModal.MembershipTarget(protocol.BoardMembershipOp_Unsubscribe); ok {
				return DoBoardMembership(a.client, task, a.boardModal.CurTopic(), protocol.BoardMembershipOp_Unsubscribe)
			}
			return nil
		case modalKeys.BoardLeaveTask:
			if task, ok := a.boardModal.MembershipTarget(protocol.BoardMembershipOp_Leave); ok {
				return DoBoardMembership(a.client, task, a.boardModal.CurTopic(), protocol.BoardMembershipOp_Leave)
			}
			return nil
		}
	} else if m := a.boardModal.Mode(); m == boardChainList || m == boardChains {
		// w / X keep the meanings the modal already established -- withdraw and
		// destroy -- at the scope the view is a view of. Here that is one
		// CONVERSATION, which is why the key reads the selection rather than a
		// topic: a destructive verb with no selector is the whole-board form the
		// CLI refuses to have, and no surface may offer a wider one than it.
		if m == boardChainList && msg.Type == tea.KeyEnter {
			a.boardModal.OpenSelectedConversation()
			return nil
		}
		switch msg.String() {
		case modalKeys.BoardChains:
			return DoBoardChains(a.client)
		case modalKeys.BoardReply:
			// The newest message of the highlighted conversation: the chain
			// views have no per-message cursor.
			a.boardModal.BeginReplyToLatest()
			return nil
		case modalKeys.BoardRetractMsg:
			if key := a.boardModal.SelectedConversationKey(); key != "" {
				return DoBoardThreadOp(a.client, cli.ThreadRetract, key)
			}
			return nil
		case modalKeys.BoardPurgeMsg:
			if key := a.boardModal.SelectedConversationKey(); key != "" {
				return DoBoardThreadOp(a.client, cli.ThreadPurge, key)
			}
			return nil
		}
	} else {
		// boardMessages mode
		switch msg.String() {
		case modalKeys.BoardPurgeMsg:
			seq := a.boardModal.SelectedMsgSeq()
			if seq != 0 {
				return DoBoardPurge(a.client, a.boardModal.CurTopic(), seq)
			}
			return nil
		case modalKeys.BoardRetractMsg:
			seq := a.boardModal.SelectedMsgSeq()
			if seq != 0 {
				return DoBoardRetract(a.client, a.boardModal.CurTopic(), seq)
			}
			return nil
		case modalKeys.BoardRefresh:
			return DoBoardRead(a.client, a.boardModal.CurTopic())
		case modalKeys.BoardOlder:
			// An empty view pages from the newest on disk: a flushed topic's
			// ring holds nothing, and everything it held is there.
			if seq := a.boardModal.OldestSeq(); seq != 0 || a.boardModal.MsgCount() == 0 {
				return DoBoardReadOlder(a.client, a.boardModal.CurTopic(), seq)
			}
			return nil
		case modalKeys.BoardFlush:
			if topic := a.boardModal.CurTopic(); a.boardModal.Flushable(topic) {
				return DoBoardFlush(a.client, topic)
			}
			return nil
		case modalKeys.BoardArchive:
			if topic := a.boardModal.CurTopic(); a.boardModal.Archivable(topic) {
				return DoBoardArchive(a.client, topic)
			}
			return nil
		case modalKeys.BoardArchives:
			return DoBoardArchives(a.client, a.boardModal.CurTopic())
		case modalKeys.BoardCompose:
			a.boardModal.BeginCompose()
			return nil
		case modalKeys.BoardReply:
			a.boardModal.BeginReply(a.boardModal.SelectedMsgSeq())
			return nil
		case modalKeys.BoardWake:
			return DoBoardWake(a.client, a.boardModal.CurTopic())
		case modalKeys.BoardRetain:
			// The open topic, which may be one opened by name with nothing
			// published to it yet.
			a.boardModal.BeginRetain(a.boardModal.CurTopic())
			return nil
		case modalKeys.BoardUnretain:
			if topic := a.boardModal.CurTopic(); a.boardModal.Unretain(topic) {
				return DoBoardRetain(a.client, topic, 0, false, true)
			}
			return nil
		}
	}
	var cmd tea.Cmd
	a.boardModal, cmd = a.boardModal.Update(msg)
	return cmd
}

// Git modal: row picker over a diff viewport. The App dispatches the
// keys that need a client (Enter / r / s); the modal owns selection,
// the baseline and scrolling.
func (a *App) inGitModal(msg tea.KeyMsg) tea.Cmd {
	if msg.Type == tea.KeyEsc {
		a.gitModal.Close()
		return nil
	}
	taskID := a.gitModal.TaskID()
	if msg.Type == tea.KeyEnter {
		row := a.gitModal.SelectedRow()
		if row.Kind == gitRowSubrepo {
			// A [REPO] row is a destination, not content: re-root and
			// reload everything, because none of it belonged to the
			// repository we are leaving.
			a.gitModal.EnterSubrepo(row.Subrepo)
			a.gitModal.SetSize(a.width, a.overlayHeight())
			return a.gitReload(taskID, nil)
		}
		kind, target, rev := a.gitModal.GitQueryForRow(row)
		q := a.gitModal.Query()
		q.BaseRev = rev
		if kind == protocol.GitQueryKind_Show {
			q.Kind = protocol.GitQueryKind_Show
			a.gitModal.RecordContentQuery(q)
			return DoGitShow(a.client, taskID, q)
		}
		q.Target = target
		q.Kind = protocol.GitQueryKind_Diff
		a.gitModal.RecordContentQuery(q)
		return DoGitDiff(a.client, taskID, q)
	}
	switch msg.String() {
	case modalKeys.GitOpenFile:
		// Toggle: into the whole file, or back to the diff it came from.
		if a.gitModal.LeaveFileView() {
			q := a.gitModal.LastContentQuery()
			if q.Kind == protocol.GitQueryKind_Show {
				return DoGitShow(a.client, taskID, q)
			}
			return DoGitDiff(a.client, taskID, q)
		}
		fq, ok := a.gitModal.OpenFileQuery()
		if !ok {
			a.gitModal.SetError("no file here — scroll to a diff hunk, or the file was deleted")
			return nil
		}
		return DoGitFile(a.client, taskID, fq)
	case modalKeys.BoardRefresh:
		return a.gitReload(taskID, nil)
	case modalKeys.GitStatus:
		a.gitStatusToContent = true
		return DoGitStatus(a.client, taskID, a.gitModal.Query())
	case modalKeys.GitUp:
		if !a.gitModal.LeaveSubrepo() {
			return nil
		}
		a.gitModal.SetSize(a.width, a.overlayHeight())
		return a.gitReload(taskID, nil)
	case modalKeys.GitSubmodule:
		a.gitModal.ToggleSubmodule()
		// Re-issue the current row so the toggle is visible at once
		// rather than on the next unrelated keypress.
		row := a.gitModal.SelectedRow()
		if row.Kind == gitRowSubrepo {
			return nil
		}
		kind, target, rev := a.gitModal.GitQueryForRow(row)
		q := a.gitModal.Query()
		q.BaseRev = rev
		if kind == protocol.GitQueryKind_Show {
			q.Kind = protocol.GitQueryKind_Show
			a.gitModal.RecordContentQuery(q)
			return DoGitShow(a.client, taskID, q)
		}
		q.Target = target
		q.Kind = protocol.GitQueryKind_Diff
		a.gitModal.RecordContentQuery(q)
		return DoGitDiff(a.client, taskID, q)
	}
	var cmd tea.Cmd
	a.gitModal, cmd = a.gitModal.Update(msg)
	return cmd
}

// The editor popup sits on top of the file picker (which is what opens it),
// so appOverlays lists it BEFORE the picker, which swallows everything it sees.
func (a *App) inFileEditor(msg tea.KeyMsg) tea.Cmd {
	var ecmd tea.Cmd
	a.fileEditor, ecmd = a.fileEditor.Update(msg)
	return ecmd
}

// File picker intercepts ALL keys when open.
func (a *App) inFilePicker(msg tea.KeyMsg) tea.Cmd {
	var pcmd tea.Cmd
	a.filepicker, pcmd = a.filepicker.Update(msg)
	return pcmd
}

// One-shot popup intercepts ALL keys when open.
func (a *App) inSubmitPopup(msg tea.KeyMsg) tea.Cmd {
	switch msg.Type {
	case tea.KeyEsc:
		a.popup.Close()
		return nil
	case tea.KeyCtrlJ:
		// Bubbletea reports Ctrl+Enter as Ctrl+J on most terminals.
		repo := a.popup.Repo()
		prompt := a.popup.Prompt()
		host := a.popup.Host()
		agent := a.popup.Agent()
		extraArgs := a.popup.ExtraArgs()
		resumeID := a.popup.ResumeTaskID()
		resumeConversation := a.popup.ResumeConversation()
		a.popup.Close()
		if prompt == "" {
			a.cmdresult.Append(WarnStyle.Render("one-shot cancelled (empty prompt)"))
			return nil
		}
		// repo is irrelevant on resume — server uses the existing
		// task's RepoPath. Only require it for a fresh one.
		if repo == "" && resumeID == "" {
			a.cmdresult.Append(WarnStyle.Render("one-shot cancelled (no repo — wait for a runner to register, then reopen with `s`)"))
			return nil
		}
		// A detached `session new --oneshot` (A3, A-D31): the agent's
		// print-mode argv in a session that ends when it answers.
		return startDetachedWithRetry(a.client, repo, cli.SelectorOpts{Host: host}, extraArgs, resumeID, a.authority(), false, resumeConversation, false, agent,
			TermSize{Rows: uint16(a.height), Cols: uint16(a.width)}, false, cli.RunModeFlags{Prompt: prompt, Oneshot: true})
	case tea.KeyTab:
		a.popup.CycleRepo(+1)
		return nil
	case tea.KeyShiftTab:
		a.popup.CycleHost(+1)
		return nil
	case tea.KeyCtrlA:
		a.popup.CycleAgent(+1)
		return nil
	case tea.KeyCtrlE:
		a.popup.ToggleFocus()
		return nil
	case tea.KeyCtrlR:
		a.popup.ToggleResumeConversation()
		return nil
	}
	var pcmd tea.Cmd
	a.popup, pcmd = a.popup.Update(msg)
	return pcmd
}

// Workspace-save picker: j/k move, space includes a task, r/u/g/s cycle its
// resume / runner / grid / gateway choices, f edits its forward lines, p its
// resume-prompt, a/n tick all or none, enter writes, esc cancels.
func (a *App) inWorkspacePicker(msg tea.KeyMsg) tea.Cmd {
	// The row editor (forwards or resume-prompt) owns every key while it is
	// up, or typing "-L 3000:…" or a sentence would be read as
	// move/include/cycle commands. Only Enter and Esc are claimed back.
	if a.workspacePicker.IsEditing() {
		switch msg.Type {
		case tea.KeyEsc:
			a.workspacePicker.CancelEdit()
			return nil
		case tea.KeyEnter:
			if err := a.workspacePicker.CommitEdit(); err != nil {
				a.cmdresult.Append(ErrorStyle.Render("workspace save: " + err.Error()))
			}
			return nil
		}
		return a.workspacePicker.UpdateInput(msg)
	}
	switch {
	case msg.Type == tea.KeyEsc:
		a.workspacePicker.Close()
		a.cmdresult.Append("workspace save: cancelled")
		return nil
	case msg.Type == tea.KeyUp:
		a.workspacePicker.Move(-1)
		return nil
	case msg.Type == tea.KeyDown:
		a.workspacePicker.Move(1)
		return nil
	case msg.Type == tea.KeySpace:
		a.workspacePicker.Toggle()
		return nil
	case msg.Type == tea.KeyEnter:
		return a.commitWorkspacePicker()
	case msg.Type == tea.KeyRunes:
		// Per rune, not msg.String(): fast key-repeat batches a "jjj"
		// burst into ONE KeyMsg, and comparing the string would make it
		// an unknown key rather than three moves.
		for i, r := range msg.Runes {
			// f / p open the row editor; the rest of a batched burst
			// ("pcontinue" typed fast) is text for it, not commands.
			if a.workspacePicker.IsEditing() {
				return a.workspacePicker.UpdateInput(tea.KeyMsg{Type: tea.KeyRunes, Runes: msg.Runes[i:]})
			}
			switch r {
			case 'j':
				a.workspacePicker.Move(1)
			case 'k':
				a.workspacePicker.Move(-1)
			case ' ':
				a.workspacePicker.Toggle()
			case 'r':
				a.workspacePicker.CycleResume()
			case 'u':
				a.workspacePicker.CycleRunner()
			case 'g':
				a.workspacePicker.CycleGrid()
			case 's':
				a.workspacePicker.CycleGateway()
			case 'f':
				a.workspacePicker.BeginEdit()
			case 'p':
				a.workspacePicker.BeginPromptEdit()
			case 'a':
				a.workspacePicker.SetAll(true)
			case 'n':
				a.workspacePicker.SetAll(false)
			}
		}
		return nil
	}
	return nil
}

// Authority picker: j/k move, space toggles, v toggles the see-only set,
// A/N all or none of what the cursor is in, enter applies, esc cancels.
func (a *App) inAuthorityPicker(msg tea.KeyMsg) tea.Cmd {
	a.authorityPicker.ClearRefused()
	switch {
	case msg.Type == tea.KeyEsc:
		a.authorityPicker.Close()
		switch a.authorityPicker.Mode() {
		case PickerModeSchedule:
			a.bgform.Show() // back to the form, its authority as it was
		case PickerModeIssue:
			a.issueForm.Show()
		}
		return nil
	case msg.Type == tea.KeyUp:
		a.authorityPicker.Move(-1)
		return nil
	case msg.Type == tea.KeyDown:
		a.authorityPicker.Move(1)
		return nil
	case msg.Type == tea.KeySpace:
		a.authorityPicker.Toggle()
		return nil
	case msg.Type == tea.KeyBackspace:
		// Only the spawn-limit rows take it: their value is typed.
		a.authorityPicker.Backspace()
		return nil
	case msg.Type == tea.KeyRunes:
		// Fast key-repeat (and paste) batches runes into ONE KeyMsg,
		// so compare per rune, not msg.String() — a "jjj" burst is
		// three moves, not an unknown key.
		for _, r := range msg.Runes {
			a.authorityPicker.ClearRefused()
			// On a to: row every rune is text, letters and digits included.
			if a.authorityPicker.TypeText(r) {
				continue
			}
			switch r {
			case 'j':
				a.authorityPicker.Move(1)
			case 'k':
				a.authorityPicker.Move(-1)
			case ' ':
				a.authorityPicker.Toggle()
			case 'v':
				// The task rows' second checkbox: +vis-ids:, the
				// see-only set. Space stays the action set because
				// that is the common edit; a plain second key keeps
				// both reachable without introducing a mode.
				a.authorityPicker.ToggleVisID()
			case 'A':
				// WebUI chip row's [all] / [none] quick-set, as keys.
				a.authorityPicker.SetAllCaps(true)
			case 'N':
				a.authorityPicker.SetAllCaps(false)
			case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9', '-', ',':
				// A spawn limit's value, or an override's port list, typed
				// on its row; a no-op elsewhere.
				a.authorityPicker.TypeDigit(r)
			case 'x':
				// Drop the override the cursor is in; named on apply.
				a.authorityPicker.RemoveOverride()
			case 'o':
				a.authorityPicker.AddOverride()
			}
		}
		return nil
	case msg.Type == tea.KeyEnter:
		if a.authorityPicker.Mode() == PickerModeParent {
			parentHex, _, swap, ok := a.authorityPicker.ParentChoice()
			target := a.authorityPicker.TargetID()
			a.authorityPicker.Close()
			if !ok {
				return nil
			}
			if a.client == nil {
				a.cmdresult.Append(WarnStyle.Render("not connected — wait for the connection or check the server"))
				return nil
			}
			// ParentID == "" without Swap IS the detach form on the wire.
			return DoSetParent(a.client, cli.SetParentOpts{
				TaskID: target, ParentID: parentHex, Swap: swap,
			})
		}
		if p := a.authorityPicker.Problem(); p != "" {
			// Stay open: what was typed is the operator's to fix.
			a.cmdresult.Append(ErrorStyle.Render(p))
			return nil
		}
		if a.authorityPicker.Mode() == PickerModeApprove {
			// caps approve --caps BITS --scope-for …: the overrides are added
			// to the task's scope; with none left, a plain approval.
			bits := a.authorityPicker.ApproveBits()
			v := verb.CapsDecideAction{Sub: verb.SubApprove, TaskID: a.authorityPicker.TargetID(), Caps: &bits,
				Overrides: a.authorityPicker.Overrides(), GrantConditions: a.authorityPicker.GrantConditions()}
			a.authorityPicker.Close()
			return tuiVerbs{a}.CapsApprove(v)
		}
		removed := a.authorityPicker.Removed()
		caps, spec, cascade, keep := a.authorityPicker.Result()
		dcaps, dspec, dchanged := a.authorityPicker.Delegation()
		dscope, err := cli.ParseScope(dspec)
		if err != nil {
			// Unreachable for picker-built specs, as below.
			a.cmdresult.Append(ErrorStyle.Render("delegate-scope: " + err.Error()))
			return nil
		}
		// Every override goes back, the untouched ones as they came: they
		// travel with the scope under one presence bit and an empty list
		// would erase them.
		overrides := a.authorityPicker.Overrides()
		grantConds := a.authorityPicker.GrantConditions()
		depth, maxDesc, limitsChanged := a.authorityPicker.Limits()
		schedWrite := a.authorityPicker.ScheduleWrite()
		mode, target := a.authorityPicker.Mode(), a.authorityPicker.TargetID()
		a.authorityPicker.Close()
		if mode == PickerModeIssue {
			sc, err := cli.ParseScope(spec)
			if err != nil {
				a.cmdresult.Append(ErrorStyle.Render("scope: " + err.Error()))
				a.issueForm.Show()
				return nil
			}
			a.issueForm.SetAuthority(Authority{Caps: caps, Scope: sc, Overrides: overrides, GrantConditions: grantConds,
				DelegateCaps: dcaps, DelegateScope: dscope, SpawnDepth: depth, MaxDescendants: maxDesc})
			for _, r := range removed {
				a.cmdresult.Append(WarnStyle.Render("decision authority: dropped override " + r))
			}
			a.issueForm.Show()
			return nil
		}
		if mode == PickerModeSchedule {
			sc, err := cli.ParseScope(spec)
			if err != nil {
				a.cmdresult.Append(ErrorStyle.Render("scope: " + err.Error()))
				a.bgform.Show()
				return nil
			}
			a.bgform.SetAuthority(Authority{Caps: caps, Scope: sc, Overrides: overrides, GrantConditions: grantConds,
				DelegateCaps: dcaps, DelegateScope: dscope, SpawnDepth: depth, MaxDescendants: maxDesc})
			for _, r := range removed {
				a.cmdresult.Append(WarnStyle.Render("schedule authority: dropped override " + r))
			}
			a.bgform.Show()
			return nil
		}
		if mode == PickerModeSession {
			a.sessionCaps = caps
			if spec == "" {
				a.sessionScope = protocol.TaskScope{Base: protocol.ScopeBase_Subtree}
			} else {
				sc, err := cli.ParseScope(spec)
				if err != nil {
					a.cmdresult.Append(ErrorStyle.Render("scope: " + err.Error()))
					return nil
				}
				a.sessionScope = sc
			}
			// The overrides (and their condition bodies) narrow whatever
			// base the defaults have, the plain default included.
			a.sessionOverrides, a.sessionGrantConditions = overrides, grantConds
			a.sessionDelegateCaps, a.sessionDelegateScope = dcaps, dscope
			a.sessionSpawnDepth, a.sessionMaxDescendants = depth, maxDesc
			label := capsLabel(a.sessionCaps) + "  scope=" + cli.ScopeLabel(a.sessionScope)
			if ov := cli.OverridesLabel(a.sessionOverrides); ov != "" {
				label += " +" + ov
			}
			label += "  delegate=" + capsLabel(dcaps) + " delegate-scope=" + cli.ScopeLabel(dscope)
			label += "  spawn-depth=" + authority.LimitLabel(depth) + " max-descendants=" + authority.LimitLabel(maxDesc)
			a.cmdresult.Append(OKStyle.Render("defaults set: ") + label)
			for _, r := range removed {
				a.cmdresult.Append(WarnStyle.Render("defaults: dropped override " + r))
			}
			return nil
		}
		if a.client == nil {
			a.cmdresult.Append(WarnStyle.Render("not connected — wait for the connection or check the server"))
			return nil
		}
		sc, err := cli.ParseScope(spec)
		if err != nil {
			// Unreachable for picker-built specs; surfaced rather
			// than swallowed in case the serializer regresses.
			a.cmdresult.Append(ErrorStyle.Render("scope: " + err.Error()))
			return nil
		}
		opts := cli.SetCapsOpts{
			TaskID:    target,
			GrantOpts: cli.GrantOpts{Caps: &caps, Scope: &sc, Overrides: overrides, GrantConditions: grantConds},
			Cascade:   cascade, KeepConns: keep, ScheduleWrite: schedWrite,
		}
		// The bound is written only when the operator changed it: with
		// --cascade, writing it clamps every descendant to it, and an
		// unchanged default bound would clamp them to nothing.
		if dchanged {
			opts.DelegateCaps, opts.DelegateScope = &dcaps, &dscope
		}
		// Likewise the limits: sent only when edited, on the target only.
		if limitsChanged {
			opts.SpawnDepth, opts.MaxDescendants = &depth, &maxDesc
		}
		// Said as what is SENT; the server's answer follows it.
		for _, r := range removed {
			a.cmdresult.Append(WarnStyle.Render("caps set " + target[:8] + ": sending without override " + r))
		}
		return DoSetCaps(a.client, opts)
	}
	return nil
}

// Runner picker intercepts keys when open: digits or j/k+Enter pick, Esc
// steps back and then cancels. A pick runs the retry the ambiguous result
// carried.
func (a *App) inRunnerPicker(msg tea.KeyMsg) tea.Cmd {
	cmd, label := a.runnerPicker.Key(msg.String(), a.client)
	if label != "" {
		a.cmdresult.Append(OKStyle.Render("pinned runner: ") + label)
	} else if msg.Type == tea.KeyEsc && !a.runnerPicker.IsOpen() {
		a.cmdresult.Append(WarnStyle.Render("runner pick cancelled"))
	}
	return cmd
}

// Watch picker intercepts keys when open: a pick arms the watcher it names.
func (a *App) inWatchPicker(msg tea.KeyMsg) tea.Cmd {
	taskID, sink, since := a.watchPicker.taskID, a.watchPicker.sink, a.watchPicker.progressAt
	c, ok := a.watchPicker.Key(msg)
	if !ok {
		return nil
	}
	a.lastWatch = c.key
	return a.armWatch(taskID, sink, c, since)
}

// Forward-stop picker intercepts keys when open (digit selects, Esc cancels).
func (a *App) inForwardPicker(msg tea.KeyMsg) tea.Cmd {
	if msg.Type == tea.KeyEsc {
		a.forwardPicker.Close()
		return nil
	}
	if sess := a.forwardPicker.Pick(msg.String()); sess != nil {
		a.forwardPicker.Close()
		return a.killLocalForward(sess)
	}
	return nil
}

// Port-forward modal intercepts ALL keys when open.
func (a *App) inPortForwardModal(msg tea.KeyMsg) tea.Cmd {
	switch msg.Type {
	case tea.KeyEsc:
		a.portForwardModal.Close()
		return nil
	case tea.KeyTab:
		a.portForwardModal.ToggleKeep()
		return nil
	case tea.KeyCtrlG:
		a.portForwardModal.ToggleHost()
		return nil
	case tea.KeyCtrlR:
		a.portForwardModal.CycleRoute()
		return nil
	case tea.KeyEnter:
		spec := a.portForwardModal.Spec()
		taskID := a.portForwardModal.TaskID()
		mode := a.portForwardModal.Mode()
		keepIn := ""
		if a.portForwardModal.Keep() {
			keepIn = a.portForwardModal.KeepTarget()
		}
		a.portForwardModal.Close()
		if spec == "" {
			a.cmdresult.Append(WarnStyle.Render("forward cancelled (empty spec)"))
			return nil
		}
		id := a.allocForwardID()
		if keepIn != "" && mode != ForwardLink {
			// Written once the forward registers, so a typo or a bind failure
			// never reaches the file (finishPendingKeep).
			a.pendingKeep[id] = keepIn
		}
		switch mode {
		case ForwardRemote:
			return DoStartRemoteForward(a.client, taskID, spec, id, a.program, false)
		case ForwardLink:
			return DoStartIPLink(a.client, taskID, spec, id, a.program)
		}
		return DoStartPortForward(a.client, taskID, spec, id, a.program, false)
	}
	var pfcmd tea.Cmd
	a.portForwardModal, pfcmd = a.portForwardModal.Update(msg)
	return pfcmd
}

// Raw-connect modal intercepts ALL keys when open: the input line needs
// every printable rune while composing a target or a send line, which
// is also why the pane keys below are arrows and esc rather than
// letters. Esc only HIDES — panes are connections, and closing one is
// `x`. Enter is overloaded by which tab is selected: on [+ new] it
// parses the entered spec and opens a pane tagged with a fresh
// generation; on a live pane it sends the line.
func (a *App) inRawModal(msg tea.KeyMsg) tea.Cmd {
	// Three screens, three key sets. The list has no focused text
	// input, so a letter is free there (`n`); the other two take every
	// printable rune, which is why their actions are chords.
	switch a.rawModal.Mode() {
	case rawModeList:
		switch {
		case msg.Type == tea.KeyEsc:
			a.rawModal.Hide()
			return nil
		case msg.Type == tea.KeyEnter:
			a.rawModal.OpenSelected()
			return nil
		case msg.Type == tea.KeyCtrlX:
			a.rawModal.CloseSelectedPane()
			return nil
		case msg.String() == "n":
			a.rawModal.BeginNew()
			return nil
		}
		return a.rawModal.UpdateList(msg)

	case rawModeNew:
		switch msg.Type {
		case tea.KeyEsc:
			a.rawModal.BackToList()
			return nil
		case tea.KeyCtrlG:
			a.rawModal.ToggleHost()
			return nil
		case tea.KeyCtrlR:
			a.rawModal.CycleRoute()
			return nil
		case tea.KeyEnter:
			// Reported inside the modal: cmdresult is behind it.
			host, port, ok := a.rawModal.TargetOrError()
			if !ok {
				return nil
			}
			// Each attempt gets its own generation and its own pane, so
			// two attempts can never share one — which is what used to
			// let the loser's close tear down the winner.
			a.rawGenSeq++
			gen := a.rawGenSeq
			taskID := a.rawModal.TaskID()
			onHost := a.rawModal.OnHost()
			a.rawModal.AddPane(taskID, host, port, onHost, gen)
			return DoStartRawForward(a.client, taskID, host, port, onHost, a.rawModal.Route(), gen, a.program)
		}
		var rmcmd tea.Cmd
		a.rawModal, rmcmd = a.rawModal.Update(msg)
		return rmcmd
	}

	// rawModeView.
	switch msg.Type {
	case tea.KeyEsc:
		a.rawModal.BackToList()
		return nil
	case tea.KeyCtrlX:
		a.rawModal.CloseSelectedPane()
		return nil
	case tea.KeyCtrlT:
		a.rawModal.ToggleForm()
		return nil
	case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown:
		if !a.rawModal.InForm() {
			return a.rawModal.ScrollViewport(msg)
		}
	}
	if a.rawModal.InForm() {
		switch msg.Type {
		case tea.KeyTab:
			a.rawModal.FormNextField()
			return nil
		case tea.KeyLeft, tea.KeyRight:
			d := 1
			if msg.Type == tea.KeyLeft {
				d = -1
			}
			a.rawModal.FormCycleMethod(d)
			return nil
		case tea.KeyEnter:
			if err := a.rawModal.SendForm(); err != nil {
				a.rawModal.SetActiveNote(err.Error())
			}
			a.rawModal.Refresh()
			return nil
		}
		return a.rawModal.UpdateForm(msg)
	}
	switch msg.Type {
	case tea.KeyCtrlR:
		a.rawModal.ToggleHex()
		return nil
	case tea.KeyCtrlO:
		a.rawModal.CycleNewline()
		return nil
	case tea.KeyEnter:
		if p := a.rawModal.ActivePane(); p != nil && p.live {
			// SendEntry applies the mode: hex sends exact bytes, text
			// appends the selected terminator. A hex typo is reported
			// on the pane and sends nothing.
			if err := a.rawModal.SendEntry(); err != nil {
				if strings.HasPrefix(err.Error(), "hex:") {
					a.rawModal.SetActiveNote(err.Error())
				} else {
					a.rawModal.MarkClosed(p.gen, "raw connect: "+err.Error())
				}
			}
			a.rawModal.Refresh()
		}
		return nil
	}
	var rmcmd tea.Cmd
	a.rawModal, rmcmd = a.rawModal.Update(msg)
	return rmcmd
}

// Caps audit: move, expand a capability, or leave for the creator tree —
// enter on a holder shows that task there, t marks a capability's holders.
// Re-grant is then the task row's own `a`.
func (a *App) inCapsAuditModal(msg tea.KeyMsg) tea.Cmd {
	// A fast `jj` arrives as one KeyRunes message; take it a key at a time.
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 {
		var cmds []tea.Cmd
		for _, r := range msg.Runes {
			if !a.capsAuditModal.IsOpen() {
				break
			}
			cmds = append(cmds, a.inCapsAuditModal(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}))
		}
		return tea.Batch(cmds...)
	}
	switch msg.String() {
	case "esc", "q":
		a.capsAuditModal.Close()
	case "up", "k":
		a.capsAuditModal.Move(-1)
	case "down", "j":
		a.capsAuditModal.Move(1)
	case "a":
		a.capsAuditModal.ToggleEnded()
	case "e":
		a.capsAuditModal.ToggleEmpty()
	case "enter":
		if id, ok := a.capsAuditModal.Enter(); ok {
			a.jumpToTask(id)
		}
	case "t":
		if c, ok := a.capsAuditModal.SelectedCap(); ok {
			a.markBit(c)
		}
	}
	return nil
}

// The influence screen: move, put another task in the middle, go back, or
// leave for the creator tree.
func (a *App) inInfluence(msg tea.KeyMsg) tea.Cmd {
	// A fast `jj` arrives as one KeyRunes message; take it a key at a time.
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 {
		var cmds []tea.Cmd
		for _, r := range msg.Runes {
			if !a.influence.IsOpen() {
				break
			}
			cmds = append(cmds, a.inInfluence(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}))
		}
		return tea.Batch(cmds...)
	}
	switch msg.String() {
	case "esc", "q":
		a.influence.Close()
	case "up", "k":
		a.influence.Move(-1)
	case "down", "j":
		a.influence.Move(1)
	case "enter":
		a.influence.Enter()
	case "backspace":
		a.influence.Back()
	case "t":
		if id := a.influence.Selected(); id != "" {
			a.influence.Close()
			a.jumpToTask(id)
		}
	}
	return nil
}

// The keep form (opened with t from the d popup) owns every key while open:
// ↑/↓ pick the run, Enter sends, Esc returns to the popup.
func (a *App) inRecordKeep(msg tea.KeyMsg) tea.Cmd {
	switch msg.Type {
	case tea.KeyEsc:
		a.recordKeep.Close()
		return nil
	case tea.KeyUp:
		a.recordKeep.Step(-1)
		return nil
	case tea.KeyDown:
		a.recordKeep.Step(+1)
		return nil
	case tea.KeyEnter:
		if a.recordKeep.Pending() {
			return nil // one request at a time
		}
		forever, ttl, err := a.recordKeep.Values()
		if err != nil {
			a.recordKeep.Answered(err)
			return nil
		}
		a.recordKeep.Submitted()
		return recordKeepCmd(a.client, a.recordKeep.Ref(), forever, ttl)
	}
	return a.recordKeep.Update(msg)
}

// Background form intercepts ALL keys when open (pillar A spec, A-D15).
func (a *App) inBgForm(msg tea.KeyMsg) tea.Cmd {
	if msg.Type == tea.KeyEnter && a.bgform.AuthorityFocused() && !a.bgform.Pending() {
		// The authority row: the picker edits it and hands it back.
		a.bgform.Hide()
		a.authorityPicker.SetSize(a.width, a.overlayHeight())
		a.authorityPicker.OpenSchedule(a.bgform.Authority(), a.tasks.Rows())
		if a.client != nil {
			return DoActionViews(a.client, "picker")
		}
		return nil
	}
	switch msg.Type {
	case tea.KeyEsc:
		a.bgform.Close()
		return nil
	case tea.KeyTab:
		a.bgform.Cycle(+1)
		return nil
	case tea.KeyShiftTab:
		a.bgform.Cycle(-1)
		return nil
	case tea.KeyCtrlJ:
		if a.bgform.Pending() {
			return nil // one request at a time
		}
		if a.bgform.IsScheduleEdit() {
			// Only what changed, as `schedule edit`'s line, through the verb's
			// own parser; an untouched form sends nothing (a bare edit would
			// still re-grant the stored authority).
			args, err := a.bgform.ScheduleEditArgs()
			if err == nil && len(args) == 1 {
				a.cmdresult.Append(fmt.Sprintf("schedule edit %s: nothing changed; nothing sent", shortTaskID(args[0])))
				a.bgform.Close()
				return nil
			}
			if err == nil {
				var v verb.ScheduleSpecAction
				if v, err = verb.ParseCmdScheduleEdit(verb.TUI, args, nil); err == nil {
					a.bgform.Submitted()
					if cmd := (tuiVerbs{a}).ScheduleEdit(v); cmd != nil {
						return cmd
					}
					err = errors.New("not connected to server")
				}
			}
			a.bgform.Answered(err)
			return nil
		}
		if a.bgform.IsSchedule() {
			// The form becomes the `schedule new` line the command line would
			// parse, so the one request builder is the verb's.
			args, err := a.bgform.ScheduleArgs(a.resolveTaskPrefix)
			if err == nil {
				var v verb.ScheduleSpecAction
				if v, err = verb.ParseCmdScheduleNew(verb.TUI, args, nil); err == nil {
					a.bgform.Submitted()
					if cmd := (tuiVerbs{a}).ScheduleNew(v); cmd != nil {
						return cmd
					}
					// A nil Cmd for `schedule new` is scheduleRecord's
					// "not connected": nothing was sent, so no answer comes.
					err = errors.New("not connected to server")
				}
			}
			a.bgform.Answered(err)
			return nil
		}
		flags, agent, err := a.bgform.Values()
		if err != nil {
			a.bgform.Answered(err)
			return nil
		}
		args, err := a.bgform.ExtraArgs()
		if err != nil {
			a.bgform.Answered(err)
			return nil
		}
		// The form stays open until the answer (SessionStartedMsg /
		// SessionModeResultMsg), so a refusal does not lose what was typed.
		f := a.bgform
		a.bgform.Submitted()
		if f.IsSwitch() {
			return DoSessionMode(a.client, f.SwitchID(), true, flags.Conditions())
		}
		size := TermSize{Rows: uint16(a.height), Cols: uint16(a.width)}
		return DoStartDetachedSession(a.client, f.Repo(), resumeSelectorOpts(f.Pin()), args, f.ResumeID(), a.authority(),
			false, f.ResumeConversation(), false, agent, size, f.Stream(), flags)
	}
	return a.bgform.Update(msg)
}
