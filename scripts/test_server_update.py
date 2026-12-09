#!/usr/bin/env python3
"""Unit tests for `scripts/server.py update`: what a pull's changed paths make it
do, and the order and stopping of its steps. Running it for real pulls,
rebuilds and restarts a server.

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

MOD = "example.test/h"
SERVER = {MOD + "/server", MOD + "/runner/protocol"}
RUNNER = {MOD + "/runner", MOD + "/runner/protocol"}
WASM = {MOD + "/cmd/harness-webui-wasm", MOD + "/cli"}


def plan(paths):
    return server.update_plan(paths, MOD, SERVER, RUNNER, WASM)


class UpdatePlan(unittest.TestCase):
    def test_a_server_package_builds_and_restarts(self):
        p = plan(["server/task_handler.go"])
        self.assertTrue(p.build and p.restart)

    def test_a_shared_package_restarts_the_server_and_notes_the_runner(self):
        p = plan(["runner/protocol/message.go"])
        self.assertTrue(p.restart)
        self.assertTrue(any(n.startswith("NOT done: restart the runner") for n in p.notes), p.notes)

    def test_webui_only_builds_without_a_restart(self):
        p = plan(["webui/static/next/tasks/list.js"])
        self.assertTrue(p.build)
        self.assertFalse(p.restart)
        self.assertTrue(any("reload the WebUI" in n for n in p.notes), p.notes)

    def test_a_package_only_the_wasm_builds_is_not_a_restart(self):
        p = plan(["cli/restore.go"])
        self.assertFalse(p.restart)

    def test_a_runner_only_change_is_noted_and_not_acted_on(self):
        p = plan(["runner/session.go"])
        self.assertTrue(p.build)
        self.assertFalse(p.restart)
        self.assertTrue(p.notes and p.notes[0].startswith("NOT done: restart the runner"), p.notes)

    def test_nothing_changed_builds_nothing(self):
        p = plan([])
        self.assertFalse(p.build or p.restart)


class UpdateRuns(unittest.TestCase):
    def run_update(self, argv, changed, build_fails=False, go_deps=None):
        ran = []
        heads = iter(["a" * 40, "b" * 40 if changed else "a" * 40])

        def fake_run(cmd, cwd=None, **kw):
            ran.append(cmd)
            if cmd[:2] == ["git", "-C"]:
                if "rev-parse" in cmd:
                    return mock.Mock(returncode=0, stdout=next(heads) + "\n", stderr="")
                if "diff" in cmd:
                    return mock.Mock(returncode=0, stdout="\n".join(changed) + "\n", stderr="")
            return mock.Mock(returncode=1 if (build_fails and cmd[0] == "make") else 0, stdout="", stderr="")

        deps = go_deps or (lambda root, cmd, env=None: {"harness-server": SERVER, "agent-runner": RUNNER}.get(cmd, WASM))
        with mock.patch.object(server.subprocess, "run", fake_run), \
                mock.patch.object(server.land, "go_deps", deps), \
                mock.patch.object(server, "_module", lambda: MOD):
            rc = server.main(argv)
        return rc, [" ".join(map(str, c)) for c in ran if c[0] != "git" or c[1] != "-C"]

    def test_a_server_change_pulls_builds_then_restarts(self):
        rc, ran = self.run_update(["update"], ["server/x.go"])
        self.assertEqual(rc, 0)
        self.assertEqual([r.split()[0] + " " + r.split()[1] for r in ran][:2], ["git pull", "make build"])
        self.assertTrue(ran[2].endswith("restart.py harness-server"), ran)

    def test_a_webui_change_builds_and_leaves_the_server(self):
        rc, ran = self.run_update(["update"], ["webui/static/next/index.html"])
        self.assertEqual(rc, 0)
        self.assertEqual(len(ran), 2, ran)
        self.assertTrue(ran[1].startswith("make build"))

    def test_nothing_pulled_does_nothing_but_pull(self):
        rc, ran = self.run_update(["update"], [])
        self.assertEqual(rc, 0)
        self.assertEqual(len(ran), 1, ran)

    def test_restart_flag_restarts_even_when_nothing_changed(self):
        rc, ran = self.run_update(["update", "--restart", "--no-build"], [])
        self.assertEqual(rc, 0)
        self.assertTrue(ran[-1].endswith("restart.py harness-server"), ran)

    def test_force_builds_and_restarts_when_nothing_was_pulled(self):
        # The operator pulled by hand first: the pull is a no-op, yet the
        # running server is older than HEAD.
        rc, ran = self.run_update(["update", "--force"], [])
        self.assertEqual(rc, 0)
        self.assertEqual([r.split()[0] + " " + r.split()[1] for r in ran][:2], ["git pull", "make build"])
        self.assertTrue(ran[-1].endswith("restart.py harness-server"), ran)

    def test_force_with_no_build_only_restarts(self):
        rc, ran = self.run_update(["update", "--force", "--no-build"], [])
        self.assertEqual(rc, 0)
        self.assertFalse(any(r.startswith("make build") for r in ran), ran)
        self.assertTrue(ran[-1].endswith("restart.py harness-server"), ran)

    def test_a_failed_build_does_not_restart(self):
        rc, ran = self.run_update(["update"], ["server/x.go"], build_fails=True)
        self.assertEqual(rc, 1)
        self.assertFalse(any("restart.py" in r for r in ran), ran)

    def test_no_pull_builds_and_restarts(self):
        ran = []
        with mock.patch.object(server.subprocess, "run", lambda c, cwd=None, **k: ran.append(c) or mock.Mock(returncode=0)):
            self.assertEqual(server.main(["update", "--as", "alt", "--no-pull"]), 0)
        self.assertEqual(ran[0], ["make", "build"])
        self.assertEqual(ran[1][2:], ["harness-server-alt"])

    def test_an_unknown_argument_is_refused(self):
        with mock.patch.object(server.subprocess, "run") as run, self.assertRaises(SystemExit):
            server.main(["update", "--bogus"])
        run.assert_not_called()


if __name__ == "__main__":
    unittest.main()
