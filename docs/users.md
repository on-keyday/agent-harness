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

With an [identity provider](#login-through-an-identity-provider), `user add alice
--invite` needs no key at all: it prints a link, and Alice logs in with an
account she already has. Step 4 still applies.

## Log in as a user

| Client | With a key | Through an identity provider |
| --- | --- | --- |
| CLI | `HARNESS_CREDENTIAL_FILE=./alice.cred` or `--credential-file` | `harness-cli login https://HOST`, then the same with the file it names |
| TUI | the same | `harness-tui --login https://HOST` |
| WebUI | the page's address followed by `#cred=` and the file's one line | the button on the page |

`whoami`, the TUI's header and the WebUI's connection pill show the user's name.
A `#cred=` link holds the secret and stays in the browser's history, so do not
use it on a shared device.

## Login through an identity provider

Optional. The server can accept a login at any OpenID Connect provider with a
discovery document, such as Keycloak, Dex, Google, or Cloudflare Access set up as
"Access for SaaS". GitHub's own login is not one; put Dex or Keycloak in front of
it. Spec: `docs/superpowers/specs/2026-12-29-oidc-login-design.md`.

```bash
# The address browsers use. It must be https, except on the server's own machine.
harness-cli oidc set --public-url https://harness.example.com

# At the provider, register the redirect URI that `oidc ls` prints, then:
harness-cli oidc provider set home --issuer https://id.example.com/realms/main \
    --client-id harness --client-secret-file ./home.secret

harness-cli user add alice --invite      # a new user
harness-cli user invite bob              # one there is already, whose key keeps working
```

Everything applies at once, without a restart, and only the operator can do it.
Leave `--client-secret-file` out for a client without a secret. The stored secret
is never shown again. `provider set` on an existing name changes only what you
name.

**The invitation** works once, for 24 hours. Whoever opens it first and logs in
becomes that user, so send it as you would a password. In a terminal,
`harness-cli login -` asks for the link, which keeps it out of the shell's
history. An account that no invitation linked is refused. The link names the public
URL it was made with, so after changing that, `user invite` again.

**A login lasts 7 days**, then the person logs in again. `oidc set --login-ttl
12h` changes that, from `5m` to `90d`. A shorter time also cuts the logins there
are; a longer one applies to new logins only. An account closed at the provider
keeps its harness login until then, so run `user disable` to stop it at once.

```bash
harness-cli user logins alice             # her linked accounts and current logins
harness-cli user logins alice --end all   # or --end <id>
harness-cli user unlink alice home        # drop the account; its logins end
harness-cli logout                        # end the login this command uses
```

A user can list and end their own logins, and `logout`. `harness-cli login`
writes to `~/.config/harness/login/HOST.cred`, replacing the file of the last
login there. The replaced login itself works until it expires, unless you
`logout` first. No command uses the file until you name it, because an agent
running as the same OS user would otherwise act as that person.

**To change providers**, add the new one, `user invite` everybody, and remove the
old one once `user ls` shows everybody linked to the new. `oidc provider rm` ends
the logins made through it. It refuses, listing the users, while anybody is logged
in through it or has no other way in; `--force` does it anyway. Changing a
provider's `--issuer` is the same as removing it. The links are kept, so
configuring the same issuer again restores them, but not the logins.

Behind a proxy or tunnel, everybody shares one address for the limit on login
attempts: 10 a minute.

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

A user added before 2026-12-29's workspace change lacks `workspace_view` and
`workspace_edit`, which could not be held then; `caps set <id>` adds them.

A `global` scope is refused for them too. To let a user reach one task that is
not theirs, name its id in their scope.

A task, a schedule and an issue's task belong to the user who started them, and
so does everything started from them. `ls`, `schedule ls` and the task lists of
the TUI and the WebUI show it (`user=alice`); `ls --user alice` and `ls --user
operator` list one owner's tasks. Reparenting a task under another user's moves
it, with its descendants and their schedules, to that user; only the operator
can.

[Workspace copies](workspace-config.md#another-pc-keep-a-copy-on-the-server) on
the server are per user as well: each sees and changes their own, and two may use
the same name. The operator sees the operator's own, not the users'.

**Still shared by everybody:** the free-form agentboard topics, which any agent
can read by name, and `chat.operator`, which reaches the operator whoever's
agent writes to it. Do not let a user's agents put anything private there.

## Stop, resume and remove a user

```bash
harness-cli user ls [--json]                  # state, tasks, runners, last login, caps
harness-cli user disable alice                # running tasks go on
harness-cli user disable --cancel-tasks alice # and they are cancelled too
harness-cli user enable alice                 # back, with the key and links it had
harness-cli user rekey alice [--pubkey HEX | --out FILE]   # new key; enables again
harness-cli user expiry alice --ttl 30d       # or --never
harness-cli user rm alice
```

**An expiry is optional**: a user has none unless `user add --ttl 30d` or `user
expiry` sets one, up to 3650 days ahead. When it passes, the user is stopped as
`disable` would stop them (`expired` in `user ls`): running and queued tasks go
on, and their schedules stop firing without another warning. `user expiry` brings
an expired user back at once, but not one you disabled. `rekey` and `enable` keep
the expiry; once it has passed, `rekey` needs a `--ttl` and `enable` is refused.

`disable` closes the user's connections and refuses the login. Their schedules
do not fire (`skipped_owner_disabled` in `schedule show`), and the credentials
they issued are refused. A task already queued still starts unless
`--cancel-tasks` cancels it. `enable` and `rekey` bring all of it back as it was,
except logins made through an identity provider, which `disable` ends for good.
`rekey` on a user who is not disabled replaces the key at once and ends those
logins too.

`rm` works on a disabled user who has no task and no schedule left: `prune` the
tasks and remove the schedules first. `prune` itself never removes a user. `rm`
also deletes the user's workspace copies on the server, for good.

All of these need the operator, except that a user sees their own row in `user
ls`. A user cannot disable, re-key, extend or rename themselves; their own
`whoami` shows the expiry.

## Screens

- **TUI**: `&` opens Users (add, invite, links and logins, re-key, disable,
  enable, expiry, remove, enter = that user's tasks only); `P` there opens the identity
  providers. `%` steps the task table through the owners. `U` on a runner, or `s`
  in Runner keys, picks whom it serves.
- **WebUI**: Users and ログイン(IdP) under 管理, a user filter over the task list,
  and 👥 Serves… on a runner. The connection pill shows when a login ends and logs
  out. The old page shows whose a task and a runner are, takes the `user` and
  `oidc` verbs on its command line, and sends a login to the new page.

## Before going back to an older server

A server from before users ignores whose a task is, and would place a user's
tasks on any runner. Before a downgrade, run `user disable --cancel-tasks` on
every user and remove their schedules. A server from before identity providers
knows no logins through one: give those users a key first (`user rekey`). A
server from before per-user workspace copies does not start while a user has one:
have each user `workspace rm --server` theirs first. A server from before users'
expiries ignores them, so those users go on: `user disable` the ones who should
stop.
