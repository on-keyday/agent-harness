"""Offline regressions for Codex bundle mounts and upstream-release validation."""

import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest import mock

import check_codex_release as check


def executable(path, body):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("#!/bin/sh\n" + body + "\n")
    path.chmod(0o755)
    return path


def fake_podman(tools, capture, output=None):
    """A podman that records its `run` argv in capture and answers `info` with a
    seccomp profile for the wrapper to derive from (written beside it)."""
    profile = tools / "seccomp.json"
    tools.mkdir(parents=True, exist_ok=True)
    profile.write_text(json.dumps({"defaultAction": "SCMP_ACT_ERRNO", "syscalls": [
        {"names": ["read", "clone", "clone3", "unshare"], "action": "SCMP_ACT_ALLOW", "args": []}]}))
    podman = tools / "podman"
    podman.write_text(f"#!{os.sys.executable}\nimport json,sys\n"
                      f"if sys.argv[1:2] == ['info']: print({str(profile)!r}); sys.exit(0)\n"
                      f"open({str(capture)!r},'w').write(json.dumps(sys.argv[1:]))\n"
                      + (f"print({output!r})\n" if output is not None else ""))
    podman.chmod(0o755)
    return podman


def metadata():
    name = "codex-package-x86_64-unknown-linux-musl.tar.gz"
    return {
        "tag_name": "rust-v0.164.0", "draft": False, "prerelease": False,
        "published_at": "2026-10-23T04:48:10Z",
        "html_url": "https://github.com/openai/codex/releases/tag/rust-v0.164.0",
        "assets": [{"name": name, "size": 10, "digest": "sha256:" + "0" * 64,
                    "browser_download_url": "https://github.com/openai/codex/releases/download/rust-v0.164.0/" + name}],
    }


class CodexReleaseTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.binary = executable(self.root / "release/bin/codex", "echo 'codex-cli 0.164.0'")
        executable(self.binary.with_name("codex-code-mode-host"), "echo 'Usage: codex-code-mode-host [OPTIONS]'")

    def test_missing_helper_is_not_a_successful_runtime_check(self):
        self.binary.with_name("codex-code-mode-host").unlink()
        with self.assertRaisesRegex(ValueError, "codex-code-mode-host is not beside"):
            check.inspect_bundle(self.binary)

    def test_version_and_all_siblings_are_reported(self):
        executable(self.binary.with_name("codex-future-helper"), "exit 0")
        report = check.inspect_bundle(self.binary)
        self.assertEqual(report["version"], "0.164.0")
        self.assertIn("codex-future-helper", report["executables"])

    def test_a_release_executable_the_shared_list_misses_is_reported(self):
        executable(self.binary.with_name("rg"), "exit 0")
        with self.assertRaisesRegex(ValueError, "does not carry these executables.*rg"):
            check.inspect_bundle(self.binary)

    def test_downloaded_bundle_can_be_inspected_without_host_execution(self):
        with mock.patch.object(check.subprocess, "run", side_effect=AssertionError("must not execute on host")):
            report = check.inspect_bundle(self.binary, run_version=False)
        self.assertIsNone(report["version"])
        self.assertIn("codex-code-mode-host", report["executables"])

    def test_wrapper_mounts_codex_and_its_helper_side_by_side_read_only(self):
        home, tools = self.root / "home", self.root / "tools"
        (home / ".local/bin").mkdir(parents=True)
        (home / ".local/bin/codex").symlink_to(self.binary)
        capture = self.root / "podman.json"
        executable(tools / "setsid", "exit 0")
        fake_podman(tools, capture)
        env = {"HOME": str(home), "PATH": str(tools) + os.pathsep + os.environ["PATH"], "TMPDIR": str(self.root)}
        subprocess.run(["bash", str(check.WRAPPER), "--sandbox-agent", "codex", "--omit-harness-cli", "--version"],
                       env=env, cwd=self.root, capture_output=True, check=True, timeout=10)
        args = json.loads(capture.read_text())
        for name in ("codex", "codex-code-mode-host"):
            self.assertIn(f"{self.binary.with_name(name)}:/opt/harness-codex-bin/{name}:ro", args)
        self.assertIn("SANDBOX_AGENT_BIN=/opt/harness-codex-bin/codex", args)
        self.assertFalse(any(arg.endswith(":/usr/local/bin/codex:ro") for arg in args))

    def test_launcher_exposes_the_selected_bundle_on_path(self):
        self.binary.write_text("#!/bin/sh\ncommand -v codex\n")
        env = {"PATH": os.environ["PATH"], "SANDBOX_AGENT_BIN": str(self.binary)}
        result = subprocess.run(["bash", str(check.WRAPPER.with_name("agent-launch.sh"))],
                                env=env, text=True, capture_output=True, check=True, timeout=10)
        self.assertEqual(result.stdout.strip(), str(self.binary))

    def test_every_agent_keeps_its_binary_mount_strategy(self):
        for agent in ("claude", "codex", "agy", "opencode", "pi", "bash"):
            with self.subTest(agent=agent):
                root = self.root / agent
                home, tools = root / "home", root / "tools"
                binary = executable(home / ".local/bin" / agent, "exit 0")
                if agent == "codex":
                    executable(binary.with_name("codex-code-mode-host"), "exit 0")
                pi_package = root / "pi-package"
                executable(pi_package / "dist/bundle/cli.js", "exit 0")
                executable(tools / "setsid", "exit 0")
                capture = root / "args.json"
                fake_podman(tools, capture)
                env = {"HOME": str(home), "PATH": str(tools) + os.pathsep + os.environ["PATH"], "TMPDIR": str(root),
                       "HARNESS_SANDBOX_PI_PKG": str(pi_package), "HARNESS_SANDBOX_OPENCODE_BIN": str(binary)}
                # pi's and claude's default auth (injection) needs a
                # credential; this test is about the binary, so it takes the
                # mount path.
                auth = ["--mount-auth"] if agent in ("pi", "claude") else []
                subprocess.run(["bash", str(check.WRAPPER), "--sandbox-agent", agent, "--omit-harness-cli", *auth, "--version"],
                               cwd=root, env=env, check=True, capture_output=True, timeout=10)
                args = json.loads(capture.read_text())
                self.assertIn("SANDBOX_AGENT=" + agent, args)
                if agent == "codex":
                    self.assertIn(str(binary) + ":/opt/harness-codex-bin/codex:ro", args)
                    self.assertNotIn(str(binary.parent) + ":/opt/harness-codex-bin:ro", args)
                elif agent == "pi":
                    self.assertIn(str(pi_package) + ":" + str(pi_package) + ":ro", args)
                elif agent != "bash":
                    self.assertIn(str(binary) + ":/usr/local/bin/" + agent + ":ro", args)
                else:
                    self.assertIn("SANDBOX_AGENT_BIN=/bin/bash", args)

    def test_wrapper_defaults_and_their_opt_outs(self):
        home, tools = self.root / "home", self.root / "tools"
        executable(home / ".local/bin/claude", "exit 0")
        (home / ".claude").mkdir()
        token_file = home / ".config/harness/sandbox-claude-token"
        token_file.parent.mkdir(parents=True)
        token_file.write_text("dedicated-token\n")
        executable(tools / "setsid", "exit 0")
        capture = self.root / "args.json"
        fake_podman(tools, capture)
        env = {"HOME": str(home), "PATH": str(tools) + os.pathsep + os.environ["PATH"],
               "TMPDIR": str(self.root), "HARNESS_TASK_ID": "t1"}

        # claude injects its credential by default, through a host relay this
        # test does not run (test_history_window covers that default); every
        # axis below is checked under mount auth unless it IS the auth axis.
        def run(*flags, agent="claude", auth=("--mount-auth",)):
            capture.unlink(missing_ok=True)
            result = subprocess.run(["bash", str(check.WRAPPER), "--sandbox-agent", agent, "--omit-harness-cli", *auth, *flags, "--version"],
                                    cwd=self.root, env=env, capture_output=True, text=True, timeout=10)
            return result, (json.loads(capture.read_text()) if capture.exists() else None)

        claude_mount = f"{home}/.claude:{home}/.claude"
        proxy_log_mount = os.path.realpath(self.root / "sandbox-proxy-t1.log") + ":/run/sandbox-proxy.log:ro"

        # No flags but the auth one: proxy firewall, proxy log in a host file,
        # and no token used just because a token file exists.
        _, args = run()
        self.assertIn("SANDBOX_FIREWALL_PROXY=1", args)
        self.assertIn(proxy_log_mount, args)
        self.assertIn(claude_mount, args)
        self.assertFalse(any(a.startswith("CLAUDE_CODE_OAUTH_TOKEN=") for a in args))
        # ...and user namespaces denied by a profile derived from podman's.
        self.assertIn("SANDBOX_USERNS=deny", args)
        seccomp = [a.removeprefix("seccomp=") for a in args if a.startswith("seccomp=")]
        self.assertEqual(len(seccomp), 1)
        derived = json.loads(Path(seccomp[0]).read_text())
        self.assertIn({"names": ["read"], "action": "SCMP_ACT_ALLOW", "args": []}, derived["syscalls"])
        self.assertTrue(any(r["names"] == ["clone3"] for r in derived["syscalls"]))

        _, args = run("--allow-userns")
        self.assertIn("SANDBOX_USERNS=allow", args)
        self.assertFalse(any(a.startswith("seccomp=") for a in args))

        _, args = run("--no-proxy-log")
        self.assertIn("SANDBOX_FIREWALL_PROXY=1", args)
        self.assertFalse([a for a in args if a.startswith("SANDBOX_PROXY_LOG=")])

        _, args = run("--firewall")
        self.assertIn("SANDBOX_FIREWALL=1", args)
        self.assertNotIn("SANDBOX_FIREWALL_PROXY=1", args)
        self.assertFalse([a for a in args if a.startswith("SANDBOX_PROXY_LOG=")])

        _, args = run("--no-firewall")
        self.assertNotIn("--user", args)
        self.assertFalse(any(a.startswith("SANDBOX_FIREWALL") for a in args))

        _, args = run("--token-auth", auth=())
        self.assertIn("CLAUDE_CODE_OAUTH_TOKEN=dedicated-token", args)
        self.assertNotIn(claude_mount, args)

        for flags, agent in [(("--no-firewall", "--firewall-proxy"), "claude"),
                             (("--no-firewall", "--firewall"), "claude"),
                             (("--no-proxy-log", "--proxy-log"), "claude"),
                             (("--token-auth", "--mount-auth"), "claude"),
                             (("--token-auth",), "codex")]:
            with self.subTest(flags=flags, agent=agent):
                result, args = run(*flags, agent=agent, auth=())
                self.assertEqual(result.returncode, 2, result.stderr)
                self.assertIsNone(args)

        token_file.write_text("")
        result, args = run("--token-auth", auth=())
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIsNone(args)

        # No profile file to derive from: refused, not started with podman's.
        (tools / "seccomp.json").unlink()
        result, args = run()
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIsNone(args)
        _, args = run("--allow-userns")
        self.assertIn("SANDBOX_USERNS=allow", args)

    def test_smoke_uses_real_wrapper_without_auth_mounts_or_network(self):
        tools = self.root / "host-tools"
        capture = self.root / "probe.json"
        fake_podman(tools, capture, 'codex-cli 0.164.0\nUsage: codex-code-mode-host\n{"storage": "ok"}')
        executable(tools / "setsid", "exit 0")
        with mock.patch.dict(os.environ, {"PATH": str(tools) + os.pathsep + os.environ["PATH"], "TMPDIR": str(self.root),
                                          "HARNESS_AUTH_TICKET": "must-not-forward"}):
            report = check.smoke_bundle(self.binary, "test-image", self.root / "probe")
        args = json.loads(capture.read_text())
        self.assertIn("--network=none", args)
        self.assertFalse(any(a.startswith("SANDBOX_FIREWALL") for a in args))
        for name in ("codex", "codex-code-mode-host"):
            self.assertIn(f"{self.binary.with_name(name)}:/opt/harness-codex-bin/{name}:ro", args)
        self.assertNotIn("HARNESS_AUTH_TICKET", args)
        self.assertFalse(any(":/" in arg and "/.codex" in arg for arg in args))
        self.assertIn("codex-code-mode-host", report)

    def fake_podman_smoke(self, output):
        tools = self.root / "host-tools"
        capture = self.root / "probe.json"
        fake_podman(tools, capture, output)
        executable(tools / "setsid", "exit 0")
        with mock.patch.dict(os.environ, {"PATH": str(tools) + os.pathsep + os.environ["PATH"], "TMPDIR": str(self.root)}):
            report = check.smoke_bundle(self.binary, "test-image", self.root / "probe")
        return report, json.loads(capture.read_text())

    def test_smoke_runs_storage_probe_for_codex(self):
        _, args = self.fake_podman_smoke('codex-cli 0.164.0\nUsage: codex-code-mode-host\n{"storage": "ok"}')
        script = args[args.index("-ec") + 1]
        self.assertIn('python3 "$HOME/codex_storage_probe.py" --codex "$SANDBOX_AGENT_BIN"', script)
        copied = self.root / "probe/home/codex_storage_probe.py"
        self.assertEqual(copied.read_text(), check.STORAGE_PROBE.read_text())
        # The probe sends the wrapper's own reindex request, so it needs the
        # module that defines it beside it.
        helper = self.root / "probe/home/history_window.py"
        self.assertEqual(helper.read_text(), check.STORAGE_PROBE.with_name("history_window.py").read_text())

    def test_smoke_fails_when_storage_probe_fails(self):
        with self.assertRaisesRegex(ValueError, "storage probe"):
            self.fake_podman_smoke('codex-cli 0.164.0\nUsage: codex-code-mode-host\n{"storage": "fail"}')

    def test_metadata_requires_the_bundle_and_a_digest(self):
        release = metadata()
        self.assertEqual(check.release_asset(release, "x86_64-unknown-linux-musl")["name"], release["assets"][0]["name"])
        release["assets"][0]["digest"] = None
        with self.assertRaisesRegex(ValueError, "SHA-256"):
            check.release_asset(release, "x86_64-unknown-linux-musl")
        release["assets"] = []
        with self.assertRaisesRegex(ValueError, "missing or ambiguous"):
            check.release_asset(release, "x86_64-unknown-linux-musl")

    def test_changed_download_host_is_rejected(self):
        release = metadata()
        release["assets"][0]["browser_download_url"] = "https://example.com/package.tar.gz"
        with self.assertRaisesRegex(ValueError, "unexpected upstream asset URL"):
            check.release_asset(release, "x86_64-unknown-linux-musl")

    def test_prerelease_is_not_reported_as_latest_stable(self):
        release = metadata()
        release["prerelease"] = True
        with mock.patch.object(check.urllib.request, "urlopen", return_value=io.BytesIO(json.dumps(release).encode())):
            with self.assertRaisesRegex(ValueError, "stable release"):
                check.fetch_release("latest")

    def test_download_is_verified_and_layout_changes_fail(self):
        for name, expected in [("package/bin/codex", None), ("new-layout/codex", "layout changed")]:
            with self.subTest(name=name):
                data = io.BytesIO()
                with tarfile.open(fileobj=data, mode="w:gz") as archive:
                    entry = tarfile.TarInfo(name)
                    entry.mode, entry.size = 0o755, 4
                    archive.addfile(entry, io.BytesIO(b"test"))
                content = data.getvalue()
                asset = {"browser_download_url": "https://github.com/openai/codex/test", "size": len(content),
                         "digest": "sha256:" + hashlib.sha256(content).hexdigest()}
                target = self.root / ("valid" if expected is None else "changed")
                target.mkdir()
                with mock.patch.object(check.urllib.request, "urlopen", return_value=io.BytesIO(content)):
                    if expected:
                        with self.assertRaisesRegex(ValueError, expected):
                            check.unpack_release(asset, target)
                    else:
                        self.assertTrue(check.unpack_release(asset, target).is_file())
                asset["digest"] = "sha256:" + "0" * 64
                with mock.patch.object(check.urllib.request, "urlopen", return_value=io.BytesIO(content)):
                    with self.assertRaisesRegex(ValueError, "SHA-256 mismatch"):
                        check.unpack_release(asset, target)


if __name__ == "__main__":
    unittest.main()
