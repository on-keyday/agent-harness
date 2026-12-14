---
name: issue-driven-development
description: Use when a task of this repo goes issue → operator's answer → worker → landing — filing an issue with proposals, deciding one (`issue decide`) after the operator approves, supervising the worker it starts, verifying and landing its branch, and closing the loop. Repo-local — the commands are in supervising-workers and docs/issues.md; this is the order, the flags that must not be forgotten, and the checks before landing.
---

# Issue-driven development (this repo)

An issue is a question to the operator; **answering it starts a task**. The
commands are in `harness-cli skill supervising-workers` ("Filing issues") and
`docs/issues.md`. This file is the loop around them: who may do which step, what
to pass every time, and what to check before a worker's branch lands.

## 1. File

`issue new --key <source>:<slug> --repo <repo> --title … --body … --proposal …`

- Body for a reader who was not there: what is wrong, what you saw, what you
  ruled out, what you did NOT check. It reaches the worker fenced as data.
- Two or three proposals, each carrying out as written, each with its cost.
  Whether to mark one as recommended is the filer's call — **either is fine, but
  see §3: the worker is told to question the framing whatever you write.**
- Filing is not deciding. Do not decide an issue you filed or one the operator
  set aside.

## 2. Decide — only after the operator approves a proposal

A question mark is not approval. If you infer the number, say which one you
assumed. An issue the operator postponed is never decided.

```bash
harness-cli issue decide --proposal N --text "$TEXT" \
  --deadline 3h --deliver commit --agent-arg --permission-mode --agent-arg auto \
  [--task <ended task of yours> [--resume-conversation]] <issue-id>
```

- **`--deadline` always.** The default is 1h; a long implementation is cut at
  that point and the issue closes `closed:task_succeeded` although it is
  unfinished (the close reason follows how the run ended, not whether the work
  did). `--deliver commit` makes a dirty worktree close it `unfinished` instead.
  Research or audit work can take `--deliver none` and a short deadline.
- **Reuse an ended task id** with `--task` rather than minting one per issue. You
  usually hold no `spawn`, so this is also the only form open to you.
  `--resume-conversation` only to continue the SAME issue; for a new one the agent
  starts blank on purpose.
- **`--turn-end` is a choice, not a rule.** The default `any` ends the run when
  the worker's turn ends — fine for work that finishes in one turn, but a worker
  that stops to wait for you is then cancelled and the issue closes as if done:
  read the worker's report before trusting `task_succeeded`. `--turn-end off`
  keeps it alive until the deadline or your `cancel`, which is for multi-turn work
  you will talk to; forget the cancel and it holds its slot. For a peer that
  sends no report, `session await-idle` is the completion edge.
- `--text` is at most 1000 characters; long design goes in the issue body (4000).
  Quote it with `<<'EOF'` when it contains backticks.
- Issue ids go to `issue show/close` in full: pipe them from output.

**What `--text` must say**, because the worker starts without your context:

1. rebase onto current main first (a worker's branch is cut once and goes stale);
2. what to build, and the files or paths you already read;
3. **question the issue's framing before adopting a proposal.** Proposals are the
   filer's view of the problem, written before anyone measured; the worker may
   take another route, and says so in its report;
4. verify live where a Go test cannot reach (argv, keys, clicks): the dummy
   harness, in the spelling the help text prints;
5. fill missing tests in the same change: a positive control beside each refusal,
   a negative control when cheap;
6. `make test` exit 0; commit; report the sha to your own `chat.<short-id>`;
   **do not land** — landing is the supervisor's.

## 3. Supervise

Wait for the report (agentboard). Do not arm `await-idle` for a worker you asked
to report back, and do not poll. If a mid-turn message arrives from the operator,
answer it before the next tool call.

## 4. Verify, then land

On the report, in a scratch worktree (never the worker's):

1. Rebase the branch onto current `main`; read the whole diff — including wire,
   authority and server files, the docs, the embedded skill and its two mirrors.
2. `make test` (about 8–10 minutes; run it in the background and wait for it).
   `scripts/land.py` does NOT run it.
3. A refusal or guard the change adds: **disable it and confirm the new cases
   go red**, then restore. A guard that cannot fail is not a guard.
4. `scripts/land.py` from the scratch worktree, environment not stripped. It
   pushes, fast-forwards main and builds.
5. `harness-cli cancel <worker>`: an idle finished worker is not ended by
   itself, and the issue stays `running` until it is.
6. Remove the scratch worktree and branch (check it is clean and an ancestor of
   main first), and fast-forward your own session worktree.

## 5. Report the restart need by the landed paths

Not by commit count and not from land.py's hint: classify the paths.

- `webui/` and wasm: reload the browser. Never a server restart.
- `cli/` (minus `cli/cliopts/`), `tui/`: the client binaries only (`make clients`).
- Helpers (`harness-transcript`, `harness-stream-adapter`, `sandbox-connect-proxy`):
  resolved per request; `make helpers`, no runner restart.
- A wire (`.bgn`) change: **server first, then runners**.
- Name the daemon. A runner restart kills the agents on it; a deliberate server
  restart holds and re-adopts live tasks. The operator restarts both.

## Traps seen

- A close reason is the run's end, not the work's: check the report and the diff.
- A silent success is a finding. If a request is narrowed, clamped or dropped
  without a word, file it; do not document it as the spec.
- "The CLI has it" is not coverage — the operator works in the TUI. A feature
  that reaches only one of the three UIs needs a stated reason in the diff.
- A worker's own measurement is its claim until you re-run what matters.
