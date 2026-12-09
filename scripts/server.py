#!/usr/bin/env python3
"""server.py — control harness-server as a detached background process.

Cross-platform port of ``scripts/server.sh``. State (pid/log files) and
slot naming are interchangeable with the Bash version.

Usage::

    python scripts/server.py up [--as TAG] [harness-server flags...]
    python scripts/server.py down [--as TAG] [--no-hold]
    python scripts/server.py update [--as TAG] [--no-build]

``--as`` is supported for symmetry with ``runner.py``, in case you want
to run multiple servers on the same host (e.g. listening on different
ports, different data-dirs); without ``--as`` the slot is
``harness-server``.

Examples::

    python scripts/server.py up --listen :8539 --data-dir ./harness-data
    python scripts/server.py up --operator-psk-file ./operator-psk
    python scripts/server.py up --as alt --listen :8540 --data-dir ./harness-data-alt
    python scripts/server.py down
    python scripts/server.py down --as alt
    python scripts/server.py down --no-hold   # a FULL stop: hold nothing

``--no-hold`` is for taking the fleet down rather than restarting it. An
ordinary ``down`` asks every runner to keep its tasks' children alive for
``--hold-window`` (90s) so the next server re-adopts them; with no next
server those children sit out the whole window and are then killed anyway,
so this says up front that nobody is coming.

``update`` is for a server that is already up and a binary that is newer:
``make build`` (skipped with ``--no-build``, e.g. after ``scripts/land.py``
built it), then ``scripts/restart.py <slot>``, which restarts it with the flags
it is running with (or its last recorded ones when it has died) and holds its
tasks for the runners to re-adopt, as ``down`` does. Only the SERVER restarts:
a runner restart ends its agents, and a runner reconnects by itself. The
restart runs detached; its progress is in ``bin/.run/<slot>.restart.log``.

State: ``bin/.run/<slot>.{pid,log}``. Build with ``make build`` before
first ``up``.
"""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path

from bootstrap import ensure_venv

ensure_venv()

from daemon import _ROOT, daemon_down, daemon_up

_BIN = "harness-server"
_DEFAULT_SLOT = "harness-server"


def _parse_tag(args: list[str]) -> tuple[str, list[str]]:
    tag = ""
    if args and args[0] == "--as":
        if len(args) < 2 or not args[1]:
            sys.stderr.write("usage: server.py {up|down} --as TAG [...]\n")
            sys.exit(2)
        tag = args[1]
        args = args[2:]
    slot = f"{_DEFAULT_SLOT}-{tag}" if tag else _DEFAULT_SLOT
    return slot, args


def update_commands(slot: str, no_build: bool) -> list[list[str]]:
    """The commands ``update`` runs, in order. Split from running them so a test
    can read what a slot's update would do without building or restarting."""
    here = Path(__file__).resolve().parent
    cmds: list[list[str]] = []
    if not no_build:
        cmds.append(["make", "build"])
    cmds.append([sys.executable, str(here / "restart.py"), slot])
    return cmds


def _update(slot: str, rest: list[str]) -> int:
    no_build = "--no-build" in rest
    rest = [a for a in rest if a != "--no-build"]
    if rest:
        sys.stderr.write(f"server.py update: unexpected argument(s): {' '.join(rest)}\n")
        _usage_and_exit()
    for argv in update_commands(slot, no_build):
        print("+", " ".join(argv), flush=True)
        if subprocess.run(argv, cwd=_ROOT).returncode != 0:
            sys.stderr.write(f"server.py update: `{argv[0]}` failed; the server was not restarted by it\n")
            return 1
    print(f"[{slot}] restart requested; progress: tail bin/.run/{slot}.restart.log")
    return 0


def _usage_and_exit() -> None:
    sys.stderr.write(
        "usage: server.py {up [--as TAG] [flags...]|down [--as TAG] [--no-hold]|update [--as TAG] [--no-build]}\n"
    )
    sys.exit(2)


def main(argv: list[str]) -> int:
    if not argv:
        _usage_and_exit()
    cmd, rest = argv[0], argv[1:]
    slot, rest = _parse_tag(rest)
    if cmd == "up":
        try:
            daemon_up(slot, _BIN, *rest)
        except (FileNotFoundError, RuntimeError):
            return 1
        return 0
    if cmd == "down":
        hold = True
        if "--no-hold" in rest:
            rest = [a for a in rest if a != "--no-hold"]
            hold = False
        if rest:
            sys.stderr.write(f"server.py down: unexpected argument(s): {' '.join(rest)}\n")
            _usage_and_exit()
        try:
            daemon_down(slot, _BIN, hold=hold)
        except RuntimeError:
            return 1
        return 0
    if cmd == "update":
        return _update(slot, rest)
    _usage_and_exit()
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
