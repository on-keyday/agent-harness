#!/usr/bin/env python3
"""Tests for `scripts/server.py register|unregister|status`: the systemd user
unit that brings harness-server back after a reboot. No systemd is used; the
unit directory is a temp dir and systemctl is faked.

Run directly (psutil needed — scripts/.venv has it)::

    scripts/.venv/bin/python scripts/test_server_register.py
"""
from __future__ import annotations

import io
import os
import shlex
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import server  # noqa: E402


def ok(stdout: str = "") -> mock.Mock:
    return mock.Mock(returncode=0, stdout=stdout, stderr="")


class Register(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.unit_dir = Path(self._tmp.name)
        self.calls: list[list[str]] = []
        self.timeouts: list = []

    def tearDown(self) -> None:
        self._tmp.cleanup()

    def run_main(self, argv, recorded=None, responder=None, platform="linux", outside=None, linger="yes"):
        """*linger* is what `loginctl show-user -p Linger` answers; None makes
        loginctl fail, as it does for a user with no session and no linger."""
        def fake_run(cmd, **kw):
            self.calls.append(list(cmd))
            self.timeouts.append(kw.get("timeout"))
            if cmd[0] == "loginctl":
                if linger is None:
                    return mock.Mock(returncode=1, stdout="", stderr="User 1000 is not logged in or lingering.\n")
                return ok(linger + "\n")
            if responder is not None:
                return responder(cmd, kw)
            if "is-enabled" in cmd:
                return ok("enabled\n")
            return ok("255\n")
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(server.user_unit, "unit_dir", return_value=self.unit_dir), \
             mock.patch.object(server.subprocess, "run", side_effect=fake_run), \
             mock.patch.object(server, "recorded_argv", return_value=recorded), \
             mock.patch.object(server.sys, "platform", platform), \
             mock.patch.object(server, "_running_outside", return_value=outside), \
             redirect_stdout(out), redirect_stderr(err):
            try:
                rc = server.main(argv)
            except SystemExit as e:
                rc = e.code
        return rc, out.getvalue(), err.getvalue()

    def unit(self, slot="harness-server") -> Path:
        return self.unit_dir / f"harness-{slot}.service"

    def directive(self, name: str, slot="harness-server") -> list[str]:
        """The argv systemd runs: its specifier (%%) and variable ($$) escapes
        undone (measured with a throwaway unit: %n became the unit's name and
        $$ a single $), then its quoting."""
        line = next(l for l in self.unit(slot).read_text().splitlines() if l.startswith(name + "="))
        return [w.replace("%%", "%").replace("$$", "$") for w in shlex.split(line[len(name) + 1:])]

    def test_the_unit_is_the_one_restart_py_looks_up(self):
        # restart.py and daemon_up find a slot's unit by cgroup_adopt's naming;
        # a unit under any other name would be invisible to `server.py update`.
        rc, _, err = self.run_main(["register", "--listen", ":8539"])
        self.assertEqual(rc, 0, err)
        self.assertTrue(self.unit().is_file())
        self.assertEqual(self.unit().name, server.cgroup_adopt.systemd_unit_name("harness-server"))

    def test_exec_start_is_server_py_up_with_the_flags_and_exec_stop_is_down(self):
        rc, _, err = self.run_main(["register", "--listen", ":8539", "--data-dir", "/srv/h d"])
        self.assertEqual(rc, 0, err)
        start, stop = self.directive("ExecStart"), self.directive("ExecStop")
        self.assertTrue(start[0].endswith("server.py"), start)
        self.assertEqual(start[1:], ["up", "--listen", ":8539", "--data-dir", "/srv/h d"])
        self.assertEqual(stop[1:], ["down"])

    def test_a_dollar_or_percent_in_a_flag_reaches_the_server_unchanged(self):
        # A secret is the likely carrier: --operator-psk 'a$${X}%n'. Unescaped,
        # systemd would expand %n to the unit name and ${X} from its environment.
        psk = "p$$s${HOME}%n%%k"
        rc, _, err = self.run_main(["register", "--operator-psk", psk])
        self.assertEqual(rc, 0, err)
        self.assertEqual(self.directive("ExecStart")[-2:], ["--operator-psk", psk])

    def test_a_tag_names_its_own_slot_and_unit(self):
        rc, _, err = self.run_main(["register", "--as", "alt", "--listen", ":8540"])
        self.assertEqual(rc, 0, err)
        self.assertEqual(self.directive("ExecStart", "harness-server-alt")[1:4], ["up", "--as", "alt"])
        self.assertEqual(self.directive("ExecStop", "harness-server-alt")[1:], ["down", "--as", "alt"])

    def test_no_flags_takes_the_flags_of_the_last_successful_start(self):
        recorded = ("harness-server", "/repo", ["--listen", ":8539", "--operator-psk-file", "/k"])
        rc, _, err = self.run_main(["register"], recorded=recorded)
        self.assertEqual(rc, 0, err)
        self.assertEqual(self.directive("ExecStart")[1:], ["up", "--listen", ":8539", "--operator-psk-file", "/k"])

    def test_no_flags_and_nothing_recorded_is_refused_before_anything_runs(self):
        rc, _, err = self.run_main(["register"], recorded=None)
        self.assertEqual(rc, 2)
        self.assertIn("server.py up", err)
        self.assertFalse(self.unit().exists())
        self.assertEqual(self.calls, [])

    def test_the_unit_file_is_private(self):
        # The flags may carry --operator-psk VALUE, which is why daemon.py
        # records them 0600; the unit holds the same flags.
        rc, _, err = self.run_main(["register", "--operator-psk", "s3cret"])
        self.assertEqual(rc, 0, err)
        self.assertEqual(self.unit().stat().st_mode & 0o777, 0o600)

    def test_an_unreachable_user_manager_writes_nothing(self):
        def resp(cmd, kw):
            if "show" in cmd:
                raise subprocess.TimeoutExpired(cmd, kw.get("timeout"))
            return ok()
        rc, _, err = self.run_main(["register", "--listen", ":8539"], responder=resp)
        self.assertNotEqual(rc, 0)
        self.assertFalse(self.unit().exists())
        self.assertIn("server.py up", err)  # what to do meanwhile names this daemon's helper
        self.assertFalse(any("enable" in c for c in self.calls))

    def test_enable_now_unless_no_start(self):
        self.run_main(["register", "--listen", ":8539"])
        self.assertIn("--now", next(c for c in self.calls if "enable" in c))
        self.calls.clear()
        self.run_main(["register", "--no-start", "--listen", ":8539"])
        self.assertNotIn("--now", next(c for c in self.calls if "enable" in c))

    def test_a_unit_left_disabled_is_reported(self):
        def resp(cmd, kw):
            return ok("disabled\n" if "is-enabled" in cmd else "255\n")
        rc, _, err = self.run_main(["register", "--listen", ":8539"], responder=resp)
        self.assertNotEqual(rc, 0)
        self.assertIn("NOT start at the next boot", err)

    def test_a_server_running_outside_the_unit_is_named(self):
        # daemon_up answers "already running" for a server started by hand, so
        # enable --now leaves it outside the unit's cgroup until a restart.
        rc, out, err = self.run_main(["register", "--listen", ":8539"], outside=4242)
        self.assertEqual(rc, 0, err)
        self.assertIn("pid=4242", out)
        self.assertIn(f"systemctl --user restart {self.unit().name}", out)
        _, out, _ = self.run_main(["register", "--listen", ":8539"], outside=None)
        self.assertNotIn("outside", out)

    def test_not_linux_is_refused(self):
        rc, _, err = self.run_main(["register", "--listen", ":8539"], platform="win32")
        self.assertEqual(rc, 2)
        self.assertEqual(self.calls, [])

    def test_unregister_stops_through_the_unit_and_removes_it(self):
        self.run_main(["register", "--listen", ":8539"])
        self.calls.clear()
        rc, _, err = self.run_main(["unregister"])
        self.assertEqual(rc, 0, err)
        self.assertIn(["systemctl", "--user", "disable", "--now", self.unit().name], self.calls)
        self.assertFalse(self.unit().exists())

    def test_unregister_no_stop_leaves_the_server_running(self):
        self.run_main(["register", "--listen", ":8539"])
        self.calls.clear()
        self.run_main(["unregister", "--no-stop"])
        self.assertIn(["systemctl", "--user", "disable", self.unit().name], self.calls)

    def test_every_systemctl_and_loginctl_call_has_a_timeout(self):
        rc, _, err = self.run_main(["register", "--listen", ":8539"])
        self.assertEqual(rc, 0, err)
        self.assertTrue(any(c[0] == "loginctl" for c in self.calls), self.calls)
        self.assertTrue(self.timeouts and all(self.timeouts), list(zip(self.calls, self.timeouts)))

    # Without linger the user manager starts at a login and stops at the last
    # logout, taking the unit with it: a server registered over ssh would stop
    # (ExecStop = server.py down) when that ssh session ends, which a server
    # started by `up` survives. So register refuses until linger is on.
    def test_no_linger_refuses_and_writes_nothing(self):
        rc, _, err = self.run_main(["register", "--listen", ":8539"], linger="no")
        self.assertEqual(rc, 2)
        self.assertIn("loginctl enable-linger", err)
        self.assertFalse(self.unit().exists())
        self.assertFalse(any("enable" in c for c in self.calls if c[0] == "systemctl"))

    def test_linger_that_cannot_be_read_counts_as_off(self):
        rc, _, err = self.run_main(["register", "--listen", ":8539"], linger=None)
        self.assertEqual(rc, 2)
        self.assertFalse(self.unit().exists())

    def test_no_linger_with_no_start_registers_and_warns(self):
        rc, out, err = self.run_main(["register", "--no-start", "--listen", ":8539"], linger="no")
        self.assertEqual(rc, 0, err)
        self.assertTrue(self.unit().is_file())
        self.assertNotIn("--now", next(c for c in self.calls if "enable" in c))
        self.assertIn("loginctl enable-linger", err)

    def test_linger_on_says_nothing_about_it(self):
        rc, out, err = self.run_main(["register", "--listen", ":8539"], linger="yes")
        self.assertEqual(rc, 0, err)
        self.assertNotIn("linger", out + err)


if __name__ == "__main__":
    unittest.main()
