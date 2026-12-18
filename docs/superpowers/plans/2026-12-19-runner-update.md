# runner update Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** An Update action on a runner's row (CLI, TUI, WebUI). It makes the runner that can update that machine run the command its own roots file names.

**Architecture:** A roots file gains `update` entries (target and argv). A runner tells the server which targets it can update in a new runner message. The server answers `runner update <id>` by sending the request to that runner. The runner runs the argv detached and reports the exit. The server reports the target's return.

**Tech Stack:** Go, brgen `.bgn` wire (`make protoregen`), Bubble Tea TUI, Preact WebUI (`webui/static/next/`) over the wasm bridge.

**Spec:** `docs/superpowers/specs/2026-12-19-runner-update-design.md`

## Global Constraints

- Public repo: no local hostnames, LAN addresses or private paths in committed files. `(operator, date)` provenance only, never quotes.
- Wire: append only. Run `scripts/wire-skew-check.sh` (`scripts/land.py` runs it). The server is restarted before the runners.
- A runner never runs an argv the server sent: the request names a target string only (spec anti-goal 1).
- Harness files only under `<cache>/harness`, `<state>/harness`, `~/.config/harness` (`scripts/harness_dirs.sh`; `scripts/check_home_dirs.py` polices them).
- Go tests: `env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID ...` locally per package; the whole suite on the remote host (`scripts/remote-test.sh --host labkf_s3 ./...`), never a full local `go test ./...`.
- Stage by explicit path. Commit messages end with the co-author line.

## Ruling carried from the code (amends spec §4, "What the runner tells the server")

The spec put the target list in the hello and in `RunnerConfig`. The hello's flag byte has no reserved bit left, and `RunnerHelloBody` is decoded without a version. A field there would need a hello version step and a second copy in the streamed body. Instead:
- `RunnerHelloResponse` takes `reads_update_targets` from `reserved2` (`message.bgn:609`).
- The runner sends a new `RunnerMessage` kind, `update_targets`, only after an answer carrying that bit.
- It is sent after the answer (where `RootsWatcher.OnConnected` re-sends the config) and after every reread.
- The list is bounded to fit one datagram.

An old server never sets the bit, so it is never sent the message. An old runner never sends it, so it shows as `update=none`. Task 9 writes this into the spec as an amendment.

## Review Focus

1. A self-update: the updater is the target. Its command must finish after the runner is restarted (Linux user unit: `systemctl --user restart` kills the unit's cgroup; Windows: `--stop-first` stops the runner). Task 3's live check covers Linux; Windows is the operator's check.
2. A roots file edited while an update runs: the running command is not affected, and a later request for a removed target answers `not_configured`.
3. Two connected runners advertising the same key: `ambiguous_updater`, naming both. Never "pick one".
4. The double-press lock: released by each of its four ends (`update_ended`, the target's return, the updater's disconnect, 30 minutes); a second press inside it answers `already_running`.
5. A target string that resolves to no enrolled key (a typo in the file): no updater for anyone, and no error at the runner. `ls update=none` is how the operator finds it, so `runner update`'s `no_updater` answer names the strings the connected runners advertise that resolve to nothing.

---

### Task 1: The roots file's `update` entries

**Files:**
- Modify: `runner/roots.go` (`rootsFileJSON`, `RootsConfig`, `ParseRootsConfig`, `MarshalRootsConfig`)
- Test: `runner/roots_update_test.go` (new)

**Interfaces:**
- Produces: `type UpdateEntry struct { Target string; Argv []string }`; `RootsConfig.Update []UpdateEntry`; `func (c RootsConfig) UpdateTargets() []string` (the targets in file order); `func (c RootsConfig) UpdateArgv(target string) ([]string, bool)`.
- Constants: `MaxUpdateEntries = 8`, `MaxUpdateTargetLen = 64`.

- [ ] **Step 1: Write the failing tests** in `runner/roots_update_test.go`:
  - `TestRootsFileUpdateEntriesParse`: `{"roots":[{"path":"/r"}],"update":[{"target":"self","argv":["/bin/x","a"]},{"target":"lab-s2","argv":["/bin/y"]}]}` gives `UpdateTargets()` `["self","lab-s2"]` and `UpdateArgv("lab-s2")` `["/bin/y"], true`.
  - `TestRootsFileUpdateRefusals`: each of these is an error naming the problem: an empty argv; a relative `argv[0]` (`"x"`); a duplicate target; an empty target; a target over 64 bytes; 9 entries; a target with a control character.
  - `TestRootsFileWithoutUpdateStillParses`: an existing file's bytes give an empty `Update`.
  - `TestRootsFileUpdateRoundTrips`: `MarshalRootsConfig` writes `update` back, and the result parses to the same entries.
- [ ] **Step 2:** Run `go test ./runner/ -run 'RootsFile'`. Expected: compile failure on `UpdateEntry`.
- [ ] **Step 3: Implement** in `runner/roots.go`. `update` is optional and `omitempty`. Validation follows the file's existing style: every problem is an error, nothing falls back. A reread that fails keeps the last good configuration, unchanged (`roots_watch.go`).
- [ ] **Step 4:** Run `go test ./runner/ -run 'RootsFile|Roots'`. Expected: PASS.
- [ ] **Step 5: Commit** `runner/roots.go`, `runner/roots_update_test.go`.

### Task 2: Wire

**Files:**
- Modify: `runner/protocol/message.bgn`; regenerate `runner/protocol/message.go` with `make protoregen`
- Test: `runner/protocol/runner_update_wire_test.go` (new)

**Interfaces (all appended):**
- `RunnerFeatures.runner_update :u1` (from `reserved :u6` → `:u5`).
- `RunnerHelloResponse.reads_update_targets :u1` (from `reserved2 :u5` → `:u4`).
- `RunnerMessageType`:
  - `update_targets` → `UpdateTargets { targets_len :u8; targets :[targets_len]UpdateTargetName }`, with `UpdateTargetName { name_len :u8; name :[name_len]u8 }`;
  - `update_ended` → `UpdateEnded { target :UpdateTargetName; outcome :UpdateOutcome; exit_code :i32; log_path_len :u16; log_path :[log_path_len]u8 }`;
  - `enum UpdateOutcome :u8 { exited, not_configured, spawn_failed }`.
- `RunnerRequestType.run_update` → `RunUpdateRequest { target :UpdateTargetName; by_len :u8; by :[by_len]u8 }`.
- `TaskControlKind.runner_update`, request arm `RunnerUpdateRequest { prefix_len :u8; prefix :[prefix_len]u8; force :u1; reserved :u7 }`, response arm `RunnerUpdateResponse { request_id :u32; status :RunnerUpdateStatus; stream_id :u64 }`.
- `enum RunnerUpdateStatus :u8 { started, not_found, ambiguous_prefix, in_use, no_updater, ambiguous_updater, already_running }`.
- `RunnerUpdateBody { runner :RunnerKeyUser; tasks_len :u16; tasks :[tasks_len]TaskID; updaters_len :u8; updaters :[updaters_len]RunnerKeyUser; unresolved_len :u8; unresolved :[unresolved_len]UpdateTargetName }`. The last list is the advertised strings that resolve to no key (Review Focus 5).
- `RunnerInfo`: `updater_present :u1` from `reserved :u3` (→ `:u2`), and at the tail `if updater_present == 1: updater :RunnerKeyUser`.
- Follow the neighbours' arm and comment style (`RunnerKick*`, `LeaveRequest`, `HostStats`).

- [ ] **Step 1: Write the failing tests:**
  - `TestUpdateMessagesRoundTrip`: each new format encodes and decodes to equal values.
  - `TestUpdateTargetsFitsOneDatagram`: a `RunnerMessage{update_targets}` with 8 targets of 64 bytes encodes, with its AppKind byte, to fewer bytes than the runner control channel's per-message budget. Use the constant the existing size checks use; find it with `grep -rn 'datagram' runner/*.go server/*.go`.
  - `TestRunnerInfoWithoutUpdaterDecodesAsBefore`: a `RunnerInfo` with `updater_present=0` encodes to the same bytes as before the change, minus nothing. Compare against a fixture built from the fields only.
- [ ] **Step 2:** `make protoregen`, then `go test ./runner/protocol/ -run Update`. Expected: FAIL until the `.bgn` is written (then PASS).
- [ ] **Step 3:** Write the `.bgn`, run `make protoregen`, and check `git diff --stat` shows only `message.bgn`/`message.go`.
- [ ] **Step 4:** `go build ./...` and `go test ./runner/protocol/`. Expected: PASS.
- [ ] **Step 5:** `scripts/wire-skew-check.sh`. Expected: its PASS line, the skew recoverable.
- [ ] **Step 6: Commit** `runner/protocol/message.bgn`, `runner/protocol/message.go`, the test.

### Task 3: Runner — advertise, run, report

**Files:**
- Create: `runner/update.go`, `runner/update_spawn_unix.go`, `runner/update_spawn_windows.go`, `runner/update_test.go`
- Create: `harnessdirs/state.go` (+ `harnessdirs/state_test.go`): `func State() (string, error)` mirroring `scripts/harness_dirs.sh` (`$XDG_STATE_HOME` if absolute, else `$HOME/.local/state`, then `/harness`)
- Modify: `runner/connect.go` (`buildRunnerHello` sets `features.SetRunnerUpdate(true)`; `dispatchRunnerRequest` gains the `run_update` case; after a hello answer with `reads_update_targets`, send the targets), `runner/roots_watch.go` (send the targets after each applied reread, beside `report()`), `cmd/agent-runner/main.go` (wire the sender as `SendRunnerConfig` is)

**Interfaces:**
- Consumes: Task 1 `RootsConfig.UpdateTargets/UpdateArgv`; Task 2 messages.
- Produces: `func (r *TaskRegistry) SendUpdateTargets(targets []string) error` (sent only once the answer read `reads_update_targets`, as `reads_streamed_bodies` gates its sends); `func StartUpdate(cfg RootsConfig, target, by string, logDir string, report func(protocol.UpdateEnded))`.
- The spawn:
  - Linux, when `systemctl --user is-system-running` answers: `systemd-run --user --collect --quiet --wait --unit=harness-runner-update-<target>-<unix-ns> --property=StandardOutput=append:<log> --property=StandardError=append:<log> -- <argv...>`. The runner waits on `systemd-run`, whose exit status is the unit's. If the runner dies first, the unit runs on outside its cgroup.
  - Linux without a user manager, and other Unix: `exec.Cmd` with `SysProcAttr{Setsid: true}`, output to the log.
  - Windows: `CREATE_NEW_PROCESS_GROUP | DETACHED_PROCESS`, plus `CREATE_BREAKAWAY_FROM_JOB`. When the breakaway is refused, retry without it and log that the command may end with the runner's job.
- Log: `<state>/harness/runner-update/<target>.log`, appended. A header line `== <RFC3339> run_update <target> by <by>` is written first.
- The runner also logs the start and the exit in its own log (`slog`, so `runner log` shows them), with the target, the log path and the exit code.

- [ ] **Step 1: Write the failing tests** (`runner/update_test.go`, the spawn behind a variable so the tests use a fake):
  - `TestRunUpdateRunsTheConfiguredArgvForTheTarget`: the fake records argv equal to `UpdateArgv(target)`, never anything from the request.
  - `TestRunUpdateUnknownTargetReportsNotConfigured`: no spawn, `UpdateEnded{outcome: not_configured}`.
  - `TestRunUpdateReportsTheExitCode`: a real `/bin/sh -c 'exit 3'` under the unix spawn without a user manager gives `exited`, 3, and the log has the header line.
  - `TestUpdateCommandOutlivesTheRunner` (unix): a helper process plays the runner, starts `sh -c 'sleep 1; touch $F'` through the setsid spawn and is killed at once; `$F` appears.
  - `TestSystemdRunArgv`: the transient-unit argv for a target and log path, exactly.
  - `TestTargetsAreSentAfterAnAnswerThatReadsThem`: no send before the answer bit, one send after, one more after a reread that changed the list.
  - `harnessdirs.TestStateFollowsXDGStateHome`: an absolute `XDG_STATE_HOME`, a relative one (ignored), unset.
- [ ] **Step 2:** `go test ./runner/ ./harnessdirs/ -run 'Update|State'`. Expected: compile failures.
- [ ] **Step 3:** Implement. The `run_update` case runs `StartUpdate` in a goroutine. It never blocks the dispatch loop, as `handleHostLog` does not.
- [ ] **Step 4:** Run the same command. Expected: PASS. Then `GOOS=windows go build ./...` and `GOOS=js GOARCH=wasm go build ./cmd/harness-webui-wasm/`.
- [ ] **Step 5: Commit** the files above.

### Task 4: Server — targets, the request, the lock, the return

**Files:**
- Create: `server/runner_update_handler.go`, `server/runner_update_test.go`
- Modify:
  - `server/registry.go`: `RunnerEntry.UpdateTargets []string`, `RunnerEntry.RunnerUpdate bool`, and `Registry.SetUpdateTargets`.
  - `server/runner_handler.go`: `runnerEntryFromHello` reads `features.RunnerUpdate()`; the hello answer sets `reads_update_targets`; the dispatch switch gains `update_targets` and `update_ended`; `runnerRoutes()` admits both as the runner's own messages, as `host_stats` is.
  - `server/routes.go`: `TaskControlKind_RunnerUpdate: {Target: gate.Infra(), Handle: h.serveRunnerUpdate}`.
  - `authority/need.go`: `centralCap`: `TaskControlKind_RunnerUpdate: Capability_RunnerEnroll`.
  - `server/task_handler.go`: `serveRunnerUpdate`.
  - `server/read_access.go`: `runnersFor` sets the `RunnerInfo` updater.
  - `server/server.go`: registry `OnAdd` and `OnRemove` feed the return watch and the lock.

**Interfaces:**
- Consumes: Task 2 wire; `enrollReach`, `reachableRunners`, `runnerConnected`, `activeTaskIDs`, `enrolledBy`, `sendRunnerRequest`; `RunnerKeyStore.List/Lookup` for labels and key prefixes.
- Produces:
  - `func (h *TaskHandler) handleRunnerUpdate(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.RunnerUpdateRequest)`.
  - `func resolveUpdateTarget(s string, self ed25519.PublicKey, keys []RunnerKeyRecord) (ed25519.PublicKey, bool)`: `self`; else an exact label held by exactly one key; else 8-64 hex that prefixes exactly one key.
  - `type updateWatch` (per-key lock plus return watch, behind `h.mu` or its own mutex): `start(key, updater, label)`, `ended(key)`, `returned(key, rev)`, `updaterGone(cid)`, and a 30-minute timer.
- Notifications go through `h.OnNotify` and `runNotifyHook` exactly as `fireIdleNotify` does, with level `info` (`warn` for `not back after 30m` and for an exit other than 0):
  - `runner update <label>: command exited <n> (log: <updater label>:<path>)`;
  - `runner update <label>: back on <rev8>`, or `back on <rev8>, the same build as before`;
  - `runner update <label>: not back after 30m`.

- [ ] **Step 1: Write the failing tests** in `server/runner_update_test.go`. Use the kick tests' fixtures; find them with `grep -ln handleRunnerKick server/*_test.go`.
  - `TestRunnerUpdateRefusals`: `not_found`, `ambiguous_prefix`, `no_updater` (with `unresolved` naming a typo'd advertised string), `ambiguous_updater` (two advertisers of one key, both named), `already_running`. Each sits beside one success.
  - `TestRunnerUpdateInUseCountsEveryRunnerOfTheKey`: two runners with one key, a task on the other one: `in_use` names it; with `force`: `started`.
  - `TestRunnerUpdateResolvesSelfLabelAndPrefix`.
  - `TestRunnerUpdateSendsOnlyTheTargetString`: the `RunUpdateRequest` the fake runner receives carries the string as advertised and nothing else.
  - `TestRunnerUpdateNeverSentToARunnerWithoutTheFeature`: no `RunnerUpdate` feature means it is never an updater, even if it advertised.
  - `TestRunnerUpdateLockEnds`: one subtest per end; a press after each end is accepted.
  - `TestRunnerUpdateReturnNotifies`: an `Add` of a runner with the key notifies `back on <rev8>`. The same revision gives the `same build` text. A fake clock past 30 minutes gives `not back after 30m`.
  - `TestUpdateEndedNotifies`: exit 3 → a `warn` notification naming the log path.
  - `TestRunnersForSetsTheUpdater`: present when an advertiser resolves to the runner's key, absent otherwise.
- [ ] **Step 2:** `go test ./server/ -run 'RunnerUpdate|UpdateEnded|RunnersForSetsTheUpdater'`. Expected: FAIL.
- [ ] **Step 3:** Implement, kick's handler as the template for steps 1-2 and the reply body.
- [ ] **Step 4:** Run the same command, then `go test ./server/ ./authority/`. Expected: PASS. The gate-pin and completeness tests (`server/gate_pins_test.go`, `server/mapper_completeness_test.go`) will name the new kind: add it where they say.
- [ ] **Step 5: Commit.**

### Task 5: CLI — the verb, `ls`, the catalog, MCP

**Files:**
- Modify:
  - `cli/verb/table.go`: a `runner update` row beside `runner kick` (`:1184`), with the same shape: `ModalSurfaces` (TUI `tui/actions.go:onRunnerUpdate`, WebUI `webui/static/next/manage/runners.js:RunnerCard`), `MCP: &MCPTool{SideEffect: MCPWrite}`, `Sends: RunnerUpdate`, `WebUIDispatch{Fn: "runnerUpdate"}`, `Action: "RunnerUpdateAction"`, `--force`. Then regenerate with `go generate ./cli/verb/`.
  - `cli/runner_dials.go`: `RunnerUpdateWith`, `RunnerUpdate`, `RunnerUpdateResult`, `FormatRunnerUpdate`.
  - `cli/admin_views.go`: `UpdateOffer`, `NeedsForce` on `in_use`, as `KickOffer`.
  - `cmd/harness-cli/dispatch.go`: `cliVerbs.RunnerUpdate`.
  - `cli/list.go`: `update=<label>|none` in `renderListRunners` (`:328`) and `renderListTree` (`:608`); `runnerJSON.Updater` (always present, `""` for none).
  - `cli/verb/caps.go`: `runner_enroll`'s text names `runner update`.
  - `cmd/harness-cli/testdata/mcp_tools_golden.json`: regenerated with `-update-mcp`.
- Test: `cli/runner_update_test.go`, `cli/list_test.go` (extend)

- [ ] **Step 1: Write the failing tests:**
  - `TestFormatRunnerUpdate`: one line per status. `started` names the updater and says the outcome comes as notifications. `in_use` lists the tasks and says `--force`. `no_updater` names the unresolved strings.
  - `TestUpdateOfferNeedsForceOnInUse`.
  - `TestListRunnerRowPrintsUpdate`: `update=gmkhost` and `update=none`, in both renderers.
  - `TestListJSONCarriesUpdater`.
  - `cli/verb`'s existing invariants (`TestEverySurfaceReadsEveryActionField` and others) go red until Tasks 6 and 7 read the action. Record that in the ledger, as the rendered-attach plan did.
- [ ] **Step 2:** `go test ./cli/ ./cli/verb/ ./cmd/harness-cli/ -run 'RunnerUpdate|UpdateOffer|ListRunner|ListJSON|MCP'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the same command. Expected: PASS except the surface-reads invariant.
- [ ] **Step 5: Commit.**

### Task 6: TUI

**Files:**
- Modify:
  - `tui/keys.go`: `mainKeyMap.RunnerUpdate` = `u`, scope `scopeRunners`, Short `u update`.
  - `tui/actions.go`: `onRunnerUpdate`.
  - `tui/runner_keys_modal.go`: `DoRunnerUpdateOffer`, `askUpdate`.
  - `tui/app.go`: handle `RunnerOfferMsg{Kind:"update"}`.
  - `tui/dispatch.go`: `tuiVerbs.RunnerUpdate`.
  - `tui/runner_keys.go`: `DoRunnerUpdate`.
  - `tui/detail.go`: `formatRunnerDetail` gets an `update:` line.
- Test: `tui/runner_update_test.go`

**Behaviour (spec §7):** `u` opens ONE confirmation:
- `Update <label> (via <updater>)?`
- then, when the snapshot shows tasks on any runner with that key: `these tasks end: <id8> <about>...`.

`y` sends `force=true`. There is no second prompt. With no updater in the snapshot, the confirmation is skipped and the result pane shows the `no_updater` text with the reason. The server is still asked, since the snapshot can be stale.

- [ ] **Step 1: Write the failing tests:**
  - `TestRunnerUpdateKeyConfirmsOnceWithTheTasks`: a snapshot of two runners of one key, one task. `u` gives a confirmation listing the task. `y` records `force=true` on a swapped `DoRunnerUpdateOffer` seam. No further prompt follows a `started`.
  - `TestRunnerUpdateKeyWithoutTasksStillConfirms`.
  - `TestRunnerDetailNamesTheUpdater`.
  - `TestCmdlineRunnerUpdateForce`: the command line carries `--force`.
- [ ] **Step 2:** `go test ./tui/ -run 'RunnerUpdate|RunnerDetail'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test ./tui/ ./cli/verb/`. Expected: PASS except the WebUI half of the surface-reads invariant.
- [ ] **Step 5: Commit.**

### Task 7: WebUI

**Files:**
- Modify:
  - `cmd/harness-webui-wasm/main.go`: `"runnerUpdateOffer"` (as `harnessRunnerKickOffer`, `:3742`); `"runnerUpdate"` for the command line (as `:3893`); the snapshot's runner map gains `"updater"` (beside `"keyLabel"`, `:1962`).
  - `webui/static/task_models.js` `runnerRowModel`: `updater`.
  - `webui/static/next/manage/runners.js` `RunnerCard`: a `⟳ Update` button beside `📜 Log` / `⏏ Kick`, with one `askConfirm` listing the tasks of that key from the snapshot (`runnerTasks`), then `harness.runnerUpdateOffer(r.id, true)`. The card shows `update: <label>` or `update: none`.
  - `webui/static/next/manage/bridge.js`: the allowlist.
  - `webui/static/next/kernel/command.js` and `webui/static/cmdline.js`: the command-line allowlist and `case`.
  - `webui/static/next/manage/parity.json`: a row beside kick's M-043.
- Test: `webui/static/next/manage/runners_update_test.mjs` (or extend the nearest `*_test.mjs` the manage panel has)

- [ ] **Step 1: Write the failing test:** the card model for a runner with tasks on its key yields a confirmation text listing them and calls the offer with `force=true`; with `updater` empty, the button is present and its result names `no_updater`.
- [ ] **Step 2:** `make js-test`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `make js-test`, `GOOS=js GOARCH=wasm go build ./cmd/harness-webui-wasm/`, `go test ./cli/verb/`. Expected: PASS, the surface-reads invariant included.
- [ ] **Step 5: Commit.**

### Task 8: Authorization

**Files:**
- Modify: `scripts/verify_authz/cases.py`, section `"runner"` (`:723`)

- [ ] **Step 1:** Beside `runner-kick/missing-bit` and `runner-kick/allowed` (`:760-763`), add `runner-update/missing-bit` (refused without `runner_enroll`) and `runner-update/allowed`. An `allowed` answer is any status but the permission refusal; the auxiliary runner has no updater, so `no_updater` is a pass.
- [ ] **Step 2:** `make authz-test AUTHZ_SECTIONS=runner`. Expected: PASS.
- [ ] **Step 3: Negative control:** drop the `centralCap` line for `RunnerUpdate` and rerun. Expected: `runner-update/missing-bit` FAIL, `allowed` PASS. Restore it.
- [ ] **Step 4: Commit.**

### Task 9: Documents, the live check, landing

**Files:**
- Modify: `docs/operations.md` (the roots file section: `update`, the rollout order of spec §6, the log path), `docs/cli-workflows.md` (`runner update`), `docs/tui.md` (`u`), the spec (the amendment above; status IMPLEMENTED), `scripts/kvm-runner/README.md` (an `update` entry for a guest, run from the VM host's runner)

- [ ] **Step 1:** Write the documents. Every claim is one a test or the live check showed.
- [ ] **Step 2: Live**, on `scripts/dummy-harness.sh up --detach --agent fake` plus a second runner on the same instance, with a different key. Use the built CLI and TUI in a tmux of known size.
  - Runner A's roots file names B with a script that writes a file and exits 3. `runner update <B>` gives `started`, the notification `command exited 3`, and the file.
  - `ls` shows `update=<A's label>` on B and `update=none` on A.
  - A task on B: `runner update <B>` without `--force` gives `in_use` naming it; with it, `started`.
  - The TUI's `u` on B: one confirmation listing the task; `y`; the notification arrives in the notify pane.
  - A names `self` with a script that restarts A through `scripts/restart.py`; `back on <rev8>` arrives.
- [ ] **Step 3:** surface-parity-checklist 1-39 walked, with the verdicts in the spec's §7 table.
- [ ] **Step 4:** Full tests (remote Go, `make js-test`, `make scripts-test`) to exit 0. Then a review given only the diff, on the most capable model. Then `scripts/land.py`. The server is restarted before the runners (a wire change).
- [ ] **Step 5:** Tell the operator the rollout order: server, then every runner by today's procedure, and only then `update` entries in the roots files.
