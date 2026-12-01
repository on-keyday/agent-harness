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

- `ProxyRequest` carries only `task_id` (`runner/protocol/message.bgn`), checked
  against the runner's own task registry (`Session.HasTask`). The id is claimed,
  not proven, and task ids are not secret: every board message carries the
  sender's in `from`.
- A remote host that knows a live task id gets the runner to install a
  forwarding entry to the server (`ep.SetProxy`). The server's PSK / AuthTicket
  check still refuses it, so this is not impersonation.
- Each request holds the session's one in-flight chained-relay slot
  (`Session.BeginChainedRelay`) until the server answers or 10 s pass. A
  legitimate agent that asks meanwhile gets `InternalError`, and
  `cli.DialViaProxy` retries only `IdCollision`, so its command fails.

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

## 5. Out of scope

A non-task client on a runner's host (for example a daemon holding a
`credential new --caps notify` credential) cannot use the proxy: its task id is
not in the runner's registry, so `HasTask` answers `UnknownTask`. Reverse-dial
removes its other route to the server. How to let it through is NOT DECIDED;
this change neither helps nor hinders it.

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
