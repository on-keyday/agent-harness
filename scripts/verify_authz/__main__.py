#!/usr/bin/env python3
"""Exercise real CLI authorization against disposable harness instances.

With no arguments, prepare both revisions and run every case group automatically.
For an existing dummy, load its env and pass --cli, --server-cid, --repo and --output.
The operator provisions tasks and observes state; tested requests execute inside
a live task with its runner-issued ticket. No ticket is read or saved. Use the
same CLI binary for both server revisions when comparing output JSON files.
"""

import argparse
import json
from pathlib import Path
import re
import shlex
import socket
import subprocess
import sys
import tempfile
import time


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    for name in ("cli", "server-cid", "repo", "output"):
        ap.add_argument("--" + name, required=True)
    ap.add_argument("--suite", choices=("core", "extended", "all"), default="all")
    ap.add_argument("--sections", default="all", help="extended case groups, comma-separated; default all")
    ap.add_argument("--skip-sections", default="", help="extended case groups to leave out, comma-separated (a revision without the feature)")
    ap.add_argument("--connection-probe", default="", help="built connection_probe.go executable")
    ap.add_argument("--transcript-root", default="", help="isolated PI_CODING_AGENT_SESSION_DIR used by dummy runner")
    ap.add_argument("--record-default", action="store_true", help="dummy server was started with --record")
    args = ap.parse_args()
    cli = [str(Path(args.cli).resolve()), "--server-cid", args.server_cid]
    evidence = []
    diagnostics = []
    preserved_edits = set()
    ids = {}

    def run(argv, timeout=20):
        p = subprocess.run(argv, capture_output=True, text=True, timeout=timeout)
        return {"code": p.returncode, "out": p.stdout, "err": p.stderr}

    def op(*argv):
        r = run(cli + list(argv))
        assert r["code"] == 0, (argv, r)
        return r["out"]

    def normalize(s):
        s = s.replace(args.repo, "<repo>")
        s = re.sub(r"(?<=your text is kept at )[^)\n]+", "<editor-temp-file>", s)
        s = re.sub(r"127\.0\.0\.1:\d+", "127.0.0.1:<port>", s)
        for label, value in ids.items():
            if len(value) >= 8:
                s = s.replace(value, "<" + label + ">")
                if len(value) in (32, 64):
                    s = s.replace(value[:8], "<" + label + "-short>")
        # Transport logs race with the response on both revisions. Preserve
        # these separately; they are not the server's authorization answer.
        s = re.sub(r"^\d{4}/\d\d/\d\d .* ERROR received cancel for unknown stream stream_id=\d+\n",
                   "", s, flags=re.MULTILINE)
        return re.sub(r"((?:exec|forward)(?: kill| tap)? |watcher )\d+", r"\1<object-id>", s)

    def state():
        rows = json.loads(op("ls", "--json"))["tasks"]
        # Compare fields affected by the operations; output-idle and transport
        # counters naturally change when the operator observes the tasks.
        keys = ("status", "run", "run_mode", "recording", "caps", "scope",
                "scope_by_cap", "conditions_by_cap", "conditions", "oneshot", "pty",
                "schedule_id", "created_by", "name", "delegate_caps",
                "delegate_scope", "spawn_depth", "max_descendants", "progress", "progress_at")
        return {r["id"]: {k: r.get(k) for k in keys} for r in rows
                if r["id"] not in preexisting}

    def new(label, *flags):
        task = op("session", "new", "-d", "--repo", args.repo,
                  "--agent", "bash", *flags).strip()
        assert re.fullmatch("[0-9a-f]{32}", task), task
        ids[label] = task
        return task

    def wait_done(task):
        end = time.monotonic() + 20
        while time.monotonic() < end:
            if state()[task]["status"] in ("succeeded", "failed", "cancelled"):
                return
            time.sleep(.1)
        raise AssertionError("task did not finish")

    preexisting = {r["id"] for r in json.loads(op("ls", "--json"))["tasks"]}
    actor = new("actor", "--caps", "none")
    target = new("target", "--caps", "none")
    terminal = new("terminal", "--oneshot", "--prompt", "echo recorded-marker", "--record")
    wait_done(terminal)

    def grant(caps, scope=None, *extra):
        op("caps", "set", actor, "--caps", caps, "--scope", scope or "ids:" + target,
           "--keep-conns", *extra)

    # The outer exec uses operator authority only to launch a subprocess. The
    # runner sets that subprocess's task identity and ticket. The inner CLI
    # therefore exercises the remote server as the restricted actor.
    inner = ("import json,subprocess,sys; "
             "p=subprocess.run(sys.argv[1:],capture_output=True,text=True,timeout=12); "
             "print(json.dumps(dict(code=p.returncode,out=p.stdout,err=p.stderr)))")

    def request(*argv):
        return json.loads(op("exec", actor, "python3", "-c", inner,
                             cli[0], *argv))

    def check(label, argv, allowed=False, contains=None, unchanged=True, request_fn=request, filtered=False):
        before = state()
        r = request_fn(*argv)
        after = state()
        text = r["out"] + r["err"]
        for name in re.findall(r"\(your text is kept at ([^)\n]+)\)", text):
            path = Path(name)
            if path.parent.resolve() == Path(tempfile.gettempdir()).resolve() and path.name.startswith("harness-edit-"):
                preserved_edits.add(path)
        assert "panic:" not in text and "Traceback (most recent call last)" not in text, (label, r)
        for line in (r["out"] + r["err"]).splitlines():
            if re.match(r"\d{4}/\d\d/\d\d .* ERROR received cancel for unknown stream stream_id=\d+$", line):
                diagnostics.append({"case": label, "log": line})
        assert (r["code"] == 0) == (allowed or filtered), (label, r)
        if contains:
            assert contains in r["out"] + r["err"], (label, r, contains)
        if unchanged:
            assert before == after, (label, "state changed", before, after)
        # Success outputs contain counters, terminal bytes or timestamps. The
        # expected data is asserted above; compare refusal text exactly.
        evidence.append({"case": label, "allowed": allowed,
                         "response": "success" if allowed else normalize(r["out"] + r["err"]),
                         "exit_code": r["code"], "unchanged": unchanged})
        print("PASS", label, flush=True)
        return r

    def observe(label, observed, detail=None):
        # A case whose answer a decision changed after the baseline
        # (run_all.DECIDED) records what it saw instead of asserting it;
        # run_all checks the value per revision.
        row = {"case": label, "observed": observed}
        if detail is not None:
            row["detail"] = detail
        evidence.append(row)
        print("OBSERVED", label, observed, flush=True)

    attached_inner = '''import json,os,pty,select,subprocess,sys,time
master,slave=pty.openpty()
p=subprocess.Popen(sys.argv[1:],stdin=slave,stdout=slave,stderr=slave)
os.close(slave)
buf=b""
end=time.monotonic()+10
detached=False
try:
 while time.monotonic()<end:
  if select.select([master],[],[],.1)[0]:
   try: buf+=os.read(master,65536)
   except OSError: break
  if (b"Ctrl+]" in buf or b"attached to task" in buf) and not detached:
   os.write(master,b"\\x1d")
   detached=True
  if p.poll() is not None: break
 code=p.wait(timeout=2)
 print(json.dumps(dict(code=code,out=buf.decode(errors="replace"),err="")))
finally:
 if p.poll() is None: p.kill();p.wait()
 os.close(master)
'''

    def attached(*argv):
        return json.loads(op("exec", actor, "python3", "-c", attached_inner, cli[0], *argv))

    try:
        if args.suite in ("core", "all"):
            who = request("whoami")
            assert "task=" + actor in who["out"] and "caps=none" in who["out"], who

            attach_args = ["session", "new", "--repo", args.repo, "--agent", "bash", "--no-record"]
            grant("spawn", "subtree")
            check("attached-open/missing-seat-bit", attach_args, request_fn=attached)
            grant("spawn,exec_control", "subtree", "--scope-for", "exec_control=none")
            check("attached-open/seat-outside-scope", attach_args, request_fn=attached)
            grant("spawn,exec_control", "subtree")
            ar = check("attached-open/allowed", attach_args, True, "attached to task",
                       unchanged=False, request_fn=attached)
            child = re.search(r"attached to task ([0-9a-f]{32})", ar["out"]).group(1)
            ids["attached-child"] = child
            assert state()[child]["status"] == "detached"
            op("cancel", child)

            for label, argv, caps in (
                ("snapshot", ["session", "snapshot", target], "exec_view"),
                ("exec", ["exec", target, "echo", "exec-marker"], "exec_run"),
                ("record-on", ["record", "on", target], "record_persist"),
                ("mode", ["session", "mode", "--deadline", "5m", target, "background"], "cancel"),
            ):
                grant("none")
                check(label + "/missing-bit", argv)
                grant(caps, "ids:" + actor)
                check(label + "/outside-scope", argv)
                grant(caps, "global", "--scope-for", caps + "=ids:" + actor)
                check(label + "/per-cap-outside", argv)
                grant(caps)
                check(label + "/allowed", argv, True,
                      "exec-marker" if label == "exec" else None,
                      unchanged=label in ("snapshot", "exec"))

            # Explicit effects from the successful writes above.
            assert state()[target]["recording"] is True
            assert state()[target]["run_mode"] == "background"

            for caps, scope, suffix in (("none", "global", "missing-bit"),
                                         ("resume", "ids:" + actor, "outside-scope")):
                grant(caps, scope)
                check("resume/" + suffix, ["session", "new", "-d", "--agent", "bash", "--resume", terminal,
                                           "--oneshot", "--prompt", "echo resumed-marker"])
            grant("resume", "ids:" + terminal)
            check("resume/allowed", ["session", "new", "-d", "--agent", "bash", "--resume", terminal,
                                      "--oneshot", "--prompt", "echo resumed-marker"], True,
                  unchanged=False)
            wait_done(terminal)
            assert state()[terminal]["run"] == 2

            # The record flag adds a separate requirement even when resume is held.
            grant("resume", "ids:" + terminal)
            check("recorded-resume/missing-record-bit",
                  ["session", "new", "-d", "--agent", "bash", "--resume", terminal, "--record",
                   "--oneshot", "--prompt", "echo resumed-marker"])
            grant("resume,record_persist", "global", "--scope-for",
                  "record_persist=ids:" + actor)
            check("recorded-resume/record-outside-scope",
                  ["session", "new", "-d", "--agent", "bash", "--resume", terminal, "--record",
                   "--oneshot", "--prompt", "echo resumed-marker"])
            grant("resume,record_persist", "ids:" + terminal)
            check("recorded-resume/allowed",
                  ["session", "new", "-d", "--agent", "bash", "--resume", terminal, "--record",
                   "--oneshot", "--prompt", "echo resumed-marker"], True, unchanged=False)
            wait_done(terminal)
            assert state()[terminal]["run"] == 3
            assert "resumed-marker" in op("record", "get", terminal)

            # A fresh child needs spawn; asking for recording needs record_persist
            # as well. Successful creation must be attributable to the actor.
            create = ["session", "new", "-d", "--repo", args.repo, "--agent", "bash",
                      "--oneshot", "--prompt", "echo child-marker", "--record"]
            grant("none", "global")
            check("spawn/missing-bit", create)
            grant("spawn", "global")
            check("spawn-record/missing-record-bit", create)
            grant("spawn,record_persist", "global")
            child = check("spawn-record/allowed", create, True, unchanged=False)["out"].strip()
            ids["child"] = child
            wait_done(child)
            assert "child-marker" in op("record", "get", child)

            # Schedule edits/runs need their own bit plus authority to resume the
            # bound task. Every refusal leaves both tasks and the store unchanged.
            create_schedule = ["schedule", "new", "--cron", "* * * * *", "--tz", "UTC",
                               "--task", terminal, "--agent", "bash", "--oneshot",
                               "--prompt", "echo schedule-marker", "--deadline", "20s", "--record"]
            for caps, scope, suffix in (
                ("resume,record_persist", "ids:" + terminal, "missing-edit-bit"),
                ("schedule_edit,record_persist", "ids:" + terminal, "missing-resume-bit"),
                ("schedule_edit,resume,record_persist", "ids:" + actor, "outside-scope"),
            ):
                grant(caps, scope)
                before = json.loads(op("schedule", "ls", "--json"))
                check("schedule-create/" + suffix, create_schedule)
                assert json.loads(op("schedule", "ls", "--json")) == before
            grant("schedule_edit,resume,record_persist", "ids:" + terminal)
            sr = check("schedule-create/allowed", create_schedule, True, unchanged=False)
            schedule = re.search(r"schedule new ([0-9a-f]{32})", sr["out"]).group(1)
            ids["schedule"] = schedule
            # Pause automatic firing while checking manual refusal side effects.
            op("schedule", "edit", schedule, "--cron", "0 0 1 1 *")
            for caps, scope, suffix in (
                ("resume", "ids:" + terminal, "missing-run-bit"),
                ("schedule_run", "ids:" + terminal, "missing-resume-bit"),
                ("schedule_run,resume", "ids:" + actor, "outside-scope"),
            ):
                grant(caps, scope)
                before = json.loads(op("schedule", "show", "--json", schedule))
                check("schedule-run/" + suffix, ["schedule", "run", schedule])
                assert json.loads(op("schedule", "show", "--json", schedule)) == before
            grant("schedule_run,resume", "ids:" + terminal)
            check("schedule-run/allowed", ["schedule", "run", schedule], True,
                  contains="run_now", unchanged=False)
            wait_done(terminal)
            assert "schedule-marker" in op("record", "get", terminal)

            # Keep the client's forward and exec connections alive while another
            # restricted agent connection tries to kill their registered objects.
            with socket.socket() as sock:
                sock.bind(("127.0.0.1", 0))
                port = sock.getsockname()[1]
            forward = subprocess.Popen(cli + ["forward", "-L", f"127.0.0.1:{port}:127.0.0.1:9", target],
                                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            ex = subprocess.Popen(cli + ["exec", target, "sleep", "300"],
                                  stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            try:
                def objects(kind):
                    return [json.loads(line) for line in op(kind, "ls", "--json").splitlines()]
                end = time.monotonic() + 15
                while True:
                    fs = objects("forward")
                    es = [e for e in objects("exec") if e["task_id"] == target]
                    if fs and es:
                        break
                    assert time.monotonic() < end, "objects did not register"
                    time.sleep(.1)
                for kind, obj, cap in (("forward", str(fs[0]["forward_id"]), "forward_local"),
                                        ("exec", str(es[0]["exec_id"]), "exec_run")):
                    for caps, scope, suffix in (("none", "global", "missing-bit"),
                                                 (cap, "ids:" + actor, "outside-scope")):
                        grant(caps, scope)
                        if kind == "forward" and suffix == "missing-bit":
                            # Decided after the baseline (run_all.DECIDED): the
                            # answer no longer says that the id is live.
                            before = state()
                            r = request(kind, "kill", obj)
                            text = r["out"] + r["err"]
                            assert r["code"] != 0 and state() == before, r
                            observe("forward-kill/missing-bit", "permission_denied" if "permission denied" in text
                                    else "no_such_forward" if "no such forward" in text else text)
                        else:
                            check(kind + "-kill/" + suffix, [kind, "kill", obj])
                        key = "forward_id" if kind == "forward" else "exec_id"
                        assert any(str(e[key]) == obj for e in objects(kind))
                    grant(cap)
                    check(kind + "-kill/allowed", [kind, "kill", obj], True)
                    assert not any(str(e[key]) == obj for e in objects(kind))
            finally:
                for proc in (forward, ex):
                    if proc.poll() is None:
                        proc.terminate()
                    proc.wait(timeout=10)

            # Timer firing must use the limited stored grant even after the
            # creator loses its capabilities. The scheduled command attempts an
            # exec on an unrelated live task and writes only its denial to record.
            grant("schedule_edit,resume,record_persist,exec_run", "ids:" + terminal,
                  "--delegate-caps", "exec_run", "--delegate-scope", "global")
            command = (shlex.quote(cli[0]) + ' exec "$HARNESS_TASK_ID" echo stored-allowed; ' +
                       shlex.join([cli[0], "exec", target, "echo", "forbidden-marker"]))
            sr = request("schedule", "new", "--cron", "* * * * *", "--tz", "UTC",
                         "--repo", args.repo, "--agent", "bash", "--oneshot",
                         "--prompt", command, "--deadline", "20s", "--record")
            # Creating an unbound schedule needs spawn, which this actor lacks.
            assert sr["code"] != 0, sr
            # Bind the existing terminal task so its id and scope are known now.
            op("schedule", "rm", schedule)
            sr = request("schedule", "new", "--cron", "* * * * *", "--tz", "UTC",
                         "--task", terminal, "--agent", "bash", "--oneshot",
                         "--prompt", command, "--deadline", "20s", "--record",
                         "--caps", "exec_run", "--scope", "ids:" + terminal)
            assert sr["code"] == 0, sr
            schedule = re.search(r"schedule new ([0-9a-f]{32})", sr["out"]).group(1)
            ids["schedule"] = schedule
            grant("none", "ids:" + actor)
            op("schedule", "run", schedule)
            wait_done(terminal)
            record = op("record", "get", terminal)
            assert "stored-allowed" in record and "outside your scope" in record, record
            end = time.monotonic() + 70
            while True:
                detail = json.loads(op("schedule", "show", "--json", schedule))
                fired = [h for h in detail["history"] if h["outcome"] == "fired" and h.get("ended_at", 0)]
                if fired:
                    break
                assert time.monotonic() < end, "timer did not complete"
                time.sleep(1)
            record = op("record", "get", terminal)
            assert "stored-allowed" in record and "outside your scope" in record, record
            assert "forbidden-marker\n" not in record
            assert detail["caps"] == "exec_run" and detail["scope"] == "ids:" + terminal, detail
            evidence.append({"case": "schedule-stored-grant/manual-and-timer", "allowed": True,
                             "response": "both fired after creator revocation; scoped exec allowed on self and refused on sibling", "unchanged": False})
            print("PASS schedule-stored-grant/manual-and-timer", flush=True)
            op("schedule", "rm", schedule)
        if args.suite in ("extended", "all"):
            # The core mode case installed a deadline deliberately; do not
            # let it expire during an unrelated, longer extended suite.
            if args.suite == "all":
                op("session", "mode", target, "foreground")
            from types import SimpleNamespace
            from cases import verify
            verify(SimpleNamespace(args=args, cli=cli, run=run, op=op, request=request,
                                   check=check, grant=grant, new=new, wait_done=wait_done,
                                   state=state, ids=ids, actor=actor, target=target,
                                   terminal=terminal, attached=attached, inner=inner,
                                   observe=observe, normalize=normalize, evidence=evidence))
    finally:
        Path(args.output).write_text(json.dumps(evidence, indent=2) + "\n")
        Path(args.output).with_suffix(".diagnostics.json").write_text(json.dumps(diagnostics, indent=2) + "\n")
        for path in preserved_edits:
            path.unlink(missing_ok=True)
    print(f"PASS {len(evidence)} cases; evidence: {args.output}", flush=True)


if __name__ == "__main__":
    if len(sys.argv) == 1:
        from run_all import main as run_all
        raise SystemExit(run_all())
    main()
