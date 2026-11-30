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
import sys
import unittest
from contextlib import redirect_stdout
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
