# Sandbox: Security Model, Authentication, and Verification

For sandbox setup and overview, see [`scripts/sandbox/README.md`](../scripts/sandbox/README.md).

## Security model (what's confined, what isn't)

- **Confined:** filesystem outside the task worktree and the repo's `.git`, host
  processes, the rest of your home. The agent sees only its own worktree (+
  `~/.claude`).
- **git directories (read-only where host git would execute them):** every git
  directory the container can write is one the host later runs git in — your
  push and `make build` in the main checkout, the runner's git in the worktree.
  git runs what a git directory names (`hooks/`, `core.hooksPath` and
  `core.fsmonitor` in `config`) and follows what it points at (the worktree's
  `.git` file, a gitdir's `commondir`), so a writable one is code execution on
  the host with the host's credentials. Hence the read-only `.git` above; commit,
  stash, rebase, reset and fetch still work (measured 2026-10-16, podman 6.0.1,
  git 2.55.0). **Cost:** deleting a ref fails inside the container
  (`git branch -d`, `git tag -d`) — the files backend takes
  `.git/packed-refs.lock` for every deletion, and a writable `.git` would let
  the container create `.git/commondir` and redirect the main checkout's git.
  Delete branches from the host. `git config` writes fail by design. Under the
  runner's NoWorktree mode the cwd *is* the checkout the host builds, so there
  is no boundary: only `hooks/` and `config` are made read-only there.
  `probe.sh`'s `git_exec_surfaces` line reports each of these.
  **A repository the agent makes inside the worktree** (`git init sub`) is a
  git directory no mount here covers, `--git-readonly` and `--writable`
  included, and the runner's git reads its config: at `git <query> --subrepo`,
  and, once the agent has staged it (it is then a gitlink), from the second
  git that git itself starts in it to see whether it is dirty — at every
  status of the worktree, the one the runner runs when the task ends among
  them. So the runner starts every git with command-line overrides of the
  config keys that name a command, and tells git where the worktree's git
  directory is instead of letting it read the worktree's `.git` file
  (`runner/hostgit`). Measured 2026-12-22 on git 2.47.3 and 2.56.1, each
  running the planted command without the override and not with it:
  `core.fsmonitor`, a hook (`core.hooksPath`, and `hook.<name>.command` on
  2.56.1), `gpg.program` through `log.showSignature`, and
  `remote.<name>.uploadpack` through a lazy fetch. A filter or diff driver is
  named by the repository and has no override; what stops those is the next
  item.
  What stays writable is enough to move any branch of the shared repo:
  `git update-ref refs/heads/<any> HEAD` from inside the container created
  that branch in the host's repo, and a file written into `.git/objects/`
  appeared there (measured 2026-12-05, runc and gVisor).
  **`--agent-arg --git-readonly`** mounts every git directory read-only — the
  common dir with no rw re-mounts under it, and in NoWorktree mode the whole
  `.git` over the writable checkout — so `add`, `commit`, `stash`, `rebase`
  and `update-ref` fail with "Read-only file system", as does writing into
  `.git/objects/`, while `status`, `diff` and `log` work and the worktree
  stays writable (measured 2026-12-05, runc and gVisor). The agent's changes then reach the
  host only as uncommitted files in the worktree, which the diff view shows
  and which the runner keeps when the session ends (a dirty worktree is not
  removed); the host reads them and commits. Ask the agent not to commit, or
  it reports the failure. The log line reads `git=ro`, or `git=none` outside
  a git checkout.
- **The runner's git can start git and nothing else (Linux):** every git the
  runner starts for a query or for the cleanup at task end runs under Landlock
  and a seccomp filter, which its child processes inherit
  (`runner/hostgit/confine_linux.go`). An execve of anything but git is refused
  whatever config key names it: `filter.<driver>.clean`/`.process`,
  `diff.external`, `diff.<driver>.command`/`.textconv`, in the worktree or in
  a repository nested in it. It also writes nothing. Landlock alone was not
  enough: it must let git's ELF interpreter be executed, and `diff.external`
  naming the interpreter then ran a program out of a submodule (measured
  2026-12-24).
  - **Reading:** a git that enters a nested repository (`--subrepo`,
    `--submodule`) opens files only in the task's directory, the repository's
    git directory, the system's program directories and the host's own git
    config. Before, a nested `core.worktree`, a `.git` file or
    `objects/info/alternates` naming a host path put that path's files in the
    answer (measured 2026-12-24): a task holding `file_read` could read any
    file of the runner's user. A nested repository that legitimately lives
    elsewhere (a worktree of a repository outside the task's directory, a
    `clone --shared`) is not readable: `--subrepo` fails, naming the readable
    directories, and `--submodule` reports such a submodule as
    `(commits not present)`. `--submodule` also fails when the task's own
    repository borrows objects (`clone --shared`, `--reference`): the list of
    those places is a file the sandbox can write, so it is not trusted.
    A plain diff no longer follows `diff.submodule` in a config.
  - **Cost: a legitimate filter is refused too.** The filters still run when
    the runner makes the worktree, so LFS files are checked out. But when the
    worktree's index does not vouch for an LFS file (nobody has run
    `git status` in it since the checkout, or the file was touched), a
    `git status` or `diff` query fails with `clean filter 'lfs' failed` and the
    refused command, the worktree is kept at task end, and an issue's delivery
    check gets the same error. A driver that is not `required` makes the file
    read as modified instead. No uncommitted content is lost to this: without
    its filter a file passes for unchanged only when its bytes on disk are the
    committed ones. A `git` on the runner's `PATH` that is a shell script is
    bypassed for the git it wraps.
  - **`HARNESS_HOST_GIT_UNCONFINED=1`** in the runner's environment turns all
    of this off for that runner, for an operator whose repositories need such
    a filter.
  - **Where it does not hold:** Windows, macOS, a kernel without Landlock
    (5.13, and enabled) or where the seccomp listener cannot read git's memory
    (`kernel.yama.ptrace_scope` of 2 or more; not measured). git still runs there, with the
    overrides alone, and the runner logs `git on this host is NOT confined`
    with the reason, once at its start. On Linux the log says
    `git on this host is confined` when it holds.
  - **Not covered:** `git worktree add`/`remove` and other git in the
    repository itself, whose config the sandbox cannot write; a git you run by
    hand in the worktree, which obeys the nested config as ever; the host's
    git config, readable through a nested `core.worktree`; a status of the
    worktree, which says whether a nested repository pointing outside is dirty;
    and the read limit in NoWorktree mode, where the agent may replace the
    root's own `.git`.
- **Links in the tree, when the runner injects its files:** at every start and
  resume the runner, on the host, writes its settings, hooks, skills and
  `CLAUDE.md`/`AGENTS.md`/`GEMINI.md` into the tree (`runner/inject.go`). A link
  the agent left there, or one the repository commits, does not carry that
  write out of the tree. A linked directory, and a linked settings file the
  runner would have to merge into, are refused when the link leads out or is
  absolute: the task starts without what is behind it, and the runner's log
  says `write agent settings failed` or `write agent skills failed`. A link in
  place of a file that is wholly the harness's is replaced by the file. A
  link in place of `.harness-worktrees` or of a task's directory in it refuses
  the start itself. Until 2026-12-22 the runner followed such links and
  overwrote or created the file they named.
- **The task's tree, writable only where listed (`--writable=DIR[,DIR...]`,
  opt-in):** the tree is mounted read-only and each listed directory under it
  writable (relative to the tree, created when missing, repeatable). The agent
  cannot create or change anything else there — `AGENTS.md`, `opencode.json`,
  `.opencode/`, a `Makefile` — and cannot move or remove a listed directory
  (measured 2026-12-05, runc and gVisor: writing `src/` worked, writing
  `AGENTS.md`, `mkdir .opencode`, `mv src` and `rm -rf src` failed with
  "Read-only file system"). It is an allowlist because a denylist does not
  hold: a read-only path inside a writable tree resists writes and renames
  (EBUSY), but its parent can be renamed away and the path made again
  (measured the same day: `mv .opencode .x` then a new
  `.opencode/plugins/p.js` worked in both runtimes). git directories keep
  their own rule (`--git-readonly`); an entry under `.git`, an absolute path,
  `..`, the whole tree and a path resolving outside it exit 2. The log line
  reads `writable=<dirs>`.
- **User namespaces: refused unless `--allow-userns`.** podman's default
  seccomp profile lets a process create user namespaces, nested ones included
  (measured two levels below the container, uid 0 in each). Inside one, an
  unprivileged process holds `CAP_SYS_ADMIN` over kernel code that otherwise
  only root reaches. So every container starts with podman's own profile minus
  that: `clone`/`unshare` carrying `CLONE_NEWUSER` get `EPERM`, and `clone3`
  gets `ENOSYS`, whose flags seccomp cannot read, so libc falls back to `clone`.
  `seccomp_profile.py` derives it on each start from the file `podman info`
  names, so it follows podman upgrades. If podman names no file, the wrapper
  exits 2 instead of starting without one. Measured unaffected (2026-10-29):
  threads, subprocesses, node workers, git, the proxy firewall, the startup of
  all six agents, and a claude one-shot running a Bash tool. **Cost:** nothing
  that needs a user namespace runs inside, including bubblewrap (codex's own
  sandbox, above), rootless podman and `unshare`. The netem lab refuses to
  start, and `integration/ip_link_test.go` skips. `--agent-arg --allow-userns`
  gives one task podman's default profile back. The runner log line carries
  `userns=deny|allow`, and `probe.sh`'s `userns_create` measures it.
- **Kernel: shared with the host under runc, behind gVisor's sentry under
  `--runtime=gvisor`** (see "gVisor runtime"). The namespaces and seccomp
  above stop at the host kernel's own bugs; under gVisor the agent's syscalls
  go to the sentry and only the sentry's go to the host. The seccomp profile
  still applies there (runsc loads it inside the sandbox). What it loosens:
  runsc's `net-raw` (proxy mode; the agent uid holds no `CAP_NET_RAW`) and
  `host-uds=open` when claude's relay socket or the host HTTP pipe's sockets
  are mounted (each sits in a directory only the proxy uid may enter).
- **Exposed (intentional):** the mounted repo worktree (that's where edits go),
  plus — under **mount auth** (`--mount-auth` for claude) — `~/.claude` +
  `~/.claude.json`, bind-mounted **read-write** (login/session/config; the
  container can read your full claude config, **including the permanent refresh
  token**, and can rewrite it). Together with the worktree that is the complete
  set of writes that outlive the container. They cannot be made read-only in
  this mode — claude writes its session store there, which is the whole point of
  mount auth. claude's default, [credential injection](sandbox-features.md#credential-injection---inject-auth-pi-and-claude-on-by-default), removes the
  exposure and keeps resume; token auth removes it too, without resume. For
  codex, agy, opencode and kiro mount auth is the only mode, so their config
  directories (see [Supported agents](sandbox-agents.md#supported-agents)) are always in that set,
  with the login they hold: for kiro, `~/.local/share/kiro-cli/data.sqlite3`.
  Those directories are also code the host's agent runs later: opencode loads
  every file in `~/.config/opencode/plugins/` at startup (measured 2026-12-04,
  opencode 2.4.2), so what a sandboxed opencode leaves there runs on the host
  as you. `--isolated-state` takes any agent's config paths out of the set (see
  [Authentication](#authentication)). Do
  **not** treat the container as a boundary against a hostile agent; it reduces
  *accidental* blast radius for dogfood use.

### Authentication

- **Mount auth (default except for pi and claude, and the ONLY mode for codex, agy, opencode and kiro):** bind-mounts the
  agent's config paths (see [Supported agents](sandbox-agents.md#supported-agents)) so the sandbox reuses your host
  login + session resume. Simplest, but the personal **refresh token** is in
  the container — combined with egress + untrusted input that's a real
  exfil-to-permanent-compromise risk. The default `--firewall-proxy` mode
  limits egress to allowlisted hosts; `--no-firewall` removes that limit.
  `--mount-auth` names this mode explicitly; for pi and claude it is the way
  back from injection, otherwise it changes nothing.
- **Credential injection (`--inject-auth`, pi and claude, their default):** the
  credential stays with the proxy (pi) or on the host (claude); see the section
  below.
- **Isolated state (`--isolated-state`, every agent, opt-in):** the agent's
  config paths are empty per-run directories filled only from a seed
  (`HARNESS_SANDBOX_ISOLATED_SEED`), nothing goes back to the host, and no
  resume is possible. The credential is whatever the seed holds, or the
  injector's with `--inject-auth`. With `HARNESS_SANDBOX_RUN_ARCHIVE` each run
  is kept: its state as the agent left it (agent-writable, so the agent's own
  account) and, for host HTTP services, a byte record taken on the host that
  the agent cannot touch. See [Isolated state and run archives](sandbox-features.md#isolated-state-and-run-archives---isolated-state-harness_sandbox_run_archive-opt-in).
- **Token auth (`--token-auth`, claude only, opt-in):** put a dedicated,
  revocable token in a file and the wrapper authenticates via
  `CLAUDE_CODE_OAUTH_TOKEN` **without mounting `~/.claude`** — so a leak means
  revoking *that one token*, not your account. Session state is ephemeral, so
  **`--continue` / resume do NOT work** in token auth. Until 2026-10-25 the
  wrapper switched to it on its own whenever the token file existed, and
  `--mount-auth` was how a task got resume back; now it is used only when a task
  or slot passes `--token-auth`. `--token-auth` exits 2 for an agent without
  token auth, when the token file is missing or empty, and together with
  `--mount-auth`. One-time setup:

  ```sh
  claude setup-token            # interactive; prints a long-lived token
  mkdir -p ~/.config/harness
  ( umask 077; printf '%s\n' '<the token>' > ~/.config/harness/sandbox-claude-token )
  ```

  `--token-auth` reads that file (override the path with
  `HARNESS_SANDBOX_CLAUDE_TOKEN_FILE`); the wrapper never reads
  the token's bytes (hands it to podman as an env). The token is *long-lived*, not
  short-TTL — the win is "dedicated + revocable", not "harmless if leaked".
- **harness control plane bridged in (default):** the host `harness-cli` binary
  is mounted onto PATH and the runner's `HARNESS_*` env is forwarded, so the
  confined agent can still `session new` / agentboard / file-transfer. This re-grants
  the harness control plane (a deliberate agent could spawn an unsandboxed task
  and escape) — fine for trusted dogfood, where the goal is preventing *accidental*
  host damage, not adversarial containment.

  **Two-layer model:** the podman sandbox confines local filesystem, processes,
  and network (OS layer); the server-enforced capability bitmask confines what
  the agent can request from the harness control plane (server layer). Neither
  layer configures the other — they compose.

  **Capability middle ground (without removing the control plane):** the
  sandbox-escape risk above is closed by DEFAULT — an omitted `--caps` grants
  nothing, so a sandboxed task has no control plane to escape through unless
  the spawn asked for one. `session new --caps` widens it
  within what the spawner holds (the server enforces `caps_child = caps_parent
  ∩ requested` at spawn time — the sandboxed task's own caps cannot exceed what
  its parent granted). Examples, of which the first is now what you get for
  free:

  - `session new --caps none` (the default) — data-plane only: the agent can still use
    `agent send` / `inbox` to talk to its parent, but the server denies
    `spawn`, `file_read`, `file_write`, `forward_local`, `forward_remote`,
    the three `exec_*` attach caps, `notify`, and all other control-plane
    operations with
    `PermissionDenied`. The escape path (spawn an unsandboxed child) is
    closed server-side regardless of what's in the container.
    Its own task subtree stays visible in `ls` — that needs no cap; reading a
    task's log does (`exec_view`) — as does a redacted row for its direct parent: status and busy/idle only,
    with the repo, worktree, prompt and assigned runner stripped.
  - `session new --scope global/subtree` — widens what it SEES to every task and
    every runner without granting anything to act with. The agentboard topic
    list is a separate bit, `board_observe`.

  For full control-plane removal (no harness-cli at all inside the container),
  use `--agent-arg --omit-harness-cli` / `--agent-args "--omit-harness-cli"`.
  It also drops the firewall's carve-out to the harness server (below), in
  both modes: with nothing inside that dials the server, its port is not
  reachable from the container either. Until 2026-12-05 the port stayed open
  under this flag.

  **Under a runner that listens** (`agent-runner --listen`, dialed by the
  server) the runner gives its agents `HARNESS_PROXY_VIA_RUNNER`, its own port
  on the host's loopback, and harness-cli dials that instead of the server,
  which the runner relays to. The loopback forward and the firewall carve-out
  below then name that port, the server's own address is not opened, and the
  variable is passed by value (rewritten under gVisor as the server CID is).
  Not under `--runtime=firecracker`. Until 2026-12-18 the variable went in
  unchanged, and every harness-cli in the container was refused at the
  container's own loopback.

  **A server on the host's loopback** (`scripts/local-harness.py`,
  dummy-harness: `HARNESS_SERVER_CID` names `127.*`, `localhost` or `[::1]`)
  is not reachable as-is: in the container 127.0.0.1 is its own loopback, and
  pasta's `host.containers.internal` is the host's LAN address, not its loopback
  (measured 2026-12-01, podman 6.2.1). The wrapper forwards that one port:
  under runc, `--network pasta:-T,<port>` (`-U` for a udp CID) makes the
  container's `127.0.0.1:<port>` the host's, the CID unchanged and nothing else
  on the host's loopback reachable (measured: the server port answered, `:22`
  stayed refused). Under gVisor see [gVisor runtime](sandbox-features.md#gvisor-runtime---runtimegvisor-opt-in). A server port equal
  to one the container itself listens on — the proxy's 18080 in proxy mode, the
  injector's 18081 under injection — exits 2. The summary line shows
  `server-forward=tcp/<port>`. Measured through local-harness and a
  `sandbox-bash` one-shot: `harness-cli ls` failed (`ecdh: message channel
  closed`) before and connected after, in proxy mode and under `--no-firewall`.

  **HTTP services on the host's loopback** (`HARNESS_SANDBOX_HOST_HTTP`, per
  slot; see [Host HTTP services](sandbox-features.md#host-http-services-harness_sandbox_host_http-opt-in-per-slot))
  are the other way in, and a narrower one: the agent's request goes to a
  listener in the proxy process, which forwards it over a unix socket to a
  host-side process that copies bytes to that one port. The container gets no
  route to the host's loopback, so which ports are reachable is decided by
  which sockets exist, not by a firewall rule. What it opens is everything
  behind the listed ports — every path, unless the slot set a prefix — to
  whatever the agent sends; the host service is the next thing an injected
  agent probes. The host-side process parses nothing, so it adds no HTTP
  handling outside the sandbox.
- **Network: the `--firewall-proxy` mode (below) by default.** Pass
  `--agent-arg --firewall` for the ip allowlist described here instead, or
  `--agent-arg --no-firewall` for an open network (exits 2 together with
  either firewall flag). Before 2026-10-25 the network was open unless a flag
  asked otherwise. `--firewall` applies a
  default-deny iptables+ipset allowlist inside the container — under
  `--default-domains` only, GitHub IP ranges (api.github.com/meta) + the
  shared dev hosts (npm / pypi); always **the running
  agent's own endpoints** (`SANDBOX_AGENT_DOMAINS`, from the agent table — so a
  codex container allowlists chatgpt.com and not anthropic's API; a runner
  replaces one agent's list with `HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>`, see
  [Supported agents](sandbox-agents.md#supported-agents)) + the harness
  server (**its one port**) + the default-route gateway (**/32**), IPv6 blocked, everything else
  REJECTed. Two more deltas from upstream, both narrowing: upstream's blanket
  `--dport 22 ACCEPT` (ssh to *any* host — a general-purpose tunnel that reopens
  what the default-DROP closes) is dropped, and the harness server is allowed as
  an `ip:proto:port` rule rather than a bare ipset address, which had left every
  other port on that machine — its sshd included — reachable from the sandbox
  (measured 2026-08-18). git-over-ssh to GitHub works under `--default-domains`:
  github.com is then in the ipset by address, like every other allowlisted
  service. If the port can't be
  parsed out of `HARNESS_SERVER_CID` the carve-out is skipped entirely
  (harness-cli then fails) rather than widened back to the host.
  Upstream allowlists that gateway's whole /24, which stays inside the bridge
  network under docker; podman rootless defaults to **pasta**, which hands the
  container the host's own interface, so the same rule would allowlist your
  entire LAN. This kit narrows it to the gateway /32 — the harness server is
  reached through its own /32, not through that rule. Adapted from Anthropic's `init-firewall.sh`; runs as
  container-root (needs `--user 0` + `NET_ADMIN`/`NET_RAW`, added automatically)
  then drops to the agent user. **Fail-closed:** if the firewall can't be applied
  the task aborts rather than running unconfined. Two behaviours to know: (1)
  client-side `WebFetch` can only reach allowlisted hosts under `--firewall`
  (server-side `WebSearch`, which goes via `api.anthropic.com`, is unaffected);
  (2) claude's non-essential egress (telemetry → Datadog, statsig feature-flags,
  auto-update, error reporting) is disabled in-container via
  `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, so the allowlist needn't include
  those endpoints and fail-closed won't stall on them.
  **`--agent-arg --nonessential-traffic`** (claude only) leaves that variable
  out, and nothing else changes. claude's Remote Control is unavailable while
  the variable is set, and it also refuses to start while `ANTHROPIC_BASE_URL`
  points at the credential injector. So a Remote Control task passes both
  `--nonessential-traffic` and `--mount-auth`, with the exposure of mount auth
  described above. Measured 2026-12-12 (claude 2.1.345, `--mount-auth`, proxy mode): a
  one-shot answered with and without the flag. With it, the only new host
  refused was `http-intake.logs.us5.datadoghq.com` (telemetry), and more
  requests went to `api.anthropic.com`. The `DENY`s of `mcp-proxy.anthropic.com`
  and `registry.npmjs.org` appeared in both runs. Remote Control itself was not
  tried (no interactive login). If it needs a host the agent's list lacks,
  the proxy log names it, and `--allow-domain` adds it. Exits 2 for any other
  agent; ignored with a warning under `--no-firewall`, which never sets the
  variable. The runner log line reads `disable-nonessential-traffic=set` or
  `=omitted` for claude behind a firewall, and `probe.sh`'s `config_firewall`
  line shows the variable as the container sees it.
- **`--firewall-proxy` (the default; stronger egress):** instead of an IP allowlist, deny ALL
  raw egress for the agent uid (iptables owner-match) and run an in-container
  allowlisting CONNECT proxy (`cmd/sandbox-connect-proxy`) as a separate uid; the agent's
  API/WebFetch are forced through it via `HTTPS_PROXY`. Wins over `--firewall`:
  client-side **WebFetch works** (routed through the proxy), domain-based allowlist
  (no CDN-IP rotation / ipset), and injected code cannot open a raw socket at all.
  Default proxy allowlist = the agent's own domains from the table, or the
  runner's `HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>` (none for
  an agent whose credential is injected: its API is reached by the injector,
  not the agent); the shared dev hosts are off unless the task passes
  `--default-domains` (below). Extend it for one task with
  `--agent-arg --allow-domain=docs.example.com[:port][,…]` (repeatable; an
  entry names that host only, and `*.example.com` every host under
  example.com but not example.com itself — until 2026-12-20 every entry also
  covered its subdomains, so `storage.googleapis.com` reached any
  `<bucket>.storage.googleapis.com`; a match through a `*.` entry is logged as
  `ALLOW <host>:<port> via <entry>`, the record for narrowing it later; `*.`
  is refused under `--firewall`, which has no name to resolve for it, and its
  entries in an agent's table are skipped there; a bare host means 443 and `host:port` names the
  ONE port the proxy will tunnel to — until 2026-12-19 the port was taken from
  the CONNECT request and never checked, so allowlisting a host opened every
  port on it; also honoured by `--firewall`, which resolves each name but is
  address-only, so a port there exits 2 rather than silently widening to all
  ports; ignored with a warning under `--no-firewall`; a value that is not a
  host, `*.host` or either with `:port` exits 2; like every `--agent-arg`, a resume from the TUI
  or WebUI
  sends it again, while the CLI's plain `session new --resume` does not and
  `--exact` does — see "Resuming keeps the args" below), or for every task of
  a runner with
  `SANDBOX_PROXY_ALLOW=host[:port][,…]` in the runner env (proxy mode only).
  The runner log line shows a task's additions as `allow+=…`, and
  `probe.sh`'s `config_firewall` line the agent's whole list.
  **The shared dev hosts are off by default** (since 2026-11-29; before, every
  task got them and `--no-default-domains` took them away). They are GitHub —
  by name in proxy mode, by its published ranges in `--firewall` — npm and
  PyPI. `--agent-arg --default-domains` adds them back for one task, in both
  modes; `--no-default-domains` is still accepted and states the default
  (the two together exit 2). Without them a task reaches only what it named;
  under credential injection that leaves the agent no host at all but the
  harness server (and not that one under `--omit-harness-cli`), its model API
  being reached by the injector (measured:
  claude and pi answered with an empty proxy allowlist). Inside, `git
  fetch`/`push` to GitHub and package installs fail, and claude's plugin
  update check is refused (four `DENY registry.npmjs.org` per start,
  harmless). `--firewall` keeps its default-route gateway rule, which is an
  address, not a domain. The runner log line carries `default-domains=off` or
  `=on` (absent under `--no-firewall`), and `probe.sh` `shared_defaults=off`
  or `=on`. harness-cli is unaffected (direct L3 carve-out to the harness
  server's own `ip:proto:port`; it doesn't use `HTTPS_PROXY`). Residual: a CONNECT proxy sees SNI/host
  only (no TLS-body inspection without MITM) — it closes raw-socket and
  non-allowlisted exfil, but cannot stop exfil *to an allowlisted domain* (e.g. a
  GitHub gist, once `--default-domains` puts `github.com` on the list). Trim
  the allowlist for sensitive tasks; full DLP would need a MITM proxy (out of
  scope).
  The proxy logs every connection (`ALLOW` / `DENY` / `BUSY`), by default to
  a host file, `${TMPDIR:-/tmp}/sandbox-proxy-<task-id>.log`, or to PATH with
  `--proxy-log=PATH`. **`--no-proxy-log`** sends them to the container's stderr
  instead (exits 2 together with `--proxy-log`). In an interactive session that
  stderr is the agent's PTY, so the lines are drawn straight over the TUI. agy
  makes this unusable, because it retries
  `POST https://play.googleapis.com/log` (Clearcut) twice every 5s and every
  attempt is a `DENY`. Each container start truncates the file and writes a
  header line naming the agent and task id, so it holds the current run only:
  the agent can read it (at `/run/sandbox-proxy.log`, mounted read-only) but
  not write, truncate or chmod it. The proxy writes through an fd the
  entrypoint opens as container root from a second mount of the file, inside
  a tmpfs only root may enter (`/run/sandbox-proxy/`, mode 0700). Until
  2026-12-05 there was one read-write mount, and the agent — the file's owner
  under keep-id — could empty it and write lines of its own (measured: a
  `DENY` line gone, a forged `ALLOW` left; with the two mounts the same
  writes fail with "Read-only file system", runc and gVisor).
  The runner log's `[agent-in-podman]` summary line names the file. Nothing
  deletes these files, and since 2026-10-25 every proxy-mode task writes one.
  The redirect lives in `entrypoint.sh`, so it takes effect only after
  `build.sh` rebuilds the image.
- **`--no-network` (opt-in; `harness-agent`'s default): no network at all.**
  podman's `--network=none`: the container has its own loopback and nothing
  else, with no proxy, no injector and no carve-out for the harness server. For
  an agent whose model is not reached from inside, which today is
  [`harness-agent`](sandbox-agents.md#harness-agent-the-loop-on-the-host); claude
  starts under it and cannot reach its API.
  - `harness-cli` is a separate question: it stays unless `--omit-harness-cli`
    is given (its `skill` and `help` need no server; a verb that dials one fails
    with the network's own error).
  - Exits 2 together with a flag that names another mode or opens something
    (`--firewall`, `--firewall-proxy`, `--no-firewall`, `--allow-domain`,
    `--allow-net`, `--default-domains`), under `--runtime=firecracker`, and for
    pi and claude without `--mount-auth`. `--no-network=default` is the same
    mode as a default: one of those flags replaces it. It is for a preset's own
    arguments, which reach the wrapper in one list with the task's.
  - What the runner's environment opens for every task (`SANDBOX_PROXY_ALLOW`,
    `SANDBOX_PROXY_ALLOW_NET`, `HARNESS_SANDBOX_HOST_HTTP`, a toolchain's
    domains) has no effect.
  - A toolchain's writable cache (Go's build cache) is the run's own, empty at
    the start and removed with the container. The shared one is written by every
    sandbox of the host, so output could leave through one that has a network.
    Cost: the first build of a run compiles everything.
  - What still carries data out: `exec` and `forward` (whoever holds those bits
    does it), the worktree, and the git directory the commits go to. With
    `harness-agent` also its conversation, which goes to the provider, and its
    `agent_send` tool: the loop sends text the model wrote from the host, to any
    board topic in the task's reach, whose reader may have a network. What the
    model reads can ask it to. `--omit-harness-cli` closes that one.

  Measured 2026-12-24 with `probe.sh` (runc and gVisor): DNS, a model provider,
  the LAN, the host and the harness server on the host's loopback had no route;
  the same probe under `--no-firewall` reached each of them (runc).
- **`--harness-only` (opt-in): the harness server's one port and nothing else.**
  For an agent that needs `harness-cli` and no other host. It is the proxy mode's
  firewall without the proxy: no DNS, no gateway, no other port of the server's
  machine. Under a runner that listens the port is the runner's own (above).
  - Everything said of `--no-network` about the runner's environment, the
    toolchain cache, Firecracker, and pi and claude holds here too. It exits 2
    together with the same flags, with `--no-network` and `--omit-harness-cli`,
    and when no server port is known. It replaces `--no-network=default`.
  - What it opens beyond `--no-network` is what the task's capabilities let
    `harness-cli` do: board messages, files, forwards, new tasks. A task that can
    start another agent can start one with a network.
  - **Rebuild the image** (`build.sh`): the firewall script and entrypoint are in
    it. The wrapper refuses an image without the mode.

  Measured 2026-12-24 on runc and gVisor: `harness-cli whoami` answered; DNS, the
  gateway's ports 53 and 80, a public address and the server's port 22 did not,
  and all of them did under `--no-firewall` (runc). With the port on the host's
  loopback, that port answered and another one there did not.
- **An allowed name reaches public addresses only (`--allow-net` adds
  networks), both firewall modes.** The allowlist holds names, and whoever
  answers for a name decides where it points; a `*.` entry covers names nobody
  listed. So the address is checked too: the proxy checks the one it is about to
  connect to (no second lookup for a rebinding name to answer differently), and
  `--firewall` checks each one before it joins the ip allowlist.
  - A non-public IPv4 address (private, carrier-grade NAT and tailnets,
    documentation, benchmarking, multicast, reserved) is refused: `403` in proxy
    mode, left out of the allowlist under `--firewall`. The `DENY` line names
    the address and the flag that allows it:
    `DENY  git.lan:443 -> 10.0.0.5: not a public address; --allow-net=10.0.0.5/32 allows it`.
  - **`--agent-arg --allow-net=10.0.0.0/8[,…]`** (repeatable) lets the task's
    allowed names resolve there; for every task of a slot, or of the host,
    `SANDBOX_PROXY_ALLOW_NET=CIDR[,…]` in the runner's environment or the
    [settings file](sandbox-features.md#settings-file-configharnesssandboxconf).
    The two add up. It allows no host by itself: `--allow-domain` still names
    it. Under `--firewall` it opens every port of the address, as any entry
    there does. The runner log line shows `allow-net=…`. A value that is not an
    IPv4 network exits 2; `--no-firewall` ignores the flag with a warning.
  - An allowlist entry that is the IP itself (`--allow-domain=10.0.0.5:8443`)
    needs no `--allow-net` in proxy mode: no name is involved. `--firewall` has
    never resolved one.
  - **Never allowed**, by a flag or a literal entry: `127.0.0.0/8`, `0.0.0.0/8`
    and `169.254.0.0/16` (the cloud metadata address; the addresses the
    sandboxes map to the host), and under `--runtime=firecracker` the
    namespace's gateway, which is the host's loopback there. An HTTP service on
    the host's loopback goes through `HARNESS_SANDBOX_HOST_HTTP`.
  - Not checked: the credential injector's upstream, which the host's
    configuration names and the agent cannot change; the harness server's own
    carve-out; and under `--firewall` the default-route gateway, whose /32 that
    mode opens on every port (above), so a name resolving there is logged
    `DENY` and the address still answers.

  Until 2026-12-22 nothing checked the address. Measured that day with a name
  resolving to a private address of the host: the proxy (runc) and `--firewall`
  both reached a listener there, and under Firecracker an entry naming the
  gateway reached a `127.0.0.1` listener of the host; after the change all three
  are refused, with a public host still answering in the same runs, and the
  private address answering again with `--allow-net`. **Rebuild the image**
  (`build.sh`): the check lives in its proxy binary and firewall script, and an
  older image runs without it, silently (its log's `listening on` line has no
  `allow-net=`). Firecracker uses the host's binaries (`make build`).

### What the provider does for the agent

The allowlist governs what leaves the sandbox. A model API can also be asked to
reach out itself: to fetch a page, call an MCP server, download an image. Under
credential injection (pi and claude, the default) such requests are refused by
their body; the list of what is refused is in
[Credential injection](sandbox-features.md#credential-injection---inject-auth-pi-and-claude-on-by-default).
What stays open:

- **Web search, unless the task has `--no-web-search`.** The agent writes the
  query, so a hijacked one can put what it has read into it, for the search
  service to see. The OpenAI form of the tool may also open pages the model
  names.
- **What the check does not know.** Tool types and plugins are an allowlist;
  other fields and model names are refused by a list of known ones, so a field a
  provider adds, or a model that searches by itself under an unlisted name (or
  behind a router such as `openrouter/auto`), passes.
- **What the provider's account adds on its own.** OpenRouter applies the
  account's default plugins and presets to requests that name none, and may
  parse an inline PDF with a third party's OCR, so nothing in the body shows
  it. Turn them off in the account.
- **Things stored at the provider.** A file or a container given by id is not
  looked up. The rules allow no request that uploads one.
- **The provider itself,** and whoever serves the model behind it: both read
  every prompt.
- **Every setup without injection:** `--mount-auth`, `--token-auth`, and codex,
  agy, opencode and kiro. Their API requests are TLS inside a CONNECT tunnel,
  which nothing here reads, so an agent there can use the provider to fetch
  any URL.

[`harness-agent`](sandbox-agents.md#harness-agent-the-loop-on-the-host) takes the
other way round: its model loop runs on the host and composes every request
itself, so code in the sandbox has no path to the API to ask for any of this.
The account's defaults, models that search by themselves and the provider itself
remain as above.

### Resuming keeps the args

Every wrapper control above is a per-task `--agent-arg`, and the server reuses
none of them on a plain resume. The front-ends send them again: a task lists
its args (`extra-args=` in `ls`, `extra args:` in the TUI's `d` and the WebUI's
task sheet), and

- TUI `r`/`R`/`u`/`U`, `D`, a workspace resume and the WebUI's one-click
  resumes send the task's args as they are — under the task's own agent only,
  since a wrapper flag means nothing to another agent;
- TUI `y` puts that resume on the command line, one `--agent-arg` per arg, to
  add or drop one before Enter; the WebUI's Resume… and the TUI's background
  resume form prefill an args field the same way (empty it to resume without
  them);
- the CLI's `session new --resume` sends only the `--agent-arg`s typed, and
  `--exact` reuses the recorded ones.

Design: `docs/superpowers/specs/2026-11-29-resume-agent-args-design.md`.

## Residual risk of the narrowest configuration

"Not a boundary against a hostile agent" above is the general rule. This
section is for one configuration, built for an agent that reads text an
attacker chose (for example recorded HTTP requests) and writes a reply, with
a model served on the host's loopback:

- `--runtime=gvisor`, `--omit-harness-cli`, `--git-readonly`;
- `--isolated-state` with a seed holding the agent's config and the model key;
- the agent's allowlist set empty with `HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>=`
  (set, empty), and no `--default-domains`, `--allow-domain`,
  `SANDBOX_PROXY_ALLOW` or `--toolchain` domains;
- one host HTTP service, the model, in `HARNESS_SANDBOX_HOST_HTTP`;
- a fresh worktree per task (the runner's default), not NoWorktree mode.

The reply is part of the job, so this configuration is not "no way out":
rows 5 and 6 stay open by design, and what they can carry is decided by what
is inside, not by the sandbox.

| # | Path | State | What closes it, or why it stays | Basis |
|---|---|---|---|---|
| 1 | The harness server's port | closed | `--omit-harness-cli` drops the firewall's carve-out (until 2026-12-05 it stayed open under this flag) | measured: the firewall reports `harness server none:none` |
| 2 | The agent's own API hosts | closed only when the list is set empty | opencode's default list is `opencode.ai,models.opencode.ai`, and opencode.ai answered a prompt from a home with no login: left on the list, it is a way out to a third party that needs no credential | measured 2026-12-05, opencode 2.4.2 |
| 3 | The host's agent config and sessions | closed | `--isolated-state`: per-run directories from the seed, nothing written back | measured 2026-12-04 (see [Isolated state](sandbox-features.md#isolated-state-and-run-archives---isolated-state-harness_sandbox_run_archive-opt-in)) |
| 4 | Other ports on the host's loopback, the LAN, the internet | closed | the agent uid has no raw egress, the proxy allows no host, and the host HTTP pipe opens only the listed ports | measured with the host HTTP pipe (see above) |
| 5 | The listed port | open by design | everything behind it, every path unless the slot set a prefix: the model server's other endpoints included. Give the prefix the agent needs (`PORT/v1`) | reasoning |
| 6 | The reply | open by design | whatever consumes it gets anything the agent can read: the request, the worktree, the seed's contents including the model key. Keep the seed and the worktree to what the job needs | reasoning |
| 7 | The worktree, from one run to the next | closed across tasks; open within one | opencode loads every file in `.opencode/plugin/` and `.opencode/plugins/` under its cwd at startup, so a file planted there runs in the next opencode started in that worktree, sandboxed or on the host. Instruction files the agent reads (`AGENTS.md` and the like) carry text the same way. A new task gets a new worktree, cut from the repo's `HEAD`; without `--git-readonly` the agent can commit what it planted and point the branch `HEAD` names at that commit (row "git directories" above), and the next task starts from it. Still open: a resumed task, NoWorktree mode, and anyone running an agent in that worktree on the host — unless `--writable` lists only directories no agent reads its config or instructions from, which closes it within one task too | plugins measured 2026-12-05, opencode 2.4.2; instruction files not measured |
| 8 | The host kernel | narrowed | gVisor's sentry serves the agent's syscalls, and a bug in it is a way out. `host-uds=open` is on for the host HTTP sockets, which sit in a directory only the proxy uid may enter | see "Kernel" above |
| 9 | Whoever reads the archive | open | `state.tar` and `host-http/` hold the attacker's text and the model key. An LLM asked to read them takes that text as input; `state.tar` must never become an agent's home | reasoning |
| 10 | Load | partly bounded | memory is bounded (3g, a systemd scope under gVisor); CPU only when the slot sets `HARNESS_SANDBOX_CPUS` (a scope quota under gVisor); the process count cannot be bounded under gVisor, where the memory bound ends a runaway fork. The model server's capacity is shared with whatever else uses it | measured 2026-12-05 (see [CPU and process limits](sandbox-features.md#cpu-and-process-limits-harness_sandbox_cpus-harness_sandbox_pids-opt-in-per-slot)) |

**Under `--runtime=firecracker`** (stage 1, bash only; see [Firecracker
runtime](sandbox-features.md#firecracker-runtime---runtimefirecracker-opt-in-stage-1-bash))
the boundary is a guest kernel behind KVM, and egress is filtered in a network
namespace outside the guest. What it still leaves:

- **KVM and the Firecracker VMM.** A bug in either crosses the boundary, into
  a VMM jailed with no capabilities, Landlock and a PID namespace, but running
  as the user's uid: the jailer, which would give it a uid of its own, needs
  root and is not used. CPU side channels are not addressed.
- **Host-side code the guest feeds.** The proxy (jailed the same way, but with
  no syscall filter yet: its kernel attack surface is the full syscall set), pasta,
  and `sandbox-vm`'s sync receiver, which may write only in the worktree and
  the run directory (Landlock). Before the jail dropped capabilities
  (2026-12-05), a jailed process could leave its chroot and reach the
  session bus (measured); the jail's probe test checks that it no longer
  can.
- **What comes back.** The synced worktree, the rescue directory and the
  reply carry whatever the agent wrote. The rescue directory is never run.
- **The rescue reads a disk the guest wrote**, with e2fsprogs on the host
  (`e2fsck`, `debugfs`), writes restricted to the run directory and beside
  the rescue directory, output bounded per file (256 MiB) and in all (the
  disk's real data plus a margin; past it the dump is stopped and the disk
  itself kept).


## Verifying the above, instead of trusting it

`probe.sh` runs **inside** the container and reports the measured state of every
claim in this section. Its first two lines are `config_firewall` / `config_auth`,
naming the configuration the run actually measured — read every later line
against them. The modes are not interchangeable: the ip allowlist leaves udp/53
open to any host and the proxy mode does not, upstream's blanket ssh rule existed
only in ip mode, and `~/.claude` is a host-persistent write surface under mount
auth but absent under token auth. A mode-less "blocked" reads later as "blocked
in every mode", which is how partial coverage passes for full. `config_auth`
reads `per-run-root` under `--history-window` and `--inject-auth`,
`config_history` names the declared mode and lists the conversation
directories actually visible, each host-mounted one marked `(host)` (codex: the
rollout count and their cwds), and `config_credential` reports injection.
The rest — what the mounts actually expose, whether host processes
are visible, whether a user namespace can be created, which egress succeeds (it probes one allowlisted target *and* one
that must be refused), whether the harness-server carve-out is still one port
(`server_other_port` must not read `open` — that is how the host-wide carve-out
above was found, and curl can't see it because it is L4 on a non-HTTP port), and
what caps the server grants the bridged control plane.
Run it as a one-shot session on the sandbox slot. Through the `sandbox-bash`
profile the prompt is the command itself; through an agent profile it is an
instruction to run it. The report is printed to the session's terminal, which
ends with the run, so `--topic` also publishes it to the agentboard where a
supervising agent can read it afterwards:

```sh
harness-cli session new -d --oneshot --agent sandbox-bash --repo <sandbox-root> \
  --prompt 'bash scripts/sandbox/probe.sh --topic chat.<your-task-id>'
```
