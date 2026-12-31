# TUI

`cmd/harness-tui` is an interactive Bubble Tea frontend that bundles
`ls / cancel / prune / watch / session` (one-shots included)
into one screen.

```bash
bin/harness-tui --server-cid 'ws:HOSTNAME:8539-*' --repo /abs/path/to/repo
```

Layout — one table at a time, full width. `←` / `→` switch between the
runners, tasks, schedules and credentials tables while one has focus; `Tab` /
`Shift-Tab` cycle the shown table → notify → cmdresult → cmdline (the four
tables are one stop). While focus is on notify, cmdresult or cmdline the last-focused table
stays up, and the tasks table is the one at startup. The line above the table
is a tab bar: all four tables in the order `←` / `→` step through, the shown
one bracketed (`Runners [Tasks] Schedules Credentials`). Off the tables the
shown one carries, in place of its brackets, the keys that go back onto it
(`Tasks:Tab*2`, `S-Tab` for Shift-Tab). It
always carries the fleet summary
(`runners N: X idle Y busy …`; idle and busy keep a zero, other statuses
appear when present), or `runners: not shown: needs runner_view` when the
TUI's connection lacks that bit and the runners table is empty for that
reason, or `runners N (limited): …` when its `runner_view` names the runners it
shows ([Seeing runners](capabilities.md#seeing-runners)). The tasks table's `Run` column (a background task's
deadline or end reason) appears only while some listed task has a Run cell. So
does `Tok`, every token a task used (`1.22M`; `+` when some of its use is not
in it, `n/a` for an agent that records none, `shared` in a directory shared with
other work), on a panel of 80 cells or more; the `d` popup has it at any width,
split into input, output and cache, with the cost the agent reported.

`o` cycles the tasks table's order: `created` (newest first, the order it
opens in) → `activity` (latest output or end) → `live` (live tasks, then
finished) → `state` (needs you / ready / working / no report / queued /
finished) → `repo`. The last three put a `── label (n) ──` row before each
group, which the cursor skips; the result pane names the mode on each
switch, and in a mode that reorders on every poll the cursor stays on its
task. The creator tree (`T`) is its own order, so `o` does nothing there.
These are the same rules as `ls --order` and the WebUI's order select.

`^` narrows the tasks table to the tasks at a root of the creator tree that
have a child, as `ls --parents` does, and back. In the flat order each shows
how many tasks are below it (`+3`, before About); in the tree their whole trees
stay. The table's first row says so while it is on. Opening a hidden task from
another view turns it off.

The tasks table holds every task that has not ended and the 100 newest
finished ones, as `ls` does. When older finished tasks are left out, its last
row says how many; `H` lists every finished task (and back). The WebUI says
the same under its task list, with a button for it, and its 「id で開く」
widens the list by itself when the id is not among the listed tasks.

```
 Runners [Tasks] Schedules Credentials | runners 3: 1 idle 2 busy
┌───────────────────────────────────────────────────────┐
│ Status   ID     From  Agent  Act   Repo         About │
│ Queued   9d50   cli   claude ...   /home/foo    ...   │
│ Running  abcd   cli   claude ...   /home/foo    ...   │
│ Detached 3f2a   cli   claude ...   /home/bar    ...   │
└───────────────────────────────────────────────────────┘
┌── Last command output ───────────────────────────────┐
│ started detached: 9d508...                            │
│ [log] 11:06AM INFO ws session started ...             │
└───────────────────────────────────────────────────────┘
> [cmdline]
tab focus · s one-shot · S session · d detail · c cancel · T tree · ? help · q quit
```

The **Schedules** table lists the server-kept cron schedules (`schedule ls`'s
rows, refreshed with the snapshot): `ID` (first 8 hex; `d` shows all 32),
`Cron`, `Next` (in the schedule's zone), `Last` (outcome and age), `Task`,
and, on a wide terminal, `About` (the prompt head), `Agent` and `Repo`. With
the cursor on a schedule, `d` opens its detail — history and wait
statistics — in the popup, `n` fires it now (`schedule run`; a firing the
server skips, such as `skipped_busy` while its task runs, is an error line
naming that outcome), and `x` deletes
it after a `y` (any other key keeps it; its task stays). `N` there opens a
"new schedule" form (the Tasks table's `N` is a background session): cron,
zone, repo, the task to bind (empty for a new one, or an id or its prefix),
the prompt and the background fields, one-shot, stream and conversation; `Ctrl+J`
sends it as `schedule new` would be typed, and a refusal keeps the form open
with the reason. Edit is the command line's `schedule edit`. The task detail
popup names the schedule a task is bound to.

**Issues** (`Y`, or the command line's `issue …`) open a modal list of the
server-kept issues ([Issues](issues.md)): a fifth table does not fit the
80-cell tab bar. `issue ls`'s rows, with the cursor on one: `Enter` opens the
decision form (choose a proposal with `←` / `→`, add free text and a deadline,
`Enter` on `[ submit ]` sends; **this starts a task** with the session-default
authority the `a` picker holds — unless its `action` row, toggled with `←` / `→`,
says `drop`: then no task is started and the free text, required, is the reason
the issue closes as dropped; its `task` row takes an ended task's id or prefix
to resume that task instead of starting one, and `conv` adds
`--resume-conversation`; the `agent` row names an agent profile for this
decision instead of the issue's (`--agent`, empty keeps it) and the `args` row
its agent args as one shell-quoted line (`--agent-arg`); the rows `kind` …
`inject` take `session new`'s run options — `kind` (interactive, oneshot,
stream), `turn end`, `quiet`, `blocked`, `queue` (the queue timeout), and `on` /
`off` for `pty`, `record`, `worktree`, `inject`; empty is the default — read
through `issue decide`'s own grammar; the form scrolls, with `↑ n more` / `↓ n
more`, when it is taller than the terminal), `d` detail (body marked as written by the
filer, proposals, decision, tasks, history), `N` file one, `E` edit, `p` add a
proposal, `c` drop it with no reason (`issue close`), `r` reopen, `x` delete after a `y`, `Esc` / `q` close.
`s` steps the state filter (all → open → running → closed), `R` the repo filter
(all, then each repo the list holds, `-` for an issue with no repo), and `g`
steps the grouping: a `== repo (n) ==` heading per repo, a `== ux: (n) ==`
heading per key prefix, none; the cursor skips the headings; the line above the list names both filters and how many issues they
show. These are `issue ls --state / --repo / --group`. `A` switches the
list to the archive (`issue ls --archived`; opening the modal always starts on
the live list): there `u` unarchives the selected issue, `x` deletes it, and the
keys that change an issue (`E`, `p`, `Enter`, `c`, `r`) say it is read-only;
back on the live list `a` archives the selected closed issue (`issue archive`).
A refusal keeps the form open with the reason. The task detail popup and the
tasks table's `ls` row name the issue a task was started for. `S` in the
modal draws `issue stats` under the list: filed, closed and open per bucket as
three sparklines, each with its window total and its largest bucket (the
height of a full block); `S` again steps the bucket 3h → 1h → 1d → off, and the
summary re-counts whenever the list re-reads. Under them, where the window leaves
the list ten rows, five lines give the pace, the wait for a decision, the share
closed by age, the ages of the open issues and the landing wait
([Issues](issues.md#waits-ages-and-pace)); a smaller window says how many lines
are left out. `issue stats` on the command line
prints the table with any `--bucket` / `--since` / `--repo` / `--key-prefix`.

**Caps requests** (`J`, or the command line's `caps requests` / `caps approve`
/ `caps reject`) open a modal list of the pending bits tasks asked for or were
refused ([Caps requests](capabilities.md#caps-requests)), under every state's
count: `a` approves the selected bit (a `caps set` adding it, nothing else),
`A` every pending bit of that task, `s` / `S` approve the same bits with a range
(`caps approve --scope-for`: the authority picker opens on one override of
those bits at base `none` — pick its tasks, base, exclude-self and, for
forward / exec_run / exec_host / runner_admin / runner_maint bits, its condition (for `runner_maint` a checklist of operations per connected runner); `x` drops it for a plain approval;
enter approves, `Esc` returns to the list), `x` rejects the bit (`X` every
pending bit of that task), `f` forgets it in any state (`caps requests
--forget`: the next refusal asks again; `F` every entry of that task), `v` adds the
approved and rejected entries (`--all`), `d` shows the row with the task's
reason under a label saying whose words they are and, for a decided one, when
it expires, `Esc` / `q` close. The header carries `caps-req N (J)`, the pending
count, `0` included, on every screen: a modal, the overview (`V`, which also
lists the waiting tasks under `caps requests:`; enter there opens `J`), the
grid and the chat view are drawn one row shorter, below it.

The **Credentials** table (the fourth, reached with `←` / `→`; `credential ls`'s
rows, taken from the same snapshot as the tasks table) lists `ID`, `Status`,
`Name`, `Expires`, `Last used` (`unknown` until the credential is next used after
a server restart) and `Caps`, plus `Scope` from a 120-cell terminal. With the
cursor on a row, `d` opens its detail, `x` revokes it after a `y` (any other key
keeps it), `r` puts `credential rekey <id> --ttl ` on the command line and `N`
puts `credential new --ttl ` there — issue and re-key are typed, there is no
form. A generated secret appears once in the cmdresult pane (or goes to
`--out FILE`). `keygen` and `bind` are CLI-only. The tasks table shows a
credential as `Active` with an About text `credential <name|id8> expires <time>`.

**Users** (`&`, or the command line's `user …`) open a modal list of the people
who have a login on this server ([Users](users.md)): add, re-key, disable,
enable and remove them, and `Enter` narrows the tasks table to the selected one's
tasks. `i` prints an invitation, `L` lists how the selected user logs in (`x`
removes a link or ends a login), and `P` opens the identity providers, the public
URL and the login lifetime. `harness-tui --login https://HOST` logs in through
one before the screen starts.
`%` on the tasks table steps through the owners without the modal. A user's task
has their name before its About text. `U` on the runners table, or `s` in Runner
keys (`K`), picks whose tasks a runner takes. Logged in as a user, the header
says `user <name>`.

The **notify** pane lists one line per notification (the last 200). With focus
on it (`Tab`), `↑` / `↓` select an entry and `Enter` opens it whole in a popup —
time, level, origin, title and the text with its line breaks kept — which `Esc`
closes. A reconnect lists nothing twice: each notification carries the server's
epoch and a sequence number, and one already listed is dropped (a server
restart starts a new epoch, so its notifications are listed). The sequence
number ends each line as `#N` (the popup shows `id: <epoch>#N`), as it does in
`notify-watch` and the WebUI feed, and the hook's JSON carries both — so two
equal lines with different numbers were sent twice, not shown twice.

Keys for orientation — `Tab` cycles focus, `s` the one-shot popup (a
detached `session new --oneshot`), `S` opens
a detachable session, `r`/`R` reattach/resume the selected task (a resume
sends the task's own agent args again), `y` puts that resume on the command
line, its args spelled out as `--agent-arg`s, to edit before Enter, `d`
detail (`Enter` on the task table does nothing: it followed the task log,
which is retired), `c` cancel, `a` re-grant caps/scope, `i`
who holds which capability (`caps audit`), `@` the selected task in the middle
with the tasks that act on it above and the tasks it acts on below (`caps reach
--around`; `Enter` puts another one in the middle, `Backspace` goes back, `t`
shows it in the creator tree), `w`/`W` arm a watcher on the
selected task, picking what to wake on — output quiet, the hooks' lifecycle,
the program's status, any of them, or the next progress line (`W` fires as an
operator notification), `X` empties its
progress line, `D` gives it X11 (see X11 forwarding), `I` the armed watchers
(await-idle and await-progress, each with its condition), `V` the overview, `#` the machines, `G` git, `F` files,
`q` quit. **The authoritative list is the TUI itself**:
the footer shows as many of the focused pane's keys as fit, and `?` opens the
help window — both render from the same table the dispatcher uses
(`tui/keys.go`, test-enforced), so unlike a README table they cannot go
stale.

The help window holds three lists, switched with `Tab`: the keys that work in
the focused pane (what `?` opens on), every key, and every command of the
command line (what `help` opens on; `help session new` opens it filtered by
those words). Each entry is one line; the selected one's text is shown in full
below the list, or as much as seven rows hold. Typing filters the list — a key
or command equal to what is typed comes first — and each list's name carries its
number of matches. `Enter` opens the selected entry whole: for a command, its
synopsis and every flag, as `<command> -h` prints them into the results pane.
`Esc` clears the filter, then closes; `?` closes.

The cmdline accepts `session {new,attach,ls,kill}
/ session await-idle [ls,kill] / await-progress [ls,kill] / session stream attach / file {ls,push,pull,delete} / git / exec
/ record {ls,get,rm,keep,on,off} / schedule {new,ls,show,edit,run,rm} / issue {new,ls,show,stats,edit,propose,decide,close,reopen,archive,unarchive,rm} / credential {new,rekey,ls,revoke} / user {add,ls,invite,logins,unlink,rekey,disable,enable,rm} / oidc {ls,set} / oidc provider {set,rm} / logout / transcript {ls,get,time,usage}
/ forward {ls,kill,tap} / conns
/ grid / overview / topology / caps / scope
/ caps set / caps set-parent / caps audit / caps reach / caps what-if / caps requests / caps approve / caps reject / workspace {save,apply,detach,ls,show,rm} / workspace forward {add,rm}
/ server {dial-runner,log,maint} / runner {enroll,keys,serves,unenroll,kick,update,maint,max-tasks,file-and-forward-routes,log} / runner roots {add,set,rm} / runner dial {add,ls,rm} / ssh-gateway / cancel / prune / repo / display / clear / help / quit`.
`u` on the runners table lists the selected machine's maintenance operations
(`runner maint`; on the server row, `server maint`; see
[Operations](operations.md#maintenance-operations-runner-maint--server-maint)),
each saying what it does to tasks: `Enter` on one that does not restart runs
it; on one that restarts it asks one y/n listing the tasks that end (the
server's: that pause and are re-adopted). A single operation goes straight to
it. `d` on either row shows `maint:` and each operation's last record.
`E` on the runners table opens the selected runner's roots (`runner roots`,
`runner max-tasks`; see [Operations](operations.md#runner-roots)): `a` adds one,
`Enter` changes the selected one's worktree / inject, `x` removes it after a
`y`, `m` sets the concurrent tasks, `f` which routes its file transfers and
port forwards may take (`runner file-and-forward-routes`; see
[Operations](operations.md#which-routes-a-runner-takes)). A runner whose roots file does not take
edits shows the list and what to write in the file.
`exec <task-id> [--] <cmd>...` runs a command in that task's worktree and prints
its output into the cmdresult pane, stdout marked `1|` and stderr `2|`;
`exec --host <task-id> …` runs it on the runner's host instead of where the
task's agent runs (`exec_host`; see
[Where it runs](exec-ssh-x11.md#where-it-runs)). The task detail popup (`d`)
has an `exec_run:` row saying where a bare `exec` runs for that task
(`sandbox`, `host`, `refused` or `unknown`); a bare `exec` on an ended task is
refused, and `--host` is the form that still runs there.
`exec ls` / `exec kill <exec-id>` / `exec tap <exec-id>` list, stop and watch
the running ones; `t` on the execs modal (`e`) taps the selected row, and its
`place` column reads `task` or `host`. The action form (`!` on the tasks
table) has a `where` row, switched with `←` / `→`, for the same choice.
A forward has the same choice: `Ctrl+G` in the port-forward (`p` / `b`) and
raw-connect forms switches the runner's end between where the task's agent runs
and the runner's host (`forward_local_host` / `forward_remote_host`), and the
forwards modal (`f`) has a `place` column reading `task` or `host`. `Ctrl+R` in
the same forms, and in the IP link one (`L`), chooses the route (`splice`, `forwarded`, `direct`), and the line
under the modal's table names the selected forward's; a forward the server does
not see the bytes of shows its traffic as unknown.
`record get` and `transcript get` there need `-o FILE`, except
`record get --format text [--tail N]`, which holds no escape sequence and
prints in the cmdresult pane.
`ssh-gateway [start [bind:port] | stop]` hosts the SSH front door from the TUI
itself (see [SSH gateway](exec-ssh-x11.md#ssh-gateway)); with no argument it reports the address it is
listening on, or that it is not running. It dies with the TUI, and with the
server connection — a reconnect does not bring it back, `ssh-gateway start`
does.
`conns` opens the connections modal — the same overlay `C` opens — and
`conns --trsf [--runner CID] [--watch DUR]` opens it on the transport reading
instead (see [Reading a connection's transport state](operations.md#reading-a-connections-transport-state)); `t` toggles between
the two inside it. `--json` is CLI-only there: this surface answers with a
live view and has nothing to pipe a dump into.
`overview` opens the overview overlay — the same as `V` — with the CLI's
sections. ↑↓ select a row and Enter opens it where the TUI shows it (a task is
selected in the tasks table, a topic opens the board modal on it, a host the
runners table, a forward the forwards modal); Esc closes. While open it re-reads
conns, forwards and the board every 5 s.
`topology` opens the machines overlay — the same as `#`: `harness-cli
topology`'s tree of server, machines, runners and live tasks (what each line
says: [Architecture](architecture.md)). A runner's tasks past the fifth fold into
one line, which Enter unfolds; Enter on a task selects it in the tasks table, on
a machine or a runner in the runners table, on a client in the connections view.
It follows the task and connection events and the snapshot while open.
`session new --stream -d` opens an event-stream session (detached only in
the TUI — there is no terminal to splice); `session stream attach <id>`
opens the chat on it, the same view `r` opens. `caps NAMES`
/ `scope SPEC` set the session-default authority for subsequent spawns
(no argument opens the selection picker); per-spawn `--caps` / `--scope`
override it, and on a resume re-grant only what was literally typed.
`session new` supports
`--host NAME | --runner HEX | --ip ADDR` for runner-pinning (mutually
exclusive), plus `--detach` to spawn-and-exit without splicing the
local terminal. `grid` opens the live session viewer over a chosen set:
bare for every live session (the `g` key), `grid <id>...` for exactly
those, `grid --under <id>` for one task's working set — its subtree plus
whatever its own scope names individually (`z`) — and `--descendants` to
leave that task itself out, for when it is already on screen in another
terminal (`Z`). In the grid, `⏎` attaches the focused session, `a` attaches it
drawn through a terminal model in the TUI (`--render`, for a terminal that
mis-draws it; see [CLI workflows](cli-workflows.md) step 5) and `v` views it;
`session attach --render` / `session new --render` do the same on the command
line. Use `harness-cli prune-local` for local-only worktree
cleanup; the TUI's `prune` command is server-only. slog output
(transport / pubsub / etc.) is folded into the cmdresult pane with a
`[log]` prefix so it never scribbles over the alt screen.
