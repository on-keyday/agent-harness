"""Offline tests for build_and_restart_all.py's --pull.

Run directly (psutil needed — scripts/.venv has it)::

    scripts/.venv/bin/python scripts/test_build_and_restart_all.py

A host whose checkout is not where main lands (a Windows runner) has to pull
before it builds; --pull does that first, and a pull that fails stops the run
before anything is built or stopped.
"""
from __future__ import annotations

import io
import subprocess
import sys
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import build_and_restart_all as bra  # noqa: E402


class PullTest(unittest.TestCase):
    def setUp(self) -> None:
        self.calls: list[str] = []
        self.git_fails = False

        def check_call(argv, **kw):
            if argv[:1] == ["git"]:
                self.calls.append("git " + " ".join(argv[1:]) + f" @{kw.get('cwd')}")
                if self.git_fails:
                    raise subprocess.CalledProcessError(1, argv)
                return 0
            raise AssertionError(f"unexpected command {argv}")

        patches = [
            mock.patch.object(bra, "_alive_runner_slots", return_value={123: "agent-runner"}),
            mock.patch.object(bra, "_find_self_slot", return_value=None),
            mock.patch.object(bra, "_read_stamp", return_value=None),
            mock.patch.object(bra, "_write_stamp"),
            mock.patch.object(bra, "_run_make_build", side_effect=lambda: self.calls.append("build")),
            mock.patch.object(bra, "_restart_slot", side_effect=lambda s: self.calls.append("restart " + s)),
            mock.patch.object(bra, "_capture_slots", return_value=[]),
            mock.patch.object(bra._sbs, "write_plan"),
            mock.patch.object(bra, "_spawn_stop_build_start", side_effect=lambda: self.calls.append("stop-build-start") or 1),
            mock.patch.object(bra.subprocess, "check_call", side_effect=check_call),
        ]
        for p in patches:
            p.start()
            self.addCleanup(p.stop)

    def run_main(self, *argv: str) -> int:
        with redirect_stdout(io.StringIO()):
            return bra.main(list(argv))

    def test_pull_comes_before_the_build_and_the_restarts(self) -> None:
        self.assertEqual(self.run_main("--pull"), 0)
        self.assertEqual(self.calls, [f"git pull --ff-only @{bra._ROOT}", "build", "restart agent-runner"])

    def test_pull_comes_before_the_detached_stop_build_start(self) -> None:
        self.assertEqual(self.run_main("--pull", "--stop-first"), 0)
        self.assertEqual(self.calls, [f"git pull --ff-only @{bra._ROOT}", "stop-build-start"])

    def test_a_failed_pull_builds_and_stops_nothing(self) -> None:
        self.git_fails = True
        self.assertNotEqual(self.run_main("--pull"), 0)
        self.assertEqual(self.calls, [f"git pull --ff-only @{bra._ROOT}"])

    def test_without_pull_git_is_not_run(self) -> None:
        self.assertEqual(self.run_main(), 0)
        self.assertEqual(self.calls, ["build", "restart agent-runner"])

    def test_dry_run_does_not_pull(self) -> None:
        self.assertEqual(self.run_main("--pull", "--dry-run"), 0)
        self.assertEqual(self.calls, [])

    def test_pull_without_a_build_is_refused(self) -> None:
        with redirect_stdout(io.StringIO()), mock.patch("sys.stderr", io.StringIO()):
            with self.assertRaises(SystemExit):
                bra.main(["--pull", "--skip-build"])
        self.assertEqual(self.calls, [])


if __name__ == "__main__":
    unittest.main()
