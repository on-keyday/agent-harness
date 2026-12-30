# Workspace config

Starting a client — and every reconnect after a drop — otherwise repeats the
same steps by hand: pass the connection flags, bring the long-lived task back if
it died, re-establish its port forwards one spec at a time, and reopen the grid.
The forwards are not optional work after a reconnect: a forward's lifetime is
the lifetime of the client connection holding its control stream, so a client
that goes away takes every forward with it.

A **workspace** is a named set of those values in `.harness/config`. Both
`harness-tui` and `harness-cli` read it; the TUI is what applies one.

```
# .harness/config   (gitignored — it holds a LAN server-cid and local paths)

[workspace default]
server-cid = ws:HOSTNAME:8539-*         # or a URL, wss://harness.example/ws (the path is then its own)
repo       = /abs/path/to/repo
grid       = --under 3f2a9c…            # the `grid` command's arguments, verbatim
ssh-gateway = 127.0.0.1:2222            # empty value = its default bind; no key = don't touch it

[workspace default task 3f2a9c…]
resume  = continue                      # no (default) | continue (r/u) | fresh (R/U)
runner  = assigned                      # assigned (r/R, default) | any (u/U)
resume-prompt = Check git status, then continue   # optional: one line, sent as the resumed session's first prompt
forward = -L 3000:127.0.0.1:3000
forward = -R 8080:127.0.0.1:8080
forward = -L 5432:127.0.0.1:5432 --host   # the runner's end on its HOST (forward --host)
forward = -L 8000:127.0.0.1:8000 --route direct   # not through the server (forward --route)
```

The file is resolved as `--config <path>` → `HARNESS_CONFIG` →
`./.harness/config` (current directory only; the search does not walk up). An
explicitly named file that is missing is an error for any verb that reads it
(and for `--workspace`); `workspace pull` creates it. A missing default is
silent.
**It is not read at all when `HARNESS_AUTH_TICKET` is set** — the sandbox
wrapper forwards environment by `HARNESS_*` prefix, so an in-task agent must
never pick up an operator's workspace.

An unknown key, header or enum value is a parse error rather than a skipped
line, so a typo'd `fowardd` cannot silently establish nothing. `forward` and
`grid` values are handed to the same parsers `harness-cli forward` and the
`grid` command use, so the config can never accept a spelling the command line
rejects. There is no key for the operator secret: it keeps its two existing
homes.

Both forward directions terminate in a client process, so a declaration held
server-side could never enact itself — which is why this is a client-side file.
The server can still KEEP a copy of one for another PC to pull (below); it never
applies one.

```bash
bin/harness-tui --workspace default          # applies on start and every reconnect
```

Inside the TUI, `workspace apply [name]` re-applies on demand, `workspace save
<name>` writes the current state back, and `workspace ls` / `show [name]`
inspect the file. **The TUI re-reads the file at every workspace operation**,
so a hand edit takes effect on the next `apply` without a restart, and a TUI
write never overwrites it with the copy read at start. A file left unparsable
refuses that one operation and leaves the installed workspace as it was; only
the start-up parse error is fatal.

**Keeping one forward is one keystroke.** In the forwards pane (`f`), `w` keeps
the selected forward in the installed workspace, or drops it; the `ws` column
says `kept` or `-` for every row, read from the file. In the start modal (`p` /
`b`), Tab toggles "keep in workspace <name>", written only once the forward has
registered, so a typo or a bind failure never reaches the file. Both write the
long form a save writes. Keeping marks the running forward as the workspace's
(so `workspace detach --stop` stops it); dropping it does not stop it — `x`
does that — and releases it. A forward held by
another process (a `harness-cli forward` in another terminal) is written
anyway, and the line says the next apply here will try to bind it too.
`workspace forward add|rm <name> <task-id> -L <spec> [-R <spec>]… [--host] [--route R]`
is the same edit on the command line, on both the CLI and the TUI; `--host` and
`--route` cover every spec of the line. It edits the file and
nothing else. A missing task block is created as `resume = continue`; a
workspace not in the file is refused — `workspace save` creates one. Comments
written inside a workspace's own lines are not kept by any write; lines outside
it are.

**`workspace detach` takes the workspace back off.** An applied workspace stays
installed and re-applies on every reconnect; detach stops that and leaves
everything running, because stopping to MANAGE something is not the same as
tearing it down — an operator typing it should not lose the tunnels they are
working through. `workspace detach --stop` is the other one: it also stops the
forwards this workspace started (never a hand-started one) and the gateway, if
the workspace declared one. Neither form touches a resumed session — a resume
has no inverse, and ending the session is a much larger action than undoing an
apply. Before this the only way out was `workspace rm`, which uninstalls as a
side effect of deleting what you wrote down.

An apply **reconciles** the ssh gateway the same way it reconciles forwards: no
key means leave it alone, a declared address with nothing running starts one,
and a gateway running somewhere else is stopped and restarted where the file
says. From the CLI:

`workspace rm <name>` deletes one workspace — its own lines only; other
workspaces and every comment stay as they were.

```bash
bin/harness-cli workspace save <name> [--task <32-hex>] [--repo PATH] [--resume-prompt TEXT]
bin/harness-cli workspace rm <name>
bin/harness-cli workspace ls
bin/harness-cli workspace show [<name>]
bin/harness-cli workspace forward add <name> <task-id> -L 3000   # declare one; starts nothing
bin/harness-cli workspace forward rm  <name> <task-id> -L 3000   # drop one; stops nothing
bin/harness-cli --workspace default ls       # server-cid / ws-path / repo only
```

The CLI has no picker — nothing to draw it on — so its `save` records every task
the registry reports a forward for, or just the one `--task` names. It only
ADDS: a declared forward that is not running is kept, because the registry
reports presence and never absence, and a forward down at the moment of the
save is still wanted. `workspace forward rm` is how one is dropped.

Saving is how the file gets written — no task id or forward spec is meant to be
typed by hand. In the TUI, `workspace save <name>` opens a **picker**: every
live session, every task the workspace already declares (still listed when it is
no longer running, so dropping one is a decision rather than a side effect),
every task that could be resumed — a finished one is exactly what `resume` is
for, so those are offered unticked, most recent first — and any task that only
has a forward. Space includes or excludes a task, `r` cycles
its `resume` (no / continue / fresh), `u` its `runner` (assigned / any), `f`
edits that task's `forward` lines (comma-separated, parsed by the same parser
`harness-cli forward` uses, so the picker cannot write a spec the command line
would reject), `p` edits that task's `resume-prompt` in the same one-line input
(checked as the file parser checks it; empty removes the key), `g` cycles the
`grid` line (keep / this session's selection / none), `s` the `ssh-gateway`
line the same way, `a`/`n` tick all or none, Enter writes and Esc cancels.

The grid is chosen HERE rather than read from whether the grid is open, because
it cannot be: the grid is a full-screen overlay that intercepts every key, so
the command line is unreachable while it is up and the grid is always closed by
the time a save runs. Likewise `f` exists because a workspace's forwards were
otherwise real-time only — the list came from the registry, so declaring a
forward for a task that is not running meant editing the file. Which tasks belong in a
workspace is a statement, not something a rule can infer from what happens to be
running — `workspace save <name> --all` takes every live session without asking,
for when pressing Enter is the only thing the picker would do.

A save **merges**: task blocks it did not list are left alone. The picker writes
what it shows — a `resume` / `runner` you cycled and a `resume-prompt` you edited
are written, and an unticked row drops its block — and it starts from what the
file already says, forwards and `resume-prompt` included: a declared forward that is not running is still on its row, and a
running one the block does not declare shows as `+N running, not kept` (`w` in
the forwards pane adds it). If the workspace changed on disk while the picker
was open, Enter refuses and writes nothing; reopen `workspace save`. The CLI
save and `--all` decide nothing per task: they never drop a block and never
overwrite an existing block's `resume` / `runner` / `resume-prompt`.

Both save paths read the server-side forward registry and write every forward
whose client endpoint is an OS socket, skipping the in-process ones with a
count: those bind nothing locally, so no `-L`/`-R` line describes them. Reading the registry means a save also captures a
forward established from a `harness-cli forward` in another terminal — and that
the next apply will then contend for that port with the process still holding
it, reported as an ordinary bind conflict.

Applying **reconciles** rather than restarts. A declared forward already running
is left alone and a missing one is started. One the workspace started (or
kept) that the file no longer declares is **released, not stopped**: it keeps
running, stops being the workspace's, and the apply says `no longer declared;
left running (x stops it)` — so removing a line means "do not bring it back"
whether the TUI, `workspace forward rm` from the CLI or an editor removed it.
Stopping is `x`, `forward kill`, or `workspace detach --stop`. Forwards the
operator started by hand are never stopped, and one with the same
forward as a declaration counts as running it rather than being bound twice.
Forwards are compared by what they parse to, not how they are spelled, so
`-L 3000` and `-L 127.0.0.1:3000:127.0.0.1:3000` are one forward. A trailing
`--host` is part of what they parse to: `-L 3000` and `-L 3000 --host` are two
forwards (they bind the same local port, so only one of them can run). That is what makes
`workspace apply` the recovery from a port conflict — freeing the port and
re-applying starts only the forward that failed, leaving the ones that were
working connected. A failed forward is not retried automatically and does not
fall back to another local port; it reports one line and the apply continues to
the next item.

The resume brings a task back **detached** — nothing takes over the terminal;
the grid is what restores the screen. It fires on start, on reconnect and on
`workspace apply` alike, but only for a task the snapshot shows in a terminal
state. A network blip leaves the task alive, so it cannot spawn anything there;
a server restart marks an interrupted task Failed, which is exactly the case it
exists for. One consequence worth expecting: a session ended on purpose exits 0,
which is Succeeded, so the next apply resumes it — `resume = no`, or dropping
the task block, is the answer.

A resumed agent comes back with its conversation and then waits at its prompt
for a person to type "continue". `resume-prompt` removes that step: when an apply
resumes the task, the text is passed as the session's initial prompt, the same
as `session new --resume <id> --prompt TEXT`. It is one line, verbatim, at most
16 KiB, with no control characters (a bad value is a parse error); no key means
the resume carries no prompt. The text only ever travels through the profile's
`{prompt}` argv token, never into a shell. A profile whose resume template has
no `{prompt}` (`bash`, `cmd`) refuses the open: that task shows `Failed` once
(`err="prompt_unsupported: …"`), and the apply that follows resumes it without the
text, so it comes back — one extra resume and one visible failure per time it is
brought back. The TUI picker's `p` sets, changes or (empty) removes it per task,
and does not warn on a `bash` / `cmd` task: whether a profile has a `{prompt}`
slot is its argv template, which only the runner holds, so the one fact to warn
on is the refusal above, and it is already reported. `harness-cli workspace save
--resume-prompt` sets it on a block written for the first time and otherwise
keeps the existing one; the TUI command line has no such flag — it names no task
for the value to land on, so the picker is where it is written, as with
`--resume` / `--runner`.

## Another PC: keep a copy on the server

The file stays the only thing a client applies, but one workspace's text can be
kept on the server and pulled on another PC instead of copying the file by hand
(spec `2026-12-14-workspace-server-copy-design.md`):

```bash
bin/harness-cli workspace push dev                 # store it; records server-rev = N in the file
bin/harness-cli --config ~/.harness/config workspace pull dev   # on the other PC; creates the file if needed
bin/harness-cli workspace ls --server              # name, rev, task count, last update, by whom
bin/harness-cli workspace show --server dev        # the stored text, writes nothing
bin/harness-cli workspace rm --server dev          # the server copy only
bin/harness-cli workspace rename dev laptop        # the local block (drops server-rev)
bin/harness-cli workspace rename --server dev laptop
```

Every push and server rename takes the next value of one server-wide revision
counter, and the file records the one it last pulled or pushed as `server-rev`
under `[workspace NAME]`. A push whose `server-rev` is not the server copy's rev
is refused — another PC changed it, or you never pulled it — and the refusal
names the server copy's rev, task count and last update; `--force` overwrites.
A pull onto a local workspace of the same name with different content is
refused naming the local side; `--force` replaces it, and `--as OTHER` takes the
copy under another name, untracked (pushing OTHER stores OTHER). The rev is
never reused, so a copy removed and pushed again cannot match a stale PC's
number by accident. `server-rev` is never sent; the server refuses a text that
carries one.

Reading needs `workspace_view`, writing `workspace_edit` — grantable bits, both
held by the operator through `all`. On a server with [users](users.md), the
copies are per owner: a user, and the tasks they started, see and change that
user's only, and the operator sees the operator's own only. A task's `harness-cli` reads no
`.harness/config`, so in a task only `ls --server`, `show --server`, `rm
--server` and `rename --server` do anything.

In the TUI the same verbs run on the command line, with NAME defaulting to the
installed workspace, and `workspace ls --server` opens a screen listing the
file's workspaces beside the server's copies: `p`/`P` push (`--force`), `l`/`L`
pull, `n`/`N` rename locally / on the server, `x x` removes the server copy, `r`
refreshes. Pulling the installed workspace does not re-apply it; `workspace
apply` does.

The WebUI has no workspace file and no apply: a browser has no `.harness/config`
to read, and it cannot listen, so `-L` has no equivalent there (its analogue is
the preview pin, which binds nothing locally). What the new WebUI has is the
**Workspaces** screen (管理 group), over the server copies only: a list (`workspace ls --server`),
and for one copy an editor with the workspace's keys, each task's `resume` and
`runner` as selections, `resume-prompt` and `forward` as inputs checked as you
type by the rules above, and tasks added from the task list. Save is `workspace
push` with the rev the copy was opened at; a refusal because another writer moved
it is shown, and Overwrite (`--force`) is a separate button with its own
confirmation. New creates a copy, Rename and Delete are `workspace rename|rm
--server` (Delete confirms; the local files are never touched). The way to use it
is: edit there, then on a PC with the TUI `workspace pull` and `workspace apply`
(spec W10, as amended).
