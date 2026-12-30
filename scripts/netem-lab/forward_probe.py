#!/usr/bin/env python3
"""The two ends of `netem-lab bench-forward`: a tcp service, and what drives it.

  forward_probe.py serve HOST PORT
  forward_probe.py drive HOST PORT --size-mb N --pings N
  forward_probe.py watch HOST PORT --seconds N

A connection starts with one line naming its job: `echo` sends back whatever
arrives, `take N` reads N bytes and answers one, `give N` sends N bytes. `drive`
prints one JSON object: `rtt_ms`, one figure per ping on one connection, and
`up_mbps` / `down_mbps` (MB/s), each on a connection of its own and timed from
its first byte to the far end's last word, so bytes sitting in a buffer on the
way do not count as delivered. `--size-mb 0` does the pings alone.

`watch` sends for N seconds on one connection, on which `count` answers one byte
per 64 KB that arrived, and prints `at`: when each of those came, in seconds.
"""

from __future__ import annotations

import argparse
import json
import socket
import threading
import time

CHUNK = 64 * 1024
PING = b"x" * 64


def recv_exact(s: socket.socket, n: int) -> None:
    while n:
        got = len(s.recv(min(n, CHUNK)))
        if not got:
            raise ConnectionError(f"closed with {n} bytes to come")
        n -= got


def send_n(s: socket.socket, n: int) -> None:
    block = b"\xa5" * CHUNK
    while n:
        k = min(n, CHUNK)
        s.sendall(block[:k])
        n -= k


def serve_one(s: socket.socket) -> None:
    with s:
        s.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        line = b""
        while not line.endswith(b"\n"):
            c = s.recv(1)
            if not c:
                return
            line += c
        job, _, n = line.decode().strip().partition(" ")
        if job == "echo":
            while data := s.recv(CHUNK):
                s.sendall(data)
        elif job == "take":
            recv_exact(s, int(n))
            s.sendall(b"!")
        elif job == "count":
            while True:
                recv_exact(s, CHUNK)
                s.sendall(b"!")
        elif job == "give":
            send_n(s, int(n))


def serve(host: str, port: int) -> None:
    with socket.create_server((host, port)) as ln:
        while True:
            s, _ = ln.accept()
            threading.Thread(target=serve_one, args=(s,), daemon=True).start()


def connect(host: str, port: int, wait: float, job: str) -> socket.socket:
    """Connect, waiting for the listener: a forward needs a moment to come up."""
    end = time.monotonic() + wait
    while True:
        try:
            s = socket.create_connection((host, port), timeout=120)
            break
        except ConnectionRefusedError:
            if time.monotonic() > end:
                raise
            time.sleep(0.05)
    s.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
    s.sendall(job.encode() + b"\n")
    return s


def drive(host: str, port: int, size: int, pings: int) -> dict:
    rtt = []
    with connect(host, port, 30, "echo") as s:
        for i in range(pings + 1):
            start = time.perf_counter()
            s.sendall(PING)
            recv_exact(s, len(PING))
            if i:  # the first also pays for the connection behind the forward
                rtt.append((time.perf_counter() - start) * 1e3)
    if not size:
        return {"rtt_ms": rtt}
    with connect(host, port, 0, f"take {size}") as s:
        start = time.perf_counter()
        send_n(s, size)
        recv_exact(s, 1)
        up = size / (time.perf_counter() - start) / 1e6
    start = time.perf_counter()
    with connect(host, port, 0, f"give {size}") as s:
        recv_exact(s, size)
        down = size / (time.perf_counter() - start) / 1e6
    return {"rtt_ms": rtt, "up_mbps": up, "down_mbps": down}


def watch(host: str, port: int, seconds: float) -> dict:
    at: list[float] = []
    with connect(host, port, 30, "count") as s:
        start = time.monotonic()

        def acks() -> None:
            while True:
                try:
                    got = s.recv(CHUNK)
                except TimeoutError:  # the socket's, set for the sending side
                    continue
                except OSError:
                    return
                if not got:
                    return
                at.extend([time.monotonic() - start] * len(got))

        t = threading.Thread(target=acks, daemon=True)
        t.start()
        s.settimeout(0.2)
        block = memoryview(b"\xa5" * CHUNK)
        while time.monotonic() - start < seconds:
            try:
                s.send(block)
            except TimeoutError:
                pass  # nothing moves: that is what is being watched
        s.shutdown(socket.SHUT_RDWR)
        t.join()
    return {"at": at}


def main() -> None:
    p = argparse.ArgumentParser()
    p.add_argument("role", choices=("serve", "drive", "watch"))
    p.add_argument("host")
    p.add_argument("port", type=int)
    p.add_argument("--size-mb", type=int, default=16)
    p.add_argument("--pings", type=int, default=50)
    p.add_argument("--seconds", type=float, default=20)
    a = p.parse_args()
    if a.role == "serve":
        serve(a.host, a.port)
    elif a.role == "watch":
        print(json.dumps(watch(a.host, a.port, a.seconds)))
    else:
        print(json.dumps(drive(a.host, a.port, a.size_mb << 20, a.pings)))


if __name__ == "__main__":
    main()
