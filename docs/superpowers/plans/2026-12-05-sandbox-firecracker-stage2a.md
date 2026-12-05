# Firecracker runtime, stage 2a (program disk + harness-cli bridge) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Under `--runtime=firecracker`, the bash agent gets a working harness-cli by default: the host's harness-cli on a cached read-only program disk, the `HARNESS_*` env in the manifest, and a netns forward rule that lets the guest reach the harness server's one `ip:proto:port` and nothing else. `--omit-harness-cli` stops being required.

**Architecture:** The wrapper adds three things to the run config: the programs to carry (`host` file → `guest` path), the *names* of the `HARNESS_*` variables to pass (values stay in the environment `sandbox-vm` inherits from the wrapper's `exec`, never on disk), and the server to forward to. `sandbox-vm` builds (or reuses) a content-addressed ext4 image of the programs under the Firecracker cache, attaches it as a fourth drive, adds a forward + masquerade rule for the server to the netns's nft ruleset, and puts the env and a rewritten `HARNESS_SERVER_CID` in the manifest. The guest mounts the program disk read-only and bind-mounts each program at its guest path.

**Tech Stack:** Go 1.26 (`golang.org/x/sys/unix`), nft, pasta (its default `--map-host-loopback` = the netns gateway), e2fsprogs `mkfs.ext4`, bash + python unittest for the wrapper.

**Spec:** `docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md` — §4.2 (forward rule), §4.4 (agent binary disk), §5 item 2a, D21–D23. The stage 1 plan (`docs/superpowers/plans/2026-12-05-sandbox-firecracker-stage1.md`) describes the code this builds on. Read the spec whole before Task 1.

## Global Constraints

- runc and gVisor unchanged byte-for-byte: every existing `scripts/sandbox/test_*.py` passes; `test_runtime.py` untouched (spec Req 1).
- With `--omit-harness-cli` (and so with no programs and no server) the run is exactly stage 1's: three drives, the stage-1 nft ruleset text, the stage-1 manifest.
- The guest reaches only: the proxy port on 169.254.200.1, and, when bridged, the server's one `ip:proto:port`. Nothing else is forwarded (§4.2).
- A server on the host's loopback (`127.*`, `localhost`) is reached at the netns gateway address, which pasta maps to the host's loopback by default (`pasta --help`: `--map-host-loopback … default: gateway address`); the forward rule names that one port, because the mapping reaches every port on the host's loopback.
- `HARNESS_*` values are never written to a file: the config carries names; `sandbox-vm` reads values from its own environment.
- The env names passed are exactly those the podman path forwards (the filter at `agent-in-podman.sh` "harness control plane": every `HARNESS_*` except `HARNESS_MEMORY_DIR`, `HARNESS_SANDBOX_MEMORY_ROOTS`, `HARNESS_SANDBOX_TOOLCHAINS`, `HARNESS_SANDBOX_ISOLATED_SEED`, `HARNESS_SANDBOX_RUN_ARCHIVE`, and `HARNESS_SERVER_CID`, which is passed rewritten). One shell function serves both runtimes.
- harness-cli is at `/usr/local/bin/harness-cli` in the guest, as in the container. Like podman's single-file bind, the guest's copy is the one that existed at start.
- Program disk cache: `<harness cache>/sandbox/firecracker/progs-<key>.ext4` (the dir the wrapper already passes as the rootfs `--cache`); `scripts/check_home_dirs.py` stays green.
- Public repo: no local paths, hosts or addresses in committed files (`scripts/land.py` checks). Prose: read the whole file, then edit. Stage by explicit path.

## Plan rulings

- **S1.** The guest mounts the program disk at `/run/sandbox-progs` (ro); program *i* is the image's `/<i>/<basename of host>`, bind-mounted onto its guest path. Bind mounts (not symlinks) so a program at its guest path is that path for `readlink -f`, as under podman. 2a carries regular files only; 2b adds directories (pi's package).
- **S2.** Cache key = sha256 over, for each program in order, `guest path \0 mode \0 sha256(content) \0`; name `progs-<first 16 hex>.ext4`. Built under an exclusive `flock` on `<cache>/progs.lock` into `<name>.tmp`, renamed into place; the used image's mtime is set to now (under the lock); other `progs-*.ext4` with an mtime older than 24 h are removed (under the lock). A run in progress uses an image whose mtime it set at start, so pruning cannot take an image a run started within the last day; a run older than a day has its image open in firecracker already, which unlinking does not disturb.
- **S3.** A server the guest cannot be given a forward for — no parsable port, a host name that is not an IPv4 literal, IPv6 (`[::1]` included), or an IPv4 address of this host itself (spec §2 row 12: pasta gives the netns a copy of the host's address, so the guest's traffic to it never leaves the netns; the wrapper checks `ip -4 -o addr show`) — warns and forwards nothing, as `--runtime=gvisor` does for its unreachable cases (the sibling at "A server on the host's LOOPBACK"); the run starts, harness-cli is still carried, and the warning says it will not connect.
- **S4.** The guest's `HARNESS_SERVER_CID` = `<transport>:<dest ip>:<port>-<id>`: the original transport and id, the dest ip being the server's IPv4 or, for a loopback server, the netns gateway. The transport (`tcp`, `udp`, `ws`, …) is kept as it was; nft's protocol is `udp` for `udp`, else `tcp` (the wrapper's existing `server_proto`).
- **S5.** A failed program bind in the guest is handled like a failed disk mount: a Log frame, Exit 125, no agent.

## Review Focus

1. **The host's other loopback services.** The gateway mapping reaches every port on the host's loopback; from the guest, a port other than the server's must be refused. Test: `TestNftRulesForwardOnlyServer` (Task 2) and live check 3 (Task 5).
2. **Secrets on disk.** `config.json` sits in the cache dir; a value of `HARNESS_*` (e.g. a task credential) must not be in it. Test: `test_bridge_config_holds_names_not_values` (Task 4).
3. **A `make build` between two runs** (harness-cli changes) — the second run builds a new image, the first keeps its own; neither is removed under a running VM. Test: `TestProgsImageRebuildsOnChangeAndPrunesOld` (Task 3).
4. **A server address the guest cannot reach** (host name, IPv6, no port) — warning, run starts, no forward rule, no `HARNESS_SERVER_CID` in the guest env. Test: `test_bridge_unforwardable_server_warns` (Task 4).
5. **Replies from the server.** The forward chain's policy is drop; a guest's request that leaves must get its answer back (TCP and UDP). Test: the `ct state established,related accept` assertion in `TestNftRulesForwardOnlyServer`, and live checks 1–2 (Task 5) over a TCP and a UDP server.

---

### Task 1: Measure the forward path

Throwaway measurement; only the result is committed (spec §2, a new row 12 with the command). **If (a) fails, stop and report: the loopback case needs another route (e.g. an explicit `--map-host-loopback` address), which comes back to the spec.**

**Files:**
- Modify: `docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md` (§2 table, row 12)

- [ ] **Step 1:** In a scratch setup shaped like `startNetns` + `netns-setup` (`cmd/sandbox-vm/netns.go`) — userns+netns holder, `pasta --config-net --foreground --quiet -t none -u none -T none -U none <pid>`, a stand-in "guest" (a nested netns on a veth pair addressed 169.254.200.2/30 ↔ 169.254.200.1/30 is enough; the VM is not needed), `ip_forward=1`, a forward rule for one port and `masquerade` for 169.254.200.0/30 — measure:
  - (a) guest → `<netns gateway>:P/tcp` reaches a listener on the host's `127.0.0.1:P`; the same for `/udp` (`socat`);
  - (b) guest → `<host LAN IPv4>:P/tcp` reaches a listener on that address;
  - (c) guest → `<netns gateway>:Q` (another host-loopback listener, not in the rule) is refused/dropped.
- [ ] **Step 2:** Write row 12 (result + command), commit: `git add docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md docs/superpowers/plans/2026-12-05-sandbox-firecracker-stage2a.md && git commit -m "sandbox-vm: stage 2a measurement (the server forward)"`

---

### Task 2: The server forward and the bridged env (`cmd/sandbox-vm`)

**Files:**
- Modify: `cmd/sandbox-vm/config.go` (RunConfig fields, `loadConfig` checks, `manifestFor`), `cmd/sandbox-vm/netns.go` (`nftRules`, `setup`, `netnsSetupMain`), `cmd/sandbox-vm/run.go` (pass the forward and the server ip)
- Test: `cmd/sandbox-vm/config_test.go`, `cmd/sandbox-vm/netns_test.go`

**Interfaces:**
- Produces:
  - `type Server struct { Transport string \`json:"transport"\`; Proto string \`json:"proto"\`; IP string \`json:"ip"\`; Port int \`json:"port"\`; ID string \`json:"id"\`; HostLoopback bool \`json:"host_loopback"\` }`
  - RunConfig gains `PassEnv []string \`json:"pass_env"\`` and `Server *Server \`json:"server,omitempty"\``.
  - `loadConfig` refuses: a `PassEnv` name not starting `HARNESS_` or equal to `HARNESS_SERVER_CID`; a Server with Proto not `tcp`/`udp`, Port outside 1–65535, empty Transport or ID, or (when not HostLoopback) an IP that is not IPv4.
  - `type forward struct { Proto, IP string; Port int }`; `func serverForward(c RunConfig, gateway string) *forward` (nil without a Server; IP = gateway when HostLoopback).
  - `func nftRules(proxyPort int, fwd *forward) string` — with nil, byte-identical to today's text. With fwd, the forward chain gets `ct state established,related accept` and `iifname "tap0" ip daddr <IP> <proto> dport <Port> accept`, and a `nat` chain (`type nat hook postrouting priority 100`) with `ip saddr 169.254.200.0/30 oifname != "tap0" masquerade`.
  - `netns-setup` takes `--forward PROTO:IP:PORT` (optional) and, when given, writes `1` to `/proc/sys/net/ipv4/ip_forward` before loading the rules.
  - `func (n *netns) setup(proxyPort int, fwd *forward) error`.
  - `func manifestFor(c RunConfig, tty bool, rows, cols uint16, fwd *forward) sandboxvm.Manifest` — Env additionally gets `NAME=value` for each `PassEnv` name set in `os.Environ()` (unset names skipped), and with fwd `HARNESS_SERVER_CID=<Transport>:<fwd.IP>:<Port>-<ID>` (S4).
  - In `runVM`: `fwd := serverForward(c, gw)` with the gateway from `n.gateway()`, passed to `setup` and `manifestFor`.

- [ ] **Step 1: Write the failing tests**
  - `TestNftRulesStage1Unchanged`: `nftRules(18080, nil)` equals the stage-1 text (copy today's output into the test as the golden).
  - `TestNftRulesForwardOnlyServer`: `nftRules(18080, &forward{"udp", "10.0.2.2", 7000})` contains `ct state established,related accept`, `iifname "tap0" ip daddr 10.0.2.2 udp dport 7000 accept`, the masquerade line; the forward chain's policy is still drop; no other `accept` in the forward chain.
  - `TestNftRulesForwardParse` (skip unless `nft` and `unshare` present): the text with a forward passes `nft -c -f -` inside `unshare -Urn`.
  - `TestServerForwardLoopbackUsesGateway`: HostLoopback → IP is the gateway passed; not loopback → the Server's IP; nil Server → nil.
  - `TestManifestPassesEnvByName`: with `t.Setenv("HARNESS_TASK_ID", "abc")`, `PassEnv ["HARNESS_TASK_ID", "HARNESS_UNSET_X"]` and a Server `{Transport: "udp", Proto: "udp", HostLoopback: true, Port: 7000, ID: "*"}` with gateway `10.0.2.2` → Env contains `HARNESS_TASK_ID=abc` and `HARNESS_SERVER_CID=udp:10.0.2.2:7000-*`, no `HARNESS_UNSET_X`.
  - `TestLoadConfigRefusesBadBridge`: table — `PassEnv ["PATH"]`, `["HARNESS_SERVER_CID"]`, Server port 0, proto `sctp`, IP `example.com` without HostLoopback → error.
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm/ -run 'Nft|ServerForward|Manifest|LoadConfig'` — Expected: FAIL (undefined / wrong signatures).
- [ ] **Step 3: Implement** the Interfaces above; update the existing callers and tests of `nftRules`, `setup` and `manifestFor` to the new signatures (nil / no Server keeps their expectations).
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm/` and `go vet ./cmd/sandbox-vm/` — Expected: PASS.
- [ ] **Step 5: Commit** the five files: `git commit -m "sandbox-vm: the harness server forward and the bridged HARNESS_* env"`

---

### Task 3: The program disk (`cmd/sandbox-vm`, `cmd/sandbox-vm-init`, `sandboxvm`)

**Files:**
- Create: `cmd/sandbox-vm/progs.go`, `cmd/sandbox-vm/progs_test.go`
- Modify: `sandboxvm/manifest.go` (`Bind`), `cmd/sandbox-vm/config.go` (RunConfig `Cache`, `Programs`; `firecrackerConfig`; `manifestFor` mounts/binds), `cmd/sandbox-vm/run.go` (build the image, the jail bind), `cmd/sandbox-vm-init/main.go` (binds after `mountDisks`)
- Test: `cmd/sandbox-vm/config_test.go`, `cmd/sandbox-vm-init/session_test.go` (or a new `binds_test.go`)

**Interfaces:**
- Consumes: Task 2's `manifestFor` signature.
- Produces:
  - `type Program struct { Host string \`json:"host"\`; Guest string \`json:"guest"\` }`; RunConfig gains `Cache string \`json:"cache"\`` and `Programs []Program \`json:"programs"\``. `loadConfig`: both paths of every Program absolute, Host a regular file; Cache absolute when Programs is non-empty.
  - `func progsKey(progs []Program) (string, error)` (S2) and `func progsImage(cache string, progs []Program, uid, gid int) (string, error)` — S2's build/reuse/prune; staging dir `<name>.staging` under the cache holding `<i>/<basename>` copies (content and mode), `mkfs` (the existing helper in `disks.go`) with `root_owner=uid:gid`, size = content bytes × 1.2 + 16 MiB, staging removed.
  - `sandboxvm.Bind struct { Src string \`json:"src"\`; Dst string \`json:"dst"\` }`; `Manifest.Binds []Bind \`json:"binds,omitempty"\``.
  - Constants `progsMount = "/run/sandbox-progs"`, `jailProgs = "/disks/progs.ext4"`.
  - `func firecrackerConfig(c RunConfig, progs bool) ([]byte, error)` — with progs a fourth drive `{"progs", jailProgs, false, true}` (guest `/dev/vdd`); without, unchanged.
  - `manifestFor`: with Programs, Mounts gets `{Device: "/dev/vdd", Path: progsMount, ReadOnly: true}` and Binds gets `{progsMount + "/<i>/" + base(Host), Guest}` per program.
  - `runVM`: with Programs, `progsImage(c.Cache, c.Programs, c.UID, c.GID)` before the jail (and before `restrictWrites`), and `--bind <img>:/disks/progs.ext4:ro` on firecracker's jail.
  - Guest: `func bindAll(binds []sandboxvm.Bind, mount func(src, dst string) error) error` in `cmd/sandbox-vm-init` — for each: `MkdirAll(dir(Dst))`, create `Dst` as an empty file if missing, `mount(Src, Dst)`; `main` calls it after `mountDisks` with `unix.Mount(src, dst, "", unix.MS_BIND, "")`; a failure goes the way of a `mountDisks` failure (S5).

- [ ] **Step 1: Write the failing tests**
  - `TestProgsKey`: stable for the same inputs; changes with content, mode, guest path, order.
  - `TestProgsImageReuses` (stub `mkfs.ext4` on PATH counting calls, as `TestRootfsConcurrentBuildersShareOneImage` does): two calls with the same program → one build, same path, no `.tmp` or `.staging` left; two concurrent processes → one build.
  - `TestProgsImageRebuildsOnChangeAndPrunesOld`: build A; set A's mtime to 25 h ago; build B (changed content) → A removed, B present. Build A again fresh, build B → A kept (mtime < 24 h).
  - `TestFirecrackerConfigProgsDrive`: with progs, four drives, the fourth `progs` read-only at `/disks/progs.ext4`; without, the stage-1 three (existing `TestFirecrackerConfigShape` unchanged).
  - `TestManifestProgsBinds`: Programs `[{"/x/bin/harness-cli", "/usr/local/bin/harness-cli"}]` → Mounts ends with the vdd ro mount at `/run/sandbox-progs`; Binds `[{"/run/sandbox-progs/0/harness-cli", "/usr/local/bin/harness-cli"}]`.
  - `TestBindAllCreatesTargets` (guest package): in a temp root, a Dst whose parent and file do not exist → both created, the fake mount got `(Src, Dst)`; a fake mount error → `bindAll` returns it.
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm/ ./cmd/sandbox-vm-init/ ./sandboxvm/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same plus `go vet` on the three packages and `make build` — Expected: PASS; `file bin/sandbox-vm-init` still says statically linked.
- [ ] **Step 5: Commit** the files: `git commit -m "sandbox-vm: the program disk (cached by content), bound at the guest paths"`

---

### Task 4: The wrapper bridges harness-cli under firecracker

**Files:**
- Modify: `scripts/sandbox/agent-in-podman.sh` (drop the bridge refusal in the firecracker `case`; a `bridged_env_names` function used by the podman `CLI` loop and by the firecracker config; the firecracker server decision beside the loopback `NET` block; `cache`, `programs`, `pass_env`, `server` in the run config; the summary line)
- Test: `scripts/sandbox/test_firecracker.py`

**Interfaces:**
- Consumes: RunConfig JSON keys from Tasks 2–3: `cache`, `programs` (`[{host, guest}]`), `pass_env`, `server` (`{transport, proto, ip, port, id, host_loopback}`).
- Produces:
  - `bridged_env_names` — prints one name per line, in `env` order, with the exclusions in Global Constraints; the podman loop becomes `while read -r name; do CLI+=( --env "$name" ); done < <(bridged_env_names)` (same argv as today).
  - Under firecracker with the bridge: `programs = [{host: readlink -f $hcli, guest: /usr/local/bin/harness-cli}]`, `pass_env` = `bridged_env_names`, `server` from the existing `cid` split — `127.*`/`localhost` → `host_loopback: true, ip: ""`; an IPv4 literal → that ip; otherwise S3's warning (`[agent-in-podman] warning: the harness server's address <x> cannot be forwarded into the VM (IPv4 literal or the host's IPv4 loopback only); harness-cli in this task will not connect`) and no `server`. `cache` = `$fc_cache` always.
  - Summary line: under firecracker with a `server`, ` server-forward=<proto>/<port>` (the same token podman prints); podman's line unchanged.
- [ ] **Step 1: Write the failing tests** (existing stub style of `test_firecracker.py`):
  - Remove the `("harness-cli", [], {}, None, "--omit-harness-cli")` refusal subTest.
  - `test_bridge_config`: no `--omit-harness-cli`, a stub `harness-cli` on PATH, `HARNESS_SERVER_CID=tcp:192.0.2.10:7000-*`, `HARNESS_TASK_ID=t1` → config `programs == [{"host": <stub realpath>, "guest": "/usr/local/bin/harness-cli"}]`, `"HARNESS_TASK_ID" in pass_env`, `"HARNESS_SERVER_CID" not in pass_env`, `server == {"transport": "tcp", "proto": "tcp", "ip": "192.0.2.10", "port": 7000, "id": "*", "host_loopback": False}`; stderr's summary has `harness-cli=on` and `server-forward=tcp/7000`.
  - `test_bridge_loopback_server`: `HARNESS_SERVER_CID=udp:127.0.0.1:7001-ab` → `server == {"transport": "udp", "proto": "udp", "ip": "", "port": 7001, "id": "ab", "host_loopback": True}`.
  - `test_bridge_config_holds_names_not_values`: `HARNESS_TASK_KEY=SECRET-VALUE-123` in env → the string `SECRET-VALUE-123` occurs nowhere in `config.json`.
  - `test_bridge_unforwardable_server_warns`: subTests `tcp:server.example:7000-*`, `tcp:[::1]:7000-*`, `tcp:192.0.2.10:x-*`, and an IPv4 of this host (read with `ip -4 -o addr show` in the test) → rc as the stub's, the warning on stderr, no `server` key, `programs` still set.
  - `test_omit_keeps_stage1_config`: `--omit-harness-cli` → `programs == []`, `pass_env == []`, no `server`.
- [ ] **Step 2: Run** `python3 -m unittest discover -s scripts/sandbox -p 'test_firecracker.py'` — Expected: FAIL.
- [ ] **Step 3: Implement.** Pass the names to the config's python through a NUL list file, as `argv`/`env` are (`$fc_lists`).
- [ ] **Step 4: Run** the whole sandbox suite: `python3 -m unittest discover -s scripts/sandbox -p 'test_*.py'` — Expected: all PASS, `test_runtime.py` untouched.
- [ ] **Step 5: Commit** both files: `git commit -m "sandbox: --runtime=firecracker bridges harness-cli (stage 2a)"`

---

### Task 5: Live checks, docs, landing

**Files:**
- Modify: `docs/sandbox-features.md` (the Firecracker section: harness-cli bridged by default, how a loopback server is reached, the start-time copy of harness-cli, the stage list), `scripts/sandbox/README.md` (only if it states the bridge refusal), the spec only if a check contradicts it

- [ ] **Step 1: Live checks through the wrapper** (real image, firecracker, kernel; record each with its command in the docs section):
  1. **LAN server, TCP or UDP as the live server is:** from this task's environment (its `HARNESS_*` name a real server), the wrapper with `--sandbox-agent bash --runtime=firecracker` and the agent args `-c 'harness-cli whoami'` (in the argument form the bash preset uses, `scripts/agent_presets.py`) → the task's identity, rc 0.
  2. **Loopback server:** `scripts/dummy-harness.sh up --agent fake` (skill `dummy-harness`), its env eval'd, the same command → the dummy's identity. Then `down`.
  3. **Confinement of the forward:** in the guest, `bash -c 'exec 3<>/dev/tcp/<gateway>/<another host-loopback port>'` and the server host's port 22 → both fail; `curl` through the proxy still works.
  4. `--omit-harness-cli` → the summary has `harness-cli=off`, no fourth drive in `vm.json` (keep the run dir by reading it before exit, or log the drive count).
  5. A second run after `make build` changed harness-cli → a new `progs-*.ext4`, the old one kept (it is < 24 h old).
- [ ] **Step 2:** Through a dummy harness: a one-shot bash session with `--agent-arg --runtime=firecracker` (no `--omit-harness-cli`) running `harness-cli whoami` → its output in the session; `down` afterwards.
- [ ] **Step 3:** Write the docs; `make test` — Expected: rc 0.
- [ ] **Step 4: Commit** docs (and spec if changed), then land with `python3 scripts/land.py` — the spec changes (D21–D23, row 12) and this plan land with the code.
