# Runner control bodies streamed Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A runner registers, holds and re-adopts over UDP whatever its roots, profiles and held tasks (up to 8192 tasks). It does this by streaming the hello's lists, the hold ack and a reread `RunnerConfig` when they do not fit one datagram, and by answering with an accepted bitmap instead of an id list.

**Architecture:**
- **Runner, sending.** One sender-side helper decides per message whether to send inline or streamed. It streams only when `CheckControlMessage` refuses the inline form.
- **Server, receiving.** The server reads streamed bodies off its receive loop. It queues each connection's later runner messages behind the body being read, and its teardown waits for any read in flight.
- **Answer.** A runner announcing `bodies_v2` is answered with a bitmap over the order of its report. The runner keeps that order for each connection.

**Tech Stack:** Go; `.bgn` schema regenerated with `make protoregen`.

**Spec:** `docs/superpowers/specs/2026-12-04-runner-control-bodies-streamed-design.md` (B1–B12).

## Global Constraints

- **Streaming predicate.** Stream only when `protocol.CheckControlMessage(transport, budget, len(inline))` fails, which happens only over `udp`. Never stream over ws (B5).
- **What the runner may stream.**
  - The hello may always be streamed when it does not fit.
  - The hold ack and `RunnerConfig` may be streamed only after this connection's answer carried `reads_streamed_bodies`. Otherwise, send nothing and log the `CheckControlMessage` error (B6).
- **Server body limits (B8, B12).**
  - It reads a body only after the gate answered `ok`, and reads at most `1 << 20` bytes.
  - Time limits: a hello or `RunnerConfig` body must complete within 10 s of its message. An ack body gets one more `HoldAckTimeout` after `hold_tasks_ack_streamed` arrives.
- **Server, on a failed body read (B8).**
  - **hello**: `KickConn`.
  - **`RunnerConfig`**: drop the reread, keep the connection, and set `RootsFileError` to `roots reread not received: <why>`.
  - **ack**: count no ack for that runner.
- **Accepted bitmap (B10).**
  - Bit *i* is byte `i/8`, bit `i%8` counted from the LSB, and refers to report index *i*.
  - The length is `ceil(n/8)`. Any other length means nothing is accepted.
  - The bitmap is sent on every answer to a `bodies_v2` runner.
- **`max_tasks` upper bound: 8192**, as a flag and in the roots file, at startup and on a reread (B10).
- **Toward an old peer, every message is byte-identical to today (G4).** New trailing fields sit behind bits an old peer never sets.
- **Teardown (B11).** `RunnerHandler.ConnectionClosing(cid)` runs before `registry.Remove` in `handleConnection`. A serve that starts after the connection began closing does nothing.
- **Tests.**
  - Run them with `make test`. Never run a bare `go test`.
  - For one package: `env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID -u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE -u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER go test ./<pkg>`.
  - Integration: `make test-integration`.
- **Public repository.** No local hostnames, IPs or private paths in committed files or messages. Stage files by explicit path only.

## Review Focus

1. **A runner reconnects after a failed hello body.** Its second hello's report order may differ from the first. The bitmap must be read against the order of the hello sent **on that connection**. Test in Task 6.
2. **A ws runner whose hello is far over 1170 B** never streams it. It sends the inline hello exactly as today. Test in Task 6.
3. **A `bodies_v2` runner answered by a server that is shutting down (`declined`).** The bitmap is empty and must be ignored: the runner keeps every child. Test in Task 4 (server) and Task 6 (runner).
4. **A roots reread that fires while the hello body is still being read.** The server serves the `RunnerConfig` after the registration, not before it (as an unknown runner) and not dropped. Test in Task 3.
5. **The answer arrives before `dispatchRunnerRequest` has handled it.** The `RunnerConfig` that `OnConnected` sends must already see `reads_streamed_bodies`, so the flag is recorded in `noteHello`, before `helloSeen` closes. Test in Task 7.

---

### Task 1: Schema and the bitmap

**Files:**
- Modify: `runner/protocol/message.bgn`, regenerated `runner/protocol/message.go`
- Create: `runner/protocol/accepted_bitmap.go`
- Test: `runner/protocol/bodies_streamed_test.go`, `runner/protocol/roots_reload_test.go`

**Interfaces — Produces:**
- **Formats:** `RunnerHelloBody`, `TaskIDList`, `RootsBody` and `HoldTasksAckStreamed`, exactly as spec §5.1.
- **`RunnerHello` bits:** `BodyStreamed()`, `BodiesV2()`, `BodyStreamId()`.
- **`RunnerHelloResponse` bits:** `AcceptedBitmapPresent()`, `ReadsStreamedBodies()`, `AcceptedBitmap()`.
- **`RunnerConfig` bits:** `RootsStreamed()`, `RootsStreamId()`.
- **New message kind:** `RunnerMessageType_HoldTasksAckStreamed`, with its `RunnerMessage` arm.
- **Bitmap helpers:**
  - `func EncodeAcceptedBitmap(n int, accepted func(i int) bool) []byte`
  - `func DecodeAcceptedBitmap(bm []byte, n int) (accepted []bool, ok bool)` returns `ok=false` when `len(bm) != (n+7)/8`.
- **Constant:** `const MaxRunnerTasks = 8192`

- [ ] **Step 1: Write the failing tests** in `bodies_streamed_test.go`:
  - `TestRunnerHelloBodyRoundTrip`: 3 roots, modes, 2 profiles, a report with 2 held tasks. Encode, decode, then compare fields.
  - `TestStreamedFieldsAbsentByDefault`: take a `RunnerHello`, a `RunnerHelloResponse` and a `RunnerConfig` built as today, with no new bit set. Assert that `Append` produces the same bytes as with these fields left at zero, and that the length equals the length computed before the change. Pin the lengths for the fixtures as literal ints taken from `0dde8523`.
  - `TestHelloStreamIdTrails`: with `body_streamed` set, the encoding is 8 bytes longer and decodes back to the same id. The same check for `RunnerConfig.roots_streamed`.
  - `TestAcceptedBitmapOrder`: for n=10 with indexes {0, 3, 9} accepted, the result is `[]byte{0x09, 0x02}`, and it decodes back.
  - `TestAcceptedBitmapWrongLength`: `DecodeAcceptedBitmap([]byte{0xff}, 9)` returns `ok=false`.
  - `TestAnswerWithFullBitmapFitsDatagram`: a `RunnerRequest` carrying a `RunnerHelloResponse` with a bitmap for 8192 tasks, framed with the AppKind byte, passes `CheckControlMessage("udp", 1170, n)`.
  - `TestHoldTasksAckStreamedRoundTrip`.
- [ ] **Step 2: Run** `env -u … go test ./runner/protocol -run 'Body|Streamed|Bitmap|HoldTasksAckStreamed'`. Expected: FAIL (undefined).
- [ ] **Step 3:** Edit `message.bgn` (spec §5.1) and run `make protoregen`. Then write `accepted_bitmap.go` with `MaxRunnerTasks` and a comment that cites B10.
- [ ] **Step 4:** In `roots_reload_test.go`, change `TestRunnerConfigFitsDatagram` to 14 roots with path lengths `[]int{22, 28, 36, 38, 40, 40, 42, 47, 48, 50, 53, 53, 55, 56}`, plus a 256 B error. It still has to pass.
- [ ] **Step 5: Run** the protocol package. Expected: PASS. Then run `make test`. Expected: PASS, because the server and runner ignore the new bits.
- [ ] **Step 6: Commit** `runner/protocol/message.bgn runner/protocol/message.go runner/protocol/accepted_bitmap.go runner/protocol/bodies_streamed_test.go runner/protocol/roots_reload_test.go`.

### Task 2: `max_tasks` ≤ 8192

**Files:**
- Modify: `runner/roots.go` (`maxMaxTasks` becomes `protocol.MaxRunnerTasks`), `cmd/agent-runner/main.go` (flag validation near the existing `--max-tasks must be >= 1` check, plus the help text)
- Test: `runner/roots_test.go`, `cmd/agent-runner/rootsfile_test.go`, or the existing config-validation test file in `cmd/agent-runner`

- [ ] **Step 1: Failing tests:**
  - `TestRootsFileMaxTasksBound`: `"max_tasks":8192` parses, and `8193` errors with a message containing `8192`.
  - `TestMaxTasksFlagBound`: `--max-tasks 8193` fails validation with `8192` in the message, and `8192` passes.
- [ ] **Step 2: Run.** Expected: FAIL, because 8193 is accepted today.
- [ ] **Step 3: Implement.** `--max-tasks` help: `(1..8192)`. Since `ParseRootsConfig` is what a reread uses, a reread is refused through the existing failure path.
- [ ] **Step 4: Run** both packages. Expected: PASS.
- [ ] **Step 5: Commit.**

### Task 3: Server reads streamed bodies in order; teardown waits

**Files:**
- Create: `server/runner_bodies.go` (the per-connection queue, the body reader, `ConnectionClosing`)
- Modify: `server/runner_handler.go` (`Handle` goes through the queue; the hello merge), `server/server.go` (`handleConnection` calls `s.runnerHandler.ConnectionClosing(session.ConnectionID())` right before `s.registry.Remove`)
- Test: `server/runner_bodies_test.go`

**Interfaces — Produces:**
- `func (h *RunnerHandler) ConnectionClosing(cid objproto.ConnectionID)`
- `func readRunnerBody(ctx context.Context, conn ConnHandle, streamID uint64, max int) ([]byte, error)`. It uses `waitReceiveStream` and `ReceiveStream.ReadDirectContext`, cancels the stream when it fails, and returns an error past `max`.
- `RunnerHandler` fields: `HelloBodyTimeout`, `ConfigBodyTimeout`, `AckBodyTimeout time.Duration`. A zero value means 10 s, 10 s and `defaultHoldAckTimeout` respectively. `server.go` wires `AckBodyTimeout` from `s.cfg.HoldAckTimeout`.
- `Handle` keeps its signature. A message that names a body marks the connection busy and starts one goroutine. Later messages for that cid are copied into the queue (spec §5.3, steps 1–3).

- [ ] **Step 1: Failing tests.** Use `newTestHandler`, `fakeConn.recvByID`, and a blocking fake `trsf.ReceiveStream` whose `ReadDirectContext` waits on a channel or the ctx.
  - `TestStreamedHelloRegistersAfterTheBody`:
    - Send a hello with `body_streamed` whose body holds 2 roots. Then send a `RunnerConfig` (1 root) at once.
    - Before the body is released, assert that `Registry.Get(cid)` is absent.
    - After it is released, assert that the runner is registered with 2 roots, and then that the queued `RunnerConfig` applied (1 root).
  - `TestStreamedHelloBodyTooLargeKicks`: the body is `1<<20 + 1` bytes. Assert `KickConn` was called with the cid and nothing is registered.
  - `TestStreamedHelloBodyTimeoutKicks`: `HelloBodyTimeout = 50ms`, and the stream never completes. Assert it was kicked and nothing is registered.
  - `TestConnectionClosingDuringBodyRegistersNothing`:
    - Start a streamed hello whose stream blocks, then call `ConnectionClosing(cid)` from another goroutine.
    - Assert that `ConnectionClosing` returns, that the read's ctx was cancelled, and that nothing is registered.
    - Then release the stream. Assert that still nothing is registered.
  - `TestStreamedHelloCarriesTheHeldReport`: wire `OnHeldTasksReported` to record its argument. Assert that it receives the body's `held.tasks` (2 entries) and the body's `hold_id`.
- [ ] **Step 2: Run** `env -u … go test ./server -run 'StreamedHello|ConnectionClosing'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - The merge: decode `RunnerHelloBody` and copy its lists and `held` into the decoded hello. Set `root_modes_present` when there are roots, then serve a `RunnerMessage{hello}` through `h.router().Serve`.
  - `ConnectionClosing`: set `closed` under the queue lock, cancel the read ctx, and wait for the goroutine. The goroutine re-checks `closed` under the same lock before each serve.
- [ ] **Step 4: Run** the tests above, then `make test`. Expected: PASS.
- [ ] **Step 5: Commit.**

### Task 4: The answer carries the bitmap

**Files:**
- Modify: `server/readopt.go` (`ReadoptResult.AcceptedIdx []int`, the report indexes accepted, filled in the same loop as `Accepted`), `server/runner_handler.go` (hello branch)
- Test: `server/readopt_bitmap_test.go`

**Interfaces — Consumes:** `protocol.EncodeAcceptedBitmap` (Task 1).

**Produces:** for a hello with `BodiesV2()`, the answer has `accepted_bitmap_present=1`, `reads_streamed_bodies=1`, a bitmap over the report's `held.tasks`, and an empty inline `accepted`. For any other hello, the answer is unchanged.

- [ ] **Step 1: Failing tests** (pattern: `TestReadoptRequiresTaskHoldIdAndIdentity` in `server/hold_test.go`):
  - `TestBodiesV2AnswerIsABitmap`: report 3 held tasks, of which index 1 is refused (hold id mismatch). Decode the sent `RunnerHelloResponse`. Assert that `DecodeAcceptedBitmap(bm, 3)` returns `[true, false, true]`, that `Accepted` is empty, and that `ReadsStreamedBodies()` is set.
  - `TestOldHelloGetsTheIdList`: the same report without `bodies_v2`. Assert that the answer bytes carry `Accepted` with 2 ids and that neither new bit is set.
  - `TestDeclinedBodiesV2Answer`: while shutting down (`shuttingDown` stored true), assert `Declined()`, a zero-length bitmap present, and `ReadsStreamedBodies()` set.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run**, then `make test`. Expected: PASS.
- [ ] **Step 5: Commit.**

### Task 5: Streamed `RunnerConfig` and hold ack on the server

**Files:**
- Modify: `server/runner_handler.go` (route and dispatch for `HoldTasksAckStreamed`; `RunnerConfig` with `roots_streamed`), `server/runner_bodies.go`, `server/registry.go` (`SetRootsFileError`), `server/gate/storeaccess.go` (list `Registry.SetRootsFileError`), `server/hold.go` (`RunHoldSequence` extension), `server/server.go` (wire `OnHoldTasksAckPending`)
- Test: `server/runner_bodies_test.go`, `server/hold_streamed_ack_test.go`

**Interfaces — Produces:**
- `func (r *Registry) SetRootsFileError(id objproto.ConnectionID, text string) (RunnerEntry, bool)`. It is followed by `OnRunnerUpdated`, as `UpdateConfig` is.
- `RunnerHandler.OnHoldTasksAckPending func(identityHex string)`, called on the receive loop when `hold_tasks_ack_streamed` arrives, before the body is read.
- The body read completes into a `protocol.HoldTasksAck{HoldId, Tasks}` handed to the existing `OnHoldTasksAck`.
- `func (s *Server) deliverHoldTasksAckPending(identityHex string)`. `holdRespCh` entries gain a `pending chan struct{}` (buffer 1). In `RunHoldSequence`'s per-runner select, `pending` starts one more `ackTimeout` timer before it gives up on `ch`.

- [ ] **Step 1: Failing tests:**
  - `TestStreamedRunnerConfigApplies`: a registered runner (`newReloadRig`) sends a `RunnerConfig` with `roots_streamed` and a `RootsBody` holding 3 roots. Assert that the entry has 3 roots and that `updated` grew.
  - `TestStreamedRunnerConfigFailureKeepsTheConnection`: the body never completes, with `ConfigBodyTimeout = 50ms`. Assert:
    - `KickConn` was not called;
    - the roots are unchanged;
    - `RootsFileError` starts with `roots reread not received:`;
    - a following `RunnerConfig` (inline) applies.
  - `TestStreamedAckWithinExtensionIsCounted`:
    - Set `HoldAckTimeout = 100ms` and register a runner holding 1 task.
    - Run `RunHoldSequence` in a goroutine.
    - At 60 ms, call `deliverHoldTasksAckPending`. At 150 ms, deliver the ack for the task.
    - Assert that it returns 1.
  - `TestStreamedAckPastExtensionIsNotCounted`: the same, but the ack arrives at 250 ms. Assert that it returns 0.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run**, then `make test`. Expected: PASS. The gate tests that enumerate runner message kinds and store effects must pass with the new entries.
- [ ] **Step 5: Commit.** `server/gate/storeaccess.go` is in this commit. `land.py` will print the authorization-boundary block for it.

### Task 6: The runner streams its hello and reads the bitmap

**Files:**
- Create: `runner/control_send.go`
- Modify: `runner/connect.go` (`sendRunnerMergedHandshake`, `buildRunnerHello`, `driveAfterConn`, the `RunnerHelloResponse` branch of `dispatchRunnerRequest`), `runner/hold.go` (`heldReport` returns its order), `runner/connect.go` `Config` (test-only `ControlBudgetOverride int`)
- Test: `runner/control_send_test.go`, `runner/hello_streamed_test.go`

**Interfaces — Produces:**
- The sink:
  ```go
  type controlSink struct {
      Send             func([]byte) error
      CreateSendStream func() trsf.SendStream // nil: cannot stream
      Transport        string                 // "udp", "ws", ...
      Budget           func() int             // MaxDatagramSize now
  }
  ```
- `func sinkFor(pc *peer.Conn, cfg Config) controlSink`. When `cfg.ControlBudgetOverride > 0`, `Transport` is `"udp"` and `Budget` returns the override. That is how tests reach the stream path over loopback.
- `func sendInlineOrStreamed(ctx context.Context, s controlSink, inline []byte, body []byte, streamed func(streamID uint64) ([]byte, error), peerReads bool) (streamedSent bool, err error)`. It implements spec §5.2, steps 1–4, and logs at info level when it streams.
- `sendRunnerMergedHandshake(ctx, s controlSink, transcript, cfg, respCh) (sentHeld []protocol.TaskID, err error)`. The hello always sets `bodies_v2`.
- `Session.sentHeld []protocol.TaskID`, set by `driveAfterConn` from the handshake's result.
- In the answer branch:
  - when `AcceptedBitmapPresent()` and not `Declined()`, map the bitmap over `session.sentHeld` with `DecodeAcceptedBitmap`. A `false` from it means an empty accepted set;
  - otherwise read `Accepted` as today.

- [ ] **Step 1: Failing tests:**
  - `TestSendInlineOrStreamedFits` and `TestSendInlineOrStreamedOverWs`: no stream is created and the inline bytes are sent unchanged, including when an over-budget message goes over `ws`.
  - `TestSendInlineOrStreamedStreams`: `udp`, a budget of 100, a 300 B inline message. Assert that the fake stream received the body and was closed, and that the message sent carries the stream id.
  - `TestSendInlineOrStreamedPeerCannotRead`: with `peerReads=false`, nothing is sent and the error is returned.
  - `TestHelloStreamedOverBudget`: a `Config` with 20 roots, `ControlBudgetOverride: 400`, and a fake sink. Assert that the sent `PskAuthRequest`'s hello has `BodyStreamed()` and empty inline lists, and that the stream holds a `RunnerHelloBody` with 20 roots.
  - `TestHelloInlineSetsBodiesV2`: a small `Config`. The hello is inline with `BodiesV2()` set.
  - `TestBitmapReadAgainstTheSentOrder`: arm a hold with 3 tasks, call `sendRunnerMergedHandshake` (capture `sentHeld`), then feed an answer whose bitmap accepts only `sentHeld[2]`. Assert that the other two children are cancelled and that `sentHeld[2]` is kept (Review Focus 1).
  - `TestDeclinedBitmapKeepsChildren` (Review Focus 3).
- [ ] **Step 2: Run** `env -u … go test ./runner -run 'SendInlineOrStreamed|HelloStreamed|HelloInline|Bitmap|DeclinedBitmap'`. Expected: FAIL.
- [ ] **Step 3: Implement.** `heldReport` already builds its `tasks` slice; return that slice's ids as `sentHeld`. Update the existing callers of `sendRunnerMergedHandshake` in `runner/connect_test.go` to the new signature.
- [ ] **Step 4: Run**, then `make test`. Expected: PASS.
- [ ] **Step 5: Commit.**

### Task 7: The runner streams the hold ack and `RunnerConfig`

**Files:**
- Modify: `runner/hold.go` (`handleHoldTasks`), `runner/roots_watch.go` (`SendRunnerConfig`), `runner/hold.go` `TaskRegistry` (`serverReads TaskSender`), `runner/connect.go` (`noteHello` records the bit; the registry gets the sink)
- Test: `runner/control_send_test.go`, `runner/roots_watch_test.go`

**Interfaces — Consumes:** `sendInlineOrStreamed`, `controlSink` (Task 6).

**Produces:**
- `func (r *TaskRegistry) setServerReadsStreamed(s TaskSender)`, which sets the flag only while `r.sender == s`. `setSender` clears it.
- `func (r *TaskRegistry) serverReadsStreamed() bool`.
- The registry keeps the current connection's `controlSink` beside `sender`, set in `driveAfterConn`.
- `noteHello` decodes `ReadsStreamedBodies()` and calls `setServerReadsStreamed` **before** it closes `helloSeen` (Review Focus 5).

- [ ] **Step 1: Failing tests:**
  - `TestHoldAckStreamedWhenServerReads`: a hold of 80 live tasks (16 B each, over a 1170 B budget), with `ControlBudgetOverride: 1170` and the flag set. Assert that the sent message is `HoldTasksAckStreamed` and that the stream holds a `TaskIDList` of 80 ids.
  - `TestHoldAckNotSentWhenServerCannotRead`: the same, without the flag. Assert that nothing is sent and the error is logged, which is today's outcome made visible.
  - `TestRunnerConfigStreamedWhenServerReads`: 40 roots of 50 B each with the flag set. Assert `RootsStreamed()` and that the body holds a `RootsBody` of 40 roots.
  - `TestReadsStreamedRecordedBeforeHelloSeen`: feed a `RunnerHelloResponse` with `reads_streamed_bodies` through `bufferOrDispatch` with dispatch not yet active. Assert that `serverReadsStreamed()` is true at the moment `helloSeen` is closed.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run**, then `make test`. Expected: PASS.
- [ ] **Step 5: Commit.**

### Task 8: End to end, real UDP, docs

**Files:**
- Create: `integration/streamed_hello_hold_e2e_test.go`
- Modify: `docs/superpowers/specs/2026-09-10-task-hold-across-server-restart-design.md` (§6b: one note, "Superseded: the `K` guard was never built; see `2026-12-04-runner-control-bodies-streamed-design.md`"), `docs/operations.md` ("Runner roots": `max_tasks` ≤ 8192), `.claude/commands/runner-up.md` (the same limit, if it states a range)

- [ ] **Step 1: Write the e2e test** `TestStreamedHelloReadoptsHeldTasksAcrossDeliberateRestart`. Model it on `integration/dial_record_hold_e2e_test.go`.
  - **Setup.**
    - A dial-mode runner with `ControlBudgetOverride: 300`, 6 roots of about 40 B and `MaxTasks: 3`, driven by `connauth.PersistLoop` over `runner.ConnectWith` / `runner.OnConnect`.
    - A server with `HoldWindow: 30s`.
  - **Steps and assertions.**
    1. Open 3 interactive sessions.
    2. Assert `RunHoldSequence()` returns 3.
    3. Stop the server and start a second one on the same data dir.
    4. Assert that all 3 tasks come back `Detached`.
    5. Assert that the runner's `ls` row has 6 roots, which proves the streamed hello registered.
  - **Constraint.** A streamed message's own inline form (the hello with its lists empty, about 170 B, or the 26 B `hold_tasks_ack_streamed`) must still fit the budget. A single override small enough to push a 3-task ack (68 B) onto a stream would also refuse the streamed hello.
  - **The streamed ack.** The test must also exercise it. Shape the override so the ack's decision can see a smaller budget than the hello's: a second test-only field, or a per-message function, as spec §7 leaves to the builder. Assert that the ack was streamed. The runner's info log line, captured through `cfg.Logger`, is enough.
- [ ] **Step 2: Run** `make test-integration` with `-run StreamedHello` (`GO_TEST_ENV` from the Makefile). Expected: PASS. If anything fails, debug it; do not loosen the assertions.
- [ ] **Step 3: Real UDP.**
  - Start `scripts/netem-lab/netem-lab.py --name sb up --profile lan --transport udp -- <20 --roots of about 50 B each>`.
  - Assert that the runner registers (`exec cli -- harness-cli ls` shows the row with 20 roots).
  - Repeat with the `0dde8523` binaries (`git worktree add` at that commit, then `make build`). Assert that it does not register within 30 s.
  - Record both commands and both outputs in the ledger. Then run `netem-lab.py --name sb down`.
- [ ] **Step 4: Docs edits.** Read each file in full, then edit it with the Edit tool.
- [ ] **Step 5:** `make test`, then commit.
