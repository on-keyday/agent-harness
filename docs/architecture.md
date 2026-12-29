# Architecture and Operating Modes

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
      `session new --oneshot` ([CLI Workflows](cli-workflows.md)).
    - Progress: `progress` (a task sets its own one-line status;
      `--clear --task <id>` empties another's, gated on `cancel`) and
      `await-progress` (fire on its next write); see [CLI Workflows](cli-workflows.md).
    - Interactive: `session {new,attach,ls,kill}` (see [CLI Workflows](cli-workflows.md)).
    - File transfer: `file ls`, `file push`, `file pull`, `file delete`
      against a task's worktree (recursive variants via `-r`, force
      overwrite via `-f`; paths are confined to the worktree root).
    - Port forwarding: `forward <task-id> -L 3000` or
      `-L [bind:]lport:rhost:rport` (SSH `-L` style — the runner dials
      `rhost:rport`, bytes relayed over the same transport; a bare port
      is shorthand for `port:127.0.0.1:port`, and `-R` takes the same
      one; `-L` repeatable, foreground until Ctrl-C). The runner's end is
      where the task's agent runs, inside its container for a sandboxed
      task; `--host` puts it on the runner's host. A trailing `/udp`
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
      stdin, stdout and stderr, live. See [Running a command in a task's worktree](exec-ssh-x11.md#running-a-command-in-a-tasks-worktree).
    - SSH front door: `ssh-gateway [--listen 127.0.0.1:2222]` serves ssh,
      so `ssh -p 2222 <32-hex-task-id>@127.0.0.1` attaches to that session
      from any ssh client — an `~/.ssh/config` alias, tmux, mosh, a script
      — with no harness binary on that host. See [SSH gateway](exec-ssh-x11.md#ssh-gateway).
    - Connections: `conns` snapshots the live connections (`-f` streams
      `conns.status` events, `--json` emits JSON lines). `conns --trsf`
      answers a different question about the same rows — what each
      connection's transport is doing (cwnd, srtt, in-flight, loss) and
      where its run loop's time goes (`BLOCK%`, `WAIT`) — with
      `--runner <cid>` asking a runner about its OWN transport and
      `--watch 200ms` re-reading to report the DELTA. Several of those
      counters mean nothing as a single sample, so all three surfaces
      carry the reading: see [Reading a connection's transport state](operations.md#reading-a-connections-transport-state).
    - Overview: `overview` prints one summary in five sections — needs you,
      tasks (counts per state group), hosts (runners by hostname, slot count,
      operator clients), forwards, board (topics with message count, age and
      the newest message's first line, escaped) — each a count and at most 3
      rows; `--json` emits the structure. A section whose read fails prints
      its error and the others still print; without `board_observe` the board
      is not read, and its line says it needs the bit (`--json`:
      `board_withheld`). The TUI (`V`) and the
      WebUI (概要 tab) show the same sections.
    - Topology: `topology` prints where things run — the server, each machine
      with its OS and active / max tasks, its runners, their live tasks — and
      how each machine is reached: the transport, `←` when the runner dialed or
      `→` when the server side did, the address (`addr=`: the one the server
      sees, or the dial record's for a relayed runner), and the runner that
      relays it, under whose machine it hangs. The cli, tui, webui and
      credential connections follow, by address: an address is not a machine
      (NAT, proxies), so they are not tied to the machines. `--json` emits the structure; the TUI (`#`) and the new
      WebUI page (機械) draw it. A machine is the runners reporting one hostname
      and OS; when they use several enrolled keys the line says it may be several
      machines. A VM is a machine of its own, not tied to its host, and a
      machine without a runner is not shown. What the listing does not hold is
      said to be unknown, never drawn as a direct connection: `?` for the
      transport and address of a one-shot `server dial-runner --via`, a relay that is not in
      the list or not shown to you. Whether a runner's agents reach the server
      through it is inferred from which end dialed, and marked so.
    - Agent runtime (called from inside agent sessions):
      `agent {send | wait | inbox | read | thread | retained | retract
      | purge | dispatch | subscribe | unsubscribe | topics
      | subscriptions | contacts | archives}`. See `runner/agentskills/harness-cli/SKILL.md`
      for conventions.
    - Credentials: `credential {keygen,new,bind,rekey,ls,revoke}` and the
      global `--credential-file` — a principal for an external script that
      outlives any agent process (see [Credential tasks](credentials.md)).
    - Workspace config: `workspace {save,ls,show,rm}` and `workspace forward
      {add,rm}` read and write `.harness/config`, and the global `--config` /
      `--workspace` add a
      third resolution tier below flag and env for `server-cid` /
      `ws-path` / `repo`. See [Workspace config](workspace-config.md).
    - Capabilities: `session new` takes
      `--caps NAMES` to grant a spawned task a restricted capability set
      (`caps_child = caps_parent ∩ delegate_parent ∩ requested`,
      server-enforced), `--scope SPEC` to bound WHICH tasks those
      capabilities may target (omitted `--caps` = **none**: authority is
      granted, never inherited), and `--delegate-caps` / `--delegate-scope`
      for what the new task may in turn hand to ITS children (default:
      nothing); `caps` lists the grantable names and scope forms, and
      `caps set` re-grants all of it on a live task. See [Capabilities and scope](capabilities.md).
  - `cmd/harness-tui`: Bubble Tea interactive frontend (see [TUI](tui.md));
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
connection can be replayed on another. A client also says which program it is
(cli, tui, webui). That is its own word: it is shown and kept in histories
(`conns` prints `agent/cli`, `credential/webui`), and no permission rests on it.

- **A runner** signs with its own Ed25519 key, which the server must have
  enrolled (see [Runner enrollment](operations.md#runner-enrollment)).
- **An in-task agent** proves the per-task ticket the runner handed it
  (`HARNESS_AUTH_TICKET`) without sending it.
- **A credential** (an external script, see [Credential tasks](credentials.md)) signs with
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

The data dir belongs to the OS user the server runs as: the server makes it
`0700` and its files `0600`, also those an older server left readable by others.
That includes `server-key.pub`, so copy it out for a runner that runs as another
user. The data dir itself, and `board/` and `records/` in it, may be symlinks to
another disk; any other symlink that leads out of the directory it is in is
refused. A file named by a flag (`--operator-psk-file`, `--server-key-file`) is
not subject to this.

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
A host name in a ConnectionID is resolved to an IP address before the dial.
For a server behind a front that routes by host name or path (a reverse proxy,
a tunnel), `harness-cli` and `harness-tui` also take a URL,
`wss://harness.example/ws`: the name goes out as SNI and `Host`, and the URL's
path is used instead of `--ws-path`. `agent-runner --server-cid` takes no URL,
because it hands the address it connected on to its agents.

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


## Operating modes

By default the runner creates a `git worktree` per task under
`<repo>/.harness-worktrees/<task-id>/` and runs the agent in that
isolated checkout. Two flags adjust this for every root of a `--roots`
runner; a roots file (`--roots-file`) sets the same two things per root
instead — see [Runner roots](operations.md#runner-roots). A task's mode is
recorded at its first run and kept; an opener holding `worktree_mode` may
choose it (`--worktree` / `--no-worktree`, `--inject` / `--no-inject`).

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

However these resolve, the runner declares each root's worktree mode and
injection in its `RunnerHello`. The server records the task's own at its
first run (its root's, or the opener's choice), so whether a task was
injected is visible per task as the `+skills` suffix on the
`agent=` column in `ls`, the TUI Agent column and its `d` detail popup,
and the WebUI task rows — plus a per-task `skills_injected` bool in
`ls --json` / `session ls`. It rides on the task rather than being
joined from the RUNNERS section because a caller without `runner_view` is
served no runners at all, and an agent judging whether a peer
follows the agentboard conventions is the main reader. Two limits worth
knowing: it is a *declaration* of the task's setting (the injection write
itself is warn-only), and a task with no runner yet carries no marker —
absent is "unknown", not "bare agent". A runner row carries no `+skills`:
whether a task gets the skills is its root's setting, so `ls` (and the TUI
and WebUI) mark each root — `[skills]` (injects), `[no-worktree]`,
`[no-worktree+skills]`, or no mark for a worktree root that does not inject.
A runner from before per-root modes gets its runner-wide flag on every root.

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


## Key behaviors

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
  podman confinement is available via the `--agent-bin` seam — see [`scripts/sandbox/README.md`](../scripts/sandbox/README.md).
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
  drop that subcommand. An agent whose TUI takes no first turn in argv
  (kiro-cli) sets `--agent-interactive-prompt typed`: the runner types the
  session's initial prompt into the terminal once the agent turns
  bracketed paste on, and its interactive templates carry no `{prompt}`.
  `--no-worktree --agent-bin
  {bash,cmd.exe,powershell.exe}` is also a supported pattern for
  generic-process sandbox slots.
