#!/usr/bin/env python3
"""Keep the harness's files in the user's directories under one name.

    python3 scripts/check_home_dirs.py      (exit 1 and one line per finding)

Everything the harness keeps in the user's cache, state and config directories
lives under a directory named `harness` in each: <cache>/harness,
<state>/harness, ~/.config/harness. Before this check the tree had grown
siblings beside them (harness-sandbox, harness-transcripts, agent-harness on
Windows, running-parallel-workers), each named where it was added.

Four rules over the tracked files (dated records under docs/superpowers/ are
history and are not read):

- a directory named under .cache, .config, .local/state or .local/share is
  `harness` or one of FOREIGN, another program's own directory that the
  harness reads or mounts;
- the roots themselves (os.UserCacheDir, os.UserConfigDir, the XDG_*_HOME
  variables, %LOCALAPPDATA% / %APPDATA%) are resolved only in ROOTS, so a new
  name cannot be joined onto a root somewhere else (tests may set them);
- code does not spell <cache>/harness or <state>/harness as a literal path,
  which skips XDG_CACHE_HOME / XDG_STATE_HOME: it asks the helper instead.
  ~/.config/harness is literal on purpose (harnessdirs.Config says why);
- code does not name a new entry directly under the home (~/x, $HOME/x,
  ${HOME}/x, {HOME}/x, $HOME_DIR/x, Path.home() / "x"): only the three roots
  above and HOME_ROOT, each listed with why. ~/vm and ~/hcheck were made this
  way and the rules above passed them. Go's filepath.Join(home, "x") is not
  read: there `home` is not always the user's (runner/transcript passes an
  agent's own directory), so the form names nothing.

The fourth rule is about the user's home on a machine the harness runs on, and
reads code only: docs also name the user's own directories (~/workspace/<repo>).
A kvm-runner guest's home (GUEST_HOME in scripts/kvm-runner/kvm-runner.py:
~/harness, ~/.run, ~/workspace there) is not the user's: kvm-runner made that
machine and owns it whole, and running slots keep their pid files there, so
moving them would strand the slots of every existing guest. It is spelled
GUEST_HOME, which the rule does not match.
"""
from __future__ import annotations

import os
import re
import subprocess
import sys

# Other programs' own directories, named so the harness can read or mount them.
FOREIGN = {
    "git": "git's own config, ignore and attributes files (runner/hostgit lets a confined git read them)",
    "opencode": "the opencode agent's config, data, cache and state (sandbox mounts)",
    "kiro-cli": "the kiro agent's login database (sandbox mounts)",
    "libvirt": "libvirt's own qemu directory (kvm-runner reads it)",
    "systemd": "systemd's user unit directory (user_unit.py writes the runner and server units there)",
    "go-build": "Go's own build cache, which the sandbox's is kept apart from",
    "brgen-kit": "the brgen server kit, shared with other projects that use brgen (protoregen.sh)",
    "ms-playwright": "Playwright's browser downloads, read as a fallback by scripts/webui_layout_check.mjs when no Chrome is on PATH",
}

# What code may name directly under a home besides the three roots, and why.
# The harness's own files go under the roots (scripts/harness_dirs.sh); every
# entry here is another program's, or a home that is not the user's.
HOME_ROOT = {
    ".ssh": "ssh's own directory: its config and authorized_keys (kvm-runner adds tagged lines to the latter). "
            "A key the harness MAKES is its own file and goes under ~/.config/harness",
    ".claude": "the claude agent's config and transcripts (sandbox mounts, memviewer reads)",
    ".claude.json": "the claude agent's settings file (sandbox mounts)",
    ".codex": "the codex agent's home (sandbox mounts, history window)",
    ".gemini": "the agy agent's home (sandbox mounts)",
    ".pi": "the pi agent's home (sandbox mounts, credential injection)",
    ".kiro": "the kiro agent's home (sandbox mounts; its skill path in runner/settings.go)",
    ".agents": "the user-level skill directory runner/settings.go points kiro at",
    "go": "Go's GOPATH, where scripts/dlv-tui.sh finds dlv",
    ".cargo": "rustup's CARGO_HOME default, which the sandbox's rust toolchain probe reads",
    ".nvm": "nvm's node installs, where the sandbox wrapper looks for the pi package",
    "codex_storage_probe.py": "not the user's home: check_codex_release.py runs the probe under a "
                              "disposable HOME of its own",
}

# Files that may resolve a user directory root, and why each needs to.
ROOTS = {
    "harnessdirs/harnessdirs.go": "the Go side's helper",
    "scripts/harness_dirs.sh": "the shell side's helper",
    "scripts/user_unit.py": "systemd's user unit directory, which is systemd's, not the harness's",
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
# The last three rules read only what runs, and skip whole-line comments there.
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

# `~` after a word character or a backslash is not a home (a~/b, "${v#\~/}");
# `"?`: "$HOME"/x quotes the variable and not the name.
HOME_NAME = re.compile(r"(?:(?<![A-Za-z0-9_\\~])~|\$\{?HOME(?:_DIR)?\}?\"?|(?<![A-Za-z0-9_$])\{HOME\})/"
                       r"([A-Za-z0-9_.-]+)"
                       r"""|Path\.home\(\)\s*(?:/\s*|\.joinpath\(\s*)[fr]?["']([^"']+)["']""")
ROOT_NAMES = (".cache", ".config", ".local")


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
            for m in HOME_NAME.finditer(line):
                # Path.home() / ".local/share/x" names .local; a full stop ends a sentence.
                name = (m.group(1) or m.group(2)).split("/")[0].rstrip(".")
                if name and name not in ROOT_NAMES and name not in HOME_ROOT:
                    found.append(f"{where}: ~/{name}: the harness keeps its files under <cache>/harness, "
                                 "<state>/harness or ~/.config/harness (scripts/harness_dirs.sh); "
                                 "name another program's own entry in HOME_ROOT with why")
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
