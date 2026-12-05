# Firecracker runtime, stage 3 (live sync) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** While a Firecracker run is going, the guest sends the worktree's changes to the host every few seconds, so `git diff`, `file pull` and the diff views follow a long interactive session; the end-of-run sync and the rescue keep their meaning.

**Architecture:** The guest's end-of-run sync (`syncOut`, `cmd/sandbox-vm-init/session.go`) becomes a `syncer` that keeps its baseline (the record, the directories it made known, the bytes charged per path) across rounds; a ticker runs a round every interval, sending only files quiet for 2 s and ending with a new `sync_round` frame; the final sync uses the same syncer and still ends with `sync_done`. The host's `Receiver` moves its baseline to each version it writes, counts the byte limit per path, and logs a conflict once per path.

**Tech Stack:** Go 1.26, brgen `.bgn` (`scripts/protoregen.sh`), bash + python unittest for the wrapper.

**Spec:** `docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md` — §4.6 "Live sync (stage 3, D27)", §4.8 (the summary's sync interval), §5 item 3, D27.

## Global Constraints

- Interval `HARNESS_SANDBOX_FC_SYNC_INTERVAL` seconds, default 5, `0` = at the end only; a whole number 0–3600, else exit 2. A settings-file key (`sandbox_settings`). Summary: ` sync=<n>s`, or ` sync=end` for 0.
- A round sends a regular file only when its mtime is at least 2 s before the round started, and skips (does not abort on) a file that changes while being sent; directories, symlinks and deletions are sent as found. The final sync sends everything still different, as today.
- `sync_done` keeps meaning "the final sync is complete" (the host writes `<RunDir>/synced`, the reaper skips the rescue); `sync_round` never sets it.
- Baselines: after the host writes a path, its `Receiver.Record` holds that version (deleted on a delete); the guest's record likewise for each path it sent whole. A conflict is logged once per path per run.
- The byte limit (2 GiB) counts, per path, the size last accepted; a delete releases it.
- A hangup during a round: the final sync waits for the round, then runs.
- runc/gVisor unchanged; `sandbox-vm-init` stays static.

## Plan rulings

- **L1.** The guest's knowledge of synced directories is a set in the syncer (the record holds no directory entries; `recordedDirs` derives them from files).
- **L2.** A torn file in a live round is skipped for this round; its partial frames may already have been applied on the host, and the next round or the final sync sends it whole (the quiet rule makes this rare).
- **L3.** `sandboxvm.Record.Note(root, rel string) error` (exported) refreshes one entry from the disk (no hash; deleted when the path is gone), for the guest's baseline.

## Review Focus

1. **A file the agent keeps rewriting** (a log, a build output) — synced at most once per round when quiet, never counted more than its size against the limit. Tests: `TestReceiverChargesPerPath` (Task 1), `TestRoundSkipsFreshFiles` (Task 3).
2. **A host-side edit after a round synced the path** (`file push`) — the next guest change of that path is a conflict, host kept, logged once. Test: `TestReceiverBaselineMovesOnWrite` (Task 1).
3. **A hangup in the middle of a round** — the final sync runs after it and ends in `sync_done`. Test: `TestHangupDuringRoundThenFinalSync` (Task 3).
4. **An empty directory the agent makes** — sent once, not every round. Test: `TestRoundSendsDirOnce` (Task 3).
5. **Interval 0** — no rounds at all, the stage-2 behaviour. Test: `TestNoRoundsWhenIntervalZero` (Task 3).

---

### Task 1: The receiver's moving baseline

**Files:**
- Modify: `sandboxvm/receiver.go`, `sandboxvm/record.go` (`Record.Note`)
- Test: `sandboxvm/receiver_test.go`, `sandboxvm/record_test.go`

**Interfaces:**
- Produces: `func (r Record) Note(root, rel string) error`; `Receiver` gains unexported `charged map[string]int64` and `conflicted map[string]bool`. After a written file, `r.Record[rel] = Entry{Path, Mode, Size, SHA256 of what was written}`; after a written symlink, `Entry{Path, Link}`; after a delete (written or nothing to delete), `delete(r.Record, rel)`. `charge(rel string, n int64) bool` counts `received += n - charged[rel]`; a delete sets `charged[rel] = 0`.
- [ ] **Step 1: Write the failing tests**
  - `TestReceiverBaselineMovesOnWrite`: record `a.txt` = H1, host unchanged; `File("a.txt", "v2")` → Written; `File("a.txt", "v3")` → Written (not Conflict); then the host file is edited to "host" and `File("a.txt", "v4")` → Conflict, host keeps "host"; a fourth `File` → Conflict, and the log has exactly one line naming `a.txt`.
  - `TestReceiverDeleteThenRecreate`: `Delete("a.txt")` → Written; `File("a.txt", "new")` → Written (new on both sides is no longer a conflict).
  - `TestReceiverChargesPerPath`: Limit 10; `File("a", 8 bytes)` three times → all Written; `File("b", 8 bytes)` → Refused (8 + 8 > 10); `Delete("a")` then `File("b", 8 bytes)` → Written.
  - `TestRecordNote`: a new file → entry with its size and mode; a removed path → entry gone.
- [ ] **Step 2: Run** `go test ./sandboxvm/` — Expected: FAIL.
- [ ] **Step 3: Implement.** The written file's hash comes from the temp file before the rename (`hashNoFollow`).
- [ ] **Step 4: Run** `go test ./sandboxvm/ ./cmd/sandbox-vm/` — Expected: PASS (the existing receiver and relay tests unchanged).
- [ ] **Step 5: Commit** `git commit -m "sandboxvm: the receiver's baseline moves with each write; the limit counts per path"`

---

### Task 2: The `sync_round` frame

**Files:**
- Modify: `sandboxvm/wire/frame.bgn` (`sync_round = 17`, guest → host), regenerated `sandboxvm/wire/frame.bgn.go` (`scripts/protoregen.sh sandboxvm/wire/frame.bgn`), `sandboxvm/frame.go` (the constant), `cmd/sandbox-vm/relay.go` (accept it; `synced` untouched)
- Test: `sandboxvm/frame_test.go`, `cmd/sandbox-vm/relay_test.go`

- [ ] **Step 1: Write the failing tests** — `TestFrameRoundTrip` covers `FrameSyncRound`; `TestRelaySyncRoundIsNotSynced`: a fake guest sends a SyncFile, `SyncRound`, Exit → the file is applied, `synced` is false.
- [ ] **Step 2: Run** `go test ./sandboxvm/... ./cmd/sandbox-vm/ -run 'Frame|Relay'` — Expected: FAIL.
- [ ] **Step 3: Implement** (schema, regenerate, wrapper constant, relay case).
- [ ] **Step 4: Run** the same plus `go vet` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "sandboxvm: a sync_round frame, apart from sync_done"`

---

### Task 3: Rounds in the guest

**Files:**
- Modify: `cmd/sandbox-vm-init/session.go` (the `syncer`; the ticker; the final sync through it), `sandboxvm/manifest.go` (`SyncInterval int \`json:"sync_interval,omitempty"\``, seconds)
- Test: `cmd/sandbox-vm-init/session_test.go`

**Interfaces:**
- Consumes: Task 1's `Record.Note`, Task 2's `FrameSyncRound`.
- Produces: `type syncer struct { mu sync.Mutex; root string; rec sandboxvm.Record; dirs map[string]bool; budget map[string]int64; limit int64; send func(sandboxvm.FrameType, []byte) error; logf func(string, ...any) }`; `func (s *syncer) round(now time.Time) error` (quiet rule, skips torn files, ends with `FrameSyncRound`); `func (s *syncer) final() error` (today's `syncOut` behaviour through the same baseline, ends with `FrameSyncDone` unless torn/scan error); both take `s.mu`. `runSession` starts a ticker for `m.SyncInterval > 0` and stops it before `final`.
- [ ] **Step 1: Write the failing tests** (fake conn as the existing session tests; `syncer` driven directly where a test needs time):
  - `TestRoundSendsQuietChanges`: a file aged 3 s (`os.Chtimes`) → `round` sends SyncFile then SyncRound; a second `round` sends only SyncRound.
  - `TestRoundSkipsFreshFiles`: a file with mtime now → `round` sends only SyncRound; aged afterwards → the next round sends it.
  - `TestRoundSendsDirOnce`: an empty directory → SyncDir in the first round, not in the second.
  - `TestFinalAfterRoundsSendsTheRest`: a file synced in a round, then a second file changed → `final` sends only the second, then SyncDone.
  - `TestHangupDuringRoundThenFinalSync`: a round blocked on a slow `send` (a channel the test releases); a hangup meanwhile → after release, the frames are: the round's, SyncRound, then the final's, SyncDone, Exit.
  - `TestNoRoundsWhenIntervalZero`: `runSession` with `SyncInterval 0` and an agent that sleeps 1.5 s → no SyncRound frame at all.
  - `TestRoundsRunOnTheInterval`: `SyncInterval 1`, an agent that writes a file aged in the past and sleeps 3 s → a SyncFile arrives before Exit and before SyncDone.
- [ ] **Step 2: Run** `go test ./cmd/sandbox-vm-init/` — Expected: FAIL.
- [ ] **Step 3: Implement.** Deleted paths in a round: sent, then removed from `rec`; a type change is a delete then a send, as today.
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm-init/ ./sandboxvm/` and `make build` (init static) — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "sandbox-vm-init: live sync rounds every interval"`

---

### Task 4: The interval setting

**Files:**
- Modify: `cmd/sandbox-vm/config.go` (RunConfig `SyncInterval int \`json:"sync_interval"\``, 0–3600; `manifestFor` passes it), `scripts/sandbox/agent-in-podman.sh` (`sandbox_settings` gains `HARNESS_SANDBOX_FC_SYNC_INTERVAL`; validated in the firecracker `case`; the run config; the summary), `docs/sandbox-features.md` (Settings mention only if the list there names keys)
- Test: `cmd/sandbox-vm/config_test.go`, `scripts/sandbox/test_firecracker.py`

- [ ] **Step 1: Write the failing tests** — Go: `TestManifestSyncInterval` (config 5 → manifest 5), `loadConfig` refuses -1 and 3601. Python: `test_sync_interval` (unset → config 5, summary ` sync=5s`; `=0` → 0 and ` sync=end`; `=abc` and `=4000` → exit 2 naming the setting, in `test_refusals` style).
- [ ] **Step 2: Run** both — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/sandbox-vm/` and the whole sandbox suite — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "sandbox: HARNESS_SANDBOX_FC_SYNC_INTERVAL (live sync, default 5 s)"`

---

### Task 5: Live checks, docs, landing

- [ ] **Step 1: Live checks through the wrapper** (record each with its command):
  1. An interactive bash session (PTY via a python `pty` driver as in 2b): `echo one > live.txt`; within 10 s `live.txt` is in the host worktree and `git -C <wt> status --short` shows it; `echo two >> live.txt`; within 10 s the host has both lines; `exit` → no conflict line.
  2. A host edit of a synced file (`echo host > live.txt` on the host), then a guest edit → one conflict line, the host's content kept.
  3. A loop rewriting a file every 0.5 s for 10 s → the host gets it only after the loop stops (quiet rule), and the summary/proxy shows no limit refusal.
  4. A cancel (SIGHUP to the session) after a round → the rest arrives in the final sync, no rescue directory.
  5. `HARNESS_SANDBOX_FC_SYNC_INTERVAL=0` → nothing on the host until exit.
- [ ] **Step 2:** Docs: `docs/sandbox-features.md` Firecracker section — "The worktree is a copy" now syncs during the run; "Host-side operations see the copy" (what `pull`/`diff` show now); the setting; the stage name. `make test` → rc 0.
- [ ] **Step 3: Commit**, land with `python3 scripts/land.py` (spec D27 and this plan land with the code).
