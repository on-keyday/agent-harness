package tui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/streamagent"
)

// --- tea.Cmd factories using the persistent cli.Client ---
//
// These wrap (*cli.Client) methods with the tea.Msg shapes the TUI's update
// loop expects (echo strings, prefix/resolved IDs for cancel, structured
// snapshots for List). The methods themselves are defined in package cli;
// we only own the result-message wrapping here.

type CancelResultMsg struct {
	IDPrefix string
	Resolved string
	Err      error
}

// SessionModeResultMsg answers a run-mode switch (pillar A spec, A-D19).
type SessionModeResultMsg struct {
	TaskID     string
	Background bool
	Err        error
}

// DoSessionMode switches a running session between foreground and background
// through the long-lived client.
func DoSessionMode(c *cli.Client, taskID string, background bool, cond *protocol.BackgroundConditions) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := c.SessionMode(ctx, taskID, background, cond)
		return SessionModeResultMsg{TaskID: taskID, Background: background, Err: err}
	}
}

type PruneResultMsg struct {
	Removed uint32
	// IDMode is true when the prune targeted explicit task ids; only then are
	// the Skipped* counts meaningful (time mode only ever touches terminal
	// tasks, so nothing is skipped).
	IDMode         bool
	SkippedActive  uint32
	SkippedMissing uint32
	Err            error
}

// Authority is what a spawn grants the new task: the capability mask AND the
// scope bounding which tasks those capabilities may target. The two always
// travel together, so they are one value rather than two adjacent positional
// arguments — the ladder cli.SessionOpts exists to avoid.
//
// Zero value = no capabilities, subtree scope.
type Authority struct {
	Caps  protocol.Capability
	Scope protocol.TaskScope
	// Overrides narrows individual capabilities below Scope. It lives HERE
	// rather than in each Do* helper's argument list for the same reason
	// SessionOpts carries it: a field threaded through some callers and not
	// others is the failure mode these routes have already had.
	Overrides []protocol.ScopeOverride
	// GrantConditions belong to Overrides (grant conditions C4): each names
	// one by its exact capability list, and travels with it.
	GrantConditions []protocol.GrantCondition
	// ScopePresent, on a resume, re-grants Scope onto the task instead of
	// keeping its persisted one (SessionOpts.Scope named). Ignored on
	// create. Set only when the command line named --scope explicitly —
	// the session default must never silently rewrite a resumed task.
	ScopePresent bool
	// DelegateCaps / DelegateScope are the delegation bound the spawned task
	// gets; the two presence bits re-grant each half on a resume, set only
	// when the command line named that flag (SessionOpts.DelegateCaps named).
	DelegateCaps         protocol.Capability
	DelegateScope        protocol.TaskScope
	DelegateCapsPresent  bool
	DelegateScopePresent bool
	// SpawnDepth / MaxDescendants are the spawn limits the spawned task gets
	// (zero = unbounded); the presence bits re-grant each on a resume, set
	// only when the command line named that flag.
	SpawnDepth            protocol.SpawnLimit
	MaxDescendants        protocol.SpawnLimit
	SpawnDepthPresent     bool
	MaxDescendantsPresent bool
}

// sessionRequest is the half of a session request that is NOT the
// authority: which runner, what to resume, how the PTY starts. It exists so
// Authority.opts can be the one place in this package that builds a
// cli.SessionOpts.
//
// Every call site names its fields. The two resume booleans are adjacent and
// interchangeable to the compiler, and the Do* helpers already pass them
// positionally through argument lists long enough to hide a swap.
type sessionRequest struct {
	Selector           protocol.RunnerSelector
	ExtraArgs          []string
	ResumeTaskID       string // hex; "" = fresh task
	ResumeCapsOverride bool
	ResumeConversation bool
	AgentProfile       string
	// InitialRows / InitialCols size a detached session's PTY at open time;
	// both must be non-zero to take effect (cli.SessionOpts' size).
	InitialRows uint16
	InitialCols uint16
	// Kind is the TaskKind the open creates or resumes as: TaskKind_Interactive
	// (default when zero) or TaskKind_Stream (`session new --stream`:
	// structured events instead of a PTY). In the TUI TaskKind_Stream only rides
	// the detached open — the interactive handover splices a terminal, which
	// this kind does not have.
	Kind protocol.TaskKind
	// ResumeExact resumes with the task's recorded settings (--exact).
	ResumeExact bool
	// Detached opens without attaching: no stream comes back, and the initial
	// size rides in the request (cli.SessionOpts.Detached).
	Detached bool
	// RunMode is the run mode, background conditions and initial prompt
	// (pillar A spec, A-D15); its Apply sets them on the opts.
	RunMode cli.RunModeFlags
}

// opts folds an Authority and a sessionRequest into the cli.SessionOpts the
// client takes. Every session path in this package goes through
// here, and TestSessionOptsIsBuiltInOnePlace fails if a second cli.SessionOpts
// literal appears in the package.
//
// It exists because the comment on cli.GrantOpts.Overrides — "a field set in
// one caller and missed in the others is the established failure mode on these
// routes" — described this package while six literals in interactive.go were
// dropping that exact field. `--scope-for` parsed, rode SessionNewAction and
// spawnAuthority, and died at the request build, so every operator surface
// reported the flag as supported while `session new` granted the bare scope.
// A warning comment is not a mechanism.
func (a Authority) opts(r sessionRequest) cli.SessionOpts {
	o := cli.SessionOpts{
		Selector:           r.Selector,
		ExtraArgs:          r.ExtraArgs,
		ResumeTaskID:       r.ResumeTaskID,
		ResumeConversation: r.ResumeConversation,
		AgentProfile:       r.AgentProfile,
		ResumeExact:        r.ResumeExact,
		Detached:           r.Detached,
		RunOpts:            cli.RunOpts{SizeSet: true, Rows: r.InitialRows, Cols: r.InitialCols},
	}
	if r.Kind != 0 {
		o.Kind = &r.Kind
	}
	// A fresh task is given the whole authority. A resume names only the parts
	// the command line typed: the rest here is the session default, which must
	// never rewrite a resumed task.
	fresh := r.ResumeTaskID == ""
	if fresh || r.ResumeCapsOverride {
		o.Caps = &a.Caps
	}
	if fresh || a.ScopePresent {
		o.Scope, o.Overrides, o.GrantConditions = &a.Scope, a.Overrides, a.GrantConditions
	}
	if fresh || a.DelegateCapsPresent {
		o.DelegateCaps = &a.DelegateCaps
	}
	if fresh || a.DelegateScopePresent {
		o.DelegateScope = &a.DelegateScope
	}
	if fresh || a.SpawnDepthPresent {
		o.SpawnDepth = &a.SpawnDepth
	}
	if fresh || a.MaxDescendantsPresent {
		o.MaxDescendants = &a.MaxDescendants
	}
	r.RunMode.Apply(&o)
	return o
}

// shortTaskID truncates a 32-char hex task id to its first 12 for display.
// Falls back to the original string when the input is shorter than expected.
func shortTaskID(id string) string {
	if len(id) <= 12 {
		return id
	}
	return id[:12]
}

// DoCancel issues a Cancel RPC over the existing persistent client.
// resolved is the full hex id (callers resolve prefixes against tasksByID).
// SetCapsResultMsg carries the outcome of a live re-grant. Opts rides along so
// the result line can name the target and the change (cli.SetCapsMessage).
type SetCapsResultMsg struct {
	Opts cli.SetCapsOpts
	Res  cli.SetCapsResult
	// Warn is cli.SetCapsWarning over the grant as stored, "" for none.
	Warn string
	Err  error
}

// DoSetCaps re-grants a live task's caps and/or scope. It uses the long-lived
// client the TUI already holds (cli.SetCapsWith), not the dial-and-close
// cli.SetCaps — a fresh connection would throw away the handshake for one RPC.
func DoSetCaps(c *cli.Client, opts cli.SetCapsOpts) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res, err := cli.SetCapsWith(ctx, c, opts)
		if err != nil {
			return SetCapsResultMsg{Opts: opts, Err: err}
		}
		return SetCapsResultMsg{Opts: opts, Res: res, Warn: cli.SetCapsWarning(ctx, c, opts, res)}
	}
}

// SetParentResultMsg carries the outcome of a parent-link change. Opts rides
// along so the result line can name the target and the form that was applied
// (cli.SetParentMessage).
type SetParentResultMsg struct {
	Opts cli.SetParentOpts
	Res  cli.SetParentResult
	Err  error
}

// DoSetParent re-points a live task's parent link (or swaps it with its
// parent). Uses the long-lived client the TUI already holds — see DoSetCaps.
func DoSetParent(c *cli.Client, opts cli.SetParentOpts) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res, err := cli.SetParentWith(ctx, c, opts)
		return SetParentResultMsg{Opts: opts, Res: res, Err: err}
	}
}

// StreamWriteResultMsg reports one `session stream <verb>` write.
type StreamWriteResultMsg struct {
	Verb     string
	Resolved string
	Err      error
}

// DoStreamWrite performs one write on an event-stream task's data plane.
//
// It threads the TUI's long-lived client rather than dialing (the pattern every
// other Do* here follows), and each verb routes to the cli helper that builds
// its message — the TUI never assembles a streamagent.Msg itself, so it cannot
// drift from what the CLI sends.
func DoStreamWrite(c *cli.Client, v verb.SessionAction, resolved string) tea.Cmd {
	return func() tea.Msg {
		short := strings.TrimPrefix(v.Sub, "stream-")
		out := StreamWriteResultMsg{Verb: short, Resolved: resolved}
		if resolved == "" {
			out.Err = fmt.Errorf("no task matching prefix %q", v.TaskID)
			return out
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		flush := time.Duration(v.FlushMs) * time.Millisecond
		switch v.Sub {
		case verb.SubStreamTurn:
			out.Err = c.StreamTurn(ctx, resolved, v.Text, flush)
		case verb.SubStreamApprove:
			resp := streamagent.Response{ID: v.RequestID, Behavior: streamagent.BehaviorAllow}
			if v.Deny {
				resp.Behavior, resp.Message = streamagent.BehaviorDeny, v.Message
			}
			// A suggestion is a STANDING change, so it rides either verdict.
			if v.SuggestionSet {
				n := int(v.Suggestion)
				resp.AcceptSuggestion = &n
			}
			out.Err = c.StreamApprove(ctx, resolved, resp, flush)
		case verb.SubStreamAnswer:
			answers, err := cli.ParseAnswers(v.Answers)
			if err != nil {
				out.Err = err
				break
			}
			out.Err = c.StreamAnswer(ctx, resolved, v.RequestID, answers, v.Reply, flush)
		case verb.SubStreamInterrupt:
			out.Err = c.StreamInterrupt(ctx, resolved, flush)
		case verb.SubStreamFinish:
			out.Err = c.StreamFinish(ctx, resolved, flush)
		default:
			out.Err = fmt.Errorf("unknown stream verb %q", v.Sub)
		}
		return out
	}
}

// DoRestore puts back pruned task records from the server's WAL.
func DoRestore(c *cli.Client, ids []string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var buf strings.Builder
		err := cli.RestoreWith(ctx, c, ids, &buf)
		return RestoreResultMsg{Text: strings.TrimSpace(buf.String()), Err: err}
	}
}

// RestoreResultMsg carries a restore's outcome to the results pane.
type RestoreResultMsg struct {
	Text string
	Err  error
}

func DoCancel(c *cli.Client, idPrefix, resolved string) tea.Cmd {
	return func() tea.Msg {
		if resolved == "" {
			return CancelResultMsg{IDPrefix: idPrefix, Err: fmt.Errorf("no task matching prefix %q", idPrefix)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := c.Cancel(ctx, resolved)
		return CancelResultMsg{IDPrefix: idPrefix, Resolved: resolved, Err: err}
	}
}

// DoPruneTasks asks the server to forget tasks. With taskIDs empty it runs in
// time mode (terminal tasks older than `before` are removed).
// With taskIDs non-empty it runs in id mode (`before` ignored; each id must be
// full 32-hex; active tasks are always skipped). Mirrors
// (*cli.Client).Prune's two modes.
func DoPruneTasks(c *cli.Client, before time.Duration, taskIDs []string) tea.Cmd {
	idMode := len(taskIDs) > 0
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cutoff := time.Time{}
		if !idMode {
			cutoff = time.Now().Add(-before)
		}
		res, err := c.PruneTasks(ctx, cutoff, taskIDs)
		if err != nil {
			return PruneResultMsg{IDMode: idMode, Err: err}
		}
		return PruneResultMsg{
			Removed:        res.Removed,
			IDMode:         idMode,
			SkippedActive:  res.SkippedActive,
			SkippedMissing: res.SkippedMissing,
		}
	}
}

// AwaitIdleResultMsg carries the outcome of a session await-idle command.
// For the reply sink this arrives when the watcher FIRES (or the session
// stops) — potentially minutes after the command. For notify/board sinks it
// arrives immediately with Status=Armed.
type AwaitIdleResultMsg struct {
	TaskID       string
	Status       protocol.AwaitIdleStatus
	LastOutputAt uint64
	WatcherID    uint64
	// The leg that fired and what the session showed at decision time.
	FiredBy      protocol.AwaitIdleSignal
	Lifecycle    protocol.LifecycleState
	ProgramState protocol.ProgramState
	ProgramKind  protocol.ProgramKind
	Err          error
}

// DoAwaitIdle arms a one-shot idle watcher via the persistent client. ctx
// must be the long-lived app context, NOT a 10s round-trip timeout: the
// reply sink's response is deferred until the session actually goes idle.
func DoAwaitIdle(ctx context.Context, c *cli.Client, taskID string, thresholdMs uint32, sink protocol.AwaitSink, topic string, signal protocol.AwaitIdleSignal) tea.Cmd {
	return func() tea.Msg {
		resp, err := c.AwaitIdle(ctx, taskID, thresholdMs, sink, topic, signal)
		if err != nil {
			return AwaitIdleResultMsg{TaskID: taskID, Err: err}
		}
		return AwaitIdleResultMsg{TaskID: taskID, Status: resp.Status, LastOutputAt: resp.LastOutputAt, WatcherID: resp.WatcherId,
			FiredBy: resp.FiredBy, Lifecycle: resp.Lifecycle, ProgramState: resp.ProgramState, ProgramKind: resp.ProgramKind}
	}
}

// IdleWatcherListMsg carries a watcher listing. ToCmdresult marks the cmdline
// path, whose text belongs in the result pane — see ExecRunListMsg.
type IdleWatcherListMsg struct {
	Watchers    []protocol.AwaitIdleWatcherInfo
	Err         error
	ToCmdresult bool
}

// IdleWatcherKillMsg carries the outcome of one watcher kill.
type IdleWatcherKillMsg struct {
	WatcherID uint64
	Err       error
}

// DoIdleWatcherList fetches the armed watchers over the persistent client.
// only narrows them to one condition (each cmdline `ls` shows its own); nil
// keeps both, which is what the watcher modal shows.
func DoIdleWatcherList(c *cli.Client, taskFilter string, toCmdresult bool, only *protocol.AwaitCondition) tea.Cmd {
	return func() tea.Msg {
		if c == nil {
			return IdleWatcherListMsg{Err: fmt.Errorf("not connected to server"), ToCmdresult: toCmdresult}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ws, err := c.AwaitIdleListWith(ctx, taskFilter)
		if err == nil && only != nil {
			ws = cli.FilterWatchers(ws, *only)
		}
		return IdleWatcherListMsg{Watchers: ws, Err: err, ToCmdresult: toCmdresult}
	}
}

// ProgressClearMsg carries the outcome of emptying a task's progress line.
type ProgressClearMsg struct {
	TaskID string
	Status protocol.ProgressSetStatus
	Err    error
}

// DoProgressClear empties another task's progress line over the persistent
// client.
func DoProgressClear(c *cli.Client, taskID string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		resp, err := c.ProgressClear(ctx, taskID)
		if err != nil {
			return ProgressClearMsg{TaskID: taskID, Err: err}
		}
		return ProgressClearMsg{TaskID: taskID, Status: resp.Status}
	}
}

// AwaitProgressResultMsg carries the outcome of an await-progress arm: for
// the reply sink it arrives when the watcher fires, for notify/board at once
// with Status=Armed.
type AwaitProgressResultMsg struct {
	TaskID     string
	Status     protocol.AwaitProgressStatus
	Progress   string
	ProgressAt uint64
	WatcherID  uint64
	Err        error
}

// DoAwaitProgress arms a progress watcher via the persistent client. ctx must
// be the long-lived app context: the reply sink waits for the next write.
func DoAwaitProgress(ctx context.Context, c *cli.Client, taskID string, since uint64, sink protocol.AwaitSink, topic string) tea.Cmd {
	return func() tea.Msg {
		if c == nil {
			return AwaitProgressResultMsg{TaskID: taskID, Err: fmt.Errorf("not connected to server")}
		}
		resp, err := c.AwaitProgress(ctx, taskID, since, sink, topic)
		if err != nil {
			return AwaitProgressResultMsg{TaskID: taskID, Err: err}
		}
		return AwaitProgressResultMsg{TaskID: taskID, Status: resp.Status, Progress: string(resp.Progress),
			ProgressAt: resp.ProgressAt, WatcherID: resp.WatcherId}
	}
}

// DoIdleWatcherKill disarms one watcher by id.
func DoIdleWatcherKill(c *cli.Client, id uint64) tea.Cmd {
	return func() tea.Msg {
		if c == nil {
			return IdleWatcherKillMsg{WatcherID: id, Err: fmt.Errorf("not connected to server")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return IdleWatcherKillMsg{WatcherID: id, Err: c.AwaitIdleKillWith(ctx, id)}
	}
}

// RefreshSnapshot wraps (*cli.Client).SnapshotFinished with the SnapshotMsg
// envelope the TUI's update loop expects; finished is ListQuery's bound (the
// App's is snapshotFinished). The RoundTripTaskControl + decode lives in the
// cli package so the wasm bridge and other consumers can share it.
func RefreshSnapshot(c *cli.Client, finished uint32) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		lr, err := c.SnapshotFinished(ctx, finished)
		if err != nil {
			return SnapshotMsg{Err: err}
		}
		serverOrder, runnerOrders := cli.BuildOrders(lr)
		return SnapshotMsg{Runners: lr.Runners, Tasks: lr.Tasks, FinishedOmitted: lr.FinishedOmitted, RunnersWithheld: lr.RunnersWithheld(), RunnersLimited: lr.RunnersLimited(), ServerHost: cli.ServerHostReading(lr),
			ServerMaint: lr.ServerMaintenance(), ServerRev: cli.ServerRevisionStr(lr, 8), ServerRevDetail: cli.ServerRevisionDetail(lr),
			ServerBuild: serverBuildOf(lr), ServerOrder: serverOrder, RunnerOrders: runnerOrders}
	}
}

// SessionListMsg carries the result of a session ls command: a slice of
// interactive+detachable tasks, or an error if the snapshot failed.
type SessionListMsg struct {
	Tasks []protocol.TaskInfo
	Err   error
}

// DoSessionList fetches a snapshot and returns only interactive+detachable
// tasks in a SessionListMsg.
func DoSessionList(c *cli.Client) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		lr, err := c.Snapshot(ctx)
		if err != nil {
			return SessionListMsg{Err: err}
		}
		var sessions []protocol.TaskInfo
		for _, t := range lr.Tasks {
			if protocol.IsSessionKind(t.Kind) {
				sessions = append(sessions, t)
			}
		}
		return SessionListMsg{Tasks: sessions}
	}
}

// DoRecord runs one record verb and carries its text to the results pane.
func DoRecord(c *cli.Client, verbName string, fn func(ctx context.Context, c *cli.Client, out io.Writer) error, failLine ...func(error) string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var buf strings.Builder
		err := fn(ctx, c, &buf)
		msg := RecordResultMsg{Verb: verbName, Text: strings.TrimSpace(buf.String()), Err: err}
		if err != nil && len(failLine) > 0 {
			msg.Line = failLine[0](err)
		}
		return msg
	}
}

// RecordResultMsg carries a record verb's outcome to the results pane.
type RecordResultMsg struct {
	Verb string
	Text string
	Err  error
	// Line, when set, is the whole error line to show instead of
	// "<Verb> failed: <Err>" (schedule verbs name their target in it).
	Line string
}

// DoRecordList fetches a task's PTY records for the detail popup.
func DoRecordList(c *cli.Client, taskID string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rs, err := c.RecordList(ctx, taskID)
		return RecordListMsg{TaskID: taskID, Records: rs, Err: err}
	}
}

// DoTranscriptList fetches a task's agent sessions for the detail popup. The
// runner may take seconds (opencode answers through its own CLI), so the
// bound is wider than a record list's.
func DoTranscriptList(c *cli.Client, taskID string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		ss, note, err := c.TranscriptSessions(ctx, taskID)
		return TranscriptListMsg{TaskID: taskID, Sessions: ss, Note: note, Err: err}
	}
}

// DoTranscriptLastMessage reads a task's last assistant text for the detail
// popup (issue b3f4bca4).
func DoTranscriptLastMessage(c *cli.Client, taskID string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		m, err := cli.TranscriptLastMessage(ctx, c, taskID)
		return LastMessageMsg{TaskID: taskID, Message: m, Err: err}
	}
}

// DoTranscriptTiming reads where a task's newest session spent its time,
// for the detail popup (issue 8e590833).
func DoTranscriptTiming(c *cli.Client, taskID string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		t, err := cli.TranscriptTimingText(ctx, c, taskID)
		return TimingMsg{TaskID: taskID, Timing: t, Err: err}
	}
}

// TimingMsg carries a task's timing to the detail popup.
type TimingMsg struct {
	TaskID string
	Timing cli.TimingText
	Err    error
}

// DoTranscriptUsage reads the tokens a task used, for the detail popup
// (issue 4da8d0ab).
func DoTranscriptUsage(c *cli.Client, taskID string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		u, err := cli.TranscriptUsageText(ctx, c, taskID)
		return UsageMsg{TaskID: taskID, Usage: u, Err: err}
	}
}

// UsageMsg carries a task's token usage to the detail popup.
type UsageMsg struct {
	TaskID string
	Usage  cli.UsageText
	Err    error
}

// LastMessageMsg carries a task's last assistant text to the detail popup.
type LastMessageMsg struct {
	TaskID  string
	Message cli.LastMessage
	Err     error
}

// TranscriptListMsg carries a task's agent sessions to the detail popup; Note
// names the stores that could not be read.
type TranscriptListMsg struct {
	TaskID   string
	Sessions []protocol.TranscriptSession
	Note     string
	Err      error
}

// RecordListMsg carries a task's records to the detail popup.
type RecordListMsg struct {
	TaskID  string
	Records []protocol.RecordInfo
	Err     error
}

// serverBuildOf is the listing's server build, nil when it carries none.
func serverBuildOf(lr *protocol.ListResultBody) *protocol.RunnerBuild {
	if !lr.ServerBuildPresent() {
		return nil
	}
	return lr.ServerBuild()
}
