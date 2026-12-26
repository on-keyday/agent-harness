# Caps requests — a task asks for the bits it lacks, the operator only approves

Date: 2026-12-10. Line references are to `925d7af4`.

Status: **LANDED** (`e50a5ecc`); **amended 2026-12-10** by issue 81076d10
(D6, D11, D15–D17: the list shows pending entries by default, decided entries
expire, a task withdraws, a decider forgets); **amended again 2026-12-10** by
issue 155514e5 (D13: a pending entry is counted where the operator already
looks — `ls`, `overview`, every TUI screen, the new WebUI's `needs you` chip
and nav — still without a notification); **amended 2026-12-20** by issue
759a4d6c (D18: an approval may carry `--scope-for` / `--grant-condition`).
D1–D4, D13 and D15–D18 are the operator's. The rows marked Claude have not been shown to the operator. The
second run was told to take this spec, not the issue's proposal 0, as its
source; where the two differ is Open question 1.

## Why

Granting a task the bits it needs is arithmetic the operator does by hand: read
the refusal, work out which bit, run `caps set <id> --caps <current>,<bit>`
(`cli/capability_error.go:55-68` builds exactly that command as the remedy).
The server already knows the answer at the moment it refuses — the failing
clause of `authority.RequestNeed` names the bits that would satisfy it — but it
only logs it (`server/gate/route.go:234`, `server/task_handler.go:392`) and
answers the refused connection. Nothing durable says "task X was refused for
bit B", so the operator learns of it only if the agent writes to
`chat.operator`.

Issue e979787b decided the client-side refusal text only; it records nothing
on the server.

## Goals

1. A task can ask for the bits it lacks, with a reason: a **caps request**.
2. Every PermissionDenied a task receives is recorded in the same place,
   without the task acting (D2).
3. The operator sees each request and approves or rejects it; approving adds
   the bit. Nothing is ever granted without that act (D1).
4. A compromised task cannot bury the operator in prompts (D4).
5. CLI, TUI and WebUI reach every verb.

## Non-goals

Each line names what it forbids, so it can be reversed cheaply.

- **No scope in a request.** A task asks for bits only; "file_read but only
  on task Y" is not expressible by the asker. The APPROVER may give the range
  (D18); without one an approved bit gets the task's existing scope (what
  `caps set --caps` alone does).
- **No delegate caps, spawn limits or grant conditions in a request.** Same
  reason.
- **No push notification.** A new entry does not notify or post to the board;
  the operator sees it on the list and the badges (D13). A task that wants
  attention still uses `notify` / `chat.operator`.
- **No request on behalf of another task.** A task files only for itself.

## Anti-goals

A design that meets the goals but does this has failed:

- A bit added to a task with no approving act by the operator or a regranter.
- A refusal the operator rejected reappearing as a new prompt because the task
  kept triggering it.
- A recorded bit that grants more than the refused request needed (the
  attach-view mask, see D3).

## Facts

| # | Fact | Evidence |
|---|---|---|
| F1 | PermissionDenied is encoded in exactly two places: the gate's clause loop (`EncodeDenied`, reached from `Router.Serve`) and `TaskHandler.denyTaskControl`. Every other refusal path reaches one of them. | `server/gate/route.go:226-237,266-271`; `server/task_handler.go:389-397`; `grep -rn 'denyTaskControl(\|EncodeDenied(' server/ --include=*.go \| grep -v _test.go \| grep -v 'func '` → 16 call sites (15 + 1) |
| F2 | A `Clause` is any one of `AnyOf`; `Report` is what PermissionDenied names and may be a mask (`same()` copies `AnyOf`), e.g. an attach in view mode reports `exec_view\|exec_cowrite\|exec_control`. | `authority/need.go:15-31,343,389-390`; `authority/attach.go:22-31` |
| F3 | The lowest numeric bit of a mask is not its weakest: `exec_control` is `0x4`, `exec_view` `0x1000`, `exec_cowrite` `0x2000`; `resume` `0x100000` < `resume_exact` `0x200000`. | `runner/protocol/message.bgn:5219,5272-5273` and the enum tail |
| F4 | `caps set` on a task is allowed to the operator, and to a task holding resume over a strict descendant inside its resume scope (`RequireRegrant`); a task's update is bounded by its own grant (`grantFor`). Credential-masked bits are refused. | `server/set_caps_handler.go:14-120`; `server/gate/require.go:234-255` |
| F5 | A caller-sized control message must stream (one datagram per message, dropped silently when oversized); the issue tracker streams `ls` / `show` and bodies. | `runner/protocol/control_budget.go:1-20`; issue tracker spec D11, D22 |
| F6 | The issue tracker persists to `<data-dir>/issues.json`, rewritten whole and atomically, outside the WAL; memory-only without `--data-dir`. | issue tracker spec D4 |
| F7 | `Capability` is a u64 with 37 defined bits. | `runner/protocol/message.bgn` (`all = 0x1fffffffff`) |

## Decisions

"Decided by" is provenance. Only rows naming the operator are the operator's.

| # | Decision | Decided by |
|---|---|---|
| D1 | A task files a caps request naming the bits it wants and why; the operator approves or rejects it. Never granted automatically. | operator, 2026-12-10 (issue 420c7cb1) |
| D2 | When the server answers a task with PermissionDenied, it records the refused bit into the same record, so the operator sees it although the task filed nothing. | operator, 2026-12-10 |
| D3 | A refusal records **one bit: the weakest of the failing clause's `AnyOf`**, not `Report`. "Weakest" is read as the order of implication within a family (`authority.Clause.Least`, `authority/least.go`): attach view→`exec_view`, cowrite→`exec_cowrite`; `resume\|resume_exact`→`resume_exact`; ListFiles→`file_read`; issue read→`issue_edit`. Two pairs have no implication order (`exec_run`/`action_admin`, `record_persist`/`record_delete`); for them it is the bit `Report` already names. A refusal raised on a later requirement (`authority.Later`: board reach, unbind) records its `Report`, which is a single bit for every PermissionDenied one. | operator for "AnyOf's least one bit, not Report"; Claude for reading "least" as weakest rather than lowest-numbered (F3) |
| D4 | Consent fatigue from a compromised task is answered by merging repeats per bit, capping the count, and never granting automatically. | operator, 2026-12-10 |
| D5 | The record is keyed by **(task, bit)**: one entry per pair. A repeat — a request or a refusal — increments `count`, sets `last_at`, ORs its source into `sources` (`requested`, `denied`), and keeps the latest `reason` and the latest refused kind. | Claude |
| D6 | States: `pending` → `approved` \| `rejected`. **A rejected entry stays rejected** while it is kept: a later refusal of the same bit increments its count and does not reopen it; a request for it answers `rejected`. `approve` also applies to a rejected entry. An approved entry reopens to `pending` only when the task no longer holds the bit (someone removed it) and is refused for it again. **Amended:** a decided entry is kept `CapsRequestRejectedKeep` (30 days) / `CapsRequestApprovedKeep` (90 days) after it was decided (`decided_at`), then removed; the next refusal of the bit makes a new pending entry, even if no read has swept the old one yet. Before that, forget (D17) removes it. Sticky still holds for the keep period, which is what D4 needs; keeping the record and showing it are separate (D15). | Claude; the keep periods and the removal: operator, 2026-12-10 (issue 81076d10) |
| D7 | Bounds: at most **8 pending entries per task** and **256 entries server-wide**. When the server-wide list is full the oldest decided entry is evicted; when only pending entries remain, the new pair is not stored and a server-wide `dropped` counter increments (shown on the list header). Past the per-task bound, a request answers `too_many` and a refusal is counted in that task's `dropped`. | Claude |
| D8 | Who: **filing** is any task, for itself only (no bit: it writes the caller's own entries, as `progress_set`). The operator cannot file. **Deciding** is `RequireRegrant` on the entry's task — the operator, or a task that could `caps set` it (F4) — answered `not_found` otherwise, as `caps set` is. **Listing**: the operator sees every entry; a task sees its own and those of tasks it could decide. | Claude |
| D9 | Approving is `caps set` with `caps = current \| approved bits` and nothing else present, run through `handleSetCaps`'s own path (now `applySetCaps`, the answer left to the caller): the operator's update unattenuated, a task's through `grantFor`, credential-masked bits refused, the caps-set authority source of that caller. `grantFor` CLAMPS a task's caps to what it may delegate rather than refusing, so an approval by a regranter whose bound does not cover a bit — of the request or of the task's existing caps — would write a narrower set; the approval therefore checks `u.To.Caps ⊇ current \| bits` before writing and answers `set_caps_refused` naming the missing bits, and the entry stays pending. | Claude |
| D10 | `reason`: at most 500 code points, refused and never cut; on the request's payload stream (F5). Every surface shows it fenced as written by the task. | Claude |
| D11 | Persistence: `<data-dir>/caps_requests.json`, as issues (F6); a file it cannot read stops the server. Written on every change a reader sees (a new entry, a state, a source, a reason); a repeat that only counts rides the next such write, so a crash can lose counts, never a state. An entry whose task is pruned is removed on the next read (`List`, and before a full list evicts) rather than by a prune hook: `PruneFn` reports counts, not ids, and the sweep also covers the age sweep. **Amended:** the same sweep removes the decided entries past their keep period (D6); `decided_at` is in the file, and a file written before it reads `last_at` in its place. | Claude; the expiry: operator, 2026-12-10 (issue 81076d10) |
| D12 | What records: every PermissionDenied sent to a **task identity** (agent or credential) from either encoder (F1). Not recorded: the operator's refusals; answers that are not PermissionDenied (`not_found` / out-of-reach, `RecordNotPermitted`, exec kill's `not_found`), because those answers exist so a refusal says nothing about the target, and a record visible to a regranter would undo that. Known imprecision carried over: a board-reach refusal on a `tree.<X>` topic reports `board_peer` although no bit opens that topic (`authority/need.go:351-353`), so the entry asks for a bit that would not help. Recorded, not fixed here. **Amended 2026-12-26:** nor a credential's refusal on the WebUI (`recordDenial`): the page asks for everything it shows, so opening it filed one entry per bit the credential lacks. A screen's own request and a button's cannot be told apart on the wire, so neither is recorded there; `recorded_cap` is 0 and the refusal text names `caps request`. The surface is the client's own word, which is enough: claiming the WebUI only keeps the claimer's refusals off this list. | Claude; the amendment: operator, 2026-12-26 |
| D13 | Visibility, never a notification. **Amended (issue 155514e5):** the first version showed the count only on the list, the TUI header and the 権限 card title, so an operator who did not open 権限 had nothing telling them a request was waiting. Now every count comes from the existing `caps_request_list` (no wire change), counting pending ENTRIES (bits) as the header always has: (1) the new WebUI's task-list `needs you` chip counts the pending entries on top of the tasks in that group, and with the chip selected the list starts with one line per waiting task (its bits), each opening 権限 — the chip itself still filters, so tasks that need you and requests are both one tap away; (2) the new WebUI badges 権限 in the wide left nav, and その他 in the narrow bottom nav (権限 has no slot there; the hub's 権限 row reads `承認待ち N`) — no badge at zero (a badge says "something waits"; the zero is on the card title and the hub row), `?` when the list could not be read; the page re-reads the list after every snapshot (`kernel/snapshot.js` → the store's `capsReq`), and a caps-request event refreshes the snapshot like any watch line; (3) the TUI header `caps-req N (J)` is on every screen: modals, the overview, the grid and the chat view are sized one row shorter and drawn under it (`App.overlayHeight`); (4) `ls` prints `wanted=<bits>` on a task with pending entries (`--json`: `wanted` on every row, `[]` for none, absent with `caps_requests_err` when the list was not read; the human forms then end with a `wanted: unknown` line); (5) `overview` has `caps requests: N pending on M tasks` after `needs you`, with up to three waiting tasks and their bits (JSON `caps_requests_pending` / `caps_request_tasks` / `caps_requests`), in the CLI, the TUI overlay (enter opens `J`) and the wasm overview JSON. The old WebUI page gets the verbs on its command line only: it is frozen to bug fixes while both pages run (operator, 2026-12-09, recorded in `webui/static/next/kernel/ratchet_test.mjs`, whose raw-DOM baselines a new dialog would break). | Claude, within the operator's freeze; the five places: operator, 2026-12-10 (issue 155514e5); the WebUI chip's list head, the badge rule and the TUI's overlay height: Claude |
| D14 | PermissionDeniedResponse gains `recorded_cap :Capability` (appended): the bit that was recorded, 0 when nothing was (operator caller, entry rejected, bound reached). The agent's remedy text (`cli/capability_error.go`) says the refusal was recorded for the operator and names `caps request --caps <bit> --reason …` to add a reason, in place of the `chat.operator` instruction; when `recorded_cap` is 0 it keeps today's text. | Claude |
| D15 | The default list is the **pending** entries — `caps requests`, the TUI `J` modal, the new WebUI 権限 card — headed by the count of every state, zero included. `--all` (TUI `v`, WebUI 決定済みも) adds the approved and rejected ones, each with `decided=… expires=in …`. The filter is client-side, one function (`cli.CapsRequestShown`); the list request is unchanged. | operator, 2026-12-10 (issue 81076d10); client-side filtering: Claude |
| D16 | **Withdraw**: `caps request --withdraw --caps BITS` removes the calling task's OWN pending entries, never a decided one (that would reset a rejection). | operator, 2026-12-10 |
| D17 | **Forget**: `caps requests --forget TASK [--need BITS]` deletes a task's entries in any state (all of them without `--need`), so the next refusal asks again. Same authority as approve (D8: `RequireRegrant`). TUI `f`, WebUI 忘れる. | operator, 2026-12-10 |
| D18 | **An approval may carry its range** (issue 759a4d6c): `caps approve TASK [--caps BITS] --scope-for CAPS=SCOPE… [--grant-condition CAPS=COND…]`, `caps set`'s grammar and checks. The overrides are ADDED to the task's scope — its base, ids, visibility and own overrides (with their condition bodies) are kept, and D9's caps set writes that scope as well — so no `--scope` goes with them, unlike `caps set`. Refused, nothing written, the entries left pending: an override naming a bit the approval does not decide, or naming none (`bad_scope`); a condition when the approval names no override at all (`bad_scope`), or one naming no override's exact mask (`set_caps_refused`/`bad_grant_conditions`, the caps set's own check; the CLI refuses both before sending); an override on a bit the task already exercises — an approval may decide an entry rejected earlier for a bit given since, and narrowing it would narrow held authority and close the task's connections (`set_caps_refused`/`invalid_scope`); a range on anything but an approval — reject, withdraw, forget (`bad_scope`; the CLI grammar has no such flag on `caps reject` either); an override meeting one of the task's own (`set_caps_refused`/`invalid_scope`, naming both: masks stay disjoint and replacing the task's rule is `caps set`'s); and whatever the caps set itself refuses (the operator's `Validate`, a regranter's `grantFor` bound over the whole written scope — as D9 already requires of the whole written caps). Known, not fixed: the scope is the target's as read before the write (`taskFor`), and `TaskStore.SetCaps` is not compare-and-set, so a `caps set --scope` landing between the read and the write is undone — the race D9's caps half already had, now over the scope too; closing it needs the store to apply "add these overrides" under its own lock. Wire: `CapsRequestDecideRequest.scope_stream_id` (appended) names a client send stream carrying `CapsApproveScope { overrides, grant_conditions }`, bounded at `CapsApproveScopeMax` (64 KiB) and refused past it, so the request itself stays fixed-size and inside one datagram (F5); `CapsRequestStatus.bad_scope` appended. Surfaces: the CLI / TUI / WebUI command lines through the verb table; TUI `J` `s` (the row's bit) / `S` (the task's pending bits) open the authority picker's approve mode (only override rows, their bits limited to the approved ones, opening on one override at base `none`; `x` drops it for a plain approval); the WebUI 権限 card's 範囲を指定して承認… per row and 範囲を指定して全部承認… per task, a dialog offering the task's whole scope, `ids:` picked from the task list, or `descendants`, with a condition where the bits take one. | operator, 2026-12-20 (issue 759a4d6c: "案 B", the flags, the three ranges); the add-not-replace reading, the refusals' statuses, the stream bound and the picker's opening state: Claude |

## Wire

All appended; no existing byte changes meaning.

As landed in `runner/protocol/message.bgn` (the schema is authoritative):

- `TaskControlKind`: `caps_request`, `caps_request_list`, `caps_request_decide`
  (102–104).
- `CapsRequestRequest { caps, reason_stream_id }`; the reason is a
  `CapsRequestReason` on that stream (0 = none).
- One response for all three, `CapsRequestResponse { status, set_caps_status,
  message, bits, caps_after, stream_id }`. `CapsRequestStatus`: `ok | rejected
  | too_many | full | bad_reason | operator | held | no_bits | no_such_task |
  nothing_pending | set_caps_refused | internal_error`.
- `caps_request_list` answers on a stream: `CapsRequestListBody { dropped,
  rows[] }`, a row `{ task_id, bit, entry_state, from_request :u1, from_denial
  :u1, count, first_at, last_at, last_kind, task_dropped, reason }`.
- `CapsRequestDecideRequest { task_id, caps (0 = every pending entry), approve
  :u1, action, scope_stream_id }` — `action` (`decide | withdraw | forget`,
  D16/D17) appended, not taken from the reserved bits, so an old server reads a
  forget as undecodable rather than as a reject. Status `nothing_to_forget`
  appended. `scope_stream_id` (D18) appended: a `CapsApproveScope` stream, 0 =
  none; status `bad_scope` appended.
- `CapsRequestRow.decided_at` appended (D6); 0 while pending.
- `CapsRequestStatusEvent { kind = caps_request_changed, task_id, ts, pending
  }` on `caps_requests.status`, to the subscribers whose list shows the task.
- `PermissionDeniedResponse.recorded_cap` (D14).
- Limits shared by client and server: `runner/protocol/caps_request_limits.go`.

`authority.RequestNeed` classifies the three kinds: `caps_request` NeedNone
(own entries), `caps_request_list` NeedNone (filtered by D8),
`caps_request_decide` NeedIdentity (as `set_caps`).

## Server

- `server/caps_request_store.go`: the (task, bit) map, D5–D7, D11; its own
  mutex, taken after no other store's.
- Both encoders (F1) record. `gate.Router.Serve` passes the failing clause's
  `Least()` through `Router.OnDenied`. `TaskHandler.denyTaskControl` holds only
  the reported bit, so it records `authority.LeastOfReport(report)`;
  `TestLeastOfReportIsLeast` fails if any clause's `Report` is a bit other
  than its whole `AnyOf` or its weakest bit, which is when the two would
  differ. **Reversal (2026-12-10, same task):** the first draft of this
  section carried `Least` in `gate.Verdict` beside `Report`. Dropped because
  the schedule powers return the reported bit up three layers as a bare
  `Capability` (`server/schedule_handler.go:753-790`), and the test above
  makes the cheaper route exact for every clause that exists.
- A bit the refused task already holds is not recorded: it was refused on
  scope or reach, and approving it would change nothing.
- A pruned task's entries go on the next read (D11); `caps set` that adds a
  bit marks that bit's pending entry `approved` (the bit is now held, however
  it got there).
- The approval path, the store's `exists` hook and the event filter are listed
  in `server/gate/storeaccess.go` (`TaskExists` callers) and
  `server/gate/callers.go` (`Resolve` callers), each with its reason.

## Surfaces

| Surface | Entry points |
|---|---|
| CLI | `caps request --caps BITS [--reason TEXT \| --withdraw]` (a task's verb; CLI and MCP only — the TUI and WebUI speak as the operator, answered `operator`), `caps requests [--all] [--json] [--forget TASK [--need BITS]]`, `caps approve <task> [--caps BITS] [--scope-for CAPS=SCOPE…] [--grant-condition CAPS=COND…]` (D18), `caps reject <task> [--caps BITS]`; `ls` `wanted=` and `overview`'s `caps requests:` line (D13; also on the WebUI command line's `ls` / `overview` and MCP, whose declared Sends now include `caps_request_list`) |
| TUI | `J` modal (`tui/capsrequests.go`): pending only, `v` all; `a` approve bit, `A` approve the task's pending bits, `s` / `S` the same with a range (D18, `tui/authoritypicker_approve.go`), `x` reject bit, `f` forget bit, `d` detail with the reason and the expiry; header `caps-req N (J)` on every screen (D13); the overview's `caps requests:` line and rows (enter opens `J`); the three operator verbs on the command line |
| WebUI (new) | the 権限 screen's caps-request card (`webui/static/next/manage/perms.js:CapsRequests`): pending only, 決定済みも for all; per-bit 承認 / 却下 / 忘れる, 全部承認 per task, 範囲を指定して承認… per bit and 範囲を指定して全部承認… per task (D18, `webui/static/next/manage/approve_scope.js`), the count in the title; the three verbs on the command input; the task list's `needs you` chip count and its caps-request lines, the 権限 / その他 nav badge and the hub row (D13) |
| WebUI (old) | the three verbs on the command input only (D13) |
| wasm bridge | `capsRequestList({json, all})`, `capsRequestDecide`, `capsRequestForget` (decision and forget parsed by the verb table's grammar) |
| MCP | `caps_request`, `caps_requests`, `caps_approve`, `caps_reject` (`cmd/harness-cli/testdata/mcp_tools_golden.json`) |
| refusal text, skills, docs | D14 remedy; `harness-cli` skill "Asking for a capability you lack"; `supervising-workers` "Your workers' caps requests are yours to answer too"; `docs/capabilities.md#caps-requests`; `docs/tui.md` |

## Implementation status

On branch `harness/3bf247ed66198f98886dafd57f7204ed`, not landed — a child of
parent session 60542da9 reports ready instead.

Every row of Decisions is implemented. Verified:

- Go tests on another host (`HARNESS_REMOTE_TEST_HOST=labkf_s3
  scripts/remote-test.sh ./runner/protocol/ ./authority/ ./server/...
  ./cli/... ./tui/... ./cmd/... ./topics/...`), JS tests locally (`make
  js-test`: old page 278, new page 207, 0 failures), `scripts/wire-skew-check.sh`
  (PASS in both skew directions).
- Live, against `scripts/dummy-harness.sh up --agent fake --known-psk`: a
  `bash` task with no caps runs `notify` (refused; the refusal says it was
  recorded), `caps request --caps file_read,notify --reason …`, and `session
  snapshot` of itself (recorded as `exec_view`, not the reported mask); the
  operator approves `notify` with the CLI, `file_read` with the TUI's `J` / `a`
  (header 2 → 1), `exec_view` with the new WebUI's 承認 (title → 0 pending),
  and rejects `host_log` from the new WebUI's command input. After each
  approval the task's `ls` caps carry the bit and the refused verb succeeds;
  after the rejection a repeat refusal and a repeat request leave it rejected
  (count 3, nothing pending).

Amendment (issue 81076d10), verified the same way: remote Go tests over
`./...`, `make js-test`, `scripts/wire-skew-check.sh`, and on a dummy harness
a task withdrawing its own pending `file_read` (a second withdraw answers
`nothing_to_forget`); the operator's `caps requests` hiding a rejected
`host_log` while counting it, `--all` showing it with `expires=in 30d`, a
repeat refusal leaving it rejected, `--forget` deleting it and the next
refusal making it pending again; the TUI's `J` / `v` / `d` / `f`; the new
WebUI card's 却下, 決定済みも and 忘れる. That walk found `caps request`
missing `caps_request_decide` from its declared Sends (fixed). Not live: the
expiry itself (30 / 90 days), covered by the store tests with a moved clock.

Amendment (issue 155514e5, D13), verified: remote Go tests over `./...`,
`make js-test` (old page 284, new page 230), no `.bgn` change. Live on
`scripts/dummy-harness.sh up --agent fake --known-psk`, with `bash` tasks
filing requests: `ls`, `ls --order state`, `ls --tree` and `ls --json`
carried `wanted=file_read,host_log` / `"wanted":["file_read","host_log"]`;
`overview` (text and `--json`) the `caps requests: 2 pending on 1 tasks` line
and row; a task's own `ls` / `overview` ran through the declared-Sends guard.
`harness-tui` in a 100x30 tmux PTY, by keys: the header's `caps-req N (J)`
stayed on the main screen, `V`, `J`, `Y` and `g` (grid bottom border intact,
30 rows); a request filed while `V` was open updated the header and the
overlay; enter on the overview's caps line opened `J`; `a` there took the
header 4 → 3. The new WebUI in Playwright at 1280x800 and 390x844: the 権限
badge (wide) and その他 badge (narrow) read 4, the `needs you 4` chip listed
three waiting tasks, a line opened 権限, a CLI approve while the page was
open took the badge and the hub row to 3 without a reload, and rejecting the
rest removed the badge with the hub row reading `承認待ち 0`. Found while
driving and fixed: the wide nav's badge first sat on the 権限 label. Seen and
not changed (also on `HEAD`'s build): the `J` modal's right border is cut at
100 columns.

Amendment (issue 759a4d6c, D18), verified: the remote Go test run (`make
test-remote`) over `./...`; locally `make js-test` (old page 301, new page 265
before the review's additions), `make scripts-test`, `make authz-test` (88
cases) and the cgo-free sandbox-vm line. Live on `scripts/dummy-harness.sh up
--agent fake --known-psk`, with `bash` tasks filing requests: the CLI's `caps
approve --help`, its three refusals (an override outside the decided bits, a
condition without `--scope-for`, `caps reject --scope-for`) and two scoped
approvals (`ids:` and `descendants` with `ports:8080`), `ls` showing each
override beside the base; `harness-tui` in a 120x40 tmux PTY: `J`, `S` on a
task's two pending bits, unticking one and picking a task, enter (header 3 →
1, the result line naming the override), then the TUI command line's `caps
approve … --scope-for notify=none`; the new WebUI in Playwright at 1280 and
390 px: 範囲を指定して承認… with `ids:` and a ports condition (`ls --json`
`conditions_by_cap`), 範囲を指定して全部承認… with `descendants`, the card's
count 2 → 1 → 0. A review given only the diff found that an approval of a
rejected entry could narrow a bit the task had been given since (now refused),
that the WebUI blocked a range the TUI allowed when the task already narrowed
one of the bits (now both leave that bit out of the override), and the race
above.

## Open questions (for the operator)

1. **Proposal 0 differs from this spec.** The second run's prompt carried
   proposal 0 and the instruction to take this spec as the source. What
   proposal 0 asks and this spec does not do, each reversible:
   - `--need` accepting verb names as well as bits (here: bits only; `caps
     what-if` names a verb's bits);
   - `--scope` on a request, defaulting to the asker's subtree (Non-goals:
     an approved bit takes the task's existing scope);
   - memory only, cleared when the task ends or a caps set lands (here: a file,
     D11; ending keeps the entries, pruning drops them; a caps set marks them
     approved);
   - reject deletes the record (here: sticky, D6 — deleting lets the next
     refusal re-ask, the loop D4 exists to stop);
   - ~~`wanted=<bits>` on `ls` and a count in the overview's "needs you"~~ —
     answered by issue 155514e5 (D13): `ls` carries `wanted=`; the overview
     has its own `caps requests:` line beside `needs you` (an entry is a bit,
     not a task, so it is not added to that task count), while the new
     WebUI's `needs you` chip does add the entries, as the operator asked;
   - Approve opens the re-grant dialog pre-checked for review (here: approve
     applies directly; the dialog is still the way to grant with a narrower
     scope);
   - a frequency cap (here: the per-pair merge and the two size bounds).
2. ~~**Rejected is sticky (D6).**~~ Answered by issue 81076d10: sticky for 30
   days after the rejection, never reopened on repetition, and forget (D17)
   for the operator who wants the next refusal to ask again.

## Testing

- `authority`: every clause has a one-bit `Least` inside `AnyOf`
  (`TestEveryClauseHasALeastBit`), and `LeastOfReport(Report) == Least()`
  (`TestLeastOfReportIsLeast`).
- store: merge per pair, sticky reject, reopen after removal, both bounds and
  the `dropped` counters, prune removal, file round-trip.
- server: a refusal through each encoder records `Least`, not `Report`
  (attach view → `exec_view`); `not_found` refusals record nothing; an
  operator refusal records nothing; approve by a regranter outside its bound
  fails and leaves the entry pending; approve by the operator adds exactly the
  bit and leaves scope unchanged.
- surfaces: the four verbs against `scripts/dummy-harness.sh`, in the spelling
  the help prints (implementation-pitfalls 13).
