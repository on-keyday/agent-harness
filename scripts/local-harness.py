#!/usr/bin/env python3
"""Stand up one ordinary server + runner pair on this machine, the way the
README's Quick start does by hand, and keep it.

What makes it ordinary rather than a dummy (scripts/dummy-harness.py):

  - both daemons are server.py / runner.py slots (`--as TAG`, default `local`),
    so `scripts/server.sh down --as local`, restart.py and bin/.run/ all see
    them like any other slot;
  - a data dir that persists across `down` / `up` (default
    .harness-local/<TAG>/ in this checkout): tasks, enrollments, the operator
    secret and the server key all survive;
  - the runner is enrolled through `harness-cli runner enroll` with this host's
    own runner key, and pins the server's key with --server-pubkey-file;
  - worktrees on (no --no-worktree), no model override, agents from the preset
    table (`--agents`, default claude);
  - the runner reads its roots and max_tasks from <data dir>/roots.json
    (`--roots-file` only), so an edit there applies within seconds, no
    restart. The first `up` writes it from --roots (default this checkout) and
    --max-tasks (default 4), plus any `-- --no-worktree` /
    `--force-inject-harness-settings`; a later `up` keeps it, and refuses those
    flags unless they say what it says, rather than ignore them;
    --rewrite-roots writes it from them again. The runner also gets
    `--max-tasks 4`, which applies only if the file has no max_tasks.

It still drops every HARNESS_* and claude session marker from its own
environment first (task_env): run from inside a harness task, the inherited
HARNESS_SERVER_PUBKEY would make the runner pin the LIVE server's key and
refuse this one, and HARNESS_AUTH_TICKET would make every harness-cli call
here fail BadTicket.

Usage:
  scripts/local-harness.py up   [--as TAG] [--port N] [--data-dir DIR] [--roots P[,P...]]
                                [--agents NAME,...] [--max-tasks N] [--rewrite-roots] [--no-build]
                                [--server-arg=--flag ...] [-- <extra agent-runner flags>]
  scripts/local-harness.py env  [--as TAG]   # print `unset` / `export` lines to eval
  scripts/local-harness.py down [--as TAG]   # stop both; the data dir is kept

  scripts/local-harness.py up
  eval "$(scripts/local-harness.py env)"
  bin/harness-cli ls

The server listens on 127.0.0.1:<port> (default 8539). To expose it, pass
--server-arg=--listen=:8539 — the runner and `env` still dial 127.0.0.1.
"""

from __future__ import annotations

import argparse
import importlib.util
import os
import shlex
import socket
import subprocess
import sys
import time
from pathlib import Path

_SCRIPTS = Path(__file__).resolve().parent
sys.path.insert(0, str(_SCRIPTS))

from agent_presets import AgentsPresetError, apply_agents_preset  # noqa: E402  (stdlib-only)
from bootstrap import ensure_venv  # noqa: E402  (stdlib-only, safe above venv)
import task_env  # noqa: E402  (stdlib-only)

ensure_venv()

# Below here we are inside scripts/.venv; daemon imports psutil at module level.
import daemon  # noqa: E402


def _load_dummy_harness():
    """Borrow dummy-harness.py's build() and listening() — the same importlib
    route netem-lab uses, because the filename has a hyphen."""
    spec = importlib.util.spec_from_file_location("dummy_harness", _SCRIPTS / "dummy-harness.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


dh = _load_dummy_harness()

REPO_ROOT = _SCRIPTS.parent
DEFAULT_TAG = "local"
DEFAULT_PORT = 8539


def die(msg: str, code: int = 1) -> "NoReturn":  # type: ignore[valid-type]
    print(f"local-harness: {msg}", file=sys.stderr)
    raise SystemExit(code)


def slots(tag: str) -> tuple[str, str]:
    """(server slot, runner slot) — exactly what `server.py --as TAG` and
    `runner.py --as TAG` name them."""
    return f"harness-server-{tag}", f"agent-runner-{tag}"


def flag_value(args: list[str], name: str) -> str | None:
    """The value Go's flag package would see for --NAME in *args*: the last
    `--NAME V` or `--NAME=V` wins."""
    val = None
    long, long_eq = f"--{name}", f"--{name}="
    for i, a in enumerate(args):
        if a == long and i + 1 < len(args):
            val = args[i + 1]
        elif a.startswith(long_eq):
            val = a[len(long_eq):]
    return val


def listen_port(listen: str) -> int:
    """The port of a --listen value (`host:port` or `:port`)."""
    return int(listen.rsplit(":", 1)[1])


def cid_for(port: int) -> str:
    # Always the loopback DIAL address, whatever the server binds to: a bind
    # address such as `:8539` is not something a client can dial on every OS.
    return f"ws:127.0.0.1:{port}-*"


def has_flag(args: list[str], name: str) -> bool:
    """Whether NAME appears in *args* as Go's flag package reads it: one dash
    or two, bare or as =V."""
    return any(a.startswith("-") and a.lstrip("-").split("=", 1)[0] == name for a in args)


ROOTS_FILE = "roots.json"
# The runner's concurrency when the roots file has no max_tasks, not the
# runner's default 1: an interactive session holds a slot for its whole life,
# so with one slot every follow-up task sits Queued and the symptom is
# silence, not an error.
DEFAULT_MAX_TASKS = 4
# What the roots file holds, so given to the runner beside --roots-file they
# would be refused (--roots) or lose to it (--max-tasks).
FILE_FLAGS = ("roots", "roots-file", "max-tasks", "write-roots-file")
# The per-runner root modes: --write-roots-file writes them into the file; the
# runner refuses them beside --roots-file.
MODE_FLAGS = ("no-worktree", "force-inject-harness-settings")


def split_runner_extra(extra: list[str]) -> tuple[list[str], list[str]]:
    """(root-mode flags, the rest) of the extra agent-runner flags. A flag the
    roots file owns is refused: local-harness's own --roots / --max-tasks
    write it, and an edit changes it."""
    for name in FILE_FLAGS:
        if has_flag(extra, name):
            die(f"--{name} after '--': give --roots / --max-tasks to local-harness, "
                f"or edit <data dir>/{ROOTS_FILE}", 2)
    mode = [a for a in extra if any(has_flag([a], n) for n in MODE_FLAGS)]
    return mode, [a for a in extra if a not in mode]


def settle_roots_file(path: Path, roots: str, max_tasks: int, mode: list[str], *,
                      rewrite: bool, given: list[str]) -> None:
    """Leave *path* as the runner should read it. Absent, or with
    --rewrite-roots: written from the flags. Present: kept, edits and all.
    *given* names the roots flags this `up` was given; against a kept file
    they refuse unless they say what it already says, since otherwise they
    would change nothing.

    `agent-runner --write-roots-file` writes the flags' file — the format's
    one writer — into a name beside *path*, which then replaces it: the
    writer refuses a path that exists, and a running runner rereads *path*.
    Comparing that rendering byte for byte is how "says what it already
    says" is decided without reading the format here."""
    exists = path.exists()
    if exists and not rewrite and not given:
        return
    tmp = path.with_name(path.name + ".new")
    tmp.unlink(missing_ok=True)
    path.parent.mkdir(parents=True, exist_ok=True)
    argv = [str(daemon.bin_path("agent-runner")), "--roots", roots,
            "--max-tasks", str(max_tasks), *mode, "--write-roots-file", str(tmp)]
    try:
        r = subprocess.run(argv, capture_output=True, text=True, encoding="utf-8", errors="replace")
    except OSError as exc:
        die(f"writing {path}: {exc}", 2)
    if r.returncode != 0:
        tmp.unlink(missing_ok=True)
        die(f"writing {path}: {r.stderr.strip()}", 2)
    if exists and not rewrite:
        same = tmp.read_bytes() == path.read_bytes()
        tmp.unlink()
        if same:
            return
        die(f"{path} exists and the runner reads only it, so {', '.join(given)} would "
            f"change nothing: edit it (a running runner rereads it within seconds), "
            f"or pass --rewrite-roots to write it from the flags", 2)
    os.replace(tmp, path)
    print(f"local-harness: wrote {path}")


def runner_argv(cid: str, pub_file: Path, roots_file: Path, rest: list[str]) -> list[str]:
    """The runner slot's flags: its roots and concurrency come from the file,
    so restart.py replays them unchanged and an edit is never overridden.
    --max-tasks is only the fallback for a file without max_tasks (the
    file's wins)."""
    return ["--server-cid", cid, "--server-pubkey-file", str(pub_file),
            "--roots-file", str(roots_file), "--max-tasks", str(DEFAULT_MAX_TASKS), *rest]


def alive(slot: str, bin_name: str) -> bool:
    try:
        pid = int(daemon.pid_file(slot).read_text().strip())
    except (OSError, ValueError):
        return False
    return daemon.verify_owner(pid, bin_name)


def recorded_server(tag: str) -> tuple[int, Path]:
    """(port, data dir) the tag's server was last started with, read back from
    its argv record — the slot's own record of what it is, not a copy."""
    server_slot, _ = slots(tag)
    rec = daemon.recorded_argv(server_slot)
    if rec is None:
        die(f"no record of a server for --as {tag} ({daemon.argv_file(server_slot)}); run 'up' first")
    _, cwd, args = rec
    listen, data = flag_value(args, "listen"), flag_value(args, "data-dir")
    if not listen or not data:
        die(f"{daemon.argv_file(server_slot)} lacks --listen / --data-dir; was this slot started by local-harness?")
    return listen_port(listen), (Path(cwd) / data).resolve()


def client_env(data: Path) -> dict[str, str]:
    """This process's (already scrubbed) environment plus what a harness-cli
    needs to talk to the local server as its operator."""
    env = dict(os.environ)
    env["HARNESS_OPERATOR_PSK_FILE"] = str(data / "operator-psk")
    env["HARNESS_SERVER_PUBKEY_FILE"] = str(data / "server-key.pub")
    return env


def wait_for(pred, seconds: float) -> bool:
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if pred():
            return True
        time.sleep(0.25)
    return pred()


def log_tail(slot: str) -> str:
    try:
        return daemon.log_file(slot).read_text(encoding="utf-8", errors="replace")[-2000:]
    except OSError:
        return ""


def cmd_up(tag: str, port: int, data: Path, roots: str, agents: str, max_tasks: int,
           build: bool, server_extra: list[str], runner_extra: list[str], *,
           rewrite_roots: bool, given: list[str]) -> int:
    server_slot, runner_slot = slots(tag)
    # Refuse a bad --agents / runner flag set before anything starts, rather
    # than after the server is up and the key enrolled.
    mode, runner_extra = split_runner_extra(runner_extra)
    given = given + mode
    try:
        apply_agents_preset(agents, list(runner_extra))
    except AgentsPresetError as exc:
        die(str(exc), 2)

    server_running = alive(server_slot, "harness-server")
    if server_running:
        port, data = recorded_server(tag)
        server_args = []
    else:
        server_args = ["--listen", f"127.0.0.1:{port}", "--data-dir", str(data), *server_extra]
        port = listen_port(flag_value(server_args, "listen") or "")
    cid = cid_for(port)
    roots_file = data / ROOTS_FILE
    if build:
        dh.build()
    settle_roots_file(roots_file, roots, max_tasks, mode, rewrite=rewrite_roots, given=given)

    if not server_running:
        if dh.listening(port):
            die(f"127.0.0.1:{port} is already in use by something other than slot {server_slot}; pass --port")
        data.mkdir(parents=True, exist_ok=True)
        try:
            daemon.daemon_up(server_slot, "harness-server", *server_args)
        except (FileNotFoundError, RuntimeError):
            return 1
    else:
        print(f"[{server_slot}] already running; its recorded flags stand (down first to change them)")

    psk_file, pub_file = data / "operator-psk", data / "server-key.pub"
    if not wait_for(lambda: dh.listening(port) and psk_file.is_file() and pub_file.is_file(), 20):
        sys.stderr.write(log_tail(server_slot))
        die(f"server never listened on {port} with {psk_file.name} and {pub_file.name} in {data}", 2)

    # Enroll through the operator verb, not by writing runner-keys.json: the
    # server answers AlreadyEnrolled (exit 0) on a re-up, so this is idempotent.
    key_args = ["--print-pubkey"]
    if kf := flag_value(runner_extra, "runner-key-file"):
        key_args += ["--runner-key-file", kf]
    pub = subprocess.run([str(daemon.bin_path("agent-runner")), *key_args],
                         check=True, capture_output=True, text=True).stdout.strip()
    env = client_env(data)
    enroll = subprocess.run(
        [str(daemon.bin_path("harness-cli")), "--server-cid", cid,
         "runner", "enroll", pub, "--label", socket.gethostname()],
        env=env, capture_output=True, text=True, encoding="utf-8", errors="replace",
    )
    sys.stdout.write(enroll.stdout)
    if enroll.returncode != 0:
        sys.stderr.write(enroll.stderr)
        die("runner enroll failed", 2)

    if not alive(runner_slot, "agent-runner"):
        runner_args = runner_argv(cid, pub_file, roots_file, runner_extra)
        try:
            runner_args = apply_agents_preset(agents, runner_args)
        except AgentsPresetError as exc:
            die(str(exc), 2)
        try:
            daemon.daemon_up(runner_slot, "agent-runner", *runner_args)
        except (FileNotFoundError, RuntimeError):
            return 1
    else:
        print(f"[{runner_slot}] already running; its recorded flags stand (down first to change them)")
        rec = daemon.recorded_argv(runner_slot)
        if rec is None or flag_value(rec[2], "roots-file") != str(roots_file):
            serves = flag_value(rec[2], "roots") if rec else None
            print(f"[{runner_slot}] note: it does not read {roots_file}"
                  + (f" (it serves --roots {serves})" if serves else "")
                  + "; down and up to switch it")

    def registered() -> bool:
        out = subprocess.run([str(daemon.bin_path("harness-cli")), "--server-cid", cid, "ls"],
                             env=env, capture_output=True, text=True, encoding="utf-8", errors="replace")
        return "agent=" in out.stdout

    if not wait_for(registered, 20):
        sys.stderr.write(log_tail(runner_slot))
        die(f"runner never registered; both slots are left running for inspection "
            f"(logs: {daemon.log_file(server_slot)}, {daemon.log_file(runner_slot)}) — "
            f"'down --as {tag}' stops them", 2)

    me = f"scripts/{Path(__file__).name}"
    tag_flag = "" if tag == DEFAULT_TAG else f" --as {tag}"
    print(f"local-harness: up  cid={cid}  data={data}  roots={roots_file} (edit to change)  agents={agents}")
    print(f"local-harness: webui http://127.0.0.1:{port}/ (operator secret: {psk_file})")
    print(f"local-harness: eval \"$({me} env{tag_flag})\" to drive it; '{me} down{tag_flag}' to stop")
    return 0


def cmd_env(tag: str) -> int:
    port, data = recorded_server(tag)
    print(task_env.unset_line())
    for key, val in (("HARNESS_SERVER_CID", cid_for(port)),
                     ("HARNESS_SERVER_PUBKEY_FILE", str(data / "server-key.pub")),
                     ("HARNESS_OPERATOR_PSK_FILE", str(data / "operator-psk"))):
        print(f"export {key}={shlex.quote(val)}")
    return 0


def cmd_down(tag: str) -> int:
    server_slot, runner_slot = slots(tag)
    rc = 0
    # Runner first, then a server that holds nothing: no successor is coming.
    for slot, bin_name, kw in ((runner_slot, "agent-runner", {}),
                               (server_slot, "harness-server", {"hold": False})):
        try:
            daemon.daemon_down(slot, bin_name, **kw)
        except RuntimeError:
            rc = 1
    return rc


def main(argv: list[str]) -> int:
    dh.survive_undisplayable_output()
    task_env.scrub_task_env()

    p = argparse.ArgumentParser(add_help=False)
    p.add_argument("sub", nargs="?", default="")
    p.add_argument("--as", dest="tag", default=DEFAULT_TAG)
    p.add_argument("--port", type=int, default=DEFAULT_PORT)
    p.add_argument("--data-dir", default="")
    # None = not given: --roots / --max-tasks only write the roots file, so
    # one given while the file is kept is checked against it (settle_roots_file).
    p.add_argument("--roots")
    p.add_argument("--agents", default="claude")
    p.add_argument("--max-tasks", type=int)
    p.add_argument("--rewrite-roots", action="store_true")
    p.add_argument("--no-build", action="store_true")
    # Repeatable; the "=" form is required for a value starting with a dash
    # (same shape as dummy-harness's).
    p.add_argument("--server-arg", action="append", default=[])
    if "--" in argv:
        cut = argv.index("--")
        argv, runner_extra = argv[:cut], argv[cut + 1:]
    else:
        runner_extra = []
    args, unknown = p.parse_known_args(argv)
    if unknown:
        die(f"unknown flag: {unknown[0]}", 2)

    if args.sub == "up":
        data = Path(args.data_dir).resolve() if args.data_dir else REPO_ROOT / ".harness-local" / args.tag
        given = [f"--{n}" for n, v in (("roots", args.roots), ("max-tasks", args.max_tasks))
                 if v is not None]
        max_tasks = DEFAULT_MAX_TASKS if args.max_tasks is None else args.max_tasks
        return cmd_up(args.tag, args.port, data, args.roots or str(REPO_ROOT), args.agents,
                      max_tasks, not args.no_build, args.server_arg, runner_extra,
                      rewrite_roots=args.rewrite_roots, given=given)
    if args.sub == "env":
        return cmd_env(args.tag)
    if args.sub == "down":
        return cmd_down(args.tag)
    print(__doc__)
    return 1


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
