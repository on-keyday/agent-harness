# gVisor sandbox runtime Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `--agent-arg --runtime=gvisor` runs a sandboxed agent under gVisor (runsc) instead of runc, keeping every sandbox guarantee except ip-mode firewall, which is refused.

**Architecture:** The wrapper `scripts/sandbox/agent-in-podman.sh` parses `--runtime`, finds runsc, adds podman global flags, and (when a memory bound is set) execs podman inside a `systemd-run --user --scope` bound to its own runner unit. `init-firewall-proxy.sh` switches to iptables-legacy and a gVisor-safe final rule when told `SANDBOX_RUNTIME=gvisor`. The reaper gains a sentry-kill fallback.

**Tech Stack:** bash, rootless podman 6.x, runsc (gVisor), systemd user manager, Python `unittest` for offline tests.

**Spec:** `docs/superpowers/specs/2026-11-29-sandbox-gvisor-runtime-design.md`

## Global Constraints

- runc behaviour unchanged: with no `--runtime` or `--runtime=runc`, the `podman run` argv and the firewall script's iptables calls are identical to `main` at `5b4afffe` (spec D4).
- Every refusal prints a line starting `[agent-in-podman] ` to stderr and exits 2.
- No local paths, hostnames or IPs in committed files (`land.py` checks added lines).
- The firewall script never emits an ICMP `REJECT` when `SANDBOX_RUNTIME=gvisor` (spec §2, §3.4).
- `--runtime` values: `runc` (default) and `gvisor` only.
- runsc path: `HARNESS_SANDBOX_RUNSC` if set, else `command -v runsc`.
- Memory bound under gVisor: `systemd-run --user --scope --quiet --collect -p MemoryMax=<mem> -p MemorySwapMax=0 [-p BindsTo=<unit> -p After=<unit>] -- podman --cgroup-manager=cgroupfs …`; no `--memory/--memory-swap` under gVisor.
- Offline tests are discovered by `make scripts-test` (`python3 -m unittest discover -s scripts/sandbox -p 'test_*.py'`, `Makefile:114`); name new files `scripts/sandbox/test_*.py`.

## Review Focus

1. A resumed task whose slot args say `--runtime=runc` and whose task args say `--runtime=gvisor` → exit 2 "contradict", never last-wins. Test in Task 2.
2. `HARNESS_SANDBOX_MEMORY` in a form systemd does not take (`3GB`, `3gi`, `-1`) → exit 2 naming the value, not a systemd-run error at exec time. Test in Task 3.
3. Wrapper started outside any user manager (no user bus) with a memory bound → exit 2 telling the operator to set `HARNESS_SANDBOX_MEMORY=none`. Test in Task 3 (stub systemd-run probe exits 1).
4. `--runtime=gvisor --no-firewall` → no `net-raw`, no `SANDBOX_FIREWALL*`, agent starts. Test in Task 2.
5. Interactive session under the scope keeps keystrokes and TTY (exec chain). Live check in Task 6.

---

### Task 1: Firewall script follows `SANDBOX_RUNTIME`

**Files:**
- Modify: `scripts/sandbox/init-firewall-proxy.sh` (whole file, 61 lines)
- Create: `scripts/sandbox/test_firewall_proxy.py`

**Interfaces:**
- Consumes: env `SANDBOX_RUNTIME` (`gvisor` or unset/anything else), existing `SANDBOX_PROXY_UID`, `SANDBOX_SERVER_IP/PORT/PROTO`.
- Produces: under `gvisor`, every call goes to `iptables-legacy` / `ip6tables-legacy`; final v4 OUTPUT rules are `-A OUTPUT -p tcp -j REJECT --reject-with tcp-reset` then `-A OUTPUT -j DROP`; each v6 call ends `|| exit 1`. Otherwise unchanged.

- [ ] **Step 1: Write the failing tests** in `test_firewall_proxy.py`. Stub executables `iptables`, `ip6tables`, `iptables-legacy`, `ip6tables-legacy` in a temp dir prepended to PATH; each appends `"<name> <args>"` to `$STUB_LOG` and exits `$STUB_RC_<NAME>` (default 0; name upper-cased, `-` → `_`). Run `bash init-firewall-proxy.sh` with `SANDBOX_SERVER_IP=10.0.0.1 SANDBOX_SERVER_PORT=7777`.
  - `test_runc_calls_unchanged`: no `SANDBOX_RUNTIME` → the logged call list equals a literal list transcribed from the current script (first `iptables -F`, …, `iptables -A OUTPUT -j REJECT --reject-with icmp-admin-prohibited`, then the eight `ip6tables` calls); exit 0.
  - `test_gvisor_uses_legacy_only`: `SANDBOX_RUNTIME=gvisor` → no logged line starts with `iptables ` or `ip6tables `.
  - `test_gvisor_final_rules`: the last two `iptables-legacy` calls are `-A OUTPUT -p tcp -j REJECT --reject-with tcp-reset` and `-A OUTPUT -j DROP`; no logged line contains `icmp`.
  - `test_gvisor_v6_failure_is_fatal`: `STUB_RC_IP6TABLES_LEGACY=1` → exit code non-zero.
  - `test_runc_v6_failure_is_tolerated`: no runtime, `STUB_RC_IP6TABLES=1` → exit 0.

- [ ] **Step 2: Run, expect FAIL**: `cd scripts/sandbox && python3 -m unittest test_firewall_proxy -v` → gvisor tests fail.

- [ ] **Step 3: Implement.** At the top choose `IPT=iptables IP6T=ip6tables`, or `iptables-legacy`/`ip6tables-legacy` when `SANDBOX_RUNTIME=gvisor`; replace each `iptables`/`ip6tables` call with `"$IPT"`/`"$IP6T"`. Branch only the final v4 rule and the v6 block on the runtime. Add a comment at the branch: gVisor wedges on an ICMP REJECT (a `connect()` hits it and the sandbox ignores SIGKILL), `icmp-admin-prohibited` is unsupported there, and the container has live IPv6, hence fatal v6 calls. Update the echo at the end to name the backend.

- [ ] **Step 4: Run, expect PASS**: same command → 5 tests OK. Also `bash -n scripts/sandbox/init-firewall-proxy.sh`.

- [ ] **Step 5: Commit**: `git add scripts/sandbox/init-firewall-proxy.sh scripts/sandbox/test_firewall_proxy.py && git commit -m "sandbox: the proxy firewall takes a gVisor backend"`

### Task 2: `--runtime` flag, runsc, gVisor podman flags, refusals

**Files:**
- Modify: `scripts/sandbox/agent-in-podman.sh` — header flag docs (`:34-139`), parse loop (`:178-209`), conflicts (`:242-257`), a new runtime block after the fw_mode block (after `:290`), log line (`:1215`), final exec (`:1334`)
- Create: `scripts/sandbox/test_runtime.py`

**Interfaces:**
- Consumes: Task 1's `SANDBOX_RUNTIME` contract.
- Produces (shell variables Task 3/4 use): `runtime` (`runc|gvisor`); `runsc_bin` (absolute path, gVisor only); array `PODMAN_GLOBAL` (global flags placed between `podman` and `run`; empty under runc); the final line becomes `exec "${SCOPE[@]}" podman "${PODMAN_GLOBAL[@]}" run --rm -i …` with `SCOPE=()` declared here (Task 3 fills it).

- [ ] **Step 1: Write the failing tests** in `test_runtime.py`. Harness: temp dir with stubs on PATH — `podman` (appends its argv as one JSON list per line to `$STUB_LOG`, exits 0), `systemd-run` (same log, exits `$STUB_SYSTEMD_RC` default 0), and an executable `runsc` file. Invoke `<tmp>/bash-in-podman.sh` (a symlink to the real wrapper) with cwd = a fresh non-git temp dir and an environment built from scratch (no inherited `HARNESS_*`, so the run does not depend on being inside a task): `PATH=<stubs>:/usr/bin:/bin`, `TMPDIR=<tmp>`, `HOME=<tmp>`, `HARNESS_SANDBOX_RUNSC=<tmp>/runsc`, `XDG_RUNTIME_DIR` passed through; always passing `--allow-userns` (skips the seccomp derivation, which needs a real podman). The `podman run` argv is the logged line containing `run`; for the scope case it is the tail after `--` in the `systemd-run` line.
  - `test_default_is_runc_and_unchanged`: no `--runtime` → `run` argv has no `--runtime`, no `--runtime-flag`, no `--cgroup-manager`; has `--memory 3g --memory-swap 3g`; no `systemd-run` invocation logged.
  - `test_runtime_runc_explicit_same_as_default`: `--runtime=runc` argv == default argv except for nondeterministic tokens (cidfile path, proxy-log path) — compare after masking `/sandbox-cid.` and `/sandbox-proxy-` tokens.
  - `test_unknown_runtime_refused`: `--runtime=kata` → rc 2, stderr starts `[agent-in-podman] --runtime`.
  - `test_empty_runtime_refused`: `--runtime=` → rc 2.
  - `test_contradicting_runtimes_refused`: `--runtime=runc --runtime=gvisor` → rc 2, stderr contains `contradict`.
  - `test_gvisor_missing_runsc_refused`: `HARNESS_SANDBOX_RUNSC` unset and PATH without runsc → rc 2, stderr names `HARNESS_SANDBOX_RUNSC`.
  - `test_gvisor_ip_firewall_refused`: `--runtime=gvisor --firewall` → rc 2, stderr contains `ipset`.
  - `test_gvisor_proxy_flags`: `--runtime=gvisor` with `HARNESS_SANDBOX_MEMORY=none` → global flags contain `--runtime <tmp>/runsc`, `--runtime-flag ignore-cgroups`, `--runtime-flag net-raw`; argv contains `--env SANDBOX_RUNTIME=gvisor`; no `host-uds` (bash agent has no relay); no `--memory`.
  - `test_gvisor_no_firewall`: `--runtime=gvisor --no-firewall`, memory none → no `net-raw`, no `SANDBOX_FIREWALL`.
  - `test_log_line_names_runtime`: stderr summary line contains `runtime=gvisor` / `runtime=runc`.

- [ ] **Step 2: Run, expect FAIL**: `cd scripts/sandbox && python3 -m unittest test_runtime -v`.

- [ ] **Step 3: Implement** in the wrapper:
  - Parse `--runtime=?*` into `runtime_flag`; a second different value → `conflict --runtime=<a> --runtime=<b>`; `--runtime`/`--runtime=` → exit 2 needing a value; value not `runc|gvisor` → exit 2 listing both.
  - Runtime block: under `gvisor`, `[ "$fw_mode" = ip ]` → exit 2 (`--firewall needs ipset, which gVisor does not have; use the proxy (the default) or --no-firewall`); resolve `runsc_bin` (`readlink -f`; must be `-x`, else exit 2 naming `HARNESS_SANDBOX_RUNSC` and PATH); `PODMAN_GLOBAL=( --runtime "$runsc_bin" --runtime-flag ignore-cgroups )`, plus `--runtime-flag net-raw` when `fw_mode=proxy`; add `--env SANDBOX_RUNTIME=gvisor` to `FW` when `fw_mode != none`.
  - `--runtime-flag host-uds=open` appended to `PODMAN_GLOBAL` after the relay block, when `[ -n "$relay_dir" ]`.
  - Under gVisor leave `MEMLIMIT` empty (Task 3 adds the scope).
  - Log line: append ` runtime=$runtime`.
  - Header docs: a `--runtime=NAME` entry in the flag list at `:34-139`, matching the surrounding style.

- [ ] **Step 4: Run, expect PASS**; plus `bash -n scripts/sandbox/agent-in-podman.sh`.

- [ ] **Step 5: Commit**: `git add scripts/sandbox/agent-in-podman.sh scripts/sandbox/test_runtime.py && git commit -m "sandbox: --runtime=gvisor runs the container under runsc"`

### Task 3: Memory scope bound to the runner unit

**Files:**
- Modify: `scripts/sandbox/agent-in-podman.sh` — memory block (`:1202-1212`), log line, `SCOPE`
- Modify: `scripts/sandbox/test_runtime.py`

**Interfaces:**
- Consumes: `runtime`, `PODMAN_GLOBAL`, `SCOPE` from Task 2; `mem_limit`.
- Produces: under gVisor with `mem_limit != none`: `SCOPE=( systemd-run --user --scope --quiet --collect -p MemoryMax=<conv> -p MemorySwapMax=0 [ -p BindsTo=<unit> -p After=<unit> ] -- )` and `PODMAN_GLOBAL` gains `--cgroup-manager=cgroupfs`; log `mem=<mem>(scope) bind=<unit>|none`.

- [ ] **Step 1: Write the failing tests** (add to `test_runtime.py`):
  - `test_gvisor_probe_runs_first`: `--runtime=gvisor`, default memory → the first `systemd-run` line is exactly `--user --scope --quiet --collect true`.
  - `test_gvisor_scope_wraps_podman`: `--runtime=gvisor`, default memory → the `systemd-run` line containing `podman` has argv starting `--user --scope --quiet --collect`, contains `-p MemoryMax=3G` and `-p MemorySwapMax=0`, then `--`, then `podman --cgroup-manager=cgroupfs --runtime …`; the podman tail has no `--memory`.
  - `test_gvisor_scope_binding_follows_own_cgroup`: expected unit = last component of the TEST process's `/proc/self/cgroup` `0::` line if it ends in `.service`, else none; assert `-p BindsTo=<unit>` and `-p After=<unit>` present iff expected, and the log line says `bind=<unit>` or `bind=none`.
  - `test_gvisor_memory_units_converted`: `HARNESS_SANDBOX_MEMORY=512m` → `MemoryMax=512M`; `=1073741824` → `MemoryMax=1073741824`; `=2G` → `MemoryMax=2G`.
  - `test_gvisor_bad_memory_refused`: `3GB`, `3gi`, `-1` each → rc 2, stderr names the value.
  - `test_gvisor_probe_failure_refused`: `STUB_SYSTEMD_RC=1` → rc 2, stderr contains `HARNESS_SANDBOX_MEMORY=none`; no podman `run` logged.
  - `test_gvisor_memory_none_no_scope`: `HARNESS_SANDBOX_MEMORY=none` → no `systemd-run` logged, no `--cgroup-manager`.
  - `test_runc_never_scoped`: runc with default memory → no `systemd-run` logged (also covered by Task 2's default test; keep it explicit).

- [ ] **Step 2: Run, expect FAIL.**

- [ ] **Step 3: Implement:**
  - Size conversion function `systemd_size()` in the wrapper: accept `^[0-9]+[bkmgBKMG]?$`; strip `b/B`; upper-case `k/m/g`; anything else → exit 2 `HARNESS_SANDBOX_MEMORY=<v>: not a size (want e.g. 3g, 512m)`.
  - Probe `systemd-run --user --scope --quiet --collect true` (stderr kept); non-zero → the spec §3.5 refusal text.
  - Unit: `sed -n 's|^0::.*/\([^/]*\.service\)$|\1|p' /proc/self/cgroup`.
  - Comment at the block: why a scope (gVisor ignores `--memory`), why cgroupfs (keeps conmon in the scope), why BindsTo (a runner restart must end the task as it does under runc), and that exceeding the bound ends the whole session.

- [ ] **Step 4: Run, expect PASS**; `bash -n`.

- [ ] **Step 5: Commit**: `git commit -m "sandbox: bound gVisor memory with a scope tied to the runner unit"` (add the two files by path).

### Task 4: Reaper kills a wedged sentry

**Files:**
- Modify: `scripts/sandbox/agent-in-podman.sh` — reaper script (`:1243-1304`): new positional `${12}` = `$runtime`

**Interfaces:**
- Consumes: `runtime`.
- Produces: in the rm loop, after a failed attempt and only when runtime is `gvisor`: `pid=$(timeout 10 podman inspect --format '{{.State.Pid}}' "$(cat "$cidfile")")`; if `[ "$(cat /proc/$pid/comm)" = gvisor_sentry ]`, `timeout 10 podman unshare kill -9 "$pid"`; each step logged to the reaper log with `reaper: sentry kill pid=<pid> rc=<rc>`. The `podman rm` call itself is unchanged (spec D10).

- [ ] **Step 1: Implement** the fallback and pass `"$runtime"` as the 12th argument at `:1304`.
- [ ] **Step 2: Verify offline**: `bash -n scripts/sandbox/agent-in-podman.sh`; `make scripts-test` stays green (the stub tests do not reach the loop: no cidfile).
- [ ] **Step 3: Verify live** (the only way to reach it): start a gVisor sandbox through the wrapper with the Task 1 firewall, have the agent command `bash -c 'exec 3<>/dev/tcp/1.1.1.1/443'` after temporarily mounting a firewall copy whose final rule is a plain `-j REJECT` (the spec §2 wedge), kill the wrapper pid, and check within 90 s: `podman ps -a` lists no container from this run and `sandbox-reaper.log` has a `sentry kill` line followed by `removed`. Remove the temporary copy.
- [ ] **Step 4: Commit**: `git commit -m "sandbox: the reaper kills a wedged gVisor sentry"`

### Task 5: README

**Files:**
- Modify: `scripts/sandbox/README.md` — new section after "Toolchains" (`### Toolchains`, `:578`), one paragraph in "Security model" (`:303`)

- [ ] **Step 1: Write** the section per spec §3.8: install (release tarball, keep `gvisor-bin/` beside `runsc`), `HARNESS_SANDBOX_RUNSC`, usage `--agent-arg --runtime=gvisor`, what changes (spec §3.3), refused `--firewall`, memory semantics (whole session ends at the bound; sentry overhead counted — put the number measured in Task 6), runner restart ends the task, the wedge and manual recovery `podman unshare kill -9 <State.Pid>`. Security paragraph: what gVisor adds and what it loosens (`net-raw`, `host-uds=open`).
- [ ] **Step 2: Verify** no local identifiers in anything this branch adds (spec, plan, code, README, commit messages): `python3 scripts/check_local_identifiers.py origin/main..HEAD` → exit 0.
- [ ] **Step 3: Commit**: `git commit -m "sandbox: document the gVisor runtime"`

### Task 6: Live gates (spec §5)

No code; every result goes into the final report with the command that produced it.

- [ ] **Step 1: Wrapper + raw agent**: run the wrapper directly (`bash-in-podman.sh --runtime=gvisor`, `HARNESS_SANDBOX_RUNSC` set) with an agent command running the §2 probes: proxy allowlisted 200 / other 403, direct v4 refused, direct v6 not completing, `unshare -U` refused, worktree write owned by host uid. Expected: all as in spec §2.
- [ ] **Step 2: Memory**: same, agent allocates 4 GiB with default 3g → wrapper exits 137, no container left. Measure the sentry/gofer overhead: run idle, read the scope's `memory.current` (`systemctl --user show -p MemoryCurrent <scope>`) minus the agent's RSS; record for the README.
- [ ] **Step 3: Runner-unit stop**: run the wrapper inside `systemd-run --user --unit=<test-unit>`; `systemctl --user stop <test-unit>` → no container, no `gvisor_sentry` process within 10 s.
- [ ] **Step 4: Dummy harness** (`dummy-harness` skill, `scripts/dummy-harness.sh`), runner env with `HARNESS_SANDBOX_RUNSC`: `sandbox-claude` one-shot with `--agent-arg --runtime=gvisor` answers; `sandbox-claude` interactive with real keystrokes (exercises relay + `host-uds=open` + TTY under the scope), then `session kill` → reaper log shows `removed`; `sandbox-bash` interactive under gVisor; one default (runc) `sandbox-claude` one-shot unchanged. Tear the dummy harness down afterwards.
- [ ] **Step 5**: `make scripts-test` green. Report.
