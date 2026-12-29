# Shared start parameters: `GrantBlock` and `RunOptions` — Design

Date: 2026-12-30. References are to `main` at `6eab7e8b`.

Status: accepted by the operator and implemented, 2026-12-30. The decisions in
§3 are the author's, accepted as a whole.

## 1. Problem

The parameters a task is started with are written out separately in each request
that carries them (`runner/protocol/message.bgn`).

**Authority** (caps, scope, overrides, delegation bound, spawn limits, and the
stream with the grant conditions) is in six formats:

| Format | How a field says "not named" |
| --- | --- |
| `OpenInteractiveRequest` | value always sent; a bit, read only on a resume, says whether to write it. The caps bit is called `resume_caps_override`, the conditions stream is in `OpenInteractiveExt` |
| `ScheduleSpec` | value sent only with its bit |
| `IssueDecideRequest` | value sent only with its bit |
| `SetCapsRequest` | value always sent, with a bit |
| `CredentialRekeyRequest` | value always sent, with a bit |
| `CredentialIssueRequest` | value always sent, no bit |

**Run options** (kind, size, record, pty, layout, and the five background
conditions) are in three:

| Format | Where they are |
| --- | --- |
| `OpenInteractiveRequest` | conditions as one `BackgroundConditions` block, record / pty / layout in `OpenInteractiveExt`, size only when `detached`, kind always |
| `ScheduleSpec` | one bit and one value each |
| `IssueDecideRequest` | one bit and one value each, in another order, in a second run of flags |

The Go code repeats the split:

- five functions turn a request into the server's `grantRequest`:
  `openGrantRequest`, `specGrantRequest`, `issueGrantRequest`,
  `rekeyGrantRequest`, `setCapsGrantRequest`;
- `setCapsScheduleEdit` copies the authority of a `SetCapsRequest` into a
  `ScheduleSpec` field by field;
- the clients fill the fields in `buildOpenInteractiveRequest`,
  `buildScheduleSpec`, `issueDecideRequest`, `SetCapsWith` and the credential
  builder;
- `authority/need.go` has one accessor per request for the same question
  (`OpenAsksRecord`, `SpecAsksRecord`, `IssueDecideAsksRecord`; `OpenLayout`,
  `SpecLayout`).

A new authority field or run option therefore has to be added to each of these
by hand. Nothing fails when one is missed.

### Goals

1. Each authority field and each run option is declared once for all requests.
2. One function reads the authority, and one writes it.
3. What every command does today stays the same, including what it does with an
   option that was not given.

### Non-goals

- **Giving every path the same defaults.** They differ on purpose (§5). Only the
  encoding becomes common.
- **The formats that report a value**: `TaskInfo`, `WhoAmIResponse`,
  `ScheduleDetail`. They hold an authority that exists, so "not named" has no
  meaning there.
- **`SessionModeRequest`.** It carries only `BackgroundConditions`, and a switch
  to background replaces all of them at once.
- **Agent, agent args, runner, prompt, resumed task.** Each is one field, and an
  issue's decide reads some of them against the issue's own values.
- New options, new capabilities, or a change to any screen or flag.

### Anti-goals

The change has failed, even with every test green, if:

- a resume, a schedule edit, a re-key or a `caps set` writes a part of the
  authority the caller did not name;
- a request from an older client is read as a different authority than it asked
  for;
- a request that is refused today is accepted.

## 2. The formats

```
# The authority a request asks for. Each part is on the wire only when named;
# what an absent part means belongs to the request that embeds this block.
format GrantBlock:
    caps_present              :u1
    scope_present             :u1   # gates scope AND overrides
    delegate_caps_present     :u1
    delegate_scope_present    :u1
    spawn_depth_present       :u1
    max_descendants_present   :u1
    conditions_stream_present :u1   # needs scope_present
    reserved                  :u1
    if caps_present == 1:
        caps :Capability
    if scope_present == 1:
        scope :TaskScope
        overrides_len :u8
        overrides :[overrides_len]ScopeOverride
    if delegate_caps_present == 1:
        delegate_caps :Capability
    if delegate_scope_present == 1:
        delegate_scope :TaskScope
    if spawn_depth_present == 1:
        spawn_depth :SpawnLimit
    if max_descendants_present == 1:
        max_descendants :SpawnLimit
    if conditions_stream_present == 1:
        grant_conditions_stream_id :u64

# How a run is started and when it ends. Same rule as GrantBlock.
format RunOptions:
    kind_present          :u1
    size_present          :u1
    record_set            :u1
    record                :u1   # meaningful only with record_set == 1
    pty_set               :u1
    pty                   :u1   # meaningful only with pty_set == 1
    layout_present        :u1
    deadline_present      :u1
    quiet_present         :u1
    blocked_present       :u1
    queue_timeout_present :u1
    turn_end_present      :u1
    reserved              :u4
    if kind_present == 1:
        kind :TaskKind
    if size_present == 1:
        initial_rows :u16
        initial_cols :u16
    if layout_present == 1:
        layout :OpenLayout
    if deadline_present == 1:
        deadline_ms :u64
    if quiet_present == 1:
        quiet_ms :u64
    if blocked_present == 1:
        blocked_ms :u64
    if queue_timeout_present == 1:
        queue_timeout_ms :u64
    if turn_end_present == 1:
        turn_end :TurnEndSignal
```

The requests embed them and drop their own copies:

| Request | `grant :GrantBlock` | `run :RunOptions` | Keeps |
| --- | --- | --- | --- |
| `OpenInteractiveRequest` | yes | yes | repo, runner, agent, args, resume fields, x11, `detached`, run mode, prompt stream |
| `ScheduleSpec` | yes | yes | cron, zone, repo, task, agent, runner, args, `resume_conversation`, prompt stream |
| `IssueDecideRequest` | yes | yes | issue id, proposal, drop, deliver, seen, task, agent, args, runner, body stream |
| `SetCapsRequest` | yes | no | task, cascade, `keep_conns`, `schedule_write` |
| `CredentialIssueRequest` | yes | no | key, ttl, name, `user`, `no_key` |
| `CredentialRekeyRequest` | yes | no | task, key, ttl |

`OpenInteractiveExt` is removed: everything in it moves into the two blocks.
`BackgroundConditions` stays for `SessionModeRequest` and the reporting formats.

## 3. Decisions

| # | Decision | Reason |
| --- | --- | --- |
| P1 | One presence bit per part, everywhere | A schedule edit, a re-key and a `caps set` need "not named" as an answer separate from zero. The formats without that can be written in this one; the reverse is not true |
| P2 | Two blocks, not one | Three of the six requests start no run |
| P3 | All six requests change in one landing | A landing with some of them moved leaves two encodings and both sets of converters |
| P4 | The seven request kinds get new numbers; the old numbers are retired | §4 |
| P5 | The new kinds keep the names (`open_interactive`, …); the old numbers become `retired_…` | `caps_request_store.go` stores a refused request's kind by name, so its file stays readable |
| P6 | Absent means what §5 says, decided by the handler, not in the format | The defaults differ between paths |
| P7 | No reader for the old layout | None of the seven kinds is the handshake or runner registration, the only paths that keep an old shape for a while |

### Alternatives not taken

- **Share only the Go code.** No wire change, but the schema still declares each
  field up to six times, and the five converters remain as adapters.
- **Share only the authority.** Leaves the three copies of the run options, and
  costs a second wire change to the same three requests later.
- **A block holding every value unconditionally plus "write" bits**, as an open
  does today. It sends values that are not to be used, which a reader can use by
  mistake.

## 4. Old and new programs together

An old request under its old number, read with the new layout, would usually fail
to decode, because `DecodeExact` requires every byte to be used. "Usually" is not
enough for a request that carries authority, so the seven kinds
(`open_interactive`, `schedule_create`, `schedule_edit`, `issue_decide`,
`set_caps`, `credential_issue`, `credential_rekey`) are appended to
`TaskControlKind` under new numbers. The old numbers keep their places and have
no body, as `retired_submit` does. 132 of 256 numbers are used today.

| Client | Server | What happens |
| --- | --- | --- |
| old | new | the request does not decode: nothing is started or changed. The server logs one line naming the kind |
| new | old | the same, the number being unknown |

**In both cases the client gets no answer and waits until it is interrupted.**
That is how the server treats every request it cannot decode (`Handle` in
`server/task_handler.go`). Other commands (`ls`, the board, files, `exec`,
attach) are unaffected.

Consequences for the rollout:

- `make build`, the last step of landing, replaces the `harness-cli` that agents
  on that machine run. From then until the server is restarted, their
  `session new`, `caps set`, `issue decide` and schedule edits wait without an
  answer. **Restart the server directly after landing.** Running tasks survive a
  deliberate server restart.
- Each other machine needs its `harness-cli` updated before its agents can use
  those commands again. An open TUI is restarted, an open WebUI page reloaded.
- **Runners need no restart for this change.** `OpenExecRunnerRequest` and the
  runner's messages do not change.

Nothing stored changes. The schedule store and the task log are JSON written from
Go structs, not from these formats.

Size: with everything named, each request grows by at most one byte, by counting
the flag bytes of §2 against today's. With nothing named, an open shrinks,
because the 39 bytes of authority values it always sends today are left out. The
one-datagram limit is checked as before (`CheckControlMessage`).

## 5. What an absent part means

This is today's behaviour, and the change must not alter it.

### `GrantBlock`

| Request | An absent part |
| --- | --- |
| open, new task | the zero value: no caps, scope `subtree`, a bound that delegates nothing, no spawn limit of its own |
| open, resume | the task's recorded value |
| schedule create | as for a new task; with `--task`, the task's recorded value |
| schedule edit | the schedule's stored value |
| issue decide, new task | as for a new task |
| issue decide, `--task` | caps, scope and bound: the zero value, never the task's previous one. Spawn limits: the task's recorded value |
| `caps set` | unchanged |
| credential issue | the zero value |
| credential re-key | the recorded value |

The result is bounded by the granter afterwards, as now (`grantFor`).

### `RunOptions`

| Part | open | schedule create | schedule edit | issue decide |
| --- | --- | --- | --- | --- |
| kind | interactive (clients always send it) | interactive | stored | interactive |
| size | none | none | stored | none |
| record | server default | server default | stored | server default, where the decider may record |
| pty | recorded on an exact resume, else the kind's default | the kind's default | stored; the kind's default when switching to or from oneshot | the kind's default |
| layout | recorded on a resume, else the root's | recorded with `--task`, else the root's | stored | recorded with `--task`, else the root's |
| deadline | refused for a background open | refused | stored | 1 hour |
| queue timeout | none | none | stored | 1 hour |
| quiet, blocked, turn end | the background defaults | the background defaults | stored | the background defaults |

Three rules that follow from the open's old layout need stating:

- **A foreground open that names any of the five conditions is refused**
  (`conditions_without_background`). Today the test is `conditions_present`; it
  becomes "any of the five bits".
- **A size is read only on a detached open.** An attached client sends its real
  size on its stream. The client builder sets `size_present` only with `detached`.
- **An exact resume refuses any named part of `GrantBlock`**, as it refuses the
  six bits today (`exactMismatch`).

## 6. Code

Server:

- `grantFromBlock(*protocol.GrantBlock, conditions, namer) (grantRequest, error)`
  replaces the five converters and the `grantSpec` interface. A part that is not
  named comes back zero with its bit off.
- What §5 says about absent parts stays in the callers: `grantFor` for a new task
  against a resume, `grantRequestOver` for an edit (it takes a block instead of a
  `ScheduleSpec`), and the decide handler.
- `setCapsScheduleEdit` passes the block on whole.
- The conditions are read by one function, `overlayConditions`, that writes the
  named ones over a `BackgroundConditions`: the stored one for an edit, an empty
  one otherwise. It stays in wire form so that the range checks see the
  milliseconds the client sent.

Authority: `AsksRecord(*protocol.RunOptions)` and `Layout(*protocol.RunOptions)`
replace the per-request accessors.

Clients:

- `cli.GrantOpts` holds the authority a caller names, with a nil pointer for "not
  named", and has the one method that writes a `GrantBlock`. `cli.RunOpts` does
  the same for `RunOptions`.
- `SessionOpts`, `ScheduleSpecOpts` and `IssueOpts` embed both. `SetCapsOpts` and
  the credential builder use `GrantOpts`.
- The separate `…Present` booleans and `ResumeCapsOverride` in `SessionOpts` are
  deleted. Every place that fills them stops compiling, so none is missed.
  **Each needs reading, not a mechanical edit**: a caller that fills the caps on a
  resume but leaves the override off must now leave the pointer nil.
  Reading them found one defect: a TUI resume that typed no authority flag,
  under a session default holding grant conditions, sent the conditions without
  the scope they attach to, and the server refused it. It now names nothing.

About 76 test files build one of the six requests and need the new form.

## 7. Verification

| What | How |
| --- | --- |
| §5 is unchanged | **Written first, against today's code**: tests through the handlers that compare what is stored (the task's grant and run, the schedule, the credential) for each row of §5, with each part absent, named, and named as zero. Only the request building in them may change afterwards; the expected values may not |
| the blocks carry every part | a round trip of each part alone and all together, and named zero against absent |
| a part cannot be left out of the client's writer | a test that sets every field of `GrantOpts` / `RunOpts` by reflection and expects every presence bit of the block |
| an old request does nothing | the seven retired numbers join `TestRetiredKindsGetNoAnswer`, with bodies captured from today's encoder |
| the need of each request | the existing `authority` agreement and pin tests; `make authz-test` |
| runner against server, old and new | `scripts/wire-skew-check.sh` |
| the three UIs | dummy harness, real commands and keys: a new task, a resume that names nothing, a resume that changes only the scope, a schedule edit of one field, an issue decision, `caps set --also-schedule`, a credential issue and re-key; each read back with `ls --json` or `show` |

`wire-skew-check.sh` runs a runner against a server. It does not cover an old
client, which is why the retired-number test is needed.

## 8. Order of work

1. The §5 tests, passing on today's code.
2. The schema in one edit: both blocks, the six requests, the new and retired
   kinds. Regenerate.
3. Server and authority, then the clients (CLI, TUI, WebUI bridge), then the
   remaining tests.
4. §7 in full. An amendment in the schedules, issue-tracker and credential-tasks
   specs pointing here, where they describe the old layout.
5. Land as one unit, restart the server, then update the other machines.
