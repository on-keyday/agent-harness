# runner_admin by scope, and a host-name grant condition — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A credential that rents a runner for its own task reaches only that runner's dial records, and only destinations under names (and ports) its grant lists.

**Architecture:** `runner_admin` is read against the key a dial record is bound to, through a `gate.DialReach` that carries the bit's grant condition instead of failing closed on it. A third condition kind, `host_set` (names or domain suffixes, optional port spans), joins `action_set` and `port_range` in `authority`, the wire, the WAL and the three UIs. `server dial-runner` is left to global, unconditioned holders.

**Tech Stack:** Go (server, authority, cli, tui, wasm), `.bgn` + `make protoregen`, plain JS + Preact/htm (WebUI), Python (`scripts/verify_authz`).

**Spec:** `docs/superpowers/specs/2026-12-21-runner-admin-scope-and-host-conditions-design.md` (decisions R1–R12). Its parent is `docs/superpowers/specs/2026-11-26-grant-conditions-and-bound-enrollment-design.md` (C1–C18); read the Problem section of both before Task 1.

## Global Constraints

- Before writing code, read `.claude/skills/implementation-pitfalls/SKILL.md` in full.
- `host_set` entries: at most 8; port spans: at most 8 (`authority.MaxConditionSpans`); entry text 1–254 bytes on the wire (`HostEntry.len :u8`).
- Canonical host (R6): ASCII only; lower-cased; one trailing `.` removed; labels 1–63 bytes of `[a-z0-9-]`, not starting or ending with `-`; whole name ≤ 253 bytes. A suffix entry is the same with one leading `.`. Anything else is refused, never coerced.
- An IP literal host (v4 or v6) is outside every `host_set` (R4); an entry that parses as an IP is refused at write.
- A URL candidate with no port is port 80 (`ws`) / 443 (`wss`).
- Out of reach answers as unknown (`key_not_found`, `not_found`, omitted from `ls`); `duplicate_candidate` and `via_record_in_use` stay as they are (R11).
- Wire changes are appended values/arms only; no runner-decoded format changes. Run `scripts/wire-skew-check.sh` before landing.
- Go verification: `make test-remote` (the Go part runs on the remote test host); locally only `make js-test scripts-test authz-test`. Never `make test` whole on this workstation.
- Stage by explicit path. The spec commit lands together with this code, not before.

## Review Focus

1. **A conditioned `runner_admin` must never read as unconditioned on any path** — a gate that calls `RunnerReach`/`ActionSet` for `runner_admin` now gets nothing (C7) and must go through `DialReach`; grep every `Capability_RunnerAdmin` use. Test: Task 5 `TestDialRunnerRefusedToConditionedGlobal`.
2. **Case and trailing-dot spellings of one name** (`VM1.Runners.Example.COM.`) must match an entry written in lower case; a typo'd suffix (`badexample.com` vs `.example.com`) must not. Test: Task 1 `TestHostSetLabelBoundary`, `TestHostSetCanonicalCaseAndDot`.
3. **A URL candidate** (`wss://vm1.runners.example.com/harness`) is checked on its host and its default port, not skipped because it is not `transport:host:port-id`. Test: Task 3 `TestCandidateHostPortURLDefaultPort`, Task 5 `TestDialAddURLUnderCondition`.
4. **Listing must not leak another holder's record through its last error** — a scoped `dial ls` returns only rows in reach. Test: Task 5 `TestDialListOnlyReachable`.
5. **A granter with port spans delegating to a child with none** must be refused (wider), and the TUI/WebUI must not build such a child silently. Test: Task 1 `TestHostSetContainsSpans`, Task 7 `TestPickerHostsConditionRoundTrip`.

---

### Task 1: `host_set` on the wire and in `authority`

**Files:**
- Modify: `runner/protocol/message.bgn` (beside `PortRangeCondition`, ~6207-6240; `RunnerDialStatus` ~4263) and regenerate (`make protoregen`)
- Modify: `authority/condition.go`
- Create: `authority/host.go`
- Test: `authority/condition_test.go`, `authority/host_test.go`

**Interfaces:**
- Produces (wire): `ConditionKind_HostSet = 3`; `HostEntry{Len u8, Bytes}`; `HostSetCondition{Entries []HostEntry, Spans []PortSpan}` with `GrantCondition.HostSet()` / `SetHostSet`; `RunnerDialStatus_OutsideCondition` appended after `via_record_in_use`.
- Produces (Go): `func CanonicalHost(s string) (string, error)` (exact name); `func CanonicalHostEntry(s string) (string, error)` (exact or `.suffix`; refuses an IP); `Condition.Hosts []string`; `Object.Host string`; `func NewCondition(kind protocol.ConditionKind, actions [][16]byte, spans []PortSpan, hosts []string) (*Condition, error)`; `ApplicableBits(ConditionKind_HostSet) == Capability_RunnerAdmin`.

- [ ] **Step 1: Write the failing tests** in `authority/host_test.go` and `authority/condition_test.go`:
  - `TestCanonicalHost`: `"VM1.Example.COM."` → `"vm1.example.com"`; refused: `""`, `"a..b"`, `"-a.com"`, `"a-.com"`, a 64-byte label, a 254-byte name, `"é.com"`, `"a_b.com"`.
  - `TestCanonicalHostEntryRefusesIP`: `"10.0.0.1"`, `"::1"`, `"[::1]"` refused; `".Example.com"` → `".example.com"`.
  - `TestHostSetLabelBoundary`: entries `{".example.com"}` admit `a.example.com`, `b.a.example.com`; refuse `example.com`, `badexample.com`.
  - `TestHostSetCanonicalCaseAndDot`: object host is canonicalised by the caller (Task 5); here `Allows` with `Host: "vm1.example.com"` against entry `"vm1.example.com"` is true, `"vm2.example.com"` false.
  - `TestHostSetPorts`: spans `{8540-8541}` admit port 8540, refuse 22; no spans admit 22.
  - `TestHostSetContainsSpans`: c(`.example.com`, 8540-8541) contains d(`vm1.example.com`, 8540); does not contain d(`vm1.example.com`, no spans); c(no spans) contains d(spans).
  - `TestHostSetContainsSuffix`: `.example.com` contains `.a.example.com` and `x.example.com`; `x.example.com` does not contain `.example.com`.
  - `TestHostSetIntersect`: `{.example.com}` ∩ `{.a.example.com, y.other}` = `{.a.example.com}`; spans 8540-8545 ∩ 8544-9000 = 8544-8545; disjoint spans on both sides admit nothing.
  - `TestHostSetLabelRoundTrip`: `Label()` = `"hosts:.example.com,vm1.other;ports:8540-8541"`, and without spans `"hosts:.example.com"`.
  - `TestHostSetWireRoundTrip`: `ToWire(Capability_RunnerAdmin)` then `ConditionFromWire` equals the original; `ConditionFromWire` of a `host_set` on `exec_run` is refused ("does not apply").
  - `TestHostSetLimits`: 9 entries refused; 9 spans refused.

- [ ] **Step 2: Run** `go test ./authority/ -run 'Host|Canonical'` — Expected: FAIL (undefined).

- [ ] **Step 3: Wire.** In `message.bgn` append `host_set = 3, "host_set"` to `ConditionKind`, the two formats exactly as the spec's § Condition shows, the `GrantCondition` arm `ConditionKind.host_set => host_set :HostSetCondition`, and `outside_condition = "outside_condition"` at the end of `RunnerDialStatus` with the comment `# add: a candidate's host or port is outside the caller's runner_admin condition`. Run `make protoregen ARGS='runner/protocol/message.bgn'`; `go build ./...` must pass.

- [ ] **Step 4: Implement** `authority/host.go` (`CanonicalHost`, `CanonicalHostEntry`; IP detection with `net.ParseIP` on the text with surrounding `[]` stripped) and extend `authority/condition.go`: `NewCondition` gains `hosts` (canonicalise each through `CanonicalHostEntry`, sort, dedupe; spans merged as for `port_range`); `check` enforces 8 entries / 8 spans; `Allows` / `Contains` / `Intersect` / `Clone` / `key` / `Label` per the spec's § Condition; `ConditionFromWire` / `ToWire` / `ApplicableBits` for the new kind. Update the two other `NewCondition` callers (`ConditionFromWire`, `server/scope.go:107`) to pass `nil` for now (Task 2 fills the WAL one).

- [ ] **Step 5: Run** `go test ./authority/` — Expected: PASS (old condition tests included).

- [ ] **Step 6: Commit** `runner/protocol/message.bgn`, the generated `runner/protocol/*.go` it changed, `authority/host.go`, `authority/host_test.go`, `authority/condition.go`, `authority/condition_test.go`, `server/scope.go` — message `authority, protocol: host_set grant condition (R3-R7)`.

### Task 2: `host_set` in the WAL

**Files:**
- Modify: `server/wal.go:43-47`, `server/scope.go:71-112`
- Test: `server/scope_test.go` (or the file holding `conditionFromWAL` tests: `grep -ln conditionFromWAL server/*_test.go`)

**Interfaces:**
- Consumes: Task 1 `NewCondition(..., hosts)`, `Condition.Hosts`.
- Produces: `WALCondition.Hosts []string \`json:"hosts,omitempty"\``; spans reuse `WALCondition.Spans`.

- [ ] **Step 1: Write the failing tests:** `TestWALConditionHostSetRoundTrip` (a `host_set` with entries and spans → `conditionToWAL` → JSON → `conditionFromWAL` → `Equal`); `TestWALConditionUnknownKindReachesNothing` (JSON `{"kind":3,"hosts":["bad host"]}` → kind 0).
- [ ] **Step 2: Run** `go test ./server/ -run WALCondition` — FAIL.
- [ ] **Step 3: Implement** `Hosts` in both directions.
- [ ] **Step 4: Run** the same — PASS.
- [ ] **Step 5: Commit** — `server: host_set conditions in the WAL`.

### Task 3: A candidate's host and port

**Files:**
- Modify: `connauth/candidate.go`
- Test: `connauth/candidate_test.go`

**Interfaces:**
- Produces: `func CandidateHostPort(text string) (host string, port uint16, literal bool, err error)` — `host` raw (not canonicalised), `literal` true when the host is an IP address.

- [ ] **Step 1: Write the failing tests:** `TestCandidateHostPortLiteral` (`ws:127.0.0.1:8540-*` → `127.0.0.1`, 8540, literal; `udp:[::1]:8541-*` → literal); `TestCandidateHostPortName` (`ws:VM1.example.com:8540-*` → `VM1.example.com`, 8540, not literal); `TestCandidateHostPortURLDefaultPort` (`wss://vm1.example.com/h` → 443; `ws://vm1.example.com/h` → 80; `wss://vm1.example.com:9443/h` → 9443; `wss://10.0.0.1/h` → literal).
- [ ] **Step 2: Run** `go test ./connauth/ -run CandidateHostPort` — FAIL.
- [ ] **Step 3: Implement** with the same cuts `ParseCandidate` uses (transport at the first `:`, id after the last `-`, `net.SplitHostPort`), and `transport.ParseWebSocketTarget(...).URL()` for URLs.
- [ ] **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** — `connauth: CandidateHostPort`.

### Task 4: `gate.DialReach`

**Files:**
- Modify: `server/gate/read.go` (beside `RunnerReach`, ~118-152); add the new function to `server/gate/callers.go` if that guard lists constructors (`grep -n RunnerReach server/gate/callers.go`)
- Test: `server/gate/read_test.go` (or the gate test file covering `RunnerReach`)

**Interfaces:**
- Consumes: `Principal.ConditionedActionSet` (`server/gate/principal.go:91`).
- Produces:
  ```go
  type DialReach struct { /* reach over bindings + the runner_admin condition */ }
  func (p Principal) DialReach() DialReach
  func (d DialReach) Covers(bound []protocol.TaskID) bool        // RunnerReach.Covers, condition ignored
  func (d DialReach) Admits(obj authority.Object) bool           // cond.Allows; true when unconditioned
  func (d DialReach) Conditioned() bool
  func (d DialReach) Unrestricted() bool                          // global action set and no condition (R9)
  ```

- [ ] **Step 1: Write the failing tests:** operator → `Unrestricted`; subtree holder → `Covers` its child's binding, not an unbound key, not `Unrestricted`; global holder with a `host_set` → `Covers(nil)` true, `Conditioned` true, `Unrestricted` false, `Admits` per the condition; non-holder → covers nothing.
- [ ] **Step 2: Run** `go test ./server/gate/ -run DialReach` — FAIL.
- [ ] **Step 3: Implement** on `ConditionedActionSet(protocol.Capability_RunnerAdmin, p.f.Children())`, not `ActionSet` (which fails closed on a condition).
- [ ] **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** — `gate: DialReach, runner_admin's reach with its condition`.

### Task 5: Dial verbs through `DialReach` (R1, R9–R11)

**Files:**
- Modify: `server/runner_dial_handler.go`, `server/read_access.go:592-597` (`runnerKeyForDial`), `server/task_handler.go:1459-1517, 1579-1608` (pass `c.Principal` to list/remove; R9 in `serveDialRunner`), `cli/verb/caps.go:181-182, 558`, `server/scope_percap_completeness_test.go:142-145`
- Create: `server/runner_dial_scope_test.go`

**Interfaces:**
- Consumes: Task 3 `connauth.CandidateHostPort`, Task 1 `authority.CanonicalHost`, Task 4 `DialReach`, `RunnerKeyStore.Lookup` / `ResolveIn`.
- Produces (server, unexported): `func (h *TaskHandler) recordInReach(d gate.DialReach, rec RunnerDialRecord) bool` — key's binding covered AND, when conditioned, every candidate admitted; `func candidateObject(text string) (authority.Object, bool)` — false for an IP literal or an unparsable host.

- [ ] **Step 1: Write the failing tests** in `server/runner_dial_scope_test.go`, using `newDialVerbFixture`, `dialAdd`, `dialAddVia`, `dialList`, `dialRemove` (`server/runner_dial_handler_test.go`) and `scopedEnroller`'s pattern (`server/runner_keys_scope_test.go:19`) for a `runner_admin` holder:
  - `TestDialAddScopedToBoundKey`: holder `ids:[T]`; add on a key bound to T → ok; on a key bound to U → `key_not_found`; on an unbound key → `key_not_found`; global holder → ok on unbound.
  - `TestDialAddViaNeedsRelayInReach`: relay record on a key bound to U, caller scoped to T → `via_record_not_found`.
  - `TestDialAddUnderHostCondition`: global + `hosts:.example.com;ports:8540-8541`: `ws:vm1.example.com:8540-*` ok; `ws:VM1.Example.COM.:8540-*` ok; `ws:vm1.other.com:8540-*` → `outside_condition`; `ws:vm1.example.com:22-*` → `outside_condition`; `ws:127.0.0.1:8540-*` → `outside_condition`; a via record → `outside_condition`. Nothing stored for the refusals.
  - `TestDialAddURLUnderCondition`: `wss://vm1.example.com/h` → `outside_condition` (443 not in spans); with spans `443` → ok.
  - `TestDialListOnlyReachable`: two records (T's key, unbound key); scoped caller lists one; conditioned global caller lists only records whose every candidate is admitted.
  - `TestDialRemoveOutOfReachIsNotFound`: scoped caller removing the unbound key's record → `not_found`, record still present.
  - `TestDialRunnerRefusedToConditionedGlobal` and `TestDialRunnerRefusedToScoped`: `TaskControlKind_DialRunner` answers `PermissionDenied` naming `runner_admin`; operator is unaffected (existing dial-runner tests).
- [ ] **Step 2: Run** `go test ./server/ -run 'Dial(Add|List|Remove|Runner).*(Scope|Condition|Reach|Refused|NotFound)'` — FAIL.
- [ ] **Step 3: Implement.** `runnerKeyForDial(d, prefix)` → `RunnerKeys.ResolveIn(prefix, func(rec) bool { return d.Covers(rec.Bound) })`. In `runnerDialAdd`: after canonicalising candidates, when `d.Conditioned()`: a `ViaRecord != 0` → `outside_condition`; each candidate through `candidateObject` + `d.Admits` → `outside_condition` on the first miss; the relay record (when given) must satisfy `recordInReach` else `via_record_not_found`. `handleRunnerDialList(conn, requestID, p)` filters `h.Dials.States()` rows by `recordInReach` (look the key up with `RunnerKeys.Lookup`; a row whose key is no longer enrolled is out of reach unless `Unrestricted`). `handleRunnerDialRemove(conn, requestID, p, r)` answers `not_found` unless `recordInReach`. `serveDialRunner`: unless `c.Principal.DialReach().Unrestricted()`, `h.denyTaskControl(conn, protocol.TaskControlKind_DialRunner, requestID, protocol.Capability_RunnerAdmin)` and return. In `caps.go` drop `scope: ScopeNone` from `RunnerAdmin` (keep `TierStrong`) and rewrite the description to name the scope reading (the key's binding; unbound and `server dial-runner` need global) and `hosts:`. In the completeness test replace the entry with `{kind: capResolvedVia, via: "DialReach"}` following the `RunnerEnroll` line beside it.
- [ ] **Step 4: Run** the Step 2 command, then `go test ./server/ -run 'RunnerDial|DialRunner|Scope|Completeness'` and `go test ./cli/verb/` — PASS.
- [ ] **Step 5: Commit** — `server: runner_admin is scoped by the dial record's key, and conditioned by host_set (R1, R9-R11)`.

### Task 6: CLI grammar and result text

**Files:**
- Modify: `cli/verb/grant_condition.go`, `cli/runner_dials.go:333-370` (`FormatRunnerDialAdd`)
- Test: `cli/verb/grant_condition_test.go`, `cli/runner_dials_test.go`

**Interfaces:**
- Consumes: Task 1.
- Produces: `--grant-condition CAPS=hosts:<entry>[,…][;ports:<p>[-<q>][,…]]`; `GrantConditionHelp` names it (`runner_admin`).

- [ ] **Step 1: Write the failing tests:** `TestParseGrantConditionHosts` (`runner_admin=hosts:.Example.com,vm1.other;ports:8540-8541` → kind `HostSet`, entries canonical, spans 8540-8541; the `ConditionsLabel` spelling `runner_admin:hosts:…` parses to the same; refused: `exec_run=hosts:a.com`, `runner_admin=hosts:10.0.0.1`, `runner_admin=hosts:a.com;ports:0`, `runner_admin=hosts:`); `TestFormatRunnerDialAddOutsideCondition` (text names the caller's `runner_admin` condition and suggests `whoami`; `ok` false).
- [ ] **Step 2: Run** `go test ./cli/verb/ ./cli/ -run 'Hosts|OutsideCondition'` — FAIL.
- [ ] **Step 3: Implement** the `hosts` arm (split the body on the first `;ports:`; reuse the port parsing of the `ports` arm) and the status text `runner dial add: refused: a candidate is outside your runner_admin condition (harness-cli whoami shows it)`.
- [ ] **Step 4: Run** — PASS; `make wasm-check` passes.
- [ ] **Step 5: Commit** — `cli: --grant-condition hosts:, and the outside_condition answer`.

### Task 7: TUI authority picker

**Files:**
- Modify: `tui/authoritypicker_overrides.go` (`condKind` ~49, `newPickerOverride` ~60, `condition` ~108, row render ~424, the row-kind enum beside `rowOvPorts`)
- Test: `tui/authoritypicker_overrides_test.go` (or the picker's existing test file)

**Interfaces:**
- Consumes: Task 6 grammar via `verb.ParseGrantCondition`.
- Produces: `condKind(caps) == "hosts"` for exactly `Capability_RunnerAdmin`; a text field holding the text after `hosts:` (including any `;ports:…`).

- [ ] **Step 1: Write the failing test** `TestPickerHostsConditionRoundTrip`: an override for `runner_admin` with a `host_set` body loads into the field as `.example.com;ports:8540-8541`, `condition()` returns an equal body, a malformed field returns an error, and an empty field returns nil (unconditioned).
- [ ] **Step 2: Run** `go test ./tui/ -run PickerHosts` — FAIL.
- [ ] **Step 3: Implement** a `hosts string` field mirroring `ports`, with the hint `(name, .domain, ;ports:…)`.
- [ ] **Step 4: Run** — PASS.
- [ ] **Step 5: Live check** in a dummy PTY per `dummy-harness` § Driving harness-tui: open the picker on a task holding `runner_admin`, type a `hosts:` condition, apply, and read it back in the task detail.
- [ ] **Step 6: Commit** — `tui: hosts: condition in the authority picker`.

### Task 8: WebUI (both pages)

**Files:**
- Modify: `webui/static/task_models.js:143-148` (`conditionKindForCaps`), `webui/static/main.js:6170-6235` (condition input per kind), `webui/static/next/manage/authority.js:186-189`, `webui/static/next/manage/approve_scope.js:58-60`
- Test: the JS tests `make js-test` runs for `task_models.js` and `next/manage/caps_model.js` (`grep -rln conditionKindForCaps webui/ --include=*.test.*`)

**Interfaces:**
- Consumes: Task 6 grammar (the wasm bridge parses through `verb.ParseGrantConditionList`, `cmd/harness-webui-wasm/main.go:747`; no Go change there).
- Produces: `conditionKindForCaps(["runner_admin"]) === "hosts"`.

- [ ] **Step 1: Write the failing test:** `conditionKindForCaps(["runner_admin"])` is `"hosts"`; `["runner_admin","forward_local"]` is `""`.
- [ ] **Step 2: Run** `make js-test` — FAIL.
- [ ] **Step 3: Implement** the kind, and in all three inputs a `hosts` variant: placeholder `hosts:.runners.example.com;ports:8540-8541`, title `この絞り込みの runner_admin が dial record に書ける接続先 (名前か .ドメイン、;ports: は任意)`.
- [ ] **Step 4: Run** `make js-test` — PASS.
- [ ] **Step 5: Live check** with Playwright against a `--known-psk` dummy: set a `hosts:` condition on a spawn in each page and read it back in the task sheet.
- [ ] **Step 6: Commit** — `webui: hosts: condition on runner_admin overrides`.

### Task 9: verify_authz and the finish

**Files:**
- Modify: `scripts/verify_authz/cases.py` (the `runner-scope` group), `scripts/verify_authz/README.md`

- [ ] **Step 1: Flip the pins.** `runner-scope/dial-ls-unscoped`, `dial-add-unbound-key-unscoped`, `dial-rm-operator-record-unscoped` become `-refused` cases (the operator's record absent from `ls`; `key_not_found`; `not_found`), each beside the allowed case on the credential's own key.
- [ ] **Step 2: Add host cases** with a second credential issued `--scope subtree --scope-for runner_admin=subtree --grant-condition 'runner_admin=hosts:localhost;ports:<port>'`: add `ws:localhost:<port>-*` allowed; `ws:127.0.0.1:<port>-*`, `ws:localhost:<port+1>-*` and `ws:other.invalid:<port>-*` refused with `outside_condition`. Run the rental (`rent-*`) through `ws:localhost:<port>-*` so it passes under the condition end to end. `localhost` may resolve to `::1` before `127.0.0.1`; start that listener on `--listen :<port>` (unspecified host, both stacks; `cmd/agent-runner/main.go:168` allows it) rather than `127.0.0.1:<port>`.
- [ ] **Step 3: Run** `python3 scripts/verify_authz/run_current.py --sections runner-scope` — PASS. **Negative control:** make `DialReach.Admits` return true, rebuild, rerun: the `outside_condition` cases fail; restore. Make `runnerKeyForDial` ignore `Covers`: `dial-add-unbound-key-refused` fails; restore.
- [ ] **Step 4: Update** the README bullet for `runner-scope` (the pins became refusals; the host cases; the negative control and its date).
- [ ] **Step 5: Whole checks:** `make js-test scripts-test authz-test` locally; `make test-remote`; `scripts/wire-skew-check.sh`; walk `surface-parity-checklist` items 1–39 for the `hosts:` input, its display, and the `outside_condition` text.
- [ ] **Step 6: R12, before landing.** Ask the operator to run `harness-cli ls --json --finished all` and list every task whose `scope_by_cap` holds `runner_admin` not `global`; they re-grant by hand. Do not land until they answer.
- [ ] **Step 7: Commit** the verify_authz change, then land the branch (spec, R7 amendment, plan, code) with `scripts/land.py`. Restart: the server only (no runner-decoded format changed); a browser reload for the WebUI.
