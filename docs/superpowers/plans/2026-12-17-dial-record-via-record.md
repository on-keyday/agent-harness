# A dial record that reaches its runner through another record's runner — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `runner dial add --via-record ID`: a record whose loop reaches its candidates through the runner connected through another record, registered with the record's own key and callbacks, redialled across restarts of the relay, the target and the server.

**Architecture:** The relayed registration already carries a caller-supplied `DialOrigin` end to end (`runner_handler.go` is origin-generic), so the change is: schema fields; a `ViaRecord` on the stored record with add/rm/unenroll rules; `HandleWithVia` taking the record's origin; the dial manager resolving the via runner, serialising per relay and adopting by `ViaDialAddr`; display and input on the CLI, TUI and WebUI. No runner changes.

**Tech Stack:** Go (server, cli, tui, wasm bridge), `.bgn` schema regenerated with `make protoregen`, JS (webui).

**Spec:** `docs/superpowers/specs/2026-12-17-dial-record-via-record-design.md` (§ numbers below are its).

## Global Constraints

- Read `.claude/skills/implementation-pitfalls/SKILL.md` and `.claude/skills/surface-parity-checklist/SKILL.md` first; walk the checklist's items 1–39 for the operator-visible parts (Task 5) and report a verdict per number.
- Never run bare `go test`: `make test` (or `make` targets); runners are not changed and need no restart; the server and the clients are rebuilt by `make build`.
- A `.bgn` change: regenerate with `make protoregen`, check build/vet/test and the new symbols, do not hand-edit `message.go`; `scripts/wire-skew-check.sh` runs at landing. `RunnerDialAddRequest` and `RunnerDialRow` are client–server formats; no runner decodes them.
- The repo is public: no real names or addresses in code, tests, docs (`192.0.2.x`, `host-b`); `local-identifier-ok` only for a deliberate generic range.
- `runner_dials.json` is not the WAL: a new optional JSON field only.
- Existing records, `server dial-runner` and `--via <runner id>` behave exactly as before; their tests pass unmodified.
- Stage by explicit path; commit messages end with `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`. Land with `scripts/land.py` after `make test` exits 0.

## Review Focus

- A relayed runner on a **different key** than the record's is refused and the loop says so (the check `HandleWithVia` never had).
- Two via records through one relay, started at once, both register (the relay waiter is per relay connection; a second request supersedes the first).
- A target already registered through the relay is **adopted, not redialled**, after a loop restart or a server restart; its tasks are untouched.
- `runner unenroll` of the relay record's key removes its dependent records and lists them; `runner dial rm` of a depended-on record is refused.
- A via record whose relay record has no connected runner shows "waiting for relay record", not an error, and recovers by itself.
- An existing direct record, in every existing test, is unchanged.

---

### Task 1: schema

**Files:** Modify `runner/protocol/message.bgn` (~4021-4090), regenerated `runner/protocol/message.go`; Test `runner/protocol/` (extend the dial round-trip tests, e.g. `dial_kick_size_test.go`).

**Interfaces:**
- Produces: `RunnerDialStatus` values `via_record_not_found`, `via_record_has_via`, `via_record_invalid_candidates` (appended, existing numbers unchanged); `RunnerDialAddRequest.via_record :u32` (appended; 0 = none); `RunnerDialRow.via_record :u32` (appended; 0 = none).

- [ ] **Step 1: tests first** — a round trip of `RunnerDialAddRequest` and `RunnerDialRow` with `ViaRecord` set and 0, and that the three statuses encode to distinct non-zero bytes after `store_failed`; extend the datagram-size test (`dial_kick_size_test.go`) for the added 4 bytes. Run them: expected FAIL (no field).
- [ ] **Step 2:** edit the `.bgn`, run `make protoregen ARGS='runner/protocol/message.bgn'`, check `go build ./...`-equivalent via `make check`, the new symbols exist, and no unrelated churn beyond the generator's constant one.
- [ ] **Step 3:** run the protocol tests; expected PASS. Commit schema, generated file, tests.

### Task 2: the stored record and the server's rules

**Files:** Modify `server/runnerdials.go`, `server/runner_dial_handler.go`; Test `server/runnerdials_test.go`, `server/runner_dial_handler_test.go`.

**Interfaces:**
- Consumes: Task 1's fields and statuses.
- Produces: `RunnerDialRecord.ViaRecord uint32` (JSON `via_record,omitempty`); `RunnerDialStore.DependentsOf(id uint32) []uint32`; `OwnerOfCandidate(text string, via uint32)` (the duplicate key is `(via, text)`); `removeDialsOfKey` also removes, transitively, records whose via is a removed record, returning all ids.

- [ ] **Step 1: tests first** (names state the behaviour): store round trip with/without `via_record` and an old file reading 0; add with an unknown via → `ViaRecordNotFound`; with a via that itself has a via → `ViaRecordHasVia`; a via candidate that is a URL, a host name or has no literal address → `ViaRecordInvalidCandidates`; a via candidate **not** checked against the server's `DialLegs`; the same candidate text allowed under two different vias and refused twice under one; `rm` of a depended-on record answers `in_use`-style refusal listing the dependents (add a status or reuse the response's text field as the schema allows — decide in Task 1 and keep it consistent) and succeeds after the dependents are gone; `removeDialsOfKey` cascades and returns every id. Run: FAIL.
- [ ] **Step 2:** implement in the two files; keep the direct path's code byte-for-byte where possible.
- [ ] **Step 3:** `make test` for `./server/...` via the Makefile's per-package form; expected PASS. Commit.

### Task 3: the dial manager reaches its target through the relay

**Files:** Modify `server/dial_runner_handler.go`, `server/runner_dialer.go`, `server/server.go` (the handler the manager's dialer builds, `dialWithOrigin`), `server/registry.go` (`SetLink`); Test `server/dial_runner_handler_test.go`, `server/runner_dialer_test.go`, `server/registry_test.go`.

**Interfaces:**
- Consumes: Task 2's `ViaRecord`.
- Produces: `(*DialRunnerHandler).HandleWithViaOrigin(ctx, target protocol.ConnID, via protocol.RunnerID, origin *DialOrigin) protocol.DialRunnerResponse` (sets `origin.Via`; `HandleWithVia` calls it with a fresh origin and is otherwise unchanged); the dial manager's handler has `ResolveVia` and `ViaSendEstablishRelay` wired; `dialManager` keeps a mutex per relay identity around relay setup; `adoptOrYield` and `RecordsPointingAt` compare `entry.ViaDialAddr` (and the key) for an entry with `Via != nil`; `Registry.SetLink` rewrites `LinkVia` with `Link`.

- [ ] **Step 1: tests first**: (a) with a fake registry and fake relay hooks, a via record's loop with no runner on the relay record shows state `waiting` with a text naming the relay record, then registers through it when one appears; (b) a runner whose key is not the record's is refused through the relay and the record's `OnRefused` fires (the new guarantee); (c) the relayed connection closing fires `OnClosed` and the loop waits again; (d) a new relay identity on the same relay record works; (e) two via records through one relay, started together, both register (assert the second request does not supersede the first); (f) a target already registered through the relay is adopted after the loop restarts, and its tasks are not ended; (g) `RecordsPointingAt` finds a relayed entry for `runner kick`; (h) `SetLink` clears `LinkVia`; (i) negative control: with the via ignored the same scenario dials directly and fails; (j) all existing dial manager tests pass unchanged. Run: FAIL.
- [ ] **Step 2:** implement; the via branch lives in `attempt` behind `rec.ViaRecord != 0` and must not alter the direct path.
- [ ] **Step 3:** run the server package tests through `make test`'s server target; expected PASS (a known flaky family exists in `server`; rerun a package once before concluding). Commit.

### Task 4: the display

**Files:** Modify `cli/runner_dials.go`, `cli/list.go`, `tui/detail.go`, the runner row in `webui/static/` (`main.js` and `next/manage/runners.js`), `cmd/harness-webui-wasm/main.go` as the snapshot conversion needs; Test the `cli` and `tui` display tests and the webui `admin_test.mjs`.

- [ ] **Step 1: tests first**: `runner dial ls` rows show the via record's id and, while waiting for it, say so; `ls` and `ls --json` rows for a relayed record's runner read `link=dial:<record>` and carry the relay (`via-record` or the existing `link_via`), the clients' "only when `Link == Via`" rule is "when set" (cli/runner_dials.go:71,85, tui/detail.go:366); a one-shot `--via` row is unchanged. Run: FAIL.
- [ ] **Step 2:** implement on all three UIs; screenshot the WebUI row and the TUI detail for the report (UI screenshots are deliverables: keep them, give the path).
- [ ] **Step 3:** `make test` (js-test included); commit.

### Task 5: the input (`--via-record`) on every surface

**Files:** Modify `cli/verb/table.go` (the `runner dial add` row), `cli/runner_dials.go` (`RunnerDialAddAction`), `tui/runner_keys_modal.go`, `webui/index.html` and `webui/static/` (the runner-keys modal and `runnerDialAdd`), `cmd/harness-webui-wasm/main.go`; Test `cli/verb` invariants, `cli/runner_dials_test.go`, `tui` modal tests, webui tests.

**Interfaces:** flag `via-record` (string: 8 hex record id, as `runner dial ls` prints), per-path meaning stated in its help; the modal forms get a **select of the existing direct records** (the form decomposes into controls the surface already has, not a typed id).

- [ ] **Step 1: walk `surface-parity-checklist` items 1–39** and write a verdict (`done` / `n/a` + reason / `omitted` + reason) for each into the task's ledger line and the final report.
- [ ] **Step 2: tests first** for the verb's flag parse on the CLI, the TUI command line and the WebUI command input (one declaration, `TestNoHandWrittenVerbFlagSetsRemain` stays green), the action's request carrying `ViaRecord`, a bad id refused before sending, the modal forms sending it, and the status texts for the three new statuses. Run: FAIL.
- [ ] **Step 3:** implement; drive the real command once on each of the three UIs (CLI in a terminal, TUI in a dummy PTY, WebUI with Playwright) against `scripts/dummy-harness.sh`.
- [ ] **Step 4:** `make test`; commit.

### Task 6: documents, the skill, a live check, landing

**Files:** Modify `docs/operations.md` (dial records and relays), `docs/superpowers/specs/2026-11-04-persistent-reverse-dial-and-runner-kick-design.md` (an amendment noting D18's reversal and where), `runner/agentskills/*` where `runner dial` is described with both mirrors (`.claude/skills/`, `.agents/skills/`: `TestMirrorsMatchEmbeddedSkills`), `scripts/kvm-runner/README.md` (the registration section now names the lasting form that works without a router rule).

- [ ] **Step 1:** write them; read each prose file in full before editing it.
- [ ] **Step 2: live, with the dummy harness**: three runners (a listening relay with a dial record, a listening target, a control); `runner dial add --via-record`; the target registers; restart the relay runner (new identity) and watch the target return by itself; restart the server and see both come back; unenrol the relay's key and see the dependent listed and removed. Then once on the real fleet with a registered listening relay runner and a guest's runner (the operator runs the `runner dial add`; the operator restarts the daemons — a server restart is needed, runners are not touched).
- [ ] **Step 3:** `make test` (exit 0), commit, `scripts/land.py`; report the named daemon restart: the **server** (holds and re-adopts live tasks on a deliberate restart).
