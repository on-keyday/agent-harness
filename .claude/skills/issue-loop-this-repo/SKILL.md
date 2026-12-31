---
name: issue-loop-this-repo
description: Use with issue-driven-development when the issue loop runs in THIS repository — the verification and landing steps that are specific here (the full test target, scripts/land.py, the negative control through verify_authz), how to decide which daemon needs a restart after a landing, and the three-UI rule. Repo-local — it names files other repositories do not have.
---

# The issue loop, in this repository

`issue-driven-development` (embedded, shipped to every repo) is the loop. This
file is only what differs here. Landing mechanics beyond `land.py` are in
`landing-to-main` (this repository is its "local trunk, fast-forward" mode);
the three-UI rule below is walked item by item with `surface-parity-checklist`.

## Verify and land (its §4)

- **Full test target:** `make test`, about 8–10 minutes. Run it in the
  background and wait for the exit line; `scripts/land.py` does NOT run it (its
  checks take 30–60 s). Do it for anything larger than a docs change.
  **On the operator's workstation, never run it whole:** its `go test ./...`
  makes the operator's terminal unresponsive, and parallel workers there run
  short of memory. Run the Go part on the remote test host — `make
  test-remote`, the host taken from `HARNESS_REMOTE_TEST_HOST`, which is set
  outside the repository — and locally only `make js-test scripts-test
  authz-test` (the remote host has no node) plus the cgo-free `sandbox-vm`
  line of the `test` target. A single touched package's `go test` stays
  local. Put the same in a worker's `--text`.
- **Rebase first.** A worker's branch is cut once from the trunk of that day.
  Rebase it onto the current `main` in a scratch worktree before reading the diff.
- **Negative control for an authorization refusal:** `scripts/verify_authz`
  (`make authz-test AUTHZ_SECTIONS=bound-caps,exec-place,forward-host,forward-place,identity,issue,issue-scope,kept-condition,kept-visibility,notify-view,restore-list,runner-drain,runner-edit,runner-maint,runner-scope,runner-view`; part of
  `make test`; a new group is added to that default or it never gates anything).
  Disable the refusal, confirm the new cases go red and the controls stay green,
  restore. `run_current.py` buffers its output until the end, so toggling the
  code mid-run by watching the log does not work.
- **Land with `scripts/land.py`** from the scratch worktree, environment not
  stripped. It checks, runs the wire-skew check, pushes, fast-forwards `main`
  and runs `make build`. Never cherry-pick onto the remote. `--host HOST` (or
  `LAND_REMOTE_HOST`, set outside the repository) makes the skew check, the wasm
  check and the binary comparison on another machine; one it did not make is made
  here, and `make build` always runs here. **Pass `--issue <issue-id>`** (once
  per issue) for the issues the landing carries out: after the push it sends
  `issue landed` for each, which is what `issue stats` measures the landing wait
  from. Without it, only an issue whose task's `harness/<task-id>` branch ends on
  a landed commit is found, which a squash or an amend misses.
- A **child of a parent session** reports ready instead of landing.
- Stage by explicit path only. Commit messages end with the co-author line the
  session was given. The repository is public: no local hostnames, addresses or
  private paths in committed files; `(operator, date)` provenance is fine, quotes
  are not.
- Keep your own session worktree fast-forwarded to `main` after each landing
  (`git merge --ff-only main` when it is not ahead). Do not wait to be asked.

## What needs a restart (its report)

Classify by the landed paths; the hint `land.py` prints counts commits and says
"restart" for a code move inside a daemon package.

- `webui/` and the wasm bridge: reload the browser. Never a server restart (the
  live server serves the directory from disk).
- `cli/` (minus `cli/cliopts/`) and `tui/`: client binaries only — `make clients`.
- The helpers a runner or the sandbox starts anew each time (`harness-transcript`,
  `harness-stream-adapter`, `harness-agent`, `sandbox-connect-proxy`):
  `make helpers`; no runner restart.
- A `.bgn` (wire) change: **server first, then the runners.**
- The operator restarts daemons. Name which one: a runner restart kills the agents
  on it; a deliberate server restart holds and re-adopts live tasks.

## What `--text` adds here

- Use the dummy harness (`scripts/dummy-harness.sh`) for the live check.
- The operator uses the TUI daily and the CLI rarely. "The CLI has it" is not
  coverage: a feature needs a TUI and a WebUI surface, or a reason in the diff
  that is functional impossibility (`surface-parity-checklist`, items 1–39).
- Embedded skills have one source in `runner/agentskills/`, byte-identical copies
  under `.claude/skills/` and `.agents/skills/`; `make test` enforces it, and
  fails a backticked repository path in an embedded skill.
