# Keeping the agent's login on the operator's machine: a relay tunnel into the guest — Design

Date: 2026-12-17

Status: DECIDED (operator, 2026-12-17): approach A of §6 (an `ssh -R` unix-socket
tunnel), and that a dropped tunnel means the guest's agents cannot reach the
provider until it returns. DECIDED (operator, 2026-12-18): start with A, and keep the
carrier replaceable so that moving it to the harness's own remote forward (approach B,
§6) can be tried afterwards without changing the rest. Builds on `2026-12-17-kvm-runner-remote-sandbox-design.md`
(the guest, its LAN isolation, `--on`, the `sandbox` subcommand) and on
`2026-10-29-sandbox-credential-injection-design.md` (the relay this reuses).

## 1. Intent

A guest on a machine the operator does not want to hold agent credentials (one that
also answers public traffic, or sits in another site) can run sandboxed agents whose
login stays on the operator's own machine. The container's agent holds a placeholder;
a relay on the operator's machine adds the real token; a tunnel carries the
requests between them.

## 2. Problem, from the code

- The relay is `sandbox-connect-proxy relay` (`cmd/sandbox-connect-proxy/relay_unix.go`).
  The wrapper starts one **per container, on the machine it runs on**, reading that
  machine's `~/.claude/.credentials.json`, and the relay exits when the wrapper's pid
  does (`--parent-pid` is required). In a guest that puts the login in the guest.
- The wrapper has no path that uses a relay it did not start. It also needs the login
  file to fill two non-secret environment variables
  (`CLAUDE_CODE_SUBSCRIPTION_TYPE`, `CLAUDE_CODE_RATE_LIMIT_TIER`, from
  `scripts/sandbox/inject_auth.py claude`), without which claude labels itself "Claude
  API" and defaults to a smaller model.
- The guest is reachable from the operator's machine only through the machine that
  hosts it (`--on HOST`), by ssh, over a forward on that machine's loopback; and
  only from the operator's side — the guest's host does not accept connections from
  the guest side by design.
- An ssh reverse forward carries a unix socket to a unix socket. Measured 2026-12-17
  (OpenSSH 10.0 client, 10.6 server): a request sent to a socket created in the guest
  by `ssh -R <guest path>:<other path>` arrived at a listener on the other side. A
  socket left behind by a killed tunnel was still there afterwards, and a new
  `-R` to the same path would be refused unless the server unlinks it first
  (`StreamLocalBindUnlink`).

## 3. Goals, non-goals, anti-goals

Goals

- G1. The relay runs on the operator's machine as a service, serving a unix socket
  there, with no parent process to outlive.
- G2. One tunnel service per guest keeps `ssh -R` up, so the guest has a socket that
  leads to that relay, and re-establishes it after a drop.
- G3. The wrapper uses a relay it did not start, through a per-container link that
  survives the tunnel being re-made, and refuses to start a container when the relay
  does not answer; it never falls back to mounting the login.
- G4. `kvm-runner.py relay up|down|status` sets the pieces up and tears them down
  repeatably, on both machines.
- G5. README, tests, and a live check.

Non-goals

- GitHub or any other credential; agents other than claude (codex, agy and opencode
  have no relay kind — `A_INJECT_VIA` exists for claude and pi only).
- Stopping an agent from **spending** the login while the tunnel is up (the existing
  limit, `sandbox-features.md` "Credential injection"); the tunnel adds no new one
  beyond reach to the provider.
- Registering a runner the server dials into (`dial_record`), router changes.
- Carrying the relay over the harness's own remote forward (approach B) in this change.
  It is a follow-up experiment (§6) and the design only has to leave room for it (§4,
  "The seam").

Anti-goals — each would make the change a failure even if it "works"

- The login, its refresh token, or a copy of either on the guest or on its host at
  any time, including in logs or in the tunnel's command line.
- A tunnel key that can run a command, open a terminal or forward an agent.
- The home relay socket reachable by any local user other than the operator.

## 4. Mechanism

```
operator's machine                                guest
  relay (systemd user unit) -- unix sock H          unix sock G  <-- bind-mounted by the wrapper
  tunnel (systemd user unit) ssh -N -R G:H via HOST ---------------> into the container's
                                                                      proxy, as today
```

**Operator's machine**

- `kvm-runner-relay.service` (user unit): `sandbox-connect-proxy relay --kind claude
  --socket H --upstream https://api.anthropic.com --credentials ~/.claude/.credentials.json
  --agent-bin <the operator's claude> --lock <flock file>`. `--parent-pid` becomes
  optional: absent or 0 means serve until stopped. `H` is under a 0700 directory
  the unit creates. `Restart=always`. The relay also answers `GET /__relay/health`
  itself with 200, before its injector, without contacting the provider or using the
  token: that is what "the relay answers" means below.
- `kvm-runner-tunnel-<guest>.service` (user unit): `ssh -N -T -p PORT -i
  <relay key> -o ProxyCommand='ssh -i <relay key> ... -W %h:%p HOST' -o
  ExitOnForwardFailure=yes -o ServerAliveInterval=15 -o
  ServerAliveCountMax=3 -R G:H <guest user>@127.0.0.1`. `Restart=always`, short delay.
  The hop to HOST is an explicit `ProxyCommand` and not `-J`: measured 2026-12-18
  (`ssh -vv -J`, OpenSSH 10.x) `-J` builds its own `ssh -l <user> -W ... <host>` and passes
  on none of `-i` / `-o`, so the dedicated key would never have reached the first hop
  (decision 17).
  The key is a dedicated one made for this; the guest key is not used. The unit has
  no ssh-agent (nothing is there to ask), so the key is a file, and the host keys of
  HOST and the guest are checked against a known_hosts of its own with a
  `HostKeyAlias` per guest (two guests behind different HOSTs can both be
  `127.0.0.1:<port>`).

**Guest**

- `G` is a socket path the tunnel creates, e.g. `~/.run/relay-claude.sock`, named in
  the guest's `~/.config/harness/sandbox.conf` as `HARNESS_SANDBOX_RELAY_SOCKET=G`
  (one more key in the wrapper's settings list).
- The relay key's public half is in the guest user's `authorized_keys` with
  `restrict,port-forwarding,command="false",permitopen="127.0.0.1:1"`: `restrict` turns off terminal, agent and X11
  forwarding and `~/.ssh/rc`, `port-forwarding` turns port forwarding back on, and the
  forced `command` makes whatever command a holder of the key asks to run into `false`
  (sshd(8): the command supplied by the user is ignored). **`restrict` alone does not stop
  a command** (found 2026-12-18 in sshd(8): it disables forwarding, PTY and `~/.ssh/rc`
  only), so the forced command is what makes "this key cannot run anything" true. It is
  also in HOST's `authorized_keys` for the hop through HOST, as
  `restrict,port-forwarding,command="false",permitopen="127.0.0.1:<the guest's ssh port>"`:
  that one destination and nothing else. On the guest, `permitopen` names a port nothing
  listens on (decision 20).

  **Measured 2026-12-18** on two throwaway `sshd` (OpenSSH 10.6, one as HOST and one as the
  guest, lines generated by `relay_authorized_line`), with the tunnel run exactly as
  `tunnel_ssh_argv` builds it: `-N -R` of a unix socket and the `-W` hop both work with the
  forced command; a command run with the key prints nothing and exits 1 on either line; a
  terminal is refused (`PTY allocation request failed`); the HOST line refuses a `-W` to any
  port but the guest's (`administratively prohibited`); a `kill -9` of the tunnel's ssh leaves
  the socket and the next tunnel comes up over it (`StreamLocalBindUnlink yes`) and **a
  `relay-link` started before that answers again afterwards, unchanged**. Not what was
  hoped: `permitlisten` **cannot pin a unix socket** (a path makes sshd refuse the whole key
  line, `bad key options`; a TCP address is accepted and does not govern a unix `-R`), and
  `permitopen="none"` is refused the same way in 10.6. So a leaked key could listen on any
  socket path the agent user may write (with `StreamLocalBindUnlink`, replacing one there); it
  cannot run a command, open a terminal, reach another port on HOST or reach anything on the
  guest's loopback.
- sshd gets `StreamLocalBindUnlink yes` (a drop-in under `/etc/ssh/sshd_config.d/`,
  reloaded), so a socket left by a dropped tunnel does not block the next one.
- `~/.config/harness/relay-claude.env` holds the two non-secret variables, copied
  from the operator's login file when `relay up` runs. They are not credentials; the
  wrapper reads them instead of the login file in this mode.

**The wrapper, with `HARNESS_SANDBOX_RELAY_SOCKET` set** (claude, injection on)

- it does not start a relay and does not read a login file;
- it starts a **link** for the container: `sandbox-connect-proxy relay-link --socket
  <per-container socket> --to G --parent-pid <the wrapper>`, a small process (a mode of
  the binary the wrapper already uses) that serves a unix socket and, for **every**
  connection it accepts, dials `G` afresh and copies bytes both ways. The container is
  given the link's socket, bind-mounted at `/run/harness-relay/sock` as a started
  relay's is, with the link's socket made reachable to the container's proxy uid the
  way `relay` makes its own (`0666` inside a `0700` directory the wrapper creates);
- before starting the container it asks the relay for `/__relay/health` through the
  link; anything but a 200 is a refusal (exit 2) saying the relay tunnel is down and
  that the guest holds no login, with no fallback to mount auth;
- it takes the two variables from the `.env` file.

Why a link and not `G` itself: a file bind mount pins the socket's inode, and `sshd`
makes a new socket each time the tunnel is re-made (with `StreamLocalBindUnlink`, the
old one is unlinked), so a container started before a reconnect would keep a socket
with no listener for the rest of its life. The link's socket never changes while the
container lives; only what it dials does. It also means nothing in the container
depends on who owns `G` or its mode: the link runs as the wrapper's user, who owns the
tunnel's socket.

**The seam.** Two layers, and only the second knows about ssh.

- *Core* (the relay unit, `/__relay/health`, `relay-link`, the wrapper's external-socket
  mode and its refusal): it knows one thing, a **target that leads to the relay**. The
  link's `--to` is spelled `unix:<path>` now, in a form that a `tcp:<host>:<port>` can
  join later without a change to the wrapper (the wrapper only passes the setting
  `HARNESS_SANDBOX_RELAY_SOCKET` through; the link is the only reader of the spelling).
- *Carrier* (what makes `G` exist in the guest): in this change the tunnel unit, the
  restricted `authorized_keys` lines, the sshd drop-in and the tunnel's `known_hosts`.
  `relay up|down|status` calls it through three steps — install, start, check — so another
  carrier is another implementation of those three.

**When the tunnel drops mid-task:** the link's dial of `G` fails and the agent's request
gets a 5xx from the in-container proxy until the tunnel is back; then the next request
goes through, in the same container. The agent has no credential in the meantime and
nothing falls back.

## 5. The command

`kvm-runner.py [--on HOST] --name N --port P --ssh-key K relay up|down|status`

Flags: `--ssh-key` is as everywhere else (the guest's admin key, a path on HOST, or
the agent's public half under `--ssh-agent`); the relay's own key is `--relay-key`
(a path on the operator's machine, made if absent, default under
`~/.config/harness/kvm-runner/`). `--ssh-agent` serves only the one-time guest-side
steps; the tunnel unit has no agent.

`relay` is the one subcommand that is **not** shipped and re-run on HOST as a whole
(§4 of the remote-host design): it runs on the operator's machine, because that is
where the login is. `--on HOST` keeps its meaning — HOST holds the guest — and
`relay` uses it two ways: the guest-side steps are run **on HOST** by the ordinary
`--on` mechanism, and the tunnel unit uses HOST as its jump.

- `relay up`: make the relay key if absent; add its public half to HOST's
  `authorized_keys` (a line with the restrictions of §4, through the operator's usual
  ssh to HOST: this is a change to the operator's account on HOST, and `relay down`
  removes it); then, on HOST by the `--on` mechanism, run the guest half — an internal
  subcommand `relay-guest install --pub <the public key> --env <the two variables>`
  that, as the guest's admin account, installs the key line, the sshd drop-in and the
  `.env` file and sets `HARNESS_SANDBOX_RELAY_SOCKET` in the guest's `sandbox.conf`
  (neither argument is secret; `relay-guest remove` undoes it); then
  write both user units on this machine and `enable --now` them; then check that
  `G` in the guest answers (through HOST).
- `relay down`: stop and disable the tunnel unit for this guest (and the relay unit
  when `systemctl --user list-units 'kvm-runner-tunnel-*'` shows none left); remove
  the key's line from HOST and, with `relay-guest remove`, its line, the `.env` and the
  setting from the guest, so the guest returns to refusing.
- One relay and one `H` per operator machine; one tunnel unit, and one `G` inside that
  guest, per guest.
- `relay status`: both units' state, whether `H` answers locally, whether `G`
  answers in the guest, and when the relay last refreshed the login.

## 6. Approaches

| | A. `ssh -R` unix socket to unix socket (chosen) | B. the harness's remote port forwarding |
|---|---|---|
| parts on the operator's machine | relay unit, tunnel unit | relay, a carrier task, a `forward -R` client kept alive |
| parts in the guest | none new (sshd) | a TCP-to-unix bridge, a TCP listener mode in the relay |
| needs a code change | `--parent-pid` optional; wrapper accepts an external socket | those, plus a relay TCP mode |
| authentication | ssh, with a key limited to forwarding | the harness's own |

A because both ends already have ssh and it carries the unix socket as it is. B's
forward is per task and needs a task to attach to before the agent exists.

**B is a follow-up experiment, not rejected** (operator, 2026-12-18: the dependence on
ssh is a reason to try it). What was read about it: `harness-cli forward -R
<runner port>:<client host>:<port> <task-id>` has the runner listen and connections dial
back to a client-side host:port; TCP only, and a task id is required. So B needs, beyond
the core: a TCP listening mode in the relay on the operator's machine, `relay-link`
dialing `tcp:` in the guest, a long-lived carrier task on the guest's runner, and a unit
on the operator's machine keeping `harness-cli forward -R` up. Its authentication can be a
credential task (`credential keygen` on the operator's machine, `--caps forward_remote`
limited to the carrier task and one port by `--scope-for` / `--grant-condition`), which
removes the operator PSK from that unit — but a credential expires (`--ttl` is required,
at most 90 days), and `credential rekey` needs `credential_issue`, which a credential
itself cannot hold, so renewal is the operator's, and an unrenewed one ends the carrier
silently. What B removes: decision 11 (the change to the operator's account on HOST), the
sshd drop-in, the tunnel key and its `known_hosts`. What it adds: the relayed requests
(prompts and replies, carrying the placeholder token and not the real one, which the
relay adds after the forward) cross the harness server, where a holder of `forward_tap`
can read them.

Not measured, and what the experiment measures before B replaces A: (1) a streamed reply
through `forward -R` over the guest runner's relayed connection (the one a via record
keeps), without stalls or cuts; (2) whether the forward returns by itself after the
guest runner's or the server's restart, or only by restarting the client; (3) the renewal
procedure for the credential and what shows when it lapses. The experiment can be run
without code: a stand-in TCP server on the operator's machine in place of the relay.

## 7. Testing

- Go: `relay` with no `--parent-pid` keeps serving after the starting process
  exits; with it, behaviour is unchanged; `relay` answers `/__relay/health` with 200
  and contacts neither the provider nor the credential source for it
  (`relay_unix_test.go`). `relay-link` dials its target afresh per connection: a
  target socket replaced between two connections is followed, a missing one is a
  refused connection and not a hang, and it exits with its parent.
- `scripts/sandbox/test_history_window.py`: with `HARNESS_SANDBOX_RELAY_SOCKET` the
  wrapper does not start a relay, does not read `~/.claude/.credentials.json`, mounts
  `G`, takes the two variables from the `.env` file, and **refuses** (exit 2, no
  container) when `G` is missing or does not answer; a negative control removes the
  refusal and the test fails.
- `test_kvm_runner.py`: the unit text and ssh argv (`-N -T -R`, the key, the
  `ProxyCommand` hop with the same key, the options), the `authorized_keys` lines (exactly `restrict,port-forwarding,command="false",permitopen="127.0.0.1:1"`,
  and on HOST `permitopen` to the guest's port), the
  sshd drop-in, `relay down` removing what `up` added, nothing in any generated
  text or argv carrying a token or the login file's contents.
- Live, once, on a real guest (README procedure): `relay up`; a sandboxed claude
  one-shot answers through it; `systemctl --user stop` the tunnel and the same
  one-shot is refused with the message; start it and it answers again; a killed ssh
  (not a clean stop) leaves a stale socket and the next tunnel still comes up; **a
  container started before a tunnel restart answers again after it** (the case a bare
  bind mount of `G` fails); an interactive claude session is opened once and its first
  screen noted (the guest has no `~/.claude.json`; whether that matters is not
  measured, and the account's email and id are not copied to seed one); `relay down`
  leaves the guest refusing and HOST's `authorized_keys` as it was. Run 2026-12-18 with
  the operator present, every item as described (the results are in the README). Two
  more were found and fixed: `relay down` left the tunnel's socket in the guest, and the
  reload tried `ssh.service` first, which printed an error on every up and down on Arch.

## 8. Left to the builder

Unit and key file names and directories; the exact socket paths `H` and `G`; whether
`permitlisten` works for a unix socket (§4); the wording of the refusal; how
`relay status` reads the last refresh; the link's buffer sizes and timeouts.

## 9. Decisions

| # | Decision | Decided-by |
|---|---|---|
| 1 | The login stays on the operator's machine; the guest holds none | operator, 2026-12-17 |
| 2 | An `ssh -R` unix-socket tunnel (approach A) | operator, 2026-12-17 |
| 3 | A dropped tunnel means the agents cannot reach the provider; no fallback | operator, 2026-12-17 |
| 4 | A dedicated tunnel key limited to forwarding, not the guest key | author |
| 5 | `relay` runs on the operator's machine and uses `--on` for HOST | author, from §5 |
| 6 | The two non-secret variables are copied into the guest once, by `relay up` | author: reading them needs the login file, which is not there |
| 7 | The wrapper refuses, rather than starting, when the relay does not answer | author (the injection design's "never a silent fallback") |
| 8 | A per-container link re-dials `G` per connection, instead of mounting `G` | author, after the builder check: a file mount pins the inode and a re-made tunnel leaves a running container with a dead socket |
| 9 | The relay answers `/__relay/health` itself | author: a connect to `G` succeeds whenever sshd's listener exists, with the relay behind it dead |
| 10 | One dedicated key authorizes both hops, each line restricted (`permitopen` to the guest's port on HOST) | author |
| 11 | `relay up` adds a restricted line to HOST's `authorized_keys`; `relay down` removes it | operator, 2026-12-18 (a change to the operator's account on HOST) |
| 12 | The tunnel unit has no ssh-agent; `--ssh-agent` serves only the one-time guest steps | author |
| 13 | `.claude.json` is not seeded in the guest (it carries the account's email and id) | author; the live check notes whether an interactive session needs it. Live check of 2026-12-18 (claude 2.1.352): it does not. The session opened at the prompt and answered |
| 14 | Start with A (ssh); keep the carrier a replaceable layer (§4 "The seam"); try B afterwards, by the experiment in §6 | operator, 2026-12-18 |
| 15 | `relay-link --to` is spelled `unix:<path>` so that a `tcp:` target can be added without touching the wrapper | author |
| 16 | The key's lines carry a forced command (`command="false"`) as well as `restrict`: `restrict` does not stop a command, and the anti-goal is a key that can run one. Corrects an earlier line of this design that said it did | author, found 2026-12-18 while explaining the line to the operator (sshd(8)) |
| 17 | The hop to HOST is an explicit `ProxyCommand` carrying the relay key, not `-J`. Reverses this design's earlier `-J`: measured that `-J` passes none of `-i` / `-o` to its own hop, so decision 10's one-key-two-hops would not have worked | author, found 2026-12-18 while writing `relay up` (`ssh -vv -J`: "Setting implicit ProxyCommand from ProxyJump: ssh -l <user> -vv -W ... <host>") |
| 18 | `relay` needs `--on HOST`: the login is on this machine and the guest is on HOST. Run on the machine that holds both, it refuses with that sentence | author (a local mode has no hop and no HOST line to edit; not asked for) |
| 19 | The guest half writes the key line, `.env` and setting into the AGENT's home (the tunnel logs in as it and the wrapper runs as it), through `sudo -u` when the admin account is another one (`--no-agent-sudo`); the sshd drop-in is root's | author |
| 21 | Final review, 2026-12-18: (a) **one relay key per guest** — sshd applies the first `authorized_keys` line a key matches, so a second guest behind the same HOST on a shared key would be held to the first line's `permitopen` (from sshd's documented behaviour, not run with two real guests); `install` replaces the line carrying the guest's marker comment instead of adding beside it, and `remove` deletes by marker; (b) both lines carry `permitlisten="127.0.0.1:1"`: measured, a TCP `-R` is then refused and the unix `-R` the tunnel makes still works (a unix socket cannot be pinned, decision 20); (c) the guest's account and socket path are HOST's (`ssh HOST id -un`), not the operator machine's `$USER`; (d) the service relay takes the same refresh lock file as the wrapper's per-container relays (the refresh token rotates on every use); (e) the unit names `claude` as found on PATH, not its resolved target, which a version-specific install path loses on update | author, from the whole-branch review |
| 20 | The guest's line also carries `permitopen="127.0.0.1:1"`: with `port-forwarding` on, the key could otherwise open a connection from the guest to anything the guest can reach, its own loopback services included. The tunnel only listens (`-R`), which `permitopen` does not govern. Extends decision 16's line (its "exactly" text) | author, measured 2026-12-18 (§4): `-R` of a unix socket still works, `-W` / `-L` through the key is refused |
