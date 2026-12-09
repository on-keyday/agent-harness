#!/usr/bin/env python3
"""Unit tests for `scripts/server.py update`: what it runs, in what order, and
that a failed step stops it. Running it for real rebuilds and restarts a server.

Run directly (psutil needed — scripts/.venv has it)::

    scripts/.venv/bin/python scripts/test_server_update.py
"""
from __future__ import annotations

import sys
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import server  # noqa: E402


class UpdateCommands(unittest.TestCase):
    def test_builds_then_restarts_the_slot(self):
        cmds = server.update_commands("harness-server", no_build=False)
        self.assertEqual(cmds[0], ["make", "build"])
        self.assertEqual(Path(cmds[1][1]).name, "restart.py")
        self.assertEqual(cmds[1][2:], ["harness-server"])
        self.assertEqual(len(cmds), 2)

    def test_no_build_only_restarts(self):
        cmds = server.update_commands("harness-server-alt", no_build=True)
        self.assertEqual(len(cmds), 1)
        self.assertEqual(cmds[0][2:], ["harness-server-alt"])


class UpdateRuns(unittest.TestCase):
    def test_a_failed_build_does_not_restart(self):
        ran = []

        def fake_run(argv, cwd=None):
            ran.append(argv[0])
            return mock.Mock(returncode=1 if argv[0] == "make" else 0)

        with mock.patch.object(server.subprocess, "run", fake_run):
            self.assertEqual(server.main(["update"]), 1)
        self.assertEqual(ran, ["make"])

    def test_the_tag_names_the_slot(self):
        ran = []
        with mock.patch.object(server.subprocess, "run", lambda argv, cwd=None: ran.append(argv) or mock.Mock(returncode=0)):
            self.assertEqual(server.main(["update", "--as", "alt", "--no-build"]), 0)
        self.assertEqual(ran[0][2:], ["harness-server-alt"])

    def test_an_unknown_argument_is_refused(self):
        with mock.patch.object(server.subprocess, "run") as run, self.assertRaises(SystemExit):
            server.main(["update", "--bogus"])
        run.assert_not_called()


if __name__ == "__main__":
    unittest.main()
