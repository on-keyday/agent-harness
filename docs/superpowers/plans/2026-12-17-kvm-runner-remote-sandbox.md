# kvm-runner: remote host, LAN-isolated guest, sandbox kit — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `kvm-runner.py` gains `--on HOST` (with `--ssh-agent`), `up --block-lan`/`--lan-allow`, and a `sandbox` subcommand, so a remote machine's guest can be made, isolated and given the podman sandbox in repeatable commands.

**Architecture:** All in `scripts/kvm-runner/kvm-runner.py` as small pure functions (rule text, transfer plan, argv rewriting, ELF check, step scripts) tested offline, plus thin `cmd_*` functions that run them through the existing `guest_sh`/`admin_sh`/`run` helpers. `scripts/sandbox/build.sh` gains one env variable so the image builds without Go.

**Tech Stack:** Python 3 stdlib (`unittest`), bash, nftables, rootless podman.

**Spec:** `docs/superpowers/specs/2026-12-17-kvm-runner-remote-sandbox-design.md` (section numbers below refer to it).

## Global Constraints

- Python stdlib only; `kvm-runner.py` stays one file (it is what `--on` ships).
- The repo is public: no real user, host, network or project names in code, tests, README or commit messages; use `host-b`, `203.0.113.0/24`, `example`. `scripts/land.py` rejects local identifiers.
- Tests: `python3 scripts/kvm-runner/test_kvm_runner.py` and `python3 -m unittest discover -s scripts/sandbox -p 'test_*.py'`; `make test` includes both. Never bare `go test`.
- No step creates, copies or reads an agent login or API credential (spec §3). Generated scripts must not mention `.credentials.json`.
- The guest has no `sudo` for the agent user under `--no-agent-sudo`: privileged steps use `admin_sh`.
- Prose files (README, the spec) are read in full before they are edited.
- Commit messages end with `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`; stage by explicit path.
- This is one landing unit with the spec (committed as `c24e9033`): land with `scripts/land.py` after all tasks.

## Review Focus

- `--lan-allow` with a value that is not an address/CIDR (`1.2.3.4; flush ruleset`, empty items, newline) must be refused before any text reaches nft (Task 2).
- A guest whose only resolver is private, or IPv6-only, or loopback-only: DNS still resolves, and no unneeded accept appears (Task 2).
- An argument with spaces or quotes passed through `--on` arrives as one argument (Task 3).
- `sandbox` run twice: second run changes nothing and says so; run against a guest of another machine type or without `pacman`: refuses before touching it (Task 4).
- A guest with no sudo-capable account under `--block-lan`: non-zero exit, nothing reported as applied (Task 2).

---

### Task 1: `build.sh` accepts a prebuilt proxy

**Files:**
- Modify: `scripts/sandbox/build.sh`
- Create: `scripts/sandbox/test_build_proxy_bin.py`

**Interfaces:**
- Produces: env `HARNESS_SANDBOX_PROXY_BIN=<file>`: when set, `build.sh` copies it to `$DIR/sandbox-connect-proxy` instead of running `go build`; a missing file exits 2 with a message naming the variable.

- [ ] **Step 1: Write the failing test** `BuildProxyBinTest` in `test_build_proxy_bin.py`: copy `build.sh` and a stub `Containerfile` into `tmp/scripts/sandbox/`; put fake `go` (touches `go-called`, exits 1) and fake `podman` (records `"$@"` to `podman-args` and, at call time, copies `$PWD`-independent context file `sandbox-connect-proxy` from its last argument's directory to `ctx-proxy`) first on `PATH`. Tests: `test_prebuilt_proxy_is_copied_and_go_not_run` (rc 0; `go-called` absent; `ctx-proxy` bytes equal the prebuilt's; `podman-args` starts `build -t harness-agent-sandbox:latest`; afterwards `scripts/sandbox/sandbox-connect-proxy` is gone), `test_missing_prebuilt_exits_2_naming_the_variable`, `test_without_the_variable_go_is_still_used` (fake `go` writes the output file named after `-o`; asserts `go-called`).
- [ ] **Step 2: Run** `python3 -m unittest scripts/sandbox/test_build_proxy_bin.py` (from repo root: `python3 -m unittest discover -s scripts/sandbox -p test_build_proxy_bin.py`). Expected: first two FAIL.
- [ ] **Step 3: Implement** in `build.sh`: before the `go build`, `if [ -n "${HARNESS_SANDBOX_PROXY_BIN:-}" ]; then [ -f … ] || { echo "…HARNESS_SANDBOX_PROXY_BIN…" >&2; exit 2; }; cp -- "$HARNESS_SANDBOX_PROXY_BIN" "$DIR/sandbox-connect-proxy"; else <existing go build>; fi`. Keep the existing `trap` line after it so both paths clean up. `bash -n` stays green (the Makefile checks it).
- [ ] **Step 4: Run** the new test and `bash -n scripts/sandbox/build.sh`. Expected: PASS.
- [ ] **Step 5: Commit** `scripts/sandbox/build.sh scripts/sandbox/test_build_proxy_bin.py` — "sandbox build.sh: take a prebuilt proxy binary".

### Task 2: LAN isolation (`up --block-lan`, `--lan-allow`)

**Files:**
- Modify: `scripts/kvm-runner/kvm-runner.py`
- Modify: `scripts/kvm-runner/test_kvm_runner.py`

**Interfaces:**
- Produces (module level):
  - `PRIVATE_V4 = ["10.0.0.0/8","172.16.0.0/12","192.168.0.0/16","100.64.0.0/10","169.254.0.0/16"]`, `PRIVATE_V6 = ["fc00::/7","fe80::/10"]` <!-- local-identifier-ok: RFC 1918 -->
  - `parse_lan_allow(value: str) -> list[str]` — comma-separated; each item must satisfy `ipaddress.ip_network(item, strict=False)`; blank items dropped; anything else `die()`s.
  - `lan_block_ruleset(gateway: str, resolvers: list[str], allow: list[str]) -> str` — the §5 nft text. `resolvers` holds only addresses the caller found in the guest; the function emits a `udp dport 53`/`tcp dport 53` accept for each one that falls in a dropped range (v4 or v6) and nothing for the rest. Order: `oif lo accept`, `ct state established,related accept`, DHCP to `gateway`, resolver accepts, allow accepts, then the drops.
  - `apply_block_lan(args) -> None` — reads gateway and resolvers in the guest through `admin_sh(capture=True)`, builds the text, writes `/etc/nftables.conf` via `sudo tee`, runs `sudo nft -c -f` before `sudo systemctl enable --now nftables`; `die()`s (non-zero) when `sudo -n true` fails.
- Consumes: `admin_sh`, `cloud_init_user_data`, `cmd_up`.
- `up` gains `--block-lan` (store_true) and `--lan-allow` (default ""); `--lan-allow` without `--block-lan` is refused.

- [ ] **Step 1: Write failing tests** `LanBlockTest` in `test_kvm_runner.py`: `test_every_private_range_is_dropped` (each range text appears on a `drop` line), `test_established_and_dhcp_precede_the_drops` (index order), `test_dhcp_rule_names_the_given_gateway`, `test_a_private_resolver_gets_port_53_both_protocols_and_a_public_one_none`, `test_an_ipv6_private_resolver_is_accepted_in_the_v6_section`, `test_allow_entries_precede_the_drops`, `test_parse_lan_allow_refuses_injection` (inputs `"1.2.3.4; flush ruleset"`, `"a b"`, `"1.2.3.4\n"`), `test_blank_allow_items_are_dropped`, `test_cloud_init_installs_nftables_only_with_the_flag`, `test_lan_allow_needs_block_lan`, `test_apply_checks_syntax_before_enabling_and_dies_without_sudo` (patch `admin_sh` to record the script and to return rc 1 for the `sudo -n true` probe; assert `die` and that no `systemctl enable` ran; with rc 0 assert `nft -c -f` appears before `systemctl enable`). Negative control: delete the `PRIVATE_V4` drop line in a scratch copy and confirm `test_every_private_range_is_dropped` fails, then restore.
- [ ] **Step 2: Run** `python3 scripts/kvm-runner/test_kvm_runner.py`. Expected: the new tests ERROR/FAIL.
- [ ] **Step 3: Implement** the interface above in `kvm-runner.py`; add `nftables` to the package list in `cloud_init_user_data` when `args.block_lan`; call `apply_block_lan` in `cmd_up` after the first-boot ssh wait (new guest) and on the existing-guest path when the flag is given; the guest-side probe reads the gateway from `ip -4 route show default` and resolvers from `resolvectl dns` falling back to `/etc/resolv.conf` (loopback stubs skipped). Help text states opt-in and the root-in-guest limit (§5).
- [ ] **Step 4: Run** the test file. Expected: PASS.
- [ ] **Step 5: Commit** both files — "kvm-runner: up --block-lan isolates the guest from private networks".

### Task 3: `--on HOST` and `--ssh-agent`

**Files:**
- Modify: `scripts/kvm-runner/kvm-runner.py`
- Modify: `scripts/kvm-runner/test_kvm_runner.py`

**Interfaces:**
- Produces:
  - Global flags `--on HOST` and `--ssh-agent`; `ship_dir()` → `"~/vm/.ship"` (remote, literal tilde).
  - `ship_files(args, cmd: str) -> list[tuple[Path, str]]` — (local file, path relative to the ship dir): always `scripts/kvm-runner/kvm-runner.py`, `scripts/agent_presets.py`, `scripts/harness_dirs.sh`; for `provision`/`sandbox`, the files of `--bin-dir` (default `default_bin_dir()`) named in `host_binaries()` plus `sandbox-connect-proxy` for `sandbox`, and `--agent-bin`'s resolved payload; for `sandbox`, every file under `scripts/sandbox/` (symlinks preserved by the tar step, `__pycache__` excluded).
  - `plan_transfer(files: list[tuple[Path,str]], remote_sums: dict[str,str]) -> list[tuple[Path,str]]` — the files whose sha256 differs from `remote_sums[relative]` or is absent.
  - `strip_on(argv: list[str]) -> list[str]` — removes `--on X` and `--on=X`; `remote_cmdline(args, argv: list[str]) -> list[str]` — `["python3", "<ship>/scripts/kvm-runner/kvm-runner.py", *rewritten]` where a local `--bin-dir`, `--agent-bin` and (under `--ssh-agent`) `--ssh-key` are rewritten to their staged remote paths.
  - `cmd_on(args, argv) -> int` — checks (`--ssh-agent` needs a local key, loaded in `ssh-add -L`; generates the key locally if absent), takes `flock ~/vm/.ship/.lock`, sends the transfer plan as one `tar` stream over `ssh`, then runs `ssh [-A] [-t if the subcommand is ssh] HOST <shlex-joined remote_cmdline>` and returns its exit code.
  - `ssh_argv` and `scp_to` use `-i <key> -o IdentitiesOnly=yes` when `args.ssh_agent`; `ensure_ssh_key` under `--ssh-agent` on the remote side never generates (the staged `.pub` must exist).
- Consumes: `host_binaries`, `default_bin_dir`, `ssh_argv`, `ensure_ssh_key`, `main`.

- [ ] **Step 1: Write failing tests** `RemoteOnTest`: `test_strip_on_removes_both_spellings`, `test_an_argument_with_spaces_stays_one_argument` (`--roots "a b"` round-trips through `shlex.split(shlex.join(...))`), `test_the_remote_cmdline_runs_the_shipped_script_without_on`, `test_ship_files_for_up_is_the_three_scripts_only`, `test_ship_files_for_provision_includes_the_four_binaries`, `test_ship_files_for_sandbox_adds_the_kit_and_the_proxy_and_skips_pycache`, `test_plan_transfer_skips_a_matching_sum_and_sends_a_changed_or_new_file`, `test_ssh_agent_without_on_is_refused`, `test_ssh_agent_stages_only_the_pub_and_uses_A_and_identities_only` (assert no private-key path in `ship_files` and `-A` in the ssh argv), `test_every_guest_ssh_argv_carries_the_pub_and_identitiesonly_under_ssh_agent` (`ssh_argv` and `scp_to`'s argv, both users).
- [ ] **Step 2: Run** the test file. Expected: new tests FAIL/ERROR.
- [ ] **Step 3: Implement** the interface; in `main()`, after `parse_args`, `if args.on: return cmd_on(args, sys.argv[1:])` before dispatch (the remote run has no `--on`, so it dispatches normally). Remote sums come from one `ssh HOST 'cd ~/vm/.ship 2>/dev/null && sha256sum <paths>'`.
- [ ] **Step 4: Run** the test file. Expected: PASS.
- [ ] **Step 5: Commit** — "kvm-runner: --on HOST ships the script and runs it there; --ssh-agent keeps the key local".

### Task 4: `sandbox` subcommand

**Files:**
- Modify: `scripts/kvm-runner/kvm-runner.py`
- Modify: `scripts/kvm-runner/test_kvm_runner.py`

**Interfaces:**
- Produces:
  - `ELF_MACHINE = {0x3E: "x86_64", 0xB7: "aarch64"}`; `elf_machine(path: Path) -> str` — machine name from the ELF header, `die()` for a non-ELF.
  - `sandbox_install_script() -> str` — admin script: `command -v pacman` guard, `pacman -S --needed --noconfirm podman catatonit`, `/etc/subuid`/`/etc/subgid` check for the agent's user.
  - `sandbox_build_script() -> str` — agent-user script: `HARNESS_SANDBOX_PROXY_BIN=~/harness/bin/sandbox-connect-proxy ~/harness/scripts/sandbox/build.sh`, skipped (printed "image present") when `podman image exists harness-agent-sandbox:latest` and the proxy's sha256 equals the one recorded in the image label `proxy-sha256` (the script sets that label via `build.sh`'s extra args).
  - `sandbox_smoke_script() -> str` — creates a throwaway git directory, runs `~/harness/scripts/sandbox/bash-in-podman.sh --omit-harness-cli -c '<id; write file; curl a public name expecting refusal>'`, and exits non-zero unless the user line, the write and the refusal all hold.
  - `cmd_sandbox(args) -> int`; subparser `sandbox` (no extra flags beyond the global `--agent`, `--bin-dir`, `--agent-bin`).
- Consumes: `ship_files` (Task 3), `scp_to`, `admin_sh`, `guest_sh`, `BRIDGED_AGENTS`, `host_binaries`.

- [ ] **Step 1: Write failing tests** `SandboxTest`: `test_elf_machine_reads_x86_64_and_aarch64_headers` (synthetic 20-byte headers), `test_a_non_elf_is_refused`, `test_precheck_refuses_a_machine_mismatch_before_any_guest_change` (patched `guest_sh` returning `aarch64`, binaries x86_64; assert no `admin_sh` call), `test_precheck_refuses_a_guest_without_pacman`, `test_install_script_installs_podman_and_catatonit_idempotently` (contains `--needed`), `test_no_generated_script_mentions_a_credential_file` (all four scripts: no `.credentials`, `.claude/`, `token`), `test_build_script_uses_the_prebuilt_proxy_and_skips_a_current_image`, `test_smoke_script_fails_unless_all_three_checks_hold` (shell-parse with `bash -n`; assert the three conditions appear), `test_a_non_bridged_agent_skips_the_agent_binary_step_and_says_so`, `test_a_second_run_reports_every_step_skipped` (driving `cmd_sandbox` with patched helpers that report "already" for each step).
- [ ] **Step 2: Run** — expected: FAIL/ERROR.
- [ ] **Step 3: Implement** the interface; `cmd_sandbox`: precheck (guest `uname -m` vs `elf_machine` of every shipped binary; guest has `pacman`), `admin_sh(sandbox_install_script())`, ship the kit to `~/harness/` in the guest via `tar` over the guest ssh (symlinks kept), copy the agent payload to `GUEST_BIN` for a bridged `--agent`, build, smoke; each step prints `step: did …` or `step: skipped (…)`.
- [ ] **Step 4: Run** the test file. Expected: PASS.
- [ ] **Step 5: Commit** — "kvm-runner: sandbox subcommand installs and checks the podman kit in a guest".

### Task 5: README, live check, landing

**Files:**
- Modify: `scripts/kvm-runner/README.md` (read it in full first)
- Modify: spec §11 only if a decision changed during implementation.

- [ ] **Step 1:** Add a "Remote VM host", an "Isolating the guest (`--block-lan`)" and a "Sandbox in the guest" section: the commands of the spec, the limits stated plainly (root in the guest removes the rules; `--ssh-agent` window; one machine type and `pacman` only), and the live-check procedure of spec §9 as a numbered list a person can run.
- [ ] **Step 2: Live check** on a real VM host, once: `up --block-lan` (private address refused, public name answers, DNS works), `--ssh-agent` run (no private key under the host's `~/vm/.ship`), `sandbox` (smoke passes), `sandbox` again (all steps skipped). Record the commands and outcomes in the final report, not in the repo.
- [ ] **Step 3:** `make test` (output to a scratch log; exit 0 required), then commit README — "kvm-runner README: remote host, LAN isolation, sandbox".
- [ ] **Step 4:** Land with `scripts/land.py` (spec, plan and code together); then `make build` is done by the lander.
