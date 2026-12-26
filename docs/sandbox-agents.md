# Sandbox: Supported Agents and Upstream Checks

For sandbox setup and overview, see [`scripts/sandbox/README.md`](../scripts/sandbox/README.md).

## Supported agents

Which agent runs is `--sandbox-agent NAME` (default `claude`), and every
per-agent difference lives in ONE table at the top of `agent-in-podman.sh`.
An unknown name exits 2 rather than falling back to claude: a slot quietly
running the wrong agent looks identical to the right one in every listing.

| agent | host binary bridged in | config mounted (mount auth) | token auth |
|---|---|---|---|
| claude | `~/.local/bin/claude` | `~/.claude` + `~/.claude.json`, only under `--mount-auth`: by default the credential is injected (see "Credential injection") | yes (`setup-token`) |
| codex | resolved release `bin/` directory, including helpers | `~/.codex` | **no** |
| agy | `~/.local/bin/agy` | `~/.gemini` | **no** |
| opencode | `/usr/bin/opencode` | `~/.config/opencode` + `~/.local/share/opencode` + `~/.cache/opencode` + `~/.local/state/opencode` | **no** |
| pi | the `pi-coding-agent` package directory (ro) | `~/.pi`, only under `--mount-auth`: by default the credential is injected (see "Credential injection") | **no** |
| kiro | `~/.local/bin/kiro-cli` | `~/.kiro` + `~/.local/share/kiro-cli` | **no** |
| bash | — (the image's own) | — | — |
| harness-agent | this checkout's `bin/harness-agent`, run as `tool-server` | — (its key and config stay on the host, below) | — |

No agent is installed into the image: the host binary is bind-mounted over the
container path. Measured 2026-08-18 that all three run on the image's glibc
2.36 — claude is a Bun ELF, agy is glibc-dynamic (197MB), codex is static-pie
musl and so libc-independent by construction; opencode (Bun ELF, added
2026-08-19) likewise. kiro-cli 3.8.0 (added 2026-12-02) is one glibc-dynamic
ELF linking only libc, libm and libgcc_s, and needs glibc >= 2.34 on x86_64,
which 2.36 meets. A missing host binary is an error (exit 2) for every agent,
because exec'ing a container path that does not exist surfaces several layers
from the actual cause. (claude used to fall back to an npm copy in the image,
or run it under `--image-agent`; both were removed 2026-12-04.)

**Each agent's own egress domains** (the agent table's `A_DOMAINS`: its API,
login and telemetry hosts, reached under `--firewall-proxy` and `--firewall`)
can be replaced per agent from the runner's environment:
`HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>=host[:port][,host[:port]…]`, `<AGENT>` upper-case
(`…_OPENCODE`, `…_PI`). Set but empty means **none**: opencode with a provider
on the host's loopback (see [Host HTTP services](sandbox-features.md#host-http-services-harness_sandbox_host_http-opt-in-per-slot))
runs without `opencode.ai` and `models.opencode.ai`. It still tries them —
`models.opencode.ai` for its model catalog, and the TUI `opencode.ai` too —
so the proxy log shows their `DENY`s; measured 2026-12-04 (opencode 2.4.2,
gVisor): a one-shot answered through the host service, and the TUI started
with the local model selected. Per agent because one
runner carries several sandboxed agents. Unset keeps the table's list; a value
that is not a host, `*.host` or either with `:port` exits 2 (and a `:port` or
a `*.` under `--firewall`, whose ip allowlist is address-only, exits 2 too; an
entry names one host, `*.host` the hosts under it); credential injection still
empties the list,
and `--allow-domain` still adds to it. The runner log's line reads
`agent-domains=<list>` or `agent-domains=none` when it is set.

opencode is the one whose host binary is **not** under your home: the Arch
package installs it at `/usr/bin/opencode`. Nothing in the bridge cares, but
check which one `opencode` resolves to before assuming — the upstream
curl/npm installer puts a *separate* copy at `~/.opencode/bin/opencode` and
prepends that to `PATH` in `~/.bashrc`, so a machine with both silently runs the
older one everywhere, this wrapper included.
`HARNESS_SANDBOX_OPENCODE_BIN` can select an exact candidate binary without
replacing the installed `/usr/bin/opencode` (the upstream probe uses this).

Which files make up an agent's program is written once, in
`scripts/agent_binaries.py`. This wrapper and `scripts/kvm-runner/` (which copies
agents into a VM) both ask it, and an agent with no row there is refused.

Codex is a release bundle rather than a single executable. The wrapper resolves
`~/.local/bin/codex` and mounts it and the `codex-*` executables beside it
read-only in `/opt/harness-codex-bin`. Codex then finds `codex-code-mode-host`
beside itself; without that helper it starts and every tool call fails, so a
codex that lacks it is refused. `check_codex_release.py` fails on a release with
an executable that pattern misses. The launcher puts the selected executable's
directory first on `PATH` for subprocesses too.

pi is a node **package**, not one binary: its `dist/bundle/cli.js` loads its
siblings and `node_modules/` by relative path, so the whole package directory
is mounted read-only at its host path and `cli.js` runs there on the image's
node (v22.22.3; pi requires >= 22.19). The package is
`HARNESS_SANDBOX_PI_PKG` if set, else the one the `pi` on `PATH` links to, else
the highest-versioned copy under `~/.nvm/versions/node/*` — the case where `pi`
is a wrapper script pinning an nvm interpreter rather than npm's symlink.
`--print`, `--continue` and an interactive session were verified on pi 1.0.3
(2026-10-17), as was `--firewall-proxy`, through which pi needs only its
provider host. **The allowlisted `openrouter.ai` is the provider of the host
this was measured on, not pi's**, and it matters only under `--mount-auth`:
by default (credential injection) the provider is reached by the injector and
taken from `settings.json`, and pi's domain list is not used. Under
`--mount-auth`, on a host whose `~/.pi/agent` uses another provider, set
`HARNESS_SANDBOX_AGENT_DOMAINS_PI=<host>[:port][,<host>[:port]…]` in the runner's
environment (above; it replaced `HARNESS_SANDBOX_PI_DOMAINS` on 2026-12-04,
which is no longer read). To find the name, run once and read the
`DENY` lines in the proxy log (the runner log's `[agent-in-podman]` line names
the file). The wrapper turns off pi's version check on every run
(`PI_SKIP_VERSION_CHECK`; the read-only package cannot be updated from inside)
and its remaining automatic traffic under a firewall (`PI_OFFLINE`).

kiro keeps everything in the two directories the table mounts (a run on an
empty HOME created only those): `~/.kiro` holds settings, sessions (its
transcript store), session leases, workspace trust and logs, and
`~/.local/share/kiro-cli/data.sqlite3` holds the login. Its allowlist is
`management.us-east-1.kiro.dev`, `runtime.us-east-1.kiro.dev` and
`app.kiro.dev`, measured 2026-12-02 (kiro-cli 3.8.0, GitHub login, free tier)
under `--firewall-proxy`: with an empty list the one-shot failed with
`ModelRegistryUnavailableError` and the proxy refused exactly those three by
name, plus telemetry; with them allowed it completed.
`telemetry.us-east-1.kiro.dev` and `client-telemetry.us-east-1.amazonaws.com`
stay refused without affecting the run. **The region is the login's**: an IAM
Identity Center login in another region would be refused by name on that
region's hosts. `--firewall` (ip mode) and interactive use inside the
container are not measured.

**codex, agy, opencode and kiro are mount-auth only.** None has a known
revocable-token mode of the kind claude's `setup-token` provides, so running them
here puts that provider's credentials in the container with no narrower option:
`~/.codex/auth.json` for codex, `~/.gemini` for agy — the latter shared with
gemini-cli, so it carries that product's credentials too (tier-ineligible on
this host, but present) — `~/.local/share/opencode/auth.json` for opencode,
and `~/.local/share/kiro-cli/data.sqlite3` for kiro. kiro also reads
`KIRO_API_KEY`, but that needs a paid plan and a stored login takes precedence
over it, so the wrapper offers no mode built on it. The default `--firewall-proxy` mode is the mitigation that matters for them,
since it removes raw-socket egress entirely; `--no-firewall` gives that up.
**pi and claude are the exceptions**: by default their credential never enters
the container (see [Credential injection](sandbox-features.md#credential-injection---inject-auth-pi-and-claude-on-by-default)). Under `--mount-auth` it is in
`~/.pi/agent/auth.json` / `~/.claude/.credentials.json`, and the mount is also
read-write for what the host's own agent loads and runs — pi's `settings.json`
and `extensions/`, claude's `settings.json` hooks and plugins.

**`--isolated-state` takes every agent off its host state** (see
[Isolated state and run archives](sandbox-features.md#isolated-state-and-run-archives---isolated-state-harness_sandbox_run_archive-opt-in)):
the paths in the table's "config mounted" column become empty per-run
directories filled only from a seed you prepare, and nothing is written back.
Whether an agent then works depends on what the seed gives it. Measured:
opencode with a local model, and claude with `--inject-auth` and no seed (see
the design's §5). codex, agy, kiro and pi are not measured from an empty
start.

**opencode needs four mounts, and each is load-bearing.** It spreads across all
four XDG directories: config + plugins, `auth.json` + `opencode.db`, the
models.dev catalog cache, and `model.json` + `locks/`. Omitting one is not a
degraded mode but a failed run — HOME is the host path and podman creates mount
parents root-owned, so anything opencode tries to `mkdir` under HOME that the
table does not name aborts before the first token (`EACCES: mkdir
'$HOME/.cache'`). Dropping the data dir would be worse than an abort: it
authenticates fine and then makes `run --continue` find no session, i.e. a
resume that silently starts a new conversation. Its config directory is also
code the host runs: a plugin left in `~/.config/opencode/plugins/` runs under
the next host `opencode`. `--isolated-state` (above) replaces all four with
empty per-run directories.

**Which agent runs is decided by the BIN, not by a flag.** Each preset points
at that agent's `<agent>-in-podman.sh` symlink, all of which are the same
script; it reads `basename $0`. That is not decoration: the runner builds a
FRESH interactive launch as bin + args with no argv template at all
(`runner/agent_command.go` `buildInteractiveArgs` returns the extra args
unchanged when `resumeConversation` is false), so a selector carried in the
oneshot/resume templates is simply absent on that path. It was, and
`session new --agent sandbox-bash` opened Claude Code while the task row still
read `agent=sandbox-bash`. `--sandbox-agent NAME` still works as a manual
override for direct invocation.

**Addressing the default profile.** The FIRST name in `--agents` becomes the
runner's unnamed default profile, addressed by its bin basename rather than by
the preset name: `--agent claude-in-podman.sh`, not `--agent sandbox-claude`.
`harness-cli session new` without `--agent` lists the exact flag for each
profile when more than one is configured, so this is discoverable, but it is
worth knowing before you type the name you expected to work. Putting another
agent first (`runner.sh refresh-agents --as TAG --agents …`, no restart)
changes both what an open without `--agent` starts and these names: the former
default is then addressed by its preset name. What recorded the bin name keeps
it until it is edited: deciding such an issue is refused `profile_unavailable`,
and such a schedule still fires, into a task that waits `lacks_agent` until its
queue timeout.

**What each agent actually writes, measured through a real runner slot:**

- **bash**, **claude**, **opencode** and **pi** write into the task worktree,
  owned by the host user (`user:user`) — this is what `--userns=keep-id`
  buys, verified end to end. pi measured 2026-10-17 the same way as opencode
  below, with no prompt to answer. opencode measured 2026-08-19: asked for a file in the cwd, it wrote one
  containing `node` and the worktree path, and the host saw it as `user:user`.
  It needs `--auto` (its own auto-approve-permissions flag) to act without a
  prompt in one-shot mode; the `sandbox-opencode` preset passes it.
- **kiro** measured 2026-12-02 as a one-shot under the default
  `--firewall-proxy`: it read `note.txt` and wrote `done.txt` in the worktree,
  exited 0, and the host saw `done.txt` owned by the host user. It needs
  `--trust-all-tools`: without it `--no-interactive` denies every tool call.
  The `sandbox-kiro` preset passes it.
- **codex** previously failed to start tools because the single-file bridge
  omitted `codex-code-mode-host`. Mounting the helpers beside it fixes that. Codex 0.164.0 and its helper both start inside the image in the
  credential-free runtime probe. This is a packaging/startup test, not a claim
  that an authenticated model session has exercised editing. Since 2026-10-17
  the `sandbox-codex` preset passes
  `--dangerously-bypass-approvals-and-sandbox`; the outer container remains the
  confinement boundary.
- **agy** created the file in `~/.gemini/antigravity-cli/scratch/`, NOT in the
  worktree — and since mount auth bind-mounts `~/.gemini` read-write, that write
  landed on the **host's real config directory** and outlived the container.
  Expected given the mount, but worth stating plainly: agy's default file
  destination is inside the credential directory you mounted.

**codex brings its own sandbox, and it cannot start in here.** It runs
bubblewrap, which needs a user namespace, and the container refuses those by
default (see "User namespaces" under the security model). It also needs a
`bwrap` binary: the image ships none, and codex 0.165.0 bundles none either
(measured 2026-10-29: `codex sandbox -- …` panics with `bubblewrap is
unavailable`). The bundled bubblewrap codex used on 2026-08-18 is gone. The
`sandbox-codex` preset turns codex's sandbox off with the flag above, so neither
gap reaches it.

**Each agent's act-without-asking flag is on the PRESET, not the slot.** Every
`sandbox-*` preset carries it as the profile's `agentArgs` (`_SANDBOX_AGENT_ARGS`
in `scripts/agent_presets.py`); no unsandboxed preset carries one. It used to be
the slot's `--agent-args`, which agent-runner applies to the default profile
only, so an extra `sandbox-codex` profile never received its flag. The same
limit still applies to the wrapper controls below: runner `--agent-args
"--firewall"` reaches the default profile only, while a per-task `--agent-arg`
reaches whichever profile the task runs.

claude's is `--permission-mode auto`, not `--dangerously-skip-permissions`
(operator, 2026-12-12). The skip flag wins over `--permission-mode auto` in
either order, so a preset that carried it left a task no way to run in auto
mode; a task that wants bypass adds `--agent-arg
--dangerously-skip-permissions`. Auto mode still declines some actions. Measured
in the container on claude 2.1.345 through a dummy harness: a declined Bash call
shows "Blocked by auto mode", and claude ends its turn without working around
it. After 3 blocks in a row it stops on a permission prompt (`ls`: `waiting
blocked:permission`), where a `--background` run ends `blocked_timeout` and a
detached session waits for a human. A model without auto mode (Haiku 4.5 and
older) starts in `default` with no warning, so every tool call prompts.

pi's is `--approve`, and it answers a different question: pi asks nothing per
tool call, but asks whether to trust the project folder, and the
`.agents/skills` the runner injects into every worktree is behind that gate.
Without it an interactive task opened on pi's "Trust project folder?" dialog,
and `--print`, which cannot show the dialog, skips the skills silently unless
`~/.pi/agent/trust.json` already trusts the path. Answering the dialog writes
the worktree's path into that file, on the host, once per task.

kiro's is `--trust-all-tools` (above). `--trust-workspace` and `--v3` are not
sandbox flags: every kiro template carries them, the unsandboxed preset's too.
Neither is the way kiro's interactive first prompt arrives: the runner types it
into the terminal instead of passing it in argv, because kiro's TUI drops
`chat [INPUT]`.


## harness-agent: the loop on the host

`harness-agent` is this repository's own agent, for work that reads text an
attacker may have written. The model loop, the provider's key and the session
record are on the runner's host; every command and every file access runs in the
container, which has no network. Only the loop talks to the provider
(OpenRouter's Chat Completions), and it composes the request from fixed fields.
Linux only. Design: `docs/superpowers/specs/2026-12-24-host-side-agent-loop-design.md`.

Setup, on the runner's host as the runner's user:

```sh
make build            # bin/harness-agent
mkdir -p ~/.config/harness
echo '{"model": "<vendor>/<model>"}' > ~/.config/harness/harness-agent.json
( umask 077; cat > ~/.config/harness/harness-agent-key )   # paste the key, Enter, Ctrl-D
scripts/runner.sh up --as <tag> --agents harness-agent …   # or in a list; `all` includes it
harness-cli session new -d --stream --agent harness-agent --repo <repo> --prompt '…'
```

The config and the key are read at each session's start: write or change them
while the runner runs, no restart. Without them a session ends at once, saying
what to write.

As a slot's default profile it is addressed by its bin,
`--agent harness-agent-in-podman.sh` ("Addressing the default profile" above).

| config field | default | |
|---|---|---|
| `model` | required | a `:online` suffix and `@preset` are refused: both turn on tools at the provider |
| `base_url` | `https://openrouter.ai/api/v1` | https, or http to this machine itself ("A model on the same machine" below) |
| `key_file` | `harness-agent-key` beside the config | the key on one line; refused when others can read it |
| `max_tokens` | 16384 | one answer |
| `max_calls_per_turn` | 200 | model calls |
| `max_session_cost_usd` | 5 | from the cost the provider reports |
| `max_session_tokens` | 5000000; none for a model on the same machine | counts the calls with no reported cost |

A misspelt field is an error. Reaching a limit ends the turn, naming it.

**A model on the same machine.** The loop, not the container, calls the model, so
a server on the runner's own loopback works with the sandbox still at
`--no-network`:

```json
{"model": "<the server's model name>", "base_url": "http://127.0.0.1:8090/v1"}
```

The server must speak OpenAI's streaming `/chat/completions` with tool calls. The
key file is still needed: the server's key, or any word for one that asks for
none. Plain http is refused to any other address, where the key and the
conversation would cross the network in clear.

- **Event-stream sessions only.** A terminal or `--oneshot` open is refused
  (`stream_only`).
- **Tools:** `shell`, `read`, `write`, `edit` in the container, and `agent_send`,
  which the loop runs on the host. Board messages are put into the conversation
  by the loop, so the board works with no network; `--agent-arg
  --omit-harness-cli` takes all of it away.
- **Network:** `--no-network` unless the task names another mode
  (`--agent-arg --allow-domain=…`, `--firewall-proxy`, …); see
  [the security model](sandbox-security.md). `harness-cli` in the container
  reaches the server only in a mode that opens it: `--agent-arg --harness-only`
  opens that and nothing else. Dependencies come from `--toolchain`.
- **Resume:** the TUI's `r`, the WebUI's 会話を継いで再開, or `session new --resume
  <id> --resume-conversation --stream -d` goes on with the task's newest
  conversation on that host, also after the loop was killed. The sandbox is a new one, the ceilings above count what was spent before
  (a call cut off by a kill is not in that count), and
  the skills and instruction files stay as first read. Leave `--stream` out and
  the open is refused as a terminal.
- **Not there yet:** compaction (a full context ends the turn, and a resume does
  not help), `--runtime=firecracker`.
- **Records:** `<state>/harness/harness-agent/<task id>-<time>-<pid>.jsonl` holds
  the whole conversation, mode 0600, and is what a resume and `transcript ls` /
  `get` / `time` / `usage` read. Nothing deletes them. A record from before
  2026-12-24 does not say which tokens came from the provider's cache: its input
  counts them all.
- **In the account:** turn the default plugins off. Each request switches web
  search and context compression off, but an account set to prevent overrides
  wins over that.
- **What the provider is shown** is whatever the model reads: the repository's
  git directory is mounted whole, a credential in `.git/config` included.

## Regression and upstream release checks

`make scripts-test` runs the offline preset, wrapper-mount, launcher-PATH, and
release-source regressions. Both `make test` and the ordinary CI test job run
this target. These tests use temporary fixtures and make no network requests or
model calls; they do not require podman or installed agents.

To inspect the official current release metadata for all agents:

```sh
python3 scripts/sandbox/check_agent_releases.py --agent all
```

To download exact release candidates and test startup through the production
wrapper and sandbox image:

```sh
scripts/sandbox/build.sh
make sandbox-upstream
# One agent only:
python3 scripts/sandbox/check_agent_releases.py --agent codex --smoke
# Check the installed local Codex bundle instead of downloading one:
python3 scripts/sandbox/check_codex_release.py --smoke
```

The upstream sources are OpenAI's Codex GitHub Releases, Anthropic's official
npm packages, Antigravity's official updater manifest (the endpoint used by
`https://antigravity.google/cli/install.sh`), OpenCode's GitHub Releases, and
`@earendil-works/pi-coding-agent` on npm. Bash is supplied by the image and has
no separate agent-release query. Linux x86_64 and aarch64 are supported.

Downloads are checksum-verified and extracted into temporary directories; the
installed host agents are not updated. Pi's declared production dependencies
are prepared there using npm with lifecycle scripts disabled. Probes use an
empty, disposable HOME, `--omit-harness-cli`, and `--network=none`, then run the
image launcher with `--version`; Codex additionally runs its code-mode helper
with `--help`. Host credentials and conversation directories are not mounted.
This catches missing binaries, changed package layouts, incompatible runtime
dependencies, and startup failures. It does not test login, inference, or the
semantics of model-driven tool calls.

For codex the probe also runs `codex_storage_probe.py` inside the container:
the storage behaviour `--history-window` depends on, checked with synthetic
rollouts in both on-disk formats against a disposable `CODEX_HOME`. A fresh
state DB must list and resume them, filtered by cwd. It must pick up a rollout
added after startup. A hardlinked rollout must keep its inode. Compression and
the paginated migration must still be off by default. A failure fails the
probe. Nothing runs these on a schedule, so **after updating codex on a host,
run `python3 scripts/sandbox/check_codex_release.py --smoke`** before relying
on codex's history window.

JSON reports distinguish `runtime_tested: false` (metadata only) from an actual
successful startup probe. An unavailable registry or an unrecognized package
is an error, not a compatibility success, and one agent's failure does not hide
the remaining agents' results. New unrecognized companion artifacts require
updating the adapter; the Codex bin-directory mount already carries new sibling
executables automatically.

The **Sandbox upstream compatibility** GitHub Actions workflow runs these
checks on sandbox-related pull requests/main pushes and can be dispatched
manually with one agent or all agents. It builds the image from this checkout.
It is separate from offline regressions so external release availability does
not affect ordinary local unit tests. No periodic schedule or host auto-update
is configured.
