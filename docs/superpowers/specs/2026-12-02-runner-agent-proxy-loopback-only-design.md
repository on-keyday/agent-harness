# A listening runner serves agent-proxy requests from loopback only — Design

Date: 2026-12-02

Amends `2026-05-22-server-mode-runner-reverse-dial-design.md`, "Trust / 認証モデル":
that section takes the agent↔runner leg to be localhost-only, and nothing
enforced it. This change enforces it.

## 1. Problem

`agent-runner --listen` / `--udp-listen` opens ONE socket that takes three kinds
of peer, told apart by the first message (`handleAcceptedConn`,
`runner/listen.go`):

- `DialGreeting`: the server's reverse dial;
- `AgentProxyControl`: an agent on this host asking for the Phase B proxy;
- `PskAuth`: a client redeeming a data-plane grant (checked against the grant,
  from any source, by design).

A reverse-dial deployment exposes this socket to the server, and over a public
address (a VIP forwarded at L4 to the runner) that means to the internet. The
agent-proxy path then accepts requests from anywhere:

- `ProxyRequest` carries only `task_id` (`runner/protocol/message.bgn`), then
  checked against the runner's own task registry (`Session.HasTask`, removed by
  §5.1). The id is claimed, not proven, and task ids are not secret: every board
  message carries the sender's in `from`.
- A remote host that knows a live task id gets the runner to install a
  forwarding entry to the server (`ep.SetProxy`). The server's PSK / AuthTicket
  check still refuses it, so this is not impersonation.
- Each request held the session's one in-flight chained-relay slot
  (`Session.BeginChainedRelay`) until the server answered or 10 s passed. A
  legitimate agent that asked meanwhile got `InternalError`, and
  `cli.DialViaProxy` retries only `IdCollision`, so its command failed. §5.2
  removes the one-slot limit.

## 2. Decision

DECIDED (operator, 2026-12-02): a listening runner serves agent-proxy requests
only from a loopback source. Always on; there is no flag to turn it off.

### 2.1 The check on each request

`handleAgentProxyConn` first calls `agentProxySourceAllowed` on the accepted
connection's ConnectionID: allowed iff `Addr.Addr().Unmap().IsLoopback()`
(127.0.0.0/8, ::1, and IPv4-mapped 127.x). The address is the peer as the
socket saw it: for WS the TCP peer (`http.Request.RemoteAddr`, objtrsf
`transport/websocket.go`), for UDP the datagram source.

A refused request is logged at Warn with the remote ConnectionID and the
connection is closed. No `ProxyEstablishResponse` is sent: §2.2 guarantees this
runner's own agents arrive from loopback, so a refused peer is never one of
them, and the wire stays unchanged.

### 2.2 The check at startup

The agents learn where to dial from `HARNESS_PROXY_VIA_RUNNER`, which
`BuildAgentEnv` derives from the listen address via
`rewriteProxyViaForLocalDial` (0.0.0.0 / empty host → 127.0.0.1, :: → ::1,
anything else unchanged). An agent dialing a non-loopback address of its own
host arrives FROM that address and §2.1 refuses it.

So `ListenAndServe` derives ProxyVia before binding and calls
`checkProxyViaDialsLoopback`: rewrite as `BuildAgentEnv` does, resolve the host
(a name is resolved the way the agent will), and return an error unless the
result is loopback. `cmd/agent-runner` exits 1 with that error. The help text of
`--listen` / `--udp-listen` states the rule.

ProxyVia comes from `--listen` when it is set, otherwise from `--udp-listen`
(`deriveProxyVia`), and the same check applies to either.

That holds only because both legs bind the host they are given. The UDP leg did
not: objtrsf's `UDPEndpointEx` took a port and always bound `[::]`, so a
`--udp-listen` host was silently dropped, on the runner and on the server. It
now takes a `netip.AddrPort` and passes it to `net.ListenUDP`;
`connauth.UDPListenAddr` resolves the flag's value for both daemons. An empty or
unspecified host (`:p`, `0.0.0.0`, `::`) still binds `[::]` dual-stack (measured
2026-12-02: Go binds `[::]` for all three, and each takes 127.0.0.1 and ::1);
any other host binds only that address.

### 2.3 Decisions taken while implementing

These were not put to the operator; each says what it forbids.

- **No opt-out flag.** It would be needed only by a runner whose listen host is
  a specific non-loopback address. No registered runner slot on the fleet used
  listen mode on 2026-12-02, and such a configuration is now refused at startup
  with a message, not broken silently. Forbids: binding the proxy-carrying
  listen address to one specific non-loopback interface.
- **No new `ProxyEstablishStatus`.** See §2.1. Forbids nothing a legitimate
  agent can reach.
- **A server's `--udp-listen` with a specific host now binds only that
  address.** It used to take every interface. Forbids: relying on a specific
  host there while being reached at another address of the same machine.

## 3. Alternatives not taken

- **Separate listeners for the server and for agents.** The proxy's forwarding
  (`SetProxy`) works only between connections of ONE objproto endpoint, and
  `transport.MultiLegEndpoint` allows one leg per transport. Two WS ports in one
  endpoint are refused; the split would have to be by transport (for example,
  server over UDP and agents over loopback WS), plus a per-leg filter on the first
  message kind anyway. Larger, and it constrains the deployment's transport.
- **A Unix-socket leg for agents.** objtrsf has no such transport. Its
  `StreamLeg` could carry one, but a socket path does not fit a ConnectionID's
  `netip.AddrPort`.

## 4. Limits

- **An L4 forwarder on the runner host that connects to 127.0.0.1** makes every
  external peer look loopback, and §2.1 passes it. Point the forwarder at a
  non-loopback address of the host, or forward with DNAT, which keeps the source.
- **Other users on the same host** still reach the proxy. That is the existing
  premise (their requests still fail at the server without an AuthTicket).
- **An agent in its own network namespace** (a sandbox that does not share the
  host's) would arrive from a non-loopback address. It could not reach the
  host's 127.0.0.1 before this change either. Not verified.

## 5. A non-task client on the runner's host

DECIDED (operator, 2026-12-02), replacing this section's earlier "NOT DECIDED".

A daemon on a runner's host that holds a credential (for example
`credential new --caps notify`) had no route through the proxy: its task id is
not in the runner's registry, so `Session.HasTask` answered `UnknownTask`.
Reverse-dial removes its other route to the server.

### 5.1 The runner stops checking `task_id`

`validateProxyRequest` no longer consults the task registry, and `HasTask` is
gone. The check authenticated nothing — `task_id` is only claimed, and the
server authenticates whatever comes through (ticket, credential or PSK) — and
with §2.1 limiting requests to this host, what it still stopped was a local
process without a live task id reaching the server, which then refuses it. The
2026-05-22 spec already accepts a local user imitating the proxy ceremony on
that basis. `task_id` stays in `ProxyRequest` for the runner's log line;
`unknown_task` stays in the enum, no longer sent.

The client names a task id from `HARNESS_TASK_ID`, or, without it, from the
credential it carries (`cli.proxyTaskID`). Such a daemon needs
`HARNESS_PROXY_VIA_RUNNER=<the runner's listen cid>` and its credential
(`HARNESS_CREDENTIAL_FILE` or `HARNESS_CREDENTIAL`).

Alternatives not taken: a credential marker in `ProxyRequest` (a wire change the
runner cannot verify either, so it equals this); a runner flag listing allowed
task ids (an extra setting per credential, protecting only against local
processes the server refuses anyway); the server deciding (the largest change,
and only meaningful if it also bound the claimed id to the authenticated one).

### 5.2 Several chained-relay requests per runner

Before the runner installs an agent's forwarding it sends `RequestChainedRelay`
and waits for `ChainedRelayResponse`. That answer carried only a status, so the
runner could match it only by having one request outstanding: a second agent
setting up the proxy meanwhile got `InternalError`, and `cli.DialViaProxy` does
not retry that. A daemon and the runner's agents sharing the proxy makes this
likely, not rare.

Wire change: `ChainedRelayResponse` gains `slot_id`, echoing the request. The
runner keeps one waiter per slot (`Session.BeginChainedRelay(slot)` /
`EndChainedRelay(slot)`; `DeliverChainedRelayResponse` routes by `SlotId`). The
server's in-flight guard is keyed by (runner connection, slot) instead of by
runner connection, so `another_in_flight` now means "this slot is already being
set up", and the server answers each request on its own goroutine instead of
on the runner connection's message loop, which a chain walk (up to its hop
timeout) used to block.

Skew: an old server sends the answer without `slot_id`, which a new runner
cannot decode, so agent-proxy setup fails until the server is upgraded; nothing
else on the connection is affected. `ChainedRelay*` is not on the path the
harness upgrades itself through, so there is no transition window.

## 6. Tests

`runner/agent_proxy_source_test.go`:

- `TestAgentProxySourceAllowed`: the predicate over v4, v6 and v4-mapped
  addresses.
- `TestCheckProxyViaDialsLoopback`: unspecified, empty and loopback hosts and
  `localhost` pass; a specific IP and an unresolvable name fail.
- `TestListenRefusesNonLoopbackProxyAddr`: `ListenAndServe` with a non-loopback
  `--listen` host returns the error before binding.
- `TestListenAgentProxyAnswersOnlyLoopback`: a real listening runner bound to
  0.0.0.0. A request from 127.0.0.1 is answered (`ServerNotConnected`, as no
  server is connected); one from the host's own non-loopback IPv4 is not
  answered. Skipped on a host with no such address. Negative control: with the
  check disabled the second request is answered and the test fails.

`runner/chained_relay_turn_test.go` (§5): any claimed task id is accepted;
answers for two slots reach their own waiters in either order; an answer after
`EndChainedRelay` is dropped. `cli/proxy_task_id_test.go`: the task id comes
from `HARNESS_TASK_ID`, else the credential, else an error.
`server/chained_relay_handler_test.go` `TestChainedRelay_AnotherInFlight`: the
same slot is refused, another slot proceeds, every answer echoes its slot.
