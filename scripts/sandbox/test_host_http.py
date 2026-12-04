"""Offline regressions for HARNESS_SANDBOX_HOST_HTTP in agent-in-podman.sh.

The wrapper runs against a stub `podman` that records its argv, and the REAL
sandbox-connect-proxy (built once per run): its host-http-spec does the
validation and its host-pipe serves the sockets, exiting with the wrapper.
What the container does with them is measured, not tested here; see
docs/superpowers/specs/2026-12-04-sandbox-host-http-design.md §5.
"""

import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

from test_runtime import STUB, WRAPPER

REPO = WRAPPER.parent.parent.parent


@unittest.skipUnless(shutil.which("go"), "needs go to build sandbox-connect-proxy")
class HostHTTPTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls._bin = tempfile.TemporaryDirectory()
        cls.proxy = Path(cls._bin.name) / "sandbox-connect-proxy"
        subprocess.run(["go", "build", "-o", str(cls.proxy), "./cmd/sandbox-connect-proxy"],
                       cwd=REPO, check=True, capture_output=True)

    @classmethod
    def tearDownClass(cls):
        cls._bin.cleanup()

    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.tmp = Path(self._tmp.name)
        self.stubs = self.tmp / "stubs"
        self.stubs.mkdir()
        for name in ("podman", "systemd-run"):
            p = self.stubs / name
            p.write_text(STUB)
            p.chmod(0o755)
        hcli = self.stubs / "harness-cli"
        hcli.write_text("#!/bin/sh\nexit 0\n")
        hcli.chmod(0o755)
        self.runsc = self.tmp / "runsc"
        self.runsc.write_text("#!/bin/sh\nexit 0\n")
        self.runsc.chmod(0o755)
        self.wt = self.tmp / "wt"
        self.wt.mkdir()
        self.entry = self.tmp / "bash-in-podman.sh"
        self.entry.symlink_to(WRAPPER)
        self.log = self.tmp / "calls.log"

    def tearDown(self):
        self._tmp.cleanup()

    def run_wrapper(self, *args, spec=None, env_extra=None):
        env = {
            "PATH": f"{self.stubs}:/usr/bin:/bin",
            "TMPDIR": str(self.tmp),
            "HOME": str(self.tmp),
            "STUB_LOG": str(self.log),
            "HARNESS_SANDBOX_RUNSC": str(self.runsc),
            "HARNESS_SANDBOX_MEMORY": "none",
            "HARNESS_SANDBOX_RELAY_BIN": str(self.proxy),
            "STUB_IMAGE_INSPECT": "1",  # the image carries the host-http label
        }
        if spec is not None:
            env["HARNESS_SANDBOX_HOST_HTTP"] = spec
        env.update(env_extra or {})
        if self.log.exists():
            self.log.unlink()
        result = subprocess.run(
            [str(self.entry), "--allow-userns", *args],
            cwd=self.wt, env=env, stdin=subprocess.DEVNULL,
            capture_output=True, text=True, timeout=60,
        )
        calls = [json.loads(l) for l in self.log.read_text().splitlines()] if self.log.exists() else []
        argv = next((c[1:] for c in calls if c[0] == "podman" and "run" in c), None)
        return result, argv

    def ok(self, *args, **kw):
        result, argv = self.run_wrapper(*args, **kw)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIsNotNone(argv)
        return result, argv

    def refused(self, *args, contains, **kw):
        result, argv = self.run_wrapper(*args, **kw)
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIsNone(argv)
        self.assertIn(contains, result.stderr)
        self.assertEqual(self.hosthttp_dirs(), [], "a refusal must create nothing")
        return result

    def hosthttp_dirs(self):
        return sorted(self.tmp.glob("harness-sandbox-hosthttp.*"))

    @staticmethod
    def summary(stderr):
        return next(l for l in stderr.splitlines() if l.startswith("[agent-in-podman] agent="))

    @staticmethod
    def env_value(argv, name):
        return next((a.split("=", 1)[1] for a in argv if a.startswith(name + "=")), None)

    @staticmethod
    def socket_mounts(argv):
        return [argv[i + 1] for i, a in enumerate(argv)
                if a == "-v" and argv[i + 1].endswith(".sock") and ":/run/harness-host-http/" in argv[i + 1]]

    @staticmethod
    def runtime_flags(argv):
        g = argv[:argv.index("run")]
        return [g[i + 1] for i, a in enumerate(g) if a == "--runtime-flag"]

    def test_off_by_default(self):
        result, argv = self.ok()
        self.assertIsNone(self.env_value(argv, "SANDBOX_HOST_HTTP"))
        self.assertEqual(self.socket_mounts(argv), [])
        self.assertNotIn("host-http=", self.summary(result.stderr))

    def test_mounts_and_env(self):
        result, argv = self.ok(spec="9000,8090/v1/")
        self.assertEqual(self.env_value(argv, "SANDBOX_HOST_HTTP"), "8090/v1/,9000")
        # The directory is read from the mounts, not globbed: the reaper may
        # already have removed it once the (stub) container is gone.
        mounts = self.socket_mounts(argv)
        d = mounts[0].split(":", 1)[0].rsplit("/", 1)[0] if mounts else ""
        self.assertRegex(d, r"/harness-sandbox-hosthttp\.[^/]+$")
        self.assertEqual(mounts, [f"{d}/8090.sock:/run/harness-host-http/8090.sock",
                                  f"{d}/9000.sock:/run/harness-host-http/9000.sock"])
        self.assertIn(" host-http=8090/v1/,9000", self.summary(result.stderr))
        self.assertNotIn("--network", argv)

    def test_spaces_normalised(self):
        _, argv = self.ok(spec=" 8090 , 9000 ")
        self.assertEqual(self.env_value(argv, "SANDBOX_HOST_HTTP"), "8090,9000")

    def test_gvisor_gets_host_uds(self):
        _, argv = self.ok("--runtime=gvisor", spec="8090")
        self.assertEqual(self.runtime_flags(argv).count("host-uds=open"), 1)

    def test_runc_no_host_uds(self):
        _, argv = self.ok(spec="8090")
        self.assertNotIn("--runtime-flag", argv)

    def test_with_loopback_server_both(self):
        _, argv = self.ok(spec="8090", env_extra={"HARNESS_SERVER_CID": "ws:127.0.0.1:18542-7"})
        self.assertIn("pasta:-T,18542", argv)
        self.assertEqual(len(self.socket_mounts(argv)), 1)

    def test_with_omit_harness_cli(self):
        _, argv = self.ok("--omit-harness-cli", spec="8090")
        self.assertEqual(len(self.socket_mounts(argv)), 1)

    def test_refusals(self):
        cases = [
            ((("--no-firewall",), "8090", {}), "firewall=none"),
            ((("--firewall",), "8090", {}), "firewall=ip"),
            (((), "18080", {}), "egress proxy"),
            (((), "18081", {}), "credential injector"),
            (((), "18542", {"HARNESS_SERVER_CID": "ws:127.0.0.1:18542-7"}), "harness server"),
            (((), "080", {}), "080"),
            (((), "8090", {"HARNESS_SANDBOX_RELAY_BIN": "/nonexistent"}), "/nonexistent"),
        ]
        for (args, spec, env), contains in cases:
            with self.subTest(spec=spec, args=args, env=env):
                self.refused(*args, spec=spec, env_extra=env, contains=contains)

    def test_refuses_image_without_label(self):
        # An image built before this feature runs an entrypoint that leaves
        # /run/harness-host-http open to the agent: a raw pipe past the prefix.
        self.refused(spec="8090/v1/", env_extra={"STUB_IMAGE_INSPECT": ""}, contains="build.sh")

    def test_refuses_stale_host_binary(self):
        # A binary built before host-http-spec falls through to the proxy and
        # serves forever; the wrapper must not wait on it.
        stub = self.tmp / "old-proxy"
        stub.write_text("#!/bin/sh\nexec sleep 30\n")
        stub.chmod(0o755)
        result = self.refused(spec="8090", env_extra={"HARNESS_SANDBOX_RELAY_BIN": str(stub)}, contains="make build")
        self.assertIn(str(stub), result.stderr)

    def test_pipe_start_failure_cleans_up(self):
        stub = self.tmp / "proxy-stub"
        stub.write_text(f'#!/bin/sh\n[ "$1" = host-http-spec ] && exec {self.proxy} "$@"\n'
                        'echo "FATAL host-pipe: boom" >&2\nexit 1\n')
        stub.chmod(0o755)
        self.refused(spec="8090", env_extra={"HARNESS_SANDBOX_RELAY_BIN": str(stub)}, contains="boom")

    def test_archive_captures_host_http(self):
        from test_isolated_state import wait_for_run
        archive = self.tmp / "run archive"
        self.ok(spec="8090", env_extra={"HARNESS_SANDBOX_RUN_ARCHIVE": str(archive), "HARNESS_TASK_ID": "t1"})
        (run,) = archive.iterdir()
        wait_for_run(run)
        self.assertTrue((run / "host-http").is_dir())
        self.assertIn(f"capturing to {run}/host-http", (run / "host-pipe.log").read_text())

    def test_proxy_port_check_ignores_runner_env(self):
        # The container's proxy always listens on 18080: the wrapper does not
        # pass SANDBOX_PROXY_PORT in, so the runner's value must not move the check.
        result, argv = self.run_wrapper(env_extra={"SANDBOX_PROXY_PORT": "19000",
                                                   "HARNESS_SERVER_CID": "ws:127.0.0.1:18080-*"})
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIn("egress proxy", result.stderr)


if __name__ == "__main__":
    unittest.main()
