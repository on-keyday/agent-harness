"""Offline regressions for agent-in-podman.sh --runtime (runc | gvisor).

The wrapper runs against stub `podman` / `systemd-run` executables that record
their argv instead of starting anything, so what is checked is the command line
the wrapper would exec and the refusals it makes before that. What gVisor itself
does with that command line is measured, not tested here; see
docs/superpowers/specs/2026-11-29-sandbox-gvisor-runtime-design.md §2.
"""

import fcntl
import json
import os
import re
import subprocess
import tempfile
import time
import unittest
from pathlib import Path

WRAPPER = Path(__file__).resolve().parent / "agent-in-podman.sh"
SYSTEMD_RUN = "/usr/bin/systemd-run"


def user_manager_runs_units():
    try:
        return subprocess.run([SYSTEMD_RUN, "--user", "--scope", "--quiet", "--collect", "true"],
                              capture_output=True, timeout=20).returncode == 0
    except (OSError, subprocess.TimeoutExpired):
        return False

# One call, one line of $STUB_LOG, written under a lock that read_calls takes
# too. The wrapper leaves its reaper running, whose own systemd-run call (about
# 11 KB: the reaper's script is in its argv) can still be on its way into the
# log when the wrapper has exited, and a file read during a write that long can
# end in the middle of it.
RECORD_CALL = """#!/usr/bin/env python3
import fcntl, json, os, sys
with open(os.environ["STUB_LOG"], "a") as f:
    fcntl.flock(f, fcntl.LOCK_EX)
    f.write(json.dumps([os.path.basename(sys.argv[0])] + sys.argv[1:]) + "\\n")
"""


def read_calls(log):
    """The calls RECORD_CALL has written to log so far, each as its argv."""
    try:
        f = open(log)
    except FileNotFoundError:
        return []
    with f:
        fcntl.flock(f, fcntl.LOCK_SH)
        return [json.loads(l) for l in f.read().splitlines()]


STUB = RECORD_CALL + """
if os.environ.get("STUB_PODMAN_RM_RACE") and sys.argv[0].endswith("podman"):
    # podman's own --rm cleanup winning the race against the reaper: run
    # records a container, every rm fails and the cidfile vanishes with the
    # container, which `container exists` then reports gone (rc 1).
    a = sys.argv[1:]
    if "run" in a and "--cidfile" in a:
        with open(a[a.index("--cidfile") + 1], "w") as f:
            f.write("c0ffee" * 10)
    elif a[:1] == ["rm"]:
        os.unlink(a[a.index("--cidfile") + 1])
        sys.stderr.write("Error: no container with ID or name\\n")
        sys.exit(2)
    elif a[:2] == ["container", "exists"]:
        sys.exit(1)
if os.environ.get("STUB_AWAIT_REAPER") and sys.argv[0].endswith("podman") and "run" in sys.argv[1:]:
    # The wrapper forks its reaper and exits when the container does; the test
    # runs it as a service unit, which kills what is still in its cgroup when
    # it stops. A real run lasts far longer than the reaper needs to move into
    # its own scope; this stub exits at once, so under host load the reaper's
    # systemd-run (a Python start-up of its own) lost that race and the call
    # was never recorded. Hold the "container" until it is (1 run in 60).
    import time
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline:
        with open(os.environ["STUB_LOG"]) as f:
            if any(l.startswith('["systemd-run"') and '"bash"' in l and '"-c"' in l for l in f):
                break
        time.sleep(0.05)
if sys.argv[0].endswith("podman") and sys.argv[1:3] == ["image", "inspect"]:
    # The image's labels / env, as the wrapper's --format asks for them.
    print(os.environ.get("STUB_IMAGE_INSPECT", ""))
if sys.argv[0].endswith("systemd-run"):
    # A scope runs its command; the reaper's (bash) is run for real, so the
    # tests that need a live reaper get one wherever they run.
    if "--" in sys.argv and sys.argv[sys.argv.index("--") + 1:][:1] == ["bash"]:
        os.execvp("bash", sys.argv[sys.argv.index("--") + 1:])
    if sys.argv[1:] == ["--version"]:
        print(os.environ.get("STUB_SYSTEMD_VERSION", "systemd 262 (262.2-1)"))
        sys.exit(0)
    rc = int(os.environ.get("STUB_SYSTEMD_RC", "0"))
    # The wrapper's probe reads memory.max back from inside the scope; the stub
    # answers for it (the podman exec carries no `sh`).
    if rc == 0 and "sh" in sys.argv[1:]:
        if any("cpu.max" in a for a in sys.argv[1:]):
            print(os.environ.get("STUB_CPU_MAX", "150000 100000"))
        else:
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
        # The runner always puts harness-cli on PATH, and the bridge refuses to
        # start without one (test_missing_harness_cli_refused).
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

    def run_wrapper(self, *args, env_extra=None, drop=(), unit=None):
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
        cmd = [str(self.entry), "--allow-userns", *args]
        if unit == "scope":
            # The real systemd-run (the stub on PATH stands in for the
            # wrapper's own calls): the wrapper starts inside a .scope.
            cmd = [SYSTEMD_RUN, "--user", "--scope", "--quiet", "--collect", *cmd]
        elif unit is not None:
            # Inside a .service: a service does not inherit the caller's
            # environment or directory, so both are handed over.
            cmd = [SYSTEMD_RUN, "--user", "--wait", "--pipe", "--quiet", "--collect",
                   f"--unit={unit}", f"--working-directory={self.wt}",
                   *[f"-E{k}={v}" for k, v in env.items()], *cmd]
        result = subprocess.run(
            cmd,
            cwd=self.wt, env=env, stdin=subprocess.DEVNULL,
            capture_output=True, text=True, timeout=60,
        )
        calls = read_calls(self.log)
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
        self.assertFalse(self.systemd_calls(calls))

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
        # A path that does not exist, not an unset variable: unset falls back to
        # PATH, which on a host with runsc installed finds one.
        missing = self.tmp / "no-runsc"
        result = self.refused("--runtime=gvisor", env_extra={"HARNESS_SANDBOX_RUNSC": str(missing)})
        self.assertIn(f"HARNESS_SANDBOX_RUNSC={missing}", result.stderr)
        self.assertNotIn("PATH", result.stderr)

    def test_missing_harness_cli_refused(self):
        (self.stubs / "harness-cli").unlink()
        if any((Path(d) / "harness-cli").exists() for d in ("/usr/bin", "/bin")):
            self.skipTest("a harness-cli is installed system-wide")
        result = self.refused()
        self.assertIn("no harness-cli on PATH", result.stderr)
        self.assertIn("--omit-harness-cli", result.stderr)

    def test_claude_without_host_binary_refused(self):
        # The image carries no claude: a missing host binary is an error, as
        # for every other agent, not a run of some other copy.
        claude = self.tmp / "claude-in-podman.sh"
        claude.symlink_to(WRAPPER)
        self.entry = claude
        result, calls = self.run_wrapper("--mount-auth", "--omit-harness-cli", "-p", "hi")
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIn(f"no host binary at {self.tmp}/.local/bin/claude", result.stderr)
        self.assertIsNone(self.podman_run(calls))

    def test_missing_harness_cli_with_omit_runs(self):
        (self.stubs / "harness-cli").unlink()
        result, calls = self.run_wrapper("--omit-harness-cli")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIsNotNone(self.podman_run(calls))

    def test_zero_memory_refused_under_both_runtimes(self):
        for runtime in ("runc", "gvisor"):
            for given in ("0", "0g", "00m"):
                with self.subTest(runtime=runtime, given=given):
                    if self.log.exists():
                        self.log.unlink()
                    result = self.refused(f"--runtime={runtime}", env_extra={"HARNESS_SANDBOX_MEMORY": given})
                    self.assertIn("above zero", result.stderr)

    def test_runc_bad_memory_refused(self):
        result = self.refused(env_extra={"HARNESS_SANDBOX_MEMORY": "3GB"})
        self.assertIn("3GB", result.stderr)

    def test_reaper_counts_a_container_gone_with_its_cidfile_as_removed(self):
        result, _ = self.run_wrapper(env_extra={"STUB_PODMAN_RM_RACE": "1"})
        self.assertEqual(result.returncode, 0, result.stderr)
        log = self.tmp / "sandbox-reaper.log"
        deadline = time.monotonic() + 20
        while time.monotonic() < deadline and "gone with its cidfile" not in (log.read_text() if log.exists() else ""):
            time.sleep(0.2)
        text = log.read_text() if log.exists() else ""
        self.assertIn("reaper: rm rc=2 Error: no container", text)
        self.assertIn("reaper: removed (gone with its cidfile)", text)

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
        """systemd-run calls for the container (its memory/CPU scope), not the
        reaper's own scope, its probe or the version check."""
        def reaper_machinery(c):
            return c[1:] == ["--version"] or c[-1:] == ["true"] or ("bash" in c and "-c" in c)
        return [c[1:] for c in calls if c[0] == "systemd-run" and not reaper_machinery(c)]

    def scope_call(self, calls):
        return next(c for c in self.systemd_calls(calls) if "podman" in c)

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

    # Both branches of the binding, each from a unit of its own kind, so neither
    # depends on where the test process itself runs.
    @unittest.skipUnless(user_manager_runs_units(), "no systemd user manager to start a unit")
    def test_gvisor_scope_binds_to_the_service_it_runs_in(self):
        unit = f"sandbox-runtime-test-{os.getpid()}-{time.time_ns()}.service"
        result, calls = self.run_wrapper("--runtime=gvisor", unit=unit)
        self.assertEqual(result.returncode, 0, result.stderr)
        sc = self.scope_call(calls)
        head = sc[:sc.index("--")]
        self.assertIn(f"BindsTo={unit}", head)
        self.assertIn(f"After={unit}", head)
        self.assertIn(f" bind={unit}", self.summary(result.stderr))

    @unittest.skipUnless(user_manager_runs_units(), "no systemd user manager to start a unit")
    def test_gvisor_scope_unbound_outside_a_service(self):
        result, calls = self.run_wrapper("--runtime=gvisor", unit="scope")
        self.assertEqual(result.returncode, 0, result.stderr)
        sc = self.scope_call(calls)
        head = sc[:sc.index("--")]
        self.assertFalse([a for a in head if a.startswith(("BindsTo=", "After="))])
        self.assertIn(" bind=none", self.summary(result.stderr))

    def test_gvisor_scope_does_not_expand_the_agents_argv(self):
        # systemd-run expands ${NAME} in a scope's command line (systemd 254
        # onward, measured on 262): an agent argument holding ${...} would reach
        # the agent with the HOST's value, or empty.
        result, calls = self.run_wrapper("--runtime=gvisor", "-c", "echo ${HOME}")
        self.assertEqual(result.returncode, 0, result.stderr)
        sc = self.scope_call(calls)
        self.assertIn("--expand-environment=no", sc[:sc.index("--")])
        self.assertIn("echo ${HOME}", sc)

    def test_gvisor_scope_on_old_systemd_omits_the_flag(self):
        # Before 254 systemd-run has no such option and would refuse it.
        result, calls = self.run_wrapper("--runtime=gvisor", env_extra={"STUB_SYSTEMD_VERSION": "systemd 252 (252.30-1)"})
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn("--expand-environment=no", self.scope_call(calls))

    # --- the reaper outlives the runner's unit ------------------------------

    @staticmethod
    def reaper_launch(calls):
        """The systemd-run call that starts the reaper, if any."""
        return next((c for c in calls if c[0] == "systemd-run" and "bash" in c and "-c" in c), None)

    @unittest.skipUnless(user_manager_runs_units(), "no systemd user manager to start a unit")
    def test_reaper_runs_in_a_scope_of_its_own_inside_a_service(self):
        # Stopping or restarting the runner's unit kills every process in its
        # cgroup; setsid does not leave it, so the reaper died before archiving
        # and removing anything (measured 2026-12-05).
        unit = f"sandbox-reaper-test-{os.getpid()}-{time.time_ns()}.service"
        result, calls = self.run_wrapper(unit=unit, env_extra={"STUB_AWAIT_REAPER": "1"})
        self.assertEqual(result.returncode, 0, result.stderr)
        launch = self.reaper_launch(calls)
        self.assertIsNotNone(launch, calls)
        head = launch[:launch.index("--")]
        self.assertEqual(head[1:5], ["--user", "--scope", "--quiet", "--collect"])
        self.assertIn("--expand-environment=no", head)
        self.assertFalse([a for a in head if a.startswith(("BindsTo=", "After="))])

    @unittest.skipUnless(user_manager_runs_units(), "no systemd user manager to start a unit")
    def test_reaper_falls_back_to_setsid_when_no_scope_can_be_made(self):
        unit = f"sandbox-reaper-test-{os.getpid()}-{time.time_ns()}.service"
        result, calls = self.run_wrapper(unit=unit, env_extra={"STUB_SYSTEMD_RC": "1"})
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIsNone(self.reaper_launch(calls))

    @unittest.skipUnless(user_manager_runs_units(), "no systemd user manager to start a unit")
    def test_reaper_outside_a_service_is_not_scoped(self):
        result, calls = self.run_wrapper(unit="scope")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIsNone(self.reaper_launch(calls))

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


    # --- CPU and process limits (HARNESS_SANDBOX_CPUS / _PIDS) ---------------

    def test_runc_cpu_and_pids_limits(self):
        result, calls = self.run_wrapper(env_extra={"HARNESS_SANDBOX_CPUS": "1.5", "HARNESS_SANDBOX_PIDS": "256"})
        self.assertEqual(result.returncode, 0, result.stderr)
        argv = self.podman_run(calls)
        self.assertEqual(argv[argv.index("--cpus") + 1], "1.5")
        self.assertEqual(argv[argv.index("--pids-limit") + 1], "256")
        self.assertIn(" cpus=1.5 pids=256", self.summary(result.stderr))

    def test_limits_unset_change_nothing(self):
        for env in ({}, {"HARNESS_SANDBOX_CPUS": "none", "HARNESS_SANDBOX_PIDS": "none"}):
            with self.subTest(env=env):
                if self.log.exists():
                    self.log.unlink()
                result, calls = self.run_wrapper(env_extra=env)
                self.assertEqual(result.returncode, 0, result.stderr)
                argv = self.podman_run(calls)
                self.assertNotIn("--cpus", argv)
                self.assertNotIn("--pids-limit", argv)
                self.assertNotIn(" cpus=", self.summary(result.stderr))
                self.assertNotIn(" pids=", self.summary(result.stderr))

    def test_cpu_limit_reaches_toolchains_as_cpus(self):
        # gVisor shows the host's CPU count inside whatever the quota (measured
        # 2026-12-05: nproc 4 under CPUQuota=100%), so a toolchain entry can hand
        # the limit, rounded up, to its tools through {CPUS}; without a limit the
        # entry's line is left out. The wrapper itself sets no tool's variable.
        config = self.tmp / "toolchains.json"
        config.write_text(json.dumps({"t": {"env": {"JOBS": "{CPUS}", "KEEP": "1"}}}))
        env_value = lambda argv, k: next((a.split("=", 1)[1] for a in argv if a.startswith(k + "=")), None)
        for rt, cpus, want in (("runc", "1.5", "2"), ("gvisor", "0.5", "1"), ("gvisor", None, None)):
            with self.subTest(runtime=rt, cpus=cpus):
                if self.log.exists():
                    self.log.unlink()
                extra = {"HARNESS_SANDBOX_TOOLCHAINS": str(config)}
                if cpus:
                    extra["HARNESS_SANDBOX_CPUS"] = cpus
                result, calls = self.run_wrapper(f"--runtime={rt}", "--toolchain=t", env_extra=extra)
                self.assertEqual(result.returncode, 0, result.stderr)
                argv = self.podman_run(calls)
                self.assertEqual(env_value(argv, "JOBS"), want)
                self.assertEqual(env_value(argv, "KEEP"), "1")
                self.assertIsNone(env_value(argv, "CARGO_BUILD_JOBS"))
                self.assertIsNone(env_value(argv, "GOMAXPROCS"))

    def test_toolchain_cache_is_under_the_harness_cache(self):
        # {CACHE} is <user cache dir>/harness/sandbox, resolved by
        # scripts/harness_dirs.sh, so a shared build cache never lands beside
        # the harness's own directory.
        config = self.tmp / "toolchains.json"
        config.write_text(json.dumps({"t": {"env": {"C": "{CACHE}"}}}))
        for extra, want in (({}, f"{self.tmp}/.cache/harness/sandbox"),
                            ({"XDG_CACHE_HOME": f"{self.tmp}/xc"}, f"{self.tmp}/xc/harness/sandbox")):
            with self.subTest(extra=extra):
                if self.log.exists():
                    self.log.unlink()
                result, calls = self.run_wrapper("--toolchain=t", env_extra={"HARNESS_SANDBOX_TOOLCHAINS": str(config), **extra})
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn(f"C={want}", self.podman_run(calls))

    def test_bad_limits_refused(self):
        for name, value in (("HARNESS_SANDBOX_CPUS", "0"), ("HARNESS_SANDBOX_CPUS", "0.0"),
                            ("HARNESS_SANDBOX_CPUS", "-1"), ("HARNESS_SANDBOX_CPUS", "1.5.2"),
                            ("HARNESS_SANDBOX_CPUS", "two"), ("HARNESS_SANDBOX_PIDS", "0"),
                            ("HARNESS_SANDBOX_PIDS", "1.5"), ("HARNESS_SANDBOX_PIDS", "many")):
            with self.subTest(name=name, value=value):
                if self.log.exists():
                    self.log.unlink()
                result = self.refused(env_extra={name: value})
                self.assertIn(f"{name}={value}", result.stderr)

    def test_gvisor_cpu_limit_is_a_scope_quota(self):
        result, calls = self.run_wrapper("--runtime=gvisor", env_extra={"HARNESS_SANDBOX_CPUS": "2"})
        self.assertEqual(result.returncode, 0, result.stderr)
        sc = self.scope_call(calls)
        head = sc[:sc.index("--")]
        self.assertIn("CPUQuota=200%", head)
        self.assertIn("MemoryMax=3G", head)
        self.assertNotIn("--cpus", sc)
        self.assertIn(" cpus=2", self.summary(result.stderr))

    def test_gvisor_cpu_limit_without_memory_bound_still_scopes(self):
        result, calls = self.run_wrapper("--runtime=gvisor", env_extra={
            "HARNESS_SANDBOX_CPUS": "0.5", "HARNESS_SANDBOX_MEMORY": "none"})
        self.assertEqual(result.returncode, 0, result.stderr)
        sc = self.scope_call(calls)
        head, tail = sc[:sc.index("--")], sc[sc.index("--") + 1:]
        self.assertIn("CPUQuota=50%", head)
        self.assertFalse([a for a in head if a.startswith("MemoryMax=")])
        self.assertEqual(tail[:2], ["podman", "--cgroup-manager=cgroupfs"])

    def test_gvisor_unenforced_cpu_quota_refused(self):
        result = self.refused("--runtime=gvisor", env_extra={"HARNESS_SANDBOX_CPUS": "1", "STUB_CPU_MAX": "max 100000"})
        self.assertIn("HARNESS_SANDBOX_CPUS", result.stderr)

    def test_gvisor_pids_limit_is_reported_ignored(self):
        result, calls = self.run_wrapper("--runtime=gvisor", env_extra={"HARNESS_SANDBOX_PIDS": "256"})
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn("--pids-limit", self.scope_call(calls))
        self.assertIn("HARNESS_SANDBOX_PIDS", result.stderr)
        self.assertIn(" pids=256(ignored)", self.summary(result.stderr))

    # --- the proxy log: readable, never writable, from inside ----------------

    def test_proxy_log_agent_reads_it_read_only(self):
        # The proxy writes through an fd the entrypoint opens as root, from a
        # mount inside a root-only tmpfs; the agent's path to the same file is
        # a read-only mount. Before, the one rw mount let the agent truncate it
        # and write lines of its own (measured 2026-12-05).
        for rt in ("runc", "gvisor"):
            with self.subTest(runtime=rt):
                if self.log.exists():
                    self.log.unlink()
                result, calls = self.run_wrapper(f"--runtime={rt}", env_extra={"HARNESS_SANDBOX_MEMORY": "none"})
                self.assertEqual(result.returncode, 0, result.stderr)
                argv = self.podman_run(calls)
                host = os.path.realpath(self.tmp / f"sandbox-proxy-{self.pid_of(result)}.log")
                mounts = [argv[i + 1] for i, a in enumerate(argv) if a in ("-v", "--mount")]
                self.assertIn("type=tmpfs,destination=/run/sandbox-proxy,tmpfs-mode=0700", mounts)
                self.assertIn(f"{host}:/run/sandbox-proxy/proxy.log", mounts)
                self.assertIn(f"{host}:/run/sandbox-proxy.log:ro", mounts)
                self.assertNotIn(f"{host}:/run/sandbox-proxy.log", mounts)
                self.assertIn("SANDBOX_PROXY_LOG=/run/sandbox-proxy/proxy.log", argv)

    def pid_of(self, result):
        line = self.summary(result.stderr)
        return line.split("proxy-log=", 1)[1].split()[0].rsplit("sandbox-proxy-", 1)[1].removesuffix(".log")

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

    def test_omit_harness_cli_opens_no_server_port(self):
        # No harness-cli in the container, so nothing in it has a reason to reach
        # the server: neither firewall mode gets the carve-out.
        for cid in (self.LOOP, "ws:192.0.2.10:8539-*"):
            for mode in ("--firewall-proxy", "--firewall"):
                with self.subTest(cid=cid, mode=mode):
                    result, argv = self.run_cid(cid, "--omit-harness-cli", mode)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertIn(self.env_value(argv, "SANDBOX_SERVER_IP"), (None, ""))
                    self.assertIn(self.env_value(argv, "SANDBOX_SERVER_PORT"), (None, ""))

    # --- a runner that listens: harness-cli dials the runner, not the server --
    # A runner started with --listen gives its agents HARNESS_PROXY_VIA_RUNNER, its
    # own port on the host's loopback, and harness-cli then dials that and the
    # runner relays to the server (cli/client.go DialPeerConn). The forward and the
    # carve-out follow what harness-cli dials. Seen live on a guest runner: without
    # this every harness-cli in the sandbox was refused at the container's own
    # 127.0.0.1:<the runner's port>.

    VIA = "ws:127.0.0.1:7541-*"
    FAR = "ws:192.0.2.10:8539-27252"

    def run_via(self, *args):
        if self.log.exists():
            self.log.unlink()
        result, calls = self.run_wrapper(*args, env_extra={
            "HARNESS_PROXY_VIA_RUNNER": self.VIA, "HARNESS_SERVER_CID": self.FAR,
            "HARNESS_SANDBOX_MEMORY": "none"})
        return result, self.podman_run(calls)

    @staticmethod
    def env_names_only(argv, name):
        """`--env NAME` (the value taken from the wrapper's environment) occurrences."""
        return [i for i, a in enumerate(argv) if a == name and i and argv[i - 1] == "--env"]

    def test_runc_forwards_the_runners_port_and_hands_both_over(self):
        result, argv = self.run_via()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.network(argv), ["pasta:-T,7541"])
        self.assertEqual(self.env_value(argv, "HARNESS_PROXY_VIA_RUNNER"), self.VIA)
        self.assertEqual(self.env_names_only(argv, "HARNESS_PROXY_VIA_RUNNER"), [],
                         "passed by value once, not also by name")
        self.assertEqual(self.env_value(argv, "HARNESS_SERVER_CID"), self.FAR)
        # The carve-out is the runner's port: nothing in the container dials the server.
        self.assertEqual(self.env_value(argv, "SANDBOX_SERVER_IP"), "127.0.0.1")
        self.assertEqual(self.env_value(argv, "SANDBOX_SERVER_PORT"), "7541")
        self.assertIn(" server-forward=tcp/7541", self.summary(result.stderr))

    def test_gvisor_maps_the_runners_port(self):
        result, argv = self.run_via("--runtime=gvisor")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.network(argv), ["pasta:--map-host-loopback,169.254.1.3"])
        self.assertEqual(self.env_value(argv, "HARNESS_PROXY_VIA_RUNNER"), "ws:169.254.1.3:7541-*")
        self.assertEqual(self.env_value(argv, "HARNESS_SERVER_CID"), self.FAR)
        self.assertEqual(self.env_value(argv, "SANDBOX_SERVER_IP"), "169.254.1.3")
        self.assertEqual(self.env_value(argv, "SANDBOX_SERVER_PORT"), "7541")

    def test_omit_harness_cli_hands_over_neither_with_a_listening_runner(self):
        result, argv = self.run_via("--omit-harness-cli")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.network(argv), [])
        self.assertIsNone(self.env_value(argv, "HARNESS_PROXY_VIA_RUNNER"))
        self.assertEqual(self.env_names_only(argv, "HARNESS_PROXY_VIA_RUNNER"), [])
        self.assertIn(self.env_value(argv, "SANDBOX_SERVER_PORT"), (None, ""))


if __name__ == "__main__":
    unittest.main()
