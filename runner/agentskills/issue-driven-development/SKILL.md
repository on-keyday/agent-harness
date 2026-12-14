---
name: issue-driven-development
description: Use when work runs as issue → the operator's answer → a worker task → landing — filing an issue with proposals, deciding one (`issue decide`) only after the operator approves, supervising the worker it starts, verifying its branch before landing, and closing the loop. The order of the steps, the flags that must not be forgotten, and the checks that keep a "succeeded" close from being read as "done". The commands themselves are in supervising-workers.
---

# Issue-driven development

An issue is a question to the operator; **answering it starts a task**. The
commands are in `harness-cli skill supervising-workers` ("Filing issues"). This
is the loop around them: who may do which step, what to pass every time, what
the worker must be told, and what to check before its branch lands.

Landing itself follows the repository's own policy (`harness-cli skill
landing-to-main`); this loop ends at "the branch is verified and landed by
whoever owns landing".

## 1. File

`issue new --key <source>:<slug> --repo <repo> --title … --body … --proposal …`

- **Body for a reader who was not there**: what is wrong, what you saw, what you
  ruled out, and what you did NOT check. It reaches the worker fenced as data.
- **Two or three proposals**, each something a task can carry out as written, each
  with its cost. Whether to mark one as recommended is the filer's call — either
  works, but **the worker is told to question the framing whatever you write**
  (§2, item 3). A proposal is the filer's view of the problem before anyone
  measured it.
- Filing does not decide: an issue is decided after the operator approves a
  proposal (§2), and never one the operator set aside. Whether the task that
  filed an issue may also decide it is the server's check, not a rule written
  here — read the refusal if it comes.

## 2. Decide — only after the operator approves

A question mark is not approval. If you had to infer which proposal, say which
number you assumed. An issue the operator postponed is not decided.

```bash
harness-cli issue decide --proposal N --text "$TEXT" \
  --deadline 3h --deliver commit \
  --agent-arg --permission-mode --agent-arg auto \
  --task <an ended task of yours> <issue-id>
```

(`--agent-arg --permission-mode --agent-arg auto` is Claude's flag; another
agent needs its own equivalent, passed the same way.)

- **`--deadline` every time.** The default is 1h. A long implementation is cut at
  that point, and the issue closes `closed:task_succeeded` although the work is
  unfinished: the close reason follows how the run ended, not whether the work
  did. `--deliver commit` makes a worktree left dirty close it `unfinished`
  instead. Research or an audit can take `--deliver none` and a short deadline.
- **Reuse an ended task id** with `--task` instead of creating one per issue.
  Without `spawn` it is the only form open to you anyway. Add
  `--resume-conversation` only to continue the SAME issue (a pause, a send-back);
  for a new issue the agent starts blank on purpose.
- **`--turn-end` is a choice, not a rule.** The default `any` ends the run when
  the worker's turn ends: fine when the work finishes in one turn, but a worker
  that stops to wait for you is then cancelled and the issue closes as if done —
  read its report before trusting `task_succeeded`. `--turn-end off` keeps it
  alive until the deadline or your `cancel`, for multi-turn work you will talk
  to; forget the cancel and it holds its slot. For a peer that sends no report,
  `session await-idle` is the completion edge.
- `--text` is at most 1000 characters; long design goes in the issue body (4000).
  Quote it with `<<'EOF'` when it contains backticks.
- Pipe issue ids from output into `issue show` / `close`; they take the full id.

**What `--text` must say**, because the worker starts without your context:

1. rebase onto the current trunk first (a worker's branch is cut once and goes
   stale);
2. what to build, and the files or paths you already read;
3. **question the issue's framing before adopting a proposal.** Another route is
   allowed; say so in the report and say why;
4. verify live where a unit test cannot reach (argv, keystrokes, clicks), in the
   exact spelling the help prints;
5. fill missing tests in the same change: a positive control beside each refusal,
   a negative control when it is cheap;
6. run the full test target to a zero exit; commit; report the sha to your
   `chat.<short-id>`; **do not land** — landing belongs to the supervisor.

## 3. Supervise

Wait for the worker's report on the agentboard. Do not arm `await-idle` for a
worker you asked to report back, and do not poll its screen. A message from the
operator arriving meanwhile is answered before the next tool call.

## 4. Verify before it lands

The report is the worker's claim. In a scratch worktree, never the worker's:

1. Rebase the branch onto the current trunk and read the whole diff — wire,
   authority and server files, docs, embedded skills and their mirrors included.
2. Run the full test target yourself; a landing script's quick checks are not it.
3. **A refusal or guard the change adds: disable it and confirm the new cases go
   red**, then restore. A guard that cannot fail is not a guard.
4. Land by the repository's policy.
5. `cancel` the worker. A finished, idle worker does not end itself, and the
   issue stays `running` until its task does.
6. Remove the scratch worktree and branch (check first that it is clean and an
   ancestor of the trunk, in a separate command from the removal).

## Traps

- A close reason is how the run ended, not the work: check the report and the
  diff.
- A request narrowed, clamped or dropped without a word is a finding: file it
  rather than document it as the specification.
- "The command line has it" is not coverage when the operator works in a UI:
  a feature reaching one of several operator surfaces needs a stated reason.
- A worker's own measurement is its claim until you re-run what matters.
- Landing is the supervisor's step. A worker that lands has skipped the
  verification above.
