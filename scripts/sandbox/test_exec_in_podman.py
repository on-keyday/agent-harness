"""exec-in-podman.sh against a stand-in podman: what it refuses, and what it
asks podman for. That the command then runs as the agent, with the agent's
environment, in the same container is a property of a real container and is
measured by probe_exec.sh, not here."""
import json
import os
import subprocess
import tempfile
import unittest
from pathlib import Path

ENTRY = Path(__file__).resolve().parent / "exec-in-podman.sh"
TASK = "0123456789abcdef0123456789abcdef"

FAKE_PODMAN = r'''#!/usr/bin/env python3
import json, os, sys
state = os.environ["FAKE_PODMAN_STATE"]
with open(os.path.join(state, "calls.jsonl"), "a") as f:
    f.write(json.dumps(sys.argv[1:]) + "\n")
if sys.argv[1] == "ps":
    sys.stdout.write(open(os.path.join(state, "ps")).read())
    sys.exit(int(open(os.path.join(state, "ps-rc")).read()))
if sys.argv[1] == "exec":
    sys.exit(int(open(os.path.join(state, "exec-rc")).read()))
sys.exit(0)
'''


class ExecEntryTests(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: subprocess.run(["rm", "-rf", str(self.tmp)]))
        bin_dir = self.tmp / "bin"
        bin_dir.mkdir()
        fake = bin_dir / "podman"
        fake.write_text(FAKE_PODMAN)
        fake.chmod(0o755)
        self.state = self.tmp / "state"
        self.state.mkdir()
        self.set(ps="", ps_rc=0, exec_rc=0)
        self.cwd = self.tmp / "worktree"
        self.cwd.mkdir()
        self.env = {"PATH": f"{bin_dir}:{os.environ['PATH']}", "FAKE_PODMAN_STATE": str(self.state),
                    "HARNESS_TASK_ID": TASK}

    def set(self, ps=None, ps_rc=None, exec_rc=None):
        for name, value in (("ps", ps), ("ps-rc", ps_rc), ("exec-rc", exec_rc)):
            if value is not None:
                (self.state / name).write_text(str(value))

    def run_entry(self, *argv, env=None):
        p = subprocess.run([str(ENTRY), *argv], cwd=self.cwd, env=self.env if env is None else env,
                           capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=30)
        return p.returncode, p.stderr

    def calls(self, verb):
        f = self.state / "calls.jsonl"
        rows = [json.loads(line) for line in f.read_text().splitlines()] if f.exists() else []
        return [r for r in rows if r[0] == verb]

    def test_runs_in_the_tasks_container_as_this_user(self):
        self.set(ps="cafe01\n")
        rc, err = self.run_entry("--", "ls", "-la", "a b")
        self.assertEqual(rc, 0, err)
        self.assertEqual(self.calls("ps")[0][-1], f"label=harness.task={TASK}")
        argv = next(c for c in self.calls("exec") if "-w" in c)
        self.assertEqual(argv[argv.index("--user") + 1], f"{os.getuid()}:{os.getgid()}")
        self.assertEqual(argv[argv.index("-w") + 1], str(self.cwd))
        self.assertIn("cafe01", argv)
        self.assertNotIn("-t", argv, "no terminal was given, so none is asked for")
        self.assertEqual(argv[-3:], ["ls", "-la", "a b"], "the argv arrives as the words it was given")

    def test_the_commands_exit_code_is_the_entrys(self):
        self.set(ps="cafe01\n", exec_rc=7)
        rc, err = self.run_entry("--", "false")
        self.assertEqual(rc, 7, err)

    def test_refuses_without_a_container_and_runs_nothing(self):
        rc, err = self.run_entry("--", "touch", "x")
        self.assertEqual(rc, 125, err)
        self.assertIn("no running sandbox container", err)
        self.assertIn("exec --host", err)
        self.assertEqual(self.calls("exec"), [])

    def test_refuses_to_pick_between_two_containers(self):
        self.set(ps="cafe01\ncafe02\n")
        rc, err = self.run_entry("--", "true")
        self.assertEqual(rc, 125, err)
        self.assertIn("2 running containers", err)
        self.assertEqual(self.calls("exec"), [])

    def test_refuses_without_a_task_id(self):
        self.set(ps="cafe01\n")
        for task in (None, "", "not-a-task-id", TASK + " x", TASK[:-1], TASK + "0"):
            with self.subTest(task=task):
                env = dict(self.env)
                env.pop("HARNESS_TASK_ID")
                if task is not None:
                    env["HARNESS_TASK_ID"] = task
                rc, err = self.run_entry("--", "true", env=env)
                self.assertEqual(rc, 125, err)
        self.assertEqual(self.calls("exec"), [])
        self.assertEqual(self.calls("ps"), [], "a refused id is never put into a podman filter")

    def test_refuses_when_podman_cannot_list(self):
        self.set(ps="", ps_rc=125)
        rc, err = self.run_entry("--", "true")
        self.assertEqual(rc, 125, err)
        self.assertIn("could not list", err)
        self.assertEqual(self.calls("exec"), [])


if __name__ == "__main__":
    unittest.main()
