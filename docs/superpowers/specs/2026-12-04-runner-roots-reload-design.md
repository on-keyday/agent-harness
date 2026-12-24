# A runner rereads its roots file while it runs — Design

Date: 2026-12-04. Line references are to `main` at `d1ec37af`. Step 2 of "One
runner per machine" (`docs/backlog.md`); step 1 is
`2026-12-04-runner-roots-file-design.md` (the roots file, D1–D12 there).

## 1. Problem

- **P1 — the roots are fixed for the process's life.** `--roots-file` is read
  once at startup (`cmd/agent-runner/rootsfile.go`, `resolveRoots`) and the
  roots reach the server once, in `RunnerHello.allowed_roots` and
  `root_modes` (`runner/connect.go:589`, `buildRunnerHello`). With one runner
  per machine, adding or removing a repo restarts the runner, and a runner
  restart ends every agent on the machine (the runner is their parent).
- **P2 — so is `--max-tasks`.** It is sent once, in `RunnerHello.max_tasks`
  (`runner/connect.go:600-604`); only the server enforces it, from the
  registration (`server/registry.go:185`, `:438`,
  `server/task_handler.go:2168`). Raising it has the same cost as P1.
- **P3 — re-sending the hello is not a way out.** The hello is sent once per
  connection, and a runner that disconnects to reconnect fails every task it
  holds: the server marks them `runner_disconnected`
  (`server/server.go`, `failAndRevokeTasksOf`).

## 2. Goals, non-goals, anti-goals

Goals:

- Saving the roots file is enough: the runner notices, rereads it, and the
  server places and lists by the new roots and `max_tasks`, with no task
  stopped.
- A file that does not read changes nothing, and the operator can see why on
  every surface that shows the runner.

Non-goals:

- Rereading any other runner setting (agent profiles, hostname, `--listen`). **Reversed
  2026-12-24 for the agent profiles:** `2026-12-24-runner-agents-reload-design.md`.
- Changing roots from the server or a client (roots stay the runner owner's
  declaration, roots-file spec Non-goals and G9). **Reversed 2026-12-24 for a
  runner whose file says `"remote_edit": true`:**
  `2026-12-24-runner-roots-remote-edit-design.md`.
- Moving the fleet onto one runner per machine (step 3, operations).
- Noticing two runners of one machine that list the same root. It is possible
  today with `--roots`, and the effect is the same: an open there without a
  runner pin is answered `ambiguous_runner`. Rereading makes it easier to
  reach (a root added to one file while another runner still serves it) and
  as easy to undo (remove it from one file); "the same machine" could only be
  guessed from a shared key. Step 3's procedure stops a slot before its roots
  join another runner's file.

Anti-goals — this fails even if the suite is green when:

- a task that is running stops, or loses its directory, because the file
  changed;
- a task's recorded worktree mode or injection changes because its root's
  entry changed (roots-file spec D8: a root's mode decides new tasks only);
- the runner applies part of a file (some roots, not others) or a file that
  does not pass the startup checks;
- the server places a task on a root the runner no longer has, or refuses one
  on a root it has, for longer than one reload.

## 3. Decisions

| # | Decision | Decided-by |
|---|---|---|
| R1 | The runner notices a change by itself: it polls the file's modification time and size. No operator verb, no signal, no sentinel file. | operator, 2026-12-04 (option A over a `runner reload` verb and a host-local trigger) |
| R2 | Polling, not an OS file-change notification: no new dependency, the same on Linux and Windows. Every 2 s; a change is read once the stat has been the same on two consecutive polls, so a file mid-write is not read. | author, approved 2026-12-04 |
| R3 | All or nothing: a reread file is checked exactly as at startup (`ParseRootsFile`); one that fails changes nothing, and the runner keeps the roots and `max_tasks` it has. A file that is deleted or unreadable is a failure too. | author, approved |
| R4 | The reason of the last failed reread is sent to the server and shown wherever the runner is shown (`ls` row, `ls --json`, TUI runner detail, WebUI runner row); a successful reread clears it. | author, approved |
| R5 | The roots file may carry `"max_tasks": N` (N ≥ 1). When it does, it wins over `--max-tasks`; when it does not, `--max-tasks` (default 1) applies. Both at startup and on a reread, so a file that adds the key takes over and one that drops it goes back to the flag. Not refused beside the flag, unlike roots-file D3's `--roots`: restarts replay a slot's recorded argv (`scripts/restart.py`) and `scripts/dummy-harness.py` always passes `--max-tasks`, so a refusal would stop a runner from coming back after a restart. This revisits roots-file D9 ("the file holds the roots only"): it holds the roots and `max_tasks`. | author (precedence over refusal, after the builder check); operator asked for `max_tasks` to be reread (2026-12-04) |
| R9 | A changed configuration is announced to clients as a new `StatusEventKind.runner_updated` on `runners.status`, so the TUI (which refetches runners only on an event, `tui/app.go:708-723`) and `harness-cli watch` see it; `runner_registered` is not reused, since watch prints it as a registration and the TUI takes it as a retry signal. | author, after the builder check |
| R11 | Removing a root means no new work there, not a withdrawal of access: a task the runner still holds (running, detached or held) keeps every request it had — `git` queries, `exec`, transcripts — as well as file transfer and forwards, which already gate on the runner's own entry for the task (`worktreeDirFor`). A request about a task the runner no longer holds, on a root that is gone, is refused as a repo that is not allowed, as today. The three gates that read the roots today (`runner/git_query.go:569`, `runner/exec_run.go:197`, `runner/transcript_query.go:85`) become "a root, or a task this runner holds". | operator, 2026-12-04 (A: a removed root stops new work only; cancelling the task is how access ends) |
| R10 | A re-adopted task is bound to its runner whatever `max_tasks` says. Today `readopt` binds only up to capacity and leaves the rest unbound (`server/readopt.go`, "could not bind capacity"), which can only happen once `max_tasks` can drop below the running count (R7); an unbound task is invisible to `failAndRevokeTasksOf`. Capacity gates new admission only. | author, after the builder check |
| R6 | A new runner→server message, `RunnerMessageType.runner_config`, carries the reread configuration; the server replaces the registry entry's roots, root modes, runner-wide skills flag and `max_tasks`. | author, approved |
| R7 | Removing a root does not touch tasks running there; new opens and resumes on it are refused by the existing not-allowed paths. Lowering `max_tasks` below the running count stops nothing; new work waits until the count is below it. | author, approved |
| R8 | `--write-roots-file` writes `max_tasks` when `--max-tasks` was given explicitly, so a converted runner needs no flag the file would then conflict with. | author |

## 4. Approaches

| | what | trade-off |
|---|---|---|
| **A (chosen)** | the runner polls its file | saving is enough; errors need a place on the runner's row (R4) |
| B | an operator verb `runner reload <id>` | explicit timing and an immediate answer; a verb, a capability bit and three UIs, and a step after every edit |
| C | a host-local trigger (a sentinel beside `--shutdown-file`, or `agent-runner --reload`) | runs where the file was edited; reachable only from the runner's host |

## 5. Design

### 5.1 The file

The roots file of roots-file §5.1, with one optional top-level key:

```json
{
  "max_tasks": 24,
  "roots": [ { "path": "/abs/repo" }, { "path": "/abs/ws", "worktree": false } ]
}
```

`max_tasks` must be an integer ≥ 1 and at most 65535 (`RunnerHello.max_tasks`
is a `u16`); anything else is a parse error. Unknown keys are still refused.

### 5.2 The runner

- **One current configuration that outlives connections.** `driveAfterConn`
  builds a `Session` per connection and copies the roots into it
  (`runner/connect.go:460-463`). The reread configuration (roots and
  `max_tasks`) lives instead in one holder made in `cmd/agent-runner` and
  handed to every connection of both of its paths, dial mode
  (`cli.PersistLoop`) and listen mode (`ListenAndServe`, at most one server
  connection at a time) — `runner.Run` is not what `agent-runner` runs —
  swapped whole (an atomic pointer): `Session.roots()` and the
  gates built on it (`root`, `repoAllowed`, `modeFor`) read the holder, and
  `buildRunnerHello` builds each connection's hello from it. A reconnect
  therefore registers the current configuration.
- **The watcher.** Started beside the holder when `--roots-file` is given; stops with
  the process context. On a change (R2) it parses the file (R3). On success
  it swaps the holder, logs the roots added and removed and any `max_tasks`
  change, warns about a new worktree root that fails the roots-file D12
  check (as at startup), and sends `runner_config`. On failure it keeps the
  holder, logs the reason, and sends `runner_config` with the current
  configuration and the reason. A reason that is the same as the last one
  sent is not sent again.
- **No live connection.** The message is sent on the current connection if
  there is one; otherwise nothing is sent, since the next connection's hello
  carries the current configuration. The failure reason is NOT in the hello:
  it is sent once more after the hello when one is pending.
- **One datagram.** `runner_config` carries a subset of the hello plus a
  reason truncated to 256 bytes, so it is no larger than the hello the same
  roots already register with. It is still checked with
  `protocol.CheckControlMessage` before sending; an oversized one is logged
  and not sent (the server keeps the old configuration until the next
  connection).

### 5.3 The wire

`RunnerMessageType` gains `runner_config` (appended), and `RunnerMessage` its
variant:

```
format RunnerConfig:
    max_tasks :u16
    skills_injected :u1        # every root injects (the hello's meaning)
    error_present :u1
    reserved :u6
    allowed_roots_len :u8
    allowed_roots :[allowed_roots_len]AllowedRoot
    root_modes :[allowed_roots_len]TaskWorkMode
    if error_present == 1:
        error_len :u16
        error :[error_len]u8     # at most 256
```

`RunnerInfo` (what `ls` receives) gains, behind a presence bit taken from its
reserved bits, `roots_file_error` (the same bytes). `StatusEventKind` gains
`runner_updated` (appended), carrying the runner's identity as
`runner_registered` does.

Compatibility: a server from before this change cannot decode the new kind;
`RunnerHandler.Handle` logs the decode error and drops the message
(`server/runner_handler.go:137`), and the connection stays. Such a runner keeps
working on the roots it registered with. The server is updated first, as for
every wire change. A new server never receives the kind from an old runner.

### 5.4 The server

The `runner_config` route is owned by the runner connection itself (as
`hold_tasks_ack`). The handler replaces, under the registry lock, the entry's
`AllowedRoots`, `RootModes`, `SkillsInjected` and `MaxTasks` (≥ 1) and its
`RootsFileError` (cleared when absent), then runs `OnChange` (the scheduler's
Tick, so a queued task placed by the new roots or `max_tasks` moves) and
publishes `runner_updated` (R9). Nothing else is touched: `ActiveTasks`, held tasks, and
every task's recorded mode stay as they are. Placement (`Registry.Candidates`,
`server/registry.go:498`) and admission (`:185`, `:438`,
`server/task_handler.go:2168`) read the entry, so they follow on their next
call.

### 5.5 Surfaces

| Surface | Change |
|---|---|
| `agent-runner` | the watcher; a file's `max_tasks` over `--max-tasks` (R5); `--write-roots-file` writes `max_tasks` (R8); help text of `--roots-file` and `--max-tasks` say it is reread and which wins |
| `harness-cli watch` | prints `runner_updated` (R9) |
| CLI `ls` | `roots_file_error="…"` on the runner row when present; `--json` `roots_file_error`, omitted when absent |
| TUI | refetches runners on `runner_updated`; the runner detail shows `roots file:` and the reason when present; the runners table marks the row (`!`) when present |
| WebUI | the runner row shows the reason when present |
| docs | `docs/operations.md` "Runner roots": the file is reread (no restart), `max_tasks`, where a bad edit shows, and where the file lives by convention — `<home>/.config/harness/roots/<slot>.json`, beside `runner-key` and on every OS under the same rule (`os.UserHomeDir`, not `XDG_CONFIG_HOME` or `%APPDATA%`, `runner/runnerkey.go`), one file per slot so two runners of one machine keep theirs apart. roots-file D9 promised this suggestion and the docs never carried it. `/runner-up` "Per-root settings": the same path; edit and save, no restart |

Walk `surface-parity-checklist` for the new runner field.

## 6. Verification

| # | Question | How |
|---|---|---|
| V1 | Is a change noticed once, and only when complete? | runner test with a fake clock/stat: one change applied after two equal polls; a write in progress (stat changing) not read |
| V2 | All or nothing | runner test: a bad file, a deleted file, `max_tasks` 0 — the holder is unchanged and the reason is reported; the next good file clears it |
| V3 | Live gates | runner test: a root added is allowed at once; on a removed one a new open is refused, while a task opened before the removal keeps its entry and answers `git`, `exec` and transcript requests (R11); a task the runner no longer holds on that root is refused |
| V4 | Server | server test: `runner_config` replaces roots, modes, skills and `max_tasks`; `Candidates` and admission follow; `ActiveTasks` and task modes unchanged; a lowered `max_tasks` refuses the next open while running tasks stay; `runner_updated` is published; a re-adoption of more held tasks than `max_tasks` binds them all (R10) |
| V5 | Startup | a file's `max_tasks` wins over `--max-tasks`, a file without it takes the flag; `--write-roots-file --max-tasks N` writes it |
| V6 | Compatibility | an old server receiving `runner_config` keeps the connection (decode error logged), via `scripts/wire-skew-check.sh` or a test decoding the new kind with the old schema |
| V7 | Live | dummy harness on a roots file: add a root and open there, remove one while a session runs there (it keeps running and still answers `git diff` and `exec`; a new open is refused), lower and raise `max_tasks`, save a broken file and see the reason on CLI, TUI and WebUI, fix it and see it cleared — all without restarting the runner |

## 7. Left to the builder

- The holder's type and where it lives; the watcher's file layout.
- The exact log lines.
- The TUI mark's character, if `!` collides with an existing one.
