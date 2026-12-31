# Issues

An **issue** is a server-kept record of a problem, filed by an agent or by the
operator, that the operator answers once — by choosing one of the filer's
proposals, writing free text, or both. **Answering an issue starts a task**
(`issue decide`): the server creates a background run in the issue's repo with
the issue's agent, at that moment, and the issue follows that task until it
ends. A decision can instead name an **ended task to resume** (`--task`): the
same task id, chat topic and worktree run the decision. Filing starts nothing.

It exists so that a scheduled watcher (see [Schedules](schedules.md)) can file
what it finds, and the operator can see the list in one place (the WebUI
Issues dialog) and decide there, instead of attaching to each session. The
list lives in `<data-dir>/issues.json` (rewritten whole and atomically; the
server refuses to start on a file it cannot parse) and survives a server
restart — with `--data-dir`. Spec:
`docs/superpowers/specs/2026-12-09-issue-tracker-design.md`.

## States

| State | Meaning | Leaves by |
|---|---|---|
| `open` | filed, undecided; title, body, repo, agent and agent args can change, proposals can be added and rewritten in place | `decide` → `running`; `decide --drop` or `close` → `closed` |
| `running` | decided; the run it started has not ended | that run ending → `closed` |
| `closed` | ended, with a reason | `reopen` → `open`; `archive` moves it out of the live list; `rm` deletes it |

A closed issue is also **archived** (below): moved to a second file, still
`closed`, read-only, and out of the 1000-issue cap.

Close reasons: `task_succeeded`, `task_failed`, `task_cancelled` (mapped from
the task's final status, also after a server restart — the server re-reads the
task when it comes back). A run the harness ends (deadline, turn end, a cancel)
is first `Cancelled` and then takes the runner's reported outcome, usually
`Succeeded`; the issue waits for that outcome, so `task_cancelled` is the reason
only for a task cancelled before it started (or one whose runner never
reported, closed at the next server start) and `dropped` (`issue close` or `issue decide --drop`; nothing was started).
`unfinished`: the task ended `Succeeded`, but its decision asked for a commit or
a land (`--deliver`) and the task's worktree still held uncommitted changes; the
`ended` entry names them.
Each change is a history entry (`filed`, `edited`, `proposed`, `decided`,
`start_refused`, `start_lost`, `started`, `ended`, `closed`, `reopened`,
`landed`); the last 50 are kept. `landed` is what `issue landed` reported and
changes no state. `start_refused` means the decision's task could not be
created or resumed (a spawn limit, a missing grant on the decider, or a named
task that was resumed by someone else first) — the issue stays `open` and the
reason is in the history and in the refusal. An agent that no connected runner
serving the repo (and the runner pin) advertises is refused the same way, as
`profile_unavailable`, as `session new --agent` refuses it. When no such runner
is connected at all, nothing is refused: the task queues, and the queue timeout
(1h, or the decision's `--queue-timeout`) ends it, closing the issue as
`task_cancelled`. `start_lost`
means the server stopped between recording the decision and creating (or
resuming) the task; the issue is `open` again and can be decided again.

## Verbs

```bash
harness-cli issue new --key K --repo R --title T [--body B] [--proposal P]... [--agent A] [--agent-arg X]...
harness-cli issue ls [--state S] [--repo R]... [--key-prefix P] [--group repo|key-prefix] [--archived] [--json]  # id, state, reason, title, repo, proposals, tasks, age
harness-cli issue show <issue-id>             # agent, agent args, body, proposals, decision, tasks, history
harness-cli issue edit [--title T] [--body B] [--repo R] [--agent A] [--agent-arg X]... <issue-id>
harness-cli issue edit --proposal N --text T <issue-id>   # rewrite proposal N in place
harness-cli issue propose --text P <issue-id> # at most 8 per issue
harness-cli issue decide [--proposal N] [--text T] [--deadline 1h] [--deliver commit|land|none] [--agent A] [--agent-arg X]... [--caps ...] <issue-id>
harness-cli issue decide [--proposal N] [--text T] --task <ended-task-id> [--resume-conversation] <issue-id>
harness-cli issue decide [--proposal N] [--text T] [--turn-end off] [--quiet D] [--blocked D] [--queue-timeout D] [--stream|--oneshot] ... <issue-id>
                                              # and every other `session new` option but the nine below
harness-cli issue decide --drop --text REASON <issue-id>   # no task: → closed, dropped, reason kept
harness-cli issue close <issue-id>            # → closed, dropped, no reason
harness-cli issue reopen <issue-id>
harness-cli issue rm <issue-id>               # a closed issue, or an archived one
harness-cli issue archive <issue-id>          # a closed issue → the archive
harness-cli issue unarchive <issue-id>        # back to the live list, still closed
harness-cli issue landed [--commit SHA] <issue-id>   # its work is on the trunk; or --task <task-id> for the id
harness-cli issue stats [--bucket 1h|3h|1d] [--since DUR] [--repo REPO] [--key-prefix P]... [--exclude-key-prefix P]... [--json]   # filed / closed / open per bucket; --json: every figure
```

- **`--key` makes filing idempotent.** A key the list already holds answers
  `exists` with that issue's id and files nothing, so a scheduled watcher can
  run `issue new --key <fingerprint>` every time. When the existing issue is
  outside the caller's reach the answer is `exists` without an id.
- **`--repo` is required before a decision**, not before filing: a filer that
  does not know the runner's repo path files without it and the operator adds
  it with `issue edit`.
- **`issue edit --proposal N --text T` rewrites proposal N in place.** Its
  number and every other proposal stay as they are; there is no removing or
  reordering a proposal, so the numbers a decider read keep naming the same
  approaches. One proposal per edit (it combines with the other edit flags); the
  text has the 1000-character bound and cannot be empty; a number the issue
  does not hold answers `bad_body`. The proposal then names the editor as its
  writer (`issue show`'s `by`), an `edited` history entry says `proposal [N]
  rewritten` (the old text is not kept), and the edit advances `edited_at`, so a
  decision made on the earlier read answers `changed`. Open issues only, under
  `issue_edit`, as every edit.
- **`decide` needs at least one of `--proposal` and `--text`.** With both, the
  proposal's text comes first and the free text follows it. `--deadline`
  (default `1h`) is how long the started task may run.
- **`decide` takes `session new`'s options**, as the same flags, parsed and
  checked as there (`session new`'s pair rules included: `--pty` with
  `--stream` is refused on both), except nine a decision cannot carry, which
  `issue decide --help` lists with the reason for each: `--repo` (the issue's,
  or with `--task` the task's), `--resume` (`--task` names the task), `--exact`
  (an exact resume keeps the recorded prompt; a decision's prompt is always the
  issue and the decision), `--x11` / `--x11-display` (a background run has no
  client for the tunnel), `--detach` / `--background` / `--foreground` (every
  decision's run is a background run) and `--prompt` (the issue and the
  decision are the prompt). What it takes beyond the authority, the runner pin
  and the agent:
  - **The run's end**, as `session new --background`'s: `--turn-end`
    (`off|quiet|lifecycle|program|any`, default `any`; a `--stream` session's
    default is `lifecycle`) says which signal ends the run when a turn ends —
    with `any`, the screen quiet for `--quiet` (default 5m), the agent's
    lifecycle idle, or its program status idle or done, each alone. `--turn-end
    off` keeps the run alive across turn ends until `--deadline`, for work that
    waits in the background. `--blocked` (default 5m) ends a run waiting on a
    human; `--queue-timeout` (default **1h** for a decision, unlike `session
    new`'s none; `0` = none) cancels one still queued. The task's prompt ends
    with a **Run ending** section naming the signals its run will end on, each
    of which alone ends it, then the deadline and the wait on a human; it names
    no tool.
  - **The run's shape**: `--stream` or `--oneshot` (the kind; interactive by
    default), `--pty` / `--no-pty`, `--rows` / `--cols` (40x120 by default, as a
    background open sends), `--record` / `--no-record` (the server's default
    when neither; `--record` needs `record_persist`, over a `--task` task too,
    and is refused with a permission denial naming it), and `--worktree` /
    `--no-worktree` / `--inject` / `--no-inject` (need `worktree_mode`; with
    `--task --resume-conversation`, one that moves the working directory is
    refused, as on `session new --resume`).
- **`--task` resumes an ended task instead of starting a new one.** The task
  keeps its id, chat topic and worktree; the run is what a new decision's would
  be — background, `--deadline` (default `1h`), the same prompt (the issue
  fenced as the filer's words, then the decision), the runner pin, and the
  authority the decision grants, which **replaces** the task's previous
  authority (naming none grants none) — except the two spawn limits: each is
  written only when the decision names it (`--spawn-depth` /
  `--max-descendants`, `unbounded` included), and otherwise the task keeps
  its own. The agent starts fresh in the worktree;
  `--resume-conversation` also resumes its own conversation. It needs
  **`resume`** instead of `spawn`, and the task in your resume scope (one out of
  it answers `no_such_task`). A task that is queued, running or detached is
  refused as `task_running`: a decision does not send work to a live task. The
  issue needs no repo of its own (the task's is used); if it names one, it must
  be the task's. The issue closes when **that run** ends — an earlier or later
  run of the same task does not touch it — and the task id stays in the issue's
  record.
- **`--deliver` says what the task leaves behind** (default `commit`), and the
  task's prompt says it in a Delivery section: `commit` — commit on the task's
  own branch, no uncommitted changes, not landed; `land` — commit and land the
  way the repository's own rules say (a task whose rules say "a child reports
  ready to its parent" does that instead); `none` — an investigation that leaves
  nothing in the repository. The flag is the only source: a proposal or the
  decision text saying otherwise does not change it. For `commit` and `land`, a
  task that ends `Succeeded` is checked: the server asks its runner for `git
  status` of the task's worktree (less the files the runner injects), and
  uncommitted changes close the issue as `unfinished` with the paths in the
  `ended` entry. When the runner cannot answer (offline for about a minute, or
  a task run without a worktree of its own), the issue closes as
  `task_succeeded` and the entry says the check did not run. The decision and
  its `decided` entry record the choice (`deliver: commit`).
- **`--agent` and `--agent-arg` choose the run's agent for this decision
  only.** `--agent` names the profile instead of the issue's agent; the issue's
  own `agent` is unchanged (edit it with `issue edit --agent` to change what
  later decisions default to). With `--task` it also replaces the task's
  recorded agent, as `session new --resume --agent` does on a resume that
  carries a prompt. `--agent-arg` (repeatable) adds per-task args after the
  runner's `--agent-args`, as on `session new`; e.g. `--agent-arg --model
  --agent-arg o3`. Both are `session new`'s rows, parsed the same way. The
  decision and its `decided` history entry record the agent the run was given
  (the override, else the issue's, else a resumed task's) and its args:
  `issue show` prints `agent=… extra-args=…` on both, `--json` has `agent` and
  `agent_args`.
- **An issue keeps its own agent args.** `issue new --agent-arg X` (repeatable)
  stores them with the issue, beside `--agent`; `issue edit --agent-arg …`
  replaces the whole list and `issue edit --agent-arg ""` clears it (an edit
  that names no `--agent-arg` keeps it). `issue show` prints `agent-args: …`
  (`none` when empty) and `--json` has `agent_args`. They belong to the issue's
  agent, so a decision's run gets:
  - the decision's own `--agent-arg` list when it names one (a lone
    `--agent-arg ""` = no args);
  - else the issue's list, when the run uses the issue's agent (no `--agent`, or
    `--agent` naming the same profile);
  - else none: a decision whose `--agent` names another profile, or a `--task`
    resume that runs the task's recorded agent because the issue names none.

  The decision and its `decided` entry record the args the run actually got.
  The bounds are the decide request's: the lists ride the same request shape,
  so over UDP a request that does not fit one datagram is refused before it is
  sent; there is no separate count or length limit.
- **`--drop` answers "do not do this".** No task is started: the issue closes
  as `dropped` and `--text`, which a drop requires, is kept as the decision (it
  shows under `issue show`). It needs `issue_decide` but not `spawn`, and the
  issue needs no repo or agent. It takes no `--proposal`, `--task`, `--deliver`
  or `session new` option — what a drop would ignore it refuses. `issue close` also
  closes an issue as `dropped`, with no reason and under `issue_edit`.
- **A decision can name the issue as you read it.** The TUI and WebUI forms
  send the issue's `edited_at` they showed; if the issue was edited since
  (anyone whose `issue_edit` scope reaches the filer can change its repo, agent
  and body), the answer is `changed` and nothing starts: read it again, then
  decide. On the CLI, `--seen-edited-at` takes `edited_at_ns` from
  `issue show --json`; without it nothing is checked.
- **The started task holds only what the decision grants.** `--caps`,
  `--scope`, `--scope-for` and `--delegate-*` are `session new`'s; naming none
  grants none, and what is granted is bounded by the decider's own authority.
  In the WebUI the authority comes from the 新規作成 form's 権限 panel; in the
  TUI from the authority picker.
- **`ls --state` lists only some states**: `all` (the default), `open`,
  `running`, `closed`, or `closed:REASON` — the word the state column prints,
  e.g. `closed:dropped` — several joined by commas (`open,running`). It applies
  to `--json` too; an unknown word is refused with the list. The filter is the
  client's: the server sends every row, and the CLI, the TUI's `s` key and the
  WebUI's chips filter through one function, so their counts agree.
- **`ls --repo R` lists one repo's issues.** `R` is matched **exactly** against
  the registered repo string (the `repo=` column): no prefix, substring or path
  cleaning, so `/src/app` does not match `/src/app/sub` or `/src/app/`. `-`
  selects the issues filed with no repo. Repeated, it admits any of them.
  `--key-prefix P` lists the issues whose `--key` starts with `P` (an issue with
  no key never matches), e.g. a watcher's `flaky:` issues. `--state`, `--repo`
  and `--key-prefix` combine with AND, and an empty answer names them: `no
  issues match --state open --repo /src/app (12 in all)`.
- **`ls --group repo` lists a heading per repo** (`== /src/app (3) ==`) with its
  rows beneath, the repos in byte order and the issues with no repo last under
  `-`; inside a group the rows keep the list's order. With `--json` the document
  is `{"groups":[{"repo":"/src/app","issues":[…]}, …]}` (`repo` is `""` for no
  repo) instead of `{"issues":[…]}`. **`--group key-prefix`** does the same with
  the key up to its first `:`, which says what kind of issue it is: `== ux: (3)
  ==`, the heading being what `--key-prefix` takes. A key with no `:` and no key
  go last under `-`; the JSON field is `key_prefix`. Like `--state`, these are the client's: the
  CLI, the TUI and the WebUI filter and group through one function.
- **The issue's title and body reach the task fenced as "written by the
  filer"**, as data, never as an instruction. An injected body cannot start
  anything: the only start is `decide`.

## Archive

The live list holds at most 1000 issues, and a watcher files into it every day,
so closed issues are moved out of it (spec:
`docs/superpowers/specs/2026-12-16-issue-archive-design.md`).

- **Only a closed issue is archived.** `issue archive <id>` moves one now; the
  server also moves every issue **7 days after it closed** (a sweep at start and
  hourly), and a full live list (`issue new` at 1000) first archives what is due
  before it answers `full`. `issue unarchive <id>` puts one back, closed.
- **The archive is its own file**, `<data-dir>/issues-archive.json`, rewritten
  whole and atomically like `issues.json`, and holds at most 5000: past that
  `archive` answers `full` (`issue rm` an archived one). An issue is never in
  neither file: a move writes the destination first, and a crash between the two
  writes leaves it in both — the next start keeps the archived copy.
- **Reading it**: `issue ls --archived` lists the archive (`--state`, `--repo`,
  `--key-prefix`, `--group` and `--json` apply); `issue show <id>` resolves an
  archived id too and says `archived` (`--json`: `"archived": true`). An archived
  issue cannot be edited, proposed to, decided, closed or reopened: those answer
  `no_such_issue` (`unarchive` it first). `issue rm <id>` deletes one.
- **Its key still answers `exists`**, so a watcher does not file a finding again
  just because the old issue was archived. `issue stats` counts archived issues,
  and an `issues.status` event for a move is told as a removal.
- **Reach and bit**: `archive`, `unarchive` and the `rm` of an archived issue are
  `issue_edit`'s, in its scope, like `rm`; `ls --archived` and `show` need what
  `ls` / `show` need.

## Statistics — `issue stats`

How fast issues are filed and closed: one row per time bucket with the issues
**filed** in it, the issues **closed** in it, and how many were **open** at its
end. It counts every issue `issue ls` would list for you.

- **closed** is, for each issue that is closed *now*, the latest time it moved
  to closed: its `closed` history entry (`issue close`, `decide --drop`) or the
  `ended` entry of the run that closed it. The `ended` entry that only replaces
  a provisional `task_cancelled` reason, on an issue already closed, does not
  count as another close. An issue reopened and closed again counts once, at its
  latest close; one reopened and still open counts as never closed. Reopening
  an issue therefore removes its earlier close from past buckets.
- **open** at a bucket's end is filed-before-then minus closed-before-then,
  over every issue, not only those filed inside the window, so it counts open and
  running alike. A removed issue (`issue rm`) is in no count.
- **Buckets** start on local clock boundaries (`1h` each hour; `3h` at 00:00,
  03:00, …; `1d` at midnight), and the last one holds now. A time exactly on a
  boundary belongs to the bucket that starts there. `--since` (a duration;
  `d` = 24h, e.g. `7d`, `1d12h`) is how far back the first bucket reaches, and
  defaults to 24 buckets. At most 1000 buckets. `--repo` counts only the issues filed for that
  repo, matched exactly; `-` counts those filed with no repo.
- **By kind**: `--key-prefix P` counts only the issues whose key starts with
  `P`, `--exclude-key-prefix P` leaves them out; each may be repeated, and `-` is
  the issues of no kind (no `:` in the key, or no key).
- **Cost.** One request: the server answers each issue's times, repo, key and
  history (kinds and times, no text; the title only while it is not closed) on a
  stream (`IssueStatsBody`; 32,577 bytes for 264 issues on a dummy harness,
  about 123 an issue), and the client counts them. When it was three times and
  a repo an issue, it was measured on a loopback dummy harness
  holding 51 issues (median of 15 runs on one connection, 2026-12-10, by a
  throwaway Go program over `cli.Client`): `issue stats` 1 round trip, 10.5 ms,
  2,195 bytes; the same answer from `issue ls` plus 51 `issue show`: 52 round
  trips, 211.6 ms, 12,059 bytes. Off loopback each round trip adds a network
  round trip, so the gap grows with the link's latency.
- **Every surface counts through one function** (`cli.ComputeIssueStats`): the
  CLI prints it, the TUI's `S` and the WebUI's 統計 view draw it, MCP has it as
  `issue_stats`. Needs `issue_view`, `issue_edit` or `issue_decide`, as `ls` does.

### Waits, ages and pace

`issue stats --json` and the WebUI's 統計 view also give the figures below; the
TUI's `S` shows the main ones; the CLI's text form is the buckets only. The pace
and new-per-close are about the window `--since` covers. The rest is about every
issue counted, whenever it was filed.

| `--json` | What it is |
|---|---|
| `pace` | issues filed and closed a day, and the difference. `days_to_empty` is set only while more close than are filed (`trend` `emptying`; otherwise `growing` or `level`). `new_per_close`: issues filed for each one closed |
| `decision_wait` | filing to the first decision. An issue nobody has decided counts as "longer than this so far" (Kaplan-Meier), so the median is null until half are decided; `decided_only` is over the decided ones alone, which reads shorter |
| `run` | the time an issue spent in runs, all of them summed, from the start being recorded (it may still queue for a runner) to the end |
| `share` | the time from filing to close, split into undecided, in runs, and neither |
| `closing` | the share closed within N days of filing, by Kaplan-Meier: an issue still open counts as not closed yet. `at_risk` is how many issues the value at that day rests on; the days end where no issue has been seen longer |
| `open_age` | the ages of the issues not closed, in bins, their median, and the ten oldest |
| `reopened` | how many of the issues that ever closed were reopened |
| `landing_wait` | the end of the newest run to its landing (below): `known` of `of` issues have one |
| `kinds` | most of the above by key prefix |

A value the record does not give is **null**, and the issue is counted under
`unknown`, never as 0: a history that lost its oldest entries (50 are kept), a
run with no recorded end or one that ended while the server was down (its entry
has the time of the restart), a landing nobody reported. Every wait has its `n`.

### Landings — `issue landed`

A decision's run ends when the work is committed, and the push to the trunk
comes later, from whoever lands. Nothing the server sees marks it, so what
pushed says so: `issue landed [--commit SHA] <issue-id>`, or `--task <task-id>`
for the issue that task's `ls` row names, right after the push succeeded. The
issue's history gets one `landed` entry with the server's time; its state does
not change.

- **It is the sender's word.** The server checks no repository, so
  `landing_wait` is a reference value, and it always says how many of how many
  issues are known. Issues from before the verb have none and stay unknown;
  there is no way to give a past time.
- One landing is kept per run: a repeat answers ok and keeps the first. A run
  after a reopen can land again. An archived issue takes one too. An issue no
  decision started a task for is refused (`no_run`), and so is a `--task` whose
  run is not the issue's newest: an earlier run's landing is not kept.
- `issue_edit` with the issue in its scope: it writes to the issue's record and
  starts, closes and grants nothing. The task a decision started or resumed
  needs no bit for its own issue while the newest run is its, so a worker told
  to land can report it.
- A landing with several issues sends one per issue. A task resumed for several
  issues is `--task` for the newest only; name the others by id.
- A server from before this verb refuses to start on an `issues.json` that holds
  a `landed` entry, so rolling the server back needs that file from before.

## Capabilities and reach

Three bits ([Capabilities](capabilities.md)), independent:

- **`issue_view`** — `ls` / `show` / `stats` and the `issues.status` stream,
  and nothing else: it files, edits, closes and decides none. For a reader
  that must not change the list.
- **`issue_edit`** — `new`, `edit`, `propose`, `close`, `reopen`, `rm`,
  `archive`, `unarchive`, `landed`, and `ls` / `show` / `stats`.
- **`issue_decide`** — `decide`, and `ls` / `show` / `stats`. Two paths, and
  they need different bits. A decision that starts a NEW task also needs
  **`spawn`** and room under the decider's spawn limits. A `--task` decision
  resumes an ended task instead and needs **`resume`** (with the task in its
  scope) — no `spawn`, and no room, because it creates nothing; the decider's
  own ended tasks are the usual thing to resume, so a decider denied for
  `spawn` or refused `spawn_limit` should look for one before asking for more.
  A `--drop` creates none and needs `issue_decide` alone.

The operator holds all three. An issue is reached **through the task that filed it**,
in the task scope of an issue bit; the operator sees all. Two reaches, kept apart,
and neither is the caller's visibility:

- **Acting** on an issue (`edit`, `propose`, `close`, `reopen`, `rm`,
  `archive`, `unarchive`, `landed`, and `decide`) is the bit's own scope: `issue_edit`'s
  for all but the last,
  `issue_decide`'s for `decide`. The default scope is the caller's subtree, so a
  task granted nothing special acts on what it and its descendants filed.
  `--scope-for issue_edit=global` (or `issue_decide=global`) widens it.
- **Reading** an issue (`ls`, `show`, `stats`, the `issues.status` stream) is the scope
  of any issue bit the caller holds (`--scope-for issue_view=global` reads every
  issue and acts on none), and nothing else. The visibility half of a scope
  (`--scope global/subtree`) and an id a grant names for another bit
  (`board_peer`, a view-only extra) say which *tasks* the caller sees; they do
  not open those tasks' issues. Before 2026-12-18 they did.

An operator-filed issue has no filer task, so it is in nobody's subtree: only an
issue bit whose scope is global reaches it. A scope written for a bit the task does not hold
reaches nothing. An issue out of reach answers `no_such_issue`, never a denial.

**A task a decision started or resumed may `issue show` that issue** — the one
its `ls` row names as `issue=` — with no bit and whatever its scope, so the
worker can read the proposals and history its prompt does not carry (the prompt
says so), and may report its landing (`issue landed`) while the issue's newest
run is its own. Only these two, and only
that issue: any other issue, and `ls` / `stats`,
still need an issue bit, and such a refusal is still recorded as a caps request
— for `issue_view`, the bit that only reads, or `issue_edit` for `landed`.

**The task that filed an issue, and its descendants, may decide it** like any
other task whose `issue_decide` reaches it: a supervisor can file an issue as the
record of a piece of work and have its child carry it out. This grants nothing
`session new` does not: the started task holds at most what the decider holds.
The decision records who decided and from which program (`issue show`: `by`;
`--json`: `by`, `by_kind`, `by_surface`), and the task it starts is created by the decider, so the decider's spawn-depth limit applies. A task a decision resumes (`decide --task`)
keeps its parent.

Do not put `issue_decide` in a schedule's authority unless a watcher answering
issues is what you want. A watcher normally needs only `issue_edit`.

## Limits

| | |
|---|---|
| issues in the live list | 1000 (`issue archive` or `issue rm` a closed one; closed issues are archived 7 days after they close) |
| issues in the archive | 5000 (`issue rm` an archived one when full) |
| title | 256 characters, one line |
| body | 4000 characters |
| a proposal, the decision's free text | 1000 characters |
| proposals per issue | 8 |
| key | 256 bytes |
| history kept | 50 entries |

## Watcher recipe

A schedule that checks something and files an issue per finding (the schedule
needs `issue_edit`; the agent files with `harness-cli`, as in the
`supervising-workers` skill):

```bash
harness-cli schedule new --cron '0 9 * * mon-fri' --tz Asia/Tokyo \
  --repo /path/to/repo --agent claude --deadline 30m \
  --caps issue_edit \
  --prompt 'Run the flaky-test report. For each failing test that has no issue yet, run: harness-cli issue new --key "flaky:<test name>" --repo /path/to/repo --title "<test>" --body "<evidence>" --proposal "<fix 1>" --proposal "<fix 2>". Do not decide anything.'
```

The operator opens the Issues dialog, reads each body, picks a proposal and
presses **Decide and start**.

## Surfaces

- **CLI**: the verbs above; `harness-cli watch` also prints `issue <id8>
  kind=… state=…` lines from the `issues.status` topic; `ls` rows of a task an
  issue started carry `issue=<id8>` (and `from=issue`).
- **TUI**: `Y` opens the issues modal (a fifth table does not fit the 80-cell
  tab bar). In it: `N` new, `E` edit, `p` propose, `Enter` decide (opens the
  form: ←/→ chooses a proposal; the `task` row takes an ended task's id or
  prefix to resume it — the line under it shows what it resolves to — and
  `conv` adds `--resume-conversation`; ←/→ on the `deliver` row cycles commit /
  land / none; the `agent` row names a profile instead of the issue's (empty
  keeps it) and the `args` row takes the run's agent args as one shell-quoted
  line (empty: the issue's, as above; its placeholder shows them); the rows
  `kind`, `turn end`, `quiet`, `blocked`, `queue`, `pty`, `record`,
  `worktree` and `inject` are `session new`'s run options above (empty = the
  default; `on` / `off` for the last four; read through the verb's own
  grammar, so a word it refuses is refused by the form), and the form scrolls
  when it is taller than the terminal; `Enter` on `[ submit ]` sends; the
  authority picker sets what the task holds). The `N` and `E` forms have an
  `args` row for the issue's own agent args (on `E`, filled with the stored list;
  emptied, it clears it); `E` also has a `proposal [N]` row per proposal, filled
  with its text: a changed row rewrites that proposal (one per submit, never
  emptied — the form says so before sending), `d`
  detail, `c` close, `r` reopen, `x` delete (after `y`), `s` the next state
  filter (all → open → running → closed), `R` the next repo filter (all, then
  each repo the list holds, `-` last), `A` switches between the live list and
  the archive (`a` archives the selected closed issue; in the archive `u`
  unarchives it, `x` deletes it, and the keys that change an issue say it is
  read-only; opening the modal starts on the live list), `g` steps the grouping: a heading per
  repo, a heading per key prefix, none (the cursor skips the headings, so every key acts on an issue), and
  the `Key` column joins the table on a terminal of about 160 columns or more; the
  heading shows both filters and how many of the list they show; `S` the stats
  summary under the list (`issue stats` as three sparklines, filed / closed /
  open, each with its window total and its largest bucket; `S` again steps the
  bucket 3h → 1h → 1d → off; it re-counts whenever the list re-reads), with five
  lines of the figures under them where the window leaves the list ten rows, and
  `esc` closes. `issue landed` is on the CLI and MCP only: what pushed sends it.
- **WebUI**: the **Issues** button opens the dialog — the list, then a detail
  view with the body under "written by the filer", the proposals as buttons,
  a free-text box, a deadline, **Decide and start**, **Drop** and **Propose**;
  **✎ Edit**, **Reopen** and **Delete** for the states that allow them. The
  新規作成 form's **issue** tab files one by hand. A task row and sheet name
  the issue that started the task (**⚑ Issue** opens it). `issue …` works on
  the command line. In the new WebUI (`/static/next/`), the decision form's
  **実行する task** section lists the ended tasks with a search box ("新しい
  task を起動" by default) and a `--resume-conversation` checkbox; picking one
  turns the button into **Decide and resume <id8>**. Its list has the state
  chips (`all` / `open` / `running` / `closed`, each with its count), the repo
  chips (`all`, then one per repo the list holds, `-` for no repo, each with
  the count it would show), the **repo でまとめる** and **key でまとめる** toggles,
  one at a time (a heading per repo or per key prefix, which opens nothing) and a search box (title, id prefix, key, repo;
  space-separated words must all match); a row shows the issue's key beside its
  id. The chips, the toggles and the search
  words stay as set when an issue is opened. The **📦 アーカイブ** toggle swaps
  the list for the archive (`issue ls --archived`); a closed issue's detail has
  **📦 Archive**, an archived one shows an `archived` badge with **↩ Unarchive**
  and **🗑 Delete** only. The old page has none of it (frozen); `issue archive`
  and `issue ls --archived` work on its command line.
  The old page's dialog takes
  bug fixes only while both pages run, so there `--task` is on its command
  line. The new page's decision form also has a **deliver**
  selector; the old page's **Decide and start** sends none, so the server's
  default, `commit`, applies (`issue decide --deliver` works on its command
  line). The new page's form also has an **agent** selector — "(issue: X)"
  keeps the issue's, then every profile the runners report — and an **agent
  args** box (shell-quoted; its placeholder shows the issue's own args); on the
  old page, `--agent` / `--agent-arg` are on its command line. Its fold
  **実行の条件と形** holds `session new`'s run options with the 新規作成 form's
  controls (kind, turn end, quiet, blocked, queue timeout, PTY, PTY 記録,
  worktree, inject); left at their defaults nothing of them is sent. The old
  page's dialog has none of them (frozen); they work on its command line. The new page's
  新規作成 **issue** tab and its ✎ Edit take the issue's own args in the
  "Extra agent args" box (an edit fills it with the stored list; emptied, it
  clears it), and the detail shows `agent args: …`. Its ✎ Edit also shows a
  **Proposal [N]** box per proposal: a changed box rewrites that proposal (one
  per save; two changed, or one emptied, is refused on the form with the
  reason). The old page's edit dialog has no proposal boxes (frozen); `issue
  edit --proposal N --text T` works on its command line. The old page's issue tab
  has no such box (frozen); `issue new / edit --agent-arg` works on its command
  line. The new page's Issues screen has **📈 統計**: filed and closed per
  bucket as columns and the open count as a line, on one axis, with 区間
  (`--bucket`), 期間 (`--since`) and repo selects, a legend, the hovered or
  tapped bucket in words under the chart, and a 表で見る table; a switch per kind
  (`--exclude-key-prefix`); the pace, reopening and landing wait as tiles; and
  under the chart the share closed by age, the split of the time, the open
  issues' ages with the oldest (a press opens the issue), and a table and bars
  by kind. It reads the
  server's rows once (and again on an issue event or ↻) and re-counts on every
  select change without a round trip. The old page has no such view (frozen);
  `issue stats` works on both pages' command line.
