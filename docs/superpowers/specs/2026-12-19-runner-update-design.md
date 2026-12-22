# runner update — an Update action on a runner's row that runs the update its host already knows — Design

Date: 2026-12-19

Status: IMPLEMENTED (2026-12-19). Issue 0fed5262. §4 is amended where the code
had to differ: see "Amendments" at its end.

## 1. Intent

Each time a change lands that the runners run, the operator updates the runners
by hand, one host at a time, typing the same commands every time. The operator
does not want an automatic update. The operator wants to say "update this
runner" from the TUI or the WebUI, the way the runner's row already offers Kick
and Log (operator, 2026-12-19).

The procedures differ per kind of runner, and the differences that were
accidental were removed first (7b46dec0). Three kinds remain:

| kind | runners | update |
|---|---|---|
| (a) runs from a checkout | the landing host, a Windows host | `scripts/build_and_restart_all.py` on that host (`--pull` where main does not land) |
| (b) KVM guest | two guests | on the VM host: `kvm-runner.py ... provision`, then `systemctl --user restart agent-runner-<slot>.service` in the guest |
| (c) ansible | one remote host | the playbook, run from the landing host |

Kinds (b) and (c) are not updated by the runner being updated. Another machine
runs the update.

## 2. The code today

- `runner kick` is the model for an action on a runner's row. The request is
  `TaskControlKind_RunnerKick`, routed as infrastructure (`server/routes.go`).
  It is gated on `runner_enroll` within the caller's enrollment reach
  (`server/runner_kick_handler.go`). It names the runner by 8-32 hex of its
  identity and refuses a runner with live tasks unless `--force`. Then it sends
  that runner a `RunnerRequest{Kind: leave}`. The TUI's runner table has
  `x` kick and `l` log (`tui/keys.go`). The new WebUI's runner card has
  `📜 Log` and `⏏ Kick` (`webui/static/next/manage/runners.js`).
- The roots file (`--roots-file`, `runner/roots.go`) is the runner's own
  configuration. Every kind above starts its runner from one. The runner
  rereads it while it runs (`runner/roots_watch.go`). A reread that fails is
  logged, and the last good configuration stays in use. On a reread, the runner
  sends `RunnerConfig` to the server (`message.bgn`, "RunnerConfig"). At
  connect, the roots travel inline in `RunnerHello`, and in `RunnerHelloBody`
  only when the hello does not fit one datagram (`body_streamed`). The hello's
  flag byte has no reserved bit left, so a new inline field is gated on the
  hello's `version`, as `build` and `features` are. The parser refuses unknown
  keys (`DisallowUnknownFields`). At start, a file that does not parse stops
  the runner.
- A runner key is shared: any number of runners may authenticate with one
  (`server/runnerkeys.go`). The default key is one per user home, so every slot
  on a host, and every slot in a guest, has the same key.
  `build_and_restart_all.py` restarts every live slot on its host. Since
  2026-12-04 the fleet runs one runner per machine, but a guest can still carry
  two slots.
- An enrolled runner key has a label (`server/runnerkeys.go`). Labels are not
  required to be unique. `ls` shows a runner's `key=<label>` and its build
  `rev=`.
- The server emits operator notifications from its own handlers
  (`fireIdleNotify` in `server/await_idle_handler.go`).
- `build_and_restart_all.py` already survives restarting the runner it runs
  under. It restarts that slot last, through a systemd-run timer on a
  registered Linux unit, or detached with `--stop-first`.

## 3. Goals, non-goals, anti-goals

Goals
- G1. `runner update <runner-id> [--force]` on the CLI. The TUI runner table
  and the WebUI runner card offer it beside Kick and Log.
- G2. The command run for a target is written in a roots file, on the machine
  that runs it. The server only names the target.
- G3. One runner may update its own machine (kind a) or other machines
  (kinds b, c).
- G5. The unit of an update is a runner key: a machine, with every slot on it.
  The commands above update a whole machine, so a narrower unit would promise
  something they do not do.
- G4. The operator sees how the update ended on the rows of the machine's
  runners (`last_update`): the command's outcome and whether the machine came
  back, and on which build. Not in the notification feed (amended, operator,
  2026-12-19: see decision 10).

Non-goals
- Automatic or scheduled updates (operator, 2026-12-19).
- The server shipping binaries (issue 0fed5262 proposal [0]).
- Draining a runner before the update (issue dc91affd). Tasks do not hold an
  update back: the operator updates with tasks running, as `ra` does today
  (operator, 2026-12-19). They are named before they end (§4 step 2, §7).
- The sudo password of the ansible kind. That host's entry runs what can run
  without one, which is the operator's to arrange in the playbook.
- Any rollback.

Anti-goals
- A server, or a holder of an operator capability, that can make a runner run a
  command not written on that runner's machine.
- A runner that fails to start because its roots file names `update` before its
  binary knows the key (§6).

## 4. Mechanism

**The roots file.** A new optional key, `update`, holds a list of entries:

```json
{"roots": [...], "max_tasks": 4,
 "update": [
   {"target": "self", "argv": ["python3", "/abs/scripts/build_and_restart_all.py"]},
   {"target": "lab-s2", "argv": ["/abs/update-lab-s2.sh"]}
 ]}
```

- `target` is `self`, an enrolled key's label, or 8-64 hex of a key.
- `argv` is run as it is: no shell, no template. A procedure of several steps
  is a script.
- The parser refuses an entry with an empty `argv`, a duplicate `target`, or a
  relative `argv[0]` (the runner's working directory is not the operator's).
  The roots file's existing rule holds: a reread that fails keeps the last good
  configuration.

**What the runner tells the server.** The hello and `RunnerConfig` gain the
list of target strings, without their argv: inline in the hello behind a
`version` step and in `RunnerHelloBody` when the body is streamed, and in
`RunnerConfig` behind one of its reserved bits. The server resolves each
string at the time of an update, against the enrolled keys:
- `self` means the advertiser's own key.
- A label must match exactly one key.
- A hex prefix must match exactly one key.

A new `RunnerFeatures` bit, `runner_update`, says the runner answers the new
request. A runner without the bit is never sent it.

Two slots of one machine that both list entries resolve to the same key, so
every update of that key finds two updaters and is refused
`ambiguous_updater`. Entries go in one slot's file per machine.

**The request.** `TaskControlKind_RunnerUpdate` with the target runner's
identity prefix and `force`. It is gated as kick is: `runner_enroll` within the
caller's enrollment reach, over the target. The server:
1. finds the target as kick does (`not_found`, `ambiguous_prefix`);
2. collects the live tasks of every connected runner with the target's key,
   and of runners relayed through any of them. With any and no `force`, it
   answers `in_use` naming them. The CLI then needs `--force`, the same rule as
   kick. The TUI and the WebUI ask once, in a confirmation that lists those
   tasks, and that confirmation sends `force`: no refusal followed by a second
   offer;
3. finds the updater: the connected runner(s) with `runner_update` whose
   advertised list resolves to the target's key. None: `no_updater`. More than
   one: `ambiguous_updater`, naming them;
4. refuses `already_running` while an earlier update of the same key holds the
   double-press lock, so that two provisions of one guest never run at once.
   The lock is kept in memory per key and is released at the first of: the
   updater's `update_ended`, the target key's return (below), the updater's
   disconnect, 30 minutes. A server restart forgets it. The lock says nothing
   about whether the update worked; that is the return below;
5. sends the updater `RunnerRequest{Kind: run_update}` with the target string
   as the updater advertised it;
6. answers `started`, naming the updater.

**The updater.**
- It looks the string up in its current roots file and starts `argv` detached
  from its own lifetime. The command must survive the runner's exit and the
  restart or stop of the unit the runner runs in: a VM host's runner restarted
  during a long `provision` of a guest must not take the provision with it.
  On Linux with a reachable user manager, it runs as a transient unit
  (`systemd-run --user --collect --unit=harness-runner-update-<n>`), outside
  the runner's cgroup; without one, in its own session. On Windows, as a
  detached process outside the runner's job and console.
- stdout and stderr go to `<state>/harness/runner-update/<target>.log`,
  appended, with a header line naming the time and the request.
- The runner logs the start and the exit in its own log (readable with
  `runner log`).
- When the command exits while the runner lives, the runner sends a
  `RunnerMessage` of a new `RunnerMessageType`, `update_ended`, with the target
  and the exit code. The server turns it into an operator notification:
  `runner update <label>: command exited <n> (log: <updater label>:<path>)`.
  The exit code is the command's, not the update's: `build_and_restart_all.py`
  exits 0 before its detached build or its self-restart timer has run, and 0
  when its debounce skipped everything.
- What says the update happened is the target coming back. For 30 minutes
  after `started`, the server watches for a runner with the target's key to
  register, and notifies `runner update <label>: back on <rev>` (or
  `... back on <rev>, the same build as before` when the revision did not
  change). After 30 minutes without one: `runner update <label>: not back
  after 30m`. This covers a self-update, whose updater is gone before any
  `update_ended`.
- If the string is no longer in the file (it was edited after the hello), the
  runner answers `update_ended` with a distinct `not_configured` code and starts
  nothing.

**What the operator sees.**
- `ls` and `ls --json` give each runner an `update=<updater label>` field, or
  `update=none` when no connected runner advertises it. The field is printed
  when it is `none` too: the absence of an updater is a measurement.
- The TUI's `d` on a runner shows the same.
- The Update control is offered on every runner. On one with `update=none` it
  answers `no_updater` with the reason. It is not hidden, so the operator
  learns why it does not work.

### Amendments (as built)

- **The gate is `runner_maint`, not `runner_enroll`** (2026-12-22,
  `2026-12-22-runner-maint-bit-design.md`; replaces decision 5 and the gate in
  "The request" above). Its reach is the bit's scope over the key's binding, or
  a grant condition that names the key. The live tasks the caller may not see
  are counted in the answer.
- **How the targets travel.** Not in the hello and `RunnerConfig`: the hello's
  flag byte has no reserved bit left, and `RunnerHelloBody` is decoded with no
  version, so a field there needs a hello version step and a second copy in
  the streamed body. `RunnerHelloResponse` takes `reads_update_targets` from
  `reserved2`, and the runner sends a `RunnerMessage` of its own,
  `update_targets`, only after an answer carrying it: after the answer and
  after every reread (with the configuration report). The list is bounded
  (8 x 64 bytes) to fit one datagram. An old server never sets the bit; an old
  runner never sends the message.
- ~~**The updater is looked for within the caller's reach.**~~ Reversed
  2026-12-22 (runner-maint-bit spec M8): it is looked for among every connected
  runner. A grant limited to the target would otherwise always find
  `no_updater`; the caller cannot choose the updater, its roots file does.
- **Order of the refusals.** `no_updater` and `ambiguous_updater` come before
  `in_use`: a `--force` cannot help an update nobody can run.
- **`ls` names the updater by hostname** (`update=<host>`, `--json`
  `updater_id` and `updater_host`): the row carries the updater as a runner
  identity and hostname.
- The TUI key is `u` on the runners table.
- **No notifications** (decision 10, amended): `update_ended`, the key's
  return and the 30-minute end fill the key's last-update record
  (`RunnerUpdateRecord`, on `RunnerInfo` behind a bit from reserved) instead
  of emitting operator notifications.

## 5. Approaches

| | A. command in the runner's roots file (chosen) | B. command kept by the server | C. a server-defined action run in a task |
|---|---|---|---|
| where the command lives | the machine that runs it | the server | the server |
| what the server can make a runner run | only what that machine's file names | any command | any action's command |
| editing | that host's file, reread while the runner runs | one place, from a UI | one place |
| tied to a task | no | no | yes: a task must exist to run in, and a self-update ends it |

A was chosen (operator, 2026-12-19): the action belongs to the runner's row, not
to a task, and the roots file already exists on every runner. C was the cheaper
first proposal and was rejected for being tied to a task (operator,
2026-12-19). B was not proposed by the operator. The author ranks it below A
because it opens a server-to-runner command path that A does not need.

## 6. Rollout

The roots file's parser refuses unknown keys, and a file that does not parse
stops a runner at start. The order is therefore:
1. land, and update every runner by today's procedure, so every runner's binary
   knows `update`;
2. only then add `update` entries to the roots files.

The change appends a `RunnerRequestType`, a `RunnerMessageType`, a
`RunnerFeatures` bit, and a list inline in the hello (a `version` step), in
`RunnerHelloBody` and in `RunnerConfig` (a reserved bit).
`scripts/wire-skew-check.sh` is run, and the server is restarted before the
runners.

## 7. Surfaces

| surface | verdict |
|---|---|
| CLI | `runner update <runner-id> [--force]`; with live tasks, `--force` is required and the `in_use` answer names them, as kick's does |
| TUI runner table | a key beside `x` kick and `l` log; one confirmation that lists the tasks that will end, and sends `force` |
| TUI command line | the same verb, one parser |
| WebUI (new) runner card | `⟳ Update` beside `📜 Log` and `⏏ Kick`; one confirmation that lists the tasks that will end, and sends `force` |
| WebUI command line | the same verb |
| WebUI (old page) | n/a: frozen |
| MCP | a write tool, as kick is |
| `ls`, `ls --json`, TUI runner detail, WebUI runner card | `update=<updater label>` or `update=none` |
| ~~notification feed~~ | ~~`update_ended`, one line per run~~ — dropped (operator, 2026-12-19): the outcome is `last_update` on the machine's rows (`ls`, `--json`, the TUI runner detail, the WebUI card) |
| `caps` catalog | ~~`runner_enroll`~~ `runner_maint` (2026-12-22) names `runner update` |

As built (surface-parity walk, 2026-12-19): every row above is in place. The
TUI key is `u`, and the TUI runner table gets no column (the detail and `ls`
carry the updater; the table's width is spent). Checked live on a dummy harness
with two runners, one updating the other: the CLI (started, the command's exit
3 and its log, `in_use` naming the task, `already_running`), the TUI (`u`, one
question listing the task, `y`, the notifications in the notify pane), the
WebUI card (`update: boxb` / `none`, the confirmation, the result and the
notification). The return notification (`back on <rev8>, the same build as
before`) was seen when a second runner of the target's key registered. Not run
live: an update that restarts its own runner, and Windows.

## 8. Testing

- The roots file: `update` parses. A duplicate target, an empty argv and a
  relative `argv[0]` are refused. An old file without `update` still parses.
- Server: each refusal (`not_found`, `ambiguous_prefix`, `in_use`,
  `no_updater`, `ambiguous_updater`, `already_running`) beside a success. The
  updater is resolved by `self`, by label and by key prefix. A runner without
  the feature bit is never sent the request.
- Runner: `run_update` starts the configured argv with output to the log file.
  `update_ended` carries the exit code, and `not_configured` is answered for a
  string no longer in the file. The command survives the runner's exit (a test
  that kills the runner process and sees the child finish). On Linux, the
  spawn argv is the transient unit's when a user manager answers.
- Server: the return watch notifies `back on <rev>` when a runner with the key
  registers, the same-build variant, and `not back after 30m`; `already_running`
  ends on each of its four ends.
- `verify_authz`: the refusal without `runner_enroll` and outside the reach,
  with a negative control.
- Live, on a dummy harness: two runners, one updating the other with a script
  that touches a file and exits 3. The notification says exit 3. The same with
  `self`, where the script restarts the runner, and `back on <rev>` follows.
  On a host whose runner is a user unit: the unit restarted during a long
  update script, and the script still finishes.
- Live, by the operator: Update on a guest from the TUI, the updater being
  its VM host's runner.

## 9. Decisions

| # | Decision | Decided-by |
|---|---|---|
| 1 | An operator-triggered action, not an automatic update | operator, 2026-12-19 |
| 2 | Called on the runner, from the runner's row; not a task-bound action | operator, 2026-12-19 |
| 3 | The command lives in the existing roots file | operator, 2026-12-19 |
| 4 | The accidental differences between kinds were removed first (7b46dec0) | operator, 2026-12-19 |
| 5 | ~~Gate and reach as kick: `runner_enroll` within the enrollment reach~~ Replaced 2026-12-22: the bit `runner_maint` with a condition naming runners and operations (`2026-12-22-runner-maint-bit-design.md`) | author (the sibling action that ends a runner's tasks); the replacement: operator, 2026-12-22 |
| 6 | Tasks do not hold an update back. The CLI needs `--force` with live tasks, as kick does; the TUI and the WebUI ask once, listing them | operator, 2026-12-19 (a zero-task rule does not match how the fleet is run; `--force` keeps the CLI's rule the same as kick's) |
| 7 | `target` is `self`, a label, or a key prefix; ambiguity is refused | author (labels are not unique, ids change per process) |
| 8 | argv only, no shell, absolute `argv[0]` | author |
| 9 | The server keeps no command and does not send one | author (anti-goal 1) |
| 10 | Outcome on the machine's runner rows (`last_update`, kept in memory per key), not by waiting in the request and not by notification | operator, 2026-12-19 (the first build notified: a notification went to every reader of the feed and out through the notify hook, for an action whose caller held no `notify`); not waiting: author (a build takes minutes; a self-update ends the runner) |
| 11 | The roots file keeps its name and flag | author (renaming would touch every runner's start line for no behaviour) |
| 12 | Rollout: binaries first, entries after (§6) | author (the parser's strictness) |
| 13 | The unit of an update is a runner key (a machine); `in_use` counts every runner with it | author, after the builder check (keys are shared per home; the commands update a whole machine) |
| 14 | The outcome is the target's return, watched 30 minutes; the command's exit code is reported as the command's | author, after the builder check (exit 0 does not mean updated) |
| 15 | On Linux the command runs as a transient user unit, outside the runner's cgroup | author, after the builder check (a unit restart kills its cgroup) |

## 10. Left to the builder

The TUI key (the free letters on the runner table); the wording of the
confirmations; the length limits of a target string and of the list (they must
keep `RunnerConfig` within its datagram or ride its stream, as the roots do).
