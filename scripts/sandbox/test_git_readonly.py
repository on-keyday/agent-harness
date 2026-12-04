"""Offline regressions for --git-readonly.

The container may read every git directory it is given and write none of them:
the agent's changes stay uncommitted in the worktree, for the host to read and
commit. See "git directories" in docs/sandbox-security.md.
"""

import os
import unittest
from pathlib import Path

import test_history_window as thw


class GitReadonlyTests(unittest.TestCase):
    setUp = thw.WrapperTests.setUp
    wrap = thw.WrapperTests.wrap
    ok = thw.WrapperTests.ok

    @staticmethod
    def mounts(argv):
        return [argv[i + 1] for i, a in enumerate(argv) if a == "-v"]

    @staticmethod
    def summary(err):
        return next(l for l in err.splitlines() if l.startswith("[agent-in-podman] agent="))

    def real(self, p):
        return Path(os.path.realpath(p))

    def writable_under(self, argv, top):
        """Host paths under top that are mounted without :ro."""
        top = str(top)
        out = []
        for m in self.mounts(argv):
            host = m.split(":", 1)[0]
            if (host == top or host.startswith(top + "/")) and not m.endswith(":ro"):
                out.append(m)
        return out

    def test_linked_worktree_mounts_no_git_directory_writable(self):
        err, argv = self.ok("bash", "--git-readonly")
        common, wt = self.real(self.repo / ".git"), self.real(self.wt)
        self.assertIn(f"{common}:{common}:ro", self.mounts(argv))
        self.assertEqual(self.writable_under(argv, common), [])
        self.assertIn(f"{wt}:{wt}", self.mounts(argv), "the worktree itself stays writable")
        self.assertIn(f"{wt}/.git:{wt}/.git:ro", self.mounts(argv))
        self.assertIn(" git=ro", self.summary(err))

    def test_without_the_flag_commit_paths_stay_writable(self):
        err, argv = self.ok("bash")
        common = self.real(self.repo / ".git")
        self.assertIn(f"{common}/objects:{common}/objects", self.mounts(argv))
        self.assertIn(f"{common}/refs:{common}/refs", self.mounts(argv))
        self.assertNotIn(" git=", self.summary(err))

    def test_checkout_as_cwd_gets_its_git_dir_readonly(self):
        # NoWorktree mode: the cwd is the checkout, its .git a directory in it.
        rc, err, argv = self.wrap("bash", "--git-readonly", cwd=self.repo)
        self.assertEqual(rc, 0, err)
        repo = self.real(self.repo)
        mounts = self.mounts(argv)
        self.assertIn(f"{repo}:{repo}", mounts)
        ro = f"{repo}/.git:{repo}/.git:ro"
        self.assertIn(ro, mounts)
        self.assertGreater(mounts.index(ro), mounts.index(f"{repo}:{repo}"),
                           "the read-only .git must be mounted over the writable checkout")
        self.assertIn(" git=ro", self.summary(err))

    def test_directory_without_git_runs_and_says_so(self):
        rc, err, argv = self.wrap("bash", "--git-readonly", cwd=self.plain_dir)
        self.assertEqual(rc, 0, err)
        self.assertIn(" git=none", self.summary(err))


if __name__ == "__main__":
    unittest.main()
