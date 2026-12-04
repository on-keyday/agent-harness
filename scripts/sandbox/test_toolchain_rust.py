"""The shipped `rust` entry of toolchains.json, resolved against a fake host.

The probe asks rustc for its sysroot from `/`, so a rust-toolchain.toml in the
task's tree (which the agent writes) never picks the toolchain, and finds rustc
under CARGO_HOME/bin when the runner's PATH lacks it (a systemd service's PATH
usually does).
"""

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
CONFIG = HERE / "toolchains.json"
HELPER = HERE / "toolchain.py"


class RustToolchainTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.tmp = Path(temp.name)
        self.sysroot = self.tmp / "rustup/toolchains/stable"
        (self.sysroot / "bin").mkdir(parents=True)
        self.cargo_home = self.tmp / "cargo"
        (self.cargo_home / "registry").mkdir(parents=True)
        (self.cargo_home / "bin").mkdir()
        self.cwd_log = self.tmp / "rustc-cwd"
        rustc = self.cargo_home / "bin/rustc"
        rustc.write_text("#!/bin/sh\n"
                         f"pwd > {self.cwd_log}\n"
                         f"echo \"$RUSTUP_AUTO_INSTALL\" >> {self.cwd_log}\n"
                         f"echo {self.sysroot}\n")
        rustc.chmod(0o755)
        # A tree with its own rust-toolchain.toml, as the agent could leave it.
        self.tree = self.tmp / "tree"
        self.tree.mkdir()
        (self.tree / "rust-toolchain.toml").write_text('[toolchain]\nchannel = "nightly-2099-01-01"\n')

    def resolve(self, path_has_rustc=False):
        path = "/usr/bin:/bin"
        if path_has_rustc:
            path = f"{self.cargo_home}/bin:{path}"
        env = {"PATH": path, "HOME": str(self.tmp), "CARGO_HOME": str(self.cargo_home)}
        result = subprocess.run([sys.executable, str(HELPER), "--config", str(CONFIG), "--name", "rust",
                                 "--container-path", "/usr/bin:/bin"],
                                cwd=self.tree, env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual(result.returncode, 0, result.stderr)
        return [t for t in result.stdout.split("\0") if t]

    def test_mounts_sysroot_and_registry_readonly(self):
        tokens = self.resolve()
        self.assertIn(f"{self.sysroot}:{self.sysroot}:ro", tokens)
        self.assertIn(f"{self.cargo_home}/registry:{self.cargo_home}/registry:ro", tokens)
        self.assertFalse([t for t in tokens if t.endswith(":rw")], tokens)
        self.assertIn(f"CARGO_HOME={self.cargo_home}", tokens)
        self.assertIn("CARGO_NET_OFFLINE=true", tokens)
        self.assertIn(f"PATH={self.sysroot}/bin:/usr/bin:/bin", tokens)

    def test_cpu_limit_becomes_cargo_build_jobs(self):
        env = {"PATH": "/usr/bin:/bin", "HOME": str(self.tmp), "CARGO_HOME": str(self.cargo_home)}
        for extra, want in ((("--cpus", "2"), ["CARGO_BUILD_JOBS=2"]), ((), [])):
            with self.subTest(extra=extra):
                result = subprocess.run([sys.executable, str(HELPER), "--config", str(CONFIG), "--name", "rust", *extra],
                                        cwd=self.tree, env=env, capture_output=True, text=True, timeout=60)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual([t for t in result.stdout.split("\0") if t.startswith("CARGO_BUILD_JOBS=")], want)

    def test_probe_ignores_the_trees_toolchain_file(self):
        self.resolve(path_has_rustc=True)
        cwd, auto_install = self.cwd_log.read_text().splitlines()
        self.assertEqual(cwd, "/")
        self.assertEqual(auto_install, "0")

    def test_rustup_wins_over_a_system_rustc_on_path(self):
        system = self.tmp / "sysbin"
        system.mkdir()
        (system / "rustc").write_text("#!/bin/sh\necho /usr\n")
        (system / "rustc").chmod(0o755)
        env = {"PATH": f"{system}:/usr/bin:/bin", "HOME": str(self.tmp), "CARGO_HOME": str(self.cargo_home)}
        result = subprocess.run([sys.executable, str(HELPER), "--config", str(CONFIG), "--name", "rust"],
                                cwd=self.tree, env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(f"{self.sysroot}:{self.sysroot}:ro", result.stdout.split("\0"))

    def test_a_system_sysroot_is_refused(self):
        # A distribution rust answers /usr: mounting that over the image's /usr
        # would replace the container's own system.
        (self.cargo_home / "bin/rustc").unlink()
        system = self.tmp / "sysbin"
        system.mkdir()
        (system / "rustc").write_text("#!/bin/sh\necho /usr\n")
        (system / "rustc").chmod(0o755)
        env = {"PATH": f"{system}:/usr/bin:/bin", "HOME": str(self.tmp), "CARGO_HOME": str(self.cargo_home)}
        result = subprocess.run([sys.executable, str(HELPER), "--config", str(CONFIG), "--name", "rust"],
                                cwd=self.tree, env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual(result.returncode, 2, result.stdout)
        self.assertNotIn("/usr:/usr", result.stdout)

    def test_missing_registry_is_a_refusal(self):
        (self.cargo_home / "registry").rmdir()
        env = {"PATH": "/usr/bin:/bin", "HOME": str(self.tmp), "CARGO_HOME": str(self.cargo_home)}
        result = subprocess.run([sys.executable, str(HELPER), "--config", str(CONFIG), "--name", "rust"],
                                cwd=self.tree, env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual(result.returncode, 2)
        self.assertIn("registry", result.stderr)


if __name__ == "__main__":
    unittest.main()
