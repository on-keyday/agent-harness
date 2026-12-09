#!/usr/bin/env python3
"""ssh_reach.py: let a host that cannot reach the harness server reach it over ssh.

A runner (or any client) on host H dials the server at a TCP address. When H
is on another network the address does not route. This opens one reverse
forward from THIS machine, which can reach the server and can ssh to H::

    H:127.0.0.1:<rport>  ==ssh -R==>  this machine  -->  <server host>:<server port>

so on H the server is ``ws:127.0.0.1:<rport>``. Nothing on the server changes
and nothing new is exposed: the forward binds H's loopback only.

    scripts/ssh_reach.py up   HOST [--server-cid CID] [--remote-port N]
    scripts/ssh_reach.py ls
    scripts/ssh_reach.py check HOST
    scripts/ssh_reach.py down  HOST

HOST is anything ``ssh`` accepts (an alias from ~/.ssh/config, a ProxyJump
chain, user@host). ``up`` leaves a small supervisor running that re-opens the
forward when ssh exits, so a dropped link heals; a runner's own reconnect loop
then dials through it again. State (pid, ports, log) lives in
$HARNESS_SSH_REACH_DIR, default harness-ssh-reach-<user> under the temp directory.

Only ``ws:`` server addresses can be forwarded: this carries TCP, and a udp
transport would not cross it.
"""

from __future__ import annotations

import argparse
import getpass
import json
import os
import re
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path


def parse_server_cid(cid: str) -> tuple[str, int]:
    """(host, port) of a ``ws:HOST:PORT`` server address; ValueError otherwise."""
    m = re.fullmatch(r"ws:(\[[0-9a-fA-F:.]+\]|[^:\s]+):(\d{1,5})(?:-\*|-\d+)?", cid.strip())
    if not m:
        raise ValueError(
            f"{cid!r} is not a ws:HOST:PORT server address "
            "(a udp: address cannot cross an ssh forward)"
        )
    host, port = m.group(1).strip("[]"), int(m.group(2))
    if not 1 <= port <= 65535:
        raise ValueError(f"port {port} out of range")
    return host, port


def first_ws_candidate(cids: str) -> tuple[str, int]:
    """The first ``ws:HOST:PORT`` entry of a comma-separated candidate list.

    A server address is often a list (a LAN name, a tailnet name, a URL); a
    udp: or URL entry cannot cross the forward and is skipped. ValueError when
    none is usable.
    """
    entries = [e.strip() for e in cids.split(",") if e.strip()]
    for e in entries:
        try:
            return parse_server_cid(e)
        except ValueError:
            continue
    raise ValueError(f"no ws:HOST:PORT entry in {cids!r} (a udp: or URL address cannot cross an ssh forward)")


def ssh_args(host: str, remote_port: int, server_host: str, server_port: int) -> list[str]:
    """The ssh command line that holds the reverse forward open."""
    target = f"[{server_host}]" if ":" in server_host else server_host
    return [
        "ssh", "-N",
        "-o", "BatchMode=yes",
        "-o", "ExitOnForwardFailure=yes",
        "-o", "ServerAliveInterval=15",
        "-o", "ServerAliveCountMax=3",
        "-R", f"127.0.0.1:{remote_port}:{target}:{server_port}",
        host,
    ]


def check_command(remote_port: int) -> str:
    """The remote shell snippet that succeeds when the forward accepts a connection."""
    return f"timeout 5 bash -c 'exec 3<>/dev/tcp/127.0.0.1/{remote_port}'"


def next_backoff(current: float, ran_for: float) -> float:
    """Seconds to wait before re-opening: doubles to 30, resets after a long run."""
    if ran_for >= 60:
        return 1.0
    return min(30.0, max(1.0, current * 2))


def state_dir() -> Path:
    # Under the temp directory, as scripts/dummy-harness.py keeps its state: a
    # forward is a process on this machine, so it and its record go together
    # when the machine restarts. getpass.getuser() only has to separate users
    # sharing a temp dir.
    d = os.environ.get("HARNESS_SSH_REACH_DIR")
    if d:
        return Path(d)
    root = Path(os.environ.get("TEMP") or tempfile.gettempdir()) if os.name == "nt" else Path(os.environ.get("TMPDIR") or "/tmp")
    return root / f"harness-ssh-reach-{getpass.getuser()}"


def slot_name(host: str) -> str:
    return re.sub(r"[^A-Za-z0-9_.@-]", "_", host)


def _paths(host: str) -> tuple[Path, Path]:
    n = slot_name(host)
    return state_dir() / f"{n}.json", state_dir() / f"{n}.log"


def _alive(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except OSError:
        return False
    return True


def _load(host: str) -> dict | None:
    f, _ = _paths(host)
    try:
        return json.loads(f.read_text())
    except (OSError, ValueError):
        return None


def serve(host: str, remote_port: int, server_host: str, server_port: int) -> int:
    """The supervisor: keep the forward open until killed."""
    child: subprocess.Popen | None = None

    def stop(_sig, _frm):
        if child and child.poll() is None:
            child.terminate()
        sys.exit(0)

    signal.signal(signal.SIGTERM, stop)
    delay = 0.5
    while True:
        started = time.monotonic()
        child = subprocess.Popen(ssh_args(host, remote_port, server_host, server_port))
        child.wait()
        delay = next_backoff(delay, time.monotonic() - started)
        print(f"ssh_reach: ssh exited ({child.returncode}); reopening in {delay:.0f}s", flush=True)
        time.sleep(delay)


def check(host: str, remote_port: int) -> bool:
    r = subprocess.run(
        ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", host, check_command(remote_port)],
        capture_output=True, text=True, timeout=30,
    )
    return r.returncode == 0


def cmd_up(a: argparse.Namespace) -> int:
    cid = a.server_cid or os.environ.get("HARNESS_SERVER_CID", "")
    if not cid:
        print("ssh_reach: no server address: pass --server-cid or set HARNESS_SERVER_CID", file=sys.stderr)
        return 2
    try:
        server_host, server_port = first_ws_candidate(cid)
    except ValueError as e:
        print(f"ssh_reach: {e}", file=sys.stderr)
        return 2
    remote_port = a.remote_port or server_port
    st = _load(a.host)
    if st and _alive(st["pid"]):
        print(f"ssh_reach: {a.host} is already up (pid {st['pid']}, remote port {st['remote_port']})")
        print(f"  on {a.host}: ws:127.0.0.1:{st['remote_port']}")
        return 0
    f, log = _paths(a.host)
    f.parent.mkdir(parents=True, exist_ok=True)
    with open(log, "ab") as lf:
        p = subprocess.Popen(
            [sys.executable, os.path.abspath(__file__), "_serve", a.host, str(remote_port), server_host, str(server_port)],
            stdout=lf, stderr=lf, stdin=subprocess.DEVNULL, start_new_session=True,
        )
    f.write_text(json.dumps({
        "pid": p.pid, "host": a.host, "remote_port": remote_port,
        "server_host": server_host, "server_port": server_port, "started": int(time.time()),
    }))
    for _ in range(a.wait):
        time.sleep(1)
        if p.poll() is not None:
            break
        try:
            if check(a.host, remote_port):
                print(f"ssh_reach: {a.host} reaches the server")
                print(f"  on {a.host}: ws:127.0.0.1:{remote_port}")
                return 0
        except subprocess.TimeoutExpired:
            pass
    tail = ""
    try:
        tail = "\n".join(log.read_text(errors="replace").splitlines()[-5:])
    except OSError:
        pass
    print(f"ssh_reach: {a.host} did not reach the server within {a.wait}s; the supervisor keeps trying "
          f"(`down {a.host}` stops it). Log {log}:\n{tail}", file=sys.stderr)
    return 1


def cmd_down(a: argparse.Namespace) -> int:
    st = _load(a.host)
    f, _ = _paths(a.host)
    if not st:
        print(f"ssh_reach: {a.host} is not up")
        return 0
    if _alive(st["pid"]):
        try:
            os.killpg(st["pid"], signal.SIGTERM)
        except OSError:
            os.kill(st["pid"], signal.SIGTERM)
    f.unlink(missing_ok=True)
    print(f"ssh_reach: {a.host} down")
    return 0


def cmd_ls(_a: argparse.Namespace) -> int:
    rows = []
    for f in sorted(state_dir().glob("*.json")) if state_dir().is_dir() else []:
        try:
            st = json.loads(f.read_text())
        except (OSError, ValueError):
            continue
        rows.append(st)
        state = "up" if _alive(st["pid"]) else "dead"
        print(f"{st['host']}\t{state}\tws:127.0.0.1:{st['remote_port']} -> {st['server_host']}:{st['server_port']}\tpid={st['pid']}")
    if not rows:
        print("(no forwards)")
    return 0


def cmd_check(a: argparse.Namespace) -> int:
    st = _load(a.host)
    if not st:
        print(f"ssh_reach: {a.host} is not up", file=sys.stderr)
        return 1
    ok = check(a.host, st["remote_port"])
    print(f"{a.host}\t{'reaches the server' if ok else 'CANNOT reach the server'}")
    return 0 if ok else 1


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(prog="ssh_reach.py", description=__doc__.split("\n\n")[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    up = sub.add_parser("up", help="open (and keep open) the forward for HOST")
    up.add_argument("host")
    up.add_argument("--server-cid", help="ws:HOST:PORT of the server (default: $HARNESS_SERVER_CID)")
    up.add_argument("--remote-port", type=int, default=0, help="loopback port on HOST (default: the server's port)")
    up.add_argument("--wait", type=int, default=20, help="seconds to wait for the forward to accept (default 20)")
    up.set_defaults(fn=cmd_up)
    dn = sub.add_parser("down", help="close the forward for HOST")
    dn.add_argument("host")
    dn.set_defaults(fn=cmd_down)
    sub.add_parser("ls", help="list forwards").set_defaults(fn=cmd_ls)
    ck = sub.add_parser("check", help="ask HOST whether the forward accepts a connection")
    ck.add_argument("host")
    ck.set_defaults(fn=cmd_check)
    sv = sub.add_parser("_serve")
    sv.add_argument("host")
    sv.add_argument("remote_port", type=int)
    sv.add_argument("server_host")
    sv.add_argument("server_port", type=int)
    sv.set_defaults(fn=lambda a: serve(a.host, a.remote_port, a.server_host, a.server_port))
    a = ap.parse_args(argv)
    return a.fn(a)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
