# Authorization gate — Phase 1 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every TaskControl request is authorized by a new package `server/gate`
through a per-kind route table, the server's check helpers exist only inside
that package, and a connection with no recorded identity holds nothing.

**Architecture:** `server/gate` owns identity, principal resolution, the check
helpers now in `server/capabilities.go`, and a `Router` that runs the gate
steps of spec §5.3 before a route's handler. The server keeps one `Facts`
implementation (`gateFacts`) and a route table that replaces the `switch` in
`TaskHandler.Handle`. Phase 1 keeps every lookup-decided check where it is
today, rewritten to call `gate.Principal` / `gate.Call` methods that return
`bool`; typed permits are Phase 2.

**Tech Stack:** Go (module `github.com/on-keyday/agent-harness`), `go/ast` for
the static guards, Python 3 for `scripts/land.py`.

**Spec:** `docs/superpowers/specs/2026-11-29-authz-gate-design.md` (this plan
is its §7 phase P1). Phases P2–P4 get their own plans after this one lands:
their effect signatures take the `Call` / `Principal` types this phase
creates, and writing them now would guess at those types.

## Global Constraints

- `server/gate` imports only the standard library, `authority`,
  `runner/protocol` and `appwire`. It never imports `server` or `agentboard`.
- No `.bgn` change, no wire change, no CLI / TUI / WebUI change.
- Every TaskControl request is answered exactly as at `a2496ff4`, except B5:
  a connection with no recorded identity holds no bit and reaches nothing
  (today it reads as the operator). Production records an identity before
  any request is served, so B5 changes only test wiring.
- Existing tests and pins are not edited to pass. A test may change HOW it
  reaches the code (record an identity for its connection, go through
  `Handle`, obtain a `gate.Principal`). It never changes WHAT it asserts.
  Each commit that edits tests this way gives the count in its message.
- Single Go tests run as
  `env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID -u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE -u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER go test <pkg> -run <name>`
  (written `$GT <pkg> -run <name>` below). A bare `go test` inside a task
  inherits the live `HARNESS_*` identity and fails with "signature does not
  verify". The full suite is `make test`.
- The server package has a known family of flaky session-mux /
  open-interactive tests (about 1 in 6 package runs). If one of those goes red
  alone, rerun it with `-count=3` before investigating. A pass in isolation is
  not evidence in either direction.
- Compile checks: `go build ./...` and `go vet ./server/...`. Never
  `go build ./cmd/<x>`, which writes a binary into the worktree.
- Commit on `harness/70fbad4a6eb6f1e992be8a669f1bcefd`. Stage by explicit path
  only (no `git add -A`, `.`, or a directory). Run `git show --stat` after each
  commit. End each message with
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- The repository is public: no local hostnames, addresses or paths in code,
  comments or commit messages.
- Comments explain a mechanism once, where it lives (in `gate` for the moved
  helpers). Do not restate it at each call site.
- `server/capability_literal_guard_test.go` (G6) fails when an allowlisted
  `file:function:Capability_X` no longer occurs. A task that removes or moves
  such a literal updates that allowlist in the same commit (Tasks 4, 6 and 12
  do).
- Nothing lands before Task 14. The spec, this plan and all P1 commits land
  together.

## Review Focus

1. **A real operator connection still reaches the router as the operator.**
   A `kind=cli` client that completes the PSK handshake must get the
   operator's `ls`, including runner rows. If identity were recorded after the
   first request is dispatched, B5 would refuse the operator.
   Test: Task 4 `TestOperatorHandshakeServesAsOperator`.
2. **An agent hello with no `AgentInfo`, or a zero task id, records nothing.**
   This is reachable only from test wiring (`OnAgentHello == nil`). Today such
   a connection reads as the operator; under B5 it holds nothing.
   Test: Task 4 `TestAgentHelloWithoutTaskRecordsNoIdentity`.
3. **`dataplane` and `unspecified` client kinds still record the operator.**
   This is today's rule, kept for now (spec F11).
   Test: Task 4 `TestNonAgentClientKindsRecordOperator`.
4. **A route's target function reads the wrong body field.** The gate would
   then scope a different task than the handler acts on.
   Test: Task 6 `TestRouteTargetsReadTheNamedTask`, one case per task-bearing
   kind.
5. **A credential connection whose key was replaced holds nothing at every
   kind.** Through the router this means an empty `ls`, a powerless `whoami`,
   and every bit-needing kind refused.
   Test: Task 6 `TestReplacedCredentialKeyHoldsNothingThroughRouter`.

## Decisions this plan makes (author calls, for the reviewer)

The spec leaves names and the `Facts` method set to the builder (§9). These
calls go beyond that:

- **P-a. `Principal` is not a frozen snapshot.** Every method reads `Facts`
  when it is called, as today's helpers re-read `callerCaps` on every call
  (D8). Where today's code takes a snapshot of the caller's bits
  (`oiCreatorCaps` at `task_handler.go:646`, `callerCaps :=` in
  `schedule_handler.go`), the snapshot is an explicit `gate.Held` value. Spec
  §5.2's "resolved once per request" would change the answer when a grant is
  rewritten during a request whose body arrives on a later stream.
- **P-b. Route targets are `gate.TargetSpec` values built by gate
  constructors that take an id function.** `NewRouter` can then check
  statically that every task-bearing route has an `OutOfReach`. Spec §5.3 has
  `Target func(req) Target`. One constructor is added,
  `VisibleExistingTarget`: AwaitProgress checks that the task exists before
  it checks visibility (`await_progress_handler.go:45`), and AwaitIdle does
  not check existence.
- **P-c. `RunnerIdentity` waits for P4.** Nothing in P1 consumes it: a runner
  connection cannot send TaskControl (`psk.go` `AllowsMessage`), and pubsub
  refuses runners by role before visibility is asked.
- **P-d. `gate.Resolve` callers are listed and guarded (G3).** Code paths
  that are not requests still need a principal: pubsub filters, conn events,
  the stale-credential drop. Turning a connection into a principal outside a
  request widens the gate, so the list of callers lives in `server/gate/`.
- **P-e. More clauses are deferred than spec §5.3 names.** RecordKeep's
  clause and RecordSwitch's clause are deferred too. Today both are checked
  after `handleRecord` answers `NotFound` for a server with no record store
  (`record_handlers.go:53`).
- **P-f. `Identity` carries a `protocol.TaskID`, not a hex string**, so the
  task field has its own type.
- **P-g. `agentCallerCaps` is removed.** It has no production caller (only
  tests and a comment). Its two test assertions are rewritten to the same
  claim through `gate.Resolve(...).Held()`.

---

## File Structure

| file | responsibility |
|---|---|
| `authority/need.go`, `authority/need_lookup.go` | `ClauseID` on every `Clause`; `variants` exported as `Variants` |
| `authority/clause_id_test.go` | every clause `RequestNeed` / `SchedulePower` / `ScheduleRunPower` can return carries an ID |
| `server/gate/identity.go` | `Identity`, constructors |
| `server/gate/facts.go` | `Facts`, `Record` |
| `server/gate/principal.go` | `Principal`, `Held`, `Resolve`; bodies ported from `server/capabilities.go` |
| `server/gate/route.go` | `TargetSpec` + constructors, `Route`, `Router`, `NewRouter`, `Serve`, `EncodeDenied` |
| `server/gate/call.go` | `Call` |
| `server/gate/callers.go` | the G3 lists: who may construct an identity, who may call `Resolve` |
| `server/gate/*_test.go` | unit tests against a fake `Facts` |
| `server/gate_facts.go` | `gateFacts`, the one `Facts` implementation; `identityOf`, `recordIdentity`, `gateRouter` |
| `server/routes.go` | `(*TaskHandler).routes()`: the route table |
| `server/task_handler.go` | `Handle` shrinks to decode + `Serve`; switch arms become `handleX(c *call)` |
| `server/capabilities.go` | keeps `requiredCentral`, `capBits`, `childIndexOf`, `walChildIndex`; the check helpers go |
| `server/gate_pins_test.go` | V4: generated refusal pins, written against today's switch first |
| `server/gate_guard_test.go` | G3 and G5 |
| `server/scope_completeness_test.go` | deleted: the route table and G5 replace `kindTargetClass` |
| `server/scope_percap_completeness_test.go` | rewritten to read scope bits from the route table plus `Principal` call sites |
| `server/identity_testing_test.go` | test helpers that record identities |
| `scripts/land.py`, `scripts/test_land.py` | the `server/gate/` notice (spec §5.9) |

---

### Task 1: Clause IDs in `authority`

**Files:**
- Modify: `authority/need.go` (`Clause`, `same`, every `Clause{...}` literal; rename `variants` → `Variants` and its callers in `authority/*.go`)
- Modify: `authority/need_lookup.go` (`SchedulePower`, `ScheduleRunPower`)
- Test: `authority/clause_id_test.go`

**Interfaces:**
- Produces:
  ```go
  type ClauseID uint8
  const (
  	ClauseUnset ClauseID = iota // zero: never returned
  	ClauseCentral               // the kind's CentralCap
  	ClauseAttachMode            // AttachModeCap(mode)
  	ClauseFileDirection         // FileTransferCap(direction)
  	ClauseFileList              // ListFiles: file_read or file_write
  	ClauseForwardOpen           // OpenPortForward: forward_local
  	ClauseForwardRegister       // ForwardCap(direction)
  	ClauseActionRead            // ActionList: action_admin or exec_run
  	ClauseRecordSwitch          // RecordSwitchCap(on)
  	ClauseRestore               // RestoreCap(list_only)
  	ClauseSpawnOrResume         // ResumeCap(resume id, exact)
  	ClauseControlSeat           // an attached open's AttachModeCap(control)
  	ClauseRecordOn              // RecordOnCap asked by an open or a schedule
  	ClauseNotify                // await sink=notify
  	ClauseExecRunKill           // exec_run, answered not_found
  	ClauseRecordKeep            // record_persist or record_delete
  	ClauseScheduleSpawn         // SchedulePower / ScheduleRunPower: spawn
  	ClauseScheduleResume        // SchedulePower: resume
  	ClauseScheduleRunResume     // ScheduleRunPower: resume or resume_exact
  )
  type Clause struct { ID ClauseID; AnyOf protocol.Capability; Report protocol.Capability }
  func Variants(k protocol.TaskControlKind) []*protocol.TaskControlRequest
  ```
- No bit, report or clause order changes. `ID` is the only new information.

- [ ] **Step 1: Write the failing test** `authority/clause_id_test.go`:
  - `TestEveryClauseCarriesAnID`: for `k := 0..lastKind`, for each `r` in
    `Variants(k)`, every `RequestNeed(r).Clauses[i].ID != ClauseUnset`. Also
    `SchedulePower(a, b, c)` for all 8 bool combinations, and
    `ScheduleRunPower(protocol.ScheduleTaskState(v))` for `v := 0..255`.
    Name the kind, variant index and clause index in the failure message.
  - `TestClauseIDsDoNotChangeBits`: for every kind and variant, the
    `(AnyOf, Report)` pairs equal the ones `RequestNeed` returns with IDs
    zeroed. This pins "IDs only".
- [ ] **Step 2: Run it and confirm it fails to compile** (no `ClauseID`, no `Variants`).
  `$GT ./authority/ -run 'TestEveryClauseCarriesAnID|TestClauseIDsDoNotChangeBits'`
- [ ] **Step 3: Implement.** `same(c)` becomes `same(id ClauseID, c protocol.Capability)`. Give every literal in `RequestNeed`, `awaitNeed`, `SchedulePower` and `ScheduleRunPower` the ID its comment above describes. Rename `variants` → `Variants`, and update `Possible`, `MaySatisfy`, `KindNeed` and the authority tests that call it.
- [ ] **Step 4: Run the authority suite.** `$GT ./authority/` → PASS. Then `go build ./...` → OK. The server also reads `Clauses[0].AnyOf/Report` and still compiles.
- [ ] **Step 5: Commit.**
  `git add authority/need.go authority/need_lookup.go authority/clause_id_test.go <each authority test file you edited>`
  Message: `authority: name every clause a request can need (ClauseID)`.

---

### Task 2: `gate` identity, facts, principal

**Files:**
- Create: `server/gate/identity.go`, `server/gate/facts.go`, `server/gate/principal.go`
- Test: `server/gate/principal_test.go` (with `fakeFacts` in `server/gate/fakes_test.go`)

**Interfaces:**
- Consumes: `authority.ActionSet`, `VisibleSet`, `CoversNewChild`, `NewGranter`, `Scope.CondFor`, `(*Condition).Allows`, `ResumeCap`, `AttachModeScopeCap`, `ResizeCap`.
- Produces (exact):
  ```go
  // identity.go
  type Identity struct { kind identityKind; task protocol.TaskID; credKey [32]byte }
  func OperatorIdentity() Identity
  func TaskIdentity(task protocol.TaskID, credKey [32]byte) Identity // zero task → Identity{} (none)
  func (i Identity) Task() protocol.TaskID // the task acted as; zero for operator and none
  func (i Identity) IsOperator() bool

  // facts.go
  type Record struct { Grant authority.Grant; Creator protocol.TaskID }
  type Facts interface {
  	// The record of a task a connection acts as, when it holds anything now:
  	// false when the record is gone, or the task is a credential that is not
  	// live or whose stored key is not credKey (today's principalRecord).
  	LiveRecord(task protocol.TaskID, credKey [32]byte) (Record, bool)
  	Children() map[string][]string // creator hex → child hexes (childIndex)
  	TaskExists(taskHex string) bool
  }

  // principal.go
  type Principal struct { f Facts; id Identity }
  func Resolve(f Facts, id Identity) Principal
  type Held struct { caps protocol.Capability }
  func (h Held) Has(want protocol.Capability) bool    // every bit
  func (h Held) HasAny(want protocol.Capability) bool // at least one bit
  func (h Held) Caps() protocol.Capability            // input to grant computation and whoami's display only

  func (p Principal) IsOperator() bool
  func (p Principal) Actor() protocol.TaskID // == identity's Task(): attribution, never a check
  func (p Principal) Holds() bool            // operator: true; task: LiveRecord ok; none: false
  func (p Principal) Held() Held             // operator: Capability_All; task: record's caps or none; none: none
  func (p Principal) Has(want protocol.Capability) bool
  func (p Principal) HasAny(want protocol.Capability) bool
  func (p Principal) InScope(want protocol.Capability, targetHex string) bool
  func (p Principal) Authorize(want protocol.Capability, targetHex string) bool
  func (p Principal) AuthorizeObject(want protocol.Capability, targetHex string, obj authority.Object) bool
  func (p Principal) InScopeIgnoringCondition(want protocol.Capability, targetHex string) bool
  func (p Principal) ActionSet(want protocol.Capability) (all bool, allowed map[string]bool)
  func (p Principal) ActionSetWith(want protocol.Capability, children map[string][]string) (all bool, allowed map[string]bool)
  func (p Principal) ConditionedActionSet(want protocol.Capability, children map[string][]string) (all bool, allowed map[string]bool, cond *authority.Condition)
  func (p Principal) Visible(taskHex string) bool
  func (p Principal) VisibleSet() (all bool, allowed map[string]bool)
  func (p Principal) ListVisible() (all bool, allowed map[string]bool, parentHex string)
  func (p Principal) Granter(held Held) *authority.Granter // nil for the operator
  func (p Principal) ResumeTargetAllowed(exact bool, targetHex string) bool
  func (p Principal) ControlSeatAllowed(resumeHex string) bool
  func (p Principal) ResizeAllowed(targetHex string) bool
  ```
- Each method body is the one in `server/capabilities.go` with the same name
  (`scopeSet` → `ActionSet`, `scopeSetWith` → `ActionSetWith`,
  `conditionedScopeSet` → `ConditionedActionSet`, `visibleToCaller` →
  `VisibleSet`, `listVisibleToCaller` → `ListVisible`, `granter` →
  `Granter`). "Zero principal" in those bodies becomes `IsOperator()`.
  "`principalRecord` not ok" becomes `LiveRecord` not ok. `identityNone`
  takes the not-ok branch everywhere. In `Granter`, none builds a `Granter`
  over an empty hex that holds and delegates nothing, which is the same as a
  task whose record is gone. Move the doc comments with the code. Port each
  comment once; do not restate it in the server.

- [ ] **Step 1: Write the failing tests** in `server/gate/principal_test.go`.
  `fakeFacts` holds `map[protocol.TaskID]fakeRec{rec Record; credKey [32]byte; live bool}`
  and a children map. Port the cases of these `server/capabilities_test.go`
  tests onto `Resolve(fakeFacts, …)`:
  - `TestScopeSetHonoursBaseAndIDs`
  - the conditioned-bit cases: a conditioned bit's `ActionSet` is empty;
    `AuthorizeObject` admits an in-condition object and refuses one outside
    it; `InScopeIgnoringCondition` is true for both
  - the visibility-rank cases: `Visible` includes self under `ExcludeSelf`
  - `ListVisible`'s parent hop: one hop; `""` for the operator, for a global
    visibility rank, for a zero creator, and for a creator already in the set

  Add these new cases, each asserting the exact value:
  - `OperatorIdentity()`: `Held().Caps() == Capability_All`, `ActionSet(x)`
    is `all == true`, `Granter(...) == nil`.
  - `Identity{}`: `IsOperator() == false`, `Holds() == false`,
    `Held().Caps() == Capability_None`, `Visible(any) == false`,
    `ActionSet(x)` is `(false, empty)`.
  - `TaskIdentity(id, k)` where Facts says not live: same answers as
    `Identity{}`, except `Actor() == id`.
  - `TaskIdentity(protocol.TaskID{}, k) == Identity{}`.
  - `ResumeTargetAllowed`: true when one held resume bit's own scope covers
    the target, false when only an unheld bit's scope does.
  - `ControlSeatAllowed("")` for a task: `CoversNewChild(scope, exec_control)`.
  - `ResizeAllowed`: the bit and its own scope.
- [ ] **Step 2: Confirm it fails to compile.** `$GT ./server/gate/` → FAIL.
- [ ] **Step 3: Implement** `identity.go`, `facts.go`, `principal.go` as specified.
- [ ] **Step 4: Run.** `$GT ./server/gate/` → PASS. Also `go vet ./server/gate/`, and check that `go list -deps ./server/gate | grep -c agent-harness/server$` prints `0`.
- [ ] **Step 5: Commit.** `git add server/gate/identity.go server/gate/facts.go server/gate/principal.go server/gate/principal_test.go server/gate/fakes_test.go`
  Message: `gate: identity with a powerless zero value, and the principal checks`.

---

### Task 3: `gate` router and call

**Files:**
- Create: `server/gate/route.go`, `server/gate/call.go`
- Test: `server/gate/route_test.go`

**Interfaces:**
- Consumes: Task 1 `ClauseID`, `Variants`, `RequestNeed`, `ScopeBit`, `CentralCap`; Task 2 `Principal`, `Facts`, `Identity`.
- Produces (exact):
  ```go
  type Conn interface{ SendMessage(b []byte) (int, uint64, error) } // server.ConnHandle satisfies it

  type TargetSpec struct{ /* kind, id func */ }
  type TaskOf = func(*protocol.TaskControlRequest) (protocol.TaskID, bool) // false: the body is absent
  func TaskTarget(id TaskOf) TargetSpec            // clauses, then the target in the scope bit's action set
  func ConditionedTarget(id TaskOf) TargetSpec     // as TaskTarget with the bit's grant condition left out
  func VisibleTarget(id TaskOf) TargetSpec         // target visible, then clauses
  func VisibleExistingTarget(id TaskOf) TargetSpec // target exists AND visible, then clauses
  func Lookup() TargetSpec; func Topic() TargetSpec; func Own() TargetSpec
  func Listing() TargetSpec; func Infra() TargetSpec // the gate checks clauses only
  func (s TargetSpec) TaskOf(req *protocol.TaskControlRequest) (protocol.TaskID, bool) // for tests

  type Route[C Conn] struct {
  	Target     TargetSpec
  	OutOfReach func(*protocol.TaskControlRequest) protocol.TaskControlResponse // RequestId is set by the gate
  	Deferred   []authority.ClauseID
  	Handle     func(*Call[C])
  }
  type Router[C Conn] struct{ /* facts, routes, discard */ }
  func NewRouter[C Conn](f Facts, routes map[protocol.TaskControlKind]Route[C],
  	discard func(C, *protocol.TaskControlRequest)) *Router[C]
  func (r *Router[C]) Serve(conn C, id Identity, req *protocol.TaskControlRequest)
  func (r *Router[C]) Kinds() []protocol.TaskControlKind
  func EncodeDenied(kind protocol.TaskControlKind, requestID uint32, report protocol.Capability) []byte

  type Call[C Conn] struct{ Principal; /* conn, req, target */ }
  func (c *Call[C]) Conn() C
  func (c *Call[C]) Req() *protocol.TaskControlRequest
  func (c *Call[C]) Target() string // hex of the admitted task; panics unless the route's target is task-bearing
  ```
- `Serve` runs these steps in order. Each step that refuses calls `discard(conn, req)` and sends exactly one response.
  1. No route: `slog.Error("TaskHandler: unhandled kind", "kind", kind)`, no response.
  2. Task-bearing target with `id(req)` false: `slog.Error("TaskHandler: variant is nil", "kind", kind)`, no response. This is today's nil-variant branch. After a successful `DecodeExact` it cannot happen, because the generated accessor returns the arm the decoder stored for that kind.
  3. `VisibleTarget`: `!p.Visible(t)` → OutOfReach. `VisibleExistingTarget`: `!f.TaskExists(t) || !p.Visible(t)` → OutOfReach.
  4. For each `RequestNeed(req).Clauses` entry whose `ID` is not in `Deferred`, in order: if `!p.HasAny(cl.AnyOf)`, answer OutOfReach when `cl.Report == 0`, otherwise log `slog.Warn("capability denied", "kind", kind, "required_cap", cl.Report)` and send `EncodeDenied(kind, reqID, cl.Report)`.
  5. `TaskTarget` / `ConditionedTarget`: `bit` is `authority.ScopeBit(req, p.Held().Caps())`, else `authority.CentralCap(kind)`. Neither: `slog.Error` and OutOfReach (fail closed). Then `p.InScope(bit, t)` (or `p.InScopeIgnoringCondition(bit, t)` for conditioned); false → OutOfReach.
  6. `route.Handle(&Call{...})`.
- `NewRouter` panics with the kind's name when any of these holds:
  - `Handle == nil`, or `Target` is the zero `TargetSpec`;
  - the target is task-bearing and `OutOfReach == nil`;
  - some `Variants(kind)` request has a non-deferred clause with `Report == 0` and `OutOfReach == nil`;
  - a `Deferred` id appears in no `Variants(kind)` clause;
  - the kind's class is `NeedRetired`.
- `EncodeDenied`'s bytes equal today's `denyTaskControl` output: `[AppKind_TaskControl] + TaskControlResponse{Kind: PermissionDenied, RequestId, PermissionDeniedResponse{RequestedKind, RequiredCap}}`.

- [ ] **Step 1: Write the failing tests** in `server/gate/route_test.go`. Use `fakeFacts` and a `recConn` that records every `SendMessage` and every `discard` call.
  - `TestUnroutedKindIsDroppedSilently`: 0 messages, 0 discards.
  - `TestMissingCentralBitIsDeniedWithItsReport`: Cancel, principal without
    cancel → `PermissionDenied{RequestedKind: Cancel, RequiredCap: Cancel}`,
    1 discard, `Handle` not called.
  - `TestReportZeroClauseAnswersOutOfReach`: ExecRunKill without exec_run →
    the route's OutOfReach, with `RequestId` copied.
  - `TestDeferredClauseIsLeftToTheHandler`: OpenInteractive (attached,
    record on), principal holding spawn only, routes deferring
    `ClauseControlSeat` and `ClauseRecordOn` → `Handle` is called.
  - `TestVisibilityPrecedesClauses`: AwaitIdle sink=notify on an invisible
    target, principal without notify → OutOfReach, not PermissionDenied.
  - `TestVisibleExistingTargetRefusesAMissingTask`: a visible id that
    `TaskExists` denies → OutOfReach.
  - `TestClausesPrecedeTaskScope`: Cancel, principal without cancel, target
    out of scope → PermissionDenied. With cancel held and the target out of
    scope → OutOfReach.
  - `TestConditionedBitPassesOnlyConditionedTarget`: forward_local with a
    PortRange override and the target in scope. `TaskTarget` →
    OutOfReach; `ConditionedTarget` → `Handle` called.
  - `TestListFilesScopesThroughTheHeldBit`: holds only file_write, whose
    override is `ScopeBase_None` → OutOfReach.
  - `TestNewRouterRefusesIncompleteRoutes`: one case per panic condition
    above. Assert each `recover()` message contains the kind's name.
  - `TestEncodeDeniedMatchesTodaysBytes`: compare against a hand-built
    `TaskControlResponse` using the same `MustAppend` prefix.
- [ ] **Step 2: Confirm it fails to compile.** `$GT ./server/gate/ -run 'Route|Router|Denied|Clause|Visib|Conditioned|ListFiles'` → FAIL.
- [ ] **Step 3: Implement** `route.go` and `call.go`.
- [ ] **Step 4: Run.** `$GT ./server/gate/` → PASS.
- [ ] **Step 5: Commit.** `git add server/gate/route.go server/gate/call.go server/gate/route_test.go`
  Message: `gate: a router that checks clauses and target scope before the handler`.

---

### Task 4: Server records gate identities (B5)

**Files:**
- Create: `server/gate_facts.go`, `server/identity_testing_test.go`, `server/identity_record_test.go`
- Modify: `server/task_handler.go` (fields `principals` and `credentialKeys` → `identities`; `lookupPrincipal`, `lookupCredentialKey`, `RecordClientIdentity`, `RecordCredentialIdentity`)
- Modify: `server/capabilities.go` (each check helper's body becomes a one-line delegation; signatures unchanged)
- Modify: every `server/*_test.go` that writes `h.principals` or `h.credentialKeys` (`grep -rln 'principals\[\|credentialKeys\[' server/*_test.go`; `capabilities_test.go:bindPrincipal` and `request_need_pin_test.go:pinCaller` first)
- Modify: `server/capability_literal_guard_test.go`: drop the `capabilities.go:callerCaps:*` and `capabilities.go:agentCallerCaps:*` entries, whose literals move into `gate`

**Interfaces:**
- Consumes: Task 2 (`gate.Identity`, `gate.Resolve`, `gate.Facts`, `gate.Record`).
- Produces:
  ```go
  type gateFacts struct{ h *TaskHandler } // implements gate.Facts; LiveRecord holds principalRecord's body
  func (h *TaskHandler) identityOf(cid objproto.ConnectionID) gate.Identity // under clientKindsMu; missing → gate.Identity{}
  func (h *TaskHandler) recordIdentity(cid objproto.ConnectionID, id gate.Identity) // called ONLY by RecordClientIdentity / RecordCredentialIdentity
  func (h *TaskHandler) principalOf(cid objproto.ConnectionID) gate.Principal // TRANSITIONAL: deleted in Task 12
  // test helpers (identity_testing_test.go):
  func recordOperator(h *TaskHandler, cid objproto.ConnectionID)
  func recordTask(t *testing.T, h *TaskHandler, cid objproto.ConnectionID, taskHex string)
  func principal(t *testing.T, h *TaskHandler, cid objproto.ConnectionID) gate.Principal // gate.Resolve(gateFacts{h}, h.identityOf(cid))
  ```
  From here on, tests obtain a principal through `principal(t, h, cid)` and
  never through `principalOf`, so deleting `principalOf` in Task 12 touches
  production code only.
- Recording rule. Only the `nil`/zero agent case changes:
  - `RecordClientIdentity` on `Ok`, kind `Agent` with `AgentInfo` present and a non-zero `TaskId`: record `TaskIdentity(info.TaskId, [32]byte{})`.
  - kind `Agent` otherwise: record nothing.
  - every other kind: record `OperatorIdentity()`.
  - `RecordCredentialIdentity`: `TaskIdentity(tid, pub)`.
  - `clientKinds` is unchanged.
- `lookupPrincipal(cid)` becomes `h.identityOf(cid).Task()`. `principalRecord` callers that use only its `bool` (`lifecycle.go:36`, `progress.go:66`, `agent_taskcontrol.go:51`, `server.go:1398`) call `h.principalOf(cid).Holds()`. `principalRecord`, `lookupCredentialKey` and `agentCallerCaps` (P-g) are deleted.

- [ ] **Step 1: Write the failing tests** in `server/identity_record_test.go`:
  - `TestOperatorHandshakeServesAsOperator`. Wire `pskGate` + `Dispatcher` the way `psk_test.go:406-430` wires them. A `kind=cli` hello carries a valid operator binder. Then a `List` TaskControl on the same connection. Assert the response carries the registered runner row (`ls`'s operator view, `task_handler.go:2437-2455`).
  - `TestAgentHelloWithoutTaskRecordsNoIdentity`. `RecordClientIdentity` with kind `Agent`, then once with `AgentInfo` absent and once with a zero `TaskId`. Assert `h.identityOf(cid) == gate.Identity{}` and that a `Cancel` of any task answers `PermissionDenied{Cancel}`.
  - `TestNonAgentClientKindsRecordOperator`. For `Cli`, `Tui`, `Webui`, `Dataplane` and `Unspecified`: `identityOf(cid).IsOperator()`.
  - `TestUnrecordedConnectionHoldsNothing` (B5). A `Whoami` on a connection with no recorded identity answers `Capabilities == Capability_None`. A `Cancel` answers `PermissionDenied{Cancel}`.
- [ ] **Step 2: Confirm they fail.** `$GT ./server/ -run 'TestOperatorHandshakeServesAsOperator|TestAgentHelloWithoutTaskRecordsNoIdentity|TestNonAgentClientKindsRecordOperator|TestUnrecordedConnectionHoldsNothing'`. Expected: the last two fail (unspecified reads as operator today) or the file fails to compile.
- [ ] **Step 3: Implement** `gate_facts.go`, the identity map, and the recording rule. Turn every helper in `capabilities.go` into a delegation, for example `func (h *TaskHandler) inScope(cid objproto.ConnectionID, want protocol.Capability, t string) bool { return h.principalOf(cid).InScope(want, t) }`. Delete `principalRecord`, `lookupCredentialKey` and `agentCallerCaps`.
- [ ] **Step 4: Rewire the tests.** Run `make test`. Every red test whose cause is "an unrecorded connection no longer reads as the operator" gets `recordOperator(h, <its cid>)`. For a zero cid that is `recordOperator(h, objproto.ConnectionID{})`. Every write to `h.principals[...]` becomes `recordTask`, and `credentialKeys` writes become a `recordIdentity(cid, gate.TaskIdentity(tid, pub))` in the helper. No assertion changes. If a red test needs an assertion change, stop and report it: that is an answer change outside B5.
- [ ] **Step 5: Run** `make test` → PASS (apart from the known flaky family, rerun with `-count=3`).
- [ ] **Step 6: Commit** each edited file by name. The message is `server: connections carry a gate identity; none holds nothing (B5)`, and the body gives the count of tests rewired and confirms that no assertion changed.

---

### Task 5: V4 — generated refusal pins against today's dispatch

The route table must not change any answer. These pins are written and green
against the current `switch` (Task 4's tree) BEFORE any route exists.
Approach 3 of the spec serves as the oracle.

**Files:**
- Test: `server/gate_pins_test.go`

**Interfaces:**
- Consumes: `authority.Variants`, `authority.RequestNeed`, Task 4's `recordTask` / `recordOperator`.
- Produces: `outOfReachWant map[protocol.TaskControlKind]func(protocol.TaskControlResponse) bool`, the test's own oracle. It is written from today's handler code, not from `routes.go`.

- [ ] **Step 1: Write** `TestEveryNonDeferredClauseRefusesAsToday`. For every kind of class `NeedBits` and every `Variants(kind)` request (with its task field pointed at the caller's own task, so visibility passes), and for every clause that is not in the P1 deferred set:
  - Deferred set: OpenInteractive `ClauseControlSeat` and `ClauseRecordOn`; ScheduleCreate `ClauseScheduleSpawn`, `ClauseScheduleResume` and `ClauseRecordOn`; ScheduleEdit `ClauseRecordOn`; RecordKeep `ClauseRecordKeep`; RecordSwitch `ClauseRecordSwitch`.
  - Caller: a task principal holding `Capability_All &^ clause.AnyOf` with global scope.
  - Expect `PermissionDenied{RequestedKind: kind, RequiredCap: clause.Report}`, or for `Report == 0` the kind's out-of-reach answer from `outOfReachWant`.
  - Collect the response with `lastTaskControlResponse`. For OpenExecRun, which answers from a goroutine, poll up to 2 s.
- [ ] **Step 2: Write** `TestTaskBearingKindsAnswerOutOfReachAsToday`. For each kind in the TaskTarget / ConditionedTarget / Visible* rows of Task 6's table:
  - Caller: a task principal holding every bit with `ScopeBase_None`.
  - Target: another live task, with the body built so the task field names it.
  - Assert `outOfReachWant[kind](resp)`. For the Visible* kinds, the target is outside the visibility set too.
- [ ] **Step 3: Run against the switch.** `$GT ./server/ -run 'TestEveryNonDeferredClauseRefusesAsToday|TestTaskBearingKindsAnswerOutOfReachAsToday'` → PASS. If a case fails, the oracle or the deferred set is wrong about today's code. Fix the test by reading the handler, and record the corrected fact in the commit message. Never change the server in this task.
- [ ] **Step 4: Commit.** `git add server/gate_pins_test.go`, with the message `server: pin every gate-level refusal before the route table`.

---

### Task 6: Route table replaces the dispatch switch

**Files:**
- Create: `server/routes.go`
- Modify: `server/gate_facts.go` (`gateRouter`), `server/task_handler.go` (`Handle`; each switch arm moves into a `handleX(c *call)` method beside it, except the Whoami arm, which moves to a new `server/whoami.go:handleWhoami(c *call)`)
- Modify: `server/capability_literal_guard_test.go`: the two `task_handler.go:Handle:*` whoami entries become `whoami.go:handleWhoami:*`; the two `handleAwaitIdle` / `handleAwaitProgress` `Capability_None` entries go, because the gate now asks visibility
- Modify: the handlers of the task-bearing kinds, which drop their now-duplicate scope check: `progress.go:handleProgressClear`, `session_mode.go:handleSessionMode`, `transcript.go:handleTranscript`, `record_handlers.go` (RecordGet / RecordDelete `gate(central, …)` → the bit is already checked, so only the body stays), `await_idle_handler.go`, `await_progress_handler.go` (visibility, existence, notify clause).
- Test: `server/routes_test.go`

**Interfaces:**
- Consumes: Task 3 (`gate.NewRouter`, `gate.Route`, `gate.Call`, the target constructors), Task 4 (`identityOf`, `gateFacts`).
- Produces:
  ```go
  type call = gate.Call[ConnHandle]
  func (h *TaskHandler) routes() map[protocol.TaskControlKind]gate.Route[ConnHandle]
  func (h *TaskHandler) gateRouter() *gate.Router[ConnHandle] // sync.Once; discard = discardPayloadStreams
  ```
  `Handle(conn, payload)`: decode exactly as today (log the header on failure), then `h.gateRouter().Serve(conn, h.identityOf(conn.ConnectionID()), &req)`. The `CentralCap` block and the `switch` are gone.

Route table. "self" is the body's `TaskId`. OutOfReach is the kind's own status. Every row not listed as task-bearing keeps its handler's checks, which still call the Task 4 delegations until Tasks 7–11.

| kinds | Target | OutOfReach | Deferred |
|---|---|---|---|
| Cancel | `TaskTarget` | `Cancel{NoSuchTask}` | — |
| OpenFileTransfer, ListFiles, GitQuery | `TaskTarget` | `…{NoSuchTask}` | — |
| AttachSession | `TaskTarget` | `Attach{NotFound}` | — |
| ProgressClear | `TaskTarget` | `ProgressClear{NotFound}` | — |
| SessionMode | `TaskTarget` | `SessionMode{NotFound}` | — |
| TranscriptList, TranscriptGet | `TaskTarget` | `Transcript{NoSuchTask}` | — |
| RecordGet, RecordDelete | `TaskTarget` (`Ref.TaskId`) | `Record…{NotFound}` | — |
| OpenExecRun | `ConditionedTarget` | `OpenExecRun{NotFound}` | — |
| OpenPortForward, RegisterPortForward | `ConditionedTarget` | `…{NoSuchTask}` | — |
| AwaitIdle | `VisibleTarget` | `AwaitIdle{NotFound}` | — |
| AwaitProgress | `VisibleExistingTarget` | `AwaitProgress{NotFound}` | — |
| OpenInteractive | `Lookup` | — | `ClauseControlSeat`, `ClauseRecordOn` |
| ExecRunKill | `Lookup` | `ExecRunKill{NotFound}` | — |
| RecordKeep | `Lookup` | — | `ClauseRecordKeep` |
| RecordSwitch | `Lookup` | — | `ClauseRecordSwitch` |
| ScheduleCreate | `Lookup` | — | `ClauseScheduleSpawn`, `ClauseScheduleResume`, `ClauseRecordOn` |
| ScheduleEdit | `Lookup` | — | `ClauseRecordOn` |
| KillPortForward, OpenForwardTap, OpenExecTap, AwaitKill, BoardContactsClear, BoardMembership, CredentialRekey, ScheduleDelete, ScheduleRun, RestoreTasks, SetCaps, SetParent, TaskRename | `Lookup` | — | — |
| List, ListConns, ListPortForwards, ExecRunList, AwaitList, TrsfState, PruneTasks, RecordList, ScheduleList, ScheduleShow, ActionList, RunnerKeys | `Listing` | — | — |
| Whoami, ProgressSet, LifecycleSet, ClientHello, Notify | `Own` | — | — |
| every `Board*` and `Agent*` kind | `Topic` | — | — |
| RunnerEnroll, RunnerUnenroll, RunnerKick, RunnerDialAdd, RunnerDialList, RunnerDialRemove, DialRunner, HostLog, ActionPut, ActionRemove, CredentialIssue | `Infra` | — | — |

Notes on the rows:
- The task-bearing handlers read the target with `c.Target()`.
- OpenExecRun keeps its goroutine for the body. `execGate` still runs `authorizeObject` / `inScope` (C7).
- OpenPortForward and RegisterPortForward keep `authorizeObject` → `OutsideCondition` in the handler.
- AttachSession's handler keeps nothing of the old gate.
- AwaitIdle and AwaitProgress keep the board-sink `Publishable` check (the Later requirement).

- [ ] **Step 1: Write the failing tests** in `server/routes_test.go`:
  - `TestRouteTargetsReadTheNamedTask` (Review Focus 4). For each task-bearing kind, build a request whose task field is `X`, and assert `h.routes()[kind].Target.TaskOf(req) == (X, true)`. Write one hand-built request per kind; RecordGet and RecordDelete use `Ref.TaskId`.
  - `TestReplacedCredentialKeyHoldsNothingThroughRouter` (Review Focus 5). Issue a credential and connect with key k1, then re-key to k2 and use the k1 connection. `List` returns no rows; `Whoami` returns `Capability_None`; `Cancel` of a task in its former scope returns `PermissionDenied{Cancel}`.
  - `TestEveryRequestKindHasARoute` (G5). For `k := 0..TaskControlKind_HostLog`, every kind whose `RequestNeed` class is not `NeedRetired`, and which is not `PermissionDenied`, is in `h.gateRouter().Kinds()`. `TestHostLogIsStillTheLastKind` moves here from `scope_completeness_test.go`.
- [ ] **Step 2: Confirm they fail to compile.** `$GT ./server/ -run 'TestRouteTargetsReadTheNamedTask|TestEveryRequestKindHasARoute'`.
- [ ] **Step 3: Implement** `routes.go` and `gateRouter`. Move each switch arm into `handleX(c *call)` (or call the existing handler) unchanged, apart from the target scope check the gate now runs. Delete `server/scope_completeness_test.go`; its two tests are replaced by the G5 test and the moved sentinel.
- [ ] **Step 4: Run** Task 5's pins, the new tests, then `make test` → PASS. Run `$GT ./server/ -run 'TestPin|TestEveryNonDeferredClause|TestTaskBearingKinds' -count=1` first.
- [ ] **Step 5: Commit** each file by name. Message: `server: TaskControl dispatch goes through the gate's route table`.

---

### Tasks 7–11: Move every remaining check onto the principal

Each of these tasks is a refactor inside one family of handlers. Within its
files, every call to a Task 4 delegation (`callerCaps`, `hasCap`,
`hasAnyCap`, `inScope`, `authorize`, `authorizeObject`, `scopeSet*`,
`conditionedScopeSet`, `inScopeIgnoringCondition`, `visibleToCaller`,
`listVisibleToCaller`, `granter`, `resumeTargetAllowed`,
`controlSeatAllowed`, `resizeAllowed`, `principalOf`) is replaced by the
matching `Principal` / `Call` / `Held` method.

The rules:
- A function reached from a route takes `c *call`, or `p gate.Principal` when
  a test calls it directly, and never a bare `cid` for checking. A `cid`
  parameter used only as data, such as bookkeeping or `clientKinds`, stays.
- A snapshot `callerCaps := h.callerCaps(cid)` becomes `held := c.Held()`.
  `hasCap(held, X)` becomes `held.Has(X)`.
- Every "zero principal = operator" test (spec §10.3) becomes
  `p.IsOperator()`, and `!= zero` becomes `!p.IsOperator()`.
- Attribution reads (`Actor`, `retracted_by`, `requester`, `CreatorTaskID`)
  use `c.Actor()`.
- Tests that call a changed function directly get `p := principal(t, h, cid)`,
  plus `recordOperator` for an operator cid, and pass it in. A test that
  passed hand-picked caps for a principal that does not hold them is rewired
  to record a task principal holding exactly those caps. Its assertion stays.

Every task has the same verification steps:
- [ ] **Step 1:** Migrate the listed files. Then `grep -nE '\bh\.(callerCaps|inScope|authorize|authorizeObject|scopeSet|scopeSetWith|conditionedScopeSet|inScopeIgnoringCondition|visibleToCaller|listVisibleToCaller|granter|resumeTargetAllowed|controlSeatAllowed|resizeAllowed|principalOf)\(|\bhas(Any)?Cap\(' <files>` prints nothing.
- [ ] **Step 2:** `go build ./... && go vet ./server/...` → OK.
- [ ] **Step 3:** Run `$GT ./server/ -run 'TestPin|TestEveryNonDeferredClause|TestTaskBearingKinds'`, then `make test` → PASS.
- [ ] **Step 4:** Commit by explicit paths. The message gives the family and the count of tests rewired.

| task | family | files |
|---|---|---|
| 7 | opens, grants, identity kinds | `task_handler.go` (OpenInteractive arm, `handleOpenInteractive`/`With` → `(p gate.Principal, held gate.Held, tuiConn, req, origin, prompt[, conds])`, which drops `cid`, `creator` and `creatorCaps`; `grantFor` callers), `background_open.go`, `record_wiring.go` (`recordForOpen(req, held gate.Held)`), `spawn_limit.go`, `set_caps_handler.go` (`regrantReaches(p, target)`), `task_rename.go`, `set_parent_handler.go`, `credential_handler.go` (`rekeyReaches(p, id)`) |
| 8 | forwards, execs, taps, awaits, progress | `task_handler.go` (KillPortForward arm), `port_forward_list.go`, `exec_run.go` (`execGate(p, …)`, `handleExecRunKill(p, …)`), `forward_tap_handler.go`, `exec_tap_handler.go`, `idle_watchers.go` (`idleWatcherVisibleTo(p, w)`), `await_idle_handler.go`, `await_progress_handler.go`, `progress.go`, `lifecycle.go`, `session_mode.go` |
| 9 | records, transcripts, schedules, actions, restore, prune | `record_handlers.go`, `transcript.go`, `schedule_handler.go` (incl. `scheduleRunReach`, `storedGrant` callers), `action_handler.go`, `restore_handler.go` (`restoreScope(c)` → `c.ActionSetWith(bit, walChildIndex(…))`), `task_handler.go` (prune arm) |
| 10 | board, agent face, listings, whoami | `board_handler.go`, `board_archive_handler.go`, `agent_taskcontrol.go`, `trsf_state.go`, `runner_keys_handler.go`, `whoami.go`, `task_handler.go` (`handleList`, `listOneRow`, `handleListConns`) |
| 11 | non-request paths | `pubsub_authz.go:seesEverything`, `server.go` (conns.status filter, `dropStaleCredentialConns`, task-status publish filters), `task_event_audience.go:taskEventAudience`: each calls `gate.Resolve(gateFacts{h}, h.identityOf(cid))` directly, with no wrapper, and its enclosing function joins `gate.ResolveCallers` in Task 12. `server.go:dropConnsOf` and `connInfoFor` read only the connection's task for attribution: `h.identityOf(cid).Task()`, no `Resolve` |

---

### Task 12: Remove the delegations; guards G1, G3, G5, G6, per-cap scope

**Files:**
- Modify: `server/capabilities.go` (delete every delegation and `principalOf`; keep `requiredCentral`, `anyResume`, `capBits`, `resumeRequestBits` if still used, `childIndex`, `childIndexOf`, `walChildIndex`)
- Create: `server/gate/callers.go`, `server/gate_guard_test.go`
- Modify: `server/capability_literal_guard_test.go` (the remaining `capabilities.go:*` entries for deleted functions), `server/scope_percap_completeness_test.go`
- Modify: every `server/*_test.go` still calling a deleted helper (`capabilities_test.go` first)

**Interfaces:**
- Produces:
  ```go
  // server/gate/callers.go — "file.go:Func" of server/ non-test sources
  var IdentityCallers = []string{"task_handler.go:RecordClientIdentity", "task_handler.go:RecordCredentialIdentity"}
  var ResolveCallers  = []string{ /* exactly the Task 11 functions, plus gate_facts.go:gateRouter if it resolves */ }
  ```

- [ ] **Step 1: Write the failing guard tests** in `server/gate_guard_test.go`. Parse `server/*.go` minus `_test.go` with `go/parser`. For every call to `gate.OperatorIdentity`, `gate.TaskIdentity` or `gate.Resolve`, find the enclosing top-level `FuncDecl` and write it as `file.go:Name`.
  - `TestIdentityConstructorsOnlyInHandshake`: every constructor site is in `gate.IdentityCallers`, and every list entry has at least one site.
  - `TestResolveOnlyFromListedPaths`: the same against `gate.ResolveCallers`.

  Rewrite `scope_percap_completeness_test.go`. A bit counts as resolved if either of these holds:
  - some task-bearing route's scope bit equals it, computed from `authority.ScopeBit(r, held)` / `CentralCap` over `Variants(kind)`, for `held` = `Capability_All` and each single bit;
  - a server source line calling `.InScope(`, `.ActionSet(`, `.ActionSetWith(`, `.Authorize(`, `.AuthorizeObject(`, `.InScopeIgnoringCondition(`, `.ResumeTargetAllowed(`, `.ResizeAllowed(` or `authority.ActionSet(` mentions the class's `via`.

  Update each `via` to the expression that now carries the bit. Keep `capNoTargetResolution` as it is.
- [ ] **Step 2: Run them** before deleting anything. `$GT ./server/ -run 'TestIdentityConstructorsOnlyInHandshake|TestResolveOnlyFromListedPaths|TestCapabilityTargetClassesMatchTheSource|TestEveryCapabilityDeclaresHowItsTargetIsResolved'`. Expected: the Resolve test fails on `capabilities.go:principalOf`.
- [ ] **Step 3:** Delete the delegations and `principalOf`. Rewire the remaining tests that call a deleted helper directly onto `principal(t, h, cid)` (Task 4); their assertions stay. Update the G6 allowlist.
- [ ] **Step 4:** Run `make test` → PASS.
- [ ] **Step 5: Negative controls** (V2). Run each once, revert it, and record the output in the commit message:
  - G1: a scratch line `h.inScope(cid, 0, "")` in `task_handler.go` fails to compile (`h.inScope undefined`).
  - G3: `_ = gate.OperatorIdentity()` in `whoami.go:handleWhoami` turns `TestIdentityConstructorsOnlyInHandshake` red.
  - G3 Resolve: a `gate.Resolve(...)` in `board_handler.go` turns `TestResolveOnlyFromListedPaths` red.
  - G5: removing the `Cancel` route turns `TestEveryRequestKindHasARoute` red.
  - G6: unchanged test, still green.
- [ ] **Step 6:** Commit by paths. Message: `server: authorization helpers exist only in gate; guards G3/G5`, with the negative-control results in the body.

---

### Task 13: `land.py` shows a `server/gate/` change

**Files:**
- Modify: `scripts/land.py` (`land()`, a new `gate_notice(root, base, head) -> list[str]`)
- Test: `scripts/test_land.py`

**Interfaces:**
- Produces `gate_notice(root: Path, base: str, head: str) -> list[str]`, which returns `[]` when `git diff --name-only base..head -- server/gate/` is empty. Otherwise it returns these lines, printed by `land()` after the restart hints:
  ```
  land: authorization boundary changed (server/gate/) -- copy this block verbatim into your reply to the operator:
    <each line of `git diff --stat base..head -- server/gate/`>
    <subject of each commit in `git log --format=%s base..head -- server/gate/`>
  ```
  When `base == head`, it returns `[]`.

- [ ] **Step 1: Write the failing tests** in `scripts/test_land.py`, using the existing temp-repo fixture:
  - `test_a_gate_change_prints_the_notice`: a commit touching `server/gate/x.go` → the first line matches exactly, the `--stat` line names `server/gate/x.go`, and the commit subject is present.
  - `test_no_gate_change_prints_nothing`: a commit touching `README.md` only → no line containing `authorization boundary`.
- [ ] **Step 2: Run.** `python3 scripts/test_land.py` → FAIL (no `gate_notice`).
- [ ] **Step 3: Implement** `gate_notice` and call it in `land()`.
- [ ] **Step 4: Run** `python3 scripts/test_land.py` → PASS.
- [ ] **Step 5: Commit.** `git add scripts/land.py scripts/test_land.py`, with the message `land: show a change to the authorization boundary`.

---

### Task 14: Live check (V5) and landing

- [ ] **Step 1:** Load the `dummy-harness` skill and bring up a dummy server and runner from this worktree's build, following that skill.
- [ ] **Step 2:** Run each of these exactly as the help text spells it, and record the command and its output:
  - **Operator:** `harness-cli ls` shows runners and tasks.
  - **Confined task:** spawn a task with `--caps file_read --scope self`. From inside it:
    - `file pull` of its own worktree succeeds; of another task's, it answers no such task;
    - `session snapshot` of another task: no such task;
    - `forward kill <id of the operator's forward>`: no_such_forward;
    - `watch` receives only its own task's events;
    - `agent send` to a topic outside its reach: permission denied naming board_peer.
  - **Remote forward:** `forward -R` from the operator carries one TCP connection end to end.
- [ ] **Step 3:** Bring the dummy harness down, following the skill.
- [ ] **Step 4:** Run `make test` once more on the final tree → PASS.
- [ ] **Step 5:** Land with `python3 scripts/land.py`. The run includes the spec commit `a2496ff4`, this plan, and Tasks 1–13. Copy land.py's `authorization boundary changed` block verbatim into the report to the operator, together with the restart hint it prints. Expect "restart the server".
