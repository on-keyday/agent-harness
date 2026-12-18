---
description: Rebuild and restart the whole local agent-runner fleet via scripts/build_and_restart_all.py (self-last, detached). Just runs the script — no topology investigation.
allowed-tools: Bash
---

Rebuild + restart every alive local agent-runner slot. This is the canonical
fleet cutover/refresh action.

## When you need this — and when you DON'T

`/restart-all` rebuilds every binary (`make build`) and restarts the local
**agent-runner** fleet. It does **NOT** restart the harness **server** — the
server is a separate process (typically a different host) that you bring up /
restart yourself, so server-only changes are **out of scope** for this command.

Pick by what actually changed:

- **CLI only** (`harness-cli` subcommand, `cli/` package, TUI rendering) → just
  `make build` in the MAIN checkout (`$HARNESS_REPO_PATH`, where `which
  harness-cli` lives). The CLI is invoked fresh each time, so the rebuilt binary
  is used immediately — **no restart**.
- **Runner** behavior (`runner/` minus the two exceptions below, or what a live
  agent-runner executes) → `/restart-all`.
- **Server** behavior (`server/`, `cmd/harness-server/`, `agentboard/`,
  `pubsub/`, `appwire/`, and **`runner/protocol/`** — the wire schema is compiled
  into the server too, its path notwithstanding, so `/restart-all` alone leaves
  the server decoding the old format) → restart the server on its own host
  yourself; `/restart-all` will not do it. A wire change is also the one case
  where restart ORDER matters — run `scripts/wire-skew-check.sh` first.
- **Already live — restart NOTHING.** `runner/agentskills/` when the runner runs
  with `--agentskills-dir` (re-read on every task assign); `webui/` and
  `cmd/harness-webui-wasm/` when the server runs with `--webui-dir`; `docs/` and
  `scripts/` presets, which no live process loads. A bounce is not free — it can
  mark live interactive tasks Failed — so paying it for one of these is pure
  loss.

`make build` rebuilds all binaries + the webui wasm but **restarts nothing**.
Ask "what changed — CLI, runner, or server?" before reaching for `/restart-all`;
don't run it reflexively after every land. `scripts/land.py` answers it at the
end of a landing, from which daemon builds each changed package (`go list -deps`).

**Do NOT investigate topology, env vars, or self-termination risk first.** The
script already handles all of it: self-last ordering, detached self-restart that
survives the cascade (`scripts/restart.py`), stale-slot skipping, and self
detection via the parent-process chain. Re-deriving any of that before running is
exactly the wasted "let me check the situation" sequence this command exists to
skip.

**And do NOT reach for the lower-level primitives** when the ask is just
"restart" — `scripts/runner.sh down` + `up`, or `scripts/restart.sh <slot>`, act
on one slot and know nothing about self-last ordering, so driving the fleet with
them tears down the slot running this session before the others are back.
`build_and_restart_all.py` is the orchestrator; those are what it calls.

## Procedure

1. Run the canonical orchestrator from the **main checkout** (not the worktree —
   the worktree's `bin/.run/` is empty; live slots live under
   `$HARNESS_REPO_PATH/bin/.run/`):

   ```
   python "$HARNESS_REPO_PATH/scripts/build_and_restart_all.py"
   ```

   Pass through any `$ARGUMENTS` (e.g. `--skip-build`, `--dry-run`) verbatim.

   **On a host where `make build` cannot replace a running binary** (Windows:
   it fails on `bin/agent-runner.exe` while a runner runs from it), add
   `--stop-first`. It stops every slot, builds, and starts them all again from
   one detached process, so the sequence finishes even though this session
   dies when its runner stops — early, not last, in this mode. Every slot is
   down for the length of the build. Progress and the outcome
   (`stop-first end: build=… started=… start_failed=…`) are in
   `bin/.run/build-and-restart-all.log`, which is also the ground truth to
   confirm from; a failed build still brings every slot back, on the binaries
   already in `bin/`. The debounce below applies the same way.

   **On a host that main does not land on** (a Windows runner's own checkout:
   `scripts/land.py` fast-forwards only the landing host's), add `--pull`. It
   runs `git pull --ff-only` before the build, with or without `--stop-first`;
   a pull that fails stops the run before anything is built or stopped.

   A slot registered as a systemd user unit is restarted **through its unit**
   (`systemctl --user restart`), so a change to `scripts/agent_presets.py`
   reaches it; an unregistered slot (and every slot under `--stop-first` or on
   Windows) is relaunched from its running command line, which does not pick up
   a preset change. Expect this to eventually restart the runner serving this
   very session (`$HARNESS_RUNNER_ID`) **last** — for a registered unit through
   a `systemd-run` timer 60 s later, otherwise detached at once — so the build +
   restart of all other slots completes first, then this claude process is torn
   down with the old runner. The session does **not** come back on its own (`/restart-all`
   cycles **runners, not sessions**; the new runner registers IDLE) — a **human**
   resumes it later through a client. Being killed with no automatic comeback is
   normal here, not an error.

   **Why the launch may or may not be recorded — and why that is fine.** When
   the self-restart tears this process down, the running
   `build_and_restart_all.py` call is SIGHUP'd mid-flight. Whether its Bash
   tool-call/result record was flushed into the transcript before the kill is
   **timing-dependent and non-deterministic**: sometimes the record survives,
   sometimes the transcript has a **hole** exactly where the launch was. So an
   empty / truncated / "never executed"-looking result — or no record at all —
   proves **nothing** either way. Do **not** infer success from its presence,
   and do **not** infer failure from its absence. (Self is torn down **last**,
   after every other slot is already rebuilt and back, so the restart almost
   certainly happened regardless of what the transcript shows.)

   **Decide only from ground truth, never from the transcript.** A
   `--continue`-resumed session is the dangerous case: it reloads history that
   may contain that hole, sees no trace of its own triggering launch, and
   concludes "I never ran it" — then re-runs the script. Don't. The only
   reliable evidence is (a) the debounce-stamp age, (b) the `bin/` binary build
   mtimes, and (c) **fresh connection IDs** in `harness-cli ls` (step 2) —
   never whether the launch Bash appears in the transcript.

   **Nothing auto-resumes you — a human does, so any resumed turn is human.**
   The runner does **not** re-spawn the session on restart: `/restart-all`
   cycles runners, not sessions, and the new runner comes up idle. Your session
   returns only when a **human** resumes it through a client (TUI/WebUI/CLI) — a
   resume RPC, optionally `--agent-arg --continue` to also reload claude's prior
   conversation. `--continue` is a *silent history reload* that injects no
   user-side message, so a literal `continue` turn is the human operator typing
   it, never an auto-generated token. Either way a resumed / `continue` turn
   means "a human brought you back — resume here": confirm via step 2 and stop.
   Do **NOT** treat the record hole as failure, and do **NOT** re-run the script
   — least of all with `--force`.

   Belt-and-suspenders: the script is **debounced** — it stamps
   `bin/.run/last-restart-stamp` and no-ops (exit 0, "a restart completed Ns
   ago … skipping") if re-run within 300s. So if a resume re-fires it anyway,
   you get a safe skip, not a double restart. **A debounce skip is the safety
   mechanism working correctly — it is PROOF the prior (possibly unrecorded)
   run already happened, not an obstacle.** `--force` is a deliberate,
   explicitly-requested manual action for when you genuinely want another cycle
   inside the window. **Never reach for `--force` as a reflex to get past an
   unexpected skip** — doing so produces exactly the redundant double restart
   the debounce exists to prevent.

   **Timeline of a normal self-restart** — note where the record hole opens and
   how the decision routes around it:

   ```
   T+0s     /restart-all → you launch:  python …/build_and_restart_all.py
   T+1–8s   every OTHER slot rebuilds + reconnects
            → fresh connection IDs start appearing in `harness-cli ls`
   T+~9s    the SELF slot (this session's runner) is restarted LAST (registered
            unit: a systemd-run timer fires ~60 s later; otherwise detached now)
            → your claude child is killed with the old runner
            → SIGHUP severs the launch Bash mid-flight; its tool-call/result
              record MAY or MAY NOT have reached the transcript
   after    the new runner comes up IDLE (new CID). The session does NOT
            auto-resume — restart-all cycles runners, not sessions. You stay down.
   later    a HUMAN resumes the session via a client (optionally `--continue`,
            which silently reloads history — possibly WITH the hole). The
            resumed / `continue` turn is therefore the human; it proves nothing
            by itself, and "did I even run it?" is the trap — ignore it.
   T+Δ      you run step 2:  fresh IDs in `harness-cli ls` + recent `bin/`
            mtimes + a <300s debounce stamp  →  restart CONFIRMED, stop.
            (re-firing the script here returns a safe debounce skip — and that
             skip is itself proof the prior, possibly unrecorded, run happened)
   ```

   Whether the `T+~9s` launch record survives is the non-deterministic part;
   every line of the decision at `T+Δ` reads ground truth, never the transcript.

2. Quick confirm — the Bash output is NOT the evidence (per the note above);
   these two cheap checks are, and they are **separate commands**:
   - `harness-cli ls` → runners re-registered `Idle` with **fresh connection
     IDs** (a new ID per runner = it reconnected = it restarted). This is the
     primary proof the fleet came back. `harness-cli ls` does **not** show
     binary build times — don't expect them here.
   - `ls -la "$HARNESS_REPO_PATH/bin/"` → **recent rebuild timestamps** on the
     binaries (proves `make build` ran). Only needed if you want build proof in
     addition to the reconnect proof.

   Report in 2–3 lines: what was restarted + that the fleet is back. Don't turn
   this into a multi-step health audit — these two reads are the whole check.

Arguments (optional): $ARGUMENTS
