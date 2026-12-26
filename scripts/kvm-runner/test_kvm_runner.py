"""Offline checks for kvm-runner.py's domain definitions (no libvirt needed)."""
import importlib.util
import io
import json
import subprocess
from contextlib import redirect_stdout
import sys
import unittest
from pathlib import Path
from unittest import mock

HERE = Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location("kvm_runner", HERE / "kvm-runner.py")
kvm = importlib.util.module_from_spec(_spec)
sys.modules["kvm_runner"] = kvm
_spec.loader.exec_module(kvm)


def remote_words(shell):
    """The words of what a command sent to HOST runs after the helper prelude. It is
    `exec sh -c '<script>'`, so HOST's login shell only has to parse one quoted word."""
    import shlex
    outer = shlex.split(shell)
    assert outer[:3] == ["exec", "sh", "-c"] and len(outer) == 4, outer
    assert outer[3].startswith(kvm.ship_prelude()), outer[3]
    return shlex.split(outer[3][len(kvm.ship_prelude()):])


class MemoryBackingTest(unittest.TestCase):
    # virtiofs needs access mode=shared; without source type=memfd libvirt backs
    # the guest's RAM with a file under ~/.config/libvirt/qemu/ram, and every
    # page the guest dirties is written back to disk (a guest wrote 66 TB in
    # 4.5 days that way). Both ways this script defines a domain must say memfd.

    def test_virt_install_args_ask_for_memfd(self):
        self.assertEqual(kvm.MEMORY_BACKING_ARGS,
                         ["--memorybacking", "source.type=memfd,access.mode=shared"])

    def test_attach_adds_memfd_backing_when_none(self):
        xml = "<domain>\n  <currentMemory unit='KiB'>1</currentMemory>\n</domain>\n"
        out = kvm.with_memfd_backing(xml)
        self.assertIn("<source type='memfd'/>", out)
        self.assertIn("<access mode='shared'/>", out)

    def test_attach_adds_memfd_to_a_shared_backing_without_source(self):
        xml = ("<domain>\n  <currentMemory unit='KiB'>1</currentMemory>\n"
               "  <memoryBacking>\n    <access mode='shared'/>\n  </memoryBacking>\n</domain>\n")
        out = kvm.with_memfd_backing(xml)
        self.assertEqual(out.count("<source type='memfd'/>"), 1)
        self.assertEqual(out.count("<memoryBacking>"), 1)

    def test_attach_leaves_an_explicit_source_alone(self):
        xml = ("<domain>\n  <memoryBacking>\n    <source type='memfd'/>\n"
               "    <access mode='shared'/>\n  </memoryBacking>\n</domain>\n")
        self.assertEqual(kvm.with_memfd_backing(xml), xml)


class AgentSudoTest(unittest.TestCase):
    # The guest's agent user may sudo without a password by default (eBPF work needs
    # root). `up --no-agent-sudo` moves that to a second account that only the host
    # script can log in to; the agent's own user must then hold no sudo at all.

    class Args:
        name = "g"
        packages = "git"
        no_agent_sudo = False

    PUB = "ssh-ed25519 AAAA test"

    def users(self, no_agent_sudo):
        a = self.Args()
        a.no_agent_sudo = no_agent_sudo
        return kvm.cloud_init_users(a, self.PUB)

    def test_default_keeps_the_agent_user_sudo_and_adds_no_second_account(self):
        u = self.users(False)
        self.assertEqual(u, f"""  - name: {kvm.GUEST_USER}
    uid: 1000
    groups: [wheel]
    sudo: ["ALL=(ALL) NOPASSWD:ALL"]
    shell: /bin/bash
    ssh_authorized_keys:
      - {self.PUB}""")
        self.assertNotIn(kvm.GUEST_ADMIN, u)

    def test_no_agent_sudo_takes_sudo_and_wheel_off_the_agent_user_only(self):
        u = self.users(True)
        agent, admin = u.split(f"  - name: {kvm.GUEST_ADMIN}")
        self.assertIn(f"name: {kvm.GUEST_USER}", agent)
        self.assertNotIn("sudo", agent)
        self.assertNotIn("wheel", agent)
        self.assertIn("NOPASSWD:ALL", admin)
        self.assertIn(self.PUB, admin)

    def test_user_data_carries_the_users_block(self):
        a = self.Args()
        a.no_agent_sudo = True
        a.timezone = "UTC"  # explicit: the default reads the host, which a test must not
        ud = kvm.cloud_init_user_data(a, self.PUB)
        self.assertTrue(ud.startswith("#cloud-config\nhostname: g\nfqdn: g\ntimezone: UTC\nusers:\n"))
        self.assertIn(f"name: {kvm.GUEST_ADMIN}", ud)

    def test_admin_user_follows_the_marker_and_defaults_to_the_agent_user(self):
        import tempfile
        a = self.Args()
        old = kvm.VM_DIR
        with tempfile.TemporaryDirectory() as d:
            kvm.VM_DIR = Path(d)
            try:
                self.assertEqual(kvm.admin_user(a), kvm.GUEST_USER)
                (Path(d) / "g").mkdir()
                (Path(d) / "g" / kvm.ADMIN_MARKER).write_text(kvm.GUEST_ADMIN + "\n")
                self.assertEqual(kvm.admin_user(a), kvm.GUEST_ADMIN)
            finally:
                kvm.VM_DIR = old

    def test_ssh_argv_names_the_requested_user(self):
        class A(self.Args):
            ssh_key = "~/k"
            port = 2222
        self.assertTrue(kvm.ssh_argv(A())[-1].startswith(f"{kvm.GUEST_USER}@"))
        self.assertTrue(kvm.ssh_argv(A(), user=kvm.GUEST_ADMIN)[-1].startswith(f"{kvm.GUEST_ADMIN}@"))


class ShareTagTest(unittest.TestCase):
    # qemu refuses a virtiofs tag over 36 bytes. The tag used to be the share's
    # absolute path, so a repo two directories below the home was refused at boot.

    def test_a_path_that_fits_is_its_own_tag(self):
        self.assertEqual(kvm.share_tag("/home/u/workspace/repo"), "/home/u/workspace/repo")

    def test_a_long_path_gets_a_short_stable_tag(self):
        long = "/home/user/workspace/some-group/some-long-repository-name"
        t = kvm.share_tag(long)
        self.assertLessEqual(len(t.encode()), kvm.VIRTIOFS_TAG_MAX)
        self.assertEqual(t, kvm.share_tag(long))
        self.assertNotEqual(t, kvm.share_tag(long + "x"))

    def test_the_boundary_is_36_bytes(self):
        at = "/" + "a" * 35
        over = "/" + "a" * 36
        self.assertEqual(len(at.encode()), 36)
        self.assertEqual(kvm.share_tag(at), at)
        self.assertNotEqual(kvm.share_tag(over), over)


class MultiAgentTest(unittest.TestCase):
    # One runner carries several agents, as a host runner does (--agents claude,bash):
    # the first is the default profile, the rest ride in --agent-profiles. The paths a
    # host preset carries must become the guest's for every one of them, not only the
    # default, or the extra profile launches a binary that is not there.

    class A:
        agent = "claude,bash"
        slot = ""

    def flags(self, agent):
        a = self.A()
        a.agent = agent
        out = kvm.runner_flags(a)
        return dict(zip(out[::2], out[1::2]))

    def test_the_default_agent_is_rewritten_to_the_guest_binary(self):
        f = self.flags("claude,bash")
        self.assertEqual(f["--agent-bin"], f"{kvm.GUEST_BIN}/claude")

    def test_an_extra_unbridged_agent_keeps_its_bare_name(self):
        import json
        profiles = json.loads(self.flags("claude,bash")["--agent-profiles"])
        self.assertEqual([p["name"] for p in profiles], ["bash"])
        self.assertEqual(profiles[0]["bin"], "bash")

    def test_an_extra_bridged_agent_is_rewritten_too(self):
        import json
        profiles = json.loads(self.flags("bash,claude")["--agent-profiles"])
        self.assertEqual(profiles[0]["name"], "claude")
        self.assertEqual(profiles[0]["bin"], f"{kvm.GUEST_BIN}/claude")
        self.assertEqual(profiles[0]["streamAdapter"], f"{kvm.GUEST_BIN}/harness-stream-adapter")

    def test_a_sandbox_profile_runs_the_wrapper_sandbox_put_in_the_guest(self):
        # The preset's bin is the wrapper in THIS checkout; in the guest the wrapper is the
        # copy `sandbox` shipped to GUEST_KIT. Left as is, the slot advertised a profile whose
        # bin does not exist in the guest.
        import json
        profiles = json.loads(self.flags("bash,sandbox-claude")["--agent-profiles"])
        self.assertEqual(profiles[0]["name"], "sandbox-claude")
        self.assertEqual(profiles[0]["bin"], f"{kvm.GUEST_KIT}/scripts/sandbox/claude-in-podman.sh")
        self.assertEqual(profiles[0]["streamAdapter"], f"{kvm.GUEST_BIN}/harness-stream-adapter")
        self.assertEqual(profiles[0]["agentArgs"], ["--permission-mode", "auto"])
        # Where `exec` enters the task's container: the guest's copy too, and the
        # declaration that keeps exec_run off the guest's host travels with it.
        self.assertIs(profiles[0]["isolated"], True)
        self.assertEqual(profiles[0]["execEntry"], [f"{kvm.GUEST_KIT}/scripts/sandbox/exec-in-podman.sh", "--"])
        # The way in for a forward: the guest's script, then the CONTAINER's binary.
        self.assertEqual(profiles[0]["forwardEntry"], [f"{kvm.GUEST_KIT}/scripts/sandbox/exec-in-podman.sh", "--",
                                                       "/usr/local/bin/sandbox-connect-proxy", "forward-stdio"])

    def test_a_sandbox_default_runs_the_wrapper_sandbox_put_in_the_guest(self):
        f = self.flags("sandbox-claude,bash")
        self.assertEqual(f["--agent-bin"], f"{kvm.GUEST_KIT}/scripts/sandbox/claude-in-podman.sh")
        self.assertEqual(f["--transcript-helper"], f"{kvm.GUEST_BIN}/harness-transcript")
        self.assertEqual(f["--agent-isolated"], "true")
        self.assertEqual(f["--agent-exec-entry"], f"{kvm.GUEST_KIT}/scripts/sandbox/exec-in-podman.sh --")
        self.assertEqual(f["--agent-forward-entry"], f"{kvm.GUEST_KIT}/scripts/sandbox/exec-in-podman.sh -- "
                                                     "/usr/local/bin/sandbox-connect-proxy forward-stdio")

    def test_an_unsandboxed_default_declares_no_isolation(self):
        f = self.flags("claude,bash")
        self.assertNotIn("--agent-isolated", f)
        self.assertNotIn("--agent-exec-entry", f)
        self.assertNotIn("--agent-forward-entry", f)

    def test_one_agent_has_no_profiles_flag(self):
        self.assertNotIn("--agent-profiles", self.flags("claude"))

    def test_the_slot_label_names_every_agent_unless_given(self):
        a = self.A()
        self.assertEqual(kvm.slot_label(a), "claude-bash")
        a.slot = "lab"
        self.assertEqual(kvm.slot_label(a), "lab")

    def test_a_set_keyword_is_refused(self):
        a = self.A()
        a.agent = "all"
        with self.assertRaises(SystemExit):
            kvm.agent_names(a)

    def test_harness_agent_runs_from_the_kit(self):
        # Its loop and the wrapper that starts its container are both the kit's, as
        # an extra profile and as the default one; claude's adapter stays provision's.
        kit_bin = f"{kvm.GUEST_KIT}/bin/harness-agent"
        wrapper = f"{kvm.GUEST_KIT}/scripts/sandbox/harness-agent-in-podman.sh"
        a = self.A()
        a.agent = "claude,harness-agent"
        flags = kvm.runner_flags(a)
        got = dict(zip(flags[::2], flags[1::2]))
        self.assertEqual(got["--agent-stream-adapter"], f"{kvm.GUEST_BIN}/harness-stream-adapter")
        (p,) = json.loads(got["--agent-profiles"])
        self.assertEqual((p["bin"], p["streamAdapter"]), (wrapper, kit_bin))
        self.assertTrue(p["streamOnly"])
        self.assertNotIn(str(kvm._ROOT), got["--agent-profiles"])
        a.agent = "harness-agent"
        flags = kvm.runner_flags(a)
        got = dict(zip(flags[::2], flags[1::2]))
        self.assertEqual((got["--agent-bin"], got["--agent-stream-adapter"]), (wrapper, kit_bin))
        self.assertTrue(kvm.runs_in_kit("harness-agent"))
        self.assertFalse(kvm.runs_in_kit("claude"))


class TimezoneTest(unittest.TestCase):
    # The guest image is UTC; a guest on a non-UTC host showed every time nine hours off.
    # cloud-init's `timezone:` fixes that at creation, taken from the host unless given.

    class A:
        name = "g"
        packages = "git"
        no_agent_sudo = False
        timezone = ""

    def user_data(self, tz, host):
        a = self.A()
        a.timezone = tz
        old = kvm.host_timezone
        kvm.host_timezone = lambda: host
        try:
            return kvm.cloud_init_user_data(a, "ssh-ed25519 AAAA t")
        finally:
            kvm.host_timezone = old

    def test_the_host_zone_is_used_when_none_is_given(self):
        ud = self.user_data("", "Europe/Paris")
        self.assertIn("\ntimezone: Europe/Paris\nusers:\n", ud)

    def test_an_explicit_zone_wins_over_the_host_s(self):
        ud = self.user_data("UTC", "Europe/Paris")
        self.assertIn("\ntimezone: UTC\n", ud)
        self.assertNotIn("Europe/Paris", ud)

    def test_no_readable_host_zone_leaves_the_image_default(self):
        ud = self.user_data("", "")
        self.assertNotIn("timezone:", ud)
        self.assertIn("\nfqdn: g\nusers:\n", ud)

    def test_a_name_that_is_not_a_zone_is_refused(self):
        with self.assertRaises(SystemExit):
            self.user_data("UTC\nruncmd: x", "")

    def test_host_timezone_accepts_only_olson_shaped_names(self):
        self.assertTrue(kvm._TZ_NAME.match("America/Argentina/Buenos_Aires"))
        self.assertTrue(kvm._TZ_NAME.match("Etc/GMT+9"))
        self.assertFalse(kvm._TZ_NAME.match("a b"))
        self.assertFalse(kvm._TZ_NAME.match("../etc/passwd"))


class GuestPathTest(unittest.TestCase):
    # provision installs harness-cli and the agents in GUEST_BIN; no login shell of the
    # guest image has it on PATH, and the runner passes its own environment to agents.

    def test_the_launch_script_puts_the_guest_bin_first_on_path(self):
        line = kvm.guest_path_export()
        self.assertEqual(line, f'export PATH="{kvm.GUEST_BIN}:$PATH"\n')
        self.assertTrue(line.startswith("export PATH="))

    def test_it_is_a_single_shell_line(self):
        self.assertEqual(kvm.guest_path_export().count("\n"), 1)


class SlotUnitTest(unittest.TestCase):
    # A slot runs under a user unit, not setsid nohup: a nohup'd slot lives in the
    # ssh login's scope, so nothing brings it back after the guest reboots, and
    # one guest was started that way while another had a unit written by hand.
    # Every slot is now started the one way, so restarting a slot after an update
    # is `systemctl --user restart` on every guest.
    BASE = "/home/u/.run/agent-runner-bash"

    def test_the_unit_runs_the_launch_file_restarts_on_failure_and_logs_where_status_reads(self):
        text = kvm.slot_unit_text(self.BASE, "bash")
        self.assertIn(f"ExecStart={self.BASE}.launch\n", text)
        self.assertIn("Restart=on-failure\n", text)
        self.assertIn(f"StandardOutput=append:{self.BASE}.log\n", text)
        self.assertIn(f"StandardError=append:{self.BASE}.log\n", text)
        self.assertIn("WantedBy=default.target\n", text)

    def test_the_unit_is_named_after_the_slot(self):
        args = type("A", (), {"slot": "bash", "agent": "bash"})()
        self.assertEqual(kvm.slot_unit_name(args), "agent-runner-bash.service")

    def test_the_launch_file_records_its_own_pid_before_it_becomes_the_runner(self):
        text = kvm.launch_text("export TERM=x\n", self.BASE, ["/b/agent-runner", "--x"])
        pid = text.index(f"echo $$ > {self.BASE}.pid")
        self.assertLess(pid, text.index("exec /b/agent-runner --x"))

    def test_up_starts_the_unit_and_never_nohup(self):
        script = kvm.runner_up_script(self.BASE, "bash", "/r.json", "{}\n", "LAUNCH\n",
                                      "agent-runner-bash.service", "UNIT\n", rewrite_roots=False)
        self.assertNotIn("nohup", script)
        self.assertIn("systemctl --user daemon-reload", script)
        self.assertIn("systemctl --user enable agent-runner-bash.service", script)
        self.assertIn("systemctl --user start agent-runner-bash.service", script)

    def guard(self, slot_pids, running):
        """Run the foreign-runner guard in bash: slot_pids are the pids recorded in
        slot pid files, running what pgrep reports."""
        import os, subprocess, tempfile
        with tempfile.TemporaryDirectory() as d:
            run = Path(d) / "run"
            run.mkdir()
            for i, pid in enumerate(slot_pids):
                (run / f"agent-runner-s{i}.pid").write_text(f"{pid}\n")
            fake = Path(d) / "bin"
            fake.mkdir()
            (fake / "pgrep").write_text("#!/bin/sh\n" + "".join(f"echo {p}\n" for p in running)
                                        + ("exit 0\n" if running else "exit 1\n"))
            (fake / "pgrep").chmod(0o755)
            env = dict(os.environ, PATH=f"{fake}:{os.environ['PATH']}")
            return subprocess.run(["bash", "-c", kvm.foreign_runner_guard(str(run))],
                                  env=env, capture_output=True, text=True)

    def test_up_refuses_a_runner_no_slot_started(self):
        # A runner started some other way (a hand-made unit) would otherwise run
        # next to this one under the same key.
        r = self.guard([111], [111, 222])
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn("222", r.stdout)
        self.assertNotIn("111", r.stdout)

    def test_up_lets_a_second_slot_start_beside_a_slot_s_runner(self):
        # Several slots in one guest are a supported shape (README "A second slot").
        self.assertEqual(self.guard([111], [111]).returncode, 0)
        self.assertEqual(self.guard([], []).returncode, 0)

    def test_up_checks_for_a_foreign_runner_before_it_starts_the_unit(self):
        script = kvm.runner_up_script(self.BASE, "bash", "/r.json", "{}\n", "LAUNCH\n",
                                      "agent-runner-bash.service", "UNIT\n", rewrite_roots=False)
        self.assertLess(script.index(kvm.foreign_runner_guard(kvm.GUEST_RUN)),
                        script.index("systemctl --user start"))

    def test_linger_is_turned_on_for_the_agent_user_with_sudo(self):
        # Run by the account that may sudo (admin_sh): on a guest made with
        # --no-agent-sudo the agent user cannot turn it on (measured on one).
        script = kvm.linger_script("labkf")
        self.assertIn("sudo -n loginctl enable-linger labkf", script)
        self.assertIn("loginctl show-user labkf -p Linger", script)

    def test_cmd_runner_up_turns_linger_on_as_the_admin(self):
        import inspect
        src = inspect.getsource(kvm.cmd_runner_up)
        self.assertIn("admin_sh(args, linger_script(GUEST_USER)", src)

    def test_down_disables_the_unit_before_it_stops_the_slot(self):
        script = kvm.runner_down_script(self.BASE, "bash", "agent-runner-bash.service")
        self.assertLess(script.index("systemctl --user disable agent-runner-bash.service"),
                        script.index(f"touch {self.BASE}.shutdown"))


class RunnerUpdateTest(unittest.TestCase):
    # `runner update` = provision, then restart the slot's unit: the one argv a
    # roots file's update entry runs for a guest (runner update, docs/operations.md).

    def test_it_ships_what_sandbox_ships(self):
        # provision's files and the sandbox kit: update sends the kit again to a
        # slot with a sandbox-* profile (which only the guest knows), so a launch
        # naming a new script never points at a kit that lacks it.
        ns = type("A", (), {"cmd": "runner", "rcmd": "update"})()
        self.assertEqual(kvm.ship_cmd(ns), "sandbox")
        self.assertEqual(kvm.ship_cmd(type("A", (), {"cmd": "runner", "rcmd": "up"})()), "runner")
        self.assertEqual(kvm.ship_cmd(type("A", (), {"cmd": "sandbox"})()), "sandbox")

    def test_the_restart_refuses_a_slot_with_no_unit_and_checks_it_came_back(self):
        script = kvm.runner_restart_script("agent-runner-bash.service")
        self.assertIn("systemctl --user cat agent-runner-bash.service", script)
        self.assertLess(script.index("systemctl --user cat"), script.index("systemctl --user restart agent-runner-bash.service"))
        self.assertIn("systemctl --user is-active", script)
        self.assertTrue(script.startswith("set -e"))


class RootsFileTest(unittest.TestCase):
    # A runner started with --roots / --max-tasks cannot change them without a restart,
    # which ends its tasks. The roots file is reread while it runs (docs/operations.md),
    # so the slot is started from one.

    def test_the_file_carries_the_roots_and_the_concurrency(self):
        import json
        d = json.loads(kvm.roots_file_text("/a/one,/a/two", 4, False))
        self.assertEqual(d, {"max_tasks": 4, "roots": [{"path": "/a/one"}, {"path": "/a/two"}]})

    def test_a_no_worktree_slot_marks_every_root(self):
        import json
        d = json.loads(kvm.roots_file_text("/a/one", 1, True))
        self.assertEqual(d["roots"], [{"path": "/a/one", "worktree": False}])

    def test_blank_entries_are_dropped(self):
        import json
        d = json.loads(kvm.roots_file_text(" /a/one, ,/a/two,", 1, False))
        self.assertEqual([r["path"] for r in d["roots"]], ["/a/one", "/a/two"])

    def test_the_text_is_one_json_document_ending_in_a_newline(self):
        import json
        t = kvm.roots_file_text("/a/one", 2, False)
        self.assertTrue(t.endswith("}\n"))
        json.loads(t)

    def test_the_file_is_per_slot_under_the_guest_config_dir(self):
        class A:
            agent = "claude,bash"
            slot = ""
        self.assertEqual(kvm.slot_roots_file(A()),
                         f"{kvm.GUEST_HOME}/.config/harness/roots/claude-bash.json")


class LanBlockTest(unittest.TestCase):
    # `up --block-lan`: the guest, which shares its host's LAN through passt, may not open
    # NEW connections into private ranges. Replies to what came in (the ssh forward, a
    # server that dials the runner) are established and pass. The rules are text built here
    # and written into the guest, so every piece of that text is checked as text.

    GW = "198.51.100.1"

    def rules(self, resolvers=(), allow=()):
        return kvm.lan_block_ruleset(self.GW, list(resolvers), list(allow))

    def lines(self, text):
        return [l.strip() for l in text.splitlines()]

    def test_every_private_range_is_dropped(self):
        t = self.rules()
        drops = [l for l in self.lines(t) if l.endswith("drop")]
        for rng in kvm.PRIVATE_V4 + kvm.PRIVATE_V6:
            self.assertTrue(any(rng in l for l in drops), f"{rng} has no drop line")

    def test_established_and_dhcp_precede_the_drops(self):
        ls = self.lines(self.rules())
        first_drop = next(i for i, l in enumerate(ls) if l.endswith("drop"))
        self.assertLess(ls.index("ct state established,related accept"), first_drop)
        dhcp = [i for i, l in enumerate(ls) if "udp dport 67 accept" in l]
        self.assertTrue(dhcp and dhcp[0] < first_drop)

    def test_dhcp_rule_names_the_given_gateway_and_only_it(self):
        ls = self.lines(self.rules())
        dhcp = [l for l in ls if "dport 67" in l]
        self.assertEqual(dhcp, [f"ip daddr {self.GW} udp dport 67 accept"])
        # the only other thing said about the gateway is to drop the rest of it
        self.assertEqual([l for l in ls if self.GW in l and "dport 67" not in l],
                         [f"ip daddr {self.GW} drop"])

    def test_a_private_resolver_gets_port_53_both_protocols_and_a_public_one_none(self):
        t = self.rules(resolvers=["192.0.2.53", "1.1.1.1", "127.0.0.53"])
        ls = self.lines(t)
        # 192.0.2.53 is a documentation address, outside every dropped range: no rule.
        self.assertFalse(any("192.0.2.53" in l for l in ls))
        t = self.rules(resolvers=["10.9.9.9", "1.1.1.1", "127.0.0.53"])
        ls = self.lines(t)
        self.assertIn("ip daddr 10.9.9.9 udp dport 53 accept", ls)
        self.assertIn("ip daddr 10.9.9.9 tcp dport 53 accept", ls)
        self.assertFalse(any("1.1.1.1" in l or "127.0.0.53" in l for l in ls))

    def test_an_ipv6_private_resolver_is_accepted_in_the_v6_form(self):
        ls = self.lines(self.rules(resolvers=["fd00::53"]))
        self.assertIn("ip6 daddr fd00::53 udp dport 53 accept", ls)
        self.assertIn("ip6 daddr fd00::53 tcp dport 53 accept", ls)

    def test_allow_entries_precede_the_drops(self):
        ls = self.lines(self.rules(allow=["10.1.2.3/32", "fd00::/64"]))
        first_drop = next(i for i, l in enumerate(ls) if l.endswith("drop"))
        self.assertLess(ls.index("ip daddr 10.1.2.3/32 accept"), first_drop)
        self.assertLess(ls.index("ip6 daddr fd00::/64 accept"), first_drop)

    def test_the_table_is_replaced_not_the_whole_ruleset(self):
        t = self.rules()
        self.assertNotIn("flush ruleset", t)
        self.assertIn("delete table inet lanblock", t)

    def test_a_gateway_that_is_not_an_address_is_refused(self):
        with self.assertRaises(SystemExit):
            kvm.lan_block_ruleset("1.2.3.4; flush ruleset", [], [])

    def test_parse_lan_allow_normalises_and_drops_blanks(self):
        self.assertEqual(kvm.parse_lan_allow("10.1.2.3, ,fd00::/64,"), ["10.1.2.3/32", "fd00::/64"])
        self.assertEqual(kvm.parse_lan_allow(""), [])

    def test_parse_lan_allow_refuses_anything_that_is_not_an_address(self):
        for bad in ("1.2.3.4; flush ruleset", "a b", "1.2.3.4\nflush ruleset", "example.com", "1.2.3"):
            with self.subTest(bad=bad), self.assertRaises(SystemExit):
                kvm.parse_lan_allow(bad)

    def test_cloud_init_installs_nftables_only_with_the_flag(self):
        class A:
            name = "g"
            packages = "git"
            no_agent_sudo = False
            block_lan = False
            timezone = "UTC"
        self.assertNotIn("nftables", kvm.cloud_init_user_data(A(), "ssh-ed25519 AAAA t"))
        a = A()
        a.block_lan = True
        self.assertIn("  - nftables", kvm.cloud_init_user_data(a, "ssh-ed25519 AAAA t"))

    def test_lan_allow_needs_block_lan(self):
        class A:
            block_lan = False
            lan_allow = "10.1.2.3"
        with self.assertRaises(SystemExit):
            kvm.block_lan_allow(A())
        A.block_lan = True
        self.assertEqual(kvm.block_lan_allow(A()), ["10.1.2.3/32"])

    # apply_block_lan reads the gateway and resolvers in the guest, so it talks to the
    # guest through admin_sh; the guest is faked here.

    class Args:
        name = "g"
        block_lan = True
        lan_allow = ""

    def fake_admin(self, probe_rc, probe_out, loaded=True):
        import subprocess
        calls = []

        def admin_sh(args, script, *, capture=False, check=True):
            calls.append(script)
            if len(calls) == 1:
                return subprocess.CompletedProcess([], probe_rc, stdout=probe_out)
            if len(calls) >= 3 and loaded:
                return subprocess.CompletedProcess([], 0, stdout="KVMR|LOADED\n")
            return subprocess.CompletedProcess([], 0, stdout="")
        return calls, admin_sh

    def test_apply_checks_syntax_before_enabling(self):
        calls, fake = self.fake_admin(0, "noise\nKVMR|GW=198.51.100.1\nKVMR|DNS=10.9.9.9 127.0.0.53\n")
        old = kvm.admin_sh
        kvm.admin_sh = fake
        try:
            kvm.apply_block_lan(self.Args())
        finally:
            kvm.admin_sh = old
        self.assertEqual(len(calls), 3, "probe, install, then a check that the rules loaded")
        apply_script = calls[1]
        self.assertLess(apply_script.index("nft -c -f"), apply_script.index("systemctl enable"))
        self.assertIn("ip daddr 198.51.100.1 udp dport 67 accept", apply_script)
        self.assertIn("ip daddr 10.9.9.9 udp dport 53 accept", apply_script)

    def test_apply_never_loads_the_rules_inside_the_session_that_writes_them(self):
        # Seen live: rules loaded by the ssh session that is running them cut that very
        # session off (it started before connection tracking did, so its replies read as
        # new connections to a private range). The load is deferred to a timer, after the
        # session has ended, and a fresh connection checks it.
        calls, fake = self.fake_admin(0, "KVMR|GW=198.51.100.1\nKVMR|DNS=\n")
        old = kvm.admin_sh
        kvm.admin_sh = fake
        try:
            kvm.apply_block_lan(self.Args())
        finally:
            kvm.admin_sh = old
        script = calls[1]
        self.assertIn("systemd-run", script)
        self.assertIn("--on-active", script)
        self.assertNotIn("sudo nft -f", script)
        self.assertNotIn("enable --now", script)

    def test_parse_lan_allow_refuses_an_ipv6_scope_id(self):
        # python's ipaddress keeps any text after % as a scope id, so these used to
        # come back as strings that carry a second nft statement.
        for bad in ("fe80::1%x; flush ruleset", "::1%z\nflush ruleset", "fe80::1%eth0"):
            with self.subTest(bad=bad), self.assertRaises(SystemExit):
                kvm.parse_lan_allow(bad)

    def test_a_public_gateway_is_dropped_after_what_the_guest_needs_from_it(self):
        ls = self.lines(kvm.lan_block_ruleset("203.0.113.1", [], []))
        dhcp = ls.index("ip daddr 203.0.113.1 udp dport 67 accept")
        gwdrop = ls.index("ip daddr 203.0.113.1 drop")
        self.assertLess(dhcp, gwdrop)
        self.assertLess(gwdrop, next(i for i, l in enumerate(ls) if l.endswith("counter drop")))

    def test_dns_to_a_public_gateway_that_is_the_resolver_still_works(self):
        ls = self.lines(kvm.lan_block_ruleset("203.0.113.1", ["203.0.113.1"], []))
        self.assertIn("ip daddr 203.0.113.1 udp dport 53 accept", ls)
        self.assertIn("ip daddr 203.0.113.1 tcp dport 53 accept", ls)
        self.assertLess(ls.index("ip daddr 203.0.113.1 tcp dport 53 accept"),
                        ls.index("ip daddr 203.0.113.1 drop"))

    def run_apply(self, loaded=True):
        calls, fake = self.fake_admin(0, "KVMR|GW=198.51.100.1\nKVMR|DNS=\n", loaded=loaded)
        old = kvm.admin_sh
        old_sleep = kvm.time.sleep
        kvm.admin_sh, kvm.time.sleep = fake, lambda s: None
        try:
            kvm.apply_block_lan(self.Args())
        finally:
            kvm.admin_sh, kvm.time.sleep = old, old_sleep
        return calls

    def test_the_rules_are_staged_in_a_root_owned_place_not_in_tmp(self):
        # The agent's own user is the one this guards against and can write /tmp: a file
        # there could be swapped between the syntax check and the install.
        script = self.run_apply()[1]
        self.assertNotIn("/tmp/", script)
        self.assertIn("/etc/nftables.conf.new", script)
        self.assertLess(script.index("nft -c -f /etc/nftables.conf.new"),
                        script.index("mv -f /etc/nftables.conf.new /etc/nftables.conf"))

    def test_the_timer_is_precise_and_replaces_an_earlier_one(self):
        script = self.run_apply()[1]
        self.assertIn("AccuracySec=100ms", script)
        self.assertIn("systemctl stop kvmr-lanblock.timer kvmr-lanblock.service", script)

    def test_the_transient_unit_loads_only_our_table_and_leaves_a_marker(self):
        # `systemctl restart nftables` would run the unit's ExecStop (flush ruleset) and
        # take other software's rules with ours; nft -f replaces our own table only.
        script = self.run_apply()[1]
        self.assertIn("nft -f /etc/nftables.conf", script)
        self.assertNotIn("restart nftables", script)
        self.assertIn("touch /run/kvmr-lanblock-", script)

    def test_loaded_means_this_runs_marker_exists_not_that_a_table_exists(self):
        # A table left by an earlier run must not read as "loaded" before the timer fires.
        import re
        calls = self.run_apply()
        marker = re.search(r"touch (/run/kvmr-lanblock-[0-9a-f]+)", calls[1]).group(1)
        self.assertIn(marker, calls[2])
        self.assertIn("-e " + marker, calls[2])

    def test_a_guest_without_nft_gets_it_installed_or_the_run_stops(self):
        script = self.run_apply()[1]
        self.assertIn("command -v nft", script)
        self.assertIn("pacman -S --needed --noconfirm nftables", script)

    def test_every_guest_ssh_session_notices_a_dead_connection(self):
        class A:
            ssh_key = "~/.ssh/k"
            name = "g"
            port = 2222
        argv = kvm.ssh_argv(A())
        self.assertIn("ServerAliveInterval=2", argv)
        self.assertIn("ServerAliveCountMax=2", argv)

    def test_apply_dies_when_the_rules_never_show_up(self):
        calls, fake = self.fake_admin(0, "KVMR|GW=198.51.100.1\nKVMR|DNS=\n", loaded=False)
        old_admin, old_sleep = kvm.admin_sh, kvm.time.sleep
        kvm.admin_sh, kvm.time.sleep = fake, lambda s: None
        try:
            with self.assertRaises(SystemExit):
                kvm.apply_block_lan(self.Args())
        finally:
            kvm.admin_sh, kvm.time.sleep = old_admin, old_sleep

    def test_apply_without_a_sudo_capable_account_dies_and_changes_nothing(self):
        calls, fake = self.fake_admin(3, "KVMR|NOSUDO\n")
        old = kvm.admin_sh
        kvm.admin_sh = fake
        try:
            with self.assertRaises(SystemExit):
                kvm.apply_block_lan(self.Args())
        finally:
            kvm.admin_sh = old
        self.assertEqual(len(calls), 1, "a script ran after the sudo probe failed")
        self.assertNotIn("systemctl enable", calls[0])


class RemoteOnTest(unittest.TestCase):
    # `--on HOST` ships the script and what a subcommand reads, then runs the same
    # script on HOST with `--on` removed. Every piece of that is text or a list, so it is
    # checked as one. The files named here are throwaway ones in a temp directory.

    def setUp(self):
        import tempfile
        self._tmp = tempfile.TemporaryDirectory()
        self.tmp = Path(self._tmp.name)
        self.bindir = self.tmp / "bin"
        self.bindir.mkdir()
        for n in ("agent-runner", "harness-cli", "harness-stream-adapter",
                  "harness-transcript", "sandbox-connect-proxy", "harness-agent"):
            (self.bindir / n).write_bytes(b"\x7fELF" + n.encode())
        self.agent = self.tmp / "claude-payload"
        self.agent.write_bytes(b"agent")
        self.agent.chmod(0o755)

    def tearDown(self):
        self._tmp.cleanup()

    def args(self, **kw):
        class A:
            on = "host-b"
            ssh_agent = False
            ssh_key = "~/.ssh/id_test"
            bin_dir = ""
            agent = "claude"
            agent_bin = ""
            name = "g"
            cmd = "up"
        a = A()
        for k, v in kw.items():
            setattr(a, k, v)
        return a

    def rels(self, files):
        return [rel for _, rel in files]

    def test_strip_on_removes_both_spellings(self):
        self.assertEqual(kvm.strip_on(["--on", "h", "--name", "g", "up"]), ["--name", "g", "up"])
        self.assertEqual(kvm.strip_on(["--name", "g", "--on=h", "up"]), ["--name", "g", "up"])

    def test_an_argument_with_spaces_stays_one_argument(self):
        import shlex
        shell = kvm.remote_shell(self.args(), ["--on", "h", "--roots", "a b", "runner", "up"])
        words = remote_words(shell)
        self.assertIn("a b", words)
        self.assertNotIn("--on", words)

    def test_the_remote_shell_runs_the_shipped_script_from_the_ship_dir(self):
        words = remote_words(kvm.remote_shell(self.args(), ["--on", "h", "status"]))
        self.assertEqual(words[:3], ["cd", "$ship", "&&"])
        self.assertIn("scripts/kvm-runner/kvm-runner.py", words)
        self.assertIn("KVM_RUNNER_SHIPPED=1", words)

    def test_ship_files_for_up_is_the_scripts_only(self):
        # binpaths.py joined when agent_presets stopped importing daemon for
        # bin_path (ShippedScriptsTest says why the set must be closed).
        self.assertEqual(sorted(self.rels(kvm.ship_files(self.args(), "up"))),
                         ["scripts/agent_binaries.py", "scripts/agent_presets.py", "scripts/binpaths.py",
                          "scripts/harness_dirs.sh",
                          "scripts/kvm-runner/kvm-runner.py"])

    def test_ship_files_for_provision_includes_the_four_binaries_and_the_agent(self):
        a = self.args(cmd="provision", bin_dir=str(self.bindir), agent_bin=str(self.agent))
        rels = self.rels(kvm.ship_files(a, "provision"))
        for n in ("agent-runner", "harness-cli", "harness-stream-adapter", "harness-transcript"):
            self.assertIn(f"bin/{n}", rels)
        self.assertNotIn("bin/sandbox-connect-proxy", rels)
        self.assertIn("agents/claude", rels)

    def codex_release(self, *helpers):
        """A codex release as its installer lays it out: a link on PATH into a versioned
        bin/ that holds codex and its helpers."""
        rel = self.tmp / "releases" / "1.2.3" / "bin"
        rel.mkdir(parents=True)
        for n in ("codex", *helpers):
            (rel / n).write_bytes(b"\x7fELF" + n.encode())
            (rel / n).chmod(0o755)
        (rel / "README.md").write_text("not a helper")
        link = self.tmp / "codex"
        link.symlink_to(rel / "codex")
        return link

    def test_codex_is_shipped_with_the_helpers_beside_it(self):
        # codex starts codex-code-mode-host from its own directory; without it `codex
        # --version` answers and every tool call fails.
        link = self.codex_release("codex-code-mode-host", "codex-exec-server")
        for cmd in ("provision", "sandbox"):
            a = self.args(cmd=cmd, bin_dir=str(self.bindir), agent="codex", agent_bin=str(link))
            files = {rel: p for p, rel in kvm.ship_files(a, cmd) if rel.startswith("agents/")}
            self.assertEqual(sorted(files), ["agents/codex", "agents/codex-code-mode-host",
                                             "agents/codex-exec-server"])
            self.assertFalse([p for p in files.values() if p.is_symlink()])

    def test_codex_as_a_later_agent_is_found_on_path_with_its_helpers(self):
        link = self.codex_release("codex-code-mode-host")
        a = self.args(cmd="provision", bin_dir=str(self.bindir), agent="claude,codex",
                      agent_bin=str(self.agent))
        with mock.patch.object(kvm.shutil, "which", lambda n: str(link) if n == "codex" else None):
            rels = self.rels(kvm.ship_files(a, "provision"))
        self.assertEqual([r for r in rels if r.startswith("agents/")],
                         ["agents/claude", "agents/codex", "agents/codex-code-mode-host"])

    def test_a_codex_without_its_code_mode_host_is_refused(self):
        link = self.codex_release()
        a = self.args(cmd="provision", bin_dir=str(self.bindir), agent="codex", agent_bin=str(link))
        err = io.StringIO()
        with mock.patch.object(sys, "stderr", err), self.assertRaises(SystemExit) as e:
            kvm.ship_files(a, "provision")
        self.assertIn("codex-code-mode-host", err.getvalue() + str(e.exception))

    def test_provision_stages_codex_and_its_helpers_under_their_own_names(self):
        link = self.codex_release("codex-code-mode-host", "codex-exec-server")
        a = self.args(cmd="provision", bin_dir=str(self.bindir), agent="codex", agent_bin=str(link),
                      token_file="", auth="none", roots="")
        sent = []
        with mock.patch.multiple(
                kvm, domain_state=lambda n: "running", mount_shares=lambda a: None,
                host_git_config=lambda k: "",
                guest_sh=lambda *a, **kw: subprocess.CompletedProcess([], 0, stdout=""),
                scp_to=lambda a, src, dst, **kw: sent.append((src, dst))), \
                redirect_stdout(io.StringIO()):
            self.assertEqual(kvm.cmd_provision(a), 0)
        stage = f"{kvm.GUEST_BIN}/.staged"
        names = {dst: src for src, dst in sent if dst != f"{stage}/"}
        self.assertEqual(sorted(names), [f"{stage}/codex", f"{stage}/codex-code-mode-host",
                                         f"{stage}/codex-exec-server"])

    def test_ship_files_for_sandbox_adds_the_kit_and_the_proxy_and_skips_pycache(self):
        a = self.args(cmd="sandbox", bin_dir=str(self.bindir), agent_bin=str(self.agent))
        rels = self.rels(kvm.ship_files(a, "sandbox"))
        self.assertIn("bin/sandbox-connect-proxy", rels)
        self.assertIn("bin/harness-agent", rels)
        self.assertIn("bin/harness-agent", self.rels(kvm.sandbox_kit(kvm.ship_files(a, "sandbox"))))
        self.assertIn("scripts/sandbox/agent-in-podman.sh", rels)
        # The wrapper runs it, so the kit in the guest needs it as well.
        self.assertIn("scripts/agent_binaries.py", self.rels(kvm.sandbox_kit(kvm.ship_files(a, "sandbox"))))
        self.assertIn("scripts/sandbox/Containerfile", rels)
        self.assertFalse([r for r in rels if "__pycache__" in r])

    def test_plan_transfer_skips_a_matching_sum_and_sends_a_changed_or_new_file(self):
        import hashlib
        same, changed, new = self.tmp / "same", self.tmp / "changed", self.tmp / "new"
        same.write_bytes(b"1")
        changed.write_bytes(b"2")
        new.write_bytes(b"3")
        sums = {"a/same": hashlib.sha256(b"1").hexdigest(),
                "a/changed": hashlib.sha256(b"old").hexdigest()}
        plan = kvm.plan_transfer([(same, "a/same"), (changed, "a/changed"), (new, "a/new")], sums)
        self.assertEqual(self.rels(plan), ["a/changed", "a/new"])

    def test_a_symlink_is_sent_only_when_its_target_text_differs(self):
        # The kit's per-agent wrappers are symlinks (the wrapper picks its agent from the
        # name it is run by), so a second run must not resend them every time.
        import hashlib
        link = self.tmp / "link"
        link.symlink_to("agent-in-podman.sh")
        same = {"k/link": "link:agent-in-podman.sh"}
        self.assertEqual(kvm.plan_transfer([(link, "k/link")], same), [])
        for other in ({}, {"k/link": "link:other.sh"},
                      {"k/link": hashlib.sha256(b"agent-in-podman.sh").hexdigest()}):
            self.assertEqual(self.rels(kvm.plan_transfer([(link, "k/link")], other)), ["k/link"])

    def test_parse_sums_reads_sha256sum_lines_and_link_lines_and_ignores_noise(self):
        h = "a" * 64
        text = (f"Warning: Permanently added x\n{h}  bin/a b\nLINK\tk/link\tagent.sh\n"
                f"sha256sum: nope: No such file\n")
        self.assertEqual(kvm.parse_sums(text),
                         {"bin/a b": h, "k/link": "link:agent.sh"})

    def test_a_link_line_wins_over_the_sum_sha256sum_gave_for_its_target(self):
        h = "b" * 64
        self.assertEqual(kvm.parse_sums(f"{h}  k/link\nLINK\tk/link\tt.sh\n"),
                         {"k/link": "link:t.sh"})

    def test_the_remote_probe_asks_for_link_targets_too(self):
        self.assertIn("readlink", kvm.sums_probe('"$ship"', ["a", "b c"]))
        self.assertIn("'b c'", kvm.sums_probe('"$ship"', ["a", "b c"]))

    def test_strip_on_stops_at_a_double_dash(self):
        self.assertEqual(kvm.strip_on(["--on", "h", "ssh", "--", "grep", "--on", "x"]),
                         ["ssh", "--", "grep", "--on", "x"])

    def test_an_abbreviated_flag_is_refused_rather_than_half_rewritten(self):
        # argparse used to accept --o for --on and --bin for --bin-dir; the rewriting above
        # only knows the full spellings, so an abbreviation reached HOST unrewritten.
        import contextlib, io
        for argv in (["--o", "h", "status"], ["--bin", "/b", "status"], ["--ssh-k", "/k", "status"]):
            old = kvm.sys.argv
            kvm.sys.argv = ["kvm-runner.py", *argv]
            try:
                with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as cm:
                    kvm.main()
            finally:
                kvm.sys.argv = old
            self.assertEqual(cm.exception.code, 2, argv)

    def test_a_bare_provision_or_sandbox_still_points_the_remote_at_the_shipped_bin(self):
        # Without it the remote falls back to `git worktree list` in the ship dir, and on a
        # HOST whose home is inside a work tree that finds some other repo's bin/.
        for cmd in ("provision", "sandbox"):
            a = self.args(cmd=cmd)
            out = kvm.remote_args(a, ["--on", "h", "--name", "g", cmd])
            self.assertEqual(out[out.index("--bin-dir") + 1], "bin", cmd)
        # `runner update` provisions too; on a HOST with no git the fallback raised.
        a = self.args(cmd="runner", rcmd="update")
        out = kvm.remote_args(a, ["--on", "h", "--name", "g", "runner", "update"])
        self.assertIn("--bin-dir", out)
        self.assertEqual(out[out.index("--bin-dir") + 1], "bin")
        a = self.args(cmd="runner", rcmd="down")
        self.assertNotIn("--bin-dir", kvm.remote_args(a, ["--on", "h", "runner", "down"]))
        a = self.args(cmd="up")
        self.assertNotIn("--bin-dir", kvm.remote_args(a, ["--on", "h", "up"]))

    def test_ssh_agent_without_on_is_refused_unless_this_is_the_shipped_run(self):
        a = self.args(on="", ssh_agent=True)
        old = kvm.os.environ.pop("KVM_RUNNER_SHIPPED", None)
        try:
            with self.assertRaises(SystemExit):
                kvm.check_on_flags(a)
            kvm.os.environ["KVM_RUNNER_SHIPPED"] = "1"
            kvm.check_on_flags(a)
        finally:
            kvm.os.environ.pop("KVM_RUNNER_SHIPPED", None)
            if old is not None:
                kvm.os.environ["KVM_RUNNER_SHIPPED"] = old

    def test_ssh_agent_stages_only_the_pub_and_rewrites_the_key_to_it(self):
        a = self.args(ssh_agent=True)
        files = kvm.ship_files(a, "up")
        keys = [(p, r) for p, r in files if r.startswith("keys/")]
        self.assertEqual([r for _, r in keys], ["keys/id_test.pub"])
        self.assertTrue(str(keys[0][0]).endswith("id_test.pub"))
        import shlex
        words = remote_words(kvm.remote_shell(a, ["--on", "h", "--ssh-key", "~/.ssh/id_test",
                                                 "--ssh-agent", "up"]))
        self.assertEqual(words[words.index("--ssh-key") + 1], "keys/id_test.pub")

    def test_the_run_uses_A_only_with_ssh_agent_and_t_only_for_the_ssh_subcommand(self):
        plain = kvm.on_ssh_argv(self.args(), "status")
        self.assertNotIn("-A", plain)
        self.assertNotIn("-t", plain)
        self.assertIn("-A", kvm.on_ssh_argv(self.args(ssh_agent=True), "status"))
        self.assertIn("-t", kvm.on_ssh_argv(self.args(), "ssh"))

    def test_every_guest_ssh_argv_carries_the_pub_and_identitiesonly_under_ssh_agent(self):
        a = self.args(ssh_agent=True, ssh_key="keys/id_test.pub", port=2222)
        for user in (None, "hadmin"):
            argv = kvm.ssh_argv(a, user=user)
            self.assertEqual(argv[argv.index("-i") + 1], "keys/id_test.pub")
            self.assertIn("IdentitiesOnly=yes", argv)
        seen = []
        old = kvm.run
        kvm.run = lambda argv, **kw: seen.append(argv)
        try:
            kvm.scp_to(a, [Path("f")], "/dst")
        finally:
            kvm.run = old
        self.assertIn("IdentitiesOnly=yes", seen[0])
        self.assertEqual(seen[0][seen[0].index("-i") + 1], "keys/id_test.pub")

    def test_without_ssh_agent_the_ssh_argv_is_unchanged(self):
        a = self.args(ssh_key="~/.ssh/id_test", port=2222)
        self.assertNotIn("IdentitiesOnly=yes", kvm.ssh_argv(a))


class SandboxTest(unittest.TestCase):
    # `sandbox` puts the podman sandbox kit in a guest. Its guest-side steps are shell
    # text, its transfers are plans over files, and its refusals come before any guest
    # change; the guest is faked here.

    @staticmethod
    def elf(machine):
        import struct
        return b"\x7fELF" + bytes([2, 1, 1]) + bytes(9) + struct.pack("<HH", 2, machine)

    def setUp(self):
        import tempfile
        self._tmp = tempfile.TemporaryDirectory()
        self.tmp = Path(self._tmp.name)
        self.bin = self.tmp / "agent-runner"
        self.bin.write_bytes(self.elf(0x3E) + b"x86")
        self.proxy = self.tmp / "sandbox-connect-proxy"
        self.proxy.write_bytes(self.elf(0x3E) + b"proxy")
        self.files = [(self.bin, "bin/agent-runner"), (self.proxy, "bin/sandbox-connect-proxy")]

    def tearDown(self):
        self._tmp.cleanup()

    class Args:
        name = "g"
        agent = "bash"
        agent_bin = ""
        bin_dir = ""
        ssh_agent = False
        cmd = "sandbox"
        on = ""

    def run_cmd(self, *, guest_out, files=None, admin=None, guest=None, sums=None, tar=None):
        """cmd_sandbox with every guest-touching helper replaced; returns the captured stdout."""
        import contextlib, io, subprocess
        saved = {n: getattr(kvm, n) for n in
                 ("domain_state", "ship_files", "guest_sh", "admin_sh", "guest_sums", "guest_tar")}
        out = io.StringIO()
        try:
            kvm.domain_state = lambda name: "running"
            kvm.ship_files = lambda a, c: files if files is not None else self.files
            kvm.guest_sh = lambda a, s, **kw: (guest(s) if guest else
                                               subprocess.CompletedProcess([], 0, stdout=guest_out))
            kvm.admin_sh = lambda a, s, **kw: (admin(s) if admin else
                                               subprocess.CompletedProcess([], 0, stdout=""))
            kvm.guest_sums = sums or (lambda a, dest, rels: {})
            kvm.guest_tar = tar or (lambda a, dest, todo: None)
            with contextlib.redirect_stdout(out):
                rc = kvm.cmd_sandbox(self.Args())
        finally:
            for n, v in saved.items():
                setattr(kvm, n, v)
        return rc, out.getvalue()

    def test_elf_machine_reads_x86_64_and_aarch64_headers(self):
        p = self.tmp / "m"
        p.write_bytes(self.elf(0x3E))
        self.assertEqual(kvm.elf_machine(p), "x86_64")
        p.write_bytes(self.elf(0xB7))
        self.assertEqual(kvm.elf_machine(p), "aarch64")

    def test_a_non_elf_is_refused(self):
        p = self.tmp / "script"
        p.write_text("#!/bin/sh\n")
        with self.assertRaises(SystemExit):
            kvm.elf_machine(p)

    def test_a_machine_mismatch_is_refused_before_any_guest_change(self):
        calls = []
        with self.assertRaises(SystemExit):
            self.run_cmd(guest_out="KVMR|ARCH=aarch64\nKVMR|PACMAN=yes\n",
                         admin=lambda s: calls.append(s))
        self.assertEqual(calls, [], "the admin account ran something after a refusal")

    def test_a_guest_without_pacman_is_refused_before_any_guest_change(self):
        calls = []
        with self.assertRaises(SystemExit):
            self.run_cmd(guest_out="KVMR|ARCH=x86_64\nKVMR|PACMAN=no\n",
                         admin=lambda s: calls.append(s))
        self.assertEqual(calls, [])

    def test_install_script_is_idempotent_and_names_both_packages(self):
        s = kvm.sandbox_install_script()
        self.assertIn("--needed", s)
        self.assertIn("podman", s)
        self.assertIn("catatonit", s)
        self.assertIn("/etc/subuid", s)
        self.assertIn("skipped", s)

    def test_the_build_script_uses_the_prebuilt_proxy_and_skips_a_current_image(self):
        s = kvm.sandbox_build_script()
        self.assertIn("HARNESS_SANDBOX_PROXY_BIN=", s)
        self.assertNotIn("go build", s)
        # Whether to build is build.sh's own decision (test_build_proxy_bin.py).
        self.assertIn("build.sh --if-changed", s)

    def test_the_smoke_script_parses_and_fails_unless_all_three_checks_hold(self):
        import subprocess
        s = kvm.sandbox_smoke_script()
        self.assertEqual(subprocess.run(["bash", "-n"], input=s, text=True,
                                        capture_output=True).returncode, 0)
        for needle in ("--omit-harness-cli", "id -u", "wrote", "net=000"):
            self.assertIn(needle, s)

    def test_the_smoke_script_survives_a_wrapper_that_reads_stdin(self):
        # guest_sh feeds the script to `bash -s` on stdin, so anything it starts that reads
        # stdin eats the rest of the script: the checks after it never run and the step
        # exits 0 having verified nothing (seen live: rc=0 with no `smoke:` line at all).
        import subprocess
        kit = self.tmp / "harness"
        wrapper = kit / "scripts" / "sandbox" / "bash-in-podman.sh"
        wrapper.parent.mkdir(parents=True)
        wrapper.write_text("#!/bin/sh\ncat > /dev/null\necho 1000\necho wrote\necho net=000\n")
        wrapper.chmod(0o755)
        old = kvm.GUEST_KIT
        kvm.GUEST_KIT = str(kit)
        try:
            script = kvm.sandbox_smoke_script()
        finally:
            kvm.GUEST_KIT = old
        p = subprocess.run(["bash", "-s"], input=script, text=True, capture_output=True, timeout=60)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn("smoke: passed", p.stdout)

    def test_the_smoke_script_fails_when_a_public_name_is_reachable(self):
        import subprocess
        kit = self.tmp / "harness"
        wrapper = kit / "scripts" / "sandbox" / "bash-in-podman.sh"
        wrapper.parent.mkdir(parents=True)
        wrapper.write_text("#!/bin/sh\ncat > /dev/null\necho 1000\necho wrote\necho net=200\n")
        wrapper.chmod(0o755)
        old = kvm.GUEST_KIT
        kvm.GUEST_KIT = str(kit)
        try:
            script = kvm.sandbox_smoke_script()
        finally:
            kvm.GUEST_KIT = old
        p = subprocess.run(["bash", "-s"], input=script, text=True, capture_output=True, timeout=60)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("a public name was reachable", p.stdout)

    def test_the_build_script_gives_the_build_no_stdin(self):
        s = kvm.sandbox_build_script()
        line = next(l for l in s.splitlines() if "scripts/sandbox/build.sh" in l)
        self.assertIn("< /dev/null", s[s.index(line):])

    def test_no_generated_script_mentions_a_credential(self):
        for s in (kvm.sandbox_install_script(), kvm.sandbox_build_script(),
                  kvm.sandbox_smoke_script()):
            for bad in (".credentials", ".claude/", "token", "setup-token", "login"):
                self.assertNotIn(bad, s)

    def test_a_non_bridged_agent_skips_the_agent_binary_step_and_says_so(self):
        rc, out = self.run_cmd(guest_out="KVMR|ARCH=x86_64\nKVMR|PACMAN=yes\n")
        self.assertEqual(rc, 0)
        self.assertIn("agent: skipped", out)

    def test_a_second_run_sends_nothing_and_every_step_says_skipped(self):
        sent = []
        sums = {rel: kvm._sha256(p) for p, rel in self.files}
        rc, out = self.run_cmd(
            guest_out="KVMR|ARCH=x86_64\nKVMR|PACMAN=yes\n",
            admin=lambda s: __import__("subprocess").CompletedProcess(
                [], 0, stdout="install: skipped (already installed)\n"),
            sums=lambda a, dest, rels: sums, tar=lambda a, dest, todo: sent.append(todo))
        self.assertEqual(sent, [], "files were sent that the guest already held")
        self.assertIn("kit: skipped", out)
        self.assertNotIn("kit: sent", out)


class ForwardRunnerTest(unittest.TestCase):
    # `up --forward-runner ADDR:PORT` puts a guest port on ONE LAN address of its host, so a
    # listening runner elsewhere on that LAN can reach the guest's runner. Never all
    # interfaces: the host may carry a public address on its loopback.

    IFACE = """    <interface type='user'>
      <mac address='52:54:00:00:00:01'/>
      <portForward proto='tcp' address='127.0.0.1'>
        <range start='2233' to='22'/>
      </portForward>
      <model type='virtio'/>
      <backend type='passt'/>
    </interface>
"""

    def xml(self, extra=""):
        return f"<domain>\n  <devices>\n{self.IFACE}{extra}  </devices>\n</domain>\n"

    def test_parse_accepts_one_ipv4_and_a_port(self):
        self.assertEqual(kvm.parse_forward_runner("192.0.2.5:7541"), ("192.0.2.5", 7541))

    def test_parse_refuses_unspecified_hostname_ipv6_and_bad_ports(self):
        for bad in ("0.0.0.0:7541", "host:7541", "::1:7541", "192.0.2.5:0", "192.0.2.5:70000",
                    "192.0.2.5", "192.0.2.5:x", ":7541"):
            with self.subTest(bad=bad), self.assertRaises(SystemExit):
                kvm.parse_forward_runner(bad)

    def test_the_new_guest_network_argument_carries_the_forward(self):
        class A:
            port = 2233
            forward_runner = "192.0.2.5:7541"
        net = kvm.net_arg(A())
        for part in ("portForward0.range0.start=2233", "portForward1.proto=tcp",
                     "portForward1.address=192.0.2.5", "portForward1.range0.start=7541",
                     "portForward1.range0.to=7541"):
            self.assertIn(part, net)
        A.forward_runner = ""
        self.assertNotIn("portForward1", kvm.net_arg(A()))

    def test_add_runner_forward_inserts_after_the_ssh_forward_and_is_idempotent(self):
        out = kvm.add_runner_forward(self.xml(), "192.0.2.5", 7541)
        self.assertIn("<portForward proto='tcp' address='192.0.2.5'>", out)
        self.assertIn("<range start='7541' to='7541'/>", out)
        self.assertLess(out.index("address='127.0.0.1'"), out.index("address='192.0.2.5'"))
        self.assertLess(out.index("address='192.0.2.5'"), out.index("<model type='virtio'/>"))
        self.assertEqual(kvm.add_runner_forward(out, "192.0.2.5", 7541), out)

    def test_add_runner_forward_leaves_other_interfaces_alone(self):
        other = ("    <interface type='network'>\n      <source network='default'/>\n"
                 "      <model type='virtio'/>\n    </interface>\n")
        out = kvm.add_runner_forward(self.xml(other), "192.0.2.5", 7541)
        self.assertEqual(out.count("192.0.2.5"), 1)
        self.assertTrue(out.endswith("</devices>\n</domain>\n"))
        self.assertIn(other, out)

    def test_add_runner_forward_asks_for_a_different_port_on_the_same_address(self):
        a = kvm.add_runner_forward(self.xml(), "192.0.2.5", 7541)
        b = kvm.add_runner_forward(a, "192.0.2.5", 7542)
        self.assertIn("<range start='7541' to='7541'/>", b)
        self.assertIn("<range start='7542' to='7542'/>", b)


class RunnerListenTest(unittest.TestCase):
    # `runner up --listen PORT` starts the slot so that the SERVER dials it (through a
    # registered listening runner), for a guest whose site lets nothing back out. The
    # server's public key is required, or the runner would take any dialer as its server.

    def setUp(self):
        import tempfile
        self._tmp = tempfile.TemporaryDirectory()
        self.key = Path(self._tmp.name) / "server.pub"
        self.key.write_text("ed25519:abcd\n")
        self._env = {k: kvm.os.environ.pop(k, None)
                     for k in ("HARNESS_SERVER_PUBKEY_FILE", "HARNESS_SERVER_PUBKEY")}

    def tearDown(self):
        self._tmp.cleanup()
        for k, v in self._env.items():
            kvm.os.environ.pop(k, None)
            if v is not None:
                kvm.os.environ[k] = v

    def args(self, **kw):
        class A:
            listen = 0
            server_cid = ""
            server_pubkey_file = ""
            cmd = "runner"
            rcmd = "up"
            agent = "bash"
            name = "g"
            on = "host-b"
            ssh_agent = False
            ssh_key = "~/.ssh/k"
            bin_dir = ""
        a = A()
        for k, v in kw.items():
            setattr(a, k, v)
        return a

    def test_link_flags_dial_out_by_default(self):
        self.assertEqual(kvm.runner_link_flags(self.args(), "ws:server:8539-*", kvm.GUEST_SERVER_KEY),
                         ["--server-cid", "ws:server:8539-*"])

    def test_link_flags_listen_with_the_guest_key_path(self):
        self.assertEqual(kvm.runner_link_flags(self.args(listen=7541), "", kvm.GUEST_SERVER_KEY),
                         ["--listen", "0.0.0.0:7541", "--server-pubkey-file", kvm.GUEST_SERVER_KEY])

    def test_listen_and_server_cid_together_are_refused(self):
        with self.assertRaises(SystemExit):
            kvm.runner_link_flags(self.args(listen=7541, server_cid="ws:x:1-*"), "ws:x:1-*",
                                  kvm.GUEST_SERVER_KEY)

    def test_a_listen_port_out_of_range_is_refused(self):
        for bad in (-1, 70000):
            with self.subTest(bad=bad), self.assertRaises(SystemExit):
                kvm.runner_link_flags(self.args(listen=bad), "", kvm.GUEST_SERVER_KEY)

    def test_the_key_file_comes_from_the_flag(self):
        self.assertEqual(kvm.resolve_server_key_file(self.args(server_pubkey_file=str(self.key))), self.key)

    def test_the_env_key_file_is_the_default(self):
        kvm.os.environ["HARNESS_SERVER_PUBKEY_FILE"] = str(self.key)
        self.assertEqual(kvm.resolve_server_key_file(self.args()), self.key)

    def test_the_flag_beats_the_env(self):
        other = Path(self._tmp.name) / "other.pub"
        other.write_text("x\n")
        kvm.os.environ["HARNESS_SERVER_PUBKEY_FILE"] = str(other)
        self.assertEqual(kvm.resolve_server_key_file(self.args(server_pubkey_file=str(self.key))), self.key)

    def test_no_key_a_missing_key_and_an_empty_key_are_refused(self):
        empty = Path(self._tmp.name) / "empty.pub"
        empty.write_text("")
        for a in (self.args(), self.args(server_pubkey_file=str(Path(self._tmp.name) / "nope")),
                  self.args(server_pubkey_file=str(empty))):
            with self.subTest(a=a.server_pubkey_file), self.assertRaises(SystemExit):
                kvm.resolve_server_key_file(a)

    def test_under_on_the_key_file_is_shipped_and_the_flag_rewritten(self):
        a = self.args(listen=7541, server_pubkey_file=str(self.key))
        files = kvm.ship_files(a, "runner")
        self.assertIn((self.key, "keys/server-pubkey"), files)
        import shlex
        words = remote_words(kvm.remote_shell(a, ["--on", "h", "runner", "up", "--listen", "7541",
                                                 "--server-pubkey-file", str(self.key)]))
        self.assertEqual(words[words.index("--server-pubkey-file") + 1], "keys/server-pubkey")

    def test_under_on_the_env_default_is_made_explicit_for_the_remote_run(self):
        kvm.os.environ["HARNESS_SERVER_PUBKEY_FILE"] = str(self.key)
        a = self.args(listen=7541)
        import shlex
        words = remote_words(kvm.remote_shell(a, ["--on", "h", "runner", "up", "--listen", "7541"]))
        self.assertEqual(words[words.index("--server-pubkey-file") + 1], "keys/server-pubkey")

    def test_a_dial_out_runner_ships_no_key(self):
        self.assertNotIn("keys/server-pubkey", [r for _, r in kvm.ship_files(self.args(), "runner")])

    def test_the_registration_text_names_both_commands_and_the_port(self):
        t = kvm.registration_text(self.args(listen=7541))
        self.assertIn("harness-cli runner enroll", t)
        self.assertIn("harness-cli server dial-runner --via", t)
        self.assertIn(":7541-*", t)

    def test_the_registration_text_says_dial_runner_is_once_and_names_the_lasting_form(self):
        # `server dial-runner` is one-shot (docs/operations.md): it must be run again when
        # the guest, the relaying runner or the server restarts. The lasting form is a dial
        # record that goes through the relay runner's own record (`--via-record`), so the
        # server needs no route to the forwarded port.
        t = kvm.registration_text(self.args(listen=7541))
        self.assertIn("again", t)
        self.assertIn("runner dial add", t)
        self.assertIn("--via-record <", t)
        self.assertNotIn("which has no --via", t)
        self.assertNotIn("router rule", t)
        self.assertIn("runner_admin", t)


class ProvisionSeedTest(unittest.TestCase):
    # `provision` seeds a repo for the worktree slot to branch from. It ran `git commit` with
    # the identity of the machine the script runs on, so on a machine with none (any
    # remote VM host under --on) the commit failed AFTER `git init`, and the next run saw
    # a repo and did nothing: a guest with a repo that has no commit, which git worktree
    # cannot branch from. Seen live.

    def setUp(self):
        import tempfile
        self._tmp = tempfile.TemporaryDirectory()
        self.tmp = Path(self._tmp.name)
        self.lab = self.tmp / "ws" / "lab"

    def tearDown(self):
        self._tmp.cleanup()

    def seed(self, email="", who=""):
        import subprocess
        env = {**kvm.os.environ, "HOME": str(self.tmp), "GIT_CONFIG_GLOBAL": "/dev/null",
               "GIT_CONFIG_SYSTEM": "/dev/null"}
        for k in ("GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"):
            env.pop(k, None)
        return subprocess.run(["bash", "-s"], input=kvm.seed_lab_script(str(self.lab), email, who),
                              env=env, text=True, capture_output=True, timeout=60)

    def head(self):
        import subprocess
        return subprocess.run(["git", "-C", str(self.lab), "rev-parse", "-q", "--verify", "HEAD"],
                              capture_output=True, text=True).returncode == 0

    def test_a_machine_with_no_git_identity_still_gets_a_commit(self):
        p = self.seed()
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertTrue(self.head())
        self.assertTrue((self.lab / "README.md").exists())

    def test_a_host_without_git_has_no_identity_and_does_not_raise(self):
        with mock.patch.dict(kvm.os.environ, {"PATH": str(self.tmp)}):
            self.assertEqual(kvm.host_git_config("user.email"), "")
        cfg = self.tmp / "gitconfig"
        cfg.write_text("[user]\n\temail = me@example.invalid\n")
        with mock.patch.dict(kvm.os.environ, {"GIT_CONFIG_GLOBAL": str(cfg)}):
            self.assertEqual(kvm.host_git_config("user.email"), "me@example.invalid")

    def test_the_machines_identity_is_used_when_there_is_one(self):
        import subprocess
        self.assertEqual(self.seed("me@example.invalid", "Me").returncode, 0)
        who = subprocess.run(["git", "-C", str(self.lab), "log", "-1", "--format=%an <%ae>"],
                             capture_output=True, text=True).stdout.strip()
        self.assertEqual(who, "Me <me@example.invalid>")

    def test_a_second_run_changes_nothing(self):
        import subprocess
        self.seed()
        first = subprocess.run(["git", "-C", str(self.lab), "rev-parse", "HEAD"],
                               capture_output=True, text=True).stdout
        self.assertEqual(self.seed().returncode, 0)
        second = subprocess.run(["git", "-C", str(self.lab), "rev-parse", "HEAD"],
                                capture_output=True, text=True).stdout
        self.assertEqual(first, second)

    def test_a_repo_left_without_a_commit_by_an_earlier_failure_is_repaired(self):
        import subprocess
        self.lab.mkdir(parents=True)
        subprocess.run(["git", "init", "-q", str(self.lab)], check=True)
        self.assertFalse(self.head())
        self.assertEqual(self.seed().returncode, 0)
        self.assertTrue(self.head())


class HostDirsTest(unittest.TestCase):
    # VM_DIR (disks, base images, per-guest files) and the --on ship dir are under
    # <state>/harness/kvm-runner as scripts/harness_dirs.sh resolves it, on this machine
    # and on HOST. Each command runs here in `sh` under a throwaway HOME: no ssh, no
    # libvirt, and nothing in the real home is read or written.

    def setUp(self):
        import tempfile
        self._tmp = tempfile.TemporaryDirectory()
        self.home = Path(self._tmp.name) / "home"
        self.home.mkdir()

    def tearDown(self):
        self._tmp.cleanup()

    def env(self, **kw):
        base = {k: v for k, v in kvm.os.environ.items() if not k.startswith("XDG_")}
        return {**base, "HOME": str(self.home), **kw}

    def sh(self, script, env, stdin=None):
        import subprocess
        p = subprocess.run(["sh", "-c", script], env=env, input=stdin,
                           capture_output=True)
        self.assertEqual(p.returncode, 0, p.stderr)
        return p.stdout.decode()

    def test_vm_dir_is_under_the_state_root_the_helper_names(self):
        self.assertEqual(kvm.default_vm_dir(self.env()),
                         self.home / ".local" / "state" / "harness" / "kvm-runner")
        xs = Path(self._tmp.name) / "xs"
        self.assertEqual(kvm.default_vm_dir(self.env(XDG_STATE_HOME=str(xs))),
                         xs / "harness" / "kvm-runner")

    def test_without_home_the_passwd_home_is_used_not_the_root(self):
        import pwd
        env = {k: v for k, v in self.env().items() if k != "HOME"}
        self.assertEqual(kvm.default_vm_dir(env),
                         Path(pwd.getpwuid(kvm.os.getuid()).pw_dir) / ".local/state/harness/kvm-runner")

    def test_no_bash_is_a_refusal_not_a_traceback(self):
        import contextlib, io
        with contextlib.redirect_stderr(io.StringIO()) as err, self.assertRaises(SystemExit):
            kvm.default_vm_dir(self.env(PATH=str(self.home)))
        self.assertIn("no state directory", err.getvalue())

    def test_every_command_sent_to_host_is_one_quoted_sh_script(self):
        # HOST's login shell may be fish or csh, which cannot parse the helper's
        # function; all it has to read is `exec sh -c '<one word>'`.
        import shlex
        for cmd in (kvm.ship_probe_command(["a"]), kvm.ship_extract_command()):
            self.assertEqual(shlex.split(cmd)[:3], ["exec", "sh", "-c"])

    def test_the_module_default_is_not_a_home_root_entry(self):
        # What ab652be7 had: Path.home() / "vm".
        self.assertEqual(kvm.VM_DIR, kvm.default_vm_dir())
        self.assertNotEqual(kvm.VM_DIR.parent, Path.home())

    def test_the_ship_dir_on_host_is_resolved_by_hosts_own_helper(self):
        show = kvm.ship_prelude() + 'printf %s "$ship"'
        self.assertEqual(self.sh(show, self.env()),
                         str(self.home / ".local/state/harness/kvm-runner/.ship"))
        xs = Path(self._tmp.name) / "xs"
        self.assertEqual(self.sh(show, self.env(XDG_STATE_HOME=str(xs))),
                         str(xs / "harness/kvm-runner/.ship"))

    def test_files_sent_land_in_the_ship_dir_and_the_probe_reads_them_back(self):
        import hashlib, io, tarfile
        src = Path(self._tmp.name) / "f"
        src.write_bytes(b"payload")
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w") as tf:
            tf.add(str(src), arcname="scripts/x.py")
        self.sh(kvm.ship_extract_command(), self.env(), stdin=buf.getvalue())
        ship = self.home / ".local/state/harness/kvm-runner/.ship"
        self.assertEqual((ship / "scripts/x.py").read_bytes(), b"payload")
        self.assertFalse((self.home / "vm").exists())
        sums = kvm.parse_sums(self.sh(kvm.ship_probe_command(["scripts/x.py"]), self.env()))
        self.assertEqual(sums, {"scripts/x.py": hashlib.sha256(b"payload").hexdigest()})


class ServerKeyFromEnvTest(unittest.TestCase):
    # A task's environment carries the server's public key as a VALUE
    # (HARNESS_SERVER_PUBKEY); only some setups also set the _FILE form. `runner up --listen`
    # takes either.

    def setUp(self):
        import tempfile
        self._tmp = tempfile.TemporaryDirectory()
        self.saved = {k: kvm.os.environ.pop(k, None)
                      for k in ("HARNESS_SERVER_PUBKEY", "HARNESS_SERVER_PUBKEY_FILE")}
        self.old_vm = kvm.VM_DIR
        kvm.VM_DIR = Path(self._tmp.name)

    def tearDown(self):
        kvm.VM_DIR = self.old_vm
        for k, v in self.saved.items():
            kvm.os.environ.pop(k, None)
            if v is not None:
                kvm.os.environ[k] = v
        self._tmp.cleanup()

    class A:
        server_pubkey_file = ""
        name = "g"

    def test_the_value_form_is_written_to_a_file_for_the_guest(self):
        kvm.os.environ["HARNESS_SERVER_PUBKEY"] = "ed25519:abcdef"
        p = kvm.resolve_server_key_file(self.A())
        self.assertEqual(p.read_text(), "ed25519:abcdef\n")
        self.assertEqual(p.parent, Path(self._tmp.name) / "g")

    def test_the_file_form_wins_over_the_value_form(self):
        f = Path(self._tmp.name) / "k.pub"
        f.write_text("from-file\n")
        kvm.os.environ["HARNESS_SERVER_PUBKEY"] = "from-value"
        kvm.os.environ["HARNESS_SERVER_PUBKEY_FILE"] = str(f)
        self.assertEqual(kvm.resolve_server_key_file(self.A()), f)


class RelayBuildersTest(unittest.TestCase):
    # The tunnel design (docs/superpowers/specs/2026-12-17-sandbox-relay-tunnel-design.md):
    # the pieces `relay up` writes, as pure text, so what a key may do and what no file may
    # carry can be checked without a guest.

    PUB = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLE0"
    LOGIN = "sk-ant-oat01-REAL-LOGIN-TOKEN"

    def test_the_guest_line_is_exactly_restricted_and_forced_to_false(self):
        # `restrict` alone does not stop a command (sshd(8)): the forced command is what makes
        # "this key can run nothing" true.
        self.assertEqual(kvm.relay_authorized_line(self.PUB, tag="guest-1"),
                         'restrict,port-forwarding,command="false",permitopen="127.0.0.1:1",permitlisten="127.0.0.1:1" '
                         f'{self.PUB} kvm-runner-relay:guest-1')

    def test_the_host_line_adds_only_the_one_destination(self):
        self.assertEqual(kvm.relay_authorized_line(self.PUB, tag="guest-1", guest_port=2222),
                         'restrict,port-forwarding,command="false",permitopen="127.0.0.1:2222",permitlisten="127.0.0.1:1" '
                         f'{self.PUB} kvm-runner-relay:guest-1')

    def test_a_key_comment_is_dropped_not_carried(self):
        self.assertEqual(kvm.relay_authorized_line(self.PUB + " me@laptop", tag="t"),
                         kvm.relay_authorized_line(self.PUB, tag="t"))

    def test_only_one_ed25519_public_key_line_is_accepted(self):
        for bad in ("", "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ", "ssh-ed25519", "ssh-ed25519 not base64!",
                    self.PUB + "\n" + self.PUB, self.PUB + "\nssh-ed25519 AAAAAA",
                    "-----BEGIN OPENSSH PRIVATE KEY-----", 'x" ' + self.PUB):
            with self.subTest(pub=bad), self.assertRaises(SystemExit):
                kvm.relay_authorized_line(bad, tag="t")

    def test_the_tag_cannot_add_an_option_or_a_line(self):
        for bad in ("", "a b", 'a"b', "a\nb", "a,b", "../x"):
            with self.subTest(tag=bad), self.assertRaises(SystemExit):
                kvm.relay_authorized_line(self.PUB, tag=bad)

    def test_the_sshd_dropin_only_unlinks_a_stale_socket(self):
        self.assertEqual(kvm.relay_sshd_dropin(), "StreamLocalBindUnlink yes\n")

    TUNNEL = dict(host="host-b", port=2233, relay_key="/k/relay", known_hosts="/k/known_hosts",
                  alias="kvm-runner-guest-1", guest_user="agent",
                  guest_sock="/home/user/.run/relay-claude.sock", home_sock="/run/user/1000/relay/s")

    def test_the_tunnel_is_a_bare_forward_with_its_own_key(self):
        argv = kvm.tunnel_ssh_argv(**self.TUNNEL)
        self.assertEqual(argv[0], "ssh")
        for flag in ("-N", "-T"):
            self.assertIn(flag, argv)
        # The hop to HOST is an explicit ProxyCommand carrying the same key: -J would drop it.
        self.assertNotIn("-J", argv)
        hop = next(a[len("ProxyCommand="):] for a in argv if a.startswith("ProxyCommand="))
        import shlex
        words = shlex.split(hop)
        self.assertEqual(words[0], "ssh")
        self.assertEqual(words[words.index("-i") + 1], "/k/relay")
        self.assertEqual(words[words.index("-W") + 1], "%h:%p")
        self.assertEqual(words[-1], "host-b")
        self.assertIn("UserKnownHostsFile=/k/known_hosts", words)
        self.assertNotIn("-A", words)
        self.assertEqual(argv[argv.index("-p") + 1], "2233")
        self.assertEqual(argv[argv.index("-i") + 1], "/k/relay")
        self.assertEqual(argv[argv.index("-R") + 1], "/home/user/.run/relay-claude.sock:/run/user/1000/relay/s")
        self.assertEqual(argv[-1], "agent@127.0.0.1")
        opts = {argv[i + 1] for i, a in enumerate(argv) if a == "-o"}
        self.assertGreaterEqual(opts, {"ExitOnForwardFailure=yes", "ServerAliveInterval=15",
                                       "ServerAliveCountMax=3", "IdentitiesOnly=yes",
                                       "UserKnownHostsFile=/k/known_hosts",
                                       "HostKeyAlias=kvm-runner-guest-1"})
        # No agent: nothing in the unit is there to answer one, and the key must be the only way in.
        self.assertNotIn("-A", argv)
        self.assertFalse([o for o in opts if o.lower().startswith(("forwardagent", "identityagent"))])

    def test_the_tunnel_refuses_a_relative_or_odd_socket_path(self):
        for key, bad in (("guest_sock", "relative.sock"), ("home_sock", "a:b"), ("guest_sock", "/a\nb")):
            with self.subTest(key=key, bad=bad), self.assertRaises(SystemExit):
                kvm.tunnel_ssh_argv(**{**self.TUNNEL, key: bad})

    RELAY = dict(relay_bin="/opt/h/bin/sandbox-connect-proxy", claude_bin="/home/op/.local/bin/claude",
                 sock="/run/user/1000/kvm-runner-relay/relay.sock",
                 creds="/home/op/.claude/.credentials.json", lock="/run/user/1000/kvm-runner-relay.lock")

    def test_the_relay_unit_is_the_specs_argv_with_no_parent_and_a_private_directory(self):
        unit = kvm.relay_unit_text(**self.RELAY)
        exec_start = next(l for l in unit.splitlines() if l.startswith("ExecStart="))
        self.assertEqual(exec_start,
                         "ExecStart=/opt/h/bin/sandbox-connect-proxy relay --kind claude "
                         "--socket /run/user/1000/kvm-runner-relay/relay.sock "
                         "--upstream https://api.anthropic.com "
                         "--credentials /home/op/.claude/.credentials.json "
                         "--agent-bin /home/op/.local/bin/claude --lock /run/user/1000/kvm-runner-relay.lock")
        self.assertNotIn("--parent-pid", unit)
        self.assertIn("ExecStartPre=/usr/bin/install -d -m 0700 /run/user/1000/kvm-runner-relay", unit)
        self.assertIn("Restart=always", unit)

    def test_relay_up_allow_reaches_the_units_argv(self):
        # The relay's own rules are its default; --allow adds, for an endpoint a new claude calls.
        unit = kvm.relay_unit_text(**self.RELAY, allow="GET /v1/models,POST /v1/files")
        exec_start = next(l for l in unit.splitlines() if l.startswith("ExecStart="))
        self.assertTrue(exec_start.endswith(' --allow "GET /v1/models,POST /v1/files"'), exec_start)
        import shlex
        self.assertEqual(shlex.split(exec_start)[-2:], ["--allow", "GET /v1/models,POST /v1/files"])
        self.assertNotIn("--allow", kvm.relay_unit_text(**self.RELAY))

    def test_a_unit_quotes_what_systemd_would_split_or_expand(self):
        unit = kvm.relay_unit_text(**{**self.RELAY, "sock": "/run/u 1/100%/s"})
        self.assertIn('--socket "/run/u 1/100%%/s"', unit)
        self.assertIn('install -d -m 0700 "/run/u 1/100%%"', unit)
        with self.assertRaises(SystemExit):
            kvm.relay_unit_text(**{**self.RELAY, "sock": "/run/a\nExecStart=/bin/evil"})

    def test_the_tunnel_unit_runs_the_argv_and_restarts(self):
        argv = kvm.tunnel_ssh_argv(**self.TUNNEL)
        unit = kvm.tunnel_unit_text(name="guest-1", argv=argv)
        exec_start = next(l for l in unit.splitlines() if l.startswith("ExecStart="))
        # systemd would expand a bare %h / %p in the ProxyCommand into its own specifiers.
        self.assertIn("-W %%h:%%p", exec_start)
        self.assertNotIn("-W %h:%p", exec_start)
        import shlex
        self.assertEqual(shlex.split(exec_start[len("ExecStart="):].replace("%%", "%").replace("$$", "$")), argv)
        self.assertIn("Restart=always", unit)
        self.assertIn("guest-1", unit)

    def test_no_generated_text_carries_the_login(self):
        # The only credentials path anywhere is the relay's own --credentials, on the operator's machine.
        texts = [kvm.relay_unit_text(**self.RELAY),
                 kvm.tunnel_unit_text(name="guest-1", argv=kvm.tunnel_ssh_argv(**self.TUNNEL)),
                 kvm.relay_guest_script("install", pub=self.PUB, sock="~/.run/relay-claude.sock",
                                        env_text="CLAUDE_CODE_SUBSCRIPTION_TYPE=max\nCLAUDE_CODE_RATE_LIMIT_TIER=tier-x\n"),
                 kvm.relay_guest_script("remove", pub=self.PUB, sock="~/.run/relay-claude.sock")]
        for t in texts:
            for needle in (self.LOGIN, "refreshToken", "accessToken", "oat01"):
                self.assertNotIn(needle, t)
        self.assertEqual([t.count(".credentials.json") for t in texts], [1, 0, 0, 0])

    def test_the_guest_script_takes_only_the_two_plain_variables(self):
        ok = "CLAUDE_CODE_SUBSCRIPTION_TYPE=max\nCLAUDE_CODE_RATE_LIMIT_TIER=default_claude_max_5x\n"
        kvm.relay_guest_script("install", pub=self.PUB, env_text=ok, sock="~/.run/s")
        for bad in (f"CLAUDE_CODE_OAUTH_TOKEN={self.LOGIN}\n", "CLAUDE_CODE_SUBSCRIPTION_TYPE=a b\n",
                    "CLAUDE_CODE_SUBSCRIPTION_TYPE=$(id)\n", "PATH=/x\n", "CLAUDE_CODE_SUBSCRIPTION_TYPE\n"):
            with self.subTest(env=bad), self.assertRaises(SystemExit):
                kvm.relay_guest_script("install", pub=self.PUB, env_text=bad, sock="~/.run/s")
        for bad_args in ({"pub": "", "sock": "~/.run/s"}, {"pub": self.PUB, "sock": ""},
                         {"pub": self.PUB, "sock": "relative"}, {"pub": self.PUB, "sock": "~/a b"}):
            with self.subTest(args=bad_args), self.assertRaises(SystemExit):
                kvm.relay_guest_script("install", env_text=ok, **bad_args)
        with self.assertRaises(SystemExit):
            kvm.relay_guest_script("explode", pub=self.PUB)


class RelayGuestScriptTest(unittest.TestCase):
    # The guest half, run for real in sh against a throwaway HOME: the contract is what it
    # leaves behind, twice over, and that `remove` puts back what was there.

    PUB = RelayBuildersTest.PUB
    ENV = "CLAUDE_CODE_SUBSCRIPTION_TYPE=max\nCLAUDE_CODE_RATE_LIMIT_TIER=tier-x\n"
    SOCK = "~/.run/relay-claude.sock"

    def setUp(self):
        import tempfile
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.root = Path(self._tmp.name)
        self.home = self.root / "home"
        self.dropins = self.root / "sshd_config.d"
        self.home.mkdir()
        self.dropins.mkdir()
        self.reloads = self.root / "reloads"

    def sh(self, action, **kw):
        import os
        import subprocess
        script = kvm.relay_guest_script(action, pub=self.PUB, env_text=self.ENV, sock=self.SOCK, **kw)
        env = {"HOME": str(self.home), "PATH": os.environ["PATH"],
               # No sudo and no real sshd in the test: the drop-in goes to a throwaway directory
               # and the reload is recorded.
               "KVM_RUNNER_RELAY_SUDO": "", "KVM_RUNNER_RELAY_DROPIN_DIR": str(self.dropins),
               "KVM_RUNNER_RELAY_RELOAD": f"echo reload >> {self.reloads}"}
        r = subprocess.run(["sh", "-c", script], env=env, capture_output=True, text=True, timeout=30)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r

    def snapshot(self):
        out = {}
        for p in sorted(self.root.rglob("*")):
            if p.is_file() and p != self.reloads:
                out[str(p.relative_to(self.root))] = (p.read_text(), oct(p.stat().st_mode & 0o777))
        return out

    def line(self):
        return kvm.relay_authorized_line(self.PUB, tag="guest")

    def test_install_with_a_new_key_replaces_the_old_line_not_adds_beside_it(self):
        import os
        import subprocess
        self.sh("install")
        other = self.PUB[:-1] + "1"
        script = kvm.relay_guest_script("install", pub=other, env_text=self.ENV, sock=self.SOCK)
        env = {"HOME": str(self.home), "PATH": os.environ["PATH"], "KVM_RUNNER_RELAY_SUDO": "",
               "KVM_RUNNER_RELAY_DROPIN_DIR": str(self.dropins), "KVM_RUNNER_RELAY_RELOAD": "true"}
        r = subprocess.run(["sh", "-c", script], env=env, capture_output=True, text=True, timeout=30)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual((self.home / ".ssh/authorized_keys").read_text().splitlines(),
                         [kvm.relay_authorized_line(other, tag="guest")])

    def test_install_twice_leaves_one_of_everything(self):
        self.sh("install")
        once = self.snapshot()
        self.sh("install")
        self.assertEqual(self.snapshot(), once)
        ak = (self.home / ".ssh/authorized_keys").read_text()
        self.assertEqual(ak.splitlines(), [self.line()])
        conf = (self.home / ".config/harness/sandbox.conf").read_text()
        self.assertEqual(conf.splitlines(), [f"HARNESS_SANDBOX_RELAY_SOCKET={self.SOCK}"])
        env = self.home / ".config/harness/relay-claude.env"
        self.assertEqual(env.read_text(), self.ENV)
        self.assertEqual(oct(env.stat().st_mode & 0o777), "0o600")
        self.assertEqual((self.dropins / "50-kvm-runner-relay.conf").read_text(), kvm.relay_sshd_dropin())
        self.assertEqual(oct((self.home / ".ssh/authorized_keys").stat().st_mode & 0o777), "0o600")

    def test_remove_puts_back_what_was_there(self):
        (self.home / ".ssh").mkdir(mode=0o700)
        (self.home / ".ssh/authorized_keys").write_text("ssh-ed25519 AAAAMINE me@laptop\n")
        (self.home / ".ssh/authorized_keys").chmod(0o600)
        (self.home / ".config/harness").mkdir(parents=True)
        (self.home / ".config/harness/sandbox.conf").write_text("# mine\nHARNESS_SANDBOX_MEMORY=4g\n")
        before = self.snapshot()
        self.sh("install")
        self.assertNotEqual(self.snapshot(), before)
        self.sh("remove")
        self.assertEqual(self.snapshot(), before)
        self.sh("remove")  # idempotent
        self.assertEqual(self.snapshot(), before)

    def test_remove_deletes_the_socket_the_tunnel_left_but_not_a_plain_file(self):
        # sshd does not unlink a -R socket when the tunnel closes (seen on a real guest), so
        # after `down` it was left as a file nothing listens on.
        import socket
        self.sh("install")
        sock = self.home / ".run/relay-claude.sock"
        s = socket.socket(socket.AF_UNIX)
        s.bind(str(sock))
        s.close()
        self.sh("remove")
        self.assertFalse(sock.exists() or sock.is_symlink())
        sock.write_text("not a socket\n")  # control: a file that is not a socket stays
        self.sh("remove")
        self.assertEqual(sock.read_text(), "not a socket\n")

    def test_reload_tries_sshd_first(self):
        # Arch has only sshd.service, and Debian's sshd.service is an alias of ssh.service.
        # With `ssh` first, every up and down on Arch printed "Unit ssh.service not found".
        script = kvm.relay_guest_script("install", pub=self.PUB, env_text=self.ENV, sock=self.SOCK)
        self.assertIn('"$SUDO systemctl reload sshd || $SUDO systemctl reload ssh"', script)

    def test_remove_on_a_guest_that_never_had_it_changes_nothing(self):
        before = self.snapshot()
        self.sh("remove")
        self.assertEqual(self.snapshot(), before)

    def test_remove_leaves_a_line_it_did_not_add(self):
        # The same key under another restriction is not ours to remove.
        (self.home / ".ssh").mkdir(mode=0o700)
        theirs = f"{self.PUB} someone-elses"
        (self.home / ".ssh/authorized_keys").write_text(theirs + "\n")
        self.sh("install")
        self.sh("remove")
        self.assertEqual((self.home / ".ssh/authorized_keys").read_text(), theirs + "\n")

    def test_install_after_a_changed_socket_setting_replaces_it_not_adds(self):
        self.sh("install")
        script = kvm.relay_guest_script("install", pub=self.PUB, env_text=self.ENV, sock="~/.run/other.sock")
        import os
        import subprocess
        subprocess.run(["sh", "-c", script], check=True, capture_output=True, timeout=30,
                       env={"HOME": str(self.home), "PATH": os.environ["PATH"], "KVM_RUNNER_RELAY_SUDO": "",
                            "KVM_RUNNER_RELAY_DROPIN_DIR": str(self.dropins), "KVM_RUNNER_RELAY_RELOAD": "true"})
        conf = (self.home / ".config/harness/sandbox.conf").read_text()
        self.assertEqual(conf.splitlines(), ["HARNESS_SANDBOX_RELAY_SOCKET=~/.run/other.sock"])

    def test_install_reloads_sshd_and_remove_does_too(self):
        self.sh("install")
        self.sh("remove")
        self.assertEqual(self.reloads.read_text().splitlines(), ["reload", "reload"])


    def test_files_are_the_agents_when_the_admin_account_is_another_one(self):
        # --no-agent-sudo: the admin account is not the agent. The tunnel logs in as the agent
        # and the wrapper runs as it, so the files must be its own, not the admin's.
        import os
        import subprocess
        shim = self.root / "sudo"
        log = self.root / "sudo.log"
        # Only the `-H -u <agent>` call carries three options to drop; the root part's
        # `sudo tee <path>` has one argument, and `shift 3` there exits dash (CI's sh)
        # while bash merely fails the shift and carries on.
        shim.write_text(f'#!/bin/sh\necho "$@" >> {log}\n[ "$1" = -H ] && shift 3\nexec "$@"\n')
        shim.chmod(0o755)
        script = kvm.relay_guest_script("install", pub=self.PUB, env_text=self.ENV, sock=self.SOCK,
                                        agent_user="someone-else")
        subprocess.run(["sh", "-c", script], check=True, capture_output=True, timeout=30,
                       env={"HOME": str(self.home), "PATH": os.environ["PATH"],
                            "KVM_RUNNER_RELAY_SUDO": str(shim),
                            "KVM_RUNNER_RELAY_DROPIN_DIR": str(self.dropins),
                            "KVM_RUNNER_RELAY_RELOAD": "true"})
        calls = log.read_text().splitlines()
        # The user files through `sudo -H -u <agent> sh -c`, then the root part's own sudo calls.
        self.assertTrue(calls[0].startswith("-H -u someone-else sh -c "), calls)
        self.assertIn(self.line(), (self.home / ".ssh/authorized_keys").read_text())
        self.assertIn(f"tee {self.dropins}/50-kvm-runner-relay.conf", calls)
        self.assertTrue((self.dropins / "50-kvm-runner-relay.conf").is_file())

    def test_the_agent_user_is_a_plain_account_name(self):
        for bad in ("a b", "a;b", "-x", "A", "a\nb"):
            with self.subTest(user=bad), self.assertRaises(SystemExit):
                kvm.relay_guest_script("install", pub=self.PUB, env_text=self.ENV, sock=self.SOCK, agent_user=bad)


class RelayGuestCommandTest(unittest.TestCase):
    # The internal subcommand `relay up|down` runs on HOST through --on.

    PUB = RelayBuildersTest.PUB

    def test_it_runs_the_script_as_the_admin_account_and_nothing_else(self):
        calls = []
        real = kvm.admin_sh
        kvm.admin_sh = lambda args, script, **kw: calls.append(script)
        self.addCleanup(setattr, kvm, "admin_sh", real)
        ns = type("A", (), dict(action="install", pub=self.PUB, sock="~/.run/s",
                                env="CLAUDE_CODE_SUBSCRIPTION_TYPE=max,CLAUDE_CODE_RATE_LIMIT_TIER=tier-x"))
        self.assertEqual(kvm.cmd_relay_guest(ns), 0)
        self.assertEqual(len(calls), 1)
        self.assertIn("CLAUDE_CODE_RATE_LIMIT_TIER=tier-x\n", calls[0])
        self.assertIn(f'AGENT={kvm.GUEST_USER}', calls[0])

    def test_a_token_in_env_is_refused_before_anything_runs(self):
        calls = []
        real = kvm.admin_sh
        kvm.admin_sh = lambda *a, **kw: calls.append(1)
        self.addCleanup(setattr, kvm, "admin_sh", real)
        ns = type("A", (), dict(action="install", pub=self.PUB, sock="~/.run/s",
                                env="CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-x"))
        with self.assertRaises(SystemExit):
            kvm.cmd_relay_guest(ns)
        self.assertEqual(calls, [])

    def test_the_parser_knows_it_and_the_help_does_not_list_it(self):
        import subprocess
        out = subprocess.run([sys.executable, str(HERE / "kvm-runner.py"), "--help"],
                             capture_output=True, text=True, timeout=30).stdout
        self.assertNotIn("SUPPRESS", out)
        self.assertEqual([l for l in out.splitlines() if l.startswith("    relay-guest")], [])
        r = subprocess.run([sys.executable, str(HERE / "kvm-runner.py"), "relay-guest", "install"],
                           capture_output=True, text=True, timeout=30)
        self.assertEqual(r.returncode, 2)
        self.assertIn("--pub", r.stderr)


class RelayCommandTest(unittest.TestCase):
    # `relay up|down|status` against a fake world: HOST is a throwaway HOME the HOST script is
    # really run against, the guest half and systemctl are recorded, and the operator's own HOME
    # holds a login and a key whose bytes must not reach anything.

    PRIVATE = "-----BEGIN OPENSSH PRIVATE KEY-----\nPRIVATE-KEY-MARKER\n-----END OPENSSH PRIVATE KEY-----\n"
    LOGIN = "LOGIN-TOKEN-MARKER"

    def setUp(self):
        import os
        import tempfile
        from unittest import mock
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        root = Path(self._tmp.name)
        self.me, self.host_home, self.bin = root / "me", root / "host", root / "bin"
        for d in (self.me / ".claude", self.host_home, self.bin, self.me / "tools"):
            d.mkdir(parents=True)
        (self.me / ".claude/.credentials.json").write_text('{"claudeAiOauth":{"accessToken":"%s"}}' % self.LOGIN)
        (self.bin / "sandbox-connect-proxy").write_text("#!/bin/sh\n")
        real = self.me / "tools" / "claude-9.9.9"
        real.write_text("#!/bin/sh\n")
        real.chmod(0o755)
        (self.me / "tools" / "claude").symlink_to(real)
        self.host_user = "user"
        env = {"HOME": str(self.me), "XDG_RUNTIME_DIR": str(root / "run"),
               "PATH": f"{self.me / 'tools'}{os.pathsep}{os.environ['PATH']}"}
        p = mock.patch.dict(os.environ, env)
        p.start()
        self.addCleanup(p.stop)
        import types
        self.args = types.SimpleNamespace(on="host-b", name="guest-1", port=2233, ssh_key="~/guest_key",
                                          ssh_agent=False, bin_dir=str(self.bin), relay_key="",
                                          dry_run=False, rcmd="up", allow="")
        self.fx = self.Fx(self)

    class Fx(kvm.RelayFx):
        def __init__(self, t, dry=False):
            super().__init__(dry)
            self.t, self.calls, self.said, self.check_rc = t, [], [], 0
            self.spec_rc = 0
            self.login_plan = "CLAUDE_CODE_SUBSCRIPTION_TYPE=max\nCLAUDE_CODE_RATE_LIMIT_TIER=tier-x\n"

        def say(self, text):
            self.said.append(text)

        def sleep(self, seconds):
            pass

        def run(self, argv, *, stdin=None, check=True, capture=False, read_only=False):
            import os
            import subprocess
            if self.dry and not read_only:
                return super().run(argv, stdin=stdin, check=check, capture=capture, read_only=read_only)
            self.calls.append((list(argv), stdin))
            done = lambda rc=0, out="": subprocess.CompletedProcess(argv, rc, out, "")
            if argv[0] == "ssh-keygen":
                key = Path(argv[argv.index("-f") + 1])
                key.write_text(self.t.PRIVATE)
                pub = RelayBuildersTest.PUB if key.name.endswith("guest-1") or "guest-" not in key.name \
                    else RelayBuildersTest.PUB[:-1] + "1"
                Path(str(key) + ".pub").write_text(pub + " kvm-runner-relay\n")
                return done()
            if argv[0] == "ssh" and argv[-2:] == ["id", "-un"]:
                return done(0, self.t.host_user + "\n")
            if argv[0] == "ssh":
                r = subprocess.run(["sh", "-s"], input=stdin, text=True, capture_output=True,
                                   env={"HOME": str(self.t.host_home), "PATH": os.environ["PATH"]})
                assert r.returncode == 0, r.stderr
                return done()
            if "relay-guest" in argv:
                return done(self.check_rc if "check" in argv else 0)
            if argv[0] == "systemctl" and "is-active" in argv:
                return done(0, "active\n")
            if argv[0] == "journalctl":
                return done(0, "relay: ran /x/claude auth status (<nil>)\n")
            if "inject_auth.py" in argv[1:2][0] if len(argv) > 1 else False:
                return done(0, self.login_plan)
            if argv[1:2] == ["inject-allow-spec"]:
                return done(self.spec_rc, "" if self.spec_rc == 0 else "inject-allow-spec: \"GET\": not METHOD /PREFIX\n")
            if argv[1:2] == ["relay-health"] or argv[0].endswith("sandbox-connect-proxy"):
                return done(self.check_rc)
            return done()

        def all_text(self):
            return "\n".join([*self.said, *(" ".join(a) + "\n" + (i or "") for a, i in self.calls)])

    def host_ak(self):
        return self.host_home / ".ssh/authorized_keys"

    def unit_files(self):
        d = self.me / ".config/systemd/user"
        return sorted(p.name for p in d.glob("*")) if d.exists() else []

    def guest_calls(self, action):
        return [a for a, _ in self.fx.calls if "relay-guest" in a and action in a]

    def test_dry_run_lists_the_steps_in_order_and_changes_nothing(self):
        fx = self.Fx(self, dry=True)
        self.assertEqual(kvm.relay_up(self.args, fx), 0)
        text = "\n".join(fx.said)
        order = [text.index(k) for k in ("ssh-keygen", "would run: ssh host-b sh -s", "relay-guest install",
                                          "kvm-runner-relay.service:", "kvm-runner-tunnel-guest-1.service:",
                                          "enable --now kvm-runner-relay.service")]
        self.assertEqual(order, sorted(order))
        self.assertIn('restrict,port-forwarding,command="false",permitopen="127.0.0.1:2233",permitlisten="127.0.0.1:1"', text)
        self.assertEqual(self.unit_files(), [])
        self.assertFalse(self.host_ak().exists())
        self.assertFalse((self.me / ".config/harness/kvm-runner").exists())
        # Only the three read-only runs happened for real: HOST's account name, what the relay
        # binary knows, and the login's plan.
        self.assertEqual([a for a, _ in fx.calls][0], ["ssh", "host-b", "id", "-un"])
        self.assertEqual([a[0] for a, _ in fx.calls][1:], [str(self.bin / "sandbox-connect-proxy"), sys.executable])

    def relay_unit_text(self):
        return (self.me / ".config/systemd/user/kvm-runner-relay.service").read_text()

    def test_up_allow_is_checked_by_the_relay_binary_then_written(self):
        import types
        args = types.SimpleNamespace(**{**vars(self.args), "allow": "GET /v1/models"})
        self.assertEqual(kvm.relay_up(args, self.fx), 0)
        spec = [a for a, _ in self.fx.calls if a[1:2] == ["inject-allow-spec"]]
        self.assertEqual(spec, [[str(self.bin / "sandbox-connect-proxy"), "inject-allow-spec", "GET /v1/models", "web-search=on"]])
        self.assertIn('--allow "GET /v1/models"', self.relay_unit_text())
        # The unit serves every guest: a later up naming no rules drops them, and says so.
        self.fx.said.clear()
        self.assertEqual(kvm.relay_up(self.args, self.fx), 0)
        self.assertNotIn("--allow", self.relay_unit_text())
        self.assertTrue(any("dropped for every guest" in x for x in self.fx.said), self.fx.said)

    def test_up_refuses_an_allow_the_relay_binary_refuses(self):
        import types
        args = types.SimpleNamespace(**{**vars(self.args), "allow": "GET"})
        self.fx.spec_rc = 2
        with self.assertRaises(SystemExit):
            kvm.relay_up(args, self.fx)
        self.assertEqual(self.unit_files(), [], "a unit was written that would crash-loop the relay")

    def test_up_refuses_a_relay_binary_that_does_not_read_bodies(self):
        # No --allow: the call is made all the same, and an old binary answers it with its usage.
        self.fx.spec_rc = 2
        with self.assertRaises(SystemExit):
            kvm.relay_up(self.args, self.fx)
        self.assertEqual(self.unit_files(), [])
        spec = [a[1:] for a, _ in self.fx.calls if a[1:2] == ["inject-allow-spec"]]
        self.assertEqual(spec, [["inject-allow-spec", "", "web-search=on"]])
        self.fx.spec_rc = 0  # the control
        self.assertEqual(kvm.relay_up(self.args, self.fx), 0)

    def test_up_installs_both_halves_and_starts_the_units(self):
        self.assertEqual(kvm.relay_up(self.args, self.fx), 0)
        self.assertEqual(self.host_ak().read_text().splitlines(),
                         [kvm.relay_authorized_line(RelayBuildersTest.PUB, tag="guest-1", guest_port=2233)])
        self.assertEqual(oct(self.host_ak().stat().st_mode & 0o777), "0o600")
        self.assertEqual(self.unit_files(), ["kvm-runner-relay.service", "kvm-runner-tunnel-guest-1.service"])
        install = self.guest_calls("install")[0]
        self.assertEqual(install[install.index("--env") + 1],
                         "CLAUDE_CODE_SUBSCRIPTION_TYPE=max,CLAUDE_CODE_RATE_LIMIT_TIER=tier-x")
        self.assertEqual(install[install.index("--pub") + 1], RelayBuildersTest.PUB)
        self.assertEqual(install[install.index("--on") + 1], "host-b")
        sysctl = [a for a, _ in self.fx.calls if a[0] == "systemctl"]
        self.assertEqual([a[2:] for a in sysctl if a[2] == "enable"],
                         [["enable", "--now", "kvm-runner-relay.service"],
                          ["enable", "--now", "kvm-runner-tunnel-guest-1.service"]])
        self.assertTrue(self.guest_calls("check"))

    def test_up_twice_adds_no_second_line_and_restarts_nothing(self):
        kvm.relay_up(self.args, self.fx)
        before = self.host_ak().read_text()
        n = len([a for a, _ in self.fx.calls if a[0] == "systemctl" and "restart" in a])
        kvm.relay_up(self.args, self.fx)
        self.assertEqual(self.host_ak().read_text(), before)
        self.assertEqual(len(before.splitlines()), 1)
        self.assertEqual(len([a for a, _ in self.fx.calls if a[0] == "systemctl" and "restart" in a]), n)

    def test_a_changed_unit_is_restarted_because_enable_now_would_not(self):
        # `enable --now` leaves a running unit running: a tunnel whose argv changed would keep
        # the old one until something else restarted it.
        d = self.me / ".config/systemd/user"
        d.mkdir(parents=True)
        (d / "kvm-runner-tunnel-guest-1.service").write_text("[Service]\nExecStart=/old\n")
        kvm.relay_up(self.args, self.fx)
        restarts = [a[-1] for a, _ in self.fx.calls if a[0] == "systemctl" and "restart" in a]
        self.assertIn("kvm-runner-tunnel-guest-1.service", restarts)

    def test_each_guest_gets_its_own_key_and_a_changed_port_replaces_its_line(self):
        import types
        kvm.relay_up(self.args, self.fx)
        other = types.SimpleNamespace(**{**vars(self.args), "name": "guest-2", "port": 2244})
        kvm.relay_up(other, self.fx)
        keys = sorted(p.name for p in (self.me / ".config/harness/kvm-runner").glob("relay_ed25519-*")
                      if not p.name.endswith(".pub"))
        self.assertEqual(keys, ["relay_ed25519-guest-1", "relay_ed25519-guest-2"])
        lines = self.host_ak().read_text().splitlines()
        self.assertEqual(len(lines), 2)
        # sshd stops at the first line a key matches, so two guests on one key would share the
        # first line's permitopen: the keys in the two lines must differ.
        self.assertEqual(len({l.split()[-2] for l in lines}), 2, lines)
        moved = types.SimpleNamespace(**{**vars(self.args), "port": 2255})
        kvm.relay_up(moved, self.fx)
        lines = self.host_ak().read_text().splitlines()
        self.assertEqual(len(lines), 2, lines)
        self.assertEqual([l for l in lines if "guest-1" in l],
                         [kvm.relay_authorized_line(RelayBuildersTest.PUB, tag="guest-1", guest_port=2255)])

    def test_the_guest_account_is_hosts_not_the_operators(self):
        kvm.relay_up(self.args, self.fx)
        tunnel = (self.me / ".config/systemd/user/kvm-runner-tunnel-guest-1.service").read_text()
        self.assertIn("user@127.0.0.1", tunnel)
        self.assertIn("/home/user/.run/relay-claude.sock", tunnel)
        self.assertEqual(self.guest_calls("install")[0][self.guest_calls("install")[0].index("--sock") + 1],
                         "/home/user/.run/relay-claude.sock")

    def test_the_relay_unit_names_claude_as_found_and_shares_the_wrappers_lock(self):
        import os
        kvm.relay_up(self.args, self.fx)
        unit = (self.me / ".config/systemd/user/kvm-runner-relay.service").read_text()
        self.assertIn(f"--agent-bin {self.me / 'tools' / 'claude'} ", unit + " ")
        self.assertNotIn("claude-9.9.9", unit)
        run = os.environ["XDG_RUNTIME_DIR"]
        self.assertIn(f"--lock {run}/harness-sandbox-relay-{os.getuid()}.lock", unit)

    def test_down_removes_the_line_up_added_even_after_the_port_changed(self):
        import types
        kvm.relay_up(self.args, self.fx)
        moved = types.SimpleNamespace(**{**vars(self.args), "port": 2255, "rcmd": "down"})
        kvm.relay_down(moved, self.fx)
        self.assertFalse(self.host_ak().exists())

    def test_down_restores_host_byte_for_byte(self):
        (self.host_home / ".ssh").mkdir(mode=0o700)
        mine = "ssh-ed25519 AAAAMINE me@laptop\n"
        self.host_ak().write_text(mine)
        self.host_ak().chmod(0o600)
        kvm.relay_up(self.args, self.fx)
        self.assertNotEqual(self.host_ak().read_text(), mine)
        self.args.rcmd = "down"
        self.assertEqual(kvm.relay_down(self.args, self.fx), 0)
        self.assertEqual(self.host_ak().read_text(), mine)
        self.assertEqual(self.unit_files(), [])
        self.assertTrue(self.guest_calls("remove"))
        disabled = [a[3:] for a, _ in self.fx.calls if a[0] == "systemctl" and "disable" in a]
        self.assertEqual(disabled, [["--now", "kvm-runner-tunnel-guest-1.service"], ["--now", "kvm-runner-relay.service"]])

    def test_down_with_nothing_on_host_leaves_no_file(self):
        kvm.relay_up(self.args, self.fx)
        self.args.rcmd = "down"
        kvm.relay_down(self.args, self.fx)
        self.assertFalse(self.host_ak().exists())

    def test_down_keeps_the_relay_while_another_guest_uses_it(self):
        kvm.relay_up(self.args, self.fx)
        import types
        other = types.SimpleNamespace(**{**vars(self.args), "name": "guest-2", "port": 2244})
        kvm.relay_up(other, self.fx)
        self.args.rcmd = "down"
        kvm.relay_down(self.args, self.fx)
        self.assertEqual(self.unit_files(), ["kvm-runner-relay.service", "kvm-runner-tunnel-guest-2.service"])
        self.assertEqual(len(self.host_ak().read_text().splitlines()), 1)  # guest-2's line stays

    def test_a_failed_down_step_is_reported_and_the_rest_still_runs(self):
        kvm.relay_up(self.args, self.fx)
        real = self.fx.run
        def failing(argv, **kw):
            if "relay-guest" in argv and "remove" in argv:
                raise SystemExit(1)
            return real(argv, **kw)
        self.fx.run = failing
        self.args.rcmd = "down"
        with self.assertRaises(SystemExit):
            kvm.relay_down(self.args, self.fx)
        self.assertFalse(self.host_ak().exists())  # HOST's line was still removed
        self.assertEqual(self.unit_files(), [])

    def test_a_token_among_the_plan_variables_stops_before_anything_changes(self):
        self.fx.login_plan = f"CLAUDE_CODE_OAUTH_TOKEN={self.LOGIN}\n"
        with self.assertRaises(SystemExit):
            kvm.relay_up(self.args, self.fx)
        self.assertFalse(self.host_ak().exists())
        self.assertEqual(self.unit_files(), [])
        self.assertEqual(self.guest_calls("install"), [])

    def test_up_fails_loudly_when_the_guest_never_answers(self):
        self.fx.check_rc = 1
        with self.assertRaises(SystemExit):
            kvm.relay_up(self.args, self.fx)
        self.assertGreater(len(self.guest_calls("check")), 1)

    def test_nothing_carries_the_login_or_the_private_key(self):
        kvm.relay_up(self.args, self.fx)
        self.args.rcmd = "status"
        kvm.relay_status(self.args, self.fx)
        self.args.rcmd = "down"
        kvm.relay_down(self.args, self.fx)
        blob = self.fx.all_text()
        for unit in (self.me / ".config/systemd/user").glob("*"):
            blob += unit.read_text()
        for needle in (self.LOGIN, "PRIVATE-KEY-MARKER", "BEGIN OPENSSH PRIVATE KEY"):
            self.assertNotIn(needle, blob)

    def test_ssh_agent_reaches_only_the_guest_steps(self):
        self.args.ssh_agent = True
        kvm.relay_up(self.args, self.fx)
        self.assertIn("--ssh-agent", self.guest_calls("install")[0])
        host = [a for a, _ in self.fx.calls if a[0] == "ssh"]
        self.assertTrue(host and all("-A" not in a for a in host), host)
        tunnel = (self.me / ".config/systemd/user/kvm-runner-tunnel-guest-1.service").read_text()
        self.assertNotIn("-A ", tunnel)

    def test_status_reports_units_both_sockets_and_the_last_refresh(self):
        self.args.rcmd = "status"
        self.assertEqual(kvm.relay_status(self.args, self.fx), 0)
        said = "\n".join(self.fx.said)
        self.assertIn("kvm-runner-relay.service: active", said)
        self.assertIn("kvm-runner-tunnel-guest-1.service: active", said)
        self.assertIn("relay answers here", said)
        self.assertIn("reaches the relay: yes", said)
        self.assertIn("auth status", said)
        self.fx.check_rc = 1
        self.fx.said.clear()
        kvm.relay_status(self.args, self.fx)
        self.assertIn("reaches the relay: NO", "\n".join(self.fx.said))

    def test_it_needs_on_and_is_not_rerun_on_host_as_a_whole(self):
        import io
        from contextlib import redirect_stderr
        self.args.on = ""
        with self.assertRaises(SystemExit), redirect_stderr(io.StringIO()) as err:
            kvm.relay_up(self.args, self.fx)
        self.assertIn("--on HOST", err.getvalue())
        # Through main(): relay is dispatched before the --on branch, which would ship the whole
        # command to HOST and run it there, where there is no login.
        seen = []
        real_on, real_relay = kvm.cmd_on, kvm.cmd_relay
        kvm.cmd_on = lambda *a, **k: seen.append("on") or 0
        kvm.cmd_relay = lambda a, *x: seen.append("relay") or 0
        old = sys.argv
        sys.argv = ["kvm-runner.py", "--on", "host-b", "--name", "g", "relay", "up", "--dry-run"]
        try:
            kvm.main()
        finally:
            kvm.cmd_on, kvm.cmd_relay, sys.argv = real_on, real_relay, old
        self.assertEqual(seen, ["relay"])


class GuestKeyLocationTest(unittest.TestCase):
    """The key kvm-runner makes for a guest lives where the harness keeps its own files
    (~/.config/harness), not in ~/.ssh, which is ssh's. A key it generates is a file of ours."""

    def test_the_default_key_is_under_the_harness_config_directory(self):
        key = Path(kvm.DEFAULT_SSH_KEY).expanduser()
        self.assertEqual(key.parent, Path("~/.config/harness/kvm-runner").expanduser())
        self.assertNotIn(".ssh", key.parts)

    def test_the_parser_defaults_to_that_key_and_prints_it(self):
        import contextlib, io, os
        old, cols = kvm.sys.argv, os.environ.get("COLUMNS")
        kvm.sys.argv = ["kvm-runner.py", "--help"]
        os.environ["COLUMNS"] = "400"
        out = io.StringIO()
        try:
            with contextlib.redirect_stdout(out), self.assertRaises(SystemExit) as cm:
                kvm.main()
        finally:
            kvm.sys.argv = old
            if cols is None:
                os.environ.pop("COLUMNS", None)
            else:
                os.environ["COLUMNS"] = cols
        self.assertEqual(cm.exception.code, 0)
        self.assertIn(f"(default: {kvm.DEFAULT_SSH_KEY})", out.getvalue())

    def _generate(self, key):
        import types
        made = []

        def fake_run(argv, **kw):
            made.append(argv)
            Path(argv[argv.index("-f") + 1]).write_text("private")

        real = kvm.run
        kvm.run = fake_run
        try:
            kvm.ensure_ssh_key(types.SimpleNamespace(ssh_key=str(key), name="g"))
        finally:
            kvm.run = real
        return made

    def test_a_new_key_directory_is_private(self):
        import tempfile
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp) / ".config" / "harness"
            base.mkdir(parents=True)
            base.chmod(0o755)
            key = base / "kvm-runner" / "guest_ed25519"
            self.assertEqual(len(self._generate(key)), 1)
            self.assertEqual(oct(key.parent.stat().st_mode & 0o777), "0o700")

    def test_an_existing_key_directory_is_left_as_it_is(self):
        # Positive control for the one above: only a directory this call made is tightened.
        import tempfile
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "kvm-runner"
            d.mkdir()
            d.chmod(0o755)
            self._generate(d / "guest_ed25519")
            self.assertEqual(oct(d.stat().st_mode & 0o777), "0o755")

    def test_a_key_that_exists_is_not_regenerated(self):
        import tempfile
        with tempfile.TemporaryDirectory() as tmp:
            key = Path(tmp) / "k"
            key.write_text("mine")
            self.assertEqual(self._generate(key), [])
            self.assertEqual(key.read_text(), "mine")



class ShippedScriptsTest(unittest.TestCase):
    """The scripts kvm-runner.py ships to HOST (SHIPPED_SCRIPTS) are all HOST
    gets: a scripts/ module one of them imports and the set does not name
    breaks every command run there. 9da64584 made agent_presets import daemon,
    which was not shipped, and `runner update` of a KVM slot died with
    ModuleNotFoundError (2026-12-22)."""

    ROOT = HERE.parent.parent

    def test_every_scripts_module_a_shipped_script_imports_is_shipped(self):
        import ast
        shipped = set(kvm.SHIPPED_SCRIPTS)
        local = {p.stem: p.relative_to(self.ROOT).as_posix()
                 for p in (self.ROOT / "scripts").glob("*.py")}
        for rel in shipped:
            if not rel.endswith(".py"):
                continue
            tree = ast.parse((self.ROOT / rel).read_text(encoding="utf-8"))
            for node in ast.walk(tree):
                names = []
                if isinstance(node, ast.Import):
                    names = [a.name.split(".")[0] for a in node.names]
                elif isinstance(node, ast.ImportFrom) and node.level == 0 and node.module:
                    names = [node.module.split(".")[0]]
                for n in names:
                    if n in local:
                        self.assertIn(local[n], shipped, f"{rel} imports {n}, which is not shipped")

    def test_the_shipped_set_runs_on_its_own(self):
        # The same files in the same layout and nothing else, as on HOST.
        import shutil, subprocess, tempfile
        with tempfile.TemporaryDirectory() as d:
            for rel in kvm.SHIPPED_SCRIPTS:
                dst = Path(d) / rel
                dst.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(self.ROOT / rel, dst)
            r = subprocess.run([sys.executable, "-I", str(Path(d) / "scripts/kvm-runner/kvm-runner.py"), "--help"],
                               capture_output=True, text=True, cwd=d, timeout=60)
            self.assertEqual(r.returncode, 0, r.stderr)

    def test_the_guest_kit_carries_what_agent_presets_imports(self):
        files = [(Path("/x") / rel, rel) for rel in kvm.SHIPPED_SCRIPTS] + \
                [(Path("/x/e"), "scripts/sandbox/exec-in-podman.sh"), (Path("/x/k"), "keys/k")]
        kit = {rel for _, rel in kvm.sandbox_kit(files)}
        self.assertTrue({"scripts/agent_presets.py", "scripts/binpaths.py",
                         "scripts/sandbox/exec-in-podman.sh"} <= kit, kit)
        self.assertNotIn("keys/k", kit)



class UpdateRefreshesPresetsTest(unittest.TestCase):
    """`runner update` expands the presets into the slot's launch file again.
    It only provisioned and restarted, so the launch kept the expansion of its
    `runner up`: a slot written before the exec-place change ran its sandbox-* profiles with no
    isolation declared after the exec-place change, and exec_run ran on the
    guest's host. The update entry names one agent (--agent bash), so the list
    comes from what `runner up` recorded, or from the launch itself."""

    class A:
        agent = "bash"   # what the roots file's update entry names
        slot = "bash"

    OLD_PROFILES = '[{"name": "sandbox-claude", "bin": "/home/user/harness/scripts/sandbox/claude-in-podman.sh"}, {"name": "sandbox-bash", "bin": "/home/user/harness/scripts/sandbox/bash-in-podman.sh"}]'

    def old_launch(self, default_bin="bash"):
        argv = [f"{kvm.GUEST_BIN}/agent-runner", "--shutdown-file", "/r/agent-runner-bash.shutdown",
                "--agent-bin", default_bin, "--agent-interactive-argv", "{args}",
                "--agent-profiles", self.OLD_PROFILES,
                "--listen", "ws:0.0.0.0:7541", "--hostname", "guest1", "--roots-file", "/r/roots.json"]
        return kvm.launch_text("export TERM=xterm-256color\n", "/r/agent-runner-bash", argv)

    def test_the_presets_are_replaced_and_everything_else_is_kept(self):
        a = self.A()
        a.agent = "bash,sandbox-claude,sandbox-bash"
        new = kvm.refreshed_launch(self.old_launch(), kvm.runner_flags(a))
        head, argv = kvm.launch_exec_argv(new)
        self.assertIn("export TERM=xterm-256color", head)
        self.assertEqual(argv.count("--agent-profiles"), 1)
        flags = dict(zip(argv[1::2], argv[2::2]))
        profiles = json.loads(flags["--agent-profiles"])
        self.assertEqual([p["name"] for p in profiles], ["sandbox-claude", "sandbox-bash"])
        self.assertTrue(all(p["isolated"] is True and p["execEntry"] for p in profiles))
        for kept in ("--shutdown-file", "--listen", "--hostname", "--roots-file"):
            self.assertIn(kept, argv)
        self.assertEqual(argv[0], f"{kvm.GUEST_BIN}/agent-runner")
        # the presets sit where the old ones were: before the link and the rest
        self.assertLess(argv.index("--agent-bin"), argv.index("--listen"))

    def test_the_agent_list_is_read_back_from_a_launch_without_a_record(self):
        self.assertEqual(kvm.launch_agent_names(self.old_launch()), ["bash", "sandbox-claude", "sandbox-bash"])
        # a sandbox-* default runs its wrapper, whose name is not the preset's
        self.assertIsNone(kvm.launch_agent_names(self.old_launch("/home/user/harness/scripts/sandbox/claude-in-podman.sh")))

    def test_runner_up_records_the_agent_list(self):
        script = kvm.runner_up_script("/r/agent-runner-bash", "bash", "/r/roots.json", "{}\n", "#!/bin/bash\n",
                                      "u.service", "[Unit]\n", rewrite_roots=False, agents="bash,sandbox-bash")
        self.assertIn("printf '%s\\n' bash,sandbox-bash > /r/agent-runner-bash.agents", script)
        self.assertLess(script.index(".launch <<'LAUNCH'"), script.index(".agents"))

    def _update(self, launch, record="", image_rc=0):
        scripts = []
        self.synced = []
        saved = {n: getattr(kvm, n) for n in ("cmd_provision", "guest_sh", "ship_files", "_sync")}
        self.addCleanup(lambda: [setattr(kvm, n, f) for n, f in saved.items()])

        def guest_sh(a, s, **kw):
            scripts.append(s)
            if kw.get("capture"):
                return subprocess.CompletedProcess([], 0, stdout=f"{launch}{kvm._LAUNCH_SPLIT}\n{record}", stderr="")
            if "build.sh --if-changed" in s:
                return subprocess.CompletedProcess([], image_rc, stdout="", stderr="")
            return subprocess.CompletedProcess([], 0, stdout="", stderr="")
        kvm.cmd_provision = lambda a: 0
        kvm.guest_sh = guest_sh
        kvm.ship_files = lambda a, cmd: [(Path("/x/e"), "scripts/sandbox/exec-in-podman.sh")]

        def sync(a, label, dest, files):
            self.synced.append((label, dest, [rel for _, rel in files]))
            scripts.append(f"SYNC {label}")
        kvm._sync = sync
        self.scripts = scripts
        with redirect_stdout(io.StringIO()) as out:
            self.assertEqual(kvm.cmd_runner_update(self.A()), 0)
        return scripts, out.getvalue()

    def test_update_of_a_sandbox_slot_refreshes_the_image_between_kit_and_restart(self):
        scripts, _ = self._update(self.old_launch(), record="bash,sandbox-bash\n")
        at = [next(i for i, s in enumerate(scripts) if n in s)
              for n in ("SYNC kit", "build.sh --if-changed", "systemctl --user restart")]
        self.assertEqual(at, sorted(at))

    def test_a_failed_image_leaves_the_slot_running(self):
        with self.assertRaises(SystemExit), mock.patch("sys.stderr", io.StringIO()):
            self._update(self.old_launch(), record="bash,sandbox-bash\n", image_rc=1)
        self.assertTrue([s for s in self.scripts if "build.sh --if-changed" in s])
        self.assertFalse([s for s in self.scripts if "systemctl --user restart" in s])

    def test_update_rewrites_the_launch_before_the_restart_and_records_the_list(self):
        scripts, out = self._update(self.old_launch())
        writes = [s for s in scripts if ".launch.new" in s]
        self.assertEqual(len(writes), 1, out)
        self.assertIn('"isolated": true', writes[0])
        self.assertIn("> /home/user/.run/agent-runner-bash.agents".replace("/home/user/.run", kvm.GUEST_RUN), writes[0])
        self.assertLess(scripts.index(writes[0]), next(i for i, s in enumerate(scripts) if "systemctl --user restart" in s))

    def test_update_follows_the_record_over_the_entry(self):
        scripts, out = self._update(self.old_launch(), record="bash,sandbox-bash\n")
        write = next(s for s in scripts if ".launch.new" in s)
        names = [p["name"] for p in json.loads(dict(zip(*[iter(kvm.launch_exec_argv(
            write.split("<<'LAUNCH'\n", 1)[1].split("LAUNCH\n", 1)[0])[1][1:])]*2))["--agent-profiles"])]
        self.assertEqual(names, ["sandbox-bash"])
        self.assertNotIn(".agents", write.split("LAUNCH\n", 1)[1], "a recorded list is not written again")

    def test_an_unknown_list_keeps_the_launch_and_says_so(self):
        scripts, out = self._update(self.old_launch("/home/user/harness/scripts/sandbox/claude-in-podman.sh"))
        self.assertFalse([s for s in scripts if ".launch.new" in s])
        self.assertIn("NOT re-expanded", out)
        self.assertTrue([s for s in scripts if "systemctl --user restart" in s], "the update still restarts")
        self.assertEqual(self.synced, [], "an unknown list sends no kit")

    def test_a_sandbox_slot_gets_the_kit_again_before_the_restart(self):
        # The refreshed launch names exec-in-podman.sh; a kit from an older
        # `sandbox` run lacks it, and exec failed with "no such file".
        scripts, _ = self._update(self.old_launch())
        self.assertEqual(self.synced, [("kit", kvm.GUEST_KIT, ["scripts/sandbox/exec-in-podman.sh"])])
        self.assertLess(scripts.index("SYNC kit"), next(i for i, s in enumerate(scripts) if "systemctl --user restart" in s))

    def test_a_slot_with_no_sandbox_profile_gets_no_kit(self):
        self._update(self.old_launch(), record="bash\n")
        self.assertEqual(self.synced, [])


if __name__ == "__main__":
    unittest.main()
