# Where a task's time went: `transcript time` (issue 8e590833)

Status: implemented on the task branch of issue 8e590833 (proposal 1, decided
by the operator 2026-12-19). Not landed.

## Problem

A task that looks stuck reads `working` for the whole time it is stuck: an
issue-driven background run ends when it is idle, blocked or waiting for about
five minutes, so per-state totals read ~100 % working (the withdrawn proposal
73a92184). The time is lost INSIDE working: one tool call that does not return
(2026-12-19: a harness-cli handshake that lost its answer), a test run, a
`git` against a slow remote. The operator wants to read, after the fact,
where a task's time went: which tool calls, how long the model took, and
which commands.

The issue's own measurement (8 claude tasks, 1453 min) showed the transcript
already holds what is needed: every entry has a time, so tool / model / gap
can be summed and a stuck call named, with nothing new recorded while the
agent runs.

## Decision (operator, 2026-12-19, proposal 1)

Compute it on the runner, in the transcript helper, and send only the
summary. A client cannot compute it: the transcript is on the runner's host,
a session is 8-33 MB through `get`, and `messages` drops old entries past
1 MiB of text and carries no id pairing a call with its result.

## What is measured

Inputs: the conversation entries the helper already reads for `messages`
(`Store.EachMessage`), each with its role and the store's time. One field was
added to `transcript.Message`: `ID`, the call id on a `tool_use` and the id
of the call a `tool_result` answers.

On one session, every instant between the first and the last entry with a
time is assigned once, in this order:

| share | from | to |
|---|---|---|
| tool  | a `tool_use` entry | the `tool_result` entry with its id; calls side by side count once |
| model | the last user-side entry (a user turn or a tool result) before the model's next entry | the model's last entry (assistant text, thinking or tool_use) before the next user-side entry |
| gap   | the rest: waiting for a human, between runs of a resumed task | |

- A call with no result in the session is **open** and marked as such. It
  counts as running up to the next user turn (an interrupt's entry, or the
  prompt of a resumed run: a user turn means no call is still running), else
  up to the session's last entry. Without the first rule one call cut off by
  a run's end swallowed every later run of a resumed session (found by the
  diff-only review). An open call that runs to the last entry is either still
  running or the session's last run ended mid-call; `read_ns` against
  `last_ns` tells them apart (the text prints "last entry N before the
  read").
- The model's span starts at the LAST user-side entry, not the first: after an
  interrupted call the human's next prompt is what the model answers, and the
  wait before it is gap. For parallel calls the later results are inside the
  tool share anyway.
- Entries the `messages` reader skips are not counted: claude's meta entries
  and sidechain entries (a subagent's: its whole run is ONE tool call of the
  parent, as the issue's measurement counted it).
- Per tool: each call's own span summed (calls side by side each count, so the
  column can add to more than `tool`). A call whose arguments carry a shell
  command (`{"command": "..."}`, `{"cmd": ...}`, `{"command": [argv]}`) is
  grouped by the command's first program: the line split at `&& || ; | &` and
  newlines outside quotes; `NAME=value`, `time` / `env` / `timeout` / `nice`
  with their options, `sudo` / `nohup` / `exec`, and the keywords that open a
  command dropped; loop headers, comments and a bare `cd` passed over; the
  program's base name; a row name is one line of at most 128 bytes. So `cd /r && git log` is `Bash git`.
  This is a heuristic for grouping only; the longest calls show the command
  itself.
- Longest calls: the `top` longest (default 10, at most 100) with their
  arguments: a shell command's text, else the arguments as JSON, cut at 512
  bytes (not inside a character), with the size before the cut.
- At most 64 tool rows, longest first; `tools_omitted` counts the rest.

### Which agents (checked against real sessions on a runner host)

| agent | measured | evidence |
|---|---|---|
| claude | yes | every entry has `timestamp`; `tool_use.id` / `tool_result.tool_use_id`. A `sleep 7` call read 7.25 s from call to result, so a result's time is when the call ENDED (the issue's open question). |
| codex | yes | every rollout line has `timestamp`; `call_id` on the call and its `*_output`. Deltas read off a real rollout (web fetches, ~2 s) match a result written after the call; not checked against a call of known length. |
| pi | yes | every message has `timestamp`; `toolCall.id` / `toolResult.toolCallId`. Same caveat as codex. |
| kiro | yes (issue e27798e3) | every record has `timestamp` (ms); `toolCallId` on `tool_call` and `tool_result`. `sleep 7` read 7.14 s (kiro-cli 3.8.2). A call waiting on a human's approval ends when they answer, as it does for claude. |
| opencode | yes (issue e27798e3) | `session export` (2.4.2): a tool part has `time.created` / `time.completed` (ms), `sleep 7` read 7.18 s; a call and its result are one part, paired by its place. A message has `time.created`, `completed` (after its tool calls ran) and, in newer sessions, `streamed` (its output ended): text, which has no time of its own, is stamped `streamed`, else `completed`. |
| agy | yes (issue e27798e3) | a step's metadata (field 5, agy 1.6.0): 5.1 created, 5.8 ended; a result's 5.4.1 is its call's id. Responses and results are stamped 5.8 (`sleep 7` read 7.12 s); a result with no 5.8 (4 of 7004 on the host) leaves its call open. |

An unmeasured agent answers `ok` with `support = agent_unsupported`, the
agent and the session, and every count 0; every surface prints "not
measured: ... does not read <agent>'s store for times" instead of a split.
Zeros would read as "no time spent". Adding an agent is a helper change
(`timingKinds` and the reader's `ID`), with no runner restart.

## Wire (additive; `make protoregen`)

- `TaskControlKind.transcript_timing` (appended), request
  `TranscriptTimingRequest {task_id, session, params: TranscriptTimingParams{top :u16}}`,
  response `TranscriptResponse` (as `transcript_messages`). Gate:
  `transcript_read` on the task (`authority/need.go`), with the same
  out-of-reach `no_such_task` and the same shared-directory rule.
- `TranscriptOp.timing` (appended); `RunnerTranscriptRequest` carries
  `timing :TranscriptTimingParams` only when `op == timing`.
- `TranscriptResult` arm `timing :TranscriptTimingBody` (+
  `TranscriptTimingTool`, `TranscriptTimingCall`, enum
  `TranscriptTimingSupport`).
- `RunnerFeatures.transcript_timing` takes one of the reserved bits. The
  hello version stays 3: a runner from before this sends the bit 0 and is
  never sent the op; the server answers `runner_unsupported` instead.
- A field named `input` does not compile in brgen (`input` is a builtin:
  "Expression has no type"); the call's arguments are `args`.

Restart order: the server first, as for any change a runner's hello carries
(the bit is in an existing byte, so an old server decodes a new hello; it
then never sends the op). A runner restart makes it answer. The helper
(`bin/harness-transcript`) is used from the next request on.

## Surfaces

| surface | where | read when |
|---|---|---|
| CLI | `harness-cli transcript time [--top N] [--json] <task> [<session>]` | asked |
| TUI command line | the same verb, without `--json` (the results pane is not a pipe) | asked |
| TUI task detail (`d`) | "time spent" block after "last message" (`tui/detail.go:formatTimingBlock`) | the popup opens, and `s` |
| WebUI (new page) task detail | 情報 → 時間 row with 更新 (`webui/static/next/tasks/detail.js:TimingRow`) | the row is shown, and 更新 |
| WebUI command line | not added, as for `transcript get`: the WebUI has no transcript verb | |
| WebUI old page | not added (frozen, bug fixes only) | |
| MCP | `transcript_time` tool (read) | |

All three show the same lines: `cli.RenderTranscriptTiming` is the one
renderer (the wasm calls it). A call's arguments print at most 4 lines there,
then "… N more lines (`transcript time --json` has them)".

## Decisions and trade-offs

- **One session, the newest by default** (as `messages`), not the task's sum
  over sessions. The issue's measurement found a resumed claude task writing
  ONE session across its runs (286 min of gap between them in one session),
  so the newest session is the task's run history and the gap between runs
  shows as gap. A store that starts a new session per run is measured per
  run; `transcript ls` lists the others. Summing every session of a
  directory would also sum a shared (`--no-worktree`) directory's other
  tasks' sessions. Naming a session measures that one.
- **Pairing by id in the existing reader** rather than a second, timing-only
  parse: one reader per store stays the single place that knows its format.
- **Grouping by first program** is in the helper, not the client: it reads a
  store's argument shapes (`command` vs `cmd` vs argv), which only the helper
  knows.
- **The details surfaces read it on open**, like the last message: one more
  helper process per opening, which reads the session file through once
  (measured: a 7.4 MB, 2778-line claude session answers in 0.08 s wall on
  the workstation: `time (echo '{"v":1,"op":"timing","dir":"<worktree>",
  "stores":[{"kind":"claude"}],"top":10}' | harness-transcript)`). Never
  polled.
- Functional: answers "which call was stuck" without fetching the transcript.
  Security: no new data leaves the runner that `transcript get` does not
  already give a `transcript_read` holder (command lines are in the
  transcript); same gate, same shared-directory rule. Non-functional: the
  answer is bounded (64 tools, 100 calls, 512 B each, ≈ 60 KiB worst case) and
  travels on a stream, not one datagram; the cost is a full read of one
  session file on the runner host per request.

## Not done

- kiro, opencode, agy: measured since issue e27798e3 (see the table).
- Inside a subagent: one call of the parent.
- A task's per-run split (resumes): the gap between runs is visible, the run
  boundaries are not named.

## Surface walk (surface-parity-checklist 1–39, after the code)

- 1 done: `cli/verb/table.go` row `transcript time`; `--json` CLI only with
  its `SurfaceReason`.
- 2 done: `--top` above 100 refused in the row's `Validate` (one flag; no
  cross-flag rule).
- 3 done (by 4-6).
- 4 done: no new key; `s` in the `d` popup re-reads the timing with the last
  message and the sessions (`tui/actions.go`), hint says so.
- 5 done: `d` popup block.
- 6 done: new page's 時間 row; old page omitted (frozen).
- 7 n/a: not typable on the WebUI command line (`CmdlineSurfaces: CLI | TUI`,
  reason in the row's comment, as `transcript get`).
- 8 done: `harnessTranscriptTiming` wasm export (display call; no positional
  interpretation).
- 9 n/a: no spawn.
- 10 done: CLI stdout, TUI `recordCmd`, WebUI row; one renderer.
- 11-14 n/a: not a task field. It is computed on request from a session file;
  putting it in `ls` would read every task's transcript per listing.
- 15 done: `transcript_read`'s catalog text lists `ls / get / time`.
- 16 n/a (as 11).
- 17 done.
- 18, 18a n/a: not a runner field (the feature bit is not shown, as
  `transcript_messages`' is not).
- 19, 20, 22, 23 n/a: no picker, row meta, dialog or snapshot field.
- 21 omitted: the old page's task sheet (frozen).
- 24 done: `--top` means the same on CLI and TUI; the details surfaces use the
  default 10. No session = newest on every surface. `--json` CLI only.
- 25 done: `top` 0 is "list none" (meaningful); an empty session is "newest",
  as `messages`.
- 26 n/a: no session default.
- 27 / 28a done: one request builder (`cli.Client.TranscriptTiming`), one
  server relay (`runnerTranscriptRequest`, its test asserts the params reach
  the runner and survive the encoding).
- 28 n/a: nothing persisted; `RunnerEntry.TranscriptTiming` is from the hello.
- 29 done: output starts with `session <agent> <id>`.
- 30 done: TUI results pane; WebUI in the row.
- 31 done: `0 without a result` and `gap 0.0s` print; an unmeasured agent says
  so instead of zeros, and a session with no timed entry says that instead of
  a span. The "N more tools" line is gated on rows existing past
  the cap (absence, not a zero value); `--json` always carries
  `tools_omitted`.
- 32 done: one renderer for all three; the wasm calls it.
- 33 done: `--top 101` refused; `--json` on the TUI refused by the parser.
- 34, 34a n/a: no variable column set, no form field.
- 35 done: `docs/cli-workflows.md` (5e), `docs/tui.md` cmdline list; the
  README has no transcript verb list.
- 36 done: `runner/agentskills/supervising-workers` + both mirrors.
- 37 done: this file.
- 38 n/a: no screen rendering.
- 39 done: the Surfaces table above, row by row against the code and live.
- S1-S6 n/a: no agent launch change.

## Verification

- Unit: `runner/transcript/timing_test.go` (a claude session on a known clock:
  tool 34 s, model 16 s, gap 70 s, an open call, a sidechain entry ignored;
  every kind measured or saying it is not; the argument cut; the grouping);
  `runner/transcript_helper_test.go` (through a real helper process, an old
  helper, unknown session, bounds); `server/transcript_test.go` (feature
  gating, relay); `cli/transcript_timing_test.go`; `tui/transcript_test.go`.
  Negative control: dropping claude's result id fails the timing tests.
- Live on `scripts/dummy-harness.sh` (fake agent with
  `--agent-transcript-store claude`, a copy of a real 2110-entry claude
  session planted for the dummy repo): `transcript time`, `--top`, `--json`,
  `--top 101`, an unknown session (found a runner bug: it answered
  internal_error; fixed, test added), the TUI `d` popup in a PTY, the WebUI
  next page at 1280 and 390 px.
