# gVisor as a sandbox runtime — Design

Date: 2026-11-29. Line references are to `main` at `5b4afffe`.

The podman sandbox (`scripts/sandbox/agent-in-podman.sh`) runs every agent
under podman's default OCI runtime, runc. A task can now ask for gVisor
instead:

    --agent-arg --runtime=gvisor

runc stays the default and its behaviour does not change.

## 1. Problem

The sandbox's boundary is Linux namespaces + seccomp on the host kernel. A
kernel bug reachable from inside the container crosses it. The operator wants
a stronger boundary selectable per task (operator, 2026-11-29), without
giving up what the sandbox already guarantees:

1. agent runs non-root, worktree edits land as the host user (`--userns=keep-id`, `agent-in-podman.sh:12-16`);
2. egress containment: the agent uid has no raw egress, only the CONNECT proxy and the harness server's one port (`init-firewall-proxy.sh`);
3. credential injection: claude's credential never enters the container, a host relay on a bind-mounted unix socket adds it (`agent-in-podman.sh:825-835`);
4. user namespaces denied by a seccomp profile unless `--allow-userns` (`:1158-1181`);
5. read-only single-file mounts protect git metadata (`:638-701`);
6. a memory bound so a runaway build cannot push the host into global OOM (`:1202-1212`, introduced after the runner itself was OOM-killed);
7. orphans are reaped (`--init`), interactive sessions get a TTY, and the reaper removes the container when the wrapper dies (`:1217-1304`).

## 2. What was measured (2026-11-29, rootless podman 6.2.1, runsc release-20261123.1)

Raw `podman run` against `harness-agent-sandbox:latest` with the repo's
entrypoint and firewall scripts; not yet through the wrapper or a real agent.

| # | Requirement | runc | gVisor as-is | gVisor with the changes below |
|---|---|---|---|---|
| 0 | starts rootless | ✓ | ✗ `systemd error: Access denied … interactive authentication` | ✓ with runsc `--ignore-cgroups` |
| 1 | keep-id ownership | ✓ | ✓ host sees uid 1000 | ✓ |
| 2 | proxy firewall | ✓ | ✗ iptables-nft: `Failed to initialize nft: Protocol not supported` → entrypoint refuses (fail-closed) | ✓ iptables-legacy + runsc `--net-raw` + final rule changed (below) |
| 2' | ip firewall (`--firewall`) | ✓ | ✗ | ✗ gVisor has no `xt_set` (`Kernel module xt_set is not loaded in`) |
| 3 | relay socket | ✓ | ✗ `ConnectionRefusedError` (runsc default `--host-uds=none`) | ✓ with runsc `--host-uds=open` |
| 4 | userns denied | ✓ | ✓ runsc `-oci-seccomp` defaults to true; control: without the profile `unshare -U` succeeds | ✓ |
| 5 | ro single-file mount | ✓ | ✓ | ✓ |
| 6 | `--memory 512m` | ✓ 1.5 GiB alloc killed (137) | ✗ 1.5 GiB alloc succeeds (cgroups ignored) | ✓ via an outer systemd scope, but the WHOLE sandbox is killed (137) |
| 7 | `--init`, TTY | ✓ | ✓ PID 1 = podman-init; `-t` gives `/dev/pts/0` | ✓ |

Two gVisor behaviours shape the design:

- **An ICMP `REJECT` wedges the sandbox.** With `iptables-legacy -A OUTPUT -j
  REJECT` (default `icmp-port-unreachable`), an agent's `connect()` to a
  rejected address hangs; `timeout -s KILL` inside, podman's SIGKILL and
  `podman rm -f` all fail to stop it. Only `podman unshare kill -9 <State.Pid>`
  (the `gvisor_sentry` process) did. `--reject-with icmp-admin-prohibited`
  (the current rule, `init-firewall-proxy.sh:49`) is refused outright
  (`iptables: Operation not supported`). `-P OUTPUT DROP` and `-p tcp -j
  REJECT --reject-with tcp-reset` both behave: the first times out normally,
  the second fails at once with `Connection refused`. With the final rule
  replaced by `-p tcp -j REJECT --reject-with tcp-reset` + `-j DROP`, every
  probe passed: proxy to an allowlisted host 200, proxy to another host 403,
  direct TCP refused, direct IP HTTPS refused, direct DNS times out (12 s,
  where runc fails at once).
- **`-m owner` works** although `iptables -S` prints it as `-m owner
  [unsupported revision]`: the proxy uid reached the allowlisted host and the
  agent uid's direct connections were refused.
- **IPv6 is live inside a gVisor container** (pasta hands it the host's v6
  address and default route): with no firewall the agent uid connected to
  `[2606:4700:4700::1111]:443`. `ip6tables-legacy -P INPUT|FORWARD|OUTPUT DROP`
  and the lo / owner ACCEPT rules all return 0 under gVisor, and with them
  that connection no longer completes (times out, killable).

Lifecycle measurements for §3.5 / §3.6:

- `systemd-run --user --scope` registers the scope under the CALLING pid
  (`run-p<pid>-….scope`) and runs the command there, so an `exec systemd-run
  … podman` keeps podman as the same process.
- A gVisor container created by `podman --cgroup-manager=cgroupfs
  --runtime-flag ignore-cgroups run` inside such a scope is removed by a plain
  `podman rm -f -i -t 1 --cidfile` (default global flags, the reaper's exact
  call): rc 0, immediate, no sentry left. podman records the runtime path per
  container.
- A scope created with `-p BindsTo=<unit> -p After=<unit>` is stopped when
  that unit stops. With a stand-in for a runner unit (`KillMode=control-group`)
  running `exec systemd-run --scope -p BindsTo=… podman … run --rm …` under
  gVisor, `systemctl --user stop` of the unit left no container record and no
  sentry. `systemctl --user restart` (what `scripts/restart.py` runs) did the
  same for the old sandbox, returned 0, and the unit came back active
  (measured at final review).

krun and kata were evaluated and rejected; see §9.

## 3. Design

### 3.1 The flag

`--runtime=NAME`, consumed by the wrapper like its other control flags
(`agent-in-podman.sh:178-209`). Values: `runc` (the default, accepted so it can
be stated) and `gvisor`. Anything else, or an empty value, exits 2. Given more
than once with different values: exits 2 (the same rule as the other
contradicting pairs, `:242-252`; slot `--agent-args` and a task's
`--agent-arg` both reach the wrapper).

Per task, by `--agent-arg`, which resume already carries (README "Resuming
keeps the args"). No new presets.

### 3.2 Finding runsc

`HARNESS_SANDBOX_RUNSC` in the runner's env (an absolute path) if set, else
`command -v runsc`. Neither, or not executable → exit 2 naming both. The path
is passed to podman as `--runtime <abs path>`; runsc finds its `gvisor-bin/`
next to its own binary, so an install keeps the release tarball's layout.

### 3.3 What `--runtime=gvisor` adds to `podman run`

Global podman flags, placed before `run`:

| Flag | When | Why (row in §2) |
|---|---|---|
| `--runtime <runsc>` | always | — |
| `--runtime-flag ignore-cgroups` | always | 0 |
| `--runtime-flag net-raw` | firewall=proxy | 2: gVisor's iptables tables exist only with it. The agent never holds CAP_NET_RAW (gosu drops to the keep-id uid), so this widens nothing the agent can use |
| `--runtime-flag host-uds=open` | the claude relay is in use (`A_INJECT_VIA=relay`) | 3 |
| `--cgroup-manager=cgroupfs` | a memory bound is set (§3.5) | keeps conmon in the caller's cgroup, i.e. in the scope; with the systemd manager podman creates a separate conmon scope outside the bound |

Nothing else in the `podman run` argv changes: keep-id, seccomp,
`no-new-privileges`, mounts, `--init`, `--tz` all stay.

`SANDBOX_RUNTIME=gvisor` is passed into the container (env) for the firewall
script (§3.4).

### 3.4 Firewall

- `--runtime=gvisor` with `--firewall` (ip mode) → exit 2: `--firewall needs
  ipset, which gVisor does not have; use the proxy (the default) or
  --no-firewall`.
- Proxy mode: `init-firewall-proxy.sh` reads `SANDBOX_RUNTIME`. Under
  `gvisor` it uses `iptables-legacy` / `ip6tables-legacy` for every call, and
  its final OUTPUT rule becomes `-p tcp -j REJECT --reject-with tcp-reset`
  followed by `-j DROP`. Under anything else the script is byte-for-byte the
  current behaviour (nft, `icmp-admin-prohibited`). The Containerfile does
  not change (the image already ships `iptables-legacy` / `ip6tables-legacy`),
  but the image COPYs this script at build time (`Containerfile:37`), so the
  image must be rebuilt (`scripts/sandbox/build.sh`) before `--runtime=gvisor`
  works. With an image built before this change, the old script calls nft,
  fails, and the entrypoint refuses to start the agent (fail-closed; the §2
  "as-is" row). Corrected during implementation: an earlier draft said no
  image rebuild was needed.
- IPv6 under `gvisor`: the three `ip6tables-legacy -P … DROP` policies and the
  lo / proxy-uid ACCEPT rules are FATAL on failure (`|| exit 1`), not
  `2>/dev/null || true` as today (`init-firewall-proxy.sh:52-59`). The
  container has live IPv6 (§2), so a silently failed v6 policy would leave the
  agent an open v6 path while the script reports configured. The runc path
  keeps its current tolerant v6 lines (D4).
- The script must never emit an ICMP REJECT under gVisor (§2). Its comment
  says so and why.
- `--no-firewall` under gVisor: the entrypoint is not used (as today);
  `net-raw` is not passed.

### 3.5 Memory bound

DECIDED (operator, 2026-11-29): option A, an outer systemd scope, gVisor only.

When `HARNESS_SANDBOX_MEMORY` is not `none` (default `3g`), the wrapper's final
`exec podman …` becomes

    exec systemd-run --user --scope --quiet --collect \
      -p MemoryMax=<mem> -p MemorySwapMax=0 \
      [-p BindsTo=<unit> -p After=<unit>] -- podman --cgroup-manager=cgroupfs …

and `--memory/--memory-swap` are not passed (gVisor ignores them; passing
them would make the log line claim a bound that does not exist).

- Per task: each wrapper invocation gets its own scope. Exceeding it kills
  that task's podman, conmon, sentry and gofer: the session ends. runc tasks
  keep `--memory`, where only the largest process inside is killed.
- The scope counts the sentry/gofer overhead too, so the agent has less than
  `<mem>` to itself. The value is not adjusted; the overhead is measured once
  during implementation and written in the README.
- Before the exec, the wrapper probes with the operation it is about to rely
  on: a scope with the same `MemoryMax=` whose command reads `memory.max` back
  from its own cgroup. Anything but a number (the scope could not be created,
  or the user manager has no memory controller delegated and would accept the
  bound without enforcing it) → exit 2. Changed at final review from a bare
  `systemd-run … true`, which could not detect the second case. Message:
  `--runtime=gvisor bounds memory with a
  systemd user scope and cannot create one; set
  HARNESS_SANDBOX_MEMORY=none to start without a bound`.
- `HARNESS_SANDBOX_MEMORY=none`: no scope, no `--cgroup-manager` flag; the log
  says `mem=none`.
- The relay and the reaper are started before the exec, so they are outside
  the scope and survive its kill.
- **Runner restart.** Today a runner unit (`KillMode=control-group`,
  `scripts/cgroup_adopt.py:10`) takes the wrapper's podman client with it on
  stop, and the task dies with the runner (memory/README: a human resumes).
  The scope moves podman, conmon and the sentry out of the unit's cgroup, so
  without more it would outlive the runner with no reaper. The wrapper
  therefore binds the scope to the unit it runs in: the last path component
  of `/proc/self/cgroup`, when it ends in `.service`, becomes `-p
  BindsTo=<unit> -p After=<unit>` (no unit name is hard-coded; the fleet's are
  `harness-agent-runner*.service`). When the wrapper is not inside a
  `.service` (started by hand), no binding is added and the log line says
  `bind=none`. Measured in §2: stopping the unit stops the scope and leaves
  nothing behind.
- The `HARNESS_SANDBOX_MEMORY=none` path keeps conmon and the sentry in the
  runner unit's cgroup (podman's default systemd manager puts conmon in its
  own scope — the same as runc today), so it needs no binding.
- `systemd-run --scope` registers the scope and then execs the command in
  place, so podman stays the TTY's foreground owner (the requirement in
  `:1217-1222`). Verified during implementation with an interactive session.

### 3.6 Reaper

The reaper (`:1243-1304`) keeps its loop and its `podman rm` call unchanged:
a plain `podman rm -f` removes a container created with the gVisor global
flags (§2). Under gVisor, when an attempt fails,
it reads `podman inspect --format '{{.State.Pid}}'` from the cidfile, and if
`/proc/<pid>/comm` is `gvisor_sentry`, runs `podman unshare kill -9 <pid>`
before the next `podman rm`. This is the only kill that stopped a wedged
sandbox (§2). Logged to the reaper log like the other attempts.

### 3.7 Log line

The summary line (`:1215`) gains `runtime=runc|gvisor`, and under gVisor
`mem=` reads `<mem>(scope)` or `none`, plus `bind=<unit>|none` when a scope
is used.

### 3.8 README

A section "gVisor runtime (`--runtime=gvisor`, opt-in)" in
`scripts/sandbox/README.md`, after "Toolchains": how to install runsc (the
release tarball, keep `gvisor-bin/` beside it), `HARNESS_SANDBOX_RUNSC`, what
changes (§3.3-3.6), what is refused (`--firewall`), the memory semantics, the
wedge and its manual recovery (`podman unshare kill -9 <sentry pid>`). The
"Security model" section gets one paragraph on what gVisor adds (the agent's
syscalls hit the sentry, not the host kernel) and what it loosens
(`host-uds=open` when the relay is used).

## 4. Security

- Adds: the agent's syscalls are served by the gVisor sentry; the host kernel
  surface reachable from the agent shrinks to what the sentry itself uses.
- Keeps: every row of §1 except the ip firewall mode, which is refused rather
  than weakened.
- Loosens, each only when needed: `net-raw` (proxy mode; agent holds no
  CAP_NET_RAW), `host-uds=open` (relay mounted). The relay socket sits in a
  directory only the proxy uid may enter (`entrypoint.sh:40-48`), but
  `host-uds=open` makes ANY host socket inside any bind mount connectable,
  the read-write worktree included — which is what runc allows anyway, so
  nothing is lost against runc. (An earlier draft said only the relay socket
  was exposed; corrected after the final review.)
- Failure direction: a firewall that cannot be applied still refuses to start
  the agent (`entrypoint.sh:76-79`). Measured: nft under gVisor took exactly
  that path.

## 5. Gates

1. `make scripts-test` — includes a new offline test (§6, D5).
2. Live, raw podman: the §2 probe set re-run through the wrapper's argv under
   gVisor (proxy firewall incl. an IPv6 direct-connect probe, relay, seccomp,
   scope memory kill, reaper, and stopping a stand-in runner unit).
3. Dummy harness (`scripts/dummy-harness.sh`): `sandbox-claude` with
   `--agent-arg --runtime=gvisor`, one one-shot and one interactive session
   with real keystrokes, the latter killed from the harness to exercise the
   reaper; the default (runc) path once to show it is unchanged. `sandbox-bash`
   interactive under gVisor as the second agent.

**Results (2026-11-29, at `1188a6c5`; runsc release-20261123.1):**

1. `make scripts-test` green (153 sandbox tests). The final review also
   compared base and head with stub podman/iptables: the runc `podman run`
   argv is identical in 7 combinations, the runc firewall's iptables calls
   identical.
2. Through the wrapper (`bash-in-podman.sh --runtime=gvisor
   --allow-domain=example.com`): proxy 200, other host 403, direct v4
   refused, direct v6 does not complete, `unshare -U` refused, worktree file
   owned by the host uid, PID 1 `podman-init`, kernel `4.19.0-gvisor`. Idle
   scope `MemoryCurrent` 48 MB; a 4 GiB allocation under the default 3g →
   scope `oom-kill`, wrapper exit 137 in 4 s, nothing left. Stand-in runner
   unit: `stop` and `restart` each left no old container or sentry. Wedge
   (an image whose gVisor final rule was a plain `-j REJECT`, agent hung on
   `connect()`, wrapper pid killed): reaper logged `sentry kill … rc=0` then
   `removed`, container gone in 7 s.
3. Dummy harness: `sandbox-claude` one-shot under gVisor with credential
   injection answered `4.19.0-gvisor 1000` from its Bash tool; the runc
   one-shot was unchanged (`mem=3g runtime=runc`, host kernel). Interactive
   `sandbox-claude` under gVisor took typed input and ran `uname -r`;
   `session kill` removed the container in 2 s (podman's own `--rm` got
   there before the reaper: `cid=no-cidfile`). Interactive `sandbox-bash`
   under gVisor: `tty=/dev/pts/0`, `stty size` matched the resize.

## 6. Decisions

| # | Decision | By |
|---|---|---|
| D1 | gVisor first; kata only if a root container daemon is accepted later | operator, 2026-11-29 |
| D2 | Memory bound: outer systemd scope, gVisor only (§3.5) | operator, 2026-11-29 |
| D3 | Selected per task by a wrapper flag, not new presets: presets would add six `--agents all` entries to every slot | Claude |
| D4 | runc path unchanged byte-for-byte, including the firewall script's nft path and `icmp-admin-prohibited`. As built: the `podman run` argv and every iptables call are identical; the firewall's closing echo now names the backend (`backend=iptables;`) | Claude |
| D5 | Offline test: run the wrapper with stub `podman`, `systemd-run`, `systemctl` and `runsc` on PATH that record argv; assert the refusals (`--firewall`, unknown value, contradicting values, missing runsc, no user manager) and the gVisor argv (§3.3, §3.5), and that a runc invocation carries none of it | Claude |
| D6 | `net-raw` and `host-uds=open` only in the modes that need them | Claude |
| D7 | runsc located by `HARNESS_SANDBOX_RUNSC` or PATH; no install path baked into the repo | Claude |
| D8 | IPv6 policy failures are fatal under gVisor (measured: they apply), runc v6 lines untouched | Claude |
| D9 | The memory scope is bound to the wrapper's own `.service` unit, so a gVisor task dies with its runner like a runc task does (measured, §2) | Claude |
| D10 | Reaper's `podman rm` unchanged; only the sentry-kill fallback is added (measured: default-flag rm works) | Claude |
| D11 | Every gVisor refusal, the size check and the scope probe included, runs in the runtime block before the relay, history root or seccomp file is created, so a refusal leaves no host state (ruled during implementation: the plan had placed the probe in the memory block, after those) | Claude |
| D12 | After the sentry kill the reaper polls `podman container exists` and counts the container removed: podman's own `--rm` cleanup deletes the cidfile first, which otherwise ended the loop with `removed=0` and kept the history root (found in the live wedge test) | Claude |
| D13 | Amendment, 2026-12-30: an agent that guards its state with file locks (codex, agy, opencode, kiro; `A_STATE_LOCKS` in the wrapper's table) is refused under gVisor without `--isolated-state`. §2 did not test locks: an exclusive `fcntl` lock held on the host is granted again in the container (runc refuses it), and a shared `opencode.db` was corrupted. Refused, not warned about, because the agent sees every lock succeed and nothing reports the damage | operator, 2026-12-30 |

## 7. Left to the builder

- Exact wording of messages and README prose.
- How the stub test fakes `podman info` / `podman image inspect` output.

## 8. Non-goals

- krun, kata, or a generic runtime table beyond `runc|gvisor`.
- Making `--firewall` (ip mode) work under gVisor.
- Changing the Containerfile (the image is only rebuilt, §3.4).
- Fleet rollout (rebuilding the image, installing runsc on runner hosts,
  setting the env).

## 9. Approaches considered

- **krun (libkrun microVM)** — rejected. Its network (TSI) hands guest
  sockets to the host VMM: with `iptables-nft -P OUTPUT DROP` in the guest,
  uid 1000 still connected to `1.1.1.1:80`. The firewall scripts fail today
  only because the guest kernel lacks the extensions; with them, it would
  report "configured" and block nothing. Also: seccomp not applied in the
  guest, relay socket refused, no TTY under `-t`.
- **kata** — not tried. Its docs (`docs/Limitations.md` on `main`, Kata 4.4.0)
  state podman is unsupported and upstream closed the podman issue (#722) as
  no plans; rootless needs user-namespace support that is open (#8170).
  Running it means a root containerd/docker and rebuilding the keep-id model.
- **gVisor** — chosen: every §1 requirement holds except ip-mode firewall,
  with the changes in §3.

## 10. Anti-goals

- A firewall that reports configured and does not block (what krun would
  give). Under gVisor any rule the script cannot apply must still fail closed.
- A gVisor task that the reaper cannot remove.
