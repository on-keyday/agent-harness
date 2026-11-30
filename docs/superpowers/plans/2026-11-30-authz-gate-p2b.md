# Authorization gate — Phase 2b Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Finish spec phase P2. The effects of OpenInteractive and of the
schedules take the permits of the checks that guard them. A schedule firing
always acts through a permit carrying the schedule's stored grant. The four
items P2a left open are closed.

**Architecture:** This continues P2a's pattern
(`docs/superpowers/plans/2026-11-30-authz-gate-p2a.md`). Each new check moves
into `gate` and returns a permit. An effect reached from several paths takes a
sealed interface (`gate.ResumeAuth`, `gate.RecordAuth`). Internal permits are
minted from a fact `Facts` confirms, and G4 lists who may mint them.

**Tech Stack:** Go; `go/ast` guards from P1/P2a.

**Spec:** `docs/superpowers/specs/2026-11-29-authz-gate-design.md` §5.4, §5.5,
§7 P2.

**Operator rulings this plan rests on (2026-11-30):**
- Q1 = (a): each effect takes exactly the permits of the checks that guard
  what it does. A fresh detached open with no recording takes none.
- Q2 = add: a firing always acts through `FromSchedule`, and `schedule run`
  additionally needs its own check's permit.
- P2b and P2a's four leftovers are done together, in one landing.

## Global Constraints

P2a's Global Constraints apply unchanged: imports, no wire or UI change,
test-edit rules, `$GT`, the flaky family, build checks, commits, the public
repository, and G6. In addition:

- Every request is answered as at `4563ae2b`. The race-only changes listed
  under Decisions are the exceptions; each is a narrowing (the state checked
  is the state acted on), and none can be observed outside the race.
- No schedule JSON or WAL shape changes. `RunSpec` is persisted, so a gate
  value never goes into it.

## Decisions (author calls, for the reviewer)

- **B-a. Arming a run watcher takes no permit; disarming it does.** Arming
  adds a deadline the run's own conditions set. Disarming lifts one, which is
  the SessionMode foreground switch. So `disarmRunWatcher` takes the
  SessionMode admission, and the spec's `FromQueuedOpen` / `OnReadopt` (which
  only fed `armRunWatcher`) are not built.
- **B-b. `startRecording` takes no permit.** It reads the task's stored
  `Record` flag. The flag is guarded where it is written: Resume and
  Create(WithinLimits)(ID) take a `gate.RecordAuth` whenever
  `run.Record` is true. The implementations of `RecordAuth` are:
  - the open's `Permit[RecordOnClause]`, via `RequireRecordOn`;
  - `gate.RecordByDefault(f)`, minted only while the server default is on
    (`Facts.RecordDefault`);
  - the schedule firing's `ScheduleFire`.
- **B-c. Watcher fire is P4 in full.** The notify sink has no
  lookup-decided requirement (notify is a gate-checked clause). The board
  sink's permit is `BoardReach`, which comes with P4's board wrappers. Spec
  §7's P4 row gains the item, and F6 stays an operator decision.
- **B-d. The control seat of a fresh open is bound after creation.**
  `RequireControlSeat(held, "")` gives a seat permit for a new child (today's
  `CoversNewChild` check, before anything is created). `BindNewChild(seat,
  created)` turns it into a permit for the created task once its id exists
  (`InScope` on the seat's scope bit). `startSession` attaches only under a
  seat permit covering the task. The rebind can fail only if the grant
  changes between the check and the creation (race-only: the attach is then
  refused `detach_required` after the task exists).
- **B-e. A firing's grant is read when its permit is minted.**
  `FromSchedule(f, id)` reads the stored grant and record flag through `Facts`
  after the decision write releases the store lock (minting inside it would
  deadlock). An edit landing between the decision and the act is therefore
  used, not the snapshot (race-only).
- **B-f. Schedule writes are guarded at the handler level.** The guarded
  effects are `scheduleCreateChecked` / `scheduleEditChecked` (each takes
  `Permit[ScheduleState]`), `writeBindingMode` (takes `Permit[ScheduleBind]`
  for the bound task) and `fireScheduleChecked`'s act (takes `ScheduleFire`).
  Raw `ScheduleStore` writes stay callable; G2 (P3) restricts raw store
  access.
- **B-g. The four P2a leftovers:**
  - (L1) A forward records the task's run at registration, and the reap
    permit is for (task, run) (`OnRunEnded`). A resume before the reap then
    still ends the previous run's forwards.
  - (L2) An identity carries a generation. Forwards and execs record their
    client connection's generation, `OnConnGone(cid, gen)` holds when that
    generation is gone, and `ForgetIdentity` deletes only its own generation.
    A reused cid then neither strands the old connection's forwards nor wipes
    the new connection's identity.
  - (L3) The forward and exec registries' `remove` take the
    `ForwardEnd` / `ExecEnd` and check it under the registry lock. That
    closes the raw-remove path and the get-then-remove window. The
    registration rollbacks use the owner and rollback permits.
  - (L4) A `Permit[Condition]` names the kind that admitted it (object =
    kind). The forward open, the forward registration and the exec open each
    ask for their own kind.

## Decided during implementation (from the reviews, 2026-11-30)

- **`Tasks.Assign` takes no permit.** It binds the task the open has just
  resumed or created under its own permits (Q1 (a)), and no lookup-decided
  check guards the bind itself.
- **`BindNewChild` is a `Principal` method, so it is outside G4.** G4's
  `gate.X` walk cannot see method calls. It re-checks `InScope` on the seat
  bit's own scope, so it grants no more than
  `RequireControlSeat(held, created)` would.
- **`applySpec`'s record check stays inline.** The flag it lets through is
  stored in the schedule, which the state permit guards. A firing reads its
  record flag through `FromSchedule`, so a permit at this point would be
  consumed by nothing.
- **The default-record permit is a `Principal` method**
  (`RequireRecordDefault`). It checks a recorded resume's scope itself, so
  it is not left to a caller (final review M-5).
- **The exec "gone" mark is keyed by (cid, generation), and `connOpened` is
  gone.** A new connection is a new generation and a new key, so neither
  connection's drop can lose or block the other's (final review I-1).
- **`Router.Serve` is served only from `Handle`** (`gate.ServeCallers`,
  `TestRouterServedOnlyFromHandle`). This was a P1-review minor, placed here.
- **Not changed, recorded:**
  - The action-holder count in `action_handler.go` (spec F8) stays the
    operator's decision (§6.2).
  - `ScheduleFire.CoversRecord` ignores its task argument: a creation's id
    is chosen after the schedule's state is read.
  - The stored-grant-vs-snapshot choice in a firing (B-e) is tested at the
    gate (`TestFromScheduleCoversOnlyTheBoundTask`) only: both read the
    store, so a server test cannot tell them apart outside the race.
  - Still keyed by cid only, and pre-existing:
    - `DropIdleWatchersForConn`;
    - the `activeConns` delete;
    - an in-flight request on an old connection resolving the identity
      recorded for its cid.

## Review Focus

1. **A fresh attached open still attaches.** If the seat bind fails, the
   operator's most common open breaks.
   Test: Task 4 `TestFreshAttachedOpenAttachesUnderTheBoundSeat`, plus the
   existing open tests.
2. **A recorded open and a default-recorded open still record; a fresh open
   with recording off still creates.** If `RecordAuth` is missing or wrong,
   the open is refused.
   Test: Task 4 `TestRecordFlagNeedsItsAuthority`.
3. **Timer firings still create and resume.** If `FromSchedule` is not
   minted, every schedule silently skips.
   Test: the existing fire tests (21 call sites) stay green, plus Task 5
   `TestManualRunNeedsItsCheckPermit`.
4. **A reconnecting client on the same cid keeps its identity, and the old
   connection's execs end.** This is L2.
   Test: Task 2 `TestReusedCIDTeardownEndsOnlyTheOldGeneration`.
5. **A resume before the reap still ends the previous run's forwards.** This
   is L1.
   Test: Task 3 `TestResumeBeforeReapEndsThePreviousRunsForwards`.

---

### Task 1: L3 + L4 — registry removes take the permit; Condition names its kind

- `portForwardRegistry.remove(by gate.ForwardEnd, id)` and
  `execRegistry.remove(by gate.ExecEnd, id)` check `Covers` on the entry under
  the lock, and refuse without removing it otherwise.
  - `teardownPortForward` and `removeExec` pass their `by` through.
    `removeExec` drops its get-then-check.
  - The registration rollbacks in `port_forward.go` use
    `gate.RegisteredBy(p, fid)`, called in the functions G4 lists.
  - The exec add-failure rollback uses `RollbackOf`.
- `RequireObject` / `RequireUnconditioned` mint `Permit[Condition]` with
  object = `uint64(kind)` (not anyObject). `handleOpenPortForward`,
  `handleRegisterPortForward` and `openExecRun` check
  `Covers(task, uint64(<their kind>))`.
- Tests:
  - `TestRegistryRemoveRefusesAnUncoveredEntry`, for forwards and for execs;
  - `TestConditionPermitIsForItsKind`: an OpenExecRun Condition permit
    passed to `handleRegisterPortForward` → `no_such_task`.
- Commit: `server: registry removes take the permit; a condition permit names its kind`.

### Task 2: L2 — identity generations

- `identities` holds `{gate.Identity; gen uint64}`; `recordIdentity`
  assigns the next generation.
  - `identityGenOf(cid) (uint64, bool)` reads it.
  - `forgetIdentityGen(cid, gen)` deletes only that generation.
    `ForgetIdentity(cid)` stays for the tests, as forget-whatever-is-there.
- `portForward.clientGen` and `execRun.clientGen` are set at registration from
  `identityGenOf(clientCID)`. `ForwardFacts` / `ExecFacts` gain `ClientGen`.
- `Facts.ConnIdentified(cid)` becomes `ConnGeneration(cid) (uint64, bool)`.
  `OnConnGone(f, cid, gen)` holds when there is no generation or a different
  one, and `ConnEnd` covers `ClientCID == cid && ClientGen == gen`.
- `ConnectionEnded(cid)` reads the generation, forgets that generation, and
  passes it to `DropPortForwardsForConn(cid, gen)` / `DropExecRunsForConn(cid, gen)`.
- Tests:
  - `TestReusedCIDTeardownEndsOnlyTheOldGeneration`: identify A on cid, add
    an exec; identify B on the same cid (a new generation); end A's
    connection with A's generation. The exec ends, and B's identity stands.
  - Update `TestConnectionEndedDropsWhatTheConnectionHeld`.
- Commit: `server: a connection's identity has a generation; teardown ends only its own`.

### Task 3: L1 — the reap is for the run that ended

- `portForward.run` is set at registration from the task's `Run`, and
  `ForwardFacts.Run` carries it.
- `Facts.TaskEnded(task)` becomes `RunEnded(task, run)`: the task is gone,
  its `Run` is not `run`, or it is not Running/Detached.
- `OnTaskEnded(f, task)` becomes `OnRunEnded(f, task, run)`, and `TaskEnd`
  covers `TaskHex == task && Run == run`.
- `reapTaskPortForwards` and the lazy reap mint per forward:
  `OnRunEnded(task, pf.run)`.
- Test: `TestResumeBeforeReapEndsThePreviousRunsForwards`. Register on run 1,
  resume the task to run 2 (Running), then reap → the run-1 forward ends.
  The existing `TestInternalTeardownRefusedWithoutItsFact` (same run, still
  running) still holds.
- Commit: `server: a task's reap ends the forwards of the run that ended`.

### Task 4: OpenInteractive

New gate API (`require.go`, `internal.go`, `permit.go`):
```go
type ResumeTarget struct{}   // marker
func (p Principal) RequireResumeTarget(exact bool, idHex string) (Permit[ResumeTarget], bool) // ResumeTargetAllowed's body
func (p Principal) RequireControlSeat(held Held, resumeHex string) (Permit[ControlSeatClause], bool) // held has the seat bit && ControlSeatAllowed; resumeHex "" = a new child
func (p Principal) BindNewChild(seat Permit[ControlSeatClause], createdHex string) (Permit[ControlSeatClause], bool) // seat minted for "" && InScope(seat scope bit, created)
func (p Principal) RequireRecordOn(held Held, targetHex string) (Permit[RecordOnClause], bool) // held.Has(RecordOnCap) && (targetHex == "" || InScope(RecordOnCap, targetHex))
type ResumeAuth interface{ CoversResume(taskHex string) bool; sealed() }
func ResumeBy(p Permit[ResumeTarget]) ResumeAuth
type RecordAuth interface{ CoversRecord(taskHex string) bool; sealed() } // taskHex "" = a task being created
func RecordOnBy(p Permit[RecordOnClause]) RecordAuth
func RecordByDefault(f Facts) (RecordAuth, bool) // Facts.RecordDefault()
```
Server effects:
- `TaskStore.Resume(by gate.ResumeAuth, rec gate.RecordAuth, …)`.
- `CreateWithinLimits(rec gate.RecordAuth, …)` and
  `CreateWithinLimitsID(fire gate.ScheduleFire, …)`. `rec` may be nil only
  when `run.Record` is false; an uncovered resume or record answers
  `ResumeErrNotFound` / an internal-error refusal.
- `sessionStart.Seat gate.Permit[gate.ControlSeatClause]`. `startSession`
  refuses `detach_required` for an attached start whose seat does not cover
  the task.
- `backgroundOpen` carries the resume and record permits.
- `recordForOpen` returns the `RecordAuth` (`RequireRecordOn` when the open
  asks, `RecordByDefault` when it says nothing and the default is on).
- Each check runs where it runs today. Answers are unchanged.

Tests:
- `TestFreshAttachedOpenAttachesUnderTheBoundSeat`
- `TestRecordFlagNeedsItsAuthority`: Resume / Create with `Record: true`
  and nil or uncovered auth → refused, and the task is unchanged
- `TestResumeWithAnotherTasksPermitChangesNothing`
- Test setup calls take `TestPermit`-backed auths.

Commit: `server: an open's resume, record flag and control seat take their permits`.

### Task 5: Schedules

New gate API:
```go
type ScheduleBind struct{}
func (p Principal) RequireSchedulePower(held Held, pendingOrNew, bound bool, boundTask, bindTask, scheduleHex string) (Permit[ScheduleState], Permit[ScheduleBind], Verdict) // schedulePower's body: clause → Denied{Report}; a bound or bind task out of resume's scope → NotFound (task_not_reachable)
func (p Principal) RequireScheduleRunPower(held Held, state protocol.ScheduleTaskState, boundTask, scheduleHex string) (Permit[ScheduleState], Verdict) // scheduleRunPower's body
type ScheduleFire struct{ /* id, grant, record, ok */ } // implements ResumeAuth and RecordAuth for its task
func FromSchedule(f Facts, id string) (ScheduleFire, bool) // Facts.ScheduleGrant(id) (grant, record, ok)
func (s ScheduleFire) Grant() authority.Grant
```
- `FireCheck` returns `(gate.Permit[gate.ScheduleState], *FireVeto)`.
  `fireScheduleChecked` with `manual` refuses (pending, logged) unless the
  check's permit covers the schedule. The act mints `FromSchedule(id)` and
  takes its grant.
- `scheduleCreateChecked(state, bind, …)`, `scheduleEditChecked(state, bind, …)`,
  `writeBindingMode(bind, …)`. For a create, the state permit covers `""`.
- `applySpec`'s record check is `RequireRecordOn`.
- Tests:
  - `TestManualRunNeedsItsCheckPermit`;
  - `TestBindingWriteNeedsTheBindPermit`;
  - `TestFiringActsWithTheStoredGrant`;
  - the existing schedule suites.
- Commit: `server: schedule writes, binds and firings take their permits`.

### Task 6: Guards, spec, leftovers' records

- `InternalPermitCallers` gains `RecordByDefault`, `FromSchedule`,
  `BindNewChild` (derived; listed as RegisteredBy is) and `OnRunEnded`;
  `OnTaskEnded` is renamed. `TestEveryInternalConstructorIsListed` stays
  green.
- `disarmRunWatcher(p gate.TaskPermit, …)` takes the SessionMode admission
  (B-a).
- Spec §7: the P4 row gains "watcher fire" (B-c), and the P2 row names
  `FromQueuedOpen` / `OnReadopt` as not built (B-a). The P2a plan's
  "Not in this plan" items are closed with a pointer to this plan.
- Negative controls, once each:
  - G4 with a `FromSchedule` call from a handler → red;
  - a fresh open whose seat is not bound → `TestFreshAttachedOpenAttachesUnderTheBoundSeat` red;
  - `fireScheduleChecked` without the manual permit check → `TestManualRunNeedsItsCheckPermit` red.
- Commit: `server: guards and records for phase 2b`.

### Task 7: Reviews, live check, landing

- After Task 4, review Tasks 1–4. After Task 6, review the whole branch.
- Live, on a dummy harness (`$BIN/harness-cli`):
  - fresh attached open (`session new` attached, then detach);
  - `--record` open → `record ls` shows it;
  - background open → it runs;
  - `schedule new` with `--task`, `schedule run`, and a timer firing
    (cron every minute);
  - forward and exec kills (regression).
- `make test`, then `python3 scripts/land.py`. Relay the boundary block.

#### Live verification — operator smoke check, 2026-11-30 (JST)

Reverified commit `86b1e068` using binaries built by
`scripts/dummy-harness.sh up --detach --agent fake --known-psk` in a fresh
instance. The checks below used its `bash` profile and operator CLI:

- **PASS:** a fresh attached interactive session opened; Ctrl+] detached the
  client successfully, and `ls --json` reported the session as `detached`.
- **PASS:** a `--record` one-shot open appeared in `record ls`; `record get`
  returned the command's expected output.
- **PASS:** a background one-shot open ran and reached `succeeded`.
- **PASS:** `schedule new --task` bound that background task; `schedule run`
  completed with `run_now` / `process_exit`. The every-minute cron then
  completed with `fired` / `process_exit`. The same task reached run 3 and
  its recording contained the scheduled command's expected output.
- **PASS:** a local forward carried an HTTP request successfully (200);
  `forward kill` removed it from `forward ls --json`.
- **PASS:** a running `sleep` exec appeared in `exec ls --json`; `exec kill`
  removed it from the list.

This records a new live verification, not a reconstruction of a prior run.

#### Restricted-identity differential verification — 2026-11-30 (JST)

The operator smoke check above does not verify authorization compatibility.
`scripts/verify_authz` exercises the following cases using a live
task's runner-issued identity, against separate dummy instances built from
`a2496ff4` (the design's pre-migration baseline) and `86b1e068`. Both use the
same current CLI binary. Operator connections only provision tasks, set their
grants, observe state and keep objects alive for kill tests.

| Family | Checks |
|---|---|
| Fresh attached open | Missing control-seat bit; control-seat scope excludes new children; subtree-scoped spawn/control succeeds, attaches and detaches |
| Snapshot, exec, record on, session mode | Missing bit; target outside scope; target outside the capability-specific scope; in-scope success |
| Resume | Missing resume bit; target outside scope; in-scope success increments the run |
| Recorded resume | Resume held but record bit missing; record scope excludes the target; both requirements satisfied and recorded output retrieved |
| Fresh recorded spawn | Missing spawn; spawn held but record bit missing; successful recorded child creation |
| Bound schedule create | Missing schedule-edit; missing resume; bound task outside scope; successful binding |
| Schedule run | Missing schedule-run; missing resume; bound task outside scope; successful manual run with recorded output |
| Forward and exec kill | Missing bit; target outside scope; object stays registered after refusal; in-scope kill removes it |
| Stored schedule grant | After the creator's caps are revoked, both manual and timer firings retain stored `exec_run` scoped to the bound task: exec on self succeeds, exec on an existing sibling is refused |

The final run covers **43 cases: 30 refused and 13 allowed**. Refusals
preserve task membership, run/status/mode, recording, grant, conditions and
schedule binding. Schedule refusals also preserve the schedule store/detail;
kill refusals leave the registered object present. Successful writes have
separate assertions for their expected effects.

Comparison checks the allowed/refused result, CLI exit code and refusal text.
Task ids (including short ids), repo roots and exec ids are normalized.
Intermittent client transport diagnostics (`received cancel for unknown
stream`) occur on both revisions; they are saved separately from authorization
responses. Successful terminal output and timing are not compared byte for
byte. This is a finite live compatibility matrix, not coverage of every
request variant or concurrent race; B1/B5 and race-only changes are outside
this differential matrix.

To repeat against each already started dummy, use its environment and the
same CLI path, changing the instance name and output file for each revision:

```bash
eval "$(scripts/dummy-harness.sh env --name <instance>)"
python3 scripts/verify_authz --suite core --cli "$PWD/bin/harness-cli" \
  --server-cid "$CID" --repo "$REPO" --output <results.json>
```

Each process must finish successfully before comparing its JSON results.
The output contains normalized assertions; a sibling `.diagnostics.json`
file preserves incidental transport logs. Stop both dummy instances after
verification. The compared results are saved beside this plan as
`2026-11-30-authz-gate-live-results.json`.

#### Expanded CLI verification — 2026-11-30 (JST)

The verification sources are grouped under `scripts/verify_authz/`. Running
`python3 scripts/verify_authz` **with no arguments** builds both revisions,
prepares isolated dummy instances and fixtures, runs every implemented group,
compares the results and stops every started dummy. Ordinary and
server-default-recording configurations are separate runs; the caller does
not need to prepare either. Explicit flags still support selected-case runs.
See `scripts/verify_authz/README.md` for the setup, groups and limits.

The no-argument entry point completed **340 cases per revision** (336 ordinary,
4 server-default-recording) against `a2496ff4` and the `86b1e068` worktree.
There were **zero differences** in allow/refuse/filter results, exit codes or
normalized refusal messages. Each revision had 146 successful cases and 194
refused/filtered cases, including 3 filtered no-ops that correctly exit zero.
The JSON results above now include the expanded matrix.

Added coverage includes files and Git; attach/cowrite/resize; record reads,
deletion and retention; visibility; descendant-only identity writes and spawn
limits; host logs, runner management and conditioned actions; Board and agent
reach; watcher sinks and ownership; credential identity/rekey/revocation;
pending and bound schedules; real local/remote TCP/UDP data and taps;
same-connection grant changes and pubsub filtering; artificial transcripts;
neutral stream requests; local workspace wrappers and SSH-gateway execution.
Transcript fixtures are created in an isolated store; no user conversation
history is searched. Workspace cases test local-client configuration, not
restricted remote admission. Persistent-connection cases use a small Go
executable holding the real CLI client library connection.

**CLI bug found and fixed by the matrix:** a refused remote-forward setup
called interrupt cleanup from both its error path and its defer, panicking
with `close of closed channel`. Cleanup now runs once; remote setup errors
also propagate as exit code 1 instead of being discarded. Local-forward errors
return the existing exit-code error type, allowing deferred cleanup to run.
Both revisions use the same fixed CLI, so this comparison measures server
authorization rather than the historical client panic. Panics/tracebacks fail
verification and are never normalized into a refusal. Ephemeral loopback ports
and editor temporary-file names are normalized; editor files created by the
verification are cleaned up.

Validation: the no-argument 340-case run; `go test ./cmd/harness-cli`;
`go test -race ./cmd/harness-cli -run TestInterruptCleanupMayRunFromErrorAndDefer -count=1`;
`go vet ./cmd/harness-cli ./scripts/verify_authz`; Python compilation and
`git diff --check`. The server refusal/scope pins and deterministic forward /
connection-generation regressions also passed a targeted run.

This remains a finite CLI matrix. Cross-platform behavior, TUI/WebUI
rendering, privileged TUN operation, every transport/option combination and
concurrent race outcomes are not established by this live run; the README
keeps these boundaries explicit.
