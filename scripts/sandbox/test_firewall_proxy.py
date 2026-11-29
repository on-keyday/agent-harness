"""Offline regressions for init-firewall-proxy.sh: which iptables calls it makes.

Stub iptables binaries on PATH record every call, so the runc path can be held
to the exact call list it had before the gVisor backend existed, and the gVisor
path can be checked for the rules gVisor cannot take (an ICMP REJECT wedges the
sandbox; see docs/superpowers/specs/2026-11-29-sandbox-gvisor-runtime-design.md).
"""

import os
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "init-firewall-proxy.sh"
STUBS = ("iptables", "ip6tables", "iptables-legacy", "ip6tables-legacy")

STUB_BODY = """#!/bin/sh
name=$(basename "$0")
echo "$name $*" >>"$STUB_LOG"
var="STUB_RC_$(echo "$name" | tr 'a-z-' 'A-Z_')"
eval "rc=\\${$var:-0}"
exit "$rc"
"""

# The calls the script made before the gVisor backend, with the server
# carve-out below; the runc path must keep exactly these.
RUNC_CALLS = [
    "iptables -F",
    "iptables -X",
    "iptables -t nat -F",
    "iptables -t mangle -F",
    "iptables -A INPUT -i lo -j ACCEPT",
    "iptables -A OUTPUT -o lo -j ACCEPT",
    "iptables -A INPUT -m state --state ESTABLISHED,RELATED -j ACCEPT",
    "iptables -A OUTPUT -m state --state ESTABLISHED,RELATED -j ACCEPT",
    "iptables -A OUTPUT -m owner --uid-owner 1001 -j ACCEPT",
    "iptables -A OUTPUT -d 10.0.0.1/32 -p tcp --dport 7777 -j ACCEPT",
    "iptables -P INPUT DROP",
    "iptables -P FORWARD DROP",
    "iptables -P OUTPUT DROP",
    "iptables -A OUTPUT -j REJECT --reject-with icmp-admin-prohibited",
    "ip6tables -F",
    "ip6tables -P INPUT DROP",
    "ip6tables -P FORWARD DROP",
    "ip6tables -P OUTPUT DROP",
    "ip6tables -A INPUT -i lo -j ACCEPT",
    "ip6tables -A OUTPUT -o lo -j ACCEPT",
    "ip6tables -A OUTPUT -m owner --uid-owner 1001 -j ACCEPT",
    "ip6tables -A OUTPUT -m state --state ESTABLISHED,RELATED -j ACCEPT",
]


class FirewallProxyTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.tmp = Path(self._tmp.name)
        self.bin = self.tmp / "bin"
        self.bin.mkdir()
        for name in STUBS:
            p = self.bin / name
            p.write_text(STUB_BODY)
            p.chmod(0o755)
        self.log = self.tmp / "calls.log"

    def tearDown(self):
        self._tmp.cleanup()

    def run_script(self, **env):
        full = {
            "PATH": f"{self.bin}:/usr/bin:/bin",
            "STUB_LOG": str(self.log),
            "SANDBOX_SERVER_IP": "10.0.0.1",
            "SANDBOX_SERVER_PORT": "7777",
        }
        full.update(env)
        result = subprocess.run(["bash", str(SCRIPT)], env=full, capture_output=True, text=True, timeout=30)
        calls = self.log.read_text().splitlines() if self.log.exists() else []
        return result, calls

    def test_runc_calls_unchanged(self):
        result, calls = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, RUNC_CALLS)

    def test_gvisor_uses_legacy_only(self):
        result, calls = self.run_script(SANDBOX_RUNTIME="gvisor")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(calls)
        for c in calls:
            self.assertFalse(c.startswith(("iptables ", "ip6tables ")), c)

    def test_gvisor_final_rules(self):
        _, calls = self.run_script(SANDBOX_RUNTIME="gvisor")
        v4 = [c for c in calls if c.startswith("iptables-legacy ")]
        self.assertEqual(v4[-2:], [
            "iptables-legacy -A OUTPUT -p tcp -j REJECT --reject-with tcp-reset",
            "iptables-legacy -A OUTPUT -j DROP",
        ])
        for c in calls:
            self.assertNotIn("icmp", c)

    def test_gvisor_v6_failure_is_fatal(self):
        result, _ = self.run_script(SANDBOX_RUNTIME="gvisor", STUB_RC_IP6TABLES_LEGACY="1")
        self.assertNotEqual(result.returncode, 0)

    def test_runc_v6_failure_is_tolerated(self):
        result, _ = self.run_script(STUB_RC_IP6TABLES="1")
        self.assertEqual(result.returncode, 0, result.stderr)


if __name__ == "__main__":
    unittest.main()
