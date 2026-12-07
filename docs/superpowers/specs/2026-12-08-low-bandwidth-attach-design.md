# Low-bandwidth attach: the screen without the scrollback — Design

Date: 2026-12-08. Approved by the operator 2026-12-08.

## Why

Attaching to a session replays the session's ring (`--detach-ring-buffer-size`,
1 MiB by default) before live output. On a slow link that replay is what the
operator waits for, and it delays everything else on the same connection.
Measured against a dummy harness through a 1 Mbit/s, 200 ms-RTT shaping proxy
(`scripts/shape-proxy.py LISTEN_PORT SERVER_PORT 100 1000 LOG`, committed with
this change; the browser loads the WebUI from LISTEN_PORT, so the page and its
WebSocket both cross the shaped hop):
a Reattach to a session with a full ring moved 1.07 MB in ~8.5 s, and a task
list poll issued meanwhile took 6.16 s instead of its usual 1.14 s, because it
queued behind the replay on the same WebSocket.

On such a link the operator wants the current screen, not the history
(operator, 2026-12-08, connecting from abroad over a mobile router and
Tailscale): "最後のだけ出てくれれば事足りる". The server already sends the
current screen as a synthesized repaint after the history
(`SessionMux.screenRepaint`, `server/session_mux.go`); the history is the part
to drop.

## What exists today

- `AttachSessionRequest.replay_limit :u32` (`runner/protocol/message.bgn`):
  0 = the whole ring, N = the last N bytes, cut at a frame boundary that is also
  a VT ground-state boundary (`capReplayTail`).
- The server honours it for observer attaches only (`view` / `cowrite`,
  `server/task_handler.go` AttachSession). A `control` attach — every
  Reattach — always gets the whole ring. Introduced with the field in
  `840b2e80` (2026-07-20) to stop grid panes pulling ~1 MiB each; the control
  exclusion is stated there without a reason beyond scope.
- The repaint is sent outside any cap on both paths ("the screen is not
  history"). It is produced only when the session has a screen model:
  `SessionMux.terminal`, which is `protocol.IsPTYKind(kind)` — true for
  `interactive` and `oneshot` sessions whether or not they have a PTY (a
  pipe session's output is translated toward the screen model), false for the
  event-stream kind, whose frames are NDJSON.
- The value 0 already means "the whole ring", so "no history" has no
  representation.

## Decisions

| # | Decision | Decided by |
|---|---|---|
| D1 | A per-client, persistent low-bandwidth setting. While on, every attach that client makes asks for the screen without history. Not a per-attach choice. | operator, 2026-12-08 ("A") |
| D2 | The wire carries the choice as an enum field on `AttachSessionRequest`, not as a magic `replay_limit` value. | operator, 2026-12-08 |
| D3 | The ssh gateway is in scope: it is a client on the operator's side of the link like the others (`harness-cli ssh-gateway`), and its attaches replay the whole ring today (`cli/sshgw/session.go`, `replay_limit` 0). | operator, 2026-12-08 (challenged its exclusion) |
| D4 | The server honours `replay` and `replay_limit` on every attach mode, `control` included. | proposal (Claude), not objected to |
| D5 | The setting changes the replay only. Poll intervals and other traffic stay the existing WebUI mobile mode's business. | proposal (Claude), not objected to |
| D6 | An event-stream session has no screen, so `screen` there falls back to the ring capped by `replay_limit`; low-bandwidth clients send `replay_limit` = 128 KiB (`cli.GridPaneReplayLimit`, the grid's existing figure) with `screen`. | proposal (Claude); corrected scope after the operator asked (PTY-less sessions DO have a screen) |
| D7 | Extend `termmode.Tracker` so the state below is restored on every attach, `screen` or not (see "Terminal state"). | operator, 2026-12-08 (chose to do it in this change) |
| D8 | Fix the attach paths' order: modes AFTER the repaint (see "Server"). | proposal (Claude); the operator asked whether it was a real defect — it is, by reading (repaint ends in `ESC[?7h` unconditionally and the preamble that restores DECAWM/DECOM goes before it); not yet observed live |

## Wire

Append to `AttachSessionRequest`:

```
enum AttachReplay:
    :u8
    ring   = "ring"    # ordinal 0, today's behaviour: the ring's tail capped by
                       # replay_limit (0 = whole ring), then the screen
    screen = "screen"  # no history: the current screen only. A session with no
                       # screen model (the event-stream kind) gets ring
                       # behaviour, capped by replay_limit

format AttachSessionRequest:
    ...
    replay :AttachReplay
```

Fix the `replay_limit` comment: it now applies to every mode.

`AttachSessionResponse.replay_bytes` reports the history bytes actually
replayed (after the cap / the `screen` choice), not the ring's length, so a
client that prints it does not announce 1 MiB it is not sending. Today's
readers: `cli/attach_native.go`, `cli/streamattach_native.go`, the ssh gateway
— the builder checks each still reads correctly.

Rollout: a client→server field, so runners are untouched. An old server cannot
decode a new client's request: deploy the server first (as `840b2e80`). Run
`scripts/wire-skew-check.sh` and state in the commit whether an old client
still decodes on a new server; if it does not, every client binary and the
WebUI must follow the server, which is accepted (no external users).

## Server

`SessionMux.Attach` (control) takes the same `(replay, replayLimit)` as
`attachObserver`; both build the replay through one function so the two paths
cannot drift again.

Order (Claude's call, after the builder check): winsize (observers only), the
history per `replay`/`replay_limit`, the repaint, THEN the mode preamble, then
the cursor positioned again — the order `vtgrid/repaint.go` requires ("The
preamble must be emitted AFTER this sequence": the repaint forces DECOM off and
autowrap on) and `heldCapture` already uses (`2f352f7b`). Both attach paths
emit the preamble FIRST today, so an app that turned autowrap off gets it back
on in the client after every attach; this fixes that for `ring` as well, and so
changes the bytes of every attach, not only low-bandwidth ones. `screen` on a
terminal session = winsize + repaint + modes + cursor, no ring bytes.

## Clients

One place decides what an attach asks for: a `cli` value (e.g.
`cli.ReplayRequest{Replay, Limit}`) built from "low-bandwidth on/off" and the
call site's own default limit (0 for a full terminal, `GridPaneReplayLimit`
for a grid pane). Every attach call site below takes it instead of a bare
`replayLimit`.

| Surface | Setting | Attaches it governs |
|---|---|---|
| WebUI | Header toggle beside 📱, persisted in `localStorage` (`harness.lowBandwidth`), same shape as `mobileMode` in `main.js`; pressed state + title say what it does. The page tells the bridge (`harness.setLowBandwidth(bool)`, held in wasm like `setPageVisible`), and the bridge applies it to every attach. | Reattach / open (`cli/open_interactive_wasm.go`, `harnessAttachSession`), preview (`previewStart`), grid panes (`StartPreview` with `GridPaneReplayLimit`), chat and stream grid panes (`startStreamSlot`) |
| WebUI command line | No verb: it is a client setting, and the attach verbs it dispatches follow it. | — |
| TUI | `--low-bandwidth` flag; key `h` (global scope, unused in the main view; added to `mainKeys` / `mainKeyBindings` so `keys_test.go` covers it) toggles it for the session; the footer/status shows when it is on. | interactive attach (`tui/interactive.go`), grid panes (`tui/pane_streamer.go`, `tui/stream_pane.go`), chat (`tui/chat.go`) |
| TUI command line | No verb, as for the WebUI. | — |
| CLI | `session attach --no-scrollback`, `session stream attach --no-scrollback` (a CLI invocation is one attach, so a flag is the setting). | `cli/attach_native.go`, `cli/streamattach_native.go` |
| ssh gateway | `ssh-gateway --low-bandwidth`, for every connection it serves. | `cli/sshgw/session.go` attachAndPump |

Programmatic attaches that render nothing (`cli/cowrite_native.go`,
`cli/exec_native.go`) are not part of this change.

## Non-goals

- Fetching history later on demand (scroll up to load more). The history stays
  readable through `session snapshot`, PTY records and transcripts.
- Other bandwidth savings (poll interval, wasm size, parallel snapshot RPCs).
- Auto-detecting a slow link.

## Anti-goals

- A screen that renders wrong. `screen` must leave the client's emulator in the
  state the server can reconstruct: size, the screen, the cursor, and what
  `termmode.Tracker` + the repaint carry (DEC private modes, the kitty keyboard
  stack, DECTCEM, screen selection, title, program status).

## Terminal state (D7)

Today this state reaches a client only while the sequence that set it is still
in the ring, so a full replay loses it once the ring evicts it and `screen`
would lose it always. The tracker learns to parse and carry it, and `Modes()`
(hence `Preamble()`, the attach paths and `heldCapture`) re-emits the last value
after the repaint:

| State | Set by | Reset by |
|---|---|---|
| application keypad | `ESC =` (DECKPAM) | `ESC >` (DECKPNM) |
| modifyOtherKeys | `CSI > 4 ; n m` (today parsed and dropped in the kitty state, `tracker.go`) | `CSI > 4 m` / `CSI > 4 ; 0 m` |
| cursor style | `CSI n SP q` (DECSCUSR) | `CSI 0 SP q` |
| charset designation and shift | `ESC ( X`, `ESC ) X` (G0/G1), `SO` / `SI` | `ESC ( B`, `SI` |
| palette | OSC 4 (per index), OSC 10/11/12 (fg/bg/cursor) | OSC 104 (all or listed), OSC 110/111/112 |

Emit only what was set (an untouched default emits nothing, as for modes
today). Every new sequence the tracker emits it must also parse, so a capture
fed to the next server's tracker after a held restart round-trips (a test).
The runner uses the tracker only to ask `Mode(BracketedPaste)`
(`runner/session.go`), so this is additive there.
- A chat view that opens empty in low-bandwidth mode (D6).

## Approaches considered

1. **Enum `replay` on `AttachSessionRequest`** — chosen (D2). Explicit in the
   schema; ordinal 0 keeps today's behaviour; leaves room for e.g. "the last N
   screens".
2. A `history_off :u1` flag — same effect, extends less naturally.
3. A tiny `replay_limit` (e.g. 1) as "none" — rejected: meaning by convention,
   and still sends a whole last frame.
4. Receive the full replay and discard it client-side — rejected: saves no
   bandwidth.

## Tests

- termmode: each state in the table parses, survives in `Modes()`, resets, and
  round-trips through Modes() → a fresh tracker's Feed.
- Server: a control attach with `screen` to a terminal session queues the
  preamble and the repaint and no ring bytes; with `ring` + limit it is capped
  like an observer; an event-stream session with `screen` gets the capped ring.
- `replay_bytes` matches what was replayed in each case.
- Order (D8): after an app sends `ESC[?7l`, every attach path's replay ends
  with autowrap off (fails on today's code — the negative control).
- TUI: the key row (keys_test.go); the flag reaches the attach request.
- WebUI: the toggle's persisted state reaches `setLowBandwidth`; the bridge's
  request construction (Go, `cli` level) covers every call site in the table.
- CLI / ssh gateway: the flags reach the request.
- Live: dummy harness through `scripts/shape-proxy.py`, a session with a full ring:
  Reattach bytes and time with the WebUI toggle off and on (expect ~1 MB →
  a few KB), and the screen reads the same. Same check in the TUI with `h`.

## Left to the builder

Names of the `cli` value and the wasm setter; the toggle's icon and wording;
the exact footer/status text in the TUI.
