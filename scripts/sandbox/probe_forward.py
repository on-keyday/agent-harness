#!/usr/bin/env python3
"""Measures, on THIS host against real sandbox containers, where a forward's
runner end is (docs/superpowers/specs/2026-12-23-forward-place-design.md, §10).

    scripts/sandbox/probe_forward.sh [firewall] [no-firewall] [gvisor]

No name runs all three: podman's default runtime with the proxy firewall, the
same with --no-firewall, and --runtime=gvisor. It stands up one dummy harness
from this checkout (scripts/dummy-harness.py, which builds bin/), starts one
sandboxed bash task per configuration, and drives `harness-cli forward` as an
operator would. Everything it asks is answered by a service that says WHERE it
is: the same port is served on the host and in the container with different
answers. Prints one PASS / FAIL line per claim and the throughput; exit 1 on
any FAIL.

The image is HARNESS_SANDBOX_IMAGE (default: the wrapper's own) and has to be
built from this checkout's scripts/sandbox/build.sh: an older one has no
helper. The harness, its tasks and their containers are gone on the way out.
"""
import concurrent.futures
import json
import os
import re
import shlex
import socket
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
CONFIGS = {"firewall": [], "no-firewall": ["--no-firewall"], "gvisor": ["--runtime=gvisor"]}
BULK = 64 << 20

# One tcp and one udp service per port on 127.0.0.1, answering with its tag.
# It runs on the host and, given to `python3 -c`, in the container.
SERVICE = r"""
import socket, sys, threading
tag = sys.argv[1].encode()
def tcp(c):
    f = c.makefile("rb")
    try:
        for line in f:
            op, _, n = line.strip().partition(b" ")
            if op == b"who": c.sendall(tag + b"\n")
            elif op == b"send":
                left, block = int(n), bytes(65536)
                while left > 0:
                    c.sendall(block[:left]); left -= min(left, len(block))
            elif op == b"take":
                left = int(n)
                while left > 0:
                    b = f.read1(min(left, 65536))
                    if not b: return
                    left -= len(b)
                c.sendall(b"taken\n")
    except OSError: pass
    finally: c.close()
def udp(u):
    while True:
        d, a = u.recvfrom(65536)
        u.sendto(tag + b" " + d, a)
for port in map(int, sys.argv[2:]):
    l = socket.socket(); l.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    l.bind(("127.0.0.1", port)); l.listen(64)
    u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); u.bind(("127.0.0.1", port))
    def accept(l=l):
        while True: threading.Thread(target=tcp, args=(l.accept()[0],), daemon=True).start()
    threading.Thread(target=accept, daemon=True).start()
    threading.Thread(target=udp, args=(u,), daemon=True).start()
print("serving", flush=True)
threading.Event().wait()
"""

# Asks the service at a port who it is: `ask tcp|udp PORT`, printing the answer
# or why there was none.
ASK = r"""
import socket, sys
kind, port = sys.argv[1], int(sys.argv[2])
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM if kind == "tcp" else socket.SOCK_DGRAM)
s.settimeout(4)
try:
    s.connect(("127.0.0.1", port))
    if kind == "tcp":
        s.sendall(b"who\n"); got = s.makefile("rb").readline().strip()
    else:
        s.send(b"q"); got = s.recv(100).removesuffix(b" q")
    print(got.decode() or "closed")
except OSError as e: print("none:", type(e).__name__)
"""

UID_OF_HELPER = r"""
import os
for p in os.listdir("/proc"):
    try:
        if not p.isdigit(): continue
        argv = open(f"/proc/{p}/cmdline", "rb").read().split(b"\0")
        if argv[0].endswith(b"/sandbox-connect-proxy") and b"forward-stdio" in argv: print(p, os.stat(f"/proc/{p}").st_uid)
    except OSError: pass
"""


def free_ports(n):
    socks = []
    for _ in range(n):
        s = socket.socket()
        s.bind(("127.0.0.1", 0))
        socks.append(s)
    ports = [s.getsockname()[1] for s in socks]
    for s in socks:
        s.close()
    return ports


def ask_here(kind, port):
    return subprocess.run([sys.executable, "-c", ASK, kind, str(port)], capture_output=True, text=True, timeout=30).stdout.strip()


class Proc:
    """A child whose output is collected and can be waited on."""

    def __init__(self, argv, env):
        self.p = subprocess.Popen([str(a) for a in argv], env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                  stderr=subprocess.STDOUT, text=True)
        self.out = ""
        self.thread = threading.Thread(target=self._read, daemon=True)
        self.thread.start()

    def _read(self):
        for line in self.p.stdout:
            self.out += line

    def wait_for(self, pattern, n=1, timeout=30):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            if len(re.findall(pattern, self.out)) >= n:
                return
            if self.p.poll() is not None:
                self.thread.join(2)
                break
            time.sleep(0.05)
        if len(re.findall(pattern, self.out)) < n:
            raise RuntimeError(f"no {pattern!r} x{n} in: {self.out!r}")

    def stop(self):
        if self.p.poll() is None:
            self.p.terminate()
            try:
                self.p.wait(5)
            except subprocess.TimeoutExpired:
                self.p.kill()
                self.p.wait()


class Probe:
    def __init__(self, name, cfg, env):
        self.name, self.cfg, self.env = name, cfg, env
        self.fails, self.lines, self.procs = 0, [], []
        self.task = ""

    def cli(self, *argv, check=True, timeout=60):
        r = subprocess.run([self.cfg["BIN"] + "/harness-cli", "--server-cid", self.cfg["CID"], *map(str, argv)],
                           env=self.env, capture_output=True, text=True, timeout=timeout, stdin=subprocess.DEVNULL)
        if check and r.returncode:
            raise RuntimeError(f"harness-cli {argv[0]}: exit {r.returncode}: {r.stdout}{r.stderr}")
        return r.stdout

    def spawn(self, *argv):
        p = Proc([self.cfg["BIN"] + "/harness-cli", "--server-cid", self.cfg["CID"], *argv], self.env)
        self.procs.append(p)
        return p

    def ask_box(self, kind, port):
        return self.cli("exec", self.task, "--", "python3", "-c", ASK, kind, port).strip()

    def say(self, ok, claim, detail):
        self.fails += not ok
        self.lines.append(f"{'PASS' if ok else 'FAIL'} {self.name}/{claim}: {detail}")

    def expect(self, claim, got, want):
        self.say(got == want, claim, f"answered {got!r}" + ("" if got == want else f", want {want!r}"))

    def rows(self):
        rows = [json.loads(line) for line in self.cli("forward", "ls", "--json").splitlines()]
        return [r for r in rows if self.task in json.dumps(r)]

    def helpers(self):
        return [tuple(line.split()) for line in self.cli("exec", self.task, "--", "python3", "-c", UID_OF_HELPER).splitlines()]

    def start(self):
        self.task = self.cli("session", "new", "-d", "--repo", self.cfg["REPO"], "--agent", "probe-" + self.name).strip()
        end = time.monotonic() + 60
        while True:
            r = subprocess.run(["podman", "ps", "-q", "--filter", "label=harness.task=" + self.task],
                               capture_output=True, text=True)
            # Entered as the agent: true only once the entrypoint is done.
            if r.stdout.strip() and self.cli("exec", self.task, "--", "echo", "in", check=False).strip() == "in":
                break
            if time.monotonic() > end:
                raise RuntimeError("no container came up: " + self.cli("session", "snapshot", self.task, check=False))
            time.sleep(0.5)

    def places(self):
        """Every direction, protocol and place, by who answers."""
        both, r_task, r_host, host_only, client = free_ports(5)
        lt, lh, no_t, no_h, away = free_ports(5)
        self.lt, self.lh = lt, lh
        py = [sys.executable, "-c", SERVICE]
        for argv in (py + ["host", both, r_task, host_only], py + ["client", client]):
            self.procs.append(Proc(argv, self.env))
        self.spawn("exec", self.task, "--", "python3", "-c", SERVICE, "box", str(both), str(r_host))
        for p in self.procs:
            p.wait_for("serving")

        def specs(local, only, remote):
            out = []
            for proto in ("tcp", "udp"):
                out += ["-L", f"{local}:127.0.0.1:{both}/{proto}", "-L", f"{only}:127.0.0.1:{host_only}/{proto}",
                        "-R", f"{remote}:127.0.0.1:{client}/{proto}"]
            return out

        in_task = self.spawn("forward", self.task, *specs(lt, no_t, r_task), "-L", f"{away}:192.0.2.1:443")
        on_host = self.spawn("forward", "--host", self.task, *specs(lh, no_h, r_host))
        in_task.wait_for(r", fwd ", 7)
        on_host.wait_for(r", fwd ", 6)
        for kind in ("tcp", "udp"):
            self.expect(f"{kind}-L", ask_here(kind, lt), "box")
            self.expect(f"{kind}-L--host", ask_here(kind, lh), "host")
            got = ask_here(kind, no_t)
            self.say(got == "closed" or got.startswith("none:"), f"{kind}-L-host-only-port", f"not reached: {got!r}")
            self.expect(f"{kind}-L--host-host-only-port", ask_here(kind, no_h), "host")
            # The host has its own service on the port the task's -R listens
            # on in the container, and the other way round.
            self.expect(f"{kind}-R/from-the-container", self.ask_box(kind, r_task), "client")
            self.expect(f"{kind}-R/from-the-host", ask_here(kind, r_task), "host")
            self.expect(f"{kind}-R--host/from-the-host", ask_here(kind, r_host), "client")
            self.expect(f"{kind}-R--host/from-the-container", self.ask_box(kind, r_host), "box")
        if self.name != "no-firewall":
            # A documentation address: nothing is there, and the container's
            # firewall refuses it at once instead of letting the dial time out.
            # A reset is the same end: the client closed with the question unread.
            t = time.monotonic()
            got = ask_here("tcp", away)
            self.say(got in ("closed", "none: ConnectionResetError") and time.monotonic() - t < 5, "outside-the-firewall",
                     f"{got!r} after {time.monotonic() - t:.1f} s")
        places = sorted((r["dir"], r["place"]) for r in self.rows())
        want = sorted([("-L", "task")] * 5 + [("-R", "task")] * 2 + [("-L", "host")] * 4 + [("-R", "host")] * 2)
        self.say(places == want, "forward-ls", f"{places.count(('-L', 'task'))}+{places.count(('-R', 'task'))} rows "
                 f"place=task, {places.count(('-L', 'host'))}+{places.count(('-R', 'host'))} place=host")

        hs = self.helpers()
        self.say(len(hs) == 1 and hs[0][1] == str(os.getuid()), "helper",
                 f"one process for {len(want) - 6} forwards, uid {[h[1] for h in hs]}")
        return hs

    def throughput(self):
        for place, port in (("task", self.lt), ("host", self.lh)):
            for way in ("send", "take"):
                with socket.create_connection(("127.0.0.1", port), timeout=60) as s:
                    f = s.makefile("rb")
                    t = time.monotonic()
                    s.sendall(b"%s %d\n" % (way.encode(), BULK))
                    if way == "send":
                        left = BULK
                        while left:
                            left -= len(f.read1(min(left, 1 << 20))) or sys.exit("short read")
                    else:
                        block = bytes(1 << 20)
                        for _ in range(BULK >> 20):
                            s.sendall(block)
                        assert f.readline() == b"taken\n"
                    dt = time.monotonic() - t
                self.lines.append(f"     {self.name}/throughput -L place={place} "
                                  f"{'to' if way == 'send' else 'from'} the client: {BULK / dt / 1e6:.0f} MB/s")

    def killed(self, hs):
        """The agent can kill the helper: its -R ends, its -L starts another."""
        self.cli("exec", self.task, "--", "bash", "-c", "kill -KILL " + hs[0][0])
        end = time.monotonic() + 10
        while (left := sum(r["dir"] == "-R" and r["place"] == "task" for r in self.rows())) and time.monotonic() < end:
            time.sleep(0.2)
        self.say(left == 0, "helper-killed/-R", f"{left} of 2 still listed")
        self.expect("helper-killed/-L", ask_here("tcp", self.lt), "box")
        now = self.helpers()
        self.say(len(now) == 1 and now[0][0] != hs[0][0], "helper-killed/another", f"pid {hs[0][0]} -> {[h[0] for h in now]}")

    def end(self):
        for p in reversed(self.procs):
            p.stop()
        if self.task:
            self.cli("cancel", self.task, check=False)
            for _ in range(60):
                left = subprocess.run(["podman", "ps", "-aq", "--filter", "label=harness.task=" + self.task],
                                      capture_output=True, text=True).stdout.strip()
                if not left:
                    return
                time.sleep(0.5)
            self.say(False, "cleanup", f"container {left} is still there")


def main():
    names = sys.argv[1:] or list(CONFIGS)
    if bad := [n for n in names if n not in CONFIGS]:
        sys.exit(f"unknown configuration {bad}: want {' '.join(CONFIGS)}")
    image = os.environ.get("HARNESS_SANDBOX_IMAGE", "")
    env = {k: v for k, v in os.environ.items() if not k.startswith("HARNESS_")}
    sys.path.insert(0, str(ROOT / "scripts"))
    from agent_presets import KNOWN_AGENT_PRESETS, agent_profiles_json
    work = Path(tempfile.mkdtemp(prefix="probe-forward-"))
    profiles = []
    for n in names:
        # The sandbox-bash preset itself; only its bin is a script that adds
        # the configuration's flags, and the image, since the dummy harness
        # drops every HARNESS_ variable.
        wrapper = work / (n + ".sh")
        wrapper.write_text("#!/bin/sh\n" + (f"export HARNESS_SANDBOX_IMAGE={shlex.quote(image)}\n" if image else "") +
                           shlex.join(["exec", KNOWN_AGENT_PRESETS["sandbox-bash"]["bin"], *CONFIGS[n]]) + ' "$@"\n')
        wrapper.chmod(0o755)
        p = json.loads(agent_profiles_json(["sandbox-bash"]))[0]
        profiles.append(p | {"name": "probe-" + n, "bin": str(wrapper)})

    dummy = [sys.executable, ROOT / "scripts/dummy-harness.py"]
    instance = "probe-forward-" + work.name[-6:]

    def run_dummy(*argv):
        r = subprocess.run([str(a) for a in dummy + list(argv)], env=env, text=True, capture_output=True)
        if r.returncode:
            sys.exit(f"dummy-harness {argv[0]}: {r.stdout[-1000:]}{r.stderr[-2000:]}")
        return r.stdout

    probes = []
    try:
        run_dummy("up", "--detach", "--name", instance, "--agent", "fake", "--worktree", "--",
                  "--agent-profiles", json.dumps(profiles))
        cfg = {}
        for line in run_dummy("env", "--name", instance).splitlines():
            if line.startswith("export "):
                k, v = shlex.split(line)[1].split("=", 1)
                cfg[k] = v
        env["HARNESS_OPERATOR_PSK"] = cfg["HARNESS_OPERATOR_PSK"]
        probes = [Probe(n, cfg, env) for n in names]

        def each(step):
            def one(p):
                if p.fails and p.lines and p.lines[-1].startswith("FAIL " + p.name + "/ran"):
                    return None
                try:
                    return step(p)
                except Exception as e:  # noqa: BLE001 — one configuration's failure must not hide the others'
                    p.say(False, "ran", f"{type(e).__name__}: {e}")
                    return None
            with concurrent.futures.ThreadPoolExecutor() as pool:
                return list(pool.map(one, probes))

        each(Probe.start)
        helpers = dict(zip(names, each(Probe.places)))
        for p in probes:  # one at a time: they share this machine
            if not p.fails:
                p.throughput()
        each(lambda p: helpers[p.name] and p.killed(helpers[p.name]))
    finally:
        with concurrent.futures.ThreadPoolExecutor() as pool:
            list(pool.map(Probe.end, probes))
        subprocess.run([str(a) for a in dummy + ["down", "--name", instance]], env=env, capture_output=True)
        for f in work.iterdir():
            f.unlink()
        work.rmdir()
        for p in probes:
            print("\n".join(p.lines))
    return 1 if not probes or any(p.fails for p in probes) else 0


if __name__ == "__main__":
    sys.exit(main())
