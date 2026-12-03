# Seeing runners is its own capability — Design

Date: 2026-12-04. Line references are to `main` at `db9b6193`.

**Status: ON HOLD (operator, 2026-12-04). Rewrite before building.** Running
the placement scenarios (`scripts/placement-scenarios.py`) against the current
code led to "One runner per machine" (`docs/backlog.md`), which removes the
case most of §5.3 and D9 are about: several runners of one machine serving one
repo. This design is redone on that premise once the runners are
consolidated; it is kept as the record of what was decided and why.

A task sees the fleet's runners today exactly when it sees every task. This
design gives runner visibility its own capability bit, `runner_view`, applies
it to every answer that names a runner, and says where a task that may not see
runners is placed when more than one could take it.

## 1. Problem

- **P1 — runner visibility rides task visibility.** `runnersFor`
  (`server/read_access.go:56`) returns every runner when the caller's task
  visibility set is global and none otherwise; the `runners.status` stream
  uses the same test (`seesEverything`, `server/pubsub_authz.go:44`, published
  at `server/server.go:717`). "May see every task" and "may see the runners"
  are different powers: a supervisor may need the second without the first,
  and a task given a global view of tasks gets host names and root paths it
  has no use for. The connection list does the same: `connInfoFor`
  (`server/server.go:1739`) returns every runner's connection row (role
  `runner`, its connection id, its runner identity) to a caller whose task
  visibility is global, and so does `conns.status` (`connEventVisibleTo`,
  `server/pubsub_authz.go:62`).
- **P2 — two answers name runners with no visibility check** (authz gate spec
  §6.2, F4 and F5). An open that more than one runner could take answers
  `ambiguous_runner` with every candidate's runner id, connection, host name,
  matched root, slot counts and profiles (`candidatesBody`,
  `server/candidates.go:10`, returned at `server/task_handler.go:2135`). A
  queued background task's wait reason tells a caller shown zero runners
  whether any runner serves its repo and whether they are all busy
  (`waitReasonFor`, `server/background_open.go:220`).
- **P3 — what an agent sees enters its context.** Host names and root paths of
  runners an agent does not use invite suggestions nobody asked for. This
  holds in every fleet. In a fleet whose agents all run sandboxed (an
  `--agents all-sandbox` slot), the harness is also the agent's only window
  onto the runners — outside a sandbox an agent runs as its runner's uid and
  `ps` shows every runner's arguments — so narrowing that window has an effect
  there that it does not have elsewhere.

## 2. Goals, non-goals, anti-goals

Goals:

- One bit decides whether a caller is told anything about runners: the runner
  list, the runner stream, the runners' connection rows, the candidates of an
  ambiguous open, a wait reason.
- A caller without it can still open tasks: where it lands is decided by a
  rule that never guesses between machines.

Non-goals:

- A scope for this bit, or any per-task range of runners. Worked out and
  deferred: `docs/backlog.md`, "Runners have no scope of their own".
- Background queue placement (`Scheduler.Tick`). It assigns the first
  candidate with a free slot, as today. No two runners share a root in the
  fleet (backlog entry above), so it never chooses between runners now; it is
  revisited with the range.
- `runner keys`, `runner_dial` records, `runner kick`: gated by
  `runner_enroll`'s scope already (grant conditions spec C1) and unchanged.
- The `assigned_to` field of a task row: an opaque runner id of a task the
  caller may see, unchanged.
- Facts about tasks that happen to name where they run. A board message's
  `from_hostname` / `from_runner_id` and a subscriber row's host name describe
  the sending or subscribed task and are governed by board reach; a visible
  task row's `repo_path` and `worktree_dir` are that task's own. A caller
  without the bit can infer from these where the tasks it may see run; it
  cannot list runners from them.
- Statuses that answer only whether a runner exists for a repo
  (`no_runner_for_repo`, a schedule refused for having no candidate, a
  selector that matches nothing): a caller needs them to act, and they carry
  no host name or path.

Anti-goals — this fails even if the suite is green when:

- a caller without the bit can read a runner's host name, root, connection,
  slot counts or the number of runners from any answer, listing or stream
  that lists or describes runners (§5.2, §5.3) — the task facts in the
  non-goals above are not such answers;
- a task without the bit is placed on a runner of a different machine than
  the one it would have chosen, without being told — an open that has to
  choose between machines and may not show the choice is refused instead;
- the operator, or a task holding the bit, sees any answer change.

## 3. Decisions

"author, approved" = proposed by the author and approved by the operator as a
whole on 2026-12-04, after the table of these decisions was shown.

| # | Decision | Decided-by |
|---|---|---|
| D1 | A new bit, `runner_view`, with no scope: holding it shows every runner, not holding it shows none. A scope (a range of runners) is the backlog entry's, decided later. | operator (the bit, 2026-12-03/04); author, approved (no scope) |
| D2 | It gates five answers: `ls`'s runner section, the `runners.status` stream, the runners' rows of the connection list and `conns.status`, the candidates of an ambiguous open, and a queued task's wait reason (§5.2). | operator, 2026-12-03 (four); the connection rows added by the author after the builder check, on D3's reasoning |
| D3 | Global task visibility no longer shows runners. A task whose view of tasks is global and that lacks the bit sees none; the operator re-grants where needed (§6). | author, approved |
| D4 | Placement for a caller without the bit, when the request leaves more than one runner (§5.3): its own machine (its runner, then the other runners on its runner's key) if any candidate is on it; else, if every candidate is on one enrolled key (one machine), the first with a free slot; else refused, naming no runner. | operator, 2026-12-03; the own-machine widening and its busy answer by the author after the builder check |
| D9 | The rule of D4 applies to whatever the request's selector leaves, so a `--host` or `--ip` pin matching several slots of one machine is resolved by it, not answered with candidates. Only `--runner` names one runner by construction. | author, after the builder check |
| D5 | A caller without the bit whose open is ambiguous only in the agent profile is told the profile names and nothing about runners (§5.3). | author, approved |
| D6 | A caller without the bit gets no wait reason (§5.2). | author, approved |
| D7 | Background queue placement is unchanged (§2 non-goals). | author, approved |
| D8 | The bit is shown and granted on every surface caps are: CLI, TUI, WebUI, wasm bridge (§7). | project rule (surface parity) |

## 4. Approaches

| | what | trade-off |
|---|---|---|
| **A (chosen)** | a dedicated bit | one more bit (u64 budget, 53 usable in the WebUI); the visibility is explicit and independent of the task scope |
| B | show a caller the runners serving its own repo | no new bit, and the paths shown are ones it knows; but the runners a caller needs are those of the repos it opens elsewhere (backlog entry: every cross-repo child in the fleet is a shell on another machine), which this does not show |
| C | show runners to every task holding spawn or resume | closes F4 by matching the picker; widens what is shown instead of narrowing it, against P3 |

A was chosen with the operator. Within A, a scope over runner bindings (as
`runner_enroll` has) was considered and dropped: it was borrowed from a sibling
bit rather than derived from what seeing a runner is for, and every runner in
the fleet is unbound, so it would act as "global or nothing" anyway.

## 5. Design

### 5.1 The bit

`runner_view = 0x400000000` in `Capability` (`runner/protocol/message.bgn`),
appended; `all` widens to `0x7ffffffff` and its comment gains the usual
"nor, at 0x3ffffffff, runner_view". No scope: `ScopeNone` in the caps table
(`cli/verb/caps.go`), like `host_log`; a scope override naming it is treated
as one naming `host_log` is (only `spawn`'s is refused outright,
`authority/scope.go:177`). Default-off: no default grant gives it, and a
spawned child gets it only by the ordinary attenuation (`caps_creator ∩
delegate_caps ∩ requested`).

The server reads it through the gate (`gate.Principal`), not by testing a
`protocol.Capability_*` literal in a handler; G6's allowlist
(`capability_literal_guard_test.go`) is the check.

### 5.2 The five answers

| Answer | Today | With the bit | Without it |
|---|---|---|---|
| `ls` RUNNERS (`runnersFor`) | all when task visibility is global | all | none |
| `runners.status` stream | filtered by `seesEverything` | delivered | not delivered |
| runner rows of the connection list and `conns.status` (`connInfoFor`, `connEventVisibleTo`) | every row when task visibility is global | as today | runner rows dropped; other rows as today |
| ambiguous open (`ambiguous_runner` + candidates) | every caller | as today | §5.3 |
| wait reason of a queued background task | every caller who sees the task | as today | `none` |

`seesEverything` also filters the `notifications` topic (`server.go:459`) and
the JOIN of a topic at `pubsub_authz.go:31`; those keep their test. The
runners stream gets its own predicate, the same one `runnersFor` asks, so the
listing and the stream cannot disagree (the rule `pubsub_authz.go` states for
every status topic).

A wait reason of `none` for a queued task already exists: it is what a task a
runner could take now shows. Without the bit it means "not told", and the
task's status (`queued`) still says it waits. The operator's surfaces show the
reason as today.

### 5.3 Opening without the bit

`handleOpenInteractiveWith` (`server/task_handler.go:1836`) computes the
candidate runners (the repo, the selector, the profile, a key's binding),
resolves the profile, and expands them into (runner, profile) combos; more than
one combo is `ambiguous_runner` today (`:2131-2135`). A `--host` or `--ip`
selector can leave several: every slot of a machine shares its host name and
address (`selectorMatches`, `server/registry.go:552-560`), and the pinned
branch of `expandCombos` (`:1777`) gives one combo per slot. For a caller
without the bit, more than one combo is resolved instead, whatever the
selector (D9), in this order:

1. **Profile.** If the request names no profile and the combos carry more
   than one, answer a new status, `agent_unspecified`, with a body listing the
   profile names (the sorted union over the candidates) and nothing else. The
   caller repeats the open with `--agent`.
2. **Its own machine.** If the caller is a task assigned to a runner
   (`TaskEntry.AssignedTo`) and some combo's runner authenticated with that
   runner's enrolled key (`RegistryEntry.Key`), the choice is confined to those
   combos: its own runner if it has a free slot, else the first of the others
   (in `Candidates`' order) with one, else `runner_busy`. The task stays on
   its own machine even when another machine has room. `preferLastRunner`
   (`:1731`) is the same idea for an exact resume.
3. **One machine.** Otherwise, if every combo's runner is on one enrolled key,
   take the first with a free slot; if none has, `runner_busy`. One key is one
   machine by default (`<home>/.config/harness/runner-key` is shared by the
   slots of a user), and runners of one machine serving one root are
   interchangeable.
4. **Otherwise** answer a new status, `runner_choice_hidden`, with no body. Its
   message says that more than one machine can take the task and that the
   creator, or the operator, has to pin one (`--host`, `--runner`).

A caller with the bit, and the operator, take the existing path: candidates
and `ambiguous_runner`, pinned or not. A `--runner` pin names one runner and is
never ambiguous. That a selector naming no runner answers `pinned_not_found`
tells a caller only that its guess was wrong.

Wire: two `OpenInteractiveStatus` values and one body format (the profile
names, on the stream the candidates body uses today). Neither is persisted.
`runner_choice_hidden` carries no runner field, so no answer to a caller
without the bit carries one.

### 5.4 What a caller learns, side by side

| Situation | Operator / with the bit | Without the bit |
|---|---|---|
| one candidate | opened | opened |
| several profiles, no `--agent` | `ambiguous_runner`, candidates | `agent_unspecified`, profile names |
| own runner among several | `ambiguous_runner`, candidates | opened on its own runner |
| own runner full, another slot of its machine free | `ambiguous_runner`, candidates | opened on that slot |
| its machine full, another machine free | `ambiguous_runner`, candidates | `runner_busy` |
| several on one machine (not its own) | `ambiguous_runner`, candidates | opened on the first with a free slot |
| `--host` matching several slots of one machine | `ambiguous_runner`, candidates | as the two rows above |
| several machines | `ambiguous_runner`, candidates | `runner_choice_hidden` |

## 6. Existing grants

No task holds the bit when this lands. A task whose task visibility is global
stops seeing runners, and the operator re-grants `runner_view` where it is
wanted (`caps set`). The builder lists those tasks at landing with
`harness-cli ls --json --finished all` (tasks whose `scope` base is global)
and reports the list to the operator, as the grant conditions spec did for
`runner_enroll` (its C3). A task brought back by `restore` keeps the caps it
was recorded with.

## 7. Surfaces

Walk `surface-parity-checklist` for the bit and for the two statuses.

| Surface | Change |
|---|---|
| caps vocabulary (`cli/verb/caps.go`) | the bit, its tier, `ScopeNone`, its help text; the caps audit table test |
| CLI | `caps set` / `--caps` accept it; `ls` prints the RUNNERS section empty for a caller without it, as for a confined caller today; `conns` lists no runner rows for it; `session new` renders `agent_unspecified` (the names, and "pass --agent") and `runner_choice_hidden` (its message) |
| TUI | the caps editor offers the bit; the runners table follows `ls`, the connections view follows `conns`; the runner picker (`tui/runnerpicker.go`) handles both statuses: a profile choice for the first, the message for the second |
| WebUI | the caps chips offer the bit; the runners panel follows `ls`, the connections view follows `conns`; the open flow handles both statuses as the TUI does |
| wasm bridge (`cmd/harness-webui-wasm`) | passes both statuses and the profile body through |
| docs | `docs/capabilities.md` (the bit, and that global task visibility no longer shows runners); the embedded skills where they say a confined caller sees zero runners or describe `ambiguous_runner` (`runner/agentskills/`) |

## 8. Verification

| # | Question | How |
|---|---|---|
| V1 | Does each of the five answers follow the bit? | server tests per answer, three callers each: operator, a global-visibility task without the bit, a confined task with it |
| V2 | Is the placement rule exact? | one test per row of §5.4, plus: own runner not among the candidates; one machine with every slot busy; credential caller (no assigned runner); a `--runner` pin unchanged |
| V3 | Does no answer to a caller without the bit carry a runner field? | the `agent_unspecified` body and `runner_choice_hidden` decoded in a test and checked for host names, roots and connection ids |
| V4 | Wire | `scripts/wire-skew-check.sh` (`land.py` runs it) |
| V5 | Live | `scripts/dummy-harness.sh` with two runners on one repo (two slots of one key; then two keys): a task without the bit opens without `--agent` and with it, and its `ls` and `watch` show no runner; the operator's picker unchanged; TUI and WebUI checked on the same instance |

## 9. Left to the builder

- The tier of the bit in the caps table (a read power, like `board_observe`'s
  `TierMid`, is the author's expectation).
- The exact names of the two statuses and of the body format, if better ones
  fit the vocabulary of `OpenInteractiveStatus`.
- How the commits are split.
