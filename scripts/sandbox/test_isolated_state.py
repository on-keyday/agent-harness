"""Offline regressions for --isolated-state and HARNESS_SANDBOX_ISOLATED_SEED.

One rule for every agent: the container's agent state comes from the seed
alone, and nothing it writes goes back to the host. See
docs/superpowers/specs/2026-12-04-sandbox-isolated-state-design.md.
"""

import json
import os
import unittest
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
        for name in ("codex", "agy", "kiro-cli"):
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
        self.assertEqual(self.roots(), before, "a refusal must create nothing")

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

    def test_seed_without_flag_warns_and_mounts_host(self):
        self.seed()
        err, argv = self.ok("opencode")
        self.assertIn("HARNESS_SANDBOX_ISOLATED_SEED", err)
        self.assertIn("ignored", err)
        self.assertIn(f"{self.home}/.config/opencode:{self.home}/.config/opencode", self.mounts(argv))


if __name__ == "__main__":
    unittest.main()
