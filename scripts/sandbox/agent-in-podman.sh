#!/usr/bin/env bash
# agent-in-podman.sh — an `--agent-bin` target that runs a real coding agent
# (claude / codex / agy / opencode / pi / kiro, or a plain bash shell) inside a ROOTLESS
# podman container, confining its command execution while keeping worktree edits
# owned by the host user.
#
# Which agent is selected by --sandbox-agent (default claude, the only agent
# this wrapper ran when it was called claude-in-podman.sh). EVERY per-agent
# difference lives in the agent table below and nowhere else: if you find
# yourself writing `case "$AGENT"` further down, the field belongs in the table.
#
# Why podman + --userns=keep-id: Claude Code refuses --dangerously-skip-permissions
# when running as root, but rootless *docker* can only write host-owned bind
# mounts as container-root. podman keep-id maps the host user (e.g. uid 1000)
# into the container unchanged, so the agent runs NON-root (flag accepted) AND
# the worktree edits stay owned by the host user on disk.
#
# The runner invokes this with cwd = the task worktree and forwards the agent's
# args (including `--dangerously-skip-permissions ... -p <prompt>`) as "$@".
#
# SCOPE: one-shot (`-p`) verified end-to-end; a container TTY whenever stdin
# is one. harness-cli + the HARNESS_* env are bridged in by default so
# the confined agent keeps the control plane (--omit-harness-cli to disable).
# Capability confinement of the bridged control plane is set at spawn time by the
# parent: `session new --caps <names>` (server-enforced
# bitmask; the container itself plays no role). --omit-harness-cli is the
# full-removal option (no harness-cli in the container at all). See README.md.
set -euo pipefail

HOME_DIR="${HOME:-/home/$(id -un)}"
sandbox_dir=$(dirname "$(readlink -f "$0")")
# The harness's own directories on the host (harness_cache_dir,
# harness_state_dir, harness_config_dir): everything this wrapper keeps in the
# home goes under them.
. "$sandbox_dir/../harness_dirs.sh"
harness_dirs "$HOME_DIR"

# The settings file, read on every start so a setting changes without
# restarting the runner: ~/.config/harness/sandbox.conf, one KEY=VALUE per
# line, # comments. Never sourced: a value is taken as it is (a leading ~/
# becomes the home). Only the settings below are taken, a runner env variable
# of the same name wins (set but empty included), and what is read stays a
# shell variable, not exported: the env is forwarded into the container by
# prefix. docs/sandbox-features.md "Settings file".
sandbox_settings=(HARNESS_SANDBOX_CLAUDE_TOKEN_FILE HARNESS_SANDBOX_CPUS HARNESS_SANDBOX_FC_KERNEL
  HARNESS_SANDBOX_FC_SYNC_INTERVAL HARNESS_SANDBOX_FIRECRACKER HARNESS_SANDBOX_HOST_HTTP HARNESS_SANDBOX_IMAGE HARNESS_SANDBOX_ISOLATED_SEED
  HARNESS_SANDBOX_KVM HARNESS_SANDBOX_MEMORY HARNESS_SANDBOX_MEMORY_ROOTS HARNESS_SANDBOX_OPENCODE_BIN
  HARNESS_SANDBOX_PIDS HARNESS_SANDBOX_PI_PKG HARNESS_SANDBOX_REAPER_RETRY_SECONDS HARNESS_SANDBOX_REAPER_RM_SECONDS HARNESS_SANDBOX_RELAY_BIN
  HARNESS_SANDBOX_RELAY_SOCKET
  HARNESS_SANDBOX_RUNSC HARNESS_SANDBOX_RUN_ARCHIVE HARNESS_SANDBOX_TOOLCHAINS HARNESS_SANDBOX_VM_BIN
  HARNESS_SANDBOX_VM_INIT SANDBOX_PROXY_ALLOW SANDBOX_PROXY_ALLOW_NET)
sandbox_conf="$harness_config_dir/sandbox.conf"
sandbox_conf_count=0
if [ -e "$sandbox_conf" ]; then
  [ -r "$sandbox_conf" ] || { echo "[agent-in-podman] cannot read $sandbox_conf" >&2; exit 2; }
  conf_n=0
  while IFS= read -r conf_line || [ -n "$conf_line" ]; do
    conf_n=$((conf_n + 1))
    conf_line="${conf_line#"${conf_line%%[![:space:]]*}"}"
    case "$conf_line" in ""|"#"*) continue ;; esac
    conf_key=${conf_line%%=*} conf_val=${conf_line#*=}
    if [ "$conf_key" = "$conf_line" ] || [[ ! "$conf_key" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]; then
      echo "[agent-in-podman] $sandbox_conf:$conf_n: not KEY=VALUE" >&2
      exit 2
    fi
    conf_known=0
    for k in "${sandbox_settings[@]}"; do [ "$k" = "$conf_key" ] && conf_known=1; done
    [[ "$conf_key" =~ ^HARNESS_SANDBOX_AGENT_DOMAINS_[A-Z0-9_]+$ ]] && conf_known=1
    [[ "$conf_key" =~ ^HARNESS_SANDBOX_INJECT_ALLOW_[A-Z0-9_]+$ ]] && conf_known=1
    if [ "$conf_known" != 1 ]; then
      echo "[agent-in-podman] warning: $sandbox_conf:$conf_n: $conf_key is not a sandbox setting; ignored" >&2
      continue
    fi
    [ -n "${!conf_key+x}" ] && continue    # the runner's env (or an earlier line) wins
    case "$conf_val" in "~/"*) conf_val="$HOME_DIR/${conf_val#\~/}" ;; esac
    printf -v "$conf_key" '%s' "$conf_val"
    sandbox_conf_count=$((sandbox_conf_count + 1))
  done <"$sandbox_conf"
fi

IMAGE="${HARNESS_SANDBOX_IMAGE:-harness-agent-sandbox:latest}"
WT="$PWD"                                  # the runner sets cwd to the worktree

# Consume our own control flags from the arg stream (NOT agent flags, so they
# must not reach the agent). Pass them via `--agent-arg` / runner `--agent-args`:
#   --sandbox-agent N   which agent: claude | codex | agy | bash | opencode | pi | kiro. Normally
#                       you do NOT pass this: the agent comes from the name this
#                       script was invoked as (<agent>-in-podman.sh symlinks),
#                       which is the only selector every runner launch path
#                       carries. See "agent selection" below. An unknown name is
#                       a hard error, never a silent fallback to claude — a slot
#                       that quietly ran the wrong agent would look like the
#                       right one in every listing.
#   --omit-harness-cli  run with NO harness control plane in the container (full
#                       isolation); default is to bridge harness-cli + HARNESS_* in,
#                       and with no harness-cli on PATH that default exits 2.
#   --firewall-proxy    the DEFAULT egress mode: deny-all + an in-container
#                       allowlisting CONNECT proxy (cmd/sandbox-connect-proxy); the
#                       agent gets no raw egress and its API/WebFetch funnel
#                       through the proxy. Passing it changes nothing, except
#                       that it wins over --firewall.
#   --firewall          the iptables+ipset egress allowlist (init-firewall.sh)
#                       instead of the proxy.
#   --no-firewall       an open network. Exits 2 together with --firewall or
#                       --firewall-proxy.
#   --no-network        no network at all: podman's --network=none, with no proxy,
#                       injector or route to the harness server. harness-cli
#                       stays (its skill and help need no server) unless
#                       --omit-harness-cli. Exits 2 together with a flag that
#                       names another mode or opens something (--firewall,
#                       --firewall-proxy, --no-firewall, --allow-domain,
#                       --allow-net, --default-domains). The runner's env that
#                       opens something (SANDBOX_PROXY_ALLOW,
#                       SANDBOX_PROXY_ALLOW_NET, HARNESS_SANDBOX_HOST_HTTP) has
#                       no effect, and a toolchain's {CACHE} is this run's own.
#   --no-network=default  the same, unless one of those flags is given too: then
#                       that one counts. For a profile's own arguments, which
#                       come here in one list with the task's.
#   --harness-only      the harness server's one port and nothing else: no proxy,
#                       no DNS, no gateway. For an agent that needs harness-cli
#                       and no other host. Everything said of --no-network above
#                       holds (the conflicts, the runner's env, {CACHE}), and
#                       --omit-harness-cli conflicts too.
#   --proxy-log[=PATH]  write the proxy's ALLOW/DENY/BUSY lines to a HOST file
#                       instead of the container's stderr — PATH, or
#                       ${TMPDIR:-/tmp}/sandbox-proxy-<task>.log, which is also
#                       where proxy mode writes them when neither this nor
#                       --no-proxy-log is given. Each container start truncates it.
#                       Under an interactive session that stderr IS the agent's
#                       PTY, so every line is drawn over the TUI; agy retries
#                       play.googleapis.com/log twice every 5s and its UI becomes
#                       unusable. Ignored (with a warning) outside proxy mode.
#   --no-proxy-log      leave the proxy's lines on the container's stderr. Exits 2
#                       together with --proxy-log.
#   --mount-auth        MOUNT auth (bind-mount the host agent config), the
#                       default for every agent without injection (below), where
#                       passing it changes nothing. Mount auth persists session
#                       state, so --continue / resume work — at the cost of
#                       exposing the refresh token. For an agent WITH injection it
#                       is how to get the whole config dir back.
#   --inject-auth       pi and claude, and their default: the credential stays out
#                       of the container. The proxy (pi) or a host relay (claude)
#                       adds it to each request, the agent sees a placeholder,
#                       and its config dir is a per-run one holding the host's
#                       conversation store (so resume works).
#                       Needs the proxy firewall mode; exits 2 under --firewall
#                       or --no-firewall (pass --mount-auth there), and together
#                       with --mount-auth or --token-auth. See "Credential
#                       injection" below.
#   --no-web-search     claude and pi under injection: also refuse requests that use
#                       the provider's web search (claude's WebSearch tool), which
#                       passes otherwise. Exits 2 when the credential is not injected,
#                       where nothing reads the requests.
#   --token-auth        claude only: authenticate with the revocable token in
#                       A_TOKEN_FILE from an ephemeral home instead (no refresh
#                       token in the container, no resume). Exits 2 for an agent
#                       without token auth, for a missing or empty token file,
#                       and together with --mount-auth.
#   --history-window    claude, pi, codex: the container sees only THIS task's
#                       conversations (the ones whose cwd is this worktree) plus
#                       the agent's credential file, not the rest of its config
#                       dir. Those conversations stay in the host's normal store,
#                       so a later run without the flag, or the host's own
#                       agent, resumes them. Exits 2 for any other agent, outside
#                       a linked worktree, and when the window cannot be built.
#                       See "History window" below.
#   --memory-seed=DIR   expose this selected memory/wiki directory read-only at
#                       /run/harness-memory, named by HARNESS_MEMORY_DIR. Its
#                       MEMORY.md or _index.md is the entry point. Independent
#                       of auth/history mode; no host config is added by it.
#                       DIR must lie in the task's worktree or under a root
#                       listed (colon-separated) in HARNESS_SANDBOX_MEMORY_ROOTS
#                       in the runner's env; anything else exits 2.
#   --allow-domain=D[,D...]  let this task reach more hosts, in both firewall
#                       modes, on top of the agent's own (repeatable). D is a
#                       host or host:port and names that host only; *.HOST
#                       names every host under HOST (not HOST itself; write both
#                       for both), in proxy mode only (--firewall resolves names
#                       to addresses, so a *. there exits 2). A bare host means
#                       443, and the port is enforced in proxy mode only (under
#                       --firewall the ip allowlist is address-only, so a port
#                       there exits 2).
#                       Pass it per task with --agent-arg; a slot-wide list is
#                       SANDBOX_PROXY_ALLOW in the runner's env. Grants nothing
#                       --no-firewall would not, and is ignored (with a warning)
#                       there. A value that is not a host, *.host or either
#                       with :port exits 2.
#   --allow-net=CIDR[,CIDR...]  let the allowed hosts resolve into these IPv4
#                       networks (repeatable), in both firewall modes. Without
#                       it a host whose address is not public (a LAN, a tailnet)
#                       is refused although its name is allowed; the DENY line
#                       names the address and the flag. It adds no host: name
#                       that with --allow-domain. An --allow-domain that is the
#                       IP itself needs no --allow-net in proxy mode. Loopback
#                       and 169.254.0.0/16 are never allowed, a value inside
#                       them or that is not a network exits 2. A slot-wide list
#                       is SANDBOX_PROXY_ALLOW_NET in the runner's env. Ignored
#                       (with a warning) under --no-firewall.
#   --nonessential-traffic  claude only: leave CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC
#                       out of the container, which a firewall mode otherwise
#                       sets (A_FW_ENV), so claude's feature flags, telemetry
#                       and error reporting run. Remote Control needs it, together
#                       with --mount-auth (claude refuses Remote Control through
#                       the injector's ANTHROPIC_BASE_URL). Hosts the agent table
#                       does not list show up as DENY lines; add them with
#                       --allow-domain. Exits 2 for another agent; ignored (with
#                       a warning) under --no-firewall, which never sets it.
#   --hostname=NAME     the container's host name. Without it podman names the
#                       container by a fresh id every run; a service that
#                       identifies the machine by host name (Remote Control)
#                       then sees a new machine after each restart. A value that
#                       is not a host name (letters, digits, '-', '.'; at most 63
#                       characters a label) exits 2; not supported with
#                       --runtime=firecracker (exits 2).
#   --toolchain=NAME[,NAME...]  mount a named toolchain from
#                       scripts/sandbox/toolchains.json (override with
#                       HARNESS_SANDBOX_TOOLCHAINS in the runner's env): host
#                       mounts, env and a PATH prefix, so the container can
#                       build and test. Repeatable and comma-separated. A name
#                       the config does not define exits 2; the config's own
#                       allow_domains join the allowlist. See "Toolchains" below.
#   --default-domains  add the shared dev hosts (GitHub, npm, PyPI) to the
#                       allowlist in both firewall modes. Without it (the
#                       default since 2026-11-29) the allowlist is only the
#                       agent's own and --allow-domain's; under injection the
#                       agent's own are none, so the agent reaches no host but
#                       the harness server, with its model API reached by the
#                       injector. Ignored (with a warning) under --no-firewall.
#   --no-default-domains  the default, stated; accepted so a recorded
#                       --agent-arg keeps working. Exits 2 together with
#                       --default-domains.
#   --allow-userns      let processes in the container create user namespaces,
#                       as podman's default seccomp profile does. Without it
#                       they cannot (see "User namespaces" below), which also
#                       stops a sandbox an agent brings along (bubblewrap) from
#                       starting.
#   --git-readonly      mount every git directory read-only: commit, add, stash,
#                       rebase and every other write to .git fail in here, so
#                       the agent's changes stay uncommitted in the worktree for
#                       the host to read and commit. git status / diff / log
#                       still work. Nothing to do outside a git checkout (the
#                       log line then reads git=none). See "git directories"
#                       below and docs/sandbox-security.md.
#   --writable=DIR[,DIR...]  mount the task's tree READ-ONLY and only these
#                       directories under it writable (repeatable; relative to
#                       the tree, created when missing). The agent then cannot
#                       create or change anything else in the tree, AGENTS.md,
#                       opencode.json and .opencode/ included. Read-only paths
#                       inside a writable tree would not hold: a parent can be
#                       renamed away and the path made again. An absolute path,
#                       '..', a colon, the whole tree, anything under .git
#                       (git directories follow --git-readonly) and a path that
#                       resolves outside the tree exit 2. See
#                       docs/sandbox-security.md.
#   --runtime=NAME      the OCI runtime: runc (podman's default, and ours) or
#                       gvisor (runsc: the agent's syscalls are served by gVisor's
#                       sentry instead of the host kernel). runsc is
#                       HARNESS_SANDBOX_RUNSC in the runner's env, else runsc on
#                       PATH; neither exits 2. Under gvisor --firewall exits 2 (no
#                       ipset there) and memory is bounded differently. An
#                       agent whose state is guarded by file locks (codex, agy,
#                       opencode, kiro) needs --isolated-state with it, else
#                       exit 2. See
#                       "gVisor runtime" in README.md and
#                       docs/superpowers/specs/2026-11-29-sandbox-gvisor-runtime-design.md.
#
# HTTP services on the host's loopback are set per SLOT, in the runner's env:
# HARNESS_SANDBOX_HOST_HTTP=PORT[/PREFIX][,PORT[/PREFIX]...] makes each PORT
# reachable in the container at the same 127.0.0.1:PORT (the agent must say
# 127.0.0.1, not localhost), limited to paths under PREFIX when one is given.
# Proxy mode only; 18080, 18081 and a loopback harness server's port exit 2.
# Not a flag on purpose: a task's --agent-arg and the slot's --agent-args reach
# this script as one argv, so a flag would let anyone who can create a task on
# the slot open any HTTP service on the host's loopback. See "Host HTTP
# services" below and docs/sandbox-features.md.
#
# An agent's own egress domains (the table's A_DOMAINS) are replaced from the
# runner's env with HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>=host[:port][,host[:port]...]
# (<AGENT> upper-case); set but empty = none. See docs/sandbox-agents.md.
#
# Under credential injection the injector (pi) or the relay (claude) sends on
# only the requests its rules name: the agent's default (measured), plus
# HARNESS_SANDBOX_INJECT_ALLOW_<AGENT>='METHOD /PREFIX[,METHOD /PREFIX...]'
# from the runner's env or the settings file, for an endpoint a new agent
# release calls. Anything else is a 403 and a DENY line in the proxy or relay
# log, and so is a request whose body has the provider contact others (web
# fetch, MCP servers, an image by URL, ...). See "Credential injection" in
# docs/sandbox-features.md.
#
# --isolated-state gives any agent empty per-run state in place of its host
# config paths, filled only from HARNESS_SANDBOX_ISOLATED_SEED=DIR (the
# runner's env, laid out like a home); nothing goes back to the host, and
# resume arguments exit 2. HARNESS_SANDBOX_RUN_ARCHIVE=DIR (the runner's env)
# keeps each run under DIR: run.txt, the isolated state, log copies, and the
# host HTTP traffic as recorded on the host. See "Isolated state and run
# archives" in docs/sandbox-features.md.
#
# Container memory is bounded (default 3g) so a runaway build cannot push the
# host into global OOM: under runc with --memory/--memory-swap, under gVisor
# with a systemd user scope (see "Container memory bound" below). Override the
# limit with HARNESS_SANDBOX_MEMORY in the runner's env; "none" removes the
# bound, and a zero size is refused.
#
# CPU and processes are unbounded by default (podman's own default of 2048
# processes applies under runc). HARNESS_SANDBOX_CPUS=N (e.g. 1.5) bounds CPU:
# --cpus under runc, CPUQuota= on the systemd scope under gVisor.
# HARNESS_SANDBOX_PIDS=N bounds processes under runc (--pids-limit); under
# gVisor nothing can (the agent's processes are not host tasks), so it is
# reported ignored and the memory bound is what stops a fork bomb.
# Agent selection comes from ARGV[0], not from a flag, and that is load-bearing.
# The runner builds a fresh interactive launch as bin + args with NO argv
# template at all (runner/agent_command.go buildInteractiveArgs returns `extra`
# unchanged when resumeConversation is false), so a selector living in the
# oneshot/resume templates is simply absent on that path. It was: `session new
# --agent sandbox-bash` opened Claude Code, with the task row still reading
# agent=sandbox-bash. The BIN is the one thing every path carries, so the
# symlink name decides, and --sandbox-agent stays only as a manual override for
# direct invocation.
case "$(basename "$0")" in
  claude-in-podman.sh)   AGENT=claude ;;
  codex-in-podman.sh)    AGENT=codex ;;
  agy-in-podman.sh)      AGENT=agy ;;
  bash-in-podman.sh)     AGENT=bash ;;
  opencode-in-podman.sh) AGENT=opencode ;;
  pi-in-podman.sh)       AGENT=pi ;;
  kiro-in-podman.sh)     AGENT=kiro ;;
  harness-agent-in-podman.sh) AGENT=harness-agent ;;
  *)                     AGENT=claude ;;   # agent-in-podman.sh itself
esac
bridge_cli=1
firewall=0
firewall_proxy=0
no_firewall=0
no_network=0
no_network_default=0
harness_only=0
mount_auth=0
token_auth=0
inject_auth=0
history_window=0
isolated_state=0
git_readonly=0
declare -a writable_raw=()
memory_seed=""
allow_userns=0
runtime_flag=""
default_domains=0
no_default_domains_flag=0
nonessential_traffic=0
hostname_flag=""
default_proxy_log="${TMPDIR:-/tmp}/sandbox-proxy-${HARNESS_TASK_ID:-$$}.log"
proxy_log=""
no_proxy_log=0
declare -a ARGS=() allow_domains=()
allow_net_flag=""
want_agent=0
web_search=on
toolchain_names=""
# The host-side sandbox-connect-proxy: the credential relay and the host-http
# pipe (both started below), and the host-http spec check.
relay_bin="${HARNESS_SANDBOX_RELAY_BIN:-$sandbox_dir/../../bin/sandbox-connect-proxy}"
toolchain_config="${HARNESS_SANDBOX_TOOLCHAINS:-$sandbox_dir/toolchains.json}"
for a in "$@"; do
  if [ "$want_agent" = 1 ]; then AGENT="$a"; want_agent=0; continue; fi
  case "$a" in
    --sandbox-agent)    want_agent=1 ;;
    --sandbox-agent=*)  AGENT="${a#*=}" ;;
    --omit-harness-cli) bridge_cli=0 ;;
    --firewall)         firewall=1 ;;
    --firewall-proxy)   firewall_proxy=1 ;;
    --no-firewall)      no_firewall=1 ;;
    --no-network)       no_network=1 ;;
    --harness-only)     harness_only=1 ;;
    --no-network=default) no_network_default=1 ;;
    --no-network=*)     echo "[agent-in-podman] $a: --no-network takes no value but default" >&2; exit 2 ;;
    --proxy-log)        proxy_log="$default_proxy_log" ;;
    --proxy-log=*)      proxy_log="${a#*=}" ;;
    --no-proxy-log)     no_proxy_log=1 ;;
    --mount-auth)       mount_auth=1 ;;
    --token-auth)       token_auth=1 ;;
    --inject-auth)      inject_auth=1 ;;
    --no-web-search)    web_search=off ;;
    --history-window)   history_window=1 ;;
    --isolated-state)   isolated_state=1 ;;
    --git-readonly)     git_readonly=1 ;;
    --writable=?*)      writable_raw+=( "${a#*=}" ) ;;
    --writable|--writable=) echo "[agent-in-podman] --writable needs a value: --writable=src" >&2; exit 2 ;;
    --memory-seed=?*)
      [ -z "$memory_seed" ] || { echo "[agent-in-podman] --memory-seed may be given only once" >&2; exit 2; }
      memory_seed="${a#*=}" ;;
    --memory-seed|--memory-seed=)
      echo "[agent-in-podman] --memory-seed needs a value: --memory-seed=DIR" >&2; exit 2 ;;
    --allow-userns)     allow_userns=1 ;;
    --default-domains)  default_domains=1 ;;
    --no-default-domains) no_default_domains_flag=1 ;;
    --nonessential-traffic) nonessential_traffic=1 ;;
    --hostname=?*)
      if [ -n "$hostname_flag" ] && [ "$hostname_flag" != "${a#*=}" ]; then
        echo "[agent-in-podman] --hostname=$hostname_flag and $a contradict each other" >&2; exit 2
      fi
      hostname_flag="${a#*=}" ;;
    --hostname|--hostname=) echo "[agent-in-podman] --hostname needs a value: --hostname=sandbox-1" >&2; exit 2 ;;
    --allow-domain=?*)  IFS=, read -r -a _d <<<"${a#*=}"; allow_domains+=( "${_d[@]}" ) ;;
    --allow-domain|--allow-domain=) echo "[agent-in-podman] --allow-domain needs a value: --allow-domain=example.com" >&2; exit 2 ;;
    --allow-net=*[![:space:]]*) allow_net_flag="${allow_net_flag:+$allow_net_flag,}${a#*=}" ;;
    --allow-net|--allow-net=*) echo "[agent-in-podman] --allow-net needs a value: --allow-net=10.0.0.0/8" >&2; exit 2 ;;
    --toolchain=?*)     toolchain_names="${toolchain_names:+$toolchain_names,}${a#*=}" ;;
    --toolchain|--toolchain=) echo "[agent-in-podman] --toolchain needs a value: --toolchain=go" >&2; exit 2 ;;
    --runtime=?*)
      # Contradicting values are refused, not settled by order: a slot's
      # --agent-args and a task's --agent-arg both arrive here (see conflict()).
      if [ -n "$runtime_flag" ] && [ "$runtime_flag" != "${a#*=}" ]; then
        echo "[agent-in-podman] --runtime=$runtime_flag and $a contradict each other" >&2; exit 2
      fi
      runtime_flag="${a#*=}" ;;
    --runtime|--runtime=) echo "[agent-in-podman] --runtime needs a value: --runtime=gvisor" >&2; exit 2 ;;
    *)                  ARGS+=( "$a" ) ;;
  esac
done
[ "$want_agent" = 1 ] && { echo "[agent-in-podman] --sandbox-agent needs a value" >&2; exit 2; }
if [ "${#ARGS[@]}" -gt 0 ]; then set -- "${ARGS[@]}"; else set --; fi

# claude refuses `--permission-mode` BEFORE the `remote-control` verb ("is not
# carried over to the sessions Remote Control starts"), but the sandbox preset
# puts it first (agent_presets.py _SANDBOX_AGENT_ARGS). Move it behind the
# verb, where `claude remote-control --permission-mode <mode>` takes it.
# Other flags before the verb are left where they are.
if [ "$AGENT" = claude ]; then
  _rc_at=-1
  _n=0
  for _a in "$@"; do
    _n=$((_n + 1))
    [ "$_a" = remote-control ] && { _rc_at=$_n; break; }
  done
  if [ "$_rc_at" -gt 0 ]; then
    declare -a _before=() _moved=() _after=()
    _n=0 _skip=0
    for _a in "$@"; do
      _n=$((_n + 1))
      if [ "$_n" -gt "$_rc_at" ]; then _after+=( "$_a" ); continue; fi
      [ "$_n" = "$_rc_at" ] && continue
      if [ "$_skip" = 1 ]; then _moved+=( "$_a" ); _skip=0; continue; fi
      case "$_a" in
        --permission-mode)   _moved+=( "$_a" ); _skip=1 ;;
        --permission-mode=*) _moved+=( "$_a" ) ;;
        *)                   _before+=( "$_a" ) ;;
      esac
    done
    set -- "${_before[@]}" remote-control "${_moved[@]}" "${_after[@]}"
  fi
fi

# Explicit, read-only input for this task. Validate before creating per-run
# auth/history roots; a typo must not become an empty mount or vanish silently.
declare -a MEMORY=()
memory_mode=none
if [ -n "$memory_seed" ]; then
  memory_refuse() { echo "[agent-in-podman] --memory-seed: $1" >&2; exit 2; }
  [ -d "$memory_seed" ] || memory_refuse "not a directory: $memory_seed"
  memory_seed=$(readlink -f -- "$memory_seed")
  case "$memory_seed" in
    *:*|*$'\n'*) memory_refuse "directory path contains a colon or newline" ;;
  esac
  # The path comes from a task's --agent-arg, so whoever creates the task picks
  # it. The task's own worktree is mounted anyway; any other host directory
  # must lie under a root the slot's own environment names.
  memory_allowed=0
  IFS=: read -r -a memory_roots <<<"$(readlink -f -- "$PWD"):${HARNESS_SANDBOX_MEMORY_ROOTS:-}"
  for r in "${memory_roots[@]}"; do
    [ -n "$r" ] && [ -d "$r" ] || continue
    r=$(readlink -f -- "$r")
    case "$memory_seed" in "$r"|"${r%/}"/*) memory_allowed=1; break ;; esac
  done
  [ "$memory_allowed" = 1 ] ||
    memory_refuse "$memory_seed is outside this task's worktree and every root in HARNESS_SANDBOX_MEMORY_ROOTS (the runner slot's environment)"
  [ -f "$memory_seed/MEMORY.md" ] || [ -f "$memory_seed/_index.md" ] ||
    memory_refuse "directory needs MEMORY.md or _index.md: $memory_seed"
  MEMORY=( -v "$memory_seed:/run/harness-memory:ro" --env HARNESS_MEMORY_DIR=/run/harness-memory )
  memory_mode="seed:$memory_seed"
fi

# --writable: each entry resolved against the tree and checked before anything
# is created; the directories are made and mounted with the tree below.
declare -a WRITABLE=()
writable_shown=""
if [ "${#writable_raw[@]}" -gt 0 ]; then
  writable_refuse() { echo "[agent-in-podman] --writable: $1" >&2; exit 2; }
  wt_real=$(readlink -f -- "$WT")
  for raw in "${writable_raw[@]}"; do
    rest="$raw"
    while :; do
      entry="${rest%%,*}"
      [ -n "$entry" ] || writable_refuse "empty entry in '$raw'"
      case "$entry" in *:*|*$'\n'*) writable_refuse "'$entry' contains a colon or newline" ;; esac
      case "$entry" in /*) writable_refuse "'$entry' must be relative to the task's tree" ;; esac
      case "/$entry/" in */../*) writable_refuse "'$entry' contains '..'" ;; esac
      resolved=$(readlink -m -- "$wt_real/$entry")
      [ "$resolved" != "$wt_real" ] || writable_refuse "'$entry' names the whole tree; leave --writable out instead"
      case "$resolved" in "$wt_real"/*) ;; *) writable_refuse "'$entry' resolves outside the task's tree ($resolved)" ;; esac
      rel="${resolved#"$wt_real"/}"
      case "$rel" in .git|.git/*) writable_refuse "'$entry' is under .git; git directories follow --git-readonly" ;; esac
      [ ! -e "$resolved" ] || [ -d "$resolved" ] || writable_refuse "'$entry' is not a directory"
      seen=0
      for w in "${WRITABLE[@]}"; do [ "$w" = "$resolved" ] && seen=1; done
      if [ "$seen" = 0 ]; then
        WRITABLE+=( "$resolved" )
        writable_shown="${writable_shown:+$writable_shown,}$rel"
      fi
      [ "$rest" != "${rest#*,}" ] || break
      rest="${rest#*,}"
    done
  done
fi

# A contradictory pair is refused rather than settled by order: these flags
# arrive from a slot's recorded --agent-args AND a task's --agent-arg, and with
# last-wins the log line would be the only place saying which one lost.
conflict() { echo "[agent-in-podman] $1 and $2 contradict each other" >&2; exit 2; }
[ "$no_firewall" = 1 ] && [ "$firewall" = 1 ] && conflict --no-firewall --firewall
[ "$no_firewall" = 1 ] && [ "$firewall_proxy" = 1 ] && conflict --no-firewall --firewall-proxy
declare -a net_flags=()   # the flags given that name a mode with a network
[ "$firewall" = 1 ] && net_flags+=( --firewall )
[ "$firewall_proxy" = 1 ] && net_flags+=( --firewall-proxy )
[ "$no_firewall" = 1 ] && net_flags+=( --no-firewall )
[ "${#allow_domains[@]}" -gt 0 ] && net_flags+=( --allow-domain )
[ -n "$allow_net_flag" ] && net_flags+=( --allow-net )
[ "$default_domains" = 1 ] && net_flags+=( --default-domains )
if [ "$harness_only" = 1 ]; then
  [ "${#net_flags[@]}" -gt 0 ] && conflict --harness-only "${net_flags[0]}"
  [ "$bridge_cli" = 1 ] || conflict --harness-only --omit-harness-cli
  net_flags+=( --harness-only )
fi
if [ "${#net_flags[@]}" -gt 0 ]; then
  [ "$no_network" = 1 ] && conflict --no-network "${net_flags[0]}"
elif [ "$no_network_default" = 1 ]; then
  no_network=1
fi
[ "$no_proxy_log" = 1 ] && [ -n "$proxy_log" ] && conflict --no-proxy-log --proxy-log
[ "$token_auth" = 1 ] && [ "$mount_auth" = 1 ] && conflict --token-auth --mount-auth
[ "$inject_auth" = 1 ] && [ "$mount_auth" = 1 ] && conflict --inject-auth --mount-auth
[ "$inject_auth" = 1 ] && [ "$token_auth" = 1 ] && conflict --inject-auth --token-auth
[ "$default_domains" = 1 ] && [ "$no_default_domains_flag" = 1 ] && conflict --default-domains --no-default-domains

# The control-plane bridge needs a harness-cli to mount. The runner always puts
# one on PATH; a direct invocation may not, and the lookup used to run under
# set -e far below, ending the wrapper with exit 1 and no message.
hcli=""
if [ "$bridge_cli" = 1 ]; then
  hcli=$(command -v harness-cli 2>/dev/null || true)
  if [ -z "$hcli" ]; then
    echo "[agent-in-podman] no harness-cli on PATH to bridge into the container (the runner puts one there); pass --omit-harness-cli to run without the control plane" >&2
    exit 2
  fi
fi
fw_mode=proxy
if [ "$no_network" = 1 ]; then fw_mode=no-network
elif [ "$harness_only" = 1 ]; then fw_mode=harness-only
elif [ "$firewall_proxy" = 1 ]; then fw_mode=proxy
elif [ "$firewall" = 1 ]; then fw_mode=ip
elif [ "$no_firewall" = 1 ]; then fw_mode=none
fi
# Whether an egress allowlist applies in the container: not in an open network,
# and not where there is nothing to list (sealed).
fw_on=0
sealed=0
case "$fw_mode" in no-network|harness-only) sealed=1 ;; esac
case "$fw_mode" in proxy|ip) fw_on=1 ;; esac
if [ -n "$proxy_log" ] && [ "$fw_mode" != proxy ]; then
  echo "[agent-in-podman] --proxy-log ignored: there is no proxy in firewall=$fw_mode" >&2
  proxy_log=""
fi
if [ "$fw_mode" = proxy ] && [ "$no_proxy_log" != 1 ] && [ -z "$proxy_log" ]; then
  proxy_log="$default_proxy_log"
fi
# Toolchain domains (--toolchain) join the allowlist BEFORE the host-name loop,
# so they are validated and cleared exactly like --allow-domain's. The resolver
# validates them too; this call only reads JSON and runs no probe.
if [ -n "$toolchain_names" ]; then
  tc_domains=$(python3 "$sandbox_dir/toolchain.py" --config "$toolchain_config" \
    --name "$toolchain_names" --domains) || exit 2
  if [ -n "$tc_domains" ] && [ "$sealed" != 1 ]; then
    IFS=, read -r -a _tc <<<"$tc_domains"
    allow_domains+=( "${_tc[@]}" )
  fi
fi
# An allowlist entry is a host name, or "*." and a host name for every host
# under it, optionally with the one port it may be reached on ("host:port"; a
# bare host means 443). The proxy firewall honours both (cmd/sandbox-connect-proxy);
# the ip firewall resolves names to addresses, so it can enforce neither a port
# (its allowlist is address-only) nor "*." (there is no name to resolve): both
# are refused under --firewall rather than silently widened or narrowed.
# $1 = entry, $2 = the flag or env var to name in the message.
check_allow_entry() {
  local d="$1" what="$2" host="$1" port="" has_port=0
  [[ "$d" == *:* ]] && { host="${d%:*}"; port="${d##*:}"; has_port=1; }
  if [[ "$host" == '*.'* ]]; then
    host="${host#\*.}"
    if [ "$fw_mode" = ip ]; then
      echo "[agent-in-podman] $what: '$d' names every host under ${host}, which --firewall cannot enforce (it resolves names to addresses); use the default --firewall-proxy, or name each host" >&2
      return 1
    fi
  fi
  [[ "$host" =~ ^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$ ]] ||
    { echo "[agent-in-podman] $what: '$d' is not a host, *.host or either with :port" >&2; return 1; }
  if [ "$has_port" = 1 ]; then
    if [[ ! "$port" =~ ^[0-9]{1,5}$ ]] || [ "$((10#$port))" -lt 1 ] || [ "$((10#$port))" -gt 65535 ]; then
      echo "[agent-in-podman] $what: '$d' has no port 1-65535" >&2; return 1
    fi
    if [ "$fw_mode" = ip ]; then
      echo "[agent-in-podman] $what: '$d' names a port, which --firewall cannot enforce (its ip allowlist is address-only); use the default --firewall-proxy, or name the host without a port" >&2
      return 1
    fi
  fi
  return 0
}
# The list lands in an env var both firewall scripts split on commas and
# whitespace, and in dig's argv.
for d in "${allow_domains[@]}"; do
  check_allow_entry "$d" "--allow-domain" || exit 2
done
if [ "${#allow_domains[@]}" -gt 0 ] && [ "$fw_mode" = none ]; then
  echo "[agent-in-podman] --allow-domain ignored: --no-firewall allows every host" >&2
  allow_domains=()
fi
# The networks an allowed host may resolve into (--allow-net, and the slot's
# SANDBOX_PROXY_ALLOW_NET). The grammar is the proxy binary's (allow-net-spec),
# not restated here; the timeout is for a binary from before it, which would
# start serving instead. $1 = value, $2 = the flag or env var to name.
allow_net_spec=""
add_allow_net() {
  local out rc=0
  [[ "$1" =~ [^[:space:]] ]] || return 0
  [ -x "$relay_bin" ] || { echo "[agent-in-podman] $2: no host binary at $relay_bin to check it with (make helpers)" >&2; exit 2; }
  out=$(timeout 5 "$relay_bin" allow-net-spec "$1" 2>&1 </dev/null) || rc=$?
  if [ "$rc" = 2 ] && [[ "$out" == "allow-net-spec: "* ]]; then
    echo "[agent-in-podman] $2: ${out#allow-net-spec: }" >&2; exit 2
  elif [ "$rc" != 0 ]; then
    echo "[agent-in-podman] $2: $relay_bin does not know allow-net-spec (exit $rc): built before this feature? (make helpers)" >&2; exit 2
  fi
  allow_net_spec="${allow_net_spec:+$allow_net_spec,}$out"
}
add_allow_net "$allow_net_flag" --allow-net
if [ "$fw_on" = 1 ]; then
  add_allow_net "${SANDBOX_PROXY_ALLOW_NET:-}" SANDBOX_PROXY_ALLOW_NET
elif [ -n "$allow_net_flag" ]; then
  echo "[agent-in-podman] --allow-net ignored: --no-firewall allows every address" >&2
  allow_net_spec=""
fi
if [ "$fw_mode" = none ]; then
  [ "$default_domains" = 1 ] && echo "[agent-in-podman] --default-domains ignored: --no-firewall allows every host" >&2
  [ "$no_default_domains_flag" = 1 ] && echo "[agent-in-podman] --no-default-domains ignored: --no-firewall allows every host" >&2
  default_domains=0
fi

# OCI runtime (--runtime). Decided before anything is created on the host, so a
# refusal leaves nothing behind. PODMAN_GLOBAL holds podman's GLOBAL flags (they
# go before `run`); SCOPE, when set, is the command podman is exec'd under.
runtime="${runtime_flag:-runc}"
# Where the credential injector listens, as the agent is pointed at it: the
# container's loopback, or the tap address under firecracker (set below).
inject_host=127.0.0.1
runsc_bin=""
# From systemd 254 systemd-run expands ${NAME} in the command it runs, a
# scope's included (measured on 262: an argument `${X}` arrived empty), so a
# command it starts for us would be rewritten with the host's environment.
# Older systemd-run has no such option and refuses it. Asked only where a scope
# is made, so a plain runc start runs no systemd-run.
sd_no_expand_flag() {
  local v
  v=$(systemd-run --version 2>/dev/null | sed -n '1s/^systemd \([0-9][0-9]*\).*/\1/p')
  if [ -n "$v" ] && [ "$v" -ge 254 ]; then echo --expand-environment=no; fi
}
mem_limit="${HARNESS_SANDBOX_MEMORY:-3g}"   # see "Container memory bound" below
mem_note=""
declare -a PODMAN_GLOBAL=() SCOPE=()
# A zero size is no bound under runc and a kill at start under gVisor
# (MemoryMax=0), so it is refused with the rest: "none" says "unbounded".
if [ "$mem_limit" != none ] &&
   { [[ ! "$mem_limit" =~ ^[0-9]+[bkmgBKMG]?$ ]] || [[ "$mem_limit" =~ ^0+[bkmgBKMG]?$ ]]; }; then
  echo "[agent-in-podman] HARNESS_SANDBOX_MEMORY=$mem_limit: not a size above zero (want e.g. 3g, 512m, or none)" >&2
  exit 2
fi
# CPU and process limits (the runner's env; unset or "none" = no limit of ours).
cpu_limit="${HARNESS_SANDBOX_CPUS:-}"
[ "$cpu_limit" = none ] && cpu_limit=""
cpu_quota="" cpu_jobs=""
if [ -n "$cpu_limit" ]; then
  cpu_pct=""
  if [[ "$cpu_limit" =~ ^([0-9]+(\.[0-9]+)?|\.[0-9]+)$ ]]; then
    cpu_pct=$(awk -v c="$cpu_limit" 'BEGIN { printf "%d", c * 100 + 0.5 }')
  fi
  if [ -z "$cpu_pct" ] || [ "$cpu_pct" -lt 1 ]; then
    echo "[agent-in-podman] HARNESS_SANDBOX_CPUS=$cpu_limit: not a number of CPUs of 0.01 or more (want e.g. 2, 1.5, or none)" >&2
    exit 2
  fi
  cpu_quota="${cpu_pct}%"
  # The limit as a whole number of CPUs, rounded up, for the build tools.
  cpu_jobs=$(( (cpu_pct + 99) / 100 ))
fi
pids_limit="${HARNESS_SANDBOX_PIDS:-}"
[ "$pids_limit" = none ] && pids_limit=""
if [ -n "$pids_limit" ] && { [[ ! "$pids_limit" =~ ^[0-9]+$ ]] || [[ "$pids_limit" =~ ^0+$ ]]; }; then
  echo "[agent-in-podman] HARNESS_SANDBOX_PIDS=$pids_limit: not a whole number above zero (want e.g. 512, or none)" >&2
  exit 2
fi
pids_shown="$pids_limit"
case "$runtime" in
  runc) ;;
  gvisor)
    if [ "$fw_mode" = ip ]; then
      echo "[agent-in-podman] --runtime=gvisor: --firewall needs ipset, which gVisor does not have; use the proxy (the default) or --no-firewall" >&2
      exit 2
    fi
    runsc_bin="${HARNESS_SANDBOX_RUNSC:-$(command -v runsc 2>/dev/null || true)}"
    [ -n "$runsc_bin" ] && runsc_bin=$(readlink -f -- "$runsc_bin" 2>/dev/null || true)
    if [ -z "$runsc_bin" ] || [ ! -x "$runsc_bin" ]; then
      if [ -n "${HARNESS_SANDBOX_RUNSC:-}" ]; then
        echo "[agent-in-podman] --runtime=gvisor: HARNESS_SANDBOX_RUNSC=$HARNESS_SANDBOX_RUNSC (the runner's env) is not an executable runsc" >&2
      else
        echo "[agent-in-podman] --runtime=gvisor: no runsc on PATH (or set HARNESS_SANDBOX_RUNSC in the runner's env)" >&2
      fi
      exit 2
    fi
    # ignore-cgroups: rootless runsc otherwise fails creating its cgroup through
    # systemd ("interactive authentication required"). net-raw: gVisor's
    # iptables tables exist only with it, and the firewall needs them; the agent
    # itself never holds CAP_NET_RAW (gosu drops to the keep-id uid).
    PODMAN_GLOBAL=( --runtime "$runsc_bin" --runtime-flag ignore-cgroups )
    case "$fw_mode" in proxy|harness-only) PODMAN_GLOBAL+=( --runtime-flag net-raw ) ;; esac
    # Memory: gVisor ignores --memory (with ignore-cgroups nothing places the
    # sandbox in the container cgroup; measured: 1.5 GiB allocated under a 512m
    # limit). So podman is exec'd inside a systemd user scope carrying the bound.
    # Exceeding it kills the scope's podman, conmon, sentry and gofer: the whole
    # session ends, where runc kills only the largest process inside. The
    # sentry's own memory counts against the bound too.
    #   --cgroup-manager=cgroupfs: with the systemd manager podman puts conmon
    #     (and so the sentry) in a scope of its own, outside this bound.
    #   BindsTo/After the runner's unit: the scope takes podman out of the unit's
    #     cgroup, so a runner restart would otherwise leave the sandbox running
    #     with no reaper. Bound, it stops with the unit, as a runc task does.
    #     Measured: stopping the unit left no container and no sentry.
    # Processes: the agent's run inside the sentry, so no host limit counts them.
    if [ -n "$pids_limit" ]; then
      echo "[agent-in-podman] warning: HARNESS_SANDBOX_PIDS=$pids_limit has no effect under --runtime=gvisor (its processes are not host tasks); the memory bound is what stops a runaway fork" >&2
      pids_shown="$pids_limit(ignored)"
    fi
    declare -a scope_props=()
    if [ -n "$mem_limit" ] && [ "$mem_limit" != none ]; then
      mem_systemd=$(printf %s "$mem_limit" | sed 's/[bB]$//; s/k$/K/; s/m$/M/; s/g$/G/')
      # The probe creates a scope with the same bound and reads memory.max back
      # from inside it: a user manager without the memory controller delegated
      # accepts MemoryMax= and enforces nothing, which must not pass as a bound.
      mem_max=$(systemd-run --user --scope --quiet --collect -p "MemoryMax=$mem_systemd" -p MemorySwapMax=0 \
        sh -c 'cat "/sys/fs/cgroup$(sed -n "s/^0:://p" /proc/self/cgroup)/memory.max"') || mem_max=""
      if [[ ! "$mem_max" =~ ^[0-9]+$ ]]; then
        echo "[agent-in-podman] --runtime=gvisor bounds memory with a systemd user scope and could not create one that enforces it (memory.max read '$mem_max'); set HARNESS_SANDBOX_MEMORY=none to start without a bound" >&2
        exit 2
      fi
      scope_props+=( -p "MemoryMax=$mem_systemd" -p MemorySwapMax=0 )
    fi
    # CPU: the sentry runs every process of the sandbox, so a quota on the scope
    # bounds them all. Probed like memory: a manager without the cpu controller
    # delegated would accept CPUQuota= and enforce nothing.
    if [ -n "$cpu_quota" ]; then
      cpu_max=$(systemd-run --user --scope --quiet --collect -p "CPUQuota=$cpu_quota" \
        sh -c 'cat "/sys/fs/cgroup$(sed -n "s/^0:://p" /proc/self/cgroup)/cpu.max"') || cpu_max=""
      if [[ ! "$cpu_max" =~ ^[0-9]+\ [0-9]+$ ]]; then
        echo "[agent-in-podman] --runtime=gvisor bounds CPU with a systemd user scope and could not create one that enforces it (cpu.max read '$cpu_max'); unset HARNESS_SANDBOX_CPUS to start without a bound" >&2
        exit 2
      fi
      scope_props+=( -p "CPUQuota=$cpu_quota" )
    fi
    if [ "${#scope_props[@]}" -gt 0 ]; then
      scope_unit=$(sed -n 's|^0::.*/\([^/]*\.service\)$|\1|p' /proc/self/cgroup)
      SCOPE=( systemd-run --user --scope --quiet --collect "${scope_props[@]}" )
      # The agent's own argv is part of this command (sd_no_expand_flag).
      SCOPE+=( $(sd_no_expand_flag) )
      if [ -n "$scope_unit" ]; then SCOPE+=( -p "BindsTo=$scope_unit" -p "After=$scope_unit" ); fi
      SCOPE+=( -- )
      PODMAN_GLOBAL=( --cgroup-manager=cgroupfs "${PODMAN_GLOBAL[@]}" )
      mem_note="(scope) bind=${scope_unit:-none}"
    fi
    ;;
  firecracker)
    # A Firecracker microVM per task (sandbox-vm, cmd/sandbox-vm), stage 1:
    # the bash agent only. docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md.
    fc_refuse() { echo "[agent-in-podman] --runtime=firecracker: $1" >&2; exit 2; }
    # The guest's side of the tap, where the proxy and the injector listen
    # (cmd/sandbox-vm/netns.go tapHost; TestWrapperTapHostMatches pins them).
    fc_tap_host=169.254.200.1
    [ -z "$hostname_flag" ] || fc_refuse "--hostname is not supported (the guest names itself)"
    case "$AGENT" in
      bash|claude|pi|opencode) ;;
      *) fc_refuse "only bash, claude, pi and opencode run under it yet, not $AGENT" ;;
    esac
    inject_host="$fc_tap_host"
    [ "$mount_auth" = 1 ] && fc_refuse "--mount-auth is not supported yet"
    [ "$token_auth" = 1 ] && fc_refuse "--token-auth is not supported yet"
    [ "$history_window" = 1 ] && fc_refuse "--history-window is not supported yet"
    [ -n "$memory_seed" ] && fc_refuse "--memory-seed is not supported yet"
    [ -n "$toolchain_names" ] && fc_refuse "--toolchain is not supported yet"
    [ -n "${HARNESS_SANDBOX_HOST_HTTP:-}" ] && fc_refuse "HARNESS_SANDBOX_HOST_HTTP is not supported yet"
    [ "$fw_mode" = ip ] && fc_refuse "--firewall: egress is filtered outside the guest, through the proxy only"
    [ "$fw_mode" = none ] && fc_refuse "--no-firewall: egress is filtered outside the guest, through the proxy only"
    [ "$sealed" = 1 ] && fc_refuse "--$fw_mode is not supported yet"
    [ "$mem_limit" = none ] && fc_refuse "HARNESS_SANDBOX_MEMORY=none: a VM needs a memory size"
    case "$mem_limit" in
      *[gG]) fc_mem_mib=$(( ${mem_limit%?} * 1024 )) ;;
      *[mM]) fc_mem_mib=${mem_limit%?} ;;
      *[kK]) fc_mem_mib=$(( ${mem_limit%?} / 1024 )) ;;
      *[bB]) fc_mem_mib=$(( ${mem_limit%?} / 1048576 )) ;;
      *)     fc_mem_mib=$(( mem_limit / 1048576 )) ;;
    esac
    [ "$fc_mem_mib" -ge 128 ] || fc_refuse "HARNESS_SANDBOX_MEMORY=$mem_limit: a VM needs at least 128m"
    fc_vcpus="${cpu_jobs:-2}"
    if [ -n "$pids_limit" ]; then
      echo "[agent-in-podman] warning: HARNESS_SANDBOX_PIDS=$pids_limit has no effect under --runtime=firecracker (stage 1); the VM's memory bounds a runaway fork" >&2
      pids_shown="$pids_limit(ignored)"
    fi
    fc_kvm="${HARNESS_SANDBOX_KVM:-/dev/kvm}"
    [ -r "$fc_kvm" ] && [ -w "$fc_kvm" ] || fc_refuse "no usable $fc_kvm (it must be readable and writable by this user)"
    fc_bin="${HARNESS_SANDBOX_FIRECRACKER:-$(command -v firecracker 2>/dev/null || true)}"
    [ -n "$fc_bin" ] && [ -x "$fc_bin" ] ||
      fc_refuse "no firecracker binary (set HARNESS_SANDBOX_FIRECRACKER in the runner's env, or put firecracker on PATH; scripts/sandbox/firecracker-setup.sh installs it)"
    fc_kernel="${HARNESS_SANDBOX_FC_KERNEL:-}"
    [ -n "$fc_kernel" ] && [ -f "$fc_kernel" ] && [ -r "$fc_kernel" ] ||
      fc_refuse "HARNESS_SANDBOX_FC_KERNEL (the guest kernel, in the runner's env) is required and must be a readable file; scripts/sandbox/firecracker-setup.sh installs one"
    for t in pasta nft unshare nsenter mkfs.ext4 debugfs e2fsck ip; do
      command -v "$t" >/dev/null 2>&1 || fc_refuse "$t is not on PATH"
    done
    vm_bin="${HARNESS_SANDBOX_VM_BIN:-$sandbox_dir/../../bin/sandbox-vm}"
    vm_init="${HARNESS_SANDBOX_VM_INIT:-$sandbox_dir/../../bin/sandbox-vm-init}"
    for b in "$vm_bin" "$vm_init" "$relay_bin"; do
      [ -x "$b" ] || fc_refuse "$b is missing (make build)"
    done
    # The live sync's period (stage 3, spec D27): seconds, 0 = at the end only.
    fc_sync="${HARNESS_SANDBOX_FC_SYNC_INTERVAL:-5}"
    [[ "$fc_sync" =~ ^[0-9]+$ ]] && [ "$fc_sync" -le 3600 ] ||
      fc_refuse "HARNESS_SANDBOX_FC_SYNC_INTERVAL=$fc_sync: want a whole number of seconds, 0-3600 (0 = sync at the end only)"
    fc_sync=$((10#$fc_sync))
    fc_summary=" vcpus=$fc_vcpus worktree=copy sync=$([ "$fc_sync" = 0 ] && echo end || echo "${fc_sync}s")"
    ;;
  *)
    echo "[agent-in-podman] --runtime: unknown '$runtime' (want: runc|gvisor|firecracker)" >&2
    exit 2
    ;;
esac

# What the bridged harness-cli dials, split into the fields the firewall
# carve-out and the loopback forward below need. That is the harness server
# (HARNESS_SERVER_CID), except under a runner that listens: the runner gives its
# agents HARNESS_PROXY_VIA_RUNNER, its own port on this host's loopback, and
# harness-cli dials that and is relayed to the server (cli/client.go
# DialPeerConn), so the server's address is never dialed from in here. Not under
# firecracker, whose VM forward still knows the server only.
# Format is objproto ConnectionID.String(): "<transport>:<host>:<port>-<id>" (the
# id may be a literal "*"). Both firewall modes used to pass only the IP and
# allow the whole host: measured 2026-08-18 from inside a --firewall-proxy
# container, every port on the server machine was reachable, its sshd included.
# The server is an ordinary LAN box, not a single-purpose appliance, so the
# carve-out has to name the one port harness-cli actually dials.
via=""
if [ "$runtime" != firecracker ]; then via="${HARNESS_PROXY_VIA_RUNNER:-}"; fi
dial_what="the harness server"
[ -n "$via" ] && dial_what="the runner's proxy port (HARNESS_PROXY_VIA_RUNNER)"
cid="${via:-${HARNESS_SERVER_CID:-}}"
server_hostport="${cid#*:}"; server_hostport="${server_hostport%-*}"
server_ip="${server_hostport%:*}"
server_port="${server_hostport##*:}"
case "${cid%%:*}" in udp) server_proto=udp ;; *) server_proto=tcp ;; esac
# An unparsable port means NO carve-out (the firewall scripts warn and skip) and
# no forward: losing the control plane is the fail-closed outcome, re-opening
# the host is not.
[[ "$server_port" =~ ^[0-9]+$ ]] || server_port=""
if [ "$harness_only" = 1 ]; then
  [ -n "$server_port" ] || {
    echo "[agent-in-podman] --harness-only: no harness server to open (HARNESS_SERVER_CID is unset or names no port)" >&2
    exit 2
  }
  # An entrypoint from before this mode applies no firewall for it at all.
  [ "$(podman image inspect "$IMAGE" --format '{{index .Config.Labels "harness.sandbox.harness-only"}}' 2>/dev/null)" = 1 ] || {
    echo "[agent-in-podman] --harness-only: image $IMAGE predates it (no harness.sandbox.harness-only label); rebuild it: scripts/sandbox/build.sh" >&2
    exit 2
  }
fi

# Host HTTP services (HARNESS_SANDBOX_HOST_HTTP, the runner's env): an HTTP
# service on the host's loopback, reached in the container at the same
# 127.0.0.1:PORT through a listener in the proxy and a byte pipe on the host
# (sandbox-connect-proxy host-pipe), joined by a unix socket. Validated here,
# before anything is created; started just before podman. The grammar is the
# binary's (host-http-spec), not restated here. See
# docs/superpowers/specs/2026-12-04-sandbox-host-http-design.md.
host_http_spec=""
declare -a host_http_ports=()
if [ "$sealed" != 1 ] && [[ "${HARNESS_SANDBOX_HOST_HTTP:-}" =~ [^[:space:]] ]]; then
  hh_refuse() { echo "[agent-in-podman] HARNESS_SANDBOX_HOST_HTTP: $1" >&2; exit 2; }
  [ "$fw_mode" = proxy ] ||
    hh_refuse "its listener lives in the egress proxy, and firewall=$fw_mode has none; use the proxy mode (the default)"
  [ -x "$relay_bin" ] || hh_refuse "no host binary at $relay_bin (make build)"
  # Exit 2 + "host-http-spec: " is the grammar's refusal. Anything else is a
  # binary from before this subcommand: it falls through to the proxy and
  # serves forever, hence the timeout.
  hh_rc=0
  hh_out=$(timeout 5 "$relay_bin" host-http-spec "$HARNESS_SANDBOX_HOST_HTTP" 2>&1) || hh_rc=$?
  if [ "$hh_rc" = 2 ] && [[ "$hh_out" == "host-http-spec: "* ]]; then
    hh_refuse "${hh_out#host-http-spec: }"
  elif [ "$hh_rc" != 0 ]; then
    hh_refuse "$relay_bin does not know host-http-spec (exit $hh_rc): built before this feature? (make build)"
  fi
  # The image's entrypoint is what closes /run/harness-host-http to the agent;
  # one built before this feature leaves the sockets open to it, a raw pipe
  # past the prefixes. Refused, not worked around.
  [ "$(podman image inspect "$IMAGE" --format '{{index .Config.Labels "harness.sandbox.host-http"}}' 2>/dev/null)" = 1 ] ||
    hh_refuse "image $IMAGE predates this feature (no harness.sandbox.host-http label); rebuild it: scripts/sandbox/build.sh"
  host_http_spec=${hh_out%%$'\n'*}
  read -r -a host_http_ports <<<"${hh_out#*$'\n'}"
  for p in "${host_http_ports[@]}"; do
    case "$p" in
      18080) hh_refuse "port $p is the one the egress proxy listens on inside the container" ;;
      18081) hh_refuse "port $p is the one the credential injector listens on inside the container" ;;
    esac
    case "$server_ip" in
      127.*|localhost|'[::1]')
        [ "$p" = "$server_port" ] && hh_refuse "port $p is $dial_what, on the host's loopback" ;;
    esac
  done
fi

# Run archive (HARNESS_SANDBOX_RUN_ARCHIVE, the runner's env): one directory
# per run under it, never mounted into the container, made just before the
# host pipe and filled by the reaper once the container is gone (run.txt, the
# isolated state's state.tar, log copies) and by the host pipe while it runs
# (host-http/, the traffic record). Validated here, before anything is made.
# See docs/superpowers/specs/2026-12-04-sandbox-isolated-state-design.md.
# A host path from the runner's env must be absolute and outside the task
# worktree: a relative one resolves against the worktree, which the container
# mounts read-write, so the agent could rewrite its own record or the next
# run's seed.
host_path_ok() {
  case "$1" in /*) ;; *) return 1 ;; esac
  case "$(readlink -m -- "$1")/" in "$(readlink -f -- "$WT")"/*) return 1 ;; esac
}
run_archive="${HARNESS_SANDBOX_RUN_ARCHIVE:-}"
if [ -n "$run_archive" ]; then
  if ! host_path_ok "$run_archive"; then
    echo "[agent-in-podman] HARNESS_SANDBOX_RUN_ARCHIVE: $run_archive must be an absolute path outside the task worktree" >&2
    exit 2
  fi
  if ! mkdir -p -- "$run_archive" || [ ! -d "$run_archive" ] || [ ! -w "$run_archive" ]; then
    echo "[agent-in-podman] HARNESS_SANDBOX_RUN_ARCHIVE: cannot write $run_archive" >&2
    exit 2
  fi
fi

# --- agent table -------------------------------------------------------------
# The ONE place per-agent differences live.
#
#   A_HOST_BIN       host path bridged in (readlink -f'd below); "" = image only.
#                    What goes along with it is scripts/agent_binaries.py's to say
#   A_CONTAINER_BIN  where the agent is exposed inside the container
#   A_IMAGE_BIN      1 = the agent is a program of the image itself (bash); no host bin
#   A_CONFIG_MOUNTS  host paths bind-mounted at IDENTICAL paths in mount auth
#   A_RO_MOUNTS      host paths bind-mounted read-only at IDENTICAL paths on
#                    every run: an agent that is a package directory, not one file
#   A_TOKEN_FILE     revocable-token file; "" = this agent has no token auth
#   A_TOKEN_ENV      env var the token is handed to podman as
#   A_ALWAYS_ENV     NAME=VALUE passed on every run
#   A_FW_ENV         NAME=VALUE passed only when a firewall mode is on
#   A_NONESSENTIAL_ENV  the A_FW_ENV entry --nonessential-traffic leaves out;
#                    "" = no such switch, the flag exits 2
#   A_DOMAINS        comma-separated egress domains this agent needs
#   A_HOME           HOME inside the container when NOT using token auth
#   A_EPHEMERAL_HOME HOME under token auth (the image's own writable home)
# --history-window fields; every path is relative to the agent's home:
#   A_HISTORY        dir = bind the host's per-cwd directory; sync = codex's
#                    hardlink-synced sessions dir (history_window.py); "" = no
#                    window, the flag exits 2
#   A_HISTORY_STORE  where the agent keeps conversations
#   history_name     function: the per-cwd directory name under the store
#   A_HISTORY_NAME_MAX  longest name the wrapper can compute (claude hashes
#                    longer ones in a way not documented); 0 = no limit
#   A_HISTORY_ROOTS  config dirs replaced by empty per-run ones
#   A_HISTORY_ROOT_FILES  config files replaced by per-run ones holding {}
#   A_CRED_FILES     credential files mounted singly rw (not under token auth)
#   A_RO_CONFIG      config files mounted singly ro, when the host has them
#   A_RO_DIRS        dirs mounted ro when the host has them: helper binaries
#                    the agent installed for itself, neither history nor config
#   A_SHARED_DIRS    host dirs mounted rw because the host and the container
#                    must see the same one (codex's writer locks)
#   A_HISTORY_SEED   1 = the ephemeral config needs the launcher's first-run
#                    seeding, as under token auth
# --runtime=gvisor field:
#   A_STATE_LOCKS    1 = the agent's processes guard its state files with file
#                    locks (SQLite databases, codex's writer locks). gVisor keeps
#                    a container's locks to itself, so sharing that state with
#                    the host is refused there
# --isolated-state field:
#   A_RESUME_ARGS    arguments that resume an earlier session, matched exactly
#                    or as ARG=VALUE; refused under --isolated-state, where
#                    there is none. The preset's resume templates plus the
#                    agent's own short forms (its --help, 2026-12-04).
# --inject-auth fields (an agent with them injects by default):
#   A_INJECT         the injection's name for this agent; "" = no injection
#   A_INJECT_VIA     key = inject_auth.py reads a static credential and the
#                    proxy holds it; relay = the credential stays on the host,
#                    in a file the agent itself keeps refreshing, and a host
#                    relay (`sandbox-connect-proxy relay --kind $A_INJECT`)
#                    reads it per request
#   A_INJECT_CONFIG  key: the config file, relative to the agent's home, that
#                    inject_auth.py generates and the container gets read-only
#                    in place of the credential file
#   A_INJECT_UPSTREAM, A_INJECT_CREDS  relay: the https origin it forwards to,
#                    and the credential file relative to the agent's home
#   A_INJECT_ENV     NAME=VALUE pointing the agent at the injector
#   A_INJECT_COPY    host config files the per-run root gets a COPY of (rw,
#                    discarded), without --history-window
#   A_INJECT_RO      host config files and dirs mounted read-only into the
#                    per-run root, without --history-window
#   A_INJECT_SYNC    "<copied file>:<key>,<key>": keys of an A_INJECT_COPY file
#                    the reaper carries back to the host file while the
#                    container runs (config_sync.py)
# --runtime=firecracker field (its state is a copy, never a mount):
#   A_COPY           paths relative to the home copied in where podman's
#                    default would mount A_CONFIG_MOUNTS: the configuration
#                    without the session store (spec D24); agents that inject
#                    take their injection lists instead
declare -a A_CONFIG_MOUNTS=() A_ALWAYS_ENV=() A_FW_ENV=() A_RO_MOUNTS=() A_COPY=()
declare -a A_HISTORY_ROOTS=() A_HISTORY_ROOT_FILES=() A_CRED_FILES=() A_RO_CONFIG=() A_RO_DIRS=() A_SHARED_DIRS=()
declare -a A_INJECT_ENV=() A_INJECT_COPY=() A_INJECT_RO=() A_INJECT_SYNC=() A_RESUME_ARGS=()
A_EPHEMERAL_HOME=""
A_NONESSENTIAL_ENV=""
A_STATE_LOCKS=""
A_INJECT=""
A_INJECT_VIA=""
A_INJECT_CONFIG=""
A_INJECT_UPSTREAM=""
A_INJECT_CREDS=""
# The injector's loopback port in the container; the proxy and entrypoint.sh
# default to it too, and the wrapper passes it to both.
inject_port=18081
A_HISTORY=""
A_HISTORY_STORE=""
A_HISTORY_NAME_MAX=0
A_HISTORY_SEED=0
case "$AGENT" in
  claude)
    A_HOST_BIN="$HOME_DIR/.local/bin/claude"
    A_CONTAINER_BIN=/usr/local/bin/claude
    A_IMAGE_BIN=0
    A_CONFIG_MOUNTS=( "$HOME_DIR/.claude" "$HOME_DIR/.claude.json" )
    A_TOKEN_FILE="${HARNESS_SANDBOX_CLAUDE_TOKEN_FILE:-$harness_config_dir/sandbox-claude-token}"
    A_TOKEN_ENV=CLAUDE_CODE_OAUTH_TOKEN
    A_ALWAYS_ENV=( DISABLE_AUTOUPDATER=1 )
    # Only under a firewall: disabling non-essential egress (telemetry ->
    # datadog, statsig feature-flags, error reporting) is what keeps a
    # fail-closed allowlist from having to include those CDNs. Verified A/B.
    # It also turns off Remote Control, hence --nonessential-traffic.
    A_FW_ENV=( CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 )
    A_NONESSENTIAL_ENV=CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1
    # statsig.com and sentry.io carry their "*." twins: the list dates from when
    # every entry covered its subdomains, and error reporting goes to a host
    # under sentry.io (o<id>.ingest.<region>.sentry.io), not to sentry.io itself.
    A_DOMAINS="api.anthropic.com,platform.claude.com,console.anthropic.com,statsig.anthropic.com,statsig.com,*.statsig.com,sentry.io,*.sentry.io"
    A_RESUME_ARGS=( --continue -c --resume -r )
    A_HOME="$HOME_DIR"
    A_EPHEMERAL_HOME=/home/node
    # projects/<enc>: every byte that is not an ASCII letter or digit becomes
    # '-' (runner/streamagent/claude_transcript.go reads the same name).
    A_HISTORY=dir
    A_HISTORY_STORE=.claude/projects
    history_name() { printf %s "$1" | LC_ALL=C sed 's/[^A-Za-z0-9]/-/g'; }
    A_HISTORY_NAME_MAX=200
    A_HISTORY_ROOTS=( .claude )
    A_HISTORY_ROOT_FILES=( .claude.json )
    A_CRED_FILES=( .claude/.credentials.json )
    A_HISTORY_SEED=1
    # Injection through the host relay: claude's credential is an 8-hour access
    # token the host's claude refreshes in .credentials.json, so no copy taken
    # at start would last. The agent gets a placeholder OAuth token and this
    # base URL (measured 2026-10-29, claude 2.1.312: one-shot and interactive
    # sent everything there, no other host contacted). The per-run root gets a
    # copy of the host's config files and its instructions, skills, hooks and
    # plugins read-only, so a sandboxed claude behaves as under mount auth and
    # cannot change what the host's claude loads.
    A_INJECT=claude
    A_INJECT_VIA=relay
    A_INJECT_UPSTREAM=https://api.anthropic.com
    A_INJECT_CREDS=.claude/.credentials.json
    A_INJECT_ENV=( "ANTHROPIC_BASE_URL=http://$inject_host:$inject_port" CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-sandbox-placeholder )
    A_INJECT_COPY=( .claude.json .claude/settings.json )
    A_INJECT_RO=( .claude/CLAUDE.md .claude/skills .claude/agents .claude/commands .claude/hooks .claude/plugins )
    # What /model and /effort save as the default (measured: nothing else
    # changed); on the host that takes effect at once, so it is carried back.
    A_INJECT_SYNC=( .claude/settings.json:model,modelSettings )
    ;;
  codex)
    # A directory of its own: codex's helpers are mounted beside it.
    A_HOST_BIN="$HOME_DIR/.local/bin/codex"
    A_CONTAINER_BIN=/opt/harness-codex-bin/codex
    A_IMAGE_BIN=0
    A_CONFIG_MOUNTS=( "$HOME_DIR/.codex" )
    A_STATE_LOCKS=1
    A_TOKEN_FILE=""
    A_TOKEN_ENV=""
    # MEASURED 2026-08-18 by running codex under --firewall-proxy with this
    # list empty and reading the proxy's 403s: every call it made
    # (backend-api/codex/responses over wss, .../models, .../ps/mcp) is under
    # chatgpt.com, which suffix-matching covers. NOT included because this run
    # never exercised them: auth.openai.com / api.openai.com (token refresh and
    # API-key auth). If one is needed the proxy will refuse it BY NAME, which is
    # how this list was built in the first place — extend it then, don't guess.
    A_DOMAINS="chatgpt.com"
    A_RESUME_ARGS=( resume fork )
    A_HOME="$HOME_DIR"
    # Rollouts are partitioned by DATE with the cwd only in their first line,
    # so there is no per-cwd directory to bind: see "History window" below.
    # The writer locks are the host's because a host `codex resume` and this
    # container may append to the same (hardlinked) rollout; only one lock dir
    # serialises them (rollout/src/writer_lock.rs, flock).
    A_HISTORY=sync
    A_HISTORY_STORE=.codex/sessions
    A_HISTORY_ROOTS=( .codex )
    A_CRED_FILES=( .codex/auth.json )
    A_RO_CONFIG=( .codex/config.toml )
    A_SHARED_DIRS=( .codex/thread-writer-locks )
    ;;
  agy)
    A_HOST_BIN="$HOME_DIR/.local/bin/agy"
    A_CONTAINER_BIN=/usr/local/bin/agy
    A_IMAGE_BIN=0
    # The whole ~/.gemini, not just its antigravity-cli/ subtree: the narrow
    # mount authenticates fine for one-shots but needs ~/.gemini to pre-exist
    # writable in the image and is unverified for interactive sessions
    # (settings.json / trustedFolders.json live at the top level). See the spec.
    A_CONFIG_MOUNTS=( "$HOME_DIR/.gemini" )
    A_STATE_LOCKS=1
    A_TOKEN_FILE=""
    A_TOKEN_ENV=""
    # MEASURED 2026-08-18, same procedure as codex above, and it took three
    # rounds because agy's startup "eligibility check" fans out: the model host
    # (daily-cloudcode-pa), then oauth2/v2/userinfo on www.googleapis.com, then
    # — fatally — the user's PROFILE PICTURE on lh3.googleusercontent.com
    # ("Eligibility check failed: failed to get profile picture"). All three are
    # hard requirements; with them the run succeeds.
    # Left DENIED on purpose, because the run completes without them:
    # antigravity-unleash.goog (feature flags) and play.googleapis.com. That is
    # the same non-essential traffic claude suppresses with
    # CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC; agy has no such knob, so it is
    # dropped at the allowlist instead and shows up as DENY lines in the log.
    # Deliberately NOT widened to googleapis.com (that would allowlist every
    # Google API).
    # oauth2.googleapis.com added 2026-10-15: once the access token expired
    # mid-session, every refresh (`POST /token`) was refused and every model
    # call failed with it ("token refresh failed: … Forbidden" in agy's cli.log);
    # a fresh token never hits it, which is why the first measurement missed it.
    # Still absent, never seen: accounts.google.com. Still denied, seen once and
    # harmless: www.gstatic.com.
    A_DOMAINS="daily-cloudcode-pa.googleapis.com,www.googleapis.com,lh3.googleusercontent.com,oauth2.googleapis.com"
    A_RESUME_ARGS=( --continue -c --conversation )
    A_HOME="$HOME_DIR"
    ;;
  opencode)
    # The only agent here installed system-wide rather than under the user's
    # home (Arch package -> /usr/bin/opencode). Nothing in the bridge cares —
    # A_HOST_BIN is readlink -f'd and bind-mounted from wherever it is — but it
    # is the reason this entry does not follow the "$HOME_DIR/.local/bin/…"
    # shape the other three share. Measured 2026-08-19: the packaged binary
    # (Bun-compiled ELF, libc/libm/libpthread/libdl only) runs on this image's
    # glibc and reports 1.18.18 inside the container.
    A_HOST_BIN="${HARNESS_SANDBOX_OPENCODE_BIN:-/usr/bin/opencode}"
    A_CONTAINER_BIN=/usr/local/bin/opencode
    A_IMAGE_BIN=0
    # THREE paths, each load-bearing for a different reason:
    #   ~/.config/opencode      config + installed plugins
    #   ~/.local/share/opencode auth.json AND opencode.db. The db is where
    #                           sessions live, so omitting it would
    #                           authenticate fine and then make
    #                           `run --continue` find nothing to continue — a
    #                           resume that silently starts a new conversation.
    #   ~/.cache/opencode       the models.dev catalog + plugin node_modules.
    #                           Not just a speed-up: opencode refreshes that
    #                           catalog over the network at startup, so an
    #                           unmounted cache would add a models.dev egress
    #                           requirement to every run.
    #   ~/.local/state/opencode model.json (last model) and locks/. Sharing the
    #                           lock dir is deliberate: concurrent tasks on one
    #                           project must contend for the same lock, which is
    #                           what keeps them off the same db concurrently.
    # An omitted path is not a degraded mode but a failed one. HOME is the host
    # path and podman creates its mount parents root-owned, so anything opencode
    # tries to mkdir under HOME that we did not name aborts the run before the
    # first token: measured 2026-08-19, first `EACCES: mkdir '$HOME/.cache'`,
    # then `EACCES: mkdir '$HOME/.local/state'`. The full set was then taken in
    # one shot by running opencode against a virgin HOME on the host and listing
    # what it created — do that, rather than discovering them one abort at a
    # time. The fifth path it creates there, ~/.npm/_cacache, is npm's own cache
    # for the plugin install, which does not run here because
    # ~/.config/opencode/node_modules arrives already populated.
    A_CONFIG_MOUNTS=(
      "$HOME_DIR/.config/opencode"
      "$HOME_DIR/.local/share/opencode"
      "$HOME_DIR/.cache/opencode"
      "$HOME_DIR/.local/state/opencode"
    )
    A_STATE_LOCKS=1
    A_TOKEN_FILE=""
    A_TOKEN_ENV=""
    # MEASURED 2026-08-19, same procedure as codex and agy above: run under
    # --firewall-proxy with this list empty and read the proxy's DENY lines.
    # Two hosts: models.opencode.ai (the model catalog, fetched at startup) and
    # opencode.ai itself (the OpenCode Zen gateway that serves the completion).
    #
    # BOTH are listed: an entry names one host (a "*." entry would be needed for
    # the subdomain, and --firewall cannot use one). --firewall
    # (ip) runs `dig A` per entry and ipsets the addresses (init-firewall.sh),
    # so a name absent here is simply unresolved: opencode.ai answers
    # 172.65.90.20-23 and models.opencode.ai answers 104.20.32.17 /
    # 172.66.173.149 — disjoint, so the parent entry allowlists none of the
    # catalog's addresses. A list written against proxy-mode behaviour alone
    # fails closed in ip mode, on a host nothing here named.
    #
    # NOT included because this run never exercised them: any provider host a
    # BYOK credential would dial (api.anthropic.com, api.openai.com, …) and any
    # token-refresh endpoint. This host's opencode has no credentials
    # configured, so it authenticated anonymously against Zen and nothing else
    # was reached. Add a host when the proxy refuses it BY NAME — that is how
    # this entry was built — rather than pre-allowing providers on a guess.
    A_DOMAINS="opencode.ai,models.opencode.ai"
    # Under firecracker: everything above but the session store (opencode.db,
    # storage/, snapshot/ in ~/.local/share/opencode), the login kept (D24).
    A_COPY=( .config/opencode .cache/opencode .local/state/opencode .local/share/opencode/auth.json )
    A_RESUME_ARGS=( --continue -c --session -s )
    A_HOME="$HOME_DIR"
    ;;
  pi)
    # pi is a node PACKAGE, not a single binary: dist/bundle/cli.js loads its
    # siblings and node_modules/ by relative path, so the one-file bridge the
    # others use cannot carry it. The whole package directory is mounted ro at
    # its host path and cli.js is exec'd there; its `#!/usr/bin/env node` finds
    # the image's node (v22.22.3, inside pi's engines >= 22.19.0).
    #
    # Which package: HARNESS_SANDBOX_PI_PKG if set; else the one `pi` on PATH
    # links to (npm's global install makes bin/pi a symlink to cli.js); else,
    # when `pi` is a wrapper script pinning an interpreter (as under nvm), the
    # highest-versioned copy among the nvm installs.
    pi_pkg="${HARNESS_SANDBOX_PI_PKG:-}"
    if [ -z "$pi_pkg" ] && pi_cli=$(readlink -f "$(command -v pi 2>/dev/null)" 2>/dev/null); then
      case "$pi_cli" in */dist/bundle/cli.js) pi_pkg="${pi_cli%/dist/bundle/cli.js}" ;; esac
    fi
    if [ -z "$pi_pkg" ]; then
      pi_pkg=$(for d in "$HOME_DIR"/.nvm/versions/node/*/lib/node_modules/@earendil-works/pi-coding-agent; do
                 v=$(sed -n 's/^[[:space:]]*"version": "\([^"]*\)".*/\1/p' "$d/package.json" 2>/dev/null | head -n1)
                 [ -n "$v" ] && printf '%s %s\n' "$v" "$d"
               done | sort -V | tail -n1 | cut -d' ' -f2-)
    fi
    if [ -z "$pi_pkg" ] || [ ! -f "$pi_pkg/dist/bundle/cli.js" ]; then
      echo "[agent-in-podman] pi: no pi-coding-agent package found (set HARNESS_SANDBOX_PI_PKG)" >&2
      exit 2
    fi
    A_HOST_BIN=""
    A_CONTAINER_BIN="$pi_pkg/dist/bundle/cli.js"
    A_IMAGE_BIN=0
    A_RO_MOUNTS=( "$pi_pkg" )
    # ~/.pi holds auth.json, settings.json, trust.json and sessions/<cwd>/,
    # which --continue reads. Mounted whole only under --mount-auth: by default
    # the credential is injected and ~/.pi is a per-run dir (see "Credential
    # injection" below), because a writable ~/.pi/agent is also a way to run
    # code on the host — pi loads every extension under agent/extensions/
    # (pi 1.4.0 dist/core/extensions/loader.js:684), so the next host `pi`
    # would run whatever the container left there.
    A_CONFIG_MOUNTS=( "$HOME_DIR/.pi" )
    A_INJECT=pi
    A_INJECT_VIA=key
    A_INJECT_CONFIG=.pi/agent/models.json
    A_TOKEN_FILE=""
    A_TOKEN_ENV=""
    # The pi.dev version check, on every run: the ro package cannot be updated
    # from in here, so the "Update Available" banner it produces is noise. Under
    # a firewall also PI_OFFLINE, pi's own switch for its remaining automatic
    # traffic (the model catalog refresh), which plays the role
    # CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC does for claude.
    A_ALWAYS_ENV=( PI_SKIP_VERSION_CHECK=1 )
    A_FW_ENV=( PI_OFFLINE=1 )
    # MEASURED 2026-10-17 (pi 1.0.3), same procedure as codex above: with this
    # list empty, the proxy's only DENY lines were openrouter.ai:443 — the
    # provider this host's ~/.pi/agent/settings.json names — and, from an
    # interactive session, pi.dev:443 (the version check the env above now
    # turns off). openrouter.ai is THIS host's provider, not pi's: pi dials
    # whichever provider ~/.pi/agent is configured for, so the list is a
    # per-host setting: HARNESS_SANDBOX_AGENT_DOMAINS_PI (below the table)
    # replaces it, for both firewall modes. Under injection (the default) the
    # list is not used at all: the injector reaches the provider, and the
    # provider comes from settings.json. Find the host to name by running once
    # under --firewall-proxy --proxy-log and reading the DENY lines.
    A_DOMAINS="openrouter.ai"
    A_RESUME_ARGS=( --continue -c --resume -r --session --fork )
    A_HOME="$HOME_DIR"
    # sessions/--<cwd without its leading />-- with / \ : turned into '-'
    # (pi 1.0.3 dist/core/session-manager.js:290-294). settings.json names the
    # provider pi dials, so it is needed, read-only. agent/bin holds the fd
    # binary pi fetched for itself; without it pi warns "fd not found" and,
    # offline, cannot fetch another (measured 2026-10-26, pi 1.0.3).
    A_HISTORY=dir
    A_HISTORY_STORE=.pi/agent/sessions
    history_name() { local p="${1#/}"; p="${p//\//-}"; p="${p//\\/-}"; p="${p//:/-}"; printf -- '--%s--' "$p"; }
    A_HISTORY_ROOTS=( .pi )
    A_CRED_FILES=( .pi/agent/auth.json )
    A_RO_CONFIG=( .pi/agent/settings.json )
    A_RO_DIRS=( .pi/agent/bin )
    ;;
  kiro)
    # kiro-cli 3.8.0 is one glibc-dynamic ELF (libc, libm, libgcc_s; needs
    # glibc >= 2.34 on x86_64, and the image has 2.36), so the one-file bridge
    # carries it.
    A_HOST_BIN="$HOME_DIR/.local/bin/kiro-cli"
    A_CONTAINER_BIN=/usr/local/bin/kiro-cli
    A_IMAGE_BIN=0
    # Everything kiro keeps is under these two (measured 2026-12-02: a run on
    # an empty HOME created only them, and the logged-in host has no other):
    #   ~/.kiro                  settings, sessions (the transcript store),
    #                            session leases, workspace trust, logs
    #   ~/.local/share/kiro-cli  data.sqlite3, which holds the login
    # Mount auth only: kiro has no revocable token for this, and KIRO_API_KEY
    # needs a paid plan and loses to a stored login anyway.
    A_CONFIG_MOUNTS=( "$HOME_DIR/.kiro" "$HOME_DIR/.local/share/kiro-cli" )
    A_STATE_LOCKS=1
    A_TOKEN_FILE=""
    A_TOKEN_ENV=""
    # MEASURED 2026-12-02 (kiro-cli 3.8.0, GitHub login), the codex procedure:
    # a one-shot under --firewall-proxy with this list empty failed with
    # ModelRegistryUnavailableError, and the proxy refused these three by name;
    # with them a one-shot that read and wrote a file in the worktree exited 0.
    # Left DENIED, the run completing without them: telemetry.us-east-1.kiro.dev
    # and client-telemetry.us-east-1.amazonaws.com. The region is the login's:
    # an Identity Center login in another region will be refused by name on
    # that region's hosts — add them then. --firewall (ip mode) not measured.
    A_DOMAINS="management.us-east-1.kiro.dev,runtime.us-east-1.kiro.dev,app.kiro.dev"
    A_RESUME_ARGS=( --resume -r --resume-id --resume-picker )
    A_HOME="$HOME_DIR"
    ;;
  bash)
    # A shell sandbox, not a conversational agent: nothing to bridge, nothing to
    # authenticate. HOME is the image's own so a stray write lands somewhere
    # that exists rather than at a host path nobody mounted.
    A_HOST_BIN=""
    A_CONTAINER_BIN=/bin/bash
    A_IMAGE_BIN=1
    A_TOKEN_FILE=""
    A_TOKEN_ENV=""
    A_DOMAINS=""
    A_HOME=/home/node
    ;;
  harness-agent)
    # The tool server of an agent whose loop, provider key and record stay on the
    # host (cmd/harness-agent): one static binary, nothing to authenticate and
    # no configuration to mount.
    A_HOST_BIN="$sandbox_dir/../../bin/harness-agent"
    A_CONTAINER_BIN=/usr/local/bin/harness-agent
    A_IMAGE_BIN=0
    A_TOKEN_FILE=""
    A_TOKEN_ENV=""
    A_DOMAINS=""
    A_HOME=/home/node
    ;;
  *)
    echo "[agent-in-podman] unknown --sandbox-agent '$AGENT' (want: claude|codex|agy|bash|opencode|pi|kiro|harness-agent)" >&2
    exit 2
    ;;
esac

# --nonessential-traffic: A_FW_ENV without the agent's A_NONESSENTIAL_ENV entry,
# filtered here so the podman and firecracker paths, which both read A_FW_ENV,
# agree. The summary line says which way it went wherever the switch exists.
nonessential_shown=""
# The agent's name as the env variables named after it spell it.
agent_env="${AGENT^^}"
agent_env="${agent_env//-/_}"
if [ "$nonessential_traffic" = 1 ] && [ -z "$A_NONESSENTIAL_ENV" ]; then
  echo "[agent-in-podman] --nonessential-traffic: $AGENT has no switch for its non-essential traffic (claude only)" >&2
  exit 2
fi
if [ -n "$A_NONESSENTIAL_ENV" ] && [ "$fw_mode" != none ]; then
  nonessential_shown=set
  if [ "$nonessential_traffic" = 1 ]; then
    nonessential_shown=omitted
    declare -a _fw_env=()
    for e in "${A_FW_ENV[@]}"; do [ "$e" = "$A_NONESSENTIAL_ENV" ] || _fw_env+=( "$e" ); done
    A_FW_ENV=( "${_fw_env[@]}" )
  fi
elif [ "$nonessential_traffic" = 1 ]; then
  echo "[agent-in-podman] --nonessential-traffic ignored: --no-firewall never sets ${A_NONESSENTIAL_ENV%%=*}" >&2
fi

# Bind-mount at IDENTICAL host paths so (a) claude's cwd-hash session resume and
# (b) git's worktree gitdir link both resolve inside the container.
#
# What is writable is narrower than "the repo", because every git directory the
# container can write is one the HOST later runs git in: the operator's push and
# `make build` in the main checkout, the runner's and the operator's git in this
# worktree. git executes what a git directory names (hooks/, core.hooksPath and
# core.fsmonitor in config) and follows what it points at (a worktree's `.git`
# file, a gitdir's `commondir` — which may name a directory holding its own
# config). A container that can write any of those runs code on the host, with
# the host's credentials, the next time anything there runs `git status`.
#
# So for a linked worktree (the runner's default):
#   - the common dir (<root>/.git) is mounted READ-ONLY, and the repo root is not
#     mounted at all: the main checkout's files and the other tasks' worktrees
#     are not in the container;
#   - objects/ refs/ logs/ and this worktree's own gitdir are re-mounted rw —
#     everything commit / stash / rebase / reset / fetch write;
#   - that gitdir's commondir + gitdir files and the worktree's `.git` file are
#     re-mounted ro (a file bind mount cannot be renamed over either: EBUSY).
# Measured 2026-10-16 (podman 6.0.1, git 2.55.0) on a scratch repo with two
# worktrees: those operations work in the container, and writes to hooks/,
# config, <common>/commondir, <gitdir>/commondir and <worktree>/.git are refused.
#
# The cost: deleting a ref fails in here (`git branch -d`, `git tag -d`), because
# the files backend takes <common>/packed-refs.lock for every deletion, and the
# common dir is the one thing that cannot be writable — that would let the
# container CREATE <common>/commondir and redirect the main checkout's git to a
# directory of its choosing. `git config` writes fail too, by design.
#
# Not a linked worktree (NoWorktree mode: the cwd IS the checkout, its .git a
# directory inside it): the agent edits the very files the host builds, so there
# is no boundary to keep. hooks/ and config go ro so git itself is not the
# vector; the rest stays writable.
#
# --git-readonly drops every rw re-mount above and, in NoWorktree mode, mounts
# the whole .git read-only over the writable checkout: the container then
# writes no git directory at all, and the agent's changes reach the host only
# as uncommitted files in the worktree.
declare -a MOUNTS=() SEED_PATHS=()
linked_wt=0
git_mode=""
mount_rw() { MOUNTS+=( -v "$1:$1" ); }
mount_ro() { MOUNTS+=( -v "$1:$1:ro" ); }
# The task's tree: read-only under --writable, its listed directories mounted
# writable over it after this block.
mount_tree() { if [ "${#WRITABLE[@]}" -gt 0 ]; then mount_ro "$1"; else mount_rw "$1"; fi; }
if gitdir=$(git -C "$WT" rev-parse --absolute-git-dir 2>/dev/null) &&
   common=$(git -C "$WT" rev-parse --path-format=absolute --git-common-dir 2>/dev/null); then
  gitdir=$(readlink -f "$gitdir"); common=$(readlink -f "$common")
  root=$(dirname "$common")
  SEED_PATHS+=( "$root" )
  if [ "$gitdir" != "$common" ]; then
    linked_wt=1
    # git creates logs/ on the first reflog write, which it cannot do under a ro
    # common dir.
    mount_ro "$common"
    if [ "$git_readonly" != 1 ]; then
      mkdir -p "$common/logs"
      mount_rw "$common/objects"; mount_rw "$common/refs"; mount_rw "$common/logs"
      mount_rw "$gitdir"
      for f in commondir gitdir; do [ -f "$gitdir/$f" ] && mount_ro "$gitdir/$f"; done
    fi
    mount_tree "$WT"
    [ -f "$WT/.git" ] && mount_ro "$WT/.git"
  else
    mount_tree "$root"
    case "$WT/" in "$root"/*) ;; *) mount_tree "$WT" ;; esac
    if [ "$git_readonly" = 1 ]; then
      mount_ro "$common"
    else
      # A read-only tree would take .git with it; it keeps the writes it had.
      [ "${#WRITABLE[@]}" -gt 0 ] && mount_rw "$common"
      mount_ro "$common/config"
      [ -d "$common/hooks" ] && mount_ro "$common/hooks"
    fi
  fi
  [ "$git_readonly" = 1 ] && git_mode=ro
else
  SEED_PATHS+=( "$WT" )
  mount_tree "$WT"
  [ "$git_readonly" = 1 ] && git_mode=none
fi
for d in "${WRITABLE[@]}"; do
  mkdir -p -- "$d"
  mount_rw "$d"
done

# Auth. Three modes, and which are AVAILABLE is a property of the agent (table):
#
#  (a) Mount (default without A_INJECT): reuse the host login by bind-mounting the agent's
#      config paths. Session state persists, so --continue / resume work. This
#      exposes that provider's credentials to the container — see the README
#      security section.
#
#  (b) Token (--token-auth): auth via the agent's token env from its token
#      file — claude's is ~/.config/harness/sandbox-claude-token, override with
#      HARNESS_SANDBOX_CLAUDE_TOKEN_FILE, holding a DEDICATED, revocable
#      `claude setup-token` — and DO NOT mount the personal config dir (which
#      holds the *permanent* refresh token). The agent runs from the image's
#      own writable home, so its config is ephemeral per run (no host-session
#      resume). We never read the token's bytes; podman receives it as an env.
#      It used to be chosen automatically whenever the token file existed, and
#      --mount-auth was the way out; opt-in since 2026-10-25 (operator), since
#      a mode without resume was rarely the one wanted.
#
#      ONLY claude has this. codex, agy, opencode and pi have no known
#      revocable-token mode, so their table entries leave A_TOKEN_FILE empty and
#      --token-auth is an error for them — which the README states plainly
#      rather than implying.
TOKEN_FILE="$A_TOKEN_FILE"
AGENT_HOME="$A_HOME"
declare -a AUTH=()
# Isolated state (--isolated-state), the same rule for every agent: the
# container's agent state is a per-run root holding only what the seed
# (HARNESS_SANDBOX_ISOLATED_SEED, the runner's env, laid out like a home)
# has under the table's A_CONFIG_MOUNTS, and nothing it writes goes back to
# the host. Built in the history-window block below.
# See docs/superpowers/specs/2026-12-04-sandbox-isolated-state-design.md.
isolated_seed="${HARNESS_SANDBOX_ISOLATED_SEED:-}"
if [ "$isolated_state" = 1 ]; then
  [ "$history_window" = 1 ] && conflict --isolated-state --history-window
  [ "$mount_auth" = 1 ] && conflict --isolated-state --mount-auth
  for a in "$@"; do
    [ "$a" = -- ] && break
    for r in "${A_RESUME_ARGS[@]}"; do
      case "$a" in "$r"|"$r"=*)
        echo "[agent-in-podman] --isolated-state: $a resumes an earlier session, and an isolated run has none" >&2
        exit 2 ;;
      esac
    done
  done
  if [ -n "$isolated_seed" ] && ! host_path_ok "$isolated_seed"; then
    echo "[agent-in-podman] HARNESS_SANDBOX_ISOLATED_SEED: $isolated_seed must be an absolute path outside the task worktree" >&2
    exit 2
  fi
  if [ -n "$isolated_seed" ] && [ ! -d "$isolated_seed" ]; then
    echo "[agent-in-podman] HARNESS_SANDBOX_ISOLATED_SEED: not a directory: $isolated_seed" >&2
    exit 2
  fi
elif [ -n "$isolated_seed" ]; then
  echo "[agent-in-podman] HARNESS_SANDBOX_ISOLATED_SEED ignored without --isolated-state (the host's config is mounted)" >&2
  isolated_seed=""
fi
# Under gVisor an fcntl or flock lock taken in the container is granted while a
# host process holds the same one, so the container and another process would
# write one SQLite database at once (measured 2026-12-30: opencode.db corrupted).
if [ "$runtime" = gvisor ] && [ -n "$A_STATE_LOCKS" ] && [ "$isolated_state" != 1 ]; then
  echo "[agent-in-podman] --runtime=gvisor: $AGENT guards its state files with file locks, which gVisor does not share with the host, so another $AGENT running at the same time could corrupt them; add --isolated-state (no resume), or drop --runtime=gvisor" >&2
  exit 2
fi
# The VM carries no conversation in, whatever the flags (spec Req 5).
if [ "$runtime" = firecracker ]; then
  for a in "$@"; do
    [ "$a" = -- ] && break
    for r in "${A_RESUME_ARGS[@]}"; do
      case "$a" in "$r"|"$r"=*) fc_refuse "$a resumes an earlier session, and the VM carries no conversation in yet (stage 5)" ;; esac
    done
  done
fi
auth_mode="mount"
if [ "$token_auth" = 1 ]; then
  if [ -z "$TOKEN_FILE" ]; then
    echo "[agent-in-podman] --token-auth: $AGENT has no token auth" >&2
    exit 2
  fi
  if [ ! -s "$TOKEN_FILE" ]; then
    echo "[agent-in-podman] --token-auth: no token in $TOKEN_FILE" >&2
    exit 2
  fi
fi
# (c) Inject (--inject-auth, the default where the table has A_INJECT): see
#     "Credential injection" below. Only the proxy can inject, so another
#     firewall mode is a refusal rather than a quiet fall back to mounting the
#     credential: --mount-auth says that explicitly.
inject=0
if [ "$inject_auth" = 1 ]; then
  [ -n "$A_INJECT" ] || { echo "[agent-in-podman] --inject-auth: $AGENT has no credential injection" >&2; exit 2; }
  inject=1
elif [ -n "$A_INJECT" ] && [ "$mount_auth" != 1 ] && [ "$token_auth" != 1 ] && [ "$isolated_state" != 1 ]; then
  inject=1
fi
if [ "$inject" = 1 ] && [ "$fw_mode" != proxy ]; then
  echo "[agent-in-podman] $AGENT injects its credential through the proxy (--inject-auth, its default), and firewall=$fw_mode has none; pass --mount-auth to mount the credential instead" >&2
  exit 2
fi
if [ "$web_search" = off ] && [ "$inject" != 1 ]; then
  echo "[agent-in-podman] --no-web-search: $AGENT's credential is not injected in this run, so nothing reads its requests to refuse a web search" >&2
  exit 2
fi
# The rules the injector (pi) or the relay (claude) forwards by beyond its
# default; see "Credential injection" below.
inject_allow_var="HARNESS_SANDBOX_INJECT_ALLOW_${agent_env}"
inject_allow_extra=$(printf %s "${!inject_allow_var:-}" | tr -d '\n')
[ "$inject" != 1 ] && [ -n "$inject_allow_extra" ] &&
  echo "[agent-in-podman] warning: $inject_allow_var is not applied: $AGENT's credential is not injected in this run" >&2
# The host binary's check of injector rules (inject-allow-spec): their form,
# and a binary built before them, which does not know the subcommand and
# forwards every path with the credential (the relay is that binary, and so is
# the injector under firecracker). The second argument does the same for the
# check of request bodies. Prints the rules, or the reason and fails.
inject_spec() {
  local out rc=0
  out=$(timeout 5 "$relay_bin" inject-allow-spec "$1" "web-search=$web_search" 2>&1 </dev/null) || rc=$?
  if [ "$rc" = 0 ]; then printf '%s\n' "$out"; return 0; fi
  if [ "$rc" = 2 ] && [[ "$out" == "inject-allow-spec: "* ]]; then
    echo "the injector's rules: ${out#inject-allow-spec: } (from $AGENT's default and $inject_allow_var)"
  else
    echo "$relay_bin does not know inject-allow-spec with web-search= (exit $rc): built before the injector's rules or its check of request bodies? (make helpers)"
  fi
  return 1
}
# Under podman the injector in the container is the IMAGE's proxy binary; one
# built before a check ignores the env that asks for it. Fails with the reason
# unless the image says it has the check named by label $1 ($2 in words).
# Under firecracker it is the host binary, which inject_spec checks.
image_checks() {
  [ "$runtime" = firecracker ] && return 0
  [ "$(podman image inspect "$IMAGE" --format "{{index .Config.Labels \"$1\"}}" 2>/dev/null)" = 1 ] && return 0
  echo "image $IMAGE predates $2 (no $1 label); rebuild it: scripts/sandbox/build.sh"
  return 1
}
if [ "$token_auth" = 1 ]; then
  auth_mode="token"
  AGENT_HOME="$A_EPHEMERAL_HOME"
  # SANDBOX_SEED_CONFIG tells the in-container launcher to pre-seed onboarding +
  # trust-this-folder for the worktree (ephemeral home re-prompts otherwise).
  # SANDBOX_SEED_PROJECTS carries the repo root, newline-separated. claude
  # keys "trust this folder" on the REPO ROOT, not the cwd: seeding only $PWD
  # (the task worktree) left every session opening on the safety-check dialog,
  # and answering it wrote an entry for the repo root. The root is no longer
  # mounted (see the workspace mounts above), but the key is a path string.
  # The launcher seeds each of these plus its own $PWD.
  AUTH=(
    --env "$A_TOKEN_ENV=$(cat "$TOKEN_FILE")"
    --env SANDBOX_SEED_CONFIG=1
    --env SANDBOX_SEED_PROJECTS="$(printf '%s\n' "${SEED_PATHS[@]}")"
  )
elif [ "$inject" = 1 ]; then
  auth_mode="inject"   # the per-run config root below, without the credential
elif [ "$isolated_state" = 1 ]; then
  auth_mode="isolated" # whatever the seed holds (below)
  [ "${#A_CONFIG_MOUNTS[@]}" -eq 0 ] && auth_mode="none"
elif [ "$history_window" = 1 ]; then
  : # the history window below mounts the agent's state piece by piece
else
  # Mount every config path the table names, skipping ones the host lacks (a
  # missing ~/.claude.json is normal on a fresh login; podman would otherwise
  # create it as a DIRECTORY and claude would fail to parse it).
  if [ "$runtime" = firecracker ] && [ "${#A_CONFIG_MOUNTS[@]}" -gt 0 ]; then
    # Copied into the state disk, not mounted (D24, D25): A_COPY's paths.
    auth_mode="copy"
    for x in "${A_COPY[@]}"; do
      [ -e "$HOME_DIR/$x" ] && AUTH+=( -v "$HOME_DIR/$x:$AGENT_HOME/$x" )
    done
  else
    for cfg in "${A_CONFIG_MOUNTS[@]}"; do
      [ -e "$cfg" ] && AUTH+=( -v "$cfg:$cfg" )
    done
  fi
  # An agent with nothing to mount has no auth at all (bash). Reporting "mount"
  # there would put a credential-exposure mode in the log line for a container
  # that exposes no credentials.
  [ "${#A_CONFIG_MOUNTS[@]}" -eq 0 ] && auth_mode="none"
fi

# History window (--history-window). Instead of the whole config dir, the
# container gets:
#  - an EMPTY config root per run, taken from a host temp dir. Not left to
#    podman: podman creates a missing mount parent root-owned, and the agent's
#    first mkdir beside it then aborts (measured for opencode 2026-08-19:
#    `EACCES: mkdir '$HOME/.cache'`). A host dir with every mount target
#    pre-created is owned by the user. The reaper removes it.
#  - the window: the host's directory for THIS cwd under the agent's store,
#    bind-mounted, so what the agent writes is in the host's normal store at
#    once and a later run without the flag, or the host's own agent, resumes it.
#  - the credential file(s), singly. claude replaces .credentials.json on every
#    write (birth time == modify time, 2026-10-26), which a single-file mount
#    cannot take; but its atomic writer falls back to truncating and writing in
#    place on EXDEV/EPERM/EEXIST/EBUSY (read from claude 2.1.310), and a
#    single-file-mounted ~/.claude.json took a container's write that way, same
#    inode, same day. Accepted: a crash between the truncate and the write
#    leaves the host an empty credential file and a re-login.
#  - read-only config the agent cannot start without.
# Refused outside a linked worktree: there the cwd is the shared checkout, so
# the window would hold every task's conversations (and claude's auto memory).
# A refusal never falls back to the shared mode, and creates nothing.
# See docs/superpowers/specs/2026-10-26-sandbox-history-window-design.md.
#
# Credential injection (--inject-auth) builds the same per-run root, with two
# differences: the WHOLE store is bound unless --history-window narrows it (so
# every conversation stays resumable, as under mount auth), and in place of the
# credential file the container gets a generated config (A_INJECT_CONFIG,
# read-only) pointing the agent at the proxy's injector with a placeholder
# key. The credential itself goes to the proxy process alone, as
# SANDBOX_INJECT_KEY, which entrypoint.sh drops before the agent starts. Passed
# by NAME (`--env SANDBOX_INJECT_KEY`), so the value is on no argv: --token-auth
# puts its token on podman's, which `ps` shows every user of this host.
# inject_auth.py says what it reads and why. Measured 2026-10-29 (pi 1.4.0,
# openrouter): the one-shot answered through the injector; from the agent uid,
# the environ of PID 1 and of the proxy (both hold the key) could not be read,
# and neither the agent's own environ nor any readable file held it; a second
# container's --continue, and the host's own pi, resumed the conversation.
#
# With A_INJECT_VIA=relay (claude) nothing secret enters the container at all:
# a relay process on the HOST (`sandbox-connect-proxy relay`, started here,
# exiting when this pid does) reads the credential file on each request and
# adds the token, and the proxy in the container forwards to it over a socket
# bind-mounted into a directory only the proxy uid may enter (entrypoint.sh).
# Without --history-window the per-run root also gets copies of A_INJECT_COPY
# and A_INJECT_RO read-only, so the agent keeps its host configuration but
# cannot change what the host's own agent loads. Measured 2026-10-29 (claude
# 2.1.312): with that root, the user-level CLAUDE.md was loaded and the
# one-shot answered through the injector.
# See docs/superpowers/specs/2026-10-29-sandbox-credential-injection-design.md.
# A NoWorktree task's cwd is the main checkout: syncing a VM's changes into it
# is not what the guest -> host sync was designed for (spec Req 5).
if [ "$runtime" = firecracker ] && [ "$linked_wt" != 1 ]; then
  echo "[agent-in-podman] --runtime=firecracker: $WT is not a linked worktree (NoWorktree tasks are refused)" >&2
  exit 2
fi
history_mode=shared
history_root=""
history_helper="" hist_sync="" hist_host="" hist_codex=""
relay_dir=""
sync_spec=""
# What this run makes from here on (the per-run root may hold the seed's key),
# removed by any exit before the reaper exists to do it: the EXIT trap is
# cleared once the reaper is forked.
inject_cfg="" seccomp_file="" run_dir="" host_http_dir="" task_cache=""
undo_created() {
  if [ -n "${relay_pid:-}" ]; then kill "$relay_pid" 2>/dev/null || true; fi
  case "$relay_dir" in "${TMPDIR:-/tmp}"/harness-sandbox-relay.*) rm -rf -- "$relay_dir" ;; esac
  case "$history_root" in "${TMPDIR:-/tmp}"/harness-sandbox-root.*) rm -rf -- "$history_root" ;; esac
  case "$inject_cfg" in "${TMPDIR:-/tmp}"/harness-sandbox-inject.*) rm -f -- "$inject_cfg" ;; esac
  case "$seccomp_file" in "${TMPDIR:-/tmp}"/sandbox-seccomp.*) rm -f -- "$seccomp_file" ;; esac
  case "$host_http_dir" in "${TMPDIR:-/tmp}"/harness-sandbox-hosthttp.*) rm -rf -- "$host_http_dir" ;; esac
  case "$task_cache" in */sandbox/no-network/run.*) rm -rf -- "$task_cache" ;; esac
  if [ -n "$run_dir" ]; then rm -rf -- "$run_dir"; fi
  case "${fc_run_dir:-}" in */sandbox/firecracker/runs/*) rm -rf -- "$fc_run_dir" ;; esac
}
trap undo_created EXIT
if [ "$history_window" = 1 ] || [ "$inject" = 1 ] || [ "$isolated_state" = 1 ]; then
  hw_refuse() { echo "[agent-in-podman] --history-window: $1" >&2; exit 2; }
  if [ "$history_window" = 1 ]; then
    [ -n "$A_HISTORY" ] || hw_refuse "$AGENT has no window (no way to show one task's conversations alone)"
    [ "$linked_wt" = 1 ] || hw_refuse "$WT is not a linked worktree; the window would hold every task's conversations"
  fi
  if [ "$A_HISTORY" = sync ] || [ "$history_window" != 1 ]; then
    hist_store="$A_HISTORY_STORE"
  else
    hist_store="$A_HISTORY_STORE/$(history_name "$WT")"
    hist_len=$(printf %s "${hist_store##*/}" | wc -c)
    if [ "$A_HISTORY_NAME_MAX" -gt 0 ] && [ "$hist_len" -gt "$A_HISTORY_NAME_MAX" ]; then
      hw_refuse "the history directory name for $WT is $hist_len bytes; over $A_HISTORY_NAME_MAX $AGENT shortens it with a hash this wrapper does not compute"
    fi
  fi
  declare -a hist_creds=()
  [ "$token_auth" = 1 ] || [ "$inject" = 1 ] || [ "$isolated_state" = 1 ] || hist_creds=( "${A_CRED_FILES[@]}" )
  for f in "${hist_creds[@]}"; do
    [ -f "$HOME_DIR/$f" ] || hw_refuse "no credential file $HOME_DIR/$f (is $AGENT logged in on this host?)"
  done
  declare -a hist_ro=() hist_ro_dirs=()
  # The root's own dirs and {} files, and the host dirs shared into it.
  declare -a root_dirs=( "${A_HISTORY_ROOTS[@]}" ) root_files=( "${A_HISTORY_ROOT_FILES[@]}" ) shared_dirs=( "${A_SHARED_DIRS[@]}" )
  if [ "$isolated_state" = 1 ]; then
    root_dirs=() shared_dirs=()
    for cfg in "${A_CONFIG_MOUNTS[@]}"; do
      rel="${cfg#"$HOME_DIR/"}"
      [[ " ${root_files[*]} " == *" $rel "* ]] || root_dirs+=( "$rel" )
    done
  else
    for f in "${A_RO_CONFIG[@]}"; do [ -f "$HOME_DIR/$f" ] && hist_ro+=( "$f" ); done
    for d in "${A_RO_DIRS[@]}"; do [ -d "$HOME_DIR/$d" ] && hist_ro_dirs+=( "$d" ); done
  fi
  inject_cfg="" inject_upstream="" inject_allow="" relay_pid=""
  if [ "$inject" = 1 ] && [ "$A_INJECT_VIA" = relay ]; then
    inj_refuse() {
      if [ -n "$relay_pid" ]; then kill "$relay_pid" 2>/dev/null || true; fi
      if [ -n "$relay_dir" ]; then rm -rf -- "$relay_dir"; fi
      echo "[agent-in-podman] --inject-auth: $1${inj_hint-; pass --mount-auth to mount the credential instead}" >&2
      exit 2
    }
    [ -x "$relay_bin" ] || inj_refuse "no relay binary at $relay_bin (make build)"
    if [ -n "${HARNESS_SANDBOX_RELAY_SOCKET:-}" ]; then
      # A relay this wrapper did not start: it runs on the operator's machine and a tunnel puts a
      # socket at HARNESS_SANDBOX_RELAY_SOCKET here (kvm-runner relay up). The login is not on this
      # machine, so there is no file to read and nothing to fall back to: the container is not
      # started unless that relay answers. The container is given a per-container LINK, not the
      # tunnel's socket: a file bind mount pins the socket's inode and sshd makes a new one each
      # time the tunnel is re-made, so a container started before a reconnect would keep a socket
      # with no listener for the rest of its life; the link dials the target afresh per connection.
      inj_hint=""
      # That relay reads request bodies itself, but it cannot be told about this
      # task and may be an older build, so the container's half reads them too.
      inj_spec_out=$(inject_spec "") || inj_refuse "$inj_spec_out"
      inj_spec_out=$(image_checks harness.sandbox.inject-body "the injector's check of request bodies") || inj_refuse "$inj_spec_out"
      # That relay's rules are its own (`kvm-runner.py relay up --allow`); nothing here reaches it.
      [ -n "$inject_allow_extra" ] &&
        echo "[agent-in-podman] warning: $inject_allow_var is not applied: the relay at HARNESS_SANDBOX_RELAY_SOCKET runs elsewhere with its own rules (kvm-runner.py relay up --allow)" >&2
      relay_env_file="$harness_config_dir/relay-claude.env"
      [ -r "$relay_env_file" ] ||
        inj_refuse "no $relay_env_file (kvm-runner relay up writes it): no relay is set up for this guest, and it holds no login"
      declare -a relay_env=()
      while IFS= read -r e; do
        case "$e" in ""|"#"*) continue ;; esac
        relay_env+=( "$e" )
      done <"$relay_env_file"
      relay_dir=$(mktemp -d "${TMPDIR:-/tmp}/harness-sandbox-relay.XXXXXX")
      relay_log="${TMPDIR:-/tmp}/sandbox-relay-${HARNESS_TASK_ID:-$$}.log"
      "$relay_bin" relay-link --socket "$relay_dir/sock" --to "unix:$HARNESS_SANDBOX_RELAY_SOCKET" \
        --parent-pid "$$" </dev/null >"$relay_log" 2>&1 &
      relay_pid=$!
      for _ in $(seq 1 50); do
        [ -S "$relay_dir/sock" ] && break
        kill -0 "$relay_pid" 2>/dev/null || break
        sleep 0.1
      done
      [ -S "$relay_dir/sock" ] || inj_refuse "the relay link did not start ($(tail -n 1 "$relay_log" 2>/dev/null))"
      "$relay_bin" relay-health --socket "$relay_dir/sock" >>"$relay_log" 2>&1 ||
        inj_refuse "the relay tunnel is down (nothing answers at $HARNESS_SANDBOX_RELAY_SOCKET; $(tail -n 1 "$relay_log" 2>/dev/null)): this guest holds no login, so the agent cannot reach the provider until the tunnel is back"
    else
    relay_agent=$(readlink -f "$A_HOST_BIN" 2>/dev/null || true)
    [ -n "$relay_agent" ] && [ -x "$relay_agent" ] || inj_refuse "no host $AGENT at $A_HOST_BIN to refresh the credential with"
    # What the agent needs to know of its login besides the placeholder
    # (inject_auth.py says why); nothing secret.
    relay_env_out=$(python3 "$(dirname "$(readlink -f "$0")")/inject_auth.py" "$A_INJECT" --credentials "$HOME_DIR/$A_INJECT_CREDS") ||
      inj_refuse "cannot read $AGENT's login (above)"
    declare -a relay_env=()
    while IFS= read -r e; do [ -n "$e" ] && relay_env+=( "$e" ); done <<<"$relay_env_out"
    inj_spec_out=$(inject_spec "$inject_allow_extra") || inj_refuse "$inj_spec_out"
    relay_dir=$(mktemp -d "${TMPDIR:-/tmp}/harness-sandbox-relay.XXXXXX")
    relay_log="${TMPDIR:-/tmp}/sandbox-relay-${HARNESS_TASK_ID:-$$}.log"
    declare -a relay_allow=()
    [ -n "$inject_allow_extra" ] && relay_allow=( --allow "$inject_allow_extra" )
    "$relay_bin" relay --kind "$A_INJECT" --socket "$relay_dir/sock" --upstream "$A_INJECT_UPSTREAM" \
      --credentials "$HOME_DIR/$A_INJECT_CREDS" --agent-bin "$relay_agent" --parent-pid "$$" "${relay_allow[@]}" --web-search "$web_search" \
      --lock "${XDG_RUNTIME_DIR:-${TMPDIR:-/tmp}}/harness-sandbox-relay-$(id -u).lock" </dev/null >"$relay_log" 2>&1 &
    relay_pid=$!
    for _ in $(seq 1 50); do
      [ -S "$relay_dir/sock" ] && break
      kill -0 "$relay_pid" 2>/dev/null || break
      sleep 0.1
    done
    [ -S "$relay_dir/sock" ] || inj_refuse "the credential relay did not start ($(tail -n 1 "$relay_log" 2>/dev/null))"
    fi
  elif [ "$inject" = 1 ]; then
    inject_cfg=$(mktemp "${TMPDIR:-/tmp}/harness-sandbox-inject.XXXXXX")
    if ! inject_out=$(python3 "$(dirname "$(readlink -f "$0")")/inject_auth.py" "$A_INJECT" \
          --agent-dir "$HOME_DIR/$(dirname "$A_INJECT_CONFIG")" --config-out "$inject_cfg" --port "$inject_port" \
          --host "$inject_host"); then
      rm -f "$inject_cfg"
      echo "[agent-in-podman] --inject-auth: cannot inject $AGENT's credential (above); pass --mount-auth to mount it instead" >&2
      exit 2
    fi
    inject_upstream=${inject_out%%$'\n'*}
    inject_out=${inject_out#*$'\n'}
    inject_allow=${inject_out%%$'\n'*}
    SANDBOX_INJECT_KEY=${inject_out#*$'\n'}
    unset inject_out
    inject_allow="$inject_allow${inject_allow:+${inject_allow_extra:+,}}$inject_allow_extra"
    inj_key_refuse() { rm -f "$inject_cfg"; unset SANDBOX_INJECT_KEY; echo "[agent-in-podman] --inject-auth: $1" >&2; exit 2; }
    [ -n "$inject_allow" ] ||
      inj_key_refuse "no API path is known for $AGENT's provider, so the injector would forward nothing; name it in $inject_allow_var (METHOD /PREFIX), or pass --mount-auth"
    [ -x "$relay_bin" ] || inj_key_refuse "no host binary at $relay_bin (make helpers): it checks the injector's rules"
    inj_spec_out=$(inject_spec "$inject_allow") || inj_key_refuse "$inj_spec_out"
    inject_allow=$inj_spec_out
    # An image without these would forward with the credential what they refuse.
    inj_spec_out=$(image_checks harness.sandbox.inject-allow "the injector's path rules") || inj_key_refuse "$inj_spec_out"
    inj_spec_out=$(image_checks harness.sandbox.inject-body "the injector's check of request bodies") || inj_key_refuse "$inj_spec_out"
    export SANDBOX_INJECT_KEY
  fi
  hist_src="$HOME_DIR/$hist_store"
  if [ "$A_HISTORY" = sync ] && [ "$isolated_state" != 1 ]; then
    # codex: rollouts live at sessions/YYYY/MM/DD/ with the cwd only in their
    # first line, and a rollout placed at any other depth is resumable by id
    # but never listed (measured, codex 0.164.0), so `resume --last` would not
    # find it. The window is a per-task directory, outside ~/.codex so the host
    # never lists a rollout twice, rebuilt here from hardlinks to the host
    # rollouts of this cwd; the reaper links the container's new ones back.
    # Kept across runs only so a rollout the reaper never got to link (it died
    # with the host) is linked by the next start before the rebuild.
    history_helper="$(dirname "$(readlink -f "$0")")/history_window.py"
    hist_sync="$harness_state_dir/sandbox/codex/${HARNESS_TASK_ID:-cwd-$(printf %s "$WT" | sha256sum | cut -c1-32)}"
    hist_host="$HOME_DIR/$hist_store"
    mkdir -p "$hist_sync" "$hist_host"
    python3 "$history_helper" codex-import --task-dir "$hist_sync" --host-sessions "$hist_host" --cwd "$WT" || exit $?
    hist_src="$hist_sync"
    # The host's own codex, for the reaper's re-index (history_window.py
    # codex_reindex): the host's state DB never sees a thread created in here.
    hist_codex=$(readlink -f "$A_HOST_BIN" 2>/dev/null || true)
  fi

  [ "$history_window" = 1 ] && history_mode=window
  [ "$isolated_state" = 1 ] && history_mode=isolated
  history_root=$(mktemp -d "${TMPDIR:-/tmp}/harness-sandbox-root.XXXXXX")
  for d in "${root_dirs[@]}" "$hist_store" "${hist_ro_dirs[@]}" "${shared_dirs[@]}"; do mkdir -p "$history_root/$d"; done
  for f in "${root_files[@]}"; do echo '{}' >"$history_root/$f"; done
  declare -a hist_files=( "${hist_creds[@]}" "${hist_ro[@]}" )
  [ "$inject" = 1 ] && [ -n "$A_INJECT_CONFIG" ] && hist_files+=( "$A_INJECT_CONFIG" )
  declare -a inj_ro=()
  if [ "$inject" = 1 ] && [ "$history_window" != 1 ] && [ "$isolated_state" != 1 ]; then
    for f in "${A_INJECT_COPY[@]}"; do
      [ -f "$HOME_DIR/$f" ] || continue
      mkdir -p "$(dirname "$history_root/$f")"
      cp "$HOME_DIR/$f" "$history_root/$f" && chmod 600 "$history_root/$f"
    done
    for x in "${A_INJECT_RO[@]}"; do
      if [ -d "$HOME_DIR/$x" ]; then mkdir -p "$history_root/$x"
      elif [ -f "$HOME_DIR/$x" ]; then mkdir -p "$(dirname "$history_root/$x")"; : >"$history_root/$x"
      else continue; fi
      inj_ro+=( "$x" )
    done
    # One line per synced file for the reaper: helper, copy, host, state, keys.
    # The state sits at the root's top level, which the container never sees.
    sync_helper="$(dirname "$(readlink -f "$0")")/config_sync.py"
    n=0
    # Under firecracker nothing goes back (spec Req 5): the VM's copy is on
    # its state disk, never this one.
    [ "$runtime" = firecracker ] && A_INJECT_SYNC=()
    for e in "${A_INJECT_SYNC[@]}"; do
      rel="${e%%:*}" keys="${e#*:}" st="$history_root/sync-$n.json"
      [ -f "$history_root/$rel" ] || continue
      python3 "$sync_helper" --init --copy "$history_root/$rel" --host "$HOME_DIR/$rel" --state "$st" --keys "$keys"
      sync_spec+="$sync_helper"$'\t'"$history_root/$rel"$'\t'"$HOME_DIR/$rel"$'\t'"$st"$'\t'"$keys"$'\n'
      n=$((n + 1))
    done
  fi
  for f in "${hist_files[@]}"; do mkdir -p "$(dirname "$history_root/$f")"; : >"$history_root/$f"; done
  # The seed: for each of the root's entries, the seed's copy of it.
  # Followed symlinks: the container could not follow one to a host path.
  if [ -n "$isolated_seed" ]; then
    for x in "${root_dirs[@]}" "${root_files[@]}"; do
      if [ -d "$isolated_seed/$x" ]; then cp -RL -- "$isolated_seed/$x/." "$history_root/$x/"
      elif [ -e "$isolated_seed/$x" ]; then cp -L -- "$isolated_seed/$x" "$history_root/$x"
      else continue; fi || {
        if [ -n "${relay_pid:-}" ]; then kill "$relay_pid" 2>/dev/null || true; fi
        if [ -n "$relay_dir" ]; then rm -rf -- "$relay_dir"; fi
        rm -rf -- "$history_root"
        echo "[agent-in-podman] HARNESS_SANDBOX_ISOLATED_SEED: cannot copy $isolated_seed/$x (above)" >&2
        exit 2
      }
    done
  fi
  # Parents before what sits inside them: the config root, then the window in it.
  for x in "${root_dirs[@]}" "${root_files[@]}"; do AUTH+=( -v "$history_root/$x:$AGENT_HOME/$x" ); done
  # Not under firecracker: no conversation enters the VM (spec Req 5).
  if [ "$isolated_state" != 1 ] && [ "$runtime" != firecracker ]; then
    mkdir -p "$HOME_DIR/$hist_store"
    AUTH+=( -v "$hist_src:$AGENT_HOME/$hist_store" )
  fi
  for f in "${hist_creds[@]}"; do AUTH+=( -v "$HOME_DIR/$f:$AGENT_HOME/$f" ); done
  for f in "${hist_ro[@]}" "${hist_ro_dirs[@]}"; do AUTH+=( -v "$HOME_DIR/$f:$AGENT_HOME/$f:ro" ); done
  for d in "${shared_dirs[@]}"; do mkdir -p "$HOME_DIR/$d"; AUTH+=( -v "$HOME_DIR/$d:$AGENT_HOME/$d" ); done
  for x in "${inj_ro[@]}"; do AUTH+=( -v "$HOME_DIR/$x:$AGENT_HOME/$x:ro" ); done
  if [ "$inject" = 1 ]; then
    for e in "${A_INJECT_ENV[@]}"; do AUTH+=( --env "$e" ); done
    AUTH+=( --env SANDBOX_INJECT_PORT="$inject_port" )
    if [ "$A_INJECT_VIA" = relay ]; then
      for e in "${relay_env[@]}"; do AUTH+=( --env "$e" ); done
      AUTH+=( -v "$relay_dir/sock:/run/harness-relay/sock"
              --env SANDBOX_INJECT_UPSTREAM=unix:/run/harness-relay/sock )
      [ -n "${HARNESS_SANDBOX_RELAY_SOCKET:-}" ] && AUTH+=( --env SANDBOX_INJECT_WEB_SEARCH="$web_search" )
    else
      # Outside every directory the container sees, so the agent cannot
      # rewrite it; the reaper removes it with the root.
      mv "$inject_cfg" "$history_root/inject-config"
      AUTH+=( -v "$history_root/inject-config:$AGENT_HOME/$A_INJECT_CONFIG:ro"
              --env SANDBOX_INJECT_UPSTREAM="$inject_upstream"
              --env SANDBOX_INJECT_ALLOW="$inject_allow"
              --env SANDBOX_INJECT_WEB_SEARCH="$web_search"
              --env SANDBOX_INJECT_KEY )
    fi
  fi
  if [ "$A_HISTORY_SEED" = 1 ] && [ "$token_auth" != 1 ]; then
    AUTH+=( --env SANDBOX_SEED_CONFIG=1 --env SANDBOX_SEED_PROJECTS="$(printf '%s\n' "${SEED_PATHS[@]}")" )
  fi
fi
# The VM gets no conversation store at all (spec Req 5): nothing shared.
if [ "$runtime" = firecracker ] && [ "$history_mode" = shared ]; then history_mode=none; fi
# The relay socket is a host unix socket; runsc refuses to connect to one
# unless told (its default is host-uds=none: measured ConnectionRefusedError).
if [ "$runtime" = gvisor ] && [ -n "$relay_dir" ]; then
  PODMAN_GLOBAL+=( --runtime-flag host-uds=open )
fi

# Pure pass-through: claude args (incl. --dangerously-skip-permissions, which the
# runner forwards via --agent-args / session new --agent-arg) arrive in "$@". The
# container is the confinement boundary; the runner owns claude's arg policy.
#
# TTY: the runner runs every session in a PTY (exec.ExecuteCommand
# ptyEnabled=true), `session new --oneshot` included, so under the runner our
# stdin is a terminal — allocate one inside the container too (-t), else
# claude's TUI aborts with "stdin is not a TTY". -t stays gated on stdin being
# a terminal for a direct invocation from a pipe, where -t would corrupt the
# piped byte stream.
declare -a TTY=()
[ -t 0 ] && TTY=( -t )

# harness control plane (default ON; --omit-harness-cli disables). The runner
# already set HARNESS_* in OUR env and put harness-cli on PATH — forward both in
# so the confined agent can still open sessions / agentboard / file-transfer. What it
# dials (the server, or a listening runner's proxy port) is reached as the loopback
# forward below arranges.
#
# Control-plane authority is server-enforced via capabilities, not by what's
# in the container: use `session new --caps none` (or other restricted sets) when
# spawning this sandboxed task to close specific control-plane operations
# (spawn, file_read/write, forward, exec_view/cowrite/control, ...) server-side.
#
# The bridged binary is FROZEN for the container's lifetime. This is a
# single-FILE bind mount, so the container holds the inode that existed at
# `podman run` time; `make build` writes a replacement and the running
# container keeps the old, now-unlinked one — the rebuild is invisible to it,
# not merely delayed. Measured 2026-08-18: a long-running sandbox task reported
# harness-cli mtime 04:38 and a 692-line embedded skill while the host was at
# 04:50 / 720 lines, and a container started at that moment saw 04:50 / 720.
# That matters because harness-cli carries the agent skills (`harness-cli
# skill`), so a confined agent can be reading guidance several commits old.
# It can at least SAY which: `harness-cli version` prints the commit the binary
# was built from (go build stamps vcs.* into it), and the sandbox task read
# exactly that from inside a container with no go and no strings. What it
# cannot do is judge whether that commit is current — the repo's HEAD is not
# visible from in there — so the revision has to be compared against a peer or
# the operator. Only a NEW container picks up a rebuild.
# The HARNESS_* names the agent gets, one per line in env order; both
# runtimes pass these (podman by --env NAME, firecracker by name in its run
# config, the value read by sandbox-vm from its own environment).
bridged_env_names() {
  local name
  while IFS='=' read -r name _; do
    case "$name" in
      # Host paths are not container mounts: the container has no such path.
      # The seed and the run archive besides: where its own record is kept
      # is not the agent's to know.
      HARNESS_MEMORY_DIR|HARNESS_SANDBOX_MEMORY_ROOTS|HARNESS_SANDBOX_TOOLCHAINS) ;;
      HARNESS_SANDBOX_ISOLATED_SEED|HARNESS_SANDBOX_RUN_ARCHIVE) ;;
      # The external relay's socket is a path on this machine too (tunnel design).
      HARNESS_SANDBOX_RELAY_SOCKET) ;;
      # Passed by value below, once the loopback forward has decided it.
      HARNESS_SERVER_CID) ;;
      HARNESS_PROXY_VIA_RUNNER) [ -n "$via" ] || printf '%s\n' "$name" ;;
      HARNESS_*) printf '%s\n' "$name" ;;
    esac
  done < <(env)
}
declare -a CLI=()
if [ "$bridge_cli" = 1 ]; then
  CLI+=( -v "$(readlink -f "$hcli"):/usr/local/bin/harness-cli:ro" )
  while IFS= read -r name; do CLI+=( --env "$name" ); done < <(bridged_env_names)
fi

# The hosts the agent may reach. Under injection its own API host is reached by
# the injector (the proxy uid, which L3 lets out anywhere), not by the agent:
# measured 2026-10-29, pi answered through the injector with openrouter.ai
# absent from the list and no DENY logged. Every entry of the two injected
# agents' A_DOMAINS is that API path (and claude's login endpoints, which only
# the host's claude uses now), so the list drops whole; leaving it would let the
# agent reach the provider directly for nothing but a way out.
# HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT> (the runner's env) replaces the agent
# table's A_DOMAINS for that agent; set but empty = none. Per agent, because
# one runner carries several sandboxed agents. Injection below still empties
# the list; --allow-domain still adds to it.
agent_domains_var="HARNESS_SANDBOX_AGENT_DOMAINS_${agent_env}"
agent_domains_set=""
if [ "$fw_on" = 1 ] && [ -n "${!agent_domains_var+x}" ]; then
  agent_domains_set=1
  IFS=, read -r -a _ad <<<"${!agent_domains_var}"
  A_DOMAINS=""
  for d in "${_ad[@]}"; do
    d="${d//[[:space:]]/}"
    [ -n "$d" ] || continue
    check_allow_entry "$d" "$agent_domains_var" || exit 2
    A_DOMAINS="${A_DOMAINS:+$A_DOMAINS,}$d"
  done
fi
[ "$inject" = 1 ] && A_DOMAINS=""
agent_domains_shown="${A_DOMAINS:-none}"
allow_extra=""
if [ "${#allow_domains[@]}" -gt 0 ]; then
  allow_extra=$(IFS=,; printf %s "${allow_domains[*]}")
  A_DOMAINS="${A_DOMAINS:+$A_DOMAINS,}$allow_extra"
fi

# A server on the host's LOOPBACK (scripts/local-harness.py, dummy-harness) is
# out of reach as-is: in here 127.0.0.1 is the container's own loopback, and
# pasta's host.containers.internal reaches the host's LAN address, not its
# loopback (measured 2026-12-01, podman 6.2.1: both refused against a listener
# on the host's 127.0.0.1; the LAN address answered only a 0.0.0.0 bind). pasta's
# -T (-U for udp) forwards ONE port of the container's loopback to the host's,
# so the CID needs no rewrite and nothing else on the host's loopback opens up
# (measured: the forwarded port answered, :22 stayed refused, and egress and DNS
# were unchanged). Both firewall modes already accept everything on lo.
#
# Under gVisor -T reaches nothing: its netstack owns the sandbox's loopback, so
# pasta's listener in the namespace is never reached (measured: refused). runsc
# --network=host would, by handing networking back to the host kernel, which is
# what the runtime is there to avoid. Instead pasta's --map-host-loopback makes
# one link-local address mean the host's loopback; traffic to it leaves gVisor's
# netstack like any other and pasta translates it (measured under runsc: the
# server port answered, egress unchanged). That address reaches EVERY port on
# the host's loopback (measured: an unrelated 127.0.0.1 listener answered too),
# so the one-port limit is the firewall's carve-out — the same iptables rule
# that limits a LAN server to its port — and the proxy never connects to
# 169.254.0.0/16 (dialguard.go), a literal or a name that resolves there; until
# 2026-12-22 an --allow-domain naming the address did. Hence only with a firewall: under
# --no-firewall it warns and forwards nothing. 169.254.1.2 is podman's
# host.containers.internal, so the next address is used.
loopback_map_addr=169.254.1.3
container_cid="$cid"
declare -a NET=()
# Not under firecracker: its guest reaches the server through the netns
# (below), and the container loopback this forwards to does not exist there.
if [ "$bridge_cli" = 1 ] && [ -n "$server_port" ] && [ "$runtime" != firecracker ] && [ "$no_network" != 1 ]; then
  case "$server_ip" in
    127.*|localhost|'[::1]')
      reserved=""
      [ "$fw_mode" = proxy ] && [ "$server_port" = 18080 ] && reserved="the egress proxy"
      [ "$inject" = 1 ] && [ "$server_port" = "$inject_port" ] && reserved="the credential injector"
      if [ "$runtime" = gvisor ]; then
        if [ "$fw_mode" = none ]; then
          echo "[agent-in-podman] warning: $dial_what is on the host's loopback ($server_ip:$server_port); under --runtime=gvisor it is reachable only through a firewall that limits the host's loopback to that port, and --no-firewall has none, so harness-cli in this task will not connect" >&2
        elif [ "$server_ip" = '[::1]' ]; then
          echo "[agent-in-podman] warning: $dial_what is on the host's IPv6 loopback, which --runtime=gvisor's loopback mapping (IPv4) does not reach; harness-cli in this task will not connect" >&2
        else
          NET=( --network "pasta:--map-host-loopback,$loopback_map_addr" )
          container_cid="${cid%%:*}:$loopback_map_addr:$server_port-${cid##*-}"
          server_ip="$loopback_map_addr"
        fi
      elif [ -n "$reserved" ]; then
        echo "[agent-in-podman] the loopback port $server_port of $dial_what is the one $reserved listens on inside the container; use another port" >&2
        exit 2
      else
        case "$server_proto" in
          udp) NET=( --network "pasta:-U,$server_port" ) ;;
          *)   NET=( --network "pasta:-T,$server_port" ) ;;
        esac
      fi ;;
  esac
fi

if [ "$bridge_cli" = 1 ] && [ -n "$cid" ]; then
  if [ -n "$via" ]; then
    CLI+=( --env "HARNESS_PROXY_VIA_RUNNER=$container_cid" )
    if [ -n "${HARNESS_SERVER_CID:-}" ]; then CLI+=( --env "HARNESS_SERVER_CID=$HARNESS_SERVER_CID" ); fi
  else
    CLI+=( --env "HARNESS_SERVER_CID=$container_cid" )
  fi
fi

# Firecracker: the guest reaches the server through one forward rule of the
# run's netns (sandbox-vm), at the server's IPv4 or, for a server on the
# host's 127.0.0.1, at the netns gateway, which pasta maps to it (spec §2
# row 12). An address of this host itself is local inside
# that netns (pasta gives it a copy of the host's address), so it is not
# forwardable; neither is a name (the guest has no DNS) or IPv6. Those warn
# and forward nothing, as --runtime=gvisor does for what it cannot reach.
fc_server="" fc_server_shown=""
if [ "$runtime" = firecracker ] && [ "$bridge_cli" = 1 ] && [ -n "$cid" ]; then
  fc_why="" fc_ip="" fc_loop=0
  if [ -z "$server_port" ]; then
    fc_why="no port in it"
  else
    case "$server_ip" in
      # pasta maps the gateway to the host's 127.0.0.1 alone: another
      # loopback address would land on whatever listens there.
      127.0.0.1|localhost) fc_loop=1 ;;
      127.*) fc_why="a loopback address other than 127.0.0.1, which the VM reaches only as 127.0.0.1" ;;
      *)
        if [[ ! "$server_ip" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]]; then
          fc_why="not an IPv4 address"
        elif ip -4 -o addr show 2>/dev/null | awk '{ sub("/.*", "", $4); print $4 }' | grep -qxF -- "$server_ip"; then
          fc_why="an address of this host, which the VM's network namespace holds itself"
        else
          fc_ip="$server_ip"
        fi ;;
    esac
  fi
  if [ -n "$fc_why" ]; then
    echo "[agent-in-podman] warning: the harness server's address $server_hostport cannot be forwarded into the VM ($fc_why; an IPv4 address or the host's IPv4 loopback only); harness-cli in this task will not connect" >&2
  else
    fc_server="${cid%%:*} $server_proto ${fc_ip:--} $server_port ${cid##*-} $fc_loop"
    fc_server_shown="$server_proto/$server_port"
  fi
fi

# Egress firewall (on unless --no-firewall). Start as container-root with the
# caps the iptables setup needs; the entrypoint applies the allowlist then drops
# to the keep-id host user to run claude. The harness server (server_* above) is
# allowlisted so the bridged harness-cli still reaches it — and only then: under
# --omit-harness-cli nothing in the container has a reason to dial it, so the
# firewall scripts get no server and open no port for it.
declare -a FW=()
if [ "$no_network" = 1 ]; then
  # Nothing to set up as root, so the container runs as the host user from its
  # first process, as under --no-firewall.
  FW=( --network=none --env SANDBOX_NO_NETWORK=1 )
  for e in "${A_FW_ENV[@]}"; do FW+=( --env "$e" ); done
elif [ "$harness_only" = 1 ]; then
  FW=(
    --user 0
    --cap-add=NET_ADMIN --cap-add=NET_RAW
    --env DROP_UID="$(id -u)" --env DROP_GID="$(id -g)"
    --env SANDBOX_HARNESS_ONLY=1
    --env SANDBOX_SERVER_IP="$server_ip"
    --env SANDBOX_SERVER_PORT="$server_port"
    --env SANDBOX_SERVER_PROTO="$server_proto"
    --entrypoint /usr/local/bin/sandbox-entrypoint.sh
  )
  for e in "${A_FW_ENV[@]}"; do FW+=( --env "$e" ); done
  if [ "$runtime" = gvisor ]; then FW+=( --env SANDBOX_RUNTIME=gvisor ); fi
elif [ "$fw_on" = 1 ]; then
  fw_server_ip="" fw_server_port=""
  [ "$bridge_cli" = 1 ] && fw_server_ip="$server_ip" fw_server_port="$server_port"
  FW=(
    --user 0
    --cap-add=NET_ADMIN --cap-add=NET_RAW
    --env DROP_UID="$(id -u)" --env DROP_GID="$(id -g)"
    --env SANDBOX_SERVER_IP="$fw_server_ip"
    --env SANDBOX_SERVER_PORT="$fw_server_port"
    --env SANDBOX_SERVER_PROTO="$server_proto"
    # Disable claude's non-essential egress (telemetry → datadog, statsig
    # feature-flags, auto-update, error reporting). Verified A/B that this drops
    # http-intake.logs.us5.datadoghq.com etc. — so neither the allowlist nor the
    # proxy needs those telemetry CDNs, and fail-closed won't stall on them.
    # (claude's A_FW_ENV, below; --nonessential-traffic leaves it out.)
    --entrypoint /usr/local/bin/sandbox-entrypoint.sh
  )
  # Per-agent: the telemetry-silencing env (so a fail-closed allowlist needn't
  # include those CDNs) and the agent's own endpoints, which BOTH firewall
  # modes read instead of carrying a hard-coded provider list.
  for e in "${A_FW_ENV[@]}"; do FW+=( --env "$e" ); done
  FW+=( --env SANDBOX_AGENT_DOMAINS="$A_DOMAINS" )
  if [ -n "$allow_net_spec" ]; then FW+=( --env SANDBOX_PROXY_ALLOW_NET="$allow_net_spec" ); fi
  # The firewall script picks its iptables backend and final rules from this.
  if [ "$runtime" = gvisor ]; then FW+=( --env SANDBOX_RUNTIME=gvisor ); fi
  [ "$default_domains" = 1 ] || FW+=( --env SANDBOX_NO_DEFAULT_DOMAINS=1 )
  if [ "$fw_mode" = proxy ]; then
    FW+=( --env SANDBOX_FIREWALL_PROXY=1 )
    # Extend the proxy's domain allowlist (comma-separated) for WebFetch research
    # targets via SANDBOX_PROXY_ALLOW in the runner's env.
    [ -n "${SANDBOX_PROXY_ALLOW:-}" ] && FW+=( --env SANDBOX_PROXY_ALLOW="$SANDBOX_PROXY_ALLOW" )
    if [ -n "$proxy_log" ]; then
      # Created here, as the host user, so the bind mount has a FILE to land on
      # (podman would otherwise create a directory). Truncated, not appended:
      # the agent can read the bind-mounted file, and a resumed task reuses its
      # path, so appending let every incarnation read the earlier ones' traffic
      # and grew the file without bound.
      if ! echo "$(date "+%F %T") agent=$AGENT task=${HARNESS_TASK_ID:-?}" >"$proxy_log"; then
        echo "[agent-in-podman] proxy log: cannot write $proxy_log (--no-proxy-log keeps it on stderr)" >&2
        exit 2
      fi
      # Two mounts of the one file. The entrypoint opens the proxy's stderr as
      # container root from the first, which sits in a tmpfs only root may
      # enter; the agent reads the second, read-only. A single rw mount let the
      # agent — the file's owner under keep-id — truncate it and write lines of
      # its own (measured 2026-12-05), and nothing in here needs to write it by
      # path.
      proxy_log_real=$(readlink -f "$proxy_log")
      FW+=( --mount type=tmpfs,destination=/run/sandbox-proxy,tmpfs-mode=0700
            -v "$proxy_log_real:/run/sandbox-proxy/proxy.log"
            -v "$proxy_log_real:/run/sandbox-proxy.log:ro"
            --env SANDBOX_PROXY_LOG=/run/sandbox-proxy/proxy.log )
    fi
  else
    FW+=( --env SANDBOX_FIREWALL=1 )
  fi
fi

# Host binary bridge: every agent but bash runs the host's own binary,
# bind-mounted read-only, so it is the host's auto-updated version. The image
# carries no agent: its npm-installed claude went stale within days and was
# removed (2026-12-04). Measured 2026-08-18 that all three host binaries run on the
# image's glibc 2.36: claude (Bun ELF), agy (glibc-dynamic, 197MB) and codex
# (static-pie musl, so libc-independent by construction); opencode (Bun ELF,
# Arch-packaged) added 2026-08-19 and likewise runs there.
# DISABLE_AUTOUPDATER (claude's A_ALWAYS_ENV) silences update attempts: the ro
# mount can't be replaced.
#
# A missing host binary is a hard error. Falling through would exec a container
# path that does not exist, which surfaces as an opaque podman/exec failure
# several layers from the actual cause.
declare -a HOSTBIN=()
for e in "${A_ALWAYS_ENV[@]}"; do HOSTBIN+=( --env "$e" ); done
agent_src="image"
if [ -n "$A_HOST_BIN" ]; then
  hbin="$(readlink -f "$A_HOST_BIN" 2>/dev/null || true)"
  if [ -n "$hbin" ] && [ -x "$hbin" ]; then
    if ! bin_files=$(python3 "$sandbox_dir/../agent_binaries.py" "$AGENT" "$hbin"); then
      echo "[agent-in-podman] $AGENT: cannot tell which files to mount (above)" >&2
      exit 2
    fi
    while IFS=$'\t' read -r bin_file bin_name; do
      [ "$bin_name" = "$AGENT" ] && bin_name=$(basename "$A_CONTAINER_BIN")
      HOSTBIN+=( -v "$bin_file:$(dirname "$A_CONTAINER_BIN")/$bin_name:ro" )
    done <<<"$bin_files"
    agent_src="host:$(basename "$hbin")"
  else
    echo "[agent-in-podman] $AGENT: no host binary at $A_HOST_BIN" >&2
    exit 2
  fi
elif [ "$A_IMAGE_BIN" != 1 ] && [ "${#A_RO_MOUNTS[@]}" -eq 0 ]; then
  echo "[agent-in-podman] $AGENT: no host binary" >&2
  exit 2
fi
for m in "${A_RO_MOUNTS[@]}"; do
  HOSTBIN+=( -v "$m:$m:ro" )
  agent_src="host:$m"
done

# User namespaces (denied unless --allow-userns). podman's default seccomp
# profile lets the agent create them, nested as deep as it likes, and each one
# hands it CAP_SYS_ADMIN over kernel code an unprivileged process otherwise
# cannot reach. The container gets podman's own profile with only that removed
# (seccomp_profile.py), derived afresh per start so it follows podman upgrades.
# No profile to derive from is a refusal, not a start without one.
userns_mode=allow
declare -a SECCOMP=()
seccomp_file=""
# Under firecracker the agent's namespaces are the guest kernel's; podman's
# profile has nothing to confine.
[ "$runtime" = firecracker ] && userns_mode=guest
if [ "$allow_userns" != 1 ] && [ "$runtime" != firecracker ]; then
  seccomp_base=$(podman info --format '{{.Host.Security.SECCOMPProfilePath}}' || true)
  if [ ! -f "$seccomp_base" ]; then
    echo "[agent-in-podman] podman names no seccomp profile file ('$seccomp_base') to deny user namespaces in; --allow-userns starts without that" >&2
    exit 2
  fi
  seccomp_file=$(mktemp "${TMPDIR:-/tmp}/sandbox-seccomp.XXXXXX")
  if ! python3 "$(dirname "$(readlink -f "$0")")/seccomp_profile.py" "$seccomp_base" >"$seccomp_file"; then
    rm -f "$seccomp_file"
    echo "[agent-in-podman] cannot derive a seccomp profile from $seccomp_base; --allow-userns starts without that" >&2
    exit 2
  fi
  SECCOMP=( --security-opt "seccomp=$seccomp_file" )
  userns_mode=deny
fi

# Toolchain mounts/env/PATH (--toolchain). Resolved last, so a refusal happens
# before the container starts; the helper prints NUL-separated podman argv
# tokens. The base PATH comes from the image so the toolchain's prefix lands in
# front of the PATH the image already sets.
declare -a TC=()
if [ -n "$toolchain_names" ]; then
  tc_base_path=$(podman image inspect "$IMAGE" \
    --format '{{range .Config.Env}}{{println .}}{{end}}' 2>/dev/null | sed -n 's/^PATH=//p' | head -1) || true
  [ -n "$tc_base_path" ] || tc_base_path="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
  tc_file=$(mktemp "${TMPDIR:-/tmp}/sandbox-toolchain.XXXXXX") || exit 2
  # {CPUS} in an entry's env: the CPU limit rounded up. gVisor shows the agent
  # the host's CPU count whatever the quota (measured 2026-12-05), so a tool
  # told nothing starts one job per host CPU against it.
  declare -a tc_cpus=()
  if [ -n "$cpu_jobs" ]; then tc_cpus=( --cpus "$cpu_jobs" ); fi
  # The shared cache is written by every sandbox of this host, so under
  # --no-network and --harness-only it would carry output to one that has a network: this run gets
  # its own, removed with the container.
  tc_cache="$harness_cache_dir/sandbox"
  if [ "$sealed" = 1 ]; then
    mkdir -p "$tc_cache/no-network"
    task_cache=$(mktemp -d "$tc_cache/no-network/run.XXXXXX")
    tc_cache="$task_cache"
  fi
  if ! python3 "$sandbox_dir/toolchain.py" --config "$toolchain_config" \
      --name "$toolchain_names" --container-path "$tc_base_path" "${tc_cpus[@]}" \
      --cache "$tc_cache" >"$tc_file"; then
    rm -f "$tc_file"
    exit 2
  fi
  mapfile -d '' -t TC < "$tc_file"
  rm -f "$tc_file"
fi

# Container memory bound. Without one the container may consume host memory
# until the host OOM killer fires, and the kernel picks the runner's own process
# (measured 2026-11-22, oom_score_adj=200) rather than the compiler. A measured
# cold `go build ./...` peaks near 0.9 GB and the agent itself ~0.6 GB, so 3g
# leaves headroom while still bounding the blast radius. HARNESS_SANDBOX_MEMORY
# overrides; "none" removes the bound.
# Under --runtime=gvisor the bound is the systemd scope set up with the runtime
# above, and --memory is not passed.
declare -a MEMLIMIT=()
if [ "$runtime" = runc ] && [ -n "$mem_limit" ] && [ "$mem_limit" != none ]; then
  MEMLIMIT=( --memory "$mem_limit" --memory-swap "$mem_limit" )
fi
# CPU and process limits under runc (under gVisor: the scope above, or nothing).
if [ "$runtime" = runc ]; then
  if [ -n "$cpu_limit" ]; then MEMLIMIT+=( --cpus "$cpu_limit" ); fi
  if [ -n "$pids_limit" ]; then MEMLIMIT+=( --pids-limit "$pids_limit" ); fi
fi

# Host HTTP services: start the host pipe (validated above). Last before the
# summary, so no refusal can come after it; its own failure removes what this
# run created so far. The pipe exits with this pid and removes its sockets;
# the reaper removes the directory.
# The run's archive directory. A name already taken (the same task started
# twice in one second) gets a suffix rather than a shared directory.
run_dir=""
if [ -n "$run_archive" ]; then
  run_base="$run_archive/${HARNESS_TASK_ID:-pid$$}-$(date -u +%Y%m%dT%H%M%SZ)"
  for sfx in "" -2 -3 -4 -5 -6 -7 -8 -9; do
    if (umask 077 && mkdir -- "$run_base$sfx") 2>/dev/null; then run_dir="$run_base$sfx"; break; fi
  done
  if [ -z "$run_dir" ]; then
    undo_created
    echo "[agent-in-podman] HARNESS_SANDBOX_RUN_ARCHIVE: cannot make $run_base (or a suffixed one)" >&2
    exit 2
  fi
fi

host_http_dir=""
declare -a HOSTHTTP=()
if [ -n "$host_http_spec" ]; then
  host_http_dir=$(mktemp -d "${TMPDIR:-/tmp}/harness-sandbox-hosthttp.XXXXXX")
  host_pipe_log="${TMPDIR:-/tmp}/sandbox-host-pipe-${HARNESS_TASK_ID:-$$}.log"
  declare -a capture=()
  [ -n "$run_dir" ] && capture=( --capture "$run_dir/host-http" )
  "$relay_bin" host-pipe --parent-pid "$$" --dir "$host_http_dir" --spec "$host_http_spec" "${capture[@]}" </dev/null >"$host_pipe_log" 2>&1 &
  host_pipe_pid=$!
  hh_up=0
  for _ in $(seq 1 50); do
    hh_up=1
    for p in "${host_http_ports[@]}"; do [ -S "$host_http_dir/$p.sock" ] || hh_up=0; done
    [ "$hh_up" = 1 ] && break
    kill -0 "$host_pipe_pid" 2>/dev/null || break
    sleep 0.1
  done
  if [ "$hh_up" != 1 ]; then
    kill "$host_pipe_pid" 2>/dev/null || true
    undo_created
    rm -rf -- "$host_http_dir"
    echo "[agent-in-podman] HARNESS_SANDBOX_HOST_HTTP: the host pipe did not start ($(tail -n 1 "$host_pipe_log" 2>/dev/null))" >&2
    exit 2
  fi
  HOSTHTTP=( --env SANDBOX_HOST_HTTP="$host_http_spec" )
  for p in "${host_http_ports[@]}"; do
    HOSTHTTP+=( -v "$host_http_dir/$p.sock:/run/harness-host-http/$p.sock" )
  done
  # runsc refuses a host unix socket unless told; the relay may have said so.
  if [ "$runtime" = gvisor ] && [ -z "$relay_dir" ]; then
    PODMAN_GLOBAL+=( --runtime-flag host-uds=open )
  fi
fi

# One-line summary of the chosen modes → the runner log (token VALUE never shown).
conf_summary=""
[ "$sandbox_conf_count" -gt 0 ] && conf_summary=" conf=$sandbox_conf_count"
summary_line="[agent-in-podman] agent=$AGENT${conf_summary} auth=$auth_mode$([ "$inject" = 1 ] && echo " web-search=$web_search") firewall=$fw_mode harness-cli=$([ "$bridge_cli" = 1 ] && echo on || echo off) bin=$agent_src image=$IMAGE history=$history_mode memory=$memory_mode userns=$userns_mode mem=${mem_limit:-none}$mem_note${cpu_limit:+ cpus=$cpu_limit}${pids_shown:+ pids=$pids_shown} runtime=$runtime${fc_summary:-}${git_mode:+ git=$git_mode}${writable_shown:+ writable=$writable_shown}${NET:+ server-forward=$server_proto/$server_port}${fc_server_shown:+ server-forward=$fc_server_shown}${host_http_spec:+ host-http=$host_http_spec}$([ "$fw_on" = 1 ] && { [ "$default_domains" = 1 ] && echo " default-domains=on" || echo " default-domains=off"; })${nonessential_shown:+ disable-nonessential-traffic=$nonessential_shown}${agent_domains_set:+ agent-domains=$agent_domains_shown}${toolchain_names:+ toolchain=$toolchain_names}${allow_extra:+ allow+=$allow_extra}${allow_net_spec:+ allow-net=$allow_net_spec}${proxy_log:+ proxy-log=$proxy_log}$(if [ "$isolated_state" = 1 ] || [ -n "$run_dir" ]; then echo " archive=${run_dir:-none}"; fi)"
echo "$summary_line" >&2
if [ -n "$run_dir" ]; then printf '%s\nstart %s\n' "$summary_line" "$(date -u +%FT%TZ)" >"$run_dir/run.txt"; fi

# Container lifecycle. We MUST `exec` podman so it stays the foreground owner of
# the TTY — otherwise interactive keystrokes never reach claude. But with exec,
# when the runner kills this process the podman client dies while conmon keeps the
# container (and its claude) alive — orphaned, accumulating across --continue
# re-spawns. So fork a detached reaper that force-removes the container (via
# --cidfile) once this process is gone. It polls, so it catches even SIGKILL
# (which a trap can't), and it never touches the terminal (stdin /dev/null), so it
# doesn't interfere with claude's TTY input.
#
# setsid is load-bearing: the runner starts this script as a PTY session leader,
# and a plain `( ... ) &` subshell stays in the leader's session + foreground
# process group — when the leader (the exec'd podman client) dies, the kernel
# HUPs that whole foreground group and the reaper dies BEFORE its podman rm ever
# runs (observed 2026-06-12: 8 orphaned containers, each with its cidfile still
# in /tmp because the trailing rm never executed). Redirecting stdio is not
# detaching; only a new session escapes the PTY hangup.
# The retry budget is ~60s, not a few seconds: right after the podman client
# dies, the container goes through a stop/cleanup window during which
# `podman rm -f` blocks or fails ("Stopping" state / cleanup lock); observed
# live 2026-06-13 — six 0.3s-spaced attempts all lost to that window, while a
# manual rm ~90s later succeeded instantly. Each attempt is capped with
# `timeout 10` so a wedged podman call cannot pin the reaper forever.
# The budget bounds only what waits for it (the run archive, the per-run
# files), not the container: the agent in it must not outlive its task. Measured
# 2027-01-01, four tasks of one host ending at once: every rm timed out for 60s,
# the reaper gave up, and two agents worked on for 13 hours with nobody able to
# reach them. So the first failed rm is followed by a SIGKILL of everything in
# the container's own systemd scope, which needs none of podman's locks, and
# after the budget the rm is repeated until the container is gone.
# Reaper diagnostics go to a log, not /dev/null — when a container outlives
# its session anyway, the per-attempt podman errors there are the only
# post-mortem evidence of why.
#
# Inside a systemd service (the runner's unit) setsid is not enough: stopping or
# restarting the unit kills every process in its cgroup, and a new session does
# not leave it. The reaper died with the unit before it removed the container,
# the per-run root (the seed's copy included) or wrote the archive (measured
# 2026-12-05: run.txt with `start` only, no proxy.log, the root and a stopped
# container left behind). So there it runs in a systemd scope of its own, not
# bound to the unit, which outlives the stop and finishes the job. Without a
# user manager to make one, plain setsid as before.
# Firecracker: the rootfs (cached, from the image), the run directory for the
# VM's disks and sockets, the rescue directory a cancel may fill, and the run
# config sandbox-vm reads. The VM runs in place of podman (the exec below).
fc_run_dir="" fc_rescue="" fc_writable=""
if [ "$runtime" = firecracker ]; then
  fc_id="${HARNESS_TASK_ID:-pid$$}-$(date -u +%Y%m%dT%H%M%SZ)"
  fc_cache="$harness_cache_dir/sandbox/firecracker"
  image_id=$(podman image inspect --format '{{.Id}}' "$IMAGE" 2>/dev/null) || image_id=""
  if [ -z "$image_id" ]; then
    undo_created
    echo "[agent-in-podman] --runtime=firecracker: no image $IMAGE (scripts/sandbox/build.sh)" >&2
    exit 2
  fi
  if ! fc_rootfs=$("$vm_bin" rootfs --image "$image_id" --init "$vm_init" --cache "$fc_cache"); then
    undo_created
    echo "[agent-in-podman] --runtime=firecracker: building the rootfs from $IMAGE failed" >&2
    exit 2
  fi
  # One directory per run: the same task started twice in one second (a
  # quick resume) gets a suffix, never the other run's disks and staged home.
  fc_run_dir=""
  mkdir -p -- "$fc_cache/runs" || true
  for sfx in "" -2 -3 -4 -5 -6 -7 -8 -9; do
    if (umask 077 && mkdir -- "$fc_cache/runs/$fc_id$sfx") 2>/dev/null; then
      fc_id="$fc_id$sfx"
      fc_run_dir="$fc_cache/runs/$fc_id"
      break
    fi
  done
  if [ -z "$fc_run_dir" ]; then
    undo_created
    echo "[agent-in-podman] --runtime=firecracker: cannot make a run directory under $fc_cache/runs" >&2
    exit 2
  fi
  fc_rescue="$harness_state_dir/sandbox/rescue/$fc_id"
  # The receiver takes the --writable directories relative to the worktree.
  for w in "${WRITABLE[@]}"; do
    rel=$(python3 -c 'import os,sys; print(os.path.relpath(os.path.realpath(sys.argv[1]), os.path.realpath(sys.argv[2])))' "$w" "$WT")
    fc_writable="${fc_writable:+$fc_writable,}$rel"
  done
  # The proxy's allowlist inputs, as the podman path hands them to the
  # container's proxy (FW above).
  declare -a fc_proxy_env=() fc_env=()
  for ((i = 0; i < ${#FW[@]}; i++)); do
    if [ "${FW[$i]}" = --env ]; then
      case "${FW[$((i + 1))]}" in
        SANDBOX_AGENT_DOMAINS=*|SANDBOX_NO_DEFAULT_DOMAINS=*|SANDBOX_PROXY_ALLOW=*|SANDBOX_PROXY_ALLOW_NET=*) fc_proxy_env+=( "${FW[$((i + 1))]}" ) ;;
      esac
    fi
  done
  fc_env=( "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" "HOME=$AGENT_HOME"
           "SANDBOX_AGENT=$AGENT" "SANDBOX_AGENT_BIN=$A_CONTAINER_BIN" "SANDBOX_HISTORY=$history_mode"
           "SANDBOX_USERNS=$userns_mode" "${A_FW_ENV[@]}" )
  [ -t 0 ] && fc_env+=( "TERM=${TERM:-xterm}" )
  # What enters the VM per agent (spec D25): the lists the podman path built
  # (AUTH, HOSTBIN), translated (plan 2b ruling T5) into the state disk's
  # staged home, the guest's env, the proxy's env and by-name env, the relay
  # socket and the programs. A form this does not know stops the run.
  fc_bad() { undo_created; echo "[agent-in-podman] --runtime=firecracker: $1" >&2; exit 2; }
  declare -a fc_auth=( "${AUTH[@]}" ) fc_copy_src=() fc_copy_rel=() fc_prog_host=() fc_prog_guest=() fc_proxy_pass=()
  [ -n "${SANDBOX_VM_TEST_AUTH_EXTRA:-}" ] && fc_auth+=( "$SANDBOX_VM_TEST_AUTH_EXTRA" ) # test seam
  fc_relay="" fc_inject_port=0
  for ((i = 0; i < ${#fc_auth[@]}; i++)); do
    t="${fc_auth[$i]}" v="${fc_auth[$((i + 1))]:-}"
    case "$t" in
      -v)
        i=$((i + 1)); spec="${v%:ro}"; src="${spec%%:*}"; dst="${spec#*:}"
        case "$dst" in
          /run/harness-relay/sock) fc_relay="$src" ;;
          "$AGENT_HOME"/*) fc_copy_src+=( "$src" ); fc_copy_rel+=( "${dst#"$AGENT_HOME"/}" ) ;;
          *) fc_bad "cannot carry the mount $v into the VM" ;;
        esac ;;
      --env)
        i=$((i + 1))
        case "$v" in
          SANDBOX_INJECT_KEY) fc_proxy_pass+=( "$v" ) ;;
          SANDBOX_INJECT_UPSTREAM=*) fc_proxy_env+=( "$v" ); fc_inject_port="$inject_port" ;;
          SANDBOX_INJECT_*=*) fc_proxy_env+=( "$v" ) ;;
          *=*) fc_env+=( "$v" ) ;;
          *) fc_bad "cannot carry the environment name $v into the VM" ;;
        esac ;;
      *) fc_bad "cannot carry $t into the VM" ;;
    esac
  done
  for ((i = 0; i < ${#HOSTBIN[@]}; i++)); do
    t="${HOSTBIN[$i]}" v="${HOSTBIN[$((i + 1))]:-}"
    case "$t" in
      -v) i=$((i + 1)); spec="${v%:ro}"; fc_prog_host+=( "${spec%%:*}" ); fc_prog_guest+=( "${spec#*:}" ) ;;
      --env) i=$((i + 1)); fc_env+=( "$v" ) ;;
      *) fc_bad "cannot carry $t into the VM" ;;
    esac
  done
  # The staged home (plan 2b rulings T1, T2): copies, symlinks followed (the
  # guest could not follow one to a host path), bounded before copying. An
  # agent that keeps state gets one even when there is nothing to copy, so
  # its home in the guest is the user's (final review, I2).
  fc_state=""
  if [ "${#fc_copy_src[@]}" -gt 0 ] || [ "${#A_CONFIG_MOUNTS[@]}" -gt 0 ]; then
    fc_state="$fc_run_dir/home"
    mkdir -p -- "$fc_state" || fc_bad "cannot make $fc_state"
    # -l: every link counted, as cp follows each one (final review, I1).
    fc_total=0 fc_big=0 fc_big_rel=""
    for ((i = 0; i < ${#fc_copy_src[@]}; i++)); do
      n=$(du -sbLl -- "${fc_copy_src[$i]}" 2>/dev/null | cut -f1) || n=0
      fc_total=$((fc_total + ${n:-0}))
      if [ "${n:-0}" -gt "$fc_big" ]; then fc_big=$n fc_big_rel="${fc_copy_rel[$i]}"; fi
    done
    [ "$fc_total" -le $((4 << 30)) ] ||
      fc_bad "the agent's state to copy in is $((fc_total >> 20)) MiB, over 4096 MiB; the largest entry is ~/$fc_big_rel ($((fc_big >> 20)) MiB)"
    for ((i = 0; i < ${#fc_copy_src[@]}; i++)); do
      src="${fc_copy_src[$i]}" rel="${fc_copy_rel[$i]}" to="$fc_state/${fc_copy_rel[$i]}"
      mkdir -p -- "$(dirname -- "$to")" || fc_bad "cannot stage ~/$rel"
      # A link that leads nowhere is left out with a warning: under podman's
      # read-only mount it cost nothing (final review, M5).
      if [ ! -e "$src" ]; then
        echo "[agent-in-podman] warning: ~/$rel leads nowhere; left out of the VM" >&2
        continue
      fi
      if [ -d "$src" ]; then
        dangling=$(find -L "$src" -type l 2>/dev/null)
        if [ -n "$dangling" ]; then
          echo "[agent-in-podman] warning: $(printf '%s\n' "$dangling" | wc -l) link(s) under ~/$rel lead nowhere and are left out of the VM (first: $(printf '%s\n' "$dangling" | head -n1))" >&2
        fi
        python3 -c 'import shutil, sys; shutil.copytree(sys.argv[1], sys.argv[2], ignore_dangling_symlinks=True, dirs_exist_ok=True)' "$src" "$to"
      else
        cp -L -- "$src" "$to"
      fi || fc_bad "cannot copy $src into the VM's state (above)"
    done
    echo "[agent-in-podman] firecracker: state disk from ${#fc_copy_src[@]} entr$([ "${#fc_copy_src[@]}" = 1 ] && echo y || echo ies), $((fc_total >> 20)) MiB" >&2
  fi
  fc_lists="$fc_run_dir/lists"
  mkdir -p "$fc_lists"
  printf '%s\0' /usr/local/bin/sandbox-agent-launch.sh "$@" >"$fc_lists/argv"
  printf '%s\0' "${fc_env[@]}" >"$fc_lists/env"
  printf '%s\0' "${fc_proxy_env[@]}" >"$fc_lists/proxy_env"
  printf '%s\0' "${fc_proxy_pass[@]}" >"$fc_lists/proxy_pass_env"
  printf '%s\0' "${fc_prog_host[@]}" >"$fc_lists/prog_host"
  printf '%s\0' "${fc_prog_guest[@]}" >"$fc_lists/prog_guest"
  # harness-cli, and the HARNESS_* names (never their values: sandbox-vm
  # reads those from the environment this exec hands it).
  fc_hcli=""
  : >"$fc_lists/pass_env"
  if [ "$bridge_cli" = 1 ]; then
    fc_hcli=$(readlink -f "$hcli")
    bridged_env_names | tr '\n' '\0' >"$fc_lists/pass_env"
  fi
  if ! python3 - "$fc_run_dir" "$fc_lists" "$WT" "$common" "$fc_kernel" "$fc_bin" "$fc_rootfs" "$relay_bin" \
      "${proxy_log:-/dev/null}" "$fc_rescue" "${HARNESS_TASK_ID:-}" "$(id -u)" "$(id -g)" "$fc_vcpus" "$fc_mem_mib" \
      "$AGENT_HOME" "$fc_writable" "$fc_cache" "$fc_hcli" "$fc_server" "$fc_state" "$fc_relay" "$fc_inject_port" "$fc_sync" <<'PY'
import json, os, sys
(run_dir, lists, wt, common, kernel, fc, rootfs, proxy, proxy_log, rescue, task, uid, gid, vcpus, mem,
 home, writable, cache, hcli, server, state, relay, inject_port, sync_interval) = sys.argv[1:]
def nul(name):
    data = open(os.path.join(lists, name), "rb").read().decode()
    return [x for x in data.split("\0") if x] if data else []
c = {"run_dir": run_dir, "worktree": os.path.realpath(wt), "git_common": os.path.realpath(common),
     "kernel": os.path.abspath(kernel), "firecracker": os.path.abspath(fc), "rootfs": rootfs,
     "proxy_bin": os.path.realpath(proxy), "proxy_log": os.path.abspath(proxy_log), "rescue_dir": rescue,
     "task_id": task, "proxy_env": nul("proxy_env"), "env": nul("env"), "argv": nul("argv"),
     "writable": [w for w in writable.split(",") if w], "uid": int(uid), "gid": int(gid),
     "vcpus": int(vcpus), "mem_mib": int(mem), "proxy_port": 18080, "home": home, "byte_limit": 2 << 30,
     "cache": cache, "pass_env": nul("pass_env"),
     "programs": ([{"host": hcli, "guest": "/usr/local/bin/harness-cli"}] if hcli else [])
                 + [{"host": os.path.realpath(h), "guest": g} for h, g in zip(nul("prog_host"), nul("prog_guest"))],
     "state_dir": state, "relay_socket": relay, "inject_port": int(inject_port),
     "proxy_pass_env": nul("proxy_pass_env"), "sync_interval": int(sync_interval)}
if server:
    transport, proto, ip, port, ident, loop = server.split(" ")
    c["server"] = {"transport": transport, "proto": proto, "ip": "" if ip == "-" else ip, "port": int(port),
                   "id": ident, "host_loopback": loop == "1"}
with open(os.path.join(run_dir, "config.json"), "w") as f:
    json.dump(c, f)
PY
  then
    undo_created
    echo "[agent-in-podman] --runtime=firecracker: cannot write the run config" >&2
    exit 2
  fi
  rm -rf -- "$fc_lists"
fi

cidfile="$(mktemp -u "${TMPDIR:-/tmp}/sandbox-cid.XXXXXX")"
declare -a REAPER_LAUNCH=()
reaper_unit=$(sed -n 's|^0::.*/\([^/]*\.service\)$|\1|p' /proc/self/cgroup)
if [ -n "$reaper_unit" ] && systemd-run --user --scope --quiet --collect true >/dev/null 2>&1; then
  REAPER_LAUNCH=( systemd-run --user --scope --quiet --collect $(sd_no_expand_flag) -- )
fi
setsid "${REAPER_LAUNCH[@]}" bash -c '
  wrapper_pid="$1"; cidfile="$2"; history_root="$3"
  helper="$4"; sync_dir="$5"; host_sessions="$6"; wt="$7"; host_codex="$8"; seccomp_file="$9"; relay_dir="${10}"; sync_spec="${11}"; runtime="${12}"; host_http_dir="${13}"; task_cache="${22}"
  run_dir="${14}"; isolated="${15}"; proxy_log="${16}"; host_pipe_log="${17}"
  fc_run_dir="${18}"; vm_bin="${19}"; fc_rescue="${20}"; fc_writable="${21}"
  log="${TMPDIR:-/tmp}/sandbox-reaper.log"
  # codex history window: link the rollouts the container created into the
  # host store, every 5s while it runs (so the host can list and resume the
  # conversation during the run) and once more after the container is gone.
  export_rollouts() {
    [ -n "$sync_dir" ] && python3 "$helper" codex-export --task-dir "$sync_dir" --host-sessions "$host_sessions" --cwd "$wt" >>"$log" 2>&1
  }
  # Credential injection: carry what the agent saved as its default back to
  # the host config, on the same 5s beat and once more at the end.
  sync_config() {
    [ -n "$sync_spec" ] || return 0
    printf "%s" "$sync_spec" | while IFS="$(printf "\t")" read -r h c host st keys; do
      # The container writes the copy. config_sync.py does not block on it;
      # the timeout is so that nothing it does there can stop this reaper,
      # which still has the container and the per-run root to remove.
      timeout 5 python3 "$h" --copy "$c" --host "$host" --state "$st" --keys "$keys" >>"$log" 2>&1 ||
        { sync_rc=$?; echo "$(date "+%F %T") reaper: config sync of $c rc=$sync_rc" >>"$log"; }
    done
  }
  # cd out of the inherited cwd (= the task worktree): the runner deletes the
  # worktree on session kill, and podman aborts on a vanished cwd ("error
  # getting current working directory") before it ever touches the container.
  cd /
  # Every process of the container, without podman. cgroupfs-managed podman has
  # no such scope: the kill fails and the rm attempts are all there is.
  kill_scope() {
    case "$1" in ""|*[!0-9a-f]*) return 0 ;; esac
    timeout 10 systemctl --user kill --signal=KILL "libpod-$1.scope" >/dev/null 2>&1
  }
  # A wedged gVisor sandbox ignores podman'"'"'s SIGKILL and every rm fails;
  # killing its sentry (the container'"'"'s State.Pid) from inside podman'"'"'s
  # user namespace is what stopped one (measured 2026-11-29). True if it was sent.
  kill_sentry() {
    spid=$(timeout 10 podman inspect --format "{{.State.Pid}}" "$1" 2>>"$log")
    [ -n "$spid" ] && [ "$spid" != 0 ] && [ "$(cat "/proc/$spid/comm" 2>/dev/null)" = gvisor_sentry ] || return 1
    timeout 10 podman unshare kill -9 "$spid" >>"$log" 2>&1; krc=$?
    echo "$(date "+%F %T") reaper: sentry kill pid=$spid rc=$krc" >>"$log"
  }
  polls=0
  while kill -0 "$wrapper_pid" 2>/dev/null; do
    sleep 0.5
    polls=$((polls + 1))
    [ $((polls % 10)) -eq 0 ] && { export_rollouts; sync_config; }
  done
  cid=$(cat "$cidfile" 2>/dev/null); short=${cid:0:12}
  echo "$(date "+%F %T") reaper: wrapper $wrapper_pid gone cid=${short:-no-cidfile}" >>"$log"
  removed=0
  if [ "$runtime" = firecracker ]; then
    # The VM, pasta, the proxy and the netns holder form one process group,
    # led by the holder (an unshare); whatever outlived sandbox-vm goes, and
    # the disk is read only once the group is empty. Only a group led by an
    # unshare and not this reaper own: nothing else is ours to kill.
    pg=$(cat "$fc_run_dir/pgid" 2>/dev/null)
    case "$pg" in ""|*[!0-9]*) pg="" ;; esac
    if [ -n "$pg" ] && [ "$pg" != "$(ps -o pgid= -p $$ | tr -d " ")" ] &&
       [ "$(cat "/proc/$pg/comm" 2>/dev/null)" = unshare ]; then
      kill -TERM -- "-$pg" 2>/dev/null; sleep 1; kill -KILL -- "-$pg" 2>/dev/null
      for _ in $(seq 1 50); do kill -0 -- "-$pg" 2>/dev/null || break; sleep 0.2; done
    fi
    # Half-received files of a sync cut short (review 3, M4).
    find "$wt" -xdev \( -name ".sandboxvm-sync-*" -o -name ".sandboxvm-link-*" \) -delete 2>/dev/null
    # The final sync did not finish (a cancel past the runner SIGKILL, a
    # crash): keep what did not reach the worktree (spec 4.6 "Cancel").
    # The guest connected (its disk holds the work of the run) and the final sync
    # did not finish (review 3, I6).
    if [ -e "$fc_run_dir/connected" ] && [ ! -e "$fc_run_dir/synced" ] && [ -e "$fc_run_dir/worktree.ext4" ] && [ -e "$fc_run_dir/record.json" ]; then
      out=$("$vm_bin" rescue --disk "$fc_run_dir/worktree.ext4" --record "$fc_run_dir/record.json" --worktree "$wt" \
        --out "$fc_rescue" ${fc_writable:+--writable "$fc_writable"} 2>&1); rrc=$?
      echo "$(date "+%F %T") reaper: rescue rc=$rrc ${out:-nothing to rescue}" >>"$log"
      [ -n "$run_dir" ] && [ -n "$out" ] && echo "$out" >>"$run_dir/run.txt"
      # A rescue that failed keeps the disk itself, the only copy of the work.
      if [ "$rrc" != 0 ]; then
        mkdir -p -- "$fc_rescue" && mv -- "$fc_run_dir/worktree.ext4" "$fc_run_dir/record.json" "$fc_rescue/" &&
          echo "$(date "+%F %T") reaper: rescue failed; the worktree disk is kept in $fc_rescue" >>"$log"
        [ -n "$run_dir" ] && echo "rescue failed; the worktree disk is kept in $fc_rescue" >>"$run_dir/run.txt"
      fi
    fi
    removed=1
  else
  # HARNESS_SANDBOX_REAPER_RM_SECONDS shortens the budget for tests.
  rm_budget="${HARNESS_SANDBOX_REAPER_RM_SECONDS:-60}"
  case "$rm_budget" in ""|*[!0-9]*) rm_budget=60 ;; esac
  deadline=$((SECONDS + rm_budget))
  [ -e "$cidfile" ] || removed=1   # podman never created a container
  while [ -e "$cidfile" ] && [ "$SECONDS" -lt "$deadline" ]; do
    err=$(timeout 10 podman rm -f -i -t 1 --cidfile "$cidfile" 2>&1); rc=$?
    if [ "$rc" = 0 ]; then echo "$(date "+%F %T") reaper: removed" >>"$log"; removed=1; break; fi
    echo "$(date "+%F %T") reaper: rm rc=$rc ${err}" >>"$log"
    [ -n "$cid" ] || { cid=$(cat "$cidfile" 2>/dev/null); short=${cid:0:12}; }
    kill_scope "$cid"; echo "$(date "+%F %T") reaper: scope kill rc=$?" >>"$log"
    # After a sentry kill podman'"'"'s own --rm cleanup then removes the container AND the cidfile,
    # which ends this loop before an rm of ours succeeds; so the kill is followed
    # by checking for the container itself (exists: 1 = gone, 125 = error).
    if [ "$runtime" = gvisor ] && [ -e "$cidfile" ]; then
      scid=$(cat "$cidfile" 2>/dev/null)
      if kill_sentry "$scid"; then
        for _ in 1 2 3 4 5; do
          timeout 10 podman container exists "$scid"; erc=$?
          if [ "$erc" = 1 ]; then
            echo "$(date "+%F %T") reaper: removed (gone after the sentry kill)" >>"$log"
            removed=1
            break
          fi
          sleep 1
        done
        if [ "$removed" = 1 ]; then break; fi
      fi
    fi
    sleep 1
  done
  # podman'"'"'s own --rm cleanup removes the container and the cidfile between
  # two attempts, which ends the loop with removed=0 although nothing is left;
  # the container itself decides (exists: 1 = gone).
  if [ "$removed" = 0 ] && [ -n "$cid" ] && [ ! -e "$cidfile" ]; then
    timeout 10 podman container exists "$cid"; erc=$?
    if [ "$erc" = 1 ]; then
      echo "$(date "+%F %T") reaper: removed (gone with its cidfile)" >>"$log"
      removed=1
    fi
  fi
  fi
  rm -f "$cidfile"
  sync_config
  [ -n "$seccomp_file" ] && rm -f "$seccomp_file"
  # The relay leaves on its own once the wrapper pid is gone; its directory
  # is removed here.
  case "$relay_dir" in "${TMPDIR:-/tmp}"/harness-sandbox-relay.*) rm -rf -- "$relay_dir" ;; esac
  # The host pipe removed its sockets when this wrapper went; the directory is
  # left to here, once the container that mounted them is gone.
  case "$host_http_dir" in "${TMPDIR:-/tmp}"/harness-sandbox-hosthttp.*) rm -rf -- "$host_http_dir" ;; esac
  # The toolchain cache of a --no-network or --harness-only run (what ran in
  # there may have left directories it cannot be removed from).
  case "$task_cache" in */sandbox/no-network/run.*) chmod -R u+rwX -- "$task_cache"; rm -rf -- "$task_cache" ;; esac
  export_rollouts
  # ...and have the codex of the host index them: resume --last asks its state
  # DB first, and that DB never saw a thread the container created.
  [ -n "$sync_dir" ] && [ -n "$host_codex" ] &&
    timeout 60 python3 "$helper" codex-reindex --codex "$host_codex" --cwd "$wt" >>"$log" 2>&1
  # Then drop the per-task dir unless it holds the only copy of something:
  # its hardlinks would otherwise outlive conversations the host deletes.
  [ -n "$sync_dir" ] &&
    python3 "$helper" codex-prune --task-dir "$sync_dir" --host-sessions "$host_sessions" --cwd "$wt" >>"$log" 2>&1
  # The run archive: the isolated state as the run left it, and copies of the
  # logs; run.txt last, so its `container` line says the archive is complete.
  if [ -n "$run_dir" ]; then
    if [ "$isolated" = 1 ] && [ "$runtime" = firecracker ]; then
      # What the agent wrote is on the state disk, not in the per-run root:
      # read out with the bounds the rescue uses (sandbox-vm extract), or the disk
      # itself kept when that fails (plan 2b ruling T7).
      if [ -e "$fc_run_dir/state.ext4" ]; then
        if "$vm_bin" extract --disk "$fc_run_dir/state.ext4" --out "$fc_run_dir/state-tree" >>"$log" 2>&1 &&
           tar -C "$fc_run_dir/state-tree" -cf "$run_dir/state.tar" . >>"$log" 2>&1; then
          [ -f "$fc_run_dir/state-tree/skipped.txt" ] && echo "state.tar: files over the size cap left out (skipped.txt)" >>"$run_dir/run.txt"
        else
          echo "$(date "+%F %T") reaper: state extract failed; the state disk is kept" >>"$log"
          mv -- "$fc_run_dir/state.ext4" "$run_dir/state.ext4" &&
            echo "state.tar: the extract failed; the state disk is kept as state.ext4 (read it, do not run what is in it)" >>"$run_dir/run.txt"
        fi
      fi
    elif [ "$isolated" = 1 ] && [ -n "$history_root" ]; then
      tar -C "$history_root" -cf "$run_dir/state.tar" . >>"$log" 2>&1 ||
        echo "$(date "+%F %T") reaper: state.tar of $history_root failed" >>"$log"
    fi
    for pair in "$proxy_log:proxy.log" "$host_pipe_log:host-pipe.log"; do
      src="${pair%:*}"
      [ -n "$src" ] && [ -f "$src" ] || continue
      cp -- "$src" "$run_dir/${pair##*:}" >>"$log" 2>&1 ||
        echo "$(date "+%F %T") reaper: copy of $src failed" >>"$log"
    done
    { echo "end $(date -u +%FT%TZ)"
      what=container; [ "$runtime" = firecracker ] && what=vm
      if [ "$removed" = 1 ]; then echo "$what removed"; else echo "$what kept"; fi
    } >>"$run_dir/run.txt"
  fi
  case "$fc_run_dir" in */sandbox/firecracker/runs/*) rm -rf -- "$fc_run_dir" ;; esac
  # The budget ran out with the container still there. By its id, since the
  # cidfile is gone; each call gets longer than above, for a podman that is slow
  # rather than stuck. HARNESS_SANDBOX_REAPER_RETRY_SECONDS is for tests.
  if [ "$removed" = 0 ] && [ -n "$cid" ]; then
    retry="${HARNESS_SANDBOX_REAPER_RETRY_SECONDS:-30}"
    case "$retry" in ""|*[!0-9]*) retry=30 ;; esac
    echo "$(date "+%F %T") reaper: $short is still there; trying every ${retry}s until it is gone" >>"$log"
    last=""
    while :; do
      err=$(timeout 60 podman rm -f -i -t 1 "$cid" 2>&1); rc=$?
      [ "$rc" = 0 ] && break
      timeout 60 podman container exists "$cid"
      [ "$?" = 1 ] && break
      # A day of the same failure is one line.
      [ "$rc $err" = "$last" ] || echo "$(date "+%F %T") reaper: late rm rc=$rc ${err}" >>"$log"
      last="$rc $err"
      kill_scope "$cid"
      [ "$runtime" = gvisor ] && kill_sentry "$cid"
      sleep "$retry"
    done
    removed=1
    echo "$(date "+%F %T") reaper: removed $short late" >>"$log"
    [ -n "$run_dir" ] && echo "container removed late $(date -u +%FT%TZ)" >>"$run_dir/run.txt"
  fi
  # The history window root is the live config dir of a container that is
  # still there, so it goes only once the container is gone.
  if [ -n "$history_root" ]; then
    if [ "$removed" = 1 ]; then
      case "$history_root" in "${TMPDIR:-/tmp}"/harness-sandbox-root.*) rm -rf -- "$history_root" ;; esac
    else
      echo "$(date "+%F %T") reaper: kept $history_root" >>"$log"
    fi
  fi
' _ "$$" "$cidfile" "$history_root" "$history_helper" "$hist_sync" "$hist_host" "$WT" "$hist_codex" "$seccomp_file" "$relay_dir" "$sync_spec" "$runtime" "$host_http_dir" "$run_dir" "$isolated_state" "$proxy_log" "${host_pipe_log:-}" "$fc_run_dir" "${vm_bin:-}" "$fc_rescue" "$fc_writable" "$task_cache" </dev/null >/dev/null 2>&1 &
trap - EXIT   # the reaper owns what this run made from here on
if [ "$runtime" = firecracker ]; then
  exec "$vm_bin" run --config "$fc_run_dir/config.json"
fi

# --init is load-bearing, not hygiene. Every layer of our command chain execs
# (entrypoint.sh -> gosu -> agent-launch.sh -> the agent), so the AGENT itself ends
# up as the container's PID 1 — and it is an application, not an init: it waits
# on the child pids it spawned and on nothing else. A process REPARENTED onto it
# (any background job whose own parent shell exited: `run_in_background` bash
# tools, nohup'd builds, the --firewall-proxy broker) is unknown to it and stays
# <defunct> for the container's whole life. Seen in the wild 2026-08-18 as 3
# stuck `python3 <defunct>` under a live sandbox agent; A/B'd through this
# wrapper with the REAL binary (claude=host:2.1.234) and one orphaned
# `setsid sleep 1`: PID1COMM=claude -> 1 zombie, PID1COMM=podman-init -> 0.
# (claude is a Bun-compiled single-file ELF, not a node process — the
# node_modules path it installs under says nothing about its runtime, and no
# app runtime does the blanket waitpid(-1) that reaping orphans requires.)
# --init makes catatonit PID 1 (claude becomes its child), which reaps orphans
# and forwards signals; it costs one ~800KB binary bind-mounted at
# /run/podman-init and does not disturb the TTY (the child stays in the
# foreground process group).
#
# --tz=local: the image runs in UTC, and an agent that names or files its
# history by LOCAL time writes it hours "earlier" than the host does. codex
# does both (sessions/YYYY/MM/DD/rollout-<local time>-…): a rollout written in
# here sorted behind the host's, the host's state DB never picked it up, and
# `codex exec resume --last` on the host continued an older thread (measured
# 2026-10-26, codex 0.164.0, host JST). Only when the host HAS a local zone:
# "local" is read from /etc/localtime, and a host with none set must still be
# able to start a container (then UTC, as before).
declare -a HOSTNAME_ARGS=()
if [ -n "$hostname_flag" ]; then
  case "$hostname_flag" in
    *[!A-Za-z0-9.-]*|-*|.*|*..*|*-|*.) echo "[agent-in-podman] --hostname=$hostname_flag is not a host name" >&2; exit 2 ;;
  esac
  [ "${#hostname_flag}" -le 253 ] || { echo "[agent-in-podman] --hostname is longer than 253 characters" >&2; exit 2; }
  HOSTNAME_ARGS=( --hostname "$hostname_flag" )
fi
declare -a TZ_ARGS=()
[ -e /etc/localtime ] && TZ_ARGS=( --tz=local )
# --label harness.task: how exec-in-podman.sh (the sandbox presets' exec
# entry) finds THIS task's container, so an `exec` admitted through exec_run
# runs in it and not on the host. Empty outside a harness task, which that
# entry never matches.
exec "${SCOPE[@]}" podman "${PODMAN_GLOBAL[@]}" run --rm -i "${TTY[@]}" \
  --init \
  "${HOSTNAME_ARGS[@]}" \
  "${TZ_ARGS[@]}" \
  --userns=keep-id \
  --security-opt label=disable \
  --security-opt no-new-privileges \
  "${SECCOMP[@]}" \
  --cidfile "$cidfile" \
  --label "harness.task=${HARNESS_TASK_ID:-}" \
  -w "$WT" \
  --env HOME="$AGENT_HOME" \
  --env SANDBOX_AGENT="$AGENT" \
  --env SANDBOX_AGENT_BIN="$A_CONTAINER_BIN" \
  --env SANDBOX_HISTORY="$history_mode" \
  --env SANDBOX_USERNS="$userns_mode" \
  "${AUTH[@]}" \
  "${CLI[@]}" \
  "${NET[@]}" \
  "${HOSTHTTP[@]}" \
  "${FW[@]}" \
  "${HOSTBIN[@]}" \
  "${MOUNTS[@]}" \
  "${TC[@]}" \
  "${MEMLIMIT[@]}" \
  "${MEMORY[@]}" \
  "$IMAGE" \
  /usr/local/bin/sandbox-agent-launch.sh "$@"
