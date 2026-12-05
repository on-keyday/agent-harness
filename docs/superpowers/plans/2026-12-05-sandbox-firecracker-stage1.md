# Firecracker runtime, stage 1 (bash) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `--agent-arg --runtime=firecracker` runs the `bash` sandbox agent in a per-task Firecracker microVM, rootless, with egress filtered in a host-side netns, the worktree copied in and synced back at the end, and a cancelled run's unsynced changes kept in a rescue directory.

**Architecture:** The wrapper (`scripts/sandbox/agent-in-podman.sh`) validates as today and, for this runtime, writes a run config and execs a new host binary `bin/sandbox-vm` instead of podman. `sandbox-vm` builds a userns+netns (pasta for egress, nft rules, the CONNECT proxy confined in it), the disks (cached rootfs from the sandbox image, per-run worktree and git disks), starts firecracker confined in its own mount namespace, and talks to a static guest PID 1 (`bin/sandbox-vm-init`) over vsock: manifest, terminal relay (PTY or three streams), exit code, and the end-of-run sync. The reaper kills the run's process group and, when the final sync did not finish, writes the rescue directory from the worktree disk.

**Tech Stack:** Go 1.26 (`golang.org/x/sys/unix` for Landlock, vsock, ioctls; `golang.org/x/term`; `github.com/creack/pty` promoted from indirect to direct — already in the module graph, no download), brgen `.bgn` for the vsock frame schema (`scripts/protoregen.sh`), Firecracker v1.18.0 release binary, the Firecracker CI guest kernel 6.1, pasta, nft, util-linux `unshare`/`nsenter`, e2fsprogs `mkfs.ext4`/`debugfs`, bash + python unittest for the wrapper.

**Spec:** `docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md` (stage 1 = §5 item 1). Read it whole before Task 1.

## Global Constraints

- runc and gVisor are unchanged byte-for-byte: every existing `scripts/sandbox/test_*.py` passes untouched (spec Req 1).
- The guest reaches only the proxy port on 169.254.200.1 (stage 1 has no injector, no host HTTP, no harness server). No DNS from the guest (Req 3, §4.2).
- tap0 169.254.200.1/30 in the netns, guest 169.254.200.2 (§4.2).
- Proxy: the same `sandbox-connect-proxy`, env as `entrypoint.sh` gives it, plus `SANDBOX_PROXY_BIND=169.254.200.1`; log on the host (§4.3).
- Confinement requirement for the proxy and firecracker: compromised, they cannot read the user's home; firecracker's own seccomp stays on; no jailer (§4.3, D13). The sync receiver writes only under the worktree and the rescue directory.
- A host file changed since copy-in is never overwritten: kept, conflict logged by path (D7). `.git` and anything under it never comes back; `--writable` limits what comes back (Req 6).
- Rescue directory: `<harness state>/sandbox/rescue/<task-id>-<UTC %Y%m%dT%H%M%SZ>/`, resolved by `scripts/harness_dirs.sh`, never the worktree (§4.6, D18, D20).
- Rootfs cache: `<harness cache>/sandbox/firecracker/`, keyed by image ID + guest helper hash (§4.4, §4.8). `scripts/check_home_dirs.py` must stay green: no new root resolution outside the helpers.
- Settings: `HARNESS_SANDBOX_FIRECRACKER` (else `firecracker` on PATH), `HARNESS_SANDBOX_FC_KERNEL` (required). No install path in the repo (§4.8).
- Summary line adds `runtime=firecracker vcpus=<n> mem=<size> worktree=copy` (§4.8).
- vCPUs = `HARNESS_SANDBOX_CPUS` rounded up (the wrapper's `cpu_jobs`), default 2 when unset; memory = `HARNESS_SANDBOX_MEMORY` (default 3g), `none` exits 2 (a VM needs a size); `HARNESS_SANDBOX_PIDS` is reported ignored (`pids=N(ignored)` + a warning), as under gVisor (Req 8, builder's choice).
- Stage 1 refusals, exit 2 before anything is created: any agent but `bash`, `--mount-auth`, `--history-window`, `--token-auth`, `--memory-seed`, `--toolchain`, `HARNESS_SANDBOX_HOST_HTTP`, `--firewall`, `--no-firewall`, NoWorktree, a bridged harness-cli (stage 1 needs `--omit-harness-cli`; ruling R2 below), no usable `/dev/kvm`, no firecracker, no kernel, no pasta / nft / unshare / nsenter / mkfs.ext4 / debugfs (Req 10, §5).
- Public repo: no local paths, hosts or addresses in committed files (`scripts/land.py` checks).
- Prose edits: read the whole file, then edit. Stage by explicit path.

## Plan rulings (decisions this plan makes inside the spec's "left to the builder")

- **R1.** The §4.4 "config" disk is delivered as the first vsock frame (the manifest) instead of a disk: same content, read-only by construction, one less mkfs per run.
- **R2.** A bridged harness-cli needs the harness-cli binary in the guest, which rides on stage 2's agent-binary disk; stage 1 refuses it unless `--omit-harness-cli`. The netns forward rule for the server comes with it.
- **R3.** Per-run disks live in `<harness cache>/sandbox/firecracker/runs/<task-id>-<UTC>/` (not `$TMPDIR`, which may be RAM); the reaper removes the directory.
- **R4.** Sync byte limit 2 GiB per run; worktree disk size = used bytes × 2 + 1 GiB, sparse.
- **R5.** Symlinks come back only as symlinks whose target is relative and resolves inside the worktree; any other symlink, and special files (fifo, socket, device), are refused and logged.
- **R6** (Task 1, spec §2 row 10). The image keeps mtimes to the second, so `Entry.MtimeNs` is recorded truncated to whole seconds and `ChangedPaths` compares size, mode, link and mtime at second precision. An edit made in the guest gets a later mtime than the copy-in, so nothing real is missed; the receiver's hash check still decides conflicts.
- **R7** (Task 1, row 11). `sandbox-vm rescue` runs `e2fsck -fy` on the worktree image (replaying its journal) before `debugfs rdump`, and the guest mounts the worktree disk with `-o commit=1`, so a killed VM's last writes reach the image as far as the guest flushed them.
- **R8** (Task 1, row 9). `bin/sandbox-connect-proxy` is built with `CGO_ENABLED=0` (Makefile), so the copy the netns jail runs is static. Its other host uses (relay, host pipe) do no name lookups that need libc.

## Review Focus

1. A file larger than one vsock frame (e.g. a 50 MB build artifact) — it must come back whole, with its mode, or be refused by the byte limit with a log line; never truncated. Test in Task 2 (`TestReceiverAssemblesChunks`).
2. Two tasks starting at once on a cold rootfs cache — one builds, the other waits and reuses; neither sees a half-written image. Test in Task 5 (`TestRootfsConcurrentBuildersShareOneImage`).
3. A hangup that arrives before the guest has connected (the operator cancels during boot) — `sandbox-vm` exits promptly, the reaper leaves nothing behind, and no rescue directory is made for an unchanged tree. Test in Task 8 (`TestHangupBeforeConnect`).
4. A worktree holding a fifo, a socket or an unreadable file — the run starts; such entries are skipped at copy-in and never synced. Test in Task 2 (`TestBuildRecordSkipsSpecialFiles`) and in the Task 10 live check.
5. The executable bit and an empty directory created in the guest — the bit survives the sync; an empty directory is created on the host. Test in Task 2 (`TestReceiverKeepsModeAndEmptyDirs`).

---

### Task 1: Measure what stage 1 stands on

Throwaway measurements (spec §4.3 says stage 1 measures first). Nothing here is committed except the results, written into the spec's §2 table. **If item (a) fails, stop the plan and report: the spec's §4.3 comes back to the operator.**

**Files:**
- Modify: `docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md` (§2 table: rows 5–11, each with the command that produced it)

- [ ] **Step 1:** In a scratch directory, measure and record each, by hand with the release firecracker and the CI kernel (spec §2):
  - (a) firecracker started via `unshare --user --map-root-user --net --mount`, then inside: tmpfs root, bind of the kernel, one rootfs image, `/dev/kvm` (bind over an empty file) and a socket directory, `chroot`, `prctl(PR_SET_NO_NEW_PRIVS)`, exec firecracker `--no-api --config-file` → the guest boots.
  - (b) vsock, guest-initiated: guest connects to CID 2 port 1024; the host listens on the unix socket `<uds_path>_1024` → bytes flow both ways.
  - (c) the CI kernel has overlayfs, devpts, ext4, virtio-vsock (`/proc/filesystems`, a test mount).
  - (d) the sandbox image has `ip` (iproute2) and `/bin/bash`.
  - (e) `pasta --config-net --foreground --quiet <pid>` stays in the foreground and exits when killed.
  - (f) `sandbox-connect-proxy` in a jailed mount namespace inside the netns, with a jail `/etc/resolv.conf` naming the netns gateway, resolves and tunnels an allowlisted host.
  - (g) `mkfs.ext4 -d` as the user preserves uid, mode, mtime (ns) and symlinks; `debugfs -R "rdump / OUT"` reads them back rootless.
- [ ] **Step 2:** Write rows 5–11 into the spec's §2 table (result + command). Any result that changes a later task becomes a ruling line appended to "Plan rulings" above.
- [ ] **Step 3: Commit** (the spec and the plan stay on the branch; they land with the code)

```bash
git add docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md docs/superpowers/plans/2026-12-05-sandbox-firecracker-stage1.md
git commit -m "sandbox-vm: stage 1 measurements"
```

---

### Task 2: Copy-in record and the sync receiver

**Files:**
- Create: `sandboxvm/record.go`, `sandboxvm/receiver.go`
- Test: `sandboxvm/record_test.go`, `sandboxvm/receiver_test.go`

**Interfaces:**
- Produces:
  - `type Entry struct { Path string; Mode uint32; Size int64; MtimeNs int64; SHA256 string; Link string }` (Path slash-separated, relative; Link set for symlinks)
  - `type Record map[string]Entry`
  - `func BuildRecord(root string) (Record, error)` — walks root, skips `.git` (file or dir) and special files
  - `func ChangedPaths(root string, rec Record) (changed, deleted []string, err error)` — by size/mtime/mode/link vs rec, plus new paths; for the guest
  - `type Outcome int` with `Written, Conflict, Refused`
  - `type Receiver struct { Worktree string; Record Record; Writable []string; Limit int64; Log func(format string, args ...any) }`
  - `func (r *Receiver) File(rel string, mode uint32, offset, total int64, data []byte) (Outcome, error)` — chunks assemble in a temp file beside the target; committed (rename) when `offset+len(data)==total`
  - `func (r *Receiver) Symlink(rel, target string) (Outcome, error)`
  - `func (r *Receiver) Dir(rel string, mode uint32) (Outcome, error)`
  - `func (r *Receiver) Delete(rel string) (Outcome, error)`
  - `func ValidatePath(worktree, rel string, writable []string) error`

- [ ] **Step 1: Write the failing tests**
  - `TestValidatePathRefuses`: table — `../x`, `/abs`, `a/../../x`, `.git`, `.git/config`, `sub/.git/x` (a nested repo's .git too), a path through a symlink pointing outside the worktree, and with `writable=["src"]` the path `docs/a` → each returns an error; `src/a.go` with `writable=["src"]` and `a/b` with none → nil.
  - `TestReceiverConflictKeepsHost`: record has `a.txt` (hash H1); host file now differs → `File("a.txt",…)` returns `Conflict`, host content unchanged, `Log` got a line containing `a.txt`. Unchanged host file → `Written`, content replaced. New on both sides with different content → `Conflict`; new only in guest → `Written`.
  - `TestReceiverAssemblesChunks`: a 3 MiB payload sent in three `File` calls → file equals the payload; the temp file is gone; a payload exceeding `Limit` → `Refused` with a log line, nothing left.
  - `TestReceiverKeepsModeAndEmptyDirs`: mode 0755 survives; `Dir("empty", 0755)` creates it.
  - `TestReceiverSymlinks` (R5): `Symlink("l", "sub/t")` → created; `Symlink("l2", "../../etc/passwd")` and an absolute target → `Refused`.
  - `TestReceiverDeleteRespectsConflict`: deleting a path whose host copy changed since copy-in → `Conflict`, host kept.
  - `TestBuildRecordSkipsSpecialFiles`: a fifo and a unix socket in the tree are absent from the record; `.git` (a file, as in a linked worktree) is absent.
  - `TestChangedPaths`: modify, add, delete, chmod one file each → exactly those in `changed`/`deleted`.
- [ ] **Step 2: Run** `go test ./sandboxvm/` — Expected: FAIL (undefined symbols).
- [ ] **Step 3: Implement** the Interfaces above. Path checks resolve each existing parent with `filepath.EvalSymlinks` against the worktree's real path; writes go through `os.OpenFile` with `O_NOFOLLOW` on the final component.
- [ ] **Step 4: Run** `go test ./sandboxvm/` — Expected: PASS.
- [ ] **Step 5: Commit** `git add sandboxvm/record.go sandboxvm/receiver.go sandboxvm/record_test.go sandboxvm/receiver_test.go && git commit -m "sandboxvm: copy-in record and sync receiver"`

---

### Task 3: The vsock frame schema and the manifest

**Files:**
- Create: `sandboxvm/wire/frame.bgn`, generated `sandboxvm/wire/frame.bgn.go` (via `scripts/protoregen.sh sandboxvm/wire/frame.bgn`), `sandboxvm/frame.go`, `sandboxvm/manifest.go`
- Test: `sandboxvm/frame_test.go`, `sandboxvm/manifest_test.go`

The schema describes every byte (repo rule: no hand-indexed binary). Follow `runner/protocol/message.bgn` for style.

**Interfaces:**
- Produces:
  - Frame types (one byte): `Manifest=1, Stdin=2, Stdout=3, Stderr=4, Winsize=5, StdinEOF=6, Hangup=7, SyncFile=8, SyncSymlink=9, SyncDir=10, SyncDelete=11, SyncDone=12, Exit=13, Log=14`; header = type (u8) + payload length (u32 BE); `const MaxFramePayload = 1 << 20`.
  - Payload shapes in the schema: `Winsize{rows u16, cols u16}`, `SyncFile{path, mode u32, offset u64, total u64, data}`, `SyncSymlink{path, target}`, `SyncDir{path, mode u32}`, `SyncDelete{path}`, `Exit{code i32}`; strings length-prefixed (u16); Manifest, Stdin/Stdout/Stderr, Log are opaque bytes.
  - `func WriteFrame(w io.Writer, t FrameType, payload []byte) error` (refuses > MaxFramePayload), `func ReadFrame(r io.Reader) (FrameType, []byte, error)` — thin wrappers over the generated code.
  - `type Mount struct { Device, Path string; ReadOnly bool }`
  - `type Manifest struct { UID, GID int; Home, Cwd string; Env, Argv []string; TTY bool; Rows, Cols uint16; Mounts []Mount; Addr, Gateway string; Worktree string; Record Record; Writable []string }` — JSON in the Manifest frame.

- [ ] **Step 1: Write the failing tests** — `TestFrameRoundTrip` (each type), `TestFrameRefusesOversize`, `TestSyncFilePayloadRoundTrip` (path with unicode and spaces), `TestManifestJSONRoundTrip`.
- [ ] **Step 2: Run** `go test ./sandboxvm/...` — Expected: FAIL.
- [ ] **Step 3: Write the schema, regenerate, implement the wrappers.**
- [ ] **Step 4: Run** `go test ./sandboxvm/...` and `go vet ./sandboxvm/...` — Expected: PASS.
- [ ] **Step 5: Commit** the five files.

---

### Task 4: The guest PID 1 (`cmd/sandbox-vm-init`)

**Files:**
- Create: `cmd/sandbox-vm-init/main.go` (PID 1 sequence), `cmd/sandbox-vm-init/session.go` (agent start + relay + sync-out; no PID-1 assumptions, so testable on the host)
- Modify: `Makefile` (a `bin/sandbox-vm-init` target built with `CGO_ENABLED=0`; part of `build`)
- Test: `cmd/sandbox-vm-init/session_test.go`

**Interfaces:**
- Consumes: Task 2 `ChangedPaths`, Task 3 frames and `Manifest`.
- Produces: `type agentProc struct { Cmd *exec.Cmd; PTY *os.File; Stdin io.WriteCloser; Stdout, Stderr io.Reader }` (PTY set in TTY mode, the three pipes otherwise) and `func runSession(conn io.ReadWriter, m Manifest, start func(m Manifest) (*agentProc, error)) (exitCode int, err error)`. PID-1 steps in `main` only: mount `proc`, `sysfs`, `devtmpfs`, `devpts`; overlay root (ro rootfs + tmpfs upper, then `pivot_root`); mount each `Manifest.Mounts`; `ip addr add <Addr> dev eth0; ip link set eth0 up; ip route add default via <Gateway>`; dial vsock CID 2 port 1024; read Manifest; `runSession`; reap orphans (`wait4(-1)` loop) throughout; `reboot(LINUX_REBOOT_CMD_RESTART)` at the end (firecracker exits on guest reboot with `reboot=k`).
- Session behaviour: TTY → a PTY (creack/pty) sized Rows×Cols, Winsize frames applied with `TIOCSWINSZ`; no TTY → three pipes, StdinEOF closes the agent's stdin. The agent runs as UID/GID with `Env`, cwd `Cwd`, in its own process group. Hangup → SIGHUP to the group and the sync starts at once. On agent exit (or after Hangup): `ChangedPaths` → SyncDir/SyncFile (chunked ≤ MaxFramePayload)/SyncSymlink/SyncDelete frames, SyncDone, then Exit{code}.

- [ ] **Step 1: Write the failing tests** (a fake `start` running `/bin/sh -c` on the host, conn = `net.Pipe`):
  - `TestSessionPipesModeIsByteClean`: agent prints `{"a":1}\n` to stdout and `err` to stderr → host side reads exactly those bytes on Stdout/Stderr frames; Exit code 3 for `exit 3`.
  - `TestSessionStdinEOF`: `cat` agent; Stdin frame `hi`, StdinEOF → Stdout `hi`, Exit 0.
  - `TestSessionSyncsChangesBeforeExit`: the agent writes `new.txt` and deletes `old.txt` in a temp worktree with a matching Record → frames SyncFile(new.txt), SyncDelete(old.txt), SyncDone, Exit, in that order.
  - `TestSessionHangupSyncsAtOnce`: agent `sleep 60`; send Hangup → SyncDone arrives within 1 s, then Exit.
  - `TestSessionTTYWinsize` (skip if no `/dev/ptmx`): agent `stty size`; manifest 30×100 → Stdout contains `30 100`.
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm-init/` — Expected: FAIL.
- [ ] **Step 3: Implement** `session.go`, then `main.go`; add the Makefile target (`CGO_ENABLED=0 go build … -o bin/sandbox-vm-init ./cmd/sandbox-vm-init`).
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm-init/` and `make build` — Expected: PASS; `file bin/sandbox-vm-init` says "statically linked".
- [ ] **Step 5: Commit** the three files and the Makefile.

---

### Task 5: Rootfs cache and the jail (`cmd/sandbox-vm` part 1)

**Files:**
- Create: `cmd/sandbox-vm/main.go` (subcommand dispatch), `cmd/sandbox-vm/rootfs.go`, `cmd/sandbox-vm/jail.go`, `cmd/sandbox-vm/landlock_linux.go`
- Modify: `Makefile` (a `bin/sandbox-vm` target built with `CGO_ENABLED=0`, like `sandbox-vm-init`, and part of `build`: Task 7's `restrictWrites` needs `syscall.AllThreadsSyscall`, which refuses under cgo)
- Test: `cmd/sandbox-vm/rootfs_test.go`, `cmd/sandbox-vm/jail_test.go`

**Interfaces:**
- Produces:
  - `sandbox-vm rootfs --image <podman image ID> --init <path to sandbox-vm-init> --cache <dir>` → prints the image path. Name `rootfs-<image ID 12>-<sha256(init) 12>.ext4`. Under an exclusive `flock` on `<cache>/rootfs.lock`; build into `<name>.tmp` then rename. Build: `podman create` + `podman export` into a staging dir inside `podman unshare`, copy the init to `/sbin/sandbox-vm-init`, `mkfs.ext4 -q -d <staging> <tmp> <size>` inside `podman unshare` (ownership stays root's), size = staged bytes × 1.3 + 256 MiB; remove the staging dir and the created container. Older `rootfs-*.ext4` for the same image prefix are removed after a successful build.
  - `func rootfsName(imageID, initPath string) (string, error)` (tested directly).
  - `sandbox-vm jail --root <tmpdir> [--bind SRC:DST[:ro]]... [--dev SRC:DST]... [--resolv <ip>] -- PROG ARGS...` — run **as** `unshare --mount --propagation private sandbox-vm jail …` inside the run's user namespace: mount a tmpfs at `--root`, create mount points, bind each source, write `/etc/resolv.conf` (`nameserver <ip>`) when `--resolv`, `chroot`, `chdir /`, `PR_SET_NO_NEW_PRIVS`, a Landlock ruleset handling all filesystem access rights with read+exec on `/` of the jail and write on the bound rw targets only (best effort ABI ≥ 1; refuse to start when Landlock is unavailable: the requirement is not met otherwise), then `execve` PROG. `no_new_privs` and `landlock_restrict_self` act on the calling thread, so both and the `execve` run on one `runtime.LockOSThread`ed thread.
  - `func landlockRestrict(rwPaths, roPaths []string) error` (linux build tag).
- [ ] **Step 1: Write the failing tests**
  - `TestRootfsName` (stable for the same inputs, changes with either).
  - `TestRootfsConcurrentBuildersShareOneImage`: with `podman`/`mkfs.ext4` replaced by stub scripts on `PATH` (count invocations in a file), two `sandbox-vm rootfs` processes started together → one build, both print the same path, no `.tmp` left.
  - `TestJailArgsParse` (bind/dev/resolv parsing, refusal of a relative path or a `:` in a path).
  - `TestLandlockBlocksOutsideReads` (skip unless Landlock ABI ≥ 1): a child process that restricts itself to a temp dir cannot open a file outside it.
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm/` and `make build` — Expected: PASS; `bin/sandbox-vm` exists.
- [ ] **Step 5: Commit** the files and the Makefile.

---

### Task 6: Netns, pasta, nft and the confined proxy (`cmd/sandbox-vm` part 2)

**Files:**
- Create: `cmd/sandbox-vm/netns.go`
- Test: `cmd/sandbox-vm/netns_test.go`

**Interfaces:**
- Produces:
  - `type netns struct { HolderPID int; pasta *exec.Cmd }`
  - `func startNetns(runDir string) (*netns, error)` — holder: `unshare --user --map-root-user --net --mount --fork -- sh -c 'echo $$ >"$1"; exec sleep infinity' _ <runDir>/holder.pid` (in the run's process group); then `pasta --config-net --foreground --quiet <pid>`; then `nsenter --target <pid> --user --net --mount --preserve-credentials -- sandbox-vm netns-setup …`.
  - `sandbox-vm netns-setup --proxy-port N` — inside the netns: `ip tuntap add tap0 mode tap`, `ip addr add 169.254.200.1/30 dev tap0`, `ip link set tap0 up`, `sysctl net.ipv4.ip_forward=1`, and the nft ruleset from `func nftRules(proxyPort int) string`.
  - `func nftRules(proxyPort int) string` — table `inet sandboxvm`: chain input (hook input, policy accept for non-tap0) with `iifname "tap0" tcp dport <proxyPort> ip daddr 169.254.200.1 accept`, `iifname "tap0" drop`; chain forward (hook forward, policy drop) with no accept rule in stage 1.
  - `func (n *netns) gateway() (string, error)` — the netns default gateway (`ip route show default` via nsenter), for the proxy's resolv.conf.
  - `func startProxy(n *netns, runDir, proxyBin, logPath string, env []string) (*exec.Cmd, error)` — `nsenter … -- unshare --mount --propagation private sandbox-vm jail --root <runDir>/proxy-root --bind <proxyBin>:/proxy:ro --resolv <gateway> -- /proxy`, env = the given proxy env + `SANDBOX_PROXY_BIND=169.254.200.1`, stderr to the log file opened outside the jail; waits until 169.254.200.1:<port> accepts inside the netns (≤ 5 s) or fails naming the log's last line.
- [ ] **Step 1: Write the failing tests** — `TestNftRulesOnlyProxyPortFromTap` (string assertions: the accept rule names the port and 169.254.200.1, the tap0 drop follows it, forward policy is drop and has no accept); `TestNftRulesParse` (skip unless `nft` present: `nft -c -f -` accepts the text inside `unshare -Urn`).
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm/ -run Nft` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm/` — Expected: PASS. Then by hand: `startNetns` + `startProxy` in a scratch program, `curl -x http://169.254.200.1:18080 https://github.com` from inside the netns → 200, `curl https://github.com` without the proxy from a process on tap0's side → refused.
- [ ] **Step 5: Commit.**

---

### Task 7: Disks, firecracker boot and the relay (`sandbox-vm run`, pipes and PTY)

**Files:**
- Create: `cmd/sandbox-vm/run.go`, `cmd/sandbox-vm/disks.go`, `cmd/sandbox-vm/relay.go`, `cmd/sandbox-vm/config.go`
- Test: `cmd/sandbox-vm/config_test.go`, `cmd/sandbox-vm/relay_test.go`

**Interfaces:**
- Consumes: Tasks 2, 3, 5, 6.
- Produces:
  - `type RunConfig struct { RunDir, Worktree, GitCommon, Kernel, Firecracker, Rootfs, ProxyBin, ProxyLog, RescueDir, TaskID string; ProxyEnv, Env, Argv, Writable []string; UID, GID, Vcpus, MemMiB, ProxyPort int; Home string; ByteLimit int64 }` — JSON written by the wrapper, read by `sandbox-vm run --config <file>`.
  - `func makeDisks(c RunConfig) (worktreeImg, gitImg string, rec Record, err error)` — record first (`BuildRecord`), then `mkfs.ext4 -q -d <worktree>` (R4 size) and `mkfs.ext4 -q -d <git common>` (used × 1.2 + 64 MiB), as the user, into `RunDir`; `record.json` saved there for the reaper.
  - `func firecrackerConfig(c RunConfig, wt, git string) ([]byte, error)` — boot args `console=ttyS0 reboot=k panic=1 pci=off quiet init=/sbin/sandbox-vm-init`; drives: rootfs (`/vda`, root, ro), worktree (`/vdb`, rw), git (`/vdc`, ro); `machine-config` vcpus/mem; `network-interfaces` eth0 on tap0; `vsock` `guest_cid 3`, `uds_path /run/vsock/v.sock`. All paths as the jail sees them (`/kernel`, `/disks/…`).
  - Manifest from the config: `Mounts` = vdb at `Worktree` rw, vdc at `GitCommon` ro; `Addr 169.254.200.2/30`, `Gateway 169.254.200.1`; Env = config Env + `HTTPS_PROXY`/`HTTP_PROXY`/`https_proxy`/`http_proxy=http://169.254.200.1:<port>`, `NO_PROXY=`/`no_proxy=` (as `entrypoint.sh`); TTY and size from stdin.
  - `func relay(conn net.Conn, stdin io.Reader, stdout, stderr io.Writer, winch <-chan [2]uint16, recv *Receiver) (exitCode int, synced bool, err error)`.
  - `func restrictWrites(paths []string) error` — a Landlock ruleset that handles only the write rights (reads stay open), allowing them under `paths`, applied to every thread with `syscall.AllThreadsSyscall` (spec §4.3, the sync receiver).
  - Run sequence: own process group (`Setpgid` for children; `<RunDir>/pgid`), netns + proxy, disks, listen on `<RunDir>/vsock/v.sock_1024`, firecracker via the jail (binds: firecracker binary, kernel, the three images, `/dev/kvm`, `<RunDir>/vsock` rw), its stdout+stderr to `<RunDir>/firecracker.log`; accept (timeout 30 s → fail naming the log's last line); then, every child started, `restrictWrites([Worktree, RunDir])` before the first guest frame is read; send Manifest; TTY → `term.MakeRaw` on stdin and SIGWINCH → Winsize frames; relay; write `<RunDir>/synced` when SyncDone was fully applied; exit with the guest's code. `sandbox-vm rescue` (Task 8) likewise restricts itself to its `--out` and its temp directory before reading the disk.
- [ ] **Step 1: Write the failing tests** — `TestFirecrackerConfigShape` (JSON: three drives with the right ro flags, vcpus/mem from the config, vsock path, boot args exact); `TestManifestFromConfig` (proxy env present, mounts at the host paths); `TestRelayPipes` (fake guest on `net.Pipe` sends Stdout/Stderr/Exit 7 → bytes on the right writers, code 7); `TestRelayAppliesSync` (fake guest sends SyncFile + SyncDone → file in the worktree, `synced` true); `TestRestrictWritesBlocksOutside` (skip unless Landlock ABI ≥ 1; a child process re-executing the test binary restricts itself to one temp dir: a write there succeeds, a write to a sibling temp dir fails with EACCES, a read of the sibling succeeds).
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm/` — Expected: PASS. By hand with a RunConfig for a scratch worktree: `bin/sandbox-vm run --config c.json` with `Argv ["/bin/bash","-c","echo hi; touch made; exit 3"]` → prints `hi`, exits 3, `made` is in the worktree; the same under `script -qc` (a PTY) with `Argv ["/bin/bash"]` → an interactive prompt, `stty size` follows a terminal resize.
- [ ] **Step 5: Commit.**

---

### Task 8: Cancel and rescue

**Files:**
- Modify: `cmd/sandbox-vm/run.go`, `cmd/sandbox-vm/relay.go`
- Create: `sandboxvm/rescue.go`, `cmd/sandbox-vm/rescue.go`
- Test: `sandboxvm/rescue_test.go`, `cmd/sandbox-vm/cancel_test.go`

**Interfaces:**
- Produces:
  - In `run`: SIGHUP or SIGTERM → send Hangup at once, keep applying frames; SIGTERM/SIGHUP received before the guest connected → kill the process group and exit 129/143 without waiting.
  - `func Rescue(guestTree, worktree string, rec Record, out string, writable []string, limit int64) (files int, err error)` — every path that is changed or deleted in `guestTree` relative to `rec` and whose guest version is not what the host worktree holds now (or the worktree is gone) goes to `out` at its relative path (same R5 and path rules); deleted paths listed one per line in `out/deleted.txt`; `out` is created only when there is at least one entry.
  - `sandbox-vm rescue --disk <worktree.ext4> --record <record.json> --worktree <path> --out <dir> [--writable a,b] [--limit N]` — `debugfs -R "rdump / <tmp>"`, then `Rescue`; prints `rescued <n> file(s) to <dir>` or nothing.
- [ ] **Step 1: Write the failing tests** — `TestRescueOnlyWhatDidNotArrive` (two changed files, one already identical in the worktree → only the other rescued); `TestRescueWorktreeGone` (worktree path missing → all changes rescued); `TestRescueNothingMakesNoDir`; `TestRescueRefusesEscapes` (a symlink in the guest tree pointing outside is not followed); `TestHangupBeforeConnect` (a `run` whose firecracker is a stub that never connects, SIGHUP after 200 ms → exits within 1 s, no process of its group left).
- [ ] **Step 2: Run** `go test ./sandboxvm/ ./cmd/sandbox-vm/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit.**

---

### Task 9: The wrapper: `--runtime=firecracker`, refusals, launch, reaper

**Files:**
- Modify: `scripts/sandbox/agent-in-podman.sh` (runtime `case`; the stage-1 refusals; a `fc_launch` block before the podman `exec`; the reaper's firecracker branch; the summary line)
- Test: `scripts/sandbox/test_firecracker.py` (new; same stub style as `test_runtime.py`), and `scripts/sandbox/test_runtime.py` untouched and green

**Interfaces:**
- Consumes: `sandbox-vm run --config`, `sandbox-vm rootfs`, `sandbox-vm rescue` (Tasks 5, 7, 8); `harness_dirs` (`harness_cache_dir`, `harness_state_dir`).
- Produces:
  - Test seams in the runner's env: `HARNESS_SANDBOX_VM_BIN` (default `$sandbox_dir/../../bin/sandbox-vm`), `HARNESS_SANDBOX_VM_INIT` (default `…/bin/sandbox-vm-init`), `HARNESS_SANDBOX_KVM` (default `/dev/kvm`).
  - Run config fields as Task 7's `RunConfig`; `RunDir` per R3; `RescueDir` = `$harness_state_dir/sandbox/rescue/${HARNESS_TASK_ID:-pid$$}-<UTC>`; `ProxyEnv` = the same values the podman path puts in `FW` for proxy mode (allowlist inputs, `SANDBOX_NO_DEFAULT_DOMAINS`, port).
  - Summary line: `runtime=firecracker vcpus=<n> mem=<size> worktree=copy` and `pids=N(ignored)` when set.
  - Reaper, firecracker branch: after the wrapper pid is gone, `kill -TERM -<pgid>`, 2 s, `kill -KILL -<pgid>`; when `<RunDir>/synced` is absent and the worktree disk exists → `sandbox-vm rescue …` and its line into the reaper log and `run.txt`; copy the proxy log to the archive; `run.txt` ends `vm removed`; remove `RunDir`.
- [ ] **Step 1: Write the failing tests** (`test_firecracker.py`, stub `sandbox-vm` that dumps its argv and config to a file and exits 0; a temp file standing in for `/dev/kvm`):
  - `test_refusals`: one subTest per stage-1 refusal in Global Constraints → exit 2, a reason naming the flag or setting, no run dir created, stub never called.
  - `test_launch_config`: `--runtime=firecracker --omit-harness-cli` on a linked worktree with `HARNESS_SANDBOX_CPUS=1.5`, `HARNESS_SANDBOX_MEMORY=2g` → stub called with `run --config`; config has `Vcpus 2`, `MemMiB 2048`, `Argv` the bash command, `Worktree`/`GitCommon` the real paths, `ProxyPort 18080`, `RescueDir` under `$XDG_STATE_HOME/harness/sandbox/rescue/`, `RunDir` under `$XDG_CACHE_HOME/harness/sandbox/firecracker/runs/`.
  - `test_defaults`: no CPUS → `Vcpus 2`; no MEMORY → `MemMiB 3072`; `HARNESS_SANDBOX_MEMORY=none` → exit 2.
  - `test_summary_line`: stderr's summary contains `runtime=firecracker vcpus=2 mem=3g worktree=copy`; with `HARNESS_SANDBOX_PIDS=64` also `pids=64(ignored)` and the warning.
  - `test_reaper_rescues_when_not_synced`: stub `run` exits without writing `synced`; stub `rescue` records its call → after the wrapper exits, the reaper called `rescue` with the run's disk, record and `RescueDir`, and `RunDir` is gone.
  - `test_reaper_skips_rescue_when_synced`.
- [ ] **Step 2: Run** `python3 -m unittest discover -s scripts/sandbox -p 'test_firecracker.py'` — Expected: FAIL.
- [ ] **Step 3: Implement.** Before writing `fc_launch`, list every host artifact the wrapper creates between the runtime `case` and the podman `exec` (`mktemp`, relay, host pipe, seccomp profile, cidfile, image inspect); each one is either guarded off for this runtime or shared; name the list in the commit message.
- [ ] **Step 4: Run** the new test and the whole sandbox suite (`python3 -m unittest discover -s scripts/sandbox -p 'test_*.py'`) — Expected: all PASS, existing tests untouched.
- [ ] **Step 5: Commit.**

---

### Task 10: Live checks, docs, landing

**Files:**
- Modify: `docs/sandbox-features.md` (a "Firecracker runtime (`--runtime=firecracker`, stage 1)" section: install — release binary + CI kernel and the two settings; what runs, what is refused; the rescue directory; the host-side operations limit (D19); measurements), `docs/sandbox-security.md` (residual-risk rows from spec §11), `scripts/sandbox/README.md` (runtime list)
- Modify: the spec only if a measurement contradicted it

- [ ] **Step 1: Live checks through the wrapper** (a scratch linked worktree, the real image, firecracker and kernel; record each result with its command in the docs section):
  1. one-shot `bash -c 'echo hi; exit 3'` without a TTY → stdout exactly `hi\n`, exit 3;
  2. interactive under a PTY → prompt, a resize changes `stty size`, `exit` returns;
  3. `curl https://github.com` in the guest → 200 via the proxy; `curl https://example.com` → 403 and a `DENY` in the proxy log; `curl --noproxy '*' https://github.com` → fails; a raw TCP connect to the netns gateway's port 53 → fails;
  4. the worktree: a file made in the guest arrives at exit; a file also changed on the host meanwhile → host kept, conflict line in the runner log; `git status` works in the guest, `git commit` fails;
  5. cancel: a running interactive session sent SIGHUP (as the runner's hangup ladder) after creating 20 files → files in the worktree or in the rescue directory, the count logged; nothing left: no firecracker, pasta, holder or proxy process, no `RunDir`;
  6. a worktree with a fifo starts and the fifo is not synced;
  7. confinement: from inside the jailed proxy's namespace, a read of a file in the user's home fails (run a `cat` through the same `sandbox-vm jail` invocation); the same for firecracker's jail;
  8. boot-to-prompt time, cold and warm rootfs cache.
- [ ] **Step 2:** Through a dummy harness (`scripts/dummy-harness.sh up --agent fake`, bash profile with `--agent-arg --runtime=firecracker --agent-arg --omit-harness-cli`): a one-shot session's output and exit status in `ls`, and an interactive session opened and cancelled from the TUI → the rescue line in the runner log. `down` afterwards.
- [ ] **Step 3:** Write the docs; `make test` — Expected: rc 0.
- [ ] **Step 4: Commit** docs (and spec if changed), then land with `python3 scripts/land.py` (the spec and this plan land with the code).
