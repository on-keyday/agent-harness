# Exec, SSH Gateway, and X11 Forwarding

## Running a command in a task's worktree

`exec` runs one command in a task's worktree as **its own process**. It is not
the session's shell: nothing is typed into the agent's terminal, nothing appears
in anyone's scrollback, and the two output streams stay apart.

```bash
bin/harness-cli exec <task-id> -- git status          # words after -- are the argv
bin/harness-cli exec --shell <task-id> -- 'ls | wc -l'   # one line for the RUNNER's shell
bin/harness-cli exec <task-id> -- make test           # exits with make's status
bin/harness-cli exec <task-id> -- sh -c 'echo out; echo err 1>&2' 2>/dev/null
bin/harness-cli exec -t <task-id> -- bash -l          # under a terminal, like ssh -t
bin/harness-cli exec --host <task-id> -- podman ps    # on the runner's HOST (needs exec_host)
bin/harness-cli exec ls [-task <task-id>] [--json]    # what is running right now
bin/harness-cli exec kill <exec-id>                   # stop one
bin/harness-cli exec tap <exec-id> [--chan stdin|stdout|stderr] [--text|--raw|--json]   # watch what crosses it
```

`exec ls` prints a second line per exec — `io=pipe|pty place=task|host stdin=…
stdout=… stderr=… last=… taps=N`, zeros included — so whether bytes are moving at all
needs no tap. A
tap reads the exec's payload at the server, from any client — including an exec
the ssh gateway started for a remote editor. It needs the `exec_tap` capability
(a task's `exec_run` does not imply it) over the exec's task, which the caller
need not see in `ls`, shows only what crosses after it opens,
and is visible as `taps=N` on `exec ls` to whoever may list that exec (below). It ends by itself when the
exec does, with a last line saying how.

What it gives you that `session exec` does not:

- **Separate stdout and stderr.** `session exec` types a line into the session's
  foreground shell, so its output comes back merged on the one PTY stream. Here
  the two are distinct all the way to your terminal, which is what makes
  `2>/dev/null` and `> out.txt` mean what they usually mean.
- **The command's own exit code.** `exec` exits with it, so `&&` and `if` work.
  A command that never started (missing binary, no worktree, killed) exits
  **125** with the reason on stderr — 125 rather than 127, which is a shell's
  convention where there is no shell.
- **No side effect on the session.** The agent's terminal is untouched, so this
  is safe to run against a session someone is watching.
- **Stopping it stops what it started.** `exec kill`, Ctrl-C, or a dropped ssh
  session ends the whole process tree, not just the first process.

Words after `--` are an argv and reach the child untouched — no shell re-reads
a quote. `--shell` is the other mode: the words become ONE line for the
**runner's** shell (`sh -c` on unix, `cmd /c` on Windows), which is what makes a
pipe or a redirect mean anything. The runner chooses, because a caller cannot
know what the far side has — `harness-cli ls` shows each runner's `os=`.

### Where it runs

A bare `exec` runs **where the task's agent runs**, and needs `exec_run`:

- a task whose agent profile is not isolated (every plain preset): on the
  runner's host, as the runner's user, as it always did;
- a task under a `sandbox-*` preset: **inside the agent's own container**, as
  the agent's user, with the agent's environment, network rules and mounts;
- a task whose profile declares isolation with no way in (`--runtime=firecracker`
  today): refused.

A bare `exec` reaches a task **only while it runs** (running or detached), as
`file` and `forward` do: on an ended task, whatever its profile, it is refused
`task … is not running`, and `exec --host` is what runs a command in the
worktree it left.

Each task's row says which of these it is, from what its runner reported when
the run started: `exec_run=sandbox`, `host`, `refused` (isolated with no way
in) or `unknown` (the runner sent no report: an older runner, or a task that
was already running when its runner or server was upgraded) — on `ls`, as
`exec_run_place` in `ls --json`, as `exec_run:` in the TUI's `d` popup, on the
WebUI's task row and in the task sheet's 情報. The one row a confined task
sees of its creator carries no such value, as it carries no agent name.

`exec --host` runs on the runner's host whatever the task runs in, and needs
`exec_host` instead — a separate bit, not implied by `exec_run` and not
implying it. So `exec_run` over a sandboxed task hands over at most what that
task's own agent reaches, and the host is its own grant.
`--grant-condition exec_host=actions:<id>` opens the host to named actions only
(see [Actions](operations.md#actions); an action whose command or inputs are
worktree files is not a bound, since the task's agent and any `exec_run`
holder write there). Every refusal above names `exec --host`.

On a task that is not isolated the two are the same place and still two bits:
`--host` there needs `exec_host`, and a condition on `exec_host` bounds nothing
that an unconditioned `exec_run` over the same task cannot do.

Which it is comes from the **runner's** current profile of the task's recorded
agent, read when the exec starts; a task resumed under another agent follows
its new profile. The value on the task's row is that reading as it was at the
start of the run, so it can differ from what an exec does if the runner's
profiles were changed since. `exec ls` shows `place=task|host` for each running exec.
`ssh <task>@host <command>` always runs the bare form, so over the gateway a
sandboxed task's command runs in its container (and `sshd-parent`, which has
no meaning through an entry, is refused there). The WebUI's 「⌨ コマンド実行」
and action dialogs have a checkbox for the host; the classic page's do not,
and its command input takes `--host`. The WebUI's exec rows carry a `place=`
badge and the TUI's execs table a `place` column. Design: `docs/superpowers/specs/2026-12-22-exec-place-design.md`.

For `exec --host` the target is the **worktree**, not the task's status: a task
that ended with uncommitted work keeps its tree — `git status` and `make test`
in it are exactly what you want then — while a task that ended clean had its
tree removed and is refused. On a `--no-worktree` runner every task runs in
the repo itself, and so does its exec.

It is **synchronous and dies with its caller**: Ctrl-C stops the child. The
detached form is a task — `session new -d --oneshot --agent bash --prompt '…'`. There is no
`--detach` on `exec`, and that is deliberate: one existed briefly and was
removed, because on Linux a normally-completing exec already leaves its
background children running, so the flag bought nothing there and only put them
out of `exec kill`'s reach. On Windows a command cannot detach itself either —
the group is a job object and `CREATE_BREAKAWAY_FROM_JOB` is denied — so if the
need ever comes back it has to keep the group killable rather than skip it.

`--sshd-parent` needs `--shell`: it runs the line under a process **named**
`sshd`, for a client that decides whether it is talking to an SSH server by
walking its own ancestry and comparing process names. Wired on Windows only —
elsewhere the runner refuses rather than running the command without the
property and reporting success. A long one is
listed by `exec ls` to a caller whose `exec_tap` scope, or the scope of the bit of the exec's place (`exec_run`, or `exec_host` for one started with `--host`), reaches its task (a row carries the argv, so seeing the task is not enough; the count `execs=N` needs no bit) and stoppable with that place's bit, and each
task's row shows how many are running: `execs=N` in `ls` and the WebUI, `Nx` in
the TUI Obs column, `execs: N running` in the TUI `d` popup, `exec_count` in
`ls --json`.

`-t` runs the command under a terminal, as `ssh -t` does: this terminal goes
raw and becomes the child's, its size follows yours, and `TERM` is yours. What
that gives up is the first point above — stdout and stderr are one stream, so
`exec ls` shows `io=pty` and `stderr=0` — and part of the last: a kill ends
the command and hangs up its terminal, but a background job that ignores
`SIGHUP` can outlive it. Ctrl+] ends the exec. `-t` needs a terminal on stdin
and is CLI-only: the TUI and WebUI run an exec with no stdin path.

Available from all three surfaces and over ssh: the TUI cmdline takes the same
`exec` / `exec ls` / `exec kill` words, the WebUI has them on its command line
and as 「⌨ コマンド実行」 on the task sheet, and `ssh <task-id>@host <command>`
maps to it (see [SSH gateway](#ssh-gateway)).

**The list has a view of its own on each UI**, because the count and the list
answer different questions: `execs=N` (the TUI Obs column, the WebUI task row,
`ls`) says how many are running, and these say WHICH, whose they are, and let
one be stopped. In the TUI it is `e` — a full-screen table with per-channel
byte columns, `t` taps the selected row, `x` then y/n kills it, Esc closes. In
the WebUI it is the 「実行中の exec」 panel on the Connections tab, beside the
port-forward list it is modelled on, each row with its traffic line and its own
tap and kill buttons. Both show every exec visible to you on the server,
not just ones that surface started — including, now, the long-lived bootstrap a
VS Code Remote-SSH session holds open.


## SSH gateway

`harness-cli ssh-gateway` (or `ssh-gateway start` in the TUI) serves the SSH
protocol from an ordinary harness client, so an `ssh` client can reach an
interactive session. Nothing changes on the server: it is the existing attach,
with an ssh channel where a local terminal would be.

```
ssh -p 2222 <32-hex-task-id>@127.0.0.1           # cowrite: type, evict nobody
ssh -p 2222 <32-hex-task-id>.control@127.0.0.1   # take the seat (owns the PTY size)
ssh -p 2222 <32-hex-task-id>.view@127.0.0.1      # watch only
ssh -p 2222 <32-hex-task-id>.sshd-parent@127.0.0.1   # execs run under a parent named sshd
ssh -p 2222 <32-hex-task-id>.forward-host@127.0.0.1  # -L / -W reach the runner's host
```

The user name names the task and picks the mode. The **bare form is cowrite**
so that arriving over ssh never detaches whatever you already had attached in
the TUI; `.control` asks for that takeover explicitly, and is the form that
owns the PTY size. A cowrite session's own resize only takes effect while no
control client holds the seat — otherwise it renders at the controller's size.

`Ctrl+]` detaches, the same gesture the CLI and TUI use, and leaves the session
running. ssh's own `~.` is a *disconnect*, not a detach: the session survives
that too, but the gateway is already gone by the time it happens and cannot
reset your terminal's modes on the way out — `reset` fixes a terminal left on
an alternate screen or emitting mouse reports.

**Authentication follows the bind address.** On loopback there is none: an
agent this harness starts runs as your UID and could read your ssh private key
anyway, so keys would buy nothing. Off loopback that reasoning inverts, so
`--listen` on any other address requires `--authorized-keys FILE` and refuses
to start without it. The host key is generated once beside `.harness/config`
and reused, so `known_hosts` stays valid.

The gateway reads keys from that file and **no options**: every key it accepts
gets everything above — attach, exec, `-L` / `-W` — as you. So a line with
options (`restrict`, `from=`, `command=`, `no-port-forwarding`,
`cert-authority`, …) is a refusal to start, naming each such line and its
options; loading the key without them would give the line's holder more than
the line says. An `~/.ssh/authorized_keys` that carries a restricted key (a
deploy key, a `kvm-runner relay` tunnel key) therefore cannot be passed as it
is: put the keys meant for the gateway in a file of their own.

**A gateway is only as alive as the harness connection under it**, the same rule
a forward follows. A server restart or a dropped link ends it: the listener
closes, the ssh connections it accepted are dropped, and `harness-cli
ssh-gateway` exits non-zero instead of holding the port with a dead client
behind it. The TUI reconnects on its own; its gateway does not come back with
the connection, so `ssh-gateway status` will say it is not running and
`ssh-gateway start` is what re-binds it.

**`ssh -L` and `ssh -W` tunnel through it.** The ssh client keeps its own
listener and opens a `direct-tcpip` channel per connection; the **runner** dials
the target, over the same data plane `forward -W` uses. Each forwarded
connection is therefore an ordinary `forward ls` row while it lasts, stoppable
from any client — which is the only place it can be seen, since the listener
itself lives in the ssh client and the harness never learns of it.

Those rows say `(ssh-gateway)` where a `-L` shows its bind address, because
there is no local socket to name. **Every forward whose client side lives inside
a client process says which kind it is** — `(stdio)` for `forward -W`, `(http)`
for a built HTTP request, `(pane)` for a raw-connect pane, `(preview)` for a
WebUI preview pin, `(ssh-gateway)` for one of these. They all read `(in-process)`
until 2026-08-29, which meant a row you did not create told you nothing about
whether killing it was safe — and killing this one ends a remote editor's whole
session. A client older than the split still shows the bare `(in-process)`.

```bash
ssh -p 2222 -N -L 3000:127.0.0.1:3000 <task-id>@127.0.0.1   # the task's :3000, locally
ssh -J <task-id>.forward-host@127.0.0.1:2222 user@runner-host   # jump through the runner's host
```

The runner dials **from where the task's agent runs** (`forward_local`): from
inside the container of a task under a `sandbox-*` preset, from the runner's
host otherwise. `.forward-host` in the user name dials from the runner's host
instead (`forward_local_host`), as `forward --host` does, for every `-L` / `-W`
of that ssh connection; a shell or an exec on the same connection ignores it.
On a task that is not sandboxed the two differ only in the capability needed.

This too was refused for one release, on the grounds that `forward` already did
it and a second path would drift. It is not a second path — it is the same
`OpenRawForward` behind a door an ssh client can find, which is what the refusal
actually cost: every tool that does its own forwarding instead of calling a
harness binary.

Still not served: **scp / sftp** (`file push` / `file pull` cover that ground,
and the subsystem refusal says so) and **`ssh -R`** (`forward -R`). `-R` is a
global request, and SSH gives a global request no field to put a reason in, so
that one fails without a sentence attached.

`ssh <task>@host <command>` runs the command in the task's **worktree**, through
the same path as `harness-cli exec` (see [Running a command in a task's worktree](#running-a-command-in-a-tasks-worktree)): its own process, stdout and stderr kept apart, the command's exit
code returned as ssh's, and the session it belongs to never touched.

```bash
ssh -p 2222 <task-id>@127.0.0.1 'make test'    # exits with make's status
ssh -p 2222 <task-id>@127.0.0.1 'git status' > out.txt 2> err.txt
ssh -t -p 2222 <task-id>@127.0.0.1 'exec bash -l'   # under a terminal
```

With `-t` (a `pty-req` before the `exec`) the command gets a terminal of its
own — the `exec -t` above, carrying the ssh client's `TERM` and size, and
following its window changes. An editor's remote terminal is that shape: over
pipes its login shell is non-interactive and prints no prompt. Ctrl+] is not
intercepted here; the byte goes to the command.

This was refused for one release, and the reason it stopped being refused is
worth stating: the only command surface then was `session exec`, which types
into the session's foreground shell — it needs a POSIX shell to be there, merges
stdout and stderr, and shows up in the scrollback of whoever is watching. `ssh
host cmd` promises none of that, so mapping to it would have been a lie. `exec`
is the construct with matching semantics, so the mapping is now honest.

The command line reaches a shell intact, so quoting and redirection work — and
it is the **runner's** shell, chosen from the runner's own platform (`sh -c` or
`cmd /c`). The gateway does not pick: it is handed an opaque string by the ssh
client and has no way to know what the far side has.

The `.control` / `.view` suffix does not gate it — those choose how a *shell*
session attaches, and this never attaches — and an exec does not hold the
control seat while it runs. Interrupting the ssh client stops the command,
including anything it forked.

The suffix does, however, **configure** an exec. It is a comma-separated list,
and alongside at most one attach mode it takes `sshd-parent` — the `exec` option
above, applied to every command this connection runs. It lives in the user name
because that is the only thing that reaches the gateway from a client building
its own ssh invocation: a `~/.ssh/config` `User` line is written once and covers
every exec the connection makes, which is the right granularity for a property
of what the connection is *for*. `forward-host` (above) is the third kind of
entry. Order does not matter and the forms compose, so
`.control,sshd-parent,forward-host` is a valid name.

## X11 forwarding

`harness-cli session new --x11 --repo <path>` injects `DISPLAY`/`XAUTHORITY`
into the session so GUI programs render on your local X server (SSH `-Y`
equivalent; trusted forwarding). Requires `xauth` on both the client and the
runner, a Linux runner (or a runner with X11 client libraries), and a running
local X server (Linux with `$DISPLAY`, or Windows/macOS with VcXsrv/XQuartz
exported as `$DISPLAY`). Override the display number with `--x11-display N`
(default 10). Not available with `--detach` or for the WebUI client. It does not
work on a task under a `sandbox-*` preset: the runner's listener is then inside
the container, but the sandbox wrapper passes neither `DISPLAY` nor the cookie
file in.

`$DISPLAY` must name a display the client can dial: `[unix]:N` is the unix
socket `/tmp/.X11-unix/XN`, `host:N` is TCP `host:6000+N`. On Windows that
path is not where an X server is reached, so write the host: any X server
listening on TCP works (VcXsrv, Xming, …; `localhost:0` for display 0). With
no `xauth` there the X server must accept unauthenticated connections
(XLaunch: "Disable access control").

From the CLI the tunnel lives as long as the attach: a detach (`Ctrl+]`)
closes it, and the GUI programs with it. The TUI keeps it instead, in its
forward registry: it survives a detach and ends when the task does, when
`x` kills it in the forwards pane (`f`, where it is listed), or when the TUI
exits. **`D`** on a task row gives that task X11:

- a live session this TUI holds the tunnel for: reattach;
- a finished task: resume it with X11, conversation kept;
- a live session without one: after a y/n, cancel it and resume it with X11
  once it has finished, conversation kept (a running agent cannot gain
  `DISPLAY`; a turn in flight is lost). While the runner is still stopping the
  old run the server refuses the resume ("retry in a few seconds"); `D` retries
  every second for up to 20 seconds, then shows that refusal.

Before a resume or a restart, `D` connects to the X server it would use, so
nothing is cancelled when no X server answers. With `$DISPLAY` unset on
Windows it looks on `localhost:6000`–`6009`, takes the first that answers and
says so (`x11: using DISPLAY=localhost:N`), so the shell needs no
`$env:DISPLAY`. `display` on the TUI command line shows `DISPLAY`, and
`display localhost:0` sets it for that TUI process only.

The TUI also picks the display number: the lowest from the requested one
(`--x11-display`, else 10) that none of its own tunnels uses, so two X11
sessions on one runner do not collide on `6010`.
