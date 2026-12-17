# kvm-runner: a guest's runner the server dials into — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `up --forward-runner ADDR:PORT` and `runner up --listen PORT --server-pubkey-file FILE` so a guest's runner can be dialed by the server through a registered listening runner.

**Architecture:** Pure functions in `scripts/kvm-runner/kvm-runner.py` (address parsing, XML edit, runner link flags) tested offline in `test_kvm_runner.py`; thin edits to `cmd_up`, `cmd_runner_up`, `ship_files`/`remote_args`. No Go change.

**Tech Stack:** Python 3 stdlib (`unittest`), libvirt domain XML (passt `portForward`).

**Spec:** `docs/superpowers/specs/2026-12-17-kvm-runner-guest-runner-registration-design.md`

## Global Constraints

- Python stdlib only; the repo is public: no real names or addresses in code, tests or README (`192.0.2.x`, `host-b`); the RFC 1918 marker rule of the identifier check applies if a private range is written.
- `make test` includes `python3 scripts/kvm-runner/test_kvm_runner.py`; stage by explicit path; commit messages end with `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.
- `ADDR` is never unspecified; the server's public key is the only file copied into the guest by `--listen` (no credential).
- Read `README.md` in full before editing it.

## Review Focus

- `--forward-runner 0.0.0.0:7541`, `::`, a hostname, a port 0 or 70000: refused before anything is defined.
- `up --forward-runner` on an existing guest with a running task: refused, nothing redefined.
- `runner up --listen` together with `--server-cid` or `HARNESS_SERVER_CID` in the environment: the explicit flag wins and the other is not mixed in.
- A server key file that does not exist or is empty: refused before the slot starts.

---

### Task 1: the forward (`up --forward-runner`)

**Files:** Modify `scripts/kvm-runner/kvm-runner.py`, `scripts/kvm-runner/test_kvm_runner.py`.

**Interfaces:**
- Produces: `parse_forward_runner(value: str) -> tuple[str, int]` (IPv4, not unspecified, port 1-65535, else `die`); `net_arg(args) -> str` (the `--network` value of `cmd_up`, with `portForward1.*` when `args.forward_runner` is set); `add_runner_forward(xml: str, addr: str, port: int) -> str` (adds `<portForward proto='tcp' address='ADDR'><range start='PORT' to='PORT'/></portForward>` after the interface's existing `portForward`, unchanged when already present).

- [ ] **Step 1: failing tests** `ForwardRunnerTest`: `test_parse_accepts_one_ipv4_and_a_port`, `test_parse_refuses_unspecified_hostname_ipv6_and_bad_ports` (inputs `0.0.0.0:7541`, `host:7541`, `::1:7541`, `192.0.2.5:0`, `192.0.2.5:70000`, `192.0.2.5`), `test_the_new_guest_network_argument_carries_the_forward` (`portForward1.proto=tcp`, `portForward1.address=192.0.2.5`, `range0.start=7541`, `range0.to=7541`; absent without the flag), `test_add_runner_forward_inserts_after_the_ssh_forward_and_is_idempotent` (use the interface XML shape `<interface type='user'>` … `<portForward proto='tcp' address='127.0.0.1'><range start='2233' to='22'/></portForward>` … `<backend type='passt'/>`), `test_add_runner_forward_leaves_other_interfaces_alone`.
- [ ] **Step 2:** run `python3 scripts/kvm-runner/test_kvm_runner.py ForwardRunnerTest`; expected FAIL (missing functions).
- [ ] **Step 3:** implement the three functions; wire `--forward-runner` into the `up` subparser; in `cmd_up` build the network argument with `net_arg`, validate before anything is created, and on an existing guest, if `add_runner_forward` changes the XML: `guard_live_agents`, `virsh define`, restart like the share path, then continue.
- [ ] **Step 4:** run the full test file; expected OK.
- [ ] **Step 5:** commit `kvm-runner.py` and the test file — "kvm-runner: up --forward-runner puts a guest port on one LAN address of its host".

### Task 2: the listening runner (`runner up --listen`)

**Files:** Modify `scripts/kvm-runner/kvm-runner.py`, `scripts/kvm-runner/test_kvm_runner.py`.

**Interfaces:**
- Produces: `runner_link_flags(args, cid: str, guest_key: str) -> list[str]` — `["--server-cid", cid]` or `["--listen", f"0.0.0.0:{port}", "--server-pubkey-file", guest_key]`; `GUEST_SERVER_KEY = f"{GUEST_HOME}/.config/harness/server-pubkey"`; `resolve_server_key_file(args) -> Path` (the flag, else `$HARNESS_SERVER_PUBKEY_FILE`; `die` if absent, missing or empty).
- Consumes: `ship_files`, `remote_args` (Task 3 of the earlier plan, already landed).

- [ ] **Step 1: failing tests** `RunnerListenTest`: `test_link_flags_dial_out_by_default`, `test_link_flags_listen_with_the_guest_key_path`, `test_listen_and_server_cid_together_are_refused`, `test_listen_without_a_key_file_is_refused`, `test_an_empty_or_missing_key_file_is_refused`, `test_the_env_key_file_is_the_default`, `test_under_on_the_key_file_is_shipped_and_the_flag_rewritten` (`ship_files(args, "runner")` holds `(file, "keys/server-pubkey")`; `remote_args` rewrites `--server-pubkey-file`), `test_the_registration_text_names_both_commands_and_the_forwarded_address`.
- [ ] **Step 2:** run the new class; expected FAIL.
- [ ] **Step 3:** implement; add `--listen` and `--server-pubkey-file` to `runner up`; in `cmd_runner_up` copy the key file to `GUEST_SERVER_KEY` (`scp_to`, mode 0644: it is public) and use `runner_link_flags` in place of the fixed `--server-cid`; print the enrolment command and the `dial-runner --via` command with `<id of a registered listening runner>` and `ws:<ADDR>:<PORT>-*` as placeholders it cannot know.
- [ ] **Step 4:** full test file; expected OK.
- [ ] **Step 5:** commit — "kvm-runner: runner up --listen starts a slot the server dials".

### Task 3: README, live check, landing

**Files:** Modify `scripts/kvm-runner/README.md` (read it in full first).

- [ ] **Step 1:** a section "A guest the server dials into": the two options, the registration commands the operator runs, the limits (the forward binds one LAN address; `--via` and redial are as measured in the live check).
- [ ] **Step 2: live check** on the trial guest: `up --forward-runner`, `runner up --listen`, the forward answers from the listening runner's machine, the operator runs the two commands, `harness-cli ls` shows the runner; then stop the runner and the guest and see whether the server redials. Record what happened in the final report.
- [ ] **Step 3:** `make test` (exit 0 required), commit the README, `scripts/land.py`.
