# The direct route through NATs, and what each runner can be reached by

Status: accepted by the operator to be built (2026-12-31). Read against main df8cb706
and objtrsf 7636434.

## 1. Intent

`--route direct` believes one address per end: the one the server sees. The runner
sends probes to it, and the client dials. `nat-matrix` (`scripts/netem-lab/README.md`)
measured where that gets through: 20 of 31 arrangements. It also needs both ends'
connections to the *server* to be udp, so a fleet on ws has no direct route at all.

And nothing says beforehand whether it will work. One finds out by trying, and a
failure says "no answer within 10s".

**Goals**

1. `direct` finds a path wherever ordinary hole punching can: 25 of the 31 (§7).
2. It works whatever transport the ends use toward the server.
3. An operator can ask which routes reach a runner, and why one does not.

**Non-goals:** relaying packets when no path exists (`forwarded` is that); guessing
ports; moving a live connection to another address; browsers, which have no udp;
a tcp variant.

**Failure even if it works:** a route is replaced by another without saying so; a
runner can be made to send traffic at a third party; `ls` says "direct works" from
something nobody tried.

## 2. How it works

```
client                    server                     runner        observers
  | prepare_direct(task) --> |                          |
  |                          |-- gather(attempt) -----> |
  | <-- attempt, observers --|                          |
  | -------- "what address do you see?" ---------------------------> |
  |                          |                          | ----------> |
  | <------- "udp A:p" --------------------------------------------- |
  | request(route=direct, attempt, my candidates) ----> |
  |                          |-- authorize(grant, slot, client's candidates) -> |
  |                          | <-- ok, runner's candidates --------------------- |
  | <-- grant, slot, runner's candidates                |
  | <=========== checks, from both ends to every candidate =========> |
  | ---- key exchange and grant, on the pair that answered --------> |
```

**A socket for direct only.** Each end opens a udp endpoint the first time it takes
part in a `direct` attempt, and closes it after 10 minutes without a connection or an
attempt. The control connection stays as it is, ws included. A runner nobody dials
directly opens nothing. Every step below uses that one socket: a NAT's mapping belongs
to the socket, so an address learned through another one is worth nothing.

**Candidates.** At most 8 from each end, in this order:

| Kind | Where from | What it is for |
|---|---|---|
| observed | an observer's answer | the outside of the NAT |
| local | the host's own global-scope addresses, IPv4 and IPv6 | one network, a VPN, IPv6 without NAT |
| learned | the source address of a check that arrived | a NAT that gives every destination a new port |

Loopback, link-local, multicast and unspecified addresses are never offered, and
dropped when received.

**Observers.** Something outside the NAT has to say what it sees. Two may:

- the server, if it has a udp listener;
- a runner whose owner says so: `observer = "host:port"` in its roots file, the address
  at which others reach its udp listener.

Every observer is asked. An end needs one outside *its own* NAT, and neither end nor
the server knows which that is: a server at home shows a client at home its inside
address and is right for a runner elsewhere, and the reverse holds for an observer
elsewhere. A wrong answer costs one candidate that does not respond. Two observers that
report different ports for one socket show a NAT of the kind that changes the port;
§4 prints it.

**Checks.** Each end sends to each of the other's candidates at 0, 50, 150, 350 and
750 ms, then every 500 ms, for 5 s from its start. An end that receives a check with
the attempt's token answers it to where it came from, and adds that address as a
learned candidate. The client takes a pair once its *own* check was answered, since
that alone shows both directions; it waits 50 ms more for a quicker one, and dials the
address on the same socket. The runner goes on checking until the connection arrives,
which keeps its side open.

**When nothing answers** in 5 s the request fails. The error names what was tried
(kinds and counts, and whether an observer answered) and that `forwarded` is there. No
other route is taken instead.

## 3. Wire

**objtrsf**, one packet kind beside `probe`:

```
format PathCheck:
    kind  :PathCheckKind      # request, response
    token :[16]u8
    observed_ip   :IPAddress  # response: the address the request came from
    observed_port :u16        # request: zeros, so that both have one size
```

It is sent with connection id 0, which is never a slot, so no forwarding entry of a
relay matches it. `Probe` stays for what uses it; its fields say nothing about which
attempt it belongs to, and its MAC field is not a place to put a token.

The endpoint answers a request only for a token it was told to expect, until a time it
was told, and drops any other in silence. A request and its answer have one size, so
an observer or a runner amplifies nothing.

The endpoint also takes a filter for new connections (§5, S2).

**harness**

- `TaskControlKind.prepare_direct`: task id → `attempt :[16]u8`, `observers[]` of
  (address, token).
- `RunnerRequestType.gather_candidates`: attempt, observers. Answered by the
  candidates in `authorize_data_plane_response`, which waits for them up to 700 ms.
- A `DirectOffer {attempt, candidates[]}` on the three requests that name a route
  (file transfer, listing, port forward) and on `authorize_data_plane`; the runner's
  candidates and a check token in the answers.
- For an observer that is a runner: `expect_path_checks`: tokens and until when.

One candidate is at most 20 bytes, so 8 fit a control datagram beside the largest of
these messages; the budget test of each gets a case with 8.

`punch_target` and `runner_cid` are what a client or a runner from before this uses.
The server keeps answering those as today while either end lacks the feature bit, for
the length of an update of the fleet; then both go (§6).

## 4. Which routes reach a runner

Two different claims, never merged into one word:

**What the listing knows without trying.** `ls`, `ls --json`, the TUI's runner detail
and the WebUI's runner card gain `routes=`: for each route `ok`, or why not: the
runner's setting, a build that does not know it, a browser asking (`direct`). For
`direct`, `ok` is spelled `untried` until something was tried.

**What was tried.** `harness-cli runner reach <runner>...` (no name: every runner in
reach, at once) runs §2 up to the checks and carries nothing:

```
RUNNER  splice  forwarded  direct
alpha   ok      ok 41ms    ok 2ms   local (same network)
beta    ok      ok 38ms    ok 9ms   observed; this end's port is the same for every destination
gamma   ok      ok 44ms    none     tried 3 of ours x 2 of theirs; its port changes per destination
delta   ok      ok 40ms    refused  its file_and_forward_routes is no-direct
```

`--json` has every pair with its kind and time. The server keeps the last outcome for
each (client host, runner) in memory, a real transfer's included; `ls` shows it with
its age as `direct=ok(9ms, 3m ago)`. After a restart it is `untried` again, not a
remembered success.

`forward ls` names the kind of path a standing direct forward took and its round trip.

| Surface | `routes=` and the last outcome | `reach` |
|---|---|---|
| CLI | `ls`, `ls --json` | the verb |
| TUI | runner detail | a key there, and the command line |
| WebUI | runner card | the outcome that others got. The browser cannot check a udp path; the card says so instead of offering a button |

Authority: `reach` learns what a `direct` transfer to a task on that runner would, and
makes the runner send the same packets. It therefore takes what such a transfer takes:
a capability that names a route, over at least one task there, or the operator.

## 5. Security

- **S1. Making a runner send to a stranger.** The client names addresses and the
  runner sends to them. Bounds: 8 addresses, at most 15 packets each, some 45 bytes, 5
  s, 4 attempts at once per runner, from a caller who may already transfer files there.
  What is sent is fixed but for the token. `no-direct` refuses before the first packet.
- **S2. Who may open a connection on the direct socket.** Until now a host firewall's
  state decided (S6 of the 2026-09-06 probe document). The endpoint now drops a key
  exchange from an address that did not complete a check of a live attempt. The grant
  is checked after it as before.
- **S3. A forged answer** needs a 128-bit token. One read off the path can point the
  client at a wrong address; the key exchange and the grant then fail there. It is a way
  to prevent a transfer, which someone on the path has already.
- **S4. Disclosure.** Each end learns the other's local addresses, and so does the
  server. `no-direct` prevents it for a runner; a client that minds does not name
  `direct`. The CLI's help and the setting's dialog say so.
- **S5. The server is trusted** to introduce the two ends, as Amendment 1 of the data
  routes document says. This changes nothing about it.

## 6. Order of work

Each step is usable and testable by itself.

1. objtrsf: `PathCheck`, the token table, the connection filter.
2. The wire of §3 in one change, with the server's side and a feature bit in both
   hellos.
3. Client and runner: the direct socket, gathering, checks. `nat-matrix` gets an
   observer outside both NATs, and a run with ws toward the server.
4. `reach`, `routes=`, the last outcome, on the surfaces of §4.
5. Real networks, then remove `punch_target` and `runner_cid`.

Server first, then runners, then clients; a mixed pair behaves as today.

## 7. What must be true at the end

`nat-matrix` gives exactly this for `direct`, with an observer outside, over udp and
over ws toward the server. Bold is what changes:

| server | client | `none` | `firewall` | `open` | `port-restricted` | `symmetric` |
|---|---|---|---|---|---|---|
| outside | `none`, `open` | yes | yes | yes | yes | **yes** |
| outside | `firewall`, `port-restricted` | yes | yes | yes | yes | no |
| outside | `symmetric` | yes | no | yes | no | no |
| client's network | `port-restricted` | yes | **yes** | yes | **yes** | no |

Both behind one NAT: **yes**, by local addresses.

The six that stay "no" have one end whose port changes per destination and another
that lets in only a port it has sent to. Neither can name the port to the other.

Also: a failed attempt ends within 6 s and names what was tried; a check with an
unknown token gets no answer; a key exchange without a check is dropped; `no-direct`
sends nothing; with S1's bounds removed one at a time a test fails; on one network
`direct` starts no more than 100 ms later than today.

## 8. Known limits

- **A runner behind a relay** (`--via`) has a socket of its own under this, so
  `direct` can reach it. It needs an observer outside the network the relay stands in:
  the relay itself sees the inside address. Until then it is refused (the commit "a
  runner behind a relay takes `forwarded`").
- **Outbound udp may be blocked** where the runner stands. The reason a server dials
  such a runner is often that very rule. Then no candidate answers, and `reach` says so.
- **A mapping that changes under a live connection** ends it, as today.
- The NATs of the matrix are Linux's. §6 step 5 is there for that.

## 9. Decisions

| # | Decision | By |
|---|---|---|
| N1 | build hole punching in the harness instead of relying on a VPN | operator, 2026-12-31 |
| N2 | show which routes reach a runner | operator, 2026-12-31 (what is shown and where: this spec) |
| N3 | a separate udp socket for direct, opened when first needed. The other way, the control connection's own, needs every runner and client moved to udp | this spec |
| N4 | observers are the server and runners that opt in. A public STUN server would show a third party who connects, and need a second protocol on the socket | this spec |
| N5 | the client alone dials; both ends check. One side deciding avoids two connections meeting | this spec |
| N6 | no fallback to another route, and no `auto` word | this spec, after the 2026-09-06 one |
| N7 | what the listing infers and what was tried are kept apart | this spec |

## Amendment 1 (2026-12-31): what building step 1 changed

- **`PathCheck` has one more field, `seq :u8`,** the asker's count of requests to that
  address, which the answer repeats. §2 sends several requests to one address and takes
  the quicker pair, and §4 prints a time per pair. Without a number an answer cannot be
  told apart as that of the first request or of the third, so the time would be off by
  the gap between them (50 to 500 ms), most of all where the first ones are lost at a
  NAT that is not open yet.
- **An endpoint can be closed.** §2 closes the direct socket after 10 minutes; objtrsf
  had no way to, by intent. `transport.OpenUDPSocket` returns an endpoint that owns its
  socket and has `Close`; every other endpoint lives as long as the process, as before.
- **A path check is looked at before the forwarding table.** §3 relies on connection id
  0 never being a slot. A control connection's id is drawn at random and may be 0.
- **"Completed a check" (S2) means: a request with a token this endpoint answers came
  from that address.** The client dials once its own request was answered, and the
  runner may not have an answer to its own by then. A token that an end only asks an
  observer with lets nobody in.
- **An answer counts only from an address that was asked.** Another address that answers
  shows nothing about the way there.

## Amendment 2 (2026-12-31): decided or changed while building steps 2 to 4

- **`Probe` goes too, in step 5 (operator, 2026-12-31).** Together with `punch_target`
  and `runner_cid`, objtrsf loses packet kind 0x67, the formats `Probe` and
  `MacAddress`, `SendProbe`, `GetProbeInfoChannel`, `WaitProbeInfo`,
  `AutoRespondProbes` and `ProbeInfo`. §3's "`Probe` stays for what uses it" holds until
  then and no longer: `punchToward` uses it while old and new builds meet.
- **Neither hello has a feature bit.** A runner sends `direct_socket` once its hello was
  answered, and again when `observer` changes in its roots file; a client shows what it
  can do by sending an offer. A build that does not know either message ignores it, so
  the handshake, which every upgrade goes through, stays as it was.
- **An old server answers `prepare_direct` with nothing,** so the client asks twice, one
  second apart, and then sends the request of before. The two seconds are paid only
  against an old server.
- **`prepare_direct` and `runner_reach` are never answered with a permission denial.**
  A denial is recorded as a request for that capability, and nobody asked for one: a
  route was asked for. They answer `not_found` and `runner_offline`.
- **At most four observers:** the server and up to three runners, one per address, never
  the runner that is the target. Each has a token of its own per end.
- **An observer must listen on udp** (`--udp-listen`). It is asked on that port, and a
  runner that only dials out has none that others can be told. Without it, `observer`
  is logged as not offered.
- **An end offers at most six addresses, three observed and three local,** and sends to
  at most eight: the two left are for addresses it learns from packets that arrive.
- **An observed address that is an own interface's is named `local`.** `local` thus
  means "that end's own address, nothing translates it", which is one network or an end
  that is reachable from outside as it is.
- **`runner reach` prints an ID column** after the name of §4's example: two slots of one
  machine share a host name.
- **A client waits up to 500 ms for the server to take the outcome** at the end of a
  transfer. A CLI ends right after it, and without the wait the outcome was lost with
  the connection. A standing forward reports without waiting.
- **`routes=` has five words:** `ok`, `refused`, `old-build`, `untried` and
  `not-from-a-browser`; `direct` has the last outcome in place of `untried`.
- **"Client host" is the address the server sees the client at.** Machines behind one
  NAT therefore share their last outcome, and it is not marked as another's.
- **`runner reach` says `failed`** where a try did not come to an end (the runner is
  already busy with four attempts, its socket did not open), apart from `refused`,
  which is the setting's. One runner's failure leaves the others' rows as they are.

## Amendment 3 (2027-01-01): the runner being reached observes for the client

Changes Amendment 2's "never the runner that is the target" (operator approved,
2027-01-01).

- **Case found on a real network.** The client reaches the server over a VPN, the
  runner is not on that VPN, and its firewall lets in only what answers a packet it
  sent. The server sees the client's VPN address, so nobody names the client's outside
  address, the runner never sends to it, and nothing opens the runner's firewall. The
  same holds for a client on the server's own network.
- **The runner itself can name it.** It stands inside its own NAT and so is no observer
  for itself, but it is outside the client's. With `observer` in its roots file it is
  now named to the client, before the other runners, and answers the client's token
  only. Nothing changes on the wire or in the runner.
- **What it needs:** one udp port of the runner that the client can send to. The rest of
  its firewall stays closed. Where not even that is open, the client's outside address
  has to come from another observer.
- **The runner's detail in the TUI lists the addresses tried** after `r`. Until then only
  `runner reach --json` on the command line did.
