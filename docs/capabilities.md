# Capabilities and scope

Each task carries a **capability set** — a server-enforced bitmask of
what control-plane operations it may request (spawn, resume, cancel, the three
session-attach powers, file read / write, local / remote port-forward, an ip
link (`forward_link`, implied by neither port-forward bit),
reading a forward's or an exec's payload, notify, reading the notifications sent to the operator (`notify_view`), prune, board_purge, runner-admin,
enrolling runner keys (`runner_enroll`), running the maintenance operations of runners' machines (`runner_maint`, see [Maintenance operations](operations.md#maintenance-operations-runner-maint--server-maint)), changing a runner's roots and concurrency (`runner_edit`, see [Runner roots](operations.md#runner-roots)), global info, publishing to the board beyond the task's own lineage, publishing to the
board as the operator, keeping a board topic past its TTL (`board_persist`), putting another task on a board topic (`board_member`),
keeping a session's PTY record — switching recording on or keeping a record longer (`record_persist`) — and
deleting one, switching recording off or shortening its retention (`record_delete`),
reading the agents' own transcripts of a task's working directory (`transcript_read`),
creating, editing, running and deleting a server-kept cron schedule and unbinding a task from one (`schedule_edit` / `schedule_run`, see [Schedules](schedules.md)), reading server-kept issues and nothing else (`issue_view`), filing, editing and closing them (`issue_edit`) and answering one — which starts a task (`issue_decide`, which also needs `spawn`, or `resume` for `decide --task`, which resumes an ended task; see [Issues](issues.md)), issuing or re-keying a credential task (`credential_issue`, see [Credential tasks](credentials.md)) and
defining, editing and deleting server-defined actions (`action_admin`, no scope; `action ls` also admits `exec_run` or `exec_host`; see [Actions](operations.md#actions)), reading the server's and connected runners' process logs (`host_log`, no scope; `server log`, `runner log`), choosing a task's worktree mode and skill injection instead of its root's (`worktree_mode`, no scope; `session new` / `schedule new` `--worktree` / `--no-worktree` / `--inject` / `--no-inject`, see [Runner roots](operations.md#runner-roots)), seeing the runners (`runner_view`, no scope; see **Seeing runners** below), moving a task's parent link inside the holder's own subtree (`reparent`, see **Moving a parent link** below)) — and a **target scope** bounding WHICH tasks those
capabilities may be pointed at.

Attaching to a session is three capabilities, not one, because the three
attach modes hand over three different powers. They are checked with
implication (each accepts itself or anything stronger), so a grant of the
stronger one never needs the weaker one alongside it:

| cap | what it allows |
| --- | --- |
| `exec_view` | observe an agent's output, live or recorded — `session snapshot`, TUI grid panes, `session attach --view`, `session stream attach`, `record get`. Not the agent's transcript (`transcript ls` / `get`): that holds what never reached a screen — files it read, subagents, past runs — and is `transcript_read`, a strong-tier bit of its own |
| `exec_cowrite` | additionally type into a session someone else is driving, without evicting them — `session send`, `session exec`, the WebUI preview |
| `exec_control` | additionally take the session over as sole writer, evicting whoever holds it, and own its size — `session attach`, TUI `r` |

`exec_resize` sits beside those three rather than inside them: resizing is
availability (a wrong size makes a full-screen program refuse to draw) while
typing is integrity (it runs commands as that session), so "may drive this
worker but must not resize it" and "may make it readable but must not type into
it" are both grantable, and neither implies the other. It is honoured only
while **no control client is attached** — the size belongs to the control seat
whenever someone holds it, and this lets an observer stand in for an unattended
session rather than fight the human whose terminal defines the size. A control
attach needs no such bit; owning the size is what control means. Like every
other bit it is scoped: an observer's resize is honoured only on a session
inside `exec_resize`'s own scope, so `--caps exec_cowrite,exec_resize
--scope-for exec_resize=ids:<A>` drives several sessions and resizes only A.

`exec_control` is the former `exec_attach` under a name that says which of
the three it is; it keeps the same bit, so every task already holding it
kept exactly the power it had. Watching a worker no longer implies being
able to type into it or kick the operator off it.

Running a command in a task's worktree (`exec`) is two capabilities, one per
place, and neither implies the other:

| cap | what it allows |
| --- | --- |
| `exec_run` | run it **where the task's agent runs**: inside the sandbox of a task under a `sandbox-*` preset, on the runner's host for a task whose agent profile is not isolated. Over a sandboxed task it reaches at most what that task's own agent reaches. Only while the task runs (running or detached), like `file_read` / `file_write` and the forward bits: on an ended task it is refused |
| `exec_host` | run it **on the runner's host**, as the runner's user, whatever the task runs in (`exec --host`), an ended task's remaining worktree included. `--grant-condition exec_host=actions:<id>` bounds it to named actions |

A task's row shows which place `exec_run` leads to for it (`exec_run=sandbox`,
`host`, `refused` or `unknown`; see [Where it runs](exec-ssh-x11.md#where-it-runs)).
Each also lists (`exec ls`) and stops (`exec kill`) the execs of its own
place. On a task that is not isolated both run in the same place, so a
condition on `exec_host` bounds nothing an unconditioned `exec_run` over the
same task cannot do. On any task, a command run through `exec_run` can rewrite
the worktree files a host action reads, so a grant holding
`exec_host=actions:<id>` beside an unconditioned `exec_run` over the same task
shows `warn=action_overlap:exec_run`; and a host action that reads the
worktree is only as narrow as that task's own agent, which writes there too.
`exec_host` was added on 2026-12-22: a task granted `all`
before then holds the old number, keeps `exec_run`, and does not hold it. See
[Where it runs](exec-ssh-x11.md#where-it-runs).

A port forward (`forward`, `ssh -L` / `-W` through the gateway, the raw-connect
panes, a WebUI preview's API target) is split the same way, by where the
**runner's** end is, and by direction. None of the four implies another:

| the runner's end | `-L` / `-W`: it connects out | `-R`: it listens |
| --- | --- | --- |
| **where the task's agent runs**: inside the sandbox of a task under a `sandbox-*` preset, on the runner's host for a task whose agent profile is not isolated | `forward_local` | `forward_remote` |
| **on the runner's host**, whatever the task runs in (`forward --host`) | `forward_local_host` | `forward_remote_host` |

Over a sandboxed task `forward_local` / `forward_remote` reach at most what
that task's own agent reaches; a runner that has no way into that sandbox
refuses the forward rather than opening it on the host. Each bit also lists
(`forward ls`) and stops (`forward kill`) the forwards of its own direction and
place. On a task that is not isolated both places are the same host, so a
condition on a host bit bounds nothing its unconditioned counterpart over the
same task cannot do. The host bits were added on 2026-12-23: a task granted
`all` before then holds the old number, keeps `forward_local` /
`forward_remote`, and does not hold them.

Creating a task and bringing one back are separate grants:

| cap | what it allows |
| --- | --- |
| `spawn` | create a task — `session new` without `--resume`, `--oneshot` included |
| `resume_exact` | re-queue a finished task under its own id exactly as recorded — `--resume <id> --exact`, which refuses every setting flag and takes the task's agent, args, kind, caps and scope from the record |
| `resume` | the same, free to change the prompt, agent, args, kind, caps and scope; implies `resume_exact` |

Neither side implies the other, so `--caps exec_cowrite,resume_exact --scope
ids:<task>` is an agent that drives one session and can bring it back if it
ends, but can create nothing. A resumed task keeps its recorded caps unless
`--caps` re-grants them, even when those exceed the resumer's. An exact resume
with no `--runner` goes back to the runner the task last ran on. Opening a
session without `-d`, new or resumed, takes its control seat and so needs
`exec_control` over it as well; out of that scope it answers `detach_required`.
A task recorded with the old `all` holds `spawn` but not the two resume bits,
and `ls` shows it as a list of names rather than `all`; `caps set` re-grants.
`harness-cli caps` lists the grantable names and the scope forms with a
one-line description of each; `caps --json` emits the machine-readable
catalog.

By default a spawned task gets **no capabilities at all**, scoped to
**subtree** (itself + everything it spawns). An omitted `--caps` grants
nothing — the task can still message its own lineage on the agentboard
(see [Board reach](agentboard.md#board-reach)) and see its own subtree in `ls` / `watch`, but
every control-plane verb (spawn, cancel,
attach, file read/write, forwards, notify, prune, board_purge, runner-admin,
runner enrollment, global info) answers `permission denied` until something
grants it.
The `runners.status` stream goes only to whom `ls` shows runners to — an
operator, or a holder of `runner_view` (for the runners it shows) — and the `notifications` stream only
to an operator or a holder of `notify_view`: a `watch` without `runner_view`
gets no runner events and a `notify-watch` without `notify_view` is refused.
`notify_view` is scoped by the task a notification is from, in the replayed
backlog and live alike: under the default subtree a task reads its own and its
descendants', under `global` every one. An `await-idle` / `await-progress`
notification counts as from the task it watched. One from no task (the
operator's own, an external client's) needs `global`, and one from a pruned
task leaves every subtree. Neither `notify`, which sends, nor `board_observe`,
nor a visibility rank reads the stream, and `notify_view` gives none of them.
The bit was added on 2026-12-23: a task granted `all` before then holds the old
number and lacks it, and `board_observe` read the stream until then.
Nothing a client writes on a pubsub stream is published: every topic's
publisher is the server.
`--caps NAMES` and `--scope SPEC` (on `session new`, also
in the TUI and WebUI spawn surfaces) widen or
redirect that within what the spawner itself holds AND may delegate: the
server grants `caps_child = caps_parent ∩ delegate_parent ∩ requested`,
clamps the scope to the spawner's own reach, and refuses a bit or a scope
rank past its delegation bound (see **Delegation bound** below), so a task
can never exceed its parent. A supervisor
that spawns, restarts and drives workers therefore has to say so —
`--caps spawn,resume,exec_cowrite,notify` — and anything missed afterwards is
`caps set <id> --caps …` on the live task, no restart. `NAMES`
is comma-separated (e.g. `spawn,file_read`, subtractive `all,-spawn`);
`SPEC` is `[<visibility>/]<action>` where each rank is
`subtree | none | global`, the action side also accepting `descendants`
(the subtree without self) or `<base>-self`, plus
`[+ids:<task-id>[,…]]` and `[+vis-ids:<task-id>[,…]]`. `ids:` naming
specific tasks is the everyday form ("this worker may touch exactly
that sibling"); `vis-ids:` is the view-only version of it ("watch that
sibling, touch nothing"). Out-of-scope targets answer *no such task*.

A **visibility rank wider than the action rank** is how a task sees the
whole server while acting on its own subtree — `--scope global/subtree`.

The reverse is allowed too, and deliberately. An earlier version required
`action <= visibility` so that `ls` would be a complete statement of what
a task can reach; it was dropped because it conflated two things this
design keeps apart — *un-enumerable* and *invisible* — and because it
forbade a shape that is actually wanted: an agent that acts only on ids
handed to it over the agentboard and must NOT be able to list the server.
That is `--scope none --scope-for exec_view=global`: cannot enumerate
anything, can look at what it is told about. Under the old rule the only
way to get it was a global visibility rank, which grants exactly the
enumeration the operator was withholding. Task ids are 128 random bits,
so a wide action rank buys no discovery on its own —
`authority/scope.go`'s `Validate` carries the full reasoning, and it
compares the two ranks nowhere.

The exception is a verb with a listing of its own: its rows follow the scope
of the bit it needs, not the visibility half. `forward ls`, `exec ls`,
`issue ls`, `schedule ls` and `record ls` work this way, so the
`exec_view=global` task above does learn the ids of tasks that have a PTY
record. So does `restore --list`, which needs `prune` and shows the id, repo
and prompt of the newest pruned tasks in `prune`'s scope: `--scope none
--scope-for prune=global` shows them whosever they were, though `ls` shows its
holder no other task.

`forward tap`, `exec tap`, `forward kill` and `exec kill` name a forward or an
exec, not a task, and go by the same rule as those listings: what decides is
the scope of the bit (`forward_tap`; `exec_tap`; the forward's or the exec's own
direction and place), and its condition, not whether the caller sees the task.
An id outside that scope answers as one that names nothing, *no such forward* /
*no such exec*, and so does a kill without the bit; a tap without its bit is
`permission denied` whatever the id. A forward in scope but outside the bit's
condition is refused as that; an exec there is *no such exec*.
Until 2026-12-25 the two taps and `forward kill` also needed the task to be
visible: **a bit granted before then over more tasks than its holder sees
(`--scope none --scope-for forward_tap=subtree`) becomes usable once the server
is updated**, with no new grant. `caps audit --all --cap forward_tap` (or
`exec_tap`, or a forward bit) lists the holders and their scope; `--all` adds
the ended tasks, which keep the grant when resumed.

`exec_resize` is the other way round: a resize happens inside an attach, so it
needs an attach bit over the session as well.

Both halves are editable from every surface: `--scope` on the CLI and on the
TUI and WebUI command lines takes the whole grammar, and the **WebUI spawn form / re-grant
dialog** and the **TUI `a` picker** each carry a visibility rank row
(`base に従う` / `subtree` / `none` / `global`, the first meaning "not
stated — follows the action rank") beside the action one, plus a second
task checklist for `+vis-ids:`. In the TUI picker that second set is the
`v` key on a task row, which is why its rows show two boxes.

`--scope-for CAPS=SCOPE` narrows ONE capability, or a comma-separated
list of them, below the task's own scope — `--scope-for
exec_cowrite,file_write=descendants` is "may drive its workers, may not
drive itself". Repeatable; the capability lists must not overlap. It
cannot carry a visibility half, which belongs to the task rather than
to a verb, and it never GRANTS a verb: an override for a bit the task
does not hold sits inert until `caps set` grants it.

`--grant-condition CAPS=COND` narrows one override further: it bounds which
OBJECT inside a target the override's capabilities reach. It attaches to the
`--scope-for` whose capability list is exactly CAPS, so the same command line
carries both. `actions:<32-hex>[,…]` applies to `exec_run` and
`exec_host`, one or both in one override (see
[Actions](operations.md#actions)).

`to:HOST:PORT[,HOST:PORT…]` applies to `forward_local`, `forward_remote`,
`forward_local_host`, `forward_remote_host` and
`runner_admin`, alone or together, and bounds a host and a port as a pair:
`to:db.internal:5432,10.0.0.0/24:80` is those two and nothing else, not every
combination of them. What is compared:

| capability | host | port |
| --- | --- | --- |
| `forward_local`, `forward_local_host` | the host the runner connects to, as the `-L` spec wrote it, at registration and again on every connection | the target port |
| `forward_remote`, `forward_remote_host` | the address the runner listens on (`127.0.0.1` when the `-R` spec gives none) | the listening port |
| `runner_admin` | each candidate of a dial record it adds | its port (a `wss://` URL with no port is 443, `ws://` 80) |

A HOST is a name, `.DOMAIN` (every name strictly below it, not the domain
itself), an IP address, a range in CIDR form (`10.0.0.0/24`), or `*`. An
address holding `:` goes in brackets: `[::1]:22`, `[2001:db8::/32]:22`. A
PORT is `P`, `P-Q` or `*` (every port); one item holds one port or range, so
two ports on a host are two items (`to:a:80,a:443`). Names are compared
lower-cased without a trailing dot, addresses by value (`::ffff:10.0.0.5` is
`10.0.0.5`). **A name is never resolved**: a name entry admits no address and
an address entry no name, so `to:127.0.0.1:8080` refuses `-L
8080:localhost:8080`, and whoever can point an admitted name at an address
still decides where the connection goes. A name ending in a number (`127.1`)
is refused, since a resolver reads it as an address. `*` does not look at the
host at all: it admits every name, every address, and a host no other entry
can (one with a zone, or a character outside a host name).

Two shorter spellings write the same kind of condition, and `ls` / `whoami`
print a condition in the shortest one that fits: `ports:P[-Q][,…]` is
`to:*:P…` (every host on those ports), and `hosts:ENTRY[,…][+ports:P[-Q],…]`
is one `to:` item per entry with those ports, or `*` without `+ports:`.

On `runner_admin`, a record through a relay cannot be added under any
condition: the relay dials its addresses from its own network. `forward_link`
takes no condition.

`runners:RUNNER:OP[,RUNNER:OP…]` applies to `runner_maint` alone and says which
runners' machines `runner maint` / `runner update` may be used on, and for
which operations:

```bash
bin/harness-cli caps set --caps runner_maint,runner_view --scope none \
    --scope-for runner_maint=none \
    --grant-condition runner_maint=runners:gate-1:update,gate-2:update <task-id>
```

- RUNNER is a runner's key, its first 8 or more hex digits, its enrollment
  label, or `*`. The server replaces a label or prefix with the key when the
  grant is written, so moving a label to another key later does not move the
  grant; one that matches no key, or several, is refused. `ls` and `whoami`
  print the key's first 16 digits.
- **A runner named this way is reached whatever the scope**, on a bound key or
  an unbound one. This is the one condition that adds reach. `*` names no
  runner: there the scope decides, and a runner on an unbound key needs it
  global.
- OP is an operation's name (`update`, or any other the machine's updater
  offers) or `*` for every one. An operation outside answers "outside your
  runner_maint condition".
- `runner_view` is there because the verbs take the id `ls` prints. Without a
  condition of its own it shows every runner; the next one narrows it.

`runners:RUNNER[,RUNNER…]`, with no operation, applies to `runner_view` alone
and says which runners it shows:

```bash
bin/harness-cli caps set --caps runner_view --scope none \
    --scope-for runner_view=none \
    --grant-condition runner_view=runners:gate-1,gate-2 <task-id>
```

RUNNER is a key, a prefix or a label as above, looked up among the runners the
granter itself sees; `*` is refused, since the bit without a condition is that.
It only narrows: it changes nothing about which runners a task may open on, and
no scope decides it. See [Seeing runners](#seeing-runners).

`agents:NAME[,NAME…][+args:ARG[:ARG…][,…]]` applies to `spawn`, `resume` and
`resume_exact`, alone or (`resume` with `resume_exact`) together, and says
which agent profiles they start:

```bash
bin/harness-cli caps set --caps spawn,resume --scope subtree \
    --scope-for spawn=none --grant-condition spawn=agents:sandbox-claude,sandbox-bash \
    --scope-for resume=subtree --grant-condition resume=agents:sandbox-claude,sandbox-bash <task-id>
```

- `spawn` names no task, so its override is written `--scope-for spawn=none`,
  for `spawn` alone, and only with a condition.
- NAME is a profile name as `ls` lists it for a runner. The agent is judged
  after it is resolved, whichever way it was chosen: the request, the resumed
  task's record, an issue, a schedule. Anything outside answers
  `agent_not_permitted`.
- **An `--agent-arg` is refused** unless the condition writes it.
  `+args:--model:opus,--verbose` allows `--model opus` and `--verbose`: `:`
  joins the args of one sequence, `,` separates sequences, and a run may pass
  any sequences in any order, whole and compared exactly. Args stored in an
  issue or a schedule are judged too. A byte outside `A-Z a-z 0-9 . _ - / = @`
  in a name or an arg is written `%XX`.
- A prompt beginning with `-` is refused: a wrapper that reads its flags from
  any position would take it as one.
- **Condition every start bit the task holds.** Each condition bounds its own
  bit, so a holder kept to `sandbox-claude` by `spawn` starts any agent through
  an unconditioned `resume` or `resume_exact`, and the reverse. Such a grant
  is not refused; it shows `warn=agents_unbound:<the unconditioned bits>` in
  `ls`, `whoami`, `schedule show`, `caps what-if`, the output of `caps set` and
  both UIs' forms (`agents_unbound` in the JSON forms).
- A schedule is judged when it is created, edited or run by hand. A timer
  firing starts the agent and args stored then, whatever its creator holds now.
- The name is all the server knows. Whether a profile called `sandbox-…` is a
  sandbox is the runner's configuration, and `exec_host` runs programs on the
  host whatever `spawn` is bounded to. That configuration can change while the
  runner runs ([Runner agents](operations.md#runner-agents)), on its machine
  only: the condition then admits whatever the name starts by then. Do not give
  such a holder `file_write`, or an agent on the host, in a root that contains
  `~/.config/harness`.

`agents:STORE[,STORE…]` on `transcript_read` says which transcript stores it
reads (`claude`, `codex`, `pi`, `agy`, `opencode`, `kiro`, `harness-agent`): a
store, not a profile, so `sandbox-claude`'s transcripts are `claude`'s. It holds
for `transcript ls`, `get`, `time` and `usage`, the newest session picked when
none is named included. A runner older than the condition answers
`runner_unsupported` rather than reading every store.

A server older than these two reads a stored `spawn` condition as the bare
bit, so take `spawn` from such tasks before downgrading the server. Design:
`docs/superpowers/specs/2026-12-24-agents-condition-design.md`.

Any other pairing is refused, as are more than 8
conditions, 32 action ids, 8 hosts in one condition, 8 port ranges on one
host, 8 runners in one condition, 8 operations on one runner, 8 agents or
stores in one condition, 8 arg sequences or 8 args in one. `session new`, `schedule new` / `edit`, `credential new` / `rekey`,
`caps set`, `caps approve` and `caps what-if` take it. `caps what-if` prints the
condition in the grant it predicts; the targets it lists are reached only for
the objects the condition admits.

```bash
bin/harness-cli caps set --caps forward_local --scope subtree \
    --scope-for forward_local=ids:<target-id> \
    --grant-condition forward_local=to:db.internal:5432,localhost:8000-8100 <task-id>
```

A condition attenuates by containment: a child's must lie inside its
granter's (a subset of the actions, ranges inside the ranges), a child that
names none inherits the granter's (a task adding a bit it holds conditioned,
with `caps set --caps` and no `--scope`, is refused unless the recorded scope
already carries the condition), and narrowing a parent with `caps set
--cascade` clamps its descendants.

A scope is written whole, so a `--scope` with no `--grant-condition` drops the
conditions the task had, and one with no `--scope-for` puts every capability on
the new base. A task that re-grants another (`caps set`, or a resume with
`--scope`) is refused when that drops or widens the condition, or widens the
range (which tasks it reaches), on a capability it could not grant itself (one
it does not hold, or holds but may not delegate): repeat its `--scope-for` and
`--grant-condition` as `ls --json` shows them (`scope_by_cap`,
`conditions_by_cap`), or leave `--scope` out. An attach bit that a stronger one
implies (`exec_view` under `exec_control`) is compared too, though
`scope_by_cap` lists only the bits held by name; the refusal names it. What is compared is the tasks
reached, not the text: an id already in the task's subtree widens nothing, while
`none` to `subtree` does even for a task with no descendants yet. What the task
sees is not a capability's range: it is bounded only by what the granter sees.
Narrowing such a condition or range is applied with a warning that names it,
since the task cannot put the wider one back (the same when the capability is
grantable but the earlier one was wider than the granter may write); `caps
what-if` run by a task refuses and warns the same way. The operator is refused
and warned of neither.

The TUI's authority picker and both WebUI pages refuse to add a capability to an
override row whose condition does not apply to it, and say so on the row: put it
in another override, or clear the condition first. Emptying the row, or removing
it, takes the condition with it.

A runner in a `runner_maint` condition may be
handed down only by a holder that reaches it by itself: one whose own condition
names it, or whose `runner_maint` is global (and, when it delegates, whose
`--delegate-scope` is global or whose own condition names it). A conditioned bit reaches nothing except
through a gate that checks the object (the port, the action, the dial-record
candidate, the runner and operation, the agent started, the transcript store), and a condition
whose body is unknown shows as `(condition unknown)` and reaches nothing. Rows
in `ls` and `whoami` show `conditions=CAPS:COND`; `--json` carries
`conditions_by_cap`.

All of it is visible per task in `ls`, `whoami`, the TUI detail popup
and the WebUI task rows; `ls --json` and `whoami --json` additionally
carry `scope_by_cap`, the fully resolved capability→scope map, so a
machine reader never redoes the override merge.

`caps reach <id>` resolves it against the listed tasks: per capability, which
tasks this one acts on and which it only sees. `caps reach --around <id>` puts
the task in the middle instead, with the tasks that act on it above and the
tasks it acts on below, each with the capabilities and why they reach (`parent`,
`ancestor`, `id`, `global`). The TUI opens the same picture with `@`, the new
WebUI from the task detail's ⇅ 影響の上下を見る. It covers what capabilities
carry; a parent and its child can message each other without any. Run by a task,
the upper side holds only the tasks that task can see, and says so.

## Seeing runners

`runner_view` decides whether a caller is told anything that lists or
describes a runner. It has no scope: held, every runner is shown, or the ones
its grant condition names; not held, none, **whatever the task's visibility of tasks** — a global view of tasks
shows no runner without it, and a subtree task holding it sees every runner.
Without it:

- `ls` / `ls --tree` print `RUNNERS (not shown: needs runner_view)` and
  `ls --json` has `"runners": []` with `"runners_withheld": true`; `overview`,
  `topology`, the TUI fleet line and the WebUI runner list say the same instead of "none";
- `watch` gets no runner events, and `conns` lists no runner connection
  (other rows still follow the visibility of tasks), nor does `trsf`;
  asking a runner for its own trsf state answers `not_permitted` (its
  connection id given as a client's, `runner_offline`);
- `runner log` answers as for an unknown runner, even with `host_log`;
- a pin to a runner that lacks the repo (`pinned_lacks_root`) leaves out that
  runner's roots, one refused `runner_draining` leaves out which runners are
  drained, and a queued background task's wait reason is `none`;
- an open more than one choice could take is not shown the candidates: with
  several agent profiles and no `--agent` it answers `profile_required`
  naming the profiles; with several runners it answers
  `runner_choice_hidden`, and a holder of `runner_view` or the operator has to
  pin one (`--runner`, `--host`).

Held under a condition (`--grant-condition runner_view=runners:…`, above), it
shows the named runners, and each answer above treats every other runner as if
the bit were not held:

- `ls` lists the named runners that are connected, under the line `(only the
  runners your runner_view names are shown)`, and `--json` has
  `"runners_limited": true`. `overview`, `topology`, the TUI fleet line (`runners N
  (limited)`) and the WebUI runner list say it too. The mark comes from the
  grant: it does not say that another runner is connected. The server's own
  machine load and maintenance are left out, its build is not;
- a listed runner's updater or relay is left out when it is not named itself;
- `runner log` and a runner's own trsf state answer as for an unknown runner;
- an open several runners could take offers its candidates only when all of
  them are named, and otherwise says that at least one is not, naming none. A
  pin to a runner that is not named still opens: the condition decides what is
  shown, not where a task may run;
- a wait reason is told when every runner it rests on is named.

`server log` is not filtered: its lines name runners, and `host_log` alone
opens it. Do not give `host_log` to a task that must not learn the others'
names.

A runner that enrolled no key is in no condition. A server older than the
condition reads a stored one as the bare bit and shows every runner, so take
`runner_view` from such tasks before downgrading the server. Design:
`docs/superpowers/specs/2026-12-23-runner-view-condition-design.md`.

No task held it when it was introduced (2026-12-10), so a task whose view of
tasks was global stopped seeing runners then; `caps set <id> --caps
<current>,runner_view`, or approving a `caps request` for it, grants it. A
task granted `all` before then holds the old number and does not include it.
The design is `docs/superpowers/specs/2026-12-04-runner-view-design.md`.
The same holds for `issue_view` (2026-12-12): a task granted `all` before it
existed does not hold it, and reads issues only through `issue_edit` or
`issue_decide`. And for `runner_maint` (2026-12-22): before it existed,
`runner maint` and `runner update` were gated on `runner_enroll`. A task holding
that bit, or the older `all`, lost the two verbs then; `caps set` grants the
new bit. A task granted `all` before `runner_edit` existed (2026-12-24) does
not hold that one either.

## Moving a parent link

The parent link is the edge `subtree` scopes walk. `caps set-parent` re-points
it (`--parent <id>`, `--none` for the operator root, `--swap` to invert a task
with its current parent). The operator may move any task. A task needs
`reparent` (2026-12-14; a task granted `all` before it existed does not hold
it) and is bounded to its own subtree:

- the target is a **strict descendant** of the caller, inside `reparent`'s scope
  (`--scope-for reparent=…`); never the caller or an ancestor;
- the new parent is the caller itself or any descendant of it; never the root,
  never a task outside its subtree. Both ends stay inside the subtree, so the
  tasks the caller reaches are the same afterwards;
- `--swap` is allowed when the target's current parent is a strict descendant
  of the caller (a parent that is the caller itself would lift the target out).

A target or parent outside that answers `no such task` / `no such parent task`.
Nothing is compared between the caps of the new parent and the caller's, and no
spawn limit is checked (a subtree moved into a full one is left over its
limit, as for the operator): a new parent the operator widened beyond the
caller can therefore act, with the caps it already held, on a task that was
moved under it. It grants nothing and closes no connection. The move is
recorded on the task apart from the authority record: `ls` prints
`reparent=<actor> (<age>)` for a task that was moved (`parent_changed_by`,
`parent_changed_at`, `parent_changed_age_ms` in the JSON forms), and the
`granter=` is unchanged. A moved worker also changes whose `chat.<id>` it may
reach without `board_peer`, since that follows the parent link. Design:
`docs/superpowers/specs/2026-08-14-task-reparent-design.md`, Amendment.

## Caps requests

A task never grants itself a bit, but it does not have to wait for someone to
notice either. Every `permission denied` a task receives is put on the
server's **caps-request list** as the weakest bit that would have let the
request through — for an attach in view mode that is `exec_view`, not the
`exec_view|exec_cowrite|exec_control` the refusal names — and the refusal
itself says so. The exception is a [credential](credentials.md) using the
WebUI: a page asks for everything it shows, so its refusals are not recorded.
A task may also ask ahead, with a reason:

```bash
harness-cli caps request --caps file_read --reason "read the worker's build log"   # from inside a task
bin/harness-cli caps requests                       # the pending ones, per task; --all, --json
bin/harness-cli caps approve <task-id> [--caps …]   # every pending bit, or the ones named
bin/harness-cli caps approve <task-id> --caps exec_cowrite --scope-for exec_cowrite=ids:<peer>   # …within a range
bin/harness-cli caps reject <task-id> [--caps …]
bin/harness-cli caps requests --forget <task-id> [--need …]   # delete entries in any state
harness-cli caps request --withdraw --caps file_read            # a task takes back its own
```

**Approving is a `caps set`**: the task's current caps plus the approved bits,
with its scope, bound and limits untouched, under the approver's own `caps set`
authority — the operator, or a task that could `caps set` the asker (a strict
descendant inside its `resume` scope), bounded by what it may grant. An
approval that would leave a bit out is refused before anything is written,
and the entry stays pending. Nothing is ever granted without that act.

**An approval may carry its range.** `caps approve … --scope-for CAPS=SCOPE`
(repeatable, the `caps set` grammar) narrows bits the approval grants in the
same act, and `--grant-condition CAPS=COND` attaches a condition to one such
override. Unlike `caps set`, no `--scope` goes with it: each override is
*added* to the task's scope, whose base, ids and own overrides stay. Refused
before anything is written, the entry left pending: an override naming a bit
this approval does not grant, one meeting an override the task already has
(`caps set` rewrites that one), and a range on `caps reject`. Without either
flag the approved bits take the task's own scope, as before. The TUI's `J`
offers it as `s` / `S`, the WebUI's 権限 card as 範囲を指定して承認….

The list is bounded against a task that keeps triggering refusals: one entry
per (task, bit), a repeat only counts; **a rejected bit stays rejected for 30
days** — later refusals of it are counted, never shown as a new request —
though `caps approve --caps` still grants it; at most 8 pending bits per task
and 256 entries in all (decided entries are dropped first; what still does not
fit is counted as `dropped`).

A decided entry does not stay forever: a rejected one is removed 30 days after
it was rejected and an approved one 90 days after it was approved
(`CapsRequestRejectedKeep` / `ApprovedKeep` in
`runner/protocol/caps_request_limits.go`), on the next read; the next refusal
of the bit then asks again. A pruned task's entries go with it. Before that,
`caps requests --forget <task-id> [--need BITS]` deletes a task's entries in
any state — the same authority as `caps approve` — and a task takes back its
own pending request with `caps request --withdraw --caps BITS` (never a decided
one, which would reset a rejection).

The list shows the pending entries and the count of every state; `--all` adds
the approved and rejected ones, each with when it was decided and when it
expires. The list survives a restart in `<data-dir>/caps_requests.json`. The
operator sees every entry; a task sees its own and those of the tasks it could
re-grant. The TUI lists the entries under `J` (`v` for all, `f` to forget);
the new WebUI lists them on its 権限 screen (決定済みも, 忘れる); both command
lines take the verbs.

A new entry sends no notification, but it is counted where the operator
already looks: `ls` prints `wanted=<bits>` on a task with pending entries
(`--json`: `wanted` on every row, `[]` for none); `overview` has a
`caps requests: N pending on M tasks` line naming those tasks; the TUI header
carries `caps-req N (J)` on every screen, modals and the grid included; the
new WebUI counts them in the task list's `needs you` chip (that list starts
with one line per waiting task, which opens 権限) and badges 権限 in the left
nav, or その他 in the narrow bottom nav.

## Delegation bound

What a task may DO and what it may GIVE are separate. Every task also
carries a **delegation bound** — `delegate_caps`, a capability mask, and
`delegate_scope`, a scope in the `--scope` grammar — limiting what it may
write onto a task it spawns or re-grants on resume:

- the child's caps are `your caps ∩ your delegate_caps ∩ requested`, and a
  request naming a bit outside that is **refused**, not trimmed: `caps refused:
  spawn not held by you; cancel outside what you may delegate (whoami:
  delegate=…)`. `all` is every capability, as anywhere else, so a task that
  lacks any bit cannot ask for it; name the bits. The same holds for
  `--delegate-caps`, which must lie inside your own bound. The operator is
  bounded by nothing. A schedule's firing and an issue's start write the grant
  that was stored (and checked) when it was saved, so they refuse nothing;
- the child's ranks (action base, visibility, every `--scope-for`) are at
  most `delegate_scope`'s, and a request for a rank above it is **refused**
  the same way (2026-12-15): `scope refused: action base global above what you
  may delegate (whoami: delegate-scope=subtree)`, naming every rank that is
  over, `--delegate-scope`'s too. Every reason, bits and ranks, comes in one
  message, and nothing is granted. An omitted `--scope` (the default `subtree`,
  which the wire cannot tell from a typed one) is not refused: under a lower
  `delegate_scope` it is narrowed to it, as an omitted `--caps` is none. A
  firing, an issue start and `caps set --cascade` still narrow without a
  word, for the reasons above;
- the ids you may write into a child's scope are read from `delegate_scope`
  **around you**: action ids from its action set, view-only ids from its
  visible set. One outside it is refused with `scope id <id> is outside what
  you may delegate (see whoami: delegate-scope)` — distinct from "outside your
  own scope";
- the child's own bound is clamped to yours, so the limit carries down the
  chain.

**The default delegates nothing**: `delegate=none delegate-scope=subtree`.
A parent spawned without a bound can still spawn (with `spawn`), and every
child it makes holds no caps; the ids it may name are its own and its
descendants'. `--delegate-scope descendants` keeps its own id out of the
action ids it may hand down — a child holding `exec_cowrite` on its parent
could otherwise type into a session wider than itself. The bound limits no
operator, and nothing the task itself does. A task recorded before the bound
existed replays with the default.

```bash
bin/harness-cli session new -d --repo /abs/repo --caps spawn,exec_cowrite \
    --delegate-caps exec_cowrite --delegate-scope descendants --prompt "supervise"
bin/harness-cli caps set <task-id> --delegate-caps file_read        # widen it live
bin/harness-cli caps set <task-id> --delegate-scope none --cascade  # and clamp the subtree
```

`caps set` writes either half alone. With `--cascade`, a call that writes a
bound half also clamps every descendant's caps, scope and bound to the
target's new bound; a cascade that writes neither clamps caps and scope
exactly as before — which is what keeps the first ordinary `caps set
<supervisor> --caps … --cascade` from zeroing every worker of a supervisor
recorded with the default. A change to the bound alone drops no connection.
On resume each half is re-granted only when its flag is typed.

It shows as `delegate=… delegate-scope=…` on every `ls` row and in `whoami`
(the operator's reads `delegate=all delegate-scope=global`),
`delegate_caps` / `delegate_scope` in `ls --json`, `session ls` and `whoami
--json`, two lines in the TUI `d` popup, and on the WebUI task row.
`caps audit` marks a holder `deleg` when it may hand that bit down. It is
edited with the same controls as the task's own authority: a delegation
section in the TUI `a` picker, the WebUI compose form and re-grant dialog,
and `caps set-defaults --delegate-caps / --delegate-scope` for a session's
fresh spawns.

Not everything an agent can destroy is a capability. `agent retract
<seq>` withdraws a message the caller itself published — the server
checks authorship, not a bit, because the operation cannot reach bytes
the caller did not write. A withdrawn message disappears from every
agent-facing path but stays on the operator surfaces (`board read`, the
TUI board view, the WebUI board panel) marked as retracted, so an agent
withdrawing in seconds cannot shrink the window a human has to audit it.
`purge` remains capability-gated: it erases the bytes outright,
including from that operator view.

The operator withdraws somebody else's message with `board retract
<topic> --seq N` (TUI board view: `w`; WebUI board panel: ⊘ on a
message). It is the same move without the authorship check, gated on
`board_purge` — no new bit, because that bit already reaches the same message
through `board purge --seq N` and destroys it outright. This is the half
that leaves the payload behind for reading: the agents lose it now, the
operator keeps it until the topic ages out. `--seq` is required and
purge's "seq 0 means the whole topic" shorthand is deliberately not
inherited, so a mistyped flag costs one message rather than a
conversation. Which check a withdrawal passed is on the row —
`RETRACTED at=… by=author` against `by=purge_cap:<task-id|operator>` —
because with two verbs able to withdraw, a bare marker would credit the
author for what somebody else did.

Usually nothing calls `retract` by hand: **replying to a message that was
addressed to you withdraws it**, since the reply is proof it was handled.
That only applies point-to-point (the message sat on the replier's own
`chat.<short-id>`) — one subscriber's answer never withdraws a shared-topic
publish the others may not have read. `agent send --no-retire-on-reply`
opts a message out.

## Spawn limits

`spawn` alone puts no number on what a task may create. Two limits, both
checked by the server whenever a task is created, do:

- `--spawn-depth N|unbounded` — how many more generations may be created
  below the task. A child gets `min(what it asks for, yours − 1)`, so the
  limit only shrinks down a chain; at `0` a task creates nothing.
- `--max-descendants N|unbounded` — how many tasks the task's subtree may
  hold, itself excluded. Every record counts, ended ones too, until it is
  pruned: ending or cancelling a task frees no place. Each ancestor's limit
  is checked on every creation, so a child given a larger number does not
  widen its parent's.

Both default to unbounded, and a task recorded before the limits existed
replays unbounded. A refusal is `spawn_limit` with the reason, e.g.
`your parent's descendant limit is reached (3/3); resume
an existing task, or ask the operator to prune or raise the limit`. A resume
creates no record and is never refused by either limit, which is how an
agent reuses a place; a resume by a task that re-grants `--max-descendants`
can only tighten it when the resumed task is the resumer itself or an
ancestor, so an agent cannot lift the limit bounding it by resuming its
ancestor; for a task below the resumer the value is written as asked, since
each ancestor's limit is still checked on every creation. `--spawn-depth` only
tightens either way. Nothing depends on who asks: an operator-created
task has no ancestors, so no limit applies to its creation. `caps
set-parent` can still move tasks into a full subtree, leaving it over its
limit until places are freed.

```bash
bin/harness-cli session new -d --repo /abs/repo --caps spawn,resume,cancel --delegate-caps spawn \
    --spawn-depth 2 --max-descendants 3 --prompt "supervise"
bin/harness-cli caps set <task-id> --max-descendants 5   # raise it live, on this task only
```

`caps set` changes either limit on the target only; `--cascade` never
changes a limit. On a task bound to a schedule it also needs `--also-schedule`
or `--task-only` (see [Schedules](schedules.md)): each firing writes the
schedule's stored grant, and only a limit tighter than the stored one
survives it. `issue decide --task` writes a limit only when it names one. They show as `spawn-depth=… max-descendants=…
descendants=…` on every `ls` row (unbounded included) and in `whoami` with
`room=…`, the places left under every limited ancestor; `spawn_depth` /
`max_descendants` (`null` = unbounded) and `descendants` in the JSON forms;
a line in the TUI `d` popup; the WebUI task row. They are edited in the TUI
`a` picker, the WebUI compose form and re-grant dialog, and with `caps
set-defaults --spawn-depth / --max-descendants`.

**A task that belongs to a [user](users.md)** never holds a bit that acts on
the server, the runners or everybody's board topics, and never a `global`
scope, whoever grants it: `caps set` refuses both. The list of bits is in
[Users](users.md#what-a-user-may-do).

**Prune is how a place is freed, and it lifts limits too.** Pruning an
ended task in the middle of a tree removes the parent link its descendants
are counted through, so they leave every ancestor's count. Grant only what
the work needs: an agent given spawn with limits is bounded only while it
lacks prune over its subtree.
