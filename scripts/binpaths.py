"""Where the harness binaries of this checkout are: ``bin/<name>`` (``.exe`` on
Windows).

Standard library only, and importing nothing else from scripts/: kvm-runner.py
ships agent_presets.py (which takes the helper paths from here) to a host with
only the files it names (``ship_files``), so a module this one imported would
have to be shipped too. daemon.py builds its own paths on these.
"""

from __future__ import annotations

import os
from pathlib import Path

BIN_DIR = Path(__file__).resolve().parent.parent / "bin"


def bin_basename(bin_name: str) -> str:
    """Append ``.exe`` on Windows when missing."""
    if os.name == "nt" and not bin_name.lower().endswith(".exe"):
        return f"{bin_name}.exe"
    return bin_name


def bin_path(bin_name: str) -> Path:
    return BIN_DIR / bin_basename(bin_name)
