# Runner roots reload Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A runner rereads its `--roots-file` while it runs (roots, per-root modes, `max_tasks`) and the server places, admits and lists by the new values, with no task stopped.

**Architecture:** The runner keeps the current configuration in one holder that outlives connections; a polling watcher swaps it on a good reread and reports it (or the failure reason) to the server in a new `runner_config` message; the server replaces the registry entry's roots, modes, skills flag, `max_tasks` and error, runs the scheduler and publishes `runner_updated`.

**Tech Stack:** Go; `.bgn` schema regenerated with `make protoregen`; verbs with `go generate ./cli/verb`; WebUI JS + wasm bridge.

**Spec:** `docs/superpowers/specs/2026-12-04-runner-roots-reload-design.md` (R1–R11), building on `docs/superpowers/specs/2026-12-04-runner-roots-file-design.md`.

## Global Constraints

- Poll every 2 s; read a changed file only once its (mtime, size) was the same on two consecutive polls (R2).
- A reread is checked exactly as at startup; any failure (parse, missing file, unreadable) changes nothing (R3).
- `max_tasks` in the file: integer, 1 ≤ N ≤ 65535; it wins over `--max-tasks` at startup and on a reread; without it `--max-tasks` applies (R5).
- The failure reason is truncated to 256 bytes; the same reason is not sent twice in a row; a successful reread clears it (R4).
- `runner_config` is checked with `protocol.CheckControlMessage` before sending; oversized → logged, not sent.
- A removed root refuses new opens and resumes only; a task the runner holds keeps `git`, `exec`, transcript, file transfer and forwards (R11).
- Re-adopted tasks are bound whatever `max_tasks` says (R10).
- `runner_updated` is a new `StatusEventKind`; `runner_registered` is not reused (R9).
- Tests run with `make test` (never bare `go test`, it inherits live `HARNESS_*`); for one package `env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID -u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE -u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER go test ./<pkg>`.
- No local hostnames, IPs or private paths in committed files or messages.

## Review Focus

1. **An editor that saves by rename** (write a temp file, rename over the path): the path's stat changes and the new file is read once — test in Task 4.
2. **An editor that deletes, then writes**: a poll in between reports "no such file" (no change applied); the written file then applies and clears the reason — test in Task 4.
3. **A failure while disconnected**: the reason is sent after the next connection's hello — test in Task 4.
4. **`max_tasks` lowered, then a deliberate server restart** with more held tasks than the new value: every re-adopted task is bound — test in Task 5.
5. **A reread that only flips a root's `inject`**: new tasks there follow it; a task already recorded keeps its mode — test in Task 5.

---

### Task 1: Schema

**Files:**
- Modify: `runner/protocol/message.bgn` (`RunnerMessageType`, `RunnerMessage`, new `RunnerConfig`, `RunnerInfo`, `StatusEventKind`), regenerated `runner/protocol/message.go`
- Test: `runner/protocol/roots_reload_test.go`, `runner/protocol/control_budget_test.go`

**Interfaces:**
- Produces: `RunnerMessageType_RunnerConfig`; `protocol.RunnerConfig{MaxTasks uint16; …}` with `SkillsInjected()/SetSkillsInjected`, `ErrorPresent()`, `AllowedRoots`, `RootModes`, `Error`; `RunnerMessage.RunnerConfig()` / `SetRunnerConfig`; `RunnerInfo.RootsFileErrorPresent()/RootsFileError()`; `StatusEventKind_RunnerUpdated`.

- [ ] **Step 1: Failing tests.** `TestRunnerConfigRoundTrip` (two roots with modes, `max_tasks` 24, no error; then with a 256-byte error); `TestRunnerInfoRootsFileError` (absent → `RootsFileErrorPresent()` false; present round-trips); in `control_budget_test.go`, `TestRunnerConfigFitsDatagram`: 16 roots of 60 bytes, their modes and a 256-byte error encode within the same budget the hello test uses.
- [ ] **Step 2: Run** — FAIL (undefined).
- [ ] **Step 3:** Add, per spec §5.3: `runner_config` appended to `RunnerMessageType` and its `RunnerMessage` arm; `format RunnerConfig` exactly as §5.3; `RunnerInfo`: `roots_file_error_present :u1` from its `reserved :u6` (leaving `:u5`) and a trailing `if roots_file_error_present == 1: roots_file_error_len :u16, roots_file_error :[roots_file_error_len]u8`; `runner_updated` appended to `StatusEventKind`. `make protoregen`.
- [ ] **Step 4: Run** the tests — PASS; `go build ./...`.
- [ ] **Step 5: Commit** — "protocol: runner_config, RunnerInfo.roots_file_error, runner_updated".

### Task 2: The file's `max_tasks`

**Files:**
- Modify: `runner/roots.go` (parse/marshal), `cmd/agent-runner/rootsfile.go` (`resolveRoots`, `writeRootsFileAction`), `cmd/agent-runner/main.go` (flag help, `runCfg.MaxTasks`)
- Test: `runner/roots_test.go`, `cmd/agent-runner/rootsfile_test.go`

**Interfaces:**
- Produces: `type RootsConfig struct { Roots []Root; MaxTasks int }` (`MaxTasks` 0 = the file has none); `func ParseRootsConfig(data []byte) (RootsConfig, error)` (`ParseRootsFile` stays as its `.Roots` wrapper or its callers move — the builder's choice, one parser); `func MarshalRootsConfig(RootsConfig) ([]byte, error)`; `func EffectiveMaxTasks(c RootsConfig, flag int) int`.

- [ ] **Step 1: Failing tests.** `TestParseRootsConfigMaxTasks`: absent → 0; 24 → 24; 0, -1, 65536, `"8"` (string) → error naming `max_tasks`. `TestEffectiveMaxTasks`: file 24 + flag 4 → 24; file 0 + flag 4 → 4. `TestWriteRootsFileWritesMaxTasks`: `--max-tasks 6` given explicitly → the file has `"max_tasks": 6`; not given → no key.
- [ ] **Step 2: Run** — FAIL.
- [ ] **Step 3:** Implement; `--max-tasks` beside a file with `max_tasks` is NOT refused (R5). Help: `--roots-file` "reread while running"; `--max-tasks` "a roots file's max_tasks wins".
- [ ] **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** — "runner: max_tasks in the roots file, over --max-tasks".

### Task 3: The holder and the live gates (runner)

**Files:**
- Create: `runner/roots_state.go`
- Modify: `runner/connect.go` (`Config`, `rootsOf`, `driveAfterConn` Session literal, `buildRunnerHello`), `runner/session.go` (`roots()`), `runner/git_query.go:569`, `runner/exec_run.go:197`, `runner/transcript_query.go:85`, `cmd/agent-runner/main.go` (make the state once, put it in `runCfg`)
- Test: `runner/roots_state_test.go`, `runner/task_mode_test.go` (extend `TestNoRunnerWideModeReaders`' allow-list if a new reader is the state)

**Interfaces:**
- Produces: `type RootsState struct{ … }` with `func NewRootsState(RootsConfig, maxTasksFlag int) *RootsState`, `func (s *RootsState) Load() RootsConfig` (effective `MaxTasks` filled), `func (s *RootsState) Store(RootsConfig)`; `Config.RootsState *RootsState`; `func (s *Session) heldOrRoot(repo, taskID string) bool`.
- Consumes: Task 2's `RootsConfig`, `EffectiveMaxTasks`.

- [ ] **Step 1: Failing tests.** `TestHelloFollowsRootsState` (a Store between two `buildRunnerHello` calls changes roots, modes and `MaxTasks`); `TestSessionGatesFollowRootsState` (a root stored after the Session was built is allowed; one removed is refused by `repoAllowed`); `TestRemovedRootHeldTaskKeepsRequests` (R11: a task in `reg` on a removed root — git status request answers Ok, exec-run dir resolves, transcript is not refused as not-allowed; a task NOT in `reg` on that root is refused).
- [ ] **Step 2: Run** — FAIL.
- [ ] **Step 3:** The state is an `atomic.Pointer`; `Session.roots()` reads it when set (tests without it keep `Roots`/flags); `buildRunnerHello` reads roots and `MaxTasks` from it; the three gates become "`repoAllowed(repo)` or the request's task is in `s.reg`". `--roots` runners get a state too (no watcher), so one code path.
- [ ] **Step 4: Run** `go test ./runner/ ./cmd/agent-runner/` (env-scrubbed) — PASS.
- [ ] **Step 5: Commit** — "runner: one roots state for every connection; held tasks keep their requests".

### Task 4: The watcher

**Files:**
- Create: `runner/roots_watch.go`
- Modify: `runner/hold.go` (a way to send on the current connection: the registry's sender, `setSender` at `:148`), `runner/connect.go` (after the hello, send a pending failure), `cmd/agent-runner/main.go` (start the watcher when `--roots-file` is given)
- Test: `runner/roots_watch_test.go`

**Interfaces:**
- Produces: `type RootsWatcher struct{ Path string; State *RootsState; Interval time.Duration; Stat func(string) (os.FileInfo, error); Read func(string) ([]byte, error); Send func(protocol.RunnerConfig) error; Logger *slog.Logger }`; `func (w *RootsWatcher) Poll()` (one tick, for tests); `func (w *RootsWatcher) Run(ctx context.Context)`; `func (w *RootsWatcher) Pending() *protocol.RunnerConfig` (a failure not yet sent); `func RunnerConfigOf(c RootsConfig, errText string) protocol.RunnerConfig`.

- [ ] **Step 1: Failing tests** (fake Stat/Read, no clock): one change applied only on the second equal poll; a stat that changes every poll never applies; a bad file → `State` unchanged, `Send` called once with the reason, a second identical failure not re-sent, the next good file clears it (`ErrorPresent` false); Review Focus 1 (rename: new ModTime/size at the path → applied once); Review Focus 2 (missing → reason "no such file", then the file → applied, reason cleared); Review Focus 3 (`Send` returns an error for "no connection" → `Pending()` holds it; after a hello the pending one is sent once); an oversized config (CheckControlMessage) → not sent, logged.
- [ ] **Step 2: Run** — FAIL.
- [ ] **Step 3:** Implement per spec §5.2: log roots added/removed and a `max_tasks` change; warn via `worktreeRootProblem` for a new worktree root.
- [ ] **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** — "runner: reread the roots file while running".

### Task 5: The server

**Files:**
- Modify: `server/runner_handler.go` (route `self`, dispatch case), `server/registry.go` (`RunnerEntry.RootsFileError`, `UpdateConfig`, `BindTask` uncapped variant), `server/task_handler.go` (`toRunnerInfo` sets the error), `server/readopt.go` (bind uncapped), `server/server.go` (publish `runner_updated`)
- Test: `server/roots_reload_test.go`

**Interfaces:**
- Consumes: Task 1's `RunnerConfig`, `StatusEventKind_RunnerUpdated`.
- Produces: `func (r *Registry) UpdateConfig(id objproto.ConnectionID, roots []protocol.AllowedRoot, modes []protocol.TaskWorkMode, skills bool, maxTasks int, rootsErr string) (RunnerEntry, bool)`; `RunnerHandler.OnRunnerUpdated func(RunnerEntry)`.

- [ ] **Step 1: Failing tests.** `TestRunnerConfigReplacesEntry` (roots, modes, skills, `max_tasks`, error replaced; `ActiveTasks` unchanged; an error-less config clears the error); `TestRunnerConfigPlacement` (a repo added → `Candidates` finds the runner; removed → not); `TestLoweredMaxTasksAdmission` (two active, max lowered to 1 → next open refused `runner_busy`, both stay bound); `TestRunnerUpdatedPublished`; Review Focus 4 `TestReadoptBindsPastMaxTasks` (three held tasks, hello with `max_tasks` 1 → all three in `ActiveTasks`); Review Focus 5 `TestInjectFlipAffectsNewTasksOnly` (a recorded task keeps `Mode`, a new one takes the new root mode); `TestRunnerInfoCarriesRootsFileError`.
- [ ] **Step 2: Run** — FAIL.
- [ ] **Step 3:** Implement per spec §5.4 (`OnChange` then `runner_updated`).
- [ ] **Step 4: Run** server tests — PASS.
- [ ] **Step 5: Commit** — "server: runner_config replaces a runner's roots and max_tasks; readopt binds past capacity".

### Task 6: CLI and `watch`

**Files:**
- Modify: `cli/list.go` (runner rows `:258`, `:513`; `runnerJSON`), `cli/watch.go` (`runner_updated` line)
- Test: `cli/rootlabel_test.go` (or `cli/list_json_test.go`), `cli/watch_test.go`

- [ ] **Step 1: Failing tests:** text row has `roots_file_error="…"` only when present; `--json` `roots_file_error` omitted when absent; watch prints `runner_updated` for the kind.
- [ ] **Step 2–4:** implement; `go test ./cli/...` — PASS.
- [ ] **Step 5: Commit** — "cli: a runner's roots-file error in ls; runner_updated in watch".

### Task 7: TUI

**Files:**
- Modify: `tui/app.go` (`RunnerEventMsg`: refresh on `runner_updated` without consuming `workspaceRetryOnRunner`), `tui/detail.go` (`formatRunnerDetail`: `roots file:` line), `tui/runners.go` (row mark when the error is present)
- Test: `tui/roots_reload_test.go`

- [ ] **Step 1: Failing tests:** `runner_updated` returns a refresh command and leaves an armed workspace retry armed; the detail shows the reason; the row carries the mark; neither appears without an error.
- [ ] **Step 2–4:** implement; `go test ./tui/` — PASS.
- [ ] **Step 5: Commit** — "tui: refresh runners on runner_updated; show a roots-file error".

### Task 8: WebUI and the wasm bridge

**Files:**
- Modify: `cmd/harness-webui-wasm/main.go` (runner map: `rootsFileError`), `webui/static/task_models.js` (`runnerRowModel`), `webui/static/main.js` (render), JS tests
- Test: `webui/static/cmd_test.mjs`

- [ ] **Step 1: Failing test:** `runnerRowModel` exposes the error when present, nothing when absent.
- [ ] **Step 2–4:** implement; `make wasm-check && make js-test` — PASS.
- [ ] **Step 5: Commit** — "webui: show a runner's roots-file error".

### Task 9: Docs

**Files:**
- Modify: `docs/operations.md` ("Runner roots"), `.claude/commands/runner-up.md` ("Per-root settings"), `docs/superpowers/specs/2026-12-04-runner-roots-file-design.md` (§8: D9 revisited by the reload spec R5, and the path convention)
- Test: `make test` (doc-path lint for embedded skills is unaffected)

- [ ] **Step 1:** operations.md: the file is reread (2 s, complete saves only), `max_tasks` and its precedence, where a bad edit shows (ls / TUI / WebUI), the path convention `<home>/.config/harness/roots/<slot>.json` (every OS, `os.UserHomeDir`). runner-up.md: same path; "edit and save, no restart" replaces "restart the slot".
- [ ] **Step 2: Commit** — "docs: the roots file is reread; where it lives".

### Task 10: Live verification

- [ ] **Step 1:** `scripts/wire-skew-check.sh <deployed sha>` (land.py runs it) — the old server receiving `runner_config` keeps the connection (V6): additionally run an old server with a new runner on a roots file, edit the file, and confirm in the old server's log a decode error and no disconnect.
- [ ] **Step 2:** `scripts/dummy-harness.sh up --detach --name rr --agent fake --known-psk -- --roots-file <file>` (its `--max-tasks 4` is overridden by the file's `max_tasks`). Without restarting the runner: add a root and open a bash one-shot there; open a session on another root, remove that root, confirm the session runs and answers `git diff` / `exec`, and a new open there is refused; set `max_tasks` 1 and see the next open refused, back to 4; save broken JSON and see the reason on CLI `ls`, the TUI runner detail (harness-tui in a dummy session) and the WebUI runner row (Playwright), fix it and see it cleared.
- [ ] **Step 3:** Walk `surface-parity-checklist` for the runner field and the new event; record verdicts.
- [ ] **Step 4:** `scripts/dummy-harness.sh down --name rr`.
