#!/usr/bin/env python3
"""agents_file.py and runner.py's use of it, in a temporary home: nothing here
starts a daemon or touches ~/.config."""

from __future__ import annotations

import contextlib
import importlib.util
import io
import json
import os
import shlex
import stat
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import agent_presets  # noqa: E402
import agents_file  # noqa: E402

_spec = importlib.util.spec_from_file_location("runner_py", HERE / "runner.py")
runner_py = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(runner_py)


class Base(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        self.up = []
        self.running = 0
        for p in (mock.patch.object(Path, "home", return_value=self.home),
                  mock.patch.object(runner_py, "RUN_DIR", self.home / "run"),
                  mock.patch.object(runner_py, "running_pid", lambda *a: self.running),
                  mock.patch.object(runner_py, "daemon_up", lambda slot, b, *a: self.up.append((slot, list(a))))):
            p.start()
            self.addCleanup(p.stop)
        self.path = self.home / ".config" / "harness" / "agents" / "agent-runner-t.json"

    def run_py(self, *argv):
        """(exit code, stdout, stderr) of runner.py *argv*."""
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            try:
                code = runner_py.main(list(argv))
            except SystemExit as e:
                code = e.code
        return code, out.getvalue(), err.getvalue()

    def doc(self):
        return json.loads(self.path.read_text())

    def bins(self):
        return [os.path.basename(a["bin"]) for a in self.doc()["agents"]]


class Up(Base):
    def test_writes_the_file_and_starts_with_it(self):
        code, _, err = self.run_py("up", "--as", "t", "--agents", "claude,sandbox-codex",
                                   "--agent-args", "--model x", "--roots", "/r")
        self.assertEqual((code, err), (0, ""))
        slot, args = self.up[0]
        self.assertEqual(slot, "agent-runner-t")
        self.assertEqual(args[:2], ["--agents-file", str(self.path)])
        self.assertEqual(args[-2:], ["--roots", "/r"])
        self.assertIn("--transcript-helper", args)
        self.assertFalse([a for a in args if a.startswith("--agent-")], args)
        default, codex = self.doc()["agents"]
        self.assertNotIn("name", default)
        self.assertEqual(default["agentArgs"], ["--model", "x"])
        self.assertEqual(codex["name"], "sandbox-codex")
        self.assertIs(codex["isolated"], True)
        self.assertTrue(codex["execEntry"])
        # Defaults are left out, so an older runner reads what it can.
        self.assertNotIn("isolated", default)
        self.assertNotIn("streamOnly", codex)
        if os.name != "nt":
            self.assertEqual(stat.S_IMODE(self.path.stat().st_mode), 0o600)
        self.assertEqual(list(self.path.parent.glob(".*")), [], "a temp file was left")

    def test_same_agents_as_the_flags(self):
        """The file says what the flags said, for every preset as default."""
        for name in agent_presets.KNOWN_AGENT_PRESETS:
            flags = agent_presets.apply_agents_preset(f"{name},bash" if name != "bash" else name,
                                                      ["--agent-args", "--x 1"])
            get = lambda f: flags[flags.index(f) + 1] if f in flags else ""  # noqa: E731
            got = agents_file.build({"agents": f"{name},bash" if name != "bash" else name, "agent_args": "--x 1"},
                                    os.environ["PATH"])["agents"]
            d = got[0]
            self.assertEqual(d["bin"], get("--agent-bin"), name)
            for flag, key in (("--agent-oneshot-argv", "oneshotArgv"), ("--agent-resume-oneshot-argv", "resumeOneshotArgv"),
                              ("--agent-interactive-argv", "interactiveArgv"),
                              ("--agent-resume-interactive-argv", "resumeInteractiveArgv"),
                              ("--agent-args", "agentArgs")):
                self.assertEqual(" ".join(d.get(key, [])), get(flag), (name, key))
            self.assertEqual(d.get("interactivePrompt", "argv"), get("--agent-interactive-prompt"), name)
            self.assertEqual(d.get("streamAdapter", ""), get("--agent-stream-adapter"), name)
            self.assertEqual(d.get("transcriptStore", ""), get("--agent-transcript-store"), name)
            self.assertEqual(d.get("isolated", False), get("--agent-isolated") == "true", name)
            self.assertEqual(d.get("streamOnly", False), get("--agent-stream-only") == "true", name)

    def test_refusals_write_nothing(self):
        for args in (["--agents", "nope"], ["--agents", "claude", "--agent-bin", "x"],
                     ["--agents", "claude", "--transcript-helper", "x"], ["--agents", "all", "--agent-args", "-x"]):
            code, _, err = self.run_py("up", "--as", "t", *args)
            self.assertEqual(code, 2, args)
            self.assertIn("runner.py:", err)
        self.assertFalse(self.path.exists())
        self.assertEqual(self.up, [])

    def test_dry_run_writes_nothing(self):
        code, out, _ = self.run_py("up", "--as", "t", "--agents", "bash", "--dry-run")
        self.assertEqual(code, 0)
        self.assertIn("--agents-file", out)
        self.assertIn('"agents": "bash"', out)
        self.assertFalse(self.path.exists())
        self.assertEqual(self.up, [])

    def test_flags_only_start_is_untouched(self):
        self.run_py("up", "--as", "t", "--agent-bin", "x", "--roots", "/r")
        self.assertEqual(self.up, [("agent-runner-t", ["--agent-bin", "x", "--roots", "/r"])])
        self.assertFalse(self.path.exists())

    def test_a_running_slot_keeps_its_file(self):
        self.run_py("up", "--as", "t", "--agents", "bash")
        before = self.path.read_text()
        self.running = 7
        _, out, _ = self.run_py("up", "--as", "t", "--agents", "claude")
        self.assertEqual(self.path.read_text(), before)
        self.assertIn("refresh-agents", out)

    def test_an_edited_or_foreign_file_is_not_overwritten(self):
        self.run_py("up", "--as", "t", "--agents", "bash")
        doc = self.doc()
        doc["agents"][0]["agentArgs"] = ["-l"]
        for content in (json.dumps(doc), '{"agents": [{"bin": "x"}]}', "{broken"):
            self.path.write_text(content)
            self.up.clear()
            code, _, err = self.run_py("up", "--as", "t", "--agents", "claude")
            self.assertEqual(code, 0)
            self.assertTrue(err)
            self.assertEqual(self.path.read_text(), content)
            self.assertEqual(self.up[0][1][:2], ["--agents-file", str(self.path)])
        # As this writer left it: written again.
        self.path.unlink()
        self.run_py("up", "--as", "t", "--agents", "bash")
        self.run_py("up", "--as", "t", "--agents", "claude")
        self.assertEqual(self.bins(), ["claude"])

    def test_another_checkouts_file(self):
        self.run_py("up", "--as", "t", "--agents", "bash")
        doc = self.doc()
        doc["generated"]["checkout"] = str(self.home)  # exists, is not this one
        self.path.write_text(json.dumps(doc))
        self.up.clear()
        code, _, err = self.run_py("up", "--as", "t", "--agents", "bash")
        self.assertEqual((code, self.up), (2, []))
        self.assertIn("belongs to the checkout", err)
        # Edited since, it still names that checkout's scripts.
        self.path.write_text(json.dumps({**doc, "agents": [{"bin": "x"}]}))
        self.assertEqual(self.run_py("up", "--as", "t", "--agents", "bash")[0], 2)
        self.assertEqual(self.up, [])
        doc["generated"]["checkout"] = str(self.home / "gone")
        self.path.write_text(json.dumps(doc))
        self.assertEqual(self.run_py("up", "--as", "t", "--agents", "bash")[0], 0)
        self.assertEqual(self.doc()["generated"]["checkout"], agents_file.CHECKOUT)

    def test_agents_file_names_another_path(self):
        other = self.home / "x" / "a.json"
        self.run_py("up", "--as", "t", "--agents", "bash", "--agents-file", str(other))
        self.assertTrue(other.exists())
        self.assertFalse(self.path.exists())
        self.assertEqual(self.up[0][1][:2], ["--agents-file", str(other)])


class Refresh(Base):
    def setUp(self):
        super().setUp()
        self.run_py("up", "--as", "t", "--agents", "claude,bash", "--agent-args", "--model x")

    def test_a_preset_change_reaches_every_file(self):
        self.run_py("up", "--as", "u", "--agents", "bash")
        table = json.loads(json.dumps(agent_presets.KNOWN_AGENT_PRESETS))
        table["bash"]["transcriptStore"] = "new"
        with mock.patch.dict(agent_presets.KNOWN_AGENT_PRESETS, table):
            code, out, _ = self.run_py("refresh-agents", "--dry-run")
            self.assertNotIn("new", self.path.read_text())
            code, out, _ = self.run_py("refresh-agents")
        self.assertEqual(code, 0)
        self.assertIn("agent-runner-t.json: changed bash: transcriptStore", out)
        self.assertIn("agent-runner-u.json: changed bash (default): transcriptStore", out)
        self.assertEqual(self.doc()["agents"][1]["transcriptStore"], "new")
        self.assertEqual(self.doc()["agents"][0]["agentArgs"], ["--model", "x"])

    def test_unchanged_is_not_written(self):
        before = self.path.stat().st_mtime_ns
        _, out, _ = self.run_py("refresh-agents", "--as", "t")
        self.assertIn("no change", out)
        self.assertEqual(self.path.stat().st_mtime_ns, before)

    def test_other_agents_and_they_survive_a_restart(self):
        code, out, _ = self.run_py("refresh-agents", "--as", "t", "--agents", "claude,codex")
        self.assertEqual(code, 0)
        self.assertIn("added codex", out)
        self.assertIn("removed bash", out)
        self.assertEqual(self.doc()["agents"][0]["agentArgs"], ["--model", "x"], "the default is the same agent")
        # The slot's registered command line, run again at the next start.
        _, _, err = self.run_py("up", "--as", "t", "--agents", "claude,bash", "--agent-args", "--model x")
        self.assertIn("set by refresh-agents", err)
        self.assertEqual(self.bins(), ["claude", "codex"])
        # Another command line is a newer decision.
        self.run_py("up", "--as", "t", "--agents", "bash")
        self.assertEqual(self.bins(), ["bash"])
        self.run_py("up", "--as", "t", "--agents", "claude,bash", "--agent-args", "--model x")
        self.assertEqual(self.bins(), ["claude", "bash"])

    def test_going_back_forgets_the_change(self):
        self.run_py("refresh-agents", "--as", "t", "--agents", "claude,codex")
        self.run_py("refresh-agents", "--as", "t", "--agents", "claude,bash")
        self.assertNotIn("started_with", self.doc()["generated"])

    def test_the_printed_way_back_goes_back(self):
        self.run_py("up", "--as", "u", "--agents", "bash")
        self.run_py("refresh-agents", "--as", "t", "--agents", "bash,claude")
        up = ("up", "--as", "t", "--agents", "claude,bash", "--agent-args", "--model x")
        _, _, err = self.run_py(*up)
        self.assertEqual(self.bins(), ["bash", "claude"])
        cmd = err.split("`")[1]
        self.assertEqual(self.run_py(*shlex.split(cmd))[0], 0, cmd)
        self.assertNotIn("started_with", self.doc()["generated"])
        self.assertEqual(self.doc()["agents"][0]["agentArgs"], ["--model", "x"])
        self.assertEqual(self.run_py(*up)[2], "")

    def test_an_agent_named_twice(self):
        before = self.path.read_text()
        code, _, err = self.run_py("refresh-agents", "--as", "t", "--agents", "claude,claude")
        self.assertEqual(code, 1)
        self.assertIn("claude twice", err)
        self.assertEqual(self.path.read_text(), before)
        self.assertEqual(self.run_py("up", "--as", "n", "--agents", "bash,bash")[0], 2)

    def test_a_running_slots_file_elsewhere(self):
        other = self.home / "x" / "a.json"
        self.run_py("up", "--as", "z", "--agents", "bash", "--agents-file", str(other))
        (self.home / "run").mkdir()
        (self.home / "run" / "agent-runner-z.argv.json").write_text(json.dumps({"args": self.up[-1][1]}))
        _, out, _ = self.run_py("refresh-agents")
        self.assertNotIn(str(other), out, "not running")
        self.running = 7
        _, out, _ = self.run_py("refresh-agents")
        self.assertIn(f"{other}: no change", out)
        self.assertIn(f"{self.path}: no change", out)

    def test_another_default_drops_its_args(self):
        _, out, _ = self.run_py("refresh-agents", "--as", "t", "--agents", "bash,claude")
        self.assertIn("dropped --agent-args", out)
        self.assertNotIn("agentArgs", self.doc()["agents"][0])

    def test_all_is_judged_on_the_runners_path(self):
        bin_dir = self.home / "bin"
        bin_dir.mkdir()
        for n in ("claude", "codex"):
            (bin_dir / n).write_text("#!/bin/sh\n")
            (bin_dir / n).chmod(0o755)
        if os.name == "nt":
            self.skipTest("PATH lookup needs an extension there")
        with mock.patch.dict(os.environ, {"PATH": str(bin_dir)}):
            self.run_py("up", "--as", "a", "--agents", "all")
        path = agents_file.default_path("agent-runner-a")
        names = lambda: [a["bin"] for a in json.loads(path.read_text())["agents"]]  # noqa: E731
        self.assertEqual(names(), ["claude", "codex"])
        (bin_dir / "codex").unlink()
        before = os.environ["PATH"]
        _, out, _ = self.run_py("refresh-agents", "--as", "a")
        self.assertIn("removed codex", out)
        self.assertEqual(names(), ["claude"])
        self.assertEqual(os.environ["PATH"], before)

    def test_refusals(self):
        self.run_py("up", "--as", "u", "--agents", "bash")
        self.assertEqual(self.run_py("refresh-agents", "--agents", "bash")[0], 2, "two slots, none named")
        self.assertEqual(self.run_py("refresh-agents", "--as", "none")[0], 1)
        before = self.path.read_text()
        self.assertEqual(self.run_py("refresh-agents", "--as", "t", "--agents", "nope")[0], 1)
        self.assertEqual(self.path.read_text(), before)
        doc = self.doc()
        doc["agents"][1]["bin"] = "/mine"
        self.path.write_text(json.dumps(doc))
        code, out, err = self.run_py("refresh-agents")
        self.assertEqual(code, 1)
        self.assertIn("edited by hand", err)
        self.assertIn("agent-runner-u.json: no change", out)
        self.assertEqual(self.doc(), doc)

    def test_names_the_slots_on_flags(self):
        run = self.home / "run"
        run.mkdir()
        (run / "agent-runner-old.argv.json").write_text(json.dumps({"args": ["--agent-bin", "claude"]}))
        (run / "agent-runner-t.argv.json").write_text(json.dumps({"args": ["--agents-file", "x"]}))
        self.running = 7
        _, out, _ = self.run_py("refresh-agents")
        self.assertIn("agent-runner-old: started from flags", out)
        self.assertNotIn("agent-runner-t: started", out)


if __name__ == "__main__":
    unittest.main()
