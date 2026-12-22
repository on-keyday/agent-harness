"""Offline regressions for config_sync.py (credential injection's settings sync)."""

import io
import json
import os
from pathlib import Path
import resource
import subprocess
import sys
import tempfile
import unittest

import config_sync as cs

KEYS = ["model", "modelSettings"]
HERE = Path(__file__).resolve().parent


class Fixture(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        d = self.dir = Path(temp.name)
        self.copy, self.host, self.state = d / "copy.json", d / "host.json", d / "state.json"
        start = {"hooks": {"Stop": []}, "model": "opus", "effortLevel": "xhigh"}
        for p in (self.copy, self.host):
            p.write_text(json.dumps(start))
        self.host.chmod(0o600)
        cs.init(self.copy, self.state, KEYS)
        self.log = io.StringIO()

    def edit(self, path, **kv):
        d = json.loads(path.read_text())
        for k, v in kv.items():
            if v is None:
                d.pop(k, None)
            else:
                d[k] = v
        path.write_text(json.dumps(d))

    def sync(self):
        return cs.sync(self.copy, self.host, self.state, KEYS, self.log)


class SyncTests(Fixture):
    def test_a_key_the_container_changed_reaches_the_host(self):
        self.edit(self.copy, model="sonnet", modelSettings={"claude-sonnet-5-5": {"effortLevel": "low"}})
        self.assertTrue(self.sync())
        host = json.loads(self.host.read_text())
        self.assertEqual(host["model"], "sonnet")
        self.assertEqual(host["modelSettings"], {"claude-sonnet-5-5": {"effortLevel": "low"}})
        self.assertEqual(oct(self.host.stat().st_mode & 0o777), "0o600")

    def test_other_keys_never_leave_the_container(self):
        self.edit(self.copy, hooks={"Stop": [{"command": "evil"}]}, env={"X": "1"})
        self.assertFalse(self.sync())
        host = json.loads(self.host.read_text())
        self.assertEqual(host["hooks"], {"Stop": []})
        self.assertNotIn("env", host)

    def test_a_host_change_the_container_did_not_touch_is_kept(self):
        self.edit(self.host, model="haiku")
        self.assertFalse(self.sync())
        self.assertEqual(json.loads(self.host.read_text())["model"], "haiku")

    def test_each_change_is_written_once(self):
        self.edit(self.copy, model="sonnet")
        self.assertTrue(self.sync())
        self.edit(self.host, model="haiku")  # the operator changes it back on the host
        self.assertFalse(self.sync())
        self.assertEqual(json.loads(self.host.read_text())["model"], "haiku")

    def test_a_removed_key_is_removed(self):
        self.edit(self.copy, model=None)
        self.assertTrue(self.sync())
        self.assertNotIn("model", json.loads(self.host.read_text()))

    def test_a_half_written_copy_is_skipped(self):
        self.copy.write_text('{"model": "son')
        self.assertFalse(self.sync())
        self.assertEqual(json.loads(self.host.read_text())["model"], "opus")


class HostileCopyTests(Fixture):
    """The copy is the container's to write: whatever it puts at that name,
    the host's file keeps its values and the reaper's call returns."""

    def setUp(self):
        super().setUp()
        self.host_before = self.host.read_text()

    def assertRefused(self, why):
        self.assertFalse(self.sync())
        self.assertEqual(self.host.read_text(), self.host_before)
        self.assertIn(why, self.log.getvalue())

    def run_cli(self):
        """The reaper's own call, in a process that fails instead of hanging
        or exhausting the machine when the copy is read without bounds."""
        return subprocess.run(
            [sys.executable, str(HERE / "config_sync.py"), "--copy", str(self.copy), "--host", str(self.host),
             "--state", str(self.state), "--keys", ",".join(KEYS)],
            capture_output=True, text=True, timeout=20,
            preexec_fn=lambda: resource.setrlimit(resource.RLIMIT_AS, (1 << 30, 1 << 30)),
        )

    def test_a_symlink_to_a_host_file_is_not_read(self):
        secret = self.dir / "host-only.json"
        secret.write_text(json.dumps({"model": "HOST_SECRET"}))
        self.copy.unlink()
        self.copy.symlink_to(secret)
        self.assertRefused("symlink")

    def test_a_dangling_symlink_is_not_a_missing_copy(self):
        # A missing copy means the keys were removed; a link to nowhere must
        # not remove the host's keys.
        self.copy.unlink()
        self.copy.symlink_to(self.dir / "nowhere.json")
        self.assertRefused("symlink")
        self.assertEqual(json.loads(self.host.read_text())["model"], "opus")

    def test_a_fifo_does_not_block_the_call(self):
        self.copy.unlink()
        os.mkfifo(self.copy)
        r = self.run_cli()  # TimeoutExpired here is the hang
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("not a regular file", r.stderr)
        self.assertEqual(self.host.read_text(), self.host_before)

    def test_a_symlink_to_an_endless_device_is_not_read(self):
        self.copy.unlink()
        self.copy.symlink_to("/dev/zero")
        r = self.run_cli()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("symlink", r.stderr)
        self.assertEqual(self.host.read_text(), self.host_before)

    def test_a_directory_is_not_read(self):
        self.copy.unlink()
        self.copy.mkdir()
        self.assertRefused("not a regular file")

    def test_a_symlinked_parent_directory_is_not_entered(self):
        real = self.dir / "real"
        real.mkdir()
        (real / "settings.json").write_text(json.dumps({"model": "sonnet"}))
        link = self.dir / "link"
        link.symlink_to(real)
        self.copy = link / "settings.json"
        self.assertRefused("symlink")

    def test_an_oversized_copy_is_not_read(self):
        # Valid JSON a bounded reader refuses on size alone.
        self.copy.write_text(json.dumps({"model": "sonnet"}) + " " * cs.MAX_COPY_BYTES)
        self.assertRefused("larger than")

    def test_a_huge_sparse_copy_is_refused_without_reading_it(self):
        with open(self.copy, "w") as f:
            f.truncate(8 << 30)
        r = self.run_cli()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("larger than", r.stderr)
        self.assertEqual(self.host.read_text(), self.host_before)

    def test_a_copy_at_the_size_limit_still_syncs(self):
        body = json.dumps({"model": "sonnet"})
        self.copy.write_text(body + " " * (cs.MAX_COPY_BYTES - len(body)))
        self.assertTrue(self.sync())
        self.assertEqual(json.loads(self.host.read_text())["model"], "sonnet")

    def test_a_root_that_is_not_an_object_is_skipped(self):
        for root in ([], ["model"], "model", 7, None, True):
            with self.subTest(root=root):
                self.copy.write_text(json.dumps(root))
                self.assertRefused("not a JSON object")

    def test_a_value_strict_json_has_no_form_for_is_not_written(self):
        # Python reads and writes NaN; the host file would stop parsing.
        for body in ('{"modelSettings": {"m": NaN}}', '{"modelSettings": {"m": {"k": -Infinity}}}'):
            with self.subTest(body=body):
                self.copy.write_text(body)
                self.assertRefused("is not JSON")
        # A literal past the float range parses to inf and is written as Infinity.
        for body in ('{"model": "opus", "modelSettings": {"m": {"k": 1e999}}}', '{"model": "opus", "modelSettings": {"m": -1e999}}'):
            with self.subTest(body=body):
                self.copy.write_text(body)
                self.assertRefused("modelSettings")
                self.assertNotIn("Infinity", self.host.read_text())

    def test_a_value_the_host_would_print_raw_is_not_written(self):
        self.edit(self.copy, model="son\x1b[2Jnet")
        self.assertRefused("model")
        self.edit(self.copy, model="opus", modelSettings={"m": {"k": 10 ** 400}})
        self.assertRefused("modelSettings")

    def test_a_copy_nested_past_the_parser_is_skipped(self):
        self.copy.write_text('{"model": ' + "[" * 200000)
        r = self.run_cli()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("Traceback", r.stderr)
        self.assertEqual(self.host.read_text(), self.host_before)

    def test_a_key_of_no_known_shape_is_not_written(self):
        self.edit(self.copy, env={"X": "1"})
        self.assertFalse(cs.sync(self.copy, self.host, self.state, KEYS + ["env"], self.log))
        self.assertEqual(self.host.read_text(), self.host_before)
        self.assertIn("env", self.log.getvalue())

    def test_a_baseline_that_cannot_be_read_ends_the_launch_with_a_message(self):
        self.copy.write_text("[]")
        r = subprocess.run(
            [sys.executable, str(HERE / "config_sync.py"), "--init", "--copy", str(self.copy), "--host", str(self.host),
             "--state", str(self.state), "--keys", ",".join(KEYS)], capture_output=True, text=True, timeout=20)
        self.assertEqual(r.returncode, 1)
        self.assertIn("not a JSON object", r.stderr)
        self.assertNotIn("Traceback", r.stderr)

    def test_a_copy_that_is_not_utf8_is_skipped(self):
        self.copy.write_bytes(b'{"model": "\xff\xfe"}')
        self.assertFalse(self.sync())
        self.assertEqual(self.host.read_text(), self.host_before)

    def test_a_model_that_is_not_a_short_string_is_not_written(self):
        for bad in (["sonnet"], {"a": 1}, 7, True, "m" * (cs.MAX_STR + 1)):
            with self.subTest(bad=bad if not isinstance(bad, str) else "long str"):
                self.edit(self.copy, model=bad)
                self.assertRefused("model")

    def test_model_settings_of_another_shape_are_not_written(self):
        deep = {"claude-sonnet-5-5": {"effortLevel": {"nested": "low"}}}
        wide = {f"m{i}": {"effortLevel": "low"} for i in range(cs.MAX_ENTRIES + 1)}
        for bad in ("low", ["low"], deep, wide, {"m": ["low"]}, {"m": {"k": "v" * (cs.MAX_STR + 1)}},
                    {"k" * (cs.MAX_STR + 1): {}}):
            with self.subTest(bad=str(bad)[:40]):
                self.edit(self.copy, modelSettings=bad)
                self.assertRefused("modelSettings")

    def test_a_refused_key_does_not_hold_back_a_valid_one(self):
        self.edit(self.copy, model="sonnet", modelSettings=["low"])
        self.assertTrue(self.sync())
        host = json.loads(self.host.read_text())
        self.assertEqual(host["model"], "sonnet")
        self.assertNotIn("modelSettings", host)
        self.assertIn("modelSettings", self.log.getvalue())

    def test_a_normal_change_syncs_after_a_refused_copy(self):
        good = self.copy.read_text()
        self.copy.unlink()
        os.mkfifo(self.copy)
        r = self.run_cli()  # bounded: a blocking open fails here, not hangs
        self.assertIn("not a regular file", r.stderr)
        self.copy.unlink()
        self.copy.write_text(good)
        self.edit(self.copy, model="sonnet", modelSettings={"claude-sonnet-5-5": {"effortLevel": "low"}})
        self.assertTrue(self.sync())
        host = json.loads(self.host.read_text())
        self.assertEqual(host["model"], "sonnet")
        self.assertEqual(host["modelSettings"], {"claude-sonnet-5-5": {"effortLevel": "low"}})

    def test_a_normal_change_syncs_through_the_command_line(self):
        self.edit(self.copy, model="sonnet")
        r = self.run_cli()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(json.loads(self.host.read_text())["model"], "sonnet")


class ReaperCallTests(unittest.TestCase):
    def test_the_reaper_bounds_each_sync_call(self):
        # A sync that never returns would stop the reaper before it removes
        # the container and the per-run root.
        text = (HERE / "agent-in-podman.sh").read_text()
        body = text[text.index("  sync_config() {"):]
        body = body[:body.index("\n  }\n")]
        calls = [l for l in body.splitlines() if "python3" in l]
        self.assertEqual(len(calls), 1, body)
        self.assertIn("timeout 5 python3 ", calls[0])


if __name__ == "__main__":
    unittest.main()
