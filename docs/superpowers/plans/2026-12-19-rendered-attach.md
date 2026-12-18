# Rendered attach Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** an attach option (`--render`, and `a` in the TUI grid) that draws the session's screen through a client-side vtgrid instead of splicing its bytes raw, so a terminal that disagrees with the app about character widths no longer accumulates drift.

**Architecture:** objtrsf's `RemoteShell` gains one hook that wraps the writer the session's output is copied to; raw mode, window-size forwarding, the detach key and the resets stay in objtrsf. The renderer is a new `vtgrid.Mirror`; harness's `cli.RemoteShell(stream, render)` is the one call every attach site makes.

**Tech Stack:** Go; objtrsf (`github.com/on-keyday/objtrsf/exec`, separate module at its own repository); bubbletea (TUI).

**Spec:** `docs/superpowers/specs/2026-12-19-rendered-attach-design.md` (APPROVED, operator 2026-12-19). The spike that validated it is on branch `spike/rendered-attach` (`vtgrid/spike_mirror.go`, `cli/spike_render_attach_native.go`): read it, then write the real code; do not merge the spike.

## Global Constraints

- The default (no `--render`) attach is byte-identical to today: `RemoteShell()` must behave exactly as before, and its existing objtrsf tests pass unchanged.
- No server, runner or wire (`.bgn`) change.
- Input is the raw stdin bytes, through `PumpTerminalIO`, unchanged (G2): no re-encoding, no extra delay.
- Leaving a rendered attach writes the same resets as a raw one (`ScreenModeReset`, the watched reset, `InputModeReset`).
- objtrsf lands first (its own repository, fast-forward push to its main); then harness bumps `go.mod` to that commit. Never a `replace` directive in a landed go.mod.
- The repository is public: no host names, addresses, user names or private paths in committed files.
- Go tests: `scripts/remote-test.sh --host <the remote test host> ./...` (a full local `go test ./...` freezes the operator's terminal); `make js-test` and `make scripts-test` locally. A targeted local run is fine.

## Review Focus

1. Output arriving faster than frames (a `cat` of a large file): one frame per interval, memory bounded by the grid, never a backlog of frames. Test in Task 2.
2. Detach while a frame is pending: nothing is written after `Close`, and the resets follow the last frame, not precede it. Test in Task 2 (the Mirror) and Task 1 (the close order).
3. A cursor-position query (CSI 6 n) answered while the grid is ahead of the terminal: the frame is painted before the query goes out. Test in Task 2.
4. The terminal resized during the attach: full repaint at the new size, no stale rows beyond the new edge. Test in Task 2.
5. `--render` given where there is no terminal session to render (`session new -d`, `--background`, `--oneshot`, `--stream`, an event-stream task): refused with a reason, never silently ignored. Test in Task 3.

---

### Task 1: objtrsf — an output hook on RemoteShell

**Files:**
- Modify: objtrsf `exec/exec_shell.go`
- Test: objtrsf `exec/exec_shell_test.go`

**Interfaces:**
- Produces: `type ShellOptions struct { Output func(stdout io.Writer) io.Writer }` — `Output`, when set, wraps the writer the session's output reaches (`os.Stdout`); the `ResetWatcher` wraps the result, so it still sees the session's own bytes. If the returned writer implements `io.Closer`, its `Close` runs after the output copy has ended and BEFORE the resets are written.
- Produces: `func (w *CommandExecutionStream) RemoteShellWith(opts ShellOptions) error`; `RemoteShell()` becomes `return w.RemoteShellWith(ShellOptions{})`.
- Produces (unexported, for the test): `func shellOutput(stdout io.Writer, opts ShellOptions) (out *ResetWatcher, finish func())` — builds the chain; `finish` closes the wrapper (if a Closer) and then writes `WriteTerminalResetAfter(stdout, out)`.

- [ ] **Step 1: tests first** — `TestShellOutputWithoutHookIsTheWatcherOnStdout` (no Output: bytes written to `out` reach stdout unchanged; `finish` writes exactly `ScreenModeReset + watched reset + InputModeReset`); `TestShellOutputHookSeesTheSessionAndClosesBeforeTheReset` (an Output that records its input and writes `X` per call, implementing Close that writes `CLOSED`: the watcher still flags a session `OSC 4` palette set, stdout reads `X…CLOSED` followed by the reset with `\x1b]104\a` in it); `TestShellOutputHookWithoutCloser` (a plain writer: no panic, reset written). Run: FAIL (undefined).
- [ ] **Step 2:** implement `ShellOptions`, `shellOutput`, `RemoteShellWith`; `RemoteShellWith` keeps raw mode, `sendWindowSize`, the forwarder and `PumpTerminalIO(os.Stdin, out)` as `RemoteShell` has them, with `defer finish()` in place of the current deferred reset.
- [ ] **Step 3:** `go test ./...` in objtrsf: PASS, the existing exec tests unchanged.
- [ ] **Step 4:** commit in objtrsf; land it by its policy (fast-forward its main, push); note the commit sha for Task 3.

### Task 2: vtgrid.Mirror — the renderer

**Files:**
- Create: `vtgrid/mirror.go` (the Mirror: feed, frames, painting, Close), `vtgrid/mirror_pass.go` (the pass-through scanner)
- Test: `vtgrid/mirror_test.go`

**Interfaces:**
- Produces: `type MirrorOptions struct { TermSize func() (cols, rows int, ok bool); SessionSize func() (cols, rows int, ok bool); Frame time.Duration }` — `TermSize` is the operator's terminal (read at each frame); `SessionSize`, when it reports ok, is the grid's size (a view attach told the PTY size), else the grid follows `TermSize`; `Frame` 0 means 16 ms.
- Produces: `func NewMirror(out io.Writer, opts MirrorOptions) *Mirror`; `(*Mirror).Write(p []byte) (int, error)` (never blocks on painting longer than one frame write, never fails); `(*Mirror).Close() error` (paints the last frame, leaves the operator's alternate screen, makes every later Write a no-op and stops the timer).
- Unexported for tests: `(*Mirror).paint()` paints now.

Decisions the spike settled (carry them, do not re-derive): enter the operator's alternate screen at start; a frame is `CSI ?2026h`, `CSI ?7l`, hidden cursor, each CHANGED row as `CUP(row,1) SGR0 EL(2)` then its cells with `sgr()` on style change, the position re-set with CUP after every cell whose rune is non-ASCII or whose text is longer than one byte, an orphaned right half of a wide glyph painted as a blank; then `SGR0`, `CSI ?7h`, the cursor at the grid's position, shown if the grid's is visible, `CSI ?2026l`. After the frame, the window title when `Title()` changed (`titleOSC`, as `Repaint` writes it) and the program status when `ProgramStatus()` changed (`programStatusOSC`). Hyperlinks (OSC 8) are not drawn in this change.

The pass-through scanner (spec §4 items 4–6; this replaces the spec's "the set/reset sequences the Tracker reports": the app's own sequences go out verbatim at the point they occur, which keeps them in order with the frames) passes: DEC private set/reset of 1, 9, 66, 1000–1006, 1015, 1016, 1004, 2004, 2031, 9001 (other modes in the same sequence are dropped from it); `ESC =`, `ESC >`; `CSI > … m` (modifyOtherKeys); `CSI ? u`, `CSI > … u`, `CSI < … u`, `CSI = … u` (kitty keyboard); `CSI … n` (DSR; paint first when it is `6 n`); `CSI … c`, `CSI > … q`, `CSI ? … $ p`; OSC 52, OSC 10/11/12 `?`, OSC 7501 `?`; BEL outside an OSC. Sequences split across writes are recognised.

- [ ] **Step 1: tests first** in `vtgrid/mirror_test.go`:
  - `TestMirrorReconstructsTheCorpus`: for agy-start, agy-tui, claude-tui, codex-tui, opencode-tui, htop, altscreen, torture, pwsh at 150x40, write in 997-byte chunks, `paint()` after each, feed the Mirror's output to a fresh `New(150, 40)`, and require the visible screens equal at every frame (orphaned right half compared as a blank; the spike's `spikeVisual` is the comparison).
  - `TestMirrorFullWidthOverwrite`: the spike's full-width case at 60x20, chunk 37: equal at every frame.
  - `TestMirrorPaintsOnlyChangedRows`: after a full paint, writing one character on row 5 makes the next frame contain `CUP(6,1)` and no other row's CUP.
  - `TestMirrorReaddressesAfterNonASCII`: a row `aあb❤️c` paints a CUP right after `あ` and after `❤️`, none after `a`.
  - `TestMirrorPassesInputModesNotScreenModes`: the app's `CSI ?1;1049;2004h` reaches the output as `CSI ?1;2004h` and nothing carrying 1049; `CSI ?25l` does not reach the output except as the frame's own cursor handling.
  - `TestMirrorPassesQueriesAndPaintsBeforeDSR6`: writing `hello\x1b[6n` in one Write yields output in which the row containing `hello` precedes `\x1b[6n`; `\x1b[c`, `\x1b[>q`, `\x1b]11;?\a` appear verbatim.
  - `TestMirrorSequenceSplitAcrossWrites`: `\x1b[?20` then `04h` passes `\x1b[?2004h`.
  - `TestMirrorCoalescesABurst` (Review Focus 1): 1 MB of lines in one Write with `Frame: time.Hour` produces no frame until `paint()`, then exactly one.
  - `TestMirrorNothingAfterClose` (Review Focus 2): a Write pending on a 10 ms frame, then `Close`; after 50 ms the output ends with `CSI ?1049l` and further Writes add nothing.
  - `TestMirrorResizeRepaintsAll` (Review Focus 4): TermSize changes from 80x24 to 60x20 between frames: the next frame repaints all 20 rows and no CUP addresses row 21+ or column 61+.
  - `TestMirrorWritesTitleAndProgramStatusOnChange`: the app's `OSC 2;one` then `OSC 2;two` yield `titleOSC("one")` on one frame, `titleOSC("two")` on a later one, and nothing on a frame where the title did not change; the same for an OSC 7501 status.
  - `TestMirrorFollowsSessionSize`: SessionSize reports 100x30 while TermSize is 80x24: the grid is 100x30 and rows/cells beyond 80x24 are not painted.
  Run: `go test -count=1 -run Mirror ./vtgrid/` FAIL (undefined).
- [ ] **Step 2:** implement `vtgrid/mirror_pass.go` (scanner, a small state machine over ESC/CSI/OSC with a bounded buffer, as the spike's `scan`) and `vtgrid/mirror.go`.
- [ ] **Step 3:** run the Mirror tests and `go test ./vtgrid/`: PASS. Negative control: remove the paint-before-DSR in `Write`; `TestMirrorPassesQueriesAndPaintsBeforeDSR6` must FAIL; restore.
- [ ] **Step 4:** commit.

### Task 3: harness CLI — `--render` on `session attach` and `session new`

**Files:**
- Modify: `go.mod`, `go.sum` (objtrsf at Task 1's commit)
- Create: `cli/remote_shell_native.go`
- Modify: `cli/attach_native.go:70`, `cli/open_interactive_native.go:216`, `cli/x11.go:240`, the callers that pass the action through (`cmd/harness-cli/dispatch.go` `SessionAttach` / `SessionNew` → `runSessionAttachWith` / `runSessionNewWith`), `cli/verb/table.go` (then `go generate ./cli/verb/`)
- Test: `cli/remote_shell_test.go` (or beside the existing attach tests), `cli/verb` declaration tests as they exist

**Interfaces:**
- Consumes: `exec.ShellOptions`, `(*CommandExecutionStream).RemoteShellWith` (Task 1); `vtgrid.NewMirror`, `vtgrid.MirrorOptions` (Task 2).
- Produces: `func RemoteShell(stream *agentexec.CommandExecutionStream, render bool) error` — `render=false` calls `stream.RemoteShell()`; `render=true` calls `RemoteShellWith` with an Output that returns `vtgrid.NewMirror(stdout, MirrorOptions{TermSize: <term.GetSize of stdout>, SessionSize: <stream.LastWindowSize()>})`. Every site that hands a terminal to a session calls this (the three CLI sites here, the TUI in Task 4); none calls `stream.RemoteShell()` directly any more.
- Produces: a `--render` flag (FlagBool, Field `Render`) on the `session attach` declaration (`SessionAction.Render`) and on `session new` (`SpawnAction.Render`), help: "draw the session through a local terminal model (for a terminal that mis-draws it); the default is the raw terminal". Examples gain `session attach --render <id>`.
- `--render` on `session new` together with `-d`, `--background`, `--oneshot` or `--stream` is refused before anything is sent: `--render needs an attached terminal session`. On `session attach` of an event-stream task the existing wrong-kind refusal stands.

- [ ] **Step 1: tests first** — the declaration accepts `session attach --render <id>` (Render true) and `session new --render --repo r` (Render true); `TestSessionNewRenderNeedsAnAttachedTerminal` refuses each of `-d`, `--background`, `--oneshot`, `--stream` with `--render` (Review Focus 5) and accepts `--render` alone; a source test that no file under `cli/` or `tui/` other than `cli/remote_shell_native.go` calls `.RemoteShell(` (grep the tree in the test, as the repository's other source tests do). Run: FAIL.
- [ ] **Step 2:** bump objtrsf (`go get github.com/on-keyday/objtrsf@<Task 1 sha>`, `go mod tidy`); add the flags in `cli/verb/table.go`, `go generate ./cli/verb/`; implement `cli.RemoteShell`; thread `Render` from the actions to the three sites; add the refusal.
- [ ] **Step 3:** `go build ./... && GOOS=windows go build -o /dev/null ./cmd/harness-cli && GOOS=js GOARCH=wasm go build ./cli/... ./cmd/harness-webui-wasm/`; the tests: PASS.
- [ ] **Step 4:** commit.

### Task 4: TUI — the command line and `a` in the grid

**Files:**
- Modify: `tui/interactive.go` (`InteractiveReadyMsg`, `interactiveExec`, `DoAttachSession`), `tui/dispatch.go` (`SessionAttach`, `SessionNew`), `tui/grid.go` (`attachFocused`, the key, the hint at :573), `tui/actions.go:703,806`, `tui/x11.go:60,95` (callers of `DoAttachSession`), the open paths `SessionNew` reaches (`openAttachedSession`, `openX11Session`)
- Test: `tui/grid_attach_test.go`, a dispatch test beside the existing `session attach` cmdline tests

**Interfaces:**
- Consumes: `cli.RemoteShell(stream, render)` (Task 3); `SessionAction.Render`, `SpawnAction.Render` (Task 3).
- Produces: `InteractiveReadyMsg.Render bool`; `interactiveExec.render`, whose `Run` calls `cli.RemoteShell(e.stream, e.render)`; `func DoAttachSession(c *cli.Client, taskIDHex string, mode protocol.AttachMode, r cli.Replay, render bool) tea.Cmd` (every existing caller passes `false`, the cmdline passes `v.Render`); `func (m GridModel) attachFocused(mode protocol.AttachMode, render bool) (GridModel, tea.Cmd)`.
- The grid: `a` = `attachFocused(protocol.AttachMode_Control, true)`; `⏎` and `v` unchanged (render false); the hint reads `… ⏎:attach  a:attach (rendered)  v:view …`. An event-stream pane refuses `a` as it refuses `⏎` today.

- [ ] **Step 1: tests first** — `TestGridAKeyAttachesRendered`: on a PTY pane, `a` closes the grid and the resulting `InteractiveReadyMsg` path carries `Render: true` with mode Control; `⏎` carries `Render: false`; `TestGridHintNamesRenderedAttach`: the bar contains `a:attach (rendered)`; the cmdline `session attach --render <id>` produces `Render: true`, without it false; `session new --render` (attached) carries it to the open path. Run: FAIL.
- [ ] **Step 2:** implement as the Interfaces say.
- [ ] **Step 3:** `go test ./tui/`: PASS.
- [ ] **Step 4:** commit.

### Task 5: documents, the live check, landing

**Files:**
- Modify: `docs/cli-workflows.md` (session attach: `--render`, what it is for, its costs: no local scrollback, a glyph the terminal draws wider than vtgrid counts — a VS16 emoji — is blanked, the first screen after a size change until the app redraws), `docs/tui.md` (the grid's `a`), the spec (§4 item 4 wording: the scanner, not the Tracker; status: implemented)

- [ ] **Step 1:** write the documents; every claim is one a test or the live check below showed.
- [ ] **Step 2: live** on `scripts/dummy-harness.sh up --detach --agent fake` in a tmux of known size, with the built CLI and TUI: `session attach --render` to a bash session (Japanese in and out, `stty size`, `top`, Ctrl+] detach, the shell usable after); the same without `--render` byte-for-byte unchanged behaviour (same transcript of a fixed command); the TUI grid `a` on that session, detach, the TUI redrawn; `session new --render --repo <r> --agent bash` opens rendered; `session new -d --render` refused with the Task 3 message.
- [ ] **Step 3:** surface-parity-checklist items 1–39 walked for the two flags and the key, verdicts recorded in the spec's §6 table (WebUI n/a: no raw splice).
- [ ] **Step 4:** full tests (remote Go, `make js-test`, `make scripts-test`) to exit 0; a review given only the diff (a fresh subagent); `scripts/land.py`. The spec and this plan land with the code. No daemon restart: client binaries only (`make clients`); the operator rebuilds the Windows CLI/TUI to use it.
- [ ] **Step 5:** ask the operator before deleting the remote branch `spike/rendered-attach` (it was pushed at their request).
