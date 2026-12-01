# agent-harness

Parallel coding-agent harness — task dispatcher with multi-agent
messaging.

A system for running multiple coding-agent CLIs in parallel against one or
more git repos. Start agent sessions from a CLI / TUI / WebUI, attach
interactively to running agents, and let agents talk to each other over
a per-task broker. The runner launches Claude Code unless told otherwise;
`scripts/agent_presets.py` carries presets for `claude`, `codex`, `agy`,
`opencode`, `pi` and a plain shell, and any other CLI can be mapped onto
the launch modes with the `--agent-*-argv` templates (see **Agent CLI
integration is argv-template based** below).

> **⚠️ Toy / dogfood scope.** This is a single-developer personal tool,
> published as-is. It is **not** production-hardened. In particular the
> custom transport stack (`objproto` ECDH + AES-GCM, the `trsf` stream
> multiplexer, PSK pre-auth, congestion control — maintained in the
> companion module
> [objtrsf](https://github.com/on-keyday/objtrsf)) is deliberately
> toy-scope: it exists to learn and to dogfood, not to be a vetted
> security boundary. The server is a **trusted hub** that handles file
> contents, PTY streams and records, agent transcripts and port-forward
> bytes in plaintext;
> features such as port forwarding dial arbitrary `host:port` from the
> runner with no sandboxing. Run it only on networks and hosts you
> control. No stability, security, or support guarantees.

The original design lives in
`docs/superpowers/specs/2026-04-25-parallel-agent-harness-design.md`;
follow-up specs covering TUI, multi-task scheduling, agent-to-agent
messaging, WASM transport, PSK auth, etc. are alongside it under
`docs/superpowers/specs/`.

## Architecture

```
┌──────────────────────┐
│ harness-cli   (CLI)  │─┐
│ harness-tui   (TUI)  │─┤       ┌──────────────────────┐         ┌────────────────────┐
│ harness-webui (WASM) │─┴──WS──▶│ harness-server       │◀── WS ──│ agent-runner       │ × N
└──────────────────────┘         │  Registry            │         │  worktree mgr      │
                                 │  TaskStore (WAL)     │         │  agent per task    │
                                 │  Scheduler           │         │   (× M), in a PTY  │
                                 │  pubsub  (status)    │         │   or behind the    │
                                 │  agentboard (agent ↔ │         │   stream adapter   │
                                 │              agent)  │         └────────────────────┘
                                 │  RecordStore (PTY)   │
                                 └──────────────────────┘
```

- **Server** (`cmd/harness-server`): hub. Listens on WebSocket (and
  optionally UDP via `--udp-listen`); accepts connections from clients
  (CLI / TUI / WebUI WASM) and runners. Places sessions on runners by
  repo affinity (a `--background` one waits in a queue for a free
  runner), persists task state via JSONL WAL, and keeps PTY records
  under `<data-dir>/records/` when recording is on. Hosts two
  distinct brokers: `pubsub` for runner/task-status
  fanout, and `agentboard` for agent-to-agent messaging keyed by
  `(runner_id, task_id)`. Buffers per-session scrollback for detached
  interactive tasks so `session attach` can replay context on
  reconnect.
- **Runner** (`cmd/agent-runner`): worker. Started with a list of repo
  roots (`--roots`) it is allowed to serve and a per-process concurrency
  cap (`--max-tasks`). For each assigned task, creates a `git worktree`
  under `<repo>/.harness-worktrees/<task-id>/`, runs the agent in it — in
  a PTY, or behind the stream adapter for `--stream` — streams its output
  through the server, reports the exit code. Injects `HARNESS_*` env
  vars into the agent subprocess so the agent can reach back via
  `harness-cli agent ...`.
- **Clients**:
  - `cmd/harness-cli` — request/control surface:
    - Task lifecycle: `ls`, `cancel`, `prune`, `prune-local`, `watch`.
      A task is created with `session new` — a one-shot run is
      `session new --oneshot` (Quick start 3).
    - Progress: `progress` (a task sets its own one-line status;
      `--clear --task <id>` empties another's, gated on `cancel`) and
      `await-progress` (fire on its next write); see Quick start 4b.
    - Interactive: `session {new,attach,ls,kill}` (semantics in Quick
      start 5).
    - File transfer: `file ls`, `file push`, `file pull`, `file delete`
      against a task's worktree (recursive variants via `-r`, force
      overwrite via `-f`; paths are confined to the worktree root).
    - Port forwarding: `forward <task-id> -L 3000` or
      `-L [bind:]lport:rhost:rport` (SSH `-L` style — the runner dials
      `rhost:rport`, bytes relayed over the same transport; a bare port
      is shorthand for `port:127.0.0.1:port`, and `-R` takes the same
      one; `-L` repeatable, foreground until Ctrl-C). A trailing `/udp`
      forwards datagrams instead of a stream — no suffix means `/tcp`, so
      every existing spelling is unchanged. A udp row's `conns` count is
      FLOWS, created by a datagram arriving rather than by an accept, and
      the row also reports the largest datagram that currently fits plus
      what was dropped for being oversized, congested, or queued.
      `forward ls` reports what each forward has carried — connections,
      bytes each way, last activity, and how many taps are reading it —
      and `forward tap <forward-id>` streams the bytes themselves, live.
      A tap needs the `forward_tap` capability, which `forward_local` does
      NOT imply: opening a forward and reading the cleartext crossing it
      are different powers. Nothing is recorded server-side, so a tap sees
      only what crosses after it opens.
      `forward <task-id> --ip 10.200.0.1/30 --ip-peer 10.200.0.2` is a
      layer-3 link instead: a tun device at each end (this host's and the
      runner's), every IP packet carried unchanged. Linux only at both ends,
      `CAP_NET_ADMIN` needed (a user + network namespace is enough), its own
      `forward_link` capability.
    - Commands in a worktree: `exec <task-id> -- <cmd> [args...]` runs one
      command in the task's worktree as its own process — separate stdout and
      stderr, and the command's exit code becomes yours. `exec ls` / `exec
      kill <exec-id>` list and stop the running ones; `exec ls` reports what
      each exec has carried per channel, and `exec tap <exec-id>` streams its
      stdin, stdout and stderr, live. See **Running a command in a task's
      worktree** below.
    - SSH front door: `ssh-gateway [--listen 127.0.0.1:2222]` serves ssh,
      so `ssh -p 2222 <32-hex-task-id>@127.0.0.1` attaches to that session
      from any ssh client — an `~/.ssh/config` alias, tmux, mosh, a script
      — with no harness binary on that host. See **SSH gateway** below.
    - Connections: `conns` snapshots the live connections (`-f` streams
      `conns.status` events, `--json` emits JSON lines). `conns --trsf`
      answers a different question about the same rows — what each
      connection's transport is doing (cwnd, srtt, in-flight, loss) and
      where its run loop's time goes (`BLOCK%`, `WAIT`) — with
      `--runner <cid>` asking a runner about its OWN transport and
      `--watch 200ms` re-reading to report the DELTA. Several of those
      counters mean nothing as a single sample, so all three surfaces
      carry the reading: see **Reading a connection's transport state**.
    - Overview: `overview` prints one summary in five sections — needs you,
      tasks (counts per state group), hosts (runners by hostname, slot count,
      operator clients), forwards, board (topics with message count, age and
      the newest message's first line, escaped) — each a count and at most 3
      rows; `--json` emits the structure. A section the caller may not read
      prints its error and the others still print. The TUI (`V`) and the
      WebUI (概要 tab) show the same sections.
    - Agent runtime (called from inside agent sessions):
      `agent {send | wait | inbox | read | thread | retained | retract
      | purge | dispatch | subscribe | unsubscribe | topics
      | subscriptions | contacts | archives}`. See `runner/agentskills/harness-cli/SKILL.md`
      for conventions.
    - Credentials: `credential {keygen,new,bind,rekey,ls,revoke}` and the
      global `--credential-file` — a principal for an external script that
      outlives any agent process (see **Credential tasks**).
    - Workspace config: `workspace {save,ls,show,rm}` and `workspace forward
      {add,rm}` read and write `.harness/config`, and the global `--config` /
      `--workspace` add a
      third resolution tier below flag and env for `server-cid` /
      `ws-path` / `repo`. See **Workspace config** below.
    - Capabilities: `session new` takes
      `--caps NAMES` to grant a spawned task a restricted capability set
      (`caps_child = caps_parent ∩ delegate_parent ∩ requested`,
      server-enforced), `--scope SPEC` to bound WHICH tasks those
      capabilities may target (omitted `--caps` = **none**: authority is
      granted, never inherited), and `--delegate-caps` / `--delegate-scope`
      for what the new task may in turn hand to ITS children (default:
      nothing); `caps` lists the grantable names and scope forms, and
      `caps set` re-grants all of it on a live task. See **Capabilities and
      scope** below.
  - `cmd/harness-tui`: Bubble Tea interactive frontend (sections below);
    runners, tasks, schedules and credentials tables.
  - `cmd/harness-webui-wasm`: in-browser WebUI compiled to WASM, served
    by `harness-server`; has a Credentials dialog beside Schedules.

Connections use the `objproto` secure transport (ECDH +
AES-128-GCM) from the companion module
[objtrsf](https://github.com/on-keyday/objtrsf) on top of one of two
underlays — **WebSocket** (default, `--listen host:port` on the server)
and **UDP** (`--udp-listen host:port`, which uses objtrsf's own
QUIC-like layering in `trsf`). Both can run simultaneously
(WS+UDP dualstack) on a single server. The WebSocket underlay can run
over TLS: start the server with `--tls-cert FILE --tls-key FILE` (PEM)
and address it as `wss:HOST:PORT-*`. The WebUI on the same listener is
then served over `https://`. Clients do not verify the certificate,
because the handshake below already authenticates both ends. TLS
here is for browsers, not security. The `trsf`
stream-multiplexing layer carries control / data frames on top of
either. The first message on every connection authenticates it and
carries the connecting party's identity (role + principal), so the server
knows whether a connection is a runner, an in-task agent, or an operator
surface before anything else is accepted. What each one proves is bound to
that connection's handshake transcript, so nothing a peer sees on one
connection can be replayed on another:

- **A runner** signs with its own Ed25519 key, which the server must have
  enrolled (see **Runner enrollment** below).
- **An in-task agent** proves the per-task ticket the runner handed it
  (`HARNESS_AUTH_TICKET`) without sending it.
- **A credential** (an external script, see **Credential tasks**) signs with
  the Ed25519 key of a credential task; the server holds only the public half.
- **A data-plane connection** (file transfer straight to a runner) proves the
  grant the server minted for that one request, the same way.
- **Operator surfaces** (CLI / TUI / WebUI) prove the operator secret,
  `harness-server --operator-psk` (env `HARNESS_OPERATOR_PSK` /
  `HARNESS_OPERATOR_PSK_FILE`), which is deliberately never injected into
  agents — without it an in-task agent could drop its capability ticket,
  reconnect as a plain client, and escalate to operator. The operator
  secret is **required**: with neither `--operator-psk` nor
  `--operator-psk-file` given, the server generates one into
  `<data-dir>/operator-psk` on first run and reads it back on every later
  start, and operator surfaces are handed that file's contents through the
  client-side `HARNESS_OPERATOR_PSK` / `HARNESS_OPERATOR_PSK_FILE`. Only
  `--dangerously-permit-no-operator-psk` runs without one — operator
  surfaces then prove nothing, and the server says so at startup.

The server signs its answer with `<data-dir>/server-key`, so a client
configured with its public half (`HARNESS_SERVER_PUBKEY`, runners
`--server-pubkey`) refuses an impostor. There is no fleet-wide shared
secret: the connect PSK (`--psk`, `HARNESS_PSK`) was removed with runner
enrollment. Server and runner can
run on different hosts — the `--server-cid` / `HARNESS_SERVER_CID` is a
ConnectionID (`ws:host:port-id`, `wss:host:port-id` or `udp:host:port-id`)
that the runner / clients dial; the transport prefix selects the underlay.
A `ws:` dial at a server started with `--tls-cert` does not connect, nor
does a `wss:` dial at one without it: nothing falls back between the two.

**`agent-runner --server-cid` additionally takes a comma-separated list**,
tried in order until one answers and re-tried from the top on every
reconnect — a LAN address first, a tailnet one after it, for a runner on a
machine that moves. Each candidate is resolved at dial time, not at startup,
so a name that only resolves on the home LAN is free to fail now and work
later without restarting the runner. The other surfaces take a single
address: `harness-cli`, the TUI and the WebUI are driven by an operator who
knows which network they are on, while a runner has to come back up with
nobody present. Agents are unaffected either way — the runner hands them the
one address it actually connected on, never the list.

## Quick start

Run each command in its own terminal. `make build` produces all five
binaries under `bin/`; the examples below assume that.

Steps 1 and 2 for one machine are `scripts/local-harness.py up`: it builds,
starts a loopback server and a runner as `--as local` slots, enrolls this
host's runner key, and keeps its data under `.harness-local/`. Then
`eval "$(scripts/local-harness.py env)"` points `harness-cli` at it, and
`scripts/local-harness.py down` stops both.

```bash
# 1. Start the server. --listen accepts host:port (use :8539 to bind all
# interfaces; defaults to 127.0.0.1:8539 / loopback). With no --operator-psk
# the operator secret is generated into <data-dir>/operator-psk; the CLI / TUI
# terminals below read it via HARNESS_OPERATOR_PSK_FILE. The WebUI is
# mounted on the same HTTP listener, so http://<server-host>:8539/ in a
# browser gives you the WASM frontend.
bin/harness-server --listen :8539 --data-dir ./harness-data
# Optional: add UDP underlay alongside WS (or use UDP only by leaving --listen
# empty — but UDP-only disables the WebUI).
# bin/harness-server --listen :8539 --udp-listen :8540 --data-dir ./harness-data
# Optional: serve wss:// and an https:// WebUI (then dial 'wss:HOSTNAME:8539-*').
# bin/harness-server --listen :8539 --tls-cert cert.pem --tls-key key.pem --data-dir ./harness-data

# 2. Enroll the runner host's key, then start a runner. The key is created on
# first use at <home>/.config/harness/runner-key; the enroll runs wherever the
# operator secret is (see Runner enrollment below).
bin/agent-runner --print-pubkey                  # on the runner host
bin/harness-cli --server-cid 'ws:HOSTNAME:8539-*' runner enroll <that key> --label HOSTNAME
# --roots is a comma-separated list of repo paths this runner is allowed to
# serve (matched verbatim against session new --repo). --max-tasks N lets one
# runner process handle N concurrent tasks.
bin/agent-runner --server-cid 'ws:HOSTNAME:8539-*' \
                 --roots /abs/path/to/repo,/abs/path/to/other-repo \
                 --max-tasks 4
# On a machine that moves between networks, give --server-cid the addresses
# in preference order. Each dial tries them from the top, so coming home puts
# the runner back on the first one by itself.
# bin/agent-runner --server-cid 'ws:LANHOST:8539-*,ws:TAILNETHOST:8539-*' \
#                  --roots /abs/path/to/repo
# Non-Claude agents can be wired with argv templates, for example:
#   --agent-bin codex
#   --agent-oneshot-argv 'exec --json {args} {prompt}'
#   --agent-resume-oneshot-argv 'exec --json resume --last {args} {prompt}'
#   --agent-resume-interactive-argv 'resume --last {args}'
# (The oneshot pair is what `session new --oneshot` runs, on pipes unless
#  --pty; its output is shown as emitted — codex's --json event stream
#  included, unconverted. --agent-log-format is accepted and ignored.)

# 3. Run a one-shot task. --repo is required (or set HARNESS_REPO_PATH); it must
# match a runner's --roots entry verbatim (no client-side normalisation).
# Operator surfaces prove the operator secret: export it where the CLI runs.
# A runner never needs it: agent-runner drops it before spawning an agent, and
# scripts/runner.sh never hands it to the runner in the first place.
export HARNESS_OPERATOR_PSK_FILE=./harness-data/operator-psk
bin/harness-cli --server-cid 'ws:HOSTNAME:8539-*' \
                session new -d --oneshot --repo /abs/path/to/repo --prompt "test task"
# → prints task ID. A one-shot is an ordinary session running the profile's
# print-mode argv (claude `-p … --output-format stream-json`, codex
# `exec --json`, bash `-c`); it ends when the agent answers, and the agent's exit
# code is the task's. It has no PTY unless --pty: stdin is /dev/null and the
# output is the bytes the agent wrote. With --pty it runs in a terminal, with
# PAGER / GIT_PAGER / SYSTEMD_PAGER set to cat, and `ls` reads
# interactive+oneshot+pty. --prompt is required, --stream is refused with it, and a
# runner offering several agents needs --agent NAME. It does not queue: with
# every runner busy it is refused runner_busy — open it --background with a
# --deadline (5c) to wait for a free runner instead.

# 4. Inspect / control
bin/harness-cli ls                      # every task that has not ended, however old,
                                        # plus the 100 newest finished ones and the
                                        # creators of whatever is listed; the last
                                        # line counts the finished ones left out
bin/harness-cli ls --finished all       # every finished task too (or a number)
bin/harness-cli ls --tree               # order tasks under whoever spawned them
bin/harness-cli ls --order state        # created|activity|live|state|repo; live/state/repo
                                        # print an `== label (n) ==` line per group, and
                                        # with --json each row carries its "group"
bin/harness-cli session snapshot <task-id>  # its screen while it runs (a one-shot's raw output)
bin/harness-cli transcript ls <task-id>     # afterwards: the agent's own transcript (5e)
bin/harness-cli watch                   # stream task / runner status events
bin/harness-cli cancel <task-id>
bin/harness-cli prune --before 168h     # forget terminal tasks older than 7d
bin/harness-cli prune-local --before 168h   # remove old local worktrees
# There is no task log: `submit` and `logs` are retired, and each prints a
# one-line pointer to its replacement. A run is read with `session snapshot` /
# `session attach --view` while it lives, `transcript get` (5e) afterwards, or
# `record get` (5d) if it was opened with --record. Files under
# <data-dir>/logs/ from before are left on disk, unread.

# 4b. Progress: a task states which task it is on and at which stage, in one
# line (≤256 bytes, no control characters). Only from inside a task — the server
# writes the caller's own row, so an operator connection gets no_principal. The
# line is held in memory, not in the WAL: a deliberate server stop (held or
# full) writes every task's line to <data-dir>/progress.json, which the next
# server applies after the WAL replay and deletes. So it survives a resume, the
# task's end and a deliberate restart; a crash loses it. `ls` shows it as
# progress="…" (12m ago); `ls --json` carries progress / progress_at /
# progress_age_ms, plus title (the live window title) and live_terminal. The TUI
# "About" column shows the progress line, else the window title marked
# "(title)", else the prompt; the WebUI task row shows it too.
bin/harness-cli progress fixing the parser / writing tests
bin/harness-cli progress --clear
# Emptying ANOTHER task's line (a stale one its task will not replace) needs
# cancel with that task in cancel's scope — the operator holds every bit, and a
# supervisor holding cancel over its workers can clear theirs. Out of scope
# answers not_found, no cancel is a permission denial. It acts like the task's
# own --clear: a fresh progress_at, a task_progress event, and armed
# await-progress watchers fire. Setting text stays the task's own. TUI: `X` on
# the selected task; WebUI: 「🧹 進捗を消す」 on the task sheet (shown while the
# task has a line).
bin/harness-cli progress --clear --task <task-id>
# Hear the task's next write (set or clear). Works on any task kind; same
# long-poll / --topic / --notify shape as `session await-idle`
# (5 below) and the same watcher registry, so either verb's ls / kill sees both.
# --since takes a progress_at from `ls --json` and fires at once if the task has
# written since. Exit: 0 fired or armed, 3 task_ended, 4 cancelled. TUI: `w`
# (or `W` to fire as an operator notification) and pick "progress"; WebUI: the
# 🔔 通知… menu.
bin/harness-cli await-progress [--since <progress_at>] [--notify | --topic T] <task-id>
bin/harness-cli await-progress ls [--task <task-id>] [--json]
bin/harness-cli await-progress kill <watcher-id>

# 5. Open a detachable session: a PTY claude spliced to your terminal that
# SURVIVES client disconnect (Detached) — reattach from any client via
# `session attach <id>`. `-d` opens it without attaching anyone: the server
# creates no stream toward you, so it needs no exec_control — opening WITHOUT
# -d hands you the control seat and needs exec_control, new session or resumed.
bin/harness-cli session new --repo /abs/path/to/repo
# --rows/--cols size the session's PTY at open. They apply with -d, where they
# travel in the open request, and default to 40x120 there: otherwise a detached
# session would have NO size until someone attaches (only a CONTROL attach
# carries size authority), and some full-screen TUIs draw nothing at 0x0.
# --rows 0 --cols 0 sends no size and leaves it 0x0.
bin/harness-cli session new -d --repo /abs/path/to/repo --rows 40 --cols 150
# --no-pty runs the child on pipes instead of a PTY (`ls`: interactive+pipe):
# its stdin is what clients type or `session send`, nothing echoes it, and stdout
# and stderr arrive apart. The server stands in for the terminal's two
# translations toward everything that plays the session as one — LF becomes CRLF
# on the way to the screen model and attached clients, Enter's CR becomes LF on
# the way in — while `record get` keeps the bytes the child wrote. A cancel
# TERMs its process group and KILLs it 2 s later. An exact resume keeps the last
# run's choice unless it states one; a plain resume takes the mode's default.
# TUI: the flags on the command line and the N form's pty field
# (default|on|off); WebUI: the 新規作成 form's PTY select and the command line.
bin/harness-cli session new -d --no-pty --agent bash --repo /abs/path/to/repo
bin/harness-cli session resize --size 40x150 <task-id>   # size a live session
                                                 # without taking it over
                                                 # (needs exec_resize; only
                                                 #  while no control attach)
bin/harness-cli session ls                       # interactive sessions
bin/harness-cli session attach <task-id>
bin/harness-cli session kill   <task-id>
# Hear when a session goes quiet. The default long-polls; --topic / --notify
# arm a server-side watcher and return its watcher_id at once. An armed watcher
# can be listed and taken back: an agent sees the ones it armed, the operator
# all of them. A killed one delivers nothing, and a caller still blocked on it
# gets "cancelled" (exit 4). TUI: `I` (lists await-idle and await-progress
# watchers, each with its condition); WebUI: the Connections tab.
# --signal picks what "quiet" means: quiet (PTY output, the default),
# lifecycle (the agent hooks' state leaves working), program (the program's
# OSC 7501 state does), any (first of the three). Every fire reports fired_by
# and the lifecycle / program state it saw, so a finished turn and a permission
# prompt are told apart without a snapshot.
bin/harness-cli session await-idle <task-id> [--topic T | --notify] [--signal quiet|lifecycle|program|any]
bin/harness-cli session await-idle ls [--task <task-id>] [--json]
bin/harness-cli session await-idle kill <watcher-id>

# 5b. Event-stream sessions (TaskKind stream): same lifecycle as a PTY session,
# but the data plane is structured agent events (NDJSON from the profile's
# stream adapter, --agent-stream-adapter) instead of terminal bytes. The
# harness holds the stream (the server's ring), and the whole
# conversation is in claude's own session transcript on the runner host. The
# agent's stderr is interleaved into both chats. The attach response carries the
# task's kind, so a PTY verb pointed at a stream task refuses and names the
# right one (and vice versa); `session resize` / `session exec` refuse (no
# PTY, no shell), `session send` stays the raw low-level escape hatch for both
# kinds. `session stream requests` / `snapshot` are specified in the
# event-stream design spec and not built yet; until they are,
# `session snapshot --raw` reads this kind's stream verbatim, which is where a
# pending approval's tool input can be read whole (`session stream attach`
# renders a request as a one-liner and truncates a tool's arguments at 200 bytes).
# Only a profile that NAMES an adapter serves this kind; the rest refuse the
# task rather than handing it a PTY. `scripts/runner.sh up --agents claude`
# (also sandbox-claude) supplies bin/harness-stream-adapter, which `make build`
# writes; a runner configured by hand passes --agent-stream-adapter itself.
# The adapter speaks claude's protocol specifically, so pointing that flag at
# another agent's binary is not how that agent gains the kind.
# Resuming one with --resume-conversation replays the conversation the agent
# resumed first, read from claude's own session transcript on the runner host.
# That covers a conversation begun as a PTY session too. The replay is bounded
# (the most recent part), each replayed line is marked `↺`, it sits between
# `── previous conversation … ──` and `── resumed ──`. If no transcript can be
# found, one warning says so and the resume carries on.
bin/harness-cli session new --stream --repo /abs/path/to/repo   # open + follow
bin/harness-cli session new --stream -d --repo /abs/path/to/repo # open detached
# 5c. Background run mode (either kind; --stream composes). The open is QUEUED
# rather than refused when no runner is free, starts the agent with --prompt
# (≤16384 bytes; also accepted in foreground), and ends itself — by cancel, so
# the status usually reads Succeeded and `ls` carries the reason:
# run=bg end=deadline | turn_done_lifecycle | turn_done_program | turn_done_quiet
# | blocked_timeout | queue_timeout | agent_error | process_exit. While queued
# the row reads wait=all_busy or wait=no_candidate; while running,
# deadline=<left> until=<clock time>. --deadline is required (no default), so is
# --agent on a new task; --turn-end any|lifecycle|program|quiet|off (default
# any; a stream session takes off|lifecycle|any), --blocked (default 5m: how long
# the agent may wait on a human), --quiet (5m), --queue-timeout (none). A
# detached or background open with no --rows/--cols gets 40x120; --rows 0
# --cols 0 sends none. A resume reuses only the agent and the run mode: a
# background task resumes in background unless --foreground, and needs --prompt
# and --deadline again. The harness does not answer an agent's folder-trust
# dialog: in a directory the agent has never trusted, attach and answer it once.
# Until then claude and codex end turn_done_quiet after --quiet (5m) with the
# prompt unprocessed, on every resume.
bin/harness-cli session new --background --repo /abs/path/to/repo --agent claude \
    --deadline 1h --prompt "triage the new issues"
# Switch a RUNNING session (needs cancel over it; a task may not switch its
# own run mode, in either direction). Foreground drops the deadline and conditions; background starts
# a deadline from now. TUI: `E` on the task row or a grid pane, `N` opens a
# background form; WebUI: the 新規作成 form's background tab, ⇄ on the task sheet.
bin/harness-cli session mode <task-id> foreground
bin/harness-cli session mode --deadline 30m <task-id> background
bin/harness-cli session stream attach <task-id>  # follow events (read-only,
                                                 #  Ctrl+C detaches)
# Driving one. Each verb writes ONE line of the adapter protocol and appends the
# newline that frames it; `session send` stays the raw route and appends nothing.
bin/harness-cli session stream turn <task-id> what changed in this repo?
bin/harness-cli session stream approve <task-id> <request-id> --allow
bin/harness-cli session stream approve <task-id> <request-id> --deny \
    --message "use the Makefile instead"      # the reason reaches the AGENT
bin/harness-cli session stream interrupt <task-id>   # abandon the running TURN
bin/harness-cli session stream finish    <task-id>   # close its stdin: the turn
                                                 #  completes and the agent
                                                 #  exits 0 (not a kill)
# A question the agent asks (claude's AskUserQuestion) is a request too, and is
# answered rather than approved. KEY is the question's text or its header. VALUE
# is an option label, or your own words. Repeat a KEY for a multi-select
# question. --reply sends a freeform answer to none in particular.
bin/harness-cli session stream answer <task-id> <request-id> \
    --answer Format=Summary --answer Sections=Intro --answer Sections=Outro
# In the TUI chat a question shows its options: tab moves between questions,
# digits pick, o types your own answer, r a freeform reply, enter sends (only
# once every question is answered), d declines. The WebUI chat shows radios or
# checkboxes per question, with a free-text box for each.
# In the TUI, `r` on a live stream task opens a chat screen that does all of the
# above with keys: enter sends, a/d answer a pending approval (with the tool's
# input shown whole), esc (or ctrl+x) interrupts, ctrl+d finishes, ctrl+] leaves
# — the same key that leaves a PTY attach and the grid's input mode. The grid
# (`g`) tiles a stream session as its transcript, marked ‹stream› (⚑ while a
# request waits); `i` on it takes these same keys in place, ctrl+] leaves input
# mode, and ⏎ opens the chat. Whether an
# approval is ever RAISED depends on the agent's own permission mode — a
# ~/.claude/settings.json with defaultMode "auto" pre-approves ordinary tools, so
# pass `--agent-arg --permission-mode --agent-arg default` to a session you want
# the gate armed on.
# Running vs Detached tracks ONLY the control attach (the sole writer). A
# read-only viewer or an input-forwarding cowriter — the WebUI preview, a TUI
# grid pane — takes no writer slot, so a session several people are watching
# still reads Detached. `ls` therefore shows `cowrite=N viewer=N` on every row
# that has a session, zeros included (`viewers` / `cowriters` in `ls --json`
# and `session ls`); the TUI `d` popup spells it out as
# `attached: no control, 1 cowrite, 2 viewer`. Detached ≠ abandoned.

# 5d. PTY records: `session snapshot --raw` kept on the server for a whole run
# (interactive sessions; never input, never the stream kind). Off by default:
# the server's --record makes it the default, an open says --record or
# --no-record (a resume takes the default again, not the last run's), and
# `record on|off` switches a live session. A record is per RUN — create is run
# 1, each resume the next — named <task-id>#<n> (bare = the latest). It keeps
# the most recent part: past --record-run-max (64 MiB of output) the oldest
# eighth is dropped and `record ls` says truncated-from; past --record-total-max
# (1 GiB on disk) the oldest segment on the server goes, whichever task's, even
# from a record kept forever. Kept forever by default (--record-retention), or
# for a period counted from the run's end; a prune deletes the task's records.
# Gates: reading is exec_view; switching on, an open that says --record and a
# longer `record keep` are record_persist (keeping takes disk and pushes older
# records out); switching off, `record rm` and a shorter keep are record_delete.
# A grant whose record_delete override has exclude_self keeps a task off its
# own record — for a subtree, none or id-list base; a global base is every task,
# the holder included. A deliberate server restart that re-adopts the session
# continues the same record.
bin/harness-cli session new -d --repo /abs/path/to/repo --agent bash --record
bin/harness-cli record ls [<task-id>]            # run, start/end, size, expiry
bin/harness-cli record get <task-id>#1 > run1.raw  # what snapshot --raw prints
bin/harness-cli record get --format asciicast -o run1.cast <task-id>#1
asciinema play run1.cast                        # asciicast v2, at its own pace
bin/harness-cli record keep --for 168h <task-id>#1   # or --forever
bin/harness-cli record rm <task-id>#1            # or <task-id> --all-runs
bin/harness-cli record on|off <task-id>
# TUI: the N form's record field (default|on|off), the records in `d` (`t`
# there changes a record's retention: forever or a duration), the verbs on the
# command line (`record get` there needs -o). WebUI: the 新規作成 form's
# "PTY 記録" select (under 録画など); the task sheet lists, downloads (raw / .cast), changes the retention
# (⏲ 期限), deletes and switches.

# 5e. Agent transcripts: the conversation as the agent itself stored it — tool
# results, subagents, every past run — fetched from the task's runner on demand.
# Nothing is kept on the server, so a task whose runner is offline answers
# runner_offline. `ls` lists the sessions any agent recorded for the task's
# working directory. claude, codex and pi store JSONL files; opencode is read
# through its own CLI (`session list` / `session export`, so its size is unknown until
# read); agy's SQLite index through the `sqlite3` CLI, which must be on the
# runner host's PATH (Windows does not ship it). A runner profile names its
# store with --agent-transcript-store (preset key transcriptStore); a store that
# cannot be read is named on a `note:` line rather than listed as empty. These
# are the agents' private on-disk formats: when an agent changes one, the runner
# needs a matching update. Gate: transcript_read. exec_view is not enough, since
# a transcript holds what never reached a screen. A row marked `shared` was
# recorded in the repo itself (a --no-worktree task, where other tasks' and
# the operator's sessions also land) and needs exec_run on the task as well.
bin/harness-cli transcript ls <task-id>              # agent, session, created/updated, size
bin/harness-cli transcript ls <task-id> <session>    # the files that session is made of
bin/harness-cli transcript get <task-id> <session> <file> > s.jsonl   # one file, as stored
bin/harness-cli transcript get -o s.tar <task-id> <session>          # the whole session, as a tar
# -o is created only once the first byte arrives, so a refused fetch leaves no
# file behind. TUI: `s` in a task's `d` popup lists the sessions under the PTY
# records (`d` alone does not ask the runner); the verbs on the command line
# (`transcript get` there needs -o). WebUI: 「✎ 会話記録を表示」
# on the task sheet lists them, opens a session's files, and downloads one file
# or the session as a .tar.

# 6. File transfer against a running task's worktree (paths are confined
# to the worktree root; `..` escapes are rejected).
bin/harness-cli file ls     <task-id> [subdir]
bin/harness-cli file push   <task-id> ./local.txt rel/path.txt
bin/harness-cli file pull   <task-id> rel/path.txt ./local.txt
bin/harness-cli file delete <task-id> rel/path.txt
# Recursive directory transfer (tar over the wire) and force overwrite:
bin/harness-cli file push -r -f <task-id> ./local-dir/ rel/dir
bin/harness-cli file pull -r -f <task-id> rel/dir ./local-dir/

# 6b. Read a task's git state without touching its shell — the way to review
# what an agent changed while it is still running. Read-only (no commit / add /
# checkout); requires the file_read capability. Revisions are counted the way
# git counts them: none = the unstaged change, one = that revision against the
# working tree, two = commit against commit.
bin/harness-cli git log    <task-id> [--max N] [-- <path>]
bin/harness-cli git diff   <task-id> [--staged] [<base>] [<target>] [-- <path>]
bin/harness-cli git show   <task-id> [<rev>] [-- <path>]
bin/harness-cli git status <task-id> [-- <path>]
bin/harness-cli git subrepos <task-id>
bin/harness-cli git file   <task-id> [--staged | --rev REV] <path>
# An agent that has committed shows nothing under a plain `diff` — that is git,
# not a gap. Read `log`, then name a baseline: `git diff <task-id> <sha>` shows
# everything since it, committed or not. Untracked files appear in no diff;
# `status` is where a brand-new file shows up, as a `??` entry.
#
# While the task lives the query runs in its worktree. After it ends the
# worktree is gone and the query runs against the retained harness/<task-id>
# branch: committed work only, and `status` is empty because no working tree is
# left to be dirty. The runner that ran the task must still be online.
#
# A repository INSIDE the repository is invisible to all of the above: a plain
# nested repo (its own .git, not a submodule) collapses to one `?? nested/`
# status entry and appears in no diff, because it is untracked. `subrepos`
# lists them and `--subrepo <dir>` runs any of the four inside one — its own
# history, its own baseline. `--subrepo` chooses WHICH repository; `-- <path>`
# still only filters within it. Submodules are listed too, so the same route
# browses a submodule's history; `--submodule` on diff/show instead inlines a
# submodule's changes into one combined diff (off by default: that output is
# not an applyable patch).
#
# `file` shows one file WHOLE rather than the lines that changed, from the
# side you name (working tree by default). The same view is on `G` in the
# TUI (keys in its `?` help) and the Git tab in the WebUI.

# 7. Port-forward a runner-side port to your machine (SSH -L style). The runner
# dials remote-host:remote-port; bytes relay over the harness transport. Handy
# for reaching a dev server the agent started inside its worktree. Foreground;
# Ctrl-C tears down. bind defaults to 127.0.0.1; -L is repeatable.
bin/harness-cli forward <task-id> -L 3000:127.0.0.1:3000
# A bare port is the same thing: it expands to port:127.0.0.1:port, so both
# ends are that port and the runner dials its own loopback. -R takes it too.
bin/harness-cli forward <task-id> -L 3000
# A trailing /udp carries datagrams instead. There is no fragmentation
# anywhere in the path, so a payload larger than one datagram is DROPPED and
# counted -- `forward ls` prints the size that currently fits beside the drop
# counts, which is what explains a protocol that will not come up.
bin/harness-cli forward <task-id> -L 5353:127.0.0.1:5353/udp
# An IP link: a tun device on this host (10.200.0.1/30) and one on the runner
# (10.200.0.2), MTU 1100, and `ping 10.200.0.2` answers through the harness.
# Point-to-point only — nothing behind either end is routed. Linux at both ends,
# CAP_NET_ADMIN (a user + network namespace is enough), the forward_link
# capability. Alone in its invocation; exits non-zero when the link is closed
# from the other side. The TUI's `L` opens the same thing.
bin/harness-cli forward <task-id> --ip 10.200.0.1/30 --ip-peer 10.200.0.2

# 7b. See what a forward is doing. `forward ls` reports traffic per row;
# `forward tap` shows the bytes, live, as a hexdump (--text for HTTP, --raw
# to pipe into a decoder, --json for one object per record). Needs the
# forward_tap capability; an operator holds it, an agent does not unless
# granted. Only plaintext protocols are legible — a forward carrying TLS
# yields TLS records.
bin/harness-cli forward ls
bin/harness-cli forward tap <forward-id> --text --dir to-target

# 8. Notifications. Push a status ping — from inside a task or by hand — that
# shows in the TUI / WebUI notification feed and `notify-watch`. Fire-and-
# forget; --level is info|warn|error, --title is optional. Keep it short: the
# text may be up to 4000 characters and the title 256 (Unicode code points),
# and past either the notify is refused with the count and exits 1 — nothing
# is cut and nothing is delivered. Long detail belongs on the board. The server derives
# the sender (task id / runner / hostname / repo) from the connection's
# authenticated identity — HARNESS_* is not read — and a connection with no task
# identity (the operator's) is `external`.
bin/harness-cli notify --level warn "need a decision on approach X"
bin/harness-cli notify-watch          # stream notifications (ring backlog + live)

# External delivery: give the SERVER a notify-hook command line. The server
# runs it per notification (stdin: JSON event; env: HARNESS_NOTIFY_*); it
# relays the event onward (phone, chat, …) — no live client needed. The command
# is whitespace-split into executable + args. Resolution order: --notify-hook
# flag → HARNESS_NOTIFY_HOOK env → first non-# line of <data-dir>/notify-hook.
# Flag/env are forgotten on a restart from a clean shell — write the file once
# instead and every future restart keeps the hook:
#   echo '/abs/examples/notify-hooks/discord.py --url-file /secret/discord-url' \
#     > harness-data/notify-hook
# examples/notify-hooks/discord.py is a ready Discord-webhook hook (URL from
# --url / --url-file args or DISCORD_WEBHOOK_URL / _FILE env).
```

### Running a command in a task's worktree

`exec` runs one command in a task's worktree as **its own process**. It is not
the session's shell: nothing is typed into the agent's terminal, nothing appears
in anyone's scrollback, and the two output streams stay apart.

```bash
bin/harness-cli exec <task-id> -- git status          # words after -- are the argv
bin/harness-cli exec --shell <task-id> -- 'ls | wc -l'   # one line for the RUNNER's shell
bin/harness-cli exec <task-id> -- make test           # exits with make's status
bin/harness-cli exec <task-id> -- sh -c 'echo out; echo err 1>&2' 2>/dev/null
bin/harness-cli exec -t <task-id> -- bash -l          # under a terminal, like ssh -t
bin/harness-cli exec ls [-task <task-id>] [--json]    # what is running right now
bin/harness-cli exec kill <exec-id>                   # stop one
bin/harness-cli exec tap <exec-id> [--chan stdin|stdout|stderr] [--text|--raw|--json]   # watch what crosses it
```

`exec ls` prints a second line per exec — `io=pipe|pty stdin=… stdout=…
stderr=… last=… taps=N`, zeros included — so whether bytes are moving at all
needs no tap. A
tap reads the exec's payload at the server, from any client — including an exec
the ssh gateway started for a remote editor. It needs the `exec_tap` capability
(a task's `exec_run` does not imply it), shows only what crosses after it opens,
and is visible to everyone as `taps=N` on `exec ls`. It ends by itself when the
exec does, with a last line saying how.

What it gives you that `session exec` does not:

- **Separate stdout and stderr.** `session exec` types a line into the session's
  foreground shell, so its output comes back merged on the one PTY stream. Here
  the two are distinct all the way to your terminal, which is what makes
  `2>/dev/null` and `> out.txt` mean what they usually mean.
- **The command's own exit code.** `exec` exits with it, so `&&` and `if` work.
  A command that never started (missing binary, no worktree, killed) exits
  **125** with the reason on stderr — 125 rather than 127, which is a shell's
  convention where there is no shell.
- **No side effect on the session.** The agent's terminal is untouched, so this
  is safe to run against a session someone is watching.
- **Stopping it stops what it started.** `exec kill`, Ctrl-C, or a dropped ssh
  session ends the whole process tree, not just the first process.

Words after `--` are an argv and reach the child untouched — no shell re-reads
a quote. `--shell` is the other mode: the words become ONE line for the
**runner's** shell (`sh -c` on unix, `cmd /c` on Windows), which is what makes a
pipe or a redirect mean anything. The runner chooses, because a caller cannot
know what the far side has — `harness-cli ls` shows each runner's `os=`.

The target is the **worktree**, not the task's status: a task that ended with
uncommitted work keeps its tree — `git status` and `make test` in it are exactly
what you want then — while a task that ended clean had its tree removed and is
refused. On a `--no-worktree` runner every task runs in the repo itself, and so
does its exec.

It is **synchronous and dies with its caller**: Ctrl-C stops the child. The
detached form is a task — `session new -d --oneshot --agent bash --prompt '…'`. There is no
`--detach` on `exec`, and that is deliberate: one existed briefly and was
removed, because on Linux a normally-completing exec already leaves its
background children running, so the flag bought nothing there and only put them
out of `exec kill`'s reach. On Windows a command cannot detach itself either —
the group is a job object and `CREATE_BREAKAWAY_FROM_JOB` is denied — so if the
need ever comes back it has to keep the group killable rather than skip it.

`--sshd-parent` needs `--shell`: it runs the line under a process **named**
`sshd`, for a client that decides whether it is talking to an SSH server by
walking its own ancestry and comparing process names. Wired on Windows only —
elsewhere the runner refuses rather than running the command without the
property and reporting success. A long one is
visible to every client in `exec ls` and stoppable from any of them, and each
task's row shows how many are running: `execs=N` in `ls` and the WebUI, `Nx` in
the TUI Obs column, `execs: N running` in the TUI `d` popup, `exec_count` in
`ls --json`.

`-t` runs the command under a terminal, as `ssh -t` does: this terminal goes
raw and becomes the child's, its size follows yours, and `TERM` is yours. What
that gives up is the first point above — stdout and stderr are one stream, so
`exec ls` shows `io=pty` and `stderr=0` — and part of the last: a kill ends
the command and hangs up its terminal, but a background job that ignores
`SIGHUP` can outlive it. Ctrl+] ends the exec. `-t` needs a terminal on stdin
and is CLI-only: the TUI and WebUI run an exec with no stdin path.

Available from all three surfaces and over ssh: the TUI cmdline takes the same
`exec` / `exec ls` / `exec kill` words, the WebUI has them on its command line
and as 「⌨ コマンド実行」 on the task sheet, and `ssh <task-id>@host <command>`
maps to it (see **SSH gateway**).

**The list has a view of its own on each UI**, because the count and the list
answer different questions: `execs=N` (the TUI Obs column, the WebUI task row,
`ls`) says how many are running, and these say WHICH, whose they are, and let
one be stopped. In the TUI it is `e` — a full-screen table with per-channel
byte columns, `t` taps the selected row, `x` then y/n kills it, Esc closes. In
the WebUI it is the 「実行中の exec」 panel on the Connections tab, beside the
port-forward list it is modelled on, each row with its traffic line and its own
tap and kill buttons. Both show every exec visible to you on the server,
not just ones that surface started — including, now, the long-lived bootstrap a
VS Code Remote-SSH session holds open.

### Reading a connection's transport state

`conns` answers "which connections exist"; `conns --trsf` answers "what is each
one's transport doing", from the same rows. It is the reading to take when a
transfer has stalled and the question is WHERE — a congestion window that is
not opening, a round trip that is all queue, or a run loop that is not running
at all.

```bash
bin/harness-cli conns                                  # who is connected
bin/harness-cli conns --trsf --watch 1s                # the server's own conns
bin/harness-cli conns --trsf --runner 'udp:HOST:41233-a1' --watch 200ms
```

```
CID                     ROLE     TASK       CWND  INFLIGHT   SRTT  QUEUE  LOSS+  LOOP+  BLOCK%  WAIT
udp:10.0.0.3:41233-a1   Runner   8bd0e412 131072     64240   18ms    4ms      2    412     87%  send/app
```

- `QUEUE` is `srtt - min_rtt`: how much of the round trip is a queue rather
  than the path, which is what says whether a big `CWND` is bandwidth or
  bufferbloat.
- `BLOCK%` is the share of the interval the run loop spent parked, and `WAIT`
  names what ended those parks — `timer/pacer`, `timer/loss`, `peer`, or
  `send/<reason>`. The send channel is many-to-one, so its label carries the
  dominant PUSH reason: `app` (the transport was waiting on its caller), `ack`
  (the window was the constraint), `self` (cycling, not waiting), `cwnd`
  (congestion-blocked and revived), `loss` (retransmission pressure).
- **The delta columns need two readings.** `LOSS+` / `LOOP+` / `BLOCK%` /
  `WAIT` read `-` until the second one arrives, and `-` means ABSENT
  throughout — a counter the answerer does not report, or a rate with nothing
  to compare against. A counter that did not move prints `0`.
- `--runner` needs the global visibility rank. No capability gates the rest:
  you see the connections whose principal task you can see, which is why a
  confined caller sees none of the runner ones.
- `--json` carries EVERY counter the answerer sent, by name, with deltas.
  Nothing enumerates them, so a counter added to the transport appears with no
  client change — and one this build does not know still appears, under a
  numeric fallback name, rather than being dropped.

The same reading is on all three surfaces, derived by one shared sampler
(`cli.TrsfSampler`), so none of them can disagree about a column:

| surface | how |
| --- | --- |
| CLI | `conns --trsf`, once or `--watch`ed |
| TUI | the connections modal (`C`), then `t`. In it, `enter` reads the selected RUNNER's own transport and `s` goes back to the server's; the cmdline's `conns --trsf --runner … --watch …` opens it the same way |
| WebUI | the 接続 tab's **trsf — transport state** panel, under the topology. Collapsed by default and read only while expanded, with its own target and interval pickers |

The TUI's separate `trsf` command is a different subject: it dumps THIS
client's own link to the server out of the transport object in the process,
where `conns --trsf` is every connection the answerer can see — and the
answerer can be a runner on another host.

### SSH gateway

`harness-cli ssh-gateway` (or `ssh-gateway start` in the TUI) serves the SSH
protocol from an ordinary harness client, so an `ssh` client can reach an
interactive session. Nothing changes on the server: it is the existing attach,
with an ssh channel where a local terminal would be.

```
ssh -p 2222 <32-hex-task-id>@127.0.0.1           # cowrite: type, evict nobody
ssh -p 2222 <32-hex-task-id>.control@127.0.0.1   # take the seat (owns the PTY size)
ssh -p 2222 <32-hex-task-id>.view@127.0.0.1      # watch only
ssh -p 2222 <32-hex-task-id>.sshd-parent@127.0.0.1   # execs run under a parent named sshd
```

The user name names the task and picks the mode. The **bare form is cowrite**
so that arriving over ssh never detaches whatever you already had attached in
the TUI; `.control` asks for that takeover explicitly, and is the form that
owns the PTY size. A cowrite session's own resize only takes effect while no
control client holds the seat — otherwise it renders at the controller's size.

`Ctrl+]` detaches, the same gesture the CLI and TUI use, and leaves the session
running. ssh's own `~.` is a *disconnect*, not a detach: the session survives
that too, but the gateway is already gone by the time it happens and cannot
reset your terminal's modes on the way out — `reset` fixes a terminal left on
an alternate screen or emitting mouse reports.

**Authentication follows the bind address.** On loopback there is none: an
agent this harness starts runs as your UID and could read your ssh private key
anyway, so keys would buy nothing. Off loopback that reasoning inverts, so
`--listen` on any other address requires `--authorized-keys FILE` and refuses
to start without it. The host key is generated once beside `.harness/config`
and reused, so `known_hosts` stays valid.

**A gateway is only as alive as the harness connection under it**, the same rule
a forward follows. A server restart or a dropped link ends it: the listener
closes, the ssh connections it accepted are dropped, and `harness-cli
ssh-gateway` exits non-zero instead of holding the port with a dead client
behind it. The TUI reconnects on its own; its gateway does not come back with
the connection, so `ssh-gateway status` will say it is not running and
`ssh-gateway start` is what re-binds it.

**`ssh -L` and `ssh -W` tunnel through it.** The ssh client keeps its own
listener and opens a `direct-tcpip` channel per connection; the **runner** dials
the target, over the same data plane `forward -W` uses. Each forwarded
connection is therefore an ordinary `forward ls` row while it lasts, stoppable
from any client — which is the only place it can be seen, since the listener
itself lives in the ssh client and the harness never learns of it.

Those rows say `(ssh-gateway)` where a `-L` shows its bind address, because
there is no local socket to name. **Every forward whose client side lives inside
a client process says which kind it is** — `(stdio)` for `forward -W`, `(http)`
for a built HTTP request, `(pane)` for a raw-connect pane, `(preview)` for a
WebUI preview pin, `(ssh-gateway)` for one of these. They all read `(in-process)`
until 2026-08-29, which meant a row you did not create told you nothing about
whether killing it was safe — and killing this one ends a remote editor's whole
session. A client older than the split still shows the bare `(in-process)`.

```bash
ssh -p 2222 -N -L 3000:127.0.0.1:3000 <task-id>@127.0.0.1   # runner-side :3000, locally
ssh -J <task-id>@127.0.0.1:2222 user@runner-host            # jump through it
```

This too was refused for one release, on the grounds that `forward` already did
it and a second path would drift. It is not a second path — it is the same
`OpenRawForward` behind a door an ssh client can find, which is what the refusal
actually cost: every tool that does its own forwarding instead of calling a
harness binary.

Still not served: **scp / sftp** (`file push` / `file pull` cover that ground,
and the subsystem refusal says so) and **`ssh -R`** (`forward -R`). `-R` is a
global request, and SSH gives a global request no field to put a reason in, so
that one fails without a sentence attached.

`ssh <task>@host <command>` runs the command in the task's **worktree**, through
the same path as `harness-cli exec` (see **Running a command in a task's
worktree**): its own process, stdout and stderr kept apart, the command's exit
code returned as ssh's, and the session it belongs to never touched.

```bash
ssh -p 2222 <task-id>@127.0.0.1 'make test'    # exits with make's status
ssh -p 2222 <task-id>@127.0.0.1 'git status' > out.txt 2> err.txt
ssh -t -p 2222 <task-id>@127.0.0.1 'exec bash -l'   # under a terminal
```

With `-t` (a `pty-req` before the `exec`) the command gets a terminal of its
own — the `exec -t` above, carrying the ssh client's `TERM` and size, and
following its window changes. An editor's remote terminal is that shape: over
pipes its login shell is non-interactive and prints no prompt. Ctrl+] is not
intercepted here; the byte goes to the command.

This was refused for one release, and the reason it stopped being refused is
worth stating: the only command surface then was `session exec`, which types
into the session's foreground shell — it needs a POSIX shell to be there, merges
stdout and stderr, and shows up in the scrollback of whoever is watching. `ssh
host cmd` promises none of that, so mapping to it would have been a lie. `exec`
is the construct with matching semantics, so the mapping is now honest.

The command line reaches a shell intact, so quoting and redirection work — and
it is the **runner's** shell, chosen from the runner's own platform (`sh -c` or
`cmd /c`). The gateway does not pick: it is handed an opaque string by the ssh
client and has no way to know what the far side has.

The `.control` / `.view` suffix does not gate it — those choose how a *shell*
session attaches, and this never attaches — and an exec does not hold the
control seat while it runs. Interrupting the ssh client stops the command,
including anything it forked.

The suffix does, however, **configure** an exec. It is a comma-separated list,
and alongside at most one attach mode it takes `sshd-parent` — the `exec` option
above, applied to every command this connection runs. It lives in the user name
because that is the only thing that reaches the gateway from a client building
its own ssh invocation: a `~/.ssh/config` `User` line is written once and covers
every exec the connection makes, which is the right granularity for a property
of what the connection is *for*. Order does not matter and the forms compose, so
`.control,sshd-parent` is a valid name.

### X11 forwarding

`harness-cli session new --x11 --repo <path>` injects `DISPLAY`/`XAUTHORITY`
into the session so GUI programs render on your local X server (SSH `-Y`
equivalent; trusted forwarding). Requires `xauth` on both the client and the
runner, a Linux runner (or a runner with X11 client libraries), and a running
local X server (Linux with `$DISPLAY`, or Windows/macOS with VcXsrv/XQuartz
exported as `$DISPLAY`). Override the display number with `--x11-display N`
(default 10). Not available with `--detach` or for the WebUI client.

`$DISPLAY` must name a display the client can dial: `[unix]:N` is the unix
socket `/tmp/.X11-unix/XN`, `host:N` is TCP `host:6000+N`. On Windows that
path is not where an X server is reached, so write the host: any X server
listening on TCP works (VcXsrv, Xming, …; `localhost:0` for display 0). With
no `xauth` there the X server must accept unauthenticated connections
(XLaunch: "Disable access control").

From the CLI the tunnel lives as long as the attach: a detach (`Ctrl+]`)
closes it, and the GUI programs with it. The TUI keeps it instead, in its
forward registry: it survives a detach and ends when the task does, when
`x` kills it in the forwards pane (`f`, where it is listed), or when the TUI
exits. **`D`** on a task row gives that task X11:

- a live session this TUI holds the tunnel for: reattach;
- a finished task: resume it with X11, conversation kept;
- a live session without one: after a y/n, cancel it and resume it with X11
  once it has finished, conversation kept (a running agent cannot gain
  `DISPLAY`; a turn in flight is lost). While the runner is still stopping the
  old run the server refuses the resume ("retry in a few seconds"); `D` retries
  every second for up to 20 seconds, then shows that refusal.

Before a resume or a restart, `D` connects to the X server it would use, so
nothing is cancelled when no X server answers. With `$DISPLAY` unset on
Windows it looks on `localhost:6000`–`6009`, takes the first that answers and
says so (`x11: using DISPLAY=localhost:N`), so the shell needs no
`$env:DISPLAY`. `display` on the TUI command line shows `DISPLAY`, and
`display localhost:0` sets it for that TUI process only.

The TUI also picks the display number: the lowest from the requested one
(`--x11-display`, else 10) that none of its own tunnels uses, so two X11
sessions on one runner do not collide on `6010`.

### Daemon lifecycle helpers

Run the server and runner as **detached background daemons** instead of
the foreground invocations shown in Quick start. Any args after
`up` are forwarded verbatim to the underlying binary.

```bash
# Start (build first: `make build`). Same flags as the Quick start binaries.
scripts/server.sh up --listen :8539 --data-dir ./harness-data
scripts/runner.sh up --server-cid 'ws:HOSTNAME:8539-*' --roots /abs/repo --max-tasks 4

# Stop
scripts/server.sh down
scripts/runner.sh down

# Restart in place — reuses the running daemon's flags / CWD (read via psutil).
# <slot> is the pid-file name: the binary name, or <binary>-<tag> when tagged.
scripts/restart.sh agent-runner

# Run several instances of one daemon side by side with --as <tag>
# (each gets its own bin/.run/<binary>-<tag>.{pid,log} slot):
scripts/runner.sh up --as 2 --server-cid 'ws:HOSTNAME:8539-*' --roots /abs/repo --max-tasks 2
scripts/runner.sh down    --as 2
scripts/restart.sh agent-runner-2
```

Implementation notes: the `.sh` entry points are thin shims over the
canonical cross-platform Python (`scripts/{runner,server,restart}.py`);
`bootstrap.py` provisions `scripts/.venv` (psutil) on first call. pid /
log state lives in `bin/.run/<slot>.{pid,log}` and is shared between the
bash and python entry points, so a daemon started via one can be stopped
via the other.

For boot/login persistence, `scripts/runner-autostart.py register
--tag <tag> [runner.py flags...]` registers an OS-level autostart
entry — a systemd user service on Linux
(`~/.config/systemd/user/harness-agent-runner[-<tag>].service`,
`Type=oneshot` + `RemainAfterExit=yes`), or a Task Scheduler task
on Windows (AtLogOn trigger, `RestartCount=3 RestartInterval=PT5M`).
The action calls `runner.py up`, so the runner's actual lifecycle
is still owned by `daemon.py` and the pid/log invariants are
unchanged. Symmetric `unregister` removes the entry and stops the
daemon; `--no-start` / `--no-stop` opt out of the immediate
spawn / shutdown.

The registered command line is fixed at `register` time — it bakes in the
`--server-cid` you pass (or `$HARNESS_SERVER_CID` if you pass none). On a
laptop, register it with the whole candidate list, so the runner that comes up
at login finds the server wherever the machine happens to be:

```bash
scripts/runner-autostart.py register --tag laptop \
  --server-cid 'ws:LANHOST:8539-*,ws:TAILNETHOST:8539-*' --roots /abs/repo
```

The list is passed through verbatim, and nothing has to be up at the moment
the runner starts: an address that does not resolve yet is simply the
candidate that fails this attempt, and the reconnect backoff tries the list
again.

### Runner enrollment

A runner proves an Ed25519 key, and the server lets it register only if that
key is **enrolled**. The server knows keys, not machines or slots: any number of
runners may sign with one key. Each runner reads its key from
`<home>/.config/harness/runner-key` (`--runner-key-file` /
`HARNESS_RUNNER_KEY_FILE` to choose another), creating it on first use, so by
default every slot one user runs on one machine shares a key and one enrollment
covers them. The path deliberately ignores `XDG_CONFIG_HOME`: a systemd unit and
an agent's shell must resolve the same file.

```bash
bin/agent-runner --print-pubkey                      # the key to enroll (stdout), its file (stderr)
bin/harness-cli runner enroll <64-hex> --label build-box
bin/harness-cli runner keys [--json]                 # enrolled keys and the runners on each
bin/harness-cli runner unenroll <8+ hex prefix>      # refused while a runner uses it…
bin/harness-cli runner unenroll <prefix> --force     # …this closes them, and prints the enroll that undoes it
bin/agent-runner --rotate-key                        # new key; the old one kept as runner-key.prev
```

Run `--print-pubkey` on the runner's host, as the user the runner runs as, and
with the same `--runner-key-file` if the runner is given one — from anywhere
else (another user, a sandboxed agent's shell) it prints, or creates, a
different key.

A runner whose key is not enrolled is refused `not_enrolled`, logs its key and
the command that enrolls it, and keeps retrying, so a runner started first and
enrolled afterwards connects by itself. A runner in listen mode does not dial:
a dial record (`runner dial add`, below) keeps re-dialing it until its key is
enrolled; one reached by a one-shot `server dial-runner` needs that command run
again. `server dial-runner` answers `ok` once the connection is made, before
the runner's key is checked, so `ls` is where a refused one shows — it is
absent. Unenrolling a key also removes the dial records bound to it, and says
how many. The three verbs need the
`runner_enroll` capability (an operator holds it); an agent that brings runners
up for you needs it granted. `runner_admin` is a different power — `server
dial-runner`, the server's own network reach — and implies nothing here. The
verbs are on the CLI, the TUI command line and the WebUI command input, and
`ls` shows each runner's key as `key=<label>` (or its prefix).

**A key can be bound to tasks.** `runner enroll <key> --bind ID[,ID…]` (full
32-hex task ids, at most 16) makes a runner on that key a candidate only for
those tasks: never for another queued task on the same repo, a new foreground
open or a schedule not bound to one of them, and a held task it reports
outside them is not re-adopted. `--bind` with no id in it is refused; omit it
for an unbound key.
The binding is fixed at enroll; unenroll and enroll again to change it (the
undo `runner unenroll` prints carries `--bind`). `runner_enroll` is scoped by
it: an unbound key — and unenrolling, kicking or listing one — needs the bit at
global scope; a key bound to tasks needs every one of them inside the caller's
`runner_enroll` scope, and a key or runner outside answers as an unknown one.
`runner keys` and `ls` show `binding=unbound` or the bound tasks' prefixes.
Keeping a task off other runners while its own runner starts is the caller's
job, with an ordinary selector (`--host`).

**Rotating a key** overlaps the old and the new, so nothing is cut off:
`--rotate-key`, `runner enroll` the new key, restart the runners that use the
file when convenient, then `runner unenroll` the old one once `runner keys`
shows nothing on it. Unenrolling first would close every slot on the machine.

**A binary from before enrollment no longer connects.** Its handshake used a
role the server has since retired, and it is refused `no_identity`. An old
runner keeps retrying, so rebuilding its host brings it back. Neither the
server nor `agent-runner` accepts `--psk` / `--psk-file` any more. Design:
`docs/superpowers/specs/2026-10-27-runner-enrollment-design.md`.

### Actions

An **action** is a named command template the server keeps, in
`<data-dir>/actions.json`; runners are never told about actions. A grant names
the actions it may run — `exec_run` conditioned `actions:<id>,…` (see
`--grant-condition` under **Capabilities and scope**) — and its holder runs
only those, with `exec --action`. A raw `exec <task-id> -- <argv>` from that
holder is refused `outside_condition`. An unconditioned `exec_run` may run
actions too.

```bash
bin/harness-cli action new --name deploy --param env=choice:staging,prod \
    --param ref=token -- ./deploy.sh --env {env} --ref {ref}
bin/harness-cli action ls [--json]     # full id, name, revision, command, params; then actions=N
bin/harness-cli session new -d --repo /abs/repo --caps exec_run \
    --scope-for exec_run=ids:<target-id> --grant-condition exec_run=actions:<32-hex id>
bin/harness-cli exec --action deploy --value env=prod --value ref=v1.2 <target-id>
bin/harness-cli action edit --revision 1 --param env=choice:staging,prod \
    deploy -- ./deploy.sh --env {env}
bin/harness-cli action rm deploy
```

- **The template.** Each word after `--` is one argv element. A word that is
  exactly `{NAME}` becomes that param's value as ONE element — never split,
  never read by a shell. `{NAME}` inside other text (`--env={env}`) is
  refused, and `\{` at the start of a word keeps it literal. The first word,
  the program, is always literal.
- **Params.** `NAME=token` takes 1–128 bytes of `[0-9A-Za-z._-]`, not starting
  with `-`; `NAME=choice:A,B,…` takes one of the listed literals (each at most
  255 bytes). Values are checked by the client and again by the server.
- **No shell, no terminal, no stdin**, whatever is asked: `--shell`, `-t` and
  `--sshd-parent` are refused beside `--action`.
- **Capabilities.** `action_admin` (no scope) defines, edits and deletes;
  `action ls` needs `action_admin` or `exec_run`. `action ls` prints the full
  32-hex id, the form `--grant-condition` takes. An id is 16 random bytes, so
  re-creating an action under the same name gives a NEW id that no old grant
  names. Deleting needs `action_admin` only; a grant naming a deleted action
  then runs nothing (`no such action`).
- **An edit changes what every holder runs.** The definition is replaced
  whole (`--name` and `--description` keep the current ones when omitted),
  `--revision` must be the current one (`stale_revision` otherwise), and the
  edit is refused `holders_unreachable`, with a count, unless the editor could
  re-grant every holder as `caps set` would need. For each task whose grant
  names the action — finished ones included — that means a strict descendant
  inside the editor's `resume` scope, every target of whose `exec_run` the
  editor's own unconditioned `exec_run` reaches; for each such schedule, what
  a flag-less `schedule edit` of it by the editor needs. An editor whose own grant names
  the action is always refused. The operator may always edit.
- **An action is only as narrow as the files it reads.** A holder that can
  also write the worktree or type into the task's session can change what the
  command does. A grant holding an `actions:`-conditioned `exec_run` together
  with `file_write`, `exec_cowrite` or `exec_control` over a target the
  `exec_run` also reaches shows `warn=action_overlap:<bits>` on its `ls` and
  `whoami` rows (`action_overlap` in `--json`).
- **Listing.** `exec ls` shows `action=<name>@r<revision>` on an exec started
  from an action; `--json` carries `action_id`, `action_revision` and
  `action_name`.
- **On the TUI and the WebUI.** Actions have screens of their own, not only
  the command line. WebUI: **⚙ Actions** beside 🔑 Credentials lists, defines,
  edits and deletes them (params and the command as rows, the first word
  always written out); a task's sheet has **▶ action を実行**; and a re-grant or
  Compose override of exactly `exec_run` picks its `actions:` condition from a
  checklist of names. TUI: `M` opens the Actions screen (`n` new, `e` edit,
  `x` delete), `!` on the tasks table runs one against the selected task, and
  the `a` re-grant picker edits per-capability overrides (`o` adds one, `x`
  drops it), with the same action checklist. Runner keys and dial records
  have one screen on each: **🔐 Runner keys** in the WebUI's Runners heading,
  `K` on the TUI; a runner is kicked with ⏏ Kick on its WebUI row or `x` on the
  TUI's runners table. Unenroll and kick never force on the first try: a
  refusal because the key or runner is in use is asked again, listing what is
  in the way.

### Dial records and runner kick

For a runner the server must reach rather than the other way round — a cloud
host listening on a public port, with nothing opened toward the server — the
runner listens and the server dials it. A **dial record** makes that durable:
the server dials the runner now, again whenever the connection ends (backing
off 0.5 s doubling to 30 s), and from its own startup, so a deliberate server
restart re-adopts the runner's held tasks inside `--hold-window` as a dialing
runner's would. An unplanned drop ends the connection's tasks, as it does for
a dialing runner.

```bash
bin/agent-runner --listen :8540 --server-pubkey-file server-key.pub --roots /abs/repo
bin/harness-cli runner dial add 'ws:runner.example:8540-*' --key <8+ hex> --label cloud
bin/harness-cli runner dial ls [--json]   # connected / dialing / waiting (next attempt, last error) / duplicate
bin/harness-cli runner dial rm <8-hex id> # stops re-dialing; the live connection stays
bin/harness-cli runner kick <8+ hex of id=> [--force]
```

- **A listening runner needs the server's key.** `--listen` / `--udp-listen`
  without `--server-pubkey` (or `--server-pubkey-file`) refuses to start:
  without it nothing checks that the dialer is the server.
- **Candidates are text**, tried in order on every attempt and re-resolved each
  time, as `--server-cid` is. A host name may contain `-` (an EC2 public DNS
  name does): the id is what follows the last `-`.
- **A candidate may be a URL** — `wss://agent-1.example.com/ws`,
  `ws://proxy:8080/a/ws` — for runners behind a front that routes by host
  name or path (a CDN edge such as Cloudflare, a virtual host, a path-routing
  proxy). The dial sends that host name as SNI and `Host` and that path, so
  several runners can share one IP:port. The path is required; a query is
  refused (`query is not supported`). The URL is printed by `runner dial ls`
  and as `target=` on the runner's row, so it must not carry a credential.
  URLs are taken by dial records only, not by `--server-cid` or `server
  dial-runner`: a URL runner's `cid=` reads `wss:@<16 hex>-<id>`, a key that
  means something only to this server. Design:
  `docs/superpowers/specs/2026-11-21-named-websocket-dial-targets-design.md`.
- **A record is bound to an enrolled key** (`--key`): a runner on another key
  at that address is refused before it registers, and `runner unenroll`
  removes the key's records. One key may carry several records — two slots on
  one host, on two ports.
- **One runner, one connection.** A record finding the runner already
  connected at its address adopts that connection instead of dialing, and one
  that would take a runner another record holds yields as `duplicate`.
- **`runner kick`** asks one runner to leave: it ends its tasks and the
  process exits 0, without reconnecting. A record that would bring it back is
  removed first. Refused while it runs tasks unless `--force`. A runner too old
  to know the request is closed after 10 s and reported
  `closed_without_leaving` — a dialing one reconnects. Nothing keeps a kicked
  runner out after its host restarts; unenroll its key for that.
- Every runner row says how the runner is connected: `link=in` (it dialed),
  `out` (`server dial-runner`), `dial:<id>` (a record), `via:<id>` (through a
  relay runner) — in `ls` and `ls --json`, the TUI runner detail (and a `Link`
  column once the runner pane is 129 cells wide, a terminal of about 260), and
  the WebUI runner row. A runner a URL candidate reached also shows
  `target=<url>` (TUI detail: `target:`).

`runner dial add/ls/rm` need `runner_admin` (the server's network reach);
`runner kick` needs `runner_enroll`. All four are on the CLI, the TUI command
line and the WebUI command input. Design:
`docs/superpowers/specs/2026-11-04-persistent-reverse-dial-and-runner-kick-design.md`.

### Process logs (`server log` / `runner log`)

```bash
bin/harness-cli server log [--offset N] [--max-bytes N]
bin/harness-cli runner log <8+ hex of id=> [--offset N] [--max-bytes N]
```

Reads a tail (default, 64 KiB; capped at 4 MiB) or byte-range snapshot of
`harness-server`'s or a connected `agent-runner`'s process log over a stream.
Both binaries accept `--log-file <path>` (injected automatically by
`scripts/daemon.py` as `bin/.run/<slot>.log`); when `--log-file` is unset,
`slog` is mirrored into a 1 MiB in-process ring buffer so foreground runs are
readable too. Gated on `host_log` (no scope, default-off). Available on the CLI,
MCP (`server_log` / `runner_log`), TUI (`l` on the runners panel or cmdline),
and WebUI (`📜 Server log` / runner row `📜 Log` buttons or cmdline). Design:
`docs/superpowers/specs/2026-11-28-pillar-c-host-logs-design.md`.

## Operating modes

By default the runner creates a `git worktree` per task under
`<repo>/.harness-worktrees/<task-id>/` and runs the agent in that
isolated checkout. Two flags adjust this:

- `--no-worktree`: skip worktree creation and run each task directly
  in the bound repo path (the request's `--repo`, which must match
  `--roots`). Intended for generic-process workloads (e.g.
  `--agent-bin bash`). Disables `.claude/settings.json` and
  `.claude/skills/` injection by default — agentboard hooks are not
  auto-installed in this mode. The user's repo is left untouched on
  task end (no `git worktree remove` is ever called). `HARNESS_*`
  environment variables are still injected into every spawned process.

- `--force-inject-harness-settings`: only meaningful with
  `--no-worktree`. Re-enables `.claude/settings.json` and
  `.claude/skills/` injection at the bound repo path, so agentboard
  hooks fire even without a per-task worktree. The injected files
  persist after task end (no auto-cleanup); manage them manually if
  desired.

However these two resolve, the runner declares the outcome
(`!--no-worktree || --force-inject-harness-settings`) in its
`RunnerHello`. The server stamps that bit onto **every task it assigns**
to the runner, so it is visible per task as the `+skills` suffix on the
`agent=` column in `ls`, the TUI Agent column and its `d` detail popup,
and the WebUI task rows — plus a per-task `skills_injected` bool in
`ls --json` / `session ls`. It rides on the task rather than being
joined from the RUNNERS section because a caller whose visibility rank
is below `global` is served no runners at all, and a confined agent judging whether a peer
follows the agentboard conventions is the main reader. Two limits worth
knowing: it is a *declaration* of how the runner is configured (the
injection write itself is warn-only), and a task with no runner yet
carries no marker — absent is "unknown", not "bare agent".

### Where the injected skills come from

By default the skills written into `.claude/skills/` and
`.agents/skills/` are the copy embedded in the runner binary
(`runner/agentskills`, `//go:embed`). That copy is frozen when the
process starts: `make build` replaces `bin/agent-runner` on disk, but a
running runner keeps the binary it already loaded, so an edited
`SKILL.md` does not reach new tasks until the runner is restarted.

`--agentskills-dir DIR` (env `HARNESS_AGENTSKILLS_DIR`) points the
runner at a directory on disk instead. It is read on **every task
assign**, so an edited `SKILL.md` reaches the next task with no rebuild
and no restart — the same trade the server's `--webui-dir` makes for
WebUI assets:

```bash
scripts/runner.sh up --server-cid 'ws:HOSTNAME:8539-*' --roots /abs/repo \
  --agentskills-dir /abs/path/to/agent-harness/runner/agentskills
```

- A subdirectory counts as a skill only if it contains a `SKILL.md`.
  That filter is why the checkout's `runner/agentskills` is a safe
  target even though it also holds `embed.go` and the package's tests.
- The directory **replaces** the embedded set rather than layering over
  it, and a path that resolves to zero skills fails at startup — skill
  injection is otherwise a warn-only step in the task path, so a typo
  would silently give every task no skills at all.
- The pointed-at directory is read as it is on disk, committed or not.
  Uncommitted edits there are handed to every task the runner starts,
  which is the point during development and worth remembering
  afterwards.
- `harness-cli skill <name>` is unaffected: it prints the copy embedded
  in the `harness-cli` binary, which `make build` refreshes without any
  restart.

## Capabilities and scope

Each task carries a **capability set** — a server-enforced bitmask of
what control-plane operations it may request (spawn, resume, cancel, the three
session-attach powers, file read / write, local / remote port-forward, an ip
link (`forward_link`, implied by neither port-forward bit),
reading a forward's or an exec's payload, notify, prune, board_purge, runner-admin,
enrolling runner keys (`runner_enroll`), global info, publishing to the board beyond the task's own lineage, publishing to the
board as the operator, keeping a board topic past its TTL (`board_persist`), putting another task on a board topic (`board_member`),
keeping a session's PTY record — switching recording on or keeping a record longer (`record_persist`) — and
deleting one, switching recording off or shortening its retention (`record_delete`),
reading the agents' own transcripts of a task's working directory (`transcript_read`),
creating, editing, running and deleting a server-kept cron schedule and unbinding a task from one (`schedule_edit` / `schedule_run`, see **Schedules**), issuing or re-keying a credential task (`credential_issue`, see **Credential tasks**) and
defining, editing and deleting server-defined actions (`action_admin`, no scope; `action ls` also admits `exec_run`; see **Actions**), reading the server's and connected runners' process logs (`host_log`, no scope; `server log`, `runner log`)) — and a **target scope** bounding WHICH tasks those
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
(see **Board reach** below) and see its own subtree in `ls` / `watch`, but
every control-plane verb (spawn, cancel,
attach, file read/write, forwards, notify, prune, board_purge, runner-admin,
runner enrollment, global info) answers `permission denied` until something
grants it.
The `runners.status` and
`notifications` streams go only to whom `ls` shows runners to — an
operator, or a global visibility rank: a confined `watch` gets no runner
events and a confined `notify-watch` is refused. Nothing a client writes on
a pubsub stream is published: every topic's publisher is the server.
`--caps NAMES` and `--scope SPEC` (on `session new`, also
in the TUI and WebUI spawn surfaces) widen or
redirect that within what the spawner itself holds AND may delegate: the
server grants `caps_child = caps_parent ∩ delegate_parent ∩ requested` and
clamps the scope to the spawner's own reach and its delegation bound (see
**Delegation bound** below), so a task can never exceed its parent. A supervisor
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

Both halves are editable from every surface: `--scope` on the CLI and the
TUI cmdline take the whole grammar, and the **WebUI spawn form / re-grant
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
carries both. `ports:P[-Q][,…]` applies to `forward_local` (the port the
runner dials) and `forward_remote` (the port it binds), and bounds the port
only, not the host; `actions:<32-hex>[,…]` applies to `exec_run` (see
**Actions**). Any other pairing is refused, as are more than 8 conditions, 32
action ids or 8 port ranges in one request. `session new`, `schedule new` /
`edit`, `credential new` / `rekey` and `caps set` take it; `caps what-if` does
not.

```bash
bin/harness-cli caps set --caps forward_local --scope subtree \
    --scope-for forward_local=ids:<target-id> \
    --grant-condition forward_local=ports:8000-8100 <task-id>
```

A condition attenuates by containment: a child's must lie inside its
granter's (a subset of the actions, ranges inside the ranges), a child that
names none inherits the granter's, and narrowing a parent with `caps set
--cascade` clamps its descendants. A conditioned bit reaches nothing except
through a gate that checks the object (the port, the action), and a condition
whose body is unknown shows as `(condition unknown)` and reaches nothing. Rows
in `ls` and `whoami` show `conditions=CAPS:COND`; `--json` carries
`conditions_by_cap`.

All of it is visible per task in `ls`, `whoami`, the TUI detail popup
and the WebUI task rows; `ls --json` and `whoami --json` additionally
carry `scope_by_cap`, the fully resolved capability→scope map, so a
machine reader never redoes the override merge.

### Delegation bound

What a task may DO and what it may GIVE are separate. Every task also
carries a **delegation bound** — `delegate_caps`, a capability mask, and
`delegate_scope`, a scope in the `--scope` grammar — limiting what it may
write onto a task it spawns or re-grants on resume:

- the child's caps are `your caps ∩ your delegate_caps ∩ requested`, so
  `--caps all` means "everything you may delegate";
- the child's ranks (action base, visibility, every `--scope-for`) are at
  most `delegate_scope`'s, clamped silently like the caps;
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

### Spawn limits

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
can only tighten it, so an agent cannot lift the limit bounding it by
resuming its ancestor. Nothing depends on who asks: an operator-created
task has no ancestors, so no limit applies to its creation. `caps
set-parent` can still move tasks into a full subtree, leaving it over its
limit until places are freed.

```bash
bin/harness-cli session new -d --repo /abs/repo --caps spawn,resume,cancel --delegate-caps spawn \
    --spawn-depth 2 --max-descendants 3 --prompt "supervise"
bin/harness-cli caps set <task-id> --max-descendants 5   # raise it live, on this task only
```

`caps set` changes either limit on the target only; `--cascade` never
changes a limit. They show as `spawn-depth=… max-descendants=…
descendants=…` on every `ls` row (unbounded included) and in `whoami` with
`room=…`, the places left under every limited ancestor; `spawn_depth` /
`max_descendants` (`null` = unbounded) and `descendants` in the JSON forms;
a line in the TUI `d` popup; the WebUI task row. They are edited in the TUI
`a` picker, the WebUI compose form and re-grant dialog, and with `caps
set-defaults --spawn-depth / --max-descendants`.

**Prune is how a place is freed, and it lifts limits too.** Pruning an
ended task in the middle of a tree removes the parent link its descendants
are counted through, so they leave every ancestor's count. Grant only what
the work needs: an agent given spawn with limits is bounded only while it
lacks prune over its subtree.

### Board reach

With no capability, a task **publishes** to its own `chat.<short-id>` (and
`chat.<short-id>.<suffix>`), its creator's and its direct children's
`chat.<short-id>`, `chat.operator`, the reply route of any message addressed
to it (on its own `chat.<short-id>`, or replying to one of its messages), and
`tree.<full-task-id>.<suffix>` for every task on its own ancestor
chain. Anything else — a peer it has no thread with, a free-form topic — needs
`board_peer`, and is refused with a message naming that bit rather than
dropped. `board_peer` is scoped like every other bit: it opens the
`chat.<short-id>` of the tasks its scope covers, and free-form topics only when
that scope is global — so `--caps …,board_peer --scope-for
board_peer=ids:<task>` lets a task report to that one task and nobody else,
and `--scope-for board_peer=global` is the unrestricted form. Those reply routes — a task's **contacts**, at most 64, the one that
has gone longest without writing again dropped first — are listed by `agent
contacts` for the task itself and on every `board subscribers` row (CLI, TUI,
WebUI) for the operator, which is what to read before granting `board_peer`.
`board clear-contacts <task> [--topic T]` forgets one of them, or all (gated on
`board_purge` and its scope; TUI: `x` in the subscribers view; WebUI: × and 「全消去」
on the row) — the only way to close a route short of a server restart, since
`caps set` removing `board_peer` leaves contacts alone. A message sent with
`agent send --no-contact` adds no contact at all — for a tool that publishes in
a task's name and reads no answer; it refuses no reply that the recipient's
reach allows anyway.
**Reading** is open except for other tasks' direct messages: another
task's `chat.<short-id>` (and its `.<suffix>` side channels), `chat.operator`,
and a `tree.<id>` the reader is not in need `board_observe`, by any agent verb.
`agent retained` on those lists only the caller's own messages instead of
refusing, so a sender can still check whether its message sits on a peer's
topic. Both are decided on every operation from the live spawn tree and grant,
so `caps set` and `caps set-parent` take effect immediately. Design:
`docs/superpowers/specs/2026-10-16-agentboard-reach-design.md`.

### Reading a conversation, not a topic

The board is keyed by topic and a conversation is not: each agent receives on
its own `chat.<short-id>`, so an exchange between two of them lives in two
topics and every topic-keyed view shows one side of it. **`board thread`**
follows `in_reply_to` across every topic instead, and each row says which
topic it landed on.

```bash
bin/harness-cli board thread                                   # every chain
bin/harness-cli board thread --seq 42                          # one chain
bin/harness-cli board thread --task <32-hex> --task <32-hex>   # a pair's exchange
bin/harness-cli board thread --conversation 60542da9+70fbad4a  # one conversation
```

**A chain is not a conversation, and `--conversation` is the one selector that
says so.** An unanswered publish is its own chain, and so is one sent with
`--topic` rather than `--in-reply-to`; measured on a live board, a two-party
exchange five minutes long was four chains and one conversation. `--seq` picks
one of those chains and `--task` unions in whatever either party discussed with
a third — the key printed in each section header is the unit the view groups by
and the export sheet contains.

The TUI opens it with `c` on the board modal's topic list, the WebUI with the
**Chains** toggle in the Board tab — both beside the topic view rather than
replacing it, and both drawing the CLI's own renderer, so the three cannot
show different trees. Agents get **`agent thread`**, which needs no
capability: it summarizes topics the task already subscribes to, which also
means it is bounded to that task's own side of a conversation and says so.

**Indent marks a fork, not a reply.** A message answered once keeps its
parent's depth; only one answered more than once steps right, and `re=<seq>`
on every row names the parent exactly. Indenting per reply was the first shape
and it does not survive a back-and-forth: measured on a real supervisor/worker
exchange, 31 messages reached depth 17 with no forks in them at all.

A body is escaped before it reaches a terminal, a viewport or the browser — C0
except newline and tab, DEL, and C1 — because the bytes come from a peer and
`ESC [ 2 J` clears a screen. Redirected or piped output is byte-exact instead,
and `--json` always is: the CLI is a data path as well as a display, and
escaping an extraction would corrupt it where nobody would see.

### Clearing a finished conversation

The same selectors that name a conversation for reading name it for clearing,
across every topic it spans. Two verbs, because the operator's two moments are
not the same one: withdraw when the discussion ends so a resumed peer cannot
re-read it and act on it again, then destroy it once whatever was worth keeping
has been taken out.

```bash
bin/harness-cli board thread          --conversation 60542da9+70fbad4a   # look
bin/harness-cli board retract-thread  --conversation 60542da9+70fbad4a   # agents lose it
bin/harness-cli board purge-thread    --conversation 60542da9+70fbad4a   # bytes gone
```

Both are gated on `board_purge` — no new bit, since `board retract` and `board purge`
already reach the same messages one at a time — and **neither takes a `<topic>`
argument**: a conversation spans topics by construction, so naming one cannot
select one conversation. **A selector is required.** `board thread` with none
prints every chain on the board, and a destructive twin inheriting that default
would mean the whole board; the refusal names the three flags rather than
assuming one.

Retract alone does not clear a screen. A withdrawn message leaves every
agent-facing path and stays on the operator surfaces marked `RETRACTED` —
deliberately, so an agent cannot shrink the audit window — which is what makes
"withdraw now, export later, purge after" a workflow rather than a data loss.
`purge-thread` reaches the messages `retract-thread` already withdrew, and the
board is the only copy: the WebUI chains view has an **Export** button, and
`board thread` with the same selector prints exactly what will be removed.

The result names the conversation and then counts every outcome, zeros
included — a thread arrives half-withdrawn in normal operation, because
replying to a message withdraws it, so `already-withdrawn` is a category of its
own rather than a failure:

```
thread: claude/70fbad4a ↔ agy/60542da9   10 message(s)   14:47:09–15:03:57
  retracted 5   already-withdrawn 5   not-found 0   failed 0   skipped 0
```

In the TUI both are on the chains list inside the board modal — `w` retracts
the highlighted conversation, `X` purges it, the same letters that mean retract
and purge on one message in the topic view. In the WebUI they are buttons on
each conversation's header in the Chains view, beside nothing else that
destroys: the Export modal stays export-only, because what it holds is
everything currently displayed rather than one thread.

### Writing to the board as the operator

```bash
bin/harness-cli board send --topic chat.<8-hex> --reply-to chat.operator please look at the failing test
bin/harness-cli board send --in-reply-to <seq> --reply-to chat.operator thanks   # answer an agent
bin/harness-cli board send --topic chat.<8-hex> --no-wake --data - < notes.md    # queue, don't wake
bin/harness-cli board wake chat.<8-hex>                                          # wake them now
```

`board send` publishes in the operator's name: every row shows
`from=operator` (`sender_kind: operator` in JSON), never a borrowed task id.
It is gated on the `board_send` bit, which an operator holds through `all`;
granting it to a task lets that task speak as the operator, so the message
keeps the task in `from_task` for attribution.

**Replies come back on `chat.operator`.** An agent answers with
`--in-reply-to` alone, and the answer goes where the message asked. A message
with no `--reply-to` has nowhere to go, so a reply to it is refused with
`no_reply_route` rather than landing on a topic nobody owns. The TUI and WebUI
ask for answers on `chat.operator` on every send, new message or reply;
`ctrl+r` in the TUI editor, or clearing the field in the WebUI, sends a note
that wants no answer on the board. The CLI adds nothing you did not type. `chat.operator` is reserved:
no agent may subscribe to it, so a reply there wakes nobody, and you read it on
the board like any other topic. It ages out with the ordinary topic TTL. The
same refusal applies to answering a `server` message (an await-idle notice).

`--no-wake` retains the message without typing a wake prompt into anyone's
terminal; it reaches them on their next turn, or when `board wake <topic>`
wakes every subscriber at once (publishing nothing). `board wake` does not
check whether anything is unread. Agents have neither: `agent send` cannot
suppress a wake.

In the TUI board modal, `m` sends on the open topic, `a` replies to the
selected message (in the editor, tab turns the wake off, `ctrl+r` the reply
destination, and `ctrl+t` keeps the message after it is answered — the
`--no-retire-on-reply` of the CLI), and `p` wakes the topic. In the chains view
`a` replies to the newest message of the highlighted conversation; an earlier
one is answered from the topic view, which has a cursor per message. The WebUI
composer carries the same three as a wake checkbox, the reply-to field and
「返信後も残す」. In the WebUI board view, a composer
under the topic's messages sends (Enter; Shift+Enter is a newline), ↩ on a
message turns it into a reply until sent or cancelled with ×, and ⏰ Wake sits
in the topic header. The Chains view has ↩ on every row and the same composer
under it; there it only replies, since a conversation has no single topic to
send a new message to.

```bash
bin/harness-cli caps                       # capability names + scope forms
bin/harness-cli session new -d --repo /abs/repo --prompt "..." --caps none
bin/harness-cli session new --repo /abs/repo --caps cancel --scope ids:<sibling>
bin/harness-cli caps set <task-id> --caps all,-spawn --scope subtree \
    [--cascade] [--keep-conns]             # LIVE re-grant
bin/harness-cli session rename <task-id> nightly-ci   # display name ("" clears)
```

`caps set` rewrites a live task's authority with no restart — effective
on its next request. The operator may rewrite any task as given. A task may
re-grant only a strict descendant inside its `resume` scope — never itself,
an ancestor or a sibling, which answer *no such task* — and the result is
what a resume with the same flags would grant: bounded by the task's own caps,
reach and delegation bound, with an id outside them refused with the reason
(docs/superpowers/specs/2026-11-22-delegated-regrant-and-rename-design.md).
`caps what-if` from inside a task previews under the same rule.
`session rename` sets a task's display name (`name=` in `ls`, the board sender
label; at most 64 bytes, no control characters) under the same rule, except
that no task may rename itself. On `caps set`, `--delegate-caps` /
`--delegate-scope` rewrite the target's delegation bound (see **Delegation bound**); `--cascade` clamps its descendants too, and a
narrowing drops the affected tasks' open connections unless
`--keep-conns`. The TUI task list binds this to `a` (a selection
picker; `A`/`N` = all/none quick-set) and the WebUI task sheet to
「🔑 caps/scope 再付与」.

Every task also records **who last granted its authority** — wrote its caps
or scope — and when. `ls` shows it as
`granter=<source>@<actor> (<age>)`, e.g. `granter=spawn@3f2a9c1d (2h ago)` or
`granter=operator_caps_set@operator (5m ago)`; `ls --json` / `session ls` carry
`authority_source`, `authority_actor`, `authority_actor_hidden`,
`authority_at` and `authority_age_ms`. The sources are `spawn` (created by
another task), `operator_spawn`, `operator_caps_set`, `task_caps_set` (a task
re-granted its descendant live; the actor is that task), `cascade` (clamped by a
`caps set --cascade` on the actor), `resume` (a resume that re-granted), and
`unknown` for a task recorded before this field existed. `caps set-parent` /
`--swap` grant nothing — caps and scope are untouched — so they leave the
record alone. An actor the caller cannot see reads `@hidden`. The
TUI `d` popup, the WebUI task row and every `caps audit` holder line show
the same label. It is what explains a task that is wider than its parent: a
grant the operator wrote, or a parent narrowed after the fact.

`caps audit` answers the opposite question — not "what does this task
hold" but "who holds `spawn` right now" — for a grant that outlived its
reason:

```bash
bin/harness-cli caps audit                 # one line per capability, strongest first
bin/harness-cli caps audit --cap spawn     # its holders, each with the caps set line that revokes it
bin/harness-cli caps audit --all --empty --json   # ended tasks too, unheld bits too, JSON Lines
```

Each capability is tiered 強 / 中 / 弱. Each holder is labelled with its
id, agent, repo, status and prompt head, and shows the scope that bit
resolves to, `*` when it comes from a `--scope-for` override. `spawn`,
`notify`, `runner_admin`, `runner_enroll`, `board_observe` and `board_send` reach the
server's shared resources whatever the task's scope says, so they show
`global（固定）`: global, and not narrowable by `--scope` or
`--scope-for`. A row lists the tasks holding that literal bit — what a
revoke removes — and notes the stronger bits that imply it (`exec_view`
is also granted by `exec_cowrite` and `exec_control`).

**The audit leads into the creator tree.** Choosing a holder shows where
that task sits rather than jumping to re-grant, and you re-grant from the
task itself.
- **TUI:** `i` opens the audit.
  - `enter` on a holder switches the task list to tree order with the
    cursor on that task, so `a` re-grants it.
  - `t` on a bit marks its holders `◆`; `T` clears the mark.
  - In tree order each task's ID cell ends with its strongest tier and
    how many bits it holds at it, e.g. `強3`.
- **WebUI:** the audit is 「権限の棚卸し」, folded under the タスク tab's
  tree.
  - Each tree node carries the same tier mark.
  - 「権限で強調」 rings one bit's holders and dims the rest.
  - A holder chip turns the tree on, selects its bit and brings the node
    into view. The node opens the task sheet with its 🔑 re-grant.

Ended tasks are marked too, because a resume brings their recorded caps
back, so the audit (and `caps reach` / `caps what-if`) reads every finished
task, not the list's newest 100. A finished task older than those 100 is
kept in the TUI table, with its creators, while the audit points at it.

`caps reach` answers the per-task question: what ONE task reaches, per
capability it exercises, what it sees, and what it may hand down —

```bash
bin/harness-cli caps reach <task-id>               # every bit, then view and delegate
bin/harness-cli caps reach <task-id> --cap cancel  # one bit
bin/harness-cli caps reach <task-id> --json        # full ids
bin/harness-cli caps reach <task-id> --tree        # also: the reached tasks in the creator tree
```

```
caps reach 589d8017  granter=operator_caps_set@operator (1m ago)
  cancel         act 2: 589d8017 bbca566e   see +1: 2bb4b0b7
  view           see 3: 2bb4b0b7 589d8017 bbca566e
  delegate       caps=spawn,cancel  act 2: 589d8017 bbca566e   see +1: 2bb4b0b7
  also holds (no per-task reach): spawn
```

`act` is the tasks the bit may be pointed at, `see +N` the ones only seen.
`delegate` is what a spawn by this task would be allowed to give: `caps=` the
bits a child can actually receive (its caps inside its bound), then the ids it
may write into a child's scope as action ids and, after `see +N`, as view-only
ids — inside its own reach AND its bound, exactly as the server checks a
spawn. An `exec_control` holder is shown its
`exec_view` / `exec_cowrite` reach under those bits' own scopes, as the attach
gates resolve them, and `exec_resize` inside `exec_view`'s scope (a resize
rides an observer attach). Bits that name no task — `spawn`, `notify`,
`runner_admin`, `runner_enroll`, `board_observe`, `board_send` — have no per-task reach: the
report names the ones held on an `also holds (no per-task reach):` line. It reads the caller's own listing, so a global set prints as
`global (+ tasks you cannot list)` rather than as the tasks that happen to be
listed. `wider than parent:` appears when the task reaches or sees beyond its
creator; that is never a defect by itself — `granter=` says who made it so.
It is computed only over an operator's listing: an agent's listing has gaps
between its parent and its targets, so for an agent the line reads `not
computed (your listing is partial)`.
The same command runs from the TUI and WebUI command lines.

`--tree` adds the same answer per task: each listed task a line reaches,
named as `caps audit` names a holder (id, agent, repo, status, prompt head)
and placed under its creator, with the bits that act on it, whether it is
seen, and whether it may be handed down. Creators no line reaches are drawn
too, marked `act=none see=no delegate=none`, so a reached grandchild is not
cut loose from its root. It does not combine with `--json`, whose full ids
join with `ls --json`'s `created_by`.

```
  reach tree (by creator):
  11111111 claude repo Running  act=none see=no delegate=none
  └─ 22222222 claude repo Running  act=all 2 bits above see=yes delegate=act  (this task)
     ├─ 33333333 codex repo Running  act=cancel see=yes delegate=act
     └─ 55555555 claude repo Succeeded  act=cancel see=yes delegate=act
  66666666 claude repo Running  act=cancel see=yes delegate=none
```

In the WebUI the task sheet's 「🎯 到達範囲を見る」 puts the creator tree into
**reach mode** for that task: a selector of the same entries replaces
「権限で強調」, the tasks it acts on are filled, the ones it only sees are
outlined, the rest dim, and a global answer shows a banner instead of filling
every node. Escape (outside a text field or terminal), the banner's ✕ or
closing the tree leaves it. A node wider than its
parent carries a dotted ring, in or out of reach mode, whose tooltip is the
`wider than parent:` line.

`caps what-if` shows what a change would do **before it is sent**: a `caps
set` (with or without `--cascade`), a spawn by the task, or a `caps
set-parent`. Nothing is sent but the listing request; the answer comes from the
code the server enforces with — the cascade's clamp is one function the server
and the what-if both call.

```bash
bin/harness-cli caps what-if <task-id> --caps spawn --cascade          # a re-grant
bin/harness-cli caps what-if <task-id> --spawn --caps cancel --scope subtree   # a child it would create
bin/harness-cli caps what-if <task-id> --parent-none                   # a reparent
```

```
  220708dd  caps=cancel → none
      cancel         -1: 220708dd
  251180f8  caps=spawn,cancel → spawn
      cancel         -2: 220708dd 251180f8
  command: harness-cli caps set 251180f8169421c8e1442ac9d100dfca --caps spawn --cascade
```

Each changed task gets its changed halves under the keys `ls` prints, then
per bit the tasks it gains (`+N`) and loses (`-N`) — `view` for what it sees.
A spawn's child is `new`, and every ancestor whose subtree would hold it gains
it. A change the server would refuse prints the server's refusal instead (`scope
id … is outside your own scope`, `would make … its own ancestor`). The last line
is the command that makes the change — for a spawn, `command (run by <id>):`,
since it is the creator's to run. Over an agent's listing the report starts
`(over your listing only)`. The same command runs from the TUI and WebUI
command lines.

In the WebUI the task sheet's 「🔮 caps set / spawn をプレビュー」 opens the
re-grant dialog as a preview, where 「このタスクに caps set」 / 「このタスクが子を
spawn」 picks what its controls describe, and 🔑's dialog has 「プレビュー」 beside
適用. Either one draws the answer on the creator tree instead of sending it:
changed tasks are ringed, a spawned child is drawn dashed under its creator, and
a panel (「プレビュー: caps set（未送信）」) lists the diff and the command with a
📋 copy button and 「↩ ダイアログに戻る」, which reopens the dialog as it was
left. The overlay
stays through the poll; Escape, its ✕, closing the tree or reach mode clears it.

The **subtree** walk follows each task's parent link (who spawned whom,
`by=` in `ls`). The link itself is operator-mutable on a live task:

```bash
bin/harness-cli caps set-parent <task-id> --parent <task-id>  # move under another task
bin/harness-cli caps set-parent <task-id> --none              # detach to the root
bin/harness-cli caps set-parent <task-id> --swap              # invert with its current parent
```

`--swap` is for the mid-flight role reversal: the task takes its
parent's place (inheriting the parent's own parent, possibly the root)
and the former parent becomes its child — applied atomically, so no
half-swapped state is ever visible. Caps and scope are untouched
(combine with `caps set` to actually shift authority), no connection is
dropped, and cycles are rejected. Task ids, worktrees and conversation
history stay put — that is the point: the alternative was destroying
and recreating both tasks. The TUI binds this to `A` (root / swap /
task picker) and the WebUI task sheet to 「⇄ 親タスク変更」; both also
accept the typed `caps set-parent` / `set-parent` command forms.

On **resume** — which needs `resume`, or `resume_exact` for `--exact` — the
task's persisted authority is kept by default; the
two halves re-grant independently — `--caps` re-grants the mask,
`--scope` re-grants the scope (each only when literally given; in the
WebUI, typed on the command line or set in the Resume… dialog's 権限
override). This composes with the
podman sandbox (see **Sandboxing** below) as a server-layer
confinement: `--caps none` closes the control-plane escape path (an
agent spawning an unsandboxed child) regardless of what is inside the
container.

## Schedules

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
# unchanged. It exists so a schedule set for 09:00 can be tried at once.
harness-cli schedule run <schedule-id>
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
| `run_now` | `schedule run` started one |
| `skipped_busy` | the task was still queued or running |
| `skipped_no_task` | the schedule has no task (it was unbound); `schedule edit --task` binds one |
| `skipped_task_gone` | the task was pruned; `restore` brings it back and the next firing runs |
| `skipped_refused` | the resume or the creation was refused (spawn limit, …); the message is kept, and a refused first creation is tried again at the next firing |
| `resumed_by` | the task was resumed by someone other than the schedule (the resumer's client kind is kept) |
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
original creator's grant. Each firing writes the stored grant onto the task.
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

Surfaces. CLI: the verbs above. TUI: the **Schedules** table, where `N`
opens a "new schedule" form (see **TUI**). WebUI: the **Schedules** button
opens a dialog listing the rows, with a detail view (history and wait
statistics) and **Run now** / **Delete** (confirmed) buttons; the 新規作成
form's **schedule** tab creates one — cron, zone, the background fields, the
event-stream (チャット) checkbox for a stream schedule, and
the task: 新規に作る (the first firing creates it), a listed task it can bind,
or a pasted id — and its button reads **schedule を作る** (no other field
turns a button into a schedule); the task row and sheet name the bound
schedule; `schedule …` works on the command line.

## Credential tasks

A **credential task** is a task with caps and scope like any other but no
runner and no process: a `TaskEntry` of kind `credential`, status `Active`
while live, whose secret is an Ed25519 private key held only by whoever it was
issued to. A script outside the harness (cron on another host, CI, a webhook
receiver) that holds the key connects as that task, and every capability and
scope check applies to it unchanged — so it can be given exactly what its one
call needs, for example `schedule_run` plus `resume_exact` over one task to
fire one schedule. It is the thing an agent's ticket is not: durable (the
ticket dies with its process and a server restart), attenuated, and expiring.
Spec: `docs/superpowers/specs/2026-11-21-credential-tasks-design.md`.

The server stores the public key only, so a copy of its state directory is not
enough to act as a credential, and it never generates a key pair: the issuing
client does, or the key holder does.

**Issuing, both ways.** An expiry is required (`--ttl`, e.g. `30d`; at most 90
days, no default).

```bash
# (1) generate at issue: the key is made where you run this, and handed over
# once. --out writes `<task-id>:<seed>` (mode 0600, never overwritten);
# without --out it is printed once as that string (refused under an agent
# identity: use --out or --pubkey there).
harness-cli credential new --ttl 30d --name nightly-fire \
    --caps schedule_run,resume_exact --scope ids:<task-id> --out ./nightly.cred

# (2) register a public key: the seed is made on the script's own host and
# never leaves it.
harness-cli credential keygen --out ./seed        # on the script's host; prints the public key
harness-cli credential new --ttl 30d --name nightly-fire \
    --caps schedule_run,resume_exact --scope ids:<task-id> --pubkey <public-key-hex>
harness-cli credential bind <credential-id> --file ./seed   # rewrites ./seed as <id>:<seed>, atomically, 0600
```

`credential new` takes the spawn grammar for authority (`--caps`, `--scope`,
`--scope-for`, `--delegate-caps`, `--delegate-scope`, spawn limits). Issuing
needs the grantable `credential_issue` bit, and the new task is a child of the
issuer holding at most the issuer's own caps inside its scope; an operator
issues a root-level one. `credential_issue` and `schedule_edit` can never be
held by a credential (masked at issue, re-key and `caps set`): the first
because a credential that can issue a successor never expires, the second
because a schedule it created would keep firing after the credential ends.
`spawn` is allowed.

**Using it from a script.** The client reads the credential from, in order,
`--credential-file PATH`, `HARNESS_CREDENTIAL_FILE`, `HARNESS_CREDENTIAL`
(`<task-id>:<seed>`); a file readable by group or other is refused. A credential
beats any operator secret or agent ticket in the environment, so the script
acts as the credential and nothing else; `harness-server`'s address comes from
`HARNESS_SERVER_CID` (and `HARNESS_SERVER_PUBKEY`) as for any client.
`harness-cli whoami` reports the credential task id, caps, scope and expiry.
`agent-runner` and the daemon helpers scrub the credential variables before
spawning an agent.

```bash
export HARNESS_SERVER_CID=... HARNESS_CREDENTIAL_FILE=./nightly.cred
harness-cli whoami
harness-cli schedule run <schedule-id>      # needs schedule_run, and resume or resume_exact over the schedule's task
```

**Firing a schedule.** `schedule run` of a schedule bound to task T needs
`schedule_run` with T in its scope and `resume` or `resume_exact` over T (see
**Schedules**), so a credential holding `schedule_run,resume_exact` scoped to
`ids:T` can fire it and can do nothing else to it: it cannot edit or rebind it.
A schedule with no task stays operator-only to fire. The firing is recorded as
`run_now` in `schedule show`; a direct `resume_exact` of T by the credential
records `resumed_by=credential`.

**Listing, revoking, re-keying.**

```bash
harness-cli credential ls [--json]          # name, id, status, expires, last used, caps, scope
harness-cli credential revoke <credential-id>
harness-cli credential rekey <credential-id> --ttl 30d --out ./new.cred   # or --pubkey HEX
```

Revoke is the ordinary `cancel` of the credential task (anyone whose `cancel`
scope reaches it, the operator always), so issuing does not imply revoking.
Expiry is a cancel with its own end reason. Either way every live connection of
the credential is closed at once, and its next handshake is refused:
`expired` once the time has passed, `revoked` after a revoke; an unknown id, a
wrong key or an id that is not a credential is `bad_ticket` for all three, so
nothing says whether an id exists. A connection opened just before expiry does
not outlive it: authority reads as none once the task is no longer live.
`credential rekey` is resume for this kind: it takes a new public key and a new
expiry, kills the old key for good (closing connections made with it) and keeps
the id, caps, scope, name, children and history. It works on an ended
credential (re-issue under the same identity) and on a live one (rotation), and
the generic resume paths refuse a credential and name this verb. It is gated
as issue — `credential_issue`, and the re-keyer must be able to issue a
credential with those caps and scope now. **A non-operator may re-key only a
credential in its own creator subtree** (a descendant): re-keying anyone
else's would hand the caller that credential's `subtree` reach and spawn room.
To delegate someone else's credential to an agent, the operator reparents it
under that agent with `caps set-parent`, then the agent may re-key it. `caps
set` on a credential narrows or widens what it can do without re-keying.
An issuer ending does not end its credentials; each is bounded by its own
expiry. A last-use time is kept in memory only and reads `unknown` after a
server restart; everything else survives one.

**Board use, without a wake.** A credential can `agent send`, `read`, `wait` and
`subscribe` (reach by task id, so `board_peer` and its scope apply as for an
agent), which lets a script tell a running agent about an external event or wait
for a task to end instead of polling. Nothing is ever woken for a credential —
there is no process — so a reply sits on its `chat.<first-8-hex>` for `agent
read` / `agent wait`. A message from it carries `sender_kind=credential` and
`from_name` (the credential's name), rendered `credential <name>` (or
`credential <id8>` when unnamed).

**Surfaces.** CLI: the verbs above (`keygen` and `bind` run only there, and
`--out` is a CLI/TUI flag; the TUI writes the file on its own host). TUI: a **Credentials** table beside Schedules (see
**TUI**). WebUI: the **Credentials** button opens a dialog listing the rows
with **Copy id** / **Revoke** / **Re-key**, and an issue form (caps chips, scope,
generate or paste a public key); a generated secret is shown once with Copy and
Download and is never written to a log, history or browser storage; the task
row and sheet mark the kind and expiry; `credential …` works on the command
line. Credential tasks also appear in `ls` (kind column `credential`, then
`expires=`, `name=`, `last_used=`) and in the TUI and WebUI task lists, marked by kind.
A credential task can never be opened, exec'd into, bound to a schedule as its
target or assigned to a runner.

## Sandboxing (rootless podman)

An **opt-in** kit under `scripts/sandbox/` runs a runner's spawned agent
— **claude, codex, agy, or a plain bash shell** — inside a **rootless
podman** container instead of directly on the host, to shrink the blast
radius of an agent run with `--dangerously-skip-permissions`. It needs
no harness core changes: it plugs in through the existing `--agent-bin`
seam, via presets that carry the wrapper path and each agent's argv.

```bash
scripts/sandbox/build.sh                       # build harness-agent-sandbox:latest
scripts/runner.sh up --as sandboxed \
  --agents sandbox-claude,sandbox-codex,sandbox-agy,sandbox-bash \
  --roots "$HOME/workspace/<repo>"
```

Which agent runs is `--sandbox-agent NAME`, and every per-agent
difference (host binary, config mounts, auth mode, egress domains) lives
in one table at the top of `agent-in-podman.sh`. No agent is installed
into the image — the host binary is bind-mounted over the container
path.

`--userns=keep-id` maps the host uid into the container so worktree
edits land on disk owned by the host user (podman, not docker, makes
non-root + host-owned writes coexist). The wrapper bind-mounts the repo
root (worktree + shared `.git`) and, in the default **mount auth** mode,
the agent's config paths (host login / session resume — note this
exposes that provider's credentials to the container). **Token auth**
(`--agent-arg --token-auth`: a dedicated revocable
`CLAUDE_CODE_OAUTH_TOKEN`, no `~/.claude` mount) removes that exposure but
disables resume, and **only claude has it**. pi and claude instead keep
their credential out of the container by default: it is added to each request
outside the agent's reach — by the in-container proxy for pi, by a relay on
the host for claude, whose login keeps refreshing there — and the agent sees a
placeholder (`--inject-auth`; `--agent-arg --mount-auth` reverts). codex, agy
and opencode are mount-auth only. By default egress goes through an in-container allowlisting CONNECT
proxy (`--firewall-proxy`: raw sockets blocked, WebFetch works), whose
connection log goes to a host file under `${TMPDIR:-/tmp}`;
`--agent-arg --firewall` swaps in a default-deny iptables+ipset allowlist,
`--agent-arg --allow-domain=docs.example.com` adds hosts for one task in either
mode, and `--agent-arg --no-firewall` opens the network. Processes in the
container cannot create user namespaces (a seccomp profile derived from
podman's); `--agent-arg --allow-userns` lifts that for one task.

`--agent-arg --memory-seed=/path/to/selected-memory` supplies selected notes
read-only, including under `--history-window`. The agent starts at that
directory's `MEMORY.md` or `_index.md`; new learning goes to the parent for
verification and integration. `harness-cli skill memory-maintenance` describes
the workflow; the [memory viewer](examples/memory-viewer/README.md) audits
entry paths and duplicate candidates for both auto-memory and knowledge wikis.

This is the **OS-layer** half of a two-layer model; the **server-layer**
half is the capability bitmask (**Capabilities and scope** above), which
now closes the control-plane escape path by default — an omitted
`--caps` grants nothing, so a sandboxed task has no control plane to
escape through unless the spawn asked for one. Neither layer
configures the other. Full details, security model, and verification
status are in [`scripts/sandbox/README.md`](scripts/sandbox/README.md).

## TUI

`cmd/harness-tui` is an interactive Bubble Tea frontend that bundles
`ls / cancel / prune / watch / session` (one-shots included)
into one screen.

```bash
bin/harness-tui --server-cid 'ws:HOSTNAME:8539-*' --repo /abs/path/to/repo
```

Layout — one table at a time, full width. `←` / `→` switch between the
runners, tasks, schedules and credentials tables while one has focus; `Tab` /
`Shift-Tab` cycle the shown table → notify → cmdresult → cmdline (the four
tables are one stop). While focus is on notify, cmdresult or cmdline the last-focused table
stays up, and the tasks table is the one at startup. The line above the table
is a tab bar: all four tables in the order `←` / `→` step through, the shown
one bracketed (`Runners [Tasks] Schedules Credentials`). Off the tables the
shown one carries, in place of its brackets, the keys that go back onto it
(`Tasks:Tab*2`, `S-Tab` for Shift-Tab). It
always carries the fleet summary
(`runners N: X idle Y busy …`; idle and busy keep a zero, other statuses
appear when present). The tasks table's `Run` column (a background task's
deadline or end reason) appears only while some listed task has a Run cell.

`o` cycles the tasks table's order: `created` (newest first, the order it
opens in) → `activity` (latest output or end) → `live` (live tasks, then
finished) → `state` (needs you / ready / working / no report / queued /
finished) → `repo`. The last three put a `── label (n) ──` row before each
group, which the cursor skips; the result pane names the mode on each
switch, and in a mode that reorders on every poll the cursor stays on its
task. The creator tree (`T`) is its own order, so `o` does nothing there.
These are the same rules as `ls --order` and the WebUI's order select.

The tasks table holds every task that has not ended and the 100 newest
finished ones, as `ls` does. When older finished tasks are left out, its last
row says how many; `H` lists every finished task (and back). The WebUI says
the same under its task list, with a button for it, and its 「id で開く」
widens the list by itself when the id is not among the listed tasks.

```
 Runners [Tasks] Schedules Credentials | runners 3: 1 idle 2 busy
┌───────────────────────────────────────────────────────┐
│ Status   ID     From  Agent  Act   Repo         About │
│ Queued   9d50   cli   claude ...   /home/foo    ...   │
│ Running  abcd   cli   claude ...   /home/foo    ...   │
│ Detached 3f2a   cli   claude ...   /home/bar    ...   │
└───────────────────────────────────────────────────────┘
┌── Last command output ───────────────────────────────┐
│ started detached: 9d508...                            │
│ [log] 11:06AM INFO ws session started ...             │
└───────────────────────────────────────────────────────┘
> [cmdline]
tab focus · s one-shot · S session · d detail · c cancel · T tree · ? help · q quit
```

The **Schedules** table lists the server-kept cron schedules (`schedule ls`'s
rows, refreshed with the snapshot): `ID` (first 8 hex; `d` shows all 32),
`Cron`, `Next` (in the schedule's zone), `Last` (outcome and age), `Task`,
and, on a wide terminal, `About` (the prompt head), `Agent` and `Repo`. With
the cursor on a schedule, `d` opens its detail — history and wait
statistics — in the popup, `n` fires it now (`schedule run`), and `x` deletes
it after a `y` (any other key keeps it; its task stays). `N` there opens a
"new schedule" form (the Tasks table's `N` is a background session): cron,
zone, repo, the task to bind (empty for a new one, or an id or its prefix),
the prompt and the background fields, one-shot, stream and conversation; `Ctrl+J`
sends it as `schedule new` would be typed, and a refusal keeps the form open
with the reason. Edit is the command line's `schedule edit`. The task detail
popup names the schedule a task is bound to.

The **Credentials** table (the fourth, reached with `←` / `→`; `credential ls`'s
rows, taken from the same snapshot as the tasks table) lists `ID`, `Status`,
`Name`, `Expires`, `Last used` (`unknown` until the credential is next used after
a server restart) and `Caps`, plus `Scope` from a 120-cell terminal. With the
cursor on a row, `d` opens its detail, `x` revokes it after a `y` (any other key
keeps it), `r` puts `credential rekey <id> --ttl ` on the command line and `N`
puts `credential new --ttl ` there — issue and re-key are typed, there is no
form. A generated secret appears once in the cmdresult pane (or goes to
`--out FILE`). `keygen` and `bind` are CLI-only. The tasks table shows a
credential as `Active` with an About text `credential <name|id8> expires <time>`.

The **notify** pane lists one line per notification (the last 200). With focus
on it (`Tab`), `↑` / `↓` select an entry and `Enter` opens it whole in a popup —
time, level, origin, title and the text with its line breaks kept — which `Esc`
closes. A reconnect lists nothing twice: each notification carries the server's
epoch and a sequence number, and one already listed is dropped (a server
restart starts a new epoch, so its notifications are listed). The sequence
number ends each line as `#N` (the popup shows `id: <epoch>#N`), as it does in
`notify-watch` and the WebUI feed, and the hook's JSON carries both — so two
equal lines with different numbers were sent twice, not shown twice.

Keys for orientation — `Tab` cycles focus, `s` the one-shot popup (a
detached `session new --oneshot`), `S` opens
a detachable session, `r`/`R` reattach/resume the selected task (a resume
sends the task's own agent args again), `y` puts that resume on the command
line, its args spelled out as `--agent-arg`s, to edit before Enter, `d`
detail (`Enter` on the task table does nothing: it followed the task log,
which is retired), `c` cancel, `a` re-grant caps/scope, `i`
who holds which capability (`caps audit`), `w`/`W` arm a watcher on the
selected task, picking what to wake on — output quiet, the hooks' lifecycle,
the program's status, any of them, or the next progress line (`W` fires as an
operator notification), `X` empties its
progress line, `D` gives it X11 (see X11 forwarding), `I` the armed watchers
(await-idle and await-progress, each with its condition), `V` the overview, `G` git, `F` files,
`q` quit. **The authoritative list is the TUI itself**:
the footer shows the keys that work in the focused pane and `?` shows
everything — both render from the same table the dispatcher uses
(`tui/keys.go`, test-enforced), so unlike a README table they cannot go
stale.

The cmdline accepts `session {new,attach,ls,kill}
/ session await-idle [ls,kill] / await-progress [ls,kill] / session stream attach / file {ls,push,pull,delete} / git / exec
/ record {ls,get,rm,keep,on,off} / schedule {new,ls,show,edit,run,rm} / credential {new,rekey,ls,revoke} / transcript {ls,get}
/ forward {ls,kill,tap} / conns
/ grid / overview / caps / scope
/ caps set / caps set-parent / caps audit / caps reach / caps what-if / workspace {save,apply,detach,ls,show,rm} / workspace forward {add,rm}
/ server {dial-runner,log} / runner {enroll,keys,unenroll,kick,log} / runner dial {add,ls,rm} / ssh-gateway / cancel / prune / repo / display / clear / help / quit`.
`exec <task-id> [--] <cmd>...` runs a command in that task's worktree and prints
its output into the cmdresult pane, stdout marked `1|` and stderr `2|`;
`exec ls` / `exec kill <exec-id>` / `exec tap <exec-id>` list, stop and watch
the running ones; `t` on the execs modal (`e`) taps the selected row.
`record get` and `transcript get` there need `-o FILE`.
`ssh-gateway [start [bind:port] | stop]` hosts the SSH front door from the TUI
itself (see **SSH gateway**); with no argument it reports the address it is
listening on, or that it is not running. It dies with the TUI, and with the
server connection — a reconnect does not bring it back, `ssh-gateway start`
does.
`conns` opens the connections modal — the same overlay `C` opens — and
`conns --trsf [--runner CID] [--watch DUR]` opens it on the transport reading
instead (see **Reading a connection's transport state**); `t` toggles between
the two inside it. `--json` is CLI-only there: this surface answers with a
live view and has nothing to pipe a dump into.
`overview` opens the overview overlay — the same as `V` — with the CLI's
sections. ↑↓ select a row and Enter opens it where the TUI shows it (a task is
selected in the tasks table, a topic opens the board modal on it, a host the
runners table, a forward the forwards modal); Esc closes. While open it re-reads
conns, forwards and the board every 5 s.
`session new --stream -d` opens an event-stream session (detached only in
the TUI — there is no terminal to splice); `session stream attach <id>`
opens the chat on it, the same view `r` opens. `caps NAMES`
/ `scope SPEC` set the session-default authority for subsequent spawns
(no argument opens the selection picker); per-spawn `--caps` / `--scope`
override it, and on a resume re-grant only what was literally typed.
`session new` supports
`--host NAME | --runner HEX | --ip ADDR` for runner-pinning (mutually
exclusive), plus `--detach` to spawn-and-exit without splicing the
local terminal. `grid` opens the live session viewer over a chosen set:
bare for every live session (the `g` key), `grid <id>...` for exactly
those, `grid --under <id>` for one task's working set — its subtree plus
whatever its own scope names individually (`z`) — and `--descendants` to
leave that task itself out, for when it is already on screen in another
terminal (`Z`). Use `harness-cli prune-local` for local-only worktree
cleanup; the TUI's `prune` command is server-only. slog output
(transport / pubsub / etc.) is folded into the cmdresult pane with a
`[log]` prefix so it never scribbles over the alt screen.

## Workspace config

Starting a client — and every reconnect after a drop — otherwise repeats the
same steps by hand: pass the connection flags, bring the long-lived task back if
it died, re-establish its port forwards one spec at a time, and reopen the grid.
The forwards are not optional work after a reconnect: a forward's lifetime is
the lifetime of the client connection holding its control stream, so a client
that goes away takes every forward with it.

A **workspace** is a named set of those values in `.harness/config`. Both
`harness-tui` and `harness-cli` read it; the TUI is what applies one.

```
# .harness/config   (gitignored — it holds a LAN server-cid and local paths)

[workspace default]
server-cid = ws:HOSTNAME:8539-*
repo       = /abs/path/to/repo
grid       = --under 3f2a9c…            # the `grid` command's arguments, verbatim
ssh-gateway = 127.0.0.1:2222            # empty value = its default bind; no key = don't touch it

[workspace default task 3f2a9c…]
resume  = continue                      # no (default) | continue (r/u) | fresh (R/U)
runner  = assigned                      # assigned (r/R, default) | any (u/U)
forward = -L 3000:127.0.0.1:3000
forward = -R 8080:127.0.0.1:8080
```

The file is resolved as `--config <path>` → `HARNESS_CONFIG` →
`./.harness/config` (current directory only; the search does not walk up). An
explicitly named file that is missing is an error; a missing default is silent.
**It is not read at all when `HARNESS_AUTH_TICKET` is set** — the sandbox
wrapper forwards environment by `HARNESS_*` prefix, so an in-task agent must
never pick up an operator's workspace.

An unknown key, header or enum value is a parse error rather than a skipped
line, so a typo'd `fowardd` cannot silently establish nothing. `forward` and
`grid` values are handed to the same parsers `harness-cli forward` and the
`grid` command use, so the config can never accept a spelling the command line
rejects. There is no key for the operator secret: it keeps its two existing
homes.

Nothing here is a wire change. Both forward directions terminate in a client
process, so a declaration held server-side could never enact itself — which is
why this is a client-side file.

```bash
bin/harness-tui --workspace default          # applies on start and every reconnect
```

Inside the TUI, `workspace apply [name]` re-applies on demand, `workspace save
<name>` writes the current state back, and `workspace ls` / `show [name]`
inspect the file. **The TUI re-reads the file at every workspace operation**,
so a hand edit takes effect on the next `apply` without a restart, and a TUI
write never overwrites it with the copy read at start. A file left unparsable
refuses that one operation and leaves the installed workspace as it was; only
the start-up parse error is fatal.

**Keeping one forward is one keystroke.** In the forwards pane (`f`), `w` keeps
the selected forward in the installed workspace, or drops it; the `ws` column
says `kept` or `-` for every row, read from the file. In the start modal (`p` /
`b`), Tab toggles "keep in workspace <name>", written only once the forward has
registered, so a typo or a bind failure never reaches the file. Both write the
long form a save writes. Keeping marks the running forward as the workspace's
(so `workspace detach --stop` stops it); dropping it does not stop it — `x`
does that — and releases it. A forward held by
another process (a `harness-cli forward` in another terminal) is written
anyway, and the line says the next apply here will try to bind it too.
`workspace forward add|rm <name> <task-id> -L <spec> [-R <spec>]…` is the same
edit on the command line, on both the CLI and the TUI. It edits the file and
nothing else. A missing task block is created as `resume = continue`; a
workspace not in the file is refused — `workspace save` creates one. Comments
written inside a workspace's own lines are not kept by any write; lines outside
it are.

**`workspace detach` takes the workspace back off.** An applied workspace stays
installed and re-applies on every reconnect; detach stops that and leaves
everything running, because stopping to MANAGE something is not the same as
tearing it down — an operator typing it should not lose the tunnels they are
working through. `workspace detach --stop` is the other one: it also stops the
forwards this workspace started (never a hand-started one) and the gateway, if
the workspace declared one. Neither form touches a resumed session — a resume
has no inverse, and ending the session is a much larger action than undoing an
apply. Before this the only way out was `workspace rm`, which uninstalls as a
side effect of deleting what you wrote down.

An apply **reconciles** the ssh gateway the same way it reconciles forwards: no
key means leave it alone, a declared address with nothing running starts one,
and a gateway running somewhere else is stopped and restarted where the file
says. From the CLI:

`workspace rm <name>` deletes one workspace — its own lines only; other
workspaces and every comment stay as they were.

```bash
bin/harness-cli workspace save <name> [--task <32-hex>] [--repo PATH]
bin/harness-cli workspace rm <name>
bin/harness-cli workspace ls
bin/harness-cli workspace show [<name>]
bin/harness-cli workspace forward add <name> <task-id> -L 3000   # declare one; starts nothing
bin/harness-cli workspace forward rm  <name> <task-id> -L 3000   # drop one; stops nothing
bin/harness-cli --workspace default ls       # server-cid / ws-path / repo only
```

The CLI has no picker — nothing to draw it on — so its `save` records every task
the registry reports a forward for, or just the one `--task` names. It only
ADDS: a declared forward that is not running is kept, because the registry
reports presence and never absence, and a forward down at the moment of the
save is still wanted. `workspace forward rm` is how one is dropped.

Saving is how the file gets written — no task id or forward spec is meant to be
typed by hand. In the TUI, `workspace save <name>` opens a **picker**: every
live session, every task the workspace already declares (still listed when it is
no longer running, so dropping one is a decision rather than a side effect),
every task that could be resumed — a finished one is exactly what `resume` is
for, so those are offered unticked, most recent first — and any task that only
has a forward. Space includes or excludes a task, `r` cycles
its `resume` (no / continue / fresh), `u` its `runner` (assigned / any), `f`
edits that task's `forward` lines (comma-separated, parsed by the same parser
`harness-cli forward` uses, so the picker cannot write a spec the command line
would reject), `g` cycles the `grid` line (keep / this session's selection /
none), `a`/`n` tick all or none, Enter writes and Esc cancels.

The grid is chosen HERE rather than read from whether the grid is open, because
it cannot be: the grid is a full-screen overlay that intercepts every key, so
the command line is unreachable while it is up and the grid is always closed by
the time a save runs. Likewise `f` exists because a workspace's forwards were
otherwise real-time only — the list came from the registry, so declaring a
forward for a task that is not running meant editing the file. Which tasks belong in a
workspace is a statement, not something a rule can infer from what happens to be
running — `workspace save <name> --all` takes every live session without asking,
for when pressing Enter is the only thing the picker would do.

A save **merges**: task blocks it did not list are left alone. The picker writes
what it shows — a `resume` / `runner` you cycled is written, and an unticked row
drops its block — and it starts from what the file already says, forwards
included: a declared forward that is not running is still on its row, and a
running one the block does not declare shows as `+N running, not kept` (`w` in
the forwards pane adds it). If the workspace changed on disk while the picker
was open, Enter refuses and writes nothing; reopen `workspace save`. The CLI
save and `--all` decide nothing per task: they never drop a block and never
overwrite an existing block's `resume` / `runner`.

Both save paths read the server-side forward registry and write every forward
whose client endpoint is an OS socket, skipping the in-process ones with a
count: those bind nothing locally, so no `-L`/`-R` line describes them. Reading the registry means a save also captures a
forward established from a `harness-cli forward` in another terminal — and that
the next apply will then contend for that port with the process still holding
it, reported as an ordinary bind conflict.

Applying **reconciles** rather than restarts. A declared forward already running
is left alone and a missing one is started. One the workspace started (or
kept) that the file no longer declares is **released, not stopped**: it keeps
running, stops being the workspace's, and the apply says `no longer declared;
left running (x stops it)` — so removing a line means "do not bring it back"
whether the TUI, `workspace forward rm` from the CLI or an editor removed it.
Stopping is `x`, `forward kill`, or `workspace detach --stop`. Forwards the
operator started by hand are never stopped, and one with the same
forward as a declaration counts as running it rather than being bound twice.
Forwards are compared by what they parse to, not how they are spelled, so
`-L 3000` and `-L 127.0.0.1:3000:127.0.0.1:3000` are one forward. That is what makes
`workspace apply` the recovery from a port conflict — freeing the port and
re-applying starts only the forward that failed, leaving the ones that were
working connected. A failed forward is not retried automatically and does not
fall back to another local port; it reports one line and the apply continues to
the next item.

The resume brings a task back **detached** — nothing takes over the terminal;
the grid is what restores the screen. It fires on start, on reconnect and on
`workspace apply` alike, but only for a task the snapshot shows in a terminal
state. A network blip leaves the task alive, so it cannot spawn anything there;
a server restart marks an interrupted task Failed, which is exactly the case it
exists for. One consequence worth expecting: a session ended on purpose exits 0,
which is Succeeded, so the next apply resumes it — `resume = no`, or dropping
the task block, is the answer.

The WebUI has no workspace: a browser has no file to read, and it cannot listen,
so `-L` has no equivalent there (its analogue is the preview pin, which binds
nothing locally).

## WebUI

`cmd/harness-webui-wasm` compiles to WASM (`make webui-build`) and is
embedded into the server binary via `webui.FS` (an `embed.FS`). When
`harness-server` is running with a WebSocket listener (default
`--listen host:port`), it serves the WebUI itself at:

- `GET /` — `index.html` (Bubble-Tea-like list of runners / tasks)
- `GET /static/*` — JS / WASM / xterm assets
- `GET /ws` — the WebSocket endpoint the WASM client dials over
  `objproto`

So pointing a browser at `http://server-host:port/` (`https://` when the
server has `--tls-cert`) gives you the
same spawn / list / cancel / interactive surface as the CLI and TUI,
plus a **Host pin** dropdown for routing to a specific runner by
hostname. The xterm-based interactive view splices the runner's PTY
into the browser tab the same way the TUI does into its terminal.

The page is organised into tabs (概要 / 端末 / タスク / ファイル / 通知). A
reload returns to the tab last shown in this browser (kept in `localStorage`;
タスク when none is kept, it names no tab, or storage is blocked):

- **Overview** (概要, leftmost) — the `overview` sections, refreshed with the
  snapshot poll while the tab is shown. Tapping a row opens it where the page
  shows it: a task its action dialog, a topic the Board tab on that topic, a
  host the タスク tab scrolled to Runners, a forward the 接続 tab. `overview`
  on the command line shows the tab.
- **Tasks** — runners + task list (ordered by the select beside the
  Active / Finished / All chips: 最近の動き, the default, 作成順,
  動いているもの優先, 状態ごと or リポジトリごと — the last three under group
  headers, by the same rules as `ls --order`; the choice is kept in this
  browser), an **id で開く** field beside the filter (a full id or a unique
  prefix, e.g. pasted from a sheet's Copy id, opens a dialog with that task's
  Reattach / resumes, which stays put while the list re-sorts), the creator
  tree (🌳) with the capability audit folded under it (権限の棚卸し), the
  **新規作成** form, and a command line.
  - 新規作成 has one tab per action — **interactive**, **one-shot**,
    **background**, **schedule** — and its button names the tab's action
    (session を開く / one-shot を実行 / background で投入 / schedule を作る);
    a tab shows only the fields it reads, and fields of other tabs are never
    sent. The authority (`--caps` chips, scope, delegation, spawn limits)
    folds under a one-line 権限 summary, the PTY record under 録画など. It
    creates only: a resume is the task sheet's.
  - A finished task's sheet keeps its one-click Resume buttons (assigned /
    any runner, with or without the conversation) and adds **▶ Resume…**: a
    dialog with the mode, runner, conversation, agent, args, a prompt, a
    background run's conditions, and an authority override that re-grants
    caps and scope only while it is open. A background task offers only
    Resume… (its resume needs a prompt and a deadline).
  - The command line spawns with `session new`, the CLI's flags except
    `--x11` / `--x11-display` (a browser has no local X server). A flag not
    typed takes 新規作成's value: the repo, host and agent dropdowns, the
    agent args, and the caps / scope / delegation / limit panel; its prompt,
    background, record, PTY, one-shot and stream fields are not taken. Only a
    typed `--resume` resumes, and on a resume a typed `--caps` re-grants the
    caps, and a typed `--scope` and/or `--scope-for` re-grants the scope with
    exactly the overrides typed (the two travel together, as on the CLI);
    nothing is filled in from the panel, and nothing untyped is re-granted. The open goes the way 新規作成's button opens: without `-d`
    it attaches the terminal (`--stream` opens the chat), `-d` starts it
    detached at 40x120 unless `--rows` / `--cols` say otherwise,
    `--background` queues it, and an ambiguous runner opens the runner picker.
- **Files** — a per-task worktree browser: navigate directories, push
  (upload a local file), pull (download), delete, and **Preview** a
  selected file in a modal. `.html` files render in a **sandboxed
  `<iframe>`** (`sandbox` with no `allow-same-origin` / scripts) with a
  *View source* toggle to flip between the rendered page and its text.
- **Notifications** — the live notification feed (ring backlog + live; line
  breaks kept, and a reconnect lists nothing twice, as in the TUI), plus a
  form to post one by hand (level / title / body, the body up to 4000
  characters). A toast shows the first few lines; the feed holds the whole
  text.
- **Connections** — the radial topology (desktop) or grouped list
  (mobile), the port-forward, running-exec and armed watcher (await-idle /
  await-progress, each with its condition) lists, Raw connect, and a
  collapsed **trsf — transport state** panel: the same connections'
  cwnd / srtt / loss and where each run loop's time goes, with its own
  target and interval pickers. It is read only while expanded, so a
  collapsed one costs the server nothing. See **Reading a connection's
  transport state**.
- **Terminal** — the interactive PTY view with on-screen key helpers.

UDP-only servers (when `--listen` is empty and only `--udp-listen` is
configured) **do not serve the WebUI** — there is no HTTP listener.
Run WS+UDP dualstack if you want both.

- **No auto-commit.** The runner creates a worktree under
  `<repo>/.harness-worktrees/<task-id>/` and leaves any changes
  uncommitted. You inspect them yourself; `harness-cli prune-local`
  removes old worktrees with `git worktree remove --force`, and
  `harness-cli prune` asks the server to forget terminal task records
  and their PTY records (files under `<data-dir>/logs/` from before the
  task log was retired are left alone). The server can auto-prune via
  `harness-server --task-retain=DUR` (e.g. `--task-retain=720h`).
- **A DELIBERATE server restart keeps its tasks; a crash does not.** Before
  going down on a signal or its `--shutdown-file` sentinel, the server asks
  every runner to keep its children alive, records what each one agreed to,
  and re-adopts them when the runners reconnect — so `scripts/restart.py
  harness-server` no longer kills every live session. A held task reads
  `held` in `ls`, with `held_until` in `--json`, and an interactive one comes
  back `detached` with its SCREEN and PTY size intact — the server captures
  both at hold time and restores them into the rebuilt session, so a reattach
  shows what was on the terminal before the restart with the output produced
  during the gap painted on top.
  The window is `--hold-window` (default `90s`) and the wait for each runner's
  answer is `--hold-ack-timeout` (default `1.5s`); `--hold-window=0` restores
  the old behaviour. For a FULL stop rather than a restart, `scripts/server.py
  down --no-hold` holds nothing — otherwise the children sit out the whole
  window waiting for a successor that is not coming, and are then killed
  anyway. It works by writing a marker into the shutdown sentinel rather than
  by a flag, because the hold is run by the process being stopped: a value
  typed at stop time cannot reach it through argv. **A crash recovers nothing**, on purpose: the hold is
  entered only by an explicit instruction, so there is no path by which a
  server that died can leave children believing somebody is coming back.
  Runners kill any child the restarted server does not re-adopt, and kill
  everything they are holding if the window passes with no server. Design:
  `docs/superpowers/specs/2026-09-10-task-hold-across-server-restart-design.md`.
- **No sandbox between agent and host *by default*.** Spawned agents run
  with user-level filesystem and network access — the worktree is the
  CWD, not a chroot. Single-user dogfood deployments only; do not point
  the broker at networks you do not control. See the trust model section
  in `runner/agentskills/harness-cli/SKILL.md`. An **opt-in** rootless
  podman confinement is available via the `--agent-bin` seam — see
  **Sandboxing** below.
- **Agent CLI integration is argv-template based.** The runner spawns
  `claude` by default and its default templates target Claude Code
  (`{args} -p {prompt}`, `{args} --continue -p {prompt}`, `{args}` and
  `{args} --continue`). Non-Claude agents can use `--agent-bin`,
  `--agent-oneshot-argv`, `--agent-resume-oneshot-argv`,
  `--agent-interactive-argv` and `--agent-resume-interactive-argv` to map
  the harness's one-shot (`session new --oneshot`), interactive and resume
  launches onto their own CLI surface — one template
  per launch mode, so every mode a profile can be launched in is one the
  profile can describe. `--agent-interactive-argv` defaults to the bare
  binary (`{args}`), which is what claude / codex / agy / a shell all
  want; set it for an agent whose interactive entry point needs a
  subcommand, and the runner then also requires
  `--agent-resume-interactive-argv` so the resume open cannot silently
  drop that subcommand. `--no-worktree --agent-bin
  {bash,cmd.exe,powershell.exe}` is also a supported pattern for
  generic-process sandbox slots.

## Testing

```bash
# Unit tests across the whole module
go test ./...

# With race detector
go test ./... -race

# Integration smoke (uses testdata/fake-claude.sh)
go test -tags integration ./integration/... -v
```

## Layout

The transport stack — `objproto` (encrypted secure session, ECDH +
AES-GCM), `trsf` (QUIC-like stream multiplexer; flow / congestion /
MTU) and `transport` (WebSocket adapter, incl. WASM build) — lives in
the companion module
[github.com/on-keyday/objtrsf](https://github.com/on-keyday/objtrsf).

```
appwire/              bgn-generated app-layer wire types (AppKind payload ids,
                      PSK auth status) carried over the objtrsf transport
peer/                 Conn + Dial + bidi stream lookup on top of objproto
exec/                 PTY plumbing for interactive sessions (frame mux, stream splice)
pubsub/               topic broker for status fanout
agentboard/           topic broker for agent-to-agent messaging
runner/protocol/      bgn-generated wire schema for control / status messages
topics/               topic name constants
authority/            what a scope covers: scope types, target sets, attenuation and
                      the cascade clamp — the one implementation the server enforces
                      with and the CLI / TUI / WebUI read with
server/               harness server: registry / taskstore / scheduler / WAL / recordstore /
                      pubsub + agentboard wiring
runner/               harness runner: worktree manager / claude exec / connect loop /
                      agent env injection / settings.json + skills materialisation
runner/agentskills/   embedded skill files (e.g. harness-cli SKILL.md) the runner
                      writes into each worktree's .claude/skills/; also the
                      directory to hand --agentskills-dir for hot-reload
cli/                  harness client library
cli/agent/            harness-cli `agent ...` subcommands (broker IO from agent side)
tui/                  Bubble Tea TUI components and event loop
webui/                in-browser WebUI (HTML + WASM client)
cmd/
  harness-server/       server binary
  agent-runner/         runner binary
  harness-cli/          CLI binary (user + agent)
  harness-tui/          TUI binary
  harness-webui-wasm/   WASM build target served by harness-server
  harness-stream-adapter/ event-stream adapter: runs an agent behind the neutral
                      NDJSON protocol (runner/streamagent); named per profile via
                      --agent-stream-adapter
scripts/              {runner,server,restart}.{py,sh} daemon lifecycle helpers (sh
                      is a thin shim over py); daemon.py + bootstrap.py provide
                      the cross-platform up/down/respawn primitives via psutil.
                      runner-autostart.py wraps register/unregister of systemd
                      user units (Linux) / Task Scheduler tasks (Windows) for
                      boot/login persistence. build_and_restart_all.py rebuilds
                      and restarts every alive runner, self last.
scripts/sandbox/      opt-in rootless-podman confinement kit for spawned claude
                      (Containerfile + agent-in-podman.sh wrapper + egress
                      firewall / CONNECT-proxy); plugs in via --agent-bin
scripts/netem-lab/    rootless netns + netem lab: a shaped WAN path (delay, loss,
                      a bottleneck queue, small MTU, NAT) between server and
                      runner on one machine, for exercising the transport
examples/             standalone samples — notify-hooks/ relays a --notify-hook
                      to a Discord webhook; memory-viewer/ is a browser viewer
                      for Claude's auto-memory that drives harness-cli the way
                      an outside tool has to (see its README)
testdata/             fake-claude.sh used by tests
integration/          end-to-end smoke test (build tag: integration)
docs/superpowers/     specs/ and plans/ for design history
```

## License

MIT — see [`LICENSE`](LICENSE). Copyright (c) 2026 on-keyday.

The in-browser WebUI vendors third-party assets under `webui/static/`
(xterm.js + `addon-fit.js` / `xterm.css`, MIT; `wasm_exec.js` from the Go
distribution, BSD-3-Clause). Their license texts and copyright notices are
reproduced in [`THIRD-PARTY-NOTICES.md`](THIRD-PARTY-NOTICES.md).
