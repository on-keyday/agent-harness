# Server and Runner Operations

## Daemon lifecycle helpers

Run the server and runner as **detached background daemons** instead of
the foreground invocations shown in [CLI Workflows](cli-workflows.md). Any args after
`up` are forwarded verbatim to the underlying binary.

```bash
# Start (build first: `make build`). Same flags as the Quick start binaries.
scripts/server.sh up --listen :8539 --data-dir ./harness-data
scripts/runner.sh up --server-cid 'ws:HOSTNAME:8539-*' --roots /abs/repo --max-tasks 4

# Stop
scripts/server.sh down
scripts/runner.sh down

# Restart in place — reuses the running daemon's flags / CWD (read via scripts/procutil.py).
# <slot> is the pid-file name: the binary name, or <binary>-<tag> when tagged.
scripts/restart.sh agent-runner

# Update the server: `git pull --ff-only`, then only what the pulled paths need,
# by the rule scripts/land.py prints its hints with. A package the server builds
# changed: `make build` and a restart (its flags kept, its tasks held for the
# runners to re-adopt). Only webui/ or the WebUI's wasm: `make build`, then a
# browser reload; the server is untouched. Only a runner's package: reported,
# not acted on (a runner restart ends its agents). Nothing pulled: nothing.
# --restart restarts anyway; --no-build after a landing that built bin/;
# --no-pull skips the pull and builds and restarts unconditionally.
# --force pulls, then builds and restarts whatever the pull brought: use it
# after a hand-run `git pull`, which leaves the pull's diff empty while the
# running server is still the old build.
python3 scripts/server.py update [--as TAG] [--no-pull] [--no-build] [--restart] [--force]

# Run several instances of one daemon side by side with --as <tag>
# (each gets its own bin/.run/<binary>-<tag>.{pid,log} slot):
scripts/runner.sh up --as 2 --server-cid 'ws:HOSTNAME:8539-*' --roots /abs/repo --max-tasks 2
scripts/runner.sh down    --as 2
scripts/restart.sh agent-runner-2
```

**Which build a runner runs.** A runner reports the commit its process was
built from when it registers, and only a restart changes it — which ends the
runner's agents, so check before restarting one: `ls` prints `rev=<12 hex>`
(`+dirty` when the built tree had modified tracked files; `unstamped` for a
binary built without VCS stamping; `unreported` for a runner older than the
report, which therefore runs an older build than any that has it). `ls --json`:
`build_reported`, `build_revision`, `build_dirty`. TUI: `build:` in the runner
detail and a `Rev` column once the runner pane is 175 cells wide; WebUI:
`rev=` on the runner row, `build` on the Runners card. On the host:
`bin/agent-runner --version`. `scripts/land.py` says to restart the runner
slots whenever a package `agent-runner` builds changed, including a
regenerated `runner/protocol` whose new types the runner never calls: it cannot
tell those apart (`restart_hints` says why). `rev=` says which slots run a build
older than the landed commit; whether that commit changes what they do is still
the lander's reading of the diff. A runner of this build against an older server is refused
`no_identity` and retries until the server is updated: update the server first.

**Which build the server runs** is on its own row, in the same form, to
whoever sees the runners (`runner_view`): `ls` prints `rev=<12 hex>` on the
`server` line (`unreported` from a server older than the field; `--json`:
`server_build`, null when absent), the TUI's `Rev` column on the server row and
`build:` in its detail, the WebUI's server card `build`. `whoami` prints it
too, to any caller.

**Which machines still need updating.** A revision carries no order, so the
build also carries its place in the history: `make build` stamps the commit
count (`git rev-list --count HEAD`) and whether the commit is on the trunk's
first-parent chain (`STAMP_TRUNK_REFS`, default `main origin/main`), and a
runner's hello and the server's row carry both with the commit time. Each
runner's build is then one of, against the server's:

| reads | meaning |
| --- | --- |
| `same` | the server's build |
| `N older` / `N newer` | both builds are on the trunk; the runner is N commits behind / ahead of the server |
| `diverged` | both carry an order, and one was built off the trunk (a task branch), or the counts are equal and the commits are not |
| `differs` | not the server's build, and which is older is not known: one side carries no order, or it is the same commit with a dirty tree |
| `unknown` | one side reported no build, or was built without VCS stamping |

A build carries no order when it was made by a bare `go build`, in a shallow
clone, or in a checkout with none of the trunk refs, and when the runner or
server is older than the field: it reads `differs` or `unknown`, never a
direction. `dirty` stays its own mark (`+dirty` on `rev=`).

The order rides at the end of the runner's hello (version 4), of the listing
and of the `whoami` answer. A runner from before it registers as it did and
reads `differs`. Across the update itself the usual skew holds: a runner of
this build is refused by an older server until the server is updated (above),
and a `harness-cli` or `harness-tui` from before the change cannot read this
server's listing (`ls` fails with `decode ListResultBody`) until it is rebuilt.

Where it shows: `ls` prints `vs-server=` on every runner row (`same`,
`3-older`, `2-newer`, `diverged`, `differs`, `unknown`) and `commit=#<count>`
at the end of the `server` line (`#<count>(off-trunk)`, `unknown`);
`ls --json` has `build_order` (`commit_count`, `on_trunk`, `commit_time` in
unix seconds; null when none), `build_vs_server` and
`build_vs_server_commits` per runner and `server_build.order`; `whoami`
prints `commit=` after `server=` (`--json`: `server_order`); `<binary>
version` prints `commit #<count> (on the trunk)`. The TUI's `Rev` cell leads
with `↓3 ` (three older), `↑2 ` (two newer) or `≠` (diverged, or differing with
no known order), and the runner detail has `build order:` and `vs server:`
lines, the server detail `build order:`. The WebUI's Runners screen opens
with one line per build in use, the server's first (green), each other one
with how it stands (`3 older` amber, `2 newer` blue), and each card carries
its build as a badge (`<8 hex> · 3 older`, `<8 hex> ≠ server` when the order
is not known) with `build order` and `vs server` in its details.

Implementation notes: the `.sh` entry points are thin shims over the
canonical cross-platform Python (`scripts/{runner,server,restart}.py`),
which needs only the standard library: no venv, nothing to install. pid /
log state lives in `bin/.run/<slot>.{pid,log}` and is shared between the
bash and python entry points, so a daemon started via one can be stopped
via the other.

For boot/login persistence, `scripts/runner-autostart.py register
--tag <tag> [runner.py flags...]` registers an OS-level autostart
entry — a systemd user service on Linux
(`~/.config/systemd/user/harness-agent-runner[-<tag>].service`,
`Type=oneshot` + `RemainAfterExit=yes`), or a Task Scheduler task
on Windows (AtLogOn trigger, `RestartCount=3 RestartInterval=PT5M`).
The action calls `runner.py up`, so the runner's actual lifecycle
is still owned by `daemon.py` and the pid/log invariants are
unchanged. Symmetric `unregister` removes the entry and stops the
daemon; `--no-start` / `--no-stop` opt out of the immediate
spawn / shutdown.

The registered command line is fixed at `register` time — it bakes in the
`--server-cid` you pass (or `$HARNESS_SERVER_CID` if you pass none). On a
laptop, register it with the whole candidate list, so the runner that comes up
at login finds the server wherever the machine happens to be:

```bash
scripts/runner-autostart.py register --tag laptop \
  --server-cid 'ws:LANHOST:8539-*,ws:TAILNETHOST:8539-*' --roots /abs/repo
```

The list is passed through verbatim, and nothing has to be up at the moment
the runner starts: an address that does not resolve yet is simply the
candidate that fails this attempt, and the reconnect backoff tries the list
again.

The server's equivalent (Linux) is part of `server.py`:

```bash
python3 scripts/server.py register [--as TAG] [--no-start] [harness-server flags...]
python3 scripts/server.py status [--as TAG]
python3 scripts/server.py unregister [--as TAG] [--no-stop]
```

With no flags, `register` takes those of the slot's last successful start
(`bin/.run/<slot>.argv.json`), so a server already running from `server.py up`
is registered as it runs. The unit is
`~/.config/systemd/user/harness-<slot>.service` (`harness-harness-server` for
the untagged slot), mode 0600 because the flags may carry `--operator-psk`;
`ExecStart` is `server.py up`, `ExecStop` is `server.py down`, so stopping the
unit — a shutdown included — holds the tasks for the next server as a
deliberate restart does. Once it exists, `restart.py` and so `server.py update`
restart the server through `systemctl --user restart`. A server already running
from `up` stays outside the unit until its next restart; `register` says so and
gives the command. A power cut is still a crash: the server comes back, its
running tasks do not.

`register` needs linger (`sudo loginctl enable-linger $USER`, once; `loginctl
show-user $USER -p Linger` says `yes`). Without it the user manager starts at
the first login and stops at the last logout, taking the unit with it: the
server would not start at boot, and one registered over ssh would be stopped
when that session ends — which a server started by `up` survives. So
`register` refuses while linger is off (or `loginctl` cannot say), and
`--no-start` registers the unit without starting it, for enabling linger
afterwards.

## A runner on a host that cannot reach the server

Two cases look alike. If the **server can reach the runner** (a cloud host on a
public port), the runner listens and a dial record keeps the server dialing it
(next section). If **neither can reach the other but you can reach both** — a
lab machine behind a jump host, with the server on a home LAN — borrow your own
connection: `scripts/ssh_reach.py` opens a reverse forward from your machine,
so the runner dials a loopback port on its own host.

```bash
scripts/ssh_reach.py up BOX          # BOX: any ssh alias / ProxyJump / user@host; uses $HARNESS_SERVER_CID
#   on BOX: ws:127.0.0.1:<port>      # that is the server, for processes on BOX
scripts/ssh_reach.py ls              # forwards and whether they are alive
scripts/ssh_reach.py check BOX       # asks BOX itself whether the forward accepts a connection
scripts/ssh_reach.py down BOX
```

Then start the runner on BOX with `--server-cid ws:127.0.0.1:<port>` and the
server's pubkey as usual.

- The forward binds BOX's loopback only, so it is reachable by users of BOX,
  not by its network; reaching the server still takes the PSK / enrollment.
- `up` leaves a small supervisor that re-opens the forward when ssh exits (1 s,
  doubling to 30 s). A dropped link ends the runner's connection, like any
  unplanned drop; the runner's reconnect loop dials through the re-opened
  forward.
- Only `ws:` addresses forward (it carries TCP). From a candidate list the first
  `ws:` entry is used; pass `--server-cid` to choose another. `--remote-port`
  picks BOX's port (default: the server's own).
- BOX needs `bash` for `check`, nothing else. State and the supervisor's log are
  in `$HARNESS_SSH_REACH_DIR` (default `harness-ssh-reach-<user>` under the
  temp directory, like the dummy harness's: a restart of your machine ends the
  forward and its record together).
- Your machine has to stay up: the forward is a process on it. A runner that
  must outlive your machine wants a route of its own (a VPN, or the dial-record
  direction above).

## Runner roots

A runner serves the repos it is given, each with its own setting for how a
task's directory is made. `--roots P[,P…]` gives every root the same one
(`--no-worktree`, `--force-inject-harness-settings`); a **roots file** gives
each root its own:

```json
{"roots": [
  {"path": "/abs/repo"},
  {"path": "/abs/scratch", "worktree": false, "inject": true}
]}
```

- `worktree` (default `true`): each task gets its own git worktree under
  `<root>/.harness-worktrees/`; `false` runs tasks in the root itself.
  `inject` (default: the root's `worktree`) writes the harness settings and
  skills into the task's directory.
- `agent-runner --roots-file FILE` reads it; with `--roots`, `--no-worktree` or
  `--force-inject-harness-settings` as well it refuses to start. Write the file
  from the flags you have, then edit it:
  `agent-runner --roots P,P [--no-worktree] [--force-inject-harness-settings] --write-roots-file FILE`
  (refuses to overwrite).
- The file is reread while the runner runs: a saved edit applies within a few
  seconds (it is read once it has stopped changing for two 2-second polls),
  with no restart and no task stopped. A removed root takes no new work;
  tasks already running there keep running and keep `git diff`, `exec`,
  transcripts and file transfer. A file that does not read — bad JSON, a
  relative path, a missing file — changes nothing: the runner keeps the
  roots in use, and the reason shows as `roots_file_error=` on its `ls` row
  (`--json`: `roots_file_error`), with a `!` and a `roots file:` line in the
  TUI runners table and detail, and under its roots in the WebUI. Fixing the
  file clears it.
- `"max_tasks": N` at the top of the file sets the runner's concurrency and
  is reread like the roots; it wins over `--max-tasks`, which applies when
  the file has none. Either is 1..8192; a value outside is refused at startup
  and, on a reread, kept out like any bad file. Lowering it stops no running
  task; new work waits until the count is under it.
- `"file_and_forward_routes": "any"|"no-direct"|"no-splice"` at the top says
  which `--route`s the runner takes for file transfers and port forwards
  ([below](#which-routes-a-runner-takes)); also reread.
- `"observer": "host:port"` at the top offers this runner as one that tells others
  the address it sees them at ([below](#a-direct-route-through-nats)); also reread.
- Over udp, a hello, a reread or a hold ack too long for one datagram sends
  its lists on a stream instead, so a long roots list (up to 255 roots) or
  many held tasks no longer stop a runner registering or holding. Design:
  `docs/superpowers/specs/2026-12-04-runner-control-bodies-streamed-design.md`.
- Keep the file at `<home>/.config/harness/roots/<slot>.json`, beside
  `runner-key`: the same rule on every OS (the home directory, not
  `XDG_CONFIG_HOME` or `%APPDATA%`), one file per slot.
  `scripts/local-harness.py` keeps its runner's in its data dir instead
  (`.harness-local/<TAG>/roots.json` by default), so a checkout's pair leaves
  the home directory alone. Its first `up` writes the file with
  `--write-roots-file` from `--roots` (default: the checkout) and
  `--max-tasks` (default 4), plus `-- --no-worktree` /
  `--force-inject-harness-settings` if given; the runner starts with
  `--roots-file` and a fallback `--max-tasks 4` (for a file without
  `max_tasks`). A later `up` keeps the file, and refuses those flags unless
  they say what the file says, since they would change nothing;
  `up --rewrite-roots` writes it from them again, and a running runner
  rereads it like any edit.
- A worktree root must be the top of a git work tree, or a bare repository
  (`git clone --bare`), with a commit. That is
  checked when a task opens, not at startup, so `git init` plus a first commit
  in a root makes it usable without a restart; until then an open there ends
  with `worktree_unavailable` and the reason.

**Changing it from a client.** A roots file that says `"remote_edit": true` at
its top lets a client with the `runner_edit` capability change its roots,
`max_tasks` and `file_and_forward_routes`; no other file can be changed from a
client:

```bash
bin/harness-cli runner roots add <runner> /abs/repo [--worktree=off] [--inject=on]
bin/harness-cli runner roots set <runner> /abs/repo --inject=off   # a switch not named keeps its value
bin/harness-cli runner roots rm  <runner> /abs/repo
bin/harness-cli runner max-tasks <runner> 8
bin/harness-cli runner file-and-forward-routes <runner> no-splice
```

- `<runner>` is 8 or more hex of the `id=` in `ls`, or the label of its enrolled
  key. A label two keys hold, or two connected runners share, is refused.
- The runner checks and writes its own file: an added path must be an absolute
  directory on its machine and, with worktrees, one a task could open in. A
  refusal says why and leaves the file as it was. The answer comes once the
  change is in use. `no answer` (after 10 s) means the change may have been
  made: read `ls`.
- Removing a root ends no task, as with an edit by hand; the answer says how many
  live tasks go on there. The only root cannot be removed.
- The rest of the file is kept, but the file is written again in the runner's
  own layout. The `update` entries, the sandbox settings and `remote_edit` itself
  cannot be read or changed this way: `remote_edit` is what the machine's
  operator agrees to, in the file.
- TUI: `E` on the runners table. WebUI: **📁 Roots…** on a runner card. `ls`
  shows `remote_edit=on`, `off`, or `unsupported` (a runner from before this);
  `--json`: `remote_edit`.
- **Update the runner before writing the key.** An older runner does not know
  `remote_edit` and refuses to start on a file holding it. Restart the server
  first, then update the runner, then add the key. A new file gets it from
  `--write-roots-file FILE --roots-remote-edit`.
- `runner_edit` is a strong permission: its holder can have tasks run in any
  directory the runner's user can reach. That includes the directory of the roots
  file itself, whose `update` entries are commands the runner's host runs, so with
  a bit that starts tasks or writes files it amounts to running commands as that
  user. No other bit implies it. A runner on a key
  bound to tasks needs all of them in the caller's scope; one on an unbound
  key needs the bit global. The server's and the runner's logs record who
  changed what. Design:
  `docs/superpowers/specs/2026-12-24-runner-roots-remote-edit-design.md`.

`ls` marks each root with what a task there gets: `/path [skills]` (the
harness settings and skills injected), `[no-worktree]`, `[no-worktree+skills]`,
or no mark for a worktree root that does not inject; `ls --json` lists
`root_modes`. The TUI runners table and detail and the WebUI runner rows show
the same marks. The runner's `agent=` carries no `+skills` (the skills are a
root's setting, not a runner's); a runner from before per-root modes gets its
runner-wide flag on every root.

**A task keeps the mode it first ran with.** Its root's setting is recorded on
the task at its first run; a later change to the file does not move it. The
opener may choose instead, with `--worktree` / `--no-worktree` and `--inject` /
`--no-inject` on `session new` and `schedule new` / `edit` (the TUI background,
resume and schedule forms; the WebUI Compose and Resume… dialog). Choosing
needs the `worktree_mode` capability. A resume may switch the worktree mode,
but not together with `--resume-conversation` (TUI `r`): the agent would start
in another directory, where its conversation is not — the open is refused
`mode_change_with_conversation`. Design:
`docs/superpowers/specs/2026-12-04-runner-roots-file-design.md`.

### Which routes a runner takes

`file … --route` and `forward --route` choose how the bytes travel:

| Route | Who can read them | Needs |
| --- | --- | --- |
| `splice` (default) | the server too | nothing |
| `forwarded` | the client and the runner; the server passes packets it cannot read | nothing |
| `direct` | the client and the runner; the server is not in the path | udp at both ends, and a path between them ([below](#a-direct-route-through-nats)). Each end and the server learn the other's addresses, local ones included |

`direct` is worth choosing for speed when the server is far away and the two
ends are near each other: a port forward's round trip is then the distance
between the two, not twice the distance to the server. On paths of equal length
its transfers are about as fast as `splice`. `forwarded` is the slowest and is
chosen for what the server cannot read. An IP link (`forward --ip`) takes the
same routes.

`file_and_forward_routes` in the roots file is the runner owner's say:

| Setting | Refuses |
| --- | --- |
| `any`, or no key | nothing |
| `no-direct` | `direct`: no client's own connection is taken. The runner's address still shows in `ls` |
| `no-splice` | `splice`: the server cannot read these bytes |

- **It covers file transfers and port forwards only.** Terminals, `exec`, git
  and transcripts still pass through the server, which can read them.
- **"Cannot read" assumes a server that runs this program unchanged.** The server
  introduces the two ends to each other, so one altered to attack could sit
  between them on `forwarded` and `direct` too.
- The runner refuses, whatever the server does. The error names the routes that
  are left; none is taken in place of the one asked for.
- A change is in use at once. A standing forward it refuses ends with that
  reason (a spliced tcp `-L` stays listed and refuses its next connection); a
  transfer, and a connection through a spliced forward, already open runs to its
  end.
- The WebUI uses `splice` for its file view, preview and pane, so those do not
  work on a `no-splice` runner. The TUI's file picker and editor use `forwarded`
  there.
- `ls` shows `file_and_forward_routes=` (`unsupported`: a runner from before
  this; `--json` has the same key). TUI: `d` on the runner, a `[no-splice]` /
  `[no-direct]` mark before its roots in the table, and `E` then `f` to set it.
  WebUI: the runner card, and **📁 Roots…** to set it.
- **Update the runner before writing the key**, as with `remote_edit`: an older
  one does not start on a file holding it. Remove it before going back to an
  older runner.

A forward on `forwarded` or `direct` is registered, listed and killed as any
other, and ends when its task or its client loses the right. The server does not
see its bytes: `forward ls` says `traffic=unknown` (`null` in `--json`), and
`forward tap` is refused. It also ends when the runner's connection to the server
does. Design: `docs/superpowers/specs/2026-12-31-runner-data-routes-design.md`.

### A direct route through NATs

For `direct` both ends open a udp socket of their own, whatever they use toward the
server (ws included), and send short checks to each other's addresses until one is
answered. That takes a few round trips; when nothing answers, the request fails
after 5 s and says what was tried. Nothing has to be opened on a NAT that keeps one
outside port per socket. No path is found when one end's port changes with every
destination and the other end lets in only a port it has sent to: use `forwarded`.

**Observers.** An end behind a NAT learns its outside address from something outside
that NAT. The server is asked when it listens on udp (`harness-server
--udp-listen`). A server that stands on the same network as one of the ends sees that
end's inside address, so a runner elsewhere can be offered too, in its roots file:

```json
{"roots": [{"path": "/abs/repo"}], "observer": "runner.example:8540"}
```

- The value is the address at which others reach that runner's udp listener. The
  runner has to run with `--udp-listen`; without it the key does nothing, and its
  log says so. No client can write the key.
- Whoever may use `direct` with some runner learns that address, and so does whoever
  sees the runner in `ls`; `no-direct` on the runner does not change that. The
  observer sees the addresses of both ends and carries none of their bytes.
- The server names at most four observers to each end, itself included. The runner
  being reached is named to the client only: it cannot see itself from outside, but
  it does see the client. A server on the client's own network (or VPN) cannot, so a
  runner whose firewall lets in one udp port should offer itself with that port.
- **Update the runner before writing the key**, as with `remote_edit`.

**Which routes reach a runner.** `ls` prints `routes=splice=…,forwarded=…,direct=…`
on every runner row (`--json`: `routes`): `ok`; `refused` by its setting; `old-build`,
when it has to be updated first; and for `direct` `untried`, or the last outcome with
its age, `ok(9ms, 3m ago)` or `none(5m ago)`. The outcome is that of the last
transfer, forward or check from this machine; `from another host` marks one that
another machine got, which may not hold here. The server tells machines apart by the
address it sees them at, so those behind one NAT count as one. It keeps these in memory, so a
restart of it makes them `untried`. TUI: `d` on the runner. WebUI: the runner card.

```bash
bin/harness-cli runner reach                 # every runner ls shows, at once
bin/harness-cli runner reach <runner>...     # 8+ hex of id=, or its key's label
```

`runner reach` tries the routes from this machine and carries nothing. A row's note
says which kind of address answered: `local` (that end's own address: one network, or
no NAT) or `observed` (the outside of its NAT); or why none did. Without
`runner_view` a runner has to be named by its whole id. `--json` has every
address tried. It needs what a transfer needs: a capability that names a route
(`file_read`, `file_write`, or a `forward_*` one but `forward_tap`) over a task on
that runner. TUI: `r` on the runners table, and in the runner's detail, which also
lists every address tried. A browser has
no udp, so the WebUI shows only what others got. `forward ls` prints `path=` with the
kind and the round trip of a direct forward. Design:
`docs/superpowers/specs/2026-12-31-direct-route-nat-traversal-design.md`.

## Runner agents

`scripts/runner.sh up --agents NAME[,NAME…]` writes the named presets, expanded,
to the slot's **agents file**, `<home>/.config/harness/agents/<slot>.json`, and
starts the runner with `--agents-file`. The runner rereads the file while it
runs, so none of these needs a restart:

```bash
scripts/runner.sh refresh-agents                           # after scripts/agent_presets.py changed: every slot's file
scripts/runner.sh refresh-agents --as 2 --agents claude,pi # slot 2 offers other agents from now on
scripts/runner.sh refresh-agents --dry-run                 # what would change
```

- A change applies within a few seconds, whole or not at all. New tasks get the
  new agents; the first is the slot's default. **A running task keeps the agent
  it started with**, and so do `exec` and port forwards into it, even when that
  agent is removed.
- A file that does not read changes nothing: the runner keeps the agents in
  use, and the reason shows as `agents_file_error=` on its `ls` row (`--json`:
  `agents_file_error`), with a `!` and an `agents file:` line in the TUI runners
  table and detail, and on its card in the WebUI. An unknown key is such an
  error. At start there are no agents to keep: the runner exits, and
  `runner.sh up` prints the reason and exits 1.
- Starting a task on an agent no runner offers is refused by name, with the
  agents the runners it could use do offer. A queued task that names one waits `wait=lacks_agent:<agent>`
  and starts when it is offered again.
- `refresh-agents --agents` holds across restarts, a registered slot's too,
  although its command line still names the old list; `up` says so. An `up` with
  another `--agents` list replaces it.
- The file may be edited by hand, or written by hand and named with
  `--agents-file PATH`. Its entries have the keys of `--agent-profiles`; `name`
  may be left out of the first, which is then named after its `bin`. Neither
  `up` nor `refresh-agents` overwrites a file somebody edited; remove it to have
  `up --agents` write it again.
- It is changed on the machine only: no client verb writes it, `runner_edit`
  included. A root that contains `<home>/.config/harness` lets agents and
  `file_write` reach it, as it does `runner-key`.
- `--agents-file` is refused beside the `--agent-*` flags that describe an agent,
  so `restart.py <slot> --agent-args …` is refused too: use `refresh-agents`.
  A runner started from those flags works as before and changes only with a
  restart: `kvm-runner` guests, `local-harness.py`, and any runner whose start
  line has them. `refresh-agents` names this checkout's running slots of that
  kind. A slot registered with `--agents` moves to a file at its next restart.
- Update the server first. An older one ignores the message about changed
  agents and lists the ones from the runner's last connection.

Design: `docs/superpowers/specs/2026-12-24-runner-agents-reload-design.md`.

## Runner enrollment

A runner proves an Ed25519 key, and the server lets it register only if that
key is **enrolled**. The server knows keys, not machines or slots: any number of
runners may sign with one key. Each runner reads its key from
`<home>/.config/harness/runner-key` (`--runner-key-file` /
`HARNESS_RUNNER_KEY_FILE` to choose another), creating it on first use, so by
default every slot one user runs on one machine shares a key and one enrollment
covers them. The path deliberately ignores `XDG_CONFIG_HOME`: a systemd unit and
an agent's shell must resolve the same file.

```bash
bin/agent-runner --print-pubkey                      # the key to enroll (stdout), its file (stderr)
bin/harness-cli runner enroll <64-hex> --label build-box
bin/harness-cli runner keys [--json]                 # enrolled keys and the runners on each
bin/harness-cli runner unenroll <8+ hex prefix>      # refused while a runner uses it…
bin/harness-cli runner unenroll <prefix> --force     # …this closes them, and prints the enroll that undoes it
bin/agent-runner --rotate-key                        # new key; the old one kept as runner-key.prev
```

Run `--print-pubkey` on the runner's host, as the user the runner runs as, and
with the same `--runner-key-file` if the runner is given one — from anywhere
else (another user, a sandboxed agent's shell) it prints, or creates, a
different key.

A runner whose key is not enrolled is refused `not_enrolled`, logs its key and
the command that enrolls it, and keeps retrying, so a runner started first and
enrolled afterwards connects by itself. A runner in listen mode does not dial:
a dial record (`runner dial add`, below) keeps re-dialing it until its key is
enrolled; one reached by a one-shot `server dial-runner` needs that command run
again. `server dial-runner` answers `ok` once the connection is made, before
the runner's key is checked, so `ls` is where a refused one shows — it is
absent. Unenrolling a key also removes the dial records bound to it, and the
records that reach their runners through those (`--via-record`, below), and
lists them. The three verbs need the
`runner_enroll` capability (an operator holds it); an agent that brings runners
up for you needs it granted. `runner_admin` is a different power — `server
dial-runner` and dial records, the server's own network reach — and implies
nothing here. The
verbs are on the CLI, the TUI command line and the WebUI command input, and
`ls` shows each runner's key as `key=<label>` (or its prefix).

**A key can be bound to tasks.** `runner enroll <key> --bind ID[,ID…]` (full
32-hex task ids, at most 16) makes a runner on that key a candidate only for
those tasks: never for another queued task on the same repo, a new foreground
open or a schedule not bound to one of them, and a held task it reports
outside them is not re-adopted. `--bind` with no id in it is refused; omit it
for an unbound key.
The binding is fixed at enroll; unenroll and enroll again to change it (the
undo `runner unenroll` prints carries `--bind`). `runner_enroll` is scoped by
it: an unbound key — and unenrolling, kicking or listing one — needs the bit at
global scope; a key bound to tasks needs every one of them inside the caller's
`runner_enroll` scope, and a key or runner outside answers as an unknown one.
`runner keys` and `ls` show `binding=unbound` or the bound tasks' prefixes.
Keeping a task off other runners while its own runner starts is the caller's
job, with an ordinary selector (`--host`).

**A key records whose tasks it takes**: the operator's only, unless `runner
enroll --serves alice,operator` or, on an enrolled key, `runner serves <prefix>
alice,operator` names [users](users.md). Only the operator may. `runner keys`
and `ls` show `serves=`; a change applies to the next task placed.

**Rotating a key** overlaps the old and the new, so nothing is cut off:
`--rotate-key`, `runner enroll` the new key, restart the runners that use the
file when convenient, then `runner unenroll` the old one once `runner keys`
shows nothing on it. Unenrolling first would close every slot on the machine.

**A binary from before enrollment no longer connects.** Its handshake used a
role the server has since retired, and it is refused `no_identity`. An old
runner keeps retrying, so rebuilding its host brings it back. Neither the
server nor `agent-runner` accepts `--psk` / `--psk-file` any more. Design:
`docs/superpowers/specs/2026-10-27-runner-enrollment-design.md`.

## Actions

An **action** is a named command template the server keeps, in
`<data-dir>/actions.json`; runners are never told about actions. A grant names
the actions it may run — `exec_run` conditioned `actions:<id>,…` (see
`--grant-condition` under **Capabilities and scope**) — and its holder runs
only those, with `exec --action`. A raw `exec <task-id> -- <argv>` from that
holder is refused `outside_condition`. An unconditioned `exec_run` may run
actions too.

The same condition applies to `exec_host`, the bit `exec --host` needs (the
runner's host instead of where the task's agent runs; see
[Where it runs](exec-ssh-x11.md#where-it-runs)):
`--caps exec_run,exec_host --scope-for exec_host=ids:<target-id>
--grant-condition exec_host=actions:<id>` lets its holder run anything inside
the target's own environment and, on the host, only that action
(`exec --host --action deploy <target-id>`). Each condition bounds its own
bit's place. That grant is flagged `warn=action_overlap:exec_run` (below): it
keeps its holder off the host only if the action's command and inputs are not
files of the worktree.

```bash
bin/harness-cli action new --name deploy --param env=choice:staging,prod \
    --param ref=token -- ./deploy.sh --env {env} --ref {ref}
bin/harness-cli action ls [--json]     # full id, name, revision, command, params; then actions=N
bin/harness-cli session new -d --repo /abs/repo --caps exec_run \
    --scope-for exec_run=ids:<target-id> --grant-condition exec_run=actions:<32-hex id>
bin/harness-cli exec --action deploy --value env=prod --value ref=v1.2 <target-id>
bin/harness-cli action edit --revision 1 --param env=choice:staging,prod \
    deploy -- ./deploy.sh --env {env}
bin/harness-cli action rm deploy
```

- **The template.** Each word after `--` is one argv element. A word that is
  exactly `{NAME}` becomes that param's value as ONE element — never split,
  never read by a shell. `{NAME}` inside other text (`--env={env}`) is
  refused, and `\{` at the start of a word keeps it literal. The first word,
  the program, is always literal.
- **Params.** `NAME=token` takes 1–128 bytes of `[0-9A-Za-z._-]`, not starting
  with `-`; `NAME=choice:A,B,…` takes one of the listed literals (each at most
  255 bytes). Values are checked by the client and again by the server.
- **No shell, no terminal, no stdin**, whatever is asked: `--shell`, `-t` and
  `--sshd-parent` are refused beside `--action`.
- **Capabilities.** `action_admin` (no scope) defines, edits and deletes;
  `action ls` needs `action_admin`, `exec_run` or `exec_host`. `action ls` prints the full
  32-hex id, the form `--grant-condition` takes. An id is 16 random bytes, so
  re-creating an action under the same name gives a NEW id that no old grant
  names. Deleting needs `action_admin` only; a grant naming a deleted action
  then runs nothing (`no such action`).
- **An edit changes what every holder runs.** The definition is replaced
  whole (`--name` and `--description` keep the current ones when omitted),
  `--revision` must be the current one (`stale_revision` otherwise), and the
  edit is refused `holders_unreachable`, with a count, unless the editor could
  re-grant every holder as `caps set` would need. For each task whose grant
  names the action — finished ones included — that means a strict descendant
  inside the editor's `resume` scope, every target of whose `exec_run` the
  editor's own unconditioned `exec_run` reaches (and, where the holder's
  `exec_host` is bounded to actions, the same of the editor's `exec_host`);
  for each such schedule, what
  a flag-less `schedule edit` of it by the editor needs. An editor whose own grant names
  the action is always refused. The operator may always edit.
- **An action is only as narrow as the files it reads.** A holder that can
  also write the worktree or type into the task's session can change what the
  command does. A grant holding an `actions:`-conditioned `exec_run` (or
  `exec_host`) together
  with `file_write`, `exec_cowrite` or `exec_control` over a target that
  bit also reaches shows `warn=action_overlap:<bits>` on its `ls` and
  `whoami` rows (`action_overlap` in `--json`). The other exec bit counts
  too: an unconditioned `exec_run` beside `exec_host=actions:<id>` over the
  same task shows `warn=action_overlap:exec_run` (a command in the task's
  environment can rewrite the script the host action runs), and the mirror
  shows `exec_host`. **A host action must not run or read files from the
  worktree** if it is meant to keep a sandboxed task off the host: the task's
  own agent writes there.
- **Listing.** `exec ls` shows `action=<name>@r<revision>` on an exec started
  from an action; `--json` carries `action_id`, `action_revision` and
  `action_name`.
- **On the TUI and the WebUI.** Actions have screens of their own, not only
  the command line. WebUI: **⚙ Actions** beside 🔑 Credentials lists, defines,
  edits and deletes them (params and the command as rows, the first word
  always written out); a task's sheet has **▶ action を実行** (the new page's
  dialog has a checkbox to run it on the runner's host); and a re-grant or
  Compose override of `exec_run` and / or `exec_host` alone picks its
  `actions:` condition from a
  checklist of names. TUI: `M` opens the Actions screen (`n` new, `e` edit,
  `x` delete), `!` on the tasks table runs one against the selected task (its
  `where` row picks the task's environment or the runner's host), and
  the `a` re-grant picker edits per-capability overrides (`o` adds one, `x`
  drops it), with the same action checklist. Runner keys and dial records
  have one screen on each: **🔐 Runner keys** in the WebUI's Runners heading,
  `K` on the TUI; a runner is kicked with ⏏ Kick on its WebUI row or `x` on the
  TUI's runners table. Unenroll and kick never force on the first try: a
  refusal because the key or runner is in use is asked again, listing what is
  in the way.

## Dial records, runner kick and runner drain

For a runner the server must reach rather than the other way round — a cloud
host listening on a public port, with nothing opened toward the server — the
runner listens and the server dials it. A **dial record** makes that durable:
the server dials the runner now, again whenever the connection ends (backing
off 0.5 s doubling to 30 s), and from its own startup, so a deliberate server
restart re-adopts the runner's held tasks inside `--hold-window` as a dialing
runner's would. An unplanned drop ends the connection's tasks, as it does for
a dialing runner.

```bash
bin/agent-runner --listen :8540 --server-pubkey-file server-key.pub --roots /abs/repo
bin/harness-cli runner dial add 'ws:runner.example:8540-*' --key <8+ hex> --label cloud
bin/harness-cli runner dial ls [--json]   # connected / dialing / waiting (next attempt, last error) / duplicate
bin/harness-cli runner dial rm <8-hex id> # stops re-dialing; the live connection stays
bin/harness-cli runner kick <8+ hex of id=> [--force]
bin/harness-cli runner drain <8+ hex of id=> [--off]   # no new task; what it runs goes on
# a runner only another runner can reach: the record goes through that runner's record
bin/harness-cli runner dial add 'ws:GUEST:7541-*' --key <8+ hex> --label guest --via-record <8-hex id>
```

- **A listening runner needs the server's key.** `--listen` / `--udp-listen`
  without `--server-pubkey` (or `--server-pubkey-file`) refuses to start:
  without it nothing checks that the dialer is the server.
- **Candidates are text**, tried in order on every attempt and re-resolved each
  time, as `--server-cid` is. A host name may contain `-` (an EC2 public DNS
  name does): the id is what follows the last `-`.
- **A candidate may be a URL** — `wss://agent-1.example.com/ws`,
  `ws://proxy:8080/a/ws` — for runners behind a front that routes by host
  name or path (a CDN edge such as Cloudflare, a virtual host, a path-routing
  proxy). The dial sends that host name as SNI and `Host` and that path, so
  several runners can share one IP:port. The path is required; a query is
  refused (`query is not supported`). The URL is printed by `runner dial ls`
  and as `target=` on the runner's row, so it must not carry a credential.
  A runner's URL is taken by dial records only, not by `server dial-runner`
  (and `agent-runner --server-cid` takes no URL for the server): a URL runner's `cid=` reads `wss:@<16 hex>-<id>`, a key that
  means something only to this server. Design:
  `docs/superpowers/specs/2026-11-21-named-websocket-dial-targets-design.md`.
- **A record is bound to an enrolled key** (`--key`): a runner on another key
  at that address is refused before it registers, and `runner unenroll`
  removes the key's records. One key may carry several records — two slots on
  one host, on two ports.
- **One runner, one connection.** A record finding the runner already
  connected at its address adopts that connection instead of dialing, and one
  that would take a runner another record holds yields as `duplicate`.
- **A record may go through another record's runner** (`--via-record ID`, the
  id `runner dial ls` prints). For a runner the server cannot reach but another
  connected runner can — a guest VM whose host runs a listening runner — the
  server asks that runner to open the connection, as `server dial-runner
  --via` does once, and keeps doing it: the guest stays registered across
  restarts of the relay runner (its new identity is picked up by itself), of
  the guest and of the server, which the one-shot does not survive. The rules:
  the relay record may itself go through another record, to any depth (a chain:
  server ← A ← B ← C, each record naming the one before it; a record waits for
  the record it names, so a chain registers in order); the
  candidates are literal `transport:host:port-*` addresses the relay runner can
  reach, not URLs, host names or fixed ids (`via_record_invalid_candidates`);
  the key is the guest's own, and a runner on another key is refused; while
  the relay record has no connected runner the record waits and says so
  (`err="waiting for relay record <id>"`), retrying at the initial backoff.
  `runner dial rm` of the relay record is refused (`via_record_in_use`) while
  records go through it; `runner kick` of its runner and `runner unenroll` of
  its key remove those records too and list them, because the relayed
  connection ends with the relay's — for a chain, every record and runner
  behind it, however many records away. Setups that share a relay runner
  anywhere in their chains are done one at a time.
- **`runner kick`** asks one runner to leave: it ends its tasks and the
  process exits 0, without reconnecting. A record that would bring it back is
  removed first, and so are the records that go through it; the tasks of the
  runners relayed through it count as its own. Refused while any runs tasks
  unless `--force`. A runner too old
  to know the request is closed after 10 s and reported
  `closed_without_leaving` — a dialing one reconnects. Nothing keeps a kicked
  runner out after its host restarts; unenroll its key for that.
- **`runner drain`** empties a runner before a restart of it: the server gives
  it no new task (a new open, a resume, a queued task, an issue's decision, a
  schedule's firing), and the tasks it runs go on, with attach, input and
  cancel as before. The answer says how many are left, and so does the row:
  `Draining` with `tasks=N/M` in `ls` (`"status": "draining"` in `--json`),
  the TUI runners table (`D` there drains and undrains) and the WebUI runner
  row (`⏸ Drain` / `▶ Undrain`). N counts every task, those you cannot see
  included. When it reads 0, restart the runner.
  - A foreground open or resume that only a drained runner could take is
    refused `runner_draining`, and so is a background one, an issue's decision
    or a schedule's firing (`skipped_refused` in its history) whose `--runner`,
    `--host` or `--ip` picks only drained runners. A background one that names no
    runner waits, as one already queued does: `wait=runner_draining`, placed by
    any runner that can take it, or by this one after `--off`. One queued
    before the drain with `--runner <id>` starts only after `--off`: the
    restarted runner has another id, as after any restart, so cancel it and
    pin again. `schedule new`
    is refused while no other runner could take its task.
  - The mark is the runner process's: a dropped connection keeps it, a restart
    of the runner ends it. The server keeps it in memory only, so **a restart
    of the server ends it too**: drain again after one.
  - Runners relayed through a drained one still take tasks, and a restart of
    the relay ends their connections: drain those as well.
  - It needs `runner_enroll` and reaches the runners `runner kick` reaches.
- Every runner row says how the runner is connected: `link=in` (it dialed),
  `out` (`server dial-runner`), `dial:<id>` (a record), `via:<id>` (through a
  relay runner, once: `server dial-runner --via`) — in `ls` and `ls --json`,
  the TUI runner detail (and a `Link` column once the runner pane is 159 cells
  wide), and the WebUI runner row. A runner a URL
  candidate reached also shows `target=<url>` (TUI detail: `target:`). A
  record's runner behind another record's reads `dial:<id>` and names its
  relay: `relay=<8 hex>` (`ls --json`: `link_via`; the TUI detail: `(relay …)`;
  the WebUI runner card), and `runner dial ls` shows `via_record=<id>` on the
  record.

`runner dial add/ls/rm` need `runner_admin` (the server's network reach);
`runner kick` and `runner drain` need `runner_enroll`. All are on the CLI, the TUI command
line and the WebUI command input. Design:
`docs/superpowers/specs/2026-11-04-persistent-reverse-dial-and-runner-kick-design.md`.

**`runner_admin` is scoped by the record's key**, as `runner_enroll` is by a
key's binding: a record on a key bound to tasks is reached when every one of
them is inside the caller's `runner_admin` scope, and a record on an unbound
key, like a one-shot `server dial-runner`, needs it global. A key, record or
relay out of reach answers as an unknown one (`key_not_found`, `not_found`,
`via_record_not_found`), and `runner dial ls` lists only the records in reach.
A `hosts:` grant condition on `runner_admin` (see `--grant-condition` under
**Capabilities and scope**) bounds every candidate the holder may write to
the names, IP addresses and CIDR ranges it lists, on its ports; a candidate
outside (an address under a name entry included) or a record through a relay
is refused `outside_condition`. `server dial-runner` needs the bit
global with no condition, else it answers `outside_reach`. So a script that
rents a runner for one task holds `spawn,runner_enroll,runner_admin` over
`subtree`: it opens the task first (pinned with `--host` to the hostname the
runner will report, so it waits queued), enrolls the runner's key with `--bind
<task>`, and adds the record. Design:
`docs/superpowers/specs/2026-12-21-runner-admin-scope-and-host-conditions-design.md`.

## Maintenance operations (`runner maint` / `server maint`)

A machine offers named **maintenance operations**: commands written on the
machine that runs them, each saying whether it restarts that machine's daemon.
The server only names the machine and the operation; it never sends a command.

```bash
bin/harness-cli runner maint <8+ hex of id=>                   # what its machine offers
bin/harness-cli runner maint <8+ hex of id=> helpers           # run one
bin/harness-cli runner maint <8+ hex of id=> update --force    # a restarting one, tasks or not
bin/harness-cli runner update <8+ hex of id=> [--force]        # = runner maint ... update
bin/harness-cli server maint [<name>] [--force]                # the server's own
```

**A runner's machine.** The entries are the `update` list of a roots file
(above), on the runner that can reach the machine:

```json
{"roots": [{"path": "/abs/repo"}],
 "update": [
   {"target": "self",   "argv": ["/usr/bin/python3", "/abs/checkout/scripts/build_and_restart_all.py"]},
   {"target": "self",   "name": "helpers", "restarts": false, "argv": ["/usr/bin/make", "-C", "/abs/checkout", "helpers"]},
   {"target": "guest1", "argv": ["/abs/bin/update-guest1.sh"]}
 ]}
```

- **`target`** is `self` (this runner's own machine), an enrolled key's label
  (`runner enroll --label`), or 8-64 hex of a key. A label two keys hold, a
  prefix two keys share, and a string that names no key resolve to nothing.
- **`name`** is the operation, 1-32 bytes of `[a-z0-9-]` starting with a
  letter; omitted, it is `update`. **`restarts`** says whether running it
  restarts the machine's runners; omitted, `true`. It is the operator's word
  about the command, which nothing checks. `(target, name)` is unique.
- `argv` is run as it is: no shell, no template, `argv[0]` absolute; a
  procedure of several steps is a script. At most 16 entries, and their targets
  and names together at most 1100 bytes (they travel in one message).
- **Who runs it.** One runner per machine: the connected runner whose file
  has entries resolving to the target's key. `ls` prints its operations and
  host as `maint=update,helpers@<host>` on the target's row (`maint=none` when
  nobody offers any; `--json`: `maintenance`, null when none). Two runners
  with entries for one machine, whatever the names, are refused
  `ambiguous_updater`: keep a machine's entries in one file. A `no_updater`
  answer lists the entries that name no enrolled key, which is how a mistyped
  target shows. The updater need not be in the caller's reach; it is named
  only to a caller whose `runner_view` shows it, or that reaches every runner.
- **Only a restarting operation asks about tasks.** Every runner of the
  target's key restarts with it, so the tasks of all of them (and of runners
  relayed through them) count, whether or not the caller sees them: with any,
  the CLI needs `--force`. The answer lists the ones the caller sees and gives
  the number of the others. One that does
  not restart runs whatever runs there. One operation of a machine at a time,
  whatever its name (`already_running`).

**The server.** Its operations are in `<data-dir>/maintenance.json`, beside
the other files the operator writes there; it is read at every use, so an edit
applies without a restart:

```json
{"maintenance": [
  {"name": "update", "argv": ["/usr/bin/python3", "/abs/checkout/scripts/server.py", "update"]},
  {"name": "rotate-logs", "restarts": false, "argv": ["/abs/bin/rotate.sh"]}
]}
```

The rules are an entry's above, without `target`. A missing file offers
nothing; one that does not read offers nothing and says why
(`maintenance_error=` on the server line, `not_configured` with the reason).
A restarting operation is refused while any task is live on any runner unless
`--force`: a deliberate restart holds them and the next server re-adopts them,
but their sessions pause. A caller is shown the ids of those it can see.
Needs `server_maint`, its own bit: none of `runner_maint`, `runner_enroll` and
`runner_admin` reaches it.

**How it ends** is read on the machine's row, not notified:
`last_<name>="<started> <command>, <return>"` in `ls` (`--json`:
`maintenance.last`), the TUI detail and the WebUI card. The command part is
`running`, `exit <n>` (the command's exit, not the update's:
`build_and_restart_all.py` exits 0 before its detached build or its
self-restart timer has run), `not configured on the updater`, `could not
start`, or `lost` (an operation that does not restart whose runner, or the
server, went away before it ended). For a restarting one the return part is
`not back yet`, `back on <rev8>` (`(the same build)` when the revision did not
change) or `not back after 30m` (the server: `not restarted`). A restarting
operation's exit is often never seen, because the daemon restarted under the
command; it then reads `restarted before it exited, back on <rev8>`, which is
how it worked. A runner machine's records live in the server's memory, so a
server restart forgets them; the server's own are in
`<data-dir>/maintenance-last.json`, which the next server reads, crediting a
return only within 30 minutes of the start.

**The command outlives what started it**, the runner a `self` operation
restarts and the server a server operation restarts: on Linux with a reachable
user manager it runs as a transient unit (`systemd-run --user`), outside the
cgroup a restart of the daemon's own unit kills, with the daemon's `PATH`, and
what it starts detached keeps running after it exits (`KillMode=process`);
otherwise in a session of its own; on Windows, detached and out of the
runner's job where the job allows it. Its output is appended to
`<state>/harness/runner-update/<target>.log` (`<target>-<name>.log` for a
name other than `update`) on the updater's machine, and to
`<data-dir>/maintenance/<name>.log` on the server's.

**On the TUI and the WebUI.** `u` on the runners table, the server row
included, and ⟳ Maintenance… on a runner card and the server card, list the
machine's operations. One that does not restart runs on the choice; one that
restarts asks once, listing the tasks that end (the server's: that pause and
are re-adopted), and is sent forced. A single operation goes straight to it.

**Rollout order.** A runner refuses to start on a roots file holding a key it
does not know. Restart the server first, then update every runner by today's
procedure, and only then add `name` / `restarts` to entries. A runner from
before offers its `update` entries as `update`, restarting; a server from
before is sent only those.

**Who may.** `runner maint` and `runner update` need `runner_maint`, a bit
`runner_enroll` does not imply (2026-12-22; before that they were gated on
`runner_enroll`, whose holders have to be granted the new bit). Its scope works
like `runner_enroll`'s: a runner on a key bound to tasks is reached when every
one of them is in scope, and one on an unbound key needs it global. A
`runners:` condition instead names the machines and the operations, and reaches
those whatever the scope:

```bash
# this task may update two machines, and nothing else
bin/harness-cli caps set --caps runner_maint,runner_view --scope none \
    --scope-for runner_maint=none \
    --grant-condition runner_maint=runners:gate-1:update,gate-2:update <task-id>
```

The form is described under `--grant-condition` in
[Capabilities and scope](capabilities.md). A runner out of reach answers as an
unknown one, an operation out of the condition `outside_condition`. Designs:
`docs/superpowers/specs/2026-12-22-runner-maint-bit-design.md` (the bit) and
`docs/superpowers/specs/2026-12-19-maintenance-operations-design.md` (the
operations; it generalizes
`docs/superpowers/specs/2026-12-19-runner-update-design.md`).

## Process logs (`server log` / `runner log`)

```bash
bin/harness-cli server log [--offset N] [--max-bytes N]
bin/harness-cli runner log <8+ hex of id=> [--offset N] [--max-bytes N]
```

Reads a tail (default, 64 KiB; capped at 4 MiB) or byte-range snapshot of
`harness-server`'s or a connected `agent-runner`'s process log over a stream.
Both binaries accept `--log-file <path>` (injected automatically by
`scripts/daemon.py` as `bin/.run/<slot>.log`); when `--log-file` is unset,
`slog` is mirrored into a 1 MiB in-process ring buffer so foreground runs are
readable too. Gated on `host_log` (no scope, default-off). Available on the CLI,
MCP (`server_log` / `runner_log`), TUI (`l` on the runners panel or cmdline),
and WebUI (`📜 Server log` / runner row `📜 Log` buttons or cmdline). Design:
`docs/superpowers/specs/2026-11-28-pillar-c-host-logs-design.md`.

### Refused logins (`auth_failed`)

The server logs every handshake it refuses, whoever tried: a client with the
operator secret, an agent, a runner or a credential.

```bash
bin/harness-cli server log --max-bytes 4194304 | grep auth_failed
```

```
… level=WARN msg=auth_failed remote=203.0.113.7 role=Operator reason=BadPsk count=1 last=… total=1
… level=WARN msg=auth_failed remote=203.0.113.7 role=Operator reason=BadPsk count=99 last=… total=100
```

The first failure of a `remote`, `role` and `reason` is written at once; further
ones are one line a minute, and none when nothing failed. `count` is what the
line adds, `last` the latest of them, and `total` all failures of that role and
reason, from any address, since the server started. The last line of a role and
reason is therefore its total, at most a minute behind. A restart begins again
at 0.

| `role` | `reason` | means |
| --- | --- | --- |
| `Operator` | `BadPsk` | a wrong operator secret: a stale setting, or somebody guessing |
| `Runner` | `BadPsk` | a runner whose signature does not match the key it names |
| `Runner` | `NotEnrolled` | a runner waiting to be [enrolled](#runner-enrollment); it retries, so the lines go on until it is. `runner key not enrolled` beside it has the key |
| `Agent` | `BadTicket` | an agent whose task this server does not know as live: usually one that ended, or was not re-adopted after a restart |
| `Credential` | `BadTicket` | an unknown credential, or a wrong key for it |
| `Credential` | `Expired`, `Revoked` | the right key of a credential that has ended |
| any, `None`, `Unknown` | `NoIdentity` | a request this server cannot read, or a role it does not take: usually a build of another version, as after an update |
| `None` | `NoAuthRequest` | a first message that is no login at all |
| any | `IdentityNotRecorded` | a valid login whose task or credential ended in the same moment |

- `remote` is the address the server sees. Behind a reverse proxy it is the
  proxy's, and for a client that comes through a runner, that runner's.
- At most 32 combinations of `remote`, `role` and `reason` are followed at a
  time. Failures beyond them are counted in lines with `remote=other_sources`:
  `total` stays exact, but somebody who fails from many addresses can keep
  another address from being named.
- A connection that ends before it sends a login is not counted, since nothing
  was refused: a dropped link or a port check does that too.
- Nothing is blocked or slowed down, and logins refused by a runner itself
  (`--route direct` and `forwarded`) are not here.

## Machine load, CPU, memory, disk and temp dir (`ls` runners)

Each runner reads its machine every 30 s and sends the reading to the server;
the server reads its own machine on the same period. Nothing is persisted: a
runner's reading goes with its connection. A runner's is shown to whoever sees
that runner (`runner_view`), the server's to whoever sees every runner:

- `ls`: a `server` line first in RUNNERS, and on every runner row
  `load=1.20,0.98,0.75(8cpu) cpu=23%(max 100%) mem=87%(13.6G/15.6G) disk=74%(348G/468G) tmp=64%!(5.0G/7.7G ram) up=3d4h vm=kvm stats_age=12s`
  — memory, disk and temp dir as the USED share (used/total). `ram` marks a
  temp dir in memory (tmpfs). `ls --json`:
  `server_host_stats` and `runners[].host_stats`, exact bytes, `null` for a
  value not reported and for no reading at all.
- `cpu=` is how busy the logical CPUs were between the last two readings, about
  30 s apart: the average over all of them, and the busiest one. A load average
  is one number for the machine and cannot be split by CPU. A `max` near 100%
  beside a low average is work that keeps to one CPU; a low `max` does not rule
  out a thread at its limit, because the OS may move it between CPUs, and each
  then reads partly busy. Every CPU is in the
  detail (TUI `d`, WebUI) and in `ls --json` (`cpu_per_core`, with
  `cpu_percent`, `cpu_max_percent` and `cpu_interval_ms`). Time waiting for
  I/O counts as idle, time a hypervisor gave to others (steal) as busy; in a
  VM these are the guest's CPUs. It never marks `!`. `cpu=n/a`: the process
  started under 30 s ago, the runner or the server is older than the usage, the
  OS gives no counters (neither Linux nor Windows), or a CPU went on or off
  line in between. On Windows with over 64 logical CPUs it may cover only some
  of them (not tried).
- `vm=` is whether the machine is a VM, and which kind: `kvm`, `firecracker`,
  `hyperv`, `wsl2`, `vmware`, `virtualbox`, `xen`, `qemu` (no sign of KVM under
  it), `other_vm` (a VM that does not name its kind), `no`, `unknown` (no sign
  either way) or `n/a` (a runner or server older than it). The detail (TUI `d`,
  WebUI) has a `vm` line; `ls --json` has `vm` (true, false, or null for
  `unknown` and `n/a`) and `vm_kind`. It is shown only: no placement or
  permission reads it. It is what the machine shows an ordinary user, so a
  hypervisor that hides itself reads as `no`. Under nested VMs it is the
  innermost one. A container is not a VM: a runner in one reads as its host.
  - Linux: the CPU's hypervisor flag, the firmware's (DMI) names, the kernel's
    clock sources and version, and on ARM the device tree. An ARM machine with
    neither a device tree nor a known firmware name reads `unknown`.
    `firecracker` is a KVM guest with no firmware names and the ACPI clock
    device (VMClock) Firecracker gives; an older Firecracker without that
    device reads `kvm`.
  - Windows: the firmware's names only. The CPU's hypervisor flag is also set on
    a physical Windows with Hyper-V, WSL2 or memory integrity on, so it is not
    read, and a VM whose firmware names no known hypervisor reads `no`.
  - Other systems: `unknown`.
- TUI runners table: a `server` row first, and a `Load CPU/max Mem% Disk% Tmp%`
  column (load1/CPUs, average/busiest %, used %) once the pane is 92 cells wide;
  `d` on any row gives the whole reading. The table refetches every 30 s while
  it is shown.
- WebUI (next page) Runners: a `server` card and bars on every runner card, one
  small upright bar per logical CPU under them.
- Marks: `!` / the warn colour past load1 > 2 x CPUs, under 10% memory
  available, under 10% disk free, and a temp dir under 10% free or, in memory,
  holding over a quarter of the machine's memory (a tmpfs takes RAM long
  before it fills). `n/a` is a value this OS does not report —
  Windows has no load average. `stats=unreported` (TUI `unreported`) is a runner
  older than the reading.
- `stale`: no reading for over 90 s, while the runner is still connected (its
  reader is stuck). A runner that stops answering altogether is dropped by the
  server about 60 s after its last packet, before its reading turns stale, so
  its row disappears instead.
- The runner's disk is the fullest filesystem among its roots (where its
  worktrees are made); the server's, the one holding `--data-dir` (or its
  working directory without one).
- The temp dir is the process's (`$TMPDIR`, else `/tmp`): where agents run
  directly on the host keep their scratch files. A sandboxed agent's `/tmp` is
  in its container's writable layer, on disk under podman's storage, and goes
  with the container. A runner sends it only to a server that reads it, so an
  older server shows `tmp=n/a`.

A server from before the reading logs `failed to decode RunnerMessage` once per
reading from a newer runner and keeps the connection; so does one from before
the CPU usage, which arrives in a message of its own, and, once per connection,
one from before `vm=`.

## Reading a connection's transport state

`conns` answers "which connections exist"; `conns --trsf` answers "what is each
one's transport doing", from the same rows. It is the reading to take when a
transfer has stalled and the question is WHERE — a congestion window that is
not opening, a round trip that is all queue, or a run loop that is not running
at all.

```bash
bin/harness-cli conns                                  # who is connected
bin/harness-cli conns --trsf --watch 1s                # the server's own conns
bin/harness-cli conns --trsf --runner 'udp:HOST:41233-a1' --watch 200ms
```

```
CID                     ROLE     TASK       CWND  INFLIGHT   SRTT  QUEUE  LOSS+  LOOP+  BLOCK%  WAIT
udp:10.0.0.3:41233-a1   Runner   8bd0e412 131072     64240   18ms    4ms      2    412     87%  send/app
```

- `QUEUE` is `srtt - min_rtt`: how much of the round trip is a queue rather
  than the path, which is what says whether a big `CWND` is bandwidth or
  bufferbloat.
- `BLOCK%` is the share of the interval the run loop spent parked, and `WAIT`
  names what ended those parks — `timer/pacer`, `timer/loss`, `peer`, or
  `send/<reason>`. The send channel is many-to-one, so its label carries the
  dominant PUSH reason: `app` (the transport was waiting on its caller), `ack`
  (the window was the constraint), `self` (cycling, not waiting), `cwnd`
  (congestion-blocked and revived), `loss` (retransmission pressure).
- **The delta columns need two readings.** `LOSS+` / `LOOP+` / `BLOCK%` /
  `WAIT` read `-` until the second one arrives, and `-` means ABSENT
  throughout — a counter the answerer does not report, or a rate with nothing
  to compare against. A counter that did not move prints `0`.
- `--runner` needs the global visibility rank. No capability gates the rest:
  you see the connections whose principal task you can see, which is why a
  confined caller sees none of the runner ones.
- `--json` carries EVERY counter the answerer sent, by name, with deltas.
  Nothing enumerates them, so a counter added to the transport appears with no
  client change — and one this build does not know still appears, under a
  numeric fallback name, rather than being dropped.

The same reading is on all three surfaces, derived by one shared sampler
(`cli.TrsfSampler`), so none of them can disagree about a column:

| surface | how |
| --- | --- |
| CLI | `conns --trsf`, once or `--watch`ed |
| TUI | the connections modal (`C`), then `t`. In it, `enter` reads the selected RUNNER's own transport and `s` goes back to the server's; the cmdline's `conns --trsf --runner … --watch …` opens it the same way |
| WebUI | the 接続 tab's **trsf — transport state** panel, under the topology. Collapsed by default and read only while expanded, with its own target and interval pickers |

The TUI's separate `trsf` command is a different subject: it dumps THIS
client's own link to the server out of the transport object in the process,
where `conns --trsf` is every connection the answerer can see — and the
answerer can be a runner on another host.
