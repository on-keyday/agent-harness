#!/usr/bin/env python3
"""Unit tests for scripts/ssh_reach.py (no ssh is run).

    python3 scripts/test_ssh_reach.py
"""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from ssh_reach import check_command, first_ws_candidate, next_backoff, parse_server_cid, slot_name, ssh_args  # noqa: E402


class ParseServerCid(unittest.TestCase):
    def test_ws_host_port(self):
        self.assertEqual(parse_server_cid("ws:203.0.113.5:8549"), ("203.0.113.5", 8549))

    def test_range_suffix_is_ignored(self):
        self.assertEqual(parse_server_cid("ws:server.example:8549-*"), ("server.example", 8549))

    def test_ipv6_in_brackets(self):
        self.assertEqual(parse_server_cid("ws:[2001:db8::1]:8549"), ("2001:db8::1", 8549))

    def test_udp_is_refused_with_the_reason(self):
        with self.assertRaisesRegex(ValueError, "udp"):
            parse_server_cid("udp:203.0.113.5:8549")

    def test_garbage_and_port_zero(self):
        for bad in ("", "ws:host", "ws:host:0", "ws:host:70000", "203.0.113.5:8549"):
            with self.assertRaises(ValueError, msg=bad):
                parse_server_cid(bad)


class Candidates(unittest.TestCase):
    def test_first_ws_entry_of_a_list_skipping_udp_and_urls(self):
        self.assertEqual(
            first_ws_candidate("udp:203.0.113.5:8549-*,wss://front.example/ws,ws:lan.example:8539-*,ws:other:1"),
            ("lan.example", 8539),
        )

    def test_a_list_with_nothing_forwardable_is_refused(self):
        with self.assertRaises(ValueError):
            first_ws_candidate("udp:203.0.113.5:8549-*,wss://front.example/ws")


class SshArgs(unittest.TestCase):
    def test_forward_binds_the_remote_loopback_only(self):
        a = ssh_args("jump-box", 8549, "203.0.113.5", 8549)
        self.assertEqual(a[a.index("-R") + 1], "127.0.0.1:8549:203.0.113.5:8549")
        self.assertEqual(a[-1], "jump-box")

    def test_a_dead_forward_makes_ssh_exit_so_the_supervisor_reopens(self):
        a = " ".join(ssh_args("h", 1, "s", 2))
        self.assertIn("ExitOnForwardFailure=yes", a)
        self.assertIn("BatchMode=yes", a)  # never a password prompt in a background process

    def test_ipv6_server_is_bracketed(self):
        a = ssh_args("h", 9000, "2001:db8::1", 8549)
        self.assertEqual(a[a.index("-R") + 1], "127.0.0.1:9000:[2001:db8::1]:8549")


class Misc(unittest.TestCase):
    def test_backoff_doubles_to_a_cap_and_resets_after_a_long_run(self):
        d, seen = 0.5, []
        for _ in range(8):
            d = next_backoff(d, 1)
            seen.append(d)
        self.assertEqual(seen[:4], [1.0, 2.0, 4.0, 8.0])
        self.assertEqual(max(seen), 30.0)
        self.assertEqual(next_backoff(30.0, 120), 1.0)

    def test_slot_name_is_a_file_name(self):
        self.assertEqual(slot_name("user@host/with space"), "user@host_with_space")

    def test_check_command_targets_the_remote_loopback_port(self):
        self.assertIn("/dev/tcp/127.0.0.1/8549", check_command(8549))


if __name__ == "__main__":
    unittest.main()
