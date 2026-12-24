---
description: Spawn an agent-runner slot via scripts/runner.sh up (auto-resolves server-cid from env). `persist` keyword routes via runner-autostart.py register for boot/login persistence.
argument-hint: "<tag> [persist] [roots=PATH,PATH | roots-file=PATH] [no-worktree] [agent-bin=PATH] [max-tasks=N] [hostname=LABEL] [runner-key-file=PATH] [agent-args=\"...\"] [agent-oneshot-argv=\"...\"] [agent-resume-oneshot-argv=\"...\"] [agent-interactive-argv=\"...\"] [agent-resume-interactive-argv=\"...\"] [agent-interactive-prompt=argv|typed] [agent-stream-adapter=PATH] [agent-transcript-store=NAME] [transcript-helper=PATH] [server-cid=CID]"
allowed-tools: Bash
---

Spawn an agent-runner background slot using `scripts/runner.sh up --as $1 [...]`.
This is the canonical wrapper — do not hand-roll `nohup setsid bin/agent-runner ...`. The shell script is a thin shim over `scripts/runner.py` (which delegates to `scripts/daemon.py`); together they handle slot identity, detach, `bin/.run/<slot>.{pid,log}` state, pid-reuse safety, and shutdown escalation.

Arguments: $ARGUMENTS

## Procedure

1. **Resolve tag** from `$1`.
   - If empty, ask the user for a short distinct tag (e.g. `pdf2md`, `lint`, `bash`). Show existing slots from `ls $HARNESS_REPO_PATH/bin/.run/*.pid 2>/dev/null` so the user picks a non-colliding name.
   - Slot becomes `agent-runner-<tag>`; passed to `--as <tag>`.

2. **Resolve server-cid**:
   - If `server-cid=<cid>` is present in $ARGUMENTS, use it verbatim.
   - Else: read `$HARNESS_SERVER_CID` and rewrite the trailing `-<digits>` to `-*` so the runner reconnects across server restarts. Example: `ws:192.0.2.234:8549-12982` → `ws:192.0.2.234:8549-*`.
   - If env unset AND no flag given, abort with a clear error.
   - **A comma-separated list is a valid value** and is forwarded verbatim (see Notes). Rewrite the `-<digits>` suffix of every entry, not just the first.

3. **Shell-sandbox presets** — when the tag matches one of the well-known shell names and the user didn't supply `roots=` or `no-worktree`, fill in defaults. Any user-supplied flag overrides the matching default. The presets are OS-specific in intent — invoke them from a runner / host where the named shell actually exists; mismatched invocations will fail at spawn time.

   | tag          | default flags                                                                                                              | target |
   |--------------|----------------------------------------------------------------------------------------------------------------------------|--------|
   | `bash`       | `--agents bash --no-worktree --roots $HOME/workspace` (bin+argv from `scripts/agent_presets.py`) | POSIX shell runner — Linux / macOS, and Windows via Git Bash (see below) |
   | `cmd`        | `--no-worktree --agent-bin C:\Windows\System32\cmd.exe --roots C:/workspace`                                              | Windows command prompt |
   | `powershell` | `--no-worktree --agent-bin C:/Windows/System32/WindowsPowerShell/v1.0/powershell.exe --roots C:/workspace`                | Windows PowerShell 5.1 (built-in) |
   | `sandbox`    | `--agents sandbox` (bin+argv+agentArgs from `scripts/agent_presets.py`; add `--hostname $HARNESS_HOSTNAME-sandbox`, see below) | Linux rootless-podman confinement, claude (see below) |
   | `sandbox-codex` / `sandbox-agy` / `sandbox-opencode` / `sandbox-pi` / `sandbox-kiro` / `sandbox-bash` | `--agents sandbox-<name>` (bin+argv from `scripts/agent_presets.py`; same `--hostname` advice) | The same container for the other agents (see below) |
   | `harness-agent` | `--agents harness-agent` (same `--hostname` advice) | Our own model loop on the host, its tools in the sandbox container with no network. Event-stream sessions only; needs the image, `make build` and `~/.config/harness/harness-agent.json` + `harness-agent-key` (`docs/sandbox-agents.md`) |
   | `codex`      | `--agents codex` (bin+argv from `scripts/agent_presets.py`; add `--hostname $HARNESS_HOSTNAME-codex` when roots overlap a Claude slot) | Codex CLI runner |
   | `agy`        | `--agents agy` (bin+argv from `scripts/agent_presets.py`; add `--hostname $HARNESS_HOSTNAME-agy` when roots overlap a Claude slot) | Antigravity CLI runner (gemini-cli's successor) |
   | `opencode`   | `--agents opencode` (bin+argv from `scripts/agent_presets.py`; add `--hostname $HARNESS_HOSTNAME-opencode` when roots overlap a Claude slot) | OpenCode CLI runner (**2.x only**, see below) |
   | `pi`         | `--agents pi` (bin+argv from `scripts/agent_presets.py`; add `--hostname $HARNESS_HOSTNAME-pi` when roots overlap a Claude slot) | Pi coding agent runner (needs Node ≥ 22.19.0 **and a provider login**, see below) |
   | `kiro`       | `--agents kiro` (bin+argv from `scripts/agent_presets.py`; add `--hostname $HARNESS_HOSTNAME-kiro` when roots overlap a Claude slot) | Kiro CLI runner (`kiro-cli`, needs a `kiro-cli login`, see below) |

   **The `sandbox*` presets are NOT shell presets.** They run the *full* agent
   inside a rootless-podman container (`scripts/sandbox/`), confining its
   command execution while keeping worktree-based isolation — so it does **not**
   set `--no-worktree`, and the user must still supply `roots=` (no sensible
   default). Prerequisites before spawning: `podman` installed and the image
   built once via `scripts/sandbox/build.sh`. One-shot was verified on the
   retired oneshot path; `session new --oneshot` now runs in the PTY like an
   interactive session, and both are bridged via a conditional `podman -t`
   (worth confirming on real use; see `scripts/sandbox/README.md`). Each `sandbox-*` preset carries its agent's own
   act-without-asking flag as the profile's `agentArgs` (`_SANDBOX_AGENT_ARGS`
   in `scripts/agent_presets.py`) — safe here because the container is the
   boundary. claude's is `--permission-mode auto`, which still declines some
   actions; a task that wants bypass adds `--agent-arg
   --dangerously-skip-permissions`, which claude accepts because keep-id runs it
   non-root (`docs/sandbox-agents.md` has what auto mode does when it declines). It
   is on the PROFILE, not on runner `--agent-args`, because agent-runner applies
   `--agent-args` to the default profile only: an extra `sandbox-codex` never saw
   it, and a slot whose default is the host claude would have handed the flag to
   the unsandboxed agent. A slot's own `--agent-args` is still accepted and is
   appended to the default preset's (the preset's own flags, repeated there, are
   not doubled). The
   wrapper itself stays a pure pass-through. Because it IS a
   pass-through, each preset carries its BASE agent's argv templates and
   event-stream adapter (the adapter path stays the HOST one, since the adapter
   runs outside the container and execs the wrapper as its agent), so it
   launches its agent exactly like the corresponding host slot — spawn it with
   bare `--agent-bin` instead and you silently get the runner's raw defaults.
   `sandbox` remains an alias of `sandbox-claude`.
   One wrapper serves all seven: which agent runs is `--sandbox-agent <name>`,
   which the preset supplies. codex, agy, opencode and kiro are **mount-auth only**
   (their provider credentials go into the container; no revocable-token mode
   exists for them) — see `scripts/sandbox/README.md`. pi and claude instead
   inject by default: the container gets a placeholder, and the real credential
   is added per request by the proxy (pi) or by a relay on the host (claude —
   `bin/sandbox-connect-proxy relay`, so the checkout the wrapper runs from must
   have had `make build`) (`--inject-auth`; `--mount-auth` mounts the config dir
   whole again). With no wrapper
   flags a task runs behind the `--firewall-proxy` egress mode (in-container
   allowlisting CONNECT proxy, no raw agent egress, WebFetch works), with the
   proxy's DENY/ALLOW lines in a host file
   (`${TMPDIR:-/tmp}/sandbox-proxy-<task-id>.log`) rather than on the session's
   terminal, in mount auth (host agent config mounted, resume/`--continue`
   works; pi and claude: injection, resume works too), and with user namespaces refused (a
   seccomp profile derived from podman's), and without the shared GitHub/npm/
   PyPI hosts on the allowlist (off by default since 2026-11-29). Wrapper controls that change this, passed per task with
   `--agent-arg` (any profile) or per slot with runner `--agent-args` (the
   DEFAULT profile only): `--firewall` (default-deny IP allowlist instead of
   the proxy), `--no-firewall` (open network), `--no-network` (none at all;
   exits 2 with any flag that opens something), `--harness-only` (the harness
   server's port and nothing else; the same conflicts), `--proxy-log=PATH` (another log
   file), `--no-proxy-log` (lines on the terminal; an interactive agy TUI
   becomes unusable under them), `--token-auth` (claude only: revocable
   setup-token, no `~/.claude` mount, no resume), `--no-web-search` (claude and pi
   under injection: also refuse the provider's web search; exits 2 without
   injection), `--allow-userns` (podman's
   default seccomp profile, for a task that runs bubblewrap, rootless podman
   or `unshare`), `--allow-domain=D[,D…]` (let the task reach more hosts, in
   either firewall mode), `--allow-net=CIDR[,…]` (let those hosts resolve to
   non-public addresses in these networks; refused otherwise), `--default-domains` (put the shared GitHub/npm/PyPI
   hosts back on the allowlist; `--no-default-domains` states the default),
   `--nonessential-traffic` (claude only: leave out the
   `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` a firewall mode sets; Remote
   Control needs it, together with `--mount-auth`),
   `--runtime=gvisor` (gVisor's sentry serves the agent's syscalls instead of
   the host kernel; memory is bounded by a systemd user scope), `--toolchain=NAME[,NAME…]`
   (mount a named host toolchain from `scripts/sandbox/toolchains.json` so the
   container can build and test), `--memory-seed=DIR` (expose a memory directory
   read-only at `/run/harness-memory`), and `--omit-harness-cli` (drop the control-plane
   bridge for full isolation; without it a wrapper that finds no `harness-cli`
   on PATH exits 2). A contradictory pair
   (`--no-firewall` with either firewall flag, `--no-proxy-log` with
   `--proxy-log`, `--default-domains` with `--no-default-domains`, any two of `--token-auth` / `--mount-auth` / `--inject-auth`,
   two different `--runtime` values)
   exits 2, and so do pi and claude under `--firewall` or `--no-firewall`
   without `--mount-auth`, since only the proxy can inject, and `--runtime=gvisor`
   with `--firewall` (gVisor has no ipset) — see
   `scripts/sandbox/README.md`.
   Because the roots
   usually overlap a broad existing slot (e.g. the `bash` runner serving
   `$HOME/workspace`), inject `--hostname $HARNESS_HOSTNAME-sandbox` so the slot
   is unambiguously pinnable via `--host`.

   **Codex preset details.** The exact bin + argv templates for `codex` (and
   `claude` / `bash`) — including the structured-output flags each one
   requests — live in ONE place: `scripts/agent_presets.py`
   (`KNOWN_AGENT_PRESETS`). This doc does not restate the literal flag
   strings so the two cannot drift; read that table for the exact argv
   order. Prefer `runner.sh up --agents codex`. Why codex's one-shot argv
   differs in *subcommand shape* from claude's:

   - one-shot (`session new --oneshot`) invokes the `exec` subcommand.
   - `resume_conversation` one-shot invokes `exec resume --last` — the
     non-interactive subcommand shape matters: top-level `codex resume` is
     interactive-only.
   - `resume_conversation` interactive invokes `resume --last` (codex does
     not take `--continue`).
   - both PTY opens (fresh and resumed) pass `--no-daemon`, and the one-shots
     do not. Without it, codex 0.157+ runs every interactive session's tools
     in one shared per-user daemon that kept the environment of the codex that
     started it, so each codex task acts with THAT task's `HARNESS_*`
     identity. `codex exec` never uses the daemon and rejects the flag.
   - `{args}` = the profile's baseline (runner `--agent-args` for the default
     profile, the preset's `agentArgs` for an extra one) + per-task `--agent-arg`;
     `{prompt}` = the task's `--prompt` as a single argv element. Templates are
     shlex-split and executed via argv, not a shell.

   **Pairing is enforced at startup**: customizing `--agent-oneshot-argv`
   without also supplying `--agent-resume-oneshot-argv` fails agent-runner
   startup validation (the Claude-shaped resume default would silently
   misfire on a non-Claude CLI). Every preset above therefore carries both.

   **Multi-profile shortcut**: `scripts/runner.py up --agents claude,codex`
   writes the presets, expanded, to `~/.config/harness/agents/<slot>.json` (the
   first is the default profile) and starts the runner with `--agents-file`.
   The per-agent bin+argv shapes are defined once in `scripts/agent_presets.py`
   (`KNOWN_AGENT_PRESETS`) — the single source of truth this doc references.
   The runner rereads the file, so on a slot that is up, do not restart it to
   change its agents: `scripts/runner.sh refresh-agents --as <tag> --agents
   claude,codex,pi`, or `refresh-agents` alone after the preset table changed
   (`docs/operations.md`, "Runner agents").

   **`--agents all`** is the default for an agent slot: every preset this host
   can launch, in table order, so the default profile is claude wherever it is
   installed. "Can launch" is judged against the PATH `runner.py` runs with,
   which is the PATH the runner inherits — for a registered slot, the unit's
   frozen `Environment=PATH=…`. A preset is left out when its binary is not on
   that PATH, and a `sandbox-*` one also when `podman` is not (whether the image
   is built is not checked). `harness-agent` is included when `podman` and
   `bin/harness-agent` are there; its config may be written later, with no
   restart. The legacy `sandbox` alias is never included.
   On Windows that includes **both shells**: `bash` (Git for Windows' bash,
   never the WSL launcher — see the bash details below) and `cmd` (the same
   bin + argv as the `cmd` tag row above, as a preset; its bin path resolves on
   no other OS, so `all` leaves it out there). The dedicated `cmd` slot with
   `--no-worktree --roots C:/workspace` is still its own slot: in an `all`
   slot a `cmd` task runs in that slot's roots and worktree like any agent.
   `--dry-run` shows what it expanded to. Every runner then offers several
   agents, so a spawn without `--agent` answers `ambiguous_runner` with the
   choices instead of picking one. An `all` slot **refuses** `--agent-args`:
   they would reach only the default profile, the
   unsandboxed claude, so a skip-the-prompt flag meant for the sandbox would
   run the host agent without prompts. Use per-task `--agent-arg`; the
   sandbox-* presets carry their own flags.

   **`--agents all-sandbox`** is the `sandbox-*` part of that same list, for a
   slot where no agent runs on the host (so not `harness-agent`, whose loop does): the default profile is
   `sandbox-claude` where it is launchable, the legacy `sandbox` alias is never
   included, and without `podman` it is an error rather than an empty or
   unsandboxed slot. It is a `sandbox*` slot in every other respect (`roots=`,
   the image, `--hostname`; see the sandbox paragraph above), and it refuses
   `--agent-args` for `all`'s reason — they would reach `sandbox-claude` alone,
   not the other six.

   **Event-stream tasks** (`session new --stream`, TaskKind `stream`) need the
   profile to name an adapter, and the presets supply it: `--agents` writes
   `streamAdapter` pointing at `bin/harness-stream-adapter` beside the
   `agent-runner` it just launched, for `claude` / `sandbox-claude` / `sandbox`
   and at `bin/harness-agent`, an adapter that is the agent itself, for
   `harness-agent` (with `streamOnly`, so a terminal open on it is
   refused). The other agents get none, which makes the
   profile REFUSE an event-stream task rather than serve it a PTY — the adapter
   speaks claude's protocol specifically, so it is not a gap to fill by pointing
   the flag at codex. Two consequences worth knowing before spawning:
   `bin/harness-stream-adapter` is a build artifact, so a checkout that has not
   run `make build` starts fine and fails every stream task (the runner says so
   on startup and again per task); and because `--agents` now sets this flag,
   passing `--agent-stream-adapter` explicitly alongside `--agents` is refused
   as a conflict, like every other flag the preset owns.

   A Codex slot usually needs explicit `--hostname $HARNESS_HOSTNAME-codex`
   when its roots overlap an existing Claude slot, for the same dispatch
   ambiguity reason as the sandbox slot.

   **OpenCode preset details.** Same source of truth as above — the literal
   argv lives only in `scripts/agent_presets.py`. Its shape is codex's, not
   claude's: one-shot invokes the `run` subcommand and the prompt is `run`'s
   positional `message`, so `{prompt}` carries no flag. `resume_conversation`
   one-shot is `run --continue`; interactive resume is bare `opencode
   --continue` (opencode accepts `--continue` on both). No structured output is
   requested, so a `--oneshot` session shows plain text — the same call agy's
   preset makes. The original reason (`runner/agentlog` had no decoder for
   `run --format json`'s event schema, so the task log could not render it)
   went with the task log in A3: nothing converts a one-shot's output now, and
   claude's and codex's presets keep their JSON, shown as emitted.

   Two things to check before spawning a slot:

   - **Version.** This preset is valid for **2.x only** (verified on 2.4.2).
     Every template passes `--standalone`, which 1.x refuses (exit 1), and the
     transcript store calls `session export`, which 1.x does not have. Without
     `--standalone`, the 2.x TUI starts a per-user background service and
     `run` joins one already running; the agent's tools then run under that
     service, outside the task's process tree, and it outlives the task
     (`docs/superpowers/specs/2026-11-28-opencode-2x-design.md`). Resume scope
     was the earlier gate: the harness gives each task its own linked git
     worktree, and opencode groups sessions by the git common dir, so every
     task on one repo shares a project. Measured on 1.1.35, `run --continue`
     from worktree B attached to worktree A's session — a resumed task would
     have continued a *sibling task's* conversation. Since 1.18.18 (and still
     on 2.4.2) `--continue` filters by the session's recorded directory; two
     worktrees of one repo, seeded with distinct codewords, each recalled
     their own.
   - **Runner binary.** That directory filter only helps if the agent sees the
     task's directory, and opencode reads `PWD` rather than calling `getcwd()`.
     Setting a child's working directory does not update `PWD`, so a runner
     built before `AgentCwdEnv` (`runner/agentenv.go`) handed every opencode
     task the *runner's* directory — collapsing them into one recorded
     directory and putting the cross-task resume back. A slot must run a
     runner built with that fix; `make build` plus a restart of the slot.
   - **Which binary `opencode` resolves to.** The Arch package installs
     `/usr/bin/opencode`, while the upstream curl/npm installer puts a separate
     copy at `~/.opencode/bin/opencode` and prepends it to `PATH` in `~/.bashrc`.
     With both present the older one wins everywhere. Note a registered slot
     freezes `PATH` into its systemd unit as a literal `Environment=PATH=…` at
     `register` time, so fixing `~/.bashrc` does NOT reach it — neither
     `systemctl --user restart` nor `build_and_restart_all.py` (which replays the
     running argv) will pick up the change. Edit the unit or re-register.

   Also: opencode's auto-approve-permissions flag is `--auto`, the analogue of
   claude's `--dangerously-skip-permissions`. It is part of the
   `sandbox-opencode` preset and of no host preset: on the host it stays the
   caller's choice via `--agent-args`.

   **Pi preset details.** Same source of truth as above — the literal argv
   lives only in `scripts/agent_presets.py`. Its shape is agy's: `--print` is a
   boolean and the prompt is a positional `messages..`, so `{prompt}` carries no
   flag. It is the only preset here whose templates put `--` before `{prompt}`;
   pi documents that as "end option parsing", which is what stops a task prompt
   beginning with a dash from being read as a flag. No structured output is
   requested (pi's `--mode json` is its own event schema), the same call agy's
   and opencode's presets make, for the reason given there.

   Unlike opencode, **resume needs no version gate**: pi stores sessions
   "organized by working directory" under `~/.pi/agent/sessions/<escaped-cwd>/`,
   and the harness gives each task its own worktree, so `--continue` cannot
   reach a sibling task's conversation by construction.

   Four things to check before spawning a slot:

   - **A provider login is required, and its absence is quiet.** The slot
     registers and looks healthy with no credential at all — `ResolveBinPaths`
     only LookPaths the bin — and then every task dies with pi's own "No API key
     found for the selected model" at exit 1. Log in with `/login` in an
     interactive pi rather than exporting `ANTHROPIC_API_KEY` and friends:
     `/login` writes `~/.pi/agent/auth.json`, which the runner reaches through
     `HOME`, while an env var has to be present in the slot's *frozen* launch
     environment to be seen at all.
   - **Node ≥ 22.19.0**, which `pi`'s npm package declares in `engines`. The
     preset uses the bare name, resolved through `PATH` at runner startup. A
     slot whose `PATH` froze on an older node needs `pi` on that `PATH` to be a
     wrapper pinning a new enough interpreter — a plain symlink resolves the
     script's `#!/usr/bin/env node` against the stale `PATH` and fails the
     engine check. The registered-slot warning in the OpenCode section applies
     verbatim here: the unit holds a literal `Environment=PATH=…` from
     `register` time, so fixing a shell rc does not reach it.
   - **There is no tool-approval prompt to skip.** pi has no
     `--dangerously-skip-permissions` analogue because it never asks: its docs
     state it ships no built-in sandbox and its tools read, write and run shell
     commands with the permissions of the pi process. Good for unattended
     one-shots, and the reason pi's own security doc tells you to run untrusted
     or unmonitored work in a container.
   - **Project trust is a separate thing from that, and it does prompt.** A repo
     carrying project-local pi resources — `.pi/settings.json`, project
     `.agents/skills`, and this repository has the latter — makes an
     *interactive* launch ask whether to trust the folder, once per canonical
     directory, and a harness worktree is a fresh directory every time.
     Non-interactive modes never prompt: they silently *ignore* those project
     resources unless the run passes `--approve`/`-a` or global settings set
     `defaultProjectTrust: "always"`. Pass `-a` per task (`--agent-arg -a`) if
     a one-shot is meant to load them; an `--agents all` slot refuses it as
     `--agent-args`.

   **`sandbox-pi`** runs the host's pi package in the podman container and
   carries `--approve` as its `agentArgs`: inside the container the trust
   prompt protects nothing, and without it every task would open on that dialog
   or lose the injected skills. How the wrapper finds the package, and what pi
   needs through `--firewall-proxy`, is in `scripts/sandbox/README.md`. Its
   `/login` must be an API key (`auth.json` type `api_key`) for a provider the
   wrapper knows the base URL of — otherwise every task exits 2 naming the
   reason, and `--agent-arg --mount-auth` runs it the old way.

   **Kiro preset details.** Same source of truth as above — the literal argv
   lives only in `scripts/agent_presets.py`, whose `kiro` entry records what
   each flag is for and what was measured (kiro-cli 3.8.0). What differs from
   every other agent here:

   - **Its profile name depends on where it sits.** The runner names a slot's
     default profile after its bin, so a `--agents kiro` slot advertises
     `kiro-cli` (`session new --agent kiro-cli`), while under `--agents all`
     it is an extra profile named `kiro`.
   - **The initial prompt is typed, not passed.** kiro's TUI drops the
     `chat [INPUT]` it documents, so the preset sets `interactivePrompt` to
     `typed` (`--agent-interactive-prompt typed` for a default profile): the
     runner types the prompt into the terminal once kiro turns bracketed paste
     on. A `--no-pty` interactive open with a prompt, or a prompt containing
     `ESC[201~`, is refused `prompt_unsupported`. One-shots pass it in argv.
   - **Every template trusts the worktree** (`--trust-workspace`, host
     included). Without it kiro asks once per folder, and every task is a new
     folder, and it loads none of the worktree's hooks until answered — the
     runner's `.kiro/hooks/harness.json` included, which is what delivers the
     inbox and reports lifecycle. The cost: a repo that commits its own
     `.kiro/` hooks or MCP servers gets them run without the question.
   - **`harness-cli` runs without a prompt; nothing else does.** Every
     template selects `--agent harness`, a custom agent the runner writes to
     `.kiro/agents/harness.json` in each worktree: kiro_default plus one
     allow rule for `harness-cli *` (kiro reads allow rules from no other
     worktree file). It lists the skill directories itself, since a custom
     agent does not inherit skills; AGENTS.md and steering it does inherit.
   - **A host one-shot gets no other tools.** `--no-interactive` cannot ask for
     approval and denies every tool not pre-trusted; the host preset trusts
     none but `harness-cli`. Pass `--agent-arg --trust-tools=<ids>` (or `--trust-all-tools`) per
     task when a host one-shot needs them. `sandbox-kiro` carries
     `--trust-all-tools`, mounts `~/.kiro` and `~/.local/share/kiro-cli`
     (the login is in the container), and needs kiro's hosts for the login's
     region on the allowlist (measured for `us-east-1`; another region is
     refused by name — `--agent-arg --allow-domain=…` until the wrapper lists
     it).
   - **Login.** `kiro-cli login` (GitHub, Google or Builder ID, free tier
     included) stores the session under `~/.local/share/kiro-cli/`, which the
     runner reaches through `HOME`. `KIRO_API_KEY` works too but needs a paid
     plan, and a stored login takes precedence over it.

   **Bash preset details.** The bash slot is a shell runner, not an agent with
   conversation state. Its argv (defined in `scripts/agent_presets.py`) runs
   a `session new --oneshot` prompt as a shell command (`bash -c <prompt>`); a "resumed"
   one-shot just runs the prompt again (bash has nothing to continue), and
   `resume_conversation` interactive is a plain re-open (no `--continue`).
   `--agents bash` emits only that bin+argv; a real bash slot still needs
   `--no-worktree` and `--roots` (see the table row).

   On Windows the preset's bin is **not** the bare name: `bash` on PATH there is
   `C:/Windows/System32/bash.exe`, the WSL launcher, and every task dispatched
   through it dies with `execvpe(/bin/bash) failed` inside a Linux namespace
   that has never seen the checkout. `agent_presets.bash_bin()` resolves Git for
   Windows' own bash instead, derived from wherever `git` itself lives, and
   falls back to the bare name only on a machine with no Git for Windows at all.
   This is the absolute-path rule below, applied to the one preset that was
   still ignoring it.

   **Windows: always specify `--agent-bin` as an absolute path.** Task Scheduler / autostart sessions don't inherit the same PATH as an interactive shell, so a bare `cmd.exe` or `powershell.exe` can fail to resolve at spawn time. The presets bake the standard System32 paths in; if the user overrides `agent-bin=...` on Windows, the override should also be an absolute path. PowerShell 7+ (`pwsh.exe`) is a common override — its location varies by install method (typically `C:/Program Files/PowerShell/7/pwsh.exe`), so look it up before passing.

   **Use forward slashes (`/`) in Windows paths**, not backslashes. The agent (claude) sometimes executes shell commands via git-bash on Windows, where backslashes in path literals get interpreted as escape sequences and produce subtly broken commands. Forward slashes are accepted by every Windows shell (cmd, powershell, git-bash) and every Windows API that takes a path string, so they are the safe portable form. Do not "normalize" the slashes back to `\` when writing into this file or into command lines.

   The Windows roots default `C:/workspace` matches the user's observed convention; override with `roots=` if the actual workspace is elsewhere.

4. **Pre-flight: detect dispatch-ambiguity collision**. Before spawning, run `harness-cli ls` and scan the RUNNERS section. The server picks a runner whose `AllowedRoots` contains an entry equal to the repo, plus the selector; when two runners on the *same reported hostname* serve the *same exact roots string*, dispatch (`session new`) with the default `Any` selector returns `AmbiguousRunner`, and a `--host <name>` pin cannot disambiguate them either.

   - Compute `intended_roots_csv` (the resolved `--roots` value, the `path`s of a `roots-file=` in order, or `.` if omitted).
   - Compare against each existing row's `host=<H>` and `roots=<csv>` (exact string match on both, after dropping the ` [skills]` / ` [no-worktree]` / ` [no-worktree+skills]` marks `ls` appends to a root).
   - **If a collision exists with `host == $HARNESS_HOSTNAME` AND `roots == intended_roots_csv`**, stop and present the situation to the user. Offer three paths:
     1. **Abort** — do nothing (often the right call: fold the new workload into the existing slot's `--max-tasks` capacity).
     2. **Differentiate via `--hostname`** — append `--hostname $HARNESS_HOSTNAME-<tag>` so this slot is independently pinnable via `--host $HARNESS_HOSTNAME-<tag>` from CLI / WebUI. The default `Any` selector remains ambiguous; users must pin from now on.
     3. **Change `roots`** — if the user actually meant a narrower / different repo set.
   - Proceed only after the user picks (2) or (3). Never silently override `--hostname` without confirmation.

4b. **Enroll this host's runner key** (once per machine and user; every slot that reads the same key file shares it).
   - `"$HARNESS_REPO_PATH/bin/agent-runner" --print-pubkey [--runner-key-file <path>]` prints the 64-hex public key on stdout (creating the key at `<home>/.config/harness/runner-key` if absent) and the file it read on stderr. Pass the same `--runner-key-file` the slot will get, and run it as the user the slot runs as, on the host itself — from a sandboxed shell `<home>` is a different directory and this prints (and creates) a key the slot never reads. The stderr path is the check: it must be the file the slot will read.
   - `harness-cli runner keys` — if a key line starts with the first 16 hex of that key, it is already enrolled; go on to step 5.
   - Otherwise `harness-cli runner enroll <64-hex> --label "$HARNESS_HOSTNAME"`. This needs the `runner_enroll` capability. If it answers `permission denied`, do not work around it: give the user that exact command to run from an operator surface (or to grant you `runner_enroll` with `caps set`), and continue — a runner started before its key is enrolled retries and connects once it is.

5. **Choose path: ephemeral vs persistent**.

   - **Default (ephemeral)** — runner survives only this login. Build:

     ```
     cd "$HARNESS_REPO_PATH" && scripts/runner.sh up --as <tag> \
         --server-cid <resolved-cid> \
         [--roots <csv> | --roots-file <path>] \
         --max-tasks <N> \
         [--hostname <label>] \
         [--no-worktree] \
         [--agent-bin <path>] \
         [--runner-key-file <path>] \
         [--agent-args "<...>"] \
         [--agent-oneshot-argv "<...>"] \
         [--agent-resume-oneshot-argv "<...>"] \
         [--agent-interactive-argv "<...>"] \
         [--agent-resume-interactive-argv "<...>"] \
         [--agent-interactive-prompt <argv|typed>] \
         [--agent-stream-adapter <path to bin/harness-stream-adapter>] \
         [--agent-transcript-store "<claude|codex|pi|agy|opencode|kiro>"] \
         [--transcript-helper <path to bin/harness-transcript>]
     ```

   - **`persist` in `$ARGUMENTS`** — runner is also registered with the OS login-autostart (Linux systemd user unit / Windows Task Scheduler) so it comes back after reboot / sign-out. Build instead:

     ```
     cd "$HARNESS_REPO_PATH" && scripts/runner-autostart.py register --tag <tag> \
         --server-cid <resolved-cid> \
         [--roots <csv> | --roots-file <path>] \
         --max-tasks <N> \
         [--hostname <label>] \
         [--no-worktree] \
         [--agent-bin <path>] \
         [--runner-key-file <path>] \
         [--agent-args "<...>"] \
         [--agent-oneshot-argv "<...>"] \
         [--agent-resume-oneshot-argv "<...>"] \
         [--agent-interactive-argv "<...>"] \
         [--agent-resume-interactive-argv "<...>"] \
         [--agent-interactive-prompt <argv|typed>] \
         [--agent-stream-adapter <path to bin/harness-stream-adapter>] \
         [--agent-transcript-store "<claude|codex|pi|agy|opencode|kiro>"] \
         [--transcript-helper <path to bin/harness-transcript>]
     ```

     `--agent-interactive-prompt` says how an interactive open hands the
     default profile its initial prompt: `argv` (the default, the templates'
     `{prompt}`) or `typed` (typed into the terminal; the interactive templates
     then must not hold `{prompt}`). `--agents` sets it, so it conflicts too.

     `--agent-transcript-store` names where the default profile's agent keeps
     its transcripts, for `transcript ls/get`; empty (a shell) means none.
     `--agents` sets it from `scripts/agent_presets.py`, so passing it
     explicitly alongside `--agents` is refused as a conflict.

     `--transcript-helper` is the binary that reads those stores, one per
     runner (not per profile); the runner starts it per request. `--agents`
     emits it pointing at `bin/harness-transcript` beside the `agent-runner`
     it launches, and conflicts with an explicit one. Without the flag the runner runs the `harness-transcript`
     beside itself, so a slot replayed from an older argv still reads its
     transcripts once `make build` has written the helper.

     `runner-autostart.py register` writes the autostart entry, then starts the slot immediately by default (same as `--now` semantics), so a single invocation registers + brings it up.

   Defaults applied when not given (apply to both paths):
   - `--max-tasks 8` (observed convention across all live slots)
   - `--roots` omitted ⇒ agent-runner uses `.` (the repo path itself); usually you want to specify
   - `--hostname` only injected when the user picked path (2) in step 4

   Strip the literal `persist` token from `$ARGUMENTS` before forwarding the remaining flags — it is a slash-command keyword, not a runner.py flag.

6. **Verify** after spawn:
   - `harness-cli ls` — confirm a new RUNNERS row with matching roots (and matching `host=` if `--hostname` was set) appears. If not visible immediately, retry once after ~2s.
   - `tail -n 30 "$HARNESS_REPO_PATH/bin/.run/agent-runner-<tag>.log"` — check there are no `FATAL` / `dial tcp` / `connection refused` errors. A `runner key is not enrolled` line means step 4b is still open; the slot keeps retrying and comes up once the key is enrolled.

7. **Report** to the user: slot tag, reported hostname, RunnerID from ls (e.g. `ws:192.0.2.14:NNNNN-NNNNN`), `tasks=0/N`, roots. If `--hostname` was injected, remind the user that this slot now requires `--host <label>` to pin from CLI/WebUI.

## Notes

- Before spawning a *new* slot, consider whether the workload can be folded into an existing slot's `--roots` (comma-separated). One runner per host/config is usually preferable to many narrow slots, unless `--max-tasks` parallelism is the bottleneck.
- `--server-cid` accepts a wildcard suffix (`-*`) so the runner reconnects across server restarts. Locking to a specific instance id is only useful for short-lived debugging.
- **`--server-cid` also accepts a comma-separated ORDERED list** — the runner tries the entries in turn until one answers, and starts from the top again on every reconnect, so a machine that goes back on the LAN returns to the first address by itself. It is for a runner on a host that MOVES (a laptop: a LAN address first, a tailnet one after it), and it matters most with `persist`, because the registered command line freezes whatever `--server-cid` was resolved at `register` time and the slot then comes up at login with nobody watching. Each entry is resolved at dial time, not at startup, so an address that does not resolve on the current network is simply the candidate that fails this attempt. A stray or trailing comma is refused at startup. Nothing else takes a list: `harness-cli` / TUI / WebUI take one address, and the agents a runner spawns are handed the single address the runner actually connected on.

### Per-root settings (`roots-file=`)

`--roots` with `--no-worktree` / `--force-inject-harness-settings` gives every
root one setting. To give each root its own — a worktree repo and a
worktree-less scratch directory in one slot — use a roots file
(`docs/operations.md`, "Runner roots", has the format). Write it from the
flags the slot has now, then edit it:

```
"$HARNESS_REPO_PATH/bin/agent-runner" --roots <csv> [--no-worktree] [--force-inject-harness-settings] \
    --write-roots-file <path>
```

and pass `--roots-file <path>` instead of those three flags (together they are
refused at startup). Use `<path>` = `<home>/.config/harness/roots/<tag>.json`
(beside `runner-key`, on every OS): the registered unit carries the path, so
it must not move.

**Adding or changing a root, or `max_tasks`:** edit the file and save. The
runner rereads it within a few seconds — no restart, no agent stopped. A
removed root takes no new work while its running tasks carry on; a task keeps
the worktree mode it first ran with whatever the file now says. Check
`harness-cli ls`: the runner row shows the new roots, or
`roots_file_error="…"` when the file did not read (the old roots stay in use).

### Corner cases for `persist`

- **Convert a running ephemeral slot to persist**: the pre-flight collision check (step 4) will block `/runner-up <same-tag> persist` because the slot is already running. Use the manual flow instead — run `scripts/runner-autostart.py register --tag <tag> --no-start <same flags>` directly. `--no-start` skips the immediate spawn (slot is already running), but the autostart entry is registered for the next reboot.
- **Stop the daemon but keep the autostart entry**: there is no built-in flag for this. Use the symmetric two-step — `scripts/runner-autostart.py unregister --tag <tag>` (kills daemon + removes entry), then `scripts/runner-autostart.py register --tag <tag> --no-start <same flags>` to re-add the entry without starting.
