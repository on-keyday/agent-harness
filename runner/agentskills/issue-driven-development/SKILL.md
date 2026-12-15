---
name: issue-driven-development
description: Use when work runs as issue → the operator's answer → a worker task → landing — filing an issue with proposals, deciding one (`issue decide`) under the repository's human gate, supervising the worker it starts, verifying its branch before landing, and closing the loop. The order of the steps, the flags that must not be forgotten, and the checks that keep a "succeeded" close from being read as "done". The commands themselves are in supervising-workers.
---

# Issue-driven development

An issue is a question to the operator; **answering it starts a task**. The
commands are in `harness-cli skill supervising-workers` ("Filing issues"). This
is the loop around them: who may do which step, what to pass every time, what
the worker must be told, and what to check before its branch lands.

Landing itself follows the repository's own policy (`harness-cli skill
landing-to-main`); this loop ends at "the branch is verified and landed by
whoever owns landing".

It is not `running-parallel-workers`. That skill keeps several long-lived child
sessions, each carrying one backlog item after another, and the parent relays
the owner's decisions between them. Here the unit is one issue: a task that is
started or resumed to answer it, ends, and is verified from its branch. The two
can be combined; neither needs the other.

When the loop is run by a schedule with nobody present (a watcher that files, a
dispatcher that decides onto a pool of workers), the round's rules, the authority
the schedule needs and a template for the worker's instructions file are in
`scheduled-issue-rounds`.

## 1. File

`issue new --key <source>:<slug> --repo <repo> --title … --body … --proposal …`

- **Body for a reader who was not there**: what is wrong, what you saw, what you
  ruled out, and what you did NOT check. It reaches the worker fenced as data.
- **Two or three proposals**, each something a task can carry out as written, each
  with its cost. Whether to mark one as recommended is the filer's call — either
  works, but **the worker is told to question the framing whatever you write**
  (§2, item 3). A proposal is the filer's view of the problem before anyone
  measured it.
- Filing does not decide, but a task holding `issue_decide` may decide its own
  issue (`supervising-workers`). What gates a decide is the human gate you run
  under (§2); an issue the operator set aside is never decided.
- `--key` on every filing, so a finding is not filed twice.

## 2. Decide

**Where the human gate sits is a choice made per repository. Three patterns are
in use; find out which one you are in before you decide anything.**

- **Gate at the decision** (the default here): the operator approves a proposal
  first. A question mark is not approval. If you had to infer which proposal, say
  which number you assumed. An issue the operator postponed is not decided.
- **Gate at landing**: an agent decides on its own; a human looks at the branch
  before it lands. The worker never lands.
- **No gate before landing**: an agent decides and an agent (the lander) lands,
  after automated checks — regenerated files show no diff, build and tests pass,
  a review given only the diff, a search for private details leaking into
  public files. The human keeps what agents cannot take (in the
  repository that runs this, the deploy to production) and reads the lander's
  report afterwards. The worker records its design decisions (the options
  compared, why, what it checked) in the commit message so there is something to
  read.

In every pattern the worker has its diff reviewed before the commit (item 7
below). The patterns differ in who looks next, not in whether that review
happens: a review is better than none, so it is not left optional.

Which one to use is the owner's call, and the risk is the owner's. Where agents
decide, write down, in one place the deciding agent reads:
  - which issues an agent may never decide — name the kinds (side effects on
    production, passwords, network or router settings, edits to the owner's own
    documents, anything irreversible) and mark them in the title so the rule is
    mechanical;
  - the gates before a decide: machine load and memory, API quota, how many
    workers are alive (a cap on the live count is needed separately from a cap
    on starts per round), and how many issues one round may start;
  - the order: issues a human filed first, then the agent-filed ones that move
    the work most (a feature or root cause before a small fix);
  - the branch's state as the record of where a worker is: no commit = free, a
    commit = waiting to land, a `WIP:` commit with an issue trailer = reopen the
    issue and decide it onto the same task.

```bash
harness-cli issue decide --proposal N --text "$TEXT" \
  --deadline 3h --deliver commit --caps issue_edit \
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
- **`--caps` names what the worker holds, and naming none grants none.** A decision
  replaces the task's earlier authority, so a worker started without `--caps`
  cannot do the third ending in item 8 below (it cannot file a new issue). Give it
  `issue_edit`, and no more than the work needs. What you may grant is what you
  hold AND may delegate: `whoami` shows `delegate=`, and a decider with
  `delegate=none` is refused (`caps refused: … outside what you may delegate`) and
  nothing starts. That bound is the operator's to set (`--delegate-caps`), so a
  schedule that decides must be created with it.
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
  Quote it with `<<'EOF'` when it contains backticks. The eleven items below do
  not fit in 1000 characters: keep them in a file the worker can read (the
  repository's own place for worker instructions), and let `--text` say to read
  it in full and follow it, plus what is specific to this issue.
- Pipe issue ids from output into `issue show` / `close`; they take the full id.

**What `--text` must say**, because the worker starts without your context:

1. rebase onto the current trunk first (a worker's branch is cut once and goes
   stale);
2. what to build, and the files or paths you already read;
3. **question the issue's framing before adopting a proposal.** Another route is
   allowed; say so in the report and say why;
4. verify with the issue's own completion command and put its result in the
   report; where a unit test cannot reach (argv, keystrokes, clicks), run it live
   in the exact spelling the help prints;
5. add the missing tests in the same change wherever a test can check the
   behaviour: a positive control beside each refusal, a negative control when it
   is cheap. Never weaken, skip or delete a test or a verification script to make
   a change pass; if one has to change, name it and say why in the report;
6. record design decisions in the commit message: the options compared, why, what
   was checked, the sources read;
7. have one review given only the diff before the commit, and do not skip it
   because the tests pass: it looks for what the tests were not written to
   catch. Use a subagent of your own runtime, or a fresh session, that is given
   the diff and nothing else; if you cannot start one, say so in the report
   instead of skipping it silently;
8. end in exactly one of three ways: a finished commit; a `WIP:` commit (what was
   done, what remains, what was decided) with the issue id as a trailer; or a new
   issue for what needs a human. Leave nothing uncommitted — under `--deliver
   commit` it closes the issue `unfinished`;
9. on a reused task, sync to the trunk first; if an earlier issue's unlanded
   commit is still on the branch, do not touch it: file that work again and end;
10. if nobody is there to answer, do not ask: decide and record it. Name the
    operations that are forbidden and what to do instead;
11. run the full test target to a zero exit (or per package when the machine is
    loaded); report: changes / decisions and reasons / verification commands and
    results / what is unresolved, and the sha, to your `chat.<short-id>`; **do
    not land** — landing belongs to the supervisor.

## 3. Supervise

Wait for the worker's report on the agentboard. Do not arm `await-idle` for a
worker you asked to report back, and do not poll its screen. A message from the
operator arriving meanwhile is answered before the next tool call.

## 4. Verify before it lands

The report is the worker's claim. A check is worth what it can detect and what
the party being checked can change: a test the worker wrote, or a script it can
edit, proves only that the worker's version passes. In a scratch worktree, never
the worker's:

1. Rebase the branch onto the current trunk and read the whole diff — wire,
   authority and server files, docs, embedded skills and their mirrors included.
   First look for changes to the checkers themselves — a test deleted or
   loosened or skipped, a changed expected value, a verification script, a hook,
   a CI setting — and read those before anything else.
2. Run the full test target yourself, and where you can with the trunk's copy of
   the checkers rather than the branch's; a landing script's quick checks are not
   it.
3. **A refusal or guard the change adds: disable it and confirm the new cases go
   red**, then restore. A guard that cannot fail is not a guard.
4. Land by the repository's policy; if it does not name you as the one who lands,
   report the branch as ready and stop. A finding that breaks a present use is
   not landed: it goes back to the same worker (`issue reopen`, then `issue
   decide --task`). So does a checker weakened with no stated reason, and a
   report that says nothing about the diff-only review (§2, item 7). Any other
   finding is filed as a new issue.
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
