# Isolated agent state and run archives — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `--isolated-state` gives any sandboxed agent empty per-run state (plus a seed) instead of the host's state directories; `HARNESS_SANDBOX_RUN_ARCHIVE` keeps each run (its state, its logs, and a byte record of its host-http traffic taken outside the sandbox).

**Architecture:** The wrapper (`scripts/sandbox/agent-in-podman.sh`) builds a per-run root like `--history-window` does and mounts its subdirectories where the table's `A_CONFIG_MOUNTS` would have been mounted. The detached reaper fills the archive once the container is gone. `sandbox-connect-proxy host-pipe` gets `--capture DIR` and tees each connection's two directions to files.

**Tech Stack:** bash (wrapper, reaper), Go (`cmd/sandbox-connect-proxy`), Python unittest (`scripts/sandbox/test_*.py`, stub podman).

**Spec:** `docs/superpowers/specs/2026-12-04-sandbox-isolated-state-design.md`

## Global Constraints

- Refusals: exit 2, message prefixed `[agent-in-podman] `, nothing created (no `harness-sandbox-root.*`, no run directory).
- One rule for every agent (spec §3.1): in = the seed only, out = nothing. Per-agent differences live in the agent table only, as data: the one new field is `A_RESUME_ARGS` (array). No `case "$AGENT"` outside the table.
- Seed: `HARNESS_SANDBOX_ISOLATED_SEED=DIR`, laid out like a home; only `DIR/<entry>` for the agent's `A_CONFIG_MOUNTS` entries is copied, with `cp -RL`.
- Injection under `--isolated-state` only with an explicit `--inject-auth` (spec D10).
- Run directory: `$HARNESS_SANDBOX_RUN_ARCHIVE/<HARNESS_TASK_ID or pid$$>-<date -u +%Y%m%dT%H%M%SZ>`, mode 0700, never mounted. Capture files: `<port>-<n>.up` / `<port>-<n>.down`, mode 0600.
- Summary line: `auth=isolated`, `history=isolated`, and ` archive=<run dir>|none` whenever `--isolated-state` is on or an archive is set.
- The repo is public: no private paths, hosts or IPs in committed files. Prose (docs, spec, skill files) is edited by Read-whole-file then the Edit tool. Stage by explicit path. Verification is `make test` (plus `make build` once the Go task lands).
- Gates must not write the operator's real opencode state: nothing in them runs a host `opencode` against the real home.

## Review Focus

1. A run directory name that already exists (the same task started twice in one second, e.g. a quick resume refusal + retry): the second run must get its own directory, not share or fail. → Task 3, `test_run_dir_collision_gets_a_suffix`.
2. An archive path with a space in it: every use in the wrapper and the reaper's positional args must be quoted. → Task 3, the archive tests use a directory named `run archive`.
3. The reaper when the container was NOT removed (`removed=0`): `state.tar` is still written, the root is kept as today, `run.txt` says `kept`. → Task 3, `test_reaper_archives_when_container_kept` (`STUB_PODMAN_RM_FAIL`-style podman that never removes).
4. A seed directory holding a symlinked key file: the copy must carry the content (the container cannot follow a link to a host path it does not see). → Task 2, `test_seed_symlink_is_dereferenced`.
5. A capture file that already exists (a stale or planted file): never written through or truncated. → Task 1, `TestHostPipeCaptureRefusesExistingFile` (open with `O_EXCL`).

---

### Task 1: `host-pipe --capture DIR`

**Files:**
- Modify: `cmd/sandbox-connect-proxy/hostpipe_unix.go`
- Test: `cmd/sandbox-connect-proxy/hostpipe_unix_test.go`

**Interfaces:**
- Produces: `serveHostPipe(ln net.Listener, port, max int, capture string)` (`""` = no capture); flag `--capture DIR` on `host-pipe`; log lines `host-pipe: capturing to DIR` at start and `CAPTURE <port> <n> <RFC3339 UTC time>` per connection.

- [ ] **Step 1: Write the failing tests** (existing callers of `serveHostPipe`/`pipeFor` pass `""`; add a `pipeCapture(t, port, max, dir)` helper beside `pipeFor`)
  - `TestHostPipeCaptureRecordsBothDirections`: upstream reads to EOF then writes `"done"`; client writes `"request"`, `CloseWrite`, reads all → `"done"`; then `<port>-1.up` == `"request"` and `<port>-1.down` == `"done"`, both mode 0600.
  - `TestHostPipeCaptureNumbersConnections`: two sequential echo connections → files `-1.*` and `-2.*` exist, each holding its own bytes.
  - `TestHostPipeCaptureRefusesExistingFile`: pre-create `<port>-1.up` holding `"old"`; a connection is closed (`readsEOF`), the file still holds `"old"`.
  - `TestTeeConnWriteErrorFailsRead`: a `teeConn` over `net.Pipe` with a writer that always errors → `Read` returns an error and 0 bytes.
  - `TestRunHostPipeRefusesUnwritableCapture`: `runHostPipe` with `--capture` naming a regular file → non-zero return (run it in a goroutine with a 5 s timeout so a success cannot hang the test).
- [ ] **Step 2: Run, expect FAIL** — `go test ./cmd/sandbox-connect-proxy -run 'Capture|TeeConn' -count=1` → compile errors (`serveHostPipe` arity, `teeConn` undefined).
- [ ] **Step 3: Implement**
  - `type teeConn struct { net.Conn; w io.Writer }`: `Read` copies what it read to `w` before returning it; on a write error it returns `0, fmt.Errorf("capture: %w", err)` (so `tunnel` logs CLOSE and closes both sides: D7). `CloseWrite` forwards to the inner conn's `closeWriter` (half-close must survive the wrap). Deadlines pass through by embedding.
  - In `serveHostPipe`, after a successful dial and only when `capture != ""`: `n` from a per-port `atomic.Int64` starting at 1; open both files with `O_WRONLY|O_CREATE|O_EXCL`, 0600; on error `logf("FAIL  host-pipe %d capture: %v", ...)` and return (closes the connection); else log `CAPTURE`, wrap client (→ `.up`) and upstream (→ `.down`), close the files after `tunnel` returns.
  - `runHostPipe`: `--capture`; when set, `os.MkdirAll(dir, 0o700)` then `os.CreateTemp(dir, ".probe-")` + remove; any error → `FATAL host-pipe: --capture …`, return 1, before any socket is created.
- [ ] **Step 4: Run, expect PASS** — same command, then `go test ./cmd/sandbox-connect-proxy -count=1` (all of it).
- [ ] **Step 5: Commit** — `git add cmd/sandbox-connect-proxy/hostpipe_unix.go cmd/sandbox-connect-proxy/hostpipe_unix_test.go`; message `sandbox host-pipe: --capture records each connection's bytes`.

### Task 2: `--isolated-state` and the seed

**Files:**
- Modify: `scripts/sandbox/agent-in-podman.sh` (flag parse ~l.214; table header ~l.478 and every entry for `A_RESUME_ARGS`; checks after `AGENT_HOME=` ~l.932; inject default + auth chain ~l.950–990; the history/inject block ~l.1047–1195; reaper's `sync_spec`/codex args stay empty under isolation; summary ~l.1526)
- Create: `scripts/sandbox/test_isolated_state.py`

**Interfaces:**
- Produces (Task 3 relies on): `isolated_state` (0/1), `history_root` set to the per-run root when isolated, `history_mode=isolated`, `auth_mode=isolated` (or `inject`).

- [ ] **Step 1: Write the failing tests** — `test_isolated_state.py`, wrapper run like `test_history_window.WrapperTests` (stub podman capturing argv, `setsid` stub `exit 0`, its fake relay, fake host bins for every agent via the table's `HARNESS_SANDBOX_*_BIN`/`_PKG` overrides or the fake home's `.local/bin`, `--omit-harness-cli`; the fake home holds every agent's host state):
  - `test_every_agent_mounts_only_the_root` (subTest per agent in `claude codex agy opencode pi kiro bash`): exit 0; no `-v` source lies under the fake home; each `A_CONFIG_MOUNTS` entry's target (`<home>/<rel>`, or `/home/node/<rel>` under token auth — not exercised here) is mounted from `<one harness-sandbox-root.*>/<rel>`; claude's `.claude.json` in the root holds `{}`; `SANDBOX_HISTORY=isolated`; summary has `auth=isolated` (bash: `auth=none`), `history=isolated`, `archive=none`; no `SANDBOX_INJECT_*` env.
  - `test_inject_auth_composes` (claude, pi with `--inject-auth`): exit 0; summary `auth=inject`; claude: the relay socket mount and `SANDBOX_INJECT_UPSTREAM=unix:/run/harness-relay/sock`; pi: the generated `models.json` mounted `:ro`; in both no `-v` source under the fake home and the root holds no copy of the host's `settings.json` / `CLAUDE.md`.
  - `test_refusals` (subTests; each exit 2, the message names the cause, no `harness-sandbox-root.*` left): `--history-window`; `--mount-auth`; each agent's `A_RESUME_ARGS` (claude `--continue`, codex `resume`, opencode `-c`, pi `--continue`, kiro `--resume`, agy `--continue`); seed naming a missing directory; seed naming a regular file.
  - `test_resume_scan_stops_at_double_dash`: claude with args `-- --continue` (a prompt) → exit 0.
  - `test_seed_copies_only_this_agents_entries`: seed with `.config/opencode/opencode.json`, `.config/opencode/key` and `.codex/config.toml`; opencode run → the root holds the two opencode files and no `.codex`; no `-v` argument contains the seed path.
  - `test_seed_symlink_is_dereferenced` (Review Focus 4): the seed's `key` is a symlink to a file outside the seed; the root holds a regular file with its content.
  - `test_seed_without_flag_warns_and_mounts_host`: seed set, no flag → exit 0, stderr contains `HARNESS_SANDBOX_ISOLATED_SEED` and `ignored`, opencode's host dirs mounted as before.
- [ ] **Step 2: Run, expect FAIL** — `cd scripts/sandbox && python3 -m unittest test_isolated_state -v` → the flag reaches the agent's argv; assertions fail.
- [ ] **Step 3: Implement**
  - Parse `--isolated-state` → `isolated_state=1`. Table: header line and `declare -a A_RESUME_ARGS=()`; each entry's list = the long forms its preset's resume templates pass (`scripts/agent_presets.py`) plus the short forms its host `--help` shows (read-only run; record which ones in the entry's comment).
  - After `AGENT_HOME="$A_HOME"`: `conflict --isolated-state --history-window`, `conflict --isolated-state --mount-auth`; resume scan of `"$@"` up to `--`, matching an `A_RESUME_ARGS` entry exactly or as `entry=…` (`--isolated-state: $a resumes an earlier session, and an isolated run has none`); seed check (set without the flag → warning `… ignored without --isolated-state (the host's config is mounted)`; with it, not a directory → exit 2).
  - Inject default (~l.953): the `elif [ -n "$A_INJECT" ] && …` default also requires `isolated_state != 1`. Auth chain: `elif [ "$isolated_state" = 1 ]; then auth_mode=isolated` after the inject branch, before the history-window branch; bash keeps `none`.
  - History/inject block: enter it also when isolated. Under isolation: the root's dirs are `A_CONFIG_MOUNTS` entries made relative to `$HOME_DIR` minus `A_HISTORY_ROOT_FILES`, its files are `A_HISTORY_ROOT_FILES` (`{}`); skip the codex `sync` import, `hist_creds`, `hist_ro`, `hist_ro_dirs`, `A_SHARED_DIRS`, the store bind (`$hist_src`) and its host `mkdir`, and `A_INJECT_COPY` / `A_INJECT_RO` / `A_INJECT_SYNC`; mount each root entry at `$AGENT_HOME/<rel>`; then copy the seed: for each root entry `rel` with `DIR/rel` present, `cp -RL -- "DIR/rel" …` into the root (a dir's contents into the root's dir; a file onto the root's file). `history_mode=isolated`. `A_HISTORY_SEED` (claude's onboarding seeding) still applies.
  - Summary: ` archive=…` per Global Constraints (Task 3 fills the dir; here always `none`).
- [ ] **Step 4: Run, expect PASS** — the same unittest, then `make scripts-test`.
- [ ] **Step 5: Commit** — the two files; message `sandbox: --isolated-state gives every agent empty per-run state`.

### Task 3: Run archive and the reaper

**Files:**
- Modify: `scripts/sandbox/agent-in-podman.sh` (archive validation before the table, near the host-http validation ~l.470; run dir creation just before the host pipe ~l.1490; host-pipe `--capture`; `run.txt` before the reaper; reaper args and body ~l.1553–1654)
- Test: `scripts/sandbox/test_isolated_state.py`, `scripts/sandbox/test_host_http.py`

**Interfaces:**
- Consumes: Task 1's `--capture DIR` and `host-pipe: capturing to DIR` line; Task 2's `isolated_state`, `history_root`.
- Produces: `run_dir` (the run directory or ""); reaper positional args `${14}`=run_dir, `${15}`=isolated_state, `${16}`=proxy_log, `${17}`=host_pipe_log.

- [ ] **Step 1: Write the failing tests** (archive dir named `run archive` — Review Focus 2; reaper tests use the real `setsid` and poll up to 15 s for `run.txt`'s `end` line, printing `sandbox-reaper.log` on failure)
  - `test_archive_run_dir`: `HARNESS_TASK_ID=abc…`, archive set → exactly one dir `abc…-<\d{8}T\d{6}Z>`, mode 0700; summary ` archive=<that dir>`.
  - `test_refuses_unwritable_archive`: archive = a regular file, and a dir with mode 0500 → exit 2, nothing created.
  - `test_run_dir_collision_gets_a_suffix` (Review Focus 1): pre-create the name for the current second and the next (two names), run → a third, distinct dir is used.
  - `test_reaper_archives_isolated_run`: seed holding `.config/opencode/opencode.json`; stub podman `run` writes `opencode.db` into the root's `.local/share/opencode` (as `test_claude_reaper_carries_the_saved_model_back_to_the_host` does); after the reaper: `run.txt` has the summary line, `start `, `end `, `container removed`; `state.tar` lists `./.config/opencode/opencode.json` and `./.local/share/opencode/opencode.db`; `proxy.log` exists when the run's proxy log existed (create it from the stub); the root is gone.
  - `test_reaper_archives_when_container_kept` (Review Focus 3): stub podman creates the cidfile on `run` and fails every `rm` and `container exists` → `state.tar` written, `run.txt` says `container kept`, root still there. (The reaper's 60 s rm budget: set it from env `HARNESS_SANDBOX_REAPER_RM_SECONDS`, default 60, so the test can pass 2.)
  - `test_archive_without_isolated_has_no_state_tar`: archive set, no flag → `run.txt` present, no `state.tar`.
  - In `test_host_http.py`, `test_archive_captures_host_http`: spec `8090` + archive → after the reaper, the run dir holds `host-http/` and `host-pipe.log` containing `capturing to <run dir>/host-http`.
- [ ] **Step 2: Run, expect FAIL** — `cd scripts/sandbox && python3 -m unittest test_isolated_state test_host_http -v`.
- [ ] **Step 3: Implement**
  - Validation (before anything is created): if `HARNESS_SANDBOX_RUN_ARCHIVE` is non-empty, `mkdir -p` it; not a directory or not writable (`[ -w ]`) → `HARNESS_SANDBOX_RUN_ARCHIVE: …` exit 2.
  - Before the host pipe: `run_dir` = base name per Global Constraints; `(umask 077; mkdir -- "$run_dir")`, on failure try `-2`, `-3`, … up to `-9`, then exit 2. If the host pipe then fails to start, its existing cleanup also removes `run_dir`.
  - Host pipe: with `run_dir` set, `mkdir -m 700 "$run_dir/host-http"` and pass `--capture "$run_dir/host-http"`.
  - Keep the summary in a variable; when `run_dir` is set write `run.txt`: the summary line, `start <date -u +%FT%TZ>`.
  - Reaper, after `rm -f "$cidfile"`: when `run_dir` is set — append `end …` and `container removed|kept`; `[ "$isolated" = 1 ] && tar -C "$history_root" -cf "$run_dir/state.tar" .`; copy `proxy_log` and `host_pipe_log` (if they exist) to `proxy.log` / `host-pipe.log`; each failure appends a line to `sandbox-reaper.log` and does not stop the rest. Then the existing root removal.
- [ ] **Step 4: Run, expect PASS** — the same unittest, then `make scripts-test`.
- [ ] **Step 5: Commit** — the three files; message `sandbox: HARNESS_SANDBOX_RUN_ARCHIVE keeps each run`.

### Task 4: Docs and the agent-launch walk

**Files:**
- Modify: `docs/sandbox-features.md` (new section after "Host HTTP services"), `docs/sandbox-agents.md` (opencode's mounts paragraph), `docs/sandbox-security.md` (§1's plugin path under mount auth; isolated state as the fix; the archive's two kinds of record), `scripts/sandbox/agent-in-podman.sh` (header block beside HOST_HTTP's ~l.140), `scripts/sandbox/README.md` if it lists the flags, `.claude/skills/surface-parity-checklist/firing-log.md`

- [ ] **Step 1:** Walk `surface-parity-checklist` S1–S6 (this adds a credential mode for every agent and changes the inject default under it), one verdict per number, into `firing-log.md`.
- [ ] **Step 2:** Write the docs (Read each file whole, then Edit). Content per spec §3.5, including: the seed's home layout; injection only with `--inject-auth`; which agents' empty start is measured; no harness transcript for an isolated run (D8); unpack `state.tar` for reading only, never as an opencode home; `host-http/` holds the host service's key in clear; no pruning or size bound.
- [ ] **Step 3:** `make test` → PASS.
- [ ] **Step 4: Commit** — the files by path; message `sandbox docs: isolated state and run archives`.

### Task 5: Gates on the real host

Rebuild the binary (`make build` in this worktree) — the image needs no rebuild (no entrypoint change; verify with `git diff main -- scripts/sandbox/Containerfile scripts/sandbox/entrypoint.sh` being empty). The host-http stub is `scripts/sandbox/host_http_stub.py`. Each gate under both `--runtime=gvisor` and runc (gate 5). Before/after the gates, record `find ~/.config/opencode ~/.local/share/opencode ~/.cache/opencode ~/.local/state/opencode -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum`.

- [ ] **Gate 1:** one-shot `opencode run` with `--isolated-state`, a seed holding the stub provider config and its key as a file, `HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE=` and `HARNESS_SANDBOX_HOST_HTTP=<stub port>` → the stub's answer; the host digest unchanged.
- [ ] **Gate 2:** a run whose prompt makes the agent write `~/.config/opencode/plugins/marker.js` (a plugin that touches a file when loaded) → the host digest unchanged; the next isolated run's `state.tar` holds no `plugins/marker.js` and the marker file never appears. (No host `opencode` is run: Global Constraints.)
- [ ] **Gate 3:** with the archive on: `run.txt`, `state.tar` (its `opencode.db` holds the session: `sqlite3` on a copy), `proxy.log`, `host-pipe.log`, `host-http/<port>-1.up` containing the prompt and `.down` the stub's SSE.
- [ ] **Gate 4:** the interactive TUI starts with `--isolated-state` and shows the seeded model (session snapshot).
- [ ] **Gate 5:** claude one-shot, `--isolated-state --inject-auth`, no seed → an answer through the relay; digest of `~/.claude` + `~/.claude.json` unchanged (same command as above, those paths).
- [ ] **Step:** write the results, with their commands, into the spec as §5 Results (Read whole, Edit); commit spec by path.

Then: final whole-branch review (fresh reviewer), fix pass, `scripts/land.py`.
