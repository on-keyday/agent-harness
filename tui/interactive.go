package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/workspace"
	"github.com/on-keyday/agent-harness/runner/protocol"
	agentexec "github.com/on-keyday/objtrsf/exec"
)

// InteractiveReadyMsg lands in the App's Update once OpenInteractive has
// allocated a task on the server, the splice is up, and the bidi stream is
// wrapped in a CommandExecutionStream. The Update handler reacts by
// returning execWithoutSuspend(&interactiveExec{...}) (suspend.go), which
// hands the terminal to the PTY shell WITHOUT stopping the Update loop.
type InteractiveReadyMsg struct {
	Stream *agentexec.CommandExecutionStream
	TaskID string
	Err    error

	// Render: the splice draws the session through a local terminal model
	// (cli.RemoteShell, --render / the grid's a) instead of passing it raw.
	Render bool

	// X11Display is the display number an X11 open used (0 for any other
	// open), set on success and on failure alike: the Ready handler releases
	// its reservation (pickX11Display) either way. The forward itself is in
	// App.activeForwards by then (DoOpenX11Session sends its Started first).
	X11Display int
	// X11Warn is non-empty when forwarding WITHOUT authentication (no cookie);
	// the Ready handler surfaces it as a status line (stderr would corrupt the
	// alt-screen). Non-x11 paths leave it "".
	X11Warn string
	// Retry re-issues this open pinned to a picked runner and agent. Set (by
	// withRetry) only on the paths that offer a picker — `S` and the r/R/u/U
	// resumes; nil elsewhere, which keeps an ambiguous answer a flat error.
	Retry pickerRetry
}

// withRetry stamps retry onto the InteractiveReadyMsg or SessionStartedMsg cmd
// produces, so an ambiguous answer to THIS request can be re-issued from the
// picker.
func withRetry(cmd tea.Cmd, retry pickerRetry) tea.Cmd {
	return func() tea.Msg {
		switch m := cmd().(type) {
		case InteractiveReadyMsg:
			m.Retry = retry
			return m
		case SessionStartedMsg:
			m.Retry = retry
			return m
		default:
			return m
		}
	}
}

// InteractiveDoneMsg lands after the handover returns — claude has exited or
// the user detached. App's Update logs the result and refreshes the tasks
// snapshot so the new Succeeded/Failed status shows up.
type InteractiveDoneMsg struct {
	TaskID string
	Err    error
	// EndReason is why the far side ended the session, from the End frame it
	// sent ahead of the close (e.g. a runner refusing to start it); empty for
	// a detach or a plain close.
	EndReason string
}

// DoOpenDetachableSession opens a new detachable interactive session (equivalent
// to `harness-cli session new`). The session persists after the TUI detaches and
// can be re-attached via DoAttachSession / `r` on a Detached task.
// extraArgs are forwarded verbatim to claude (appended after runner-global args).
// resumeTaskID may be "" for a fresh session, or a 32-hex task id to resume
// an existing terminal interactive task's worktree and branch.
// selOpts pins the runner; zero-value SelectorOpts selects any matching runner.
// auth carries RequestedCaps and the target scope; pass
// Authority{Caps: protocol.Capability_All} for the inherit-all behaviour.
// resumeCapsOverride, when true, signals the server to re-grant caps from
// the resumer's caps rather than keeping the persisted caps of the resumed task.
// Ignored (no-op) when resumeTaskID is empty (fresh session).
// openAttachedSession and openX11Session are the `session new` command line's
// attached opens, as variables so a test can see what a typed line hands them
// (final review I1: --record / --no-record were dropped on this path).
var (
	openAttachedSession = DoOpenDetachableSession
	openX11Session      = DoOpenX11Session
	// attachSession is every attach of an existing session (the grid, the
	// command line), for the same reason.
	attachSession = DoAttachSession
)

func DoOpenDetachableSession(c *cli.Client, repo string, selOpts cli.SelectorOpts, extraArgs []string, resumeTaskID string, auth Authority, resumeCapsOverride bool, resumeConversation bool, exact bool, agentProfile string, runMode cli.RunModeFlags, render bool) tea.Cmd {
	return func() tea.Msg {
		sel, err := cli.BuildSelector(selOpts)
		if err != nil {
			return InteractiveReadyMsg{Err: fmt.Errorf("selector: %w", err)}
		}
		stream, taskID, err := c.OpenInteractive(context.Background(), repo, auth.opts(sessionRequest{
			Selector: sel, ExtraArgs: extraArgs, ResumeTaskID: resumeTaskID,
			ResumeCapsOverride: resumeCapsOverride,
			ResumeConversation: resumeConversation, AgentProfile: agentProfile,
			ResumeExact: exact,
			RunMode:     runMode,
		}))
		return InteractiveReadyMsg{Stream: stream, TaskID: taskID, Err: err, Render: render}
	}
}

// resumeSelectorOpts returns the SelectorOpts the r/R resume keybinding
// should try first: pin to the runner the task last ran on (assignedTo) so
// that resume stays a single keypress even when other runners tie on the
// same repo's roots score. A zero-value assignedTo (task never assigned)
// falls back to the Any selector.
func resumeSelectorOpts(assignedTo protocol.RunnerID) cli.SelectorOpts {
	if assignedTo.IsZero() {
		return cli.SelectorOpts{}
	}
	return cli.SelectorOpts{Runner: assignedTo.Hex()}
}

// DoResumeSession resumes a terminal task into a new detachable session,
// preferring the runner it last ran on (assignedTo, from the task's
// AssignedTo field) over the default Any selector. This keeps the r/R
// keybinding a single keypress even when another runner ties on the same
// repo's roots score (which would otherwise make Any ambiguous). If that
// runner has since disconnected (e.g. restarted with a new RunnerID), or is
// connected but no longer serves the repo, the pinned attempt fails
// (cli.PinMissed) and this retries once with the Any selector.
func DoResumeSession(c *cli.Client, assignedTo protocol.RunnerID, extraArgs []string, resumeTaskID string, auth Authority, resumeCapsOverride bool, resumeConversation bool, exact bool, agentProfile string) tea.Cmd {
	return func() tea.Msg {
		stream, taskID, err := openResumeWithRetry(c, resumeSelectorOpts(assignedTo), sessionRequest{
			ExtraArgs: extraArgs, ResumeTaskID: resumeTaskID,
			ResumeCapsOverride: resumeCapsOverride,
			ResumeConversation: resumeConversation, AgentProfile: agentProfile,
			ResumeExact: exact,
		}, auth)
		return InteractiveReadyMsg{Stream: stream, TaskID: taskID, Err: err}
	}
}

// resumeStream is DoResumeStream, a variable so a test can see what r opens
// for an event-stream task without a server.
var resumeStream = DoResumeStream

// DoResumeStream resumes a finished event-stream task as an event stream and
// asks for its chat: the r/R/u/U of that kind, which has no terminal to hand
// over. selOpts pins the runner, with DoResumeSession's fallback when the pin
// is gone.
func DoResumeStream(c *cli.Client, selOpts cli.SelectorOpts, extraArgs []string, resumeTaskID string, auth Authority, resumeConversation bool, agentProfile string) tea.Cmd {
	return func() tea.Msg {
		_, taskID, err := openResumeWithRetry(c, selOpts, sessionRequest{
			ExtraArgs: extraArgs, ResumeTaskID: resumeTaskID,
			ResumeConversation: resumeConversation, AgentProfile: agentProfile,
			Kind: protocol.TaskKind_Stream, Detached: true,
		}, auth)
		return SessionStartedMsg{TaskID: taskID, Err: err, OpenChat: true}
	}
}

// openResumeWithRetry opens a resumed session with opts, retrying once with the
// Any selector when a PINNED attempt reports the runner is gone or does not
// serve the repo (cli.PinMissed). Extracted from
// DoResumeSession so the attaching and the detached resume paths cannot drift:
// the retry is the part that is easy to omit and expensive to miss, because a
// runner that restarted has a new RunnerID and the pin then always fails.
//
// req.Selector is filled in here; callers leave it zero.
func openResumeWithRetry(c *cli.Client, opts cli.SelectorOpts, req sessionRequest, auth Authority) (*agentexec.CommandExecutionStream, string, error) {
	sel, err := cli.BuildSelector(opts)
	if err != nil {
		return nil, "", fmt.Errorf("selector: %w", err)
	}
	req.Selector = sel
	// A detached resume gets no stream back; the retry is the same.
	open := func() (*agentexec.CommandExecutionStream, string, error) {
		if req.Detached {
			taskID, err := c.OpenDetached(context.Background(), "", auth.opts(req))
			return nil, taskID, err
		}
		return c.OpenInteractive(context.Background(), "", auth.opts(req))
	}
	stream, taskID, err := open()
	if opts.Runner != "" && cli.PinMissed(err) {
		sel, err = cli.BuildSelector(cli.SelectorOpts{})
		if err != nil {
			return nil, "", fmt.Errorf("selector: %w", err)
		}
		req.Selector = sel
		stream, taskID, err = open()
	}
	return stream, taskID, err
}

// withResumeRetry calls open with opts and, when retry is set, retries the
// two refusals a person pressing r again would get past by hand:
//
//   - the pin could not place it (cli.PinMissed: the runner is gone, or no
//     longer serves the repo): once more with the Any selector, the rule
//     openResumeWithRetry applies — a runner that restarted has a new
//     RunnerID;
//   - the previous run is still stopping on its runner
//     (cli.ErrResumeNotTerminal, "retry in a few seconds"): D resumes the
//     moment its cancel shows the task finished, which is before the runner
//     has let go. pause(attempt) waits before the next try and reports false
//     to give up, which returns that refusal.
//
// Any other error returns at once.
func withResumeRetry(opts cli.SelectorOpts, retry bool, open func(cli.SelectorOpts) error, pause func(attempt int) bool) error {
	err := open(opts)
	for attempt := 1; retry && err != nil; attempt++ {
		switch {
		case opts.Runner != "" && cli.PinMissed(err):
			opts = cli.SelectorOpts{}
		case errors.Is(err, cli.ErrResumeNotTerminal):
			if !pause(attempt) {
				return err
			}
		default:
			return err
		}
		err = open(opts)
	}
	return err
}

// resumeStoppingPause is D's pause between tries while the previous run is
// still stopping: one second, for at most resumeStoppingWait in all.
const resumeStoppingWait = 20 * time.Second

func resumeStoppingPause(attempt int) bool {
	if time.Duration(attempt)*time.Second > resumeStoppingWait {
		return false
	}
	time.Sleep(time.Second)
	return true
}

// workspaceResumeOpts picks the selector for a workspace resume: the task's own
// runner for `runner = assigned`, the Any selector for `runner = any`. Same
// split as r/R versus u/U.
func workspaceResumeOpts(assignedTo protocol.RunnerID, unpinned bool) cli.SelectorOpts {
	if unpinned {
		return cli.SelectorOpts{}
	}
	return resumeSelectorOpts(assignedTo)
}

// DoResumeSessionDetached resumes a terminal task into a detachable session
// without attaching to it, so nothing takes over the operator's terminal. This is what a workspace apply uses: the screen is restored by the
// grid, not by a handover.
//
// req is built by workspaceResumeRequest; req.RunMode.Prompt, when non-empty,
// is the resumed session's initial prompt (the workspace's `resume-prompt`).
// It rides cli.SessionOpts.Prompt, so the runner puts it into the profile's
// {prompt} token and nowhere else: a profile with no such token refuses the
// open rather than typing the text.
func DoResumeSessionDetached(c *cli.Client, assignedTo protocol.RunnerID, unpinned bool, req sessionRequest, auth Authority) tea.Cmd {
	return func() tea.Msg {
		req.Detached = true
		_, taskID, err := openResumeWithRetry(c, workspaceResumeOpts(assignedTo, unpinned), req, auth)
		if err != nil {
			return SessionStartedMsg{Err: err}
		}
		return SessionStartedMsg{TaskID: taskID}
	}
}

// workspacePromptRefused reports whether the task's last run was refused for
// having a prompt its profile cannot take: the runner ends it with an
// ErrorMessage "prompt_unsupported: …" (protocol.PromptUnsupportedCode). That
// recorded reason, not an agent name, is how a resume learns the profile takes
// no prompt — so a bash/cmd task is resumed once with the note, refused, and
// the next apply resumes it plainly.
func workspacePromptRefused(info *protocol.TaskInfo) bool {
	return info != nil && bytes.HasPrefix(info.ErrorMessage, []byte(protocol.PromptUnsupportedCode+":"))
}

// workspaceResumeRequest is the request a workspace apply resumes decl's task
// with. Both must be non-zero for the size to take effect: nobody attaches to
// this session, so the TUI's own terminal is the only size proxy there is — the
// same reasoning DoStartDetachedSession records.
func workspaceResumeRequest(info *protocol.TaskInfo, decl workspace.Task, size TermSize) sessionRequest {
	prompt := decl.ResumePrompt
	if workspacePromptRefused(info) {
		prompt = ""
	}
	return sessionRequest{
		Kind:               resumeKind(info),
		ExtraArgs:          resumeArgs(info, string(info.AgentProfile)),
		ResumeTaskID:       decl.ID,
		ResumeConversation: decl.Resume == workspace.ResumeContinue,
		AgentProfile:       string(info.AgentProfile),
		InitialRows:        size.Rows, InitialCols: size.Cols,
		RunMode: cli.RunModeFlags{Prompt: prompt},
	}
}

// DoOpenX11Session opens a new detachable interactive session with X11
// forwarding (equivalent to `harness-cli session new --x11`). It mirrors
// DoOpenDetachableSession and then opens the -R forward (runner
// 127.0.0.1:6000+displayN -> the client's local X server) as a ForwardX11
// entry of the App's forward registry, under registry id forwardID. The
// forward is the registry's, not the attach's: a detach leaves it running, and
// it stops when the runner closes it (task ended), when it is killed from the
// forwards pane, or when the TUI exits. Started is sent before the serve
// goroutine runs, as DoStartRemoteForward does, so a fast stop cannot arrive
// first. A forward that fails to open is reported and the session is handed
// over anyway: the session exists, only its X is missing.
// program MUST be App's *tea.Program. The returned InteractiveReadyMsg
// carries X11Display (released by the Ready handler) and X11Warn (non-empty
// => forwarding without authentication).
// resumeCapsOverride, when true, signals the server to re-grant caps from
// the resumer's caps rather than keeping the persisted caps of the resumed task.
// Ignored (no-op) when resumeTaskID is empty (fresh session).
//
// retryResume retries what a person pressing r again would get past by hand
// (withResumeRetry): a pinned runner that is gone, and a previous run still
// stopping on its runner. Only D's resume asks for it; a typed --runner is
// never widened and a typed open answers at once. The retry happens inside
// this cmd, off the UI loop, so the display reservation lasts until the one
// InteractiveReadyMsg that ends it.
func DoOpenX11Session(c *cli.Client, repo string, selOpts cli.SelectorOpts, retryResume bool, extraArgs []string, resumeTaskID string, displayN int, forwardID int, program *tea.Program, auth Authority, resumeCapsOverride bool, resumeConversation bool, exact bool, agentProfile string, runMode cli.RunModeFlags, render bool) tea.Cmd {
	return func() tea.Msg {
		var (
			stream *agentexec.CommandExecutionStream
			taskID string
			sp     cli.RemoteForwardSpec
			warn   string
		)
		err := withResumeRetry(selOpts, retryResume, func(o cli.SelectorOpts) error {
			sel, err := cli.BuildSelector(o)
			if err != nil {
				return fmt.Errorf("selector: %w", err)
			}
			stream, taskID, sp, warn, err = c.OpenInteractiveX11(context.Background(), repo, auth.opts(sessionRequest{
				Selector: sel, ExtraArgs: extraArgs, ResumeTaskID: resumeTaskID,
				ResumeCapsOverride: resumeCapsOverride,
				ResumeConversation: resumeConversation, AgentProfile: agentProfile,
				ResumeExact: exact,
				RunMode:     runMode,
			}), displayN)
			return err
		}, resumeStoppingPause)
		if err != nil {
			return InteractiveReadyMsg{Stream: stream, TaskID: taskID, X11Display: displayN, Err: err}
		}
		ctx, cancel := context.WithCancel(context.Background())
		ctrl, fid, err := c.OpenRemoteForward(ctx, taskID, sp)
		if err != nil {
			cancel()
			program.Send(PortForwardStatusMsg{Line: forwardFailLine(taskID, fmt.Errorf("x11: %w", err))})
		} else {
			program.Send(PortForwardStartedMsg{ID: forwardID, TaskID: taskID, Direction: ForwardX11,
				Spec:   fmt.Sprintf(":%d -> %s", displayN, os.Getenv("DISPLAY")),
				Cancel: cancel, ForwardID: fid, X11Display: displayN})
			go func() {
				c.ServeRemoteForward(ctx, sp, ctrl, fid, forwardStatusLogf(ctx, program))
				program.Send(PortForwardStoppedMsg{ID: forwardID, TaskID: taskID})
			}()
		}
		return InteractiveReadyMsg{Stream: stream, TaskID: taskID, X11Display: displayN, X11Warn: warn, Render: render}
	}
}

// DoAttachSession re-attaches to an existing detachable interactive task. It
// calls client.AttachSession with the given mode, then posts InteractiveReadyMsg
// so the existing handover path in App.Update can run the PTY splice
// (the same flow as DoOpenDetachableSession).
// Use protocol.AttachMode_Control for normal reattach (read/write) and
// protocol.AttachMode_View for a read-only observer attach.
//
// r is the replay asked for (App.replayFor, or the command line's
// --no-scrollback).
// render draws the session through a local terminal model (cli.RemoteShell).
func DoAttachSession(c *cli.Client, taskIDHex string, mode protocol.AttachMode, r cli.Replay, render bool) tea.Cmd {
	return func() tea.Msg {
		stream, _, kind, err := c.AttachSessionWithReplay(context.Background(), taskIDHex, mode, r)
		if err != nil {
			return InteractiveReadyMsg{Err: fmt.Errorf("attach session: %w", err)}
		}
		// The handover path splices the TERMINAL to this stream, which for an
		// event-stream task would paint raw NDJSON. The keybinding routes are
		// already IsPTYKind-gated at the row; this catches the cmdline route
		// (`session attach <id>`), where the kind is only known from the
		// response. The chat (r on the task) follows and drives this kind.
		if kind == protocol.TaskKind_Stream {
			_ = stream.Close()
			return InteractiveReadyMsg{Err: fmt.Errorf("attach session: task %s is an event-stream session (no terminal): open its chat (r on the task, or `session stream attach`)", taskIDHex)}
		}
		return InteractiveReadyMsg{Stream: stream, TaskID: taskIDHex, Render: render}
	}
}

// SessionStartedMsg is the result of `session new --detach`.
// On success TaskID holds the new task's hex id. On failure Err is non-nil.
type SessionStartedMsg struct {
	TaskID string
	Err    error
	// OpenChat: show the started session's chat (a one-key resume of an
	// event-stream task), as a terminal resume shows its terminal.
	OpenChat bool
	// Retry re-issues this start pinned to a picked runner and agent. Set
	// (by startDetachedWithRetry) only on the starts that offer a picker — the
	// `s` popup and the command line's `session new -d`; nil elsewhere (the
	// background form, a workspace resume), which keeps an ambiguous answer a
	// flat error.
	Retry pickerRetry
}

// TermSize is the initial PTY size handed to a detached session start. A named
// type rather than two bare uint16 parameters: rows and cols are the classic
// transposition pair, and DoStartDetachedSession's argument list is long enough
// that a silent swap would survive review.
type TermSize struct{ Rows, Cols uint16 }

// startDetachedSession is DoStartDetachedSession, a variable so a test can
// see what the `s` popup opens without a server.
var startDetachedSession = DoStartDetachedSession

// startDetachedWithRetry is startDetachedSession whose result carries a Retry
// re-issuing the same start — run mode (--oneshot, the prompt) included —
// pinned to the runner and agent picked from an ambiguous answer.
func startDetachedWithRetry(c *cli.Client, repo string, selOpts cli.SelectorOpts, extraArgs []string, resumeTaskID string, auth Authority, resumeCapsOverride bool, resumeConversation bool, exact bool, agentProfile string, size TermSize, eventStream bool, runMode cli.RunModeFlags) tea.Cmd {
	return withRetry(startDetachedSession(c, repo, selOpts, extraArgs, resumeTaskID, auth, resumeCapsOverride, resumeConversation, exact, agentProfile, size, eventStream, runMode),
		func(c *cli.Client, sel cli.SelectorOpts, agent string) tea.Cmd {
			return startDetachedSession(c, repo, sel, extraArgs, resumeTaskID, auth, resumeCapsOverride, resumeConversation, exact, agent, size, eventStream, runMode)
		})
}

// DoStartDetachedSession opens a detachable interactive session without
// attaching to it, and returns SessionStartedMsg with the task id.
// Equivalent to `harness-cli session new -d`.
// selOpts pins the runner; zero-value SelectorOpts selects any matching runner.
// auth carries RequestedCaps and the target scope; pass
// Authority{Caps: protocol.Capability_All} for the inherit-all behaviour.
// resumeCapsOverride, when true, signals the server to re-grant caps from
// the resumer's caps rather than keeping the persisted caps of the resumed task.
// Ignored (no-op) when resumeTaskID is empty (fresh session).
// eventStream opens the session as TaskKind_Stream (`session new --stream -d`):
// the runner spawns the profile's stream adapter, and the TUI drives it from
// the chat view (r/R on the task) rather than a terminal splice. The initial size is still sent — the runner ignores it for
// this kind (no PTY exists to size).
func DoStartDetachedSession(c *cli.Client, repo string, selOpts cli.SelectorOpts, extraArgs []string, resumeTaskID string, auth Authority, resumeCapsOverride bool, resumeConversation bool, exact bool, agentProfile string, size TermSize, eventStream bool, runMode cli.RunModeFlags) tea.Cmd {
	return func() tea.Msg {
		sel, err := cli.BuildSelector(selOpts)
		if err != nil {
			return SessionStartedMsg{Err: fmt.Errorf("selector: %w", err)}
		}
		kind := protocol.TaskKind_Interactive
		if eventStream {
			kind = protocol.TaskKind_Stream
		}
		taskID, err := c.OpenDetached(context.Background(), repo, auth.opts(sessionRequest{
			Selector: sel, ExtraArgs: extraArgs, ResumeTaskID: resumeTaskID,
			ResumeCapsOverride: resumeCapsOverride,
			ResumeConversation: resumeConversation, AgentProfile: agentProfile,
			ResumeExact: exact,
			// Nobody will attach to this session, so this is its only chance to
			// get a PTY size at all; the TUI's own terminal is the best proxy
			// available. Without it the session sits at 0x0 and a full-screen
			// TUI inside it paints nothing.
			InitialRows: size.Rows, InitialCols: size.Cols,
			Kind:    kind,
			RunMode: runMode,
		}))
		if err != nil {
			return SessionStartedMsg{Err: err}
		}
		return SessionStartedMsg{TaskID: taskID}
	}
}

// interactiveExec adapts CommandExecutionStream.RemoteShell to bubbletea's
// ExecCommand interface. SetStdin/Stdout/Stderr are no-ops because
// RemoteShell uses os.Stdin / os.Stdout directly (the terminal has already
// been released by the time Run is called; see suspend.go).
type interactiveExec struct {
	stream *agentexec.CommandExecutionStream
	render bool // cli.RemoteShell's
	// endReason is why the far side ended the session (cli.AttachEndReason),
	// read in Run before the stream is closed — closing it cuts off the read
	// side the End frame may still be waiting on.
	endReason string
}

func (e *interactiveExec) SetStdin(io.Reader)  {}
func (e *interactiveExec) SetStdout(io.Writer) {}
func (e *interactiveExec) SetStderr(io.Writer) {}

func (e *interactiveExec) Run() error {
	defer e.stream.Close()
	// RemoteShell resets this terminal's screen and input modes before it
	// returns, which matters most here: the attach may have turned mouse
	// reporting or bracketed paste on, bubbletea re-establishes its own modes
	// on resume and cannot fight that, and leaving them set would feed the
	// resumed UI events it never asked for.
	err := cli.RemoteShell(e.stream, e.render)
	if reason, ok := cli.AttachEndReason(e.stream, err); ok {
		// The reason replaces the send error the closed stream caused.
		e.endReason, err = reason, nil
	}
	return err
}
