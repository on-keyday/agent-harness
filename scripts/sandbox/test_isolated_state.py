"""Offline regressions for --isolated-state and HARNESS_SANDBOX_ISOLATED_SEED.

One rule for every agent: the container's agent state comes from the seed
alone, and nothing it writes goes back to the host. See
docs/superpowers/specs/2026-12-04-sandbox-isolated-state-design.md.
"""

import json
import os
import re
import shutil
import subprocess
import sys
import tarfile
import time
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path

import test_history_window as thw
from test_history_window import executable

# Each agent's state paths relative to its home (the table's A_CONFIG_MOUNTS),
# stated here rather than read from the wrapper so a change to either shows.
STATE = {
    "claude": [".claude", ".claude.json"],
    "codex": [".codex"],
    "agy": [".gemini"],
    "opencode": [".config/opencode", ".local/share/opencode", ".cache/opencode", ".local/state/opencode"],
    "pi": [".pi"],
    "kiro": [".kiro", ".local/share/kiro-cli"],
    "bash": [],
}


class IsolatedStateTests(unittest.TestCase):
    setUp_history = thw.WrapperTests.setUp
    wrap = thw.WrapperTests.wrap
    ok = thw.WrapperTests.ok

    def setUp(self):
        self.setUp_history()
        home = self.home
        for name in ("codex", "codex-code-mode-host", "agy", "kiro-cli"):
            executable(home / ".local/bin" / name, "#!/bin/sh\n")
        self.env["HARNESS_SANDBOX_OPENCODE_BIN"] = str(executable(self.tmp / "opencode-bin/opencode", "#!/bin/sh\n"))
        # Host state of every agent, so a host mount would have something to mount.
        for agent, rels in STATE.items():
            for rel in rels:
                if rel.endswith(".json"):
                    continue
                (home / rel).mkdir(parents=True, exist_ok=True)
                (home / rel / "host-state").write_text(agent)

    @staticmethod
    def mounts(argv):
        return [argv[i + 1] for i, a in enumerate(argv) if a == "-v"]

    def roots(self):
        return sorted(self.tmp.glob("harness-sandbox-root.*"))

    def root_of(self, argv, rel):
        target = f"{self.home}/{rel}"
        src = next(m.split(":")[0] for m in self.mounts(argv) if m.split(":")[1] == target)
        self.assertTrue(src.endswith("/" + rel), src)
        return Path(src[: -len(rel) - 1])

    def assert_no_host_state(self, argv):
        for m in self.mounts(argv):
            src = m.split(":")[0]
            if src.startswith(str(self.home) + "/"):
                self.assertTrue(src.startswith(f"{self.home}/.local/bin"), f"host state mounted: {m}")

    @staticmethod
    def summary(err):
        return next(l for l in err.splitlines() if l.startswith("[agent-in-podman] agent="))

    def test_every_agent_mounts_only_the_root(self):
        for agent, rels in STATE.items():
            with self.subTest(agent=agent):
                err, argv = self.ok(agent, "--isolated-state")
                self.assert_no_host_state(argv)
                if rels:
                    root = self.root_of(argv, rels[0])
                    self.assertRegex(root.name, r"^harness-sandbox-root\.")
                    for rel in rels:
                        self.assertIn(f"{root}/{rel}:{self.home}/{rel}", self.mounts(argv))
                if agent == "claude":
                    self.assertEqual((root / ".claude.json").read_text().strip(), "{}")
                self.assertIn("SANDBOX_HISTORY=isolated", argv)
                self.assertFalse(any(a.startswith("SANDBOX_INJECT") for a in argv), argv)
                line = self.summary(err)
                self.assertIn(" auth=none" if agent == "bash" else " auth=isolated", line)
                self.assertIn(" history=isolated", line)
                self.assertIn(" archive=none", line)

    def test_inject_auth_composes(self):
        for agent in ("claude", "pi"):
            with self.subTest(agent=agent):
                err, argv = self.ok(agent, "--isolated-state", "--inject-auth")
                self.assert_no_host_state(argv)
                self.assertIn(" auth=inject", self.summary(err))
                root = self.root_of(argv, STATE[agent][0])
                if agent == "claude":
                    self.assertIn("SANDBOX_INJECT_UPSTREAM=unix:/run/harness-relay/sock", argv)
                    self.assertFalse((root / ".claude/settings.json").exists())
                    self.assertFalse((root / ".claude/CLAUDE.md").exists())
                    self.assertEqual((root / ".claude.json").read_text().strip(), "{}")
                else:
                    self.assertTrue(any(m.endswith(f":{self.home}/.pi/agent/models.json:ro") for m in self.mounts(argv)), argv)
                    self.assertFalse((root / ".pi/agent/settings.json").exists())

    def refused(self, agent, *args, contains):
        before = self.roots()
        rc, err, argv = self.wrap(agent, *args)
        self.assertEqual(rc, 2, err)
        self.assertIn(contains, err)
        self.assertIsNone(argv)
        # New ones only: an earlier run's reaper may remove its root meanwhile.
        self.assertEqual(set(self.roots()) - set(before), set(), "a refusal must create nothing")

    def test_refusals(self):
        missing = self.tmp / "no-such-seed"
        a_file = self.tmp / "seed-file"
        a_file.write_text("x")
        cases = [
            ("claude", ("--history-window",), {}, "--history-window"),
            ("opencode", ("--mount-auth",), {}, "--mount-auth"),
            ("claude", ("--continue",), {}, "--continue"),
            ("claude", ("-r",), {}, "-r"),
            ("codex", ("exec", "resume", "--last"), {}, "resume"),
            ("opencode", ("run", "-c", "hi"), {}, "-c"),
            ("opencode", ("--session=abc",), {}, "--session"),
            ("pi", ("--continue",), {}, "--continue"),
            ("kiro", ("chat", "--resume"), {}, "--resume"),
            ("agy", ("--conversation", "x"), {}, "--conversation"),
            ("opencode", (), {"HARNESS_SANDBOX_ISOLATED_SEED": str(missing)}, str(missing)),
            ("opencode", (), {"HARNESS_SANDBOX_ISOLATED_SEED": str(a_file)}, str(a_file)),
        ]
        for agent, args, env, contains in cases:
            with self.subTest(agent=agent, args=args, env=env):
                saved = dict(self.env)
                self.env.update(env)
                try:
                    self.refused(agent, "--isolated-state", *args, contains=contains)
                finally:
                    self.env = saved

    def test_gvisor_refuses_shared_state_guarded_by_locks(self):
        # Every agent is listed, so a new one has to be classified here.
        locks = {"codex": True, "agy": True, "opencode": True, "kiro": True,
                 "claude": False, "pi": False, "bash": False}
        self.assertEqual(set(locks), set(STATE))
        self.env["HARNESS_SANDBOX_RUNSC"] = str(executable(self.tmp / "runsc", "#!/bin/sh\n"))
        self.env["HARNESS_SANDBOX_MEMORY"] = "none"
        for agent, refused in locks.items():
            with self.subTest(agent=agent):
                if refused:
                    self.refused(agent, "--runtime=gvisor", contains="file locks")
                else:
                    self.ok(agent, "--runtime=gvisor")
                self.ok(agent, "--runtime=gvisor", "--isolated-state")
                self.ok(agent, "--runtime=runc")
        # The window shares codex's writer locks with the host.
        self.refused("codex", "--runtime=gvisor", "--history-window", contains="file locks")

    def test_late_refusal_leaves_no_root(self):
        # Refusals that come after the per-run root holds the seed's copy (its
        # key included) must remove it: no reaper exists yet to do so.
        seed = self.seed()
        (seed / ".config/opencode/key").write_text("SECRET-KEY")
        for env in ({"HARNESS_SANDBOX_OPENCODE_BIN": str(self.tmp / "no-such-bin")},
                    {"HARNESS_SANDBOX_AGENT_DOMAINS_OPENCODE": "bad_host!"}):
            with self.subTest(env=env):
                saved = dict(self.env)
                self.env.update(env)
                try:
                    rc, err, argv = self.wrap("opencode", "--isolated-state")
                finally:
                    self.env = saved
                self.assertEqual(rc, 2, err)
                self.assertEqual(self.roots(), [])
                self.assertEqual(list(self.tmp.glob("harness-sandbox-inject.*")), [])
                self.assertEqual(list(self.tmp.glob("sandbox-seccomp.*")), [])

    def test_paths_must_be_absolute_and_outside_the_worktree(self):
        # A relative path resolves against the task worktree, which the
        # container mounts read-write: the agent could rewrite its own record
        # or plant the next run's seed.
        seed = self.seed()
        inside = self.wt / "seed-in-wt"
        inside.mkdir()
        cases = [
            ({"HARNESS_SANDBOX_RUN_ARCHIVE": "archive"}, "HARNESS_SANDBOX_RUN_ARCHIVE"),
            ({"HARNESS_SANDBOX_RUN_ARCHIVE": str(self.wt / "archive")}, "HARNESS_SANDBOX_RUN_ARCHIVE"),
            ({"HARNESS_SANDBOX_ISOLATED_SEED": "seed-in-wt"}, "HARNESS_SANDBOX_ISOLATED_SEED"),
            ({"HARNESS_SANDBOX_ISOLATED_SEED": str(inside)}, "HARNESS_SANDBOX_ISOLATED_SEED"),
        ]
        for env, contains in cases:
            with self.subTest(env=env):
                saved = dict(self.env)
                self.env.update(env)
                try:
                    self.refused("opencode", "--isolated-state", contains=contains)
                finally:
                    self.env = saved
                self.assertFalse((self.wt / "archive").exists())

    def test_resume_scan_stops_at_double_dash(self):
        self.ok("claude", "--isolated-state", "--", "--continue")

    def seed(self):
        seed = self.tmp / "seed"
        (seed / ".config/opencode").mkdir(parents=True)
        (seed / ".config/opencode/opencode.json").write_text('{"provider": {}}')
        (seed / ".codex").mkdir()
        (seed / ".codex/config.toml").write_text("model = 'x'\n")
        self.env["HARNESS_SANDBOX_ISOLATED_SEED"] = str(seed)
        return seed

    def test_seed_copies_only_this_agents_entries(self):
        seed = self.seed()
        (seed / ".config/opencode/key").write_text("local-key")
        _, argv = self.ok("opencode", "--isolated-state")
        root = self.root_of(argv, ".config/opencode")
        self.assertEqual((root / ".config/opencode/opencode.json").read_text(), '{"provider": {}}')
        self.assertEqual((root / ".config/opencode/key").read_text(), "local-key")
        self.assertFalse((root / ".codex").exists())
        self.assertFalse(any(str(seed) in a for a in argv), argv)

    def test_seed_symlink_is_dereferenced(self):
        seed = self.seed()
        outside = self.tmp / "key-elsewhere"
        outside.write_text("linked-key")
        (seed / ".config/opencode/key").symlink_to(outside)
        _, argv = self.ok("opencode", "--isolated-state")
        copied = self.root_of(argv, ".config/opencode") / ".config/opencode/key"
        self.assertFalse(copied.is_symlink())
        self.assertEqual(copied.read_text(), "linked-key")

    def test_seed_file_entry(self):
        # claude's .claude.json is a file entry: the seed's copy replaces the {}.
        seed = self.tmp / "seed"
        seed.mkdir()
        (seed / ".claude.json").write_text(json.dumps({"seeded": True}))
        self.env["HARNESS_SANDBOX_ISOLATED_SEED"] = str(seed)
        _, argv = self.ok("claude", "--isolated-state")
        root = self.root_of(argv, ".claude")
        self.assertEqual(json.loads((root / ".claude.json").read_text()), {"seeded": True})

    def test_host_paths_not_forwarded(self):
        # The wrapper forwards HARNESS_* into the container; these two name
        # host paths (the archive's included) the agent has no business seeing.
        executable(self.tools / "harness-cli", "#!/bin/sh\nexit 0\n")
        self.seed()
        self.env["HARNESS_SANDBOX_RUN_ARCHIVE"] = str(self.tmp / "archive")
        self.env["HARNESS_SOMETHING_ELSE"] = "x"
        result = subprocess.run(["bash", str(thw.WRAPPER), "--sandbox-agent", "opencode", "--isolated-state"],
                                env=self.env, cwd=self.wt, capture_output=True, text=True, timeout=20)
        self.assertEqual(result.returncode, 0, result.stderr)
        argv = json.loads(self.capture.read_text())
        self.assertIn("HARNESS_SOMETHING_ELSE", argv)
        self.assertNotIn("HARNESS_SANDBOX_ISOLATED_SEED", argv)
        self.assertNotIn("HARNESS_SANDBOX_RUN_ARCHIVE", argv)

    def test_seed_without_flag_warns_and_mounts_host(self):
        self.seed()
        err, argv = self.ok("opencode")
        self.assertIn("HARNESS_SANDBOX_ISOLATED_SEED", err)
        self.assertIn("ignored", err)
        self.assertIn(f"{self.home}/.config/opencode:{self.home}/.config/opencode", self.mounts(argv))



def wait_for_run(run, timeout=20):
    """The `container` line is the reaper's last in run.txt; wait for it."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        txt = run / "run.txt"
        if txt.exists() and "\ncontainer " in txt.read_text():
            return txt.read_text()
        time.sleep(0.2)
    log = run.parent.parent / "sandbox-reaper.log"
    raise AssertionError(f"no finished run.txt in {run}: " + (log.read_text() if log.exists() else "no reaper log"))


class ArchiveTests(IsolatedStateTests):
    """HARNESS_SANDBOX_RUN_ARCHIVE; the reaper runs (the real setsid)."""

    # The isolated-state tests already ran in the parent class.
    test_every_agent_mounts_only_the_root = None
    test_inject_auth_composes = None
    test_refusals = None
    test_resume_scan_stops_at_double_dash = None
    test_seed_copies_only_this_agents_entries = None
    test_seed_symlink_is_dereferenced = None
    test_seed_file_entry = None
    test_seed_without_flag_warns_and_mounts_host = None
    test_host_paths_not_forwarded = None
    test_late_refusal_leaves_no_root = None
    test_paths_must_be_absolute_and_outside_the_worktree = None

    def setUp(self):
        super().setUp()
        # The real setsid, with a line in reapers.log when a reaper starts and
        # another when it has ended (finished waits for the second).
        self.reapers = self.tmp / "reapers.log"
        real = shutil.which("setsid")
        executable(self.tools / "setsid", f"#!/bin/sh\necho start >>'{self.reapers}'\n"
                   f"'{real}' --wait \"$@\"\necho end >>'{self.reapers}'\n")
        self.archive = self.tmp / "run archive"  # a space: every use must quote it
        self.env["HARNESS_SANDBOX_RUN_ARCHIVE"] = str(self.archive)
        self.env["HARNESS_TASK_ID"] = "t1"
        self.podman_ok = self.tmp / "podman-ok"

    def podman(self, on_run="", rm_fails=False):
        """A podman whose `run` records argv, then runs on_run (python, argv in a)."""
        body = (f"#!{sys.executable}\nimport json,sys,pathlib\n" + self.podman_info
                + "a = sys.argv[1:]\n"
                "if a[:1] == ['run']:\n"
                f"    open({str(self.capture)!r}, 'w').write(json.dumps(a))\n"
                + "".join("    " + l + "\n" for l in on_run.splitlines()))
        if rm_fails:
            # Until self.podman_ok exists, as a podman whose lock is held.
            body += ("    open(a[a.index('--cidfile') + 1], 'w').write('c0ffee' * 10 + 'cafe')\n"
                     f"if a[:1] == ['rm'] and not pathlib.Path({str(self.podman_ok)!r}).exists(): sys.exit(1)\n"
                     "if a[:2] == ['container', 'exists']: sys.exit(0)\n")
        executable(self.tools / "podman", body)

    def finished(self, run):
        """run.txt once the reaper is done with the run, and gone. The reaper's
        `container` line is not its end: it removes the root, or logs that it
        kept it, after that, in the directory this test is about to remove."""
        txt = wait_for_run(run)
        deadline = time.monotonic() + 20
        while time.monotonic() < deadline:
            lines = self.reapers.read_text().split()
            if lines.count("end") == lines.count("start"):
                return txt
            time.sleep(0.05)
        self.fail("a reaper wrote its `container` line and did not end")

    def runs(self):
        return sorted(self.archive.iterdir()) if self.archive.exists() else []

    def the_run(self):
        runs = self.runs()
        self.assertEqual(len(runs), 1, runs)
        return runs[0]

    def test_archive_run_dir(self):
        self.podman()
        err, _ = self.ok("opencode")
        run = self.the_run()
        self.assertRegex(run.name, r"^t1-\d{8}T\d{6}Z$")
        self.assertEqual(run.stat().st_mode & 0o777, 0o700)
        self.assertIn(f" archive={run}", self.summary(err))
        self.finished(run)

    def test_refuses_unwritable_archive(self):
        a_file = self.tmp / "archive-file"
        a_file.write_text("x")
        ro = self.tmp / "archive-ro"
        ro.mkdir()
        ro.chmod(0o500)
        self.addCleanup(ro.chmod, 0o700)
        for bad in (a_file, ro):
            with self.subTest(archive=bad):
                self.env["HARNESS_SANDBOX_RUN_ARCHIVE"] = str(bad)
                rc, err, argv = self.wrap("opencode", "--isolated-state")
                self.assertEqual(rc, 2, err)
                self.assertIn("HARNESS_SANDBOX_RUN_ARCHIVE", err)
                self.assertIsNone(argv)
                self.assertEqual(self.roots(), [])
                self.assertEqual(list(ro.iterdir()), [])

    def test_run_dir_collision_gets_a_suffix(self):
        self.podman()
        self.archive.mkdir()
        now = datetime.now(timezone.utc)
        taken = {f"t1-{(now + timedelta(seconds=d)):%Y%m%dT%H%M%SZ}" for d in range(4)}
        for name in taken:
            (self.archive / name).mkdir()
        self.ok("opencode")
        new = [r for r in self.runs() if r.name not in taken]
        self.assertEqual(len(new), 1, self.runs())
        self.assertRegex(new[0].name, r"^t1-\d{8}T\d{6}Z-\d$")
        self.finished(new[0])

    def test_reaper_archives_isolated_run(self):
        seed = self.tmp / "seed"
        (seed / ".config/opencode").mkdir(parents=True)
        (seed / ".config/opencode/opencode.json").write_text("{}")
        self.env["HARNESS_SANDBOX_ISOLATED_SEED"] = str(seed)
        self.podman(on_run=(
            f"src = next(x.split(':')[0] for x in a if x.endswith(':{self.home}/.local/share/opencode'))\n"
            "(pathlib.Path(src) / 'opencode.db').write_text('session')\n"))
        err, argv = self.ok("opencode", "--isolated-state")
        run = self.the_run()
        txt = self.finished(run)
        self.assertIn(self.summary(err), txt)
        self.assertRegex(txt, r"\nstart \d{4}-\d\d-\d\dT")
        self.assertRegex(txt, r"\nend \d{4}-\d\d-\d\dT")
        self.assertIn("\ncontainer removed", txt)
        with tarfile.open(run / "state.tar") as t:
            names = t.getnames()
        self.assertIn("./.config/opencode/opencode.json", names)
        self.assertIn("./.local/share/opencode/opencode.db", names)
        self.assertIn("agent=opencode", (run / "proxy.log").read_text())
        self.assertEqual(self.roots(), [], "the root goes once the container is gone")

    def test_reaper_does_not_give_up_on_a_container(self):
        """Every rm fails for longer than the budget (measured 2027-01-01: two
        agents ran on for 13 hours after one). The archive does not wait, the
        container's processes are killed without podman after the first failure,
        and the rm is repeated until it works."""
        self.env["HARNESS_SANDBOX_REAPER_RM_SECONDS"] = "2"
        self.env["HARNESS_SANDBOX_REAPER_RETRY_SECONDS"] = "1"
        self.addCleanup(self.podman_ok.touch)  # a failed assert must not leave the reaper looping
        kills = self.tmp / "kills"
        executable(self.tools / "systemctl", f"#!/bin/sh\necho \"$*\" >>'{kills}'\n")
        self.podman(rm_fails=True)
        self.ok("opencode", "--isolated-state")
        run = self.the_run()
        txt = wait_for_run(run)
        self.assertIn("\ncontainer kept", txt)
        self.assertTrue((run / "state.tar").exists())
        self.assertEqual(kills.read_text().splitlines()[0],
                         f"--user kill --signal=KILL libpod-{'c0ffee' * 10}cafe.scope")
        time.sleep(2.5)  # past several late attempts
        self.assertEqual(len(self.roots()), 1, "a root still mounted by a container is kept")
        self.assertEqual(self.reapers.read_text().split().count("end"), 0, "the reaper gave up")
        self.podman_ok.touch()
        self.finished(run)
        self.assertIn("\ncontainer removed late ", (run / "run.txt").read_text())
        self.assertEqual(self.roots(), [], "the root goes with the container")

    def test_archive_without_isolated_has_no_state_tar(self):
        self.podman()
        self.ok("opencode")
        run = self.the_run()
        self.finished(run)
        self.assertFalse((run / "state.tar").exists())


if __name__ == "__main__":
    unittest.main()
