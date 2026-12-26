package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	agentexec "github.com/on-keyday/objtrsf/exec"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// ExecRunOpts carries the caller's three ends.
//
// A nil Stdin closes the child's stdin immediately, which is what a
// non-interactive caller wants: a child that reads stdin then gets EOF rather
// than hanging forever on a pipe nobody will write to.
type ExecRunOpts struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer

	// OnStarted, if set, is called once with the server-assigned exec id as
	// soon as the request is accepted — before any output arrives.
	//
	// It exists for a caller whose OWN caller can leave while the command runs.
	// The ssh gateway is that shape: one ssh client going away is not the
	// gateway's harness connection going away, so the server's
	// DropExecRunsForConn never fires for it, and naming the id is the only way
	// left to reach the command. A caller that lives exactly as long as its
	// connection (the CLI, the TUI, the WebUI) needs none of this.
	OnStarted func(execID uint64)

	// ShellLine hands the runner ONE command line for its own shell to
	// interpret, instead of an argv to exec directly. argv must then hold
	// exactly one element.
	//
	// For a caller that cannot know what shell the far side has. The ssh
	// gateway is the case: `ssh host cmd` gives it one opaque string, there is
	// no human to ask, and it hard-coded `sh -c` — which fails on a stock
	// Windows runner. A caller that builds its own argv should keep doing that:
	// the words then reach the child untouched, with no shell to re-interpret
	// a quote.
	ShellLine bool

	// SshdParent asks the runner to give the command line a parent process
	// NAMED sshd. Wired on Windows only — elsewhere the runner refuses, rather
	// than quietly running the command without it and reporting success.
	//
	// For a client that decides whether it is talking to a real SSH server by
	// walking its own ancestry and comparing process names, which is what VS
	// Code Remote-SSH's Windows bootstrap does before it will do anything else.
	// Needs ShellLine: what it renames is the shell, and there is no shell to
	// rename when the caller supplied its own argv.
	SshdParent bool

	// Pty runs the child under a pseudo-terminal on the runner: its stdin,
	// stdout and stderr are the terminal, so everything arrives on Stdout and
	// nothing on Stderr. Needs Stdin (or Terminal) — a terminal child reads the
	// terminal. For `ssh -t host cmd` through the gateway and `exec -t`.
	Pty bool

	// Term becomes the child's TERM. Needs Pty; empty leaves the environment's
	// TERM alone. protocol.ValidateExecTerm is the rule.
	Term string

	// The PTY's size, sent as the first TerminalWindowSize control frame once
	// the data stream is open — the way an interactive session is sized
	// (applyInitialWindowSize). Both rows and cols, or nothing: the child then
	// runs at the PTY's creation size until a resize.
	InitialRows, InitialCols, InitialWidthPx, InitialHeightPx uint16

	// OnResizer, if set with Pty, is called once with a function that resizes
	// the PTY, after the initial size has been sent. The ssh gateway forwards
	// window-change through it.
	OnResizer func(resize func(rows, cols, widthPx, heightPx uint16) error)

	// Terminal hands the stream to THIS process's terminal instead of
	// Stdin/Stdout/Stderr: raw mode, the local size and its changes, and the
	// terminal reset on the way out (objtrsf RemoteShell). Needs Pty. Ctrl+]
	// ends the exec — RemoteShell's detach key half-closes the stream and the
	// child is hung up. For `exec -t`.
	Terminal bool

	// Host runs the command on the runner's host as the runner's user, which
	// needs exec_host instead of exec_run (exec-place spec P1). Without it the
	// command runs where the task's agent runs: inside its sandbox when its
	// agent profile is isolated, on the host when it is not.
	Host bool

	// Action runs a server-defined action instead of argv, which must then
	// be empty (grant conditions spec C8). The server resolves it, and runs it
	// with no shell, PTY or stdin whatever else is set here (C17), so those
	// options are refused beside it. Build it with ActionInvocationFor.
	Action *protocol.ActionInvocation
}

// ExecRun runs argv in the task's worktree as its own process and blocks until
// it ends, copying stdout and stderr to opts as they arrive — SEPARATELY, which
// is the whole point of this verb versus `session exec`.
//
// The outcome arrives on a second stream rather than in the frame protocol:
// that protocol has no exit shape, and it is pre-trsf legacy where sideband
// belongs in its own trsf stream.
func (c *Client) ExecRun(ctx context.Context, taskIDHex string, argv []string, opts ExecRunOpts) (ExecRunResult, error) {
	tid, err := parseTaskIDHex(taskIDHex)
	if err != nil {
		return ExecRunResult{}, fmt.Errorf("exec: parse task id: %w", err)
	}
	if opts.Action != nil {
		if len(argv) != 0 {
			return ExecRunResult{}, errors.New("exec: an action is the whole command; give it or an argv, not both")
		}
		if opts.ShellLine || opts.SshdParent || opts.Pty || opts.Terminal || opts.Stdin != nil {
			return ExecRunResult{}, errors.New("exec: an action runs with no shell, terminal or stdin (the server forces it)")
		}
	} else if len(argv) == 0 {
		return ExecRunResult{}, errors.New("exec: empty command")
	}
	if opts.ShellLine && len(argv) != 1 {
		return ExecRunResult{}, fmt.Errorf("exec: ShellLine needs exactly one argv element, got %d", len(argv))
	}
	// Refused here rather than on the runner, because the runner cannot tell the
	// two cases apart: a caller that asked for a named parent and supplied its
	// own argv has asked for something with no shell in it to rename, and a
	// runner that received both would have to guess which one the caller meant.
	if opts.SshdParent && !opts.ShellLine {
		return ExecRunResult{}, errors.New("exec: SshdParent needs ShellLine — what it renames is the shell")
	}
	// Refused here, before anything is sent, for the same reason as the
	// SshdParent check: each is a combination the caller cannot have meant, and
	// the runner would refuse it anyway with less to say about why.
	if opts.Terminal && !opts.Pty {
		return ExecRunResult{}, errors.New("exec: Terminal needs Pty — the local terminal is handed to a PTY child")
	}
	if opts.Pty && opts.Stdin == nil && !opts.Terminal {
		return ExecRunResult{}, errors.New("exec: Pty needs Stdin — a terminal child reads the terminal")
	}
	if opts.Term != "" && !opts.Pty {
		return ExecRunResult{}, errors.New("exec: Term needs Pty — TERM is applied only to a terminal")
	}
	if err := protocol.ValidateExecTerm(opts.Term); err != nil {
		return ExecRunResult{}, fmt.Errorf("exec: %w", err)
	}
	execBody := execRunBody(argv, opts)
	bodyBytes, err := execBody.EncodeCopy(nil)
	if err != nil {
		return ExecRunResult{}, fmt.Errorf("exec: encode command: %w", err)
	}
	// The command rides a stream, not the request: an argv has no bound that
	// fits one UDP datagram, and an over-sized control message is dropped with
	// no error at either end — which is how Zed's remote terminal hung.
	tr, err := c.TaskControlWithPayload(ctx, func(streamID uint64) (*protocol.TaskControlRequest, error) {
		env := protocol.ExecRunRequest{TaskId: tid, PayloadStreamId: streamID}
		env.SetShellLine(opts.ShellLine)
		env.SetSshdParent(opts.SshdParent)
		env.SetStdinEnabled(opts.Stdin != nil || opts.Terminal)
		env.SetPty(opts.Pty)
		env.SetHost(opts.Host)
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenExecRun}}
		req.SetOpenExecRun(env)
		return req, nil
	}, bodyBytes)
	if err == nil {
		err = tr.Err
	}
	resp := tr.Resp
	if err != nil {
		return ExecRunResult{}, err
	}
	if resp == nil {
		return ExecRunResult{}, errors.New("exec: no response from the server")
	}
	r := resp.OpenExecRun()
	if r == nil {
		return ExecRunResult{}, fmt.Errorf("exec: expected OpenExecRun response, got kind=%v", resp.Kind)
	}
	if err := execRunStatusError(taskIDHex, r.Status); err != nil {
		return ExecRunResult{}, err
	}
	if opts.OnStarted != nil {
		opts.OnStarted(r.ExecId)
	}

	data := peer.WaitForBidirectionalStream(ctx, c.Transport(), trsf.StreamID(r.DataStreamId))
	if data == nil {
		return ExecRunResult{}, fmt.Errorf("exec: data stream %d not visible", r.DataStreamId)
	}
	defer data.CloseBoth()

	stream := agentexec.NewCommandExecutionStream(data)
	if opts.Pty && !opts.Terminal {
		// RemoteShell sizes the PTY itself in Terminal mode, from the local
		// terminal, so the explicit size is for the other callers only.
		if err := execInitialSize(stream, opts); err != nil {
			return ExecRunResult{}, fmt.Errorf("exec: initial window size: %w", err)
		}
		if opts.OnResizer != nil {
			opts.OnResizer(stream.SetTerminalWindowSize)
		}
	}
	if opts.Terminal {
		// RemoteShell owns the local terminal until the child's output ends
		// (or Ctrl+] half-closes the stream and the child is hung up); the
		// outcome is then read below exactly as for a pipe exec.
		if err := execRemoteShell(stream); err != nil {
			return ExecRunResult{}, fmt.Errorf("exec: terminal: %w", err)
		}
	} else {
		// Both output pumps must be drained: an undrained demux side backpressures
		// the stream, and the child would stall part-way through its output.
		done := make(chan struct{}, 2)
		go func() { defer func() { done <- struct{}{} }(); copyIfSet(opts.Stdout, stream.Stdout()) }()
		go func() { defer func() { done <- struct{}{} }(); copyIfSet(opts.Stderr, stream.Stderr()) }()
		// The child's stdin is closed when the caller's runs out — or IMMEDIATELY
		// when there is no caller stdin at all. Closing writes the 0-length Stdin
		// frame the executor reads as "close the child's stdin"; without it the
		// child holds a pipe nobody will ever write to.
		//
		// The no-stdin case is not hypothetical politeness. The TUI and the WebUI
		// pass no Stdin, and `exec <task> -- bash` from either hung forever with the
		// shell waiting on an EOF that was never coming — measured against a live
		// runner, the child still alive minutes later.
		//
		// A CURRENT runner needs none of this: stdin_enabled=0 makes it give the
		// child /dev/null, which is strictly better (no window in which stdin is
		// open and empty). This close stays as the cover for a runner that predates
		// that — the deployment order is server first, THEN runners, so a new client
		// against an old runner is a state the fleet passes through. The runner
		// drops a 0-length frame silently for exactly this reason.
		closeChildStdin := func(w io.Writer) {
			if cl, ok := w.(io.Closer); ok {
				_ = cl.Close()
			}
		}
		if opts.Stdin != nil {
			go func() {
				w := stream.Stdin()
				_, _ = io.Copy(w, opts.Stdin)
				closeChildStdin(w)
			}()
		} else {
			closeChildStdin(stream.Stdin())
		}

		// Cancellation has to reach the PUMPS. They block on the stream, not on ctx,
		// so a cancelled context alone leaves this call parked for the whole life of
		// the command — which is what "Ctrl-C does not stop it" looked like: the
		// interrupt handler printed, the process stayed, and the child ran on.
		// Returning here runs the deferred CloseBoth, which ends both pumps; the
		// caller's connection close is what then stops the child server-side.
		finished := make(chan struct{})
		go func() {
			<-done
			<-done
			close(finished)
		}()
		select {
		case <-finished:
		case <-ctx.Done():
			return ExecRunResult{}, ctx.Err()
		}
	}

	// The outcome stream is looked up HERE, not before the pumps: it carries
	// nothing until the exec ends, and a stream with no bytes on it yet is not
	// resolvable, so waiting for it up front would time out on every exec that
	// outlives the lookup deadline — which is all of them.
	//
	// A RECEIVE stream, read the way ExecRunListWith reads its rows. The server
	// makes it unidirectional on purpose; see handleOpenExecRun.
	ctrl := waitForReceiveStream(ctx, c.Transport(), trsf.StreamID(r.ControlStreamId))
	if ctrl == nil {
		return ExecRunResult{}, fmt.Errorf("exec: outcome stream %d never arrived", r.ControlStreamId)
	}

	// It carries exactly one ExecEvent and then EOFs; the EOF is what says the
	// outcome is complete.
	var raw []byte
	for {
		if err := ctx.Err(); err != nil {
			return ExecRunResult{}, err
		}
		chunk, eof, rerr := ctrl.ReadDirect(64 * 1024)
		if rerr != nil {
			return ExecRunResult{}, fmt.Errorf("exec: read outcome: %w", rerr)
		}
		raw = append(raw, chunk...)
		if eof {
			break
		}
	}

	var ev protocol.ExecEvent
	if derr := ev.DecodeExactCopy(raw); derr != nil {
		return ExecRunResult{}, fmt.Errorf("exec: decode outcome: %w", derr)
	}
	return ExecRunResult{ExitCode: ev.ExitCode, Kind: ev.Kind, Detail: string(ev.Detail)}, nil
}

// execInitialSize sends the PTY's first size, or nothing. Both-or-nothing for
// applyInitialWindowSize's reason; nothing at all for a pipe exec, which has
// no terminal to size.
func execInitialSize(s windowSizeSetter, opts ExecRunOpts) error {
	if !opts.Pty || opts.InitialRows == 0 || opts.InitialCols == 0 {
		return nil
	}
	return s.SetTerminalWindowSize(opts.InitialRows, opts.InitialCols, opts.InitialWidthPx, opts.InitialHeightPx)
}

// copyIfSet drains src even when the caller wants nothing written, because an
// undrained side backpressures the whole stream.
func copyIfSet(dst io.Writer, src io.Reader) {
	if dst == nil {
		dst = io.Discard
	}
	_, _ = io.Copy(dst, src)
}

// ExecRunListWith reports the running execs this caller can see.
func (c *Client) ExecRunListWith(ctx context.Context, taskFilter string) ([]protocol.ExecRunInfo, error) {
	var q protocol.ExecRunListRequest
	if taskFilter != "" {
		tid, err := parseTaskIDHex(taskFilter)
		if err != nil {
			return nil, fmt.Errorf("exec ls: parse task id: %w", err)
		}
		q.TaskFilter = tid
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ExecRunList}}
	req.SetExecRunList(q)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	lr := resp.ExecRunList()
	if lr == nil {
		return nil, fmt.Errorf("exec ls: expected ExecRunList response, got kind=%v", resp.Kind)
	}
	if lr.StreamId == 0 {
		return nil, errors.New("exec ls: server returned no stream id (could not allocate)")
	}
	st := waitForReceiveStream(ctx, c.Transport(), trsf.StreamID(lr.StreamId))
	if st == nil {
		return nil, fmt.Errorf("exec ls: stream %d not visible after response", lr.StreamId)
	}
	var raw []byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, eof, rerr := st.ReadDirect(64 * 1024)
		if rerr != nil {
			return nil, fmt.Errorf("exec ls: read: %w", rerr)
		}
		raw = append(raw, data...)
		if eof {
			break
		}
	}
	var body protocol.ExecRunListBody
	if derr := body.DecodeExactCopy(raw); derr != nil {
		return nil, fmt.Errorf("exec ls: decode: %w", derr)
	}
	return body.Execs, nil
}

// ExecRunList is the short-lived-CLI form of ExecRunListWith.
func ExecRunList(ctx context.Context, peerCID objproto.ConnectionID, taskFilter string) ([]protocol.ExecRunInfo, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.ExecRunListWith(ctx, taskFilter)
}

// ExecRunKillWith stops one running exec by id.
func (c *Client) ExecRunKillWith(ctx context.Context, id uint64) error {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ExecRunKill}}
	req.SetExecRunKill(protocol.ExecRunKillRequest{ExecId: id})
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return err
	}
	kr := resp.ExecRunKill()
	if kr == nil {
		return fmt.Errorf("exec kill: expected ExecRunKill response, got kind=%v", resp.Kind)
	}
	switch kr.Status {
	case protocol.ExecRunStatus_Ok:
		return nil
	case protocol.ExecRunStatus_NotFound:
		// Covers "no such exec" AND "outside your scope", deliberately: an
		// invisible id must not become an existence oracle.
		return fmt.Errorf("exec kill: no such exec %d", id)
	default:
		return fmt.Errorf("exec kill: %s", kr.Status.String())
	}
}

// ExecRunKill is the short-lived-CLI form of ExecRunKillWith.
func ExecRunKill(ctx context.Context, peerCID objproto.ConnectionID, id uint64) error {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.ExecRunKillWith(ctx, id)
}

// ExecRunResult is how one exec ended.
type ExecRunResult struct {
	// ExitCode is the child's own for Kind==exited, and -1 otherwise — a death
	// by signal has no exit code, and inventing 127 would be a shell's
	// convention applied where there is no shell.
	ExitCode int32
	Kind     protocol.ExecEventKind
	Detail   string
}

// buildExecArgv wraps a command line for the wire, one element per argument.
func buildExecArgv(argv []string) protocol.ExecArgv {
	var out protocol.ExecArgv
	for _, a := range argv {
		var e protocol.ExecArg
		e.SetArg([]byte(a))
		out.Argv = append(out.Argv, e)
	}
	out.ArgvLen = uint16(len(out.Argv))
	return out
}

// ExecArgvStrings unwraps a wire argv back to a plain command line.
func ExecArgvStrings(a protocol.ExecArgv) []string {
	out := make([]string, 0, len(a.Argv))
	for i := range a.Argv {
		out = append(out, string(a.Argv[i].Arg))
	}
	return out
}

func execRunStatusError(taskID string, st protocol.ExecRunStatus) error {
	switch st {
	case protocol.ExecRunStatus_Ok:
		return nil
	case protocol.ExecRunStatus_NotFound:
		return fmt.Errorf("exec: task %q not found (pruned, wrong id, or outside your scope)", taskID)
	case protocol.ExecRunStatus_NoWorktree:
		return fmt.Errorf("exec: task %q has no worktree to run in — it ended clean and its tree was removed (a task that ended with uncommitted work keeps one)", taskID)
	case protocol.ExecRunStatus_RunnerUnreachable:
		return fmt.Errorf("exec: the runner hosting task %q is not connected", taskID)
	case protocol.ExecRunStatus_EmptyArgv:
		return errors.New("exec: empty command")
	case protocol.ExecRunStatus_Denied:
		return errors.New("exec: denied (needs the exec_run capability)")
	case protocol.ExecRunStatus_BodyTooLarge:
		return errors.New("exec: command too large (the server reads at most 2 MiB)")
	case protocol.ExecRunStatus_BadBody:
		return errors.New("exec: the server could not read the command")
	case protocol.ExecRunStatus_NoSuchAction:
		return errors.New("exec: no such action (deleted, or never defined; `action ls` lists them)")
	case protocol.ExecRunStatus_BadActionValues:
		return errors.New("exec: the server refused the action's values: it was edited after this command read it (`action ls` shows its current params)")
	case protocol.ExecRunStatus_TaskEnded:
		return fmt.Errorf("exec: task %q is not running: exec_run reaches a task only while it runs; exec --host runs in its worktree on the runner's host (needs exec_host)", taskID)
	case protocol.ExecRunStatus_OutsideCondition:
		return fmt.Errorf("exec: task %q is in your exec_run reach, but your grant condition does not admit this; an ActionSet grant runs only the actions it names (`exec <task> --action NAME`)", taskID)
	default:
		return fmt.Errorf("exec: %s", st.String())
	}
}

// execRunBody is the command body ExecRun sends: the argv and TERM, or the
// action invocation in place of an argv.
func execRunBody(argv []string, opts ExecRunOpts) protocol.ExecRunBody {
	b := protocol.ExecRunBody{Argv: buildExecArgv(argv)}
	b.SetTerm([]byte(opts.Term))
	if opts.Action != nil {
		b.SetActionPresent(true)
		b.SetAction(*opts.Action)
	}
	return b
}

// ExecArgvString renders a command line for display. Arguments containing
// spaces are quoted so a two-word argument cannot be read as two arguments —
// a listing is what an operator reads to decide what to kill.
//
// The one implementation of that rule. Every surface that shows a command runs
// through here, so the CLI listing, the TUI result line and the WebUI row
// cannot disagree about what an argv looks like.
func ExecArgvString(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, s := range argv {
		if strings.ContainsAny(s, " \t\"") {
			s = fmt.Sprintf("%q", s)
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ")
}

// ExecRunArgvString is the wire-form adapter for ExecArgvString.
func ExecRunArgvString(a protocol.ExecArgv) string {
	return ExecArgvString(ExecArgvStrings(a))
}

// ExecRunOrigin renders WHOSE an exec is, as one "<kind> <cid>" string.
//
// The one implementation, for PortForwardOrigin's reason: the registry is
// shared, so two identical argvs from different clients are told apart only by
// the cid half, and a surface that rendered the kind alone — or joined the two
// differently — would disagree with `exec ls` about what an origin is. The CLI
// table, the TUI modal and the WebUI row all call this.
func ExecRunOrigin(e *protocol.ExecRunInfo) string {
	return e.Origin.Label() + " " + string(e.OriginCid)
}

// ExecRunInfoLines renders the listing as a human-readable table.
func ExecRunInfoLines(es []protocol.ExecRunInfo) []string {
	if len(es) == 0 {
		return []string{"no running execs"}
	}
	out := make([]string, 0, 2*len(es)+1)
	out = append(out, fmt.Sprintf("%-6s %-12s %-8s %-24s %s", "id", "task", "age", "origin", "command"))
	for i := range es {
		e := &es[i]
		age := "-"
		if e.StartedUnixMs > 0 {
			age = time.Since(time.UnixMilli(int64(e.StartedUnixMs))).Truncate(time.Second).String()
		}
		out = append(out, fmt.Sprintf("%-6d %-12s %-8s %-24s %s",
			e.ExecId,
			hex.EncodeToString(e.TaskId.Id[:])[:12],
			age,
			ExecRunOrigin(e),
			strings.TrimSpace(ExecRunArgvString(e.Argv)+"  "+ExecRunActionLabel(e))))
		out = append(out, "       "+ExecRunTrafficLine(e))
	}
	return out
}

// ExecRunLastActivity renders when payload last crossed: "never" before the
// first byte — that is not a zero duration — and "<dur> ago" after. One
// implementation, for the CLI line, the TUI column and the browser row.
func ExecRunLastActivity(e *protocol.ExecRunInfo) string {
	if e.LastActivityUnixMs == 0 {
		return "never"
	}
	return time.Since(time.UnixMilli(int64(e.LastActivityUnixMs))).Truncate(time.Second).String() + " ago"
}

// ExecRunIOMode names how an exec's stdio is wired: "pty" — one terminal
// stream, so stderr stays 0 — or "pipe". Both values print everywhere, so a row
// never leaves it out. One implementation for the CLI, the TUI and the browser.
func ExecRunIOMode(e *protocol.ExecRunInfo) string {
	if e.Pty() {
		return "pty"
	}
	return "pipe"
}

// ExecRunPlace names where an exec runs (exec-place spec P1): "host" — on the
// runner's host as the runner's user, admitted through exec_host — or "task" —
// where the task's agent runs, admitted through exec_run. Both values print
// everywhere. One implementation for the CLI, the TUI and the browser.
func ExecRunPlace(e *protocol.ExecRunInfo) string {
	if e.Host() {
		return "host"
	}
	return "task"
}

// TaskExecRunPlace is where an exec admitted through exec_run runs for a
// task, as its runner reported when the current run started (exec-place spec
// P10): "sandbox" (inside the agent's sandbox), "host" (the agent runs on the
// runner's host, and so does the exec), "refused" (the agent is isolated and
// its profile declares no way in: exec_run is refused, exec_host is the only
// exec) or "unknown" (the runner sent no report). "" for a task that has
// started no run and has no report: there is nothing yet to place; and for a
// row the server withholds it from (a confined caller's one-hop parent row),
// which shows none of how its task was launched. It says
// nothing of whether the task is live, which exec_run also requires (P11).
// One implementation for the CLI, the TUI and the browser.
func TaskExecRunPlace(t *protocol.TaskInfo) string {
	if t.ExecRunPlace == protocol.ExecRunPlace_Withheld || (t.ExecRunPlace == protocol.ExecRunPlace_Unknown && t.StartedAt == 0) {
		return ""
	}
	switch t.ExecRunPlace {
	case protocol.ExecRunPlace_Host, protocol.ExecRunPlace_Sandbox, protocol.ExecRunPlace_Refused:
		return t.ExecRunPlace.String()
	}
	return "unknown"
}

// ExecRunTrafficLine renders what an exec has carried, per channel. Every field
// prints, zeros included: `stderr=0` says nothing was written there, a blank
// would say the row does not report it. Exported for the wasm bridge, so the
// browser shows this exact string.
func ExecRunTrafficLine(e *protocol.ExecRunInfo) string {
	return fmt.Sprintf("io=%s  place=%s  stdin=%s  stdout=%s  stderr=%s  last=%s  taps=%d",
		ExecRunIOMode(e), ExecRunPlace(e),
		FormatByteCount(e.StdinBytes), FormatByteCount(e.StdoutBytes), FormatByteCount(e.StderrBytes),
		ExecRunLastActivity(e), e.Taps)
}

// ExecRunInfoJSONLine renders one row as JSON, carrying everything the text
// form abbreviates — the full task id and the argv as a list.
func ExecRunInfoJSONLine(e *protocol.ExecRunInfo) string {
	row := struct {
		ExecID             uint64   `json:"exec_id"`
		TaskID             string   `json:"task_id"`
		StartedUnixMs      uint64   `json:"started_unix_ms"`
		Argv               []string `json:"argv"`
		OriginKind         string   `json:"origin_kind"`
		OriginSurface      string   `json:"origin_surface"`
		OriginCID          string   `json:"origin_cid"`
		StdinBytes         uint64   `json:"stdin_bytes"`
		StdoutBytes        uint64   `json:"stdout_bytes"`
		StderrBytes        uint64   `json:"stderr_bytes"`
		LastActivityUnixMs uint64   `json:"last_activity_unix_ms"`
		Taps               uint16   `json:"taps"`
		Pty                bool     `json:"pty"`
		// "host" or "task" (ExecRunPlace).
		Place string `json:"place"`
		// "" / 0 / "" for a raw argv: the fields are always present.
		ActionID       string `json:"action_id"`
		ActionRevision uint32 `json:"action_revision"`
		ActionName     string `json:"action_name"`
	}{
		ExecID:             e.ExecId,
		TaskID:             hex.EncodeToString(e.TaskId.Id[:]),
		StartedUnixMs:      e.StartedUnixMs,
		Argv:               ExecArgvStrings(e.Argv),
		OriginKind:         e.Origin.Kind.Word(),
		OriginSurface:      e.Origin.Surface.Word(),
		OriginCID:          string(e.OriginCid),
		StdinBytes:         e.StdinBytes,
		StdoutBytes:        e.StdoutBytes,
		StderrBytes:        e.StderrBytes,
		LastActivityUnixMs: e.LastActivityUnixMs,
		Taps:               e.Taps,
		Pty:                e.Pty(),
		Place:              ExecRunPlace(e),
	}
	if e.ActionPresent() && e.ActionId() != nil && e.ActionRevision() != nil && e.ActionName() != nil {
		row.ActionID, row.ActionRevision, row.ActionName = ActionIDHex(*e.ActionId()), *e.ActionRevision(), string(*e.ActionName())
	}
	b, err := json.Marshal(row)
	if err != nil {
		return "{}"
	}
	return string(b)
}
