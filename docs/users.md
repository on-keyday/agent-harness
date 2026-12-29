# Users: several people on one server

Without users, a server has one person: the operator, who holds the operator
secret and controls everything. A **user** is a second person with a login of
their own. A user sees and acts on their own tasks only, and their tasks run
only on the runners the operator assigned to them. The operator still sees and
controls everything. Spec: `docs/superpowers/specs/2026-12-29-users-design.md`.

**Who this is for.** People you know and trust, each with a runner of their
own. The separation prevents accidents: stopping somebody else's task, landing
on somebody else's machine. It does not stop a hostile user. An agent outside a
sandbox runs as its runner's OS user, so everybody whose tasks a runner takes
can read that machine's files as that OS user. Give a person you do not trust a
server of their own.

## Add a user

```bash
# 1. The new user makes a key on their own machine and sends you the public
#    key it prints. The secret half never leaves them.
harness-cli credential keygen --out ./alice.cred

# 2. You add them. The answer prints the id they need.
harness-cli user add alice --pubkey <public-key-hex>

# 3. They bind the key file to that id.
harness-cli credential bind <id> --file ./alice.cred

# 4. You give them a runner. Until then their tasks do not start.
harness-cli runner enroll --label alice-pc --serves alice <runner-public-key>
harness-cli runner serves <key-prefix> alice      # or change an enrolled one
```

To make the key yourself instead, leave `--pubkey` out: `user add alice --out
./alice.cred` writes the login to a file, and without `--out` it is printed
once. Send it over a channel you trust; whoever has it is that user.

A name is lower-case letters, digits and `-`, starts with a letter, and is at
most 32 characters. `operator` is refused, because `--serves` uses the word.

## Log in as a user

| Client | How |
| --- | --- |
| CLI, TUI | `HARNESS_CREDENTIAL_FILE=./alice.cred` or `--credential-file` |
| WebUI | the page's address followed by `#cred=` and the file's one line |

`whoami`, the TUI's header and the WebUI's connection pill show the user's name.
A `#cred=` link holds the secret and stays in the browser's history, so do not
use it on a shared device.

## Which runners take whose tasks

Every enrolled runner key records whom it serves. A key enrolled without
`--serves` serves the operator only.

```bash
harness-cli runner serves <key-prefix> alice,operator   # replaces the list
harness-cli runner keys                                 # serves= per key
```

A change applies to the next task placed; what runs now goes on. The files and
transcripts an ended task left on a runner that no longer takes its user's tasks
cannot be read, by you either, until the runner serves that user again. `runner
unenroll` is how a runner takes nobody's tasks. A task whose user no connected
runner serves is refused as if no runner had the repository. Only the operator
enrolls a runner and says whom it serves.

## What a user may do

A new user holds every capability a user may hold, over their own tasks
(`scope=subtree`). `caps set <id>` narrows it. These are never held, by a user
or by any task they start:

- `board_observe`, `board_purge`, `board_send`, `board_persist`
- `host_log`, `server_maint`, `action_admin`
- `runner_admin`, `runner_enroll`, `runner_edit`, `runner_maint`
- `workspace_view`, `workspace_edit`

A `global` scope is refused for them too. To let a user reach one task that is
not theirs, name its id in their scope.

A task, a schedule and an issue's task belong to the user who started them, and
so does everything started from them. `ls`, `schedule ls` and the task lists of
the TUI and the WebUI show it (`user=alice`); `ls --user alice` and `ls --user
operator` list one owner's tasks. Reparenting a task under another user's moves
it, with its descendants and their schedules, to that user; only the operator
can.

**Still shared by everybody:** the free-form agentboard topics, which any agent
can read by name, and `chat.operator`, which reaches the operator whoever's
agent writes to it. Do not let a user's agents put anything private there.

## Stop, resume and remove a user

```bash
harness-cli user ls [--json]                  # state, tasks, runners, last login, caps
harness-cli user disable alice                # running tasks go on
harness-cli user disable --cancel-tasks alice # and they are cancelled too
harness-cli user rekey alice [--pubkey HEX | --out FILE]   # new key; enables again
harness-cli user rm alice
```

`disable` closes the user's connections and refuses the login. Their schedules
do not fire (`skipped_owner_disabled` in `schedule show`), and the credentials
they issued are refused. A task already queued still starts unless
`--cancel-tasks` cancels it. `rekey` brings all of it back as it was; on a user
who is not disabled it replaces the key at once.

`rm` works on a disabled user who has no task and no schedule left: `prune` the
tasks and remove the schedules first. `prune` itself never removes a user.

All five need the operator. A user cannot disable, re-key or rename themselves.

## Screens

- **TUI**: `&` opens Users (add, re-key, disable, remove, enter = that user's
  tasks only). `%` steps the task table through the owners. `U` on a runner, or
  `s` in Runner keys, picks whom it serves.
- **WebUI**: Users under 管理, a user filter over the task list, and 👥 Serves…
  on a runner. The old page shows whose a task and a runner are, and takes the
  `user` verbs on its command line.

## Before going back to an older server

A server from before users ignores whose a task is, and would place a user's
tasks on any runner. Before a downgrade, run `user disable --cancel-tasks` on
every user and remove their schedules.
