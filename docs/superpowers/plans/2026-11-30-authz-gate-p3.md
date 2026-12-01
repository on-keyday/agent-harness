# Authorization gate — Phase 3 implementation plan

## Problem and intended result

P2 made guarded writes consume the permits that admitted them, but request
handlers still read raw stores directly. A handler can therefore read a task
without first obtaining the gate's authorization for that read. Separately,
`redactParentTaskInfo` copies a full row and clears selected fields; a new
`TaskInfo` field is disclosed until someone remembers to clear it.

Implement design §5.6 and §7 P3: gate-authorized read accessors, a checked
parent-hop read and explicit parent-row projection, plus G2 to restrict raw
reads to named internal callers and authorized accessors. Preserve existing
responses, ordering and visibility, except B3: future fields default to absent
from parent rows. This closes the read-access bypass and I10's future-field
disclosure; it does not implement P4's pubsub/runner/board-effect migration.

Spec: `docs/superpowers/specs/2026-11-29-authz-gate-design.md`, §1 S1–S4,
§5.6, §5.8 G2, §6 B3, §7 P3 and §8 V1–V3.

## Pre-P3 findings review (2026-11-30)

The operator requested inspection of F1–F12 before implementation. The
[findings review](2026-11-30-authz-gate-findings.md) records restricted-principal
reproductions and the remaining limits. P3 implementation has not started.
The preservation constraints below describe the original structural migration
scope; they are not a finding that the existing policies are safe. No policy
fix was included in the findings review.

Dispositions (operator, 2026-12-01; spec D14–D16 and its Amendment
2026-12-01): F2 and F3 are fixed before P3, as their own commits on the task
branch; F6 is planned with P4's watcher fire. P3's baseline is therefore the F2/F3 fix commit, not
`fae08e2d`, for those two paths.

## Baseline and constraints

- Start from `fae08e2d`, including `628b145d`'s CLI cleanup fix and the
  340-case live verification directory. Local main is its ancestor; retain
  the task branch's existing commits rather than replaying them.
- No protocol/schema or CLI/TUI/WebUI behavior change. No new capabilities,
  scope rules or refusal messages. No fixes to spec §6.2 F1–F12.
- In particular, the parent's currently kept scope/name/conditions/counts
  stay kept (F1); ConnList filters by the caller's visible set as fixed
  before P3 (F2); the open-resume target gate stays ahead of the grant-time
  reads as fixed before P3 (F3); runner picker and wait reason disclosures
  stay as recorded (F4/F5); action holder counts stay (F8).
- `server/gate` keeps its existing import boundary. It does not import
  `server`, `agentboard`, a registry/store, or a transport implementation.
- Existing tests keep their assertions. Setup calls may obtain the gate
  values their new signatures require; do not weaken refusals or outputs.
- Request-only read interfaces require a gate value. A zero value reads
  nothing; a task-bound value cannot read another task. Listing permission
  does not imply an action permission. The parent exception never mints
  an action permit.
- Keep checks at their current positions. Introduce narrow gate facts for
  decision-time lookups; do not obtain a full task row through a generic
  lookup token before authorization. Do not replace shared internal reads
  with operator identities or production `TestPermit` calls.
- No public paths/hostnames/credentials in committed results. Only explicit
  paths are staged. Harness-injected files and existing unrelated artifacts
  are outside this work.

## Implementation decisions

### Visibility and task reads

Introduce a closed `gate.VisibleSet` value with private state and methods to
test global visibility and membership. The zero set contains nothing. A
principal constructs it from the same visibility calculation used today.
Do not expose its backing map for mutation. Existing tuple helpers can remain
for internal/P4 callers until their migration; they cannot be used to bypass
P3's store-access guard.

Use `taskFor(gate.TaskPermit)` for a router-admitted target, and
`visibleTasks(gate.VisibleSet)` / `runnersFor(gate.VisibleSet)` for listings.
The latter returns no runners for a non-global set. Accessors re-check that
the supplied gate value covers the id being read, rather than accepting a
second unchecked target. When a read follows a deferred requirement, add a
purpose-specific accessor taking that requirement's existing permit.
Do not cast arbitrary generic permits: a schedule id and a task id are both
strings but authorize different objects.

`Call.RedactedParent` returns a separate, closed parent-read value only for
the live caller's direct creator outside its visible set. It covers exactly
one id and grants neither full listing visibility nor any action. Its server
accessor is confined to building the projected parent row. Single-task lists
and full lists use the same rule.

### Decision-time and shared reads

On open-resume, `RequireResumeTarget` runs before `grantFor` (F3, fixed
before P3); `grantFor` then reads kept caps/depth/descendant limits of an
admitted target, and `resumedCaps` is part of that path. Give these reads the
`ResumeTarget` permit, as the repo/kind, exact-resume settings and
previous-run/binding reads after it. The other `grantFor` callers (set_caps,
credential re-key, schedule, action) already gate their target first; move
their grant/limit facts behind the permit or a narrow `gateFacts` query
rather than returning a full `TaskEntry` to the handler.

Arming a queued open, schedule firing, readoption, reaping, registry ownership
and WAL replay remain internal operations. Their raw reads are listed by
concrete function in G2, as are the facts implementations. A shared helper
that also serves requests is split into an internal operation and a checked
request accessor; do not whitelist a handler merely because its helper also
has an internal caller. No blanket file/function-prefix allowlists.

### Parent projection

Build a new `TaskInfo` from explicitly named retained fields and named flag
setters. Never begin with `out = in`, reflect-copy the struct, or copy its
generated backing bytes. Preserve the presently retained optional schedule
id and flag bits, including reserved bits that are currently emitted, using
their current generated accessors. Keep the existing subsequent liveness
enrichment order, actor/canceller hiding and parent exclusion for live title
and program message. Move the existing explanatory comment with the code.

### G2

Put the raw-read method inventory and its exact `file:function` callers in
`server/gate/storeaccess.go`. The guard scans non-test server sources and
rejects both an unlisted reference and a stale listed entry. Track method
references, not only immediate calls, so assigning a method to a variable
does not bypass it. Resolve receiver types: unrelated `Get`/`List` methods
must not be conflated, and assigning `h.Tasks` to a local variable must not
hide the store. Test the scanner with aliased imports, method values, local
receiver aliases and an unrelated type's same-named method.

Use Go AST plus `go/types` method selection, loading dependency export data
from `go list -deps -export` once for the guard. Do not add a new analysis
library or rely on receiver variable spelling. Fail closed on resolution
errors. Keep scanning deterministic and report method, file and function.
Board read methods belong to this phase; raw Board effect restrictions are
P4 and must not be represented as completed by P3's guard.

## Task 1 — Pin behavior and inventory current read sites

- Enumerate all receivers/methods in §5.6, including nested receivers and
  method values. For each occurrence record its enclosing function and
  whether it is decision-time, an authorized request read, or internal.
- Cover `TaskStore.Get/List/CredentialLive/PeekRepo/DescendantCounts/SpawnStatus/CheckSpawnLimits`;
  `Registry.List/Get/GetByIdentity/Candidates/TaskBound/GetByConnectionID`;
  runner-key `Lookup/List/Resolve/ResolveIn`; schedule
  `Get/List/BoundTo/BoundIDs`; record `List/Read/Retention/RetentionOf`;
  forward/exec `get/list/countForTask`; action `Get/List`; Board handler reads.
- Explicitly inspect direct field/map iteration inside store methods and
  request helpers: replacing `Get` with another unguarded helper is not a fix.
- Pin the existing parent row's encoded bytes for a fully populated
  `TaskInfo`, including optional schedule id and every currently kept flag.
  Use the old clear-list behavior as a test-only reference after replacement.
- Extend live verification with a confined parent/child/grandchild fixture:
  full list and one-task list show the same projected parent; unrelated task
  stays absent; showing the parent still does not permit acting on it.
- Add refusal-order pins for open-resume grant errors versus unreachable
  targets, and for schedule/record paths being moved. Run these on the
  baseline before changing their call paths.

### Task 1 record (2026-12-01)

**Inventory.** `server/store_access_scan_test.go` type-checks package
`server` from source (dependencies from `go list -deps -export`) and resolves
every selector to the member it selects, so a store reached through a local
variable or a method value counts and an unrelated `Get` does not. It prints
references to `TaskStore`, `Registry`, `RunnerKeyStore`, `ScheduleStore`,
`RecordStore`, `ActionStore`, `execRegistry`, `portForwardRegistry` and
`agentboard.Board` from outside the type's own methods, and the entries
reaching each enclosing function over the package's static call graph:

```bash
cd server   # with the HARNESS_* variables unset, as `make test` runs
STORE_ACCESS_INVENTORY=1 STORE_ACCESS_INVENTORY_OUT=<refs.tsv> go test -run TestStoreAccessInventory .
STORE_ACCESS_SITES=<sites.txt> STORE_ACCESS_REACHERS_OUT=<reachers.tsv> go test -run TestStoreAccessReachers .
```

`<sites.txt>` is the second column of `<refs.tsv>`, one function per line.
At `237d2ebd` + Task 1: 186 references to the read members below, in 127
functions. An entry is `routes` (request), `server.go:New` / `Run` /
`SetBoard` / `DumpTrsfState` / `RegisteredRunners` or the runner message
dispatch (internal); `gate_facts.go` and `taskstore_reach.go` are reached
through the `gate.Facts` and board reach interfaces.

Read members found beyond the list above: `TaskStore.Live`, `QueuedTasks`,
`CountByStatus`, `BackgroundDeadlines`; `Registry.GetLiveByIdentity`;
`RecordStore.RunRetention`; `ScheduleStore.EarliestNext`;
`portForwardRegistry.snapshot`. Store internals read from outside their
methods: `TaskStore.tasks` (`taskstore_reach.go:HasChild`, `Len`, `entry`),
`TaskStore.progressLines` (`writeProgressSnapshot`), `Registry.displaced`
(`waitReasonFor`, `scheduler.go:Tick`, `gate_facts.go:RunnerConnCurrent`),
`Registry.ownsTask` (`acceptTaskReport`) and `Registry.isCurrentRunner`
(`gate_facts.go:RunnerCurrentFor`). G2 covers these members too.

- **Request only (59 functions).** Router-admitted target reads:
  `handleAwaitIdle`, `handleAwaitProgress`, `credentialRekey` (after
  `RequireRekey`), `openExecRun`, `handleListFiles`, `handleOpenFileTransfer`,
  `handleGitQuery`, `handleOpenPortForward`, `handleRegisterPortForward`,
  `handleAttachSession`, `handleSessionMode`, `transcriptQuery`,
  `handleWhoami` (own row), `notifyWorkerInfo` (own row), `finishSetCaps`,
  `handleSetParent` (operator), `switchRecording`, `withRunEnd`,
  `latestRecordedRun`, `scheduleRow`, `boundScheduleOf`,
  `scheduleEditChecked`, `unbindSchedule`, `forwardRunnerHostLog`,
  `registerRemoteForward`, `previousRunStopping`, `resolveRunMode`,
  `openBackground`. Listings: `handleList`, `listOneRow`, `visibleExecRuns`,
  `visiblePortForwards`, `scheduleListBody`, `handleActionList`,
  `handleRunnerKeys`, `runnersOnKey`, `handleRunnerKick`.
  Decision-time — the read precedes or forms the admission:
  `handleBoardMembership`, `handleSetCaps`, `handleTaskRename` (read, then
  scope or `RequireRegrant`; both answer not-found), `scheduleBinding`,
  `scheduleFor`, `scheduleRun`, `scheduleDetail`, `scheduleCreateChecked`,
  `execGate` (action lookup, then `RequireObject`), `killPortForward`,
  `handleOpenForwardTap`, `handleOpenExecTap` (object lookup, then
  visibility), `handleRunnerUnenroll` (`ResolveIn` with the reach filter),
  `runnerDialAdd`, `handleRecord`, and on open-resume
  `handleOpenInteractiveWith` (`PeekRepo`, `Get`), `grantFor` and
  `resumedCaps` (after `RequireResumeTarget`, D15) and `CheckSpawnLimits`.
  Disclosures kept as recorded (F4/F5/F8): `checkBackgroundRun`,
  `waitReasonFor`, `applySpec` (`Candidates`), `actionEditRefusals`.
- **Shared with internal paths (10)**, to be split into an internal operation
  and a checked request accessor: `childIndexOf` (also `gate_facts.go:Children`,
  `PeerCovers`), `stopExecOnRunner`, `teardownPortForward`, `startRecording`,
  `finishRecording`, `runInputsOf`, `startSession`, `afterMuxStopped`,
  `runner_dialer.go:attempt` and `adoptOrYield` (a `runner dial` request
  starts a dial attempt).
- **Internal only (43)**: WAL/restore and readoption (`readoptHeldTasks`,
  `readoptTakes`, `rebindHeldSessions`), hold (`RunHoldSequence`,
  `captureHeldScreen`, `sweepHeldScreens`, `expireHeldTasks`), schedule firing
  (`fireDueSchedules`, `fireScheduleChecked`, `runSchedules`,
  `scheduleTaskEvent`, `startSchedules`), `scheduler.go:Tick`,
  `runDeadlineWatcher`, cancel delivery (`OnCancel`,
  `resendCancelUntilFinished`), forward/exec teardown and stats sweeps, runner
  messages (`runner_handler.go:Handle`, `acceptTaskReport`, `identityOfConn`,
  `chained_relay_handler.go:Handle`, `handleRemoteForwardConn`,
  `handleForwardEnded`, `relayForwardDatagram`, `fillEndpointDrops`), the
  handshake (`establishAgentIdentity`, `keyEnrolled`, `handleConnection`),
  `runnerForTask` (board wake), `writeProgressSnapshot`, `connInfoFor`,
  `serve`, `SetBoard`, `DumpTrsfState`, `RegisteredRunners`, and
  `server.go:New` (`TaskStore.Get` ×8 and five other reads in closures).
- **Facts (15)**: every `gate_facts.go` method listed above and
  `taskstore_reach.go` (`HasChild`, `Len`, `entry`, `PeerCovers`,
  `PeerGlobal`).

`server.go:New` is one function holding many closures: listing it in G2
would admit every closure in it, which is the blanket entry the G2 decision
excludes. Task 5 moves each raw-reading closure in `New` to a named function
first, and lists those.

Board reads by the board handlers (`handleBoardRead`, `handleBoardTopics`,
`handleBoardSubscribers`, `handleBoardArchiveRead`, `handleBoardArchives`,
`handleAgentReadPage`, `handleAgentReadSeq`, `handleAgentInbox`,
`handleAgentListRetained`, `handleAgentListSubscriptions`,
`handleAgentListContacts`, `handleAgentArchiveRead`, `handleAgentArchives`):
`Page`, `PageLive`, `ListRetained`, `ListRetracted`, `Retained`,
`Subscribes`, `Inbox`, `IsMember`, `ListSubscriptions`, `Contacts`,
`ListTopics`, `RetentionOf`, `RetractedCount`, `RingFloor`,
`ListSubscribers`, `Archives`, `ArchiveOf`, `ArchivePage`,
`ArchivePageLive`. `Readable`, `Publishable`, `PublishableBy` and
`GrantableBy` are the reach decisions themselves; the effects are P4.

**Pins.**

- `server/parent_row_pin_test.go`: the parent row of a `TaskInfo` with every
  field, both flag bytes (reserved bits included) and the schedule id set,
  after `redactParentTaskInfo`, equals the test-only clear-list reference
  byte for byte, and the reference's sha256 is pinned. Negative control: an
  added `SetName(nil)` in `redactParentTaskInfo` fails it, naming `Name`.
  The fully populated `TaskEntry` is now `populatedTaskEntry` in
  `mapper_completeness_test.go`, shared with `TestToTaskInfoMapsEveryField`.
- `server/p3_order_pin_test.go`: a schedule bind target outside reach answers
  `task_not_reachable` with the missing-id message whether it is bound,
  running in foreground, a credential task or missing; an open-resume target
  the resume gate admits answers the grant's own `scope_not_permitted`.
  Already pinned elsewhere: unreachable resume targets
  (`TestAuthzFindingF3ResumeGateBeforeGrant`), schedule lookup
  (`TestScheduleOutOfReachIsNoSuch`), record targets outside scope and
  missing (`record_handlers_test.go`).
- Live `parent` section (`scripts/verify_authz`), reading the one-task list
  through `connection_probe.go`'s new `rows` command. Against one dummy at
  this revision: 6 cases pass, both refusals answer not-found. The
  two-revision run is Task 6's.

## Task 2 — Closed read values, parent admission and projection

- Add `gate.VisibleSet`, task-bound read adapters for the concrete existing
  permits that need them, and `Call.RedactedParent`.
- Test zero values, unrelated targets, operator/global visibility, a pruned
  or re-keyed principal, visible creator versus parent exception, and that
  no parent-read value can be consumed by an action.
- Replace the clear-list implementation with explicit projection. Retain
  test assertions while changing their calls to the projection API.
- Prove byte equivalence on today's fully populated row. Add a scanner test
  that rejects a wholesale copy in the projection; a synthetic future field
  remains zero unless explicitly selected.

### Task 2 record (2026-12-01)

- `server/gate/read.go`: `VisibleSet` (closed: `All`, `Has`; the zero value
  contains nothing) from `Principal.Visibility()`; `ParentRead` from
  `Principal.RedactedParent()` (one id, not in the set, no Permit — `Call`
  has it through the embedded `Principal`); `TaskRead`, a closed marker
  interface held by `Admitted`, `ResumeTarget`, `Regrant` and `Rekey`, and
  `ReadTarget(permit)`, the task such a permit lets its holder read (none
  for the zero permit or an every-target test permit). Further markers join
  `TaskRead` with the accessor that needs them (Tasks 3–4). The
  `(all, allowed)` forms stay for the pubsub/P4 callers.
- `server/gate/read_test.go`: zero values, a subtree set against
  `Visible`, operator and global rank, a pruned / re-keyed / unidentified
  principal (sees nothing, no hop), the hop against a visible creator and
  one hop only, and `ParentRead` exposing nothing but its id. Which server
  functions may take a `ParentRead` is checked once one does (Task 3, with
  the parent-row accessor).
- `parentRow` replaces `redactParentTaskInfo`: a row built from the zero
  `TaskInfo` by named fields and flag setters, the explanatory comment moved
  with it. The program msg is copied, as the clear list left it; handleList
  still fills it after the projection and skips the parent row.
  `TestParentRowMatchesClearListReference` is unchanged and green (same
  sha256). `TestParentRowLeavesOutExactlyTheListedFields` names every field
  the row leaves out; removing `SetName` from `parentRow` fails it and the
  byte pin, both naming `Name`/`NameLen` (negative control, run once).
  `TestParentRowIsBuiltFieldByField` scans `parentRow` for a use of its
  parameter other than a field read, an encoding call or reflection; its
  negative controls are fixtures in `TestWholesaleCopyScanCatchesACopy`.
- Found, not changed: `redactTaskStatusEvent` (`task_event_audience.go`)
  redacts the parent hop's `tasks.status` event by clearing fields, the
  shape B3 replaces for the list row. It is a pubsub delivery, P4's (§5.7).

## Task 3 — Task/runner reads and list paths

- Migrate router-admitted task reads in task/file/Git/exec/session handlers
  to the target accessor; listing paths use the closed visible set.
- Migrate `handleList` and `listOneRow` together, including one-hop parent,
  omitted-history count, runner key labels, descendant counts, schedule ids,
  live mux enrichment and exec count.
- Move grant/depth/limit bootstrap reads behind their admission while
  preserving the current check/error order. Migrate `PeekRepo`, exact-resume,
  spawn-status/limits and previous-run helpers with their correct admission.
- Preserve picker/wait-reason semantics and the fixed ConnList semantics
  explicitly; authorization refactoring is not authorization to fix the
  remaining F-items.

## Task 4 — Remaining store families and Board reads

- Migrate runner keys, schedule read/detail/binding lookups, record reads and
  retention, action reads, and forward/exec lookups/counts. Preserve nil-store
  behavior, missing-object masking, current per-entry filtering and ordering.
- Keep decision lookups in `gateFacts`; effects continue to consume P2 permits.
- Board read wrappers use the existing reach implementation, not a new scope
  algorithm. Do not change retention, subscriptions, nil-source defaults or
  publish effects here; those are assigned to P4/B4.
- Migrate helpers reached by multiple request families together; do not leave
  a raw-read fallback when one caller has no new argument yet.

## Task 5 — Enforce G2 and prove bypasses fail

- Install the inventory from Task 1 with only actual internal functions,
  facts and checked accessors left on the raw-access list. Every entry must
  occur; every protected method must be inventoried.
- Negative controls: add `Tasks.Get` to a handler; bind `store := h.Tasks`
  then call `store.Get`; take a raw read as a method value; add a stale list
  entry. Each fails G2. An unrelated type's `Get` remains valid.
- Check every request handler with a newly changed read path; no handler or
  request-only wrapper can obtain a raw row by calling a listed internal
  helper without supplying the gate value that helper requires.
- Keep G1/G3/G4/G5/G6 green. No wire or operator-surface diff.

### Tasks 3–5 record (2026-12-01)

G2 was installed at the start of Task 3 with a test-local set of request
functions not yet moved, so the migration was driven by a failing guard and
every commit stayed green; Task 5 emptied and removed the set.

Accessors (`server/read_access.go`) read only what their gate value covers:
`taskFor` / `runnerOf` (a `gate.TaskRead` permit: `Admitted`, `ResumeTarget`,
`Regrant`, `Rekey`, `Condition`, `RecordSwitchClause`, `ScheduleBind`,
`ScheduleBinding`; `runnerOf` re-reads the assignment through the permit),
`visibleTasks` / `visibleTask` / `runnersFor` and the per-row
`descendantsFor` / `schedulesFor` / `execCountFor` (the `VisibleSet` and the
hop, from one `Principal.Listing()` reading), `parentEntry` (`ParentRead`),
`ownTask` / `ownSpawnStatus` / `ownRunner` / `spawnRoomOf` (the caller's own
`Principal`), `peekResume` / `boundScheduleOf` / `runnerBound` (the resume
permit), `grantOnto` (`grantFor` now takes a `grantBase` of id, caps and
spawn limits), `visibleForward` / `visibleExec`, `forwardRegistered` /
`execRegistered` (an open's own end permit), `forwardForOpen`,
`recordsIn` / `recordRetention` / `readRecord` / `latestRecordedRun`, and
`scheduleBindingOf` (fails closed when its permit does not name the task).

Decisions taken while executing, beyond this plan's text:

- **Check positions kept.** Pre-admission existence checks (set_caps,
  rename, board membership, the cascade, set_parent's new parent) read
  `gateFacts.TaskExists` where they read a row; the row is read after the
  permit. `serveOpenInteractive`'s S-D15 unbind check takes the resume
  permit before reading the target's run mode and binding.
- **Listed instead of split.** The session lifecycle (`startSession`,
  `startRecording`, `finishRecording`, `runInputsOf`, `afterMuxStopped`) is
  listed in G2; Task 1's "to be split" is replaced by
  `gate.ReadHelperCallers`, which names the only functions that may call a
  listed helper that reads a row for a raw id (with `boundGrantBase`, the
  schedule grant's read past schedule reach, and `storeReach.entry`).
  Functions that read one store object and apply the gate's reach to it in
  the same function (schedule lookups, the runner verbs on Infra routes,
  `killPortForward`) are listed as checked lookups.
- **Board reads listed, not wrapped.** The agent verbs decide with
  agentboard's `Readable` / `Subscribes` / own identity before reading, the
  operator verbs are admitted for every topic by `board_observe`; P4's
  `BoardReach` wrappers are where a board wrapper layer is built.
- **Recorded findings listed with their reason:** F4/F5 (`Candidates` /
  `displaced` in the picker, background checks and wait reason), F7
  (`scheduleRow`), F8 (`actionEditRefusals`).
- **`server.go:New`'s reads** are named `*Server` methods, each listed.

G2 (`server/store_access_guard_test.go`, fixtures in
`store_access_guard_fixture_test.go`) resolves every selector with
`go/types`, attributes a field reached through an embedding struct to the
store, and reports a guarded value converted to an interface (assigned,
passed — a generic callee's type parameter included — returned, sent on a
channel, or placed in a struct, slice, array or map literal). Fixtures pin
each reach (direct, local alias, method value, method expression, field,
embedded, closure, aliased import, interface, argument, generic, slice,
array, map, positional struct, channel) and that an unrelated type's `Get`
and the store's own method are not reported; removing the detections fails
them by name. The verdict's unlisted and stale refusals are pinned, and a
site a list names must be one function (`file.go:Name` has no receiver).
Negative control run once: `h.Tasks.Get` added to `handleGitQuery` fails
G2 naming it. `TestEveryGuardedMethodIsClassified` fails a method of a
guarded type in neither `RawStoreAccess` nor `StoreEffects`.

`gate.ReadHelperCallers` restricts who may call a function that reads a row
for an id it is handed: the session lifecycle helpers, `boundGrantBase` and
its caller `storedGrant`, `StartQueuedSession`, `scheduleRow`,
`parentEntry`, the board reach source's methods, and every `gateFacts`
method (the gate calls them through `gate.Facts`, which the call graph does
not attribute, so an entry with no callers forbids a direct call;
`TaskExists` names its five pre-admission callers). The check is one hop:
a listed caller is trusted to take its own gate value. G2 also does not
follow a call through a func field: `ResolveVia`, `RunnerTrsfStateFn` and
`RestorableFn` reach the listed Server reads `resolveVia`, `runnerByConn`
and `liveTasks` from their request paths, behind each verb's own bit.

Found while building (spec §6.2): F13, `handleOpenPortForward` taking the
registration by `ForwardId` without checking that it belongs to the
request's task, was fixed after P3 (D19); F14, the parent hop's status event
redacted by clearing, is P4's (D18).

Reviews (fresh reviewer each). Task 3: no Critical; G2 bypasses
(interface, generic, embedded field) and raw-id helpers callable from any
handler, fixed in Task 5 one hop deep, with four minors. Final review of
the branch: no Critical, no changed answer; it found the helper restriction
still one hop short (`gateFacts` methods, `storedGrant`,
`StartQueuedSession`, `scheduleRow`, `parentEntry`), the func-field route,
`Board.Registry` classified as an effect, the schedule-binding order pin
answered by the schedule power before reaching `scheduleBinding`, and
composite-literal and channel conversions — each fixed with a test that
failed first (the pin now gives the caller resume over every task and
schedule_edit over none; reordering `scheduleBinding`'s reach check fails
it). Its remaining finding is a departure from the spec, recorded below.

Departure from the spec, decided by the operator (D17, spec Amendment
2026-12-01 (2)): the schedule lookups, the runner verbs and the action
reads had stayed raw in listed functions with a written reason; they were
rebuilt to take gate values (schedule permits minted from the schedule's
target, `gate.RunnerReach`, the admitted call or OpenExecRun target). The
board read wrappers move to P4, with the board effects' wrappers. New gate
tests pin the schedule reach (bound task, creator, operator-only, run-only
reading, no widening without the run bit) and `RunnerReach`; breaking the
creator target or the run-bit condition fails them by name.

## Task 6 — Verification and completion record

- `make test`, `make test-integration`, `go build ./...`, `go vet ./server/...`.
  Use the project's scrubbed test environment. Investigate failures without
  weakening existing assertions; rerun the documented session-mux flaky
  family narrowly when it is the sole failure.
- Run `python3 scripts/verify_authz` with no arguments. Require all original
  340 cases plus Task 1's new parent cases to pass on both revisions. Panics,
  tracebacks, unauthorized state changes and unexpected differences fail.
- Preserve encoded parent-row equivalence and the G2 negative-control record,
  not merely operator smoke results. Record retained differences only when
  the existing spec explicitly permits them; do not normalize semantic data.
- Update this plan and the verification results with actual commands/outcomes.
  Commit implementation and evidence on the task branch; do not fold unrelated
  artifacts or harness injection into those commits.

### Task 6 record (2026-12-01)

- `make test` (exit 0); `go build ./...`, `go vet ./server/...`,
  `make test-integration` (exit 0; integration 114 s).
- `python3 scripts/verify_authz` (no arguments), baseline `a2496ff4`
  against this branch: `PASS: 349 cases on each revision; 3 decided cases
  changed as decided; no other differences` — the 343 cases of the D14–D16
  run plus the six `parent` cases on each revision.
- After the D17 rework (`39f20c5b`): `make test` and `make test-integration`
  (exit 0) and `python3 scripts/verify_authz` again, with the same result:
  349 cases on each revision, the three decided ones changed as decided, no
  other differences. The rework's review fixes that follow change only the
  paths a revocation between dispatch and the handler reaches (an action
  edit then refuses; the stored grant's bound-task read is a read-only
  permit) and `scheduleBinding`'s binding read; `make test` exit 0.
- The parent row's encoded bytes stay pinned
  (`TestParentRowMatchesClearListReference`, sha256 unchanged through
  Tasks 2–5); the G2 negative controls are the fixtures and the run above.

## Tradeoffs and boundaries

Closed read values and G2 add explicit call-site plumbing and a maintained
internal-read inventory. They prevent a newly written handler from silently
bypassing the gate; merely running the existing live matrix cannot provide
that structural guarantee. Receiver-aware analysis adds test-time work, so
its dependency export loading is shared within the guard run. It must not
become a runtime dependency or change request latency.

The parent projection defaults future fields to hidden while preserving
today's specified output. This intentionally preserves existing disclosures
recorded in §6.2 rather than silently expanding this phase into policy changes.
