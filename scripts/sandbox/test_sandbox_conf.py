"""The sandbox settings file (~/.config/harness/sandbox.conf), read by the
wrapper on every start, so a setting changes without restarting the runner.
Stub podman as in test_runtime.py; see docs/sandbox-features.md "Settings file".
"""

import json
import re
import subprocess
import tempfile
import unittest
from pathlib import Path

WRAPPER = Path(__file__).resolve().parent / "agent-in-podman.sh"

STUB = """#!/usr/bin/env python3
import json, os, sys
with open(os.environ["STUB_LOG"], "a") as f:
    f.write(json.dumps([os.path.basename(sys.argv[0])] + sys.argv[1:]) + "\\n")
sys.exit(0)
"""


class SandboxConfTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.tmp = Path(self._tmp.name)
        self.stubs = self.tmp / "stubs"
        self.stubs.mkdir()
        for name in ("podman", "systemd-run"):
            p = self.stubs / name
            p.write_text(STUB)
            p.chmod(0o755)
        self.wt = self.tmp / "wt"
        self.wt.mkdir()
        self.entry = self.tmp / "bash-in-podman.sh"
        self.entry.symlink_to(WRAPPER)
        self.log = self.tmp / "calls.log"
        self.conf = self.tmp / ".config/harness/sandbox.conf"
        self.conf.parent.mkdir(parents=True)

    def tearDown(self):
        self._tmp.cleanup()

    def run_wrapper(self, conf=None, env_extra=None):
        if conf is not None:
            self.conf.write_text(conf)
        env = {"PATH": f"{self.stubs}:/usr/bin:/bin", "TMPDIR": str(self.tmp), "HOME": str(self.tmp),
               "STUB_LOG": str(self.log)}
        env.update(env_extra or {})
        r = subprocess.run([str(self.entry), "--allow-userns", "--omit-harness-cli"], cwd=self.wt, env=env,
                           stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=60)
        calls = [json.loads(l) for l in self.log.read_text().splitlines()] if self.log.exists() else []
        run = next((c[1:] for c in calls if c[0] == "podman" and "run" in c), [])
        return r, run

    def test_a_setting_from_the_file_applies(self):
        r, argv = self.run_wrapper("# a comment\n\nHARNESS_SANDBOX_MEMORY=2g\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("2g", argv[argv.index("--memory") + 1])
        self.assertIn(" conf=1", r.stderr)

    def test_the_runner_env_wins(self):
        r, argv = self.run_wrapper("HARNESS_SANDBOX_MEMORY=2g\n", {"HARNESS_SANDBOX_MEMORY": "1g"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(argv[argv.index("--memory") + 1], "1g")

    def test_set_but_empty_in_the_env_still_wins(self):
        # HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>= (set, empty) means "none".
        r, argv = self.run_wrapper("HARNESS_SANDBOX_AGENT_DOMAINS_BASH=example.com\n",
                                   {"HARNESS_SANDBOX_AGENT_DOMAINS_BASH": ""})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("SANDBOX_AGENT_DOMAINS=example.com", argv)

    def test_a_malformed_line_is_refused(self):
        r, _ = self.run_wrapper("HARNESS_SANDBOX_MEMORY 2g\n")
        self.assertEqual(r.returncode, 2)
        self.assertIn("sandbox.conf:1", r.stderr)

    def test_an_unknown_key_warns(self):
        r, _ = self.run_wrapper("HARNESS_SANDBOX_MEMROY=2g\nPATH=/evil\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("HARNESS_SANDBOX_MEMROY", r.stderr)
        self.assertIn("PATH", r.stderr)

    def test_not_exported_into_the_container(self):
        r, argv = self.run_wrapper("HARNESS_SANDBOX_MEMORY=2g\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse([a for a in argv if a.startswith("HARNESS_SANDBOX_MEMORY")], argv)

    def test_no_file_changes_nothing(self):
        r, argv = self.run_wrapper()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(argv[argv.index("--memory") + 1], "3g")
        self.assertNotIn(" conf=", r.stderr)

    def test_tilde_expands(self):
        r, _ = self.run_wrapper("HARNESS_SANDBOX_RUN_ARCHIVE=~/archive\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue((self.tmp / "archive").is_dir(), r.stderr)

    def test_every_setting_the_wrapper_reads_is_known(self):
        src = WRAPPER.read_text()
        used = set(re.findall(r"\$\{(HARNESS_SANDBOX_[A-Z0-9_]+|SANDBOX_PROXY_ALLOW(?:_NET)?)[:}+-]", src))
        known = re.search(r"sandbox_settings=\(([^)]*)\)", src).group(1).split()
        missing = sorted(used - set(known))
        self.assertEqual(missing, [], "settings the loader does not know")


if __name__ == "__main__":
    unittest.main()
