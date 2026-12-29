# Users — several people on one server — Design

Date: 2026-12-29. Line references are to `main` at `69c2b8ce`.

Status: stage 1 (§8) implemented 2026-12-29. Of stage 2, the workspace copies are
implemented (§13); the rest is not started. Where the code differs from the text
below, §12 and §13 say so.

Takes up `docs/backlog.md`, "Multi-tenancy: agent clusters that do not
interfere", in a narrower form: the unit of separation is a person.

## 1. Problem

A server has one human principal, the operator, who holds every capability
over everything. Other people have asked to use a harness over the internet.
Today the operator can give such a person either

- the operator PSK, which is full power over everybody's tasks and runners, or
- a credential task, which expires within 90 days (`CredentialMaxTTL`), can
  never create a schedule (`CredentialMaskedCaps`), and whose tasks may be
  placed on any runner that has the repo as a root (`Registry.candidates`
  filters by selector, root, drain and task binding, never by whose task it
  is).

After this change the operator can add a person as a **user**. A user logs in
with their own key, sees and acts on their own tasks only, and their tasks run
only on the runners assigned to them. The operator still sees and controls
everything.

### Who the boundary is for

People the operator knows and trusts, each with runners of their own. The
boundary stops accidents: seeing, stopping or messaging somebody else's tasks,
and landing on somebody else's runner.

It is not a boundary against a hostile user. An agent outside a sandbox runs
as its runner's OS user, so two users whose tasks share a runner can read each
other's files, whatever the server allows. A user who is not trusted needs a
separate OS user or VM for their runners, and this spec does not check that.

### Non-goals

- Password, OAuth or SSO login. A user proves an Ed25519 key.
- Self-registration. Only the operator adds a user.
- More than one operator, or users who administer other users.
- Sharing a task between users. (The operator can still name single task ids
  in a user's scope.)
- Quotas and billing per user.
- A user enrolling their own runner. The operator enrolls the runner's public
  key and assigns it.

### Anti-goals

This fails, even with a green suite, when:

- a user's connection, or any task a user owns, is treated as the operator's;
- a task a user owns starts on a runner not assigned to that user, by any path;
- a disabled user's key, schedules or credentials still start something;
- a server with no users behaves differently from today.

## 2. Facts the design rests on

- A credential task is already most of a user: a `TaskEntry` with caps, scope
  and a creator-tree position, authenticated by a public key, usable from the
  CLI, the TUI and the WebUI (`#cred=`). Credentials the operator issues are
  roots of the creator tree.
- `server/gate` decides from a `Principal`, and `IsOperator` is a distinct
  identity kind. A task identity never becomes the operator's.
- A default scope of `subtree` already bounds tasks, sessions, files, forwards,
  execs, records, transcripts, notifications (`NotifyView`), schedules (by
  target task) and issues (by filer).
- The creator chain is not a reliable record of whose task something is.
  `TaskStore.PruneByIDs` and `PruneTerminal` remove rows, and a walk stops at
  the first missing one (`Board.member`), so a live task under a pruned parent
  has no path to its root.
- An expiry of zero reads as expired (`CredentialLive`), and the deadline
  watcher ends such a credential at once.
- These act on something no task scope contains (`authority.UnscopedCaps`,
  and the bits whose object is a runner), so `subtree` does not bound them:
  the free-form board topics, `board_observe`, `host_log`, `action_admin`,
  `server_maint`, workspaces and the runner bits.
- Every runner pick reads `Registry.candidates` or `Registry.Selected`.

## 3. Decisions

"operator" = agreed on 2026-12-29. "this spec" = chosen by the author; those
are the rows to check.

| # | Decision | Decided by |
| --- | --- | --- |
| U1 | A user is a credential task marked as a user, not a second operator and not a new kind of principal | operator (direction); this spec (the mark) |
| U2 | Users are trusted acquaintances, and each has runners of their own | operator |
| U3 | One spec, built in two stages (§8) | operator |
| U4 | Only the operator adds, re-keys, disables or removes a user | this spec |
| U5 | A user has no expiry. The record says so in a field of its own; a zero expiry keeps meaning "expired" | operator (no expiry); this spec (the field) |
| U6 | Every task and schedule records its owner: the user it belongs to, or none for the operator. It is written at creation and inherited from the creator, never derived from the tree | this spec (§2, fourth fact) |
| U7 | A user's reach is their own subtree. `global`, for acting or seeing, is refused for a user and for every task a user owns | this spec |
| U8 | A user can never hold the bits of §4.2. Everything else is granted by default | this spec |
| U9 | A runner key records the users it serves. A task is placed only on a runner that serves its owner | operator (the restriction); this spec (on the key) |
| U10 | A runner with no users recorded serves the operator's tasks only. A new user therefore starts with no runner | this spec |
| U11 | Disabling a user stops the login, everything started by a timer, and the credentials they issued. Running tasks keep running unless `--cancel-tasks` is given | this spec |
| U12 | Free-form board topics and `chat.operator` become one namespace per owner (stage 2) | operator (the split); this spec (`chat.operator`) |

### Alternatives not taken

- **One server per person.** Strongest separation and almost no code. It costs
  an update per person and gives the operator no single view. It stays the
  right answer for a person who is not trusted.
- **A second operator identity with a filter.** Every `IsOperator` branch would
  need a "whose" question, and a branch that forgets it fails open. A task
  identity fails closed.
- **Binding runners with a `runners:` condition on `spawn`.** A bit carries one
  condition, and `spawn` already uses it for `agents:`. It would also have to
  be repeated on both resume bits, and would not bind a schedule's firing.
- **The runner key's existing task binding (`Bound`).** It lists at most 16
  exact task ids and is fixed at enroll; a user's tasks are new ids each time.

## 4. The user

### 4.1 Record

On a credential `TaskEntry`:

- `is_user`: set only by the operator's `user_add`, never by a credential
  issue, a re-key or `caps set`.
- `no_expiry`: accepted only with `is_user`. `CredentialLive` and the deadline
  watcher read this field; neither changes what a zero expiry means.
- `name`: required and unique among users, `[a-z][a-z0-9-]{0,31}`. `operator`
  is refused, because runner assignment uses that word (§5).

The secret is handled as a credential's is: the server receives a public key
only. The operator either generates a pair and hands the seed over once, or
registers a public key the user generated with `credential keygen`. The second
is what the documentation recommends, since the seed never leaves the user.

A user logs in as a credential does today, through `AuthRole.credential`. The
handshake does not change.

### 4.2 Authority

Scope is `subtree`. The operator may add single task ids to it, which is how
something is shared on purpose.

A user holds every bit except the following. `caps set` can narrow the rest,
and refuses to add these:

| Never held | Why |
| --- | --- |
| `board_observe`, `board_purge`, `board_send` | act on every owner's topics, or speak as the operator |
| `host_log`, `server_maint`, `action_admin` | the server's own logs, maintenance and configuration |
| `runner_admin`, `runner_enroll`, `runner_edit`, `runner_maint` | change which runners exist and what they serve |
| `workspace_view`, `workspace_edit`, `board_persist` | shared names; allowed from stage 2, once they are per owner |

`credential_issue` and `schedule_edit`, which an ordinary credential can never
hold, are allowed: their reasons (a successor or a schedule that outlives the
credential) are answered by U11. A credential a user issues is an ordinary
one and keeps its mask and its 90-day bound.

The mask applies to every task a user owns, through the attenuation that
already bounds a child by its parent. The store also applies it when a grant is
written, as it does for `CredentialMaskedCaps`.

### 4.3 Owner

`TaskEntry.Owner` is a task id: zero for the operator, else the user's.

- A task created by a user, or by a task with an owner, gets that owner. The
  user's own row has itself as owner.
- A schedule records the owner of the task or user that created it, and a task
  it creates gets the schedule's owner.
- A resume keeps the owner, whoever resumes it.
- A task started by an issue decision gets the decider's owner.
- Only the operator can move a task between owners, by reparenting it. The
  whole moved subtree changes owner in one step. A move onto a user is refused
  while a task in the subtree is running on a runner that does not serve that
  user, or holds a bit §4.2 excludes.

Owner decides placement, board namespace and U11. It grants nothing: what a
caller may do is still decided by caps and scope.

### 4.4 Disabling and removing

`user disable` ends the user's credential, as a revoke does, and closes its
connections. From then on, checked at the moment of use and not by editing
other records:

- a schedule whose owner is not live does not fire, by timer or by hand, and
  records `owner_disabled` as the reason;
- a credential whose owner is not live is not live.

A new key (`user rekey`) makes the user live again, with their schedules and
credentials as they were. `--cancel-tasks` also cancels the owner's running and
queued tasks.

`user rm` removes the row. It is refused while any task or schedule still has
that owner, and `prune` never removes a user's row; otherwise those tasks would
name an owner that does not exist.

## 5. Runners

`RunnerKeyRecord` gains `Serves`: a set of user ids, and a flag for the
operator. Records written before this change, and keys enrolled without the
option, serve the operator only.

- The operator sets it at enroll (`runner enroll --serves alice`) and can
  change it later (`runner serves KEY alice,operator`). A change applies to the
  next placement; running tasks stay.
- Placement takes the owner as an argument of `Registry.candidates` and
  `Registry.Selected`, required by the signature, so a call that omits it does
  not compile. This covers foreground opens, the background scheduler,
  schedules, the drain answers and reads of an ended task's files.
- The existing `Bound` set still applies, in addition.
- A user holding `runner_view` sees the runners that serve them. For one that
  does not, a pin answers as an unknown runner. The operator is told the real
  reason.
- Runners that register without an enrolled key serve the operator only.

An agent outside a sandbox can read its runner's key file. With that key it can
register a runner, but only one serving the same users.

## 6. Shared names (stage 2)

| Today | Change |
| --- | --- |
| Free-form board topics: one namespace, readable by every task | Keyed by (owner, name). An agent reads and writes its own owner's. `chat.<id>` and `tree.<id>.*` contain task ids and stay as they are |
| `chat.operator`: every agent's route to its human | Per owner. A user reads their own; the operator reads all, marked with the user |
| `--agentboard-max-topics` evicts the oldest topic of anyone | The limit applies per owner |
| Issue `key`, unique across the store; a clash answers with the other issue's id | Unique per owner |
| Workspace copies: one flat list, gated by bits alone | Each copy has an owner. A user sees their own; the workspace bits become grantable |
| `action ls` shows every definition to any holder of `exec_run` or `exec_host` | A caller with an owner sees the actions its grant names |
| `--notify-hook` runs for every notification | It still does. The payload gains the user's name, so the hook can choose |

**Until stage 2 lands**, a user's agents can read the operator's free-form
topics by name, and their messages to `chat.operator` reach the operator rather
than the user. Everything else in stage 1 holds without stage 2.

## 7. Surfaces

| | CLI | TUI | WebUI |
| --- | --- | --- | --- |
| Add, list, re-key, disable, remove a user | `user add / ls / rekey / disable / rm` | Users screen, with forms | Users view under Manage, with forms |
| Which users a runner serves | `runner enroll --serves`, `runner serves`; shown in `runner keys` and `ls` | runner detail, with a picker | runner sheet, with a picker |
| Owner of a task or schedule | `ls`, `ls --json`, `schedule ls` | row and detail | row and sheet |
| Show one user's tasks only (operator) | `ls --user NAME` | filter | filter |
| Who am I | `whoami` prints `user=NAME` | header | the connection pill |

`user add` prints the login for each client: the credential file for the CLI
and TUI, and the `#cred=` link for the WebUI. The link holds the seed, so it is
shown once, under the same rules as a credential's.

## 8. Stages

1. **Users and runners.** §4, §5 and §7 whole, except the workspace and
   `board_persist` bits.
2. **Shared names.** §6, and those bits.

The formats for both stages are defined in stage 1's schema change, so that
`.bgn` files and the WAL change once.

## 9. Stored data and version skew

- New fields on the task and schedule records, the runner key file and, in
  stage 2, issues and workspaces. A record without them reads as the
  operator's, which is what it was.
- No format a runner decodes changes, so runners need no restart. The server
  and the clients do.
- **Going back to an older server is not safe once users exist.** It ignores
  the owner, so it would place users' tasks on any runner. It does refuse the
  users' logins, because it reads their zero expiry as expired. The operator
  documentation says to disable users with `--cancel-tasks`, and to remove
  their schedules, before a downgrade.

## 10. Security notes

- Exposing a server to the internet exposes its handshake to anyone. The
  operator PSK is then the most valuable secret: give it to nobody, and use a
  long random one.
- `#cred=` puts a seed in a browser's address bar and history on that device.
  A user on a shared device should not use it.
- The seed file is as readable as any other file of the OS user. An agent
  outside a sandbox on the machine where its user logs in can read it, and act
  as that user.

## 11. Tests that decide whether this works

1. **Every request kind, two users.** A table over all `TaskControlKind` values:
   bob names alice's task, schedule, issue, record or runner, and gets the
   answer an unknown id gets. A kind missing from the table fails the test.
   Each refusal has a control in which alice succeeds.
2. **Every pubsub topic, two users.** Bob receives none of alice's events.
3. **Placement.** For each path of §5, alice's task never reaches a runner that
   does not serve her, and does reach one that does.
4. **Owner survives a prune.** Alice's task creates a child; the parent is
   pruned; the child is still hers, before and after a server restart.
5. **Disable.** Timers, manual firings and issued credentials stop, and work
   again after a re-key, including across a restart.
6. **No users.** The existing suite passes with its expectations unchanged.
7. **Live.** A dummy harness with two users and a runner each, driven through
   the CLI, the TUI and the WebUI.

## 12. Amendment 2026-12-29: stage 1 as built

Where this differs from the sections above, this is what the code does.

- **§4.1: no `no_expiry` field.** `is_user` says it: a user has no expiry, and
  a zero expiry on any other credential still reads as expired.
- **§4.1: no `user_add` request.** Adding, re-keying and disabling a user are
  the credential issue, re-key and cancel requests with a user mark; removing
  one is a prune of its id. The one new request kind is `runner_serves`.
- **§4.2: a `global` scope is refused for every task with an owner**, the
  operator's own grant included, not only for the user's row.
- **§4.3: a move between owners takes schedules along.** A schedule belongs to
  its bound task's owner, while it has none to its creator's, and once that is
  pruned to the one recorded. A move onto a user is refused as well when a
  schedule of the subtree stores a grant §4.2 excludes.
- **§4.3: a restore keeps a record with its last owner.** A user lists and
  restores their own pruned records only, wherever those hung in the tree. When
  the parent now belongs to somebody else, the child is put at the top of its
  own owner's tasks, for the operator too.
- **§4.4: the schedule outcome is `skipped_owner_disabled`**, like the other
  `skipped_*` ones.
- **§4.4: a queued task of a disabled user still starts.** It was started
  before the disable, as a running one was. `--cancel-tasks` cancels both.
- **§4.4: a user cannot end, re-key, rename or prune its own row.** U4 reserves
  that to the operator, and `subtree` contains the row itself.
- **§5: an existence leak closed.** `agent retained` on another task's direct
  topic told an owned task whether the topic existed. It answers `not_found`
  unless the caller's own tasks wrote there.
- **§5: `runner serves` also ends what an ended task had on the runner.** Its
  files, transcripts and `exec --host` go to its last runner only while that
  serves the owner, whoever asks. Reads then try the runners a resume could use.
- **§7: the add forms of the TUI and the WebUI have no capability fields.** A
  user starts with everything §4.2 allows and is narrowed with the re-grant
  screen. The CLI's `user add` takes `--caps`.
- **§7: the Users and Serves screens are on the new WebUI page only.** The old
  page shows `user=` and `serves=` in its rows and takes the verbs on its
  command line.
- **§7: the TUI task row** shows the owner before the About text, not in a
  column of its own.
- **§8: stage 2's formats are not in stage 1's schema.** They are fields of
  other records (issues, workspaces, retained topics), so defining them early
  would only have fixed them before their design was tried.
- **Non-goals: OIDC** was asked for on 2026-12-29 as an optional login. It gets
  a design of its own; nothing here depends on it.

## 13. Amendment 2026-12-29: workspace copies per owner (from stage 2)

Decided by: operator, 2026-12-29 (each user has their own copies and may hold the
two bits). The rows below are this spec's.

- **Key.** A copy is found by (owner, name). The owner comes from the caller's
  own record, never from the request, so no wire format changes and a request
  cannot name another owner. A caller without a live record is refused.
- **Bits.** `workspace_view` and `workspace_edit` leave §4.2's never-held list,
  and a new user holds them. A user added earlier keeps the grant they have;
  `caps set` adds the bits. `board_persist` stays never held.
- **The operator sees the operator's own copies only**, unlike tasks. A list
  that mixed owners would need the owner in every request, because names repeat
  across owners. Not built until somebody needs it.
- **Limit.** 256 copies per owner, so one user cannot use up another's.
- **File.** `workspaces.json` gains `owner` per copy. It is written as version 1
  while every copy is the operator's, and as version 2 otherwise. An older server
  refuses version 2; reading it as version 1 would hand users' copies to the
  operator, and two owners' equal names would collide.
- **`user rm` deletes the user's copies.** Nothing sweeps copies of unknown
  owners at start: a user's row lost from the WAL would then lose the copies for
  good.

## 14. Amendment 2026-12-30: the WebUI does not offer what is sure to be refused

Decided by: operator, 2026-12-30 (hide what only the operator uses, dim what a
missing capability closes with the reason). The rows below are this spec's.

- **One rule, in Go.** `authority.Refused(held)` names every act a caller with
  those bits cannot do, from the table the server's gate reads (`RequestNeed`).
  The page gets the answer with each snapshot and holds no rule of its own. A
  button names its act; a Go test refuses a name the table does not know.
- **It errs toward offering.** Scope, conditions and what a lookup decides are
  left to the server, so a press can still be refused. The reverse would hide
  something that works. `TestAUserIsRefusedWhatIsTheOperators` compares the
  answer with the server's for every request kind.
- **A dimmed button still takes a press**, which shows the reason: a phone shows
  no tooltip.
- **Screens** are left out of the menus when their list is refused. Users stays:
  a user sees and ends their own logins there.
- **Not covered:** typed commands, the old WebUI page (fixes only), and the TUI.

## 15. Amendment 2026-12-30: a user may have an expiry (changes U5)

Decided by: operator, 2026-12-30 (optional, off by default). The rows below are
this spec's.

- **Record.** `ExpiresAt` of the user's row; zero = none, on a user's row only. On
  any other credential a zero still reads as expired. A change is written as
  `user_expiry_changed`; an older server ignores it and the user goes on.
- **At the expiry** the user is stopped as `user disable` does it, with end reason
  `expired`. The time is compared wherever liveness is asked (`ownerLiveLocked`),
  so nothing depends on when the watcher runs.
- **`user expiry` revives a user the expiry stopped, not one disabled by hand.**
  Moving the date is the whole request in the first case. In the second somebody
  decided to stop them, and only `enable` or `rekey` takes that back.
- **`rekey` keeps the expiry unless given a `--ttl`.** Dropping it would turn a
  time-limited user into a permanent one as a side effect of replacing a key.
- **A key alone cannot expire.** That would keep the schedules firing while the
  person is locked out; not built until somebody needs it.
