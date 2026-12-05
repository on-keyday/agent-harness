"""The running-parallel-workers skill's suggested records place sits under the harness's state."""

import os
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
sys.dont_write_bytecode = True  # no __pycache__ inside the shipped skill
sys.path.insert(0, os.path.join(HERE, "..", "runner", "agentskills", "running-parallel-workers", "scripts"))
import parallel_common  # noqa: E402


class SuggestedRecordsDirTests(unittest.TestCase):
    def test_under_the_harness_state_directory(self):
        with tempfile.TemporaryDirectory() as tmp:
            repo = os.path.join(tmp, "myrepo")
            subprocess.run(["git", "init", "-q", repo], check=True)
            with mock.patch.dict(os.environ, {"XDG_STATE_HOME": os.path.join(tmp, "state")}):
                got = parallel_common.suggested_records_dir(repo)
            self.assertEqual(got, os.path.join(tmp, "state", "harness", "running-parallel-workers", "myrepo"))


if __name__ == "__main__":
    unittest.main()
