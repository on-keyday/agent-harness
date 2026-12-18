# Rendered attach — a session's screen drawn through vtgrid instead of spliced raw — Design

Date: 2026-12-19

Status: DECIDED (operator, 2026-12-19): approach B of §5 (the splice's output
goes through a client-side vtgrid; input stays raw), opt-in per attach, default
the raw terminal, no per-agent default, and one key in the TUI grid to enter it.
APPROVED (operator, 2026-12-19) as written, after the spike of §7 removed the
breakage on Windows Terminal with agy. IMPLEMENTED (2026-12-19): objtrsf
`RemoteShellWith(ShellOptions{Output})`, `vtgrid.Mirror` (`vtgrid/mirror.go`,
`vtgrid/mirror_pass.go`), `cli.RemoteShell(stream, render)`, the grid's `a`.
§4 items 1 and 4 are amended below: the input modes are found by a scanner, not
by `termmode.Tracker`.

## 1. Intent

Some agent TUIs (agy is the case that prompted this) draw with relative cursor
moves and differential updates. Attached from a Windows client, their output
breaks wherever full-width (CJK) text is involved: characters go missing ("本当に"
shown as "本に"), gaps appear inside words, the cursor sits in the wrong place and
old text stays on screen until something repaints everything. The same session
opened in the TUI grid, which draws it through vtgrid, is correct (operator,
2026-12-19). So the bytes are right, and what goes wrong is the operator's
terminal disagreeing with the app about how wide some characters are: one
disagreement shifts every later relative write, and nothing corrects it.

An attach that draws the session's screen through vtgrid — vtgrid alone decides
widths, and the operator's terminal is only ever given whole rows at absolute
positions — removes the accumulation. A disagreement that remains between vtgrid
and the operator's terminal can shift at most the rest of one row for one frame.

## 2. The code today

- Every attach that hands a terminal to a session ends in objtrsf's
  `(*exec.CommandExecutionStream).RemoteShell()` (objtrsf `exec/exec_shell.go`).
  It puts stdin in raw mode, forwards the window size (SIGWINCH on Unix, polling
  on Windows; `sendWindowSize` and `startWindowSizeForwarder` are unexported),
  and hands both directions to the exported `PumpTerminalIO(in, out)`: input with
  the detach key (Ctrl+] in its raw, Win32-input-mode and kitty CSI-u encodings)
  intercepted, output copied verbatim to `out`. On the way out it writes
  `ScreenModeReset`, the watched resets (`ResetWatcher`: palette, dynamic colours,
  cursor style — only if the session set them) and `InputModeReset`
  (`exec/terminal_modes.go`).
- Harness call sites of `RemoteShell()`: `cli/attach_native.go:70`
  (`session attach`), `cli/open_interactive_native.go:216` (an interactive
  `session new`), `cli/x11.go:240` (the same with X11), `cli/exec_run.go:206`
  (`exec -t`, through `execRemoteShell`), `tui/interactive.go:474` (every TUI
  attach and open; the task list, the grid's Enter, the command line). The ssh
  gateway calls `PumpTerminalIO` directly (`cli/sshgw/session.go:370`).
- On attach the server sends a mode preamble (`termmode.Tracker.Preamble()`) and a
  screen repaint (`vtgrid.(*Terminal).Repaint()`, `server/session_mux.go:588`)
  before live output, so a client-side vtgrid fed from the first byte starts with
  the session's screen and modes.
- vtgrid (`vtgrid/`) is the harness's terminal model: cells with width, SGR, links,
  alternate screen, scroll regions, title, program status. Widths come from
  go-runewidth with `EastAsianWidth: false` (`vtgrid/terminal.go:63`): CJK wide
  = 2, ambiguous = 1. `appendANSIRow` (`vtgrid/ansi.go:49`, unexported) writes one
  row with its SGR. `Repaint()` writes a whole screen as a program, with an
  ordering measured on real terminals including Windows conhost.
- `termmode.Tracker` (`termmode/tracker.go`) follows the DEC private modes, the
  kitty keyboard flag stack, keypad mode, modifyOtherKeys, cursor style, charsets
  and palette in an output stream; the server and the runner share it.
- The TUI grid (`tui/grid.go`) already draws sessions through vtgrid, as cowrite
  panes; `Enter` closes it and does a raw control attach (`attachFocused`),
  `v` a raw view attach. Its free keys include `a`.

## 3. Goals, non-goals, anti-goals

Goals
- G1. An attach option that draws the session through a client-side vtgrid:
  `--render` on `session attach` and on an interactive `session new` (CLI and the
  TUI command line, one parser), and `a` in the TUI grid (a control attach,
  rendered).
- G2. Input exactly as today: raw bytes, the same detach key handling, the same
  window-size forwarding.
- G3. The modes that change what the operator's terminal SENDS (cursor-key mode,
  keypad mode, mouse reporting and its encodings, focus reporting, bracketed
  paste, the kitty keyboard flags, modifyOtherKeys, Win32 input mode) reach the
  operator's terminal as the app sets them, because input is not re-encoded.
- G4. Leaving a rendered attach leaves the terminal as leaving a raw one does
  (the same resets).
- G5. Tests that need no terminal, and one measured run on Windows Terminal with
  agy by the operator.

Non-goals
- A per-agent or per-client default (operator: not wanted). The raw terminal stays
  the default everywhere.
- The WebUI: it has no raw splice — xterm.js already models the terminal and
  draws it in the page.
- `exec -t` and the ssh gateway: neither is how an agent's TUI is opened. Either
  can take the option later through the same hook.
- A local scrollback. A rendered attach paints the visible screen only, as tmux
  does; the operator's terminal does not accumulate the session's history.
- Fixing an app whose OWN width arithmetic is wrong. vtgrid follows the app's
  cursor moves faithfully, so such an app looks as broken here as in the grid.

Anti-goals — each would make the change a failure even if it "works"
- Any change to the default raw attach's bytes or behaviour.
- A keystroke that reaches the session differently in a rendered attach (dropped,
  re-encoded, delayed beyond the frame interval).
- A terminal left in a mode the session set after a rendered attach ends.
- A server, runner or wire change.

## 4. Mechanism

**objtrsf: one hook, nothing else moves.** `RemoteShell` gains an options form,
e.g. `RemoteShellWith(ShellOptions{Output func(io.Writer) io.Writer})`, where
`Output` wraps the writer the session's output is copied to (`os.Stdout`, through
the existing `ResetWatcher`), and `RemoteShell()` is `RemoteShellWith` with no
options. Raw mode, the window-size forwarder, the detach key and the resets stay
where they are. The wrapper's `Close` (if it implements `io.Closer`) is called
after the output copy ends and before the resets are written, so a renderer can
flush its last frame. This is objtrsf's change; it lands there first and the
harness bumps go.mod (landing-policy-objtrsf).

**harness: a renderer in vtgrid.** A new exported type in `vtgrid` (name left to
the builder, e.g. `Mirror`) is the `io.Writer` the hook returns. It:
1. feeds every byte to a `vtgrid.Terminal` and to a passthrough scanner
   (amended: the design said a `termmode.Tracker`; see item 4);
2. on a frame (below), compares each visible row with the row it last painted and
   repaints only rows that differ: absolute position (CUP) to the row start, the
   row's cells with their SGR (the logic of `appendANSIRow`), erase to end of
   line; after a wide or ambiguous-width cell the position is re-set absolutely,
   so a width disagreement with the operator's terminal cannot carry past the
   next cell. "Wide or ambiguous" is not enough: vtgrid counts a neutral glyph
   followed by VS16 (❤️) as one column (`StrictEmojiNeutral`, the zero-width VS16
   joined to the previous cell) where Windows Terminal draws two, so the position
   is re-set after EVERY non-ASCII cell;
3. then the cursor position and visibility, the title when it changed, and the
   program status when it changed;
4. writes, unchanged and in order with the frames, every sequence that changes
   what the terminal SENDS (G3). Amended: the scanner (`passScanner` in
   `vtgrid/mirror_pass.go`) writes each such sequence as the app wrote it, at
   the point it occurs, rather than a Tracker's diff at the next frame. The
   sequences then stay in the app's order relative to the frames, and no second
   parser follows the stream. The cost is that a mode set in a sequence the
   scanner does not recognise is not forwarded: the operator's terminal then
   encodes input as it did before the app asked. A DEC mode sequence that mixes
   input and screen modes is cut down to its input modes. Screen-affecting
   modes (alternate screen, origin,
   autowrap, scroll region) are NOT forwarded: the renderer owns the operator's
   screen and draws the alternate screen's cells as cells. The renderer enters
   the operator's alternate screen once at start and leaves it in Close, so the
   operator's own shell output is not overwritten;
5. passes through, unchanged, the bell (BEL) and OSC 52 (clipboard); other OSC
   strings the grid does not model are dropped;
6. passes every terminal QUERY through to the operator's terminal, unchanged and
   at once: DSR (CSI 6 n and the other CSI n), DA1/DA2 (CSI c, CSI > c),
   XTVERSION (CSI > q), the kitty keyboard query (CSI ? u), the colour queries
   (OSC 10/11/12 with `?`), DECRQM, and the OSC 7501 probe. The app is live and
   waits for the answer; vtgrid drops queries (`vtgrid/terminal.go:298-311`: correct
   for a replay, a hang in a live path). The answer comes back on the raw input
   path, as in a raw attach, so input stays untouched (G2) and the objtrsf hook
   needs no stdin access. Before a cursor-position query (CSI 6 n) the renderer
   paints a frame immediately, so the operator's cursor is where the grid's is
   when the terminal answers.

**Frames.** Bytes are fed as they arrive; painting is coalesced: a frame is
painted a short interval after the first unpainted byte (the builder picks it,
on the order of 10–20 ms), and never more often than that, so a burst becomes one
frame and a lone keystroke echo appears within one interval.

**Size.** On a control attach the grid is the operator's terminal size, which
the existing forwarder sends to the PTY at once and on every change. The server
tells a control client no size (`server/session_mux.go:710`: "The control client
owns the size; it is never told one"), so the attach's replay (the repaint of the
screen) is drawn at the size the PREVIOUS controller left; when that differs, the
forwarder's first size makes the PTY resize and the app redraw, and until it does
the first screen can be wrong. Accepted (author): knowing the old size exactly
needs a server or wire change, which decision 5 rules out; an app that does not
redraw on SIGWINCH is the exception, and the operator's live check covers agy.
A view attach is told the size (`TerminalWindowSize` ahead of the replay,
`stream.LastWindowSize()`), and the grid follows it as `tui/pane_streamer.go`
does; a larger session is cropped at the bottom-right, a smaller one leaves the
rest blank. The renderer reads the operator's terminal size at each frame and
repaints everything when it changed.

**Leaving.** `Close` paints nothing more and leaves the operator's alternate
screen. Then the existing `ScreenModeReset`, watched reset and `InputModeReset`
run as for a raw attach (G4), which also undo every input mode forwarded by (4).

## 5. Approaches

| | A. A full-screen vtgrid pane in the TUI | B. vtgrid on the splice's output (chosen) |
|---|---|---|
| What it is | the grid with one pane filling the screen, a control attach resized to it | the raw splice, its output drawn through a client-side vtgrid |
| Where it works | the TUI only | the CLI and the TUI (one exit point) |
| Input | needs `keyToBytes` completed: today F-keys, Shift+Tab, modified arrows, paste and mouse are dropped | unchanged: raw bytes |
| New pieces | full-screen layout, resize, key encoding | a row-diff renderer, input-mode forwarding |
| Gains | the TUI's status line stays visible | one change, both clients, full input fidelity |

B was chosen (operator, 2026-12-19) because the defect is in how the operator's
terminal draws, and B fixes that without re-encoding input and for both clients.
A third option, fixing it in the server by sending repaints instead of the ring,
was dropped: it would change every client's attach (an anti-goal) to fix one
client's terminal.

## 6. Surfaces

| Surface | Verdict |
|---|---|
| CLI `session attach` | `--render` |
| CLI `session new` (interactive, attached) | `--render`, the same flag, through the same open path (including X11) |
| TUI command line | the same verbs and flag, one parser |
| TUI task list keys (r/R, attach) | not added: the operator keeps the raw default there; the command line covers it |
| TUI grid | `a`: a rendered control attach of the focused pane (Enter and v unchanged); the grid's help line names it |
| WebUI / wasm | n/a: no raw splice exists there (xterm.js draws the page) |
| `exec -t`, ssh gateway | not in this change (non-goal) |

As built (surface-parity walk, 2026-12-19):
- CLI `session attach --render` and `session new --render` (plain and `--x11`)
  reach `cli.RemoteShell(stream, true)`. Checked live on a dummy harness:
  Japanese in and out, `stty size`, `top`, Ctrl+] detach, the shell usable
  after.
- `session new --render` with `-d`, `--background`, `--stream` or `--oneshot`
  is refused by name (`--render needs an attached terminal session`). So is
  `--render` with a background condition (`--deadline`, `--turn-end`,
  `--quiet`, `--blocked`, `--queue-timeout`), because the condition makes the
  open detached without a `-d` (found in review).
  `schedule new/edit` and `issue decide` do not take the flag: they start
  nothing attached.
- The TUI command line parses from the same declaration (`TestRenderFlagSurfaces`).
  Its session attach and attached session new (and `--x11`) carry the flag to
  the splice (`TestCmdlineCarriesRender`).
- In the TUI grid, `a` hands Control + render and `⏎` / `v` hand the raw attach;
  an event-stream pane's `a` opens its chat (`TestGridAKeyAttachesRendered`). It
  was checked live. The key line puts `a` after `v`, so on a terminal narrower
  than the line the new key is cut before the old ones are.
- The TUI task list's keys, resumes and X11 resumes pass `false`, as the table
  above says.
- The WebUI's command input refuses `--render`; the declaration names the
  reason (`RenderSurfaceReason`).
- The attach message stays `attaching <id> — …` (§8 left it to the builder). It
  is drawn behind the session, which itself shows whether it is rendered.

## 7. Testing

Order: a throwaway spike comes first (operator, 2026-12-19): `--render` on CLI
`session attach` only, built on objtrsf's exported `PumpTerminalIO` with no
objtrsf change, raw mode and an initial size set by the spike itself. The
operator runs it on Windows Terminal against an agy session with Japanese output.
The objtrsf hook and the real renderer are built only after the spike shows the
breakage gone; if it does not, the diagnosis in §1 is wrong and this design is
revisited before anything lands.

Spike result (2026-12-19, branch `spike/rendered-attach`, not merged): the
corpus captures (agy-start, agy-tui, claude-tui, codex-tui, opencode-tui, htop,
altscreen, torture, pwsh) and a full-width overwrite case reconstruct exactly,
frame by frame, when the mirror's output is fed to a second vtgrid; a live
attach on a dummy harness held (Japanese in and out, size, top, Ctrl+] detach,
the shell usable after). On Windows Terminal against an agy session the
operator saw the breakage gone (operator, 2026-12-19). Found by the
spike: an orphaned right half of a wide glyph (its left half overwritten) must
be painted as a blank, which a real terminal shows; and a glyph vtgrid counts
narrower than the terminal (a VS16 emoji) is blanked instead of shifting the
row (decision 14's cost).

- vtgrid renderer, no terminal: (a) **reconstruction** — feed recorded and
  synthetic app output to the renderer, feed the renderer's output to a second
  `vtgrid.Terminal` of the same size, and require the two screens equal after
  every frame (a property test over the vtcorpus inputs and full-width cases);
  (b) only changed rows are written on a frame that changes one row; (c) after a
  wide cell the next cell is addressed absolutely; (d) input modes set by the app
  appear in the output, screen modes do not; (e) a session resize repaints all.
- objtrsf: the hook is used for output only; `RemoteShell()` without options is
  byte-identical to before (its existing tests pass unchanged); `Close` runs before
  the resets.
- harness: the flag parses on both verbs and in the TUI command line; the grid's
  `a` starts a control attach with rendering; `Enter` and `v` are unchanged.
- Live, on a dummy harness: attach with and without `--render` to a shell, to
  claude and to a full-screen app; detach with Ctrl+] in each; the terminal is
  usable afterwards.
- Live, by the operator: Windows Terminal, an agy session with Japanese output,
  raw and rendered, side by side; the rendered one shows the text the grid shows.

## 8. Left to the builder

The renderer's type and file names; the frame interval; whether synchronized
output (DECSET 2026) wraps a frame when the operator's terminal supports it; the
exact flag name if `--render` collides with something; how the TUI command line
reports the mode in its attach message.

## 9. Decisions

| # | Decision | Decided-by |
|---|---|---|
| 1 | Approach B: vtgrid on the splice's output, input raw | operator, 2026-12-19 |
| 2 | Opt-in per attach; the raw terminal stays the default in the CLI and the TUI | operator, 2026-12-19 |
| 3 | No per-agent or configured default | operator, 2026-12-19 |
| 4 | One key in the TUI grid enters a rendered attach | operator, 2026-12-19 |
| 5 | A client-side mode: no server, runner or wire change | operator, 2026-12-19 ("クライアント側のモード") |
| 6 | The objtrsf change is a hook on RemoteShell's output; the renderer lives in harness vtgrid | author (dependency direction: objtrsf cannot import harness) |
| 7 | `--render` also on an interactive `session new` (and its X11 form) | author (the same splice; opening attached is an attach) |
| 8 | `exec -t` and the ssh gateway are not in this change | author |
| 9 | The grid key is `a`; Enter and v keep the raw attach | author (a is free; operator asked for one key) |
| 10 | Screen modes are drawn, not forwarded; input modes are forwarded | author (input stays raw, so the terminal must encode it as the app asked) |
| 11 | OSC 52 and BEL pass through; other unmodelled OSC strings are dropped | author |
| 12 | Terminal queries pass through to the operator's terminal; a frame is painted before CSI 6 n | author, after the builder check (a dropped query hangs a live app) |
| 13 | A control attach's first screen may be wrong until the app redraws on the resize the forwarder causes | author, after the builder check (an exact size needs a wire change, ruled out by 5) |
| 14 | The position is re-set after every non-ASCII cell, not only wide/ambiguous ones | author, after the builder check (VS16 sequences: vtgrid 1 column, Windows Terminal 2) |
| 15 | A throwaway spike on CLI `session attach` first, checked by the operator on Windows with agy, before the objtrsf hook | operator, 2026-12-19 |
