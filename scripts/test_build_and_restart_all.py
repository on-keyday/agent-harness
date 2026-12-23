"""Offline tests for build_and_restart_all.py's --pull and sandbox image step.

Run directly::

    python3 scripts/test_build_and_restart_all.py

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
        self.image_fails = False
        self.flags = ["--max-tasks", "4"]

        def check_call(argv, **kw):
            if argv[:1] == ["git"]:
                self.calls.append("git " + " ".join(argv[1:]) + f" @{kw.get('cwd')}")
                if self.git_fails:
                    raise subprocess.CalledProcessError(1, argv)
                return 0
            if argv[:1] == ["bash"]:
                self.calls.append("image " + " ".join([Path(argv[1]).name, *argv[2:]]))
                if self.image_fails:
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
            mock.patch.object(bra._restart, "_read_proc_state", side_effect=lambda pid: ("agent-runner", self.flags, "/w")),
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

    IMAGE = "image build.sh --if-changed"

    def _sandboxed(self) -> None:
        self.flags = ["--agent-profiles", '[{"name": "sandbox-claude", "bin": "/r/scripts/sandbox/claude-in-podman.sh"}]']

    def test_a_slot_with_a_sandbox_agent_refreshes_the_image_before_any_stop(self) -> None:
        self._sandboxed()
        self.assertEqual(self.run_main(), 0)
        self.assertEqual(self.calls, [self.IMAGE, "build", "restart agent-runner"])
        self.calls.clear()
        self.assertEqual(self.run_main("--pull", "--stop-first"), 0)
        self.assertEqual(self.calls, [f"git pull --ff-only @{bra._ROOT}", self.IMAGE, "stop-build-start"])

    def test_a_failed_image_restarts_nothing(self) -> None:
        self._sandboxed()
        self.image_fails = True
        self.assertNotEqual(self.run_main(), 0)
        self.assertEqual(self.calls, [self.IMAGE])

    def test_skip_build_leaves_the_image(self) -> None:
        self._sandboxed()
        self.assertEqual(self.run_main("--skip-build"), 0)
        self.assertEqual(self.calls, ["restart agent-runner"])


class StartSlotTest(unittest.TestCase):
    """--stop-first starts a registered slot through its registration, whose
    command re-expands --agents; replaying the captured argv would bring back
    the old preset expansion (the Windows path, where --stop-first is the
    restart)."""

    def _start(self, slot, *, comes_up: bool = True):
        lines: list[str] = []
        with mock.patch.object(bra._restart, "start_registered_and_wait", return_value=comes_up) as reg, \
             mock.patch.object(bra._daemon, "daemon_up") as up, \
             mock.patch.object(bra.os, "chdir"):
            bra._start_slot(slot, lines.append)
        return reg, up, lines

    REGISTERED = bra._sbs.Slot(slot="agent-runner", bin_name="agent-runner",
                               flags=["--agent-profiles", "[old]"], cwd="C:\\w",
                               registration=["task", "harness-agent-runner"])

    def test_a_registered_slot_starts_through_its_registration(self) -> None:
        reg, up, lines = self._start(self.REGISTERED)
        self.assertEqual(reg.call_args[0][:4], ("agent-runner", "agent-runner", "task", "harness-agent-runner"))
        up.assert_not_called()
        self.assertTrue(any("harness-agent-runner" in line for line in lines), lines)

    def test_a_registration_that_brings_nothing_up_falls_back_to_the_argv(self) -> None:
        # The old daemon_up failed a slot that died at once; a task request
        # does not wait, so the wait decides, and a slot left down is worse
        # than one on the old presets.
        reg, up, lines = self._start(self.REGISTERED, comes_up=False)
        up.assert_called_once_with("agent-runner", "agent-runner", "--agent-profiles", "[old]")
        self.assertTrue(any("NOT re-expanded" in line for line in lines), lines)

    def test_an_unregistered_slot_replays_its_argv(self) -> None:
        reg, up, _ = self._start(bra._sbs.Slot(slot="agent-runner-2", bin_name="agent-runner",
                                               flags=["--max-tasks", "4"], cwd="/w"))
        reg.assert_not_called()
        up.assert_called_once_with("agent-runner-2", "agent-runner", "--max-tasks", "4")

    def test_capture_records_each_slots_registration(self) -> None:
        with mock.patch.object(bra._restart, "_read_proc_state", return_value=("agent-runner", ["--x"], "/w")), \
             mock.patch.object(bra._restart, "registration",
                               side_effect=lambda s: ("task", "harness-" + s) if s == "agent-runner" else None):
            slots = bra._capture_slots({1: "agent-runner", 2: "agent-runner-2"}, ["agent-runner-2", "agent-runner"])
        self.assertEqual([s.registration for s in slots], [None, ["task", "harness-agent-runner"]])


if __name__ == "__main__":
    unittest.main()
