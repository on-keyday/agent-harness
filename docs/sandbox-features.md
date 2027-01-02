# Sandbox: Opt-in Features and Credential Injection

For sandbox setup and overview, see [`scripts/sandbox/README.md`](../scripts/sandbox/README.md).

## Settings file (`~/.config/harness/sandbox.conf`)

Every `HARNESS_SANDBOX_*` setting below (and `SANDBOX_PROXY_ALLOW` and
`SANDBOX_PROXY_ALLOW_NET`) can be written in `~/.config/harness/sandbox.conf` instead of the runner's
environment. The wrapper reads the file on every start, so a change applies to
the next task without restarting the runner:

```
# ~/.config/harness/sandbox.conf
HARNESS_SANDBOX_MEMORY=4g
HARNESS_SANDBOX_FIRECRACKER=~/.local/opt/firecracker/v1.18.0/firecracker
```

- One `KEY=VALUE` per line; `#` lines and blank lines are skipped. The file is
  never run as a shell script: a value is taken as it is, except that a
  leading `~/` becomes the home directory.
- A variable of the same name in the runner's environment wins, even when it
  is set to the empty string (`HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>=` keeps
  meaning "none"). Use the environment to give one slot a different value.
- A line that is not `KEY=VALUE`, or a file that cannot be read, exits 2
  naming the line. A key that is not a sandbox setting (a typo, `PATH`) is
  ignored with a warning in the runner log.
- What the file sets is not passed into the container's environment.
- The runner log's line adds `conf=<n>` when the file set n settings.
- The file is the host user's, like the runner's environment: a sandboxed
  agent cannot write it; an agent running on the host unsandboxed can, as it
  can the runner's unit.

## Selected memory (`--memory-seed=DIR`, opt-in)

Pass an existing memory/wiki directory for this task with
`--agent-arg --memory-seed=/path/to/selected-memory`. The wrapper mounts the
whole selected directory **read-only** at `/run/harness-memory` and sets
`HARNESS_MEMORY_DIR` to that container path. The directory needs a `MEMORY.md`
or `_index.md` entry index, with relative links to the notes the task needs.
The flag is consumed by the wrapper and never reaches the agent binary.
Missing/empty values, a missing directory/index, repeated flags and paths
containing a colon or newline exit 2 before creating any auth/history root.

**Which directories qualify.** The flag arrives through a task's `--agent-arg`,
which the server forwards verbatim, so whoever creates the task chooses the
path. The wrapper therefore accepts only a directory inside the task's own
worktree (already mounted) or under a root listed in
`HARNESS_SANDBOX_MEMORY_ROOTS` in the runner's environment (colon-separated,
like `PATH`; a task cannot set it). Both sides are resolved with `readlink -f`
first, so a symlink in the worktree pointing elsewhere is judged by its target,
and a root matches whole path components only (`/a/mem` does not admit
`/a/mem-other`). Anything else exits 2 naming the variable. To seed from a
memory store outside the repository, list its directory there, e.g.
`HARNESS_SANDBOX_MEMORY_ROOTS=$HOME/.local/share/harness/seeds` in the slot's
unit, and copy the selected notes under it.

This works for all wrapper agents and with `--history-window`, without mounting
additional host configuration. The selected notes are an explicit input to the
task. Auto-memory in an ephemeral config root is still discarded; report new
learning to the parent for verification and integration. The new worktree's
injected instructions point agents at `HARNESS_MEMORY_DIR`; a repository with
its own instruction file should include the same pointer. A shell or an agent
that does not load those instructions must be told to read the entry index.

Prepare a task-specific copy if the input must stay fixed while the parent
updates shared memory. A resume from the TUI or WebUI sends the flag again; a
CLI resume needs it again, or `--exact` (see [Resuming keeps the args](sandbox-security.md#resuming-keeps-the-args)). The
wrapper's summary names `memory=seed:<host path>`
or `memory=none`, so the input is visible in the runner log.

Use `harness-cli skill memory-maintenance` for the verification/organization
workflow, and `python3 examples/memory-viewer/memviewer.py --memory-dir DIR
--check` (from this repository) to inspect entry paths and duplicate candidates.

## Toolchains (`--toolchain=NAME`, opt-in)

The image has no language toolchain (it has `make`, and `gcc` with libc
headers as a host linker). Pass `--agent-arg --toolchain=go` (or `=rust`) to
mount a host toolchain into the container, so the agent can build and test instead of only
suggesting edits. The flag is consumed by the wrapper and never reaches the
agent binary. Absent the flag the container is byte-identical to today's.

A toolchain is a named entry in `scripts/sandbox/toolchains.json`: host mounts
(a path, `ro` or `rw`, optionally created if missing), env, an optional host
`probe` whose JSON output fills `{PLACEHOLDER}`s, and an optional
`allow_domains`. Three placeholders are built in: `{HOME}`; `{CACHE}`, the
sandbox's cache directory on the host (`~/.cache/harness/sandbox`, under
`$XDG_CACHE_HOME` when that is set) for a cache shared across runs; and
`{CPUS}`, the slot's CPU limit for a tool's job count (see [CPU and process limits](#cpu-and-process-limits-harness_sandbox_cpus-harness_sandbox_pids-opt-in-per-slot)). Override the file for a slot with
`HARNESS_SANDBOX_TOOLCHAINS=/path/to/toolchains.json` in the runner's
environment. The config is trusted input: its probe runs on the host as the
host user, so treat it like the wrapper itself.

The shipped `go` entry bridges the host's Go (`GOROOT` and `GOMODCACHE`
read-only) and keeps a **persistent** build cache at
`{CACHE}/go-build` (read-write, created on first use). It sets
`GOTOOLCHAIN=local` and `GOFLAGS=-mod=readonly`, so the sandbox never downloads
a toolchain or a module. `go build ./...` and `go test ./cli/verb/` were
measured inside the container under the usual seccomp and firewall (6.7s and
9.5s with a warm cache).

What it does not do: install dependencies. `GOMODCACHE` is read-only, so
`go get`/`go mod download` fail with `EROFS`. Adding a writable module cache is
a config change (a dedicated cache directory, not the host's real one), not a
code change. `make` is in the image itself (the host's is dynamic and cannot
run against the image's glibc).

The shipped `rust` entry bridges the host's **rustup** default toolchain: its
sysroot (`cargo`, `rustc`, and every target installed into it, e.g.
`wasm32-unknown-unknown`) and `$CARGO_HOME/registry`, both read-only, with
`CARGO_HOME` pointing at the host's and `CARGO_NET_OFFLINE=true`. Nothing else
of `~/.cargo` is mounted (not `bin/`, not a `credentials.toml`). Its probe asks
rustc for the sysroot from `/`, so a `rust-toolchain.toml` in the task's tree
does not choose the toolchain (and `RUSTUP_AUTO_INSTALL=0`, so the probe never
downloads one); rustup's `$CARGO_HOME/bin/rustc` wins over a distribution
`rustc` on `PATH`, and a sysroot that is a system directory (`/usr`, a
distribution package's) exits 2, since mounting it would replace the image's
own. Crates must already be fetched **and unpacked** on the host (`cargo
fetch` in the project does both): cargo cannot download or unpack into the
read-only registry. Build scripts and proc macros link with the image's `gcc`,
so an image built before it fails them with "linker `cc` not found". Measured
2026-12-05 (rustc 1.90.0 stable, runc and gVisor, through the wrapper with
`--writable=src,target --git-readonly` and no egress): a crate with two
dependencies and a `build.rs` built to `wasm32-unknown-unknown`. With
`--writable`, list `target` (or set `CARGO_TARGET_DIR` inside the writable
set), and keep `Cargo.lock` up to date on the host: cargo cannot rewrite a
read-only one. Not covered: git dependencies (`$CARGO_HOME/git` is not
mounted) and tools rustup does not put in the sysroot (`wasm-bindgen`,
`wasm-pack`).

Measured 2026-12-03 with `--toolchain=go` in this repository: `go test ./...`
passes in the sandbox. `make test` does not yet. Two kinds of python suite
fail. `test_restart`, `test_dummy_harness` and `test_local_harness` reach
`bootstrap.ensure_venv()`, which re-executes into the worktree's `scripts/.venv`.
That venv was created by the host's python, so in the container its
`bin/python3` resolves to the image's 3.11 and finds none of the host
version's packages. The `scripts/sandbox` suite needs `tarfile`'s `filter=`,
which the image's Python 3.11.2 lacks. Since 2026-12-21 the scripts use the
standard library only and have no venv, which removes the first kind's cause;
`make test` has not been measured in the sandbox since.

Refusals exit 2 before the container starts: an unknown name, a missing or
malformed config, a mount that does not exist (and is not `create`), a mount
path with a colon or newline, a `create` mount declared `ro`, an unknown
placeholder, or a duplicate mount requested with conflicting modes. The
wrapper's summary line names the toolchain (`toolchain=go`).

**Egress.** Naming a toolchain adds no domain on its own. An entry may declare
`allow_domains`, which joins the allowlist exactly like `--allow-domain`
(validated as a host, `*.host` or either with `:port`, shown as `allow+=…` in
the summary, ignored with a warning under `--no-firewall`; a port or a `*.` is
refused under `--firewall`, whose ip allowlist is address-only). The shipped `go` and `rust` entries declare
none: with a read-only module cache or registry there is nothing for them to
reach.

**Costs and residuals.** The build cache is shared by every sandboxed task on
the host (D3 of the design), so a compromised task could poison a cache another
task compiles from; it is a dedicated directory, never the host's own
`~/.cache/go-build`. The host's module cache is exposed read-only, so its
contents are visible to the container. A cold cache under host memory pressure
used to push the host into global OOM: measured 2026-11-22, a cold
`go build ./...` with ~800 MB free killed the agent's own process (the kernel
picked the runner's `pi`, `oom_score_adj=200`) rather than the compiler. The
container is now bounded with `--memory`/`--memory-swap` (default 3g, override
with `HARNESS_SANDBOX_MEMORY`, `none` to disable), so a runaway build fails
inside the container instead of taking a host process with it. Measured peaks:
a cold `go build ./...` ≈ 0.9 GB and the agent itself ≈ 0.6 GB, so 3g leaves
headroom. The persistent cache is still the mitigation for repeat builds; on a
memory-tight host also bound the build itself (`GOMAXPROCS=2 go build -p 2 ./...`).

## CPU and process limits (`HARNESS_SANDBOX_CPUS`, `HARNESS_SANDBOX_PIDS`, opt-in, per slot)

Unset, the wrapper bounds neither: CPU is unlimited, and processes get
podman's own default of 2048 under runc and no limit at all under gVisor
(measured 2026-12-05: 120 processes started under gVisor even with
`--pids-limit 50`). Set them in the runner's environment, like
`HARNESS_SANDBOX_MEMORY`; `none` states the default.

| | runc | gVisor |
|---|---|---|
| `HARNESS_SANDBOX_CPUS=N` (e.g. `1.5`) | `--cpus N` | `CPUQuota=N×100%` on the systemd scope (created for it even under `HARNESS_SANDBOX_MEMORY=none`), probed first like the memory bound: a scope whose `cpu.max` does not read back a quota exits 2 |
| `HARNESS_SANDBOX_PIDS=N` | `--pids-limit N` | **no effect**: the agent's processes run inside the sentry and are not host tasks, so neither podman's limit nor the scope's `TasksMax=` counts them. The wrapper warns and the log line reads `pids=N(ignored)`; the memory bound is what ends a runaway fork there (the whole session) |

Measured 2026-12-05 through the wrapper: a fixed shell loop took 1.45s under
gVisor and 3.52s with `HARNESS_SANDBOX_CPUS=0.5` (runc: 1.48s and 3.45s); under
runc the container's `cpu.max` read `100000 100000` for `=1` and `pids.max`
`64` for `HARNESS_SANDBOX_PIDS=64`, and forks past it failed. A value that is
not a number of CPUs of 0.01 or more, or not a whole number of processes above
zero, exits 2. The log line adds `cpus=N` and `pids=N` when set. A limit set
too low fails parallel builds (`cargo -j`, node workers) at fork or slows them
down; it protects the host and the other tasks, not the task's own tree.

**What the agent sees.** Under gVisor neither limit is visible inside: they
are enforced by the systemd scope outside the sandbox, and gVisor's own
`nproc`, `/proc/cpuinfo`, `/proc/meminfo` and cgroup files report the host
(measured 2026-12-05 on a 4-CPU, 16 GB host with `HARNESS_SANDBOX_CPUS=1`
and `HARNESS_SANDBOX_MEMORY=1g`: `nproc` 4, `MemTotal` 16 GB, the cgroup
memory limit 16 GB and no CPU quota). Running runsc with real cgroups instead
of `ignore-cgroups` fails rootless (podman passes it no cgroup path). Under runc
`nproc` and `MemTotal` show the host too, but the container's cgroup files
carry both limits, which cgroup-aware tools read.
- **CPU:** a [toolchain](#toolchains---toolchainname-opt-in) entry hands
  the limit to its tools through the `{CPUS}` placeholder: the limit rounded
  up (`1.5` → `2`), allowed in `env` only, and the entry's line left out when
  no limit is set. The shipped `rust` entry sets `CARGO_BUILD_JOBS={CPUS}` and
  `go` sets `GOMAXPROCS={CPUS}`, in both runtimes, so cargo and Go do not start
  one job per host CPU against the quota (measured under gVisor with
  `HARNESS_SANDBOX_CPUS=1.5`: `nproc` 4, `CARGO_BUILD_JOBS=2`). The wrapper
  sets no tool's variable itself; a tool no entry covers still sizes itself by
  the host's count, and a new entry adds its own line (`UV_THREADPOOL_SIZE`,
  `MAKEFLAGS=-j{CPUS}`, …). (Pinning
  the sandbox to that many cores would fix `nproc` itself — gVisor follows
  its CPU affinity — at the cost of sandboxes crowding the same cores.)
- **Memory:** nothing tells the agent. A tool that sizes itself by total
  memory (Node's heap, a parallel build) plans for the host's, and under
  gVisor reaching the bound ends the **whole session**. Leave headroom in
  `HARNESS_SANDBOX_MEMORY` there, or bound the tool itself (`cargo -j`,
  `--max-old-space-size` for that one command; a global `NODE_OPTIONS` would
  bound the node-based agents too).

## gVisor runtime (`--runtime=gvisor`, opt-in)

`--agent-arg --runtime=gvisor` runs the container under gVisor's `runsc`
instead of podman's default runc: the agent's syscalls are served by gVisor's
sentry, a user-space kernel, so a host kernel bug is no longer one syscall
away. `--runtime=runc` states the default; the two together exit 2, as does
any other value. Without the flag nothing changes.

**Install.** Take the release tarball (`gvisor.tar.zstd` from
`https://storage.googleapis.com/gvisor/releases/release/latest/<arch>/`, with
its `.sha512`) and unpack it anywhere, keeping `gvisor-bin/` beside `runsc`
(runsc runs helpers from there). Point the runner at it with
`HARNESS_SANDBOX_RUNSC=/path/to/runsc` in the runner's environment, or put
`runsc` on its `PATH`. Neither exits 2. **Rebuild the image** (`build.sh`):
the firewall script it bakes in gained the gVisor backend. An older image
fails closed under `--runtime=gvisor`: its script calls nft, gVisor refuses
it, and the entrypoint will not start the agent.

**What changes** (design and measurements:
`docs/superpowers/specs/2026-11-29-sandbox-gvisor-runtime-design.md`):

- podman gets `--runtime <runsc> --runtime-flag ignore-cgroups` (rootless
  runsc cannot create its cgroup through systemd), plus `net-raw` in proxy
  mode (gVisor's iptables needs it; the agent never holds `CAP_NET_RAW`) and
  `host-uds=open` when claude's credential relay socket or the
  [host HTTP](#host-http-services-harness_sandbox_host_http-opt-in-per-slot)
  pipe's sockets are mounted (runsc refuses host unix sockets otherwise).
- The proxy firewall switches to `iptables-legacy` (gVisor has no nft), ends
  with a TCP RST plus DROP instead of an ICMP REJECT, and treats a failed IPv6
  rule as fatal (the container has live IPv6). A direct DNS lookup by the agent
  therefore times out instead of failing at once.
- **`--firewall` (ip mode) exits 2**: gVisor has no ipset. Use the proxy (the
  default) or `--no-firewall`.
- **codex, agy, opencode and kiro need `--isolated-state`, else exit 2.** They
  guard their state with file locks (SQLite databases, codex's writer locks),
  and gVisor keeps the locks a container takes to itself: a lock a host process
  holds is granted again inside, so both write at once. Measured 2026-12-30
  (runsc release-20261214.0): two sandboxed opencodes and one on the host,
  sharing a copy of `opencode.db`, corrupted it in about 75 s, and under runc
  the same test left it intact. To resume conversations, use runc. claude
  and pi are not refused: their state held no SQLite database when checked.
- **Memory** is bounded by a systemd user scope, not `--memory` (which gVisor
  ignores): podman is exec'd under `systemd-run --user --scope -p
  MemoryMax=<HARNESS_SANDBOX_MEMORY> -p MemorySwapMax=0` with
  `--cgroup-manager=cgroupfs`, so conmon and the sentry are inside the bound.
  Reaching it ends the **whole session** (measured: a 4 GiB allocation under
  the default 3g, scope `oom-kill`, wrapper exit 137, nothing left), where runc
  kills only the largest process. The sandbox's own processes count too; an
  idle one measured 48 MB. Before starting, the wrapper creates a scope with
  the same bound and reads `memory.max` back from inside it; a user manager
  that cannot enforce it (no memory controller delegated: the bound would be
  accepted and ignored) or is unreachable → exit 2.
  `HARNESS_SANDBOX_MEMORY=none` starts without a bound.
  From systemd 254 `systemd-run` expands `${NAME}` in the command it runs,
  and the agent's argv is part of it: until 2026-12-05 an argument holding
  `${…}` reached the agent with the host's value, or empty (measured on
  systemd 262). The scope now gets `--expand-environment=no` when
  `systemd-run --version` reads 254 or later; older ones have no such option.
- **A runner restart still ends the task.** The scope is `BindsTo=` the
  `.service` unit the wrapper runs in (read from `/proc/self/cgroup`), so
  stopping or restarting the unit stops the sandbox (measured both with a
  stand-in unit: no container or sentry left; `systemctl --user restart`
  returned 0 and the unit came back). Started outside a unit, there is no
  binding.
- **A server on the host's loopback** is reached through an address, not a
  forwarded port: gVisor's netstack owns the sandbox's loopback, so runc's
  `-T` forward is never reached (measured: refused). pasta's
  `--map-host-loopback 169.254.1.3` makes that address the host's loopback,
  and the CID handed to the container names it
  (`ws:169.254.1.3:<port>-…`). It reaches **every** port on the host's
  loopback (measured: an unrelated 127.0.0.1 listener answered with no
  firewall), so the one-port limit is the firewall's server carve-out, and the
  proxy never connects to `169.254.0.0/16`, whatever the allowlist says. Hence only with a firewall: under
  `--no-firewall` the wrapper warns and forwards nothing, and harness-cli does
  not connect; an IPv6-loopback server (`[::1]`) warns too. Measured through
  local-harness: proxy mode connected, and `169.254.1.3:8081` (a host-loopback
  listener) was blocked; `probe.sh`'s `server_other_port` measures the same.
- The runner log's line adds `runtime=gvisor` and, with a bound,
  `mem=<size>(scope) bind=<unit>|none`.

**If a sandbox wedges.** gVisor can hang in its network stack in a way
SIGKILL does not reach; `podman rm -f` then fails ("given PID did not die").
An ICMP REJECT did this, which is why the firewall never sends one. The reaper
handles it: after a failed removal it kills the container's `State.Pid` (the
`gvisor_sentry` process) from podman's user namespace, and logs `sentry kill`
then `removed` to `${TMPDIR:-/tmp}/sandbox-reaper.log`. By hand:
`podman unshare kill -9 $(podman inspect -f '{{.State.Pid}}' <container>)`.

## Firecracker runtime (`--runtime=firecracker`, opt-in, stage 3: bash, claude, pi, opencode, live sync)

`--agent-arg --runtime=firecracker` runs the task in a Firecracker microVM of
its own instead of a container: its own kernel, its disks made per run, and
egress filtered outside the guest. It is rootless: the VM, its network and
the CONNECT proxy run in a user and network namespace of the run's own.
It runs the `bash`, `claude`, `pi` and `opencode` agents so far, with
harness-cli bridged in as under the other runtimes (`--omit-harness-cli`
drops it). Design:
`docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md`.

**Install.** `scripts/sandbox/firecracker-setup.sh` does it: it downloads the
Firecracker release binary (`firecracker-v1.18.0-<arch>.tgz` from GitHub
releases, checked against the release's checksum) and a guest kernel (the
Firecracker CI's `vmlinux-6.1.155`, checked against a checksum pinned in the
script) into `~/.local/state/harness/sandbox/firecracker/v1.18.0/`, points
`HARNESS_SANDBOX_FIRECRACKER` and `HARNESS_SANDBOX_FC_KERNEL` at them in the
[settings file](#settings-file-configharnesssandboxconf) (no runner restart;
a setting already naming another existing file is kept unless `--force`), and
then lists everything still missing, at once; `--check` only lists. It
installs no package. The kernel comes from the bucket Firecracker's own CI
uses, not a release, so its URL may change; a file that does not match the
pin is refused. By hand: the same two settings (or `firecracker` on the
runner's `PATH`), in the settings file or the runner's environment.

What the check looks for, which the wrapper also refuses to start without
(exit 2 naming it): a usable `/dev/kvm` (readable and writable by the user),
`pasta`, `nft`, `unshare`, `nsenter`, `ip`, `mkfs.ext4`, `debugfs`, `e2fsck`
and `dumpe2fs` on `PATH`, Landlock among the host kernel's LSMs, the sandbox
image (`build.sh`), and `make build` (it builds `bin/sandbox-vm` and the
static guest helper `bin/sandbox-vm-init`).

**What happens.**
- The guest's root is built once per image from the sandbox image itself
  (`podman export` into an ext4 image, cached in
  `~/.cache/harness/sandbox/firecracker/` by image ID and helper; a rebuilt
  image builds a new one, about 9 s).
- The worktree and the repository's git directory become per-run disks
  mounted at the same paths as on the host. git reads in the guest and does
  not write (`git commit` fails).
- **The worktree is a copy.** What the agent changes comes back to the host
  while it runs and when it ends, never the other way. Every 5 s
  (`HARNESS_SANDBOX_FC_SYNC_INTERVAL`, seconds; `0` = only at the end) the
  guest sends what changed: a file once it has been left alone for 2 s, so
  one being written waits; everything still different at the end. A host
  file changed since the guest's last version reached it is kept and the
  conflict logged once by path (`[sandbox-vm] sync: conflict …`).
  `--writable` limits what may come back; `.git` never does; symlinks come
  back only if they stay inside the tree; fifos and sockets are not carried.
  Up to 2 GiB per run, counting each path once at its latest size.
- The guest reaches only the proxy (the same allowlist inputs as the other
  runtimes; `--allow-domain` and `--allow-net` work), on the tap address. No
  DNS, no other port, no direct egress. The proxy never connects to the
  namespace's gateway address (usually the LAN router's), which pasta maps to
  the host's loopback.
- The proxy and firecracker are jailed: a tmpfs root holding only what they
  need, no capabilities, Landlock and a PID namespace. A compromised proxy or
  VMM cannot read the home.
- CPUs: `HARNESS_SANDBOX_CPUS` rounded up (2 when unset), and the guest sees
  them. Memory: `HARNESS_SANDBOX_MEMORY` (3g; `none` exits 2: a VM needs a
  size). `HARNESS_SANDBOX_PIDS` has no effect yet (logged).
- The runner log's line adds `runtime=firecracker vcpus=<n> worktree=copy
  sync=<n>s` (`sync=end` for an interval of 0),
  and `server-forward=<proto>/<port>` when harness-cli can reach the server.

**harness-cli.** The guest gets the host's harness-cli at
`/usr/local/bin/harness-cli` and the task's `HARNESS_*` environment, as a
container does. The binary is on a read-only disk built from the host's copy
at start (cached in `~/.cache/harness/sandbox/firecracker/progs-*.ext4` by
content; one unused for a day is removed by the next build), so a `make
build` during the run does not reach it, as with podman's single-file mount.
The `HARNESS_*` values never touch a file: the run config names them, and
`sandbox-vm` hands the values over vsock. The guest reaches the harness
server through one forward rule in the run's network namespace, for the
server's one address, protocol and port and nothing else:
- a server on another host: at its IPv4 address, as the task's CID names it;
- a server on the host's `127.0.0.1` (a dummy or local harness): at the
  namespace's gateway, which pasta maps to the host's loopback; the guest's
  `HARNESS_SERVER_CID` names that address. The mapping reaches every port of
  the host's loopback, so the rule's port is the whole limit.

A server the guest cannot be pointed at warns and forwards nothing (the
task runs; its harness-cli does not connect): a host name (the guest has no
DNS), IPv6, a loopback address other than `127.0.0.1`, and an address of the
host itself, which pasta copies into the namespace, so traffic to it never
leaves (measured). A server at the host's default gateway address is not
forwarded either (`sandbox-vm` warns): pasta maps that address to the host's
loopback. `HARNESS_PROXY_VIA_RUNNER` (a runner that listens) is not supported
here; under podman it is (`sandbox-security.md`, "Under a runner that listens").

**Agents and their state.** The agent's program is the host's (claude's
binary, opencode's, pi's whole package), on the same program disk as
harness-cli. Its state is a disk of its own, made per run and mounted at the
agent's home; it holds copies only, and nothing on it comes back to the host:
- **default:** claude and pi get what credential injection gives a container
  (claude: copies of `~/.claude.json` and `settings.json`, `CLAUDE.md`,
  `skills/`, `agents/`, `commands/`, `hooks/`, `plugins/`; pi: `settings.json`,
  `agent/bin` and the generated `models.json`), and no conversation store and
  no credential. opencode gets `~/.config/opencode`, `~/.cache/opencode`,
  `~/.local/state/opencode` and its login, `~/.local/share/opencode/auth.json`
  when there is one, and none of its sessions (`opencode.db`, `storage/`,
  `snapshot/`).
- **`--isolated-state`:** the seed only, as for a container; the credential
  is the seed's unless `--inject-auth` is passed too.

Symlinks in what is copied are followed, each one counted; one that leads
nowhere is left out with a warning, and more than 4 GiB to copy stops the run
(the largest entry is named). An agent with nothing to copy still gets an
empty state disk, so its home in the guest is the user's. The
runner log adds `firecracker: state disk from <n> entries, <m> MiB`, and the
summary reads `history=none` (`isolated` with the flag) and, for opencode,
`auth=copy`. A conversation never enters the VM, so resume arguments
(`--continue`, `--resume`, …) exit 2.

**Credential injection.** As for a container, claude and pi never hold their
credential: the proxy in the run's network namespace serves the injector
beside itself, on `169.254.200.1:18081`, the only other port the guest
reaches. claude's requests go on to the host relay (its socket bound into the
proxy's jail); pi's key reaches the proxy from the wrapper's environment by
name, never through a file, and leaves `sandbox-vm`'s environment before
anything else starts. The proxy's jail gets the host's CA bundle, read-only,
for pi's provider.

**The run archive.** With `--isolated-state` and `HARNESS_SANDBOX_RUN_ARCHIVE`,
the reaper reads the state disk out (with the rescue's bounds: a file over
256 MiB is left out and listed in `skipped.txt`) into `state.tar`; if that
fails the disk itself is kept as `state.ext4`. Read either; do not run what
is in them.

**Cancel and rescue.** When the session is ended, the guest stops the agent
(SIGHUP, up to 300 ms, then SIGKILL) and sends its changes back at once
(measured before that stop step was added: 20 files in 53 ms). If the VM is
killed before that finishes, the reaper reads the worktree disk and keeps
whatever did not reach the worktree in
`~/.local/state/harness/sandbox/rescue/<task-id>-<UTC time>/`: changed files
at their paths and `deleted.txt` for removals. It never writes into the
worktree, which the runner may already have removed. Files over 256 MiB, or
past the 2 GiB total, are listed in `skipped.txt` instead. The runner log
names the directory as the session ends (`[sandbox-vm] ending: …`); the
reaper's log (`${TMPDIR:-/tmp}/sandbox-reaper.log`) and, with an archive,
`run.txt` record what was kept. A rescue that fails (no free space, a disk
e2fsck cannot read) keeps the worktree disk itself in that directory, with
its `record.json`. The rescue unpacks the disk beside it, on disk, bounded
by the disk's real data plus a margin, and needs that much free space plus
1 GiB. Nothing prunes the directory. Read what is in it; do not run it.

**No way in for `exec` and `forward`.** A bare `harness-cli exec` or `forward`
on such a task is refused; `--host` (its own capability) runs the command, or
opens the forward's sockets, on the runner's host, not in the guest.

**Host-side operations see the copy.** `harness-cli file push`/`pull`,
`exec --host` and `git diff` act on the host worktree: a pushed file does not reach
the guest (and the guest's later version of it is then a conflict), and
`pull`/`diff` show what has come back so far: the guest's changes up to a
few seconds ago (all of them only once the session ends, or never during it
with an interval of `0`).

**Refused (exit 2) so far:** codex, agy, kiro; resume arguments;
`--mount-auth`, `--token-auth`, `--history-window`, `--memory-seed`,
`--toolchain`; `HARNESS_SANDBOX_HOST_HTTP`; `--firewall`, `--no-firewall`;
NoWorktree tasks.

Measured 2026-12-05 through the wrapper (Firecracker 1.18.0, CI kernel 6.1,
warm rootfs): a one-shot returns its output and exit code in about 1.3 s
directly and 6 s through the wrapper; an interactive session gets a real PTY
and follows resizes; `curl` reaches an allowlisted host (200) and nothing
else; a session SIGKILLed after writing 20 files left them in the rescue
directory and no process behind. A tool that restores mtimes (`tar x`,
`cp -p`) can bring back a same-size change unseen: the copy is compared by
size, mode and mtime to the second.

Measured 2026-12-05 for the harness-cli bridge, through the wrapper: against
a server on another host (ws), `harness-cli whoami` in the guest answered as
the task, the server's other port (ssh) and direct internet were blocked;
against a dummy harness on the host's loopback, `harness-cli ls` answered over
ws and over udp, and another host-loopback listener was blocked; through the
dummy's runner (a one-shot that ran the wrapper), the guest's harness-cli
authenticated as that task. A changed harness-cli built a new
program disk and kept the old one. The first run, building the program disk,
took 17 s through the wrapper.

Measured 2026-12-06 for the live sync, an interactive bash in the VM: a file
written in the guest was in the host worktree 6 s later, an appended line 5 s
later; a host edit of that file, then a guest one, kept the host's and logged
one conflict line; a file rewritten every 0.5 s for 8 s reached the host only
after the loop stopped (5 s later), with no limit refusal; a session hung up
right after writing a file still delivered it in the final sync, and no rescue
directory was made; with an interval of `0` nothing arrived before the end.

Measured 2026-12-06 for the agents, through the wrapper: a claude one-shot
(`--model haiku`, `stream-json`) returned 21 lines, every one JSON, ending in
a successful result, its requests `INJECT POST … /v1/messages -> 200` through
the relay, and no `.credentials.json` in the guest; an interactive claude
opened without the trust dialog, ran a command and rewrote `~/.claude.json`;
a pi one-shot answered through the injector (`INJECT POST openrouter.ai … ->
200`); `opencode run` answered and created `opencode.db` in the guest; claude
with `--isolated-state --inject-auth` and an archive left `state.tar` holding
the run's conversation; through a dummy harness's runner, a claude in the VM
answered with its own task id from the bridged harness-cli. A host hook whose
script lives outside the copied directories fails in the VM, as it does in a
container (`docs/backlog.md`).

## History window (`--history-window`, claude / pi / codex, opt-in)

Mount auth puts the agent's whole config directory in the container: every
conversation you ever had with that agent, plus the settings and hooks your
host agent later loads. With `--history-window` the container instead sees
**only this task's conversations** (the ones whose cwd is this worktree), and
those stay in the host's normal store. A later run without the flag, or your
own unsandboxed agent in that worktree, resumes them as if the sandbox had not
been there.

| agent | config dir in the container | the window (host, rw) | from the host, singly |
|---|---|---|---|
| claude | empty per run (`~/.claude`, `~/.claude.json` = `{}`, seeded like token auth) | `~/.claude/projects/<cwd with every non-alphanumeric byte as ->` | `.credentials.json` (rw) only under `--mount-auth`; nothing under the default injection or `--token-auth` |
| pi | empty per run (`~/.pi`) | `~/.pi/agent/sessions/--<cwd, / \ : as ->--` | `settings.json` and `agent/bin` (ro); `auth.json` (rw) only under `--mount-auth`, otherwise the injected `models.json` (ro) |
| codex | empty per run (`~/.codex`) | a per-task directory at `~/.codex/sessions` (below) | `auth.json` (rw), `config.toml` (ro), `thread-writer-locks/` (rw) |

The empty config dir is a host temp dir (`${TMPDIR:-/tmp}/harness-sandbox-root.*`)
that the reaper removes. Everything else the agent keeps there — claude's
auto memory, prompt history, `/rewind` checkpoints, user `CLAUDE.md`, skills,
plugins, MCP config — starts empty every run and is discarded. A selected
read-only memory seed can be supplied separately (see [Selected memory](#selected-memory---memory-seeddir-opt-in)).

- **Enabling it:** per task, `--agent-arg --history-window` (the CLI, the TUI
  session popup's args field, the WebUI). A slot's `--agent-args` does not work:
  it reaches the default profile only. To add it to an existing task, resume
  it with the flag: TUI `y` puts the resume on the command line with the
  task's args, to append `--agent-arg --history-window` to; the WebUI's
  Resume… has an args box prefilled the same way. **A CLI plain resume does
  not carry it** (see [Resuming keeps the args](sandbox-security.md#resuming-keeps-the-args)): resuming that way without the
  flag runs that turn shared. Nothing fails; the runner log's
  `history=shared` is the only trace.
- **Refused (exit 2, no container):** opencode (one SQLite DB for every
  session), agy (not measured), kiro (not implemented), bash; a cwd that is not a linked worktree
  (under `--no-worktree` the window would hold every task's conversations);
  a claude directory name over 200 bytes (claude hashes those); a missing
  credential file; for codex, a state dir on another filesystem from
  `~/.codex`. Never a silent fallback to the shared mode.
- **claude's credential file is mounted on its own.** claude replaces
  `.credentials.json` on every write, which a single-file mount cannot take,
  but its writer then falls back to writing in place (`EBUSY` is in its
  fallback set; read from claude 2.1.310, and measured on `~/.claude.json`,
  2026-10-26). Accepted risk: a crash between the truncate and the write leaves
  an empty credential file and you log in again. Re-check after a claude
  update (spec gate V2).
- **codex has no per-cwd directory** (rollouts are filed by date, with the cwd
  in their first line). The window is
  `${XDG_STATE_HOME:-~/.local/state}/harness/sandbox/codex/<task-id>/`,
  rebuilt at every start from hardlinks to the host rollouts of this cwd and
  removed by the reaper after the run — unless it holds a rollout that never
  reached the host, which is then kept and logged rather than deleted.
  The reaper links the container's new rollouts back every 5 s and once more
  after exit. It never overwrites a host file, never follows a symlink in the
  per-task directory, does not put back a rollout you archived or deleted on
  the host, and links a file only if its first line names this cwd. Then it has the **host's** codex re-index this cwd
  (`codex app-server`, one `thread/list` with scan-and-repair), because
  `resume --last` trusts the host's state DB and that DB never saw a thread
  the container created. Limits: a host `resume --last` issued *while* the
  window task runs does not see its new thread yet; after a backtrack (revert)
  in an interactive codex session in the window, the host may continue the
  pre-revert file; the shared lock dir shows every host thread's id (not its
  content); a container can rewrite a rollout's first line after it was
  linked. The last two sit inside this kit's threat model (accidental blast
  radius, not a hostile agent).
- **Every container runs in the host's timezone** (`--tz=local`, all modes,
  when the host has `/etc/localtime`):
  codex files rollouts by local time, and from the image's UTC they sorted
  hours behind the host's.

Design and measurements: `docs/superpowers/specs/2026-10-26-sandbox-history-window-design.md`.

## Port forwards into the container (`harness-cli forward`)

`forward <task-id> -L 3000` reaches the container's own `127.0.0.1:3000`, and
`-R` listens inside it, under every container mode (proxy firewall,
`--no-firewall`, gVisor), tcp and udp. The sockets belong to a helper run as
the agent's uid (`sandbox-connect-proxy forward-stdio`, from the image, started
through `podman exec` with the task's first forward and ended 60 s after its
last connection), so the container's firewall applies to them. No port of the
container is published and no pasta option changes. What it needs, how it is
measured and its upgrade steps:
[`scripts/sandbox/README.md`](../scripts/sandbox/README.md#forward-on-a-sandboxed-task);
the capabilities: [Capabilities](capabilities.md). The other direction, the
agent reaching an HTTP service on the host's loopback, is the next section, or
a `-R` from a client on that host.

## Host HTTP services (`HARNESS_SANDBOX_HOST_HTTP`, opt-in, per slot)

An HTTP service on the **host's loopback** — a local, OpenAI-compatible model
server, say — reachable from the sandbox at the same address. Set it in the
runner's environment:

```sh
HARNESS_SANDBOX_HOST_HTTP=8090/v1/          # PORT[/PREFIX][,PORT[/PREFIX]...]
```

The agent then reaches the host's `127.0.0.1:8090` as `127.0.0.1:8090` in the
container, so its configuration (a provider `baseURL` of
`http://127.0.0.1:8090/v1`) is the same inside and out. With a prefix only
paths under it are forwarded; anything else is answered `403` by the
container's proxy and never reaches the host. So is a protocol upgrade
(`Upgrade:`, e.g. a WebSocket) on any path: after a `101` the connection is a
raw byte stream no prefix check sees. Without a prefix every path is
forwarded, upgrades included. A port may be listed with several prefixes; listed both with and
without, it is refused.

```
agent ──http://127.0.0.1:PORT──▶ listener in the container's proxy (proxy uid; path check)
      ──/run/harness-host-http/PORT.sock (a directory only the proxy uid may enter)──▶
      sandbox-connect-proxy host-pipe on the host (copies bytes, parses nothing) ──▶ host 127.0.0.1:PORT
```

The container gets no route to the host's loopback: no pasta option, no
firewall change. What reaches the host is one socket per listed port. The
agent's own headers pass through (its key included, which the host service
checks); `Host` is `127.0.0.1:PORT`. Neither half cuts a silent connection, so
a model may take minutes before its first byte.

- **Per slot, not per task, on purpose.** A task's `--agent-arg` and the slot's
  `--agent-args` reach the wrapper as one argv, so a flag would let anyone who
  can create a task on the slot — another agent with the spawn cap included —
  open any HTTP service on the host's loopback.
- **Say `127.0.0.1`, not `localhost`.** The listener is IPv4 loopback, and
  `NO_PROXY` names `127.0.0.1` only; a `localhost` URL goes to the CONNECT
  proxy, which answers plain HTTP `405`.
- **Refused (exit 2, nothing created):** a malformed entry; a mode other than
  the proxy (`--firewall`, `--no-firewall`: the listener lives in the proxy);
  port 18080 (the proxy's) or 18081 (the injector's), in any configuration; the
  harness server's port when the server is on the host's loopback; no host
  binary, or one built before this feature; an image built before it (no
  `harness.sandbox.host-http` label); a host pipe that does not start (with
  its log's last line).
- **What it needs:** `bin/sandbox-connect-proxy` (`make build`, or
  `HARNESS_SANDBOX_RELAY_BIN`), and **an image rebuilt** with `build.sh`: the
  listeners live in the proxy binary and the socket directory's ownership in
  `entrypoint.sh`. An older image's entrypoint would leave the sockets open to
  the agent — a raw pipe to every path, past the prefix — so the wrapper
  refuses an image without the `harness.sandbox.host-http` label.
- **Under gVisor** podman gets `--runtime-flag host-uds=open`, as for claude's
  relay; the only host sockets in the container are the ones mounted.
- **Where to see it:** the runner log's line reads `host-http=<spec>`; the
  proxy log has `host-http: listening …` and one
  `HOST  <method> <port> <path> -> <status>` per request (`DENY  host-http …`
  for a refused path, `FAIL  host-http …` when the pipe is gone); the host pipe
  logs connection failures to `${TMPDIR:-/tmp}/sandbox-host-pipe-<task-id>.log`.
  `probe.sh` reports `host_http_<port>`, `host_http_<port>_outside_prefix` and
  `host_http_socket_dir`.

Design: `docs/superpowers/specs/2026-12-04-sandbox-host-http-design.md`.

## Isolated state and run archives (`--isolated-state`, `HARNESS_SANDBOX_RUN_ARCHIVE`, opt-in)

For an agent that reads text you do not trust. Under mount auth the container
writes the agent's host state, and some of that state is code the host's own
agent runs: opencode loads every file in `~/.config/opencode/plugins/` at
startup, so a file a sandboxed opencode leaves there runs under the next
`opencode` on the host (measured 2026-12-04, opencode 2.4.2). The same
directories hold every other session the host keeps.

`--agent-arg --isolated-state` (or the slot's `--agent-args`) applies one rule
to every agent: **what comes in is the seed, and nothing goes back.**

- **In.** Each of the agent's state paths (the "config mounted" column in
  [Supported agents](sandbox-agents.md#supported-agents)) is an empty per-run
  directory, `${TMPDIR:-/tmp}/harness-sandbox-root.*`, which the reaper removes
  once the container is gone (claude's `~/.claude.json` is a file holding
  `{}`). Nothing else of the host's agent state is mounted or copied: no
  credential file, no `settings.json`, `CLAUDE.md` or skills, no history
  window, no codex lock dir.
- **The seed** is `HARNESS_SANDBOX_ISOLATED_SEED=DIR` in the runner's
  environment, laid out like a home. For opencode talking to a local model
  through [Host HTTP services](#host-http-services-harness_sandbox_host_http-opt-in-per-slot),
  `DIR/.config/opencode/opencode.json` names the provider's `baseURL` and its
  key. Only the running agent's state paths are copied from it (so one seed
  serves every agent of a slot), with symlinks followed: the container could
  not follow a link to a host path. It is copied, never mounted, and its path
  is not in the container's environment. Set without `--isolated-state` it is
  ignored with a warning.
- **Out.** Nothing the run writes reaches the host's agent state: claude's
  `/model` carry-back and codex's rollout export do not run.
- **The credential is whatever the seed holds**, or the injector's, when the
  task also passes `--inject-auth` (claude, pi; see
  [Credential injection](#credential-injection---inject-auth-pi-and-claude-on-by-default)).
  Injection is not the default here, as it is otherwise for those two: a seed
  may point the agent elsewhere, and pi's injected `models.json` would hide
  the seed's. An agent the seed does not equip fails as one with no login does.
- **No resume.** There is no earlier session, so the agent's resume arguments
  (`--continue`, `-c`, `--resume`, codex's `resume`, … — the table's
  `A_RESUME_ARGS`) exit 2 up to a `--`. A resume of such a task from any UI
  therefore fails at start; open a new task instead.
- **No harness transcript.** `transcript ls/show` and the TUI's and WebUI's
  transcript views read the host's agent stores, which an isolated run never
  writes. Its record is the archive (below).
- **Refused (exit 2):** together with `--history-window` or `--mount-auth`
  (both mount host state); a seed that is not a directory.
- The runner log's line reads `auth=isolated` (or `auth=inject`),
  `history=isolated` and `archive=<run dir>|none`; `SANDBOX_HISTORY=isolated`
  in the container, which `probe.sh`'s `config_history` reports.

**The run archive.** `HARNESS_SANDBOX_RUN_ARCHIVE=DIR` in the runner's
environment keeps every run, isolated or not, in
`DIR/<task-id>-<UTC %Y%m%dT%H%M%SZ>/` (`pid<N>` in place of the task id
outside a runner; mode 0700; a name already taken gets `-2`, `-3`, …). It is
never mounted into a container, and its path is not in the container's
environment. `DIR` and the seed must be absolute paths outside the task
worktree (the worktree is the agent's to write); a `DIR` that is not, or that
cannot be made or written, exits 2 before anything is created. A refusal
after the per-run root exists removes it, with the seed's copy.

| file | what | written by |
|---|---|---|
| `run.txt` | the runner log's summary line, `start`, `end`, `container removed` or `kept` | the wrapper, then the reaper (the `container` line last: the archive is complete once it is there). `kept` means podman had not removed the container within 60 s; the reaper goes on trying and adds `container removed late <time>` when it is gone |
| `state.tar` | the per-run state root as the run left it | the reaper, under `--isolated-state` |
| `proxy.log`, `host-pipe.log` | copies of the run's logs | the reaper |
| `host-http/<port>-<n>.up`, `.down` | every byte of connection `n` to that host service, each direction, as forwarded | the host pipe, during the run (`HARNESS_SANDBOX_HOST_HTTP` only) |

- **Two kinds of record.** `state.tar` is what the agent could write: a
  hijacked agent can edit its own state. `proxy.log` and `host-http/` it can
  only shape by the connections it makes: the proxy log is mounted read-only
  for the agent (since 2026-12-05; before, it could rewrite it), and
  `host-http/` is written on the host and the agent cannot touch it. A capture file that cannot be written closes that
  connection instead of letting it go on unrecorded.
- **Read `state.tar`; never run an agent on it.** It holds whatever the run
  planted (a plugin, an extension, a hook, a poisoned session). Unpack it
  somewhere that is not an agent's home; for opencode, read `opencode.db`
  with `sqlite3`.
- `host-http/` holds the agent's requests as sent, its `Authorization` header
  (the host service's key) included, and `state.tar` holds the seed's copy:
  whatever key the seed carried is in the archive twice. Share an archive
  with that in mind.
- Nothing prunes the archive or bounds its size.
- **A runner restart still completes it.** The reaper that writes
  `state.tar`, the log copies and the `end`/`container` lines, and that removes
  the container and the per-run root, runs in a systemd scope of its own when
  the wrapper runs inside a service, so stopping the runner's unit does not
  take it along (outside a service, or without a user manager to make the
  scope, it is a plain `setsid` process as before). Until 2026-12-05 it was in
  the unit's cgroup and died with it: measured with a stopped unit, `run.txt`
  held only `start`, `state.tar` and `proxy.log` were missing, and the per-run
  root (with the seed's copy), the seccomp file, the cidfile and a stopped
  container were left behind. Measured after the change, runc and gVisor: a
  stopped unit's run archived complete, ending `container removed`, with
  nothing left.

Design: `docs/superpowers/specs/2026-12-04-sandbox-isolated-state-design.md`.

## Credential injection (`--inject-auth`, pi and claude, on by default)

The agent gets a placeholder key and an API base URL on loopback, where the
proxy's injector listens; the real credential is added to each request
outside anything the agent's uid can read, and the request goes on over TLS.
The credential is in no file the container sees, in no environment the agent
can read, and on no argv. Two ways, chosen per agent:

| | pi | claude |
|---|---|---|
| credential | a static provider key (`auth.json`, `api_key`) | the OAuth access token in `~/.claude/.credentials.json`, 8 hours long, which the host's claude refreshes |
| who adds it | the proxy, under its own uid (`SANDBOX_INJECT_KEY`, dropped from the entrypoint's environment before the agent starts) | a relay on the HOST (`bin/sandbox-connect-proxy relay`), which re-reads the file per request; the container never holds it |
| agent config | a generated `models.json` (ro): the provider's `baseUrl` on loopback, a placeholder `apiKey` | `ANTHROPIC_BASE_URL` on loopback and a placeholder `CLAUDE_CODE_OAUTH_TOKEN`, plus `CLAUDE_CODE_SUBSCRIPTION_TYPE` / `CLAUDE_CODE_RATE_LIMIT_TIER` copied from the host's login |
| per-run config root | the host's **whole** sessions store (rw), `settings.json` and `agent/bin` (ro); no `auth.json`, no `extensions/` | the host's **whole** `projects/` (rw); copies of `~/.claude.json` and `settings.json` (rw, discarded); `CLAUDE.md`, `skills/`, `agents/`, `commands/`, `hooks/`, `plugins/` read-only; no `.credentials.json` |

With `--history-window` too, the store narrows to this cwd's directory and
claude's copies and read-only config are left out (the window carries no host
settings).

- **What it protects, and what not:** the credential cannot leave the
  container to be used later or elsewhere. The agent can still **spend** it,
  on the requests the rules below allow, while the container runs. claude's
  refresh token is not in the container in any form.
- **Only the requests the rules name go out with the credential.** A rule is
  `METHOD /PREFIX`: that method, on the prefix and the paths under it (clean
  paths only: no `.`/`..` segments, no percent-encoding). Anything else, and a
  protocol upgrade (`Upgrade:`) on any path, is answered `403` with a `DENY`
  line, without the credential being read or the provider contacted. Before
  2026-12-20 every path went out with it: `/cdn-cgi/trace` on the provider's
  CDN answered with the egress address, and a pi agent read openrouter.ai's
  `/docs` through the injector; a path on that host that echoed request
  headers would have handed the agent the credential.
  - **claude** (the relay, on the host): `POST /v1/messages`, which covers
    `/v1/messages/count_tokens`. Measured 2026-12-20 (claude 2.1.353): a
    one-shot, the same with `--nonessential-traffic`, and an interactive
    session with `/model`, `/context`, `/compact` and a WebFetch sent nothing
    else through the relay. claude's telemetry and WebFetch's preflight
    do not use the base URL; they go to the CONNECT proxy.
  - **pi** (the injector in the container): `POST <base path>/chat/completions`,
    `POST <base path>/responses` and `GET <base path>/models` when the
    provider's API is `openai-completions`, which is openrouter's
    (`/api/v1/...`). The proxy logs of 2026-12-20 held one pi session: 125
    `chat/completions`, 9 `responses` and 2 `models` requests beside the
    agent's own browsing. One session cannot tell pi's requests from the
    agent's, and pi is expected to fetch the model list (operator,
    2026-12-20), so the two are allowed: neither returns the egress address,
    and `responses` spends the key as `chat/completions` does. For a provider whose `models.json` names another API,
    no path is known and the wrapper exits 2 unless the setting below names one.
    A model whose own API differs from its provider's (openrouter's
    `anthropic/*` models speak `anthropic-messages` in pi 1.4.0) is not
    caught there: its requests are refused with `DENY` lines until the
    setting names their path.
  - **More**, for an endpoint a new agent release calls:
    `HARNESS_SANDBOX_INJECT_ALLOW_<AGENT>='METHOD /PREFIX[,METHOD /PREFIX...]'`
    (`_CLAUDE`, `_PI`) in the runner's environment or the
    [settings file](#settings-file-configharnesssandboxconf), added to the
    default. Before anything starts the wrapper has the host's
    `sandbox-connect-proxy inject-allow-spec` check the rules: a malformed
    one exits 2 with its reason, and so does a binary built before the rules
    (it does not know the subcommand: `make helpers`). For a relay the wrapper did not start
    (`HARNESS_SANDBOX_RELAY_SOCKET`, below) the setting is not applied (a
    warning says so): that relay takes `kvm-runner.py relay up --allow`.
  - **Not covered:** a host the agent reaches by CONNECT (`--allow-domain`,
    `--default-domains`, a toolchain's `allow_domains`). The proxy sees only
    the host there, not the path, so a Cloudflare-fronted host's
    `/cdn-cgi/trace` still shows the agent the egress address.
- **Nor a request whose body has the provider contact others.** An allowed
  request can ask the provider to fetch a page, connect to an MCP server or
  download an image; that traffic leaves from the provider, past the sandbox's
  allowlist, and an agent that writes its own HTTP is not bound by the
  settings of claude or pi. So whoever adds the credential reads the body
  first (since 2026-12-24) and answers `403` with a `DENY` line giving the
  reason, without reading the credential. Refused, anywhere in the body:
  - a tool of a type not known to run in the client (`web_fetch_*`,
    `code_execution_*`, `mcp_toolset`, `openrouter:*`, `mcp`, `file_search`,
    `code_interpreter`, …). The known types are a list in
    `cmd/sandbox-connect-proxy/inject_body.go`, so **a client tool type a new
    agent release introduces is refused until it is added there**;
  - `mcp_servers`; OpenRouter's `plugins` other than `web`, its `preset` field
    and `@preset/…` models, its `openrouter/fusion` models, and a stored
    `prompt` id; `search_parameters`; and models known to open web pages by
    themselves (`…deep-research`);
  - an image, document, audio or video given by URL. Inline ones (base64,
    `data:`), which is what claude and pi send, pass;
  - a body that could be read two ways: compressed, not UTF-8 JSON, a key given
    twice in one object. Also one over 64 MiB or 262144 values, a message batch, and an endpoint
    with no body rules (`/chat/completions`, `/responses`, `/messages` and
    `/messages/count_tokens` have them). Such an endpoint is let through,
    **unread**, by a rule naming it exactly in
    `HARNESS_SANDBOX_INJECT_ALLOW_<AGENT>`; a rule for a path above it is not
    enough. A batch never is.

  **Web search passes**, because claude's WebSearch is the provider's
  `web_search`. `--agent-arg --no-web-search` refuses it for one task (a
  slot's `--agent-args` for all of its default profile's): `web_search*`
  tools, `web_search_options`, the `web` plugin, `:online` models and models
  that search by themselves (`perplexity/…`, `…-search-…`). The flag
  exits 2 in a run without injection, where nothing reads the requests. The
  log line reads `web-search=on` or `=off`. What this check does not stop is
  in [Security model](sandbox-security.md#what-the-provider-does-for-the-agent).

  The request is held until its body has arrived and is then sent on
  unchanged; the answer streams as before. All requests in flight may hold
  256 MiB together, past which one is answered `503`.

  Measured 2026-12-24 through the wrapper: claude 2.1.357 with WebSearch,
  WebFetch, an image, a PDF, a stdio MCP server and `/compact`, and pi 1.4.0
  with its tools and an image, ran with none of their own requests refused,
  while the same runs' hand-written requests for a web fetch, an MCP server,
  an image by URL, a doubled key and a gzip body got `403`: under podman, under
  Firecracker, and behind `HARNESS_SANDBOX_RELAY_SOCKET`.
- **The agent's own API hosts leave the allowlist.** The injector reaches the
  provider as the proxy uid, which the allowlist does not govern, so the agent
  needs no route there and gets none (measured: pi and claude, one-shot with a
  tool call and interactive, answered with their API hosts absent and no
  `DENY` logged).
- **claude's token refresh stays with the CLI.** The refresh token rotates on
  every use, so the relay never refreshes it itself: when the access token is
  within 5 minutes of expiry it runs the host's `claude auth status --json`
  once (serialised across relays by a lock file), which refreshes it and writes
  the file back (measured 2026-10-29, claude 2.1.312, with the token one minute
  past expiry and with three minutes left).
- **claude's model and tier come from two undocumented variables.** With a
  placeholder token alone claude does not know the subscription: it labels
  itself "Claude API" and defaults to Sonnet where the host defaults to Opus.
  `CLAUDE_CODE_SUBSCRIPTION_TYPE` and `CLAUDE_CODE_RATE_LIMIT_TIER` fix that
  (read from the claude 2.1.312 binary; measured). A placeholder credential
  FILE does not work: claude then checks the login directly at
  api.anthropic.com, past the base URL, and fails. If a claude update drops
  those variables, sandboxed claude falls back to the API defaults, with no
  error. `/model` and `--model` work as usual; `/model`'s "saved as your
  default" lands in the per-run copy of `settings.json` and is discarded.
- **What it needs:** the default `--firewall-proxy` mode (`--firewall` and
  `--no-firewall` exit 2: pass `--mount-auth` with them). pi: a
  `defaultProvider` in `~/.pi/agent/settings.json` whose `auth.json` entry is
  an `api_key`, and a known base URL for it — from the host's `models.json`,
  else built in (openrouter only, the provider measured). claude: a `/login`
  session in `~/.claude/.credentials.json` and the host claude at
  `~/.local/bin/claude`. Both: `bin/sandbox-connect-proxy` (`make build` or
  `make helpers`), which checks the rules below (and is claude's relay). Any
  of these missing exits 2 with the reason and "pass --mount-auth". Never a
  silent fallback to mounting the credential.
- **Where to see it:** the runner log's line reads `auth=inject`; the proxy log
  has `inject: listening … allow=<rules> body=checked,web-search=<on|off>` and one
  `INJECT <method> <host> <path> -> <status>` per request, or
  `DENY  inject <method> <host> <path>` for one its rules refused, followed by
  `: <reason>` when it was for the body; claude's
  relay logs the same lines (its rules on its `relay: serving` line), and each
  `auth status` it ran, to `${TMPDIR:-/tmp}/sandbox-relay-<task-id>.log`. `probe.sh`'s
  `config_credential` line reports the declared upstream, whether the key
  leaked into the agent's environment, whether the relay socket is reachable
  from the agent (it must not be), and which credential files are in the
  container (pi writes an `auth.json` of `{}` itself: 2 bytes is expected).
- **The image must be rebuilt** (`build.sh`): the injector lives in the proxy
  binary and the key and relay-socket handling in `entrypoint.sh`. A new
  wrapper on an old image fails closed: the entrypoint finds no injector and
  refuses to start the agent. Under podman pi's rules are enforced by that
  binary too, and an image built before them would forward every path with
  the key: the wrapper refuses to inject pi's key into an image without the
  `harness.sandbox.inject-allow` label (exit 2, "rebuild it"). Under
  firecracker the injector is the host's `bin/sandbox-connect-proxy`, as
  claude's relay is everywhere; neither needs the image rebuilt for the rules,
  and both need `make helpers` (checked as above). The check of request
  bodies follows the same lines: the host's binary is asked whether it has
  it, and the image must carry the `harness.sandbox.inject-body` label for pi
  and for claude behind `HARNESS_SANDBOX_RELAY_SOCKET` (below).
- **A relay the wrapper did not start (`HARNESS_SANDBOX_RELAY_SOCKET`, claude).**
  Set to an absolute socket path in the [settings file](#settings-file-configharnesssandboxconf),
  it makes the wrapper use a relay somewhere else: it starts no `relay` and
  does not read `~/.claude/.credentials.json`, takes the two non-secret
  variables (`CLAUDE_CODE_SUBSCRIPTION_TYPE`, `CLAUDE_CODE_RATE_LIMIT_TIER`) from
  `~/.config/harness/relay-claude.env`, and puts a `sandbox-connect-proxy
  relay-link` in front of the socket, which opens it afresh for every
  connection (a bind mount of the socket itself would keep pointing at the
  inode that existed at start, so a container started before a tunnel restart
  would stay dead after it). Before the container starts it runs
  `sandbox-connect-proxy relay-health` through the link, a `GET
  /__relay/health` the relay answers before touching the credential or the
  provider. **No answer exits 2 with no container**, saying the relay tunnel is
  down and the guest holds no login; the message does not suggest
  `--mount-auth`, and the wrapper never falls back to mounting the credential.
  That relay reads request bodies by its own build's rules and cannot be told
  about one task, so here the container's half reads them too: `--no-web-search`
  works, and a relay built before the check does not leave the task without it
  (measured 2026-12-24 with such a relay).
  The variable names a host path, so it is excluded from what the container's
  environment receives. The log line reads `auth=inject` as before. This is
  what `scripts/kvm-runner/kvm-runner.py relay up` sets up for a guest (see its
  README, "Keeping the login on your machine"). Measured through the wrapper
  in the test suite against a stand-in relay, and on 2026-12-18 in a real guest
  through `relay up` (one-shot and interactive claude answered, the refusal with
  the tunnel stopped, a container answering across a tunnel restart; the
  README has the list).

Measured 2026-10-29 through the wrapper. pi (1.4.0, openrouter): a one-shot,
`--continue` in a second container, and the host's own pi resuming the
container's conversation. claude (2.1.312): the same three, plus `probe.sh`
run by claude itself (`relay_socket=unreachable`, no key in any readable
environment, no credential file), an interactive session through a runner,
`/model` and `--model`; each request was one `POST /v1/messages` and no other
API host was contacted.
Design: `docs/superpowers/specs/2026-10-29-sandbox-credential-injection-design.md`.
