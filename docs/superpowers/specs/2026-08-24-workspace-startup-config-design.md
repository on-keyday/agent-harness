# A client restores its workspace on start, on reconnect, and on demand

Date: 2026-08-24

## Problem

Every `harness-tui` start, and every reconnect after a drop, repeats the same
manual sequence: pass the connection flags, bring the long-lived task back if it
died, re-establish that task's port forwards one spec at a time, and reopen the
grid over the sessions being watched.

- **The forwards are not optional work after a reconnect — they are always
  gone.** A forward's lifetime is the lifetime of the client connection holding
  its control stream. For `-L` and raw forwards the control stream's EOF is what
  deregisters the forward (`cli/forward_endpoint.go:19-32`). For `-R` the runner
  is the listener, but each accepted connection is dialled **on the client
  side**, and closing the control stream is what makes the server send
  `ClosePortForward` to the runner (`cli/port_forward.go:504-521`). A client that
  goes away takes every forward with it.

- **The task itself can be gone after a reconnect, and that is exactly when it
  is wanted back.** Replaying the WAL on server start rebuilds Queued tasks and
  marks interrupted Running tasks as **Failed** (`server/server.go:446-448`). So
  the reconnect that follows a server restart finds the task terminal. A plain
  network blip does not: the task stays alive and no resume is warranted.

- **There is nowhere to write any of this down.** This repository has no config
  file mechanism. `grep -rn "XDG_CONFIG\|UserConfigDir" --include=*.go .` returns
  no hits; the only XDG use is `XDG_CACHE_HOME` for an agent's board cursor
  (`cli/agent/util.go:9`). Every client-side startup value is a flag, so the
  connection values are retyped and the rest is redone by hand.

- **The values that would be written down are not typeable by hand.** A task id
  is 32 hex characters, and a forward spec is something the operator produced
  interactively by pressing `p` in the TUI. A config the operator must author in
  an editor moves the work rather than removing it.

### The server cannot do any of this for us

A declaration held server-side could never enact itself: both forward directions
terminate in a client process (the two citations above), and a resume needs a
client to ask for it. Whatever holds the declaration, the actor is a client.
That is why this is a client-side file and not a protocol change. This design
adds no `.bgn` field, no server state, and no new RPC.

## Scope

IN:

- `.harness/config`, a line-oriented file read by `harness-tui` and
  `harness-cli`.
- A **workspace**: a named set of connection values, a grid selection, and — per
  task — whether to resume it, which runner may take it, and which forwards to
  establish.
- One apply routine in the TUI, reached from three paths: start, reconnect, and
  the `workspace apply` command.
- Writing the file from the TUI and the CLI (`workspace save`), so no id or
  forward spec is ever hand-typed.
- `workspace ls` / `workspace show`.

OUT, each with its reason:

- **WebUI (buttons, command input, wasm bridge).** A browser has no file to
  read, which is the whole reason this design is client-local rather than
  server-held. Independently, a browser cannot listen, so `-L` has no
  equivalent there: the WebUI's analogue is a preview pin
  (`cli/preview_forward_wasm.go:50`), which binds nothing locally, and `-R`
  (dial-back to the viewer's own host) means nothing on a phone. A workspace
  applied in the WebUI would therefore mean something different from the same
  file applied in the TUI.
- **`harness-cli forward` reading a workspace's `forward` lines.** That verb
  takes its specs as arguments; mixing an implicit source in makes "which one
  took effect" unanswerable.
- **Server, runner, and `.bgn`.** Unchanged.

## The file

### Location

Resolution order, first hit wins:

1. `--config <path>` — an explicit path. A missing file here is an error.
2. `HARNESS_CONFIG` — same, an error if the named file is missing.
3. `./.harness/config` — the default. A missing file here is silent: running
   without a workspace is the normal case.

**DECIDED (2026-08-24)** — the default location is the current directory only.
The search does not walk up to parent directories. An operator who runs a client
from somewhere else names the file with `--config`.

**DECIDED (2026-08-24)** — the config is not read at all when
`HARNESS_AUTH_TICKET` is set. That variable is how an in-task agent is
identified; `cliopts.ResolveAuthTicket` requires it and accepts no flag
fallback (`cli/cliopts/cliopts.go:28-41`). The reason is a specific leak path:
`scripts/sandbox/agent-in-podman.sh:385` forwards environment into the container
**by prefix** (`case "$name" in HARNESS_*) CLI+=( --env "$name" ) ;;`), so a
`HARNESS_CONFIG` present in a runner's environment rides into every sandboxed
agent, where that path either does not exist or names a different file. The
observable failure without this rule: an agent's `harness-cli` invocation fails
on a config it was never meant to read, or silently picks up an operator's
connection values.

`.harness/` is added to `.gitignore`. It sits with `harness-data/`, `bin/`,
`.harness-worktrees/` and `.playwright-mcp/` — this repository keeps
machine-local state in gitignored directories at the repository root, and the
values here include a LAN hostname in `server-cid`.

### Grammar

```
# comment; blank lines ignored

[workspace <name>]
key = value

[workspace <name> task <32-hex-task-id>]
key = value
```

A section header is split on whitespace and matched by token, so the binding of
a task's keys to a workspace is written in the header rather than implied by
position in the file.

Keys under `[workspace <name>]`:

| key | value |
| --- | --- |
| `server-cid` | as `--server-cid` |
| `ws-path` | as `--ws-path` |
| `repo` | as `--repo` |
| `grid` | the argument string of the `grid` command, verbatim; empty means the unnarrowed grid |
| `ssh-gateway` | the gateway's listen address; empty means its default bind. An absent key means "do not touch the gateway" |

Keys under `[workspace <name> task <id>]`:

| key | value |
| --- | --- |
| `resume` | `no` (default) \| `continue` \| `fresh` |
| `runner` | `assigned` (default) \| `any` |
| `resume-prompt` | one line of text, verbatim, sent as the resumed session's initial prompt; absent = none. Added by the Amendment (2026-12-14) |
| `forward` | the `-L …` or `-R …` argument of `harness-cli forward`, verbatim; repeatable |

`resume` and `runner` are the two axes of the existing keys: `r`/`R` are
assigned-runner continue/fresh and `u`/`U` are the any-runner pair
(`tui/keys.go:78-81`), so the four combinations of these two values are the four
keys.

Example:

```
# .harness/config

[workspace default]
server-cid = ws:HOSTNAME:8539-*
repo       = /abs/path/to/repo
grid       = --under 3f2a9c...

[workspace default task 3f2a9c...]
resume  = continue
runner  = assigned
forward = -L 3000:127.0.0.1:3000
forward = -R 8080:127.0.0.1:8080
```

**DECIDED (2026-08-24)** — an unknown key, an unknown section header, or a bad
enum value is a parse error, not a skipped line. The observable failure this
prevents: `fowardd = -L 3000:…` establishing nothing while the file looks
correct.

**DECIDED (2026-08-24)** — no PSK key. The secret keeps its two existing homes
(`HARNESS_PSK`, `HARNESS_PSK_FILE`, `cli/psk.go:21-26`) and gains no third.

**DECIDED (2026-08-24)** — line-oriented, not TOML or JSON. `go.mod` has no
TOML or YAML parser and adding a dependency needs the operator's approval; JSON
carries no comments and would force quoting on values like
`-L 3000:127.0.0.1:3000`. The line format also lets `workspace save` replace one
workspace's lines and leave every other line, comment included, byte-identical.

**DECIDED (2026-08-24)** — `forward` and `grid` values are passed to the
existing parsers rather than re-parsed here: `cli.ParseForwardSpec` /
`cli.ParseRemoteForwardSpec` for a forward, `parseGrid` (`tui/cmdline.go:1316`)
for the grid string. The config layer splits the value with `shlex` and hands it
over. One grammar, one parser.

## Applying a workspace

### Trigger

Application runs on `SnapshotMsg` (`tui/client.go:391-401`), because the decision
of what a task needs depends on that task's status, which the snapshot carries.
`SubscribedMsg.Resubscribed` already distinguishes a first join from a rejoin
(`tui/app.go:610-623`), so no new connection-state tracking is needed.

**DECIDED (2026-08-24)** — start, reconnect, and `workspace apply` run the
identical routine, including `resume`. Two facts settle this. A network blip
leaves the task alive, and the resume branch only fires for a terminal task
(`resumeReattachAction`, `tui/taskaction.go:31-57`), so a blip cannot spawn
anything. A server restart leaves the task Failed (`server/server.go:446-448`),
which is precisely when it should come back. Making reconnect the exception
would have skipped the resume in the one case that most needs it.

### Steps

Per task block, in order — but see the Amendment: "in order" was written as if
the steps were sequential, and the TUI's command runner is concurrent.

1. **`resume`** — when `resume` is not `no` and the task is terminal, call
   `DoStartDetachedSession` with `resumeTaskID` set to the block's task id and
   `resumeConversation = (resume == continue)` (`tui/interactive.go:269-283`).
   `runner = assigned` pins the selector to the task's runner; `any` leaves it
   unpinned. This path starts the session and closes its local stream — its own
   comment records that nobody attaches to it — so nothing takes over the
   operator's screen.
2. **`forward`** — start each spec against that task, through the existing
   `DoStartPortForward` / `DoStartRemoteForward` on the long-lived `a.client`
   (`tui/portforward.go:260`, `:285`).

Then once, after every block:

3. **`grid`** — `openGrid(mode, anchor, ids)` from the parsed `grid` value
   (`tui/app.go:2457`). Grid panes attach in `AttachMode_Cowrite`
   (`tui/pane_streamer.go:225`), which the schema defines as non-takeover,
   coexisting with one control and any number of viewers
   (`runner/protocol/message.bgn:954-958`). Opening the grid therefore takes
   control away from no one — not from another client, and not from the
   operator's own WebUI on another device.

There is no attach step and no attach key in the file. Two observable failures
rule one out. A control attach splices the operator's terminal to one session's
PTY, so a workspace naming two tasks would have the second block's attach
replace the first block's handover — the file would describe a state the client
has no way to be in. And `AttachMode_Control` is takeover among controls
(`runner/protocol/message.bgn:954-958`), so an automatic control attach on every
reconnect reclaims a session another client had taken: a phone that picked the
session up during the outage loses it the moment the TUI's network returns.

### Idempotency: apply reconciles, it does not restart

**DECIDED (2026-08-24)** — an apply compares the declared forwards against the
workspace-owned forwards already running and acts only on the difference:

- a declared spec already running as a workspace-owned forward is left alone;
- a declared spec with nothing running is started;
- a workspace-owned forward whose spec is no longer declared is stopped.
  *(Reversed 2026-10-29 by the fifth round's D15: it is now released and left
  running.)*

Not "tear everything down, then re-establish". The intended recovery from a port
conflict is to free the port and run `workspace apply`, and a
teardown-then-rebind would drop the forwards that were working in order to
retry the one that was not — breaking live connections through them, and racing
this client's own closing listener for the port it is about to rebind.

On a reconnect the running set is empty (the connection that held every control
stream is gone), so the same rule reduces to starting all of them.

`PortForwardSession` (`tui/portforward.go:98`) gains a field marking a session as
workspace-owned. It is client-local bookkeeping for reconciliation and is not
reported anywhere: the server-side registry has no notion of a workspace and
inventing one would mean a wire field. Forwards the operator started by hand are
not workspace-owned and are therefore never stopped by an apply.

### Failure

A parse error is reported on stderr and exits 2, before the TUI enters the alt
screen. It is an authoring mistake and is fixed immediately.

Every other failure — a local port already bound, a task no longer present, no
runner available — appends one line to `a.cmdresult` and the apply continues to
the next item. The environment being wrong must not cost the operator the
client. Each line names its subject and what happened, e.g.
`workspace default: -L 3000:127.0.0.1:3000 on 3f2a9c… failed: listen tcp
127.0.0.1:3000: bind: address already in use`, never a bare count.

**DECIDED (2026-08-24)** — one `cli.RunForward` call per declared spec, never
one call with a slice of them. `RunForward` aborts every spec in the call when
any one of them fails to listen (`cli/port_forward.go:215-225`), so a conflict on
3000 would take 8080 down with it. `DoStartPortForward` already passes
`[]cli.ForwardSpec{sp}`, so following it gives per-spec independence.

**DECIDED (2026-08-24)** — a failed forward is not retried automatically. When
the port is held by another program the retries cannot succeed, and
`a.cmdresult` is a 200-line ring that evicts oldest-first, so a retry loop
would push out the error the operator still needs to read. Recovery is: free the
port, run `workspace apply`, which by the reconciliation rule starts only the
missing forward.

**DECIDED (2026-08-24)** — a bind conflict does not fall back to another local
port. `3000` is written because something expects 3000; binding 3001 silently
would leave the operator with a forward that is running and useless.

## Writing a workspace

`workspace save <name>` writes what the client currently has:

- `server-cid`, `ws-path`, `repo` from the live connection.
- `grid` from the open grid's mode, anchor and ids, rendered back into the
  `grid` command's argument grammar.
- One task block per task that currently has workspace-eligible state: the task
  being followed or attached, and every task the registry reports a savable
  forward for.
- `forward` lines from the server-side registry, for those tasks.
- `resume` and `runner` default to `continue` / `assigned` for a saved block, and
  are the two values an operator is expected to hand-edit afterwards.

**DECIDED (2026-08-24)** — one rule, both save paths: write every forward the
registry reports for the task whose `client_endpoint` is `os_socket`, and skip
the `in_process` ones. The property that decides this is a field on the wire,
not a client's private bookkeeping. `PortForwardInfo.client_endpoint`
(`runner/protocol/message.bgn:1757`) separates a forward whose client side is an
OS socket — the listener of a `-L`, the dial of a `-R` — from one that lives
inside a client process: a raw `t` pane, a WebUI preview pin, a `-W` stdio
splice. The schema states that an `in_process` forward's client-side address
pair is empty, which is exactly why no `-L`/`-R` line can describe one.

An earlier draft had the TUI save only the forwards it had started itself,
because the registry also holds forwards other clients established. That was
wrong twice over. There are no other operators on this deployment, so the
forward the ownership rule actually dropped was the operator's own, established
from a `harness-cli forward` in another terminal. And what cannot be written
down is an endpoint kind, not an owner — the ownership rule both dropped
savable forwards and would have kept unsavable ones had a raw pane been the
client's own, which it always is.

**DECIDED (2026-08-24)** — the `-L`/`-R` value is rendered by one function,
`cli.PortForwardConfigSpec(fi) (string, bool)`, used by both save paths and
pinned by a test that feeds its output back through `cli.ParseForwardSpec` /
`cli.ParseRemoteForwardSpec`. The `bool` reports whether the forward is savable
at all, so the `os_socket` test lives with the renderer rather than being
repeated at each call site. The existing `cli.PortForwardSpecString`
(`cli/port_forward_list.go:113`) is NOT that function: it renders
`127.0.0.1:3000 -> 127.0.0.1:3000` for a human reading `forward ls`, and writing
that into a config would produce a line no parser accepts.

**DECIDED (2026-08-24)** — saving replaces only the target workspace's own
lines. Every other line in the file, comments included, is preserved
byte-for-byte. A round-trip test pins parse → render → parse.

The CLI counterpart is `harness-cli workspace save <name> --task <id>`. It reads
the same registry through the same renderer and writes `resume = continue`,
`runner = assigned`. It exists because a workspace has to be authorable from a
machine whose operator is not sitting in the TUI.

Reading the registry rather than a client's own list is also what makes the TUI
save reachable at all from a short-lived process: `harness-cli` holds no
forwards of its own, so a rule phrased in terms of "this client's forwards"
would have had no CLI implementation.

## Surfaces

| surface | verdict |
| --- | --- |
| `harness-tui` flags | `--config`, `--workspace` |
| `harness-cli` global flags | `--config`, `--workspace`; they resolve `server-cid` / `ws-path` / `repo` only |
| `harness-cli workspace` | new verb family: `save`, `ls`, `show` — no `apply`, see below |
| `resume-prompt` key | CLI `save --resume-prompt`: done; TUI apply: done; WebUI: omitted — no file, same reason as the rest (Amendment 2026-12-14) |
| TUI command line | new verb family `workspace`: `save`, `apply`, `detach`, `ls`, `show`, `rm` |
| TUI keybindings | omitted — re-applying is rare and the command line reaches it |
| TUI popups / pickers | n/a — no new modal |
| WebUI controls / command input / wasm bridge | omitted — see Scope |
| server / runner / `.bgn` / WAL | n/a — no wire or server-state change |

**DECIDED (2026-08-24)** — `harness-cli` reads only `server-cid`, `ws-path` and
`repo` from a workspace. `grid` and the per-task `resume` / `runner` /
`forward` are read by the TUI's apply routine alone. This is a difference in
which consumer reads which key, not an option accepted and dropped: no
`harness-cli` subcommand advertises a flag whose value the workspace silently
overrides.

**DECIDED (2026-08-24)** — there is no `harness-cli workspace apply`. A forward
lives exactly as long as the client holding its control stream, so a
short-lived CLI process could only establish one by staying in the foreground
for its lifetime — which is what `harness-cli forward` already is. An apply
whose forwards vanish on exit would not be the same operation the TUI's apply
performs, and giving one verb two lifetimes across two surfaces is how "which
one took effect" becomes unanswerable. The observable gap this leaves: a
headless machine with no TUI cannot restore a workspace's forwards. If that
turns out to matter, the answer is a foreground `harness-cli workspace up` that
holds them and says so in its name, not an `apply` that quietly differs.

The word **workspace** is used rather than *profile* because *profile* already
names an agent preset in this repository — the `--agent` flag's help text is
"agent profile name" (`cmd/harness-cli/main.go:124`), the WAL field is
`agent_profile` (`server/wal.go`), and `scripts/agent_presets.py` holds
`KNOWN_AGENT_PRESETS`. `grep -rn workspace --include=*.go .` returns no hits.

## Tests

- Parse → render → parse round-trips, including a file with comments and two
  workspaces, where saving one leaves the other's lines byte-identical.
- An unknown key, an unknown header and a bad enum each produce an error naming
  the line.
- With `HARNESS_AUTH_TICKET` set, a config present in cwd is not read.
- A `forward` value reaches `cli.ParseForwardSpec` and a `grid` value reaches
  `parseGrid` — asserted by feeding a spec only those parsers accept.
- `resume`/`runner` map to the four `r`/`R`/`u`/`U` combinations.
- Reconciliation: a second apply leaves an already-running workspace-owned
  forward untouched, starts one whose first attempt failed, stops one whose spec
  was removed from the file, and does not touch a hand-started forward.
- A spec that fails to listen does not prevent the remaining specs, the resume
  step, or the grid step from running.
- A save writes an `os_socket` forward, skips an `in_process` one, and every
  value it writes parses back through the parser that owns that value's grammar.

## Consequences the operator should expect

- **A session ended on purpose comes back.** Typing `exit` in a session exits 0,
  which `TaskStore.Finish` maps to Succeeded (`server/taskstore.go:542`), and the
  next apply resumes it. Distinguishing "ended deliberately" from "died" was
  considered and rejected: `Finish` deliberately overwrites a Cancelled status
  with what the agent actually did (`runner/session.go:893-899`), so the status
  cannot carry that distinction. The rule is instead that a workspace declares
  the task should be alive and every apply reconciles toward it. The remedies are
  `resume = no` or removing the task block.
- **Two clients applying the same workspace both bind the local ports.** The
  second one's `-L` fails to bind and says so per line. Nothing prevents this;
  local ports are a property of the machine, not of the workspace.
- **A save can capture a forward another process on the same machine is
  holding.** The registry is the source, so a `harness-cli forward -L 3000:…`
  running in another terminal is written into the file; the next apply then
  tries to bind 3000 while that process still holds it, and reports the ordinary
  bind conflict. This is the price of reading the registry, and the alternative
  — saving only what the saving client itself started — costs more: it silently
  drops the operator's own CLI-established forwards and has no implementation at
  all in `harness-cli`, which holds none. The remedy is the same as any other
  conflict: stop the other forward, or delete the line.

## Amendment (2026-08-24, after the first end-to-end run)

Two defects that no unit test could have shown, both found by driving a real
TUI against a dummy harness and restarting the server under it. Each is a place
where the "Steps" section above described an ORDER the implementation had no way
to keep.

**1. The steps are not sequential, and one pair has to be.** The TUI issues work
as `tea.Cmd`s and `tea.Batch` runs them CONCURRENTLY. A forward issued in the
same pass as the resume that brings its task back therefore races that resume
and loses: the live run printed `forward: register 127.0.0.1:34990: forward: no
such task (id unknown or task not running)`.

**DECIDED** — a task being resumed gets no forwards in that pass. The
`SessionStartedMsg` that reports the resume re-arms the apply, and the snapshot
that follows starts them with the task alive. It terminates because the task is
then not in a terminal state, so the next pass resumes nothing. Only a task the
installed workspace names re-arms, so an operator's own `session new -d` does
not trigger an apply.

**2. The reconnect wins a race the feature depends on losing.** After a server
restart the client reconnects before the RUNNER does, so the apply runs against
a server that has no runner yet: `interactive no_runner_for_repo: no idle runner
for repo ""`. The apply is one pass per subscribe, so nothing retried, and the
case this design exists for — a server restart leaves the task Failed, bring it
back — failed by default.

**DECIDED** — a failed workspace resume arms ONE re-apply for the next runner
event. Armed by a failure, never standing: re-applying on every runner event
would reopen the grid overlay under the operator. The measured gap was about ten
seconds.

**3. An apply with nothing to do now says so.** Reconciling to a no-op is the
healthy steady state and the expected answer to a `workspace apply` typed after
fixing a conflict that turned out not to need fixing; silence read as a command
that had not run.

## Amendment (2026-08-24, second round) — a save asks instead of inferring

The first implementation recorded "the task the logs pane is following, plus any
task with a forward". With four Detached sessions open it wrote ONE block, and
nothing in its report said why. The operator's question was 「1タスクしかsaveさ
れないしそれが選ばれた基準も?」 and both halves were fair: the followed task is
whatever row Enter was last pressed on, and a Detached session with no forward —
the exact thing `resume` exists for — qualified under neither clause.

Widening the rule to "every live session" was the obvious repair and is still
wrong, for a reason the operator named next: 「いくつもdetachしてても再開時に確実
にやりたいのは違うって場合もある」. **"Detached right now" and "what I want brought
back" are different sets, and only one of them is knowable from the server.** A
better guess is still a guess.

**DECIDED (2026-08-24)** — `workspace save <name>` opens a picker. It lists every
live interactive session, every task the named workspace already declares
(listed even when it is no longer running, so dropping one is a decision rather
than a consequence of it being down at that moment), and any task that only has
a forward. Per row: include/exclude, and the `resume` / `runner` values cycled in
place. `--all` keeps the non-interactive form.

`resume` and `runner` are cycled rather than typed for item 34a's reason — both
are small closed enums, so the surface should offer their states. It also removes
the last routine reason to hand-edit the file, which was the other half of the
report: 「そもそも編集しづらい」.

**DECIDED (2026-08-24)** — a save MERGES rather than replaces. Two defects made
this necessary, both demonstrated before the fix: writing one task's block
deleted every sibling block in that workspace, and every save reset `resume` /
`runner` to the defaults — the two values this spec's own text calls the ones an
operator hand-edits. `workspace.Merge` replaces the `forward` lines of a task the
save OBSERVED, keeps every other block verbatim, and never overwrites an existing
block's policy. The picker's listed set is what counts as observed, so an
unticked row drops its block while a task the picker never listed survives.

**DECIDED (2026-08-24)** — `harness-cli workspace save`'s `--task` is optional.
It was required, which is why the CLI wrote one block; `cli.PortForwardList` with
an empty filter returns every forward, so the bare form records the same set the
TUI would. `--task` narrows it, and is the only way to clear a task's forwards
from the CLI, since the registry reports presence and never absence.

## Amendment (2026-08-24, third round) — three things the file could say and the tools could not

Asked what else was only reachable by hand-editing, three answers, all defects
of the same shape: state the file can hold that no verb could produce.

**1. The grid could never be saved at all.** The save recorded it only when
`a.grid.IsOpen()`, and the grid is a full-screen overlay that intercepts every
key (`tui/app.go:1270` returns unconditionally), so the command line is
unreachable while it is up and the gate was ALWAYS false by the time a save ran.
Dead code from the operator's side, not merely a missed case.

**DECIDED** — the App records the grid selection at `openGrid`, the one entry
point, and keeps it after the overlay closes. The picker carries a grid row
cycling **keep / this session's selection / none**, so the value is visible and
both settable and removable. `none` is a real state, so the merge is told not to
carry the file's old value forward when the row was decided.

**2. Forwards were real-time only.** The picker showed a task's forwards but had
no way to add one: the list came from the registry, so "record `-L 3000` for
next time" required the forward to be running now — impossible for a task that
is not.

**DECIDED** — `f` on a picker row edits that task's `forward` lines, pre-filled
with what it currently holds. Every value goes through
`workspace.ParseForwardValue`, so the picker cannot write a spec the command line
would reject, and a rejected edit leaves the row as it was rather than
half-written.

**3. There was no way to delete a workspace.** `save` / `apply` / `ls` / `show`
could create and rewrite one but never drop it, so removing a workspace meant
opening an editor — the thing these verbs exist to avoid.

**DECIDED** — `workspace rm <name>` on both surfaces, backed by `File.Remove`,
which deletes that workspace's line span and nothing else: other workspaces and
every comment survive, the same rule `Set` follows. In the TUI, removing the
INSTALLED workspace also uninstalls it — leaving it installed would keep
re-applying something the file no longer describes, and the next reconnect would
look like the delete had not happened.

## Amendment (2026-08-29, fourth round) — the gateway is workspace state, and an install can be taken back

Two gaps, raised together by the operator, and the second is the older one.

**1. `ssh-gateway` joins the workspace-level keys.**

The ssh-gateway design listed workspace config as **Intentionally omitted**, on
the grounds that "a gateway is not per-task and has one address, and `--listen`
in the alias the operator already wrote is the same information". The first half
is true and is why this is a workspace-level key rather than a task one. The
second half does not hold: `--listen` lives in the operator's `~/.ssh/config` on
the CLIENT side and says where to CONNECT; nothing on the harness side says the
listener should exist. A workspace restores forwards on reconnect and left the
door they arrive through to be started by hand every time — the same asymmetry
`grid` was fixed for in the third round.

**DECIDED** — `ssh-gateway = <addr>` under `[workspace <name>]`, with the same
presence/emptiness split `grid` needs: an absent key means "do not touch the
gateway", `ssh-gateway =` means "bind wherever the gateway defaults to", and the
empty string is therefore an instruction rather than the absence of one. The
picker gains a row cycling **keep / running now / none**, on `s`, beside the
grid row and by its rules — including that `set` is not offered when no gateway
is running.

**DECIDED** — apply RECONCILES the gateway, as it does forwards: absent key →
nothing; declared and none running → start; declared and running elsewhere →
stop, then start; declared and already there → nothing. The stop-then-start
cannot be one batch. `Cancel()` only signals, and the listener holds its port
until the serve goroutine returns and sends `SSHGatewayStoppedMsg`, so a start
issued beside the stop would race it for the port and lose. The restart is
parked and fired by that handler — the same deferral the first amendment
introduced for a resuming task's forwards, arrived at for the same reason.

**DECIDED** — `cli/workspace` does NOT import `cli/sshgw`. That package is
`//go:build !js` and this one compiles for `js/wasm`, so the import would break
the wasm build. The config therefore holds the address as a string and validates
only that it is well formed (`net.SplitHostPort` plus a numeric port); the
default-bind resolution and the loopback / authorized-keys refusal stay in the
layers that can see `sshgw`. What a config can check is the shape; what only the
runtime can check stays at runtime.

**2. `workspace detach` — an installed workspace can be uninstalled.**

`apply` installed a workspace and nothing took it back off. Once installed it
re-applied on every reconnect, and the only exit was `workspace rm`, which
uninstalls as a SIDE EFFECT of deleting the file's block (third round) — so
"stop doing this to me" and "delete what I wrote down" were the same keystroke.

**DECIDED** — `workspace detach` clears the install and stops there: forwards,
sessions and the gateway keep running. Detach's job is to stop MANAGING. An
operator typing it after a reconnect-triggered apply should not lose the tunnels
they are working through, and tearing down by default would make the safe verb
the dangerous one.

**DECIDED** — `workspace detach --stop` also stops what the workspace started:
the forwards marked workspace-owned (that flag is the whole selector — a forward
the operator started by hand is not this workspace's to stop) and the gateway,
but only if the workspace DECLARED one.

**DECIDED** — sessions are never touched, by either form, and the result line
says so rather than leaving it to be discovered. A resume has no inverse: the
session exists, and ending it is a different and much larger action than undoing
an apply. Detach takes no workspace name for the same reason `rm` requires one —
there is only ever one installed workspace, and accepting a name would invite
`detach other` to read as "detach that one instead of mine".

### What the end-to-end run confirmed

With `.harness/config` supplying the connection and `bin/harness-tui --workspace
default` given no `--server-cid`: the task was resumed detached (`ls` showed
`Detached`, `resumed_by=tui`, `cowrite=0 viewer=0` — nothing attached) and its
forward appeared in `forward ls`. Restarting the target server and waiting
produced, in the TUI's own result pane, the failed resume, the retry after the
runner returned, and then the forward — with a new origin CID, so it was
re-established rather than a survivor. Occupying one declared port left the
other forward running and the resume unaffected, one line naming the port and
`bind: address already in use`. Freeing it and running `workspace apply` started
only the missing forward; the working one kept its forward id, so its
connections were never broken.

## Amendment (2026-10-29, fifth round) — keeping one forward is one keystroke, and the picker writes what it shows

### Problem

The operator's routine edit is "this forward should come back next time", or
the reverse. The only way to say it is `workspace save <name>`, which opens the
picker over every live session, every declared task and up to the resumable
tail, and rewrites the whole workspace. Saving one forward costs a review of the
entire workspace, so in practice it is not done and the forward is re-typed
after every restart (operator, 2026-10-29).

When the picker IS used, five defects make the file differ from what the screen
showed, and the operator ends up hand-editing it anyway:

1. **A declared task's `resume` / `runner` cycled in the picker is not
   written.** `workspace.Merge` starts every existing block from `merged := old`
   (`cli/workspace/save.go:161-172`) and never overwrites its policy — the
   second-round rule, written for the CLI save that has no picker. Reproduced
   by calling `Merge` with the picker's inputs: existing A and B both
   `continue / assigned`; observed = {A, B}; observed tasks = [A as `fresh /
   any`] (B unticked). Output: A `continue / assigned`, B still present. The
   operator saw this as "set fresh, came back as continue".
2. **An unticked declared row is not dropped.** Same input, same output: B's
   block survives with its forwards cleared. The second round DECIDED that an
   unticked row drops its block, and the save's result line counts it as
   `dropped` (`tui/workspace.go:576`); `Merge` has no branch that removes an
   existing block.
3. **A row's forwards are the running ones, not the declared ones.**
   `WorkspacePickerModel.Open` seeds `Forwards: forwards[idHex]`
   (`tui/workspacepicker.go:176`), and `forwards` is the registry snapshot
   (`tui/workspace.go:385-395`). A declared forward that is not running at the
   moment of the save is absent from the row, and because the row is observed,
   the save deletes it from the file.
4. **The TUI reads the file once.** `a.workspaceFile` is assigned in `tui.New`
   (`tui/app.go:357`) and otherwise only when it was nil (`tui/workspace.go:546`).
   `apply`, `show`, `ls`, `save` and `rm` all read that copy, so a hand edit made
   after start is invisible until restart, and the next TUI write overwrites it
   with the stale copy.

5. **A forward is compared by its spelling.** `planForwards` compares a
   declared value to a running session by STRING
   (`tui/workspace_reconcile.go:15-18`, `:56`). A session's `Spec` is the value
   it was started from; a value written from the registry is the expanded form
   `PortForwardConfigSpec` renders (`-L 127.0.0.1:3000:127.0.0.1:3000`,
   `cli/port_forward_list.go:436`). The two meet today: a short form (`-L
   3000`, hand-written or typed into the picker's `f` editor, which stores it
   verbatim, `tui/workspacepicker.go:431-437`) is applied as a session with that
   `Spec`; a later picker save re-seeds the row from the registry and writes the
   long form; the next `workspace apply` then stops the `3000` session and
   starts the long form in the same pass, racing the stop for the port and
   breaking the connections through it. Read from the code, not reproduced. The
   keep action below would add a second way in (adopting a hand-started `3000`).

### Decisions

This round records who decided what in a table, as the specs written after
2026-08-25 do; the earlier rounds' bare `DECIDED` marks predate that and are
left as written. `this spec` means the author (Claude) chose it, and a reader
should not take it as the operator's.

| # | Decision | Decided by |
| --- | --- | --- |
| D0 | Scope: a one-step way to keep / drop a single forward where forwards are started and listed, plus fixing the picker so it writes what it shows. The picker stays, for bulk edits | operator (agreed to the proposal, 2026-10-29) |
| D1 | `w` in the forwards pane keeps / un-keeps the selected row; keep adopts the local session, un-keep releases it and stops nothing | this spec |
| D2 | A `ws` column, computed from the file | this spec |
| D3 | Tab in the start modal; written once the forward registers, rendered from the parsed spec; port 0 refused | this spec |
| D4 | `workspace forward add/rm <name> <task-id> -L/-R …`, file only, name required; adoption only when `<name>` is installed | this spec (`-L` / `-R` as flags after the builder check found the positional form unparsable) |
| D5 | One `ForwardIdentity` for every comparison | this spec |
| D6 | A hand-started session satisfies a declaration without being adopted | this spec, after the builder check |
| D7 | `Merge` takes `MergeDecisions`; the picker passes all three sets | this spec (repairs the operator-reported "set fresh, came back as continue") |
| D8 | CLI save and `save --all` add forwards and never remove one — reverses round two | this spec |
| D9 | Picker rows start from the file; running-but-undeclared shown as `+N running, not kept` | this spec |
| D10 | The TUI re-reads (and validates) the file at every workspace operation | this spec |
| D11 | A picker save refuses when its target block changed on disk | this spec, after the builder check |
| D12 | Comments inside a workspace's span are not preserved by any write | operator (2026-10-29) |
| D13 | Installing several workspaces at once: deferred | this spec — the operator raised the need and did not rule it out |
| D14 | Moving a forward between tasks in one step: not built | this spec |
| D15 | An apply RELEASES a workspace-owned forward the file no longer declares — it keeps running and stops being the workspace's — instead of stopping it. Reverses the first round's "a workspace-owned forward whose spec is no longer declared is stopped" | operator (2026-10-29, chose this over documenting the stop or dropping adoption) |

### Keeping and un-keeping one forward

**D1** — the TUI's forwards pane (`f`, `ForwardsModal`) gains `w`: on the
selected row it toggles whether that forward is declared in the INSTALLED
workspace. `w` is free in this pane (`tui/keys.go` `modalKeys`: `x`, `t`, `r`,
Esc) and does not collide with the viewport scroll set the keymap comment
forbids.

- **Keep** — the value written is `cli.PortForwardConfigSpec(fi)` for the row,
  so it is the same string a save would write. A row for which that returns
  `ok == false` (an in-process forward, an ip link) is refused with one line
  naming why; nothing is written. The value is appended to the
  `[workspace <installed> task <row's task>]` block; when that block does not
  exist it is created with `resume = continue`, `runner = assigned`, the values
  a save gives a first-time block. A value already declared (compared by
  forward identity, below) is a no-op reported as such.
- **Adopt** — a session in `a.activeForwards` with the row's task and forward
  identity gets `FromWorkspace` set, which makes it one of the forwards
  `workspace detach --stop` stops. (This first said adoption was what kept the
  next apply from binding it a second time; D6 made a hand-started session
  satisfy a declaration on its own, so that reason no longer holds.) When no local session matches, the forward
  belongs to another process (a `harness-cli forward` in another terminal); it
  is written anyway and the result line says the next apply in this TUI will try
  to bind it too — the existing "a save can capture a forward another process
  is holding" consequence, now stated at the moment it is created.
- **Un-keep** — the matching value is removed from the block. The block itself
  stays, even with no forwards left: its `resume` / `runner` are a separate
  statement about the task. A matching local session has `FromWorkspace`
  CLEARED. Un-keeping means "do not bring this back"; stopping it now is `x`.
  The next apply would release it anyway (D15); clearing it here makes the
  release immediate, so `detach --stop` no longer counts it either.

**D15** — reconciliation releases instead of stopping. A workspace-owned session
whose identity the file no longer declares has `FromWorkspace` cleared and
keeps running; the apply prints `workspace <ws>: -L <spec> on <task> no longer
declared; left running (x stops it)`, and counts it as work done, so the same
pass does not also print "already reconciled". The fact that moved it: a
CLI `workspace forward rm` cannot reach the TUI's `FromWorkspace`, so under
the first round's rule the same file edit stopped a forward or did not
depending on which process made it — and the TUI's next apply, which a
reconnect or a resume re-arms without anything being typed, cut a live tunnel
some time after a command documented as stopping nothing. Removing a
declaration now means one thing everywhere: do not bring it back. Stopping is
`x`, `forward kill`, or `workspace detach --stop` for everything the workspace
still owns. What this gives up: editing the file is no longer a way to make
the TUI tear a forward down.
- **No workspace installed** — `w` is refused with a line naming `workspace
  apply <name>`. Not a prompt for a name: creating a workspace is `workspace
  save`, and a pane key that sometimes opens a text input is a second modal
  grammar inside this one.

**D2** — the pane shows which rows are declared. A `ws` column, always
present (a column set that varies has to be swapped with its rows in one step —
the reason the `udp` column is unconditional, `tui/portforward.go:507-513`):
`kept` when the row's `(task, forward identity)` is declared in the installed
workspace, `-` when it is not, empty when no workspace is installed or the row
is not savable (an existence gate: the question does not apply, so there is no
answer to print). This is computed from the FILE, not from `FromWorkspace`,
which is client-local bookkeeping and was never shown anywhere — and "will this
come back" is a property of the file. The file is re-read for it when the pane
opens, on `r`, and after every `w`. `w` decides keep vs un-keep from its own
re-read, not from the column, and its result line names which one it did, so a
hand edit landing between the two cannot invert the action silently.

**D3** — the start modal (`p` / `b`, `PortForwardModal`) gains Tab to
toggle a `keep in workspace <installed>` line, default off. Tab because every
printable key belongs to the spec input, `inPortForwardModal` switches on
`msg.Type` before the input sees the key, and no suggestion list is configured
on that input, so its own Tab binding does nothing. The line is not shown in
link mode (`L`): an ip link is not savable. With no workspace installed the line
reads `(no workspace installed)` and Tab does nothing. The value is written
only once the forward is REGISTERED — on `PortForwardRegisteredMsg` for `-L`,
on `PortForwardStartedMsg` (which already carries the forward id) for `-R` — so
a typo or a bind failure never reaches the file. It is written by the same
routine as `w`. The value is rendered from the PARSED spec through
`cli.PortForwardConfigSpec` — the function a save uses — so the file never holds
the typed short form, and no registry round trip is needed. A local port of `0`
is refused for keeping (the port is chosen at bind time, so the declaration
would name a different port on every apply).

**D4** — the command-line form is `workspace forward add <name>
<task-id> -L <spec> [-R <spec>] …` and `workspace forward rm <name> <task-id>
-L <spec> …`, on CLI and TUI. `-L` / `-R` are repeatable FLAGS taking the same
spec `harness-cli forward` takes, not a quoted positional: the verb parser runs
`ParsePermuted` for a verb without `Trailing` (`cli/verb/build.go:98-100`), and
a positional token `"-L 3000"` would be read as an undefined flag. Each one is
written as `-L <spec>` / `-R <spec>` and goes through
`workspace.ParseForwardValue`. `<task-id>` is the full 32-hex id (`ArgTaskID`).
It edits the file only — no forward is started or stopped, on either surface —
so the CLI has a full implementation, which `w` alone would not give it. The
name is required on both surfaces, as `rm`'s is: a file edit should not depend
on which workspace this TUI happens to have installed.

- A `<name>` not in the file is refused, naming `workspace save <name>`: the
  workspace-level keys (`server-cid`, `repo`) are what a save records, and a
  header-only workspace created here would apply against whatever connection
  the client happened to have. A missing task block is created with `resume =
  continue`, `runner = assigned`, as keep does.
- The TUI form adopts / releases a matching local session as `w` does ONLY when
  `<name>` is the installed workspace. `FromWorkspace` names no workspace, and
  `planForwards` reconciles against the installed one: adopting for another
  workspace would get the forward stopped by the next apply, and releasing for
  another would let the installed one bind a duplicate.

### Forward identity

**D5** — one function in `cli/workspace`, `ForwardIdentity(value string)
(ForwardKey, error)`, parses a `forward` value through `ParseForwardValue` and
returns the direction plus the parsed spec's fields (bind address, bind port,
target host, target port, protocol). Two values are the same forward iff their
keys are equal. Every comparison of a declared value against anything uses it:
`planForwards` (replacing the string `forwardKey`), the `ws` column, keep's
duplicate check, un-keep's match, and `workspace forward rm`. A session's typed
`Spec` is turned into a value by prefixing its direction's flag, then compared
the same way. `3000`, `127.0.0.1:3000:127.0.0.1:3000` and the rendered long form
are therefore one forward.

**D6** — apply treats a local session this TUI started by hand as
SATISFYING a declared value with the same identity: it starts nothing for it,
and does not adopt it. Without this, a value declared by hand or by the CLI's
file-only `workspace forward add` beside a running hand-started forward makes
every apply bind a second copy and print a bind conflict. Not adopting keeps
the first round's rule that a hand-started forward is never stopped by an
apply; the cost is that a later un-declare leaves it running, which is what
"hand-started" already means. Adoption stays an explicit act (`w`, Tab, the TUI
`forward add`).

### The picker writes what it shows

**D7** — `Merge` takes the caller's decisions explicitly instead of
inferring them from "observed":

- a set of task ids whose block is DROPPED — the picker passes its unticked
  listed rows; the CLI save and `--all` pass none;
- a set of task ids whose `resume` / `runner` the caller DECIDED — the picker
  passes every ticked row, so a cycled value is written; the CLI save and
  `--all` pass none, so the second-round rule (a save never resets hand-edited
  policy) still holds where it was written for.

For the picker, an observed task's `forward` lines are replaced by what the row
holds, which now starts from the file (below).

**D8 — reverses the second round's "`--task` … is the only way to clear a
task's forwards from the CLI"** — `harness-cli workspace save` and the TUI's
`workspace save --all` no longer replace a declared task's forwards with the
registry's: they ADD running, savable forwards that are not yet declared
(compared by forward identity) and remove nothing. The fact that moved it: this
round makes "will this come back" a property of the file, and a registry-driven
replace erases a forward kept with `w` the first time a save runs while that
forward is down. Clearing is now `workspace forward rm` or the picker.

**D9** — a picker row's forwards start from the FILE. A declared task's
row is seeded with its declared `forward` values; a task not yet declared is
seeded from the registry as today, since that row is an offer to add it. A
declared row whose task has running, savable forwards that are not declared
shows `+N running, not kept` beside its count, so the difference is visible; the
picker does not add them. Adding a running forward is `w` in the forwards pane.

### The file is read at each use

**D10** — every TUI workspace operation re-reads `.harness/config` from the
path the TUI resolved at start before acting: `ls`, `show`, `apply`, `save`
(before opening the picker AND again before writing), `rm`, `w`, the start
modal's keep, and `workspace forward add/rm`. A parse failure — or the
installed workspace failing `Validate`, since `Parse` keeps `forward` values
verbatim — refuses that one operation with the error and leaves both the file
and the installed workspace untouched. (Without the validation a typo'd
`forward` line was installed, and the next apply stopped the forward it
replaced and started nothing — found in review, fixed in 0d59a68a.) It does
not exit the TUI (the start-up parse error stays fatal, before the alt screen). After a successful re-read the installed
workspace is replaced by the file's version of the same name, so `apply`
applies what the file says now. The installed workspace having been removed
from the file by hand uninstalls it, by the third round's rule for `rm`.

**D11** — the picker's save refuses when its target workspace changed on
disk while the picker was open: the rendered block from the read that opened
the picker is compared with the one from the read before writing, and a
difference aborts the write with a line saying to reopen `workspace save
<name>`. The picker's rows were built from the first read and every ticked row
is now a decision, so writing anyway would silently revert whatever landed in
between (a CLI `workspace forward add`, a hand edit) and resurrect a block
deleted meanwhile. Other workspaces are unaffected either way, since `Set`
replaces only the target's span.

**D12** (operator, 2026-10-29) — every write, including a single `w`, goes
through `Merge` + `File.Set`, which re-renders the target workspace's whole span
(`cli/workspace/save.go:20-52`). A comment or hand alignment INSIDE that span is
therefore lost on each write; lines outside it, other workspaces' included,
stay byte-identical as before. A line-level editor that keeps in-block comments
was the alternative and is not built. The writes are now far more frequent than
a save, which is what made this worth deciding.

### Out of scope

- **Installing several workspaces at once (D13).** Raised by the operator: two
  workspaces, one applied by hand after each restart. Its cause on this
  deployment was a workspace kept only because its task is the ssh-gateway
  `User` the operator's VS Code Remote-SSH connects through; anchoring that on a
  shell session and editing the workspace removes the need. Not decided by the
  operator as a non-goal — deferred until the editing above exists and the need
  is re-examined.
- **Moving a forward between tasks in one step (D14).** Un-keep on one row and
  `workspace forward add` (or keep after starting it on the other task) cover
  it; it is not a routine operation.
- **WebUI.** Unchanged, for the Scope section's reason: a browser has no file.

### Surfaces

| surface | verdict |
| --- | --- |
| TUI forwards pane (`f`) | `w` keep / un-keep; `ws` column; footer names `w` |
| TUI start modal (`p` / `b`) | Tab toggles keep; not in link mode |
| TUI command line | `workspace forward add/rm <name> <task-id> -L <spec> [-R <spec>] …` |
| `harness-cli` | `workspace forward add/rm <name> <task-id> -L <spec> [-R <spec>] …` (file only) |
| TUI workspace picker | writes shown policy, drops unticked, seeds forwards from file |
| `harness-cli workspace save`, TUI `save --all` | no drop set, no policy set; forwards are added, never removed |
| WebUI / wasm | n/a — see Scope |
| server / runner / `.bgn` | n/a — no wire change |

### Tests

- `Merge` with the reproduction input above: A written `fresh / any`, B removed.
  The same input with empty drop and policy sets (the CLI save) keeps A's and
  B's policy, and B's declared forward survives although it is not running.
- An apply over a workspace-owned forward the file no longer declares releases
  it: not cancelled, `FromWorkspace` false, "left running" reported (D15).
- A hand edit whose `forward` value fails `Validate` refuses the operation and
  leaves the installed workspace as it was (D10).
- A picker save after the target block changed on disk is refused and the file
  is unchanged.
- An apply with a hand-started local session matching a declared value starts
  nothing and leaves `FromWorkspace` false.
- TUI `workspace forward add <other> …` with `default` installed changes no
  session's `FromWorkspace`.
- Picker `Open` with a declared task whose forward is not running: the row holds
  the declared value, and committing unchanged leaves the file's forward lines
  byte-identical.
- `ForwardIdentity`: `-L 3000`, `-L 127.0.0.1:3000:127.0.0.1:3000` and the
  `PortForwardConfigSpec` rendering of that forward are equal; `-L 3000` and
  `-R 3000` are not; `/udp` and `/tcp` are not.
- `planForwards` with a workspace-owned session typed as `3000` and a declared
  long form: no Stop, no Start.
- Keep on a row matching a local session sets `FromWorkspace`; un-keep clears
  it, and a following `planForwards` stops nothing.
- Keep on an in-process row and on a link row writes nothing.
- A hand edit made after `tui.New` is what `workspace show` prints and what
  `workspace apply` applies, and a following TUI save preserves it.
- `workspace forward add/rm` through the CLI's argv, in the spelling the help
  prints (Pitfall 13): the file changes, nothing else does.

## Amendment (2026-12-14) — a resume can carry a note

### Problem

An apply brings a terminal task back with `DoResumeSessionDetached`. A resumed
LLM agent returns with its conversation and then sits at its input prompt until a
person types "continue". After a runner or server restart that person has to be
at the keyboard for every task the workspace resumes, which is the manual step a
workspace exists to remove.

### Decisions

| # | Decision | Decided by |
| --- | --- | --- |
| N0 | Scope: after a resume, send the agent a note; never to a `bash` / `cmd` profile; workspace apply only; the WebUI is not included | operator (2026-12-14) |
| N1 | The note is the per-task key `resume-prompt` in `[workspace <name> task <id>]`: one line, verbatim, non-empty, at most `protocol.PromptMax` bytes, no control character (a bad value is a parse error, like every other bad value here) | proposed, not operator-decided |
| N2 | The key is opt-in: absent means the resume carries no prompt, exactly as before | proposed, not operator-decided |
| N3 | An apply that resumes a task (`resume` is not `no`) passes the text as `cli.SessionOpts.Prompt`, the field `session new --resume ID --prompt TEXT` sets. The runner puts it into the profile's `{prompt}` argv token | proposed, not operator-decided (the mechanism is the one the operator named) |
| N4 | When the task's recorded end message has the `prompt_unsupported` code, the next resume of it carries no prompt, and the result line says the task came back without the note and why. See "What the refusal looks like to the client" | proposed, not operator-decided |
| N5 | `workspace save` keeps an existing `resume-prompt` on every block that remains (`Merge` never takes it from the observed side); `workspace save --resume-prompt TEXT` sets it on a block written for the first time; the TUI picker has no text column. *(First and last clauses reversed for the picker by the third 2026-12-14 amendment: `p` edits it and `Merge` takes it under `Policy`.)* | proposed, not operator-decided |

Recommended note text, as an example of what to put in the key:

```
resume-prompt = The runner was restarted and your process was replaced; your conversation is restored. Before repeating any step that was in flight, check the state on disk (git status, the files you were editing). If your last turn had finished, wait for instructions instead.
```

### Safety rule and its mechanism

The text must never reach a shell. The mechanism is the runner's own refusal, not
a list of agent names in the client: a profile whose interactive / resume argv
template has no `{prompt}` token — `bash` and `cmd` in
`scripts/agent_presets.py` have `{args}` only — cannot take a prompt, and the
runner refuses the open (`errPromptUnsupported`, `buildInteractiveArgs`,
`runner/agent_command.go`; reported by `runner/session.go` as
`prompt_unsupported: profile … has no {prompt} in its interactive template`).
The prompt is only ever a value substituted into that token, so a profile without
the token has nowhere to put it: nothing is typed into a PTY.

### What the refusal looks like to the client

The open request succeeds and returns a task id; the runner then ends the task
with `TaskFinished(-1, "prompt_unsupported: …")`, which the server records as the
task's `ErrorMessage` (`TaskInfo.ErrorMessage`, `end_reason` stays the generic
`failed`; `harness-cli ls` prints it as `err=`). There is no
`OpenInteractiveStatus` for it and no `.bgn` change is made. The runner writes the
code with `protocol.PromptUnsupportedCode` (`runner/protocol/prompt.go`, used at
the three `refuse` sites in `runner/session.go`), and the TUI recognises it by
that constant plus `:` as a prefix of `TaskInfo.ErrorMessage`
(`workspacePromptRefused`, `tui/interactive.go`) — the "code: detail" form the
other recorded reasons (`runner_disconnected`, `hold_expired`, `server_restart`)
share.

The rule (N4): an apply resumes a terminal task with its `resume-prompt` unless
that task's recorded message has the `prompt_unsupported` code, in which case it
resumes plainly and the result line reads `<task8>: resumed without its
resume-prompt (the profile takes no prompt)`. A task that failed for any other
reason is unaffected and gets the prompt.

For a `bash` / `cmd` task with the key the sequence is therefore: first resume
with the prompt, the runner refuses (no text reaches a shell), the task shows
`Failed` once; the apply that the `SessionStartedMsg` re-arm triggers sees
`prompt_unsupported` and resumes it plainly, and it comes back without the text.
It does not loop: after the plain resume the task is live, not terminal. What the
operator sees is one `Failed` flash and one extra resume per such task, once per
time the task needs bringing back. Cost accepted: the plain resume is a second
open, and an agent task that for some other reason ends with this code would also
lose the note; no such path exists today.

### Surfaces

| surface | verdict |
| --- | --- |
| `.harness/config` | `resume-prompt` key, parsed and rendered by `cli/workspace` |
| TUI apply (start, reconnect, `workspace apply`) | passes the key as the resume's initial prompt; the result line says `with its resume-prompt`, or `resumed without its resume-prompt` after a `prompt_unsupported` refusal |
| `harness-cli workspace save` | `--resume-prompt TEXT`, first-time blocks only, like `--resume` / `--runner` |
| `harness-cli workspace show`, TUI `workspace show` | print the key (they render the same block a save writes) |
| TUI `workspace save` (picker) | keeps an existing key; no way to type one, because the picker has no text column. *(Superseded: `p` edits it — third 2026-12-14 amendment.)* |
| TUI cmdline `workspace save` | one `VerbSpec` row; the flag is declared `CmdlineSurfaces: CLI` for the picker's reason. *(Still CLI-only; the reason is restated in the third 2026-12-14 amendment.)* |
| WebUI / wasm | omitted — no file, same reason as the rest of this spec |
| server / runner / `.bgn` | n/a — no wire change; the open path already carries a prompt |

### Tests

- `resume-prompt` parses verbatim (an `=` or `#` inside the text survives) and
  round-trips through `Render` and `Set`; empty, over-long, tab / escape /
  newline values and the key on a workspace block are parse errors.
- `Merge` keeps an existing `resume-prompt` under no decisions, `Observed` and
  `Policy`, and the written file still holds it. *(`Policy` now takes the
  observed value — third 2026-12-14 amendment.)*
- The request an apply builds for a task carries the text as
  `SessionOpts.Prompt`, and a block with no key sends none.
- A task whose `ErrorMessage` has the `prompt_unsupported` code is resumed with
  no prompt and the line says so; any other message keeps the prompt.
- Snapshots in sequence — Failed (`runner_disconnected`), Failed
  (`prompt_unsupported`), live — issue a prompted resume, exactly one plain
  resume, then nothing.

## Amendment (2026-12-14, second) — the server keeps copies; three statements above change

`2026-12-14-workspace-server-copy-design.md` (issue 4252b21c, proposal 0) adds
`workspace push / pull / rename` and `ls / show / rm --server`: the server keeps
the text of a workspace so another PC can pull it. The local file stays the
only thing a client applies. Three statements in this spec no longer hold as
written:

- **"This design adds no `.bgn` field, no server state, and no new RPC"** and
  the Surfaces row `server / runner / .bgn / WAL | n/a`. The copies are server
  state (`<data-dir>/workspaces.json`, not the WAL) with five task-control
  kinds and two capability bits. The reason this spec gave — a server-held
  declaration cannot enact itself — still holds and still decides that the
  server never APPLIES one.
- **"A missing file here is an error"** (`--config`, `HARNESS_CONFIG`). It is
  an error for every verb that reads the file and for `--workspace`, but
  `harness-cli` no longer stops at start-up on it otherwise, so `workspace
  pull` can create the file on a new PC (that spec's W12).
- **The grammar** gains `server-rev` under `[workspace <name>]`: the revision
  of the server copy this file last pulled or pushed. `workspace save` carries
  it, a local rename drops it, and it is never sent to the server.

The file grammar itself (`Parse`, `Set`, `Remove`, `Block`) moved from
`cli/workspace` to the top-level package `wsconfig`, because the server parses
a pushed text and the daemons may not build package `cli`. `cli/workspace`
re-exports its types; `Validate`, `Declares`, `AddForward` and `RemoveForward`
are functions now rather than methods.

The WebUI is still omitted. For push and pull the reason above holds (no
file); for the server-only verbs it is a scope cut recorded there (W10).

## Amendment (2026-12-14, third) — the picker edits `resume-prompt`

### Problem

N5 left the TUI picker unable to write a `resume-prompt`: it kept an existing
one and offered no way to type a new one, so setting the note that makes a
resumed agent act without a person typing "continue" meant the CLI or an
editor (issue 1323a7ab). "No text column" was a cost cut, not an
impossibility: the same picker's `f` already edits a task's forwards in a
one-line input.

### Decisions

| # | Decision | Decided by |
| --- | --- | --- |
| P0 | Add a picker key that edits the focused task's `resume-prompt` in the same one-line input as `f`; empty removes the key; update the flag's `SurfaceReason` and the docs; decide the TUI command line by the verb table's rule | operator (issue 1323a7ab, proposal 0, 2026-12-14) |
| P1 | The key is `p` (free in the picker; `f` / `p` = forwards / prompt) | this spec |
| P2 | The value is checked by `workspace.ValidateResumePrompt`, the check the file parser and `--resume-prompt` run; a refused value keeps the editor open and the row unchanged. Stored trimmed, because the parser trims | this spec |
| P3 | **Reverses N5's "`Merge` never takes it from the observed side"** for `Policy`: a ticked picker row's `resume-prompt` is written, `""` removing the key. The fact that moved it: N5's reason was that no picker row carried a prompt, so taking it would reset a hand-written note on every save; the row now starts from the file's value, so an untouched row writes back what was there. The CLI save and `--all` state no `Policy`, so they still keep it | this spec |
| P4 | No warning on a `bash` / `cmd` task. The client holds no fact to warn on: whether a profile has a `{prompt}` slot is its argv template, held by the runner and not on the wire, and a profile's name is not that property (the safety rule above rejects a name list for the same reason). The cost is the bounded, already-reported N4 sequence; the input's placeholder names the two stock profiles | this spec |
| P5 | `--resume-prompt` stays off the TUI command line. The rule "a verb typable on a UI has a screen there" is met by the picker, which is where the TUI writes per-task values; the TUI's `workspace save` line names no task (`--task` is CLI-only), so a typed value would have no row to land on — the reason `--resume` and `--runner` are CLI-only | this spec |
| P6 | A batched rune burst after `f` / `p` ("pcontinue" typed fast arrives as one key message) is text for the opened input, not picker commands. This was already wrong for `f` | this spec |

### Surfaces

| surface | verdict |
| --- | --- |
| TUI workspace picker | `p` edits; the row shows `prompt: <first 24 columns>` when the key exists, nothing when it does not; footer names `p` |
| TUI command line `workspace save` | unchanged: `--resume-prompt` is `CmdlineSurfaces: CLI` (P5) |
| `harness-cli workspace save` | unchanged: first-time blocks only; never overwrites |
| WebUI / wasm | omitted — no file |
| server / runner / `.bgn` | n/a |

### Tests

- Driven through the picker's key handler: `p` opens on the file's value, an
  edit and two Enters write it to the file, and an emptied value removes the key.
- A value within the input's rune limit and over the byte cap is refused, the
  editor stays open, and the row keeps its value.
- `pcontinue` as one key message sets the input to `continue` and changes no
  row.
- `Merge` under `Policy` takes the observed prompt, `""` included; under no
  decisions and `Observed` it keeps the file's.
