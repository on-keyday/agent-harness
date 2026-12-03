#!/usr/bin/env python3
"""Run open requests against small deployment topologies and report where each
one lands and what its answer tells the caller about the runners.

Each scenario is a throwaway harness from scripts/dummy-harness.sh (loopback,
fake agent) plus extra agent-runner processes cloned from the dummy's own
runner, each with its own hostname, key, roots and slot count. In it, three
callers open tasks:

  operator   the operator's own connection
  confined   a task holding spawn whose task scope is its subtree
  global     a task holding spawn whose task scope is global

The two agent callers are bash sessions pinned to one runner (the scenario's
"parent" runner), and their opens run inside them, so they act with the
task's own identity. Each open is killed as soon as it is placed.

Per scenario the report lists, for every caller and request: the answer, the
runner it landed on, and which runner host names appear in the answer. It
also lists what each caller's `ls` and `conns` show about runners.

Usage:
  scripts/placement-scenarios.py [--only NAME[,NAME...]] [--keep]

--keep leaves the last scenario's harness up (scripts/dummy-harness.sh env
--name placement prints how to reach it). Nothing here touches the live fleet.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shlex
import subprocess
import sys
import time
from dataclasses import dataclass, field
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
DUMMY = REPO_ROOT / "scripts" / "dummy-harness.sh"
NAME = "placement"
HEX32 = re.compile(r"\b[0-9a-f]{32}\b")


@dataclass
class Runner:
    host: str
    key: str            # key label; runners sharing a label share one key file
    roots: tuple = ("repo",)
    max_tasks: int = 4


@dataclass
class Scenario:
    name: str
    about: str
    runners: list
    parent_on: int = 0  # index of the runner the agent callers run on
    notes: list = field(default_factory=list)


SCENARIOS = [
    Scenario("today", "one runner per repo, two agent profiles on it (an --agents all slot)",
             [Runner("mach-a", "k-a")]),
    Scenario("one-machine-two-slots", "two slots of one machine serve the repo (same key, same hostname)",
             [Runner("mach-a", "k-a"), Runner("mach-a", "k-a")]),
    Scenario("one-machine-own-full", "as above, the parent's slot holds one task and is full",
             [Runner("mach-a", "k-a", max_tasks=1), Runner("mach-a", "k-a")]),
    Scenario("one-machine-named-slots", "two slots of one machine, named apart (host + sandbox style)",
             [Runner("mach-a", "k-a"), Runner("mach-a-sbx", "k-a")]),
    Scenario("two-machines", "two machines serve the same repo path (own key each)",
             [Runner("mach-a", "k-a"), Runner("mach-b", "k-b")]),
    Scenario("two-machines-parent-elsewhere", "as above; the parent runs on a third machine serving another repo",
             [Runner("mach-a", "k-a"), Runner("mach-b", "k-b"), Runner("mach-c", "k-c", roots=("repo2",))],
             parent_on=2),
    Scenario("herd", "two machines under one hostname (interchangeable by name)",
             [Runner("pool", "k-a"), Runner("pool", "k-b")]),
]


def sh(cmd, env=None, check=False, timeout=120):
    r = subprocess.run(cmd, env=env, capture_output=True, text=True, timeout=timeout)
    if check and r.returncode != 0:
        sys.exit(f"placement-scenarios: {' '.join(map(str, cmd))} failed ({r.returncode}):\n{r.stdout}{r.stderr}")
    return r


def dummy_env():
    """The operator environment of the dummy: the caller's env with every
    HARNESS_* / CLAUDE_* scrubbed, plus what `dummy-harness.sh env` exports."""
    out = sh([str(DUMMY), "env", "--name", NAME], check=True).stdout
    env = {k: v for k, v in os.environ.items()
           if not k.startswith(("HARNESS_", "CLAUDE_CODE")) and k not in ("CLAUDECODE", "AI_AGENT")}
    for line in out.splitlines():
        m = re.match(r"export (\w+)=(.*)$", line)
        if m:
            env[m.group(1)] = shlex.split(m.group(2))[0]
    return env


class Harness:
    def __init__(self, sc: Scenario):
        self.sc = sc
        self.extra_pids = []

    def up(self):
        first = self.sc.runners[0]
        sh([str(DUMMY), "down", "--name", NAME])
        sh([str(DUMMY), "up", "--detach", "--name", NAME, "--agent", "fake", "--",
            "--hostname", first.host, "--max-tasks", str(first.max_tasks)], check=True, timeout=600)
        self.env = dummy_env()
        self.tmp = Path(self.env["TMP"])
        self.cli = [str(Path(self.env["BIN"]) / "harness-cli"), "--server-cid", self.env["CID"]]
        self.repo = {"repo": self.env["REPO"]}
        self.keys = {first.key: None}  # None: the dummy's own key file
        argv = Path(f"/proc/{self.env['RUNNER_PID']}/cmdline").read_bytes().split(b"\0")[:-1]
        self.runner_argv = [a.decode() for a in argv]
        environ = Path(f"/proc/{self.env['RUNNER_PID']}/environ").read_bytes().split(b"\0")
        self.runner_env = dict(e.decode().split("=", 1) for e in environ if b"=" in e)
        for r in self.sc.runners[1:]:
            self.add_runner(r)
        self.wait_runners(len(self.sc.runners))

    def repo_path(self, name):
        if name not in self.repo:
            p = self.tmp / name
            p.mkdir()
            sh(["git", "-C", str(p), "init", "-q"], check=True)
            sh(["git", "-C", str(p), "-c", "user.email=x@example.invalid", "-c", "user.name=x",
                "commit", "-q", "--allow-empty", "-m", name], check=True)
            self.repo[name] = str(p)
        return self.repo[name]

    def key_file(self, label):
        if label in self.keys:
            return self.keys[label]
        path = self.tmp / f"key-{label}"
        pub = sh([str(Path(self.env["BIN"]) / "agent-runner"), "--print-pubkey", "--runner-key-file", str(path)],
                 check=True).stdout.strip()
        sh(self.cli + ["runner", "enroll", pub, "--label", label], env=self.env, check=True)
        self.keys[label] = str(path)
        return str(path)

    def add_runner(self, r: Runner):
        argv = list(self.runner_argv)
        key = self.key_file(r.key)
        if key is not None:
            argv[argv.index("--runner-key-file") + 1] = key
        argv[argv.index("--roots") + 1] = ",".join(self.repo_path(x) for x in r.roots)
        argv += ["--hostname", r.host, "--max-tasks", str(r.max_tasks)]
        log = open(self.tmp / f"runner-{len(self.extra_pids) + 2}.log", "w")
        p = subprocess.Popen(argv, env=self.runner_env, stdout=log, stderr=subprocess.STDOUT,
                             stdin=subprocess.DEVNULL, start_new_session=True)
        self.extra_pids.append(p.pid)

    def ls(self, env=None, cli=None):
        r = sh((cli or self.cli) + ["ls", "--json", "--finished", "all"], env=env or self.env, check=True)
        return json.loads(r.stdout)

    def wait_runners(self, n):
        for _ in range(80):
            if len(self.ls().get("runners") or []) >= n:
                return
            time.sleep(0.25)
        sys.exit(f"placement-scenarios: {self.sc.name}: fewer than {n} runners registered; logs in {self.tmp}")

    def runners(self):
        return self.ls().get("runners") or []

    def down(self):
        for pid in self.extra_pids:
            try:
                os.killpg(pid, 15)
            except ProcessLookupError:
                pass
        sh([str(DUMMY), "down", "--name", NAME])


def runner_ids(h: Harness):
    """runner id -> (hostname, key label); the scenario's order is kept by
    hostname+key, so the parent's runner is found by its definition."""
    return {r["id"]: (r["hostname"], r.get("key_label", "")) for r in h.runners()}


def find_runner(h: Harness, spec: Runner, taken=()):
    for rid, (host, key) in runner_ids(h).items():
        if host == spec.host and key == ("dummy" if spec.key == h.sc.runners[0].key else spec.key) and rid not in taken:
            return rid
    return None


def open_parent(h: Harness, scope: str, rid: str) -> str:
    r = sh(h.cli + ["session", "new", "-d", "--repo", h.repo_path(h.sc.runners[h.sc.parent_on].roots[0]),
                    "--agent", "bash", "--runner", rid, "--caps", "spawn", "--scope", scope],
           env=h.env, check=True)
    tid = HEX32.search(r.stdout).group(0)
    time.sleep(1.0)
    return tid


def agent_run(h: Harness, parent: str, cmd: str) -> str:
    """Run one command in the parent's shell, with its HARNESS_* identity."""
    r = sh(h.cli + ["session", "exec", parent, cmd + " 2>&1"], env=h.env, timeout=60)
    return r.stdout + r.stderr


CANDIDATE_ROW = re.compile(r"^\s+\S+\s+\[\d+/\d+\]", re.M)


def classify(text: str, rc: int) -> str:
    # harness-cli exits 3 on an ambiguous spawn and prints one row per
    # candidate runner (cmd/harness-cli/session.go, exitOnAmbiguous).
    if rc == 3:
        return f"ambiguous_runner ({len(CANDIDATE_ROW.findall(text))} runners listed)"
    for tok in ("ambiguous_runner", "runner_busy", "no_runner", "pinned_not_found", "profile_unavailable",
                "permission denied", "not_permitted"):
        if tok in text:
            return tok
    m = HEX32.search(text)
    return "opened" if m else ("?: " + text.strip().splitlines()[-1][:60] if text.strip() else "?")


def hosts_named(text: str, hosts) -> str:
    seen = sorted({hst for hst in hosts if re.search(rf"\b{re.escape(hst)}\b", text)})
    return ",".join(seen) or "-"


def run_scenario(sc: Scenario) -> str:
    h = Harness(sc)
    h.up()
    try:
        ids = runner_ids(h)
        hosts = sorted({v[0] for v in ids.values()})
        parent_spec = sc.runners[sc.parent_on]
        parent_rid = find_runner(h, parent_spec)
        bin_cli = str(Path(h.env["BIN"]) / "harness-cli")
        target = h.repo["repo"]
        requests = [("no --agent", []), ("--agent bash", ["--agent", "bash"]),
                    (f"--agent bash --host {sc.runners[0].host}", ["--agent", "bash", "--host", sc.runners[0].host])]
        rows = []
        visibility = []
        for caller in ("operator", "confined", "global"):
            # One parent at a time: it holds a slot on its runner, and a
            # one-slot runner must hold only the caller under test.
            parent = None if caller == "operator" else open_parent(h, {"confined": "subtree", "global": "global"}[caller], parent_rid)
            for label, args in requests:
                if caller == "operator":
                    r = sh(h.cli + ["session", "new", "-d", "--repo", target] + args, env=h.env)
                    text, rc = r.stdout + r.stderr, r.returncode
                else:
                    text = agent_run(h, parent, shlex.join([bin_cli, "session", "new", "-d", "--repo", target] + args)
                                     + '; echo "exit=$?"')
                    m = re.search(r"exit=(\d+)", text)
                    rc = int(m.group(1)) if m else -1
                    text = re.sub(r"exit=\d+", "", text)
                verdict = classify(text, rc)
                landed = "-"
                if verdict == "opened":
                    tid = HEX32.search(text).group(0)
                    time.sleep(0.5)
                    task = next((t for t in h.ls()["tasks"] if t["id"] == tid), None)
                    if task:
                        landed = ids.get(task.get("assigned_to"), ("?",))[0]
                    sh(h.cli + ["session", "kill", tid], env=h.env)
                shown = hosts_named(text, hosts) if verdict != "opened" else "-"
                if verdict != "opened" and target in text:
                    shown += " + repo root"
                rows.append(f"| {caller} | `{label}` | {verdict} | {landed} | {shown} |")
            if parent:
                out = agent_run(h, parent, shlex.join([bin_cli, "ls", "--json"]))
                try:
                    n_runners = len(json.loads(out[out.index("{"):]).get("runners") or [])
                except ValueError:
                    n_runners = "? " + out.strip()[:60]
                conns = agent_run(h, parent, shlex.join([bin_cli, "conns", "--json"]))
                runner_rows = 0
                for line in conns.splitlines():
                    try:
                        runner_rows += json.loads(line).get("role") == "runner"
                    except ValueError:
                        pass
                visibility.append(f"| {caller} | {n_runners} | {runner_rows} |")
                sh(h.cli + ["session", "kill", parent], env=h.env)
                time.sleep(0.5)
        # Background placement (the queue's own choice), operator-opened.
        bg = sh(h.cli + ["session", "new", "--background", "--deadline", "2m", "--oneshot", "--repo", target,
                         "--agent", "bash", "--prompt", "sleep 20"], env=h.env)
        bg_text = bg.stdout + bg.stderr
        bg_landed = "-"
        if HEX32.search(bg_text):
            tid = HEX32.search(bg_text).group(0)
            for _ in range(20):
                task = next((t for t in h.ls()["tasks"] if t["id"] == tid), None)
                if task and task.get("assigned_to") and set(task["assigned_to"]) != {"0"}:
                    bg_landed = ids.get(task["assigned_to"], ("?",))[0]
                    break
                time.sleep(0.25)
            sh(h.cli + ["session", "kill", tid], env=h.env)
        else:
            bg_landed = classify(bg_text, bg.returncode)

        topo = "\n".join(f"- `{r.host}` key `{r.key}` roots {', '.join(r.roots)} max-tasks {r.max_tasks}"
                         + (" ← parent" if i == sc.parent_on else "") for i, r in enumerate(sc.runners))
        return "\n".join([
            f"## {sc.name}", "", sc.about, "", topo, "",
            "| caller | request | answer | landed on | runner hosts in the answer |",
            "|---|---|---|---|---|", *rows, "",
            "| caller | runners in `ls` | runner rows in `conns` |", "|---|---|---|", *visibility, "",
            f"Background open by the operator (`--agent bash`) placed on: {bg_landed}", "",
        ])
    finally:
        if not keep_last or sc is not selected[-1]:
            h.down()


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("--only", default="")
    ap.add_argument("--keep", action="store_true")
    a = ap.parse_args()
    wanted = set(filter(None, a.only.split(",")))
    selected = [s for s in SCENARIOS if not wanted or s.name in wanted]
    keep_last = a.keep
    print("# Placement scenarios\n")
    for sc in selected:
        print(run_scenario(sc), flush=True)
