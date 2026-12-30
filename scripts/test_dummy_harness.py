#!/usr/bin/env python3
"""Unit tests for scripts/dummy-harness.py.

Only the pure parts — the ones that decide WHERE state lives and WHAT gets
scrubbed. Standing an instance up is a manual check by construction (that is
what the script is for), but these two are exactly the pieces whose failures
are silent, and one of them already cost a leaked server and runner.

Run directly::

    python3 scripts/test_dummy_harness.py
"""

from __future__ import annotations

import contextlib
import importlib
import importlib.util
import io
import os
import shlex
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path, PurePosixPath, PureWindowsPath

_HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(_HERE))

# The module's filename has a hyphen, so it cannot be imported by name.
_spec = importlib.util.spec_from_file_location("dummy_harness", _HERE / "dummy-harness.py")
assert _spec and _spec.loader
dummy_harness = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(dummy_harness)


class TmpRootTest(unittest.TestCase):
    """The state directory must not be resolvable from a variable this script
    EXPORTS, or its own output poisons its own bookkeeping.

    The bug: `env` prints `export TMP=<the instance's dir>`. Anything using
    tempfile.gettempdir() then resolves the state directory INSIDE the instance
    after one `eval "$(dummy-harness.py env)"`, so `down` in that same shell
    finds no state file, says "nothing to stop", and leaves a server and a
    runner running with their state orphaned. Observed, not hypothetical.
    """

    def setUp(self) -> None:
        self._saved = {k: os.environ.get(k) for k in ("TMP", "TEMP", "TMPDIR")}

    def tearDown(self) -> None:
        for k, v in self._saved.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v

    @unittest.skipIf(os.name == "nt", "POSIX resolution order")
    def test_tmp_is_ignored_on_posix(self) -> None:
        # The directory must EXIST for this to reproduce anything.
        # tempfile.gettempdir() only adopts a candidate it can actually write
        # in, so pointing TMP at a missing path falls back to /tmp and the old
        # implementation would have passed this test while still being broken.
        # The real failure had TMP pointing at a live instance directory.
        with tempfile.TemporaryDirectory(prefix="harness-dummy.") as inst:
            os.environ.pop("TMPDIR", None)
            os.environ["TMP"] = inst
            self.assertNotEqual(
                dummy_harness.tmp_root(), Path(inst),
                "tmp_root() followed TMP, which this script exports as the instance dir",
            )
            self.assertNotIn(inst, str(dummy_harness.state_dir()))

    @unittest.skipIf(os.name == "nt", "POSIX resolution order")
    def test_tmpdir_is_honoured_on_posix(self) -> None:
        os.environ["TMPDIR"] = "/var/tmp"
        self.assertEqual(dummy_harness.tmp_root(), Path("/var/tmp"))

    def test_state_path_is_per_name(self) -> None:
        a = dummy_harness.state_path("host")
        b = dummy_harness.state_path("target")
        self.assertNotEqual(a, b)
        self.assertTrue(str(a).endswith("host.json"))


class ScrubTest(unittest.TestCase):
    """Both scrubs are load-bearing and both failures are silent: a stale
    HARNESS_AUTH_TICKET fails against the dummy server as `BadTicket`, which
    reads like a PSK mistake, and a leaked CLAUDE_CODE_* makes a spawned claude
    treat itself as a child session and write no transcript at all."""

    def setUp(self) -> None:
        self._saved = dict(os.environ)

    def tearDown(self) -> None:
        os.environ.clear()
        os.environ.update(self._saved)

    def test_scrub_removes_harness_and_claude_markers(self) -> None:
        os.environ["HARNESS_AUTH_TICKET"] = "stale"
        os.environ["HARNESS_TASK_ID"] = "abc"
        os.environ["CLAUDE_CODE_CHILD_SESSION"] = "1"
        os.environ["CLAUDECODE"] = "1"
        os.environ["AI_AGENT"] = "1"
        os.environ["KEEP_ME"] = "yes"
        os.environ["CLAUDE_CONFIG_DIR"] = "/cfg"  # real config, not a marker

        dummy_harness.scrub_own_env()

        for gone in ("HARNESS_AUTH_TICKET", "HARNESS_TASK_ID",
                     "CLAUDE_CODE_CHILD_SESSION", "CLAUDECODE", "AI_AGENT"):
            self.assertNotIn(gone, os.environ, f"{gone} survived the scrub")
        self.assertEqual(os.environ.get("KEEP_ME"), "yes")
        self.assertEqual(os.environ.get("CLAUDE_CONFIG_DIR"), "/cfg",
                         "CLAUDE_CONFIG_DIR is configuration, not a session marker")


class ConsumerUnsetTest(unittest.TestCase):
    """`env` must clear, in the shell that evals it, everything a harness task
    carries that points a client at the LIVE server. The server's public key was
    missing: a client in a task then rejected the dummy server's signed answer
    with "signature does not verify", which reads like a broken build."""

    def test_unsets_the_live_server_identity(self) -> None:
        names = dummy_harness.task_env.unset_line().split()[1:]
        for name in ("HARNESS_AUTH_TICKET", "HARNESS_TASK_ID", "HARNESS_SERVER_CID",
                     "HARNESS_SERVER_PUBKEY", "HARNESS_SERVER_PUBKEY_FILE"):
            self.assertIn(name, names)


class KnownPskTest(unittest.TestCase):
    """--known-psk starts the instance with a PSK written in this script, so a
    WebUI URL for it (`webui_url`) carries no secret and can be built and
    handed to a browser without reading one. Loopback only, gone on `down`."""

    def test_known_psk_is_the_published_constant(self):
        self.assertEqual(dummy_harness.operator_psk(known=True), dummy_harness.KNOWN_PSK)

    def test_default_psk_is_fresh_per_instance(self):
        a, b = dummy_harness.operator_psk(known=False), dummy_harness.operator_psk(known=False)
        self.assertTrue(a.startswith("dummy-"))
        self.assertNotEqual(a, b)
        self.assertNotEqual(a, dummy_harness.KNOWN_PSK)

    def test_webui_url_only_for_a_known_psk(self):
        self.assertEqual(dummy_harness.webui_url(41234, tls=False, psk=dummy_harness.KNOWN_PSK),
                         f"http://127.0.0.1:41234/#psk={dummy_harness.KNOWN_PSK}")
        self.assertEqual(dummy_harness.webui_url(41234, tls=True, psk=dummy_harness.KNOWN_PSK),
                         f"https://127.0.0.1:41234/#psk={dummy_harness.KNOWN_PSK}")
        self.assertIsNone(dummy_harness.webui_url(41234, tls=False, psk="dummy-random123"))



class RootArgsTest(unittest.TestCase):
    """The runner's default root (the dummy repo, worktree-less) yields to a
    roots file passed after `--`: agent-runner refuses --roots-file beside
    --roots / --no-worktree, so keeping both would stop the instance."""

    # A Path renders with the OS's separator: \\t\\repo on Windows.
    REPO = str(Path("/t/repo"))

    def test_default_root(self):
        self.assertEqual(dummy_harness.default_root_args(Path("/t/repo"), []),
                         ["--roots", self.REPO, "--no-worktree"])

    def test_roots_file_replaces_it(self):
        for extra in (["--roots-file", "/t/r.json"], ["--roots-file=/t/r.json"], ["-roots-file", "/t/r.json"]):
            self.assertEqual(dummy_harness.default_root_args(Path("/t/repo"), extra), [], extra)

    def test_worktree_keeps_the_runners_own_default(self):
        # --no-worktree is what switches the per-task harness/<id> checkout off;
        # asking for worktrees must drop it, not add a second flag beside it.
        args = dummy_harness.default_root_args(Path("/t/repo"), [], worktree=True)
        self.assertEqual(args, ["--roots", self.REPO])
        self.assertNotIn("--no-worktree", args)

    def test_roots_file_still_wins_over_worktree(self):
        self.assertEqual(
            dummy_harness.default_root_args(Path("/t/repo"), ["--roots-file", "/t/r.json"], worktree=True), [])


class RegisteredRepoTest(unittest.TestCase):
    """The REPO an instance exports is what `--repo` is given, matched verbatim
    against the roots the runner registers -- '/'-separated on every OS. The
    backslash form a Windows Path prints was refused no_runner_for_repo."""

    def test_windows_path_in_the_runners_form(self):
        self.assertEqual(dummy_harness.registered_repo(PureWindowsPath(r"C:\Users\u\Temp\d\repo")),
                         "C:/Users/u/Temp/d/repo")

    def test_posix_path_unchanged(self):
        self.assertEqual(dummy_harness.registered_repo(PurePosixPath("/tmp/d/repo")), "/tmp/d/repo")


class FakeAgentArgsTest(unittest.TestCase):
    """A decision (`issue decide`) and a schedule start a BACKGROUND run with a
    prompt. A profile whose fresh interactive template has no {prompt} ends that
    run `Failed` with `prompt_unsupported`, and the fake agent had exactly that
    shape, so nothing started from an issue could be exercised against it."""

    # A backslash and a space, as a Windows temp path has: agent-runner splits
    # the template with google/shlex, which reads both like a POSIX shell.
    FAKE = Path("/t/dir x/C:\\Users\\fake-claude.py")

    def args(self):
        return dummy_harness.fake_agent_runner_args(self.FAKE, "/usr/bin/python3")

    def value(self, flag):
        a = self.args()
        return a[a.index(flag) + 1]

    def test_fresh_interactive_template_takes_a_prompt(self):
        self.assertIn("{prompt}", self.value("--agent-interactive-argv"))

    def test_every_template_leads_with_the_script(self):
        for flag in ("--agent-oneshot-argv", "--agent-resume-oneshot-argv",
                     "--agent-interactive-argv", "--agent-resume-interactive-argv"):
            self.assertEqual(shlex.split(self.value(flag))[0], str(self.FAKE), flag)


class NamesAgentsFileTest(unittest.TestCase):
    def test_both_spellings_and_nothing_else(self):
        for extra, want in ((["--agents-file", "/a"], True), (["--x", "1", "--agents-file=/a"], True),
                            ([], False), (["--agent-bin", "agents-file"], False)):
            self.assertIs(dummy_harness.names_agents_file(extra), want, extra)


class BinDirTest(unittest.TestCase):
    """--bin-dir says when the binaries it runs are not this tree's code."""

    def test_not_this_tree(self) -> None:
        f = dummy_harness.not_this_tree
        self.assertEqual(f("a" * 40, False, "a" * 40, False), "")
        self.assertIn("at bbbbbbbbbbbb", f("a" * 40, False, "b" * 40, False))
        self.assertIn("built from a tree", f("a" * 40, True, "a" * 40, False))
        self.assertIn("this tree has", f("a" * 40, False, "a" * 40, True))
        self.assertIn("do not say", f("", False, "a" * 40, False))

    @unittest.skipIf(os.name == "nt", "a shell script stands in for the binaries")
    def test_every_binary_comes_from_the_directory(self) -> None:
        dh = dummy_harness
        saved = dh.binpaths.BIN_DIR
        with tempfile.TemporaryDirectory() as d:
            d = os.path.realpath(d)
            for name in ("harness-server", "agent-runner", "harness-cli"):
                (Path(d) / name).write_text("#!/bin/sh\necho '{\"revision\":\"\"}'\n")
                (Path(d) / name).chmod(0o755)
            out, err = io.StringIO(), io.StringIO()
            try:
                with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                    dh.use_binaries(d)
                self.assertEqual(str(dh.daemon.bin_path("agent-runner")), f"{d}/agent-runner")
                args = " ".join(dh.agent_presets.expand_agents_preset("claude", []))
                self.assertIn(f"{d}/harness-stream-adapter", args)
                self.assertNotIn(str(saved), args)
                self.assertIn("built nothing", out.getvalue())
                self.assertIn("WARNING", err.getvalue())
                (Path(d) / "agent-runner").unlink()
                with contextlib.redirect_stderr(err), self.assertRaises(SystemExit):
                    dh.use_binaries(d)
            finally:
                dh.daemon.BIN_DIR = dh.binpaths.BIN_DIR = saved
                importlib.reload(dh.agent_presets)


@unittest.skipIf(os.name == "nt" or not shutil.which("make"), "needs make and symlinks")
class LinkedBinTest(unittest.TestCase):
    """make neither builds nor cleans through a bin/ linked into another
    checkout; every other bin/ is let through."""

    def own_bin(self, link: "str | None", target: str = "own-bin") -> "subprocess.CompletedProcess[str]":
        with tempfile.TemporaryDirectory() as d:
            here, other = Path(d) / "here", Path(d) / "other"
            for c in (here, other):
                (c / "out").mkdir(parents=True)
                shutil.copy(_HERE.parent / "Makefile", c / "Makefile")
            (other / "bin").mkdir()
            (Path(d) / "plain").mkdir()
            kept = other / "bin" / "harness-cli"
            kept.write_text("theirs")
            if link:
                (here / "bin").symlink_to(link)
            r = subprocess.run(["make", "-C", str(here), target], capture_output=True, text=True)
            self.assertEqual(kept.read_text(), "theirs")
            return r

    def test_link_into_another_checkout_is_refused(self) -> None:
        for target in ("own-bin", "build", "bin/harness-cli", "helpers", "clients", "clean"):
            r = self.own_bin("../other/bin", target)
            self.assertNotEqual(r.returncode, 0, target)
            self.assertIn("link into another checkout", r.stderr, target)
            self.assertNotIn("go build", r.stdout, target)

    def test_any_other_bin_is_fine(self) -> None:
        for link in (None, "../plain", "out"):
            r = self.own_bin(link)
            self.assertEqual(r.returncode, 0, f"{link}: {r.stderr}")


if __name__ == "__main__":
    unittest.main()
