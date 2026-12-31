# Live authorization verification

Run every implemented case, including setup, comparison and cleanup:

```bash
python3 scripts/verify_authz
```

Requires Git, Go, make, Python, a POSIX bash, an SSH client, and permission to
listen on loopback. This is currently a Linux verification suite. The baseline's
scripts still import psutil: the run creates a venv for them inside the
extracted baseline (its own `scripts/bootstrap.py`), which needs pip and network
access; the current checkout's scripts need neither.

The runner builds the current checkout and baseline `79886136`, main just
before authz gate P4 (extracted to a temporary directory). Through P3 the
baseline was `a2496ff4`, before the gate; the notify wire changed after it
(`NotifyEvent.server_epoch`), so today's CLI cannot run the notify cases
against that server. It uses the **same current CLI binary** against both
server/runner revisions. Each revision gets an ordinary dummy and a separate
dummy with server-default recording enabled. Only disposable repositories,
keys, data directories and loopback listeners are used; the live fleet is not
contacted. All started dummy instances are stopped even when a case fails.

The printed evidence directory retains per-revision case results, incidental
transport diagnostics and `comparison.json`. A failed assertion or a
difference between revisions produces a nonzero exit code. Results saved by a
partial/failed run do not mean that the whole suite passed.

## Cases

- Core open, resume, recording, schedule and kill cases.
- File transfer/listing, directory/file writes and an actual external-editor
  round trip; read-only Git queries.
- View/control attach, cowriter send/exec, resize and independent requirements.
- Record read/delete/on/off and retention in both directions; server-default
  recording versus explicit record-on/off.
- The one upward hop (`parent`): a task the restricted actor created, and a
  task that one created, so the creator is outside the inner task's visible
  set. The inner task is shown its creator's row without repo path, the same
  row in the full list and in a list naming it (read through the connection
  probe, since no CLI verb lists another single task); the grandparent and
  an unrelated task stay absent, and `cancel` / `file ls` on the creator are
  refused.
- Task/runner visibility in lists; strict-descendant rename/re-grant,
  parent changes (refused without `reparent`; with it, an ENDED strict
  descendant moves under a sibling, and a task outside the scope is refused),
  cancel/prune/restore and spawn limits.
- Findings decided after the baseline (`decided`): `conns` for a task named
  in the scope's ids and for a descendant the scope no longer shows (D14),
  and an open-resume of an unreachable existing target against a missing id
  (D15). Each connection is held by a client running inside its task. A
  progress watcher armed by the actor and fired after its authority was
  revoked, on the notify sink (read from the operator's notification
  backlog) and on the board sink (its own chat topic) (D20).
- Host logs, runner enroll/dial records/kick/unenroll, actions and conditioned
  command execution.
- Board observation, send/wake, retention/archive/flush/retract/purge,
  subscriptions/membership/contacts, agent base reach and peer scope.
- Idle/progress watcher sink requirements, visibility, ownership and progress
  writes/clears.
- Issue decide (`issue`): the filer of an issue, and a child it started holding
  `issue_decide` through its delegation bound, can both decide it; `issue show`
  names the deciding task as `by`, and the task the decision started has it as
  `created_by`. Without a delegation bound the child cannot be given
  `issue_decide` at all: `session new --caps issue_decide,spawn` is refused
  "outside what you may delegate" (the delegation-bound refusal of 2026-12-14),
  so no child exists and nothing starts. The baseline has no issues, so its run
  leaves this group out and the comparison ignores it (`CURRENT_ONLY` in
  `run_all.py`). It is in the default groups since 2026-12-16: it failed from
  2026-12-14 on, outside the defaults, and nobody noticed; its no-delegation
  case had expected the child to start and be refused later, which the
  refusal at the spawn replaced.
- Issue reach (`issue-scope`, current revision only, in the default groups): an
  issue is reached through the task that filed it. A dispatcher whose
  `issue_decide` is narrowed with `--scope-for issue_decide=ids:<watcher>`
  decides what that watcher filed and is refused (`no_such_issue`, nothing
  starts) an issue the operator filed, which has no filer task. `reopen` is
  `issue_edit`'s reach and `decide` is `issue_decide`'s: with `issue_edit`
  global the reopen is allowed and the decide is still refused, and only a
  global `issue_decide` reaches the operator's issue. Each refusal sits beside
  the same call under the wider scope. This is what the
  `scheduled-issue-rounds` skill's setup step relies on. `archive` and `landed`
  are `issue_edit`'s, in its scope; `issue_decide` alone, reaching the same
  issue, reports no landing. (The task a decision started, which needs no bit for
  its own issue, is in the server's unit tests.)
- A task bound to a schedule (`bound-caps`, current revision only like
  `issue`): the actor's `caps set` on its own child naming no choice is
  refused naming the schedule, `--task-only` writes the task alone, and
  `--also-schedule` without `schedule_edit` is denied and writes neither,
  with it writes both. A firing replaces the task's caps with the schedule's
  and keeps a tighter task limit; after the operator raises both to 5 the
  next firing keeps 5. `issue decide --task` keeps an unnamed
  `--max-descendants` and writes a named one, `unbounded` included. The TUI
  picker and the new WebUI dialog open on `--also-schedule`; this group pins
  the server behaviour they rely on. The same group pins the delegation
  refusal (2026-12-14): a task asking for a bit it does not hold, one it holds
  but may not delegate, `all`, or a `--delegate-caps` past its own bound is
  refused naming the bit and nothing is created. The refusal is pinned at every
  site the amendment lists, each beside the same call with a delegable bit
  that succeeds: `session new` (fresh and `--resume`), `schedule new` and
  `edit` (the schedule is unchanged), a task's `caps set`, `issue decide`
  (no task starts), `credential new` and the `caps what-if` mirror. With the
  refusal check disabled every one of those refusal cases fails and every
  control still passes (the negative control, run when they were added).
  The `bound-caps/rank-*` cases pin the same refusal for a scope rank above
  the actor's `delegate-scope` (2026-12-15), at the same sites: the actor
  holds a global scope of its own and a `subtree` ceiling, so only the ceiling
  can refuse. `session new` is refused for the action base, the visibility
  half, a `--scope-for` rank, a `--delegate-scope` rank, and a bit and a rank
  together in one message; each site's refusal sits beside the same call at
  the ceiling's rank, which succeeds. With the rank check disabled all 13
  refusal cases failed and every control passed except the decide control,
  whose issue the accepted refused decide had already started (2026-12-15).
- Credential identity, scoped access, re-key, old-key rejection and revocation.
- A runner rented for one task (`runner-scope`, current revision only, in the
  default groups): a credential holding `spawn,runner_enroll,runner_admin` over
  `subtree` spawns its own task, enrolls a key bound to it, and is refused a
  key bound to another task and an unbound key (each beside the allowed enroll);
  `runner keys` lists only its own key, and unenrolling the instance's unbound
  key is refused. `runner_admin` is scoped the same way, through the key a
  dial record dials: the credential lists only its own record, and is refused
  a record on the unbound key (`key_not_found`), removing the operator's record
  (`not_found`) and a single `server dial-runner` (`outside_reach`), each beside
  the allowed call on its own record; a dial record names the credential that
  added it as `by=task:<id>`. The `rent-*` cases run the whole rental from a
  second credential whose `runner_admin` carries
  `hosts:localhost,127.0.0.2+ports:<port>`: a background task pinned with
  `--host` to a hostname no runner has waits `queued`, a key bound to it is
  enrolled, the candidates `ws:127.0.0.1:<port>-*` (an address the condition
  does not list; a name entry admits no address), `ws:localhost:<port+1>-*` and
  `ws:other.invalid:<port>-*` are refused `outside_condition`, a runner
  listening under that hostname (the instance runner's agent arguments, read
  from `/proc`) is reached through `ws:localhost:<port>-*`, and the task
  succeeds on it; then `ws:127.0.0.2:<port>-*` is added (the address entry)
  and removed by the same credential. Negative controls (2026-12-21): without
  the `--host` pin the task goes to the instance runner at once and
  `rent-open-queued` fails; with `DialReach.Admits` admitting everything the
  first outside case fails (the run stops at the first failure); with
  `runnerKeyForDial` ignoring the binding, `dial-add-unbound-key-refused`
  fails.
- Maintaining a runner's machine (`runner-maint`, current revision only, in the
  default groups): three auxiliary runners, two on unbound keys and one on a
  key bound to the actor, one of them the updater of all three. Every operation
  appends to a marker file, so a refusal is checked by what did not run.
  `runner_enroll` opens neither `runner maint` nor `runner update`, and
  `runner_maint` neither `runner kick` nor `runner keys`. By scope alone an
  unbound key is out of reach and the bound one is in. A
  `runners:LABEL:OP` condition reaches the unbound key it names with scope
  `none`, for that operation only, and lends nothing to another runner; two
  pairs do not admit their product; `*` as the runner adds no reach; a hostname
  is not a name. A live task the actor cannot see refuses a restarting
  operation without `--force`, counted and not named, and does not hold a
  non-restarting one. A child is refused a key its granter does not reach, a
  wider operation, and a key above the granter's `--delegate-scope`, each
  beside the spawn that is allowed. Negative controls (2026-12-23; each run
  stops at its first failure): with both verbs gated on `runner_enroll` again,
  `global-allowed` fails; with `MaintReach.Admits` always true,
  `named-other-operation` fails, the operation having started; with
  `Scope.coversCond` ignoring the scope, `child-names-unreached-key` fails, the
  child having been created.
- Draining a runner (`runner-drain`, current revision only, in the default
  groups): two auxiliary runners serve one repo, one on an unbound key and one
  on a key bound to the actor. The other runner bits together do not open the
  verb; by scope the unbound key is out of reach, for `--off` too, and the bound
  one is in. Each refusal is checked by the status the operator reads. With both
  drained an open is refused, pinned or not, and names the drained runners only
  to a caller that is shown them; after `--off` it opens.
- Changing a runner's roots file (`runner-edit`, current revision only, in the
  default groups): three auxiliary runners, two whose file says `remote_edit`,
  one on an unbound key and one on a key bound to the actor, and one whose file
  does not. What a refusal left is read from the files. `runner_enroll`,
  `runner_admin`, `runner_maint` and `runner_view` together do not open it, and
  `runner_edit` opens neither `runner maint` nor `runner kick`. The file without
  the key is refused under a global grant, naming the file. By scope an unbound
  key is out of reach, by id and by label, and the bound one is in; under a
  global scope the unbound one takes an added root, `max-tasks` and a removal,
  and its `update` entries stay. Negative controls (2026-12-24; each run stops at
  its first failure): with the verbs gated on `runner_enroll`,
  `other-runner-bits-refused` fails; with the runner not reading `remote_edit`,
  `closed-file-refused` fails; with `RunnerReach.Covers` always true,
  `scope-unbound-refused` fails, the root added each time.
- The runners a task is shown (`runner-view`, current revision only, in the
  default groups): two auxiliary runners serve one repo and the actor's
  `runner_view=runners:LABEL` names one. The bit without a condition lists both
  and no bit lists none; under the condition `ls`, `ls --json` and `conns` hold
  the named one alone, `ls` says the list is limited, and no answer holds the
  other's host name, id, key, label or root. `runner log` of the other answers
  word for word as for an unknown id. An open both could take offers both when
  both are shown, and neither when one is not; a pin to the other still opens,
  since the condition bounds what is shown. A child is refused a runner outside
  its granter's set by label and by key, inherits the set when it names none,
  and is narrowed by `--cascade`; `*` and a hostname are refused. Negative
  control (2026-12-23; the run stops at its first failure): with
  `gate.RunnerView.Shows` true for every holder of the bit, the listing under
  the condition holds both runners and the run fails there.
- The agents a task may start and the transcripts it may read (`agents`, current
  revision only, in the default groups): the runner serves `bash` and
  `authz-sealed`, the actor's `agents:` condition names `bash`. The other name is
  refused `agent_not_permitted` for a background and a one-shot `session new`, a
  resume, a `schedule new` (none written) and an `issue decide` (nothing starts,
  the issue stays undecided), each beside the same command with `bash`. An
  `--agent-arg` is refused until `+args:` writes it, and then only that one. A
  child is refused a wider condition, and one that names none inherits it: its
  own `session new` is refused the other name. `resume` left open beside a
  conditioned `spawn` is warned of by `caps set` and `ls`. With
  `transcript_read=agents:pi` the fixture session is listed and read; with
  `agents:claude` `ls`, `ls SESSION`, `get` and `time` are refused. Foreground
  opens and `--resume-exact` are in the server's unit tests. Negative control
  (2026-12-24; the run stops at its first failure): with `Scope.RefuseCreate`
  admitting everything, `spawn-other-refused` fails, the task having started.
- A condition the re-granting task does not hold (`kept-condition`, current
  revision only, in the default groups). The actor holds `resume` and not the
  child's bit; the operator gave the child `forward_local=ports:22`, then
  `spawn=agents:bash`. `caps set` and `session new --resume` that write a scope
  without that condition, or with a wider one, are refused, naming the bit and
  the condition, and `caps what-if` refuses the drop the same way. A narrower
  condition is applied (and previewed) with a warning that the actor cannot undo
  it. The controls: no scope written, or the same condition written out, keeps
  it without a warning, and the operator may drop it and narrow it, unwarned.
  `schedule edit` is refused by the bit the editor does not hold. Negative
  control (2026-12-24; the run stops at its first failure): with
  `Granter.RefuseWidenedConditions` (since 2026-12-25 the condition half of
  `Granter.RefuseWidened`) returning nil,
  `forward_local/caps-set-unwritten-refused` fails.
  The `kept-condition/range/*` cases are the same for the tasks such a bit
  reaches. With the child's `forward_local` over itself alone (`none`), a
  `caps set` (with `--cascade` too) and a resume that put it over `subtree`, or
  over the actor's own id, are refused, naming the bit and both ranges, and
  `caps what-if` refuses the first. `subtree` to `none` is applied (and
  previewed) with the warning. The controls: no scope written, or the same range
  written out, keeps it without a warning, and the operator may widen and narrow
  it, unwarned. Negative control (2026-12-25; the run stops at its first
  failure): with `Granter.rangeInside` always true,
  `range/caps-set-unwritten-refused` fails.
- What a child's visibility decides for a bit it holds (`kept-visibility`,
  current revision only, in the default groups). The operator
  gave the child `forward_tap`, `exec_tap`, `forward_local`, `reparent` and
  `exec_resize` over `subtree` with a visibility of `none`; the actor holds and
  may delegate none of them. For the two taps and `forward kill` it decides
  nothing (2026-12-25): on the child's own child the taps carry real bytes and
  the kill succeeds before any write, after the same scope written again, and
  after a wider visibility rank, a `vis-ids:` or an `exec_view=ids:` (the actor
  may grant that bit), each by `caps set` and by a resume. A forward and an exec
  outside the operator's range, on a task the wider rank lets the child see too,
  are refused each time with the same exit code and message as an id that names
  nothing, and are in neither `forward ls` nor `exec ls`. A tap already open
  ends when the operator takes the task out of that bit's range, and stays open
  when the same scope is written again. `set-parent` still
  needs the visibility, which is recorded here and not decided: refused before,
  allowed after any of the three. A resize succeeds only by the `exec_view`
  route, since it happens inside an attach. No answer warns. A range above the
  actor's `delegate-scope` cannot be written again; written narrower, with the
  visibility widened, the narrowing is warned of.
  Negative controls (2026-12-25; each run stops at its first failure): with the
  range check of either tap removed, its `before/outside-range-*` case fails,
  the bytes having been read; with `forward kill` answering a forward out of
  range `outside_condition`, or its range check removed (the same answer), the
  comparison with an id that names nothing fails; with the visibility asked
  again by either tap or the kill, its `before/*-allowed` case fails; with
  `IsNarrowing` not comparing a bit's range, the open forward tap stays open and
  its case fails.
- The notifications a task is sent (`notify-view`, current revision only, in
  the default groups): the actor, a child of it, a stranger and the operator
  each send one, and the operator's `await-progress --notify` fires for the
  child and for the stranger, once before `notify-watch` starts (the backlog)
  and once while it runs. Without `notify_view` — `board_observe` over a global
  scope included — the watch is refused. Under `subtree` it shows
  the actor's and the child's, the child's fire included; under `global` all
  six; with `--scope-for notify_view=ids:` the named task's and the actor's own.
  Negative control (2026-12-23; the run stops at its first failure): with the
  replay sending every ring entry to a holder of the bit, the `subtree` backlog
  holds all six and the run fails there.
- What a prune forgot (`restore-list`, current revision only, in the default
  groups; the baseline lists it to a caller holding no bit): `restore --list`
  is refused without `prune`, under a global scope and under `none/global`.
  With `prune` it lists the task when it is in that bit's scope, a visibility
  of `none` included, and lists nothing when it is outside, a visibility of
  `global` included. Negative control (2026-12-23; the run stops at its first
  failure): with the listing needing no bit, `restore-list/cli/missing-bit`
  fails, the pruned task printed.
- A forward bounded by host and port (`forward-host`, current revision only,
  in the default groups): a task whose `forward_local` carries a
  `to:HOST:PORT` condition is refused another address on the admitted port,
  the admitted address on another port, an address target under a name entry
  and a name target under an address entry (a name is not resolved), and a
  host and port that two pairs admit only as a product; it is allowed the
  admitted address, a range holding it, `*`, and the admitted name, each with
  real bytes through the forward. `forward_remote` is refused a listener on
  `0.0.0.0` and on another port under `to:127.0.0.1:<port>` (no forward is left
  registered), and allowed `127.0.0.1` written out and by default. Negative
  control (2026-12-22): with `hostEntryAdmits` (`authority/host.go`) admitting
  every host, `forward-host/local-wrong-host` fails — the forward goes
  through — and the run stops there, at the first failure.
- Where an exec runs (`exec-place`, current revision only, in the default
  groups): the dummy runner gets two more profiles, `authz-sealed` (isolated,
  no exec entry) and `authz-entered` (isolated, with `exec_entry_fixture.sh`
  as its entry, which sets a variable the probe command prints). On a plain
  task each of `exec` (`exec_run`) and `exec --host` (`exec_host`) is refused
  without its bit, naming it, also when the actor holds the other one, and
  both run on the host. On the entered task `exec` runs through the entry and
  `exec --host` does not, and `exec --host` with `exec_run` alone is refused.
  On the sealed task `exec` with `exec_run` is refused by the runner, naming
  `exec --host`, and its command does not run (a marker file stays absent);
  `exec --host` is refused without `exec_host` and runs with it.
  `exec_host=actions:<id>` runs that action with `--host` and is refused a raw
  `exec --host`, while the unconditioned `exec_run` beside it still runs a
  raw command through the entry. The `exec-place/ended/*` cases take one more
  entered (sandboxed) task holding `exec_run`, `exec_host`, `file_read` and
  `forward_local` over it: while it is live `exec`, `file ls` and a forward
  with real bytes are each allowed; after it is cancelled `exec` is refused
  `is not running` and its command does not run (a marker file stays absent),
  `file ls` and the forward are refused, and `exec --host` runs on the host.
- Where a forward's runner end is (`forward-place`, current revision only, in
  the default groups), for `-L` and `-R`, every allowed case with real bytes.
  On a plain task a forward and a `forward --host` are each refused without
  their own bit (`forward_local` / `forward_remote`, `forward_local_host` /
  `forward_remote_host`), naming it, also when the actor holds the other one.
  On the sealed task the runner refuses the forward, naming `--host`, and
  `--host` works with the host bit alone. The entered task's forward entry
  (`forward_entry_fixture.sh`) runs the real helper on this host and leaves a
  line each time it starts: none after two `--host` forwards, one after a `-L`
  and a `-R` in the task's place. A `to:` condition on `forward_local_host`
  refuses another port there and leaves an unconditioned `forward_local` alone.
  `forward ls` and `forward kill` reach a row only through the bit of its own
  place. Negative controls (2026-12-23; each run stops at its first failure):
  with `authority.ForwardCap` ignoring the place, `-L/host/missing-bit` fails;
  with the runner opening host sockets where the profile has no way in,
  `-L/sealed/task-refused` fails, both with bytes arriving.
- Pending/bound schedule create/edit/list/show/run/remove and stored grants
  after creator revocation.
- Local/remote TCP and UDP forwarding with real data, raw forwarding, port
  conditions, exec/forward taps with actual bytes.
- Repeated requests on **one connection** across capability revocation, scope
  narrowing and restoration; pubsub delivery before/after live scope narrowing.
- Artificial transcript listing/reading in an isolated store. The session is
  recorded in the repo itself (a no-worktree task's directory), which the
  baseline listed only with `exec_run` as well and the current revision lists
  under `transcript_read` alone (`DECIDED`, pillar B's B-D2 amended
  2026-12-20).
- Stream view/turn/interrupt/approve/answer/finish against a deterministic
  neutral adapter, checking the adapter's received input and final task state.
- Standalone workspace configuration round trips and restricted SSH-gateway
  command execution. Workspace cases are local-client checks, not evidence of
  restricted remote authorization; the CLI intentionally ignores workspace
  config inside tasks.

Most remote admission cases execute the tested CLI inside a task with that
task's runner-issued ticket. The same-connection cases run `connection_probe.go`
with that ticket and use the actual CLI client library, holding one client
across requests. Operator connections prepare fixtures and independently
observe effects. Credential cases instead use an isolated credential file and
remove all inherited harness authentication variables from the tested client.
No private key or ticket is printed or placed in results.

Successful cases have effect/data assertions. Negative cases check task state
and relevant non-task state, such as file bytes, schedule definitions or live
registry entries. Some commands filter an unreachable target and return exit
zero; those cases assert the filtered response and unchanged state rather than
requiring an error exit.

The comparison covers allow/refuse decisions, CLI exit codes and normalized
refusal messages. Task/object identifiers, repo roots, ephemeral loopback
ports and editor temporary-file names differ between fresh instances and are
normalized. Successful terminal output and timing are checked semantically,
not compared byte for byte. The known `received cancel for unknown stream`
client diagnostic is retained separately, not confused with an authorization
response. A panic or Python traceback always fails the case, including a
case that expected an authorization refusal.

A case whose answer an operator decision changed after the baseline (the authz
gate spec's D-numbers, listed in `run_all.py`'s `DECIDED`) records what it
observed rather than asserting it. The comparison requires the finding on the
baseline and the decision on the current revision, so the baseline run is the
case's negative control: a case that stops reaching the decided path fails.

The expanded suite exposed a pre-existing CLI panic on refused remote-forward
setup: error cleanup and deferred cleanup both closed one channel. Cleanup is
now idempotent and remote-forward setup failures propagate a nonzero exit
status. Both server revisions use this same fixed CLI; the differential test
compares server authorization, not the historical client panic.

## In `make test`

`make authz-test` (part of `make test`) runs the groups in `AUTHZ_SECTIONS`
(default `agents,bound-caps,exec-place,forward-host,forward-place,identity,issue,issue-scope,kept-condition,kept-visibility,notify-view,restore-list,runner-drain,runner-edit,runner-maint,runner-scope,runner-view`) against ONE dummy harness built from the working
tree, through `run_current.py`; it takes about half a minute once built (more when `make build` has work to do), and
fails on the first failed case. It is the only part of this suite that gates a
change by default, so a group that should not regress goes in that variable:
`make authz-test AUTHZ_SECTIONS=bound-caps,issue`. The two-revision comparison
above stays a manual run.

## Re-run selected groups

For an already running dummy, load its environment and pass explicit options.
Start the dummy with `-- --max-tasks 48`, as the no-argument runner does: the
default 4 slots fill with the fixture's live sessions (`runner_busy`).

```bash
eval "$(scripts/dummy-harness.sh env --name <instance>)"
python3 scripts/verify_authz --suite extended --sections files,record \
  --cli "$PWD/bin/harness-cli" --server-cid "$CID" --repo "$REPO" \
  --output <results.json>
```

A `decided` section run alone prints `OBSERVED <case> <value>`; compare the
values with `DECIDED` by hand, since only the no-argument runner checks them.

`--suite core` runs the original 43-case matrix. Omit `--suite`/`--sections`
to select all groups against an explicitly supplied instance. `connection`
and `parent` need `--connection-probe` built from `connection_probe.go`; `transcript`
needs `--transcript-root` matching that dummy runner's isolated
`PI_CODING_AGENT_SESSION_DIR` and the `pi` transcript store. `stream` needs the
`authz-stream` profile using `stream_fixture.py` as its adapter. The
`default-record` group needs `--record-default` and a server started with
`--record`. The no-argument runner supplies all of these automatically.

## Limits

All implemented cases does not mean every CLI option combination or every
server execution path. This suite does not establish Windows/macOS behavior,
TUI/WebUI rendering, TUN/IP-link operation requiring network-administration
privileges, all control/data-plane transport combinations, or concurrent
race outcomes. It does not emulate a real model's behavior. Local catalogs,
help, credential key-file formatting and client-only UI commands are not
remote authorization entry points. The gate's static guards and deterministic
race regression tests remain separate checks.
