# Seeing runners is its own capability — Design

Date: 2026-12-04, rewritten 2026-12-10 (issue b94a9a62). Line references are
to `main` at `ea9f55f9`.

**Status: rewritten on the one-runner-per-machine premise; being built on the
same branch.** The 2026-12-04 version was put on hold because most of its
placement rule (§5.3 then, D4 and D9) served several runners of one machine
serving one repo. One runner per machine has been in place since 2026-12-05
(`docs/backlog.md`, "Runners have no scope of their own", the Unblocked
paragraph). This version drops what existed only for that case and keeps D1.

A task sees the fleet's runners today exactly when its view of tasks is
global. This design gives runner visibility its own capability bit,
`runner_view`, and applies it to every answer that names a runner.

## 1. Problem

- **P1 — runner visibility rides task visibility.** `runnersFor`
  (`server/read_access.go:57`) returns every runner when the caller's task
  visibility set is global and none otherwise. Measured 2026-12-10: in a
  `scope=subtree` task, `harness-cli ls` prints `RUNNERS (none)` and
  `ls --json` has 0 runners. The same test is asked by the `runners.status`
  stream (`seesEverything`, `server/pubsub_authz.go:46`, published at
  `server/server.go:754`), by the runners' rows of the connection list and
  `conns.status` (`connInfoFor`, `server/server.go:1795`;
  `connEventVisibleTo`, `server/pubsub_authz.go:62`), by `trsf_state`
  (`server/trsf_state.go:99-114`), and by the roots `pinned_lacks_root` adds
  (`lacksRootRefusal`, `server/read_access.go:88`). So a task that needs the
  runner list has to be given a global view of tasks, which also shows it
  every other repo's tasks and issues; the operator narrowed a scheduled
  task's scope away from global for exactly that reason (issue b94a9a62).
- **P2 — two answers name runners with no visibility check at all.** An open
  that more than one (runner, profile) combination could take answers
  `ambiguous_runner` with each candidate's runner id, connection id, host
  name, matched root and slot counts (`candidatesBody`,
  `server/candidates.go:10`, returned at `server/task_handler.go:2188`). A
  runner's process log (`runner log`) is gated by `host_log` alone
  (`runnerForHostLog`, `server/read_access.go:456`), and the CLI finds the
  runner it names through `ls`'s runner rows.
- **P3 — what an agent sees enters its context.** Host names and root paths of
  runners an agent does not use invite suggestions nobody asked for.

## 2. Goals, non-goals, anti-goals

Goals:

- One bit decides whether a caller is told anything that lists or describes
  runners (§5.2 lists every such answer).
- A caller without it can still open tasks; where more than one runner could
  take the task it is told that it cannot choose, never placed by a guess.
- A caller without it is told that the runner list was withheld, not shown an
  empty list it cannot tell from "no runners".

Non-goals:

- A scope for this bit, or any per-task range of runners. Deferred:
  `docs/backlog.md`, "Runners have no scope of their own". *Amended
  2026-12-23*: the runners a task SEES can be named by a grant condition; the
  range it may open on stays deferred.
- Background queue placement (`Scheduler.Tick`): first candidate with a free
  slot, as today.
- `runner keys`, `runner_dial` records, `runner kick`: gated by
  `runner_enroll`'s scope already and unchanged.
- Facts about tasks that happen to say where they run: a task row's
  `assigned_to` (an opaque runner id), `repo_path`, `worktree_dir`,
  `skills_injected`; a board message's `from_hostname` / `from_runner_id`; a
  subscriber row's host name. These describe a task the caller may see; a
  caller can infer where its visible tasks run, not list runners.
- Open and schedule statuses that only say whether some runner can take the
  task (`no_runner_for_repo`, `runner_busy`, `profile_unavailable`,
  `pinned_not_found`, `pinned_lacks_root` without its roots). A caller needs
  them to act and they carry no host name, root or connection.

Anti-goals — this fails even if the suite is green when:

- a caller without the bit can read a runner's host name, root, connection id,
  runner id, slot counts or the number of runners from any answer in §5.2;
- a task without the bit is placed on one of several runners that could take
  it without having named one;
- the operator, or a task holding the bit, sees any answer change, except the
  `runners_withheld` flag being 0.

## 3. Decisions

| # | Decision | Decided-by |
|---|---|---|
| D1 | A new bit, `runner_view`, with no scope: holding it shows every runner, not holding it shows none. *Amended 2026-12-23* (`2026-12-23-runner-view-condition-design.md`): still no scope, but a grant condition can name the runners it shows; "all" and "none" stay as here, and between them each runner is decided on its own | operator (the bit, 2026-12-03/04; kept 2026-12-10); author, approved 2026-12-04 (no scope); operator, 2026-12-23 (the condition) |
| D2 | It gates every answer of §5.2. | operator, 2026-12-10 ("list every answer that names a runner … and gate each by the bit") |
| D3 | Global task visibility no longer shows runners. A task whose view of tasks is global and that lacks the bit sees none at upgrade. No special case, no migration, no compatibility shim; the operator re-grants `runner_view` where needed. | operator, 2026-12-10 |
| D4 | A caller without the bit whose open more than one runner could take is refused with a new status, `runner_choice_hidden`, which names no runner. | author (the 2026-12-04 D4's last step, kept; its own-machine and one-machine steps dropped with the multi-runner-per-machine case, operator 2026-12-10) |
| D5 | A caller without the bit whose open is ambiguous only in the agent profile is answered `profile_required`, with an error message listing the profile names and nothing about runners. | author (the 2026-12-04 D5, approved; carried on an existing status instead of a new one, §5.3) |
| D6 | A caller without the bit gets wait reason `none` on a queued background task. | author, approved 2026-12-04 |
| D7 | A list answer says when its runner rows were withheld (`runners_withheld`), so every surface can say "needs runner_view" instead of "(none)". | author (the issue's measurement: `RUNNERS (none)` read as "no runners") |
| D8 | The bit's value is `0x2000000000`, the lowest free bit; `0x400000000` (the 2026-12-04 choice) is `worktree_mode` now. `all` widens to `0x3fffffffff` (38 bits, inside the WebUI's 53). | operator, 2026-12-10 (choose a free value) |
| D9 | The bit is shown and granted wherever caps are: CLI, TUI, WebUI, wasm bridge, MCP. Every grant path (`--caps` on spawn, `caps set`, `caps request`, `--delegate-caps`) accepts it through the one caps vocabulary. | project rule (surface parity) |

## 4. Approaches

| | what | trade-off |
|---|---|---|
| **A (chosen)** | a dedicated bit | one more bit; the visibility is explicit and independent of the task scope |
| B | show a caller the runners serving its own repo | no new bit; but the runners a caller needs are those of the repos it opens elsewhere, which this does not show |
| C | show runners to every task holding spawn or resume | closes P2 by matching the picker; widens what is shown instead of narrowing it, against P3 |

Security / function / non-functional: A narrows the default (a global task
loses the runner list, D3) and adds one decision per listing (a bit test, no
store read). B and C keep the coupling P1 is about.

## 5. Design

### 5.1 The bit

`runner_view = 0x2000000000` in `Capability` (`runner/protocol/message.bgn`),
appended after `issue_decide`; `all` widens to `0x3fffffffff` and its comment
gains "nor, at 0x1fffffffff, runner_view". A task granted `all` before this
lands holds the old number and does not gain the bit (the WAL persists the
number), which is D3's direction.

No scope: `ScopeNone` in the caps table (`cli/verb/caps.go`), as `host_log`
and `worktree_mode`. Tier weak: it looks and acts on nothing (the caps-audit
criteria, `CapTier`). Default-off: no default grant gives it, and a spawned
child gets it only by the ordinary attenuation (`caps_creator ∩ delegate_caps
∩ requested`).

The bit is named once, as `authority.RunnerViewCap`
(`authority/need_lookup.go`), and the server reads it through a gate value,
never a `protocol.Capability_*` literal in `package server`
(`server/capability_literal_guard_test.go`).

### 5.2 Every answer that names a runner

*Amended 2026-12-23*: this table has two columns, with and without the bit. A
holder whose grant names runners is a third case, decided per runner, and
answers added since are in it too: the table of
`2026-12-23-runner-view-condition-design.md` replaces this one. `Sees()` (§7)
became `Shows(key)`, and `seesRunnersAs` became `runnerViewAs`.

| Answer | Today | With the bit | Without it |
|---|---|---|---|
| `ls` RUNNERS (`runnersFor`; CLI `ls` / `ls --json`, `overview`, TUI runners pane, WebUI runners page and compose picker, MCP `ls`) | all when task visibility is global | all | none, and `runners_withheld = 1` |
| `runners.status` stream (`watch`, the TUI's and WebUI's live runner rows) | filtered by `seesEverything` | delivered | not delivered |
| runner rows of `conns` and `conns.status` (`connInfoFor`, `connEventVisibleTo`) | shown when task visibility is global | shown | dropped; other rows as today (they still follow task visibility) |
| `trsf_state`, server target (the server's rows of each connection) | follows `connInfoFor` | follows `connInfoFor` | follows `connInfoFor`: no runner connection |
| `trsf_state`, runner target (a runner's own counters) | global task visibility | global task visibility and the bit | `not_permitted` |
| `runner log` (`runnerForHostLog`) | `host_log` | `host_log` and the bit | `runner_offline`, as for an unknown id |
| roots in `pinned_lacks_root`'s message (`lacksRootRefusal`) | added when task visibility is global | added | left out |
| ambiguous open (`ambiguous_runner` + candidates) | every caller | as today | §5.3 |
| wait reason of a queued background task (`waitReasonFor`) | every caller who sees the task | as today | `none` |

What is unchanged: `seesEverything` still decides the `notifications` JOIN and
publish (`server/pubsub_authz.go:31`, `server/server.go:486`); the
`trsf_state` client target still asks global task visibility only; non-runner
rows of `conns` still follow task visibility.

The runners stream gets its own predicate, the same gate value `runnersFor`
takes, so the listing and the stream cannot disagree (the rule
`server/pubsub_authz.go` states for every status topic).

`runner log` needs the bit at the server, not only through the client's
lookup: its answer is the runner's process log, which names its host and
roots. Without the bit the server answers as for an id it does not know, so
the answer does not confirm that a runner id exists.

`runners_withheld` is a flag appended to `ListResultBody`: 1 when the caller
lacks the bit and the list is a full one (a list naming one task carries no
runners for anyone). A surface prints the runner section as "not shown: needs
runner_view" instead of "(none)" when it is set. `conns` gets no such flag:
its rows were never complete for a confined caller, and a runner's connection
row is reached through `ls`'s RUNNERS, which says so.

A wait reason of `none` already exists: it is what a task a runner could take
now shows. Without the bit it means "not told"; the task's `queued` status
still says it waits.

### 5.3 Opening without the bit

`handleOpenInteractiveWith` (`server/task_handler.go:1855`) computes the
candidate runners (repo, selector, profile, a key's binding) and expands them
into (runner, profile) combos (`expandCombos`); more than one combo is
`ambiguous_runner` today (`:2185-2188`). With one runner per machine, more
than one combo means one runner offering several profiles, several machines
serving the repo, or both. For a caller without the bit, in this order:

1. **Profile.** If the request names no profile and the combos carry more
   than one, answer `profile_required` with `error_msg` = "several agent
   profiles can take this task (<names, sorted, comma-separated>); name one
   with --agent". The names are the union over the candidates: profile names
   are the agent kinds the fleet runs, not runner facts. The caller repeats
   the open with `--agent`.
2. **Runner.** Otherwise (more than one runner offers the resolved profile)
   answer the new status `runner_choice_hidden`, with no body. Its message
   says that more than one runner can take the task, that the caller may not
   see runners, and that a holder of `runner_view` (or the operator) has to
   choose with `--runner` / `--host`.

`profile_required` is reused rather than a new status: its meaning — this open
must name its agent — and its remedy are the same as for a background open
that names none (`server/background_open.go:170`), and its message comes from
the server, which the CLI already prints verbatim
(`openInteractiveStatusError`, `cli/open_interactive_native.go:145`). Its
comment in the schema is widened to say so.

A caller with the bit, and the operator, take the existing path: candidates
and `ambiguous_runner`. A `--runner` pin names one runner and is never
ambiguous.

Wire: one appended `OpenInteractiveStatus` value (`runner_choice_hidden`) and
one appended flag byte on `ListResultBody`; neither is persisted, and no
runner decodes either format (`scripts/wire-skew-check.sh` still runs).

### 5.4 What a caller learns, side by side

| Situation | Operator / with the bit | Without the bit |
|---|---|---|
| one candidate | opened | opened |
| one runner, several profiles, no `--agent` | `ambiguous_runner`, candidates | `profile_required`, profile names |
| several runners, no `--agent`, several profiles | `ambiguous_runner`, candidates | `profile_required`, profile names; then as the next row |
| several runners offer the (named or resolved) profile | `ambiguous_runner`, candidates | `runner_choice_hidden` |
| `--runner` pin | opened (or the pin's status) | the same |

## 6. Existing grants

D3: no task holds the bit when this lands, and a task whose task visibility is
global stops seeing runners at once. The operator re-grants with `caps set <id>
--caps <current>,runner_view` (or approves a `caps request` for it). A task
brought back by `restore` keeps the caps it was recorded with. The operator
itself holds every bit (`Capability_All` for operator connections) and sees no
change.

## 7. Server and gate changes

Every change under `server/gate/` and in `package server`:

| File | Change |
|---|---|
| `authority/need_lookup.go` | `RunnerViewCap = protocol.Capability_RunnerView` |
| `server/gate/read.go` | a closed value `RunnerView` (`Principal.RunnerView()`, `Sees()`), the zero value seeing nothing, as `VisibleSet` |
| `server/gate/callers.go` | `ResolveCallers` gains `pubsub_authz.go:seesRunnersAs`, the runners stream's per-publish filter |
| `server/read_access.go` | `runnersFor` takes `gate.RunnerView`; `lacksRootRefusal` adds roots on the bit; `runnerForHostLog` requires the bit |
| `server/task_handler.go` | list: `runnersFor(p.RunnerView())` and `runners_withheld`; the ambiguous branch of §5.3; list_conns passes the runner view |
| `server/background_open.go` | `waitReasonFor` answers `none` without the bit (the listing passes the caller's view) |
| `server/pubsub_authz.go` | `seesRunners` / `seesRunnersAs`; `connEventVisibleTo` passes the runner view |
| `server/server.go` | `runners.status` filtered by `seesRunners`; `connInfoFor` and `ConnList` take a `connView` (task visibility plus the runner view); runner rows follow the runner view |
| `server/trsf_state.go` | `trsfConnStates` takes `connView`; the runner target needs the bit |

## 8. Surfaces

| Surface | Change |
|---|---|
| caps vocabulary (`cli/verb/caps.go`) | the bit in `GrantableCaps`, its description, weak tier, `ScopeNone`; the caps audit table test; `capTargetClasses` in the server's completeness test |
| CLI | `--caps` / `caps set` / `caps request` / `--delegate-caps` accept it (vocabulary); `ls` and `ls --tree` print "not shown: needs runner_view" on `runners_withheld`; `ls --json` carries `runners_withheld`; `session new` prints `runner_choice_hidden` |
| TUI | caps editor and audit offer the bit (vocabulary); the fleet line above every table (`tableStrip`) says `runners: not shown: needs runner_view` on the flag, the runners table itself staying empty (a placeholder row would break its row↔runner index); the overview's hosts line says the same; an open answered `runner_choice_hidden` shows its message |
| WebUI (new, priority; old main.js too) | caps chips offer the bit (vocabulary through the wasm catalog); the new UI's runners screen, its hub count and the compose Repo select say the list was withheld; the old UI's runner panel, repo select and overview hosts header too; the open flow shows `runner_choice_hidden`'s message |
| wasm bridge (`cmd/harness-webui-wasm`) | the list JSON carries `runnersWithheld`; the error code `runner_choice_hidden` passes through |
| MCP (`harness-cli mcp`) | `ls` returns the same JSON as the CLI, flag included; `caps` lists the bit. No tool-filter change: no verb needs the bit to be sent |
| docs | `docs/capabilities.md` (the bit, and that global task visibility no longer shows runners); the embedded skills where they say a confined caller sees zero runners (`runner/agentskills/`, mirrored under `.claude/skills/` and `.agents/skills/`) |

## 9. Verification

| # | Question | How |
|---|---|---|
| V1 | Does each answer of §5.2 follow the bit? | server tests: operator, a global-visibility task without the bit, a subtree task with it, a subtree task without it |
| V2 | Is §5.3 exact? | one test per row of §5.4 for a caller without the bit, one for a caller with it |
| V3 | Does no answer to a caller without the bit carry a runner field? | `runner_choice_hidden` and `profile_required` decoded in a test and checked for host names, roots and connection ids |
| V4 | Wire | `scripts/wire-skew-check.sh` |
| V5 | Live | `scripts/dummy-harness.sh`: a subtree task without the bit sees no runner (`ls`, `ls --json`, `conns`, `watch`); with the bit (`caps set`) sees all; a global task without the bit sees none; the operator unchanged; the new WebUI with Playwright and the TUI with real keys on the same instance |
