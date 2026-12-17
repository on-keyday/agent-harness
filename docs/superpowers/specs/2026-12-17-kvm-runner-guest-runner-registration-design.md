# kvm-runner: a guest's runner the server dials into — Design

Date: 2026-12-17

Status: DECIDED (operator, 2026-12-17): the short design in "Design" below, with the
registration through a listening runner already registered (`--via`) as the route to try
first. A small change; its plan is `docs/superpowers/plans/2026-12-17-kvm-runner-guest-runner-registration.md`.

## Intent and problem

A guest on a machine whose network lets nothing back out to the server (the operator's
server is elsewhere and the site's firewall forbids connections to it) cannot register
its runner the way `kvm-runner.py runner up` does, which dials out with `--server-cid`.
Without a registered runner no task reaches the guest, so the sandbox kit and anything
built on it (the relay tunnel, `2026-12-17-sandbox-relay-tunnel-design.md`) have
nothing to serve. The harness has the other direction already: `agent-runner --listen`
(the server's key is required; the host must be unspecified or loopback) and
`harness-cli server dial-runner [--via <registered runner id>] <cid>`, where the
named runner relays and the target need not be reachable from the server. What the
tooling lacks is a guest that listens and a path to its port.

Measured 2026-12-17, on the machines this was designed for: an already-registered
listening runner on the same LAN as the guest's host reaches that host's LAN address,
including a port newly bound there; the host has no firewall of its own in the way.
From the harness's own help and `docs/operations.md` (read, not run here):
`server dial-runner` is **one-shot** — it must be run again when the connection ends —
and the lasting form is a dial record, `runner dial add`, which takes no `--via`: the
server itself must reach the candidate address, so a record needs a route the server
can use (a router rule, as for the already-registered listening runner), not only the
LAN. Both `server dial-runner` and `runner dial` need `runner_admin`; `runner enroll`
needs `runner_enroll`. Not measured: that `--via` accepts this target.

## Goals, non-goals

- A guest's runner started in listening mode, reachable on one LAN address of its host.
- `kvm-runner.py` prints the operator's two commands (enroll the runner's key; dial it
  `--via` a registered runner) and does neither: they need the operator's authority.
- Non-goals: the router, a listening port on any address but the one named, the
  relay tunnel, anything that makes the guest dial out.

Anti-goals: the guest's port on every interface of its host (that host carries a public
address on its loopback); a listening runner that takes any dialer as its server (the
runner refuses that without the server's key, and so does this tool).

## Design

1. `up --forward-runner ADDR:PORT` forwards `ADDR:PORT` on the guest's host to the
   guest's `PORT` (passt `portForward`). `ADDR` is one IPv4 address and may not be
   unspecified (`0.0.0.0`). On a new guest it joins the interface's network arguments; on
   an existing one the domain is redefined and restarted, refused while a task is
   running (the guard `up --share` already uses), and a no-op when the forward is there.
2. `runner up --listen PORT --server-pubkey-file FILE` starts the slot with `--listen
   0.0.0.0:PORT --server-pubkey-file <guest path>` in place of `--server-cid`; the two
   are exclusive, and `--listen` without the key file is refused. `FILE` (default:
   `$HARNESS_SERVER_PUBKEY_FILE`) is the server's public key, a path on the machine the
   script runs on, copied to the guest; under `--on` it is shipped like `--bin-dir`.
3. After a successful start it prints the enrolment command and
   `harness-cli server dial-runner --via <id of a registered listening runner>
   ws:ADDR:PORT-*` (once; run again after a reconnect), and the lasting form,
   `harness-cli runner dial add --key <prefix> --label NAME ws:<an address the server
   itself reaches>:PORT-*`, with the note that it needs a route for the server (a
   router rule) that this change does not make.

## Testing

Offline: the forward in a new guest's network argument and added to an existing
domain's XML (idempotent, refusing an unspecified address), the argv with `--listen`
and with `--server-cid`, their exclusion, the key file required with `--listen`, the
file shipped and rewritten under `--on`. Live, on the trial guest: the forward
accepts a connection from the listening runner's machine; the two commands are run by
the operator; `harness-cli ls` lists the guest's runner; after a drop of the guest's
runner the one-shot registration is gone until `server dial-runner` is run again (what
the docs say; it is checked, not assumed).

## Decisions

| # | Decision | Decided-by |
|---|---|---|
| 1 | Reach the guest through a registered listening runner (`--via`) first | operator, 2026-12-17 |
| 2 | The forward binds one named LAN address, never all | author |
| 3 | The tool prints the registration commands and does not run them | author: they need the operator's authority |
