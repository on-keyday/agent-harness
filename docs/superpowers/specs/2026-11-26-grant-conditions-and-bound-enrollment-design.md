# Grant conditions, task-bound enrollment, and server-defined actions — design

Date: 2026-11-26. Line references are to `main` at `3b1dc6e7`.

**Status: DESIGN, approved by the operator 2026-11-26.** Nothing here is implemented. Planned as three plans, one per part: grant conditions, bound enrollment, actions. It is a prerequisite of
pillar D (ephemeral runners, `2026-11-12-run-modes-and-records-grand-design.md`
§ Pillar D), not pillar D itself.

## Problem

- **P1 — `runner_enroll` is all-or-nothing.** It is a bit with no scope
  (`cli/verb/caps.go:482`, `scope: ScopeNone`; the four key verbs are `noTarget`
  in `server/scope_completeness_test.go:83-87`). An enrolled key records only
  the key, a label and who enrolled it (`server/runnerkeys.go:19-24`), and a
  runner declares its own roots. So a holder can enroll a key whose runner then
  takes any task whose repo it claims as a root, receiving that task's prompt
  and a ticket carrying that task's caps. A pillar-D controller that only
  provisions a runner for one task must still hold this power over every task.
- **P2 — a provisioned runner is not tied to the task it was made for.**
  `Registry.Candidates(repo, sel)` (`server/registry.go:430`) matches roots and
  selector only; `Scheduler.Tick` deliberately does not enforce
  `BoundRunnerID` (`server/scheduler.go:62-66`). A runner provisioned for task T
  can take another queued task for the same repo, and T can go to a
  pre-existing runner while the provisioned one is still booting.
- **P3 — authority stops at the task.** A grant is (capability bit) × (target
  task set) (`TaskScope`, `ScopeOverride`, `runner/protocol/message.bgn:5214-5255`).
  Nothing bounds which object inside a target a bit reaches: `exec_run` runs any
  argv in the target's worktree, `forward_local` / `forward_remote` reach any
  port. Running exactly one command on another host (the motivating case: a
  `deploy` command), or opening one port, needs the whole bit.

## Intent

- Pillar D's controller runs outside the harness and authenticates with a
  credential task (`2026-11-21-credential-tasks-design.md`). Its credential
  should reach only the tasks it provisions for (P1, P2).
- One mechanism for "this bit, but only this object", not one per verb (P3).
- Definitions of runnable commands are managed in one place, the server
  (operator, 2026-11-26).

## Decisions taken

**operator** = the human chose it in conversation (2026-11-26). **this spec** =
the author chose it while writing; those rows are the ones to check.

| # | Decision | Decided by |
| --- | --- | --- |
| C1 | **`runner_enroll` becomes a scoped bit.** Global scope = may enroll a key with no binding (today's behaviour) or bound to any task. Any narrower scope = may enroll only keys bound to tasks inside it. Not a new bit beside the old one: global already means "every task, including ones created later", which is exactly what an unbound runner accepts, so the scoped reading needs no special case | operator |
| C2 | **An enrolled key may be bound to a set of tasks.** A runner that authenticated with a bound key is a candidate only for tasks in that set. An unbound key behaves as today. Binding is fixed at enroll; changing it is unenroll + enroll | operator (the binding), this spec (fixed at enroll) |
| C3 | **No re-grant migration.** On 2026-11-26 `harness-cli ls --json --finished all` listed 39 tasks (`finished_omitted: 0`, caller scope `global/global`); exactly one held `runner_enroll`, with `runner_enroll: global` in `scope_by_cap`. A task later brought back by `restore` keeps the scope it was recorded with; if that is not global it can no longer enroll an unbound key, and is re-granted by hand | operator (confirmed the holder), this spec (restore note) |
| C4 | **A grant condition bounds the object a bit reaches inside a target.** It attaches to one `ScopeOverride` and applies to every bit in that override's mask. A condition kind is applicable only to the bits listed for it (C9); attaching it to any other bit is refused | operator (one general mechanism), this spec (per override) |
| C5 | **Attenuation is by containment (IAM-style), not by appended caveats.** A child's condition must be contained in the granter's for the same bit. Every condition kind must have a cheap, exact containment test (set inclusion, range inclusion, equality). **Regular expressions and globs are not condition kinds**: a mistake in one widens the grant silently (a missing anchor matches more), containment between them is expensive, and the result is unreadable on the three surfaces | operator |
| C6 | **Condition bodies never travel inline in a control message, in either direction.** Inline, an override carries only a one-bit marker (`conditioned`, from `ScopeOverride.reserved`). Grant-writing requests send the bodies on a client-created stream; reads receive them on a stream. The body is stored on the `TaskEntry` (persisted in the task WAL with the override). *Correction of the first draft of this spec*, which carried bodies inline in requests because requests pass `CheckControlMessage`: that narrowed the agreed property to "no body in an *unguarded* datagram", and put a worst case of 1128 bytes of bodies against a ~1170-byte floor | operator (bodies on streams, fixed-size marker inline; then approved the store on the `TaskEntry` and the one-bit marker over a separate store with a u32 reference) |
| C7 | **Fail-closed.** A bit whose override is marked conditioned reaches nothing through `inScope` / `authorize` / `scopeSet`; only an object-aware gate that evaluates the condition can pass it. A marker with no readable body (a corrupt WAL record, a client that did not fetch it) is shown and enforced as "reaches nothing", never as unconditioned | operator (fail-closed), this spec (where) |
| C8 | **Actions are defined on the server.** An action is a named command template; a grant names which actions it may run. The runner is not told about actions: the server resolves an invocation to an argv and sends the existing `RunnerExecRunRequest`, so no runner-decoded format changes | operator (server-side, central), this spec (runner unchanged) |
| C9 | **Two condition kinds in this round.** `ActionSet` (a set of action ids) is applicable to `exec_run`; `PortRange` (a list of inclusive port ranges) is applicable to `forward_local` and `forward_remote`. Enrollment is not a condition kind: C1/C2 express it with the ordinary task scope. *Amended 2026-12-22 (§ Amendment: host and port conditions)*: the server holds `ActionSet` and one host and port kind, `host_port_set`; `PortRange` is a spelling of it. *Added the same day* (`2026-12-22-runner-maint-bit-design.md`): `runner_op_set`, for `runner_maint` only. It is the one kind that also adds reach (a runner it names is reached whatever the scope), so C5's containment is checked together with the scope there. *Added 2026-12-23* (`2026-12-23-runner-view-condition-design.md`): `runner_set`, for `runner_view` only; it narrows what is shown and adds no reach | operator (`PortRange` and actions first; enrollment through scope), this spec (which bits) |
| C10 | **An action runs against a task**, the existing `exec_run` target (`ExecRunRequest.task_id`): typically a long-lived task on the host where the command lives. No runner-targeted exec path is added | operator |
| C11 | **An action can be edited, but only by someone who could re-grant every holder of it.** Editing an action changes what every grant naming it runs, which is what `set_caps` does to one task. So an edit is gated as a `set_caps` on each holder would be (`server/set_caps_handler.go`): the operator always; a task only when, for every task holding a grant that names the action, it passes R1 (`regrantReaches`: a strict descendant inside its resume scope) and R2 (its own `exec_run`, with no `ActionSet` condition, reaches every target that holder's `exec_run` override reaches). A schedule whose stored authority names the action also needs what `schedule edit` of that schedule needs. One refusal refuses the whole edit. Deleting an action only narrows (grants naming it fail closed, C7), so it needs `action_admin` alone. *Reversal, twice*: the conversation first said an edit is recomputed under the editor's authority; the first draft then made actions immutable, on the ground that an edit changes what grantees run without any grant changing. That ground was wrong — `set_caps` does exactly that today; what differs is who may do it to whom, which this gate settles | operator (editable, gated like `set_caps`), this spec (R1/R2 per holder, schedules, delete) |
| C12 | **Action parameters are typed, never free text.** A template element is a literal or a parameter reference; a parameter value always becomes one whole argv element. Types: `choice` (one of a fixed list of literals in the definition; a literal may not contain `,`, which `--param` splits on — added 2026-11-27 with the screens spec) and `token` (1–128 bytes of `[0-9A-Za-z._-]`, not starting with `-`). The `token` check is fixed code, not a pattern supplied by anyone. `shell_line` is always 0 and stdin is always `/dev/null` for an action run | this spec; approved by the operator |
| C13 | **Defining, editing and deleting actions needs a new grantable bit, `action_admin`** (scope none); an edit additionally passes C11's per-holder gate. Listing actions needs `action_admin` or `exec_run`. Not operator-only (operator-only is reserved for re-grant authority) | this spec; approved by the operator |
| C14 | **`PortRange` bounds the port only, not the host.** For `forward_local` it bounds `target_port`; for `forward_remote` it bounds `bind_port` (`RegisterPortForwardRequest`, `message.bgn:5286-5294`). An `ip` forward (`forward_link`) is not a `PortRange` bit. Host bounds are left out: `localhost`, `127.0.0.1` and `::1` are one host under three spellings, so a host condition needs a canonicalisation design of its own. *Amended 2026-12-22 (§ Amendment: host and port conditions)*: a forward's host is bounded too, with the canonical forms the runner_admin spec (`2026-12-21-runner-admin-scope-and-host-conditions-design.md`, R6, R13–R15) gave names and addresses | this spec; approved by the operator |
| C16 | **An action id is 16 random bytes (`ActionID`), not a counter.** The action store is its own file, outside the WAL (as the runner-key store is, `server/runnerkeys.go:39-41`), while grants naming action ids are in the WAL. If the file were lost or restored from an older copy, a counter would restart and a new action would take an old id — every grant still naming it would silently run the new command. A random 128-bit id is not re-issued in practice (the same odds TaskID relies on); a grant naming a lost id fails closed (C7). Replaces the `u32` id of the first draft | this spec; approved by the operator |
| C17 | **Code-level shape of actions** (§ Actions): `argv[0]` is always a literal, so no parameter chooses the program; a create and an edit are one request kind, discriminated by a zero id as `OpenInteractiveRequest.resume_task_id` is; an edit names the revision it edits and is refused on a mismatch, so two editors cannot overwrite each other unseen; an action run forces `pty = 0`, `shell_line = 0` and `stdin_enabled = 0`; an invocation does not pin a revision (the exec list records which ran) | this spec; approved by the operator |
| C18 | **The second half of P2 — T placed on an existing runner while its provisioned one boots — is the controller's to prevent, with an existing selector.** The controller creates T pinned to the runner it is about to provision, e.g. `RunnerSelector.by_hostname` naming the hostname it gives the VM; a pinned task waits in the queue until a matching runner appears (G26). No server rule reserves T for its bound key. Accepted: a hostname is the runner's own claim, so a static runner already reporting that name would take T — an accident, which is the threat model (enrollment spec). A server-side reservation was weighed and not taken for now: it needs a task→key index across `Candidates`, the wait reason and the picker, and still leaves the window between creating T and enrolling its key | operator (for now) |
| C15 | **Withdrawn (operator, 2026-11-26).** Was: a size guard on task-control responses, answering `response_too_large` over budget. The guard treats one case of a transport property — a control message is one unacknowledged, unfragmented datagram — while the operator accepts control-message loss for now; and C6 keeps this spec's additions off every inline response, so nothing here needs it. Recorded in `docs/backlog.md` ("An oversized task-control response is dropped every time, silently") with the root-level options | operator |

## Anti-goals

- **A conditioned grant that reads as unconditioned** on any path: a gate that
  forgets the object, a client that did not fetch the body, a WAL record
  missing its body (C7).
- **An action whose meaning changes under an existing grant by someone who
  could not have re-granted that holder** (C11).
- **A bound runner that takes a task outside its binding** (C2), including a
  foreground open.

## Non-goals

- Pillar D itself (provisioner, reclamation, reconciliation).
- Host conditions on forwards (C14; *added 2026-12-22, § Amendment: host and
  port conditions*), path conditions on file transfer, and conditions on any
  bit not listed in C9.
- Tying a runner identity to the key it registers with. `Registry.Add` refuses
  a key mismatch only while the identity's current holder is connected
  (`server/registry.go:204-210`), so a runner using a bound key that knows an
  offline runner's identity can register as it. What it gains is limited by
  the binding (C2) and by the readopt check (§ Bound enrollment); persisting
  identity↔key changes runner registration, the path the harness upgrades
  itself through, and is its own change.
- Pinning a forward's per-connection open to the host and port its
  registration named. Today any holder of the bit may open any port through a
  registration (`server/port_forward.go:41-68` reads `RemotePort` from each
  open, not from the registration); this spec checks the port against a
  `PortRange` condition on each open (§ Grant conditions) and leaves the
  unconditioned behaviour as it is.
- Binding a key to a root instead of a task (a warm pool that serves several
  tasks). It would need a condition-like root set; per-task ephemeral runners
  do not.
- Making the inputs of an action unwritable. An action is only as narrow as the
  files it reads: a grantee that also holds `file_write`, `exec_cowrite` or an
  unconditioned `exec_run` over the same task can change what the command does,
  and so can an agent running in that task. Where the command lives is the
  operator's arrangement; § Surfaces requires the overlap to be shown.

## Approaches

Each row is a choice where more than one way was weighed in the conversation
of 2026-11-26.

| Choice | Considered | Picked, and why |
| --- | --- | --- |
| Where the pillar-D controller sits | in the server (a provisioner the scheduler calls); outside it, holding a credential; a warm pool of idle runners | outside, first — no server change to prototype; the server-side form needs the same binding this spec adds |
| How to narrow enrollment | a new bit for bound enrollment beside `runner_enroll`; scope on `runner_enroll` itself | scope on the existing bit (C1): global already means "every task, including later ones", and the one holder was already global (C3) |
| How attenuation of conditions works | containment (IAM-style); appended caveats (Macaroons / Biscuit) | containment (C5): one value to display, and every condition kind has a cheap containment test once regex and globs are out |
| Where condition bodies live | inline in every format; a separate store with a u32 reference; on the `TaskEntry` with a one-bit marker | the `TaskEntry` (C6): no datagram carries a body, and no separate store with its own lifecycle |
| Where an action is defined | on the runner that runs it; on the server | the server (C8): managed in one place; the server already relays any argv an `exec_run` holder sends, so no new trust |
| What an action runs against | a long-lived task on the host; a new runner-targeted exec | a task (C10): the existing `ExecRunRequest` path |
| Whether an action can change | immutable, re-grant to change; editable, gated like `set_caps` | editable (C11): one edit instead of N re-grants, under the gate a re-grant already has |

## Design

### Bound enrollment (C1–C3)

- `RunnerKeyRecord` gains `BoundTasks` (task ids; empty = unbound), persisted as
  `bound_tasks` (omitted when empty) in the key store's JSON file
  (`server/runnerkeys.go`). Existing files load as unbound.
- `RunnerEnrollRequest` (`message.bgn:3598`) gains `bound_len :u8` and
  `bound :[bound_len]TaskID`, at most 16.
- Gates, all through the caller's `runner_enroll` scope:

  | Verb | Unbound key | Key bound to S |
  | --- | --- | --- |
  | enroll | global scope | every task in S is in scope |
  | unenroll | global scope | every task in S is in scope |
  | kick (names a runner; its key decides) | global scope | every task in S is in scope |
  | keys (list) | listed to global holders | listed when every task in S is in scope |

  Out of reach answers as an unknown key or runner does, not as
  `permission_denied` (no existence oracle; `server/capabilities.go:270-282`).
  `capAuditTable` moves `runner_enroll` from `ScopeNone` to scoped, and the four
  kinds move from `noTarget` to `targetGated` in
  `server/scope_completeness_test.go`.
- Placement: `Registry.Candidates` takes the task id. A runner whose key is
  bound is skipped unless the task id is in its set; an unbound runner is
  unchanged. The registry entry already holds the key it authenticated with
  (`RunnerEntry.Key`, `server/registry.go:72-75`); it also keeps the binding
  read at registration. The five call sites (`server/background_open.go:166`,
  `:212`, `server/scheduler.go:81`, `server/task_handler.go:1890`,
  `server/schedule_handler.go:670`) pass the task id. Where there is none yet
  (a new foreground open, a schedule check at creation), they pass zero, and
  zero matches no binding.
- Readopt: `readoptHeldTasks` (`server/readopt.go:63-81`) also refuses a held
  task that the reporting runner's binding does not name, with its own log
  line. Readopt places tasks without `Candidates`, so the placement rule above
  does not reach it.
- Keeping T off other runners until its own arrives is the controller's
  selector (C18), not a placement rule here.
- A key bound to T gives whoever holds the private half T's prompt and a ticket
  with T's caps. Granting `runner_enroll` over T is therefore a statement that
  the holder may take over T's execution; the bit stays `TierStrong`.

### Grant conditions (C4–C7, C9)

- Wire: `ScopeOverride` takes one bit of `reserved` as `conditioned :u1`. Its
  size does not change. Override masks are pairwise disjoint (comment at
  `message.bgn:5236-5238`), so (task, mask) identifies the override a body
  belongs to.
- Body format, one per conditioned override:

  ```
  enum ConditionKind: action_set, port_range
  format GrantCondition:
      caps :Capability            # the override's mask
      kind :ConditionKind
      match kind:
          action_set => actions :[n ≤ 32]ActionID   # C16
          port_range => ranges  :[n ≤ 8]{lo :u16, hi :u16}
  ```

- Every format that embeds `ScopeOverride` (`grep -n ScopeOverride
  runner/protocol/message.bgn`, 2026-11-26) is one of three kinds:

  | Format | Kind | Change |
  | --- | --- | --- |
  | `OpenInteractiveRequest`, `CredentialIssueRequest`, `CredentialRekeyRequest`, `SetCapsRequest`, `ScheduleSpec` | writes a grant | gains `grant_conditions_stream_id :u64` (0 = no conditions; on the open it sits in `OpenInteractiveExt` behind `grant_conditions_present`); the bodies (`GrantConditions { n ≤ 8, GrantCondition… }`) are read from that stream before the request is processed |
  | `TaskInfo` (in `ListResultBody`), `ScheduleDetail` | read; travels on a stream | gains the bodies |
  | `WhoAmIResponse` | read; inline, unguarded today | marker only; `whoami` on the CLI fetches the caller's own row through a List naming its own task (`ListQuery.task_id`, appended while implementing: a full listing for one row grows with every task the caller may see) to print the bodies |

  A schedule carries its own authority and writes it onto its task at each
  firing (grand design G36, G38), so its conditions are stored and written
  the same way.
- Request path: the client creates a send stream, writes the encoded
  `GrantConditions`, and names it in `grant_conditions_stream_id` — "grant"
  because `OpenInteractiveRequest` already has `conditions` /
  `conditions_present` for a background run's end conditions. The server reads it
  as `readExecBody` reads an exec body (`server/exec_run.go:39`, the stream named
  by `ExecRunRequest.payload_stream_id`). The request is refused whole, and no
  grant is written, when: the stream cannot be read; the body fails to decode
  or exceeds the limits (8 conditions, 32 action ids, 8 port ranges); a
  condition names a mask that is not one of the request's overrides; or an
  override the client marked `conditioned` has no body. A request never
  produces an unconditioned grant in place of a conditioned one it could not
  read. The inline size of the five requests grows by 8 bytes each.
- Storage: the bodies live on the `TaskEntry` beside the overrides and in the
  WAL beside `scope_overrides` (`server/wal.go:76`, `:216`); a schedule's live
  in the schedule store beside its overrides. Old records have no bodies and
  no marker.
- Enforcement: `inScope`, `authorize` and `scopeSet` (`server/capabilities.go`)
  answer "not reached" for a conditioned bit. A new
  `authorizeObject(cid, want, target, obj)` evaluates the condition. It is the
  only way past a conditioned bit, so a gate that does not pass the object
  denies. Every existing gate on a C9 bit, and the object each passes:

  | Gate | Object |
  | --- | --- |
  | `openExecRun` (`server/exec_run.go`) | the invoked action id; a raw argv has none and is refused |
  | `handleExecRunKill` (`server/exec_run.go:422`) | the action id the exec was started with; an exec started from a raw argv is not stoppable through an `ActionSet`-conditioned bit |
  | shared transcripts, `includeShared` (`server/transcript.go:64-65`) | none: a conditioned `exec_run` does not include shared transcripts |
  | `RegisterPortForwardRequest` | `target_port` (local) / `bind_port` (remote), C14 |
  | per-connection `OpenPortForward` (`server/task_handler.go:838-845` → `server/port_forward.go`) | the open's own `RemotePort`. This is where `PortRange` holds for a tcp `-L`: each connection's open names its port (`server/port_forward.go:41-68`), so a check at registration alone would let a holder register an allowed port and open any other |
  | `KillPortForward` (`server/task_handler.go:896-901`) | the registration's port |

  A gate added later on these bits goes through `authorizeObject` or denies.
- Attenuation, in `authority` beside `Attenuate` / `ClampUnder`: a child naming
  no condition for a bit the granter holds conditioned inherits the granter's
  condition. A child naming a condition not contained in the granter's is
  refused, naming the offending bit, as an out-of-reach scope id is. When a
  granter's condition is narrowed (set_caps), descendants are clamped to it, as
  `ClampDescendant` does for scope. An unconditioned bit contains every
  condition.

### Actions (C8, C10–C13, C16, C17)

#### Wire (`runner/protocol/message.bgn`)

```
format ActionID:
    id :[16]u8                         # random (C16); all-zero = "new" in ActionPut

enum ActionParamType:
    :u8
    choice = 1                         # one of the definition's literals
    token  = 2                         # 1-128 bytes of [0-9A-Za-z._-], no leading '-'

format ActionLiteral:                  # one argv element, as written
    len   :u16                         # 1..4096
    bytes :[len]u8                     # no NUL

format ActionParam:
    name_len :u8
    name     :[name_len]u8             # [a-z][a-z0-9_]{0,31}, unique in the definition
    type     :ActionParamType
    match type:
        ActionParamType.choice => choices_len :u8                    # 1..32, each ≤ 255 bytes
                                  choices :[choices_len]ActionLiteral # (ActionValue.len is u8; added while planning)
        ActionParamType.token  => ..

enum ActionElementKind:
    :u8
    literal = 1
    param   = 2

format ActionElement:
    kind :ActionElementKind
    match kind:
        ActionElementKind.literal => literal :ActionLiteral
        ActionElementKind.param   => param_index :u8                 # into params

format ActionDefinition:               # what a client writes
    name_len        :u8
    name            :[name_len]u8      # [a-z0-9][a-z0-9._-]{0,63}, unique across the store
    params_len      :u8                # 0..16
    params          :[params_len]ActionParam
    template_len    :u8                # 1..64
    template        :[template_len]ActionElement   # [0] is a literal (C17)
    description_len :u16
    description     :[description_len]u8           # 0..1024, display only

format ActionRecord:                   # what the server reports
    id            :ActionID
    revision      :u32                 # 1 at create, +1 per edit
    definition    :ActionDefinition
    created_at_ms :u64
    edited_at_ms  :u64                 # = created_at_ms until the first edit
    created_by_len :u8
    created_by     :[created_by_len]u8 # "operator" | "task:<32 hex>", as RunnerKeyRecord.EnrolledBy
    edited_by_len  :u8
    edited_by      :[edited_by_len]u8

format ActionValue:                    # one parameter value at invocation
    len   :u8
    bytes :[len]u8

format ActionInvocation:
    id         :ActionID
    values_len :u8
    values     :[values_len]ActionValue    # one per param, in params order
```

`TaskControlKind` gains `action_put`, `action_remove`, `action_list`
(appended), with these arms:

```
format ActionPutRequest:
    id                :ActionID        # zero = create
    expect_revision   :u32             # edit: must equal the current revision; create: 0
    payload_stream_id :u64             # client send stream carrying one ActionDefinition

enum ActionStatus:
    :u8
    ok
    not_found              # unknown id, or one the caller may not see
    invalid_definition     # message says which rule
    name_taken
    stale_revision         # edit: expect_revision is not current
    holders_unreachable    # edit: C11 refused; holders_refused says how many
    body_too_large
    bad_body

format ActionPutResponse:
    status          :ActionStatus
    id              :ActionID          # the new or edited action on ok
    revision        :u32
    holders_refused :u32               # holders_unreachable only
    message_len     :u16
    message         :[message_len]u8

format ActionRemoveRequest:
    id :ActionID

format ActionRemoveResponse:
    status :ActionStatus

format ActionListRequest:
    reserved :u8

format ActionListResponse:
    status    :ActionStatus
    stream_id :u64                     # server send stream carrying ActionListBody

format ActionListBody:
    actions_len :u16
    actions     :[actions_len]ActionRecord
```

`ExecRunBody` appends `action_present :u1`, `reserved :u7` and, when set,
`action :ActionInvocation`; `argv` must then be empty. `ExecRunInfo` appends
`action_present :u1` and, when set, `action_id :ActionID`,
`action_revision :u32` and the action's name. `Capability` gains
`action_admin = 0x100000000`, and `all` widens to `0x1ffffffff` (operators get
`Capability_All` from `callerCaps`, so a narrower `all` would deny the operator
the new bit; the comment above `all` already says so).

#### Shared validation (`actiondef/`, a new package)

Pure functions, imported by `server`, `cli` and the wasm build so that a client
can refuse a bad definition before sending it and the server applies the same
rule:

```go
// Validate reports the first rule def breaks (C12, C17, the limits above).
func Validate(def *protocol.ActionDefinition) error

// Resolve checks values against def's params and returns the argv:
// literals as written, each param element replaced by its value as ONE element.
func Resolve(def *protocol.ActionDefinition, values []protocol.ActionValue) ([]string, error)

// ValidToken is the token rule; fixed code, no pattern from any caller.
func ValidToken(v []byte) bool

// ParseTemplate turns CLI words into elements:
//   - a word that is exactly "{name}" for a declared param is a reference;
//   - a word starting with "\{" is a literal with that backslash dropped;
//   - a word that contains "{name}" for a declared param anywhere else (e.g.
//     "--env={env}") is refused: there is no partial substitution, and
//     passing it through as a literal would surprise whoever wrote it;
//   - a word that is exactly "{name}" with a param-shaped name no param
//     declares is refused too (added in the final review: an edit replaces
//     the params whole, so a forgotten --param stored it as a literal and
//     every grantee's value for it failed, with nobody told); "\{name}" is
//     the literal;
//   - every other word is a literal.
func ParseTemplate(words []string, params []protocol.ActionParam) ([]protocol.ActionElement, error)
```

#### Server

- `server/actions.go`: `ActionStore`, the sibling of `RunnerKeyStore` —
  `<data-dir>/actions.json`, `sync.Mutex`, `map[[16]byte]ActionRecord`,
  `LoadActionStore` (a file that does not parse is an error),
  `Put` / `Remove` / `Get` / `List`, `saveLocked` writing a temp file and
  renaming it, as `RunnerKeyStore.saveLocked` does. Persisted as native JSON
  fields (name, params, template, …), not as encoded wire bytes, so a later
  `.bgn` change does not reinterpret the file.
- `server/action_handler.go`: `handleActionPut`, `handleActionRemove`,
  `handleActionList`. `action_put` with a non-zero id collects the holders —
  every task in the task store, whatever its status (a finished task can be
  resumed with its recorded caps), and every schedule in the schedule store,
  whose stored conditions name the id — applies C11 to each before writing,
  then bumps the revision. An editor that is itself a holder is refused, as
  `regrantReaches` refuses a caller's own task
  (`server/set_caps_handler.go:168-175`): editing an action you hold would
  change your own authority. Pruned tasks are not holders; a task `restore`
  brings back keeps the conditions it was pruned with and runs whatever
  revision is current then. That gap in C11 is accepted: a restore is an
  operator act on named ids.
- `authority/need.go`: `action_put` and `action_remove` →
  `Capability_ActionAdmin` (central); `action_list` →
  `AnyOf: ActionAdmin | ExecRun`. `server/scope_completeness_test.go`: all
  three `noTarget`.
- `server/exec_run.go` `openExecRun`: when `action_present`, look the action up
  (missing → `no_such_action`; `not_found` reads as "no such task" to every
  client — changed while planning), `actiondef.Resolve` (values that do not
  fit → `bad_action_values`), gate with
  `authorizeObject(cid, exec_run, task, action id)`, force the C17 flags, and
  continue with the resolved argv; record id, revision and name on the
  `execRun`. A raw argv against an `ActionSet`-conditioned `exec_run` fails the
  same gate.

#### CLI (rows in `cli/verb/table.go`, so TUI cmdline and WebUI get them)

```
harness-cli action new  --name deploy [--description TEXT] \
    [--param env=choice:staging,prod] [--param ref=token] -- ./deploy.sh --env {env} --ref {ref}
harness-cli action edit <id|name> --revision N [same flags] -- <template words>
harness-cli action rm   <id|name>
harness-cli action ls   [--json]
harness-cli exec <task> --action <id|name> [--value env=prod --value ref=v1.2]
```

A name resolves to an id client-side through `action_list`; every wire request
carries the id.

## Surfaces

Every new input and display goes on the CLI, TUI and WebUI; walk
`surface-parity-checklist` items 1–39 for:

- the `--bind` task list on enroll, and the binding in `runner keys` and the
  runners view;
- conditions on spawn, set_caps and credential issue, and their display beside
  `scope_by_cap` everywhere caps are shown (marker + body; "conditioned,
  body unknown" when only the marker is available);
- the action verbs and the action variant of exec;
- a warning wherever a grant is shown that holds an `ActionSet`-conditioned
  `exec_run` together with `file_write`, `exec_cowrite` or unconditioned
  `exec_run` over an overlapping target (Non-goals, last bullet).

## Wire and disk

Appended fields and arms only: `ScopeOverride.conditioned`,
`grant_conditions_stream_id` on the five grant-writing formats, `GrantCondition`
lists on `TaskInfo` and `ScheduleDetail` (both already on streams),
`bad_grant_conditions` on the open, credential, set_caps and schedule statuses,
`outside_condition` on `OpenPortForwardStatus` and `KillPortForwardStatus` (a
port outside a `PortRange` on a target in reach: neither `no_such_task` nor a
`permission_denied` naming a bit the caller holds is true of it — added while
implementing),
`ListQuery.task_id` (a List naming one task, for `whoami`'s own row — added
while implementing),
`RunnerEnrollRequest.bound`, and — added while planning, so the binding can be
shown and an unenroll's printed restore carries it — `bound` on `RunnerKeyRow`,
`RunnerUnenrollBody` and `RunnerInfo`, with `out_of_reach`, `binding_differs`
and `bad_binding` on `RunnerKeyStatus`,
`ExecRunBody`'s action variant, the action verbs, and — added while planning —
`no_such_action` and `outside_condition` on `ExecRunStatus` (an action the
server does not hold; an object outside the grant condition on a target in
reach — neither is `not_found`, which names the task); and — added while
implementing — `internal_error` on `ActionStatus` (the action store could not
be written), `bad_action_values` on `ExecRunStatus` (values that no longer fit
the action's params: an edit landed between the client's read and the run,
since the client checks values against the definition it read; added after
the final review — `bad_body` named it as a body the server could not read),
and `action_overlap :Capability` on `TaskInfo` and
`WhoAmIResponse`: the § Surfaces overlap warning, computed by the server,
which holds the task tree a client listing one row (`whoami`) does not — and,
after the final review, on `ScheduleDetail`, over the task each firing runs as
(the bound or pre-chosen task id). The
WAL gains condition bodies; the key store gains `bound_tasks`; the action store
is new. Run `scripts/wire-skew-check.sh`. `RunnerHello` and every
runner-decoded format are unchanged (C8), so a runner does not need a restart.
Runner registration is the path the harness upgrades itself through (Pitfall 10).
Enrollment changes only its client→server request, and an old key-store file
loads as unbound, so no transition window is needed.

## Testing

- C1/C2: a holder scoped to `ids:[T]` enrolls a key bound to T, and is refused
  an unbound key and a key bound to U, with the unknown-key answer. A global
  holder enrolls unbound. Unenroll, kick and keys follow the C1 table.
- C2 placement: a runner with a key bound to T is not a candidate for queued
  U on the same repo, nor for a foreground open; it is for T. With an unbound
  runner and a bound runner both connected, U goes to the unbound one.
- C5: refused when the child's `ActionSet` is not a subset or its `PortRange`
  is wider; inherited when the child names none; clamped when the granter is
  narrowed.
- C7: for each of `inScope`, `authorize` and `scopeSet`, a conditioned bit
  reaches nothing. A WAL record with the marker and no body replays as reaching
  nothing.
- C12: `token` refuses a leading `-`, an empty value, 129 bytes, and a byte
  outside the class; `choice` refuses a value not in the list; a parameter
  value is one argv element even when it contains a space.
- C11: an edit by the operator succeeds; by a task that `regrantReaches`
  every holder and whose unconditioned `exec_run` covers their targets,
  succeeds; with one holder outside its resume scope (R1), or one holder whose
  `exec_run` target its own `exec_run` does not reach (R2), or a holding
  schedule it may not `schedule edit`, is refused and changes nothing. After an
  edit, a holder's next run uses the new template. Deleting an action makes
  `exec_run` of it refused for a grantee that could run it before.
- C7 object gates: for an `ActionSet`-conditioned `exec_run`, kill of an exec
  started with an allowed action succeeds and of a raw-argv exec is refused;
  shared transcripts are not included. For a `PortRange`-conditioned
  `forward_local`, a per-connection open to a port outside the range is
  refused even when the registration named an allowed port.
- Readopt: a runner with a key bound to T that reports a held task U is refused
  U and keeps T.
- C11 holders: an edit is refused when a finished task holds the action and
  the editor cannot re-grant it, and when the editor itself holds it.
- C6 request path: for each of the five grant-writing requests, an unreadable
  conditions stream, an undecodable or over-limit body, a body naming a mask
  that is not an override, and a `conditioned` override with no body are each
  refused, and the task / credential / schedule is unchanged afterwards.
- Dummy-harness E2E: issue a credential holding `runner_enroll` over one task T;
  from it, enroll a key bound to T; start a runner with that key; see T placed
  on it and another background task for the same repo not placed; run an
  action through `exec` with an `ActionSet` grant and see a raw argv refused.

## Amendment: host and port conditions (2026-12-22)

Amends C9 and C14 and removes "host conditions on forwards" from the
Non-goals. Line references are to `main` at `6eca8ac6`.

### Problem

- A `forward_local` grant bounded with `ports:5432` lets its holder reach port
  5432 on every host the runner can reach, not the one database it was given
  for: the runner connects to whatever host the `-L` spec names
  (`RegisterPortForwardRequest.target_host`, and `OpenPortForward.remote_host`
  on each connection).
- A `forward_remote` grant bounded with `ports:9000` lets its holder listen on
  every interface of the runner's host (`-R 0.0.0.0:9000:…`), where the grant
  was meant for a loopback listener.
- `host_set` (runner_admin spec, R3) bounds hosts and ports as a product:
  `hosts:a,b+ports:80,5432` admits `a:5432` and `b:80` as well. "a on 80 and b
  on 5432, nothing else" cannot be written.

### Decisions

**operator** = chosen by the operator in the issue this amendment carries out
(2026-12-22). **this spec** = the author chose it while writing; those rows
are the ones to check.

| # | Decision | Decided by |
| --- | --- | --- |
| H1 | **A new condition kind, `host_port_set` (`ConditionKind` 4): a list of pairs, each one host entry and the port spans that go with it.** An object is admitted when one pair's host admits its host and one of that pair's spans holds its port. Applicable to `forward_local`, `forward_remote` and `runner_admin`, in any combination on one override | operator (the kind, pairs, the three bits), this spec (one override may mix them) |
| H2 | **Host entries are `host_set`'s**: an exact name, `.DOMAIN`, an address or a CIDR range, in the canonical forms of the runner_admin spec (R5, R6, R14, R15). A name is never resolved; a name entry admits no address and an address entry no name (R13) | operator |
| H3 | **What is compared.** `forward_local`: the host and port the runner connects to — the registration's `target_host` / `target_port`, and each open's `remote_host` / `remote_port`, as text. `forward_remote`: the address and port the runner listens on, `bind_addr` / `bind_port`; an empty `bind_addr` is compared as `127.0.0.1`, which is what the runner binds for it (`runner/port_forward.go:175`, `runner/forward_datagram.go:583`). `runner_admin`: each dial-record candidate, as before. `KillPortForward` and the forward list compare the registration's pair. The server does every comparison; no runner-decoded format changes | operator (which fields, server-side only), this spec (kill and list, by the rule of § Grant conditions that every gate on a conditioned bit passes the object) |
| H4 | **The server holds one host and port kind.** `port_range` and `host_set` are spellings: `ports:S` is the pair (`*`, S); `hosts:E1,E2+ports:S` is the pairs (E1, S), (E2, S), and without `+ports:` each entry takes every port. A request or a stored record of kind 2 or 3 is converted when it is read (`authority.NewCondition`), and what the server sends and stores afterwards is kind 4. `actions:` is unchanged | operator (subsume both; old records still replay), this spec (convert on read, emit only kind 4) |
| H5 | **`*` as a host means the host is not looked at.** It admits every name, every address, and every host text no other entry can admit — one with a zone, a numeric last label, a character outside a host name, or no host at all. This is exactly what `ports:` admitted before, so the conversion in H4 changes no existing grant. In containment `*` contains every entry and no entry contains `*`; `.` (a suffix of everything) is not an entry, since it would admit names only and read as "every host" | this spec |
| H6 | **Every port is the span 0–65535, written `*`.** A pair with no spans admits nothing and is dropped when a condition is built; a condition with no pairs admits nothing (C7). An absent list never means "all": `host_set`'s "no spans = every port" exists only in the conversion of H4. Port 0 can be written only as part of `*`, as `ports:0` was already refused | this spec |
| H7 | **Grammar: `to:HOST:SPAN[,HOST:SPAN…]`**, one host and one port or range per item, so an item holds no `,` and a list splits on it. The host ends at the item's last `:`; an address holding `:` goes in brackets (`[::1]:22`, `[2001:db8::/32]:22`). `ports:` and `hosts:…+ports:…` stay as short spellings of the same kind. The decision's sketch `to:ENTRY:P[-Q][,…]` left open whether a `,` continues the port list or starts an entry; one span per item answers it without a second separator | operator (`to:`, entry and port syntax, the two short spellings kept), this spec (one span per item) |
| H8 | **Two printed forms.** `Label` — every listing and the confirmation of a grant — prints the shortest spelling that says the same thing: `ports:` when the only host is `*`, `hosts:…[+ports:…]` when every pair has the same spans, else `to:`. `Spec` always prints `to:`; forms that load a condition into controls are handed that one (`cli.GrantConditionSpecs`). Both parse back to the same condition | this spec |
| H9 | **Limits: 8 pairs, 8 spans in each**, refused beyond that, in a request and in a stored record alike. Largest body: 8 × (1 + 254 + 1 + 8 × 4) bytes. Bodies travel on streams (C6), so no datagram grows | this spec |
| H10 | **Containment and intersection work per pair.** A pair of the child is contained when its spans lie inside the union of the spans of the granter's pairs whose host contains its host. That is exact except where a child's range is covered only by several of the granter's ranges together (`10.0.0.0/23` under `10.0.0.0/24` and `10.0.1.0/24`): refused, which narrows and never widens. The intersection is, for each pair of pairs whose hosts are comparable, the narrower host with the spans' overlap | this spec |
| H11 | **Resolved addresses are still not checked** (R8): a name is compared as text on the server, and the runner resolves it. A grant that names `db.internal` is as narrow as that name's resolution on the runner's host. To bound by address, grant addresses — the holder then has to write the address, since `localhost` is not `127.0.0.1` here | operator (names never resolved) |

### Framing, checked

- *Is a text comparison of an unresolved name worth having?* It is the same
  trade R8 made for `runner_admin`: abusing the grant then needs the grant AND
  control of what the name resolves to on the runner's host. For forwards the
  common targets (`localhost`, a service name on the runner's network) are
  resolved from the runner's own configuration, which a forward holder does not
  write through the forward.
- *Does the registration's host matter for a tcp `-L`, when each open names its
  own?* Both are compared (H3): the open is what the runner dials; the
  registration is what `forward ls` and `forward kill` go by.
- *`forward_remote`'s other end* — the address the operator's client connects
  to on its own side — is not bounded: it is chosen by, and reaches only, the
  machine of whoever opened the forward.
- *One kind or three?* Keeping `port_range` and `host_set` beside the new kind
  would leave containment to define across kinds (is `ports:80` inside
  `to:*:80`?). With one kind there is one relation.

### Wire and disk

Appended only (`runner/protocol/message.bgn`): `ConditionKind.host_port_set =
4`, `HostPorts { host :HostEntry, spans }`, `HostPortSetCondition { pairs }`
and its arm in `GrantCondition`. No runner decodes any of them; only the
server needs a restart. Run `scripts/wire-skew-check.sh`.

`WALCondition` (`server/wal.go`) gains `pairs: [{host, spans}]`. The task WAL
and the schedule store both hold conditions in that JSON form, not as wire
bytes.

| Record | Read by | Result |
| --- | --- | --- |
| kind 2 (`spans`) or kind 3 (`hosts`, `spans`), written before this change | this server | converted (H4); written back as kind 4 the next time the record is written |
| kind 4 | a server from before this change | `NewCondition` refuses the kind, so the condition is held as kind 0 and reaches nothing (C7); it does not widen |
| kind 4 with a pair that does not canonicalise, or over H9's limits | this server | kind 0, reaches nothing |

A client built before this change (harness-cli, the TUI, the WebUI's wasm)
cannot decode a listing once any task it can see holds a host and port
condition, old spelling included, because the server now sends kind 4 for all
of them (`GrantCondition`'s unknown arm is an error): rebuild the clients with
the server. A request from such a client still works (kinds 2 and 3 are
decoded and converted).

Going back to a server from before this change leaves every condition written
since as kind 0: those grants reach nothing until re-granted.

### Surfaces

`to:` wherever a condition is written — CLI (`cli/verb/grant_condition.go`),
the TUI authority picker (one typed row for an override of these three bits),
the WebUI (old page: one typed field; new page and its scoped approval: item
chips with a host field and a port field) — and `Label` wherever one is shown.
The refusal text of a forward names the host and which side is compared.

### Not done

- `caps what-if --grant-condition` (asking what a condition would admit before
  granting it).
- The address check on resolution (H11, R8).
- A product spelling inside `to:` (`to:a,b:80,443`). `hosts:a,b+ports:80,443`
  already writes it.
- `forward_link`: an ip forward has no host and port to compare, and takes no
  condition.
- A clamp's result is not held to H9. Intersecting two conditions of 8 pairs
  can yield more than 8 (each `*` pair against the other side's seven named
  ones). The running server enforces the result as computed; replayed from the
  WAL it is over the limit and reaches nothing. Closed both times, but not the
  same grant before and after a restart. The old kinds' intersections could
  exceed their limits in the same way.
- A `-R` bind of `::` under an entry that admits it (`[::/0]`, `[::]`): on a
  dual-stack host the runner's listener may accept IPv4 as well, which no
  IPv4 entry was asked about. Not checked on the hosts in use.

### Testing

- `authority`: pairs are not a product; `*` against names, addresses and
  non-canonical hosts; the conversion of kinds 2 and 3; containment and
  intersection per pair, the split-range case included; limits; both printed
  forms parsing back.
- Server gates, a refusal and an allowed case side by side: a tcp `-L` open to
  a host outside and inside the condition; a registration's host; `-R` on
  every interface, on an address inside the condition, and with no address
  given; kill by the registration's pair; `ports:` still admitting every host
  text.
- WAL replay of records of kinds 2, 3 and 4, an unknown kind, and a bad pair;
  the schedule store's v1 fixture (a kind 2 record).
- `scripts/verify_authz`, group `forward-host`: each refusal above with its
  allowed case, through the real binaries. Negative control: with
  `authority.hostEntryAdmits` admitting every host,
  `forward-host/local-wrong-host` goes red.
- The forward list (`gate.ForwardListed`) and a dial candidate
  (`dialCandidateObject`) against pairs.

## Amendment: a written scope against the condition the task holds (2026-12-24)

C5 compares a child's condition with its granter's for the same bit. A re-grant
(`caps set`, a resume with `--scope`) keeps bits the granter does not hold, and
for those there was nothing to compare with: a scope written without the
recorded condition dropped it, and the task's authority widened.

- **Refused** (operator, 2026-12-24): on a bit the task keeps and the granter
  could not grant, a condition not contained in the recorded one
  (`Granter.RefuseWidenedConditions`). The message names the bit and both
  conditions.
- **Warned** (operator, 2026-12-24): a condition the write narrows and the
  granter could not put back (`Granter.Unrestorable`) is applied, and named in
  `SetCapsResponse.message` or `OpenInteractiveResponse.error_msg` on an ok
  answer. A cascade's narrowings are included.
- "Could not grant" is not holding the bit OR not being allowed to delegate it
  (this spec): a delegation bound that refuses the bit itself must not let its
  condition be widened. A bit the granter may grant stays with C5, since the
  granter could write that bit without the recorded condition anyway.
- `caps what-if` made by a task asks the same two functions. The operator (a nil
  granter) is refused and warned of nothing.
- Rejected: carrying the recorded condition over without a word. What is stored
  would differ from what was asked.

Not covered:

- ~~The RANGE of such a bit.~~ Covered since 2026-12-25 (§ Amendment: a written
  scope against the range the task holds).
- A condition on a bit the task does not hold now (an inert override) may be
  dropped; a later grant of that bit alone then finds no condition.
- The warning on the re-grants that write both halves: `credential rekey`,
  `caps approve` made by a task, `schedule new --task`, `schedule edit`, and
  `issue decide` onto a task. They grant only bits the granter may grant, so
  nothing is refused there beyond the bit itself, but a condition the task
  inherits from the granter's own is not announced.
- The comparison is with the condition read just before the write, not under one
  lock with it: a condition the operator adds in between is overwritten.

## Amendment: a written scope against the range the task holds (2026-12-25)

The amendment above compared the condition on a kept bit, not its range: which
tasks the bit reaches. A granter holding `resume` alone could put a child's
`forward_local`, given over the child itself (`none`), over the child's subtree
or over the granter's own id, up to the granter's own scope and
`--delegate-scope`.

- **Refused** (the decision on the issue, 2026-12-25): on a bit the task keeps
  and the granter could not grant, a range not inside the recorded one. One
  judgement answers for both: `Granter.RefuseWidened`, which replaces
  `RefuseWidenedConditions`, called by the server's `grantFor` and by
  `caps what-if`. The message names the bit and both ranges as `--scope-for`
  takes them, conditions and ranges in one message. The cost: a granter that
  rewrites a scope repeats the `--scope-for` of such bits, or leaves `--scope`
  out.
- **Warned** (same): a range the write narrows and the granter could not put
  back (`Granter.Unrestorable`), through the channels of the amendment above.
  "Could put back" asks the checks a grant passes, for that bit alone, so it
  includes the granter's reach and its delegation bound.
- **What is compared** (this spec): the resolved target sets on the tree as it
  is now (`ActionSet`), and the ranks. The sets alone would let `none` become
  `subtree` on a task with no descendants yet; the text alone would refuse an id
  the subtree already holds. As at a spawn, an id is judged once, on the
  present tree.
- **A bit no task scope bounds has no range** (this spec): `spawn`,
  `board_send`, `notify` and the rest of `authority.UnscopedCaps`. A scope
  written for one changes nothing it reaches, so it is neither refused nor
  warned of. The set was in `cli/verb`, which now reads it from `authority`.
- **Each bit is compared by its own range only** (this spec).
- **`forward tap`, `exec tap` and `forward kill` ask only the range of their own
  bit, and its condition** (operator, 2026-12-25). They also asked that the
  caller see the task, so a `forward_tap` over `subtree` under a visibility of
  `none` was refused, and a granter holding no `forward_tap` made it usable by
  writing a wider visibility, with no warning. Now such a grant works from the
  start and a visibility changes nothing about it. This replaces the visibility
  gate of the `forward tap` (2026-08-29) and `exec tap` (2026-10-09) designs and
  "visibility first" of `KillPortForward` in the cap-need table (2026-11-22).
  - A target out of that range, or a bit not held, answers what an id that
    names nothing answers: ids are consecutive, so another answer would list the
    live ones. For `forward kill` this replaces a `permission denied` naming the
    bit, which a caller got for a forward of a task it saw; such a refusal is
    therefore no longer put on the caps-request list. The taps' own bits are
    checked before the id is looked up, so lacking one is still `permission
    denied`, whatever the id.
  - A forward in range but outside the bit's condition still answers
    `outside_condition`.
  - The cost: a grant already recorded with a range wider than its holder's
    visibility becomes usable when the server is updated, with nothing written.
- **Two operations still ask more than their bit's range.** `caps set-parent`
  finds its target among the tasks the caller sees, so widening a child's
  visibility can make a `reparent` the operator gave it usable, over the range
  given and no further: observed 2026-12-25, not decided. A resize happens
  inside an attach, so `exec_resize` reaches a session only where an attach bit
  does too, and that is the specification. The `kept-visibility` group of
  `scripts/verify_authz` checks all five.
- The operator is refused and warned of nothing. A cascade only narrows, so it
  is warned of and never refused below the target.

Not covered: the other items under "Not covered" above; and visibility itself,
which is no capability. A granter may still raise what its child sees up to what
it sees itself, whatever the operator had set.

## Amendment: an override row's condition and its capabilities (2026-12-25)

The TUI's authority picker and the WebUI's override rows (old and new page)
dropped a row's condition when a capability the condition does not apply to was
added, without a word. Applied, the task held every capability of the row
unconditioned: `forward_local=to:db.internal:5432` with `forward_link` added
became both bits with no condition, seen on all three.

- **Refused** (the decision on the issue, 2026-12-25): a capability edit that leaves the row with
  a capability and would lose its condition is not made, and the row says why.
  The cost is one more step where dropping the condition is what is wanted.
- Rejected: allowing it with a warning and a confirmation before applying. A
  confirmation read past still widens.
- A row with no condition, a bit of the same condition kind, emptying the row
  and removing it are as before. Clearing the condition is the operator's own
  edit and is not asked about.
- Taking a bit out never loses a condition while a bit is left: each kind's
  bits (`ApplicableBits`) admit every non-empty subset. The rule is written on
  the result, not on the direction, so it would hold if that changed.
- Behind the refusal, the WebUI rows no longer clear the condition of a row that
  still has a capability. One that slipped through would be sent with a
  condition the parser refuses, not without one.
- The approval screens: the TUI's (`J`, `s` / `S`) is the same picker and
  refuses the same way. The new WebUI page's takes its bits as given and cannot
  edit them, so it has no such edit; the old page has none.
