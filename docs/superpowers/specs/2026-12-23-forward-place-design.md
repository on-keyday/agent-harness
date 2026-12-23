# Where a forward's runner end is — in the task's environment, or on the runner's host — Design

Date: 2026-12-23

Status: implemented 2026-12-23. §12 lists where the implementation adds to or
departs from the design as first written; the sections above it are corrected in
place.

Follows `2026-12-22-exec-place-design.md` (P1–P11), which split exec the same
way and left forwards alone.

## 1. Problem

A forward's runner end is always on the runner's host, also when the task's
agent runs in a sandbox:

- tcp `-L` / `-W`: `handleOpenPortForward` calls `net.Dial` in the runner
  (`runner/port_forward.go`).
- tcp `-R`: `startRemoteForwardListener` calls `net.Listen` in the runner.
- udp `-L` / `-R`: `udpForward.flow` and `startUDPRemoteForward` open their
  sockets in the runner (`runner/forward_datagram.go`).

Two consequences on a sandboxed task T:

1. **It does not work.** `forward T -L 3000` reaches port 3000 of the host, not
   the server T's agent started. `-R` listens where T's agent does not look.
2. **It undoes the sandbox.** `forward_local` over T reaches every port the
   runner's user can reach from the host.

The invariant after this change: **`forward_local` and `forward_remote` over T
reach at most what T's agent reaches.** The host is behind two new bits.

## 2. Decisions

**operator** = chosen by the human (2026-12-23). **this spec** = chosen by the
author; those rows are the ones to check.

| # | Decision | Decided by |
| --- | --- | --- |
| F1 | **The default place is where T's agent runs; `--host` names the runner's host.** For `-L`, `-W` and `-R`, tcp and udp | operator |
| F2 | **Two new bits: `forward_local_host` and `forward_remote_host`.** One per direction, because a `to:` condition means the destination on one and the listen address on the other. No bit implies another. The request's flag alone picks the bit | operator |
| F3 | **The runner decides the place**, from its current profile of T's recorded name (`ProfileSet`), as exec-place P3. It never falls back to the host | operator (same split as exec); this spec (reuses P3) |
| F4 | **No support for a server and runner of different builds.** They are upgraded together | operator |
| F5 | **On a task whose profile is not isolated both places are the host.** `--host` there still needs the host bit (exec-place P7) | this spec |
| F6 | **A profile declares its forward entry** (`forwardEntry`): the argv of a program that opens sockets where the agent runs and speaks §4 on stdio. Isolated without one: refused | this spec |
| F7 | **One helper process per task and runner connection**, shared by T's forwards. Not one per connection: `podman exec` took 0.26–0.38 s to start (§8) | this spec (the operator saw the per-forward form; per task is fewer processes for the same protocol) |
| F8 | **A `-L` in the task's place is checked with the runner when it is registered**, so a refusal reaches the client before its first connection | this spec |
| F9 | **`--ip` stays on the host** under `forward_link`. A tun in the container would need `CAP_NET_ADMIN` there. `--host` with `--ip` is an error | operator |
| F10 | **`to:` and `ports:` conditions apply to the new bits** as to the old ones | this spec |
| F11 | **Both new bits are tier strong** and off by default | this spec |

## 3. What each bit reaches

| T (running or detached) | default (`forward_local` / `forward_remote`) | `--host` (`forward_local_host` / `forward_remote_host`) |
| --- | --- | --- |
| profile not isolated | the host (unchanged) | the host |
| isolated, with a forward entry | inside the agent's container | the host |
| isolated, no forward entry (firecracker) | refused by the runner | the host |
| a profile name the runner does not have | refused by the runner | the host |

A task in any other status refuses both, as today.

Inside the container the helper runs as the agent's uid. A `-L` there is
therefore subject to the container's firewall: under the proxy firewall it
reaches the container's loopback and the harness server, and a target outside
is refused by the firewall rather than sent through the proxy.

`forward ls`, `forward kill` and the forwards.status stream read a row through
the bit of the row's own place, as `exec ls` does. `forward_tap` is unchanged.

**Grants stored as a number** keep `forward_local` / `forward_remote` and do
not gain the host bits. Over a sandboxed task their holder now reaches the
sandbox. The operator's connections hold the current `all`.

## 4. The helper

`sandbox-connect-proxy forward-stdio`, a subcommand of the binary already in
the sandbox image. The sandbox presets set

    forwardEntry = [exec-in-podman.sh, --, /usr/local/bin/sandbox-connect-proxy, forward-stdio]

so the helper gets the agent's uid, environment and privilege limits from the
existing entry, and the entry's reaper kills it when the runner kills the
entry's process group. It also exits when its stdin ends.

**Frames.** A new schema, `runner/forwardmux/wire/wire.bgn`; `runner/forwardmux`
holds both ends, imported by the runner and by `sandbox-connect-proxy`. Every
frame has a channel id and a length: at most 64 KiB of payload, plus the peer
address of a `data_from`.

| Frame | Direction | Meaning |
| --- | --- | --- |
| `hello` | helper → runner, first | protocol version |
| `dial` | runner → helper | open a tcp or udp socket to host:port |
| `listen` | runner → helper | bind a tcp or udp socket |
| `result` | helper → runner | ok, or the socket error's text |
| `accepted` | helper → runner | a new tcp connection on a listener |
| `data` | both | tcp bytes, or one udp datagram |
| `data_from` | both | one datagram of a udp listener, with its peer address |
| `window` | both | tcp only: bytes the receiver has consumed |
| `close` | both | the channel is over |
| `drops` | helper → runner | udp only: datagrams the helper dropped since its last one |

- **tcp** channels have a 256 KiB window each, so one stalled connection does
  not stop the others.
- **udp** has no window. A datagram that finds its channel's queue full is
  dropped and counted with the forward's existing queue drops, on either side
  of the helper (`drops` carries the helper's count over).
- Closing either direction closes both, as `spliceConnStream` does today. Issue
  5850b3d6 (half-close) covers all places and is not changed here.

**The runner does not trust the helper.** It shares a uid with the agent, so
the agent can kill or alter it. A frame over the size limit, an `accepted` for
a listener the runner did not ask for, an id it did not issue, or more than
1024 open channels ends the helper. So does a helper that has the runner queue
more than 16384 answers without reading them. A connection the helper has
closed still counts toward its own limit of 1024 until the runner has read and
closed it, and one more than that is refused, not a broken rule. The runner never opens a path or a host
socket on the helper's word. What the agent can do by altering it is falsify
traffic of its own environment, which it can do today by being the server.

**Life.** The runner starts the helper at the first use for a task and ends it
when the task ends (looked at once a second), when the runner's connection to
the server ends, or after 60 s with no channel. A helper that exits before its
`hello`, or sends none within 4 s, is a refusal that gives what it wrote to
stderr and says that a sandbox image built before this has to be rebuilt. That
is inside the server's 5 s wait for a setup result. A socket the helper does not
open or refuse within 35 s is given up. If the helper dies:

- open connections close;
- a `-R`, tcp or udp, ends through the existing `ForwardEnded` report, since
  its listener is gone;
- a `-L`, tcp or udp, stays, and its next connection or datagram starts a new
  helper.

## 5. Runner code

`runner` gets one interface with two implementations:

- `hostSockets`: today's `net` calls.
- `helperSockets`: the same operations over §4.

Its operations are dial tcp, dial udp, listen tcp and listen udp, returning
`net.Conn`, `net.Listener` and `net.PacketConn`. The four sites in §1 take the
sockets from it instead of from `net`; the splice, flow table, idle sweep and
drop counters stay one implementation. `udpFlow.conn` and
`udpRemoteForward.conn` change from `*net.UDPConn` to the interface types.

`ProfileSet.ForwardPlace(name)` sits beside `ExecPlace` and shares its
isolation decision. A profile with `forwardEntry` and no `isolated` is refused
at runner startup, as `execEntry` is.

## 6. Wire

`runner/protocol/message.bgn`:

- `Capability.forward_local_host = 0x200000000000`,
  `forward_remote_host = 0x400000000000`, `all = 0x7fffffffffff`. That is 47
  bits of the 53 a JavaScript number holds.
- `host :u1` with `reserved :u7` on `RegisterPortForwardRequest`,
  `OpenPortForwardRequest`, `RunnerOpenPortForwardRequest` and
  `PortForwardInfo`.
- `agent_profile_len :u8` + `agent_profile` on `RunnerOpenPortForwardRequest`.
- `RunnerRequestType.prepare_forward`, carrying `PrepareForwardRequest{task_id,
  forward_id, agent_profile_len, agent_profile}`, answered by the existing
  `ForwardSetupResult`. The runner answers ok for a profile that is not
  isolated, and otherwise once the helper has said `hello` (F8).
- `OpenPortForwardStatus.place_unavailable`, with the runner's text in
  `detail`: a refused or timed-out prepare. A refused `-R` keeps `bind_failed`
  with the same text.

Both runner requests are single datagrams and are already size-checked by
`sendRunnerRequest`, which refuses one that does not fit.

`OpenPortForwardRequest` carries `host` so that its bit is decided from the
request alone, as every other need is. The server then refuses, as
`no_such_forward`, an open whose flag differs from its registration's.

Not persisted: forwards are not in the WAL.

## 7. Authority and surfaces

`authority.ForwardCap(direction)` becomes `ForwardCap(direction, host)`, and
`ForwardFacts` gains `Host`, so every caller has to state the place. A
registration with `direction = link` and `host = 1` is refused.

| | CLI | TUI | WebUI |
| --- | --- | --- | --- |
| open on the host | `forward --host` with `-L`, `-R` or `-W`; it covers every spec of the invocation | a `host` toggle in the port-forward and raw-connect forms | a checkbox in the raw-connect dialog and beside the HTML preview's API target |
| see the place | `forward ls` `place=task\|host`; `--json` `place` | a `place` column in the forwards pane | a `place=` badge on the forward rows |
| grant | `--caps`, `--scope-for`, `--grant-condition forward_local_host=to:HOST:PORT` | authority picker, `to:` editor | caps chips, `to:` editor |

- **Workspace file.** `forward = -L 3000:127.0.0.1:3000 --host`. `ForwardKey`
  gains the place, so the two forms are different forwards;
  `workspace forward add|rm` take `--host`.
- **ssh gateway.** `ssh -L` and `ssh -W` go to the task's place. The user name
  `<task-id>.forward-host` sends them to the runner's host: one more option in
  the comma-separated suffix `ParseUserName` already reads (`control`, `view`,
  `sshd-parent`), so it also fits an `~/.ssh/config` `User` line. It applies to
  every forward of that ssh connection and to nothing else: a shell and an exec
  on the same connection ignore it, as a shell ignores `sshd-parent`. The
  gateway refuses `ssh -R` today and still does.
- **`--x11`.** Its `-R` goes to the task's place, unchanged on a task that is
  not isolated. On a sandboxed task X11 does not work today, since the wrapper
  passes neither `DISPLAY` nor the cookie file into the container, and this
  change does not make it work.
- **The old WebUI page** gets no new control and opens in the task's place.
- **Docs.** The `caps` catalog, `docs/cli-workflows.md`,
  `docs/sandbox-features.md`, `docs/workspace-config.md`,
  `docs/exec-ssh-x11.md`, and the
  `supervising-workers` skill with its mirrors.

## 8. Measurements

2026-12-23, `localhost/harness-agent-sandbox:latest`, rootless podman with
pasta and crun, no firewall, a python HTTP server on the container's
`127.0.0.1:38917`:

| What | Result |
| --- | --- |
| `curl http://127.0.0.1:38917` on the host | connection refused |
| `podman exec -i C bash -c 'exec 3<>/dev/tcp/127.0.0.1/38917; cat <&0 >&3; cat <&3'` | the response |
| a listener started by `podman exec -i`, connected to from inside | its bytes arrive on the host's stdout |
| `podman exec C true`, three times | 0.263, 0.378, 0.359 s |

Measured with the implementation, 2026-12-23, by
`scripts/sandbox/probe_forward.sh` with an image built from this tree, through
a dummy harness on one 4-CPU machine that was running other work: 65 checks
over the proxy firewall, `--no-firewall` (both podman's default runtime, crun)
and gVisor, all passed. Throughput of one tcp `-L` connection carrying 128 MiB,
MB/s toward the client / from it:

| Place | proxy firewall | `--no-firewall` | gVisor |
| --- | --- | --- | --- |
| the task's | 28 / 24 | 23 / 26 | 18 / 17 |

The host's place, on the same path without the helper, gave 38 to 52 across the
runs. A second run with 64 MiB gave 12 / 12, 22 / 25 and 12 / 15 against 39 to
49, so a single figure is good to about a factor of two on that machine. The
committed code, after the changes a review asked for, passed the 65 checks again
(64 MiB: 38 / 14, 36 / 23 and 26 / 20 against 49 to 67).

**Not measured:** throughput of udp, of `-R`, of several connections at once,
and firecracker, which has no entry.

Entering the network namespace with `nsenter` also reached the server under
crun. It is not used: it does not run as the agent's uid, which the firewall
rules match on, and gVisor keeps its loopback in its own netstack.

## 9. Upgrading

1. Build, then restart the server and the runners together (F4).
2. Rebuild the sandbox image. Until then a sandbox forward is refused with a
   message naming the image. A KVM guest runner needs its kit sent again.
3. A slot started from a recorded argv has no `forwardEntry`: bring it down and
   up with `--agents …` (exec-place §9). If that argv does have `isolated`, its
   sandbox forwards are refused until then; if not, they stay on the host.
4. A forward from a sandboxed task to a service on the host, in a script or a
   workspace file, needs `--host`.

## 10. Tests

- `runner/forwardmux`: both ends over a pipe, tcp and udp; a stalled channel
  does not stop another; each untrusted-frame rule of §4 ends the helper.
- `runner`: every row of §3 for `-L`, `-R` and udp; helper reuse, idle end,
  death, missing `hello`. A refused place opens no host socket, asserted with a
  live host listener on the same port.
- `authority`, `server/gate`: the bit per direction and place; conditions on the
  new bits; list and kill by place; an open whose flag differs from its
  registration.
- `scripts/verify_authz`: each refusal with its allowed twin.
- `scripts/sandbox/probe_forward.sh`, against real containers under runc with
  the proxy firewall, runc with `--no-firewall`, and gVisor. **The change is
  not done until all three pass.** It uses the same port on the host and in the
  container with different answers, and checks which one each place returns for
  tcp and udp, `-L` and `-R`. It also records throughput.
- `cli/sshgw`: `ssh -L` with and without `.forward-host`.
- The three UIs driven against a dummy harness.

## 11. Left out

- A forward entry for firecracker.
- X11 into a sandbox.
- Half-close (issue 5850b3d6).

## 12. What the implementation adds or changes

No operator row of §2 changed.

- **A udp dial no longer blocks.** `udpForward` dialled on the connection's
  datagram pump, which every forward of the runner shares; starting a helper
  there would have stalled all of them. A flow is now dialled in its own
  goroutine, up to 64 datagrams wait for it, and more are counted as queue
  drops. A flow whose socket fails is dropped and its next datagram dials
  again, on the host as well as through a helper: that is how a udp `-L`
  outlives its helper (§4).
- **A tcp `-R` whose listener fails is reported in both places.** The
  `ForwardEnded` report existed for udp and ip links only; on the host a failed
  tcp listener left its row in `forward ls`.
- **The `drops` frame** (§4). Without it a datagram dropped inside the helper
  was counted nowhere.
- **A write to the helper that stalls for 30 s ends it**, so a helper the agent
  has stopped with a signal does not keep the task's forwards open and silent.
- **A registration waits for the runner off the client's receive loop.** `-R`
  and ip links waited on it before this change, up to 5 s in which none of that
  client's other streams moved; F8 would have extended that to every `-L`. The
  row is published first, so a client that disconnects meanwhile leaves none.
- **A udp target is resolved with IPv4 first in both places**, as it was on the
  host: a plain dialer takes `::1` for `localhost`.
- **An ip link's row shows `place=host`** (F9: it is always there).
- **The helper's environment** is that of an exec in the task, without the
  task's board ticket, which it has no use for.
- **`forward-stdio` is reached through `exec-in-podman.sh`**, so the kvm-runner
  kit rewrites the path in `forwardEntry` as it does in `execEntry`.
