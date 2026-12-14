# Pillar A — run modes, PTY records, retiring oneshot

Date: 2026-11-13. Line references are to `main` at `b3959555`.

Implements pillar A of
`2026-11-12-run-modes-and-records-grand-design.md` (cited below as **GD**,
its rows as G1…G46). This spec stays inside GD's decisions; where it settles
something GD left to it, the row says so. It lands in three stages (G44):
**A2 background mode** first, then **A1 PTY record**, then **A3 retiring
oneshot**. A2 (landed) and A1 are specified in full here. A3 is specified to
the depth its order requires: its decisions are settled before its plan is
written, and the questions still open for it are listed in §A3.

## Why

GD's intent, restated for the reader who has not read it: work a machine
starts and nobody watches must be able to wait for a free runner, run an
agent with a prompt it was given up front, and end itself on conditions —
then the oneshot kind, whose queue is the only part of it anyone needed, can
be removed. The first intended job is a repository watcher that triages new
issues and pull requests on a schedule (operator, 2026-11-13); pillar S
builds the schedule, A2 builds what each firing runs.

## Facts this spec builds on

Read on `b3959555`; each was traced to the handler, not inferred.

- **F1 — an interactive open never queues.** `handleOpenInteractive`
  (`server/task_handler.go:1723-2098`) picks the runner itself
  (`Registry.Candidates`, `:1816`), refuses a full one with `RunnerBusy`
  (`:1893-1896`), creates the task (`CreateWithinLimits` `:1931` or
  `Tasks.Resume` `:1914`), then marks it Running (`Tasks.Assign` `:1947`)
  and reserves the slot (`BindTask` `:1948`, return value ignored). It then
  sends `OpenExec` and builds the `SessionMux` (`:1986-2090`).
- **F2 — the queue only knows oneshot.** `Scheduler.Tick`
  (`server/scheduler.go:76-116`) walks every Queued task, and its `assign`
  is `sendAssign` → `AssignTask` (`server/server.go:1741-1770`), which the
  runner runs through `handleAssign`, the oneshot path. `AssignTask` carries
  no kind (`runner/protocol/message.bgn:280-309`).
- **F3 — a latent race, pre-existing (the walk before pillar 0 did not filter
  by kind either).** Between F1's create (status Queued, `OnCreate` fires)
  and its `Assign`, no scheduler lock is held, and `Tick` does not filter by
  kind. A `Tick` landing in that window would send `AssignTask` for an
  interactive task, which the runner would run as a oneshot with an empty
  prompt while `OpenExec` also starts it. Not observed; read from the code.
- **F4 — no end reason exists.** Only free-form `ErrorMsg` and the exit
  code. A cancelled PTY task is reported by the runner as exit 0 with no
  message (`runner/session.go:1220-1226`), and `TaskStore.Finish` turns
  Cancelled into Succeeded for exit 0 (`server/taskstore.go:846-858`). So
  today every cancelled interactive task ends `Succeeded`.
- **F5 — a server cancel is an immediate SIGKILL of the child process.**
  The per-task context is cancelled (`runner/hold.go:302-320`); the PTY
  child was started through go-pty's `CommandContext`, whose default
  `Cancel` is `Process.Kill()` on the child pid alone, not its group
  (go-pty `cmd_unix.go:24-36`). The SIGHUP→SIGTERM→SIGKILL ladder in
  objtrsf `exec/exec.go:381-390` runs only when the child's stdin stream
  ends. Two comments say a cancel meets the ladder or that "procTree
  signalled the group" (`server/dispatch.go:183`,
  `runner/session.go:1187-1189`); both are wrong for the PTY path.
  - **Measured 2026-11-13 (A-D16's check)** on a dummy harness with the
    harness settings injected (`-- --force-inject-harness-settings`), claude
    2.1.323 (haiku 4.5), manual mode:
    `session new --background --agent claude --deadline 15m --turn-end off
    --prompt "Please run this exact shell command with the Bash tool in the
    foreground and wait for it to finish: python3 -c 'import time;
    time.sleep(300)'"`, the permission prompt answered, then `cancel <id>`
    while the tool ran. (Claude Code itself refuses a standalone long
    `sleep` in its Bash tool, hence the python form.)
  - **The tool subprocess outlives the cancel.** `pgrep -a -x python3 | grep
    'time.sleep(300)'` still listed it 3 s and 13 s after the cancel, with
    the task already `end=cancelled`. Claude runs each Bash tool call under a
    `/bin/bash -c` wrapper that is a session leader of its own session
    (`ps -o pid,ppid,pgid,sid`: SID = the wrapper's pid), so the SIGKILL of
    claude's pid does not reach it; the wrapper was reparented to the user's
    `systemd --user`. A shell claude started with `run_in_background`
    survived the cancel the same way. A human's cancel takes the same path,
    so this predates A2.
  - **The conversation resumes intact.** `session new -d --resume <id>
    --resume-conversation --foreground --agent claude --prompt 'What exact
    shell command did I ask you to run in my previous message? Reply with
    only that command.'` showed the killed call as `Interrupted` and
    answered `python3 -c 'import time; time.sleep(300)'`.
  - So the plan's gate fired; A-D16 records the change it led to.
  - **A signal claude can handle does end its tool sessions.** Same setup,
    `kill -TERM <claude pid>` (and, separately, `kill -HUP`) during the
    tool call: 6 s later claude had exited and the tool process was gone,
    for both signals. Only claude was measured; Esc was not.
  - **After A-D16's change, PTY kind** (same setup, claude 2.1.323): one
    prompt had claude run, as three Bash calls, `setsid python3 -c 'import
    time; time.sleep(301)' >/dev/null 2>&1 </dev/null &`, the same with
    `nohup … sleep(302) … &`, then `python3 -c 'import time;
    time.sleep(300)'` in the foreground; `cancel <id>` while the last ran.
    6 s later (`pgrep -a -x python3`): sleep(300) gone, sleep(301) and
    sleep(302) still running — the hung-up claude ends its foreground tool,
    and what it started with a trailing `&` it leaves, `nohup` or not. The
    task read `Succeeded end=cancelled`, and `session new -d --resume <id>
    --resume-conversation --foreground` listed all three commands back.
  - **Stream kind**, the same prompt with `--stream` (approvals answered with
    `session stream approve … --allow`): the same three outcomes, and the
    resumed conversation listed the commands back. One of four stream
    cancels on that instance stayed `Cancelled` rather than `Succeeded`:
    `afterMuxStopped` (`server/task_handler.go`, since July) unbinds a
    terminal task when its stream ends, the runner closes the stream before
    it sends `TaskFinished`, and when the unbind wins the report is refused
    as from a non-owner and the dispatcher re-sends the cancel for about
    2.5 minutes. Older than this change; the end reason is right either way.
- **F6 — the idle evaluator.** `evaluateIdle` (`server/idle_signal.go:100-121`)
  checks program → lifecycle → quiet; `legSatisfied` (`:58-68`) implements
  await-idle D6/D18 with `muxStart` as the floor. It treats lifecycle
  `waiting`/`error` and program `blocked`/`error` as satisfying. Watchers
  are memory-only goroutines on a `SessionMux` (`ArmIdleWatcher`,
  `server/session_mux.go:1293-1323`, 500 ms tick).
- **F7 — after re-adoption a mux starts over.** `rebindHeldSessions`
  (`server/readopt.go:177-258`) builds a new `SessionMux` (new `muxStart`,
  zero `lastInput`/`lastOutput`) and loads the held screen capture, whose
  repaint includes the 7501 program state, stamping `programAt` after
  `muxStart` (`session_mux.go:435-437`). Lifecycle survives a deliberate
  restart only through the progress snapshot, without `LifecycleWorkingAt`
  (`server/taskstore.go:465-472`).
- **F8 — one deadline timer exists, shaped for a fixed set.**
  `watchHeldDeadlines` (`server/hold.go:444-460`) runs a startup pass, sleeps
  to the earliest deadline, and exits when none remain; nothing re-arms it
  for a deadline added later.
- **F9 — a detached open can already be sized.** `initial_rows`/`initial_cols`
  ride `OpenInteractiveRequest` when `detached` (`message.bgn:2388-2390`) and
  the server applies them at open (`task_handler.go:2066-2076`). Without
  them the PTY has no size until a client sends one.
- **F10 — the open request has 5 spare bits** (`reserved2 :u5`,
  `message.bgn:2380`) and no prompt field. `OpenExecRunnerRequest`
  (`message.bgn:324-346`, decoded by the runner) has no prompt either.
- **F11 — argv templates.** `{args}` and `{prompt}` are the only
  placeholders (`runner/agent_command.go:6-7`); interactive fresh and resume
  templates reject `{prompt}` (`:70-95`). Preset interactive templates are in
  `scripts/agent_presets.py` (claude `:132-133`, codex `:160-161`, agy
  `:189-190`, opencode `:227-228`, pi `:285-286`, bash `:306-307`, cmd
  `:322-323`).
- **F12 — measured output volume** (GD G43): claude idle about 4.5 B/s,
  waiting on a tool about 770 B/s, streaming about 3.3 KB/s. The waiting
  figure matters here: claude keeps drawing during a long tool call, so a
  quiet threshold of minutes is not reached while it works.
- **F13 — quiet works for the agents without hooks.** Measured 2026-11-13 on
  a dummy harness (`session snapshot --json --settle-ms N` `.live.bytes`, PTY
  40 rows × 150 columns): claude, opencode 1.18.18 and pi each produced **0 bytes** in three
  20 s windows while idle at their prompt; while running a 45 s
  `sleep 45` tool call, opencode drew 15–32 KB and pi 41–56 KB per 8 s
  window, falling to 0 once the turn ended. So byte quiescence over minutes
  separates working from done for all three. One run each; the earlier
  claude idle figure of 4.5 B/s (F12) was a single 45-byte frame not seen
  again.
- **F14 — the server cannot see argv templates.** `RunnerHello` advertises
  profile names only (`message.bgn:130-131`); templates are validated on the
  runner (`runner/agent_profile.go:83`, `runner/session.go:631`), whose only
  refusal of an `OpenExec` is `TaskFinished(-1, …)` (as for a missing stream
  adapter, `runner/session.go:955`).
- **F15 — control messages are one datagram.** Both the open request and
  `OpenExecRunnerRequest` are size-checked as single control messages
  (`cli/client.go:333`, `server/runner_send.go:27`; about 1170 B over UDP).
  `AssignTask` sends its prompt on a stream for this reason
  (`message.bgn:280-292`).
- **F16 — "mode" already means kind in this code.** The resume path calls
  the per-open, latest-recorded `Kind` a mode (`task_handler.go:1774-1778`,
  `taskstore.go:654-658`), and `submit --resume` changes any task's kind to
  oneshot (`task_handler.go:1425-1445`, `taskstore.go:695`). This spec
  therefore says **run mode** for foreground/background.
- **F17 — no cancel actor is recorded.** The cancel handler records no
  principal (`task_handler.go:438-446`) and `task_cancelled` carries none
  (`taskstore.go:910`). `TaskEntry.AuthorityActor` is who last wrote the
  task's authority, not who ended it.
- **F18 — every conversational preset's agent takes an initial prompt on an
  interactive start; the shells do not.** Read from each binary's `--help`
  on 2026-11-13: claude 2.1.322 takes a positional (`claude [options]
  [command] [prompt]`); codex-cli 0.165.0 a positional (`codex [OPTIONS]
  [PROMPT]`); agy 1.5.3 `--prompt-interactive`/`-i` ("Run an initial prompt
  interactively and continue the session"); opencode 1.18.18 `--prompt`;
  pi 1.4.0 a positional after `--` (`pi [options] [--] [@files...]
  [messages...]`, with an "Interactive mode with initial prompt" example).
  bash has no form that runs a command and stays interactive (`-c` exits);
  cmd's `/k` does, unchecked here (no Windows host). Help text only: no
  agent was started with a prompt, and the resume forms (`--continue`,
  `resume --last`) were not checked.
- **F19 — the stream kind shares the session machinery but not every
  signal.** A stream open goes through the same `OpenInteractiveRequest`,
  detached `SessionMux` and re-adoption as interactive
  (`interactiveKind`, `task_handler.go:2877-2881`; `readopt.go:123`).
  - Lifecycle is kind-independent: it arrives as `LifecycleSet` keyed by
    the reporting task's principal, with no kind check
    (`server/lifecycle.go:17-50`). That claude's hooks fire under the stream
    adapter was not observed.
  - Program state does not exist for it: the screen model, which reads
    OSC 7501, is written only when the mux is a terminal
    (`session_mux.go:293`, `:368-376`).
  - Quiet is computed (`lastOutput` is stamped outside that branch,
    `:382`) but measures NDJSON events, which stream-json emits per message.
    Inferred, not measured: a long tool call emits nothing, so quiet would
    fire mid-turn, unlike the PTY, where the agent keeps drawing (F12, F13).
- **F20 — the stream adapter already takes a first prompt; nothing sends
  one.** `streamagent.Options.Prompt` is sent as the first user turn
  (`runner/streamagent/claude.go:82-84`, `:171-173`), and `StreamTask` passes
  it as `--prompt` (`runner/streamtask.go:95-96`), but the runner builds every
  stream task with none (`runner/session.go:1085-1091`). The adapter's
  pending-approval count has a callback (`StreamTask.OnPending`,
  `streamtask.go:53-56`) that nothing wires, so the server does not know it.
  The event-stream spec's `--approve-timeout` (its §4) was never built.
- **F21 — an unsized PTY and an untrusted directory, per agent.** Measured
  2026-11-13 on a dummy harness (fresh repo under `/tmp`), each agent opened
  with `session new -d`, read after 15–20 s with
  `session snapshot --raw --without-synth` and `ls`:
  - Opened with no size (0×0): claude 2.1.322, agy 1.5.3, opencode 1.18.18
    and pi 1.4.0 draw their first screen at about 80 columns; codex 0.165.0
    draws nothing (594 B of empty synchronized-update frames) until resized,
    then draws at once. The comment at `cli/session_opts.go:53-54` saying agy
    also draws nothing is stale for this version.
  - Opened at 40 rows × 120 columns in a directory never trusted: claude, codex and agy stop
    at their folder-trust dialog. agy reports `program=blocked:permission`;
    claude and codex report neither program nor lifecycle (claude reports
    `program=idle` as soon as the dialog is answered). An agent remembers the
    answer per directory.

## Decisions taken

**operator** = chosen by the human in conversation; **GD** = inherited from
the grand design row named; **this spec** = the author's call, to check.

| # | Decision | Decided by |
|---|---|---|
| A-D1 | **A task carries a run mode, `foreground` or `background`, and it can be changed** (G1, G24 as amended; "run mode" because "mode" already names kind, F16) — at a resume, or while the task runs (A-D19); an attach alone never changes it. Foreground is the zero value, so every existing task and every WAL record without the field is foreground. **A resume may name either run mode; one that names none takes the task's current one**, so a plain resume of a background task (the TUI's resume keys included) is a background resume, and foreground is reached only by asking for it. `submit --resume` of a background task is refused `mode_mismatch` (a new `SubmitStatus` value): it would turn the task into a oneshot with no session to watch. A task bound to a schedule (pillar S, GD G46) leaves its schedule when it becomes foreground; that change needs the schedule bit as well (G34), since it edits the schedule | GD (G24), operator (changeable; leaving the schedule on foreground), this spec (zero value, default on resume, refusals, the schedule bit) |
| A-D2 | **Background applies to both session kinds, interactive and stream** (G1: run mode is independent of the data plane). Placement and ending are shared (F19). What differs for stream: the prompt goes to the adapter as its first user turn (A-D3, F20); the turn-end signal is lifecycle only (A-D7); blocked is lifecycle `waiting` (A-D9). The stream kind's adapter exists for claude only, so a background stream open names a profile that serves streams, as a foreground one must today | operator (include stream), this spec (the per-kind differences) |
| A-D3 | **Both run modes take an initial prompt (G6).** The open request and `OpenExecRunnerRequest` carry a prompt (on a stream, A-D17). **For the stream kind** the runner hands it to the adapter's existing first-turn prompt (F20); no template is involved and `prompt_unsupported` does not arise. The rest of this row is the interactive kind. Interactive fresh and resume templates accept `{prompt}`; an empty prompt drops the token entirely rather than passing `""`, and a flag-borne prompt is written as one token, `--flag={prompt}`, and dropped whole (a two-token `-i {prompt}` would leave a bare flag, so presets do not use it). The five conversational presets get `{prompt}` in F18's form for each agent; a positional prompt (claude, codex, pi) follows `--`, so a prompt starting with a dash or naming a subcommand is not parsed as one, and a template `--` directly before a whole `{prompt}` is dropped with it when there is no prompt (a stream adapter appends its own flags after the argv). Known residue: pi reads a prompt starting with `@` as a file even after `--`, and claude's parser may still dispatch a one-word prompt that names one of its subcommands (inferred from its parser, not run); the plan starts each one with a prompt, fresh and resumed, and confirms the prompt becomes the first turn. A profile whose interactive template has no `{prompt}` — after that, only the shell presets and a hand-written profile — cannot take one, and **the runner refuses** such a start with `TaskFinished(-1, "prompt_unsupported: …")`, the shape it already uses for an unresolvable profile (`runner/session.go:933-938`): the task ends `Failed` with end reason `failed` and that message, in either run mode. A shell command meant to run once belongs to a oneshot. Not chosen: dropping the prompt silently (an unprompted background run idles to a `turn_done_quiet` that reads like a finished turn); typing it into the PTY (needs a readiness signal some agents lack, and multi-line paste and Enter handling differ by agent and version — revisit only if an agent with no argv form appears); advertising prompt support in `RunnerHello` so the server refuses at open (a wire change for a case F18 leaves to misconfiguration; the cost accepted is that a background task with such a profile fails at placement, not at open) | GD (G6), this spec (drop when empty, runner refuses, no typing, no hello advertisement) |
| A-D4 | **A background open is enqueued, never refused for capacity or for no runner (G26).** It is created Queued and placed by `Tick`. Refusals that remain at open time: grant (`ScopeNotPermitted`), spawn limits, a resume target that is missing or not terminal, a missing required field (A-D5, A-D6, A-D7), and — when candidates exist — `ProfileUnavailable`. No runner is chosen at open time, so `AmbiguousRunner` is never answered: when several runners could take the task, `Tick` gives it to the first free one in `Candidates` order (connected earliest, then id), and an opener who cares pins one with the selector (`--runner`/`--host`) | GD (G26), this spec (which refusals stay, first-free placement) |
| A-D5 | **A background create must name its agent profile; a background resume that names none takes the task's recorded one.** A foreground open with no profile expands the candidates into (runner, profile) pairs and, when there is more than one, answers `AmbiguousRunner` so the client can pick (`server/task_handler.go:1858-1892`). A background open has no such step (A-D4), and an unnamed profile would be resolved by whichever runner frees first. Every fleet runner carries all presets (operator memory: fleet runs `--agents all`), so a bare open is ambiguous there anyway. On a resume the profile names which agent's conversation the task holds — claude's conversation cannot be continued by codex — so, like the run mode (A-D1) and unlike the prompt and conditions (A-D7), it defaults to the task's current value, as a pinned foreground resume already does (`:1859-1862`) | this spec |
| A-D6 | **The deadline is required when a background task is created; no server default** (G41). Given as a duration; resolved to an absolute time when each run starts (A-D10) and persisted (G4). **A background resume must state it again**, as a create does (A-D7's rule: nothing is reused from the task) | GD (G4, G41), operator (stated on every open, resume included; A-D19 for a switch) |
| A-D7 | **Background conditions, stored on the task:** deadline duration (required); turn-end signal `off`/`quiet`/`lifecycle`/`program`/`any`, default `any` (G33) — for the stream kind only `off`/`lifecycle`/`any` are accepted and `any` means lifecycle, since program does not exist there and quiet would fire mid-tool-call (F19); `quiet` or `program` on a stream open is refused `turn_end_unsupported`; quiet threshold, default **5 minutes** (F13 shows minutes separate working from done); blocked limit, default **5 minutes**; queueing period, unset by default (G29); PTY size (interactive kind), as the opener sent it — **no server default**, the G41 pattern: the CLI's `--rows`/`--cols` default to 40 rows and 120 columns on a detached or background open — the same values as `session snapshot`'s fallback render size (`cli/verb/table.go:3082-3083`), so an unsized read and a default-sized PTY agree — and an explicit `--rows 0 --cols 0` sends none and leaves the PTY 0×0 as today (kept for experiments, F21); the TUI keeps sending its own terminal's size; the WebUI sends its size. **A resume uses only what its own request carries; nothing is reused from the task**, in either run mode — except the two values that say what the task is rather than how this run goes, the run mode (A-D1) and the agent profile (A-D5), which default to the task's. A background open or resume must carry a prompt (refused `prompt_required` otherwise: a background run with no prompt would never report `working` and could only end at its deadline) and a deadline (A-D6); every other condition not on the request takes the create-time default above. `TaskStore.Resume` keeps overwriting the stored prompt with the request's (`e.Prompt = prompt`), now for the conditions too. What the task stores is the current run's values, read for display and for re-deriving conditions after a restart (A-D13). A schedule holds its own prompt and conditions and passes them on every firing (G38); a front-end resuming a task prefills its form from the task's last values (A-D15), the G41 pattern | GD (G29, G33), operator (0×0 stays expressible; nothing reused on resume, the schedule holds its prompt), this spec (the defaults, front-end size default) |
| A-D8 | **What ends a background run**, evaluated by the server, each with its end reason (A-D11): the process exits (`process_exit`); the deadline passes (`deadline`); a turn ends on the chosen leg (`turn_done_lifecycle`, `turn_done_program`, `turn_done_quiet`); the agent reports `error` on lifecycle or program (`agent_error`); the agent stays blocked longer than the limit (`blocked_timeout`); the queueing period passes while still Queued (`queue_timeout`). The action is cancel (G3) | GD (G3, G4, G29), this spec (`agent_error` split from turn end) |
| A-D9 | **Turn end and blocked differ from await-idle's evaluator** (F6), which counts `waiting`/`blocked`/`error` as satisfying. For a background run: a turn end is lifecycle `idle` or program `idle`/`done`, or quiet; lifecycle `waiting` or program `blocked` starts the blocked clock and never counts as a turn end; `error` is A-D8's `agent_error`. **G16 applies to every leg, and per run:** a lifecycle or program turn end counts only after that leg reported `working` since the run started (A-D10); the quiet leg only after output arrived since it started. Within one mux this is the same as await-idle's `muxStart` floor; across a re-adoption the run's facts are carried over (A-D13), so a turn that ended while the server was down still ends the run. The blocked clock runs while a blocked state stays the latest report, and stops on any `working` or turn end. **For the stream kind** only the lifecycle leg exists (A-D7). The plan measures whether claude under the adapter reports lifecycle at all, and `waiting` while an approval is pending (F19). If `waiting` is not reported, the plan wires the adapter's pending count to the server (F20) and a pending count above zero is the stream kind's blocked state; if lifecycle is not reported at all, background stream is refused until it is, as its own stage | GD (G4, G16, G33), this spec (the state sets, quiet's G16 reading, the clock, the stream fallbacks) |
| A-D10 | **A run starts when `Tick` places it** (`TaskStore.Assign`, server clock). The deadline resolves then, is written on `task_assigned`, and keeps running while the task is Held. The queueing period resolves when the task is queued (create or resume) and is written on that record | GD (G4, G27, G29), this spec (server clock at Assign) |
| A-D11 | **The end reason is a task field, recorded for every task, both modes** (G5): `process_exit` when the runner reports the end of a task nobody cancelled; `cancelled` when a principal cancels, with who did it in a new field (operator, or the agent task's id; persisted on `task_cancelled` and carried in `TaskInfo` — the authority actor is not reused, F17); A-D8's values for automatic ends; and the existing failure paths keep `ErrorMsg` and get `failed` (`runner_disconnected`, `hold_expired`, `server_restart` stay as the message). It is written with the record that ends the run (`task_cancelled`, `task_finished`, `task_failed`); `Finish` after a cancel keeps the reason the cancel wrote. The status machine is untouched (G5): an automatic cancel will usually read `Succeeded` (F4), and the end reason is what the operator reads. Until A1 introduces runs, the field holds the latest run's reason | GD (G5), this spec (vocabulary, every task, latest run until A1) |
| A-D12 | **`Tick` places only queued work it can start: a task whose kind is oneshot, or whose run mode is background.** (Every oneshot task is foreground by A-D1's zero value, so the rule is on kind for those.) A foreground interactive or stream task is never placed by `Tick`, which closes F3. For a background task, placement starts a detached session on the chosen runner through the same code an interactive open uses after it has chosen a runner (F1's steps from the ticket onward), extracted into one function both call, for either session kind. An interactive task gets the PTY size stored for it | this spec |
| A-D13 | **Conditions survive a restart by being re-derived, not by persisting watchers.** Deadlines and queueing periods are absolute times in the WAL; one deadline watcher (F8's shape, but woken whenever a deadline is added rather than exiting) covers both, with a startup pass after replay. Turn-end and blocked watchers are armed on the mux whenever a background session gets one: at placement and at re-adoption (`rebindHeldSessions`). **A-D9's per-run facts cross a deliberate restart in the files the server already writes when it stops, not in the WAL**: only a deliberate stop re-adopts (a crash fails the task), so only the state at that moment is needed. The progress snapshot (`writeProgressSnapshot`, `server.go:1179`) gains `LifecycleWorkingAt`, which it lacks today (F7); the held capture (`loadHeldCapture`, `session_mux.go:476`) gains the mux's `programWorkingAt` and whether output arrived in this run. A carried time after the run's start counts as `working` seen in this run, so a restored idle state — which is the runner's live screen at re-adoption, not a stale one — ends a run that had worked, and cannot end one that had not yet started its first turn (on the lifecycle and program legs; the quiet leg counts any output since the run started, which an agent's startup draw already is — A-D18). The quiet clock starts again at re-adoption. Accepted costs: a quiet turn end is delayed by up to one threshold across a restart; if either file is missing or unreadable the run falls back to the per-mux floor and runs on to its deadline, which fails toward not ending a run | this spec |
| A-D14 | **Every surface shows, for a background task:** the mode; the end reason; the deadline (absolute, and remaining while running); and, while Queued, **why it waits** — no connected runner has the repo as a root and matches the selector and profile, or such runners exist and none has a free slot (G27). The wait reason is computed when a listing is built, from the same `Candidates` call `Tick` uses, not stored | GD (G27), this spec (computed at listing) |
| A-D15 | **Surfaces for opening a background session.** CLI: `session new --background` (implies detached) with `--prompt`, `--deadline` (required), `--turn-end`, `--quiet`, `--blocked`, `--queue-timeout`; `--prompt` is accepted in foreground too; with `--stream` the same flags open a background stream session. The TUI and WebUI offer background wherever they open a stream session. On a resume, the TUI and WebUI prefill the prompt and every condition from the task's last run; the CLI prefills nothing (`--prompt` and `--deadline` are required on a background resume as on a create; `--agent` defaults to the task's, A-D5). TUI: the `session new` command line takes the same flags, and a form for background opens prefills the deadline with 1 hour. WebUI: Compose gains a prompt field and a background section (deadline prefilled 1 hour, turn-end select, the other limits), and sends the PTY size. A resume takes `--background`/`--foreground` (neither = the task's current run mode). Switching a running task (A-D19): CLI `session mode <id> foreground`, or `session mode <id> background --deadline D` with the condition flags above; the TUI and WebUI offer it on the task row and while attached, and warn when the task is bound to a schedule. The plan walks `surface-parity-checklist` | GD (G41: front-ends may prefill), this spec (flag names, verb name, 1 hour prefill) |
| A-D16 | **Every cancel reaches the agent through a signal it can act on, not a bare SIGKILL** — a human's and an automatic one alike, since F5's leak is the same for both. The plan's measurement (F5) found claude's tool subprocesses outliving the SIGKILL, and found claude ending them itself on SIGHUP or SIGTERM. **PTY kind:** the runner ends the session's input (`sessionRelay.endInput`), which runs objtrsf's existing SIGHUP → SIGTERM → SIGKILL ladder (`exec/exec.go`), the path every other end of a session already takes; the context cancel follows after a grace as a backstop. **Stream kind:** no PTY, so no ladder, and closing stdin means "finish the turn"; the runner sets objtrsf's `KillProcessTree` (TERM to the adapter's group, KILL after 2 s), and the adapter passes a SIGTERM on to the agent instead of `CommandContext`'s SIGKILL. **What the agent deliberately detached into its own session is not the harness's to stop**: the harness signals the agent (PTY) or the adapter's group (stream), never a cgroup or a descendant walk, and tests pin that a `setsid` child survives. Not on Windows: there the tree is a job object that also kills everything on a clean end and cannot be opted out of (ssh-gateway spec, "A second flag was added here and removed again"), so the stream kind keeps today's kill there, and the PTY ladder's signals reduce to its final kill. A backstop that stops agents which ignore both signals (a cgroup kill) would also stop deliberately detached processes and is not built; it needs an opt-out shape first | operator (all cancels; reuse the existing ladder), this spec (stream kind, Windows, no cgroup) |
| A-D17 | **The prompt travels on a stream on both legs**, client→server and server→runner, never inside the open request or `OpenExecRunnerRequest` (F15; GD G13's rule, `AssignTask`'s precedent). A triage prompt can run to several KB, and a background open accepted over WebSocket would otherwise fail only at placement, on a UDP runner, after the opener was told it was queued. The size cap is the plan's, stated on every surface; it must fit the runner's last hop, which for the stream kind is the adapter's `--prompt` argument (F20), bounded on Windows by the 32,767-character command line | this spec |
| A-D18 | **The harness does not answer an agent's folder-trust dialog** (F21). A background run in a directory its agent has never trusted stops at the dialog with its prompt unprocessed; the operator attaches (an attach or the TUI grid view) and answers it once, and the agent remembers the directory. A schedule resumes the same task and so the same worktree (G38), so this happens on its first firing only. Until answered, the run ends as its agent reports it: agy at `blocked_timeout`; claude and codex report nothing at the dialog, so under the default `--turn-end any` the dialog's own draw satisfies the quiet leg and the run ends **`turn_done_quiet` once the quiet threshold passes (5 min by default) with its prompt unprocessed** (measured with claude 2.1.323, 2026-11-13), and at `deadline` only under `--turn-end lifecycle` or `program`. That gives the operator the quiet threshold to attach and answer; an unanswered dialog repeats on every firing, since the directory stays untrusted. Accepted (operator, 2026-11-13) over reading the screen for a blocked state, on the grounds that it is a first-firing matter with minutes to act; the docs say so Not chosen: writing trust into the agent's own config files (foreign files, version-specific formats, and claude rewrites its file while running) and typing the answer into the PTY (depends on each dialog's wording and order). The stale comment F21 names is corrected | operator (attach and answer), this spec |
| A-D19 | **A running session task's run mode can be switched**, by an explicit request, never by an attach. Session kinds only (interactive and stream, A-D2): a oneshot task has no mux to watch and is refused. Use: a human attaches to a background run and takes it over without being cut at the next turn end or the deadline; or leaves a foreground session to finish on its own. **Background → foreground** disarms the run's deadline and condition watchers; the task then runs until a human ends it. **Foreground → background** needs a deadline (A-D6) and takes the other conditions from the request or the create-time defaults (A-D7); no prompt, the run is already under way. The deadline counts from the switch, and turn end and blocked are evaluated as for a run that started then, except that the G16 facts of A-D9 still count from the run's start: a turn end counts only when it is reported after the switch and after a `working` in this run (a turn that had already ended before the switch does not end the run on the first tick), quiet measures from the later of the last output and the switch, and the blocked clock starts at the switch if a blocked state is current. Allowed while the task is Running, Detached or Held; **refused while Queued** (`Tick` does not place a foreground task, A-D12, so a queued task switched to foreground would never start: cancel it and resume in foreground instead). Gated by `cancel` on the task, since either direction changes how the run ends; a task bound to a schedule also needs the schedule bit to become foreground (A-D1). **A task may not switch its own run mode, in either direction**: to foreground would remove its own deadline, and to background would replace it with one it chose; the first intended job reads untrusted issue text, so a prompt could steer an agent holding `cancel` over itself into running unbounded. Persisted as a WAL record (`task_mode_changed`: the run mode, the switch time, and the conditions and absolute deadline when background) — the WAL rather than the stop-time files of A-D13 because the run mode is part of the task's record: it is shown after the run ends and is the default for the next resume (A-D1), so it must survive a crash | operator (switch while running), this spec (semantics, gate, persistence) |

## A2 — background mode

### Opening

A background open is an `OpenInteractiveRequest` whose new run-mode field
(two of F10's spare bits: unset, foreground, background) names background,
or names none on a resume of a background task (A-D1); it then carries a
block of fields: the
conditions of A-D7 as durations in milliseconds and the turn-end enum. The
prompt (A-D3), in either run mode, follows on a stream (A-D17). The server:

1. validates the grant, spawn limits and resume target exactly as a
   foreground open does (F1 steps 1–4), plus the
   required fields (profile on a create A-D5, deadline A-D6, prompt A-D7) and, for the stream kind, the turn-end
   signal (A-D7);
2. if candidates exist, checks the named profile is advertised by one of
   them (`ProfileUnavailable` otherwise); if none exist, skips that check;
3. creates or resumes the task as Queued with mode `background` and its
   conditions, resolving the queueing period to an absolute time;
4. answers `ok` with the task id, and calls `OnChange` so `Tick` runs.

It never takes a slot or contacts a runner itself. The response tells the
client the task was queued; the CLI prints the id, as `-d` does.

### Placement

`Tick` (A-D12) walks Queued tasks in creation order as it does after pillar
0, skipping foreground ones. For a background task it asks `Candidates`,
takes the first Idle, non-displaced runner advertising the profile, reserves
the slot (`BindTask`), re-reads the task, and starts the session. `Tick`'s
contract is that its assign step is cheap (`AssignFunc` doc,
`scheduler.go:11-19`): the plan checks whether opening a runner stream can
block, and if it can, `Tick` reserves and marks Running under its lock and
hands the session start to a goroutine that releases both on failure.

Starting the session is F1's sequence from the ticket onward: ticket and
board registration, runner stream, `OpenExec` with the prompt, a detached
`SessionMux` sized from the task (F9's path), the `afterMuxStopped`
goroutine, and the condition watchers (A-D13). `Assign` stamps `StartedAt`
and the absolute deadline.

### Ending

The deadline watcher and the per-mux condition watcher call one function,
`endBackgroundRun(taskID, reason)`, which cancels through `TaskStore.Cancel`
with the reason (A-D11) and lets the existing `OnCancel` → `CancelTask` path
reach the runner. A human's cancel takes the same path with reason
`cancelled`. A queueing period expiring cancels a task that never reached a
runner; `Dispatcher.OnCancel` already skips the runner for an unassigned
task (`server/dispatch.go:216-218`).

A human may attach, view or type into a background session (G24). Typing
stamps `lastInput`, so under A-D9 a turn end then needs a `working` reported
after that input; the run is cut at the next turn end or the deadline,
unless the human switches it to foreground first (A-D19).

### Persistence (disk axis)

All new WAL fields are JSON keys whose zero value is today's behaviour
(the pattern `server/wal.go` already follows for every added field):

- `task_created` / `task_resumed`: mode, the A-D7 conditions, the prompt
  (already a field), the queueing deadline as absolute nanoseconds.
- `task_assigned`: the run's absolute deadline.
- `task_cancelled`, `task_finished`, `task_failed`: the end reason.
- `task_mode_changed` (new): a switch while running (A-D19).

Replay restores each into `TaskEntry`. Queued tasks already survive replay as
Queued (the post-replay sweep at `taskstore.go:1447-1454` fails only Running
ones); Held tasks keep their deadline. `task_cancelled` also carries who
cancelled (A-D11). The
deadline watcher's startup pass ends whatever expired while the server was
down — including a Held background task whose deadline passed during the
hold — before re-adoption could revive it.

### Wire

- `OpenInteractiveRequest`: a run-mode field (foreground, background, or
  unset = the task's current on a resume, A-D1); conditional block; the
  prompt follows on a stream (A-D17). Client→server only.
- `OpenInteractiveResponse`: a `queued` indication for a background open;
  `OpenInteractiveStatus` gains `deadline_required`, `profile_required`,
  `prompt_required`, `turn_end_unsupported`. `SubmitStatus` gains
  `mode_mismatch` (A-D1).
- A new task-control request switches a running task's run mode (A-D19),
  carrying the A-D7 conditions when switching to background; its status
  covers ok, not found, not permitted, queued (refused), deadline required
  and `turn_end_unsupported`. Client→server only.
- Server→runner: the prompt on a stream with the `OpenExec` (A-D17), and the
  runner's `prompt_unsupported` refusal (A-D3). **Runner-decoded**: the plan
  runs `scripts/wire-skew-check.sh` and states the restart order.
- `TaskInfo` and `TaskStatusEvent`: run mode, end reason, who cancelled,
  deadline, wait reason (A-D14), and the stored conditions for display.

### Not in A2

The per-run record and run identity (A1); retiring oneshot, `submit`, the
`task.<id>.log` path and the TUI log pane (A3); schedules (pillar S).

## A1 — PTY record

Line references in this section are to `main` at `89531bfc`.

### Why (A1)

The use the operator has for a record is a shell's: keeping what a shell
session showed, as `script(1)` or asciinema do (operator, 2026-11-14). Agent
sessions are recorded by the same mechanism, because nothing in it depends on
what runs in the PTY; no use for an agent's record is fixed (G42). A record
is therefore defined as **`session snapshot --raw` kept on disk for a whole
run** (operator, 2026-11-14): the bytes the PTY produced and when each
arrived. What is read out of them is the reader's choice.

Settled before this section (GD G11, G20, G21, G42, G43): recording is per
run and **off by default**, a server flag sets the default, a session opened
with recording on is recorded (G42); retention follows agentboard's topic
retention — forever or a period from the run's end, changeable, expiry
deletes the record only, prune deletes it with the task, a new capability
bit deletes records alone, every surface lists size and expiry (G20, G34,
G43); records travel on streams (G13) and reading one needs `exec_view`
under the task's scope (G34); raw bytes with timestamps are kept and every
other form is derived from them (operator, 2026-11-13); turning recording on
for a live session starts the record from the detach ring's contents, as
`agentboard.Board.Retain` writes what a topic already holds.

### Facts (A1)

- **F22 — every PTY byte the server sees is a frame, and passes one
  function.** The runner stream is read one exec/frame frame at a time — a
  1-byte type and a 4-byte length ahead of the payload (`readOneFrame`,
  `server/session_mux.go`) — and `recordFrame` (`:375`) is the single place
  each inbound frame reaches the screen model and the ring. Types: Stdout 1,
  Stderr 2, Control 3, Synth 4. Synth marks bytes the server invented
  (`encodeSynthFrame`, `:139`), which `snapshot --raw --without-synth`
  drops. The session's size is held as a frame too (`lastWinSizeBytes`,
  `:1278`), applied by `applyWinSizeFrame` (`:967`).
- **F23 — the server can rebuild the current screen at any moment.**
  `screenRepaint` (`:990`) builds it from the screen model, and every attach
  ends its replay with the mode preamble and that repaint (`attachObserver`,
  `:684`). It is nil for a session without a terminal (the stream kind).
- **F24 — the detach ring is 1 MiB of whole frames** (`ringSize`,
  `server/session_start.go:163`, `server/readopt.go:189`); `replayRing`
  (`:1114`) picks where a replay starts so it does not begin inside a
  finished full-screen episode.
- **F25 — fetching bytes already has a shape.** `GetTaskLog` answers with a
  stream id and the server then writes the log into that stream
  (`handleGetTaskLog`, `server/task_handler.go:2527-2530`).
- **F26 — wire room.** After A2 the open request has one spare bit
  (`reserved2 :u1`, `runner/protocol/message.bgn:2481`). `Capability` is a
  `u32` with 26 bits in use (`message.bgn:4467` onward).
- **F27 — prune and restore.** Prune removes the task and
  `<logDir>/<id>.log` (`TaskStore.PruneByIDs`, `server/taskstore.go:1590`);
  `RestoreFromWAL` (`server/restore.go:130`) brings the task back but not
  its log. A resume is a `task_resumed` WAL record (`taskstore.go:737`);
  nothing numbers resumes.
- **F28 — agentboard retention** is `Retention{TTL, Forever, SetBy, SetAt}`
  (`agentboard/store.go:13-18`), its expiry counted from the later of the
  last publish and the time it was set (`Retention.ExpiresAt`,
  `agentboard/retention.go:31`).
- Volume: F12 / G43 — claude streaming about 3.3 KB/s (12 MB an hour); a
  1 MiB ring compressed 13× with `gzip -9`, 18× with `zstd -19`.

### Decisions (A1)

| # | Decision | Decided by |
|---|---|---|
| A-D20 | **Run identity is a per-task run number**: 1 at create, one more at each resume, written as `run` on `task_created` and `task_resumed`. A WAL from before A1 is numbered at replay by counting (created = 1, each resume + 1). `TaskInfo` carries the current number. The CLI names a run `<task-id>#<n>`; a bare id means the latest. A run keeps its number across a hold and re-adoption. What a run's record needs to say about the run (start, end, end reason) is kept with the record (A-D24), not added to `TaskEntry`; the task keeps its latest run's end reason as A-D11 says | this spec (G21 left it here) |
| A-D21 | **What is recorded: the output of interactive sessions, never input, never the stream kind.** Every Stdout and Stderr frame `recordFrame` sees (F22), each size the session takes, and the Synth frames of A-D23. Input is not recorded: a shell echoes what is typed, and what it does not echo — a password at a prompt — is what must not be kept. The stream kind carries NDJSON, not a PTY (G11 is about PTY output), and the agent's own transcript is that kind's record. Nothing distinguishes a shell from an agent | operator (shell use, no distinction), this spec (no input, no stream kind) |
| A-D22 | **The switch.** Off by default; `--record` on the server sets the default (G42). An open — create or resume — may say on or off; one that says neither takes the server default, not the previous run's setting (A-D7's rule: nothing is reused on a resume). A live session can be switched on and off. **On** starts a new segment (A-D23); if the run has no record yet, the record begins with the frames `replayRing` would replay to an attach, stamped with the switch time, so it reaches back as far as the ring does (F24). **Off** closes the current segment; the record stays. Gate: switching on needs **`record_persist`** on the task, and so does an open that says on; an open that says nothing takes the server default ungated, since that is the operator's choice. Keeping is not a form of viewing: a record takes the server's disk, and under the server-wide cap (A-D25) every new one pushes the oldest out, so the power to keep is a power over other tasks' records (operator, 2026-11-14). An open that says on without the bit is refused `record_not_permitted`. Switching off needs `record_delete` (A-D26), since withholding a record is a lesser form of deleting it. Whether a task may do that to its **own** record is decided where every such question already is, in the grant: `record_delete` given with a scope override whose `exclude_self` is set (`ScopeOverride`, `message.bgn:4739-4745`) cannot reach the holder's own task, and A1 adds no self-refusal of its own (operator, 2026-11-14). That holds for an override whose base is `subtree`, `none` or explicit ids: a `global` base is every task, the holder included, and `exclude_self` does not narrow it (`authority.ActionSet` returns the whole set for global before reading `exclude_self`; found while building A1). An open that says off is not gated: off is the default, and what it withholds is the new task's record, not the opener's. Persisted as `record` on `task_created`/`task_resumed` and a new `task_record_changed`, so a deliberate restart's re-adoption keeps recording | GD (G42), operator (self-protection through the scope, no self-refusal; keeping needs its own bit), this spec (the other gates, ungated default and off at open, resume rule, persistence) |
| A-D23 | **Storage: segments, each playable on its own.** A run's record is a directory, `<data-dir>/records/<task-id>/<run>/`, of numbered segments. A segment is a sequence of entries — the arrival time on the server clock (Unix nanoseconds) and one frame as F22 describes it — declared as a `.bgn` format, since it is persisted bytes. A segment closes when its entries reach one eighth of the per-run cap (A-D25; 8 MiB by default), at switch-off, and at the run's end, and is **gzip-compressed when it closes** (`compress/gzip`, already used by the server; zstd's 18× over gzip's 13× is not worth a new dependency). The open segment stays uncompressed so it can be appended and read while live. **Every segment after a record's first begins with Synth frames: the mode preamble and repaint an attach ends with (F23)**, so a segment whose predecessors were dropped (A-D25) still plays from a correct screen; `--without-synth` drops them, as on `snapshot --raw`. A startup pass compresses every uncompressed segment whose run is not Held | operator (rotation), this spec (layout, gzip, the segment head) |
| A-D24 | **Each run's record has a metadata file** beside its segments (JSON): run number; when recording started and ended; the run's end reason; the time of the oldest kept entry when a segment was dropped (`truncated`); the entry and on-disk byte totals; the retention (A-D26) | this spec |
| A-D25 | **Size caps (settles O7): the most recent part is kept.** Per run, 64 MiB of entries by default (`--record-run-max`): past it the oldest segment is deleted, so at most eight segments of the run remain. Server-wide, 1 GiB on disk by default (`--record-total-max`): past it the oldest segment on the server is deleted, whichever task it belongs to — the same rule; the alternative, refusing new records, keeps old ones over new. A record that lost a segment is marked `truncated` with the time it now starts from. The total cap outranks retention: a record kept forever can still be cut by it, and the listing says so. For scale: an agent streaming for an hour writes about 12 MB of entries, so the per-run cap is for a burst — a shell printing a large file | operator (keep the most recent, rotate), this spec (values, server-wide eviction) |
| A-D26 | **Retention and deletion as G43 settles them.** The default is `--record-retention` (default forever); `record keep` changes a run's record; the period counts from the run's end (F28's shape, with the run's end in place of the last publish); expiry deletes the record, never the task. Prune deletes `records/<task-id>/`, and a restore does not bring it back (F27). A new capability bit, **`record_delete`**, deletes records alone, bounded by the task's scope (including `exclude_self`, A-D22); reading needs `exec_view` (G34). **`record keep` is gated by direction:** an expiry earlier than the current one is a delayed delete and needs `record_delete`; a later one or forever needs **`record_persist`**, the second new bit, for A-D22's reason — a longer retention keeps the record on the disk the server-wide cap shares, pushing other records out sooner — and as agentboard gates keeping a topic with `board_persist`, apart from reading and destroying. After both, 28 of the 32 capability bits are in use; with the host-log and schedule bits GD G34 still plans, two would remain, which is when the `u64` widening is due (bit scarcity does not merge gates, G34) | GD (G20, G34, G43), operator (self-protection through the scope; `record_persist`), this spec (bit names, default retention, keep by direction) |
| A-D27 | **Reading: the server sends entries, the client renders.** A read is answered with a stream id the server writes the run's entries into, decompressed, oldest first (F25's shape); a run still being recorded is read up to the moment of the request. The client renders either the payloads concatenated — what `snapshot --raw` prints, the default, `--without-synth` dropping Synth frames — or **asciicast v2** (`--format asciicast`): a header with the first size and the start time, an `"o"` event per output frame and an `"r"` event per size change, invalid UTF-8 replaced with U+FFFD as asciinema does, so `asciinema play` and its web player replay it at its own pace. No text rendering, player or follow mode in A1: each derives from the entries and can be added later, and following a live session is what attach does | operator (raw as `snapshot --raw`; asciicast if cheap), this spec (decompress on the server, no follow) |
| A-D28 | **Surfaces.** CLI: `--record`/`--no-record` on `session new` and its resume; `record ls [<task>]` lists each run's record — run, start, end, end reason, size on disk, expiry, truncated, recording now; `record get <task>[#n] [--format raw\|asciicast] [--without-synth] [-o FILE]`; `record rm <task>#<n>` or `--all-runs`; `record keep <task>[#n] --forever\|--for D`; `record on\|off <task>`. TUI and WebUI open forms choose among **server default, on and off**, starting at server default, which sends neither: a two-state control would send off on every open whose box was left clear and override a server run with `--record`, and the clients are never told the server's default. TUI: `d` lists the task's records with size and expiry, and the rest goes through the command line, which takes the CLI verbs. WebUI: the task sheet lists records with download (raw and asciicast), delete, and on/off for a live session. The wasm client shares the CLI's renderers. The plan walks `surface-parity-checklist` | this spec (G43: every surface lists size and expiry) |

### Wire (A1)

- `OpenInteractiveRequest`: the last spare bit (F26) becomes `ext_present`,
  which puts a flags byte on the wire: `record_set :u1`, `record :u1` and six
  reserved bits, so the next open option does not have to find room again.
- New task-control requests: record list, record get (answered with a
  stream id), record delete, record keep, record switch.
- `TaskInfo` and `TaskStatusEvent`: the run number and whether the session
  is being recorded now.
- Capabilities `record_delete` and `record_persist`; `OpenInteractiveStatus`
  gains `record_not_permitted`.
- The runner decodes none of it: no runner restart, no skew window. The plan
  still runs `scripts/wire-skew-check.sh`.

### Persistence (A1, disk axis)

- WAL: `run` and `record` on `task_created`/`task_resumed`; new
  `task_record_changed` (on or off, and when). Zero values are today's
  behaviour: not recorded, and the run counted at replay (A-D20).
- `records/`: new files a server from before A1 does not read. A downgrade
  leaves them on disk untouched.

### Not in A1

Text rendering, a player and a follow mode (A-D27); recording the stream
kind or input (A-D21); splitting the oneshot task log per run (A3 removes
it); a schedule writing its record setting on each firing (pillar S, G42).

## A3 — retiring oneshot

Settled (GD G7, G22, G23): the oneshot kind stops being created; old WAL
records still replay and display (`TaskKind_Oneshot == 0`); `submit` and its
in-repo callers move to `session new` (`scripts/e2e-oneshot-progress.sh` and
`scripts/sandbox/probe.sh` rely on print-mode argv and the task log; the
skills under `runner/agentskills/` document `submit`, `logs` and `watch`);
`task.<id>.log` and its producer, consumers and authorization go; the TUI's
permanent log pane goes.

Settled with the operator on 2026-11-14, before A3's plan:

- **A3 comes after pillar B, not right after A1** (operator, 2026-11-14;
  amends GD G14's order for this stage). A3 removes the only log a oneshot
  run leaves on the server. For an agent, B's transcript fetch is what
  replaces it, so B lands first and no run's answer becomes unreadable
  between the two.
- **`session new --oneshot` runs the profile's existing print-mode template
  in the PTY unchanged**, JSON output included (claude `--output-format
  stream-json`, codex `exec --json`) (operator, 2026-11-14). Nothing is
  converted on the way. A plain `-p` was considered and dropped: it prints
  nothing until the run ends. Converting on the runner was dropped too: the
  record would then hold the converter's output, not the agent's. Attaching to
  such a session and `session snapshot` show the JSON as it was emitted.
  "In the PTY" is amended by A-D33: the PTY became a choice of its own, and a
  one-shot's default is none.
- **`logs` goes, with the task log it reads** (operator, 2026-11-15;
  supersedes the 2026-11-14 bullet that had `logs` render transcripts and
  records on read). Nobody reads runs through `logs` today (operator). Once
  `task.<id>.log` is gone, everything `logs` could show already has its verb:
  an agent's conversation is `transcript get` (pillar B), what a PTY showed is
  `record get` (A1), and a live screen is `session snapshot` /
  `session attach --view`. A renderer over each agent's stored format would add
  a second layer that breaks when an agent changes its format, which B
  already carries for fetching. A text rendering, if wanted later, belongs on
  the transcript side (a `transcript get` option), not in a revived `logs`.
  `watch` is a different verb (task and runner status events) and stays.
  Who loses something: the skills that tell an agent to read a worker's result
  with `logs` (`runner/agentskills/`) are rewritten to the agentboard reply a
  worker already sends, or to `transcript get`.
- **`--oneshot` does not turn recording on.** With B first, an agent's run
  is readable from its transcript. A shell oneshot whose output matters is
  opened with `--record`, under A-D22's gate.

The author's calls (proposed to the operator on 2026-11-15, not objected to;
not confirmed either):

- **The TUI's freed space (G23)** goes to the task table, which is fixed at
  10 rows today.
- **`--oneshot` is accepted in both run modes.** Watching one answer arrive
  in the foreground has no reason to be refused.

### Facts (A3)

Read on the pillar B branch's tip (2026-11-15), traced to the code.

- **F29 — only a oneshot writes the task log.** The single producer is the
  runner's `handleAssign` (`runner/session.go`, the `topics.TaskLog` sink fed
  by `Process.Run`). The server registers a log tap for every task, but
  interactive and stream tasks never publish, so no `<id>.log` is created for
  them. `last_output_at` / `output_idle_ms` come from the `SessionMux`, and
  `harness-cli progress` is written by the agent; neither reads the log.
- **F30 — the runner's pubsub publish path exists only for the task log**
  (`TaskSender.Publish`, `TaskRegistry.publishWhenConnected`,
  `peer.Conn.Publish`; on the server the publish grant in `authorizeJoin` and
  `taskLogDelivery`).
- **F31 — `logFormat` is read only on the oneshot path** (`runner/process.go`,
  `handleAssign`, and the startup check of unrecognised formats). `agentlog`
  itself stays: the stream adapter and the TUI's stream driver use it.
- **F32 — `submit` is used in-repo mostly to get a running task with a
  worktree**: ten integration test files and `scripts/netem-lab` submit a
  long `bash` command and then test forwarding or file transfer against it;
  none reads the log. `scripts/e2e-oneshot-progress.sh` and
  `scripts/sandbox/probe.sh` do read it.
- **F33 — the queue and the hold know oneshot.** `Tick` places a Queued
  oneshot (`server/scheduler.go`); a Held oneshot is re-adopted as Running
  (`server/readopt.go`); replay fails only foreground session kinds left
  Queued.
- **F34 — wire.** `submit` and `get_task_log` are `TaskControlKind` ordinals
  0 and 4 (client↔server). `assign_task` is `RunnerRequestType` ordinal 0 and
  is decoded by the runner; a runner that stops decoding it logs and drops
  it, after the server has already marked the task Running. Retired ordinals
  stay reserved, as `trsf_state` is.
- **F35 — a oneshot has a 30-minute default timeout** (`Process.Run`); a
  session has none.

### Decisions (A3)

| # | Decision | Decided by |
|---|---|---|
| A-D29 | **`session new --oneshot` opens a session whose argv is the profile's oneshot template** (`oneshotArgv`, or `resumeOneshotArgv` with `--resume-conversation`), with the prompt required (`prompt_required` otherwise). It runs in a PTY only when asked since A-D33, which made the PTY its own choice with none as a one-shot's default. The session ends when the process exits; its exit code is the task's. The task's kind is interactive: it is a session like any other, attachable, viewable and recordable (A-D22, off by default). A resume reuses nothing (A-D7): `--oneshot` is stated again or the resume opens the interactive template. The open request carries it as one bit of A1's flags byte, and `OpenExecRunnerRequest` as one bit the runner decodes; a runner advertises support with a `RunnerHello` bit, and a `--oneshot` open is never placed on a runner without it (refused at open in foreground, left Queued in background, as a missing profile is), since an older runner would ignore the bit and start the interactive template | operator (the template in the PTY, both run modes), this spec (kind, wire, hello bit) |
| A-D30 | **The task log goes whole**: the runner's oneshot path and its publish path (F30); the server's log store, taps, publish grant and delivery filter; `GetTaskLog`; the `logs` verb; the TUI pane; prune's removal of `<id>.log`. Files already under `<data-dir>/logs/` are left on disk, unread; nothing deletes them | operator (`logs` goes), this spec (leave old files) |
| A-D31 | **`submit` goes on every surface.** Its callers move to `session new --oneshot` (F32: `--agent bash --oneshot --prompt "sleep 3600"` keeps a task running with a worktree). The TUI's `s` key and popup open a `--oneshot` session instead of submitting. The retired wire ordinals stay reserved (F34) | GD (G7), this spec (the `s` key, the bash replacement) |
| A-D32 | **Upgrade.** The server stops creating and placing oneshots. At replay a oneshot left Queued or Held fails with `oneshot_retired`: nothing would place it or read its output. Old records still replay and display. The server is restarted first, so a new runner never meets an old server's `assign_task`. `--agent-log-format` and the preset key `logFormat` are accepted and ignored for one release, because `restart.py` replays a runner's argv and a removed flag would stop the runner from starting | GD (G22), this spec |
| A-D33 | **The PTY is an axis of its own, orthogonal to the run's template** (2026-11-15). `session new --pty` / `--no-pty`, mutually exclusive; neither = the mode's default, which the server resolves: a PTY for an interactive open, none for a `--oneshot` one, so a one-shot's output is byte-exact by default, as before A3. `--pty` with `--stream` is refused (`pty_stream`): a stream session has no PTY; `--no-pty` with it changes nothing. Per combination: interactive with a PTY and a one-shot with one are A-D29 and before (only a one-shot with a PTY gets the pager env); a one-shot without one reads `/dev/null`; an interactive session without one has its stdin, stdout and stderr on pipes, stdin fed by its clients, and no agentboard wake: with no terminal its child is a program reading its input stream, and the marker would be input to it — measured 2026-11-15 on a dummy harness, a wake written as the marker and a LF reached a `bash` session, which on a pipe is non-interactive, read the marker as a command and exited 2 on its syntax error, ending the task `Failed` (an interactive bash in a PTY reports a syntax error and reads on; inferred from bash's interactive mode, not run here). This is A3's reason for giving a `--oneshot` child no wake, extended. A cancel of a session without a PTY TERMs its process group and KILLs it after 2 s, as the stream kind's (A-D16): there is no terminal to hang up. **Wire:** `OpenInteractiveExt.pty_set`/`pty` (presence and value, as `record_set`/`record`); `OpenExecRunnerRequest.no_pty`, the server's resolved answer, so an older server's zero means a PTY, and an older runner ignores the bit and runs a PTY — a working session, so no hello bit gates it; `TaskInfo` and `TaskStatusEvent` carry `no_pty`. **Persistence:** per run like `oneshot`, `RunSpec.NoPTY` into `TaskEntry.NoPTY` and the WAL key `no_pty` on `task_created`/`task_resumed`, so a queued run starts with it after a restart. **Resume:** a plain resume reuses nothing (A-D7) and takes the mode's default; an exact resume takes the recorded choice, and may state one, since the PTY is a terminal-shape setting like `-d` and the size, which `resume_exact` lets an open change. **The server stands in for the line discipline:** a child on pipes writes bare LF and reads LF, so toward everything that plays the session as a terminal the server makes a PTY's two translations — LF to CRLF on output fed to the screen model and sent to attached clients and observers (an attach does not staircase), CR to LF on client input (Enter ends a line). The ring and the record keep the bytes the child wrote; `session snapshot --raw` is a client's view and carries the added CRs, `record get` the child's bytes. Typed input is not echoed: nothing on a pipe echoes. Resize frames still size the screen model and reach the runner, where a pipe child ignores them. **Display:** `cli.KindLabel` marks only a choice that is not the mode's default — `interactive+pipe`, `interactive+oneshot+pty` — and `ls --json` carries `pty` on every row | operator (orthogonal axis), this spec (defaults, wire, exact resume; the line-discipline translations, the wake, the cancel and the labels) |

### As built (2026-11-15)

Where the code differs from §A3 above, or settles what it left open. Plan:
`docs/superpowers/plans/2026-11-15-a3-retire-oneshot.md`; the rulings are in
its ledger.

- **The `--oneshot` flag is persisted per run**, against the plan's "nothing
  persisted beyond today's fields". A background `--oneshot` is queued and
  placed later by `Tick`, which has to send the bit then — after a restart
  too. It travels as `RunSpec.Oneshot` (`server/runmode.go`) into
  `TaskEntry.Oneshot` (`server/taskstore.go`) and the WAL key `oneshot` on
  `task_created` / `task_resumed` (`server/wal.go`); `Tick` skips a runner
  without the hello bit for it (`server/scheduler.go`). Zero is an ordinary
  session, and a resume still takes the flag from its own request only (A-D7,
  A-D29), except an exact resume, which takes the recorded one (below).
- **A new status, `OpenInteractiveStatus.oneshot_stream`**
  (`runner/protocol/message.bgn`): an open carrying both `--oneshot` and
  `--stream` is refused, foreground and background alike
  (`server/task_handler.go`). Client-decoded only. The verb table refuses the
  pair before it is sent (`cli/verb/spawn.go`).
- **The retired wire types are kept**, where the plan removed them. The
  `submit`, `assign_task` and `get_task_log` ordinals keep their names, and
  `SubmitRequest` / `SubmitResponse`, `AssignTask` and the `GetTaskLog`
  request and response stay in `runner/protocol/message.bgn`: removing them
  would orphan the field docs `OpenInteractiveRequest` cites and leave an
  older client with no answer at all. What answers them
  (`server/task_handler.go` unless named):
  - `submit` → `internal_error` with "submit is retired: use session new
    --oneshot (with --background --deadline D --agent A to queue it while
    every runner is busy)".
  - `GetTaskLog` → an empty response ("no log") for every id, with no
    capability check, since the answer reveals nothing.
  - A client JOIN of a `task.<id>.log` topic is refused (`authorizeJoin`,
    `server/pubsub_authz.go`), so an older `logs -f` ends with an error
    instead of waiting on a topic nobody writes.
  - The runner logs an `assign_task` from an older server as an error and
    drops it (`runner/connect.go`); the task stays Running on that server.
    Restarting the server first (A-D32) is what prevents it.
- **The hello bit is `RunnerHello.oneshot_sessions`**
  (`runner/protocol/message.bgn`, set in `runner/connect.go`, read into
  `RunnerEntry.OneshotSessions` in `server/registry.go`).
- **`handleOpenExec` has a panic guard** (`runner/session.go`): a panic fails
  that task alone with `runner_panic: …`. The retired `handleAssign` had one
  and the session path never did; `--oneshot` now runs there. Deferred: a
  panic after the task's real `TaskFinished` can send a second one.
- **The preset key `logFormat` is removed** from `scripts/agent_presets.py`,
  where A-D32 had it accepted and ignored. A-D32's reason holds on the Go
  side, which still accepts a profile's `logFormat`
  (`runner/agent_profile.go`) and `--agent-log-format`
  (`cmd/agent-runner/main.go`) and ignores both, so a replayed argv starts;
  the presets, which are the source of truth, carry no field nothing reads.
- **I2: a foreground `--oneshot` does not queue.** With every candidate
  runner full it is refused `runner_busy`, as any foreground open is (A-D4
  holds); `submit` used to queue. Queueing one is `--background --deadline D
  --agent A`, and the retired `submit` answer, the CLI's retired-verb hint
  (`cmd/harness-cli/main.go`) and the agent skills say so. The recommended
  option was taken; the operator has not yet confirmed it.
- **An exact resume runs the last run's prompt and `--oneshot`, and refuses a
  request that carries either** (`resume_exact_mismatch` naming `prompt` or
  `--oneshot`, `exactMismatch` in `server/task_handler.go`). `resume_exact`
  permits a resume that changes only the runner, `--resume-conversation`,
  X11, `-d` and the size; a new prompt or the oneshot bit would run new work
  under the task's recorded caps. The recorded prompt (`TaskEntry.Prompt`)
  also meets A-D7's prompt requirement, so an exact background resume works.
  The verb table refuses `--exact` with `--prompt` or `--oneshot`
  (`cli/verb/spawn.go`), and the WebUI's `sessionReq` drops both on an exact
  resume. Read from the code, not run: with `--resume-conversation` the
  agent receives that prompt again, as a new turn of the continued
  conversation.
- **A `--oneshot` child gets `PAGER`, `GIT_PAGER` and `SYSTEMD_PAGER` set to
  `cat`** (`OneshotPagerEnv`, `runner/agentenv.go`), after the inherited
  environment so they win, because it runs in a PTY: `git log`, `systemctl
  status` and `journalctl` would start a pager and wait for a key, and nothing
  bounds a foreground run (F35). An interactive session keeps the user's
  pager. A command that reads stdin still blocks under a PTY; give it
  `< /dev/null`. Since A-D33 this is a `--oneshot --pty` run's alone: the
  default one-shot has no PTY and reads `/dev/null`.
- **A `--oneshot` child gets no agentboard wake** (`runner/session.go`): a
  wake types a marker and Enter into the terminal, which a print-mode agent
  or a shell command would read as input. The retired path had no stdin
  writer, so a wake was a no-op there.
- **The WebUI command line takes `session new`** (operator, 2026-11-15),
  which replaces `submit` there as it does on the other two. It was the
  command line's only spawn verb. The row in `cli/verb/table.go` declares the
  WebUI with `WebUIDispatch{Fn: "openSession", Local: true}`. `--x11` and
  `--x11-display` stay CLI and TUI only (`cli/verb/spawn.go`), because a
  browser has no local X server for the tunnel to end at. The page
  (`runSessionNew`, `webui/static/cmdline.js`) builds the request through
  `sessionReq`. When nothing is typed, the repo, host, agent, agent args and
  resume id come from the Compose dropdowns, and caps, scope, bound and limits
  from its panel. Compose's prompt, run-mode, record, PTY (A-D33), one-shot and stream
  fields are not inherited. The request opens through `openSession`
  (`webui/static/main.js`), the function Compose's button now opens with too,
  so a typed open and a button open cannot open one request differently.
  `-d` is new to this surface: `sessionReq` and the bridge's
  `startInteractive` carry a `detached` key, which opens without mounting the
  terminal and sends the 40x120 size.

Open:

- **A cancel that reaches the runner before an open registers leaves the task
  un-ended.** The runner answers it as a cancel for an unknown task
  (`handleCancelTask`, `runner/session.go`); the server drops that answer
  and the open's later report as from a non-owner (`acceptTaskReport`,
  `server/runner_handler.go`). Older than A3, and likelier now that
  `--oneshot` runs are short; seen in `TestIntegrationCancelKillsClaude`,
  which now cancels after the agent is running. Not fixed.
- **F35: a foreground `--oneshot` has no time bound.** The 30-minute default
  was `Process.Run`'s, on the retired path. A foreground one-shot session runs
  until its process exits or someone cancels it; a background one is bounded
  by its deadline.

## Amendment to A-D3: a typed initial prompt (2026-12-02)

**Reverses** A-D3's "not chosen: typing it into the PTY" for profiles that opt
in. **Decided by** the operator (2026-12-02), on the condition A-D3 named for
revisiting it: an agent with no argv form for a first turn appeared.

- **The agent.** kiro-cli 3.8.0 documents `chat [INPUT]` ("The first question
  to ask"), and its TUI drops INPUT: `kiro-cli chat --v3 --trust-workspace --
  '<prompt>'` under a 120×40 PTY drew its input box after ~3 s and left the
  session with no messages (`~/.kiro/sessions/<hash>/<id>/messages.jsonl`
  absent); `--v2` did the same. Its one-shot form (`chat --no-interactive --
  <prompt>`) takes the prompt in argv and is unaffected.
- **The readiness signal A-D3 asked for.** kiro sets `?2004h` (bracketed
  paste) in the first ~100 bytes it writes, and accepts input while it still
  shows "Initializing · type to queue a message": a prompt typed 0.3 s after
  start was queued and became the session's first turn, and its
  `UserPromptSubmit` and `Stop` hooks fired. Both read from a PTY driver that
  starts the agent, keeps stdin open and writes at fixed offsets (the
  `script(1)` runs that preceded it closed stdin and are not evidence).
- **The mechanism.** A profile's `interactivePrompt` (`--agent-interactive-prompt`
  for the default profile, the `interactivePrompt` key in `--agent-profiles`):
  `argv` (the zero value, every profile before this) or `typed`
  (`runner.InteractivePromptTyped`). A typed profile's interactive templates
  must hold no `{prompt}` (refused at runner startup); its one-shot templates
  still carry it. On an interactive open, fresh or resumed, with a prompt, the
  runner waits for the agent to turn bracketed paste on and types the prompt
  in `ptyWake`'s forms (`ptyType`: one paste and Enter, or on Windows the
  paste, a gap and a lone Enter). The wake is installed only after that write,
  so the two cannot interleave; a message that arrives first reaches the
  prompt's turn through the inbox hook. `prompt_unsupported` is still what an
  `argv` profile without `{prompt}` answers; a typed profile answers it for a
  prompt holding `ESC[201~` (it would end the paste early) and for
  `--no-pty` (no terminal to type into).
- **Not typed when not ready.** If bracketed paste is not on within 30 s
  (`typedPromptReadyTimeout`), nothing is typed and the runner logs an error:
  what the agent then shows is unknown, and an Enter could answer a dialog.
  Known residue: that outcome is in the runner log only, so a background run
  in that state idles to `turn_done_quiet` with its prompt unprocessed —
  A-D3's reason for refusing rather than dropping. Not measured: kiro on a
  Windows runner, and a client typing into the session while the prompt is
  written.

## Amendment to A-D27 / A-D28: `record get --format text` and `--tail` (2026-12-14)

**Adds** the text rendering A-D27 left out of A1 ("can be added later").
**Decided by** the operator (2026-12-14, issue d39f9814): a record could not
be pasted into a terminal or an agent's context without its escape
sequences. Still client-side: the server sends the same entries, and nothing
on the wire changed.

- **What text is.** The entries are played, in order, through a `vtgrid`
  screen (`cli/record_render.go`, `recordText`): a size entry resizes it;
  output before the first size entry lands on 80×24, as asciicast's header
  defaults. The result is what a terminal would hold at the run's end: the
  rows that scrolled off the top of the primary screen, then the last screen,
  each without trailing blanks, without the empty rows below the last
  written one. Synth frames are drawn unless `--without-synth`, as on raw.
- **Scrollback in `vtgrid`.** `vtgrid` kept none (the ring is the live
  path's scrollback). `Terminal.KeepScrollback` keeps, as strings, the rows a
  scroll pushes off the top of the primary screen while the scroll region
  starts at the top row, as xterm and VTE do; the alternate screen, a narrower
  region and delete-line keep nothing; ED 3 empties it. Off by default, so the
  snapshot and pane paths are unchanged. Not modelled: a resize that shrinks
  the screen drops the bottom rows instead of pushing the top ones into the
  scrollback (resize is approximate, as before).
- **`--tail N`** keeps the last N lines of the text. With raw and asciicast
  it is **refused** (the verb table and `cli.CheckRecordGetTail`): their last
  N lines or events start mid-way through the terminal's state, so they would
  not replay the run's end. The whole record is still fetched and cut on the
  client.
- **Surfaces.** CLI and the TUI command line take both flags; on the TUI,
  `--format text` needs no `-o` and prints in the results pane (it holds no
  escape sequence). The WebUI's records (classic dialog and `next/` screen)
  download `.txt` beside raw and `.cast`; it takes no tail, a download being
  the whole record. MCP's `record_get` gains `tail` from the declaration.

## Testing (A2)

- Unit, server: a background open with no candidate is Queued, not refused;
  with a full runner it is Queued and placed when a slot frees; a foreground
  open is never placed by `Tick` (F3); a missing deadline or prompt is
  refused on a create and on a background resume alike, a missing profile
  on a create only (a resume takes the task's); a background
  resume's conditions are the request's or the create-time defaults, never
  the previous run's; a resume naming no run mode takes the task's, and
  one naming the other mode switches it; `submit --resume` of a background
  task is refused.
- Unit, switch while running (A-D19): background → foreground disarms the
  deadline and watchers; foreground → background without a deadline is
  refused; a turn that ended before the switch does not end the run, a turn
  that ends after it does; a Queued task's switch is refused; the switch
  survives WAL replay.
- Unit, evaluator: A-D9's table — `waiting`/`blocked` never end a turn and
  start the clock; a turn end before any `working` since the run started
  does not fire; after input, it needs a `working` after the input; on a re-adopted
  mux, a restored idle fires when the carried facts show `working` in this
  run and does not when they show none or are missing.
- Unit, persistence: replay restores mode, conditions, deadlines and end
  reasons; a deadline that passed while the server was down ends the task in
  the startup pass with reason `deadline`; the progress snapshot and held
  capture round-trip A-D13's per-run facts.
- Dummy harness, deliberate restart: a background run whose turn ends while
  the server is stopped ends `turn_done_*` after re-adoption, not at its
  deadline.
- Dummy harness, real claude (`dummy-harness` skill): a background open with
  a short prompt ends `turn_done_lifecycle`; a prompt that triggers a
  permission prompt under manual mode ends `blocked_timeout`; a short
  deadline ends `deadline`; each surface shows mode, end reason and, for a
  queued task on a full runner, the wait reason.
- The F5 measurement of A-D16.
- Each conversational preset (F18) opened with a prompt, fresh and resumed,
  takes it as its first turn; the `bash` preset opened with a prompt ends
  `Failed` with `prompt_unsupported`.
- CLI: a detached or background open with no `--rows`/`--cols` sends
  40 rows × 120 columns; `--rows 0 --cols 0` sends no size and the PTY
  stays 0×0.
- Stream kind, dummy harness, real claude: whether lifecycle is reported
  under the adapter, and `waiting` during a pending approval (A-D9's
  measurement); a background stream open with a short prompt ends
  `turn_done_lifecycle`; `--turn-end quiet` on a stream open is refused
  `turn_end_unsupported`.

## Testing (A1)

- Unit, run numbers: create is 1 and each resume adds one; a WAL from before
  A1 replays to the same numbers; a hold and re-adoption keep the number.
- Unit, storage: entries round-trip through a segment; a segment closes at
  one eighth of the run cap and is gzip-compressed then; every segment after
  the first starts with Synth frames that, fed to a fresh screen model alone,
  give the screen the live model had at that point; the startup pass
  compresses an uncompressed segment of a run that is not Held.
- Unit, caps: past the run cap the oldest segment goes and the metadata says
  `truncated` from the right time; past the server-wide cap the oldest
  segment on the server goes, across tasks.
- Unit, switch: on for a live run with no record starts with `replayRing`'s
  frames; off then on gives a new segment; a resume that says nothing takes
  the server default, not the previous run's setting; switching on, and an
  open that says on, need `record_persist` (the open is refused
  `record_not_permitted` without it) while an open that says nothing or off
  needs nothing; switching off needs `record_delete`; input frames never
  reach a segment; a stream-kind session is never recorded.
- Unit, retention and deletion: expiry deletes the record and keeps the
  task; prune deletes the records and a restore does not bring them back;
  reading needs `exec_view`, deleting needs `record_delete`, both within the
  task's scope; a task holding `record_delete` under an override with
  `exclude_self` cannot switch off, delete or shorten its own record and can
  do all three to a task in that scope; extending a retention needs
  `record_persist` and `exec_view` alone is refused.
- Unit, client rendering: raw output is the payloads concatenated;
  `--without-synth` drops Synth frames; asciicast v2 has the header, an
  `"o"` per output frame, an `"r"` per size change, and U+FFFD for invalid
  UTF-8.
- Dummy harness: a `bash` session opened with `--record`, a few commands
  typed; `record get --without-synth` contains what
  `session snapshot --raw --without-synth` returns for the same session; the
  asciicast output is checked line by line as JSON (asciinema itself is not
  installed for the test); a deliberate restart in the middle leaves one
  record for the run; `record ls`, the TUI `d` popup and the WebUI task sheet
  show size and expiry.
