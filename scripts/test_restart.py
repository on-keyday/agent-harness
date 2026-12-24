#!/usr/bin/env python3
"""Unit tests for scripts/restart.py — where a restart's flags come from, and
how overrides replace them. The detached down/up itself is exercised by
restarting a daemon.

Run directly::

    python3 scripts/test_restart.py
"""
from __future__ import annotations

import io
import os
import stat
import sys
import tempfile
import unittest
from unittest import mock
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import daemon  # noqa: E402
import restart  # noqa: E402


class _RunDir(unittest.TestCase):
    """Points daemon.RUN_DIR at a fresh temp dir for each test."""

    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self._saved = daemon.RUN_DIR
        daemon.RUN_DIR = Path(self._tmp.name)

    def tearDown(self) -> None:
        daemon.RUN_DIR = self._saved
        self._tmp.cleanup()

    def resolve(self, slot: str):
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            state = restart._resolve_state(slot)
        return state, out.getvalue(), err.getvalue()


class RecordArgvTest(_RunDir):
    def test_round_trip_and_mode(self) -> None:
        daemon.record_argv("harness-server", "harness-server", ["--listen", ":8549"])
        bin_name, cwd, args = daemon.recorded_argv("harness-server")
        self.assertEqual((bin_name, args), ("harness-server", ["--listen", ":8549"]))
        self.assertEqual(cwd, str(daemon._ROOT), "every daemon starts in _ROOT")
        if os.name != "nt":
            mode = stat.S_IMODE(daemon.argv_file("harness-server").stat().st_mode)
            self.assertEqual(mode, 0o600, "the args can carry --operator-psk VALUE")

    def test_absent(self) -> None:
        self.assertIsNone(daemon.recorded_argv("nope"))


class ResolveStateTest(_RunDir):
    def test_nothing_running_nothing_recorded(self) -> None:
        state, _, err = self.resolve("harness-server")
        self.assertIsNone(state)
        self.assertIn("no recorded start", err)

    def test_dead_pid_falls_back_to_record(self) -> None:
        daemon.record_argv("harness-server", "harness-server", ["--listen", ":8549"])
        # A pid that cannot be alive: past the default pid_max on Linux.
        daemon.pid_file("harness-server").write_text("4194305")
        state, out, _ = self.resolve("harness-server")
        self.assertEqual(state, ("harness-server", ["--listen", ":8549"], str(daemon._ROOT)))
        self.assertIn("recorded at its last start", out)

    def test_no_pid_file_falls_back_to_record(self) -> None:
        daemon.record_argv("agent-runner-2", "agent-runner", ["--max-tasks", "4"])
        state, _, _ = self.resolve("agent-runner-2")
        self.assertEqual(state[:2], ("agent-runner", ["--max-tasks", "4"]))

    def test_reused_pid_is_not_the_daemon(self) -> None:
        # The pid file names a live process that is NOT the recorded binary.
        daemon.record_argv("harness-server", "harness-server", ["--listen", ":8549"])
        daemon.pid_file("harness-server").write_text(str(os.getpid()))
        state, _, _ = self.resolve("harness-server")
        self.assertEqual(state[1], ["--listen", ":8549"], "must not inherit this process's argv")

    def test_live_process_wins_over_record(self) -> None:
        # No record: a live pid is read as before.
        daemon.pid_file("x").write_text(str(os.getpid()))
        state, _, _ = self.resolve("x")
        self.assertIsNotNone(state)
        self.assertEqual(state[2], os.getcwd())


class MergeFlagsTest(unittest.TestCase):
    def test_override_replaces(self) -> None:
        self.assertEqual(
            restart._merge_flags(["--max-tasks", "1", "--roots", "/a"], ["--max-tasks", "4"]),
            ["--roots", "/a", "--max-tasks", "4"],
        )

    def test_psk_file_override_drops_the_inherited_value(self) -> None:
        merged = restart._merge_flags(
            ["--listen", ":8549", "--operator-psk", "OLD"], ["--operator-psk-file", "/p"]
        )
        self.assertEqual(merged, ["--listen", ":8549", "--operator-psk-file", "/p"])

    def test_psk_value_override_drops_the_inherited_file(self) -> None:
        merged = restart._merge_flags(["--operator-psk-file=/p"], ["--operator-psk", "NEW"])
        self.assertEqual(merged, ["--operator-psk", "NEW"])

    def test_empty_value_override_strips_it(self) -> None:
        merged = restart._merge_flags(["--operator-psk", "OLD", "--x"], ["--operator-psk="])
        self.assertEqual(merged, ["--x", "--operator-psk="])

    def test_unset_strips_the_group_and_adds_nothing(self) -> None:
        overrides, unset = restart._split_unset(["--unset", "operator-psk", "--max-tasks", "4"])
        self.assertEqual((overrides, unset), (["--max-tasks", "4"], ["operator-psk"]))
        merged = restart._merge_flags(
            ["--listen", ":8549", "--operator-psk", "OLD", "--operator-psk-file=/p"], overrides, unset
        )
        self.assertEqual(merged, ["--listen", ":8549", "--max-tasks", "4"])

    def test_unset_equals_form(self) -> None:
        self.assertEqual(restart._split_unset(["--unset=--roots"]), ([], ["roots"]))

    def test_unset_without_a_name_is_refused(self) -> None:
        for bad in (["--unset"], ["--unset", "--x"], ["--unset="]):
            with self.assertRaises(ValueError, msg=bad):
                restart._split_unset(bad)


class BesideAgentsFileTest(unittest.TestCase):
    """agent-runner refuses a profile flag beside --agents-file, which a
    detached restart would only find out after stopping the old runner."""

    FLAGS = ["--agents-file", "/a.json", "--transcript-helper", "h", "--agentskills-dir=/s", "--max-tasks", "1"]

    def _main(self, *argv):
        spawned = []
        err = io.StringIO()
        with (mock.patch.object(restart, "registration", return_value=None),
              mock.patch.object(restart, "_resolve_state", return_value=("agent-runner", self.FLAGS, "/")),
              mock.patch.object(restart._daemon, "restart_log", return_value=Path(tempfile.gettempdir()) / "x.log"),
              mock.patch.object(restart, "_spawn_detached_child", side_effect=lambda a, log: spawned.append(a) or 1),
              redirect_stderr(err), redirect_stdout(io.StringIO())):
            return restart.main(["agent-runner-x", *argv]), spawned, err.getvalue()

    def test_an_agent_flag_is_refused_before_anything_stops(self):
        for extra in (["--agent-args", "--model x"], ["--agent-bin=codex"], ["--agent-profiles", "[]"]):
            rc, spawned, err = self._main(*extra)
            self.assertEqual((rc, spawned), (2, []), extra)
            self.assertIn("refresh-agents", err)

    def test_the_others_restart(self):
        for extra in ([], ["--max-tasks", "4"], ["--agent-bin", "codex", "--unset", "agents-file"]):
            rc, spawned, err = self._main(*extra)
            self.assertEqual((rc, len(spawned)), (0, 1), (extra, err))


class RegisteredUnitTest(unittest.TestCase):
    """A slot registered as a systemd user unit is restarted THROUGH the unit.

    Replaying the running argv (the path for unregistered slots) re-launches
    the flags the slot was started with, so a change to scripts/agent_presets.py
    never reached it: the unit's ExecStart re-expands --agents at start time.
    That froze a preset change fleet-wide twice (2026-07-28, 2026-11-14).
    """

    UNIT = "harness-agent-runner-x.service"

    def _main(self, argv, *, own: bool = False):
        calls = []

        def fake_run(cmd, **kw):
            calls.append(cmd)
            return mock.Mock(returncode=0, stdout="", stderr="")
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(restart, "_registered_unit", return_value=self.UNIT), \
             mock.patch.object(restart, "_runs_inside_unit", return_value=own), \
             mock.patch.object(restart.subprocess, "run", side_effect=fake_run), \
             mock.patch.object(restart, "_spawn_detached_child") as replay, \
             redirect_stdout(out), redirect_stderr(err):
            rc = restart.main(argv)
        return rc, calls, replay, out.getvalue() + err.getvalue()

    def test_another_slot_is_restarted_by_systemctl(self) -> None:
        rc, calls, replay, _ = self._main(["agent-runner-x"])
        self.assertEqual(rc, 0)
        self.assertEqual(calls, [["systemctl", "--user", "restart", self.UNIT]])
        replay.assert_not_called()

    def test_the_callers_own_slot_is_restarted_by_a_timer(self) -> None:
        # A direct restart from inside the unit kills the caller mid-command;
        # a transient timer belongs to the user manager and survives it.
        rc, calls, replay, out = self._main(["agent-runner-x"], own=True)
        self.assertEqual(rc, 0)
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][:3], ["systemd-run", "--user", f"--on-active={restart._SELF_RESTART_DELAY_S}"])
        self.assertEqual(calls[0][-3:], ["--user", "restart", self.UNIT])
        replay.assert_not_called()
        self.assertIn(str(restart._SELF_RESTART_DELAY_S), out)

    def test_overrides_are_refused_for_a_registered_slot(self) -> None:
        rc, calls, replay, out = self._main(["agent-runner-x", "--max-tasks", "8"])
        self.assertEqual(rc, 2)
        self.assertEqual(calls, [])
        replay.assert_not_called()
        self.assertIn("runner-autostart.py register", out)

    def test_an_unregistered_slot_still_replays_its_argv(self) -> None:
        with mock.patch.object(restart, "_registered_unit", return_value=None), \
             mock.patch.object(restart, "_resolve_state", return_value=("agent-runner", ["--max-tasks", "4"], "/w")), \
             mock.patch.object(restart, "_spawn_detached_child", return_value=99) as replay, \
             redirect_stdout(io.StringIO()):
            rc = restart.main(["agent-runner-y"])
        self.assertEqual(rc, 0)
        replay.assert_called_once()


class RegisteredUnitLookupTest(unittest.TestCase):
    def _show(self, state: str):
        return mock.patch.object(restart.subprocess, "run",
                                 return_value=mock.Mock(returncode=0, stdout=state + "\n"))

    @unittest.skipUnless(sys.platform.startswith("linux"), "systemd units are Linux-only")
    def test_loaded_unit_is_registered_and_not_found_is_not(self) -> None:
        with self._show("loaded"):
            self.assertEqual(restart._registered_unit("agent-runner-x"), "harness-agent-runner-x.service")
        with self._show("not-found"):
            self.assertIsNone(restart._registered_unit("agent-runner-x"))


class RegisteredTaskTest(unittest.TestCase):
    """A slot registered as a Task Scheduler task (Windows) is restarted
    THROUGH the task: its action is `runner.py up` with --agents, which
    re-expands the presets, as a unit's ExecStart does. Replaying the running
    argv kept the old expansion, the asymmetry this closes."""

    TASK = "harness-agent-runner-x"

    def _main(self, argv):
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(restart, "registration", return_value=(restart.TASK, self.TASK)), \
             mock.patch.object(restart.subprocess, "run") as run, \
             mock.patch.object(restart, "_live_pid", return_value=None), \
             mock.patch.object(restart._daemon, "recorded_argv", return_value=("agent-runner", "/w", ["--x"])), \
             mock.patch.object(restart, "_spawn_detached_child", return_value=77) as child, \
             mock.patch.object(restart, "_resolve_state") as replay_state, \
             redirect_stdout(out), redirect_stderr(err):
            rc = restart.main(argv)
        return rc, run, child, replay_state, out.getvalue() + err.getvalue()

    def test_a_registered_task_restarts_in_a_detached_child_through_the_task(self) -> None:
        rc, run, child, replay_state, _ = self._main(["agent-runner-x"])
        self.assertEqual(rc, 0)
        child.assert_called_once()
        args = child.call_args[0][0]
        self.assertEqual(args[2:], [restart._TASK_FLAG, "agent-runner-x", "agent-runner", self.TASK])
        run.assert_not_called()  # nothing is started in the caller, which may be the slot itself
        replay_state.assert_not_called()  # the running argv is not read for a replay

    def test_overrides_are_refused_for_a_registered_task(self) -> None:
        rc, run, child, _, out = self._main(["agent-runner-x", "--max-tasks", "8"])
        self.assertEqual(rc, 2)
        child.assert_not_called()
        run.assert_not_called()
        self.assertIn("runner-autostart.py register", out)

    def _child(self, *, down_fails: bool = False, up_after_polls: int | None = 1):
        """Run the detached child. The slot is seen up on the poll numbered
        *up_after_polls* (0 = the first), or never when None; each poll moves
        the clock one second, so the 30 s wait runs its course."""
        calls = []
        polls = {"n": 0}
        clock = {"t": 0.0}

        def down(slot, bin_name, timeout):
            calls.append(f"down {slot} {bin_name}")
            if down_fails:
                raise RuntimeError("owner mismatch")

        def live_pid(slot, bin_name):
            n = polls["n"]
            polls["n"] += 1
            return 123 if up_after_polls is not None and n >= up_after_polls else None

        def sleep(s):
            clock["t"] += s
        with tempfile.TemporaryDirectory() as d, \
             mock.patch.object(restart._daemon, "RUN_DIR", Path(d)), \
             mock.patch.object(restart._daemon, "daemon_down", side_effect=down), \
             mock.patch.object(restart._daemon, "recorded_argv", return_value=("agent-runner", d, ["--old"])), \
             mock.patch.object(restart._daemon, "daemon_up",
                               side_effect=lambda slot, b, *f: calls.append(f"up {slot} {' '.join(f)}")), \
             mock.patch.object(restart, "start_registered", side_effect=lambda k, n: calls.append(f"start {k} {n}")), \
             mock.patch.object(restart, "_live_pid", side_effect=live_pid), \
             mock.patch.object(restart.time, "monotonic", side_effect=lambda: clock["t"]), \
             mock.patch.object(restart.time, "sleep", side_effect=sleep), \
             mock.patch.object(restart.os, "chdir"):
            self.assertEqual(restart.main([restart._TASK_FLAG, "agent-runner-x", "agent-runner", self.TASK]), 0)
            log = restart._daemon.restart_log("agent-runner-x").read_text()
        return calls, log, polls["n"]

    def test_the_child_stops_the_slot_then_starts_the_task_and_sees_it_up(self) -> None:
        calls, log, polls = self._child(up_after_polls=2)
        self.assertEqual(calls, ["down agent-runner-x agent-runner", f"start task {self.TASK}"])
        self.assertEqual(polls, 3, "the wait polls until the slot is up")
        self.assertIn(f"is up through its task {self.TASK}", log)
        self.assertIn(f"end (up through {self.TASK})", log)
        self.assertNotIn("not up after", log)

    def test_the_task_is_not_started_when_the_slot_did_not_stop(self) -> None:
        # runner.py up leaves a slot that is still up as it is (exit 0), so
        # starting the task would report a restart that kept the old presets.
        calls, log, _ = self._child(down_fails=True)
        self.assertEqual(calls, ["down agent-runner-x agent-runner"])
        self.assertIn("daemon_down failed", log)

    def test_a_task_that_brings_no_slot_up_falls_back_to_the_recorded_argv(self) -> None:
        # A task runs only while its user is logged on: on a host reached by
        # ssh alone nothing starts, and the slot must still come back.
        calls, log, polls = self._child(up_after_polls=None)
        self.assertEqual(calls, ["down agent-runner-x agent-runner", f"start task {self.TASK}",
                                 "up agent-runner-x --old"])
        self.assertGreaterEqual(polls, int(restart._TASK_UP_WAIT_S), "the whole wait ran")
        self.assertIn("not up after", log)
        self.assertIn("presets NOT re-expanded", log)

    def test_the_task_name_is_the_one_runner_autostart_registers(self) -> None:
        # Two definitions of one name: restart.py derives it from the slot,
        # runner-autostart.py from the tag. Both slot forms must agree.
        import importlib.util
        spec = importlib.util.spec_from_file_location(
            "runner_autostart", Path(restart.__file__).with_name("runner-autostart.py"))
        ra = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(ra)
        self.assertEqual(restart._scheduled_task_name("agent-runner"), ra._slot_name(""))
        self.assertEqual(restart._scheduled_task_name("agent-runner-gpu"), ra._slot_name("gpu"))


class StartRegisteredTest(unittest.TestCase):
    def _cmd(self, kind, name):
        with mock.patch.object(restart.subprocess, "run") as run:
            restart.start_registered(kind, name)
        return run.call_args[0][0]

    def test_a_task_is_started_by_start_scheduledtask(self) -> None:
        cmd = self._cmd(restart.TASK, "harness-agent-runner-o'k")
        self.assertEqual(cmd[0], "powershell.exe")
        self.assertEqual(cmd[-1], "Start-ScheduledTask -TaskName 'harness-agent-runner-o''k'")

    def test_a_unit_is_restarted_without_waiting(self) -> None:
        self.assertEqual(self._cmd(restart.UNIT, "harness-agent-runner-x.service"),
                         ["systemctl", "--user", "restart", "--no-block", "harness-agent-runner-x.service"])

    def test_an_unknown_kind_is_refused(self) -> None:
        with self.assertRaises(ValueError):
            restart.start_registered("cron", "x")


class RegisteredTaskLookupTest(unittest.TestCase):
    def _lookup(self, rc: int):
        with mock.patch.object(restart.os, "name", "nt"), \
             mock.patch.object(restart.subprocess, "run", return_value=mock.Mock(returncode=rc)) as run:
            got = restart._registered_task("agent-runner-x")
        return got, run

    def test_an_existing_task_is_registered_and_a_missing_one_is_not(self) -> None:
        got, run = self._lookup(0)
        self.assertEqual(got, "harness-agent-runner-x")
        self.assertIn("Get-ScheduledTask -TaskName 'harness-agent-runner-x'", run.call_args[0][0][-1])
        self.assertIsNone(self._lookup(1)[0])

    def test_no_task_is_looked_up_off_windows(self) -> None:
        with mock.patch.object(restart.os, "name", "posix"), \
             mock.patch.object(restart.subprocess, "run") as run:
            self.assertIsNone(restart._registered_task("agent-runner-x"))
        run.assert_not_called()

    def test_a_unit_is_preferred_and_neither_is_none(self) -> None:
        with mock.patch.object(restart, "_registered_unit", return_value="u.service"), \
             mock.patch.object(restart, "_registered_task", return_value="t"):
            self.assertEqual(restart.registration("s"), (restart.UNIT, "u.service"))
        with mock.patch.object(restart, "_registered_unit", return_value=None), \
             mock.patch.object(restart, "_registered_task", return_value="t"):
            self.assertEqual(restart.registration("s"), (restart.TASK, "t"))
        with mock.patch.object(restart, "_registered_unit", return_value=None), \
             mock.patch.object(restart, "_registered_task", return_value=None):
            self.assertIsNone(restart.registration("s"))


if __name__ == "__main__":
    unittest.main()
