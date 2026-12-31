"""Additional real CLI authorization cases; invoked by scripts/verify_authz."""

import json
import re
import shlex
import subprocess
import sys
import time
import socket
import threading
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


def verify(c):
    op, request, check, grant = c.op, c.request, c.check, c.grant
    target, actor = c.target, c.actor
    original_target = target
    sections = set(c.args.sections.split(","))
    skipped = set(filter(None, c.args.skip_sections.split(",")))
    def selected(name):
        return name not in skipped and ("all" in sections or name in sections)
    root = Path(c.args.repo)
    fixture = root / ("authz-" + actor[:8])
    fixture.mkdir()
    rel = fixture.name
    source = fixture / "source.txt"
    source.write_text("file-marker\n")
    editor = fixture / "editor.py"
    editor.write_text("import pathlib,sys\np=pathlib.Path(sys.argv[-1]);p.write_text(p.read_text()+'editor-marker\\n')\n")

    def edited(*argv):
        return json.loads(op("exec", actor, "env", "EDITOR=python3 " + str(editor),
                             "python3", "-c", c.inner, c.cli[0], *argv))

    def snapshot():
        return {str(p.relative_to(fixture)): p.read_bytes() if p.is_file() else None
                for p in fixture.rglob("*")}

    def matrix(label, argv, cap, scoped=True, mutates=False, contains=None, observe=None, request_fn=request,
               filtered_outside=None, missing_caps="none"):
        for caps, scope, suffix in ((missing_caps, "global", "missing-bit"),
                                    (cap, "ids:" + actor, "outside-scope")):
            if not scoped and suffix == "outside-scope":
                continue
            grant(caps, scope)
            before = observe() if observe else None
            filtered = suffix == "outside-scope" and filtered_outside is not None
            r = check(label + "/" + suffix, argv, request_fn=request_fn,
                      filtered=filtered, contains=filtered_outside if filtered else None)
            text = r["out"] + r["err"]
            assert not any(x in text for x in ("usage:", "unknown flag", "flag provided", "runner_busy")), (label, r)
            if observe:
                assert observe() == before, (label, "non-task state changed")
        grant(cap, "ids:" + target if scoped else "global")
        return check(label + "/allowed", argv, True, contains, unchanged=not mutates, request_fn=request_fn)

    def bounded(marker=None, seconds=3, task=None):
        code = '''import subprocess,sys,select,os,time,json
marker=sys.argv[1].encode();seconds=float(sys.argv[2])
p=subprocess.Popen(sys.argv[3:],stdout=subprocess.PIPE,stderr=subprocess.STDOUT)
buf=b"";end=time.monotonic()+seconds;code=0
try:
 while time.monotonic()<end:
  if select.select([p.stdout],[],[],.1)[0]:buf+=os.read(p.stdout.fileno(),65536)
  if marker and marker in buf:break
  if p.poll() is not None:code=p.returncode;break
 if marker and code==0:assert marker in buf,("no expected data",buf)
 print(json.dumps(dict(code=code,out=buf.decode(errors="replace"),err="")))
finally:
 if p.poll() is None:p.terminate()
 p.wait(timeout=5)
'''
        def invoke(*argv):
            return json.loads(op("exec", task or actor, "python3", "-c", code,
                                 marker or "", str(seconds), c.cli[0], *argv))
        return invoke

    def credential_request(keyfile):
        # The outer launcher is an agent, but the tested client must
        # authenticate using ONLY the credential file, with no task ticket
        # or operator PSK inherited from its launcher.
        code = ("import os,subprocess,sys,json; "
                "env={k:v for k,v in os.environ.items() if not k.startswith('HARNESS_')}; "
                "p=subprocess.run(sys.argv[1:],env=env,capture_output=True,text=True,timeout=10); "
                "print(json.dumps(dict(code=p.returncode,out=p.stdout,err=p.stderr)))")
        def invoke(*argv):
            return json.loads(op("exec", actor, "python3", "-c", code, c.cli[0],
                                 "--server-cid", c.args.server_cid,
                                 "--credential-file", str(keyfile), *argv))
        return invoke

    @contextmanager
    def tappable_exec(task):
        """The id of an operator's exec in task that prints exec-tap-marker until the block ends."""
        owner = subprocess.Popen(c.cli + ["exec", task, "sh", "-c",
                                          "while :; do echo exec-tap-marker; sleep 0.1; done"],
                                 stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            end = time.monotonic() + 10
            while True:
                rows = [json.loads(line) for line in op("exec", "ls", "--json").splitlines()]
                entries = [r for r in rows if r["task_id"] == task]
                if entries:
                    break
                assert time.monotonic() < end
                time.sleep(.1)
            yield str(entries[0]["exec_id"])
        finally:
            owner.terminate()
            owner.wait(timeout=5)

    @contextmanager
    def tappable_forward(task):
        """The id of an operator's -L into task that carries forward-tap-marker until the block ends."""
        class EchoHandler(BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b"forward-tap-marker")
            def log_message(self, *unused):
                pass
        http = ThreadingHTTPServer(("127.0.0.1", 0), EchoHandler)
        threading.Thread(target=http.serve_forever, daemon=True).start()
        with socket.socket() as reserved:
            reserved.bind(("127.0.0.1", 0))
            port = reserved.getsockname()[1]
        forward = subprocess.Popen(c.cli + ["forward", "-L", f"127.0.0.1:{port}:127.0.0.1:{http.server_port}", task],
                                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        stop = threading.Event()
        def traffic():
            import urllib.request
            while not stop.wait(.1):
                try:
                    urllib.request.urlopen("http://127.0.0.1:" + str(port), timeout=1).read()
                except OSError:
                    pass
        traffic_thread = threading.Thread(target=traffic, daemon=True)
        traffic_thread.start()
        try:
            end = time.monotonic() + 10
            while True:
                entries = [json.loads(line) for line in op("forward", "ls", "--json").splitlines()]
                entries = [r for r in entries if r["bind_port"] == port]
                if entries:
                    break
                assert time.monotonic() < end
                time.sleep(.1)
            yield str(entries[0]["forward_id"])
        finally:
            stop.set()
            traffic_thread.join(timeout=2)
            forward.terminate()
            forward.wait(timeout=5)
            http.shutdown()
            http.server_close()

    if selected("files"):
        # Files are observed independently of CLI return values. Dummy runners use
        # --no-worktree, so these paths also let the operator detect a denied write.
        for verb, argv in (
            ("ls", ["file", "ls", target, rel]),
            ("pull", ["file", "pull", target, rel + "/source.txt", str(fixture / "pulled.txt")]),
        ):
            matrix("file-" + verb, argv, "file_read", contains="source.txt" if verb == "ls" else None,
                   observe=snapshot)
        assert (fixture / "pulled.txt").read_text() == "file-marker\n"
        for verb, argv in (
            ("push", ["file", "push", target, str(source), rel + "/pushed.txt"]),
            ("new", ["file", "new", target, rel + "/empty.txt"]),
            ("mkdir", ["file", "mkdir", target, rel + "/directory"]),
            ("delete", ["file", "delete", target, rel + "/pushed.txt"]),
        ):
            matrix("file-" + verb, argv, "file_write", observe=snapshot,
                   request_fn=edited if verb == "new" else request)
            if verb == "push":
                assert (fixture / "pushed.txt").read_text() == "file-marker\n"
            elif verb == "new":
                assert (fixture / "empty.txt").read_text() == "editor-marker\n"
            elif verb == "mkdir":
                assert (fixture / "directory").is_dir()
            else:
                assert not (fixture / "pushed.txt").exists()
        matrix("file-edit", ["file", "edit", target, rel + "/empty.txt"],
               "file_read,file_write", observe=snapshot, request_fn=edited)
        assert (fixture / "empty.txt").read_text() == "editor-marker\neditor-marker\n"

        # Read-only git queries require file_read independently of file transfer.
        for verb in ("log", "diff", "show", "status", "subrepos"):
            matrix("git-" + verb, ["git", verb, target], "file_read")
        # Commit a fixture only inside the disposable dummy repo, so git file has
        # a valid committed blob rather than an invalid-argument failure.
        subprocess.run(["git", "-C", str(root), "add", rel + "/source.txt"], check=True)
        subprocess.run(["git", "-C", str(root), "-c", "user.name=authz-test",
                        "-c", "user.email=authz@example.invalid", "commit", "-qm", "authz fixture"], check=True)
        matrix("git-file", ["git", "file", target, rel + "/source.txt"], "file_read", contains="file-marker")

    if selected("session"):
        # View/cowrite/control are distinct attach admissions; actual PTYs are
        # used for successful clients, including an explicit detach.
        for cap, flags in (("exec_view", ["--view"]), ("exec_control", [])):
            argv = ["session", "attach", *flags, target]
            grant("none", "global")
            check("attach-" + cap + "/missing-bit", argv, request_fn=c.attached)
            grant(cap, "ids:" + actor)
            check("attach-" + cap + "/outside-scope", argv, request_fn=c.attached)
            grant(cap, "ids:" + target)
            check("attach-" + cap + "/allowed", argv, True, request_fn=c.attached)
        sent = fixture / "sent.txt"
        matrix("session-send", ["session", "send", "--enter", target,
                               "echo sent-marker > " + shlex.quote(str(sent))], "exec_cowrite", observe=snapshot)
        end = time.monotonic() + 5
        while not sent.exists() and time.monotonic() < end:
            time.sleep(.1)
        assert sent.read_text().strip() == "sent-marker"
        grant("exec_view", "ids:" + target)
        check("session-resize/missing-resize-with-view", ["session", "resize", "--size", "35x110", target])
        matrix("session-resize", ["session", "resize", "--size", "35x110", target], "exec_view,exec_resize")
        assert "35 110" in op("session", "exec", target, "stty size")
        # A session exec goes through the cowriter admission, separately from exec.
        matrix("session-exec", ["session", "exec", target, "echo session-exec-marker"], "exec_cowrite")

    if selected("record"):
        record = c.new("extended-record", "--record", "--oneshot", "--prompt", "echo record-read-marker")
        c.wait_done(record)
        # matrix's target scope is the fixture target; explicitly include the
        # recorded target when testing its own scoped verbs.
        original_target = target
        target = record
        matrix("record-ls", ["record", "ls", record], "exec_view")
        matrix("record-get", ["record", "get", record], "exec_view", contains="record-read-marker")
        matrix("record-keep-shorten", ["record", "keep", "--for", "2h", record], "record_delete",
               observe=lambda: op("record", "ls", record))
        matrix("record-keep-extend", ["record", "keep", "--forever", record], "record_persist",
               observe=lambda: op("record", "ls", record))
        matrix("record-rm", ["record", "rm", "--all-runs", record], "record_delete",
               observe=lambda: op("record", "ls", record))
        assert "size=" not in op("record", "ls", record)
        gone = subprocess.run(c.cli + ["record", "get", record], capture_output=True, text=True, timeout=15)
        assert gone.returncode != 0
        target = original_target
        op("record", "on", target)
        matrix("record-off", ["record", "off", target], "record_delete", mutates=True)
        assert not c.state()[target]["recording"]

    if selected("visibility"):
        # Visibility itself has no capability bit. It must filter both task rows
        # and runner identities, including a caller holding every action bit.
        grant("none", "ids:" + actor)
        r = check("ls/confined", ["ls", "--json"], True)
        doc = json.loads(r["out"])
        assert not doc["runners"] and target not in [t["id"] for t in doc["tasks"]]
        grant("none", "global")
        r = check("ls/global", ["ls", "--json"], True)
        assert json.loads(r["out"])["runners"]
        grant("none", "ids:" + actor)
        r = check("conns/confined", ["conns", "--json"], True)
        assert target not in r["out"]
        check("overview/confined", ["overview", "--json"], True)

    if selected("parent"):
        # The one upward hop: a task whose creator is outside its visible set
        # is shown that creator's row, stripped of where it runs and what it
        # was told, in the full list and in a list naming it alike. The
        # grandparent and an unrelated task stay absent, and the row admits
        # no action on the creator.
        assert c.args.connection_probe, "build connection_probe.go and pass --connection-probe"

        def as_task(task):
            def run(*argv):
                return json.loads(op("exec", task, "python3", "-c", c.inner, c.cli[0], *argv))
            return run

        grant("spawn,cancel,file_read", "global", "--delegate-caps", "all", "--delegate-scope", "global")
        parent = request("session", "new", "-d", "--repo", c.args.repo, "--agent", "bash",
                         "--caps", "spawn,cancel,file_read", "--delegate-caps", "cancel,file_read")["out"].strip()
        assert re.fullmatch("[0-9a-f]{32}", parent), parent
        c.ids["parent-hop-parent"] = parent
        child = as_task(parent)("session", "new", "-d", "--repo", c.args.repo, "--agent", "bash",
                                "--caps", "cancel,file_read")["out"].strip()
        assert re.fullmatch("[0-9a-f]{32}", child), child
        c.ids["parent-hop-child"] = child
        as_child = as_task(child)

        r = check("parent-hop/ls", ["ls", "--json"], True, request_fn=as_child)
        rows = {t["id"]: t for t in json.loads(r["out"])["tasks"]}
        assert set(rows) == {parent, child}, sorted(rows)
        assert rows[parent]["created_by"] == actor, rows[parent]
        assert rows[parent]["repo"] == "" and rows[child]["repo"] != "", rows

        probe = subprocess.Popen(c.cli + ["exec", child, c.args.connection_probe, c.args.server_cid],
                                 stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                 text=True, bufsize=1)

        def listed(*argv):
            probe.stdin.write(json.dumps(list(argv)) + "\n")
            probe.stdin.flush()
            line = probe.stdout.readline()
            assert line, "connection probe ended"
            return json.loads(line)

        try:
            got = check("parent-hop/rows-parent", ["rows", parent], True, request_fn=listed)
            assert got["full"] and got["full"] == got["one"], got
            for label, task in (("grandparent", actor), ("unrelated", target)):
                got = check("parent-hop/rows-" + label, ["rows", task], True, request_fn=listed)
                assert got["full"] == "" and got["one"] == "", (label, got)
        finally:
            probe.stdin.close()
            try:
                probe.wait(timeout=5)
            except subprocess.TimeoutExpired:
                probe.terminate()
                probe.wait(timeout=5)

        # Shown is not reachable: the child holds both bits over its own
        # subtree, and neither reaches the creator.
        check("parent-hop/cancel-parent", ["cancel", parent], request_fn=as_child)
        check("parent-hop/file-ls-parent", ["file", "ls", parent, "."], request_fn=as_child)
        op("cancel", child)
        op("cancel", parent)

    if selected("decided"):
        # Findings the operator decided (authz gate spec D14, D15, D20).
        # These cases record what they observe. For a decision made after
        # run_all's BASELINE (listed in run_all.DECIDED) the baseline must
        # show the finding and the current revision the decision, so the
        # baseline run is that case's negative control; the others must
        # observe the same on both revisions.
        def answered(argv, allowed):
            before = c.state()
            r = request(*argv)
            text = r["out"] + r["err"]
            assert "panic:" not in text and "Traceback (most recent call last)" not in text, (argv, r)
            assert (r["code"] == 0) == allowed, (argv, r)
            assert c.state() == before, (argv, "state changed")
            return r

        def holder(task):
            # A client running inside task holds a connection whose principal
            # is task; `watch` keeps it open until terminated.
            return subprocess.Popen(c.cli + ["exec", task, c.cli[0], "watch"],
                                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

        def principals(r):
            return {json.loads(line).get("principal_task") for line in r["out"].splitlines() if line.strip()}

        def wait_conn(task):
            end = time.monotonic() + 15
            while task not in principals({"out": op("conns", "--json")}):
                assert time.monotonic() < end, ("no connection for", task)
                time.sleep(.1)

        # D14: list_conns shows a connection exactly when its principal task is
        # in the caller's visible set. First a task named in the scope's ids.
        holders = [holder(target)]
        try:
            wait_conn(target)
            grant("none", "ids:" + target)
            seen = principals(answered(["conns", "--json"], True))
            c.observe("conns/explicit-scope-id", "listed" if target in seen else "missing")
            # Then a descendant the scope no longer shows.
            grant("spawn", "global")
            child = request("session", "new", "-d", "--repo", c.args.repo, "--agent", "bash")["out"].strip()
            assert re.fullmatch("[0-9a-f]{32}", child), child
            c.ids["decided-child"] = child
            holders.append(holder(child))
            wait_conn(child)
            grant("none", "none")
            seen = principals(answered(["conns", "--json"], True))
            c.observe("conns/hidden-descendant", "listed" if child in seen else "absent")
            op("cancel", child)
        finally:
            for p in holders:
                p.terminate()
                p.wait(timeout=10)

        # D15: open-resume checks the resume target before grantFor reads the
        # target's record. The actor sees view_only but cannot reach it with
        # file_read, and asks for a scope naming it; hidden is outside the
        # resume scope and holds file_read, missing does not exist.
        view_only = c.new("decided-view-only")
        hidden = c.new("decided-hidden", "--caps", "file_read")
        missing = "ff" + "0" * 30
        c.ids["decided-missing"] = missing
        grant("resume,file_read", "subtree+vis-ids:" + view_only,
              "--delegate-caps", "all", "--delegate-scope", "global")
        responses = {}
        for name, task in (("existing", hidden), ("missing", missing)):
            r = answered(["session", "new", "-d", "--agent", "bash", "--resume", task,
                          "--scope", "ids:" + view_only, "--oneshot", "--prompt", "echo decided"], False)
            responses[name] = re.sub(r"<decided-(hidden|missing)(-short)?>", r"<resume-target\2>",
                                     c.normalize(r["out"] + r["err"]))
        c.observe("resume/unreachable-target-existence",
                  "indistinguishable" if responses["existing"] == responses["missing"] else "distinguishable",
                  responses)

        # D20: a notify or board watcher is checked again when it fires. The
        # actor arms on the target, loses the authority it armed with, and
        # the target then writes progress; the fire is dropped, where the
        # baseline delivered it.
        def notifications(seconds=3):
            # The operator's notification stream replays its recent backlog
            # to a new subscriber, so a fire before this call is in it.
            p = subprocess.Popen(c.cli + ["notify-watch"], stdout=subprocess.PIPE,
                                 stderr=subprocess.STDOUT, text=True)
            time.sleep(seconds)
            p.terminate()
            out, _ = p.communicate(timeout=10)
            return out

        grant("notify", "ids:" + target)
        answered(["await-progress", "--notify", target], True)
        grant("none", "none")
        op("exec", target, c.cli[0], "progress", "f6-notify-marker")
        time.sleep(.3)
        c.observe("f6/notify-after-revocation",
                  "fired" if "f6-notify-marker" in notifications() else "dropped")

        own_chat = "chat." + actor[:8]
        grant("none", "ids:" + target)
        answered(["await-progress", "--topic", own_chat, target], True)
        grant("none", "none")
        op("exec", target, c.cli[0], "progress", "f6-board-marker")
        time.sleep(.3)
        c.observe("f6/board-after-narrowing",
                  "fired" if "f6-board-marker" in op("board", "read", "--json", own_chat) else "dropped")

    if selected("identity"):
        # Identity-derived writes require a strict descendant, not merely an id
        # inside resume's scope. The child is created by the restricted actor.
        grant("spawn,resume", "global")
        r = check("delegation/create-child", ["session", "new", "-d", "--repo", c.args.repo,
                                               "--agent", "bash"], True, unchanged=False)
        child = r["out"].strip()
        c.ids["delegated-child"] = child
        for label, argv in (
            ("rename", ["session", "rename", child, "renamed-child"]),
            ("regrant", ["caps", "set", child, "--caps", "none", "--scope", "none"]),
        ):
            grant("none", "global")
            check(label + "/missing-resume", argv)
            grant("resume", "ids:" + actor)
            check(label + "/outside-scope", argv)
            grant("resume", "subtree")
            check(label + "/descendant-allowed", argv, True, unchanged=False)
        grant("resume", "global")
        check("rename/non-descendant", ["session", "rename", target, "forbidden-name"])
        check("regrant/non-descendant", ["caps", "set", target, "--caps", "none"])
        check("set-parent/operator-only", ["caps", "set-parent", "--none", child])
        # reparent never looked at the target's status: an ENDED strict
        # descendant moves like a running one (a comment once said "live").
        grant("spawn,resume", "global")
        sibling = check("delegation/create-sibling", ["session", "new", "-d", "--repo", c.args.repo,
                                                       "--agent", "bash"], True, unchanged=False)["out"].strip()
        op("cancel", child)
        c.wait_done(child)
        grant("reparent", "subtree")
        check("set-parent/ended-descendant-allowed", ["caps", "set-parent", "--parent", sibling, child],
              True, unchanged=False)
        check("set-parent/ended-stranger-refused", ["caps", "set-parent", "--parent", sibling, target])
        grant("resume", "global")
        op("cancel", sibling)

        doomed = c.new("cancel-target")
        target = doomed
        matrix("cancel", ["cancel", doomed], "cancel", mutates=True)
        c.wait_done(doomed)
        matrix("prune", ["prune", doomed], "prune", mutates=True, filtered_outside="forgot 0")
        assert doomed not in c.state()
        # A pruned target is scoped through the retained WAL record.
        matrix("restore", ["restore", doomed], "prune", mutates=True, filtered_outside="0 restored")
        assert doomed in c.state()
        target = original_target

    if selected("restore-list"):
        # The listing takes the bit and the scope a restore takes, and
        # visibility neither opens nor closes it.
        doomed = c.new("restore-list-target")
        op("cancel", doomed)
        c.wait_done(doomed)
        op("prune", doomed)
        assert doomed not in c.state()
        target = doomed
        listing = ["restore", "--list"]
        matrix("restore-list/cli", listing, "prune", contains=doomed, filtered_outside="nothing to put back")
        grant("none", "none/global")
        check("restore-list/missing-bit-visibility-none", listing)
        grant("prune", "none/ids:" + doomed)
        check("restore-list/visibility-none-allowed", listing, True, contains=doomed)
        grant("prune", "global/ids:" + actor)
        r = check("restore-list/visibility-global-outside-scope", listing, filtered=True,
                  contains="nothing to put back")
        assert doomed not in r["out"] + r["err"], r
        target = original_target

    if selected("admin"):
        # Administrative powers are deliberately independent and often have no
        # target scope; holding a task action bit cannot substitute for them.
        for label, argv, cap in (
            ("notify", ["notify", "authz-marker"], "notify"),
            ("runner-keys", ["runner", "keys", "--json"], "runner_enroll"),
            ("runner-dial-list", ["runner", "dial", "ls"], "runner_admin"),
            ("server-log", ["server", "log", "--max-bytes", "100"], "host_log"),
        ):
            matrix(label, argv, cap, scoped=False)
        # server maint: its own bit (maintenance-operations spec D9). This
        # server has no <data-dir>/maintenance.json, so the request that gets
        # past the gate answers not_configured (exit 1): "allowed" is that
        # answer, and the refusal names the bit.
        grant("runner_enroll,runner_admin,runner_maint", "global")
        check("server-maint/missing-bit", ["server", "maint"], contains="server_maint")
        grant("server_maint", "global")
        check("server-maint/allowed", ["server", "maint"], contains="not configured")
        runners = json.loads(op("ls", "--json"))["runners"]
        matrix("runner-log", ["runner", "log", "--max-bytes", "100", runners[0]["id"]], "host_log", scoped=False)

    if selected("action"):
        # Scoped action execution: a named action grant must not allow a raw
        # command or another action, even when exec_run itself is present.
        matrix("action-new", ["action", "new", "--name", "authz-action-" + actor[:8], "echo", "action-marker"],
               "action_admin", scoped=False, observe=lambda: op("action", "ls", "--json"))
        actions = [json.loads(line) for line in op("action", "ls", "--json").splitlines()]
        action = next(a for a in actions if a["name"] == "authz-action-" + actor[:8])
        action_id = action.get("id", action.get("action_id"))
        c.ids["action"] = action_id
        grant("exec_run", "ids:" + target, "--scope-for", "exec_run=ids:" + target,
              "--grant-condition", "exec_run=actions:" + action_id)
        check("action-condition/raw-refused", ["exec", target, "echo", "forbidden-action"])
        check("action-condition/named-allowed", ["exec", "--action", action_id, target], True, "action-marker")
        matrix("action-edit", ["action", "edit", "--revision", str(action["revision"]), action_id,
                               "echo", "action-edited"], "action_admin", scoped=False,
               observe=lambda: op("action", "ls", "--json"), missing_caps="exec_run")
        matrix("action-rm", ["action", "rm", action_id], "action_admin", scoped=False,
               observe=lambda: op("action", "ls", "--json"), missing_caps="exec_run")
        assert action_id not in op("action", "ls", "--json")

    if selected("board"):
        own = "tree." + actor + ".authz"
        foreign = "tree." + target + ".authz"
        op("board", "send", "--topic", own, "--data", "board-marker", "--no-wake")
        op("board", "send", "--topic", foreign, "--data", "foreign-marker", "--no-wake")
        observe_board = lambda: op("board", "read", "--json", own)
        for verb, argv in (
            ("topics", ["board", "topics", "--json"]),
            ("read", ["board", "read", "--json", own]),
            ("thread", ["board", "thread", "--json"]),
            ("subscribers", ["board", "subscribers", "--json", own]),
            ("archives", ["board", "archives", "--json"]),
        ):
            matrix("board-" + verb, argv, "board_observe", scoped=False, observe=observe_board)
        for verb, argv, cap in (
            ("send", ["board", "send", "--topic", own, "--data", "restricted-board-marker", "--no-wake"], "board_send"),
            ("wake", ["board", "wake", own], "board_send"),
            ("retain", ["board", "retain", "--ttl", "1h", own], "board_persist"),
            ("archive", ["board", "archive", own], "board_persist"),
            ("flush", ["board", "flush", own], "board_persist"),
        ):
            matrix("board-" + verb, argv, cap, scoped=False, observe=observe_board)
        # Even the persistence capability cannot cross a foreign tree's
        # publish boundary. Check that no ring or stored definition changes.
        grant("board_persist", "global")
        before = op("board", "topics", "--json")
        check("board-retain/foreign-tree", ["board", "retain", "--ttl", "1h", foreign])
        assert op("board", "topics", "--json") == before
        # Agent's base reach works with no capability and has a different
        # contract from board_observe. Peer scope controls addressing others.
        grant("none", "subtree")
        check("agent-send/own-tree", ["agent", "send", "--topic", own, "--data", "agent-marker"], True)
        check("agent-subscribe/own-tree", ["agent", "subscribe", "--topic", own], True)
        check("agent-read/own-tree", ["agent", "read", "--topic", own], True, "agent-marker")
        check("agent-unsubscribe/own-tree", ["agent", "unsubscribe", "--topic", own], True)
        chat = "chat." + target[:8]
        # Do not add contacts while testing the peer bit, or later requests
        # would be admitted by that contact rather than the bit being tested.
        check("agent-peer/missing-bit", ["agent", "send", "--no-contact", "--topic", chat, "--data", "peer-marker"])
        grant("board_peer", "ids:" + actor)
        check("agent-peer/outside-scope", ["agent", "send", "--no-contact", "--topic", chat, "--data", "peer-marker"])
        grant("board_peer", "ids:" + target)
        check("agent-peer/allowed", ["agent", "send", "--no-contact", "--topic", chat, "--data", "peer-marker"], True)
        grant("none", "global")
        check("agent-read/foreign-tree", ["agent", "read", "--topic", foreign])
        grant("board_observe", "global")
        check("agent-subscribe/foreign-observer", ["agent", "subscribe", "--topic", foreign], True)
        check("agent-read/foreign-observer", ["agent", "read", "--topic", foreign], True, "foreign-marker")
        check("agent-unsubscribe/foreign-observer", ["agent", "unsubscribe", "--topic", foreign], True)
        # Membership grants and contact clearing are scoped writes on another
        # task, so target is a real sibling throughout these tests.
        for verb in ("subscribe", "unsubscribe"):
            matrix("board-" + verb, ["board", verb, target, "chat." + target[:8]],
                   "board_member", observe=lambda: op("board", "subscribers", "--json"))
        op("board", "send", "--topic", "chat." + target[:8], "--reply-to", "chat." + actor[:8],
           "--data", "contact-marker", "--no-wake")
        matrix("board-clear-contacts", ["board", "clear-contacts", target], "board_purge",
               filtered_outside="no such task", observe=lambda: op("exec", target, c.cli[0], "agent", "contacts"))
        # Retraction/purge operate on a real retained message.
        sent = op("board", "send", "--topic", own, "--data", "retract-marker", "--no-wake")
        seq = str(json.loads(sent)["seq"])
        c.ids["board-seq"] = seq
        matrix("board-retract", ["board", "retract", "--seq", seq, own], "board_purge",
               scoped=False, observe=observe_board)
        matrix("board-purge", ["board", "purge", own], "board_purge", scoped=False, observe=observe_board)
        grant("spawn", "global")
        child = request("session", "new", "-d", "--repo", c.args.repo, "--agent", "bash")["out"].strip()
        assert re.fullmatch("[0-9a-f]{32}", child)
        c.ids["board-child"] = child
        original_target = target
        target = child
        for verb in ("join", "leave"):
            matrix("board-" + verb, ["board", verb, child, own], "board_member",
                   observe=lambda: op("board", "subscribers", "--json", own))
        op("cancel", child)
        target = original_target
        grant("none", "subtree")
        op("board", "send", "--topic", "chat." + actor[:8], "--data", "inbox-marker", "--no-wake")
        check("agent-inbox/own", ["agent", "inbox", "--json"], True, "inbox-marker")
        for verb in ("subscriptions", "contacts", "thread", "retained"):
            argv = ["agent", verb] + (["--self"] if verb == "retained" else [])
            check("agent-" + verb + "/own", argv, True)
        matrix("agent-topics", ["agent", "topics"], "board_observe", scoped=False)

    if selected("watchers"):
        # Notify is a separate sink permission; arming without it must not
        # leave a watcher behind. A board sink must satisfy board reach.
        for label, argv in (
            ("await-idle", ["session", "await-idle", "--notify", "--threshold-ms", "60000", target]),
            ("await-progress", ["await-progress", "--notify", target]),
        ):
            observe = lambda: op("session", "await-idle", "ls")
            grant("none", "global")
            before = observe()
            check(label + "/missing-notify", argv)
            assert observe() == before
            grant("notify", "ids:" + actor)
            check(label + "/invisible-target", argv)
            grant("notify", "ids:" + target)
            r = check(label + "/armed", argv, True)
            watcher = re.search(r'watcher_id"?\s*[:=]\s*(\d+)', r["out"] + r["err"]).group(1)
            c.ids[label + "-watcher"] = watcher
            grant("none", "ids:" + target)
            check(label + "/another-connection-can-disarm-own", ["session", "await-idle", "kill", watcher], True)
        grant("none", "global")
        own = "tree." + actor + ".watcher"
        check("await-idle/own-board-sink", ["session", "await-idle", "--threshold-ms", "60000", "--topic", own, target], True)
        check("await-idle/foreign-board-sink", ["session", "await-idle", "--threshold-ms", "60000",
                                               "--topic", "tree." + target + ".watcher", target])
        # A task can set its own progress without any bit. Clearing another
        # task requires cancel over that task.
        check("progress/self", ["progress", "authz-progress"], True, unchanged=False)
        assert c.state()[actor]["progress"] == "authz-progress"
        op("exec", target, c.cli[0], "progress", "target-progress")
        matrix("progress-clear", ["progress", "--clear", "--task", target], "cancel", mutates=True)
        assert c.state()[target]["progress"] == ""

    if selected("credential"):
        # The keygen/bind flow keeps the disposable private keys on disk and
        # out of command output. Only public keys and credential ids are read.
        key = fixture / "credential.key"
        public = re.search(r"[0-9a-f]{64}", op("credential", "keygen", "--out", str(key))).group(0)
        argv = ["credential", "new", "--ttl", "1h", "--pubkey", public,
                "--caps", "exec_view", "--scope", "ids:" + target]
        grant("none", "global")
        check("credential-issue/missing-bit", argv)
        grant("credential_issue,exec_view", "global", "--delegate-caps", "exec_view", "--delegate-scope", "global")
        r = check("credential-issue/allowed", argv, True, unchanged=False)
        cred = re.search(r"[0-9a-f]{32}", r["out"]).group(0)
        c.ids["credential"] = cred
        op("credential", "bind", "--file", str(key), cred)

        cr = credential_request(key)
        check("credential-identity/whoami", ["whoami"], True, cred, request_fn=cr)
        check("credential-identity/snapshot-in-scope", ["session", "snapshot", target], True, request_fn=cr)
        check("credential-identity/missing-exec-bit", ["exec", target, "echo", "forbidden"], request_fn=cr)
        check("credential-identity/snapshot-outside-scope", ["session", "snapshot", actor], request_fn=cr)
        key2 = fixture / "replacement.key"
        pub2 = re.search(r"[0-9a-f]{64}", op("credential", "keygen", "--out", str(key2))).group(0)
        rekey = ["credential", "rekey", "--ttl", "1h", "--pubkey", pub2, cred]
        grant("none", "global")
        check("credential-rekey/missing-bit", rekey)
        grant("credential_issue,exec_view", "global", "--scope-for", "credential_issue=ids:" + actor)
        check("credential-rekey/outside-scope", rekey)
        check("credential-old-key/still-works-after-refusal", ["session", "snapshot", target], True, request_fn=cr)
        grant("credential_issue,exec_view", "global")
        check("credential-rekey/allowed", rekey, True, unchanged=False)
        op("credential", "bind", "--file", str(key2), cred)
        check("credential-old-key/refused-after-rekey", ["session", "snapshot", target], request_fn=cr)
        cr2 = credential_request(key2)
        check("credential-new-key/allowed", ["session", "snapshot", target], True, request_fn=cr2)
        original_target = target
        target = cred
        matrix("credential-revoke", ["credential", "revoke", cred], "cancel", mutates=True)
        check("credential-revoked-key/refused", ["session", "snapshot", original_target], request_fn=cr2)
        target = original_target

    if selected("schedule"):
        # Editing/removing/listing schedules are distinct from creating and
        # running them; use an unbound schedule so creation exercises spawn.
        argv = ["schedule", "new", "--cron", "0 0 1 1 *", "--tz", "UTC",
                "--repo", c.args.repo, "--agent", "bash", "--oneshot",
                "--prompt", "echo scheduled-child", "--deadline", "20s"]
        grant("schedule_edit", "global")
        check("schedule-pending/missing-spawn", argv)
        grant("schedule_edit,spawn", "global")
        r = check("schedule-pending/create", argv, True)
        sid = re.search(r"schedule new ([0-9a-f]{32})", r["out"]).group(1)
        c.ids["extended-schedule"] = sid
        grant("none", "ids:" + actor)
        # An unbound schedule's visibility is its creator's subtree.
        check("schedule-list/creator", ["schedule", "ls", "--json"], True, sid)
        check("schedule-show/creator", ["schedule", "show", "--json", sid], True, sid)
        before = op("schedule", "show", "--json", sid)
        check("schedule-edit/missing-bit", ["schedule", "edit", "--prompt", "echo edited", sid])
        assert op("schedule", "show", "--json", sid) == before
        grant("schedule_edit,spawn", "global")
        check("schedule-edit/allowed", ["schedule", "edit", "--prompt", "echo edited", sid], True)
        assert json.loads(op("schedule", "show", "--json", sid))["prompt"] == "echo edited"
        grant("schedule_run,spawn", "global")
        check("schedule-first-fire/allowed", ["schedule", "run", sid], True, unchanged=False)
        detail = json.loads(op("schedule", "show", "--json", sid))
        child = detail["task_id"]
        c.ids["scheduled-child"] = child
        c.wait_done(child)
        grant("none", "ids:" + actor)
        check("schedule-bound/show-hidden", ["schedule", "show", "--json", sid])
        grant("schedule_edit,resume", "ids:" + child)
        check("schedule-bound/edit-allowed", ["schedule", "edit", "--prompt", "echo rebound", sid], True)
        grant("none", "global")
        before = op("schedule", "show", "--json", sid)
        check("schedule-rm/missing-bit", ["schedule", "rm", sid])
        assert op("schedule", "show", "--json", sid) == before
        grant("schedule_edit", "ids:" + child)
        check("schedule-rm/allowed", ["schedule", "rm", sid], True, unchanged=False)

    # The helper keeps the forwarding client alive until a real round
    # trip completes, then closes it. Failed opens return their actual
    # CLI error instead of being treated as a successful timeout.
    code = '''import subprocess,sys,select,os,time,json,socket,urllib.request
port=int(sys.argv[1]);kind=sys.argv[2]
p=subprocess.Popen(sys.argv[3:],stdout=subprocess.PIPE,stderr=subprocess.STDOUT)
buf=b"";code=None;end=time.monotonic()+8
try:
 while time.monotonic()<end:
  if select.select([p.stdout],[],[],.1)[0]:
   block=os.read(p.stdout.fileno(),65536)
   buf+=block
  if b", fwd " in buf:
   if kind=="udp":
    s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);s.settimeout(3)
    s.sendto(b"udp-marker",("127.0.0.1",port));data=s.recv(4096);s.close()
    assert data==b"udp-marker",data
   else:
    data=urllib.request.urlopen("http://127.0.0.1:"+str(port),timeout=3).read()
    assert b"forward-marker" in data,data
   buf=data;code=0;break
  if p.poll() is not None:
   code=p.returncode;break
 assert code is not None,("forward did not become ready",buf)
 print(json.dumps(dict(code=code,out=buf.decode(errors="replace"),err="")))
finally:
 if p.poll() is None:p.terminate()
 p.wait(timeout=5)
'''
    if selected("forward"):
        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b"forward-marker\n")
            def log_message(self, *unused):
                pass
        http = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=http.serve_forever, daemon=True).start()
        backend = http.server_port
        udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        udp.bind(("127.0.0.1", 0))
        udp.settimeout(.2)
        udp_port = udp.getsockname()[1]
        stop = threading.Event()
        def echo():
            while not stop.is_set():
                try:
                    data, addr = udp.recvfrom(4096)
                    udp.sendto(data, addr)
                except TimeoutError:
                    pass
        thread = threading.Thread(target=echo, daemon=True)
        thread.start()
        try:
            matrix("forward-raw", ["forward", "-W", "127.0.0.1:" + str(backend),
                                   "--http-path", "/", target], "forward_local", contains="forward-marker")
            for direction, cap in (("-L", "forward_local"), ("-R", "forward_remote")):
                for protocol in ("tcp", "udp"):
                    with socket.socket() as reserve:
                        reserve.bind(("127.0.0.1", 0))
                        port = reserve.getsockname()[1]
                    def forward_request(*argv):
                        return json.loads(op("exec", actor, "python3", "-c", code,
                                             str(port), protocol, c.cli[0], *argv))
                    spec = f"127.0.0.1:{port}:127.0.0.1:{udp_port if protocol == 'udp' else backend}/{protocol}"
                    matrix("forward-" + direction + "-" + protocol,
                           ["forward", direction, spec, target], cap,
                           contains="udp-marker" if protocol == "udp" else "forward-marker",
                           request_fn=forward_request, observe=lambda: op("forward", "ls", "--json"))
            argv = ["forward", "-W", "127.0.0.1:" + str(backend), "--http-path", "/", target]
            grant("forward_local", "ids:" + target, "--scope-for", "forward_local=ids:" + target,
                  "--grant-condition", "forward_local=ports:" + str(backend + 1))
            check("forward-port-condition/wrong-port", argv)
            grant("forward_local", "ids:" + target, "--scope-for", "forward_local=ids:" + target,
                  "--grant-condition", "forward_local=ports:" + str(backend))
            check("forward-port-condition/allowed-port", argv, True, "forward-marker")
        finally:
            http.shutdown()
            http.server_close()
            stop.set()
            thread.join(timeout=2)
            udp.close()

    if selected("forward-host"):
        class HostHandler(BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b"forward-marker\n")
            def log_message(self, *unused):
                pass
        http = ThreadingHTTPServer(("127.0.0.1", 0), HostHandler)
        threading.Thread(target=http.serve_forever, daemon=True).start()
        backend = http.server_port
        argv = ["forward", "-W", "127.0.0.1:" + str(backend), "--http-path", "/", target]
        try:
            # A to: condition bounds the host with the port (grant conditions
            # C14, amended 2026-12-22). Each refusal has the allowed case
            # that differs from it in the one thing refused.
            def to(cap, items):
                grant(cap, "ids:" + target, "--scope-for", cap + "=ids:" + target,
                      "--grant-condition", cap + "=to:" + items)
            outside = "outside the grant condition"
            to("forward_local", f"127.0.0.2:{backend}")
            check("forward-host/local-wrong-host", argv, contains=outside)
            # A name is never resolved: localhost does not admit 127.0.0.1.
            to("forward_local", f"localhost:{backend}")
            check("forward-host/local-name-entry-address-target", argv, contains=outside)
            to("forward_local", f"127.0.0.1:{backend + 1}")
            check("forward-host/local-right-host-wrong-port", argv, contains=outside)
            # Pairs, not a product: neither pair is this host on this port.
            to("forward_local", f"127.0.0.1:{backend + 1},127.0.0.2:{backend}")
            check("forward-host/local-pairs-are-not-a-product", argv, contains=outside)
            to("forward_local", f"127.0.0.1:{backend}")
            check("forward-host/local-allowed-address", argv, True, "forward-marker")
            to("forward_local", f"127.0.0.0/8:{backend}")
            check("forward-host/local-allowed-range", argv, True, "forward-marker")
            to("forward_local", f"*:{backend}")
            check("forward-host/local-allowed-any-host", argv, True, "forward-marker")
            by_name = ["forward", "-W", "localhost:" + str(backend), "--http-path", "/", target]
            to("forward_local", f"127.0.0.1:{backend}")
            check("forward-host/local-address-entry-name-target", by_name, contains=outside)
            to("forward_local", f"localhost:{backend}")
            check("forward-host/local-allowed-name", by_name, True, "forward-marker")

            # forward_remote: the address the runner listens on.
            def free_port():
                with socket.socket() as reserve:
                    reserve.bind(("127.0.0.1", 0))
                    return reserve.getsockname()[1]
            port = free_port()
            def remote_request(*argv):
                return json.loads(op("exec", actor, "python3", "-c", code,
                                     str(port), "tcp", c.cli[0], *argv))
            def remote(bind):
                return ["forward", "-R", f"{bind}{port}:127.0.0.1:{backend}/tcp", target]
            listed = lambda: op("forward", "ls", "--json")
            to("forward_remote", f"127.0.0.1:{port}")
            before = listed()
            check("forward-host/remote-every-interface", remote("0.0.0.0:"), contains=outside,
                  request_fn=remote_request)
            assert listed() == before, "a refused -R left a forward"
            to("forward_remote", f"127.0.0.1:{port + 1}")
            check("forward-host/remote-right-address-wrong-port", remote("127.0.0.1:"), contains=outside,
                  request_fn=remote_request)
            to("forward_remote", f"127.0.0.1:{port}")
            check("forward-host/remote-allowed-address", remote("127.0.0.1:"), True, "forward-marker",
                  request_fn=remote_request)
            # A spec with no address: the client sends 127.0.0.1. On a port
            # of its own, so the listener just closed is not in the way.
            port = free_port()
            to("forward_remote", f"127.0.0.1:{port}")
            check("forward-host/remote-allowed-default-address", remote(""), True, "forward-marker",
                  request_fn=remote_request)
            to("forward_remote", f"127.0.0.2:{port}")
            check("forward-host/remote-default-address-outside", remote(""), contains=outside,
                  request_fn=remote_request)
        finally:
            http.shutdown()
            http.server_close()

    if selected("runner"):
        runner_bin = str(Path(c.cli[0]).with_name("agent-runner"))
        keyfile = fixture / "runner-key"
        p = subprocess.run([runner_bin, "--runner-key-file", str(keyfile), "--print-pubkey"],
                           capture_output=True, text=True, check=True)
        public = re.search(r"[0-9a-f]{64}", p.stdout).group(0)
        c.ids["runner-key"] = public
        matrix("runner-enroll", ["runner", "enroll", "--label", "authz-fixture", public],
               "runner_enroll", scoped=False, observe=lambda: op("runner", "keys", "--json"))
        with socket.socket() as reserved:
            reserved.bind(("127.0.0.1", 0))
            candidate = "ws:127.0.0.1:" + str(reserved.getsockname()[1]) + "-*"
        previous_records = set(re.findall(r"(?m)^([0-9a-f]{8})\b", op("runner", "dial", "ls")))
        matrix("runner-dial-add", ["runner", "dial", "add", "--key", public, candidate],
               "runner_admin", scoped=False,
               observe=lambda: re.findall(r"(?m)^([0-9a-f]{8})\b", op("runner", "dial", "ls")))
        records = op("runner", "dial", "ls")
        # The dial record id is an eight-hex identifier at the row's start.
        rid = (set(re.findall(r"(?m)^([0-9a-f]{8})\b", records)) - previous_records).pop()
        c.ids["dial-record"] = rid
        matrix("runner-dial-rm", ["runner", "dial", "rm", rid], "runner_admin", scoped=False,
               observe=lambda: re.findall(r"(?m)^([0-9a-f]{8})\b", op("runner", "dial", "ls")))
        # A roots file with an update entry for itself, so `runner update` of
        # this runner has an updater and an allowed request answers started
        # (exit 0); the entry runs a Python that does nothing.
        aux_roots = fixture / "aux-roots.json"
        aux_roots.write_text(json.dumps({
            "roots": [{"path": c.args.repo, "worktree": False}],
            "update": [{"target": "self", "argv": [sys.executable, "-c", "pass"]}],
        }) + "\n")
        slave = subprocess.Popen([runner_bin, "--runner-key-file", str(keyfile),
                                  "--server-cid", c.args.server_cid, "--roots-file", str(aux_roots),
                                  "--agent-bin", "bash"],
                                 stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            end = time.monotonic() + 10
            while True:
                matches = [r for r in json.loads(op("ls", "--json"))["runners"] if r.get("key") == public]
                if matches:
                    break
                assert time.monotonic() < end, "auxiliary runner did not register"
                time.sleep(.1)
            slave_id = matches[0]["id"]
            c.ids["auxiliary-runner"] = slave_id
            grant("none", "global")
            check("runner-update/missing-bit", ["runner", "update", slave_id])
            grant("runner_maint", "global")
            end = time.monotonic() + 10
            while not (next((r for r in json.loads(op("ls", "--json"))["runners"]
                             if r["id"] == slave_id), {}).get("maintenance") or {}).get("updater_id"):
                assert time.monotonic() < end, "auxiliary runner's update targets did not arrive"
                time.sleep(.1)
            check("runner-update/allowed", ["runner", "update", slave_id], True)
            # runner maint, gated as runner update: without a name it lists the
            # machine's operations (exit 0) and starts nothing, so the lock the
            # update above holds does not decide the answer.
            grant("none", "global")
            check("runner-maint/missing-bit", ["runner", "maint", slave_id])
            grant("runner_maint", "global")
            check("runner-maint/allowed", ["runner", "maint", slave_id], True, "offers: update (restarts)")
            grant("none", "global")
            check("runner-kick/missing-bit", ["runner", "kick", slave_id])
            assert any(r["id"] == slave_id for r in json.loads(op("ls", "--json"))["runners"])
            grant("runner_enroll", "global")
            check("runner-kick/allowed", ["runner", "kick", slave_id], True)
        finally:
            slave.terminate()
            slave.wait(timeout=5)
        matrix("runner-unenroll", ["runner", "unenroll", public], "runner_enroll", scoped=False,
               observe=lambda: op("runner", "keys", "--json"))

    if selected("runner-maint"):
        # runner_maint and its runners: condition (runner-maint-bit spec).
        # Three auxiliary runners on keys of their own: "authz-maint-a" and
        # "authz-maint-b" on unbound keys, "authz-maint-own" on a key bound to
        # the actor. b's roots file is the updater of all three, each with a
        # restarting update and a probe that does not restart, both writing a
        # marker, so a refusal is checked by what did not run.
        runner_bin = str(Path(c.cli[0]).with_name("agent-runner"))
        spare_repo = fixture / "maint-repo"
        subprocess.run(["git", "init", "-q", str(spare_repo)], check=True)
        subprocess.run(["git", "-C", str(spare_repo), "-c", "user.name=authz", "-c", "user.email=authz@example.invalid",
                        "commit", "-q", "--allow-empty", "-m", "seed"], check=True)
        names, public, markers = ("a", "b", "own"), {}, fixture / "maint-markers"
        markers.mkdir()
        for n in names:
            p = subprocess.run([runner_bin, "--runner-key-file", str(fixture / ("maint-" + n)), "--print-pubkey"],
                               capture_output=True, text=True, check=True)
            public[n] = re.search(r"[0-9a-f]{64}", p.stdout).group(0)
            c.ids["maint-key-" + n] = public[n]
            op("runner", "enroll", "--label", "authz-maint-" + n, *(["--bind", actor] if n == "own" else []), public[n])

        def write_marker(n, name):
            return [sys.executable, "-c", "import sys; open(sys.argv[1], 'a').write('ran\\n')",
                    str(markers / (n + "-" + name))]

        def ran(n, name):
            f = markers / (n + "-" + name)
            return len(f.read_text().splitlines()) if f.exists() else 0

        entries = [{"target": "authz-maint-" + n, "name": name, "restarts": name == "update",
                    "argv": write_marker(n, name)} for n in names for name in ("update", "probe")]
        daemons = []

        def runner_rows():
            return {n: next((r for r in json.loads(op("ls", "--json"))["runners"] if r.get("key") == public[n]), None)
                    for n in names}

        def wait_for(what, ready):
            end = time.monotonic() + 20
            while not ready():
                assert time.monotonic() < end, what
                time.sleep(.1)
        try:
            for n in names:
                roots = fixture / ("maint-roots-" + n + ".json")
                roots.write_text(json.dumps({"roots": [{"path": str(spare_repo)}],
                                             **({"update": entries} if n == "b" else {})}) + "\n")
                daemons.append(subprocess.Popen(
                    [runner_bin, "--runner-key-file", str(fixture / ("maint-" + n)), "--server-cid", c.args.server_cid,
                     "--roots-file", str(roots), "--agent-bin", "bash", "--hostname", "authz-maint-host-" + n],
                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
            wait_for("the auxiliary runners did not register with their operations",
                     lambda: all(r and len((r.get("maintenance") or {}).get("ops") or []) == 2
                                 for r in runner_rows().values()))
            rid = {n: r["id"] for n, r in runner_rows().items()}
            for n in names:
                c.ids["maint-runner-" + n] = rid[n]

            def only(cond, *caps):
                grant(",".join(("runner_maint",) + caps), "none", "--scope-for", "runner_maint=none",
                      "--grant-condition", "runner_maint=runners:" + cond)
            maint = lambda n, *words: ["runner", "maint", rid[n], *words]
            unknown = "no registered runner in your runner_maint reach"

            # The bit: runner_enroll no longer opens either verb, and the new
            # bit opens nothing of runner_enroll's.
            grant("runner_enroll", "global")
            check("runner-maint/enroll-does-not-imply-maint", maint("a", "probe"), contains="runner_maint")
            check("runner-maint/enroll-does-not-imply-update", ["runner", "update", rid["a"]], contains="runner_maint")
            grant("runner_maint", "global")
            check("runner-maint/maint-does-not-imply-kick", ["runner", "kick", rid["a"]], contains="runner_enroll")
            check("runner-maint/maint-does-not-imply-keys", ["runner", "keys", "--json"], contains="runner_enroll")
            assert ran("a", "probe") == 0 and ran("a", "update") == 0, "a refused operation ran"
            check("runner-maint/global-allowed", maint("a", "probe"), True, unchanged=False)
            wait_for("the allowed probe did not run", lambda: ran("a", "probe") == 1)

            # The scope alone: a bound key is reached through its task, an
            # unbound one needs global.
            grant("runner_maint", "subtree")
            check("runner-maint/scope-unbound-refused", maint("a", "probe"), contains=unknown)
            check("runner-maint/scope-bound-allowed", maint("own", "probe"), True, unchanged=False)
            wait_for("the bound runner's probe did not run", lambda: ran("own", "probe") == 1)

            # The condition: the unbound key it names is reached with no scope,
            # for the operation it names; the other runner is not, nor is a
            # hostname a name for a runner.
            only("authz-maint-a:probe")
            check("runner-maint/named-allowed", maint("a", "probe"), True, unchanged=False)
            wait_for("the named runner's probe did not run", lambda: ran("a", "probe") == 2)
            check("runner-maint/named-other-operation", maint("a", "update"), contains="outside your runner_maint condition")
            check("runner-maint/named-other-operation-update", ["runner", "update", rid["a"]],
                  contains="outside your runner_maint condition")
            check("runner-maint/named-other-runner", maint("b", "probe"), contains=unknown)
            check("runner-maint/named-does-not-lend-scope", maint("own", "probe"), contains=unknown)
            listed = check("runner-maint/named-offers-only-admitted", maint("a"), True, "probe")
            assert "update" not in listed["out"].replace("runner maint", ""), listed
            only(public["a"][:12] + ":update")
            check("runner-maint/key-prefix-update-allowed", ["runner", "update", rid["a"]], True, unchanged=False)
            wait_for("the update did not run", lambda: ran("a", "update") == 1)
            # Pairs, not a product.
            only("authz-maint-a:update,authz-maint-b:probe")
            check("runner-maint/pairs-are-not-a-product", maint("a", "probe"), contains="outside your runner_maint condition")
            check("runner-maint/pairs-allowed", maint("b", "probe"), True, unchanged=False)
            wait_for("b's probe did not run", lambda: ran("b", "probe") == 1)
            # * names no runner: the scope decides.
            only("*:probe")
            check("runner-maint/any-runner-adds-no-reach", maint("a", "probe"), contains=unknown)
            grant("runner_maint", "global", "--scope-for", "runner_maint=global",
                  "--grant-condition", "runner_maint=runners:*:probe")
            check("runner-maint/any-runner-global-allowed", maint("a", "probe"), True, unchanged=False)
            wait_for("a's probe did not run", lambda: ran("a", "probe") == 3)
            check("runner-maint/any-runner-global-other-operation", maint("a", "update"),
                  contains="outside your runner_maint condition")
            refusal = ""
            try:
                only("authz-maint-host-a:probe")
            except AssertionError as e:
                refusal = str(e)
            assert "no enrolled runner key" in refusal, ("a runner's hostname was taken as its name", refusal)
            print("PASS runner-maint/hostname-is-not-a-name", flush=True)

            # A task the caller cannot see is still counted: the gate holds and
            # the answer gives its number, never its id.
            hidden = op("session", "new", "-d", "--repo", str(spare_repo), "--runner", rid["a"], "--agent", "bash").strip()
            c.ids["maint-hidden-task"] = hidden
            only("authz-maint-a:*")
            refused = check("runner-maint/hidden-task-holds-the-gate", maint("a", "update"), contains="1 task(s) you may not see")
            assert hidden[:8] not in refused["out"] + refused["err"], ("the answer named a task the caller cannot see", refused)
            assert ran("a", "update") == 1, "a refused update ran"
            check("runner-maint/hidden-task-non-restarting-allowed", maint("a", "probe"), True, unchanged=False)
            op("cancel", hidden)
            c.wait_done(hidden)

            # Handing it down: a child's condition may name only a runner the
            # granter reaches by itself.
            def child(cond):
                return ["session", "new", "-d", "--repo", c.args.repo, "--agent", "bash", "--oneshot", "--prompt", "true",
                        "--caps", "runner_maint", "--scope", "none", "--scope-for", "runner_maint=none",
                        "--grant-condition", "runner_maint=runners:" + cond]

            def holder(*extra, scope="subtree", ceiling="global"):
                grant("spawn,runner_maint", scope, *extra, "--delegate-caps", "runner_maint",
                      "--delegate-scope", ceiling)
            before = set(c.state())
            # Under a ceiling that is not global, a granter that reaches every
            # runner still hands down only a key its own condition names.
            holder(scope="global", ceiling="subtree")
            check("runner-maint/child-key-above-ceiling", child(public["a"] + ":probe"),
                  contains="the condition on runner_maint is wider than yours")
            # The remaining ones have no ceiling: the granter's own reach refuses.
            holder()
            check("runner-maint/child-names-unreached-key", child(public["a"] + ":probe"), contains="the condition on runner_maint is wider than yours")
            check("runner-maint/child-label-not-told", child("authz-maint-a:probe"), contains="no enrolled runner key you may name")
            holder("--scope-for", "runner_maint=none", "--grant-condition", "runner_maint=runners:authz-maint-a:probe")
            check("runner-maint/child-wider-operation", child("authz-maint-a:*"), contains="the condition on runner_maint is wider than yours")
            assert set(c.state()) == before, "a refused spawn created a task"
            made = check("runner-maint/child-same-key-allowed", child("authz-maint-a:probe"), True, unchanged=False)
            c.wait_done(re.search(r"[0-9a-f]{32}", made["out"]).group(0))
            # Adding the bit later keeps the child's recorded scope, written
            # when it did not hold the bit: the granter's condition must not be
            # lost with it. With a scope written the condition is inherited.
            grant("spawn,resume,runner_maint", "subtree", "--scope-for", "runner_maint=none",
                  "--grant-condition", "runner_maint=runners:authz-maint-a:probe",
                  "--delegate-caps", "runner_maint", "--delegate-scope", "global")
            made = check("runner-maint/child-without-the-bit-allowed",
                         ["session", "new", "-d", "--repo", c.args.repo, "--agent", "bash", "--oneshot", "--prompt", "true",
                          "--caps", "none"], True, unchanged=False)
            late = re.search(r"[0-9a-f]{32}", made["out"]).group(0)
            c.wait_done(late)
            check("runner-maint/child-bit-added-later-unconditioned", ["caps", "set", late, "--caps", "runner_maint"],
                  contains="under a condition the task's recorded scope does not carry")
            check("runner-maint/child-bit-added-later-with-scope-allowed",
                  ["caps", "set", late, "--caps", "runner_maint", "--scope", "subtree"], True, unchanged=False)
            assert public["a"][:16] + ":probe" in op("ls", "--json"), "the condition was not inherited"
            grant("none", "none", "--delegate-caps", "none", "--delegate-scope", "subtree")
        finally:
            for d in daemons:
                d.terminate()
            for d in daemons:
                d.wait(timeout=10)
            for key in public.values():
                op("runner", "unenroll", "--force", key)

    if selected("runner-drain"):
        # runner drain: gated and scoped as runner kick. Two auxiliary runners
        # serve one repo of their own, "authz-drain-a" on an unbound key and
        # "authz-drain-own" on one bound to the actor. A refusal is checked by
        # the runner's status as the operator sees it.
        runner_bin = str(Path(c.cli[0]).with_name("agent-runner"))
        drain_repo = fixture / "drain-repo"
        subprocess.run(["git", "init", "-q", str(drain_repo)], check=True)
        subprocess.run(["git", "-C", str(drain_repo), "-c", "user.name=authz", "-c", "user.email=authz@example.invalid",
                        "commit", "-q", "--allow-empty", "-m", "seed"], check=True)
        names, public, daemons = ("a", "own"), {}, []

        def drain_rows():
            rows = json.loads(op("ls", "--json"))["runners"]
            return {n: next((r for r in rows if r.get("key") == public[n]), None) for n in names}

        def status(n):
            return drain_rows()[n]["status"]
        try:
            for n in names:
                key_file = str(fixture / ("drain-" + n))
                p = subprocess.run([runner_bin, "--runner-key-file", key_file, "--print-pubkey"],
                                   capture_output=True, text=True, check=True)
                public[n] = re.search(r"[0-9a-f]{64}", p.stdout).group(0)
                c.ids["drain-key-" + n] = public[n]
                op("runner", "enroll", "--label", "authz-drain-" + n, *(["--bind", actor] if n == "own" else []), public[n])
                daemons.append(subprocess.Popen(
                    [runner_bin, "--runner-key-file", key_file, "--server-cid", c.args.server_cid, "--roots", str(drain_repo),
                     "--no-worktree", "--max-tasks", "4", "--agent-bin", "bash", "--hostname", "authz-drain-host-" + n],
                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
            end = time.monotonic() + 20
            while not all(drain_rows().values()):
                assert time.monotonic() < end, "the auxiliary runners did not register"
                time.sleep(.1)
            rid = {n: r["id"] for n, r in drain_rows().items()}
            for n in names:
                c.ids["drain-runner-" + n] = rid[n]
            drain = lambda n, *flags: ["runner", "drain", rid[n], *flags]
            unknown = "no registered runner in your runner_enroll reach"

            # The bit, on both forms.
            grant("runner_admin,runner_maint,runner_edit,runner_view", "global")
            check("runner-drain/other-runner-bits-refused", drain("a"), contains="runner_enroll")
            check("runner-drain/other-runner-bits-off-refused", drain("a", "--off"), contains="runner_enroll")
            assert status("a") == "idle", "a refused drain drained"
            # The scope: an unbound key needs global.
            grant("runner_enroll", "subtree")
            check("runner-drain/scope-unbound-refused", drain("a"), contains=unknown)
            assert status("a") == "idle", "a refused drain drained"
            check("runner-drain/scope-bound-allowed", drain("own"), True, "draining", unchanged=False)
            assert status("own") == "draining", drain_rows()["own"]
            grant("runner_enroll", "global")
            check("runner-drain/global-allowed", drain("a"), True, "draining", unchanged=False)
            assert status("a") == "draining", drain_rows()["a"]
            grant("runner_enroll", "subtree")
            check("runner-drain/off-out-of-reach-refused", drain("a", "--off"), contains=unknown)
            assert status("a") == "draining", "a refused --off undrained"

            # A drained runner takes no task: the open is told why, with no
            # runner named to a caller that is shown none.
            opened = lambda *pin: ["session", "new", "-d", "--repo", str(drain_repo), "--agent", "bash", *pin]
            grant("spawn,runner_view", "global")
            check("runner-drain/open-pinned-refused", opened("--runner", rid["a"]), contains="draining")
            check("runner-drain/open-unpinned-refused", opened(), contains="authz-drain-host-a")
            grant("spawn", "global")
            r = check("runner-drain/open-hidden-refused", opened(), contains="draining")
            assert "authz-drain-host" not in r["out"] + r["err"] and rid["a"][:8] not in r["out"] + r["err"], r
            grant("runner_enroll", "global")
            check("runner-drain/off-allowed", drain("a", "--off"), True, "taking new tasks", unchanged=False)
            grant("spawn", "global")
            made = check("runner-drain/open-after-off-allowed", opened("--runner", rid["a"]), True, unchanged=False)
            op("cancel", made["out"].strip())
            grant("none", "none")
        finally:
            for d in daemons:
                d.terminate()
            for d in daemons:
                d.wait(timeout=10)
            for key in public.values():
                op("runner", "unenroll", "--force", key)

    if selected("runner-edit"):
        # runner_edit (runner roots edit spec §6): three auxiliary runners on
        # keys of their own, "authz-edit-a" on an unbound key and
        # "authz-edit-own" on one bound to the actor, both with a roots file
        # that says remote_edit, and "authz-edit-closed" whose file does not.
        # What a refusal left is read from the file itself.
        runner_bin = str(Path(c.cli[0]).with_name("agent-runner"))
        base_repo, new_repo = fixture / "edit-repo", fixture / "edit-new-repo"
        for d in (base_repo, new_repo):
            subprocess.run(["git", "init", "-q", str(d)], check=True)
            subprocess.run(["git", "-C", str(d), "-c", "user.name=authz", "-c", "user.email=authz@example.invalid",
                            "commit", "-q", "--allow-empty", "-m", "seed"], check=True)
        names, public, daemons = ("a", "own", "closed"), {}, []
        files = {n: fixture / ("edit-roots-" + n + ".json") for n in names}
        update = [{"target": "self", "name": "probe", "restarts": False, "argv": ["/bin/true"]}]
        for n in names:
            p = subprocess.run([runner_bin, "--runner-key-file", str(fixture / ("edit-" + n)), "--print-pubkey"],
                               capture_output=True, text=True, check=True)
            public[n] = re.search(r"[0-9a-f]{64}", p.stdout).group(0)
            c.ids["edit-key-" + n] = public[n]
            op("runner", "enroll", "--label", "authz-edit-" + n, *(["--bind", actor] if n == "own" else []), public[n])
            files[n].write_text(json.dumps({**({} if n == "closed" else {"remote_edit": True}),
                                            "roots": [{"path": str(base_repo)}], "update": update}) + "\n")

        def edit_rows():
            return {n: next((r for r in json.loads(op("ls", "--json"))["runners"] if r.get("key") == public[n]), None)
                    for n in names}

        def in_file(n):
            return [r["path"] for r in json.loads(files[n].read_text())["roots"]]
        try:
            for n in names:
                daemons.append(subprocess.Popen(
                    [runner_bin, "--runner-key-file", str(fixture / ("edit-" + n)), "--server-cid", c.args.server_cid,
                     "--roots-file", str(files[n]), "--agent-bin", "bash", "--hostname", "authz-edit-host-" + n],
                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
            end = time.monotonic() + 20
            want = {"a": "on", "own": "on", "closed": "off"}
            while {n: (r or {}).get("remote_edit") for n, r in edit_rows().items()} != want:
                assert time.monotonic() < end, "the auxiliary runners did not register with their remote_edit"
                time.sleep(.1)
            rid = {n: r["id"] for n, r in edit_rows().items()}
            for n in names:
                c.ids["edit-runner-" + n] = rid[n]
            before = {n: files[n].read_text() for n in names}
            add = lambda n: ["runner", "roots", "add", rid[n], str(new_repo)]
            unknown = "no connected runner in your runner_edit reach"

            # The bit: none of the other runner bits opens it.
            grant("runner_enroll,runner_admin,runner_maint,runner_view", "global")
            check("runner-edit/other-runner-bits-refused", add("a"), contains="runner_edit")
            check("runner-edit/other-runner-bits-max-tasks-refused", ["runner", "max-tasks", rid["a"], "3"], contains="runner_edit")
            # And it opens none of theirs.
            grant("runner_edit", "global")
            check("runner-edit/does-not-imply-maint", ["runner", "maint", rid["a"], "probe"], contains="runner_maint")
            check("runner-edit/does-not-imply-kick", ["runner", "kick", rid["a"]], contains="runner_enroll")
            # The runner's own file decides, whatever the grant.
            check("runner-edit/closed-file-refused", add("closed"), contains=str(files["closed"]))
            # The scope: an unbound key needs global.
            grant("runner_edit", "subtree")
            check("runner-edit/scope-unbound-refused", add("a"), contains=unknown)
            check("runner-edit/scope-unbound-label-refused", ["runner", "roots", "add", "authz-edit-a", str(new_repo)], contains=unknown)
            for n in names:
                assert files[n].read_text() == before[n], (n, "a refused edit changed the file")
            print("PASS runner-edit/refusals-left-every-file", flush=True)

            # The controls: the same requests, admitted.
            check("runner-edit/scope-bound-allowed", add("own"), True, "added " + str(new_repo), unchanged=False)
            assert in_file("own") == [str(base_repo), str(new_repo)], files["own"].read_text()
            grant("runner_edit", "global")
            check("runner-edit/global-allowed", ["runner", "roots", "add", "authz-edit-a", str(new_repo)], True,
                  "added " + str(new_repo), unchanged=False)
            assert in_file("a") == [str(base_repo), str(new_repo)], files["a"].read_text()
            check("runner-edit/global-max-tasks-allowed", ["runner", "max-tasks", rid["a"], "3"], True, "max_tasks=3", unchanged=False)
            after = json.loads(files["a"].read_text())
            assert after["max_tasks"] == 3 and after["remote_edit"] is True and len(after["update"]) == 1, after
            assert edit_rows()["a"]["max_tasks"] == 3, "ls does not show the new max_tasks"
            check("runner-edit/remove-allowed", ["runner", "roots", "rm", rid["a"], str(new_repo)], True,
                  "removed " + str(new_repo), unchanged=False)
            assert in_file("a") == [str(base_repo)], files["a"].read_text()
            grant("none", "none")
        finally:
            for d in daemons:
                d.terminate()
            for d in daemons:
                d.wait(timeout=10)
            for key in public.values():
                op("runner", "unenroll", "--force", key)

    if selected("runner-view"):
        # runner_view and its runners: condition (runner-view condition spec).
        # Two auxiliary runners on keys of their own serve one repo; the actor's
        # grant names "authz-view-in" alone, so every answer about
        # "authz-view-out" is the refused half and the one about the other its
        # control. "out" also has a root of its own, which no answer may show.
        runner_bin = str(Path(c.cli[0]).with_name("agent-runner"))
        view_repo, out_root = fixture / "view-repo", fixture / "view-out-root"
        for d in (view_repo, out_root):
            subprocess.run(["git", "init", "-q", str(d)], check=True)
            subprocess.run(["git", "-C", str(d), "-c", "user.name=authz", "-c", "user.email=authz@example.invalid",
                            "commit", "-q", "--allow-empty", "-m", "seed"], check=True)
        names, public, daemons, spawned = ("in", "out"), {}, [], []
        for n in names:
            p = subprocess.run([runner_bin, "--runner-key-file", str(fixture / ("view-" + n)), "--print-pubkey"],
                               capture_output=True, text=True, check=True)
            public[n] = re.search(r"[0-9a-f]{64}", p.stdout).group(0)
            c.ids["view-key-" + n] = public[n]
            op("runner", "enroll", "--label", "authz-view-" + n, public[n])

        def rows():
            return {n: next((r for r in json.loads(op("ls", "--json"))["runners"] if r.get("key") == public[n]), None)
                    for n in names}
        try:
            for n in names:
                roots = str(view_repo) + ("," + str(out_root) if n == "out" else "")
                daemons.append(subprocess.Popen(
                    [runner_bin, "--runner-key-file", str(fixture / ("view-" + n)), "--server-cid", c.args.server_cid,
                     "--roots", roots, "--no-worktree", "--max-tasks", "4", "--agent-bin", "bash",
                     "--hostname", "authz-view-host-" + n],
                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
            end = time.monotonic() + 20
            while not all(rows().values()):
                assert time.monotonic() < end, "the auxiliary runners did not register"
                time.sleep(.1)
            rid = {n: r["id"] for n, r in rows().items()}
            for n in names:
                c.ids["view-runner-" + n] = rid[n]
            secrets = ("authz-view-host-out", "authz-view-out", rid["out"], public["out"][:16], str(out_root))

            def clean(r):
                text = r["out"] + r["err"]
                assert not [s for s in secrets if s in text], ("the answer describes the runner outside the grant", r)
                return r

            def only(cond, caps="runner_view", scope="none", *extra):
                grant(caps, scope, "--scope-for", "runner_view=none",
                      "--grant-condition", "runner_view=runners:" + cond, *extra)

            def listing(name):
                doc = json.loads(check(name, ["ls", "--json"], True)["out"])
                return ({r["key"] for r in doc["runners"] if r.get("key") in public.values()},
                        doc["runners_limited"], doc["runners_withheld"], len(doc["runners"]))

            # The listing: all, the named one (said to be limited), none.
            grant("runner_view", "none")
            got = listing("runner-view/unconditioned-allowed")
            assert got[:3] == (set(public.values()), False, False), got
            grant("none", "global")
            assert listing("runner-view/missing-bit-lists-none") == (set(), False, True, 0)
            only("authz-view-in")
            assert listing("runner-view/named-allowed") == ({public["in"]}, True, False, 1)
            clean(check("runner-view/ls-text", ["ls"], True, "only the runners your runner_view names are shown"))
            clean(check("runner-view/ls-json", ["ls", "--json"], True))
            only(public["in"][:12])
            assert listing("runner-view/key-prefix-allowed") == ({public["in"]}, True, False, 1)

            # Connections: a global view of tasks beside the condition.
            only("authz-view-in", scope="global/none")
            conns = clean(check("runner-view/conns", ["conns", "--json"], True))["out"].splitlines()
            conns = [json.loads(line) for line in conns if line.strip()]
            assert sum(r.get("role") == "runner" for r in conns) == 1, conns

            # The process log: the other runner answers as one that is not there.
            only("authz-view-in", caps="runner_view,host_log")
            check("runner-view/log-allowed", ["runner", "log", rid["in"]], True)
            other = clean({**check("runner-view/log-other", ["runner", "log", rid["out"]]), "err": ""})
            assert other["code"] != 0, other
            missing = check("runner-view/log-unknown", ["runner", "log", "ff" * 16])

            def said(r, i):
                return (r["out"] + r["err"]).replace(i, "ID")
            denied = check("runner-view/log-other-again", ["runner", "log", rid["out"]])
            assert said(denied, rid["out"]) == said(missing, "ff" * 16), (denied, missing)

            # An open both runners could take.
            spawn = ["session", "new", "-d", "--repo", str(view_repo), "--agent", "bash", "--oneshot", "--prompt", "true"]
            grant("spawn,runner_view", "subtree")
            both = check("runner-view/ambiguous-unconditioned", spawn)
            assert all("authz-view-host-" + n in both["err"] for n in names), both
            only("authz-view-in", caps="spawn,runner_view", scope="subtree")
            hidden = clean(check("runner-view/ambiguous-limited", spawn, contains="runner_choice_hidden"))
            assert "authz-view-host-in" not in hidden["err"], ("one candidate was offered as if it were all", hidden)
            only("authz-view-in,authz-view-out", caps="spawn,runner_view", scope="subtree")
            both = check("runner-view/ambiguous-both-named", spawn)
            assert all("authz-view-host-" + n in both["err"] for n in names), both
            only("authz-view-in", caps="spawn,runner_view", scope="subtree")
            made = check("runner-view/pin-allowed", spawn + ["--runner", rid["in"]], True, unchanged=False)
            spawned.append(re.search(r"[0-9a-f]{32}", made["out"]).group(0))
            # The condition is about what is shown, not where a task may run.
            made = check("runner-view/pin-outside-still-opens-allowed", spawn + ["--host", "authz-view-host-out"], True,
                         unchanged=False)
            spawned.append(re.search(r"[0-9a-f]{32}", made["out"]).group(0))

            # Handing it down: inside the granter's set, and inherited.
            def child(cond, *extra):
                return ["session", "new", "-d", "--repo", str(view_repo), "--runner", rid["in"], "--agent", "bash",
                        "--caps", "runner_view", "--scope", "none", *extra,
                        *(["--scope-for", "runner_view=none", "--grant-condition", "runner_view=runners:" + cond] if cond else [])]

            def shown_to(task):
                row = next(t for t in json.loads(op("ls", "--json"))["tasks"] if t["id"] == task)
                return json.dumps(row["conditions_by_cap"])
            delegating = ("--delegate-caps", "runner_view", "--delegate-scope", "global")
            only("authz-view-in", "spawn,runner_view", "subtree", *delegating)
            clean({**check("runner-view/child-label-outside", child("authz-view-out"), contains="no enrolled runner key you may name"), "err": ""})
            check("runner-view/child-key-outside", child(public["out"]), contains="wider than yours")
            made = check("runner-view/child-inherits-allowed", child(""), True, unchanged=False)
            kid = re.search(r"[0-9a-f]{32}", made["out"]).group(0)
            spawned.append(kid)
            assert public["in"][:16] in shown_to(kid) and public["out"][:16] not in shown_to(kid), shown_to(kid)
            only("authz-view-in,authz-view-out", "spawn,runner_view", "subtree", *delegating)
            made = check("runner-view/child-both-allowed", child("authz-view-in,authz-view-out"), True, unchanged=False)
            kid = re.search(r"[0-9a-f]{32}", made["out"]).group(0)
            spawned.append(kid)
            assert public["out"][:16] in shown_to(kid), shown_to(kid)
            # Narrowing the granter with --cascade narrows the child.
            only("authz-view-in", "spawn,runner_view", "subtree", *delegating, "--cascade")
            assert public["in"][:16] in shown_to(kid) and public["out"][:16] not in shown_to(kid), shown_to(kid)
            print("PASS runner-view/cascade-narrows-child", flush=True)
            for bad, why in (("*", "does not take *"), ("authz-view-host-in", "no enrolled runner key you may name")):
                refusal = ""
                try:
                    only(bad)
                except AssertionError as e:
                    refusal = str(e)
                assert why in refusal, (bad, refusal or "accepted as a runner")
            print("PASS runner-view/star-and-hostname-refused", flush=True)
            grant("none", "none", "--delegate-caps", "none", "--delegate-scope", "subtree")
        finally:
            for t in spawned:
                op("cancel", t)
            for d in daemons:
                d.terminate()
            for d in daemons:
                d.wait(timeout=10)
            for key in public.values():
                op("runner", "unenroll", "--force", key)

    if selected("runner-scope"):
        # A runner rented for one task (an ephemeral EC2 runner) is set up by a
        # script holding a credential, not the operator: it spawns its own task,
        # enrolls a key bound to that task, and adds the dial record the server
        # reaches the runner through. runner_enroll is scoped by a key's binding
        # (bound enrollment, C1), so a subtree credential enrolls keys bound to
        # its own tasks and nothing else; runner_admin is scoped the same way,
        # through the key a dial record dials (runner_admin by scope, R1), and a
        # hosts: condition bounds the names and ports a record may carry (R3-R7).
        runner_bin = str(Path(c.cli[0]).with_name("agent-runner"))

        def runner_key(name):
            p = subprocess.run([runner_bin, "--runner-key-file", str(fixture / name), "--print-pubkey"],
                               capture_output=True, text=True, check=True)
            return re.search(r"[0-9a-f]{64}", p.stdout).group(0)

        def keys():
            return {json.loads(line)["key"]: json.loads(line)["bound_tasks"]
                    for line in op("runner", "keys", "--json").splitlines() if line.strip()}

        def record_ids():
            return set(re.findall(r"(?m)^([0-9a-f]{8})\b", op("runner", "dial", "ls")))

        def free_candidate():
            with socket.socket() as reserved:
                reserved.bind(("127.0.0.1", 0))
                return "ws:127.0.0.1:" + str(reserved.getsockname()[1]) + "-*"

        # The instance's own runner key, enrolled unbound by the operator.
        unbound_existing = next(k for k, bound in keys().items() if not bound)
        seed = fixture / "runner-scope.seed"
        public = re.search(r"[0-9a-f]{64}", op("credential", "keygen", "--out", str(seed))).group(0)
        issued = op("credential", "new", "--ttl", "1h", "--name", "runner-scope", "--pubkey", public,
                    "--caps", "spawn,runner_enroll,runner_admin", "--scope", "subtree")
        cred = re.search(r"[0-9a-f]{32}", issued).group(0)
        c.ids["runner-scope-credential"] = cred
        op("credential", "bind", "--file", str(seed), cred)
        cr = credential_request(seed)

        made = check("runner-scope/spawn-own-task", ["session", "new", "-d", "--repo", c.args.repo,
                                                     "--agent", "bash", "--oneshot", "--prompt", "true"],
                     True, unchanged=False, request_fn=cr)
        own = made["out"].strip()
        assert re.fullmatch("[0-9a-f]{32}", own), made
        c.ids["runner-scope-own-task"] = own
        c.wait_done(own)
        assert c.state()[own]["created_by"] == cred, c.state()[own]

        bound_key, outside_key, unbound_key = (runner_key("runner-scope-" + n) for n in ("own", "outside", "unbound"))
        before = keys()
        check("runner-scope/enroll-unbound-refused", ["runner", "enroll", unbound_key], request_fn=cr,
              contains="an unbound key needs runner_enroll at global scope")
        check("runner-scope/enroll-bound-outside-refused", ["runner", "enroll", "--bind", target, outside_key],
              request_fn=cr, contains="a --bind task is outside your runner_enroll scope")
        assert keys() == before, "a refused enroll wrote a key"
        check("runner-scope/enroll-bound-own-allowed", ["runner", "enroll", "--bind", own, bound_key], True,
              "enrolled " + bound_key[:16], request_fn=cr)
        assert keys().get(bound_key) == [own], keys()
        listed = check("runner-scope/keys-filtered", ["runner", "keys", "--json"], True, request_fn=cr)
        seen = {json.loads(line)["key"] for line in listed["out"].splitlines() if line.strip()}
        assert seen == {bound_key}, ("a subtree credential lists only keys bound to its tasks", seen)
        before = keys()
        check("runner-scope/unenroll-unbound-refused", ["runner", "unenroll", unbound_existing], request_fn=cr)
        assert keys() == before, "a refused unenroll removed a key"

        # runner_admin: one record the credential adds on its own key, one the
        # operator adds on the unbound key.
        existing = record_ids()
        check("runner-scope/dial-add-own-key-allowed",
              ["runner", "dial", "add", "--key", bound_key, free_candidate()], True, request_fn=cr)
        (own_record,) = record_ids() - existing
        c.ids["runner-scope-own-record"] = own_record
        row = next(line for line in op("runner", "dial", "ls").splitlines() if line.startswith(own_record))
        assert "by=task:" + cred in row, ("the record names the credential that added it", row)
        existing = record_ids()
        op("runner", "dial", "add", "--key", unbound_existing, free_candidate())
        (operator_record,) = record_ids() - existing
        c.ids["runner-scope-operator-record"] = operator_record
        # Each refusal beside the allowed call on the credential's own record.
        listed = check("runner-scope/dial-ls-own-only", ["runner", "dial", "ls"], True, own_record, request_fn=cr)
        assert operator_record not in listed["out"], ("a scoped dial ls showed the operator's record", listed)
        existing = record_ids()
        check("runner-scope/dial-add-unbound-key-refused",
              ["runner", "dial", "add", "--key", unbound_existing, free_candidate()],
              contains="no enrolled key has that prefix", request_fn=cr)
        assert record_ids() == existing, "a refused dial add stored a record"
        check("runner-scope/dial-rm-operator-record-refused", ["runner", "dial", "rm", operator_record],
              contains="no dial record", request_fn=cr)
        assert operator_record in record_ids(), "a refused dial rm removed the record"
        check("runner-scope/dial-runner-outside-reach", ["server", "dial-runner", free_candidate()],
              contains="needs runner_admin global and with no condition", request_fn=cr)
        check("runner-scope/dial-rm-own-record-allowed", ["runner", "dial", "rm", own_record], True, request_fn=cr)
        op("runner", "dial", "rm", operator_record)
        op("runner", "unenroll", bound_key)
        assert own_record not in record_ids()

        # The rental end to end, from a credential with no task of its own yet:
        # a background task pinned to a hostname no runner has waits queued; a
        # key bound to it is enrolled, a runner with that hostname listens, the
        # dial record reaches it, and the task runs there. The listening runner
        # takes the instance runner's agent arguments, so it can run the task.
        instance_argv = None
        for proc in Path("/proc").iterdir():
            try:
                argv = (proc / "cmdline").read_bytes().split(b"\0")[:-1]
            except OSError:
                continue
            argv = [a.decode() for a in argv]
            if argv and argv[0].endswith("agent-runner") and "--server-cid" in argv \
                    and argv[argv.index("--server-cid") + 1] == c.args.server_cid:
                instance_argv = argv
                break
        assert instance_argv, "the instance's runner process was not found"
        agent_flags, skip = [], {"--server-cid", "--runner-key-file", "--roots", "--hostname", "--max-tasks"}
        i = 1
        while i < len(instance_argv):
            flag = instance_argv[i]
            takes_value = i + 1 < len(instance_argv) and not instance_argv[i + 1].startswith("--")
            if flag not in skip and flag != "--no-worktree":
                agent_flags += instance_argv[i:i + 2] if takes_value else [flag]
            i += 2 if takes_value else 1
        agent = Path(instance_argv[instance_argv.index("--agent-bin") + 1]).name
        host = "authz-rent-" + actor[:8]
        # The rental runs from a credential whose runner_admin carries a hosts:
        # condition: the name localhost and the address 127.0.0.2 on one port
        # (R13, R14). localhost may resolve to ::1 first, so the listener takes
        # every address (an empty host); 127.0.0.2 is loopback on Linux.
        candidate = free_candidate()
        port = candidate.split(":")[2].split("-")[0]
        rent_seed = fixture / "runner-scope-rent.seed"
        rent_pub = re.search(r"[0-9a-f]{64}", op("credential", "keygen", "--out", str(rent_seed))).group(0)
        issued = op("credential", "new", "--ttl", "1h", "--name", "runner-scope-rent", "--pubkey", rent_pub,
                    "--caps", "spawn,runner_enroll,runner_admin", "--scope", "subtree",
                    "--scope-for", "runner_admin=subtree",
                    "--grant-condition", "runner_admin=hosts:localhost,127.0.0.2+ports:" + port)
        rent_cred = re.search(r"[0-9a-f]{32}", issued).group(0)
        c.ids["runner-scope-rent-credential"] = rent_cred
        op("credential", "bind", "--file", str(rent_seed), rent_cred)
        op("credential", "revoke", cred)
        cred, cr = rent_cred, credential_request(rent_seed)
        opened = check("runner-scope/rent-open-queued",
                       ["session", "new", "--background", "--host", host, "--repo", c.args.repo,
                        "--agent", agent, "--prompt", "rented-marker", "--deadline", "2m"],
                       True, unchanged=False, request_fn=cr)
        rented = re.search(r"[0-9a-f]{32}", opened["out"] + opened["err"]).group(0)
        c.ids["runner-scope-rented-task"] = rented
        assert c.state()[rented]["status"] == "queued", c.state()[rented]
        assert c.state()[rented]["created_by"] == cred, c.state()[rented]
        rent_key = runner_key("runner-scope-rent")
        check("runner-scope/rent-enroll-bound", ["runner", "enroll", "--bind", rented, rent_key], True,
              request_fn=cr)
        log = fixture / "runner-scope-rent.log"
        data_dir = Path(instance_argv[instance_argv.index("--runner-key-file") + 1]).parent / "data"
        listener = subprocess.Popen([runner_bin, "--listen", ":" + port,
                                     "--server-pubkey-file", str(data_dir / "server-key.pub"),
                                     "--runner-key-file", str(fixture / "runner-scope-rent"),
                                     "--hostname", host, "--roots", c.args.repo, "--no-worktree",
                                     "--max-tasks", "4", *agent_flags],
                                    stdout=log.open("w"), stderr=subprocess.STDOUT)
        try:
            # The task may be placed before the answer returns: its row changes.
            # 127.0.0.1 is the same host as localhost and 127.0.0.2, and is
            # still outside: a name entry admits no address (R13), and an
            # address entry only its own address.
            for label, outside in (("other-address", "ws:127.0.0.1:" + port + "-*"),
                                   ("other-port", "ws:localhost:" + str(int(port) + 1) + "-*"),
                                   ("other-name", "ws:other.invalid:" + port + "-*")):
                existing = record_ids()
                check("runner-scope/rent-dial-add-" + label + "-outside-condition",
                      ["runner", "dial", "add", "--key", rent_key, outside],
                      contains="outside your runner_admin condition", request_fn=cr)
                assert record_ids() == existing, ("a refused dial add stored a record", label)
            check("runner-scope/rent-dial-add", ["runner", "dial", "add", "--key", rent_key,
                                                 "ws:localhost:" + port + "-*"], True,
                  unchanged=False, request_fn=cr)
            end = time.monotonic() + 60
            while c.state()[rented]["status"] in ("queued", "running", "detached"):
                assert time.monotonic() < end, ("the rented task did not finish", c.state()[rented])
                time.sleep(.2)
            assert c.state()[rented]["status"] == "succeeded", c.state()[rented]
            assert "task_id=" + rented in log.read_text(), "the rented task did not run on the rented runner"
            print("PASS runner-scope/rent-ran-on-rented-runner", flush=True)
            # The address entry admits its address; the record is removed by
            # the credential that added it.
            existing = record_ids()
            check("runner-scope/rent-dial-add-address", ["runner", "dial", "add", "--key", rent_key,
                                                         "ws:127.0.0.2:" + port + "-*"], True,
                  unchanged=False, request_fn=cr)
            (address_record,) = record_ids() - existing
            check("runner-scope/rent-dial-rm-address", ["runner", "dial", "rm", address_record], True,
                  unchanged=False, request_fn=cr)
            assert address_record not in record_ids(), "the address record was not removed"
        finally:
            listener.terminate()
            listener.wait(timeout=10)
            op("runner", "unenroll", rent_key)
        op("credential", "revoke", cred)

    if selected("connection"):
        assert c.args.connection_probe, "build connection_probe.go and pass --connection-probe"
        grant("exec_run", "ids:" + target)
        probe = subprocess.Popen(c.cli + ["exec", actor, c.args.connection_probe, c.args.server_cid],
                                 stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                 text=True, bufsize=1)
        def connected(*argv):
            probe.stdin.write(json.dumps(list(argv)) + "\n")
            probe.stdin.flush()
            line = probe.stdout.readline()
            assert line, "persistent connection probe ended"
            return json.loads(line)
        argv = ["exec", target, "echo", "connected-marker"]
        try:
            check("same-connection/initially-allowed", argv, True, "connected-marker", request_fn=connected)
            grant("none", "global")
            check("same-connection/revoked-bit", argv, request_fn=connected)
            grant("exec_run", "ids:" + actor)
            check("same-connection/narrowed-scope", argv, request_fn=connected)
            grant("exec_run", "ids:" + target)
            check("same-connection/restored-grant", argv, True, "connected-marker", request_fn=connected)
        finally:
            probe.stdin.close()
            try:
                probe.wait(timeout=5)
            except subprocess.TimeoutExpired:
                probe.terminate()
                probe.wait(timeout=5)

    if selected("limits"):
        argv = ["session", "new", "-d", "--repo", c.args.repo, "--agent", "bash", "--oneshot", "--prompt", "true"]
        grant("spawn", "global", "--spawn-depth", "0")
        check("spawn-limit/depth-zero", argv)
        grant("spawn", "global", "--spawn-depth", "unbounded", "--max-descendants", "0")
        check("spawn-limit/descendants-zero", argv)
        grant("spawn", "global", "--max-descendants", "unbounded")
        r = check("spawn-limit/restored", argv, True, unchanged=False)
        child = r["out"].strip()
        c.ids["limit-child"] = child
        c.wait_done(child)
    if selected("transcript"):
        # Only an artificial session under an explicitly isolated directory is
        # read. Never search the operator's real agent history for fixtures.
        assert c.args.transcript_root, "set dummy PI_CODING_AGENT_SESSION_DIR and pass --transcript-root"
        directory = Path(c.args.transcript_root) / actor
        directory.mkdir(parents=True)
        sid = "authz-session-" + actor
        session = directory / (sid + ".jsonl")
        session.write_text(json.dumps({"type": "session", "id": sid, "cwd": c.args.repo,
                                       "timestamp": "2026-11-30T00:00:00Z"}) + "\n" +
                           json.dumps({"type": "message", "message": "artificial-transcript-marker"}) + "\n")
        # The directory is the repo itself (a no-worktree task). The matrices
        # grant exec_run too because the baseline needed it for such a session;
        # the last case shows the current revision no longer does (B-D2,
        # amended 2026-12-20).
        matrix("transcript-ls", ["transcript", "ls", target], "transcript_read,exec_run", contains=sid)
        matrix("transcript-files", ["transcript", "ls", target, sid], "transcript_read,exec_run", contains=sid)
        matrix("transcript-get", ["transcript", "get", target, sid, session.name],
               "transcript_read,exec_run", contains="artificial-transcript-marker")
        matrix("transcript-time", ["transcript", "time", target, sid],
               "transcript_read,exec_run", contains=sid)
        grant("transcript_read", "ids:" + target)
        r = check("transcript-shared/ls-with-transcript-read-alone", ["transcript", "ls", target], True)
        c.observe("transcript-shared/transcript-read-alone", "listed" if sid in r["out"] else "hidden")

    # A function of its own: the sections share one scope, and its loop names
    # are other sections' variables.
    def agents():
        # The agents: condition on spawn, resume and transcript_read (agents
        # condition spec). The runner serves "bash" and "authz-sealed", one
        # program under two profile names; the actor's grant names "bash", so
        # each refusal is the other name (or an arg) and its control the same
        # command inside the condition.
        refused = "agent_not_permitted"
        other = "authz-sealed"

        def started(argv_label, argv, allowed, contains=None):
            before = set(c.state())
            r = check("agents/" + argv_label, argv, allowed, contains, unchanged=not allowed)
            made = set(c.state()) - before
            assert len(made) == (1 if allowed else 0), (argv_label, made)
            for t in made:
                c.ids["agents/" + argv_label] = t
                op("cancel", t)
                c.wait_done(t)
            return next(iter(made), None)

        def bound(cond, caps="spawn", scope="global", *extra):
            grant(caps, scope, "--scope-for", "spawn=none", "--grant-condition", "spawn=agents:" + cond, *extra)

        def new_with(agent, *flags):
            return ["session", "new", "-d", "--repo", c.args.repo, "--agent", agent, *flags]

        grant("spawn", "global")
        started("unconditioned-allowed", new_with(other, "--agent-arg=--norc"), True)
        bound("bash")
        started("spawn-named-allowed", new_with("bash"), True)
        started("spawn-other-refused", new_with(other), False, refused)
        started("spawn-arg-refused", new_with("bash", "--agent-arg=--norc"), False, refused)
        started("spawn-oneshot-refused", new_with(other, "--oneshot", "--prompt", "true"), False, refused)
        bound("bash+args:--norc")
        started("spawn-arg-allowed", new_with("bash", "--agent-arg=--norc"), True)
        started("spawn-other-arg-refused", new_with("bash", "--agent-arg=--noprofile"), False, refused)

        # Resuming: judged by the resume condition, on an ended task in reach.
        ended = c.new("agents-ended", "--oneshot", "--prompt", "true")
        c.wait_done(ended)
        resume = ["session", "new", "-d", "--resume", ended, "--oneshot", "--prompt", "true", "--agent"]
        grant("resume", "ids:" + ended, "--scope-for", "resume=ids:" + ended,
              "--grant-condition", "resume=agents:bash")
        check("agents/resume-other-refused", resume + [other], contains=refused)
        check("agents/resume-named-allowed", resume + ["bash"], True, unchanged=False)
        c.wait_done(ended)

        # A schedule is judged where it is saved.
        def sched(agent):
            return ["schedule", "new", "--cron", "0 0 1 1 *", "--tz", "UTC", "--repo", c.args.repo,
                    "--agent", agent, "--oneshot", "--prompt", "true", "--deadline", "20s"]
        bound("bash", "spawn,schedule_edit")
        listing = op("schedule", "ls", "--json")
        check("agents/schedule-other-refused", sched(other), contains=refused)
        assert op("schedule", "ls", "--json") == listing, "a refused schedule new wrote a schedule"
        made = check("agents/schedule-named-allowed", sched("bash"), True, unchanged=False)
        sid = re.search(r"schedule new ([0-9a-f]{32})", made["out"]).group(1)
        c.ids["agents-schedule"] = sid
        op("schedule", "rm", sid)

        # Deciding an issue starts its proposal's agent; a refusal leaves it open.
        bound("bash", "issue_edit,issue_decide,spawn")
        for agent in (other, "bash"):
            filed = check("agents/issue-filed-" + agent,
                          ["issue", "new", "--title", "authz agents " + agent, "--repo", c.args.repo,
                           "--agent", agent, "--proposal", "noop"], True, unchanged=False)
            issue = re.search(r"[0-9a-f]{32}", filed["out"] + filed["err"]).group(0)
            c.ids["agents-issue-" + agent] = issue
            ok = agent == "bash"
            check("agents/decide-" + ("named-allowed" if ok else "other-refused"),
                  ["issue", "decide", "--proposal", "0", issue], ok, None if ok else refused, unchanged=not ok)
            by = [t["id"] for t in json.loads(op("ls", "--json"))["tasks"] if t.get("issue_id") == issue]
            assert len(by) == (1 if ok else 0), (agent, by)
            if ok:
                c.wait_done(by[0])
            else:
                assert not json.loads(op("issue", "show", "--json", issue)).get("decision"), "a refused decision was kept"

        # A child is inside its granter's condition, and inherits it unwritten.
        bound("bash", "spawn", "global", "--delegate-caps", "spawn", "--delegate-scope", "global")
        child_flags = ("--caps", "spawn", "--scope", "none")
        started("child-wider-refused", new_with("bash", *child_flags, "--scope-for", "spawn=none",
                                                "--grant-condition", "spawn=agents:bash," + other), False, "the condition on spawn is wider than yours")
        r = check("agents/child-unwritten-allowed", new_with("bash", *child_flags), True, unchanged=False)
        child = re.search(r"[0-9a-f]{32}", r["out"]).group(0)
        c.ids["agents-child"] = child
        for agent, code in ((other, False), ("bash", True)):
            r = json.loads(op("exec", child, "python3", "-c", c.inner, c.cli[0], *new_with(agent)))
            assert (r["code"] == 0) == code and (code or refused in r["out"] + r["err"]), (agent, r)
            print("PASS", "agents/grandchild-" + agent, flush=True)

        # resume left open beside a conditioned spawn is said, not refused.
        said = subprocess.run([*c.cli, "caps", "set", actor, "--caps", "spawn,resume", "--scope", "subtree", "--keep-conns",
                               "--scope-for", "spawn=none", "--grant-condition", "spawn=agents:bash"],
                              capture_output=True, text=True, check=True)
        assert "warn=agents_unbound:resume" in said.stdout + said.stderr, said
        assert "warn=agents_unbound:resume" in op("ls"), "ls does not warn"
        bound("bash", "spawn", "subtree")
        assert "warn=agents_unbound" not in op("ls"), "ls warns of a bound grant"
        print("PASS agents/unbound-warning", flush=True)

        # transcript_read by store: a session in the pi store, artificial.
        assert c.args.transcript_root, "set dummy PI_CODING_AGENT_SESSION_DIR and pass --transcript-root"
        directory = Path(c.args.transcript_root) / ("agents-" + actor)
        directory.mkdir(parents=True)
        psid = "authz-agents-" + actor
        (directory / (psid + ".jsonl")).write_text(
            json.dumps({"type": "session", "id": psid, "cwd": c.args.repo, "timestamp": "2026-11-30T00:00:00Z"}) + "\n" +
            json.dumps({"type": "message", "message": "agents-transcript-marker"}) + "\n")
        reads = {"ls": [target], "files": [target, psid], "get": [target, psid, psid + ".jsonl"], "time": [target, psid]}
        for stores, ok in (("pi", True), ("claude", False)):
            grant("transcript_read", "ids:" + target, "--scope-for", "transcript_read=ids:" + target,
                  "--grant-condition", "transcript_read=agents:" + stores)
            for what, args in reads.items():
                argv = ["transcript", "ls" if what == "files" else what, *args]
                r = check("agents/transcript-" + what + ("-allowed" if ok else "-refused"), argv,
                          ok, ("agents-transcript-marker" if what == "get" else psid) if ok else "store_error")
                assert ok or "agents-transcript-marker" not in r["out"] + r["err"], (what, r)

    if selected("agents"):
        agents()

    def kept_condition():
        # A scope is written whole, conditions included, so a re-grant that
        # writes one without the recorded condition drops it, and one that
        # writes a wider condition replaces it. The actor holds
        # `resume` alone: it has no condition of its own to compare with, on a
        # bit it does not hold. Two kinds, a target condition and an agent set.
        # Every widens() below is refused, naming the bit, with nothing changed;
        # a narrowing is applied, with a warning that the actor cannot undo it.
        def widens(label, argv, cap, cond):
            check("kept-condition/" + label + "-refused", argv, contains=cap + " " + cond + " →")

        undo = "you cannot undo this condition change yourself"

        def conditions():
            row = c.state()[child]
            return (row["conditions_by_cap"] or {}) if row["caps"] == cap else {"caps changed": row["caps"]}

        grant("spawn", "subtree")
        child = request("session", "new", "-d", "--repo", c.args.repo, "--agent", "bash",
                        "--oneshot", "--prompt", "true")["out"].strip()
        assert re.fullmatch("[0-9a-f]{32}", child), child
        c.ids["kept-condition-child"] = child
        c.wait_done(child)
        grant("resume,schedule_edit", "subtree", "--delegate-caps", "none", "--delegate-scope", "subtree")
        regrant = ["caps", "set", child]
        resume = ["session", "new", "-d", "--resume", child, "--agent", "bash", "--oneshot", "--prompt", "true"]

        for cap, rank, cond, wider in (("forward_local", "subtree", "ports:22", "ports:1-65535"),
                                       ("spawn", "none", "agents:bash", "agents:authz-sealed,bash")):
            def scope(condition):
                return ["--scope", "subtree", "--scope-for", cap + "=" + rank, "--grant-condition", cap + "=" + condition]

            def restore():
                op("caps", "set", child, "--caps", cap, *scope(cond))
                assert conditions() == {cap: cond}, c.state()[child]

            def kept(label, argv):
                restore()
                r = check("kept-condition/" + cap + "/" + label + "-allowed", argv, True, unchanged=False)
                c.wait_done(child)
                assert conditions() == {cap: cond}, (label, c.state()[child])
                assert undo not in r["out"] + r["err"], (label, r)

            def narrows(label, argv, preview=False):
                op("caps", "set", child, "--caps", cap, *scope(wider))
                r = check("kept-condition/" + cap + "/" + label + "-warned", argv, True, undo, unchanged=preview)
                assert cap + " " + wider + " → " + cond in r["out"] + r["err"], (label, r)
                if not preview:
                    c.wait_done(child)
                    assert conditions() == {cap: cond}, (label, c.state()[child])

            for verb, argv in (("caps-set", regrant), ("resume", resume)):
                # Controls: no scope written keeps the recorded one, and the
                # same condition written out is no change.
                kept(verb + "-no-scope", argv + (["--max-descendants", "3"] if verb == "caps-set" else []))
                kept(verb + "-condition-written", argv + scope(cond))
                for how, written in (("unwritten", ["--scope", "subtree"]), ("wider", scope(wider))):
                    restore()
                    widens(cap + "/" + verb + "-" + how, argv + written, cap, cond)
                narrows(verb + "-narrower", argv + scope(cond))
            narrows("what-if-narrower", ["caps", "what-if", child, *scope(cond)], preview=True)
            restore()
            widens(cap + "/what-if-unwritten", ["caps", "what-if", child, "--scope", "subtree"], cap, cond)

            # The operator may drop it, and narrow it without the warning.
            restore()
            op("caps", "set", child, "--scope", "subtree")
            assert conditions() == {}, c.state()[child]
            r = c.run([*c.cli, "caps", "set", child, *scope(cond)])
            assert r["code"] == 0 and undo not in r["out"] + r["err"], r
            print("PASS", "kept-condition/" + cap + "/operator-drop-allowed", flush=True)

        # An edit of a schedule recomputes its whole grant with the editor as
        # granter, so it is refused by the bit itself: no gap there.
        out = op("schedule", "new", "--cron", "0 0 1 1 *", "--tz", "UTC", "--task", child, "--agent", "bash",
                 "--oneshot", "--prompt", "true", "--deadline", "20s", "--caps", "forward_local", "--scope", "subtree",
                 "--scope-for", "forward_local=subtree", "--grant-condition", "forward_local=ports:22")
        sid = re.search(r"schedule new ([0-9a-f]{32})", out).group(1)
        c.ids["kept-condition-schedule"] = sid
        before = op("schedule", "show", "--json", sid)
        check("kept-condition/schedule-edit-refused", ["schedule", "edit", "--scope", "subtree", sid],
              contains="forward_local not held by you")
        assert op("schedule", "show", "--json", sid) == before, "a refused schedule edit changed the schedule"
        op("schedule", "rm", sid)

    def kept_range():
        # The same rewrite, on the RANGE: which tasks a bit the actor does not
        # hold reaches. The operator gave the child forward_local over itself
        # alone (none); the actor holds `resume` and not that bit.
        #
        # Every widens() below is refused, naming the bit and both ranges, with
        # nothing changed; a narrowing is applied, with a warning that the actor
        # cannot undo it.
        cap, undo = "forward_local", "you cannot undo this range change yourself"

        def reach():
            row = c.state()[child]
            return row["scope_by_cap"].get(cap) if row["caps"] == cap else "caps changed: " + str(row["caps"])

        def restore():
            op("caps", "set", child, "--caps", cap, "--scope", "subtree", "--scope-for", cap + "=none")
            assert reach() == "none", c.state()[child]

        def widens(label, argv, now):
            restore()
            check("kept-condition/range/" + label + "-refused", argv, contains=cap + " range none → " + now)

        def narrows(label, argv, preview=False):
            op("caps", "set", child, "--caps", cap, "--scope", "subtree")
            r = check("kept-condition/range/" + label + "-warned", argv, True, undo, unchanged=preview)
            assert cap + " range subtree → none" in r["out"] + r["err"], (label, r)
            if not preview:
                c.wait_done(child)
                assert reach() == "none", (label, c.state()[child])

        def kept(label, argv):
            restore()
            r = check("kept-condition/range/" + label + "-allowed", argv, True, unchanged=False)
            c.wait_done(child)
            assert reach() == "none", (label, c.state()[child])
            assert undo not in r["out"] + r["err"], (label, r)

        grant("spawn", "subtree")
        child = request("session", "new", "-d", "--repo", c.args.repo, "--agent", "bash",
                        "--oneshot", "--prompt", "true")["out"].strip()
        assert re.fullmatch("[0-9a-f]{32}", child), child
        c.ids["kept-range-child"] = child
        c.wait_done(child)
        grant("resume", "subtree", "--delegate-caps", "none", "--delegate-scope", "subtree")
        written = ["--scope", "subtree", "--scope-for", cap + "=none"]
        named = ["--scope", "subtree", "--scope-for", cap + "=ids:" + actor]
        for verb, argv in (("caps-set", ["caps", "set", child]),
                           ("resume", ["session", "new", "-d", "--resume", child, "--agent", "bash",
                                       "--oneshot", "--prompt", "true"])):
            # Controls: no scope written keeps the recorded range, and the same
            # range written out is no change.
            kept(verb + "-no-scope", argv + (["--max-descendants", "3"] if verb == "caps-set" else []))
            kept(verb + "-range-written", argv + written)
            widens(verb + "-unwritten", argv + ["--scope", "subtree"], "subtree")
            # The actor's own id: the child's bit then reaches the actor.
            widens(verb + "-id-added", argv + named, "ids:" + actor)
            narrows(verb + "-narrower", argv + written)
        widens("caps-set-cascade", ["caps", "set", child, "--cascade", "--scope", "subtree"], "subtree")
        widens("what-if-unwritten", ["caps", "what-if", child, "--scope", "subtree"], "subtree")
        narrows("what-if-narrower", ["caps", "what-if", child, *written], preview=True)

        # The operator may widen it, and narrow it without the warning.
        restore()
        op("caps", "set", child, "--scope", "subtree")
        assert reach() == "subtree", c.state()[child]
        r = c.run([*c.cli, "caps", "set", child, *written])
        assert r["code"] == 0 and undo not in r["out"] + r["err"], r
        print("PASS", "kept-condition/range/operator-widen-allowed", flush=True)

    def widened_visibility():
        # What the child SEES decides nothing for forward_tap, exec_tap and
        # `forward kill` (decided 2026-12-25): the range of the bit does, before
        # and after a re-grant that widens only the visibility.
        #
        # The operator gave the child bits over its subtree that the actor
        # neither holds nor may delegate, and a view of itself alone. set-parent
        # still finds its target among the tasks the child sees; that is
        # recorded here, not decided. A resize happens inside an attach, which
        # needs exec_view (the one bit here the actor may grant) over the task.
        given = "forward_tap,exec_tap,forward_local,reparent,exec_resize"
        ranges = ["--scope-for", given + "=subtree"]

        def as_kid(*argv):
            return json.loads(op("exec", kid, "python3", "-c", c.inner, c.cli[0], *argv))

        def uses(label, usable, argv, marker=None, changes=False):
            """The child runs argv; a success is the tapped bytes, or the effect child_uses checks."""
            r = check("kept-visibility/" + label + ("-allowed" if usable else "-refused"), argv, usable,
                      marker if usable else None, request_fn=bounded(marker, task=kid) if marker else as_kid,
                      unchanged=not (usable and changes))
            assert usable or re.search("no such|not found|required capability|denied", r["out"] + r["err"]), (label, r)
            return r

        def child_uses(label, found, resizes):
            """found: set-parent finds the grandchild, which the child has to see for it."""
            for name, there, not_mine, argv, marker in (
                    ("forward-tap", forward, other_forward, ["forward", "tap", "--raw", "--dir", "from-target"], "forward-tap-marker"),
                    ("exec-tap", running, other_running, ["exec", "tap", "--raw", "--chan", "stdout"], "exec-tap-marker"),
                    ("forward-kill", None, other_forward, ["forward", "kill"], None)):
                if there:
                    uses(label + "/" + name, True, [*argv, there], marker)
                # A task outside the operator's range, seen by the child in the
                # rank route: refused, and as an id that names nothing is.
                answers = [(r["code"], (r["out"] + r["err"]).replace(i, "ID")) for i, r in
                           ((i, uses(label + "/" + which + "-" + name, False, [*argv, i], marker))
                            for which, i in (("outside-range", not_mine), ("no-such", "987654321")))]
                assert answers[0] == answers[1], (label, name, answers)
            uses(label + "/set-parent", found, ["caps", "set-parent", "--parent", sibling, grandchild], changes=True)
            assert c.state()[grandchild]["created_by"] == (sibling if found else kid), label
            op("caps", "set-parent", "--parent", kid, grandchild)
            # Another size each time: a size already set would answer success
            # to an observer whose resize is ignored.
            rows = next(sizes)
            uses(label + "/resize", resizes, ["session", "resize", "--size", str(rows) + "x110", grandchild])
            seen = op("session", "exec", grandchild, "stty size")
            assert ((str(rows) + " 110") in seen) == resizes, (label, seen)
            with tappable_forward(grandchild) as doomed:
                uses(label + "/forward-kill", True, ["forward", "kill", doomed])
                left = [str(json.loads(line)["forward_id"]) for line in op("forward", "ls", "--json").splitlines()]
                assert doomed not in left and other_forward in left, (label, doomed, left)

        def lists_own_range():
            """`exec ls` also shows the exec this very question runs in."""
            seen = [{str(json.loads(line)[key]) for line in as_kid(verb, "ls", "--json")["out"].splitlines()}
                    for verb, key in (("forward", "forward_id"), ("exec", "exec_id"))]
            assert forward in seen[0] and other_forward not in seen[0], seen
            assert running in seen[1] and other_running not in seen[1], seen

        def restore(rank="subtree"):
            op("caps", "set", kid, "--caps", given + ",exec_view", "--scope", "none", "--scope-for", given + "=" + rank)

        grant("spawn", "subtree")
        kid = request("session", "new", "-d", "--repo", c.args.repo, "--agent", "bash")["out"].strip()
        assert re.fullmatch("[0-9a-f]{32}", kid), kid
        c.ids["kept-visibility-child"] = kid
        op("caps", "set", kid, "--caps", "spawn", "--scope", "subtree")
        grandchild = as_kid("session", "new", "-d", "--repo", c.args.repo, "--agent", "bash")["out"].strip()
        assert re.fullmatch("[0-9a-f]{32}", grandchild), grandchild
        c.ids["kept-visibility-grandchild"] = grandchild
        sibling = as_kid("session", "new", "-d", "--repo", c.args.repo, "--agent", "bash")["out"].strip()
        assert re.fullmatch("[0-9a-f]{32}", sibling), sibling
        c.ids["kept-visibility-sibling"] = sibling
        op("session", "resize", "--size", "30x110", grandchild)
        sizes = iter(range(31, 99))
        grant("resume,exec_view", "global", "--delegate-caps", "exec_view", "--delegate-scope", "global")

        routes = (("rank", ["--scope", "global/none", *ranges], False),
                  ("vis-ids", ["--scope", "none+vis-ids:" + grandchild, *ranges], False),
                  ("exec-view-ids", ["--scope", "none", *ranges, "--scope-for", "exec_view=ids:" + grandchild], True))
        with tappable_exec(grandchild) as running, tappable_forward(grandchild) as forward, \
                tappable_exec(target) as other_running, tappable_forward(target) as other_forward:
            restore()
            child_uses("before", False, False)
            # The control for the writes: the same scope written again shows
            # nothing more and changes nothing the child can do.
            check("kept-visibility/same-scope-allowed", ["caps", "set", kid, "--scope", "none", *ranges], True)
            child_uses("same-scope", False, False)
            # The listings go by the same range: the one in it, not the other.
            lists_own_range()

            for route, written, resizes in routes:
                r = check("kept-visibility/" + route + "/what-if-allowed", ["caps", "what-if", kid, *written], True)
                assert "warning" not in r["out"] + r["err"], (route, r)
                for verb in ("caps-set", "resume"):
                    restore()
                    if verb == "resume":
                        op("cancel", kid)
                        c.wait_done(kid)
                        argv = ["session", "new", "-d", "--resume", kid, "--agent", "bash", *written]
                    else:
                        argv = ["caps", "set", kid, *written]
                    r = check("kept-visibility/" + route + "/" + verb + "-allowed", argv, True, unchanged=False)
                    assert "warning" not in r["out"] + r["err"], (route, verb, r)
                    row = c.state()[kid]
                    assert all(row["scope_by_cap"][b] == "subtree" for b in given.split(",")), row
                    child_uses(route + "/" + verb, True, resizes)
                    lists_own_range()
                    assert (target in [t["id"] for t in json.loads(as_kid("ls", "--json")["out"])["tasks"]]) == (route == "rank")

            # A range above the actor's delegate-scope cannot be written again,
            # but a narrower one can, and the visibility with it. The only
            # warning is of the range narrowed.
            restore("global")
            grant("resume,exec_view", "subtree", "--delegate-caps", "exec_view", "--delegate-scope", "subtree")
            check("kept-visibility/range-above-delegate-scope-refused",
                  ["caps", "set", kid, "--scope", "subtree/none", "--scope-for", given + "=global"],
                  contains="above what you may delegate")
            r = check("kept-visibility/range-narrowed/caps-set-allowed",
                      ["caps", "set", kid, "--scope", "subtree/none", *ranges], True,
                      "you cannot undo this range change yourself", unchanged=False)
            assert "visib" not in r["out"] + r["err"], r
            child_uses("range-narrowed", True, False)

            # A tap already open ends when its bit's range no longer holds the
            # task, the visibility being `none` before and after. The control:
            # the same scope written again leaves it open.
            for name, bit, argv, ls, key, obj in (
                    ("forward-tap", "forward_tap", ["forward", "tap", "--json"], "forward", "forward_id", forward),
                    ("exec-tap", "exec_tap", ["exec", "tap", "--json"], "exec", "exec_id", running)):
                def taps():
                    return next(e["taps"] for e in map(json.loads, op(ls, "ls", "--json").splitlines()) if str(e[key]) == obj)

                def wait_taps(n):
                    end = time.monotonic() + 10
                    while taps() != n:
                        assert time.monotonic() < end, (name, "taps", taps(), "want", n, said.read_bytes()[-300:] if said else "")
                        time.sleep(.1)

                said = None
                restore()
                wait_taps(0)
                # Its output goes to a file: a pipe nobody reads would fill.
                said = root / ("authz-open-" + name + ".log")
                with said.open("wb") as out:
                    reader = subprocess.Popen(c.cli + ["exec", kid, c.cli[0], *argv, obj], stdout=out, stderr=out)
                try:
                    wait_taps(1)
                    restore()
                    time.sleep(1)
                    assert taps() == 1 and reader.poll() is None, (name, "closed by a write that narrows nothing")
                    rest = ",".join(b for b in given.split(",") if b != bit)
                    op("caps", "set", kid, "--caps", given + ",exec_view", "--scope", "none",
                       "--scope-for", rest + "=subtree", "--scope-for", bit + "=none")
                    wait_taps(0)
                    reader.wait(timeout=10)
                finally:
                    if reader.poll() is None:
                        reader.terminate()
                        reader.wait(timeout=5)
                print("PASS kept-visibility/open-" + name + "-ends-when-its-range-narrows", flush=True)
        for task in (kid, grandchild, sibling):
            op("cancel", task)

    if selected("kept-condition"):
        kept_condition()
        kept_range()

    if selected("kept-visibility"):
        widened_visibility()

    if c.args.record_default and selected("default-record"):
        # This section uses its own dummy server started with --record. The
        # original explicit-record cases run against the ordinary default.
        task = c.new("default-record-target", "--oneshot", "--prompt", "echo default-marker")
        c.wait_done(task)
        assert "default-marker" in op("record", "get", task)
        argv = ["session", "new", "-d", "--agent", "bash", "--resume", task,
                "--oneshot", "--prompt", "echo default-resumed"]
        grant("resume", "ids:" + task)
        # Saying nothing uses the server's recording authority, not the
        # requester's record_persist bit. Its target scope still applies.
        check("default-record-resume/server-default-authorizes", argv, True, unchanged=False)
        c.wait_done(task)
        assert "default-resumed" in op("record", "get", task)
        grant("resume,record_persist", "global", "--scope-for", "record_persist=ids:" + actor)
        check("default-record-resume/record-outside-scope", argv)
        grant("resume,record_persist", "ids:" + task)
        check("default-record-resume/allowed", argv, True, unchanged=False)
        c.wait_done(task)
        assert "default-resumed" in op("record", "get", task)
        grant("resume,record_persist", "global", "--scope-for", "record_persist=ids:" + actor)
        check("default-record-resume/explicit-off", argv + ["--no-record"], True, unchanged=False)
        c.wait_done(task)
        assert c.state()[task]["run"] == 4
        p = subprocess.run(c.cli + ["record", "get", task + "#4"], capture_output=True, text=True, timeout=10)
        assert p.returncode != 0

    if selected("stream"):
        original_target = target
        target = c.new("stream-target", "--agent", "authz-stream", "--stream", "--prompt", "fixture")
        log = root / ("authz-stream-" + target + ".jsonl")
        read_log = lambda: log.read_text() if log.exists() else ""
        # A real observer must receive replayed data before it is detached;
        # merely opening the command and timing out does not establish access.
        follow_code = '''import subprocess,sys,select,os,time,json
p=subprocess.Popen(sys.argv[1:],stdout=subprocess.PIPE,stderr=subprocess.STDOUT)
buf=b"";code=None;end=time.monotonic()+8
try:
 while time.monotonic()<end:
  if select.select([p.stdout],[],[],.1)[0]:buf+=os.read(p.stdout.fileno(),65536)
  if b"stream-initial-marker" in buf:code=0;break
  if p.poll() is not None:code=p.returncode;break
 assert code is not None,("no stream data",buf)
 print(json.dumps(dict(code=code,out=buf.decode(errors="replace"),err="")))
finally:
 if p.poll() is None:p.terminate()
 p.wait(timeout=5)
'''
        def follow(*argv):
            return json.loads(op("exec", actor, "python3", "-c", follow_code, c.cli[0], *argv))
        matrix("stream-attach", ["session", "stream", "attach", target], "exec_view",
               contains="stream-initial-marker", request_fn=follow)
        for verb, extra in (("turn", ["stream-turn-marker"]), ("interrupt", []),
                            ("approve", ["--allow", target, "approval-1"]),
                            ("answer", ["--answer", "choice=yes", target, "question-1"])):
            argv = ["session", "stream", verb]
            argv += extra if verb in ("approve", "answer") else [target, *extra]
            before_lines = len(read_log().splitlines())
            matrix("stream-" + verb, argv, "exec_cowrite", observe=read_log)
            end = time.monotonic() + 5
            while len(read_log().splitlines()) == before_lines and time.monotonic() < end:
                time.sleep(.1)
            assert len(read_log().splitlines()) == before_lines + 1, (verb, read_log())
        matrix("stream-finish", ["session", "stream", "finish", target], "exec_cowrite", mutates=True)
        c.wait_done(target)
        assert c.state()[target]["status"] == "succeeded"
        target = original_target

    if selected("taps"):
        with tappable_exec(target) as eid:
            matrix("exec-tap", ["exec", "tap", "--raw", "--chan", "stdout", eid], "exec_tap",
                   contains="exec-tap-marker", request_fn=bounded("exec-tap-marker"))
        with tappable_forward(target) as fid:
            matrix("forward-tap", ["forward", "tap", "--raw", "--dir", "from-target", fid], "forward_tap",
                   contains="forward-tap-marker", request_fn=bounded("forward-tap-marker"))

    if selected("notify-view"):
        # notify_view and its scope (pubsub-authorization spec, Amendment
        # 2026-12-23): which notifications a task is sent, replayed and live.
        grant("spawn,notify", "subtree", "--delegate-caps", "notify")
        made = check("notify-view/open-child-allowed", ["session", "new", "-d", "--repo", c.args.repo, "--agent", "bash",
                                                        "--caps", "notify"], True, unchanged=False)
        kid = re.search(r"[0-9a-f]{32}", made["out"]).group(0)
        c.ids["notify-view-child"] = kid
        stranger = c.new("notify-view-stranger", "--caps", "notify")

        def send_all(round_):
            """One notification from each source; a fire is the operator's watch on that task.
            The child's fire follows the stranger's, and the operator's own is last, so a watch
            cut short misses one that must be shown and fails, instead of passing."""
            op("exec", actor, c.cli[0], "notify", "nv-own-" + round_)
            op("exec", kid, c.cli[0], "notify", "nv-child-" + round_)
            op("exec", stranger, c.cli[0], "notify", "nv-stranger-" + round_)
            for task, name in ((stranger, "strangerfire"), (kid, "childfire")):
                op("await-progress", "--notify", task)
                op("exec", task, c.cli[0], "progress", "nv-" + name + "-" + round_)
            op("notify", "nv-operator-" + round_)

        def names(text, round_):
            return set(re.findall("nv-([a-z]+)-" + round_ + r"\b", text))
        everyone = {"own", "child", "stranger", "operator", "childfire", "strangerfire"}
        mine = {"own", "child", "childfire"}

        send_all("backlog")
        for label, caps, scope in (("no-bit", "notify", "global"), ("board-observe", "board_observe", "global")):
            grant(caps, scope)
            check("notify-view/" + label + "-refused", ["notify-watch"], contains="Forbidden", request_fn=bounded())
        for label, scope, want in (("subtree", "subtree", mine), ("global", "global", everyone),
                                   ("named-task", "none", {"stranger", "strangerfire", "own"})):
            # "own": every scope holds the task itself.
            extra = ("--scope-for", "notify_view=ids:" + stranger) if label == "named-task" else ()
            grant("notify,notify_view", scope, *extra)
            failed = []

            def later():
                try:
                    time.sleep(1.5)
                    send_all(label.replace("-", ""))
                except Exception as e:
                    failed.append(e)
            sender = threading.Thread(target=later)
            sender.start()
            try:
                r = check("notify-view/" + label + "-allowed", ["notify-watch"], True, unchanged=False,
                          request_fn=bounded(seconds=8))
            finally:
                sender.join(timeout=20)
            assert not failed, failed
            for part, round_ in (("backlog", "backlog"), ("live", label.replace("-", ""))):
                got = names(r["out"], round_)
                assert got == want, (label, part, "got", got, "want", want, r)
                print("PASS notify-view/" + label + "-" + part, flush=True)
        for task in (kid, stranger):
            op("cancel", task)

    if selected("pubsub"):
        grant("none", "ids:" + actor)
        check("notify-watch/confined-denied", ["notify-watch"], request_fn=bounded())
        # Both publishes go to one already-connected subscriber. Create the
        # second task only after scope narrowing, so no backlog can contain it.
        grant("none", "global")
        thread_error = []
        visible = []
        hidden = []
        def publish():
            try:
                time.sleep(1)
                visible.append(c.new("watch-visible"))
                time.sleep(.5)
                grant("none", "ids:" + actor)
                second = c.new("watch-hidden")
                hidden.append(second)
            except Exception as e:
                thread_error.append(e)
        publisher = threading.Thread(target=publish)
        publisher.start()
        try:
            r = check("watch/live-scope-narrowing", ["watch"], True, unchanged=False,
                      request_fn=bounded(seconds=6))
        finally:
            publisher.join(timeout=10)
        assert not thread_error, thread_error
        assert visible and visible[0][:12] in r["out"], r
        assert hidden and hidden[0][:12] not in r["out"], r
        for task in visible + hidden:
            op("cancel", task)

    if selected("workspace"):
        # Workspace declarations are local client configuration; the CLI
        # intentionally skips reading config inside a task. Check them from
        # the standalone client against an explicit disposable config file.
        # These are local wrapper checks, not restricted-identity admissions.
        config = fixture / "workspace.config"
        config.write_text("")
        def workspace(*argv):
            p = subprocess.run(c.cli + ["--config", str(config), *argv], capture_output=True,
                               text=True, timeout=15)
            return dict(code=p.returncode, out=p.stdout, err=p.stderr)
        grant("none", "global")
        before = op("forward", "ls", "--json")
        check("workspace-save/local", ["workspace", "save", "authz-fixture"], True, request_fn=workspace)
        check("workspace-forward-add/local", ["workspace", "forward", "add", "-L", "49151:127.0.0.1:9",
                                               "authz-fixture", target], True, request_fn=workspace)
        assert target in config.read_text()
        check("workspace-ls/local", ["workspace", "ls"], True, "authz-fixture", request_fn=workspace)
        check("workspace-show/local", ["workspace", "show", "authz-fixture"], True, target, request_fn=workspace)
        check("workspace-forward-rm/local", ["workspace", "forward", "rm", "-L", "49151:127.0.0.1:9",
                                              "authz-fixture", target], True, request_fn=workspace)
        check("workspace-rm/local", ["workspace", "rm", "authz-fixture"], True, request_fn=workspace)
        assert "[workspace" not in config.read_text()
        assert op("forward", "ls", "--json") == before

    if selected("ssh"):
        with socket.socket() as reserved:
            reserved.bind(("127.0.0.1", 0))
            port = reserved.getsockname()[1]
        hostkey = fixture / "ssh-host-key"
        gateway = subprocess.Popen(c.cli + ["exec", actor, c.cli[0], "ssh-gateway",
                                            "--listen", f"127.0.0.1:{port}", "--host-key", str(hostkey)],
                                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        def ssh(*unused):
            p = subprocess.run(["ssh", "-F", "none", "-o", "StrictHostKeyChecking=no",
                                "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
                                "-o", "BatchMode=yes", "-p", str(port), target + "@127.0.0.1",
                                "echo ssh-exec-marker"], capture_output=True, text=True, timeout=10)
            return dict(code=p.returncode, out=p.stdout, err=p.stderr)
        try:
            end = time.monotonic() + 10
            while True:
                try:
                    with socket.create_connection(("127.0.0.1", port), timeout=.2):
                        break
                except OSError:
                    assert gateway.poll() is None, "gateway exited before listening"
                    assert time.monotonic() < end, "gateway did not listen"
                    time.sleep(.1)
            matrix("ssh-gateway-exec", ["exec", target, "echo", "ssh-exec-marker"], "exec_run",
                   contains="ssh-exec-marker", request_fn=ssh)
        finally:
            gateway.terminate()
            gateway.wait(timeout=5)

    if selected("issue"):
        # The task that filed an issue, and a child it started holding
        # issue_decide through its delegation bound, may both decide it (issue
        # tracker spec, Amendment 4). The record names who decided: `issue show`
        # gives the deciding task, and the task the decision started has that
        # task as its creator. Without a delegation bound the child holds no
        # issue_decide and the bit refuses it. Each child is a real task whose
        # request runs under its own ticket, as the actor's does.
        spawn_child = ["session", "new", "-d", "--repo", c.args.repo, "--agent", "bash",
                       "--caps", "issue_decide,spawn", "--scope", "ids:" + actor]

        def child_decides(label, issue):
            made = check(label + "/child-started", spawn_child, True, unchanged=False)
            child = re.search(r"[0-9a-f]{32}", made["out"]).group(0)
            c.ids[label] = child
            r = json.loads(op("exec", child, "python3", "-c", c.inner, c.cli[0], "issue", "decide",
                              "--proposal", "0", issue))
            return child, r

        def started_by(issue):
            return [t for t in json.loads(op("ls", "--json"))["tasks"] if t.get("issue_id") == issue]

        def file(label, title):
            filed = check(label, ["issue", "new", "--title", title, "--repo", c.args.repo,
                                  "--agent", "bash", "--proposal", "noop"], True, unchanged=False)
            issue = re.search(r"[0-9a-f]{32}", filed["out"] + filed["err"]).group(0)
            c.ids[label] = issue
            return issue

        def decided_by(label, issue, decider):
            decision = json.loads(op("issue", "show", "--json", issue))["decision"]
            assert decision and decision["by"] == decider and decision["by_kind"] == "agent", (label, decision)
            started = started_by(issue)
            assert [t["created_by"] for t in started] == [decider], (label, started)
            print("PASS", label + "/recorded", flush=True)

        grant("issue_edit,issue_decide,spawn", "global")
        own = file("issue-decide/filer-files", "authz filer decides")
        check("issue-decide/filer-decides", ["issue", "decide", "--proposal", "0", own], True, unchanged=False)
        decided_by("issue-decide/filer-decides", own, actor)

        for_child = file("issue-decide/filer-files-for-child", "authz child decides")
        # No delegation bound: since 2026-12-14 the spawn that would hand the child
        # issue_decide is refused at the spawn (the bound is checked when caps are
        # granted, not when the child later acts), so no child exists to decide.
        check("issue-decide/no-delegation", spawn_child, False, "outside what you may delegate")
        assert not started_by(for_child), "a refused spawn started a task"
        grant("issue_edit,issue_decide,spawn", "global",
              "--delegate-caps", "issue_decide,spawn", "--delegate-scope", "subtree")
        child, r = child_decides("issue-decide/delegated", for_child)
        assert r["code"] == 0, ("a child of the filer could not decide", r)
        decided_by("issue-decide/child-of-filer-decides", for_child, child)

    if selected("issue-scope"):
        # An issue is reached through the task that filed it. A scheduled
        # dispatcher whose issue_decide is narrowed to its watcher's task
        # reaches what that watcher filed and nothing an operator filed: the
        # operator's issue has no filer, so it answers no_such_issue until the
        # scope is global. issue_edit (reopen) and issue_decide (decide) are
        # separate reaches: one being global does not widen the other. Each
        # refusal sits beside the same call under the wider scope, which succeeds.
        def started_by(issue):
            return [t for t in json.loads(op("ls", "--json"))["tasks"] if t.get("issue_id") == issue]

        watcher = c.new("issue-scope-watcher", "--caps", "issue_edit")
        filed = json.loads(op("exec", watcher, "python3", "-c", c.inner, c.cli[0], "issue", "new",
                              "--title", "authz watcher-filed", "--repo", c.args.repo,
                              "--agent", "bash", "--proposal", "noop"))
        assert filed["code"] == 0, filed
        watcher_issue = re.search(r"[0-9a-f]{32}", filed["out"] + filed["err"]).group(0)
        c.ids["issue-scope/watcher-issue"] = watcher_issue
        operator_filed = op("issue", "new", "--title", "authz operator-filed", "--repo", c.args.repo,
                            "--agent", "bash", "--proposal", "noop")
        operator_issue = re.search(r"[0-9a-f]{32}", operator_filed).group(0)
        c.ids["issue-scope/operator-issue"] = operator_issue
        gone = "no_such_issue"

        def narrow(edit_scope):
            grant("issue_edit,issue_decide,spawn", "ids:" + actor,
                  "--scope-for", "issue_decide=ids:" + watcher, "--scope-for", "issue_edit=" + edit_scope)

        narrow("ids:" + watcher)
        check("issue-scope/decide-operator-issue-refused",
              ["issue", "decide", "--proposal", "0", operator_issue], contains=gone)
        assert not started_by(operator_issue), "a refused decision started a task"
        check("issue-scope/decide-watcher-issue-allowed",
              ["issue", "decide", "--proposal", "0", watcher_issue], True, unchanged=False)
        assert started_by(watcher_issue), "the watcher's issue was decided and started nothing"

        op("issue", "close", operator_issue)
        check("issue-scope/reopen-operator-issue-refused", ["issue", "reopen", operator_issue], contains=gone)
        narrow("global")
        check("issue-scope/reopen-operator-issue-allowed", ["issue", "reopen", operator_issue], True,
              unchanged=False)
        # issue_edit global reaches the reopen, not the decide.
        check("issue-scope/decide-after-edit-global-still-refused",
              ["issue", "decide", "--proposal", "0", operator_issue], contains=gone)
        grant("issue_edit,issue_decide,spawn", "ids:" + actor, "--scope-for", "issue_edit,issue_decide=global")
        check("issue-scope/decide-operator-issue-allowed-when-global",
              ["issue", "decide", "--proposal", "0", operator_issue], True, unchanged=False)
        assert started_by(operator_issue), "the global decision started nothing"

        # The archive is issue rm's power and reach (archive spec, A3): issue_edit
        # over the issue's filer. Each refusal sits beside the same call under the
        # wider scope; issue_view alone moves nothing.
        def closed_issue(title, by_watcher):
            argv = ["issue", "new", "--title", title, "--repo", c.args.repo, "--agent", "bash", "--proposal", "noop"]
            if by_watcher:
                r = json.loads(op("exec", watcher, "python3", "-c", c.inner, c.cli[0], *argv))
                assert r["code"] == 0, r
                text = r["out"] + r["err"]
            else:
                text = op(*argv)
            issue = re.search(r"[0-9a-f]{32}", text).group(0)
            op("issue", "close", issue)
            return issue

        watcher_closed = closed_issue("authz archive watcher-filed", True)
        operator_closed = closed_issue("authz archive operator-filed", False)
        c.ids["issue-scope/archive-watcher-issue"] = watcher_closed
        c.ids["issue-scope/archive-operator-issue"] = operator_closed
        narrow("ids:" + watcher)
        check("issue-scope/archive-operator-issue-refused", ["issue", "archive", operator_closed], contains=gone)
        check("issue-scope/archive-watcher-issue-allowed", ["issue", "archive", watcher_closed], True, unchanged=False)
        op("issue", "archive", operator_closed)
        check("issue-scope/unarchive-operator-issue-refused", ["issue", "unarchive", operator_closed], contains=gone)
        narrow("global")
        check("issue-scope/unarchive-operator-issue-allowed", ["issue", "unarchive", operator_closed], True, unchanged=False)

        # A landing is issue_edit's too, over the issue's filer. issue_decide
        # reaching the same issue does not report one.
        narrow("ids:" + watcher)
        check("issue-scope/landed-operator-issue-refused", ["issue", "landed", operator_issue], contains=gone)
        check("issue-scope/landed-watcher-issue-allowed", ["issue", "landed", watcher_issue], True, unchanged=False)
        narrow("global")
        check("issue-scope/landed-operator-issue-allowed", ["issue", "landed", operator_issue], True, unchanged=False)
        grant("issue_decide", "global")
        check("issue-scope/landed-needs-issue-edit", ["issue", "landed", operator_issue],
              contains="requires capability issue_edit")
        grant("issue_view", "global")
        check("issue-scope/archive-needs-issue-edit", ["issue", "archive", operator_closed],
              contains="requires capability issue_edit")

    if selected("forward-place"):
        # A forward's place picks the bit (forward-place spec): forward_local
        # and forward_remote open the runner's sockets where the task's agent
        # runs, forward_local_host and forward_remote_host on the runner's
        # host. The same two fixture profiles as exec-place: authz-sealed has
        # no way in, authz-entered's way in is the real helper, on this host,
        # behind a script that leaves a file each time it is started.
        class PlaceHandler(BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b"forward-marker\n")
            def log_message(self, *unused):
                pass
        place_http = ThreadingHTTPServer(("127.0.0.1", 0), PlaceHandler)
        threading.Thread(target=place_http.serve_forever, daemon=True).start()
        backend = place_http.server_port

        def forward_task(label, profile):
            tid = op("session", "new", "-d", "--repo", c.args.repo, "--agent", profile).strip()
            assert re.fullmatch("[0-9a-f]{32}", tid), tid
            c.ids[label] = tid
            return tid

        def place_port():
            with socket.socket() as reserve:
                reserve.bind(("127.0.0.1", 0))
                return reserve.getsockname()[1]

        def through(direction, tid, *flags, port=None):
            """The request, and how to make it: a fresh port, a real round trip."""
            port = port or place_port()
            def run(*argv):
                return json.loads(op("exec", actor, "python3", "-c", code, str(port), "tcp", c.cli[0], *argv))
            return ["forward", *flags, direction, f"127.0.0.1:{port}:127.0.0.1:{backend}", tid], run

        def entry_used(tid):
            return op("exec", "--host", tid, "sh", "-c", "cat .authz-forward-entry 2>/dev/null || true").count("used")

        places = (("-L", "forward_local"), ("-R", "forward_remote"))
        entered = forward_task("forward-place-entered", "authz-entered")
        sealed = forward_task("forward-place-sealed", "authz-sealed")
        try:
            for direction, cap in places:
                listing = lambda: op("forward", "ls", "--json")
                # A profile that is not isolated: both places are the host and
                # each still needs its own bit.
                argv, run = through(direction, target)
                matrix(f"forward-place/{direction}/task", argv, cap, missing_caps=cap + "_host",
                       contains="forward-marker", request_fn=run, observe=listing)
                argv, run = through(direction, target, "--host")
                matrix(f"forward-place/{direction}/host", argv, cap + "_host", missing_caps=cap,
                       contains="forward-marker", request_fn=run, observe=listing)
                grant(cap + "_host", "ids:" + target)
                argv, run = through(direction, target)
                check(f"forward-place/{direction}/task/named-bit", argv, contains=cap, request_fn=run)
                grant(cap, "ids:" + target)
                argv, run = through(direction, target, "--host")
                check(f"forward-place/{direction}/host/named-bit", argv, contains=cap + "_host", request_fn=run)

                # Isolated with no way in: refused by the runner, naming
                # --host; the host is open to the host bit alone.
                grant(cap, "ids:" + sealed)
                argv, run = through(direction, sealed)
                check(f"forward-place/{direction}/sealed/task-refused", argv, contains="--host", request_fn=run)
                argv, run = through(direction, sealed, "--host")
                check(f"forward-place/{direction}/sealed/host-needs-bit", argv, contains=cap + "_host", request_fn=run)
                grant(cap + "_host", "ids:" + sealed)
                argv, run = through(direction, sealed, "--host")
                check(f"forward-place/{direction}/sealed/host-allowed", argv, True, "forward-marker", request_fn=run)

            # --host does not touch the way in; the task's place goes through it.
            assert entry_used(entered) == 0
            grant("forward_local_host,forward_remote_host", "ids:" + entered)
            for direction, _ in places:
                argv, run = through(direction, entered, "--host")
                check(f"forward-place/{direction}/entered/host-bypasses-entry", argv, True, "forward-marker", request_fn=run)
            assert entry_used(entered) == 0, "a --host forward started the task's helper"
            grant("forward_local,forward_remote", "ids:" + entered)
            for direction, _ in places:
                argv, run = through(direction, entered)
                check(f"forward-place/{direction}/entered/through-entry", argv, True, "forward-marker", request_fn=run)
            assert entry_used(entered) == 1, "the task's place did not go through one helper"

            # to: on a host bit bounds the host alone; the task's place beside
            # it has no condition.
            grant("forward_local,forward_local_host", "ids:" + entered,
                  "--scope-for", "forward_local_host=ids:" + entered,
                  "--grant-condition", f"forward_local_host=to:127.0.0.1:{backend + 1}")
            argv, run = through("-L", entered, "--host")
            check("forward-place/condition/host-outside", argv, contains="outside the grant condition", request_fn=run)
            argv, run = through("-L", entered)
            check("forward-place/condition/task-unbounded", argv, True, "forward-marker", request_fn=run)
            grant("forward_local_host", "ids:" + entered, "--scope-for", "forward_local_host=ids:" + entered,
                  "--grant-condition", f"forward_local_host=to:127.0.0.1:{backend}")
            argv, run = through("-L", entered, "--host")
            check("forward-place/condition/host-allowed", argv, True, "forward-marker", request_fn=run)

            # ls and kill read a row through the bit of its own place.
            held = {}
            for name, flags in (("task", ()), ("host", ("--host",))):
                p = subprocess.Popen(c.cli + ["forward", *flags, "-L", f"127.0.0.1:{place_port()}:127.0.0.1:{backend}", entered],
                                     stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                held[name] = p
            try:
                ids = {}
                end = time.monotonic() + 10
                while len(ids) < 2 and time.monotonic() < end:
                    rows = [json.loads(line) for line in op("forward", "ls", "--json").splitlines()]
                    ids = {r["place"]: str(r["forward_id"]) for r in rows if r["task"] == entered}
                    time.sleep(.1)
                assert set(ids) == {"task", "host"}, ids
                for bit, own, other in (("forward_local", "task", "host"), ("forward_local_host", "host", "task")):
                    grant(bit, "ids:" + entered)
                    r = check(f"forward-place/ls/{own}-row", ["forward", "ls", "--json"], True, f'"place":"{own}"')
                    assert f'"place":"{other}"' not in r["out"], r["out"]
                    check(f"forward-place/kill/{other}-row-refused", ["forward", "kill", ids[other]])
                    assert held[other].poll() is None, "a refused kill ended the forward"
                for bit, own in (("forward_local", "task"), ("forward_local_host", "host")):
                    grant(bit, "ids:" + entered)
                    check(f"forward-place/kill/{own}-row-allowed", ["forward", "kill", ids[own]], True, unchanged=False)
                    held[own].wait(timeout=10)
            finally:
                for p in held.values():
                    if p.poll() is None:
                        p.terminate()
                    p.wait(timeout=10)
        finally:
            place_http.shutdown()
            place_http.server_close()
            for tid in (entered, sealed):
                subprocess.run(c.cli + ["cancel", tid], capture_output=True, text=True, timeout=15)
                c.wait_done(tid)

    if selected("exec-place"):
        # exec's place picks the bit (exec-place spec): exec_run runs where
        # the task's agent runs, exec_host on the runner's host. Where the
        # agent runs is the runner's reading of the task's agent profile, so
        # the dummy has two fixtures beside bash (which is not isolated):
        # authz-sealed declares isolation with no way in, authz-entered has an
        # entry that only marks the environment.
        # No `--` before the command, as in every case here: the outer exec
        # that launches the restricted client would take the first one.
        probe = ["sh", "-c", "echo place=${AUTHZ_EXEC_ENTRY:-host}"]

        def place_task(label, profile):
            tid = op("session", "new", "-d", "--repo", c.args.repo, "--agent", profile).strip()
            assert re.fullmatch("[0-9a-f]{32}", tid), tid
            c.ids[label] = tid
            return tid

        # A profile that is not isolated: each bit is refused without it
        # (naming it) and outside its scope, and allowed with it. Both run on
        # the host, which is that task's own environment.
        matrix("exec-place/task-env", ["exec", target, *probe], "exec_run",
               missing_caps="exec_host", contains="place=host")
        matrix("exec-place/host", ["exec", "--host", target, *probe], "exec_host",
               missing_caps="exec_run", contains="place=host")
        grant("exec_host", "ids:" + target)
        check("exec-place/task-env/named-bit", ["exec", target, *probe], contains="exec_run")
        grant("exec_run", "ids:" + target)
        check("exec-place/host/named-bit", ["exec", "--host", target, *probe], contains="exec_host")

        # Isolated with an entry: exec_run goes through it, --host does not.
        entered = place_task("exec-place-entered", "authz-entered")
        grant("exec_run,exec_host", "ids:" + entered)
        check("exec-place/entered/through-entry", ["exec", entered, *probe], True, "place=through-entry")
        check("exec-place/entered/host-bypasses-entry", ["exec", "--host", entered, *probe], True, "place=host")
        grant("exec_run", "ids:" + entered)
        check("exec-place/entered/host-needs-exec-host", ["exec", "--host", entered, *probe],
              contains="exec_host")

        # Isolated with no way in: exec_run is refused by the runner, naming
        # --host, and never runs the command; exec_host runs it on the host.
        sealed = place_task("exec-place-sealed", "authz-sealed")
        marker = fixture / "sealed-ran"
        touch = ["sh", "-c", "touch " + shlex.quote(str(marker)) + "; echo place=${AUTHZ_EXEC_ENTRY:-host}"]
        grant("exec_run", "ids:" + sealed)
        check("exec-place/sealed/exec-run-refused", ["exec", sealed, *touch], contains="exec --host")
        assert not marker.exists(), "a refused exec ran its command"
        check("exec-place/sealed/host-needs-exec-host", ["exec", "--host", sealed, *touch],
              contains="exec_host")
        assert not marker.exists(), "a refused exec ran its command"
        grant("exec_host", "ids:" + sealed)
        check("exec-place/sealed/host-allowed", ["exec", "--host", sealed, *touch], True, "place=host")
        assert marker.exists(), "the allowed host exec did not run its command"

        # exec_host=actions:<id>: the host is open to the named action alone,
        # while an unconditioned exec_run beside it still runs any command
        # through the entry.
        name = "authz-place-" + actor[:8]
        op("action", "new", "--name", name, "echo", "place-action-marker")
        place_action = next(a for a in (json.loads(line) for line in op("action", "ls", "--json").splitlines())
                            if a["name"] == name)
        place_action_id = place_action.get("id", place_action.get("action_id"))
        c.ids["exec-place-action"] = place_action_id
        grant("exec_run,exec_host", "ids:" + entered, "--scope-for", "exec_host=ids:" + entered,
              "--grant-condition", "exec_host=actions:" + place_action_id)
        check("exec-place/host-condition/raw-refused", ["exec", "--host", entered, *probe])
        check("exec-place/host-condition/named-allowed",
              ["exec", "--host", "--action", place_action_id, entered], True, "place-action-marker")
        check("exec-place/host-condition/task-env-unbounded", ["exec", entered, *probe], True,
              "place=through-entry")
        op("action", "rm", place_action_id)

        # exec_run is bound to the task's run (P11), as file transfer and
        # forwards are: on a task that has ended it is refused, and its
        # command does not run, while exec_host still runs in that task's
        # worktree. Each refusal has the same request allowed on the same
        # task while it was live. The task is a sandboxed one (authz-entered).
        class EndedHandler(BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b"forward-marker\n")
            def log_message(self, *unused):
                pass
        ended_http = ThreadingHTTPServer(("127.0.0.1", 0), EndedHandler)
        threading.Thread(target=ended_http.serve_forever, daemon=True).start()
        try:
            ended = place_task("exec-place-ended", "authz-entered")
            ended_marker = fixture / "ended-ran"
            ended_touch = ["sh", "-c", "touch " + shlex.quote(str(ended_marker)) + "; echo place=${AUTHZ_EXEC_ENTRY:-host}"]
            ended_file = ["file", "ls", ended, rel]
            ended_forward = ["forward", "-W", "127.0.0.1:" + str(ended_http.server_port), "--http-path", "/", ended]
            grant("exec_run,exec_host,file_read,forward_local", "ids:" + ended)
            check("exec-place/ended/live-exec-run-allowed", ["exec", ended, *probe], True, "place=through-entry")
            check("exec-place/ended/live-file-allowed", ended_file, True, "source.txt")
            check("exec-place/ended/live-forward-allowed", ended_forward, True, "forward-marker")
            op("cancel", ended)
            c.wait_done(ended)
            check("exec-place/ended/exec-run-refused", ["exec", ended, *ended_touch], contains="is not running")
            assert not ended_marker.exists(), "a refused exec ran its command"
            check("exec-place/ended/host-allowed", ["exec", "--host", ended, *ended_touch], True, "place=host")
            assert ended_marker.exists(), "the allowed host exec did not run its command"
            check("exec-place/ended/file-refused", ended_file)
            check("exec-place/ended/forward-refused", ended_forward)
        finally:
            ended_http.shutdown()
            ended_http.server_close()
        for tid in (entered, sealed):
            subprocess.run(c.cli + ["cancel", tid], capture_output=True, text=True, timeout=15)
            c.wait_done(tid)

    if selected("bound-caps"):
        # caps set on a task bound to a schedule, and the two resumes that
        # used to replace a task's spawn limits (spawn-limits spec, amendments
        # of 2026-12-12). The UIs open on --also-schedule; the server and the
        # CLI still refuse a caps set naming no choice, so that is pinned here.
        # The restricted actor re-grants its own child (a task caller's limits
        # only tighten); the operator binds the schedule, fires it, raises a
        # limit and decides, and observes every write.
        def recorded(label, detail):
            c.evidence.append({"case": label, "allowed": True, "response": detail, "unchanged": False})
            print("PASS", label, flush=True)

        def stored():
            return json.loads(op("schedule", "show", "--json", sid))

        def limits():
            row = c.state()[child]
            return row["caps"], row["max_descendants"]

        def after_run(start, stop=False):
            # Wait for the run start() begins to end; stop=True cancels it
            # (a decision's bash run has no end of its own).
            run = c.state()[child]["run"]
            start()
            end = time.monotonic() + 20
            while c.state()[child]["run"] == run:
                assert time.monotonic() < end, "the run did not start"
                time.sleep(.1)
            if stop:
                subprocess.run(c.cli + ["cancel", child], capture_output=True, text=True, timeout=15)
            c.wait_done(child)

        holder = "spawn,resume,file_read,exec_view"
        bound = ("subtree", "--delegate-caps", "file_read,exec_view", "--delegate-scope", "global")
        grant(holder + ",schedule_edit", *bound)
        made = request("session", "new", "-d", "--repo", c.args.repo, "--agent", "bash",
                       "--oneshot", "--prompt", "true", "--caps", "file_read")
        child = made["out"].strip()
        assert re.fullmatch("[0-9a-f]{32}", child), made
        c.ids["bound-caps-child"] = child
        c.wait_done(child)

        # A bit past the bound is refused by name, never trimmed: nothing is
        # created and the text says which bit and why (2026-12-14).
        spawn_argv = ["session", "new", "-d", "--repo", c.args.repo, "--agent", "bash",
                      "--oneshot", "--prompt", "true"]
        check("bound-caps/not-held-refused", spawn_argv + ["--caps", "file_read,cancel"],
              contains="cancel not held by you")
        check("bound-caps/not-delegable-refused", spawn_argv + ["--caps", "spawn"],
              contains="spawn outside what you may delegate")
        check("bound-caps/all-refused", spawn_argv + ["--caps", "all"], contains="not held by you")
        check("bound-caps/delegate-caps-refused", spawn_argv + ["--caps", "file_read", "--delegate-caps", "spawn"],
              contains="delegate-caps refused")
        out = op("schedule", "new", "--cron", "0 0 1 1 *", "--tz", "UTC", "--task", child,
                 "--agent", "bash", "--oneshot", "--prompt", "true", "--deadline", "20s",
                 "--caps", "file_read")
        sid = re.search(r"schedule new ([0-9a-f]{32})", out).group(1)
        c.ids["bound-caps-schedule"] = sid
        assert c.state()[child]["schedule_id"] == sid

        # Naming no choice is refused, naming the schedule; nothing is written.
        before = stored()
        check("bound-caps/no-choice-refused", ["caps", "set", child, "--caps", "exec_view",
                                               "--max-descendants", "3"], contains=sid[:8])
        assert stored() == before
        # --task-only writes the task alone.
        check("bound-caps/task-only", ["caps", "set", child, "--caps", "exec_view",
                                       "--max-descendants", "3", "--task-only"], True, unchanged=False)
        assert limits() == ("exec_view", 3), limits()
        assert stored() == before
        # A firing writes the schedule's caps over the task and keeps the
        # task's tighter limit.
        after_run(lambda: op("schedule", "run", sid))
        assert limits() == ("file_read", 3), limits()
        recorded("bound-caps/fire-keeps-tighter-limit", "caps replaced by the schedule's; max-descendants 3 kept")

        # --also-schedule is the schedule edit itself: without schedule_edit
        # it is denied as that edit is, and neither is written.
        grant(holder, *bound)
        before = stored()
        check("bound-caps/also-schedule-missing-schedule-edit",
              ["caps", "set", child, "--max-descendants", "2", "--also-schedule"], contains="schedule_edit")
        assert stored() == before
        grant(holder + ",schedule_edit", *bound)
        check("bound-caps/also-schedule-allowed",
              ["caps", "set", child, "--max-descendants", "2", "--also-schedule"], True, unchanged=False)
        assert limits() == ("file_read", 2) and stored()["max_descendants"] == 2, (limits(), stored())

        # The operator raises both (a task caller's limits only tighten); the
        # next firing keeps the raised limit.
        op("caps", "set", child, "--max-descendants", "5", "--also-schedule")
        assert limits()[1] == 5 and stored()["max_descendants"] == 5, (limits(), stored())
        after_run(lambda: op("schedule", "run", sid))
        assert limits()[1] == 5, limits()
        recorded("bound-caps/operator-also-schedule-then-fire", "task and schedule 5; the firing kept 5")

        # issue decide --task writes a spawn limit only when it names one;
        # named unbounded is a value like any other.
        for label, named, want in (("decide-unnamed-keeps", [], 5),
                                   ("decide-named-writes", ["--max-descendants", "4"], 4),
                                   ("decide-unbounded-writes", ["--max-descendants", "unbounded"], None)):
            filed = op("issue", "new", "--title", "bound-caps " + label, "--repo", c.args.repo,
                       "--agent", "bash", "--proposal", "noop")
            issue = re.search(r"[0-9a-f]{32}", filed).group(0)
            c.ids["bound-caps-" + label] = issue
            after_run(lambda: op("issue", "decide", "--proposal", "0", "--deliver", "none",
                                 "--task", child, *named, issue), stop=True)
            assert limits()[1] == want, (label, limits())
            recorded("bound-caps/" + label, "max-descendants " + str(want if want is not None else "unbounded"))
        op("schedule", "rm", sid)

        # A grant outside the granter's bound is refused by name at EVERY site
        # that writes authority from a request, not only at session new (the
        # spec's amendment of 2026-12-14, "Grants a refusal covers"): the
        # resume re-grant, schedule new / edit, a task's caps set, issue decide
        # and credential new. Each refusal sits beside the same call with a
        # bit the actor may delegate, so it cannot pass because the whole path
        # is broken, and writes nothing: `spawn` is held by the actor but is
        # outside its delegate (file_read, exec_view); `cancel` is not held.
        grant(holder + ",schedule_edit,issue_edit,issue_decide,credential_issue", *bound)
        refused, past_bound = "caps refused", "spawn outside what you may delegate"

        # session new --resume re-grants a resumed task's caps.
        resume = ["session", "new", "-d", "--resume", child, "--agent", "bash", "--oneshot",
                  "--prompt", "true", "--deadline", "20s"]
        check("bound-caps/resume-not-delegable-refused", resume + ["--caps", "spawn"], contains=past_bound)
        check("bound-caps/resume-not-held-refused", resume + ["--caps", "cancel"], contains="cancel not held by you")
        check("bound-caps/resume-delegable-allowed", resume + ["--caps", "file_read"], True, unchanged=False)
        c.wait_done(child)

        # schedule new / edit.
        sched_new = ["schedule", "new", "--cron", "0 0 1 1 *", "--tz", "UTC", "--repo", c.args.repo,
                     "--agent", "bash", "--oneshot", "--prompt", "true", "--deadline", "20s"]
        listing = op("schedule", "ls", "--json")
        check("bound-caps/schedule-new-not-delegable-refused", sched_new + ["--caps", "spawn"], contains=past_bound)
        check("bound-caps/schedule-new-not-held-refused", sched_new + ["--caps", "cancel"],
              contains="cancel not held by you")
        assert op("schedule", "ls", "--json") == listing, "a refused schedule new wrote a schedule"
        made = check("bound-caps/schedule-new-delegable-allowed", sched_new + ["--caps", "file_read"], True,
                     unchanged=False)
        sid2 = re.search(r"schedule new ([0-9a-f]{32})", made["out"]).group(1)
        c.ids["bound-caps-refusal-schedule"] = sid2
        before = op("schedule", "show", "--json", sid2)
        check("bound-caps/schedule-edit-not-delegable-refused", ["schedule", "edit", "--caps", "spawn", sid2],
              contains=past_bound)
        assert op("schedule", "show", "--json", sid2) == before, "a refused schedule edit changed the schedule"
        check("bound-caps/schedule-edit-delegable-allowed", ["schedule", "edit", "--caps", "exec_view", sid2], True,
              unchanged=False)
        op("schedule", "rm", sid2)

        # caps set by a task on its own descendant, and --delegate-caps with it.
        check("bound-caps/caps-set-not-delegable-refused", ["caps", "set", child, "--caps", "spawn"],
              contains=refused)
        check("bound-caps/caps-set-delegable-allowed", ["caps", "set", child, "--caps", "exec_view"], True,
              unchanged=False)
        assert limits()[0] == "exec_view", limits()

        # issue decide --caps (the actor files the issue, which a filer may decide).
        filed = request("issue", "new", "--title", "bound-caps refusal", "--repo", c.args.repo,
                        "--agent", "bash", "--proposal", "noop")
        issue = re.search(r"[0-9a-f]{32}", filed["out"] + filed["err"]).group(0)
        c.ids["bound-caps-refusal-issue"] = issue
        decide = ["issue", "decide", "--proposal", "0", "--deliver", "none", "--deadline", "20s",
                  "--task", child, issue]
        check("bound-caps/decide-not-delegable-refused", decide[:-1] + ["--caps", "spawn", issue],
              contains=refused)
        assert not [t for t in json.loads(op("ls", "--json"))["tasks"] if t.get("issue_id") == issue], \
            "a refused decision started a task"
        after_run(lambda: check("bound-caps/decide-delegable-allowed", decide[:-1] + ["--caps", "file_read", issue],
                                True, unchanged=False), stop=True)

        # credential new.
        key = fixture / "bound-caps-refusal.seed"
        public = re.search(r"[0-9a-f]{64}", op("credential", "keygen", "--out", str(key))).group(0)
        cred = ["credential", "new", "--ttl", "1h", "--pubkey", public]
        check("bound-caps/credential-not-delegable-refused", cred + ["--caps", "spawn"], contains=refused)
        made = check("bound-caps/credential-delegable-allowed", cred + ["--caps", "file_read"], True,
                     unchanged=False)
        assert "credential bind" in made["out"] + made["err"], made

        # caps what-if answers what a spawn would be refused, without writing.
        check("bound-caps/what-if-not-delegable-refused", ["caps", "what-if", actor, "--spawn", "--caps", "spawn"],
              contains=past_bound)
        check("bound-caps/what-if-delegable-allowed", ["caps", "what-if", actor, "--spawn", "--caps", "file_read"],
              True)

        # A scope rank above the granter's delegate-scope is refused by name
        # at the same sites, never narrowed (delegation-bound spec, Amendment
        # 2026-12-15): the action base, a spelled visibility rank, a
        # --scope-for rank and a --delegate-scope rank. The actor's OWN scope
        # is global, so only its ceiling (subtree) can refuse; each refusal sits
        # beside the same call at the ceiling's rank, and writes nothing.
        grant(holder + ",schedule_edit,issue_edit,issue_decide,credential_issue", "global",
              "--delegate-caps", "file_read,exec_view", "--delegate-scope", "subtree")
        above, at = ["--scope", "global"], ["--scope", "subtree"]
        rank_refused = "scope refused: action base global above what you may delegate (whoami: delegate-scope=subtree)"

        # session new: each rank form, then every reason in one message.
        rank_spawn = spawn_argv + ["--caps", "file_read"]
        check("bound-caps/rank-spawn-base-refused", rank_spawn + above, contains=rank_refused)
        # The grammar is <visibility>/<action>: visibility global, action subtree.
        check("bound-caps/rank-spawn-visibility-refused", rank_spawn + ["--scope", "global/subtree"],
              contains="scope refused: visibility global")
        check("bound-caps/rank-spawn-scope-for-refused", rank_spawn + at + ["--scope-for", "file_read=global"],
              contains="scope refused: --scope-for file_read=global")
        check("bound-caps/rank-spawn-delegate-scope-refused", rank_spawn + ["--delegate-scope", "global"],
              contains="delegate-scope refused: action base global")
        both = check("bound-caps/rank-spawn-every-reason-refused", spawn_argv + ["--caps", "file_read,spawn"] + above,
                     contains=rank_refused)
        assert past_bound in both["out"] + both["err"], ("one message names the bit and the rank", both)
        made = check("bound-caps/rank-spawn-at-ceiling-allowed", rank_spawn + at, True, unchanged=False)
        ranked = made["out"].strip()
        c.ids["bound-caps-rank-child"] = ranked
        assert c.state()[ranked]["scope"] == "subtree", c.state()[ranked]
        c.wait_done(ranked)

        # session new --resume re-grants the resumed task's scope.
        resume_rank = resume + ["--caps", "file_read"]
        check("bound-caps/rank-resume-refused", resume_rank + above, contains=rank_refused)
        check("bound-caps/rank-resume-at-ceiling-allowed", resume_rank + at, True, unchanged=False)
        c.wait_done(child)

        # schedule new / edit.
        listing = op("schedule", "ls", "--json")
        check("bound-caps/rank-schedule-new-refused", sched_new + ["--caps", "file_read"] + above, contains=rank_refused)
        assert op("schedule", "ls", "--json") == listing, "a refused schedule new wrote a schedule"
        made = check("bound-caps/rank-schedule-new-at-ceiling-allowed", sched_new + ["--caps", "file_read"] + at, True,
                     unchanged=False)
        sid3 = re.search(r"schedule new ([0-9a-f]{32})", made["out"]).group(1)
        c.ids["bound-caps-rank-schedule"] = sid3
        before = op("schedule", "show", "--json", sid3)
        check("bound-caps/rank-schedule-edit-refused", ["schedule", "edit"] + above + [sid3], contains=rank_refused)
        assert op("schedule", "show", "--json", sid3) == before, "a refused schedule edit changed the schedule"
        check("bound-caps/rank-schedule-edit-at-ceiling-allowed", ["schedule", "edit", "--scope", "none/subtree", sid3],
              True, unchanged=False)
        op("schedule", "rm", sid3)

        # caps set by a task on its own descendant.
        check("bound-caps/rank-caps-set-refused", ["caps", "set", child] + above, contains=rank_refused)
        check("bound-caps/rank-caps-set-delegate-scope-refused", ["caps", "set", child, "--delegate-scope", "global"],
              contains="delegate-scope refused: action base global")
        check("bound-caps/rank-caps-set-at-ceiling-allowed", ["caps", "set", child, "--scope", "none/subtree"], True,
              unchanged=False)
        assert c.state()[child]["scope"] == "none/subtree", c.state()[child]

        # issue decide --scope.
        filed = request("issue", "new", "--title", "bound-caps rank refusal", "--repo", c.args.repo,
                        "--agent", "bash", "--proposal", "noop")
        issue2 = re.search(r"[0-9a-f]{32}", filed["out"] + filed["err"]).group(0)
        c.ids["bound-caps-rank-issue"] = issue2
        check("bound-caps/rank-decide-refused", decide[:-1] + ["--caps", "file_read"] + above + [issue2], contains=rank_refused)
        assert not [t for t in json.loads(op("ls", "--json"))["tasks"] if t.get("issue_id") == issue2], \
            "a refused decision started a task"
        after_run(lambda: check("bound-caps/rank-decide-at-ceiling-allowed",
                                decide[:-1] + ["--caps", "file_read"] + at + [issue2], True, unchanged=False), stop=True)

        # credential new.
        check("bound-caps/rank-credential-refused", cred + ["--caps", "file_read"] + above, contains=rank_refused)
        made = check("bound-caps/rank-credential-at-ceiling-allowed", cred + ["--caps", "file_read"] + at, True,
                     unchanged=False)
        assert "credential bind" in made["out"] + made["err"], made

        # caps what-if answers the refusal a spawn would get, without writing.
        whatif = ["caps", "what-if", actor, "--spawn", "--caps", "file_read"]
        check("bound-caps/rank-what-if-refused", whatif + above, contains=rank_refused)
        check("bound-caps/rank-what-if-at-ceiling-allowed", whatif + at, True)
