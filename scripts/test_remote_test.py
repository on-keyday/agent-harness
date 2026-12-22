"""Tests for scripts/remote-run.sh and scripts/remote-test.sh, which uses it.

`ssh` and `go` are fakes on PATH: ssh runs the remote command in a local `sh`
under a throwaway HOME, go prints where it was asked to test. No host is
reached and nothing in the real home is touched.
"""

import os
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "remote-test.sh"

FAKE_SSH = """#!/bin/sh
# ssh [-o X]... HOST CMD: run CMD here, as HOST's login shell would. CMD must
# be one quoted word for sh, so a fish or csh login on HOST parses it too.
# $FAKE_SSH picks a host that does not do that.
while [ "$1" = -o ]; do shift 2; done
shift
[ -z "$FAKE_SSH_LOG" ] || echo "$*" | head -n 1 >>"$FAKE_SSH_LOG"
case "$FAKE_SSH" in
  unreachable) echo "ssh: connect to host h: No route to host" >&2; exit 255 ;;
  noshell) echo "This account is currently not available."; exit 1 ;;
  silent) cat >/dev/null; exit 0 ;;
esac
case "$1" in "exec sh -c '"*) ;; *) echo "not one sh -c word: $1" >&2; exit 9 ;; esac
[ "$FAKE_SSH" != lost ] || { sh -c "$1"; exit 255; }
exec sh -c "$1"
"""
FAKE_GO = """#!/bin/sh
echo "go $* in $PWD"
"""


class ThrowawayRepo(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        tmp = Path(self._tmp.name)
        self.home = tmp / "home"
        self.home.mkdir()
        self.repo = tmp / "wt"
        self.repo.mkdir()
        (self.repo / "a.txt").write_text("a\n")
        subprocess.run(["git", "init", "-q"], cwd=self.repo, check=True)
        subprocess.run(["git", "add", "a.txt"], cwd=self.repo, check=True)
        self.bin = tmp / "bin"
        self.bin.mkdir()
        for name, body in (("ssh", FAKE_SSH), ("go", FAKE_GO)):
            (self.bin / name).write_text(body)
            (self.bin / name).chmod(0o755)

    def tearDown(self):
        self._tmp.cleanup()


class RemoteTestTest(ThrowawayRepo):
    def run_script(self, **env):
        base = {k: v for k, v in os.environ.items()
                if not k.startswith("XDG_") and k != "HARNESS_REMOTE_TEST_HOST"}
        base.update(HOME=str(self.home), PATH=f"{self.bin}{os.pathsep}{os.environ['PATH']}",
                    GIT_CONFIG_GLOBAL="/dev/null", **env)
        p = subprocess.run(["bash", str(SCRIPT), "--host", "h", "./x"], cwd=self.repo,
                           env=base, capture_output=True, text=True)
        self.assertEqual(p.returncode, 0, p.stderr)
        return p.stdout

    def test_the_tree_lands_under_the_cache_root_not_the_home(self):
        out = self.run_script()
        dest = self.home / ".cache" / "harness" / "remote-test" / "wt"
        self.assertEqual((dest / "a.txt").read_text(), "a\n")
        self.assertEqual(out.strip(), f"go test ./x in {dest}")
        self.assertEqual(sorted(p.name for p in self.home.iterdir()), [".cache"])

    def test_a_name_with_a_quote_and_a_space_is_one_directory(self):
        odd = self.repo.with_name("it's a wt")
        self.repo.rename(odd)
        self.repo = odd
        self.run_script()
        self.assertTrue((self.home / ".cache/harness/remote-test/it's a wt/a.txt").is_file())

    def test_hosts_own_cache_root_is_honoured(self):
        xc = Path(self._tmp.name) / "xc"
        self.run_script(XDG_CACHE_HOME=str(xc))
        self.assertTrue((xc / "harness" / "remote-test" / "wt" / "a.txt").is_file())


class RemoteRunTest(ThrowawayRepo):
    """The status says whether the command ran: its own when it did, 255 when not."""

    def remote_run(self, *args, script="remote-run.sh", **env):
        base = {k: v for k, v in os.environ.items() if not k.startswith(("XDG_", "FAKE_SSH"))}
        base.update(HOME=str(self.home), PATH=f"{self.bin}{os.pathsep}{os.environ['PATH']}",
                    GIT_CONFIG_GLOBAL="/dev/null", **env)
        return subprocess.run(["bash", str(SCRIPT.with_name(script)), *args], cwd=self.repo,
                              env=base, capture_output=True, text=True)

    def sh(self, text, *opts, **env):
        return self.remote_run("--host", "h", *opts, "--", "sh", "-c", text, **env)

    def test_the_commands_own_status_comes_back(self):
        for ran, reported in ((0, 0), (1, 1), (2, 2), (50, 50), (127, 50), (255, 50)):
            with self.subTest(ran=ran):
                p = self.sh(f"echo ran; exit {ran}")
                self.assertEqual((p.returncode, p.stdout), (reported, "ran\n"), p.stderr)

    def test_a_host_that_did_not_run_it_is_255_whatever_ssh_ended_with(self):
        for mode in ("unreachable", "noshell", "silent", "lost"):
            with self.subTest(mode=mode):
                p = self.sh("exit 0", FAKE_SSH=mode)
                self.assertEqual(p.returncode, 255)
                self.assertIn("did not run to its end on h", p.stderr)

    def test_a_command_killed_on_the_host_did_not_finish(self):
        self.assertEqual(self.sh("kill -9 $$").returncode, 255)

    def test_a_tracked_file_missing_here_stops_before_the_command(self):
        (self.repo / "a.txt").unlink()
        p = self.sh("echo ran")
        self.assertEqual((p.returncode, p.stdout), (255, ""))

    def test_no_backslash_is_inside_single_quotes(self):
        # fish reads \\ and \' there as escapes; sh does not. Walk the command
        # line the login shell gets, as sh splits it.
        seen = Path(self._tmp.name) / "seen"
        (self.bin / "ssh").write_text(f'#!/bin/sh\nfor c; do :; done\nprintf %s "$c" >"{seen}"\n')
        self.sh("printf '%s\\n' \"it's\"")
        quoted, i, text = False, 0, seen.read_text()
        while i < len(text):
            if text[i] == "'":
                quoted = not quoted
            elif text[i] == "\\":
                self.assertFalse(quoted, text[max(0, i - 40):i + 10])
                i += 1
            i += 1
        self.assertFalse(quoted)

    def test_a_failed_prepare_is_255_and_the_command_is_not_run(self):
        p = self.sh("echo ran", "--prepare", "echo no go here; false")
        self.assertEqual((p.returncode, p.stdout), (255, ""))
        self.assertIn("no go here", p.stderr)
        self.assertEqual(self.sh("echo ran", "--prepare", "true").stdout, "ran\n")

    def test_a_tree_that_was_not_sent_is_255(self):
        self.assertEqual(self.sh("exit 0", "--rev", "nosuchrev").returncode, 255)

    def test_wrong_usage_is_255_never_a_commands_status(self):
        for args in ((), ("--host", "h"), ("--host", "-oX", "--", "true"), ("--nope", "--", "true"), ("--host",)):
            with self.subTest(args=args):
                self.assertEqual(self.remote_run(*args).returncode, 255)

    def test_words_arrive_as_they_were_given(self):
        p = self.remote_run("--host", "h", "--", "printf", "[%s]", "a b", "it's", "$HOME", "x|y", "")
        self.assertEqual(p.stdout, "[a b][it's][$HOME][x|y][]")

    def test_remote_test_passes_a_pattern_as_one_word(self):
        p = self.remote_run("--host", "h", "-run", "A|B", "./x", script="remote-test.sh")
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn("go test -run A|B ./x in ", p.stdout)

    def test_the_temporary_tree_is_removed_after_success_and_failure(self):
        for end in ("exit 0", "exit 1"):
            p = self.sh(f"pwd; cat a.txt; {end}")
            self.assertIn("/.cache/harness/remote-run/wt.", p.stdout)
            self.assertIn("\na\n", p.stdout)
            self.assertEqual(list((self.home / ".cache/harness/remote-run").iterdir()), [])

    def test_rev_sends_the_commit_and_without_it_the_working_tree(self):
        subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "x"],
                       cwd=self.repo, check=True)
        (self.repo / "a.txt").write_text("edited\n")
        self.assertEqual(self.sh("cat a.txt", "--rev", "HEAD").stdout, "a\n")
        self.assertEqual(self.sh("cat a.txt").stdout, "edited\n")


class WireSkewHostTest(ThrowawayRepo):
    """wire-skew-check.sh --host: whose verdict counts.

    The commit carries a stub in place of the script and the working tree the
    real one, so the host runs the stub (it is sent the commit) while a check
    made here reaches the real script's builds, which the fake go refuses.
    """

    def check(self, stub_exit, wire=True, **env):
        def git(*a):
            subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", *a],
                           cwd=self.repo, check=True, capture_output=True)
        scripts = self.repo / "scripts"
        scripts.mkdir()
        (scripts / "wire-skew-check.sh").write_text(f'echo "on the host: $*"; exit {stub_exit}\n')
        git("add", "scripts"); git("commit", "-qm", "old")
        (self.repo / ("x.bgn" if wire else "x.txt")).write_text("x\n")
        git("add", "."); git("commit", "-qm", "new")
        for name in ("wire-skew-check.sh", "remote-run.sh", "harness_dirs.sh"):
            (scripts / name).write_bytes(SCRIPT.with_name(name).read_bytes())
        (self.repo / "webui/static").mkdir(parents=True)
        (self.repo / "webui/static/main.wasm").write_text("x")  # an ignored build artifact
        (self.bin / "go").write_text('#!/bin/sh\n[ "$1" != build ] || { echo "build here"; exit 1; }\n')
        base = {k: v for k, v in os.environ.items() if not k.startswith(("XDG_", "FAKE_SSH"))}
        base.update(HOME=str(self.home), PATH=f"{self.bin}{os.pathsep}{os.environ['PATH']}", **env)
        p = subprocess.run(["bash", "scripts/wire-skew-check.sh", "--host", "h", "HEAD^"], cwd=self.repo,
                           env=base, capture_output=True, text=True)
        def rev(r):
            return subprocess.run(["git", "rev-parse", "--short", r], cwd=self.repo, capture_output=True,
                                  text=True).stdout.strip()
        return p.returncode, f"on the host: --trees old {rev('HEAD^')} {rev('HEAD')} 0\n" in p.stdout, "build here" in p.stdout, p

    def test_a_verdict_from_the_host_is_the_answer(self):
        for verdict in (0, 1):
            with self.subTest(verdict=verdict):
                rc, there, here, p = self.check(verdict)
                self.assertEqual((rc, there, here), (verdict, True, False), p)
            self.tearDown(); self.setUp()

    def test_a_setup_error_there_is_checked_here(self):
        rc, there, here, p = self.check(2)
        self.assertEqual((rc, there, here), (2, True, True), p)
        self.assertIn("no verdict from h", p.stdout)

    def test_an_unreachable_host_is_checked_here(self):
        rc, there, here, p = self.check(0, FAKE_SSH="unreachable")
        self.assertEqual((rc, there, here), (2, False, True), p)

    def test_no_wire_change_asks_nobody(self):
        rc, there, here, p = self.check(1, wire=False)
        self.assertEqual((rc, there, here), (0, False, False), p)


if __name__ == "__main__":
    unittest.main()
