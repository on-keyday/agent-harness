"""What a process started from inside a harness task (or a claude session)
inherits that must not reach a harness it stands up by itself.

Two families, each with a silent failure:

  1. claude-code's session markers (CLAUDE_CODE_*, CLAUDECODE, AI_AGENT,
     CLAUDE_EFFORT). A claude spawned with CLAUDE_CODE_CHILD_SESSION set treats
     itself as a child session and writes NO local transcript, so `--continue`
     / `--resume` find nothing (proven by a controlled toggle test).
     CLAUDE_CONFIG_DIR is real configuration and is kept.
  2. HARNESS_*: the task's identity for the LIVE server. HARNESS_AUTH_TICKET
     fails against any other server as `BadTicket`, which reads like a PSK
     mistake; HARNESS_SERVER_PUBKEY makes an agent-runner started without
     --server-pubkey pin the live server's key and refuse every other one.

daemon.py drops only family 1 for every daemon it spawns, because restart.py
relaunches the real fleet from inside tasks and the fleet's own HARNESS_*
configuration must survive that. A script that stands up a SEPARATE harness
(dummy-harness, netem-lab, local-harness) drops both from its own process with
scrub_task_env(), and prints UNSET_IN_CONSUMER for the shell that evals its
`env` output — that shell is a different process the scrub cannot reach.

Pure stdlib on purpose: importable above the venv bootstrap and in tests.
"""

from __future__ import annotations

import os
from typing import MutableMapping

CLAUDE_MARKER_PREFIXES = ("CLAUDE_CODE",)
CLAUDE_MARKER_EXACT = frozenset({"CLAUDECODE", "CLAUDE_EFFORT", "AI_AGENT"})

HARNESS_PREFIX = "HARNESS_"

# The names an `env` subcommand unsets in the CONSUMING shell before exporting
# its own. Explicit rather than derived from this process's environment: the
# consumer is a different process, and the point is to clear what a harness
# task (or an operator shell) carries regardless of what this one holds.
# A loaded credential outranks everything, and a full in-task agent env outranks
# the operator secret (connauth.EffectiveClientKind), so any of these left over
# points the client at the live server's principal.
UNSET_IN_CONSUMER = (
    "HARNESS_AUTH_TICKET", "HARNESS_TASK_ID", "HARNESS_RUNNER_ID",
    "HARNESS_SERVER_CID", "HARNESS_SERVER_PUBKEY", "HARNESS_SERVER_PUBKEY_FILE",
    "HARNESS_WS_PATH", "HARNESS_REPO_PATH", "HARNESS_HOSTNAME",
    "HARNESS_OPERATOR_PSK", "HARNESS_OPERATOR_PSK_FILE",
    "HARNESS_CREDENTIAL", "HARNESS_CREDENTIAL_FILE",
)


def is_claude_marker(name: str) -> bool:
    return name in CLAUDE_MARKER_EXACT or name.startswith(CLAUDE_MARKER_PREFIXES)


def is_task_marker(name: str) -> bool:
    """A claude session marker or any HARNESS_* name."""
    return is_claude_marker(name) or name.startswith(HARNESS_PREFIX)


def scrub_task_env(environ: MutableMapping[str, str] | None = None) -> None:
    """Delete every is_task_marker name from *environ* (default os.environ),
    so everything this process starts afterwards inherits a clean one."""
    env = os.environ if environ is None else environ
    for key in [k for k in env if is_task_marker(k)]:
        del env[key]


def unset_line() -> str:
    """The `unset ...` line an `env` subcommand prints first."""
    return "unset " + " ".join(UNSET_IN_CONSUMER)
