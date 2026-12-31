//go:build js

// Command harness-webui-wasm is the wasm entry binary for the browser web UI.
// It exposes a Promise-based JS API on window.harness so the page-side
// JavaScript can drive the harness CLI flows (connect / list / cancel /
// watch / prune / interactive*) without bundling a transport-aware
// JS client. See docs/superpowers/specs/2026-04-26-wasm-transport-design.md.
//
// The wasm side reuses the same cli.* helpers as the native CLI; the
// transport.WebSocketEndpoint chooses the wasm-specific implementation via
// build tags (transport/websocket_wasm.go). This file is the only piece
// that is wasm-only by build tag.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"flag"
	"io"

	"github.com/on-keyday/agent-harness/actiondef"
	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/buildinfo"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/cliopts"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/streamagent"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
	"github.com/on-keyday/objtrsf/objproto"
)

var (
	rootCtx context.Context

	clientMu sync.Mutex
	client   *cli.Client

	connStateHandler  js.Value
	connStateHandlerM sync.Mutex
)

// callerLabel is Caller.Label, or "" when none was recorded, so the page can
// omit the field.
func callerLabel(c protocol.Caller) string {
	if c.Kind == protocol.CallerKind_Unspecified {
		return ""
	}
	return c.Label()
}

// creatorShort returns the first 8 hex chars of a creator task id, or "" when
// the task was not created by an agent (zero id).
func creatorShort(t protocol.TaskID) string {
	if t.Id == ([16]byte{}) {
		return ""
	}
	return hex.EncodeToString(t.Id[:])[:8]
}

// creatorFull is the untruncated form of creatorShort ("" for the zero id).
func creatorFull(t protocol.TaskID) string {
	if t.Id == ([16]byte{}) {
		return ""
	}
	return hex.EncodeToString(t.Id[:])
}

// outputIdleMs maps the wire pair (last_output_at, output_idle_ms) to the JS
// convention: the server-computed idle age in ms, or -1 when the task has no
// live interactive session output (last_output_at == 0, where output_idle_ms
// would ambiguously read as "0ms ago").
func outputIdleMs(t protocol.TaskInfo) float64 {
	if t.LastOutputAt == 0 {
		return -1
	}
	return float64(t.OutputIdleMs)
}

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rootCtx = ctx

	js.Global().Set("harness", js.ValueOf(map[string]any{
		"connect":               js.FuncOf(harnessConnect),
		"list":                  js.FuncOf(harnessList),
		"restore":               js.FuncOf(harnessRestore),
		"restorable":            js.FuncOf(harnessRestorable),
		"snapshot":              js.FuncOf(harnessSnapshot),
		"overview":              js.FuncOf(harnessOverview),
		"topology":              js.FuncOf(harnessTopology),
		"principal":             js.FuncOf(harnessPrincipal),
		"gridSet":               js.FuncOf(harnessGridSet),
		"previewStart":          js.FuncOf(harnessPreviewStart),
		"streamStart":           js.FuncOf(harnessStreamStart),
		"streamStop":            js.FuncOf(harnessStreamStop),
		"streamPaneStart":       js.FuncOf(harnessStreamPaneStart),
		"streamPaneStop":        js.FuncOf(harnessStreamPaneStop),
		"streamTurn":            js.FuncOf(harnessStreamTurn),
		"streamApprove":         js.FuncOf(harnessStreamApprove),
		"streamAnswer":          js.FuncOf(harnessStreamAnswer),
		"questionSummary":       js.FuncOf(harnessQuestionSummary),
		"questionComplete":      js.FuncOf(harnessQuestionComplete),
		"streamInterrupt":       js.FuncOf(harnessStreamInterrupt),
		"streamFinish":          js.FuncOf(harnessStreamFinish),
		"previewStop":           js.FuncOf(harnessPreviewStop),
		"reconnectNow":          js.FuncOf(harnessReconnectNow),
		"setLowBandwidth":       js.FuncOf(harnessSetLowBandwidth),
		"setPageVisible":        js.FuncOf(harnessSetPageVisible),
		"probeConnection":       js.FuncOf(harnessProbeConnection),
		"previewInput":          js.FuncOf(harnessPreviewInput),
		"cancel":                js.FuncOf(harnessCancel),
		"watch":                 js.FuncOf(harnessWatch),
		"prune":                 js.FuncOf(harnessPrune),
		"startInteractive":      js.FuncOf(harnessStartInteractive),
		"sessionMode":           js.FuncOf(harnessSessionMode),
		"recordList":            js.FuncOf(harnessRecordList),
		"recordGet":             js.FuncOf(harnessRecordGet),
		"recordDelete":          js.FuncOf(harnessRecordDelete),
		"recordKeep":            js.FuncOf(harnessRecordKeep),
		"recordSwitch":          js.FuncOf(harnessRecordSwitch),
		"transcriptSessions":    js.FuncOf(harnessTranscriptSessions),
		"transcriptFiles":       js.FuncOf(harnessTranscriptFiles),
		"transcriptGet":         js.FuncOf(harnessTranscriptGet),
		"transcriptLastMessage": js.FuncOf(harnessTranscriptLastMessage),
		"transcriptTiming":      js.FuncOf(harnessTranscriptTiming),
		"transcriptUsage":       js.FuncOf(harnessTranscriptUsage),
		"scheduleCreate":        js.FuncOf(harnessScheduleCreate),
		"scheduleEdit":          js.FuncOf(harnessScheduleEdit),
		"scheduleDelete":        js.FuncOf(harnessScheduleDelete),
		"scheduleRun":           js.FuncOf(harnessScheduleRun),
		"scheduleList":          js.FuncOf(harnessScheduleList),
		"scheduleShow":          js.FuncOf(harnessScheduleShow),
		"workspaceCopies":       js.FuncOf(harnessWorkspaceCopies),
		"workspaceOpen":         js.FuncOf(harnessWorkspaceOpen),
		"workspaceBlank":        js.FuncOf(harnessWorkspaceBlank),
		"workspaceFormCheck":    js.FuncOf(harnessWorkspaceFormCheck),
		"workspacePush":         js.FuncOf(harnessWorkspacePush),
		"workspaceRm":           js.FuncOf(harnessWorkspaceRm),
		"workspaceRename":       js.FuncOf(harnessWorkspaceRename),
		"issueNew":              js.FuncOf(harnessIssueNew),
		"issueEdit":             js.FuncOf(harnessIssueEdit),
		"issuePropose":          js.FuncOf(harnessIssuePropose),
		"issueDecide":           js.FuncOf(harnessIssueDecide),
		"issueClose":            js.FuncOf(harnessIssueClose),
		"issueReopen":           js.FuncOf(harnessIssueReopen),
		"issueRm":               js.FuncOf(harnessIssueRm),
		"issueArchive":          js.FuncOf(harnessIssueArchive),
		"issueUnarchive":        js.FuncOf(harnessIssueUnarchive),
		"issueList":             js.FuncOf(harnessIssueList),
		"issueShow":             js.FuncOf(harnessIssueShow),
		"issueStats":            js.FuncOf(harnessIssueStats),
		"issueStatsRows":        js.FuncOf(harnessIssueStatsRows),
		"issueStatsCompute":     js.FuncOf(harnessIssueStatsCompute),
		"capsRequestList":       js.FuncOf(harnessCapsRequestList),
		"capsRequestDecide":     js.FuncOf(harnessCapsRequestDecide),
		"capsRequestForget":     js.FuncOf(harnessCapsRequestForget),
		"credentialNew":         js.FuncOf(harnessCredentialNew),
		"credentialRekey":       js.FuncOf(harnessCredentialRekey),
		"credentialList":        js.FuncOf(harnessCredentialList),
		"credentialRevoke":      js.FuncOf(harnessCredentialRevoke),
		"taskRename":            js.FuncOf(harnessTaskRename),
		"sendInteractive":       js.FuncOf(harnessSendInteractive),
		"resizeInteractive":     js.FuncOf(harnessResizeInteractive),
		"detachInteractive":     js.FuncOf(harnessDetachInteractive),
		"attachSession":         js.FuncOf(harnessAttachSession),
		"onConnectionChange":    js.FuncOf(harnessOnConnectionChange),
		"fileLs":                js.FuncOf(harnessFileLs),
		"fileDelete":            js.FuncOf(harnessFileDelete),
		"fileMkdir":             js.FuncOf(harnessFileMkdir),
		"filePushBytes":         js.FuncOf(harnessFilePushBytes),
		"filePullBytes":         js.FuncOf(harnessFilePullBytes),
		"filePullBytesRange":    js.FuncOf(harnessFilePullBytesRange),
		"filePullDirBytes":      js.FuncOf(harnessFilePullDirBytes),
		"fileEditLoad":          js.FuncOf(harnessFileEditLoad),
		"fileEditCommit":        js.FuncOf(harnessFileEditCommit),
		"fileEditEncode":        js.FuncOf(harnessFileEditEncode),
		"gitQuery":              js.FuncOf(harnessGitQuery),
		"execRun":               js.FuncOf(harnessExecRun),
		"execRunList":           js.FuncOf(harnessExecRunList),
		"execRunKill":           js.FuncOf(harnessExecRunKill),
		"awaitIdleList":         js.FuncOf(harnessAwaitIdleList),
		"awaitIdleKill":         js.FuncOf(harnessAwaitIdleKill),
		"execArgvText":          js.FuncOf(harnessExecArgvText),
		"serverDialRunner":      js.FuncOf(harnessServerDialRunner),
		"serverLog":             js.FuncOf(harnessServerLog),
		"runnerLog":             js.FuncOf(harnessRunnerLog),
		"runnerEnroll":          js.FuncOf(harnessRunnerEnroll),
		"runnerServes":          js.FuncOf(harnessRunnerServes),
		"userAdd":               js.FuncOf(harnessUserAdd),
		"userRekey":             js.FuncOf(harnessUserRekey),
		"userList":              js.FuncOf(harnessUserList),
		"userEnable":            js.FuncOf(harnessUserEnable),
		"userExpiry":            js.FuncOf(harnessUserExpiry),
		"userInvite":            js.FuncOf(harnessUserInvite),
		"userUnlink":            js.FuncOf(harnessUserUnlink),
		"userLogins":            js.FuncOf(harnessUserLogins),
		"loginKey":              js.FuncOf(harnessLoginKey),
		"loginSign":             js.FuncOf(harnessLoginSign),
		"logout":                js.FuncOf(harnessLogout),
		"oidcList":              js.FuncOf(harnessOidcList),
		"oidcSet":               js.FuncOf(harnessOidcSet),
		"oidcProviderSet":       js.FuncOf(harnessOidcProviderSet),
		"oidcProviderRm":        js.FuncOf(harnessOidcProviderRm),
		"userDisable":           js.FuncOf(harnessUserDisable),
		"userRm":                js.FuncOf(harnessUserRm),
		"runnerKeys":            js.FuncOf(harnessRunnerKeys),
		"actionPut":             js.FuncOf(harnessActionPut),
		"actionRemove":          js.FuncOf(harnessActionRemove),
		"actionList":            js.FuncOf(harnessActionList),
		"runnerUnenroll":        js.FuncOf(harnessRunnerUnenroll),
		"runnerDialAdd":         js.FuncOf(harnessRunnerDialAdd),
		"runnerDialList":        js.FuncOf(harnessRunnerDialList),
		"runnerDialRemove":      js.FuncOf(harnessRunnerDialRemove),
		"runnerKick":            js.FuncOf(harnessRunnerKick),
		"runnerDrain":           js.FuncOf(harnessRunnerDrain),
		"runnerUpdate":          js.FuncOf(harnessRunnerUpdate),
		"actionViews":           js.FuncOf(harnessActionViews),
		"actionPutForm":         js.FuncOf(harnessActionPutForm),
		"runnerKeyViews":        js.FuncOf(harnessRunnerKeyViews),
		"runnerDialViews":       js.FuncOf(harnessRunnerDialViews),
		"runnerUnenrollOffer":   js.FuncOf(harnessRunnerUnenrollOffer),
		"runnerKickOffer":       js.FuncOf(harnessRunnerKickOffer),
		"runnerMaintOffer":      js.FuncOf(harnessRunnerMaintOffer),
		"serverMaintOffer":      js.FuncOf(harnessServerMaintOffer),
		"runnerMaint":           js.FuncOf(harnessRunnerMaint),
		"serverMaint":           js.FuncOf(harnessServerMaint),
		"runnerRootsAdd":        js.FuncOf(harnessRunnerRootsAdd),
		"runnerRootsSet":        js.FuncOf(harnessRunnerRootsSet),
		"runnerRootsRemove":     js.FuncOf(harnessRunnerRootsRemove),
		"runnerMaxTasks":        js.FuncOf(harnessRunnerMaxTasks),
		"runnerDataRoutes":      js.FuncOf(harnessRunnerDataRoutes),
		"actionFormCheck":       js.FuncOf(harnessActionFormCheck),
		"scheduleForm":          js.FuncOf(harnessScheduleForm),
		"scheduleEditArgs":      js.FuncOf(harnessScheduleEditArgs),
		"actionTokenValid":      js.FuncOf(harnessActionTokenValid),
		"help":                  js.FuncOf(harnessHelp),
		"dispatch":              js.FuncOf(harnessDispatch),
		"sendNotification":      js.FuncOf(harnessSendNotification),
		"awaitIdle":             js.FuncOf(harnessAwaitIdle),
		"awaitProgress":         js.FuncOf(harnessAwaitProgress),
		"progressClear":         js.FuncOf(harnessProgressClear),
		"watchNotifications":    js.FuncOf(harnessWatchNotifications),
		"capList":               js.FuncOf(harnessCapList),
		"capsCatalog":           js.FuncOf(harnessCapsCatalog),
		"capsAudit":             js.FuncOf(harnessCapsAudit),
		"capsAuditText":         js.FuncOf(harnessCapsAuditText),
		"capsReachText":         js.FuncOf(harnessCapsReachText),
		"reachOf":               js.FuncOf(harnessReachOf),
		"influenceOf":           js.FuncOf(harnessInfluenceOf),
		"capsWhatIfText":        js.FuncOf(harnessCapsWhatIfText),
		"whatIf":                js.FuncOf(harnessWhatIf),
		"capsAuditOrder":        js.FuncOf(harnessCapsAuditOrder),
		"orderTasks":            js.FuncOf(harnessOrderTasks),
		"parseAuthority":        js.FuncOf(harnessParseAuthority),
		"scopeForms":            js.FuncOf(harnessScopeForms),
		"scopeSpec":             js.FuncOf(harnessScopeSpec),
		"agentsUnbound":         js.FuncOf(harnessAgentsUnbound),
		"condNameText":          js.FuncOf(harnessCondNameText),
		"storeKinds":            js.FuncOf(harnessStoreKinds),
		"onOpenWarning":         js.FuncOf(harnessOnOpenWarning),
		"setCaps":               js.FuncOf(harnessSetCaps),
		"setParent":             js.FuncOf(harnessSetParent),
		"boardTopics":           js.FuncOf(harnessBoardTopics),
		"boardRead":             js.FuncOf(harnessBoardRead),
		"boardThread":           js.FuncOf(harnessBoardThread),
		"boardPurge":            js.FuncOf(harnessBoardPurge),
		"boardRetract":          js.FuncOf(harnessBoardRetract),
		"boardContactsClear":    js.FuncOf(harnessBoardContactsClear),
		"boardMembership":       js.FuncOf(harnessBoardMembership),
		"boardJoinable": js.FuncOf(func(this js.Value, args []js.Value) any {
			return len(args) > 0 && agentboard.JoinableName(args[0].String())
		}),
		"boardSend":   js.FuncOf(harnessBoardSend),
		"boardWake":   js.FuncOf(harnessBoardWake),
		"boardRetain": js.FuncOf(harnessBoardRetain),
		// Flush and archives; defined at the end of this file.
		"boardFlush":        js.FuncOf(harnessBoardFlush),
		"boardArchive":      js.FuncOf(harnessBoardArchive),
		"boardArchives":     js.FuncOf(harnessBoardArchives),
		"boardArchiveRead":  js.FuncOf(harnessBoardArchiveRead),
		"boardArchivePurge": js.FuncOf(harnessBoardArchivePurge),
		"boardUnretain":     js.FuncOf(harnessBoardUnretain),
		// Synchronous: the server's own rule, so the page offers Retain only
		// where the server would accept it.
		"boardRetainable": js.FuncOf(func(this js.Value, args []js.Value) any {
			return len(args) > 0 && agentboard.Retainable(args[0].String())
		}),
		"boardRetractThread": js.FuncOf(harnessBoardThreadOp(cli.ThreadRetract, "boardRetractThread")),
		"boardPurgeThread":   js.FuncOf(harnessBoardThreadOp(cli.ThreadPurge, "boardPurgeThread")),
		"boardSubscribers":   js.FuncOf(harnessBoardSubscribers),
		"forwardKill":        js.FuncOf(harnessForwardKill),
		"parseCommand":       js.FuncOf(harnessParseCommand),
		"pathsForSurface":    js.FuncOf(harnessPathsForSurface),
		"parseGit":           js.FuncOf(harnessParseGit),
		"forwardTap":         js.FuncOf(harnessForwardTap),
		"execTap":            js.FuncOf(harnessExecTap),
		"forwardList":        js.FuncOf(harnessForwardList),
		"trsfState":          js.FuncOf(harnessTrsfState),
		"parseDurationMs":    js.FuncOf(harnessParseDurationMs),
		"rawOpen":            js.FuncOf(harnessRawOpen),
		"rawSend":            js.FuncOf(harnessRawSend),
		"rawSendHTTP":        js.FuncOf(harnessRawSendHTTP),
		"rawClose":           js.FuncOf(harnessRawClose),
		"httpFetch":          js.FuncOf(harnessHTTPFetch),
		"previewPinOpen":     js.FuncOf(harnessPreviewPinOpen),
		"previewPinFetch":    js.FuncOf(harnessPreviewPinFetch),
		"previewPinClose":    js.FuncOf(harnessPreviewPinClose),
	}))

	slog.Info("harness-webui-wasm started")
	select {} // keep runtime alive
}

// trsfPanel is the page's transport reading, held here rather than in JS
// because the reading is a SERIES: several of its counters mean nothing as a
// single sample, and the derivation that turns two of them into BLOCK% / WAIT
// / the delta columns is cli.TrsfSampler, shared with the CLI table and the
// TUI modal. The page gets rendered strings and does no arithmetic on a
// counter — the alternative is a third implementation of the absent-vs-zero
// rule in JavaScript, which is the shape scopeSpecFor/scopeSpecJS took.
//
// target is the answerer the series belongs to. Reading a different one starts
// a fresh series: its counters are not the previous one's, and the elapsed
// across the switch measures nothing that happened on it.
var trsfPanel struct {
	mu      sync.Mutex
	sampler cli.TrsfSampler
	peer    cli.TrsfPeer
}

// harnessTrsfState reads congestion state and returns it as already-rendered
// rows. Neither runner nor client asks the SERVER about its own connections;
// client names a CLIENT connection, which is reachable no other way.
//
// reset starts a fresh series — the page passes it when the panel is opened,
// so a reading taken minutes after the last one is not presented as a delta
// over an interval nobody watched.
//
//	harness.trsfState({runner, client, reset}) -> Promise<[{cid, role, task, …}]>
func harnessTrsfState(this js.Value, args []js.Value) any {
	runner, client, reset := "", "", false
	if len(args) > 0 && args[0].Type() == js.TypeObject {
		if v := args[0].Get("runner"); v.Type() == js.TypeString {
			runner = v.String()
		}
		if v := args[0].Get("client"); v.Type() == js.TypeString {
			client = v.String()
		}
		reset = args[0].Get("reset").Truthy()
	}
	peer, perr := cli.TrsfPeerFor(runner, client)
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			// Held across the read so two overlapping polls cannot interleave
			// their samples and compute a delta against the wrong reading.
			// The page also skips a tick while one is in flight; this is the
			// half that does not depend on the page being careful.
			trsfPanel.mu.Lock()
			defer trsfPanel.mu.Unlock()
			if perr != nil {
				rejectErr(reject, perr)
				return
			}
			// Keyed on the whole peer: aiming from a runner to a client with
			// the same cid string would otherwise carry a series across two
			// hosts, which is the thing resetting exists to prevent.
			if reset || trsfPanel.peer != peer {
				trsfPanel.sampler = cli.TrsfSampler{}
				trsfPanel.peer = peer
			}
			conns, sampledAt, err := c.TrsfStateOn(rootCtx, peer)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			rows := trsfPanel.sampler.Observe(conns, sampledAt)
			out := make([]any, 0, len(rows))
			for _, r := range rows {
				out = append(out, map[string]any{
					"cid": r.CID, "role": strings.ToLower(r.Role), "task": r.Task,
					"cwnd": r.Cwnd, "inflight": r.InFlight, "srtt": r.SRTT,
					"queue": r.Queue, "loss": r.LossD, "spur": r.SpurD,
					"loop": r.LoopD, "block": r.BlockPct, "wait": r.Wait,
				})
			}
			resolve.Invoke(js.ValueOf(out))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessForwardList reads the port-forward registry live, as already-rendered
// snapshot rows — the same shape the 5s poll puts in the page's cache.
//
// It exists for ONE caller: `forward ls --drops`. The bare listing reads the
// cache and must keep doing so, because the text it prints sits under a panel
// drawn from that same cache and a second fetch is how two renderings of one
// thing come to disagree. --drops asks something the snapshot never asks and
// should not: a telemetry round trip to the client and to the runner, for
// every udp forward, which on a 5s timer would be load rather than diagnosis.
//
// So the split is the one `conns --trsf` already makes — the tab is snapshot
// fed, the reading beside it is a live call made while somebody is looking.
//
//	harness.forwardList({askEndpoints}) -> Promise<[{forward_id, spec, traffic, counters, …}]>
func harnessForwardList(this js.Value, args []js.Value) any {
	askEndpoints := false
	if len(args) > 0 && args[0].Type() == js.TypeObject {
		askEndpoints = args[0].Get("askEndpoints").Truthy()
	}
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			rows, err := c.PortForwardListWith(rootCtx, cli.ForwardListQuery{AskEndpoints: askEndpoints})
			if err != nil {
				rejectErr(reject, err)
				return
			}
			out := make([]any, 0, len(rows))
			for i := range rows {
				out = append(out, cli.ForwardSnapshotRow(&rows[i]))
			}
			resolve.Invoke(js.ValueOf(out))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessParseDurationMs parses a Go duration string ("200ms", "1s") to
// milliseconds, so `conns --trsf --watch 200ms` means the same thing typed
// into the page as typed at the CLI.
//
// Here rather than in JS for the reason the scope grammar is: a second parser
// in another language is a copy that cannot fail loudly when the first one
// grows. Returns {error} for anything ParseDuration refuses, and for a
// non-positive value — which would spin the poll rather than pace it.
//
//	harness.parseDurationMs("200ms") -> {ms: 200} | {error: "..."}
func harnessParseDurationMs(this js.Value, args []js.Value) any {
	if len(args) == 0 || args[0].Type() != js.TypeString {
		return js.ValueOf(map[string]any{"error": "parseDurationMs: want a string"})
	}
	s := args[0].String()
	d, err := time.ParseDuration(s)
	if err != nil {
		return js.ValueOf(map[string]any{"error": err.Error()})
	}
	if d <= 0 {
		return js.ValueOf(map[string]any{"error": fmt.Sprintf("%q: want a positive duration", s)})
	}
	return js.ValueOf(map[string]any{"ms": float64(d / time.Millisecond)})
}

// rejectErr wraps a Go error as a JS Error and rejects the Promise with it.
// Centralised so every call site produces the same { message } shape on the
// JS side.
func rejectErr(reject js.Value, err error) {
	reject.Invoke(js.Global().Get("Error").New(err.Error()))
}

// currentClient returns the connected *cli.Client or an explanatory error if
// harness.connect has not yet been called. Every harness.* method that needs
// a live connection short-circuits with this.
func currentClient() (*cli.Client, error) {
	clientMu.Lock()
	defer clientMu.Unlock()
	if client == nil {
		return nil, errors.New("not connected; call harness.connect first")
	}
	return client, nil
}

// waitForClient blocks until a live client handle is installed and returns it,
// or returns ctx.Err() once ctx is done.
//
// Reconnect ordering: PersistLoop emits Connected (connauth/persist.go) — which the
// JS layer turns into an onConnectionChange('connected') that re-invokes the
// watch starters below — BEFORE onConnect installs the new handle into `client`
// and completes SayHello. So during the reconnect window currentClient() is
// transiently nil. The stream starters must WAIT for the fresh handle rather
// than snapshot-once-and-give-up; otherwise a reconnect permanently kills the
// stream (e.g. the notification feed stops updating until a full page reload).
// First connect avoids this because the starters are registered only after
// `await harness.connect()` resolves, which already gates on `client` being set.
func waitForClient(ctx context.Context) (*cli.Client, error) {
	for {
		clientMu.Lock()
		c := client
		clientMu.Unlock()
		if c != nil {
			return c, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// harnessConnect dials the server at a URL (ws:// or wss://, with the path) or
// at a CID string. A host name works in the URL only: the browser resolves it,
// and Go cannot here.
//
//	harness.connect("ws:127.0.0.1:8539-*"):                 one-shot, persist=false (compat)
//	harness.connect("wss://...", { persist: true, pingInterval: "15s" }):
//	                                                         options bag, persist defaults to true
func harnessConnect(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 1 {
				rejectErr(reject, errors.New("connect: missing CID arg"))
				return
			}
			cid, err := cliopts.ResolveServerCID(args[0].String())
			if err != nil {
				rejectErr(reject, fmt.Errorf("server address: %w", err))
				return
			}

			persist := false
			pingInterval := 15 * time.Second
			if len(args) >= 2 && args[1].Type() == js.TypeObject {
				persist = true // options-bag form defaults to persist:true
				if v := args[1].Get("persist"); v.Type() == js.TypeBoolean {
					persist = v.Bool()
				}
				if v := args[1].Get("pingInterval"); v.Type() == js.TypeString {
					if d, err := time.ParseDuration(v.String()); err == nil {
						pingInterval = d
					}
				}
			}
			_ = pingInterval // peer.DialConfig.PingInterval default (15s) is used; future hook for override

			started := make(chan struct{})
			var startedOnce sync.Once
			peerCIDLocal := cid

			// ONE endpoint for this page's life. Each reconnect builds a fresh
			// *cli.Client (Dial binds the handshake and handlers to one conn)
			// on the SAME endpoint — see peer.StartEndpointMaintenance.
			endpoint, epErr := cli.NewProcessEndpoint(peerCIDLocal)
			if epErr != nil {
				rejectErr(reject, fmt.Errorf("endpoint: %w", epErr))
				return
			}
			dropUnderlay.Store(&underlayDropper{ep: endpoint, addr: peerCIDLocal.Addr})

			go func() {
				err := connauth.PersistLoop(rootCtx,
					func(dialCtx context.Context) (connauth.PersistHandle, error) {
						c, derr := cli.DialWith(dialCtx, endpoint, peerCIDLocal, protocol.ClientSurface_Webui)
						if derr != nil {
							return nil, derr
						}
						return cli.NewClientHandle(c), nil
					},
					func(runCtx context.Context, h connauth.PersistHandle) error {
						handle := h.(*cli.ClientHandle)
						clientMu.Lock()
						client = handle.C
						clientMu.Unlock()
						startedOnce.Do(func() { close(started) })
						<-runCtx.Done()
						clientMu.Lock()
						client = nil
						clientMu.Unlock()
						return nil
					},
					connauth.PersistConfig{
						Enabled:      persist,
						Kick:         reconnectKick,
						MaxBackoffFn: persistMaxBackoff,
						// Without this a page whose first socket went dead retried
						// on that socket forever.
						BeforeRedial: dropServerSocket,
						OnState: func(s connauth.PersistState) {
							notifyConnState(s)
						},
					})
				if err != nil && !errors.Is(err, context.Canceled) {
					notifyConnState(connauth.PersistState{Phase: connauth.PersistPhaseClosed, LastError: err})
				}
			}()

			select {
			case <-started:
				resolve.Invoke(js.ValueOf(map[string]any{}))
			case <-rootCtx.Done():
				rejectErr(reject, rootCtx.Err())
			case <-time.After(30 * time.Second):
				rejectErr(reject, errors.New("connect: initial dial timed out (still retrying in background if persist=true)"))
			}
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

func notifyConnState(s connauth.PersistState) {
	connStateHandlerM.Lock()
	h := connStateHandler
	connStateHandlerM.Unlock()
	if h.IsUndefined() || h.IsNull() {
		return
	}
	phaseStr := "connecting"
	switch s.Phase {
	case connauth.PersistPhaseConnected:
		phaseStr = "connected"
	case connauth.PersistPhaseReconnecting:
		phaseStr = "reconnecting"
	case connauth.PersistPhaseClosed:
		phaseStr = "closed"
	}
	payload := map[string]any{
		"phase":   phaseStr,
		"attempt": s.Attempt,
	}
	if s.NextRetry > 0 {
		payload["nextRetryMs"] = s.NextRetry.Milliseconds()
	}
	if s.LastError != nil {
		payload["error"] = s.LastError.Error()
	}
	h.Invoke(js.ValueOf(payload))
}

// harnessOnConnectionChange registers a JS callback for connection state changes.
//
//	harness.onConnectionChange((state) => { ... })
func harnessOnConnectionChange(this js.Value, args []js.Value) any {
	if len(args) >= 1 && args[0].Type() == js.TypeFunction {
		connStateHandlerM.Lock()
		connStateHandler = args[0]
		connStateHandlerM.Unlock()
	}
	return nil
}

// openWarningHandler is the page's callback for a warning an open answered
// with. One callback rather than a second result of startInteractive: the pages
// open from many places, and each would have to remember to show it.
var (
	openWarningHandlerM sync.Mutex
	openWarningHandler  js.Value
)

// harnessOnOpenWarning registers the callback.
//
//	harness.onOpenWarning((taskId, warning) => { ... })
func harnessOnOpenWarning(this js.Value, args []js.Value) any {
	if len(args) >= 1 && args[0].Type() == js.TypeFunction {
		openWarningHandlerM.Lock()
		openWarningHandler = args[0]
		openWarningHandlerM.Unlock()
	}
	return nil
}

func openWarning(taskID, warning string) {
	openWarningHandlerM.Lock()
	h := openWarningHandler
	openWarningHandlerM.Unlock()
	if warning != "" && h.Type() == js.TypeFunction {
		h.Invoke(taskID, warning)
	}
}

// scopeFromOpts reads the optional `scope` string off a JS options object and
// parses it with the same cli.ParseScope the CLI and TUI use, so the three
// surfaces cannot drift on the grammar. Absent or empty = the subtree default.
// scopeIDStrings renders a scope's explicit id list as hex strings for the
// snapshot JSON ([]any so js.ValueOf accepts it).
// stringsJS is a []string as js.ValueOf takes a list: a []any, [] when empty.
func stringsJS(l []string) []any {
	out := make([]any, 0, len(l))
	for _, v := range l {
		out = append(out, v)
	}
	return out
}

func scopeIDStrings(s protocol.TaskScope) []any {
	out := make([]any, 0, len(s.Ids))
	for _, id := range s.Ids {
		out = append(out, hex.EncodeToString(id.Id[:]))
	}
	return out
}

func scopeVisIDStrings(s protocol.TaskScope) []any {
	out := make([]any, 0, len(s.VisIds))
	for _, id := range s.VisIds {
		out = append(out, hex.EncodeToString(id.Id[:]))
	}
	return out
}

// visBaseString renders the visibility rank for the dialog's radio row, with ""
// meaning NOT STATED. The zero ScopeBase is a legal rank (subtree), so the
// presence bit is the only thing that separates "follows the action base" from
// "explicitly subtree" — reading VisBase without it would turn every default
// into an explicit rank the moment a dialog applied.
func visBaseString(s protocol.TaskScope) string {
	if !s.VisBasePresent() {
		return ""
	}
	return s.VisBase.String()
}

// overridesFromOpts reads the optional `scopeFor` array off a JS options
// object: each entry is a "CAPS=SCOPE" string in the --scope-for spelling, so
// the browser sends what the CLI accepts and the parse/merge rules — including
// the disjointness check — live in one place rather than being re-implemented
// in JS.
// overrideSpecs renders each override in the "CAPS=SCOPE" spelling that
// overridesFromOpts reads back, so the browser can echo what it was given.
func overrideSpecs(in []protocol.ScopeOverride) []any {
	out := make([]any, 0, len(in))
	for _, o := range in {
		sc := protocol.TaskScope{Base: o.Base, Ids: o.Ids, IdsLen: o.IdsLen}
		sc.SetExcludeSelf(o.ExcludeSelf())
		out = append(out, cli.CapsLabel(o.Caps)+"="+cli.ScopeLabel(sc))
	}
	return out
}

// stringMapJS converts a map for js.ValueOf.
func stringMapJS(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// scopeByCapJS is the resolved capability -> scope map, merge already done, so
// the browser never re-derives which override covers a bit.
func scopeByCapJS(caps protocol.Capability, base protocol.TaskScope, ov []protocol.ScopeOverride) map[string]any {
	resolved := cli.ResolvedScopeByCap(caps, base, ov)
	out := make(map[string]any, len(resolved))
	for k, v := range resolved {
		out[k] = v
	}
	return out
}

// grantConditionSpecs is cli.GrantConditionSpecs for js.ValueOf: the raw
// "CAPS=COND" list the re-grant and resume dialogs send back.
func grantConditionSpecs(ov []protocol.ScopeOverride, conds []protocol.GrantCondition) []any {
	out := []any{}
	for _, s := range cli.GrantConditionSpecs(ov, conds) {
		out = append(out, s)
	}
	return out
}

// grantConditionsFromOpts reads the optional `grantConditions` array: each a
// --grant-condition value ("CAPS=to:…" / "CAPS=actions:…"), parsed by the
// declaration's own parser so the browser holds no grammar.
func grantConditionsFromOpts(opts js.Value) ([]protocol.GrantCondition, error) {
	v := opts.Get("grantConditions")
	if v.Type() != js.TypeObject || v.Length() == 0 {
		return nil, nil
	}
	var specs []string
	for i := 0; i < v.Length(); i++ {
		if e := v.Index(i); e.Type() == js.TypeString && e.String() != "" {
			specs = append(specs, e.String())
		}
	}
	return verb.ParseGrantConditionList(specs)
}

func overridesFromOpts(opts js.Value) ([]protocol.ScopeOverride, error) {
	v := opts.Get("scopeFor")
	if v.Type() != js.TypeObject || v.Length() == 0 {
		return nil, nil
	}
	var out []protocol.ScopeOverride
	for i := 0; i < v.Length(); i++ {
		e := v.Index(i)
		if e.Type() != js.TypeString || e.String() == "" {
			continue
		}
		_, ov, err := cli.ParseScopeFor(e.String())
		if err != nil {
			return nil, err
		}
		merged, err := cli.MergeScopeOverride(out, ov)
		if err != nil {
			return nil, err
		}
		out = merged
	}
	return out, nil
}

// capsFromOpts reads `caps` as either the numeric bitmask the buttons send or
// the SPELLING the command line carries -- `--caps spawn,file_read` parses to
// a string, and a string reaching the number-only reader fell through to
// Capability_None, which is a grant of nothing rather than the chips' value.
//
// Default-deny, matching ParseCaps(""): a caller that omits caps spawns a task
// with no control plane.
func capsFromOpts(opts js.Value) (protocol.Capability, error) {
	c, err := optionalCapsFromOpts(opts, "caps")
	if err != nil || c == nil {
		return protocol.Capability_None, err
	}
	return *c, nil
}

// optionalCapsFromOpts is capsFromOpts for a re-grant, where an omitted key
// keeps the task's value rather than granting nothing: nil when the key is
// absent, the mask (a number from the chips, or a spelling from the command
// line) when it is given.
func optionalCapsFromOpts(opts js.Value, key string) (*protocol.Capability, error) {
	cv := opts.Get(key)
	switch cv.Type() {
	case js.TypeNumber:
		return cli.CapsPtr(protocol.Capability(uint64(cv.Int()))), nil
	case js.TypeString:
		c, err := cli.ParseCaps(cv.String())
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		return cli.CapsPtr(c), nil
	}
	return nil, nil
}

// selectorFromOpts reads the runner/host/ip trio. ip had no reader at all, so
// `submit --ip 10.0.0.4` from the command input parsed and selected nothing;
// reading it here fixed half of that, and the other half was buildSelector's
// wasm copy refusing --ip outright even once it arrived. Both are done now, so
// the three behave the same on every surface.
func selectorFromOpts(opts js.Value) (cli.SelectorOpts, error) {
	str := func(k string) string {
		if v := opts.Get(k); v.Type() == js.TypeString {
			return v.String()
		}
		return ""
	}
	o := cli.SelectorOpts{Runner: str("runner"), Host: str("host"), IP: str("ip")}
	return o, o.ValidateSelector()
}

func scopeFromOpts(opts js.Value) (protocol.TaskScope, error) {
	sv := opts.Get("scope")
	if sv.Type() != js.TypeString || sv.String() == "" {
		return protocol.TaskScope{Base: protocol.ScopeBase_Subtree}, nil
	}
	sc, err := cli.ParseScope(sv.String())
	if err != nil {
		return protocol.TaskScope{}, fmt.Errorf("scope: %w", err)
	}
	return sc, nil
}

// boundFromOpts names the delegation bound and the spawn limits a spawn carries
// on g: delegateCaps (a mask, or the caps grammar), delegateScope (the --scope
// grammar; "" or absent is the default bound's subtree) and the two limits (the
// flags' grammar, "unbounded" or a number; "" or absent is unbounded). A fresh
// spawn names all four; a resume only those whose …Present key is true.
func boundFromOpts(opts js.Value, fresh bool, g *cli.GrantOpts) error {
	named := func(key string) bool {
		v := opts.Get(key)
		return fresh || (v.Type() == js.TypeBoolean && v.Bool())
	}
	caps, err := optionalCapsFromOpts(opts, "delegateCaps")
	if err != nil {
		return fmt.Errorf("delegate-caps: %w", err)
	}
	if caps == nil {
		caps = cli.CapsPtr(protocol.Capability_None)
	}
	var scope protocol.TaskScope
	if sv := opts.Get("delegateScope"); sv.Type() == js.TypeString && sv.String() != "" {
		if scope, err = cli.ParseScope(sv.String()); err != nil {
			return fmt.Errorf("delegate-scope: %w", err)
		}
	}
	depth, err := limitFromOpts(opts, "spawnDepth")
	if err != nil {
		return fmt.Errorf("spawn-depth: %w", err)
	}
	maxDesc, err := limitFromOpts(opts, "maxDescendants")
	if err != nil {
		return fmt.Errorf("max-descendants: %w", err)
	}
	if named("delegateCapsPresent") {
		g.DelegateCaps = caps
	}
	if named("delegateScopePresent") {
		g.DelegateScope = &scope
	}
	if named("spawnDepthPresent") {
		g.SpawnDepth = &depth
	}
	if named("maxDescendantsPresent") {
		g.MaxDescendants = &maxDesc
	}
	return nil
}

// limitFromOpts reads one spawn limit given as the flags' grammar; "" or an
// absent key is unbounded.
func limitFromOpts(opts js.Value, key string) (protocol.SpawnLimit, error) {
	if v := opts.Get(key); v.Type() == js.TypeString && v.String() != "" {
		return verb.ParseSpawnLimit(v.String())
	}
	return protocol.SpawnLimit{}, nil
}

// limitJS is a spawn limit for the snapshot: the label, and the raw pair the
// dialogs prefill from.
func limitJS(l protocol.SpawnLimit) map[string]any {
	return map[string]any{"label": authority.LimitLabel(l), "limited": l.Limited(), "value": float64(l.Value())}
}

// harnessScopeSpec serializes an edited scope to the --scope grammar via
// cli.ScopeSpec, so the browser holds no copy of it.
//
//	harness.scopeSpec({base, excludeSelf, ids, carry}) -> string
//
// carry is the task's current scope string on a re-grant ("" on a spawn); only
// its visibility half is kept. Throws on a bad base word or id, which is what
// the caller wants: a silently-wrong scope is the failure this replaced.
func harnessScopeSpec(this js.Value, args []js.Value) any {
	if len(args) == 0 || args[0].Type() != js.TypeObject {
		panic(js.Error{Value: js.ValueOf("scopeSpec: want an options object")})
	}
	opts := args[0]
	base := "subtree"
	if v := opts.Get("base"); v.Type() == js.TypeString {
		base = v.String()
	}
	excludeSelf := opts.Get("excludeSelf").Truthy()
	// "" is the third state of the visibility radio, not a missing argument:
	// the rank is unstated and follows the action base.
	visBase := ""
	if v := opts.Get("visBase"); v.Type() == js.TypeString {
		visBase = v.String()
	}
	strList := func(key string) []string {
		var out []string
		if v := opts.Get(key); v.Type() == js.TypeObject {
			for i := 0; i < v.Length(); i++ {
				out = append(out, v.Index(i).String())
			}
		}
		return out
	}
	spec, err := cli.ScopeSpec(base, excludeSelf, strList("ids"), visBase, strList("visIds"))
	if err != nil {
		panic(js.Error{Value: js.ValueOf(err.Error())})
	}
	return js.ValueOf(spec)
}

// harnessScopeForms returns the --scope syntaxes with their descriptions, so
// the spawn dialog can offer them without hardcoding a second copy of the
// grammar.
//
//	harness.scopeForms() -> [{syntax: string, description: string}, ...]
func harnessScopeForms(this js.Value, args []js.Value) any {
	var out []any
	for _, si := range cli.ScopesCatalog() {
		out = append(out, map[string]any{"syntax": si.Syntax, "description": si.Description})
	}
	return js.ValueOf(out)
}

// harnessSetCaps re-grants a live task's authority: the bridge for the
// re-grant dialog and for `caps set` typed on the command line, so it takes
// every half the verb's flags name. The server decides whether the
// page's principal (operator or #cred= credential) may, so there is no
// client-side gate here.
//
// caps and delegateCaps take either the bitmask the dialog's chips hold or the
// spelling the command line carries (`spawn,file_read`, `all,-spawn`), parsed
// by cli.ParseCaps. A key that is absent keeps that half; a key that is given
// is written even when empty, as the CLI writes `--scope ""` (subtree) -- the
// dialogs never send an empty spelling, the command line forwards what was
// typed. message is cli.SetCapsMessage, the line the TUI prints.
//
//	harness.setCaps({taskId, caps?, scope?, scopeFor?, grantConditions?,
//	                 delegateCaps?, delegateScope?, spawnDepth?, maxDescendants?,
//	                 cascade?, keepConns?, alsoSchedule?, taskOnly?})
//	  -> Promise<{affected: string[], connsClosed: number, message: string}>
func harnessSetCaps(this js.Value, args []js.Value) any {
	opts := js.Undefined()
	if len(args) >= 1 && args[0].Type() == js.TypeObject {
		opts = args[0]
	}
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if opts.IsUndefined() {
				rejectErr(reject, fmt.Errorf("setCaps: options object required"))
				return
			}
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			sc := cli.SetCapsOpts{}
			if tv := opts.Get("taskId"); tv.Type() == js.TypeString {
				sc.TaskID = tv.String()
			}
			for _, k := range []struct {
				key string
				dst **protocol.Capability
			}{{"caps", &sc.Caps}, {"delegateCaps", &sc.DelegateCaps}} {
				c, cerr := optionalCapsFromOpts(opts, k.key)
				if cerr != nil {
					rejectErr(reject, fmt.Errorf("setCaps: %w", cerr))
					return
				}
				*k.dst = c
			}
			if sv := opts.Get("scope"); sv.Type() == js.TypeString {
				parsed, perr := cli.ParseScope(sv.String())
				if perr != nil {
					rejectErr(reject, fmt.Errorf("setCaps: scope: %w", perr))
					return
				}
				sc.Scope = &parsed
				ov, ovErr := overridesFromOpts(opts)
				if ovErr != nil {
					rejectErr(reject, fmt.Errorf("setCaps: scope-for: %w", ovErr))
					return
				}
				sc.Overrides = ov
			}
			// Read whether or not a scope is given: SetCapsWith refuses a
			// condition with no scope to attach to rather than dropping it.
			gc, gcErr := grantConditionsFromOpts(opts)
			if gcErr != nil {
				rejectErr(reject, fmt.Errorf("setCaps: %w", gcErr))
				return
			}
			sc.GrantConditions = gc
			// The bound's scope half, written only when the key is given, as
			// caps and scope are (its caps half is read above, with caps).
			if sv := opts.Get("delegateScope"); sv.Type() == js.TypeString {
				parsed, perr := cli.ParseScope(sv.String())
				if perr != nil {
					rejectErr(reject, fmt.Errorf("setCaps: delegate-scope: %w", perr))
					return
				}
				sc.DelegateScope = &parsed
			}
			// The spawn limits, each written only when the key is given, on
			// the target only.
			for _, k := range []struct {
				key string
				dst **protocol.SpawnLimit
			}{{"spawnDepth", &sc.SpawnDepth}, {"maxDescendants", &sc.MaxDescendants}} {
				if v := opts.Get(k.key); v.Type() == js.TypeString {
					l, lerr := verb.ParseSpawnLimit(v.String())
					if lerr != nil {
						rejectErr(reject, fmt.Errorf("setCaps: %s: %w", k.key, lerr))
						return
					}
					*k.dst = &l
				}
			}
			if v := opts.Get("cascade"); v.Type() == js.TypeBoolean {
				sc.Cascade = v.Bool()
			}
			if v := opts.Get("keepConns"); v.Type() == js.TypeBoolean {
				sc.KeepConns = v.Bool()
			}
			// The schedule the task is bound to: the two flags' booleans, as
			// caps set takes them; both at once is refused as the CLI refuses it.
			also, only := opts.Get("alsoSchedule").Truthy(), opts.Get("taskOnly").Truthy()
			if also && only {
				rejectErr(reject, fmt.Errorf("setCaps: alsoSchedule and taskOnly are exclusive"))
				return
			}
			sc.ScheduleWrite = cli.ScheduleWriteOf(also, only)
			res, err := cli.SetCapsWith(rootCtx, c, sc)
			if err != nil {
				rejectErr(reject, fmt.Errorf("setCaps: %w", err))
				return
			}
			affected := make([]any, 0, len(res.Affected))
			for _, id := range res.Affected {
				affected = append(affected, id)
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"affected":    affected,
				"connsClosed": float64(res.ConnsClosed),
				"message":     cli.SetCapsMessage(sc, res),
				"warning":     cli.SetCapsWarning(rootCtx, c, sc, res),
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessAgentsUnbound is the warning ls would show on an authority as a form
// holds it, "" for none — and for a form that does not parse yet, whose own
// error is said when it is sent.
//
//	harness.agentsUnbound({caps, scope, scopeFor, grantConditions}) -> string
func harnessAgentsUnbound(this js.Value, args []js.Value) any {
	if len(args) == 0 || args[0].Type() != js.TypeObject {
		return ""
	}
	caps, err := optionalCapsFromOpts(args[0], "caps")
	if err != nil || caps == nil {
		return ""
	}
	var scope protocol.TaskScope
	if sv := args[0].Get("scope"); sv.Type() == js.TypeString && sv.String() != "" {
		if scope, err = cli.ParseScope(sv.String()); err != nil {
			return ""
		}
	}
	overrides, err := overridesFromOpts(args[0])
	if err != nil {
		return ""
	}
	conds, err := grantConditionsFromOpts(args[0])
	if err != nil {
		return ""
	}
	marked, err := verb.MarkGrantConditions(overrides, conds)
	if err != nil {
		return ""
	}
	return cli.AgentsUnboundLabel(cli.AgentsUnbound(*caps, scope, marked))
}

// harnessCondNameText is a name as an agents: grant condition writes it.
//
//	harness.condNameText(name) -> string
func harnessCondNameText(this js.Value, args []js.Value) any {
	if len(args) == 0 || args[0].Type() != js.TypeString {
		return ""
	}
	return authority.EscapeAgentText(args[0].String())
}

// harnessStoreKinds lists the transcript stores a transcript_read condition
// may name.
//
//	harness.storeKinds() -> string[]
func harnessStoreKinds(this js.Value, args []js.Value) any {
	out := make([]any, 0, len(transcriptproto.StoreKinds))
	for _, k := range transcriptproto.StoreKinds {
		out = append(out, k)
	}
	return js.ValueOf(out)
}

// harnessSetParent re-points a live task's parent link, or swaps the task
// with its current parent. Operator-only, enforced server-side (a
// page on a #cred= credential is refused), so there is no client-side gate
// here. Omitting parentId without swap detaches the task to
// the operator root.
//
//	harness.setParent({taskId, parentId?, swap?})
//	  -> Promise<{oldParent: string, newParent: string, swappedId: string}>  ("" = root)
func harnessSetParent(this js.Value, args []js.Value) any {
	opts := js.Undefined()
	if len(args) >= 1 && args[0].Type() == js.TypeObject {
		opts = args[0]
	}
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if opts.IsUndefined() {
				rejectErr(reject, fmt.Errorf("setParent: options object required"))
				return
			}
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			sp := cli.SetParentOpts{}
			if tv := opts.Get("taskId"); tv.Type() == js.TypeString {
				sp.TaskID = tv.String()
			}
			if pv := opts.Get("parentId"); pv.Type() == js.TypeString {
				sp.ParentID = pv.String()
			}
			if v := opts.Get("swap"); v.Type() == js.TypeBoolean {
				sp.Swap = v.Bool()
			}
			res, err := cli.SetParentWith(rootCtx, c, sp)
			if err != nil {
				rejectErr(reject, fmt.Errorf("setParent: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"oldParent": res.OldParent,
				"newParent": res.NewParent,
				"swappedId": res.SwappedID,
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessCapList returns the granular caps as [{name, bit, group}] for the UI chips
// (excludes none/all — those are quick-set buttons). Names from Capability.String().
//
//	harness.capList() -> [{name: string, bit: number, group: string}, ...]
func harnessCapList(this js.Value, args []js.Value) any {
	var out []any
	for _, c := range cli.GrantableCaps() {
		if c == protocol.Capability_None || c == protocol.Capability_All {
			continue
		}
		out = append(out, map[string]any{"name": c.String(), "bit": float64(uint64(c)), "group": verb.CapGroup(c)})
	}
	return js.ValueOf(out)
}

// harnessCapsCatalog renders the capability catalog -- every grantable
// capability with the sentence saying what it gates, plus the scope grammar --
// exactly as `harness-cli caps` prints it. Backs `caps` on this surface.
//
// The text comes from verb.WriteCaps rather than being rebuilt from capList:
// capList carries names and bits, and the DESCRIPTIONS are the half that makes
// the difference between "forward_tap is part of forwarding" and "forward_tap
// reads the cleartext crossing it".
//
//	harness.capsCatalog(asJSON) -> string | {error}
func harnessCapsCatalog(this js.Value, args []js.Value) any {
	asJSON := len(args) > 0 && args[0].Truthy()
	var buf strings.Builder
	if err := verb.WriteCaps(&buf, asJSON); err != nil {
		return js.ValueOf(map[string]any{"error": err.Error()})
	}
	return js.ValueOf(buf.String())
}

// harnessCapsAudit returns the 権限 tab's rows: per capability, the tasks and
// schedules holding it, from cli.CapsAudit over a listing and the schedules'
// details fetched for this call (no snapshot is kept on this side). The shape
// is `caps audit --json`'s (cli.AuditHolderJSON).
//
//	harness.capsAudit({includeEnded, includeEmpty}) ->
//	  Promise<[{cap, tier, implied_by, holders: [{task_id, label, parent, live,
//	            scope_kind, scope, breadth, override, task_scope, schedule,
//	            writes, overwritten_by, marker, revoke, ...}]}]>
func harnessCapsAudit(this js.Value, args []js.Value) any {
	var ended, empty bool
	if len(args) > 0 && args[0].Type() == js.TypeObject {
		ended = args[0].Get("includeEnded").Truthy()
		empty = args[0].Get("includeEmpty").Truthy()
	}
	return auditPromise("caps audit", func(tasks []protocol.TaskInfo, scheds []protocol.ScheduleDetail) (js.Value, error) {
		blob, err := json.Marshal(cli.AuditRowsJSON(cli.CapsAudit(tasks, scheds, ended, empty)))
		if err != nil {
			return js.Undefined(), err
		}
		return js.Global().Get("JSON").Call("parse", string(blob)), nil
	})
}

// tierMarkOf is cli.TierMark's text, "" for a mask with no granular bit.
func tierMarkOf(caps protocol.Capability) string {
	mark, _, _ := cli.TierMark(caps)
	return mark
}

// tierClassOf names the mark's tier for the page's CSS: strong | mid | weak,
// "" when there is no mark.
func tierClassOf(caps protocol.Capability) string {
	_, tier, ok := cli.TierMark(caps)
	if !ok {
		return ""
	}
	return [...]string{"strong", "mid", "weak"}[tier]
}

// harnessCapsAuditOrder is every granular bit in the audit's order, strongest
// tier first, for the tree's 「権限で強調」 selector. Pure: a compiled-in table.
//
//	harness.capsAuditOrder() -> [{name, bit, tier}]
func harnessCapsAuditOrder(this js.Value, args []js.Value) any {
	var out []any
	for _, c := range verb.AuditOrder() {
		out = append(out, map[string]any{"name": c.String(), "bit": float64(uint64(c)), "tier": verb.CapTierOf(c).Label()})
	}
	return js.ValueOf(out)
}

// harnessCapsAuditText is `caps audit` in the command input: the CLI's text
// (or JSON Lines) from the same writer.
//
//	harness.capsAuditText({all, empty, cap, json}) -> Promise<string>
func harnessCapsAuditText(this js.Value, args []js.Value) any {
	var all, empty, asJSON bool
	var name string
	if len(args) > 0 && args[0].Type() == js.TypeObject {
		all = args[0].Get("all").Truthy()
		empty = args[0].Get("empty").Truthy()
		asJSON = args[0].Get("json").Truthy()
		if v := args[0].Get("cap"); v.Type() == js.TypeString {
			name = v.String()
		}
	}
	return auditPromise("caps audit", func(tasks []protocol.TaskInfo, scheds []protocol.ScheduleDetail) (js.Value, error) {
		var focus protocol.Capability
		if name != "" {
			c, err := cli.ParseCaps(name)
			if err != nil {
				return js.Undefined(), err
			}
			focus = c
		}
		var buf strings.Builder
		if err := cli.WriteCapsAuditReport(&buf, tasks, scheds, all, empty, focus, asJSON); err != nil {
			return js.Undefined(), err
		}
		return js.ValueOf(buf.String()), nil
	})
}

// harnessCapsReachText is `caps reach` in the command input: the CLI's report
// from the same writer, over a fresh listing.
//
//	harness.capsReachText({taskId, cap, json, tree, around}) -> Promise<string>
func harnessCapsReachText(this js.Value, args []js.Value) any {
	var id, name string
	var asJSON, tree, around bool
	if len(args) > 0 && args[0].Type() == js.TypeObject {
		if v := args[0].Get("taskId"); v.Type() == js.TypeString {
			id = v.String()
		}
		if v := args[0].Get("cap"); v.Type() == js.TypeString {
			name = v.String()
		}
		asJSON = args[0].Get("json").Truthy()
		tree = args[0].Get("tree").Truthy()
		around = args[0].Get("around").Truthy()
	}
	return capsAuditPromise("caps reach", func(tasks []protocol.TaskInfo) (js.Value, error) {
		var focus protocol.Capability
		if name != "" {
			c, err := cli.ParseCaps(name)
			if err != nil {
				return js.Undefined(), err
			}
			focus = c
		}
		r, err := cli.BuildReachReport(tasks, id, focus, listingComplete())
		if err != nil {
			return js.Undefined(), err
		}
		var buf strings.Builder
		if err := cli.WriteReachReport(&buf, r, cli.ReachFormatOf(asJSON, tree, around)); err != nil {
			return js.Undefined(), err
		}
		return js.ValueOf(buf.String()), nil
	})
}

// listingComplete reports whether this page's listing is everything: a
// credential's (#cred=) holds only what it may see. As the TUI's.
func listingComplete() bool {
	kind, _ := connauth.EffectiveCaller()
	return !kind.ActsAsTask()
}

// harnessPrincipal says who this page connects as, from the decision the
// handshake makes (connauth.EffectiveCaller).
//
//	harness.principal() -> {kind: "operator" | "credential", taskId}
func harnessPrincipal(this js.Value, args []js.Value) any {
	kind, tid := connauth.EffectiveCaller()
	if kind != protocol.CallerKind_Credential {
		return js.ValueOf(map[string]any{"kind": "operator", "taskId": ""})
	}
	return js.ValueOf(map[string]any{"kind": "credential", "taskId": hex.EncodeToString(tid.Id[:])})
}

// refusedJS is what the page's own caller is sure to be refused, by act
// (authority.Refused): {act: {operator, needs}}. Empty for the operator, and
// while the caller's own row is not in the listing: the page then offers
// everything and the server answers.
func refusedJS(tasks []protocol.TaskInfo) map[string]any {
	out := map[string]any{}
	kind, tid := connauth.EffectiveCaller()
	if kind != protocol.CallerKind_Credential {
		return out
	}
	for i := range tasks {
		if tasks[i].Id != tid {
			continue
		}
		for act, r := range authority.Refused(tasks[i].Capabilities) {
			needs := ""
			if !r.Operator {
				needs = authority.CapsLabel(r.Needs)
			}
			out[act] = map[string]any{"operator": r.Operator, "needs": needs}
		}
	}
	return out
}

// lastListing is the listing the last snapshot drew the tree from.
var lastListing []protocol.TaskInfo

// The rest of the last snapshot poll, kept for harness.overview, which builds
// from what the poll already fetched and reads only the board itself. The
// errors are kept too: the poll degrades a failed conns or forwards list to an
// empty one, and the overview names the failure instead.
var (
	lastRunners     []protocol.RunnerInfo
	lastWithheld    bool // the snapshot's runners_withheld
	lastLimited     bool // the snapshot's runners_limited
	lastConns       []protocol.ConnInfo
	lastConnsErr    error
	lastForwards    []protocol.PortForwardInfo
	lastForwardsErr error
)

// harnessReachOf answers the tree's reach mode over lastListing, with the
// same authority functions `caps reach` prints: what taskId reaches through
// sel (a capability name, "view" or "delegate"), and the entries the selector
// offers for that task — its exercised bits strongest first, then view and
// delegate.
//
//	harness.reachOf({taskId, sel}) -> {actAll, seeAll, act, see, bits: [{name}]}
func harnessReachOf(this js.Value, args []js.Value) any {
	var id, sel string
	if len(args) > 0 && args[0].Type() == js.TypeObject {
		if v := args[0].Get("taskId"); v.Type() == js.TypeString {
			id = v.String()
		}
		if v := args[0].Get("sel"); v.Type() == js.TypeString {
			sel = v.String()
		}
	}
	view := cli.AuthorityTasks(lastListing)
	var caps protocol.Capability
	for _, t := range lastListing {
		if hex.EncodeToString(t.Id.Id[:]) == id {
			caps = t.Capabilities
		}
	}
	bits := []any{}
	for _, c := range cli.ReachBits(caps) {
		bits = append(bits, map[string]any{"name": c.String()})
	}
	bits = append(bits, map[string]any{"name": "view"}, map[string]any{"name": "delegate"})

	var r authority.ReachResult
	switch sel {
	case "view":
		r = authority.ReachOf(view, id, protocol.Capability_None)
	case "delegate":
		r = authority.DelegableOf(view, id)
	default:
		if c, err := cli.ParseCaps(sel); err == nil && c != 0 && c&(c-1) == 0 {
			r = authority.ReachOf(view, id, c)
		}
	}
	strs := func(ids []string) []any {
		out := make([]any, 0, len(ids))
		for _, x := range ids {
			out = append(out, x)
		}
		return out
	}
	return js.ValueOf(map[string]any{
		"actAll": r.ActAll, "seeAll": r.SeeAll,
		"act": strs(r.Act), "see": strs(r.See), "bits": bits,
	})
}

// harnessInfluenceOf is `caps reach --around` over lastListing: the task in the
// middle, the tasks that act on it (by) and the tasks it acts on (on). null
// when the task is not in the listing.
//
//	harness.influenceOf({taskId}) -> {by, on, untargeted}
//	  by / on: {count, groups: [{links: [{caps, via, condition}], ids}], seeOnly: [id]}; a group of several ids is finished tasks
func harnessInfluenceOf(this js.Value, args []js.Value) any {
	id := ""
	if len(args) > 0 && args[0].Type() == js.TypeObject {
		if v := args[0].Get("taskId"); v.Type() == js.TypeString {
			id = v.String()
		}
	}
	in, err := cli.BuildInfluence(lastListing, id, 0, listingComplete())
	if err != nil {
		return js.Null()
	}
	ids := func(peers []cli.InfluencePeer) []any {
		out := make([]any, 0, len(peers))
		for _, p := range peers {
			out = append(out, p.ID)
		}
		return out
	}
	side := func(s cli.InfluenceSide) map[string]any {
		groups := make([]any, 0, len(s.Groups))
		for _, g := range s.Groups {
			links := make([]any, 0, len(g.Links))
			for _, l := range g.Links {
				links = append(links, map[string]any{"caps": cli.CapsLabel(l.Caps), "via": string(l.Via), "condition": l.Condition})
			}
			groups = append(groups, map[string]any{"links": links, "ids": ids(g.Peers)})
		}
		return map[string]any{"count": float64(s.Count()), "groups": groups, "seeOnly": ids(s.SeeOnly)}
	}
	untargeted := ""
	if in.Untargeted != 0 {
		untargeted = cli.CapsLabel(in.Untargeted)
	}
	return js.ValueOf(map[string]any{"by": side(in.By), "on": side(in.On), "untargeted": untargeted})
}

// taskTreeOf is the creator tree's nodes and grant edges over a listing: the
// snapshot draws the live tree with it, and a spawn what-if the tree with its
// phantom child, so the two cannot draw a node differently. drawn is the part
// of the listing to draw (親のみ leaves some out); what a node says of its
// authority always comes from the whole listing.
func taskTreeOf(tasks, drawn []protocol.TaskInfo) ([]any, []any) {
	treeRows := cli.BuildTaskTree(drawn)
	reachView := cli.AuthorityTasks(tasks)
	labelOf := make(map[string]string, len(tasks))
	for _, t := range tasks {
		labelOf[hex.EncodeToString(t.Id.Id[:])] = cli.AuthorityLabel(t)
	}
	// The authority the creator edges do not show, from the same
	// listing: id-named grants as edges, global reach and the targets
	// with no node to draw to as node properties.
	grants := cli.BuildTaskGrants(tasks).DrawnOver(drawn)
	taskTree := make([]any, 0, len(treeRows))
	for _, n := range cli.TaskTreeLayout(treeRows) {
		node := map[string]any{
			"id":        n.ID,
			"parent":    n.Parent,
			"depth":     float64(n.Depth),
			"col":       n.Col,
			"orphan":    n.Orphan,
			"offscreen": float64(grants.Offscreen[n.ID]),
			"undrawn":   float64(grants.Undrawn[n.ID]),
		}
		// What the creator edge into this node carries; absent for a
		// root or an orphan, which have no such edge.
		if r, ok := grants.ParentReach[n.ID]; ok {
			node["reachCaps"] = cli.CapsLabel(r.Caps) // "none" when zero
			node["reachVisible"] = r.Visible
		}
		if g, ok := grants.Global[n.ID]; ok {
			node["global"] = g.Kind.String()
			node["globalCaps"] = cli.CapsLabel(g.Caps)
		}
		// One mark, explained by who granted the authority (V15, V21);
		// the same line `caps reach` prints.
		if w := cli.WiderOf(reachView, n.ID); !w.Empty() {
			node["wider"] = cli.WiderLine(w, labelOf[n.ID])
		}
		taskTree = append(taskTree, node)
	}
	grantEdges := make([]any, 0, len(grants.Edges))
	for _, e := range grants.Edges {
		grantEdges = append(grantEdges, map[string]any{
			"from": e.From,
			"to":   e.To,
			"kind": e.Kind.String(),
			"caps": cli.CapsLabel(e.Caps),
		})
	}
	return taskTree, grantEdges
}

// whatIfAction parses a what-if request keyed by `caps what-if`'s declared
// flag names (taskId for the positional) through that verb's declaration, so
// the command input and the re-grant dialog cannot mean two things by one
// request.
func whatIfAction(req js.Value) (verb.CapsWhatIfAction, error) {
	sp, _ := verb.Lookup("caps", "what-if")
	var args []string
	if req.Type() == js.TypeObject {
		if v := req.Get("taskId"); v.Type() == js.TypeString {
			args = append(args, v.String())
		}
		for _, f := range sp.Flags {
			switch v := req.Get(f.Name); v.Type() {
			case js.TypeBoolean:
				if v.Bool() {
					args = append(args, "--"+f.Name)
				}
			case js.TypeString:
				args = append(args, "--"+f.Name, v.String())
			case js.TypeObject: // a repeatable flag's list
				for i := 0; i < v.Length(); i++ {
					args = append(args, "--"+f.Name, v.Index(i).String())
				}
			}
		}
	}
	return verb.ParseCmdCapsWhatIf(verb.WebUI, args, nil)
}

// harnessCapsWhatIfText is `caps what-if` in the command input: the CLI's
// report from the same writer, over a fresh listing. Nothing else is sent.
//
//	harness.capsWhatIfText({taskId, caps, scope, "scope-for", …, json}) -> Promise<string>
func harnessCapsWhatIfText(this js.Value, args []js.Value) any {
	var req js.Value
	if len(args) > 0 {
		req = args[0]
	}
	a, err := whatIfAction(req)
	return capsAuditPromise("caps what-if", func(tasks []protocol.TaskInfo) (js.Value, error) {
		if err != nil {
			return js.Undefined(), err
		}
		change, err := cli.WhatIfChangeAs(a, cli.WhatIfActor())
		if err != nil {
			return js.Undefined(), err
		}
		r, err := cli.BuildWhatIf(tasks, change)
		if err != nil {
			return js.Undefined(), err
		}
		r.Partial = !listingComplete()
		var buf strings.Builder
		if err := cli.WriteWhatIf(&buf, r, a.JSON); err != nil {
			return js.Undefined(), err
		}
		return js.ValueOf(buf.String()), nil
	})
}

// harnessWhatIf answers the tree's what-if over lastListing, as caps what-if
// would: per changed task its head line and bit lines, the command, and for a
// spawn the tree with the phantom child placed under its creator (id
// authority.PhantomID).
//
//	harness.whatIf({taskId, spawn, caps, scope, "scope-for", "delegate-caps",
//	  "delegate-scope", cascade}) -> {error} | {diffs: [{id, isNew, head,
//	  bits: [{name, added, removed, line}]}], command, runBy, tree, grantEdges}
func harnessWhatIf(this js.Value, args []js.Value) any {
	fail := func(err error) any { return js.ValueOf(map[string]any{"error": err.Error()}) }
	var req js.Value
	if len(args) > 0 {
		req = args[0]
	}
	a, err := whatIfAction(req)
	if err != nil {
		return fail(err)
	}
	change, err := cli.WhatIfChangeAs(a, cli.WhatIfActor())
	if err != nil {
		return fail(err)
	}
	r, err := cli.BuildWhatIf(lastListing, change)
	if err != nil {
		return fail(err)
	}
	strs := func(ids []string) []any {
		out := make([]any, 0, len(ids))
		for _, x := range ids {
			out = append(out, x)
		}
		return out
	}
	diffs := make([]any, 0, len(r.Diffs))
	var phantom *authority.TaskDiff
	for i, d := range r.Diffs {
		if d.New {
			phantom = &r.Diffs[i]
		}
		bits := make([]any, 0)
		for _, b := range cli.WhatIfBits(d) {
			bits = append(bits, map[string]any{"name": b.Cap, "added": strs(b.Added), "removed": strs(b.Removed), "line": b.Line()})
		}
		diffs = append(diffs, map[string]any{"id": d.ID, "isNew": d.New, "head": cli.WhatIfHead(d), "bits": bits})
	}
	out := map[string]any{"diffs": diffs, "command": r.Command, "runBy": r.RunBy}
	if s, ok := change.(authority.Spawn); ok && phantom != nil {
		listing := withPhantom(lastListing, s.Creator, phantom.After)
		tree, edges := taskTreeOf(listing, listing)
		for _, list := range [][]any{tree, edges} {
			for _, x := range list {
				m := x.(map[string]any)
				for _, k := range []string{"id", "parent", "from", "to"} {
					if m[k] == phantomHex {
						m[k] = authority.PhantomID
					}
				}
			}
		}
		out["tree"], out["grantEdges"] = tree, edges
	}
	return js.ValueOf(out)
}

// phantomHex is the id withPhantom gives a spawn's child until the tree is
// laid out, when it becomes authority.PhantomID.
var phantomHex = strings.Repeat("ff", 16)

// withPhantom is the listing plus a spawn's child under its creator, holding
// what the spawn would grant it.
func withPhantom(tasks []protocol.TaskInfo, creator string, g authority.Grant) []protocol.TaskInfo {
	var id, cid protocol.TaskID
	b, _ := hex.DecodeString(phantomHex)
	copy(id.Id[:], b)
	if b, err := hex.DecodeString(creator); err == nil && len(b) == len(cid.Id) {
		copy(cid.Id[:], b)
	}
	ov := g.Scope.OverridesToWire()
	p := protocol.TaskInfo{Id: id, CreatorTaskId: cid, Capabilities: g.Caps, Scope: g.Scope.ToWire(),
		Overrides: ov, OverridesLen: uint8(len(ov)), DelegateCaps: g.DelegateCaps, DelegateScope: g.DelegateScope.ToWire()}
	return append(append([]protocol.TaskInfo(nil), tasks...), p)
}

// capsAuditPromise fetches the task listing and resolves with render's value.
func capsAuditPromise(verbName string, render func([]protocol.TaskInfo) (js.Value, error)) any {
	return listingPromise(verbName, false, func(tasks []protocol.TaskInfo, _ []protocol.ScheduleDetail) (js.Value, error) {
		return render(tasks)
	})
}

// auditPromise is capsAuditPromise for the caps audit, which also counts the
// readable schedules' stored grants (cli.Client.AuditSchedules) as holders.
func auditPromise(verbName string, render func([]protocol.TaskInfo, []protocol.ScheduleDetail) (js.Value, error)) any {
	return listingPromise(verbName, true, render)
}

// listingPromise fetches the task listing, and with schedules the audit's
// schedule details, and resolves with render's value.
func listingPromise(verbName string, schedules bool, render func([]protocol.TaskInfo, []protocol.ScheduleDetail) (js.Value, error)) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			// The whole history: an ended task's recorded caps come back on a
			// resume, so audit, reach and what-if count it however old.
			lr, err := c.SnapshotFinished(rootCtx, verb.FinishedAll)
			if err != nil {
				rejectErr(reject, fmt.Errorf("%s: %w", verbName, err))
				return
			}
			var scheds []protocol.ScheduleDetail
			if schedules {
				if scheds, err = c.AuditSchedules(rootCtx); err != nil {
					rejectErr(reject, fmt.Errorf("%s: %w", verbName, err))
					return
				}
			}
			v, err := render(lr.Tasks, scheds)
			if err != nil {
				rejectErr(reject, fmt.Errorf("%s: %w", verbName, err))
				return
			}
			resolve.Invoke(v)
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessParseAuthority validates the --caps / --scope / --scope-for strings a
// `caps set-defaults` line carried and returns the bitmask the page stores plus
// the labels it echoes.
//
// It exists so the page does not reimplement the grammar. `all,-spawn`,
// `subtree+ids:<id>`, `global/subtree`, `+vis-ids:` and `CAP=SCOPE` narrowing
// are the declaration's, and a JS half-copy of them would accept a spec the
// server then rejects -- after the spawn.
//
// Absent fields stay absent: a key is present in the result only when the
// caller passed a non-empty string, which is how "leave it as it is" survives
// the round trip.
//
//	harness.parseAuthority({caps, scope, scopeFor: [..], delegateCaps, delegateScope}) ->
//	  {caps?, capsLabel?, scope?, scopeLabel?, delegateCaps?, delegateScope?, …} | {error}
func harnessParseAuthority(this js.Value, args []js.Value) any {
	out := map[string]any{}
	if len(args) < 1 || args[0].Type() != js.TypeObject {
		return js.ValueOf(map[string]any{"error": "parseAuthority: missing options object"})
	}
	o := args[0]
	if v := o.Get("caps"); v.Type() == js.TypeString && v.String() != "" {
		c, err := cli.ParseCaps(v.String())
		if err != nil {
			return js.ValueOf(map[string]any{"error": err.Error()})
		}
		out["caps"] = float64(uint64(c))
		out["capsLabel"] = cli.CapsLabel(c)
	}
	if v := o.Get("scope"); v.Type() == js.TypeString && v.String() != "" {
		sc, err := cli.ParseScope(v.String())
		if err != nil {
			return js.ValueOf(map[string]any{"error": err.Error()})
		}
		// The page stores and submits the SPEC STRING, so the parse is a
		// validation and the label is what it produces. Re-serialising the
		// parsed scope would be a second spelling of the operator's own.
		out["scope"] = v.String()
		// DECOMPOSED into the compose panel's own controls, because that
		// panel's spawnScope is DERIVED from them: writing the string alone
		// would show the operator their scope and then lose it the next time
		// any radio moved. This is what makes the command line and the chips
		// two doors onto one value rather than two values.
		out["scopeBase"] = sc.Base.String()
		out["scopeExcludeSelf"] = sc.ExcludeSelf()
		out["scopeIds"] = scopeIDStrings(sc)
		// "" is the visibility radio's third state -- unstated, follows the
		// action base -- and is what an absent presence bit means, not global.
		visBase := ""
		if sc.VisBasePresent() {
			visBase = sc.VisBase.String()
		}
		out["scopeVisBase"] = visBase
		out["scopeVisIds"] = scopeVisIDStrings(sc)
		label := cli.ScopeLabel(sc)
		if fv := o.Get("scopeFor"); fv.Type() == js.TypeObject {
			var overrides []protocol.ScopeOverride
			for i := 0; i < fv.Length(); i++ {
				_, ov, err := cli.ParseScopeFor(fv.Index(i).String())
				if err != nil {
					return js.ValueOf(map[string]any{"error": err.Error()})
				}
				overrides = append(overrides, ov)
			}
			if ol := cli.OverridesLabel(overrides); ol != "" {
				label += " +" + ol
			}
		}
		out["scopeLabel"] = label
	}
	// The delegation bound's defaults, in the same two shapes: the caps as a
	// mask and a label, the scope as its spec and decomposed for the panel's
	// own controls.
	if v := o.Get("delegateCaps"); v.Type() == js.TypeString && v.String() != "" {
		c, err := cli.ParseCaps(v.String())
		if err != nil {
			return js.ValueOf(map[string]any{"error": err.Error()})
		}
		out["delegateCaps"] = float64(uint64(c))
		out["delegateCapsLabel"] = cli.CapsLabel(c)
	}
	if v := o.Get("delegateScope"); v.Type() == js.TypeString && v.String() != "" {
		sc, err := cli.ParseScope(v.String())
		if err != nil {
			return js.ValueOf(map[string]any{"error": err.Error()})
		}
		out["delegateScope"] = v.String()
		out["delegateScopeLabel"] = cli.ScopeLabel(sc)
		out["delegateScopeBase"] = sc.Base.String()
		out["delegateScopeExcludeSelf"] = sc.ExcludeSelf()
		out["delegateScopeVisBase"] = visBaseString(sc)
		out["delegateScopeIds"] = scopeIDStrings(sc)
		out["delegateScopeVisIds"] = scopeVisIDStrings(sc)
	}
	// The spawn limits' defaults: the normalized grammar and a label.
	for _, k := range []string{"spawnDepth", "maxDescendants"} {
		if v := o.Get(k); v.Type() == js.TypeString && v.String() != "" {
			l, err := verb.ParseSpawnLimit(v.String())
			if err != nil {
				return js.ValueOf(map[string]any{"error": k + ": " + err.Error()})
			}
			out[k] = authority.LimitLabel(l)
			out[k+"Label"] = authority.LimitLabel(l)
		}
	}
	return js.ValueOf(out)
}

// rejectAmbiguous rejects with the ambiguous_runner shape the page's picker
// reads, and reports whether err was one. Both spawn exports use it. One
// object per RUNNER; profiles are the agents it offers, and pin is what a
// pick re-issues with (identity, else cid), decided here so the page never
// chooses the form.
func rejectAmbiguous(reject js.Value, err error) bool {
	var are *cli.AmbiguousRunnerError
	if !errors.As(err, &are) {
		return false
	}
	cands := make([]any, 0, len(are.Candidates))
	for _, cc := range are.Candidates {
		profiles := make([]any, len(cc.Profiles))
		for i, p := range cc.Profiles {
			profiles[i] = p
		}
		cands = append(cands, map[string]any{
			"runnerId": cc.RunnerID, "cid": cc.Cid, "pin": cc.Pin().Runner,
			"hostname": cc.Hostname, "matchedRoot": cc.MatchedRoot,
			"activeTasks": cc.ActiveTasks, "maxTasks": cc.MaxTasks,
			"profiles": profiles,
		})
	}
	jsErr := js.Global().Get("Error").New("ambiguous_runner")
	jsErr.Set("code", "ambiguous_runner")
	jsErr.Set("candidates", js.ValueOf(cands))
	reject.Invoke(jsErr)
	return true
}

// harnessList returns the list output as a string.
//
//	harness.list(mode, {allFinished?, parents?}) -> Promise<string>
//
// harnessList renders the shared listing. mode selects which of the three
// renderers cli.Client already has -- "" (rows), "json" or "tree".
// allFinished is harness.snapshot's: the page passes the choice its task list
// is showing, so the typed ls and the list beside it hold the same rows.
//
// --json and --tree parsed on this surface and were discarded, because only
// the row renderer was exposed. The renderers existed the whole time.
func harnessList(this js.Value, args []js.Value) any {
	mode := ""
	if len(args) > 0 && args[0].Type() == js.TypeString {
		mode = args[0].String()
	}
	finished := verb.FinishedDefault
	if len(args) > 1 && args[1].Type() == js.TypeObject && args[1].Get("allFinished").Truthy() {
		finished = verb.FinishedAll
	}
	parents := len(args) > 1 && args[1].Type() == js.TypeObject && args[1].Get("parents").Truthy()
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			var buf bytesBuffer
			render := c.List
			switch mode {
			case "json":
				render = c.ListJSON
			case "tree":
				render = c.ListTree
			}
			if parents {
				render = func(ctx context.Context, out io.Writer, finished uint32) error {
					return c.ListParents(ctx, out, cli.ListParentsOpts{Tree: mode == "tree", JSON: mode == "json"}, finished)
				}
			}
			if err := render(rootCtx, &buf, finished); err != nil {
				rejectErr(reject, fmt.Errorf("list: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(buf.String()))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// connRoleLower maps a ConnRole to its lowercase string representation for the
// runnerIdentityOrEmpty renders a RunnerID as hex, or "" when it is absent.
//
// "" rather than 32 zeros, because the page tests these values for TRUTH —
// `t.assignedTo && …` gates a pinned resume, and the conn rows join on
// equality. An all-zero hex string is truthy and compares equal to another
// absent one, so exporting it made "no runner" read as a runner that every
// unassigned task shares. The old address-shaped hex started with the
// transport, which is why the page's guard tested `startsWith(":")`; that
// guard cannot see an identity, so the emptiness has to be decided here.
func runnerIdentityOrEmpty(id protocol.RunnerID) string {
	if id.IsZero() {
		return ""
	}
	return id.Hex()
}

// JS side (ConnRole has "runner" and "unspecified" beside the client roles).
func connRoleLower(r protocol.ConnRole) string {
	if r == protocol.ConnRole_Unspecified {
		return "unspecified"
	}
	return strings.ToLower(r.String())
}

// connRemoteAddr derives the "ip:port" portion from a cid ("transport:ip:port-id")
// for the WebUI's IP-cluster grouping. The cid is the single source of truth for
// the remote address (no separate wire field); ParseConnectionID is the canonical
// reverse of ConnectionID.String(). Returns "" on parse failure (the JS side's
// connIpPart tolerates an empty string).
func connRemoteAddr(cid string) string {
	c, err := objproto.ParseConnectionID(cid, 0)
	if err != nil {
		return ""
	}
	return c.Addr.String()
}

// harnessOrderTasks orders the task list's rows by cli.OrderTasks, so the page
// does not restate the rules, over lastListing. ids are the rows the page's
// filter admits; an id the last snapshot does not hold comes last, unlabelled.
// null for an unknown mode.
//
//	harness.orderTasks(mode, ids) -> [{group, ids}] | null
func harnessOrderTasks(this js.Value, args []js.Value) any {
	if len(args) < 2 {
		return js.Null()
	}
	o, err := cli.ParseTaskOrder(args[0].String())
	if err != nil {
		return js.Null()
	}
	ids := make([]string, args[1].Length())
	for i := range ids {
		ids[i] = args[1].Index(i).String()
	}
	var out []any
	for _, g := range cli.OrderTaskIDs(lastListing, ids, o, time.Now()) {
		gids := make([]any, len(g.IDs))
		for i, id := range g.IDs {
			gids[i] = id
		}
		out = append(out, map[string]any{"group": g.Label, "ids": gids})
	}
	return js.ValueOf(out)
}

// harnessSnapshot returns the current runners + tasks + connections as a JS
// object, shaped for direct consumption by the webui. Strings are pre-decoded,
// TaskIDs are pre-hexed, and statuses are stringified so the JS side does
// not need a label table.
//
// allFinished asks for every finished task instead of the newest
// verb.FinishedDefault (ListQuery.finished_limit); finishedOmitted is how many
// the bound left out (ListResultBody.finished_omitted).
//
//	harness.snapshot({allFinished?}) -> Promise<{
//	  finishedOmitted: number,
//	  runners:  [{id, cid, hostname, goos, status, tasks, maxTasks, roots, connectedAt, lastSeen, agentBin, agentProfiles, skillsInjected}],
//	  tasks:    [{id, status, kind, repoPath, prompt, assignedTo, exitCode,
//	              createdAt, startedAt, endedAt, agentProfile, extraArgs, skillsInjected,
//	              viewers, cowriters, execCount, execRunPlace, tokens, usage, errorMsg}],
//	  conns:    [{cid, role, roleLabel, remoteAddr, principalTask, principalRunner,
//	             connectedAt, identified}],
//	  forwards: [{forward_id, dir, task, spec, origin}],
//	  execs:    [{exec_id, task, started_unix_ms, origin, command}]
//	}>
func harnessSnapshot(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			// The wait for a client has a short bound of its own: 'connected'
			// fires a moment before the handle is installed, and that gap is
			// all it is for. It used to share the requests' deadline, so a poll
			// started while the link was down spent that deadline waiting for
			// the reconnect and timed out the requests after it.
			began := time.Now()
			wctx, wcancel := context.WithTimeout(rootCtx, snapshotClientWait)
			c, err := waitForClient(wctx)
			wcancel()
			waited := time.Since(began)
			if err != nil {
				// Its own deadline is the only way the wait fails short of a
				// shutdown; "not connected" is what that means to the page.
				rejectErr(reject, errors.New("snapshot: not connected"))
				return
			}
			// One deadline over the poll's requests. Without it a request lost
			// on a dying link left this promise pending forever, and a page
			// awaiting it never drew its list.
			ctx, cancel := context.WithTimeout(rootCtx, snapshotTimeout)
			defer cancel()
			reqStart := time.Now()
			// warnAttrs says where a slow poll's time went, for the warnings below:
			// a link that is slow to answer and one that was down look alike
			// otherwise.
			warnAttrs := func(err error) []any {
				return []any{"err", err, "waited_for_client", waited.Round(time.Millisecond), "requests_so_far", time.Since(reqStart).Round(time.Millisecond)}
			}
			finished := verb.FinishedDefault
			if len(args) > 0 && args[0].Type() == js.TypeObject && args[0].Get("allFinished").Truthy() {
				finished = verb.FinishedAll
			}
			lr, err := c.SnapshotFinished(ctx, finished)
			if err != nil {
				rejectErr(reject, fmt.Errorf("snapshot: %w", err))
				return
			}
			names := cli.UserNamesIn(lr.Tasks)
			runners := make([]any, 0, len(lr.Runners))
			for _, r := range lr.Runners {
				roots := make([]any, 0, len(r.AllowedRoots))
				boundTasks := make([]any, 0, len(r.Bound))
				for _, id := range r.Bound {
					boundTasks = append(boundTasks, hex.EncodeToString(id.Id[:]))
				}
				for _, root := range r.AllowedRoots {
					roots = append(roots, string(root.Path))
				}
				// rootLabels: the roots as ls marks them (cli.RootLabel);
				// roots stays the bare paths the selects match repos against.
				rootLabels := make([]any, 0, len(r.AllowedRoots))
				for _, l := range cli.RunnerRootLabels(r) {
					rootLabels = append(rootLabels, l)
				}
				// agentProfiles is the runner's advertised named-profile set
				// (multi-agent-profile design §2/§6); the new-session form and
				// each task-sheet's resume agent dropdown populate their
				// options from the union of this across runners.
				profiles := make([]any, 0, len(r.AgentProfiles))
				for _, p := range r.AgentProfiles {
					profiles = append(profiles, string(p.Name))
				}
				runners = append(runners, map[string]any{
					// id is WHICH runner process, cid is WHERE it is reached.
					// One value answered both until identity stopped being an
					// address, and neither was exposed here before that.
					"id":       r.Id.Hex(),
					"cid":      cli.RunnerCIDStr(r.Cid),
					"hostname": string(r.Hostname),
					// Which platform a runner is decides real things — the shell
					// an `ssh host cmd` reaches, how its roots are spelled.
					"goos": cli.RunnerGOOSStr(r.Goos),
					// The commit the runner process runs: rev is what ls
					// prints as rev=, revDetail the full commit with what an
					// unknown or dirty value means (cli.RunnerRevisionDetail).
					"rev":       cli.RunnerRevisionStr(r, 12),
					"revDetail": cli.RunnerRevisionDetail(r),
					// revShort is the card's badge (8 hex); revVsServer is
					// cli.RunnerBuildRelation's kind: "same" / "older" /
					// "newer" / "diverged" / "differs" / "unknown", with its
					// short label ("3 older"), `ls`'s row token ("3-older"),
					// its sentence and the commit distance as a number.
					// revOrder is the build's place in the history
					// (cli.Build.OrderDetail).
					"revShort":     cli.RunnerRevisionStr(r, 8),
					"revVsServer":  cli.RunnerBuildRelation(r, lr).Kind,
					"revVsLabel":   cli.RunnerBuildRelation(r, lr).Label(),
					"revVsToken":   cli.RunnerBuildRelation(r, lr).Token(),
					"revVsDetail":  cli.RunnerBuildRelation(r, lr).Detail(),
					"revVsCommits": float64(cli.RunnerBuildRelation(r, lr).Commits),
					"revOrder":     cli.RunnerBuildIn(r, lr).OrderDetail(),
					"status":       r.Status.String(),
					"tasks":        float64(r.ActiveTasksLen),
					"maxTasks":     float64(r.MaxTasks),
					"roots":        roots,
					"rootLabels":   rootLabels,
					// Why the last reread of its roots file failed, "" when
					// it read well (roots-reload spec R4).
					"rootsFileError": runnerRootsFileError(r),
					// The same for its agents file; the agents are then the
					// ones in use.
					"agentsFileError": cli.RunnerAgentsFileError(r),
					// The roots with their two switches, and whether the
					// runner takes edits of them: ls's remote_edit= word,
					// and how to allow them ("" when it does).
					"rootModes":      rootSwitchesJS(r),
					"remoteEdit":     cli.RunnerRemoteEditStr(r),
					"remoteEditHelp": cli.RunnerRemoteEditHelp(r),
					// Which routes its file transfers and port forwards may
					// take: ls's word, and the word in a sentence.
					"dataRoutes":     cli.RunnerDataRoutesStr(r),
					"dataRoutesHelp": cli.RunnerDataRoutesHelp(r),
					// Which routes reach it, one line each with the reason;
					// direct's last outcome is what others got.
					"routeLines":       stringsJS(cli.RunnerRoutesLines(r)),
					"connectedAt":      float64(r.ConnectedAt),
					"lastTaskActivity": float64(r.LastTaskActivity),
					"agentBin":         string(r.AgentBin),
					"agentProfiles":    profiles,
					"skillsInjected":   r.SkillsInjected(),
					// keyLabel is the display string ls and the TUI show
					// (label, or key prefix); key is raw.
					"keyLabel": cli.RunnerKeyStr(r),
					"key":      hex.EncodeToString(r.Key[:]),
					// What this runner's machine offers and each operation's
					// last record, in ls's words (maint= / last_<name>=); null
					// when the row carries none.
					"maint": maintJS(r.Maintenance(), false),
					// binding is the display string ls prints as binding=
					// (bound enrollment, C2); boundTasks the full ids.
					"binding":    cli.BindingLabel(r.Bound),
					"boundTasks": boundTasks,
					// serves is ls's serves=: whose tasks it takes;
					// servesWords the same list with whole ids, which
					// runnerServes takes back.
					"serves":      cli.ServesLabel(r.Serves, names),
					"servesWords": stringsJS(cli.ServesWords(r.Serves)),
					// link is the display string ls prints as link=; the
					// raw kind, record id and relay identity ride beside it.
					"link":       cli.RunnerLinkStr(r),
					"linkKind":   r.Link.String(),
					"linkRecord": float64(r.LinkRecord),
					"linkVia":    cli.RunnerLinkViaHex(r),
					// linkTarget: the dial-record URL a named cid stands for.
					"linkTarget": string(r.LinkTarget),
					// The runner's machine (cli.HostReading); null when it
					// has reported none.
					"host": hostReadingJS(cli.RunnerHostReading(r), cli.RunnerDiskWhat),
				})
			}
			tasks := make([]any, 0, len(lr.Tasks))
			levels := cli.TaskLevels(lr.Tasks)
			parentRoots := cli.ParentRoots(lr.Tasks)
			for _, t := range lr.Tasks {
				row := map[string]any{
					// parentDescendants is how many tasks sit below this one when
					// it is a root of the creator tree, else 0: the 親のみ filter
					// admits the rows above 0 (cli.ParentRoots).
					"parentDescendants": float64(parentRoots[hex.EncodeToString(t.Id.Id[:])]),
					"id":                hex.EncodeToString(t.Id.Id[:]),
					"status":            t.Status.String(),
					"kind":              t.Kind.String(),
					"repoPath":          string(t.RepoPath),
					"prompt":            string(t.Prompt),
					"assignedTo":        runnerIdentityOrEmpty(t.AssignedTo),
					"exitCode":          float64(t.ExitCode),
					"createdAt":         float64(t.CreatedAt),
					"startedAt":         float64(t.StartedAt),
					"endedAt":           float64(t.EndedAt),
					"origin":            callerLabel(t.Origin),
					"resumedBy":         callerLabel(t.ResumedBy),
					// The schedule this task is bound to (pillar S), raw 32 hex,
					// "" when bound to none: the row prints its first 8
					// characters and the sheet the whole id (item 22/23).
					"scheduleId": cli.TaskScheduleHex(&t),
					"issueId":    cli.TaskIssueHex(&t),
					// The task's display name (D21, any kind) and a
					// credential's expiry / last use: raw nanos (0 = not a
					// credential, or a last use not seen since the server
					// started) beside credentialMeta, the ls row's own words
					// (cli.CredentialColumns) the row appends as they are.
					"name": string(t.Name),
					// owner is ls's user= ("" for the operator's tasks),
					// ownerId the raw id; isUser marks a user's own row.
					"owner":                ownerJS(t.Owner, names),
					"ownerId":              creatorFull(t.Owner),
					"isUser":               t.IsUser(),
					"credentialExpiresAt":  float64(t.CredentialExpiresAt),
					"credentialLastUsedAt": float64(t.CredentialLastUsedAt),
					"credentialMeta":       strings.TrimSpace(cli.CredentialColumns(&t)),
					"createdBy":            creatorShort(t.CreatorTaskId),
					// createdById is the RAW full id beside the short label:
					// the parent-picker dialog highlights the current parent
					// by exact id (a truncated prefix could match the wrong
					// row) — same label+raw pattern as capsBits/scopeBase.
					"createdById": creatorFull(t.CreatorTaskId),
					// holdDeadline is the raw nanos, not a label: the sheet
					// shows a countdown, and a formatted string cannot be
					// counted down from. 0 for a task with no hold. Same
					// label+raw split the caps/scope fields use.
					"holdDeadline": float64(t.HoldDeadlineNs),
					"caps":         cli.CapsLabel(t.Capabilities),
					"scope":        cli.ScopeLabel(t.Scope),
					// Rendered in Go, as every surface's: the page formats
					// nothing about provenance itself.
					"authority": cli.AuthorityLabel(t),
					// Who moved the parent link, "" when never moved.
					"reparent": cli.ParentChangedLabel(t),
					// Raw prefill fields beside the labels: the re-grant
					// dialog seeds its chips/radios/checklist from these —
					// back-parsing label forms like "all,-spawn" would mean
					// re-implementing ParseCaps in JS.
					"capsBits": float64(uint64(t.Capabilities)),
					// The tree node's capability mark, rendered once in Go
					// (cli.TierMark, the TUI's too) so the page holds no copy
					// of the tier table.
					"tierMark":  tierMarkOf(t.Capabilities),
					"tierClass": tierClassOf(t.Capabilities),
					"scopeBase": t.Scope.Base.String(),
					"scopeIds":  scopeIDStrings(t.Scope),
					// exclude_self is the action base's other half.
					"scopeExcludeSelf": t.Scope.ExcludeSelf(),
					// The visibility half, raw and in the same shape, because
					// the dialog now edits it rather than carrying it blind.
					// scopeVisBase is "" when the rank is NOT STATED, which is
					// its own value ("visibility follows the action base") and
					// not a synonym for subtree — the radio row needs the
					// three-state distinction the wire keeps in
					// vis_base_present.
					"scopeVisBase": visBaseString(t.Scope),
					"scopeVisIds":  scopeVisIDStrings(t.Scope),
					// scopeFor is the label; scopeForSpecs is the raw
					// "CAPS=SCOPE" list the re-grant dialog sends straight
					// back, so a round trip through the UI cannot lose a
					// narrowing it did not show a control for.
					"scopeFor":      cli.OverridesLabel(t.Overrides),
					"scopeForSpecs": overrideSpecs(t.Overrides),
					"scopeByCap":    scopeByCapJS(t.Capabilities, t.Scope, t.Overrides),
					// Grant conditions (C4): the label for the row and sheet,
					// per bit for machine readers, and the raw "CAPS=COND"
					// list the dialogs send back beside scopeForSpecs.
					// "grant" because "conditions" is the background run's.
					"grantConditions": cli.ConditionsLabel(t.Overrides, t.GrantConditions),
					// The overlap warning (grant conditions spec, § Surfaces),
					// rendered by the CLI's function: "" when there is none.
					"actionOverlap":        cli.ActionOverlapLabel(t.ActionOverlap),
					"agentsUnbound":        cli.AgentsUnboundLabel(cli.AgentsUnbound(t.Capabilities, t.Scope, t.Overrides)),
					"grantConditionsByCap": stringMapJS(cli.ConditionsByCap(t.Capabilities, t.Overrides, t.GrantConditions)),
					"grantConditionSpecs":  grantConditionSpecs(t.Overrides, t.GrantConditions),
					// The delegation bound: labels for the row and sheet, raw
					// values in the scope's own shape for the dialogs' prefill.
					"delegateCaps":             cli.CapsLabel(t.DelegateCaps),
					"delegateCapsBits":         float64(uint64(t.DelegateCaps)),
					"delegateScope":            cli.ScopeLabel(t.DelegateScope),
					"delegateScopeBase":        t.DelegateScope.Base.String(),
					"delegateScopeExcludeSelf": t.DelegateScope.ExcludeSelf(),
					"delegateScopeVisBase":     visBaseString(t.DelegateScope),
					"delegateScopeIds":         scopeIDStrings(t.DelegateScope),
					"delegateScopeVisIds":      scopeVisIDStrings(t.DelegateScope),
					// The spawn limits: label + raw pair each, and the
					// subtree's record count.
					"spawnDepth":     limitJS(t.SpawnDepth),
					"maxDescendants": limitJS(t.MaxDescendants),
					"descendants":    float64(t.Descendants),
					// agentProfile is the named profile this task last ran under
					// (empty = runner default); the resume action sheet's agent
					// dropdown defaults to this (multi-agent-profile design §4b).
					"agentProfile": string(t.AgentProfile),
					// extraArgs is the current run's per-task agent args, []
					// when none: what the one-click resumes send and the
					// Resume… dialog starts from (specs/2026-11-29-resume-agent-args-design.md).
					"extraArgs": stringsJS(t.ExtraArgs.AsStrings()),
					// skillsInjected says the runner this task was assigned to
					// declares it injects the harness skill + inbox hook. It
					// rides on the task, not on the runners array, because a
					// confined caller is served zero runners — see handleList.
					"skillsInjected": t.SkillsInjected(),
					// Observers on the live session, split by what they can do.
					// Independent of the Running/Detached status, which tracks
					// only the CONTROL attach — a task watched through this
					// UI's own preview reads Detached with viewers > 0.
					"viewers":   float64(t.Viewers),
					"cowriters": float64(t.Cowriters),
					// Commands running in the task's WORKTREE — a different
					// subject from the session above, and deliberately not gated
					// on one: a task that ended with uncommitted work keeps its
					// tree and can still be exec'd there, on the host (exec_host).
					"execCount": float64(t.ExecCount),
					// Where an exec through exec_run runs for the task, as the
					// CLI and TUI word it (cli.TaskExecRunPlace); "" before a
					// first run.
					"execRunPlace": cli.TaskExecRunPlace(&t),
					// The tokens the task used, worded as the CLI and TUI word
					// them: the row's few characters ("" = no report) and the
					// detail's lines ([] = nothing to say yet).
					"tokens": cli.TaskTokens(t.Usage),
					"usage":  stringsJS(cli.TaskUsageLines(&t)),
					// Terminal-failure reason (e.g. "runner_disconnected"); empty
					// for non-failed tasks. Rendered in red on the task card.
					"errorMsg": string(t.ErrorMessage),
					// Server-clock idle age of the live session's PTY output;
					// -1 = no live interactive session / no output yet. JS
					// derives the busy/idle badge from this (never from local
					// clock math — cross-host skew).
					"outputIdleMs": outputIdleMs(t),
					// The task's self-reported line and its server stamp / age.
					// progressAt is a decimal STRING: a nanosecond stamp does not
					// fit a JS number, and it goes back to the server as an
					// await-progress baseline, where a rounded value would fire
					// spuriously or late. "0" = never written.
					"progress":      string(t.Progress),
					"progressAt":    strconv.FormatUint(t.ProgressAt, 10),
					"progressAgeMs": float64(t.ProgressAgeMs),
					// The live window title; meaningful only when liveTerminal.
					"liveTerminal": t.LiveTerminal(),
					"title":        string(t.Title),
					// The hook-reported lifecycle (wire word, "" never
					// reported); lifecycleAt is a decimal string like
					// progressAt. And the program's OSC 7501 report, live-only
					// like the title.
					"lifecycle":      protocol.LifecycleWord(t.Lifecycle),
					"lifecycleAt":    strconv.FormatUint(t.LifecycleAt, 10),
					"lifecycleAgeMs": float64(t.LifecycleAgeMs),
					"programState":   protocol.ProgramWord(t.ProgramState),
					"programKind":    protocol.ProgramKindWord(t.ProgramKind),
					"programMsg":     string(t.ProgramMsg),
					// Run mode (pillar A): the wire word, the row/sheet label
					// rendered in Go as the CLI and TUI render it (cli.RunStr),
					// and the raw conditions a resume prefills Compose from
					// (A-D15) — durations in ms, turnEnd a wire word.
					"runMode": cli.EnumWireName(t.RunMode.String()),
					"runStr":  cli.RunStr(&t),
					// The run number and whether the live session is being
					// recorded (A-D20, A-D22).
					"run":       float64(t.Run),
					"recording": t.Recording(),
					// A `session new --oneshot` run (A3, A-D29): the raw bit a
					// Compose prefill sets its one-shot box from, and the
					// kind as the ls row words it (interactive+oneshot).
					"oneshot":   t.Kind == protocol.TaskKind_Oneshot,
					"kindLabel": cli.KindLabel(&t),
					// The run's child has no PTY (A-D33): the raw bit a
					// Compose prefill sets its PTY select from.
					"noPty": t.NoPty(),
					"conditions": map[string]any{
						"deadlineMs":     float64(t.Conditions.DeadlineMs),
						"turnEnd":        cli.EnumWireName(t.Conditions.TurnEnd.String()),
						"quietMs":        float64(t.Conditions.QuietMs),
						"blockedMs":      float64(t.Conditions.BlockedMs),
						"queueTimeoutMs": float64(t.Conditions.QueueTimeoutMs),
					},
				}
				// level: generations below a root, counted once by cli.TaskLevels
				// (the `ls` / TUI counter). Absent, not 0, for a task outside the
				// set; levelLowerBound marks a chain that left the set ("N+").
				if l := levels.Of(&t); l != nil {
					row["level"] = float64(l.N)
					row["levelLowerBound"] = l.AtLeast
				}
				tasks = append(tasks, row)
			}
			// taskTree is the creator hierarchy WITH its grid positions, both
			// computed here rather than in JS. cli.BuildTaskTree already backs
			// `ls --tree` and the TUI, and cli.TaskTreeLayout is the half that
			// can be subtly wrong (siblings on top of each other, a parent off
			// centre) — Go is where this repo can test that. JS is left a
			// painter: multiply col/depth by a spacing, draw a circle and an
			// edge to parent.
			// Kept for the tree's reach mode and what-if, which ask about it on
			// every redraw and must not wait on a request to do so.
			lastListing = lr.Tasks
			lastRunners = lr.Runners
			lastWithheld = lr.RunnersWithheld()
			lastLimited = lr.RunnersLimited()
			taskTree, grantEdges := taskTreeOf(lr.Tasks, lr.Tasks)
			// The same tree with 親のみ on. Laid out apart rather than filtered in
			// the page: a dropped task would leave its column empty.
			parentTree, parentGrantEdges := taskTreeOf(lr.Tasks, cli.ParentTreeTasks(lr.Tasks))

			// Fetch the live connection list using the same long-lived client
			// (Pitfall 3 / feedback_reuse_long_lived_client: never dial+close here).
			// If ConnListWith fails (e.g. server lacks the capability), we return an
			// empty array so the topology section gracefully shows "(none)" rather than
			// breaking the entire snapshot.
			connInfos, connErr := c.ConnListWith(ctx)
			lastConns, lastConnsErr = connInfos, connErr
			if connErr != nil {
				slog.Warn("snapshot: ConnListWith failed (topology will be empty)", warnAttrs(connErr)...)
			}
			conns := make([]any, 0, len(connInfos))
			for _, ci := range connInfos {
				cidStr := string(ci.Cid)
				conns = append(conns, map[string]any{
					"cid":           cidStr,
					"role":          connRoleLower(ci.Role),
					"roleLabel":     ci.RoleLabel(),
					"remoteAddr":    connRemoteAddr(cidStr),
					"principalTask": hex.EncodeToString(ci.PrincipalTask.Id[:]),
					// Which runner PROCESS a runner conn belongs to, and the
					// only thing that still joins a conn row to a task: the
					// page used to compare task.assignedTo against cid, which
					// held when a runner's identity WAS its connection id.
					// Empty for every non-runner role, so the page can test it
					// for truth the way it tests assignedTo.
					"principalRunner": runnerIdentityOrEmpty(ci.PrincipalRunner),
					"connectedAt":     float64(ci.ConnectedAt),
					"identified":      ci.Identified(),
				})
			}
			// Fetch the live port-forward registry using the same long-lived
			// client (Pitfall 3: never dial+close here). A failure here must
			// not fail the whole snapshot — log and emit an empty array,
			// exactly as the conns section above degrades.
			fwInfos, fwErr := c.PortForwardListWith(ctx, cli.ForwardListQuery{})
			lastForwards, lastForwardsErr = fwInfos, fwErr
			if fwErr != nil {
				slog.Warn("snapshot: PortForwardListWith failed (forwards will be empty)", warnAttrs(fwErr)...)
			}
			forwards := make([]any, 0, len(fwInfos))
			for i := range fwInfos {
				forwards = append(forwards, cli.ForwardSnapshotRow(&fwInfos[i]))
			}
			// Execs ride the same poll as forwards, and for the same reason:
			// both are shared server-side registries with no push
			// subscription, so a panel fed by the snapshot is as fresh as one
			// that fetched on its own and costs no extra round trip.
			execInfos, execErr := c.ExecRunListWith(ctx, "")
			if execErr != nil {
				slog.Warn("snapshot: ExecRunListWith failed (execs will be empty)", warnAttrs(execErr)...)
			}
			execs := make([]any, 0, len(execInfos))
			for i := range execInfos {
				execs = append(execs, cli.ExecSnapshotRow(&execInfos[i]))
			}
			// Watchers ride the same poll as execs and forwards: a shared
			// server-side registry with no push subscription.
			watcherInfos, wErr := c.AwaitIdleListWith(ctx, "")
			if wErr != nil {
				slog.Warn("snapshot: AwaitIdleListWith failed (watchers will be empty)", warnAttrs(wErr)...)
			}
			idleWatchers := make([]any, 0, len(watcherInfos))
			for i := range watcherInfos {
				w := &watcherInfos[i]
				idleWatchers = append(idleWatchers, map[string]any{
					"watcher_id":   float64(w.WatcherId),
					"task":         hex.EncodeToString(w.TaskId.Id[:]),
					"sink":         cli.AwaitIdleSinkString(w.Sink),
					"topic":        string(w.Topic),
					"threshold_ms": float64(w.ThresholdMs),
					"condition":    cli.AwaitConditionString(w.Condition),
					"signal":       protocol.AwaitIdleSignalString(w.Signal),
					"waits_for":    cli.AwaitWatcherWaitsFor(w),
					// RAW, for the exec rows' reason: the page re-renders per poll.
					"armed_unix_ms": float64(w.ArmedUnixMs),
					"by":            cli.AwaitIdleWatcherBy(w),
				})
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"runners":       runners,
				"tasks":         tasks,
				"taskTree":      taskTree,
				"grantEdges":    grantEdges,
				"parentTree":    map[string]any{"taskTree": parentTree, "grantEdges": parentGrantEdges},
				"conns":         conns,
				"forwards":      forwards,
				"execs":         execs,
				"idle_watchers": idleWatchers,
				// float64: syscall/js takes no uint32.
				"finishedOmitted": float64(lr.FinishedOmitted),
				"refused":         refusedJS(lr.Tasks),
				// runners is empty because the caller lacks runner_view
				// (runner-view spec D7), not because none is connected.
				"runnersWithheld": lr.RunnersWithheld(),
				// The words a surface shows for it, so the page does not restate them.
				"runnersWithheldNote": cli.RunnersWithheldNote,
				// runners holds only the ones the caller's runner_view names
				// (runner-view condition spec V5), and the words for it.
				"runnersLimited":     lr.RunnersLimited(),
				"runnersLimitedNote": cli.RunnersLimitedNote,
				// The server's own machine, carried with the runners; null
				// when the listing has none.
				"serverHost": hostReadingJS(cli.ServerHostReading(lr), cli.ServerDiskWhat),
				// The server's own maintenance operations and records, under
				// the same gate; null when the listing has none.
				"serverMaint": maintJS(lr.ServerMaintenance(), true),
				// The server's build, as a runner's revDetail; shown only
				// with the server card (serverHost or serverMaint).
				"serverRevDetail": cli.ServerRevisionDetail(lr),
				"serverRevShort":  cli.ServerRevisionStr(lr, 8),
				// Its place in the history, as a runner's revOrder.
				"serverRevOrder": cli.ServerBuildIn(lr).OrderDetail(),
				// The builds the machines run, one group per build, the
				// server's first (cli.BuildGroups).
				"buildGroups": buildGroupsJS(cli.BuildGroups(lr)),
				// This page's own build: the wasm the browser loaded, which
				// stays the old one until a reload.
				"pageBuild": pageBuildJS(lr),
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// hostReadingJS is a machine reading for the page, every string made by the
// cli functions `ls` and the TUI print with, so the page computes no number
// and judges no threshold itself: fields is the ls form, cell the TUI's,
// detail the label/value lines, gauges the bars, cores each logical CPU's busy
// percent (null when not reported). nil (JS null) when there is no reading.
func hostReadingJS(h cli.HostReading, diskWhat string) any {
	if !h.Reported() {
		return nil
	}
	gauges := make([]any, 0, 3)
	for _, g := range h.Gauges() {
		gauges = append(gauges, map[string]any{
			"name": g.Name, "text": g.Text, "fill": float64(g.Fill), "warn": g.Warn, "present": g.Present,
		})
	}
	detail := make([]any, 0, 5)
	for _, l := range h.DetailLines(diskWhat) {
		detail = append(detail, []any{l[0], l[1]})
	}
	var cores any
	if u, ok := h.CPUUsage(); ok {
		l := make([]any, len(u.PerCPU))
		for i, p := range u.PerCPU {
			l[i] = float64(p)
		}
		cores = l
	}
	return map[string]any{
		"cores":  cores,
		"fields": h.Fields(),
		"cell":   h.Cell(),
		"detail": detail,
		"gauges": gauges,
		"stale":  h.Stale(),
		"warn":   h.LoadHigh() || h.MemLow() || h.DiskLow(),
		"ageMs":  float64(h.Age.Milliseconds()),
	}
}

// harnessOverview builds cli.BuildOverview over the last snapshot poll plus a
// fresh read of the board and the caps-request list, and hands the page its JSON -- the same object
// `overview --json` prints, so the page renders fields it does not compute.
//
//	harness.overview() -> Promise<Overview>
func harnessOverview(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			in := cli.OverviewInput{
				Runners: lastRunners, RunnersWithheld: lastWithheld, RunnersLimited: lastLimited, Tasks: lastListing,
				Conns: lastConns, ConnsErr: lastConnsErr,
				Forwards: lastForwards, ForwardsErr: lastForwardsErr,
			}
			in.Topics, in.Newest, in.TopicsWithheld, in.TopicsErr = c.OverviewBoardWith(rootCtx)
			in.CapsRequests, _, in.CapsRequestsErr = c.CapsRequestList(rootCtx)
			blob, err := json.Marshal(cli.BuildOverview(in, time.Now()))
			if err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.Global().Get("JSON").Call("parse", string(blob)))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessTopology is cli.BuildTopology over the last snapshot poll, as the
// object `topology --json` prints: the page draws fields it does not compute.
//
//	harness.topology() -> Topology
func harnessTopology(this js.Value, args []js.Value) any {
	blob, err := json.Marshal(cli.BuildTopology(cli.TopologyInput{
		Runners: lastRunners, RunnersWithheld: lastWithheld, RunnersLimited: lastLimited, Tasks: lastListing,
		Conns: lastConns, ConnsErr: lastConnsErr}))
	if err != nil {
		return js.Null()
	}
	return js.Global().Get("JSON").Call("parse", string(blob))
}

// harnessGridSet answers the session grid's one question — WHICH tasks — plus
// the label naming that choice.
//
//	harness.gridSet({mode, anchor, ids}) -> Promise<{ids: string[], label: string}>
//	  mode:   "all" | "subtree" | "descendants" | "ids"
//	  anchor: 32-hex task id, for subtree / descendants
//	  ids:    array of 32-hex task ids, for "ids"
//
// Both halves come from cli.GridSet, the same call the TUI's g / z / Z keys and
// its `grid` verb make. The set has to be shared because "who is whose child"
// and "which tasks did this one's scope name" are answered in Go; the LABEL has
// to be shared for a duller reason — two surfaces formatting it themselves is
// how the same set ends up with two names.
//
// What is TILEABLE stays on the JS side (liveInteractiveTasks + the per-session
// toggles), which already owns that predicate for the other entry points.
func harnessGridSet(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 || args[0].Type() != js.TypeObject {
				rejectErr(reject, errors.New("gridSet: pass {mode, anchor, ids}"))
				return
			}
			req := args[0]
			mode, err := cli.ParseGridScopeMode(jsString(req, "mode"))
			if err != nil {
				rejectErr(reject, err)
				return
			}
			var idHexes []string
			if v := req.Get("ids"); v.Type() == js.TypeObject {
				for i := 0; i < v.Length(); i++ {
					idHexes = append(idHexes, v.Index(i).String())
				}
			}
			lr, err := c.Snapshot(rootCtx)
			if err != nil {
				rejectErr(reject, fmt.Errorf("gridSet: %w", err))
				return
			}
			set, label, err := cli.GridSet(lr.Tasks, mode, jsString(req, "anchor"), idHexes)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			ids := make([]any, 0, len(set))
			for _, t := range set {
				ids = append(ids, hex.EncodeToString(t.Id.Id[:]))
			}
			resolve.Invoke(js.ValueOf(map[string]any{"ids": ids, "label": label}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// jsString reads an optional string field, treating a missing/null one as "".
func jsString(o js.Value, key string) string {
	if v := o.Get(key); v.Type() == js.TypeString {
		return v.String()
	}
	return ""
}

// harnessCancel cancels a queued/running task.
//
//	harness.cancel("0123abcd...") -> Promise<void>
func harnessCancel(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("cancel: missing taskID arg"))
				return
			}
			taskIDHex := args[0].String()
			if err := c.Cancel(rootCtx, taskIDHex); err != nil {
				rejectErr(reject, fmt.Errorf("cancel: %w", err))
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardTopics lists all agentboard topics with aggregate metadata.
//
//	harness.boardTopics() -> Promise<[{name, lastSeq, lastPublishedAtMs, msgCount, retractedCount[, retain, retainBy, diskBytes]}]>
func harnessBoardTopics(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			topics, err := c.BoardTopics(rootCtx)
			if err != nil {
				rejectErr(reject, fmt.Errorf("boardTopics: %w", err))
				return
			}
			out := make([]any, 0, len(topics))
			for _, t := range topics {
				row := map[string]any{
					"name": t.Name,
					// Board seq is UnixNano-seeded (~1.9e18), well beyond
					// JS Number.MAX_SAFE_INTEGER (2^53-1). Emit as a decimal
					// string so precision survives the JS boundary; a float64
					// here silently rounds to the nearest ULP (~256).
					"lastSeq":           strconv.FormatUint(t.LastSeq, 10),
					"lastPublishedAtMs": float64(t.LastPublishedAtMs),
					"msgCount":          float64(t.MsgCount),
					// Withdrawn messages (agent retract), counted apart from
					// msgCount so that one keeps meaning "what a subscriber
					// would receive".
					"retractedCount": float64(t.RetractedCount),
				}
				// Present only on a retained topic, in the CLI's words.
				if rt := t.Retention; rt != nil {
					row["retain"] = rt.Label()
					row["retainBy"] = rt.SetByLabel()
					row["diskBytes"] = float64(rt.DiskBytes)
					// 0 when forever; Unix ms otherwise (safe as a JS number:
					// far below 2^53).
					row["retainUntilMs"] = float64(0)
					if !rt.ExpiresAt.IsZero() {
						row["retainUntilMs"] = float64(rt.ExpiresAt.UnixMilli())
					}
					// The seq board flush emptied the ring through, a decimal
					// string like every seq; "" when never flushed.
					row["retainFlushed"] = ""
					if rt.RingFloor != 0 {
						row["retainFlushed"] = strconv.FormatUint(rt.RingFloor, 10)
					}
				}
				out = append(out, row)
			}
			resolve.Invoke(js.ValueOf(out))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardSubscribers lists each task's agentboard subscription set,
// optionally narrowed to the tasks a publish to one topic would reach.
//
//	harness.boardSubscribers(topic?) -> Promise<[{taskId, hostname, agentProfile, patterns, contacts}]>
//
// No u64 crosses this boundary, so unlike boardRead/boardTopics nothing here
// needs the decimal-string treatment.
func harnessBoardSubscribers(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		topic := ""
		if len(args) > 0 && args[0].Type() == js.TypeString {
			topic = args[0].String()
		}
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			rows, err := c.BoardSubscribers(rootCtx, topic)
			if err != nil {
				rejectErr(reject, fmt.Errorf("boardSubscribers: %w", err))
				return
			}
			out := make([]any, 0, len(rows))
			for _, r := range rows {
				contacts := make([]any, 0, len(r.Contacts))
				for _, ct := range r.Contacts {
					contacts = append(contacts, ct)
				}
				pats := make([]any, 0, len(r.Patterns))
				for _, pt := range r.Patterns {
					pats = append(pats, map[string]any{
						"name": pt.Name,
						// shown is a board seq, and those are UnixNano-seeded
						// (~1.9e18) -- past Number.MAX_SAFE_INTEGER. Emit it as a
						// decimal string for the same reason lastSeq is: a float64
						// silently rounds to the nearest ULP (~256).
						"shown":   strconv.FormatUint(pt.Shown, 10),
						"pending": float64(pt.Pending),
						// A member (board join), not only a subscriber.
						"joined": pt.Joined,
					})
				}
				out = append(out, map[string]any{
					"taskId": r.TaskHex,
					// Empty hostname means registered but not yet attached;
					// the JS side renders it as "-" rather than hiding the row.
					"hostname":     r.Hostname,
					"agentProfile": r.AgentProfile,
					"patterns":     pats,
					// Reply routes, newest first; [] when there are none.
					"contacts": contacts,
				})
			}
			resolve.Invoke(js.ValueOf(out))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardRead returns all retained messages for a topic, or with
// beforeSeq and limit one page of those below beforeSeq (a decimal string),
// as `board read --before --limit` does: past the ring on a retained topic.
// Either way the rows come oldest first.
//
//	harness.boardRead(topic, beforeSeq?, limit?) -> Promise<{found, msgs:[{seq,fromTask,fromHostname,agentProfile,replyToTopic,receivedAtMs,payload,retracted,retractedAtMs,retractedBy,retractedByTask}]}>
func harnessBoardRead(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 1 {
				rejectErr(reject, errors.New("boardRead: missing topic arg"))
				return
			}
			topic := args[0].String()
			var beforeSeq uint64
			var limit uint16
			if len(args) >= 3 && args[2].Type() == js.TypeNumber && args[2].Int() > 0 {
				b, perr := strconv.ParseUint(args[1].String(), 10, 64)
				if perr != nil {
					rejectErr(reject, fmt.Errorf("boardRead: beforeSeq %q is not a seq", args[1].String()))
					return
				}
				beforeSeq, limit = b, uint16(min(args[2].Int(), math.MaxUint16))
			}
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			msgs, found, err := c.BoardReadPage(rootCtx, topic, beforeSeq, limit)
			if err != nil {
				rejectErr(reject, fmt.Errorf("boardRead: %w", err))
				return
			}
			if limit > 0 {
				// A page comes newest first; the pane lists oldest first.
				sort.Slice(msgs, func(i, j int) bool { return msgs[i].Seq < msgs[j].Seq })
			}
			// The per-message delivery answer is computed HERE, in Go, and
			// shipped as a result rather than as inputs: comparing board seqs
			// in JS needs BigInt (they exceed Number.MAX_SAFE_INTEGER), and a
			// second implementation of the comparison is exactly the mirror
			// this codebase keeps getting bitten by. A subscribers failure is
			// not fatal to the read — the messages still cross, with 0/0.
			subs, serr := c.BoardSubscribers(rootCtx, topic)
			if serr != nil {
				subs = nil
			}
			msgsOut := make([]any, 0, len(msgs))
			for _, m := range msgs {
				shownN, shownTotal := cli.ShownTo(subs, topic, m.Seq)
				msgsOut = append(msgsOut, boardMessageJS(m, shownN, shownTotal))
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"found": found,
				"msgs":  msgsOut,
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardThread returns the agentboard's reply chains, already assembled
// and ordered.
//
//	harness.boardThread() -> Promise<{window, text, conversations, rows:
//	                                   [{seq, inReplyTo, topic, conversation,
//	                                   depth, isLast, orphan, gutter, size, body,
//	                                   from{...}, retracted, retractedAtMs,
//	                                   retractedBy}]}>
//
// `window` is cli.ThreadWindowOperator, the same sentence the CLI prints. It
// crosses the bridge rather than being retyped in JS because a view whose
// emptiness is explained by two slightly different sentences on two surfaces is
// a view whose explanation nobody trusts.
//
// The walk happens in Go — the browser receives rows in draw order with the
// depth and last-child flags already decided, and must not follow inReplyTo
// itself. A conversation spans topics (each agent receives on its own
// chat.<short-id>), so a second walk in JS would be free to disagree with the
// one the CLI and TUI draw, which is the mirror this codebase keeps getting
// bitten by.
//
// `gutter` ships the rendered tree prefix for the same reason cli.ShownTo's
// result crosses rather than its inputs: one implementation of the ├─/└─/│
// columns, not two.
func harnessBoardThread(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			rows, err := cli.CollectThreadsWith(rootCtx, c, cli.ThreadFilter{})
			if err != nil {
				rejectErr(reject, fmt.Errorf("boardThread: %w", err))
				return
			}
			out := make([]any, 0, len(rows))
			for _, r := range rows {
				isLast := make([]any, 0, len(r.IsLast))
				for _, b := range r.IsLast {
					isLast = append(isLast, b)
				}
				out = append(out, map[string]any{
					// Decimal strings, not float64: a board seq is
					// UnixNano-seeded (~1.9e18) and past
					// Number.MAX_SAFE_INTEGER, so a float64 rounds to the
					// nearest ULP (~256). This view joins parent to child on
					// seq equality alone, so rounding would not misprint a
					// number — it would attach replies to the wrong parent and
					// still look plausible.
					"seq":       strconv.FormatUint(r.Msg.Seq, 10),
					"inReplyTo": strconv.FormatUint(r.Msg.InReplyTo, 10),
					"topic":     r.Topic,
					"depth":     float64(r.Depth),
					"isLast":    isLast,
					"gutter":    cli.TreePrefix(r.IsLast),
					"orphan":    r.Orphan,
					// Which conversation this row's chain belongs to. The
					// browser sections on it and looks its header up below; it
					// derives neither, for the same reason it does not walk the
					// reply links.
					"conversation": r.Conversation,
					// Always populated, so a zero here means a zero-byte
					// publish rather than a field nobody filled in.
					"size": float64(r.Size),
					// Escaped on this side. A body is an untrusted peer's
					// bytes and this surface has no byte-extraction path to
					// protect — that is `--json` on the CLI — so the browser
					// never receives a raw control byte to decide about.
					"body":         cli.EscapeForTerminal(r.Msg.Payload),
					"replyToTopic": r.Msg.ReplyToTopic,
					"receivedAtMs": float64(r.Msg.ReceivedAtMs),
					"from": map[string]any{
						"taskId":       r.Msg.FromTaskHex,
						"hostname":     r.Msg.FromHostname,
						"agentProfile": r.Msg.FromAgentProfile,
						"senderKind":   r.Msg.SenderKind,
						"senderParty":  cli.SenderDisplay(r.Msg.SenderKind, r.Msg.FromTaskHex, r.Msg.FromName),
					},
					"retracted":     r.Msg.Retracted,
					"retractedAtMs": float64(r.Msg.RetractedAtMs),
					"retractedBy": func() string {
						if !r.Msg.Retracted {
							return ""
						}
						return cli.RetractedByLabel(r.Msg)
					}(),
				})
			}
			// One header per conversation, rendered by cli.ConversationHeader —
			// the same spelling the CLI and TUI print. Sent as a list rather
			// than stamped on a row so the browser cannot show two different
			// headers for one section.
			secRows := map[string][]cli.ThreadRow{}
			var secOrder []string
			for _, r := range rows {
				if _, ok := secRows[r.Conversation]; !ok {
					secOrder = append(secOrder, r.Conversation)
				}
				secRows[r.Conversation] = append(secRows[r.Conversation], r)
			}
			convs := make([]any, 0, len(secOrder))
			for _, k := range secOrder {
				convs = append(convs, map[string]any{
					"key":    k,
					"header": cli.ConversationHeader(secRows[k]),
				})
			}
			// `text` is the whole board as ONE sheet, rendered by the same
			// cli.RenderThreads the CLI prints through — so what the export
			// modal shows, and what it saves, is byte-for-byte
			// `harness-cli board thread`.
			//
			// It rides THIS response rather than a second bridge call on
			// purpose: the modal must show what the view was painted from, and
			// a fetch at button-press time could answer with a board that has
			// moved. One fetch, both forms.
			//
			// BodyEscaped, not BodyExact: this is a browser, so there is no
			// byte-extraction path to protect here (that is `--json` on the
			// CLI) and a raw control byte has no business reaching the DOM.
			var sheet strings.Builder
			if rerr := cli.RenderThreads(&sheet, rows, cli.ThreadRenderOptions{
				Body:   cli.BodyEscaped,
				Window: cli.ThreadWindowOperator,
			}, nil); rerr != nil {
				rejectErr(reject, fmt.Errorf("boardThread: render: %w", rerr))
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"window":        cli.ThreadWindowOperator,
				"rows":          out,
				"conversations": convs,
				"text":          sheet.String(),
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardPurge purges one message (seq != 0) or an entire topic (seq == 0).
//
//	harness.boardPurge(topic, seq) -> Promise<{purged, found}>
func harnessBoardPurge(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 2 {
				rejectErr(reject, errors.New("boardPurge: missing topic/seq args"))
				return
			}
			topic := args[0].String()
			// Per-message seq arrives as a decimal string (see boardRead):
			// board seq is UnixNano-seeded and exceeds JS's 2^53 safe-integer
			// range, so a float64 round-trip rounds it and the purge misses the
			// retained message. Whole-topic purge passes a JS number 0. Branch
			// on the JS type: parse the exact u64 from a string, take .Float()
			// only for the (small, exact) numeric case.
			var seq uint64
			if args[1].Type() == js.TypeString {
				parsed, perr := strconv.ParseUint(args[1].String(), 10, 64)
				if perr != nil {
					rejectErr(reject, fmt.Errorf("boardPurge: bad seq %q: %w", args[1].String(), perr))
					return
				}
				seq = parsed
			} else {
				seq = uint64(args[1].Float())
			}
			purged, found, err := c.BoardPurge(rootCtx, topic, seq)
			if err != nil {
				rejectErr(reject, fmt.Errorf("boardPurge: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"purged": float64(purged),
				"found":  found,
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardRetract withdraws ONE message (seq must be non-zero): it leaves
// every agent-facing path and stays readable in this view until the topic ages
// out. Unlike boardPurge there is no whole-topic form, so seq 0 is a caller
// error here rather than a wider operation.
//
//	harness.boardRetract(topic, seq) -> Promise<{found}>
//
// harnessBoardSend publishes as the operator:
// harness.boardSend({topic, inReplyTo, replyTo, noWake, noRetireOnReply, body}) → {seq, deliveredTo}.
// inReplyTo and the returned seq are decimal strings, for boardRetract's
// reason: a board seq exceeds JS's 2^53 safe-integer range.
func harnessBoardSend(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 || args[0].Type() != js.TypeObject {
				rejectErr(reject, errors.New("boardSend: want {topic, inReplyTo, replyTo, noWake, body}"))
				return
			}
			o := args[0]
			str := func(k string) string {
				if v := o.Get(k); v.Type() == js.TypeString {
					return v.String()
				}
				return ""
			}
			p := cli.BoardSendParams{Topic: str("topic"), ReplyTo: str("replyTo"),
				NoWake: o.Get("noWake").Truthy(), NoRetireOnReply: o.Get("noRetireOnReply").Truthy()}
			if s := str("inReplyTo"); s != "" {
				seq, perr := strconv.ParseUint(s, 10, 64)
				if perr != nil {
					rejectErr(reject, fmt.Errorf("boardSend: bad inReplyTo %q: %w", s, perr))
					return
				}
				p.InReplyTo = seq
			}
			res, err := c.BoardSend(rootCtx, p, []byte(str("body")))
			if err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"seq":         strconv.FormatUint(res.Seq, 10),
				"deliveredTo": int(res.DeliveredTo),
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardRetain sets a topic's retention. value is what `board retain
// --ttl` takes ("72h", "forever"); it is parsed here, by the CLI's own parser,
// so the page holds no second copy of the grammar. Stopping is
// harnessBoardUnretain, its own call, as it is its own button.
//
//	harness.boardRetain(topic, value) -> Promise<{label}>
func harnessBoardRetain(this js.Value, args []js.Value) any {
	return boardRetainPromise(args, "boardRetain", func(c *cli.Client, topic, value string) (string, error) {
		ttl, forever, err := cli.ParseRetainTTL(value)
		if err != nil {
			return "", err
		}
		if err := c.BoardRetain(rootCtx, topic, ttl, forever, false); err != nil {
			return "", err
		}
		return cli.TopicRetention{TTL: ttl, Forever: forever}.Label(), nil
	})
}

// harnessBoardUnretain stops retaining a topic: its disk copy goes and it
// falls back to the board TTL.
//
//	harness.boardUnretain(topic) -> Promise<{label: "cleared"}>
func harnessBoardUnretain(this js.Value, args []js.Value) any {
	return boardRetainPromise(args, "boardUnretain", func(c *cli.Client, topic, _ string) (string, error) {
		if err := c.BoardRetain(rootCtx, topic, 0, false, true); err != nil {
			return "", err
		}
		return "cleared", nil
	})
}

// boardRetainPromise runs one retention call off the JS thread: args[0] is
// the topic, args[1] (when given) the value do reads.
func boardRetainPromise(args []js.Value, name string, do func(c *cli.Client, topic, value string) (string, error)) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 || args[0].String() == "" {
				rejectErr(reject, fmt.Errorf("%s: missing topic", name))
				return
			}
			value := ""
			if len(args) > 1 {
				value = args[1].String()
			}
			label, err := do(c, args[0].String(), value)
			if err != nil {
				rejectErr(reject, fmt.Errorf("%s: %w", name, err))
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{"label": label}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardWake wakes a topic's subscribers without publishing:
// harness.boardWake(topic) → {woken}.
func harnessBoardWake(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 || args[0].String() == "" {
				rejectErr(reject, errors.New("boardWake: missing topic"))
				return
			}
			n, err := c.BoardWake(rootCtx, args[0].String())
			if err != nil {
				rejectErr(reject, fmt.Errorf("boardWake: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{"woken": n}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardContactsClear forgets one contact of a task, or all of them when
// topic is empty:
//
//	harness.boardContactsClear(taskId, topic) -> Promise<{found, removed, label}>
//
// label is cli.ClearContactsLabel, so the page reports the result in the CLI's
// and the TUI's words.
func harnessBoardContactsClear(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 2 {
				rejectErr(reject, errors.New("boardContactsClear: missing taskId/topic args"))
				return
			}
			task, topic := args[0].String(), args[1].String()
			n, found, err := c.BoardContactsClear(rootCtx, task, topic)
			if err != nil {
				rejectErr(reject, fmt.Errorf("boardContactsClear: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"found":   found,
				"removed": n,
				"label":   cli.ClearContactsLabel(task, topic, n, found),
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardMembership subscribes / joins / unsubscribes / leaves a task on
// a topic, as `board <op> <task> <topic>` does:
//
//	harness.boardMembership(taskId, topic, op) -> Promise<{label}>
//
// op is "subscribe", "unsubscribe", "join" or "leave"; a refusal rejects with
// the status name, as the CLI exits naming it.
func harnessBoardMembership(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 3 {
				rejectErr(reject, errors.New("boardMembership: missing taskId/topic/op args"))
				return
			}
			task, topic, name := args[0].String(), args[1].String(), args[2].String()
			ops := map[string]protocol.BoardMembershipOp{
				"subscribe": protocol.BoardMembershipOp_Subscribe, "unsubscribe": protocol.BoardMembershipOp_Unsubscribe,
				"join": protocol.BoardMembershipOp_Join, "leave": protocol.BoardMembershipOp_Leave,
			}
			op, ok := ops[name]
			if !ok {
				rejectErr(reject, fmt.Errorf("boardMembership: unknown op %q", name))
				return
			}
			if err := c.BoardMembership(rootCtx, task, topic, op); err != nil {
				rejectErr(reject, err)
				return
			}
			short := task
			if len(short) > 8 {
				short = short[:8]
			}
			resolve.Invoke(js.ValueOf(map[string]any{"label": fmt.Sprintf("board %s %s %s: ok", name, short, topic)}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

func harnessBoardRetract(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 2 {
				rejectErr(reject, errors.New("boardRetract: missing topic/seq args"))
				return
			}
			topic := args[0].String()
			// Same decimal-string handling as boardPurge, and for the same
			// reason: a board seq exceeds JS's 2^53 safe-integer range, so a
			// float64 round-trip rounds it and the retract misses the message.
			var seq uint64
			if args[1].Type() == js.TypeString {
				parsed, perr := strconv.ParseUint(args[1].String(), 10, 64)
				if perr != nil {
					rejectErr(reject, fmt.Errorf("boardRetract: bad seq %q: %w", args[1].String(), perr))
					return
				}
				seq = parsed
			} else {
				seq = uint64(args[1].Float())
			}
			if seq == 0 {
				rejectErr(reject, errors.New("boardRetract: seq must be non-zero (there is no whole-topic retract)"))
				return
			}
			found, err := c.BoardRetract(rootCtx, topic, seq)
			if err != nil {
				rejectErr(reject, fmt.Errorf("boardRetract: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"found": found,
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessBoardThreadOp runs one thread-scoped destructive verb over ONE
// conversation, across every topic it spans.
//
// The key is the one this page was GIVEN — every chain row carries its
// `conversation`, stamped by SelectThreads in Go — and it is passed straight
// back. The browser never constructs or re-derives a key: a mirrored
// implementation of conversationKey here would be free to disagree about which
// exchange a message belongs to, and would have no way to fail loudly when the
// grammar grows.
//
// The work is cli.FanoutThread, the same function the CLI verbs and the TUI
// action call, so this surface cannot grow its own partitioning. That matters
// on the retract path specifically: a message the caller already knows is
// withdrawn must not be asked about, because the server collapses
// already-withdrawn into the same not-found a missing message gets.
//
//	harness.boardRetractThread(key) -> Promise<{header, rows:[{seq,topic,outcome}], summary, stoppedBy}>
//	harness.boardPurgeThread(key)   -> same shape
func harnessBoardThreadOp(op cli.ThreadOp, name string) func(js.Value, []js.Value) any {
	return func(this js.Value, args []js.Value) any {
		executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
			resolve := promiseArgs[0]
			reject := promiseArgs[1]
			go func() {
				c, err := currentClient()
				if err != nil {
					rejectErr(reject, err)
					return
				}
				if len(args) < 1 || args[0].Type() != js.TypeString || args[0].String() == "" {
					// No selector is the whole-board form the CLI declares
					// unreachable; this surface must not be the one that offers
					// it.
					rejectErr(reject, fmt.Errorf("%s: a conversation key is required", name))
					return
				}
				key := args[0].String()
				res, ferr := cli.FanoutThread(rootCtx, c, op, cli.ThreadFilter{Conversation: key})
				if ferr != nil {
					rejectErr(reject, fmt.Errorf("%s: %w", name, ferr))
					return
				}
				rows := make([]any, 0, len(res.Rows))
				for _, r := range res.Rows {
					rows = append(rows, map[string]any{
						// Decimal string for the same reason boardRead's seqs
						// are: a board seq exceeds JS's 2^53 safe range.
						"seq":     strconv.FormatUint(r.Seq, 10),
						"topic":   r.Topic,
						"outcome": r.Outcome,
					})
				}
				// stoppedBy is the error that ended the run, reported ALONGSIDE
				// the partial result rather than instead of it: what completed
				// is the useful half, and the run is idempotent.
				stoppedBy := ""
				if res.Err != nil {
					stoppedBy = res.Err.Error()
				}
				resolve.Invoke(js.ValueOf(map[string]any{
					"header":    res.Header,
					"rows":      rows,
					"summary":   res.Summary(),
					"stoppedBy": stoppedBy,
				}))
			}()
			return nil
		})
		defer executor.Release()
		return js.Global().Get("Promise").New(executor)
	}
}

// harnessForwardKill closes one registered port forward. Unlike board seq
// (which must travel as a decimal string because it is UnixNano-seeded and
// exceeds JS's 2^53 safe range), forward ids come from a small `next++`
// counter, so a JS number round-trips exactly.
//
//	harness.forwardKill(forwardId) -> Promise<void>
func harnessForwardKill(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("forwardKill: missing forward id"))
				return
			}
			id := uint64(args[0].Float())
			if err := c.KillPortForwardWith(rootCtx, id); err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessRawOpen opens a port forward whose client-side endpoint is this page: no
// local listener exists (a browser cannot bind one), the runner dials host:port,
// and bytes arrive via the harness_rawData hook keyed by paneKey. The page mints
// paneKey and may rawClose it while this is still in flight — that supersedes
// the open instead of leaving a registered forward behind.
//
//	harness.rawOpen(paneKey, taskIDHex, host, port, onHost?) -> Promise<void>
//
// onHost: the runner connects from its host (forward_local_host), not from
// where the task's agent runs (forward_local).
func harnessRawOpen(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 4 {
				rejectErr(reject, errors.New("rawOpen: want (paneKey, taskIDHex, host, port)"))
				return
			}
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if err := cli.OpenRawPane(rootCtx, c, args[0].String(), args[1].String(), args[2].String(), args[3].Int(),
				len(args) > 4 && args[4].Truthy()); err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessRawSend writes bytes to a pane's connection.
//
//	harness.rawSend(key, Uint8Array) -> Promise<void>
func harnessRawSend(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 2 {
				rejectErr(reject, errors.New("rawSend: want (key, Uint8Array)"))
				return
			}
			val := args[1]
			data := make([]byte, val.Get("length").Int())
			js.CopyBytesToGo(data, val)
			if err := cli.SendRawPane(args[0].String(), data); err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessRawClose closes a pane's connection, which deregisters the forward.
//
//	harness.rawSendHTTP(key, {method, path, headers, body}) -> Promise<number>
//
// Resolves with the number of bytes written, so the caller can account for a
// request it did not assemble.
//
// headers is a newline-separated string, matching the TUI's textarea: one
// header per line, so neither surface has to invent a separator.
func harnessRawSendHTTP(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 2 || args[1].Type() != js.TypeObject {
				rejectErr(reject, errors.New("rawSendHTTP: want (key, {method, path, headers, body})"))
				return
			}
			spec := httpSpecFromJS(args[1])
			n, err := cli.SendRawPaneHTTP(args[0].String(), spec)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.ValueOf(n))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// httpSpecFromJS reads the {method, path, headers, body} object both HTTP
// bindings take.
//
// headers arrives in two shapes because its two producers genuinely differ:
// the raw pane collects it in a textarea (one header per line, matching the
// TUI, so neither surface has to invent a separator), while the preview shim
// already holds them structured and would have to join them only to have this
// split them again. Accepting both here keeps one parser instead of two that
// could drift apart.
func httpSpecFromJS(o js.Value) cli.HTTPRequestSpec {
	if o.Type() != js.TypeObject {
		return cli.HTTPRequestSpec{}
	}
	str := func(k string) string {
		v := o.Get(k)
		if v.Type() != js.TypeString {
			return ""
		}
		return v.String()
	}
	var headers []string
	add := func(line string) {
		if strings.TrimSpace(line) != "" {
			headers = append(headers, strings.TrimSpace(line))
		}
	}
	switch h := o.Get("headers"); {
	case h.Type() == js.TypeString:
		for _, line := range strings.Split(h.String(), "\n") {
			add(line)
		}
	case h.Type() == js.TypeObject && h.Get("length").Type() == js.TypeNumber:
		for i := 0; i < h.Length(); i++ {
			if v := h.Index(i); v.Type() == js.TypeString {
				add(v.String())
			}
		}
	}
	return cli.HTTPRequestSpec{
		Method:  str("method"),
		Path:    str("path"),
		Headers: headers,
		Body:    []byte(str("body")),
	}
}

// harnessHTTPFetch sends one HTTP request over a fresh in-process forward and
// resolves with the PARSED response. Unlike rawOpen/rawSend it holds nothing:
// the forward is opened, used and closed inside this one call, so a page
// issuing N fetches leaves nothing behind to clean up.
//
// This exists for the rendered HTML preview, whose page cannot assemble
// request bytes or decode a chunked response itself — see
// docs/superpowers/specs/2026-08-12-webui-preview-pinned-api-target-design.md.
// Whether the caller is ALLOWED to reach host:port is decided by the page-side
// bridge against the target the operator pinned; this binding is the transport
// and deliberately does not re-litigate it.
//
//	harness.httpFetch(taskIDHex, host, port, {method, path, headers, body}, onHost?)
//	  -> Promise<{status, statusText, headers, body, truncated}>
func harnessHTTPFetch(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 4 || args[3].Type() != js.TypeObject {
				rejectErr(reject, errors.New("httpFetch: want (taskIDHex, host, port, {method, path, headers, body})"))
				return
			}
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			res, err := cli.HTTPFetch(rootCtx, c, args[0].String(), args[1].String(), args[2].Int(),
				len(args) > 4 && args[4].Truthy(), httpSpecFromJS(args[3]))
			if err != nil {
				rejectErr(reject, err)
				return
			}
			body := js.Global().Get("Uint8Array").New(len(res.Body))
			js.CopyBytesToJS(body, res.Body)
			headers := js.Global().Get("Array").New(len(res.Headers))
			for i, h := range res.Headers {
				pair := js.Global().Get("Array").New(2)
				pair.SetIndex(0, h[0])
				pair.SetIndex(1, h[1])
				headers.SetIndex(i, pair)
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"status":     res.Status,
				"statusText": res.StatusText,
				"headers":    headers,
				"body":       body,
				"truncated":  res.Truncated,
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harness.rawClose(key) -> Promise<void>
func harnessRawClose(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 1 {
				rejectErr(reject, errors.New("rawClose: missing pane key"))
				return
			}
			cli.CloseRawPane(args[0].String())
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessServerDialRunner asks the connected server to reverse-dial a
// Listen-mode runner (Phase A / Phase B relay). Used in ACL environments
// where the runner cannot dial the server directly.
//
//	harness.serverDialRunner(runnerCID)              -> Promise<{text, ok}>  // direct dial
//	harness.serverDialRunner(runnerCID, viaCIDStr)   -> Promise<{text, ok}>  // relayed via
//
// text is cli.FormatServerDialRunner's line, the wording every surface uses.
func harnessServerDialRunner(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("serverDialRunner: missing runnerCID arg"))
				return
			}
			runnerCIDStr := args[0].String()
			targetCID, err := objproto.ParseConnectionID(runnerCIDStr,
				objproto.ParseOption_AllowRandomID|objproto.ParseOption_ResolveAddr)
			if err != nil {
				rejectErr(reject, fmt.Errorf("serverDialRunner: parse runner CID: %w", err))
				return
			}
			var viaStr string
			if len(args) >= 2 && args[1].Type() == js.TypeString {
				viaStr = args[1].String()
			}
			via, err := cli.ParseDialVia(viaStr)
			if err != nil {
				rejectErr(reject, fmt.Errorf("serverDialRunner: %w", err))
				return
			}
			resp, err := cli.ServerDialRunnerWith(rootCtx, c,
				protocol.ConnIDFromObjproto(targetCID), via)
			if err != nil {
				rejectErr(reject, fmt.Errorf("serverDialRunner: %w", err))
				return
			}
			text, ok := cli.FormatServerDialRunner(runnerCIDStr, viaStr, resp.Status)
			resolve.Invoke(js.ValueOf(map[string]any{"text": text, "ok": ok}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// runnerKeyPromise runs fn on the connected client and resolves with
// {text, ok}: text rendered by the cli.FormatRunner* function the CLI and TUI
// print with, ok false for any answer the CLI would exit non-zero on.
func runnerKeyPromise(fn func(c *cli.Client) (string, bool, error)) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			text, ok, err := fn(c)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{"text": text, "ok": ok}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harness.runnerEnroll(pubkeyHex, label, bind, serves) -> Promise<{text, ok}>
//
// bind is --bind's raw text, or null when --bind was not given; parsed here
// by verb.ParseBindFlag so the browser applies the same rule as the CLI. serves
// is --serves' raw text, "" when not given (verb.ParseServes).
func harnessRunnerEnroll(this js.Value, args []js.Value) any {
	var pubkey, label, bindText string
	bindGiven := false
	if len(args) > 0 {
		pubkey = args[0].String()
	}
	if len(args) > 1 && args[1].Type() == js.TypeString {
		label = args[1].String()
	}
	if len(args) > 2 && args[2].Type() == js.TypeString {
		bindText, bindGiven = args[2].String(), true
	}
	servesText := argString(args, 3)
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		key, err := hex.DecodeString(pubkey)
		if err != nil {
			return "", false, fmt.Errorf("runner enroll: %w", err)
		}
		var bound []protocol.TaskID
		if bindGiven {
			if bound, err = verb.ParseBindFlag(bindText); err != nil {
				return "", false, fmt.Errorf("runner enroll: --bind: %w", err)
			}
		}
		var serves []string
		if servesText != "" {
			if serves, err = verb.ParseServes(servesText); err != nil {
				return "", false, fmt.Errorf("runner enroll: --serves: %w", err)
			}
		}
		st, err := cli.RunnerEnrollWith(rootCtx, c, key, label, bound, serves)
		if err != nil {
			return "", false, err
		}
		return cli.FormatRunnerEnroll(st, key, label, bound, serves), st == protocol.RunnerKeyStatus_Ok || st == protocol.RunnerKeyStatus_AlreadyEnrolled, nil
	})
}

// harness.runnerKeys() -> Promise<{text, ok}>
func harnessRunnerKeys(this js.Value, args []js.Value) any {
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		rows, err := cli.RunnerKeysWith(rootCtx, c)
		if err != nil {
			return "", false, err
		}
		return cli.FormatRunnerKeys(rows), true, nil
	})
}

// harness.runnerUnenroll(prefix, force) -> Promise<{text, ok}>
func harnessRunnerUnenroll(this js.Value, args []js.Value) any {
	var prefix string
	var force bool
	if len(args) > 0 {
		prefix = args[0].String()
	}
	if len(args) > 1 {
		force = args[1].Truthy()
	}
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		st, res, err := cli.RunnerUnenrollWith(rootCtx, c, prefix, force)
		if err != nil {
			return "", false, err
		}
		text, ok := cli.FormatRunnerUnenroll(st, res)
		return text, ok, nil
	})
}

// --- server-defined actions (grant conditions spec C8, C13) ---------------

// jsStringArray reads a JS array of strings; anything else is empty.
func jsStringArray(v js.Value) []string {
	if v.Type() != js.TypeObject {
		return nil
	}
	out := make([]string, 0, v.Length())
	for i := 0; i < v.Length(); i++ {
		out = append(out, v.Index(i).String())
	}
	return out
}

// harness.actionPut({edit, ref, revision, name, description, descriptionSet,
// params: [--param specs], template: [words]}) -> Promise<{text, ok}>
//
// The params are parsed here with the CLI's rule and the definition goes
// through the same funnel (cli.RunActionPut), so the browser cannot accept a
// definition the CLI would refuse.
func harnessActionPut(this js.Value, args []js.Value) any {
	in := js.Undefined()
	if len(args) > 0 {
		in = args[0]
	}
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		if in.Type() != js.TypeObject {
			return "", false, errors.New("actionPut: missing options")
		}
		var params []protocol.ActionParam
		for _, spec := range jsStringArray(in.Get("params")) {
			p, err := actiondef.ParseParam(spec)
			if err != nil {
				return "", false, err
			}
			params = append(params, p)
		}
		rev := 0
		if r := in.Get("revision"); r.Type() == js.TypeNumber {
			rev = r.Int()
		}
		return c.RunActionPut(rootCtx, cli.ActionPutInput{
			Edit: optBool(in, "edit"), Ref: optString(in, "ref"), Revision: uint32(rev),
			Name: optString(in, "name"), Description: optString(in, "description"), DescriptionSet: optBool(in, "descriptionSet"),
			Params: params, Template: jsStringArray(in.Get("template")),
		})
	})
}

// jsonPromise resolves with fn's value marshalled to JSON and parsed back in
// JS, so the cli view structs cross the bridge as they are, field names from
// their json tags.
func jsonPromise(fn func(c *cli.Client) (any, error)) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve, reject := promiseArgs[0], promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			v, err := fn(c)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			b, err := json.Marshal(v)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.Global().Get("JSON").Call("parse", string(b)))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harness.actionViews() -> Promise<{views: [ActionView], text}>; text is the
// CLI's listing.
func harnessActionViews(this js.Value, args []js.Value) any {
	return jsonPromise(func(c *cli.Client) (any, error) {
		list, err := cli.ActionListWith(rootCtx, c)
		if err != nil {
			return nil, err
		}
		return map[string]any{"views": cli.ActionViews(list), "text": cli.FormatActions(list)}, nil
	})
}

// harness.actionPutForm(form) -> Promise<{text, ok}>: form is a cli.ActionForm
// object; it is refused before sending by the server's own rule.
func harnessActionPutForm(this js.Value, args []js.Value) any {
	raw := ""
	if len(args) > 0 && args[0].Type() == js.TypeObject {
		raw = js.Global().Get("JSON").Call("stringify", args[0]).String()
	}
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		var f cli.ActionForm
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			return "", false, fmt.Errorf("actionPutForm: %w", err)
		}
		in, err := cli.ActionPutInputFromForm(f)
		if err != nil {
			return "", false, err
		}
		return c.RunActionPut(rootCtx, in)
	})
}

// harness.runnerKeyViews() -> Promise<{views: [RunnerKeyView], text}>
func harnessRunnerKeyViews(this js.Value, args []js.Value) any {
	return jsonPromise(func(c *cli.Client) (any, error) {
		rows, err := cli.RunnerKeysWith(rootCtx, c)
		if err != nil {
			return nil, err
		}
		return map[string]any{"views": cli.RunnerKeyViews(rows), "text": cli.FormatRunnerKeys(rows)}, nil
	})
}

// harness.runnerDialViews() -> Promise<{views: [RunnerDialView], text}>
func harnessRunnerDialViews(this js.Value, args []js.Value) any {
	return jsonPromise(func(c *cli.Client) (any, error) {
		rows, err := cli.RunnerDialListWith(rootCtx, c)
		if err != nil {
			return nil, err
		}
		return map[string]any{"views": cli.RunnerDialViews(rows), "text": cli.FormatRunnerDialList(rows)}, nil
	})
}

// harness.runnerUnenrollOffer(prefix, force) -> Promise<ForceOffer>
func harnessRunnerUnenrollOffer(this js.Value, args []js.Value) any {
	prefix, force := jsArgString(args, 0), len(args) > 1 && args[1].Truthy()
	return jsonPromise(func(c *cli.Client) (any, error) {
		st, res, err := cli.RunnerUnenrollWith(rootCtx, c, prefix, force)
		if err != nil {
			return nil, err
		}
		return cli.UnenrollOffer(st, res), nil
	})
}

// harness.runnerKickOffer(runnerIDPrefix, force) -> Promise<ForceOffer>
func harnessRunnerKickOffer(this js.Value, args []js.Value) any {
	prefix, force := jsArgString(args, 0), len(args) > 1 && args[1].Truthy()
	return jsonPromise(func(c *cli.Client) (any, error) {
		st, res, err := cli.RunnerKickWith(rootCtx, c, prefix, force)
		if err != nil {
			return nil, err
		}
		return cli.KickOffer(st, res), nil
	})
}

// maintJS is a machine's maintenance object for the page: ls's maint= text,
// the operations, each record in ls's words, and the server's file error;
// nil when the row carries none.
func maintJS(info *protocol.MaintenanceInfo, server bool) any {
	if info == nil {
		return nil
	}
	ops := make([]any, 0, len(info.Ops))
	for _, o := range info.Ops {
		ops = append(ops, map[string]any{"name": string(o.Name.Name), "restarts": o.Restarts()})
	}
	recs := make([]any, 0, len(info.Records))
	for _, rec := range info.Records {
		recs = append(recs, map[string]any{"name": string(rec.Name.Name), "text": cli.MaintRecordStr(rec, server)})
	}
	return map[string]any{"text": cli.MaintOpsStr(info), "ops": ops, "records": recs, "error": cli.MaintErrorStr(info)}
}

// harness.runnerMaintOffer(runnerIDPrefix, name, force) -> Promise<ForceOffer>
func harnessRunnerMaintOffer(this js.Value, args []js.Value) any {
	prefix, name, force := jsArgString(args, 0), jsArgString(args, 1), len(args) > 2 && args[2].Truthy()
	return jsonPromise(func(c *cli.Client) (any, error) {
		st, res, err := cli.RunnerMaintWith(rootCtx, c, prefix, name, force)
		if err != nil {
			return nil, err
		}
		return cli.MaintOffer(false, name, st, res), nil
	})
}

// harness.serverMaintOffer(name, force) -> Promise<ForceOffer>
func harnessServerMaintOffer(this js.Value, args []js.Value) any {
	name, force := jsArgString(args, 0), len(args) > 1 && args[1].Truthy()
	return jsonPromise(func(c *cli.Client) (any, error) {
		st, res, err := cli.ServerMaintWith(rootCtx, c, name, force)
		if err != nil {
			return nil, err
		}
		return cli.MaintOffer(true, name, st, res), nil
	})
}

// harness.runnerMaint(runnerIDPrefix, name, force) -> Promise<{text, ok}>: the
// command line's runner maint.
func harnessRunnerMaint(this js.Value, args []js.Value) any {
	prefix, name, force := jsArgString(args, 0), jsArgString(args, 1), len(args) > 2 && args[2].Truthy()
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		st, res, err := cli.RunnerMaintWith(rootCtx, c, prefix, name, force)
		if err != nil {
			return "", false, err
		}
		text, ok := cli.FormatMaint(false, name, st, res)
		return text, ok, nil
	})
}

// harness.serverMaint(name, force) -> Promise<{text, ok}>: the command line's
// server maint.
func harnessServerMaint(this js.Value, args []js.Value) any {
	name, force := jsArgString(args, 0), len(args) > 1 && args[1].Truthy()
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		st, res, err := cli.ServerMaintWith(rootCtx, c, name, force)
		if err != nil {
			return "", false, err
		}
		text, ok := cli.FormatMaint(true, name, st, res)
		return text, ok, nil
	})
}

func rootSwitchesJS(r protocol.RunnerInfo) []any {
	out := []any{}
	for _, x := range cli.RunnerRootSwitches(r) {
		out = append(out, map[string]any{"path": x.Path, "worktree": x.Worktree, "inject": x.Inject, "known": x.Known})
	}
	return out
}

// rootsEditPromise sends one change of target's roots file -> Promise<{text,
// ok}>, for the command line and the runner card's Roots dialog alike; err is
// what building e refused.
func rootsEditPromise(target string, e protocol.RootsEdit, err error) any {
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		if err != nil {
			return "", false, fmt.Errorf("%s: %w", cli.RootsEditVerb(e.Op), err)
		}
		st, res, err := cli.EditRunnerRootsWith(rootCtx, c, target, e)
		if err != nil {
			return "", false, fmt.Errorf("%s: %w", cli.RootsEditVerb(e.Op), err)
		}
		text, ok := cli.FormatRootsEdit(target, e, st, res)
		return text, ok, nil
	})
}

// harness.runnerRootsAdd(runner, path, worktree, inject): a switch is "on",
// "off" or "" (not named).
func harnessRunnerRootsAdd(this js.Value, args []js.Value) any {
	e, err := cli.RootsAdd(jsArgString(args, 1), jsArgString(args, 2), jsArgString(args, 3))
	return rootsEditPromise(jsArgString(args, 0), e, err)
}

// harness.runnerRootsSet(runner, path, worktree, inject), as runnerRootsAdd.
func harnessRunnerRootsSet(this js.Value, args []js.Value) any {
	e, err := cli.RootsSet(jsArgString(args, 1), jsArgString(args, 2), jsArgString(args, 3))
	return rootsEditPromise(jsArgString(args, 0), e, err)
}

// harness.runnerRootsRemove(runner, path)
func harnessRunnerRootsRemove(this js.Value, args []js.Value) any {
	e, err := cli.RootsRemove(jsArgString(args, 1))
	return rootsEditPromise(jsArgString(args, 0), e, err)
}

// harness.runnerMaxTasks(runner, n): n in decimal, as text.
func harnessRunnerMaxTasks(this js.Value, args []js.Value) any {
	n, err := strconv.ParseUint(jsArgString(args, 1), 10, 32)
	if err != nil {
		return rootsEditPromise(jsArgString(args, 0), protocol.RootsEdit{Op: protocol.RootsEditOp_SetMaxTasks}, err)
	}
	e, err := cli.MaxTasksEdit(n)
	return rootsEditPromise(jsArgString(args, 0), e, err)
}

// harness.runnerDataRoutes(runner, "any" | "no-direct" | "no-splice")
func harnessRunnerDataRoutes(this js.Value, args []js.Value) any {
	e, err := cli.DataRoutesEdit(jsArgString(args, 1))
	return rootsEditPromise(jsArgString(args, 0), e, err)
}

// harness.actionFormCheck(form) -> "" or the first rule the form breaks, by
// the server's own check (actiondef.Validate through cli.ActionPutInputFromForm),
// so a screen refuses what the server would without restating the rules.
func harnessActionFormCheck(this js.Value, args []js.Value) any {
	if len(args) == 0 || args[0].Type() != js.TypeObject {
		return "actionFormCheck: missing form"
	}
	var f cli.ActionForm
	if err := json.Unmarshal([]byte(js.Global().Get("JSON").Call("stringify", args[0]).String()), &f); err != nil {
		return err.Error()
	}
	if _, err := cli.ActionPutInputFromForm(f); err != nil {
		return err.Error()
	}
	return ""
}

// harness.scheduleForm(id) -> Promise<cli.ScheduleForm>: a stored schedule as
// the Compose schedule tab holds it, for editing it there.
func harnessScheduleForm(this js.Value, args []js.Value) any {
	id := jsArgString(args, 0)
	return jsonPromise(func(c *cli.Client) (any, error) {
		d, err := c.ScheduleShow(rootCtx, id)
		if err != nil {
			return nil, err
		}
		return cli.ScheduleFormOf(d), nil
	})
}

// harness.scheduleEditArgs(id, was, now) -> {args} | {error}: `schedule edit`'s
// argument line for what changed between two cli.ScheduleForm objects
// (cli.ScheduleEditArgs), to be run through harness.scheduleEdit like a typed
// line.
func harnessScheduleEditArgs(this js.Value, args []js.Value) any {
	decode := func(i int) (cli.ScheduleForm, error) {
		var f cli.ScheduleForm
		if len(args) <= i || args[i].Type() != js.TypeObject {
			return f, errors.New("scheduleEditArgs: missing form")
		}
		return f, json.Unmarshal([]byte(js.Global().Get("JSON").Call("stringify", args[i]).String()), &f)
	}
	was, err := decode(1)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	now, err := decode(2)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	line, err := cli.ScheduleEditArgs(jsArgString(args, 0), was, now)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	out := make([]any, len(line))
	for i, a := range line {
		out[i] = a
	}
	return map[string]any{"args": out}
}

// harness.actionTokenValid(value) -> bool, the C12 token rule.
func harnessActionTokenValid(this js.Value, args []js.Value) any {
	return actiondef.ValidToken([]byte(jsArgString(args, 0)))
}

// harness.actionRemove(ref) -> Promise<{text, ok}>
func harnessActionRemove(this js.Value, args []js.Value) any {
	ref := jsArgString(args, 0)
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		return c.RunActionRemove(rootCtx, ref)
	})
}

// harness.actionList() -> Promise<{text, ok}>, the text `action ls` prints.
func harnessActionList(this js.Value, args []js.Value) any {
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		list, err := cli.ActionListWith(rootCtx, c)
		if err != nil {
			return "", false, err
		}
		return cli.FormatActions(list), true, nil
	})
}

func jsArgString(args []js.Value, i int) string {
	if len(args) > i && args[i].Type() == js.TypeString {
		return args[i].String()
	}
	return ""
}

// harness.runnerDialAdd(candidates, keyPrefix, label, viaRecord) -> Promise<{text, ok}>
// candidates is the comma-separated list, as typed; viaRecord is the relay record's 8-hex id
// or "" (absent or "" are the same).
func harnessRunnerDialAdd(this js.Value, args []js.Value) any {
	candidates, keyPrefix, label, viaRecord := jsArgString(args, 0), jsArgString(args, 1), jsArgString(args, 2), jsArgString(args, 3)
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		cands, err := connauth.SplitCandidates(candidates)
		if err != nil {
			return "", false, fmt.Errorf("runner dial add: %w", err)
		}
		st, id, err := cli.RunnerDialAddWith(rootCtx, c, cands, keyPrefix, label, viaRecord)
		if err != nil {
			return "", false, err
		}
		text, ok := cli.FormatRunnerDialAdd(st, id, cands)
		return text, ok, nil
	})
}

// harness.runnerDialList() -> Promise<{text, ok}>
func harnessRunnerDialList(this js.Value, args []js.Value) any {
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		rows, err := cli.RunnerDialListWith(rootCtx, c)
		if err != nil {
			return "", false, err
		}
		return cli.FormatRunnerDialList(rows), true, nil
	})
}

// harness.runnerDialRemove(id) -> Promise<{text, ok}>
func harnessRunnerDialRemove(this js.Value, args []js.Value) any {
	idText := jsArgString(args, 0)
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		id, err := cli.ParseDialID(idText)
		if err != nil {
			return "", false, fmt.Errorf("runner dial rm: %w", err)
		}
		st, err := cli.RunnerDialRemoveWith(rootCtx, c, id)
		if err != nil {
			return "", false, err
		}
		text, ok := cli.FormatRunnerDialRemove(st, id)
		return text, ok, nil
	})
}

// harness.runnerKick(runnerIDPrefix, force) -> Promise<{text, ok}>
func harnessRunnerKick(this js.Value, args []js.Value) any {
	prefix := jsArgString(args, 0)
	force := len(args) > 1 && args[1].Truthy()
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		st, res, err := cli.RunnerKickWith(rootCtx, c, prefix, force)
		if err != nil {
			return "", false, err
		}
		text, ok := cli.FormatRunnerKick(st, res)
		return text, ok, nil
	})
}

// harness.runnerDrain(runnerIDPrefix, off) -> Promise<{text, ok}>
func harnessRunnerDrain(this js.Value, args []js.Value) any {
	prefix := jsArgString(args, 0)
	off := len(args) > 1 && args[1].Truthy()
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		r, err := cli.RunnerDrainWith(rootCtx, c, prefix, off)
		if err != nil {
			return "", false, err
		}
		text, ok := cli.FormatRunnerDrain(off, r)
		return text, ok, nil
	})
}

// harness.runnerUpdate(runnerIDPrefix, force) -> Promise<{text, ok}>
func harnessRunnerUpdate(this js.Value, args []js.Value) any {
	prefix := jsArgString(args, 0)
	force := len(args) > 1 && args[1].Truthy()
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		st, res, err := cli.RunnerUpdateWith(rootCtx, c, prefix, force)
		if err != nil {
			return "", false, err
		}
		text, ok := cli.FormatRunnerUpdate(st, res)
		return text, ok, nil
	})
}

// hostLogReadJS is what a log view asks for: a tail or a byte range (opts, as
// `server log --offset/--max-bytes`), or with before set, the part of the log
// that ends where the view's text starts (cli.HostLogBeforeWith). lines asks a
// tail to start at a line boundary, as a before read does, for a view that
// prepends older reads to it; the command line's `server log` prints the tail
// as the CLI does.
type hostLogReadJS struct {
	opts      cli.HostLogOpts
	hasBefore bool
	before    uint64
	lines     bool
}

func parseHostLogOptsJS(v js.Value) hostLogReadJS {
	var r hostLogReadJS
	if v.IsUndefined() || v.IsNull() || v.Type() != js.TypeObject {
		return r
	}
	if off := v.Get("offset"); !off.IsUndefined() && !off.IsNull() {
		r.opts.HasOffset = true
		r.opts.Offset = uint64(off.Float())
	}
	if mb := v.Get("maxBytes"); !mb.IsUndefined() && !mb.IsNull() {
		if n := mb.Int(); n > 0 {
			r.opts.MaxBytes = uint32(n)
		}
	}
	if b := v.Get("before"); !b.IsUndefined() && !b.IsNull() {
		r.hasBefore = true
		r.before = uint64(b.Float())
	}
	r.lines = v.Get("lines").Truthy()
	return r
}

// readHostLogJS answers one read for the server (runnerPrefix "") or a runner.
// oldest says nothing before the answer's text can be read.
func readHostLogJS(c *cli.Client, runnerPrefix string, r hostLogReadJS) (cli.HostLogSnapshot, bool, error) {
	if r.hasBefore {
		return cli.HostLogBeforeWith(rootCtx, c, runnerPrefix, r.before)
	}
	var snap cli.HostLogSnapshot
	var err error
	if runnerPrefix == "" {
		snap, err = cli.HostLogServerWith(rootCtx, c, r.opts)
	} else {
		snap, err = cli.HostLogRunnerWith(rootCtx, c, runnerPrefix, r.opts)
	}
	if err != nil {
		return snap, false, err
	}
	if !r.opts.HasOffset && r.lines {
		snap = cli.AlignHostLogToLine(snap)
	}
	return snap, snap.StartOffset == 0, nil
}

func hostLogPromise(target, runnerPrefix string, r hostLogReadJS) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			snap, oldest, err := readHostLogJS(c, runnerPrefix, r)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			obj := js.Global().Get("Object").New()
			obj.Set("ok", true)
			obj.Set("header", cli.FormatHostLogHeader(target, snap))
			obj.Set("source", cli.EnumWireName(snap.Source.String()))
			obj.Set("totalSize", float64(snap.TotalSize))
			obj.Set("startOffset", float64(snap.StartOffset))
			obj.Set("oldest", oldest)
			obj.Set("text", string(snap.Data))
			resolve.Invoke(obj)
		}()
		return nil
	})
	return js.Global().Get("Promise").New(executor)
}

// harness.serverLog(opts?) -> Promise<{ok, header, source, totalSize, startOffset, oldest, text}>
// opts: {offset, maxBytes} for a range, {before} for the part ending at before,
// {lines: true} for a tail that starts at a line boundary.
func harnessServerLog(this js.Value, args []js.Value) any {
	var r hostLogReadJS
	if len(args) > 0 {
		r = parseHostLogOptsJS(args[0])
	}
	return hostLogPromise("server", "", r)
}

// harness.runnerLog(runnerIDPrefix, opts?) -> Promise<{ok, header, source, totalSize, startOffset, oldest, text}>
func harnessRunnerLog(this js.Value, args []js.Value) any {
	prefix := jsArgString(args, 0)
	var r hostLogReadJS
	if len(args) > 1 {
		r = parseHostLogOptsJS(args[1])
	}
	return hostLogPromise("runner "+prefix, prefix, r)
}

// harnessWatch starts a watch goroutine. Events are pushed via
// window.harness_onTaskEvent(jsonString). The Promise resolves once the
// watch goroutine has been kicked off; the goroutine itself runs until
// rootCtx is cancelled (page unload) or cli.Watch returns an error.
//
//	harness.watch() -> Promise<void>
func harnessWatch(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			// Wait for the live handle: on reconnect this starter is
			// re-invoked before the new client is installed (see waitForClient).
			c, err := waitForClient(rootCtx)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			pipe := &watchPipe{}
			go func() {
				if err := c.Watch(rootCtx, pipe); err != nil {
					slog.Error("watch ended", "err", err)
				}
			}()
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessPrune asks the server to forget tasks, mirroring `harness-cli prune`'s
// two modes. With taskIds empty it runs in time mode (terminal tasks older than
// `before` are removed). With taskIds non-empty it runs in id mode (before
// ignored; each id must be full 32-hex; active tasks are always skipped).
// Resolves with the cli.Prune human-readable summary text.
//
//	harness.prune({before: "168h"}) -> Promise<string>             // time mode
//	harness.prune({taskIds: ["<32hex>", ...]}) -> Promise<string>  // id mode
//
// harnessRestore puts back task records a prune forgot, rebuilt from the
// server's WAL. Needs `prune` over them, enforced server-side.
//
//	harness.restore([taskIDHex, ...]) -> Promise<string>
func harnessRestore(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("restore: missing task ids"))
				return
			}
			var buf bytesBuffer
			if err := cli.RestoreWith(rootCtx, c, jsArrayToStringSlice(args[0]), &buf); err != nil {
				rejectErr(reject, fmt.Errorf("restore: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(buf.String()))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

func harnessPrune(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("prune: missing options arg"))
				return
			}
			taskIDs := jsArrayToStringSlice(args[0].Get("taskIds"))
			// before is only consulted in time mode; skip parsing (which would
			// reject an empty/absent value) when ids were supplied.
			var before time.Duration
			if len(taskIDs) == 0 {
				before, err = time.ParseDuration(args[0].Get("before").String())
				if err != nil {
					rejectErr(reject, fmt.Errorf("invalid before duration: %w", err))
					return
				}
			}
			var buf bytesBuffer
			if err := c.Prune(rootCtx, before, taskIDs, &buf); err != nil {
				rejectErr(reject, fmt.Errorf("prune: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(buf.String()))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessStartInteractive opens a fresh interactive PTY session for a repo
// and resolves with the server-allocated task id (hex). The signature
// mirrors cli.Interactive (native+wasm) — the server allocates the TaskID
// from OpenInteractiveRequest{RepoPath}, so JS supplies the repo and gets
// the taskID back, not the other way around. An optional "host" field pins
// the session to a specific runner by hostname; an optional "runner" field
// pins by ConnectionID (as returned in an ambiguous_runner rejection's
// candidates — see below). BuildSelector does NOT reject supplying both —
// its switch just prefers Runner when both are set — so this relies on the
// caller (pickRunnerAndRetry in main.js) deliberately clearing host on the
// picker retry, leaving only runner set.
//
// If the selector is ambiguous (Any/ByHostname matches >=2 runners, or,
// once profile-expanded, >=2 (runner,profile) combos), the returned Promise
// rejects with a JS Error whose .code === "ambiguous_runner" and .candidates
// is an array of {cid, hostname, matchedRoot, activeTasks, maxTasks, profile};
// the caller re-invokes startInteractive with runner: candidate.cid and
// agent: candidate.profile to pin the retry (multi-agent-profile design §4a).
//
//	harness.startInteractive({repo: "/abs/path", host: "raspi", agent: "codex"}) -> Promise<taskIDHex>
func harnessStartInteractive(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("startInteractive: missing options arg"))
				return
			}
			opts := args[0]
			repo := opts.Get("repo").String()
			resumeVal := opts.Get("resumeTaskId")
			resumeTaskID := ""
			if resumeVal.Type() == js.TypeString {
				resumeTaskID = resumeVal.String()
			}
			// repo is only required when not resuming — on resume, the
			// server uses the existing TaskEntry's RepoPath.
			if repo == "" && resumeTaskID == "" {
				rejectErr(reject, errors.New("startInteractive: opts.repo is required (unless opts.resumeTaskId is set)"))
				return
			}
			// Both fields are optional; opts.Get(...) returns a TypeUndefined
			// js.Value when the JS caller omits the property. runner is set by
			// the runner-picker retry and by assigned-runner resume actions.
			// js.Value.String() on a non-string type stringifies as "<TYPE>"
			// rather than "" (see syscall/js), so gate on Type() explicitly
			// instead of comparing the stringified form.
			extraArgs := jsArrayToStringSlice(opts.Get("agentArgs"))
			selOpts, selErr := selectorFromOpts(opts)
			if selErr != nil {
				rejectErr(reject, fmt.Errorf("startInteractive: selector: %w", selErr))
				return
			}
			sel, err := cli.BuildSelector(selOpts)
			if err != nil {
				rejectErr(reject, fmt.Errorf("startInteractive: selector: %w", err))
				return
			}
			// Default-deny, matching ParseCaps(""): a JS caller that omits
			// `caps` spawns a task with no control plane. The WebUI always
			// sends its Compose state, so this is the floor for scripted
			// callers, not the button path.
			caps, capsErr := capsFromOpts(opts)
			if capsErr != nil {
				rejectErr(reject, capsErr)
				return
			}
			scope, scopeErr := scopeFromOpts(opts)
			overrides, ovErr := overridesFromOpts(opts)
			if ovErr != nil && scopeErr == nil {
				scopeErr = ovErr
			}
			grantConds, gcErr := grantConditionsFromOpts(opts)
			if gcErr != nil && scopeErr == nil {
				scopeErr = gcErr
			}
			if scopeErr != nil {
				rejectErr(reject, scopeErr)
				return
			}
			resumeCapsOverride := false
			if rcov := opts.Get("resumeCapsOverride"); rcov.Type() == js.TypeBoolean {
				resumeCapsOverride = rcov.Bool()
			}
			scopePresent := false
			if sp := opts.Get("scopePresent"); sp.Type() == js.TypeBoolean {
				scopePresent = sp.Bool()
			}
			resumeConversation := false
			if rc := opts.Get("resumeConversation"); rc.Type() == js.TypeBoolean {
				resumeConversation = rc.Bool()
			}
			resumeExact := false
			if re := opts.Get("resumeExact"); re.Type() == js.TypeBoolean {
				resumeExact = re.Bool()
			}
			// agent selects a named agent profile advertised by the target
			// runner (multi-agent-profile design §6); empty = runner default
			// / (on resume) the resumed task's own profile.
			agentProfile := ""
			if av := opts.Get("agent"); av.Type() == js.TypeString {
				agentProfile = av.String()
			}
			// Initial PTY size. The WebUI itself resizes from the xterm
			// element as soon as it attaches, so these matter for scripted
			// callers opening a session they will not attach to.
			var initRows, initCols uint16
			if rv := opts.Get("rows"); rv.Type() == js.TypeNumber {
				initRows = uint16(rv.Int())
			}
			if cv := opts.Get("cols"); cv.Type() == js.TypeNumber {
				initCols = uint16(cv.Int())
			}
			var eventStream bool
			if ev := opts.Get("eventStream"); ev.Type() == js.TypeBoolean {
				eventStream = ev.Bool()
			}
			// detached: `session new -d` from the command input. The open
			// returns the id and mounts nothing; the size above travels in the
			// request, as it does for a background open.
			detached := opts.Get("detached").Type() == js.TypeBoolean && opts.Get("detached").Bool()
			// A fresh task is given the whole authority; a resume names only what
			// the page marked as typed, and keeps the task's own otherwise.
			fresh := resumeTaskID == ""
			grant := cli.GrantOpts{GrantConditions: grantConds}
			if fresh || resumeCapsOverride {
				grant.Caps = &caps
			}
			if fresh || scopePresent {
				grant.Scope, grant.Overrides = &scope, overrides
			}
			if err := boundFromOpts(opts, fresh, &grant); err != nil {
				rejectErr(reject, fmt.Errorf("interactive: %w", err))
				return
			}
			runMode, rmErr := runModeFromOpts(opts)
			if rmErr != nil {
				rejectErr(reject, fmt.Errorf("interactive: %w", rmErr))
				return
			}
			if eventStream && runMode.Oneshot {
				rejectErr(reject, errors.New("interactive: --oneshot and --stream are mutually exclusive"))
				return
			}
			kind := protocol.TaskKind_Interactive
			if eventStream {
				kind = protocol.TaskKind_Stream
			}
			sopts := cli.SessionOpts{
				Selector: sel, ExtraArgs: extraArgs, ResumeTaskID: resumeTaskID,
				ResumeConversation: resumeConversation, AgentProfile: agentProfile,
				ResumeExact: resumeExact, Detached: detached,
				GrantOpts: grant,
				RunOpts:   cli.RunOpts{Kind: &kind, SizeSet: true, Rows: initRows, Cols: initCols},
			}
			// A background open is detached: no xterm, the id comes back.
			runMode.Apply(&sopts)
			// c.Interactive itself declines to mount the xterm when
			// Kind is TaskKind_Stream (cli/open_interactive_wasm.go): this kind has
			// no PTY, and splicing NDJSON into a terminal is what that guard
			// exists to prevent. JS attaches the chat afterwards.
			taskID, err := c.Interactive(rootCtx, repo, sopts)
			openWarning(taskID, c.TakeOpenWarning(taskID))
			if err != nil {
				if rejectAmbiguous(reject, err) {
					return
				}
				rejectErr(reject, fmt.Errorf("interactive: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(taskID))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// runModeFromOpts reads the run mode, the prompt and the background
// conditions (pillar A spec, A-D15): runMode "background" | "foreground" | ""
// (a resume keeps the task's), durations as milliseconds, turnEnd a wire word.
func runModeFromOpts(opts js.Value) (cli.RunModeFlags, error) {
	var f cli.RunModeFlags
	switch m := optString(opts, "runMode"); m {
	case "background":
		f.Background = true
	case "foreground":
		f.Foreground = true
	case "":
	default:
		return f, fmt.Errorf("runMode %q: want background or foreground", m)
	}
	f.Prompt = optString(opts, "prompt")
	ms := func(key string) time.Duration {
		if v := opts.Get(key); v.Type() == js.TypeNumber && v.Int() > 0 {
			return time.Duration(v.Int()) * time.Millisecond
		}
		return 0
	}
	f.Deadline, f.Quiet, f.Blocked, f.QueueTimeout = ms("deadlineMs"), ms("quietMs"), ms("blockedMs"), ms("queueTimeoutMs")
	var err error
	if f.TurnEnd, err = verb.ParseTurnEnd(optString(opts, "turnEnd")); err != nil {
		return f, err
	}
	// session new --oneshot (A3, A-D29).
	f.Oneshot = opts.Get("oneshot").Type() == js.TypeBoolean && opts.Get("oneshot").Bool()
	// --pty / --no-pty (A-D33): "default" (or absent) sends neither and the
	// server resolves the mode's default; "on" / "off" are the two flags.
	switch v := optString(opts, "pty"); v {
	case "", "default":
	case "on", "off":
		f.PtySet, f.Pty = true, v == "on"
	default:
		return f, fmt.Errorf("pty %q: want default, on or off", v)
	}
	// --worktree / --inject (roots-file spec D10), read like pty.
	for _, t := range []struct {
		key      string
		set, val *bool
	}{{"worktree", &f.WorktreeSet, &f.Worktree}, {"inject", &f.InjectSet, &f.Inject}} {
		switch v := optString(opts, t.key); v {
		case "", "default":
		case "on", "off":
			*t.set, *t.val = true, v == "on"
		default:
			return f, fmt.Errorf("%s %q: want default, on or off", t.key, v)
		}
	}
	return f, recordFromOpts(opts, &f)
}

// harnessSessionMode switches a running session between foreground and
// background (A-D19). Background takes the conditions (deadlineMs required).
//
//	harness.sessionMode({taskId, runMode: "background", deadlineMs: 3600000, ...}) -> Promise<void>
func harnessSessionMode(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("sessionMode: missing options arg"))
				return
			}
			f, err := runModeFromOpts(args[0])
			if err != nil {
				rejectErr(reject, fmt.Errorf("sessionMode: %w", err))
				return
			}
			if !f.Background && !f.Foreground {
				rejectErr(reject, errors.New("sessionMode: runMode must be background or foreground"))
				return
			}
			var cond *protocol.BackgroundConditions
			if f.Background {
				cond = f.Conditions()
			}
			if err := c.SessionMode(rootCtx, optString(args[0], "taskId"), f.Background, cond); err != nil {
				rejectErr(reject, fmt.Errorf("session mode: %w", err))
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessSendInteractive forwards user keystrokes (xterm.onData) to the
// active interactive stream. Synchronous: returns true on success, false if
// no session is active or write failed (error logged via slog).
//
//	harness.sendInteractive(stringOrUint8Array) -> bool
func harnessSendInteractive(this js.Value, args []js.Value) any {
	if len(args) < 1 {
		return js.ValueOf(false)
	}
	val := args[0]
	var data []byte
	switch val.Type() {
	case js.TypeString:
		data = []byte(val.String())
	default:
		// Uint8Array path. We must not pass a non-typed-array to
		// js.CopyBytesToGo; xterm.onData typically yields strings, but
		// xterm-addon-attach style callers may pass Uint8Array.
		length := val.Get("length").Int()
		data = make([]byte, length)
		js.CopyBytesToGo(data, val)
	}
	if err := cli.SendInteractive(data); err != nil {
		slog.Error("sendInteractive", "err", err)
		return js.ValueOf(false)
	}
	return js.ValueOf(true)
}

// harnessResizeInteractive forwards a window-size change to the runner.
// Accepts {cols, rows} as numeric JS fields; non-positive values are
// rejected (returns false) to avoid sending a degenerate Control frame.
//
//	harness.resizeInteractive({cols: 80, rows: 24}) -> bool
func harnessResizeInteractive(this js.Value, args []js.Value) any {
	if len(args) < 1 {
		return js.ValueOf(false)
	}
	opts := args[0]
	cols := opts.Get("cols").Int()
	rows := opts.Get("rows").Int()
	if cols <= 0 || rows <= 0 {
		return js.ValueOf(false)
	}
	if err := cli.ResizeInteractive(uint16(cols), uint16(rows)); err != nil {
		slog.Error("resizeInteractive", "err", err)
		return js.ValueOf(false)
	}
	return js.ValueOf(true)
}

// harnessDetachInteractive closes the active interactive session, if any.
// Idempotent. Used by the page on tab unload or an explicit Detach button.
//
//	harness.detachInteractive() -> undefined
func harnessDetachInteractive(this js.Value, args []js.Value) any {
	cli.DetachInteractive()
	return js.Undefined()
}

// harnessAttachSession re-attaches the browser xterm to an existing detachable
// interactive session. The stream is acquired via AttachSession RPC and installed
// as the singleton activeInteractiveSession; replayed bytes + live output flow
// through harness_xtermWrite automatically.
//
//	harness.attachSession(taskIDHex) -> Promise<taskIDHex>
func harnessAttachSession(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("attachSession: missing taskIDHex arg"))
				return
			}
			taskIDHex := args[0].String()
			if taskIDHex == "" {
				rejectErr(reject, errors.New("attachSession: taskIDHex is empty"))
				return
			}
			mode := protocol.AttachMode_Control
			if len(args) > 1 && args[1].Type() == js.TypeString && args[1].String() == "view" {
				mode = protocol.AttachMode_View
			}
			resultID, err := c.AttachSession(rootCtx, taskIDHex, mode, cli.ReplayFor(lowBandwidth.Load(), 0))
			if err != nil {
				rejectErr(reject, fmt.Errorf("attachSession: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(resultID))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessPreviewStart opens a LIVE preview of a detachable interactive
// session, independent of the activeInteractiveSession singleton. paneKey
// identifies which pane's JS hooks receive the output, so multiple panes can
// each hold an independent stream over the one shared client. Output flows via
// the JS hooks harness_previewOpen / harness_previewWrite /
// harness_previewResize / harness_previewClosed — each called with paneKey as
// their first argument — until harness.previewStop(paneKey) or a fresh
// previewStart for the same paneKey supersedes it.
//
// EVERY pane cowrite-attaches, so any of them can be typed into via
// harness.previewInput — non-takeover, no size authority. The optional third
// argument is not a mode: capReplay=true caps the replayed ring at
// cli.GridPaneReplayLimit, which the grid's small crops want and the full-size
// single preview does not (its scrollback is the point).
//
//	harness.previewStart(paneKey, taskIDHex, capReplay?) -> Promise<taskIDHex>
func harnessPreviewStart(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 2 {
				rejectErr(reject, errors.New("previewStart: missing paneKey/taskIDHex arg"))
				return
			}
			// One deadline over "wait for a client" AND the attach RPC: right after
			// a reconnect the client is installed a moment after 'connected' (see
			// waitForClient), and on a link that died unnoticed the RPC would
			// otherwise wait for the transport to notice, with no bound.
			ctx, cancel := context.WithTimeout(rootCtx, previewStartTimeout)
			defer cancel()
			paneKey := args[0].String()
			taskID := args[1].String()
			// Reserve the pane's generation BEFORE waiting: a stop, a dismissed
			// grid pane, or a newer start for this key during the wait supersedes
			// this one (reserving after the wait would let whichever start
			// reserves second win, which is not always the newer).
			gen := cli.ReservePreview(paneKey)
			c, err := waitForClient(ctx)
			if err != nil {
				rejectCoded(reject, errPreviewTimeout, "timeout")
				return
			}
			var replayLimit uint32
			if len(args) >= 3 && args[2].Truthy() {
				replayLimit = cli.GridPaneReplayLimit
			}
			if err := c.StartReservedPreview(ctx, paneKey, gen, taskID, cli.ReplayFor(lowBandwidth.Load(), replayLimit)); err != nil {
				if ctx.Err() != nil && rootCtx.Err() == nil {
					rejectCoded(reject, errPreviewTimeout, "timeout")
					return
				}
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(taskID)
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessPreviewInput forwards a focused pane's keystrokes to its session over
// the pane's cowrite stream — grid cell or single preview alike. No-op for an
// unknown/closed paneKey. Synchronous
// and panic-safe (a missing arg is a no-op, not a wasm-crashing args[i] panic),
// matching harnessPreviewStop.
//
//	harness.previewInput(paneKey, data)
func harnessPreviewInput(this js.Value, args []js.Value) any {
	if len(args) < 2 {
		return js.Undefined()
	}
	cli.SendPreviewInput(args[0].String(), []byte(args[1].String()))
	return js.Undefined()
}

// harnessPreviewStop tears down the named pane's live preview stream, if
// any. Synchronous and idempotent; a paused/never-started preview is a
// no-op. A missing paneKey arg is also treated as a no-op (rather than
// panicking on args[0]) since this bridge function is synchronous, not a
// promise executor — a panic here would crash the whole wasm module
// instead of just rejecting one call.
//
//	harness.previewStop(paneKey)
func harnessPreviewStop(this js.Value, args []js.Value) any {
	if len(args) < 1 {
		return js.Undefined()
	}
	cli.StopPreview(args[0].String())
	return js.Undefined()
}

// bytesBuffer is a minimal io.Writer used for collecting cli output before
// returning it to JS as a single string. We avoid pulling in bytes.Buffer
// just to dodge any potential growth in wasm bundle size; this is a string-
// safe append-only buffer.
type bytesBuffer struct {
	buf []byte
}

func (b *bytesBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *bytesBuffer) String() string { return string(b.buf) }

// jsArrayToStringSlice converts a JS Array of strings (or undefined / null /
// non-array) into a Go []string. Non-string entries are coerced via
// String() so a value typed as e.g. a Number still produces sensible output;
// nil / undefined / empty arrays yield nil so the wire ExtraArgs field stays
// empty (no allocation, no length-prefix payload).
func jsArrayToStringSlice(v js.Value) []string {
	if v.IsUndefined() || v.IsNull() {
		return nil
	}
	// Treat non-array (e.g. accidentally passed string) as nil rather than
	// panicking on .Index — caller mistakes shouldn't drop the whole RPC.
	if v.Type() != js.TypeObject {
		return nil
	}
	n := v.Length()
	if n <= 0 {
		return nil
	}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		entry := v.Index(i)
		if entry.IsUndefined() || entry.IsNull() {
			continue
		}
		out = append(out, entry.String())
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// watchPipe wraps each line written by cli.Watch in a small JSON object and
// forwards it to window.harness_onTaskEvent. cli.Watch emits one human-
// readable line per event terminated with '\n' (see Watch in cli/watch.go).
// The JS side parses {"line": ...} and can render or further parse as needed.
type watchPipe struct {
	carry []byte
}

func (w *watchPipe) Write(p []byte) (int, error) {
	w.carry = append(w.carry, p...)
	for {
		idx := -1
		for i, b := range w.carry {
			if b == '\n' {
				idx = i
				break
			}
		}
		if idx == -1 {
			break
		}
		line := string(w.carry[:idx])
		w.carry = w.carry[idx+1:]
		evt := map[string]any{"line": line}
		blob, _ := json.Marshal(evt)
		js.Global().Call("harness_onTaskEvent", string(blob))
	}
	return len(p), nil
}

// harnessSendNotification sends a notification to the server.
//
//	harness.sendNotification({level: "info"|"warn"|"error", title: "...", text: "..."}) -> Promise<void>
func harnessSendNotification(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("sendNotification: missing options arg"))
				return
			}
			opts := args[0]
			level := opts.Get("level").String()
			title := opts.Get("title").String()
			text := opts.Get("text").String()
			if err := c.Notify(rootCtx, level, title, text); err != nil {
				rejectErr(reject, fmt.Errorf("sendNotification: %w", err))
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessAwaitIdle arms a one-shot idle watcher on a live interactive
// session. For the default reply sink the Promise resolves when the watcher
// FIRES (potentially minutes later — callers should not await it inline in a
// UI handler unless that is the point); for notify/board sinks it resolves
// immediately with status "armed".
//
//	harness.awaitIdle({taskId: "...", thresholdMs?: N, sink?: "reply"|"notify"|"board", topic?: "...",
//	                   signal?: "quiet"|"lifecycle"|"program"|"any"})
//	  -> Promise<{status, lastOutputAt, watcherId, firedBy, lifecycle, programState, programKind, firedDetail}>
//
// firedDetail is cli.AwaitIdleFiredDetail ("program done", "" for the quiet
// leg), so the page never respells it.
func harnessAwaitIdle(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("awaitIdle: missing options arg"))
				return
			}
			opts := args[0]
			taskID := opts.Get("taskId").String()
			thresholdMs := uint32(0)
			if v := opts.Get("thresholdMs"); v.Type() == js.TypeNumber {
				thresholdMs = uint32(v.Int())
			}
			sink := protocol.AwaitSink_Reply
			topic := ""
			switch s := opts.Get("sink"); {
			case s.Type() == js.TypeString && s.String() == "notify":
				sink = protocol.AwaitSink_Notify
			case s.Type() == js.TypeString && s.String() == "board":
				sink = protocol.AwaitSink_Board
				if t := opts.Get("topic"); t.Type() == js.TypeString {
					topic = t.String()
				}
			}
			word := ""
			if s := opts.Get("signal"); s.Type() == js.TypeString {
				word = s.String()
			}
			signal, err := protocol.ParseAwaitIdleSignal(word)
			if err != nil {
				rejectErr(reject, fmt.Errorf("awaitIdle: %w", err))
				return
			}
			// rootCtx, not a round-trip timeout: the reply sink's response is
			// deferred until the session actually goes idle.
			resp, err := c.AwaitIdle(rootCtx, taskID, thresholdMs, sink, topic, signal)
			if err != nil {
				rejectErr(reject, fmt.Errorf("awaitIdle: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"status":       cli.AwaitIdleStatusString(resp.Status),
				"lastOutputAt": float64(resp.LastOutputAt),
				"watcherId":    float64(resp.WatcherId),
				"firedBy":      protocol.AwaitIdleSignalString(resp.FiredBy),
				"lifecycle":    protocol.LifecycleWord(resp.Lifecycle),
				"programState": protocol.ProgramWord(resp.ProgramState),
				"programKind":  protocol.ProgramKindWord(resp.ProgramKind),
				"firedDetail":  protocol.AwaitIdleFiredDetail(resp.FiredBy, resp.Lifecycle, resp.ProgramState, resp.ProgramKind),
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessProgressClear empties another task's progress line (cancel + scope
// on the server).
//
//	harness.progressClear(taskId) -> Promise<{status, progressAt}>
func harnessProgressClear(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("progressClear: missing task id"))
				return
			}
			resp, err := c.ProgressClear(rootCtx, args[0].String())
			if err != nil {
				rejectErr(reject, fmt.Errorf("progressClear: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"status":     cli.ProgressSetStatusString(resp.Status),
				"progressAt": strconv.FormatUint(resp.ProgressAt, 10),
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessAwaitProgress arms a one-shot watcher on a task's next progress
// write. since is a progress_at baseline (0 = the next write). The reply
// sink's Promise resolves when it fires; notify/board resolve with "armed".
//
//	harness.awaitProgress({taskId, since?, sink?: "reply"|"notify"|"board", topic?})
//	  -> Promise<{status, progress, progressAt, watcherId}>
func harnessAwaitProgress(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("awaitProgress: missing options arg"))
				return
			}
			opts := args[0]
			// A decimal string is the exact form (a nanosecond stamp does not
			// fit a JS number); a number is accepted for a hand-typed baseline.
			since := uint64(0)
			switch v := opts.Get("since"); v.Type() {
			case js.TypeString:
				if n, perr := strconv.ParseUint(v.String(), 10, 64); perr == nil {
					since = n
				}
			case js.TypeNumber:
				since = uint64(v.Float())
			}
			sink := protocol.AwaitSink_Reply
			topic := ""
			switch s := opts.Get("sink"); {
			case s.Type() == js.TypeString && s.String() == "notify":
				sink = protocol.AwaitSink_Notify
			case s.Type() == js.TypeString && s.String() == "board":
				sink = protocol.AwaitSink_Board
				if t := opts.Get("topic"); t.Type() == js.TypeString {
					topic = t.String()
				}
			}
			resp, err := c.AwaitProgress(rootCtx, opts.Get("taskId").String(), since, sink, topic)
			if err != nil {
				rejectErr(reject, fmt.Errorf("awaitProgress: %w", err))
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"status":     cli.AwaitProgressStatusString(resp.Status),
				"progress":   string(resp.Progress),
				"progressAt": float64(resp.ProgressAt),
				"watcherId":  float64(resp.WatcherId),
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessWatchNotifications starts a notification-watch goroutine. Events are
// pushed via window.harness_onNotifyEvent(jsonString) — one raw JSON object per
// event. The Promise resolves once the goroutine is running; the goroutine runs
// until rootCtx is cancelled or cli.WatchNotifications returns an error.
//
//	harness.watchNotifications() -> Promise<void>
func harnessWatchNotifications(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			// Wait for the live handle: on reconnect this starter is
			// re-invoked before the new client is installed (see waitForClient).
			c, err := waitForClient(rootCtx)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			pipe := &notifyPipe{}
			go func() {
				if err := c.WatchNotifications(rootCtx, pipe); err != nil {
					slog.Error("watchNotifications ended", "err", err)
				}
			}()
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// notifyPipe accumulates bytes from cli.WatchNotifications, splits on '\n',
// and forwards each complete line (already a JSON object) to
// window.harness_onNotifyEvent. Mirrors watchPipe but does NOT re-wrap the
// line — the JS side receives the raw JSON string and calls JSON.parse itself.
type notifyPipe struct {
	carry []byte
}

func (n *notifyPipe) Write(p []byte) (int, error) {
	n.carry = append(n.carry, p...)
	for {
		idx := -1
		for i, b := range n.carry {
			if b == '\n' {
				idx = i
				break
			}
		}
		if idx == -1 {
			break
		}
		line := string(n.carry[:idx])
		n.carry = n.carry[idx+1:]
		js.Global().Call("harness_onNotifyEvent", line)
	}
	return len(p), nil
}

// rejectFileErr is the file-ops sibling of rejectErr: in addition to the
// Error.message, it stamps a `code` property on the rejection so the JS
// side can branch on the underlying FileTransferStatus without having
// to string-match the error message. Recognised codes:
//
//	already_exists  – push destination present, retry with force=true
//	not_found       – source missing on the runner side
//	path_invalid    – worktree-escape attempt or empty path
//	not_a_directory – delete/dir-delete called on a wrong kind of path
//	is_directory    – delete/pull/push named a directory
//	not_empty       – dir_delete without recursive on a non-empty dir
//	unsupported_file_type – pull/push named a FIFO, socket or device
//
// All other ack codes (io_error / canceled / internal / etc.) reject
// with code="error" so the JS catch can fall through to a generic
// failure path. Non-FileAckError errors also use code="error".
func rejectFileErr(reject js.Value, err error) {
	code := "error"
	var fe *cli.FileAckError
	if errors.As(err, &fe) {
		switch fe.Status {
		case protocol.FileTransferStatus_AlreadyExists:
			code = "already_exists"
		case protocol.FileTransferStatus_NotFound:
			code = "not_found"
		case protocol.FileTransferStatus_PathInvalid:
			code = "path_invalid"
		case protocol.FileTransferStatus_NotADirectory:
			code = "not_a_directory"
		case protocol.FileTransferStatus_IsDirectory:
			code = "is_directory"
		case protocol.FileTransferStatus_NotEmpty:
			code = "not_empty"
		case protocol.FileTransferStatus_UnsupportedFileType:
			code = "unsupported_file_type"
		}
	}
	errObj := js.Global().Get("Error").New(err.Error())
	errObj.Set("code", code)
	reject.Invoke(errObj)
}

// rejectFileEditErr adds the two edit-specific codes on top of
// rejectFileErr's set, so the JS side can tell "too big to open" and "not
// text" apart from a runner-side file failure without string-matching.
//
//	too_large – over cli.FileEditMaxBytes; offer Pull instead
//	not_text  – invalid UTF-8 or NUL-containing; offer Preview instead
func rejectFileEditErr(reject js.Value, err error) {
	code := ""
	switch {
	case errors.Is(err, cli.ErrFileEditTooLarge):
		code = "too_large"
	case errors.Is(err, cli.ErrFileEditNotText):
		code = "not_text"
	}
	if code == "" {
		rejectFileErr(reject, err)
		return
	}
	errObj := js.Global().Get("Error").New(err.Error())
	errObj.Set("code", code)
	reject.Invoke(errObj)
}

// harnessFileLs lists entries directly under taskID's worktree at
// relPath. Returns the same shape harness.snapshot() runners use for
// roots: a plain JS array of {name, size, mode, isDir}.
//
//	harness.fileLs(taskID, relPath) -> Promise<Array<{name, size, mode, isDir}>>
func harnessFileLs(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 2 {
				rejectErr(reject, errors.New("fileLs: missing taskID / relPath args"))
				return
			}
			taskID := args[0].String()
			rel := args[1].String()
			entries, err := c.ListFiles(rootCtx, taskID, rel, protocol.DataPlaneRoute_Splice)
			if err != nil {
				rejectFileErr(reject, err)
				return
			}
			out := make([]any, 0, len(entries))
			for _, e := range entries {
				out = append(out, map[string]any{
					"name":  e.Name,
					"size":  float64(e.Size), // js Number; fine for files <2^53
					"mode":  float64(e.Mode),
					"isDir": e.IsDir,
				})
			}
			resolve.Invoke(js.ValueOf(out))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessFileDelete removes a path from taskID's worktree. recursive=true
// switches to the dir_delete direction (empty-dir or rm-rf depending on
// force). For files leave recursive=false; force is ignored on the
// single-file delete path.
//
//	harness.fileDelete(taskID, relPath, recursive, force) -> Promise<void>
func harnessFileDelete(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 2 {
				rejectErr(reject, errors.New("fileDelete: missing taskID / relPath args"))
				return
			}
			taskID := args[0].String()
			rel := args[1].String()
			recursive := len(args) >= 3 && args[2].Truthy()
			force := len(args) >= 4 && args[3].Truthy()
			if recursive {
				err = c.FileDeleteDir(rootCtx, taskID, rel, force, protocol.DataPlaneRoute_Splice)
			} else {
				err = c.FileDelete(rootCtx, taskID, rel, protocol.DataPlaneRoute_Splice)
			}
			if err != nil {
				rejectFileErr(reject, err)
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessFileMkdir creates a directory at rel inside taskID's worktree.
// parents=false is strict mkdir (missing parent rejects with
// code="not_found", existing dir with code="already_exists");
// parents=true is mkdir -p (parents created, existing dir resolves).
//
//	harness.fileMkdir(taskID, rel, parents) -> Promise<void>
func harnessFileMkdir(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		if len(args) < 3 {
			rejectErr(reject, errors.New("fileMkdir: missing taskID / rel / parents args"))
			return nil
		}
		taskID := args[0].String()
		rel := args[1].String()
		parents := args[2].Truthy()
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if err := c.FileMkdir(rootCtx, taskID, rel, parents, protocol.DataPlaneRoute_Splice); err != nil {
				rejectFileErr(reject, err)
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessFilePushBytes uploads data (a Uint8Array of file contents)
// into taskID's worktree at remoteRel. force=true overwrites; false
// rejects with code="already_exists" if the destination is present.
// parents=true creates missing parent directories (mkdir -p semantics);
// false rejects with code="not_found" if the parent is missing, letting
// the JS layer drive a confirm() prompt before retrying either case.
//
//	harness.filePushBytes(taskID, remoteRel, data, force, parents[, onProgress]) -> Promise<void>
//	onProgress(transferred, total) is called ~10/s with byte counts.
//
// jsProgress adapts an optional JS progress callback at args[idx] into a
// cli.ProgressFunc forwarding (transferred, total) as JS numbers (total 0 =
// unknown). Returns nil when no function is supplied, so the transfer runs
// without reporting. cli throttles these to ~10/s, so forwarding straight into
// JS is safe for the single event loop.
func jsProgress(args []js.Value, idx int) cli.ProgressFunc {
	if len(args) <= idx || args[idx].Type() != js.TypeFunction {
		return nil
	}
	cb := args[idx]
	return func(transferred, total uint64) {
		cb.Invoke(float64(transferred), float64(total))
	}
}

func harnessFilePushBytes(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		// Copy bytes out of the Uint8Array on the JS heap into a Go
		// []byte while we're still on the main thread; the goroutine
		// below cannot reach JS values directly.
		if len(args) < 5 {
			rejectErr(reject, errors.New("filePushBytes: missing taskID / remoteRel / data / force / parents args"))
			return nil
		}
		taskID := args[0].String()
		remoteRel := args[1].String()
		dataJS := args[2]
		force := args[3].Truthy()
		parents := args[4].Truthy()
		length := dataJS.Length()
		data := make([]byte, length)
		js.CopyBytesToGo(data, dataJS)
		onProgress := jsProgress(args, 5)
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if err := c.FilePushBytes(rootCtx, taskID, data, remoteRel, cli.FilePushOpts{Force: force, MkdirParents: parents}, onProgress); err != nil {
				rejectFileErr(reject, err)
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessFilePullBytes fetches remoteRel from taskID's worktree and
// resolves with a Uint8Array of the file contents. The JS layer wraps
// the bytes in a Blob and triggers a download to save them.
//
//	harness.filePullBytes(taskID, remoteRel[, onProgress]) -> Promise<Uint8Array>
//	onProgress(transferred, total) is called ~10/s; total is the file size.
func harnessFilePullBytes(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 2 {
				rejectErr(reject, errors.New("filePullBytes: missing taskID / remoteRel args"))
				return
			}
			taskID := args[0].String()
			remoteRel := args[1].String()
			data, err := c.FilePullBytes(rootCtx, taskID, remoteRel, protocol.DataPlaneRoute_Splice, jsProgress(args, 2))
			if err != nil {
				rejectFileErr(reject, err)
				return
			}
			out := js.Global().Get("Uint8Array").New(len(data))
			js.CopyBytesToJS(out, data)
			resolve.Invoke(out)
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessPreviewPinOpen registers the reach a pinned preview was granted and
// holds it for the preview's life, resolving with the forward id.
//
// The registration is the point: a fetch-scoped one lived tens of milliseconds
// against a registry with no history, so an operator could never see what a
// previewed page was reaching. This row stays up while the preview does, and
// killing it from any surface revokes the reach.
//
//	harness.previewPinOpen(key, taskIDHex, host, port, onHost?) -> Promise<number>
//
// onHost: the runner connects from its host (forward_local_host), not from
// where the task's agent runs (forward_local).
func harnessPreviewPinOpen(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 4 {
				rejectErr(reject, errors.New("previewPinOpen: want (key, taskIDHex, host, port)"))
				return
			}
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			fid, err := cli.OpenPreviewPin(rootCtx, c, args[0].String(), args[1].String(), args[2].String(), args[3].Int(), len(args) > 4 && args[4].Truthy())
			if err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.ValueOf(fid))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessPreviewPinFetch sends one request over a connection opened under the
// pin. The connection is not separately registered — the pin already stands for
// it, for longer and more visibly than a per-request row.
//
//	harness.previewPinFetch(key, {method, path, headers, body})
//	  -> Promise<{status, statusText, headers, body, truncated}>
func harnessPreviewPinFetch(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 2 || args[1].Type() != js.TypeObject {
				rejectErr(reject, errors.New("previewPinFetch: want (key, {method, path, headers, body})"))
				return
			}
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			res, err := cli.PreviewPinFetch(rootCtx, c, args[0].String(), httpSpecFromJS(args[1]))
			if err != nil {
				rejectErr(reject, err)
				return
			}
			body := js.Global().Get("Uint8Array").New(len(res.Body))
			js.CopyBytesToJS(body, res.Body)
			headers := js.Global().Get("Array").New(len(res.Headers))
			for i, h := range res.Headers {
				pair := js.Global().Get("Array").New(2)
				pair.SetIndex(0, h[0])
				pair.SetIndex(1, h[1])
				headers.SetIndex(i, pair)
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"status":     res.Status,
				"statusText": res.StatusText,
				"headers":    headers,
				"body":       body,
				"truncated":  res.Truncated,
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harness.previewPinClose(key) -> Promise<void>
func harnessPreviewPinClose(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			if len(args) < 1 {
				rejectErr(reject, errors.New("previewPinClose: missing key"))
				return
			}
			cli.ClosePreviewPin(args[0].String())
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessFilePullBytesRange fetches one byte range of a file and resolves with
// the slice plus the size of the whole file.
//
// total is the reason this is not just filePullBytes with two more arguments:
// a caller rendering a head has to know whether it truncated, and asking
// separately with fileLs races the pull.
//
//	harness.filePullBytesRange(taskID, remoteRel, offset, length[, onProgress])
//	  -> Promise<{bytes: Uint8Array, total: number}>
//	length 0 = to end of file.
func harnessFilePullBytesRange(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 4 {
				rejectErr(reject, errors.New("filePullBytesRange: want (taskID, remoteRel, offset, length[, onProgress])"))
				return
			}
			rng := cli.FileTransferRange{
				Offset: uint64(args[2].Int()),
				Length: uint64(args[3].Int()),
			}
			data, total, err := c.FilePullBytesRange(rootCtx, args[0].String(), args[1].String(), rng, protocol.DataPlaneRoute_Splice, jsProgress(args, 4))
			if err != nil {
				rejectFileErr(reject, err)
				return
			}
			out := js.Global().Get("Uint8Array").New(len(data))
			js.CopyBytesToJS(out, data)
			resolve.Invoke(js.ValueOf(map[string]any{"bytes": out, "total": total}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessFilePullDirBytes fetches the directory at remoteRel from taskID's
// worktree and resolves with a Uint8Array holding a tar archive of the
// tree. The JS layer wraps it in a Blob and triggers a "<name>.tar"
// download (the runner streams tar regardless of host OS; the user
// extracts locally — Windows 11 / `tar -xf` handle it).
//
//	harness.filePullDirBytes(taskID, remoteRel[, onProgress]) -> Promise<Uint8Array>
//	onProgress(transferred, 0) is called ~10/s; total is 0 (tar size unknown).
func harnessFilePullDirBytes(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 2 {
				rejectErr(reject, errors.New("filePullDirBytes: missing taskID / remoteRel args"))
				return
			}
			taskID := args[0].String()
			remoteRel := args[1].String()
			data, err := c.FilePullDirBytes(rootCtx, taskID, remoteRel, protocol.DataPlaneRoute_Splice, jsProgress(args, 2))
			if err != nil {
				rejectFileErr(reject, err)
				return
			}
			out := js.Global().Get("Uint8Array").New(len(data))
			js.CopyBytesToJS(out, data)
			resolve.Invoke(out)
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessFileEditLoad pulls remoteRel from taskID's worktree and resolves
// with its editable form: the text an editor widget shows, the exact bytes
// pulled (the caller hands them back on commit as the conflict baseline),
// and the BOM / CRLF flags needed to reassemble the file.
//
//	harness.fileEditLoad(taskID, remoteRel[, onProgress])
//	    -> Promise<{text, orig: Uint8Array, crlf, bom}>
//
// Rejects with code "too_large" / "not_text" for files an editor should not
// open; runner-side failures keep the codes rejectFileErr already assigns.
func harnessFileEditLoad(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		if len(args) < 2 {
			rejectErr(reject, errors.New("fileEditLoad: missing taskID / remoteRel args"))
			return nil
		}
		taskID := args[0].String()
		remoteRel := args[1].String()
		onProgress := jsProgress(args, 2)
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			doc, err := c.FileEditLoad(rootCtx, taskID, remoteRel, protocol.DataPlaneRoute_Splice, onProgress)
			if err != nil {
				rejectFileEditErr(reject, err)
				return
			}
			orig := js.Global().Get("Uint8Array").New(len(doc.Orig))
			js.CopyBytesToJS(orig, doc.Orig)
			resolve.Invoke(map[string]any{
				"text": doc.Text,
				"orig": orig,
				"crlf": doc.CRLF,
				"bom":  doc.BOM,
			})
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessFileEditCommit writes text back to remoteRel. orig is what
// fileEditLoad returned; the commit re-reads the runner-side file and
// refuses to overwrite one that moved since, unless force is set.
//
//	harness.fileEditCommit(taskID, remoteRel, orig, text, crlf, bom, force)
//	    -> Promise<{status: "pushed" | "unchanged" | "conflict"}>
func harnessFileEditCommit(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		// Read every JS value here, on the main thread: args is invalid once
		// this callback returns, and the goroutine below outlives it.
		if len(args) < 7 {
			rejectErr(reject, errors.New("fileEditCommit: missing taskID / remoteRel / orig / text / crlf / bom / force args"))
			return nil
		}
		taskID := args[0].String()
		remoteRel := args[1].String()
		origJS := args[2]
		orig := make([]byte, origJS.Length())
		js.CopyBytesToGo(orig, origJS)
		text := args[3].String()
		doc := cli.FileEditDoc{Rel: remoteRel, Orig: orig, CRLF: args[4].Truthy(), BOM: args[5].Truthy()}
		force := args[6].Truthy()
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			st, err := c.FileEditCommit(rootCtx, taskID, doc, text, force, protocol.DataPlaneRoute_Splice)
			if err != nil {
				rejectFileEditErr(reject, err)
				return
			}
			resolve.Invoke(map[string]any{"status": st.String()})
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessFileEditEncode applies the BOM / CRLF rules to text without
// touching the network, so the save-as path can hand bytes to filePushBytes
// (and its already_exists / not_found prompts) without reimplementing those
// rules in JavaScript. Synchronous: there is nothing to await.
//
//	harness.fileEditEncode(text, crlf, bom) -> Uint8Array
func harnessFileEditEncode(this js.Value, args []js.Value) any {
	if len(args) < 3 {
		return js.Global().Get("Uint8Array").New(0)
	}
	doc := cli.FileEditDoc{CRLF: args[1].Truthy(), BOM: args[2].Truthy()}
	data := doc.Encode(args[0].String())
	out := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(out, data)
	return out
}

// gitKindFromJS maps the page's kind string onto the protocol enum. An
// unknown string is an explicit error rather than a silent zero value, which
// would quietly turn a typo into a log query.
//
// The strings are the declaration's own Sub values -- the page gets them from
// the parsed action and hands them back across the JS boundary -- so they are
// named, not spelled: renaming one in the table breaks this build instead of
// silently reaching the error below.
func gitKindFromJS(s string) (protocol.GitQueryKind, error) {
	switch s {
	case verb.SubLog:
		return protocol.GitQueryKind_Log, nil
	case verb.SubDiff:
		return protocol.GitQueryKind_Diff, nil
	case verb.SubShow:
		return protocol.GitQueryKind_Show, nil
	case verb.SubStatus:
		return protocol.GitQueryKind_Status, nil
	case verb.SubSubrepos:
		return protocol.GitQueryKind_Subrepos, nil
	case verb.SubFile:
		return protocol.GitQueryKind_File, nil
	}
	return 0, fmt.Errorf("gitQuery: unknown kind %q", s)
}

func gitTargetFromJS(s string) (protocol.GitDiffTarget, error) {
	switch s {
	case "", "worktree":
		return protocol.GitDiffTarget_Worktree, nil
	case "index":
		return protocol.GitDiffTarget_Index, nil
	case "rev":
		return protocol.GitDiffTarget_Rev, nil
	}
	return 0, fmt.Errorf("gitQuery: unknown target %q", s)
}

// optString reads a string property from an options object, tolerating an
// absent or non-object options argument.
func optString(opts js.Value, key string) string {
	if opts.Type() != js.TypeObject {
		return ""
	}
	v := opts.Get(key)
	if v.Type() != js.TypeString {
		return ""
	}
	return v.String()
}

func optBool(opts js.Value, key string) bool {
	if opts.Type() != js.TypeObject {
		return false
	}
	return opts.Get(key).Truthy()
}

func optUint32(opts js.Value, key string) uint32 {
	if opts.Type() != js.TypeObject {
		return 0
	}
	v := opts.Get(key)
	if v.Type() != js.TypeNumber {
		return 0
	}
	n := v.Float()
	if n < 0 {
		return 0
	}
	return uint32(n)
}

// harnessGitQuery runs one read-only git query against a task's worktree.
//
//	harness.gitQuery(taskID, kind, {target, baseRev, targetRev, path, subrepo,
//	                                submodule, maxCommits, maxBytes})
//
// kind is "log" | "diff" | "show" | "status" | "subrepos" | "file"; target is
// "worktree" | "index" | "rev". subrepo re-roots the whole query into a nested
// repository; path only filters within whichever repository that is. A non-ok runner status RESOLVES rather than rejecting — it is git's
// answer, not a transport failure — with status and stderr set, so the page can
// render git's own words where the diff would have gone.
func harnessGitQuery(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 2 {
				rejectErr(reject, errors.New("gitQuery: missing taskID / kind args"))
				return
			}
			taskID := args[0].String()
			kind, err := gitKindFromJS(args[1].String())
			if err != nil {
				rejectErr(reject, err)
				return
			}
			var opts js.Value
			if len(args) > 2 {
				opts = args[2]
			} else {
				opts = js.Undefined()
			}
			target, err := gitTargetFromJS(optString(opts, "target"))
			if err != nil {
				rejectErr(reject, err)
				return
			}
			res, err := c.GitQuery(rootCtx, taskID, cli.GitQuery{
				Kind:          kind,
				Target:        target,
				BaseRev:       optString(opts, "baseRev"),
				TargetRev:     optString(opts, "targetRev"),
				Path:          optString(opts, "path"),
				Subrepo:       optString(opts, "subrepo"),
				SubmoduleDiff: optBool(opts, "submodule"),
				MaxCommits:    optUint32(opts, "maxCommits"),
				MaxBytes:      optUint32(opts, "maxBytes"),
			})
			if err != nil {
				rejectErr(reject, err)
				return
			}
			commits := make([]any, 0, len(res.Commits))
			for _, cm := range res.Commits {
				commits = append(commits, map[string]any{
					"sha":     cm.SHA,
					"short":   cm.Short(),
					"author":  cm.Author,
					"when":    float64(cm.When.Unix()),
					"subject": cm.Subject,
				})
			}
			entries := make([]any, 0, len(res.Entries))
			for _, e := range res.Entries {
				entries = append(entries, map[string]any{"xy": e.XY, "path": e.Path})
			}
			subrepos := make([]any, 0, len(res.Subrepos))
			for _, sr := range res.Subrepos {
				subrepos = append(subrepos, sr)
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"status":    res.Status.String(),
				"ok":        res.Status == protocol.GitRunStatus_Ok,
				"stderr":    res.Stderr,
				"kind":      args[1].String(),
				"text":      res.Text,
				"truncated": res.Truncated,
				"commits":   commits,
				"entries":   entries,
				"subrepos":  subrepos,
				"note":      res.Note, // cli.otherRunnerNote, or ""
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// --- exec ------------------------------------------------------------------

// jsChunkWriter hands each write to a JS callback as a Uint8Array, the way the
// preview pump delivers pane output.
//
// Bytes, not a string: command output is whatever the child wrote, and routing
// it through Go's string conversion would mangle anything that is not valid
// UTF-8. The page decodes with TextDecoder, which it already does for previews.
// A missing or non-function callback is a no-op that still DRAINS — an
// undrained side backpressures the stream and stalls the child mid-output.
type jsChunkWriter struct{ fn js.Value }

func (w jsChunkWriter) Write(p []byte) (int, error) {
	if w.fn.Type() != js.TypeFunction || len(p) == 0 {
		return len(p), nil
	}
	arr := js.Global().Get("Uint8Array").New(len(p))
	js.CopyBytesToJS(arr, p)
	w.fn.Invoke(arr)
	return len(p), nil
}

// harnessExecRun runs one command in a task's worktree and streams its output.
//
//	harness.execRun(taskIDHex, argv, {onStdout, onStderr, shell}) -> Promise<{kind, exitCode, detail, exited}>
//
// The two callbacks are SEPARATE on purpose: keeping stdout and stderr apart is
// the property this verb exists to provide, and a bridge that merged them would
// throw it away one hop before the page.
//
// A command that ran and failed RESOLVES rather than rejecting — a non-zero
// exit is the command's answer, not a transport failure, the same distinction
// gitQuery draws for a non-ok git status. Only a refusal (no such task, no
// worktree, denied) rejects.
func harnessExecRun(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 2 {
				rejectErr(reject, errors.New("execRun: missing taskID / argv args"))
				return
			}
			taskID := args[0].String()
			argvJS := args[1]
			opts := js.Undefined()
			if len(args) > 2 {
				opts = args[2]
			}
			// opts.action names a server-defined action (grant conditions
			// spec C8); argv is then empty and opts.valueSpecs are the raw
			// --value NAME=VALUE words, parsed here so the parse stays in Go.
			action := ""
			if opts.Type() == js.TypeObject && opts.Get("action").Type() == js.TypeString {
				action = opts.Get("action").String()
			}
			if argvJS.Type() != js.TypeObject || (argvJS.Length() == 0 && action == "") {
				rejectErr(reject, errors.New("execRun: argv must be a non-empty array"))
				return
			}
			argv := make([]string, 0, argvJS.Length())
			for i := 0; i < argvJS.Length(); i++ {
				argv = append(argv, argvJS.Index(i).String())
			}
			var actionInv *protocol.ActionInvocation
			if action != "" {
				values, err := verb.ParseActionValues(jsStringArray(opts.Get("valueSpecs")))
				if err != nil {
					rejectErr(reject, err)
					return
				}
				inv, err := c.ActionInvocationFor(rootCtx, action, values)
				if err != nil {
					rejectErr(reject, err)
					return
				}
				actionInv = &inv
			}
			var onOut, onErr js.Value
			shellLine, sshdParent, host := false, false, false
			if opts.Type() == js.TypeObject {
				onOut = opts.Get("onStdout")
				onErr = opts.Get("onStderr")
				shellLine = optBool(opts, "shell")
				sshdParent = optBool(opts, "sshdParent")
				host = optBool(opts, "host")
			}
			res, err := c.ExecRun(rootCtx, taskID, argv, cli.ExecRunOpts{
				// One line for the RUNNER's shell, chosen from its own platform.
				ShellLine: shellLine,
				// A parent process named sshd, for a client that checks its own
				// ancestry by process name. Windows only; the runner refuses
				// elsewhere rather than reporting a success it did not deliver.
				SshdParent: sshdParent,
				// The runner's host (exec_host) instead of where the task's
				// agent runs (exec_run).
				Host:   host,
				Stdout: jsChunkWriter{fn: onOut},
				Stderr: jsChunkWriter{fn: onErr},
				Action: actionInv,
			})
			if err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.ValueOf(map[string]any{
				"kind":     res.Kind.String(),
				"exited":   res.Kind == protocol.ExecEventKind_Exited,
				"exitCode": int(res.ExitCode),
				"detail":   res.Detail,
			}))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessExecArgvText renders a command line the way every other surface does.
//
//	harness.execArgvText(argv) -> string
//
// Synchronous, and exported rather than mirrored: the rule that an argument
// containing a space is quoted so it cannot read as two arguments has one
// implementation (cli.ExecArgvString), and a join in JS would drift from it
// silently. Same reason scopeSpec crossed this bridge instead of being
// rewritten in the page.
func harnessExecArgvText(this js.Value, args []js.Value) any {
	if len(args) < 1 || args[0].Type() != js.TypeObject {
		return ""
	}
	argv := make([]string, 0, args[0].Length())
	for i := 0; i < args[0].Length(); i++ {
		argv = append(argv, args[0].Index(i).String())
	}
	return cli.ExecArgvString(argv)
}

// harnessExecRunList lists the running execs this caller may see.
//
//	harness.execRunList(taskFilterHex?) -> Promise<[{execId, taskId, startedUnixMs, argv, argvText, origin, originCid, traffic}]>
//
// traffic is cli.ExecRunTrafficLine, the exact second line `exec ls` prints.
//
// argvText comes from cli.ExecArgvString rather than a join in JS: the quoting
// rule that keeps a two-word argument from reading as two arguments has one
// implementation, and a mirror in the page could not fail loudly when it grows.
func harnessExecRunList(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			filter := ""
			if len(args) > 0 && args[0].Truthy() {
				filter = args[0].String()
			}
			execs, err := c.ExecRunListWith(rootCtx, filter)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			rows := make([]any, 0, len(execs))
			for i := range execs {
				e := &execs[i]
				argv := cli.ExecArgvStrings(e.Argv)
				jsArgv := make([]any, 0, len(argv))
				for _, a := range argv {
					jsArgv = append(jsArgv, a)
				}
				rows = append(rows, map[string]any{
					"execId":        float64(e.ExecId),
					"taskId":        hex.EncodeToString(e.TaskId.Id[:]),
					"startedUnixMs": float64(e.StartedUnixMs),
					"argv":          jsArgv,
					"argvText":      cli.ExecArgvString(argv),
					"origin":        e.Origin.Label(),
					"originCid":     string(e.OriginCid),
					"traffic":       cli.ExecRunTrafficLine(e),
					// "action=<name>@r<rev>", "" for a raw argv (cli.ExecRunActionLabel).
					"actionLabel": cli.ExecRunActionLabel(e),
				})
			}
			resolve.Invoke(js.ValueOf(rows))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessExecRunKill stops one running exec by id.
//
//	harness.execRunKill(execId) -> Promise<execId>
//
// The registry is shared, so this reaches an exec another client started —
// exactly as the forwards list does.
func harnessExecRunKill(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("execRunKill: missing execId arg"))
				return
			}
			id := uint64(args[0].Float())
			if err := c.ExecRunKillWith(rootCtx, id); err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(float64(id))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessAwaitIdleList lists the armed await-idle watchers this caller may see.
//
//	harness.awaitIdleList(taskFilterHex?) -> Promise<[{watcherId, taskId, sink, topic, thresholdMs, armedUnixMs, by, origin, originCid}]>
func harnessAwaitIdleList(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			filter := ""
			if len(args) > 0 && args[0].Truthy() {
				filter = args[0].String()
			}
			ws, err := c.AwaitIdleListWith(rootCtx, filter)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			rows := make([]any, 0, len(ws))
			for i := range ws {
				w := &ws[i]
				rows = append(rows, map[string]any{
					"watcherId":   float64(w.WatcherId),
					"taskId":      hex.EncodeToString(w.TaskId.Id[:]),
					"sink":        cli.AwaitIdleSinkString(w.Sink),
					"topic":       string(w.Topic),
					"thresholdMs": float64(w.ThresholdMs),
					"armedUnixMs": float64(w.ArmedUnixMs),
					"by":          cli.AwaitIdleWatcherBy(w),
					"origin":      w.Origin.Label(),
					"originCid":   string(w.OriginCid),
					"condition":   cli.AwaitConditionString(w.Condition),
					"signal":      protocol.AwaitIdleSignalString(w.Signal),
					"waitsFor":    cli.AwaitWatcherWaitsFor(w),
				})
			}
			resolve.Invoke(js.ValueOf(rows))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessAwaitIdleKill disarms one watcher by id.
//
//	harness.awaitIdleKill(watcherId) -> Promise<watcherId>
func harnessAwaitIdleKill(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve := promiseArgs[0]
		reject := promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("awaitIdleKill: missing watcherId arg"))
				return
			}
			id := uint64(args[0].Float())
			if err := c.AwaitIdleKillWith(rootCtx, id); err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(float64(id))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// --- event-stream chat -----------------------------------------------------
//
// The WebUI's driving surface for TaskKind_Stream. Reading is a pump into JS
// hooks (cli/streamchat_wasm.go); WRITING goes through cli's message builders
// so the browser never assembles an adapter-protocol line itself — the same
// rule the CLI and the TUI follow, and the reason all three cannot drift.

// harnessStreamStart cowrite-attaches a stream task and starts the pump.
//
//	await harness.streamStart(taskIDHex, {noScrollback?})
func harnessStreamStart(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve, reject := promiseArgs[0], promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 1 {
				rejectErr(reject, errors.New("streamStart: missing taskIDHex arg"))
				return
			}
			taskID := args[0].String()
			// opts.noScrollback is the command line's --no-scrollback.
			noScrollback := len(args) >= 2 && args[1].Type() == js.TypeObject && args[1].Get("noScrollback").Truthy()
			if err := c.StartStreamChat(rootCtx, taskID, cli.ReplayFor(lowBandwidth.Load() || noScrollback, 0)); err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(taskID)
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessStreamPaneStart is harnessStreamStart for a grid cell: keyed (the
// cell's paneKey, "grid:<taskId>"), reporting to the harness_streamPane* hooks,
// with the ring replay capped like a PTY cell's. The write verbs below route by
// task id, so a cell writes through them unchanged.
//
//	await harness.streamPaneStart(paneKey, taskIDHex)
func harnessStreamPaneStart(this js.Value, args []js.Value) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve, reject := promiseArgs[0], promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if len(args) < 2 {
				rejectErr(reject, errors.New("streamPaneStart: want (paneKey, taskIDHex)"))
				return
			}
			if err := c.StartStreamPane(rootCtx, args[0].String(), args[1].String(), cli.ReplayFor(lowBandwidth.Load(), cli.GridPaneReplayLimit)); err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// harnessStreamPaneStop closes a grid cell's attach. Synchronous and
// idempotent, like harnessStreamStop.
//
//	harness.streamPaneStop(paneKey)
func harnessStreamPaneStop(this js.Value, args []js.Value) any {
	if len(args) > 0 {
		cli.StopStreamSlot(args[0].String())
	}
	return js.Undefined()
}

// harnessStreamStop closes the chat attach. Synchronous and idempotent, like
// harnessPreviewStop — a teardown that returns a promise invites a close that
// has not finished when the next open starts.
//
//	harness.streamStop()
func harnessStreamStop(this js.Value, args []js.Value) any {
	cli.StopStreamChat()
	return js.Undefined()
}

// streamWrite is the shared body of the four write verbs: build the message in
// cli, hand it to the held attach, and settle the promise.
func streamWrite(args []js.Value, build func(args []js.Value) (string, streamagent.Msg, error)) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve, reject := promiseArgs[0], promiseArgs[1]
		go func() {
			taskID, msg, err := build(args)
			if err != nil {
				rejectErr(reject, err)
				return
			}
			if err := cli.SendStreamChat(taskID, msg); err != nil {
				rejectErr(reject, err)
				return
			}
			resolve.Invoke(js.Undefined())
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// await harness.streamTurn(taskIDHex, text)
func harnessStreamTurn(this js.Value, args []js.Value) any {
	return streamWrite(args, func(a []js.Value) (string, streamagent.Msg, error) {
		if len(a) < 2 {
			return "", streamagent.Msg{}, errors.New("streamTurn: want (taskIDHex, text)")
		}
		return a[0].String(), streamagent.Msg{
			Kind: streamagent.KindUser,
			User: &streamagent.UserTurn{Text: a[1].String()},
		}, nil
	})
}

// harnessStreamApprove answers a pending request.
//
// suggestion is -1 for "no suggestion"; JS passes a number, and a missing or
// negative one means the operator answered only this call. The deny message
// reaches the AGENT verbatim as a failed tool result.
//
//	await harness.streamApprove(taskIDHex, requestID, "allow"|"deny", message, suggestionIndex)
func harnessStreamApprove(this js.Value, args []js.Value) any {
	return streamWrite(args, func(a []js.Value) (string, streamagent.Msg, error) {
		if len(a) < 3 {
			return "", streamagent.Msg{}, errors.New("streamApprove: want (taskIDHex, requestID, behavior[, message, suggestion])")
		}
		reqID := a[1].String()
		if reqID == "" {
			return "", streamagent.Msg{}, errors.New("approve: a request id is required — it is what makes a stale answer a refusal rather than a misapplied one")
		}
		resp := streamagent.Response{ID: reqID}
		switch a[2].String() {
		case "allow":
			resp.Behavior = streamagent.BehaviorAllow
		case "deny":
			resp.Behavior = streamagent.BehaviorDeny
			if len(a) > 3 && a[3].Truthy() {
				resp.Message = a[3].String()
			}
		default:
			return "", streamagent.Msg{}, fmt.Errorf("approve: behavior must be allow or deny, got %q", a[2].String())
		}
		if len(a) > 4 && a[4].Type() == js.TypeNumber {
			if n := a[4].Int(); n >= 0 {
				resp.AcceptSuggestion = &n
			}
		}
		return a[0].String(), streamagent.Msg{Kind: streamagent.KindResponse, Response: &resp}, nil
	})
}

// harnessStreamAnswer answers a pending question request.
//
//	await harness.streamAnswer(taskIDHex, requestID, answers, reply)
//
// answers is either an object {<question text or header>: [labels...]} — the
// chat's form — or an array of "KEY=VALUE" specs — the command line's, parsed
// by the same cli.ParseAnswers the CLI and TUI use.
func harnessStreamAnswer(this js.Value, args []js.Value) any {
	return streamWrite(args, func(a []js.Value) (string, streamagent.Msg, error) {
		if len(a) < 3 {
			return "", streamagent.Msg{}, errors.New("streamAnswer: want (taskIDHex, requestID, answers[, reply])")
		}
		reqID := a[1].String()
		if reqID == "" {
			return "", streamagent.Msg{}, errors.New("answer: a request id is required")
		}
		answers := map[string][]string{}
		switch v := a[2]; {
		case v.InstanceOf(js.Global().Get("Array")):
			specs := make([]string, v.Length())
			for i := range specs {
				specs[i] = v.Index(i).String()
			}
			parsed, err := cli.ParseAnswers(specs)
			if err != nil {
				return "", streamagent.Msg{}, err
			}
			answers = parsed
		case v.Type() == js.TypeObject:
			keys := js.Global().Get("Object").Call("keys", v)
			for i := 0; i < keys.Length(); i++ {
				k := keys.Index(i).String()
				vals := v.Get(k)
				for j := 0; j < vals.Length(); j++ {
					if s := strings.TrimSpace(vals.Index(j).String()); s != "" {
						answers[k] = append(answers[k], s)
					}
				}
			}
		}
		reply := ""
		if len(a) > 3 && a[3].Truthy() {
			reply = a[3].String()
		}
		if len(answers) == 0 && strings.TrimSpace(reply) == "" {
			return "", streamagent.Msg{}, errors.New("answer: nothing to send — pick an answer or write a reply")
		}
		r := streamagent.AnswerResponse(reqID, answers, reply)
		return a[0].String(), streamagent.Msg{Kind: streamagent.KindResponse, Response: &r}, nil
	})
}

// harnessQuestionSummary is streamagent.QuestionSummary for the page: the
// notice line a question request gets, worded in Go like the TUI's.
//
//	harness.questionSummary(requestJSON) -> string
func harnessQuestionSummary(this js.Value, args []js.Value) any {
	if len(args) < 1 {
		return ""
	}
	var r streamagent.Request
	if json.Unmarshal([]byte(args[0].String()), &r) != nil {
		return ""
	}
	return streamagent.QuestionSummary(r)
}

// harnessQuestionComplete is streamagent.QuestionComplete for the page, so the
// WebUI enables its send on exactly the rule the TUI does.
//
//	harness.questionComplete(requestJSON, answersJSON, reply) -> bool
func harnessQuestionComplete(this js.Value, args []js.Value) any {
	if len(args) < 3 {
		return false
	}
	var r streamagent.Request
	var answers map[string][]string
	if json.Unmarshal([]byte(args[0].String()), &r) != nil || json.Unmarshal([]byte(args[1].String()), &answers) != nil {
		return false
	}
	return streamagent.QuestionComplete(r, answers, args[2].String())
}

// await harness.streamInterrupt(taskIDHex)
func harnessStreamInterrupt(this js.Value, args []js.Value) any {
	return streamWrite(args, func(a []js.Value) (string, streamagent.Msg, error) {
		if len(a) < 1 {
			return "", streamagent.Msg{}, errors.New("streamInterrupt: want (taskIDHex)")
		}
		return a[0].String(), streamagent.Msg{
			Kind: streamagent.KindInterrupt, Interrupt: &streamagent.Interrupt{},
		}, nil
	})
}

// await harness.streamFinish(taskIDHex)
func harnessStreamFinish(this js.Value, args []js.Value) any {
	return streamWrite(args, func(a []js.Value) (string, streamagent.Msg, error) {
		if len(a) < 1 {
			return "", streamagent.Msg{}, errors.New("streamFinish: want (taskIDHex)")
		}
		return a[0].String(), streamagent.Msg{
			Kind: streamagent.KindFinish, Finish: &streamagent.Finish{},
		}, nil
	})
}

// harnessForwardTap taps one forward and streams its rendered lines to the page.
//
//	harness.forwardTap(forwardId, opts, onLines, onEnd) -> { close() }
//
// Unlike the Promise-returning bridges above this is a SUBSCRIPTION: it returns
// a handle synchronously and delivers lines by callback until the forward ends
// or the page closes it. A Promise would resolve once, which is the wrong shape
// for something that produces output for as long as the operator watches.
//
// Lines are rendered by cli.TapRenderer on this side of the bridge, so the
// panel prints exactly what `harness-cli forward tap` prints and the page never
// formats a record itself.
//
// It runs on currentClient() — the long-lived connection the page already holds
// — for the reason every other bridge here does: a fresh dial would throw away
// a handshake.
func harnessForwardTap(this js.Value, args []js.Value) any {
	if len(args) < 3 || args[0].IsUndefined() {
		slog.Warn("forwardTap: want (forwardId, opts, onLines[, onEnd])")
		return js.Undefined()
	}
	forwardID := uint64(args[0].Float())
	filter := protocol.ForwardTapFilter_Both
	var maxRecordBytes uint32
	if opts := args[1]; opts.Truthy() {
		if d := opts.Get("dir"); d.Truthy() {
			parsed, err := cli.ParseTapFilter(d.String())
			if err != nil {
				slog.Warn("forwardTap: bad dir", "err", err)
				return js.Undefined()
			}
			filter = parsed
		}
		if mb := opts.Get("maxBytes"); mb.Truthy() {
			maxRecordBytes = uint32(mb.Float())
		}
	}
	onLines := args[2]
	var onEnd js.Value
	if len(args) > 3 {
		onEnd = args[3]
	}

	ctx, cancel := context.WithCancel(rootCtx)
	go func() {
		c, err := currentClient()
		if err != nil {
			cancel()
			if onEnd.Truthy() {
				onEnd.Invoke(err.Error())
			}
			return
		}
		serr := cli.StreamForwardTap(ctx, c, forwardID, cli.ForwardTapOpts{
			Filter: filter, MaxRecordBytes: maxRecordBytes, Mode: cli.TapHex,
		}, func(lines []string) {
			if !onLines.Truthy() {
				return
			}
			arr := make([]any, 0, len(lines))
			for _, l := range lines {
				arr = append(arr, l)
			}
			onLines.Invoke(js.ValueOf(arr))
		})
		if ctx.Err() != nil {
			return // the page closed it; not an end worth reporting
		}
		if onEnd.Truthy() {
			if serr != nil {
				onEnd.Invoke(serr.Error())
			} else {
				onEnd.Invoke(js.Null())
			}
		}
	}()

	handle := map[string]any{
		"close": js.FuncOf(func(js.Value, []js.Value) any {
			cancel()
			return js.Undefined()
		}),
	}
	return js.ValueOf(handle)
}

// harnessExecTap taps one exec and streams its rendered lines to the page.
//
//	harness.execTap(execId, opts, onLines, onEnd) -> { close() }
//
// harnessForwardTap's shape for an exec: a subscription, rendered by
// cli.RenderExecTapRecord on this side of the bridge, on currentClient().
// opts.chan narrows to stdin, stdout or stderr; the default is all three.
func harnessExecTap(this js.Value, args []js.Value) any {
	if len(args) < 3 || args[0].IsUndefined() {
		slog.Warn("execTap: want (execId, opts, onLines[, onEnd])")
		return js.Undefined()
	}
	execID := uint64(args[0].Float())
	filter := protocol.ExecTapFilter_All
	var maxRecordBytes uint32
	if opts := args[1]; opts.Truthy() {
		if ch := opts.Get("chan"); ch.Truthy() {
			parsed, err := cli.ParseExecTapFilter(ch.String())
			if err != nil {
				slog.Warn("execTap: bad chan", "err", err)
				return js.Undefined()
			}
			filter = parsed
		}
		if mb := opts.Get("maxBytes"); mb.Truthy() {
			maxRecordBytes = uint32(mb.Float())
		}
	}
	onLines := args[2]
	var onEnd js.Value
	if len(args) > 3 {
		onEnd = args[3]
	}

	ctx, cancel := context.WithCancel(rootCtx)
	go func() {
		c, err := currentClient()
		if err != nil {
			cancel()
			if onEnd.Truthy() {
				onEnd.Invoke(err.Error())
			}
			return
		}
		serr := cli.StreamExecTap(ctx, c, execID, cli.ExecTapOpts{
			Filter: filter, MaxRecordBytes: maxRecordBytes, Mode: cli.TapHex,
		}, func(lines []string) {
			if !onLines.Truthy() {
				return
			}
			arr := make([]any, 0, len(lines))
			for _, l := range lines {
				arr = append(arr, l)
			}
			onLines.Invoke(js.ValueOf(arr))
		})
		if ctx.Err() != nil {
			return // the page closed it; not an end worth reporting
		}
		if onEnd.Truthy() {
			if serr != nil {
				onEnd.Invoke(serr.Error())
			} else {
				onEnd.Invoke(js.Null())
			}
		}
	}()

	handle := map[string]any{
		"close": js.FuncOf(func(js.Value, []js.Value) any {
			cancel()
			return js.Undefined()
		}),
	}
	return js.ValueOf(handle)
}

// harnessParseCommand parses one command line through the shared declaration
// (cli/verb), so this surface cannot drift from the grammar the CLI and the
// TUI parse -- the hand-written argument loops in main.js were a third
// independent copy of it.
//
// Unlike fileLs and its siblings this needs no client, so it is synchronous:
// no Promise, no goroutine. It returns the neutral Bound rather than a built
// Action, because an Action boundary would need one marshaller per action
// type, which is the duplication this design removes.
//
//	harness.parseCommand(tokens, {repo, host, agent}) -> {path, args, flags, set, trail}
//
// The second argument is the SURFACE-CONTEXT tier of each flag's declared
// ladder (D7): a value the page knows from a dropdown, used only when the
// operator did not type the flag. It was documented and never read, so the
// tier was dead here.
//
//	| {error: "..."}
//
// tokens is the caller's ALREADY-TOKENIZED array. A raw string was accepted
// once and split with strings.Fields, which splits inside quotes: `submit
// --task "hello world"` arrived as --task=`"hello` with `world"` trailing, and
// `file mkdir <id> "my dir"` became three positionals. The page tokenizes
// quote-aware already (tokenize() in main.js); it just was not handing the
// result over. A string is still accepted for callers with nothing to quote.
func harnessParseCommand(this js.Value, args []js.Value) any {
	if len(args) < 1 {
		return js.ValueOf(map[string]any{"error": "parseCommand: missing line"})
	}
	fields := commandFields(args[0])
	if len(fields) == 0 {
		return js.ValueOf(map[string]any{"error": "parseCommand: empty line"})
	}
	// Longest path first, so a family verb is never mistaken for a bare one
	// with a stray positional.
	sp, rest, ok := lookupPath(fields)
	if !ok {
		return js.ValueOf(map[string]any{"error": "unknown command: " + strings.Join(fields, " ")})
	}
	if !sp.CmdlineSurfaces.Has(verb.WebUI) {
		return js.ValueOf(map[string]any{"error": sp.FlagSetName() + ": not available on this surface"})
	}
	sp = sp.For(verb.WebUI)
	fs := sp.NewFlagSet(flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	b, err := sp.Parse(fs, rest)
	if help := helpAnswer(err); help != nil {
		return js.ValueOf(help)
	}
	if err != nil {
		return js.ValueOf(map[string]any{"error": err.Error()})
	}
	// Build runs for its VALIDATION, and its result is discarded: the cross-flag
	// rules live there ("exactly one of --parent/--none/--swap", "--x11 with
	// --detach", "--raw needs an explicit --dir"), so a Bound handed back
	// without it would let this surface accept what the other two refuse.
	//
	// That is exactly what shipped first, and `caps set-parent <id> --none
	// --swap` was accepted here while the CLI and TUI rejected it. Returning
	// Bound rather than the Action is still right -- an Action boundary needs a
	// marshaller per type -- but skipping Build was not.
	if _, berr := sp.BuildFunc()(b); berr != nil {
		return js.ValueOf(map[string]any{"error": berr.Error()})
	}
	return js.ValueOf(boundToJSWith(b, sp, args))
}

// boundToJS renders a Bound as a plain JS object. Durations cross as strings
// so the page never has to know Go's nanosecond representation, and numbers as
// float64 because that is what a JS Number is.
func boundToJS(b verb.Bound) map[string]any {
	return boundToJSWith(b, verb.VerbSpec{}, nil)
}

// boundToJSWith additionally applies the surface-context tier of each flag's
// declared ladder, from the caller's {repo, host, agent} object.
func boundToJSWith(b verb.Bound, sp verb.VerbSpec, rawArgs []js.Value) map[string]any {
	path := make([]any, 0, len(b.Path))
	for _, p := range b.Path {
		path = append(path, p)
	}
	as := make([]any, 0, len(b.Args))
	for _, a := range b.Args {
		as = append(as, a)
	}
	flags := map[string]any{}
	for k, v := range b.Flags {
		switch t := v.(type) {
		case time.Duration:
			flags[k] = t.String()
		case uint:
			flags[k] = float64(t)
		case uint64:
			flags[k] = float64(t)
		default:
			flags[k] = t
		}
	}
	// The surface-context tier of every ladder the declaration carries. This
	// function documented a {repo, host, agent} second argument and never read
	// it, so D7's SurfaceContext tier was dead here and the page re-derived
	// `flag || dropdown` by hand for the two it remembered.
	if len(rawArgs) > 1 && rawArgs[1].Type() == js.TypeObject {
		ctx := map[string]string{}
		for _, f := range sp.Flags {
			if v := rawArgs[1].Get(f.Name); v.Type() == js.TypeString {
				ctx[f.Name] = v.String()
			}
		}
		for _, f := range sp.Flags {
			if len(f.Resolve) == 0 || f.Type != verb.FlagString {
				continue
			}
			if r := sp.Resolve(b, f.Name, nil, nil, ctx); r != "" {
				flags[f.Name] = r
			}
		}
	}
	set := map[string]any{}
	for k := range b.Set {
		set[k] = true
	}
	// Custom flags (--agent-arg's repeatable list, --scope-for's specs) cross
	// as arrays; a JS caller reads them the same way it reads flags.
	custom := map[string]any{}
	for k, v := range b.Custom {
		if list, ok := v.([]string); ok {
			out := make([]any, 0, len(list))
			for _, one := range list {
				out = append(out, one)
			}
			custom[k] = out
		}
	}
	ta := make([]any, 0, len(b.TrailArgs))
	for _, t := range b.TrailArgs {
		ta = append(ta, t)
	}
	return map[string]any{
		"path": path, "args": as, "flags": flags, "set": set,
		"trail": b.Trail, "trailArgs": ta, "pathspec": b.Pathspec, "custom": custom,
	}
}

// harnessPathsForSurface lists the verb paths declared for a surface, so the
// page can assert at startup that its dispatch covers every one of them. A
// verb declared for the WebUI with no dispatch entry then fails at load rather
// than reporting "unknown command" to whoever types it first.
//
//	harness.pathsForSurface("webui") -> ["prune", ...]
func harnessPathsForSurface(this js.Value, args []js.Value) any {
	want := verb.WebUI
	if len(args) > 0 {
		switch args[0].String() {
		case "cli":
			want = verb.CLI
		case "tui":
			want = verb.TUI
		}
	}
	out := []any{}
	for _, p := range verb.PathsForSurface(want) {
		out = append(out, p)
	}
	return js.ValueOf(out)
}

// lookupPath resolves the longest declared verb path that prefixes fields,
// and returns the arguments after it.
func lookupPath(fields []string) (verb.VerbSpec, []string, bool) {
	// Longest first, and up to verb.MaxPathLen rather than a literal 2: the
	// three-word paths (`session stream turn` and its four siblings) are all
	// declared for this surface and none of them could be looked up while this
	// stopped at two.
	for n := verb.MaxPathLen; n >= 1; n-- {
		if len(fields) < n {
			continue
		}
		if sp, ok := verb.Lookup(fields[:n]...); ok {
			return sp, fields[n:], true
		}
	}
	return verb.VerbSpec{}, nil, false
}

// commandFields takes either the caller's tokenized array or a bare string.
func commandFields(v js.Value) []string {
	if v.Type() == js.TypeObject && v.Get("length").Type() == js.TypeNumber {
		n := v.Get("length").Int()
		out := make([]string, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, v.Index(i).String())
		}
		return out
	}
	return strings.Fields(v.String())
}

// harnessParseGit parses one `git <sub> ...` line and returns the RESOLVED
// query, not the raw Bound.
//
// parseCommand returns Bound everywhere else because Build is a repackaging
// there, so a generic object carries everything. git is the exception: its
// Build interprets the positionals -- none = unstaged, one = that revision
// against the working tree, two = commit against commit -- and refuses `git
// file` with the path given both as an argument and after `--`. Handing JS
// the Bound would mean re-implementing that counting in JavaScript, which is
// the duplication this whole layer removes.
//
//	harness.parseGit("git diff HEAD~1 HEAD") -> {sub, baseRev, targetRev, path,
//	                                             subrepo, staged, submodule,
//	                                             max, maxBytes}
//	                                          | {error: "..."}
func harnessParseGit(this js.Value, args []js.Value) any {
	if len(args) < 1 {
		return js.ValueOf(map[string]any{"error": "parseGit: missing line"})
	}
	// `git <sub> <task-id> ...`, the same shape as every other family here.
	// It used to be `git <task-id> <sub>`, which no prefix of the line
	// matched, so all three surfaces peeled the id by hand against a literal
	// "git" and carried their own list of the sub-verbs to say so.
	fields := commandFields(args[0])
	if len(fields) < 2 || fields[0] != "git" {
		return js.ValueOf(map[string]any{"error": "parseGit: want `git <sub> <task-id> ...`"})
	}
	sp, ok := verb.Lookup(fields[0], fields[1])
	if !ok {
		return js.ValueOf(map[string]any{"error": "git: unknown sub-verb " + fields[1]})
	}
	sp = sp.For(verb.WebUI)
	fs := sp.NewFlagSet(flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	b, err := sp.Parse(fs, fields[2:])
	if help := helpAnswer(err); help != nil {
		return js.ValueOf(help)
	}
	if err != nil {
		return js.ValueOf(map[string]any{"error": err.Error()})
	}
	act, err := sp.BuildFunc()(b)
	if err != nil {
		return js.ValueOf(map[string]any{"error": err.Error()})
	}
	g, isGit := act.(verb.GitAction)
	if !isGit {
		return js.ValueOf(map[string]any{"error": "git: unexpected action"})
	}
	return js.ValueOf(map[string]any{
		"taskId": g.TaskID,
		"sub":    g.Sub, "baseRev": g.BaseRev, "targetRev": g.TargetRev,
		"path": g.Path, "subrepo": g.Subrepo,
		"staged": g.Staged, "submodule": g.Submodule,
		"max": float64(g.Max), "maxBytes": float64(g.MaxBytes),
	})
}

// helpAnswer turns a -h into the page's `help` payload, or returns nil when err
// is anything else.
//
// A separate key from `error` because the two are opposite outcomes that used
// to share one: the bridge reported the help text as an error, the page threw
// it, and asking `submit -h` in the command box produced a red failure whose
// body happened to be the answer. Width 0: the output pane is a <pre> with
// overflow:auto, so it scrolls a long line rather than folding it — as it
// already does for `help` and for every wide listing. A column count guessed
// here would fight that.
func helpAnswer(err error) map[string]any {
	var help *verb.HelpRequested
	if !errors.As(err, &help) {
		return nil
	}
	lines := help.Lines(0)
	out := make([]any, 0, len(lines))
	for _, l := range lines {
		out = append(out, l)
	}
	return map[string]any{"help": out}
}

// harnessHelp hands the WebUI its command list, generated from the same verb
// declarations the parser reads.
//
// main.js used to hold that list as ~56 literal strings, and index.html a
// second shortened copy in a placeholder. Nothing pinned either, so `--via
// <cid>` outlived the flag taking a runner identity — while the CLI and TUI
// were already correct, because their usage is generated. This is the WebUI
// getting the same treatment rather than a third test that checks a copy.
//
//	harness.help() -> [string]
func harnessHelp(this js.Value, args []js.Value) any {
	lines := verb.HelpLines(verb.WebUI)
	out := make([]any, 0, len(lines))
	for _, l := range lines {
		out = append(out, l)
	}
	return js.ValueOf(out)
}

// harnessDispatch hands the WebUI its command dispatch map, from the same verb
// declarations the parser and the help come from.
//
// main.js held this as a literal RUNCMD_DISPATCH, and what kept it in step with
// the table was three assertions — declared-but-not-dispatchable,
// dispatchable-but-not-declared, and does-the-named-function-exist — plus a
// list of page-local exceptions duplicated between the page and its test. The
// first two are structural now: a map built from PathsForSurface cannot
// disagree with it. The third is not, and stays.
//
//	harness.dispatch() -> {path: {fn, local, cache, stale}}
func harnessDispatch(this js.Value, args []js.Value) any {
	out := map[string]any{}
	for _, path := range verb.PathsForSurface(verb.WebUI) {
		sp, ok := verb.Lookup(strings.Fields(path)...)
		if !ok {
			continue
		}
		d := sp.WebUIDispatch
		if d.IsZero() {
			// A declaration gap, and verb.TestEveryWebUIVerbDeclaresDispatch
			// fails on it — but a build that shipped anyway should say so here
			// rather than hand the page an entry with no way to run.
			continue
		}
		e := map[string]any{}
		if d.Fn != "" {
			e["fn"] = d.Fn
			e["local"] = d.Local
		}
		if d.Cache != "" {
			e["cache"] = d.Cache
			e["stale"] = d.Stale
		}
		out[path] = e
	}
	return js.ValueOf(out)
}

// boardMessageJS is one board message as the page reads it, for a topic and an
// archive alike. shownN / shownTotal are cli.ShownTo's answer (0/0 on an
// archive, which has no readers).
func boardMessageJS(m cli.BoardMessage, shownN, shownTotal int) map[string]any {
	return map[string]any{
		// Decimal string, not float64: board seq exceeds JS's
		// 2^53 safe-integer range and would round, so a purge
		// keyed on the rounded seq never matches server-side.
		"seq": strconv.FormatUint(m.Seq, 10),
		// Also a seq, so also a decimal string — "0" when the
		// message is not a reply.
		"inReplyTo":    strconv.FormatUint(m.InReplyTo, 10),
		"replyToTopic": m.ReplyToTopic,
		"fromTask":     m.FromTaskHex,
		"fromHostname": m.FromHostname,
		"agentProfile": m.FromAgentProfile,
		// Who published, and the short name the row shows: the
		// kind for the operator and the server, whose task id
		// may be all zeros, else the 8-hex prefix.
		"senderKind":   m.SenderKind,
		"senderParty":  cli.SenderDisplay(m.SenderKind, m.FromTaskHex, m.FromName),
		"receivedAtMs": float64(m.ReceivedAtMs),
		"payload":      string(m.Payload),
		// A withdrawn message. It reaches no agent any more and
		// exists only on this operator surface, so the flag has to
		// cross the bridge or the WebUI would show a withdrawn
		// message as if it were still live.
		"retracted":     m.Retracted,
		"retractedAtMs": float64(m.RetractedAtMs),
		// WHO withdrew it, rendered on the Go side so the browser
		// never has to re-derive "author vs purge_cap, and which
		// task" from two fields. Empty string when the message is
		// live — the badge is gated on `retracted`, never on this.
		"retractedBy": func() string {
			if !m.Retracted {
				return ""
			}
			return cli.RetractedByLabel(m)
		}(),
		// How many of the topic's subscribers have been handed this
		// message, out of how many subscribe at all. Small counts,
		// so float64 is safe here — unlike seq.
		"shownTo":      float64(shownN),
		"shownToTotal": float64(shownTotal),
	}
}

// boardPromise runs do off the JS thread with the live client and resolves
// with what it returns.
func boardPromise(name string, do func(c *cli.Client) (any, error)) any {
	executor := js.FuncOf(func(this js.Value, promiseArgs []js.Value) any {
		resolve, reject := promiseArgs[0], promiseArgs[1]
		go func() {
			c, err := currentClient()
			if err != nil {
				rejectErr(reject, err)
				return
			}
			v, err := do(c)
			if err != nil {
				rejectErr(reject, fmt.Errorf("%s: %w", name, err))
				return
			}
			resolve.Invoke(js.ValueOf(v))
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// argString is args[i] as a string, "" when absent.
func argString(args []js.Value, i int) string {
	if len(args) <= i || args[i].Type() != js.TypeString {
		return ""
	}
	return args[i].String()
}

// harnessBoardFlush empties a retained topic's ring.
//
//	harness.boardFlush(topic) -> Promise<{through, dropped}>
func harnessBoardFlush(this js.Value, args []js.Value) any {
	topic := argString(args, 0)
	return boardPromise("boardFlush", func(c *cli.Client) (any, error) {
		if topic == "" {
			return nil, errors.New("missing topic")
		}
		through, dropped, err := c.BoardFlush(rootCtx, topic)
		if err != nil {
			return nil, err
		}
		return map[string]any{"through": strconv.FormatUint(through, 10), "dropped": float64(dropped)}, nil
	})
}

// harnessBoardArchive freezes a topic's history into an archive.
//
//	harness.boardArchive(topic) -> Promise<{id, through, count}>
func harnessBoardArchive(this js.Value, args []js.Value) any {
	topic := argString(args, 0)
	return boardPromise("boardArchive", func(c *cli.Client) (any, error) {
		if topic == "" {
			return nil, errors.New("missing topic")
		}
		r, err := c.BoardArchive(rootCtx, topic)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": r.ID, "through": strconv.FormatUint(r.Through, 10), "count": float64(r.Count)}, nil
	})
}

// harnessBoardArchives lists archives, of one topic or ("") all.
//
//	harness.boardArchives(topic?) -> Promise<[{id, topic, through, count, by, diskBytes, atMs, summary}]>
func harnessBoardArchives(this js.Value, args []js.Value) any {
	topic := argString(args, 0)
	return boardPromise("boardArchives", func(c *cli.Client) (any, error) {
		rows, err := c.BoardArchives(rootCtx, topic)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(rows))
		for _, r := range rows {
			out = append(out, map[string]any{
				"id": r.ID, "topic": r.Topic, "through": strconv.FormatUint(r.Through, 10),
				"count": float64(r.Count), "by": r.ByLabel(), "diskBytes": float64(r.Bytes),
				"atMs": float64(r.CreatedAt.UnixMilli()),
				// The CLI's line, so the page holds no second spelling.
				"summary": r.Summary(),
			})
		}
		return out, nil
	})
}

// harnessBoardArchiveRead reads one page of an archive below beforeSeq (a
// decimal string, "0" = from the newest), oldest first like boardRead.
//
//	harness.boardArchiveRead(id, beforeSeq, limit) -> Promise<{found, msgs}>
func harnessBoardArchiveRead(this js.Value, args []js.Value) any {
	id, before := argString(args, 0), argString(args, 1)
	limit := 64
	if len(args) > 2 && args[2].Type() == js.TypeNumber && args[2].Int() > 0 {
		limit = min(args[2].Int(), math.MaxUint16)
	}
	return boardPromise("boardArchiveRead", func(c *cli.Client) (any, error) {
		beforeSeq, perr := strconv.ParseUint(before, 10, 64)
		if perr != nil {
			return nil, fmt.Errorf("beforeSeq %q is not a seq", before)
		}
		msgs, found, err := c.BoardArchiveRead(rootCtx, id, beforeSeq, uint16(limit))
		if err != nil {
			return nil, err
		}
		sort.Slice(msgs, func(i, j int) bool { return msgs[i].Seq < msgs[j].Seq })
		out := make([]any, 0, len(msgs))
		for _, m := range msgs {
			out = append(out, boardMessageJS(m, 0, 0))
		}
		return map[string]any{"found": found, "msgs": out}, nil
	})
}

// harnessBoardArchivePurge deletes one message of an archive (seq, a decimal
// string), or the whole archive for "0".
//
//	harness.boardArchivePurge(id, seq) -> Promise<{purged, found}>
func harnessBoardArchivePurge(this js.Value, args []js.Value) any {
	id, seqStr := argString(args, 0), argString(args, 1)
	return boardPromise("boardArchivePurge", func(c *cli.Client) (any, error) {
		seq, perr := strconv.ParseUint(seqStr, 10, 64)
		if perr != nil {
			return nil, fmt.Errorf("seq %q is not a seq", seqStr)
		}
		purged, found, err := c.BoardArchivePurge(rootCtx, id, seq)
		if err != nil {
			return nil, err
		}
		return map[string]any{"purged": float64(purged), "found": found}, nil
	})
}

// runnerRootsFileError is r's reread error as text, "" when it has none.
func runnerRootsFileError(r protocol.RunnerInfo) string {
	if e := r.RootsFileError(); r.RootsFileErrorPresent() && e != nil {
		return string(*e)
	}
	return ""
}

// pageBuildJS is the running wasm's own build and how it stands to the
// server's, in a runner row's words (revShort / revVsServer / revVsLabel /
// revVsDetail / revDetail / revOrder).
func pageBuildJS(lr *protocol.ListResultBody) map[string]any {
	b := cli.BuildOfStamp(buildinfo.Read())
	vs := b.Vs(cli.ServerBuildIn(lr))
	return map[string]any{
		"revShort": b.RevisionStr(8), "revDetail": b.RevisionDetail("WebUI"), "revOrder": b.OrderDetail(),
		"revVsServer": vs.Kind, "revVsLabel": vs.Label(), "revVsDetail": vs.Detail(),
	}
}

// buildGroupsJS is cli.BuildGroups for the page: [{rev, server,
// uncomparable, members, vs, vsLabel}] -- vs the group's relation to the
// server's build (its kind), vsLabel its short label ("3 older").
func buildGroupsJS(gs []cli.BuildGroup) []any {
	out := make([]any, 0, len(gs))
	for _, g := range gs {
		members := make([]any, 0, len(g.Members))
		for _, m := range g.Members {
			members = append(members, m)
		}
		out = append(out, map[string]any{"rev": g.Rev, "server": g.Server, "uncomparable": g.Uncomparable, "members": members,
			"vs": g.Vs.Kind, "vsLabel": g.Vs.Label()})
	}
	return out
}
