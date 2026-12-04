"""Offline regressions for --writable=DIR[,DIR...].

The task's tree is mounted read-only and only the listed directories under it
writable. A read-only sub-mount inside a writable tree is not enough: its parent
can be renamed away and the path re-created (measured 2026-12-05, runc and
gVisor), so the allowlist is the form that holds. See docs/sandbox-security.md.
"""

import os
import unittest
from pathlib import Path

import test_history_window as thw


class WritableTests(unittest.TestCase):
    setUp = thw.WrapperTests.setUp
    wrap = thw.WrapperTests.wrap
    ok = thw.WrapperTests.ok

    @staticmethod
    def mounts(argv):
        return [argv[i + 1] for i, a in enumerate(argv) if a == "-v"]

    @staticmethod
    def summary(err):
        return next(l for l in err.splitlines() if l.startswith("[agent-in-podman] agent="))

    @staticmethod
    def real(p):
        return Path(os.path.realpath(p))

    def test_tree_readonly_listed_dirs_writable(self):
        err, argv = self.ok("bash", "--writable=src,out/wasm")
        wt = self.real(self.wt)
        mounts = self.mounts(argv)
        self.assertIn(f"{wt}:{wt}:ro", mounts)
        self.assertNotIn(f"{wt}:{wt}", mounts)
        for d in ("src", "out/wasm"):
            self.assertIn(f"{wt}/{d}:{wt}/{d}", mounts)
            self.assertGreater(mounts.index(f"{wt}/{d}:{wt}/{d}"), mounts.index(f"{wt}:{wt}:ro"))
            self.assertTrue((wt / d).is_dir(), f"{d} is created so it can be mounted")
        self.assertIn(" writable=src,out/wasm", self.summary(err))

    def test_without_the_flag_the_tree_is_writable(self):
        err, argv = self.ok("bash")
        wt = self.real(self.wt)
        self.assertIn(f"{wt}:{wt}", self.mounts(argv))
        self.assertNotIn(" writable=", self.summary(err))

    def test_repeated_and_duplicate_entries_mount_once(self):
        _, argv = self.ok("bash", "--writable=src", "--writable=src/,out")
        wt = self.real(self.wt)
        self.assertEqual(self.mounts(argv).count(f"{wt}/src:{wt}/src"), 1)
        self.assertIn(f"{wt}/out:{wt}/out", self.mounts(argv))

    def test_symlink_inside_the_tree_mounts_its_target(self):
        wt = self.real(self.wt)
        (wt / "sub/real").mkdir(parents=True)
        (wt / "link").symlink_to("sub/real")
        _, argv = self.ok("bash", "--writable=link")
        self.assertIn(f"{wt}/sub/real:{wt}/sub/real", self.mounts(argv))

    def test_refusals(self):
        wt = self.real(self.wt)
        (wt / "esc").symlink_to(self.tmp)
        (wt / "afile").write_text("x")
        for value, why in (("", "needs a value"), ("/abs", "relative"), ("../x", "'..'"),
                           ("a/../../x", "'..'"), (".", "the whole tree"), ("src,", "empty"),
                           ("a:b", "colon"), (".git", ".git"), (".git/hooks", ".git"),
                           ("esc", "outside"), ("afile", "not a directory")):
            with self.subTest(value=value):
                rc, err, argv = self.wrap("bash", f"--writable={value}")
                self.assertEqual(rc, 2, err)
                self.assertIsNone(argv)
                self.assertIn("--writable", err)
                self.assertIn(why, err)
        self.assertFalse((wt / "src").exists(), "a refused list creates nothing")

    def test_linked_worktree_keeps_commit_paths_unless_git_readonly(self):
        common = self.real(self.repo / ".git")
        _, argv = self.ok("bash", "--writable=src")
        self.assertIn(f"{common}/objects:{common}/objects", self.mounts(argv))
        _, argv = self.ok("bash", "--writable=src", "--git-readonly")
        self.assertNotIn(f"{common}/objects:{common}/objects", self.mounts(argv))

    def test_checkout_as_cwd_keeps_its_git_dir_writable_unless_git_readonly(self):
        repo = self.real(self.repo)
        rc, err, argv = self.wrap("bash", "--writable=src", cwd=self.repo)
        self.assertEqual(rc, 0, err)
        mounts = self.mounts(argv)
        self.assertIn(f"{repo}:{repo}:ro", mounts)
        self.assertIn(f"{repo}/.git:{repo}/.git", mounts)
        self.assertIn(f"{repo}/.git/config:{repo}/.git/config:ro", mounts)
        self.assertIn(f"{repo}/src:{repo}/src", mounts)
        rc, err, argv = self.wrap("bash", "--writable=src", "--git-readonly", cwd=self.repo)
        self.assertEqual(rc, 0, err)
        self.assertNotIn(f"{repo}/.git:{repo}/.git", self.mounts(argv))
        self.assertIn(f"{repo}/.git:{repo}/.git:ro", self.mounts(argv))

    def test_directory_without_git(self):
        plain = self.real(self.plain_dir)
        rc, err, argv = self.wrap("bash", "--writable=src", cwd=self.plain_dir)
        self.assertEqual(rc, 0, err)
        self.assertIn(f"{plain}:{plain}:ro", self.mounts(argv))
        self.assertIn(f"{plain}/src:{plain}/src", self.mounts(argv))


if __name__ == "__main__":
    unittest.main()
