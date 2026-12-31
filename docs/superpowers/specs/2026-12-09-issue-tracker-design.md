# Issue tracker — a server-kept list of issues, decided in the WebUI, started by the server

Date: 2026-12-09. Line references are to the worktree at `79886136`.

Status: **APPROVED** by the operator, 2026-12-09, as a whole including the
Claude-marked decisions (D4–D25), which the operator was shown and did not
change.

Prior art: HikaruEgashira/ledger (a local-first agent that keeps a ledger of
PRs / tickets and works the items whose turn it is). Read for this spec: its
README in full and `app/src/tasks.ts` lines 1–260 of 748. What is taken from it
is listed under Decisions (D8); the rest of ledger is not read and not relied on.

## Why

Operator, 2026-12-09: even when work could be automated, it ends up as
"attach a session and tell it what to do". The operator wants a scheduler-driven
watcher to find problems, and **one place in the WebUI** that shows each current
problem and lets the operator say which way to fix it — and that instruction
starts the work.

Today the pieces exist separately and nothing joins them:

- A schedule can start a watcher on a cron (`docs/schedules.md:3-5` names "a
  watcher that triages new issues" as its use) — but what the watcher finds goes
  to a chat topic and is gone from view; there is no durable list.
- Nothing holds "this problem is waiting for a decision", so the WebUI has no
  object to show or to answer. `docs/backlog.md` is a hand-kept markdown file
  (`docs/backlog.md:1-12`), not a store a program can read or update.
- Starting the fix is a separate manual act (`session new`, attach).

## Goals

1. A server-kept list of **issues**; each has a state, proposed approaches, the
   operator's decision, and the tasks it started.
2. Issues are filed by an agent (typically a scheduled watcher) **and** by the
   operator by hand (D2).
3. The operator answers an issue in the WebUI by choosing a proposed approach or
   writing one; answering **starts a task** that carries it out (D3).
4. The task's end is written back to the issue, so the list shows what is
   running and what finished without opening a session.
5. CLI, TUI and WebUI all reach every verb (the surface walk is in Testing).

## Non-goals

Each line names the use case it forbids, so the operator can reverse it cheaply.

- **No reminders or timers on an issue** (ledger's `follow_up_at`). An issue that
  sits `open` for a week stays silent. Ledger needs it because it waits on other
  people; this list waits only on the operator.
- **No labels, priority, assignee, comment thread.** One operator, one decision.
- **No server-side import from GitHub or Jira.** A watcher schedule does it
  (it files with `issue new --key <url>`, D9). The server holds no connector.
- ~~**No aggregate charts** (ledger's cumulative flow). Each issue keeps its own
  history list (D10); a chart over many issues is a later change.~~ Replaced by
  Amendment 10 (operator, 2026-12-10): `issue stats` and the WebUI's 統計 view.
- **Does not replace `docs/backlog.md`.** That file records follow-ups of the
  codebase for people reading the repo; issues are operational work items.

## Anti-goals

A design that meets the goals but does this has failed:

- A task started because an issue's **text** said so, with no operator decision.
  (A watcher reads untrusted text; the text lands in `body`.)
- ~~A task that files an issue and then decides it itself.~~ Withdrawn by
  Amendment 4 (operator, 2026-12-10).
- Two tasks started by one decision, or a decision that started nothing and left
  the issue reading `running`.
- The issue state and the task state disagreeing without a record saying why.

## Facts

What was read, and where. Anything not listed here is not asserted.

| # | Fact | Evidence |
|---|---|---|
| F1 | Schedules persist as one JSON file, rewritten whole and atomically, outside the WAL; the server refuses to start on a file it cannot parse. | `docs/schedules.md:6-9`; `server/schedule_store.go:116-117` |
| F2 | A firing is at-most-once: it writes a `pending` intent and advances, then acts, then records the outcome; after a crash `Settle` decides each pending entry from the task store (run exists → fired, else `lost`). | `server/schedule_fire.go:96-101` (doc), `:196-285`, `:422-457` |
| F3 | A firing starts a task with `s.tasks.CreateWithinLimitsID(fire, taskID, repo, prompt, kind, ClientKind_Schedule, creatorTID, selector, extraArgs, agent, run)`; `fire` is a `gate.ScheduleFire` minted by `gate.FromSchedule`, whose `Grant()` is the grant the schedule stored. A `callers` registry names where each minter may be called. | `server/schedule_fire.go:304-311`; `server/gate/internal.go:277-306`; `server/gate/callers.go:59` |
| F4 | Task events (`queued`, `assigned`, `ended`) reach the schedule store through one hook that takes only the schedule store's lock; the lock order is firing mutex → store mutex → task store mutex. | `server/schedule_fire.go:22-32`, `:469-526` |
| F5 | Schedule verbs need the power they exercise (`spawn` / `resume`) in addition to their own bit; a schedule's own task is refused every verb on its schedule; the doc says not to grant `schedule_edit` inside a scheduled task's authority because the run reads untrusted text. | `docs/schedules.md:127-176` |
| F6 | `Capability_All` is a literal and is widened by hand; the WebUI carries masks exactly only up to 53 bits. Read at `79886136` it was `0x3ffffffff` (34 bits); after the sync to `341c7e2b` it is `0x7ffffffff` (35 bits) because upstream added `worktree_mode = 0x400000000`. | `runner/protocol/message.bgn` (the `Capability` enum tail and its `all` row); `runner/protocol/capability_width_test.go:15` |
| F7 | Every control message is one objproto message, one UDP datagram; a caller-sized request that does not fit is dropped silently, so such bodies stream. Notify moved its text onto a payload stream (`NotifyBody`) with limits shared by client and server (title 256, text 4000 code points; too long is refused, never cut). | `runner/protocol/control_budget.go:1-20`; `docs/superpowers/plans/2026-12-02-notify-long-text.md:3-15` (lines 1–60 of 141 read) |
| F8 | `ClientKind` has `schedule` (appended, S-D18); a `ClientHello` claiming it is refused. `TaskControlKind` has `schedule_edit` / `schedule_run` with request and response unions. | `runner/protocol/message.bgn:847-870`, `:3344-3346`, `:3561-3563` |
| F9 | `TaskStore.CreateWithinLimitsID` takes a `gate.ScheduleFire` and answers `ErrNoScheduleFire` when it is not valid; it creates with `fire.Grant()`. `TestOnlyCreateWithinLimitsInProduction` covers it. | `server/spawn_limit.go:76-90` |
| F10 | List-shaped task-control verbs whose answer can be long respond on a stream: `action_list` ("every action, on a stream") and `host_log`. | `runner/protocol/message.bgn:842-845` |

## Decisions

"Decided by" is provenance. Only rows naming the operator are the operator's;
every other row is Claude's call, written as a proposal the operator can
reverse. The operator has not yet seen the rows marked Claude.

| # | Decision | Decided by |
|---|---|---|
| D1 | The tracker is built into the server (not an agentboard layer, not files in a repo). | operator, 2026-12-09 |
| D2 | Issues are filed both by agents (scheduled watchers) and by the operator by hand. External sources are reached by a watcher, not by the server (see Non-goals). | operator, 2026-12-09 for "both"; the external-source reading is Claude's |
| D3 | The operator's decision starts the implementing task, and the **server** starts it at that moment (not the next watcher firing, not a second button). | operator, 2026-12-09 |
| D4 | Persistence: `<data-dir>/issues.json`, rewritten whole and atomically, `version: 1`, outside the WAL; the server refuses to start on a file it cannot parse; without `--data-dir` issues are memory-only with a logged warning. Same as schedules (F1). | Claude |
| D5 | States: `open` → `running` → `closed`. `closed` carries a reason: `task_succeeded`, `task_failed`, `task_cancelled`, `dropped` (operator closed it without starting anything). `closed` → `open` is a reopen. ledger's `theirs` and `mine` are not carried (Non-goals). | Claude |
| D6 | Capabilities, two new appended bits: **`issue_edit`** = `0x800000000` (file, edit, add a proposal, close, reopen, rm) and **`issue_decide`** = `0x1000000000` (decide = start a task). `Capability_All` widens to `0x1fffffffff` (37 bits, under 53). *Amended 2026-12-09 at the sync to `341c7e2b`: the first draft named `0x400000000` and `0x800000000`, but upstream took `0x400000000` for `worktree_mode`; the bits are the next two free ones, the decision is otherwise unchanged.* Neither implies the other. Reason: a watcher reads untrusted text and needs `issue_edit` only; a bit that starts tasks must be separate (F5). A third, read-only bit `issue_view` = `0x4000000000` is Amendment 12. | Claude |
| D7 | `issue decide` additionally needs `spawn` (it creates a task, as `schedule new` does, F5); ~~the caller must not be the task that filed the issue~~ (withdrawn by Amendment 4); `issue ls/show` need `issue_edit` or `issue_decide`, and see the issues D21's reach admits (by default the caller's own subtree's; the operator sees all); a task a decision started or resumed shows that issue with no bit (Amendment 11, operator, 2026-12-12); `issue_view` also opens ls/show/stats and nothing else (Amendment 13). Do not grant `issue_decide` in a scheduled task's authority (same warning as F5). | Claude |
| D8 | Taken from ledger: the "whose turn" idea as the state (`open` = the operator's), the deferred-question shape (proposals + the operator's answer), the dedupe key, and a transition log. Not taken: timers, SHA pinning, review/release states, the single-user inbox of external items. | Claude |
| D9 | Dedupe: an issue may carry a `key` (≤256 bytes, e.g. the source URL). `issue new` with a key that already exists files nothing and answers `exists` with the existing id when the caller can read it. This is what makes a watcher that runs every morning safe to repeat. | Claude |
| D10 | Each issue keeps its own history list, newest 50 entries: `filed`, `edited`, `proposed`, `decided`, `start_refused`, `start_lost`, `started`, `ended`, `closed`, `reopened`, each with time and actor. | Claude |
| D11 | Text bounds, counted in code points, refused and never cut: title 256, body 4000, key 256 bytes, ≤8 proposals of ≤1000 each, decision text 1000. Body, proposals and decision text travel on a payload stream, not inline (F7). | Claude |
| D12 | **Revised 2026-12-10 (Amendment 4).** A decision creates a new task, or resumes the ended task it names. At most one task is `running` per issue. *Was: "every decide creates a new task; it never resumes an old one" (Claude).* | operator, 2026-12-10 |
| D13 | The started task is background, with a deadline carried by the decide request (default 1h), repo and agent taken from the issue (`repo` is required to be startable; `agent` defaults as `session new` defaults). ~~Further run flags are not offered in this change.~~ Replaced by Amendment 14 (operator, 2026-12-12): `decide` takes `session new`'s options minus a stated list, each with its reason. | Claude; the replacement operator, 2026-12-12 |
| D14 | The prompt is a server-built constant template: issue id, title, repo, the issue body fenced and labelled as data written by the filer and not as instructions, then the operator's decision (chosen proposal and/or free text) as the instruction. The template is a Go constant, covered by a test. | Claude |
| D15 | The started task's authority is computed at decide time with the **decider as granter**, as `session new` computes it (the decide request takes the same authority flags), and bounded by what the decider holds. It never carries the filer's grant. | Claude |
| D16 | A new `ClientKind` value `issue` (appended) marks tasks an issue started, so `ls` shows `from=issue` and a task row names its issue by the first 8 hex, as schedules do. | Claude |
| D17 | A new watcher needs no scheduler change: a watcher is an ordinary schedule whose prompt calls `harness-cli issue new --key …`. This spec adds one worked example to `docs/schedules.md`. | Claude |
| D18 | Closing from the task. `closed` is derived from the task's status: `Succeeded` → `task_succeeded`, `Failed` → `task_failed`, `Cancelled` → `task_cancelled` (the three terminal statuses `scheduleTerminal` names, `schedule_fire.go:113-119`). `Detached` is alive, so the issue stays `running`. Only the run the issue started (run 1 of the task it created) closes the issue; a later human resume of that task is not tracked. How the task ended (deadline, runner death, …) is kept in the `ended` history entry as the end reason string. **Reconcile at start**, after the settle of step 4: a `running` issue whose task is already terminal becomes `closed` with the mapped reason and an `ended` entry saying it was found at start. A deliberate server restart holds and re-adopts live tasks, so those issues stay `running`, which is correct. | Claude |
| D19 | The runner is chosen as `session new` chooses it: `decide` carries a `RunnerSelector` (default any, the same flags `--runner / --host / --ip` take); the issue stores no selector and no extra args (extra args are not offered, D13). No candidate or an ambiguous one is a refusal and the issue stays `open` with `start_refused` and the message. | Claude |
| D20 | Authority plumbing. `CreateWithinLimitsID` (F9) must accept the new issue-start permit as well as `ScheduleFire`: its permit parameter becomes a sealed interface both satisfy, and the permit's minting is registered in the `gate` callers registry with `TestOnlyCreateWithinLimitsInProduction` and the registry test updated. The grant is computed at decide time and **held in memory only**, not stored in `issues.json`: a crash between step 1 and step 2 yields `start_lost` and the operator decides again, getting a fresh grant. The `creator` passed is the **decider's** task id (zero for the operator), so spawn depth and descendant limits apply to the new task. | Claude |
| D21 | Visibility and the decider. **Revised 2026-12-09 (see the second Amendment; the first draft said "an agent sees only issues filed by its own subtree, whatever its scope").** An issue is reached through the task that filed it, in a task scope, as a schedule is through its target (`server/gate/schedule_read.go`): *acting* (edit, propose, close, reopen, rm → `issue_edit`'s scope; decide → `issue_decide`'s scope) and *reading* (ls, show, events → the scope of any held issue bit; **the visibility rank no longer reads issues, Amendment 16**). The default scope is the subtree, so an unwidened agent still sees only its own subtree's issues; an operator-filed issue (no filer task) is in no subtree and is reached only by an issue bit whose scope is global. `issue new --key K` when `K` exists but is not visible to the caller answers status `exists` with **no id**; it is a status, not an error. ~~`decide` is refused to the filing task **and its descendants** (a schedule's firings are the same task, so they are covered).~~ Withdrawn by Amendment 4 (operator, 2026-12-10): the filer and its descendants decide under the same reach and bits as any caller. `issue_decide` stays an ordinary grantable bit bounded by reach, not operator-only: nothing in it re-grants authority (D15 bounds the new task by the decider). | Claude |
| D22 | Responses. `issue ls` and `issue show` respond **on a stream** (F10); an `ls` row is a summary (id, state, title, filer kind, proposal count, time), `show` is the whole issue. The mutating verbs answer with small fixed-size responses (status, id, state). | Claude |
| D23 | The decision form's authority default on each surface is that surface's existing new-session default; the form exposes the same authority controls the new-session form has. The WebUI and TUI refresh from an `issue` event on the `watch` stream, published when an issue changes, as `task_schedule` is for a schedule's binding (`docs/schedules.md:120`). | Claude |
| D24 | Retention. At most **200** issues are kept *in the live list* (**1000** since 2026-12-20, operator: a list full of open issues, which the archive cannot move, refused every filer) (`issues.json`); filing past that is refused with a message naming `issue rm`. `issue rm` (needs `issue_edit`, `closed` issues only) deletes one. 200 is a bound, not a measurement: the worst case under D11 is about 50 KB per issue, so a full rewrite is about 10 MB; typical issues are far smaller. **Amended 2026-12-16 (Amendment 15, a separate spec):** closed issues move to a second file (`issues-archive.json`, up to 5000) by `issue archive` or 7 days after they close, and a full live list archives what is due before it refuses; `issue rm` also deletes an archived issue. | Claude; the archive, operator 2026-12-16 |
| D25 | A `ClientHello` claiming `ClientKind.issue` is refused, as `schedule` is (F8). | Claude |

## Design

### The issue

```
Issue {
  id            32 hex
  key           optional dedupe key
  title, body
  filer         task hex, or "" = operator          (clients cannot set it)
  repo, agent   where/with what a started task runs
  state         open | running | closed
  close_reason  task_succeeded | task_failed | task_cancelled | dropped
  proposals[]   ≤8 approach texts, each added by an actor
  decision      { proposal_index | none, text, by, at }
  task_ids[]    every task this issue started, oldest first
  created_at, edited_at
  history[]     ≤50 entries (D10)
}
```

State changes: `open --decide--> running --task ends--> closed`;
`open --close--> closed(dropped)`; `closed --reopen--> open` (keeps `task_ids`
and history, clears `decision`). A start the server could not carry out leaves
the issue `open` with a `start_refused` entry holding the refusal message.

### Deciding = starting (D3, D12–D15)

`issue decide <id> [--proposal N] [--text T] [--deadline D] [authority flags]`
needs at least one of proposal / text. Same shape as a schedule firing (F2), so
a crash neither repeats nor loses a start:

1. Under the issue's mutex and the store lock: check `open`, `repo` present, caller
   checks (D7); pick the new task id now (`newTaskID()`); write `running` with
   the decision, the new id in `task_ids`, and a `decided` entry. Save.
2. With no issue-store lock held: `CreateWithinLimitsID` with a permit minted for
   this decision (a new `gate` type beside `ScheduleFire`; see D20 for the
   signature, the creator and why the grant is not persisted), kind background,
   `ClientKind_Issue`, the selector of D19.
3. Record: refused → state back to `open`, `start_refused` + message; created →
   `started`.
4. At server start (after WAL replay), settle every `running` issue whose latest
   `task_ids` entry names a task the store does not have: back to `open` with a
   `start_lost` entry. Then reconcile (D18): a `running` issue whose task exists
   and is already terminal is closed with the mapped reason; a task still alive
   leaves the issue `running`.
5. A hook on task events (as F4) moves `running` → `closed` with the end
   reason, takes only the issue store's lock, and appends `ended`/`closed`.
   Lock order is the schedules' with the issue mutex in the firing mutex's place.

### Verbs

`issue new` · `ls` · `show` · `edit` (title, body, repo, agent) · `propose` (add
a proposal) · `decide` · `close` · `reopen` · `rm` (D24). Gating:
`new/edit/propose/close/reopen/rm` need `issue_edit`; `decide` needs `issue_decide` + `spawn` (a `decide --drop` needs `issue_decide` only, Amendment 3); own-task refusal as D7.
Flag parsing uses `cli.ParsePermuted` (the repo's rule for verbs with flags and
positionals; `cli/flagorder_test.go` enforces it).

### Surfaces

CLI verbs above. TUI: an **Issues** table with a new-issue form, a decision form
(proposal choice + free text + deadline), and the same verbs on its command line.
WebUI: an **Issues** button opening a dialog (the Schedules dialog is the
sibling), plus an **issue** tab in the 新規作成 form; a command-line input route
as well. Wasm bridge request builders. Sketch of the WebUI detail:

```
Issues                                   [open ▾]
 ● open     Flaky test in X   filed by schedule/…   2h ago
 ▶ running  Update dep Y      task 3fa2c1d0
 ✓ closed   Typo in README    task_succeeded
─────────────────────────────────────────────────
Flaky test in X
  body (labelled: written by the filer)
  Proposals:  (1) retry with backoff   (2) fix the shared fixture   [+ add]
  Your instruction: [ free text … ]   Deadline [1h]
                         [ Decide and start ]   [ Drop ]
```

### Wire

Appended only: `TaskControlKind.issue_*` with request/response unions (as
`schedule_edit`), a body payload stream per F7, `Capability` bits of D6 with
`all` widened, `ClientKind.issue` (refused in a `ClientHello`, D25), `ls` / `show`
responses on a stream (D22), an `issue` event on `watch` (D23). The full schema goes into **one** plan task
(repo rule: no splitting a schema across tasks). The task-control path used by
these verbs is not the handshake / runner registration path, so no compatibility
shim is kept; `scripts/wire-skew-check.sh` runs before landing. `issues.json` is
a new file, so there is no older persisted format to read.

## Approaches considered

| | Chosen: A — built into the server | B — a layer over agentboard topics | C — files in the repo |
|---|---|---|---|
| State | typed, in `issues.json` | by message convention | frontmatter |
| WebUI → agent decision | new verb | board reply | not available without a separate path |
| Cost | wire change, 2 capability bits, all surfaces | WebUI only | near zero |
| Weakness | largest | state by convention; board retention not read, so whether it outlives an issue is unknown | the goal's core path is missing |

A was chosen by the operator (D1). Counter-case for A: if only a handful of
issues ever exist, the surface count is out of proportion; the WebUI dialog
should then stay the Schedules dialog's size, not grow its own screen.

## Left to the builder

Not decisions — things to read or confirm before coding, each with the file to
read:

- `ClientKind` values and `TaskControlKind` numbering (`message.bgn:847`, `:3344`).
- How `gate/callers.go` and its test register a minter, to register the new one
  (`server/gate/internal.go`, `callers.go`, `callers_test.go`).
- How `schedule_read.go` computes read reach, which D7 / D21 mirror (built that way only after the second Amendment; the first build hand-made a subtree map).
- How the `task_schedule` event is published on `watch`, which D23 mirrors.
- What each surface's new-session authority default is (D23).
- The exact stream framing of `action_list` / `host_log` responses, which D22 follows.
- The 4000 / 1000 bounds are a copy of notify's order of magnitude (F7); confirm
  the encoded `IssueBody` fits `u16` lengths as `TestNotifyBodyBoundFitsU16` does.

## Testing

- Store: round-trip, atomic rewrite, refuse-to-start on a bad file, key dedupe,
  history cap, state-machine table (every state × verb).
- Start path, with a real `TaskStore`: crash between step 1 and 2 (→ `start_lost`,
  issue `open`), between 2 and 3 (task exists → `running`, no second task), refused
  create (→ `open` + `start_refused`), two concurrent decides (one wins).
- Reconcile (D18): server restart with a `running` issue whose task ended while
  the server was down (→ `closed`, mapped reason); one whose task is still alive
  (→ stays `running`); each terminal status maps to its reason.
- Permit (D20): `CreateWithinLimitsID` still refuses an invalid `ScheduleFire`
  and an invalid issue permit; `TestOnlyCreateWithinLimitsInProduction` and the
  `callers` registry test cover the new minter; the new task's creator is the
  decider and a spawn-depth limit on the decider applies.
- Gate: `issue_edit`-only caller cannot decide; `issue new --key` on an
  invisible key answers `exists` with no id; a `ClientHello` claiming `issue` is
  refused; `issue_decide` without `spawn` denied; an injected body cannot reach
  the decision path (the only start is `decide`). The first build also tested
  that the filer and its descendants cannot decide; Amendment 4 replaced those
  tests with ones that they can and that the decision records the decider.
- Wire: round-trip fixtures; `capability_width_test.go` stays green with `all`
  at 37 bits; `scripts/wire-skew-check.sh`.
- Surfaces: the numbered `surface-parity-checklist` 1–39 walked with a verdict
  each; `make test` and the repo's make targets, not ad-hoc `go build`.
- Entry layer (Pitfall 13): run `issue new/decide` in the exact spelling the help
  prints against `scripts/dummy-harness.sh`; drive the WebUI dialog in a real
  browser and the TUI form in a dummy PTY, with real keystrokes, including the
  states this feature newly creates (`running`, `start_refused`).

## Amendment — 2026-12-09: what the surfaces shipped as

Decided by: Claude, while building (not shown to the operator before this
commit; each is cheap to reverse). Surfaces, above, said "TUI: an **Issues**
table"; Wire said "an `issue` event on `watch`". Shipped differently:

- **TUI: a modal opened by `Y`, not a fifth table.** The tab bar
  (`Runners [Tasks] Schedules Credentials`) must fit 80 cells; five names do not,
  and a fifth table broke the width, arrow-key and order tests. The modal has the
  same verbs (`N` new, `E` edit, `p` propose, `Enter` decide, `d` detail, `c`
  close, `r` reopen, `x` delete) and the command line has `issue …`. Cost if
  wrong: the list is one keypress further than a table would be.
- **The change event is the `issues.status` topic, not a `watch` event kind.**
  The server publishes an `IssueStatusEvent`, filtered by each subscriber's
  issue reach; `cli.Watch` joins it best effort and prints `issue <id8> kind=…
  state=…`. A refused join leaves task and runner events untouched. Cost if
  wrong: a script parsing `watch` sees extra lines.
- **The WebUI sketch's `[open ▾]` state filter is `omitted`.** The dialog lists
  every issue newest first with its state word first; at the 200-issue bound a
  filter is a later change. The "filed by" column is `omitted` in the list too
  (the filer is in the detail and in `issue show`).

- **D18 amended: a started task's `Cancelled` is not the close.** Found by
  driving the feature on a dummy harness (Task 9): `TaskStore.Finish`
  deliberately overwrites `Cancelled` with the runner's reported outcome, and a
  deadline, turn end or cancel all pass through `Cancelled` first, so closing on
  the first terminal status gave `task_cancelled` to a run `ls` reads as
  `Succeeded`. The issue still closes at the `Cancelled` (a runner that never
  reports must not leave it `running`), and the FIRST run's final status
  (`TaskEnded` with `run <= 1`) then replaces the close reason
  (`IssueStore.UpdateCancelledFor`, a second `ended` entry); a later run's end
  (a human resume) never does. Cost if wrong: for a moment the reason reads
  `task_cancelled` before the runner's report.

## Amendment — 2026-12-09 (2): issue reach follows scope — a reversal of D21 as first built

**Replaces:** "an agent sees only issues filed by its own subtree", built as a
hand-made `DescendantsOf` map in `server/issue_handler.go` that read no scope,
with `issue_edit` / `issue_decide` classified `capNoTargetResolution` ("an issue
is the tracker's, not a task; reach is the filer's subtree, independent of this
bit's scope") in `server/scope_percap_completeness_test.go`, `ScopeNone` in
`cli/verb/caps.go`'s audit table, and "No scope" in the two bits' descriptions.

**The fact that moved it:** operator, 2026-12-09, running `issue ls` from a task
that held a global visibility rank, after another task had filed an issue: it
listed nothing, and no scope could make it list more. D21 itself said "mirrors
`schedule_read.go`" (Left to the builder), and the schedule path resolves reach
through `Principal.InScope`; the issue path did not, so no `--scope` /
`--scope-for` the operator wrote could reach it. The classification that was
meant to catch a bit resolved outside the scope model accepted a reason string
instead.

**Decided by:** operator (it is a bug: the scope a grant carries must bound the
bit); the shape below is Claude's, and each choice can be reversed cheaply.

- *Acting* uses the bit's own action scope over the filer (`issue_edit`: edit,
  propose, close, reopen, rm; `issue_decide`: decide):
  `gate.Principal.IssueActReach`. A scope written for a bit the task does not
  hold reaches nothing.
- *Seeing* (ls, show, the `issues.status` stream, and the id an `exists` answer to
  `new --key` carries) is the visibility rank, or the
  action scope of a held issue bit: `gate.Principal.IssueReadReach`. So
  `--scope global/subtree` reads everything and acts on the subtree, as for tasks.
  *(The visibility half is withdrawn by Amendment 16.)*
- An operator-filed issue (filer `""`) is in no subtree, so only a global rank
  reaches it. *(Now: only an issue bit whose scope is global, Amendment 16.)* **Claude's inference, not a precedent:** a schedule with no target
  is the operator's alone (`ScheduleManaged`), whereas here a global rank is read
  as "the whole server". If operator-filed issues should stay operator-only,
  `IssueReadReach` / `IssueActReach` need a filer-`""` exclusion.
- D21's decider refusal is unchanged: the filing task and its descendants cannot
  decide, whatever their scope (`issueDecideRefused`). *(Withdrawn by
  Amendment 4.)*
- Default behaviour is unchanged: a task granted nothing special still reaches
  its own subtree's issues only.

**Tests:** `server/issue_reach_scope_test.go` (global visibility reads, acts on
none outside its subtree; `issue_edit` global acts but does not decide;
`issue_decide` global decides but not its own family's — since Amendment 4, its
own as well; an absent bit's scope reaches nothing). Run against the first build they fail with the operator's
symptom (the list holds only the task's own issue). The completeness test now
requires `.IssueActReach(` in the source for both bits instead of accepting an
exemption.

## Amendment — 2026-12-09 (3): `decide --drop`, a decision that starts nothing

**Added to:** D3 / D5 / D6 / D7 (a decision starts a task; `closed(dropped)` is
reached only by `issue close`, which needs `issue_edit` and takes no reason).

**The use that was missing:** operator, 2026-12-09, from a task holding
`issue_decide` and not `issue_edit`: it could read an issue and answer it by
starting a task, but could not say "do not do this", and `close` (the only way to
drop) records no reason, so a later reader cannot tell why it was dropped.
Operator chose C′ over a looser `close` gate: `decide` should be able to say no.

**Decided by:** operator for the direction (C′); the details are Claude's, each
cheap to reverse.

- `IssueDecideRequest` gains `drop :u1`. The server closes the issue as `dropped`
  in one write, starts no task, keeps `text` as the decision (`Decision.Proposal`
  none); history gets `decided` then `closed` (`Server.dropIssue`).
- `text` is **required**. A proposal, deadline, runner or authority beside `drop`
  is refused (`bad_body`), not ignored: in the CLI grammar (`Exclusive` /
  `Requires`), in the client and in the handler.
- **Needs `issue_decide` only.** `authority.RequestNeed` reads the request body,
  so a drop has no `spawn` clause; `Variants` lists both values. The issue needs
  no repo or agent.
- **D21's refusal covers a drop** (Claude's reading: a drop is a decision). The
  filing task and its descendants cannot drop their own issue by decision;
  `issue close` is unchanged, so a filer can still withdraw its own, with no
  reason. If a filer should drop with a reason, `issueDecide` needs a `Drop`
  exception. *(Withdrawn by Amendment 4: there is no refusal left to except
  from, so the filer drops its own issue with a reason.)*
- `issue close` keeps its `issue_edit` gate and takes no reason (making it take
  one is option B, a second way to do the same).
- Surfaces: `issue decide --drop --text R` (one row in `cli/verb/table.go`, so
  the TUI and WebUI command lines parse it); the TUI decision form's `action` row
  (`←`/`→`); the WebUI dialog's **Drop**, which now sends `decide --drop` with
  the free-text box as the reason (it sent `issue close`).

**Tests:** `server/issue_drop_test.go`, `authority/need_test.go`,
`tui/issue_drop_test.go`, `webui/static/issue_test.mjs`.

## Amendment — 2026-12-10 (4): the filer may decide — a reversal of D21's decider refusal

**Replaces:** D21's "`decide` is refused to the filing task and its
descendants", D7's "the caller must not be the task that filed the issue", the
anti-goal "a task that files an issue and then decides it itself", and
Amendment 3's "D21's refusal covers a drop". Built as `issueDecideRefused` in
`server/issue_handler.go`, answering `IssueStatus.self_refused` to `decide` and
`decide --drop`.

**The use it forbade:** a supervisor that files an issue as the instruction and
record of a piece of work and has a child of its own carry it out (issue
`60b64391`). `scripts/verify_authz`'s `issue` section (`60fbdd92`) reached the
refusal with a filer's child that held `issue_decide` through its delegation
bound.

**Why no authority boundary is lost:** the started task's authority is bounded
by the decider's (D15); `decide` needs `spawn` (D7); and a task holding `spawn`
can already start a child with that same authority by `session new
--background`. What the refusal kept was an operational promise only — that a
decision passes before the operator's eyes — which no other part of the
authority model carries. The cost of dropping it: a task holding `issue_decide`
and `spawn` that reads untrusted text can now file and answer its own issue, as
it could already start a task from that text directly; D7's advice not to grant
`issue_decide` in a schedule's authority is what still guards a watcher.

**Decided by:** operator, 2026-12-10, `decide --drop` included (same reasoning,
not split into its own issue).

- `issueDecideRefused` and its call are removed. The filer and its
  descendants `decide` and `decide --drop` under the same reach and bits as
  any caller; a child still reaches its parent's issue only through a scope
  that covers the parent.
- `IssueStatus.self_refused` stays in the wire enum, retired: no server sends
  it and its value is not reused. The CLI has no gloss for it any more.
- Who approved a decision is answered by the record: `Decision.by` / `by_kind`
  and the `decided` history entry name the deciding task (zero for the
  operator), and the task a decision starts has the decider as its creator
  (D20).

**Tests:** `TestIssueDecideByFilerAndDescendantRecordsTheDecider`,
`TestIssueDecideScopeGlobalDecidesOthersAndItsOwn`, `TestIssueDropByTheFiler`
(the handler passes the caller as the decider); `wantDecider` in
`TestDecideStartsBackgroundTask` and `TestDropClosesWithoutStartingATask` (the
store writes it to the decision and the history). `scripts/verify_authz`'s
`issue` section, against a live dummy: the filer decides its own issue, a child
without a delegation bound is refused by the bit, a child with one decides; each
time `issue show --json` names the deciding task as `by` and the started task's
`created_by` is that task.

## Amendment — 2026-12-10 (5): `decide --task`, a decision that resumes an ended task

**Replaces:** D12 as first written ("every decide creates a new task; it never
resumes an old one"), and D18's "only run 1 of the task it created closes the
issue".

**The use that was missing:** issue `95194bc2`, filed by the operator. When the
unit of work is a task and the issue is the record of what was asked, the
operator wants to hand an issue to a task that has already ended — its chat
topic, worktree and id — and run it again. Sending to a *live* task is not
asked for.

**Decided by the operator (2026-12-10, the decision on that issue):**

- `issue decide` gains `--task <ended task id>`: the server resumes that task as
  a background run instead of creating one. D12 now reads as in the table.
- The run is built as a new decision's: the prompt is D14's template (the issue
  fenced as the filer's words, then the decision), `--deadline` defaults to 1h,
  and the authority follows D15 — the decider is the granter, and a decision that
  names none grants none.
- It needs the decider's `resume` bit and the task inside the decider's reach.
- A live task (queued, running, detached) is refused as `task_running`; there is
  no path that sends a decision to a live task.
- The issue closes when the resumed run ends (D18), and the task id stays in
  `task_ids`.
- Entry points on all three surfaces: CLI `decide --task`; the TUI's decision
  form; the WebUI's decision form, which gets a searchable list of ended tasks.
- Wire: an optional task id appended to `IssueDecideRequest` (a `.bgn` append
  only), with `scripts/wire-skew-check.sh` run before landing.

**A conflict, and how it was read (Claude, 2026-12-10).** The decision text says
the resume is "the same as `session new --resume <id> --resume-conversation`",
which includes the agent's conversation. The issue body, which the operator
wrote, says the conversation is not a requirement: by default only the task id,
chat topic and worktree carry over and the agent starts fresh; a
`--resume-conversation` flag on `decide` adds the conversation. The body names
that part of the proposal and says it replaces it. Built as the body says:
**conversation off by default, `--resume-conversation` opts in.** Both behaviours
can be reached either way; reversing the default is one line in each surface.

**Claude's details, each cheap to reverse:**

- *Refusals.* Two `IssueStatus` values are appended: `task_running`, and
  `no_such_task` for a task that does not exist or is outside the decider's
  resume scope (the two answer alike, as `session new --resume` answers
  `resume_not_found`). A task whose previous run the runner has not finished
  reporting is refused as `task_running` with the message
  `previousRunStopping` gives a resume. A credential task is `bad_body`.
- *Repo and agent.* The task's repo is used (it is the task's worktree that is
  reused), so the issue needs no repo of its own; if the issue names a
  different repo the decision is refused (`bad_body`) rather than run somewhere
  the issue does not say. The agent is the issue's, or the task's recorded one
  when the issue names none.
- *Authority.* Every half of the grant is written onto the task (the request is
  read as if every `*_present` bit were set), so the previous run's authority is
  replaced, never kept. It is computed onto the task (`grantOnto`), so for a
  task decider the spawn depth and descendant limit only tighten, as on a
  re-granting resume. The run is not recorded (as a new decision).
- *Which run closes the issue.* `Issue.TaskRuns` (`task_runs` in `issues.json`,
  index for index with `task_ids`; absent = every run 1) records the run each
  decision started: 1 for a creation, the task's next run for a resume. The task
  event hook, the cancel-then-final-status replacement and the start-up pass
  compare the event's run with it, so the end of the run before ours (or a
  later human resume) leaves the issue alone. A start-up pass that finds the
  task at an earlier run than recorded reads it as a resume that never happened:
  `start_lost`, the issue open again.
- *Permit.* `gate.FromResumeDecision` mints an `IssueStart` from the decider's
  `RequireResumeTarget` permit; it resumes that one task only
  (`CoversResume`). Registered in `InternalPermitCallers`.
- *Task rows.* A task can now be in several issues' `task_ids`; the task
  listing's `issue=` names the issue whose newest entry it is, else the one
  created last.
- *TUI.* Two rows in the decision form: `task` (an id or prefix of an ended task
  in the task list; the line under it shows what it resolves to, or why not) and
  `conv`. A typed id outside the list is not resolved: the form offers what the
  TUI shows.
- *WebUI.* The searchable list is in the new WebUI only (`ResumePick` in
  `next/manage/issues.js`). The old page takes bug fixes only while both pages
  run (operator, 2026-12-09; `next/kernel/ratchet_test.mjs` freezes it), so its
  dialog is unchanged and `--task` reaches it through its command line.

**Surface walk** (`surface-parity-checklist` 1–39, for `--task` and
`--resume-conversation`; S1–S6 do not fire):

| Item | Verdict | Evidence / reason |
|---|---|---|
| 1, 2 | done | Two rows in `cli/verb/issue.go` (`issueDecideFlags`); `--drop` excludes both, `--resume-conversation` requires `--task`, `--task` must be 32 hex (`issueDecideValidate`). The TUI and WebUI command lines parse from the same rows. |
| 3, 5 | done | TUI decision form: `task` and `conv` rows (`tui/issueform.go`). |
| 4 | n/a | No new key: the form opens on the existing `Enter`. |
| 6 | done / omitted | `/static/next/`: `ResumePick` in `next/manage/issues.js`. Old page: omitted, bug fixes only while both pages run (operator, 2026-12-09). |
| 7, 8, 10 | n/a | No new path; `Bound` crosses generically and `IssueOptsFromDecide` reads both fields. |
| 9, 26 | done | The authority is the surface's session default, shown on the form before sending; on a resume it replaces the task's (the operator's rule for this feature: the decider grants, unnamed = none), never inherited silently. |
| 11, 12, 14, 20, 21 | done | A task in several issues names the issue whose newest entry it is (`taskIssueIDsLocked`). |
| 15 | done | `cli/verb/caps.go`: `issue_decide` and `resume` name `issue decide --task`. |
| 13, 16–19, 18a, 22, 23 | n/a | No new task or runner field; the picker reads the snapshot's existing `status`, `kind`, `endedAt`, `issueId`. |
| 24, 25, 33 | done | `task_present` / `resume_conversation` bits; each path written in the help and docs: a drop refuses both, a conversation without a task is refused, an issue repo that is not the task's is refused. |
| 27, 28a | done | One request build, `cli.issueDecideRequest`, behind `IssueOpts`; CLI, TUI (`DecideOpts`) and wasm reach it. |
| 28 | done | `issues.json` `task_runs`, absent = run 1; the resume itself is the existing `task_resumed` WAL event. |
| 29, 30 | done | `issue decide <id>: resumed task <id>`. |
| 32 | done | The browser builds tokens; Go parses them. |
| 34a | done | Radios and a checkbox, as the parent picker; a search box with the task checklist's rule. |
| 35, 36, 37 | done | `docs/issues.md`, `docs/tui.md`, `docs/capabilities.md`; the three `supervising-workers` copies; this amendment. README names no decide flag. |
| 31, 34, 38 | n/a | No row value, column set or screen rendering changes. |
| 39 | done | This amendment's three entry points are built; the old page's dialog is the recorded omission. |

Driven on `scripts/dummy-harness.sh --agent claude` (2026-12-10): an issue
decided normally created task T; three later issues named T from the CLI, the
TUI form and the new WebUI form; each ran T as runs 2, 3 and 4 under the same
id and closed `task_succeeded`, the earlier issues unchanged. Only the TUI run
had `conv` on, and only its claude command line carried `--continue`. A
`--task` naming T while it ran was refused `task_running`.

**Tests:** `server/issue_resume_test.go`, `authority/need_test.go`
(`TestIssueNeeds`), `cli/issue_test.go`
(`TestIssueDecideTaskResumesTheNamedTask`, `TestIssueDecideTaskGrammar`),
`tui/issue_resume_test.go`, `webui/static/issue_test.mjs`. With the run
comparison disabled, `TestDecideTaskResumesTheEndedTask` fails on the earlier
run's end closing the issue.

## Amendment — 2026-12-10 (6): `decide --deliver`, and `unfinished`

**Added to:** D5 (close reasons), D14 (the prompt), D18 (closing from the task).

**The problem:** the prompt's only instruction was "Carry out that decision in
the repository above": nothing said whether to commit, keep a branch or land.
A started task ends at its first turn end and the issue closed as
`task_succeeded` whatever it left: issue `95194bc2`'s task wrote 36 files and
committed none, issue `420c7cb1`'s stopped about 40% in, and both read
`task_succeeded` (issue `8707500c`).

**Decided by:** operator, 2026-12-10, as listed here; the points marked
*Claude* are the builder's, each cheap to reverse.

- `issue decide --deliver none|commit|land`, default `commit`.
  `IssueDecideRequest` gains `deliver_present :u1` (from `reserved`) and, last,
  `deliver :IssueDeliver`; absent means commit. A drop takes none (`bad_body`,
  as for its other ignored fields).
- The prompt gets one Delivery section after "Carry out…"
  (`issueDeliverySection`): commit = commit on the task's branch, leave nothing
  uncommitted, do not land; land = the repository's own landing rules, and a
  child whose rules say "report ready to the parent" does that; none = an
  investigation that leaves nothing. The flag is the only source; a proposal
  has no field for it, so the two cannot disagree. A `--task` resume gets the
  same section: its prompt is the same template.
- The decision records it: `IssueDecision.Deliver`, stored by name in
  `issues.json` (`"deliver"`; absent in an older file reads as `none`, which is
  what that decision's prompt said, so it is not checked), and the `decided`
  history entry's message `deliver: <word>`. *Claude:* the wire `IssueDecision`
  in `issue show` does not carry it; the history line shows it.
- `IssueCloseReason.unfinished` (appended). When the run a decision started
  (a creation's run 1, or Amendment 5's resumed run) ends `Succeeded` and the
  decision says commit or land, the server sends its runner a
  git_query of kind status (`Server.taskDirtyPaths`); paths left after removing
  `protocol.HarnessInjectedPaths` (moved from package runner so the runner's
  cleanup and this check read one list) close the issue as `unfinished`, and
  the `ended` entry says `uncommitted changes remain (N): …` (first five
  paths). Failed and cancelled ends are not checked. The final status after a
  provisional `Cancelled` is checked like any other succeeded end.
- *Claude:* the issue stays `running` while the check runs, on its own
  goroutine (the hook runs off the TaskStore lock, but a runner round trip
  must not block it). The runner sends `TaskFinished` before `RemoveIfClean`,
  so the query sees the worktree or, once a clean one is removed, the kept
  branch, which has nothing uncommitted. A query that fails is retried every
  5 s, 12 times (covers a runner reconnecting after a server restart); still
  failing, the issue closes `task_succeeded` with `uncommitted changes not
  checked: <why>`. A task recorded as `--no-worktree` is not checked (the
  repository's own changes are not the task's alone) and says so. A task found
  succeeded at server start (D18's reconcile) is checked the same way after the
  pass.
- *Claude:* only uncommitted changes are checked, for land too; whether the
  branch reached the main branch is not.
- Surfaces: the CLI flag (one row, so the TUI and WebUI command lines, the wasm
  bridge and MCP parse it); the TUI decision form's `deliver` row (←/→); the new
  WebUI page's decision form's selector (`issueDeliverChoices`). The old page's
  dialog has no selector: it takes bug fixes only while both pages run
  (`next/kernel/ratchet_test.mjs`), so its **Decide and start** sends none and
  gets commit.

**Tests:** `server/issue_deliver_test.go` (commit / land dirty → `unfinished`
with the paths; clean → `task_succeeded`; none → not asked; no answer →
`task_succeeded` with the note; after a provisional cancel; at server start;
the handler's default and refusals; the file round trip and an older file),
`TestIssueDropRefusesTheFieldsItWouldIgnore` (a deliver),
`TestIssuePromptTemplate`, `runner/protocol/issue_wire_test.go`,
`cli/issue_test.go` `TestIssueDecideDeliver`, `tui/issues_test.go`
`TestIssueDecideFormDeliverRow`, `webui/static/issue_test.mjs`.

## Amendment — 2026-12-10 (7): `decide --agent` / `--agent-arg`, the run's agent per decision

**Replaces:** D13's "agent taken from the issue … Further run flags are not
offered", D19's "the issue stores no selector and no extra args (extra args are
not offered, D13)", and Amendment 5's "The agent is the issue's, or the task's
recorded one when the issue names none" as the whole rule.

**The use that was missing:** issue `8c231f52`, filed by the operator. A
decision ran with the issue's agent only; to run one piece of work with another
agent (a light investigation on one, the implementation on claude) the operator
had to edit the issue, and the decision's record did not say which agent ran.
Models are passed as agent args for now (operator, 2026-12-10); named model
profiles and rule-based selection are out of scope.

**Decided by the operator (2026-12-10, the decision on that issue):** the
issue's design section as written:

- `issue decide` gains `--agent PROFILE` (replaces the issue's agent for this
  decision only; empty = the issue's) and `--agent-arg ARG` (repeatable). Both
  are `session new`'s rows (`spawnFlagsNamed("agent", "agent-arg")` in
  `cli/verb/issue.go`), so they are parsed and checked as there; only the
  agent row's help is rewritten for the decision. A drop refuses both (the
  grammar's `Exclusive`, the client and `issueDropShape`).
- An agent no runner offers is refused as `session new --agent` refuses it.
- With `--task`, the rule is `session new --resume`'s: a resume that carries a
  prompt takes the request's `--agent` over the recorded profile
  (`background_open.go`, `profile := string(req.AgentProfile)`; only
  `resume_exact` refuses `--agent`, and a decision is never exact). So
  `--agent` **replaces**: the order is the decision's agent, else the issue's,
  else the task's recorded one. The run's args are the decision's, as a plain
  resume reuses none (A-D7).
- The decision and its `decided` history entry record the agent the run was
  given (resolved, not only the override) and its args; `issue show` prints
  them.
- Wire: `IssueDecideRequest` takes `agent_present :u1` and
  `agent_args_present :u1` from `reserved` (which is gone: deliver, agent and
  args used its three bits) and appends, after `deliver`,
  `agent_profile :[u8]` and `agent_args :AgentArgs`. `scripts/wire-skew-check.sh`
  passes in both directions.
- All entry points: CLI, the TUI form, the new WebUI form (agent chosen from the
  profiles the runners report), the wasm bridge and MCP (both parse the verb's
  rows).

**Claude's details, each cheap to reverse:**

- *Where the refusal sits.* `TaskHandler.profileOffered` (moved out of
  `checkBackgroundRun`, which now calls it) is false when runners serving the
  repo under the selector are connected and none advertises the profile.
  `decideIssue` asks it after the intent write, so a refusal is D19's shape:
  `IssueStatus.profile_unavailable` (appended), the issue `open` again, a
  `start_refused` entry with the message. With no such runner connected it is
  not refused and the task queues, as a background `session new` does — so D19's
  "no candidate is a refusal" still does not hold for an empty pool, which
  `docs/issues.md` already said. The check applies to the resolved agent, so an
  issue whose own agent no runner offers is refused the same way, where it
  used to queue until the queue timeout.
- *The record is structured, not a message.* `IssueDecision` and
  `IssueHistoryEntry` gain `agent` and `agent_args` on the wire (both
  appended; `issue show` is a stream) and in `issues.json` (`agent`,
  `agent_args`, omitted when empty; an older file reads as not recorded).
  Only a `decided` entry that started or resumed a run carries them. The text
  form is `agent=… extra-args=…` (`extra-args=none` for a run with no args),
  printed when the agent is set, i.e. on a run's decision, never on a drop's.
  `issue show --json` always carries both keys.
- *The issue's own agent is unchanged* by a decision's `--agent`; `issue edit
  --agent` remains how later decisions' default changes.
- *Result line.* `issue decide <id>: started task <id> with agent A
  extra-args=…` when the decision named them.
- *TUI.* Two text rows after `conv`: `agent` (placeholder names the issue's
  agent) and `args` (one shell-quoted line, `shlex` as the session forms split
  it; an unparsable line is refused by the form's `Check`).
- *WebUI.* New page only (`DecideForm` in `next/manage/issues.js`): an agent
  select whose first option `(issue: X)` keeps the issue's, then every profile
  the runners report (`issueAgentOptions` over `runners_model.js`
  `agentOptions`), and an args box split by `tokenize`, as the 新規作成 form
  splits it. The old page's dialog is frozen (`next/kernel/ratchet_test.mjs`),
  so there `--agent` / `--agent-arg` go through its command line;
  `issueDecideRequest` (shared, `issue_models.js`) builds the tokens for both.

**Surface walk** (`surface-parity-checklist` 1–39, for `--agent` and
`--agent-arg` on `issue decide`; S1–S6 do not fire: no preset, argv template or
launch environment changes):

| Item | Verdict | Evidence / reason |
|---|---|---|
| 1, 2 | done | Two spawn rows in `issueDecideFlags`; `--drop` excludes both (`issueDecideExclusive`). The TUI and WebUI command lines, the wasm bridge and MCP parse from them. |
| 3, 5 | done | TUI decision form: `agent` and `args` rows (`tui/issueform.go`). |
| 4 | n/a | No new key. |
| 6, 34a | done / omitted | New page: a select from the runners' profiles and a text box, as the 新規作成 form's Agent select and args box. Old page: omitted, frozen while both pages run. |
| 7, 8 | done | No new path; `IssueOptsFromDecide` reads `Agent` / `ExtraArgs`. MCP's schema gains `agent` and `agent-arg` (`cmd/harness-cli/testdata/mcp_tools_golden.json`). |
| 9, 26 | n/a | Not authority; nothing defaults from a session default. On a resume the decision's agent replaces the task's only when named. |
| 10, 29, 30 | done | The result line names the agent and args (`IssueDecideOptsWith`). |
| 11–23, 18a | n/a | No task or runner field: the started task's `agent` and `extra-args` already show on `ls`, `ls --json`, the TUI detail and the WebUI row. |
| 24, 25, 33 | done | Presence bits on the wire; per path: create (replaces the issue's), `--task` (replaces the issue's and the task's recorded one), `--drop` (refused). An unknown name is refused, not queued, when a runner for the repo is connected. |
| 27, 28a | done | One request build, `cli.issueDecideRequest`; CLI, TUI (`DecideOpts`) and wasm reach it; the browser builds tokens only. |
| 28 | done | `issues.json` `agent` / `agent_args` on the decision and history, absent = not recorded. The task's own args ride the existing `extra_args` WAL field. |
| 31 | done | `extra-args=none` is printed for a run with no args; the label is gated on the run existing (an agent is set), not on the args' value. |
| 32 | done | One serializer (the verb's rows); the browser's `tokenize` only splits the box into tokens. |
| 34, 38 | n/a | No column set or screen rendering changes. |
| 35, 36, 37 | done | `docs/issues.md`, `docs/tui.md`; the three `supervising-workers` copies; this amendment. README names no decide flag. |
| 39 | done | The issue's design section, row by row: CLI, TUI, WebUI (new page), wasm, MCP, the record, the resume rule and the refusal are built; the old page's form is the recorded omission. |

Driven on `scripts/dummy-harness.sh --agent claude` (2026-12-10). Each run's
spawned argv was read from `/proc/<pid>/cmdline`, so a quoted value is checked
as one argument:

- CLI: an issue with agent `bash`, `issue decide <id> --text … --deliver none
  --agent claude --agent-arg --append-system-prompt --agent-arg MARKER…`: the
  process was `claude --model … --append-system-prompt MARKER… -- <prompt>`;
  `issue show` and `--json` named `agent=claude` and the args on the decision
  and the `decided` entry; the issue's agent still read `bash`.
- TUI (`harness-tui` in a tmux PTY, real keystrokes): `agent` = `claude`,
  `args` = `--append-system-prompt "MARKER TUI 4410"` → `MARKER TUI 4410` arrived
  as one argv element.
- WebUI new page (Playwright): agent select → `claude`, args box
  `--append-system-prompt "MARKER WEB 5520"` → one argv element; the detail
  showed the decision and history lines with the agent.
- `--task`: a later issue naming the first run's ended task with `--agent claude
  --agent-arg …` resumed it as run 2 with those args.
- A `fake`-agent dummy (issue agent `python`): `--agent no-such-agent` →
  `profile_unavailable`, the issue `open` with `start_refused`; `--drop
  --agent bash` refused by the grammar. On that dummy neither `python` (the fake)
  nor `bash` has `{prompt}` in its interactive template, so the runner refuses
  any issue decision there (`prompt_unsupported`) whatever this change does: a
  check that a decision's process ran needs `--agent claude`.

**Tests:** `server/issue_agent_test.go` (the override on a creation and on a
resume, the record, the file round trip, the handler, `issue show`'s wire
fields, `profile_unavailable` with a connected runner — fails with
`profileOffered` stubbed true), `TestIssueDropRefusesTheFieldsItWouldIgnore`
(an agent, agent args), `runner/protocol/issue_wire_test.go`,
`cli/issue_agent_test.go` (grammar, argv → server → `show` text and JSON),
`tui/issue_agent_test.go`, `webui/static/issue_test.mjs`,
`next/manage/issues_model_test.mjs`.

## Amendment — 2026-12-10 (8): an issue's own agent args

**Added to:** D13 (the run's agent comes from the issue) and Amendment 7 (a
decision's `--agent-arg` is one-off, the issue stores none).

**The use that was missing:** issue `66faf574`, filed by the operator. `issue
new` / `issue edit` took `--agent` only, so "this issue always runs codex with
these args" could not be set once: every decision had to repeat its
`--agent-arg`.

**Decided by the operator (2026-12-10, the decision on that issue):**

- The issue record holds `agent_args`, a list of strings, with the decide
  request's bounds.
- `issue new` / `issue edit` take `--agent-arg` (repeatable) beside `--agent`;
  on edit the list given replaces the whole stored list and `--agent-arg ""`
  clears it. `issue show` prints it.
- At decide the run uses the decision's `--agent-arg` when given, else the
  issue's `agent_args`; a decision whose `--agent` differs from the issue's
  agent does **not** inherit the issue's args (they belong to the issue's
  agent) unless it gives `--agent-arg` itself.
- Wire: `agent_args` appended to `IssueNewRequest`, `IssueEditRequest` and the
  issue record (`IssueDetail`); an old `issues.json` record without the field
  reads as none. Every surface: CLI, the TUI's new and edit forms, the new
  WebUI's issue form, wasm, MCP.

**Claude's details, each cheap to reverse:**

- *"The decide request's bounds".* The decide request has no count or length
  limit of its own for agent args: they are bounded by the wire (`u16` count,
  `u16` per arg) and, over UDP, by the one-datagram check every client
  task-control request gets (`cli.sendTaskControlFrame` →
  `protocol.CheckControlMessage`: too big is refused before it is sent). The
  issue's list rides the same request shape, so it has exactly those bounds and
  no new constant. Over ws/wss nothing caps it but the `u16`s; Amendment 7's
  decision record already persisted lists with the same bound.
- *The inheritance rule, as one condition* (`server/issue_start.go`
  `issueRunArgs`): the decision named a list → that list; else the issue's list
  **when the run's agent is the issue's agent** (`EqualAgentProfileName`, and
  the issue names one); else none. So "no `--agent`" and "`--agent` naming the
  issue's own profile" both inherit, and a `--task` resume whose issue names no
  agent (the task's recorded agent runs) does not.
- *`--agent-arg ""` on decide.* The same lone-`""` rule as edit: it names an
  empty list, so the run gets **no** args even when the issue has some. One
  function (`cli.issueAgentArgs`) reads the rule for new, edit and decide. On
  new a lone `""` files none. A list with `""` beside other values is passed as
  typed.
- *Wire shape.* Each request takes `agent_args_present :u1` from `reserved` and
  appends `agent_args :AgentArgs` after `body_stream_id`, last, so an older
  reader stops before it; present-and-empty on edit is "clear". `IssueDetail`
  appends `agent_args` at its end (`issue show` is a stream). `issues.json`
  writes `agent_args` only when non-empty.
- *What the decision records* is the list the run got (inherited ones
  included), as Amendment 7 records the resolved agent.
- *Display.* `issue show`: `agent: X  agent-args: …` (`none` when empty: the
  issue always has the field). `--json`: `agent_args`, `[]` when empty.
- *TUI.* An `args` row on the `N` and `E` forms (one shell-quoted line, `shlex`
  as the decision form's). `E` fills it with the stored list; a changed row
  sends the whole list, an emptied one sends the clearing `""`. The decision
  form's `args` placeholder names the issue's list.
- *WebUI.* New page only. The 新規作成 **issue** tab shows the existing "Extra
  agent args" box; ✎ Edit fills it from `issueShow`'s raw `agentArgs` (new in
  the wasm answer). The detail line shows `agent args: …`, and the decision
  form's args box uses the issue's list as its placeholder. The shared tab model
  (`composeTabModel("issue")`) is unchanged: the old page reads it, and its
  issue create sends no args, so listing the box there would show an input the
  page ignores. The old page reaches `--agent-arg` through its command line;
  `issueNewTokens` / `issueEditTokens` (shared) carry it when a caller passes it.

**Surface walk** (`surface-parity-checklist` 1–39, for `issue new` / `issue
edit --agent-arg` and the decide precedence; S1–S6 do not fire):

| Item | Verdict | Evidence / reason |
|---|---|---|
| 1, 2 | done | `session new`'s `agent-arg` row on `issueNewFlags` / `issueEditFlags`; edit's `AtLeastOne` counts it. The TUI and WebUI command lines, wasm and MCP parse from them. |
| 3, 5 | done | TUI `args` row on the new and edit forms (`tui/issueform.go`). |
| 4 | n/a | No new key. |
| 6, 34a | done / omitted | New page: the compose form's existing args box on the issue tab, prefilled on edit. Old page: omitted (frozen), command line only. |
| 7, 8 | done | No new path. wasm `issueShow` returns raw `agentArgs`; MCP's schema gains `agent-arg` on `issue_new` / `issue_edit` (`mcp_tools_golden.json`). |
| 9, 26 | n/a | Not authority; nothing reads a session default. |
| 10, 29, 30 | done | `issue edit <id>: changed agent args ("-b" "-c")`. |
| 11–21, 18a | n/a | No task or runner field; the run's args already show as the task's `extra-args`. |
| 22, 23 | done | The edit form fills from `issueShow`'s raw list, not from the label. |
| 24, 25, 33 | done | Per path: new (stored), edit (named: replace; `""`: clear; absent: keep), decide (own list / issue's when the agent is the issue's / none), drop (refused). Presence is a wire bit, so keep and clear differ. |
| 27, 28a | done | `cli.issueAgentArgs` feeds the three request builds; every surface reaches them through `IssueOpts`. |
| 28 | done | `issues.json` `agent_args`, absent = none (`TestIssueAgentArgsPersistAndAnOldFileReadsNone`). |
| 31 | done | `agent-args: none` is printed, not elided. |
| 32 | done | The browser's `tokenize` / `argsLine` split and join the box; the grammar is Go's. |
| 34, 38 | n/a | No column set or screen rendering changes. |
| 35, 36, 37 | done | `docs/issues.md`; the three `supervising-workers` copies; this amendment. |
| 39 | done | The operator's decision, item by item, against the code: record, new/edit flags and the clear, `show`, the precedence, wire, the old-record read, every surface; the old page's form is the recorded omission. |

Driven on `scripts/dummy-harness.sh --agent claude` (2026-12-10), argv read
from `/proc/<pid>/cmdline`:

- CLI: `issue new … --agent claude --agent-arg --append-system-prompt
  --agent-arg "MARKER …"` → `issue show` printed the list (`--json`
  `agent_args`); `issue decide` naming no args spawned `claude` with the
  marker as one argument, and the decision and `decided` entry recorded it.
  `issue edit --agent-arg -b --agent-arg -c` replaced the list, an edit naming
  only `--title` kept it, `--agent-arg ""` cleared it (`agent-args: none`), and
  a decision with `--agent bash` on an issue holding `-z` started its task with
  `extra_args` `[]`.
- TUI (`harness-tui` in a tmux PTY, real keystrokes): `N` with an `args` row
  holding a quoted value filed it as one argument; `E` showed the stored list,
  a changed row replaced it, an emptied row (Ctrl+U) cleared it.
- WebUI new page (Playwright): the issue tab's args box filed the list; the
  detail showed it and the decision box's placeholder named it; ✎ Edit filled
  the box, a new value replaced the list, an emptied box cleared it; **Decide
  and start** with the box empty spawned `claude` with the issue's args.

**Tests:** `server/issue_args_test.go` (the file round trip and an old record,
every precedence case, a resume with no issue agent, new / edit / clear through
the handler and `issue show`'s wire field), `runner/protocol/issue_wire_test.go`,
`cli/issue_args_test.go` (grammar → request bits, argv → server → `show` text and
JSON → decide inherits / another agent does not), `tui/issue_args_test.go`,
`webui/static/issue_test.mjs`.

## Amendment — 2026-12-10 (9): the list by repo — `ls --repo`, `--key-prefix`, `--group repo`

**Added to:** D22 (`issue ls` rows) and the first Amendment's "the `[open ▾]`
filter is `omitted`", which `ls --state` (the TUI's `s`, the WebUI's state
chips) had already filled for states.

**The use that was missing:** issue `0efa6051`, filed by the operator: issues of
more than one repo land in one list, and a repo could be picked out only by
typing it into the WebUI search box. `--key-prefix` comes from issue `6b789fd5`
(a watcher's issues share a key prefix); that issue's bulk prune is not part of
this.

**Decided by the operator (2026-12-10, the decision on that issue):**

- Display side only, no wire change; the `--state` machinery is reused.
- `issue ls --repo REPO`, repeatable, matching the registered repo string
  **exactly**; `issue ls --key-prefix P` on the same filter code; `issue ls
  --group repo` prints a heading per repo with its rows beneath, `--json` too (a
  `repo` field per group). An issue with no repo is its own group, `-`.
- TUI: a key beside `s` for the repo filter, `g` toggles grouping, headings are
  rows the cursor cannot select. New WebUI (the priority surface): repo chips
  (one per repo present, plus all) beside the state chips and a "repo でまとめる"
  toggle; the search box keeps working. MCP's `issue_ls` gets the flags.

**Claude's details, each cheap to reverse:**

- *One filter.* `verb.IssueLsAction.Admits` (`cli/verb/issue_filter.go`) is the
  whole rule: state, then repo (any of `Repos`, compared with
  `IssueRepoWord(repo)`, so `-` names "no repo"), then key prefix — AND across
  flags, OR inside `--repo`. The CLI (`cli.IssueLsRender`), the TUI and the wasm
  bridge call it; no surface compares repos itself. "Exactly" is literal: no
  prefix, substring, trailing-slash or path cleaning, so `/src/app` matches
  neither `/src/app/sub` nor `/src/app/`.
- *An empty answer names the filters*: `no issues match --state open --repo
  /src/app (12 in all)` (was `no issues in state …`).
- *Group order* (`verb.GroupIssueRowsByRepo`): the repo strings in byte order,
  the no-repo group last; rows keep the list's order inside a group. The text
  heading is `== REPO (N) ==` (`cli.IssueRepoHeading`), the rows are `issue ls`'s
  own lines, a blank line between groups. `--json --group repo` is
  `{"groups":[{"repo":…,"issues":[…]}]}` with `repo` `""` for no repo: the
  JSON keeps the stored value, the `-` is the text's.
- *`--group` takes a word* (`none` | `repo`, a typed `IssueGroupBy`), so a later
  grouping (by state) is a new word, not a new flag.
- *TUI.* `R` (the free capital beside `s`; lower `r` is reopen) steps all, then
  each repo the list holds (`verb.IssueRepoChoices`, the group order), as `s`
  steps states; a typed prompt was not built because every repo in the list is
  reachable that way and a typo cannot be made. `g` keeps the cursor on the
  issue it was on. The headings are TasksModel's grouped-list mechanism (a
  marker cell drawn across the line, `skipHeader` after every move).
- *WebUI.* The bridge's `issueList({state, repo, group, query})` answers
  `repoChips` (all, then one per repo; each counted over the rows the query and
  the state admit) and, with `group`, `groups`; the state chips are now counted
  over the rows the query and the repo admit, so every chip's count is the rows
  it would show. A group heading is an `h3`, not a row. The list's chips,
  toggle and search words are kept in module scope: opening an issue remounts
  the list, which used to reset the state chip and would reset the grouping.
  The old page reads only `rows` / `text` / `chips` and is unchanged.

**Surface walk** (`surface-parity-checklist` 1–39, for `--repo`,
`--key-prefix` and `--group`; S1–S6 do not fire):

| Item | Verdict | Evidence / reason |
|---|---|---|
| 1, 2 | done | Three rows in `cli/verb/table.go`; `--group` is typed (`parseIssueGroupFlag`), so a bad word is refused at the parse on every command line. |
| 3, 4, 5 | done | TUI `R` and `g` in `inIssuesModal`; the `Y` help line names `s`, `R`, `g`. |
| 6, 34a | done / omitted | New page: repo chips and a toggle, as the state chips. Old page: omitted (frozen); `issue ls --repo …` works on its command line. |
| 7, 8 | done | wasm `issueList` takes `repo` / `group`; MCP's `issue_ls` gains `repo` (array), `key-prefix`, `group` (`mcp_tools_golden.json`). |
| 9–23, 18a, 26, 28, 28a | n/a | No task or runner field, no authority, no request or persisted record: the list answer is unchanged. |
| 24, 25, 33 | done | Per flag in the help: `--repo` exact and repeatable, `-` = none; `--key-prefix` never matches a keyless issue; the three AND; `--json` filtered and grouped. |
| 27, 32 | done | One filter (`IssueLsAction.Admits`) and one grouping (`GroupIssueRowsByRepo`); the browser draws what the bridge answers. |
| 29, 30, 31 | done | The empty answer names the filters and the total. A group exists only for a repo with rows shown, so its count is never 0; a repo chip with none prints `0`. |
| 34, 38 | done | The TUI table gains heading rows (drawn across the line, never selected); the WebUI list gains headings. |
| 35, 36, 37 | done | `docs/issues.md`, `docs/tui.md`; this amendment. The `supervising-workers` copies show `issue ls [--json]` only, as they showed no `--state`; left as they are. |
| 39 | done | The decision, point by point: CLI flags and JSON, TUI keys and headings, WebUI chips and toggle with the search box, MCP. |

Driven on `scripts/dummy-harness.sh --agent fake` (2026-12-10) with six issues
in two repos and one with none:

- CLI: `--group repo` printed `/srv/other-repo (2)`, the dummy repo `(3)`, `-
  (1)`; `--repo /srv/other-repo --repo -` listed three; `--repo /srv/other`
  answered `no issues match --repo /srv/other (6 in all)`; `--key-prefix flaky:
  --state open` listed two; `--group repo --json --state open` had three groups,
  the last with `repo` `""`; `--group state` was refused.
- TUI (`harness-tui` in a tmux PTY at 160x45, real keys): `R` stepped all →
  `/srv/other-repo` → the dummy repo → `-` → all, with `s` and `g` combined;
  under `g`, Up and Down skipped every heading (read back with `d`).
- WebUI new page (Playwright, 1280 and 390 wide): the chips' counts followed the
  state, the repo and the search box; a heading opened nothing; a row under a
  heading opened its issue, and the chips and grouping were still set after
  it; at 390 the page did not scroll sideways.

**Tests:** `cli/verb/issue_filter_test.go` (exact repo match, `-`, AND, key
prefix, group order with no-repo last), `cli/issue_test.go`
`TestIssueLsRenderRepoAndGroup` (text, `--repo`, the empty note, grouped JSON),
`tui/issues_test.go` `TestIssuesRepoFilterAndGrouping`,
`next/manage/issues_model_test.mjs`.

## Amendment — 2026-12-10 (10): `issue stats`, filed / closed / open over time

**Replaces:** the Non-goal "No aggregate charts (ledger's cumulative flow) …
a chart over many issues is a later change". This is that change.

**The use that was missing:** issue `1e7845d4`, filed by the operator. The
operator wants the rate at which issues are filed and closed, on the CLI and in
the new WebUI. Counting it by hand took `issue ls --json` plus one `issue show
--json` per issue (51 on the day it was filed), because the list carries no
history.

**Decided by the operator (2026-12-10, the decision on that issue):**

- `issue stats [--bucket 1h|3h|1d] [--since DUR] [--repo REPO] [--json]`: per
  bucket, filed, closed, and the open count at its end, from every issue's
  history.
- **closed = the latest closed / ended-that-closed time of each currently
  closed issue**, stated in `--help`.
- Computed server side if the list can carry histories cheaply, else by looping
  `issue show`; the 51-issue case measured and its cost stated.
- New WebUI: a 統計 view reached from the Issues screen — filed and closed as
  columns, the open count as a line, hand-drawn SVG from `kit/` (no chart
  library), bucket and since selects, an empty state, usable at 390px.
- TUI: a text sparkline summary under the issues modal, on a key beside `s`.
- A pure model with node tests (bucket edges, reopen, empty); `docs/issues.md`,
  the TUI help, MCP `issue_stats`, this amendment. The issue-list functions issue
  `0efa6051` changes are not edited.

**Claude's details, each cheap to reverse:**

- *Server side, as a new kind.* `TaskControlKind.issue_stats` (appended) with
  `IssueStatsRequest` (no fields) answers `IssueResponse` with a stream carrying
  `IssueStatsBody`: per issue the caller sees (ls's reach,
  `issueReadReacher`), its id, state, `created_at`, `closed_at` and repo.
  `closed_at` is computed by the server from the history
  (`server/issue_stats.go` `issueClosedAt`), so the definition lives in one
  place. Not an extension of `IssueListRequest` / `IssueRow`: `IssueRow` is
  embedded first in `IssueDetail`, so a field appended to it moves every later
  `show` field, and the list path is what `0efa6051` edits. Gated as `ls`
  (`ClauseIssueRead`: `issue_edit` or `issue_decide`), routed `gate.Listing()`.
- *The closed definition, mechanically.* The move to closed is the first
  `closed` or `ended` entry after the last `reopened` (an issue leaves closed
  only by reopen, so every later entry in that stretch is not a move). That
  excludes the second `ended` that replaces a provisional `task_cancelled`
  reason (the first Amendment's D18 note). A history trimmed past that entry (50 kept)
  falls back to `edited_at`, which every close writes.
- *Open* is filed-before-the-bucket's-end minus closed-before-it, over every
  issue (not only those filed inside the window), so `open` and `running` both
  count. The operator's hand count separated `open` (28) from `running`; this
  count does not, and says so in its help.
- *Bucketing is the client's, in one Go function* (`cli.ComputeIssueStats`), as
  `ls --state` filters on the client: the CLI prints it, the TUI and MCP call it,
  and the WebUI calls it through the wasm (`harness.issueStatsCompute`). Buckets
  start on the local clock (1h each hour; 3h at 00, 03, …; 1d at midnight), a
  time on a boundary belongs to the bucket starting there, the last bucket
  holds now. Default window 24 buckets; at most 1000 (refused past that by the
  grammar). `--since` takes Go durations plus a `d` unit (`verb`'s
  `parseDaysDuration`, as `credential --ttl`). `--repo` is matched exactly and
  `-` means no repo — `issue ls --repo`'s reading (Amendment 9), through its
  helper `verb.IssueRepoWord`; the 統計 view's repo select lists the repos in
  `verb.IssueRepoChoices`' order (byte order, `-` last), as the Issues screen's
  repo chips do.
- *The node tests and the "pure model".* The operator asked for a pure model
  with node tests of bucket edges, reopen and empty. Writing the bucketing again
  in JS would be a second implementation of `ComputeIssueStats`, so the counting
  stays in Go and the node tests drive it through the real wasm
  (`webui/static/issue_stats_test.mjs`, loaded by `harness_env.mjs`). The JS
  models that are pure JS — the chart's geometry (`next/kit/chart_model.js`)
  and the view's layout (`next/manage/issue_stats_model.js`) — have their own
  node tests. "Reopen" is tested where its meaning is decided: the server's
  `closed_at` (`server/issue_stats_test.go`) and, through the wasm, that a row
  with no close time is never counted closed.
- *The WebUI view* (`next/manage/issue_stats.js`, view `issuestats`, back to
  Issues): reads the rows once (`harness.issueStatsRows`; again on an issue
  event or ↻) and re-counts on every select change with no round trip. Selects:
  区間 (`--bucket`, the choices the wasm reports), 期間 (`--since` presets: the
  default, 12h, 1d, 3d, 7d, 14d, 30d), repo (the rows' repos). One y axis for all
  three series (they all count issues). Colours: three new tokens `--chart-1..3`
  in `kit/tokens.css`, the dataviz reference palette's dark slots 1–3, run
  through its validator against `--bg` (worst adjacent CVD ΔE 12.8,
  normal-vision 27.4, contrast ≥ 3:1). The hovered or tapped band is shaded and
  described under the chart, every band has an SVG `<title>`, and 表で見る is
  the table view. The chart is a kit component (`ColumnLineChart`), not a
  manage-only one, so another view can reuse it.
- *TUI.* `S` in the issues modal (beside `s`): off → 3h → 1h → 1d → off. A box
  under the modal with three sparklines (`cli.IssueStatsSparkline`, eight block
  heights, each line scaled to its own largest bucket, which is printed beside
  it with the window total). It re-counts whenever the list re-reads (on `Y`
  and on every issue event). `issue stats` on the TUI command line prints the
  CLI's table.
- *Cost, measured* on a loopback dummy harness holding 51 issues (2026-12-10,
  one connection, median of 15 runs, a throwaway Go program over `cli.Client`
  that was not committed): `issue stats` — 1 round trip, 10.5 ms, 2,195 bytes
  on the stream; `issue ls` + 51 × `issue show` — 52 round trips, 211.6 ms,
  12,059 bytes. Off loopback each extra round trip costs a network round trip.

**Surface walk** (`surface-parity-checklist` 1–39 for the new verb; S1–S6 do not
fire: no agent preset, argv, credentials or launch environment changes):

| Item | Verdict | Evidence / reason |
|---|---|---|
| 1, 2 | done | One row in `cli/verb/table.go` (`issue stats`), its grammar in `cli/verb/issue_stats.go` (`IssueStatsBucket`, `ParseIssueStatsSince`, `issueStatsValidate` for the 1000-bucket bound). CLI, TUI and WebUI command lines, wasm and MCP parse from it. |
| 3 | done | Items 4–6. |
| 4 | done | `S` in `inIssuesModal` (`tui/issues.go`), the modal's key line, and the `Y` row's long help in `tui/keys.go`. |
| 5 | n/a | No picker or form: the panel has no input but `S`. |
| 6, 34a | done / omitted | New page: the 統計 view with three `<select>`s, as the other manage screens' selects, reached by **📈 統計** on the Issues screen. Old page: omitted (frozen while both pages run); `issue stats` on its command line. |
| 7 | done | `WebUIDispatch{Fn: "issueStats"}`; `cmdline.js` `case "stats"`. |
| 8 | done | `cmd/harness-webui-wasm/issue_stats.go`: `issueStats(tokens)`, `issueStatsRows()`, `issueStatsCompute(rows, tokens, nowMs)`; tokens parsed by `verb.ParseCmdIssueStats(verb.WebUI, …)`. |
| 9, 26 | n/a | Not authority. |
| 10, 29, 30 | done | The result is the table itself (heading names bucket, window, repo, `N of M issues`); TUI cmdline to `a.cmdresult`, WebUI command line to its output. |
| 11–14, 16–21, 18a | n/a | No task or runner field. |
| 15 | done | `cli/verb/caps.go`: `issue_edit` and `issue_decide` name `issue ls / show / stats` (the `issue_decide` text did not name ls / show before). |
| 22, 23 | n/a | No dialog prefill; the wasm answers raw numbers and ns strings, not labels. |
| 24, 25, 33 | done | One path. An unknown `--bucket` or a bad `--since` is refused with the grammar's words; a window over 1000 buckets is refused, not cut (a caller that builds the action itself is clamped to the newest 1000 buckets). |
| 27, 28a | done | One request build (`Client.IssueStatsRows`) and one count (`ComputeIssueStats`) for every surface. |
| 28 | n/a | Nothing persisted; `closed_at` is derived from the stored history. |
| 31 | done | Every bucket prints its zeros; the text and JSON always carry every bucket; the TUI prints `max 0`. |
| 32 | done | The browser serializes its selects to tokens (`issueStatsTokens`); Go parses and counts. |
| 34 | n/a | No table whose column set varies. |
| 35, 36, 37 | done | `docs/issues.md`, `docs/tui.md`, `README.md`'s docs table; the three `supervising-workers` copies; this amendment. |
| 38 | n/a | No live screen rendering. |
| 39 | done | The operator's decision, line by line: the verb and its flags, the closed definition in `--help`, server side + the measured cost, the 統計 view (columns, line, kit SVG, selects, empty state, 390px), the TUI sparklines on `S`, the node tests (through the wasm, as above), docs, TUI help, MCP, this amendment; `0efa6051`'s list functions untouched. |

Driven on `scripts/dummy-harness.sh --agent fake --known-psk` (2026-12-10) with
51 issues, 21 closed, one reopened and closed again and one reopened and left
open:

- CLI: `issue stats` → 51 filed, 20 closed, 31 open (the reopened-and-open one
  is not closed); `--bucket 1h --since 2h --repo /src/lib` → 17 of 51;
  `--bucket 2h` refused, exit 1; `--json` carries every bucket.
- TUI (`harness-tui` in tmux, real keys): `Y`, `S` drew the box under the modal;
  `S` stepped 1h, 1d, off. At 80×24 the box fits vertically; the modal's own
  key line was already wider than 80 cells before `S stats` was added to it.
- WebUI new page (Playwright, 390×844 and 1280×800), with the issues' times
  spread over three days in the dummy's `issues.json`: the chart, the selects
  (1h, 3d, `/src/lib`), a tapped band's caption, the table view, the command
  line's `issue stats`, the empty state after every issue was removed, and a
  live re-count when an issue was filed while the view was open; no
  horizontal overflow at 390px, no console errors.

**Tests:** `server/issue_stats_test.go` (the closed definition entry by entry,
the stream within reach), `server/issue_handler_test.go` (the denial without a
bit), `authority/need_test.go`, `cli/issue_stats_test.go` (local-clock buckets
in JST, edges, open over every issue, reopen, empty, repo, grammar and bound,
argv → server → JSON), `tui/issue_stats_test.go`,
`webui/static/issue_stats_test.mjs` (the real counting through the wasm),
`next/kit/chart_model_test.mjs`, `next/manage/issue_stats_model_test.mjs`.

## Amendment — 2026-12-12 (11): `issue edit --proposal N --text T`, a proposal rewritten in place

**Added to:** the Verbs line's "`edit` (title, body, repo, agent) · `propose`
(add a proposal)". The verb list had no way to change a proposal once added,
and stated no reason for that.

**The use that was missing:** issue `7be6cca3`. A proposal written with a wrong
detail stayed, and the correction had to be a new proposal, so with D11's cap
of 8 a few corrections used up the issue.

**Decided by the operator (2026-12-12, the decision on that issue):** `issue
edit --proposal N --text T` replaces proposal N's text in place: open issues
only, the same 1000-character bound, the number unchanged; it records an
`edited` history entry (D10) and advances `edited_at`, so `decide
--seen-edited-at` refuses a decision made on the earlier read. No delete and no
reorder (either would shift the numbers a decider read). Needs `issue_edit`.
CLI, TUI form and WebUI form in step; a wire change.

**Claude's details, each cheap to reverse:**

- *Wire.* `IssueEditRequest` takes `proposal_present :u1` from `reserved` and
  appends `proposal :u8` after `agent_args`, last. The new text rides the
  existing `IssueBody.text`, which edit refused until now. The handler refuses
  (`bad_body`): a text with no proposal named, a proposals list (that is
  `new` / `propose`), a rewrite with no text or an empty one, and a number the
  issue does not hold (`the issue has no proposal N`, decide's words). A
  rewrite combines with the other edit flags in one request and one history
  entry.
- *Who the proposal names.* The rewritten proposal's `by` / `by_kind` become
  the editor's: its text is now the editor's words. The original writer stays
  in the `proposed` entry of the history.
- *The history entry* is `edited` with the message `proposal [N] rewritten`.
  The old text is not kept: keeping it would put up to 4000 more bytes in each
  entry, against D24's size estimate, for something the operator did not ask
  for.
- *One proposal per edit.* The wire names one. The TUI and WebUI forms show
  every proposal and refuse, before sending, a submit with two changed (`an
  edit rewrites one proposal; submit one, then edit again`) or one emptied.
- *Grammar.* `--proposal` needs `--text`, and `--text` needs `--proposal`
  (`issueEditRequires`); both are in edit's `AtLeastOne`, so a lone `--text`
  is told it needs `--proposal`. `issueEditValidate` refuses a number ≥ 8 and
  an empty text.
- *TUI.* The `E` form has a `proposal [N]` row per proposal, filled with its
  text. Building it showed that `textinput.SetValue` turns a newline into a
  space, so the form now compares each row with what the row showed when
  opened, not with the stored text. Before this, any edit of an issue whose
  body had a newline also re-sent the body, flattened. A rewritten proposal
  is one line, like everything typed into that form.
- *WebUI.* New page: the ✎ Edit form (`compose.js`, `edit-issue:<id>`) shows
  a **Proposal [N]** box per proposal; `issueEditTokens` (shared with the old
  page) turns one changed box into `--proposal N --text T`. Old page: its edit
  dialog is frozen; the flag works on its command line.

**Surface walk** (`surface-parity-checklist` 1–39 for `--proposal` / `--text`
on `issue edit`; S1–S6 do not fire: no agent preset, argv, credentials or
launch environment changed):

| Item | Verdict | Evidence / reason |
|---|---|---|
| 1, 2 | done | Two rows in `issueEditFlags`, `Requires` both ways, `AtLeastOne` extended, `issueEditValidate` (`cli/verb/issue.go`, `cli/verb/table.go`). CLI, TUI and WebUI command lines, wasm and MCP parse from them. |
| 3, 5 | done | TUI `E` form proposal rows (`tui/issueform.go`). |
| 4 | n/a | No new key: `E` already opens the form. |
| 6, 34a | done / omitted | New page: a textarea per proposal in the edit form, as the body's. Old page: omitted (frozen); command line only. |
| 7, 8 | done | No new path; `IssueOptsFromEdit` reads the two fields. MCP's `issue_edit` schema gains `proposal` and `text` (`mcp_tools_golden.json`). `webui/static/issue_test.mjs` runs `issue edit … --proposal 1 --text …` through the page's command line. |
| 9, 26 | n/a | Not authority. |
| 10, 29, 30 | done | `issue edit <id>: changed proposal [N] (rewritten in place)`, to TUI `cmdresult` and WebUI `report`. |
| 11–21, 18a | n/a | No task or runner field. `issue show` prints the new text under the same number and the editor as `by`. |
| 15 | n/a | No new verb: `issue_edit`'s description already names `issue edit`. |
| 22, 23 | done | Both forms fill from `issueShow`'s raw proposal texts, not labels. |
| 24, 25, 33 | done | `proposal_present` tells "no rewrite" from "rewrite proposal 0". Per path: edit (rewrite in place), new / propose (unchanged), decide (unchanged; a rewrite since your read answers `changed`). Every refusal is an error. |
| 27, 28a | done | One request build, `cli.issueEditRequest`; CLI, TUI (`EditAction`) and wasm reach it through `IssueOpts`. |
| 28 | done | `issues.json` already stores proposals with text and writer; no field added, so an older file reads unchanged. |
| 31 | n/a | Nothing new is displayed by value. |
| 32 | done | The browser builds tokens only; Go parses them. |
| 34, 38 | n/a | No column set or screen rendering changes. |
| 35, 36, 37 | done | `docs/issues.md`; the three `supervising-workers` copies; this amendment. `docs/tui.md` / `docs/webui.md` name `E` / ✎ Edit and link to `docs/issues.md`. |
| 39 | done | The decision, point by point: in place, open only, the bound, the number, the `edited` entry, `edited_at` → `changed`, no delete or reorder, `issue_edit`, the CLI, the TUI form, the WebUI form (new page; old page's form the recorded omission), the wire. |

Driven on `scripts/dummy-harness.sh --agent fake --known-psk` (2026-12-12),
one issue with three proposals:

- CLI, in the help's spelling: `issue edit <id> --proposal 1 --text "pin the
  seed to 42"` → `[1]` rewritten, `[0]` and `[2]` unchanged, `edited by cli
  proposal [1] rewritten`; `issue decide --proposal 1 --seen-edited-at <the
  edited_at read before the rewrite>` → `changed`, exit 1; `--proposal 3` of 3
  → `bad_body: the issue has no proposal 3`; `--proposal 1` alone, `--text x`
  alone and `--text ""` refused by the grammar.
- TUI (`harness-tui` in a tmux PTY, real keys): `Y`, `E`, edit the `proposal
  [2]` row, submit → `[2]` rewritten `(by tui)`, result line in `cmdresult`;
  two rows changed → the form's refusal, nothing sent.
- WebUI new page (Playwright, its default viewport, then 390 wide): ✎ Edit showed a box per
  proposal; two changed → the refusal on the form; one changed → saved, the
  detail showed `[0] retry it twice` and `edited by webui proposal [0]
  rewritten`; no console errors, no sideways scroll at 390.

`scripts/wire-skew-check.sh e4534200`: PASS. The old and new binaries accept
each other's hello both ways. Only the server and the clients decode
`IssueEditRequest` (no file under `runner/` names it). An old server's handler
refuses an edit body that carries a text ("edit changes the title and body
only"), so a new client's rewrite sent to an old server is refused, not
applied without its proposal. That last point is read from the old handler,
not measured.

**Tests:** `server/issue_proposal_edit_test.go` (the refusals, the writer,
the entry, `edited_at`), `cli/issue_proposal_edit_test.go` (grammar → request
bits, proposal 0 present; argv → server → `issue show` text and history → a
stale decide answers `changed` → the refusals → `not_open`),
`tui/issue_proposal_edit_test.go` (one row → the action, two → refused,
emptied → refused, untouched multi-line body and proposal not sent),
`webui/static/issue_test.mjs`.

## Amendment — 2026-12-12 (12): a decision's task reads its own issue

**Added to:** D7 (`issue ls/show` need `issue_edit` or `issue_decide`) and D14
(the prompt).

**The problem:** issue `6de720e0`. The prompt a decision builds carries the
filer's body and the decision text, not the other proposals or the history, and
a task started with no grant (D15: a decision naming no authority grants none)
could not `issue show` its own issue. Each attempt was refused and recorded as a
pending caps request for `issue_edit` (seen 2026-12-12 with count 5), and
approving it would have granted file / edit / close / rm over issues.

**Decided by the operator (2026-12-12, the decision on that issue):** a task
started or resumed by a decision may `issue show` the issue it was started for
(the `issue_id` its task row carries), only that one, with no bit; others still
need `issue_edit` or `issue_decide`. Reach is computed from the task row, not
from a scope.

**Claude's details, each cheap to reverse:**

- *Where.* The IssueShow route defers `ClauseIssueRead` (marker
  `gate.IssueReadClause`); `handleIssue` asks `gate.Principal.OwnIssue` first
  (the task row's issue through a new `Facts.IssueOfTask`, which reads
  `IssueStore.IssueOfTask`, the source of the listing's `issue=` column), and
  for any other issue runs `RequireClause`, whose refusal goes through
  `denyTaskControl` and is still recorded as a caps request. `ls`, `stats` and
  the `issues.status` stream are unchanged.
- *A held bit never narrows it.* The own issue is shown whatever the bits'
  reach, so a task holding `issue_edit` with the default subtree scope still
  reads an operator-filed issue it was started for.
- *Which issue, for a task in several.* The one the row names (Amendment 5's
  rule: the issue whose newest entry the task is, else the one created last). A
  task resumed by a second decision reads the second issue and no longer the
  first.
- *A live record is required:* the operator (who reads everything anyway), a
  pruned task and a credential whose key was replaced have no own issue.
- *The prompt says so.* D14's template gains one line after "Carry out…":
  ``The whole issue (every proposal, the history) is `harness-cli issue show
  <id>`, which this task may run without any capability.``
- No wire change: the request, the answer and the denial are the existing ones.

**Tests:** `server/issue_own_show_test.go` (own issue shown with no bit and not
recorded; another issue refused naming `issue_edit` and recorded; `ls` still
refused; a task no decision started refused; a resumed task reads the issue its
row names; a bit holder reads an own issue outside its reach),
`TestIssuePromptTemplate`.

## Amendment — 2026-12-12 (13): `issue_view`, a bit that only reads

**Added to:** D6 (two issue bits) and D7 (`issue ls/show` need `issue_edit` or
`issue_decide`; there is no read-only bit).

**The use that was missing:** a reader of the tracker — a task told to read
issues, or a refusal recorded as a caps request — could be given only
`issue_edit` (file, edit, close, rm) or `issue_decide` (start tasks). Issue
`6de720e0` named that gap; Amendment 11 covers only a decision's own task.

**Decided by:** the task that decided issue `6de720e0` (task `60542da9`, the
supervisor relaying it), 2026-12-12: `issue_view = 0x4000000000`, the 39th bit,
`all` widened to `0x7fffffffff`; `issue ls` / `show` / the events stream accept
`issue_edit`, `issue_decide` or `issue_view` with today's reach; named in the
caps listing, the TUI authority picker, the WebUI permissions screen and the
docs; a separate commit from Amendment 11.

**Claude's details, each cheap to reverse:**

- *`stats` too.* It is gated as `ls` (`ClauseIssueRead`, Amendment 10), so it
  accepts the new bit with no further change.
- *A read refusal now names and records `issue_view`.* `ClauseIssueRead`'s
  `Report` moves from `issue_edit` to `issue_view`, and `authority.Least`'s
  issue family is `issue_view < issue_edit < issue_decide`, so a refused read
  lands on the caps-request list as the bit that only reads.
- *Reach.* `issue_view`'s own scope joins the read reach exactly as the other
  two bits' do (`IssueReadReach(IssueViewCap, IssueEditCap, IssueDecideCap)`):
  `--scope-for issue_view=global` reads every issue and acts on none.
- *Audit.* Tier weak; scoped; "also done by" `issue_edit` and `issue_decide`.
- *Surfaces.* The TUI picker and the WebUI chips list `cli.GrantableCaps()`
  (`harness.capList` in the browser), so the bit appears there without a
  per-surface edit; the browser carries it through `capHas` / `capOr` /
  `capXor` on BigInts (tested at 2^38). The WebUI's "issue を見張る" preset is
  unchanged (`issue_edit`: a watcher files); its comment no longer claims
  `issue_edit` is the narrowest read.
- *Wire.* An appended `Capability` value and a widened `all`. A task granted
  `all` before this holds the old number, without `issue_view` (the safe
  direction, as for every widening). `scripts/wire-skew-check.sh` is run
  before landing; the server restarts first.

**Tests:** `server/issue_view_test.go` (ls / show / stats with `issue_view`
only, within its subtree; new / edit / close / decide refused; its scope
widens the read; a read refusal records `issue_view`),
`TestIssueCentralCapDenials`, `authority/need_test.go`, `least_test.go`,
`runner/protocol/capability_test.go`, `webui/static/issue_test.mjs`.

## Amendment — 2026-12-12 (14): `decide` takes `session new`'s options, minus a stated list

**Replaces:** D13's "Further run flags are not offered in this change" (Claude,
no reason and no condition for revisiting), which Amendments 5–8 had widened
piecemeal (`--task`, `--resume-conversation`, `--agent`, `--agent-arg`) while
`issueDecideFlags` stayed an allowlist (`issueDecideAuthority`) under a comment
that said "the same words as `session new`, minus what a decision cannot
carry".

**The use that was missing:** issue `b622841c`. A decision's run had the
server's default end conditions (`decideIssue`: turn end `any`, quiet and
blocked 5m), and `decide` offered no `--turn-end` / `--quiet` / `--blocked` /
`--queue-timeout`, so nothing but prompt text could keep a worker from being
ended at a turn end — e.g. while it waits on a background shell call. `schedule
new` already takes `session new`'s options minus seven, each with its reason
(`scheduleOff`), held by `TestScheduleFlagsAreSpawnFlags`.

**Decided by the operator (2026-12-12, the decision on that issue):** follow
`session new` minus a stated exclusion list, as `schedule` does; make `issue
decide --help` state which `session new` options it does not take and why; and
add a sentence to the started task's prompt telling it what ends its run,
naming no tool, saying that the quiet, lifecycle and program-status signals
each end the run.

- **The rows.** `issueDecideFlags` is the decision's own six flags
  (`--proposal`, `--text`, `--drop`, `--seen-edited-at`, `--task`, `--deliver`)
  plus every `spawnFlags(spawnSessionNew)` row not in `issueDecideOff`, as the
  same `Flag`, with the help of `--agent`, `--agent-arg`,
  `--resume-conversation`, `--deadline`, `--queue-timeout` and `--oneshot`
  rewritten for a decision and `--queue-timeout` given a presence (a decision's
  default is 1h, so `0` = none is an answer). `issueDecideOff`, with the reason
  each line of the help prints:

  | Not taken | Why |
  |---|---|
  | `--repo` | the task runs in the issue's repo (`issue edit --repo`), or with `--task` in that task's |
  | `--resume` | `--task` names the ended task a decision resumes |
  | `--exact` | an exact resume keeps the recorded prompt, and a decision's prompt is always the issue and the decision |
  | `--x11`, `--x11-display` | a background run has no client to host the X tunnel |
  | `--detach`, `--background`, `--foreground` | every decision's run is a background run |
  | `--prompt` | the prompt is the issue and the decision (`--proposal`, `--text`) |

  `TestIssueDecideFlagsAreSessionNewFlags` holds both this list and the list of
  rows whose help or presence differs; a new `session new` flag reaches
  `decide` unless the list is argued in that test. `issueDecideExclusive` /
  `issueDecideRequires` take `session new`'s own rules among the flags a
  decision takes (so `--pty` with `--stream`, `--record` with `--no-record`, …
  are refused by the same rule), plus a drop against every task-shaping flag.
- **The help.** `issueDecideOffNote()` is a `Notes` line generated from
  `issueDecideOff` in `session new`'s declared order, so the help and the list
  cannot disagree (`TestIssueDecideHelpNamesTheExclusions`). A second note says
  what ends the run and its defaults.
- **The prompt.** `issueRunEndSection` ends the prompt after the Delivery
  section: "Run ending: this is a background run." then, for a run whose turn
  end is not `off`, the signals its condition names — the screen showing no new
  output for the quiet time, the agent's lifecycle reporting idle, the program
  status reading idle or done — "Each of these alone ends the run" when more
  than one, and that work must finish inside the turn (builds and tests in the
  foreground, never a turn ended to wait for something that reports back
  later); for `off`, "The end of a turn does not end it." Then the deadline and
  the wait on a human. It names no tool, and it is built from the run's
  resolved conditions, so it cannot claim a signal the run does not end on.

**Claude's details, each cheap to reverse:**

- *Wire.* `IssueDecideRequest` had no reserved bit left, so it appends one
  unconditional two-byte flag group after `agent_args` (`quiet_present`,
  `blocked_present`, `queue_timeout_present`, `turn_end_present`,
  `kind_present`, `size_present`, `record_set` / `record`, `pty_set` / `pty`,
  `layout_present`, five reserved bits) and the fields they gate, read as
  `ScheduleSpec`'s are. An old client's decide lacks the group, so a new
  server cannot decode it (an old server reading a new client's was not
  measured): decide is client → server only, so the CLI, the TUI and the page
  (wasm) are rebuilt with the server; no runner decodes it.
- *Size.* The clients send the `--rows` / `--cols` default (40x120), as a
  background open does; `--rows 0 --cols 0` sends none. Absent on the wire is
  no size, as before.
- *Recording.* `--record` is a central gate clause (`ClauseRecordOn` with
  `Report: record_persist`, so the refusal is a permission denial naming the
  bit, as the decision's spawn and resume are; an open's is its own status).
  Over a `--task` task the handler also needs the task in `record_persist`'s
  scope. Naming neither takes the server's `--record` default, as an open
  does — a change: a decision's run was never recorded before — except that a
  resumed task outside `record_persist`'s scope is then not recorded, where an
  open would be refused: the decider asked for nothing. A stream session is
  never recorded.
- *Layout* needs `worktree_mode`, denied by the handler naming the bit; with
  `--task --resume-conversation` a layout that moves the directory is refused
  by the store as on `session new --resume`, which a decision reports as
  `bad_body` with `start_refused`.
- *Refusals that are shapes, not bits* — a kind that is no session kind, a
  turn end the kind cannot report (`quiet` / `program` on a stream), a
  duration out of range, `--pty` on a stream — are `bad_body` with the open's
  message: `IssueStatus` has no `kind_unsupported` / `turn_end_unsupported` /
  `pty_stream`, and adding them buys a client nothing it can act on.
- *TUI.* Nine text rows (`kind`, `turn end`, `quiet`, `blocked`, `queue`,
  `pty`, `record`, `worktree`, `inject`), as the background form's text
  fields, read by building `issue decide`'s flags and parsing them with the
  verb (`IssueFormModel.runOpts`), so the form has no second reader. With them
  the form is taller than 24 lines, so it scrolls: `issueFormWindow` shows the
  rows around the cursor with `↑ n more` / `↓ n more`.
- *WebUI.* New page only: a fold **実行の条件と形** in `DecideForm` with the
  新規作成 form's own controls (its `Select`, `TRI` and `TURN_END`, now
  exported from `compose.js`); `issueDecideRequest` (shared) turns them into
  tokens, so the old page's command line takes them too. The old page's dialog
  is frozen.

**Surface walk** (`surface-parity-checklist` 1–39 for the taken `session new`
rows on `issue decide`; S1–S6 do not fire: no preset, argv template or launch
environment changes):

| Item | Verdict | Evidence / reason |
|---|---|---|
| 1, 2 | done | `issueDecideFlags` / `issueDecideOff` in `cli/verb/issue.go`; the rules are `session new`'s, filtered (`issueDecideExclusive`, `issueDecideRequires`); `--turn-end` is checked in `issueDecideValidate`. CLI, TUI and WebUI command lines, wasm and MCP parse from the row. |
| 3, 5 | done | TUI decision form rows (`tui/issueform.go`). |
| 4 | n/a | No new key. |
| 6, 34a | done / omitted | New page: the fold, with the 新規作成 form's selects and duration fields. Old page: omitted (frozen); its command line takes them. |
| 7, 8 | done | No new path; `IssueOptsFromDecide` reads the new action fields; MCP's `issue_decide` schema gains them (`mcp_tools_golden.json`). |
| 9, 26 | n/a | No session default feeds a run option; a resume (`--task`) takes only what the decision names. |
| 10, 29, 30 | n/a | The result line is unchanged: the run's options show on the task (`ls`), not on the decision. |
| 11–23, 18a | n/a | No new task or runner field: kind, conditions, PTY, recording and layout already show on `ls`, `ls --json`, the TUI detail and the WebUI row. |
| 15 | done | `cli/verb/caps.go`: `record_persist` names `issue decide --record`, `worktree_mode` an issue decision's start or resume. |
| 24, 25, 33 | done | Presence bits on the wire; per path: create, `--task` (the store's rules for a resume), `--drop` (each refused, `issueDropShape`). `--queue-timeout 0` is none, unnamed is 1h. |
| 27, 28a | done | One request build (`cli.issueDecideRequest`) behind `IssueOpts`; the TUI form reaches it through `IssueOpts.WithRunOf` over `IssueOptsFromDecide`, the WebUI through tokens. |
| 28 | n/a | Nothing new persisted on the issue: the run's options are the task's (its WAL events already carry them); a crash before the creation is `start_lost`, decided again. |
| 31 | n/a | No value is displayed by this change. |
| 32 | done | The browser serializes its controls to the verb's tokens; Go parses. |
| 34 | n/a | No column set varies. |
| 35, 36, 37 | done | `docs/issues.md`, `docs/tui.md`; the three `supervising-workers` copies; this amendment and D13's row. README names no decide flag. |
| 38 | n/a | No screen rendering. |
| 39 | done | The decision, point by point: the exclusion list with reasons (code, help, test), `--help` naming it, the prompt sentence with the wording note, every surface. |

**Tests:** `cli/verb/issue_decide_flags_test.go` (the rows are `session new`'s,
the two lists, the help names every exclusion with its reason, `session new`'s
rules and the drop's refusals through the parser), `authority/need_test.go`
(`--record` needs `record_persist`), `server/issue_run_test.go` (the handler
reads every option, naming nothing keeps the defaults, the shapes a background
open refuses, `--record` and a layout denied naming their bits),
`server/issue_drop_test.go` (a drop refuses each), `server/issue_start_test.go`
(`TestDecideRunOptionsReachTheTask`, `TestIssueRunEndSection`,
`TestIssuePromptTemplate`), `tui/issues_test.go` (`TestIssueDecideFormRunRows`,
`TestIssueDecideFormFitsTheTerminal`), `webui/static/issue_test.mjs`.

## Amendment — 2026-12-16 (15): the issue archive

**Amends:** D24 (retention: 200 issues, `issue rm` is the only way out) and D5
(`closed` leaves by reopen or rm). The design, its decisions, the surface walk
and the tests are in their own spec,
`2026-12-16-issue-archive-design.md`; this entry only points there so this one
does not contradict the shipped behaviour.

**Why:** the 200 cap was reached within a week of the tracker's use, and the
only way to file again was to delete closed issues, which loses the record.

## Amendment — 2026-12-18 (16): reading an issue follows the issue bits' scope only — the visibility half of Amendment 2 is withdrawn

**Replaces:** Amendment 2's "*Seeing* … is the visibility rank, or the action
scope of a held issue bit", D21's "*seeing* (ls, show, events → the visibility
rank, or either held bit's scope)", and "an operator-filed issue … is reached by
a global rank only". Built as `Principal.IssueReadReach` OR-ing the caller's
visible set (`authority.VisibleSet`: the visibility rank, every `vis-ids:` id,
and every id any per-bit override names) with the issue bits' scopes.

**The fact that moved it:** operator, 2026-12-18. A task that already held an
issue bit was given `board_peer` over one other task (`--scope-for
board_peer=ids:<X>`) so it could report to X, and could then list and show X's
issues. The grant said nothing about issues. The same hole opened for a global
visibility rank, a view-only id, and an id named for any other bit. The task
being visible says it may be looked up; it does not say its issues may be read.

**Decided by:** operator, 2026-12-18: issue reading follows the scope of the
issue bits (`issue_view`, `issue_edit`, `issue_decide`) and nothing else. The
visible set must not grant it. (Amendment 2's visibility half was Claude's
shape under an operator-decided direction; D21 itself is `Claude`. The schedule
path it was said to mirror reads through the action scope of `schedule_edit` /
`schedule_run` only, so the "as a schedule is" reason did not hold for this
half.)

- `IssueReadReach(bits…)` is the OR of `IssueActReach(bit)` over the held issue
  bits and nothing more. `--scope-for issue_view=global` is how a task reads
  every issue and acts on none. A scope written for a bit the task does not
  hold reaches nothing, as before.
- `--scope global/subtree` still lets a task see every task; it no longer lets
  it read every issue. Operator-filed issues are reached only by an issue bit
  whose scope is global.
- Unchanged: acting (`IssueActReach`), `OwnIssue` (a decision's task shows its
  own issue with no bit), the bit gate (`IssueReadCaps`), default scope
  (subtree), and "out of reach answers `no_such_issue`".
- Not an `n/a` for schedules: the same four paths (global visibility rank,
  view-only ids, `board_peer` override ids, another bit's action ids) were run
  against `schedule ls` / `show` and read nothing
  (`server/schedule_reach_visibility_test.go`).

**Tests:** `server/issue_reach_scope_test.go` replaces
`TestIssueGlobalVisibilityReadsEverythingActsOnOwn` (which pinned the withdrawn
behaviour: a global visibility rank listed every issue) with
`TestIssueGlobalVisibilityRankDoesNotOpenIssues`, and adds
`TestIssueTaskIDsInAGrantDoNotOpenThatTasksIssues` (board_peer override ids,
view-only ids, another bit's action ids) with the control
`TestIssueTaskIDInAnIssueBitsScopeOpensThatTasksIssues`. Run against the code
before this change, the replaced and the new refusal tests fail (the global rank
listed three issues, each id path listed the other task's issue).

Surface walk: no wire, flag or field changes; the three UIs read through the
same server path, so the change reaches CLI, TUI and WebUI together. Help and
docs that stated the old rule are corrected: `cli/verb/caps.go` (`issue_edit`,
`issue_view`), the `issue ls` help in `cli/verb/table.go`, `docs/issues.md`.
Effect on a running server: none until the server restarts (a deliberate
restart holds and re-adopts live tasks).

## Surface audit

The numbered `surface-parity-checklist` 1–39, walked once at the end of the
feature (Task 9). `done` names the file; everything not a field of a task or
runner reads `done` for the feature's own surfaces.

| Item | Verdict | Evidence / reason |
|---|---|---|
| 1 | done | `cli/verb/issue.go`, rows in `cli/verb/table.go` (`go generate ./cli/verb`); CLI FlagSet, TUI `parseViaSpec` and `harness.parseCommand` all read them. |
| 2 | done | "needs at least one of proposal / text", `--deadline` bounds and the text limits are in the verbs' `Build` (`cli/verb/issue.go`), not in a surface; `issueDecideRequest` in `webui/static/issue_models.js` only calls `parseCommand` on the built tokens. |
| 3 | done | Buttons, keys and pickers: items 4–6 and 9. |
| 4 | done | `tui/keys.go` `mainKeys.Issues` (`Y`) plus a `mainKeyBindings` row; the modal's own keys are `inIssuesModal` in `tui/issues.go`. |
| 5 | done | `tui/authoritypicker.go` `PickerModeIssue` (`OpenIssue`) edits the decision form's authority; `tui/issueform.go` is the form. |
| 6 | done | `webui/index.html` `#issues-modal`, `#issues-btn`, the compose **issue** tab; `webui/static/main.js` handlers. Proposal choice is buttons, free text a textarea, deadline a field; authority reuses the 権限 panel (34a). |
| 7 | done | `WebUIDispatch.Fn` on every issue row; `main.js`/`cmdline.js` `case "issue"` routes each sub-path; `TestEveryWebUIVerbDeclaresDispatch` and the page's startup check hold. |
| 8 | done | `cmd/harness-webui-wasm/issue.go`: nine `harness.issue*` functions (`issueNew` … `issueShow`); `Bound` crosses as token arrays parsed by `verb.ParseCmd*(verb.WebUI, …)`. |
| 9 | done | TUI `App.sessionCaps`/`sessionScope` feed the decision form (`tui/issues.go` `onIssueDecide`); WebUI `composeForm()`'s authority block feeds `issueDecideRequest` (`main.js`). |
| 10 | done | Results: CLI stdout, TUI `a.cmdresult`, WebUI `appendCmdOutput`; each takes the line from `cli/issue.go`. |
| 11 | done | `cli/list.go` `issue=<id8>` beside `schedule=`; `issue ls` rows from `cli.IssueRowLine`. |
| 12 | done | `ls --json` `issue_id` (`cli/list.go`); `issue ls --json` carries every field. |
| 13 | n/a | `whoami` prints capability names from the shared catalog, which has both new bits; no issue field of its own. |
| 14 | done | `session ls` rows share `ls --json`'s task struct (`cli/list.go`), which carries `issue_id`. |
| 15 | done | `cli/verb/caps.go` `CapDescription` names both bits and the verbs each authorizes; `harness-cli caps` lists them (`issue_edit 0x800000000`, `issue_decide 0x1000000000`). |
| 16 | omitted | TUI tasks table has no issue column, as it has none for `schedule=`; the `From` cell reads `issue` and the detail popup names the issue (item 17). Narrow table, over-subscribed. |
| 17 | done | `tui/detail.go` `formatTaskDetail` prints `issue:` with the full id. |
| 18 | n/a | No runner field. |
| 18a | n/a | No runner field. |
| 19 | omitted | Picker rows are for choosing a task to authorize; an issue is not one. |
| 20 | done | `main.js` row `metaText` carries `issue=<id8>` via `taskIssueModel`. |
| 21 | done | The task sheet's `issue:` row and **⚑ Issue** button (`main.js`). |
| 22 | done | The edit form is filled from `issueShow`'s raw values (`editIssueInDialog`); the decision form needs no prefill (authority is read live from the panel). |
| 23 | done | `cmd/harness-webui-wasm/main.go` task JSON `issueId`; issue list/detail JSON from `issue.go`. |
| 24 | done | `decide`: proposal alone, text alone, both (text added after the proposal), neither refused; `edit`: only named fields change, `--body ""` empties; `--key` is `new` only (not on `edit`); authority flags exist only on `decide`. Each is in `cli/verb/issue.go` help. |
| 25 | done | `issue edit` tells "not given" from "empty" by presence bits: `repo_present` / `agent_present` in `IssueEditRequest` and `title_present` / `body_present` in `IssueBody` (`runner/protocol/message.bgn`), so `--body ""` empties and an omitted flag keeps. |
| 26 | done | The decision form's authority default is the surface's session default and is shown before sending; a decision is not a resume, so nothing inherits silently. |
| 27 | done | One request builder, `issueDecideRequest` in `cli/issue.go`, behind `Client.IssueDecide`; the CLI verb, the TUI form (`TestIssueDecideSubmitGoesThroughTheVerb`) and the wasm bridge all reach it through `IssueOptsFromDecide`. The WebUI's `issueDecideRequest` (`issue_models.js`) only builds the token line. |
| 28 | done | `issues.json` is a new file (`version: 1`), so there is no older record to replay; the task's issue id rides `issue_present` on `TaskInfo` and its WAL event (`message.bgn`), absent when no issue started it. |
| 28a | done | One `TaskControlRequest` build for decide (`cli/issue.go` `issueDecideRequest`); the three surfaces differ only in how they fill `IssueOpts` (tests: `tui/issues_test.go` `TestIssueDecideFormSubmitsProposalAndText`, `webui/static/issue_test.mjs`). |
| 29 | done | Results name the target and the change: `issue decide <id>: started task <id8>`, `issue close <id8>: dropped`; `exists` names the existing id. |
| 30 | done | WebUI `appendCmdOutput`; TUI `a.cmdresult`. |
| 31 | done | `proposals=0` and `tasks=0` print on every row; `filed=` and the history show zeros. |
| 32 | done | The decision's authority is serialized by `cli` (flags) and parsed by `parseCommand`; the browser builds tokens, not a grammar of its own. |
| 33 | done | `decide` with neither proposal nor text errors with the grammar's words; `--deadline` out of range errors; a typed `--caps` beyond the decider's is dropped by the server's attenuation as for `session new` (stated in help). |
| 34 | n/a | The modal's rows are one fixed column set. |
| 34a | done | Form controls match their neighbours: proposals are buttons, caps/scope are the 権限 panel's chips and radios; the filing form's repo/agent are the compose dropdowns. |
| 35 | done | `README.md` (Documentation table, clients line); `docs/issues.md` new; `docs/tui.md`, `docs/webui.md`, `docs/capabilities.md` and `docs/schedules.md` updated. |
| 36 | done | `runner/agentskills/supervising-workers/SKILL.md` ("Filing issues", granular names) and both mirrors, byte-identical. |
| 37 | done | This amendment and audit. |
| 38 | n/a | No screen-rendering change. |
| 39 | done | The Surfaces paragraph against the code: CLI verbs, TUI (modal, see Amendment), WebUI dialog + **issue** tab + command line + wasm request builders all shipped; the sketch's `[open ▾]` filter is `omitted` above. |

Agent-launch audit S1–S6 does not fire: no agent preset, argv, credentials,
launch environment or addressing contract changed.

## Amendment — 2026-12-24: `--group key-prefix`

**Added to:** Amendment 2026-12-10 (9), whose `--group` takes a word so that a
later grouping is a new word. The operator could not read a long list by kind
(2026-12-24); the key names it, before its first `:`.

- `verb.IssueKeyPrefix(key)` is the key up to and including the first `:`, so a
  heading is what `--key-prefix` takes. A key with no `:` and an absent key are
  one group, `-`, last. Display side only, no wire change.
- `GroupIssueRowsByRepo` / `IssueRepoGroup` / `IssueRepoHeading` became
  `GroupIssueRows(rows, by)` / `IssueGroup` / `IssueGroupHeading`: one grouping
  for both. `--json` names the value `key_prefix`, and `repo` as before.
- TUI: `g` steps repo → key prefix → none, so leaving the repo grouping takes
  two presses. New WebUI: a second toggle, **key でまとめる**; one grouping at a
  time. The bridge's `issueList` takes the `--group` word in `group`, and a
  group's `repo` is now `word`. The old page has none (frozen).
- The WebUI command line, on both pages, passed only `--json` and `--state` to
  the bridge: `--repo`, `--key-prefix`, `--group` and `--archived` were accepted
  and ignored since they were added. All six are passed now.
- Not built: an order by importance. It needs a stored field (wire and WAL).

## Amendment — 2026-12-30: the authority and run fields of `IssueDecideRequest`

**Replaces:** Amendment 14's "*Wire*" item (a flag group and the fields it
gates). `IssueDecideRequest` carries its authority as a `GrantBlock` and its run
options as a `RunOptions`, the formats an open and a schedule use too, and
`issue_decide` has a new kind number. The defaults of an option that is not
named are unchanged. Design: `2026-12-30-shared-start-parameters-design.md`.

## Amendment — 2026-12-31: `issue stats` says where the time goes; `issue landed`

**Added to:** Amendment 10 (`issue stats` counted filed / closed / open only),
D10 (the history kinds) and Amendment 12 (what a decision's task may do with no
bit). **Replaces** Amendment 10's `IssueStatsBody` row (id, state, two times,
repo).

**The use that was missing:** issue `af608421`. The three series say that the
list grows, not why: how long an issue waits for a decision, how long its runs
take, whether old ones close at all, which kind it is, how often one is redone,
and how long finished work waits to reach the trunk — which no record held.

**Decided by the operator (2026-12-31, the decision on that issue):**

- The wire and the counting for all eight metrics are made at once, the wire
  decided one time. The CLI's `--json` and the WebUI's figures come first; the
  TUI gets a few lines, to be extended once it is known which figures help.
- A landing is recorded by a small verb `land.py` calls after its push, usable
  from any repository. It is a self-report: the landing wait is a reference
  value, always with how many of how many are known, and unknown is never 0.
- The verb's permission follows from what it means. Existing records are not
  rewritten.
- Not built: waiting-line forecasts (M/M/c), Little's law.

**Claude's details, each cheap to reverse:**

- *The row carries the history's kinds and times, not computed durations.* Every
  metric is a function of them, so a later one needs no wire change. `edited`
  and `proposed` are left out (nothing measures them), texts always, the title
  except on an issue that is not closed (the oldest-first list names it). Cost:
  32,577 bytes for 264 issues on a dummy harness, about 123 each, against 43
  before; one round trip still. A server and a client of different ages answer
  `issue stats` with a decode error, not with wrong numbers; no shim.
- *Counting* is `cli/issue_stats_flow.go` for every surface, called from
  `ComputeIssueStats`.
- *A censored wait is not dropped.* Close and decision waits use Kaplan-Meier
  with the still-open (undecided) issues as censored. The decided-only quantiles
  are shown beside it, labelled as reading shorter, because until half of the
  issues are decided the honest median is "unknown". An issue closed with no
  decision is censored at its close.
- *Unknown* is null in JSON, and counted: a history that lost its oldest entries
  (50 kept), a run with no end, a landing nobody reported. An `ended` entry the
  server wrote at its start, for a run that ended unseen, has the start's time;
  the row sends it with time 0, so the run is unknown and not days long. Stored
  entries are recognised by their message, since nothing else marks them.
- *Windows.* Pace and new-per-close cover `--since`; the rest covers every
  issue counted, since a wait over a 3-day window would hold almost no closes.
- *Filters* `--key-prefix` / `--exclude-key-prefix`, repeatable, `-` for no
  kind. The WebUI's switches are the exclusion, so a new kind is counted until
  switched off.
- *Landing* is a history entry `landed`, at the server's time, one per run (the
  first is kept; a repeat answers ok). It changes neither the state nor
  `edited_at`: a decider's read is not outdated by it. An archived issue takes
  one, as a landing may come after the 7 days. An issue with no run is refused
  (`no_run`): there is nothing it could be the landing of. So is one reported for
  a task whose run is not the newest: kept, it would be a wrong time on the
  newest run and turn that run's own report away as a repeat. No time can be passed
  in, so nothing is backfilled; the past stays unknown.
- *Permission.* `issue_edit` with the filer in its scope, or none for the
  caller's own issue. It writes a line to the issue's record and starts,
  closes and grants nothing, which is what whoever gave `issue_edit` handed
  over. `issue_decide` alone is not enough: it was given for choosing what runs.
  The own-issue exception is Amendment 12's reason again: a worker decided with
  `--deliver land` holds no bit and is the one that knows. What it can falsify
  is its own issue's landing time.
- *`land.py`* takes `--issue ID` (repeatable); without it, it reports for each
  local `harness/<task-id>` branch whose tip is among the pushed commits by
  author time, email and subject (a rebase keeps those), if the branch's reflog
  shows that commit being made on it (a branch just cut from an unpushed commit
  has landed nothing). Of 207 such branches 12
  matched the trunk's last 400 commits, since an amend or a squash changes them,
  so naming the issue is the way to rely on. A report that fails is printed and
  the landing stands.
- *Not done by the server watching the trunk:* it would need the repository's
  landing rules (which branch, squash or not) and a runner online, per repo.
- *Rollback.* A server from before this refuses to start on an `issues.json`
  holding a `landed` entry (F1's rule). Rolling back needs the file from before
  or the entries removed by hand.

**Surface walk** (`surface-parity-checklist` 1–39 for `issue landed`, the two
filters and the figures; S1–S6 do not fire):

| Item | Verdict | Evidence / reason |
|---|---|---|
| 1, 2 | done | Rows in `cli/verb/table.go`; exactly one of the issue id and `--task` is the grammar's `ExactlyOne`. |
| 3, 4 | done | The TUI's `S` is unchanged and shows more; no new key. |
| 5 | n/a | No picker or form. |
| 6, 34a | done / omitted | New page: a switch per kind, as the Issues screen's chips; the figures. Old page: omitted (frozen). |
| 7, 8 | done / omitted | `issue stats`' flags reach the page's command line; `issueStatsCompute` answers the figures. `issue landed` is on the CLI and MCP only, with the reason in its row: a landing reported by hand, later, records the wrong time, and what pushes is a script or an agent. |
| 9, 26 | n/a | Not authority. |
| 10, 29, 30 | done | `issue landed` names the issue, and says when the run had one already. |
| 11–14, 16–23, 18a | n/a | No task or runner field. |
| 15 | done | `cli/verb/caps.go`: `issue_edit` names `issue landed`. |
| 24, 25, 33 | done | Per flag in the help. `--commit` absent is an entry with none. `-` is refused nowhere: it names the issues of no kind. |
| 27, 28a, 32 | done | One request build, one count. |
| 28 | done | `landed` in `issues.json`; an older file has none, which reads unknown. |
| 31 | done | Zeros are printed; a value that is not known is null / 「不明」. |
| 34, 38 | n/a | No varying column set, no live screen. |
| 35, 36, 37 | done | `docs/issues.md`, `docs/tui.md`; `supervising-workers` and `landing-to-main` with both mirrors; `issue-loop-this-repo`; this amendment. |
| 39 | done | The eight metrics are in `--json` and on the page. The TUI has the medians and totals, not the split by kind, new-per-close or p85 (the operator's order). The CLI's text form has the buckets only; its help says that `--json` has the rest. |

**Tests:** `cli/issue_stats_flow_test.go`, `server/issue_landed_test.go`,
`authority/need_test.go`, `scripts/test_land.py`, `tui/issue_stats_test.go`,
`webui/static/issue_stats_test.mjs`, `next/manage/issue_flow_model_test.mjs`,
`next/kit/chart_model_test.mjs`.
