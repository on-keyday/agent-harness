"""Build both revisions, run every case group and clean up all dummy instances."""
import json
import os
from pathlib import Path
import shlex
import subprocess
import sys
import tarfile
import tempfile


# The revision before the authz gate phase under test. a2496ff4 (before the
# gate) was the baseline through P3; the notify wire changed after it
# (NotifyEvent.server_epoch), so today's CLI cannot run the notify cases
# against it. 79886136 is main just before P4.
BASELINE = "79886136"

# Cases whose answer an operator decision changed after BASELINE, by the authz
# gate spec's decision number: (decision, observed on BASELINE, observed now).
# The baseline must still show the finding, so a case that stops reaching the
# decided path fails instead of passing on both revisions. D14 and D15 are on
# BASELINE already; their cases now observe the same value on both revisions.
DECIDED = {
    "f6/notify-after-revocation": ("D20", "fired", "dropped"),
    "f6/board-after-narrowing": ("D20", "fired", "dropped"),
    # Pillar B's B-D2, amended 2026-12-20: a no-worktree task's sessions need
    # transcript_read alone, no longer exec_run as well.
    "transcript-shared/transcript-read-alone": ("B-D2", "hidden", "listed"),
    # Grant conditions spec, amendment 2026-12-25: a forward out of the bit's
    # range, a bit not held included, answers as an id that names nothing.
    "forward-kill/missing-bit": ("conditions 2026-12-25", "permission_denied", "no_such_forward"),
}


# Case groups of features the baseline does not have: the baseline run leaves
# them out (--skip-sections) and the comparison ignores them on the current one.
CURRENT_ONLY = {"agents": "agents/", "issue": "issue-decide/", "issue-scope": "issue-scope/", "bound-caps": "bound-caps/",
                "runner-scope": "runner-scope/", "runner-drain": "runner-drain/", "runner-edit": "runner-edit/", "runner-maint": "runner-maint/", "runner-view": "runner-view/", "kept-condition": "kept-condition/", "kept-visibility": "kept-visibility/", "notify-view": "notify-view/", "restore-list": "restore-list/", "forward-host": "forward-host/", "exec-place": "exec-place/", "forward-place": "forward-place/"}


def main():
    root = Path(__file__).resolve().parents[2]
    work = Path(tempfile.mkdtemp(prefix="authz-verification-"))
    env = {k: v for k, v in os.environ.items() if not k.startswith("HARNESS_")}
    env["PI_CODING_AGENT_SESSION_DIR"] = str(work / "transcripts")
    Path(env["PI_CODING_AGENT_SESSION_DIR"]).mkdir()
    started = []

    def command(argv, cwd=root, capture=False):
        p = subprocess.run([str(a) for a in argv], cwd=cwd, env=env,
                           capture_output=capture, text=True, check=True)
        return p.stdout if capture else ""

    python = sys.executable
    command([python, "-m", "compileall", "-q", root / "scripts/verify_authz"], capture=True)
    sys.path.insert(0, str(root / "scripts"))
    from agent_presets import agent_profiles_json
    profiles = json.loads(agent_profiles_json(["bash"]))
    profiles.append({"name": "authz-stream", "bin": "bash",
                     "streamAdapter": str(root / "scripts/verify_authz/stream_fixture.py")})
    # exec-place, forward-place (current only): the baseline runner ignores
    # the keys it does not know.
    profiles.append({"name": "authz-sealed", "bin": "bash", "isolated": True})
    profiles.append({"name": "authz-entered", "bin": "bash", "isolated": True,
                     "execEntry": [str(root / "scripts/verify_authz/exec_entry_fixture.sh")],
                     "forwardEntry": [str(root / "scripts/verify_authz/forward_entry_fixture.sh"),
                                      str(root / "bin/sandbox-connect-proxy")]})
    baseline = work / "before"
    baseline.mkdir()
    archive = work / "before.tar"
    command(["git", "archive", "--output", archive, BASELINE])
    with tarfile.open(archive) as stream:
        stream.extractall(baseline, filter="data")
    # BASELINE's scripts still import psutil, through a venv its own
    # scripts/bootstrap.py creates under the extracted tree. The current
    # checkout's scripts need neither.
    prepare = work / "prepare_python.py"
    prepare.write_text("import sys\nsys.path.insert(0," + repr(str(baseline / "scripts")) +
                       ")\nfrom bootstrap import ensure_venv\nensure_venv()\n")
    command([sys.executable, prepare], capture=True)
    baseline_python = baseline / "scripts/.venv" / (
        "Scripts/python.exe" if os.name == "nt" else "bin/python")
    probe = work / "connection-probe"
    current = command(["git", "rev-parse", "HEAD"], capture=True).strip()
    for label, checkout in (("current", root), ("before", baseline)):
        print("Building", label, flush=True)
        command(["make", "build"], cwd=checkout, capture=True)
    command(["go", "build", "-o", probe, root / "scripts/verify_authz/connection_probe.go"], capture=True)
    # runpy loads precisely that checkout's script; its build is skipped
    # because it was completed above. BASELINE's dummy-harness calls
    # bootstrap.ensure_venv(), already done by running under its venv.
    launcher = """import sys,runpy
sys.path.insert(0,sys.argv[1])
try:
    import bootstrap
    bootstrap.ensure_venv=lambda:None
except ImportError:
    pass
ns=runpy.run_path(sys.argv[1]+'/dummy-harness.py',run_name='authz_dummy')
ns['cmd_up'].__globals__['build']=lambda:None
raise SystemExit(ns['main'](sys.argv[2:]))
"""

    def dummy(checkout, *args):
        py = baseline_python if checkout == baseline else python
        return command([py, "-c", launcher, checkout / "scripts", *args], capture=True)

    def instance(checkout, label, recording):
        name = "authz-" + work.name.removeprefix("authz-verification-") + "-" + label
        started.append((checkout, name))
        argv = ["up", "--detach", "--name", name, "--agent", "fake", "--known-psk"]
        if recording:
            argv.append("--server-arg=--record")
        argv += ["--", "--max-tasks", "48", "--agent-transcript-store", "pi",
                 "--agent-profiles", json.dumps(profiles)]
        dummy(checkout, *argv)
        values = {}
        for line in dummy(checkout, "env", "--name", name).splitlines():
            if line.startswith("export "):
                for assignment in shlex.split(line)[1:]:
                    key, value = assignment.split("=", 1)
                    values[key] = value
        return values

    outputs = {}
    try:
        for label, checkout in (("before", baseline), ("current", root)):
            for recording in (False, True):
                suffix = label + ("-default-record" if recording else "")
                print("Running", suffix, flush=True)
                config = instance(checkout, suffix, recording)
                env["HARNESS_OPERATOR_PSK"] = config["HARNESS_OPERATOR_PSK"]
                out = work / (suffix + ".json")
                argv = [python, root / "scripts/verify_authz", "--cli", root / "bin/harness-cli",
                        "--server-cid", config["CID"], "--repo", config["REPO"],
                        "--output", out, "--connection-probe", probe,
                        "--transcript-root", env["PI_CODING_AGENT_SESSION_DIR"]]
                if label == "before":
                    argv += ["--skip-sections", ",".join(CURRENT_ONLY)]
                if recording:
                    argv += ["--suite", "extended", "--sections", "default-record", "--record-default"]
                command(argv)
                outputs[suffix] = json.loads(out.read_text())
                # End each fixture as soon as its suite finishes; failures
                # still run the common cleanup below.
                dummy(checkout, "down", "--name", started[-1][1])
                started.pop()
        differences = []
        decided = []
        for suffix in ("", "-default-record"):
            a, b = outputs["before" + suffix], outputs["current" + suffix]
            b = [y for y in b if not y["case"].startswith(tuple(CURRENT_ONLY.values()))]
            if len(a) != len(b):
                differences.append({"suite": suffix or "ordinary", "lengths": [len(a), len(b)]})
            for x, y in zip(a, b):
                if x["case"] != y["case"]:
                    differences.append({"before": x, "current": y})
                elif x["case"] in DECIDED:
                    decision, before, now = DECIDED[x["case"]]
                    ok = x.get("observed") == before and y.get("observed") == now
                    (decided if ok else differences).append(
                        {"case": x["case"], "decision": decision, "before": x, "current": y})
                elif x != y:
                    differences.append({"before": x, "current": y})
        missing = sorted(set(DECIDED) - {d["case"] for d in decided + differences if "case" in d})
        differences += [{"case": case, "decision": DECIDED[case][0], "missing": True} for case in missing]
        report = {"baseline": BASELINE, "current": current, "results": outputs,
                  "decided": decided, "differences": differences}
        (work / "comparison.json").write_text(json.dumps(report, indent=2) + "\n")
        print("Results:", work / "comparison.json", flush=True)
        if differences:
            print("FAIL:", len(differences), "differences", flush=True)
            return 1
        print("PASS:", sum(len(outputs[k]) for k in ("current", "current-default-record")),
              "cases on each revision;", len(decided),
              "decided cases changed as decided; no other differences", flush=True)
        return 0
    finally:
        for checkout, name in reversed(started):
            try:
                dummy(checkout, "down", "--name", name)
            except subprocess.CalledProcessError as e:
                print("Cleanup failed:", name, e, file=sys.stderr)
        print("Evidence directory:", work, flush=True)
