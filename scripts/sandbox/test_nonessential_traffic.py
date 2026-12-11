"""Offline regressions for --nonessential-traffic.

Under a firewall mode the wrapper sets CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1
for claude (the agent table's A_FW_ENV); the flag leaves exactly that variable
out, and is refused for an agent with no such switch. The wrapper runs against
a stub podman that records its argv.
"""

import json
import subprocess
import tempfile
import unittest
from pathlib import Path

from test_runtime import STUB, WRAPPER

VAR = "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"


class NonessentialTrafficTests(unittest.TestCase):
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

    def run_agent(self, agent, *args):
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
    def env_values(argv):
        return [argv[i + 1] for i, a in enumerate(argv[:-1]) if a == "--env"]

    @staticmethod
    def summary(stderr):
        return next(l for l in stderr.splitlines() if l.startswith("[agent-in-podman] agent="))

    def ok(self, agent, *args):
        result, argv = self.run_agent(agent, *args)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIsNotNone(argv)
        return result, argv

    def test_set_by_default_under_a_firewall(self):
        for mode in ((), ("--firewall",)):
            with self.subTest(mode=mode):
                result, argv = self.ok("claude", *mode)
                self.assertIn(VAR, self.env_values(argv))
                self.assertIn(" disable-nonessential-traffic=set", self.summary(result.stderr))

    def test_flag_omits_it(self):
        for mode in ((), ("--firewall",)):
            with self.subTest(mode=mode):
                result, argv = self.ok("claude", "--nonessential-traffic", *mode)
                envs = self.env_values(argv)
                self.assertFalse([e for e in envs if e.startswith("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC")], envs)
                self.assertIn(" disable-nonessential-traffic=omitted", self.summary(result.stderr))
                # Only that variable: the rest of the launch is unchanged.
                self.assertIn("DISABLE_AUTOUPDATER=1", envs)
                self.assertNotIn("--nonessential-traffic", argv)

    def test_no_firewall_warns_and_never_sets_it(self):
        result, argv = self.ok("claude", "--no-firewall", "--nonessential-traffic")
        self.assertNotIn(VAR, self.env_values(argv))
        self.assertIn("--nonessential-traffic ignored", result.stderr)
        self.assertNotIn("disable-nonessential-traffic=", self.summary(result.stderr))

    def test_permission_mode_moves_behind_remote_control(self):
        # claude refuses --permission-mode before the verb; the preset puts it first.
        cases = [
            (("--permission-mode", "auto", "remote-control", "--", "p"),
             ["remote-control", "--permission-mode", "auto", "--", "p"]),
            (("--permission-mode=auto", "--verbose", "remote-control", "--name", "x"),
             ["--verbose", "remote-control", "--permission-mode=auto", "--name", "x"]),
            (("--permission-mode", "auto", "--", "p"),
             ["--permission-mode", "auto", "--", "p"]),
        ]
        for args, want in cases:
            with self.subTest(args=args):
                _, argv = self.ok("claude", *args)
                tail = argv[-len(want):]
                self.assertEqual(tail, want, argv)

    def test_hostname_is_passed_to_podman(self):
        _, argv = self.ok("claude", "--hostname=sandbox-1.lab")
        i = argv.index("--hostname")
        self.assertEqual(argv[i + 1], "sandbox-1.lab")
        self.assertNotIn("--hostname=sandbox-1.lab", argv)
        _, argv = self.ok("claude")
        self.assertNotIn("--hostname", argv)

    def test_bad_hostname_refused(self):
        for bad in ("a b", "-x", "x-", "a..b", "x_y", "bad/name"):
            with self.subTest(bad=bad):
                result, argv = self.run_agent("claude", f"--hostname={bad}")
                self.assertEqual(result.returncode, 2, result.stderr)
                self.assertIsNone(argv)
                self.assertIn("is not a host name", result.stderr)
        result, _ = self.run_agent("claude", "--hostname=a", "--hostname=b")
        self.assertEqual(result.returncode, 2)
        self.assertIn("contradict", result.stderr)

    def test_agent_without_the_switch_refused(self):
        result, argv = self.run_agent("opencode", "--nonessential-traffic")
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIsNone(argv)
        self.assertIn("opencode has no switch", result.stderr)

    def test_agent_without_the_switch_has_no_summary_field(self):
        result, _ = self.ok("opencode")
        self.assertNotIn("disable-nonessential-traffic=", self.summary(result.stderr))


if __name__ == "__main__":
    unittest.main()
