---
name: harness-setup
description: Use when asked to use, install, start or try this harness from OUTSIDE a harness task (HARNESS_TASK_ID is unset) — "use this agent harness", "run my tasks on it", "see if it works". Covers telling everyday use from a trial, reusing a server that is already up, pointing the runner at the user's repositories through its roots file, and why the server and runner are left running when your work is done. Repo-local — it needs a checkout of this repository.
---

# Setting up the harness for someone

`harness-server` and `agent-runner` are long-lived daemons. One pair serves
every task, from every session, until its owner stops it. **Never start and stop
them around a task**: stopping the runner ends every agent on it, including ones
other sessions started.

Check where you are first: `echo "$HARNESS_TASK_ID"; pwd`.

- **`HARNESS_TASK_ID` is set**: you are inside a harness task and there is nothing
  to set up. "Use the harness" then means using it from here: read `harness-cli
  skill harness-cli`, and `harness-cli skill supervising-workers` to hand work to
  other sessions. Do two things from this file. Your first reply gives the user the
  way in to **this** session, before anything else, with the keys from "Once they
  are in" in step 5, and then two or three rows of the table there, the skills they
  can call here. The rest is not for you.

  Take HOST:PORT from `HARNESS_SERVER_CID` (`ws:HOST:PORT-...`) and fill in both,
  with your task id:

  - WebUI: open `http://HOST:PORT/#psk=<operator secret>` in a browser and pick this
    task.
  - TUI: `HARNESS_OPERATOR_PSK_FILE=<file with the operator secret> harness-tui
    --server-cid 'ws:HOST:PORT-*'`, then `r` on this task; `Ctrl+]` leaves it running.

  The secret is in the server's data directory, in `operator-psk`. The user fills
  it in; do not look for it. Say that this is the address the runner uses: from
  another machine, or behind a proxy, theirs can differ, and 127.0.0.1 works only on
  the runner's own machine. With `wss:` the page is `https://`; with `udp:` you do not
  know the page's port, so ask for it instead of guessing.
- **It is unset, but the path is under `.harness-worktrees/<task id>/`**: someone
  opened you by hand in the checkout of a task. A harness already exists, and this
  directory belongs to that task; its agent may be working in it now.
  - Do not run `scripts/local-harness.py` or edit files here. The script works
    from the checkout it sits in, so `up` would start a second harness with its
    data in this directory, which can be removed when the task ends.
  - The main checkout is the first line of `git worktree list`. If that is this
    repository, `cd` there and carry on below. If it is another one, use that path
    as the user's repository, never the worktree's.
  - The directory name is the task id. For more work on the same thing, look for it
    in `ls` and continue that session instead of opening a new one. If it has
    ended, open it as in step 4 with `--resume <task id> --resume-conversation`
    added and `--caps` left out, which keeps the ones it had.
- **Neither**: you are outside. Carry on.

Outside, your job is to **get it running, open a session
inside it, and show the user how to join that session** from the TUI or the
WebUI. The agent inside does the work: it has its own worktree, other agents can
reach it, and the user can watch and answer it. You, outside, act with the
operator secret, which allows everything, and nobody can message you through the
harness.

**Every reply you give the user once a session is open says how to reach it in the
TUI and in the WebUI**, a report of finished work included. Someone who reads only
"the tests are written" never learns that there is a screen to work from. The first
such reply gives the two commands of step 5, filled in, the keys to look around
with, and two or three skills to call there: "press `r` in the TUI" is no use to
someone who has never opened it.
Later replies need a line or two.

## How it is laid out

It is built for a fleet: one always-on server, one runner on each machine that has
repositories (Linux, Windows, VMs, cloud hosts, some reached through another
runner; one runner serves many repositories and tasks), and clients (CLI, TUI,
WebUI) anywhere. Work is mostly interactive sessions that outlive the client that
opened them, and issues and schedules start sessions with no client connected.
That is why the daemons stay up.

On a single machine `scripts/local-harness.py` sets up both and is enough; this
skill covers that case. If the user wants several machines, or already has a
server elsewhere, follow the README's "Starting the components by hand" instead
of `up`.

## Everyday use or a trial?

| The user said | It is | At the end |
|---|---|---|
| "use this harness", "run X on it", or nothing clearer | everyday use | leave both daemons running |
| "try it", "check that it works" | a trial | `down` once the user has looked, if you started them |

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

**3. Choose the repository.** The first `up` writes
`.harness-local/local/roots.json` with this checkout as the only root.

- **The user named no repository**: change nothing and open the first session on
  this checkout. It works as it is, and the agent there has the harness's own
  docs and code to answer questions from. Tell the user their repositories go in
  the roots file when they want them.
- **The user named one**, or you were asked from inside one: add it, and keep this
  checkout listed:

```json
{"max_tasks": 4, "roots": [{"path": "/abs/path/to/this/checkout"}, {"path": "/abs/path/to/repo"}]}
```

The running runner rereads it within seconds; no restart. Each path must be the
top of a git work tree with at least one commit. `ls` shows the result in
`roots=`, or `roots_file_error=` when the file did not read. Edit this file for
every later change too, rather than passing `--roots`.

**4. Open a session, in the agent's auto mode.** `--repo` must match a root
exactly. Put the work you were given in `--prompt`; leave `--prompt` out if there
is none yet.

```bash
bin/harness-cli session new -d --repo /abs/path/to/repo \
  --caps spawn,resume,exec_cowrite,notify \
  --agent-arg --permission-mode --agent-arg auto \
  --prompt "..."
```

It prints the task id. Keep `--caps` even when this piece of work does not need
it: the session is the user's from now on, and without the flag it holds no
capability at all, so the first `/running-parallel-workers` or
`/independent-review` they type in it is refused. The two `--agent-arg` are
claude's auto mode; without it the agent stops
at its first file write to ask. The flag belongs to the agent CLI, so for
another `--agent` pass that one's:

| Agent | Flag |
|---|---|
| claude | `--permission-mode auto` |
| codex | `--approve-for-me` |
| agy | `--mode auto` |
| opencode | `--auto` |
| kiro | `--trust-all-tools` |
| pi | none for tool calls; `--approve` trusts the project folder |

Each word is one `--agent-arg`. If the CLI refuses the flag, look in its `--help`.
Do not fall back to a `--dangerously-*` flag unless the user asks for it.

What matters is where the user ends up: in the TUI or the WebUI, working with a
session themselves. The session above gives them one to join, so it is the
default. A `--oneshot` is fine when nobody needs to watch, answer or correct the
work, but it exits after one answer and leaves no session to join, so step 5 says
what to tell the user then. Give it the same `--caps` and auto-mode flag, and check
what it produced rather than its status: one that was refused a file write still
ends `Succeeded` with nothing done.

For more work on the same thing, continue the same session. There are two ways in,
and both end as input to its terminal:

- **Something to tell the agent** (a task, a correction, an answer in words):
  `board send`. The runner types only a short wake line, and the agent's inbox
  hook hands it your text, so length and line breaks do not matter. An agent
  whose hooks do not run is woken but has to fetch the text itself.

  ```bash
  bin/harness-cli board send --topic chat.<first 8 hex of the task id> --reply-to chat.operator --data - <<'EOF'
  ...
  EOF
  bin/harness-cli board read chat.operator      # its answer, if it sent one
  ```

  Look at the screen first (`bin/harness-cli session snapshot <task-id>`). If it
  shows a question or a menu, the wake line and its Enter land on that and can
  choose the highlighted answer; on the "do you trust this folder" question that
  is "No, exit", and the session ends. Wait until the user has answered, or add
  `--no-wake`: the text is then handed over at the next turn. Do not go by `ls`
  alone: `blocked:permission` there is the agent's own report, and an agent that
  does not report shows nothing.

- **Control of the terminal itself** (a menu, a permission question, Esc,
  `/clear`, a shell or another TUI): `session snapshot` to see the screen,
  `session send` to type, `session snapshot` again to see what it did. Send an
  agent's text and its Enter in two calls (`session send <task-id> "..."`, then
  `session send -e <task-id> '\r'`); in one call the text can stay unsent.

To wait for a turn to end, bound it: `timeout 300 bin/harness-cli session
await-idle --signal any <task-id>`. Idle is not done: it also fires on a question.
Then look at `ls` and `bin/harness-cli session snapshot <task-id>`. In a
repository the agent has never been used in, it may be sitting at its "do you
trust this folder" question with the prompt not started; that answer is the
user's to give, in the TUI or the WebUI.

For your own part, read the skill before you improvise; the binary prints it, and
the commands are the same from here as from inside a task:
`bin/harness-cli skill supervising-workers` to open, resume, wait for or end
sessions and read their diffs, `bin/harness-cli skill session-debugging` to read a
screen, type into it, or find out why a session looks stuck.

**5. Hand the session over.** Your first reply after opening it, or after finding
one already open, always has these two parts, also when the work is finished,
unfinished or stopped at a question: the way in, and what they can call there.
Put them before the details of the work. Every later reply ends with the way in
again, in one or two lines: the task id, `r` on it in the TUI, the same task in the
WebUI, and that the next request can be typed there directly. Give the commands
again if the user may not have used them yet.

The way in is both of these, with the values filled in, and the task id to look
for:

```bash
# TUI: r on the task joins its session, Ctrl+] leaves it running
cd /path/to/this/checkout && eval "$(scripts/local-harness.py env)" && bin/harness-tui --repo /abs/path/to/repo
# WebUI: prints the address with the login in it; open it in a browser
echo "http://127.0.0.1:8539/#psk=$(cat /path/to/this/checkout/.harness-local/local/operator-psk)"
```

The second line prints the operator secret, so let the user run it; do not run it
yourself or paste its output.

Once they are in, tell them these too, or they will look at one session at a time:

- TUI, on the task list: `g` shows every live session side by side (`Enter` there
  joins the focused one, `q` goes back), `S` opens a new session, `?` lists all the
  keys.
- WebUI: the 「🔲 グリッド表示」 button above the task list is the same grid.
- Which one for what, as one line: the TUI for talking to an agent and for the grid,
  the WebUI for reading (files, the agentboard, issues, the tree of which task
  started which).

Stop there in the first reply; more at once only confuses. Bring up the rest when
the work calls for it: port forwarding, set up from the TUI, when something the
session runs has to be opened from the user's machine; the SSH gateway
(`ssh-gateway start` in the TUI), when they want to reach the session with their own
ssh or a remote editor. It serves no scp: files go with `file push` / `file pull`.
See `docs/tui.md` and `docs/exec-ssh-x11.md`.

After a one-shot, the way in is the same, but the key depends on the agent. For
claude it is `R` (capital) on the finished task: it opens a session on the same
branch, with a new conversation. In the WebUI it is the task's Resume without the
conversation. Not `r`: it continues the conversation, claude cannot continue a
one-shot's, and the session ends at once. For codex, agy, opencode, pi and kiro
`r` is the better key: it opens the one-shot's own conversation.

What they can call: in a claude session, joined from the TUI or the WebUI, they
type the name after a slash, with what they want after it, and press Enter. A user
who does not know these exist never calls them, so give them the two or three rows
that fit their work best, in their language:

| Type | What it does | `--caps` it needs beyond step 4's |
|---|---|---|
| `/running-parallel-workers` | runs several sessions at once, one item each, and brings the decisions to the user | none |
| `/issue-driven-development` | files problems as issues; the user's answer to one starts the work | `issue_edit,issue_decide`, and `--delegate-caps issue_edit` |
| `/scheduled-issue-rounds` | sets up a schedule that looks for problems and files them | `schedule_edit,issue_edit,issue_decide`, and `--delegate-caps issue_edit,issue_decide` |
| `/independent-review` | has an agent that has not seen the reasoning attack a diff or a design | none |
| `/codebase-tour` | walks the user through the code agents have written | none |
| `/landing-to-main` | puts the session's branch onto the trunk; asks once how this repository does it | none |

- **If the work you were given already is one of these**, name the skill in
  `--prompt` ("Follow the running-parallel-workers skill: ...") and pass its caps
  when you open the session.
- For a session already open, `bin/harness-cli caps set <task-id> --caps ...`
  changes them live. Write the whole list: it replaces the old one.
- For an agent other than claude, tell the user to ask for the skill by name. One
  that does not load skills can print it: `harness-cli skill <name>`;
  `harness-cli skill ls` lists them all.

When you report on the work, read `bin/harness-cli ls` first. A session does not
end by itself when the work is done, and `waiting blocked:permission` means it
needs an answer from the user, in the TUI or the WebUI.

**6. Leave it running, and tell the user so**: that the server and runner are
still up, that the roots file is where repositories are added, and that
`scripts/local-harness.py down` stops both. Run `down` yourself only when the
user asks.

To have them come back after a reboot, ask first, since it installs OS services:
`docs/operations.md`, "Daemon lifecycle helpers", `server.py register` and
`runner-autostart.py register`.

## A trial

Steps 1 to 3, then one task that writes nothing, which a one-shot is enough for:

```bash
bin/harness-cli session new -d --oneshot --repo /abs/path/to/repo --prompt "Reply with the word ok."
```

Then give the user the way in from step 5, so they can look around in the TUI or
the WebUI. When they have seen enough, `scripts/local-harness.py down`, but only if
you started the daemons in step 2. The data directory survives, so a later `up` turns the trial into everyday use.
