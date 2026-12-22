# Tokens a task used: `transcript usage` and the task list (issue 4da8d0ab)

Status: implemented on the task branch of issue 4da8d0ab (proposal 1, decided
by the operator 2026-12-23, in two stages). Not landed.

## Problem

Nothing in the harness says how many tokens a task used. The counts exist:
each agent writes them to its own transcript on the runner's host. Reading
them by hand takes knowing each store's format, and a plain sum of a
transcript's records is wrong (below).

## Decisions

| # | Decision | Decided by |
|---|---|---|
| U1 | Stage 1: `transcript usage`, on the route of `transcript time`. Stage 2: the runner reports a task's totals at the end of a turn and at the task's end, and the listings show them. | operator |
| U2 | Input, output, cache read and cache write apart, per model and in total; subagents apart; a request counted once; "not measured" for an agent that records none, never 0; cost only as the agent reports it; `transcript_read`. | operator |
| U3 | No periodic sending; a long transcript is not read whole each time. | operator |
| U4 | No named session = every session in the task's own worktree. In a directory shared with other work (a `--no-worktree` task's), only the session last written. | author |
| U5 | The runner reports each AGENT's total in the task's worktree, cumulative; the server replaces the figures of the same (host, agent) and adds the different ones up. | author |
| U6 | The server asks for a sample when a task's lifecycle becomes `idle` or `error`; the runner samples on its own at the task's end and after it reconnects. | author |
| U7 | A task in a shared directory is not summed in the listings: it says so. | author |

U4 differs from `transcript time`, which reads one session: a time split has
no meaning across sessions, a token total does. A resume without
`--resume-conversation`, a `/clear`, and a second agent started in the
worktree each make a new session, and all of them are the task's use. In a
shared directory the sessions of other tasks and of a person cannot be told
from the task's, so summing them would charge the task for them. `transcript
usage` then reads one session and says the directory is shared; the listing,
which has no room to say it beside a number, gives no number.

## What a transcript's counts mean

Measured on one runner host, 2026-12-23, from the raw files. "Input" below is
always what was NOT read from the cache, and "output" always includes
reasoning, so the four counts never overlap and their sum is all tokens.

| agent | where | one request is | corrections needed |
|---|---|---|---|
| claude | `assistant` records' `message.usage` | one `message.id` | 165,641 records are 81,257 requests: each content block repeats the usage. Repeats were contiguous and equal. A model of `<synthetic>` is no request. |
| codex | `token_count` events' `last_token_usage` | one event whose running total moved | 348 events repeat the one before. `input_tokens` includes the cached ones. The running total starts over within 7 of 211 sessions, so the last total is not the sum. |
| pi | `assistant` messages' `usage` | one entry (id and time) | none |
| opencode | the export's assistant messages' `tokens` | one message | `output` leaves reasoning out. |
| agy | `gen_metadata` rows, `1.4` | one generation, by its response id | 14 of 8287 are all zero (failed requests). Steps of type 23 (a title, a summary) are 24 requests with no generation row; their usage is at the step's 5.9, and they name no model. |
| kiro | `usage_summary` holds credits, no tokens | - | not measured |

Repeats across sessions:

- **claude, fork** (`--resume … --fork-session`): the new file begins with the
  parent's records, same ids and times. A request id already counted in the
  parent is not counted again; the parent is read first, along the whole chain
  for a fork of a fork. With a fork named alone, its parents are read too, only
  to know which records are copies. If the parent's transcript is not in the
  task's directory (deleted, or the fork was started elsewhere) the copies
  count: nothing says they are any.
- **codex, fork** (`forked_from_id`): the parent's events are written again,
  stamped within 0.5 s of the file's first line; the fork's own first event
  came 10 s or more after it (4 files). Events in the first 2 s are copies.
- **opencode, fork** (`info.fork`): the copies have new ids and the originals'
  times, all before the fork was created.
- **compaction** repeats nothing (215 in the claude sessions read).
- **codex, one session in two files**: 2 sessions; the files do not overlap.

Subagents:

- claude: every `.jsonl` under `<session>/` (seen: `subagents/**`); codex: a session of its own whose
  `source` is `{"subagent": …}` and whose `session_id` is the root's; agy: a
  conversation with a `parent_conversation_id`; opencode: a session its
  listing does not show, named by the `sessionID` of the parent's tool call.
  All are counted in the session that started them, the topmost one for a
  subagent's subagent, marked `subagent`.

Not counted: **a request the agent does not write to its transcript.** claude
makes some (its own `cost-state` total covered more output than main and
subagent records in 229 of 409 sessions). The harness does not see them.

### Cost

Only what an agent reported, in millionths of a US dollar; the harness holds no
price table. "Not reported" is not 0.

- pi and opencode report it per request: summed under the same rules.
- claude writes a running total (`cost-state`) on a clean exit. A fork's
  total starts at its parent's, so the parent's is subtracted; after `/clear`
  it starts at 0. When the parent's total is not readable, or is larger than
  the fork's, the fork's cost is "not reported". What is subtracted is the
  parent's total now: when the parent went on after the fork, that is too much,
  and the fork's cost is marked partial. When the report covers less
  output than the transcript (a session still running, or killed), or some
  model's price was unknown to claude, it is marked partial (`+`).
- codex and agy report none.
- A reported 0 is shown as `$0.00`: whether it means "free" or "price unknown
  to the agent" is not in the record.

A total over sessions of which one reported none, or a part, or was not
measured or not read, is partial.

## Stage 1: `transcript usage [--json] <task-id> [<session>]`

Helper op `usage` (`transcriptproto.OpUsage`; `runner/transcript/usage.go`,
per store in `usage_stores.go`) → wire op `TranscriptOp.usage` →
`TaskControlKind.transcript_usage`. Same gate, reach, fan-out and stream as
`transcript_timing`. A runner without `RunnerFeatures.transcript_usage` is
answered `runner_unsupported` without being asked; a helper from before the op
is named in a `store_error`.

The answer carries totals, the subagents' part, at most 64 model rows and 64
session rows; the totals always cover the rows left out, whose number is given.
`incomplete` says a store, a session or a record could not be read (named in
the note) or a session's agent records nothing. A session of which nothing could
be read is left out of the rows, not shown as 0; when that is all there is, the
answer is a `store_error`.

When the task's runner is offline, the other runners of its host are asked in
order and the first answer is passed on, as for `transcript time`. It is not
merged with the others' (they can read the same files); the note says how many
other runners were not counted.

Held whole in the helper, so bounded: an opencode export (128 MiB) and one agy
record (8 MiB). Past the bound a session or its remainder is not read, and said
so.

## Reading on

The helper's answer has a `state`, which the runner passes back unread: per
file, how far it was read (after the last complete line) and what the next
line's reader must know; the 64-bit hash of every request counted; per
session, its sums. A file whose first KiB changed or that shrank makes the
helper drop the state and read everything. agy continues from the first
generation without usage. opencode has no offset: a session is exported again
when its `updated` moved, a subagent's when its parent names it more often.
A session whose transcript was deleted keeps its sums.

The state lives in the runner's memory, one per task. After a runner restart
the first read is whole.

## Stage 2: the totals in the listings

### When a task is read

| Moment | Who starts it |
|---|---|
| A turn ended: the task's lifecycle report was `idle` or `error` | the server sends `sample_usage` to the task's runner; the runner waits 2 s (the hook may run before the agent's last record is on disk) and reads once for all requests that came meanwhile |
| A run ended | the runner, after `TaskFinished` |
| The runner connected again | nothing is read: the last reading of each live task, and of the last 32 that ended, is sent again |

There is no timer. One read is bounded by 20 s, counted from when its turn
comes: reads are made one at a time. When a read fails, the last reading is
sent again marked incomplete. A runner that is being stopped makes no reading. An agent without lifecycle hooks is read at the end of its
run only. A runner is asked only when its hello has `usage_samples`, and sends
only to a server whose hello answer has `reads_task_usage`; toward an older
server it reads nothing either.

### What is sent and kept

The runner sends one `task_usage` per agent, at most 373 bytes: the
agent's total in the task's directory on this host, since the task was created.
The server keeps a row per (host, agent) and replaces it, unless the held one
was read later. Host is the runner's key, hostname and isolated state, so two
runners of one host, which read the same files, are not added up. A task has at
most 64 rows. The report is taken from the runner that ran the task last, ended
or not; from another it is dropped.

A resume keeps the rows: the readings are cumulative over the sessions in the
worktree. A task that ran on two hosts adds both.

`TaskInfo.usage` is the sum over the rows, with one status:

| status | when |
|---|---|
| `measured` | some row has counts; `incomplete` when another has none or one says so |
| `shared_directory` | the task runs in a directory shared with other work (U7) |
| `agent_unsupported` | its agent records no counts |
| `unreported` | no runner has reported: a task from before this, a runner or an agent that does not report, a first turn still running |
| `withheld` | the redacted parent row |

Whoever sees the task's row sees it; there is no capability of its own.

### WAL

`{"type":"task_usage","task_id":…,"usage":[rows],"ts":…}`: every row, written
when a run ends, when a stopping server leaves it held, and again for each new
report that arrives after its end; the last record counts. Otherwise nothing is
written while a run lives: its runner reports again to a restarted server. A server from before this ignores the record (its replay
skips unknown types), and keeps the file.

### Surfaces

| Surface | What it shows |
|---|---|
| CLI `ls` row | `tok=1.22M`; `+` incomplete, `n/a`, `shared`, `withheld`; nothing when unreported |
| `ls --json`, `session ls`, MCP (through `ls --json`) | `usage`: status, incomplete, the four counts and their sum, the subagents', cost, `reported_at_ns` |
| TUI tasks table | `Tok` column, on a panel of 80 cells or more and while some row has a value; a `task_usage` event re-reads the rows |
| TUI `d` popup | the total with its parts, the subagents' part, the cost |
| WebUI task row | `tok=…` on the id line |
| WebUI task detail, 情報 | as the TUI popup |
| wasm snapshot | `tokens` (the row's word), `usage` (the detail's lines) |

The old WebUI page is not changed: it takes no new features. Totals over a day
or the fleet are out of scope.

### Known gaps

- A server crash (not a deliberate stop) loses what a live task's runner
  reported until that runner connects again.
- When a task is resumed on another host before the first host's last reading
  arrived, that reading is dropped: the first host is no longer the runner that
  ran it last.
- A runner killed or stopped does not make the last reading, and its connection
  is gone, so the total does not say that a turn cut off by it is missing. The
  next run on that host counts it.
- A report is one datagram without an answer. Over UDP a lost one is repaired by
  the next turn's or the next connection's; until then the last turn is missing
  from an ended task's total, unmarked.
- A total can fall: the agent deleted old transcripts and the runner no longer
  had its state (it restarted, or 32 other tasks ended there since).
- A host whose runner key or hostname changed counts as another host: a task
  resumed there afterwards has what it used before the change counted twice.
  Leaving the key out would merge different hosts of one name, which loses
  counts instead. Two runners with one key and hostname but different agent
  homes share a row, and the later reading replaces the other's.

## Trade-offs

- **Correctness over a cheap sum**: hashes of every request (8 bytes each; a
  task of 8,000 requests sends 85 KB to the helper's stdin per sample) against
  a per-session rule. A fork can be made at any point and named by no field in
  the old file, so the ids are the only sure key for claude.
- **Security**: the totals say how much a task worked, not what it did; no
  model name, session id or path is in the listing. The breakdown, which has
  session ids and model names, needs `transcript_read`.
- **Load**: a sample starts one helper process, and opencode's CLI once where
  a profile names that store (1.5 s). Samples run one at a time per runner.

## Verification

Against the raw files of one host with a separately written summation (Python,
from the files, not through the helper): claude, codex and pi, 100 directories,
99 equal in all five counts; the 100th was the session doing the check, still
growing. agy, 290 conversations in 12 directories, all equal, the
check reading the steps' own usage and not the generations. opencode: one
session with a subagent and one fork, made for this. The first run of this
check found two defects: a codex session continued in a second file was
reported twice, and agy's title and summary requests were missing.

Live, on a dummy harness with a real claude in its own worktree:

- the row had its total 3 s after the first turn ended; after a second turn, a
  cancel and a resume, `ls --json` and `transcript usage --json` gave the same
  four counts each time, and the resume added up;
- after a deliberate server restart the live task's total came from the runner
  and the ended task's from the WAL;
- a server built from the trunk before this read the same WAL, kept the new
  runner connected through a turn, and the new server started after it had both
  totals again;
- an open TUI showed the first turn's total and then the second's by itself;
- TUI at 160, 82 and 80 columns; WebUI at 1280 and 390 px (no row or value wider
  than its box).

### Surface-parity walk (stage 2; items not listed are n/a: no new flag, verb, key, request field, capability or launch change)

- done: 11, 12, 14 (one struct for both), 16, 17, 20 and 21 (the new page's row
  and 情報), 23, 28 (WAL record; a record from before it replays to
  `unreported`), 31 (a measured 0 is printed; only "no report" prints nothing),
  32 (one wording in Go, carried to the browser), 34 (`Tok` goes through
  `colsFor` and the rebuild), 35 (`docs/cli-workflows.md`, `docs/tui.md`), 36
  (`supervising-workers` and its mirrors), 37, 39 (the table above, row by row).
- omitted: 13 (`whoami` tells a task its authority, not its work), 18 and 18a (a
  runner's sum is a fleet total, out of scope), 19 (a picker row is for
  recognising a task), 20 on the old page (no new features there), 35
  `README.md` (it names no row fields), 38 (a pane draws a screen, not a task's
  fields).
