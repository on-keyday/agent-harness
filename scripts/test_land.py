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
from test_remote_test import FAKE_SSH  # noqa: E402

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


class LandCase(unittest.TestCase):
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
                                                "LAND_LANDED_CMD": "false",
                                                "LAND_BINCMP": "off",
                                                "LAND_BUILD_CMD": "sh -c 'touch built'"})
        self.env.start()
        os.environ.pop("LAND_REMOTE_HOST", None)  # restored by the patch

    def tearDown(self) -> None:
        self.env.stop()
        self._tmp.cleanup()

    def run_land(self, *args: str) -> tuple[int, str, str]:
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err), mock.patch.object(land.Path, "cwd", return_value=self.wt):
            rc = land.cli(list(args))
        return rc, out.getvalue(), err.getvalue()

    def origin_main(self) -> str:
        return g(self.origin, "rev-parse", "main")


class LandTest(LandCase):
    def test_lands_fast_forwards_the_main_checkout_and_builds_there(self) -> None:
        deps = {"harness-server": {"example.com/m/server"}, "agent-runner": set(), "harness-webui-wasm": set()}
        with mock.patch.object(land, "go_deps", side_effect=lambda root, cmd, env=None: deps[cmd]):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        self.assertEqual(self.origin_main(), self.head)
        self.assertEqual(g(self.main, "rev-parse", "HEAD"), self.head)
        self.assertTrue((self.main / "built").exists(), "make build did not run in the main checkout")
        self.assertIn("restart the server", out)

    # --- the issues told that their work landed ----------------------------

    TASK = "ab" * 16

    def landed_cmd(self, rc: int = 0) -> tuple["mock._patch_dict", Path]:
        """A stand-in for `harness-cli issue landed` that keeps its argv, one
        call a line, with what origin's main was at the time."""
        log, script = Path(self._tmp.name) / "landed.log", Path(self._tmp.name) / "landed.sh"
        script.write_text(f"#!/bin/sh\necho \"$(git -C {self.origin} rev-parse main) $*\" >> {log}\n"
                          f"echo 'issue landed: said' {'>&2' if rc else ''}\nexit {rc}\n")
        script.chmod(0o755)
        return mock.patch.dict(os.environ, {"LAND_LANDED_CMD": str(script)}), log

    def test_a_named_issue_is_recorded_after_the_push(self) -> None:
        env, log = self.landed_cmd()
        with env, mock.patch.object(land, "go_deps", return_value=set()):
            rc, out, err = self.run_land("--issue", "1" * 32, "--issue", "2" * 32)
        self.assertEqual(rc, 0, err)
        # The first field is origin's main when it ran: the push was done.
        self.assertEqual(log.read_text().splitlines(),
                         [f"{self.head} --commit {self.head} {'1' * 32}", f"{self.head} --commit {self.head} {'2' * 32}"])
        self.assertIn("land: issue landed: said", out)

    def test_a_rebased_task_branch_names_its_task(self) -> None:
        # The worker's branch keeps the commit it made; a rebased copy lands.
        g(self.main, "worktree", "add", "-q", "-b", f"harness/{self.TASK}", str(Path(self._tmp.name) / "worker"), "main")
        commit(Path(self._tmp.name) / "worker", "work", "w\n")
        g(self.wt, "reset", "-q", "--hard", f"harness/{self.TASK}")
        self.head = g(self.wt, "rev-parse", "HEAD")
        # Cut from the unpushed commit, nothing done on it yet: not a landing.
        g(self.main, "branch", "harness/" + "ef" * 16, self.head)
        g(self.main, "branch", "harness/" + "cd" * 16, "main")  # ends in a commit that is not pushed now
        g(self.main, "checkout", "-q", "main")
        commit(self.main, "other", "y\n")
        g(self.main, "push", "-q", "origin", "main")
        g(self.wt, "rebase", "-q", "main")
        head = g(self.wt, "rev-parse", "HEAD")
        self.assertNotEqual(head, self.head)
        env, log = self.landed_cmd()
        with env, mock.patch.object(land, "go_deps", return_value=set()):
            rc, _, err = self.run_land()
        self.assertEqual(rc, 0, err)
        self.assertEqual(log.read_text().splitlines(), [f"{head} --commit {head} --task {self.TASK}"])

    def test_no_issue_found_says_so(self) -> None:
        env, log = self.landed_cmd()
        with env, mock.patch.object(land, "go_deps", return_value=set()):
            rc, out, err = self.run_land()
        self.assertEqual(rc, 0, err)
        self.assertFalse(log.exists())
        self.assertIn("issue landing: none recorded", out)

    def test_a_failed_record_does_not_fail_the_landing(self) -> None:
        env, _ = self.landed_cmd(rc=1)
        with env, mock.patch.object(land, "go_deps", return_value=set()):
            rc, out, err = self.run_land("--issue", "1" * 32)
        self.assertEqual(rc, 0, err)
        self.assertIn(f"issue landing: not recorded for {'1' * 32}: issue landed: said", out)
        self.assertTrue((self.main / "built").exists())

    def test_nothing_is_recorded_when_nothing_was_pushed(self) -> None:
        env, log = self.landed_cmd()
        with env, mock.patch.object(land, "go_deps", return_value=set()):
            self.run_land("--issue", "1" * 32, "--dry-run")
            self.assertFalse(log.exists(), "--dry-run recorded a landing")
            self.run_land()
            rc, out, err = self.run_land("--issue", "1" * 32)  # origin/main is HEAD already
        self.assertEqual(rc, 0, err)
        self.assertIn(f"issue landing: not recorded for {'1' * 32}: nothing was pushed now", out)
        self.assertFalse(log.exists())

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


class RemoteHostTest(LandCase):
    """--host: which steps go there, and that a failed check stops while an unmade one is made here.

    ssh is test_remote_test's fake on PATH; the wasm-check recipe leaves a line
    in $RAN, so where it ran and how often can be read.
    """

    def setUp(self) -> None:
        super().setUp()
        t = Path(self._tmp.name)
        self.ran, self.ssh_log = t / "ran", t / "ssh.log"
        (t / "bin").mkdir()
        (t / "bin" / "ssh").write_text(FAKE_SSH)
        (t / "bin" / "ssh").chmod(0o755)
        (t / "hosthome").mkdir()
        os.environ.pop("LAND_WASM_CMD")
        for k in [k for k in os.environ if k.startswith(("XDG_", "FAKE_SSH"))]:
            os.environ.pop(k)
        caches = subprocess.run(["go", "env", "GOCACHE", "GOMODCACHE"], capture_output=True, text=True).stdout.split()
        os.environ.update(PATH=f"{t / 'bin'}{os.pathsep}{os.environ['PATH']}", RAN=str(self.ran),
                          FAKE_SSH_LOG=str(self.ssh_log), HOME=str(t / "hosthome"),
                          GOCACHE=caches[0], GOMODCACHE=caches[1])
        commit(self.wt, "Makefile", "wasm-check:\n\tpwd >>$$RAN; grep -q good verdict\n")
        self.head = commit(self.wt, "verdict", "good\n")

    def where(self) -> list[str]:
        """"here" or "host" for each run of the wasm-check recipe."""
        lines = self.ran.read_text().splitlines() if self.ran.exists() else []
        return ["host" if "/harness/remote-run/" in l else "here" for l in lines]

    def land_with(self, *args: str, **env: str) -> tuple[int, str, str]:
        # go list on this repository's stubs is not under test
        with mock.patch.dict(os.environ, env), mock.patch.object(land, "go_deps", return_value=set()):
            return self.run_land(*args)

    def test_without_a_host_nothing_is_sent_and_the_output_is_as_before(self) -> None:
        base = self.origin_main()
        rc, out, err = self.land_with()
        self.assertEqual(rc, 0, err)
        self.assertEqual(self.where(), ["here"])
        self.assertFalse(self.ssh_log.exists())
        self.assertEqual(out.splitlines(), [
            f"land: 3 commit(s), {base[:12]}..{self.head[:12]}, 3 path(s)",
            "land: local identifier check: true",
            "land: home directory check: true",
            "land: wire skew check: true",
            "land: wasm check: make wasm-check",
            f"land: push: git push origin {self.head}:refs/heads/main",
            "land: issue landing: none recorded; no harness/<task-id> branch ends in a pushed commit. "
            f"If this was an issue's work: harness-cli issue landed --commit {self.head[:12]} ISSUE",
            f"land: fast-forward main checkout: git merge --ff-only -q {self.head}",
            "land: build: sh -c 'touch built'",
            f"land: landed {self.head[:12]} and built {self.main}/bin",
            "land: no running part changed; nothing to restart",
            "land: running server: not checked (harness-cli whoami: exit 1)",
            "land: running runners: not checked (harness-cli ls: exit 1)"])

    def test_the_wasm_check_runs_on_the_host_only(self) -> None:
        for args, env in ((("--host", "h"), {}), ((), {"LAND_REMOTE_HOST": "h"})):
            with self.subTest(args=args, env=env):
                self.ran.unlink(missing_ok=True)
                commit(self.wt, "n", f"{args}")
                rc, out, err = self.land_with(*args, **env)
                self.assertEqual(rc, 0, err)
                self.assertEqual(self.where(), ["host"])
                self.assertIn("land: wasm check on h: pwd", out)

    def test_a_check_that_failed_on_the_host_stops_and_is_not_repeated_here(self) -> None:
        commit(self.wt, "verdict", "bad\n")
        before = self.origin_main()
        rc, _, err = self.land_with("--host", "h")
        self.assertEqual(rc, 1)
        self.assertIn("wasm check failed on h", err)
        self.assertEqual(self.where(), ["host"])
        self.assertEqual(self.origin_main(), before)
        self.assertFalse((self.main / "built").exists())

    def test_a_host_that_did_not_make_the_check_leaves_it_to_be_made_here(self) -> None:
        for mode in ("unreachable", "noshell", "silent"):
            with self.subTest(mode=mode):
                self.ran.unlink(missing_ok=True)
                self.ssh_log.unlink(missing_ok=True)
                head = commit(self.wt, "n", mode)
                rc, out, err = self.land_with("--host", "h", FAKE_SSH=mode)
                self.assertEqual(rc, 0, err)
                self.assertEqual(self.where(), ["here"])
                self.assertIn("h did not make it (see above); making it here", out)
                self.assertEqual(self.origin_main(), head)
                self.assertEqual(len(self.ssh_log.read_text().splitlines()), 1, "asked again")

    def test_an_unreachable_host_does_not_let_a_failing_check_through(self) -> None:
        commit(self.wt, "verdict", "bad\n")
        before = self.origin_main()
        for mode in ("unreachable", "silent", "lost"):
            with self.subTest(mode=mode):
                rc, _, err = self.land_with("--host", "h", FAKE_SSH=mode)
                self.assertEqual(rc, 1)
                self.assertIn("wasm check failed (see its output above)", err)
                self.assertEqual(self.origin_main(), before)

    def test_the_host_reads_the_commit_not_the_working_tree(self) -> None:
        (self.wt / "verdict").write_text("bad\n")
        self.assertEqual(self.land_with("--host", "h")[0], 0)

    def test_a_replaced_wasm_command_stays_here(self) -> None:
        rc, _, err = self.land_with("--host", "h", LAND_WASM_CMD="true")
        self.assertEqual(rc, 0, err)
        self.assertFalse(self.ssh_log.exists())

    def test_the_skew_check_is_given_the_host_only_when_there_is_one(self) -> None:
        os.environ.pop("LAND_SKEW_CMD")
        commit(self.wt, "scripts/wire-skew-check.sh", "#!/bin/sh\necho \"$*\" >skew-args\n")
        (self.wt / "scripts/wire-skew-check.sh").chmod(0o755)
        for args, want in (((), ""), (("--host", "h"), "--host h ")):
            commit(self.wt, "n", want + "x")
            base = self.origin_main()
            rc, _, err = self.land_with(*args)
            self.assertEqual(rc, 0, err)
            self.assertEqual((self.wt / "skew-args").read_text(), f"{want}{base}\n")

    def test_dry_run_names_the_host_and_sends_nothing(self) -> None:
        rc, out, _ = self.land_with("--dry-run", "--host", "h")
        self.assertEqual(rc, 0)
        self.assertIn("would be made on h", out)
        self.assertFalse(self.ssh_log.exists())

    # --- the binary comparison, with real builds of a one-line program ------

    def compare(self, second: str, **env: str) -> tuple[str, str]:
        """Land `second` as the server's main.go over a running first version; (output, server line)."""
        first = commit(self.wt, "cmd/harness-server/main.go", "package main\nfunc main() {}\n")
        commit(self.wt, "cmd/harness-server/main.go", second)
        script = Path(self._tmp.name) / "whoami.sh"
        script.write_text(f"#!/bin/sh\necho '{{\"server_revision\":\"{first}\"}}'\n")
        script.chmod(0o755)
        land._HASHES.clear()
        land._REMOTE_VERDICTS.clear()
        with mock.patch.object(land, "build_hash", wraps=land.build_hash) as here:
            rc, out, err = self.land_with("--host", "h", LAND_BINCMP="", LAND_WHOAMI_CMD=str(script),
                                          LAND_WASM_CMD="true", **env)
        self.assertEqual(rc, 0, err)
        self.built_here = here.called
        return out, "\n".join(l for l in out.splitlines() if "running server" in l)

    def test_binaries_are_compared_on_the_host(self) -> None:
        for second, want in (("package main\nfunc main() {}\n// c\n", "IDENTICAL"),
                             ("package main\nfunc main() { println(1) }\n", "binary differs")):
            with self.subTest(want=want):
                _, line = self.compare(second)
                self.assertFalse(self.built_here)
                self.assertIn(want, line)

    def test_an_unreachable_host_compares_here_and_says_so(self) -> None:
        out, line = self.compare("package main\nfunc main() {}\n// c\n", FAKE_SSH="unreachable")
        self.assertTrue(self.built_here)
        self.assertIn("h did not make 1 of 1 (see above); building here", out)
        self.assertIn("IDENTICAL", line)

    def test_a_build_that_fails_there_is_decided_here_and_the_landing_stands(self) -> None:
        _, line = self.compare("package main\nfunc main() { nope }\n")
        self.assertTrue(self.built_here)
        self.assertIn("not compared (go build harness-server at", line)

    def test_undecodable_host_output_does_not_end_the_run(self) -> None:
        ssh = Path(self._tmp.name) / "bin" / "ssh"
        ssh.write_text(FAKE_SSH.replace("#!/bin/sh\n", "#!/bin/sh\nprintf 'caf\\351\\n'\n", 1))
        _, line = self.compare("package main\nfunc main() {}\n// c\n")
        self.assertFalse(self.built_here)
        self.assertIn("IDENTICAL", line)

    def test_two_go_versions_are_not_compared_there(self) -> None:
        # a go whose version names the directory it is asked in: one per side
        real = subprocess.run(["go", "env", "GOROOT"], capture_output=True, text=True).stdout.strip() + "/bin/go"
        fake = Path(self._tmp.name) / "bin" / "go"
        fake.write_text(f'#!/bin/sh\n[ "$1" != version ] || {{ echo "go for $PWD"; exit 0; }}\nexec "{real}" "$@"\n')
        fake.chmod(0o755)
        out, _ = self.compare("package main\nfunc main() {}\n// c\n")
        self.assertTrue(self.built_here)
        self.assertIn("did not make 1 of 1", out)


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
