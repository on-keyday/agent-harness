# Low-bandwidth attach Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A per-client low-bandwidth setting that makes every attach send the current screen instead of the ring's history, plus the terminal-state tracking and replay-order fixes that make a history-less screen correct.

**Architecture:** `AttachSessionRequest` gains an enum `replay` (`ring` | `screen`). The server builds every attach's replay in one `SessionMux` function (honouring `replay` and `replay_limit` on all modes, control included) and ends it with one shared "screen tail" (repaint → tracked modes → cursor), the order `heldCapture` already uses. Clients ask through one `cli.Replay` value derived from their low-bandwidth setting. `termmode.Tracker` learns five more kinds of terminal state.

**Tech Stack:** Go (server, cli, tui on bubbletea, wasm bridge), `.bgn` schema + `make protoregen`, plain JS (`webui/static`), node:test.

**Spec:** `docs/superpowers/specs/2026-12-08-low-bandwidth-attach-design.md` (D1–D8, tables "Terminal state" and "Clients").

## Global Constraints

- Work in this worktree on its `harness/<dir>` branch; stage by explicit path only.
- Go tests: `make test` or the Makefile's `GO_TEST_ENV` scrub (`env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID -u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE -u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER go test …`); a bare `go test` in a task fails with "signature does not verify".
- Compile checks write no binary into the tree (`go build ./...`, `go vet`, `make wasm-check`).
- Ordinal 0 of every new enum is today's behaviour (`ring`).
- Low-bandwidth clients send `replay=screen, replay_limit=cli.GridPaneReplayLimit` (128 KiB) for every attach (D6).
- WebUI is dark-themed and used on phones: check desktop and 390px.
- No local env (LAN IPs, hostnames, private paths) in committed files.
- The spec lands WITH the code: commit it on this branch in Task 1.

## Review Focus

1. **Alt-screen app, `screen` replay**: a client attaching to a live full-screen app (vim/htop/claude on the alt screen) with no history must land on the alt screen with the cursor where the app left it — Task 3 test `TestScreenReplayOnAltScreenEndsOnAltWithCursor`.
2. **Autowrap off before attach** (D8): every attach path's replay must end with the app's DECAWM, not the repaint's `ESC[?7h` — Task 3 test `TestAttachReplayRestoresAutowrapAfterRepaint` (fails on today's code).
3. **Event-stream session in low-bandwidth mode**: the chat must not open empty — Task 3 test `TestScreenReplayOnStreamSessionFallsBackToCappedRing`.
4. **Held restart round trip**: state the tracker now carries must survive `heldCapture` → next server's tracker — Task 1 test `TestModesRoundTripThroughAFreshTracker`.
5. **Toggling mid-session**: flipping the setting changes the NEXT attach only; panes already streaming keep going (no reattach storm) — Task 5/6 tests assert the setting is read at attach time.

---

### Task 1: termmode tracks keypad, modifyOtherKeys, cursor style, charsets, palette (D7)

**Files:**
- Modify: `termmode/tracker.go`
- Test: `termmode/tracker_test.go` (extend)
- Add: `docs/superpowers/specs/2026-12-08-low-bandwidth-attach-design.md` (commit it here)

**Interfaces:**
- Produces: `(*Tracker).Modes()` and `Preamble()` additionally emit, after today's modes and kitty flags, each piece of state below that was set, in this fixed order: keypad, modifyOtherKeys, cursor style, charsets (G0, G1, then SO if shifted out), palette (OSC 4 entries by ascending index, then OSC 10, 11, 12). Nothing for state never set or last reset to default.

| State | Parse | Emit when set |
|---|---|---|
| keypad | `ESC =` → app, `ESC >` → normal | `ESC =` |
| modifyOtherKeys | `CSI > 4 ; n m` → n; `CSI > 4 m` → 0 (in today's stCSIKitty final-byte branch: intro `>`, final `m`, first param 4) | `CSI > 4 ; n m` when n ≠ 0 |
| cursor style | `CSI n SP q` (DECSCUSR; needs the intermediate SP in stCSIIgnore) | `CSI n SP q` when n ≠ 0 |
| charsets | `ESC ( X` / `ESC ) X` (X one final byte), SO 0x0E / SI 0x0F | `ESC ( X` if X≠`B`, `ESC ) X` if X≠`B`, `SO` if shifted out |
| palette | OSC 4;i;spec[;i;spec…], OSC 10/11/12;spec, terminated by BEL or ST; OSC 104[;i…] (no list = all), OSC 110/111/112 | `ESC ] 4 ; i ; spec BEL` per index, `ESC ] 1x ; spec BEL` |

OSC parsing needs a new state that skips any other OSC to its terminator without buffering it; cap a recorded OSC at 256 bytes (longer → discard that one sequence, resync). Query forms (`?` as spec) are not state.

- [ ] **Step 1: Write the failing tests** in `termmode/tracker_test.go`:
  - `TestTracksApplicationKeypad`: Feed `"\x1b="` → `Modes()` contains `"\x1b="`; Feed `"\x1b>"` → does not.
  - `TestTracksModifyOtherKeys`: Feed `"\x1b[>4;2m"` → contains `"\x1b[>4;2m"`; Feed `"\x1b[>4m"` → not; kitty push `"\x1b[>1u"` still tracked alongside.
  - `TestTracksCursorStyle`: `"\x1b[5 q"` → contains `"\x1b[5 q"`; `"\x1b[0 q"` → not.
  - `TestTracksCharsets`: `"\x1b(0"` → contains `"\x1b(0"`; `"\x1b(B"` → not; `"\x1b)0\x0e"` → contains `"\x1b)0"` and ends that group with `"\x0e"`; `"\x0f"` clears the shift.
  - `TestTracksPalette`: `"\x1b]4;1;rgb:ff/00/00\x07"` → contains `"\x1b]4;1;rgb:ff/00/00\x07"`; ST-terminated (`"\x1b\\"`) form parses too; `"\x1b]104\x07"` clears all; `"\x1b]11;#000000\x07"` then `"\x1b]111\x07"` clears it; an OSC 0 title and an oversized OSC 4 (>256 bytes) change nothing and leave the parser resynced (a following `"\x1b[?25l"` is still tracked).
  - `TestSequencesSplitAcrossFeedsStillParse`: each set sequence above fed one byte per `Feed` gives the same `Modes()`.
  - `TestModesRoundTripThroughAFreshTracker`: feed all of the above to tracker A; feed `A.Modes()` to a fresh tracker B; `B.Modes() == A.Modes()`.
- [ ] **Step 2: Run** `go test ./termmode -run 'Tracks|SplitAcross|RoundTrip' -v` — Expected: FAIL (nothing emitted).
- [ ] **Step 3: Implement** the parse states and fields in `tracker.go` (one field per row above; palette as `map[int]string` + three strings). Update the package and `Tracker` doc comments: the type now follows more than DEC private modes.
- [ ] **Step 4: Run** `go test ./termmode ./server ./runner` with `GO_TEST_ENV` — Expected: PASS (server/runner only consume it).
- [ ] **Step 5: Commit** `termmode/tracker.go termmode/tracker_test.go docs/superpowers/specs/2026-12-08-low-bandwidth-attach-design.md` — "termmode: carry keypad, modifyOtherKeys, cursor style, charsets and palette across a replay".

### Task 2: Wire field `AttachSessionRequest.replay` and the `cli.Replay` request value

**Files:**
- Modify: `runner/protocol/message.bgn` (enum `AttachReplay`, field, `replay_limit` comment now "every mode"), regenerated output via `make protoregen ARGS='runner/protocol/message.bgn'`
- Modify: `cli/attach.go`, `cli/attach_native.go`, `cli/attach_js.go`, `cli/stream_write.go`, `cli/preview_wasm.go`, `cli/streamchat_wasm.go`, `cli/resize.go`, `cli/snapshot_raw.go`, every caller of the renamed functions (`tui/pane_streamer.go`, `tui/stream_pane.go`, `cli/sshgw/session.go`, `cmd/harness-webui-wasm/main.go`)
- Test: `cli/attach_replay_test.go` (new), `runner/protocol` round-trip test beside the existing AttachSessionRequest one if any (else in the new file)

**Interfaces:**
- Produces (schema, exact text from the spec's "Wire" section): `enum AttachReplay: :u8  ring = "ring"  screen = "screen"`; `AttachSessionRequest.replay :AttachReplay` appended after `replay_limit`. Go: `protocol.AttachReplay_Ring`, `protocol.AttachReplay_Screen`.
- Produces (`cli/attach.go`):
  - `type Replay struct { Mode protocol.AttachReplay; Limit uint32 }`
  - `var FullReplay = Replay{Mode: protocol.AttachReplay_Ring}`
  - `func ReplayFor(lowBandwidth bool, limit uint32) Replay` — low → `{Screen, GridPaneReplayLimit}`; else `{Ring, limit}`.
  - `attachSessionRPC(ctx, taskIDHex string, mode protocol.AttachMode, r Replay)`
  - `AttachSessionWithReplay(ctx, taskIDHex, mode, r Replay)` replaces `AttachSessionWithReplayLimit`; `OpenStreamSessionWithReplay(ctx, taskIDHex, r Replay)` replaces `OpenStreamSessionWithReplayLimit`; wasm `StartPreview`/`StartReservedPreview`/`startStreamSlot` take `r Replay` where they took `replayLimit`; wasm `AttachSession(ctx, taskIDHex, mode, r Replay)` (attach_js.go).
  - Move `GridPaneReplayLimit` from `cli/preview_wasm.go` to `cli/attach.go` (all builds need it); `tui/pane_streamer.go`'s `gridReplayLimit` becomes `cli.GridPaneReplayLimit`.
- Behaviour after this task is unchanged: every caller passes `FullReplay` or `Replay{Ring, <its old limit>}`.

- [ ] **Step 1: Write the failing test** `cli/attach_replay_test.go`: `TestReplayFor` — `ReplayFor(false, 0) == FullReplay`; `ReplayFor(false, 131072) == Replay{Ring, 131072}`; `ReplayFor(true, 0) == Replay{Screen, GridPaneReplayLimit}`; `ReplayFor(true, 131072)` the same. Plus `TestAttachSessionRequestRoundTripsReplay`: encode/decode an `AttachSessionRequest{Replay: AttachReplay_Screen, ReplayLimit: 7}` and compare.
- [ ] **Step 2: Run** `go test ./cli -run 'ReplayFor|RoundTripsReplay'` — Expected: build FAIL (undefined).
- [ ] **Step 3: Edit the schema, run `make protoregen ARGS='runner/protocol/message.bgn'`**, add the `cli` types, thread `Replay` through every function and caller listed above. `resize.go`, `snapshot_raw.go`, `cowrite_native.go`, `exec_native.go` keep full/default behaviour (spec: programmatic attaches are out of scope).
- [ ] **Step 4: Run** `go build ./... && make wasm-check && go vet ./cli/... ./tui/... ./cmd/...` and the tests — Expected: PASS. The regen diff is large (ebm2go); check build/vet/test + the new symbols, nothing more.
- [ ] **Step 5: Commit** schema + generated files + cli/tui/wasm call sites — "protocol: AttachSessionRequest.replay (ring | screen); cli.Replay carries it". Commit message states: WIRE CHANGE, client→server, deploy the server first.

### Task 3: Server builds every attach's replay in one place (D4, D6, D8, replay_bytes)

**Files:**
- Modify: `server/session_mux.go` (`Attach`, `AttachViewer`, `AttachCoWriter`, `attachObserver`, `heldCapture`), `server/task_handler.go` (AttachSession dispatch, `replay_bytes`), `server/session_start.go:209`, `server/readopt.go` if it calls Attach
- Test: `server/session_mux_replay_test.go` (extend); update existing callers in `server/*_test.go` for the new signatures

**Interfaces:**
- Consumes: `protocol.AttachReplay_*` (Task 2); `termmode` (Task 1).
- Produces:
  - `func (m *SessionMux) screenTail() []byte` — repaint + `m.modes.Modes()` + `ESC[<y+1>;<x+1>H`, as ONE synth frame (`encodeSynthFrame`); nil for a non-terminal mux. `heldCapture` uses it.
  - `func (m *SessionMux) attachReplay(observer bool, r protocol.AttachReplay, limit uint32) (frames []byte, history uint64)` — observer: `lastWinSize` first. Then: terminal + `screen` → `screenTail()` only; otherwise `Preamble` synth frame, `capReplayTail(clientFrames(replaySnapshot()), limit)` (its length is `history`), `screenTail()`. Non-terminal + `screen` behaves as `ring` with `limit` (D6).
  - `Attach(ctx, tui, r protocol.AttachReplay, limit uint32) (history uint64, err error)`; `AttachViewer`/`AttachCoWriter(ctx, stream, r, limit, allowResize) (uint64, error)`.
  - `AttachSessionResponse.replay_bytes` = the returned `history`. The handler no longer special-cases control: every mode passes `req.Replay, req.ReplayLimit`.

- [ ] **Step 1: Write the failing tests** in `server/session_mux_replay_test.go` (reuse that file's helpers for building a terminal mux and reading a viewer's replay):
  - `TestAttachReplayRestoresAutowrapAfterRepaint`: feed `"\x1b[?7l"` then 4 KiB of output; for control, viewer and cowriter with `Ring, 0`: the last `"\x1b[?7"` in the replay is `"\x1b[?7l"`.
  - `TestScreenReplaySendsNoHistory`: feed 200 KiB of numbered lines; control attach with `Screen, 0`: replay contains no line that is not on the final screen, ends with the screen tail frame; returned history == 0.
  - `TestControlAttachHonoursReplayLimit`: same feed, control `Ring, 64<<10`: history ≤ 64 KiB + one frame, > 0.
  - `TestScreenReplayOnAltScreenEndsOnAltWithCursor`: feed `"\x1b[?1049h"`, a paint, `"\x1b[5;10H"`; `Screen`: replay contains `"\x1b[?1049h"` and ends with `"\x1b[5;10H"`.
  - `TestScreenReplayOnStreamSessionFallsBackToCappedRing`: stream-kind mux, 300 KiB of NDJSON lines; `Screen, 128<<10`: history in (0, 128 KiB + one frame].
  - `TestHeldCaptureUsesScreenTail`: `heldCapture()` ends with exactly `screenTail()`.
- [ ] **Step 2: Run** `go test ./server -run 'AttachReplay|ScreenReplay|ControlAttachHonours|HeldCaptureUses'` (GO_TEST_ENV) — Expected: FAIL (build, then the autowrap test fails on today's ordering — keep that failure visible in the report as the D8 negative control).
- [ ] **Step 3: Implement** `screenTail`, `attachReplay`, the signature changes, the handler change. Control `Attach` keeps its takeover sequence; only the replay bytes come from `attachReplay`.
- [ ] **Step 4: Run** `go test ./server` (GO_TEST_ENV; the package has a known ~1/6 flaky family — rerun the package once before suspecting your change) — Expected: PASS, including the pre-existing `TestAttachReplayEndsWithASynthFramedRepaint` and `TestObserverReplayCapsHistoryButNotTheScreen`.
- [ ] **Step 5: Commit** — "server: every attach's replay from one builder; control honours replay/replay_limit; modes after the repaint". Body names the D8 defect (repaint's unconditional `ESC[?7h` after the preamble).

### Task 4: CLI flags and the ssh gateway (D3)

**Files:**
- Modify: `cli/verb/table.go` (rows `session attach`, `session stream attach`, `ssh-gateway`), regenerate with `go generate ./cli/verb`; `cmd/harness-cli/dispatch.go` (SessionAttach / stream attach / SshGateway handlers); `cli/attach_native.go` (`SessionAttach`), `cli/streamattach_native.go` (`SessionStreamAttach`); `cli/sshgw/gateway.go` (`Options`), `cli/sshgw/session.go` (`attachAndPump`); `tui/sshgateway.go`; the TUI command-line handler for `session attach` / `session stream attach` (find it from the verb's `Action`/`Sub` dispatch in `tui/`); the WebUI command-line handler for `session stream attach` (`openChatFor` in `main.js` → Task 6 owns the wasm side, this task adds the flag row).
- Test: `cli/verb` generated-table tests (existing), `cli/sshgw/*_test.go` (extend), `cmd/harness-cli` flag-order test passes unchanged.

**Interfaces:**
- Produces: flag `--no-scrollback` (FlagBool, Field `NoScrollback` on `SessionAction`) on `session attach` and `session stream attach`; flag `--low-bandwidth` (FlagBool, Field `LowBandwidth` on `SSHGatewayAction`). `cli.(*Client).SessionAttach(ctx, taskIDHex, mode, r Replay)`; `SessionStreamAttach(ctx, taskIDHex, r Replay, out, errOut)`. `sshgw.Options.LowBandwidth func() bool` (nil = off), read on every attach.
- Help text: "send the current screen without the scrollback (for a slow link)".

- [ ] **Step 1: Write the failing tests**: `TestGatewayAttachAsksForScreenWhenLowBandwidth` in `cli/sshgw` (drive `attachAndPump`'s request construction through whatever seam the existing gateway tests use; assert the `Replay` passed is `ReplayFor(true, 0)` when `LowBandwidth` returns true and `FullReplay` when nil); a verb-table assertion that `session attach --no-scrollback <id>` parses to `NoScrollback == true`.
- [ ] **Step 2: Run** them — Expected: FAIL.
- [ ] **Step 3: Implement**: table rows + `go generate ./cli/verb`; handlers pass `cli.ReplayFor(a.NoScrollback, 0)`; gateway passes `cli.ReplayFor(opts.LowBandwidth != nil && opts.LowBandwidth(), 0)`; `harness-cli ssh-gateway` sets `LowBandwidth` from its flag; `tui/sshgateway.go` sets it to the TUI's live setting (Task 5's `(*App).lowBandwidth`, read through a func so a toggle applies to the next ssh attach). TUI/WebUI command lines honour `--no-scrollback` in their handlers.
- [ ] **Step 4: Run** `go test ./cli/... ./cmd/harness-cli/...` (GO_TEST_ENV) — Expected: PASS.
- [ ] **Step 5: Commit** — "cli: session attach --no-scrollback, ssh-gateway --low-bandwidth".

### Task 5: TUI setting: `--low-bandwidth`, key `h`, every TUI attach

**Files:**
- Modify: `cmd/harness-tui/main.go` (flag), `tui/app.go` (`Config.LowBandwidth`, `App.lowBandwidth`, status text), `tui/keys.go` (`mainKeys.LowBandwidth = "h"`, a `scopeGlobal` row), `tui/actions.go` (`onLowBandwidth`), `tui/interactive.go` (`DoAttachSession(c, taskIDHex, mode, r cli.Replay)` and its callers), `tui/chat.go` (the function holding `OpenStreamSession` gains `r cli.Replay`), `tui/grid.go` / `tui/pane_streamer.go` / `tui/stream_pane.go` (panes get the `Replay` captured when they attach)
- Test: `tui/keys_test.go` (passes once the row exists), `tui/lowbandwidth_test.go` (new)

**Interfaces:**
- Consumes: `cli.ReplayFor`, `cli.Replay` (Task 2).
- Produces: `func (a *App) replayFor(limit uint32) cli.Replay` = `cli.ReplayFor(a.lowBandwidth, limit)`. Every TUI attach site calls it (full terminal: `replayFor(0)`; grid panes: `replayFor(cli.GridPaneReplayLimit)`).
- Key row: `Short: "h low-bw"`, `Long: "low-bandwidth mode on/off: attaches send the current screen without the scrollback (also --low-bandwidth)"`. Footer/status shows `low-bw` while on.

- [ ] **Step 1: Write the failing tests** `tui/lowbandwidth_test.go`: `TestLowBandwidthKeyToggles` — App from `New(Config{LowBandwidth: false})`, press `h` on the tasks pane → `a.lowBandwidth == true`, `a.replayFor(0) == cli.ReplayFor(true, 0)`, status mentions `low-bw`; press again → off. `TestLowBandwidthFlagStartsOn` — `New(Config{LowBandwidth: true}).replayFor(0).Mode == protocol.AttachReplay_Screen`. `TestLowBandwidthReadAtAttachTime` — toggling after a grid pane attached does not restart that pane (the pane's captured `Replay` is unchanged).
- [ ] **Step 2: Run** `go test ./tui -run 'LowBandwidth|Keys'` — Expected: FAIL.
- [ ] **Step 3: Implement** as in Interfaces; thread `replayFor` to each attach site listed in Files.
- [ ] **Step 4: Run** `go test ./tui/... ./cmd/harness-tui/...` (GO_TEST_ENV) — Expected: PASS.
- [ ] **Step 5: Commit** — "tui: low-bandwidth mode (--low-bandwidth, h)".

### Task 6: WebUI setting: header toggle, `harness.setLowBandwidth`, every WebUI attach

**Files:**
- Modify: `webui/index.html` (button `#lowbw-btn` beside `#mobile-btn`), `webui/static/main.js` (a `lowBandwidth` toggle shaped like `mobileMode`, key `harness.lowBandwidth`, calls `window.harness.setLowBandwidth(on)` once wasm is up and on every toggle), `webui/static/style.css` if the pressed state needs it, `cmd/harness-webui-wasm/reconnect.go` (or a new `lowbandwidth.go`: `var lowBandwidth atomic.Bool`, `harnessSetLowBandwidth`), `cmd/harness-webui-wasm/main.go` (register `setLowBandwidth`; `harnessAttachSession`, `previewStart`, the stream chat / stream pane starters pass `cli.ReplayFor(lowBandwidth.Load(), <their limit>)`), `cli/attach_js.go` / `cli/preview_wasm.go` / `cli/streamchat_wasm.go` only as Task 2 left them.
- Test: `webui/static/lowbandwidth_test.mjs` (new, node:test via `harness_env.mjs`) or extend an existing JS test whose helpers fit; a Go test is not possible for `js`-tagged code, so the wasm side is covered by Task 7's live check.

**Interfaces:**
- Consumes: `cli.ReplayFor` (Task 2).
- Produces: `harness.setLowBandwidth(bool)`; the page's toggle (`isOn()`, `toggle()`, persisted `"on"`/`"off"`). Title off: "低帯域モード：attach 時に scrollback を取らず、今の画面だけを取得"; on: "低帯域モード中（タップで解除）". Icon is the builder's call.

- [ ] **Step 1: Write the failing test**: if the toggle's logic is moved into a plain-declaration file (e.g. `webui/static/lowbandwidth.js`, loaded before `main.js`, like `reconnect.js`), test `TestLowBandwidthTogglePersistsAndNotifiesBridge`: a fake storage + fake harness; `toggle()` writes `"on"` and calls `setLowBandwidth(true)`; a fresh instance over the same storage starts on and calls `setLowBandwidth(true)` when `attach(harness)` runs.
- [ ] **Step 2: Run** `node --test webui/static/lowbandwidth_test.mjs` — Expected: FAIL.
- [ ] **Step 3: Implement** the JS file, the button, the wasm setter and the call sites.
- [ ] **Step 4: Run** `make js-test` and `make wasm-check` — Expected: PASS.
- [ ] **Step 5: Commit** — "webui: low-bandwidth toggle; attaches ask for the screen only".

### Task 7: Shaping proxy, live check on every surface, land

**Files:**
- Create: `scripts/shape-proxy.py` (from the session's scratchpad proxy: `shape-proxy.py LISTEN_PORT TARGET_PORT DELAY_MS RATE_KBIT [LOG]`, one-way delay + rate per direction, per-connection byte log every 2s), with a usage docstring; loopback only.

- [ ] **Step 1: Commit the proxy** (`scripts/shape-proxy.py`) — "scripts: shape-proxy, a delay/rate-limited TCP hop for measuring clients on a slow link".
- [ ] **Step 2: Live check, WebUI** (dummy-harness `--known-psk`, a bash session printing 14000 × 90-byte lines then `date` every second, proxy `100 1000`): Reattach with the toggle off and on; record the WebUI conn's down-bytes and seconds from the proxy log for each (baseline 1.07 MB / ~8.5 s); the screen shows the same last lines and `date`; desktop and 390px screenshots of the toggle, paths reported.
- [ ] **Step 3: Live check, TUI** (`harness-tui --low-bandwidth` in a dummy PTY through the proxy, then `h` to toggle): reattach bytes on and off; the footer shows `low-bw`; keystrokes still reach the session.
- [ ] **Step 4: Live check, CLI / ssh gateway**: `harness-cli session attach --no-scrollback <id>` and an `ssh` through `harness-cli ssh-gateway --low-bandwidth`; replay bytes printed by the CLI match the proxy log.
- [ ] **Step 5: Live check, D8**: in the bash session `printf '\e[?7l'`, then a long line; Reattach (ring) — the client does not wrap the long line, i.e. autowrap stayed off.
- [ ] **Step 6: Land**: `python3 scripts/land.py` (runs wire-skew-check). Report to the operator: WIRE CHANGE — restart the SERVER first, then runners/clients (classify paths per land.py's hint; `termmode` is in the runner build); WebUI needs a reload.
