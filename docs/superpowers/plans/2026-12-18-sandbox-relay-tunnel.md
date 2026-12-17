# Keeping the agent's login on the operator's machine (relay tunnel) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** a sandboxed claude in a KVM guest answers through a relay on the operator's machine, over an `ssh -R` tunnel, so the guest and its host never hold the login.

**Architecture:** the existing credential relay (`sandbox-connect-proxy relay`) becomes a long-running service on the operator's machine; a per-guest tunnel unit makes a unix socket appear in the guest; the sandbox wrapper uses a relay it did not start through a per-container re-dialing link and refuses to start a container when that relay does not answer. The carrier (ssh) is the only ssh-specific layer and stays replaceable (spec §4 "The seam").

**Tech Stack:** Go (`cmd/sandbox-connect-proxy`), bash (`scripts/sandbox/agent-in-podman.sh`), Python (`scripts/kvm-runner/kvm-runner.py`, stdlib), systemd user units, OpenSSH.

**Spec:** `docs/superpowers/specs/2026-12-17-sandbox-relay-tunnel-design.md` (approved by the operator 2026-12-18, including decision 11). It builds on `2026-12-17-kvm-runner-remote-sandbox-design.md` and `2026-10-29-sandbox-credential-injection-design.md`.

## Global Constraints

- **The login, its refresh token or any copy never appears on the guest, on its host, in a log, in a unit file, or in an argv** (spec anti-goal 1). Every generated text a task produces is checked for it by a test.
- **The key's `authorized_keys` lines are exactly `restrict,port-forwarding,command="false"`** (guest) and the same plus `permitopen="127.0.0.1:<guest ssh port>"` (HOST). `restrict` alone does not stop a command (spec decision 16).
- **The wrapper never falls back to mounting the login** when `HARNESS_SANDBOX_RELAY_SOCKET` is set; it exits 2 and its message does not suggest `--mount-auth`.
- **`HARNESS_SANDBOX_RELAY_SOCKET` names a path and must not ride into the container's environment** (surface-parity S5): it is added to the exclusion arm of the wrapper's `HARNESS_*` forwarding loop.
- The repository is public: no real host names, addresses, user names or key material in committed files; examples use `host-b`, `192.0.2.x`, `guest-1`. `scripts/land.py` enforces it.
- Verify with `make test`, not bare `go test` (it hides the env a task inherits). A targeted Go run uses `env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID -u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE -u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER go test -count=1 ...`.
- Surface parity: this is a script/wrapper change with no operator-visible task or runner field, so checklist items 1-39 are `n/a` with that reason; the agent-launch list S1-S6 is walked in Task 3 and Task 6.
- Nothing is installed on the operator's host or HOST during implementation: unit tests run on fakes and throwaway dirs; Task 6's live check is the only step that touches a real guest, and the operator approved the `authorized_keys` change on HOST (decision 11).

## Review Focus

- A container started **before** a tunnel restart answers again after it (a bare bind mount of `G` fails this; the link must re-dial `G` per connection).
- The wrapper **refuses** (exit 2, no container) when the relay does not answer `/__relay/health`, and with the setting absent behaves exactly as before.
- `relay up` twice leaves one line per file; `relay down` removes exactly what `up` added and the guest returns to refusing; neither touches a line it did not add.
- A command run with the tunnel key is refused, and the tunnel (`-N -R`, `-J`) still works with the forced command (spec: **not yet measured**).
- A socket left by a killed ssh does not block the next tunnel (`StreamLocalBindUnlink`), and the home relay socket is not reachable by another local user.

---

### Task 1: the relay as a service (optional parent, health, clean stop)

**Files:** Modify `cmd/sandbox-connect-proxy/relay_unix.go`; Test `cmd/sandbox-connect-proxy/relay_unix_test.go`.

**Interfaces:**
- Produces: `sandbox-connect-proxy relay` accepts a missing or `0` `--parent-pid` and then serves until it receives SIGTERM or SIGINT (it removes its socket and exits 0); with a pid the behaviour is unchanged (HUP/INT/QUIT ignored). `GET /__relay/health` answers `200` with body `ok`, handled before the injector, and calls neither the credential source nor the upstream.
- New constant `relayHealthPath = "/__relay/health"` (one place; Task 2's `relay-health` and the tests use it).

- [ ] **Step 1: tests first** in `relay_unix_test.go`: (a) `TestRelayHealthAnswersWithoutTouchingCredentialsOrUpstream` - a relay handler built as `runRelay` builds it, over a fake `credSource` whose `key()` fails the test if called and an upstream that fails if contacted, answers `200`; (b) `TestRelayWithoutParentPidKeepsServing` - run `runRelay` in a goroutine with args lacking `--parent-pid`, start no parent, confirm the socket answers health after 1 s, then SIGTERM (via a function the test can call; `runRelay` takes its shutdown channel as a parameter with a default wired to the signals in `main`) and confirm the socket file is removed; (c) `TestRelayWithParentPidStillExitsWithTheParent` (the existing behaviour, if no test pins it yet). Run: FAIL.
- [ ] **Step 2: implement** in `relay_unix.go`: drop `*ppid == 0` from the required-flags refusal (and from its message); wrap `newInjector(...)` in a mux that answers `relayHealthPath`; start the parent watcher only when `*ppid != 0`; when `*ppid == 0` do not `signal.Ignore` HUP/INT/QUIT and instead stop on SIGTERM/SIGINT.
- [ ] **Step 3:** targeted run of the package: PASS; commit.

### Task 2: `relay-link` and `relay-health` subcommands

**Files:** Create `cmd/sandbox-connect-proxy/relay_link_unix.go`, `cmd/sandbox-connect-proxy/relay_link_other.go` (the `//go:build !unix` stub, as `relay_other.go` does), `cmd/sandbox-connect-proxy/relay_link_unix_test.go`; Modify `cmd/sandbox-connect-proxy/main.go` (dispatch `relay-link` and `relay-health` beside `relay`, line 150).

**Interfaces:**
- `func parseLinkTarget(s string) (network, addr string, err error)`: `unix:<absolute path>` -> `("unix", path, nil)`; any other spelling, including `tcp:...`, is an error saying the target is not supported yet (spec decision 15: the spelling leaves room for `tcp:`).
- `func runRelayLink(args []string) int`: `relay-link --socket PATH --to unix:PATH --parent-pid PID`. Serves a unix socket (mode `0666` inside the directory the wrapper made `0700`, as `relay` does); for **every** accepted connection it dials the target afresh and copies bytes both ways, closing both on either side's end; a failed dial closes the client at once (a refused connection, not a hang); exits 0 once `--parent-pid` is gone.
- `func runRelayHealth(args []string) int`: `relay-health --socket PATH [--timeout 5s]`: one `GET relayHealthPath` over the unix socket; exit 0 on `200`, 1 with the reason on stderr otherwise.

- [ ] **Step 1: tests first**: `TestParseLinkTarget` (accepts `unix:/x`, refuses `tcp:h:1`, relative path, empty); `TestLinkFollowsATargetReplacedBetweenConnections` (target socket A answers "a", is replaced by socket B at the same path answering "b": two sequential connections through one link read "a" then "b"); `TestLinkRefusesQuicklyWhenTheTargetIsMissing` (a connection through a link whose target does not exist is closed within 2 s, not held); `TestLinkExitsWithItsParent` (a child pid that ends); `TestRelayHealthExitCodes` (200 -> 0; 503 -> 1; no listener -> 1). Negative control: make the link dial once at start; `TestLinkFollowsATargetReplacedBetweenConnections` must fail. Run: FAIL.
- [ ] **Step 2: implement** the three functions in the new files; `main.go` dispatches the two subcommands exactly as it does `relay`; the `!unix` stub returns 2 with the same message `relay_other.go` uses.
- [ ] **Step 3:** targeted run and `GOOS=windows go build ./cmd/sandbox-connect-proxy`: PASS; commit.

### Task 3: the wrapper uses an external relay (and refuses without one)

**Files:** Modify `scripts/sandbox/agent-in-podman.sh` (settings list at line 46, the exclusion arm of the `HARNESS_*` forwarding loop, the `A_INJECT_VIA = relay` branch at line 1539); Test `scripts/sandbox/test_history_window.py` (or a new `scripts/sandbox/test_external_relay.py` if that file's fixture does not fit; read it first and reuse its fake-podman fixture).

**Interfaces:**
- Consumes: Task 2's `relay-link`, `relay-health`.
- Produces: setting `HARNESS_SANDBOX_RELAY_SOCKET=<path>` (added to `sandbox_settings`; also excluded from the container env). With it set and `A_INJECT_VIA=relay`: the wrapper does not start `relay`, does not read `$HOME_DIR/$A_INJECT_CREDS`; reads the two non-secret variables from `$harness_config_dir/relay-claude.env` (`KEY=VALUE` lines, the same shape `inject_auth.py` prints) into `relay_env`; makes `relay_dir` as today; starts `"$relay_bin" relay-link --socket "$relay_dir/sock" --to "unix:$HARNESS_SANDBOX_RELAY_SOCKET" --parent-pid "$$"`; waits for its socket; runs `"$relay_bin" relay-health --socket "$relay_dir/sock"`; on any failure calls `inj_refuse` with a message saying the relay tunnel is down and the guest holds no login (no `--mount-auth` hint in this mode). Everything after (the bind mount of `$relay_dir/sock`, `SANDBOX_INJECT_UPSTREAM`) is the existing code.

- [ ] **Step 1: tests first**: with the setting, the wrapper (a) starts no `relay` and never opens the credentials file (assert via the fake binary's recorded argv and a credentials path that fails the test if read), (b) mounts the link's socket and passes the two env variables from the `.env` file, (c) **exits 2 with no container** when the target socket is missing, and when it exists but does not answer health, (d) does not forward `HARNESS_SANDBOX_RELAY_SOCKET` into the container env, (e) the refusal text lacks `--mount-auth`; (f) with the setting absent the existing tests pass unchanged. Negative control: remove the health check; (c) must fail. Run: FAIL.
- [ ] **Step 2: implement** the branch described above; keep the diff to the relay branch, the settings array and the exclusion arm.
- [ ] **Step 3:** walk the agent-launch list S1-S6 (S2/S3 n/a: no new agent; S4: no firewall field; S5 done above; S6: README claim only for what Task 6 measures, no `probe.sh` line until measured) and write the verdicts in the task's ledger line; run the sandbox test suite; commit.

### Task 4: kvm-runner: the pure builders and the guest-side half

**Files:** Modify `scripts/kvm-runner/kvm-runner.py`; Test `scripts/kvm-runner/test_kvm_runner.py`.

**Interfaces (all pure functions, no I/O, no ssh):**
- `relay_authorized_line(pub: str, *, tag: str, guest_port: int | None = None) -> str` - `restrict,port-forwarding,command="false"` (plus `,permitopen="127.0.0.1:<guest_port>"` when given) then the key then `kvm-runner-relay:<tag>` as the comment. `pub` must be one `ssh-ed25519 <base64>` line, else `SystemExit` via `die`.
- `relay_sshd_dropin() -> str` - `StreamLocalBindUnlink yes\n`.
- `tunnel_ssh_argv(*, host: str, port: int, relay_key: str, known_hosts: str, alias: str, guest_user: str, guest_sock: str, home_sock: str) -> list[str]` - `ssh -N -T -J <host> -p <port> -i <key> -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -o IdentitiesOnly=yes -o UserKnownHostsFile=<known_hosts> -o HostKeyAlias=<alias> -R <guest_sock>:<home_sock> <guest_user>@127.0.0.1`; no `-A`, no agent.
- `relay_unit_text(*, relay_bin, claude_bin, sock, creds, lock) -> str` and `tunnel_unit_text(*, name, argv) -> str` - systemd user units; `Restart=always`; the relay's `ExecStart` is the argv of spec §4 (no `--parent-pid`); `ExecStartPre` makes the `0700` directory of `sock`.
- `relay_guest_script(action: str, *, pub: str = "", env_text: str = "", sock: str = "") -> str` - the bash script the **internal** subcommand `relay-guest install|remove` runs in the guest as the admin account: install appends the authorized line (once), writes the sshd drop-in and reloads sshd, writes `~/.config/harness/relay-claude.env` (mode 0600) and sets `HARNESS_SANDBOX_RELAY_SOCKET` in `~/.config/harness/sandbox.conf`; remove undoes exactly those. Idempotent both ways.

- [ ] **Step 1: tests first** in `test_kvm_runner.py`: the authorized lines are **exactly** the strings of the Global Constraints; a non-ed25519 or multi-line `pub` is refused; `tunnel_ssh_argv` contains `-N -T -J -R`, the key, the options and no `-A`; both unit texts contain no token and no credentials path other than the relay's `--credentials` (and that unit is the operator's machine's); `relay_guest_script("install")` run in `sh` against a throwaway `HOME` twice leaves one authorized line, one setting line, and `remove` leaves the files as they were before; a script is generated with no secret material for any input. Run: FAIL.
- [ ] **Step 2: implement** the five functions and the `relay-guest` argparse branch (internal: not in `--help`'s main list, handled in `main()` before the `args.on` dispatch the way the spec's §5 needs).
- [ ] **Step 3:** `python3 scripts/kvm-runner/test_kvm_runner.py`: PASS; commit.

### Task 5: `kvm-runner relay up|down|status`

**Files:** Modify `scripts/kvm-runner/kvm-runner.py` (subcommand, `main()` dispatch, `ship_files` for `relay-guest`); Test `scripts/kvm-runner/test_kvm_runner.py`.

**Interfaces:**
- Consumes: Task 4's builders; `guest_sh`/`admin_sh`/`cmd_on` for the guest half, run on HOST by the ordinary `--on` mechanism; a local `ssh` to HOST for HOST's `authorized_keys`.
- Produces: `kvm-runner.py [--on HOST] --name N --port P --ssh-key K relay up|down|status [--relay-key PATH]`. `relay` runs on the operator's machine and is **not** re-run on HOST as a whole (`main()` checks `args.cmd == "relay"` before the `args.on` branch). `up`: make the relay key if absent (default under `~/.config/harness/kvm-runner/`, mode 0600); add `relay_authorized_line(..., guest_port=P)` to HOST's `authorized_keys` once (marker comment `kvm-runner-relay:<name>`); run the guest half (`relay-guest install`) on HOST; write both units under `~/.config/systemd/user/` and `systemctl --user enable --now` them; check that `G` answers in the guest through HOST. `down`: stop and disable the tunnel unit (the relay unit when no `kvm-runner-tunnel-*` is left), remove HOST's line, run `relay-guest remove`. `status`: both units' state, whether `H` answers locally, whether `G` answers in the guest, and when the relay last refreshed the login (read the relay unit's journal line `relay: ran ... auth status`).
- A `--dry-run` that prints every command and file it would write and changes nothing (used by the tests and by the operator's first look).

- [ ] **Step 1: tests first** with the file's existing fakes for `run`/`guest_sh`/`remote_shell`: `up --dry-run` lists the HOST `authorized_keys` edit, the two unit files and the guest half in order; `up` twice makes no second edit (the fake HOST file holds one line); `down` after `up` restores the fake HOST file byte for byte; `relay` with `--on` does not re-run the whole command on HOST; `--ssh-agent` serves only the guest-side steps; nothing printed or written contains key material beyond the public key. Run: FAIL.
- [ ] **Step 2: implement**; keep each step a small function so Task 6's live run can invoke them one at a time.
- [ ] **Step 3:** suite: PASS; commit.

### Task 6: documents, the live check, landing

**Files:** Modify `scripts/kvm-runner/README.md` (a section "Keeping the login on your machine: `relay`"), `docs/sandbox-features.md` ("Credential injection": the external-relay mode and its refusal), the spec's status line if anything measured changes it.

- [ ] **Step 1:** write the documents; every claim in them is one a test or the live check measured (no `probe.sh` line for a claim not measured).
- [ ] **Step 2: live, once, on a real guest** (with the operator present: it changes HOST's `authorized_keys` as decision 11 allows): `relay up`; a sandboxed claude one-shot answers through it; `systemctl --user stop` the tunnel and the same one-shot is refused with the message; start it and it answers again; `kill -9` the ssh (a stale socket) and the next tunnel still comes up; **a container started before a tunnel restart answers again after it**; run a command with the tunnel key and confirm it is refused, and that `-N -R` and `-J` work with the forced command; measure whether `permitlisten` pins a unix socket and use it only if it does; open an interactive claude once and note its first screen; `relay down` leaves the guest refusing and HOST's `authorized_keys` as it was (diff the file before and after). Record each result in the ledger.
- [ ] **Step 3:** `make test` (exit 0); commit; final review by a fresh reviewer; `scripts/land.py`. The spec and this plan land **with** the code. Report which daemons need a restart (none: the relay and tunnels are new units; a runner is not touched).
