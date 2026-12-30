---
name: harness-setup
description: Use when asked to use, install, start or try this harness from OUTSIDE a harness task (HARNESS_TASK_ID is unset) — "use this agent harness", "run my tasks on it", "see if it works". Covers telling everyday use from a trial, reusing a server that is already up, pointing the runner at the user's repositories through its roots file, and why the server and runner are left running when your work is done. Repo-local — it needs a checkout of this repository.
---

# Setting up the harness for someone

`harness-server` and `agent-runner` are long-lived daemons. One pair serves
every task, from every session, until its owner stops it. **Never start and stop
them around a task**: stopping the runner ends every agent on it, including ones
other sessions started.

If `HARNESS_TASK_ID` is set, you are already inside a harness task and there is
nothing to set up: run `harness-cli skill harness-cli` instead.

Otherwise you are outside, and your job is normally to **get it running and hand
over**: the user then starts an agent inside the harness and gives the work to
that one. An inside agent has its own worktree, can be reached by other agents,
and carries only the capabilities it was given; you, outside, act with the
operator secret, which allows everything, and nobody can message you through the
harness.

## Everyday use or a trial?

| The user said | It is | At the end |
|---|---|---|
| "use this harness", "run X on it", or nothing clearer | everyday use | leave both daemons running |
| "try it", "check that it works" | a trial | `down`, if you started them |

Unsure: treat it as everyday use. To test a change to the harness's own code,
use the `dummy-harness` skill; that instance is not for real work.

## Everyday use

Run everything from the root of this checkout. If your shell does not keep its
environment between commands, repeat the `eval` in each one.

**1. Look for a running server first.**

```bash
bin/harness-cli ls                              # one the environment already names, or the default address
eval "$(scripts/local-harness.py env)" && bin/harness-cli ls   # one local-harness started here
```

If either lists a server and a runner, use it and go to step 3. If
`HARNESS_SERVER_CID` was already set and does not answer, that server is
someone's choice: ask, do not start another one. An error other than
`connection refused` may mean a server is there and you lack its operator
secret: ask then too.

**2. Only if there is none, start it.**

```bash
scripts/local-harness.py up          # builds, starts both, enrolls the runner; --agents NAME,... (default claude)
eval "$(scripts/local-harness.py env)"
bin/harness-cli ls                   # as a separate command, after `up` has returned
```

- `up` returning is not enough: some agent tools kill the processes a command
  leaves behind. If the separate `ls` is refused, ask the user to run `up` in
  their own terminal. Do not work around it by running `up` before each task.
- "already in use": something else holds the port, quite possibly another
  checkout's harness. Find out what it is before passing `--port`.

**3. List the user's repositories in the roots file.** The first `up` writes
`.harness-local/local/roots.json` with this checkout as the only root. Edit it:

```json
{"max_tasks": 4, "roots": [{"path": "/abs/path/to/repo"}, {"path": "/abs/other"}]}
```

The running runner rereads it within seconds; no restart. Each path must be the
top of a git work tree with at least one commit. `ls` shows the result in
`roots=`, or `roots_file_error=` when the file did not read. Edit this file for
every later change too, rather than passing `--roots`.

**4. Hand over.** Give the user this to run in their own terminal, with the
path filled in (`--repo` must match a root exactly):

```bash
eval "$(scripts/local-harness.py env)"
bin/harness-cli session new --repo /abs/path/to/repo --caps spawn,resume,exec_cowrite,notify
```

It opens an agent session inside the harness and attaches their terminal; the
WebUI and `bin/harness-tui` can open one too. Without `--caps` the session gets
no capabilities, so it could not start workers of its own. Your conversation does
not move with them: if work was already described to you, write it out as a
prompt they can paste.

If the user wants you to stay outside and drive the tasks yourself, as the
operator, that is fine too:

```bash
bin/harness-cli session new -d --oneshot --repo /abs/path/to/repo --prompt "..."
```

**5. Leave it running, and tell the user so**: that the server and runner are
still up, the WebUI address `up` printed, that the roots file is where
repositories are added, and that `scripts/local-harness.py down` stops both.
Run `down` yourself only when the user asks.

To have them come back after a reboot, ask first, since it installs OS services:
`docs/operations.md`, "Daemon lifecycle helpers", `server.py register` and
`runner-autostart.py register`.

## A trial

Steps 1 to 3, then the one-shot command of step 4 with a harmless prompt. Then `scripts/local-harness.py down`, but
only if you started the daemons in step 2. The data directory survives, so a
later `up` turns the trial into everyday use.
