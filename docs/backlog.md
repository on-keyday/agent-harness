# Backlog

Things found while doing something else, deliberately not done then, and worth
doing. One entry per item: what it is, the evidence it rests on, and why it was
deferred rather than folded into the work that found it.

An entry earns its place by being **actionable and measured**. "X could be
nicer" is not an entry; "X is split N ways, here is the count and the command
that produced it" is. Delete an entry when it is done, or when it turns out to
be wrong — a backlog that only grows stops being read.

---

## Contents

- **Server and protocol**
  - Aggregate the server package's logging
  - An oversized task-control response is dropped every time, silently
  - The MCP body-hygiene guard stops at `cmd/harness-cli`
- **Agents and the agentboard**
  - A dial per inbox hook
  - Carry the messages ON the wake, not just the news of them
  - Three pointer files with one text
  - Somewhere to read which MODEL a task runs
  - What the task log is for, now that oneshot is unused
- **Authority, runners and placement**
  - Multi-tenancy: agent clusters that do not interfere
  - Task labels
  - Let A message B, from two clicks on the WebUI tree
  - Runners have no scope of their own
  - A memory limit per host task
- **The UIs**
  - Verbs typable on a UI's command line with no screen there (`screenGaps`)
- **Sandbox**
  - Hooks that name files outside the per-run claude config fail under injection
  - A sandboxed agent can move any branch of its repository
  - CONNECT through the proxy can reach the host's loopback
  - The Firecracker rescue keeps no file over 256 MiB
  - Sandbox: what the final reviews left

Entries follow in this order. Keep a new entry in its group, and add it to
this list.

---

## Aggregate the server package's logging

**What.** `server/` logs two ways. `Server` methods use `s.cfg.Logger`;
everything else calls package-level `slog` directly. Neither is wrong, but the
split means a caller cannot redirect the package's output by configuring the
server, and a struct without a `*Server` (`Dispatcher`, `TaskHandler`) has no
choice but the package logger.

**Evidence** (2026-09-22):

```
$ grep -c 'slog\.\(Warn\|Error\|Info\|Debug\)(' server/*.go   # non-test
task_handler.go:62  runner_handler.go:25  taskstore.go:15
port_forward.go:10  exec_run.go:10  psk.go:9  dispatch.go:9   # …and more
$ grep -rn 'cfg\.Logger\.' server/*.go | grep -v _test | wc -l
25
```

So direct `slog` outnumbered the configured logger by roughly six to one, and
`Dispatcher` had no logger field at all. Re-measured 2026-12-05 with the same
two commands (the first summed over files): 307 direct calls against 37, so
the split is growing, and `server/dispatch.go` still has no `Logger`.

**Why deferred.** Found while adding one line to `server/dispatch.go`. Changing
how ~200 call sites log is not a change to make inside a board migration, and
the right shape is a decision (a logger field on each handler struct? a package
`var log` the server sets? accept the split and say so?) rather than a
mechanical sweep.

---

## An oversized task-control response is dropped every time, silently

**What.** A control message is one objproto application message, which over UDP
is one datagram. objproto neither fragments nor retransmits application
messages (operator, 2026-11-26), and a datagram larger than the path is dropped
with no error at either end. Loss in general is accepted for now (operator,
2026-11-26). An oversized response differs from loss in one way: it is dropped
on every retry, and nothing logs it, so the waiting client hangs with no clue.

**Evidence** (2026-11-26):

- Size checks exist on two send paths only: a client's task-control request
  (`cli/client.go:385`) and the server's `RunnerRequest`
  (`server/runner_send.go:27`), both through `protocol.CheckControlMessage`.
- Task-control responses are sent from `respondAgent`
  (`server/agent_taskcontrol.go:61`) and from 48 other sites:
  `grep -rn 'AppKind_TaskControl)' server --include=*.go | grep -v _test`
  lists 50 lines, one of them `respondAgent` itself and one a request
  (`server/psk.go:52`).
- `WhoAmIResponse` carries the caller's scope overrides inline, each with up to
  `u16` task ids of 16 bytes, so a task whose overrides name about 70 ids
  answers `whoami` with more than the ~1170-byte floor. Not reproduced.
- Past incidents of the same property, each fixed per format: exec's inline
  argv (2026-10-10) and board list responses (2026-10-16), both moved to
  streams.

**Shapes considered** (2026-11-26):

- **Control messages on a reliable stream.** One trsf stream per connection
  carries control; streams already segment and retransmit. Fixes size and loss
  for every control message in both directions. Costs: an objtrsf change, the
  handshake and runner registration ride it (a transition window, Pitfall 10),
  head-of-line blocking between control messages, and every receive path moves
  from a message callback to stream framing.
- **Fragmentation in objproto.** Split an application message larger than the
  path, reassemble at the peer. Keeps the API; still loses the whole message
  when one fragment is lost.
- **A guard on responses.** One server function checks every response with
  `CheckControlMessage` and answers a new `response_too_large` over budget,
  plus a line-scan test like `TestRunnerRequestsAreSentOnlyThroughSendRunnerRequest`.
  Planned and withdrawn: it adds wire to treat one case of the property above.
  A cheaper form logs on the server and changes no wire.

**Why deferred.** Withdrawn from the grant conditions spec
(`2026-11-26-grant-conditions-and-bound-enrollment-design.md`, C15) before
implementation: that spec keeps its own additions off inline responses (C6),
and the operator accepts control-message loss for now. Revisit when a hang is
traced to an oversized response, or when control-message loss stops being
acceptable — the stream shape answers both.

---

## The MCP body-hygiene guard stops at `cmd/harness-cli`

**What.** One `harness-cli mcp` process serves many tool calls, with stdin and
stdout carrying the JSON-RPC stream, so no tool body may end the process
(`os.Exit`, `die`), read fd 0 or write fd 1
(`2026-11-22-harness-cli-mcp-surface-design.md` D16).
`TestToolBodiesDoNotTouchProcessStreams`
(`cmd/harness-cli/body_hygiene_test.go`) enforces that, but only over the
functions of `cmd/harness-cli`. A helper in `cli/`, `cli/agent` or
`runner/agentskills` that a body calls is not scanned: if one of them writes
`os.Stdout` or exits, the server's stream is corrupted or the server ends, and
no test goes red.

**Evidence** (2026-11-23, at `c4fdf963`):

```
$ grep -rnE 'os\.(Exit|Stdin|Stdout)\b|fmt\.Print(f|ln)?\(' cli runner/agentskills --include=*.go \
    | grep -v _test.go | grep -v cli/verb/gen/
cli/cmd_board.go:762     (a comment)
cli/forward_stdio.go:87  spliceStdio(ctx, rc, os.Stdin, os.Stdout)   -- forward, not a tool
```

So nothing outside the package does it today (re-run 2026-12-05: the same two
sites, the comment now at `:769`, plus two comment lines in
`cli/forward_stdio.go`). The guard has already missed one
case in its own package: it found `os.Exit` by name, `die` (which calls it) was
allowlisted as the process exit, and `spawnOpts` called `die` from the
`session_new` tool body. A bad `--runner` ended the server
(found by review, fixed in `c4fdf963`, and the guard now refuses calls to
`die` as well).

**Shape.** Scan the packages a tool body can reach the same way, with the
not-a-tool callers (`forward`'s `spliceStdio`) allowlisted by name and reason.
Following calls across packages by hand is the cheap form; the exact form is
the call graph from the `cliVerbs` methods (`golang.org/x/tools/go/callgraph`),
which is a new dependency.

**Why deferred.** Found while landing the MCP third pass; nothing reachable
from a tool does it today, and choosing between a package list and a call
graph is a decision of its own (operator, 2026-11-23).

---

## A dial per inbox hook

**What.** Every `harness-cli agent inbox` invocation opens a connection and
exits. The wake path makes this worse rather than better: a wake fires
`UserPromptSubmit`, which runs `agent inbox`, which dials.

**Evidence.** `cli/agent/client.go`'s `connectClient` → `cli.Dial` per
invocation; the cost was named in the 2026-04-28 agent-comms design (§13) and
is unchanged.

**Why deferred, and why the obvious fix is not one.** That design reserved
`AgentMessageKind.deliver` for a long-lived connection carrying a push, and
that reservation is now deleted — the push exists as
`RunnerRequestType.TaskWake`, terminating at the runner, and no push can remove
this cost anyway: the dial happens because the inbox path is a process per
turn, not because the transport lacks one. Removing it means something resident
on the agent side, which is a different design and has never been scoped.

---

## Carry the messages ON the wake, not just the news of them

**What.** The wake writes `<harness:agentboard-wake>` into the session's PTY
and nothing else, so the agent's first move on waking is always to spend a turn
step fetching what it was woken about. If the wake prompt carried the pending
messages inline, a woken agent could answer on its first step instead of its
second.

**Evidence, and who asked.** Requested independently, on the board, by the two
non-Claude runtimes on this fleet (2026-09-22) — the ones for which the cost is
most visible, because a runtime that does not read the injected
`.claude/settings.json` has no hook doing the fetch for it:

> もしランナー側で wake 時に inbox 内容をプロンプト冒頭に直接抱き合わせるような
> 汎用フォールバックがあると、非 Claude 勢も 1 ターン目から本題に入れる (agy)

> 私も毎ターン wake → 自分で inbox を叩くのを 2 ステップ消費していて (pi)

Both located it in the same place: the runner's wake write, which would gain
the delivery the hook path already performs.

**Why deferred.** It is a behaviour change to the wake, not a bug: the wake
works, and every runtime can already read its inbox. Three things need deciding
first, none of which the request settles — whether an inline body moves the
server's delivery mark (if it does, the wake becomes a delivery and a dropped
keystroke loses messages; if it does not, the agent reads them twice), what
happens to a body over the inline limit the hook path already guards with
`payload_omitted`, and whether a PTY is a place to put an untrusted peer's
bytes at all.

---

## Three pointer files with one text

**What.** `CLAUDE.md`, `AGENTS.md` and `GEMINI.md` are each written into an
injected worktree with the SAME short pointer text. A runtime that reads more
than one of them meets the same rules twice or three times.

**Evidence, and the part that is NOT true.** `runner/agentskill.go`'s
`WriteAgentSkills` loops those three names through `writePointerIfAbsent`. Two
properties matter and were checked rather than assumed, because the board
discussion that raised this described it as a drift hazard:

- the text is identical for all three, and
- they are written **only when absent** and never overwritten.

So the harness cannot make them disagree. A disagreement requires someone to
edit one copy — which is the documented extension point ("a project may provide
its own"), not an accident waiting to happen. The proposal that came with the
report (make `AGENTS.md` the single source and leave the others as pointers to
it) therefore fixes a smaller problem than it was offered for: repetition in an
agent's context, and three files to keep in step for a project that customises
one.

**Why deferred.** The cost is a few duplicated lines per worktree. Changing it
touches what every agent on every runtime reads first, which is not a change to
make for tidiness while the reported hazard turns out not to exist.

---

## Somewhere to read which MODEL a task runs

**What.** `ls` attests the agent *profile* (`agent=claude|pi|agy`), never the
model behind it. Today the only source is what the agent says about itself, and
that was wrong the first time it mattered: a peer's message header said
"claude-backed" while its own footer read `z-ai/glm-5.3-flash`. A port to read
the value from would be useful. Nothing says it has to be the screen.

**Evidence** (2026-09-22, `harness-cli session snapshot --rows 45 --cols 160
<task-id>`, bottom row):

```
pi        z-ai/glm-5.3-flash • high
agy       Gemini 3.8 Flash · medium
claude    ⏵⏵ auto mode on (shift+tab to cycle) · esc to interrupt
```

Two of three print it; the fleet's default prints it nowhere on screen. And
`cli/detect_rules.json`, which is already per-agent screen rules as data, holds
exactly one rule set (`agent: claude`) — so the machinery exists for the runtime
with no model on screen, and not for the two that have one.

**The one route for Claude Code, and what it costs.** Its statusLine command is
handed `model.id` on stdin (an id, not a display name), so the harness could
have the value by owning that command rather than scraping a footer. The cost is
measured, by configuring one and taking it away again:

```
no statusline     interrupt_hint_working  matched=true
statusline        matched=FALSE — prompt_box_idle (950) fires on a working session
removed again     matched=true
```

Documented rather than incidental: "With a custom status line configured, Claude
Code stops showing most of the footer's keyboard hints, including `esc to
interrupt`" (code.claude.com/docs/en/statusline). So taking this route means
editing `detect_rules.json` in the same change.

**Why deferred.** Wanted, not needed — nothing is blocked on it today. And a
one-shot task has no PTY and no statusline, so this route cannot cover
`submit`-created tasks at all.

---

## What the task log is for, now that oneshot is unused

**What.** `task.<id>.log` (the `logs` verb, the TUI logs pane, the WebUI log
view) has one writer left: **oneshot** (`runner/session.go` `handleAssign`),
the agent's stdout and stderr, one line each. That is what the log was built
for (the v1 spec's "拾う"), and it is only worth something when a PROGRAM
consumes the result. Nothing in the current workflow does. It is not even the
only record for claude. `-p` writes a session transcript by default: the Agent
SDK sessions page (code.claude.com/docs/en/agent-sdk/sessions) names
`persistSession: false` / `CLAUDE_CODE_SKIP_PROMPT_HISTORY` as the way to STOP
that, and the oneshot preset argv sets neither. This is read from the docs, not
observed on a oneshot task. Whether codex keeps its own session record is
unchecked.

The stream kind stopped writing to the log on 2026-09-30, by operator decision
(event-stream spec, Amendment 2026-09-30f). That amendment walks the cases in
which the log was supposedly the only record. The one that held was the
agent's stderr, which now shows in both chats. The same walk applies to
oneshot: its stderr has no chat to go to, and that is the question to answer
before removing this writer too. The interactive (PTY) kind never wrote to the
log.

**Evidence** (2026-09-30): `ls --json` listed 33 retained tasks, all of them
`interactive`.

**The one use that does exist: a detached command.** `exec` is synchronous and
dies with its caller, and its `--detach` was removed on purpose (README,
"Running a command in a task's worktree"). The README names `submit --agent bash
--task '…'` as the detached form, and the dummy-harness skill uses the same
route to run agent-side commands under a task's `HARNESS_*`. For those, the log
is where the output is read afterwards. So removing oneshot for claude and
removing it for bash are separate decisions.

**Why deferred. DECIDED (operator, 2026-09-30): leave it for now.** With the
stream writer gone, an unused oneshot costs no writes; what it still costs is
upkeep, since the logs pane and the WebUI log view are surfaces a feature
change has to consider. Revisit when that upkeep gets in the way, starting from
the claude path alone.

---

## Multi-tenancy: agent clusters that do not interfere

**What.** The operator wants to split agents into clusters. Each cluster
talks among itself, and runs on its own runners and forwards, without
touching the others. The operator still sees everything.

Today the task tree (caps plus `Scope`, `authority/scope.go`) is the only
isolation unit:

| Already bounded by the tree | Outside the tree, one flat namespace |
|---|---|
| exec / attach / cancel / prune / file ops / git query | agentboard free-form topics |
| port forwards and their taps | runner assignment |
| `ls`, conns, forwards and execs listings, and their pubsub streams | |
| agentboard direct messages and `tree.<id>.*` (board reach, 2026-10-16) | |

**Evidence** (2026-10-14, read, not exercised; the agentboard part re-read
2026-10-27 against board reach, `2026-10-16-agentboard-reach-design.md`):

- **Agentboard.**
  - Reach bounds publishing to the spawn tree (the base set) plus whatever
    `board_peer`'s scope covers, and reading another task's direct messages
    needs `board_observe`. What stays flat: a free-form topic is readable by
    every task and writable by any global-scope `board_peer`, so it is shared
    across clusters by name.
  - `board_observe` and `purge` act server-wide; `board_observe` is not
    narrowable by scope.
  - The board has one `MaxTopics` cap, so topic eviction is shared across
    clusters.
- **Runner assignment.**
  - `Registry.Candidates` (`server/registry.go`) filters by selector, roots
    and profile, never by caller.
  - A selector can pin any runner.
  - `dial_runner` adds to the one global registry.
- **No field to hang a tenant on.**
  - `grep -rnwiE 'namespace|tenant|cluster' server agentboard runner/protocol
    topics pubsub cli` finds comments only.
  - `TaskEntry` (`server/taskstore.go`), `RunnerEntry` (`server/registry.go`)
    and `PskAuthRequest` (`runner/protocol/message.bgn`) carry nothing that
    could serve.
- **Ways out of the tree, independent of tenancy.**
  - A `global` scope or a `VisBase` grant.
  - Explicit cross-tree ids.

**Shapes considered.**

- **A. An explicit tenant id.** Put it on `TaskEntry`, inherited at spawn
  and changeable by the operator only. Put a tenant id or set on
  `RunnerEntry`. Key board topics by (tenant, name), filter pubsub by
  tenant, and filter `Candidates` by tenant.
  - The zero value reads as a default tenant, so persisted records keep
    their meaning.
  - It is a `.bgn` and WAL change, so it has the disk axis.
- **B. The tree root as the tenant.** No new wire field for tasks, but
  runners sit outside the tree and would need a binding anyway. "Which
  ancestor is the root" becomes a convention instead of something the
  protocol carries.
- **C. One server per cluster.** No code change and the strongest
  separation. The costs: a runner serves one server, the operator connects to
  several, and cross-cluster messaging becomes a new feature.

**Why deferred. Two questions decide the depth; the first is answered:**

1. **Is the boundary against accidents or against a hostile agent?**
   - Accidents (topic name collisions, landing on the wrong runner): board
     namespacing plus runner pools are enough.
   - A hostile agent: per-tenant `board_observe` / `purge` / `global` all
     become required, and so does keeping each runner's key out of its
     agents' reach: an agent outside a sandbox runs as its runner's uid and
     can read the key file, and with it register a runner of its own.

   **Answered: accidents** (operator, 2026-10-27). The premise is already the
   "Trust model" section of `runner/agentskills/harness-cli/SKILL.md`: every
   connected agent was launched by the user, so an agent is the operator's
   delegate. Agents are handed the operator's repos and, for some work, ssh
   access to remote hosts, on purpose. A boundary between agent and operator
   (sandbox by default, or a runner uid separate from the operator's) would
   have to pass those same credentials across, so it would protect little the
   operator values while every task pays its costs (`scripts/sandbox/README.md`
   lists them). A delegate hijacked by prompt injection is stopped at the
   agent's own permission layer (that section's Rule 2), not by the harness.
   The hostile branch, and sandbox-by-default with it, come back when Rule
   3's condition holds (runner enrollment has since landed for the accident
   case, `2026-10-27-runner-enrollment-design.md`; against a hostile agent it
   still needs the runner's key out of the agent's reach): the broker becomes multi-tenant or
   publicly reachable. Clusters of one operator's agents do not meet it;
   tenants who are different people do.
2. **Do clusters ever need to talk to each other**, for example a parent
   cluster directing a child one? If yes, C is out, and A needs a
   cross-tenant send that some capability gates.

---

## Task labels

**What.** Operator-chosen labels on a task, for finding tasks in a long list.
Step 3 of `2026-11-16-task-list-order-design.md`. Steps 1 (ordering modes) and
2 (the u64 widening of `Capability`, `2026-11-16-capability-u64-design.md`)
have landed; no labels spec exists.

**Already decided** (operator, 2026-11-16):

- Labels are held by the server, not per client.
- A task can carry several.
- Setting and removing them is gated by a new `label` cap bit. It would be the
  31st bit; the u64 widening made room, and the budget is now 53 bits
  (`TestCapabilityStaysExactInTheWebUI`).
- A child inherits its parent's labels at spawn.
- Labels are **not** an authority target: no scope, grant or reach decision
  reads them.

**Proposed scope, not yet agreed:**

- Set and remove labels from the CLI, the TUI and the WebUI.
- Show labels in task rows.
- A `label` mode in `cli.OrderTasks` (`cli/task_order.go`). A task with several
  labels appears under each one.
- `ls --label X`, with the same filter in the TUI and the WebUI.
- No bulk cancel or prune by label.

**Open.** What labels will actually name (a topic of work, a waiting state, …),
and therefore who mostly sets them, the operator or agents. That answer decides
how much inheritance at spawn is worth and which surface has to be cheapest.

**Why deferred.** After trying the ordering modes in the TUI, the operator found
them enough for now (2026-11-16). Revisit when `live` / `state` / `repo`
ordering stops finding the tasks that matter.

---

## Let A message B, from two clicks on the WebUI tree

**What.** In the WebUI task tree, pick a task A, then a task B. A gets
`board_peer` scoped to B (`--scope-for board_peer=ids:<B>`), so A may publish
to `chat.<B>`. The tree also offers the reverse operation: removing B again.
The first case was a task in another repository that should report harness
bugs to the harness agent. The feature is not limited to that case.

Today this takes the task sheet's 🔑 re-grant dialog. The operator adds the
`board_peer` chip and writes a `--scope-for` row. Every existing override must
be kept, and `--keep-conns` must be on.

**Evidence** (2026-11-24, read, not exercised):

- Publishing to another task's `chat.<id>` outside the base set needs
  `board_peer`, and its target set must contain that task. A's creator and
  A's children need no bit (`2026-10-16-agentboard-reach-design.md` §2, D16).
- `SetCapsRequest` (`runner/protocol/message.bgn`) writes scope and overrides
  together under `scope_present`. So adding one target is a read-modify-write
  of the task's whole scope. Without `keep_conns`, a narrowing closes the
  task's connections.
- `cli.BuildTaskGrants` (`cli/tasktree.go:392`) already draws id-named grants
  as edges on the tree.
- A one-way grant is enough for a conversation that A starts. When B reads A's
  message, B gains `chat.<A>` as a contact (reach spec §3). A contact goes
  away in four cases:
  - B's task finishes: `Revoke` (`agentboard/board.go:266`) drops the whole
    `taskState`. A detach does not drop it.
  - It is pushed out by the 64-entry bound (`agentboard/taskstate.go:65`).
  - The operator runs `board clear-contacts`.
  - The server restarts. Contacts are not in the store: `storeRecord`
    (`agentboard/filestore.go:72`) has no contact record.

  A contact made by a direct message never comes back after a restart, because
  `chat.*` topics cannot be retained (`Retainable`,
  `agentboard/retention.go:24`). One kind of contact can come back. It needs a
  reply to the task's own message, sitting on a retained group topic. The
  replied-to message must also be restored into the ring. If the task then
  reads that reply again (the second branch of `addressedTo`,
  `agentboard/reach.go:306`), the contact is made again. That includes a
  contact cleared before the restart: the clear floor lives in memory only.

**DECIDED (operator, 2026-11-24): scope.** The feature adds and removes the
grant `board_peer ids:<B>`. Two things were proposed and declined: telling A
where B is (a message on `chat.<A>`), and choosing one-way or two-way in the
dialog.

**NOT DECIDED: the rest.**

- *How to merge into A's current authority* (proposed):
  - A holds no `board_peer`: add the bit, plus an override with base `none`
    and `ids:<B>`. The override stops A inheriting a `global` base scope.
  - A's base clause carries `board_peer`: copy that clause into an override
    and add B.
  - `board_peer` shares an override mask with other bits: split it out.
  - A already reaches B: send nothing, and say so.
  - Removal deletes B from the ids. Drop the bit together with an override
    that becomes empty: dropping only the override would fall back to the base
    scope, which is wider. Offer no removal when B is reached through
    `subtree` / `global` rather than `ids:`.
  - Send with `keep_conns`.
- *Where the merge lives* (proposed: 1):
  1. One Go function, reached through a `caps peer add/rm <A> <B>` verb (CLI,
     TUI and WebUI command lines) and a wasm bridge for the tree gesture.
     Sends the existing `SetCapsRequest`. It can overwrite a `caps set` made
     inside the WebUI snapshot's ~5 s staleness.
  2. WebUI JavaScript only. This duplicates the scope merge in JS and leaves
     the TUI and CLI without it.
  3. A server-side add/remove request. This removes the race, but it is a
     `.bgn` change with a server-first rollout.
- *Whether removal also clears the matching contacts on both sides.* Without
  that, a route A or B already holds survives the removal until one of the
  four cases above.

**Why deferred.** The operator judged it not needed yet (2026-11-24). Nothing
is blocked on it: the re-grant dialog does the same thing by hand.

---

## Runners have no scope of their own

**What.** A task's authority over other tasks has a scope (subtree, `ids:`,
global, per capability). Nothing like it exists for runners. Which runners a
task sees, and where it may start work, are decided by unrelated rules:

| Relation | Decided by |
|---|---|
| may take a task | `Registry.Candidates`: a root equal to the repo (grand design G9), the selector, the profile |
| reserved for tasks | a key enrolled with `--bind` (grant conditions spec C2) |
| runs a task now | the run's assignment; changes on resume |
| holds its data | the worktree and transcripts on the runner's host |
| proxies an agent | the agent reaches the server through its runner |
| is visible | `runnersFor` (`server/read_access.go`): every runner when the caller's TASK visibility is global, none otherwise |
| is managed | `runner_enroll` (scoped over bound tasks), `runner_admin` |

`authority` has no repository dimension at all: a task holding `spawn` may
open in any repo some runner serves.

**Why it matters only in some fleets.** An agent outside a sandbox runs as its
runner's uid and sees every runner's process and arguments with `ps`, so
hiding runners in the harness changes nothing for it. In a fleet whose agents
all run sandboxed (an `--agents all-sandbox` slot), the harness is the only
window onto the runners, and narrowing it has an effect. A second reason holds
in every fleet: what an agent sees enters its context, and stray paths and
host names invite suggestions nobody asked for.

**Evidence** (2026-12-03, `harness-cli ls --json --finished all`, 40 tasks,
15 runners):

- No two runners share a root, so today a repo names one runner and the
  ambiguity this entry is about never arises.
- 13 tasks have a parent. 6 are in the parent's repo, all workers of that
  repo. 7 are in another repo, and every one of those is a shell or tool on
  another machine or environment (a shell rooted at a workspace directory, a
  Windows `cmd`, a CI runner's work directory, an agent on another host);
  3 of the 7 were started by an agent, 4 by the operator. No task held
  `spawn` at the time, so this is usage under today's restrictions.

**Shape considered** (with the operator, 2026-12-03):

- A task's runner range is a set of (repository, machine) pairs, either part
  possibly "any". It is literally the set of open requests the task may make,
  so a runner is visible exactly when the task could open on it, and the two
  cannot disagree (the shape of authz gate findings F4/F5).
- The machine part cannot be a runner id: `NewRunnerID`
  (`runner/identity.go`) mints one per process and never persists it, on
  purpose — a restart must read as a new process. Stable candidates are the
  enrolled key (operator-assigned, the runner cannot forge it, but one key is
  shared by every slot of a machine by default) and the hostname (per slot,
  but declared by the runner: any key holder may claim any name). Pets would
  be named by key, with a key per slot where slots must be told apart
  (`--runner-key-file`); a herd of interchangeable runners by a shared
  hostname or a shared key.
- One range per task, not one per capability: splitting "may see" from "may
  open on" brings the F4/F5 mismatch back.
- Independent of the task tree: since `set-parent`, the tree is a current
  arrangement rather than a history, and a range tied to it would change on
  every re-parent. A child would take a range no wider than its parent's at
  spawn, like its caps.
- Placement for a caller that may not see the candidates: its own runner
  first, then any candidate on the same key (one machine), otherwise refused
  without naming runners. Same machine is safe to treat as interchangeable;
  across machines the choice is the operator's.

**Related.** The multi-tenancy entry records runner assignment as one
flat namespace with no field to hang a tenant on; a runner range is one
answer to its runner half.

**Why deferred. DECIDED (operator, 2026-12-04):** a `runner_view` capability
bit comes first, deciding only who sees runners; the range waits until the
task–runner relation is defined. Revisit when a fleet runs all its agents
sandboxed, when two runners come to serve one repo path, or with pillar D's
provisioned runners.

**Update (operator, 2026-12-04):** the `runner_view` bit is on hold too. Both
waited for one runner per machine (decided 2026-12-04), which removes most of
the cases this entry and the bit were designed around.

**Unblocked (2026-12-05): one runner per machine is in place.** Its three
steps landed or were carried out: worktree mode per root (`a0d05cb1`,
`2026-12-04-runner-roots-file-design.md`), roots and `max_tasks` reread while
the runner runs (`2026-12-04-runner-roots-reload-design.md`, `137a2d44`,
`74249945`, `a3f53b8f`), and the slots consolidated. On the operator's main
machine, where eleven slots ran, one runner runs, from a roots file
(`pgrep -a -f '[a]gent-runner'`, 2026-12-05). No two runners of one machine
share a hostname any more, so `--host` names a machine again. What is left is this
entry's own work: redo the runner visibility and placement designs, and the
on-hold `runner_view` spec, on that premise.

A runner restart now ends every agent on its machine. Accepted (operator,
2026-12-04): restarts are mostly restart-all already, and one moves every
agent onto the current version of its CLI, which nothing else forces.

---

## A memory limit per host task

**What.** A task running on the host (not in the sandbox) lives in its
runner's cgroup with no limit, so a build, a test binary or a browser that
grows takes the machine's memory, and the kernel OOM killer picks the largest
process anywhere on it. A process in a container with a memory limit is
killed inside that limit instead.

**Evidence** (2026-12-04, one machine with 15 GB):

```
$ journalctl -k --since 2026-09-01 | grep 'Killed process'   # log starts at the last boot
9 kills: 3 global (two test binaries, one other user process), 6 inside a
user container's own memory limit; none was agent-runner. systemd-oomd: inactive.
```

The 3 global kills were of processes at 3.5–6 GB resident. The runners'
resident size is about 18 MB, so the killer never picks one. Since the slots
were consolidated, every host task of the machine shares the one runner's
cgroup, so a per-slot view of memory use is gone too.

**Shape.** Start each host task in a cgroup of its own with a `MemoryMax`
(e.g. a transient `systemd-run --user --scope` unit, where systemd is
available), so an OOM kill ends that task and a task's use is readable on its
own. It is independent of how many runners a machine runs.

**Why deferred.** Found while weighing what a runner slot isolates before
consolidating the slots (2026-12-04): a slot never confined these kills,
since no slot had a limit. It needs a limit the operator chooses (per runner? per
agent profile?) and has no equivalent on Windows runners.

---

## Verbs typable on a UI's command line with no screen there (`screenGaps`)

**What.** A verb that can be typed on the TUI's or the WebUI's command line has
a screen of its own there, unless it is a command of the line itself
(`LineCommand`). `TestTypableOnAUIMeansAScreenThere`
(`cli/verb/modal_surface_test.go`) enforces it, and `screenGaps` beside it lists
the (verb, surface) pairs that break it today. The list fails in both
directions, so an entry has to leave when its screen is declared.

**Evidence** (2026-12-05, the `screenGaps` literal): 35 verbs. `schedule edit`
and `schedule new` have left the list since 2026-11-27 (37).

- No screen on either UI (6): `caps`, `caps set-defaults`, `prune`, `restore`,
  `session rename`, `session stream turn`.
- No TUI screen (20): `caps reach`, `caps what-if`, `credential new`,
  `record get` / `off` / `on` / `rm`, `session kill`,
  `session ls`, `session stream answer` / `approve` / `finish` / `interrupt`,
  `ssh-gateway status` / `stop`, `transcript get`, `workspace detach` / `rm` /
  `save` / `show`.
- No WebUI screen (9): `exec tap`, `file delete` / `ls` / `mkdir` / `new` /
  `pull` / `push`, `forward tap`, `ls`.

**Check first, for each: is there an equivalent screen that is only
undeclared?** `ModalSurfaces` records where a verb's capability also exists as
a UI's own control, and it is not one control per verb. `session send` (typable
on no UI) says "no WebUI element reaches this", while the WebUI session preview
sends input to the session (`webui/static/main.js`, `previewInput`). Some
entries above may have the same shape — the WebUI file panel and `file ls`, for
one — and need a declaration, not a build.

**Why deferred.** Found while building the action and runner-key screens
(`2026-11-27-admin-screens-actions-runner-keys-design.md`), which took their
own 13 verbs off the list; each remaining verb is its own screen or its own
declaration.

---

## Hooks that name files outside the per-run claude config fail under injection

**What.** Under credential injection (claude's default) the container's
`~/.claude` is a per-run root holding copies of `settings.json` and
`.claude.json` plus read-only `CLAUDE.md`, `skills/`, `agents/`, `commands/`,
`hooks/` and `plugins/` (`A_INJECT_COPY` / `A_INJECT_RO`). A hook in
`settings.json` whose script lives elsewhere under `~/.claude` is copied as a
command line but its script is not there, so every such hook fails.

**Evidence** (2026-11-29, dummy harness, claude 2.1.332): a host hook running a
node script from a directory under `~/.claude` not in that list printed
`MODULE_NOT_FOUND` three times per one-shot, and `SessionStart:startup hook
failed` on an interactive start — identically under runc and gVisor.

**Why deferred.** Found while verifying `--runtime=gvisor`; it is the
injection design's mount list, not the runtime. The choices (mount more of
`~/.claude` read-only, mount whatever paths the hooks name, or drop hooks
whose target is absent) are a decision about what a sandboxed claude may run.

---

## A sandboxed agent can move any branch of its repository

**What.** In worktree mode the sandbox wrapper bind-mounts the repository's
shared `objects/`, `refs/` and `logs/` read-write
(`scripts/sandbox/agent-in-podman.sh`, `mount_rw "$common/refs"` and its
siblings), because a commit in the task's worktree writes there. The mount is
per directory, so it opens every ref, not only `refs/heads/harness/<id>`. An
agent inside the container can point `main`, or any other branch, at a commit
it made. `docs/sandbox-security.md` closes the paths that make the host's git
execute code (`hooks/`, `config`, a writable `.git`); it does not discuss ref
writes, and only deletion fails (it needs `packed-refs.lock`).

**Evidence** (2026-12-03, at `d0878000`, dummy harness, runc). A dummy
started with `scripts/dummy-harness.sh up --detach --name sbx --agent fake --
--agent-profiles <bash and sandbox-bash from agent_profiles_json>
--no-worktree=false` (worktree mode, as a fleet sandbox runner uses), one
`sandbox-bash` session, and in it, through `session exec`:

```
$ test -e <host home>/.config/harness/runner-key && echo KEY_VISIBLE || echo KEY_ABSENT
KEY_ABSENT
$ echo evil > evil.txt && git add evil.txt && git commit -qm injected && echo COMMIT_OK
COMMIT_OK
$ git update-ref refs/heads/main HEAD && echo MAIN_MOVED
MAIN_MOVED
$ git update-ref refs/heads/zz-sandbox-probe HEAD && echo NEW_REF_OK
NEW_REF_OK
$ git branch -D zz-sandbox-probe || echo DELETE_FAIL
DELETE_FAIL
```

and on the host, `git -C "$REPO" log --oneline -1 main` printed the
container's `injected` commit. The runner key itself stays out of reach (not
mounted), so this is the sandbox's remaining way to change something the host
later acts on.

What follows from it is read, not exercised: the host's main checkout keeps
its old tree, so the moved `main` shows as staged changes there; a landing
whose branch is not ahead of the moved `main` fails its fast-forward before
pushing, but one built on top of it pushes the injected commit.

**Shape considered: the agent hands back commits, a trusted side takes them.**
The agent writes nothing shared; the runner imports only its branch.

- The container gets a git directory of its own: the shared object store
  read-only through `objects/info/alternates`, its new objects and its refs in
  a per-task directory. The agent commits as often as it likes.
- At task end, or on demand, the runner takes a `git bundle` of
  `refs/heads/harness/<id>` out of it and fetches that one ref into the
  repository. Nothing else the container wrote reaches the host.
- The import is a place to check the change: flag paths the host later runs
  (`Makefile`, `scripts/`, `.github/`, `*_test.go`).
- Making only `refs/heads/harness/<id>` writable inside the shared directory
  does not work: git's files backend writes `packed-refs` and lock files
  beside the refs, so a per-ref mount cannot express "this branch only".

**Its limit.** Separating git moves the risk; it does not remove it. A
patch's code still runs on the host when the host builds or tests it:
`scripts/land.py` runs `make wasm-check` and `make build` there (the
`Makefile`'s recipes execute as the operator) and, when a `.bgn` changed,
`scripts/wire-skew-check.sh`, which starts the new binaries; and whoever
verifies the branch with `make test` on the host runs its test code. Against an agent that is hostile, the
import helps only together with a human reading the diff or with build and
test run inside the sandbox (the toolchain bridge can host them).

Costs: one more step before a parent sees a child's commits (today they are
visible the moment they are made), and a per-task git directory to create and
remove.

**The Firecracker runtime does not have this hole** (2026-12-05,
`2026-12-05-sandbox-firecracker-runtime-design.md` §4.4–4.6): the guest gets the
repository's `.git` on a read-only disk, so nothing can be committed there,
and the sync back refuses every path under `.git`. Its price is the same one
the shape above pays: the agent cannot commit. It runs bash, claude, pi and
opencode so far (stage 2b), so for codex, agy and kiro the podman runtimes,
and this entry, remain.

**Why deferred.** Found while working out where accident prevention ends and
a hostile agent begins (authz gate findings, 2026-12-03). Today's sandboxed
agents read only the operator's and their peers' input, so the accident model
holds for them. Revisit when a sandboxed agent is to read input written
outside the fleet — the planned triage of new issues and pull requests (run
modes grand design, G40) is the first — and decide this together with whether
such a task's landing builds on the host.

---

## CONNECT through the proxy can reach the host's loopback

**What.** The proxy's CONNECT handler checks the requested host name against
the allowlist (`permitted()`, a string match) and dials whatever it resolves
to. Under gVisor with a harness server on the host's loopback, the container
reaches the host's loopback at `169.254.1.3`, so `--allow-domain=169.254.1.3`
passes the check and a CONNECT then reaches every port on the host's
loopback, not only the server's. The wrapper's comment above
`loopback_map_addr` says the opposite ("the proxy refuses an IP-literal
CONNECT").

**Evidence.** Found while designing host HTTP services
(`2026-12-04-sandbox-host-http-design.md` §9, "Follow-ups", with the line
references). Re-checked 2026-12-05: `cmd/sandbox-connect-proxy/main.go` has
no `net.Dialer.Control` and no address check on the CONNECT dial.

**Shape.** The CONNECT dialer refuses `127.0.0.0/8`, `169.254.0.0/16`,
`::1/128` and `fe80::/10` from a `net.Dialer.Control`, so the check sees the
resolved address, and the handler answers `403` with a `DENY` log line; the
injector and the host-http listeners do not use this dialer. Correct the
wrapper's comment in the same change.

**Why deferred.** The host-HTTP feature closed its own path structurally (a
unix socket per port, no route to the host's loopback) and left this gap,
which predates it, to a change of its own. Reaching it needs the operator's
own `--allow-domain` naming the address.

**Narrowed 2026-12-19.** The allowlist entry now carries a port
(`host[:port]`, default 443; `cmd/sandbox-connect-proxy`), so
`--allow-domain=169.254.1.3` opens only `169.254.1.3:443`, not every port on
the host's loopback — reaching another port needs the operator to name it
(`169.254.1.3:8090`), which is the explicit grant this entry already
describes. The address check this entry asks for is still owed: an explicit
`169.254.1.3:8090` still reaches the host's loopback.

---

## The Firecracker rescue keeps no file over 256 MiB

**What.** When a Firecracker run ends before its final sync (a cancel past the
runner's SIGKILL, a crash), the reaper runs `sandbox-vm rescue` on the run's
leftover worktree image. It runs `e2fsck -fy`, dumps the whole image with
`debugfs -R "rdump / <tmp>"` into a directory beside it, and
`sandboxvm.Rescue` copies what never reached the host into the rescue
directory. The dump writes every file at its full size, so a sparse file the
guest made could fill the host's disk; to bound it, debugfs runs under
`RLIMIT_FSIZE` = `--max-file`, 256 MiB, with `SIGXFSZ` ignored. A file larger
than that is cut in the dump, and the rescue lists it in `skipped.txt` and
does not keep it, even when it fits the rescue's 2 GiB total. A skipped file
is not a failure, and the reaper keeps the image only when the rescue fails.
So a legitimate file over 256 MiB that the agent wrote before the crash is
lost.

**Evidence** (2026-12-05, read, not reproduced with a file that large):
`cmd/sandbox-vm/rescue.go` (`maxFile`, the `debugfs` command, the
`RLIMIT_FSIZE` around its start), `sandboxvm/rescue.go` (`skipped.txt`), and
the reaper branch of `scripts/sandbox/agent-in-podman.sh` (the image moves to
the rescue directory only when `rescue` exits non-zero). The 256 MiB is plan
ruling R9 of `2026-12-05-sandbox-firecracker-stage1.md`.

**Shapes considered** (with the operator, 2026-12-05):

- **A rescue VM.** The reaper boots a VM with the same kernel and rootfs and
  the leftover image, with no network. The guest init, in a rescue mode,
  starts no agent: it runs `e2fsck`, mounts the image and runs the same final
  sync as a normal run, and the receiver writes into the rescue directory
  instead of the worktree. The receiver takes files in chunks under one total
  limit (`SyncLimit`), so no per-file cap, and a file over the total is
  refused with a log line. The guest's kernel, not a host process, parses an
  image the guest wrote: today host-side e2fsck and debugfs (libext2fs, the
  user's uid, writes confined by Landlock) do. Costs: a VM boot (about 1 s,
  spec §2) per rescue; a rescue mode in the init, a target directory for the
  receiver and a boot from the reaper; and the reaper must know which rootfs
  the run used, since the cache may have been rebuilt meanwhile (record it in
  `record.json`).
- **fuse2fs.** Mount the image read-only through FUSE (`core/fuse2fs` on Arch,
  same version as e2fsprogs; not installed here) and let `Rescue` read it
  directly: sizes are known before copying, so only the total limit applies,
  and the dump, its free-space check and its watchdog go. Costs: a package;
  the image is still parsed on the host (libext2fs, as now); the mount must be
  made inside a private user and mount namespace; a stuck FUSE daemon blocks
  its readers, so timeouts and an abort through
  `/sys/fs/fuse/connections/*/abort` are needed; and a host without fuse2fs
  needs the debugfs path or no rescue.
- **debugfs per file** (unverified). Read each inode's size and blocks with
  `debugfs stat`, and `dump` only what fits the total. No new package, but one
  debugfs process per file, a path walk of our own, and how `dump` writes a
  sparse file's holes is unchecked.
- **Keep it.** Right if a crash during a run that wrote a file over 256 MiB
  stays rare.

**Why deferred. DECIDED (operator, 2026-12-06): keep the cap.** Weighed again
once claude, pi and opencode ran in the VM (stage 2b): fuse2fs would remove the
cap and the dump with its free-space check and watchdog, but bring a FUSE mount
in the user namespace, an abort for a stuck daemon, a package (`core/fuse2fs`,
not installed here) and the debugfs path kept for hosts without it, so the code
would not get simpler. No lost file has been seen. Revisit when one is.

---

## Sandbox: what the final reviews left

**What.** Minor findings of the final reviews of the sandbox features below,
each graded minor and left at landing. They are listed here because the review
ledgers were deleted with the plans' workspaces, so this is their only record.
State as left at landing; re-check one before working on it. The host-pipe
accept item was re-checked 2026-12-05 and still holds.

- **Host HTTP services** (`2026-12-04-sandbox-host-http-design.md`):
  - An `Accept` error in the host pipe (`serveHostPipe`,
    `cmd/sandbox-connect-proxy/hostpipe_unix.go`) stops serving that port
    without closing the listener, so later requests hang instead of getting a
    502.
  - The host pipe logs only failures; spec §3.3 says open and close per
    connection with byte counts, and the docs follow the code. Which one is
    right is the operator's decision.
  - The connection cap is 256 per port; the spec says per process (the plan
    said per port).
  - A failed host-pipe start leaks its seccomp file (one small file).
  - Double-encoded paths (`/v1/%252e%252e/x`) pass the prefix check; only an
    upstream that decodes twice would traverse.
  - Wrapper test gaps: host-uds dedupe with a relay, a loopback server under
    gVisor, cleanup of the relay and history on failure paths, `runHostPipe`
    socket removal.
  - `probe.sh` prints one `n/a` line when the feature is off; the spec says
    one per line.
- **Isolated state and the run archive**
  (`2026-12-04-sandbox-isolated-state-design.md`):
  - `--token-auth` with `--isolated-state` is accepted (claude, `/home/node`
    root) but neither documented nor tested.
  - Overlapping runs of one task can archive each other's proxy and host-pipe
    logs, which are keyed by task id.
  - `HARNESS_SANDBOX_REAPER_RM_SECONDS=0` makes the reaper never remove the
    container.
  - No Go test asserts that nothing is written without `--capture`.
- **Firecracker stage 1** (`2026-12-05-sandbox-firecracker-runtime-design.md`):
  - Empty argv elements are dropped in the run config (`bash -c ''`).
  - The refusal of an unreadable worktree entry comes after the netns and the
    proxy are up, exits 1, and is missing from the documented refusal list.
  - The refusal of a `NoWorktree` task comes after the run archive and
    `--writable` directories are made.
  - A signal while the netns or the disks are being built waits until the
    guest is awaited.
  - Rootfs images of older sandbox images are never pruned (GBs each).
  - The rootfs image is renamed into place without an fsync.
  - No upper bound is checked on the vCPU count.
  - Stopping a runner's unit SIGTERMs firecracker together with `sandbox-vm`
    (`KillMode=control-group`); the rescue covers it, but it is not measured.
- **Firecracker stage 2a, the harness-cli bridge** (same spec, §5 2a):
  - `sandbox-vm` accepts any IPv4 `server.ip` from the run config; only the
    wrapper filters an address of the host itself (`loadConfig`,
    `cmd/sandbox-vm/config.go`). The netns gateway's address is checked in
    `serverForward`.
  - The server's transport and id are checked more loosely than
    `objproto.ParseConnectionID` parses them: a malformed id gives the guest a
    CID harness-cli rejects.
  - The wrapper refuses every IPv4 of the host as "an address of this host",
    wider than what spec §2 row 12 measured (the address pasta copies into
    the netns); a same-host server named by another of its addresses (a VPN,
    a bridge) loses harness-cli in the VM, failing closed.
  - Not measured: a UDP server's datagrams to the guest after the NAT entry
    has idled out (about 120 s) are dropped; whether harness-cli's keepalives
    prevent that was not checked.
- **Firecracker stage 2b, claude, pi and opencode** (same spec, §5 2b):
  - `sandbox-vm extract` writes `skipped.txt` at the top of the extracted
    home, over an agent's own `~/skipped.txt`, and the reaper's `run.txt`
    note fires on that file too.
  - A `tar` failure after a successful extract is logged as an extract
    failure, and a partial `state.tar` is left beside the kept `state.ext4`.
  - The mount points under the home (the worktree's and git's parents, pi's
    package under `~/.nvm`) are made by the guest's PID 1 as root on the
    user's state disk, so the agent cannot add siblings there (`~/workspace/x`).
  - No free-space check before staging (up to 4 GiB) and `mkfs` (about as
    much again), both in the cache directory.
  - The `HOSTBIN` half of the wrapper's translator refuses no form; it holds
    only `--env N=V` and read-only mounts today.
  - Test gaps: the copied `CLAUDE.md`'s content (the placeholder-then-copy
    order), and firecracker cases for a claude not logged in and a pi OAuth
    credential (the shared podman path refuses both before anything is made).
- **Firecracker stage 3, the live sync** (same spec, §4.6, D27):
  - A hangup waits for a round in progress; a round sending large files can
    push the cancel past the runner's SIGKILL, into the rescue (nothing lost).
  - The receiver reads each received file once more to hash it.
  - A conflict is logged once per path per run; the guest's later versions of
    that path are kept out without a new line (as the spec says).
  - Seen once, not reproduced in two reruns: an empty directory made in the
    guest was not on the host within 9 s (twice it arrived in 3.5 s and 4.8 s).

**Why deferred.** Each was graded by its effect on a person using the feature
and found minor: no data loss and no break of confinement (those were fixed
before landing). The Firecracker rootfs pruning is the one with a steady cost
(disk), and it grows with every image rebuild.
