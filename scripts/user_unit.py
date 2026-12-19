"""Install and remove a systemd user unit that starts a harness daemon at boot.

Shared by ``runner-autostart.py`` (agent-runner slots) and ``server.py
register`` (harness-server), which differ only in the unit's text. What they
share is what went wrong once: a user manager that does not answer ("Transport
endpoint is not connected") makes systemctl HANG rather than fail, and writing
the unit before finding that out left a unit that was never enabled — so it did
not start at the next boot either, with nothing saying so. Hence: probe first,
bound every call, and judge success by ``is-enabled``, not by what ``enable``
printed.

Pure stdlib (same rationale as ``cgroup_adopt.py``): importable and testable
without ``scripts/.venv``.
"""

from __future__ import annotations

import os
import shlex
import subprocess
import sys
from pathlib import Path


def unit_dir() -> Path:
    base = Path(os.environ.get("XDG_CONFIG_HOME", Path.home() / ".config"))
    d = base / "systemd" / "user"
    d.mkdir(parents=True, exist_ok=True)
    return d


def systemctl_user(*args: str, timeout: float = 30) -> subprocess.CompletedProcess | None:
    """`systemctl --user ...` with a timeout; None when it hung or could not run."""
    try:
        return subprocess.run(["systemctl", "--user", *args], capture_output=True,
                              text=True, timeout=timeout)
    except (OSError, subprocess.SubprocessError):
        return None


def linger_enabled() -> bool:
    """Whether this user's manager runs without a login session (``loginctl
    enable-linger``). Without it the manager starts at the first login and stops
    at the last logout, taking every user unit with it. False when loginctl
    cannot say: it fails for a user with neither a session nor linger."""
    try:
        r = subprocess.run(["loginctl", "show-user", str(os.getuid()), "-p", "Linger", "--value"],
                           capture_output=True, text=True, timeout=10)
    except (OSError, subprocess.SubprocessError, AttributeError):  # AttributeError: no getuid
        return False
    return r.returncode == 0 and r.stdout.strip() == "yes"


LINGER_HOW = "sudo loginctl enable-linger $USER"


def exec_line(argv: list[str]) -> str:
    """*argv* as an ExecStart=/ExecStop= value that systemd runs unchanged.

    Quoting alone does not protect a word: systemd expands ``%`` specifiers and
    ``${VAR}`` inside quotes too (measured: ``'raw%n'`` ran as ``raw<unit
    name>``, ``'a$$b'`` as ``a$b``). Flags can carry a secret
    (``--operator-psk``), so both are escaped.
    """
    return shlex.join(argv).replace("%", "%%").replace("$", "$$")


def registering_path() -> str:
    """This shell's PATH with duplicates dropped (first occurrence kept).

    systemd --user starts with a minimal PATH, so a unit carries the registering
    shell's. Registering from inside an agent session inherits runner-injected
    duplicates; baking them in would re-amplify them for every child.
    """
    seen: set[str] = set()
    return os.pathsep.join(p for p in os.environ.get("PATH", "").split(os.pathsep)
                           if not (p in seen or seen.add(p)))


def install(unit_name: str, body: str, start_now: bool, *, directory: Path, meanwhile: str,
            linger_note: bool = True) -> int:
    """Write *body* as *unit_name* in *directory* and enable it (``--now`` when
    *start_now*). *meanwhile* says how to run the daemon without systemd, for
    the message when the user manager does not answer. The file is 0600: the
    flags in it may carry a secret (``--operator-psk VALUE``). *linger_note*
    False: the caller has dealt with linger itself."""
    probe = systemctl_user("show", "-p", "Version", "--value", timeout=10)
    if probe is None or probe.returncode != 0:
        why = "timed out" if probe is None else (probe.stderr.strip() or f"exit {probe.returncode}")
        sys.stderr.write(
            f"the systemd user manager is not reachable ({why}); nothing was written.\n"
            f"  To run it now without systemd: {meanwhile} (same flags; it does\n"
            "  not survive a reboot). Register once `systemctl --user show` answers.\n")
        return 1
    unit_path = directory / unit_name
    fd = os.open(unit_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        fh.write(body)
    os.chmod(unit_path, 0o600)  # O_CREAT's mode does not apply to a file left from before
    print(f"wrote {unit_path}")

    reload = systemctl_user("daemon-reload")
    if reload is None or reload.returncode != 0:
        sys.stderr.write(f"systemctl --user daemon-reload failed: "
                         f"{'timed out' if reload is None else reload.stderr.strip()}\n")
        return 1
    enable = systemctl_user("enable", *(["--now"] if start_now else []), unit_name, timeout=120)
    if enable is None or enable.returncode != 0:
        sys.stderr.write(f"systemctl --user enable {unit_name} failed: "
                         f"{'timed out' if enable is None else enable.stderr.strip()}\n")
    # What matters at the next boot is the unit file state, whatever enable said.
    state = systemctl_user("is-enabled", unit_name, timeout=10)
    enabled = state.stdout.strip() if state is not None else "unknown (timed out)"
    if enabled != "enabled":
        sys.stderr.write(
            f"{unit_name} is {enabled}, so it will NOT start at the next boot.\n"
            f"  Once the user manager answers: systemctl --user enable --now {unit_name}\n")
        return 1

    print(f"{'registered + started' if start_now else 'registered (not started)'}: {unit_name}")
    if linger_note and not linger_enabled():
        print(
            "note: if this host has no persistent login session "
            "(headless / laptop closed at boot), run\n"
            f"      {LINGER_HOW}\n"
            "      so the user manager starts at boot, not at first login."
        )
    return 0


def remove(unit_name: str, stop_first: bool, *, directory: Path) -> int:
    """Disable *unit_name* (``--now`` when *stop_first*, which runs its
    ExecStop) and delete its file."""
    systemctl_user("disable", *(["--now"] if stop_first else []), unit_name, timeout=120)
    unit_path = directory / unit_name
    try:
        unit_path.unlink()
        print(f"removed {unit_path}")
    except FileNotFoundError:
        pass
    systemctl_user("daemon-reload")
    print(f"{'unregistered + stopped' if stop_first else 'unregistered (left running)'}: {unit_name}")
    return 0
