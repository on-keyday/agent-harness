#!/usr/bin/env python3
"""Land the current branch's HEAD on main, the whole procedure in one command.

    python3 scripts/land.py [--dry-run]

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
3. `git push origin HEAD:main`.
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

Each step that fails stops the run with nothing after it done, and says which
step and why. LAND_IDENT_CMD / LAND_HOMEDIRS_CMD / LAND_SKEW_CMD / LAND_WASM_CMD / LAND_BUILD_CMD replace those
steps, and LAND_WHOAMI_CMD / LAND_RUNNERS_CMD the server and runner queries (tests).
"""
from __future__ import annotations

import argparse
import json
import os
import hashlib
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


def binary_verdict(root: Path, rev: str, head: str, cmd: str, goos: str) -> str | None:
    """"identical", "differs", a "not compared (why)" string, or None when disabled."""
    if os.environ.get("LAND_BINCMP", "") == "off":
        return None
    try:
        return "identical" if build_hash(root, rev, cmd, goos) == build_hash(root, head, cmd, goos) else "differs"
    except (LandError, OSError) as e:
        return f"not compared ({e})"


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
    def anc(a: str, b: str) -> bool:
        return subprocess.run(["git", "-C", str(root), "merge-base", "--is-ancestor", a, b]).returncode == 0
    if rev == head:
        return f"land: running {who}: {tag}, this landing"
    if anc(head, rev):
        return f"land: running {who}: {tag}, which already contains this landing"
    if not anc(rev, head):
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


def land(cwd: Path, *, dry_run: bool = False) -> int:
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

    skew = shlex.split(os.environ.get("LAND_SKEW_CMD", "")) or [str(root / "scripts" / "wire-skew-check.sh"), base]
    ident = shlex.split(os.environ.get("LAND_IDENT_CMD", "")) or [
        sys.executable, str(root / "scripts" / "check_local_identifiers.py"), f"{base}..{head}"]
    homedirs = shlex.split(os.environ.get("LAND_HOMEDIRS_CMD", "")) or [
        sys.executable, str(root / "scripts" / "check_home_dirs.py")]
    wasm = shlex.split(os.environ.get("LAND_WASM_CMD", "")) or ["make", "wasm-check"]
    build = shlex.split(os.environ.get("LAND_BUILD_CMD", "")) or ["make", "build"]
    if dry_run:
        print("land: --dry-run: would run the identifier, home directory, skew and wasm checks, push, fast-forward "
              f"{main} and build there")
        return 0
    if base != head:
        run_step("local identifier check", ident, root)
        run_step("home directory check", homedirs, root)
        run_step("wire skew check", skew, root)
        run_step("wasm check", wasm, root)
        run_step("push", ["git", "push", "origin", f"{head}:refs/heads/main"], root)
    else:
        print("land: origin/main is already HEAD; nothing to push")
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
    print(server_note(root, head, query_server(main), module, server_deps, runner_deps))
    for line in runner_notes(root, head, query_runners(main), module, server_deps, runner_deps):
        print(line)
    for line in gate_notice(root, base, head):
        print(line)
    return 0


def cli(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--dry-run", action="store_true", help="check and print the plan; change nothing")
    args = ap.parse_args(argv)
    try:
        return land(Path.cwd(), dry_run=args.dry_run)
    except LandError as e:
        print(f"land: {e}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(cli(sys.argv[1:]))
