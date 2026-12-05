# Firecracker as a sandbox runtime — Design

Date: 2026-12-05. Line references are to `main` at `a5e64836`.

The podman sandbox (`scripts/sandbox/agent-in-podman.sh`) runs an agent under
runc or, with `--runtime=gvisor`, under gVisor. This adds a third runtime, a
Firecracker microVM per task:

    --agent-arg --runtime=firecracker

runc and gVisor do not change.

## 1. Why

The operator wants the shape Cloudflare Containers use — one microVM per
instance, its own kernel, a disposable disk — on the harness's everyday path
(operator, 2026-12-05): selectable from the same presets and task arguments
as the other runtimes, used for interactive sessions as well as one-shots.
Not a spike: a spike would not be used. Learning Firecracker is part of the
motive.

It does not change the threat model in `docs/sandbox-security.md`. What it
adds is a boundary of a different kind: the agent's syscalls go to a guest
kernel behind KVM, and egress is filtered outside the guest, where even the
guest's root cannot reach the rules.

## 2. What was measured (2026-12-05)

Firecracker v1.18.0 (release binary, checksum verified), the Firecracker CI
guest kernel `vmlinux-6.1.155` (the newest the CI bucket publishes, under
`firecracker-ci/v1.15/`), pasta 2026_10_02, an Arch host on xfs with
`/dev/kvm` mode 0666. Scripts and artifacts outside the repo
(`~/.local/opt/firecracker/`); not yet through the wrapper or an agent.

| # | Item | Result |
|---|---|---|
| 1 | rootless boot | ✓ a guest booted in about 1 s from a user with no extra privilege |
| 2 | rootfs from the sandbox image | ✓ `podman export` of `harness-agent-sandbox:latest`, unpacked and turned into ext4 with `mkfs.ext4 -d` inside `podman unshare`: files stay root-owned in the image |
| 3 | a NIC without root | ✓ `unshare --user --map-root-user --net`; `pasta --config-net <pid>` gives that netns the host's egress; inside it a `tap0` (172.16.0.1/30), `ip_forward=1` and an nft masquerade for the tap's subnet; Firecracker started in the netns on `tap0`. From the guest: HTTP by IP 301, DNS resolved (sent to the netns gateway, which pasta maps to the host's loopback resolver), HTTPS by name 200 | <!-- local-identifier-ok: the address that measurement used -->
| 4 | the sandbox's firewall inside the guest | ✗ the CI kernel has no nf_tables (`iptables-nft`: `Protocol not supported`), no `xt_owner` (`iptables-legacy`: `Extension owner revision 0 not supported`) and no ipset |
| 5 | firecracker jailed rootless (§4.3) | ✓ `unshare --user --map-root-user --net --mount --fork`, inside: a tmpfs root, bind mounts of the firecracker binary, the kernel, the rootfs image (ro), `/dev/kvm` over an empty file and a socket directory, then `setpriv --no-new-privs chroot <root> /firecracker --no-api --config-file /vm.json`: the guest booted from the ro rootfs. (A rootfs image left with `needs_recovery` does not mount read-only: kernel panic until `e2fsck -fy`; a fresh `mkfs.ext4 -d` image is clean.) Landlock not yet in this measurement |
| 6 | vsock, guest-initiated | ✓ firecracker `vsock {guest_cid 3, uds_path /run/vsock/v.sock}` with the socket directory bound from the host; the guest connected to CID 2 port 1024 (python `AF_VSOCK`), the host listened on `<dir>/v.sock_1024` (socat): bytes both ways |
| 7 | guest kernel and image | ✓ `/proc/filesystems` has ext4, overlay, devpts, tmpfs; an overlay of `/` (ro) with a tmpfs upper mounted; the image has `/usr/sbin/ip`, `/usr/bin/bash`, `python3` |
| 8 | pasta in the foreground | ✓ `pasta --config-net --foreground --quiet <pid>` stays a child of its starter and exits on SIGTERM |
| 9 | the proxy jailed in the netns | ✓ a `CGO_ENABLED=0` build of `sandbox-connect-proxy` (the host's `bin/` copy is dynamically linked and would need libc in the jail) under `setpriv --no-new-privs chroot` with only itself and an `/etc/resolv.conf` naming the netns gateway: `curl -x` to github.com 200 (`ALLOW`), example.com refused (`DENY`) |
| 10 | `mkfs.ext4 -d` (e2fsprogs 1.47.4) as the user | ✓ uid, mode, symlinks, empty directories and fifos kept; **mtime only to the second** (the inode's extra time field is 0) |
| 11 | `debugfs -R "rdump / OUT"` rootless | ✓ files, modes, symlinks, directories back (chown of root-owned entries fails with a warning); fifos skipped; mtime to the second. It reads the image as it is: whatever is still only in the journal is not seen |
| 12 | the server forward (stage 2a) | ✓ for the two server shapes; ✗ for one. Setup: the run's shape (userns+netns holder, `pasta --config-net --foreground --quiet -t none -u none -T none -U none <pid>`), a nested netns on a veth pair standing in for the guest (169.254.200.2/30 ↔ .1), `ip_forward=1`, nft forward policy drop with `ct state established,related accept` plus one accept per allowed `daddr`/port, and `ip saddr 169.254.200.0/30 oifname != <veth> masquerade`. From the guest (`socat`, `bash /dev/tcp`): the netns gateway's port P reached a host listener on `127.0.0.1:P` over TCP and over UDP (pasta's default `--map-host-loopback`); another host-loopback port, not in the rule, timed out; the live harness server on another LAN host answered on its port, and its port 22 (reachable from the host) timed out. ✗: a listener on **the host's own LAN address** was refused from the guest — pasta gives the netns a copy of the host's address, so traffic to it stays inside the netns |
| 13 | whether a copied login survives a refresh in the copy (input for the other agents, stage 5) | Measured without risking the host's login: the host agent run once normally (`agy --print …`, `kiro-cli chat --no-interactive --v3 --trust-workspace -- …`) with its access token expired, the refresh token hashed before and after (values never shown). **agy** (Google OAuth, `~/.gemini/antigravity-cli/antigravity-oauth-token`) and **kiro** (GitHub social login, `auth_kv` `kirocli:social:token` in `~/.local/share/kiro-cli/data.sqlite3`): the access token was refreshed, the refresh token unchanged — a copy refreshing in a VM leaves the host's login working. **codex** (ChatGPT login, `~/.codex/auth.json`): not measured (it refreshes only after ~8 days or on a 401); OpenAI's CI/CD auth guide says one `auth.json` per runner, never shared across machines, refreshed files written back, and names "another machine … rotated the token first" as a reason to log in again — a copy refreshing in a VM would likely leave the host's copy stale (2026-12-06) |

Item 4 is why egress is filtered outside the guest (§4.2), which is also the
stronger place. Facts from earlier designs that bound this one: krun's TSI
networking bypasses guest netfilter and kata does not support podman
(`2026-11-29-sandbox-gvisor-runtime-design.md` §9); Firecracker has no
virtiofs or 9p, so a host directory cannot be shared live — disks are
block devices.

Under gVisor the CPU and memory limits are invisible inside (measured
2026-12-05, `docs/sandbox-features.md` "CPU and process limits"). A VM's
vCPU count and memory are its real ones; expected, to be measured in stage 1.

## 3. Requirements

1. **Same surfaces.** `--runtime=firecracker` is a value of the existing
   flag (contradicting `--runtime=` values exit 2 as today). Presets, the
   recorded task arguments that resumes resend, the runner log's summary line
   (`runtime=firecracker` plus the VM's size) and `HARNESS_SANDBOX_*`
   settings work as for the other runtimes. runc and gVisor are unchanged
   byte-for-byte (the `podman run` argv of every existing test).
2. **Boundary.** The agent runs in a guest kernel. Egress is filtered in the
   host-side network namespace, not in the guest.
3. **Egress.** The guest reaches only: the CONNECT proxy (the same
   `sandbox-connect-proxy`, the same allowlist inputs: the agent's domains,
   `HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>`, `--allow-domain`,
   `--default-domains`, `SANDBOX_PROXY_ALLOW`), the credential injector when
   injecting, and the harness server's one `ip:proto:port` when harness-cli is
   bridged (none under `--omit-harness-cli`). No DNS from the guest: names
   are the proxy's to resolve.
4. **Credentials** follow the same flags as under runc and gVisor. By
   default claude and pi inject (claude's host relay, pi's key in the proxy's
   environment), so the credential does not enter the guest. Under
   `--isolated-state` the credential is whatever the seed holds, unless
   `--inject-auth` is also passed (`2026-12-04-sandbox-isolated-state-design.md`
   D10); a seed holding a credential puts it in the guest, as it puts it in
   the container (D22).
5. **State.** The agent's state is a per-run copy on the state disk; nothing
   the run writes goes back to the host's agent state (no `A_INJECT_SYNC`
   carry-back), and the run archive keeps it as `state.tar`. What comes in
   follows the flags (D21):
   - **default:** the host's configuration, copied — for claude and pi what
     the injection mode gives the container (`A_INJECT_COPY`, `A_INJECT_RO`;
     pi's `A_RO_CONFIG`, `A_RO_DIRS` and the generated `A_INJECT_CONFIG`),
     never a conversation store and never an injected agent's credential.
     For an agent without injection (opencode) the copied set is its
     configuration without its session store: `~/.config/opencode`,
     `~/.cache/opencode`, `~/.local/state/opencode`, and of
     `~/.local/share/opencode` only `auth.json` when present — its login,
     which podman's default mounts too — never `opencode.db`, `storage/` or
     `snapshot/` (D24);
   - **`--isolated-state`:** only the seed, as under runc and gVisor.

   A slot that wants no host state by default puts `--isolated-state` in its
   preset's agent args; a task adds it for one run. Resume arguments exit 2
   until stage 5 adds a history copy.
   NoWorktree tasks (the cwd is the main checkout, `.git` inside it) exit 2:
   syncing into the operator's own checkout is a different case from D4.
6. **Worktree.** Copied in at start. Changes flow guest → host only: during
   the run (stage 3) and at the end. A host file changed since the copy-in is
   never overwritten: it is kept and logged as a conflict. `--writable`
   limits which paths may come back; `.git` never comes back. git is
   readable in the guest and not writable (`--git-readonly` semantics, §4.5).
   What a cancelled session had not synced is kept in a rescue directory,
   not lost; the harness's host-side worktree operations see the host copy
   only (both §4.6).
7. **Terminal.** One-shots get a clean stdout (the runner parses claude's
   `stream-json`) and the agent's exit code. Interactive sessions (stage 3)
   get a real PTY in the guest with window-size changes delivered — the
   serial console can carry neither.
8. **Resources.** vCPUs from `HARNESS_SANDBOX_CPUS` (rounded up), memory from
   `HARNESS_SANDBOX_MEMORY` (default 3g); the guest sees them.
   `HARNESS_SANDBOX_PIDS` applies inside the guest or is reported ignored —
   the builder's choice, stated in the summary line.
9. **Lifecycle.** The reaper (in its own systemd scope, as since `84c2dbe6`)
   stops the VM, the proxy, pasta and the netns when the wrapper is gone,
   including on a runner unit stop, applies the final sync, completes the
   archive and removes every per-run file.
10. **Refusals before anything is created** (exit 2, named reason): no
    usable `/dev/kvm`, no Firecracker binary, no guest kernel, no pasta or
    nft, and every combination a stage does not support yet (§5).

## 4. Design

### 4.1 Processes on the host

The wrapper still validates everything and builds the run's inputs; at the
end it execs a new host binary, `bin/sandbox-vm` (Go, `cmd/sandbox-vm`,
built by `make build`), instead of podman. That binary stays the foreground
owner of the runner's PTY, as podman did, and owns the run:

    runner PTY ─ sandbox-vm ─┬─ netns holder (userns + netns, unshare -Urn)
                             ├─ pasta --config-net <holder>      (egress of the netns)
                             ├─ sandbox-connect-proxy, in the netns, confined (§4.3)
                             ├─ firecracker, in the netns, on tap0, confined (§4.3)
                             └─ console relay + sync receiver over vsock (§4.6, §4.7),
                                the receiver's writes confined (§4.3)

The reaper's `podman rm` becomes "kill the run's process group and wait";
it keeps its archive and cleanup duties.

### 4.2 The network namespace

Inside the netns, as its user-namespace root: `tap0` 169.254.200.1/30, the guest
at 169.254.200.2, `ip_forward=1`, and nft:

- **input** on `tap0`: accept TCP to 169.254.200.1 on the proxy port, the
  injector port when injecting, and (stage 4) each host HTTP port; drop the
  rest;
- **forward** from `tap0`: accept only the guest's address to the harness
  server's `ip:proto:port` (when bridged; a server on the host's 127.0.0.1
  is reached through pasta's gateway mapping, which lands on 127.0.0.1 only;
  §2 row 12), masquerade it; drop the rest;
- nothing else from the guest leaves the netns.

The guest's own network setup is irrelevant to these rules: a guest root that
rewrites its routes or addresses still reaches nothing but 169.254.200.1's
listed ports and the server port.

### 4.3 The host processes the guest reaches, confined

`sandbox-connect-proxy` runs in the netns with the env the entrypoint gives
it today (`entrypoint.sh`), listening on 169.254.200.1. Its log is the run's
proxy log on the host — unreachable from the guest. The injector reaches
claude's host relay over the existing unix socket (the netns shares the
host's filesystem view).

This moves the proxy from "a process inside the sandbox" to "a host process
the guest talks to": a bug in its request parsing would now run as the host
user, outside the VM. So the proxy must be confined: no filesystem beyond
what it needs (its log fd, the relay socket), no new privileges, a syscall
filter. The mechanism (a private mount namespace, Landlock, seccomp) is the
builder's; the requirement is that a compromised proxy cannot read the
user's home.

**Firecracker.** A guest that escapes through a KVM or VMM bug lands in the
firecracker process first. Firecracker's own answer is the jailer (chroot to
a per-VM directory, a dedicated uid, new mount and pid namespaces, cgroups),
which needs root to set up and is not used (D13). The same depth is required
rootless: firecracker runs in its own mount namespace inside the run's user
namespace, seeing only the guest kernel, that run's disks, its API and vsock
sockets and `/dev/kvm`, with `no_new_privs` and Landlock over the rest, and
its own seccomp filters left on. Requirement as for the proxy: a compromised
VMM cannot read the user's home. What this does not give that the jailer
does: a separate uid — inside the user namespace it is still the user's uid
outside. Not yet measured: whether firecracker reaches `/dev/kvm` and its
vsock from such a mount namespace; stage 1 measures it first, and if it
cannot, the stage stops there and comes back here.

**The sync receiver.** The part of `sandbox-vm` that turns guest messages
into host files may write only under the task's worktree and the run's rescue
directory (Landlock, or the builder's equivalent), so a parsing bug in it
cannot write elsewhere in the home.

### 4.4 Disks

| disk | mode | made from | cached |
|---|---|---|---|
| rootfs | ro | the sandbox image (`podman export` → ext4 inside `podman unshare`), plus the guest helper (§4.5) | by image ID + helper hash, under `<harness cache>/sandbox/firecracker/` (§4.8) |
| agent binary | ro | the host binary the other runtimes bind-mount (claude's ELF, opencode, …) | by content hash |
| worktree | rw | the task's tree at start (`mkfs.ext4 -d`), sized with headroom | per run |
| git | ro | the repository's common dir (`.git`), so `status`/`diff`/`log` work | per run, or by the builder's choice |
| state | rw | the agent's state paths as Req 5 fills them (the host's configuration copied, or the seed under `--isolated-state`) | per run; archived as `state.tar` |
| config | ro | a manifest: which disk mounts where, the env, the command, uid/gid | per run |

The guest's root is the ro rootfs with a writable overlay in guest memory, so
a run writes nothing to the shared image. Worktree, git and state disks mount
at the **same paths** as on the host, so cwd-keyed agent state and git's
worktree links resolve as they do under podman.

### 4.5 The guest helper

`sandbox-vm-init` (Go, static), PID 1 of the guest: mounts `/proc`, `/sys`,
`/dev`, the overlay root and the disks from the manifest; configures `eth0`
statically; drops to the host user's uid/gid (the keep-id equivalent: files it
writes on the worktree disk carry that uid); starts the agent through the
image's `sandbox-agent-launch.sh` with the env the wrapper decided
(`HTTPS_PROXY=http://169.254.200.1:<port>`, the injector's base URL, …); reaps
orphans (the `--init` role); relays the terminal and the worktree changes over
vsock; reports the exit code; reboots the guest when the agent ends.

The git disk is mounted read-only, so in the guest `add`, `commit` and every
other write to `.git` fail as under `--git-readonly`; the agent's changes
reach the host only through the sync (§4.6).

### 4.6 Worktree sync (guest → host)

At copy-in the host records each file's size, mtime and hash. The guest helper
sends changed and deleted paths over vsock; stage 1 at exit only, stage 3
also every few seconds during the run. The receiver in `sandbox-vm`:

- accepts a path only if it is relative, has no `..`, does not resolve
  through a symlink out of the worktree, is not `.git` or under it, and is
  inside a `--writable` directory when that flag is set;
- writes it only if the host file still matches the copy-in record (or is
  new on both sides); otherwise keeps the host's and logs a conflict line
  naming the path;
- bounds total bytes per run (the builder's limit, refused loudly when hit).

**Live sync (stage 3, D27).** Every `HARNESS_SANDBOX_FC_SYNC_INTERVAL`
seconds (default 5; 0 = at the end only) the guest sends what changed since
the last round. A round sends only files last modified at least 2 s before it
and skips a file that changes while being sent; the final sync sends
everything. After a path is written, the host's and the guest's baselines move
to that version, so the next round compares against it, not against the
copy-in; a conflict keeps the host's file and is logged once per path. A round
ends with its own frame (`sync_round`); `sync_done` keeps meaning "the final
sync is complete", so the reaper's rescue decision is unchanged. The byte limit
counts, per path, the size last written, so a file rewritten many times counts
once. A hangup during a round waits for it, then runs the final sync.

If the VM dies before the final sync, the host reads the worktree disk after
the VM is gone (rootless, e.g. `debugfs rdump` into a temporary directory) and
applies it under the same rules. Host → guest changes during a run are not
carried (operator, 2026-12-05: the operator avoids host edits on such tasks).

**Cancel.** The runner ends a session with the hangup ladder: SIGHUP, SIGTERM
after 1 s, SIGKILL after 2 s (`runner/relay.go:374-379`,
`runner/hold.go:317`), and right after
removes a worktree whose `git status` is clean (`RemoveIfClean`,
`runner/session.go:1084`). Inside the guest nothing can be committed, so
until a sync the agent's work exists only on the guest's disk. The runner is
not changed (D18). On the hangup or SIGTERM, `sandbox-vm` asks the guest for
its final sync at once and applies what arrives in time. Whatever does not
— every changed or deleted path whose guest version is not in the host
worktree once the VM is gone — the reaper writes to a rescue directory,
`<harness state>/sandbox/rescue/<task-id>-<UTC %Y%m%dT%H%M%SZ>/` (the wrapper
passes it, resolved by `scripts/harness_dirs.sh`), by reading the worktree
disk through `sandbox-vm` under the same path rules and byte limit: the
changed files at their relative paths, and a list of the deleted ones. It
never writes into the worktree, which the runner may be removing at that
moment. The runner log and, with an archive, `run.txt` name the directory and
the number of files. Nothing prunes it. Paths an earlier sync (stage 3)
already brought back stay in the worktree, which is then not clean and is
kept; only the remainder is in the rescue directory.

**Host-side worktree operations.** `harness-cli file push`/`pull`, `exec` and
`git diff` act on the host worktree, which under this runtime is a copy that
follows the guest only through the sync: a pushed file does not reach the
guest (and the guest's later version of that path is then a conflict, logged
by path), and `pull` and `diff` show what has been synced so far. They are
not routed into the guest (D19). `docs/sandbox-features.md` states the limit,
and the summary line's `worktree=copy` (§4.8) names it in the runner log.

### 4.7 Terminal

The relay follows what the wrapper is given, as podman's `-t` does
(`agent-in-podman.sh:1469-1476`), not the kind of task: the runner hands
one-shots a PTY by default too, has a no-PTY one-shot mode
(`runner/session.go:1015-1021`), and runs claude's event-stream sessions over
stdin/stdout pipes as a two-way conversation (`scripts/agent_presets.py`
`streamAdapter`). So stage 1 carries both modes:

- **stdin is a terminal:** the guest helper opens a PTY for the agent;
  `sandbox-vm` puts the runner's PTY in raw mode and relays bytes both ways;
  window-size changes (`SIGWINCH` on the host) travel as control messages and
  are applied with `TIOCSWINSZ` in the guest.
- **stdin is not a terminal:** stdin, stdout and stderr are three streams
  relayed as they are, so `stream-json` stays byte-clean and an event-stream
  session's replies reach the agent.

In both, the guest kernel runs with `quiet` and its console away from the
agent's streams, and the exit code comes over the control channel;
`sandbox-vm` exits with it. The vsock framing is the builder's.

### 4.8 Settings

- `HARNESS_SANDBOX_FIRECRACKER` (runner env): the Firecracker binary; else
  `firecracker` on PATH. No install path baked into the repo (as runsc).
- `HARNESS_SANDBOX_FC_KERNEL` (runner env): the guest kernel; required.
- The rootfs cache is `<harness cache>/sandbox/firecracker/`, the harness
  cache being `harnessdirs.Cache()` (`~/.cache/harness`, under
  `$XDG_CACHE_HOME` when set); `scripts/check_home_dirs.py` refuses any
  other place.
- The summary line adds `runtime=firecracker vcpus=<n> mem=<size>
  worktree=copy` and, in stage 3, the sync interval.

## 5. Stages

Each stage lands usable; what it does not support exits 2.

1. **bash.** First the measurement in §4.3 (firecracker in its own mount
   namespace). Then netns, pasta, nft, the confined proxy, the confined
   firecracker and sync receiver, rootfs cache,
   worktree/git/config disks, copy-in and end-of-run sync with conflicts,
   the cancel rescue (§4.6), the terminal relay in both modes (§4.7), exit
   code, reaper and archive,
   CPUs and memory. Agents other than bash, `--mount-auth`,
   `--history-window`, `--token-auth`, `--memory-seed`, `--toolchain`, host
   HTTP, `--firewall`, `--no-firewall`, NoWorktree tasks and resume arguments
   exit 2.
2. **Agents**, landed in two parts (D23):
   - **2a. The agent binary disk and the harness-cli bridge.** One ro disk
     carrying host programs, each bound at the path the agent expects it
     at (harness-cli at `/usr/local/bin/harness-cli`, as in the container);
     the
     `HARNESS_*` env in the manifest; the netns forward rule for the
     server's `ip:proto:port` (§4.2). bash with harness-cli is usable;
     `--omit-harness-cli` stops being required.
   - **2b. claude, pi, opencode.** Their programs on the same disk; claude
     and pi injecting through the netns proxy (claude's host relay, pi's key
     in the proxy's environment); opencode with a clean `stream-json`; the
     state disk filled as Req 5 says, and its archive.
3. **Live sync.** Periodic guest → host sync during the run, so the diff view
   and `pull` follow a long interactive session.
4. **Host HTTP, toolchains, memory seed.** An in-guest forwarder from
   `127.0.0.1:PORT` to the netns listener, so the agent's configuration is
   the same as in the other runtimes; the memory seed and read-only toolchain
   mounts as ro disks; a read-write toolchain mount (go's shared `GOCACHE`)
   as a per-run empty disk — builds start cold — since an ext4 image cannot be
   shared read-write between VMs and a shared cache is a channel between runs.
5. **Later.** Resume (this worktree's conversations copied in, new ones
   copied back, as `--history-window` does for podman), the other agents,
   snapshot restore for fast start.

## 6. Decisions

| # | Decision | By |
|---|---|---|
| D1 | A runtime in the harness on the everyday path, not a spike | operator, 2026-12-05 |
| D2 | The guest has a NIC; egress is filtered in the host-side netns, outside the guest | operator, 2026-12-05 |
| D3 | Interactive sessions are the main use; one-shot lands first | operator (use) / Claude (order), 2026-12-05 |
| D4 | Worktree changes flow guest → host only; host edits during a run are avoided by the operator | operator, 2026-12-05 |
| D5 | Resume is wanted later, not in the first stages | operator, 2026-12-05 |
| D6 | Firecracker from the release binary | operator, 2026-12-05 |
| D7 | A host file changed since copy-in is never overwritten by the sync | Claude |
| D8 | git readable, not writable, in the guest | Claude |
| D9 | The proxy runs in the netns, confined; no DNS from the guest | Claude |
| D10 | The Firecracker CI kernel as-is; no custom kernel (the egress design needs no guest netfilter) | Claude |
| D11 | rootfs built from the existing sandbox image, so the image stays the one definition of the guest's userland | Claude |
| D12 | Host and guest helpers in Go, in this repo, built by `make build` | Claude |
| D13 | No jailer: it needs root to set up. Instead firecracker is confined rootless to the same requirement as the proxy (own mount namespace, `no_new_privs`, Landlock, its own seccomp on), and the sync receiver's writes to the worktree and the rescue directory (§4.3) | Claude (proposed), operator approved 2026-12-05 |
| D14 | The terminal relay follows stdin (PTY or pipes) from stage 1, since the runner gives one-shots a PTY and event-stream sessions pipes (builder check) | Claude |
| D15 | Injection is the default for claude and pi here; pi joins stage 2 | Claude |
| D16 | NoWorktree tasks exit 2 | Claude |
| D17 | A read-write toolchain mount becomes a per-run empty disk (cold builds) | Claude |
| D18 | Cancel: no runner change; the final sync starts on the hangup, and what it misses goes to a rescue directory, logged, never into the worktree | operator, 2026-12-05 |
| D19 | Host-side worktree operations (`file push`/`pull`, `exec`, `git diff`) are not routed into the guest; the limit is documented and logged | operator, 2026-12-05 |
| D20 | The rescue directory is under the harness's state directory (`<harness state>/sandbox/rescue/`), one per run, whether or not a run archive is set; "logged" for D19 is the summary line's `worktree=copy` plus the conflict lines, since the wrapper does not see those operations happen | Claude |
| D21 | Where the agent's state comes from is the existing `--isolated-state` flag, with its runc/gVisor meaning: by default the host's configuration is copied in (without conversations or an injected credential), with the flag only the seed. Replaces the first draft's "isolated-state semantics always", which had no recorded reason and took the seed-only input along with the no-carry-back output that the disk forces | operator, 2026-12-05 |
| D22 | Under `--isolated-state` the credential is the seed's unless `--inject-auth`, as isolated-state D10 says; "the credential never enters the guest" holds for the default, not for a seed the operator chose | operator approved 2026-12-05 |
| D23 | Stage 2 lands as 2a (binary disk + harness-cli bridge) and 2b (the agents); one disk mechanism for both | Claude (split); the bridge first, operator 2026-12-05 |
| D24 | opencode's default copy is its configuration without its session store, its login file (`auth.json`) included, as podman's default exposes it; `--isolated-state` is the way to keep it out | operator, 2026-12-05 |
| D25 | What enters the VM per agent is derived from the podman path's mount and env list (`AUTH`), translated into the state disk, the guest env and the proxy's settings, so the agent table stays the one place per-agent knowledge lives. The translator refuses a form it does not know (exit 2). Not a separate firecracker table (it would drift), not a neutral list both runtimes consume (right later; now it would rewrite the podman path under Req 1) | Claude (proposed), operator approved 2026-12-06 |
| D26 | codex under this runtime (stage 5) requires `--isolated-state`, its login a dedicated one in the seed: a copy of the host's `auth.json` that refreshes in the VM would likely leave the host's login stale (§2 row 13). agy and kiro may take a copied login (row 13: their refresh token survives a refresh) | operator, 2026-12-06 |
| D27 | Live sync: a round every 5 s by default (`HARNESS_SANDBOX_FC_SYNC_INTERVAL`, 0 = end only), files quiet for 2 s, baselines moved on each write, a `sync_round` frame distinct from `sync_done`, the byte limit counted per path at its last size (§4.6) | Claude (proposed), operator approved 2026-12-06 |

## 7. Left to the builder

- The vsock framing and port numbers.
- How the proxy, firecracker and the sync receiver are confined (§4.3),
  within the stated requirements.
- How changed files are detected in the guest (scan, inotify) and the sync
  interval.
- Disk sizing, the sync byte limit, and whether the git disk is cached.
- How the host reads the worktree disk after a crash or a cancel.
- The format of the rescue directory's list of deleted paths.
- Wording of messages and docs.

## 8. Non-goals

- A custom guest kernel; the jailer; virtiofs.
- Host → guest file changes during a run.
- More than one VM per task; GPUs.
- Changing runc or gVisor.

## 9. Approaches considered

- **A separate wrapper and presets** (`agent-in-firecracker.sh`) — rejected:
  the agent table, flag checks and presets would exist twice and drift; a
  preset drift caused an incident before (`scripts/sandbox/README.md`).
- **Firecracker under the kvm-runner shape** (the runner inside a long-lived
  VM, `scripts/kvm-runner/`) — works today with libvirt, but is not
  disposable per task, which is the point here.
- **No NIC, vsock only** — rootless-simple and egress-free by construction,
  but every network use (harness-cli, which ignores `HTTPS_PROXY`, DNS, host
  HTTP) needs its own bridge, and the shape differs from the other runtimes.
  Rejected once item 3 of §2 showed a rootless NIC works.
- **The firewall inside the guest on a custom kernel** — keeps the guest's
  inside identical to runc/gVisor, but adds a kernel to build and maintain,
  and a guest root could undo it. Rejected (D2).
- **krun, kata** — rejected earlier (gVisor design §9).

## 10. Anti-goals

- A sync that overwrites the host's work without saying so.
- A cancelled session's work disappearing without a trace.
- A filter the guest can change.
- A host-side process the guest talks to that runs unconfined as the user.
- A VM, netns or pasta the reaper cannot remove.
- Any change to what runc or gVisor tasks do.

## 11. Residual risk

What this runtime still leaves, for `docs/sandbox-security.md` when it lands:
a KVM or Firecracker VMM bug (and CPU side channels) crosses the boundary,
into a VMM confined from the home but running as the user's uid (no jailer);
the proxy, pasta and the sync receiver are host-side code fed by the guest;
the reply, the synced worktree and the rescue directory carry whatever the
agent wrote, as with every runtime: read a rescue directory, do not run what
is in it.
