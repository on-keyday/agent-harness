"""Offline checks for kvm-runner.py's domain definitions (no libvirt needed)."""
import importlib.util
import sys
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location("kvm_runner", HERE / "kvm-runner.py")
kvm = importlib.util.module_from_spec(_spec)
sys.modules["kvm_runner"] = kvm
_spec.loader.exec_module(kvm)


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


if __name__ == "__main__":
    unittest.main()
