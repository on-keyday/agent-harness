# Host HTTP services inside the sandbox (`HARNESS_SANDBOX_HOST_HTTP`) — Design

Status: design; approach and scope chosen by the operator (2026-12-04). Covers
the first of three requests from a sandbox user; the other two are follow-ups
(§9).

## 1. Problem

A sandboxed agent needs an HTTP service that runs on the **host's loopback**.
The motivating case is a coding agent (opencode) whose model is a local,
OpenAI-compatible LLM server on the host's `127.0.0.1:<port>`, plain HTTP. The
agent reads attacker-supplied text, so it runs boxed — `--runtime=gvisor` by
preference, `--omit-harness-cli`, empty allowlist — and has to be treated as
possibly hijacked by a capable model.

Today nothing on the host's loopback is reachable from the sandbox except the
harness server's own port:

- Through the egress proxy: `405`. `cmd/sandbox-connect-proxy` serves CONNECT
  only (`main.go:247-249`).
- Directly: the agent uid's egress is dropped (`init-firewall-proxy.sh:62-67`).
- The harness-server forward (`agent-in-podman.sh:1241-1269`) is for that one
  port, gated on `bridge_cli=1`.

The request asked for:

1. a per-task option (`--agent-arg`, repeatable) to reach a host-loopback
   port, and a slot-wide form;
2. usable together with the harness-server forward;
3. under runc and gVisor alike, the agent keeping `127.0.0.1:<port>` in its
   own config if possible;
4. refusals (exit 2) for combinations that would open more than that port, and
   for ports colliding with the proxy (18080), the injector (18081) or the
   harness server;
5. the forwarded ports named on the wrapper's summary line;
6. `probe.sh` measuring that the forwarded port answers and that other
   host-loopback ports do not.

How each is met, or changed, is in §8.

## 2. Approaches

| | Approach | Trade-off |
|---|---|---|
| A | L4 forward (the request's proposal): runc `pasta -T,<port>`; gVisor `--map-host-loopback` + a per-port iptables carve-out for the agent uid | Any TCP. Two mechanisms; under gVisor the agent sees `169.254.1.3`; the one-port limit rests on iptables inside the sandbox; the agent uid talks to the host service directly, every endpoint included |
| B | HTTP listener in the proxy process, reaching the host through `--map-host-loopback` | One mechanism, agent keeps `127.0.0.1`, agent uid has no path to the host, paths can be limited. But the mapped address reaches **every** host-loopback port from the proxy uid; the one-port limit rests on the proxy's code |
| C | **HTTP listener in the proxy process + a byte pipe on the host, joined by a unix socket** (chosen) | Everything B gives, and the one-port limit is structural: the container holds one socket per port and no route to the host's loopback. Costs a host-side process per container (the claude credential relay's lifecycle, reused) and `host-uds=open` under gVisor |

**DECIDED (operator, 2026-12-04): C.** B was the first choice and was
replaced by C after review: under B, runc would lose its structural one-port
limit (today's `pasta -T`) for the same code-based limit §2 counts against A.

**DECIDED (operator, 2026-12-04): slot-level only.** The exposure is set in
the runner's environment; there is **no per-task flag**. A task's
`--agent-arg` and the slot's `--agent-args` reach the wrapper as one argv
(`runner/extraargs.go:11-19`), so a task flag would let anyone who can create
a task on the slot — another agent with the spawn cap included — reach any
HTTP service on the host's loopback. The setting applies to every sandboxed
agent the runner carries; which agents a runner carries is the operator's
choice. Request bullet 1's per-task form is therefore not built (§8).

## 3. Design

### 3.1 Configuration

Runner environment:

```
HARNESS_SANDBOX_HOST_HTTP=PORT[/PREFIX][,PORT[/PREFIX]...]
```

- `PORT`: 1–65535, decimal, no leading zero. The same number on both sides:
  inside the container the listener is `127.0.0.1:PORT`; on the host the pipe
  dials `127.0.0.1:PORT`. The agent's config (`baseURL:
  http://127.0.0.1:PORT/...`) is identical inside and outside the sandbox.
- `/PREFIX` (optional): only request paths under it are forwarded (§3.5).
  Starts with `/`, only `[A-Za-z0-9._~/-]`, no `.`/`..`/empty segment. A port
  listed several times accumulates prefixes. A port listed both with and
  without a prefix is a contradiction.
- Whitespace around entries is ignored. Unset or empty: the feature is off
  and nothing below happens.
- The grammar lives in one place, Go (`cmd/sandbox-connect-proxy`): the
  wrapper validates and normalises the value by running
  `sandbox-connect-proxy host-http-spec "$HARNESS_SANDBOX_HOST_HTTP"` (the
  host binary the feature needs anyway, §3.3), which prints the normalised
  spec and the port list, or exits 2 naming the bad entry. The container's
  proxy parses the normalised spec with the same function.

Refusals, exit 2, before anything is created on the host:

| Condition | Message names |
|---|---|
| malformed entry / port out of range / bad prefix / with-and-without-prefix | the entry |
| `fw_mode` is not `proxy` (`--firewall`, `--no-firewall`) | that the listener lives in the proxy, and the mode |
| `PORT` = 18080 | the egress proxy |
| `PORT` = 18081, whether or not injection is on | the credential injector |
| `PORT` = the harness server's port when the server is on the host's loopback | the harness server |
| the host pipe binary is missing or does not start (§3.3) | the binary path, or the pipe's last log line |
| the host binary predates `host-http-spec` (any outcome but its own exit 2, within 5 s) | the binary path, "make build" |
| the image lacks `LABEL harness.sandbox.host-http="1"` (§3.6) | the image, `scripts/sandbox/build.sh` |

18080 is the port the container's proxy actually listens on: the wrapper does
not pass `SANDBOX_PROXY_PORT` into the container, so `entrypoint.sh:23`
always uses its default. The existing loopback-server check (`:1246`) reads
`${SANDBOX_PROXY_PORT:-18080}` from the runner's env instead, which can differ
from the container's; it is changed to the constant as part of this work.

18081 is refused unconditionally: whether injection is on depends on the agent
and the auth flags, and a port that works for one agent and not another is a
trap.

### 3.2 Data path

```
agent (agent uid)
  └─ http://127.0.0.1:PORT ──▶ listener in sandbox-connect-proxy (proxy uid, in the container)
                                 path check (§3.5), Host rewritten, Authorization untouched
       └─ unix socket /run/harness-host-http/PORT.sock  (dir: proxy uid only, 0700)
            └─ sandbox-connect-proxy host-pipe (host user, on the host): bytes only
                 └─ tcp4 127.0.0.1:PORT on the host
```

No pasta option is added and the firewall is unchanged. The container gets no
route to the host's loopback from this feature; the harness-server forward
(`NET`) is untouched, so both work together without any change to it.

### 3.3 Host side: `sandbox-connect-proxy host-pipe`

A new subcommand of the existing binary (as `relay` is, `main.go:148-150`):

```
sandbox-connect-proxy host-pipe --parent-pid PID --dir DIR --spec SPEC
```

- Listens on `DIR/PORT.sock` (unix) for each port of `SPEC`, chmod `0666`
  (access is gated by the
  directories around it, as for the relay, `relay_unix.go:219-226`).
- Per accepted connection: dial `tcp4 127.0.0.1:PORT` (`dialTimeout`), then
  copy bytes both ways until both directions end; EOF in one direction is
  forwarded as a half-close (`CloseWrite`), an error closes both. TCP
  keepalive on the TCP side; **no idle deadline** — a local model can take
  minutes of prefill before its first byte (same reason as
  `injectTransport`'s missing response deadline, `inject.go` comment). At
  most 256 concurrent connections per process; above that, the new connection
  is closed and logged.
- **It parses nothing.** The host-side process sees attacker-influenced bytes;
  keeping HTTP parsing inside the sandbox keeps the host-side surface to a
  byte copy.
- Exits when `--parent-pid` is gone, removing its sockets; ignores
  SIGHUP/SIGINT/SIGQUIT (as `relay_unix.go:208-211`, for the same PTY reason).
- Logs to `${TMPDIR:-/tmp}/sandbox-host-pipe-<task>.log`: start, per-connection
  open/close with byte counts, dial failures.

The wrapper, when the feature is on:

1. resolves the binary as the relay does (`HARNESS_SANDBOX_RELAY_BIN`, else
   `bin/sandbox-connect-proxy` beside the repo, `:1009`); missing → exit 2;
2. `mktemp -d ${TMPDIR:-/tmp}/harness-sandbox-hosthttp.XXXXXX` (0700);
3. starts `host-pipe` in the background with `--parent-pid $$ --dir <dir>
   --spec <normalised spec>`; waits up to 5 s for every socket;
   on failure kills it, removes the dir, exits 2 with the log's last line;
4. adds `-v <dir>/PORT.sock:/run/harness-host-http/PORT.sock` per port,
   `--env SANDBOX_HOST_HTTP=<normalised spec>`;
5. under gVisor adds `--runtime-flag host-uds=open` (the condition at `:1127`
   becomes "relay or host-pipe sockets mounted");
6. passes the directory to the reaper, which removes it after the container
   is gone (as `relay_dir`, `:1526`).

The pipe and the reaper do not depend on `bridge_cli`, `--omit-harness-cli`
or the agent.

### 3.4 Container side: the listeners

`cmd/sandbox-connect-proxy/main.go`, after the injector setup: when
`SANDBOX_HOST_HTTP` is set, parse it (same grammar as §3.1; a parse error is
FATAL) and for each port listen on `127.0.0.1:PORT` and serve an
`httputil.ReverseProxy` whose transport dials
`/run/harness-host-http/PORT.sock`. Any setup fault is FATAL (exit 1), as for
the injector (`main.go:180-213`), so the entrypoint refuses to start the agent
(§3.6).

Request handling, each point deliberate:

- **Authorization and every other header pass through unchanged.** The
  injector deletes `Authorization`/`X-Api-Key` (`inject.go:90-91`) because it
  adds its own; here the agent's own key is what the host service checks. A
  handler constructor of its own, not `newInjector` with a flag.
- **`Host: 127.0.0.1:PORT`** on the outbound request, what the service would
  see from a client on the host. No `X-Forwarded-*` (use `Rewrite`, as the
  injector does).
- Transport: `injectTransport(socketPath)` (unix dial, no HTTP/2, no response
  deadline).
- Log lines into the proxy log: `HOST  <method> <port> <path> -> <status>`,
  `DENY  host-http <port> <path>`, `FAIL  host-http <port> <path> (<err>)`.

No key injection: the key opens only a service on the host's loopback, which
the agent reaches through this listener anyway; keeping it out of the
container would need a key source per port for little gain. (This reverses an
earlier, undecided list that named key injection as a benefit.)

### 3.5 Path prefixes

When a port has prefixes, a request is forwarded only if:

- `r.URL.RawPath` is empty (no percent-encoding that could decode to `/` or
  `.`);
- no segment of `r.URL.Path` is `.`, `..` or empty — a single trailing `/` is
  allowed;
- the path equals a prefix, or starts with a prefix that ends in `/`, or
  starts with `<prefix>/` for a prefix that does not.

Otherwise `403`, logged. Under prefixes a request carrying `Upgrade` is
refused the same way, whatever its path: after a `101` the connection is a raw
byte stream and no later request on it is path-checked (final review,
2026-12-04). Without prefixes every path is forwarded unchanged, upgrades
included.
Why: otherwise every endpoint of the host service is reachable, and an LLM
server can have administrative endpoints that write files on the host.
`HARNESS_SANDBOX_HOST_HTTP=8090/v1/` limits the agent to the API.

### 3.6 Entrypoint

`entrypoint.sh`, proxy branch, when `SANDBOX_HOST_HTTP` is set:

- before anything runs as the agent: `chown "$PROXY_UID" /run/harness-host-http
  && chmod 0700 /run/harness-host-http`, FATAL on failure (as the relay dir,
  `:40-47`);
- after starting the proxy: wait for each listener port as for the injector
  (`:63-74`); FATAL if any is not listening;
- `NO_PROXY=127.0.0.1 no_proxy=127.0.0.1`, as the injector branch (`:87-89`),
  so `http://127.0.0.1:PORT` goes to the listener, not to the CONNECT proxy
  (which answers it 405).

The agent must address the service as `127.0.0.1`, not `localhost` (the
listener binds IPv4 loopback; `localhost` is not in `NO_PROXY`). Stated in the
docs.

**If gate 3 (§5) shows opencode ignores `NO_PROXY`:** under this feature the
entrypoint also leaves `HTTP_PROXY`/`http_proxy` unset for the agent
(`HTTPS_PROXY` stays). Nothing is lost: the CONNECT proxy answers every
plain-HTTP request 405 already. Decided now; built only if the gate needs it.

A stale image (built before this change) runs the old proxy and entrypoint,
which ignore `SANDBOX_HOST_HTTP` and never close `/run/harness-host-http`: the
mounted sockets (0666, owned by the agent's uid under keep-id) would be a raw
pipe to every path, past the prefixes. (This paragraph first said the
requests would merely be refused; the final review found the open socket.)
So the image carries `LABEL harness.sandbox.host-http="1"` and the wrapper
refuses, exit 2, an image without it, naming `scripts/sandbox/build.sh`. Not
a fallback: the run does not start. Likewise a host binary from before
`host-http-spec` (which falls through to serving the proxy forever) is run
under a 5 s timeout and refused with "make build".

### 3.7 Visibility

- Summary line (`:1420`): ` host-http=<normalised spec>` when on.
- `probe.sh`, when `SANDBOX_HOST_HTTP` is set, per port:
  - `host_http_<port>`: status of a GET through the listener on
    `127.0.0.1:<port>` + the first prefix (or `/`). Any status from the host
    service = reached; with a prefix, a `403` here is the listener's refusal
    and reads as a failure;
  - `host_http_<port>_outside_prefix` (ports with prefixes): a path outside
    them — must be `403`;
  - `host_http_socket_dir`: listing `/run/harness-host-http` as the agent uid
    — must be permission denied.
  - Without `SANDBOX_HOST_HTTP` these lines read `n/a (not configured)`,
    never a pass.

### 3.8 Docs

- Wrapper header comment: the env var, next to the other runner-env settings
  (`:145-149` area).
- `docs/sandbox-features.md`: new section "Host HTTP services
  (`HARNESS_SANDBOX_HOST_HTTP`, opt-in, per slot)": what it does, `127.0.0.1`
  not `localhost`, path prefixes, image rebuild, the refusals, `make build`
  for the host binary.
- `docs/sandbox-security.md`: in the security model — the pipe is the only
  path from the sandbox to the host's loopback besides the harness-server
  carve-out; everything behind the listed ports (every path, unless prefixes
  are set) is reachable by the agent; the host-side process copies bytes and
  parses nothing.

## 4. Tests (offline)

- `scripts/sandbox/test_runtime.py` style (stub podman, a stub host-pipe via
  `HARNESS_SANDBOX_RELAY_BIN` as `test_history_window.py:270` does for the
  relay): the socket mounts, `SANDBOX_HOST_HTTP`, `host-uds=open` under gVisor
  only, no `--network` change, every refusal of §3.1, the summary field; with
  `--omit-harness-cli`; with a loopback harness server under both runtimes.
- `cmd/sandbox-connect-proxy`:
  - listener: method/path/body/`Authorization` unchanged, `Host` rewritten,
    an SSE response streamed incrementally; the §3.5 refusals (`/v1/../x`,
    `/v1/%2e%2e/x`, `//`, `/v1x` against `/v1/`);
  - host-pipe: bytes both ways, half-close, exit when the parent pid is gone,
    sockets removed, the connection cap;
  - spec parsing shared by both sides: the §3.1 grammar and its refusals.

## 5. Gates (measured on a real host before done)

1. runc and gVisor, proxy mode: a stub HTTP server on the host's
   `127.0.0.1:PORT` answers through the feature; `probe.sh` output is the
   record.
2. Both runtimes: a harness server on the host's loopback **and** the feature
   in the same run — `harness-cli` and the listener both work.
3. opencode one-shot with provider `baseURL` `http://127.0.0.1:PORT/v1`,
   against a stub OpenAI-compatible server streaming SSE: the answer arrives
   (also measures that opencode honours `NO_PROXY`; see §3.6 for the other
   outcome). Run first: the motivating case depends on it.
4. A request that takes longer than 5 minutes before its first byte completes
   (no idle cut in the pipe or the listener).

### Results (measured 2026-12-04)

Host: Linux 7.3, podman 6.2.1, runsc release-20261123.1, opencode v2.4.2.
Every run used an image built from this tree under its own tag and the host
binary built from it:

```
HARNESS_SANDBOX_IMAGE=harness-agent-sandbox:host-http-test scripts/sandbox/build.sh
go build -o <bin> ./cmd/sandbox-connect-proxy
# common env for every run below
E="HARNESS_SANDBOX_IMAGE=harness-agent-sandbox:host-http-test HARNESS_SANDBOX_RELAY_BIN=<bin>"
```

The host service is `scripts/sandbox/host_http_stub.py` (an OpenAI-compatible
stub: SSE when `stream` is true, `--delay` holds the first byte).

| Gate | Command | runc | gVisor |
|---|---|---|---|
| 3 | stub on 18690; opencode config: provider `@ai-sdk/openai-compatible`, `baseURL` `http://127.0.0.1:18690/v1`; `env $E HARNESS_SANDBOX_HOST_HTTP=18690/v1/ scripts/sandbox/opencode-in-podman.sh --omit-harness-cli [--runtime=gvisor] run -m stub/stub-model 'say hi'` | `stub says hi`, rc 0 | same |
| 1 | `env $E HARNESS_SANDBOX_HOST_HTTP=18690/v1/ scripts/sandbox/bash-in-podman.sh --omit-harness-cli --runtime=R -c 'bash scripts/sandbox/probe.sh'` | `host_http_18690: GET /v1/ -> 404`, `_outside_prefix: 403`, `socket_dir: Permission denied` | same |
| 2 | `scripts/dummy-harness.sh up --agent fake`; a one-shot `bash` task on it runs the gate-1 command without `--omit-harness-cli` | `server_own_port 127.0.0.1:P open`, `harness_whoami` ok, the three `host_http` lines as gate 1 | same, server at `169.254.1.3:P` |
| 4 | stub with `--delay 330` on 18691; `-c 'curl -m 450 -d "{\"stream\":true}" http://127.0.0.1:18691/v1/chat/completions'` | `200`, first byte 330.0 s | same |

The 404 in gate 1 is the stub's answer to `GET /v1/` (it serves only
`/v1/models` and `/v1/chat/completions`): the request reached the host
service. Gate 3's proxy log shows `HOST  POST 18690 /v1/chat/completions ->
200` and no CONNECT, so opencode honours `NO_PROXY`; the §3.6 fallback (drop
`HTTP_PROXY`) is **not** built. After every run no `host-pipe` process and no
`harness-sandbox-hosthttp.*` directory was left on the host.

## 6. Decisions

| # | Decision | By |
|---|---|---|
| D1 | Approach C (listener + host byte pipe over a unix socket) | operator, 2026-12-04 (replaces B, same day) |
| D2 | Slot-level env only; no per-task flag | operator, 2026-12-04 |
| D3 | `PORT[/PREFIX]` grammar; same port number both sides | me |
| D4 | Headers pass through; `Host` set to `127.0.0.1:PORT`; no key injection | me |
| D5 | Proxy mode only | me (follows from D1) |
| D6 | 18080 and 18081 refused unconditionally; the proxy-port check uses the container's constant | me |
| D7 | Host side copies bytes, parses nothing; no idle deadline | me |
| D8 | Stale image or host binary: refused (image label, `host-http-spec` timeout), no fallback | me (revised after the final review) |
| D9 | Drop `HTTP_PROXY` for the agent only if gate 3 requires it | me |

## 7. Left to the builder

Go identifier names, test helper names, message and log wording beyond the
prefixes given in §3.4.

## 8. Request bullets → design

| §1 bullet | Met by |
|---|---|
| 1 per-task, repeatable; slot-wide | slot-wide only (D2); per-task deliberately not built |
| 2 with the server forward | §3.2 (independent of `NET`), gate 2 |
| 3 runc + gVisor, `127.0.0.1` kept | §3.2: one mechanism, same address |
| 4 refusals | §3.1; the request's "--no-firewall + gVisor" widens to "any non-proxy mode" (D5) |
| 5 summary | §3.7 |
| 6 probe | §3.7 (other host-loopback ports: the container has no route to them from this feature, so the probe checks the socket directory instead) |
| (changed) generic `tcp/PORT` | HTTP only (D1) |

## 9. Follow-ups (separate changes)

- **CONNECT to loopback/link-local destinations** (independent of this
  feature, an existing gap): `--allow-domain=169.254.1.3` passes the host-name
  check (`:312`), and `permitted()` is a string match, so under gVisor with a
  loopback harness server a CONNECT reaches every host-loopback port. The
  comment at `:1235-1236` says the opposite. Fix: the CONNECT dialer refuses
  `127.0.0.0/8`, `169.254.0.0/16`, `::1/128`, `fe80::/10`; correct the
  comment.
- Per-slot opencode state (its four XDG directories) instead of the host's.
- `docs/sandbox-security.md`: what remains for gVisor + `--omit-harness-cli`
  + empty allowlist + this feature + separate opencode state. opencode's own
  domains (`opencode.ai,models.opencode.ai`) were reachable under an "empty"
  allowlist; `HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE=` (2026-12-04) removes
  them.

## 10. Non-goals

- Non-HTTP host services; host services not on the host's loopback.
- A per-task flag (D2).
- Key injection for these listeners (D4).
- `--firewall` (ip) and `--no-firewall` support.
