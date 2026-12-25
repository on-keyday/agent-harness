#!/usr/bin/env python3
"""Run chosen verify_authz case groups against THIS checkout only (make authz-test).

run_all.py compares two revisions and takes minutes; this is the form that can sit in
`make test`: one dummy harness built from the working tree, the named groups, then
`down`. A case that fails raises, so the exit status is the verdict.

    python3 scripts/verify_authz/run_current.py [--sections bound-caps,...]
"""
import argparse
import json
import os
from pathlib import Path
import shlex
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[2]


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--sections", default="agents,bound-caps,exec-place,forward-host,forward-place,identity,issue,issue-scope,kept-condition,kept-visibility,notify-view,restore-list,runner-drain,runner-edit,runner-maint,runner-scope,runner-view", help="case groups, comma-separated (cases.py `selected`)")
    args = ap.parse_args()

    work = Path(tempfile.mkdtemp(prefix="authz-current-"))
    # A task shell carries the LIVE harness's identity; a dummy must not see it.
    env = {k: v for k, v in os.environ.items() if not k.startswith("HARNESS_")}
    env["PI_CODING_AGENT_SESSION_DIR"] = str(work / "transcripts")
    Path(env["PI_CODING_AGENT_SESSION_DIR"]).mkdir()

    def run(argv, **kw):
        return subprocess.run([str(a) for a in argv], cwd=ROOT, env=env, text=True, check=True, **kw)

    def dummy(*a):
        return run([ROOT / "scripts/dummy-harness.sh", *a], capture_output=True).stdout

    probe = work / "connection-probe"
    run(["go", "build", "-o", probe, ROOT / "scripts/verify_authz/connection_probe.go"])
    sys.path.insert(0, str(ROOT / "scripts"))
    from agent_presets import agent_profiles_json
    profiles = json.loads(agent_profiles_json(["bash"]))
    profiles.append({"name": "authz-stream", "bin": "bash",
                     "streamAdapter": str(ROOT / "scripts/verify_authz/stream_fixture.py")})
    # exec-place, forward-place: a profile that declares isolation with no way
    # in, and one whose ways in are fixtures that only leave a mark.
    profiles.append({"name": "authz-sealed", "bin": "bash", "isolated": True})
    profiles.append({"name": "authz-entered", "bin": "bash", "isolated": True,
                     "execEntry": [str(ROOT / "scripts/verify_authz/exec_entry_fixture.sh")],
                     "forwardEntry": [str(ROOT / "scripts/verify_authz/forward_entry_fixture.sh"),
                                      str(ROOT / "bin/sandbox-connect-proxy")]})

    name = "authz-cur-" + work.name[-6:]
    try:
        dummy("up", "--detach", "--name", name, "--agent", "fake", "--known-psk", "--",
              "--max-tasks", "48", "--agent-transcript-store", "pi", "--agent-profiles", json.dumps(profiles))
        cfg = {}
        for line in dummy("env", "--name", name).splitlines():
            if line.startswith("export "):
                for a in shlex.split(line)[1:]:
                    k, v = a.split("=", 1)
                    cfg[k] = v
        env["HARNESS_OPERATOR_PSK"] = cfg["HARNESS_OPERATOR_PSK"]
        out = work / "out.json"
        r = subprocess.run([sys.executable, ROOT / "scripts/verify_authz", "--cli", ROOT / "bin/harness-cli",
                            "--server-cid", cfg["CID"], "--repo", cfg["REPO"], "--output", out,
                            "--connection-probe", probe, "--transcript-root", env["PI_CODING_AGENT_SESSION_DIR"],
                            "--suite", "extended", "--sections", args.sections],
                           cwd=ROOT, env=env, text=True, capture_output=True)
        sys.stdout.write(r.stdout)
        if r.returncode:
            sys.stderr.write(r.stderr[-4000:])
        return r.returncode
    finally:
        # The results stay for reading a failure; the 15 MB binary does not.
        probe.unlink(missing_ok=True)
        dummy("down", "--name", name)


if __name__ == "__main__":
    sys.exit(main())
