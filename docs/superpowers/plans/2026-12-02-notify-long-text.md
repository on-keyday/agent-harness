# notify long text, TUI popup, replay dedup — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** a notify carries up to 4,000 characters whole (refused, never cut, past that), the TUI can read one notification whole, and a reconnect lists no notification twice.

**Architecture:** the title and text move from `NotifyRequest` onto a payload stream (`NotifyBody`), read by the server off the receive loop and checked against limits shared with the client. The server stamps every recorded `NotifyEvent` with `server_epoch` and `seq`; the TUI and WebUI drop an event at or below the highest `seq` they showed for its epoch.

**Tech Stack:** Go (server, CLI, TUI with bubbletea), `.bgn` schema + `make protoregen`, browser JS (WebUI) with `node --test`.

**Spec:** `docs/superpowers/specs/2026-12-01-notify-long-text-design.md`

## Global Constraints

- Limits: `NotifyTextMax = 4000`, `NotifyTitleMax = 256`, counted in Unicode code points; past either, status `too_long`, nothing delivered (no truncation anywhere).
- A body that is missing, not valid UTF-8, or undecodable: status `bad_body`.
- `NotifyStatus` appends `too_long`, `bad_body` after `spawn_failed`; `NotifyEvent` appends `server_epoch :u64`, `seq :u64` after its existing fields.
- No inline title/text path is kept beside the stream (L5); no shim.
- The ring stays N = 64, memory only. Server-made notifications (await-idle/progress) change only by getting their identity.
- Tests run under `make test` (it unsets the `HARNESS_*` variables); stage files by explicit path only.

## Review Focus

1. A peer that opens the notify request and stalls before or during the body: other requests on that connection keep being served (body read is off the receive loop). A body stream that never appears ends `bad_body`; one that stalls mid-body holds its handler until the connection ends, as board send's does — Task 2 test `TestNotifyBodyStallDoesNotBlockTheConnection`.
2. Exactly 4,000 code points of 4-byte characters (emoji) are accepted whole; 4,001 ASCII characters are refused — Task 1 `TestCheckNotifyBodyLimits`, Task 3 `TestNotifyPrecheckCountsCodePoints`.
3. A text with line breaks keeps them in the hook JSON, the TUI popup and the WebUI feed; the TUI pane line stays one line — Task 2 `TestHandleNotify_StreamedBodyReachesHookAndRing`, Task 4 `TestNotifyPopupKeepsLineBreaks`, Task 5 `notify_test.mjs` "feed keeps line breaks".
4. A server restart while a client is connected: events of the new epoch with seq 1.. are shown, not dropped as below the old max — Task 4 `TestNotifyDedupNewEpochShown`, Task 5 "new epoch is shown".
5. A reconnect after missing events: the replay's already-shown events are dropped, the missed ones (seq above the max) are shown — Task 4 `TestNotifyDedupReplayKeepsMissed`, Task 5 "replay keeps missed".

---

### Task 1: Schema, limits and the shared check

**Files:**
- Modify: `runner/protocol/message.bgn` (`NotifyRequest` ~3916, `NotifyStatus` ~3895, `NotifyEvent` ~3926; new `NotifyBody` after `NotifyRequest`)
- Regenerate: `runner/protocol/message.go` via `make protoregen`
- Create: `runner/protocol/notify_limits.go`, `runner/protocol/notify_limits_test.go`

**Interfaces:**
- Produces: `protocol.NotifyTextMax = 4000`, `protocol.NotifyTitleMax = 256`, `protocol.NotifyBodyMax int` (the body's largest encoding: `2 + 4*NotifyTitleMax + 2 + 4*NotifyTextMax`), `func CheckNotifyBody(title, text []byte) (st NotifyStatus, field string, count int)` (returns `NotifyStatus_Accepted` when within limits; `NotifyStatus_BadBody` for invalid UTF-8; `NotifyStatus_TooLong` with `field` "title"/"text" and its code-point count), `NotifyRequest.PayloadStreamId`, `NotifyBody{Title, Text}` with `SetTitle/SetText`, `NotifyEvent.ServerEpoch`, `NotifyEvent.Seq`.

- [ ] **Step 1: Write the failing tests** in `notify_limits_test.go`:
  `TestCheckNotifyBodyLimits` — 4000×"😀" text → Accepted; 4001×"a" → TooLong, "text", 4001; 256×"あ" title → Accepted; 257×"a" title → TooLong, "title", 257; `[]byte{0xff}` text → BadBody.
  `TestNotifyBodyBoundFitsU16` — `NotifyBodyMax`'s text part `4*NotifyTextMax <= 65535` and title part likewise; a `NotifyBody` with 4000×"😀" round-trips (`EncodeCopy`/`DecodeExact`) and its encoding is `<= NotifyBodyMax`.
  `TestNotifyEventIdentityRoundTrip` — an event with `ServerEpoch: 7, Seq: 9`, worker origin, round-trips.
- [ ] **Step 2: Run** `go test ./runner/protocol/ -run 'Notify'` — Expected: build failure (undefined).
- [ ] **Step 3: Edit the schema** exactly as the spec's §2 shows (`NotifyRequest{level, payload_stream_id}`, `NotifyBody{title, text}` with the length comments, statuses appended, `server_epoch`/`seq` appended to `NotifyEvent` with their comments), run `make protoregen` (first run downloads brgen-kit; approve if asked), then write `notify_limits.go` (`utf8.Valid`, `utf8.RuneCount`).
- [ ] **Step 4: Run** `go test ./runner/protocol/ -run 'Notify'` — Expected: PASS. `go build ./...` fails in `cli`/`server` until Tasks 2–3 (expected; commit anyway only after Task 3 if the tree must build — see Step 5).
- [ ] **Step 5: Commit** together with Tasks 2 and 3 (the tree builds again only then): `git add runner/protocol/message.bgn runner/protocol/message.go runner/protocol/notify_limits.go runner/protocol/notify_limits_test.go`.

### Task 2: Server — streamed body, statuses, event identity

**Files:**
- Modify: `server/task_handler.go` (`serveNotify` ~862, `handleNotify` ~2962), `server/agent_handler.go` (`payloadStreamsOf` ~293), `server/notify_ring.go`, `server/server.go` (`OnNotify` wiring ~466)
- Test: `server/notify_test.go`, `server/exec_body_test.go` (`TestPayloadStreamsOf`)

**Interfaces:**
- Consumes: Task 1's `CheckNotifyBody`, `NotifyBodyMax`, `NotifyBody`, statuses, `NotifyEvent.ServerEpoch/Seq`; `readAgentPayloadStream(conn, id, max)`, `errPayloadTooLarge`, `discardPayloadStream`.
- Produces: `func (r *notifyRing) record(ev protocol.NotifyEvent) protocol.NotifyEvent` — stamps `ServerEpoch` (the ring's, fixed at `newNotifyRing`, from `time.Now().UnixNano()`) and the next `Seq` (from 1), appends, returns the stamped event; `OnNotify` publishes what `record` returns, so server-made notifications are stamped in the same place. Amended after the Tasks 1–3 review: `OnNotify` goes through `func (r *notifyRing) emit(ev, publish func(protocol.NotifyEvent))`, which records and publishes under one mutex, so the topic delivers in seq order (`TestNotifyRingEmitPublishesInSeqOrder`) — pubsub does not order concurrent publishes, and the clients' max-seq rule would drop a lower seq that arrived second.

- [ ] **Step 1: Write the failing tests:**
  `TestHandleNotify_StreamedBodyReachesHookAndRing` — a `captureConn` whose receive stream carries an encoded `NotifyBody{title "t", text "line1\nline2"}`; the hook stdin JSON and the ring event carry both whole, newline kept; status Accepted.
  `TestHandleNotify_TooLongRefusedNothingDelivered` — text 4001×"a": status TooLong; ring empty; hook not run.
  `TestHandleNotify_OverByteBoundCancelled` — a stream longer than `NotifyBodyMax`: TooLong, stream cancelled.
  `TestHandleNotify_BadBody` — stream id 0, and a body that does not decode: BadBody.
  `TestNotifyBodyStallDoesNotBlockTheConnection` — a notify whose stream never appears; a second request on the same conn is answered before the notify's 2 s wait ends.
  `TestNotifyRingStampsEpochAndSeq` — three `record` calls: one epoch, seq 1,2,3; a second ring has another epoch; replay (`replayNotifications`) sends the stamped events.
  Extend `TestPayloadStreamsOf` with Notify → its `PayloadStreamId`.
- [ ] **Step 2: Run** `make test` scoped: `cd server && env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID -u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE -u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER go test -run 'Notify|PayloadStreamsOf' .` — Expected: FAIL.
- [ ] **Step 3: Implement.** `serveNotify` captures request id, conn, principal, level and stream id and runs the rest in a goroutine (board send's shape, with its comment's reason). The goroutine reads with `readAgentPayloadStream(conn, id, protocol.NotifyBodyMax)` (`errPayloadTooLarge` → TooLong; other errors → BadBody), decodes `NotifyBody` exactly (failure → BadBody), applies `CheckNotifyBody`, and only on Accepted builds the event and runs the two legs as today. `payloadStreamsOf` gains `TaskControlKind_Notify`. `notifyRing.record` as in Interfaces; `server.go`'s `OnNotify` calls it and publishes the returned event.
- [ ] **Step 4: Run** the same command — Expected: PASS.
- [ ] **Step 5: Commit** (with Task 3).

### Task 3: CLI, MCP and notify-watch

**Files:**
- Modify: `cli/notify.go`, `cli/notify_watch.go` (`notifyEventJSON` ~104), `cli/verb/table.go` (notify entry ~2111: `Notes`, TUI `SurfaceNote`)
- Test: `cli/notify_test.go` (replace `TestMtuGuardNotify_*`), `cli/stderr_sink_test.go` (replace `TestNotifyTruncationNoteGoesToStderrSink`), `cli/notify_watch_test.go`

**Interfaces:**
- Consumes: Task 1's limits and `CheckNotifyBody`; `(*Client).TaskControlWithPayload(ctx, build func(streamID uint64) (*protocol.TaskControlRequest, error), payload []byte)` (`cli/payload_stream.go:38`).
- Produces: `NotifyTo` keeps its signature; the JSON lines of `cli.WatchNotifications` (the WebUI's watcher; the `notify-watch` verb prints text only) gain `"server_epoch"` (a decimal string, as it can exceed 2^53 — ruled during execution) and `"seq"` (a number) — Task 5 reads them, comparing epochs as strings.

- [ ] **Step 1: Write the failing tests:**
  `TestNotifyPrecheckCountsCodePoints` — `NotifyTo` with 4001×"a" returns an error containing `text is 4001 characters; the limit is 4000` and opens no stream (fake client records none); a 257-character title likewise with `title is 257 characters; the limit is 256`.
  `TestNotifySendsTheBodyWhole` — 4000×"あ": the stream payload decodes to the same text; no stderr note.
  `TestNotifyServerRefusalsReported` — response TooLong / BadBody → errors naming them.
  `TestNotifyEventJSONCarriesIdentity` — `notifyEventJSON` output has `server_epoch` and `seq`.
- [ ] **Step 2: Run** `go test ./cli/ -run 'Notify'` (with the `HARNESS_*` unset as above) — Expected: FAIL.
- [ ] **Step 3: Implement.** Delete `notifyWireBudget`, `mtuGuardNotify`, `encodedNotifyWireLen`, `truncateRunes` (and their tests). `NotifyTo`: pre-check with `CheckNotifyBody`, encode `NotifyBody`, send with `TaskControlWithPayload`; map TooLong/BadBody to errors. Verb `Notes` becomes "send a notification (up to 4000 characters)"; the TUI `SurfaceNote` drops "keep it one line".
- [ ] **Step 4: Run** `make test` — Expected: PASS (protocol, server, cli together).
- [ ] **Step 5: Commit** Tasks 1–3:
  `git commit -m "notify: the body rides a payload stream, refused past 4000 characters; events carry epoch and seq"`.

### Task 4: TUI — dedup, selection, popup

**Files:**
- Modify: `tui/notify.go` (`NotifyModel`), `tui/app.go` (`NotifyEventMsg` ~1189, focus keys, popup rendering, help lines ~3047)
- Test: `tui/notify_test.go`

**Interfaces:**
- Consumes: `NotifyEvent.ServerEpoch/Seq`.
- Produces: `func (m *NotifyModel) Append(ev protocol.NotifyEvent) bool` (false = dropped as already shown); `NotifyModel` keeps `events []protocol.NotifyEvent` (cap 200), `selected int`, `epoch uint64`, `maxSeq uint64`; `func renderNotifyDetail(ev protocol.NotifyEvent, width int) string`.

- [ ] **Step 1: Write the failing tests:**
  `TestNotifyDedupReplayKeepsMissed` — append epoch E seq 1..3, then replay seq 1..5: five entries, no repeats.
  `TestNotifyDedupNewEpochShown` — epoch E seq 1..3, then epoch F seq 1: four entries.
  `TestNotifyIdenticalTextsBothShown` — two events with equal ts/title/text, seq 1 and 2: two entries.
  `TestNotifySelectionStaysOnItsEntry` — focus, ↑ to entry 2 of 3, append a new event: the selection still names entry 2.
  `TestNotifyPopupKeepsLineBreaks` — Enter on an entry whose text is "a\nb\x07c": the popup view has "a" and "bc" on separate lines (controls stripped as `renderNotifyEvent` strips them, newlines kept); Esc closes it.
- [ ] **Step 2: Run** `go test ./tui/ -run 'Notify'` — Expected: FAIL.
- [ ] **Step 3: Implement.** Dedup in `Append` by (epoch, seq). While the pane is focused, ↑/↓ move a highlighted selection (render the selected line inverted) instead of free scroll; Enter opens a popup in the `DetailPopup` style (`tui/detail.go`) with time, level, origin/host/task, title and the text sanitized per line (split on `\n`, `vtgrid.SanitizeTitle` each line), scrollable; Esc closes. Add the keys to the help list.
- [ ] **Step 4: Run** `make test` — Expected: PASS.
- [ ] **Step 5: Commit** `tui/notify.go tui/app.go tui/notify_test.go`.

### Task 5: WebUI — identity dedup, long text, form

**Files:**
- Create: `webui/static/notify_models.js` (loaded like `admin_models.js`), `webui/static/notify_test.mjs`
- Modify: `webui/static/main.js` (`seenNotify`/`notifyKey` ~3764–3900, send form ~3996), `webui/index.html` (`#notify-text` → `<textarea>`, `maxlength` 4000 / title 256; script tag for `notify_models.js`), `webui/static/style.css` (`.notify-body` `white-space: pre-wrap`; toast body clamped to 6 lines), `Makefile` (`js-test` list gains `notify_test.mjs`), `cmd/harness-webui-wasm/main.go` (`harnessSendNotification`: return the refusal text)

**Interfaces:**
- Consumes: `cli.WatchNotifications` JSON lines with `server_epoch` (string), `seq` (Task 3).
- Produces: `notifySeenTracker()` returning `{admit(e) → bool}` (per-epoch max seq), used by `main.js` in place of `notifyKey`.

- [ ] **Step 1: Write the failing tests** in `notify_test.mjs`: "replay keeps missed" (seq 1..3 then 1..5 admits 4, 5 only), "new epoch is shown", "identical texts both admitted" (seq 1, 2), "feed keeps line breaks" (the feed body element's text equals the input with `\n`; style rule asserted from `style.css`).
- [ ] **Step 2: Run** `make js-test` — Expected: FAIL.
- [ ] **Step 3: Implement** the tracker, switch `main.js` to it (delete `notifyKey`/`seenNotify`), the textarea and maxlengths, CSS, and the send result line showing the wasm error text.
- [ ] **Step 4: Run** `make js-test` and `make wasm-check` — Expected: PASS.
- [ ] **Step 5: Commit** the files listed.

### Task 6: Docs, integration, live check, record

**Files:**
- Modify: `runner/agentskills/harness-cli/SKILL.md` §"Notifying the operator" (and the tracked copies `.claude/skills/harness-cli/SKILL.md`, `.agents/skills/harness-cli/SKILL.md`, kept byte-identical), `README.md` §8 (~621–640, 2746), `integration/notify_e2e_test.go`, `docs/superpowers/specs/2026-12-01-notify-long-text-design.md` (a "Measured" section)

- [ ] **Step 1: Write the failing integration test** `TestNotifyLongTextE2E` — `cli.Notify` (what the binary runs; no integration test builds the binary) with 4,000 characters of "あ"/"い" and a line break reaches the test hook's stdin JSON and a `cli.WatchNotifications` JSON watcher whole, the watcher's event carrying a non-zero epoch and seq 1; 4,001 is refused with an error naming 4001 and 4000, and neither the hook nor the watcher gets a second event. The binary's exit status 1 is checked in the live check.
- [ ] **Step 2: Run** `make test-integration` — Expected: FAIL before Tasks 1–3 are in the build, PASS after.
- [ ] **Step 3: Docs** — the skill's norm becomes "keep it short; up to 4,000 characters, refused past that; long detail belongs in a board message or your own conversation"; README §8 says the same and names the TUI keys.
- [ ] **Step 4: Live check** with `scripts/dummy-harness.sh` (`--agent fake --known-psk`): `notify` of 3,000 Japanese characters with line breaks over UDP and over ws; observe it in the WebUI feed (Playwright), in the TUI popup (keys fed to harness-tui in a PTY: Tab to the pane, ↑, Enter), and in a test hook's JSON; restart the dummy's server with the TUI attached and confirm no entry is listed twice and new ones appear. Record commands and outcomes in the spec's "Measured" section.
- [ ] **Step 5: Run** `make test`, `make test-integration` — Expected: PASS. Commit the docs, test and spec record; land with `scripts/land.py` (server restart and WebUI reload are the operator's call; runners are untouched).
