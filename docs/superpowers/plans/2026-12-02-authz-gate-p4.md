# Authorization gate — Phase 4 implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Read `.claude/skills/implementation-pitfalls/SKILL.md` first.

**Goal:** Put every remaining entry point a remote peer reaches — pubsub,
board effects and reads, runner messages, telemetry answers and watcher fires
— behind `server/gate`, as spec §5.7 and §7 P4 describe.

**Spec:** `docs/superpowers/specs/2026-11-29-authz-gate-design.md` — §1 S2,
S3, §5.2, §5.5 (last row), §5.7, §5.8 G2/G3/G5, §6.1 B2/B4, §6.2 F6/F14, §7
P4, §8 V1–V5, decisions D13, D16–D18, D20.

## Problem and intended result

P1–P3 put TaskControl requests and the store reads behind the gate. Four entry
points still decide authorization outside it (spec S2):

- **pubsub.** `authorizeJoin` decides by the handshake ROLE
  (`pubsub_authz.go:26`), and a `Subscriber` with no authorizer allows every
  JOIN and every publish (`pubsub/pubsub.go:167`, S3). The per-publish filters
  already resolve a `gate.Principal`, but from closures in `server.go:New`.
  The parent hop's `tasks.status` event is redacted by clearing fields
  (`redactTaskStatusEvent`, F14) — I10's shape.
- **Board.** The server checks reach (`Publishable`, `PublishableBy`,
  `GrantableBy`, `Readable`, `Subscribes`) and then calls the raw `Board`
  effect or read in the same handler; nothing ties the effect to the check.
  A board with no reach source allows everything (`agentboard/reach.go:99`
  and siblings, S3).
- **Runner messages.** `RunnerHandler.Handle` switches over the message kind.
  Task reports check ownership (`acceptTaskReport`), `forward_ended` and
  `exec_run_finished` take internal permits, but `remote_forward_conn`,
  `forward_setup_result` and `data_plane_finished` act on whatever id the
  sending runner names (I9).
- **Telemetry answers.** `telemetryPending.deliver` matches only the request
  id, a dense counter, and is handed no connection (`dispatch.go:117`): any
  peer can answer a question put to another.

Watchers (F6) check the requester's authority when they are armed and never
again; a fire after revocation reaches the notify egress or the requester's
topic (findings F6, reproduced).

Intended result: each of these entry points decides through `gate`, its
effect takes a gate value, and §6.1 B2/B4 plus the decided F6 (D16/D20) and
F14 (D18) changes are the only answers that differ.

## Decisions this plan rests on

| # | decision | source |
|---|---|---|
| D16/D20 | F6: notify and board watchers are checked again at fire against the requester's identity resolved then; a closed connection is not a revocation | operator, 2026-12-01 / 2026-12-02 |
| D17 | the board read wrappers are built here, with the effect wrappers | operator, 2026-12-01 |
| D18 | F14: the parent hop's status event is projected as `parentRow` projects the list row | operator, 2026-12-01 |
| D13 | `agentboard` does not import `gate` | spec |

Decisions taken by this plan (author). None changes an answer outside §6.1,
D18 and D20:

- **P-1 Runner identity.** `gate` gains `identityRunner` and
  `RunnerIdentity(protocol.RunnerID)` (spec §5.2). It is recorded by a new
  `gate_facts.go:RecordRunnerIdentity(cid, runnerID)`, called only after
  `Registry.Add` accepted the hello (G3 lists it). A runner connection before
  its hello holds `identityNone`, as today.
- **P-2 JOIN by identity.** `authorizeJoin` takes the subscriber's
  `gate.Identity`, not its role: a runner identity and no identity are refused
  every JOIN; operator and task identities are answered as today (the
  notifications topic needs a global visible set, the retired `task.*.log` is
  refused, every other topic is allowed and filtered per publish). Today a
  runner-role connection is refused by role whether or not it sent a hello;
  after P-1 both of its states are refused by identity, so no answer changes.
- **P-3 Topic permits.** `Permit[L]` gains an unexported `topic string` and
  `CoversTopic(topic string) bool` (false for `""`). A board permit's
  `target` is the acting task's hex (`""` for the operator), so a wrapper that
  stamps `from_task` checks the stamp against the permit, and a permit minted
  for one task cannot publish as another.
- **P-4 Board decisions through Facts.** `gate.Facts` gains
  `BoardPublishable(cid, topic)`, `BoardPublishableBy(task, topic)`,
  `BoardGrantableBy(task, topic)`, `BoardReadable(cid, topic)` and
  `BoardSubscribes(cid, topic)`, each answering agentboard's own function for
  the agent board state the connection `cid` holds (false when it holds none).
  `gateFacts` reaches the state through a non-creating lookup —
  `getOrCreateAgentConn` creates an entry and must not be what a Facts read
  calls. The decision stays agentboard's (anti-goal: no second copy in gate).
- **P-5 BoardSend.** A task granted `board_send` publishes operator-face to any
  topic: `RequestNeed` gives BoardSend no board-reach requirement, and the
  handler checks none (`boardPublish`). Its `Board.Send` takes a
  `Permit[TopicAdmitted]` the Router mints for a `Topic()` route
  (`Call.TopicPermit()`), covering the request's topic. Spec §5.7 lists
  BoardSend among the reach-guarded sends; that reading would add a check
  today's answer does not have, so this plan keeps today's answer (D8).
- **P-6 Own-state board calls stay unwrapped.** `Subscribe`, `Unsubscribe`,
  `Wait`, `Inbox`, `InboxAdvance`, `Contacts`, `ListSubscriptions`,
  `RetractSeq` act on the calling connection's own `ConnState`, and agentboard
  decides reach inside them (spec §5.7 already leaves `Subscribe` / `Wait`).
  G2 lists their callers instead of a wrapper.
- **P-7 A fire for a target that no longer exists** skips the visibility half
  of D20's check and keeps the requester half. `fireProgressWatchers` runs
  for a pruned task after its entry is removed (`server.go` publish path), when
  no visible set contains it; the fire then carries only the id the requester
  armed with and the end status. Checking visibility there would drop every
  "task ended" fire for a pruned task, which D20 did not decide.
- **P-8 `revoke_data_plane_response` is `Self`.** Spec §10.5 lists it as
  `AnswersRequest`, but the server keeps no waiter for it (its only effect is
  a debug log naming the sender); as `AnswersRequest` every one would be
  dropped. `Self` keeps the log.
- **P-9 Answers through Facts.** `Facts.AwaitsAnswer(cid, kind AnswerKind,
  requestID uint32) bool`: telemetry by request id and the connection it was
  sent on; `establish_relay_response` and `authorize_data_plane_response` by
  the connection a waiter is registered for (today's `relayRespCh[cid]` /
  `dpRespCh[cid]`, so their answers do not change). `telemetryPending` records
  the connection each request left on.

## Baseline and constraints

- Start from current `main` (`79886136`). Before any code, run Procedure A of
  `landing-to-main`. The P3 record and the F13 fix (`362bc087`) are on it.
- No wire (`.bgn`) and no CLI/TUI/WebUI change. No new capability, scope rule
  or refusal message. The changed answers are exactly: B2, B4, F6 (D20), F14
  (D18, byte-identical today, a new field hidden). F1, F4, F5, F7–F12 stay as
  recorded (F9: `task_pruned` stays unfiltered).
- `server/gate` keeps its import boundary: not `server`, not `agentboard`, no
  store or transport implementation. `agentboard` does not import `gate`.
- Existing tests keep their assertions. A test that relied on a nil reach
  source or nil authorizer sets one (B4); it does not loosen what it asserts.
  The F6 finding tests assert today's firing and are rewritten by Task 4 to
  assert the decided answer, red first against the pre-Task-4 code.
- Checks stay at their current positions and orders (spec anti-goals). In
  particular `agent send` keeps resolving the reply route before its reach
  check (reach spec D4), and the notify/board arm checks stay where they are.
- Every list in `server/gate/` keeps `file:function` entries with no reason
  column (D6). Stage explicit paths only.

## Implementation decisions

### Identity and pubsub (P-1, P-2, B4, F14)

`RecordRunnerIdentity` writes into the same `identities` map the client
handshake writes; a connection's teardown forgets it as it forgets a client's.
A displaced runner connection keeps its runner identity until teardown —
ownership questions ask `Facts` about the current connection (`RunnerOwnsTask`,
`RunnerCurrentFor`), never the identity alone.

`pubsub.Subscriber` with no authorizer refuses every JOIN (`Status_Forbidden`)
and every publish (B4). Production always installs one (`server.go`'s
`SetAuthorizer`); `pubsub` package tests install an explicit allow-all
authorizer.

The per-publish filters in `server.go:New` (notifications, task status, runner
status, conns, forwards, execs) become named `*Server` methods, so
`gate.ResolveCallers` names functions, not `New`. Their predicates do not
change.

F14: `redactTaskStatusEvent` is replaced by `parentStatusEvent(ev
protocol.TaskStatusEvent) protocol.TaskStatusEvent`, built from the zero event
by named fields and setters — the fields today's clearing leaves. Pinned as
`parentRow` is: an encoded-bytes pin of a fully populated event against the
old clearing as a test-only reference, a "leaves out exactly these fields"
test, and the wholesale-copy scanner (`TestParentRowIsBuiltFieldByField`'s)
applied to the new function.

### Board (P-3 – P-6, B4, D17)

Markers in `gate/permit.go`: `BoardReach`, `GrantReach`, `BoardRead`,
`BoardSubscribed`, `TopicAdmitted`. Minting:

| marker | minted by | operator | checks |
|---|---|---|---|
| `BoardReach` | `Principal.RequireBoardReach(cid, topic)` (agent verbs, await arm) / `RequireBoardReachBy(topic)` (operator-face task callers, watcher fire) | allowed, no Facts call — today's `IsOperator()` short-circuit | `BoardPublishable` / `BoardPublishableBy` |
| `GrantReach` | `RequireGrantReach(topic)` | allowed | `BoardGrantableBy` |
| `BoardRead` | `RequireBoardRead(cid, topic)` | — (agent face only) | `BoardReadable` |
| `BoardSubscribed` | `RequireBoardSubscribed(cid, topic)` | — | `BoardSubscribes` |
| `TopicAdmitted` | `Call.TopicPermit()` on a `Topic()` route | — | the Router's admission of the kind's central bit |

The server wrappers live in `server/board_effects.go` (effects) and
`server/board_reads.go` (reads). Each takes the permit, refuses unless
`CoversTopic` holds for the topic it acts on — and, for a send, unless the
permit's target is the `from_task` it stamps — and then calls the raw method.
`boardSend` takes a second `Permit[BoardReach]` for a declared reply-to topic
and refuses a non-empty reply-to it does not cover. Effects wrapped:
`Send` (AgentSend, BoardSend, both watcher fires), `Retain`, `ClearRetain`,
`Flush`, `Archive`, `SubscribeTask`, `UnsubscribeTask`, `Join`, `Leave`.
Archive reads by id (`ArchiveOf` → topic → reach) mint the permit for the
looked-up topic and pass the id with it; the wrapper re-reads the archive's
topic and refuses one the permit does not cover.

The operator-face board reads admitted by `board_observe` (`handleBoardRead`,
`handleBoardTopics`, `handleBoardSubscribers`, `handleBoardArchives`,
`handleBoardArchiveRead`) take `TopicPermit()` where the request names a topic;
`ListTopics` (no topic) takes the `Call`'s admission through a listing value,
as P3's `VisibleSet` does. Agent-face reads take `BoardRead` /
`BoardSubscribed` exactly where they call `Readable` / `Subscribes` today.

G2: the wrapped effects and reads move from `StoreEffects` / the listed
handlers to a new `gate.BoardWrapped` map (method → wrapper functions that may
call it); the own-state methods of P-6 are listed with their callers; the
remaining board effects (`Wake`, `PurgeSeq`, `PurgeTopic`, `ForceRetractSeq`,
`ArchivePurge`, `ClearContacts`, ticket/attach lifecycle) stay in
`StoreEffects` — no reach check guards them today (their kinds are admitted
by a central bit).

B4 in `agentboard`: every `r == nil` branch denies — `Readable`,
`Publishable`, `PublishableBy`, `GrantableBy`, `readableTargets` (delivers to
no one), `readableTopic`, `SubscribeTask` (`membership.go:50`, returns
`ErrNotPermitted`) and `joinable` (`membership.go:90`). `SetReach`'s comment
changes from "enforces nothing" to "allows nothing". agentboard's own tests
that build a bare board and exercise delivery, subscribe or join install a
test-only `ReachSource` that grants what the test asserts.

### Watchers (F6, D16, D20, P-7)

`idleWatcher` and the progress watcher store `requester gate.Identity` (from
`identityOf(cid)` at arm) in place of `protocol.TaskID`; the attribution they
stamp is `Identity.Task()`. Each fire calls one gate method:

```go
// RequireWatcherFire resolves id now. notify: the notify bit and target
// visible; board: board reach on topic (BoardPublishableBy) and target
// visible. A target that no longer exists skips the visibility half (P-7).
func RequireWatcherFire(f Facts, id Identity, sink protocol.AwaitSink, targetHex, topic string) (Permit[BoardReach], bool)
```

`RequireWatcherFire` is a package function because a fire has no request; G4
lists its callers (the idle and progress fire functions). The board fire sends
through `boardSend` with the returned permit. A refused fire is dropped with
one WARN (`watcher id`, `sink`, `target`), and the watcher is removed as a
delivered fire removes it. Reply watchers are unchanged.

The arm-time board check uses the requester's connection state (contacts of
that connection, `Publishable`); the fire uses `PublishableBy` (contacts of
any board state the task still holds). So a watcher armed on a topic the
requester reached only through a contact fires only while the task still
holds a board state with that contact. Its own `chat.<id>`, membership,
creator and child topics are unaffected. This follows from checking reach at
fire (D20) when the connection may be gone.

### Runner routes and telemetry (B2, G5)

`gate` gains, in `gate/runner_route.go`:

```go
type Owned struct{ /* unexported */ }
func OwnedTask(id protocol.TaskID) Owned
func OwnedForward(id uint64) Owned
func OwnedExec(id uint64) Owned
func OwnedDataPlane(grant [16]byte) Owned
func AnswersRequest(kind AnswerKind, requestID uint32) Owned
func Self() Owned
func Dead() Owned

type RunnerRoute[C Conn] struct {
	Names  func(*protocol.RunnerMessage) Owned
	Handle func(*RunnerCall[C])
}
func NewRunnerRouter[C Conn](f Facts, routes map[protocol.RunnerMessageType]RunnerRoute[C]) *RunnerRouter[C]
func (r *RunnerRouter[C]) Serve(conn C, msg *protocol.RunnerMessage)
```

`Serve` decides ownership from `Facts` and drops (one WARN: kind, sender,
named id) a message whose sender does not own what it names:

| route | owner check | today |
|---|---|---|
| `task_accepted`, `task_started`, `task_finished` | `Facts.RunnerOwnsTask(cid, taskHex)` (today's `Registry.ownsTask`) | same (`acceptTaskReport`) |
| `exec_run_finished` | `ExecOf(id)` + `RunnerCurrentFor(cid, e.RunnerID)` | same (`OnRunnerExec`) |
| `forward_ended` | `ForwardOf(id).RunnerCID == cid` | same (`OnRunnerForward`) |
| `remote_forward_conn`, `forward_setup_result` | `ForwardOf(id).RunnerCID == cid` | **none — B2** |
| `data_plane_finished` | `Facts.DataPlaneGrantRunner(grant) == cid` | **none — B2** |
| `establish_relay_response`, `authorize_data_plane_response` | `AwaitsAnswer(cid, kind, 0)` | same (waiter keyed by cid) |
| `hello`, `request_chained_relay`, `hold_tasks_ack`, `revoke_data_plane_response` | `Self` | — |
| `heartbeat`, `trsf_state_response` | `Dead`: dropped with today's "unhandled message kind" log | same |

`RunnerCall` hands the handler the ownership as the existing internal permit
types (`RunnerForwardReport`, `RunnerExecReport`) and new `RunnerTaskReport` /
`RunnerDataPlaneReport` values; `OnRunnerForward` / `OnRunnerExec` stop being
free constructors (their `InternalPermitCallers` entries go; the router mints).
`acceptTaskReport` is deleted. `gate.RunnerServeCallers` names
`runner_handler.go:Handle` (G4 shape). `OnChange` keeps firing after exactly
the kinds it fires after today.

Telemetry: `Dispatcher.OnTelemetryResponse` becomes `func(conn ConnHandle,
payload []byte)`; `deliverTelemetryResponse` asks `gate.AcceptAnswer(f, cid,
AnswerTelemetry, resp.RequestId)` (`Facts.AwaitsAnswer`) and drops a mismatch
with one WARN. A late answer to a forgotten request stays silent, as today.

G5: a test over every `RunnerMessageType` value 0–15 fails on one without a
route; `NewRunnerRouter` panics on a nil `Names` or `Handle`.

## Task 1 — Pins and inventory

- Pin, against current `main`, every answer the later tasks move, where no
  test pins it yet: board retain/flush/archive/membership refusals
  (`NotPublishable`, `NotReadable`, `NotFound`) for a confined task and their
  operator pass; agent send's reply-to refusal; each agent read verb's
  refusal for an unreadable topic; a runner-role connection's JOIN refused
  before and after its hello; a client JOIN right after the handshake allowed
  (Review Focus 4); each owned runner message from its owner accepted.
- Pin the parent hop's `tasks.status` event bytes for a fully populated
  `TaskStatusEvent` after `redactTaskStatusEvent`, with the clearing as a
  test-only reference and its sha256 (as `parent_row_pin_test.go`).
- Inventory with `server/store_access_scan_test.go`
  (`STORE_ACCESS_INVENTORY=1`) every `agentboard.Board` reference outside
  agentboard, and record per site: wrapped effect, wrapped read, own-state,
  or central-bit effect. Record it in this plan as P3 recorded Task 1.
- Write the B2 tests red now (they pass after Task 5): a second registered
  runner's `remote_forward_conn`, `forward_setup_result` and
  `data_plane_finished` naming the first runner's forward/grant are dropped,
  and the first runner's own are acted on; a telemetry answer from a
  connection other than the asked one is dropped (two peers polled at once,
  answers routed by connection and request id — Review Focus 5). Commit them
  skipped with `t.Skip("B2: Task 5")`, so main stays green.

### Task 1 record (2026-12-02)

**Pins.** Already pinned and not repeated: board retain / flush / archive /
membership refusals and operator passes (`board_retain_test.go`,
`board_archive_handler_test.go`, `board_membership_test.go`), agent send's
reply-to and guessed-route refusals, the agent read verbs' refusals
(`reach_handlers_test.go`, `agent_read_page_test.go`), a runner's JOIN
refused on every topic and a client's JOIN after its handshake
(`pubsub_authz_e2e_test.go`), `forward_ended` from another connection
(`runner_state_forward_test.go`). A runner's hello is part of its PSK
handshake (`RunnerHello` inside `PskAuthRequest`), so a runner connection
that speaks pubsub before its hello does not exist on the wire.
New: `parent_status_event_pin_test.go` pins the parent hop's event of a
fully populated `TaskStatusEvent` (every flag bit, the schedule id) after
`redactTaskStatusEvent` against the clearing as a test-only reference,
sha256 `8a54f82b…`.

**B2, written red.** `runner_route_b2_test.go`: run unskipped against this
revision, all four fail for the reason named — runner B's
`remote_forward_conn`, `forward_setup_result` and `data_plane_finished` for
runner A's forward / grant reach the handler, and A's telemetry question
takes B's answer. Committed skipped.

**Board inventory** (`TestStoreAccessInventory`, 75 references outside
agentboard):

- Reach-guarded effects → wrappers: `Send` (`handleAgentSend`,
  `fireIdleBoard`, `fireProgressBoard`; `boardPublish` under the BoardSend
  admission, P-5), `Retain` / `ClearRetain` (`handleBoardRetain`), `Flush`,
  `Archive`, and in `handleBoardMembership` `Join` (grant reach) and
  `SubscribeTask` / `UnsubscribeTask` / `Leave` (the target in
  `board_member`'s scope, not self).
- Agent-face reads → wrappers: `ListRetained` (`handleAgentListRetained`:
  `Readable` chooses the whole topic or the caller's own rows),
  `ListRetained` / `PageLive` (`handleAgentReadPage`, `Subscribes`),
  `Retained` (`handleAgentReadSeq`: seq → topic → `Subscribes`), `Archives`
  (`handleAgentArchives`, `Readable`), `ArchiveOf` / `ArchivePageLive`
  (`handleAgentArchiveRead`: id → topic → `Readable`).
- Operator-face reads → wrappers under the `board_observe` admission:
  `handleBoardRead` (`ListRetained`, `ListRetracted`, `Page`),
  `handleBoardTopics` (`ListTopics`, `RetentionOf`, `RetractedCount`,
  `RingFloor`), `handleBoardSubscribers`, `handleBoardArchives`,
  `handleBoardArchiveRead` (`ArchiveOf`, `ArchivePage`).
- Own-state (P-6), listed: `Inbox`, `InboxAdvance`, `Contacts`,
  `ListSubscriptions` + `IsMember` (self), `Subscribe`, `Unsubscribe`,
  `Wait`, `RetractSeq` (own rows), `NoteDelivered` (`deliveredBody`).
- Central-bit effects, unchanged: `ClearContacts`, `PurgeSeq`, `PurgeTopic`,
  `ForceRetractSeq`, `Wake`, `ArchivePurge` (+ its `ArchiveOf`),
  `MaxPayload`.
- Internal: attach / detach / ticket lifecycle (`establishAgentIdentity`,
  `removeAgentConn`, `boardkey.go`, `handleConnection`), wiring (`SetBoard`,
  `wireAgentBoardWake`), reply routing (`resolveReplyTarget`,
  `retireRepliedParent`).

## Task 2 — Runner identity, JOIN by identity, pubsub B4, F14

- P-1, P-2 as above; G3 lists `RecordRunnerIdentity`.
- B4 in `pubsub`; `pubsub` tests set an authorizer.
- Named filter methods; `ResolveCallers` loses `server.go:New`.
- F14 projection with its pin, field list test and scanner. Negative control,
  run once and recorded in the commit message: dropping one setter fails the
  pin naming the field.
- Tests: identity kinds × JOIN (none, runner, operator, task, a pruned task),
  nil authorizer refuses JOIN and publish.

### Task 2 record (2026-12-02)

- `gate.RunnerIdentity`, `Identity.Runner()`, `Identity.Client()`
  (`gate/identity_test.go`, red as a build failure first).
  `RunnerHandler.OnRunnerRegistered` fires after `Registry.Add` accepted the
  hello and is wired to `TaskHandler.RecordRunnerIdentity`; G3 covers
  `RunnerIdentity` (`gate_guard_test.go`).
  `TestRunnerRegistrationRecordsRunnerIdentity`.
- `authorizeJoin(id gate.Identity, topic)`; the connection's authorizer reads
  `identityOf(cid)` per JOIN. `TestAuthorizeJoinByIdentity` (none, runner,
  operator, a confined task). The pruned-task row of the plan's list is
  `identityTask`, which `Client()` admits; its per-publish filters show it
  nothing (a principal that holds nothing), as before.
- pubsub B4: `TestSubscribe_NoAuthorizerRefuses`, red (`Ok`) first. The
  "no authorizer publishes" case of `TestSubscribe_WritesWithoutPublishAreDropped`
  asserted the B4 behaviour and is gone; broker tests use `allowAll`, and
  server tests that subscribe without a handshake install the production
  decision (`joinAsConnection`).
- Filters: `connEventVisibleTo`, `forwardEventVisibleTo`, `execEventVisibleTo`
  (`pubsub_authz.go`); `ResolveCallers` names them and no longer `server.go:New`.
- F14: `parentStatusEvent` (`task_event_audience.go`) replaces
  `redactTaskStatusEvent`. Pin unchanged (sha256 `8a54f82b…`),
  `TestParentStatusEventLeavesOutExactlyTheListedFields`,
  `TestParentStatusEventIsBuiltFieldByField`. Negative control run once:
  removing `SetNoPty` fails the pin on the flag byte (`tmp1381: got 239,
  want 255`).
- `go test ./server/... ./pubsub/...` (HARNESS_* unset): ok.

## Task 3 — Board permits, wrappers, B4 in agentboard, G2

- `Permit` topic field, the five markers, the `Facts` board queries and their
  `gateFacts` implementation (non-creating lookup), the `Require*` methods and
  `Call.TopicPermit`.
- Wrappers; migrate every site Task 1 classified as wrapped; delete the inline
  checks they replace in the same commit as the call they guarded (no window
  where a site checks twice or not at all).
- G2: `gate.BoardWrapped`, the own-state list, `StoreEffects` shrunk;
  negative controls as fixtures: a raw `h.Board.Retain` in a handler, a
  method value of `Board.Send`, a wrapper called with a permit for another
  topic (refused at run time, test), a send stamped as another task (refused).
- B4 in agentboard and the test reach source.
- Gate tests: every `Require*` for operator / confined task / no identity /
  pruned principal; `CoversTopic("")` false. (A `BoardRead` permit passed
  where `Permit[BoardReach]` is required does not compile; no test needed.)

### Task 3 record (2026-12-02)

- `gate/board.go`: `RequireBoardReach(cid, topic)`, `RequireBoardReachBy`,
  `RequireGrantReach`, `RequireBoardRead`, `RequireBoardArchive`,
  `RequireBoardSubscribed`, `RequireBoardSeq`, `RequireBoardMember`; the
  `TopicRead` sealed interface (`ReadOf`, `SubscribedOf`, `Observing`,
  `TestObserving`); `Call.KindPermit()`; `Permit.CoversTopic`,
  `TestTopicPermit`. Facts gains the seven board queries; `gateFacts`
  answers each with agentboard's own function (`TestGateBoardFactsAreAgentboards`).
- Wrappers: `server/board_effects.go` (send, operator send, retain, clear,
  flush, archive, join, subscribe/unsubscribe task, leave) and
  `server/board_reads.go`. Every handler of the Task 1 inventory now calls
  them; `TestBoardSendActsOnlyUnderItsPermit`,
  `TestBoardWritesActOnlyOnTheirTopic`, `TestBoardReadsActOnlyOnCoveredTopics`.
- Departures from this plan's text, with what each costs if wrong:
  - **No separate `BoardWrapped` map.** G2 already is "method → the only
    functions that may call it" (`RawStoreAccess`); the wrapped effects, the
    reach decisions (callable only from `gate_facts.go`) and the own-state
    effects moved there from `StoreEffects`. Cost if wrong: none at run time;
    a reader looks in one map instead of two.
  - **Membership.** `SubscribeTask` / `UnsubscribeTask` / `Leave` are guarded
    by the target check (`by != task`, task in `board_member`'s scope), not
    by a reach: they take `Permit[BoardMember]`; `Join` takes it and
    `Permit[GrantReach]`. The bit comes from `authority.CentralCap`.
  - **Operator-face reads and BoardSend** take `Call.KindPermit()` (through
    `gate.Observing` for the reads), not a topic permit: their kinds'
    central bit admits every topic.
  - **Agent-face checks need a task identity** (only a task's connection
    holds a board state; production unchanged). Agent fixtures that
    recorded the agent's connection as the operator now record its task.
  - `BoardConnState` takes a connection id and creates nothing (it used
    `getOrCreateAgentConn`); `boardState(conn)` is `boardStateOf(cid)`.
  - `agent_list_retained`'s own-rows path is `boardOwnRetained(read, st,
    topic)`: the wrapper filters to the caller's board identity's rows.
  - The await sinks' fire still calls `Board.Send` raw, listed in G2 until
    Task 4.
- B4 in agentboard (`TestNoReachSourceAllowsNothing`, red first on all 15
  assertions). `TestNilReachEnforcesNothing` asserted the opposite and is
  gone. Tests of board mechanics that built a bare board (51 in
  agentboard, 5 in server) install a permissive test reach source
  (`allowReach` / `openReach`: every bit, global board_peer); tree topics
  still need their lineage. The board in every e2e and in
  `cmd/harness-server` goes through `SetBoard`, which installs
  `storeReach`.
- Negative controls run once: `h.Board.ClearRetain` in `handleBoardRetain`
  fails G2 naming it; `gate.TestObserving()` in `serveBoardTopics` fails G4.
  Breaking `Observing`'s kind check fails `TestTopicRead`.
- `go test ./server/... ./agentboard/... ./pubsub/... ./cli/...`: ok.

## Task 4 — Watcher fire (F6, D20)

- Store `gate.Identity`; `RequireWatcherFire`; G4 lists the fire functions.
- Rewrite `TestAuthzFindingF6NotifyAfterRevocation` and
  `TestAuthzFindingF6BoardAfterVisibilityRevocation` to assert no fire after
  revocation; run them red on the pre-Task-4 code first.
- New tests (Review Focus 1–3): an operator-armed watcher fires; an agent
  watcher whose connection closed with its grant unchanged fires on both
  sinks, the board one on the requester's own `chat.<id>`; revoking `notify`
  alone stops the notify sink and not the board sink; a pruned target's
  "task ended" fire still reaches a requester that holds its bits (P-7); a
  re-keyed credential requester's watcher does not fire.

### Task 4 record (2026-12-02)

- `gate.RequireWatcherFire(f, id, kind, sink, targetHex, topic)`
  (`gate/watcher.go`): the requester holds anything, sees the target (or the
  target is gone, P-7), meets the clauses `authority.RequestNeed` gives the
  kind and sink (notify for the notify sink), and for the board sink
  `RequireBoardReachBy(topic)`. G4 lists its four callers.
- `idleWatcher.requester` is a `gate.Identity`; attribution and `watch ls`
  read `requester.Task()`. Both board fires publish through `boardSend`;
  `Board.Send` is now callable only from the two send wrappers.
- `TestAuthzFindingF6NotifyDroppedAfterRevocation` /
  `TestAuthzFindingF6BoardDroppedAfterVisibilityRevocation` replace the
  characterization tests (red first: "got 1 notifications", the progress row
  on the topic). `watcher_fire_test.go`: revoking notify alone drops the
  notify fire and keeps the board fire, a re-keyed credential's watcher does
  not fire (both red first); an operator-armed watcher, a requester whose
  connection closed, and a pruned target's "ended" still fire (green before
  and after — they pin what must keep working). The findings record names the
  new tests.
- `go test ./server/... ./agentboard/... ./pubsub/...`: ok.

## Task 5 — Runner routes, telemetry, G5

- `RunnerRouter`, routes for all 16 kinds, `Facts.RunnerOwnsTask`,
  `DataPlaneGrantRunner`, `AwaitsAnswer`; `gateFacts` reads the registry,
  `issuedGrants`, `relayRespCh`, `dpRespCh` and the telemetry table through
  hooks the server installs (gate imports none of them).
- Unskip Task 1's B2 tests; they fail before this task's router and pass
  after.
- G5 test; G4 `RunnerServeCallers`; `InternalPermitCallers` drops
  `OnRunnerForward` / `OnRunnerExec`.
- Live check (Review Focus 3): a `-R` forward carrying a connection end to end
  through `scripts/dummy-harness.sh` (spec V5's last item), and a runner
  restart mid-forward ends the forward as today.

### Task 5 record (2026-12-02)

- `gate/runner_route.go`: `Owned` (task, forward, exec, data-plane grant,
  answer, self, dead), `RunnerRouter` / `RunnerRoute` / `RunnerCall`,
  `RunnerTaskReport`, `RunnerDataPlaneReport`, `AcceptAnswer`. Facts gains
  `RunnerOwnsTask`, `DataPlaneGrantRunner`, `AwaitsAnswer`; the latter two
  read the Server's tables through `TaskHandler` hooks wired in `New`.
  `OnRunnerForward` / `OnRunnerExec` are called only by the router now
  (their G4 entries are empty). `gate/runner_route_test.go`.
- `RunnerHandler.Handle` decodes and serves the router; `dispatch` is the
  old switch, run only after the router's check, and the effects take the
  report: `handleForwardEnded`, `handleForwardSetupResult`,
  `handleRemoteForwardConn` (`RunnerForwardReport`), `handleExecRunFinished`
  (`RunnerExecReport`), `finishDataPlane` (`RunnerDataPlaneReport`).
  `acceptTaskReport` is gone. A handler built without `Facts` (tests) reads
  `gateFacts` over its own registry and task store: ownership is still
  checked and no answer is awaited.
- Telemetry: `Dispatcher.OnTelemetryResponse(from, payload)`; the pending
  table records the connection each question was put on.
- B2: the four `runner_route_b2_test.go` tests run (red in Task 1, green
  now). G5 `TestEveryRunnerMessageTypeHasARoute` (enumerates every named
  kind; negative control: removing the heartbeat route fails it naming
  `Heartbeat`); `RunnerServeCallers` (`router().Serve` only from `Handle`).
- **B2's consequence for setup:** a runner's setup answer that arrives after
  its forward was torn down names a forward no runner holds, and the routes
  drop it; the registration then answers as one whose runner never answered
  (`runner: no answer within 5s`, LinkFailed/BindFailed), where it used to
  answer `connection ended during setup`.
  `TestRegisterIPLink_RunnerGoneDuringSetup` now sends that late answer
  through the runner routes and expects the timeout. (A first version
  signalled the waiter from `portForwardRegistry.remove` instead; the final
  review showed that changed the common case — a runner dying with no
  answer — from the timeout to an immediate answer, outside §6.1, and it
  was reverted.)
- Tests that call a forward / exec effect for its mechanics take
  `gate.TestRunnerForwardReport` / `TestRunnerDataPlaneReport` (G4: tests
  only); the ownership tests go through a production-wired `RunnerHandler`
  (`runnerSends`).
- `go test ./server/... ./cli/...`: ok.

## Task 6 — Verification and record

- `make test`, `make test-integration`, `go build ./...`,
  `go vet ./server/... ./pubsub/... ./agentboard/...`, scrubbed environment.
  Rerun the documented session-mux flaky family narrowly only when it is the
  sole failure.
- `python3 scripts/verify_authz`: add a `watch` section — a confined task's
  `watch` sees only its visible tasks' events and its parent hop's projected
  event; and an `f6` section — arm a notify and a board watcher, revoke, fire.
  Add the F6 cases to `run_all.py`'s `DECIDED` as `("D20", "fired",
  "dropped")`. Require every other case unchanged on both revisions.
- Spec V5 live list through `scripts/dummy-harness.sh`: a confined task's
  denied and allowed `file pull`, `session snapshot`, `forward kill`, `watch`,
  `agent send`; an operator `ls`; the `-R` forward of Task 5.
- B2 and B4 cannot be produced by a real runner or a production wiring; their
  evidence is Task 1/2/3/5's unit tests. Say so in the record rather than
  listing them as live-verified.
- Record commands and outcomes in this plan. `land.py` prints the
  `server/gate/` change block; relay it verbatim.

### Task 6 record (2026-12-03)

- `make test` (exit 0), `make test-integration` (exit 0; integration 115 s,
  `-R` / UDP `-R` / IP-link / relay e2e with a real runner included),
  `go vet` over server, gate, agentboard, pubsub.
- `python3 scripts/verify_authz`: `PASS: 351 cases on each revision; 2
  decided cases changed as decided; no other differences`. Baseline
  `79886136` observed `f6/notify-after-revocation fired` and
  `f6/board-after-narrowing fired`; this branch observed both `dropped`. The
  spec V5 list is inside the suite (files, session, forward with real data,
  pubsub `watch` and notify-watch, agent send, operator ls).
- **Baseline moved** from `a2496ff4` to `79886136`: run against `a2496ff4`,
  the F6 notify case read `dropped` on the baseline and the identity
  section's `notify` timed out. Reproduced on a baseline dummy with today's
  CLI: the client cannot decode that server's `NotifyEvent` (no
  `server_epoch`, added on main after `a2496ff4`) and its `notify` hangs
  (exit 124) — a wire change unrelated to P4. D14/D15 are on the new
  baseline, so they left `DECIDED` and their cases now observe the same on
  both revisions (they did: listed / absent / indistinguishable).
- Not live-verified: B2 and B4 (no real runner or production wiring sends
  a non-owner's message or runs an unwired board); their evidence is the
  unit tests of Tasks 1, 2, 3 and 5. The live run built the tree before the
  final review's revert of the setup-signal change, a path the suite does
  not reach (a runner dying mid-setup); `make test` ran after it.
- Final review (fresh reviewer): no Critical; the Important finding was the
  missing Task 6 evidence (above); the setup-signal change was an unlisted
  answer change and is reverted (Task 5 record). Two Minor findings are
  deferred: the `RunnerServeCallers` guard matches only `router().Serve`
  call sites, and log wording / one scheduler tick for dropped runner
  messages.

## Review focus

Inputs no task above is about, most likely to bite first. Each has its test in
the owning task.

1. An operator-armed watcher at fire time — the operator identity must still
   pass (Task 4).
2. An agent watcher whose connection closed, grant unchanged — must fire on
   both sinks; D20 is about revocation, not disconnection (Task 4).
3. Legitimate runner traffic — a `-R` forward's connections and its setup
   result from the owning runner, across a runner reconnect (Task 5, live).
4. A client's first JOIN right after its handshake — the identity must be
   recorded before pubsub flows, or P-2 refuses it (Task 1 pin, Task 2).
5. Two telemetry polls in flight to different peers (`--watch`) — answers
   routed by connection and request id, neither dropped (Task 1, Task 5).

## Tradeoffs and boundaries

Facts gains board and answer queries, and `gateFacts` reaches server-owned
tables (agent connections, grants, waiters) through installed hooks: more
plumbing in the trusted base, in exchange for every runner message and board
effect having one place that decides and a value the effect cannot do without.
Runner-message dispatch adds one Facts read per message; the reads are map
lookups under the locks the handlers take today.

B4 makes an unwired board or subscriber inert instead of open; a test or a
new embedding that forgets the wiring fails visibly rather than enforcing
nothing. F9 (`task_pruned` unfiltered), F10 (reach reads the raw entry) and
the other undecided findings are untouched.
