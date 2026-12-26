#!/usr/bin/env python3
"""Which files make up an agent's program: the one place that says so.

Everything that carries a host-installed agent somewhere else (a podman container,
a Firecracker guest, a KVM guest) asks here for the files, so what an agent needs
beside its main executable is written once. An agent AGENTS does not name is an
error, not a single file: a new agent's row has to be written before it can be
carried at all.

  agent_binaries.py NAME BINARY    prints `<file>\\t<name>` for each file: put them all
                                   in ONE directory at the destination, under <name>
"""
from __future__ import annotations

import os
import sys
from pathlib import Path
from typing import NamedTuple


class Program(NamedTuple):
    siblings: str = ""              # glob, in the executable's own directory, of what goes along
    required: tuple[str, ...] = ()  # siblings without which the agent is refused


# An agent that is not carried as a host executable has no row: bash is the image's
# or the guest's own, pi is a package directory (A_RO_MOUNTS in agent-in-podman.sh).
AGENTS: dict[str, Program] = {
    "claude": Program(),
    # codex starts its helpers from its own directory. Without codex-code-mode-host
    # `codex --version` still answers and every tool call fails. A glob, so a helper a
    # later release adds goes along; check_codex_release.py fails on a release that
    # ships an executable the glob misses.
    "codex": Program("codex-*", ("codex-code-mode-host",)),
    "agy": Program(),
    "opencode": Program(),
    "kiro": Program(),
    "harness-agent": Program(),
}


class AgentBinaryError(ValueError):
    pass


def program_files(name: str, binary: str | Path) -> list[tuple[Path, str]]:
    """(file, name at the destination), the main executable first. `binary` may be the
    symlink an installer puts on PATH; the files are looked up beside what it names."""
    if name not in AGENTS:
        raise AgentBinaryError(f"{name}: no row in scripts/agent_binaries.py says which files it needs")
    program = AGENTS[name]
    main = Path(binary).resolve()
    if not os.access(main, os.X_OK) or not main.is_file():
        raise AgentBinaryError(f"{name}: no executable at {binary}")
    files = [(main, name)]
    if program.siblings:
        files += [(p.resolve(), p.name) for p in sorted(main.parent.glob(program.siblings))
                  if p != main and p.is_file() and os.access(p, os.X_OK)]
    missing = sorted(set(program.required) - {n for _, n in files})
    if missing:
        raise AgentBinaryError(f"{name}: {', '.join(missing)} is not beside {main}, and {name} "
                               f"cannot work without it; install {name}'s full release")
    return files


def main(argv: list[str]) -> int:
    if len(argv) != 2:
        print("usage: agent_binaries.py NAME BINARY", file=sys.stderr)
        return 2
    try:
        for path, name in program_files(*argv):
            print(f"{path}\t{name}")
    except AgentBinaryError as e:
        print(e, file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
