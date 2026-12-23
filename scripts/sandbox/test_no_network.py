"""Offline regressions for --no-network, --harness-only and the harness-agent entry.

The wrapper runs against a stub podman that records its argv, so each case
reads the argv the container would have been started with.
"""

import os
import subprocess
import tempfile
import time
import unittest
from pathlib import Path

from test_runtime import STUB, WRAPPER, read_calls


class NoNetworkTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.tmp = Path(self._tmp.name)
        self.stubs = self.tmp / "stubs"
        self.stubs.mkdir()
        for name in ("podman", "systemd-run"):
            self.exe(self.stubs / name, STUB)
        self.exe(self.stubs / "harness-cli", "#!/bin/sh\nexit 0\n")
        local = self.tmp / ".local" / "bin"
        local.mkdir(parents=True)
        self.exe(local / "claude", "#!/bin/sh\nexit 0\n")
        self.wt = self.tmp / "wt"
        self.wt.mkdir()
        self.log = self.tmp / "calls.log"

    def tearDown(self):
        self._tmp.cleanup()

    @staticmethod
    def exe(path, text):
        path.write_text(text)
        path.chmod(0o755)

    def run_agent(self, agent, *args, env=None):
        if self.log.exists():
            self.log.unlink()
        r = subprocess.run(
            [str(WRAPPER.parent / f"{agent}-in-podman.sh"), "--allow-userns", *args],
            cwd=self.wt, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=60,
            env={"PATH": f"{self.stubs}:/usr/bin:/bin", "TMPDIR": str(self.tmp), "HOME": str(self.tmp),
                 "STUB_LOG": str(self.log), "HARNESS_SANDBOX_MEMORY": "none",
                 "HARNESS_SERVER_CID": "ws:192.0.2.7:8539-1", **(env or {})})
        argv = next((c[1:] for c in read_calls(self.log) if c[0] == "podman" and "run" in c), None)
        return r, argv

    def ok(self, agent, *args, env=None):
        r, argv = self.run_agent(agent, *args, env=env)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIsNotNone(argv, r.stderr)
        return r, argv

    def mode(self, r):
        line = next(l for l in r.stderr.splitlines() if l.startswith("[agent-in-podman] agent="))
        return next(w for w in line.split() if w.startswith("firewall=")).removeprefix("firewall=")

    def assert_no_network(self, r, argv):
        self.assertEqual(self.mode(r), "no-network")
        self.assertIn("--network=none", argv)
        self.assertIn("SANDBOX_NO_NETWORK=1", argv)
        self.assertNotIn("--entrypoint", argv)
        for a in argv:
            for bad in ("SANDBOX_FIREWALL", "SANDBOX_PROXY", "SANDBOX_SERVER", "SANDBOX_HOST_HTTP", "--cap-add", "pasta"):
                self.assertFalse(a.startswith(bad), a)

    def test_no_network(self):
        r, argv = self.ok("bash", "--no-network")
        self.assert_no_network(r, argv)
        # harness-cli is another question: it stays unless it is left out.
        self.assertTrue(any(a.endswith("/harness-cli:ro") for a in argv), argv)
        r, argv = self.ok("bash", "--no-network", "--omit-harness-cli")
        self.assert_no_network(r, argv)
        self.assertFalse([a for a in argv if "harness-cli" in a], argv)
        # Control: the default mode has all of what is asserted absent.
        r, argv = self.ok("bash")
        self.assertEqual(self.mode(r), "proxy")
        self.assertIn("--entrypoint", argv)
        self.assertIn("SANDBOX_SERVER_IP=192.0.2.7", argv)
        self.assertNotIn("--network=none", argv)

    def test_loopback_server_is_not_forwarded(self):
        env = {"HARNESS_SERVER_CID": "ws:127.0.0.1:8539-1"}
        r, argv = self.ok("bash", "--no-network", env=env)
        self.assert_no_network(r, argv)
        self.assertNotIn("server-forward", r.stderr)
        _, argv = self.ok("bash", env=env)  # control
        self.assertIn("pasta:-T,8539", argv)

    def test_host_settings_that_open_something_have_no_effect(self):
        # A host-http value the proxy mode refuses for want of a binary, and a
        # LAN range: neither is even read here.
        env = {"SANDBOX_PROXY_ALLOW": "open.example", "SANDBOX_PROXY_ALLOW_NET": "10.0.0.0/8",
               "HARNESS_SANDBOX_HOST_HTTP": "9000", "HARNESS_SANDBOX_AGENT_DOMAINS_BASH": "a.example",
               "HARNESS_SANDBOX_RELAY_BIN": "/nonexistent"}
        r, argv = self.ok("bash", "--no-network", env=env)
        self.assert_no_network(r, argv)
        self.assertFalse([a for a in argv if "example" in a or "10.0.0.0" in a], argv)
        # Controls: in the default mode each of them is read.
        relay = {"HARNESS_SANDBOX_RELAY_BIN": "/nonexistent"}
        for k in ("SANDBOX_PROXY_ALLOW_NET", "HARNESS_SANDBOX_HOST_HTTP"):
            r, _ = self.run_agent("bash", env={k: env[k], **relay})
            self.assertEqual(r.returncode, 2)
            self.assertIn(k, r.stderr)
        for k in ("SANDBOX_PROXY_ALLOW", "HARNESS_SANDBOX_AGENT_DOMAINS_BASH"):
            _, argv = self.ok("bash", env={k: env[k]})
            self.assertTrue([a for a in argv if env[k] in a], (k, argv))

    def test_contradictions_are_refused(self):
        for flag in ("--firewall", "--firewall-proxy", "--no-firewall", "--allow-domain=a.example",
                     "--allow-net=10.0.0.0/8", "--default-domains"):
            for args in ((flag, "--no-network"), ("--no-network", flag), ("--no-network=default", "--no-network", flag)):
                with self.subTest(args=args):
                    r, argv = self.run_agent("bash", *args)
                    self.assertEqual(r.returncode, 2, r.stderr)
                    self.assertIn("contradict", r.stderr)
                    self.assertIn(flag.split("=")[0], r.stderr)
                    self.assertIsNone(argv)
        r, argv = self.run_agent("bash", "--no-network=off")
        self.assertEqual((r.returncode, argv), (2, None))
        r, argv = self.run_agent("bash", "--no-network", "--runtime=firecracker")
        self.assertEqual((r.returncode, argv), (2, None))
        self.assertIn("--no-network is not supported yet", r.stderr)  # a host may lack a kernel, too

    def test_a_named_mode_replaces_the_default(self):
        self.assert_no_network(*self.ok("bash", "--no-network=default"))
        self.assert_no_network(*self.ok("bash", "--no-network=default", "--no-network"))
        for flag, mode in (("--firewall", "ip"), ("--firewall-proxy", "proxy"), ("--no-firewall", "none"),
                           ("--allow-domain=a.example", "proxy"), ("--default-domains", "proxy")):
            with self.subTest(flag=flag):
                r, argv = self.ok("bash", "--no-network=default", flag)
                self.assertEqual(self.mode(r), mode)
                self.assertNotIn("--network=none", argv)
                self.assertFalse([a for a in argv if a.startswith("SANDBOX_NO_NETWORK")])

    LABELLED = {"STUB_IMAGE_INSPECT": "1"}  # an image that has the mode's label

    def assert_harness_only(self, r, argv, ip="192.0.2.7"):
        self.assertEqual(self.mode(r), "harness-only")
        for want in ("SANDBOX_HARNESS_ONLY=1", f"SANDBOX_SERVER_IP={ip}", "SANDBOX_SERVER_PORT=8539",
                     "SANDBOX_SERVER_PROTO=tcp", "/usr/local/bin/sandbox-entrypoint.sh"):
            self.assertIn(want, argv)
        self.assertTrue(any(a.endswith("/harness-cli:ro") for a in argv), argv)
        for a in argv:
            for bad in ("SANDBOX_FIREWALL", "SANDBOX_PROXY", "SANDBOX_AGENT_DOMAINS", "SANDBOX_HOST_HTTP",
                        "SANDBOX_NO_NETWORK", "--network=none"):
                self.assertFalse(a.startswith(bad), a)

    def test_harness_only(self):
        # What the runner's env opens in the proxy mode is not read here either.
        opens = {"SANDBOX_PROXY_ALLOW": "open.example", "SANDBOX_PROXY_ALLOW_NET": "10.0.0.0/8",
                 "HARNESS_SANDBOX_HOST_HTTP": "9000", "HARNESS_SANDBOX_AGENT_DOMAINS_BASH": "a.example",
                 "HARNESS_SANDBOX_RELAY_BIN": "/nonexistent"}
        for args in (("--harness-only",), ("--no-network=default", "--harness-only")):
            r, argv = self.ok("bash", *args, env={**self.LABELLED, **opens})
            self.assert_harness_only(r, argv)
            self.assertFalse([a for a in argv if "example" in a or "10.0.0.0" in a], argv)
        # A listening runner's port on the host's loopback is what is opened.
        r, argv = self.ok("bash", "--harness-only",
                          env={**self.LABELLED, "HARNESS_PROXY_VIA_RUNNER": "ws:127.0.0.1:8539-1"})
        self.assert_harness_only(r, argv, ip="127.0.0.1")
        self.assertIn("pasta:-T,8539", argv)

    def test_harness_only_refusals(self):
        for flag in ("--no-network", "--firewall", "--firewall-proxy", "--no-firewall", "--allow-domain=a.example",
                     "--allow-net=10.0.0.0/8", "--default-domains", "--omit-harness-cli"):
            for args in ((flag, "--harness-only"), ("--harness-only", flag)):
                with self.subTest(args=args):
                    r, argv = self.run_agent("bash", *args, env=self.LABELLED)
                    self.assertEqual((r.returncode, argv), (2, None), r.stderr)
                    self.assertIn("contradict", r.stderr)
                    self.assertIn(flag.split("=")[0], r.stderr)
        # An older image would start with an open network: refused by its missing label.
        r, argv = self.run_agent("bash", "--harness-only")
        self.assertEqual((r.returncode, argv), (2, None))
        self.assertIn("build.sh", r.stderr)
        for cid in ("", "ws:192.0.2.7"):
            r, argv = self.run_agent("bash", "--harness-only", env={**self.LABELLED, "HARNESS_SERVER_CID": cid})
            self.assertEqual((r.returncode, argv), (2, None))
            self.assertIn("no harness server", r.stderr)
        r, argv = self.run_agent("bash", "--harness-only", "--runtime=firecracker", env=self.LABELLED)
        self.assertEqual((r.returncode, argv), (2, None))
        self.assertIn("--harness-only is not supported yet", r.stderr)

    def test_entrypoint_refuses_a_mode_it_does_not_know(self):
        r = subprocess.run(["bash", str(WRAPPER.parent / "entrypoint.sh"), "true"], capture_output=True, text=True,
                           env={"PATH": "/usr/bin:/bin", "HOME": "/", "SANDBOX_SOME_LATER_MODE": "1"})
        self.assertEqual(r.returncode, 1)
        self.assertIn("refusing to run unconfined", r.stderr)

    def test_injection_has_no_proxy_to_go_through(self):
        r, argv = self.run_agent("claude", "--no-network")
        self.assertEqual((r.returncode, argv), (2, None))
        self.assertIn("--mount-auth", r.stderr)
        r, argv = self.ok("claude", "--no-network", "--mount-auth")
        self.assert_no_network(r, argv)

    def test_toolchain_cache_is_the_runs_own(self):
        conf = self.tmp / "tc.json"
        conf.write_text('{"x": {"mounts": [{"path": "{CACHE}/b", "mode": "rw", "create": true}],'
                        ' "env": {"C": "{CACHE}/b"}, "allow_domains": ["tc.example"]}}')
        env = {"HARNESS_SANDBOX_TOOLCHAINS": str(conf)}
        shared = str(self.tmp / ".cache/harness/sandbox/b")

        def cache(argv):
            return next(a for a in argv if a.startswith("C=")).removeprefix("C=")

        seen = set()
        for _ in range(2):
            r, argv = self.ok("bash", "--no-network", "--toolchain=x", env=env)
            self.assert_no_network(r, argv)
            self.assertFalse([a for a in argv if "tc.example" in a], argv)
            c = cache(argv)
            self.assertIn("/.cache/harness/sandbox/no-network/run.", c)
            self.assertFalse([a for a in argv if shared in a], argv)
            seen.add(c)
            # Removed once the container is gone (the reaper).
            for _ in range(100):
                if not os.path.exists(os.path.dirname(c)):
                    break
                time.sleep(0.1)
            self.assertFalse(os.path.exists(os.path.dirname(c)))
        self.assertEqual(len(seen), 2)
        r, argv = self.ok("bash", "--harness-only", "--toolchain=x", env={**env, **self.LABELLED})
        self.assert_harness_only(r, argv)
        self.assertFalse([a for a in argv if "tc.example" in a or shared in a], argv)
        _, argv = self.ok("bash", "--toolchain=x", env=env)  # control
        self.assertEqual(cache(argv), shared)
        self.assertTrue([a for a in argv if "tc.example" in a], argv)

    def test_harness_agent_entry(self):
        host_bin = WRAPPER.parent.parent.parent / "bin" / "harness-agent"
        if not host_bin.exists():
            r, argv = self.run_agent("harness-agent", "--no-network", "tool-server")
            self.assertEqual((r.returncode, argv), (2, None))
            self.assertIn("no host binary", r.stderr)
            self.skipTest("bin/harness-agent is not built")
        r, argv = self.ok("harness-agent", "--no-network=default", "tool-server")
        self.assert_no_network(r, argv)
        self.assertIn(f"{host_bin.resolve()}:/usr/local/bin/harness-agent:ro", argv)
        self.assertIn("SANDBOX_AGENT_BIN=/usr/local/bin/harness-agent", argv)
        self.assertEqual(argv[-1], "tool-server")
        self.assertFalse([a for a in argv if ".config/harness" in a], argv)
        # A name with a hyphen in the settings named after the agent.
        r, argv = self.ok("harness-agent", "--firewall-proxy", "tool-server",
                          env={"HARNESS_SANDBOX_AGENT_DOMAINS_HARNESS_AGENT": "a.example"})
        self.assertIn("SANDBOX_AGENT_DOMAINS=a.example", argv)


if __name__ == "__main__":
    unittest.main()
