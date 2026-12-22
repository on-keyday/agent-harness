"""Offline regressions for --allow-net / SANDBOX_PROXY_ALLOW_NET.

The wrapper runs against a stub podman that records its argv, and
init-firewall.sh against stub iptables / ipset / dig, both with the REAL
sandbox-connect-proxy (built once), whose allow-net-spec and filter-ips do the
work. The address check itself is tested in cmd/sandbox-connect-proxy.
"""

import json
import shutil
import socket
import subprocess
import tempfile
import time
import unittest
from pathlib import Path

from test_runtime import STUB, WRAPPER

REPO = WRAPPER.parent.parent.parent
FIREWALL = WRAPPER.parent / "init-firewall.sh"


@unittest.skipUnless(shutil.which("go"), "needs go to build sandbox-connect-proxy")
class AllowNetTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls._bin = tempfile.TemporaryDirectory()
        cls.proxy = Path(cls._bin.name) / "sandbox-connect-proxy"
        subprocess.run(["go", "build", "-o", str(cls.proxy), "./cmd/sandbox-connect-proxy"],
                       cwd=REPO, check=True, capture_output=True)

    @classmethod
    def tearDownClass(cls):
        cls._bin.cleanup()

    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.tmp = Path(self._tmp.name)
        self.stubs = self.tmp / "stubs"
        self.stubs.mkdir()
        for name in ("podman", "systemd-run"):
            self.stub(name, STUB)
        self.wt = self.tmp / "wt"
        self.wt.mkdir()
        self.entry = self.tmp / "bash-in-podman.sh"
        self.entry.symlink_to(WRAPPER)
        self.log = self.tmp / "calls.log"

    def tearDown(self):
        self._tmp.cleanup()

    def stub(self, name, body):
        p = self.stubs / name
        p.write_text(body)
        p.chmod(0o755)

    def run_wrapper(self, *args, env_extra=None, conf=None):
        if conf is not None:
            f = self.tmp / ".config/harness/sandbox.conf"
            f.parent.mkdir(parents=True, exist_ok=True)
            f.write_text(conf)
        env = {"PATH": f"{self.stubs}:/usr/bin:/bin", "TMPDIR": str(self.tmp), "HOME": str(self.tmp),
               "STUB_LOG": str(self.log), "HARNESS_SANDBOX_MEMORY": "none",
               "HARNESS_SANDBOX_RELAY_BIN": str(self.proxy)}
        env.update(env_extra or {})
        self.log.unlink(missing_ok=True)
        r = subprocess.run([str(self.entry), "--allow-userns", "--omit-harness-cli", *args], cwd=self.wt, env=env,
                           stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=60)
        calls = [json.loads(l) for l in self.log.read_text().splitlines()] if self.log.exists() else []
        return r, next((c[1:] for c in calls if c[0] == "podman" and "run" in c), None)

    def nets(self, *args, **kw):
        r, argv = self.run_wrapper(*args, **kw)
        self.assertEqual(r.returncode, 0, r.stderr)
        got = [a.split("=", 1)[1] for a in argv if a.startswith("SANDBOX_PROXY_ALLOW_NET=")]
        self.assertLessEqual(len(got), 1, argv)
        summary = next(l for l in r.stderr.splitlines() if l.startswith("[agent-in-podman] agent="))
        self.assertEqual(f" allow-net={got[0]}" in summary if got else " allow-net=" not in summary, True, summary)
        return got[0] if got else None

    def test_off_by_default(self):
        self.assertIsNone(self.nets())

    def test_flag_env_and_file(self):
        self.assertEqual(self.nets("--allow-net=10.0.0.0/8,198.51.100.0/24", "--allow-net=203.0.113.0/24"),
                         "10.0.0.0/8,198.51.100.0/24,203.0.113.0/24")
        self.assertEqual(self.nets("--allow-net=10.0.0.0/8", env_extra={"SANDBOX_PROXY_ALLOW_NET": "198.51.100.0/24"}),
                         "10.0.0.0/8,198.51.100.0/24")
        self.assertEqual(self.nets(conf="SANDBOX_PROXY_ALLOW_NET=100.64.0.0/10\n"), "100.64.0.0/10")

    def test_applies_under_firewall(self):
        self.assertEqual(self.nets("--firewall", "--allow-net=10.0.0.0/8"), "10.0.0.0/8")

    def test_ignored_without_a_firewall(self):
        r, argv = self.run_wrapper("--no-firewall", "--allow-net=10.0.0.0/8",
                                   env_extra={"SANDBOX_PROXY_ALLOW_NET": "198.51.100.0/24"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("--allow-net ignored", r.stderr)
        self.assertFalse([a for a in argv if a.startswith("SANDBOX_PROXY_ALLOW_NET")])

    def test_bad_values_exit_2(self):
        for bad in ("10.0.0.5", "10.0.0.5/8", "lan", "fd00::/8", "10.0.0.0/8,,", "127.0.0.0/8", "169.254.169.254/32"):
            for args, env, what in (([f"--allow-net={bad}"], {}, "--allow-net"),
                                    ([], {"SANDBOX_PROXY_ALLOW_NET": bad}, "SANDBOX_PROXY_ALLOW_NET")):
                with self.subTest(bad=bad, what=what):
                    r, argv = self.run_wrapper(*args, env_extra=env)
                    self.assertEqual(r.returncode, 2, r.stderr)
                    self.assertIn(f"[agent-in-podman] {what}: \"", r.stderr)
                    self.assertIsNone(argv)
        for args in (["--allow-net"], ["--allow-net="], ["--allow-net= "]):
            r, argv = self.run_wrapper(*args)
            self.assertEqual((r.returncode, argv), (2, None), r.stderr)

    def test_a_binary_from_before_it_is_refused(self):
        self.stub("old", "#!/bin/sh\nexit 1\n")
        r, argv = self.run_wrapper("--allow-net=10.0.0.0/8", env_extra={"HARNESS_SANDBOX_RELAY_BIN": str(self.stubs / "old")})
        self.assertEqual((r.returncode, argv), (2, None), r.stderr)
        self.assertIn("make helpers", r.stderr)

    def test_the_proxy_reads_its_guard_from_the_env(self):
        # The proxy as started, not its parts: the entry is a literal, so only
        # SANDBOX_PROXY_HOST_LOOPBACK can refuse it.
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        log = self.tmp / "proxy.log"
        with log.open("w") as f:
            p = subprocess.Popen([str(self.proxy)], stderr=f, env={
                "SANDBOX_PROXY_PORT": str(port), "SANDBOX_NO_DEFAULT_DOMAINS": "1", "SANDBOX_PROXY_ALLOW": "10.9.9.9",
                "SANDBOX_PROXY_ALLOW_NET": "10.0.0.0/8", "SANDBOX_PROXY_HOST_LOOPBACK": "10.9.9.9"})
        try:
            for _ in range(100):
                if "listening on" in log.read_text():
                    break
                time.sleep(0.05)
            with socket.create_connection(("127.0.0.1", port), timeout=5) as c:
                c.sendall(b"CONNECT 10.9.9.9:443 HTTP/1.1\r\n\r\n")
                self.assertIn(b" 403 ", c.recv(200))
        finally:
            p.kill()
            p.wait()
        self.assertIn("allow-net=10.0.0.0/8", log.read_text())
        self.assertIn("DENY  10.9.9.9:443 -> 10.9.9.9: the host's loopback", log.read_text())

    # --firewall resolves the allowed names itself, into a set of addresses that
    # is open on every port.
    def allowlisted(self, *, with_filter=True, **env):
        for name in ("iptables", "ip6tables", "ip", "curl"):
            self.stub(name, "#!/bin/sh\nexit 0\n")
        self.stub("ipset", '#!/bin/sh\n[ "$1" = add ] && echo "$3" >>"$STUB_LOG"\nexit 0\n')
        self.stub("dig", '#!/bin/sh\nfor d; do :; done\ncase "$d" in\n'
                         'public.example) set -- 140.82.112.3 ;;\nmixed.example) set -- 10.0.0.5 140.82.112.4 ;;\n'
                         'lan.example) set -- 10.0.0.6 ;;\nmeta.example) set -- 169.254.169.254 127.0.0.1 ;;\n*) exit 0 ;;\nesac\n'
                         'for a; do echo "$d. 60 IN A $a"; done\n')
        (self.stubs / "sandbox-connect-proxy").unlink(missing_ok=True)
        if with_filter:
            (self.stubs / "sandbox-connect-proxy").symlink_to(self.proxy)
        self.log.unlink(missing_ok=True)
        r = subprocess.run(["bash", str(FIREWALL)], capture_output=True, text=True, timeout=60, env={
            "PATH": f"{self.stubs}:/usr/bin:/bin", "STUB_LOG": str(self.log), "SANDBOX_NO_DEFAULT_DOMAINS": "1",
            "SANDBOX_AGENT_DOMAINS": "public.example,mixed.example,lan.example,meta.example", **env})
        self.assertEqual(r.returncode, 0, r.stderr)
        return r, self.log.read_text().split() if self.log.exists() else []

    def test_firewall_allowlists_public_addresses_only(self):
        r, ips = self.allowlisted()
        self.assertEqual(ips, ["140.82.112.3", "140.82.112.4"])
        self.assertIn("DENY  lan.example -> 10.0.0.6: not a public address; --allow-net=10.0.0.6/32", r.stderr)

    def test_firewall_honours_allow_net(self):
        _, ips = self.allowlisted(SANDBOX_PROXY_ALLOW_NET="10.0.0.0/8")
        self.assertEqual(ips, ["140.82.112.3", "10.0.0.5", "140.82.112.4", "10.0.0.6"])

    def test_firewall_without_the_filter_allowlists_nothing(self):
        _, ips = self.allowlisted(with_filter=False)
        self.assertEqual(ips, [])


if __name__ == "__main__":
    unittest.main()
