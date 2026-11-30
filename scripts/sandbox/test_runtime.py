"""Offline regressions for agent-in-podman.sh --runtime (runc | gvisor).

The wrapper runs against stub `podman` / `systemd-run` executables that record
their argv instead of starting anything, so what is checked is the command line
the wrapper would exec and the refusals it makes before that. What gVisor itself
does with that command line is measured, not tested here; see
docs/superpowers/specs/2026-11-29-sandbox-gvisor-runtime-design.md §2.
"""

import json
import os
import re
import subprocess
import tempfile
import unittest
from pathlib import Path

WRAPPER = Path(__file__).resolve().parent / "agent-in-podman.sh"

STUB = """#!/usr/bin/env python3
import json, os, sys
with open(os.environ["STUB_LOG"], "a") as f:
    f.write(json.dumps([os.path.basename(sys.argv[0])] + sys.argv[1:]) + "\\n")
if sys.argv[0].endswith("systemd-run"):
    rc = int(os.environ.get("STUB_SYSTEMD_RC", "0"))
    # The wrapper's probe reads memory.max back from inside the scope; the stub
    # answers for it (the podman exec carries no `sh`).
    if rc == 0 and "sh" in sys.argv[1:]:
        print(os.environ.get("STUB_MEMORY_MAX", "3221225472"))
    sys.exit(rc)
sys.exit(0)
"""


class RuntimeTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.tmp = Path(self._tmp.name)
        self.stubs = self.tmp / "stubs"
        self.stubs.mkdir()
        for name in ("podman", "systemd-run"):
            p = self.stubs / name
            p.write_text(STUB)
            p.chmod(0o755)
        # The runner always puts harness-cli on PATH; without one the wrapper's
        # bridge lookup exits under `set -e` before reaching anything tested here.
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

    def run_wrapper(self, *args, env_extra=None, drop=()):
        env = {
            "PATH": f"{self.stubs}:/usr/bin:/bin",
            "TMPDIR": str(self.tmp),
            "HOME": str(self.tmp),
            "STUB_LOG": str(self.log),
            "HARNESS_SANDBOX_RUNSC": str(self.runsc),
        }
        if "XDG_RUNTIME_DIR" in os.environ:
            env["XDG_RUNTIME_DIR"] = os.environ["XDG_RUNTIME_DIR"]
        env.update(env_extra or {})
        for k in drop:
            env.pop(k, None)
        result = subprocess.run(
            [str(self.entry), "--allow-userns", *args],
            cwd=self.wt, env=env, stdin=subprocess.DEVNULL,
            capture_output=True, text=True, timeout=60,
        )
        calls = [json.loads(l) for l in self.log.read_text().splitlines()] if self.log.exists() else []
        return result, calls

    @staticmethod
    def podman_run(calls):
        """The argv of the `podman … run` the wrapper execs (podman's own argv, without argv[0])."""
        for c in calls:
            argv = c
            if c[0] == "systemd-run":
                if "--" not in c:
                    continue
                argv = c[c.index("--") + 1:]
            if argv[0] == "podman" and "run" in argv:
                return argv[1:]
        return None

    @staticmethod
    def global_flags(argv):
        return argv[:argv.index("run")]

    def refused(self, *args, **kw):
        result, calls = self.run_wrapper(*args, **kw)
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIsNone(self.podman_run(calls), calls)
        return result

    @staticmethod
    def summary(stderr):
        return next(l for l in stderr.splitlines() if l.startswith("[agent-in-podman] agent="))

    @staticmethod
    def masked(argv):
        return [re.sub(r"/sandbox-(cid|proxy-)[^:]*", "/<tmp>", a) for a in argv]

    # --- runc (the default) is unchanged ---------------------------------

    def test_default_is_runc_and_unchanged(self):
        result, calls = self.run_wrapper()
        self.assertEqual(result.returncode, 0, result.stderr)
        argv = self.podman_run(calls)
        self.assertEqual(argv[0], "run")
        self.assertNotIn("--runtime", argv)
        self.assertNotIn("--runtime-flag", argv)
        self.assertFalse(any(a.startswith("--cgroup-manager") for a in argv))
        self.assertIn("--memory", argv)
        self.assertEqual(argv[argv.index("--memory") + 1], "3g")
        self.assertEqual(argv[argv.index("--memory-swap") + 1], "3g")
        self.assertFalse([c for c in calls if c[0] == "systemd-run"])

    def test_runtime_runc_explicit_same_as_default(self):
        _, default_calls = self.run_wrapper()
        self.log.unlink()
        result, calls = self.run_wrapper("--runtime=runc")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.masked(self.podman_run(calls)), self.masked(self.podman_run(default_calls)))

    # --- refusals ----------------------------------------------------------

    def test_unknown_runtime_refused(self):
        result = self.refused("--runtime=kata")
        self.assertTrue(result.stderr.startswith("[agent-in-podman] --runtime"), result.stderr)

    def test_empty_runtime_refused(self):
        self.refused("--runtime=")

    def test_contradicting_runtimes_refused(self):
        result = self.refused("--runtime=runc", "--runtime=gvisor")
        self.assertIn("contradict", result.stderr)

    def test_gvisor_missing_runsc_refused(self):
        result = self.refused("--runtime=gvisor", drop=("HARNESS_SANDBOX_RUNSC",))
        self.assertIn("HARNESS_SANDBOX_RUNSC", result.stderr)

    def test_gvisor_ip_firewall_refused(self):
        result = self.refused("--runtime=gvisor", "--firewall")
        self.assertIn("ipset", result.stderr)

    # --- gVisor argv -----------------------------------------------------

    def test_gvisor_proxy_flags(self):
        result, calls = self.run_wrapper("--runtime=gvisor", env_extra={"HARNESS_SANDBOX_MEMORY": "none"})
        self.assertEqual(result.returncode, 0, result.stderr)
        argv = self.podman_run(calls)
        g = self.global_flags(argv)
        self.assertEqual(g[g.index("--runtime") + 1], str(self.runsc.resolve()))
        flags = [g[i + 1] for i, a in enumerate(g) if a == "--runtime-flag"]
        self.assertIn("ignore-cgroups", flags)
        self.assertIn("net-raw", flags)
        self.assertNotIn("host-uds=open", flags)
        run = argv[argv.index("run"):]
        self.assertIn("SANDBOX_RUNTIME=gvisor", run)
        self.assertEqual(run[run.index("SANDBOX_RUNTIME=gvisor") - 1], "--env")
        self.assertNotIn("--memory", run)

    def test_gvisor_no_firewall(self):
        result, calls = self.run_wrapper("--runtime=gvisor", "--no-firewall",
                                         env_extra={"HARNESS_SANDBOX_MEMORY": "none"})
        self.assertEqual(result.returncode, 0, result.stderr)
        argv = self.podman_run(calls)
        self.assertNotIn("net-raw", argv)
        self.assertFalse([a for a in argv if a.startswith("SANDBOX_FIREWALL")])

    def test_log_line_names_runtime(self):
        result, _ = self.run_wrapper("--runtime=gvisor", env_extra={"HARNESS_SANDBOX_MEMORY": "none"})
        self.assertIn(" runtime=gvisor", self.summary(result.stderr))
        self.log.unlink()
        result, _ = self.run_wrapper()
        self.assertIn(" runtime=runc", self.summary(result.stderr))

    # --- gVisor memory bound: a systemd scope ---------------------------------

    def systemd_calls(self, calls):
        return [c[1:] for c in calls if c[0] == "systemd-run"]

    def scope_call(self, calls):
        return next(c for c in self.systemd_calls(calls) if "podman" in c)

    @staticmethod
    def own_unit():
        for line in Path("/proc/self/cgroup").read_text().splitlines():
            if line.startswith("0::"):
                last = line.rsplit("/", 1)[-1]
                return last if last.endswith(".service") else None
        return None

    def test_gvisor_probe_runs_first(self):
        result, calls = self.run_wrapper("--runtime=gvisor")
        self.assertEqual(result.returncode, 0, result.stderr)
        probe = self.systemd_calls(calls)[0]
        self.assertEqual(probe[:4], ["--user", "--scope", "--quiet", "--collect"])
        self.assertIn("MemoryMax=3G", probe)
        self.assertNotIn("podman", probe)

    def test_gvisor_unenforced_bound_refused(self):
        # A user manager without the memory controller takes MemoryMax= and
        # enforces nothing: memory.max reads "max" (or the file is absent).
        for readback in ("max", ""):
            with self.subTest(readback=readback):
                result = self.refused("--runtime=gvisor", env_extra={"STUB_MEMORY_MAX": readback})
                self.assertIn("HARNESS_SANDBOX_MEMORY=none", result.stderr)

    def test_gvisor_scope_wraps_podman(self):
        result, calls = self.run_wrapper("--runtime=gvisor")
        self.assertEqual(result.returncode, 0, result.stderr)
        sc = self.scope_call(calls)
        self.assertEqual(sc[:4], ["--user", "--scope", "--quiet", "--collect"])
        head, tail = sc[:sc.index("--")], sc[sc.index("--") + 1:]
        self.assertIn("MemoryMax=3G", head)
        self.assertEqual(head[head.index("MemoryMax=3G") - 1], "-p")
        self.assertIn("MemorySwapMax=0", head)
        self.assertEqual(tail[:2], ["podman", "--cgroup-manager=cgroupfs"])
        self.assertIn("--runtime", self.global_flags(tail))
        self.assertNotIn("--memory", tail)

    def test_gvisor_scope_binding_follows_own_cgroup(self):
        result, calls = self.run_wrapper("--runtime=gvisor")
        self.assertEqual(result.returncode, 0, result.stderr)
        sc = self.scope_call(calls)
        head = sc[:sc.index("--")]
        unit = self.own_unit()
        if unit:
            self.assertIn(f"BindsTo={unit}", head)
            self.assertIn(f"After={unit}", head)
            self.assertIn(f" bind={unit}", self.summary(result.stderr))
        else:
            self.assertFalse([a for a in head if a.startswith(("BindsTo=", "After="))])
            self.assertIn(" bind=none", self.summary(result.stderr))

    def test_gvisor_memory_units_converted(self):
        for given, want in (("512m", "MemoryMax=512M"), ("1073741824", "MemoryMax=1073741824"), ("2G", "MemoryMax=2G")):
            with self.subTest(given=given):
                if self.log.exists():
                    self.log.unlink()
                result, calls = self.run_wrapper("--runtime=gvisor", env_extra={"HARNESS_SANDBOX_MEMORY": given})
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn(want, self.scope_call(calls))

    def test_gvisor_bad_memory_refused(self):
        for given in ("3GB", "3gi", "-1"):
            with self.subTest(given=given):
                result = self.refused("--runtime=gvisor", env_extra={"HARNESS_SANDBOX_MEMORY": given})
                self.assertIn(given, result.stderr)

    def test_gvisor_probe_failure_refused(self):
        result = self.refused("--runtime=gvisor", env_extra={"STUB_SYSTEMD_RC": "1"})
        self.assertIn("HARNESS_SANDBOX_MEMORY=none", result.stderr)

    def test_gvisor_memory_none_no_scope(self):
        result, calls = self.run_wrapper("--runtime=gvisor", env_extra={"HARNESS_SANDBOX_MEMORY": "none"})
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(self.systemd_calls(calls))
        self.assertFalse(any(a.startswith("--cgroup-manager") for a in self.podman_run(calls)))

    def test_runc_never_scoped(self):
        result, calls = self.run_wrapper()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(self.systemd_calls(calls))


    # --- a harness server on the host's loopback ----------------------------
    # In the container 127.0.0.1 is its own loopback; what pasta does with these
    # flags was measured (README "A server on the host's loopback"), not here.

    LOOP = "ws:127.0.0.1:18542-7"

    def run_cid(self, cid, *args):
        if self.log.exists():
            self.log.unlink()
        result, calls = self.run_wrapper(*args, env_extra={
            "HARNESS_SERVER_CID": cid, "HARNESS_SANDBOX_MEMORY": "none"})
        return result, self.podman_run(calls)

    @staticmethod
    def network(argv):
        return [argv[i + 1] for i, a in enumerate(argv) if a == "--network"]

    @staticmethod
    def env_value(argv, name):
        return next((a.split("=", 1)[1] for a in argv if a.startswith(name + "=")), None)

    def test_runc_loopback_server_forwards_its_one_port(self):
        for cid, want in ((self.LOOP, "pasta:-T,18542"),
                          ("udp:127.0.0.1:18542-7", "pasta:-U,18542"),
                          ("ws:localhost:18542-*", "pasta:-T,18542")):
            with self.subTest(cid=cid):
                result, argv = self.run_cid(cid)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(self.network(argv), [want])
                self.assertEqual(self.env_value(argv, "HARNESS_SERVER_CID"), cid,
                                 "under runc the CID is handed over unchanged")
                self.assertIn(" server-forward=", self.summary(result.stderr))

    def test_lan_server_gets_no_network_flag(self):
        result, argv = self.run_cid("ws:192.0.2.10:8539-*")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.network(argv), [])
        self.assertEqual(self.env_value(argv, "HARNESS_SERVER_CID"), "ws:192.0.2.10:8539-*")
        self.assertNotIn("server-forward=", self.summary(result.stderr))

    def test_loopback_port_of_the_proxy_refused(self):
        if self.log.exists():
            self.log.unlink()
        result = self.refused(env_extra={"HARNESS_SERVER_CID": "ws:127.0.0.1:18080-*"})
        self.assertIn("egress proxy", result.stderr)

    def test_gvisor_loopback_server_maps_an_address(self):
        result, argv = self.run_cid(self.LOOP, "--runtime=gvisor")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.network(argv), ["pasta:--map-host-loopback,169.254.1.3"])
        self.assertEqual(self.env_value(argv, "HARNESS_SERVER_CID"), "ws:169.254.1.3:18542-7")
        # The firewall's carve-out is what limits that address to one port.
        self.assertEqual(self.env_value(argv, "SANDBOX_SERVER_IP"), "169.254.1.3")
        self.assertEqual(self.env_value(argv, "SANDBOX_SERVER_PORT"), "18542")

    def test_gvisor_loopback_without_firewall_maps_nothing(self):
        # The mapped address reaches every host-loopback port; with no firewall
        # nothing would limit it to the server's.
        result, argv = self.run_cid(self.LOOP, "--runtime=gvisor", "--no-firewall")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.network(argv), [])
        self.assertEqual(self.env_value(argv, "HARNESS_SERVER_CID"), self.LOOP)
        self.assertIn("warning", result.stderr)

    def test_omit_harness_cli_forwards_nothing(self):
        result, argv = self.run_cid(self.LOOP, "--omit-harness-cli")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.network(argv), [])
        self.assertIsNone(self.env_value(argv, "HARNESS_SERVER_CID"))


if __name__ == "__main__":
    unittest.main()
