"""Offline regressions for agent-in-podman.sh --runtime=firecracker (stages 1, 2a).

`sandbox-vm` is a stub that records its argv and the run config it is given;
what the real one does is tested in cmd/sandbox-vm and measured live. See
docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md.
"""

import json
import os
import subprocess
import tempfile
import time
import unittest
from pathlib import Path

WRAPPER = Path(__file__).resolve().parent / "agent-in-podman.sh"

PODMAN = """#!/bin/sh
case "$1 $2" in
"image inspect") echo sha256:0123456789abcdef0123456789abcdef ;;
esac
exit 0
"""

# sandbox-vm stand-in: `rootfs` prints a path; `run` saves its config and
# exits (writing <run_dir>/synced when STUB_SYNCED=1, and the run's disk and
# record so the reaper has something to rescue from); `rescue` logs.
VM = """#!/usr/bin/env python3
import json, os, sys
log = os.environ["STUB_LOG"]
with open(log, "a") as f:
    f.write(json.dumps(sys.argv[1:]) + "\\n")
cmd = sys.argv[1]
if cmd == "rootfs":
    print(os.path.join(os.environ["TMPDIR"], "rootfs-stub.ext4"))
elif cmd == "run":
    cfg = sys.argv[sys.argv.index("--config") + 1]
    c = json.load(open(cfg))
    with open(log + ".runcfg", "w") as f:
        json.dump(c, f)
    open(os.path.join(c["run_dir"], "worktree.ext4"), "w").close()
    open(os.path.join(c["run_dir"], "record.json"), "w").write("{}")
    with open(os.path.join(c["run_dir"], "pgid"), "w") as f:
        f.write(str(os.getpgrp()) + "\\n")
    if os.environ.get("STUB_CONNECTED", "1") == "1":
        open(os.path.join(c["run_dir"], "connected"), "w").close()
    if os.environ.get("STUB_SYNCED") == "1":
        open(os.path.join(c["run_dir"], "synced"), "w").close()
    sys.exit(int(os.environ.get("STUB_RUN_RC", "0")))
elif cmd == "rescue":
    if os.environ.get("STUB_RESCUE_RC", "0") != "0":
        print("rescue failed (stub)")
        sys.exit(int(os.environ["STUB_RESCUE_RC"]))
    print("rescued 3 entries to " + sys.argv[sys.argv.index("--out") + 1])
"""


class FirecrackerTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.tmp = Path(self._tmp.name)
        self.stubs = self.tmp / "stubs"
        self.stubs.mkdir()

        def stub(name, body):
            p = self.stubs / name
            p.write_text(body)
            p.chmod(0o755)
            return p

        stub("podman", PODMAN)
        self.vm = stub("sandbox-vm", VM)
        self.vm_init = stub("sandbox-vm-init", "")
        self.fc = stub("firecracker", "#!/bin/sh\nexit 0\n")
        self.proxy = stub("sandbox-connect-proxy", "#!/bin/sh\nexit 0\n")
        stub("harness-cli", "#!/bin/sh\nexit 0\n")
        for tool in ("pasta", "nft", "nsenter", "debugfs", "e2fsck", "mkfs.ext4"):
            stub(tool, "#!/bin/sh\nexit 0\n")
        self.kernel = self.tmp / "vmlinux"
        self.kernel.write_text("k")
        self.kvm = self.tmp / "kvm"
        self.kvm.write_text("")
        repo = self.tmp / "repo"
        subprocess.run(["git", "init", "-q", str(repo)], check=True)
        (repo / "a.txt").write_text("a")
        subprocess.run(["git", "-C", str(repo), "add", "a.txt"], check=True)
        subprocess.run(["git", "-C", str(repo), "-c", "user.email=t@example.invalid", "-c", "user.name=t",
                        "commit", "-qm", "init"], check=True)
        self.wt = self.tmp / "wt"
        subprocess.run(["git", "-C", str(repo), "worktree", "add", "-q", str(self.wt), "-b", "t"], check=True)
        (self.wt / "src").mkdir()
        self.repo = repo
        self.entry = self.tmp / "bash-in-podman.sh"
        self.entry.symlink_to(WRAPPER)
        self.log = self.tmp / "calls.log"

    def tearDown(self):
        self._tmp.cleanup()

    def env(self, extra=None):
        e = {
            "PATH": f"{self.stubs}:/usr/bin:/bin",
            "TMPDIR": str(self.tmp),
            "HOME": str(self.tmp),
            "XDG_CACHE_HOME": str(self.tmp / "cache"),
            "XDG_STATE_HOME": str(self.tmp / "state"),
            "STUB_LOG": str(self.log),
            "HARNESS_TASK_ID": "0123456789abcdef0123456789abcdef",
            "HARNESS_SANDBOX_VM_BIN": str(self.vm),
            "HARNESS_SANDBOX_VM_INIT": str(self.vm_init),
            "HARNESS_SANDBOX_FIRECRACKER": str(self.fc),
            "HARNESS_SANDBOX_FC_KERNEL": str(self.kernel),
            "HARNESS_SANDBOX_KVM": str(self.kvm),
            "HARNESS_SANDBOX_RELAY_BIN": str(self.proxy),
        }
        e.update(extra or {})
        return {k: v for k, v in e.items() if v is not None}

    def run_wrapper(self, *args, env=None, cwd=None):
        cmd = [str(self.entry), "--runtime=firecracker", *args]
        return subprocess.run(cmd, cwd=cwd or self.wt, env=self.env(env), stdin=subprocess.DEVNULL,
                              capture_output=True, text=True, timeout=60)

    def calls(self):
        return [json.loads(l) for l in self.log.read_text().splitlines()] if self.log.exists() else []

    def config(self):
        return json.loads(Path(str(self.log) + ".runcfg").read_text())

    def runs_dir(self):
        return self.tmp / "cache/harness/sandbox/firecracker/runs"

    def test_refusals(self):
        seed = self.wt / "mem"
        seed.mkdir()
        (seed / "MEMORY.md").write_text("x")
        cases = [
            ("agent", ["--sandbox-agent", "claude", "--omit-harness-cli"], {}, None, "bash"),
            ("mount-auth", ["--mount-auth", "--omit-harness-cli"], {}, None, "--mount-auth"),
            ("history-window", ["--history-window", "--omit-harness-cli"], {}, None, "--history-window"),
            ("token-auth", ["--token-auth", "--omit-harness-cli"], {}, None, "--token-auth"),
            ("memory-seed", [f"--memory-seed={seed}", "--omit-harness-cli"], {}, None, "--memory-seed"),
            ("toolchain", ["--toolchain=go", "--omit-harness-cli"], {}, None, "--toolchain"),
            ("host-http", ["--omit-harness-cli"], {"HARNESS_SANDBOX_HOST_HTTP": "8090"}, None, "HARNESS_SANDBOX_HOST_HTTP"),
            ("firewall", ["--firewall", "--omit-harness-cli"], {}, None, "--firewall"),
            ("no-firewall", ["--no-firewall", "--omit-harness-cli"], {}, None, "--no-firewall"),
            ("noworktree", ["--omit-harness-cli"], {}, self.repo, "linked worktree"),
            ("no kvm", ["--omit-harness-cli"], {"HARNESS_SANDBOX_KVM": str(self.tmp / "nokvm")}, None, "kvm"),
            ("no firecracker", ["--omit-harness-cli"], {"HARNESS_SANDBOX_FIRECRACKER": str(self.tmp / "nofc")}, None, "HARNESS_SANDBOX_FIRECRACKER"),
            ("no kernel", ["--omit-harness-cli"], {"HARNESS_SANDBOX_FC_KERNEL": None}, None, "HARNESS_SANDBOX_FC_KERNEL"),
            ("memory none", ["--omit-harness-cli"], {"HARNESS_SANDBOX_MEMORY": "none"}, None, "HARNESS_SANDBOX_MEMORY"),
        ]
        for name, args, env, cwd, reason in cases:
            with self.subTest(name):
                if self.log.exists():
                    self.log.unlink()
                r = self.run_wrapper(*args, env=env, cwd=cwd)
                self.assertEqual(r.returncode, 2, r.stderr)
                self.assertIn(reason, r.stderr)
                self.assertIn("firecracker", r.stderr)
                self.assertEqual([c for c in self.calls() if c[:1] == ["run"]], [])
                self.assertFalse(self.runs_dir().exists() and any(self.runs_dir().iterdir()))

    def test_launch_config(self):
        r = self.run_wrapper("--omit-harness-cli", "--writable=src", "-c", "echo hi",
                             env={"HARNESS_SANDBOX_CPUS": "1.5", "HARNESS_SANDBOX_MEMORY": "2g"})
        self.assertEqual(r.returncode, 0, r.stderr)
        rootfs = [c for c in self.calls() if c[:1] == ["rootfs"]]
        self.assertEqual(len(rootfs), 1, self.calls())
        self.assertIn("sha256:0123456789abcdef0123456789abcdef", rootfs[0])
        c = self.config()
        wt = str(self.wt.resolve())
        self.assertEqual((c["vcpus"], c["mem_mib"]), (2, 2048))
        self.assertEqual(c["argv"], ["/usr/local/bin/sandbox-agent-launch.sh", "-c", "echo hi"])
        self.assertIn("SANDBOX_AGENT_BIN=/bin/bash", c["env"])
        self.assertEqual(c["worktree"], wt)
        self.assertEqual(c["git_common"], str((self.repo / ".git").resolve()))
        self.assertEqual(c["writable"], ["src"])
        self.assertEqual(c["proxy_port"], 18080)
        self.assertEqual(c["rootfs"], str(self.tmp / "rootfs-stub.ext4"))
        self.assertEqual(c["firecracker"], str(self.fc))
        self.assertEqual(c["kernel"], str(self.kernel))
        self.assertEqual((c["uid"], c["gid"]), (os.getuid(), os.getgid()))
        self.assertTrue(c["rescue_dir"].startswith(str(self.tmp / "state/harness/sandbox/rescue/0123456789abcdef")), c["rescue_dir"])
        self.assertTrue(c["run_dir"].startswith(str(self.runs_dir()) + "/"), c["run_dir"])
        self.assertTrue(any(e.startswith("SANDBOX_AGENT_DOMAINS=") for e in c["proxy_env"]), c["proxy_env"])

    def test_defaults(self):
        r = self.run_wrapper("--omit-harness-cli")
        self.assertEqual(r.returncode, 0, r.stderr)
        c = self.config()
        self.assertEqual((c["vcpus"], c["mem_mib"]), (2, 3072))

    def test_summary_line(self):
        r = self.run_wrapper("--omit-harness-cli", env={"HARNESS_SANDBOX_PIDS": "64"})
        self.assertEqual(r.returncode, 0, r.stderr)
        line = next(l for l in r.stderr.splitlines() if l.startswith("[agent-in-podman] agent="))
        for token in ("runtime=firecracker", "vcpus=2", "mem=3g", "worktree=copy", "pids=64(ignored)"):
            self.assertIn(" " + token, line + " ")
        self.assertIn("HARNESS_SANDBOX_PIDS", r.stderr)

    def wait_for(self, cond, timeout=15):
        end = time.time() + timeout
        while time.time() < end:
            if cond():
                return True
            time.sleep(0.2)
        return False

    def test_reaper_rescues_when_not_synced(self):
        r = self.run_wrapper("--omit-harness-cli")
        self.assertEqual(r.returncode, 0, r.stderr)
        run_dir = Path(self.config()["run_dir"])
        self.assertTrue(self.wait_for(lambda: any(c[:1] == ["rescue"] for c in self.calls())), self.calls())
        call = next(c for c in self.calls() if c[:1] == ["rescue"])
        self.assertEqual(call[call.index("--disk") + 1], str(run_dir / "worktree.ext4"))
        self.assertEqual(call[call.index("--record") + 1], str(run_dir / "record.json"))
        self.assertEqual(call[call.index("--out") + 1], self.config()["rescue_dir"])
        self.assertTrue(self.wait_for(lambda: not run_dir.exists()), "run dir left")
        log = (self.tmp / "sandbox-reaper.log").read_text()
        self.assertIn("rescued 3 entries", log)

    def test_reaper_keeps_the_disk_when_the_rescue_fails(self):
        r = self.run_wrapper("--omit-harness-cli", env={"STUB_RESCUE_RC": "1"})
        self.assertEqual(r.returncode, 0, r.stderr)
        c = self.config()
        run_dir, rescue = Path(c["run_dir"]), Path(c["rescue_dir"])
        self.assertTrue(self.wait_for(lambda: not run_dir.exists()), "run dir left")
        self.assertTrue((rescue / "worktree.ext4").exists(), "the disk was deleted after a failed rescue")
        self.assertTrue((rescue / "record.json").exists())

    def test_reaper_skips_rescue_before_the_guest_connected(self):
        r = self.run_wrapper("--omit-harness-cli", env={"STUB_CONNECTED": "0"})
        self.assertEqual(r.returncode, 0, r.stderr)
        run_dir = Path(self.config()["run_dir"])
        self.assertTrue(self.wait_for(lambda: not run_dir.exists()), "run dir left")
        self.assertEqual([c for c in self.calls() if c[:1] == ["rescue"]], [])

    def test_reaper_skips_rescue_when_synced(self):
        r = self.run_wrapper("--omit-harness-cli", env={"STUB_SYNCED": "1"})
        self.assertEqual(r.returncode, 0, r.stderr)
        run_dir = Path(self.config()["run_dir"])
        self.assertTrue(self.wait_for(lambda: not run_dir.exists()), "run dir left")
        self.assertEqual([c for c in self.calls() if c[:1] == ["rescue"]], [])


    # --- stage 2a: the harness-cli bridge -------------------------------

    def summary(self, r):
        return next(l for l in r.stderr.splitlines() if l.startswith("[agent-in-podman] agent=")) + " "

    def test_bridge_config(self):
        r = self.run_wrapper(env={"HARNESS_SERVER_CID": "tcp:192.0.2.10:7000-*", "HARNESS_TASK_ID": "t1"})
        self.assertEqual(r.returncode, 0, r.stderr)
        c = self.config()
        self.assertEqual(c["programs"], [{"host": str((self.stubs / "harness-cli").resolve()), "guest": "/usr/local/bin/harness-cli"}])
        self.assertIn("HARNESS_TASK_ID", c["pass_env"])
        self.assertNotIn("HARNESS_SERVER_CID", c["pass_env"])
        for excluded in ("HARNESS_SANDBOX_ISOLATED_SEED", "HARNESS_SANDBOX_RUN_ARCHIVE", "HARNESS_MEMORY_DIR"):
            self.assertNotIn(excluded, c["pass_env"])
        self.assertEqual(c["server"], {"transport": "tcp", "proto": "tcp", "ip": "192.0.2.10", "port": 7000, "id": "*",
                                       "host_loopback": False})
        self.assertEqual(c["cache"], str(self.tmp / "cache/harness/sandbox/firecracker"))
        line = self.summary(r)
        self.assertIn(" harness-cli=on ", line)
        self.assertIn(" server-forward=tcp/7000 ", line)

    def test_bridge_excludes_host_paths(self):
        seed = self.tmp / "seed"
        seed.mkdir()
        r = self.run_wrapper(env={"HARNESS_SERVER_CID": "tcp:192.0.2.10:7000-*", "HARNESS_SANDBOX_RUN_ARCHIVE": str(self.tmp / "arch"),
                                  "HARNESS_MEMORY_DIR": str(self.tmp / "mem")})
        self.assertEqual(r.returncode, 0, r.stderr)
        c = self.config()
        self.assertNotIn("HARNESS_SANDBOX_RUN_ARCHIVE", c["pass_env"])
        self.assertNotIn("HARNESS_MEMORY_DIR", c["pass_env"])

    def test_bridge_loopback_server(self):
        r = self.run_wrapper(env={"HARNESS_SERVER_CID": "udp:127.0.0.1:7001-ab"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.config()["server"], {"transport": "udp", "proto": "udp", "ip": "", "port": 7001, "id": "ab",
                                                   "host_loopback": True})
        self.assertEqual(self.summary(r).count("server-forward="), 1, self.summary(r))
        self.assertIn(" server-forward=udp/7001 ", self.summary(r))
        # The podman loopback forward (pasta -T on the container's loopback)
        # does not apply: 18080 is the proxy's port there, not in the VM.
        r = self.run_wrapper(env={"HARNESS_SERVER_CID": "tcp:127.0.0.1:18080-*"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.config()["server"]["port"], 18080)

    def test_bridge_config_holds_names_not_values(self):
        r = self.run_wrapper(env={"HARNESS_SERVER_CID": "tcp:192.0.2.10:7000-*", "HARNESS_TASK_KEY": "SECRET-VALUE-123"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("HARNESS_TASK_KEY", self.config()["pass_env"])
        self.assertNotIn("SECRET-VALUE-123", Path(str(self.log) + ".runcfg").read_text())

    def test_bridge_unforwardable_server_warns(self):
        own = subprocess.run(["ip", "-4", "-o", "addr", "show"], capture_output=True, text=True).stdout.split()
        own = [w.split("/")[0] for i, w in enumerate(own) if own[i - 1] == "inet" and not w.startswith("127.")]
        # 127.0.0.2: pasta maps the gateway to the host's 127.0.0.1 only, so
        # another loopback address would land on whatever listens there.
        cases = ["tcp:server.example:7000-*", "tcp:[::1]:7000-*", "tcp:192.0.2.10:x-*", "tcp:127.0.0.2:7000-*"]
        if own:
            cases.append(f"tcp:{own[0]}:7000-*")
        for cid in cases:
            with self.subTest(cid):
                r = self.run_wrapper(env={"HARNESS_SERVER_CID": cid})
                self.assertEqual(r.returncode, 0, r.stderr)
                self.assertIn("cannot be forwarded into the VM", r.stderr)
                self.assertIn("will not connect", r.stderr)
                c = self.config()
                self.assertNotIn("server", c)
                self.assertEqual(len(c["programs"]), 1)
                self.assertNotIn("server-forward=", self.summary(r))

    def test_omit_keeps_stage1_config(self):
        r = self.run_wrapper("--omit-harness-cli", env={"HARNESS_SERVER_CID": "tcp:192.0.2.10:7000-*"})
        self.assertEqual(r.returncode, 0, r.stderr)
        c = self.config()
        self.assertEqual((c["programs"], c["pass_env"]), ([], []))
        self.assertNotIn("server", c)
        self.assertIn(" harness-cli=off ", self.summary(r))


if __name__ == "__main__":
    unittest.main()
