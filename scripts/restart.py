#!/usr/bin/env python3
"""restart.py — detached restart of a daemon, preserving flags and CWD.

Cross-platform port of ``scripts/restart.sh``. Reads the running pid's
argv, cwd and exe path via procutil (``/proc`` on Linux, the Win32 API on
Windows) and re-launches via a detached subprocess, so the restart sequence
survives even when invoked from a child of the daemon being restarted (e.g. a
Claude Code agent restarting its own agent-runner parent).

Usage::

    python scripts/restart.py <slot> [override flags...]

A slot registered by ``runner-autostart.py register`` is restarted through
its registration instead, because the registration's command re-expands
``--agents`` from ``scripts/agent_presets.py`` and a replayed argv would not:
a systemd user unit (Linux) with ``systemctl --user restart``, or a
``systemd-run`` timer when it is the caller's own slot; a Task Scheduler task
(Windows) by a detached child that stops the slot and then runs
``Start-ScheduledTask``. Its flags come from the registration, so overrides
are refused for it (re-register to change them). Everything below describes
the other slots.

``<slot>`` is the ``bin/.run/<slot>.pid`` name — i.e. the binary name for
primary instances (``agent-runner``, ``harness-server``) or
``<binary>-<tag>`` for additional instances. Flags, CWD, and the
underlying binary are read from the running process so the new instance
comes up identically. When the daemon is no longer running (it crashed),
they are read from ``bin/.run/<slot>.argv.json`` instead, which
``daemon.daemon_up`` writes after every successful start — so the same
command brings a dead daemon back with its last working flags.

Anything after the slot is an *override*: each ``--flag`` named there is
stripped from the inherited argv and the overrides are appended, so the
new instance comes up with just those flags changed. The main use case is
secret rotation without retyping the full flag set::

    python scripts/restart.py harness-server --operator-psk NEWSECRET
    python scripts/restart.py harness-server --operator-psk-file /path/to/new-psk

``--operator-psk`` and ``--operator-psk-file`` are one setting: overriding
either strips both, so switching from the value form to the file form does
not leave the old value behind (the server prefers a value over a file).

``--unset NAME`` (repeatable; restart.py's own, never passed on) strips a
flag without adding anything back, so the daemon falls back to its default.
It strips NAME's group too: ``--unset operator-psk`` leaves the server with
neither form, and it then reads ``<data-dir>/operator-psk`` — write the secret
there FIRST, or the server generates a new one into it::

    python scripts/restart.py harness-server --unset operator-psk
(``--operator-psk`` values are redacted in the restart log,
but the value form is still visible in ``ps`` on the new process — use
the ``-file`` form when that matters.)

An override that describes an agent (``--agent-args``, ``--agent-bin``, …) is
refused for a slot started by ``runner.py up --agents``: its agents are in a
file, which ``runner.py refresh-agents`` changes without a restart.

Examples::

    python scripts/restart.py agent-runner
    python scripts/restart.py agent-runner-2 --max-tasks 4
    python scripts/restart.py harness-server

Output and the restart sequence's stdout/stderr go to
``bin/.run/<slot>.restart.log``; tail it to confirm completion.
"""

from __future__ import annotations

import datetime as _dt
import os
import shutil
import subprocess
import sys
import time
from pathlib import Path

import cgroup_adopt as _cgroup
import daemon as _daemon
import procutil

_DETACHED_FLAG = "--__detached"
_TASK_FLAG = "--__task"

# Flag names whose values are secrets: redacted in the restart log's
# "flags=" line so a rotation doesn't archive the new secret in plaintext.
_SECRET_FLAGS = frozenset({"operator-psk"})

# The server asks its runners to keep their children alive before it goes down,
# collects their answers, drains each held session and writes the result — and
# daemon_down's default hard-kills five seconds after the graceful signal. A
# SIGKILL mid-sequence is the CRASH case, which by design recovers nothing, so
# whatever had not been written yet silently degrades to the old behaviour.
#
# 15s is the server's budget: room for the ack window (1.5s), the drains and
# the per-session captures, with slack for a fleet larger than this one.
# Runners keep the 5s default — they have no such sequence.
_SERVER_DOWN_TIMEOUT = 15.0


def _down_timeout(bin_name: str) -> float:
    """Graceful-shutdown budget for *bin_name* before the hard kill."""
    if bin_name == "harness-server":
        return _SERVER_DOWN_TIMEOUT
    return 5.0



def _override_names(overrides: list[str]) -> list[str]:
    """The ``--flag`` names present in *overrides* (``--name`` / ``--name=v``)."""
    names: list[str] = []
    for tok in overrides:
        if tok.startswith("--"):
            name = tok[2:].split("=", 1)[0]
            if name:
                names.append(name)
    return names


# Flags that set ONE thing two ways. Overriding any member strips every member:
# harness-server takes --operator-psk over --operator-psk-file, so overriding
# only the file would leave the inherited value in force (and in ps).
_FLAG_GROUPS = (frozenset({"operator-psk", "operator-psk-file"}),)


_UNSET = "unset"


def _split_unset(overrides: list[str]) -> tuple[list[str], list[str]]:
    """Separate restart.py's own ``--unset NAME`` / ``--unset=NAME`` from the
    overrides passed on to the daemon. Returns ``(overrides, unset_names)``."""
    rest: list[str] = []
    unset: list[str] = []
    i = 0
    while i < len(overrides):
        tok = overrides[i]
        if tok == f"--{_UNSET}":
            if i + 1 >= len(overrides) or overrides[i + 1].startswith("--"):
                raise ValueError("--unset needs a flag name (e.g. --unset operator-psk)")
            unset.append(overrides[i + 1].lstrip("-"))
            i += 2
            continue
        if tok.startswith(f"--{_UNSET}="):
            name = tok.split("=", 1)[1].lstrip("-")
            if not name:
                raise ValueError("--unset needs a flag name (e.g. --unset=operator-psk)")
            unset.append(name)
            i += 1
            continue
        rest.append(tok)
        i += 1
    return rest, unset


def _beside_agents_file(flags: list[str]) -> list[str]:
    """The flags in *flags* that describe an agent profile, when --agents-file
    is there too: agent-runner refuses them together, by the same rule
    (resolveAgents in cmd/agent-runner/agentsfile.go)."""
    names = set(_override_names([a for a in flags if a.startswith("--")]))
    names = {n.lstrip("-") for n in names}
    if "agents-file" not in names:
        return []
    return sorted("--" + n for n in names
                  if n.startswith("agent") and n not in ("agents-file", "agent-log-format", "agentskills-dir"))


def _merge_flags(inherited: list[str], overrides: list[str], unset: list[str] = ()) -> list[str]:
    """Inherited argv with every override-named and *unset* flag (and its
    group, see ``_FLAG_GROUPS``) stripped, overrides appended. Appending alone
    would usually work (Go flag parsing is last-wins), but stripping keeps
    ``ps`` output honest — no stale ``--operator-psk`` value lingering in
    front of the new one."""
    names = set(_override_names(overrides)) | set(unset)
    for group in _FLAG_GROUPS:
        if names & group:
            names |= group
    merged = list(inherited)
    for name in sorted(names):
        merged = _daemon._strip_flag(merged, name)
    return merged + list(overrides)


def _redact(flags: list[str]) -> list[str]:
    """Copy of *flags* with secret flag values replaced by ``<redacted>``."""
    out: list[str] = []
    i = 0
    while i < len(flags):
        tok = flags[i]
        name = tok[2:].split("=", 1)[0] if tok.startswith("--") else ""
        if name in _SECRET_FLAGS:
            if "=" in tok:
                out.append(f"--{name}=<redacted>")
                i += 1
            else:
                out.append(tok)
                if i + 1 < len(flags) and not flags[i + 1].startswith("--"):
                    out.append("<redacted>")
                    i += 1
                i += 1
            continue
        out.append(tok)
        i += 1
    return out


def _spawn_detached_child(args: list[str], log_path: Path) -> int:
    log_path.parent.mkdir(parents=True, exist_ok=True)
    log_fh = open(log_path, "ab")
    try:
        # Scrub claude-code session markers (CLAUDE_CODE_CHILD_SESSION etc.) from
        # the env so a restart invoked from inside a claude session (/restart-all
        # run in a conversation) doesn't leak them into the runner and suppress
        # spawned agents' local transcripts. Shares daemon._clean_child_env so the
        # `up` and `restart` paths strip the same set. See daemon.py for rationale.
        p = _daemon.popen_detached(
            args,
            stdin=subprocess.DEVNULL,
            stdout=log_fh,
            stderr=subprocess.STDOUT,
            close_fds=True,
            env=_daemon._clean_child_env(),
        )
    finally:
        log_fh.close()
    return p.pid


def _read_proc_state(pid: int) -> tuple[str, list[str], str]:
    """Return ``(bin_basename, flags_after_argv0, cwd)`` for a running pid.

    ``bin_basename`` is normalised to drop a Windows ``.exe`` suffix and a
    Linux ``" (deleted)"`` marker so the value matches the expected
    ``bin_name`` argument that ``daemon_up`` / ``daemon_down`` take.
    """
    proc = procutil.Process(pid)
    try:
        exe = proc.exe()
    except (procutil.AccessDenied, FileNotFoundError, OSError):
        exe = ""
    bin_name = os.path.basename(exe) if exe else proc.name()
    if bin_name.endswith(" (deleted)"):
        bin_name = bin_name[: -len(" (deleted)")].rstrip()
    if os.name == "nt" and bin_name.lower().endswith(".exe"):
        bin_name = bin_name[: -len(".exe")]
    cmdline = proc.cmdline()
    flags = list(cmdline[1:]) if len(cmdline) > 1 else []
    try:
        cwd = proc.cwd()
    except procutil.AccessDenied:
        # Windows (procutil does not read another process's memory). Every
        # daemon in bin/.run was started by daemon_up, which starts it there.
        cwd = str(_daemon._ROOT)
    return bin_name, flags, cwd


def _ts() -> str:
    return _dt.datetime.now().astimezone().isoformat(timespec="seconds")


def _do_restart(slot: str, bin_name: str, flags: list[str], orig_cwd: str) -> None:
    """Run inside the detached child: down, sleep, up. All output → restart log."""
    log = _daemon.restart_log(slot)
    log.parent.mkdir(parents=True, exist_ok=True)
    with open(log, "a", encoding="utf-8") as fh:

        def emit(msg: str) -> None:
            fh.write(msg + "\n")
            fh.flush()

        emit(
            f"[{_ts()}] restart {slot} (bin={bin_name}) begin "
            f"(cwd={orig_cwd} flags={' '.join(_redact(flags))})"
        )
        try:
            os.chdir(orig_cwd)
        except OSError as e:
            emit(f"[{slot}] chdir({orig_cwd}) failed: {e}")

        # daemon_up/down print to stdout/stderr; redirect them into the log.
        old_stdout, old_stderr = sys.stdout, sys.stderr
        sys.stdout = fh
        sys.stderr = fh
        try:
            try:
                _daemon.daemon_down(slot, bin_name, timeout=_down_timeout(bin_name))
            except Exception as e:
                emit(f"[{slot}] daemon_down failed: {e}")
                return
            time.sleep(1.0)
            try:
                _daemon.daemon_up(slot, bin_name, *flags)
            except Exception as e:
                emit(f"[{slot}] daemon_up failed: {e}")
                return
        finally:
            sys.stdout = old_stdout
            sys.stderr = old_stderr
        emit(f"[{_ts()}] restart {slot} end")


def _live_pid(slot: str, recorded_bin: str | None) -> int | None:
    """The slot's pid if it is running and (when a record names the binary)
    still that binary — a pid file left by a crash can point at a reused pid."""
    try:
        pid = int(_daemon.pid_file(slot).read_text().strip())
    except (FileNotFoundError, ValueError):
        return None
    if pid <= 0 or not procutil.pid_exists(pid):
        return None
    if recorded_bin is not None and not _daemon.verify_owner(pid, recorded_bin):
        return None
    return pid


def _resolve_state(slot: str) -> tuple[str, list[str], str] | None:
    """``(bin_name, flags, cwd)`` to restart *slot* with: from the live
    process when there is one, else from its last recorded start. Reports
    and returns None when neither exists."""
    rec = _daemon.recorded_argv(slot)
    pid = _live_pid(slot, rec[0] if rec else None)
    if pid is not None:
        try:
            return _read_proc_state(pid)
        except (procutil.NoSuchProcess, procutil.AccessDenied) as e:
            if rec is None:
                sys.stderr.write(f"[{slot}] cannot inspect pid={pid}: {e}\n")
                return None
    if rec is None:
        sys.stderr.write(
            f"[{slot}] not running and no recorded start at {_daemon.argv_file(slot)}; "
            "start it via the per-daemon helper first\n"
        )
        return None
    bin_name, cwd, flags = rec
    print(f"[{slot}] not running; restarting with the flags recorded at its last start "
          f"({_daemon.argv_file(slot)})")
    return bin_name, flags, cwd


# How long a slot restarting ITSELF waits before the unit restart fires, so the
# caller (usually an agent session inside that slot) can finish its report.
_SELF_RESTART_DELAY_S = 60


def _registered_unit(slot: str) -> str | None:
    """The systemd user unit that owns *slot*, when one is registered (Linux)."""
    if not sys.platform.startswith("linux"):
        return None
    unit = _cgroup.systemd_unit_name(slot)
    try:
        out = subprocess.run(["systemctl", "--user", "show", unit, "-p", "LoadState", "--value"],
                             capture_output=True, text=True, timeout=10)
    except (OSError, subprocess.SubprocessError):
        return None
    return unit if out.returncode == 0 and out.stdout.strip() == "loaded" else None


def _scheduled_task_name(slot: str) -> str:
    """The Task Scheduler task runner-autostart.py registers for *slot* (the
    systemd unit's name without ``.service``)."""
    return f"{_cgroup.UNIT_PREFIX}{slot}"


_POWERSHELL = ["powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command"]


def _ps_quote(s: str) -> str:
    """*s* as a PowerShell single-quoted literal."""
    return "'" + s.replace("'", "''") + "'"


def _registered_task(slot: str) -> str | None:
    """The Task Scheduler task that owns *slot*, when one is registered (Windows)."""
    if os.name != "nt":
        return None
    task = _scheduled_task_name(slot)
    try:
        out = subprocess.run(_POWERSHELL + [f"Get-ScheduledTask -TaskName {_ps_quote(task)} -ErrorAction Stop | Out-Null"],
                             capture_output=True, text=True, timeout=30)
    except (OSError, subprocess.SubprocessError) as e:
        # Said, not swallowed: the slot is then restarted by replaying its
        # argv, which keeps the preset expansion it was started with.
        sys.stderr.write(f"[{slot}] could not ask Task Scheduler for {task} ({e}); "
                         "treating the slot as unregistered\n")
        return None
    return task if out.returncode == 0 else None


# The two ways runner-autostart.py registers a slot. A registered slot is
# started through its registration, whose command re-expands --agents from
# scripts/agent_presets.py; replaying the running argv would start the old
# expansion instead (see _restart_unit).
UNIT = "unit"
TASK = "task"


def registration(slot: str) -> tuple[str, str] | None:
    """``(UNIT, unit)`` or ``(TASK, task)`` when *slot* is registered, else None."""
    unit = _registered_unit(slot)
    if unit is not None:
        return UNIT, unit
    task = _registered_task(slot)
    if task is not None:
        return TASK, task
    return None


def start_registered(kind: str, name: str) -> None:
    """Ask a registered slot's registration to start it; neither form waits
    for the slot to be up (start_registered_and_wait does). The slot must be
    down first: the task's action is ``runner.py up``, which leaves a slot that
    is already up as it is and exits 0, so the old expansion would stay.

    A unit is restarted with --no-block: the caller may sit in that unit's
    cgroup (a detached process started from an agent of that slot), and the
    job, once queued, is the user manager's to finish even when the restart
    stops the caller."""
    if kind == UNIT:
        subprocess.run(["systemctl", "--user", "restart", "--no-block", name], check=True)
    elif kind == TASK:
        subprocess.run(_POWERSHELL + [f"Start-ScheduledTask -TaskName {_ps_quote(name)}"], check=True)
    else:
        raise ValueError(f"unknown registration kind {kind!r}")


def start_registered_and_wait(slot: str, bin_name: str, kind: str, name: str,
                              emit, wait_s: float | None = None) -> bool:
    """start_registered, then wait up to *wait_s* (default _TASK_UP_WAIT_S)
    for *slot* to be up. False when it is not: a task runs only while its user
    is logged on (it is registered without a logon type), so on a host reached
    only over ssh nothing starts. The caller then starts it from its argv."""
    start_registered(kind, name)
    deadline = time.monotonic() + (_TASK_UP_WAIT_S if wait_s is None else wait_s)
    while True:
        if _live_pid(slot, bin_name) is not None:
            emit(f"[{_ts()}] {slot} is up through its {kind} {name}")
            return True
        if time.monotonic() >= deadline:
            emit(f"[{_ts()}] {slot}: {kind} {name} started but the slot is not up after "
                 f"{_TASK_UP_WAIT_S if wait_s is None else wait_s:.0f}s")
            return False
        time.sleep(1.0)


def _refuse_overrides(slot: str, where: str, overrides: list[str], unset: list[str]) -> bool:
    """Report and return True when overrides were given for a registered slot:
    its flags live in its registration, so an override applied to one run
    would be lost at the next login or boot."""
    if not (overrides or unset):
        return False
    sys.stderr.write(
        f"[{slot}] is registered as {where}; its flags come from the registration. "
        "Change them with `scripts/runner-autostart.py register` (same tag, new "
        "flags), then restart.\n")
    return True


# How long the detached child waits for a slot started through its task to
# come up, before it reports that it did not.
_TASK_UP_WAIT_S = 30.0


def _do_task_restart(slot: str, bin_name: str, task: str) -> None:
    """Run inside the detached child: down, then start the task. All output →
    restart log. The child outlives the slot it stops, so this also restarts
    the caller's own slot."""
    log = _daemon.restart_log(slot)
    log.parent.mkdir(parents=True, exist_ok=True)
    with open(log, "a", encoding="utf-8") as fh:

        def emit(msg: str) -> None:
            fh.write(msg + "\n")
            fh.flush()

        emit(f"[{_ts()}] restart {slot} (bin={bin_name}) through task {task} begin")
        old_stdout, old_stderr = sys.stdout, sys.stderr
        sys.stdout = fh
        sys.stderr = fh
        try:
            try:
                _daemon.daemon_down(slot, bin_name, timeout=_down_timeout(bin_name))
            except Exception as e:
                emit(f"[{slot}] daemon_down failed: {e}")
                return
            time.sleep(1.0)
            try:
                up = start_registered_and_wait(slot, bin_name, TASK, task, emit)
            except Exception as e:
                emit(f"[{slot}] Start-ScheduledTask {task} failed: {e}")
                up = False
            if not up:
                _start_from_record(slot, emit)
                return
        finally:
            sys.stdout = old_stdout
            sys.stderr = old_stderr
        emit(f"[{_ts()}] restart {slot} end (up through {task})")


def _start_from_record(slot: str, emit) -> None:
    """Start *slot* with the argv of its last start, when its registration did
    not bring it up: the old preset expansion, but a slot that is up. A fleet
    left down is the worse outcome (as --stop-first rules)."""
    rec = _daemon.recorded_argv(slot)
    if rec is None:
        emit(f"[{slot}] not up, and no recorded start to fall back on; start it by hand")
        return
    bin_name, cwd, flags = rec
    emit(f"[{slot}] starting from its last recorded argv instead (presets NOT re-expanded)")
    try:
        os.chdir(cwd)
    except OSError as e:
        emit(f"[{slot}] chdir({cwd}) failed: {e}")
    try:
        _daemon.daemon_up(slot, bin_name, *flags)
    except Exception as e:
        emit(f"[{slot}] daemon_up failed: {e}")


def _restart_task(slot: str, task: str, overrides: list[str], unset: list[str]) -> int:
    """Restart a slot registered as a scheduled task through that task.

    The task's action is ``runner.py up`` with the flags it was registered
    with, so --agents is expanded again at start, as a unit's ExecStart does.
    Stopping comes first and runs in a detached child, so the caller's own slot
    restarts too.
    """
    if _refuse_overrides(slot, task, overrides, unset):
        return 2
    rec = _daemon.recorded_argv(slot)
    pid = _live_pid(slot, rec[0] if rec else None)
    bin_name = rec[0] if rec else "agent-runner"
    if pid is not None:
        try:
            bin_name = _read_proc_state(pid)[0]
        except (procutil.NoSuchProcess, procutil.AccessDenied):
            pass
    log = _daemon.restart_log(slot)
    child_pid = _spawn_detached_child(
        [sys.executable, os.path.abspath(__file__), _TASK_FLAG, slot, bin_name, task], log)
    print(f"[{slot}] detached restart through task {task} kicked off "
          f"(subshell pid={child_pid}, bin={bin_name}, log={log})")
    print(f"[{slot}] follow with: tail -f {log}")
    return 0


def _runs_inside_unit(unit: str) -> bool:
    """Whether this process is in *unit*'s cgroup: restarting it kills us."""
    return _cgroup.current_cgroup(os.getpid()) == unit


def _restart_unit(slot: str, unit: str, overrides: list[str], unset: list[str]) -> int:
    """Restart a registered slot through its unit, never by replaying argv.

    The unit's ExecStart re-expands --agents from scripts/agent_presets.py when
    it starts; replaying the running argv re-launches the old expansion, so a
    preset change never arrived (fleet-wide, 2026-07-28 and 2026-11-14). For the
    same reason a registered slot's flags live in its unit file: overrides are
    refused rather than applied to one run and lost on the next boot.
    """
    if _refuse_overrides(slot, unit, overrides, unset):
        return 2
    restart = ["systemctl", "--user", "restart", unit]
    if _runs_inside_unit(unit):
        # A direct restart from inside the unit kills this process mid-command.
        # A transient timer belongs to the user manager and outlives the unit.
        subprocess.run(["systemd-run", "--user", f"--on-active={_SELF_RESTART_DELAY_S}",
                        shutil.which("systemctl") or "/usr/bin/systemctl", "--user", "restart", unit],
                       check=True)
        print(f"[{slot}] {unit} is this process's own unit: restart scheduled in "
              f"{_SELF_RESTART_DELAY_S}s (systemd-run timer); this session ends then")
        return 0
    subprocess.run(restart, check=True)
    print(f"[{slot}] restarted {unit}")
    return 0


def _usage_and_exit() -> None:
    sys.stderr.write(
        "usage: restart.py <slot> [override flags...] [--unset NAME ...]   "
        "(e.g. agent-runner, harness-server --operator-psk NEW)\n"
    )
    sys.exit(2)


def main(argv: list[str]) -> int:
    # Detached child mode: argv = [_DETACHED_FLAG, slot, bin_name, cwd, *flags]
    if argv and argv[0] == _DETACHED_FLAG:
        if len(argv) < 4:
            return 2
        slot = argv[1]
        bin_name = argv[2]
        cwd = argv[3]
        flags = list(argv[4:])
        _do_restart(slot, bin_name, flags, cwd)
        return 0
    # Detached child mode for a registered task: argv = [_TASK_FLAG, slot, bin_name, task]
    if argv and argv[0] == _TASK_FLAG:
        if len(argv) != 4:
            return 2
        _do_task_restart(argv[1], argv[2], argv[3])
        return 0

    if not argv:
        _usage_and_exit()
    slot = argv[0]
    overrides = list(argv[1:])
    if overrides and not overrides[0].startswith("--"):
        _usage_and_exit()  # a second positional is a typo, not an override
    try:
        overrides, unset = _split_unset(overrides)
    except ValueError as e:
        sys.stderr.write(f"[{slot}] {e}\n")
        return 2

    reg = registration(slot)
    if reg is not None:
        kind, name = reg
        if kind == UNIT:
            return _restart_unit(slot, name, overrides, unset)
        return _restart_task(slot, name, overrides, unset)

    state = _resolve_state(slot)
    if state is None:
        return 1
    bin_name, flags, cwd = state
    if overrides or unset:
        flags = _merge_flags(flags, overrides, unset)
        if conflicts := _beside_agents_file(flags):
            # agent-runner would refuse the start, after the old one and its
            # tasks were stopped.
            sys.stderr.write(f"[{slot}] {', '.join(conflicts)}: this slot's agents are in its agents file; "
                             "`runner.sh refresh-agents` changes them with no restart. Nothing was restarted\n")
            return 2

    log = _daemon.restart_log(slot)
    log.parent.mkdir(parents=True, exist_ok=True)

    child_argv = [
        sys.executable,
        os.path.abspath(__file__),
        _DETACHED_FLAG,
        slot,
        bin_name,
        cwd,
        *flags,
    ]
    child_pid = _spawn_detached_child(child_argv, log)
    print(
        f"[{slot}] detached restart kicked off "
        f"(subshell pid={child_pid}, bin={bin_name}, log={log})"
    )
    print(f"[{slot}] follow with: tail -f {log}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
