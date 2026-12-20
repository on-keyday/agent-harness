"""Offline regressions for HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>.

The runner's env replaces one agent's own egress domains (the agent table's
A_DOMAINS); set-but-empty means none. The wrapper runs against a stub podman
that records its argv; the domains reach the container as
SANDBOX_AGENT_DOMAINS.
"""

import json
import subprocess
import tempfile
import unittest
from pathlib import Path

from test_runtime import STUB, WRAPPER


class AgentDomainsTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.tmp = Path(self._tmp.name)
        stubs = self.tmp / "stubs"
        stubs.mkdir()
        for name in ("podman", "systemd-run"):
            p = stubs / name
            p.write_text(STUB)
            p.chmod(0o755)
        self.path = f"{stubs}:/usr/bin:/bin"
        # Stand-in agent binaries: the wrapper only checks they are executable.
        self.bin = self.tmp / "agent-bin"
        self.bin.write_text("#!/bin/sh\nexit 0\n")
        self.bin.chmod(0o755)
        local_bin = self.tmp / ".local" / "bin"
        local_bin.mkdir(parents=True)
        (local_bin / "claude").symlink_to(self.bin)
        self.wt = self.tmp / "wt"
        self.wt.mkdir()
        self.log = self.tmp / "calls.log"

    def tearDown(self):
        self._tmp.cleanup()

    def run_agent(self, agent, *args, env_extra=None):
        entry = self.tmp / f"{agent}-in-podman.sh"
        if not entry.exists():
            entry.symlink_to(WRAPPER)
        env = {
            "PATH": self.path,
            "TMPDIR": str(self.tmp),
            "HOME": str(self.tmp),
            "STUB_LOG": str(self.log),
            "HARNESS_SANDBOX_MEMORY": "none",
            "HARNESS_SANDBOX_OPENCODE_BIN": str(self.bin),
        }
        env.update(env_extra or {})
        if self.log.exists():
            self.log.unlink()
        result = subprocess.run(
            [str(entry), "--allow-userns", "--omit-harness-cli", "--mount-auth", *args],
            cwd=self.wt, env=env, stdin=subprocess.DEVNULL,
            capture_output=True, text=True, timeout=60,
        )
        calls = [json.loads(l) for l in self.log.read_text().splitlines()] if self.log.exists() else []
        argv = next((c[1:] for c in calls if c[0] == "podman" and "run" in c), None)
        return result, argv

    @staticmethod
    def domains(argv):
        return next(a.split("=", 1)[1] for a in argv if a.startswith("SANDBOX_AGENT_DOMAINS="))

    @staticmethod
    def summary(stderr):
        return next(l for l in stderr.splitlines() if l.startswith("[agent-in-podman] agent="))

    def ok(self, agent, *args, **kw):
        result, argv = self.run_agent(agent, *args, **kw)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIsNotNone(argv)
        return result, argv

    def test_default_is_the_table(self):
        result, argv = self.ok("opencode")
        self.assertEqual(self.domains(argv), "opencode.ai,models.opencode.ai")
        self.assertNotIn("agent-domains=", self.summary(result.stderr))

    def test_empty_means_none(self):
        result, argv = self.ok("opencode", env_extra={"HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE": ""})
        self.assertEqual(self.domains(argv), "")
        self.assertIn(" agent-domains=none", self.summary(result.stderr))

    def test_replaces(self):
        result, argv = self.ok("opencode", env_extra={"HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE": " a.example.com, b.example.com "})
        self.assertEqual(self.domains(argv), "a.example.com,b.example.com")
        self.assertIn(" agent-domains=a.example.com,b.example.com", self.summary(result.stderr))

    def test_another_agents_setting_does_not_apply(self):
        _, argv = self.ok("opencode", env_extra={"HARNESS_SANDBOX_AGENT_DOMAINS_CLAUDE": ""})
        self.assertEqual(self.domains(argv), "opencode.ai,models.opencode.ai")

    def test_any_agent_by_its_name(self):
        _, argv = self.ok("claude", env_extra={"HARNESS_SANDBOX_AGENT_DOMAINS_CLAUDE": "api.anthropic.com"})
        self.assertEqual(self.domains(argv), "api.anthropic.com")

    def test_allow_domain_still_adds(self):
        _, argv = self.ok("opencode", "--allow-domain=c.example.com",
                          env_extra={"HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE": ""})
        self.assertEqual(self.domains(argv), "c.example.com")

    def test_not_a_host_name_refused(self):
        result, argv = self.run_agent("opencode", env_extra={"HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE": "a.example.com,-x"})
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIsNone(argv)
        self.assertIn("HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE", result.stderr)
        self.assertIn("'-x'", result.stderr)

    def test_ports_accepted(self):
        _, argv = self.ok("opencode", env_extra={"HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE": "a.example.com:8443,b.example.com"})
        self.assertEqual(self.domains(argv), "a.example.com:8443,b.example.com")

    def test_bad_port_refused(self):
        for bad in ("a.example.com:notaport", "a.example.com:", "a.example.com:0", "a.example.com:99999"):
            with self.subTest(bad=bad):
                result, argv = self.run_agent("opencode", env_extra={"HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE": bad})
                self.assertEqual(result.returncode, 2, result.stderr)
                self.assertIsNone(argv)
                self.assertIn("HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE", result.stderr)

    def test_wildcard_accepted(self):
        _, argv = self.ok("opencode", "--allow-domain=*.c.example.com:8443",
                          env_extra={"HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE": "*.a.example.com,b.example.com"})
        self.assertEqual(self.domains(argv), "*.a.example.com,b.example.com,*.c.example.com:8443")

    def test_bad_wildcard_refused(self):
        for bad in ("*.com", "*", "a.*.example.com", "*example.com", "*.*.example.com"):
            with self.subTest(bad=bad):
                result, argv = self.run_agent("opencode", f"--allow-domain={bad}")
                self.assertEqual(result.returncode, 2, result.stderr)
                self.assertIsNone(argv)

    def test_wildcard_under_ip_firewall_refused(self):
        result, argv = self.run_agent("opencode", "--firewall", "--allow-domain=*.a.example.com")
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIsNone(argv)
        self.assertIn("cannot enforce", result.stderr)

    def test_port_under_ip_firewall_refused(self):
        result, argv = self.run_agent("opencode", "--firewall",
                                      env_extra={"HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE": "a.example.com:8443"})
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIsNone(argv)
        self.assertIn("cannot enforce", result.stderr)


if __name__ == "__main__":
    unittest.main()
