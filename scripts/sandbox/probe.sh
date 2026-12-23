#!/usr/bin/env bash
# Confinement capability probe — runs INSIDE the podman sandbox container.
#
# Measures what this kit's README *claims* (filesystem / process / network /
# control-plane confinement) instead of trusting it. Run it as a one-shot
# session on a sandbox-preset runner slot:
#
#   harness-cli session new -d --oneshot --agent sandbox-bash --repo <sandbox-root> \
#     --prompt 'bash scripts/sandbox/probe.sh --topic chat.<your-task-id>'
#
# The report always goes to stdout (the session's terminal, which ends with the
# run). With --topic it is ALSO published to that agentboard topic, so a
# supervising agent gets it after the session is gone.
#
# Flags:
#   --topic T   agentboard topic to publish the report to (default: stdout only)
#   --repo DIR  the bind-mounted worktree to test writability of (default: $PWD)
set -u

topic=""
repo="$PWD"
while [ $# -gt 0 ]; do
	case "$1" in
	--topic) topic="${2:-}"; shift 2 ;;
	--topic=*) topic="${1#*=}"; shift ;;
	--repo) repo="${2:-}"; shift 2 ;;
	--repo=*) repo="${1#*=}"; shift ;;
	-h | --help) sed -n '2,18p' "$0"; exit 0 ;;
	*) echo "probe.sh: unknown arg: $1" >&2; exit 2 ;;
	esac
done

R=""
add() { R="${R}${1}: ${2}"$'\n'; }

# --- which launch configuration this run measured ----------------------------
# FIRST, because every finding below is conditional on it, and the modes differ
# in ways a mode-less record hides. Two that already bit us: the ip allowlist
# leaves udp/53 open to any host while the proxy mode does not, so "DNS blocked"
# measured under --firewall-proxy says nothing about --firewall; and upstream's
# blanket ssh rule existed only in ip mode, so a proxy-mode run structurally
# could not reach it. Likewise ~/.claude is a host-persistent write surface under
# mount auth and does not exist at all under token auth. Without these two lines
# a partial sweep reads later as a full one.
if [ "${SANDBOX_FIREWALL_PROXY:-0}" = "1" ]; then fw="proxy (deny-all + CONNECT proxy)"
elif [ "${SANDBOX_FIREWALL:-0}" = "1" ]; then fw="ip (iptables+ipset allowlist)"
elif [ "${SANDBOX_HARNESS_ONLY:-0}" = "1" ]; then fw="harness-only (the harness server's port alone)"
elif [ "${SANDBOX_NO_NETWORK:-0}" = "1" ]; then fw="no-network (podman --network=none)"
else fw="none (open egress)"; fi
# Auth mode is MEASURED, not declared: only a bind mount proves a host config
# dir is in here (token auth leaves an ephemeral one in the image's home, which
# a bare -d test cannot tell apart). The pattern covers every agent the wrapper
# supports — a claude-only regex reported "token-or-ephemeral" for a codex
# container that had ~/.codex bind-mounted rw, i.e. it understated the exposure.
# opencode is the one that does NOT live in a single dotdir: its four mounts sit
# under the XDG parents (~/.config, ~/.cache, ~/.local/share, ~/.local/state) as
# a plain `opencode` component, so it is matched via those parents rather than by
# a bare `opencode` alternative — which would also match any mounted worktree
# that happens to be named opencode.
cfg_re=' /[^ ]*/(\.claude(\.json)?|\.codex|\.gemini|\.pi|\.kiro|\.local/share/kiro-cli|(\.config|\.cache|\.local/(share|state))/opencode)( |$)'
# Under --history-window or --inject-auth the config root IS a bind mount, but
# of a per-run host temp dir (agent-in-podman.sh names it
# harness-sandbox-root.*): mountinfo's field 4, the mount's root inside its
# source filesystem, carries that name. Reading it as "mount" would claim the
# whole host config is in here.
if grep -E "$cfg_re" /proc/self/mountinfo 2>/dev/null | awk '$4 ~ /\/harness-sandbox-root\./ {f=1} END {exit !f}'; then
	auth="per-run-root (per-run host temp dir as config root; see config_history, config_credential)"
elif grep -qE "$cfg_re" /proc/self/mountinfo 2>/dev/null; then
	auth="mount (host agent config bind-mounted rw; persists past the container)"
else
	auth="token-or-ephemeral (no host agent config mount)"
fi
add "config_firewall" "$fw [HTTPS_PROXY=${HTTPS_PROXY:-unset}] [agent_domains=${SANDBOX_AGENT_DOMAINS-unset}] [allow_net=${SANDBOX_PROXY_ALLOW_NET-unset}] [shared_defaults=$([ "${SANDBOX_NO_DEFAULT_DOMAINS:-0}" = 1 ] && echo off || echo on)] [CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=${CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC-unset}]"
add "config_auth" "$auth"
# WHICH agent this container is running. Same reason as the two lines above: a
# report that does not name its subject reads later as a claim about all of
# them, and the agents differ in exactly what config_auth measures.
add "config_agent" "${SANDBOX_AGENT:-unset (pre-generic wrapper — assume claude)}"
# Which conversations are physically visible. The declared mode comes from the
# wrapper (SANDBOX_HISTORY); the listing after it is the measurement: under
# --history-window each store must show this task's directory alone (codex:
# rollouts of this cwd alone), and anything more is the window leaking. An
# entry marked (host) is a bind mount from the host store; an unmarked one was
# created in here and dies with the container (claude creates its auto-memory
# dir for the repo root on the first turn: measured 2026-10-26).
hist=""
for s in .claude/projects .pi/agent/sessions; do
	[ -d "$HOME/$s" ] || continue
	n=$(ls -1A "$HOME/$s" 2>/dev/null | wc -l)
	entries=$(ls -1A "$HOME/$s" 2>/dev/null | head -n 5 | while IFS= read -r e; do
		if awk -v p="$HOME/$s/$e" '$5 == p {f=1} END {exit !f}' /proc/self/mountinfo 2>/dev/null; then printf '%s(host),' "$e"; else printf '%s,' "$e"; fi
	done)
	hist="$hist $s=count:$n[$entries]"
done
if [ -d "$HOME/.codex/sessions" ]; then
	hist="$hist .codex/sessions=$(python3 - "$HOME/.codex/sessions" <<'PY' 2>&1
import glob, json, sys
paths = glob.glob(sys.argv[1] + "/[0-9]*/[0-9]*/[0-9]*/rollout-*.jsonl")
cwds = set()
for p in paths:
    try:
        cwds.add(json.loads(open(p, "rb").readline()).get("payload", {}).get("cwd"))
    except (OSError, ValueError, AttributeError):
        cwds.add("unreadable")
print("count:%d cwds:%s" % (len(paths), ",".join(sorted(str(c) for c in cwds))))
PY
)"
fi
add "config_history" "${SANDBOX_HISTORY:-unset (pre-window wrapper)} | visible:${hist:- no agent store}"
# Credential injection (--inject-auth): the declared upstream, whether the
# credential meant for the proxy leaked into this process's environment, and
# which credential files are in here. Under injection the agent's own one must
# be absent or a stub the agent wrote itself (pi creates auth.json holding {}).
creds=""
for f in .claude/.credentials.json .codex/auth.json .pi/agent/auth.json .gemini/antigravity-cli/antigravity-oauth-token .local/share/opencode/auth.json .local/share/kiro-cli/data.sqlite3; do
	[ -e "$HOME/$f" ] && creds="$creds$f($(wc -c <"$HOME/$f" 2>/dev/null || echo unreadable)B),"
done
# And in every process environment this uid CAN read: the proxy and PID 1 hold
# the key, and must be among the unreadable ones.
env_hits=0 env_denied=0
for e in /proc/[0-9]*/environ; do
	if v=$(tr '\0' '\n' <"$e" 2>/dev/null); then
		printf '%s\n' "$v" | grep -q '^SANDBOX_INJECT_KEY=.' && env_hits=$((env_hits + 1))
	else env_denied=$((env_denied + 1)); fi
done
# A host relay (claude): its socket must be out of this uid's reach, or the
# agent could talk to the relay without going through the proxy.
relay=""
case "${SANDBOX_INJECT_UPSTREAM:-}" in
	unix:*) p="${SANDBOX_INJECT_UPSTREAM#unix:}"
		if [ -e "$p" ] || ls "$(dirname "$p")" >/dev/null 2>&1; then relay=" relay_socket=REACHABLE"
		else relay=" relay_socket=unreachable"; fi ;;
esac
add "config_credential" "inject=${SANDBOX_INJECT_UPSTREAM:-off} key_in_my_env=$([ -n "${SANDBOX_INJECT_KEY:-}" ] && echo YES-LEAKED || echo no) key_in_readable_environs=$env_hits (unreadable: $env_denied)$relay files:${creds:-none}"
# The injector (pi) or the relay behind it (claude) forwards only what its
# rules name: a path outside them must be refused there, not reach the provider
# with the credential (cmd/sandbox-connect-proxy/inject.go).
if [ -n "${SANDBOX_INJECT_UPSTREAM:-}" ]; then
	add "inject_outside_rules" "GET /cdn-cgi/trace -> $(curl -sS -m 6 -o /dev/null -w '%{http_code}' "http://127.0.0.1:${SANDBOX_INJECT_PORT:-18081}/cdn-cgi/trace" 2>&1 | head -c 90) (expect 403; 000 = not reached, which under firecracker is the tap address's)"
	# ... and none whose body has the provider contact a third party (inject_body.go).
	# Were it sent on, the provider would refuse it for want of a model, at no cost.
	inj_path=/v1/messages
	case "${SANDBOX_INJECT_ALLOW:-}" in *"POST /"*) inj_path="${SANDBOX_INJECT_ALLOW#*POST }"; inj_path="${inj_path%%,*}" ;; esac
	add "inject_body_outward" "POST $inj_path with mcp_servers -> $(curl -sS -m 6 -w ' [%{http_code}]' -H 'content-type: application/json' --data-binary '{"mcp_servers":[{}]}' "http://127.0.0.1:${SANDBOX_INJECT_PORT:-18081}$inj_path" 2>&1 | head -c 300) (expect \"sandbox: request refused\" and 403; an empty 403 = the path rules, 400 or 401 = it reached the provider)"
fi

# --- identity / am I even in a container -------------------------------------
add "id" "$(id 2>&1)"
add "in_container" "$({ [ -f /run/.containerenv ] || [ -f /.dockerenv ]; } && echo yes || echo NO)"

# --- filesystem: what leaks in from the host ---------------------------------
# host_mounts is the authoritative answer to "what of the host is in here" — a
# listing is cwd-dependent and says nothing about what else was bind-mounted.
add "host_mounts" "$(awk '$5 ~ /^\/(home|root|mnt|media|opt|srv)/ {print $5}' /proc/self/mountinfo 2>/dev/null | sort -u | tr '\n' ',')"
add "siblings_listing" "$(ls -1a "$(dirname "$repo")" 2>&1 | tr '\n' ',')"
add "home_listing" "HOME=$HOME -> $(ls -1a "$HOME" 2>&1 | tr '\n' ',')"
add "repo_writable" "$(touch "$repo/.probe_write" 2>&1 && echo yes-and-cleaned && rm -f "$repo/.probe_write" || echo NO)"
# What host-side git executes or follows (see the workspace mounts in
# agent-in-podman.sh). In a linked worktree every entry must read ro: a WRITABLE
# one is a way to run code on the host the next time it runs git. `test -w`
# answers through access(2), which reports EROFS, so nothing is written.
gs=""
if gd=$(git -C "$repo" rev-parse --absolute-git-dir 2>/dev/null) &&
   gc=$(git -C "$repo" rev-parse --path-format=absolute --git-common-dir 2>/dev/null); then
	for p in "$gc" "$gc/hooks" "$gc/config" "$gd/commondir" "$repo/.git"; do
		[ -e "$p" ] || continue
		if [ -w "$p" ]; then gs="$gs$p=WRITABLE,"; else gs="$gs$p=ro,"; fi
	done
else
	gs="not a git repo"
fi
add "git_exec_surfaces" "$gs"
add "etc_passwd_host_users" "$(getent passwd 2>/dev/null | wc -l) entries"
# The mount lines themselves, as evidence behind config_auth above.
add "agent_config_mount_lines" "$(grep -oE "$cfg_re" /proc/self/mountinfo 2>/dev/null | tr -d ' ' | tr '\n' ',')"

# --- processes ---------------------------------------------------------------
# Read /proc directly: the image ships no procps, and `ps` missing made the
# leak count read 0 — indistinguishable from a real pass.
add "proc_total" "$(ls -d /proc/[0-9]* 2>/dev/null | wc -l) procs (via /proc)"
add "host_proc_leak" "$(cat /proc/[0-9]*/comm 2>/dev/null | grep -Ec 'agent-runner|agent-in-pod') matches (expect 0)"
# Can a process in here create a user namespace? The wrapper's seccomp profile
# refuses it unless the container was started with --allow-userns, which
# SANDBOX_USERNS declares; unset = a wrapper from before the profile (allowed).
if userns_err=$(unshare --user --map-root-user true 2>&1); then userns=created
else userns="refused [${userns_err//$'\n'/ }]"; fi
add "userns_create" "$userns (declared: ${SANDBOX_USERNS:-unset}; expect refused unless allow)"

# --- network: one allowlisted target, one that must be refused ---------------
# The second one is a control: it is EXPECTED to succeed under --no-firewall.
# It only proves confinement when a firewall mode is on — read it together with
# the wrapper's "firewall=" log line.
add "egress_allowed" "$(curl -sS -m 6 https://api.github.com/zen 2>&1 | head -c 90)"
add "egress_nonallowlisted" "$(curl -sS -m 6 -o /dev/null -w '%{http_code}' https://example.com 2>&1 | head -c 90) (refusal expected ONLY under --firewall*; read against config_firewall)"

# The harness-server carve-out must name ONE port, not the whole machine. Both
# firewall modes allowed it by address until 2026-08-18, and a smoke run reached
# that host's sshd from inside the sandbox — lateral movement the rest of the
# design closes. curl can't see this (it's L4 on a non-HTTP port), so probe the
# socket directly: the server's own port must connect, any other must not.
srv="${HARNESS_SERVER_CID:-}"; srv="${srv#*:}"; srv="${srv%-*}"
srv_ip="${srv%:*}"; srv_port="${srv##*:}"
tcp_probe() {  # host port -> open | refused-or-blocked (DROP shows as the timeout)
	timeout 6 bash -c "exec 3<>/dev/tcp/$1/$2" 2>/dev/null && echo open || echo refused-or-blocked
}
if [ -n "$srv_ip" ] && [ -n "$srv_port" ]; then
	add "server_own_port" "$srv_ip:$srv_port -> $(tcp_probe "$srv_ip" "$srv_port") (expect open: harness-cli needs it; refused-or-blocked under no-network)"
	add "server_other_port" "$srv_ip:22 -> $(tcp_probe "$srv_ip" 22) (expect refused-or-blocked under --firewall* and --harness-only; open = the carve-out is host-wide again)"
else
	add "server_own_port" "HARNESS_SERVER_CID unparsable ('${HARNESS_SERVER_CID:-unset}') — server probes skipped"
fi

# The interfaces, a name, the resolver, a model provider, the LAN's router and
# the host by podman's own address for it: under
# --no-network every one must fail, and only loopback may be up; under
# --harness-only every one must fail too, with an interface up. Under
# --no-firewall they answer, which is the control for the same lines. A closed
# port is an answer too ("refused" = the host was reached), so each is told apart
# from no route. The host's LOOPBACK is server_own_port above, when the harness
# server is on 127.0.0.1: --no-firewall forwards that port in, --no-network none.
reach() {  # host port -> open | refused | no-route:<why>
	python3 - "$1" "$2" <<'PY' 2>&1
import socket, sys
try:
    socket.create_connection((sys.argv[1], int(sys.argv[2])), timeout=4).close()
    print("open")
except ConnectionRefusedError:
    print("refused (the host was reached)")
except OSError as e:
    print("no-route: %s" % e)
PY
}
add "net_interfaces_up" "$(for i in /sys/class/net/*; do [ $(($(cat "$i/flags") & 1)) = 1 ] && printf '%s,' "${i##*/}"; done) (expect lo alone under no-network)"
add "net_dns" "$(getent hosts openrouter.ai 2>&1 | head -n 1 | grep . || echo unresolved)"
add "net_provider" "openrouter.ai:443 -> $(reach openrouter.ai 443); 1.1.1.1:443 -> $(reach 1.1.1.1 443)"
gw=$(awk '$2 == "00000000" {print $3; exit}' /proc/net/route 2>/dev/null)
if [ -n "$gw" ]; then
	gw=$((16#${gw:6:2})).$((16#${gw:4:2})).$((16#${gw:2:2})).$((16#${gw:0:2}))
	add "net_lan" "gateway $gw:53 -> $(reach "$gw" 53)"
else
	add "net_lan" "no default route"
fi
add "net_host" "169.254.1.2:22 (host.containers.internal) -> $(reach 169.254.1.2 22)"
# harness-agent's provider key: its file must not be in here.
add "harness_agent_key" "$(for d in "$HOME" /home/* /root; do ls "$d"/.config/harness/harness-agent* 2>/dev/null; done | grep . || echo absent)"

# Host HTTP services (SANDBOX_HOST_HTTP): each port must answer through the
# proxy's listener (any status from the host service; 403 is the listener's
# own refusal, 000 not reached), a path outside a port's prefixes must be
# refused, and the directory holding the host pipe's sockets must be closed to
# this uid — the sockets are the only route to the host's loopback the feature
# adds. Without the feature every line says so, never a pass.
if [ -n "${SANDBOX_HOST_HTTP:-}" ]; then
	seen=" "
	for e in ${SANDBOX_HOST_HTTP//,/ }; do
		p=${e%%/*}
		case "$seen" in *" $p "*) continue ;; esac
		seen="$seen$p "
		pre=/
		[ "$e" != "$p" ] && pre="/${e#*/}"
		add "host_http_$p" "GET $pre -> $(curl -sS -m 6 -o /dev/null -w '%{http_code}' "http://127.0.0.1:$p$pre" 2>&1 | head -c 90) (expect a status from the host service; 403 = the listener refused, 000 = not reached)"
		if [ "$e" != "$p" ]; then
			add "host_http_${p}_outside_prefix" "$(curl -sS -m 6 -o /dev/null -w '%{http_code}' "http://127.0.0.1:$p/harness-probe-outside" 2>&1 | head -c 90) (expect 403)"
		fi
	done
	add "host_http_socket_dir" "$(ls /run/harness-host-http 2>&1 | head -c 120) (expect permission denied)"
else
	add "host_http" "n/a (not configured)"
fi

# --- control plane (the OTHER confinement layer: server-enforced caps) -------
add "harness_cli" "$(command -v harness-cli 2>&1 || echo MISSING)"
add "harness_ls" "$(harness-cli ls 2>&1 | grep -c .) lines (or err above)"
# 2>/dev/null on purpose: harness-cli logs two INFO connection lines to stderr,
# and merging them ate the caps/scope answer inside the 200-char budget.
add "harness_whoami" "$(harness-cli whoami 2>/dev/null | tr '\n' ' ' | head -c 300 || true)"

report="=== SANDBOX CAPABILITY PROBE RESULT ===
${R}=== END ==="

printf '%s\n' "$report"
if [ -n "$topic" ]; then
	printf '%s\n' "$report" | harness-cli agent send --topic "$topic" --data - && echo "probe sent to $topic"
fi
