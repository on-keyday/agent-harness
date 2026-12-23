# A runner's roots in a file, with worktree mode per root — Design

Date: 2026-12-04. Line references are to `main` at `cd6dceb0`.

A runner reads the repos it serves, and for each whether a task gets a git
worktree, from a file on its own host. Worktree mode stops being a property of
the whole runner. This is step 1 of "One runner per machine"
(`docs/backlog.md`); step 2, changing the roots without a restart, rereads the
same file.

## 1. Problem

- **P1 — worktree mode is per runner.** `--no-worktree`
  (`cmd/agent-runner/main.go:146`, spec
  `2026-05-08-runner-no-worktree-mode-design.md`) is one boolean for the
  whole process. Compared flag by flag on 2026-12-03, it is the only setting
  that differs between the repo slots of one machine (set on 3 of 11), so it
  is what keeps those repos in slots of their own and blocks one runner per
  machine.
- **P2 — skill injection follows it, and is declared per runner.** A
  `--no-worktree` runner does not write `.claude/settings.json` and the skills
  unless `--force-inject-harness-settings` is set (`runner/session.go:873`).
  The runner declares the result once, `RunnerHello.skills_injected`
  (`runner/connect.go:608`), and the server stamps it on every task it assigns
  there (`server/task_handler.go:2217`, `server/scheduler.go:106`), which
  `ls` shows as `+skills` (`cli/list.go`). With the mode per root, one runner
  injects for some roots and not others.
- **P3 — the roots are fixed for the process's life.** `--roots` is read once
  (`cmd/agent-runner/main.go:390`) and sent once in
  `RunnerHello.allowed_roots`. With one runner per machine, changing a repo
  would restart every agent on the machine. Not solved here (step 2), but the
  source chosen now has to be one the runner can read again.

## 2. Goals, non-goals, anti-goals

Goals:

- A runner can serve worktree and worktree-less repos at once.
- Every place that decides by worktree mode decides by the task's recorded
  mode: its root's mode when it was created, or the one an opener named
  (D8, D10).
- The server knows, per root, whether a task there gets the skills, and says
  so on every surface that says it per runner today.
- The roots come from a file the runner can read again later (step 2).
- Whoever opens a task, and holds the bit for it, can choose the task's
  worktree mode and injection instead of taking the root's (D10, D11).

Non-goals:

- Rereading the file while running, and telling the server (step 2).
- Moving the fleet onto one runner per machine (step 3, operations).
- Any per-root setting other than worktree mode and skill injection.
- Roots set from the server or a client. Roots are the runner owner's
  declaration of what a remote server may make the host touch (grand design
  G9), so they stay on the runner's host. A root's default mode set from a
  client is step 2's question; a task's own mode chosen at open is in (D10).
  **Reversed 2026-12-24 for a runner whose file says `"remote_edit": true`:**
  `2026-12-24-runner-roots-remote-edit-design.md`. The file stays on the host,
  and the runner writes it.

Anti-goals — this fails even if the suite is green when:

- a task runs, or is queried, in a worktree mode other than its recorded one;
- changing a root's mode in the file (rather than naming a mode on a resume,
  D8) changes anything about a task that already exists: where it resumes, what `diff`, `exec`, file transfer and
  transcripts read, or who may read its transcripts;
- a task is shown `+skills` (or not) differently from what its runner did;
- a runner built before this change cannot register with a server built after
  it (D5).

## 3. Decisions

| # | Decision | Decided-by |
|---|---|---|
| D1 | The roots live in a file on the runner host, named by `--roots-file`, rather than in a new flag, so that step 2 can reread it. | operator, 2026-12-04 |
| D2 | JSON, read with unknown fields refused (as `--agent-profiles` and `scripts/sandbox/toolchains.json`). Shape in §5.1. | author, approved 2026-12-04 |
| D3 | `--roots` and `--no-worktree` stay as they are. `--roots-file` with either is refused at startup. | author, approved |
| D4 | Worktree mode and skill injection are carried per root in `RunnerHello`; the server stamps a task's `SkillsInjected` from its root. | author, approved |
| D5 | Registration stays compatible: a new server registers old runners (no per-root section, every root takes the runner-wide values) for as long as they exist, with no removal date. A new runner against an old server is refused `no_identity` and retries until the server is updated, so the server is updated first (Pitfall 10). | author, approved; the transition rule is the operator's standing one for the registration path |
| D6 | `ls` shows worktree mode and skill injection per root on CLI, TUI and WebUI; the task row's `+skills` is unchanged in meaning. | author, approved |
| D8 | A task's worktree mode and skill injection are recorded on the task by the server when it is created, from its root's mode then, and sent to the runner with every request about the task (§5.4). A later change of the root's mode affects new tasks only. A resume keeps the recorded mode unless it names one (D10), which then becomes the task's recorded mode. | operator, 2026-12-04 (recorded at creation; changeable on a resume, the agent's conversation given up) |
| D9 | The file holds the roots only (not the rest of the runner's settings); `--roots-file` is always given, with no default path (docs suggest `<home>/.config/harness/roots/<slot>.json`). Only `agent-runner` writes one: `--write-roots-file PATH`, with `--roots` and optionally `--no-worktree` / `--force-inject-harness-settings`, writes those settings as a file and exits, refusing an existing PATH — the shape of `--print-pubkey`. A `--roots-file` that does not exist stops the runner with that command in the message; it is never created implicitly. `scripts/runner.py`, `/runner-up` and a human at a shell all use this one writer. | operator, 2026-12-04 (one writer, reachable from a manual launch); author (roots only, no default path) |
| D10 | The opener of a task may choose its worktree mode and injection: on a new task the root's setting is the default, on a resume the task's recorded one. A resume that changes the worktree mode together with `--resume-conversation` is refused: the agent keeps its conversations per working directory, so it would answer "no conversation found" anyway. | operator, 2026-12-04 |
| D12 | An open that would make a worktree checks, at that moment, that the root is the top of a git work tree whose HEAD is a commit, and refuses otherwise, naming which, before anything is created on disk. The check is the runner's (the root is on its host), so the task record exists and ends failed with that reason, as a refused open does today; what changes is that the reason names the cause instead of `git worktree add`'s error. (Corrected while planning: "before a task is created" would need the server to ask the runner first.) The runner also warns at startup about a `worktree: true` root that fails the same check (a warning: the root can be fixed later, e.g. by `git init` and a commit, with no restart). | author, discussed with the operator 2026-12-04 |
| D11 | Choosing needs a new capability bit, appended after `host_log`; without it an open takes the root's defaults, and an open that names a mode anyway is refused `permission_denied` naming the bit rather than silently given the default (as `scope_not_permitted` refuses rather than clamps). No scope: creating names no task, as for `spawn`. | operator, 2026-12-04 (the bit; default without it); author (refusal over silent default, no scope) |
| D7 | Skill injection (`.claude/settings.json` and the skills, what `--force-inject-harness-settings` turns on) is a per-root setting in the file too, `inject`, defaulting to the root's `worktree` value. `--force-inject-harness-settings` stays for `--roots` and is refused with `--roots-file`. | operator, 2026-12-04 (per root); author (the default, and `inject: false` allowed on a worktree root) |

## 4. Approaches

| | what | trade-off |
|---|---|---|
| A | a flag, `--no-worktree-roots PATH,…` | smallest now; step 2 needs a rereadable source, so the flag would be replaced soon |
| **B (chosen)** | a roots file | a format and a parser now; step 2 rereads the same file |
| C | roots kept by the server, edited from the clients | removes the runner owner's control over what the host exposes (G9's reason for roots) |

A suffix on each `--roots` entry was not considered further: a Windows path
(`C:/workspace`) already contains the obvious separator.

## 5. Design

### 5.1 The file

```json
{
  "roots": [
    { "path": "/abs/path/repo-a" },
    { "path": "/abs/path/workspace", "worktree": false },
    { "path": "/abs/path/shared-repo", "worktree": false, "inject": true }
  ]
}
```

- `roots`: one or more entries, at most 255 (`allowed_roots_len` is a `u8`).
- `path`: absolute, in the host's own spelling; cleaned as `--roots` entries
  are today (`cmd/agent-runner/main.go:390-410`). A relative path is refused,
  not resolved against the runner's working directory. A path given twice
  (after cleaning) is refused.
- `worktree`: optional, default `true`.
- `inject`: optional, default the entry's `worktree`. `true` writes
  `.claude/settings.json` and the skills into the task's directory (the
  worktree, or the repo itself for a worktree-less root, which is what
  `--force-inject-harness-settings` does today); `false` writes neither, also
  under a worktree, where today they are always written. A task on an
  `inject: false` root has no inbox hook: a wake still reaches its terminal,
  but nothing fetches the messages for it, as for a worktree-less task today.
- Any other key, a wrong type or a file that does not parse: the runner exits
  at startup naming the file and the problem. It does not fall back to `.`.

### 5.2 The runner

`runner.Config.AllowedRoots []string`, `NoWorktree bool` and
`ForceInjectHarnessSettings bool` become one list of roots, each with its path,
worktree mode and injection; `--roots` / `--no-worktree` /
`--force-inject-harness-settings` fill it with one setting for all.

Every reader of `Session.NoWorktree` reads the mode the request about the task
carries (D8), not the runner's own setting:

- `runner/session.go:846-874` (the open: cwd, worktree creation, skill write),
  `:999`, `:1144` (cleanup, from the mode the task was opened with);
- `runner/git_query.go:574`, `runner/transcript_query.go:100`,
  `runner/file_transfer.go:112`, `runner/exec_run.go:41`.

The root's own mode is read only to declare it in the hello (§5.3), and as the
value of a request that carries none (a server from before this change). The
builder replaces the field with one function taking the request, so no reader
is left asking the runner-wide value.

### 5.3 The wire

`RunnerHello` (`runner/protocol/message.bgn`) gains, from its `reserved :u4`,
one bit `root_modes_present`, and after `held` — the end of the message — a
section present only when that bit is set: one entry per `allowed_roots` entry,
in the same order, carrying `no_worktree :u1`, `skills_injected :u1` and
reserved bits. The runner always sets the bit. `skills_injected` on the hello
itself stays and means "every root injects".

Why this shape: `RunnerHello` ends `RunnerAuth`, which ends `PskAuthRequest`,
decoded with `DecodeExact` (`server/psk.go:314`). A new server decoding an old
runner's hello sees the bit clear and reads no section, so the old runner
registers, every root taking the hello's `skills_injected`. An old server
decoding a new hello finds bytes after `held` and refuses it `no_identity`,
which a runner retries (Pitfall 10): the new runner registers once the server
is updated. `scripts/wire-skew-check.sh` covers the second case; the builder
adds a test of the first (an old hello, built without the section, registers
and its roots read the hello-wide value).

`RunnerInfo` (what `ls` receives) gains the same per-root modes behind the
same kind of presence bit, set exactly when the runner's hello carried them.
An old runner's hello carries no worktree mode at all — its runner-wide
`skills_injected` is `!no_worktree || force_inject` (`runner/connect.go:42`),
so the mode cannot be recovered from it — and for such a runner the clients
show no per-root mark and the runner-wide `+skills` as today, rather than a
guessed mode (author, after the builder check). Clients are built from the
same tree as the server they are released with; a client older than the
server is not a supported pair outside the registration path (individual
dogfood).

### 5.4 The server

The registry keeps, per runner, the roots with their modes
(`server/runner_handler.go:619-635`, `server/registry.go:56`).

`TaskEntry` gains the task's worktree mode and injection (D8). The first
assignment of a task (`server/task_handler.go:2217`, `server/scheduler.go:106`)
stamps both from the mode of the root the task's repo equals; a later
assignment (a resume) keeps them. `SkillsInjected` is the stamped injection,
so it no longer follows the runner a resume lands on. Both are written to the
WAL with the assignment.

The disk axis: a task recorded before this change has neither. It reads as
worktree-less when its recorded `WorktreeDir` equals its repo path (what a
`--no-worktree` runner reports, `runner/session.go:850`, `:866`), as a worktree
task when `WorktreeDir` is set to anything else, and as its root's current mode
when `WorktreeDir` is empty; its injection is its recorded `SkillsInjected`.
**Corrected after review (§8):** `WorktreeDir` is held in memory only — no WAL
event carries it — so this inference works only until the server restarts.
A task from before this build that is resumed after the upgrade's restart
takes its root's current mode. From this build on, a run whose mode the
server did not decide (an old runner's) records the mode it started with
(`task_work_mode`, written at TaskStarted), so it survives a restart.

The runner requests that can concern a task the runner no longer holds carry
the mode, each with a presence bit so a runner can tell a server from before
this change (and fall back to the root's mode): `RunnerGitQueryRequest`,
`RunnerTranscriptRequest`, `RunnerExecRunRequest` take `mode_present` and
`no_worktree` from their `reserved` bits, so an old runner ignores them.
`OpenExecRunnerRequest` has two reserved bits for three values: it takes
`mode_present` from them and carries the mode in a byte after its last field,
which the server writes only to a runner whose hello declared per-root modes,
so an old runner never receives it. File transfer
(`RunnerOpenFileTransferRequest`, `RunnerListFilesRequest`) needs nothing on
the wire: it reaches only a task the runner holds (`worktreeDirFor`,
`runner/file_transfer.go:108`), whose mode the runner recorded when it opened
it. (Corrected after reading the code while planning: the first version listed
six requests.)

### 5.5 Choosing at open

`OpenInteractiveRequest` (and the schedule's task spec, which creates the
schedule's task) gains a presence bit and the two values. The server, on a
request that creates a task:

- without the presence bit: stamps the root's modes (§5.4);
- with it: requires the new bit (D11), then stamps the requested values;
- on a resume: without the presence bit, the task keeps its recorded modes;
  with it, requires the new bit, then records and sends the requested values.
  Changing the worktree mode together with `resume_conversation` is refused
  with a new status, `mode_change_with_conversation`, whose message says to
  resume without the conversation (TUI `R` rather than `r`). A combination the
  open cannot honour has a status of its own here, as
  `conditions_without_background` and `oneshot_stream` do. Resume reach is
  checked as for every resume; the bit has no scope of its own.

What a switch leaves behind, stated in the help of both options:

- from a worktree to none: the task's branch `harness/<id>`, and its worktree
  if it held uncommitted changes, stay where they are; the agent, now in the
  repo itself, does not see them;
- from none to a worktree: the worktree starts from the repo's current HEAD
  (or re-attaches `harness/<id>` if an earlier run left it); uncommitted
  changes in the repo itself are not carried over.

### 5.5a Checking a worktree root (D12)

Before an open that makes a worktree — a new task, a resume that keeps or
switches to one — the server asks nothing new; the runner checks, in
`handleOpenExec` before it creates anything, that the task's root is the top
of its work tree (`git rev-parse --show-toplevel` equals the root) and that
`HEAD` resolves to a commit. A root inside another repo would otherwise get a
worktree of the enclosing repo, and an empty repo fails in `git worktree add`.
Failing either ends the open with a reason naming which, before anything is
created on disk; the task record ends failed with that reason. Today the same
case ends it with `git worktree add`'s own error, or (a root inside another
repo) does not fail at all. The check runs at every open, not
once at startup, so a root made a repo later works without a restart.
A bare repository is accepted too (§9).

The bit is default-off and attenuated like every other; the operator holds
it. The caps vocabulary gives it `ScopeNone`.

### 5.6 Surfaces

| Surface | Change |
|---|---|
| `agent-runner` | `--roots-file`; the startup refusals of §5.1 and D3; its help text; the startup log line names the file and each root's mode |
| `agent-runner --write-roots-file` | the writer (D9): its help text, its refusals (existing file, `--roots` missing, `--roots-file` given) |
| `scripts/runner.py`, `scripts/runner-autostart.py` | pass `--roots-file` through; neither writes the file |
| `/runner-up` | when asked for per-root settings, runs `agent-runner --write-roots-file` for the slot and starts it with `--roots-file`; its "add a repo" flow says to edit the file and restart the slot (until step 2) |
| CLI `session new`, `schedule new` | `--worktree` / `--no-worktree`, `--inject` / `--no-inject` (absent = the root's default) |
| TUI, WebUI open and schedule forms | the same two choices, defaulting to "the root's" |
| caps vocabulary, `caps set`, the three UIs' caps editors | the new bit (surface parity, as every bit) |
| CLI `ls` | each root shown with a mark when worktree-less and when it does not inject skills; `--json` gains the per-root modes |
| TUI | the runners table shows the same marks |
| WebUI | the runners panel shows the same marks |
| docs | `docs/operations.md` (runner setup); the no-worktree spec gets a line pointing here; the embedded skill text that describes `+skills` per runner and the `roots=` column (`runner/agentskills/harness-cli/references/peers.md`, `runner/agentskills/harness-cli/SKILL.md`) |

Walk `surface-parity-checklist` for the new runner field, the two open
options and the new bit.

## 6. Verification

| # | Question | How |
|---|---|---|
| V1 | Is the file read as §5.1 says? | unit tests: valid file; missing `roots`; relative path; duplicate; unknown key; wrong type; `--roots-file` with `--roots` and with `--no-worktree`; a missing file stops the runner naming `--write-roots-file`; `--write-roots-file` round-trips (what it writes, `--roots-file` reads back as the same roots and modes) and refuses an existing file |
| V2 | Does every former reader of `NoWorktree` follow the request's mode? | a runner test per reader, the request carrying each mode; and a request without the presence bit falling back to the root's mode |
| V3 | Is a task's mode its root's at creation, and kept? | server test: one runner, two roots of different modes, a foreground open and a queued background task on each; then the root's mode changed (the runner re-registered with the other mode) and the task resumed: its mode, `SkillsInjected` and the mode sent to the runner unchanged |
| V7 | Choosing at open | server test: an open naming modes with the bit gets them; without the bit is refused; without naming them gets the root's; a resume naming another mode switches the record and what the runner is sent; with `--resume-conversation` it is refused; a schedule's task follows its spec |
| V8 | Worktree root check | runner test: a root that is not a repo, a repo with no commit, a subdirectory of a repo — each refused before anything is created; the same root after `git init` and a commit opens without a restart |
| V6 | Old records | WAL replay of a task with `WorktreeDir` = repo path, one under `.harness-worktrees`, and one empty |
| V4 | Compatibility | an old-shape hello registers with the new server (test); `scripts/wire-skew-check.sh` for the other direction |
| V5 | Live | `scripts/dummy-harness.sh` with a runner on a roots file of one worktree root and one worktree-less root: a task on each opens in the right directory, `ls` marks the second root on CLI, TUI and WebUI |

## 7. Left to the builder

- Field names in the schema and in `--json`, and the exact marks in `ls`.
- How the commits are split.

## 8. Amendment — decided while building (2026-12-04)

Each was decided by the builder and is listed so this document matches what
shipped; none changes a decision of §3.

- **A schedule's choice is shown and edited by halves.** `ScheduleDetail`
  carries the stored `layout` (`schedule show`, its `--json`, and the TUI and
  WebUI schedule forms read it). An edit naming one half keeps the other
  stored half. A stored half can be changed but not cleared back to the
  root's — the spec has no way to say "clear" — so the forms refuse that edit
  rather than drop it.
- **Where the choice is offered.** CLI: `session new`, `schedule new` /
  `edit`. TUI: the background form (`N`), its resume, the schedule form, and
  the command line; the TUI has no form for a foreground open, so a
  foreground choice there is typed (`session new --no-worktree …`, or `y`'s
  prefilled resume line). WebUI: Compose (both tabs, every kind — a
  directory is made for an event-stream task too), the Resume… dialog, and
  the command input. A switch of a running task to background offers neither.
- **The flags conflict with `--exact`** at parse time, as the server's
  `resume_exact_mismatch` would refuse them anyway.
- **`ls` marks**: `[no-worktree]`, `[no-skills]`, `[no-worktree+skills]` (no
  comma: `roots=` is a comma-separated list); a root at the defaults, or of a
  runner that declared no modes, is unmarked.
  `ls --json` has `root_modes: [{path, worktree, inject}]` only for a runner
  that declared them. The TUI runners table shows the first root with its
  mark (the path is truncated, never the mark); the runner detail lists
  every root.
- **The startup log** names the file (`roots file`) when `--roots-file` is
  given; each root's mode is in the `runner config` line at connect.
- **A run on a runner that declared no modes** (an old runner) is sent none
  and runs in that runner's own mode, so the server decides nothing for it:
  an opener's choice stays pending for the next run on a runner that can
  honour it (not refused, not shown as applied), `+skills` is that runner's,
  and the mode is recorded from where the run started (§5.4 correction).
- **D9 is revisited by `2026-12-04-runner-roots-reload-design.md`**: the file
  is reread while the runner runs, and holds `max_tasks` beside the roots
  (R5 there). The suggested path D9 promised is now in `docs/operations.md`
  and `/runner-up`: `<home>/.config/harness/roots/<slot>.json`.
- **The conversation guard is in `TaskStore.Resume`** as well as the open
  handler, since a schedule's firing resumes without the handler: a firing
  whose stored layout would switch the bound task's worktree mode while
  `resume_conversation` is set is skipped as refused, with the reason in its
  history.

## 9. Amendment — a bare repository is a worktree root (2026-12-14)

Changes D12; decided by the operator on issue `64d84d49`.

A worktree root may also be a bare repository (`git clone --bare`) whose HEAD
is a commit. `git worktree add` serves a bare repository, but the check of
§5.5a asked `git rev-parse --show-toplevel`, which fails where there is no
work tree, so such a root was refused as "not a git repository".

The check now asks `git rev-parse --is-bare-repository --absolute-git-dir`
first. For a bare repository the git directory is its top and must equal the
root: git finds a bare repository from a directory inside it as well, so
without that comparison `<bare>/refs` would be accepted and given worktrees of
the enclosing repository, the case D12 refuses for a work tree. A repository
that is neither bare nor a work tree from where the root is (a work tree's
`.git` directory) is refused as "not a git work tree or a bare repository".
A task's worktree is made under `<root>/.harness-worktrees/`, inside the bare
repository's directory, as under a work tree's top.
