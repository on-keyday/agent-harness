#!/usr/bin/env python3
"""runner.py — control agent-runner as a detached background process.

Cross-platform port of ``scripts/runner.sh``. State (pid/log files) and
slot naming are interchangeable with the Bash version.

Usage::

    python scripts/runner.py up [--as TAG] [--agents NAME,NAME,...] [--dry-run] [agent-runner flags...]
    python scripts/runner.py down [--as TAG]
    python scripts/runner.py refresh-agents [--as TAG | --agents-file PATH] [--agents NAME,...]
                                            [--agent-args ARGS] [--dry-run]

Without ``--as``, the slot is ``agent-runner`` (single primary instance).
With ``--as TAG``, the slot is ``agent-runner-<TAG>``, letting you run
several concurrent runners on the same host (e.g. pinned to different
roots, or just for extra parallel slots beyond a single process's
``--max-tasks`` cap). Each slot has its own ``bin/.run/<slot>.{pid,log}``;
up / down / restart act on whichever slot ``--as`` selects.

``--agents NAME,NAME,...`` (``up``) is a preset shortcut over the raw
``--agent-bin`` / ``--agent-*-argv`` / ``--agent-profiles`` flags this
script otherwise forwards verbatim. The first name becomes the default
profile. The presets are written, expanded, to the slot's agents file,
``~/.config/harness/agents/<slot>.json`` (``--agents-file PATH`` names
another), and the runner starts with ``--agents-file``; a caller's
``--agent-args`` goes to the default profile there. The runner rereads the file
while it runs. A file that somebody edited is started with as it is. Only names with a
known, authoritative argv shape are supported (see ``scripts/agent_presets.py``
and ``.claude/commands/runner-up.md``); ``--agents all`` alone expands to every
preset this host can launch, and ``--agents all-sandbox`` alone to the sandbox-*
ones among them. An unknown name (e.g. ``gemini``, which
has no built-in preset anywhere in this repo) is a hard error telling you
to pass ``--agent-profiles`` JSON directly instead of guessing. ``--agents``
also refuses to run alongside an explicit ``--agent-bin`` / ``--agent-*-argv``
/ ``--agent-profiles`` flag in the same invocation — pass one or the other,
not both.

``refresh-agents`` brings running slots up to date with no restart: it writes
their agents files again from ``scripts/agent_presets.py`` as it is now, all of
those this checkout wrote or the one named, and prints what changed. With
``--agents`` it gives one slot other agents than it was started with; that
holds across restarts too, until ``--agents`` names something else. Running
tasks keep the agent they started with.

``--dry-run`` prints the flag list, and the agents file ``--agents`` would
write, instead of writing it and spawning the runner; for ``refresh-agents``,
what would change.

Examples::

    python scripts/runner.py up --server-cid ws:127.0.0.1:8539-* --roots "$PWD"
    python scripts/runner.py up --as 2 --server-cid ws:127.0.0.1:8539-* \
        --roots "$PWD" --max-tasks 2
    python scripts/runner.py up --agents claude,codex \
        --server-cid ws:127.0.0.1:8539-* --roots "$PWD"
    python scripts/runner.py up --agents claude,codex --dry-run
    python scripts/runner.py refresh-agents
    python scripts/runner.py refresh-agents --as 2 --agents claude,codex,pi
    python scripts/runner.py down
    python scripts/runner.py down --as 2

State: ``bin/.run/<slot>.{pid,log}``. Build with ``make build`` before
first ``up``.
"""

from __future__ import annotations

import json
import shlex
import sys
from pathlib import Path

import agents_file
from agent_presets import _TRANSCRIPT_HELPER, AgentsPresetError, refuse_profile_flags, split_agent_args
from daemon import RUN_DIR, daemon_down, daemon_up, running_pid

_BIN = "agent-runner"
_DEFAULT_SLOT = "agent-runner"


def _parse_tag(args: list[str]) -> tuple[str, list[str]]:
    """Strip a leading ``--as TAG`` from *args*; return (slot, remaining-args)."""
    tag = ""
    if args and args[0] == "--as":
        if len(args) < 2 or not args[1]:
            sys.stderr.write("usage: runner.py {up|down} --as TAG [...]\n")
            sys.exit(2)
        tag = args[1]
        args = args[2:]
    slot = f"{_DEFAULT_SLOT}-{tag}" if tag else _DEFAULT_SLOT
    return slot, args


def _take(args: list[str], flag: str) -> tuple[str, list[str]]:
    """Extract ``<flag> VALUE`` / ``<flag>=VALUE`` from *args*, wherever
    it appears (unlike ``--as``, which must lead); return
    (value-or-"", remaining-args-with-it-removed)."""
    out: list[str] = []
    value = ""
    i = 0
    while i < len(args):
        a = args[i]
        if a == flag:
            if i + 1 >= len(args):
                sys.stderr.write(f"usage: {flag} requires a value\n")
                sys.exit(2)
            value = args[i + 1]
            i += 2
            continue
        if a.startswith(flag + "="):
            value = a[len(flag) + 1:]
            i += 1
            continue
        out.append(a)
        i += 1
    return value, out


def _usage_and_exit() -> None:
    sys.stderr.write(
        "usage: runner.py {up [--as TAG] [--agents NAME,NAME,...] [--dry-run] "
        "[flags...]|down [--as TAG]|refresh-agents [--as TAG|--agents-file PATH] "
        "[--agents NAME,...] [--agent-args ARGS] [--dry-run]}\n"
    )
    sys.exit(2)


def _with_agents_file(slot: str, agents_csv: str, args: list[str],
                      dry_run: bool) -> tuple[list[str], tuple[Path, dict] | None]:
    """``--agents`` *agents_csv* for *slot*: the runner's flags, and the agents
    file to write before it starts, None to leave the file as it is."""
    given, args = _take(args, "--agents-file")
    refuse_profile_flags(args)
    agent_args, args = split_agent_args(args)
    # Absolute: the daemon starts in the checkout, not in the caller's directory.
    path = Path(given).expanduser().absolute() if given else agents_file.default_path(slot)
    args = ["--agents-file", str(path), "--transcript-helper", _TRANSCRIPT_HELPER, *args]
    if not dry_run and running_pid(slot, _BIN):
        # `up` leaves a running slot alone, and writing its file would not.
        print(f"[{slot}] is up; its agents are not changed (`refresh-agents` does that)")
        return args, None
    doc, note = agents_file.prepare(path, agents_csv, agent_args)
    if note:
        sys.stderr.write(f"runner.py: {note}\n")
    return args, (path, doc) if doc is not None else None


def _running_slots() -> list[tuple[str, Path | None]]:
    """This checkout's running slots, each with the agents file it was started
    with, None for one started from flags, which refresh-agents cannot reach."""
    out = []
    for f in sorted(RUN_DIR.glob("agent-runner*.argv.json")):
        slot = f.name[: -len(".argv.json")]
        try:
            args = json.loads(f.read_text(encoding="utf-8")).get("args", [])
        except (OSError, ValueError):
            continue
        if running_pid(slot, _BIN):
            path, _ = _take(args, "--agents-file")
            out.append((slot, Path(path) if path else None))
    return out


def _refresh_agents(slot: str, args: list[str]) -> int:
    given, args = _take(args, "--agents-file")
    agents_csv, args = _take(args, "--agents")
    agent_args, args = split_agent_args(args)
    dry_run = "--dry-run" in args
    if [a for a in args if a != "--dry-run"] or (slot and given):
        _usage_and_exit()
    running = [] if slot or given else _running_slots()
    if given:
        paths = [Path(given).expanduser().absolute()]
    elif slot:
        paths = [agents_file.default_path(slot)]
    else:
        # A slot's file can be elsewhere (up --agents-file PATH).
        paths = sorted({*agents_file.agents_dir().glob("*.json"), *(p for _, p in running if p)})
        if (agents_csv or agent_args is not None) and len(paths) != 1:
            sys.stderr.write("runner.py: --agents / --agent-args are for one slot: name it with --as TAG or --agents-file PATH "
                             f"({', '.join(str(p) for p in paths) or 'there is no agents file'})\n")
            return 2
    failed = False
    for path in paths:
        named = bool(slot or given)
        try:
            doc = agents_file.load(path)
            if doc is None:
                raise agents_file.AgentsFileError(f"{path} does not exist: `runner.sh up --agents NAME,…` writes it")
            record = agents_file.written_here(doc)
            if record is None:
                raise agents_file.AgentsFileError(f"{path} was edited by hand, or written by something else; not changed")
            if other := agents_file.foreign_checkout(record):
                if not named:
                    print(f"{path}: belongs to the checkout {other}; skipped")
                    continue
                raise agents_file.AgentsFileError(f"{path} belongs to the checkout {other}; run its runner.sh")
            new, note = agents_file.refreshed(path, doc, record, agents_csv or None, agent_args)
            if note:
                print(note)
            changes = agents_file.diff(doc["agents"], new["agents"])
            if new != doc and not dry_run:
                agents_file.write(path, new)
        except (AgentsPresetError, agents_file.AgentsFileError, OSError) as exc:
            sys.stderr.write(f"runner.py: {exc}\n")
            failed = True
            continue
        print(f"{path}: " + ("; ".join(changes) if changes else "no change") + (" (dry run)" if dry_run else ""))
    for s, path in running:
        if path is None:
            print(f"{s}: started from flags; its agents change only with a restart "
                  "(`up --agents`, or its registration's, starts it from a file)")
    if paths and not dry_run and not failed:
        print("a running runner rereads its file within a few seconds; `harness-cli ls` shows its agents, "
              "or agents_file_error=")
    if not paths:
        print(f"no agents file in {agents_file.agents_dir()}")
    return 1 if failed else 0


def main(argv: list[str]) -> int:
    if not argv:
        _usage_and_exit()
    cmd, rest = argv[0], argv[1:]
    tagged = rest[:1] == ["--as"]
    slot, rest = _parse_tag(rest)
    if cmd == "up":
        agents_csv, rest = _take(rest, "--agents")
        dry_run = "--dry-run" in rest
        rest = [a for a in rest if a != "--dry-run"]
        write = None
        if agents_csv:
            try:
                rest, write = _with_agents_file(slot, agents_csv, rest, dry_run)
            except (AgentsPresetError, agents_file.AgentsFileError) as exc:
                sys.stderr.write(f"runner.py: {exc}\n")
                sys.exit(2)
        if dry_run:
            print(" ".join(shlex.quote(a) for a in rest))
            if write:
                print(f"# {write[0]}:\n{agents_file.dumps(write[1])}", end="")
            return 0
        if write:
            agents_file.write(*write)
        try:
            daemon_up(slot, _BIN, *rest)
        except (FileNotFoundError, RuntimeError):
            return 1
        return 0
    if cmd == "refresh-agents":
        return _refresh_agents(slot if tagged else "", rest)
    if cmd == "down":
        try:
            daemon_down(slot, _BIN)
        except RuntimeError:
            return 1
        return 0
    _usage_and_exit()
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
