# Firecracker runtime, stage 2b (claude, pi, opencode) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `--runtime=firecracker` runs claude, pi and opencode: their host programs on the program disk, their state on a per-run state disk (the host's configuration copied by default, the seed under `--isolated-state`), claude's and pi's credential injected through the netns proxy, and `state.tar` in the run archive under `--isolated-state`.

**Architecture:** The wrapper keeps building podman's per-agent lists (`AUTH`, `HOSTBIN`) as today; under firecracker a translator turns them into the run config — programs, a staged home tree for the state disk, the guest env, the proxy's env and by-name env, the relay socket and the injector port — and refuses any form it does not know (D25). `sandbox-vm` makes the state disk from the staged tree and the guest mounts it at the agent's home before the worktree; the proxy in the netns also serves the injector on 169.254.200.1:18081. The reaper extracts the state disk into `state.tar` with the rescue's bounded dump.

**Tech Stack:** Go 1.26, bash + python unittest, e2fsprogs, nft; the existing `sandbox-connect-proxy` injector and relay.

**Spec:** `docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md` — Req 4, Req 5, §4.3, §4.4, §5 2b, D21, D22, D24, D25. The 2a plan (`docs/superpowers/plans/2026-12-05-sandbox-firecracker-stage2a.md`) describes the program disk and the bridge this builds on. Read the spec whole before Task 1.

## Global Constraints

- runc and gVisor unchanged byte-for-byte: every existing `scripts/sandbox/test_*.py` passes untouched except `test_firecracker.py` (Req 1).
- Agents under firecracker: bash, claude, pi, opencode. codex, agy, kiro exit 2 (stage 5).
- What enters per agent comes from the podman path's `AUTH` and `HOSTBIN` (D25); no second per-agent table, except opencode's copy set (D24), a field of its own agent-table entry.
- Default (no `--isolated-state`): claude and pi inject (Req 4) and get what podman's injection mode copies or mounts, **minus the conversation store**; opencode gets `~/.config/opencode`, `~/.cache/opencode`, `~/.local/state/opencode` and `~/.local/share/opencode/auth.json` when present, never `opencode.db`, `storage/`, `snapshot/` (Req 5, D24). With `--isolated-state`: the seed only, injection only with `--inject-auth` (D22).
- Resume arguments (`A_RESUME_ARGS`) exit 2 under firecracker whatever the flags (Req 5).
- A credential is never written to a file: `SANDBOX_INJECT_KEY` is passed to the proxy by name (as `HARNESS_*` are to the guest in 2a), never in `config.json`, never in the guest's env.
- The injector listens on 169.254.200.1:18081 (the proxy's `SANDBOX_PROXY_BIND` applies to it, `cmd/sandbox-connect-proxy/main.go`); nft accepts that port from tap0 only when injecting; the guest's `NO_PROXY`/`no_proxy` are `169.254.200.1` when injecting (as `entrypoint.sh` sets `127.0.0.1`).
- `state.tar` only under `--isolated-state` with `HARNESS_SANDBOX_RUN_ARCHIVE`, as under podman.
- Public repo, prose read whole before editing, staging by explicit path.

## Plan rulings

- **T1. The state disk is mounted at the agent's home path** (not one bind per entry, which the brainstorming message proposed). The disk holds only the copied entries (T2), never the host's home; mounting it at the home path is what the operator approved (2026-12-06). Why: a bind per entry leaves the parents of a bound path created by PID 1 as root, so an agent's own mkdir beside it fails (the failure the opencode table comment records for podman), and a file bind (`.claude.json`) refuses claude's rename-over with `EBUSY`. With the whole home on the disk, its root owned by the user (`root_owner`), both work. Cost: writes anywhere in the home go to the disk (and to `state.tar`), not to guest memory.
- **T2.** The staged home is built by the wrapper in `<RunDir>/home` with `cp -RL` (symlinks followed, as the seed copy does: the guest could not follow a link to a host path). A staged home over 4 GiB exits 2 naming the largest entry (a symlink into a large tree would otherwise fill the disk).
- **T3.** Disk devices follow drive order: rootfs vda, worktree vdb, git vdc, then progs and state when present, each taking the next letter. One function assigns them for both `firecrackerConfig` and the manifest.
- **T4.** The injector's address in the agent table: `inject_host` (`127.0.0.1`, or `169.254.200.1` under firecracker) is set in the runtime `case` and used by `A_INJECT_ENV` and by `inject_auth.py --host`; podman's values are unchanged. The wrapper's `169.254.200.1` and Go's `tapHost` are pinned equal by a Go test that reads the wrapper.
- **T5.** Translator rules (`fc_translate`, in the wrapper): `-v SRC:DST[:ro]` with DST under the agent's home → copy SRC into the staged home (`<RunDir>/home`) at DST's path relative to the agent's home; `-v SRC:/run/harness-relay/sock` → the relay socket; `--env SANDBOX_INJECT_*=V` → the proxy's env; `--env SANDBOX_INJECT_KEY` (by name) → the proxy's by-name env; any other `--env N=V` → the guest's env; `HOSTBIN`'s `-v SRC:DST:ro` → a program; anything else → exit 2 naming the token.
- **T6.** The program disk takes directories (pi's package): the key covers each entry's relative path, type, mode, link target and content; the copy keeps dirs, regular files and relative symlinks that stay inside the tree (others refused). Content hashing of pi's 15k files measured 0.42 s warm, 2.7 s cold (2026-12-06), accepted like the binaries' (operator, 2026-12-05).
- **T7.** `state.tar`: the reaper runs `sandbox-vm extract --disk <state.ext4> --out <tmp>` (the rescue's bounded dump, factored out) and tars the result; if the extract fails, `state.ext4` itself is moved into the archive and `run.txt` says so.

## Review Focus

1. **pi's key** — must not appear in `config.json`, the manifest, the guest's env, or any log. Tests: `test_pi_key_by_name` (Task 5), `TestProxyPassEnvNotInManifest` (Task 3).
2. **A huge symlinked tree in the agent's config** (`~/.claude/skills/x -> ~/big`) — refused with a reason, not a full host disk. Test: `test_state_staging_bound` (Task 5).
3. **claude rewriting `~/.claude.json` by rename** — works in the guest. Live check 2 (Task 6).
4. **opencode on a host with no `auth.json`** — starts, creates its db in a user-owned `~/.local/share`. Test: `test_opencode_default_copy` (Task 5) for the staging; live check 4 (Task 6) for the run.
5. **Drive letters with progs absent and state present** (bash with `--omit-harness-cli` has neither; claude with `--omit-harness-cli` has state only). Test: `TestDiskLetters` (Task 2).

---

### Task 1: Directories on the program disk

**Files:**
- Modify: `cmd/sandbox-vm/progs.go`, `cmd/sandbox-vm/config.go` (`loadConfig`: Host a regular file **or a directory**), `cmd/sandbox-vm-init/main.go` (`bindAll`: a directory Src gets a directory Dst)
- Test: `cmd/sandbox-vm/progs_test.go`, `cmd/sandbox-vm-init/binds_test.go`

**Interfaces:**
- Produces: `progsKeyDigests` and `buildProgs` keep their signatures; a digest for a directory program is the tree digest (T6). `func copyTree(src, dst string) (bytes int64, digest []byte, err error)` beside `copyProgram`. `bindAll` stats Src (through an injectable `stat func(string) (os.FileInfo, error)`) and creates a directory Dst for a directory Src.

- [ ] **Step 1: Write the failing tests**
  - `TestProgsKeyTree`: a dir with `a`, `sub/b` and a relative symlink `l -> a`; the key changes when a file's content, a mode, a file name, or the link target changes; stable otherwise.
  - `TestProgsImageCopiesTree` (stub mkfs that copies its `-d` source into `<img>.tree` before writing the image): the staged tree has `0/<dirname>/a`, `sub/b` and the symlink as a symlink.
  - `TestCopyTreeRefusesEscapingLink`: a symlink `../../etc/passwd` or absolute → error.
  - `TestBindAllDirectory`: Src reported as a directory → Dst created as a directory, mount called.
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm/ ./cmd/sandbox-vm-init/ -run 'Tree|Escaping|BindAll'` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm/ ./cmd/sandbox-vm-init/` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "sandbox-vm: directories on the program disk"`

---

### Task 2: The state disk at the agent's home

**Files:**
- Modify: `cmd/sandbox-vm/config.go` (RunConfig `StateDir`; `firecrackerConfig`; `manifestFor`), `cmd/sandbox-vm/disks.go` (`makeStateDisk`), `cmd/sandbox-vm/run.go` (build it; jail bind), `cmd/sandbox-vm-init/main.go` (no change expected beyond mount order, which the manifest carries)
- Test: `cmd/sandbox-vm/config_test.go`, `cmd/sandbox-vm/disks_test.go` (new)

**Interfaces:**
- Produces:
  - RunConfig `StateDir string \`json:"state_dir"\`` (absolute; the staged home; empty = no state disk).
  - `func diskLetters(progs, state bool) (progsDev, stateDev string)` — T3 (`""` when absent).
  - `func makeStateDisk(c RunConfig) (string, error)` — `mkfs` of `StateDir` into `<RunDir>/state.ext4`, size = used × 2 + 1 GiB (as the worktree's), `root_owner=UID:GID`.
  - `jailState = "/disks/state.ext4"`; `firecrackerConfig(c RunConfig, progs, state bool)` adds the `state` drive (rw) after progs.
  - `manifestFor`: with a StateDir, the **first** Mount is `{stateDev, c.Home, rw}` (before the worktree, which sits inside the home).
- [ ] **Step 1: Write the failing tests**
  - `TestDiskLetters`: (false,false) → ("",""); (true,false) → ("/dev/vdd",""); (false,true) → ("","/dev/vdd"); (true,true) → ("/dev/vdd","/dev/vde").
  - `TestFirecrackerConfigStateDrive`: with state and no progs, four drives, the fourth `state` at `/disks/state.ext4`, read-write.
  - `TestManifestStateFirst`: StateDir set, Home `/home/u` → Mounts[0] = `{/dev/vdd, /home/u, false}`, Mounts[1] the worktree.
  - `TestMakeStateDiskOwner` (skip without `mkfs.ext4`/`debugfs`): a staged tree with `.claude/settings.json` → the image's root and that file are owned by UID:GID (`debugfs -R "stat /"`, `stat /.claude/settings.json`).
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm/ -run 'DiskLetters|StateDrive|StateFirst|StateDisk'` — Expected: FAIL.
- [ ] **Step 3: Implement**; `runVM` makes the state disk with the other disks, before `restrictWrites`.
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm/` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "sandbox-vm: the state disk, mounted at the agent's home"`

---

### Task 3: The injector through the netns proxy

**Files:**
- Modify: `cmd/sandbox-vm/config.go` (RunConfig `InjectPort`, `RelaySocket`, `ProxyPassEnv`; `loadConfig`; `manifestFor` NO_PROXY), `cmd/sandbox-vm/netns.go` (`nftRules`, `setup`, `startProxy`), `cmd/sandbox-vm/run.go`
- Test: `cmd/sandbox-vm/netns_test.go`, `cmd/sandbox-vm/config_test.go`, `cmd/sandbox-vm/tapconst_test.go` (new, T4)

**Interfaces:**
- Produces:
  - RunConfig `InjectPort int \`json:"inject_port"\`` (0 = none), `RelaySocket string \`json:"relay_socket"\`` (absolute host path or empty), `ProxyPassEnv []string \`json:"proxy_pass_env"\`` (names; only `SANDBOX_INJECT_KEY` accepted).
  - `nftRules(proxyPort, injectPort int, fwd *forward) string` — with `injectPort > 0` one more input accept, same shape as the proxy's line; with 0, byte-identical to today.
  - `netns-setup --inject-port N` (optional).
  - `startProxy(n, runDir, self, proxyBin, logPath string, env, passEnv []string, port, injectPort int, relaySocket string)` — env gets `NAME=value` for each pass name set in `os.Environ()`; with a relay socket, `--bind <sock>:/run/harness-relay/sock` on the jail; waits for the inject port too when set.
  - `manifestFor`: `NO_PROXY=169.254.200.1`, `no_proxy=169.254.200.1` when `InjectPort > 0`.
- [ ] **Step 1: Write the failing tests**
  - `TestNftRulesInjectPort`: `nftRules(18080, 18081, nil)` has `iifname "tap0" ip daddr 169.254.200.1 tcp dport 18081 accept` before the tap0 drop; `nftRules(18080, 0, nil)` equals `stage1Rules`.
  - `TestManifestNoProxyWhenInjecting`: InjectPort 18081 → env has `NO_PROXY=169.254.200.1` and `no_proxy=169.254.200.1`, not `NO_PROXY=`.
  - `TestProxyPassEnvNotInManifest`: `t.Setenv("SANDBOX_INJECT_KEY", "K-123")`, ProxyPassEnv `["SANDBOX_INJECT_KEY"]` → no manifest env entry contains `K-123`; `proxyEnv(c)` (factor the env assembly out of `startProxy` as `func proxyEnv(c RunConfig) []string`) contains `SANDBOX_INJECT_KEY=K-123`.
  - `TestLoadConfigRefusesBadInject`: ProxyPassEnv `["HOME"]`, InjectPort 70000, a relative RelaySocket → error.
  - `TestWrapperTapHostMatches` (T4): the wrapper's `fc_tap_host=` value equals `tapHost`.
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm/ -run 'Inject|NoProxy|PassEnv|TapHost'` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm/` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "sandbox-vm: the credential injector through the netns proxy"`

---

### Task 4: `sandbox-vm extract` and `state.tar`

**Files:**
- Modify: `cmd/sandbox-vm/rescue.go` (factor the bounded dump into `func dumpImage(disk, dir string, maxFile int64) (tree string, cleanup func(), err error)`), `cmd/sandbox-vm/main.go` (`extract`)
- Create: `cmd/sandbox-vm/extract.go`, `cmd/sandbox-vm/extract_test.go`

**Interfaces:**
- Produces: `sandbox-vm extract --disk IMG --out DIR [--max-file N]` — dumps IMG with the same bounds as `rescue` (free-space check, `RLIMIT_FSIZE`, watchdog), restricts its writes to `--out` and its temp dir, moves the tree to `--out` (which must not exist), exit 0; any failure exits non-zero and leaves no `--out`. `rescue` keeps its behaviour, now through `dumpImage`.
- [ ] **Step 1: Write the failing tests** (skip without `mkfs.ext4`/`debugfs`/`e2fsck`): `TestExtractTree` (an image made from a tree with a file, a subdir and a symlink → `--out` holds the same); `TestExtractRefusesExistingOut`; the existing rescue tests stay green.
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm/ -run 'Extract|Rescue'` — Expected: FAIL (no subcommand).
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm/` and `make test`'s cgo-free Landlock line (`CGO_ENABLED=0 go test -count=1 -run 'TestRestrictWrites|TestLandlock|TestJail|TestRescueBounded' ./cmd/sandbox-vm/`) — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "sandbox-vm: extract, the rescue's bounded dump for the state archive"`

---

### Task 5: The wrapper: agents, translator, state staging, archive

**Files:**
- Modify: `scripts/sandbox/agent-in-podman.sh` — the firecracker `case` (agents allowed; `inject_host`; resume refusal); the agent table (`A_INJECT_ENV` with `$inject_host`; opencode's `A_COPY`); the auth block (under firecracker: no conversation-store bind; opencode's default from `A_COPY`); `fc_translate` + staging + its bound; the run config; the reaper's state archive; the summary
- Modify: `scripts/sandbox/inject_auth.py` (`--host`, default `127.0.0.1`), `scripts/sandbox/test_inject_auth.py`
- Test: `scripts/sandbox/test_firecracker.py`

**Interfaces:**
- Consumes: RunConfig keys `state_dir`, `inject_port`, `relay_socket`, `proxy_pass_env`, plus 2a's `programs`, `env`, `proxy_env`; `sandbox-vm extract` (Task 4).
- Produces: opencode's table entry gains `A_COPY=( .config/opencode .cache/opencode .local/state/opencode .local/share/opencode/auth.json )` (paths relative to the home; used only where a runtime copies instead of mounting). `fc_translate` per T5. Summary under firecracker adds ` state=<staged size>` and keeps `auth=`/`history=` as computed.
- [ ] **Step 1: Write the failing tests** (stubs as in `test_firecracker.py`; a fake home with the files named below; stub `claude`, `opencode`, a fake pi package, stub `sandbox-connect-proxy relay` that creates its socket):
  - Drop `claude` from `test_refusals`' agent case; add codex/agy/kiro refusals, and `test_resume_refused` (claude `--continue`, opencode `-c`, pi `--resume x`) → exit 2, no `run`.
  - `test_claude_default`: `config["programs"]` has the claude binary at `/usr/local/bin/claude`; `state_dir` holds `.claude.json`, `.claude/settings.json`, `.claude/skills/s/SKILL.md`, and **no** `.claude/projects` and no `.claude/.credentials.json`; `env` has `ANTHROPIC_BASE_URL=http://169.254.200.1:18081` and the placeholder token; `proxy_env` has `SANDBOX_INJECT_UPSTREAM=unix:/run/harness-relay/sock` and `SANDBOX_INJECT_PORT=18081`; `relay_socket` is the relay's socket; `inject_port == 18081`.
  - `test_pi_key_by_name`: pi default with a fake `~/.pi/agent/auth.json` key `SECRET-PI-KEY` → `proxy_pass_env == ["SANDBOX_INJECT_KEY"]`; `SECRET-PI-KEY` occurs nowhere in `config.json` or under `state_dir`; `state_dir/.pi/agent/models.json` names `http://169.254.200.1:18081`; the package is a program at its host path.
  - `test_opencode_default_copy`: `state_dir` has `.config/opencode/opencode.json`, `.cache/opencode/x`, `.local/state/opencode/model.json`, `.local/share/opencode/auth.json`, and no `opencode.db`, `storage`, `snapshot`; without `auth.json` on the host, no `.local/share/opencode`.
  - `test_isolated_seed_only`: claude `--isolated-state` with a seed holding `.claude/settings.json` → `state_dir` holds the seed's file and no host skill; no `relay_socket`, `inject_port == 0`; with `--inject-auth` the relay keys appear.
  - `test_state_staging_bound`: a symlink in `~/.claude/skills` to a sparse 5 GiB file → exit 2 naming the entry; nothing left in the runs dir.
  - `test_translator_refuses_unknown`: set `HARNESS_SANDBOX_TEST_AUTH_EXTRA=--mount=type=tmpfs` (a test seam that appends one token to `AUTH` under firecracker) → exit 2 naming `--mount`.
  - `test_state_archive`: claude `--isolated-state`, `HARNESS_SANDBOX_RUN_ARCHIVE` set, stub `run` writes `state.ext4`, stub `extract` writes a tree → the run dir has `state.tar` holding the stub's tree; with the stub `extract` failing → `state.ext4` in the run dir and a line in `run.txt`.
- [ ] **Step 2: Run** `python3 -m unittest discover -s scripts/sandbox -p 'test_firecracker.py'` and `-p 'test_inject_auth.py'` — Expected: FAIL.
- [ ] **Step 3: Implement.** Before writing `fc_translate`, list every token form `AUTH` and `HOSTBIN` can hold today (grep their `+=` lines) in the commit message.
- [ ] **Step 4: Run** the whole sandbox suite (`-p 'test_*.py'`) — Expected: all PASS; `test_runtime.py` and the other podman tests untouched.
- [ ] **Step 5: Commit** `git commit -m "sandbox: --runtime=firecracker runs claude, pi and opencode (stage 2b)"`

---

### Task 6: Live checks, docs, landing

**Files:**
- Modify: `docs/sandbox-features.md` (the Firecracker section: agents, what enters per agent, injection, `state.tar`, the refusals), `scripts/sandbox/README.md` (the stage mention), `docs/backlog.md` (the Git-hole entry's stage mention; R9 is revisited here — report, do not change), the spec only if a check contradicts it

- [ ] **Step 1: Live checks through the wrapper** (record each with its command):
  1. claude one-shot `-p 'reply ok' --model haiku --output-format stream-json --verbose` → valid stream-json, a result `ok`, `INJECT POST … /v1/messages -> 200` in the proxy log and the relay log, no `.credentials.json` in the guest (`ls`).
  2. claude interactive under a PTY: the TUI starts without the trust dialog, `/model` changes the model (rename-over of `.claude.json` / `settings.json` works), exit.
  3. pi one-shot through the injector (`INJECT` line, an answer).
  4. opencode `run 'reply ok'` (anonymous Zen) → an answer; `~/.local/share/opencode/opencode.db` created in the guest.
  5. claude `--isolated-state --inject-auth` with an empty seed and `HARNESS_SANDBOX_RUN_ARCHIVE` → an answer; `state.tar` holds the run's `projects/<cwd>/` conversation.
  6. `--continue` → exit 2.
- [ ] **Step 2:** Through a dummy harness: a one-shot claude session whose prompt runs the wrapper from a linked worktree (as 2a's check), output in `record get`; `down` afterwards.
- [ ] **Step 3:** Write the docs; `make test` — Expected: rc 0.
- [ ] **Step 4: Commit**, land with `python3 scripts/land.py` (spec D24/D25 and this plan land with the code).
