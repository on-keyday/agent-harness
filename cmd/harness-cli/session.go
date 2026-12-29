//go:build !js

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/streamagent"
	"github.com/on-keyday/objtrsf/objproto"
)

// formatAmbiguousCandidates renders an ambiguous spawn's candidates for the
// CLI: one line per runner with the flags that pin it. With one runner the
// --runner flag is noise and is left out; --agent is shown whenever the row
// offers a named agent.
func formatAmbiguousCandidates(cands []cli.RunnerCandidate) string {
	var b strings.Builder
	if len(cands) == 1 {
		fmt.Fprintf(&b, "ambiguous agent: %d agents on this runner; re-run with --agent <name>:\n", len(cands[0].Profiles))
	} else {
		fmt.Fprintf(&b, "ambiguous runner: %d runners match this repo; re-run with the flags shown:\n", len(cands))
	}
	for _, c := range cands {
		var hint []string
		if len(cands) > 1 {
			hint = append(hint, "--runner "+c.Pin().Runner)
		}
		agents := make([]string, len(c.Profiles))
		for i, p := range c.Profiles {
			if p == "" {
				p = "(default)"
			}
			agents[i] = p
		}
		if len(c.Profiles) > 1 || (len(c.Profiles) == 1 && c.Profiles[0] != "") {
			hint = append(hint, "--agent <"+strings.Join(agents, "|")+">")
		}
		fmt.Fprintf(&b, "  %-18s [%d/%d]  %s  %s\n", c.Hostname, c.ActiveTasks, c.MaxTasks, c.MatchedRoot, strings.Join(hint, " "))
	}
	return b.String()
}

// exitOnAmbiguous prints the candidate table and exits non-zero when err is an
// AmbiguousRunnerError; otherwise returns err unchanged.
func exitOnAmbiguous(err error) error {
	var are *cli.AmbiguousRunnerError
	if errors.As(err, &are) {
		// 3 = ambiguous runner (distinct from 1=generic, 2=usage). die prints
		// the table to stderr and exits 3, as this did itself before a tool
		// call could reach it.
		return exitCodeError{code: 3, msg: strings.TrimRight(formatAmbiguousCandidates(are.Candidates), "\n")}
	}
	return err
}

// runSessionStreamTurnWith is runSessionStreamTurn for a caller that
// already has the parsed action -- the generated CLI dispatch.
func runSessionStreamTurnWith(ctx context.Context, cid objproto.ConnectionID, a verb.SessionAction) error {
	taskIDHex, text := a.TaskID, a.Text
	flushMs := &a.FlushMs

	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.StreamTurn(ctx, taskIDHex, text, time.Duration(*flushMs)*time.Millisecond)
}

// runSessionStreamApproveWith is runSessionStreamApprove for a caller that already has the parsed action --
// the generated CLI dispatch.
func runSessionStreamApproveWith(ctx context.Context, cid objproto.ConnectionID, a verb.SessionAction) error {
	resp := streamagent.Response{ID: a.RequestID}
	if a.Allow {
		resp.Behavior = streamagent.BehaviorAllow
	} else {
		resp.Behavior = streamagent.BehaviorDeny
		resp.Message = a.Message
	}
	// Outside the verdict: a suggestion is a STANDING change ("stop asking for
	// this tool"), so it accompanies a deny as readily as an allow. The TUI
	// (tui/chat.go) and the WebUI both send it; the CLI stopped being able to
	// when this flag was re-read as a JSON payload.
	if a.SuggestionSet {
		n := int(a.Suggestion)
		resp.AcceptSuggestion = &n
	}
	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.StreamApprove(ctx, a.TaskID, resp, time.Duration(a.FlushMs)*time.Millisecond)
}

// runSessionStreamSimpleWith is runSessionStreamSimple for a caller that
// already has the parsed action. interrupt and finish differ only in the
// Sub the declaration fixed, which the body reads off the action.
func runSessionStreamSimpleWith(ctx context.Context, cid objproto.ConnectionID, a verb.SessionAction) error {
	flush := time.Duration(a.FlushMs) * time.Millisecond
	pos := []string{a.TaskID}

	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	// The declaration fixes Sub per path, so the two spellings are told apart
	// by the table rather than by a string this function was handed.
	if a.Sub == "stream-interrupt" {
		return c.StreamInterrupt(ctx, pos[0], flush)
	}
	return c.StreamFinish(ctx, pos[0], flush)
}

// runSessionStreamAttachWith is runSessionStreamAttach for a caller that already has the parsed action --
// the generated CLI dispatch.
func runSessionStreamAttachWith(ctx context.Context, cid objproto.ConnectionID, a verb.SessionAction) error {
	taskIDHex := a.TaskID
	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()

	return c.SessionStreamAttach(ctx, taskIDHex, cli.ReplayFor(a.NoScrollback, 0), os.Stdout, os.Stderr)
}

// defaultSendSettleMs is what `session send --snapshot` collects for when the
// caller names no window. It is a constant here rather than the flag's default
// because the flag's default has to be 0 for an unset value to be
// distinguishable from a deliberate one.
const defaultSendSettleMs = 1500

// runSessionSnapshotWith is runSessionSnapshot for a caller that already has the parsed action --
// the generated CLI dispatch.
func runSessionSnapshotWith(ctx context.Context, cid objproto.ConnectionID, a verb.SessionAction, out, errOut io.Writer) error {
	taskIDHex := a.TaskID
	rows, cols, settleMs := &a.Rows, &a.Cols, &a.SettleMs
	style, colorOut, withoutSynth := &a.Style, &a.Color, &a.WithoutSynth
	raw, asJSON, ansi := &a.Raw, &a.JSON, &a.ANSI
	detect, detectAgent := &a.Detect, &a.DetectAgent
	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()

	if *raw {
		b, synth, err := c.SessionSnapshotRaw(ctx, taskIDHex,
			time.Duration(*settleMs)*time.Millisecond, !*withoutSynth)
		if err != nil {
			return err
		}
		// The note goes to stderr, so a pipe still receives exactly the bytes
		// asked for. Saying it rather than staying silent is the point: a reader
		// who reached for raw output because the render looked wrong needs to
		// know whether what they are holding is only the PTY's bytes, and that
		// --without-synth exists when the PTY's own bytes are the subject.
		// Reported in BOTH directions and gated on synth > 0 — on whether there
		// were any such bytes, never on whether they were kept.
		switch {
		case synth > 0 && !*withoutSynth:
			fmt.Fprintf(errOut, "harness-cli: %d of these bytes are server-synthesised replay "+
				"(mode preamble and screen repaint), not PTY output\n", synth)
		case synth > 0:
			fmt.Fprintf(errOut, "harness-cli: withheld %d bytes of server-synthesised replay "+
				"(mode preamble and screen repaint); the screen the server would have "+
				"painted is not in this output\n", synth)
		}
		_, err = out.Write(b)
		return err
	}

	opts := screenOpts{
		rows: uint16(*rows), cols: uint16(*cols),
		settle:    time.Duration(*settleMs) * time.Millisecond,
		withAttrs: *style, withColor: *colorOut, asJSON: *asJSON, ansi: *ansi,
		includeSynth: !*withoutSynth,
	}
	if *detect {
		opts.detectAgent = *detectAgent
	}
	return printSessionScreen(ctx, c, taskIDHex, opts, out, errOut)
}

// screenOpts is what the two snapshot-rendering commands agree on. A struct
// rather than a widening parameter list: this function is called from
// `session snapshot` and `session send --snapshot`, and every option added as
// a positional has to be threaded through both correctly.
type screenOpts struct {
	rows, cols uint16
	settle     time.Duration
	withAttrs  bool
	withColor  bool
	asJSON     bool
	// ansi paints the screen instead of flattening it: the same render, emitted
	// with the SGR escapes that produced it.
	ansi bool
	// detectAgent selects the state-detection rule set; "" leaves detection off.
	detectAgent string
	// includeSynth feeds the emulator the bytes the SERVER synthesised for the
	// replay as well as the PTY's own — true for every ordinary render, because
	// the screen repaint is what reconstructs a session whose opening bytes the
	// ring has evicted. False is the debugging view: what the PTY alone drew.
	includeSynth bool
}

// printSessionScreen renders taskIDHex's current screen to stdout — plain, or
// followed by the attribute/color span report when asked, or as one JSON object
// when asJSON.
//
// Shared by `session snapshot` and `session send --snapshot` so the two cannot
// drift into two renderings of the same screen. `--raw` deliberately stays with
// snapshot alone: it bypasses the VT render entirely and emits replay BYTES,
// which is a different artifact, not a formatting option.
//
// asJSON changes only the ENCODING, never the content: withAttrs/withColor keep
// selecting which style dimensions are collected, and the object reports both
// back so a reader can tell "no spans because none were asked for" from "asked
// for and none present".
func printSessionScreen(ctx context.Context, c *cli.Client, taskIDHex string, o screenOpts, out, errOut io.Writer) error {
	// --ansi carries its own capture because it needs the cells, not the
	// flattened rows — and it still yields the structured form, so a detection
	// verdict can accompany the picture rather than costing a second capture of
	// a screen that has moved on since.
	if o.ansi {
		painted, snap, err := c.SessionSnapshotANSI(ctx, taskIDHex, o.rows, o.cols, o.settle, o.includeSynth, errOut)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, painted)
		if o.withAttrs || o.withColor {
			fmt.Fprintln(out, "\n--- styles ---")
			fmt.Fprintln(out, formatSpanReport(snap))
		}
		if o.detectAgent != "" {
			set, err := detectRuleSet(o.detectAgent)
			if err != nil {
				return err
			}
			v := snap.Detect(set)
			printDetectReport(&v, snap.Live, out)
		}
		return nil
	}

	// Detection needs the title, which only the structured capture keeps, so
	// asking for it selects that path regardless of the output encoding.
	if o.asJSON || o.detectAgent != "" {
		snap, err := c.SessionSnapshotStructured(ctx, taskIDHex, o.rows, o.cols, o.settle, o.withAttrs, o.withColor, o.includeSynth, errOut)
		if err != nil {
			return err
		}
		var verdict *cli.DetectExplain
		if o.detectAgent != "" {
			set, err := detectRuleSet(o.detectAgent)
			if err != nil {
				return err
			}
			v := snap.Detect(set)
			verdict = &v
		}
		if o.asJSON {
			return json.NewEncoder(out).Encode(struct {
				*cli.ScreenSnapshot
				Detect *cli.DetectExplain `json:"detect,omitempty"`
			}{snap, verdict})
		}
		fmt.Fprintln(out, strings.TrimRight(strings.Join(snap.Lines, "\n"), "\n"))
		if o.withAttrs || o.withColor {
			fmt.Fprintln(out, "\n--- styles ---")
			fmt.Fprintln(out, formatSpanReport(snap))
		}
		printDetectReport(verdict, snap.Live, out)
		return nil
	}

	if o.withAttrs || o.withColor {
		text, report, err := c.SessionSnapshotStyled(ctx, taskIDHex, o.rows, o.cols, o.settle, o.withAttrs, o.withColor, o.includeSynth, errOut)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, strings.TrimRight(text, "\n"))
		fmt.Fprintln(out, "\n--- styles ---")
		fmt.Fprintln(out, report)
		return nil
	}

	snap, err := c.SessionSnapshot(ctx, taskIDHex, o.rows, o.cols, o.settle, o.includeSynth, errOut)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, strings.TrimRight(snap, "\n"))
	return nil
}

// detectRuleSet resolves an agent name to its rules, naming what IS available
// when it misses — a bare "unknown agent" leaves the caller guessing whether
// they typed it wrong or the rules simply do not exist yet.
func detectRuleSet(agent string) (cli.DetectRuleSet, error) {
	sets, err := cli.DetectRuleSets()
	if err != nil {
		return cli.DetectRuleSet{}, err
	}
	set, ok := sets[agent]
	if !ok {
		have := make([]string, 0, len(sets))
		for name := range sets {
			have = append(have, name)
		}
		sort.Strings(have)
		return cli.DetectRuleSet{}, fmt.Errorf(
			"--detect-agent %q: no rules for that agent (have: %s)", agent, strings.Join(have, ", "))
	}
	return set, nil
}

// printDetectReport writes the human form of a verdict: the state, the rule
// that produced it, and the text that rule read. The per-rule detail stays in
// --json, the same split `session snapshot --style` already uses.
func printDetectReport(v *cli.DetectExplain, live cli.LiveActivity, out io.Writer) {
	if v == nil {
		return
	}
	fmt.Fprintln(out, "\n--- detect ---")
	// Printed beside the verdict rather than with the screen because it answers
	// the same question the verdict does, from the one input a pane border, a
	// resize or an unrecognised UI cannot corrupt. It is NOT part of the
	// verdict: no rule reads it yet, so a reader has to weigh it themselves,
	// and saying so here is cheaper than having them assume either way.
	fmt.Fprintf(out, "live:   %d frames / %d B in %d ms (no rule reads this yet)\n",
		live.Frames, live.Bytes, live.WindowMs)
	if !live.Anchored {
		fmt.Fprintln(out, "        UNANCHORED: no end-of-replay repaint arrived, so the window still"+
			" holds replayed history delivered at wire speed — the counts above are not a rate")
	}
	fmt.Fprintf(out, "state:  %s\n", v.State)
	fmt.Fprintf(out, "agent:  %s (rules %s)\n", v.Agent, v.Version)
	switch {
	case v.MatchedRule != "":
		for _, r := range v.Rules {
			if r.ID != v.MatchedRule {
				continue
			}
			fmt.Fprintf(out, "rule:   %s (region=%s priority=%d)\n", r.ID, r.Evidence.Region, r.Priority)
			fmt.Fprintf(out, "read:   %q\n", r.Evidence.RegionPreview)
		}
	default:
		// Naming the reason is the point: without it `unknown` and a confident
		// verdict are the same line.
		fmt.Fprintf(out, "rule:   none (%s)\n", v.FallbackReason)
	}
}

// formatSpanReport renders a captured snapshot's spans in the `--- styles ---`
// form, so the structured path prints what the text path would have.
func formatSpanReport(s *cli.ScreenSnapshot) string {
	return cli.FormatScreenSpans(s.Spans)
}

// runSessionNewWith is runSessionNew for a caller that already has the
// parsed action -- the generated CLI dispatch.
func runSessionNewWith(ctx context.Context, cid objproto.ConnectionID, a verb.SpawnAction, out, errOut io.Writer) error {
	repoVal := a.Repo
	sopts, err := spawnOpts(a)
	if err != nil {
		return err
	}
	if a.Stream {
		kind := protocol.TaskKind_Stream
		sopts.Kind = &kind
	}
	sopts.SizeSet, sopts.Rows, sopts.Cols = true, uint16(a.Rows), uint16(a.Cols)
	turnEnd, err := verb.ParseTurnEnd(a.TurnEnd)
	if err != nil {
		return err
	}
	cli.RunModeFlags{
		Background: a.Background, Foreground: a.Foreground, Prompt: a.Prompt,
		Deadline: a.Deadline, Quiet: a.QuietFor, Blocked: a.BlockedFor, QueueTimeout: a.QueueTimeout,
		TurnEnd: turnEnd, RecordSet: a.Record || a.NoRecord, Record: a.Record, Oneshot: a.Oneshot,
		PtySet: a.Pty || a.NoPty, Pty: a.Pty,
		WorktreeSet: a.Worktree || a.NoWorktree, Worktree: a.Worktree,
		InjectSet: a.Inject || a.NoInject, Inject: a.Inject,
	}.Apply(&sopts)
	// --background implies --detach (and so does a resume carrying conditions).
	detach, x11, x11Display := a.Detach || sopts.Detached, a.X11, int(a.X11Display)

	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()

	if detach {
		// The server attaches nobody and takes the initial size from the
		// request, so there is no stream to drain before this process exits.
		taskIDHex, err := c.OpenDetached(ctx, repoVal, sopts)
		if err != nil {
			return exitOnAmbiguous(err)
		}
		fmt.Fprintln(out, taskIDHex)
		if w := c.TakeOpenWarning(taskIDHex); w != "" {
			fmt.Fprintln(errOut, "harness-cli: "+w)
		}
		return nil
	}

	if x11 {
		id, err := c.RunInteractiveX11(ctx, repoVal, sopts, x11Display, a.Render)
		if err != nil {
			return exitOnAmbiguous(err)
		}
		fmt.Fprintf(out, "session %s ended\n", id)
		return nil
	}

	if a.Stream {
		// The non-detach interactive path hands the local TERMINAL to the new
		// session (raw mode + byte splice), which for this kind would paint
		// raw NDJSON. "Open and stay" for an event-stream session means open
		// detached, then FOLLOW the events — same rendering as
		// `session stream attach`, which is also the command to come back with.
		taskIDHex, err := c.OpenDetached(ctx, repoVal, sopts)
		if err != nil {
			return exitOnAmbiguous(err)
		}
		fmt.Fprintf(errOut, "harness-cli: stream session %s started\n", taskIDHex)
		if w := c.TakeOpenWarning(taskIDHex); w != "" {
			fmt.Fprintln(errOut, "harness-cli: "+w)
		}
		return c.SessionStreamAttach(ctx, taskIDHex, cli.FullReplay, out, errOut)
	}

	id, err := c.Interactive(ctx, repoVal, sopts, a.Render)
	if err != nil {
		return exitOnAmbiguous(err)
	}
	fmt.Fprintf(out, "session %s ended\n", id)
	return nil
}

// runSessionAttachWith is runSessionAttach for a caller that already has the parsed action --
// the generated CLI dispatch.
func runSessionAttachWith(ctx context.Context, cid objproto.ConnectionID, a verb.SessionAction) error {
	taskIDHex := a.TaskID
	// --view attaches without taking the seat: output only, input discarded.
	mode := protocol.AttachMode_Control
	if a.View {
		mode = protocol.AttachMode_View
	}
	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()

	if _, err := c.SessionAttach(ctx, taskIDHex, mode, cli.ReplayFor(a.NoScrollback, 0), a.Render); err != nil {
		return err
	}
	return nil
}

// runSessionSendWith is runSessionSend for a caller that already has the parsed action --
// the generated CLI dispatch.
func runSessionSendWith(ctx context.Context, cid objproto.ConnectionID, a verb.SendAction, out, errOut io.Writer) error {
	taskIDHex := a.TaskID
	enter, interp, quiet := &a.Enter, &a.Interp, &a.Quiet
	flushMs := &a.FlushMs
	var resizeRows, resizeCols uint16
	if a.Resize != "" {
		var perr error
		resizeRows, resizeCols, perr = parseResizeSpec(a.Resize)
		if perr != nil {
			return perr
		}
	}
	snapshot, ansi, asJSON := &a.Snapshot, &a.ANSI, &a.JSON
	rows, cols, settleMs := &a.Rows, &a.Cols, &a.SettleMs
	style, colorOut, withoutSynth := &a.Style, &a.Color, &a.WithoutSynth
	detect, detectAgent := &a.Detect, &a.DetectAgent
	text := a.Text
	data := []byte(text)
	if *interp {
		d, err := unescapeInput(text)
		if err != nil {
			return err
		}
		data = d
	}
	if *enter {
		data = append(data, '\r')
	}

	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	// Before the text, so the program is the right size when the keys land.
	// Hard failure rather than a warning: the caller asked for a size, and
	// driving a TUI that is still 0x0 produces a screenful of nothing that
	// looks like the send failing.
	if resizeRows > 0 {
		applied, rerr := c.SessionResize(ctx, taskIDHex, resizeRows, resizeCols, 2*time.Second)
		if rerr != nil {
			return rerr
		}
		if !applied {
			return fmt.Errorf("session send --resize %dx%d: %s", resizeRows, resizeCols, cli.ResizeRejectedHint)
		}
		if !*quiet {
			fmt.Fprintf(errOut, "session send: resized to %dx%d before sending\n", resizeRows, resizeCols)
		}
	}
	// Empty only with --resize (the verb refuses it otherwise): there is
	// nothing to type, and the resize above was the point.
	if len(data) > 0 {
		if err := c.SessionSend(ctx, taskIDHex, data, time.Duration(*flushMs)*time.Millisecond); err != nil {
			return err
		}
	}
	// Disclose what went onto the wire. The harness is a byte pipe with no
	// notion of a "line" or of submission — that lives in whichever program
	// holds the foreground, and differs between a readline shell, an agent TUI
	// and vim — so this reports only what this command did, never what the
	// session made of it. Both branches print: sending WITHOUT a CR is the
	// documented way to drive an agent TUI (text first, CR in a separate call),
	// so this is disclosure, not a warning, and stays silent about whether
	// anything was submitted. It exists because omitting -enter otherwise fails
	// completely silently — the text lands on the prompt and sits there, and a
	// later snapshot renders it echoed on the input line, which reads exactly
	// like it ran. -quiet drops it for callers that only want the exit code.
	// The summary goes to stderr and the screen to stdout, so a caller can pipe
	// one without the other — and --quiet composes with --snapshot rather than
	// suppressing it.
	// Asked for and honoured whether or not a screen follows. --settle-ms used
	// to be refused without --snapshot, which meant the SEND did not happen
	// either -- and the send is this verb's job. It names a duration, not a
	// property of a render, so it can take effect on its own: the program is
	// given that long to react before this returns.
	if !*snapshot && *settleMs > 0 {
		time.Sleep(time.Duration(*settleMs) * time.Millisecond)
	}
	if *snapshot {
		// Both style dimensions and the encoding pass through unchanged. They
		// default off, so the did-my-keystroke-land check stays terse; what
		// changed is that asking for one here works instead of being dropped.
		if *ansi && *asJSON {
			return fmt.Errorf("--ansi cannot be combined with --json (--json encodes the render for a reader that parses; --ansi paints it for one that looks)")
		}
		// The collection window keeps the 1500ms it has always had when the
		// caller named none; the flag's own default moved to 0 so that "given"
		// is readable from the value, not so that an unasked-for snapshot
		// renders instantly.
		settle := *settleMs
		if settle == 0 {
			settle = defaultSendSettleMs
		}
		opts := screenOpts{
			rows: uint16(*rows), cols: uint16(*cols),
			settle:    time.Duration(settle) * time.Millisecond,
			withAttrs: *style, withColor: *colorOut, asJSON: *asJSON, ansi: *ansi,
			includeSynth: !*withoutSynth,
		}
		if *detect {
			opts.detectAgent = *detectAgent
		}
		if err := printSessionScreen(ctx, c, taskIDHex, opts, out, errOut); err != nil {
			return err
		}
	}
	if *quiet {
		return nil
	}
	unit := "bytes"
	if len(data) == 1 {
		unit = "byte"
	}
	esc := ""
	if *interp {
		esc = ", escapes interpreted"
	}
	cr := "no trailing CR (-enter not given)"
	if *enter {
		cr = "trailing CR appended (-enter)"
	}
	fmt.Fprintf(errOut, "session send: %d %s%s, %s\n", len(data), unit, esc, cr)
	return nil
}

// runSessionExecWith is runSessionExec for a caller that already has the parsed action --
// the generated CLI dispatch. The command's exit code comes back as an
// exitCodeError, which the command line exits with and a tool call reports.
func runSessionExecWith(ctx context.Context, cid objproto.ConnectionID, a verb.SessionExecAction, out io.Writer) error {
	taskIDHex, cmd := a.TaskID, a.Cmd
	timeout, jsonOut, exitOnly, raw := &a.Timeout, &a.JSON, &a.ExitOnly, &a.Raw

	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	res, execErr := c.SessionExec(ctx, taskIDHex, cmd, cli.ExecOptions{Timeout: *timeout, Raw: *raw})
	c.Close()
	if execErr != nil {
		return exitCodeError{code: 125, msg: "session exec: " + execErr.Error()}
	}

	if *jsonOut {
		obj := map[string]any{
			"exit":         res.ExitCode,
			"timed_out":    res.TimedOut,
			"shell_exited": res.ShellExited,
			"duration_ms":  res.Duration.Milliseconds(),
		}
		if !*exitOnly {
			obj["output"] = string(res.Output)
		}
		_ = json.NewEncoder(out).Encode(obj)
	} else if !*exitOnly {
		_, _ = out.Write(res.Output)
	}

	code, msg := res.ExitCode, ""
	switch {
	case res.ShellExited:
		msg = "session exec: the session's foreground shell exited before the command finished — did the command run `exit`/`exec` (or otherwise terminate the shell)? the session is likely now terminal (dead). This is NOT a timeout. Note: exec types into the LIVE foreground shell, so `exit N` kills it; to test an exit code use `bash -c '...'` or a subshell `(exit N)` instead."
		code = 126
	case res.TimedOut:
		msg = fmt.Sprintf("session exec: no completion within %s; the command is still running, or the session foreground is not a POSIX shell (exec needs bash/zsh/sh) — use session send/snapshot instead", *timeout)
		code = 124
	case code < 0:
		code = 125
	}
	if code == 0 {
		return nil
	}
	return exitCodeError{code: code, msg: msg}
}

// unescapeInput expands a small set of backslash escapes for sending control
// keys: \n \r \t \e (ESC) \\ and \xHH (one byte).
func unescapeInput(s string) ([]byte, error) {
	var out []byte
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			out = append(out, s[i])
			continue
		}
		i++
		if i >= len(s) {
			return nil, fmt.Errorf("trailing backslash")
		}
		switch s[i] {
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'e':
			out = append(out, 0x1b)
		case '\\':
			out = append(out, '\\')
		case 'x':
			if i+2 >= len(s) {
				return nil, fmt.Errorf(`\x needs 2 hex digits`)
			}
			b, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err != nil {
				return nil, fmt.Errorf(`bad \x escape: %w`, err)
			}
			out = append(out, byte(b))
			i += 2
		default:
			return nil, fmt.Errorf(`unknown escape \%c`, s[i])
		}
	}
	return out, nil
}

// runSessionAwaitIdleWith is runSessionAwaitIdle for a caller that already has the parsed action --
// the generated CLI dispatch.
func runSessionAwaitIdleWith(ctx context.Context, cid objproto.ConnectionID, a verb.SessionAction, out io.Writer) error {
	taskIDHex := a.TaskID
	thresholdMs, topic := &a.ThresholdMs, &a.Topic
	// The sink is where the fire lands: an operator notification, an
	// agentboard publish, or this call's own long poll.
	sink := protocol.AwaitSink_Reply
	switch {
	case a.Notify:
		sink = protocol.AwaitSink_Notify
	case a.Topic != "":
		sink = protocol.AwaitSink_Board
	}
	signal, err := protocol.ParseAwaitIdleSignal(a.Signal)
	if err != nil {
		return err
	}
	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()

	resp, err := c.AwaitIdle(ctx, taskIDHex, uint32(*thresholdMs), sink, *topic, signal)
	if err != nil {
		return cli.AwaitConnectionLost(err, sink, "harness-cli session await-idle ls")
	}
	// fired_by names the leg that fired; the three readings are what the
	// session showed at decision time, whatever the signal.
	_ = json.NewEncoder(out).Encode(map[string]any{
		"status":         cli.AwaitIdleStatusString(resp.Status),
		"last_output_at": resp.LastOutputAt,
		"watcher_id":     resp.WatcherId,
		"fired_by":       protocol.AwaitIdleSignalString(resp.FiredBy),
		"lifecycle":      protocol.LifecycleWord(resp.Lifecycle),
		"program_state":  protocol.ProgramWord(resp.ProgramState),
		"program_kind":   protocol.ProgramKindWord(resp.ProgramKind),
	})
	switch resp.Status {
	case protocol.AwaitIdleStatus_Fired, protocol.AwaitIdleStatus_Armed:
		return nil
	case protocol.AwaitIdleStatus_SessionStopped:
		return exitCodeError{code: 3} // distinct from fired so scripts can branch
	case protocol.AwaitIdleStatus_Cancelled:
		return exitCodeError{code: 4} // killed via `session await-idle kill`; distinct from fired and session_stopped
	}
	return exitCodeError{code: 1} // not_found / bad_request
}

// parseResizeSpec parses "ROWSxCOLS" (e.g. "40x150"). One flag rather than a
// --rows/--cols pair on purpose: `session send --snapshot` and `session
// snapshot` already have --rows/--cols meaning the OFFSCREEN RENDER size, and
// `session new` has them meaning the PTY size. A third spelling of the same two
// words on the same command line is how the existing confusion gets worse.
func parseResizeSpec(spec string) (rows, cols uint16, err error) {
	var r, c int
	if n, _ := fmt.Sscanf(spec, "%dx%d", &r, &c); n != 2 {
		return 0, 0, fmt.Errorf("resize %q: want ROWSxCOLS, e.g. 40x150", spec)
	}
	if r <= 0 || c <= 0 || r > 65535 || c > 65535 {
		return 0, 0, fmt.Errorf("resize %q: rows and cols must be 1..65535", spec)
	}
	return uint16(r), uint16(c), nil
}

// runSessionResizeWith is runSessionResize for a caller that already has the parsed action --
// the generated CLI dispatch.
func runSessionResizeWith(ctx context.Context, cid objproto.ConnectionID, a verb.SessionAction, errOut io.Writer) error {
	taskIDHex := a.TaskID
	waitMs, quiet := &a.WaitMs, &a.Quiet
	rows, cols, perr := parseResizeSpec(a.Size)
	if perr != nil {
		return perr
	}
	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()

	applied, err := c.SessionResize(ctx, taskIDHex, rows, cols, time.Duration(*waitMs)*time.Millisecond)
	if err != nil {
		return err
	}
	if !applied {
		return exitCodeError{code: 3, msg: "session resize: " + cli.ResizeRejectedHint}
	}
	if !*quiet {
		fmt.Fprintf(errOut, "session resize: %s now %dx%d (rows x cols)\n", taskIDHex, rows, cols)
	}
	return nil
}

// runSessionModeWith switches a running session between foreground and
// background (pillar A spec, A-D19).
func runSessionModeWith(ctx context.Context, cid objproto.ConnectionID, a verb.SessionAction, errOut io.Writer) error {
	background, err := verb.ParseRunModeWord(a.Mode)
	if err != nil {
		return err
	}
	var cond *protocol.BackgroundConditions
	if background {
		turnEnd, err := verb.ParseTurnEnd(a.TurnEnd)
		if err != nil {
			return err
		}
		cond = cli.RunModeFlags{Deadline: a.Deadline, Quiet: a.QuietFor, Blocked: a.BlockedFor, TurnEnd: turnEnd}.Conditions()
	}
	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SessionMode(ctx, a.TaskID, background, cond); err != nil {
		return err
	}
	fmt.Fprintf(errOut, "session %s is now %s\n", a.TaskID, a.Mode)
	return nil
}
