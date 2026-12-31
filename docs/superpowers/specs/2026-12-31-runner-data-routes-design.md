# Which routes a runner takes, and port forwards off the server

Status: approved (operator, 2026-12-31) and built. Read against main 3d26056e
plus the direct file-transfer work it sits on.

## 1. Intent

`file --route` has had three routes since 2026-09-06
(`2026-09-06-file-transfer-without-server-decrypt-design.md`): `splice`, where
the server reads the bytes; `forwarded`, where it passes packets it cannot read;
and `direct`, where the client dials the runner. Two things were missing.

- Nothing on a runner's side could refuse a route. `direct` gives a client the
  runner's address, and the runner the client's; `splice` lets the server read
  the content. An owner who minds either had no place to say so.
- Port forwards had `splice` only.

**Goals:** a per-runner setting that the runner itself enforces and that takes
effect without a restart; `--route` on port forwards.

**Non-goals:** terminals, exec, git and transcripts, which still pass through the
server; a choice of route in the WebUI (R1).

**Failure even if it works:** a route is replaced by another without saying so;
an operator reads "no-splice" as "the server cannot read anything on this
runner"; a forward that nobody may hold any longer goes on carrying.

## 2. The setting

`file_and_forward_routes` in the runner's roots file:

| Word | Refuses | Which means |
|---|---|---|
| `any` (default; the same as no key) | nothing | as before |
| `no-direct` | `direct` | no client is given this runner's address to dial |
| `no-splice` | `splice` | the server cannot read these bytes; `forwarded` and `direct` go |

The name says its scope. Wherever the value is chosen or shown in detail (the
verb's answer, the TUI's dialog and runner detail, the WebUI's dialog and card),
`DataRoutesOutOfScope` stands beside it: terminals, exec and git still pass
through the server. `ls` has the name and the value alone.

It is a roots-file key because that file is already the runner owner's statement
of what a remote server may make the host do, is reread while the runner runs,
and can be written from a client when the owner opted in (`remote_edit`).

**The runner refuses.** The server holds a copy, reported with the roots, only to
refuse earlier and to name the usable routes. A server that ignores the setting
gets `route_refused` from the runner. What the runner checks:

| Point | Under `no-splice` | Under `no-direct` |
|---|---|---|
| a file request or listing arriving over the server connection | refused | |
| a tcp connection of a `-L`, a `-R` registration, a udp registration over it | refused | |
| `AuthorizeDataPlane` with a punch target | | refused |

**On a change**, what stands and is now refused ends, with the reason: a direct
forward under `no-direct`; under `no-splice` a spliced udp forward and a spliced
`-R`. A spliced tcp `-L` has no runner-side state between connections, so its
next connection is refused. A connection or transfer already open runs to its
end: the setting says which routes the runner takes, and cutting a transfer in
the middle leaves a partial file.

The WebUI asks for `splice` in everything it does, so its file view, preview and
pane do not work on a `no-splice` runner. The setting says so where it is chosen. The TUI's file picker
and editor, which ask nobody for a route, use `forwarded` there.

## 3. Port forwards on the other two routes

`-L`, `-R`, `-W`, udp in both directions: `forward --route splice|forwarded|direct`.

```
client → server   RegisterPortForward(…, route)
server            caps, scope, the setting, the transports     [as for a file]
server → runner   AuthorizeDataPlane(slot, grant{kind = register_port_forward,
                                     direction, protocol, target | bind})
server → client   Ok{forward_id, control stream, grant_id, slot, mtu, runner_cid}
client → runner   one connection, kept for the forward's life
```

- **One connection per forward**, not one per tcp connection: a dial costs
  several round trips, and a cold congestion window each time is what the file
  route pays (the 2026-09-06 spec).
- A tcp connection is a stream on it. It begins with `ForwardStreamHead`, because
  a stream is announced to the far end only by its first byte, and a server that
  speaks first (ssh, smtp) would otherwise wait for ever. udp uses the datagram
  arm that spliced udp forwards use.
- **The target is in the grant.** The client does not send it on the connection,
  so it cannot ask for another one than the server checked.
- `ForwardStreamHead` and the grant name the forward; a stream for another is
  closed.

**What stays with the server:** registration, `forward ls`, `forward kill`, caps
and scope, and the end of a forward when its client or its task loses the right.
All end in the row's teardown, which now also deletes the proxy entry and tells
the runner to close the connection.

| Event | What ends the content connection |
|---|---|
| `forward kill`; `caps set` that narrows; the client's connection to the server ends; the task ends | the server's teardown: `ClosePortForward` to the runner, `DeleteProxy` |
| the runner's connection to the server ends | the runner: nobody could revoke what it holds |
| the setting now refuses the route | the runner |
| the client hangs up | the runner |

**Expiry.** A grant's time bounds how long it may be *redeemed*. A forward that
was opened in time lives as long as its row, however long that is; an unredeemed
one goes when the row does.

**What the server no longer knows.** Bytes, connections, last activity and drops
of these forwards. `forward ls` prints `traffic=unknown`, `--json` prints `null`,
never 0. `forward tap` is refused with the reason.

**No fallback.** A route that cannot be taken is an error that names the routes
that can. `direct` needs udp at both ends, as for files.

**An ip link** (`forward --ip`) uses the datagram arm: one packet is one
datagram, which may be lost or arrive out of order, as an IP packet may. No wire
format was added for it, since the grant carries the whole
`RunnerOpenPortForwardRequest`, its `link` included. Its device is on the
runner's host whatever `--host` says, `forward_link` and the grant's condition
are checked as before, and every row of the table above removes both devices.
Under `no-splice` a link needs `forwarded` or `direct`, like any other forward.

Both devices start at MTU 1100 and follow the path from there, on every route
(R10; the 2026-10-25 spec, Amendment 2). A packet of 1100 bytes needs a datagram
of 1113. Each pair of transports has room for that: udp starts at 1170, the content connection of a ws and a udp end
is set to udp's starting size and stays there, and two ws ends have some 16 KB.
Each end asks its connection before it opens a device, or before the link is
announced, and refuses with both numbers when the packet does not fit.

## 4. Is `direct` worth it for a forward? Measured

The table the file spec used had the client in the server's network namespace, so
`direct` could not be shorter than the others. `netem-lab up --client-host` gives
the client a host of its own. 7 interleaved pushes of one file per route after a
discarded one, udp, median MB/s (stdev):

| path | file | splice | forwarded | direct |
|---|---|---|---|---|
| no delay | 64 MB | 136.1 (3%) | 126.1 (3%) | 145.4 (1%) |
| 2 ms RTT between every two | 32 MB | 100.5 (4%) | 72.8 (6%) | 91.7 (3%) |
| **server 50 ms RTT from each end, client and runner 2 ms apart** | 16 MB | 5.49 (4%) | 2.90 (7%) | **35.19 (1%)** |
| 50 ms RTT between every two | 16 MB | 6.43 (14%) | 3.88 (22%) | 7.31 (19%) |
| 20 ms RTT between every two, 0.5% loss | 8 MB | 8.62 (8%) | 4.22 (10%) | 8.59 (6%) |

Generated, on one otherwise idle machine, with (the knobs of each row in turn:
`--delay 0`; `--delay 1`; `--delay 1 --server-delay 49`; `--delay 25`;
`--delay 10 --loss 0.5`):

```
scripts/netem-lab/netem-lab.py --name routes up --client-host --no-nat --delay 1 --server-delay 49
scripts/netem-lab/netem-lab.py --name routes bench --routes splice,forwarded,direct --size-mb 16 --runs 7
scripts/netem-lab/netem-lab.py --name routes down
```

Read: `direct` is 6.4 times `splice` where the server is far and the two ends are
near, and about level with it elsewhere (the 50 ms row's difference is inside its
spread). `forwarded` is the slowest everywhere it can be told apart, so it is
chosen for what the server cannot read, not for speed. That is reason enough for
`direct` on forwards, and none to change the default.

In the lossy row one push in seven failed on each route (n=6 for its medians),
none of them in the transfer: two `harness-cli` processes waited without end for
the server's answer to their login, and one data connection's handshake was given
up after its 10 s. Each is one datagram, sent once. An earlier run of the same row
hung the same way and was ended by hand; `bench --push-timeout` came from that.

**Through a forward itself.** A tcp service beside the runner, reached with
`forward -L`: 64-byte round trips on one open connection, then one bulk transfer
each way. 7 interleaved runs per route after a discarded one, 50 round trips in
each. `none` is the same service with no harness between.

| path | route | round trip p50 / p95 (ms) | up, MB/s | down, MB/s |
|---|---|---|---|---|
| no delay, 32 MB | none | 0.01 / 0.07 | 7220 (4%) | 7422 (2%) |
| | splice | 0.10 / 0.15 | 169.8 (2%) | 130.1 (9%) |
| | forwarded | 0.07 / 0.11 | 174.0 (3%) | 134.5 (20%) |
| | direct | 0.05 / 0.08 | 197.6 (1%) | 150.5 (17%) |
| 2 ms RTT between every two, 32 MB | none | 2.05 / 2.16 | 821.9 (2%) | 846.2 (2%) |
| | splice | 4.34 / 4.46 | 130.2 (2%) | 130.9 (9%) |
| | forwarded | 4.29 / 4.42 | 106.6 (5%) | 118.4 (6%) |
| | direct | 2.17 / 2.29 | 157.6 (2%) | 168.5 (10%) |
| **server 50 ms RTT from each end, client and runner 2 ms apart**, 16 MB | none | 2.05 / 2.21 | 506.0 (22%) | 555.8 (12%) |
| | splice | 101.86 / 102.15 | 5.84 (3%) | 8.18 (13%) |
| | forwarded | 101.37 / 101.63 | 3.40 (7%) | 6.22 (13%) |
| | direct | **2.25 / 2.47** | **141.6 (2%)** | **163.8 (10%)** |
| 50 ms RTT between every two, 8 MB | none | 50.51 / 50.65 | 15.15 (16%) | 11.90 (19%) |
| | splice | 101.95 / 102.22 | 5.62 (8%) | 6.84 (9%) |
| | forwarded | 101.45 / 101.71 | 3.41 (6%) | 4.83 (5%) |
| | direct | 50.94 / 51.16 | 7.00 (7%) | 9.49 (12%) |

```
scripts/netem-lab/netem-lab.py --name fwd bench-forward --routes none,splice,forwarded,direct --size-mb 16 --runs 7 --pings 50
```

between the same `up` and `down`, with `--delay 0`, `--delay 1`, `--delay 1
--server-delay 49` and `--delay 25`.

Read: a round trip costs the length of the path and about 0.1 ms on top, so
`direct` halves it even where every path is equally long, and here takes it from
102 ms to 2 ms where the server is far. Unlike a file push, `direct` also leads
in rate on every path. `splice` stays the default: it is the one route every pair
of transports has with a tap and a traffic count, and `direct` shows each end the
other's address.

**Through an ip link** at MTU 1100, the same service on the link's own address
(`bench-forward --ip`), 50 round trips in each run; a discarded run first. The
bulk transfer is one tcp connection of the two kernels, across the link:

| path | route | round trip p50 / p95 (ms) | up, MB/s | down, MB/s |
|---|---|---|---|---|
| no delay, 4 MB, 5 runs | splice | 0.09 / 0.13 | 1.15 (8%) | 1.44 (32%) |
| | forwarded | 0.07 / 0.12 | 0.87 (11%) | 1.27 (12%) |
| | direct | 0.05 / 0.11 | 0.74 (10%) | 1.16 (4%) |
| 2 ms RTT between every two, 4 MB, 5 runs | splice | 4.36 / 4.51 | 3.88 (19%) | 4.85 (3%) |
| | forwarded | 4.26 / 4.42 | 3.26 (15%) | 3.93 (11%) |
| | direct | 2.20 / 2.30 | 2.36 (9%) | 3.69 (16%) |
| **server 50 ms RTT from each end, client and runner 2 ms apart**, 4 runs | splice | 101.75 / 102.03 | not measured | |
| | forwarded | 101.34 / 101.59 | not measured | |
| | direct | **2.16 / 2.29** | not measured | |

Read: the round trip gains what a port forward's does. The rate of one tcp
connection does not: it is 20 to 200 times below a port forward's on every route,
and `direct` is the slowest, though its path is the shortest. A link drops a
packet when the connection's window is closed or its short queue is full, and the
tcp inside reads each drop as loss (Amendment 1 of the 2026-10-25 spec). For bulk
over a link's path, use a port forward. The same link with its MTU following the
path is in Amendment 2 there: about 1.2 to 1.4 times these rates.

Part of the drops is the transport's own. Its run loop takes one datagram off the
send queue per wake-up, and a queue that filled during a burst stays full. A copy
of `objtrsf` that wakes itself while the queue is not empty carried 15.3 / 14.9
MB/s (up / down) on `splice` and 25.5 / 20.9 on `direct`, against 4.6 / 5.9 and
3.3 / 3.7 without it (2 ms RTT, 8 MB, 3 runs, `bench-forward --ip --settle 3`). That
is a change to the other module and is not part of this work.

## 5. Decisions

| # | Decision | By |
|---|---|---|
| R1 | measure first; a per-runner setting (any / no direct / no splice); port forwards on `direct`; files and forwards only, said in the name and on screen; default as before; CLI and TUI use it, WebUI shows and sets it | operator, 2026-12-31 |
| R2 | the setting is a roots-file key, edited like `max_tasks` | this spec |
| R3 | "refuse both" is not offered: the wire carries it, no surface writes it | this spec |
| R4 | a change ends standing forwards it refuses, not open connections or transfers | this spec |
| R5 | one connection per forward, target in the grant | this spec |
| R6 | the runner ends its forward connections with its server connection, so a server restart ends them; a spliced tcp forward ends then too | this spec |
| R7 | `forwarded` comes with `direct`: it is the same connection reached another way, and `no-splice` would otherwise leave a ws client no route for a forward | this spec |
| R8 | the TUI's picker takes `forwarded` on a `no-splice` runner. Not a silent replacement: nobody named a route, and splice there can only fail | this spec |
| R9 | ip links take `forwarded` and `direct` too (they were a non-goal at first, for scope, not for a technical reason) | operator, 2026-12-31 |
| R10 | a link's MTU follows the path, up and down, on all three routes; the how is in the 2026-10-25 spec, Amendment 2 | operator, 2026-12-31 (the how: that spec) |

## 6. Rollout

Server first, then runners. A runner from before this answers no grant for a
forward, and reports no setting: the server refuses `--route forwarded|direct`
forwards and the edit there and says to update the runner. `ls` prints
`file_and_forward_routes=unsupported`. A runner from before the key does not
start on a roots file that has it: remove the key before going back to one.

## 7. Surfaces

| Surface | The setting | A forward's route |
|---|---|---|
| CLI | `runner file-and-forward-routes <runner> any\|no-direct\|no-splice`; `ls`, `ls --json` | `forward --route`, `workspace forward add --route`; `forward ls` |
| TUI command line | the same verb | the same |
| TUI | roots dialog (`E`, then `f`); runner detail; a mark in the runner table when something is refused | Ctrl+R in the forward dialogs; the line under the forwards table names the selected one's (a column squeezed the bind port out at 120 cells) |
| WebUI | roots dialog (a select); runner card (a badge when something is refused, and a row always) | shown in the list; ~~choosing one~~: out of scope (R1); a browser has no udp, so `direct` cannot be offered there at all |

## Amendment 1 — after review (2026-12-31)

**`no-direct` refuses the connection, not only the request** (§2). The runner
refused a grant the server asked to be direct, and nothing else. `ls` shows a
runner's address to whoever sees the runner, so a client could dial it with a grant
made for `forwarded`. The runner now also refuses, under `no-direct`, a connection
redeeming a grant from an address other than the server's, for files and forwards.
So `no-direct` means "no client's own connection is taken"; it does not hide the
address, as §2's table said.

**What "the server cannot read" rests on** (§1, §2). The server makes the grant and
tells the client where to dial, and the client and the runner check each other by
that grant only. So `forwarded` and `direct` keep the bytes from a server that
follows the protocol. A server changed to attack could answer both ends itself and
read everything. Closing that needs the client to know the runner's key from
somewhere other than the server; it was so for files since 2026-09-06 and is not
changed here.

**Ending a forward is said more than once** (§3). `ClosePortForward` is one message,
a datagram on a udp runner, and nothing answers it. On `direct` it is all that ends
the connection, so it is sent again after 1, 5 and 30 s; a repeat finds nothing to
do.

**Datagrams come from the forward's own connection only** (§3). The client also took
them from the server's, so the server could put packets into a forward it does not
carry.

**A refused forward tells the client first** (§3). The runner told the server first,
which then deleted the proxy entry, now and then before the runner's answer had
passed: the client waited 10 s and gave no reason. The answer goes first now, and a
client that gets none looks for the reason on the control stream.

**An unreported setting** (§6) is worded as such: the report is one message and may
be late or lost, so the refusal says to update the runner or to try again.

## Amendment 2 — the transport's send queue, fixed (2026-12-31)

§4's last paragraph measured a trial copy of `objtrsf` and left the change out. It
is in now (`objtrsf` 7636434): one wake sends every queued datagram, in turns with
the connection's streams. One tcp connection across an ip link, 2 ms RTT between
every two, 8 MB, 5 runs, builds in the order old, new, new, old; median MB/s:

| route | up, before | up, after | down, before | down, after |
|---|---|---|---|---|
| splice | 5.18, 4.80 | 15.20, 16.73 | 6.33, 5.39 | 13.17, 13.86 |
| forwarded | 4.63, 4.21 | 11.87, 11.42 | 5.24, 5.39 | 12.75, 11.02 |
| direct | 4.01, 3.22 | 20.93, 22.51 | 4.54, 4.12 | 20.96, 20.29 |

So `direct` is the fastest route for a link too, not the slowest as §4 reads. For
bulk a port forward is still 6 to 10 times faster. Round trips, and port forwards
over tcp, did not change beyond their spread.

```
scripts/netem-lab/netem-lab.py --name l up --client-host --no-nat --delay 1
scripts/netem-lab/netem-lab.py --name l bench-forward --ip --settle 3 \
  --routes splice,forwarded,direct --size-mb 8 --runs 5 --pings 50
```

A leg narrowed to 1300 during the transfer (`narrow-link`, each leg once): all six
go on, longest silence 3.2 to 3.3 s, and 9 to 16 MB/s after it.
