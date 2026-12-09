#!/usr/bin/env python3
"""Keep the harness's files in the user's directories under one name.

    python3 scripts/check_home_dirs.py      (exit 1 and one line per finding)

Everything the harness keeps in the user's cache, state and config directories
lives under a directory named `harness` in each: <cache>/harness,
<state>/harness, ~/.config/harness. Before this check the tree had grown
siblings beside them (harness-sandbox, harness-transcripts, agent-harness on
Windows, running-parallel-workers), each named where it was added.

Three rules over the tracked files (dated records under docs/superpowers/ are
history and are not read):

- a directory named under .cache, .config, .local/state or .local/share is
  `harness` or one of FOREIGN, another program's own directory that the
  harness reads or mounts;
- the roots themselves (os.UserCacheDir, os.UserConfigDir, the XDG_*_HOME
  variables, %LOCALAPPDATA% / %APPDATA%) are resolved only in ROOTS, so a new
  name cannot be joined onto a root somewhere else (tests may set them);
- code does not spell <cache>/harness or <state>/harness as a literal path,
  which skips XDG_CACHE_HOME / XDG_STATE_HOME: it asks the helper instead.
  ~/.config/harness is literal on purpose (harnessdirs.Config says why).
"""
from __future__ import annotations

import os
import re
import subprocess
import sys

# Other programs' own directories, named so the harness can read or mount them.
FOREIGN = {
    "opencode": "the opencode agent's config, data, cache and state (sandbox mounts)",
    "kiro-cli": "the kiro agent's login database (sandbox mounts)",
    "libvirt": "libvirt's own qemu directory (kvm-runner reads it)",
    "systemd": "systemd's user unit directory (runner-autostart.py writes a unit there)",
    "go-build": "Go's own build cache, which the sandbox's is kept apart from",
    "brgen-kit": "the brgen server kit, shared with other projects that use brgen (protoregen.sh)",
    "ms-playwright": "Playwright's browser downloads, read as a fallback by scripts/webui_layout_check.mjs when no Chrome is on PATH",
}

# Files that may resolve a user directory root, and why each needs to.
ROOTS = {
    "harnessdirs/harnessdirs.go": "the Go side's helper",
    "scripts/harness_dirs.sh": "the shell side's helper",
    "scripts/runner-autostart.py": "systemd's user unit directory, which is systemd's, not the harness's",
    # A shipped skill's script runs in other repositories with nothing of this
    # one beside it, so it cannot source a helper.
    "runner/agentskills/running-parallel-workers/scripts/parallel_common.py": "a shipped skill (standalone)",
    ".claude/skills/running-parallel-workers/scripts/parallel_common.py": "a shipped skill (standalone)",
    ".agents/skills/running-parallel-workers/scripts/parallel_common.py": "a shipped skill (standalone)",
    "scripts/agent_presets.py": "finds Git for Windows under %LOCALAPPDATA%, which is Git's install, not a harness directory",
}

SKIP_PREFIXES = ("docs/superpowers/", "vtgrid/testdata/")
# This check and its tests spell the shapes they refuse.
SKIP_FILES = ("scripts/check_home_dirs.py", "scripts/test_check_home_dirs.py")
# The last two rules read only what runs, and skip whole-line comments there.
CODE_SUFFIXES = (".go", ".py", ".sh", ".json", ".js", ".mjs", ".ts")
CODE_NAMES = ("Makefile",)
COMMENT = re.compile(r"^\s*(?://|#|/\*|\*)")

_SEP = r"[/\\]"
# `\}?`: ${XDG_STATE_HOME:-~/.local/state}/name closes an expansion before the name.
NAME_SLASH = re.compile(r"(?<![A-Za-z0-9_])\.(cache|config|local" + _SEP + r"(?:state|share))\}?" + _SEP
                        + r"([A-Za-z0-9_.{}<>$-]+)")
NAME_JOIN = re.compile(r"""["']\.(cache|config)["']\s*,\s*["']([^"']+)["']"""
                       r"""|["']\.local["']\s*,\s*["'](state|share)["']\s*,\s*["']([^"']+)["']""")
RESOLVER = re.compile(r"\b(?:os\.UserCacheDir|os\.UserConfigDir|XDG_(?:CACHE|STATE|DATA|CONFIG)_HOME"
                      r"|(?:LOCAL)?APPDATA)\b")
LITERAL_ROOT = re.compile(r"(?<![A-Za-z0-9_])\.(cache|local" + _SEP + r"state)" + _SEP
                          + r"harness(?=[/\\\\\"'`\s)]|$)")


def is_test(path: str) -> bool:
    base = os.path.basename(path)
    return (base.endswith("_test.go") or base.startswith("test_") or base.endswith("_test.py")
            or ".test." in base)


def is_code(path: str) -> bool:
    return path.endswith(CODE_SUFFIXES) or os.path.basename(path) in CODE_NAMES


def violations(path: str, text: str) -> list[str]:
    """Every finding in one file's text, as `path:line: reason`."""
    if path.startswith(SKIP_PREFIXES) or path in SKIP_FILES:
        return []
    found = []
    code = is_code(path) and not is_test(path) and path not in ROOTS
    for number, line in enumerate(text.splitlines(), 1):
        where = f"{path}:{number}"
        names = [(m.group(1), m.group(2)) for m in NAME_SLASH.finditer(line)]
        for m in NAME_JOIN.finditer(line):
            names.append((m.group(1), m.group(2)) if m.group(1) else ("local/" + m.group(3), m.group(4)))
        for parent, name in names:
            # A closing ${...} or a sentence's full stop is not part of it.
            name = name.rstrip("}.")
            if name != "harness" and name not in FOREIGN:
                found.append(f"{where}: .{parent}/{name}: the harness keeps its files under "
                             f".{parent}/harness/ (or name another program's directory in FOREIGN)")
        if code and not COMMENT.match(line):
            for m in RESOLVER.finditer(line):
                found.append(f"{where}: {m.group(0)}: resolve the user's directories through the helper "
                             "(harnessdirs, scripts/harness_dirs.sh), not here")
            for m in LITERAL_ROOT.finditer(line):
                found.append(f"{where}: .{m.group(1)}/harness spelled out skips XDG_CACHE_HOME / "
                             "XDG_STATE_HOME: take the directory from the helper")
    return found


def repo_root() -> str:
    here = os.path.dirname(os.path.abspath(__file__))
    return subprocess.run(["git", "rev-parse", "--show-toplevel"], cwd=here,
                          capture_output=True, text=True, check=True).stdout.strip()


def tree_violations(root: str) -> list[str]:
    listed = subprocess.run(["git", "ls-files", "-z"], cwd=root, capture_output=True, check=True).stdout
    found = []
    for raw in listed.split(b"\0"):
        if not raw:
            continue
        path = raw.decode()
        full = os.path.join(root, path)
        if os.path.islink(full) or not os.path.isfile(full):
            continue
        try:
            with open(full, encoding="utf-8") as handle:
                text = handle.read()
        except UnicodeDecodeError:
            continue
        found += violations(path, text)
    return found


def main() -> int:
    found = tree_violations(repo_root())
    for line in found:
        print(line)
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main())
