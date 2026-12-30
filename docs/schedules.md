# Schedules

A **schedule** is a server-kept cron entry that starts a background run of one
task at the times its cron expression names, in a stated time zone. It is for
work a machine starts and that ends itself (a watcher that triages new issues,
a nightly report). The definitions live in `<data-dir>/schedules.json`
(rewritten whole and atomically; the server refuses to start on a file it
cannot parse) and survive a server restart — with `--data-dir`; without it the
server only logs a warning and the schedules are lost at the next start. Spec:
`docs/superpowers/specs/2026-11-15-pillar-s-schedules-design.md`.

A firing is a background resume of the schedule's task — the same open
`session new --background` makes, with `--deadline` and the run conditions of
5c above — so it queues for a free runner rather than being refused. The first
firing CREATES the task (a task that has never run cannot be resumed); every
later firing resumes it. At most one run per schedule is queued or running.

```bash
# new: --cron, --prompt, --deadline, --agent, and --repo (or --task T to bind
# an existing task instead of creating one at the first firing). The run flags
# are session new --background's (--turn-end, --quiet, --blocked,
# --queue-timeout, --record, --oneshot, --pty/--no-pty, --stream,
# --resume-conversation, --agent-arg, --runner/--host/--ip, --rows/--cols), and
# the authority flags are session new's (--caps, --scope, --scope-for,
# --delegate-*). Needs the schedule_edit capability and at least one candidate runner
# for the repo now. --stream makes every firing open an event-stream session
# (5b); as on session new it is refused with --oneshot or --pty, and its
# --turn-end defaults to lifecycle (quiet and program are refused).
harness-cli schedule new --cron '0 9 * * mon-fri' --tz Asia/Tokyo \
  --repo /abs/path/to/repo --agent claude --deadline 30m \
  --prompt 'Triage the new issues and report on chat.<short-id>'
# ls / show need no capability, only reach. show prints the definition (with
# kind: interactive|stream, and pty: none for stream), the stored authority,
# the last 50 firings and the wait statistics.
harness-cli schedule ls [--json]
harness-cli schedule show [--json] <schedule-id>
# edit changes FUTURE firings only; naming a flag changes that field and
# nothing else. --cron or --tz recomputes the next firing. --stream /
# --stream=false switches the kind (an edit naming neither keeps it); the
# edited schedule as a whole must still pass the --oneshot / --pty / --turn-end
# checks above.
harness-cli schedule edit --cron '*/30 * * * *' <schedule-id>
# run fires it now, outside its times (recorded run_now); the next firing is
# unchanged. It exists so a schedule set for 09:00 can be tried at once. A
# firing that starts nothing (skipped_busy while the task is queued, running or
# still stopping, skipped_no_task, skipped_task_gone, skipped_refused,
# skipped_owner_disabled) is recorded as such and
# answered as an error naming the outcome, so the exit code is non-zero (the
# TUI and the WebUI show it as an error line); --allow-skip prints it as the
# result and exits 0.
harness-cli schedule run [--allow-skip] <schedule-id>
# rm deletes the schedule. Its task stays as an ordinary background task, and
# a run in progress is not cancelled (cancel it to stop it).
harness-cli schedule rm <schedule-id>
```

**The expression** is matched against the schedule's local wall clock. It is
five fields — minute 0-59, hour 0-23, day-of-month 1-31, month 1-12 or
`jan`…`dec`, day-of-week 0-7 (0 and 7 are Sunday) or `sun`…`sat`, names
case-insensitive — or one of `@yearly` / `@annually`, `@monthly`, `@weekly`,
`@daily` / `@midnight`, `@hourly`. A field is a comma list of `*`, `N` or `N-M`,
each optionally `/S` (`N/S` runs from N to the field's maximum). An interval is
therefore a step (`*/30 * * * *`); `@every`, `@reboot`, `?`, `L`, `W`, `#`, a
sixth field and a `TZ=` prefix are refused, as is an expression of more than
256 bytes or one that matches nothing within five years (`0 0 30 2 *`). As in
Vixie cron, when the day-of-month or the day-of-week field starts with `*` a
day must match both, otherwise either. The parser is the harness's own
(`server/schedule_cron.go`), not a library.

**Zones.** `--tz` takes an IANA name; without it the schedule uses the server's
local zone, stored BY NAME. A local zone with no IANA name the server can
determine is not stored as `Local` (which would follow the host later): the
create is refused and asks for `--tz`. The zone database is embedded in the
server, the CLI, the TUI and the WebUI, so a host without one (Windows) works.
Every surface shows the next firing in its zone. Around a clock change each
matching day fires exactly once and never early: a time inside a spring-forward
gap fires at the end of the gap (`30 2 * * *` in New York: 03:00 EDT), a time
in a repeated hour fires once, at the earlier instant.

**Outcomes.** Every due firing leaves a history entry — a schedule never
silently stops — and `schedule show` / the TUI detail / the WebUI dialog list
the last 50:

| outcome | meaning |
| --- | --- |
| `fired` | a run was started (the first firing created the task) |
| `run_now` | `schedule run` started one (any other outcome of a `schedule run` is its error) |
| `skipped_busy` | the task was still queued or running, or it reads ended (usually just cancelled) while its runner has not reported the run finished; the message says so in the second case |
| `skipped_no_task` | the schedule has no task (it was unbound); `schedule edit --task` binds one |
| `skipped_task_gone` | the task was pruned; `restore` brings it back and the next firing runs |
| `skipped_refused` | the resume or the creation was refused (spawn limit, …); the message is kept, and a refused first creation is tried again at the next firing |
| `skipped_owner_disabled` | the schedule belongs to a [user](users.md) who is disabled; `user rekey` lets it fire again |
| `resumed_by` | the task was resumed by someone other than the schedule (who, and from which program, is kept) |
| `unbound` | a foreground resume / `session mode … foreground` took the task away; who and when |
| `pending` / `lost` | see below |

A `fired` / `run_now` entry also carries the run's `queued`, `started`,
`ended` and end reason (`end=deadline`, `turn_done_*`, …), filled in as the
task's events arrive, and `schedule show` summarises the wait
(`started − queued`) as count, median and maximum over the runs the schedule
started. A schedule's `ls` row reads `last=<outcome> <age> ago`.

**A firing runs at most once.** Before it resumes or creates the task the
firing writes a `pending` intent to `schedules.json` and advances the next
time; then it acts; then it records the outcome. After a crash the server
settles each `pending` entry from the task store — the run is there → `fired`,
and the run ends however replay ended it (`Failed`, `server_restart`);
otherwise `lost`. A crash never repeats a firing and never loses one silently.

**A firing missed while the server was down runs once.** On start, a schedule
whose next time is in the past fires once (subject to the one-run rule), its
history entry carrying the old due time, and the next time is computed from
now. However many occurrences were missed, at most one runs. The server arms
its timer at most an hour ahead, so a host suspend or wall-clock jump delays a
firing by at most that.

**The task, binding and unbinding.** `schedule new --task T` binds an existing
task instead (within your reach, and not running in foreground: end it or
`session mode` it first); `--repo` with `--task` is refused. A task bound to a
schedule shows `schedule=<id8>` in `ls` (the first 8 hex only: the verbs take
the full 32-hex id, which `schedule ls`, `schedule_id` in `ls --json` and the
task detail views print; the TUI command line also takes a unique prefix of a
schedule it lists). A task the schedule CREATED (its first firing) reads
`from=schedule`; a task bound with `--task` keeps the origin it had, and its
firings show as `resumed_by=schedule` in `ls`. A bound task runs as the
schedule's kind (`--stream` or not), not as whatever kind it last ran as —
the rule `session new --resume` follows. A `task_schedule` event on
`watch` says its binding changed. Taking the task
away — a resume asking for foreground, or `session mode … foreground` —
needs the `schedule_edit` bit as well as what it needs today, unbinds the task and
appends `unbound` to the history. A schedule with no task shows as such, and
its firings are `skipped_no_task`.

**The `schedule_edit` capability** gates `new`, `edit`, `rm` and that
unbinding. **The independent `schedule_run` capability** gates `run`.
Acting on a particular schedule also needs reach through the operation's own
capability scope to its task (while it has none, to the task that created it);
`--task T` needs T in `schedule_edit` reach. `ls` and `show` need no bit,
`schedule_edit` reach or, for a `schedule_run` holder, `schedule_run` reach.
Read reach does not authorize management or firing; each action checks its own
bit and scope. The operator reaches all; a
schedule's prompt is shown only where the caller could read its task's prompt
in `ls`. The stored authority is computed as `session new` does it, bounded by
the creator, and `schedule edit` recomputes it with the EDITOR as granter
whether or not an authority flag is named — otherwise someone able to edit
another principal's schedule could change its prompt and have it run with the
original creator's grant. Each firing writes the stored grant onto the task,
except the two spawn limits, which only tighten: the task keeps a
`--spawn-depth` / `--max-descendants` set on it while it is tighter than the
stored one, so a limit set on the task is not lifted by the next firing (and
an unbounded stored grant lifts nothing). Raising a bound task's limit
therefore takes `caps set … --also-schedule`.

**`caps set` on a bound task must say what happens to the schedule**
(`ls` shows the binding as `schedule=<id8>`): without either flag it is
refused, naming the schedule. `--also-schedule` writes the named halves into
the schedule's stored grant first, exactly as `schedule edit <id>` with the
same flags would (it needs `schedule_edit` and is bounded the same way; a
refused edit writes nothing, the task included), then the task. `--task-only`
writes the task alone, and the next firing replaces it (a spawn limit set this
way survives while it is the tighter one). Either flag on a task bound to no
schedule is refused. The TUI `a` picker and the WebUI re-grant dialog show
the same choice first and open on `--also-schedule`, so an applied edit holds
past the next firing; `--task-only` is one space / one click away. (The old
WebUI's dialog, on bug fixes only, still asks with no default.)
`caps audit` (CLI, TUI `i`, the WebUI
権限 screen) lists a schedule's stored grant as a holder of each bit it
carries and marks a bound task whose caps the next firing will overwrite (see
[Agentboard](agentboard.md)).
The former `schedule` capability is now named `schedule_edit`, retaining its
numeric bit in saved grants; the old name is no longer accepted in capability
flags. Existing grants do not gain `schedule_run`: grant it explicitly to keep
manual firing access. A newly granted `all` includes both bits.
A schedule's own task can never act on its schedule — `edit`, `run`, `rm`, a
`--task` rebind and the unbinding are refused whatever its grant holds — since
the run reads untrusted text (issues, pull requests) and an injected
instruction must not outlive it by rewriting the prompt, the times or the
binding. Deleting a schedule leaves its task.

**A schedule verb also needs the power it exercises** (S-D17a), for every
caller alike: `schedule new` without `--task` needs `spawn` (the first firing
creates a task); `schedule new --task T` and an edit that binds T need `resume`
with T inside that bit's scope (`resume_exact` is not enough for these: a firing passes
its own prompt); an `edit` of an existing schedule needs what creating
it would need now — `spawn` while its task is still to be created, `resume`
over its bound task; an edit that binds a task needs no `spawn`, since nothing
will be created, but `resume` over the old and the new task. A `run` of a
schedule bound to T needs `resume` or `resume_exact` with T inside the scope of
a bit held (the firer picks only the timing; whoever bound T or last edited the
schedule held full `resume`); a `run` while its task is still to be created
needs `spawn`. An unbound
schedule needs neither (nothing runs until a bind, which is checked then). A missing bit answers the same permission denial
as any other bit (`permission denied: ScheduleCreate requires capability
spawn`); T out of reach answers `task_not_reachable` — for a bind or an edit,
outside `resume`'s scope; for a `run`, outside both `resume`'s and
`resume_exact`'s. Reach and the
own-task refusal are answered first. `rm`, `ls` and `show` are unchanged, and a
firing checks nothing: the check was made when the schedule was written.

**Do not grant `schedule_edit` in a scheduled task's authority** (the grant a
schedule stores). The rule above compares the caller with the bound task only:
a bound task that holds `schedule_edit` and either `spawn` or `resume` over a task
it can bind can still create a NEW schedule, and a child it spawns with
`schedule_edit` and `resume` over its parent can edit the parent's
schedule — so an instruction injected into a run could outlive it.

**Per-field edits.** The five run-condition fields (`--deadline`, `--turn-end`,
`--quiet`, `--blocked`, `--queue-timeout`) are edited one by one: naming one
leaves the others as they are, and a zero that is present means something
(`--queue-timeout 0` = none, `--quiet 0` / `--blocked 0` = the default again,
`--turn-end default` = any; `--deadline 0` is refused, as a background run
needs one). `--agent-arg` and `--runner` / `--host` / `--ip` replace the
stored value when named; on an edit `--runner any` sets the selector back to
any runner and `--no-agent-args` clears the argument list.

**A watcher that files issues.** The usual use of a schedule with
[Issues](issues.md): each firing checks something and files what it finds with
`issue new --key <fingerprint>` (a key already in the list files nothing, so
the same finding is not filed twice), and the operator answers from the WebUI
Issues dialog. The schedule's authority needs `issue_edit` (and not
`issue_decide`: the watcher files, it does not answer):

```bash
harness-cli schedule new --cron '0 9 * * mon-fri' --tz Asia/Tokyo \
  --repo /abs/path/to/repo --agent claude --deadline 30m --caps issue_edit \
  --prompt 'Report failing tests: for each one with no issue yet run harness-cli issue new --key "flaky:<test>" --repo /abs/path/to/repo --title "<test>" --body "<evidence>" --proposal "<fix>". Decide nothing.'
```

Surfaces. CLI: the verbs above. TUI: the **Schedules** table, where `N`
opens a "new schedule" form (see [TUI](tui.md)). WebUI: the **Schedules** button
opens a dialog listing the rows, with a detail view (history and wait
statistics) and **Run now** / **Delete** (confirmed) buttons; the 新規作成
form's **schedule** tab creates one — cron, zone, the background fields, the
event-stream (チャット) checkbox for a stream schedule, and
the task: 新規に作る (the first firing creates it), a listed task it can bind,
or a pasted id — and its button reads **schedule を作る** (no other field
turns a button into a schedule); the task row and sheet name the bound
schedule; `schedule …` works on the command line.
