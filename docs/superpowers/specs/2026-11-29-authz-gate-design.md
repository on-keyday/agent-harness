# One authorization gate: checks a handler cannot forget — Design

Date: 2026-11-29

The server already decides in one place WHICH bits a request needs
(`authority.RequestNeed`, `ScopeBit`, `CentralCap`;
`2026-11-22-request-cap-need-design.md`). It does not decide in one place
WHETHER those bits, and the target's scope, were actually checked: the central
gate (`server/task_handler.go:533`) checks one bit for some kinds, and every
other check — the target's scope, the bits a request field or a lookup
decides, the runner that owns what a runner message names — is a line each
handler has to remember. This design moves every check into a package the
server cannot bypass, so that forgetting a check is a compile error or a red
static test, not a gap a green suite walks past.

## 1. Problem

### 1.1 Incidents

Every past leak or near-leak found (git history and the operator's memory, as of
`1532184f`) was a check that a site had to remember and did not:

| # | record | what reached whom |
|---|---|---|
| I1 | f62f6266 (2026-09-06) | `restore` checked the scope and never the `prune` bit; a task whose `prune` was revoked restored tasks. `scope_completeness_test.go` was green: it asked "does the kind name a target", not "is the bit checked". |
| I2 | e1c194a (2026-06-21) | `ls` filtered TASKS and returned the full RUNNERS list to a confined caller. |
| I3 | `resizeAllowed` comment (`server/capabilities.go:79-83`), d313fa04 | `exec_resize` was resolved through another bit's scope; `--scope-for exec_resize=…` was accepted and changed nothing. |
| I4 | 88ffdffb (2026-10-27) | pubsub JOIN was authorized by nothing past the handshake; a `--caps none` task read any task's log and injected frames. |
| I5 | 3a0c3497 (2026-10-16) | `agent send --reply-to` published outside the sender's reach; the await-idle board sink checked visibility only. |
| I6 | memory `history/project_cap_escape_kind_client_operator.md` (2026-06-21) | a connection with no recorded principal read as the operator (`callerCaps` → `Capability_All`); a confined task dropped its ticket and became operator. Closed at the handshake; the "no principal = operator" encoding (`capabilities.go:107`) remains. |
| I7 | `principalRecord` comment (`capabilities.go:252-255`) | a connection whose task was pruned fell back to a default scope and read its former subtree. |

Found by this design's survey (§10), read in the code but not reproduced:

| # | where | what |
|---|---|---|
| I8 | `task_handler.go:915-943`, `port_forward_list.go:296-309` | KillPortForward looks the forward up twice. If the first lookup misses, no bit is checked; `killPortForward` looks it up again and checks visibility only. A forward registered between the two lookups (ids are a dense counter) is killed by a caller without the forward bit. |
| I9 | `port_forward.go:349` `handleRemoteForwardConn` | takes the forward by id and never checks that the sending runner is the forward's runner: any registered runner can splice a stream into another task's remote forward. |
| I10 | `task_handler.go:2832` `redactParentTaskInfo` | the parent row is redacted by clearing a list of fields. Every field not on the list is shown, including fields added to `TaskInfo` later. |

### 1.2 The shapes behind them

- **S1 — the check is a line each handler writes.** I1, I3, I8. `RequestNeed`
  says what is needed; nothing ties that to what the handler checks.
- **S2 — the gate is per request, but data leaves per field and per entry
  point.** I2 (a response section), I4 (pubsub), I5 (a board sink), I9 (a
  runner message).
- **S3 — the absence of an identity is encoded as the most powerful identity.**
  I6, I7; and the same fail-open default in `agentboard` (`reach.go:99`, a nil
  reach source allows) and `pubsub` (a nil authorizer allows, `pubsub.go:167`).
- **S4 — a check and the effect it guards look things up separately.** I8.
  Redaction by clearing (I10) is S3's shape for fields: what was not named is
  shown.

Out of these, grant-time computation errors (0313d08c, 3e5ae4ab, a839cacf,
a717f957: a child or a re-key ending up wider than its creator) are a different
problem — the correctness of `authority`'s attenuation functions — and are not
addressed here (D1).

## 2. Goals, non-goals, anti-goals

Goals:

- Every authorization decision for a remote peer — client TaskControl, pubsub
  JOIN and delivery, board sinks, runner messages, telemetry answers — is made
  by package `server/gate`, and the server has no other code that can make one.
- A handler that omits a check fails to compile (it cannot obtain the value its
  effect requires) or fails a static go/ast test that does not depend on which
  branches the test suite executes.
- The absence of an identity holds no authority: the zero value of every
  identity type, and every unset decision source, denies.
- Widening authority — adding an exception, an internal caller, an identity
  constructor call — requires editing `server/gate/`, and that edit is shown
  when the change lands (§5.9).

Non-goals:

- Grant-time computation (attenuation, cascade, re-key bounds) (D1).
- Fixing the leaks listed in §6.2. They are recorded and decided one by one
  after this lands (D8).
- Changing which bits a request needs: `authority.RequestNeed` stays the single
  source. It gains identifiers only — `Clause.ID` and `Later.ID` (§5.4) — and
  no clause, bit or report changes.
- Any wire (`.bgn`) or operator-surface change. Every change in §6.1 is a
  server-side refusal or drop of something that is already a refusal shape on
  the wire.

Anti-goals — this fails even if it compiles and the suite is green when:

- any request is answered differently from today, other than the changes listed
  in §6.1;
- a check moves ahead of a visibility or reach check it currently follows (an
  existence oracle reopened);
- an exception is justified by a written reason instead of by narrowing what the
  code can do (D6);
- `server/gate/` grows a second copy of a decision `authority` already makes.

## 3. Decisions

| # | decision | Decided-by |
|---|---|---|
| D1 | Scope: authorization at request time, on every entry point a remote peer reaches: TaskControl, pubsub, board sinks, runner messages (and telemetry answers, which arrive from the same peers). Grant-time computation is out. | operator, 2026-11-29 |
| D2 | Approach 2 of §4: one gate, routes per kind, the handler reaches authorization only through the gate. | operator, 2026-11-29 |
| D3 | A connection's identity is a closed type whose zero value is "none". | operator, 2026-11-29 |
| D4 | Lookup-decided requirements are PREVENTED, not detected: their effects take a `Permit` only the gate mints. This reverses the author's first proposal (detect with a run-time obligation check, prevent later), withdrawn because detection only fires on branches the suite executes — the way I1 passed. | operator, 2026-11-29 |
| D5 | Reads: an accessor used only on request paths takes a permit; the raw store reads used by both request and internal paths are restricted by a static test to listed functions; a row about another task is built from a list of fields to include, not by clearing fields. | operator, 2026-11-29 |
| D6 | No exception carries a written reason as its justification. An exception is a narrow function in `server/gate/` (it cannot return more than it is for), and an internal permit is minted from a fact the gate verifies. Lists of permitted callers live in `server/gate/` so that changing them is a change to the gate. | operator, 2026-11-29 |
| D7 | A change to `server/gate/` is shown when it lands; landing is not blocked. | operator, 2026-11-29 |
| D8 | Behaviour: the migration answers every request as today, except where the new structure cannot express today's answer (§6.1); those are fixed in the migration, each pinned by a test. Every other leak found is listed (§6.2) and decided after. | operator, 2026-11-29 |
| D9 | Runner messages are in scope (D1): each runner message kind declares what it names, and the gate checks that the sending runner owns it. | operator, 2026-11-29 |
| D10 | Four phases, one design (§7). | author |
| D11 | A clause that a kind checks today in the middle of its handler (between lookups, answered with the kind's own status) stays there: the route lists it as deferred, and the effect it guards takes a permit for it (§5.3, §5.4). The gate checks only the clauses the kind checks before its handler today. | author, after the builder check; follows from D4 + D8 |
| D12 | A grant condition is admitted through `ConditionedTarget` (scope with the condition left out) plus a condition permit the effect takes (§5.3, §5.4); the condition is not a `RequestNeed` requirement. | author, after the builder check; follows from D4 + D8 |
| D13 | `agentboard` does not import `gate`. The server calls board effects through wrappers that take permits; calls `agentboard` makes inside itself are its own (§5.7). | author, after the builder check |
| D14 | F2 is fixed before P3: `list_conns` shows a connection exactly when its principal task is in the caller's visible set, the set the `conns.status` stream already filters by (Amendment 2026-12-01). | operator, 2026-12-01 |
| D15 | F3 is fixed before P3: open-resume checks the resume target before `grantFor` reads the target's record (Amendment 2026-12-01). | operator, 2026-12-01 |
| D16 | F6 is planned with P4's watcher fire, its notify sink included (Amendment 2026-12-01). | operator, 2026-12-01 |
| D17 | P3's request-only schedule, runner-key and action reads take a gate value, as §5.6 has them; the board read wrappers are built in P4 with the board effects' wrappers (Amendment 2026-12-01 (2)). | operator, 2026-12-01 |
| D18 | F14 is fixed with P4's pubsub migration: the parent hop's status event is projected as its list row is (B3). | operator, 2026-12-01 |
| D19 | F13 is fixed now: a `-L` connection's open is refused `no_such_forward` unless the registration it names is the admitted task's (Amendment 2026-12-01 (3)). | operator, 2026-12-01 |
| D20 | F6: both await sinks are checked again when the watcher fires, against the requester's identity resolved at that moment — notify needs the notify bit and the target's visibility, board needs board reach and the target's visibility. A connection that closed is not a revocation: the watcher still fires (Amendment 2026-12-02). | operator, 2026-12-02 |
| D21 | F10 and F15 are fixed: board reach treats a credential past its expiry or revoked as holding nothing, and `Board.Wait` checks reach again before each re-scan (Amendment 2026-12-03). | operator, 2026-12-03 |

## 4. Approaches

| | what | closes | cost |
|---|---|---|---|
| 1 | Every store operation that touches a target takes a token only the gate mints. | S1, S4, and new entry points (no token, no store access). | Internal callers (WAL replay, scheduler, runner events) need a token too, and a general "internal" token becomes the bypass everyone uses. A listing filters a set, which a single-target token does not describe. The store would have to restate per operation what each kind needs — a second copy of `RequestNeed`. |
| **2 (chosen)** | One gate in its own package; a route per kind declares its target; the gate checks every request-determined clause and the target's scope before the handler runs; lookup-decided requirements are checked through the gate, which hands back a typed permit the effect requires; identity is a type with a powerless zero value. | S1, S3, S4 by construction; S2 by putting every entry point through the gate. | A rewrite of the dispatch switch and the effect signatures. The order constraints between visibility and bits must be expressed per route. A new entry point that never calls the gate is caught only by the static tests. |
| 3 | Keep the code's shape; generate denial tests per kind from `RequestNeed` and a target declaration. | S1 at test time, on the paths the generator covers. | Detection, not structure; the target declaration is a second table; S2's other entry points are invisible to it. |

Approach 3's generated denial tests are used to verify approach 2 (§8), not as
the mechanism.

## 5. Design

### 5.1 The package and what must be trusted

`server/gate` (import path `github.com/on-keyday/agent-harness/server/gate`)
imports `authority` and `runner/protocol`, and never `server`. Go prevents the
`server` package from constructing a value with unexported fields of another
package, so a `Permit`, a `Principal` or a `Call` exists only if `gate` made
it. That is the property the design rests on; §5.8's static tests cover only
what the type system cannot (which server functions may call a gate
constructor, which may read the store raw).

`gate` reads server state through one interface, `gate.Facts`, implemented by
one server type (`gateFacts`, a new file `server/gate_facts.go`). The trusted
base is therefore: package `gate`, `gateFacts`, and the handshake functions that
record an identity (§5.2). Everything else in `server` is untrusted by
construction.

```go
// package gate
type Facts interface {
	// The live grant of the task a connection acts as: false when the record
	// is gone, or the task is a credential that is not live now or whose key
	// is not the one this connection proved (today's principalRecord).
	LiveGrant(taskHex string, credKey [32]byte) (authority.Grant, bool)
	Children() map[string][]string // today's childIndex
	// The runner identity AND its current connection, as ownsTask checks
	// today (registry.go:361-369): a displaced connection of the same runner
	// owns nothing.
	RunnerOwnsTask(cid objproto.ConnectionID, r protocol.RunnerID, taskHex string) bool
	ForwardOf(id uint64) (ForwardFacts, bool) // task, runner, client cid, direction, port
	ExecOf(id uint64) (ExecFacts, bool)       // task, runner
	DataPlaneGrantOf(id [16]byte) (GrantFacts, bool)
	TaskEnded(taskHex string) bool
	ScheduleGrant(id uint64) (authority.Grant, string, bool) // stored grant, creator
	// ... one method per fact an internal permit is minted from (§5.5)
}
```

### 5.2 Identity and principal

```go
type identityKind uint8
const (
	identityNone identityKind = iota // zero value: holds nothing
	identityOperator
	identityTask       // agent and credential connections
	identityRunner
)
type Identity struct {
	kind    identityKind
	taskHex string
	credKey [32]byte
	runner  protocol.RunnerID
}
func OperatorIdentity() Identity
func TaskIdentity(taskHex string, credKey [32]byte) Identity
func RunnerIdentity(r protocol.RunnerID) Identity
```

The server keeps `identities map[objproto.ConnectionID]gate.Identity` in place of
`principals`; a connection with no entry is `identityNone`. The three
constructors are called only by the handshake recording functions
(`RecordClientIdentity`, `RecordCredentialIdentity`, runner registration at
`runner_handler.go:207`), enforced by G3 (§5.8). Which kinds record operator is
today's rule, unchanged (D8): a client-role connection that is not an agent
records `OperatorIdentity()` — the handshake has already required the operator
PSK binder for it, or, with no operator PSK configured, has logged the
escalation warning (`server.go:927-931`).

A `Principal` is an identity resolved against `Facts` once per request:
`identityTask` whose `LiveGrant` is false resolves to a principal that holds no
bit and reaches nothing, itself included (today's `principalRecord` rule).

Every site that today reads a zero principal as the operator (§10.3, 20 sites)
asks `Principal.IsOperator()` instead, or moves into `gate`.

### 5.3 TaskControl: routes and the gate

The dispatch `switch` in `TaskHandler.Handle` becomes a table:

```go
// package gate
type Route struct {
	Target     func(*protocol.TaskControlRequest) Target
	OutOfReach func(*protocol.TaskControlRequest) protocol.TaskControlResponse // the kind's own "no such …"
	Deferred   []authority.ClauseID // clauses the handler checks, through Call, where it checks them today (D11)
	Handle     func(*Call)
}

type Target struct{ /* unexported */ }
func TaskTarget(id protocol.TaskID) Target    // clauses first, then the target in the scope bit's action set
func ConditionedTarget(id protocol.TaskID) Target // as TaskTarget, with the scope bit's grant condition left out;
                                                  // the handler must obtain a condition permit (§5.4) — OpenPortForward,
                                                  // RegisterPortForward, OpenExecRun
func VisibleTarget(id protocol.TaskID) Target // the target's visibility first, then clauses; no action scope (AwaitIdle, AwaitProgress)
func Lookup() Target                          // the handler resolves the target through Call (KillPortForward, ExecRunKill, …)
func Topic() Target                           // names a topic; reach is agentboard's
func Own() Target                             // the caller's own row (ProgressSet, LifecycleSet, Whoami)
func Listing() Target                         // a listing the gate's visibility set filters
func Infra() Target                           // names a runner, key, dial record or action; bounded by its bit's scope over bindings in the handler
```

`server` builds `map[protocol.TaskControlKind]gate.Route` once; a test asserts
every kind `authority.RequestNeed` classifies as a request has a route, and
`gate.NewRouter` panics on a route with a nil `Target` or `Handle`. This table
replaces `kindTargetClass` (`server/scope_completeness_test.go`), which is
deleted.

The gate, for one request:

1. Resolve the principal (§5.2).
2. `VisibleTarget`: the target must be in the principal's visible set, else
   `OutOfReach`.
3. For each `authority.RequestNeed` clause NOT in the route's `Deferred`: the
   principal must hold one of `AnyOf`, else `PermissionDenied{Report}` — or
   `OutOfReach` when `Report` is 0 (today's `ExecRunKill` shape). A deferred
   clause is checked by the handler through `Call.RequireClause` at the point it
   is checked today, and answered with the kind's own status where today's is
   one (OpenInteractive's record clause answers `RecordNotPermitted`,
   `task_handler.go:1951-1958`).
4. `TaskTarget`: the scope bit is `authority.ScopeBit(req, held)`, else
   `authority.CentralCap(kind)`; the target must be in that bit's action set
   (a conditioned bit reaches nothing here, as today's `scopeSetWith`), else
   `OutOfReach`. `ConditionedTarget`: the same with the condition left out
   (today's `inScopeIgnoringCondition`).

Which clauses each kind defers is read off today's code, kind by kind, and
pinned by V1 before the route is written. Known from the builder check:
OpenInteractive defers its control-seat clause (checked after the unbind
requirement, `task_handler.go:633-643`) and its record clause; ScheduleCreate
and ScheduleEdit defer their record clause (`schedule_handler.go:606-611`) and
the `SchedulePower` clauses (`schedule_handler.go:722-747`, after reach and
self). OpenInteractive's target is `Lookup()`: its resume target is checked
~~after `grantFor` today (F3 keeps that order)~~ — amended (D15): in the
handler, before `grantFor` —, so the gate must not check it first.
5. Call `Handle` with a `Call` that carries the principal, the resolved target
   and nothing the handler can use to re-decide.

The request body's payload streams are discarded on every refusal, as the central
gate does today (`discardPayloadStreams`).

`Call` is the handler's only access to authorization:

```go
func (c *Call) Target() TaskPermit                // the target step 4 admitted
func (c *Call) Visible(taskHex string) bool
func (c *Call) VisibleSet() VisibleSet            // for listings
func (c *Call) IsOperator() bool
func (c *Call) Granter() *authority.Granter       // grant-time computation stays in authority (D1)
func (c *Call) Deny(report protocol.Capability)   // PermissionDenied, for a Later refusal
// plus one Require method per lookup-decided requirement (§5.4)
```

Today's helpers in `server/capabilities.go` (`callerCaps`, `hasCap`,
`hasAnyCap`, `inScope`, `authorize`, `authorizeObject`, `scopeSet*`,
`visibleToCaller`, `listVisibleToCaller`, `resumeTargetAllowed`,
`controlSeatAllowed`, `resizeAllowed`, `granter`) move into `gate` unexported.
After the move, a server handler that calls one does not compile.

### 5.4 Lookup-decided requirements: typed permits

`authority.Later` gains `ID LaterID`; `What` stays as display text. The IDs are
today's six requirements: `schedule binding`, `schedule state`, `board reach`,
`forward direction`, `record retention`, `grant reach`. `authority.Clause`
gains `ID ClauseID`, one per distinct meaning a clause has (spawn-or-resume,
control seat, record on, a mode's attach bit, …). A test in `authority` asserts
every `Clause` and `Later` that `RequestNeed`, `SchedulePower` and
`ScheduleRunPower` can return carries a non-zero ID (over `variants(kind)`).

Three families of permit, each typed by a marker in `gate`:

- one per `LaterID` (the six above);
- one per `ClauseID` that some route defers (D11), returned by
  `Call.RequireClause`; a G5 test asserts every ClauseID named in any route's
  `Deferred` has its marker;
- `Condition`, returned by `Call.RequireObject(obj)` on a `ConditionedTarget`
  route (D12): `Denied` answers the kind's `OutsideCondition`. The effects that
  take it: `handleOpenPortForward`, `handleRegisterPortForward`, and the exec
  start reached from `execGate` (`exec_run.go:58-90`; for an action the
  permit is obtained after the action lookup, where `authorizeObject` sits
  today, so `NoSuchAction` still precedes `OutsideCondition`).

A permit is typed by its marker:

```go
type Permit[L any] struct {
	target string // the task it was checked against
	object uint64 // the forward / exec / schedule / record it covers, when there is one
	ok     bool   // the zero Permit is invalid
}
func (p Permit[L]) Covers(target string, object uint64) bool

type ForwardDirection struct{}
func (c *Call) RequireForward(f ForwardFacts, obj authority.Object) (Permit[ForwardDirection], Verdict)
// Verdict: Allowed / Denied (answer PermissionDenied with the requirement's Report) /
//          OutsideCondition (in reach, outside the grant condition)
```

Every function whose effect a lookup-decided requirement guards takes the
permit for it, and checks `Covers` against the object it is about to touch,
returning the kind's not-found answer when it does not cover it. The functions
(survey §10.1): `killPortForward`, `removeExec`/`stopExecOnRunner` (ExecRunKill),
`Records.SetRetention`, `Tasks.SwitchRunMode` and `unbindSchedule`,
`scheduleEditChecked`/`writeBindingMode`, `fireScheduleChecked`, the board
effects reached from BoardRetain/Flush/Archive/Membership (through server
wrappers, §5.7), the resume/create/assign effects of OpenInteractive, and for
the identity kinds `Tasks.SetCaps`, `Tasks.SetName`, `Tasks.SetParent`,
`Tasks.SwapWithParent` (with `RequireRegrant` / `RequireOperator`).

KillPortForward after the change (I8 closed: the effect touches only the forward
the permit was checked against):

```go
protocol.TaskControlKind_KillPortForward: {
	Target: gate.Lookup,
	Handle: func(c *gate.Call) {
		kr := c.Req().KillPortForward()
		f, ok := facts.ForwardOf(kr.ForwardId)
		if !ok || !c.Visible(f.TaskHex) { reply(NoSuchForward); return }
		p, v := c.RequireForward(f, forwardObject(...))
		switch v {
		case gate.Denied:           c.Deny(authority.ForwardCap(f.Direction)); return
		case gate.OutsideCondition: reply(OutsideCondition); return
		}
		reply(h.killPortForward(p, kr.ForwardId)) // re-reads, and refuses unless p.Covers it
	},
},
```

OpenInteractive keeps its order (the spawn-or-resume clause in the gate, then
in the handler the unbind requirement, the control-seat clause,
~~`grantFor`, spawn limits, the resume target~~ — amended (D15): the resume
target, `grantFor`, spawn limits —, the record clause, the control seat's
scope; `task_handler.go:624-646`, `1842-1997`): each step is a `Require` /
`RequireClause` call in the same place, and the effects at the end
(`Tasks.Resume`, `CreateWithinLimits`, `unbindSchedule`, `Tasks.Assign`,
`startSession`, `startRecording`, `openBackground`) take the permits they are
guarded by. ~~Its read of the target in `grantFor` before the resume target
gate (`task_handler.go:1591`) is kept as it is (D8; F3).~~ — reversed by D15.

### 5.5 Internal permits

An effect reached without a request is handed a permit minted from a fact the
gate checks against `Facts` — never from a reason string (D6). The survey found
eight justifications; each gets one constructor:

| constructor | checks | callers today (§10.2) |
|---|---|---|
| `gate.OnTaskEnded(taskHex)` | `Facts.TaskEnded` | `server.go:615, 618`; `port_forward_list.go:94, 276` |
| `gate.OnConnGone(cid)` | the connection is closed | `port_forward_list.go:225`; `exec_run.go:579, 582`; `port_forward.go:428` |
| `gate.OnRunnerReport(r, object)` | `Facts` says `r` owns `object` | `port_forward_list.go:259, 290`; `exec_run.go:352, 356` |
| `p.Rollback()` (method on a request's own permit) | — (derived from a permit already held) | `exec_run.go:223, 233, 257`; `set_caps_handler.go:230` |
| `gate.FromSchedule(id)` | `Facts.ScheduleGrant`: the stored grant authorized at create/edit | `schedule_fire.go:291, 299, 357, 387, 437` |
| `gate.FromQueuedOpen(taskHex)` | the task is Queued and its record carries the grant its open was authorized with | `server.go:301`→`session_start.go:240`; `session_start.go:212` |
| `gate.OnReadopt(r, taskHex)` | the runner holds the task (`readoptTakes`) | `readopt.go:295` |
| watcher fire | ~~the permit minted when the watcher was armed is stored in the watcher~~ — amended (D20): the requester's identity is stored, and the permit is minted when the watcher fires | `progress.go:84, 117`; `await_idle_handler.go:182, 187` |

The list of server functions allowed to call each constructor lives in
`server/gate/callers.go` and is enforced by G4 (§5.8). The constructors can only
check the fact; G4 is what keeps a request handler from calling them.

### 5.6 Reads

**Accessors used only on request paths take a permit or a visible set.** From
the survey (§10.4): `TaskStore.PeekRepo`, `DescendantCounts`, `SpawnStatus`,
`CheckSpawnLimits`; `Registry.TaskBound`, `GetByConnectionID`;
`RunnerKeys.List`, `ResolveIn`, `Resolve`; `ScheduleStore.Get`, `BoundIDs`;
`RecordStore.List`, `Read`, `Retention`; `execs().countForTask`;
`ActionStore.List`, `Get`; and the `Board` reads the board handlers make
— amended (D17): the board reads' wrappers are P4's.

**Raw reads shared with internal paths** — `TaskStore.Get`, `List`,
`CredentialLive`, `Registry.List`/`Get`/`GetByIdentity`/`Candidates`,
`ScheduleStore.BoundTo`/`List`, `RunnerKeys.Lookup`, the forward and exec
registries' `get`/`list` — may be called only from the functions listed in
`server/gate/storeaccess.go` (G2). That list holds the internal callers (§10.2)
and the server's permitted accessors, which take a gate value:

```go
func (h *TaskHandler) taskFor(p gate.TaskPermit) TaskEntry
func (h *TaskHandler) visibleTasks(v gate.VisibleSet) []TaskEntry
func (h *TaskHandler) runnersFor(v gate.VisibleSet) []RegistryEntry // empty unless v is all (I2's rule)
```

A request handler that wants another task's record has no function to call
that does not ask the gate first.

**Rows about another task are projected, not redacted.** `redactParentTaskInfo`
is replaced by a function that builds the parent's `TaskInfo` from a list of
fields to copy. The list is exactly the fields today's redaction leaves (D8:
the output is byte-identical, pinned by a test over a fully populated
`TaskInfo`); a field added to `TaskInfo` later is absent from the parent row
until someone adds it to the list. The parent-hop read itself is a gate
function, `Call.RedactedParent()`, which returns the creator's id only when the
creator is the caller's direct creator and outside the visible set (today's
`listVisibleToCaller` rule); `handleList` and `listOneRow` read the creator
through it.

### 5.7 The other entry points

**pubsub.** `authorizeJoin` and every per-publish filter (`server.go:469, 636,
720, 753, 899, 905`) take a `gate.Principal` resolved from the subscriber's
identity and use `gate` for visibility. A runner identity is refused by its
kind, so the role special case in `pubsub_authz.go:26-29` becomes the
identity's own answer. A nil authorizer in package `pubsub` denies instead of
allowing (S3).

**Board.** Reach stays `agentboard`'s (`readableFor` / `publishableFor`); the
spec that made it one implementation is unchanged. Two changes:

- a nil reach source denies (`reach.go:99` and the five sibling returns);
- the server's board effects that a reach check guards — `Board.Send` from
  AgentSend, BoardSend and the await sinks; `Retain`, `ClearRetain`, `Flush`,
  `Archive`; `SubscribeTask`, `UnsubscribeTask`, `Join`, `Leave` — are called
  through server wrappers that take `Permit[BoardReach]` (or
  `Permit[GrantReach]` for a membership grant), and G2 restricts calls to the
  raw `Board` effect methods from `server/` to those wrappers. `agentboard`
  does not import `gate` (D13): calls it makes inside itself (`Unsubscribe` →
  `Leave`, `UnsubscribeTask` → `Leave`) are its own operations, outside G2,
  which scans `server/` only. `Board.Subscribe` and `Board.Wait` already decide
  reach inside the effect, so check and effect cannot drift apart there; they
  are left as they are.

**Runner messages.** `runner_handler.go`'s dispatch over `RunnerMessageType`
becomes a route table of the same shape:

```go
type RunnerRoute struct {
	Names  func(msg *protocol.RunnerMessage) Owned // what the message is about
	Handle func(*RunnerCall)
}
// Owned: OwnedTask(id) | OwnedForward(id) | OwnedExec(id) | OwnedDataPlane(id) |
//        AnswersRequest(requestID) | Self | Dead
```

The gate drops (with one WARN) a message whose sender is not the runner `Facts`
says owns what it names: the task's assigned runner, the forward's runner, the
exec's runner, the data-plane grant's runner, or the connection the answered
request was sent to. `Self` is a message about the sender alone (hello,
`hold_tasks_ack`, `request_chained_relay`); `Dead` is a reserved ordinal
(`heartbeat`, `trsf_state_response`). A test asserts every `RunnerMessageType`
has a route. Today's owner checks (`ownsTask`, `isCurrentRunner`,
`pf.runnerCID == conn` in `handleForwardEnded`) move into the gate.

**Telemetry answers.** An answer is accepted only from the connection its
request was sent to (`AnswersRequest`), on the same route type.

### 5.8 Static guards

| # | guard | what it refuses | where its list lives |
|---|---|---|---|
| G1 | the Go type system | a server handler calling a check helper, constructing a `Permit` / `Principal` / `Call`, or calling an effect without a permit | — |
| G2 | go/ast test in `server/` | a call to a raw store read or raw board effect (§5.6, §5.7) outside the listed functions | `server/gate/storeaccess.go` |
| G3 | go/ast test | a call to `OperatorIdentity` / `TaskIdentity` / `RunnerIdentity` outside the handshake functions | `server/gate/callers.go` |
| G4 | go/ast test | a call to an internal-permit constructor (§5.5) outside its listed callers | `server/gate/callers.go` |
| G5 | unit tests | a `TaskControlKind` or `RunnerMessageType` with no route; a `Later` with no ID | — |
| G6 | existing `capability_literal_guard_test.go` | a `protocol.Capability_*` constant in server code outside its allowlist | unchanged |

The lists G2–G4 read are exported values in `server/gate/`. They carry
`file:function` entries and no reason column (D6): what makes them a control is
that changing one is a change to `server/gate/` (§5.9). Each guard also fails
when a listed entry no longer occurs, as G6 does today.

`scope_percap_completeness_test.go` (every grantable bit is resolved for some
target) stays, rewritten to read the scope bits from `authority` and the route
table instead of searching source for literals.

### 5.9 Showing a gate change when it lands

`scripts/land.py` prints, when `base..head` touches `server/gate/`:

```
land: authorization boundary changed (server/gate/) -- copy this block verbatim into your reply to the operator:
  <git diff --stat base..head -- server/gate/>
  <subject of each commit in base..head that touches server/gate/>
```

The output is tool output, which the operator does not see directly, so the
block itself tells the lander to relay it. It says so in its own text rather
than in the `landing-to-main` skill because that skill is shared across
repositories and names no repository's paths. No notification is sent (the
operator's standing preference: notifications are on demand). The durable record is the history of
the directory: `git log -p -- server/gate/` lists every change that widened or
narrowed what the gate allows.

## 6. Behaviour

### 6.1 Changes made in the migration (D8)

Each is a case the new structure cannot express in today's form. Each gets a
test written red against today's code first.

| # | change | why the structure forces it |
|---|---|---|
| B1 | KillPortForward kills only the forward the permit was checked against (I8). | the effect takes the permit and checks `Covers`. |
| B2 | `remote_forward_conn`, `forward_setup_result`, `data_plane_finished` from a runner that does not own the forward / grant are dropped (I9). Telemetry answers from a connection the request was not sent to are dropped. | every runner route declares what it names; the gate checks the owner. |
| B3 | The parent row is built from a list of fields; today's output unchanged, a new `TaskInfo` field hidden until listed (I10). | projection replaces redaction. |
| B4 | A nil board reach source and a nil pubsub authorizer deny. Production always sets both (`server.go:1917`, the JOIN closure at `server.go:1641`); only test wiring that leaves them nil is affected, and those tests are updated to set them. | S3: the unset decision source has no allowing value. |
| B5 | A connection with no recorded identity holds nothing. Production records an identity for every connection that can send a request (§5.2), so no production answer changes; the affected path is test wiring that dispatches without a handshake. | D3. |

### 6.2 Found and not changed here

Decided by the operator after this lands, one by one (D8). "read" = the author
read the code; "survey" = reported by the survey and not read by the author.
Each finding's reproduction is in
`docs/superpowers/plans/2026-11-30-authz-gate-findings.md`. A status that
names no decision is undecided.

| # | where | what | status |
|---|---|---|---|
| F1 | `task_handler.go:2832` | the parent row's kept fields include its scope (other tasks' ids), name, conditions, descendant counts | read |
| F2 | `server.go:1760-1790` | `ConnList` filters by its own creator-subtree walk; the `conns.status` stream uses `visibleToCaller`. The two disagree on scope ids, the visibility rank and a non-live principal | survey; fixed (D14) |
| F3 | `task_handler.go:1591`, `capabilities.go:365` | open-resume reads the target in `grantFor` before the resume target gate; a refusal message may depend on it | survey; fixed (D15) |
| F4 | `task_handler.go:2001`, `candidates.go:18-23` | the open picker returns runner identity, hostname and roots without the visibility rule `ls` applies to runners | survey |
| F5 | `task_handler.go:2516`, `background_open.go:221` | `WaitReason` reveals runner availability to a caller shown zero runners | survey |
| F6 | `await_idle_handler.go:218, 260`; progress fires | armed notify/board watchers fire after the requester's grant is narrowed or its connection is gone | survey; planned with P4 (D16); both sinks checked at fire (D20) |
| F7 | `schedule_handler.go:1214-1216, 1160, 465` | schedule detail/history name creator, editor and other schedule ids without a visibility check | survey |
| F8 | `action_handler.go:172-189` | `HoldersRefused` counts over every task and schedule | survey |
| F9 | `server.go:624-627` | `task_pruned` events are published unfiltered | survey |
| F10 | `taskstore_reach.go:30` | board reach reads the raw task entry, not the live principal record | survey; fixed (D21) |
| F11 | handshake | `dataplane` / `unspecified` client kinds record as operator (§5.2 keeps today's rule) | survey |
| F12 | `dataplane.go:269` | revocation by requester never matches an operator-requested grant (requester `""`) | survey |
| F13 | `port_forward.go` `handleOpenPortForward` | a `-L` connection's open names its registration by `forward_id` and is not checked to be the admitted task's: the connection is counted and tapped on another task's registration, and `no_such_forward` against `ok` tells whether a forward id exists | read (P3 build); fixed (D19) |
| F14 | `task_event_audience.go` `redactTaskStatusEvent` | the parent hop's `tasks.status` event is redacted by clearing fields, I10's shape: a field `TaskStatusEvent` gains later reaches the parent hop | read (P3 build); planned with P4 (D18) |
| F15 | `agentboard/board.go` `Board.Wait` | reach is decided once, when the wait begins: a wait in progress returns a message published after its reader lost the topic, once anything pings the connection (reach spec D11 says it must not) | reproduced (F10's investigation); fixed (D21) |

## 7. Phases

Each phase leaves `make test` green and lands on its own (the spec lands with
phase 1's code).

| phase | contents |
|---|---|
| P1 | `server/gate` with `Identity`, `Principal`, `Facts`, `Route`, `Call`; the check helpers moved in; the TaskControl switch replaced by routes for every kind, the lookup-decided kinds still checking inline through `Call` methods that return `bool`; the 20 zero-principal sites moved to `IsOperator`; B5; G1, G3, G5; `land.py` notice (§5.9). |
| P2 | `Later.ID`; typed permits; every effect in §5.4 takes its permit; internal permits (§5.5); B1; G4. Built as two plans (`2026-11-30-authz-gate-p2a.md`, `-p2b.md`). `FromQueuedOpen` / `OnReadopt` are not built: the only effect they fed, arming a run watcher, adds a deadline and takes no permit; disarming takes the SessionMode admission (P2b B-a). |
| P3 | Reads (§5.6): permitted accessors, `RedactedParent`, the projection; B3; G2. |
| P4 | pubsub, board wrappers, runner routes, telemetry (§5.7); B2, B4; watcher fire (§5.5's last row): its board sink takes `BoardReach` with the board wrappers, and its notify sink has no lookup-decided requirement (P2b B-c). Amended (D16): F6, for both sinks. Amended (D17): the board read wrappers, with the effect wrappers. Amended (D18): F14, the parent hop's status event projected. Amended (D20): both sinks checked at fire. Built as `2026-12-02-authz-gate-p4.md`. |

## 8. Verification

| # | question | how |
|---|---|---|
| V1 | Is every request answered as before, outside §6.1? | the existing `server/`, `cli/` and `integration/` suites, not edited to pass. Where a kind's refusal is not pinned by any test, a pin is added BEFORE that kind's route is written (as `request_need_pin_test.go` did). |
| V2 | Does each guard catch what it is for? | per guard, a negative control committed as a test fixture or run once and recorded in the commit message: G1 — a handler calling `inScope` does not compile; G2 — a `Tasks.Get` added to a handler fails; G3/G4 — a constructor call from an unlisted function fails; G5 — a kind removed from the route table fails. |
| V3 | Are the §6.1 changes real? | B1: a forward registered between lookup and kill is not killed by a caller without the forward bit (deterministic: inject the registration through a test hook in `Facts`). B2: a second runner's `remote_forward_conn` for the first runner's forward is dropped. B3: byte-identical parent row for a fully populated `TaskInfo`; a dummy new field is absent. B4/B5: unit tests on nil sources and an unrecorded connection. |
| V4 | Does every route deny what `RequestNeed` says it needs? | approach 3 as a test: for every kind and every `variants(kind)` request, a principal missing each clause is refused with the clause's answer, and a principal holding the bits with the target outside the scope bit's set gets `OutOfReach`. |
| V5 | Live | `scripts/dummy-harness.sh`: a confined task's denied and allowed `file pull`, `session snapshot`, `forward kill`, `watch` (pubsub), `agent send`; an operator `ls`; a remote forward carrying a connection end to end. |

## 9. Left to the builder

- Names, except the decided structure: package `server/gate`, the identity
  kinds, `Permit[L]` typed per `LaterID`, the constructor table of §5.5.
- How each phase is split into commits.
- The exact `Facts` method set, as long as every method is a read of existing
  server state and `gateFacts` is the only implementation.

## 10. Appendix — survey at `1532184f`

Read-only survey by three subagents, spot-checked by the author where §1.1 and
§6.2 say "read". Paths under `server/` unless stated.

### 10.1 Lookup-decided and identity kinds

| kind | lookup-decided check | effect |
|---|---|---|
| OpenInteractive | `ResumeCap` (th.go:624); unbind (633); control seat bit (640); `grantFor` (1842); spawn limits (1857); `resumeTargetAllowed` (1871); unbind re-read (1892, 1901); record scope (1952); `controlSeatAllowed` (1997) | `Tasks.Resume` (2115), `CreateWithinLimits` (2139), `unbindSchedule` (2131), `Tasks.Assign` (2162), `startSession` (2174), `openBackground` (1980) |
| AwaitIdle / AwaitProgress | visibility, then the notify bit or board `Publishable` | `idleWatchers().add`, `ArmIdleWatcher`; later `fire*` → `Board.Send` |
| KillPortForward | visibility, `ForwardCap(dir)`, `authorizeObject` (th.go:927-939) | `killPortForward` (port_forward_list.go:296) |
| ExecRunKill | `authorizeObject`/`authorize` on the exec's task (exec_run.go:507-512) | `removeExec`, `stopExecOnRunner`, `writeExecEvent` |
| RecordKeep | clause; reach over both bits; retention lookup; `RecordKeepCap` (record_handlers.go:174-200) | `Records.SetRetention` |
| SessionMode | scope; self; `UnbindCap` + reach (session_mode.go:35-60) | `Tasks.SwitchRunMode`, run watcher arm/disarm, `unbindSchedule` |
| ScheduleEdit / ScheduleRun | reach, own task, `schedulePower` / `scheduleRunPower` (schedule_handler.go:903-937, 1080) | `scheduleEditChecked`, `writeBindingMode`, `Store.Update`; `fireScheduleChecked` |
| BoardRetain / Flush / Archive | `PublishableBy` (board_handler.go:380; board_archive_handler.go:28, 61) | `Board.Retain`/`ClearRetain`/`Flush`/`Archive` |
| BoardMembership | scope; `GrantableBy` (board_handler.go:439, 451) | `SubscribeTask`/`UnsubscribeTask`/`Join`/`Leave` |
| AgentSend | `Publishable` of destination and reply-to (agent_taskcontrol.go:179, 189) | `Board.Send`, `retireRepliedParent` |
| AgentSubscribe / AgentWait | inside `Board.Subscribe` / `Board.Wait` | the same call |
| SetCaps / TaskRename | operator or `regrantReaches` | `Tasks.SetCaps` (+ cascade), `Tasks.SetName` |
| SetParent | operator | `Tasks.SetParent`, `SwapWithParent` |

### 10.2 Internal callers of those effects

Listed by justification in §5.5's table.

### 10.3 Sites that read a zero principal as the operator

`capabilities.go:67, 107, 246, 345, 374`; `credential_handler.go:338`;
`set_caps_handler.go:52-55`; `task_rename.go:66`; `set_parent_handler.go:38`;
`await_idle_handler.go:107`; `await_progress_handler.go:66`;
`board_handler.go:379, 450`; `board_archive_handler.go:28, 61`;
`schedule_handler.go:271` (→ 292, 302); `action_handler.go:167-169`;
`spawn_limit.go:83, 111`; `server.go:1762`; `session_mode.go:47`. Sites that
use the zero principal only for attribution or display (whoami, notify,
`AuthoritySource`, `dropConnsOf`) take `IsOperator()` the same way.

### 10.4 Store accessors by caller kind

Request paths only: `TaskStore.PeekRepo`, `DescendantCounts`, `SpawnStatus`,
`CheckSpawnLimits`; `Registry.TaskBound`, `GetByConnectionID`;
`RunnerKeys.List`, `ResolveIn`, `Resolve`; `ScheduleStore.Get`, `BoundIDs`;
`RecordStore.List`, `Read`, `Retention`; `execs().countForTask`;
`ActionStore.List`, `Get`.

Both request and internal paths: `TaskStore.Get` (74 call sites, 43 on request
paths), `List`, `CredentialLive`; `Registry.List`, `Get`, `GetByIdentity`,
`Candidates`; `RunnerKeys.Lookup`; `ScheduleStore.BoundTo`, `List`; forward and
exec registries' `get`/`list`.

### 10.5 Runner message kinds

`hello` (Self), `task_accepted` / `task_started` / `task_finished` (OwnedTask),
`heartbeat` (Dead), `establish_relay_response` (AnswersRequest),
`request_chained_relay` (Self), `remote_forward_conn` / `forward_setup_result` /
`forward_ended` (OwnedForward), `exec_run_finished` (OwnedExec),
`authorize_data_plane_response` / `revoke_data_plane_response`
(AnswersRequest), `data_plane_finished` (OwnedDataPlane), `trsf_state_response`
(Dead), `hold_tasks_ack` (Self).

## Amendment 2026-12-01 — F2 and F3 fixed before P3, F6 with P4 (D14–D16)

Three of the twelve findings D8 left to the operator are decided. Each was
reproduced with a restricted principal before it was decided
(`docs/superpowers/plans/2026-11-30-authz-gate-findings.md`). They are policy
changes taken under D8, not migration changes: they are not in §6.1, and the
anti-goal "answered differently from today" is measured against the code with
them applied. P3's V1 baseline includes both fixes.

**D14, operator (2026-12-01): `list_conns` filters by the visible set.**
`Server.ConnList` built its own creator-subtree walk over `TaskStore.List`; it
now takes the caller's `Principal.VisibleSet()` from `handleListConns`, the set
the `conns.status` filter already resolved per subscriber. What the reproduction
showed and what changes:

- a connection of a task named in the caller's scope ids was missing from the
  snapshot; it is listed;
- a connection of a descendant the scope no longer shows (`--scope none`) was
  listed; it is not;
- a principal that is no longer live gets an empty set, as on the stream.

The snapshot and the stream now cannot disagree, because they read one set.
The walk was a raw `TaskStore.List` caller; P3's G2 inventory has one fewer.

**D15, operator (2026-12-01): the resume target is checked before `grantFor`.**
`grantFor` reads the target's kept caps and limits (`resumedCaps`); it ran before
`RequireResumeTarget`, so a target outside the resume scope answered
`scope_not_permitted` when it existed and carried the bits the request's scope
needed, and `resume_not_found` when it did not. `handleOpenInteractiveWith` now
checks the target after the request-only validations (kind, grant conditions)
and before `grantFor`; every unreachable target answers `resume_not_found`.
`grantFor`'s other callers — `set_caps` (`RequireRegrant`), credential re-key
(`RequireRekey`), schedule create/edit (`schedulePower`) and action edit
(`scheduleReach`) — already admit their target first and are unchanged.

**D16, operator (2026-12-01): F6 is planned with P4.** P4 already moves the
watcher fire's board sink under `BoardReach` (§7). The notify sink, which §7
said has no lookup-decided requirement, fires after the notify bit and the
target's visibility were both revoked (reproduced). Whether it is checked at
fire time is an open question for the operator in the P4 plan.

Surfaces: no wire, CLI, TUI or WebUI change. The `conns` views in all three
show the rows D14 selects. Verification: `server/authz_findings_test.go`
`TestAuthzFindingF2ConnectionSnapshotFollowsVisibleSet` (both directions,
through `handleListConns`) and `TestAuthzFindingF3ResumeGateBeforeGrant`
(an existing and a missing unreachable target, through the wire and the
central gate), each red before its fix. Live: `python3 scripts/verify_authz`'s
`decided` section runs the same three observations through the CLI inside a
task, with each connection held by a client in its own task; `run_all.py`'s
`DECIDED` requires the finding on `a2496ff4` and the decision on the current
revision (2026-12-01: 343 cases on each revision, the three changed as
decided, no other differences).

## Amendment 2026-12-01 (2) — P3's reads take gate values; board read wrappers with P4 (D17)

**D17, operator (2026-12-01).** P3's build first left the schedule lookups,
the runner-key verbs and the action reads raw inside handlers that check
their reach in the same function, each listed in `storeaccess.go` with a
written reason. That is the shape D6 refuses, and §5.6 has these reads take
a gate value. They now do:

- schedule reads take a permit the gate mints from the schedule's target
  through `Facts.Schedule` (`RequireScheduleManage`, `RequireScheduleRunReach`,
  `RequireScheduleRead`; `StoredSchedule` gains `Creator`, the target of an
  unbound schedule); a binding's task check takes `RequireScheduleEditTarget`,
  and the grant a schedule stores reads the bound task through
  `RequireScheduleBound` or the bind permit;
- the runner-key verbs read through `gate.RunnerReach`, runner_enroll's reach
  over bindings as a closed value; dial-runner and host-log reads take the
  caller's principal and need its central bit;
- the action reads take the admitted call (`action_list`) or the admitted
  OpenExecRun target, and the F8 holder count needs action_admin.

The board reads stay in the board handlers, each after agentboard's reach
decision or the operator's `board_observe`; their wrappers are built in P4
with the board effects' wrappers (§7), so the board has one wrapper layer.
Behaviour is unchanged (§2 anti-goals); P3's plan records the build and its
verification.

## Amendment 2026-12-01 (3) — F13 fixed, F14 with P4 (D18, D19)

Two findings from P3's build, read in the code (§6.2).

**D19, operator (2026-12-01): F13 is fixed.** `handleOpenPortForward` took the
registration a `-L` connection's open names by `forward_id` and never checked
it was the admitted task's, so the connection was counted and tapped on
another task's forward, and `no_such_forward` against `ok` told whether a
forward id existed. `forwardForOpen` now returns the registration only when
it is the task the open's Condition permit admitted; another task's answers
`no_such_forward`, as a missing one does. The stream itself always went to the
admitted task's runner and target, so no traffic was redirected.
Verification: `TestOpenPortForwardRefusesAnotherTasksRegistration` (red
before the fix: `ok`).

## Amendment 2026-12-02 — F6's notify sink is checked at fire too (D20)

D16 left open whether the notify sink is checked again at fire time. The
board sink's fire publishes on a topic the requester reads, so a fire after
the target left the requester's visibility hands it the target's new progress
(reproduced, findings F6). The notify sink delivers to the operator only
(the notifications topic, which only a caller that sees everything joins, and
the notify hook), so what it leaks is the requester's ability to raise an
operator notification: once per watcher it armed before losing `notify`.

**D20, operator (2026-12-02): both sinks are checked at fire.** A watcher
stores the requester's identity — task and credential key, not only the task
id — and each fire resolves it again: the notify sink needs `notify` and the
target in the requester's visible set, the board sink needs board reach on its
topic and the target in the visible set. A fire that fails is dropped. The
requester's connection closing is not a revocation: notify and board watchers
outlive the request as before, and a reply watcher still ends with its
connection. This reverses §5.5's last row (a permit stored at arm).

**D18, operator (2026-12-01): F14 with P4.** The parent hop's `tasks.status`
event is still redacted by clearing fields; P4's pubsub migration projects it
as `parentRow` projects the list row.

## Amendment 2026-12-03 — F10 and F15 fixed (D21)

Investigating F10 found F15, a wider case of the same shape: a board decision
made once and kept after the facts it was made from changed.

**F15.** `Board.Wait` checked reach when the wait began and never again: its
loop re-scans the topic on every ping of the connection, and a ping can come
from any topic the reader still reads. So a wait in progress across a change
to the reader's reach that leaves its connection open (for one,
`caps set --keep-conns` taking `board_observe`) handed over a message
published after the change. Reach spec D11 says a reader
that is no longer authorized reads nothing, and `Inbox` / `InboxAdvance` /
`read_seq` already follow it. §5.7's "`Board.Subscribe` and `Board.Wait`
already decide reach inside the effect, so check and effect cannot drift
apart there" held for the wait's start only.

**F10.** Board reach (`storeReach`) answered from the stored task entry, so a
credential past its expiry kept its stored bits and membership until the
deadline watcher ended it and the cancel closed its connections. In that
window the fan-out still pinged its board state and a wait it had begun
returned. New requests were already refused: `boardStateOf` resolves the
credential's liveness first.

**D21, operator (2026-12-03): both are fixed.**

- `ReachSource` gains `Lapsed(tid)`: a credential past its expiry or revoked,
  read through `TaskStore.CredentialLive`, which compares the expiry itself.
  `readableFor` and `publishableFor` answer false for a lapsed task on every
  topic, its own included. A task missing from the store is not lapsed; the
  existing checks fail it closed as before.
- `Board.Wait` checks reach again after each ping, before it re-scans, and
  answers `ErrNotPermitted` (the handler's denial, as at the wait's start)
  once the topic is no longer readable. A wait that is never pinged times out
  with nothing, so no message is handed over without the check.

Surfaces: no wire, CLI, TUI or WebUI change; an `agent wait` in progress
across a narrowing ends with the denial a new wait gets. Verification:
`agentboard` `TestWaitInProgressStopsAtRevocation` and
`TestLapsedReaderReadsAndPublishesNothing`, `server`
`TestAuthzFindingF10ReachEndsAtCredentialExpiry` and
`TestStoreReachLapsedOnlyForAnEndedCredential`. The two `agentboard` tests
were red before the fix (the wait returned the message; the lapsed reader read
and published every topic); the `server` tests pin the new `Lapsed`.
