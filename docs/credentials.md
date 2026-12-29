# Credential tasks

A **credential task** is a task with caps and scope like any other but no
runner and no process: a `TaskEntry` of kind `credential`, status `Active`
while live, whose secret is an Ed25519 private key held only by whoever it was
issued to. A script outside the harness (cron on another host, CI, a webhook
receiver) that holds the key connects as that task, and every capability and
scope check applies to it unchanged — so it can be given exactly what its one
call needs, for example `schedule_run` plus `resume_exact` over one task to
fire one schedule. It is the thing an agent's ticket is not: durable (the
ticket dies with its process and a server restart), attenuated, and expiring.
Spec: `docs/superpowers/specs/2026-11-21-credential-tasks-design.md`.

For a person rather than a script, add a **user** instead ([Users](users.md)).
A user logs in the same way, with the same file or `#cred=` link, but has a
name, needs no expiry, may hold `schedule_edit` and `credential_issue`, and
runs tasks only on the runners assigned to them. `user ls` lists users;
`credential ls` leaves them out. A credential that a user issues is an ordinary
one, and is refused while that user is disabled or expired.

The server stores the public key only, so a copy of its state directory is not
enough to act as a credential, and it never generates a key pair: the issuing
client does, or the key holder does.

**Issuing, both ways.** An expiry is required (`--ttl`, e.g. `30d`; at most 90
days, no default).

```bash
# (1) generate at issue: the key is made where you run this, and handed over
# once. --out writes `<task-id>:<seed>` (mode 0600, never overwritten);
# without --out it is printed once as that string (refused under an agent
# identity: use --out or --pubkey there).
harness-cli credential new --ttl 30d --name nightly-fire \
    --caps schedule_run,resume_exact --scope ids:<task-id> --out ./nightly.cred

# (2) register a public key: the seed is made on the script's own host and
# never leaves it.
harness-cli credential keygen --out ./seed        # on the script's host; prints the public key
harness-cli credential new --ttl 30d --name nightly-fire \
    --caps schedule_run,resume_exact --scope ids:<task-id> --pubkey <public-key-hex>
harness-cli credential bind <credential-id> --file ./seed   # rewrites ./seed as <id>:<seed>, atomically, 0600
```

`credential new` takes the spawn grammar for authority (`--caps`, `--scope`,
`--scope-for`, `--delegate-caps`, `--delegate-scope`, spawn limits). Issuing
needs the grantable `credential_issue` bit, and the new task is a child of the
issuer holding at most the issuer's own caps inside its scope; an operator
issues a root-level one. `credential_issue` and `schedule_edit` can never be
held by a credential (masked at issue, re-key and `caps set`): the first
because a credential that can issue a successor never expires, the second
because a schedule it created would keep firing after the credential ends.
`spawn` is allowed.

**Using it from a script.** The client reads the credential from, in order,
`--credential-file PATH`, `HARNESS_CREDENTIAL_FILE`, `HARNESS_CREDENTIAL`
(`<task-id>:<seed>`); a file readable by group or other is refused. A credential
beats any operator secret or agent ticket in the environment, so the script
acts as the credential and nothing else; `harness-server`'s address comes from
`HARNESS_SERVER_CID` (and `HARNESS_SERVER_PUBKEY`) as for any client.
`harness-cli whoami` reports the credential task id, caps, scope and expiry.
`agent-runner` and the daemon helpers scrub the credential variables before
spawning an agent.

```bash
export HARNESS_SERVER_CID=... HARNESS_CREDENTIAL_FILE=./nightly.cred
harness-cli whoami
harness-cli schedule run <schedule-id>      # needs schedule_run, and resume or resume_exact over the schedule's task
```

**Using it in the WebUI.** A link whose fragment carries the credential opens
the page as that credential instead of as the operator:

```
http(s)://<server>/static/next/index.html#cred=<task-id>:<seed>
```

(`/#cred=…` for the old page.) `#cred=` wins over a `#psk=` beside it, and a
malformed one ends the connection with an error rather than falling back to the
operator. The header shows the credential's id while connected. The page shows
and does what the credential's caps and scope allow; every other screen says
which capability it lacks. Those refusals are not recorded as pending caps
requests, whether a screen or a button caused them: a page asks for everything
it shows. The same credential's refusals from `harness-cli` are recorded, as any
task's are, and `harness-cli caps request` with the credential asks for a bit by
name. The link holds the secret, as a `#psk=` link does: it stays in the
browser's history, and whoever has it is the credential until it expires or is
revoked.

**Firing a schedule.** `schedule run` of a schedule bound to task T needs
`schedule_run` with T in its scope and `resume` or `resume_exact` over T (see
**Schedules**), so a credential holding `schedule_run,resume_exact` scoped to
`ids:T` can fire it and can do nothing else to it: it cannot edit or rebind it.
A schedule with no task stays operator-only to fire. The firing is recorded as
`run_now` in `schedule show`; a direct `resume_exact` of T by the credential
records `resumed_by=credential/cli` (who, then the program it used; `ls --json`
has them as `resumed_by` and `resumed_by_surface`).

**Listing, revoking, re-keying.**

```bash
harness-cli credential ls [--json]          # name, id, status, expires, last used, caps, scope
harness-cli credential revoke <credential-id>
harness-cli credential rekey <credential-id> --ttl 30d --out ./new.cred   # or --pubkey HEX
```

Revoke is the ordinary `cancel` of the credential task (anyone whose `cancel`
scope reaches it, the operator always), so issuing does not imply revoking.
Expiry is a cancel with its own end reason. Either way every live connection of
the credential is closed at once, and its next handshake is refused:
`expired` once the time has passed, `revoked` after a revoke; an unknown id, a
wrong key or an id that is not a credential is `bad_ticket` for all three, so
nothing says whether an id exists. A connection opened just before expiry does
not outlive it: authority reads as none once the task is no longer live.
`credential rekey` is resume for this kind: it takes a new public key and a new
expiry, kills the old key for good (closing connections made with it) and keeps
the id, caps, scope, name, children and history. It works on an ended
credential (re-issue under the same identity) and on a live one (rotation), and
the generic resume paths refuse a credential and name this verb. It is gated
as issue — `credential_issue`, and the re-keyer must be able to issue a
credential with those caps and scope now. **A non-operator may re-key only a
credential in its own creator subtree** (a descendant): re-keying anyone
else's would hand the caller that credential's `subtree` reach and spawn room.
To delegate someone else's credential to an agent, the operator reparents it
under that agent with `caps set-parent`, then the agent may re-key it. `caps
set` on a credential narrows or widens what it can do without re-keying.
An issuer ending does not end its credentials; each is bounded by its own
expiry. A last-use time is kept in memory only and reads `unknown` after a
server restart; everything else survives one.

**Board use, without a wake.** A credential can `agent send`, `read`, `wait` and
`subscribe` (reach by task id, so `board_peer` and its scope apply as for an
agent), which lets a script tell a running agent about an external event or wait
for a task to end instead of polling. Nothing is ever woken for a credential —
there is no process — so a reply sits on its `chat.<first-8-hex>` for `agent
read` / `agent wait`. A message from it carries `sender_kind=credential` and
`from_name` (the credential's name), rendered `credential <name>` (or
`credential <id8>` when unnamed).

**Surfaces.** CLI: the verbs above (`keygen` and `bind` run only there, and
`--out` is a CLI/TUI flag; the TUI writes the file on its own host). TUI: a **Credentials** table beside Schedules (see
**TUI**). WebUI: the **Credentials** button opens a dialog listing the rows
with **Copy id** / **Revoke** / **Re-key**, and an issue form (caps chips, scope,
generate or paste a public key); a generated secret is shown once with Copy and
Download and is never written to a log, history or browser storage; the task
row and sheet mark the kind and expiry; `credential …` works on the command
line. Credential tasks also appear in `ls` (kind column `credential`, then
`expires=`, `name=`, `last_used=`) and in the TUI and WebUI task lists, marked by kind.
A credential task can never be opened, exec'd into, bound to a schedule as its
target or assigned to a runner.
