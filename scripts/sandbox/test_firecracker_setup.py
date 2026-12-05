"""Offline regressions for scripts/sandbox/firecracker-setup.sh.

curl is a stub serving prepared files by name, so nothing is downloaded; the
release tarball and the kernel are fakes with checksums made here (the
kernel's pin is overridden through the script's test seam).
"""

import hashlib
import io
import os
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "firecracker-setup.sh"
VERSION = "v1.18.0"
ARCH = os.uname().machine


class FirecrackerSetupTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.tmp = Path(self._tmp.name)
        self.home = self.tmp / "home"
        self.home.mkdir()
        self.serve = self.tmp / "serve"
        self.serve.mkdir()
        self.bin = self.tmp / "bin"
        self.bin.mkdir()
        self.curl_log = self.tmp / "curl.log"
        # The commands the script runs, from the host, and stubs for the rest.
        for tool in ("bash", "sed", "awk", "grep", "cut", "tail", "head", "mktemp", "mkdir", "chmod", "mv", "cat",
                     "readlink", "dirname", "id", "sha256sum", "tar", "gzip", "install", "rm", "uname", "env", "printf"):
            real = shutil.which(tool)
            if real:
                (self.bin / tool).symlink_to(real)
        self.stub("curl", f"#!{sys.executable}\nimport os, shutil, sys\n"
                          f"open({str(self.curl_log)!r}, 'a').write(sys.argv[-1] + '\\n')\n"
                          "out = sys.argv[sys.argv.index('-o') + 1]\n"
                          f"src = os.path.join({str(self.serve)!r}, os.path.basename(sys.argv[-1]))\n"
                          "sys.exit(22) if not os.path.exists(src) else shutil.copy(src, out)\n")
        for tool in ("pasta", "nft", "unshare", "nsenter", "ip", "mkfs.ext4", "debugfs", "e2fsck", "dumpe2fs"):
            self.stub(tool, "#!/bin/sh\nexit 0\n")
        self.stub("podman", "#!/bin/sh\n[ \"$1 $2\" = 'image exists' ] && exit ${IMAGE_RC:-0}\nexit 0\n")
        self.kvm = self.tmp / "kvm"
        self.kvm.write_text("")
        self.lsm = self.tmp / "lsm"
        self.lsm.write_text("lockdown,capability,landlock,yama\n")
        self.vm_bins = {}
        for key in ("HARNESS_SANDBOX_VM_BIN", "HARNESS_SANDBOX_VM_INIT", "HARNESS_SANDBOX_RELAY_BIN"):
            p = self.tmp / key.lower()
            p.write_text("#!/bin/sh\n")
            p.chmod(0o755)
            self.vm_bins[key] = str(p)
        self.release()
        kernel = self.serve / "vmlinux-6.1.155"
        kernel.write_bytes(b"fake kernel")
        self.kernel_sha = hashlib.sha256(b"fake kernel").hexdigest()

    def tearDown(self):
        self._tmp.cleanup()

    def stub(self, name, body):
        p = self.bin / name
        p.write_text(body)
        p.chmod(0o755)

    def release(self, tamper=False):
        name = f"firecracker-{VERSION}-{ARCH}"
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w:gz") as t:
            data = f"#!/bin/sh\necho 'Firecracker {VERSION}'\n".encode()
            info = tarfile.TarInfo(f"release-{VERSION}-{ARCH}/{name}")
            info.size, info.mode = len(data), 0o755
            t.addfile(info, io.BytesIO(data))
        tgz = buf.getvalue()
        (self.serve / f"{name}.tgz").write_bytes(tgz)
        sha = hashlib.sha256(tgz + (b"x" if tamper else b"")).hexdigest()
        (self.serve / f"{name}.tgz.sha256.txt").write_text(f"{sha}  {name}.tgz\n")

    def run_setup(self, *args, env=None):
        e = {"HOME": str(self.home), "PATH": str(self.bin), "XDG_STATE_HOME": str(self.tmp / "state"),
             "XDG_CACHE_HOME": str(self.tmp / "cache"), "HARNESS_SANDBOX_KVM": str(self.kvm),
             "SANDBOX_FC_SETUP_TEST_LSM": str(self.lsm), "SANDBOX_FC_SETUP_TEST_KERNEL_SHA256": self.kernel_sha,
             **self.vm_bins}
        e.update(env or {})
        return subprocess.run(["bash", str(SCRIPT), *args], env=e, capture_output=True, text=True, timeout=60)

    def dest(self):
        return self.tmp / "state/harness/sandbox/firecracker" / VERSION

    def conf(self):
        return self.home / ".config/harness/sandbox.conf"

    def curls(self):
        return self.curl_log.read_text().splitlines() if self.curl_log.exists() else []

    def test_install_configures_and_is_ready(self):
        r = self.run_setup()
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn("ready:", r.stdout)
        self.assertTrue(os.access(self.dest() / "firecracker", os.X_OK))
        self.assertEqual((self.dest() / "vmlinux-6.1.155").read_bytes(), b"fake kernel")
        conf = self.conf().read_text()
        self.assertIn(str(self.dest() / "firecracker"), conf)
        self.assertIn(str(self.dest() / "vmlinux-6.1.155"), conf)
        self.assertEqual(len(self.curls()), 3, self.curls())
        r = self.run_setup()
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual(len(self.curls()), 3, "downloaded again")
        self.assertIn("already at", r.stdout)

    def test_release_checksum_mismatch_installs_nothing(self):
        self.release(tamper=True)
        r = self.run_setup()
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn("checksum mismatch", r.stderr)
        self.assertFalse((self.dest() / "firecracker").exists())
        self.assertFalse(self.conf().exists())

    def test_kernel_pin_mismatch_installs_nothing(self):
        r = self.run_setup(env={"SANDBOX_FC_SETUP_TEST_KERNEL_SHA256": "0" * 64})
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn("checksum mismatch", r.stderr)
        self.assertFalse((self.dest() / "vmlinux-6.1.155").exists())

    def test_check_lists_every_missing_and_changes_nothing(self):
        (self.bin / "pasta").unlink()
        (self.bin / "nft").unlink()
        self.kvm.chmod(0)
        self.lsm.write_text("lockdown,capability,yama\n")
        r = self.run_setup("--check", env={"IMAGE_RC": "1"})
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        for word in ("firecracker:", "guest kernel:", "kvm", "pasta:", "nft:", "Landlock", "image harness-agent-sandbox"):
            self.assertIn(word, r.stdout)
        self.assertEqual(self.curls(), [])
        self.assertFalse(self.conf().exists())
        self.assertFalse(self.dest().exists())

    def test_existing_setting_kept_without_force(self):
        other = self.tmp / "my-firecracker"
        other.write_text("#!/bin/sh\n")
        other.chmod(0o755)
        self.conf().parent.mkdir(parents=True)
        self.conf().write_text(f"# mine\nHARNESS_SANDBOX_MEMORY=4g\nHARNESS_SANDBOX_FIRECRACKER={other}\n")
        r = self.run_setup()
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        conf = self.conf().read_text()
        self.assertIn(f"HARNESS_SANDBOX_FIRECRACKER={other}", conf)
        self.assertIn("kept HARNESS_SANDBOX_FIRECRACKER", r.stdout)
        self.assertIn("HARNESS_SANDBOX_MEMORY=4g", conf)
        r = self.run_setup("--force")
        conf = self.conf().read_text()
        self.assertIn(str(self.dest() / "firecracker"), conf)
        self.assertNotIn(str(other), conf)
        self.assertIn("# mine\nHARNESS_SANDBOX_MEMORY=4g\n", conf)
        self.assertEqual(conf.count("HARNESS_SANDBOX_FIRECRACKER="), 1)


if __name__ == "__main__":
    unittest.main()
