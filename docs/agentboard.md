# Agentboard

## Board reach

With no capability, a task **publishes** to its own `chat.<short-id>` (and
`chat.<short-id>.<suffix>`), its creator's and its direct children's
`chat.<short-id>`, `chat.operator`, the reply route of any message addressed
to it (on its own `chat.<short-id>`, or replying to one of its messages), and
`tree.<full-task-id>.<suffix>` for every task on its own ancestor
chain. Anything else — a peer it has no thread with, a free-form topic — needs
`board_peer`, and is refused with a message naming that bit rather than
dropped. `board_peer` is scoped like every other bit: it opens the
`chat.<short-id>` of the tasks its scope covers, and free-form topics only when
that scope is global — so `--caps …,board_peer --scope-for
board_peer=ids:<task>` lets a task report to that one task and nobody else,
and `--scope-for board_peer=global` is the unrestricted form. Those reply routes — a task's **contacts**, at most 64, the one that
has gone longest without writing again dropped first — are listed by `agent
contacts` for the task itself and on every `board subscribers` row (CLI, TUI,
WebUI) for the operator, which is what to read before granting `board_peer`.
`board clear-contacts <task> [--topic T]` forgets one of them, or all (gated on
`board_purge` and its scope; TUI: `x` in the subscribers view; WebUI: × and 「全消去」
on the row) — the only way to close a route short of a server restart, since
`caps set` removing `board_peer` leaves contacts alone. A message sent with
`agent send --no-contact` adds no contact at all — for a tool that publishes in
a task's name and reads no answer; it refuses no reply that the recipient's
reach allows anyway.
**Reading** is open except for other tasks' direct messages: another
task's `chat.<short-id>` (and its `.<suffix>` side channels), `chat.operator`,
and a `tree.<id>` the reader is not in need `board_observe`, by any agent verb.
`agent retained` on those lists only the caller's own messages instead of
refusing, so a sender can still check whether its message sits on a peer's
topic. Both are decided on every operation from the live spawn tree and grant,
so `caps set` and `caps set-parent` take effect immediately. Design:
`docs/superpowers/specs/2026-10-16-agentboard-reach-design.md`.

## Reading a conversation, not a topic

The board is keyed by topic and a conversation is not: each agent receives on
its own `chat.<short-id>`, so an exchange between two of them lives in two
topics and every topic-keyed view shows one side of it. **`board thread`**
follows `in_reply_to` across every topic instead, and each row says which
topic it landed on.

```bash
bin/harness-cli board thread                                   # every chain
bin/harness-cli board thread --seq 42                          # one chain
bin/harness-cli board thread --task <32-hex> --task <32-hex>   # a pair's exchange
bin/harness-cli board thread --conversation 60542da9+70fbad4a  # one conversation
```

**A chain is not a conversation, and `--conversation` is the one selector that
says so.** An unanswered publish is its own chain, and so is one sent with
`--topic` rather than `--in-reply-to`; measured on a live board, a two-party
exchange five minutes long was four chains and one conversation. `--seq` picks
one of those chains and `--task` unions in whatever either party discussed with
a third — the key printed in each section header is the unit the view groups by
and the export sheet contains.

The TUI opens it with `c` on the board modal's topic list, the WebUI with the
**Chains** toggle in the Board tab — both beside the topic view rather than
replacing it, and both drawing the CLI's own renderer, so the three cannot
show different trees. Agents get **`agent thread`**, which needs no
capability: it summarizes topics the task already subscribes to, which also
means it is bounded to that task's own side of a conversation and says so.

**Indent marks a fork, not a reply.** A message answered once keeps its
parent's depth; only one answered more than once steps right, and `re=<seq>`
on every row names the parent exactly. Indenting per reply was the first shape
and it does not survive a back-and-forth: measured on a real supervisor/worker
exchange, 31 messages reached depth 17 with no forks in them at all.

A body is escaped before it reaches a terminal, a viewport or the browser — C0
except newline and tab, DEL, and C1 — because the bytes come from a peer and
`ESC [ 2 J` clears a screen. Redirected or piped output is byte-exact instead,
and `--json` always is: the CLI is a data path as well as a display, and
escaping an extraction would corrupt it where nobody would see.

## Clearing a finished conversation

The same selectors that name a conversation for reading name it for clearing,
across every topic it spans. Two verbs, because the operator's two moments are
not the same one: withdraw when the discussion ends so a resumed peer cannot
re-read it and act on it again, then destroy it once whatever was worth keeping
has been taken out.

```bash
bin/harness-cli board thread          --conversation 60542da9+70fbad4a   # look
bin/harness-cli board retract-thread  --conversation 60542da9+70fbad4a   # agents lose it
bin/harness-cli board purge-thread    --conversation 60542da9+70fbad4a   # bytes gone
```

Both are gated on `board_purge` — no new bit, since `board retract` and `board purge`
already reach the same messages one at a time — and **neither takes a `<topic>`
argument**: a conversation spans topics by construction, so naming one cannot
select one conversation. **A selector is required.** `board thread` with none
prints every chain on the board, and a destructive twin inheriting that default
would mean the whole board; the refusal names the three flags rather than
assuming one.

Retract alone does not clear a screen. A withdrawn message leaves every
agent-facing path and stays on the operator surfaces marked `RETRACTED` —
deliberately, so an agent cannot shrink the audit window — which is what makes
"withdraw now, export later, purge after" a workflow rather than a data loss.
`purge-thread` reaches the messages `retract-thread` already withdrew, and the
board is the only copy: the WebUI chains view has an **Export** button, and
`board thread` with the same selector prints exactly what will be removed.

The result names the conversation and then counts every outcome, zeros
included — a thread arrives half-withdrawn in normal operation, because
replying to a message withdraws it, so `already-withdrawn` is a category of its
own rather than a failure:

```
thread: claude/70fbad4a ↔ agy/60542da9   10 message(s)   14:47:09–15:03:57
  retracted 5   already-withdrawn 5   not-found 0   failed 0   skipped 0
```

In the TUI both are on the chains list inside the board modal — `w` retracts
the highlighted conversation, `X` purges it, the same letters that mean retract
and purge on one message in the topic view. In the WebUI they are buttons on
each conversation's header in the Chains view, beside nothing else that
destroys: the Export modal stays export-only, because what it holds is
everything currently displayed rather than one thread.

## Writing to the board as the operator

```bash
bin/harness-cli board send --topic chat.<8-hex> --reply-to chat.operator please look at the failing test
bin/harness-cli board send --in-reply-to <seq> --reply-to chat.operator thanks   # answer an agent
bin/harness-cli board send --topic chat.<8-hex> --no-wake --data - < notes.md    # queue, don't wake
bin/harness-cli board wake chat.<8-hex>                                          # wake them now
```

`board send` publishes in the operator's name: every row shows
`from=operator` (`sender_kind: operator` in JSON), never a borrowed task id.
It is gated on the `board_send` bit, which an operator holds through `all`;
granting it to a task lets that task speak as the operator, so the message
keeps the task in `from_task` for attribution.

**Replies come back on `chat.operator`.** An agent answers with
`--in-reply-to` alone, and the answer goes where the message asked. A message
with no `--reply-to` has nowhere to go, so a reply to it is refused with
`no_reply_route` rather than landing on a topic nobody owns. The TUI and WebUI
ask for answers on `chat.operator` on every send, new message or reply;
`ctrl+r` in the TUI editor, or clearing the field in the WebUI, sends a note
that wants no answer on the board. The CLI adds nothing you did not type. `chat.operator` is reserved:
no agent may subscribe to it, so a reply there wakes nobody, and you read it on
the board like any other topic. It ages out with the ordinary topic TTL. The
same refusal applies to answering a `server` message (an await-idle notice).

`--no-wake` retains the message without typing a wake prompt into anyone's
terminal; it reaches them on their next turn, or when `board wake <topic>`
wakes every subscriber at once (publishing nothing). `board wake` does not
check whether anything is unread. Agents have neither: `agent send` cannot
suppress a wake.

In the TUI board modal, `m` sends on the open topic, `a` replies to the
selected message (in the editor, tab turns the wake off, `ctrl+r` the reply
destination, and `ctrl+t` keeps the message after it is answered — the
`--no-retire-on-reply` of the CLI), and `p` wakes the topic. In the chains view
`a` replies to the newest message of the highlighted conversation; an earlier
one is answered from the topic view, which has a cursor per message. The WebUI
composer carries the same three as a wake checkbox, the reply-to field and
「返信後も残す」. In the WebUI board view, a composer
under the topic's messages sends (Enter; Shift+Enter is a newline), ↩ on a
message turns it into a reply until sent or cancelled with ×, and ⏰ Wake sits
in the topic header. The Chains view has ↩ on every row and the same composer
under it; there it only replies, since a conversation has no single topic to
send a new message to.

```bash
bin/harness-cli caps                       # capability names + scope forms
bin/harness-cli session new -d --repo /abs/repo --prompt "..." --caps none
bin/harness-cli session new --repo /abs/repo --caps cancel --scope ids:<sibling>
bin/harness-cli caps set <task-id> --caps all,-spawn --scope subtree \
    [--cascade] [--keep-conns]             # LIVE re-grant
bin/harness-cli session rename <task-id> nightly-ci   # display name ("" clears)
```

`caps set` rewrites a live task's authority with no restart — effective
on its next request. The operator may rewrite any task as given. A task may
re-grant only a strict descendant inside its `resume` scope — never itself,
an ancestor or a sibling, which answer *no such task* — and the result is
what a resume with the same flags would grant: bounded by the task's own caps,
reach and delegation bound, with an id outside them refused with the reason
(docs/superpowers/specs/2026-11-22-delegated-regrant-and-rename-design.md).
`caps what-if` from inside a task previews under the same rule.
`session rename` sets a task's display name (`name=` in `ls`, the board sender
label; at most 64 bytes, no control characters) under the same rule, except
that no task may rename itself. On `caps set`, `--delegate-caps` /
`--delegate-scope` rewrite the target's delegation bound (see [Delegation bound](capabilities.md#delegation-bound)); `--cascade` clamps its descendants too, and a
narrowing drops the affected tasks' open connections unless
`--keep-conns`. The TUI task list binds this to `a` (a selection
picker; `A`/`N` = all/none quick-set: on an override's rows of that override,
which takes only what it can hold, on the delegation rows of the bound,
elsewhere of the task's own capabilities) and the WebUI task sheet to 「🔑 caps/scope 再付与」.

Every task also records **who last granted its authority** — wrote its caps
or scope — and when. `ls` shows it as
`granter=<source>@<actor> (<age>)`, e.g. `granter=spawn@3f2a9c1d (2h ago)` or
`granter=operator_caps_set@operator (5m ago)`; `ls --json` / `session ls` carry
`authority_source`, `authority_actor`, `authority_actor_hidden`,
`authority_at` and `authority_age_ms`. The sources are `spawn` (created by
another task), `operator_spawn`, `operator_caps_set`, `task_caps_set` (a task
re-granted its descendant live; the actor is that task), `cascade` (clamped by a
`caps set --cascade` on the actor), `resume` (a resume that re-granted), and
`unknown` for a task recorded before this field existed. `caps set-parent` /
`--swap` grant nothing — caps and scope are untouched — so they leave the
record alone; who moved the link, and when, is a separate record shown as
`reparent=<actor> (<age>)` on a task that was moved (`parent_changed_by`,
`parent_changed_at`, `parent_changed_age_ms` in the JSON). An actor the caller cannot see reads `@hidden`. The
TUI `d` popup, the WebUI task row and every `caps audit` holder line show
the same label. It is what explains a task that is wider than its parent: a
grant the operator wrote, or a parent narrowed after the fact.

`caps audit` answers the opposite question — not "what does this task
hold" but "who holds `spawn` right now" — for a grant that outlived its
reason:

```bash
bin/harness-cli caps audit                 # one line per capability, strongest first
bin/harness-cli caps audit --cap spawn     # its holders, tasks and schedules, each with the line that revokes it
bin/harness-cli caps audit --all --empty --json   # ended tasks too, unheld bits too, JSON Lines
```

Each capability is tiered 強 / 中 / 弱. Each holder is labelled with its
id, agent, repo, status and prompt head, and shows the scope that bit
resolves to, `*` when it comes from a `--scope-for` override. `spawn`,
`notify`, `board_observe` and `board_send` reach the
server's shared resources whatever the task's scope says, so they show
`global（固定）`: global, and not narrowable by `--scope` or
`--scope-for`. The runner bits (`runner_admin`, `runner_enroll`,
`runner_maint`) are scoped, through the tasks a runner's key is bound to. A row
lists the tasks holding that literal bit — what a
revoke removes — and notes the stronger bits that imply it (`exec_view`
is also granted by `exec_cowrite` and `exec_control`).

**A schedule is a holder too.** Every firing writes a schedule's stored
grant onto its bound task (see [Schedules](schedules.md)), so taking a bit
off that task lasts only until the next firing. Each bound schedule, and each
whose first firing has yet to create its task, is listed after the tasks
under every bit its stored grant carries, labelled `schedule <id8> → task
<id8>` with `every firing writes this onto task <id8>`. It is listed whether
or not that task is live, because between firings the task has normally
ended. A bound task whose caps differ from its schedule's stored caps is
marked `overwritten at every firing by schedule <id8>`. `--cap` prints each
holder's revoke line: `schedule edit <id> --caps …` for a schedule, and for a
bound task `caps set … --also-schedule` when the two carry the same caps or
`--task-only` when they differ. The schedules come from `schedule ls` and one
`schedule show` per schedule. An unbound schedule fires nothing, so it holds
nothing.

**The audit leads into the creator tree.** Choosing a holder shows where
that task sits rather than jumping to re-grant, and you re-grant from the
task itself.
- **TUI:** `i` opens the audit.
  - `enter` on a holder switches the task list to tree order with the
    cursor on that task, so `a` re-grants it.
  - `t` on a bit marks its holders `◆`; `T` clears the mark.
  - In tree order each task's ID cell ends with its strongest tier and
    how many bits it holds at it, e.g. `強3`.
- **WebUI:** the audit is 「権限の棚卸し」, folded under the タスク tab's
  tree.
  - Each tree node carries the same tier mark.
  - 「権限で強調」 rings one bit's holders and dims the rest.
  - A holder chip turns the tree on, selects its bit and brings the node
    into view. The node opens the task sheet with its 🔑 re-grant.

Ended tasks are marked too, because a resume brings their recorded caps
back, so the audit (and `caps reach` / `caps what-if`) reads every finished
task, not the list's newest 100. A finished task older than those 100 is
kept in the TUI table, with its creators, while the audit points at it.

`caps reach` answers the per-task question: what ONE task reaches, per
capability it exercises, what it sees, and what it may hand down —

```bash
bin/harness-cli caps reach <task-id>               # every bit, then view and delegate
bin/harness-cli caps reach <task-id> --cap cancel  # one bit
bin/harness-cli caps reach <task-id> --json        # full ids
bin/harness-cli caps reach <task-id> --tree        # also: the reached tasks in the creator tree
```

```
caps reach 589d8017  granter=operator_caps_set@operator (1m ago)
  cancel         act 2: 589d8017 bbca566e   see +1: 2bb4b0b7
  view           see 3: 2bb4b0b7 589d8017 bbca566e
  delegate       caps=spawn,cancel  act 2: 589d8017 bbca566e   see +1: 2bb4b0b7
  also holds (no per-task reach): spawn
```

`act` is the tasks the bit may be pointed at, `see +N` the ones only seen.
`delegate` is what a spawn by this task would be allowed to give: `caps=` the
bits a child can actually receive (its caps inside its bound), then the ids it
may write into a child's scope as action ids and, after `see +N`, as view-only
ids — inside its own reach AND its bound, exactly as the server checks a
spawn. An `exec_control` holder is shown its
`exec_view` / `exec_cowrite` reach under those bits' own scopes, as the attach
gates resolve them, and `exec_resize` inside `exec_view`'s scope (a resize
rides an observer attach). Bits that name no task — `spawn`, `notify`,
`board_observe`, `board_send` — have no per-task reach: the
report names the ones held on an `also holds (no per-task reach):` line. It reads the caller's own listing, so a global set prints as
`global (+ tasks you cannot list)` rather than as the tasks that happen to be
listed. `wider than parent:` appears when the task reaches or sees beyond its
creator; that is never a defect by itself — `granter=` says who made it so.
It is computed only over an operator's listing: an agent's listing has gaps
between its parent and its targets, so for an agent the line reads `not
computed (your listing is partial)`.
The same command runs from the TUI and WebUI command lines.

`--tree` adds the same answer per task: each listed task a line reaches,
named as `caps audit` names a holder (id, agent, repo, status, prompt head)
and placed under its creator, with the bits that act on it, whether it is
seen, and whether it may be handed down. Creators no line reaches are drawn
too, marked `act=none see=no delegate=none`, so a reached grandchild is not
cut loose from its root. It does not combine with `--json`, whose full ids
join with `ls --json`'s `created_by`.

```
  reach tree (by creator):
  11111111 claude repo Running  act=none see=no delegate=none
  └─ 22222222 claude repo Running  act=all 2 bits above see=yes delegate=act  (this task)
     ├─ 33333333 codex repo Running  act=cancel see=yes delegate=act
     └─ 55555555 claude repo Succeeded  act=cancel see=yes delegate=act
  66666666 claude repo Running  act=cancel see=yes delegate=none
```

In the WebUI the task sheet's 「🎯 到達範囲を見る」 puts the creator tree into
**reach mode** for that task: a selector of the same entries replaces
「権限で強調」, the tasks it acts on are filled, the ones it only sees are
outlined, the rest dim, and a global answer shows a banner instead of filling
every node. Escape (outside a text field or terminal), the banner's ✕ or
closing the tree leaves it. A node wider than its
parent carries a dotted ring, in or out of reach mode, whose tooltip is the
`wider than parent:` line.

`caps what-if` shows what a change would do **before it is sent**: a `caps
set` (with or without `--cascade`), a spawn by the task, or a `caps
set-parent`. Nothing is sent but the listing request; the answer comes from the
code the server enforces with — the cascade's clamp is one function the server
and the what-if both call.

```bash
bin/harness-cli caps what-if <task-id> --caps spawn --cascade          # a re-grant
bin/harness-cli caps what-if <task-id> --spawn --caps cancel --scope subtree   # a child it would create
bin/harness-cli caps what-if <task-id> --parent-none                   # a reparent
```

```
  220708dd  caps=cancel → none
      cancel         -1: 220708dd
  251180f8  caps=spawn,cancel → spawn
      cancel         -2: 220708dd 251180f8
  command: harness-cli caps set 251180f8169421c8e1442ac9d100dfca --caps spawn --cascade
```

Each changed task gets its changed halves under the keys `ls` prints, then
per bit the tasks it gains (`+N`) and loses (`-N`) — `view` for what it sees.
A spawn's child is `new`, and every ancestor whose subtree would hold it gains
it. A change the server would refuse prints the server's refusal instead (`scope
id … is outside your own scope`, `would make … its own ancestor`). The last line
is the command that makes the change — for a spawn, `command (run by <id>):`,
since it is the creator's to run. Over an agent's listing the report starts
`(over your listing only)`. The same command runs from the TUI and WebUI
command lines.

In the WebUI the task sheet's 「🔮 caps set / spawn をプレビュー」 opens the
re-grant dialog as a preview, where 「このタスクに caps set」 / 「このタスクが子を
spawn」 picks what its controls describe, and 🔑's dialog has 「プレビュー」 beside
適用. Either one draws the answer on the creator tree instead of sending it:
changed tasks are ringed, a spawned child is drawn dashed under its creator, and
a panel (「プレビュー: caps set（未送信）」) lists the diff and the command with a
📋 copy button and 「↩ ダイアログに戻る」, which reopens the dialog as it was
left. The overlay
stays through the poll; Escape, its ✕, closing the tree or reach mode clears it.

The **subtree** walk follows each task's parent link (who spawned whom,
`by=` in `ls`). The link itself is mutable on a live task, by the operator
anywhere and by a task holding `reparent` inside its own subtree only (see
[Moving a parent link](capabilities.md#moving-a-parent-link)):

```bash
bin/harness-cli caps set-parent <task-id> --parent <task-id>  # move under another task
bin/harness-cli caps set-parent <task-id> --none              # detach to the root
bin/harness-cli caps set-parent <task-id> --swap              # invert with its current parent
```

`--swap` is for the mid-flight role reversal: the task takes its
parent's place (inheriting the parent's own parent, possibly the root)
and the former parent becomes its child — applied atomically, so no
half-swapped state is ever visible. Caps and scope are untouched
(combine with `caps set` to actually shift authority), no connection is
dropped, and cycles are rejected. Task ids, worktrees and conversation
history stay put — that is the point: the alternative was destroying
and recreating both tasks. The TUI binds this to `A` (root / swap /
task picker) and the WebUI task sheet to 「⇄ 親タスク変更」; both also
accept the typed `caps set-parent` / `set-parent` command forms.

On **resume** — which needs `resume`, or `resume_exact` for `--exact` — the
task's persisted authority is kept by default; the
two halves re-grant independently — `--caps` re-grants the mask,
`--scope` re-grants the scope (each only when literally given; in the
WebUI, typed on the command line or set in the Resume… dialog's 権限
override). This composes with the
podman sandbox (see [`scripts/sandbox/README.md`](../scripts/sandbox/README.md)) as a server-layer
confinement: `--caps none` closes the control-plane escape path (an
agent spawning an unsandboxed child) regardless of what is inside the
container.
