# Issue archive — closed issues move to a second file, out of the 200-issue cap

Date: 2026-12-16. Amends D24 (and D5's "`closed` leaves by reopen or rm") of
`2026-12-09-issue-tracker-design.md`, Amendment 15 there.

Status: **APPROVED** by the operator, 2026-12-16 (the table below, defaults
accepted as shown; one deviation, recorded under A6).

## Problem

The live list holds at most 200 issues (D24). A scheduled watcher files into it
every day, and the cap was reached within a week of first use: `issue new` was
refused `full`, so nothing more could be filed. The only way out was `issue rm`
of closed issues, which deletes the record of what was asked and decided.

The operator's wish (2026-12-16): keep the record, get the room back.

## Non-goals

Each line names the use it forbids, so the operator can reverse it cheaply.

- **No archiving of an open or running issue.** An issue still waiting on a
  decision, or on a run, cannot be hidden from the list that asks for the
  operator's attention.
- **No editing an archived issue.** Edit, propose, decide, close and reopen on
  an archived id answer `no_such_issue`; `unarchive` first. An archived issue is
  a record, not a work item.
- **No archive search UI beyond `issue ls --archived`'s own filters.** The
  archive is read the way the live list is read (state, repo, key prefix,
  group, search box); no full-text index.
- **No `issue rm --archived` flag.** See A6.

## Decisions

"Decided by" is provenance: only rows naming the operator are the operator's.

| # | Decision | Decided by |
|---|---|---|
| A1 | The target is a **closed** issue only. `issue archive <id>` moves one; an open, running or already archived issue is refused (`not_closed`, or `no_such_issue` "already archived"). | operator, 2026-12-16 |
| A2 | Automatic as well as manual: the server archives every issue **7 days after it closed** (a sweep at start and then hourly), and `Add` at the live cap first archives what is due before it answers `full`. "Closed at" is `issueClosedAt` (Amendment 10's rule), so a reopened-and-closed-again issue counts from its latest close. | operator, 2026-12-16 |
| A3 | `archive`, `unarchive` and the `rm` of an archived issue are `issue_edit`'s, in its scope over the filer — the same bit and reach as `issue rm`. `ls --archived` and `show` need what `ls` / `show` need. No new capability bit. | Claude (an archive move is rm's power: it takes an issue out of the list the filer reads) |
| A4 | Where: a separate data-dir file, `issues-archive.json` (`version: 1`), rewritten whole and atomically, outside the WAL, like `issues.json`. It is **not** counted toward the 200. `issue show <id>` resolves an archived id too (it says `archived`); `issue ls --archived` lists the archive. | operator, 2026-12-16 |
| A5 | The archive holds at most **5000**. Past that `archive` answers `full` and points at `issue rm`. | operator, 2026-12-16 |
| A6 | `issue unarchive <id>` brings one back to the live list, still `closed`. `issue rm <id>` **also removes an archived issue** (no new flag). | restore: operator, 2026-12-16; **the `rm` form is a deviation** from the earlier text, which had `issue rm --archived`: a flag would make `rm <id>` of an archived id answer `no_such_issue` for no reason the operator can act on (Claude) |
| A7 | An archived issue's `key` still answers `exists`: a key is unique across both files, so a watcher does not file a finding again because its old issue was archived. | operator, 2026-12-16 (as "key still exists") |
| A8 | `issue stats` counts archived issues (filed / closed / open are over every issue, as before); a task's `issue=` listing reads both sets. A move from live to archive is told to `issues.status` subscribers as a **removal** from the list they hold (operator subscribers only — an archived issue is read through the operator's reach), and an unarchive as a change. | Claude |

### Persistence and the two-file move

A move writes **two files**, and a crash can fall between the writes. The rule
is that an issue is never in neither:

- *archive*: write `issues-archive.json` (with the issue) first, then
  `issues.json` (without it). A crash between leaves it in both.
- *unarchive*: write `issues.json` first, then `issues-archive.json`. A crash
  between leaves it in both.
- *load*: an id present in both files keeps the **archived** copy and drops the
  live one. So a crash during an *archive* loses nothing, and a crash during an
  *unarchive* loses only the unfinished unarchive (the issue stays archived;
  repeat it).
- *a failed write* restores the in-memory state before the error is returned
  (`TestIssueArchiveSaveFailureRestores`).
- A file that cannot be parsed refuses the server's start, as `issues.json` does.
- A pre-archive data dir has no `issues-archive.json`; that reads as an empty
  archive.

## Wire

Appended only (`runner/protocol/message.bgn`):

- `TaskControlKind.issue_archive` = 112 and `issue_unarchive` = 113, request
  `IssueIDRequest`, response `IssueResponse`.
- `IssueListRequest`: `archived :u1` (from a `reserved :u8`, now `reserved :u7`).
- `IssueDetail`: `archived :u1; reserved2 :u7` appended after `agent_args`
  (`issue show` is a stream, so an older reader stops before it).
- No new `IssueStatus`: refusals reuse `not_closed`, `no_such_issue` and `full`.

`scripts/wire-skew-check.sh` is run before landing. Order: **restart the
server first**; the verbs are client → server only and no runner decodes them.

## Surfaces

| Surface | What |
|---|---|
| CLI | `issue archive <id>`, `issue unarchive <id>`, `issue ls --archived`; `issue show` prints `(archived: `issue unarchive` brings it back)`, `--json` has `archived`; `issue rm <id>` reaches an archived issue. MCP: `issue_archive`, `issue_unarchive` tools; `issue_ls` takes `archived`. |
| TUI | In the issues modal: `A` switches live list ↔ archive (opening the modal starts live); `a` archives the selected closed issue; in the archive `u` unarchives, `x` deletes, and `E` / `p` / `Enter` / `c` / `r` say "an archived issue is read-only". The command line has `issue archive`, `issue unarchive`, `issue ls --archived`. |
| WebUI (new page, `/static/next/`) | The Issues screen's **📦 アーカイブ** toggle swaps the list for the archive; a closed issue's detail has **📦 Archive**; an archived one shows an `archived` badge with **↩ Unarchive** and **🗑 Delete** only. The command line takes the same verbs. The old page is frozen (bug fixes only; `ratchet_test.mjs`), so there the verbs are on its command line. |

## Surface walk — `surface-parity-checklist` 1–39

S1–S6 do not fire: no agent preset, argv template, credential mode or launch
environment changed.

| Item | Verdict | Evidence / reason |
|---|---|---|
| 1, 2 | done | Two rows in `cli/verb/table.go` (`issue archive`, `issue unarchive`, Action `IssueIDAction`) and the `--archived` flag on `issue ls`; `go generate ./cli/verb` regenerated `actions_gen.go`. CLI, TUI and WebUI command lines, wasm and MCP parse from them. Whether the issue is closed is the server's to say (A1), not a surface's. |
| 3, 4, 5 | done | TUI modal keys `A`, `a`, `u` (`tui/issues.go`), listed in the modal's footer. No picker. |
| 6, 34a | done / omitted | New page: the toggle is a `Button pressed=`, as the state chips; Archive / Unarchive are `Button`s beside Reopen. Old page: omitted — frozen while both pages run (operator, 2026-12-09). |
| 7 | done | `WebUIDispatch{Fn: "issueArchive"}` / `"issueUnarchive"` on both rows; `issue_test.mjs` checks each is a bridge export named by the dispatch entry. |
| 8 | done | `cmd/harness-webui-wasm/issue.go`: `issueArchive`, `issueUnarchive`; `issueList({archived})`; `issueShow` answers `archived`. |
| 9, 26 | n/a | Not authority; nothing defaults from a session default. |
| 10, 29, 30 | done | `issue archive <id>: archived (`issue ls --archived` lists it, `issue unarchive` brings it back)`, to TUI `cmdresult` and WebUI `report`. |
| 11–14, 16–21, 18a | n/a | No task or runner field. |
| 15 | done | `cli/verb/caps.go`: `issue_edit` names `archive` / `unarchive`. |
| 22, 23 | n/a | No dialog prefill and no snapshot field. |
| 24, 25, 33 | done | Per path: `archive` (closed live only; archived → `no_such_issue` "already archived"; archive full → `full`), `unarchive` (archived only; live list full → `full`), `rm` (live closed, else archived), `ls` (`--archived` selects the set), `show` (either set). Every refusal is an error; the wire has a bit for `ls`'s flag and for `show`'s answer. |
| 27, 28a | done | One request build per verb (`IssueIDWith`, `issueList`); the TUI (`h.issueID`) and wasm (`issueIDPromise`) reach it. |
| 28 | done | `issues-archive.json`, `version: 1`; absent file = empty archive (see Persistence). |
| 31 | done | `issue show` prints `(archived: …)` only for an archived issue and `--json` always carries `archived` (`false` included): gated on the set the issue is in, not on a value. |
| 32 | done | The browser builds nothing: the toggle and buttons pass ids and a flag; Go decides. |
| 34, 38 | n/a | No column set varies (the modal's table is one set, rows swapped); no screen rendering. |
| 35, 36, 37 | done | `README.md` (docs-table verb list), `docs/issues.md` (Archive section, limits, surfaces, caps), `docs/tui.md`; `runner/agentskills/supervising-workers/SKILL.md` and both mirrors; this spec and the Amendment 15 pointer in the issue-tracker spec (D24 marked in place). |
| 39 | done | The operator's table, row by row: closed only (A1); automatic at 7 days and manual (A2); separate file outside the cap (A4); `ls --archived` and `show` (A4); `unarchive` (A6); 5000 (A5); key still `exists` (A7); `rm <id>` reaches an archived issue (A6, the recorded deviation). |

## Tests

- `server/issue_archive_test.go`: the store (move, keys across both sets, due by
  age, auto-archive at the cap, file round trip, the crash-between-writes
  dedupe, save failure restores, unarchive, unarchive into a full list, archive
  cap) and the handler (verbs, act reach, `issue_view` alone refused, `exists`
  for an archived key). Negative controls: with a key checked against the live
  set only and the load-time dedupe removed, four tests fail
  (`…ArchivedKeyStillAnswersExists`, `…FileRoundTripAndKey`,
  `…LoadKeepsTheArchivedCopyOfAnIdInBothFiles`,
  `…NewAnswersExistsForAnArchivedKey`).
- `authority/need_test.go` (both kinds need `issue_edit`), `cli/issue_archive_test.go`
  (through the real client), `cmd/harness-cli/testdata/mcp_tools_golden.json`.
- `tui/issue_archive_test.go`: `A` swaps the rows and a live answer does not
  overwrite the archive view; each refused key beside the same key acting in the
  live view; the modal reopens on the live list.
- `webui/static/issue_test.mjs`: the bridge exports and the detail model's
  buttons by archived flag, with an open issue's buttons as the control.
- `scripts/verify_authz` (`issue-scope`, run against a live dummy): a task whose
  `issue_edit` is narrowed to its watcher's issues archives its own watcher's
  closed issue and is refused `no_such_issue` for the operator's, then
  unarchives under `global`; `issue_view` alone is refused naming `issue_edit`.
  With the reach check removed from `issueArchive` the first refusal case fails.

## Left to the operator

Restarting the server onto this change (server first: the wire is appended).
Its start-up sweep then archives every issue closed more than 7 days ago, which
is what frees a list that is full now. Closed issues younger than 7 days stay
live until the sweep reaches them, or until `issue archive <id>` moves them; if
the list is still full when the operator wants to file, that is the command.
Nothing needs deleting.
