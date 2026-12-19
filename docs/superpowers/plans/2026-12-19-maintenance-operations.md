# Maintenance operations Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A machine (a runner's, or the server's) offers named operations; the CLI, TUI and WebUI list them on its row and run one; only a restarting one asks about tasks; each one's outcome is on the row.

**Architecture:** `runner update` generalized. The roots file's `update` entries gain `name` / `restarts`; the server's operations are in `<data-dir>/maintenance.json`. New wire kinds carry `(target, name, restarts)`, the request and the outcome; the old `update_targets` / `run_update` / `runner_update` paths stay for skew and old clients. The detached spawn moves to a package both daemons use. The server persists its own records in its data dir.

**Tech Stack:** Go, brgen `.bgn` (`make protoregen`), Bubble Tea TUI, Preact WebUI over the wasm bridge, Python `scripts/verify_authz`.

**Spec:** `docs/superpowers/specs/2026-12-19-maintenance-operations-design.md` (read it whole; its §9 decisions bind). The feature it generalizes: `docs/superpowers/specs/2026-12-19-runner-update-design.md` and its plan `docs/superpowers/plans/2026-12-19-runner-update.md`, whose task list names every file that feature touched.

## Global Constraints

- Public repo: no local hostnames, addresses or private paths in committed files; `(operator, date)` provenance, never quotes.
- Wire: append only (`message.bgn`). `scripts/wire-skew-check.sh` (land.py runs it). Server restarted before runners.
- No command travels: a request names a target and a name; argv comes only from the machine's own file (spec anti-goal 1).
- Harness files only under the three roots (`scripts/check_home_dirs.py`); the server's files only under its data dir.
- Go tests per package locally with `env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID -u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE -u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER`; the whole suite only remotely: `scripts/remote-test.sh --host labkf_s3 ./...`.
- Every runner spawn goes through `runner/hostcmd.Command` (`TestRunnerStartsNoProcessWithBareExec`); the moved spawn package keeps using it.
- Stage by explicit path; commit messages end with the co-author line. Do not land until Task 11.

## Review Focus

1. A restarting server operation on a server with a registered unit: the old server dies before the command exits; the new server's record reads "restarted before it exited" and `back on <rev>`, never `lost` (Task 6 test `TestServerMaintStartupReconcile`; Task 11 live).
2. A non-restarting operation on a machine with live tasks: `started` with no `force`, no `in_use` (Task 5 `TestRunnerMaintNoRestartSkipsTaskCheck`; Task 6 the same for the server).
3. Skew both ways: a new server with an old runner (only `update_targets`) offers `update` and sends `run_update`; a new runner with an old server sends `update_targets` without the other names (Task 4 `TestOldServerGetsUpdateTargetsOnly`, Task 5 `TestOldRunnerOffersUpdateOnly`).
4. Two runners advertising one key under different names: `ambiguous_updater` for every name (Task 5 `TestRunnerMaintOneUpdaterPerMachine`).
5. `maintenance.json` edited, broken or absent while the server runs, and `maintenance-last.json` unreadable at startup: the next request reads the new file; broken → `maintenance_error` on the server row and `not_configured`; an unreadable record file never stops the server (Task 6 `TestServerMaintConfigReadEachTime`, `TestServerMaintRecordFileUnreadable`).

---

### Task 1: The roots file — `name` and `restarts`

**Files:** Modify `runner/roots.go` (`updateEntryJSON`, `UpdateEntry`, `parseUpdateEntries`, `MarshalRootsConfig`). Test `runner/roots_update_test.go`.

**Interfaces — Produces:**
- `UpdateEntry{Target string; Name string; Restarts bool; Argv []string}`; JSON `name` (omitempty, default `"update"`), `restarts` (`*bool`, default `true`; written only when false).
- `func (c RootsConfig) MaintenanceEntries() []UpdateEntry` (file order).
- `func (c RootsConfig) MaintenanceArgv(target, name string) ([]string, bool)`.
- `UpdateTargets()` keeps returning the targets of entries named `update` (it feeds the legacy message); `UpdateArgv(target)` = `MaintenanceArgv(target, "update")`.
- `func ValidMaintenanceName(s string) bool`: 1–32 bytes, `^[a-z][a-z0-9-]*$` (shared with Task 6).
- Bounds: `MaxUpdateEntries` = 16; the encoded `maintenance_targets` message must fit (Task 2 test sets the real bound; keep the constant consistent with it).

- [ ] **Step 1: Tests:** `TestRootsFileMaintenanceDefaults` (an entry without name/restarts → `update`, true); `TestRootsFileMaintenanceNamedEntry` (`{"target":"self","name":"helpers","restarts":false,...}` → listed, `MaintenanceArgv("self","helpers")`); `TestRootsFileMaintenanceRefusals` (duplicate `(target,name)`; `"Helpers"`, `"1x"`, 33 bytes, `""` as name; 17 entries) each an error; `TestRootsFileSameTargetTwoNames` (allowed); `TestRootsFileMaintenanceRoundTrip` (Marshal writes `restarts:false` and omits defaults; parses back equal). Existing `TestRootsFileUpdate*` stay and pass.
- [ ] **Step 2:** `go test ./runner/ -run RootsFile` → compile failure.
- [ ] **Step 3:** Implement; uniqueness on the pair, not the target.
- [ ] **Step 4:** `go test ./runner/ -run 'RootsFile|Roots'` → PASS.
- [ ] **Step 5:** Commit.

### Task 2: Wire, and the `server_maint` capability bit

**Files:** `runner/protocol/message.bgn`, regenerated `message.go`; tests `runner/protocol/maintenance_wire_test.go` (new), `runner/protocol/capability_test.go`.

**Interfaces (all appended; neighbours' comment style):**
- `format MaintenanceName { len :u8; name :[len]u8 }`.
- `format MaintenanceOp { name :MaintenanceName; restarts :u1; reserved :u7 }`.
- `format MaintenanceTarget { target :UpdateTargetName; op :MaintenanceOp }`; `format MaintenanceTargets { entries_len :u8; entries :[entries_len]MaintenanceTarget }`.
- `RunnerMessageType.maintenance_targets` → `MaintenanceTargets`; `.maintenance_ended` → `MaintenanceEnded { target :UpdateTargetName; name :MaintenanceName; outcome :UpdateOutcome; exit_code :i32; log_path_len :u16; log_path }`.
- `RunnerRequestType.run_maintenance` → `RunMaintenanceRequest { target :UpdateTargetName; name :MaintenanceName; by_len :u8; by }`.
- `RunnerFeatures.runner_maintenance :u1` (from `reserved`); `RunnerHelloResponse.reads_maintenance_targets :u1` (from `reserved2`).
- `enum MaintStatus :u8 { started, not_found, ambiguous_prefix, in_use, no_updater, ambiguous_updater, already_running, unknown_operation, not_configured }`.
- `TaskControlKind.runner_maint` → `RunnerMaintRequest { prefix_len :u8; prefix; name :MaintenanceName; force :u1; reserved :u7 }`, `RunnerMaintResponse { request_id :u32; status :MaintStatus; stream_id :u64 }`; body `RunnerMaintBody { runner :RunnerKeyUser; tasks_len :u16; tasks; updaters_len :u8; updaters :[]RunnerKeyUser; unresolved_len :u8; unresolved :[]UpdateTargetName; offered_len :u8; offered :[]MaintenanceOp }`.
- `TaskControlKind.server_maint` → `ServerMaintRequest { name :MaintenanceName; force :u1; reserved :u7 }`, `ServerMaintResponse` (as runner's), body `ServerMaintBody { tasks_len :u16; tasks; offered_len :u8; offered :[]MaintenanceOp; error_len :u16; error }`.
- `UpdateCommandState` gains `lost`.
- `format MaintenanceRecord { name :MaintenanceName; restarts :u1; reserved :u7; started_ms :u64; command :UpdateCommandState; exit_code :i32; returned :UpdateReturnState; rev_len :u8; rev; same_build :u1; reserved2 :u7 }`.
- `format MaintenanceInfo { updater_present :u1; error_present :u1; reserved :u6; if updater_present: updater :RunnerKeyUser; ops_len :u8; ops :[]MaintenanceOp; records_len :u8; records :[]MaintenanceRecord; if error_present: error_len :u16; error }`.
- `RunnerInfo.maintenance_present :u1` (its last reserved bit) → `maintenance :MaintenanceInfo`. `ListResultBody.server_maintenance_present :u1` (from `reserved :u6`) → `server_maintenance :MaintenanceInfo`.
- `Capability.server_maint = 0x40000000000`; `all` widened to `0x7ffffffffff` with the comment list extended (template: ef014986's `workspace_*` addition).

- [ ] **Step 1: Tests:** `TestMaintenanceMessagesRoundTrip` (each new format); `TestMaintenanceTargetsFitsOneDatagram` (the bound from Task 1 at max lengths, with the AppKind byte, under the budget the existing `TestUpdateTargetsFitsOneDatagram` uses); `TestRunnerInfoWithoutMaintenanceDecodesAsBefore`; `capability_test.go`: 43 bits, `All == 0x7ffffffffff`, `server_maint == 0x40000000000`, the previous all lacks it.
- [ ] **Step 2:** write the `.bgn`, `make protoregen` (minutes), `git diff --stat` shows only the two files.
- [ ] **Step 3:** `go build ./...`; `go test ./runner/protocol/` → PASS. Tests elsewhere that pin the bit count (`cli/verb/caps_audit_table_test.go`, `server/scope_percap_completeness_test.go`, `authority/need_test.go`) go red: Task 6 owns them; ledger it.
- [ ] **Step 4:** `scripts/wire-skew-check.sh` → its PASS line.
- [ ] **Step 5:** Commit.

### Task 3: The detached spawn, shared

**Files:** Create `hostspawn/spawn.go`, `hostspawn/spawn_unix.go`, `hostspawn/spawn_windows.go`, `hostspawn/spawn_test.go` (moved from `runner/update_spawn_*.go`, `systemdRunArgv`, `exitCode`, `safeUnitPart`); modify `runner/update.go` to call it.

**Interfaces — Produces:** `type Spawn func(argv []string, logPath, unit string) (wait func() (int, error), err error)`; `func Default(argv []string, logPath, unit string) (func() (int, error), error)`; `func SystemdRunArgv(argv []string, logPath, unit string) []string`; `func UnitPart(s string) string`. The runner's `spawnUpdate` variable stays and points at `hostspawn.Default`.

- [ ] **Step 1:** Move the existing tests (`TestSystemdRunArgv`, the outlive test, the Windows build) with the code; they are the tests. Add `TestHostspawnUsesHostcmd`: no `exec.Command` in the package (the hostcmd guard's own check covers runner/; extend its scan to `hostspawn/` if it is path-scoped).
- [ ] **Step 2:** `go test ./hostspawn/ ./runner/ ./runner/hostcmd/` → PASS; `GOOS=windows go build ./...` → ok.
- [ ] **Step 3:** Commit.

### Task 4: Runner — advertise, run, report by name

**Files:** Modify `runner/update.go` (rename nothing exported that other packages use), `runner/connect.go` (feature bit, hello-answer bit, `run_maintenance` dispatch), `runner/hold.go` (`readsMaintenanceTargets`), `runner/roots_watch.go` (`SendTargets` sends the right message), `cmd/agent-runner/main.go`. Test `runner/update_test.go`.

**Interfaces — Produces:** `func (r *TaskRegistry) SendMaintenanceTargets(entries []UpdateEntry) error` — sends `maintenance_targets` when the answer set `reads_maintenance_targets`, else `update_targets` with the `update`-named targets only (and nothing toward a server reading neither, as today); `func runMaintenance(cfg RootsConfig, target, name, by, logDir string, spawn hostspawn.Spawn, log *slog.Logger) protocol.MaintenanceEnded`; the legacy `run_update` handler calls it with `name="update"` and answers `update_ended`.
- Log file: `<logDir>/<UnitPart(target)>.log` for `update`, `<UnitPart(target)>-<name>.log` otherwise; header `== <RFC3339> run_maintenance <target> <name> by <by>: <argv>`. Unit name `harness-runner-maint-<target>-<name>-<ns>`.

- [ ] **Step 1: Tests:** `TestRunMaintenanceRunsTheNamedArgv`; `TestRunMaintenanceUnknownNameNotConfigured`; `TestMaintenanceLogNames` (`update` keeps `<target>.log`); `TestOldServerGetsUpdateTargetsOnly` (answer with only `reads_update_targets`: one `update_targets` with the `update` targets, no `maintenance_targets`); `TestNewServerGetsMaintenanceTargets`; `TestRunUpdateStillAnswersUpdateEnded`. Existing update tests keep passing.
- [ ] **Step 2:** `go test ./runner/ -run 'Maintenance|Update|Targets'` → FAIL, then implement, then PASS.
- [ ] **Step 3:** Commit.

### Task 5: Server — a runner machine's operations

**Files:** Modify `server/runner_update_handler.go` (generalize; rename the file to `server/maintenance_runner.go` only if git keeps history readable — otherwise keep the name), `server/registry.go` (`RunnerEntry.Maintenance []MaintTarget`, `RunnerMaintenance bool`; `SetMaintenanceTargets`; `SetUpdateTargets` stores the legacy list as `update` / restarts entries), `server/runner_handler.go` (answer bit, the two new messages, routes), `server/routes.go`, `authority/need.go` (`TaskControlKind_RunnerMaint: Capability_RunnerEnroll`), `server/task_handler.go` (`serveRunnerMaint`), `server/read_access.go` (`RunnerInfo.maintenance`; keep `updater` / `last_update` filled for `update`), `server/server.go`. Tests `server/runner_maint_test.go` (new) and the existing `server/runner_update_test.go`.

**Interfaces — Produces:**
- `type MaintTarget struct{ Target, Name string; Restarts bool }`.
- `func (h *TaskHandler) handleRunnerMaint(conn ConnHandle, requestID uint32, p gate.Principal, prefix, name string, force bool) (protocol.MaintStatus, *protocol.RunnerMaintBody)`; the old `handleRunnerUpdate` becomes an adapter calling it with `name="update"` and mapping status/body to the old types.
- The updater: **one per machine** (spec D12) — the reachable runners with the feature (or a legacy list) advertising any entry resolving to the key; >1 → `ambiguous_updater` for every name; then `unknown_operation` (body `offered`) when the updater has no such name.
- Task check only when the chosen entry `Restarts`.
- `updateWatch` keyed by key for the lock (any name holds it; spec D6) and records keyed by `key + "\x00" + name`; the return watch only for restarting runs. `lost` when a non-restarting run's updater disconnects before `maintenance_ended`.
- Send `run_maintenance` to a runner with `runner_maintenance`; to one without, `run_update` and only for `update`.

- [ ] **Step 1: Tests** (kick/update fixtures): `TestRunnerMaintRefusalsPerName` (each status beside a success, `unknown_operation` listing offered); `TestRunnerMaintNoRestartSkipsTaskCheck`; `TestRunnerMaintRestartingInUse`; `TestRunnerMaintOneUpdaterPerMachine`; `TestRunnerMaintLockSpansNames`; `TestRunnerMaintNonRestartingLostOnDisconnect`; `TestOldRunnerOffersUpdateOnly`; `TestRunnerMaintSendsRunMaintenanceWithNameOnly`; `TestRunnersForCarriesMaintenance` (ops, updater, records; `updater`/`last_update` still filled for `update`). Existing `TestRunnerUpdate*` keep passing through the adapter.
- [ ] **Step 2:** `go test ./server/ -run 'RunnerMaint|RunnerUpdate|RunnersFor|OldRunner'` → FAIL; implement; PASS. Fix what `server/gate/storeaccess.go`, `server/routes_test.go` (`lastRequestKind`), `authority/need_test.go` (`lastKind`) and `server/mapper_completeness_test.go` name.
- [ ] **Step 3:** Commit.

### Task 6: Server — its own operations, records, and the bit's gate

**Files:** Create `server/maintenance_server.go`, `server/maintenance_server_test.go`. Modify `cmd/harness-server/main.go` (data dir paths into the config; startup reconcile), `server/hoststats.go` (or wherever `ListResultBody` gets the server reading: also `server_maintenance`, same `runner_view` gate), `server/routes.go`, `authority/need.go` (`TaskControlKind_ServerMaint: Capability_ServerMaint`), `cli/verb/caps.go` (`CapDescription` for `server_maint`; `runner_enroll` text names `runner maint`), the bit-count tests Task 2 left red (`cli/verb/caps_audit_table_test.go` tier: Strong, scope none; `server/scope_percap_completeness_test.go`: no target resolution, "the server is the only target"; `authority/need_test.go`).

**Interfaces — Produces:**
- `type ServerMaintConfig struct{ Entries []ServerMaintEntry }`, `ServerMaintEntry{Name string; Restarts bool; Argv []string}`; `func LoadServerMaintConfig(path string) (ServerMaintConfig, error)` (absent → empty, nil; same rules as Task 1 via `runner.ValidMaintenanceName` or a copy in a shared spot; read at every use — no cache unless measured).
- `func (h *TaskHandler) handleServerMaint(p gate.Principal, name string, force bool) (protocol.MaintStatus, *protocol.ServerMaintBody)`: config → `not_configured` / `unknown_operation`; restarting → every live task the store holds counts (`in_use`); the server lock; write the record; spawn via `hostspawn.Default` with unit `harness-server-maint-<name>-<ns>` and log `<data-dir>/maintenance/<name>.log`; wait in a goroutine and record the exit.
- `type serverMaintRecords` persisted to `<data-dir>/maintenance-last.json` (atomic write, 0600) at every change; `func reconcileServerMaint(path, rev string, now time.Time)` at startup per spec §4.6: restarting record < 30 min old → `back on rev`, same build vs the recorded rev, command stays `pending`; non-restarting `pending` → `lost`; an unreadable file → logged, treated as empty.
- The 30-minute end on the same process: restarting + still this process → `returned=not_back` (displayed "not restarted").

- [ ] **Step 1: Tests:** `TestServerMaintNotConfiguredAndUnknown`; `TestServerMaintRestartingInUseAndForce`; `TestServerMaintNoRestartSkipsTaskCheck`; `TestServerMaintLock`; `TestServerMaintRecordWrittenAtEachChange` (start, exit; file mode 0600); `TestServerMaintStartupReconcile` (pending restarting <30m → back + same build / not; >30m → untouched; non-restarting pending → lost); `TestServerMaintConfigReadEachTime`; `TestServerMaintRecordFileUnreadable`; `TestServerMaintSpawnArgv` (unit and log path); `TestListCarriesServerMaintenance` (present with `runner_view`, absent without; `error` for a broken file).
- [ ] **Step 2:** `go test ./server/ ./authority/ ./cli/verb/ ./cmd/harness-server/` → FAIL; implement; PASS.
- [ ] **Step 3:** Commit.

### Task 7: CLI

**Files:** `cli/verb/table.go` (rows `runner maint` [positional id, optional name, `--force`], `server maint` [optional name, `--force`]; `runner update` row kept, its action building `runner maint … update`; MCP write tools; `WebUIDispatch`), regenerate `go generate ./cli/verb/`; `cli/runner_dials.go` (`RunnerMaintWith`, `ServerMaintWith`, `MaintResult`, `FormatMaint`); `cli/admin_views.go` (`MaintOffer` with `NeedsForce` on `in_use`); `cmd/harness-cli/dispatch.go`; `cli/list.go` (`maint=` / `last_<name>=` on runner rows and the server line, replacing `update=` / `last_update=`; JSON `maintenance` per spec §4.7; `RunnerLastUpdateStr` generalized to `MaintRecordStr(rec protocol.MaintenanceRecord, server bool) string` — "restarted before it exited", "not restarted" for the server); `cmd/harness-cli/testdata/mcp_tools_golden.json` (`-update-mcp`). Tests `cli/runner_maint_test.go`, `cli/list_test.go`.

- [ ] **Step 1: Tests:** `TestFormatMaintPerStatus` (both machines); `TestMaintWithoutNameListsOperations`; `TestRunnerUpdateIsMaintUpdate`; `TestMaintRecordStr` (each state incl. `lost`, the restarting-pending text, the server's "not restarted"); `TestListRunnerRowPrintsMaint` / `TestListServerLinePrintsMaint` (incl. `maint=none`, never elided); `TestListJSONMaintenance`.
- [ ] **Step 2:** `go test ./cli/ ./cli/verb/ ./cmd/harness-cli/` → FAIL (surface-reads invariants stay red until Tasks 8–9; ledger), implement, PASS.
- [ ] **Step 3:** Commit.

### Task 8: TUI

**Files:** `tui/keys.go` (`u` → "maint"; scope `scopeRunners`, valid on the server row), `tui/actions.go` (`onRunnerMaint`: `SelectedServer()` → server, else `SelectedRunner()`), a new `tui/maint_modal.go` (the list: name, "restarts — N tasks end" / "no restart"; one operation → straight to it; none → the reason), `tui/runner_keys_modal.go` (confirmation for restarting ones, `force`), `tui/runner_keys.go` / `tui/dispatch.go` (`DoRunnerMaint`, `DoServerMaint`), `tui/detail.go` (runner detail and the server row's detail: operations and records), `tui/overlays.go`. Tests `tui/maint_test.go` (and keep `tui/runner_update_test.go` passing or fold it in).

- [ ] **Step 1: Tests:** `TestMaintListOnRunnerRow` (two ops; task count shown for the restarting one); `TestMaintNonRestartingRunsWithoutConfirm` (choice → request with `force=false`, no prompt); `TestMaintRestartingConfirmsOnceThenForce`; `TestMaintSingleOpSkipsList`; `TestMaintOnServerRow` (server request, its tasks listed); `TestMaintNoneOfferedSaysWhy`; `TestRunnerDetailShowsMaintRecords`; batched-keys check (`jjj` as one msg moves three).
- [ ] **Step 2:** `go test ./tui/ ./cli/verb/` → FAIL, implement, PASS (WebUI half of the invariant still red).
- [ ] **Step 3:** Commit.

### Task 9: WebUI

**Files:** `cmd/harness-webui-wasm/main.go` (`runnerMaintOffer(id, name, force)`, `serverMaintOffer(name, force)`, the command-line functions; snapshot runner map gains `maintenance`, the snapshot gains `serverMaintenance`); `webui/static/task_models.js` (`runnerRowModel.maintenance`); `webui/static/next/manage/runner_update_model.js` → `maint_model.js` (`maintChoices(machine, runners, tasks)` → `[{name, restarts, question|null}]`); `webui/static/next/manage/runners.js` (`⟳ Maintenance…` on runner cards and the server card; records listed); `bridge.js`, `kernel/command.js`, `webui/static/cmdline.js`; `kernel/structure_test.mjs` export count. Tests `webui/static/next/manage/maint_model_test.mjs`.

- [ ] **Step 1: Tests:** `maintChoices` gives a question listing the key's tasks only for restarting ops; none for non-restarting; the server's lists the server's tasks; empty → the reason text. And the capability chips (Compose, re-grant) offer `server_maint`: assert it in whatever list the chips are built from (find it from `buildCapChips`'s caller); if that list is generated from Go, the existing generator test covers it — say which in the ledger.
- [ ] **Step 2:** `make js-test`, `GOOS=js GOARCH=wasm go build -o /dev/null ./cmd/harness-webui-wasm/`, `go test ./cli/verb/` → FAIL, implement, PASS (the surface-reads invariant now green).
- [ ] **Step 3:** Commit.

### Task 10: Authorization cases

**Files:** `scripts/verify_authz/cases.py`.

- [ ] **Step 1:** In the `runner` section, beside `runner-update/*`: `runner-maint/missing-bit`, `runner-maint/allowed`. In the `admin` section's table of `(name, argv, bit)` (where `("server-log", ["server", "log", …], "host_log")` is): `("server-maint", ["server", "maint", "update"], "server_maint")`, whose `allowed` arm accepts any status but the permission refusal (the aux server has no `maintenance.json`, so `not_configured` passes).
- [ ] **Step 2:** `make authz-test AUTHZ_SECTIONS=runner,admin` → PASS.
- [ ] **Step 3: Negative control:** drop each new `centralCap` line in turn → its `missing-bit` case FAILs, `allowed` PASSes; restore.
- [ ] **Step 4:** Commit.

### Task 11: Documents, live check, landing

**Files:** `docs/operations.md` (the "Updating a runner's machine" section becomes "Maintenance operations": both files, names, `restarts`, the server's file and records, rollout order), `docs/tui.md` (`u`), README row, `docs/capabilities.md` if it lists bits, the spec (status IMPLEMENTED, amendments for anything that differed), `scripts/kvm-runner/README.md` (a `helpers` entry example, generic names).

- [ ] **Step 1:** Write them; every claim one a test or the live check showed.
- [ ] **Step 2: Live**, dummy harness (`scripts/dummy-harness.sh up --detach --agent fake` plus a second runner with another key):
  - Runner A's file: B `update` (a script exiting 3) and B `helpers` (`restarts:false`, a script touching a file). A task on B. `runner maint <B> helpers` → `started` without `--force`, the file, `last_helpers` exit 0. `runner maint <B> update` → `in_use`; TUI `u` on B: the list, `helpers` runs on choice, `update` asks once.
  - The dummy server's data dir with `maintenance.json` naming an `update` that runs `server.py update --no-pull --no-build --restart` for a dummy slot registered with `server.py register --as …` (linger is on on the dev host): `server maint update --force` → the server restarts through its unit; after it returns, `ls` shows its record "restarted before it exited, back on <rev> (the same build)". Clean up the unit and data afterwards.
  - The WebUI cards (Playwright), the server card included; screenshot kept and its path reported.
- [ ] **Step 3:** surface-parity-checklist 1–39 walked; verdicts into the spec's §7; the firing log entry.
- [ ] **Step 4:** Remote full Go suite, `make js-test`, `make scripts-test` to exit 0; one review given only the diff, on the most capable model; fixes; `scripts/land.py`.
- [ ] **Step 5:** Tell the operator: restart the server first, then the runners; named entries in roots files only after every runner reading them runs the new build; write `<data-dir>/maintenance.json` on the server host; grant `server_maint` where wanted (the operator holds every bit).
