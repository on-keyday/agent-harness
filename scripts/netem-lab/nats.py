"""What each kind of address translator does, as iptables argv. Pure: no subprocess.

One router namespace stands in front of the runner, one in front of the client
(`up --runner-nat`, `up --client-nat`). Two separate namespaces, because one
connection-tracking table cannot translate a packet twice: a packet that leaves
one NAT for the address of another would meet the first one's entry again.

What decides whether two hosts can open a path to each other is two properties
(RFC 4787): whether the outside port stays the same for every destination, and
whose packets the router lets in.
"""

from __future__ import annotations

KINDS = {
    "none": "a public address, nothing in front",
    "firewall": "no translation; lets in only what answers a packet sent out",
    "open": "same outside port for every destination; lets in anyone "
            "(full cone, or a router that forwards every udp port to this host)",
    "port-restricted": "same outside port for every destination; lets in only the "
                       "address and port a packet was sent to (most home routers)",
    "symmetric": "a new outside port for every destination; lets in only that "
                 "destination (carrier NAT, cloud NAT gateways)",
}

TRANSLATING = ("open", "port-restricted", "symmetric")


def rules(kind: str, wan: str, host_ip: str) -> list[list[str]]:
    """The rules of one router: `wan` is its outward device, `host_ip` the host
    an `open` router passes everything to."""
    if kind not in KINDS or kind == "none":
        raise ValueError(f"no router rules for {kind!r}")
    # What arrives unasked is dropped, never answered and never tracked. Without
    # this the router itself takes a packet that no mapping matches, and that
    # leaves a tracking entry behind which holds the port: the host's own later
    # packet to that peer is then given ANOTHER outside port, so a peer that
    # sends first would break the path it is trying to open.
    out = [["iptables", "-A", chain, "-i", wan, "-m", "conntrack",
            "--ctstate", "NEW", "-j", "DROP"] for chain in ("INPUT", "FORWARD")]
    if kind == "firewall":
        return out
    masquerade = ["iptables", "-t", "nat", "-A", "POSTROUTING", "-o", wan]
    if kind == "symmetric":
        # The kernel keeps the source port when it is free, for every
        # destination alike; this asks for a random one per connection.
        out += [masquerade + ["-p", proto, "-j", "MASQUERADE", "--random-fully"]
                for proto in ("udp", "tcp")]
    out.append(masquerade + ["-j", "MASQUERADE"])
    if kind == "open":
        out += let_in("udp", None, wan, host_ip)
    return out


def let_in(proto: str, port: int | None, wan: str, host_ip: str) -> list[list[str]]:
    """A port forward to `host_ip`: one port, or every port when None."""
    match = ["-i", wan, "-p", proto] + (["--dport", str(port)] if port else [])
    # -I: ahead of the rule that drops what arrives unasked, and a named port
    # ahead of an `open` router's forward of all of them.
    return [["iptables", "-t", "nat", "-I", "PREROUTING", *match,
             "-j", "DNAT", "--to-destination", host_ip],
            ["iptables", "-I", "FORWARD", *match, "-d", host_ip, "-j", "ACCEPT"]]
