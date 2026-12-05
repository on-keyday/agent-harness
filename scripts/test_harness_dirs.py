"""Tests for scripts/harness_dirs.sh, the shell side of harnessdirs."""

import os
import subprocess
import unittest

HELPER = os.path.join(os.path.dirname(os.path.abspath(__file__)), "harness_dirs.sh")


def resolve(home, **env):
    script = f'. "{HELPER}"; harness_dirs "$1"; printf "%s\\n" "$harness_cache_dir" "$harness_state_dir" "$harness_config_dir"'
    full = {"PATH": os.environ["PATH"], **env}
    out = subprocess.run(["bash", "-c", script, "bash", home], env=full, capture_output=True, text=True, check=True)
    return out.stdout.splitlines()


class HarnessDirsTests(unittest.TestCase):
    def test_defaults_under_home(self):
        self.assertEqual(resolve("/h"), ["/h/.cache/harness", "/h/.local/state/harness", "/h/.config/harness"])

    def test_xdg_cache_and_state_are_followed(self):
        got = resolve("/h", XDG_CACHE_HOME="/c", XDG_STATE_HOME="/s")
        self.assertEqual(got[:2], ["/c/harness", "/s/harness"])

    def test_a_relative_xdg_value_is_ignored(self):
        # The XDG spec: a relative path in these variables is invalid and ignored.
        got = resolve("/h", XDG_CACHE_HOME="rel", XDG_STATE_HOME="rel")
        self.assertEqual(got[:2], ["/h/.cache/harness", "/h/.local/state/harness"])

    def test_config_ignores_xdg_config_home(self):
        self.assertEqual(resolve("/h", XDG_CONFIG_HOME="/x")[2], "/h/.config/harness")


if __name__ == "__main__":
    unittest.main()
