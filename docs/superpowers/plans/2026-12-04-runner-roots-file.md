# Runner roots file, per-root and per-task worktree mode — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A runner reads its roots, each with a worktree mode and skill injection, from a JSON file; a task's mode is recorded when it is created (or switched on a resume by an opener holding a new bit) and every runner path follows the task's mode.

**Architecture:** A `runner.Root` list replaces the runner-wide `AllowedRoots` / `NoWorktree` / `ForceInjectHarnessSettings`. The hello declares per-root modes behind a presence bit; the server records a `WorkMode` on each task (first assignment, or the opener's choice) and sends it with the runner requests that can concern a task the runner no longer holds. The open request gains a tri-state layout option on every surface, gated by a new capability bit.

**Tech Stack:** Go (server, runner, CLI, TUI, wasm), `.bgn` schema regenerated with `make protoregen`, WebUI JavaScript, Python (`scripts/runner.py`).

**Spec:** `docs/superpowers/specs/2026-12-04-runner-roots-file-design.md` (D1–D12). Read it before any task; this plan argues from it and does not restate its reasons.

## Global Constraints

- Roots file JSON: top-level object with exactly one key `roots`; each entry has `path` (string, required), `worktree` (bool, default `true`), `inject` (bool, default the entry's `worktree`). Unknown keys, wrong types, a relative `path`, a duplicate `path` after cleaning, zero entries or more than 255 entries are errors.
- Paths are cleaned exactly as `--roots` entries are today: `filepath.Abs` is NOT applied to file entries (relative is an error); `filepath.ToSlash(filepath.Clean(p))` is (`cmd/agent-runner/main.go:390-410`).
- Flags: `--roots-file PATH`; `--write-roots-file PATH`. `--roots-file` with any of `--roots`, `--no-worktree`, `--force-inject-harness-settings` is an error at startup. A missing `--roots-file` is an error whose message contains the literal `agent-runner --roots <paths> [--no-worktree] [--force-inject-harness-settings] --write-roots-file`.
- `--write-roots-file` refuses an existing file and refuses to run without `--roots`; it writes and exits 0.
- New capability bit: `worktree_mode = 0x400000000`; `all` becomes `0x7ffffffff`; caps table `{tier: TierStrong, scope: ScopeNone}`.
- New `OpenInteractiveStatus` value: `mode_change_with_conversation`.
- CLI options on `session new` and `schedule new`: `--worktree` / `--no-worktree`, `--inject` / `--no-inject`; absent = default.
- `ls` text marks a root that differs from the defaults: `/path [no-worktree]`, `/path [no-skills]`, `/path [no-worktree,skills]` (worktree-less root that injects). A default root (worktree, injecting) has no mark.
- Every change to `.bgn` lives in Task 1 (memory: one schema task).
- Repo is public: no local paths, host names or addresses in code, tests, docs or commit messages (`land.py` checks).
- Restart order when this lands: server first (registration), then runners.

## Review Focus

1. **A Windows root in the file** (`C:/workspace/x`, or `C:\\workspace\\x` escaped in JSON): read and sent as `C:/workspace/x`, matching what `--roots` sends today — test in Task 2.
2. **A task created before this change, resumed on a runner started with a roots file:** its mode is inferred from its recorded `WorktreeDir` (spec §5.4), not taken from the root — test in Task 6.
3. **A queued background task opened with `--no-worktree`, then a server restart before it is placed:** the choice survives (persisted with `task_created`) — test in Task 6.
4. **The roots file edited while the runner runs:** nothing changes until a restart (step 2 is not built); the runner neither rereads nor crashes — documented in Task 11, no code.
5. **A root removed from the file, then a resume of a task on it:** refused as today (`repo_not_allowed` path), not opened with a default mode — test in Task 4.

---

### Task 1: Schema

**Files:**
- Modify: `runner/protocol/message.bgn`
- Regenerate: `make protoregen` (writes the generated Go; do not edit it by hand)
- Test: `runner/protocol/root_modes_test.go` (new)

**Interfaces:**
- Produces (generated names follow the schema; use them as generated):
  - `format TaskWorkMode: no_worktree :u1, inject :u1, reserved :u6`
  - `RunnerHello`: take one bit of `reserved :u4` as `root_modes_present :u1` (leaving `reserved :u3`); after `held`, `if root_modes_present == 1: root_modes :[allowed_roots_len]TaskWorkMode`.
  - `RunnerInfo`: same pattern — one bit of its `reserved :u7` as `root_modes_present`, and `root_modes :[allowed_roots_len]TaskWorkMode` as the last field.
  - `Capability`: `worktree_mode = 0x400000000, "worktree_mode"` after `host_log`, with the comment style of its neighbours; `all = 0x7ffffffff` and the "nor, at …" sentence extended with `nor, at 0x3ffffffff, worktree_mode`.
  - `OpenInteractiveExt`: one bit of `reserved :u2` as `layout_present :u1`; `if layout_present == 1: layout :OpenLayout` after the existing conditional. `format OpenLayout: worktree_set :u1, worktree :u1, inject_set :u1, inject :u1, reserved :u4`.
  - `ScheduleSpec`: the same four bits, `worktree_set / worktree / inject_set / inject`, next to `pty_set / pty`, taking reserved bits or adding a byte-aligned group as the format allows.
  - `OpenInteractiveStatus`: `mode_change_with_conversation = "mode_change_with_conversation"` appended.
  - `RunnerGitQueryRequest`, `RunnerTranscriptRequest`, `RunnerExecRunRequest`: two bits each from `reserved`: `mode_present :u1`, `no_worktree :u1`.
  - `OpenExecRunnerRequest`: one bit of `reserved :u2` as `mode_present :u1`; `if mode_present == 1: mode :TaskWorkMode` as the last field.
  - Every new field gets a comment saying what absent means (old peer) and which spec decision it serves.

- [ ] **Step 1: Write the failing tests** in `runner/protocol/root_modes_test.go`:
  - `TestRunnerHelloWithoutRootModesDecodes`: encode a `RunnerHello` with `root_modes_present = 0`, decode with `DecodeExact`, assert `RootModesPresent() == false` and no error — the old-runner shape (D5).
  - `TestRunnerHelloRootModesRoundTrip`: two roots, modes `{no_worktree:1, inject:0}` and `{0,1}`, round-trip equal.
  - `TestOpenExecModeOnlyWhenPresent`: `mode_present = 0` encodes to the same bytes as before this change (compare with a request built without touching the new field); `= 1` round-trips the mode.
  - `TestCapabilityWorktreeModeInAll`: `Capability_All & Capability_WorktreeMode != 0` and `Capability_WorktreeMode == 0x400000000`.
- [ ] **Step 2: Run** `make protoregen && go test ./runner/protocol/ -run 'RootModes|OpenExecMode|WorktreeModeInAll'` — expect FAIL before the schema edit (undefined names), then edit the schema.
- [ ] **Step 3: Edit `message.bgn`** as in Interfaces; regenerate.
- [ ] **Step 4: Run** `go test ./runner/protocol/ && go build ./... && go vet ./runner/protocol/` — PASS. Run `go test ./runner/protocol/ -run TestCapability` too: `capability_test.go` lists the bits and needs `Capability_WorktreeMode` added to its expected set.
- [ ] **Step 5: Commit** `runner/protocol/message.bgn`, the regenerated files, `runner/protocol/root_modes_test.go`, `runner/protocol/capability_test.go` — "protocol: per-root modes, task work mode, the worktree_mode bit, the open's layout".

### Task 2: The roots file and its writer

**Files:**
- Create: `runner/roots.go`, `runner/roots_test.go`
- Modify: `cmd/agent-runner/main.go` (flags, startup), `cmd/agent-runner/main_test.go` or a new `cmd/agent-runner/rootsfile_test.go`

**Interfaces:**
- Produces:
  - `type Root struct { Path string; Worktree bool; Inject bool }` (Path cleaned, `/`-separated)
  - `func ParseRootsFile(data []byte) ([]Root, error)`
  - `func RootsFromFlags(paths []string, noWorktree, forceInject bool) []Root` — `Worktree = !noWorktree`, `Inject = !noWorktree || forceInject` (today's `skillsInjected`)
  - `func MarshalRootsFile(roots []Root) []byte` — writes `inject` only when it differs from `worktree`, `worktree` only when false; 2-space indent, trailing newline
  - `func LookupRoot(roots []Root, repoPath string) (Root, bool)` — exact match, as `repoAllowed` (`runner/session.go:544`)

- [ ] **Step 1: Failing tests** in `runner/roots_test.go`: `TestParseRootsFile` table — valid three-entry file from the spec §5.1 (assert defaults: entry 1 `{true,true}`, entry 2 `{false,false}`, entry 3 `{false,true}`); `{}` → error mentioning `roots`; `{"roots":[]}` → error; relative path → error naming the path; duplicate after cleaning (`/a/b` and `/a/b/`) → error; unknown key `"wt"` → error naming it; `"worktree":"no"` → error; 256 entries → error; `C:\\ws\\x` → `C:/ws/x` on Windows only (`runtime.GOOS` guard; on Linux assert it is refused as relative). `TestMarshalRootsFileRoundTrip`: `RootsFromFlags([]string{"/a","/b"}, true, true)` → marshal → parse → equal. `TestLookupRoot`: hit, miss, no prefix match (`/a` does not match `/a/b`).
- [ ] **Step 2: Run** `go test ./runner/ -run 'RootsFile|LookupRoot'` — FAIL.
- [ ] **Step 3: Implement** in `runner/roots.go` with `encoding/json` and `Decoder.DisallowUnknownFields`; `inject` absent is told apart with a `*bool`.
- [ ] **Step 4: Flags in `cmd/agent-runner/main.go`:** `--roots-file`, `--write-roots-file`. Order at startup: `--write-roots-file` is handled where `--print-pubkey` is (`runKeyAction`'s neighbour, `:366`), after `--roots` is parsed into paths, and exits. Then the conflicts of Global Constraints, then `--roots-file` read (missing → the error with the literal command), else `RootsFromFlags`. Tests in `cmd/agent-runner`: conflict of each of the three flags with `--roots-file`; missing file message contains the literal; `--write-roots-file` onto an existing file refused; writer output parses back equal.
- [ ] **Step 5: Run** `go test ./runner/ ./cmd/agent-runner/` — PASS.
- [ ] **Step 6: Commit** — "runner: a roots file and its one writer, agent-runner --write-roots-file".

### Task 3: Runner config and hello

**Files:**
- Modify: `runner/connect.go` (Config, `buildRunnerHello` `:580-612`, the startup log `:304`), `runner/session.go` (`Session` fields `:338`, `:438-449`, `repoAllowed`), `cmd/agent-runner/main.go` (`runCfg` `:520-540`)
- Test: `runner/connect_test.go` (or the file holding `buildRunnerHello` tests)

**Interfaces:**
- Consumes: Task 1's `RunnerHello` fields; Task 2's `Root`, `LookupRoot`.
- Produces: `runner.Config.Roots []Root` and `Session.Roots []Root` replace `AllowedRoots`, `NoWorktree`, `ForceInjectHarnessSettings` (delete those three fields; the compiler then lists every reader for Task 4). `func (s *Session) root(repoPath string) (Root, bool)`.

- [ ] **Step 1: Failing test** `TestHelloDeclaresRootModes`: Config with roots `{/a,true,true}`, `{/b,false,true}` → hello `RootModesPresent()`, modes `[{0,1},{1,1}]`, hello-wide `SkillsInjected() == true` ("every root injects"); with `{/b,false,false}` hello-wide false.
- [ ] **Step 2: Run** — FAIL.
- [ ] **Step 3: Implement**; `skillsInjected(noWorktree, forceInject)` becomes "every root injects" over `cfg.Roots`. The startup log line names `--roots-file` (when used) and each root as `path worktree=<bool> inject=<bool>`.
- [ ] **Step 4: Startup warning (D12):** for each root with `Worktree`, run the Task 4 check (`worktreeRootProblem`) once and `slog.Warn` its message; never exit.
- [ ] **Step 5: Run** `go build ./... ` (expect compile errors only in the Task 4 readers — stub them with `TODO(task4)` is NOT allowed; do Task 4 in the same working session before committing) — commit Tasks 3 and 4 together if the build cannot be green between them, as one commit "runner: roots carry their mode; every reader follows the task's".

### Task 4: Runner readers follow the task's mode; the worktree root check

**Files:**
- Modify: `runner/session.go` (`handleOpenExec` `:740-1000`, cleanup `:999`, `:1144`, the task registry entry type), `runner/git_query.go:560-580`, `runner/transcript_query.go:80-110`, `runner/exec_run.go:40-48`, `runner/file_transfer.go:108-120`
- Create: `runner/worktree_check.go`, `runner/worktree_check_test.go`
- Test: the existing `_test.go` beside each modified file

**Interfaces:**
- Consumes: Task 1 request fields; Task 3 `Session.root`.
- Produces:
  - `type taskMode struct { noWorktree, inject bool }`
  - `func (s *Session) modeFor(repoPath string, present, noWorktree, inject bool) taskMode` — the request's when `present`, else the root's (`Worktree`→`!noWorktree`, `Inject`)
  - The registry entry records the `taskMode` it opened with; `worktreeDirFor` and the cleanup at `:999` / `:1144` read it.
  - `func worktreeRootProblem(root string) string` — "" when `git rev-parse --show-toplevel` in `root` equals `root` (after `filepath.Clean` + `EvalSymlinks` on both) and `git rev-parse --verify --quiet HEAD^{commit}` succeeds; otherwise one of: `"<root> is not a git repository"`, `"<root> is inside the git repository <top>, not its top"`, `"<root> has no commit yet"`.

- [ ] **Step 1: Failing tests.** `worktree_check_test.go`: `TestWorktreeRootProblem` — non-repo dir, `git init` without commit, a subdir of a repo, a proper repo ("" ), and the non-repo dir after `git init` + commit becomes "" (no cache). Per reader, two-mode tests: `TestGitSourceFollowsRequestMode` (request says no-worktree on a worktree root → repo path; says worktree on a worktree-less root → worktree path), `TestTranscriptSharedFollowsRequestMode`, `TestExecRunDirFollowsRequestMode`, `TestModeForFallsBackToRoot` (no presence bit → root's mode), `TestOpenExecRefusesBadWorktreeRoot` (worktree mode on a non-repo root → the open ends with the reason text, and no `.harness-worktrees` dir is created), `TestFileTransferUsesOpenedMode`. Review Focus 5: `TestResumeOnRemovedRootRefused` — a request for a repo not in `Roots` is refused through the existing not-allowed path, with or without `mode_present`.
- [ ] **Step 2: Run** `go test ./runner/ -run 'WorktreeRootProblem|FollowsRequestMode|ModeForFallsBack|RefusesBadWorktreeRoot|UsesOpenedMode|RemovedRoot'` — FAIL.
- [ ] **Step 3: Implement.** In `handleOpenExec`: compute the mode with `modeFor(repoPath, oer.ModePresent(), mode.NoWorktree, mode.Inject)`; when the mode is worktree, call `worktreeRootProblem` before `getWorktreeManager` and `refuse("worktree_unavailable: " + problem)` on a non-empty answer; skill write runs when `mode.inject`. `gitSourceFor`'s `noWorktree` argument, `transcriptAnswer`'s `shared`, `execRunDir` take the request's mode via `modeFor`.
- [ ] **Step 4: Run** `go test ./runner/...` — PASS. `go vet ./runner/...`.
- [ ] **Step 5: Commit** (with Task 3 if needed, see Task 3 Step 5).

### Task 5: Server registry and runner info

**Files:**
- Modify: `server/registry.go` (`RunnerEntry` `:56-72`), `server/runner_handler.go:615-645`, `server/task_handler.go` (`toRunnerInfo` `:2699-2725`)
- Test: `server/runner_handler_test.go` (or the hello-registration test file)

**Interfaces:**
- Consumes: Task 1.
- Produces: `RunnerEntry.RootModes []protocol.TaskWorkMode` (nil = the hello had none) and `func (e RunnerEntry) rootMode(repo string) (protocol.TaskWorkMode, bool)` — the root's mode when `RootModes != nil` and `repo` is one of its roots; `ok=false` otherwise (an old runner: Task 6 handles it).

- [ ] **Step 1: Failing tests:** `TestRegistryKeepsRootModes` (hello with modes → entry, `rootMode` per root); `TestOldHelloHasNoRootModes` (no presence bit → `RootModes == nil`, registration succeeds — D5); `TestRunnerInfoCarriesRootModesOnlyWhenDeclared`.
- [ ] **Step 2–4:** implement, run `go test ./server/ -run 'RootModes|OldHello'`, PASS.
- [ ] **Step 5: Commit** — "server: runners' per-root modes in the registry and runner info".

### Task 6: The task's recorded mode

**Files:**
- Modify: `server/taskstore.go` (`TaskEntry`, `assign` `:916-970`, `Create`, `Resume` `:772`, replay `:1505-1520`), `server/wal.go` (`WALEvent`), `server/task_handler.go:2217` and `server/scheduler.go:106` (callers), `server/session_start.go:112`, `server/git_query.go:79`, `server/transcript.go:126`, `server/exec_run.go:314`
- Test: `server/taskstore_test.go`, `server/wal_test.go`, a new `server/task_mode_test.go`

**Interfaces:**
- Consumes: Task 5 `rootMode`.
- Produces:
  - `type WorkMode struct { NoWorktree, Inject bool }`
  - `TaskEntry.Mode *WorkMode` — nil until decided
  - `TaskStore.assign(id, runner, worktreeDir, rootMode *WorkMode, runnerWideSkills bool, requireQueued)` — sets `Mode` from `rootMode` only when `Mode` is nil and `rootMode` is not; `SkillsInjected = Mode.Inject` when `Mode` is set, else `runnerWideSkills` (an old runner: no per-root modes, today's behaviour, and the requests then go without `mode_present` so that runner uses its own setting). Replace the `skillsInjected bool` parameter of `Assign` / `AssignIfQueued` with these two, so the compiler names both callers.
  - Create / Resume take `chosen *WorkMode` (nil = none); a non-nil value sets `Mode` (Resume: replaces it)
  - WAL: `WALEvent.Mode *WALWorkMode` (`json:"mode,omitempty"`, fields `no_worktree`, `inject`) on `task_created`, `task_resumed` (when chosen) and `task_assigned` (always)
  - Replay of a `task_assigned` without `mode` (Review Focus 2): `WorktreeDir == RepoPath` → `{true, SkillsInjected}`; non-empty other → `{false, SkillsInjected}`; empty → leave nil
  - `func modeBits(t TaskEntry) (present, noWorktree, inject bool)` used by the four request builders; `OpenExecRunnerRequest.mode` is written only when the target runner's `RootModes != nil` (spec §5.4)

- [ ] **Step 1: Failing tests** in `server/task_mode_test.go`: `TestModeStampedAtFirstAssignFromRoot` (two roots of different modes, a foreground open on each); `TestModeKeptAcrossResume` (root mode flipped by re-registering the runner with the other mode; resume without a choice keeps the old mode, and `SkillsInjected` too); `TestChosenModeOnCreate`; `TestChosenModeOnResumeReplaces`; `TestQueuedChoiceSurvivesRestart` (Review Focus 3: background open with a chosen mode, WAL replay before assignment, then assignment keeps the chosen mode); `TestLegacyReplayInfersMode` (three records: `WorktreeDir` = repo path / under `.harness-worktrees` / empty); `TestRequestsCarryMode` (git query, transcript, exec run builders set `mode_present` and `no_worktree`); `TestOpenExecModeOnlyToDeclaringRunner`.
- [ ] **Step 2: Run** `go test ./server/ -run 'Mode'` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `make test` (the server package carries the WAL guards and the store-access guard `server/gate/storeaccess.go`; list any new raw store read there as the guard demands) — PASS.
- [ ] **Step 5: Commit** — "server: a task's worktree mode and injection, recorded and sent with its runner requests".

### Task 7: Choosing at open, the bit, the refusal

**Files:**
- Modify: `server/task_handler.go` (`handleOpenInteractiveWith` `:1836`), `authority/need.go` (if the open's clauses list optional-option bits there — follow how `record_persist` is required for `record on`), `server/schedule_handler.go` + `server/schedule_fire.go` (spec carries the layout to its task) + `server/schedule_store.go` (the stored schedule keeps the layout in `schedules.json`, new fields `omitempty` so a file written before this change loads unchanged — the disk axis), `cli/verb/caps.go` (`:92`, `:216`, the tier table `:528`), `cli/verb/caps_audit_table_test.go`, `server/scope_percap_completeness_test.go`, `docs/capabilities.md`
- Test: `server/open_layout_test.go` (new)

**Interfaces:**
- Consumes: Task 1 `OpenLayout`; Task 6 `chosen *WorkMode`.
- Produces: `func layoutChoice(req) (*WorkMode, bool)` — nil when `layout_present` is 0 or neither `_set` bit is on; a partial choice fills the unset half from the task's recorded mode (resume) or the root's (create).

- [ ] **Step 1: Failing tests** (spec V7): with the bit, create with `--no-worktree` gets it; without the bit, naming a layout is `PermissionDenied{RequiredCap: worktree_mode}`; no layout → root's; resume naming another worktree mode switches the record and the runner request; resume switching worktree mode with `resume_conversation` → `mode_change_with_conversation`; resume changing only `inject` with `resume_conversation` is allowed (the working directory does not move); a schedule with a layout fires a task with it.
- [ ] **Step 2: Run** — FAIL.
- [ ] **Step 3: Implement**, the bit read through the gate (G6 allowlist, no `protocol.Capability_*` literal in the handler). Caps table entry `{tier: TierStrong, scope: ScopeNone}` with a comment: "Strong: a task without a worktree writes in the repo checkout every other task and the operator share."
- [ ] **Step 4: Run** `make test` — PASS.
- [ ] **Step 5: Commit** — "server, caps: the open's worktree/inject choice behind worktree_mode".

### Task 8: CLI

**Files:**
- Modify: `cli/session_opts.go` (`OpenOpts` `:120-180`, build the ext like `PtySet`), `cli/verb/table.go` (the `session new` and `schedule new` flag lists, next to `--pty` / `--no-pty`), `cli/schedule.go`, `cli/schedule_form.go`, `cli/list.go` (runner text rows `:268`, `:523`; `runnerJSON` `:570`), the open-status rendering (where `conditions_without_background` is rendered)
- Create: `cli/rootlabel.go` with `func RootLabel(path string, m *protocol.TaskWorkMode) string` (marks per Global Constraints; nil mode = no mark)
- Test: `cli/rootlabel_test.go`, `cli/session_opts_test.go`, `cli/list_test.go`

- [ ] **Step 1: Failing tests:** `TestRootLabel` (the four cases of Global Constraints, and nil); `TestOpenOptsLayout` (`--no-worktree` sets `layout_present`, `worktree_set`, `worktree=0`; neither flag leaves `layout_present = 0`; `--worktree` with `--no-worktree` is a usage error, as `--pty` with `--no-pty`); `TestLsJSONRootModes` (`root_modes: [{"path","worktree","inject"}]` present only when the runner info carries them); `TestModeChangeWithConversationMessage` names `R` / `--resume-conversation` removal.
- [ ] **Step 2–4:** implement following `--pty`/`--no-pty` exactly (the sibling for a tri-state open option, including `schedule new` and the schedule detail rendering), run `go test ./cli/...` — PASS.
- [ ] **Step 5: Commit** — "cli: --worktree/--inject on session new and schedule new; roots marked in ls".

### Task 9: TUI

**Files:**
- Modify: `tui/bgform.go` (field list `:59`, parse `:457`), the interactive open form (`tui/interactive.go`), the schedule form, `tui/runners.go` (`runnerRootsCell`, `:195`), `tui/dispatch.go` (status messages)
- Test: the `_test.go` beside each

- [ ] **Step 1: Failing tests:** the bg form and the open form each accept `worktree: default|on|off` and `inject: default|on|off`, mapping to `OpenOpts` as Task 8; `runnerRootsCell` uses `cli.RootLabel`; the `mode_change_with_conversation` status shows the CLI's message.
- [ ] **Step 2–4:** implement mirroring the `pty` field; `go test ./tui/...` — PASS.
- [ ] **Step 5: Commit** — "tui: worktree and inject in the open, background and schedule forms; roots marked".

### Task 10: WebUI and the wasm bridge

**Files:**
- Modify: `cmd/harness-webui-wasm/main.go` (runner rows `:1795-1824`: add `rootLabels` built with `cli.RootLabel`; open/schedule option parsing: accept `worktree` / `inject` as `"default"|"on"|"off"`, as it accepts `pty`), `webui/static/main.js` (the compose forms' `pty` control is the sibling; the runners panel renders `rootLabels`), its JS tests if `make js-test` covers the forms
- Test: `cmd/harness-webui-wasm` tests for the option parsing; `make js-test`

- [ ] **Step 1–4:** failing tests for the option parsing and `rootLabels`; implement; `make wasm-check && make js-test` — PASS.
- [ ] **Step 5: Commit** — "webui: worktree and inject in the open and schedule forms; roots marked".

### Task 11: Scripts and docs

**Files:**
- Modify: `scripts/runner.py` (pass `--roots-file` through; it must not appear in any flag-conflict list it keeps with `--agents` unless it truly conflicts), `scripts/runner-autostart.py` (same), `scripts/test_agent_presets.py` / the runner.py tests, `.claude/commands/runner-up.md` (argument hint gains `roots-file=PATH`; a section "Per-root settings" using `agent-runner --write-roots-file`; the "add a repo" flow: edit the file, restart the slot — rereading is not built), `docs/operations.md` (runner setup: the file, its keys, the writer, that edits need a restart), `docs/superpowers/specs/2026-05-08-runner-no-worktree-mode-design.md` (one line pointing to the new spec), `runner/agentskills/harness-cli/references/peers.md` and `runner/agentskills/harness-cli/SKILL.md` (`+skills` is per root now; the `roots=` column's marks)
- Test: `scripts` tests via `make scripts-test`; `make test` (the agentskills embed test rejects repo-local paths)

- [ ] **Step 1–3:** edit; `make scripts-test && make test` — PASS.
- [ ] **Step 4: Commit** — "scripts, docs: the roots file in the runner tooling and the docs".

### Task 12: Live verification

- [ ] **Step 1:** `scripts/wire-skew-check.sh` — the new runner against the old server is refused and recovers; additionally start an OLD runner (built from `main` before Task 1) against the NEW server and confirm it registers (D5) — record the commands and output in the commit message of the landing.
- [ ] **Step 2:** `scripts/dummy-harness.sh up --detach --name rf --agent fake -- --roots-file <file>` with the dummy repo as a worktree root and a second directory (`git init`, one commit) as `worktree: false, inject: true`. Open a bash task on each: `pwd` shows the worktree vs the repo; `.claude/settings.json` present in both; `ls` marks the second root on CLI; the TUI runners table (drive `harness-tui` in a session per the dummy-harness skill) and the WebUI runners panel (Playwright, `--known-psk`) show the same mark.
- [ ] **Step 3:** In the same harness, as the operator: `session new --no-worktree` on the first root opens in the repo; resume it `--worktree --resume-conversation` → `mode_change_with_conversation`; without `--resume-conversation` → opens in a worktree. A child task without `worktree_mode` naming `--no-worktree` → permission denied naming `worktree_mode`.
- [ ] **Step 4:** Point a worktree root at a directory with `git init` and no commit; open → the task fails with `worktree_unavailable: … has no commit yet`; commit once; open again without restarting the runner → opens.
- [ ] **Step 5:** `python3 scripts/placement-scenarios.py --only today` still runs (the dummy's runner uses `--roots`).
- [ ] **Step 6:** Walk `surface-parity-checklist` for the open options, the bit and the runner field; record the verdicts in the final commit message.
- [ ] **Step 7:** `scripts/dummy-harness.sh down --name rf`.
