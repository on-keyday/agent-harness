"""Tests for scripts/agent_binaries.py, the one list of the files an agent needs."""
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import agent_binaries  # noqa: E402


class ProgramFilesTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.dir = Path(temp.name).resolve()

    def executable(self, name):
        p = self.dir / name
        p.write_text("#!/bin/sh\n")
        p.chmod(0o755)
        return p

    def test_a_one_file_agent_is_that_file_under_the_agents_name(self):
        # claude's PATH entry links to a file named after its version.
        payload = self.executable("2.1.0")
        self.executable("2.0.9")
        link = self.dir / "link"
        link.symlink_to(payload)
        self.assertEqual(agent_binaries.program_files("claude", link), [(payload, "claude")])

    def test_codex_brings_its_helpers_and_nothing_else_beside_it(self):
        # In a KVM guest codex sits in ~/.local/bin beside harness-cli and the rest.
        codex, host, server = (self.executable(n) for n in
                               ("codex", "codex-code-mode-host", "codex-exec-server"))
        self.executable("harness-cli")
        (self.dir / "codex-notes.txt").write_text("not executable")
        self.assertEqual(agent_binaries.program_files("codex", codex),
                         [(codex, "codex"), (host, host.name), (server, server.name)])

    def test_a_missing_required_helper_an_unlisted_agent_and_a_missing_binary_are_refused(self):
        codex = self.executable("codex")
        for name, binary, says in (("codex", codex, "codex-code-mode-host"),
                                   ("new-agent", codex, "agent_binaries.py"),
                                   ("claude", self.dir / "absent", "no executable")):
            with self.subTest(name=name), self.assertRaisesRegex(agent_binaries.AgentBinaryError, says):
                agent_binaries.program_files(name, binary)

    def test_the_command_prints_the_list_and_fails_without_output_on_a_refusal(self):
        codex = self.executable("codex")
        cmd = [sys.executable, str(HERE / "agent_binaries.py"), "codex", str(codex)]
        bad = subprocess.run(cmd, capture_output=True, text=True)
        self.assertEqual((bad.returncode, bad.stdout), (2, ""))
        self.assertIn("codex-code-mode-host", bad.stderr)
        host = self.executable("codex-code-mode-host")
        good = subprocess.run(cmd, capture_output=True, text=True, check=True)
        self.assertEqual(good.stdout, f"{codex}\tcodex\n{host}\tcodex-code-mode-host\n")


class OneListTests(unittest.TestCase):
    def test_every_agent_the_podman_wrapper_bridges_has_a_row(self):
        text = (HERE / "sandbox/agent-in-podman.sh").read_text(encoding="utf-8")
        table = text[text.index('case "$AGENT" in\n  claude)'):]
        arms = re.findall(r'^  ([a-z-]+)\)\n(.*?)^    ;;', table[:table.index("\n  *)")], re.M | re.S)
        bridged = {name for name, body in arms if re.search(r'^    A_HOST_BIN="[^"]', body, re.M)}
        self.assertIn("codex", bridged)
        self.assertEqual(bridged, set(agent_binaries.AGENTS))


if __name__ == "__main__":
    unittest.main()
