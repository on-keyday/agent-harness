#!/usr/bin/env python3
"""server.py — control harness-server as a detached background process.

Cross-platform port of ``scripts/server.sh``. State (pid/log files) and
slot naming are interchangeable with the Bash version.

Usage::

    python scripts/server.py up [--as TAG] [harness-server flags...]
    python scripts/server.py down [--as TAG] [--no-hold]
    python scripts/server.py update [--as TAG] [--no-pull] [--no-build] [--restart] [--force]
    python scripts/server.py register [--as TAG] [--no-start] [harness-server flags...]
    python scripts/server.py unregister [--as TAG] [--no-stop]
    python scripts/server.py status [--as TAG]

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

``update`` pulls (``git pull --ff-only``) and then does only what the pulled
paths need, by the same rule ``scripts/land.py`` prints its hints with: a
change to a package the SERVER builds means ``make build`` and a restart through
``scripts/restart.py <slot>`` (the flags it runs with, its tasks held for the
runners to re-adopt, as ``down`` does); a change only to webui/ or to the
WebUI's wasm means ``make build`` and a browser reload, the server untouched
(it serves webui/ from disk); a change only a runner builds is reported and NOT
acted on, since a runner restart ends its agents; nothing pulled does nothing.
``--restart`` restarts anyway; ``--no-build`` skips the build (``scripts/land.py``
already built); ``--no-pull`` skips the pull and so builds and restarts
unconditionally. ``--force`` pulls and then builds and restarts whatever the pull
brought: for a checkout that was pulled by hand first, so the diff the pull
reports is empty although the running server is older than HEAD. The restart runs detached; its progress is in
``bin/.run/<slot>.restart.log``.

``register`` (Linux) makes the server come back after a reboot: a systemd user
unit whose ExecStart is ``server.py up`` with the flags and ExecStop is
``server.py down`` (so a shutdown holds the tasks, as a deliberate restart
does). With no flags it takes those of the slot's last successful start
(``bin/.run/<slot>.argv.json``), so a server already running from ``up`` is
registered as it runs. The unit is ``harness-<slot>.service``, the name
``restart.py`` looks a slot's unit up by: once it exists, ``update`` restarts
the server through ``systemctl --user restart``. ``--no-start`` registers
without starting; a server already running from ``up`` stays outside the unit
until its next restart. Needs linger (``sudo loginctl enable-linger $USER``,
once): without it ``register`` refuses (``--no-start`` registers anyway),
because the user manager would not start the unit at boot and would stop it,
and so the server, at the last logout. ``unregister`` stops the
server through the unit (``--no-stop`` leaves it running) and removes it.

State: ``bin/.run/<slot>.{pid,log}``. Build with ``make build`` before
first ``up``.
"""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path
from typing import NamedTuple

from bootstrap import ensure_venv

ensure_venv()

import cgroup_adopt
import land
import user_unit
from daemon import _ROOT, _strip_flag, daemon_down, daemon_up, pid_file, recorded_argv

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


# A NamedTuple, not a dataclass: tests load this file by path without putting it
# in sys.modules, and dataclasses looks the class's module up there.
class UpdatePlan(NamedTuple):
    build: bool
    restart: bool
    notes: list[str]


def update_plan(paths: list[str], module: str, server_deps, runner_deps, wasm_deps) -> UpdatePlan:
    """What ``update`` does for the paths a pull brought in. The restart question
    is land.py's: a server restart only when a package the server BUILDS
    changed. A change to webui/ (or to a package only the WebUI's wasm builds) is
    a build, so main.wasm is fresh, and a browser reload: the server runs
    --webui-dir and serves it from disk. A change only a runner builds is noted
    and left alone, because restarting a runner ends its agents."""
    hints = land.restart_hints(paths, module, server_deps, runner_deps, wasm_deps)
    restart = any(h.startswith("restart the server") for h in hints)
    notes = [h for h in hints if not h.startswith("restart the server")]
    notes = [("NOT done: " + h) if h.startswith("restart the runner") else h for h in notes]
    return UpdatePlan(build=bool(paths), restart=restart, notes=notes)


def _git(*args: str) -> str:
    p = subprocess.run(["git", "-C", str(_ROOT), *args], capture_output=True, text=True)
    if p.returncode != 0:
        raise RuntimeError(f"git {' '.join(args)}: {(p.stderr or p.stdout).strip()}")
    return p.stdout.strip()


def _module() -> str:
    gomod = _ROOT / "go.mod"
    if not gomod.is_file():
        return ""
    return next((l.split()[1] for l in gomod.read_text().splitlines() if l.startswith("module ")), "")


def _update(slot: str, rest: list[str]) -> int:
    flags = {"--no-pull", "--no-build", "--restart", "--force"}
    given = {a for a in rest if a in flags}
    unknown = [a for a in rest if a not in flags]
    if unknown:
        sys.stderr.write(f"server.py update: unexpected argument(s): {' '.join(unknown)}\n")
        _usage_and_exit()
    restart_py = [sys.executable, str(Path(__file__).resolve().parent / "restart.py"), slot]

    def step(argv: list[str]) -> bool:
        print("+", " ".join(argv), flush=True)
        if subprocess.run(argv, cwd=_ROOT).returncode != 0:
            sys.stderr.write(f"server.py update: `{argv[0]}` failed; the server was not restarted by it\n")
            return False
        return True

    notes: list[str] = []
    if "--no-pull" in given:
        # No pull, so no way to say what changed: build and restart, as asked.
        build, restart = "--no-build" not in given, True
    else:
        try:
            old = _git("rev-parse", "HEAD")
            if not step(["git", "pull", "--ff-only"]):
                return 1
            new = _git("rev-parse", "HEAD")
            paths = _git("diff", "--name-only", f"{old}..{new}").splitlines() if old != new else []
        except RuntimeError as e:
            sys.stderr.write(f"server.py update: {e}\n")
            return 1
        if not paths and not given & {"--restart", "--force"}:
            print(f"[{slot}] already up to date ({new[:12]}); nothing to build or restart "
                  "(pulled by hand earlier? --force builds and restarts anyway)")
            return 0
        plan = update_plan(paths, _module(), land.go_deps(_ROOT, "harness-server"),
                           land.go_deps(_ROOT, "agent-runner"),
                           land.go_deps(_ROOT, "harness-webui-wasm", {"GOOS": "js", "GOARCH": "wasm"}))
        build, restart, notes = plan.build and "--no-build" not in given, plan.restart, plan.notes
        print(f"[{slot}] {len(paths)} path(s) changed: " +
              ("build" if build else "no build") + ", " + ("restart the server" if restart or "--restart" in given else "no server restart"))
    if "--restart" in given:
        restart = True
    if "--force" in given:
        # The pull's diff is not what the running server lacks when HEAD moved
        # before this run: build (unless --no-build) and restart regardless.
        build, restart = "--no-build" not in given, True
    if build and not step(["make", "build"]):
        return 1
    if restart:
        if not step(restart_py):
            return 1
        print(f"[{slot}] restart requested; progress: tail bin/.run/{slot}.restart.log")
    for n in notes:
        print(f"[{slot}] {n}")
    return 0


def _not_linux() -> bool:
    if sys.platform.startswith("linux"):
        return False
    sys.stderr.write("server.py register/unregister/status: Linux only (a systemd user unit)\n")
    return True


def _tag_flags(slot: str) -> list[str]:
    return ["--as", slot[len(_DEFAULT_SLOT) + 1:]] if slot != _DEFAULT_SLOT else []


def _running_outside(slot: str, unit: str) -> int | None:
    """The pid of the slot's server when it runs outside *unit*'s cgroup."""
    try:
        pid = int(pid_file(slot).read_text().strip())
    except (OSError, ValueError):
        return None
    cg = cgroup_adopt.current_cgroup(pid)
    return pid if cg and cg != unit else None


def _register(slot: str, rest: list[str]) -> int:
    if _not_linux():
        return 2
    start_now = True
    while rest and rest[0] == "--no-start":
        start_now, rest = False, rest[1:]
    flags = rest
    if not flags:
        rec = recorded_argv(slot)
        if rec is None or rec[0] != _BIN:
            sys.stderr.write(
                f"[{slot}] no flags given and no recorded start to take them from; start it once "
                f"with `server.py up [flags...]`, or pass its flags here\n")
            return 2
        flags = rec[2]
        print(f"[{slot}] flags from its last start: {len(flags)} argument(s)")
    flags = _strip_flag(_strip_flag(list(flags), "shutdown-file"), "log-file")
    unit = cgroup_adopt.systemd_unit_name(slot)
    # Without linger the user manager stops at the last logout and takes the
    # unit with it (ExecStop = server.py down): registered over ssh, the server
    # would stop when that session ends, which one started by `up` survives.
    if not user_unit.linger_enabled():
        msg = (f"[{slot}] linger is off for this user (or loginctl could not say): the user manager "
               f"starts at a login and stops at the last logout, so {unit} would not start at boot "
               f"and would stop the server when your session ends. Run once: {user_unit.LINGER_HOW}\n")
        if start_now:
            sys.stderr.write(msg + f"[{slot}] nothing was registered (--no-start registers the unit "
                             "without starting it, for enabling linger afterwards)\n")
            return 2
        sys.stderr.write(msg)
    me = str(Path(__file__).resolve())
    body = (
        f"[Unit]\n"
        f"Description=harness server ({slot})\n"
        f"After=network-online.target\n"
        f"Wants=network-online.target\n"
        f"\n"
        f"[Service]\n"
        # server.py up spawns the server detached and exits; RemainAfterExit keeps
        # the unit active so a stop runs ExecStop = server.py down, which holds
        # the tasks for the next server as a deliberate restart does.
        f"Type=oneshot\n"
        f"RemainAfterExit=yes\n"
        f"WorkingDirectory={_ROOT}\n"
        f"Environment=PATH={user_unit.registering_path().replace('%', '%%')}\n"
        f"ExecStart={user_unit.exec_line([me, 'up', *_tag_flags(slot), *flags])}\n"
        f"ExecStop={user_unit.exec_line([me, 'down', *_tag_flags(slot)])}\n"
        f"\n"
        f"[Install]\n"
        f"WantedBy=default.target\n"
    )
    rc = user_unit.install(unit, body, start_now, directory=user_unit.unit_dir(),
                           meanwhile="scripts/server.py up", linger_note=False)
    if rc == 0 and (pid := _running_outside(slot, unit)) is not None:
        print(f"[{slot}] the running server (pid={pid}) was started outside {unit} and stays there "
              f"until its next restart; `systemctl --user restart {unit}` moves it now "
              f"(its tasks are held, as with `server.py update`)")
    return rc


def _status(slot: str) -> int:
    if _not_linux():
        return 2
    try:
        return subprocess.run(["systemctl", "--user", "status", cgroup_adopt.systemd_unit_name(slot),
                               "--no-pager"], timeout=30).returncode
    except (OSError, subprocess.SubprocessError) as e:
        sys.stderr.write(f"[{slot}] systemctl --user status: {e}\n")
        return 1


def _usage_and_exit() -> None:
    sys.stderr.write(
        "usage: server.py {up [--as TAG] [flags...]|down [--as TAG] [--no-hold]|update [--as TAG] [--no-pull] [--no-build] [--restart] [--force]"
        "|register [--as TAG] [--no-start] [flags...]|unregister [--as TAG] [--no-stop]|status [--as TAG]}\n"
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
    if cmd == "register":
        return _register(slot, rest)
    if cmd == "unregister":
        if _not_linux():
            return 2
        unknown = [a for a in rest if a != "--no-stop"]
        if unknown:
            sys.stderr.write(f"server.py unregister: unexpected argument(s): {' '.join(unknown)}\n")
            _usage_and_exit()
        return user_unit.remove(cgroup_adopt.systemd_unit_name(slot), "--no-stop" not in rest,
                                directory=user_unit.unit_dir())
    if cmd == "status":
        return _status(slot)
    _usage_and_exit()
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
