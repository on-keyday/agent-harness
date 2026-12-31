#!/usr/bin/env python3
"""Land the current branch's HEAD on main, the whole procedure in one command.

    python3 scripts/land.py [--dry-run] [--host HOST] [--issue ID]...

Run it from the worktree (or checkout) whose HEAD is the work to land. In order:

1. `git fetch origin`; refuse unless origin/main is an ancestor of HEAD (a
   fast-forward). Rebase onto origin/main first otherwise — never force.
2. `scripts/check_local_identifiers.py <origin/main>..HEAD`: no added line may
   carry this machine's user / host / addresses or a private LAN address (the
   repository is public). Then `scripts/check_home_dirs.py`: the harness's
   files in the home stay under `harness/` (make test runs it too, but a file
   new in the landing commit was untracked, so unread, when the lander ran
   make test). Then `scripts/wire-skew-check.sh <origin/main>`: a wire (.bgn) change must
   degrade recoverably against the revision being replaced. It exits 0 at
   once when no wire file changed. Then `make wasm-check`: every package
   under cli/ must still build for GOOS=js. Step 5's `make build` builds only
   the WebUI's wasm binary, which does not import all of them (cli/agent), so
   a !js-only symbol used there passed landing and failed CI's wasm-check.
3. `git push origin HEAD:main`. Right after it, tell the harness which issues'
   work this was (`harness-cli issue landed`), so `issue stats` can show how
   long finished work waits: the --issue ids, or without one the tasks whose
   branch harness/<task-id> ends in a commit made on it and just pushed
   (compared by author time, author and subject, which a rebase keeps). Squashed or reworded work
   matches nothing, so name it with --issue. What was recorded, or that nothing
   was, is printed; a failure here never fails the landing.
4. Fast-forward the MAIN checkout's `main` to HEAD (the checkout every runner
   slot and `harness-cli` on PATH run from).
5. `make build` in that checkout: bin/ is what runners execute, and nothing
   else refreshes it.
6. Print which running parts the landed paths touch: the daemons need a
   restart, the WebUI a browser reload.
7. Ask the running server which revision it is (`harness-cli whoami --json`,
   from the main checkout's bin/) and say how it stands to the landed head:
   already at it, past it, or N commits behind with whether a package it
   builds changed since. The restart verdict of step 6 is about this landing's
   paths; this one is about what the server runs now. A failed query is
   printed as not checked, never as a verdict. When the server or runner runs
   an older revision, both it and the landed head are BUILT with the same
   flags and their hashes compared: identical bytes mean a restart changes
   nothing, a difference means it would run this landing. That is a
   measurement; the package-level verdict of step 6 is only a reason. LAND_BINCMP=off
   disables the builds (tests). The same line is printed for
   each runner (`harness-cli ls --json`, build_revision): a runner restart
   kills the agents it hosts, so which runners are behind is worth reading
   before deciding. Without runner_view the list is empty and is reported as
   a gap, not as "no runners". Run land.py with the
   environment the task was given: stripping HARNESS_TASK_ID makes the query
   fail BadPsk.
8. When the landed commits change the authorization boundary (GATE_PATHS),
   print a block naming the change, for the lander to relay to the operator.

--host HOST (or LAND_REMOTE_HOST) makes the heavy checks whose result is only a
verdict on another machine, over ssh: the wire skew check, the wasm check and
the binary comparison of step 7. HOST needs what scripts/remote-run.sh asks for
and go (the skew check also bash). Nothing built there comes back; bin/ is
always built here. A check that FAILED there stops the landing like one that
failed here. A check HOST did not make (unreachable, no go, connection lost) is
made here, and the output says so: it is never skipped. Without a host nothing
is sent anywhere. The wasm check there reads the commit being landed, not the
working tree.

Each step that fails stops the run with nothing after it done, and says which
step and why. LAND_IDENT_CMD / LAND_HOMEDIRS_CMD / LAND_SKEW_CMD / LAND_WASM_CMD / LAND_BUILD_CMD replace those
steps, and LAND_WHOAMI_CMD / LAND_RUNNERS_CMD the server and runner queries, LAND_LANDED_CMD
the `harness-cli issue landed` of step 3 (tests).
"""
from __future__ import annotations

import argparse
import json
import os
import hashlib
import re
import shlex
import subprocess
import sys
import tempfile
from pathlib import Path


class LandError(Exception):
    pass


def git(cwd: Path, *args: str) -> str:
    p = subprocess.run(["git", "-C", str(cwd), *args], capture_output=True, text=True)
    if p.returncode != 0:
        raise LandError(f"git {' '.join(args)}: {p.stderr.strip() or p.stdout.strip()}")
    return p.stdout.strip()


def main_checkout(cwd: Path) -> Path:
    """The repository's main worktree: the first entry of `git worktree list`."""
    for line in git(cwd, "worktree", "list", "--porcelain").splitlines():
        if line.startswith("worktree "):
            return Path(line[len("worktree "):])
    raise LandError("git worktree list printed no worktree")


def go_deps(root: Path, cmd: str, env: dict[str, str] | None = None) -> set[str] | None:
    """Import paths of every package `./cmd/<cmd>` builds, or None if unknown."""
    p = subprocess.run(["go", "list", "-deps", f"./cmd/{cmd}"], cwd=str(root),
                       capture_output=True, text=True,
                       env={**os.environ, **env} if env else None)
    return set(p.stdout.split()) if p.returncode == 0 else None


def restart_hints(paths: list[str], module: str, server_deps: set[str] | None,
                  runner_deps: set[str] | None, wasm_deps: set[str] | None = None) -> list[str]:
    """Which running parts the landed paths reach.

    Decided by which binary BUILDS a changed Go package, not by its directory
    name: runner/protocol, appwire and pubsub are in both daemons, agentboard
    only in the server. A dependency bump (go.mod / go.sum) can change either.
    Shipped skill text under runner/agentskills is read from disk on every
    task (--agentskills-dir), so it needs nothing.

    webui/ is NOT a server restart, although the server imports the package
    (its //go:embed copy): a server run with --webui-dir serves webui/ from
    disk, and `make build` has already rewritten main.wasm there, so a browser
    reload shows the change. The same holds for a package the WebUI's wasm
    builds (wasm_deps, GOOS=js). Only a server serving its embedded copy needs
    the restart, and the hint names that case rather than prescribing it --
    printing "restart the server" for every WebUI change got it relayed as a
    need, and a restart costs live tasks.

    A _test.go file is in no binary, so it reaches nothing.

    A changed file in a package a daemon builds still says restart, even when
    the change is generated types that daemon never calls (runner/protocol's
    message.go, regenerated whole by ebm2go). That case was checked and has no
    cheap honest rule: ebm2go renumbers its tmpNNN identifiers at every scope,
    and Go orders stack slots by name, so code that did not change in source
    compiles differently. Built at 3d025c6a and e4534200 (`go build -trimpath
    -buildvcs=false -ldflags=-buildid= ./cmd/agent-runner`, then `go tool nm
    -size -sort name` on each), agent-runner's emptyGitBody, setGitTextBody
    and (*Session).handleOpenExec.func1 changed size, while their source and
    the generated setters they call are identical but for tmpNNN names. So a
    binary comparison says "changed" for exactly that case, and saying "not
    needed" would take a semantic-equivalence check (alpha-renaming the
    package, then comparing everything reachable) -- which is not this
    function. Which slots still run the old build is what `harness-cli ls`
    shows as each runner's rev=.
    """
    if server_deps is None or runner_deps is None:
        return ["could not compute which daemons the change reaches (go list failed); check by hand"]
    server = runner = webui = False
    for p in paths:
        if p in ("go.mod", "go.sum"):
            server = runner = True
        elif p.startswith("webui/"):
            webui = True
        elif p.endswith("_test.go"):
            continue
        elif p.endswith(".go"):
            pkg = module + "/" + p.rsplit("/", 1)[0] if "/" in p else module
            server |= pkg in server_deps
            runner |= pkg in runner_deps
            webui |= wasm_deps is not None and pkg in wasm_deps
    out = []
    if server:
        out.append("restart the server (a package it builds changed)")
    if runner:
        out.append("restart the runner slots (a package agent-runner builds changed; "
                   "`harness-cli ls` shows each slot's build as rev=)")
    if webui:
        out.append("reload the WebUI in the browser (a --webui-dir server serves webui/ from disk; "
                   "only a server serving its embedded copy needs a restart for it)")
    return out


# The authorization boundary: package gate, where the server decides what a
# peer may do, and gate_facts.go, the one implementation of its Facts and the
# handshake functions that record who a connection is. Every widening of it (an
# exception, a listed caller, an identity rule) is a change to one of these.
GATE_PATHS = ["server/gate/", "server/gate_facts.go"]


def gate_notice(root: Path, base: str, head: str) -> list[str]:
    """The lines that show a change to GATE_PATHS in base..head, or [].

    Landing is not blocked; the change is shown. The block says to relay itself
    because a lander's tool output does not reach the operator.
    """
    if base == head or not git(root, "diff", "--name-only", f"{base}..{head}", "--", *GATE_PATHS):
        return []
    out = ["land: authorization boundary changed (" + ", ".join(GATE_PATHS) + ") -- "
           "copy this block verbatim into your reply to the operator:"]
    out += ["  " + l for l in git(root, "diff", "--stat", f"{base}..{head}", "--", *GATE_PATHS).splitlines()]
    out += ["  " + l for l in git(root, "log", "--format=%s", f"{base}..{head}", "--", *GATE_PATHS).splitlines()]
    return out


def query_server(main: Path) -> tuple[str, bool] | str:
    """(revision, dirty) the running server reports, or why it could not be asked.

    `harness-cli whoami --json` needs no capability. It is asked with the
    caller's own environment: that is the task's identity, which a stripped
    environment loses (BadPsk).
    """
    argv = shlex.split(os.environ.get("LAND_WHOAMI_CMD", "")) or [str(main / "bin" / "harness-cli"), "whoami", "--json"]
    try:
        p = subprocess.run(argv, capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.TimeoutExpired) as e:
        return f"harness-cli whoami: {e}"
    if p.returncode != 0:
        return "harness-cli whoami: " + (p.stderr.strip() or p.stdout.strip() or f"exit {p.returncode}").splitlines()[0]
    try:
        d = json.loads(p.stdout)
    except ValueError:
        return "harness-cli whoami: output is not JSON"
    return str(d.get("server_revision", "")), bool(d.get("server_dirty", False))


REMOTE_RUN = Path(__file__).resolve().parent / "remote-run.sh"
NOT_RUN = 255  # remote-run.sh's status for a command that did not run to its end

_HASHES: dict[tuple[str, str, str, str], str] = {}

# Flags that leave out everything but the source: no VCS stamp, no build id, no
# local paths. The running binary was built with make build's revision stamp, so
# it is never compared; both sides here are built the same way from source.
_BUILD_FLAGS = ["-trimpath", "-buildvcs=false", "-ldflags=-buildid="]


def build_hash(root: Path, rev: str, cmd: str, goos: str) -> str:
    """sha256 of ./cmd/<cmd> built from rev's tree (GOOS=goos when given); raises LandError."""
    key = (str(root), rev, cmd, goos)
    if key in _HASHES:
        return _HASHES[key]
    with tempfile.TemporaryDirectory(prefix="land-bincmp-") as td:
        src, out = Path(td) / "src", Path(td) / "bin"
        git(root, "worktree", "add", "-q", "--detach", str(src), rev)
        try:
            env = {**os.environ, **({"GOOS": goos} if goos else {})}
            p = subprocess.run(["go", "build", *_BUILD_FLAGS, "-o", str(out), f"./cmd/{cmd}"],
                               cwd=str(src), env=env, capture_output=True, text=True, timeout=900)
            if p.returncode != 0:
                raise LandError(f"go build {cmd} at {rev[:12]}: "
                                f"{(p.stderr.strip() or p.stdout.strip()).splitlines()[-1] if (p.stderr or p.stdout).strip() else 'failed'}")
            _HASHES[key] = hashlib.sha256(out.read_bytes()).hexdigest()
        except subprocess.TimeoutExpired:
            raise LandError(f"go build {cmd} at {rev[:12]}: timed out")
        finally:
            subprocess.run(["git", "-C", str(root), "worktree", "remove", "--force", str(src)], capture_output=True)
    return _HASHES[key]


# Verdicts a remote host gave, by (rev, head, cmd, goos). Whole verdicts, not
# hashes: both sides of one were built on that host with one Go, and a hash
# made there must never be compared with one made here.
_REMOTE_VERDICTS: dict[tuple[str, str, str, str], str] = {}

# Run on HOST in a tree holding one directory per revision, named by its hash.
# One line per comparison: `land-bincmp <index> <verdict>`. cmp and not a hash:
# it is in POSIX, a sha256 tool is not.
_REMOTE_COMPARE = """
build() { (cd "$1" && CGO_ENABLED=$6 GOOS=$4 GOARCH=$5 go build %s -o "../$2.bin" "./cmd/$3") 2>&1; }
compare() { # index old head cmd goos goarch cgo
  a=$(cd "$2" && go version) && b=$(cd "$3" && go version) || return
  [ "$a" = "$b" ] || { echo "the two revisions select different Go versions here: $a, $b" >&2; return; }
  for side in "$2" "$3"; do
    if ! out=$(build "$side" "$side" "$4" "$5" "$6" "$7"); then
      echo "go build $4 at $side: $out" >&2; return
    fi
  done
  cmp -s "$2.bin" "$3.bin"
  case $? in 0) echo "land-bincmp $1 identical" ;; 1) echo "land-bincmp $1 differs" ;; esac
}
""" % " ".join(_BUILD_FLAGS)


def compare_on_host(root: Path, host: str, head: str, wanted: list[tuple[str, str, str]]) -> None:
    """Fill _REMOTE_VERDICTS for each (rev, cmd, goos) against head, in one trip to host.

    A comparison host does not settle is left out, and binary_verdict then makes
    it here; a failed build is one, since a full disk there looks the same as a
    revision that does not build. The target is spelled out (GOOS, GOARCH, CGO_ENABLED as this machine
    has them): host's own defaults would compare another platform's binaries.
    """
    revs = sorted({rev for rev, _, _ in wanted} | {head})
    calls, targets = [], set()
    for i, (rev, cmd, goos) in enumerate(wanted):
        p = subprocess.run(["go", "env", "GOOS", "GOARCH", "CGO_ENABLED"], capture_output=True, text=True,
                           cwd=str(root), env={**os.environ, **({"GOOS": goos} if goos else {})})
        target = p.stdout.split()
        if p.returncode != 0 or len(target) != 3:
            print(f"land: binary comparison: go env failed here; not asking {host}")
            return
        targets.add(tuple(target))
        calls.append(shlex.join(["compare", str(i), rev, head, cmd, *target]))
    # A host that cannot build for a target at all (no C compiler) is not a
    # revision that fails to build: find that out before the comparison.
    prepare = " && ".join(
        [f"(cd {rev} && go mod download)" for rev in revs]
        + [f"(cd {head} && CGO_ENABLED=1 GOOS={o} GOARCH={a} go build runtime/cgo)" for o, a, c in sorted(targets) if c == "1"])
    print(f"land: binary comparison on {host}: {len(wanted)} build(s) against {head[:12]}", flush=True)
    listing = "".join(f"040000 tree {git(root, 'rev-parse', rev + '^{tree}')}\t{rev}\n" for rev in revs)
    p = subprocess.run(["git", "-C", str(root), "mktree"], input=listing, capture_output=True, text=True)
    if p.returncode != 0:
        raise LandError(f"git mktree: {p.stderr.strip()}")
    # stdout goes to a file: after a timeout, a pipe would be waited on for as
    # long as the ssh left behind holds it.
    with tempfile.TemporaryFile("w+", errors="replace") as out:
        try:
            rc = subprocess.run(["bash", str(REMOTE_RUN), "--host", host, "--rev", p.stdout.strip(), "--prepare", prepare,
                                 "--", "sh", "-c", _REMOTE_COMPARE + "\n".join(calls) + "\nexit 0"],
                                cwd=str(root), stdin=subprocess.DEVNULL, stdout=out, timeout=900).returncode
        except subprocess.TimeoutExpired:
            rc = NOT_RUN
            print(f"land: {host} did not finish in 900 s", file=sys.stderr)
        out.seek(0)
        lines = out.read().splitlines() if rc == 0 else []
    for line in lines:
        for i, (rev, cmd, goos) in enumerate(wanted):
            for verdict in ("identical", "differs"):
                if line == f"land-bincmp {i} {verdict}":
                    _REMOTE_VERDICTS[(rev, head, cmd, goos)] = verdict
    missing = sum((rev, head, cmd, goos) not in _REMOTE_VERDICTS for rev, cmd, goos in wanted)
    if missing:
        print(f"land: binary comparison: {host} did not make {missing} of {len(wanted)} (see above); building here")


def binary_verdict(root: Path, rev: str, head: str, cmd: str, goos: str) -> str | None:
    """"identical", "differs", a "not compared (why)" string, or None when disabled."""
    if os.environ.get("LAND_BINCMP", "") == "off":
        return None
    if (rev, head, cmd, goos) in _REMOTE_VERDICTS:
        return _REMOTE_VERDICTS[(rev, head, cmd, goos)]
    try:
        return "identical" if build_hash(root, rev, cmd, goos) == build_hash(root, head, cmd, goos) else "differs"
    except (LandError, OSError) as e:
        return f"not compared ({e})"


def is_ancestor(root: Path, a: str, b: str) -> bool:
    return subprocess.run(["git", "-C", str(root), "merge-base", "--is-ancestor", a, b],
                          capture_output=True).returncode == 0


def builds_to_compare(root: Path, head: str, server: tuple[str, bool] | str,
                      runners: list[tuple[str, str, bool, bool, str]] | str) -> list[tuple[str, str, str]]:
    """The distinct (rev, cmd, goos) build_note will ask binary_verdict about: the builds behind head."""
    asked = [] if isinstance(server, str) else [(server[0], "harness-server", "")]
    if not isinstance(runners, str):
        asked += [(rev, "agent-runner", goos) for _, rev, _, reported, goos in runners if reported]
    return [b for b in dict.fromkeys(asked) if b[0] and b[0] != head and is_ancestor(root, b[0], head)]


def build_note(root: Path, head: str, who: str, rev: str, dirty: bool, part: str, module: str,
               server_deps: set[str] | None, runner_deps: set[str] | None, goos: str = "") -> str:
    """One line: the revision a running `part` ("server" or "runner") reports, and how it stands to head."""
    if not rev:
        return f"land: running {who}: build revision unknown (a build without a stamp)"
    tag = f"{rev[:12]}{' (dirty build)' if dirty else ''}"
    known = subprocess.run(["git", "-C", str(root), "cat-file", "-e", rev + "^{commit}"],
                           capture_output=True).returncode == 0
    if not known:
        return f"land: running {who}: {tag}, not in this repository's history; compare by hand"
    if rev == head:
        return f"land: running {who}: {tag}, this landing"
    if is_ancestor(root, head, rev):
        return f"land: running {who}: {tag}, which already contains this landing"
    if not is_ancestor(root, rev, head):
        return f"land: running {who}: {tag}, neither behind nor past the landed head; compare by hand"
    behind = git(root, "rev-list", "--count", f"{rev}..{head}")
    paths = git(root, "diff", "--name-only", f"{rev}..{head}").splitlines()
    cmd = "harness-server" if part == "server" else "agent-runner"
    verdict = binary_verdict(root, rev, head, cmd, goos)
    if verdict == "identical":
        return (f"land: running {who}: {tag}, {behind} commit(s) behind: its binary is IDENTICAL to this "
                "landing's (both built from source with the same flags): a restart changes nothing")
    hints = restart_hints(paths, module, server_deps, runner_deps)
    note = "" if verdict is None or verdict == "differs" else f" [binary {verdict}]"
    if hints and hints[0].startswith("could not compute"):
        return f"land: running {who}: {tag}, {behind} commit(s) behind; {hints[0]}{note}"
    differs = "binary differs: " if verdict == "differs" else ""
    if verdict == "differs" or any(h.startswith(f"restart the {part}") for h in hints):
        why = (f"a package it builds changed since {rev[:12]}"
               if any(h.startswith(f"restart the {part}") for h in hints)
               else "only through files it embeds, e.g. webui/")
        if part == "server" and any(p.startswith("webui/") for p in paths):
            why += ("; webui/ files, which the server embeds, also changed: a --webui-dir server serves "
                    "those from disk, so they alone need only a browser reload")
        return (f"land: running {who}: {tag}, {behind} commit(s) behind: {differs}restart it to run this landing "
                f"({why}){note}")
    return (f"land: running {who}: {tag}, {behind} commit(s) behind: no package it builds changed since, "
            f"so it needs no restart for them{note}")


def server_note(root: Path, head: str, asked: tuple[str, bool] | str, module: str,
                server_deps: set[str] | None, runner_deps: set[str] | None) -> str:
    """One line: the running server's revision and how it stands to head."""
    if isinstance(asked, str):
        return f"land: running server: not checked ({asked})"
    return build_note(root, head, "server", asked[0], asked[1], "server", module, server_deps, runner_deps)


def query_runners(main: Path) -> list[tuple[str, str, bool, bool, str]] | str:
    """(hostname, revision, dirty, reported, goos) per runner `harness-cli ls --json` lists, or why not.

    The list is empty without runner_view: the server answers with no runners
    rather than refusing, so an empty list is reported as a gap, not as "none".
    """
    argv = shlex.split(os.environ.get("LAND_RUNNERS_CMD", "")) or [str(main / "bin" / "harness-cli"), "ls", "--json"]
    try:
        p = subprocess.run(argv, capture_output=True, text=True, timeout=30)
    except (OSError, subprocess.TimeoutExpired) as e:
        return f"harness-cli ls: {e}"
    if p.returncode != 0:
        return "harness-cli ls: " + (p.stderr.strip() or p.stdout.strip() or f"exit {p.returncode}").splitlines()[0]
    try:
        rs = json.loads(p.stdout).get("runners") or []
    except (ValueError, AttributeError):
        return "harness-cli ls: output is not the expected JSON"
    if not rs:
        return "no runner listed (runner_view is needed to see them)"
    return [(str(r.get("hostname", "?")), str(r.get("build_revision", "")), bool(r.get("build_dirty", False)),
             bool(r.get("build_reported", False)), str(r.get("goos", ""))) for r in rs]


def runner_notes(root: Path, head: str, asked: list[tuple[str, str, bool, bool, str]] | str, module: str,
                 server_deps: set[str] | None, runner_deps: set[str] | None) -> list[str]:
    """One line per runner: its build and how it stands to head."""
    if isinstance(asked, str):
        return [f"land: running runners: not checked ({asked})"]
    out = []
    for host, rev, dirty, reported, goos in asked:
        who = f"runner {host}"
        if not reported:
            out.append(f"land: running {who}: does not report a build (older than the build report)")
        else:
            out.append(build_note(root, head, who, rev, dirty, "runner", module, server_deps, runner_deps, goos))
    return out


def run_step(name: str, argv: list[str], cwd: Path) -> None:
    print(f"land: {name}: {' '.join(shlex.quote(a) for a in argv)}", flush=True)
    if subprocess.run(argv, cwd=str(cwd)).returncode != 0:
        raise LandError(f"{name} failed (see its output above); nothing after it was done")


def wasm_check_on_host(root: Path, head: str, host: str) -> bool:
    """Make `make wasm-check` on host: True passed, False not made there; raises LandError when it failed.

    make prints the recipe here, so host needs no make and the recipe stays in
    the Makefile alone. -trimpath keeps the directory, new each time, out of the
    build cache's keys.
    """
    p = subprocess.run(["make", "-n", "--no-print-directory", "wasm-check"], cwd=str(root), capture_output=True, text=True)
    recipe = p.stdout.strip()
    if p.returncode != 0 or not recipe:
        print(f"land: wasm check: make -n printed no recipe to send to {host}; making it here")
        return False
    print(f"land: wasm check on {host}: {recipe}", flush=True)
    rc = subprocess.run(["bash", str(REMOTE_RUN), "--host", host, "--rev", head, "--prepare", "go mod download",
                         "--", "env", "GOFLAGS=-trimpath", "sh", "-ec", recipe],
                        cwd=str(root), stdin=subprocess.DEVNULL).returncode
    if rc == 0:
        return True
    if rc != NOT_RUN:
        raise LandError(f"wasm check failed on {host} (see its output above); nothing after it was done")
    print(f"land: wasm check: {host} did not make it (see above); making it here, and the binary comparison too")
    return False


def landed_tasks(root: Path, base: str, head: str) -> list[str]:
    """The tasks whose branch harness/<task-id> ends in one of base..head's
    commits, by what a rebase keeps: author time, author email, subject. The
    branch's reflog must show that commit being made on it: a branch only cut
    from, or moved onto, an unpushed commit has no work of its own there."""
    fmt = "%at%x00%ae%x00%s"
    pushed = set(git(root, "log", f"--format={fmt}", f"{base}..{head}").splitlines())
    tasks = []
    for ref in git(root, "for-each-ref", "--format=%(refname:short)", "refs/heads/harness/").splitlines():
        m = re.fullmatch(r"harness/([0-9a-f]{32})", ref)
        if not m:
            continue
        tip = git(root, "log", "-1", f"--format={fmt}", f"refs/heads/{ref}")
        if tip in pushed and any(
                l.startswith("commit") and l.split("\0", 1)[1] == tip
                for l in git(root, "reflog", "show", f"--format=%gs%x00{fmt}", f"refs/heads/{ref}").splitlines()):
            tasks.append(m.group(1))
    return tasks


def record_landings(root: Path, main: Path, base: str, head: str, issues: list[str]) -> list[str]:
    """Report the pushed work's issues to the harness; the lines to print.
    Never raises: the push is done, and this is only a record of it."""
    try:
        targets = [[i] for i in issues] or [["--task", t] for t in landed_tasks(root, base, head)]
    except (LandError, OSError, subprocess.SubprocessError) as e:
        return [f"issue landing: not recorded ({e}); name the issue: harness-cli issue landed --commit {head[:12]} ISSUE"]
    if not targets:
        return ["issue landing: none recorded; no harness/<task-id> branch ends in a pushed commit. "
                f"If this was an issue's work: harness-cli issue landed --commit {head[:12]} ISSUE"]
    argv = shlex.split(os.environ.get("LAND_LANDED_CMD", "")) or [str(main / "bin" / "harness-cli"), "issue", "landed"]
    lines = []
    for t in targets:
        try:
            p = subprocess.run([*argv, "--commit", head, *t], cwd=main, capture_output=True, text=True, timeout=30)
            said = (p.stdout if p.returncode == 0 else p.stderr or p.stdout).strip().splitlines()
            last = said[-1] if said else f"exit {p.returncode}"
            lines.append(last if p.returncode == 0 else f"issue landing: not recorded for {' '.join(t)}: {last}")
        except (OSError, subprocess.SubprocessError) as e:
            lines.append(f"issue landing: not recorded for {' '.join(t)}: {e}")
    return lines


def land(cwd: Path, *, dry_run: bool = False, host: str = "", issues: list[str] | None = None) -> int:
    root = Path(git(cwd, "rev-parse", "--show-toplevel"))
    head = git(root, "rev-parse", "HEAD")
    git(root, "fetch", "-q", "origin")
    base = git(root, "rev-parse", "origin/main")
    if subprocess.run(["git", "-C", str(root), "merge-base", "--is-ancestor", base, head]).returncode != 0:
        raise LandError(f"origin/main ({base[:12]}) is not an ancestor of HEAD ({head[:12]}): "
                        "rebase onto origin/main first; this never force-pushes")
    main = main_checkout(root)
    branch = git(main, "rev-parse", "--abbrev-ref", "HEAD")
    if branch != "main":
        raise LandError(f"the main checkout {main} is on {branch!r}, not main; it cannot be fast-forwarded")
    paths = git(root, "diff", "--name-only", f"{base}..{head}").splitlines() if base != head else []
    count = git(root, "rev-list", "--count", f"{base}..{head}")
    print(f"land: {count} commit(s), {base[:12]}..{head[:12]}, {len(paths)} path(s)")

    skew = shlex.split(os.environ.get("LAND_SKEW_CMD", "")) or [
        str(root / "scripts" / "wire-skew-check.sh"), *(["--host", host] if host else []), base]
    ident = shlex.split(os.environ.get("LAND_IDENT_CMD", "")) or [
        sys.executable, str(root / "scripts" / "check_local_identifiers.py"), f"{base}..{head}"]
    homedirs = shlex.split(os.environ.get("LAND_HOMEDIRS_CMD", "")) or [
        sys.executable, str(root / "scripts" / "check_home_dirs.py")]
    wasm = shlex.split(os.environ.get("LAND_WASM_CMD", "")) or ["make", "wasm-check"]
    build = shlex.split(os.environ.get("LAND_BUILD_CMD", "")) or ["make", "build"]
    if dry_run:
        print("land: --dry-run: would run the identifier, home directory, skew and wasm checks, push, fast-forward "
              f"{main} and build there")
        if host:
            print(f"land: --dry-run: the skew and wasm checks and the binary comparison would be made on {host}")
        return 0
    if base != head:
        run_step("local identifier check", ident, root)
        run_step("home directory check", homedirs, root)
        run_step("wire skew check", skew, root)
        # LAND_WASM_CMD names a command for this machine, so it is not sent.
        if not host or os.environ.get("LAND_WASM_CMD"):
            run_step("wasm check", wasm, root)
        elif not wasm_check_on_host(root, head, host):
            host = ""  # not asked again for the binaries: an unreachable one costs a timeout
            run_step("wasm check", wasm, root)
        run_step("push", ["git", "push", "origin", f"{head}:refs/heads/main"], root)
        for line in record_landings(root, main, base, head, issues or []):
            print(f"land: {line}")
    else:
        print("land: origin/main is already HEAD; nothing to push")
        for i in issues or []:
            print(f"land: issue landing: not recorded for {i}: nothing was pushed now. If its landing was not reported "
                  f"when it was: harness-cli issue landed --commit {head[:12]} {i} (the server records the time of the report)")
    run_step("fast-forward main checkout", ["git", "merge", "--ff-only", "-q", head], main)
    run_step("build", build, main)
    module = next((l.split()[1] for l in (root / "go.mod").read_text().splitlines()
                   if l.startswith("module ")), "") if (root / "go.mod").is_file() else ""
    server_deps, runner_deps = go_deps(root, "harness-server"), go_deps(root, "agent-runner")
    hints = restart_hints(paths, module, server_deps, runner_deps,
                          go_deps(root, "harness-webui-wasm", {"GOOS": "js", "GOARCH": "wasm"})) if paths else []
    print(f"land: landed {head[:12]} and built {main}/bin")
    for h in hints:
        print(f"land: {h}")
    if not hints and paths:
        print("land: no running part changed; nothing to restart")
    server, runners = query_server(main), query_runners(main)
    if host and os.environ.get("LAND_BINCMP", "") != "off":
        wanted = builds_to_compare(root, head, server, runners)
        try:
            if wanted:
                compare_on_host(root, host, head, wanted)
        except (LandError, OSError) as e:  # the landing is done; binary_verdict builds here instead
            print(f"land: binary comparison: not made on {host} ({e}); building here")
    print(server_note(root, head, server, module, server_deps, runner_deps))
    for line in runner_notes(root, head, runners, module, server_deps, runner_deps):
        print(line)
    for line in gate_notice(root, base, head):
        print(line)
    return 0


def cli(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--dry-run", action="store_true", help="check and print the plan; change nothing")
    ap.add_argument("--host", default=os.environ.get("LAND_REMOTE_HOST", ""),
                    help="ssh destination to make the heavy checks on (default: $LAND_REMOTE_HOST; none: all here)")
    ap.add_argument("--issue", action="append", default=[], metavar="ID",
                    help="issue whose work this lands, recorded as landed after the push (repeatable; default: "
                    "the issues of the harness/<task-id> branches that end in a pushed commit)")
    args = ap.parse_args(argv)
    try:
        return land(Path.cwd(), dry_run=args.dry_run, host=args.host, issues=args.issue)
    except LandError as e:
        print(f"land: {e}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(cli(sys.argv[1:]))
