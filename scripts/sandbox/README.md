# Agent sandbox kit (rootless podman)

Run a runner's spawned agent — **claude, codex, agy, opencode, pi, kiro, or a
plain bash shell** — confined inside a **rootless podman** container instead of on the host,
to shrink the blast radius of an agent that runs with
`--dangerously-skip-permissions`. No harness core changes: it plugs in through
the existing `--agent-bin` seam.


## Documentation

| Document | Topics |
|---|---|
| [docs/sandbox-agents.md](../../docs/sandbox-agents.md) | Supported agents (`claude`, `codex`, `agy`, `opencode`, `pi`, `kiro`, `bash`), `harness-agent` (model loop on the host, tools in a container with no network), host binary mounts, regression & upstream release checks |
| [docs/sandbox-security.md](../../docs/sandbox-security.md) | Security model (what's confined, what isn't), authentication & egress firewall/proxy, resume arg persistence, verification checklist |
| [docs/sandbox-features.md](../../docs/sandbox-features.md) | `--memory-seed`, `--toolchain`, `--runtime=gvisor`, `--runtime=firecracker` (a microVM per task, stage 3: bash, claude, pi, opencode, live sync), `--history-window`, `HARNESS_SANDBOX_HOST_HTTP`, `--isolated-state` + `HARNESS_SANDBOX_RUN_ARCHIVE`, `--inject-auth` |

## Why podman (not docker)

The agent must run **non-root** (Claude Code refuses `--dangerously-skip-permissions`
as root), yet its worktree edits must land on disk **owned by the host user** so
you can inspect/prune them. Under rootless *docker* those two are mutually
exclusive (only container-root writes host-owned files). podman's
`--userns=keep-id` maps the host uid into the container unchanged, satisfying
both at once. Verified on this host: in-container `uid=1000(user)`, files
created in a bind mount are owned by `1000:1000` on the host.

## Prerequisites

- `podman` (`sudo pacman -S podman` on Arch). Coexists with docker.
  The wrapper's `--init` needs `catatonit`; Arch's podman hard-depends on it,
  other distros may package it separately.
- `/etc/subuid` + `/etc/subgid` entries for your user (present by default).
- `python3` on the host: the wrapper derives the container's seccomp profile
  with it on every start (`--allow-userns` skips that).
- `make build` in the checkout the wrapper runs from: claude's default
  (credential injection) starts `bin/sandbox-connect-proxy relay` on the host,
  and exits 2 naming `make build` when it is missing.


## Build the image

```sh
scripts/sandbox/build.sh
```

Produces `harness-agent-sandbox:latest` (override via `HARNESS_SANDBOX_IMAGE`):
`node:22` base + `git` + `ripgrep` + `make` + `python3`/`pip`/`venv` + `gcc`/`libc6-dev` (the host linker for `--toolchain=rust`) + the egress-firewall
tools (`iptables`/`ipset`/`iproute2`/`dnsutils`/`aggregate`/`jq`/`gosu`). No
agent is in the image: each runs the host's own binary (see
[docs/sandbox-agents.md](../../docs/sandbox-agents.md)).

After that, `scripts/build_and_restart_all.py` (a runner's `update` operation)
rebuilds it when a slot it restarts offers a `sandbox-*` agent and what the
image is built from changed, before it stops any slot (`build.sh
--if-changed`; a KVM guest's `runner update` does the same). That does not
look for newer packages or a newer base image: run `build.sh --pull --no-cache`
for those.

## Use it from a runner

The `sandbox-*` presets carry the wrapper path AND each agent's argv templates,
so a slot gets them without hand-typing `--agent-bin`:

```sh
scripts/runner.sh up --as sandboxed \
  --agents sandbox-claude,sandbox-codex,sandbox-agy,sandbox-opencode,sandbox-pi,sandbox-kiro,sandbox-bash \
  --roots "$HOME/workspace/<repo>"
```

`sandbox` remains an alias of `sandbox-claude`. Each preset is DERIVED from its
base agent's entry with only `bin` and `agentArgs` changed, so a sandboxed slot
cannot drift from its unsandboxed twin — the
first version of this preset did drift, and one-shot progress arrived as a
single final blob instead of streamed events.

### `exec` on a sandboxed task

Each `sandbox-*` preset also declares itself isolated and names
`exec-in-podman.sh` as its exec entry, so `harness-cli exec <task> -- <cmd>`
(`exec_run`) runs inside the task's own container: found by the label
`harness.task=<task id>` the wrapper puts on it, entered with `podman exec` as
the agent's user, in the worktree, with the agent process's environment (its
proxy settings included). It is refused, exit 125, when the task has no
running container (the agent ended). `exec --host` (`exec_host`, a separate
capability) runs on the runner's host instead. Under `--runtime=firecracker`
the task has no container, so the entry refuses in the same way: a bare
`exec` on such a task does not run and only `exec --host` does, until that
runtime has an entry of its own. `scripts/sandbox/probe_exec.sh
[wrapper flags]` checks the entry against a real container: user, working
directory, environment, capability bounding set, exit code, stdin, the refusal
and the stop. Design:
`docs/superpowers/specs/2026-12-22-exec-place-design.md`.

A slot whose runner was started before this, or is restarted from its
recorded argv, lacks the declaration: `exec` on its sandboxed tasks keeps
running on the host under `exec_run` until the slot is brought down and up
with `--agents sandbox-…` (next section), and a container started by the
older wrapper has no label, so its task needs a resume too.

### `forward` on a sandboxed task

The runner's end of a forward is inside the task's container too
(`forward_local` / `forward_remote`): `forward <task> -L 3000` reaches the
server the agent started on its own `127.0.0.1:3000`, and `-R` listens where
the agent looks. Each preset names a forward entry, `exec-in-podman.sh --
/usr/local/bin/sandbox-connect-proxy forward-stdio`: one process per task,
started with the first forward, that opens the sockets as the agent's user and
carries them over its stdio. It is therefore under the same firewall as the
agent: with the proxy firewall it reaches the container's loopback and the
harness server, and a target outside is refused, not sent through the proxy.
In the container a program that honours `http_proxy` reaches a `-R` port only
when told to skip the proxy (`curl --noproxy '*'`).
`forward --host` (`forward_local_host` / `forward_remote_host`) opens the
sockets on the runner's host instead.

The helper is a program of the **image**, so the image has to be rebuilt after
upgrading ("Build the image" above): until then a forward on a sandboxed task is refused, naming the
image. A slot restarted from an argv recorded before this has no forward entry
and refuses them as well, until it is brought down and up with `--agents
sandbox-…`. `--runtime=firecracker` has no entry; only `--host` works there.

`scripts/sandbox/probe_forward.sh` measures it with real containers under the
proxy firewall, `--no-firewall` and `--runtime=gvisor`: the same ports served
on the host and in the container with different answers, for `-L` and `-R`, tcp
and udp. Point `HARNESS_SANDBOX_IMAGE` at the image to test. Design and
throughput: `docs/superpowers/specs/2026-12-23-forward-place-design.md`.

### Upgrading an existing sandbox slot

The wrapper and image were renamed (`claude-in-podman.sh` →
`agent-in-podman.sh`, `harness-claude-sandbox` → `harness-agent-sandbox`). A
running runner slot records its `--agent-bin` argv and
`scripts/build_and_restart_all.py` **replays the running argv**, so restart-all
will not migrate it — it re-execs the old path. Stop the slot and bring it back
up with the presets above (`systemctl --user restart <unit>` for a registered
slot, or `runner.sh down` then `runner.sh up --agents sandbox-…`).

The wrapper (`agent-in-podman.sh`) bind-mounts, at identical host paths:

- the **task worktree** (rw) and the shared **`.git`**, so git worktree links
  and claude's cwd-hash session resume work. The `.git` is **read-only** except
  `objects/`, `refs/`, `logs/` and this worktree's own gitdir; the worktree's
  `.git` file and its gitdir's `commondir`/`gitdir` are read-only too. The repo
  root itself is not mounted: the main checkout and the other tasks' worktrees
  are not in the container. See "git directories" under the security model;
- under `--mount-auth`, **`~/.claude`** (dir) and **`~/.claude.json`** (file) —
  reuses your host login, session store, and config. Without the latter claude
  warns "config not found" and rewrites it every run. By default claude's
  credential is injected instead, and `~/.claude` is a per-run directory (see
  "Credential injection").


## Scope / roadmap

- **one-shot / print mode (`claude -p`):** rootless, keep-id, FS confinement.
  Verified end-to-end through a real runner. ✅
- **interactive:** the runner runs the wrapper under a real PTY, so the wrapper
  adds `podman -t` when its stdin is a terminal (and omits it for the `-p` pipe,
  which `-t` would corrupt). Verified end-to-end through a detached session
  (`session new -d`): container comes up with `tty=true`, the TUI renders in
  `session snapshot`, injected keystrokes reach it, and a real instruction
  round-trips — claude ran `id -un`/`pwd` and answered
  `node@…/.harness-worktrees/<task-id>`, i.e. it executed as the container user
  in the bind-mounted worktree. ✅
  It used to open on claude's "Quick safety check … this folder pre-approves 1
  tool permission in `.claude/settings.json`" every time: trust is keyed on the
  **repo root**, while the launcher seeded only `$PWD` (the task worktree). The
  wrapper now passes the mounted roots as `SANDBOX_SEED_PROJECTS` and the
  launcher seeds each. The one-shot warning named the same path all along —
  "set `projects["/…/<repo>"].hasTrustDialogAccepted: true`" — and under `-p`
  it is not a prompt but a silent drop of the injected rule.
  `session snapshot` still warns "reported no terminal size; rendering at
  120x40" for a session opened with no attached terminal; that is the
  renderer's fallback, not the container's PTY.
- **egress firewall (`--firewall`):** default-deny iptables+ipset allowlist
  (the agent's own endpoints + the harness server, and GitHub ranges +
  npm/pypi under `--default-domains`),
  IPv6 blocked, applied
  as container-root then dropped to the agent user. Adapted from Anthropic's
  `init-firewall.sh`; fail-closed. Verified end-to-end (blocked domains rejected,
  allowed reachable, claude runs + writes the worktree as the host user). ✅
- **proxy-broker egress (`--firewall-proxy`, the default, stronger):** an in-container
  allowlisting CONNECT proxy (`cmd/sandbox-connect-proxy`) runs as a dedicated uid; iptables
  **owner-match** gives the agent uid NO raw-socket egress, so its API + WebFetch
  funnel through the proxy (domain allowlist, no CDN-IP fragility, **WebFetch
  works** unlike the IP allowlist). harness-cli still reaches the harness server
  via a direct L3 carve-out on that one port (it doesn't honor `HTTPS_PROXY`).
  Verified end-to-end (allowed via proxy, denied refused, raw-socket bypass
  blocked, claude runs + writes the worktree as the host user). ✅
- **PID 1 / zombie reaping (`podman run --init`):** the whole command chain
  execs (`entrypoint.sh` → `gosu` → `agent-launch.sh` → `claude`), so without
  `--init` **claude itself is PID 1** — and claude is an application, not an
  init: it waits on the pids it spawned and on nothing else, so anything
  *reparented* onto it is never reaped. Every background job whose own parent
  shell exited (agent `run_in_background` commands, nohup'd builds) therefore
  accumulated as `<defunct>` for the container's whole life; observed
  2026-08-18 as three stuck `python3 <defunct>` under a live sandbox agent.
  `--init` puts catatonit at PID 1 and claude under it. The `--firewall-proxy`
  broker needed a second fix: `entrypoint.sh` starts it before its own `exec`,
  so it is a direct child of the pid that *becomes* claude and `--init` cannot
  see it — it is now double-forked (`( … & )`) onto catatonit.
  Verified end-to-end through the wrapper with the **real** binary
  (`claude=host:2.1.234`), one orphaned `setsid sleep 1`: without `--init`,
  `PID1COMM=claude` and 1 zombie; with it, `PID1COMM=podman-init` and 0.
  TTY input, foreground process group (`PGRP == TPGID`), exit-code propagation,
  the `gosu` uid drop and the proxy-mode firewall all re-checked unchanged
  under a real PTY. ✅
  Do not reason about this from claude's install layout: it lives under
  `node_modules` and its binary is named `claude.exe`, but it is a Bun-compiled
  single-file **ELF**, not a node process. A stand-in used to model PID 1 must
  match that — a `bash` stand-in silently invalidates the test, because bash as
  PID 1 *does* reap orphans and shows 0 zombies either way.
