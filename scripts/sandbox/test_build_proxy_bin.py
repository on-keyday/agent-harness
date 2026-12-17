"""build.sh can take a prebuilt sandbox-connect-proxy instead of running `go build`.

The image build needs the CONNECT proxy next to the Containerfile. A machine
that has podman but no Go toolchain (a guest made to run the sandbox) builds
the image from a binary shipped to it, named by HARNESS_SANDBOX_PROXY_BIN.
`go` and `podman` here are stand-ins on PATH that record what they were asked.
"""
import os
import shutil
import stat
import subprocess
import tempfile
import unittest
from pathlib import Path

BUILD_SH = Path(__file__).resolve().parent / "build.sh"

FAKE_GO = """#!/bin/sh
touch "$FAKE_OUT/go-called"
out=""
while [ $# -gt 0 ]; do
  [ "$1" = "-o" ] && out="$2"
  shift
done
[ -n "$out" ] && printf 'built-by-go' > "$out"
"""

FAKE_PODMAN = """#!/bin/sh
printf '%s\\n' "$@" > "$FAKE_OUT/podman-args"
for last; do :; done
cp "$last/sandbox-connect-proxy" "$FAKE_OUT/ctx-proxy" 2>/dev/null
"""


def _exe(path: Path, text: str) -> None:
    path.write_text(text)
    path.chmod(path.stat().st_mode | stat.S_IXUSR)


class BuildProxyBinTest(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.tmp = Path(self._tmp.name)
        self.sandbox = self.tmp / "scripts" / "sandbox"
        self.sandbox.mkdir(parents=True)
        shutil.copy(BUILD_SH, self.sandbox / "build.sh")
        (self.sandbox / "Containerfile").write_text("FROM scratch\n")
        self.bin = self.tmp / "fakebin"
        self.bin.mkdir()
        _exe(self.bin / "go", FAKE_GO)
        _exe(self.bin / "podman", FAKE_PODMAN)
        self.out = self.tmp / "out"
        self.out.mkdir()
        self.prebuilt = self.tmp / "prebuilt-proxy"
        self.prebuilt.write_bytes(b"prebuilt-bytes")

    def tearDown(self):
        self._tmp.cleanup()

    def build(self, **env):
        e = {**os.environ, "PATH": f"{self.bin}:{os.environ['PATH']}", "FAKE_OUT": str(self.out)}
        e.pop("HARNESS_SANDBOX_PROXY_BIN", None)
        e.update(env)
        return subprocess.run(["bash", str(self.sandbox / "build.sh")],
                              capture_output=True, text=True, env=e, timeout=60)

    def test_prebuilt_proxy_is_copied_and_go_not_run(self):
        p = self.build(HARNESS_SANDBOX_PROXY_BIN=str(self.prebuilt))
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertFalse((self.out / "go-called").exists(), "go ran despite a prebuilt proxy")
        self.assertEqual((self.out / "ctx-proxy").read_bytes(), b"prebuilt-bytes")
        args = (self.out / "podman-args").read_text().split()
        self.assertEqual(args[:3], ["build", "-t", "harness-agent-sandbox:latest"])
        self.assertFalse((self.sandbox / "sandbox-connect-proxy").exists(),
                         "the copy was left in the build context")

    def test_missing_prebuilt_exits_2_naming_the_variable(self):
        p = self.build(HARNESS_SANDBOX_PROXY_BIN=str(self.tmp / "nope"))
        self.assertEqual(p.returncode, 2)
        self.assertIn("HARNESS_SANDBOX_PROXY_BIN", p.stderr)
        self.assertFalse((self.out / "podman-args").exists(), "podman ran after the refusal")

    def test_without_the_variable_go_is_still_used(self):
        p = self.build()
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertTrue((self.out / "go-called").exists())
        self.assertEqual((self.out / "ctx-proxy").read_bytes(), b"built-by-go")


if __name__ == "__main__":
    unittest.main()
