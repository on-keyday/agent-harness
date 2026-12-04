# A runner's hello, its answer and the hold ack stream what does not fit one datagram — Design

Status: approved (operator, 2026-12-04) and built. Supersedes the `K` guard of the task-hold
spec (`2026-09-10-task-hold-across-server-restart-design.md` §6b), which was
designed and never built.

## 1. Problem

Every runner-control message is one objproto message, which over UDP is one
datagram; one that does not fit the path is dropped with no error at either
end (`runner/protocol/control_budget.go`, hold spec §6b). The budget to design
against is about 1170 bytes. Four runner-control messages carry lists whose
length the operator's configuration decides:

| Message | Direction | Grows with | Per entry |
|---|---|---|---|
| `RunnerHello` (inside `PskAuthRequest`) | runner → server | roots, agent profiles, **held tasks** | root 3 B + path; held task 32 B (`HeldTaskSize`) |
| `RunnerHelloResponse.accepted` | server → runner | re-adopted tasks | 16 B (becomes 1 bit, §5.1) |
| `HoldTasksAck.tasks` | runner → server | tasks alive at a deliberate shutdown | 16 B |
| `RunnerConfig` (roots reload) | runner → server | roots | 3 B + path |

Measured with the real encoder (a throwaway test, 2026-12-04):

- The 14 distinct roots of this host's slots (paths 22–56 B) with 16 profiles
  make a hello of 1064 B with nothing held. Each held task adds 32 B, so four
  held tasks already exceed the budget.
- The Windows host's three UDP runners merged into one (3 roots, 5 profiles):
  315 B with nothing held, 1083 B with 24 held, 1179 B with 27.

The fleet is moving to one runner per machine (`docs/backlog.md`, "One runner
per machine"), so one runner holds every task and every root of its host. An
oversized hello over UDP means the runner can never re-register: after a
deliberate server restart its held tasks reach `hold_expired` and every agent on
that host dies. Over ws the same messages ride TCP and are fine, which is why
nothing shows today: this host's runners use ws; the Windows host's use UDP.

The hold spec saw this and chose a cap (§6b: ack at most `K` tasks, where `K`
is what still fits the hello; kill the rest). The cap was never implemented —
`HeldTaskSize` has no reader outside the generated code — and the operator
chose to remove the limit instead of building the cap (§3, B1).

## 2. Goals, non-goals, anti-goals

Goals:

- **G1** A runner registers over UDP whatever its roots, profiles and held tasks.
- **G2** Every held task the server accepts survives a deliberate server restart
  over UDP, up to the 8192 tasks a runner may run (B10). The hello, the answer
  and the hold ack all arrive.
- **G3** A reread roots file reaches the server over UDP whatever its roots.
- **G4** Toward a peer that predates this change, every message that fits the
  budget is byte for byte what it is today, apart from the `bodies_v2` bit a new
  runner sets in its hello, which an old server does not read. A message that
  fits is never streamed.
- **G5** Every mix of old and new server and runner that works today still works,
  except one band: a new runner whose hello exceeds the budget but fits its path
  reaches an old server only once that server is upgraded (B6, §5.5).

Non-goals:

- Fragmentation in objtrsf. trsf has none by design (`ErrDatagramTooLarge`,
  "There is no fragmentation by design", `trsf/conn.go`), and streams are the
  mechanism this repo already uses for bodies that do not fit
  (`prompt_stream_id`, `payload_stream_id`, `candidates_stream_id`).
- Any other control message. Task-control and board messages already stream
  their bodies or are bounded and checked.
- Raising the `u8` counts (255 roots, 255 profiles).
- More than 8192 tasks on one runner (B10).

Anti-goals (a version that does these is wrong even if it works):

- The server reads a body before the connection has authenticated.
- A runner's control messages are handled in a different order than they were
  sent.
- An old peer receives a message shape it cannot decode.
- Registration and re-adoption become two decisions (hold spec D7).

## 3. Decisions

| # | Decision | Decided by |
|---|---|---|
| B1 | Remove the limit rather than cap it: the hold spec's `K` guard is not built. | operator, 2026-12-04 |
| B2 | The hello's variable part travels on a trsf stream named by the hello, and the server reads it **before** it registers the runner, so registration and re-adoption stay one decision (hold spec D7 kept). | operator, 2026-12-04 (proposed the stream alongside the hello) |
| B3 | The streamed hello body carries roots, root modes and agent profiles as well as the held report, so a runner with many roots also registers over UDP. | operator, 2026-12-04 (approved the author's recommendation) |
| B4 | The hold ack and `RunnerConfig` stream too when they do not fit. One defect, fixed at every message that has it. The answer's accepted list is not streamed: it becomes one bit per reported held task (B10). | author |
| B5 | A message is streamed **only when it does not fit**: over UDP, its inline encoding exceeds the connection's `MaxDatagramSize()` (the predicate is `protocol.CheckControlMessage`). Over ws nothing is ever streamed. | author |
| B6 | A runner announces this change with a new `RunnerHello` bit, `bodies_v2`. The server then always answers it with the accepted bitmap and announces in its answer that it reads streamed acks and `RunnerConfig`. A runner streams those only after that announcement. The hello itself is streamed without an announcement whenever it exceeds the budget. An old server cannot decode a streamed hello (its exact decode fails on the trailing `body_stream_id`) and refuses it with the retryable `no_identity`, so that runner keeps retrying and registers once the server is upgraded. Over a path wider than the budget the old server would have received that hello inline, so a hello between the budget and the path's MTU regresses until the server is upgraded. Accepted, relying on the server-first restart order (§5.5). | author; the old-server regression accepted by the operator, 2026-12-04 |
| B7 | Only the **server** reads streamed bodies (B10 removes the runner's only one). While it reads one, later runner-control messages from the same connection wait in a queue and run after it, in arrival order. Messages that are not streamed run exactly as today, on the receive loop. | author |
| B8 | The server reads a body only after the gate has answered `ok`, at most 1 MiB and within 10 s of the message that names it. On failure it acts according to what is already bound to the connection: a hello body failure ends the connection (nothing is registered yet, so the runner just retries); a `RunnerConfig` body failure drops that reread, keeps the connection and records the reason as the runner's roots-file error; a hold-ack body failure means those tasks are not held, as a lost ack means today. Ending a registered runner's connection would fail every task bound to it (`failAndRevokeTasksOf`), so only the hello may do that. | author, after the builder check |
| B9 | The hold ack's streamed form is a new message kind, not a field on `HoldTasksAck`, because `HoldTasksAck` has no reserved bit and an appended field would break an old server's exact decode. | author |
| B10 | Toward a `bodies_v2` runner, the answer carries the accepted set as a bitmap over the order of the held tasks in the report: bit *i* is set when the report's *i*-th task is accepted. The polarity documented on `RunnerHelloResponse.accepted` (`message.bgn`) is kept: a missing bit means the task is killed. The bitmap stays inline: 8192 tasks are 1 KiB. That requires a runner never to hold more than 8192 tasks, so `--max-tasks` and the roots file's `max_tasks` above 8192 are refused, at startup and on a reread. Why not stream the accepted list: the runner would have to read it after the server has already re-adopted and bound the tasks, so a failed read could only end the connection, which fails all of them (builder check). | author, after the builder check |
| B11 | The server's connection teardown waits for that connection's in-flight body read and its serve to finish (the read is cancelled with the connection) **before** `registry.Remove`. A serve that starts after the connection has begun closing does nothing. Without this, a registration finishing after teardown leaves a dead entry that no `Remove` will ever clear, holding re-adopted `detached` tasks (the failure `server/readopt.go`'s capacity comment describes). | author, after the builder check |
| B12 | `RunHoldSequence`'s ack deadline (`HoldAckTimeout`, default 1.5 s) applies to the arrival of `hold_tasks_ack_streamed`. Its body then gets one more `HoldAckTimeout`, not B8's 10 s, so a deliberate shutdown takes at most one more ack timeout. A body that misses it means those tasks are not held, as a late ack means today. | author, after the builder check |

## 4. Approaches

- **A. The cap (hold spec §6b).** Ack at most `K` tasks, kill the rest. No wire
  change. Rejected by the operator (B1): it decides by configuration who dies
  on a restart, and a hello whose roots alone exceed the budget still cannot
  be sent.
- **B. Send the held report after the handshake.** Rejected: the server would
  register a runner and then have to wait for a report before it may fail that
  runner's held tasks — the timing window the hold spec's D7 refused.
- **C. Stream the variable part, read it before registering (chosen).** No
  limit in practice (B10) and D7 holds. Costs: the server must not read the
  stream on its receive loop (that loop delivers the stream's frames, so reading
  there deadlocks), later messages must wait for it (B7), and the connection's
  teardown must wait for it (B11).
- **D. Drop the ticket from the report and persist it server-side.** Halves the
  entry; rejected by the hold spec's D6 (a live credential in plaintext in
  `events.log`), and it moves the limit without removing it.
- **E. Fragment control messages in objtrsf.** Rejected; see non-goals.

## 5. Design

### 5.1 The wire (`runner/protocol/message.bgn`)

New body formats, each written on a client-initiated trsf send stream and read
to EOF:

```
format RunnerHelloBody:
    allowed_roots_len :u8
    allowed_roots :[allowed_roots_len]AllowedRoot
    root_modes :[allowed_roots_len]TaskWorkMode
    agent_profiles_len :u8
    agent_profiles :[agent_profiles_len]AgentProfileName
    held :HeldTasksReport

format TaskIDList:              # the streamed hold ack's body
    tasks_len :u16
    tasks :[tasks_len]TaskID

format RootsBody:
    allowed_roots_len :u8
    allowed_roots :[allowed_roots_len]AllowedRoot
    root_modes :[allowed_roots_len]TaskWorkMode
```

Changes to existing formats. Each new trailing field sits behind a bit that an
old peer never sets and is never sent, so every message to or from an old peer
encodes exactly as today (G4). The generated decoders do not check reserved
bits.

- `RunnerHello`: two bits from `reserved :u3`:
  - `body_streamed :u1`: the lists are in a `RunnerHelloBody` on stream
    `body_stream_id`. When it is set:
    - the inline `allowed_roots`, `agent_profiles` and `held.tasks` are empty;
    - `root_modes_present` is 0;
    - `held.hold_id` is sent both inline and in the body, and the server uses
      the body's.
  - `bodies_v2 :u1`: this runner implements this spec (B6).
  - trailing `if body_streamed == 1: body_stream_id :u64`.
- `RunnerHelloResponse`: two bits from `reserved2 :u7`:
  - `accepted_bitmap_present :u1`: the accepted set is the bitmap (B10), and
    the inline `accepted` list is empty. Set on every answer to a `bodies_v2`
    runner, including an answer with nothing held (bitmap length 0).
  - `reads_streamed_bodies :u1`: this server reads a streamed hold ack and a
    streamed `RunnerConfig` (B6).
  - trailing `if accepted_bitmap_present == 1: accepted_bitmap_len :u16,
    accepted_bitmap :[accepted_bitmap_len]u8`.
  - Bit *i* is byte `i/8`, bit `i%8` counted from the least significant bit,
    and refers to the *i*-th entry of the report's `held.tasks`, inline or
    streamed. `accepted_bitmap_len` is `ceil(n/8)`, where *n* is the number of
    reported tasks. A different length is treated as "nothing accepted",
    which kills the children: loud, the same polarity as an empty list.
  - A test encodes the answer for 8192 reported tasks and asserts that it fits
    the budget.
- `RunnerConfig`: one bit from `reserved :u6`, `roots_streamed :u1`, with
  trailing `if roots_streamed == 1: roots_stream_id :u64`, placed after the
  existing `error` block. When set, the inline lists are empty and the roots are
  a `RootsBody`.
- `RunnerMessageType`: append `hold_tasks_ack_streamed`, with
  `format HoldTasksAckStreamed: hold_id :HoldID, tasks_stream_id :u64` (body:
  `TaskIDList`). `HoldTasksAck` is unchanged (B9).

A unit test pins each new body format's round trip, and one pins that a
non-streamed message of each changed format encodes to the same bytes as
before.

### 5.2 Sending

Only the runner streams. One helper decides, per message, inline or streamed
(B5):

1. Encode the message inline.
2. If `CheckControlMessage(transport, MaxDatagramSize(), len)` passes, send it
   as it is.
3. Otherwise, if the server reads streamed bodies (or the message is the
   hello): open a send stream, write the body, close the stream, and send the
   message with the stream id.
4. If the server does not read them, send nothing and return the
   `CheckControlMessage` error, which the caller logs. The outcome is the same
   as today (the message would have been dropped); now it is visible.

Where it is used:

- **Hello**: in `sendRunnerMergedHandshake` (`runner/connect.go`). At handshake
  time the budget is trsf's floor. The stream is created on `pc.Transport()`
  before the `PskAuthRequest` is sent.
- **Hold ack**: `Session.handleHoldTasks` (`runner/hold.go`) sends
  `hold_tasks_ack_streamed` when the ack does not fit and the server said it
  reads streamed bodies. Otherwise it sends `HoldTasksAck` as today.
- **`RunnerConfig`**: `TaskRegistry.SendRunnerConfig` (`runner/roots_watch.go`),
  under the same condition.

The runner remembers the server's `reads_streamed_bodies` for each connection,
from that connection's answer. A new connection starts with it unset.

On the server, the hello branch of `RunnerHandler.dispatch`
(`server/runner_handler.go`) answers a `bodies_v2` runner with the bitmap
(B10). It builds the bitmap from `ReadoptResult` against the report's order,
so `readoptHeldTasks` must report which indexes it accepted, not only which
ids.

The runner side of B10:

- In `runner/connect.go`'s `RunnerHelloResponse` branch, the runner maps the
  bitmap back to ids. It uses the same `held.tasks` order it sent: the
  `heldReport()` result of that connection's hello, which it keeps until the
  answer arrives. A map-ordered rebuild could differ.
- `--max-tasks` and the roots file's `max_tasks` above 8192 are refused, at
  startup and on a reread, beside the existing validation
  (`runner.ParseRootsConfig`, the flag parsing in `cmd/agent-runner`).

Hold ack timing (B12): `RunHoldSequence` (`server/hold.go`) waits for each
runner's ack up to `HoldAckTimeout`, as today. When what arrives is
`hold_tasks_ack_streamed`, it then waits up to one more `HoldAckTimeout` for the
body before it counts that runner's ack.

### 5.3 Receiving, in order (B7)

**Server.** `RunnerHandler.Handle` runs on the connection's receive loop, which
also delivers stream frames, so it must not block on a stream. Add a
per-connection queue to `RunnerHandler`, keyed by `ConnectionID`:

1. A message that names a stream to read (a hello with `body_streamed`,
   `hold_tasks_ack_streamed`, a `RunnerConfig` with `roots_streamed`) marks the
   connection busy and starts a goroutine that reads the body (B8 limits) with
   the existing `readAgentPayloadStream` / `waitReceiveStream` helpers
   (`server/agent_handler.go`).
2. While the connection is busy, `Handle` copies each later message into the
   queue instead of serving it.
3. When the body is read, the goroutine serves the completed message through
   the same router, then serves the queued messages in order. A queued message
   that is itself streamed makes the connection busy again, and the drain stops
   there.
4. A body that fails (too large, timeout, undecodable, stream error) is handled
   according to B8:
   - **hello**: the connection ends through `KickConn`, as a refused
     registration does today;
   - **`RunnerConfig`**: the reread is dropped, and the registry entry's
     `RootsFileError` reads `roots reread not received: <why>`, so `ls`, the
     TUI and the WebUI show it as they show any reread failure;
   - **hold ack**: that runner's tasks are not held.

   After a `RunnerConfig` or hold-ack failure the queue drains and the
   connection lives on.
5. Teardown (B11): `handleConnection` (`server/server.go`) calls a new
   `RunnerHandler.ConnectionClosing(cid)` after `AutoReceive` returns and before
   `registry.Remove`. It:
   - marks the connection's queue closed, under the queue's lock;
   - cancels the in-flight read through the connection's context;
   - waits for the goroutine to return.

   The goroutine checks the closed mark under the same lock before it serves
   anything. So a serve either finishes before `Remove`, and `Remove` then
   removes what it registered, or it does not happen at all.

A streamed hello is merged before it is served. The server fills the decoded
hello's roots, modes, profiles and held report from the body, and then the
existing hello branch runs unchanged. Registration and re-adoption therefore
still happen in one step, after the whole report is known.

**Runner.** There is nothing to read and no queue (B10). The runner's control
callback stays as it is. The answer's handling changes only as §5.2 describes.

### 5.4 Authentication (B8)

The hello's body is read only after `pskGate.Check` has verified the runner's
signature and enrolment and answered `ok`. The hello branch is reached only then
(`pskDispatchIdentity`, `server/server.go` `handleConnection`). An
unauthenticated peer can still open streams, as today; trsf's per-stream flow
window bounds what it can make the server buffer, and nothing reads that
buffer. The body is protected by the same authenticated, encrypted connection
as every message after the handshake. The body's `held` report is checked
against the log exactly as the inline one is (`readoptHeldTasks`); nothing in
it grants authority (hold spec D6).

### 5.5 Mixed versions (G5)

| Server | Runner | What happens |
|---|---|---|
| old | old | today |
| new | old | the runner never sets `bodies_v2`, so it gets today's accepted id list and never receives a new shape |
| old | new | a runner whose hello exceeds the budget streams it; the old server cannot decode it and answers the retryable `no_identity`, so the runner retries until the server is upgraded (B6). Over a path wider than the budget that hello used to arrive inline: this is a regression until the server restarts. A runner whose hello fits sends it inline; the old server answers with an id list and without `accepted_bitmap_present`, and the runner reads that list as today. It streams nothing else, because the answer lacks `reads_streamed_bodies` |
| new | new | the runner streams whatever does not fit; the answer carries a bitmap |

The restart order stays server first, and the old|new row relies on it: its
regression lasts only until the server restarts. `scripts/wire-skew-check.sh`
runs as part of landing.

### 5.6 What changes for the operator

Nothing is visible when every message fits.

- **When a message is streamed**, the runner logs it at info level with the
  message, its inline size and the budget, so a configuration that crossed the
  budget can be seen.
- **A failed body read** is logged at warn level by the server. A failed
  `RunnerConfig` body also shows as the runner's roots-file error (§5.3).
- **`max_tasks` above 8192** is refused with an error that names the limit: at
  startup the runner does not start; on a reread it is an ordinary reread
  failure.

There are no new fields in `ls`, the TUI or the WebUI.

## 6. Verification

- Unit tests:
  - the body round trips;
  - the byte-identical encodings toward an old peer (§5.1);
  - the inline/streamed decision at the budget boundary, including over ws;
  - the bitmap: its bit order, a wrong length read as nothing accepted, and
    8192 tasks fitting the budget;
  - `max_tasks` 8192 is accepted and 8193 is refused, both as a flag and in
    the file.
- Server:
  - Order: a hello whose body is streamed, followed at once by a runner message
    for a held task. Assert that registration, then re-adoption, then that
    message happen, in that order.
  - B8 per message: a hello body of 1 MiB + 1 B, and a hello stream that never
    completes, each end the connection with nothing registered. A failed
    `RunnerConfig` body leaves the connection and its bound tasks alone and
    sets `RootsFileError`.
  - B11: close the connection while a hello body is still being read. Assert
    that the registry has no entry for it afterwards and no task was
    re-adopted onto it.
  - B12: a streamed ack whose body arrives within the second timeout is
    counted; one that misses it is not.
- Runner: an answer carrying a bitmap kills exactly the children whose bits are
  clear, using the order of the report it sent.
- End to end: a real server and runner, with a test-only override that sets
  the budget below the hello's size so that the stream path runs over loopback.
  It covers the hold (the ack is streamed), a deliberate server restart, and
  re-adoption of more tasks than fit inline. Every task must come back
  `detached` and keep its board ticket.
- Real UDP: one run in `scripts/netem-lab` with a hello above the real budget,
  showing that registration and re-adoption succeed where `0dde8523` never
  registers.
- `TestRunnerConfigFitsDatagram` moves to the real roots' lengths (14 roots,
  22–56 B). `TestPskAuthRequestRunnerAuthFitsDatagram` stays: it now asserts
  that a typical hello is still inline, which is what keeps it decodable by an
  old server.
- Hold spec §6b gets a note that the `K` guard was superseded by this spec.

## 7. Left to the builder

- Where the server's per-connection queue lives: a field of `RunnerHandler`,
  or a small type beside it. Its lifetime is fixed by B11.
- The name and shape of the test-only budget override.
- How `readoptHeldTasks` reports accepted indexes: an extra field on
  `ReadoptResult` or a parallel slice.
- The read timeout: `readAgentPayloadStream` has none of its own, so B8's 10 s
  and B12's ack timeout are added around it.
