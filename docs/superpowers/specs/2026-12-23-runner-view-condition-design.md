# `runner_view` narrowed to named runners by a grant condition — Design

Date: 2026-12-23

Status: IMPLEMENTED (2026-12-23). Answers issue 02355e9f, proposal [0]. Amends
D1 of `2026-12-04-runner-view-design.md`, which gave the bit no range.

## 1. Problem

`runner_view` shows every runner or none. A task that updates two machines
needs the bit, because `runner maint` takes the id `ls` prints, and with it
gets the host names, roots, connection ids and load of the whole fleet. What
an agent sees enters its context, and a fleet whose agents all run sandboxed
has no other window onto the machines.

After this change an operator can write

```
caps set <task> --caps runner_view --scope none \
  --scope-for runner_view=none \
  --grant-condition runner_view=runners:gate-1,gate-2
```

and the task is told about those two runners only.

Goals:

- Every answer that names or describes a runner is decided per runner, by one
  value (§4 lists them).
- A caller whose view is narrowed is told that it is, and is not told how many
  runners were left out, or whether any was.

Non-goals:

- Which runners a task may open on. That is unchanged: a pin to a runner
  outside the view opens as before. "May see" and "may open on" are therefore
  two different sets for a conditioned holder, on purpose (operator, V1).
- Facts about tasks that say where they run (`assigned_to`, `repo_path`,
  `worktree_dir`), board messages' `from_hostname` / `from_runner_id`, and the
  caller's own runner in `whoami`: as in the runner-view spec's Non-goals.
- `runner keys`, `runner dial`, `runner kick`: decided by their own bits.
  `runner_cid` in the answer to a direct file transfer or forward, which the
  client needs to dial. A shown runner's own connection id, which for a relayed
  runner holds the relay's address. A runner key inside the grant conditions of
  a task the caller may see.
- `server log`. It is free text of the server's process and names runners (host
  names, ids, keys, connection ids) in its lines, for any holder of `host_log`,
  with `runner_view` or without. Text cannot be filtered per runner, so a task
  that must not learn the other runners' names must not hold `host_log`.
  The sender's host name in a notification, as `from_hostname` on the board.
- Open statuses that only say whether some runner can take a task
  (`no_runner_for_repo`, `runner_busy`, `profile_unavailable`,
  `pinned_not_found`, `pinned_lacks_root` without its roots).

Anti-goals — this fails even if the suite is green when:

- the host name, root, connection id or runner id of a runner outside the set
  is in any answer of §4;
- an unconditioned holder, or the operator, sees any answer change other than
  `runners_limited` being 0 and the `conn_closed` role of §4;
- a condition gives a holder anything it would not have without it.

## 2. Decisions

**operator** = the decision text of issue 02355e9f (2026-12-23). **this spec** =
chosen by the author while building; those rows are the ones to check.

| # | Decision | Decided by |
| --- | --- | --- |
| V1 | New condition kind `runner_set` (6), for `runner_view` alone: up to 8 enrollment keys, no operation. It decides what is seen, never what may be opened, and adds no reach | operator |
| V2 | `gate.RunnerView` is a closed value — every runner, a key set, none — and every answer asks it about each runner it would name | operator |
| V3 | A runner that registered without a key is in no set. An unreadable condition, or one of another kind, shows none | this spec (grant conditions C7: unknown reaches nothing) |
| V4 | A shown runner's row names other runners: its updater and its relay. Those outside the set are left out of the row | this spec |
| V5 | `runners_limited`, a new flag of the list answer, is set by the grant: 1 for every conditioned holder, whether or not a runner was left out. It carries no count | operator (a new flag); this spec (constant, §3) |
| V6 | A conditioned holder is not shown the server's own machine (`server_host_stats`, `server_maintenance`); it is shown the server's build | this spec |
| V7 | An ambiguous open offers candidates only when every one of them is shown. Otherwise `profile_required` or `runner_choice_hidden`, whose message says that at least one candidate is outside the view | this spec (the issue: do not offer the visible ones as if they were all) |
| V8 | A wait reason is told when every runner it rests on is shown, else `none`. `no_candidate` rests on no runner and is told to any holder | this spec |
| V9 | `runner_view=runners:RUNNER[,…]`; the whole item is the runner, so a label may hold `:`. `*` is refused, since a bit without a condition is that. A mask of `runner_view` with another bit takes no `runners:` | operator (the spelling); this spec (the refusals) |
| V10 | Labels and key prefixes are resolved by the server when the grant is written, among the keys the writer's own view shows. One outside answers as one nobody enrolled | this spec (runner-maint-bit M4, with the view in place of the reach) |

## 3. Why these

**Alternatives.** The issue's other proposals and what each costs:

| | Function | Security | Cost |
| --- | --- | --- | --- |
| **runner_set (chosen)** | names runners directly | containment and intersection are set operations, so attenuation is easy to check | one kind on the wire and in the WAL; `runners:` reads differently by bit |
| reuse `runner_op_set` with a fixed operation | one kind | brings in "a named runner is reached whatever the scope", which is a reach rule and wrong for a view | an operation nobody asked for in every spelling |
| show the runners the task could open on | no condition to write | the view then depends on roots a runner declares | needs the (repository, machine) range the backlog describes |

**The flag is constant (V5).** If it were set only when a runner was left out,
polling it would tell the holder when a hidden runner connects.

**The server's machine is hidden (V6)** because a holder of the set was handed
those runners and the server is none of them. The build stays: `whoami` gives
the server's revision to every caller, and a runner row's `vs-server=` needs it.

**Containment.** A child's set must be inside its granter's, whatever the
scope's base. This differs from `runner_op_set`, where naming adds reach and
needs a global base. An empty set, which a cascade can leave, shows none.

## 4. Every answer that names a runner

| Answer | One runner outside the set |
| --- | --- |
| `ls` RUNNERS and the build orders (`runnersAndOrdersFor`) | no row |
| a shown row's updater, its maintenance records, `link_via` | absent; the link prints `via:withheld` |
| `runners.status` (`seesRunner`) | not delivered |
| `conns`, `conns.status`, `trsf` rows (`connInfoFor`) | no row |
| a runner's own trsf state (`trsf_state.go`) | `runner_offline`, as for an unknown connection |
| a client's own trsf state, asked with a runner's connection id (`clientTrsfState`) | `runner_offline`, as for an unknown connection. A runner answers that question as a client does; a caller without `runner_view` gets the same now |
| `runner log` (`runnerForHostLog`) | `runner_offline`, as for an unknown id; `runner_ambiguous` is not told either |
| ambiguous open (`hiddenChoice`) | V7 |
| roots in `pinned_lacks_root` (`lacksRootRefusal`) | left out unless every picked runner is shown |
| `wait=` (`waitReasonFor`) | V8 |
| the runners asked in an offline one's place (`withholdAsked`), and the runner of a merged transcript row | zero identity, still counted |
| updaters of `runner maint` (`runnerMaint`) | not named, unless `runner_maint` itself reaches the updater; the targets a roots file could not resolve are told only to a view of every runner |
| labels in a condition being written (`runnerNamer`) | V10 |

A connection is matched to its runner by the registry. `conn_closed` is
published after the registry forgot the runner, and was until now sent to every
global view of tasks as a connection of no role, runner_view or not. It is now
decided by the key the connection proved at its handshake, and carries the role
`runner`. A client of a task that holds a global view and no `runner_view`
therefore keeps a row it built from `conn_opened` until its next listing.

**What stays.** `conn_opened` is published before the handshake, when the server
does not know what is connecting. A holder with a global view of tasks sees that
connection id as an unidentified connection, for a runner too, and gets no
`conn_closed` for it afterwards; the next listing drops the row. Withholding
unidentified connections would change what holders without this condition see.

## 5. Wire, WAL and versions

`ConditionKind.runner_set = 6` with `RunnerSetCondition` (a count and
`RunnerEntryName`s) as `GrantCondition`'s arm; `runners_limited` in
`ListResultBody`'s flag byte (it was reserved, so the body's length does not
change); `runner_set` in the WAL's condition record.

| Pair | What happens |
| --- | --- |
| new client → older server | the older server refuses the request that carries the kind |
| older client ← new server | a list holding a task with the condition does not decode, as with every kind added before; a list without one decodes, and the client does not show the flag |
| older server on a WAL holding the kind | the condition replays as unreadable. That server's `runner_view` reads the bit alone, so the task is shown **every** runner until the server is upgraded again |

The last row widens a grant on a downgrade. It cannot be repaired from this
side: the older server's code decides. Before going back, take `runner_view`
from the tasks that hold it conditioned. Order of an upgrade: the server, then
the clients.

## 6. Surfaces

| Surface | Grant | Shown |
| --- | --- | --- |
| CLI | `--grant-condition`, on every verb that takes it | `ls`, `ls --tree`, `overview`: a line under the head; `--json`: `runners_limited`, `hosts_limited` |
| TUI | the override's checklist of connected runners, in the re-grant, session and approve pickers | the fleet summary's `runners N (limited)`; a line in the overview |
| WebUI, new page | a checklist in every authority block and in the scoped approval | a line above the runners, the hub count, the overview's hosts head |
| WebUI, old page | the typed condition field | a line above the runners, the overview's hosts head |
| MCP | — | `ls` is the CLI's JSON |

A checklist with nothing checked is no condition, so every runner is shown; the
text beside it says so. A set naming no runner loads as a condition the form
does not edit, never as an empty checklist.

## 7. Verification

| # | Question | How |
| --- | --- | --- |
| 1 | Does each answer of §4 follow the set? | `server/runner_view_condition_test.go`: every case asks about a runner in the set and one outside it |
| 2 | Is a child's set inside its granter's; does a cascade narrow; does an unreadable condition show none? | `authority/runner_set_test.go` |
| 3 | Does the condition survive the WAL, and an unknown kind show none? | `TestRunnerSetSurvivesTheWAL` |
| 4 | Spelling, refusals | `TestParseGrantConditionShownRunners` |
| 5 | Every surface | `cli/list_withheld_test.go`, `tui/authoritypicker_overrides_test.go`, the `.mjs` model tests, and a live instance (`scripts/dummy-harness.sh`) driven by CLI, TUI and WebUI |
