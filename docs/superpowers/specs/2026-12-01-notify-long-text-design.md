# notify carries a chat-length message, refused past its limit — Design

Date: 2026-12-01

Amends `2026-06-08-notify-egress-hook-design.md`: its non-goal "No long-text
transport" and its §7 (the client-side truncate guard) are replaced by the
decisions below. The two legs, the hook contract and the ring are unchanged.

## 1. Problem

A notification's final destination is a chat service: the operator's hook
script posts it to Discord or Slack. The harness cuts it far shorter than
either accepts:

- `cli/notify.go` sends the request as one control message, which on UDP must
  fit one datagram, so `mtuGuardNotify` cuts `text` until the whole encoded
  request is at most `notifyWireBudget = 1000` bytes, on every transport. A
  UTF-8 Japanese character is 3 bytes: about 330 characters arrive.
- The cut is reported only on the sender's stderr. An agent that does not read
  it, and every receiver, sees a shorter message with no sign that it was cut
  (the trailing `…` aside).
- `title` is never cut: an over-long title on UDP is refused by
  `CheckControlMessage`, and on ws it is sent whole. The server checks no
  length at all.

What the destinations accept (2026-12-01, the services' documentation and
developer guides): Discord webhooks take 2,000 characters of `content`, an
embed `description` of 4,096, an embed `title` of 256, 6,000 across a
message's embeds, and reject a message past these; Slack recommends at most
4,000 characters of `text` and truncates past 40,000. The example hook
(`examples/notify-hooks/discord.py`) already sends `title` as the embed title
and `text` as the embed description.

The receiving side has no datagram bound: the live leg rides the pubsub
stream (frames up to 16 MiB), the hook gets its JSON on stdin, and the ring
keeps whole events.

A second defect on the same path: the server replays its ring (the last 64
events) to every subscriber that joins `notifications`, so a client that
reconnects receives events it already shows. The TUI appends every event it
receives (`tui/app.go`, `NotifyEventMsg`), so each reconnect lists up to 64
events again. The WebUI drops a repeat by a content key (`ts`, level, origin,
host, task, title, text); `ts` is in seconds, so two identical notifications
in one second show as one.

## 2. The mechanism

`NotifyRequest` carries the level and a `payload_stream_id`; the title and the
text ride that client-initiated stream as a `NotifyBody`, the way
`AgentSendRequest`, `BoardSendRequest` and `ExecRunRequest` carry their
bodies. The server reads the body off the receive loop (board send's shape),
checks both lengths, and refuses an over-long notification with a new status
instead of cutting it. `NotifyEvent` and the hook payload keep their shape; a
title and text now arrive whole.

```
format NotifyRequest:
    level  :NotifyLevel
    # A client-initiated send-stream carrying NotifyBody until EOF. Streamed
    # so a chat-length message does not depend on one UDP datagram
    # (AgentSendRequest.payload_stream_id's pattern).
    payload_stream_id :u64

format NotifyBody:
    title_len :u16
    title     :[title_len]u8   # <= NotifyTitleMax characters
    text_len  :u16
    text      :[text_len]u8    # <= NotifyTextMax characters

enum NotifyStatus:
    :u8
    accepted
    no_hook
    spawn_failed
    too_long    # appended: title or text past its limit; nothing was sent
    bad_body    # appended: the body stream was missing, not UTF-8, or undecodable
```

`NotifyEvent` gains its identity, appended after its existing fields:

```
format NotifyEvent:
    ...                 # unchanged fields
    server_epoch :u64   # fixed for one server process (set at its start)
    seq          :u64   # 1, 2, 3 ... in the order the server records events
```

A client keeps, per `server_epoch`, the highest `seq` it has shown and drops an
event at or below it; an event of another epoch (the server restarted, its
ring is new) is shown and becomes the new epoch. Server-made notifications
(L9) get their identity in the same place, when the ring records them.

That rule needs the topic to deliver events in seq order, and pubsub does not
order two concurrent publishes to one topic (`PublishFiltered`): a higher seq
arriving first would make the lower one look already shown. So recording an
event and publishing it are one step, taken one at a time
(`notifyRing.emit`). The cost: a subscriber that stops reading, once about
17 MB to it is undelivered (some thousand maximum-length notifications),
parks every later notify before it is recorded, so it is missing from a
joining client's replay and from subscribers after the stalled one; before,
each publish parked on its own after recording.

The limits are one pair of constants beside the schema, read by the client's
pre-check and the server's check alike: `NotifyTextMax = 4000` and
`NotifyTitleMax = 256`, counted in Unicode code points. Their UTF-8 size
(4 bytes a code point at most) stays within `u16`, and the server's stream
read stops at that size plus the two length fields, cancelling the stream
past it.

## 3. Decisions taken

| # | Decision | Decided-by |
|---|---|---|
| L1 | A notification carries a chat-length message: the body rides a payload stream, and the harness limit is 4,000 characters of text, in line with Slack's recommended length and Discord's embed description. This reverses the 2026-06-08 spec's "no long-text transport" (§2, §7). | operator, 2026-12-01 |
| L2 | No silent cut. A title or text past its limit is refused `too_long` and nothing is delivered; the CLI and MCP say how long it was and what the limit is, and exit non-zero. Rejected: cut and mark the event as cut (the receiver still gets less than was written). | author, after the operator's objection to cutting (2026-12-01) |
| L3 | Lengths are counted in Unicode code points, the unit a person writing the message counts in; the byte bound follows from it. | author |
| L4 | The title's limit is 256 characters, Discord's embed title. | author |
| L5 | The body replaces the inline fields: no inline path is kept beside the stream. notify is not the path the harness upgrades itself through (handshake, runner registration and reconnect, the one path that keeps an old shape for a window), so none is kept. | author |
| L6 | The server enforces the limits; the client checks the same constants first so an over-long message is refused before a stream is opened. | author |
| L7 | A sink's own formatting stays the hook script's: a Discord hook posts text past 2,000 characters as an embed description (the example hook already does), and splitting past a medium's limit is the script's choice (the 2026-06-08 spec's §7 layer 3, kept). | author, per the 2026-06-08 spec |
| L8 | The brevity norm softens from "one short line" to "short; up to 4,000 characters; long detail belongs in a board message or the task's own conversation". | author |
| L9 | Server-made notifications (await-idle, await-progress) are unchanged: they build `NotifyEvent` directly and their text is already bounded (`maxProgressBytes = 256`). | author |
| L10 | The TUI can read one notification whole: the focused notifications pane selects an entry, and Enter opens it in a popup. | operator, 2026-12-02 |
| L11 | A reconnect does not list a notification twice. The server stamps each event with its epoch and a sequence number, and the TUI and WebUI drop one already shown by that identity, not by content; the WebUI's content key is retired (it merges identical notifications in one second). | operator, 2026-12-02 (the TUI's duplicates); mechanism: author |
| L12 | The identity is shown, so two equal entries can be told apart — one notification shown twice, or two the server recorded: `#seq` ends the TUI pane line, the `notify-watch` line and the WebUI feed head (the epoch in its tooltip); the TUI popup shows `id: <epoch>#<seq>`; the hook JSON gains `server_epoch` (a string) and `seq`, and the example Discord hook posts `seq` as a field. | operator, 2026-12-02 (a sender's double send could not be told from the harness's handling) |

## 4. Surfaces

| Surface | What changes |
|---|---|
| CLI `notify` | No cut. Over a limit: `notify: text is N characters; the limit is 4000` (or the title's), exit 1, nothing sent. `too_long` / `bad_body` from the server print their reason. Text still comes from argv (no stdin form is added). |
| MCP `notify` tool | The same; the refusal is the tool result (D20). Its description drops "(one short line)". |
| TUI command line `notify` | The textinput's `CharLimit = 1024` still bounds what can be typed there; unchanged (a command line, not a composer). |
| TUI notifications pane | Still one line an event in the pane. While the pane is focused (Tab), ↑/↓ move a highlighted selection over its entries, and Enter opens the selected one in a popup (L10): time, level, origin (host, task), title, and the text with its line breaks kept, scrollable; Esc closes. The pane keeps the events it lists (up to 200), not only their rendered lines. The help screen lists the keys. |
| WebUI send form (`#notify-text`) | Becomes a `<textarea>` with `maxlength` from the same limit; `#notify-title` gets `maxlength`. A refusal shows its reason in the form's result line. |
| WebUI feed | `.notify-body` keeps the text's line breaks (`white-space: pre-wrap`); otherwise unchanged (it already wraps whole text). |
| WebUI toast | Clamped to a few lines (a long message must not cover the screen); the feed holds the whole text. |
| TUI / WebUI after a reconnect | The ring's replay is filtered by (epoch, seq) (L11): nothing is listed twice, nothing is merged. |
| CLI `notify-watch` | Unchanged (one subscription a run: no replay is repeated). It prints text only (it has no `--json`), and a newline in a message breaks one-line-per-event as it did before. The JSON form, which carries `server_epoch` (a decimal string: it can exceed 2^53) and `seq`, is `cli.WatchNotifications`, which the WebUI reads. |
| Hook stdin JSON | `title` and `text` arrive whole; `server_epoch` and `seq` are added (L12). |
| Ring (64 events) | Unchanged; the worst case grows to about 64 × 17 KB ≈ 1.1 MB. |
| Docs | `harness-cli` skill (all three copies), the verb table's notes and TUI surface note, README §8, the 2026-06-08 spec (§2 and §7 marked superseded by this one). |

## 5. Rollout

`NotifyRequest` changes shape and no runner decodes it, so `scripts/wire-skew-check.sh`
does not apply. A CLI and a server of different builds cannot exchange a
notify. What a mismatch does is inferred from the generated decoders, not run:
the exact decode refuses most mismatched requests, and an old client could
even report a new server's `bad_body` as success, since its status switch
knows only `no_hook` and `spawn_failed`.
So rebuild and restart the server, run `make build` for the CLI the agents run,
and reload the WebUI, together. Nothing else is affected, and nothing is
persisted in the old shape (the ring is memory only).

## 6. Verification

- `runner/protocol`: `NotifyBody` round-trip; the limits' UTF-8 bound fits `u16`.
- `cli`: a 4,000-character Japanese text is sent whole (body bytes = input);
  4,001 characters and a 257-character title are refused before any stream is
  opened, with the counts in the message; `TestMtuGuardNotify_*` and
  `TestNotifyTruncationNoteGoesToStderrSink` are replaced by these.
- `server`: `handleNotify` reads the body off the receive loop; a body past the
  byte bound is cancelled and answered `too_long`; a body over the character
  limit within the byte bound is `too_long`; a missing stream and invalid UTF-8
  are `bad_body`; nothing reaches the ring or the hook on a refusal;
  `payloadStreamsOf` lists the notify stream so a central-gate refusal
  discards it (`TestPayloadStreamsOf`).
- `integration`: `harness-cli notify` with a 4,000-character text reaches the
  test hook's stdin JSON and a `notifications` watcher whole.
- `server`: ring events carry one epoch and increasing seq, server-made ones
  included; a replay carries the identities it was recorded with.
- `tui` and WebUI: a replay after a reconnect adds no entry; two identical
  notifications in one second are both listed; an event of a new epoch is
  listed after a server restart.
- `tui`: selection moves over the pane's entries and stays on its entry as new
  ones arrive; Enter on an entry renders the whole event, line breaks kept and
  controls stripped (as `renderNotifyEvent` strips them); Esc closes.
- WebUI (`cmd_test.mjs` or a Playwright pass): the textarea's limit, the feed's
  line breaks, the toast clamp.
- Live: a dummy harness, `notify` of a long Japanese text over UDP and over ws,
  observed in the WebUI feed, in the TUI popup (keystrokes fed to a TUI in a
  PTY) and through a test hook.

## 7. Measured

2026-12-02, this branch's `make build`, `scripts/dummy-harness.sh up --detach
--agent fake --known-psk --server-arg=--notify-hook=<a hook appending its stdin
to a file>`; the text was 10 lines of `第N行: ` + `通知本文の長文テスト` × 29
(2,959 characters, 9 line breaks).

- `harness-cli notify --title … "$(cat long.txt)"` over `$CID` (ws) and over
  `$UDP_CID` (udp): exit 0 both; the hook's JSON `text` equals the file
  (2,959 characters, 9 line breaks) for both. 4,001 × `あ` over udp: `notify:
  text is 4001 characters; the limit is 4000`, exit 1, nothing reached the hook.
- `harness-tui` in a tmux pane (200×50): the replay listed both; Tab, ↑, Enter
  opened the popup with time, level, origin, title and the 10 lines whole; Esc
  closed it. The popup's soft wrap (`wrapBody`, shared by every detail popup)
  breaks a line at its last space, so `第0行:` stands alone above a
  space-free CJK run; the text itself is intact.
- Reconnect to the same server: the TUI dialed through a TCP proxy that drops
  its connections on a signal. Header DISCONNECTED → CONNECTED within 2 s; the
  pane still listed 3 entries, and a notify sent afterwards arrived (4). A
  `SIGSTOP` of the server for 60 s had not made the TUI disconnect at all.
- Deliberate server restart (`SIGTERM`, relaunched with the same argv): the TUI
  reconnected, nothing was listed twice, and a notify sent to the new server
  (a new epoch) was listed: 5 entries.
- WebUI (Playwright, 780 px and 390 px): the toast showed 6 lines ending in
  `…`; the feed's `.notify-body` held 2,970 characters (title prefix included)
  with 9 line breaks under `white-space: pre-wrap`; `#notify-text` is a
  textarea, `maxlength` 4000, `#notify-title` 256. The textarea first drew in
  the browser's white (the `input, select` rule does not cover a textarea); it
  now has the `#compose-prompt` palette and the form's width, and at 390 px the
  page's `scrollWidth` is 390. A two-line send from the form was listed once
  in the WebUI (line break kept) and once in the TUI pane, whose one-line form
  dropped the break with no separator (`フォーム一行目フォーム二行目`, as
  `renderNotifyEvent` did before this change); it now becomes a space.
