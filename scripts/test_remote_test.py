"""Tests for scripts/remote-test.sh: where the tree lands on HOST.

`ssh` and `go` are fakes on PATH: ssh runs the remote command in a local `sh`
under a throwaway HOME, go prints where it was asked to test. No host is
reached and nothing in the real home is touched.
"""

import os
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "remote-test.sh"

FAKE_SSH = """#!/bin/sh
# ssh [-o X]... HOST CMD: run CMD here, as HOST's login shell would. CMD must
# be one quoted word for sh, so a fish or csh login on HOST parses it too.
while [ "$1" = -o ]; do shift 2; done
shift
case "$1" in "exec sh -c '"*) ;; *) echo "not one sh -c word: $1" >&2; exit 9 ;; esac
exec sh -c "$1"
"""
FAKE_GO = """#!/bin/sh
echo "go $* in $PWD"
"""


class RemoteTestTest(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        tmp = Path(self._tmp.name)
        self.home = tmp / "home"
        self.home.mkdir()
        self.repo = tmp / "wt"
        self.repo.mkdir()
        (self.repo / "a.txt").write_text("a\n")
        subprocess.run(["git", "init", "-q"], cwd=self.repo, check=True)
        subprocess.run(["git", "add", "a.txt"], cwd=self.repo, check=True)
        self.bin = tmp / "bin"
        self.bin.mkdir()
        for name, body in (("ssh", FAKE_SSH), ("go", FAKE_GO)):
            (self.bin / name).write_text(body)
            (self.bin / name).chmod(0o755)

    def tearDown(self):
        self._tmp.cleanup()

    def run_script(self, **env):
        base = {k: v for k, v in os.environ.items()
                if not k.startswith("XDG_") and k != "HARNESS_REMOTE_TEST_HOST"}
        base.update(HOME=str(self.home), PATH=f"{self.bin}{os.pathsep}{os.environ['PATH']}",
                    GIT_CONFIG_GLOBAL="/dev/null", **env)
        p = subprocess.run(["bash", str(SCRIPT), "--host", "h", "./x"], cwd=self.repo,
                           env=base, capture_output=True, text=True)
        self.assertEqual(p.returncode, 0, p.stderr)
        return p.stdout

    def test_the_tree_lands_under_the_cache_root_not_the_home(self):
        out = self.run_script()
        dest = self.home / ".cache" / "harness" / "remote-test" / "wt"
        self.assertEqual((dest / "a.txt").read_text(), "a\n")
        self.assertEqual(out.strip(), f"go test ./x in {dest}")
        self.assertEqual(sorted(p.name for p in self.home.iterdir()), [".cache"])

    def test_a_name_with_a_quote_and_a_space_is_one_directory(self):
        odd = self.repo.with_name("it's a wt")
        self.repo.rename(odd)
        self.repo = odd
        self.run_script()
        self.assertTrue((self.home / ".cache/harness/remote-test/it's a wt/a.txt").is_file())

    def test_hosts_own_cache_root_is_honoured(self):
        xc = Path(self._tmp.name) / "xc"
        self.run_script(XDG_CACHE_HOME=str(xc))
        self.assertTrue((xc / "harness" / "remote-test" / "wt" / "a.txt").is_file())


if __name__ == "__main__":
    unittest.main()
