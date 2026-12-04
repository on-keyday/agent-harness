# Host HTTP services inside the sandbox — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A slot-level `HARNESS_SANDBOX_HOST_HTTP=PORT[/PREFIX],...` that lets a sandboxed agent reach HTTP services on the host's loopback at the same `127.0.0.1:PORT`, through a proxy-uid listener in the container and a byte-only pipe on the host joined by a unix socket.

**Architecture:** One Go grammar (`parseHostHTTP`) used by the wrapper (via a `host-http-spec` subcommand), the host pipe and the container proxy. Host side: `sandbox-connect-proxy host-pipe` copies bytes unix-socket ↔ `tcp4 127.0.0.1:PORT`. Container side: `sandbox-connect-proxy` serves an HTTP reverse proxy per port on `127.0.0.1:PORT` → `/run/harness-host-http/PORT.sock`, with optional path prefixes. No pasta option, no firewall change.

**Tech Stack:** Go (`net/http/httputil`, unix sockets), bash (wrapper, entrypoint, probe), Python `unittest` (wrapper regressions).

**Spec:** `docs/superpowers/specs/2026-12-04-sandbox-host-http-design.md`

## Global Constraints

- Work in this worktree; commit on its `harness/<dir>` branch. Do not land; the spec and this plan land together with the code.
- Stage by explicit path only; `git show --stat HEAD` after each commit.
- Committed text carries no LAN IPs, hostnames, private paths or local ports of a real host. Example ports in docs/tests: 8090, 9000; `169.254.*` only where already in code.
- No stray binaries in the worktree: compile-check with `go build -o /dev/null ./cmd/sandbox-connect-proxy`.
- Go tests in this task run with the live harness identity unset: `env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID -u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE -u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER go test ./cmd/sandbox-connect-proxy/` (below: `GOTEST`). Final check: `make test`.
- Port numbers: container proxy **18080** (constant), injector **18081** (`inject_port`), socket dir in the container **`/run/harness-host-http`**, socket name **`PORT.sock`**, host temp dir **`${TMPDIR:-/tmp}/harness-sandbox-hosthttp.XXXXXX`**, pipe log **`${TMPDIR:-/tmp}/sandbox-host-pipe-${HARNESS_TASK_ID:-$$}.log`**, connection cap **256**, socket wait **5 s** (50 × 0.1 s).
- Log line prefixes (proxy log): `HOST  `, `DENY  host-http `, `FAIL  host-http `.
- Every refusal is exit 2 with a `[agent-in-podman] HARNESS_SANDBOX_HOST_HTTP: ` prefixed message, before anything is created on the host.

## Review Focus

1. Runner env written with spaces (`8090, 9000/v1/`) — accepted, normalised (Task 1 test `TestParseHostHTTPTrimsSpaces`).
2. Host service not running — agent gets a prompt `502`, not a hang (Task 2 `TestHostPipeClosesWhenDialFails`, Task 3 `TestHostHTTPBadGatewayWhenPipeCloses`).
3. Model silent for a long time before its first byte — no idle cut anywhere (Task 2 `TestTunnelZeroIdleHasNoDeadline`; gate 4 in Task 6).
4. Query strings and trailing slashes on an allowed prefix (`/v1/models?x=1`, `/v1/`) — forwarded (Task 3 `TestPathAllowed` rows).
5. Wrapper refused after the pipe started, or the wrapper killed — pipe exits and removes its sockets (Task 2 `TestWatchParentReturnsWhenParentExits`; Task 4 failure-path test).

---

### Task 1: The grammar and `host-http-spec`

**Files:**
- Create: `cmd/sandbox-connect-proxy/hosthttp.go`
- Create: `cmd/sandbox-connect-proxy/hosthttp_test.go`
- Modify: `cmd/sandbox-connect-proxy/main.go:145-150` (subcommand dispatch)

**Interfaces:**
- Produces:
  - `type hostHTTPPort struct { Port int; Prefixes []string }`
  - `func parseHostHTTP(spec string) ([]hostHTTPPort, error)` — sorted by port; prefixes sorted, de-duplicated; empty/whitespace-only spec → `nil, nil`.
  - `func formatHostHTTP(ps []hostHTTPPort) string` — normalised: `8090/v1/,9000` (one entry per prefix, port order then prefix order).
  - `const hostHTTPSocketDir = "/run/harness-host-http"`
  - `func hostHTTPSocket(dir string, port int) string` → `dir + "/" + strconv.Itoa(port) + ".sock"`
  - `func runHostHTTPSpec(args []string) int` — `sandbox-connect-proxy host-http-spec SPEC`: stdout line 1 the normalised spec, line 2 the ports space-separated; on error stderr `host-http-spec: <err>` and return 2; empty spec prints two empty lines, returns 0.

- [ ] **Step 1: Write the failing tests** (`hosthttp_test.go`)

```go
func TestParseHostHTTP(t *testing.T) {
	ok := []struct{ in, want string }{
		{"8090", "8090"},
		{"9000,8090/v1/", "8090/v1/,9000"},
		{"8090/v1/,8090/health,8090/v1/", "8090/health,8090/v1/"},
		{"", ""},
	}
	// each: parseHostHTTP(in) no error, formatHostHTTP(result) == want
	bad := []string{"0", "65536", "080", "x", "8090/", "8090/v1/../x", "8090/./v1",
		"8090//v1", "8090/v1%2f", "8090/v 1", "8090,", "8090,8090/v1/", "18080x"}
	// each: parseHostHTTP(in) returns an error whose text contains the bad entry
}
func TestParseHostHTTPTrimsSpaces(t *testing.T) { /* " 8090 , 9000/v1/ " -> "8090,9000/v1/" */ }
func TestHostHTTPSocket(t *testing.T) { /* hostHTTPSocket("/run/harness-host-http", 8090) == "/run/harness-host-http/8090.sock" */ }
```

Note `"8090/"`: a prefix of `/` alone is refused (it would mean "all paths"; write `8090`).

- [ ] **Step 2: Run** `GOTEST -run 'HostHTTP'` — Expected: FAIL (undefined: parseHostHTTP).
- [ ] **Step 3: Implement** the Produces list in `hosthttp.go`. Prefix rule: starts with `/`, chars `[A-Za-z0-9._~/-]` only, not `/` alone, no `.`/`..`/empty segment except a single trailing `/`. Port rule: `^[1-9][0-9]{0,4}$`, ≤ 65535. A port with both a bare entry and a prefixed entry → error naming the port. Dispatch `host-http-spec` in `main()` beside `relay`.
- [ ] **Step 4: Run** `GOTEST -run 'HostHTTP'` — Expected: PASS. Also `go build -o /dev/null ./cmd/sandbox-connect-proxy`.
- [ ] **Step 5: Commit** `hosthttp.go hosthttp_test.go main.go` — "sandbox-connect-proxy: the host-http spec grammar"

### Task 2: `tunnel` without an idle deadline, and `host-pipe`

**Files:**
- Modify: `cmd/sandbox-connect-proxy/main.go:385-412` (`copyIdle`)
- Create: `cmd/sandbox-connect-proxy/hostpipe_unix.go` (`//go:build unix`)
- Create: `cmd/sandbox-connect-proxy/hostpipe_other.go` (`//go:build !unix`, `runHostPipe` logs `FATAL host-pipe: only supported on unix`, returns 2 — as `relay_other.go`)
- Create: `cmd/sandbox-connect-proxy/hostpipe_unix_test.go`
- Modify: `main.go` dispatch: `host-pipe` → `runHostPipe`

**Interfaces:**
- Consumes: `parseHostHTTP`, `hostHTTPSocket` (Task 1); existing `tunnel`, `keepAlive`, `dialTimeout`.
- Produces:
  - `copyIdle`/`tunnel` with `idle <= 0` = no deadlines at all (existing callers pass `cfg.idle` > 0, unchanged).
  - `const hostPipeMaxConns = 256`
  - `func serveHostPipe(ln net.Listener, port int, max int)` — per connection: take a slot or close+log `BUSY host-pipe <port>`; dial `tcp4 127.0.0.1:port` with `dialTimeout` (on failure log `FAIL  host-pipe <port> (<err>)` and close); `keepAlive(upstream)`; `tunnel(conn, upstream, 0, "host-pipe:<port>")`.
  - `func watchParent(pid int, every time.Duration)` — returns once `syscall.Kill(pid, 0)` fails.
  - `func runHostPipe(args []string) int` — flags `--parent-pid` `--dir` `--spec` (all required, else 2); ignores SIGHUP/SIGINT/SIGQUIT; for each port: remove stale, `net.Listen("unix", hostHTTPSocket(dir, port))`, chmod 0666, `go serveHostPipe(ln, port, hostPipeMaxConns)`; log `host-pipe: serving <sock> -> 127.0.0.1:<port>`; `watchParent(pid, time.Second)`; remove the sockets; return 0. Any listen/chmod error: log FATAL, remove sockets made so far, return 1.

- [ ] **Step 1: Write the failing tests** (`hostpipe_unix_test.go`)

```go
func TestTunnelZeroIdleHasNoDeadline(t *testing.T)      // net.Pipe pair through tunnel(a,b,0,"t"); writer sleeps 50ms then writes "x"; reader gets "x" (an idle of 0 read as now+0 would time out at once)
func TestHostPipeCopiesBothWays(t *testing.T)          // tcp echo server on 127.0.0.1:0; serveHostPipe on a unix listener in t.TempDir(); write "ping", read "ping"
func TestHostPipeForwardsHalfClose(t *testing.T)        // upstream reads to EOF then writes "done"; client CloseWrite()s after sending; client reads "done"
func TestHostPipeClosesWhenDialFails(t *testing.T)      // port with no listener; client Read returns io.EOF within 2s
func TestHostPipeCapsConnections(t *testing.T)          // serveHostPipe(ln, port, 1); hold one conn open; second conn's Read returns EOF within 2s
func TestWatchParentReturnsWhenParentExits(t *testing.T) // exec "sleep 0.2", watchParent(pid, 20ms) returns within 2s
```

The upstream port for each test comes from a `net.Listen("tcp4", "127.0.0.1:0")` listener.

- [ ] **Step 2: Run** `GOTEST -run 'Tunnel|HostPipe|WatchParent'` — Expected: FAIL (undefined: serveHostPipe).
- [ ] **Step 3: Implement** the Produces list. In `copyIdle`, guard each `SetReadDeadline`/`SetWriteDeadline` with `if idle > 0`.
- [ ] **Step 4: Run** `GOTEST` (whole package — the CONNECT tests must stay green) — Expected: PASS.
- [ ] **Step 5: Commit** — "sandbox-connect-proxy: host-pipe, a byte pipe from a unix socket to a host-loopback port"

### Task 3: The container listeners

**Files:**
- Modify: `cmd/sandbox-connect-proxy/hosthttp.go`
- Modify: `cmd/sandbox-connect-proxy/hosthttp_test.go`
- Modify: `cmd/sandbox-connect-proxy/main.go:179-214` (startup, after the injector block)
- Modify: `cmd/sandbox-connect-proxy/main.go:11-17` (package comment: the second listener kind)

**Interfaces:**
- Consumes: Task 1 types; `injectTransport(unixPath)`, `headerTimeout`, `logf`.
- Produces:
  - `func pathAllowed(prefixes []string, u *url.URL) bool` — spec §3.5; `len(prefixes)==0` → true.
  - `func newHostHTTPProxy(port int, prefixes []string, rt http.RoundTripper) http.Handler` — path check first (`403`, log `DENY  host-http <port> <path>`); else `httputil.ReverseProxy` with `Rewrite`: `SetURL(http://127.0.0.1:<port>)`, `Out.Host = "127.0.0.1:<port>"`, **no** header removal; `ModifyResponse` logs `HOST  <method> <port> <path> -> <status>`; `ErrorHandler` logs `FAIL  host-http <port> <path> (<err>)`, writes 502.
  - startup: if `SANDBOX_HOST_HTTP` non-empty: `parseHostHTTP` (error → FATAL exit 1); per port `net.Listen("tcp", "127.0.0.1:<port>")` (error → FATAL exit 1); serve `http.Server{Handler: newHostHTTPProxy(p.Port, p.Prefixes, injectTransport(hostHTTPSocket(hostHTTPSocketDir, p.Port))), ReadHeaderTimeout: headerTimeout}` in a goroutine; log `host-http: listening on 127.0.0.1:<port> -> <sock> prefixes=<...>`.

- [ ] **Step 1: Write the failing tests** (append to `hosthttp_test.go`)

```go
func TestPathAllowed(t *testing.T) // table over prefixes ["/v1/"] and ["/health"]:
// allowed: "/v1/", "/v1/chat/completions", "/v1/models?x=1", "/health", "/health/x"
// refused: "/", "/v1", "/v1x", "/v1/../slots", "/v1/./x", "/v1//x", "/v1/%2e%2e/slots", "/healthz"
// and prefixes nil: everything allowed

func TestHostHTTPPassesHeadersAndRewritesHost(t *testing.T)
// upstream httptest server on a unix socket in t.TempDir(); handler records Authorization, X-Api-Key, Host, path, body
// POST /v1/chat/completions with Authorization "Bearer agent-key", X-Api-Key "k"
// want: Authorization "Bearer agent-key", X-Api-Key "k", Host "127.0.0.1:8090", same path and body, no X-Forwarded-For

func TestHostHTTPStreamsSSE(t *testing.T)
// upstream writes "data: 1\n\n", flushes, blocks until the test has read it, then writes "data: 2\n\n"
// client reads the first event before the second is written (no buffering)

func TestHostHTTPRefusesOutsidePrefix(t *testing.T)   // prefixes ["/v1/"], GET /slots -> 403, upstream never called
func TestHostHTTPBadGatewayWhenPipeCloses(t *testing.T) // socket path with nothing listening -> 502
```

Use `injectTransport(sock)` as `rt` so the unix dial path is the production one.

- [ ] **Step 2: Run** `GOTEST -run 'PathAllowed|HostHTTP'` — Expected: FAIL.
- [ ] **Step 3: Implement** the Produces list.
- [ ] **Step 4: Run** `GOTEST` — Expected: PASS.
- [ ] **Step 5: Commit** — "sandbox-connect-proxy: host-http listeners in the container"

### Task 4: Wrapper

**Files:**
- Modify: `scripts/sandbox/agent-in-podman.sh`
- Create: `scripts/sandbox/test_host_http.py`

**Interfaces:**
- Consumes: `sandbox-connect-proxy host-http-spec` (Task 1), `host-pipe` (Task 2).
- Produces (container env/mounts read by Task 5): `--env SANDBOX_HOST_HTTP=<normalised spec>`; `-v <dir>/<PORT>.sock:/run/harness-host-http/<PORT>.sock` per port.

Wrapper changes, in file order:

1. Hoist `relay_bin="${HARNESS_SANDBOX_RELAY_BIN:-$sandbox_dir/../../bin/sandbox-connect-proxy}"` next to `sandbox_dir` (`:189`); the relay block (`:1009`) uses it.
2. Move the HARNESS_SERVER_CID parsing (`:1198-1214`, comment included) to just after the runtime `case` (`:398`). Pure parsing; nothing between its old and new place reads `server_*`.
3. Right after it, the validation block, active only when `${HARNESS_SANDBOX_HOST_HTTP:-}` has a non-space character:
   - `fw_mode != proxy` → refuse naming the mode;
   - `[ -x "$relay_bin" ]` else refuse naming the path (`make build`);
   - `out=$("$relay_bin" host-http-spec "$HARNESS_SANDBOX_HOST_HTTP")` failure → refuse with its stderr; `host_http_spec` = line 1, `host_http_ports` (array) = line 2;
   - per port: `18080` → "the egress proxy", `18081` → "the credential injector", `server_port` when `server_ip` matches `127.*|localhost|'[::1]'` → "the harness server".
4. `:1246`: `${SANDBOX_PROXY_PORT:-18080}` → `18080` (the container never gets that variable; spec §3.1).
5. Just before the summary line (`:1419`), the launch block (when `host_http_spec` is set): `host_http_dir=$(mktemp -d …hosthttp.XXXXXX)`; start `"$relay_bin" host-pipe --parent-pid "$$" --dir "$host_http_dir" --spec "$host_http_spec" </dev/null >"$host_pipe_log" 2>&1 &`; wait 50 × 0.1 s for every `$host_http_dir/$p.sock` (stop early if the pid died); on failure: kill the pid, remove `relay_dir`, `history_root`, `host_http_dir` (each only if it matches its own `${TMPDIR:-/tmp}/harness-sandbox-*.` pattern), kill `relay_pid` if set, refuse with the log's last line. On success fill `HOSTHTTP=( --env SANDBOX_HOST_HTTP=… -v …sock:/run/harness-host-http/$p.sock … )`; under gVisor add `--runtime-flag host-uds=open` to `PODMAN_GLOBAL` unless `relay_dir` is set (it already has it).
6. Summary line: `${host_http_spec:+ host-http=$host_http_spec}` after `server-forward`.
7. Reaper: 13th positional `host_http_dir`; after the container is gone, `case "$host_http_dir" in "${TMPDIR:-/tmp}"/harness-sandbox-hosthttp.*) rm -rf -- "$host_http_dir" ;; esac`.
8. `"${HOSTHTTP[@]}"` in the `podman run` argv after `"${NET[@]}"`.
9. Header comment (`:145-149` area): the env var, its grammar, proxy-mode only, slot-level by design (one line on why: task and slot args are one argv).

- [ ] **Step 1: Write the failing tests** (`test_host_http.py`)

`setUpClass`: `go build -o <class tmp>/sandbox-connect-proxy ./cmd/sandbox-connect-proxy` (skip the class with a reason if `go` is not on PATH); the wrapper finds it through `HARNESS_SANDBOX_RELAY_BIN`. Reuse `STUB` and `WRAPPER` from `test_runtime` (`from test_runtime import STUB, WRAPPER`); own `setUp`/`run_wrapper`/`podman_run` in the same shape as `test_runtime.py:60-140`. The real `host-pipe` runs and exits with the wrapper.

```python
def test_off_by_default(self)              # no env: no SANDBOX_HOST_HTTP, no /run/harness-host-http mount, no "host-http=" in summary
def test_mounts_and_env(self)             # "9000,8090/v1/": SANDBOX_HOST_HTTP=8090/v1/,9000; mounts <tmp>/harness-sandbox-hosthttp.*/8090.sock:/run/harness-host-http/8090.sock and 9000; summary has " host-http=8090/v1/,9000"; no --network added
def test_spaces_normalised(self)           # " 8090 , 9000 " -> SANDBOX_HOST_HTTP=8090,9000
def test_gvisor_gets_host_uds(self)        # --runtime=gvisor (HARNESS_SANDBOX_MEMORY=none): "host-uds=open" among --runtime-flag values exactly once
def test_runc_no_host_uds(self)
def test_with_loopback_server_both(self)   # HARNESS_SERVER_CID=ws:127.0.0.1:18542-7: --network pasta:-T,18542 kept AND the 8090 mount present
def test_with_omit_harness_cli(self)       # mounts present
def test_refusals(self)                    # each exit 2, no podman run, message contains the given text:
    # "8090" + --no-firewall -> "firewall=none"; "8090" + --firewall -> "firewall=ip";
    # "18080" -> "egress proxy"; "18081" -> "credential injector";
    # "18542" with HARNESS_SERVER_CID=ws:127.0.0.1:18542-7 -> "harness server";
    # "080" -> "080"; HARNESS_SANDBOX_RELAY_BIN=/nonexistent -> "/nonexistent"
def test_refusal_creates_nothing(self)     # after each refusal: no harness-sandbox-hosthttp.* in TMPDIR
def test_pipe_start_failure_cleans_up(self) # HARNESS_SANDBOX_RELAY_BIN = a stub whose host-http-spec delegates to the real binary and whose host-pipe exits 1 printing "FATAL host-pipe: boom": exit 2, stderr has "boom", no hosthttp dir left
def test_proxy_port_check_ignores_runner_env(self) # SANDBOX_PROXY_PORT=19000 in runner env, HARNESS_SERVER_CID=ws:127.0.0.1:18080-* -> refused "egress proxy"
```

- [ ] **Step 2: Run** `python3 -m unittest scripts/sandbox/test_host_http.py -v` (from the repo root, `cd scripts/sandbox` if the import needs it) — Expected: FAIL.
- [ ] **Step 3: Implement** items 1–9.
- [ ] **Step 4: Run** `bash -n scripts/sandbox/agent-in-podman.sh && python3 -m unittest discover -s scripts/sandbox -p 'test_*.py'` — Expected: PASS (all sandbox tests, `test_runtime.py`'s loopback tests included).
- [ ] **Step 5: Commit** — "sandbox: HARNESS_SANDBOX_HOST_HTTP in the wrapper"

### Task 5: Entrypoint, probe, docs

**Files:**
- Modify: `scripts/sandbox/entrypoint.sh:18-90`
- Modify: `scripts/sandbox/probe.sh` (after the server probes, `:199`)
- Modify: `docs/sandbox-features.md` (new section before "Credential injection")
- Modify: `docs/sandbox-security.md` (security model, after the harness-server carve-out text)
- Modify: `scripts/sandbox/README.md` "Documentation" list if it enumerates feature sections

Entrypoint, proxy branch, when `SANDBOX_HOST_HTTP` is set:
- before the proxy starts: `chown "$PROXY_UID" /run/harness-host-http && chmod 0700 /run/harness-host-http` or `FATAL: cannot restrict /run/harness-host-http to the proxy uid; refusing to expose the host pipes to the agent`, exit 1;
- after the injector wait: for each port (`for e in ${SANDBOX_HOST_HTTP//,/ }; do p=${e%%/*}`, de-duplicated) wait as for the injector; else `FATAL: host-http listener not listening on 127.0.0.1:<port>; refusing to start the agent without it`, exit 1;
- `export NO_PROXY=127.0.0.1 no_proxy=127.0.0.1` (merge with the injector branch: set once if either is on).

Probe (spec §3.7), all lines `n/a (not configured)` when `SANDBOX_HOST_HTTP` is unset:
- `host_http_<port>`: `curl -sS -m 6 -o /dev/null -w '%{http_code}' http://127.0.0.1:<port><first prefix or />`, with `(expect a status from the host service; 403 = the listener refused, 000 = not reached)`;
- `host_http_<port>_outside_prefix` (ports with prefixes): `/harness-probe-outside` → expect `403`;
- `host_http_socket_dir`: `ls /run/harness-host-http 2>&1` → expect permission denied.

Docs: the content listed in spec §3.8, including: `127.0.0.1` not `localhost`; rebuild the image (`scripts/sandbox/build.sh`) and `make build` for the host binary; refusals; the per-task form is deliberately absent and why.

- [ ] **Step 1:** `bash -n scripts/sandbox/entrypoint.sh scripts/sandbox/probe.sh` — Expected: no output.
- [ ] **Step 2:** `python3 -m unittest discover -s scripts/sandbox -p 'test_*.py'` — Expected: PASS.
- [ ] **Step 3: Commit** — "sandbox: host-http in the entrypoint, the probe and the docs"

### Task 6: Gates on a real host (spec §5)

Not code; the record goes into the spec's §5 (results + the commands) and, where a measurement contradicts the design, back to the operator before any change.

- [ ] **Step 1:** `make build` in this worktree; `scripts/sandbox/build.sh` (image with the new proxy/entrypoint).
- [ ] **Step 2 (gate 3, first):** stub OpenAI-compatible server on the host's `127.0.0.1:8090` streaming SSE (`/v1/chat/completions`, `/v1/models`); runner slot with `HARNESS_SANDBOX_HOST_HTTP=8090/v1/`, opencode configured with `baseURL http://127.0.0.1:8090/v1`; one-shot answers. If opencode ignores `NO_PROXY` (request lands on 18080 → 405 in the proxy log): implement spec §3.6's fallback in `entrypoint.sh` (unset `HTTP_PROXY`/`http_proxy` for the agent when `SANDBOX_HOST_HTTP` is set), rebuild the image, rerun.
- [ ] **Step 3 (gate 1):** `probe.sh` via `sandbox-bash`, runc and `--runtime=gvisor`: `host_http_8090` = a status from the stub, `_outside_prefix` = 403, `host_http_socket_dir` = permission denied.
- [ ] **Step 4 (gate 2):** both runtimes with the harness server on the host's loopback (dummy harness): `harness-cli ls` works and `host_http_8090` reached in the same run.
- [ ] **Step 5 (gate 4):** stub delays its first byte 330 s; the request completes through the listener and the pipe.
- [ ] **Step 6:** `make test` — Expected: PASS. Commit the spec's §5 record.
