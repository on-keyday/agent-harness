#!/usr/bin/env python3
"""Tests for scripts/procutil.py against real processes, on Linux and Windows.

Every case starts its own python children; nothing else on the machine is
inspected or signalled.

Run directly::

    python3 scripts/test_procutil.py
"""
from __future__ import annotations

import os
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import daemon  # noqa: E402
import procutil  # noqa: E402

WINDOWS = os.name == "nt"
LINUX = sys.platform.startswith("linux")
SLEEP = "import time; time.sleep(60)"


def _same_file(a: str, b: str) -> bool:
    return os.path.normcase(os.path.realpath(a)) == os.path.normcase(os.path.realpath(b))


class ProcutilTest(unittest.TestCase):
    def spawn(self, *args: str, **kw) -> subprocess.Popen:
        p = subprocess.Popen([sys.executable, *args], **kw)
        self.addCleanup(self._reap, p)
        return p

    @staticmethod
    def _reap(p: subprocess.Popen) -> None:
        if p.poll() is None:
            p.kill()
        p.wait()

    def test_pid_exists(self) -> None:
        self.assertTrue(procutil.pid_exists(os.getpid()))
        self.assertFalse(procutil.pid_exists(0))
        self.assertFalse(procutil.pid_exists(-1))
        p = self.spawn("-c", "pass")
        p.wait()
        self.assertFalse(procutil.pid_exists(p.pid))
        with self.assertRaises(procutil.NoSuchProcess):
            procutil.Process(p.pid)

    def test_exe_name_cmdline_parents(self) -> None:
        args = ["-c", SLEEP, "two words", 'a"quote', "back\\slash\\", ""]
        p = self.spawn(*args)
        proc = procutil.Process(p.pid)
        self.assertTrue(_same_file(proc.exe(), sys.executable), proc.exe())
        # Popen returns during the child's exec, and until that is over Linux
        # reads its cmdline as this process's own, or as empty.
        deadline = time.monotonic() + 10
        while proc.cmdline()[1:] != args and time.monotonic() < deadline:
            time.sleep(0.01)
        self.assertEqual(proc.cmdline()[1:], args)
        if WINDOWS:
            self.assertEqual(proc.name(), os.path.basename(proc.exe()))
        else:
            self.assertEqual(proc.name(), os.path.basename(sys.executable)[:15])
        self.assertEqual(proc.ppid(), os.getpid())
        self.assertEqual(proc.parents()[0].pid, os.getpid())
        self.assertTrue(proc.is_running())
        # daemon.verify_owner is what down/restart decide on.
        base = os.path.basename(proc.exe())
        self.assertTrue(daemon.verify_owner(p.pid, base[:-4] if WINDOWS else base))
        self.assertFalse(daemon.verify_owner(p.pid, "agent-runner"))

    def test_cwd(self) -> None:
        with tempfile.TemporaryDirectory() as d:
            p = self.spawn("-c", SLEEP, cwd=d)
            proc = procutil.Process(p.pid)
            if LINUX:
                self.assertTrue(_same_file(proc.cwd(), d))
            else:
                with self.assertRaises(procutil.AccessDenied):
                    proc.cwd()
            p.kill()
            p.wait()

    def test_wait_returns_exit_code(self) -> None:
        p = self.spawn("-c", "import sys; sys.exit(3)")
        self.assertEqual(procutil.Process(p.pid).wait(timeout=30), 3)

    def test_wait_times_out_then_terminate_ends_it(self) -> None:
        p = self.spawn("-c", SLEEP)
        proc = procutil.Process(p.pid)
        t0 = time.monotonic()
        with self.assertRaises(procutil.TimeoutExpired):
            proc.wait(timeout=0.3)
        self.assertGreaterEqual(time.monotonic() - t0, 0.25)
        proc.terminate()
        proc.wait(timeout=10)
        self.assertFalse(proc.is_running())
        self.assertFalse(procutil.pid_exists(p.pid))
        with self.assertRaises(procutil.NoSuchProcess):
            proc.terminate()

    def test_kill(self) -> None:
        p = self.spawn("-c", SLEEP)
        proc = procutil.Process(p.pid)
        proc.kill()
        proc.wait(timeout=10)
        self.assertFalse(proc.is_running())

    def test_wait_for_a_process_that_is_not_our_child(self) -> None:
        # The child starts a grandchild and exits, so the grandchild is not
        # ours: on POSIX waitpid refuses it and wait() has to poll. The
        # grandchild must not hold run()'s pipes, or run() returns only after
        # it has exited.
        code = ("import subprocess, sys;"
                "p = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(1.5)'],"
                " stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL);"
                "print(p.pid)")
        out = subprocess.run([sys.executable, "-c", code], capture_output=True, text=True,
                             check=True).stdout
        gpid = int(out.strip())
        proc = procutil.Process(gpid)
        with self.assertRaises(procutil.TimeoutExpired):
            proc.wait(timeout=0.1)
        rc = proc.wait(timeout=30)
        if not WINDOWS:
            self.assertIsNone(rc)
        self.assertFalse(procutil.pid_exists(gpid))

    def test_reused_pid_is_not_signalled(self) -> None:
        p = self.spawn("-c", SLEEP)
        proc = procutil.Process(p.pid)
        proc._start = "a different process"  # what a reused pid looks like
        self.assertFalse(proc.is_running())
        with self.assertRaises(procutil.NoSuchProcess):
            proc.terminate()
        with self.assertRaises(procutil.NoSuchProcess):
            proc.kill()
        time.sleep(0.2)
        self.assertIsNone(p.poll(), "the process behind the pid was signalled")

    @unittest.skipUnless(LINUX, "zombies are a POSIX state; read from /proc")
    def test_zombie_does_not_exist(self) -> None:
        p = self.spawn("-c", "pass")
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            stat = Path(f"/proc/{p.pid}/stat").read_bytes()
            if stat[stat.rindex(b")") + 2:].startswith(b"Z"):
                break
            time.sleep(0.01)
        else:
            self.fail("child never became a zombie")
        self.assertFalse(procutil.pid_exists(p.pid))
        with self.assertRaises(procutil.NoSuchProcess):
            procutil.Process(p.pid)

    @unittest.skipUnless(LINUX, "a crashed daemon stays a zombie only under its POSIX parent")
    def test_daemon_up_notices_an_immediate_crash(self) -> None:
        # The spawned daemon is this process's unreaped child when daemon_up
        # checks on it. psutil counted that zombie as alive.
        with tempfile.TemporaryDirectory() as d:
            saved = daemon.RUN_DIR, daemon.BIN_DIR
            self.addCleanup(lambda: (setattr(daemon, "RUN_DIR", saved[0]),
                                     setattr(daemon, "BIN_DIR", saved[1])))
            daemon.RUN_DIR = Path(d) / ".run"
            daemon.BIN_DIR = Path(d)
            crash = Path(d) / "crasher"
            crash.write_text("#!/bin/sh\nexit 1\n")
            crash.chmod(0o755)
            orig = daemon.adopt_into_unit_cgroup, daemon.stale_bin_warning
            daemon.adopt_into_unit_cgroup = lambda pid, slot: None
            daemon.stale_bin_warning = lambda head="": None
            self.addCleanup(lambda: (setattr(daemon, "adopt_into_unit_cgroup", orig[0]),
                                     setattr(daemon, "stale_bin_warning", orig[1])))
            with open(os.devnull, "w") as null:
                saved_err, sys.stderr = sys.stderr, null
                try:
                    with self.assertRaises(RuntimeError):
                        daemon.daemon_up("crasher", "crasher")
                finally:
                    sys.stderr = saved_err


if __name__ == "__main__":
    unittest.main()
