# agent-harness

Parallel coding-agent harness — task dispatcher with multi-agent
messaging.

A system for running multiple coding-agent CLIs in parallel against one or
more git repos. Start agent sessions from a CLI / TUI / WebUI, attach
interactively to running agents, and let agents talk to each other over
a per-task broker. The runner launches Claude Code unless told otherwise;
`scripts/agent_presets.py` carries presets for `claude`, `codex`, `agy`,
`opencode`, `pi`, `kiro` and a plain shell, and any other CLI can be mapped onto
the launch modes with the `--agent-*-argv` templates (see
[Architecture and Operating Modes](docs/architecture.md#key-behaviors)).

> **⚠️ Toy / dogfood scope.** This is a single-developer personal tool,
> published as-is. It is **not** production-hardened. In particular the
> custom transport stack (`objproto` ECDH + AES-GCM, the `trsf` stream
> multiplexer, PSK pre-auth, congestion control — maintained in the
> companion module
> [objtrsf](https://github.com/on-keyday/objtrsf)) is deliberately
> toy-scope: it exists to learn and to dogfood, not to be a vetted
> security boundary. The server is a **trusted hub** that handles file
> contents, PTY streams and records, agent transcripts and port-forward
> bytes in plaintext (`--route forwarded|direct` keeps file contents and
> port-forward bytes from it, nothing else);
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

- **Server** (`cmd/harness-server`): hub listening on WebSocket (and/or UDP
  via `--udp-listen`). Places sessions on runners by repo affinity, persists
  task state via JSONL WAL, hosts `pubsub` (status fanout) and `agentboard`
  (agent-to-agent messaging), and serves the WASM WebUI on the HTTP listener.
- **Runner** (`cmd/agent-runner`): worker bound to allowed repo `--roots`
  with `--max-tasks` concurrency. Creates per-task `git worktree` checkouts,
  runs agents in a PTY or behind `harness-stream-adapter`, reads their
  transcripts through `harness-transcript`, and injects `HARNESS_*` env vars
  plus skills for agentboard access.
- **Clients**: `harness-cli` (control, sessions, file transfer, port
  forwarding, `exec`, SSH gateway, notifications, schedules, issues, credentials),
  `harness-tui` (Bubble Tea interactive frontend), and `harness-webui-wasm`
  (in-browser WASM frontend).
- **Transport & Auth**: `objproto` (ECDH + AES-128-GCM) + `trsf` stream
  multiplexer over WebSocket (`ws:` / `wss:`) or UDP (`udp:`). Runners
  authenticate with enrolled Ed25519 keys, in-task agents with per-task
  tickets, external scripts with credential keys, and operator surfaces with
  the operator secret (`--operator-psk` / `<data-dir>/operator-psk`).

See [docs/architecture.md](docs/architecture.md) for the full architecture,
authentication model, operating modes (`--no-worktree`, `--agentskills-dir`),
and design notes (no auto-commit, task hold across restart, argv templates).

## Quick start

The server and the runner are **long-lived daemons**: start them once, leave them
up, and send every task to the same pair. Do not start and stop them per task;
stopping the runner ends every agent on it. (Coding agents asked to set this up:
follow [`.claude/skills/harness-setup/SKILL.md`](.claude/skills/harness-setup/SKILL.md).)

The layout it is built around is a fleet: one server that is always on, and one
runner on each machine that has repositories to work in — Linux and Windows,
desktops, VMs and cloud hosts. One runner serves many repositories, many tasks at
once and several agent CLIs, so a machine does not need a second. A runner that
cannot reach the server is dialed by it, or reached through another runner
([how](docs/operations.md#dial-records-runner-kick-and-runner-drain)).
Clients (CLI, TUI, WebUI) connect from wherever you happen to be. Work is mostly
interactive sessions that stay open: you start one at a desk, close the terminal,
and pick it up from another machine or a phone's browser, while agents message
each other, and [issues](docs/issues.md) and [schedules](docs/schedules.md) start
sessions with no client connected. All of that assumes the server and runners
stay up.

If you work on one machine only, you need none of the multi-machine setup:
`scripts/local-harness.py` puts both on it, and the next section is all there is
to do.

### Everyday use on one machine

`scripts/local-harness.py up` builds, starts a loopback server and runner in the
background, enrolls this host's runner key, and stores state under
`.harness-local/`:

```bash
scripts/local-harness.py up
eval "$(scripts/local-harness.py env)"    # in each shell that uses harness-cli
bin/harness-cli ls                        # the server, the runner and its roots
```

The first `up` writes the runner's **roots file**,
`.harness-local/local/roots.json`, with this checkout as the only root. You can
open your first session on it as it is, and ask the agent there about the harness.
Add your own repositories beside it when you want them; the running runner rereads
the file within seconds, with no restart
([Runner roots](docs/operations.md#runner-roots)):

```json
{"max_tasks": 4, "roots": [{"path": "/abs/path/to/agent-harness"}, {"path": "/abs/path/to/repo"}]}
```

Then open an agent session inside the harness and work from there:

```bash
bin/harness-cli session new --repo /abs/path/to/repo --caps spawn,resume,exec_cowrite,notify \
  --agent-arg --permission-mode --agent-arg auto
```

`--caps` lets it start and drive workers of its own; without the flag it gets no
capabilities ([Capabilities](docs/capabilities.md)). `--permission-mode auto` is
claude's auto mode; for another agent pass its own flag the same way. `Ctrl+]`
leaves the session running and gives you your terminal back.

See every session, open new ones and join a running one from the
[TUI](docs/tui.md) or the [WebUI](docs/webui.md):

```bash
bin/harness-tui --repo /abs/path/to/repo
echo "http://127.0.0.1:8539/#psk=$(cat .harness-local/local/operator-psk)"   # open this in a browser; it holds the operator secret
```

Leave both running between tasks. To start them at boot or login, see
[Daemon lifecycle helpers](docs/operations.md#daemon-lifecycle-helpers).

#### Skills to call from a session

The runner gives each session skills for working with the harness. In a claude
session, type the name after a slash, what you want after it, and Enter:

| Type | What it does |
|---|---|
| [`/running-parallel-workers`](runner/agentskills/running-parallel-workers/SKILL.md) | runs several sessions at once, one item each, and brings the decisions to you |
| [`/issue-driven-development`](runner/agentskills/issue-driven-development/SKILL.md) | files problems as issues; your answer to one starts the work |
| [`/scheduled-issue-rounds`](runner/agentskills/scheduled-issue-rounds/SKILL.md) | sets up a schedule that looks for problems and files them |
| [`/independent-review`](runner/agentskills/independent-review/SKILL.md) | has an agent that has not seen the reasoning attack a diff or a design |
| [`/codebase-tour`](runner/agentskills/codebase-tour/SKILL.md) | walks you through the code agents have written |
| [`/landing-to-main`](runner/agentskills/landing-to-main/SKILL.md) | puts the session's branch onto the trunk; asks once how this repository does it |

With another agent, ask for the skill by name. The issue and schedule rows need
more than the `--caps` above: add `issue_edit,issue_decide` with
`--delegate-caps issue_edit` for issues, or `schedule_edit,issue_edit,issue_decide`
with `--delegate-caps issue_edit,issue_decide` for the schedule.
`bin/harness-cli skill ls` lists every skill.

### Just trying it out

The same setup, with one test task instead of a session. When you have seen
enough, stop both (the data is kept, so a later `up` carries on from there):

```bash
bin/harness-cli session new -d --oneshot --repo /abs/path/to/repo --prompt "Reply with the word ok."
bin/harness-cli ls                        # until the task has finished
scripts/local-harness.py down
```

### Starting the components by hand

For a server and runners on different machines. `make build` produces all
binaries under `bin/`. These run in the foreground, each in its own terminal;
`scripts/server.sh up` and `scripts/runner.sh up` take the same flags and run
them in the background.

```bash
# 1. Start the server (WebUI is served on http://<server-host>:8539/).
#    :8539 listens on every interface.
bin/harness-server --listen :8539 --data-dir ./harness-data

# 2. Where the operator secret is: enroll the runner host's key
export HARNESS_OPERATOR_PSK_FILE=./harness-data/operator-psk
bin/agent-runner --print-pubkey           # on the runner host
bin/harness-cli --server-cid 'ws:HOSTNAME:8539-*' runner enroll <that key> --label HOSTNAME

# 3. On the runner host: write its roots file once, then start the runner on it
bin/agent-runner --roots /abs/path/to/repo --max-tasks 4 \
                 --write-roots-file ~/.config/harness/roots/agent-runner.json
bin/agent-runner --server-cid 'ws:HOSTNAME:8539-*' \
                 --roots-file ~/.config/harness/roots/agent-runner.json

# 4. Run a one-shot task (with the operator secret exported as in step 2)
bin/harness-cli --server-cid 'ws:HOSTNAME:8539-*' \
                session new -d --oneshot --repo /abs/path/to/repo --prompt "test task"
```

See [docs/cli-workflows.md](docs/cli-workflows.md) for the complete CLI
walkthrough: interactive/background/stream sessions, progress reporting,
records and transcripts, file transfer, port forwarding (`-L`/`-R`/`/udp`/`--ip`),
the route either takes (`--route`), `forward tap`, and notifications.

## Documentation

| Document | Topics |
|---|---|
| [docs/architecture.md](docs/architecture.md) | System architecture, transport & auth, operating modes (`--no-worktree`, `--agentskills-dir`), key behaviors |
| [docs/cli-workflows.md](docs/cli-workflows.md) | Full CLI walkthrough: server/runner setup, oneshot & interactive sessions, background/stream, progress, file transfer, port forwarding & tap, notifications |
| [docs/exec-ssh-x11.md](docs/exec-ssh-x11.md) | Running commands in worktrees (`exec` / `exec tap`), SSH gateway, X11 forwarding |
| [docs/operations.md](docs/operations.md) | Daemon lifecycle helpers (`scripts/{server,runner,restart}`), runner enrollment, actions, dial records & kick, maintenance operations (`runner maint` / `server maint`), process logs, machine load/CPU/memory/disk on the runners list, transport state (`conns --trsf`) |
| [docs/capabilities.md](docs/capabilities.md) | Per-task capabilities, target scopes, delegation bounds, spawn limits |
| [docs/agentboard.md](docs/agentboard.md) | Board reach, reading/clearing conversations, writing to the board as operator |
| [docs/schedules.md](docs/schedules.md) | Server-kept cron schedules (`schedule {new,ls,show,edit,run,rm}`) |
| [docs/issues.md](docs/issues.md) | Server-kept issues an agent files and the operator answers — answering starts a task (`issue {new,ls,show,stats,edit,propose,decide,close,reopen,archive,unarchive,rm}`); `issue stats` counts filed / closed / open per time bucket |
| [docs/credentials.md](docs/credentials.md) | Credential tasks for external scripts (`credential {keygen,new,bind,rekey,ls,revoke}`) |
| [docs/users.md](docs/users.md) | Several people on one server: logins by key or through an OpenID Connect provider, whose runner takes whose tasks (`user {add,ls,invite,logins,unlink,rekey,disable,enable,rm}`, `oidc …`, `login`, `runner serves`) |
| [docs/workspace-config.md](docs/workspace-config.md) | Per-workspace `.harness/config` (`workspace` commands & `--config`/`--workspace`; `workspace push`/`pull` to move one between PCs through the server) |
| [docs/tui.md](docs/tui.md) | `harness-tui` keybindings, tables, commands, and workflows |
| [docs/webui.md](docs/webui.md) | In-browser WASM WebUI, dev hot-reload (`--webui-dir`), mobile layout |
| [scripts/sandbox/README.md](scripts/sandbox/README.md) | Opt-in rootless podman sandbox kit — quick setup & roadmap (detailed docs in [sandbox-agents.md](docs/sandbox-agents.md), [sandbox-security.md](docs/sandbox-security.md), [sandbox-features.md](docs/sandbox-features.md)) |
| [docs/transport-packet-path.md](docs/transport-packet-path.md) | Transport packet path and congestion/framing notes |
| [docs/backlog.md](docs/backlog.md) | Ongoing backlog and open ideas |

## Sandboxing (rootless podman)

An **opt-in** kit under `scripts/sandbox/` runs a runner's spawned agent
(`claude`, `codex`, `agy`, `opencode`, `pi`, `kiro`, or `bash`) inside a **rootless
podman** container via the `--agent-bin` seam, shrinking the blast radius of
agents run with `--dangerously-skip-permissions`:

```bash
scripts/sandbox/build.sh                       # build harness-agent-sandbox:latest
scripts/runner.sh up --as sandboxed \
  --agents sandbox-claude,sandbox-codex,sandbox-agy,sandbox-bash \
  --roots "$HOME/workspace/<repo>"
```

This is the **OS-layer** half of a two-layer model; the **server-layer**
half is the capability bitmask ([docs/capabilities.md](docs/capabilities.md)),
where an omitted `--caps` grants nothing by default. For supported agents,
authentication/credential injection, egress firewall/CONNECT proxy,
`--memory-seed` (with the [memory viewer](examples/memory-viewer/README.md)),
`--toolchain`, gVisor, and verification, see
[`scripts/sandbox/README.md`](scripts/sandbox/README.md),
[docs/sandbox-agents.md](docs/sandbox-agents.md),
[docs/sandbox-security.md](docs/sandbox-security.md), and
[docs/sandbox-features.md](docs/sandbox-features.md).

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
  harness-agent/        our own agent: a model loop on the runner's host (in the
                      stream adapter's place) whose tools run in a sandbox
                      container with no network (runner/agentloop)
  harness-transcript/   transcript helper: reads the agents' own transcript stores
                      (runner/transcript) for `transcript ls/get`; the runner
                      starts it per request (runner/transcriptproto) and runs
                      the one beside itself unless --transcript-helper names one
scripts/              {runner,server,restart}.{py,sh} daemon lifecycle helpers (sh
                      is a thin shim over py); daemon.py provides the
                      cross-platform up/down/respawn primitives, on procutil.py
                      (process inspection, standard library only, so the
                      scripts need nothing installed beyond python3).
                      runner-autostart.py wraps register/unregister of systemd
                      user units (Linux) / Task Scheduler tasks (Windows) for
                      boot/login persistence (`server.py register` does the
                      same for the server). build_and_restart_all.py rebuilds
                      and restarts every alive runner, self last.
scripts/sandbox/      opt-in rootless-podman confinement kit for spawned agents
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
docs/                 user/operator guides split by topic; docs/superpowers/ holds
                      specs/ and plans/ for design history
```

## License

MIT — see [`LICENSE`](LICENSE). Copyright (c) 2026 on-keyday.

The in-browser WebUI vendors third-party assets under `webui/static/`
(xterm.js + `addon-fit.js` / `xterm.css`, MIT; `wasm_exec.js` from the Go
distribution, BSD-3-Clause). Their license texts and copyright notices are
reproduced in [`THIRD-PARTY-NOTICES.md`](THIRD-PARTY-NOTICES.md).
