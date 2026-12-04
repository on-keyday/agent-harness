# Isolated agent state and run archives in the sandbox — Design

Status: design; direction chosen by the operator (2026-12-04). Second of the
three requests in `2026-12-04-sandbox-host-http-design.md` §9 (opencode state
per slot), widened by the operator to "cut the sharing with the host, and keep
what each run did".

## 1. Problem

A sandboxed opencode mounts the host's four opencode directories read-write
(`agent-in-podman.sh`, the opencode entry of the agent table):
`~/.config/opencode` (config, plugins), `~/.local/share/opencode` (`auth.json`,
`opencode.db` with every session), `~/.cache/opencode`, `~/.local/state/opencode`.
For an agent that reads attacker-supplied text this gives a hijacked agent:

1. **Code execution on the host.** opencode loads every `.js`/`.ts` file in
   `~/.config/opencode/plugins/` at startup. Measured 2026-12-04 (opencode
   2.4.2): a file placed there ran under the next host `opencode run`,
   `child_process.execSync("id -un")` included, with no visible change to the
   run. The sandbox can write that directory, so the next unsandboxed opencode
   on the host runs what the sandbox left.
2. **Reading and rewriting every other session** in `opencode.db`, the host's
   own and other tasks' included. In the motivating use the agent writes a
   program that answers the attacker, so whatever it reads can leave in that
   program.

Every other agent shares host state too (claude's `projects/`, pi's sessions,
`~/.codex`, `~/.gemini`, kiro's store); `--history-window` narrows it for
claude, pi and codex. This design fixes opencode and leaves the shape open for
the others (§9).

At the same time, a run that meets a real prompt injection is research
material: discarding its state at the end loses it. And the state the agent
wrote is the agent's own account — a hijacked agent can edit it before it
exits.

## 2. Approaches

| | Approach | Trade-off |
|---|---|---|
| A | Per-slot persistent directory or podman volume | Resume and caches survive; but a planted plugin runs in every later run, and one run reads the sessions of earlier runs — in this use, one attacker's run reads another attacker's |
| B | **Empty per-run state, archived at the end** (chosen) | Nothing carries from one run to the next and nothing reaches the host's opencode; no resume across runs; the archive keeps each run for study |
| C | Empty per-run state, discarded | Simplest; loses every observed injection |

**DECIDED (operator, 2026-12-04): B**, plus a record of the host-service
traffic taken outside the sandbox (§3.4), because the archived state is
writable by the agent it describes. A (a volume) stays possible later as a
value of the same flag (§9).

## 3. Design

### 3.1 `--isolated-state` (wrapper flag)

`--isolated-state`: the agent's config directories (the table's
`A_CONFIG_MOUNTS`) are not mounted from the host. Each path gets an empty
directory of a per-run root instead, mounted at the same path — the mechanism
`--history-window` and injection already use (`history_root`,
`harness-sandbox-root.XXXXXX`, created with every mount target so podman does
not create root-owned parents; removed by the reaper once the container is
gone).

- A flag, not runner env: it only narrows. A task adding it loses nothing; a
  slot that puts it in `--agent-args` cannot have it removed by a task (args
  are concatenated, and there is no opposite flag).
- Agents: opencode only (`A_ISOLATED=1` in the table). Any other agent exits 2:
  codex, agy and kiro keep their login in those directories, so an empty one
  has no login; claude and pi already keep the credential out by injection and
  narrow history with `--history-window`.
- Exits 2 together with `--history-window` and with `--mount-auth`.
- **Exits 2 when the agent args ask for a resume** (opencode: `--continue`,
  `-c`, `--session`, `-s`). The resume templates of the opencode preset pass
  `--continue`; under isolated state there is no earlier session, and a
  resume that silently starts a new conversation is the failure the opencode
  table comment already warns about. (My call, from the operator's acceptance
  of "no resume across runs".)
- Summary line: `auth=isolated` (in place of `mount`), `history=isolated`.
- Starting from empty is measured to work offline: opencode 2.4.2 answered
  through `@ai-sdk/openai-compatible` with no provider package in its cache
  (it is bundled), and with its model-catalog fetch denied
  (`HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE=`, 2026-12-04). Gate 1 re-measures
  it with all four directories empty.

### 3.2 Seeding the config (runner env)

`HARNESS_SANDBOX_ISOLATED_SEED_<AGENT>=DIR` (opencode:
`HARNESS_SANDBOX_ISOLATED_SEED_OPENCODE`): the contents of `DIR` are copied
into the per-run `~/.config/opencode` before the container starts. This is
where the provider definition (`baseURL`, model) and the key live; a key file
inside `DIR` is copied with it. Copied, not mounted: the copy is the run's own
and is archived with it; the host directory is never visible to the container.

- Missing or not a directory: exit 2. Set without `--isolated-state`: ignored
  with a warning (the host's config is mounted then).
- Unset: the run starts with an empty config (opencode's defaults).
- The table field naming the seeded directory: `A_ISOLATED_SEED=".config/opencode"`.

### 3.3 Run archive (runner env)

`HARNESS_SANDBOX_RUN_ARCHIVE=DIR`: every run gets
`DIR/<run-id>/` (mode 0700), `<run-id>` = `<task-id or pid<$$>>-<UTC
%Y%m%dT%H%M%SZ>`. The directory is created by the wrapper before the
container starts and is never mounted into any container. The reaper fills it
after the container is gone:

| file | content | when |
|---|---|---|
| `run.txt` | the wrapper's summary line, start and end times, the container's removal status | always |
| `state.tar` | the per-run state root (§3.1) | `--isolated-state` |
| `proxy.log` | a copy of the run's proxy log | proxy mode with a log file |
| `host-pipe.log` | a copy of the host pipe's log | `HARNESS_SANDBOX_HOST_HTTP` |
| `host-http/` | the traffic record (§3.4), written during the run | `HARNESS_SANDBOX_HOST_HTTP` |

- Without `--isolated-state` there is no `state.tar`: the state is the host's
  own store.
- `--isolated-state` without an archive is allowed: the state is discarded
  with the run (approach C). The summary line carries `archive=<dir>` or
  `archive=none` whenever `--isolated-state` is on, so a discarding slot is
  visible. (My call.)
- `state.tar` may hold whatever the agent planted (a plugin, a poisoned
  session). The docs say to unpack it for reading only, never as an opencode
  home.
- The proxy log is mounted into the container and written there; it is the
  agent-reachable record. `host-http/` is the one the agent cannot touch.
- The harness's transcripts (`transcript ls/show`, the TUI's and WebUI's
  transcript views) read opencode through the host's opencode CLI and the
  host's store (`runner/transcript/opencode.go`), so an isolated run has no
  transcript there. Its record is the archive. **DECIDED (operator,
  2026-12-04): accepted**; the docs say so.
- The archive is not pruned. Retention is the operator's.
- Unwritable `DIR` (not creatable, not a directory): exit 2 before anything is
  created.

### 3.4 Traffic record (`host-pipe --capture DIR`)

When the archive is on and `HARNESS_SANDBOX_HOST_HTTP` is set, the wrapper
passes `--capture DIR/<run-id>/host-http` to `sandbox-connect-proxy
host-pipe`. Per accepted connection the pipe writes the bytes of each
direction, unparsed, to `<port>-<n>.up` (sandbox → host service) and
`<port>-<n>.down`, `n` counting connections from 1 per port, and logs
`CAPTURE <port> <n>` with the time. The pipe still parses nothing: it copies
the same bytes to the file as to the peer.

- A write error on a capture file closes that connection and is logged: a run
  that was asked to be recorded does not continue unrecorded.
- The record holds the agent's `Authorization` header (the host service's key)
  in clear. The archive directory is 0700.
- No size bound (the motivating service is a local model; responses are
  text). Noted in the docs.

### 3.5 Docs

- `docs/sandbox-features.md`: a section "Isolated state and run archives",
  including that an isolated run has no harness transcript (§3.3).
- `docs/sandbox-agents.md`: opencode's paragraph on its four mounts points to it.
- `docs/sandbox-security.md`: the plugin path (§1) as a property of mount
  auth for opencode; isolated state as its fix; the archive's two kinds of
  record (agent-writable vs. not).
- Wrapper header: the flag and both env variables.

## 4. Tests (offline)

`scripts/sandbox/` (stub podman, the real `sandbox-connect-proxy` built as in
`test_host_http.py`):

- `--isolated-state` with opencode: no host config path in any `-v`; the four
  paths mounted from one `harness-sandbox-root.*`; `auth=isolated` in the
  summary.
- Refusals: another agent; with `--history-window`; with `--mount-auth`; a
  missing seed directory; an unwritable archive directory.
- Seed: a file in the seed directory appears in the per-run
  `.config/opencode`; the seed directory itself is not mounted.
- Archive: the run directory exists with mode 0700; after the (stub)
  container is gone the reaper writes `run.txt`, `state.tar` (holding the
  seeded file), the log copies; with host-http, `--capture` reaches the pipe.

`cmd/sandbox-connect-proxy`:

- host-pipe with `--capture`: both directions recorded byte-exact, half-close
  included; a second connection gets `n=2`; an unwritable capture directory
  fails the start; without `--capture` nothing is written.

## 5. Gates (real host)

1. opencode one-shot, `--isolated-state`, the seed directory holding a config
   for the host-http stub and its key as a file: the answer arrives; the
   host's four opencode directories are byte-identical before and after
   (`find … -newer` + checksums).
2. A plugin written into `~/.config/opencode/plugins/` during an isolated run
   does not run in a host `opencode run` afterwards, nor in the next isolated
   run.
3. Archive: the run directory holds `run.txt`, `state.tar` (the session in
   its `opencode.db`), `proxy.log`, `host-pipe.log`, and `host-http/` whose
   `.up` contains the prompt text and `.down` the stub's SSE answer.
4. The interactive TUI starts with `--isolated-state` and the seeded model.
5. gVisor and runc.

## 6. Decisions

| # | Decision | By |
|---|---|---|
| D1 | Empty per-run state, archived (B) | operator, 2026-12-04 |
| D2 | Traffic recorded outside the sandbox as well | operator, 2026-12-04 |
| D3 | Flag for isolation (narrows); runner env for the seed and the archive (they name host paths) | me |
| D4 | opencode only for now; the table field makes it per-agent | me |
| D5 | Seed copied, not mounted | me |
| D6 | Raw bytes per connection and direction, no parsing | me (follows from the host pipe's design) |
| D7 | A capture write error closes the connection | me |
| D8 | No harness transcript for an isolated run; the archive is its record | operator, 2026-12-04 |
| D9 | Resume args refused under isolated state; `archive=none` allowed and shown | me (operator reviewed, 2026-12-04) |

## 7. Left to the builder

Variable and helper names inside the wrapper; the exact `run.txt` layout;
test helper names.

## 8. Request → design

| request 2 (`2026-12-04-sandbox-host-http-design.md` §9) | met by |
|---|---|
| per slot or task, opencode's four XDG directories replaced | §3.1 (per run, which is narrower than per slot) |
| the key inside that dedicated config | §3.2 |
| (operator, added) keep each run for study | §3.3, §3.4 |

## 9. Follow-ups / non-goals

- A persistent volume as `--isolated-state=NAME` (approach A), if a use
  appears that wants resume.
- Other agents: needs a login story per agent (codex, agy, kiro) or composes
  with injection (claude, pi).
- The project-level `.opencode/plugins/` in the worktree: the worktree is
  writable by design, so a host opencode started in it later loads what the
  sandbox wrote there. Not closed by this design; it belongs in the residual
  risk write-up (request 3).
- Archive pruning, size bounds on the traffic record.
- A transcript reader for archived runs (D8). It would read the archived
  `opencode.db` with sqlite directly: running opencode on the archive loads
  whatever plugin the run planted.
