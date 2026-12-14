#!/usr/bin/env python3
"""Tests for scripts/land.py against throwaway git repositories (no network)."""
from __future__ import annotations

import io
import os
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import land  # noqa: E402

GIT_ID = ["-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "init.defaultBranch=main"]


def g(cwd: Path, *args: str) -> str:
    return subprocess.run(["git", *GIT_ID, "-C", str(cwd), *args], check=True,
                          capture_output=True, text=True).stdout.strip()


def commit(cwd: Path, rel: str, text: str) -> str:
    p = cwd / rel
    p.parent.mkdir(parents=True, exist_ok=True)
    p.write_text(text)
    g(cwd, "add", rel)
    g(cwd, "commit", "-q", "-m", f"change {rel}")
    return g(cwd, "rev-parse", "HEAD")


class LandTest(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        t = Path(self._tmp.name)
        self.origin, self.main, self.wt = t / "origin.git", t / "main", t / "wt"
        subprocess.run(["git", *GIT_ID, "init", "-q", "--bare", str(self.origin)], check=True)
        subprocess.run(["git", *GIT_ID, "clone", "-q", str(self.origin), str(self.main)],
                       check=True, capture_output=True)
        g(self.main, "checkout", "-q", "-b", "main")
        commit(self.main, "go.mod", "module example.com/m\n")
        g(self.main, "push", "-q", "origin", "main")
        g(self.main, "worktree", "add", "-q", "-b", "harness/x", str(self.wt))
        self.head = commit(self.wt, "server/a.go", "package server\n")
        self.env = mock.patch.dict(os.environ, {"LAND_SKEW_CMD": "true", "LAND_IDENT_CMD": "true",
                                                "LAND_HOMEDIRS_CMD": "true",
                                                "LAND_WASM_CMD": "true",
                                                "LAND_WHOAMI_CMD": "false",
                                                "LAND_RUNNERS_CMD": "false",
                                                "LAND_BINCMP": "off",
                                                "LAND_BUILD_CMD": "sh -c 'touch built'"})
        self.env.start()

    def tearDown(self) -> None:
        self.env.stop()
        self._tmp.cleanup()

    def run_land(self) -> tuple[int, str, str]:
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err), mock.patch.object(land.Path, "cwd", return_value=self.wt):
            rc = land.cli([])
        return rc, out.getvalue(), err.getvalue()

    def origin_main(self) -> str:
        return g(self.origin, "rev-parse", "main")

    def test_lands_fast_forwards_the_main_checkout_and_builds_there(self) -> None:
        deps = {"harness-server": {"example.com/m/server"}, "agent-runner": set(), "harness-webui-wasm": set()}
        with mock.patch.object(land, "go_deps", side_effect=lambda root, cmd, env=None: deps[cmd]):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        self.assertEqual(self.origin_main(), self.head)
        self.assertEqual(g(self.main, "rev-parse", "HEAD"), self.head)
        self.assertTrue((self.main / "built").exists(), "make build did not run in the main checkout")
        self.assertIn("restart the server", out)

    def test_refuses_when_origin_moved_on(self) -> None:
        g(self.main, "checkout", "-q", "-b", "elsewhere")
        other = commit(self.main, "other", "y\n")
        g(self.main, "push", "-q", "origin", "elsewhere:main")
        g(self.main, "checkout", "-q", "main")
        rc, _, err = self.run_land()
        self.assertEqual(rc, 1)
        self.assertIn("rebase onto origin/main", err)
        self.assertEqual(self.origin_main(), other)

    def test_a_failed_skew_check_pushes_nothing(self) -> None:
        before = self.origin_main()
        with mock.patch.dict(os.environ, {"LAND_SKEW_CMD": "false"}):
            rc, _, err = self.run_land()
        self.assertEqual(rc, 1)
        self.assertIn("wire skew check failed", err)
        self.assertEqual(self.origin_main(), before)
        self.assertFalse((self.main / "built").exists())

    def test_a_local_identifier_pushes_nothing(self) -> None:
        before = self.origin_main()
        with mock.patch.dict(os.environ, {"LAND_IDENT_CMD": "false"}):
            rc, _, err = self.run_land()
        self.assertEqual(rc, 1)
        self.assertIn("local identifier check failed", err)
        self.assertEqual(self.origin_main(), before)

    def test_a_failed_home_directory_check_pushes_nothing(self) -> None:
        # make test reads the tree as committed; a file new in the landing
        # commit was untracked when the lander ran it.
        before = self.origin_main()
        with mock.patch.dict(os.environ, {"LAND_HOMEDIRS_CMD": "false"}):
            rc, _, err = self.run_land()
        self.assertEqual(rc, 1)
        self.assertIn("home directory check failed", err)
        self.assertEqual(self.origin_main(), before)

    def test_a_failed_wasm_check_pushes_nothing(self) -> None:
        before = self.origin_main()
        with mock.patch.dict(os.environ, {"LAND_WASM_CMD": "false"}):
            rc, _, err = self.run_land()
        self.assertEqual(rc, 1)
        self.assertIn("wasm check failed", err)
        self.assertEqual(self.origin_main(), before)
        self.assertFalse((self.main / "built").exists())

    def test_refuses_when_the_main_checkout_is_not_on_main(self) -> None:
        g(self.main, "checkout", "-q", "-b", "side")
        before = self.origin_main()
        rc, _, err = self.run_land()
        self.assertEqual(rc, 1)
        self.assertIn("not main", err)
        self.assertEqual(self.origin_main(), before)


    def test_a_gate_change_prints_the_notice(self) -> None:
        commit(self.wt, "server/gate/x.go", "package gate\n")
        with mock.patch.object(land, "go_deps", return_value=set()):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        lines = out.splitlines()
        first = ("land: authorization boundary changed (server/gate/, server/gate_facts.go) -- "
                 "copy this block verbatim into your reply to the operator:")
        self.assertIn(first, lines)
        block = "\n".join(lines[lines.index(first):])
        self.assertIn("server/gate/x.go", block)
        self.assertIn("change server/gate/x.go", block)  # the commit's subject

    def test_a_gate_facts_change_prints_the_notice(self) -> None:
        commit(self.wt, "server/gate_facts.go", "package server\n")
        with mock.patch.object(land, "go_deps", return_value=set()):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        self.assertIn("authorization boundary changed", out)
        self.assertIn("server/gate_facts.go", out.split("authorization boundary changed", 1)[1])

    def test_no_gate_change_prints_nothing(self) -> None:
        with mock.patch.object(land, "go_deps", return_value=set()):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        self.assertNotIn("authorization boundary", out)

    # --- the running server's revision, asked of harness-cli whoami ---------

    def server_says(self, rev: str, dirty: bool = False) -> "mock._patch_dict":
        script = Path(self._tmp.name) / "whoami.sh"
        script.write_text("#!/bin/sh\necho '{\"server_revision\":\"%s\",\"server_dirty\":%s}'\n"
                          % (rev, "true" if dirty else "false"))
        script.chmod(0o755)
        return mock.patch.dict(os.environ, {"LAND_WHOAMI_CMD": str(script)})

    def land_with_server(self, rev: str, dirty: bool = False) -> str:
        deps = {"harness-server": {"example.com/m/server"}, "agent-runner": set(), "harness-webui-wasm": set()}
        with self.server_says(rev, dirty), mock.patch.object(land, "go_deps", side_effect=lambda r, c, e=None: deps[c]):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        return "\n".join(l for l in out.splitlines() if "running server" in l)

    def test_a_failed_query_is_not_checked_never_a_verdict(self) -> None:
        # setUp's LAND_WHOAMI_CMD is `false`: the query fails.
        with mock.patch.object(land, "go_deps", return_value=set()):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        self.assertIn("running server: not checked (harness-cli whoami:", out)
        self.assertNotIn("restart it", out.split("running server", 1)[1])

    def test_a_server_at_the_landed_head_says_so(self) -> None:
        self.assertIn("this landing", self.land_with_server(self.head))

    def test_a_server_behind_by_a_server_package_must_restart(self) -> None:
        base = g(self.main, "rev-parse", "HEAD")
        line = self.land_with_server(base)
        self.assertIn("1 commit(s) behind: restart it to run this landing", line)
        self.assertIn(base[:12], line)

    def test_a_server_behind_only_by_docs_needs_no_restart(self) -> None:
        # The server runs self.head; the landed head adds a docs file only.
        head2 = commit(self.wt, "docs/x.md", "x\n")
        line = self.land_with_server(self.head)
        self.assertIn("no package it builds changed since", line)
        self.assertEqual(g(self.origin, "rev-parse", "main"), head2)

    def test_a_server_past_the_landed_head_already_contains_it(self) -> None:
        # A commit above self.head exists in the repository, but HEAD stays at
        # self.head: that is the landing, and the server runs a later build.
        later = commit(self.wt, "docs/y.md", "y\n")
        g(self.wt, "reset", "-q", "--hard", self.head)
        self.assertIn("already contains this landing", self.land_with_server(later))

    def test_an_unstamped_dirty_or_foreign_revision_is_named_not_judged(self) -> None:
        self.assertIn("build revision unknown", self.land_with_server(""))

    def test_a_dirty_build_is_marked(self) -> None:
        self.assertIn("(dirty build)", self.land_with_server(self.head, dirty=True))


    def runners_say(self, runners: list) -> "mock._patch_dict":
        import json
        script = Path(self._tmp.name) / "runners.sh"
        script.write_text("#!/bin/sh\ncat <<'EOF'\n%s\nEOF\n" % json.dumps({"runners": runners}))
        script.chmod(0o755)
        return mock.patch.dict(os.environ, {"LAND_RUNNERS_CMD": str(script)})

    def land_with_runners(self, runners: list) -> str:
        deps = {"harness-server": set(), "agent-runner": {"example.com/m/server"}, "harness-webui-wasm": set()}
        with self.runners_say(runners), mock.patch.object(land, "go_deps", side_effect=lambda r, c, e=None: deps[c]):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        return "\n".join(l for l in out.splitlines() if "running runner" in l)

    def test_each_runner_is_judged_by_the_packages_the_runner_builds(self) -> None:
        base = g(self.main, "rev-parse", "HEAD")
        out = self.land_with_runners([
            {"hostname": "a", "build_revision": self.head, "build_reported": True},
            {"hostname": "b", "build_revision": base, "build_reported": True},
            {"hostname": "c", "build_revision": "", "build_reported": False}])
        self.assertIn("runner a: " + self.head[:12] + ", this landing", out)
        self.assertIn("runner b: " + base[:12] + ", 1 commit(s) behind: restart it", out)
        self.assertIn("runner c: does not report a build", out)

    def test_a_runner_behind_only_by_a_package_it_does_not_build_needs_no_restart(self) -> None:
        # the runner builds only example.com/m/server here; docs change nothing for it
        head2 = commit(self.wt, "docs/z.md", "z\n")
        out = self.land_with_runners([{"hostname": "a", "build_revision": self.head, "build_reported": True}])
        self.assertIn("no package it builds changed since", out)
        self.assertEqual(g(self.origin, "rev-parse", "main"), head2)

    def test_no_runner_listed_is_a_gap_not_none(self) -> None:
        out = self.land_with_runners([])
        self.assertIn("not checked (no runner listed (runner_view is needed", out)

    def test_a_failed_runner_query_is_not_checked(self) -> None:
        with mock.patch.object(land, "go_deps", return_value=set()):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        self.assertIn("running runners: not checked (harness-cli ls:", out)


    # --- binary comparison -------------------------------------------------

    def land_comparing(self, hashes: dict, rev: str, goos: str = "") -> str:
        """Land with the server reporting `rev`; build_hash answers from `hashes[rev or 'head']`."""
        def fake(root, r, cmd, g):
            if r == self.head_for_fake:
                return hashes["head"]
            return hashes["old"]
        deps = {"harness-server": {"example.com/m/server"}, "agent-runner": set(), "harness-webui-wasm": set()}
        self.head_for_fake = g(self.wt, "rev-parse", "HEAD")
        with self.server_says(rev), mock.patch.dict(os.environ, {"LAND_BINCMP": ""}), \
                mock.patch.object(land, "build_hash", side_effect=fake), \
                mock.patch.object(land, "go_deps", side_effect=lambda r, c, e=None: deps[c]):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        return "\n".join(l for l in out.splitlines() if "running server" in l)

    def test_identical_binaries_say_a_restart_changes_nothing_even_when_a_package_changed(self) -> None:
        base = g(self.main, "rev-parse", "HEAD")
        line = self.land_comparing({"old": "aa", "head": "aa"}, base)
        self.assertIn("IDENTICAL", line)
        self.assertNotIn("restart it", line)

    def test_different_binaries_say_so_and_still_give_the_package_reason(self) -> None:
        base = g(self.main, "rev-parse", "HEAD")
        line = self.land_comparing({"old": "aa", "head": "bb"}, base)
        self.assertIn("binary differs: restart it to run this landing (a package it builds changed", line)

    def test_a_differing_server_binary_names_embedded_webui_files(self) -> None:
        base = g(self.main, "rev-parse", "HEAD")
        commit(self.wt, "webui/static/x.js", "x\n")
        line = self.land_comparing({"old": "aa", "head": "bb"}, base)
        self.assertIn("webui/ files, which the server embeds, also changed", line)

    def test_a_failed_build_is_named_and_the_package_verdict_stays(self) -> None:
        base = g(self.main, "rev-parse", "HEAD")
        deps = {"harness-server": {"example.com/m/server"}, "agent-runner": set(), "harness-webui-wasm": set()}
        with self.server_says(base), mock.patch.dict(os.environ, {"LAND_BINCMP": ""}), \
                mock.patch.object(land, "build_hash", side_effect=land.LandError("go build x: boom")), \
                mock.patch.object(land, "go_deps", side_effect=lambda r, c, e=None: deps[c]):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        line = "\n".join(l for l in out.splitlines() if "running server" in l)
        self.assertIn("[binary not compared (go build x: boom)]", line)
        self.assertIn("restart it to run this landing", line)

    def test_a_server_already_at_head_builds_nothing(self) -> None:
        with mock.patch.dict(os.environ, {"LAND_BINCMP": ""}), \
                mock.patch.object(land, "build_hash", side_effect=AssertionError("built")):
            line = self.land_with_server(self.head)
        self.assertIn("this landing", line)

    def test_build_hash_is_real_and_cleans_up_its_worktree(self) -> None:
        (self.wt / "cmd" / "x").mkdir(parents=True)
        (self.wt / "cmd" / "x" / "main.go").write_text("package main\nfunc main() {}\n")
        g(self.wt, "add", "cmd/x/main.go"); g(self.wt, "commit", "-q", "-m", "x")
        rev = g(self.wt, "rev-parse", "HEAD")
        land._HASHES.clear()
        h1 = land.build_hash(self.wt, rev, "x", "")
        self.assertEqual(len(h1), 64)
        self.assertEqual(h1, land.build_hash(self.wt, rev, "x", ""))
        self.assertNotIn("land-bincmp", g(self.wt, "worktree", "list"))
        with self.assertRaises(land.LandError):
            land.build_hash(self.wt, rev, "nope", "")


class RestartHintsTest(unittest.TestCase):
    """What needs a restart is decided by which daemon BUILDS a changed package
    (go list -deps), not by path prefix: runner/protocol, appwire and pubsub
    are in both daemons, agentboard only in the server, and the shipped skills
    under runner/agentskills are read from disk on every task."""

    M = "example.com/m"
    SERVER = {M + "/server", M + "/runner/protocol", M + "/agentboard"}
    RUNNER = {M + "/runner", M + "/runner/protocol", M + "/runner/agentskills"}

    def hints(self, paths):
        return land.restart_hints(paths, self.M, self.SERVER, self.RUNNER)

    def test_nothing_running_changed(self) -> None:
        self.assertEqual(self.hints(["cli/x.go", "docs/a.md", "scripts/land.py"]), [])

    def test_a_package_both_daemons_build_needs_both(self) -> None:
        h = self.hints(["runner/protocol/message.go"])
        self.assertTrue(any("server" in x for x in h) and any("runner" in x for x in h), h)

    def test_a_server_only_package_needs_only_the_server(self) -> None:
        h = self.hints(["agentboard/board.go"])
        self.assertEqual(len(h), 1)
        self.assertIn("server", h[0])

    def test_shipped_skill_text_needs_no_restart(self) -> None:
        self.assertEqual(self.hints(["runner/agentskills/harness-cli/SKILL.md"]), [])

    def test_webui_assets_are_a_browser_reload_not_a_server_restart(self) -> None:
        # The server imports webui (its //go:embed copy), but a --webui-dir
        # server serves the files from disk: "restart the server" here was
        # relayed as a need, and a restart costs live tasks.
        for p in ("webui/static/main.js", "webui/embed.go"):
            h = self.hints([p])
            self.assertEqual(len(h), 1, h)
            self.assertTrue(h[0].startswith("reload the WebUI"), h)

    def test_a_package_the_wasm_builds_is_a_browser_reload(self) -> None:
        h = land.restart_hints(["cmd/harness-webui-wasm/main.go"], self.M, self.SERVER, self.RUNNER,
                               {self.M + "/cmd/harness-webui-wasm"})
        self.assertEqual(len(h), 1, h)
        self.assertTrue(h[0].startswith("reload the WebUI"), h)

    def test_a_dependency_bump_needs_both(self) -> None:
        self.assertEqual(len(self.hints(["go.mod"])), 2)

    def test_a_test_file_is_in_no_binary(self) -> None:
        self.assertEqual(self.hints(["runner/protocol/message_test.go", "server/x_test.go"]), [])

    def test_the_runner_hint_keeps_its_prefix(self) -> None:
        # scripts/server.py matches it by prefix.
        h = self.hints(["runner/x.go"])
        self.assertEqual(len(h), 1, h)
        self.assertTrue(h[0].startswith("restart the runner"), h)

    def test_unknown_deps_say_so(self) -> None:
        h = land.restart_hints(["server/a.go"], self.M, None, None)
        self.assertTrue(h and "could not" in h[0], h)

if __name__ == "__main__":
    unittest.main()
