"""Offline regressions for agent-in-podman.sh --runtime=firecracker (stages 1, 2a).

`sandbox-vm` is a stub that records its argv and the run config it is given;
what the real one does is tested in cmd/sandbox-vm and measured live. See
docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md.
"""

import json
import os
import subprocess
import sys
import tarfile
import tempfile
import time
import unittest
from pathlib import Path

WRAPPER = Path(__file__).resolve().parent / "agent-in-podman.sh"

PODMAN = """#!/bin/sh
case "$1 $2" in
"image inspect") case "$*" in *Labels*) echo "${STUB_LABEL-1}" ;; *) echo sha256:0123456789abcdef0123456789abcdef ;; esac ;;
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
    if os.environ.get("STUB_STATE") == "1":
        open(os.path.join(c["run_dir"], "state.ext4"), "w").write("img")
    if os.environ.get("STUB_SYNCED") == "1":
        open(os.path.join(c["run_dir"], "synced"), "w").close()
    sys.exit(int(os.environ.get("STUB_RUN_RC", "0")))
elif cmd == "extract":
    if os.environ.get("STUB_EXTRACT_RC", "0") != "0":
        sys.exit(int(os.environ["STUB_EXTRACT_RC"]))
    out = sys.argv[sys.argv.index("--out") + 1]
    os.makedirs(out)
    open(os.path.join(out, "from-guest"), "w").write("g")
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
            ("agent", ["--sandbox-agent", "codex", "--omit-harness-cli"], {}, None, "codex"),
            ("agent agy", ["--sandbox-agent", "agy", "--omit-harness-cli"], {}, None, "agy"),
            ("agent kiro", ["--sandbox-agent", "kiro", "--omit-harness-cli"], {}, None, "kiro"),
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
            ("sync interval word", ["--omit-harness-cli"], {"HARNESS_SANDBOX_FC_SYNC_INTERVAL": "abc"}, None, "HARNESS_SANDBOX_FC_SYNC_INTERVAL"),
            ("sync interval big", ["--omit-harness-cli"], {"HARNESS_SANDBOX_FC_SYNC_INTERVAL": "4000"}, None, "HARNESS_SANDBOX_FC_SYNC_INTERVAL"),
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

    def test_allow_net_reaches_the_proxy(self):
        # The proxy runs outside the guest, from proxy_env alone: a setting left
        # out of that list is dropped without a word.
        self.proxy.write_text('#!/bin/sh\n[ "$1" = allow-net-spec ] && echo "$2"\nexit 0\n')
        r = self.run_wrapper("--omit-harness-cli", "--allow-net=10.0.0.0/8",
                             env={"SANDBOX_PROXY_ALLOW_NET": "198.51.100.0/24"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("SANDBOX_PROXY_ALLOW_NET=10.0.0.0/8,198.51.100.0/24", self.config()["proxy_env"])
        r = self.run_wrapper("--omit-harness-cli")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse([e for e in self.config()["proxy_env"] if e.startswith("SANDBOX_PROXY_ALLOW_NET")])

    def test_defaults(self):
        r = self.run_wrapper("--omit-harness-cli")
        self.assertEqual(r.returncode, 0, r.stderr)
        c = self.config()
        self.assertEqual((c["vcpus"], c["mem_mib"]), (2, 3072))

    def test_sync_interval(self):
        r = self.run_wrapper("--omit-harness-cli")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.config()["sync_interval"], 5)
        self.assertIn(" sync=5s", self.summary(r))
        r = self.run_wrapper("--omit-harness-cli", env={"HARNESS_SANDBOX_FC_SYNC_INTERVAL": "0"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.config()["sync_interval"], 0)
        self.assertIn(" sync=end", self.summary(r))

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


    # --- stage 2b: claude, pi, opencode ---------------------------------

    def agents_home(self):
        """Host state for the three agents, a relay stand-in, the binaries."""
        if getattr(self, "_agents_env", None):
            return dict(self._agents_env)
        h = self.tmp
        (h / ".claude/skills/s").mkdir(parents=True)
        (h / ".claude/skills/s/SKILL.md").write_text("skill")
        (h / ".claude/.credentials.json").write_text(json.dumps({"claudeAiOauth": {
            "accessToken": "real-access", "refreshToken": "real-refresh", "subscriptionType": "max", "rateLimitTier": "t"}}))
        (h / ".claude/settings.json").write_text('{"host": "settings"}')
        (h / ".claude/CLAUDE.md").write_text("# host")
        (h / ".claude/projects/p").mkdir(parents=True)
        (h / ".claude/projects/p/conv.jsonl").write_text("{}")
        (h / ".claude.json").write_text('{"host": "state"}')
        bin_dir = h / ".local/bin"
        bin_dir.mkdir(parents=True)
        for name in ("claude", "codex", "agy", "kiro-cli"):
            (bin_dir / name).write_text("#!/bin/sh\n")
            (bin_dir / name).chmod(0o755)
        pkg = h / "pi-pkg"
        (pkg / "dist/bundle").mkdir(parents=True)
        (pkg / "dist/bundle/cli.js").write_text("#!/bin/sh\n")
        (pkg / "dist/bundle/cli.js").chmod(0o755)
        (h / ".pi/agent/bin").mkdir(parents=True)
        (h / ".pi/agent/auth.json").write_text(json.dumps({"openrouter": {"type": "api_key", "key": "SECRET-PI-KEY"}}))
        (h / ".pi/agent/settings.json").write_text(json.dumps({"defaultProvider": "openrouter"}))
        (h / ".pi/agent/sessions/s").mkdir(parents=True)
        oc = self.tmp / "opencode-bin/opencode"
        oc.parent.mkdir()
        oc.write_text("#!/bin/sh\n")
        oc.chmod(0o755)
        for rel in (".config/opencode", ".cache/opencode", ".local/state/opencode", ".local/share/opencode/storage", ".local/share/opencode/snapshot"):
            (h / rel).mkdir(parents=True, exist_ok=True)
        (h / ".config/opencode/opencode.json").write_text("{}")
        (h / ".cache/opencode/x").write_text("x")
        (h / ".local/state/opencode/model.json").write_text("{}")
        (h / ".local/share/opencode/opencode.db").write_text("sessions")
        (h / ".local/share/opencode/auth.json").write_text('{"k": "v"}')
        relay = self.stubs / "fake-relay"
        relay.write_text(f"#!{sys.executable}\n" + (
            "import os,socket,sys,time\n"
            "a = sys.argv[1:]\n"
            # The rules' check: the real one prints them back normalised.
            "if a[:1] == ['inject-allow-spec']: print(a[1]); sys.exit(0)\n"
            "if not a or a[0] != 'relay': sys.exit(0)\n"
            "s = socket.socket(socket.AF_UNIX); s.bind(a[a.index('--socket') + 1])\n"
            "ppid = int(a[a.index('--parent-pid') + 1])\n"
            "while True:\n"
            "    try: os.kill(ppid, 0)\n"
            "    except OSError: break\n"
            "    time.sleep(0.05)\n"))
        relay.chmod(0o755)
        self._agents_env = {"HARNESS_SANDBOX_RELAY_BIN": str(relay), "HARNESS_SANDBOX_PI_PKG": str(pkg),
                            "HARNESS_SANDBOX_OPENCODE_BIN": str(oc)}
        return dict(self._agents_env)

    def run_agent(self, agent, *args, env=None):
        e = self.agents_home()
        e.update(env or {})
        return self.run_wrapper("--sandbox-agent", agent, "--omit-harness-cli", *args, env=e)

    def staged(self):
        return Path(self.config()["state_dir"])

    def test_resume_refused(self):
        for agent, arg in (("claude", "--continue"), ("opencode", "-c"), ("pi", "--resume")):
            with self.subTest(agent):
                if self.log.exists():
                    self.log.unlink()
                r = self.run_agent(agent, arg, "x")
                self.assertEqual(r.returncode, 2, r.stderr)
                self.assertIn(arg, r.stderr)
                self.assertEqual([c for c in self.calls() if c[:1] == ["run"]], [])

    def test_claude_default(self):
        r = self.run_agent("claude", "-p", "hi")
        self.assertEqual(r.returncode, 0, r.stderr)
        c = self.config()
        self.assertIn({"host": str((self.tmp / ".local/bin/claude").resolve()), "guest": "/usr/local/bin/claude"}, c["programs"])
        st = self.staged()
        self.assertEqual((st / ".claude.json").read_text(), '{"host": "state"}')
        self.assertEqual((st / ".claude/settings.json").read_text(), '{"host": "settings"}')
        self.assertEqual((st / ".claude/skills/s/SKILL.md").read_text(), "skill")
        self.assertFalse((st / ".claude/projects/p").exists(), "a conversation was copied")
        self.assertFalse((st / ".claude/.credentials.json").exists(), "the credential was copied")
        self.assertIn("ANTHROPIC_BASE_URL=http://169.254.200.1:18081", c["env"])
        self.assertIn("CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-sandbox-placeholder", c["env"])
        self.assertIn("SANDBOX_INJECT_UPSTREAM=unix:/run/harness-relay/sock", c["proxy_env"])
        self.assertIn("SANDBOX_INJECT_PORT=18081", c["proxy_env"])
        self.assertFalse(any(e.startswith("SANDBOX_INJECT") for e in c["env"]), c["env"])
        self.assertTrue(c["relay_socket"].endswith("/sock") and os.path.isabs(c["relay_socket"]), c["relay_socket"])
        self.assertEqual(c["inject_port"], 18081)
        self.assertEqual(c["proxy_pass_env"], [])
        self.assertIn(" auth=inject", self.summary(r))
        # No conversation store enters the VM: nothing is shared.
        self.assertIn(" history=none", self.summary(r))
        self.assertIn("SANDBOX_HISTORY=none", c["env"])

    def test_pi_key_by_name(self):
        r = self.run_agent("pi", "-p", "hi")
        self.assertEqual(r.returncode, 0, r.stderr)
        c = self.config()
        self.assertEqual(c["proxy_pass_env"], ["SANDBOX_INJECT_KEY"])
        self.assertNotIn("SECRET-PI-KEY", Path(str(self.log) + ".runcfg").read_text())
        for f in self.staged().rglob("*"):
            if f.is_file():
                self.assertNotIn("SECRET-PI-KEY", f.read_text(errors="replace"), f)
        models = json.loads((self.staged() / ".pi/agent/models.json").read_text())
        self.assertEqual(models["providers"]["openrouter"]["baseUrl"], "http://169.254.200.1:18081/api/v1")
        pkg = str((self.tmp / "pi-pkg").resolve())
        self.assertIn({"host": pkg, "guest": pkg}, c["programs"])
        self.assertTrue((self.staged() / ".pi/agent/settings.json").exists())
        self.assertFalse((self.staged() / ".pi/agent/sessions/s").exists(), "a session was copied")
        self.assertIn("SANDBOX_INJECT_UPSTREAM=https://openrouter.ai", c["proxy_env"])
        # The injector's rules reach the VM's proxy with the upstream.
        self.assertIn("SANDBOX_INJECT_ALLOW=POST /api/v1/chat/completions,POST /api/v1/responses,GET /api/v1/models", c["proxy_env"])
        self.assertIn("SANDBOX_INJECT_WEB_SEARCH=on", c["proxy_env"])
        r = self.run_agent("pi", "--no-web-search", "-p", "hi")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("SANDBOX_INJECT_WEB_SEARCH=off", self.config()["proxy_env"])

    def test_pi_injects_on_an_image_without_the_label(self):
        # The VM's injector is the host's binary (proxy_bin), which the wrapper has checked
        # with inject-allow-spec; the image's own proxy is not run, so its label says nothing.
        r = self.run_agent("pi", "-p", "hi", env={"STUB_LABEL": ""})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("SANDBOX_INJECT_ALLOW=POST /api/v1/chat/completions,POST /api/v1/responses,GET /api/v1/models", self.config()["proxy_env"])

    def test_opencode_default_copy(self):
        r = self.run_agent("opencode", "run", "hi")
        self.assertEqual(r.returncode, 0, r.stderr)
        st = self.staged()
        for rel in (".config/opencode/opencode.json", ".cache/opencode/x", ".local/state/opencode/model.json",
                    ".local/share/opencode/auth.json"):
            self.assertTrue((st / rel).is_file(), rel)
        for rel in ("opencode.db", "storage", "snapshot"):
            self.assertFalse((st / ".local/share/opencode" / rel).exists(), rel)
        self.assertEqual(self.config()["inject_port"], 0)
        self.assertIn(" history=none", self.summary(r))
        self.assertIn(" auth=copy", self.summary(r))
        (self.tmp / ".local/share/opencode/auth.json").unlink()
        r = self.run_agent("opencode", "run", "hi")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse((self.staged() / ".local/share/opencode").exists())

    def test_isolated_seed_only(self):
        seed = self.tmp / "seed"
        (seed / ".claude").mkdir(parents=True)
        (seed / ".claude/settings.json").write_text('{"seed": 1}')
        r = self.run_agent("claude", "--isolated-state", "-p", "hi", env={"HARNESS_SANDBOX_ISOLATED_SEED": str(seed)})
        self.assertEqual(r.returncode, 0, r.stderr)
        c, st = self.config(), self.staged()
        self.assertEqual((st / ".claude/settings.json").read_text(), '{"seed": 1}')
        self.assertFalse((st / ".claude/skills").exists(), "a host skill came in")
        self.assertEqual((c["relay_socket"], c["inject_port"]), ("", 0))
        r = self.run_agent("claude", "--isolated-state", "--inject-auth", "-p", "hi",
                           env={"HARNESS_SANDBOX_ISOLATED_SEED": str(seed)})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.config()["inject_port"], 18081)

    def test_state_staging_bound(self):
        self.agents_home()
        big = self.tmp / "big"
        with open(big, "wb") as f:
            f.truncate(5 << 30)
        (self.tmp / ".claude/skills/huge").symlink_to(big)
        r = self.run_agent("claude", "-p", "hi")
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("skills", r.stderr)
        self.assertFalse(self.runs_dir().exists() and any(self.runs_dir().iterdir()))

    def test_state_staging_bound_counts_each_link(self):
        # Two links to one 3 GiB tree copy 6 GiB (final review, I1).
        self.agents_home()
        big = self.tmp / "bigdir"
        big.mkdir()
        with open(big / "f", "wb") as f:
            f.truncate(3 << 30)
        (self.tmp / ".claude/skills/a").symlink_to(big)
        (self.tmp / ".claude/skills/b").symlink_to(big)
        r = self.run_agent("claude", "-p", "hi")
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("over 4096 MiB", r.stderr)

    def test_opencode_fresh_host(self):
        # opencode never run here: still a state disk, so the guest's home is
        # the user's and opencode can make its directories (final review, I2).
        self.agents_home()
        import shutil
        for rel in (".config/opencode", ".cache/opencode", ".local/state/opencode", ".local/share/opencode"):
            shutil.rmtree(self.tmp / rel)
        r = self.run_agent("opencode", "run", "hi")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue(self.config()["state_dir"], "no state disk")
        self.assertTrue(self.staged().is_dir())

    def test_dangling_symlink_skipped(self):
        # A link that leads nowhere costs nothing under podman's ro bind; here
        # it is left out with a warning, not a refusal (final review, M5).
        self.agents_home()
        (self.tmp / ".claude/plugins").mkdir()
        (self.tmp / ".claude/plugins/keep").write_text("k")
        (self.tmp / ".claude/plugins/gone").symlink_to(self.tmp / "nowhere")
        r = self.run_agent("claude", "-p", "hi")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("lead nowhere", r.stderr)
        self.assertEqual((self.staged() / ".claude/plugins/keep").read_text(), "k")
        self.assertFalse(os.path.lexists(self.staged() / ".claude/plugins/gone"))

    def test_translator_refuses_unknown(self):
        r = self.run_agent("claude", "-p", "hi", env={"SANDBOX_VM_TEST_AUTH_EXTRA": "--mount=type=tmpfs"})
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("--mount=type=tmpfs", r.stderr)
        self.assertEqual([c for c in self.calls() if c[:1] == ["run"]], [])

    def test_state_archive(self):
        arch = self.tmp / "archive"
        r = self.run_agent("claude", "--isolated-state", "--inject-auth", "-p", "hi",
                           env={"HARNESS_SANDBOX_RUN_ARCHIVE": str(arch), "STUB_STATE": "1", "STUB_SYNCED": "1"})
        self.assertEqual(r.returncode, 0, r.stderr)
        # tar creates the file before it writes it: the archive is whole once
        # the reaper has removed the run dir.
        run_dir = Path(self.config()["run_dir"])
        self.assertTrue(self.wait_for(lambda: not run_dir.exists()), "run dir left")
        with tarfile.open(next(arch.glob("*/state.tar"))) as t:
            self.assertIn("./from-guest", t.getnames())
        r = self.run_agent("claude", "--isolated-state", "--inject-auth", "-p", "hi",
                           env={"HARNESS_SANDBOX_RUN_ARCHIVE": str(arch), "STUB_STATE": "1", "STUB_SYNCED": "1", "STUB_EXTRACT_RC": "1"})
        self.assertEqual(r.returncode, 0, r.stderr)
        run_dir = Path(self.config()["run_dir"])
        self.assertTrue(self.wait_for(lambda: not run_dir.exists()), "run dir left")
        kept = [d for d in arch.iterdir() if (d / "state.ext4").exists()]
        self.assertEqual(len(kept), 1, list(arch.rglob("*")))
        self.assertIn("state", (kept[0] / "run.txt").read_text())


if __name__ == "__main__":
    unittest.main()
