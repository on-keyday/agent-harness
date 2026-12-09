# Caps requests — a task asks for the bits it lacks, the operator only approves

Date: 2026-12-10. Line references are to `925d7af4`.

Status: **DRAFT.** D1–D4 are the operator's (issue 420c7cb1's decision). The
rows marked Claude have not been shown to the operator. The text of the
issue's "proposal 0" did not reach the task that wrote this (Open question 1).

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

- **No scope in a request.** An approved bit gets the task's existing scope
  (what `caps set --caps` alone does). Asking for "file_read but only on task
  Y" is not expressible; the operator uses `caps set --scope-for` for that.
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
| D6 | States: `pending` → `approved` \| `rejected`. **A rejected entry stays rejected**: a later refusal of the same bit increments its count and does not reopen it; a request for it answers `rejected`. `approve` also applies to a rejected entry. An approved entry reopens to `pending` only when the task no longer holds the bit (someone removed it) and is refused for it again. | Claude |
| D7 | Bounds: at most **8 pending entries per task** and **256 entries server-wide**. When the server-wide list is full the oldest decided entry is evicted; when only pending entries remain, the new pair is not stored and a server-wide `dropped` counter increments (shown on the list header). Past the per-task bound, a request answers `too_many` and a refusal is counted in that task's `dropped`. | Claude |
| D8 | Who: **filing** is any task, for itself only (no bit: it writes the caller's own entries, as `progress_set`). The operator cannot file. **Deciding** is `RequireRegrant` on the entry's task — the operator, or a task that could `caps set` it (F4) — answered `not_found` otherwise, as `caps set` is. **Listing**: the operator sees every entry; a task sees its own and those of tasks it could decide. | Claude |
| D9 | Approving is `caps set` with `caps = current \| approved bits` and nothing else present, run through `handleSetCaps`'s own path: the operator's update unattenuated, a task's through `grantFor`, credential-masked bits refused, the caps-set authority source of that caller. A regranter whose own bound does not cover the bit gets `handleSetCaps`'s refusal and the entry stays pending. | Claude |
| D10 | `reason`: at most 500 code points, refused and never cut; on the request's payload stream (F5). Every surface shows it fenced as written by the task. | Claude |
| D11 | Persistence: `<data-dir>/caps_requests.json`, as issues (F6). An entry whose task is pruned is removed with it. | Claude |
| D12 | What records: every PermissionDenied sent to a **task identity** (agent or credential) from either encoder (F1). Not recorded: the operator's refusals; answers that are not PermissionDenied (`not_found` / out-of-reach, `RecordNotPermitted`, exec kill's `not_found`), because those answers exist so a refusal says nothing about the target, and a record visible to a regranter would undo that. Known imprecision carried over: a board-reach refusal on a `tree.<X>` topic reports `board_peer` although no bit opens that topic (`authority/need.go:351-353`), so the entry asks for a bit that would not help. Recorded, not fixed here. | Claude |
| D13 | Visibility: the list verb, plus a pending count on the TUI header and the WebUI 権限 area, both from the list. No `ls` field. | Claude |
| D14 | PermissionDeniedResponse gains `recorded_cap :Capability` (appended): the bit that was recorded, 0 when nothing was (operator caller, entry rejected, bound reached). The agent's remedy text (`cli/capability_error.go`) says the refusal was recorded for the operator and names `caps request --caps <bit> --reason …` to add a reason, in place of the `chat.operator` instruction; when `recorded_cap` is 0 it keeps today's text. | Claude |

## Wire

All appended; no existing byte changes meaning.

- `TaskControlKind`: `caps_request`, `caps_request_list`, `caps_request_decide`.
- `CapsRequestRequest { caps :Capability }`, reason on the payload stream.
  Response: `CapsRequestResponse { status :CapsRequestStatus, recorded :Capability }`;
  status `ok | rejected | too_many | bad_reason | operator`.
- `caps_request_list` answers on a stream: a header `{ dropped :u32 }`, then
  entries `{ task_id, bit :Capability, state, sources :u8, count :u32,
  first_at, last_at :u64, last_kind :TaskControlKind, dropped :u32, reason }`.
- `CapsRequestDecideRequest { task_id, caps :Capability (0 = every pending
  entry of the task), approve :u1 }`. Response: status (`ok | not_found |
  nothing_pending` or the `SetCapsStatus` of a failed approval) and the task's
  caps after.
- `PermissionDeniedResponse.recorded_cap` (D14).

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
- Pruning a task removes its entries; `caps set` that adds a bit marks that
  bit's pending entry `approved` (the bit is now held, however it got there).

## Surfaces

| Surface | Verbs |
|---|---|
| CLI | `caps request --caps BITS [--reason TEXT]`, `caps requests [--json]`, `caps approve <task> [--caps BITS]`, `caps reject <task> [--caps BITS]` |
| TUI | a requests modal (list, approve / reject keys), the header count, the same four verbs on the command line |
| WebUI (next) | a requests panel in the 権限 area with approve / reject buttons, the count, the verbs on the command input |
| wasm bridge | the four verbs |
| harness-cli MCP surface, agent skill text | `caps request` in place of "ask chat.operator" |

The surface-parity checklist is walked in the implementing change.

## Implementation status

On branch `harness/3bf247ed66198f98886dafd57f7204ed`, not landed (a spec
lands with its code):

| Part | State |
|---|---|
| `authority.Clause.Least`, `LeastOfReport` + tests | done |
| store D5–D7 (`server/caps_request_store.go`), memory only | done |
| recording from both encoders, held-bit skip, operator skip | done (`server/caps_request_record.go`, `TestPermissionDeniedIsRecorded`) |
| `caps set` answers a pending entry | done (`finishSetCaps`) |
| D11 file, removal on prune | not started |
| Wire (three kinds, `recorded_cap`), handlers, D8/D9 | not started |
| CLI / TUI / WebUI / wasm / MCP / skill text, D14 remedy | not started |

## Open questions (for the operator)

1. **Proposal 0.** The decision says "in addition to proposal 0", and the
   proposal's text was not in the task's prompt (the decision chose no
   proposal by number, and the task cannot `issue show` without `issue_edit`).
   This spec reads proposal 0 as D1 + D8 + D9. If it said something else, that
   replaces those rows.
2. **Rejected is sticky (D6).** The alternative is to reopen a rejected entry
   after N more refusals; D6 chooses never, because a reopen on repetition is
   the loop D4 exists to stop.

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
