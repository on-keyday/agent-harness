#!/bin/bash
# Proxy-broker firewall (the --firewall-proxy mode). Runs as root inside the
# container via entrypoint.sh, AFTER the CONNECT proxy is started.
#
# L3 deny-all egress except:
#   1. loopback        — the agent reaches cmd/sandbox-connect-proxy here (HTTPS_PROXY).
#   2. the proxy's uid — it egresses to allowlisted domains; the L7 allowlist is
#                        enforced in cmd/sandbox-connect-proxy, so L3 trusts that uid.
#   3. the harness server, ONE port — harness-cli connects directly (it does NOT
#                        honor HTTPS_PROXY), so the agent uid is allowed to reach
#                        that ip:proto:port. Not the whole host: this rule was
#                        address-only until 2026-08-18 and a smoke test measured
#                        the server machine's sshd answering from inside the
#                        sandbox — a lateral-movement surface the proxy design
#                        otherwise closes.
#
# The agent uid therefore has NO arbitrary raw-socket egress: only loopback to
# the proxy + the (trusted, user-owned) harness server. Injected code cannot
# exfil over a raw socket (L3 denies it) nor through the proxy to a
# non-allowlisted host (the proxy refuses it).
set -uo pipefail
PROXY_UID="${SANDBOX_PROXY_UID:-1001}"

# gVisor (agent-in-podman.sh --runtime=gvisor) differs in three ways, measured
# 2026-11-29 (runsc release-20261123.1):
#   - its netstack speaks legacy iptables only; iptables-nft fails with
#     "Failed to initialize nft: Protocol not supported";
#   - an ICMP REJECT must never be emitted: a connect() that hits a plain
#     `-j REJECT` wedges the whole sandbox, past SIGKILL and `podman rm -f`, and
#     `--reject-with icmp-admin-prohibited` is refused outright. TCP gets a RST
#     instead, everything else is dropped;
#   - the container has live IPv6, so a v6 rule that fails to apply is an open
#     v6 path: fatal there, where the runc path keeps tolerating it.
# Anything other than gvisor takes the runc path, unchanged.
IPT=iptables IP6T=ip6tables
if [ "${SANDBOX_RUNTIME:-}" = gvisor ]; then
  IPT=iptables-legacy IP6T=ip6tables-legacy
fi

"$IPT" -F; "$IPT" -X 2>/dev/null || true
"$IPT" -t nat -F 2>/dev/null || true
"$IPT" -t mangle -F 2>/dev/null || true

"$IPT" -A INPUT  -i lo -j ACCEPT
"$IPT" -A OUTPUT -o lo -j ACCEPT
"$IPT" -A INPUT  -m state --state ESTABLISHED,RELATED -j ACCEPT
"$IPT" -A OUTPUT -m state --state ESTABLISHED,RELATED -j ACCEPT
# The proxy uid may egress (DNS + the allowlisted TLS connections it brokers).
# Under --harness-only there is no proxy, so its uid gets nothing either.
harness_only="${SANDBOX_HARNESS_ONLY:-0}"
[ "$harness_only" = 1 ] || "$IPT" -A OUTPUT -m owner --uid-owner "$PROXY_UID" -j ACCEPT
# harness-cli (agent uid) talks directly to the harness server (no proxy) — at
# its own ip:proto:port, parsed by the wrapper out of HARNESS_SERVER_CID. No port
# means no carve-out: harness-cli then fails, which is the fail-closed direction.
if [ -n "${SANDBOX_SERVER_IP:-}" ]; then
  if [ -n "${SANDBOX_SERVER_PORT:-}" ]; then
    "$IPT" -A OUTPUT -d "$SANDBOX_SERVER_IP/32" \
      -p "${SANDBOX_SERVER_PROTO:-tcp}" --dport "$SANDBOX_SERVER_PORT" -j ACCEPT
  else
    echo "WARN: harness server port unknown — NOT allowlisting $SANDBOX_SERVER_IP; harness-cli will be blocked" >&2
  fi
fi

"$IPT" -P INPUT DROP   || exit 1
"$IPT" -P FORWARD DROP || exit 1
"$IPT" -P OUTPUT DROP  || exit 1
if [ "${SANDBOX_RUNTIME:-}" = gvisor ]; then
  "$IPT" -A OUTPUT -p tcp -j REJECT --reject-with tcp-reset || exit 1
  "$IPT" -A OUTPUT -j DROP || exit 1

  # IPv6: allow only the proxy uid + loopback; deny the agent a v6 bypass.
  "$IP6T" -F || exit 1
  "$IP6T" -P INPUT DROP || exit 1
  "$IP6T" -P FORWARD DROP || exit 1
  "$IP6T" -P OUTPUT DROP || exit 1
  "$IP6T" -A INPUT  -i lo -j ACCEPT || exit 1
  "$IP6T" -A OUTPUT -o lo -j ACCEPT || exit 1
  [ "$harness_only" = 1 ] || "$IP6T" -A OUTPUT -m owner --uid-owner "$PROXY_UID" -j ACCEPT || exit 1
  "$IP6T" -A OUTPUT -m state --state ESTABLISHED,RELATED -j ACCEPT || exit 1
else
  "$IPT" -A OUTPUT -j REJECT --reject-with icmp-admin-prohibited || exit 1

  # IPv6: allow only the proxy uid + loopback; deny the agent a v6 bypass.
  "$IP6T" -F 2>/dev/null || true
  "$IP6T" -P INPUT DROP 2>/dev/null || true
  "$IP6T" -P FORWARD DROP 2>/dev/null || true
  "$IP6T" -P OUTPUT DROP 2>/dev/null || true
  "$IP6T" -A INPUT  -i lo -j ACCEPT 2>/dev/null || true
  "$IP6T" -A OUTPUT -o lo -j ACCEPT 2>/dev/null || true
  [ "$harness_only" = 1 ] || "$IP6T" -A OUTPUT -m owner --uid-owner "$PROXY_UID" -j ACCEPT 2>/dev/null || true
  "$IP6T" -A OUTPUT -m state --state ESTABLISHED,RELATED -j ACCEPT 2>/dev/null || true
fi

if [ "$harness_only" = 1 ]; then
  echo "Harness-only firewall configured (backend=$IPT; egress -> harness server ${SANDBOX_SERVER_IP:-none}:${SANDBOX_SERVER_PORT:-none} only)."
  exit 0
fi
echo "Proxy-broker firewall configured (backend=$IPT; agent egress -> proxy uid=$PROXY_UID + harness server ${SANDBOX_SERVER_IP:-none}:${SANDBOX_SERVER_PORT:-none} only)."
