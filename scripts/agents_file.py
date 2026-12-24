"""The agents files runner.py writes for agent-runner's ``--agents-file``.

One file per slot, ``~/.config/harness/agents/<slot>.json``: the presets that
``--agents`` names, expanded (agent_presets.agents_file_profiles), and under
``generated`` how that was made. The runner rereads the file while it runs, so
writing it again is how a preset change, or another set of agents, reaches a
running slot (docs/superpowers/specs/2026-12-24-runner-agents-reload-design.md).

This is the one writer; runner/agents_file.go is the one reader.
"""

from __future__ import annotations

import contextlib
import hashlib
import json
import os
import shlex
import tempfile
from pathlib import Path

from agent_presets import AgentsPresetError, agents_file_profiles

CHECKOUT = str(Path(__file__).resolve().parent.parent)


class AgentsFileError(ValueError):
    """A file that must not be written, or cannot be read."""


def agents_dir() -> Path:
    return Path.home() / ".config" / "harness" / "agents"


def default_path(slot: str) -> Path:
    return agents_dir() / f"{slot}.json"


def _digest(agents: list) -> str:
    return hashlib.sha256(json.dumps(agents, sort_keys=True, separators=(",", ":")).encode()).hexdigest()


def _source(agents_csv: str, agent_args: str | None) -> dict:
    src = {"agents": agents_csv}
    if agent_args:  # "" says no args, as leaving it out does
        src["agent_args"] = agent_args
    return src


def source_of(record: dict) -> dict:
    """What *record* (a file's "generated") was made from: the --agents value
    and the --agent-args."""
    return _source(record["agents"], record.get("agent_args"))


@contextlib.contextmanager
def _judged_on(path: str):
    """`all` means what the runner can launch, so a preset is looked up on the
    PATH the runner has, not on the caller's."""
    before = os.environ.get("PATH")
    os.environ["PATH"] = path
    try:
        yield
    finally:
        if before is None:
            del os.environ["PATH"]
        else:
            os.environ["PATH"] = before


def build(source: dict, path: str, started_with: dict | None = None) -> dict:
    """The file for *source*, judged on PATH *path*. *started_with* is what the
    slot's own command line names when that is something else (see ``up``)."""
    with _judged_on(path):
        agents = agents_file_profiles(source["agents"], source.get("agent_args"))
    names = [_name(e) for e in agents]
    if twice := sorted({n for n in names if names.count(n) > 1}):
        # agent-runner refuses such a file, now or at the slot's next start.
        raise AgentsFileError(f"--agents {source['agents']} names {', '.join(twice)} twice")
    record = {**source, "path": path, "checkout": CHECKOUT, "sha256": _digest(agents)}
    if started_with is not None and started_with != source:
        record["started_with"] = started_with
    return {"generated": record, "agents": agents}


def dumps(doc: dict) -> str:
    return json.dumps(doc, indent=2) + "\n"


def load(path: Path) -> dict | None:
    """The file's content, None when there is no file."""
    try:
        text = path.read_text(encoding="utf-8")
    except FileNotFoundError:
        return None
    except (OSError, UnicodeDecodeError) as e:
        raise AgentsFileError(f"{path}: {e}") from None
    try:
        doc = json.loads(text)
    except ValueError as e:
        raise AgentsFileError(f"{path}: {e}") from None
    if not isinstance(doc, dict):
        raise AgentsFileError(f"{path}: not a JSON object")
    return doc


def written_here(doc: dict) -> dict | None:
    """*doc*'s record when its agents are still the ones this writer put there,
    else None: a file somebody wrote or edited is theirs."""
    record = doc.get("generated")
    if (isinstance(record, dict) and isinstance(record.get("agents"), str)
            and record.get("sha256") == _digest(doc.get("agents") or [])):
        return record
    return None


def foreign_checkout(record: dict) -> str:
    """The other checkout *record* was written from, "" for this one or for one
    that is gone. Its files name that checkout's scripts and binaries."""
    c = record.get("checkout") or ""
    return c if c != CHECKOUT and os.path.isdir(c) else ""


def write(path: Path, doc: dict) -> None:
    """Replace *path* whole, so the runner never reads half of it. 0600: an
    agent's args can hold what a command line would."""
    target = Path(os.path.realpath(path))  # a linked file stays linked
    target.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    fd, tmp = tempfile.mkstemp(dir=target.parent, prefix=f".{target.name}.", suffix=".tmp")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(dumps(doc))
        os.replace(tmp, target)
    except BaseException:
        os.unlink(tmp)
        raise


def prepare(path: Path, agents_csv: str, agent_args: str | None) -> tuple[dict | None, str]:
    """What ``up --agents`` starts *path*'s slot with: the document to write,
    or None to start with the file as it is; and a line to print, or "".

    The file is kept in two cases, so that a restart (a registered slot runs
    the same `up` at every boot) does not undo a change made since: somebody
    edited it, or `refresh-agents --agents` gave the slot other agents than the
    unchanged command line names."""
    asked = _source(agents_csv, agent_args)
    fresh = build(asked, os.environ.get("PATH", ""))  # first: a bad --agents is an error whatever the file is
    try:
        doc = load(path)
    except AgentsFileError as e:
        return None, f"{e}; left as it is"
    if doc is None:
        return fresh, ""
    # An edited file still names the checkout it was generated for.
    made = doc.get("generated")
    if other := foreign_checkout(made if isinstance(made, dict) else {}):
        raise AgentsFileError(f"{path} belongs to the checkout {other}; pass --agents-file PATH to use another file")
    record = written_here(doc)
    if record is None:
        return None, (f"{path} was edited by hand, or written by something else: starting with it as it is. "
                      "Remove it to have --agents write it again")
    if record.get("started_with") == asked:
        src = source_of(record)
        # Both spelled with their args when either has some: the lists can be the same.
        args = "agent_args" in src or "agent_args" in asked
        return (build(src, os.environ.get("PATH", ""), asked),
                f"{path}: {_spelled(src, args)}, set by refresh-agents, not {_spelled(asked, args)}; "
                f"`refresh-agents --agents-file {shlex.quote(str(path))} {_spelled(asked, args)}` goes back")
    return fresh, ""


def refreshed(path: Path, doc: dict, record: dict, agents_csv: str | None, agent_args: str | None) -> tuple[dict, str]:
    """*doc* made again from its record, with other agents when *agents_csv* is
    given; and a line to print, or ""."""
    old = source_of(record)
    new, note = old, ""
    if agents_csv is not None:
        if agent_args is None and "agent_args" in old:
            # --agent-args are the default agent's.
            if agents_csv.split(",")[0].strip() == old["agents"].split(",")[0].strip():
                agent_args = old["agent_args"]
            else:
                note = f"{path}: dropped --agent-args {old['agent_args']!r}, which were the former default agent's"
        new = _source(agents_csv, agent_args)
    elif agent_args is not None:
        new = _source(old["agents"], agent_args)
    return build(new, record.get("path") or os.environ.get("PATH", ""), record.get("started_with", old)), note


def _spelled(source: dict, args: bool) -> str:
    """*source* as command-line flags."""
    out = ["--agents", source["agents"]] + (["--agent-args", source.get("agent_args", "")] if args else [])
    return shlex.join(out)


def _name(entry: dict) -> str:
    """An agent's name to agent-runner: the default's is its bin's."""
    return entry.get("name") or os.path.basename(entry.get("bin", ""))


def label(agents: list, i: int) -> str:
    """Agent *i* of a file as its reader knows it."""
    e = agents[i]
    return _name(e) + ("" if e.get("name") else " (default)")


def diff(old: list, new: list) -> list[str]:
    """What changed between two "agents" lists, a line each; [] for nothing."""
    before = {label(old, i): old[i] for i in range(len(old))}
    after = {label(new, i): new[i] for i in range(len(new))}
    out = [f"added {n}" for n in after if n not in before]
    out += [f"removed {n}" for n in before if n not in after]
    for n in after:
        if n in before and before[n] != after[n]:
            keys = sorted(k for k in {*before[n], *after[n]} if before[n].get(k) != after[n].get(k))
            out.append(f"changed {n}: {', '.join(keys)}")
    return out


__all__ = ["AgentsFileError", "AgentsPresetError", "agents_dir", "build", "default_path", "diff", "dumps",
           "foreign_checkout", "load", "prepare", "refreshed", "source_of", "write", "written_here"]
