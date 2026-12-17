#!/usr/bin/env python3
"""Unit tests for scripts/local-harness.py and the task_env module it shares
with dummy-harness / netem-lab / daemon.

Standing a pair up is a manual check; these cover the pure parts whose
failures are silent — a slot name that drifts from server.py / runner.py's
makes `server.sh down --as local` miss the daemon, and a flag read differently
from Go's makes `env` point at a port the server is not on.

Run directly::

    python3 scripts/test_local_harness.py
"""

from __future__ import annotations

import importlib.util
import io
import os
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

_HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(_HERE))


def _load(name: str, file: str):
    spec = importlib.util.spec_from_file_location(name, _HERE / file)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


local_harness = _load("local_harness", "local-harness.py")
server_py = _load("server_py", "server.py")
runner_py = _load("runner_py", "runner.py")
import task_env  # noqa: E402


class SlotNameTest(unittest.TestCase):
    def test_slots_match_server_and_runner_as_tag(self) -> None:
        server_slot, runner_slot = local_harness.slots("local")
        self.assertEqual(server_slot, server_py._parse_tag(["--as", "local"])[0])
        self.assertEqual(runner_slot, runner_py._parse_tag(["--as", "local"])[0])


class FlagValueTest(unittest.TestCase):
    def test_last_occurrence_wins_in_both_spellings(self) -> None:
        args = ["--listen", "127.0.0.1:8539", "--data-dir", "/d", "--listen=:9000"]
        self.assertEqual(local_harness.flag_value(args, "listen"), ":9000")
        self.assertEqual(local_harness.flag_value(args, "data-dir"), "/d")
        self.assertIsNone(local_harness.flag_value(args, "udp-listen"))

    def test_a_bind_address_still_dials_loopback(self) -> None:
        port = local_harness.listen_port(":9000")
        self.assertEqual(local_harness.cid_for(port), "ws:127.0.0.1:9000-*")


class EnvOutputTest(unittest.TestCase):
    def test_unsets_the_live_identity_before_exporting_the_local_one(self) -> None:
        with mock.patch.object(local_harness, "recorded_server",
                               return_value=(9000, Path("/data dir"))):
            buf = io.StringIO()
            with redirect_stdout(buf):
                local_harness.cmd_env("local")
        lines = buf.getvalue().splitlines()
        self.assertEqual(lines[0], task_env.unset_line())
        for name in ("HARNESS_AUTH_TICKET", "HARNESS_SERVER_PUBKEY",
                     "HARNESS_OPERATOR_PSK", "HARNESS_CREDENTIAL_FILE"):
            self.assertIn(name, lines[0].split())
        self.assertIn("export HARNESS_SERVER_CID='ws:127.0.0.1:9000-*'", lines)
        self.assertIn("export HARNESS_SERVER_PUBKEY_FILE='/data dir/server-key.pub'", lines)


def fake_writer(calls: list[list[str]]):
    """A stand-in for `agent-runner --write-roots-file`: records its argv and
    writes the flags it was given (not the output path), refusing a path that
    exists like the real one."""
    def run(argv, **_kw):
        calls.append(argv)
        out = Path(local_harness.flag_value(argv, "write-roots-file"))
        if out.exists():
            return subprocess.CompletedProcess(argv, 1, "", "already exists")
        out.write_text(" ".join(argv[1:-2]))
        return subprocess.CompletedProcess(argv, 0, "", "")
    return run


class RootsFileTest(unittest.TestCase):
    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.file = Path(tmp.name) / "data" / "roots.json"
        self.calls: list[list[str]] = []
        patcher = mock.patch.object(local_harness.subprocess, "run", fake_writer(self.calls))
        patcher.start()
        self.addCleanup(patcher.stop)

    def settle(self, *, rewrite=False, given=(), mode=(), roots="/r1,/r2"):
        with redirect_stdout(io.StringIO()):
            local_harness.settle_roots_file(self.file, roots, 4, list(mode),
                                            rewrite=rewrite, given=list(given))

    def names(self) -> list[str]:
        return sorted(p.name for p in self.file.parent.iterdir())

    def test_first_up_writes_it_from_the_flags_through_the_runner(self) -> None:
        self.settle(mode=["--no-worktree"])
        self.assertEqual(len(self.calls), 1)
        argv = self.calls[0]
        self.assertEqual(argv[0], str(local_harness.daemon.bin_path("agent-runner")))
        self.assertEqual(local_harness.flag_value(argv, "roots"), "/r1,/r2")
        self.assertEqual(local_harness.flag_value(argv, "max-tasks"), "4")
        self.assertIn("--no-worktree", argv)
        self.assertTrue(self.file.is_file())
        self.assertEqual(self.names(), ["roots.json"])

    def test_a_later_up_keeps_the_edited_file(self) -> None:
        self.file.parent.mkdir(parents=True)
        self.file.write_text("edited")
        self.settle()
        self.assertEqual(self.calls, [])
        self.assertEqual(self.file.read_text(), "edited")

    def test_a_flag_the_kept_file_would_ignore_is_refused(self) -> None:
        self.file.parent.mkdir(parents=True)
        self.file.write_text("edited")
        with self.assertRaises(SystemExit) as cm, redirect_stderr(io.StringIO()) as err:
            self.settle(given=["--roots"])
        self.assertEqual(cm.exception.code, 2)
        self.assertIn("--rewrite-roots", err.getvalue())
        self.assertEqual(self.file.read_text(), "edited")
        self.assertEqual(self.names(), ["roots.json"])

    def test_flags_that_say_what_the_file_says_pass(self) -> None:
        # The retry of a first `up` that failed after writing the file.
        self.settle(given=["--roots"])
        before = self.file.read_bytes()
        self.settle(given=["--roots"])
        self.assertEqual(self.file.read_bytes(), before)
        self.assertEqual(self.names(), ["roots.json"])
        with self.assertRaises(SystemExit), redirect_stderr(io.StringIO()):
            self.settle(given=["--roots"], roots="/other")

    def test_rewrite_replaces_the_file_from_the_flags(self) -> None:
        self.file.parent.mkdir(parents=True)
        self.file.write_text("edited")
        self.settle(rewrite=True, given=["--roots"])
        self.assertEqual(len(self.calls), 1)
        self.assertIn("--roots /r1,/r2", self.file.read_text())
        self.assertEqual(self.names(), ["roots.json"])

    def test_a_failed_write_keeps_the_old_file_and_stops(self) -> None:
        self.file.parent.mkdir(parents=True)
        self.file.write_text("edited")
        failing = lambda argv, **kw: subprocess.CompletedProcess(argv, 1, "", "bad root")
        with mock.patch.object(local_harness.subprocess, "run", failing), \
                self.assertRaises(SystemExit), redirect_stderr(io.StringIO()) as err:
            self.settle(rewrite=True)
        self.assertIn("bad root", err.getvalue())
        self.assertEqual(self.file.read_text(), "edited")
        self.assertEqual(self.names(), ["roots.json"])


class RunnerArgvTest(unittest.TestCase):
    def test_the_runner_reads_the_file_and_nothing_it_would_contradict(self) -> None:
        mode, rest = local_harness.split_runner_extra(
            ["--no-worktree", "--agent-bin", "x", "-force-inject-harness-settings"])
        self.assertEqual(mode, ["--no-worktree", "-force-inject-harness-settings"])
        argv = local_harness.runner_argv("ws:127.0.0.1:9000-*", Path("/d/server-key.pub"),
                                         Path("/d/roots.json"), rest)
        self.assertEqual(local_harness.flag_value(argv, "roots-file"), "/d/roots.json")
        for name in ("roots", "no-worktree", "force-inject-harness-settings"):
            self.assertFalse(local_harness.has_flag(argv, name), name)
        # Only the fallback for a file without max_tasks: never the runner's 1.
        self.assertEqual(local_harness.flag_value(argv, "max-tasks"), "4")
        self.assertEqual(argv[-2:], ["--agent-bin", "x"])

    def test_extra_runner_flags_that_the_file_owns_are_refused(self) -> None:
        for extra in (["--roots", "/x"], ["-roots", "/x"], ["--max-tasks=2"],
                      ["-max-tasks", "2"], ["--roots-file", "/f"], ["--write-roots-file", "/f"]):
            with self.subTest(extra=extra), self.assertRaises(SystemExit) as cm, \
                    redirect_stderr(io.StringIO()):
                local_harness.split_runner_extra(extra)
            self.assertEqual(cm.exception.code, 2)

    def test_restart_replays_a_dead_runner_from_its_record(self) -> None:
        # restart.py's path for a slot that is not running: the recorded argv,
        # as daemon_up wrote it, is what comes back.
        import restart
        argv = local_harness.runner_argv("ws:127.0.0.1:9000-*", Path("/d/server-key.pub"),
                                         Path("/d/roots.json"), ["--agent-bin", "x"])
        with mock.patch.object(restart._daemon, "recorded_argv",
                               return_value=("agent-runner", "/cwd", argv)), \
                mock.patch.object(restart, "_live_pid", return_value=None), \
                redirect_stdout(io.StringIO()):
            self.assertEqual(restart._resolve_state("agent-runner-x"),
                             ("agent-runner", argv, "/cwd"))


class MainTest(unittest.TestCase):
    def up(self, *argv: str) -> dict:
        with mock.patch.dict(os.environ, {}), \
                mock.patch.object(local_harness, "cmd_up", return_value=0) as cmd_up:
            local_harness.main(["up", *argv])
        args, kw = cmd_up.call_args
        return {"roots": args[3], "max_tasks": args[5], **kw}

    def test_a_plain_up_names_no_roots_flag(self) -> None:
        got = self.up()
        self.assertEqual(got["given"], [])
        self.assertEqual(got["roots"], str(local_harness.REPO_ROOT))
        self.assertEqual(got["max_tasks"], local_harness.DEFAULT_MAX_TASKS)
        self.assertFalse(got["rewrite_roots"])

    def test_given_flags_are_named(self) -> None:
        got = self.up("--roots", "/x", "--max-tasks", "2", "--rewrite-roots")
        self.assertEqual(got["given"], ["--roots", "--max-tasks"])
        self.assertEqual((got["roots"], got["max_tasks"]), ("/x", 2))
        self.assertTrue(got["rewrite_roots"])


class TaskEnvTest(unittest.TestCase):
    def test_scrub_drops_both_families_and_keeps_config(self) -> None:
        env = {"HARNESS_SERVER_PUBKEY": "live", "HARNESS_AUTH_TICKET": "t",
               "CLAUDE_CODE_CHILD_SESSION": "1", "CLAUDECODE": "1",
               "CLAUDE_CONFIG_DIR": "/cfg", "PATH": "/bin"}
        task_env.scrub_task_env(env)
        self.assertEqual(env, {"CLAUDE_CONFIG_DIR": "/cfg", "PATH": "/bin"})

    def test_daemon_keeps_harness_vars_for_the_real_fleet(self) -> None:
        import daemon
        with mock.patch.dict(os.environ, {"HARNESS_SERVER_CID": "x", "CLAUDECODE": "1"}):
            env = daemon._clean_child_env()
        self.assertEqual(env.get("HARNESS_SERVER_CID"), "x")
        self.assertNotIn("CLAUDECODE", env)


if __name__ == "__main__":
    unittest.main()
