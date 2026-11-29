# Authorization gate — Phase 2a Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** In the forward, exec, record, identity-kind and session-mode
families, every effect that a lookup-decided check guards takes a permit that
only package `gate` can mint, and touches only the object that permit covers.
This closes I8 (B1). Internal callers get permits minted from a fact the gate
verifies, and a static test (G4) restricts who may mint those.

**Architecture:** `gate` gains `Permit[L]`, one marker type per requirement,
and `Call.Require*` methods that run today's inline check against `Facts` and
return a permit. The check logic is moved, not rewritten. An effect reached
both from a request and from internal paths (forward and exec teardown) takes
a sealed interface (`gate.ForwardEnd`, `gate.ExecEnd`). The internal permit
types implement it, the request permit through `EndForward` / `EndExec`, and its `Covers` is checked
against the object the effect is about to touch. The callers of the internal
constructors are listed in `server/gate/callers.go` and guarded by G4.

**Tech Stack:** Go (module `github.com/on-keyday/agent-harness`), `go/ast` for G4.

**Spec:** `docs/superpowers/specs/2026-11-29-authz-gate-design.md`, §7 phase P2
(§5.4, §5.5, B1, G4). The P1 plan
(`docs/superpowers/plans/2026-11-29-authz-gate-p1.md`) built the types this
plan extends: `gate.Principal`, `gate.Call`, `gate.Held`, the route table and
`gateFacts`.

**Scope of this plan.** P2 is split into two plans; this is the first. The
second (P2b) covers OpenInteractive's effects, the schedule effects and their
internal permits; see "Not in this plan". It is written after the questions
listed there are answered. Board permits (`BoardReach`, `GrantReach`) and
watcher fire are P4, with the board wrappers (spec §7 P4).

## Global Constraints

- `server/gate` imports only the standard library, `authority`,
  `runner/protocol`, `appwire` and `objtrsf/objproto`. It never imports
  `server` or `agentboard`. (`objproto` is new: the spec's §5.1 `Facts` sketch
  already names `objproto.ConnectionID`.)
- No `.bgn` change, no wire change, no CLI / TUI / WebUI change.
- Every request is answered exactly as at `ff5c26bf`, except B1: a
  KillPortForward kills only the forward its permit was checked against.
- Existing tests are not edited to pass. A test may change HOW it reaches the
  code, and only in these ways:
  - pass `gate.TestPermit[...]` to a store or teardown effect it calls as setup;
  - call `h.ForgetIdentity(cid)` before calling a `Drop*ForConn` function directly;
  - obtain a permit through `call` / `principal(t, h, cid)`.

  It never changes WHAT it asserts. Each commit that edits tests this way
  gives the count in its message.
- Single Go tests run as
  `env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID -u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE -u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER go test <pkg> -run <name>`
  (written `$GT <pkg> -run <name>` below). The full suite is `make test`.
- The server package has a known family of flaky session-mux /
  open-interactive tests (about 1 in 6 package runs). If one of those goes red
  alone, rerun it with `-count=3` before investigating.
- Compile checks: `go build ./...` and `go vet ./server/...`. Never
  `go build ./cmd/<x>`.
- Commit on `harness/70fbad4a6eb6f1e992be8a669f1bcefd`. Stage by explicit path
  only. Run `git show --stat` after each commit. End each message with
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- The repository is public: no local hostnames, addresses or paths in code,
  comments or commit messages.
- A check's comment moves with its code into `gate`. Do not restate it at the
  call site.
- G6 (`capability_literal_guard_test.go`) fails when an allowlisted
  `file:function:Capability_X` no longer occurs. A task that moves such a
  literal into `gate` removes its entry in the same commit.

## Review Focus

1. **A connection's end still drops its forwards and execs.** `OnConnGone`
   holds only once the identity is forgotten, so the teardown order changes
   (P2-f). If a `Drop*` ran before `ForgetIdentity`, every forward and exec
   would outlive its client.
   Test: Task 4 `TestConnTeardownDropsForwardsAndExecs`. It drives the
   server's real teardown, not the `Drop*` functions directly.
2. **A displaced runner's forwards still end.** On takeover the old
   connection is still registered but displaced.
   Test: Task 4 `TestDisplacedRunnerEndsItsStateForwards`.
3. **A forward whose client closes its control stream, with the connection
   still up, is still torn down.** The connection is alive, so `OnConnGone`
   cannot mint a permit for it. The owner permit stored at registration does.
   Test: Task 4 `TestClosedControlStreamEndsTheForwardOnALiveConnection`.
4. **A cascade reaches only the target's descendants,** whether the operator
   or a task wrote the caps.
   Test: Task 3 `TestCascadeFromCoversOnlyDescendants`, and the existing
   cascade tests stay green.
5. **A permit for one object never ends another.** Kill forward A holding a
   permit for B: `no_such_forward`, and A stays. The same holds for execs.
   Test: Task 3 `TestPermitCoversOnlyItsObject`, plus the B1 test in Task 4.

## Decisions this plan makes (author calls, for the reviewer)

- **P2-a. P2 is split.** This plan covers the families whose guard is
  unconditional for the effect. OpenInteractive's `Tasks.Resume` /
  `CreateWithinLimits` / `Assign` / `startSession` / `startRecording` /
  `openBackground` are each guarded by a different set of lookup-decided
  checks depending on the request (detached or attached, recording or not,
  fresh or resume). The spec does not say which permit such an effect takes
  ("Not in this plan" Q1). The schedule firing path's permits depend on that
  answer.
- **P2-b. Request permits are `Permit[L]`; internal permits are their own
  gate types.** An effect reached from both takes a sealed interface whose
  `Covers` the effect checks against the object it is about to touch. Spec
  §5.5 does not fix the types. A single `Permit[L]` would have to describe
  "every forward of a connection", which has no `(target, object)` shape.
- **P2-c. Markers beyond the spec's three families** (LaterID, deferred
  clause, Condition): `ExecKill`, `Regrant`, `Rekey`, `OperatorOnly` and
  `Admitted`. Spec §5.4 lists the effects of ExecRunKill and the identity
  kinds but names no family for their checks.
- **P2-d. CredentialRekey is included.** `rekeyReaches`
  (`credential_handler.go:335`) is lookup-decided like `regrantReaches`, and
  its effect `RekeyCredentialDeferred` is a grant write. The spec survey
  (§10.1) does not list it. Omitting it would leave D4 unmet for one kind.
  The P1 final review deferred this to P2: the descendant walks in
  `regrantReaches` / `rekeyReaches` still decide authority in `server`.
  Task 3 moves both into `gate`.
- **P2-e. RecordSwitch's effect is an extracted `switchRecording`.** The mux
  and store writes it makes (`StartRecording`, `StopRecording`,
  `Tasks.SetRecord`) are shared with re-adoption and RecordDelete, which no
  lookup-decided check guards, so they stay raw.
- **P2-f. `OnConnGone`'s fact is "the connection has no recorded identity".**
  `ForgetIdentity` moves in `handleConnection`'s teardown to directly after
  the `activeConns` delete and before the `Drop*` calls. Every connection that
  can register a forward or an exec has an identity (B5), so none is dropped
  early. A runner connection has no identity, so its fact is
  `OnRunnerGone`'s instead: no runner is registered on the cid, or the runner
  on it is displaced. `registry.Remove` runs in the function body, before the
  deferred teardown (`server.go:1730`).
- **P2-g. `gate.TestPermit[L]` exists for tests.** Store effects are setup
  calls in many tests (`Tasks.SetCaps` 25, `SwitchRunMode` 11). G4 refuses
  any call to it from a non-test server file.
- **P2-h. `RequireClause` is a generic function, not a method.** Go methods
  cannot take type parameters:
  `gate.RequireClause[gate.RecordKeepClause](c, "")`.
- **P2-i. `RequireUnbind` returns both of its facts** (bit held, task in
  reach), so SessionMode (bit first) and OpenInteractive (reach first) keep
  their own answer orders.

---

## File Structure

| file | responsibility |
|---|---|
| `authority/need.go` | `LaterID` on every `Later` |
| `authority/later_id_test.go` | every `Later` carries an ID |
| `server/gate/permit.go` | `Permit[L]`, markers, `Verdict`, `TestPermit`, `TaskPermit` |
| `server/gate/require.go` | `Call.Require*` methods and `RequireClause` |
| `server/gate/internal.go` | internal permit types and constructors; `ForwardEnd`, `ExecEnd`, `ForwardFacts`, `ExecFacts` |
| `server/gate/facts.go` | the new `Facts` methods |
| `server/gate/callers.go` | `InternalPermitCallers` (G4) |
| `server/gate/*_test.go` | unit tests against `fakeFacts` |
| `server/gate_facts.go` | `gateFacts` implements the new methods |
| `server/gate_guard_test.go` | G4, and the G5 clause-marker test |
| `server/port_forward*.go`, `server/task_handler.go` | forward family |
| `server/exec_run.go`, `server/forward_events.go` | exec family |
| `server/record_handlers.go`, `server/recordstore.go` | record family |
| `server/set_caps_handler.go`, `server/task_rename.go`, `server/set_parent_handler.go`, `server/credential_handler.go`, `server/credential_store.go`, `server/taskstore.go` | identity kinds |
| `server/session_mode.go`, `server/schedule_handler.go` | session mode, unbind |
| `server/server.go` | teardown order (P2-f) |

---

### Task 1: `LaterID` in `authority`

**Files:**
- Modify: `authority/need.go` (`Later`, the `scheduleBinding` / `scheduleState` / `boardReach` builders, every `Later{...}` literal in `RequestNeed`)
- Test: `authority/later_id_test.go`

**Interfaces:**
- Produces:
  ```go
  type LaterID uint8
  const (
  	LaterUnset            LaterID = iota // never returned
  	LaterScheduleBinding                 // "schedule binding"
  	LaterScheduleState                   // "schedule state"
  	LaterBoardReach                      // "board reach"
  	LaterForwardDirection                // "forward direction"
  	LaterRecordRetention                 // "record retention"
  	LaterGrantReach                      // "grant reach"
  )
  type Later struct { ID LaterID; What string; Possible protocol.Capability; Report protocol.Capability }
  ```
- `What`, `Possible` and `Report` are unchanged everywhere.

- [ ] **Step 1: Write the failing tests** in `authority/later_id_test.go`:
  - `TestEveryLaterCarriesAnID`: for every kind and every `Variants(k)` request,
    every `RequestNeed(r).Later[i].ID != LaterUnset`. The failure message names
    the kind, the variant and the index.
  - `TestLaterIDMatchesWhat`: each `ID` maps to exactly one `What` string,
    following the table above, over all kinds and variants.
- [ ] **Step 2: Run and confirm it fails to compile.** `$GT ./authority/ -run 'TestEveryLaterCarriesAnID|TestLaterIDMatchesWhat'`
- [ ] **Step 3: Implement.** Add `ID` to every literal and builder.
- [ ] **Step 4: Run.** `$GT ./authority/` → PASS; `go build ./...` → OK.
- [ ] **Step 5: Commit** `authority/need.go authority/later_id_test.go`. Message: `authority: name every later requirement (LaterID)`.

---

### Task 2: Permits, facts and internal permit types in `gate`

**Files:**
- Create: `server/gate/permit.go`, `server/gate/internal.go`
- Modify: `server/gate/facts.go`, `server/gate/fakes_test.go`, `server/gate_facts.go`
- Test: `server/gate/permit_test.go`

**Interfaces:**
- Produces (exact):
  ```go
  // permit.go
  type Permit[L any] struct {
  	target    string // task hex the check was made against
  	object    uint64 // forward / exec / record run it covers
  	anyTarget bool   // OperatorOnly
  	anyObject bool   // a permit about the task, not one object in it
  	ok        bool   // the zero Permit covers nothing
  }
  func (p Permit[L]) Covers(target string, object uint64) bool
  func (p Permit[L]) Target() string

  // markers: LaterID-keyed
  type ForwardDirection struct{}; type RecordRetention struct{}; type ScheduleBinding struct{}
  // markers: one per ClauseID that a route defers (P1's routes.go). Each has
  // an unexported clauseID() authority.ClauseID.
  type ControlSeatClause struct{}; type RecordOnClause struct{}; type RecordKeepClause struct{}
  type RecordSwitchClause struct{}; type ScheduleSpawnClause struct{}; type ScheduleResumeClause struct{}
  type ClauseMarker interface{ clauseID() authority.ClauseID }
  func HasClauseMarker(id authority.ClauseID) bool // G5
  // the other markers
  type Condition struct{}; type ExecKill struct{}; type Regrant struct{}; type Rekey struct{}
  type OperatorOnly struct{}; type Admitted struct{}
  type TaskPermit = Permit[Admitted]

  type VerdictKind uint8
  const ( verdictUnset VerdictKind = iota; Allowed; NotFound; Denied; OutsideCondition )
  type Verdict struct { Kind VerdictKind; Report protocol.Capability } // Report set only for Denied

  // TestPermit is for tests that call an effect as setup. G4 refuses it
  // from any non-test server file.
  func TestPermit[L any](target string, object uint64) Permit[L]

  // facts.go — appended to Facts
  type ForwardFacts struct {
  	ID uint64; TaskHex string; Direction protocol.PortForwardDirection
  	TargetPort, BindPort uint16; ClientCID objproto.ConnectionID; RunnerCID string
  }
  type ExecFacts struct {
  	ID uint64; TaskHex string; RunnerID protocol.RunnerID; ClientCID objproto.ConnectionID
  	HasAction bool; Action [16]byte
  }
  ForwardOf(id uint64) (ForwardFacts, bool)
  ExecOf(id uint64) (ExecFacts, bool)
  RecordRetention(taskHex string, run uint32) (forever bool, ttl time.Duration, ok bool)
  TaskEnded(taskHex string) bool                     // gone, or not Running/Detached (visiblePortForwards' rule)
  ConnIdentified(cid objproto.ConnectionID) bool      // an identity is recorded for cid
  RunnerConnCurrent(cid objproto.ConnectionID) bool   // a runner is registered on cid and not displaced
  RunnerCurrentFor(cid objproto.ConnectionID, r protocol.RunnerID) bool // Registry.isCurrentRunner

  // internal.go
  type ForwardEnd interface{ CoversForward(ForwardFacts) bool; sealed() }
  type ExecEnd    interface{ CoversExec(ExecFacts) bool; sealed() }
  // A request's permit becomes one through a wrapper: Go has no methods on one
  // instantiation of Permit[L], and a method on every Permit[L] would let
  // Permit[Regrant] end a forward.
  func EndForward(p Permit[ForwardDirection]) ForwardEnd
  func EndExec(p Permit[ExecKill]) ExecEnd
  type TaskEnd struct{ /* task */ }            // ForwardEnd: f.TaskHex == task
  type ConnEnd struct{ /* cid */ }             // ForwardEnd: f.ClientCID == cid; ExecEnd: e.ClientCID == cid
  type RunnerEnd struct{ /* cid */ }           // ForwardEnd: f.RunnerCID == cid.String()
  type RunnerForwardReport struct{ /* cid, id */ } // ForwardEnd: f.ID == id && f.RunnerCID == cid.String()
  type RunnerExecReport struct{ /* cid, id */ }    // ExecEnd: e.ID == id (the runner check is at mint)
  type ForwardOwner struct{ /* id */ }         // ForwardEnd: f.ID == id
  type ExecRollback struct{ /* task, id */ }   // ExecEnd: e.ID == id && e.TaskHex == task
  func OnTaskEnded(f Facts, taskHex string) (TaskEnd, bool)       // f.TaskEnded
  func OnConnGone(f Facts, cid objproto.ConnectionID) (ConnEnd, bool) // !f.ConnIdentified
  func OnRunnerGone(f Facts, cid objproto.ConnectionID) (RunnerEnd, bool) // !f.RunnerConnCurrent
  func OnRunnerForward(f Facts, cid objproto.ConnectionID, id uint64) (RunnerForwardReport, bool) // ForwardOf(id).RunnerCID == cid.String()
  func OnRunnerExec(f Facts, cid objproto.ConnectionID, id uint64) (RunnerExecReport, bool)       // RunnerCurrentFor(cid, ExecOf(id).RunnerID)
  // Derived from a request's own permit (spec §5.5 "p.Rollback()"). Free
  // functions: Go has no methods on one instantiation of a generic type.
  func RegisteredBy(p Permit[Condition], forwardID uint64) ForwardOwner // invalid p → zero owner, which covers nothing
  func RollbackOf(p Permit[Condition], execID uint64) ExecRollback       // covers execID on p.Target()
  func CascadeFrom(f Facts, p Permit[Regrant], childHex string) (Permit[Regrant], bool) // childHex is a strict descendant of p.Target()
  ```
- Every zero value covers nothing. That holds for the internal types too
  (`ok bool` inside).
- `gateFacts` implements each new method by reading what today's code reads:
  - `ForwardOf`: `pforwards().get`;
  - `ExecOf`: `execs().get`;
  - `RecordRetention`: `Records.Retention` (false when `Records == nil`);
  - `TaskEnded`: `Tasks.Get` plus the status rule;
  - `ConnIdentified`: `identities` under `clientKindsMu`;
  - `RunnerConnCurrent`: `Registry` has `cid` and `!displaced(cid)`;
  - `RunnerCurrentFor`: `isCurrentRunner`.

- [ ] **Step 1: Write the failing tests** in `server/gate/permit_test.go`:
  - `TestZeroPermitsCoverNothing`: the zero `Permit[ForwardDirection]`,
    `TaskEnd`, `ConnEnd`, `RunnerEnd`, `RunnerForwardReport`,
    `RunnerExecReport`, `ForwardOwner` and `ExecRollback` each return
    `Covers(...) == false` for a fully populated facts value.
  - `TestPermitCoversOnlyItsObject` (Review Focus 5): `TestPermit[ForwardDirection]("t1", 7)`
    covers `("t1", 7)` and not `("t1", 8)` or `("t2", 7)`.
  - `TestInternalConstructorsCheckTheirFact`: with `fakeFacts`, each
    constructor returns `ok == false` when its fact does not hold, and a value
    whose `Covers` matches the documented field when it does. For example,
    `OnConnGone` on an identified cid → false.
  - `TestCascadeFromCoversOnlyDescendants` (Review Focus 4): from a permit on
    `A`, the children map `A→B→C`: `B` and `C` are ok, while `A` itself, a
    sibling `D` and `A`'s parent are not.
  - `TestEveryDeferredClauseIDHasAMarker`: `HasClauseMarker` is true for
    `ClauseControlSeat`, `ClauseRecordOn`, `ClauseRecordKeep`,
    `ClauseRecordSwitch`, `ClauseScheduleSpawn` and `ClauseScheduleResume`.
- [ ] **Step 2: Confirm it fails to compile.** `$GT ./server/gate/`
- [ ] **Step 3: Implement** `permit.go`, `internal.go`, the `Facts` additions, `fakeFacts`, and `gateFacts`.
- [ ] **Step 4: Run.** `$GT ./server/gate/` → PASS; `go build ./... && go vet ./server/...` → OK.
- [ ] **Step 5: Commit** each file by name. Message: `gate: permits, and the facts internal permits are minted from`.

---

### Task 3: `Call.Require*` — today's lookup checks, returning permits

**Files:**
- Create: `server/gate/require.go`
- Test: `server/gate/require_test.go`

**Interfaces:**
- Consumes: Task 2.
- Produces (exact). Each body is the inline check it replaces, ported with its
  comment. The source of each is given at the end of its line:
  ```go
  func (c *Call[C]) TargetPermit() TaskPermit // the target the Router admitted; panics on a route with none (as Target)
  func (c *Call[C]) RequireForward(id uint64) (Permit[ForwardDirection], Verdict)
  	// task_handler.go serveKillPortForward: ForwardOf miss or not Visible → NotFound;
  	// !Has(ForwardCap(dir)) || !InScopeIgnoringCondition → Denied{ForwardCap(dir)};
  	// !AuthorizeObject(…, forwardObject(registrationPort(…))) → OutsideCondition.
  	// Permit: target = f.TaskHex, object = id.
  func (c *Call[C]) RequireExec(id uint64) (Permit[ExecKill], Verdict)
  	// exec_run.go handleExecRunKill: every refusal is NotFound. Permit: target, object = id.
  func (c *Call[C]) RequireObject(bit protocol.Capability, obj authority.Object) (Permit[Condition], Verdict)
  	// AuthorizeObject(bit, c.Target(), obj) → else OutsideCondition. Permit: target, anyObject.
  func (c *Call[C]) RequireUnconditioned(bit protocol.Capability) (Permit[Condition], Verdict)
  	// exec_run.go execGate raw argv: InScope(bit, c.Target()) → else OutsideCondition.
  func RequireClause[M ClauseMarker, C Conn](c *Call[C], targetHex string) (Permit[M], Verdict)
  	// the request's clause with M's ID: !HasAny(AnyOf) → Denied{Report}; targetHex != ""
  	// and no held bit of AnyOf has targetHex in its scope → NotFound. Permit: target = targetHex
  	// (anyTarget when ""). A request whose need has no such clause: slog.Error and NotFound.
  func (c *Call[C]) RequireRetention(k Permit[RecordKeepClause], taskHex string, run uint32, forever bool, ttl time.Duration) (Permit[RecordRetention], Verdict)
  	// record_handlers.go RecordKeep arm from "reach :=" to gate(recordBit, task), in that order:
  	// reach over ScopeBit's bits → NotFound; RecordRetention miss → NotFound;
  	// !Has(RecordKeepCap(…)) → Denied{that bit}; !InScope → NotFound. Invalid k → NotFound.
  	// Permit: target = taskHex, object = run.
  func (c *Call[C]) RequireUnbind(taskHex string) (p Permit[ScheduleBinding], held, reach bool)
  	// held = Has(UnbindCap); reach = InScope(UnbindCap, taskHex) (schedule_handler.go unbindRefusal).
  	// p is valid only when both hold.
  func (c *Call[C]) RequireRegrant(targetHex string) (Permit[Regrant], bool)
  	// operator, or set_caps_handler.go regrantReaches (moved here; Children from Facts).
  func (c *Call[C]) RequireRekey(idHex string) (Permit[Rekey], bool)
  	// credential_handler.go:204: InScope(CentralCap(CredentialRekey), idHex) && rekeyReaches (moved here).
  func (c *Call[C]) RequireOperator() (Permit[OperatorOnly], bool) // IsOperator; anyTarget
  ```
- `server/set_caps_handler.go:regrantReaches` and
  `server/credential_handler.go:rekeyReaches` are deleted in Task 6, when
  their last callers move onto these methods.

- [ ] **Step 1: Write the failing tests** in `server/gate/require_test.go`. Use
  `fakeFacts` and a `Call` built through a one-route `Router` (the P1 test
  pattern in `route_test.go`). There is one test per method, and its cases
  are the refusal order listed above. Each case asserts the `Verdict` (kind
  and `Report`) and, when the call is allowed, `Covers` on the permit. Three
  of them name their cases:
  - `TestRequireForwardOrder`: invisible-and-unheld → NotFound (not Denied);
    visible but missing the bit → `Denied{ForwardCap(dir)}`; in reach with
    the port outside the condition → OutsideCondition.
  - `TestRequireRetentionOrder`: out of reach with no record → NotFound
    before the retention lookup (the fake records whether
    `RecordRetention` was called, and it must not be).
  - `TestRequireRegrant`: operator → ok on any target; a task → ok only on a
    strict descendant inside its resume scope; self → false.
- [ ] **Step 2: Confirm it fails to compile.** `$GT ./server/gate/ -run Require`
- [ ] **Step 3: Implement** `require.go`.
- [ ] **Step 4: Run.** `$GT ./server/gate/` → PASS.
- [ ] **Step 5: Commit.** Message: `gate: the lookup-decided checks, returning permits`.

---

### Task 4: Forward family, and B1

**Files:**
- Modify: `server/task_handler.go` (`serveKillPortForward`, `serveOpenPortForward`, `serveRegisterPortForward`), `server/port_forward.go` (`handleOpenPortForward`, `handleRegisterPortForward`, every `pforwards().add` site, `watchRemoteForwardControl`), `server/port_forward_list.go` (`killPortForward`, `closePortForward`, `teardownPortForward`, `visiblePortForwards`, `reapTaskPortForwards`, `DropPortForwardsForConn`, `DropRunnerStateForwards`, `handleForwardEnded`), `server/port_forward_registry.go` (test hook), `server/server.go` (teardown order, P2-f)
- Modify: `server/gate/callers.go` (`InternalPermitCallers`, forward entries)
- Test: `server/forward_permit_test.go`; existing forward tests (rewire only)

**Interfaces:**
- Consumes: Tasks 2–3.
- Produces:
  ```go
  func (h *TaskHandler) killPortForward(p gate.Permit[gate.ForwardDirection], id uint64) protocol.KillPortForwardStatus
  func (h *TaskHandler) closePortForward(by gate.ForwardEnd, pf *portForward, reason protocol.PortForwardCloseReason, detail string) bool
  func (h *TaskHandler) teardownPortForward(by gate.ForwardEnd, pf *portForward, reason protocol.PortForwardCloseReason, detail string, notify bool) bool
  func (h *TaskHandler) handleOpenPortForward(p gate.Permit[gate.Condition], conn ConnHandle, req *protocol.OpenPortForwardRequest) protocol.OpenPortForwardResponse
  func (h *TaskHandler) handleRegisterPortForward(p gate.Permit[gate.Condition], conn ConnHandle, req *protocol.RegisterPortForwardRequest, cid objproto.ConnectionID) protocol.RegisterPortForwardResponse
  // portForward gains: owner gate.ForwardOwner — set from gate.RegisteredBy(p, id) at every add site
  // portForwardRegistry gains: afterGet func(id uint64, found bool) — nil in production; tests only
  var InternalPermitCallers = map[string][]string{ // callers.go; Task 5 and 6 append
  	"OnTaskEnded":     {"port_forward_list.go:reapTaskPortForwards", "port_forward_list.go:visiblePortForwards"},
  	"OnConnGone":      {"port_forward_list.go:DropPortForwardsForConn"},
  	"OnRunnerGone":    {"port_forward_list.go:DropRunnerStateForwards"},
  	"OnRunnerForward": {"port_forward_list.go:handleForwardEnded"},
  	"TestPermit":      {},
  }
  ```
- Rules:
  - `teardownPortForward` builds `gate.ForwardFacts` from `pf` and returns
    false, touching nothing, when `!by.Covers(facts)`. `killPortForward`
    re-gets the forward and answers `NoSuchForward` unless
    `p.Covers(pf.taskIDHex, id)`. Nothing else changes in either.
  - When an internal caller's constructor answers false, the caller logs
    `slog.Error` with the forward id and does not tear down. In production
    that cannot happen once P2-f is in place, and the tests below pin it.
  - `serveKillPortForward` becomes `RequireForward`, then a switch on the
    verdict: `NotFound` → `killStatus = NoSuchForward` with no kill;
    `Denied` → `denyTaskControl(…, v.Report)`; `OutsideCondition` →
    `OutsideCondition`; `Allowed` → `killPortForward(p, id)`.
  - `serveOpenPortForward` and `serveRegisterPortForward`:
    `c.RequireObject(need, forwardObject(…))` replaces `c.AuthorizeObject`.
    Its permit flows to the handler, and `OutsideCondition` keeps today's
    response. Each handler answers `NoSuchTask` unless
    `p.Covers(<its task hex>, 0)`.
  - `handleConnection`'s teardown (`server.go` deferred func) calls
    `ForgetIdentity` directly after the `activeConns` delete. Before moving it,
    read `DropPortForwardsForConn`, `DropRunnerStateForwards`,
    `DropExecRunsForConn` and `DropIdleWatchersForConn` and every function
    they call. If one of them reads the closing connection's identity
    (`identityOf`, `Resolve`, a principal), stop and report.

- [ ] **Step 1: Write the B1 test red against today's code.**
  `TestKillPortForwardKillsOnlyTheForwardItChecked` (spec V3). The caller is
  a task whose visibility covers task `T2` and who holds no forward bit.
  Kill forward id `N`, which does not exist yet. `afterGet` is set so that the
  first miss for `N` registers a forward of `T2` with id `N`. Assert that the
  answer is `NoSuchForward` and that forward `N` is still registered. Today
  `killPortForward`'s own `get` finds the new forward and kills it, so the
  test is red. Add the `afterGet` hook in this step: it is the hook alone,
  with no other change. Commit the hook and the red test together only if the
  test is red; record the red output in the commit message.
- [ ] **Step 2: Write the remaining tests** in `server/forward_permit_test.go`:
  - `TestConnTeardownDropsForwardsAndExecs` (Review Focus 1): through a real
    `Server.handleConnection` close, a client's `-L` forward and a running
    exec are both gone afterwards. (The exec half goes green in Task 5. Mark
    it with `t.Skip("exec: Task 5")` here and remove the skip there.)
  - `TestDisplacedRunnerEndsItsStateForwards` (Review Focus 2): a second
    runner connection with the same identity displaces the first, and the
    first one's `-R` forward is closed with `RunnerGone`.
  - `TestClosedControlStreamEndsTheForwardOnALiveConnection` (Review Focus 3).
  - `TestInternalTeardownRefusedWithoutItsFact`: `reapTaskPortForwards` on a
    task that is still Running leaves its forward registered.
- [ ] **Step 3: Implement** the signatures and rules above. Rewire the
  existing tests that call `killPortForward` (5), `closePortForward` (1),
  `teardownPortForward` (1), `handleOpenPortForward` (4) and
  `handleRegisterPortForward` (8) with `gate.TestPermit` or through
  `Handle`. Tests that call `DropPortForwardsForConn` directly get
  `h.ForgetIdentity(cid)` first.
- [ ] **Step 4: Run.** `$GT ./server/ -run 'Forward|TestPin|TestEveryNonDeferredClause|TestTaskBearingKinds'`, then `make test` → PASS.
- [ ] **Step 5: Commit** by path. Message: `server: forward effects take the permit they were checked against (B1)`. The body gives the rewired test count and the Step 1 red output.

---

### Task 5: Exec family

**Files:**
- Modify: `server/exec_run.go` (`handleOpenExecRun`, `execGate`, `openExecRun`, `handleExecRunKill`, `stopExecOnRunner`, `handleExecRunFinished`, `onExecRunFinished`, `DropExecRunsForConn`), `server/forward_events.go` (`removeExec`), `server/task_handler.go` (`serveOpenExecRun`, the ExecRunKill serve), `server/gate/callers.go`
- Test: `server/exec_permit_test.go`; existing exec tests (rewire only)

**Interfaces:**
- Produces:
  ```go
  func (h *TaskHandler) execGate(c *call, body *protocol.ExecRunBody) ([]string, *execAction, gate.Permit[gate.Condition], protocol.ExecRunStatus)
  func (h *TaskHandler) openExecRun(p gate.Permit[gate.Condition], conn ConnHandle, req *protocol.ExecRunRequest, body *protocol.ExecRunBody, act *execAction) protocol.ExecRunResponse
  func (h *TaskHandler) handleExecRunKill(c *call, req *protocol.ExecRunKillRequest) protocol.ExecRunKillResponse
  func (h *TaskHandler) removeExec(by gate.ExecEnd, execID uint64, kind protocol.ExecEventKind, exitCode int32) (*execRun, bool)
  func (h *TaskHandler) stopExecOnRunner(by gate.ExecEnd, e *execRun, why string)
  func (h *TaskHandler) onExecRunFinished(by gate.RunnerExecReport, fin *protocol.ExecRunFinished)
  // callers.go appends:
  //   "OnConnGone":   + "exec_run.go:DropExecRunsForConn"
  //   "OnRunnerExec": {"exec_run.go:handleExecRunFinished"}
  ```
- Rules:
  - `execGate` keeps its order. The raw-argv branch's `InScope` becomes
    `c.RequireUnconditioned`. The action branch's `AuthorizeObject` becomes
    `c.RequireObject(run, Object{ActionSet, id})`, which stays after the
    `Actions.Get` lookup, so `NoSuchAction` still precedes
    `OutsideCondition` (spec §5.4).
  - `openExecRun`'s three rollback sites (the two `removeExec(…Failed…)` and
    the `stopExecOnRunner(…"client disconnected")` after the `still` check)
    pass `gate.RollbackOf(p, execID)`.
  - `removeExec` and `stopExecOnRunner` build `gate.ExecFacts` from the exec
    and do nothing when `!by.Covers(facts)`. `removeExec` re-gets by id
    before removing. `handleExecRunKill` is `RequireExec` →
    `NotFound` on any refusal → `removeExec(p, …)` → `stopExecOnRunner(p, …)`
    → `writeExecEvent`.

- [ ] **Step 1: Write the failing tests** in `server/exec_permit_test.go`:
  - `TestExecKillPermitDoesNotEndAnotherExec`: a `Permit[ExecKill]` for exec
    `A` passed to `removeExec` for exec `B` returns `(nil, false)`, and `B`
    stays listed.
  - `TestExecFinishedFromAnotherRunnerIsIgnored`: `handleExecRunFinished`
    from a connection that is not the exec's current runner leaves the exec
    registered. This holds today too, so it is a pin, not a red test.
  - Remove the `t.Skip` from `TestConnTeardownDropsForwardsAndExecs`.
- [ ] **Step 2: Run them.** The first fails to compile (signatures).
- [ ] **Step 3: Implement.** Rewire the tests that call `removeExec` (1) and `openExecRun` (1).
- [ ] **Step 4: Run.** `$GT ./server/ -run 'Exec|TestPin|TestEveryNonDeferredClause|TestTaskBearingKinds'`, then `make test` → PASS.
- [ ] **Step 5: Commit.** Message: `server: exec effects take a permit for the exec they end`.

---

### Task 6: Records, identity kinds and session mode

Three families, one commit each. Each family's steps are: write its test,
implement, rewire, `make test`, commit.

**Files:**
- Records: `server/record_handlers.go` (RecordKeep and RecordSwitch arms; a new `switchRecording`), `server/recordstore.go` (`SetRetention`)
- Identity kinds: `server/set_caps_handler.go` (`handleSetCaps`, `finishSetCaps`; delete `regrantReaches`), `server/taskstore.go` (`SetCaps`, `SetParent`, `SwapWithParent`), `server/task_rename.go` (`SetName`, `handleTaskRename`), `server/set_parent_handler.go`, `server/credential_handler.go` (delete `rekeyReaches`), `server/credential_store.go` (`RekeyCredentialDeferred`), and each serve function that passes `c.Principal` to these handlers, which passes `c` instead
- Session mode: `server/session_mode.go`, `server/taskstore.go` (`SwitchRunMode`), `server/schedule_handler.go` (`unbindSchedule`; delete `unbindRefusal`), `server/task_handler.go` (OpenInteractive's unbind: `handleOpenInteractiveWith` takes `c *call`, or a `gate.Permit[gate.ScheduleBinding]` obtained in it, at the place `unbindRefusal` is called today)
- `server/gate/callers.go`: `"CascadeFrom": {"set_caps_handler.go:finishSetCaps"}`
- Test: `server/record_permit_test.go`, `server/identity_permit_test.go`, `server/session_mode_permit_test.go`

**Interfaces:**
- Produces:
  ```go
  func (s *RecordStore) SetRetention(p gate.Permit[gate.RecordRetention], task string, run uint32, forever bool, ttl time.Duration, now time.Time) error // !Covers(task, run) → os.ErrNotExist, as for a missing run today
  func (h *TaskHandler) switchRecording(p gate.Permit[gate.RecordSwitchClause], task string, on bool) protocol.RecordStatus // the RecordSwitch arm after the gate; !Covers(task, 0) → NotFound
  func (s *TaskStore) SetCaps(p gate.Permit[gate.Regrant], id string, u GrantUpdate, by AuthorityWrite) (TaskEntry, bool)   // !Covers(id) → (zero, false)
  func (s *TaskStore) SetName(p gate.Permit[gate.Regrant], id, name string) bool
  func (s *TaskStore) SetParent(p gate.Permit[gate.OperatorOnly], id string, parent protocol.TaskID) (TaskEntry, bool)
  func (s *TaskStore) SwapWithParent(p gate.Permit[gate.OperatorOnly], id string) (target, former TaskEntry, err error) // invalid p → ErrSwapNotFound
  func (s *TaskStore) RekeyCredentialDeferred(p gate.Permit[gate.Rekey], id string, pub [32]byte, expiresAt time.Time, u *GrantUpdate, by AuthorityWrite) (TaskEntry, func(), error) // !Covers(id) → ErrNoSuchTask, as for a missing task today
  func (h *TaskHandler) rekeyLocked(p gate.Permit[gate.Rekey], idHex string, pub [32]byte, expiresAt time.Time, u *GrantUpdate, by AuthorityWrite) (TaskEntry, func(), error) // threads p through
  func (s *TaskStore) SwitchRunMode(p gate.TaskPermit, id string, mode protocol.RunMode, cond RunConditions, now int64) (TaskEntry, error) // !Covers(id) → ErrSwitchNotFound
  func (h *TaskHandler) unbindSchedule(p gate.Permit[gate.ScheduleBinding], taskHex string, by protocol.ClientKind, actor protocol.TaskID) // !Covers(taskHex) → no-op + slog.Error
  ```
- Rules:
  - RecordKeep: `RequireClause[RecordKeepClause](c, "")` where the inline
    clause check is today (`Denied` → `denyTaskControl(v.Report)`), then
    `RequireRetention` (`NotFound` → `RecordStatus_NotFound`, `Denied` →
    `denyTaskControl(v.Report)`), then `SetRetention(p, …)`.
  - RecordSwitch: `RequireClause[RecordSwitchClause](c, task)` replaces
    `gate(recordBit, task)`, with `Denied` and `NotFound` mapped as `gate`
    mapped them. The rest of the arm becomes `switchRecording`.
  - SetCaps / TaskRename: `RequireRegrant(target)`, whose false answer is the
    kind's `NotFound`, replaces `!operator && !regrantReaches`. Its permit
    flows into `Tasks.SetCaps` / `SetName`. In `finishSetCaps`, each
    cascade child's write takes `gate.CascadeFrom(gateFacts{h}, p, childHex)`
    and skips the child when it is false.
  - SetParent: `RequireOperator()` replaces `!p.IsOperator()`, with the same
    answer (`NotOperator`).
  - CredentialRekey: `RequireRekey(idHex)` replaces the check at
    `credential_handler.go:204`, with the same answer. Its permit flows to
    `RekeyCredentialDeferred`.
  - SessionMode: `c.TargetPermit()` flows to `SwitchRunMode`. The unbind
    check is `RequireUnbind(taskID)`: `!held` → `denyTaskControl(UnbindCap)`,
    then `!reach` → `NotFound` (today's order). Its permit flows to
    `unbindSchedule`. In OpenInteractive, the S-D15 block keeps its order
    (`!reach` → `ResumeNotFound`, `self` → `ScopeNotPermitted`, `!held` →
    `ScopeNotPermitted` with its message) and the permit flows to
    `unbindSchedule` at `task_handler.go:2154`.

- [ ] **Step 1 (records): Write the tests** in `server/record_permit_test.go`.
  `TestSetRetentionRefusesAnUncoveredRun`: a permit for run 1 passed for
  run 2 → error, and the retention is unchanged.
  **Implement, rewire** `SetRetention` (4), run `make test`, **commit**
  `server: record keep and record switch take their permits`.
- [ ] **Step 2 (identity kinds): Write the tests** in
  `server/identity_permit_test.go`:
  - `TestSetCapsWithAPermitForAnotherTaskChangesNothing`: a
    `Permit[Regrant]` for `T1` passed to `Tasks.SetCaps` for `T2` returns
    `(zero, false)`, and `T2`'s grant is unchanged. (Cascade coverage is
    Task 2's `TestCascadeFromCoversOnlyDescendants`; the existing cascade
    tests pin that the cascade still reaches every descendant.)
  - `TestRenameWithAPermitForAnotherTaskChangesNothing`.

  **Implement, rewire** `Tasks.SetCaps` (25), `Tasks.SetParent` (2) and
  `SwapWithParent` (7), run `make test`, **commit**
  `server: grant, name, parent and re-key writes take the permit for their target`.
- [ ] **Step 3 (session mode): Write the test** in
  `server/session_mode_permit_test.go`.
  `TestSwitchRunModeRefusesAnotherTasksPermit`: a `TaskPermit` for `T1`
  passed to `SwitchRunMode` for `T2` → `ErrSwitchNotFound`, and `T2`'s mode
  is unchanged.
  **Implement, rewire** `SwitchRunMode` (11), run `make test`, **commit**
  `server: run-mode switch and unbind take their permits`.

---

### Task 7: G4 and the clause-marker guard

**Files:**
- Modify: `server/gate_guard_test.go`, `server/gate/callers.go` (the final `InternalPermitCallers`)

**Interfaces:**
- Consumes: `gate.InternalPermitCallers`, `gate.HasClauseMarker`, the route table.

- [ ] **Step 1: Write the tests.**
  - `TestInternalPermitConstructorsOnlyFromListedCallers` (G4). Use the same
    reference walk as the G3 test (a call, or a function value, also under an
    aliased import). For every key of `InternalPermitCallers`, every
    referencing function in a non-test `server/*.go` file is in that key's
    list. Every list entry has at least one reference. `TestPermit` has an
    empty list, so any non-test reference fails.
  - `TestEveryDeferredClauseHasAMarker` (G5): for every route in
    `h.routes()`, every `Deferred` id satisfies `gate.HasClauseMarker`.
- [ ] **Step 2: Run.** `$GT ./server/ -run 'TestInternalPermitConstructorsOnlyFromListedCallers|TestEveryDeferredClauseHasAMarker'` → PASS.
- [ ] **Step 3: Negative controls** (V2). Run each once, revert it, and record the output in the commit message:
  - G4: `_, _ = gate.OnConnGone(gateFacts{h}, cid)` in `board_handler.go` → red.
  - G4 `TestPermit`: `gate.TestPermit[gate.Regrant]("", 0)` in `whoami.go` → red.
  - G4 alias: `f := gx.OnTaskEnded` under `gx "…/server/gate"` in a handler → red.
  - G1: calling `h.Tasks.SetCaps(targetHex, u, by)` without a permit does not compile.
  - B1 (spec V3): revert `killPortForward`'s `Covers` check, and the Task 4 B1 test goes red.
- [ ] **Step 4: Commit.** Message: `server: internal permits only from their listed callers (G4)`.

---

### Task 8: Live check and landing

- [ ] **Step 1:** Load the `dummy-harness` skill and bring up a dummy server
  and runner from this worktree's build.
- [ ] **Step 2:** Run each of these as the help text spells it, and record
  the command and its output:
  - **Operator:** `forward -L` to a task, `forward ls`, `forward kill <id>` → ok.
  - **Confined task** (`--caps file_read --scope self`): `forward kill <the operator's forward id>` → `no_such_forward`.
  - **Exec:** an `exec` on a task; `exec kill <id>` from the operator → the
    exec ends with `killed`.
  - **Exec end with its client:** a second `exec … -- sleep 120`; kill
    `harness-cli` with SIGKILL; `exec ls` no longer lists it (Review Focus 1).
  - **Caps:** `caps set <child> --caps … --cascade` from the operator → the
    child and its descendant change. Then `session rename <child> <name>` → ok.
- [ ] **Step 3:** Bring the dummy harness down.
- [ ] **Step 4:** `make test` → PASS.
- [ ] **Step 5:** Land with `python3 scripts/land.py`. Copy land.py's
  `authorization boundary changed` block verbatim into the report to the
  operator, with the restart hint it prints.

---

## Not in this plan (P2b, and the questions it needs)

P2b covers:
- OpenInteractive's effects: `Tasks.Resume`, `CreateWithinLimits`,
  `Tasks.Assign`, `startSession`, `startRecording` and `openBackground`;
- the schedule effects: `scheduleCreateChecked` / `scheduleEditChecked`,
  `writeBindingMode`, `Store.Update` and `fireScheduleChecked`;
- the internal permits `FromSchedule`, `FromQueuedOpen` and `OnReadopt`, and
  `armRunWatcher` / `disarmRunWatcher`;
- watcher fire (spec §5.5's last row: the permit minted when an await is
  armed, stored in the watcher). Its notify sink belongs to P2b. Its board
  sink fires a `Board.Send`, whose permit (`BoardReach`) comes with P4's
  board wrappers; P2b's plan decides whether that half waits for P4. Spec
  §7 lists it under P2. This paragraph is its owner until the P2b plan
  replaces it (final review, 2026-11-30).

Two more items the P1 final review deferred are not covered by P2a. Their
phase is decided with P2b:
- `action_handler.go` decides an action's holders with `ActionSet` in
  `server`, and spec F8 is related;
- `Router.Serve` accepts any `Identity`; today its only caller is `Handle`,
  and no guard enforces that.

**Closed by P2b** (`2026-11-30-authz-gate-p2b.md`), 2026-11-30: the four items
below are its L3 (raw removes, under the registry lock; B2 is still P4), L2
(connection generations), L1 (the reap is per run) and L4 (a Condition
permit names its kind). Watcher fire went to P4 (P2b B-c), and
`FromQueuedOpen` / `OnReadopt` were not built (P2b B-a).

Found by the review after Task 4 and left open (2026-11-30):
- **Raw registry removes.** `pforwards().remove` is still callable without a
  permit. Today it is called in the registration rollbacks
  (`port_forward.go`) and in teardown. G2 (P3) is the guard for raw registry
  access. `handleForwardSetupResult` accepts a setup result from any runner
  (I9's shape), so a runner can trigger a rollback of another runner's
  pending registration; that is B2 (P4).
- **Reused connection ids.** When a new connection identifies, or a runner
  registers, on an ended connection's cid before that connection's drops
  run, `OnConnGone` / `OnRunnerGone` refuse and the old forwards and execs
  stay (with a `slog.Error`). The old order had the reverse race: the late
  `ForgetIdentity` could wipe the new connection's identity.
- **A resume between a task's end and its reap.** `reapTaskPortForwards`
  now runs only while the task is ended (`OnTaskEnded`). A resume that makes
  it Running again before the `task_ended` closure reaps leaves the previous
  run's forwards up; before P2a they were reaped unconditionally. A fix
  records the run on each forward and mints the permit for (task, run).
- **`Permit[Condition]` does not say which bit admitted it.** An exec_run
  Condition permit on T would satisfy a forward registration on T. This
  follows the spec's single `Condition` marker (§5.4); a marker per bit would
  remove it.

Both questions below are **DECIDED (operator, 2026-11-30): Q1 (a), Q2 add**.
Either way, every request is answered as today. Q2 "add" means the effect
always takes `FromSchedule`, whose permit carries the stored grant that the
effect uses, and `schedule run` additionally requires its `FireCheck`'s
permit. So "a firing acts with the stored grant" is held by the types on
both paths.

- **Q1.** Which permit does an effect take when its guards differ by request?
  `CreateWithinLimits` on a fresh detached open with no recording has no
  lookup-decided guard (spawn is a gate clause, and the spawn limits are
  checked inside the effect). The same effect on an attached open is guarded
  by the control-seat scope, and with `--record on` by the record clause.
  Candidates:
  - (a) Each effect takes exactly the permits of the checks that guard what
    it does. The attach (`startSession` with a client stream) takes
    `Permit[ControlSeatClause]`, the record flag in `RunSpec` takes
    `Permit[RecordOnClause]`, and `CreateWithinLimits` takes none.
  - (b) One `OpenPermit` that the gate assembles from the parts. The gate
    knows which parts the request needs.

  Author's recommendation: (a), because it is the same rule as this plan's
  families.
- **Q2.** `fireScheduleChecked` serves both the timer (no caller) and
  `schedule run` (a caller whose `FireCheck` runs under the firing mutex).
  Does the manual path's `Permit[ScheduleState]` replace the timer's
  `FromSchedule(id)`, or is it added to it? The effect acts with the stored
  grant either way (S-D17a: the firer picks timing only).
