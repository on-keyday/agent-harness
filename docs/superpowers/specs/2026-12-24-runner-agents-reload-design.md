# A runner rereads its agent profiles while it runs — Design

Date: 2026-12-24. Line references are to `main` at `a63e6657`. Issue
`c98f0fe8`. The precedent is `2026-12-04-runner-roots-reload-design.md` (the
roots file, reread while the runner runs); its Non-goal "Rereading any other
runner setting (agent profiles…)" is reversed here for the agent profiles.

## 1. Problem

- **P1 — the profiles are fixed for the process's life.** They are built once
  from `--agent-*` and `--agent-profiles` (`cmd/agent-runner/main.go`,
  `buildProfiles`) and reach the server once per connection, in the hello
  (`runner/connect.go`, `buildRunnerHello`). Adding an agent, or picking up a
  fixed argv from `scripts/agent_presets.py`, restarts the runner, and a runner
  restart ends every agent on the machine.
- **P2 — a preset is expanded into the command line.** `runner.py up --agents`
  turns names into flags, so what the runner runs is a copy of the preset table
  as it was at that start, held in the process's argv.
- **P3 — a running task's profile is looked up again on every use.** `exec`,
  port forwards and transcript reads resolve the task's recorded profile name
  against the runner's current set (`runner/exec_run.go:226`,
  `runner/forward_place.go:74`, `runner/transcript_query.go:255`). That is
  correct while the set cannot change. With P1 solved alone, removing a profile
  would break `exec` into its running tasks, and redefining one (`isolated`
  dropped, another `execEntry`) would run a sandboxed task's `exec` on the host.
- **P4 — a refusal for a missing agent does not always name it.** A
  background open answers `profile_unavailable` with no message, and a queued
  task whose agent nobody offers waits `no_candidate`, the same word as for a
  repo nobody serves. Rare while profiles were fixed; ordinary once one can be
  removed.

## 2. Goals, non-goals, anti-goals

Goals:

- The runner notices a changed agents file, applies it whole, and tells the
  server; clients see the new list; no task stops.
- After `agent_presets.py` changes, one command brings the machine's files, and
  so its runners, up to date.
- A running task keeps the profile it was started with, for everything that
  asks where or how its agent runs.
- A file that does not read changes nothing, and why shows wherever the runner
  is shown.

Non-goals:

- Changing profiles from the server or a client. A profile is the command the
  runner executes, so a client that could write one could run anything as the
  runner's user.
- Rereading other settings (`--transcript-helper`, `--hostname`, `--listen`).
- Moving `kvm-runner` guests, `local-harness.py` and the dummy harness's own
  profiles onto a file. They keep passing flags, which keep working.

Anti-goals — this fails even if the suite is green when:

- a running task stops, or its `exec` / `forward` runs somewhere else than
  before, because the file changed;
- the runner applies part of a file, or ignores a key it does not know (an
  ignored `isolated` would put a sandboxed agent's `exec` on the host);
- a runner started from flags, or a registered unit, needs a change to come
  back up;
- a client can write the file through the harness's own verbs for the runner's
  configuration.

## 3. Decisions

`operator` rows are the operator's decision on the issue, `supervisor` rows the
supervising session's; every other row is the author's and open to change.

| # | Decision | Decided-by |
|---|---|---|
| A1 | The same mechanism as the roots file: the launcher writes the expanded agent settings to a file, `agent-runner` reads it through a new argument, notices a change, rereads it and sends the server its agents. | operator, 2026-12-24 |
| A2 | A running task keeps the settings it started with. | operator, 2026-12-24 |
| A3 | A preset update is applied by one command that rewrites the file. | operator, 2026-12-24 |
| A4 | Only the machine's file changes the profiles; no remote path. Neither `remote_edit` nor `runner_edit` covers it. | supervisor (written in the proposal the operator chose) |
| A5 | A file of its own, not a section of the roots file. | operator, 2026-12-24, on the supervisor's proposal |
| A6 | The argument is `--agents-file PATH`. It replaces every `--agent-*` flag and `--agent-profiles`, and is refused beside an explicit one. Merging would leave two sources for the default profile, one of which cannot be reread. `--agent-log-format` (already ignored) and `--transcript-helper` (one per runner, not a profile setting) stay flags. | author |
| A7 | JSON: `{"generated": {…}, "agents": [ … ]}`. Entries have the keys of `--agent-profiles`, so there is one vocabulary; the first is the default profile. `name` is required except on the first, where leaving it out names it after its `bin`, as `--agent-bin` does: the default's name in recorded tasks and schedules stays what it is today (`claude-in-podman.sh` for an all-sandbox slot), and the rule stays in one place. | author |
| A8 | Unknown keys are refused, unlike `--agent-profiles`, which ignores them: see the second anti-goal. The cost is that a file using a new key is refused by an older runner, which keeps its profiles and shows the reason; the writer leaves out keys at their default value, so that happens only to a file that uses the new key. | author |
| A9 | All or nothing, checked as at startup; polling every 2 s, read once two polls agree; the reason bounded to 256 bytes, sent once, repeated after a reconnect. The polling code is shared with the roots watcher, not copied. | author (roots-reload R2–R4 applied) |
| A10 | "The settings it started with" is kept per task id in the runner process: the resolved profile of the task's last run here. `exec` and `forward` answer from it. It outlives the run, because an ended task's transcripts are still read (A12). A task this process never ran is answered from the current set by name, as today. | author |
| A11 | A task's record is used only when its profile name is the one the request carries. The server's record can name another agent when the task's last run was on another runner. | author |
| A12 | Transcript reads ask the stores of the current profiles and that of the profile the task last started with. A store added to a profile is then read for tasks already recorded, which is what adding one is for, and removing a profile hides nothing that was written. The token-usage reader, which lives as long as the process, takes the same two at each read. The grant's store condition is applied after the union, unchanged. | supervisor |
| A13 | A new `RunnerMessageType.runner_agents`, not more fields on `runner_config`. The two files are read by independent watchers, and a combined message would make each resend the other's state. | author |
| A14 | The file's names are bounded: at most 512 bytes together, one length byte each included. The message is then always one datagram; the presets together use under half of that. Alternative: a stream, as for roots, for a list that has no reason to be long. | author |
| A15 | The server replaces the runner's agents, default agent and isolated-state bit, and announces `runner_updated`, the event a roots reread already uses. | author |
| A16 | When the default changes, an open that names no agent takes the new default from then on. Recorded tasks, schedules and issues hold a resolved name and keep naming the same agent. One exception follows from A7: a former default recorded under its bin's name (`claude-in-podman.sh`) is offered under its preset's name once it is not first, so what recorded the old name names an agent nobody offers (A17). | author |
| A17 | An agent nobody offers is said by name: the refusal's message names the agent and the repo, and on a session open and on writing a schedule also what the runners it could use offer; an issue decision already named the first two and is unchanged. A schedule's firing checks no agent, as before: it queues a task. What is offered is listed (at most 400 bytes) only to a caller shown every one of those runners. A queued task whose agent is offered by none of the runners that could otherwise take it waits `lacks_agent` (new, appended) instead of `no_candidate`, on the same condition, and is placed when the agent is offered again. It is not failed at once: a file being fixed would otherwise destroy the queue. Its queue timeout still ends it. | author |
| A18 | `runner.py up --agents X` writes `~/.config/harness/agents/<slot>.json` and starts the runner with `--agents-file`. The file is rewritten at each such start, as the expansion is today. `--agents X --agents-file PATH` writes PATH instead. | author |
| A19 | A generated file records how it was made: the names, the caller's `--agent-args`, the `PATH` they were judged against, the checkout, and a digest of the agents. A file without that record, or whose agents no longer match the digest, was written or edited by a person and is never overwritten: `up` starts with it and says so. One from another checkout is refused (its paths point into that checkout), unless that checkout is gone. | author |
| A20 | The one command is `scripts/runner.sh refresh-agents [--as TAG]`: it rewrites every file this checkout generated in the default directory, those its running slots were started with elsewhere, or one slot's, from its record, and prints what was added, removed and changed. It uses the recorded `PATH`, since `all` means "launchable by that runner" and the caller's shell may differ. | author |
| A21 | `agents:` grant conditions compare names, so a reread can put another program behind a permitted name. That is not a new authority: whoever can write the file could already restart the runner with other flags. It is documented beside the condition (§5.6). | author |
| A22 | After a runner restart the start-time profiles are gone (they are in memory only). No `exec` or forward then falls to the host by itself: a restart ends the runner's tasks, and the server refuses `exec_run` and forwards on a task that is not running (exec-place spec P11), before any profile is looked up. What runs in an ended task's worktree is `exec --host`, which is asked for and needs its own bit. A bit telling the runner that the task had run isolated was built and removed: no request could reach it. | supervisor asked for the rule; the author's answer |
| A23 | At start there is no earlier set to keep, so a file that is missing, unreadable or refused ends `agent-runner` with status 1 and the path and reason on stderr, as the roots file does. The reason is in the slot's log, and `runner.py up` prints the log's end and exits 1. The systemd unit is `Type=oneshot` with no `Restart=`: it goes to failed and does not loop. The Windows task retries at most 3 times, 5 minutes apart. | supervisor asked for the rule; the author's answer |
| A24 | Changing WHICH agents a slot offers is the same command: `refresh-agents --as TAG --agents LIST` (and `--agent-args`). The file remembers the list the slot was started with, so the next `up` with that unchanged list (a registered unit's, at boot) keeps the newer one and says so; an `up` naming another list wins, being the later decision. Refused without a slot named when there is more than one file. | supervisor (the command); author (how it survives a start) |

## 4. Approaches

| | what | trade-off |
|---|---|---|
| **A (chosen)** | the launcher writes a file; the runner polls it | saving is enough, the mechanism exists; a second file per slot, one wire message |
| B | the runner runs `agent_presets.py` itself | no file; the Go daemon then depends on Python and on the checkout at run time, and a broken table reaches the runner with no step in between |
| C | a verb that sends new profiles through the server | reaches every machine; it is remote command execution as the runner's user (A4) |

Trade-offs of A by kind. Function: an edit applies in about 4 s, not at once.
Security: the file is as sensitive as the runner's command line, so it is
written 0600 and not reachable through any configuration verb; the residual
path is §5.6. Non-functional: one `stat` every 2 s, and one stored profile per
task run for the process's life (a few hundred bytes each).

## 5. Design

### 5.1 The file

```json
{
  "generated": {"agents": "claude,sandbox-codex", "agent_args": "--model x",
                "path": "/usr/local/bin:/usr/bin", "checkout": "/abs/checkout",
                "sha256": "…", "started_with": {"agents": "claude"}},
  "agents": [
    {"bin": "claude", "oneshotArgv": ["{args}", "-p", "{prompt}"], "…": "…"},
    {"name": "sandbox-codex", "bin": "/abs/…/codex-in-podman.sh", "isolated": true, "…": "…"}
  ]
}
```

- `generated` belongs to `runner.py`; the runner requires it to be an object
  and does not read it. `started_with` is there only when A24 made the two
  differ. `scripts/agents_file.py` is the one writer and holds the location;
  `runner/agents_file.go` is the one reader.
- `bin` is required. Everything `NewProfileSet` checks is checked. A customised
  one-shot or interactive template needs its resume template, as the flags
  require of the default profile.
- At least one agent; names bounded by A14.

### 5.2 The runner

- One holder for the process (`AgentsState`, an atomic pointer to a
  `ProfileSet`), read by every connection's hello and Session.
- The watcher parses, resolves bins against the runner's `PATH`, warns as the
  start does (bin, stream adapter, undeclared sandbox wrapper, transcript
  stores), swaps the holder, logs added / removed / changed names and the
  default, and sends. A bin that does not resolve is a warning, not a refusal,
  as at startup.
- An open reads the holder once: every later decision of that open uses that
  one set, so a reread between two of them cannot mix profiles.
- The task's resolved profile is recorded when the task is registered (A10).

### 5.3 The wire

```
format RunnerAgents:
    agent_bin, agent_profiles, isolated_state, error (optional)
```

`RunnerInfo` gains an optional `agents_file_error`, its presence bit taken from
the reserved bits of the second flag byte and the text appended last.
`WaitReason` gains `lacks_agent`.

| | old server | new server |
|---|---|---|
| **old runner** | as today | as today: no `runner_agents` arrives |
| **new runner** | the message is not decoded and is dropped with a log line; the connection stays. The server keeps the hello's agents until the next connection | full |

A new runner against an old server therefore runs the right profiles but is
offered under old names until it reconnects; the task that names a removed one
fails with the runner's own reason. Server first avoids it. An older client
reads `lacks_agent` as `placing`, as it does every reason newer than itself.
While some runner reports an agents-file error, an older client (a cached wasm
page included) cannot decode the runner list, since the text is appended inside
a list element; `roots_file_error` was added the same way. Update the clients
with the server.

### 5.4 The server

A registry mutator replaces the agents, the default agent, the isolated-state
bit and the file error, and nothing else. Then the scheduler ticks (a queued
task may have become placeable) and `runner_updated` is published. A placement
decided just before the change reaches the runner, whose resolve fails the task
with `agent_profile: unknown agent profile …`, naming what it has.

The isolated-state bit is part of how the server tells whether two runners are
one host for reading an ended task's transcripts. A reread that flips it (the
first `*-in-podman` agent with its own state, or the last) has the effect a
restart under other flags has today.

### 5.5 Where it shows

| surface | what |
|---|---|
| `ls` runner row | `agents_file_error="…"` |
| `ls --json` | `agents_file_error` |
| TUI | the runners table's `!`; an `agents file:` line in the detail |
| WebUI, old and new page | the reason on the runner's card |
| open pickers, `ls` agents | the new list, on the `runner_updated` refetch |
| `ls` / TUI / WebUI task row | `lacks_agent:<agent>` for a queued task |

### 5.6 Who can change it

The file is written by the machine's user. No verb names it, and `runner_edit`
writes only the roots file its runner was started with. One path remains and is
documented: a worktree-less root that contains `~/.config/harness` lets
`file_write`, and every agent running there, reach the file. That is already
true of `runner-key` and the roots file. The podman wrapper does not mount the
directory.

### 5.7 The launcher

`runner.py up --agents X` checks that the slot is not already running before it
writes, so a repeated `up` does not change a live runner. `--dry-run` writes
nothing and prints the command and the file's content. The write is a temporary
file and a rename. `restart.py` replays `--agents-file` and so starts from the
file as last written; a registered slot re-expands, as today (A24 aside). It
refuses an override that describes an agent on such a slot, before it stops
anything: `agent-runner` would refuse the pair after the old one is gone.

Moving a runner that is on flags to a file takes one start through
`up --agents`: a registered slot moves by itself at its next restart. What
stays on flags, and what moving it would take:

| | to move it |
|---|---|
| `kvm-runner` guests | their start line is built on the host by `expand_agents_preset` with guest paths; `kvm-runner.py` would write the file into the guest and pass `--agents-file` |
| runners started from a stage directory (no checkout, no `runner.py`) | write the file elsewhere (`runner.py up --agents … --dry-run` prints it), correct the paths, copy it, and add `--agents-file` to the start line in place of the `--agent-*` flags; a change is then a new copy of the file |
| `local-harness.py` | write its file into its data directory, as it does its roots file |

## 6. Verification

| goal | how |
|---|---|
| reread, all or nothing, error once, resend after reconnect | unit tests on the watcher; dummy harness |
| a task running across a reread: `exec` and `forward` after its profile is gone or redefined | unit tests; dummy harness, `exec` into a live session after the removal |
| an unlisted agent refused by name; a queued task waits and is then placed | server tests, each beside an accepted control |
| the message fits one datagram at its largest | a size test against the 1170-byte floor |
| flags still start a runner; the two forms refuse each other | `cmd/agent-runner` tests |
| the writer's output is what the runner parses | a Go test that runs `agents_file.py` for every preset and parses the result |
| transcripts: a store added later, and one removed | unit tests, both directions |
| a file that cannot be used at start | `cmd/agent-runner` tests; `runner.py up` in a temporary home |
| the error on every surface | CLI, TUI and wasm tests; CLI, TUI and both WebUI pages on a dummy harness |
| one command refreshes | script tests in a temporary directory; dummy harness |

## 7. Left to the builder

Names of Go identifiers, the split of the shared polling code, and the order of
the implementation.
