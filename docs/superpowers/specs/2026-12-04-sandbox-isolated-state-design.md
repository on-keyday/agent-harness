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
claude, pi and codex. This design gives every agent the same way out, by one
rule (§3.1).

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

`--isolated-state`, one rule for every agent: **what comes in is the seed
(§3.2), and nothing goes back.**

- **In.** No host directory or file of the agent's state is mounted. Each
  entry of the table's `A_CONFIG_MOUNTS` (relative to the home) gets an empty
  directory of a per-run root instead, mounted at the same path under the
  container's home — the mechanism `--history-window` and injection already
  use (`history_root`, `harness-sandbox-root.XXXXXX`, created with every mount
  target so podman does not create root-owned parents; removed by the reaper
  once the container is gone). An entry the table lists as a file
  (`A_HISTORY_ROOT_FILES`, claude's `.claude.json`) gets a file holding `{}`,
  as under the history window. Not copied from the host either: injection's
  `A_INJECT_COPY` / `A_INJECT_RO`, the history window's `A_RO_CONFIG` /
  `A_RO_DIRS` / `A_CRED_FILES`, `A_SHARED_DIRS`, the codex rollout import.
- **Out.** Nothing the run writes reaches the host's agent state: no
  `A_INJECT_SYNC` carry-back, no codex rollout export or re-index.
- **The credential is not the wrapper's judgment.** Whatever the agent needs
  to reach its model comes in the seed (a local model's endpoint and key, or a
  vendor login file the operator chooses to expose), or through injection when
  the operator also passes `--inject-auth` (claude, pi): injection puts nothing
  in the agent's state, so it does not break the rule. Under `--isolated-state`
  injection is not the default (it is otherwise for claude and pi): a seed may
  point the agent elsewhere, and pi's injected `models.json` would shadow the
  seed's. An agent the seed does not equip fails as an agent with no login
  does. (My call, from the operator's "the same handling for every agent",
  2026-12-04.)
- Every agent, `bash` included (its table mounts nothing, so the flag changes
  only the summary). Exits 2 with `--history-window` and with `--mount-auth`:
  both mount host state.
- A flag, not runner env: it only narrows. A task adding it loses nothing; a
  slot that puts it in `--agent-args` cannot have it removed by a task (args
  are concatenated, and there is no opposite flag).
- **Exits 2 when the agent args ask for a resume.** Under isolated state there
  is no earlier session, and a resume that silently starts a new conversation
  is the failure the opencode table comment already warns about. The resume
  arguments are data in the table, `A_RESUME_ARGS`: what the agent's preset
  resume templates pass, plus the agent's own short forms (`--help`); the scan
  stops at `--`. (My call, from the operator's acceptance of "no resume across
  runs".)
- Summary line: `auth=isolated` (or `auth=inject` with `--inject-auth`),
  `history=isolated`.
- Starting from empty is measured to work offline for opencode: 2.4.2
  answered through `@ai-sdk/openai-compatible` with no provider package in its
  cache (it is bundled), and with its model-catalog fetch denied
  (`HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE=`, 2026-12-04). Gate 1 re-measures
  it with all four directories empty.

### 3.2 Seeding the config (runner env)

`HARNESS_SANDBOX_ISOLATED_SEED=DIR`, one variable for every agent. `DIR` is
laid out like a home: `DIR/.config/opencode/opencode.json`,
`DIR/.codex/config.toml`, `DIR/.claude/settings.json`. For each entry of the
running agent's `A_CONFIG_MOUNTS`, `DIR/<entry>` is copied, if it exists, into
the per-run root before the container starts; the rest of `DIR` is not
(one seed can serve several agents of a slot). This is where a provider
definition (`baseURL`, model) and its key live. Copied, not mounted: the copy
is the run's own and is archived with it; `DIR` is never visible to the
container. Symlinks are followed (`cp -RL`): the container could not follow a
link to a host path.

- Missing or not a directory: exit 2. Set without `--isolated-state`: ignored
  with a warning (the host's config is mounted then).
- Unset, or holding nothing for this agent: the run starts empty (the agent's
  defaults).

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
- `state.tar` may hold whatever the agent planted (a plugin, an extension, a
  hook, a poisoned session). The docs say to unpack it for reading only, never
  as an agent's home.
- The proxy log is mounted into the container and written there; it is the
  agent-reachable record. `host-http/` is the one the agent cannot touch.
- The harness's transcripts (`transcript ls/show`, the TUI's and WebUI's
  transcript views) read the host's agent stores (for opencode through the
  host's opencode CLI, `runner/transcript/opencode.go`), so an isolated run
  has no transcript there. Its record is the archive. **DECIDED (operator,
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
- `docs/sandbox-agents.md`: one line in the shared part pointing to it, and
  which agents' empty start is measured (opencode, claude with injection) and
  which is not.
- `docs/sandbox-security.md`: the plugin path (§1) as a property of mount
  auth for opencode; isolated state as its fix; the archive's two kinds of
  record (agent-writable vs. not).
- Wrapper header: the flag and both env variables.

## 4. Tests (offline)

`scripts/sandbox/` (stub podman, the real `sandbox-connect-proxy` built as in
`test_host_http.py`):

- `--isolated-state` for each agent of the table: no `-v` source under the
  fake home; every `A_CONFIG_MOUNTS` entry mounted from one
  `harness-sandbox-root.*`; `auth=isolated` in the summary. claude and pi with
  `--inject-auth`: the injection's mounts and env, and no host config copied.
- Refusals: with `--history-window`; with `--mount-auth`; each agent's resume
  arguments; a missing seed directory; an unwritable archive directory.
- Seed: a file under the seed's `.config/opencode` appears in opencode's
  per-run root, one under `.codex` does not; the seed itself is not mounted.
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
   does not reach the host's opencode directories (their digest is
   unchanged) and does not run in the next isolated run. A host `opencode run`
   is not part of the gate: it would write the operator's real opencode state.
3. Archive: the run directory holds `run.txt`, `state.tar` (the session in
   its `opencode.db`), `proxy.log`, `host-pipe.log`, and `host-http/` whose
   `.up` contains the prompt text and `.down` the stub's SSE answer.
4. The interactive TUI starts with `--isolated-state` and the seeded model.
5. claude one-shot with `--isolated-state --inject-auth` and an empty seed:
   the answer arrives through the relay; the host's `~/.claude` and
   `~/.claude.json` are byte-identical before and after.
6. gVisor and runc.

codex, agy, kiro and pi are not measured with a real seed: their mount shapes
are tested offline, and the docs say their empty start is unmeasured.

### Results (measured 2026-12-04)

Host: Linux 7.3, podman 6.2.1, runsc release-20261123.1, opencode 2.4.2,
claude 2.1.336; `harness-agent-sandbox:latest` as built for the host-http
gates (this design changes nothing in the image). The host binary was built
from this tree. Common environment, `<G>` a scratch directory:

```
python3 scripts/sandbox/host_http_stub.py 18690 &
E="HARNESS_SANDBOX_RELAY_BIN=<G>/sandbox-connect-proxy HARNESS_SANDBOX_RUN_ARCHIVE=<G>/archive"
O="$E HARNESS_SANDBOX_HOST_HTTP=18690/v1/ HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE= HARNESS_SANDBOX_ISOLATED_SEED=<G>/seed"
# <G>/seed/.config/opencode/opencode.json: provider "stub" (@ai-sdk/openai-compatible),
#   baseURL http://127.0.0.1:18690/v1, apiKey "{file:$HOME/.config/opencode/key}",
#   model stub/stub-model; <G>/seed/.config/opencode/key holds the key
digest() { find ~/.config/opencode ~/.local/share/opencode ~/.cache/opencode ~/.local/state/opencode \
  -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum; }
```

| Gate | Command (from a scratch git repo) | runc | gVisor |
|---|---|---|---|
| 1 | `env $O scripts/sandbox/opencode-in-podman.sh --omit-harness-cli --runtime=R --isolated-state run --standalone 'say hi'` | `stub says hi`, rc 0; `digest` identical before and after every gate | same |
| 2 | a "hijacked agent": `HARNESS_SANDBOX_OPENCODE_BIN=<a script writing ~/.config/opencode/plugins/marker.js>`, the plugin writing a file into the worktree at import; then gate 1's command again | no marker; the planting run's `state.tar` holds `marker.js`, the next run's does not; `digest` identical, the host's `plugins/` unchanged | same |
| 2 (control) | gate 1's command with `marker.js` in the seed | the marker appeared: the detector works | — |
| 3 | the archives of gate 1 | `run.txt` (summary, `start`, `end`, `container removed`), `state.tar` (the seeded `opencode.json` and `key`; `opencode.db` with 1 `session_v2` row and 3 `session_message` rows, read with `sqlite3` from an unpacked copy), `proxy.log`, `host-pipe.log` (`capturing to …`, `CAPTURE 18690 1`, `… 2`), `host-http/18690-{1,2}.{up,down}` mode 0600: `.up` holds `say hi` and `Authorization: Bearer <the seed's key>`, `.down` the stub's `text/event-stream` | same |
| 4 | `script -qfc "stty rows 40 cols 140; env $O … --isolated-state --standalone"`, ended by `timeout 40` | the TUI drew `Stub Model` | same |
| 5 | `env $E scripts/sandbox/claude-in-podman.sh --omit-harness-cli --runtime=R --isolated-state --inject-auth --dangerously-skip-permissions --model haiku -p '<write $HOME/.claude/gate5-marker-R, reply done>'` | `done`, rc 0; 2 `INJECT POST sandbox-relay /v1/messages -> 200`; the marker and the conversation's `projects/<cwd>/` exist in `state.tar` and not on the host | same |

Gate 2's first detector (a named export writing from inside the plugin
function) did not fire even when seeded; the control caught it, and the gate
was re-run with the import-time form the §1 measurement used. Gate 5 first
ran from a worktree under `/tmp/<user-dir>/…`: podman created that parent
root-owned in the container and claude refused it as its temp directory —
the location, not this design; the gate passed from `/tmp/<dir>`. After every
run no container, no `host-pipe` process and no per-run root or host-http
directory of these runs was left.

## 6. Decisions

| # | Decision | By |
|---|---|---|
| D1 | Empty per-run state, archived (B) | operator, 2026-12-04 |
| D2 | Traffic recorded outside the sandbox as well | operator, 2026-12-04 |
| D3 | Flag for isolation (narrows); runner env for the seed and the archive (they name host paths) | me |
| D4 | Every agent by one rule (seed in, nothing back); per-agent differences only as table data (`A_RESUME_ARGS`) | operator, 2026-12-04 |
| D5 | Seed copied, not mounted; one variable, laid out like a home | me |
| D6 | Raw bytes per connection and direction, no parsing | me (follows from the host pipe's design) |
| D7 | A capture write error closes the connection | me |
| D8 | No harness transcript for an isolated run; the archive is its record | operator, 2026-12-04 |
| D9 | Resume args refused under isolated state; `archive=none` allowed and shown | me (operator reviewed, 2026-12-04) |
| D10 | The credential comes from the seed or from an explicit `--inject-auth`; injection is not the default under isolated state | me |

## 7. Left to the builder

Variable and helper names inside the wrapper; the exact `run.txt` layout;
test helper names.

## 8. Request → design

| request 2 (`2026-12-04-sandbox-host-http-design.md` §9) | met by |
|---|---|
| per slot or task, opencode's four XDG directories replaced | §3.1 (per run, which is narrower than per slot) |
| the key inside that dedicated config | §3.2 |
| (operator, added) keep each run for study | §3.3, §3.4 |
| (operator, added) the same handling for every agent | §3.1, §3.2 |

## 9. Follow-ups / non-goals

- A persistent volume as `--isolated-state=NAME` (approach A), if a use
  appears that wants resume.
- Measuring the empty start of codex, agy, kiro and pi with a real seed.
- The project-level `.opencode/plugins/` in the worktree: the worktree is
  writable by design, so a host opencode started in it later loads what the
  sandbox wrote there. Not closed by this design; it belongs in the residual
  risk write-up (request 3).
- Archive pruning, size bounds on the traffic record.
- A transcript reader for archived runs (D8). It would read the archived
  stores directly (for opencode, `opencode.db` with sqlite): running an agent
  on the archive loads whatever the run planted.
