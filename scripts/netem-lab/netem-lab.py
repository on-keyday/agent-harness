#!/usr/bin/env python3
"""A shaped WAN path between harness-server and agent-runner, on one machine.

Three network namespaces under one user namespace: `srv` holds the server,
`cli` holds the runner, and `rtr` sits between them carrying the shaping, the
NAT and — when asked — a path-MTU black hole. No real root: `unshare --user
--map-root-user` supplies CAP_NET_ADMIN over the namespaces it owns.

Why this is not part of dummy-harness.py: that script starts the server and
the runner from ONE process on loopback, so both land in the same network
namespace and nothing can be inserted between them. Shaping loopback instead
would shape every other loopback user on the host, the operator's own terminal
sessions included.

Usage:
  netem-lab.py [--name N] up    [--profile P] [knobs...] [-- <runner flags>]
  netem-lab.py [--name N] env
  netem-lab.py [--name N] exec  {srv|rtr|cli|usr} -- <cmd...>
  netem-lab.py [--name N] bench [--runs N] [--size-mb N] [--routes A,B]
  netem-lab.py [--name N] bench-forward [--ip] [--runs N] [--size-mb N] [--pings N] [--routes A,B]
  netem-lab.py [--name N] shape [--profile P] [knobs...]
  netem-lab.py [--name N] path  {1|2} {up|down}
  netem-lab.py [--name N] failover [--leg N] [--timeout S]
  netem-lab.py [--name N] nat-check [--routes A,B]
  netem-lab.py [--name N] nat-matrix [--only A,B] [--jobs N]
  netem-lab.py [--name N] show
  netem-lab.py [--name N] down

Design: docs/superpowers/specs/2026-08-31-netem-lab-design.md
"""

from __future__ import annotations

import argparse
import concurrent.futures
import dataclasses
import getpass
import importlib.util
import ipaddress
import json
import math
import os
import re
import statistics
import secrets
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

_HERE = Path(__file__).resolve().parent
_SCRIPTS = _HERE.parent
sys.path.insert(0, str(_HERE))
sys.path.insert(0, str(_SCRIPTS))

import nats  # noqa: E402  (path set above)
import shaping  # noqa: E402
import nsutil  # noqa: E402

_DH_PATH = _SCRIPTS / "dummy-harness.py"


def _load_dummy_harness():
    """Borrow dummy-harness.py's pure helpers without modifying or copying it.

    Its filename has a hyphen, so it cannot be imported by name; this is the
    same importlib route scripts/test_dummy_harness.py already uses.
    """
    spec = importlib.util.spec_from_file_location("dummy_harness", _DH_PATH)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


dh = _load_dummy_harness()


def die(msg: str) -> "NoReturn":  # type: ignore[valid-type]
    print(f"netem-lab: {msg}", file=sys.stderr)
    raise SystemExit(1)


def setup_err(msg: str) -> "NoReturn":  # type: ignore[valid-type]
    print(f"netem-lab: SETUP: {msg}", file=sys.stderr)
    raise SystemExit(2)


def state_dir() -> Path:
    """Where instance records live.

    dh.tmp_root() reads TMPDIR (POSIX) or TEMP (Windows) — deliberately NOT
    tempfile.gettempdir(), which consults TMP first. dummy-harness.py's `env`
    exports TMP set to its own instance directory, and sourcing that in a shell
    once made every later call resolve its state directory inside the instance:
    `down` reported nothing to stop and left a server and a runner running with
    their state file orphaned.
    """
    return dh.tmp_root() / f"harness-netem-{getpass.getuser()}"


def state_path(name: str) -> Path:
    return state_dir() / f"{name}.json"


def write_state(name: str, st: dict) -> None:
    state_dir().mkdir(parents=True, exist_ok=True)
    state_path(name).write_text(json.dumps(st, indent=2), encoding="utf-8")


def read_state(name: str) -> dict | None:
    path = state_path(name)
    if not path.is_file():
        return None
    return json.loads(path.read_text(encoding="utf-8"))


# Killed in this order: the workload first so it stops using the namespaces,
# then the holders. Killing the user-namespace holder does NOT cascade — the
# other holders are separate processes, and a namespace lives as long as any
# process remains in it — so every one is named here explicitly.
_KILL_ORDER = ("OBSERVER_PID", "RUNNER_PID", "SERVER_PID", "OBS_PID", "USR_PID", "CLI_PID", "SRV_PID",
               "NCLI_PID", "NUSR_PID", "USERNS_PID")


def cmd_down(name: str) -> int:
    st = read_state(name)
    if st is None:
        print("netem-lab: nothing to stop")
        return 0
    for key in _KILL_ORDER:
        pid = st.get(key)
        if pid:
            dh.kill_pid(int(pid))
    tmp = st.get("TMP")
    if tmp and Path(tmp).is_dir():
        shutil.rmtree(tmp, ignore_errors=True)
    state_path(name).unlink(missing_ok=True)
    print("netem-lab: stopped")
    return 0


def _add_knob_flags(p: argparse.ArgumentParser) -> None:
    """The shaping knobs, shared by `up` and `shape`.

    Every default is None, which resolve_knobs() reads as "not given on the
    command line". A default of 0 would erase a profile's value for anyone who
    did not repeat it.
    """
    p.add_argument("--profile", default=None)
    p.add_argument("--delay", dest="delay_ms", type=float, default=None)
    p.add_argument("--jitter", dest="jitter_ms", type=float, default=None)
    p.add_argument("--loss", dest="loss_pct", type=float, default=None)
    p.add_argument("--reorder", dest="reorder_pct", type=float, default=None)
    p.add_argument("--rate", default=None)
    p.add_argument("--limit", type=int, default=None)
    p.add_argument("--mtu", type=int, default=None)
    p.add_argument("--pmtu-blackhole", dest="pmtu_blackhole",
                   action="store_const", const=True, default=None)
    p.add_argument("--conntrack-udp-timeout", dest="conntrack_udp_timeout",
                   type=int, default=None)
    p.add_argument("--no-nat", dest="nat", action="store_const",
                   const=False, default=None)


def _add_server_delay(p: argparse.ArgumentParser) -> None:
    p.add_argument("--server-delay", dest="server_delay", type=float,
                   default=None, metavar="MS",
                   help="one-way delay toward the server, in place of --delay "
                        "on that leg only (see leg_knobs)")


_KNOB_KEYS = ("delay_ms", "jitter_ms", "loss_pct", "reorder_pct", "rate",
              "limit", "mtu", "pmtu_blackhole", "conntrack_udp_timeout", "nat")


def knobs_from_args(args) -> shaping.Knobs:
    """The resolved knobs, warning on stderr when --mtu is below trsf's floor.
    Here because `up` and `shape` both resolve through it."""
    overrides = {k: getattr(args, k) for k in _KNOB_KEYS}
    try:
        knobs = shaping.resolve_knobs(args.profile, **overrides)
    except ValueError as e:
        die(str(e))
    warning = shaping.mtu_floor_warning(knobs)
    if warning:
        print(f"netem-lab: WARNING: {warning}", file=sys.stderr)
    return knobs


# Device names, (endpoint side, router side). The kernel caps an interface name
# at 15 bytes; these stay well under while still saying which side of which leg
# they are.
_DEV = {
    "srv": ("v-srv", "v-rtr-s"),
    "cli": ("v-cli", "v-rtr-c"),
    # Only with `up --client-host`; endpoints() says whether this lab has it.
    "usr": ("v-usr", "v-rtr-u"),
    # Only with `up --observer`.
    "obs": ("v-obs", "v-rtr-o"),
}


def endpoints(st: dict) -> tuple[str, ...]:
    """The namespaces of this lab that hang off the router, one leg each.

    `usr` is a host for harness-cli alone. Without it the client runs in `cli`,
    beside the runner, or in `srv`, and then `--route direct` and
    `--route forwarded` cannot be compared: from `cli` a direct dial never
    leaves the host, and from `srv` both routes cross the same one leg.
    """
    return ("srv", "cli") + tuple(
        ns for ns in ("usr", "obs") if st.get(_PID_KEY[ns]))


def client_ns(st: dict) -> str:
    """Where a measurement runs harness-cli."""
    return "usr" if st.get("USR_PID") else "cli"

# The optional SECOND server leg (`up --paths 2`), for testing a runner whose
# --server-cid lists more than one address. Kept out of _DEV because that map is
# keyed by NAMESPACE and every loop over it means "once per endpoint"; this is a
# second leg of ONE endpoint.
#
# Deliberately UNSHAPED and un-NAT'd: apply_shaping only touches the devices in
# _DEV, and the MASQUERADE rule names leg 1's device, so the second path carries
# no delay, loss or MTU narrowing and no address translation. It shows: a runner
# that has failed over appears at the CLIENT's own address rather than the
# router's. This leg exists to test reachability — whether a candidate list
# fails over — not to compare two shaped paths. Shaping both would need a
# per-leg knob set, which is a different feature and would make every existing
# measurement ambiguous about which path it was taken on.
_SRV_LEG2 = ("v-srv2", "v-rtr-s2")


def leg_devs(leg: int) -> tuple[str, str]:
    """(srv-side device, rtr-side device) for one server leg."""
    if leg not in (1, 2):
        die(f"leg must be 1 or 2, got {leg}")
    return _DEV["srv"] if leg == 1 else _SRV_LEG2

_PID_KEY = {"rtr": "USERNS_PID", "srv": "SRV_PID", "cli": "CLI_PID",
            "usr": "USR_PID", "obs": "OBS_PID", "ncli": "NCLI_PID", "nusr": "NUSR_PID"}

# The routers of `up --runner-nat` / `--client-nat`: (its outward device, rtr's
# end of it, the subnet between them). The host behind one keeps the leg and the
# address it has without it; only the namespace that holds the leg's router side
# changes (router_ns), and the shaping stays on that side.
_WAN = {
    "ncli": ("w-cli", "x-cli", "10.94.0.0/24"),
    "nusr": ("w-usr", "x-usr", "10.95.0.0/24"),
}


def router_ns(st: dict, ns: str) -> str:
    """The namespace a host's leg ends in: `rtr`, or the NAT it sits behind."""
    return st.get("ROUTER_OF", {}).get(ns, "rtr")


def placement(runner_nat: str, client_nat: str, server_behind_client: bool,
              runner_behind_client: bool) -> tuple[dict, dict]:
    """(host -> router namespace, NAT namespace -> kind) for `up`'s flags."""
    if (server_behind_client or runner_behind_client) and client_nat not in nats.TRANSLATING:
        raise ValueError("a host behind the client's NAT needs a --client-nat that "
                         "translates: " + ", ".join(nats.TRANSLATING))
    if runner_behind_client and runner_nat != "none":
        raise ValueError("--runner-behind-client puts the runner behind the client's "
                         "NAT; it cannot have a --runner-nat of its own")
    router_of, kinds = {}, {}
    if client_nat != "none":
        router_of["usr"], kinds["nusr"] = "nusr", client_nat
    if runner_nat != "none":
        router_of["cli"], kinds["ncli"] = "ncli", runner_nat
    if server_behind_client:
        router_of["srv"] = "nusr"
    if runner_behind_client:
        router_of["cli"] = "nusr"
    return router_of, kinds


def _addrs(cidr: str) -> tuple[str, str, int]:
    """(router address, endpoint address, prefix length) for one leg."""
    try:
        net = ipaddress.ip_network(cidr, strict=False)
    except ValueError as e:
        die(f"bad subnet {cidr!r}: {e}")
    hosts = list(net.hosts())
    if len(hosts) < 2:
        die(f"subnet {cidr} has fewer than two usable addresses")
    return str(hosts[0]), str(hosts[1]), net.prefixlen


def ns_env(st: dict) -> dict:
    """The environment for anything run inside the lab.

    main() scrubs HARNESS_* out of this process, which is right for what `up`
    spawns and wrong for everything run against the lab afterwards: the usual
    thing to run is harness-cli, and a scrubbed environment leaves it with no
    credential, so the server answers BadPsk — an error that reads as a WRONG
    operator secret rather than an absent one.

    This lives in the shared helper rather than in one verb. It was in cmd_exec
    alone at first, and `bench` — a second caller, added later — hit the same
    BadPsk on its first run. A guard belongs where every caller passes.
    """
    env = os.environ.copy()
    if st.get("HARNESS_OPERATOR_PSK"):
        env["HARNESS_OPERATOR_PSK"] = st["HARNESS_OPERATOR_PSK"]
    return env


def ns_run(st: dict, ns: str, argv: list[str], check: bool = True, **kw):
    """Run one command inside one of the lab's namespaces."""
    prefix = nsutil.nsenter_argv(int(st["USERNS_PID"]), int(st[_PID_KEY[ns]]))
    kw.setdefault("env", ns_env(st))
    proc = subprocess.run(
        [*prefix, *[str(a) for a in argv]],
        capture_output=True, text=True, encoding="utf-8", errors="replace",
        **kw,
    )
    if check and proc.returncode != 0:
        die(f"in ns {ns}: {' '.join(str(a) for a in argv)}\n"
            f"{(proc.stderr or proc.stdout).strip()}")
    return proc


def build_network(knobs: shaping.Knobs, subnet_a: str, subnet_b: str,
                  tmp: Path, subnet_c: str | None = None,
                  subnet_u: str | None = None,
                  subnet_o: str | None = None,
                  router_of: dict | None = None,
                  nat_kinds: dict | None = None) -> dict:
    """Create the namespaces, wire them, address them, and route them.

    subnet_u adds `usr`, a host of its own for harness-cli (see endpoints), and
    subnet_o `obs`, one outside every NAT for a runner that observes.
    router_of and nat_kinds put hosts behind NATs of their own (placement).

    Returns the pid and address fields for the state dict. Every namespace is
    held by a detached process; the holder for `rtr` also owns the user
    namespace that owns the other two, which is what makes moving a veth end
    between them legal without real root.
    """
    host_ns = nsutil.current_netns()

    rtr = nsutil.spawn_holder(
        [*nsutil.unshare_holder_argv(), "sleep", "infinity"], tmp / "rtr.log")
    nsutil.wait_for_namespace(rtr.pid, host_ns)
    st: dict = {"USERNS_PID": rtr.pid, "ROUTER_OF": router_of or {},
                "NATS": nat_kinds or {}}
    rtr_ns = os.readlink(f"/proc/{rtr.pid}/ns/net")

    legs = [("srv", subnet_a), ("cli", subnet_b)]
    if subnet_u:
        legs.append(("usr", subnet_u))
    if subnet_o:
        legs.append(("obs", subnet_o))
    for ns in [*(ns for ns, _ in legs), *st["NATS"]]:
        # `unshare --net` run INSIDE the user namespace, so the new network
        # namespace is OWNED by it. One created outside would belong to the
        # host's user namespace and be unreachable without real root.
        holder = nsutil.spawn_holder(
            [*nsutil.nsenter_argv(rtr.pid, rtr.pid),
             "unshare", "--net", "sleep", "infinity"],
            tmp / f"{ns}.log")
        nsutil.wait_for_namespace(holder.pid, host_ns, rtr_ns)
        st[_PID_KEY[ns]] = holder.pid

    for ns, cidr in legs:
        end_dev, rtr_dev = _DEV[ns]
        router = router_ns(st, ns)
        rtr_ip, end_ip, plen = _addrs(cidr)

        ns_run(st, router, ["ip", "link", "add", rtr_dev,
                           "type", "veth", "peer", "name", end_dev])
        ns_run(st, router, ["ip", "link", "set", end_dev,
                           "netns", st[_PID_KEY[ns]]])
        ns_run(st, router, ["ip", "addr", "add", f"{rtr_ip}/{plen}",
                           "dev", rtr_dev])
        ns_run(st, router, ["ip", "link", "set", rtr_dev, "up"])
        ns_run(st, ns, ["ip", "addr", "add", f"{end_ip}/{plen}", "dev", end_dev])
        ns_run(st, ns, ["ip", "link", "set", end_dev, "up"])
        ns_run(st, ns, ["ip", "link", "set", "lo", "up"])
        # A default route through the router, so each endpoint reaches the
        # other leg's subnet without a per-subnet route.
        ns_run(st, ns, ["ip", "route", "add", "default", "via", rtr_ip])
        st[f"{ns.upper()}_IP"] = end_ip
        st[f"{ns.upper()}_RTR_IP"] = rtr_ip

    if subnet_c:
        # A second leg to the SAME server, so `--server-cid A,B` has two real
        # addresses to choose between. Built after the loop above because it is
        # not a third endpoint: srv already has its address and its route.
        end_dev, rtr_dev = _SRV_LEG2
        rtr_ip, end_ip, plen = _addrs(subnet_c)
        ns_run(st, "rtr", ["ip", "link", "add", rtr_dev,
                           "type", "veth", "peer", "name", end_dev])
        ns_run(st, "rtr", ["ip", "link", "set", end_dev,
                           "netns", st[_PID_KEY["srv"]]])
        ns_run(st, "rtr", ["ip", "addr", "add", f"{rtr_ip}/{plen}",
                           "dev", rtr_dev])
        ns_run(st, "rtr", ["ip", "link", "set", rtr_dev, "up"])
        ns_run(st, "srv", ["ip", "addr", "add", f"{end_ip}/{plen}", "dev", end_dev])
        ns_run(st, "srv", ["ip", "link", "set", end_dev, "up"])
        # A SECOND default route at a higher metric, so srv's replies follow
        # whichever leg is up. The kernel withdraws a route whose link is down,
        # which is what makes `path 1 down` promote this one with no extra step
        # — the same way a host with two uplinks behaves. The first leg's route
        # is left exactly as the one-path lab writes it.
        ns_run(st, "srv", ["ip", "route", "add", "default",
                           "via", rtr_ip, "metric", "200"])
        st["SRV_IP2"] = end_ip
        st["SRV_RTR_IP2"] = rtr_ip
        st["SUBNET_C"] = subnet_c

    for nat, kind in st["NATS"].items():
        _build_nat(st, nat, kind)
    ns_run(st, "rtr", ["sysctl", "-qw", "net.ipv4.ip_forward=1"])

    st["SUBNET_A"] = subnet_a
    st["SUBNET_B"] = subnet_b
    return st


def _build_nat(st: dict, nat: str, kind: str) -> None:
    """Join one NAT router to `rtr` and give it its rules.

    rtr gets no route to what is behind a translating one, so a private address
    is as unreachable from outside as it is on the internet.
    """
    wan, rtr_dev, cidr = _WAN[nat]
    host = {"ncli": "cli", "nusr": "usr"}[nat]
    rtr_ip, wan_ip, plen = _addrs(cidr)
    ns_run(st, "rtr", ["ip", "link", "add", rtr_dev, "type", "veth",
                       "peer", "name", wan])
    ns_run(st, "rtr", ["ip", "link", "set", wan, "netns", st[_PID_KEY[nat]]])
    ns_run(st, "rtr", ["ip", "addr", "add", f"{rtr_ip}/{plen}", "dev", rtr_dev])
    ns_run(st, "rtr", ["ip", "link", "set", rtr_dev, "up"])
    ns_run(st, nat, ["ip", "addr", "add", f"{wan_ip}/{plen}", "dev", wan])
    ns_run(st, nat, ["ip", "link", "set", wan, "up"])
    ns_run(st, nat, ["ip", "link", "set", "lo", "up"])
    ns_run(st, nat, ["ip", "route", "add", "default", "via", rtr_ip])
    ns_run(st, nat, ["sysctl", "-qw", "net.ipv4.ip_forward=1"])
    for rule in nats.rules(kind, wan, st[f"{host.upper()}_IP"]):
        ns_run(st, nat, rule)
    if kind == "firewall":
        ns_run(st, "rtr", ["ip", "route", "add", st[f"{host.upper()}_IP"],
                           "via", wan_ip])
    st[f"{nat.upper()}_WAN_IP"] = wan_ip


def apply_middlebox(st: dict, knobs: shaping.Knobs) -> None:
    """The knobs that model a broken path, all acting in `rtr`.

    None is set by any profile: each of these produces a stall that would
    otherwise read as a congestion-control result, so it has to be switched on
    deliberately.

    Everything is rebuilt from scratch on each call rather than appended to, so
    `shape` can turn one OFF on a live lab instead of only ever adding a rule.
    """
    # The MTU goes on the SRV LEG only, both ends of it — a narrow link BEYOND
    # the router, which is the shape path-MTU discovery is actually about.
    # Narrowing the cli leg too would make v-rtr-c drop cli's oversized frames
    # on receive, before any routing decision: a black hole by accident, and
    # one that --pmtu-blackhole could then take the credit for.
    srv_end, srv_rtr = _DEV["srv"]
    mtu = knobs.mtu if knobs.mtu is not None else 1500
    ns_run(st, router_ns(st, "srv"), ["ip", "link", "set", srv_rtr, "mtu", str(mtu)])
    ns_run(st, "srv", ["ip", "link", "set", srv_end, "mtu", str(mtu)])

    # OUTPUT, not FORWARD. The ICMP fragmentation-needed is GENERATED BY the
    # router when it cannot forward an oversized packet, so it leaves through
    # OUTPUT; a FORWARD rule would only see ICMP transiting from somewhere
    # else and would never fire here.
    ns_run(st, "rtr", ["iptables", "-F", "OUTPUT"])
    if knobs.pmtu_blackhole:
        ns_run(st, "rtr", ["iptables", "-A", "OUTPUT", "-p", "icmp",
                           "--icmp-type", "fragmentation-needed", "-j", "DROP"])

    if knobs.conntrack_udp_timeout is not None:
        # Per-network-namespace, so this leaves the host's values untouched.
        # Setting it below the transport's keepalive interval is how a NAT
        # mapping is made to expire under a live connection — the failure that
        # on a real path takes minutes of idling and here takes seconds.
        for key in ("nf_conntrack_udp_timeout",
                    "nf_conntrack_udp_timeout_stream"):
            ns_run(st, "rtr", ["sysctl", "-qw",
                               f"net.netfilter.{key}="
                               f"{knobs.conntrack_udp_timeout}"])


def leg_knobs(ns: str, knobs: shaping.Knobs,
              server_delay: float | None) -> shaping.Knobs:
    """One leg's shaping: the lab's, with --server-delay on the srv leg.

    A packet is shaped where it leaves the router, so srv's delay is paid by
    what goes TO the server and by nothing between the other two hosts: that is
    a distant server with a client and a runner near each other. The round trip
    to the server is then --delay plus --server-delay.
    """
    if ns != "srv" or server_delay is None:
        return knobs
    return dataclasses.replace(knobs, delay_ms=server_delay)


def apply_shaping(st: dict, knobs: shaping.Knobs,
                  server_delay: float | None = None) -> None:
    """(Re-)apply the middlebox behaviour, the qdiscs and the NAT.

    Shaping goes on the ROUTER side of each veth, in the egress direction. A
    packet cli->srv is delayed once, on v-rtr-s; the reply is delayed once, on
    v-rtr-c. That is why the configured delay is one-way and the round trip is
    twice it.

    Every tc command is `replace`, so this is the same code path for `up` and
    for `shape` on a live lab.
    """
    apply_middlebox(st, knobs)
    for ns in endpoints(st):
        _, rtr_dev = _DEV[ns]
        for cmd in shaping.qdisc_commands(rtr_dev, leg_knobs(ns, knobs, server_delay)):
            ns_run(st, router_ns(st, ns), cmd)

    # NAT is rebuilt from scratch each time rather than appended to, so
    # `shape --no-nat` on a live lab REMOVES it instead of stacking a rule.
    ns_run(st, "rtr", ["iptables", "-t", "nat", "-F", "POSTROUTING"])
    if knobs.nat and not st.get("NATS"):
        _, srv_rtr_dev = _DEV["srv"]
        ns_run(st, "rtr", ["iptables", "-t", "nat", "-A", "POSTROUTING",
                           "-o", srv_rtr_dev, "-j", "MASQUERADE"])


_LISTEN_PROBE = (
    "import socket,sys\n"
    "try:\n"
    "    socket.create_connection((sys.argv[1], int(sys.argv[2])),\n"
    "                             timeout=0.5).close()\n"
    "except OSError:\n"
    "    raise SystemExit(1)\n"
)


def _ns_listening(st: dict, ns: str, ip: str, port: int) -> bool:
    """Whether something accepts a TCP connection at ip:port inside `ns`.

    A connect rather than a parse of `ss -ltn`: it needs no extra tool and it
    tests the property actually wanted. Run through this interpreter, which is
    reachable at the same path inside the namespace because only the user and
    network namespaces were unshared — the mount namespace is shared, so every
    filesystem path means the same thing on both sides.
    """
    return ns_run(st, ns, [sys.executable, "-c", _LISTEN_PROBE, ip, str(port)],
                  check=False).returncode == 0


def _ns_spawn(st: dict, ns: str, argv: list[str], log: Path) -> subprocess.Popen:
    """Start a long-lived process inside one of the lab's namespaces."""
    prefix = nsutil.nsenter_argv(int(st["USERNS_PID"]), int(st[_PID_KEY[ns]]))
    fh = log.open("wb")
    return subprocess.Popen(
        [*prefix, *[str(a) for a in argv]],
        stdout=fh, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL,
        start_new_session=True, env=os.environ.copy(),
    )


def _tail(path: Path, n: int) -> str:
    try:
        return path.read_text(encoding="utf-8", errors="replace")[-n:]
    except OSError:
        return f"(no {path.name})"


# How long `up` waits for the runner to show in `ls`, the probe calls included.
# Each probe gets what is left of it: an `ls` whose reply the path cannot carry
# never returns, and with no limit it held `up` forever.
_REGISTER_TIMEOUT_S = 30.0


def start_harness(st: dict, args, extra: list[str]) -> None:
    """Start harness-server in `srv` and agent-runner in `cli`.

    make build, not go build: harness-server embeds webui/static/main.wasm and
    refuses to start without it. A server that never starts would make every
    later check trivially pass, which is worse than a loud failure.

    Each daemon's pid is written to the state file as soon as it exists: `down`
    kills only what that file names, and `up` can fail or be killed at any
    point after a spawn.
    """
    if getattr(args, "build", True):
        dh.build()

    tmp = Path(st["TMP"])
    repo = tmp / "repo"
    data = tmp / "data"
    repo.mkdir(parents=True, exist_ok=True)
    data.mkdir(parents=True, exist_ok=True)
    subprocess.run(["git", "-C", str(repo), "init", "-q"], check=True)
    subprocess.run(
        ["git", "-C", str(repo), "-c", "user.email=lab@example.invalid",
         "-c", "user.name=lab", "commit", "-q", "--allow-empty",
         "-m", "netem-lab repo"],
        check=True,
    )

    port = dh.pick_port()
    runner_key = tmp / "runner-key"
    dh.seed_runner_key(runner_key, data, "netem-lab")
    if st.get("OBS_IP"):
        dh.seed_runner_key(tmp / "observer-key", data, "observer")
    # The operator secret: what this lab's harness-cli proves.
    psk = "netem-" + secrets.token_urlsafe(12).replace("-", "").replace("_", "")
    srv_ip = st["SRV_IP"]
    legs = [srv_ip] + ([st["SRV_IP2"]] if st.get("SRV_IP2") else [])
    # The server binds its own namespace's address. The runner's DIAL target is
    # derived from that address, never from the bind string — those are
    # different things even when they look alike, and using one for the other
    # has cost this project a cross-OS bug before (rewriteProxyViaForLocalDial).
    #
    # CID stays ONE address because harness-cli takes one; only the runner takes
    # a list (runner.ServerCandidates). Keeping them separate is also what lets
    # `bench` and the `exec` recipes go on working unchanged with two legs.
    cid = f"{args.transport}:{srv_ip}:{port}-*"
    # A server behind the client's NAT is reached from outside through a port
    # forward on that NAT, so the runner dials the NAT's address and the client
    # the server's own.
    dial = legs
    if router_ns(st, "srv") != "rtr" and router_ns(st, "cli") != router_ns(st, "srv"):
        nat = router_ns(st, "srv")
        for proto in ("udp", "tcp"):
            for rule in nats.let_in(proto, port, _WAN[nat][0], srv_ip):
                ns_run(st, nat, rule)
        dial = [st[f"{nat.upper()}_WAN_IP"]]
    runner_cid = ",".join(f"{args.transport}:{ip}:{port}-*" for ip in dial)

    # Two legs means the server has to answer on BOTH of its addresses, so it
    # binds every interface. That also gives it a loopback route, which is the
    # only address `failover` can ask `ls` over while one leg is down. One leg
    # keeps the narrower per-address bind this lab has always used.
    bind = f":{port}" if len(legs) > 1 else f"{srv_ip}:{port}"

    server = _ns_spawn(st, "srv", [
        dh.daemon.bin_path("harness-server"),
        "--listen", bind,
        "--udp-listen", bind,
        "--operator-psk", psk,
        "--data-dir", str(data),
        *getattr(args, "server_args", []),
    ], tmp / "server.log")
    st["SERVER_PID"] = server.pid
    write_state(args.name, st)

    ready = False
    for _ in range(60):
        if server.poll() is not None:
            break
        if _ns_listening(st, "srv", srv_ip, port):
            ready = True
            break
        time.sleep(0.25)
    if not ready:
        sys.stderr.write(_tail(tmp / "server.log", 2000))
        dh.kill_pid(server.pid)
        setup_err(f"server never listened on {srv_ip}:{port}")

    runner_args = [
        dh.daemon.bin_path("agent-runner"),
        "--server-cid", runner_cid, "--runner-key-file", str(runner_key),
        "--roots", str(repo),
        "--no-worktree", "--max-tasks", "4",
    ]
    # No profile at all beats one that registers and then fails per task; an
    # absent `bash` agent is rejected at session open with a name you can act on.
    bash = dh.agent_presets.bash_bin()
    if bash:
        runner_args += ["--agent-profiles", dh.agent_presets.agent_profiles_json(["bash"])]
    if args.agent == "claude":
        runner_args += [
            "--agent-bin", "claude",
            "--agent-args", f"--model {args.model}",
            "--agent-oneshot-argv",
            "--output-format stream-json --verbose {args} -p {prompt}",
            "--agent-resume-oneshot-argv",
            "--output-format stream-json --verbose {args} --continue -p {prompt}",
            "--agent-resume-interactive-argv", "{args} --continue",
        ]
    else:
        fake = tmp / "fake-claude.py"
        fake.write_text(dh.FAKE_AGENT, encoding="utf-8")
        runner_args += [
            "--agent-bin", sys.executable,
            "--agent-oneshot-argv",
            f"{fake} --output-format stream-json --verbose {{args}} -p {{prompt}}",
            "--agent-resume-oneshot-argv",
            f"{fake} --output-format stream-json --verbose {{args}} "
            f"--continue -p {{prompt}}",
            "--agent-resume-interactive-argv", f"{fake} {{args}} --continue",
        ]
    runner_args += extra

    runner = _ns_spawn(st, "cli", runner_args, tmp / "runner.log")
    st["RUNNER_PID"] = runner.pid
    write_state(args.name, st)

    os.environ["HARNESS_OPERATOR_PSK"] = psk
    cli_bin = str(dh.daemon.bin_path("harness-cli"))
    registered = False
    probe_hung = False
    deadline = time.monotonic() + _REGISTER_TIMEOUT_S
    while time.monotonic() < deadline:
        if runner.poll() is not None:
            break
        try:
            out = ns_run(st, "cli", [cli_bin, "--server-cid", runner_cid.split(",")[0], "ls"],
                         check=False, timeout=max(deadline - time.monotonic(), 0.1))
        except subprocess.TimeoutExpired:
            probe_hung = True
            break
        if "agent=" in out.stdout:
            registered = True
            break
        time.sleep(0.25)
    if not registered:
        sys.stderr.write(_tail(tmp / "runner.log", 2000))
        dh.kill_pid(runner.pid)
        dh.kill_pid(server.pid)
        if probe_hung:
            setup_err(f"the registration probe (`harness-cli ls`) got no answer "
                      f"within {_REGISTER_TIMEOUT_S:g}s; a reply the path cannot "
                      f"carry looks like this (is --mtu below the floor?)")
        setup_err("runner never registered")

    if st.get("OBS_IP"):
        _start_observer(st, args, runner_cid.split(",")[0], psk, data)

    st.update({"HARNESS_OPERATOR_PSK": psk, "CID": cid, "RUNNER_CID": runner_cid,
               "REPO": str(repo), "SERVER_PORT": port})


def _start_observer(st: dict, args, cid: str, psk: str, data: Path) -> None:
    """A second runner, on `obs`, that names itself an observer of direct
    attempts. It listens on udp, which is what the others ask it on; the server
    dials it."""
    tmp = Path(st["TMP"])
    port = dh.pick_port()
    empty = tmp / "observer-root"
    empty.mkdir()
    roots = tmp / "observer-roots.json"
    roots.write_text(json.dumps({"roots": [{"path": str(empty), "worktree": False}],
                                 "observer": f"{st['OBS_IP']}:{port}"}), encoding="utf-8")
    proc = _ns_spawn(st, "obs", [
        dh.daemon.bin_path("agent-runner"), "--udp-listen", f"0.0.0.0:{port}",
        "--runner-key-file", str(tmp / "observer-key"),
        "--server-pubkey-file", str(data / "server-key.pub"),
        "--roots-file", str(roots), "--hostname", "observer",
        "--agent-bin", sys.executable,
    ], tmp / "observer.log")
    st["OBSERVER_PID"] = proc.pid
    write_state(args.name, st)
    cli = [str(dh.daemon.bin_path("harness-cli")), "--server-cid", cid]
    deadline = time.monotonic() + _REGISTER_TIMEOUT_S
    out = None
    while time.monotonic() < deadline and proc.poll() is None:
        out = ns_run(st, "cli", ["timeout", "10", *cli, "server", "dial-runner",
                                 f"udp:{st['OBS_IP']}:{port}-*"], check=False)
        if out.returncode == 0:
            return
        time.sleep(0.25)
    sys.stderr.write(_tail(tmp / "observer.log", 2000))
    setup_err("the server could not reach the observer: "
              + ((out.stderr or out.stdout).strip() if out else "it exited"))


def cmd_env(name: str) -> int:
    st = read_state(name)
    if st is None:
        die(f"no instance named {name!r}; run 'up' first")
    # The consuming shell is a different process from this one (task_env).
    print(dh.task_env.unset_line())
    # TMP is deliberately NOT exported; see state_dir() for the leak that one
    # caused in the tool this borrows from.
    for key in ("HARNESS_OPERATOR_PSK", "CID", "REPO", "SERVER_PORT"):
        print(f"export {key}='{st[key]}'")
    # RUNNER_CID can be a LIST and CID never is: harness-cli takes one address,
    # the runner takes candidates. Exported separately so neither is pasted
    # where the other belongs.
    for key in ("RUNNER_CID", "SRV_IP2"):
        if st.get(key):
            print(f"export {key}='{st[key]}'")
    print(f"export NETEM_LAB_NAME='{name}'")
    print("# harness-cli must run INSIDE the lab: the host namespace has no")
    print(f"# route to {st['SRV_IP']}, so a call from here TIMES OUT rather")
    print("# than saying anything. Use:")
    print(f"#   scripts/netem-lab/netem-lab.py --name {name} exec cli -- \\")
    print("#     harness-cli --server-cid \"$CID\" ls")
    return 0


def calibrate(st: dict, knobs: shaping.Knobs,
              server_delay: float | None = None) -> None:
    """Ping across every pair of hosts and print measured against configured
    RTT: the runner to the server and, with `--client-host`, the client to both.

    A lab whose measured RTT does not match its profile is not a lab, and the
    cheapest moment to find that out is before any measurement is taken.
    """
    pairs = [("cli", "srv")]
    if "usr" in endpoints(st):
        pairs += [("usr", "srv"), ("usr", "cli")]
    # Only what answers a ping: not a host behind a NAT the other is outside of.
    pairs = [(frm, to) for frm, to in pairs
             if router_ns(st, to) in ("rtr", router_ns(st, frm))]
    for frm, to in pairs:
        proc = ns_run(st, frm,
                      ["ping", "-c", "3", "-q", "-W", "5", st[f"{to.upper()}_IP"]],
                      check=False)
        line = next((l for l in proc.stdout.splitlines()
                     if "rtt" in l or "round-trip" in l), "")
        if proc.returncode != 0 or not line:
            die(f"calibration ping {frm} -> {to} failed; the lab is wired but "
                f"not carrying traffic:\n{proc.stdout}{proc.stderr}")
        there = leg_knobs(to, knobs, server_delay).delay_ms
        back = leg_knobs(frm, knobs, server_delay).delay_ms
        print(f"netem-lab: {frm} -> {to}  configured RTT {there + back:g}ms "
              f"({there:g}ms out, {back:g}ms back)")
        print(f"netem-lab: {frm} -> {to}  measured   {line.strip()}")


def cmd_up(args, extra: list[str]) -> int:
    problems = nsutil.preflight_problems()
    if problems:
        setup_err("\n         ".join(problems))
    if read_state(args.name) is not None:
        die(f"an instance named {args.name!r} is already recorded at "
            f"{state_path(args.name)}; run 'down' first")

    knobs = knobs_from_args(args)
    try:
        router_of, nat_kinds = placement(args.runner_nat, args.client_nat,
                                         args.server_behind_client,
                                         args.runner_behind_client)
    except ValueError as e:
        die(str(e))
    if nat_kinds:
        if args.paths == 2:
            die("--paths 2 and a NAT of one host's own cannot be combined")
        # NATs of their own replace the one in `rtr`, and need the client apart.
        args.client_host = True
        knobs = dataclasses.replace(knobs, nat=False)
    tmp = Path(tempfile.mkdtemp(prefix="harness-netem.", dir=str(dh.tmp_root())))
    st = build_network(knobs, args.subnet_a, args.subnet_b, tmp,
                       args.subnet_c if args.paths == 2 else None,
                       args.subnet_u if args.client_host else None,
                       args.subnet_o if args.observer else None,
                       router_of, nat_kinds)
    st["TMP"] = str(tmp)
    st["PROFILE"] = args.profile or ""
    if args.client_host and knobs.nat:
        print("netem-lab: WARNING: with the NAT on, the server sees the runner at "
              "the router's address, which is where `--route direct` then dials: "
              "it cannot connect. Add --no-nat to measure it.", file=sys.stderr)
    apply_shaping(st, knobs, args.server_delay)
    # Written BEFORE anything that can fail from here on: the state file is the
    # only record of what to kill, and losing it strands three namespace
    # holders with nothing naming them.
    write_state(args.name, st)

    calibrate(st, knobs, args.server_delay)
    start_harness(st, args, extra)
    write_state(args.name, st)
    print(f"netem-lab: up  name={args.name}  "
          f"srv={st['SRV_IP']}  cli={st['CLI_IP']}"
          + (f"  srv2={st['SRV_IP2']} (leg 2, UNSHAPED)" if st.get("SRV_IP2") else ""))
    if st.get("SRV_IP2"):
        print("netem-lab: 'path 1 down' kills the first leg; 'failover' measures "
              "the runner moving off it")
    print("netem-lab: 'netem-lab.py exec cli -- <cmd>' runs inside the lab; "
          "'down' stops it")
    return 0


def cmd_exec(name: str, ns: str, argv: list[str]) -> int:
    st = read_state(name)
    if st is None:
        die(f"no instance named {name!r}; run 'up' first")
    if not argv:
        die("exec needs a command after `--`")
    prefix = nsutil.nsenter_argv(int(st["USERNS_PID"]), int(st[_PID_KEY[ns]]))
    # ns_env re-injects this instance's operator secret; see there for why. It means `exec`
    # works whether or not the caller ran `eval "$(netem-lab.py env)"` first.
    return subprocess.run([*prefix, *argv], env=ns_env(st)).returncode


def cmd_show(name: str) -> int:
    st = read_state(name)
    if st is None:
        die(f"no instance named {name!r}; run 'up' first")
    for ns in endpoints(st):
        _, rtr_dev = _DEV[ns]
        router = router_ns(st, ns)
        print(f"--- {router}:{rtr_dev} (egress toward {ns}) ---")
        # -s carries sent / dropped / overlimits / backlog, which is what
        # separates "the bottleneck queue overflowed" from "netem dropped it".
        print(ns_run(st, router,
                     ["tc", "-s", "qdisc", "show", "dev", rtr_dev]).stdout)
    print("--- rtr: conntrack entries ---")
    ct = ns_run(st, "rtr", ["conntrack", "-C"], check=False)
    print(ct.stdout.strip() if ct.returncode == 0 else "(conntrack-tools absent)")
    print("--- rtr: nat ---")
    print(ns_run(st, "rtr",
                 ["iptables", "-t", "nat", "-S", "POSTROUTING"]).stdout.strip())
    for nat, kind in st.get("NATS", {}).items():
        print(f"--- {nat}: {kind}, outside address {st[f'{nat.upper()}_WAN_IP']} ---")
        print(ns_run(st, nat, ["iptables", "-t", "nat", "-S"]).stdout.strip())
        print(ns_run(st, nat, ["iptables", "-S"]).stdout.strip())
    print("--- addresses ---")
    for ns in endpoints(st):
        print(f"{ns}: {st[f'{ns.upper()}_IP']} via {st[f'{ns.upper()}_RTR_IP']}")
    if st.get("SRV_IP2"):
        print(f"srv leg 2: {st['SRV_IP2']} via {st['SRV_RTR_IP2']} (unshaped)")
        print("--- server legs ---")
        for leg in (1, 2):
            srv_dev, rtr_dev = leg_devs(leg)
            state = ns_run(st, "rtr", ["ip", "-br", "link", "show", rtr_dev],
                           check=False).stdout.strip()
            print(f"leg {leg}: {state or '(absent)'}")
    return 0


def _pin(st: dict, cpus: list[int]) -> str:
    """Pin the server and the runner to cores of their own.

    CPU affinity is not namespaced, so this is set from the host against the
    pids the state file already records. Returns a line describing what was
    done, or why it was not.
    """
    if len(cpus) < 3:
        return f"pinning skipped: {len(cpus)} cpu(s) available, need 3"
    placed = []
    for key, cpu in (("SERVER_PID", cpus[0]), ("RUNNER_PID", cpus[1])):
        pid = st.get(key)
        if not pid:
            continue
        proc = subprocess.run(["taskset", "-cp", str(cpu), str(pid)],
                              capture_output=True, text=True)
        if proc.returncode == 0:
            placed.append(f"{key.split('_')[0].lower()}=cpu{cpu}")
    placed.append(f"client=cpu{cpus[2]}")
    return "pinned " + " ".join(placed)


def _bench_payload(st: dict, size_mb: int) -> Path:
    """The file every run pushes. Generated once and reused: regenerating it
    per run would put `dd` and the page cache inside the measurement."""
    path = Path(st["TMP"]) / f"bench-{size_mb}mb.bin"
    if not path.is_file() or path.stat().st_size != size_mb * 1024 * 1024:
        with path.open("wb") as f:
            chunk = os.urandom(1024 * 1024)
            for _ in range(size_mb):
                f.write(chunk)
    return path


def _sink_task(st: dict, cns: str, cli_bin: str) -> str:
    """Start the task whose runner end a benchmark uses; its id."""
    task = ns_run(st, cns, [cli_bin, "--server-cid", st["CID"], "session",
                              "new", "-d", "--oneshot", "--agent", "bash",
                              "--repo", st["REPO"],
                              "--prompt", "sleep 3600"]).stdout
    task_id = next((ln.strip() for ln in task.splitlines()
                    if len(ln.strip()) == 32 and all(c in "0123456789abcdef"
                                                     for c in ln.strip())), "")
    if not task_id:
        die("could not start the sink task; does this lab have a `bash` agent "
            f"profile?\n{task}")
    time.sleep(4)  # let it reach Running, or it is refused
    return task_id


def cmd_bench(args) -> int:
    """Push the same file N times and report the spread as well as the middle.

    The spread is the point. A single run of this workload was measured
    spanning 6.76-12.70 MB/s on one unchanged build — so a lone number carries
    no information about a change smaller than about 2x, and two of this
    project's "findings" were once exactly that. The resolution line at the
    bottom says what this particular run can actually distinguish.
    """
    st = read_state(args.name)
    if st is None:
        die(f"no instance named {args.name!r}; run 'up' first")
    if not st.get("CID"):
        die("this lab has no harness running; `bench` needs one")

    cpus = sorted(os.sched_getaffinity(0))
    pin_note = _pin(st, cpus) if args.pin else "pinning disabled (--no-pin)"
    payload = _bench_payload(st, args.size_mb)
    size = payload.stat().st_size
    cli_bin = str(dh.daemon.bin_path("harness-cli"))

    routes = args.routes.split(",")
    cns = client_ns(st)

    task_id = _sink_task(st, cns, cli_bin)

    prefix: list[str] = []
    if args.pin and len(cpus) >= 3:
        prefix = ["taskset", "-c", str(cpus[2])]

    print(f"netem-lab: bench  name={args.name}  profile={st.get('PROFILE') or '(knobs)'}  "
          f"client={cns}  size={args.size_mb}MB  runs={args.runs}(+1 warm-up)")
    print(f"netem-lab: {pin_note}")

    # Interleaved: every round runs each route once, so a load that comes and
    # goes on this host falls on all of them alike.
    rates: dict[str, list[float]] = {r: [] for r in routes}
    failed = {r: 0 for r in routes}
    for i in range(args.runs + 1):
        for route in routes:
            start = time.monotonic()
            # A push whose control message was lost waits for an answer that
            # does not come. SIGQUIT makes it say where it waits.
            proc = ns_run(st, cns, ["timeout", "-s", "QUIT", "-k", "5",
                                    str(args.push_timeout),
                                    *prefix, cli_bin, "--server-cid", st["CID"],
                                    "file", "push", "-f", "--route", route,
                                    task_id, str(payload), f"bench{i}"],
                          check=False)
            elapsed = time.monotonic() - start
            if proc.returncode != 0:
                # Counted, not fatal: a route that is sometimes not there is
                # part of what comparing routes has to report.
                failed[route] += 1
                if proc.returncode == 124:
                    print(f"  run {i:<4} {route:<10} HUNG: not done after "
                          f"{args.push_timeout}s; it was in")
                    print(_own_frames(proc.stderr))
                    continue
                print(f"  run {i:<4} {route:<10} FAILED after {elapsed:.1f}s: "
                      f"{(proc.stderr or proc.stdout).strip()[:300]}")
                continue
            rate = size / elapsed / 1e6
            if i == 0:
                # Discarded: the first push pays page-cache misses on the
                # payload and whatever the connection does on its first bulk
                # transfer.
                print(f"  warm-up  {route:<10} {rate:6.2f} MB/s  (discarded)")
            else:
                rates[route].append(rate)
                print(f"  run {i:<4} {route:<10} {rate:6.2f} MB/s")

    ns_run(st, cns, [cli_bin, "--server-cid", st["CID"], "cancel", task_id],
           check=False)
    for route in routes:
        print(f"  === {route}  failed={failed[route]}")
        print(_bench_summary(rates[route]))
    return 1 if any(failed.values()) else 0


_PROBE = _HERE / "forward_probe.py"
_FORWARD_SERVICE_PORT = 18080
_FORWARD_LOCAL_PORT = 18081
_LINK_IPS = ("10.200.0.1", "10.200.0.2")
_LINK_SPEC = ["--ip", _LINK_IPS[0] + "/30", "--ip-peer", _LINK_IPS[1]]


def _link_up(log: str) -> bool:
    """Whether `forward --ip` has said its forward is registered, which it says
    once the devices at both ends are up."""
    return re.search(r"\(task \w+, fwd \d+\)", log) is not None


def cmd_bench_forward(args) -> int:
    """Drive a tcp service beside the runner through `forward -L`, or with --ip
    through an ip link, per route.

    Two figures, because they answer different questions: the time of a small
    round trip on an open connection, and the rate of one bulk transfer each
    way. The route word `none` connects to the service itself, with no harness
    in between: what the path alone costs.
    """
    st = read_state(args.name)
    if st is None:
        die(f"no instance named {args.name!r}; run 'up' first")
    if not st.get("CID"):
        die("this lab has no harness running; `bench-forward` needs one")
    cpus = sorted(os.sched_getaffinity(0))
    pin_note = _pin(st, cpus) if args.pin else "pinning disabled (--no-pin)"
    cli_bin = str(dh.daemon.bin_path("harness-cli"))
    routes = args.routes.split(",")
    cns = client_ns(st)
    tmp = Path(st["TMP"])
    runner_ip = st["CLI_IP"]
    task_id = _sink_task(st, cns, cli_bin)
    prefix = ["taskset", "-c", str(cpus[2])] if args.pin and len(cpus) >= 3 else []
    print(f"netem-lab: bench-forward  {'--ip link' if args.ip else '-L'}  name={args.name}  client={cns}  size={args.size_mb}MB  "
          f"pings={args.pings}  runs={args.runs}(+1 warm-up)")
    print(f"netem-lab: {pin_note}")

    got: dict[str, list[dict]] = {r: [] for r in routes}
    failed = {r: 0 for r in routes}
    service = _ns_spawn(st, "cli", [sys.executable, _PROBE, "serve", "0.0.0.0",
                                    _FORWARD_SERVICE_PORT], tmp / "forward-service.log")
    try:
        for i in range(args.runs + 1):
            for route in routes:
                r = _forward_run(st, args, cns, cli_bin, prefix, task_id, route, runner_ip)
                if isinstance(r, str):
                    failed[route] += 1
                    print(f"  run {i:<4} {route:<10} FAILED: {r}")
                    continue
                what = "warm-up " if i == 0 else f"run {i:<4}"
                bulk = f"   up {r['up_mbps']:7.2f}   down {r['down_mbps']:7.2f} MB/s" if args.size_mb else ""
                print(f"  {what} {route:<10} p50 {statistics.median(r['rtt_ms']):8.2f} ms{bulk}"
                      f"{'  (discarded)' if i == 0 else ''}", flush=True)
                if i:
                    got[route].append(r)
    finally:
        _stop(service)
        ns_run(st, cns, [cli_bin, "--server-cid", st["CID"], "cancel", task_id], check=False)
    for route in routes:
        print(_forward_summary(route, got[route], failed[route]))
    return 1 if any(failed.values()) else 0


def _forward_run(st, args, cns, cli_bin, prefix, task_id, route, runner_ip) -> dict | str:
    """One forward and one drive of it: the figures, or why there are none."""
    fwd = None
    host, port = runner_ip, _FORWARD_SERVICE_PORT
    log = Path(st["TMP"]) / "forward.log"
    if route != "none":
        host, port = "127.0.0.1", _FORWARD_LOCAL_PORT
        spec = ["-L", f"{port}:127.0.0.1:{_FORWARD_SERVICE_PORT}"]
        if args.ip:
            host, port = _LINK_IPS[1], _FORWARD_SERVICE_PORT
            spec = _LINK_SPEC
        fwd = _start_forward(st, cns, [*prefix, cli_bin], route, task_id, spec, log)
    try:
        # A connect waits for a -L's listener by itself. Before a link's device
        # is up the same connect would go out by the lab's own route.
        if args.ip and fwd and (why := _wait_link(fwd, log)):
            return why
        if args.ip and args.settle and fwd:
            time.sleep(args.settle)
        proc = ns_run(st, cns, ["timeout", str(args.run_timeout), *prefix, sys.executable, _PROBE,
                                "drive", host, port, "--size-mb", args.size_mb,
                                "--pings", args.pings], check=False)
        if proc.returncode != 0:
            why = "not done in time" if proc.returncode == 124 else proc.stderr.strip()[-200:]
            return f"{why}; the forward said: {_tail(log, 200) if fwd else '-'}"
        return json.loads(proc.stdout)
    finally:
        if fwd:
            _stop(fwd)


def _start_forward(st, cns, cli_argv, route, task_id, spec, log: Path) -> subprocess.Popen:
    argv = nsutil.nsenter_argv(int(st["USERNS_PID"]), int(st[_PID_KEY[cns]]))
    with log.open("wb") as fh:
        return subprocess.Popen(
            [*argv, *cli_argv, "--server-cid", st["CID"], "forward", "--route", route, task_id, *spec],
            stdout=fh, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL,
            start_new_session=True, env=ns_env(st))


def _wait_link(fwd: subprocess.Popen, log: Path) -> str | None:
    """Wait for both devices of a `forward --ip`; the reason when they do not come."""
    end = time.monotonic() + 30
    while not _link_up(_tail(log, 4000)):
        if fwd.poll() is not None or time.monotonic() > end:
            return f"the link did not come up: {_tail(log, 200)}"
        time.sleep(0.05)
    return None


def cmd_narrow_link(args) -> int:
    """One tcp transfer through an ip link while one end's leg gets narrower.

    The leg is narrowed at the router's end alone, which drops what is too long in
    both directions, and the transport ignores the router's ICMP: nobody is told.
    Exits 1 when a transfer did not go on after it.
    """
    st = read_state(args.name)
    if st is None:
        die(f"no instance named {args.name!r}; run 'up' first")
    if not st.get("CID") or not st.get("USR_PID"):
        die("`narrow-link` needs `up --client-host`, with the harness")
    cli_bin = str(dh.daemon.bin_path("harness-cli"))
    cns, dev = client_ns(st), _DEV[args.leg][1]
    leg = lambda mtu: ns_run(st, router_ns(st, args.leg), ["ip", "link", "set", dev, "mtu", str(mtu)])
    task_id = _sink_task(st, cns, cli_bin)
    service = _ns_spawn(st, "cli", [sys.executable, _PROBE, "serve", "0.0.0.0", _FORWARD_SERVICE_PORT],
                        Path(st["TMP"]) / "forward-service.log")
    stalled = False
    try:
        for route in args.routes.split(","):
            leg(1500)
            log = Path(st["TMP"]) / "forward.log"
            fwd = _start_forward(st, cns, [cli_bin], route, task_id, _LINK_SPEC, log)
            try:
                if why := _wait_link(fwd, log):
                    die(why)
                time.sleep(args.settle)
                watch = threading.Timer(args.at, leg, (args.to,))
                watch.start()
                proc = ns_run(st, cns, [sys.executable, _PROBE, "watch", _LINK_IPS[1], _FORWARD_SERVICE_PORT,
                                        "--seconds", args.seconds], check=False)
                watch.join()
                if proc.returncode != 0:
                    die(proc.stderr.strip()[-300:])
                text, ok = _narrow_summary(json.loads(proc.stdout)["at"], args.at, args.seconds)
                stalled = stalled or not ok
                print(f"  {route:<10} {text}", flush=True)
                for line in log.read_text(errors="replace").splitlines():
                    if " mtu " in line and "->" in line:
                        print(f"             {line[line.index('ip link:'):]}")
            finally:
                _stop(fwd)
    finally:
        leg(1500)
        _stop(service)
        ns_run(st, cns, [cli_bin, "--server-cid", st["CID"], "cancel", task_id], check=False)
    return 1 if stalled else 0


def _narrow_summary(at: list[float], cut: float, end: float) -> tuple[str, bool]:
    """What crossed before and after `cut`, the longest silence after it, and
    whether the last fifth of the time still carried anything."""
    kb = 64 * 1024 / 1e6
    before = [t for t in at if t < cut]
    after = [t for t in at if t >= cut]
    edges = [cut, *after, end]
    gap = max(b - a for a, b in zip(edges, edges[1:]))
    ok = any(t > end - (end - cut) / 5 for t in after)
    return (f"before {len(before) * kb / cut:6.2f} MB/s   after {len(after) * kb / (end - cut):6.2f} MB/s   "
            f"longest silence {gap:5.1f} s   {'goes on' if ok else 'STALLED'}"), ok


def _stop(proc: subprocess.Popen) -> None:
    """End a process started in a session of its own, and wait for it."""
    try:
        os.killpg(proc.pid, signal.SIGINT)
        proc.wait(timeout=10)
    except subprocess.TimeoutExpired:
        os.killpg(proc.pid, signal.SIGKILL)
        proc.wait()
    except ProcessLookupError:
        proc.wait()


def _percentile(xs: list[float], q: float) -> float:
    """The smallest value that at least q of xs do not exceed."""
    xs = sorted(xs)
    return xs[max(math.ceil(q * len(xs)) - 1, 0)]


def _forward_summary(route: str, runs: list[dict], failed: int) -> str:
    if not runs:
        return f"  === {route}  failed={failed}  (no successful runs)"
    rtt = [x for r in runs for x in r["rtt_ms"]]
    out = (f"  === {route}  failed={failed}  runs={len(runs)}\n"
           f"  round trip  n={len(rtt)}  p50={_percentile(rtt, .5):.2f}  p95={_percentile(rtt, .95):.2f}  "
           f"max={max(rtt):.2f} ms")
    for key, word in (("up_mbps", "up  "), ("down_mbps", "down")):
        v = [r[key] for r in runs if key in r]
        if not v:  # --size-mb 0
            continue
        sd = statistics.stdev(v) if len(v) > 1 else 0.0
        med = statistics.median(v)
        out += f"\n  {word}        median={med:.2f} MB/s  stdev={sd / med * 100:.0f}%  min={min(v):.2f}  max={max(v):.2f}"
    return out


def _own_frames(dump: str) -> str:
    """The lines of a goroutine dump that name this repository's functions."""
    own = [ln.strip() for ln in dump.splitlines()
           if ln.startswith("github.com/on-keyday/agent-harness/")]
    return "\n".join(f"    {ln[:160]}" for ln in dict.fromkeys(own)) or "    (no goroutine dump)"


def _bench_summary(rates: list[float]) -> str:
    """Format the run set, ending with what it can resolve.

    The resolution figure is 2 standard errors of a difference between two
    such run sets — 2*s*sqrt(2/n) — expressed against the median. Below it,
    two builds cannot be told apart by this benchmark, and reporting a smaller
    difference as an improvement is reporting noise.
    """
    if not rates:
        return "  (no successful runs)"
    med = statistics.median(rates)
    if len(rates) < 2:
        return (f"  n=1  {med:.2f} MB/s — one run resolves nothing; "
                f"use --runs 5 or more")
    sd = statistics.stdev(rates)
    resolvable = 2 * sd * math.sqrt(2 / len(rates)) / med * 100
    return (
        f"  ---\n"
        f"  n={len(rates)}  median={med:.2f}  mean={statistics.mean(rates):.2f}  "
        f"stdev={sd:.2f} ({sd / med * 100:.0f}%)  "
        f"min={min(rates):.2f}  max={max(rates):.2f}  "
        f"spread={max(rates) / min(rates):.2f}x\n"
        f"  RESOLUTION: this run can distinguish differences larger than about "
        f"{resolvable:.0f}%.\n"
        f"  A change measuring smaller than that has not been shown to do "
        f"anything — raise --runs to narrow it."
    )


def cmd_shape(args) -> int:
    """Re-shape a running lab without restarting anything.

    Path conditions that change mid-transfer cannot be tested by a tool that
    only sets conditions at startup, and re-running `up` would restart the
    processes under test — losing exactly the connection whose behaviour is in
    question.

    Nearly free: every tc command was already `replace`, and every iptables
    chain is flushed before being rebuilt, so this reuses `up`'s path whole.
    """
    st = read_state(args.name)
    if st is None:
        die(f"no instance named {args.name!r}; run 'up' first")
    knobs = knobs_from_args(args)
    apply_shaping(st, knobs, args.server_delay)
    st["PROFILE"] = args.profile or ""
    write_state(args.name, st)
    print(f"netem-lab: reshaped  delay={knobs.delay_ms:g}ms one-way  "
          f"rate={knobs.rate or 'unlimited'}  loss={knobs.loss_pct:g}%  "
          f"limit={knobs.limit}  nat={'on' if knobs.nat else 'off'}")
    return 0


def cmd_path(name: str, leg: int, action: str) -> int:
    """Take one server leg down, or bring it back.

    BOTH ends of the leg, deliberately. Downing only the router side leaves the
    srv end merely carrier-less, and carrier loss does NOT withdraw srv's route
    — so replies would keep leaving through a dead link and every failure would
    present as a blackhole regardless of which one you meant to model. With both
    ends down it is unambiguous: rtr has no route to that server address, so the
    next dial to it fails outright, and srv's higher-metric default takes over.
    """
    st = read_state(name)
    if st is None:
        die(f"no instance named {name!r}; run 'up' first")
    if not st.get("SRV_IP2"):
        die("this lab has one path; `up --paths 2` builds the second")
    srv_dev, rtr_dev = leg_devs(leg)
    ns_run(st, "rtr", ["ip", "link", "set", rtr_dev, action])
    ns_run(st, "srv", ["ip", "link", "set", srv_dev, action])
    print(f"netem-lab: leg {leg} {action}  ({rtr_dev} + {srv_dev})")
    return 0


def _runner_row(st: dict) -> tuple[str, str] | None:
    """(RunnerID, the runner's connection id as the SERVER sees it), or None.

    Asked over loopback from inside `srv`, which is the only address that stays
    reachable whichever leg is down — that is what the all-interfaces bind of
    `up --paths 2` is for. `ws:` regardless of the lab's --transport, because
    the server binds both legs' listeners to the same address either way.

    The connection id is the discriminator rather than the address in it: with
    NAT on it also names the leg (the router's address on the leg the packets
    arrived through), and with --no-nat it does not — but a RECONNECT always
    produces a different connection id, which is the property being measured.
    """
    cli_bin = str(dh.daemon.bin_path("harness-cli"))
    lo_cid = f"ws:127.0.0.1:{st['SERVER_PORT']}-*"
    out = ns_run(st, "srv", [cli_bin, "--server-cid", lo_cid, "ls"],
                 check=False).stdout or ""
    body = out.split("TASKS")[0]
    m = re.search(r"\bid=([0-9a-f]{32})\b.*?\bcid=(\S+)", body, re.S)
    return (m.group(1), m.group(2)) if m else None


def cmd_failover(args) -> int:
    """Kill the leg the runner is using and measure it arriving on the other.

    This is the measurement `--server-cid A,B` exists for, and it cannot be made
    on loopback: it needs two paths that can be taken away independently, which
    is what this lab has and dummy-harness.py by construction does not.

    Two assertions, and the second is the one the feature was designed around:
    the runner comes back, and the server keeps it as the SAME RunnerID —
    Registry.Add's takeover, rather than a second row for one process.
    """
    st = read_state(args.name)
    if st is None:
        die(f"no instance named {args.name!r}; run 'up' first")
    if not st.get("SRV_IP2"):
        die("failover needs two paths; `up --paths 2`")
    if not st.get("CID"):
        die("this lab has no harness running; `failover` needs one")

    before = _runner_row(st)
    if before is None:
        die("no runner is registered, so there is nothing to fail over")
    rid, cid_before = before
    srv_dev, rtr_dev = leg_devs(args.leg)
    print(f"netem-lab: runner {rid[:8]} on conn {cid_before}")
    print(f"netem-lab: taking leg {args.leg} down, waiting up to "
          f"{args.timeout:g}s for it to move")

    ns_run(st, "rtr", ["ip", "link", "set", rtr_dev, "down"])
    ns_run(st, "srv", ["ip", "link", "set", srv_dev, "down"])
    t0 = time.monotonic()
    moved = None
    while time.monotonic() - t0 < args.timeout:
        row = _runner_row(st)
        if row is not None and row[1] != cid_before:
            moved = row
            break
        time.sleep(1.0)
    elapsed = time.monotonic() - t0

    # Restored before reporting: a run that failed its assertion should leave a
    # lab you can look at, not one with a leg still down.
    ns_run(st, "rtr", ["ip", "link", "set", rtr_dev, "up"], check=False)
    ns_run(st, "srv", ["ip", "link", "set", srv_dev, "up"], check=False)

    if moved is None:
        print(f"netem-lab: FAILED — still on {cid_before} after {elapsed:.0f}s")
        print("netem-lab: leg restored; 'show' for the link states")
        return 1
    rid_after, cid_after = moved
    print(f"netem-lab: moved to {cid_after} in {elapsed:.0f}s")
    if rid_after != rid:
        print(f"netem-lab: FAILED — RunnerID changed {rid[:8]} -> "
              f"{rid_after[:8]}; the server took it for a new process")
        return 1
    print(f"netem-lab: RunnerID survived ({rid[:8]}) — the registry treated it "
          "as the same runner on a new connection")
    print("netem-lab: the WAIT is set by objproto's connection GC "
          "(connectionTimeout = 1 min, runner.Connect), not by --ping-interval: "
          "neither a withdrawn route nor a blackhole makes a send FAIL, so "
          "CannotSend never fires. ~70s measured for both.")
    return 0


_CONN_ROW = re.compile(r"^\s+(\w+:\S+)-\d+\s+(runner|agent/cli|cli|operator)\b", re.M)


def cmd_nat_check(args) -> int:
    """Push one small file by each route and say which arrived, with the
    addresses the server has for the two ends: what `direct` dials and punches."""
    st = read_state(args.name)
    if st is None:
        die(f"no instance named {args.name!r}; run 'up' first")
    cli_bin = str(dh.daemon.bin_path("harness-cli"))
    cns = client_ns(st)
    base = [cli_bin, "--server-cid", st["CID"]]
    conns = ns_run(st, cns, [*base, "conns"]).stdout
    seen = {"runner": "?", "client": "?"}
    for addr, role in _CONN_ROW.findall(conns):
        if st.get("OBS_IP") and f":{st['OBS_IP']}:" in addr:
            continue
        seen["runner" if role == "runner" else "client"] = addr
    task_id = _sink_task(st, cns, cli_bin)
    payload = Path(st["TMP"]) / "nat-check.bin"
    payload.write_bytes(os.urandom(64 * 1024))
    out = {"seen": seen, "routes": {}}
    for route in args.routes.split(","):
        start = time.monotonic()
        proc = ns_run(st, cns, ["timeout", "-k", "5", "40", *base, "file", "push",
                                "-f", "--route", route, task_id, str(payload),
                                f"nat-check-{route}"], check=False)
        out["routes"][route] = {
            "ok": proc.returncode == 0,
            "seconds": round(time.monotonic() - start, 1),
            "error": "" if proc.returncode == 0 else
                     (proc.stderr or proc.stdout).strip()[-300:],
        }
    ns_run(st, cns, [*base, "cancel", task_id], check=False)
    if args.json:
        print(json.dumps(out))
        return 0
    print(f"netem-lab: the server sees the runner at {seen['runner']}, "
          f"the client at {seen['client']}")
    for route, r in out["routes"].items():
        print(f"  {route:<10} {'arrived' if r['ok'] else 'FAILED '} "
              f"after {r['seconds']:g}s  {r['error']}")
    return 0


def direct_expected(server: str, client: str, runner: str) -> bool:
    """Whether `direct` gets through, by the table of §7 of the 2026-12-31
    direct-route-nat-traversal design. It fails where one end's port changes per
    destination and the other lets in only a port it has sent to."""
    if runner == "same":
        return True
    picky = ("firewall", "port-restricted", "symmetric")
    return not (client == "symmetric" and runner in picky
                or runner == "symmetric" and client in picky)


def nat_cells() -> dict[str, list[str]]:
    """Name -> `up` flags of every arrangement `nat-matrix` tries."""
    cells = {f"public/{c}/{r}": ["--client-nat", c, "--runner-nat", r]
             for c in nats.KINDS for r in nats.KINDS}
    # The server on the client's own network, reached from outside by a port
    # forward: a server at home, a runner elsewhere.
    cells |= {f"home/port-restricted/{r}": ["--client-nat", "port-restricted",
                                            "--server-behind-client",
                                            "--runner-nat", r]
              for r in nats.KINDS}
    cells["public/port-restricted/same"] = [
        "--client-nat", "port-restricted", "--runner-behind-client"]
    return cells


def _nat_cell(name: str, transport: str, observer: bool, flags: list[str]) -> dict:
    """Stand one lab up, check it, take it down. In processes of their own, so
    cells run side by side."""
    me = [sys.executable, str(Path(__file__).resolve()), "--name", name]
    env = dict(os.environ, PYTHONUNBUFFERED="1")
    run = lambda *a: subprocess.run([*me, *a], capture_output=True, text=True, env=env)
    try:
        up = run("up", "--client-host", "--no-nat", "--delay", "5", "--no-build",
                 "--transport", transport, *(["--observer"] if observer else []), *flags)
        if up.returncode != 0:
            return {"setup": (up.stderr or up.stdout).strip()[-400:]}
        got = run("nat-check", "--json", "--routes", "direct,forwarded")
        if got.returncode != 0:
            return {"setup": (got.stderr or got.stdout).strip()[-400:]}
        return json.loads(got.stdout.strip().splitlines()[-1])
    finally:
        run("down")


def cmd_nat_matrix(args) -> int:
    """Which arrangements of NATs `--route direct` gets through.

    `forwarded` is the control: where it fails too, the cell says nothing about
    the path between the two hosts.
    """
    problems = nsutil.preflight_problems()
    if problems:
        setup_err("\n         ".join(problems))
    cells = {k: v for k, v in nat_cells().items()
             if not args.only or any(w in k for w in args.only.split(","))}
    if not cells:
        die(f"--only {args.only!r} matches no cell; they are named "
            "server/client/runner, e.g. public/port-restricted/symmetric")
    dh.build()
    started = time.monotonic()
    with concurrent.futures.ThreadPoolExecutor(args.jobs) as pool:
        done = dict(zip(cells, pool.map(
            lambda kv: _nat_cell(f"{args.name}-{kv[0]}", args.transport,
                                 args.observer, kv[1]),
            ((i, flags) for i, flags in enumerate(cells.values())))))
    print(f"{'server':<8}{'client':<17}{'runner':<17}{'direct':<16}{'forwarded':<12}"
          f"{'runner seen at':<24}client seen at")
    bad = differ = 0
    for cell, got in done.items():
        server, client, runner = cell.split("/")
        head = f"{server:<8}{client:<17}{runner:<17}"
        if "setup" in got:
            bad += 1
            print(f"{head}NOT RUN: {got['setup']}")
            continue
        word = lambda r: f"{'yes' if r['ok'] else 'NO'} ({r['seconds']:g}s)"
        d, f = got["routes"]["direct"], got["routes"]["forwarded"]
        bad += not f["ok"]
        wrong = args.observer and d["ok"] != direct_expected(server, client, runner)
        differ += wrong
        print(f"{head}{word(d):<16}{word(f):<12}{got['seen']['runner']:<24}"
              f"{got['seen']['client']}" + ("   <- NOT AS DESIGNED" if wrong else ""))
        if not d["ok"] and args.errors:
            print(f"        {d['error']}")
    print(f"netem-lab: {len(done)} arrangements in {time.monotonic() - started:.0f}s"
          + (f"; {bad} say nothing (not run, or the control failed)" if bad else "")
          + (f"; {differ} differ from the design's table" if differ else
             "; direct as the design's table says" if args.observer else ""))
    return 1 if bad or differ else 0


def main(argv: list[str]) -> int:
    dh.survive_undisplayable_output()
    dh.scrub_own_env()

    if "--" in argv:
        cut = argv.index("--")
        argv, extra = argv[:cut], argv[cut + 1:]
    else:
        extra = []

    p = argparse.ArgumentParser(prog="netem-lab.py", add_help=True)
    p.add_argument("--name", default="default")
    sub = p.add_subparsers(dest="sub", required=True)

    up = sub.add_parser("up")
    _add_knob_flags(up)
    _add_server_delay(up)
    up.add_argument("--client-host", dest="client_host", action="store_true",
                    help="a third host, `usr`, for harness-cli alone: what "
                         "comparing --route direct with the others needs")
    for who, host in (("runner", "runner's host"), ("client", "client's host")):
        up.add_argument(f"--{who}-nat", dest=f"{who}_nat", default="none",
                        choices=tuple(nats.KINDS),
                        help=f"a router of its own in front of the {host}, in "
                             "place of the one in `rtr`; implies --client-host")
    up.add_argument("--server-behind-client", action="store_true",
                    help="the server on the client's network, reached from "
                         "outside through a port forward on the client's NAT")
    up.add_argument("--runner-behind-client", action="store_true",
                    help="the runner behind the client's NAT too")
    up.add_argument("--observer", action="store_true",
                    help="a host outside every NAT with a runner that observes "
                         "direct attempts (`observer` in its roots file)")
    up.add_argument("--subnet-o", dest="subnet_o", default="10.96.0.0/24")
    up.add_argument("--no-build", dest="build", action="store_false", default=True,
                    help="use the binaries that are there")
    up.add_argument("--subnet-u", dest="subnet_u", default="10.93.0.0/24")
    up.add_argument("--agent", default="fake", choices=("claude", "fake"))
    up.add_argument("--model", default="claude-haiku-4-5-20251001")
    up.add_argument("--transport", default="udp", choices=("udp", "ws"))
    up.add_argument("--subnet-a", dest="subnet_a", default="10.90.0.0/24")
    up.add_argument("--subnet-b", dest="subnet_b", default="10.91.0.0/24")
    # A second, UNSHAPED leg to the same server, so --server-cid can carry two
    # candidates. Default 1 leaves the topology byte-identical to before.
    up.add_argument("--paths", type=int, choices=(1, 2), default=1)
    up.add_argument("--subnet-c", dest="subnet_c", default="10.92.0.0/24")
    # Words after `--` go to the RUNNER, which left the server with no way to
    # be configured at all — and the server is the process a transfer spends
    # most of its CPU in, so it is the one you want --pprof-listen on.
    # Repeatable; appended after this script's own server flags.
    #
    # Use the `=` form for anything starting with a dash —
    # `--server-arg=--pprof-listen --server-arg=10.90.0.2:6060`. Without it
    # argparse reads the next token as a flag of its own and refuses.
    up.add_argument("--server-arg", dest="server_args", action="append",
                    default=[], metavar="FLAG",
                    help="extra flag for harness-server; repeatable. Use "
                         "--server-arg=--flag for dash-leading values.")

    sub.add_parser("env")
    ex = sub.add_parser("exec")
    ex.add_argument("ns", choices=tuple(_PID_KEY))
    sh = sub.add_parser("shape")
    _add_knob_flags(sh)
    _add_server_delay(sh)
    bench = sub.add_parser("bench")
    bench.add_argument("--runs", type=int, default=6)
    bench.add_argument("--size-mb", dest="size_mb", type=int, default=100)
    bench.add_argument("--routes", default="splice",
                       help="comma-separated `file push --route` words, run in "
                            "turn within each round")
    bench.add_argument("--push-timeout", dest="push_timeout", type=int, default=300,
                       help="seconds after which one push counts as hung "
                            "(reported apart, never part of a rate)")
    bench.add_argument("--no-pin", dest="pin", action="store_false", default=True)
    bf = sub.add_parser("bench-forward")
    bf.add_argument("--runs", type=int, default=6)
    bf.add_argument("--ip", action="store_true", default=False,
                    help="over an ip link (forward --ip) instead of a -L")
    bf.add_argument("--size-mb", dest="size_mb", type=int, default=16)
    bf.add_argument("--pings", type=int, default=50)
    bf.add_argument("--routes", default="none,splice",
                    help="comma-separated `forward --route` words, run in turn within "
                         "each round; `none` is the service without the harness")
    bf.add_argument("--run-timeout", dest="run_timeout", type=int, default=300)
    bf.add_argument("--settle", type=float, default=0,
                    help="seconds an ip link gets, before it is driven, to find its mtu")
    bf.add_argument("--no-pin", dest="pin", action="store_false", default=True)
    nl = sub.add_parser("narrow-link")
    nl.add_argument("--routes", default="splice,forwarded,direct")
    nl.add_argument("--to", type=int, default=1300, help="the leg's new mtu, from 1500")
    nl.add_argument("--leg", choices=("usr", "cli"), default="usr", help="the client's, or the runner's")
    nl.add_argument("--at", type=float, default=4, help="seconds into the transfer")
    nl.add_argument("--seconds", type=float, default=20)
    nl.add_argument("--settle", type=float, default=4)
    pa = sub.add_parser("path")
    pa.add_argument("leg", type=int, choices=(1, 2))
    pa.add_argument("action", choices=("up", "down"))
    fo = sub.add_parser("failover")
    fo.add_argument("--leg", type=int, choices=(1, 2), default=1)
    fo.add_argument("--timeout", type=float, default=150.0)
    nc = sub.add_parser("nat-check")
    nc.add_argument("--routes", default="direct,forwarded")
    nc.add_argument("--json", action="store_true")
    nm = sub.add_parser("nat-matrix")
    nm.add_argument("--only", default="", help="run only the arrangements whose "
                    "name (server/client/runner) contains one of these words")
    nm.add_argument("--transport", default="udp", choices=("udp", "ws"),
                    help="of both ends toward the server")
    nm.add_argument("--no-observer", dest="observer", action="store_false",
                    default=True, help="only the server observes; then nothing is "
                    "compared with the design's table")
    nm.add_argument("--errors", action="store_true",
                    help="print why each direct push failed")
    nm.add_argument("--jobs", type=int, default=8, help="labs at a time")
    sub.add_parser("show")
    sub.add_parser("down")

    args = p.parse_args(argv)

    if args.sub == "down":
        return cmd_down(args.name)
    if args.sub == "up":
        return cmd_up(args, extra)
    if args.sub == "exec":
        return cmd_exec(args.name, args.ns, extra)
    if args.sub == "show":
        return cmd_show(args.name)
    if args.sub == "env":
        return cmd_env(args.name)
    if args.sub == "shape":
        return cmd_shape(args)
    if args.sub == "bench":
        return cmd_bench(args)
    if args.sub == "bench-forward":
        return cmd_bench_forward(args)
    if args.sub == "narrow-link":
        return cmd_narrow_link(args)
    if args.sub == "nat-check":
        return cmd_nat_check(args)
    if args.sub == "nat-matrix":
        return cmd_nat_matrix(args)
    if args.sub == "path":
        return cmd_path(args.name, args.leg, args.action)
    if args.sub == "failover":
        return cmd_failover(args)
    die(f"unhandled subcommand {args.sub!r}")


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
