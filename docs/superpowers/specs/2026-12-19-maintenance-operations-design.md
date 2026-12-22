# Maintenance operations — named commands a machine (runner or server) offers, run from its row — Design

Date: 2026-12-19

Status: IMPLEMENTED (2026-12-19). §4 is amended where the code had to differ:
see "Amendments (as built)" at its end. Generalizes `runner update`
(`2026-12-19-runner-update-design.md`, IMPLEMENTED the same day) and answers
issue bc2d5a04 (server update from the TUI / WebUI), proposals [3] and [4].

## 1. Intent

`runner update` lets the operator press one control on a runner's row and run
the update that machine already knows. Two needs it does not cover came up the
same day:

- **A change that needs no runner restart.** A change to a per-request helper
  (`harness-transcript`, `sandbox-connect-proxy`) or to the sandbox image takes
  effect with `make helpers` or an image rebuild; the runner keeps running and
  its tasks live. Remotely, the only command a machine offers is its full
  update, which restarts the runner and ends its tasks (operator,
  2026-12-19).
- **The server.** It is updated by hand on its host (`server.py update`); no
  control reaches it (issue bc2d5a04).

The operator expects more "from the TUI / WebUI" operations of this kind
(operator, 2026-12-19) and chose to generalize now rather than add a second
special case (operator, 2026-12-19: issue bc2d5a04 proposal [4]).

What is generalized: a machine offers a short list of **named operations**, each
a command written on that machine, each saying whether it restarts the daemon.
The UIs list a machine's operations and run the one chosen. `update` becomes one
name among them.

## 2. The code today

- **runner update** (spec above, as amended). The runner's roots file has an
  `update` list of `{target, argv}` (`runner/roots.go`, `UpdateEntry`; at most 8
  entries, target ≤ 64 bytes, unique targets, absolute `argv[0]`). The runner
  advertises the target strings in its own `RunnerMessage` `update_targets`,
  sent only after a `RunnerHelloResponse` carrying `reads_update_targets`.
  The server resolves `self` / a unique label / a unique key prefix to a key
  (`resolveUpdateTarget`, `server/runner_update_handler.go`). The request is
  `TaskControlKind_RunnerUpdate` (`runner_enroll`, the caller's enrollment
  reach); refusals `not_found`, `ambiguous_prefix`, `no_updater`,
  `ambiguous_updater` (before) `in_use`, `already_running`. The updater gets
  `RunnerRequest{run_update}` and runs argv detached (`runner/update.go`,
  `update_spawn_{unix,windows}.go`: `systemd-run --user --collect --wait
  --property=KillMode=process` with the runner's PATH, else setsid; on
  Windows detached, and out of the runner's job only where the job allows a
  breakaway). Its output appends to
  `<state>/harness/runner-update/<target>.log`. `update_ended` and the key's
  return fill the key's last record (`RunnerUpdateRecord` on `RunnerInfo`,
  kept in memory, lost on a server restart). A per-key lock refuses a second
  update until the command exits, the key returns, the updater disconnects or
  30 minutes pass. The unit is the key: every runner of the key, and runners
  relayed through them, count for `in_use`.
- **UIs.** CLI `runner update <id> [--force]`; TUI `u` on the runners table
  (one confirmation listing the tasks that end, then `force`); WebUI
  `⟳ Update` on the runner card; `ls` `update=<host>|none` and
  `last_update="…"`; TUI runner detail `update:` / `last update:`.
- **The server's configuration** lives in its data dir: `operator-psk`,
  `server-key`, `runner-keys.json`, `actions.json`, `issues.json`, and
  `notify-hook` — a command line the operator writes by hand, read once at
  startup, and overridden by `--notify-hook` or `HARNESS_NOTIFY_HOOK`
  (`cmd/harness-server/main.go:417`, `server/notify_hook.go`). The server has
  no other config directory.
- **The server row.** `ListResultBody` carries the server's own machine
  (`server_host_stats`, behind `server_host_stats_present`, gated with the
  runners on `runner_view`; `reserved :u6` left). All three UIs draw it as
  the first row / card of the runners view.
- **The server's restart path.** `server.py update` pulls, builds what the
  pulled paths need and restarts through `restart.py`; a slot with a
  registered user unit (`server.py register`, f08db0e5) restarts through
  `systemctl --user restart`, its ExecStop (`server.py down`) holding the
  tasks for the next server.

## 3. Goals, non-goals, anti-goals

Goals
- G1. A machine offers named operations, each a command written on the machine
  that runs it, each marked `restarts` or not. A runner machine's are in its
  updater's roots file; the server's in its data dir.
- G2. The TUI, the WebUI and the CLI list a machine's operations on its row and
  run one. The server row has them too.
- G3. An operation that does not restart is run without the task confirmation:
  nothing ends.
- G4. How each operation ended is on the machine's row, per operation name,
  and the server's survives the server's own restart.
- G5. Today's `update` entries and `runner update` keep working unchanged.

Non-goals
- Automatic or scheduled operations; draining; rollback (operator, 2026-12-19,
  carried from runner update and issue bc2d5a04 [3]).
- A fleet-wide "server, then every runner" sequence (bc2d5a04 [2]). Each
  machine is run on its own; a sequence can be built on this later.
- Shipping binaries from the server.
- Operations on a machine that has no runner and is not the server.

Anti-goals
- A caller that can make a machine run a command not written on that machine.
  (Carried from runner update; the server's commands are written in its data
  dir, on its host.)
- An operation marked `restarts: false` that is offered with a task
  confirmation, or one marked `restarts: true` offered without it.
- A runner or server that fails to start because its file carries an entry
  shape its binary does not know (§6).

## 4. Mechanism

### 4.1 Runner machines: the roots file

The `update` list keeps its key and gains two optional fields per entry:

```json
"update": [
  {"target": "self",   "argv": ["/usr/bin/python3", "/abs/checkout/scripts/build_and_restart_all.py"]},
  {"target": "self",   "name": "helpers", "restarts": false,
   "argv": ["/usr/bin/make", "-C", "/abs/checkout", "helpers"]},
  {"target": "guest1", "argv": ["/abs/update-guest1.sh"]},
  {"target": "guest1", "name": "helpers", "restarts": false, "argv": ["/abs/helpers-guest1.sh"]}
]
```

- `name` defaults to `update`; `restarts` defaults to `true`. An entry written
  before this change is the operation `update` that restarts, as today.
- `name`: 1–32 bytes of `[a-z0-9-]`, starting with a letter. The pair
  `(target, name)` is unique in a file.
- The other rules stay: absolute `argv[0]`, no shell, a reread that fails keeps
  the last good configuration.
- `restarts` is the operator's statement about the command. The server
  trusts it; it cannot check it.

### 4.2 The server: `<data-dir>/maintenance.json`

```json
{"maintenance": [
  {"name": "update", "restarts": true,
   "argv": ["/usr/bin/python3", "/abs/checkout/scripts/server.py", "update"]}
]}
```

- Same entry rules as §4.1 without `target` (the server is the target).
- Read when an operation is requested and when the server row is built; a file
  that does not parse is reported on the server row (`maintenance_error=`) and
  offers nothing. Absent file: the server offers nothing.
- Kept in the data dir beside `notify-hook`, the server's other hand-written
  command (operator, 2026-12-19: the server keeps its configuration in its data
  dir, not under the home directory). Unlike `notify-hook` it is read at each
  use, not once at startup: an edit applies without a restart.

### 4.3 What the runner tells the server

The runner advertises `(target, name, restarts)` per entry. A new
`RunnerMessage` `maintenance_targets` carries them, sent after a
`RunnerHelloResponse` with a new bit `reads_maintenance_targets` (from
`reserved2`), after the answer and after every reread, as `update_targets` is
today. A runner whose server did not set the new bit sends `update_targets` as
today, entries named other than `update` omitted. The server reads both;
`update_targets` means every listed target offers `update`, restarting.

The list must fit one control datagram (the control-message rule): the parser
bounds the entry count and lengths so the encoded message stays under the
budget, and a test pins the bound against the worst case.

### 4.4 The request

Two `TaskControlKind`s, because each kind is gated on one capability bit
(`authority/need.go`, `centralCap`): `runner_maint` with `{prefix, name,
force}` (a runner, by 8–32 hex of an identity, as kick) and `server_maint` with
`{name, force}`. `runner update` is `runner_maint` with the name `update`.

**One updater per machine.** A machine's operations all come from one runner's
roots file: the updater is the connected runner whose advertised list has any
entry resolving to the key, whatever its name. Two runners advertising entries
for one key make that key `ambiguous_updater` for every name, as two `update`
entries do today. (Splitting a machine's operations across two files gains
nothing: the updater is the machine that can reach the target, and it has one
roots file.) So `RunnerInfo` carries one updater and its list of operations.

For a **runner machine** the server does what `runner update` does today:
1. find the target runner (`not_found`, `ambiguous_prefix`);
2. find the updater as above (`no_updater`, `ambiguous_updater`); an updater
   with no entry of that name → `unknown_operation`, listing the names it
   offers;
3. if the operation restarts: the live tasks of every runner of the key, and of
   runners relayed through them; any and no `force` → `in_use` naming them. If
   it does not restart: no task check;
4. `already_running` while any operation of the same key holds the per-key
   lock: one operation per machine at a time, whatever its name (two `make`
   runs in one checkout collide as surely as two updates);
5. send the updater the request with target and name; a runner without the new
   feature bit `runner_maintenance` is sent today's `run_update`, and only
   for the name `update`;
6. answer `started`, naming the updater.

For **the server**:
1. read `<data-dir>/maintenance.json`; no entry with the name →
   `unknown_operation` listing what it offers, or `not_configured` without a
   file;
2. if it restarts: every live task the server holds counts; any and no
   `force` → `in_use` naming them. (A deliberate server restart holds tasks
   and re-adopts them, but a held task is still a task whose session pauses;
   the operator is asked, as for a runner.) If it does not restart: no task
   check;
3. `already_running` while a server operation holds the server's lock;
4. write the start record (§4.6), start argv detached (§4.5), answer `started`.

The lock ends, for a runner machine, as today (command exit, key return,
updater disconnect, 30 minutes); for the server, at command exit, at the
server's own exit (a new server starts unlocked) or after 30 minutes.

### 4.5 Running the command

The updater runs a runner operation exactly as `run_update` does today, the
log file named `<state>/harness/runner-update/<target>-<name>.log` (the
`update` operation keeps `<target>.log`).

The server runs its operation the same way, with the same spawn code moved out
of `runner/` to a package both daemons import: on Linux with a reachable user
manager a transient unit (`systemd-run --user --collect --wait
--property=KillMode=process`, the server's PATH), outside the server's own
unit's cgroup, so `systemctl --user restart` of the server's unit does not end
the command that asked for it; else its own session; on Windows detached. Its
output appends to `<data-dir>/maintenance/<name>.log`.

### 4.6 Records: how an operation ended

One record per `(machine, name)`: when it started, the command's state
(`pending`, `exited <n>`, `not configured`, `could not start`, and a new
`lost`), and for restarting operations the return (`not back yet`, `back on
<rev>`, same build or not, `not back after 30m`).

- **A restarting operation's exit is often never seen, and that is normal.**
  The daemon restarts under the command, and the wait for its exit dies with
  the old process: a self-update of a runner today, and a server whose unit
  is restarted synchronously by `restart.py` (`scripts/restart.py:344-371`;
  an unregistered slot restarts from a detached child, so there `exited 0`
  is seen first). Such a record keeps its command state `pending`, shown as
  "restarted before it exited", and the return is what says it worked. It is
  not `lost`.
- `lost` is only for a **non-restarting** operation whose updater (or the
  server) went away before its exit was seen: something unexpected happened.
- The return counts only within 30 minutes of the start, for the server as for
  runners: a restart days later is not credited to an old operation.
- Runner machines: kept in memory per `(key, name)`, as `last_update` is today.
- **The server's records are written to `<data-dir>/maintenance-last.json`** at
  every change of state: start, exit, return, the 30-minute end. The new server
  reads the file at startup: a restarting record started under 30 minutes ago
  gets `back on <this server's rev>` (same build or not, against the rev written
  at start); a non-restarting one still `pending` becomes `lost`. A restarting
  record whose server is still the same process 30 minutes after the start reads
  `not restarted` (with the exit, when seen).

### 4.7 What the operator sees

- `ls`: on a runner row `maint=<name>[,<name>…]@<updater host>` or
  `maint=none` (replacing `update=`), and one `last_<name>="…"` per record
  (replacing `last_update=`); on the server line `maint=<names>|none` and its
  records. `--json`: `maintenance: {updater_id, updater_host, ops: [{name,
  restarts}], last: [{name, …record}]}` on each runner and on the server.
- TUI runners table, any row including the server's: `u` opens a list of that
  machine's operations, each with what it does to tasks:

  ```
   host1: maintenance
   ▸ update    restarts — 2 tasks end
     helpers   no restart
  ```

  Choosing a restarting one asks once, listing the tasks, and sends `force`,
  as today; a non-restarting one runs on choice. With one operation offered,
  `u` goes straight to it. No operation: the list says so and why (`none
  offered`, or the file error).
- TUI runner detail (and the server row's detail): the offered operations and
  each record.
- WebUI runner card and server card: `⟳ Maintenance…` opening the same list,
  the same confirmation rule; the records in the card.
- CLI: `runner maint <id> [<name>] [--force]`, `server maint [<name>]
  [--force]`; without a name, the machine's operations are listed.
  `runner update <id> [--force]` stays, as `runner maint <id> update`.
- MCP: write tools for both, as `runner update` is.

### 4.8 Authority

- A runner machine: `runner_enroll` within the caller's enrollment reach, as
  today, for every name.
- The server: a new capability bit, `server_maint` (no scope: there is one
  server), §9 D9. Not operator-only: a grantable bit, as every action but
  re-granting is. 42 bits are in use; the WebUI's 53-bit budget leaves room.

### Amendments (as built)

- **A runner machine is gated on `runner_maint`, not `runner_enroll`**
  (2026-12-22, `2026-12-22-runner-maint-bit-design.md`; replaces §4.8's first
  item). A grant condition can name the runners and the operations; a name
  outside it answers `outside_condition`. The updater is looked for among every
  connected runner, whether or not the caller reaches it.
- **The list's bound is a sum, not a count.** At most 16 entries, and their
  targets and names together at most 1100 bytes
  (`protocol.MaxMaintenanceListBytes`): 16 entries at the field maxima would
  not fit one datagram. A file past it is refused at parse, saying so.
- **The shared spawn package is `runner/hostspawn`**, under `runner/` so the
  guard that every runner spawn goes through `runner/hostcmd` keeps scanning it.
- **`runner update` keeps its own request kind.** The server answers it as
  `runner_maint` of `update`, in the old words; the screens send `runner_maint`.
- **No name asks what a machine offers.** The request carries an empty name
  and `unknown_operation`'s list is the answer (`ok`): no further kind.
- **The server counts every runner's live tasks**, not those of the runners
  the caller's runner reach covers: with that reach, a holder of `server_maint`
  with a narrower scope counted none and restarted past them (a test found
  it). The caller is shown the ids of the tasks it can see.
- **`ls --json`'s `updater_id` / `updater_host` / `last_update` are replaced**
  by `maintenance` (and `server_maintenance`), as D10 replaced the text fields.
- **The TUI's server row exists while the listing carries the server's host
  reading** (which it reads every 30 s); the WebUI's server card shows when
  the listing carries either that reading or the server's maintenance.
- **A restarting operation asks even when no task runs**, saying so: the
  question is about the restart, not only the tasks.
- **A restarting server record the next server finds older than 30 minutes
  ends as `not back after 30m`**, where §8 said it "gets nothing": left
  `waiting`, it read "not back yet" with no end (final review).
- **The lock and the return watch are held apart.** The server's lock is the
  run, not its name, so a past run's timer or exit cannot free a later run of
  the same name; on a runner machine a restarting run waits for the key's
  return per (key, name), so starting `helpers` meanwhile does not drop
  `update`'s watch (final review).
- **The data dir's path stays out of answers and the server row**: an
  agent with `runner_view` reads `maintenance_error`; the file's name is
  enough.

## 5. Approaches

| | A. named operations on the existing entries (chosen) | B. a second special case per need | C. a server-held catalog of commands |
|---|---|---|---|
| shape | `update` entries gain `name` / `restarts`; the server's in its data dir | `runner helpers`, `server update` as their own verbs, wire and UI | the server keeps every machine's commands and sends them |
| next new operation | one line in a file | a new verb, wire and UI per need | one edit on the server |
| what a caller can make a machine run | only what that machine's file names | same | anything the server holds |
| cost now | reworks `runner update`'s wire and UI the day it landed | least now | a new command path server → runner |

A was chosen (operator, 2026-12-19, after the sketch of the list on the row).
B was the cheaper road to a server button; the operator expects more operations
of this kind, and B builds the UI and wire once per need. C contradicts
runner update's anti-goal 1 and its decision 9.

## 6. Rollout

- The roots file's parser refuses unknown fields, and a runner stops at start
  on a file that does not parse. Binaries first; `name` / `restarts` entries
  only after every runner that reads the file runs the new build. An entry
  without them is read by both builds.
- The wire change appends: a `RunnerMessageType`, a `RunnerRequestType`, a
  `RunnerFeatures` bit, a `RunnerHelloResponse` bit, two `TaskControlKind`s, a
  command state, and fields on `RunnerInfo` and `ListResultBody` behind
  reserved bits. Server first, then the runners
  (`scripts/wire-skew-check.sh`).
- During the skew: a new server with an old runner offers `update` only, via
  `update_targets` / `run_update`; an old server with a new runner gets
  `update_targets` without the other names.
- `RunnerInfo`'s existing `updater` / `last_update` fields stay filled for the
  `update` name while old clients exist (the schema is append-only); the new
  clients read the new fields.

## 7. Surfaces

| surface | verdict |
|---|---|
| CLI | `runner maint`, `server maint`, `runner update` kept as an alias |
| TUI runners table (runner rows and the server row) | `u` → the operation list; confirmation only for a restarting one |
| TUI command line | the same verbs, one parser |
| TUI runner detail / server detail | offered operations and records |
| WebUI runner card, server card | `⟳ Maintenance…` → the same list and rule; records on the card |
| WebUI command line | the same verbs |
| MCP | write tools |
| `ls`, `ls --json` | `maint=` and per-name records on runner rows and the server line |
| `caps` catalog | ~~`runner_enroll`~~ `runner_maint` (2026-12-22) names `runner maint`; the new `server_maint` bit, its own entry, names `server maint` |
| capability pickers (TUI / WebUI re-grant, Compose) | the new bit appears as every bit does |
| docs | `docs/operations.md` (the runner update section becomes the maintenance section), `docs/tui.md`, README row |

As built (surface-parity walk, 2026-12-19): every row above is in place.
Checked live on a dummy harness whose runner's roots file offers `update`
(a script exiting 3) and `helpers` (`restarts: false`, touching a file) for
itself, with a task live on it, and whose data dir holds a `maintenance.json`
offering `logs` (`restarts: false`) and `update` (a script that stops the
server with SIGTERM and starts it again with the same argv):
- CLI: `runner maint <id>` lists both; `helpers` started with no `--force` and
  ran; `update` refused `in_use` naming the task, then started with `--force`,
  its record `exit 3, not back yet`. `server maint` lists both; `logs` ran;
  `update` refused `in_use`, then with `--force` the server restarted under the
  command and the next server's record read `restarted before it exited, back
  on <rev8> (the same build)`, the live task re-adopted.
- TUI (tmux, 200x50): `u` on the server row listed `logs` / `update` with what
  each does to tasks; choosing `update` asked one y/n listing the task; `n`
  sent nothing. On the runner row, `helpers` ran on Enter with no question;
  `d` showed `maint:` and `last helpers:`.
- WebUI (Playwright): both cards' `⟳ Maintenance…` listed their operations;
  `update` on the runner card asked once listing the task and, confirmed, its
  record appeared on the card.
Not run live: a server registered as a unit restarted by a server operation
(the unit path itself was checked when `server.py register` landed), Windows,
and a guest's `helpers` entry through `kvm-runner.py provision`.

## 8. Testing

- Roots file: `name` / `restarts` parse with their defaults; a duplicate
  `(target, name)`, a bad name, and the size bound are refused; a file of
  today's shape reads as `update` restarting.
- Server file: parses, refuses the same, absent → nothing offered, broken →
  `maintenance_error` on the server row.
- Server, runner machine: each refusal beside a success, per name;
  `unknown_operation` lists the offered names; no task check for a
  non-restarting name (a live task and no `force` → `started`) and `in_use`
  for a restarting one; the lock spans names on one key; a runner without
  `runner_maintenance` is sent `run_update` for `update` and nothing else.
- Server, the server: `in_use` / `force`; `not_configured`; the record file
  written at each change; at startup a restarting record under 30 minutes old
  gets `back on <rev>` (same build or not) and keeps `pending` as "restarted
  before it exited", one older than 30 minutes gets nothing, and a
  non-restarting `pending` one becomes `lost`.
- One updater per machine: two runners advertising one key, under different
  names, are `ambiguous_updater` for both names.
- Spawn: the moved package keeps its existing tests; the server's spawn is the
  transient unit's argv when a user manager answers.
- `verify_authz`: `server maint` without `server_maint` refused, with it
  allowed; a runner-machine name outside the enrollment reach refused.
- Wire: the advertised list at its bound fits one datagram.
- Live, dummy harness: two runners, one offering `update` and `helpers` for the
  other; `helpers` runs with a task live and no confirmation; `update` asks.
  The server with a `maintenance.json` whose `update` restarts the dummy
  server through its registered unit: the record reads `back on <rev>` after
  it returns. TUI and WebUI both driven.

## 9. Decisions

| # | Decision | Decided-by |
|---|---|---|
| 1 | Generalize to named operations now, rather than a server-update special case | operator, 2026-12-19 (proposal [4]) |
| 2 | Each operation says whether it restarts; only restarting ones ask about tasks | operator, 2026-12-19 (the sketch) |
| 3 | The server's operations live in its data dir | operator, 2026-12-19 |
| 4 | No automatic rollback; a failed server update is fixed by hand | operator, 2026-12-19 (bc2d5a04 [3]: rollback machinery would cause failures of its own) |
| 5 | The roots file keeps the `update` key; entries gain optional `name` (default `update`) and `restarts` (default `true`) | author (runner update D11: renaming touches every runner's file for no behaviour) |
| 6 | One operation per machine at a time, across names | author (two commands in one checkout collide) |
| 7 | A restarting server operation asks about the server's live tasks, as a runner's does | author (a held task's session pauses; asking costs one confirmation) |
| 8 | The server's records persist in its data dir; runners' stay in memory | author (only the server's own restart erases the record it describes) |
| 9 | `server maint` is gated on a new bit, `server_maint` | operator, 2026-12-19 (reusing `runner_enroll` or `runner_admin` would silently give "restart the server" to every holder granted that bit for its own purpose) |
| 10 | `ls` replaces `update=` / `last_update=` with `maint=` / `last_<name>=` | author (one field per concept; no external parser of these rows is known) |
| 11 | The spawn code moves to a package both daemons import | author (one spawn path; the server needs exactly the runner's) |
| 12 | One updater per machine: all of a machine's operations come from one roots file | author, after the builder check (the updater is the machine that reaches the target; one updater keeps `RunnerInfo` and the ambiguity rule as they are) |
| 13 | Two task-control kinds, `runner_maint` and `server_maint` | author, after the builder check (one capability bit per kind) |
| 14 | A restarting operation's unseen exit is normal (`pending`, "restarted before it exited"); `lost` is only for a non-restarting one; a return counts within 30 minutes; the server's record file is written at every change | author, after the builder check (the synchronous unit restart kills the old server before the command exits) |

## 10. Left to the builder

The exact datagram bound (entry count and lengths) with its test; the package
name for the shared spawn code; the TUI list's layout; the WebUI menu's
layout; the wording of the records and refusals; the cache, if any, of
`maintenance.json` between reads.
