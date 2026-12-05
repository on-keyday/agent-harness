"""Tests for scripts/check_home_dirs.py, and the tree run that enforces it."""

import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import check_home_dirs as chd  # noqa: E402


class NameRuleTests(unittest.TestCase):
    def test_a_sibling_of_harness_is_refused(self):
        found = chd.violations("scripts/sandbox/toolchains.json", '"path": "{HOME}/.cache/harness-sandbox/go-build"')
        self.assertEqual(len(found), 1, found)
        self.assertIn("harness-sandbox", found[0])

    def test_nested_under_harness_passes(self):
        self.assertEqual(chd.violations("docs/x.md", "kept in ~/.cache/harness/sandbox/go-build"), [])
        self.assertEqual(chd.violations("scripts/kvm-runner/kvm-runner.py", 'default="~/.config/harness/agent-token"'), [])

    def test_a_foreign_programs_own_directory_passes(self):
        self.assertEqual(chd.violations("scripts/sandbox/agent-in-podman.sh", '"$HOME_DIR/.local/share/opencode"'), [])

    def test_an_unknown_name_is_refused_in_docs_too(self):
        found = chd.violations("README.md", "records go to ~/.local/state/mytool")
        self.assertEqual(len(found), 1, found)
        self.assertIn("mytool", found[0])

    def test_join_forms_are_read(self):
        self.assertEqual(len(chd.violations("runner/x.go", 'filepath.Join(home, ".config", "harness-x")')), 1)
        self.assertEqual(len(chd.violations("runner/x.py", 'os.path.join(h, ".local", "state", "foo")')), 1)
        self.assertEqual(chd.violations("runner/x.go", 'filepath.Join(home, ".config", "harness")'), [])

    def test_a_parameter_expansion_before_the_name_is_read(self):
        found = chd.violations("docs/x.md", "`${XDG_STATE_HOME:-~/.local/state}/harness-sandbox/codex/`")
        self.assertEqual(len(found), 1, found)

    def test_a_closing_brace_or_full_stop_is_not_part_of_the_name(self):
        self.assertEqual(chd.violations("scripts/x.sh", 'C="${C:-${HOME}/.cache/brgen-kit}"'), [])
        self.assertEqual(chd.violations("docs/x.md", "kept in ~/.config/harness."), [])

    def test_the_check_and_its_tests_are_not_read(self):
        # Both spell the shapes they refuse.
        for path in ("scripts/check_home_dirs.py", "scripts/test_check_home_dirs.py"):
            self.assertEqual(chd.violations(path, "os.UserCacheDir() ~/.cache/harness-x"), [])

    def test_dated_records_are_not_read(self):
        self.assertEqual(chd.violations("docs/superpowers/specs/2026-01-01-x.md", "~/.cache/harness-sandbox"), [])


class ResolverRuleTests(unittest.TestCase):
    def test_a_root_resolved_outside_the_helpers_is_refused(self):
        for path, text in (("runner/x.go", "d, _ := os.UserCacheDir()"),
                           ("scripts/x.sh", 'base="${XDG_STATE_HOME:-/var/empty}"'),
                           ("scripts/x.py", "os.environ.get('LOCALAPPDATA')")):
            with self.subTest(text=text):
                found = chd.violations(path, text)
                self.assertEqual(len(found), 1, found)
                self.assertIn("helper", found[0])

    def test_the_helpers_resolve(self):
        self.assertEqual(chd.violations("harnessdirs/harnessdirs.go", "d, err := os.UserCacheDir()"), [])
        self.assertEqual(chd.violations("scripts/harness_dirs.sh", 'x="${XDG_CACHE_HOME:-}"'), [])

    def test_a_test_may_set_the_variables(self):
        self.assertEqual(chd.violations("scripts/sandbox/test_x.py", "env.update(XDG_STATE_HOME=str(tmp))"), [])
        self.assertEqual(chd.violations("runner/x_test.go", 't.Setenv("XDG_CACHE_HOME", d)'), [])


class LiteralRuleTests(unittest.TestCase):
    def test_a_literal_cache_or_state_root_in_code_is_refused(self):
        # It skips XDG_CACHE_HOME / XDG_STATE_HOME, so the helper's answer and
        # this path part ways on a host that sets them.
        for text in ('d="$HOME/.cache/harness/x"', "p = '~/.local/state/harness/y'"):
            with self.subTest(text=text):
                found = chd.violations("scripts/x.sh", text)
                self.assertEqual(len(found), 1, found)
                self.assertIn("XDG", found[0])

    def test_docs_and_the_config_root_may_be_literal(self):
        self.assertEqual(chd.violations("docs/sandbox-features.md", "under ~/.cache/harness/sandbox"), [])
        self.assertEqual(chd.violations("scripts/x.sh", 'f="$HOME/.config/harness/token"'), [])


class TreeTests(unittest.TestCase):
    def test_the_tree_is_clean(self):
        found = chd.tree_violations(chd.repo_root())
        self.assertEqual(found, [], "\n" + "\n".join(found))


if __name__ == "__main__":
    unittest.main()
