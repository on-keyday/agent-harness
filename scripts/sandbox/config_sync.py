"""Carry chosen keys of a container's config COPY back to the host file.

    config_sync.py --copy ROOT/.claude/settings.json --host ~/.claude/settings.json \
        --state ROOT/sync-0.json --keys model,modelSettings

Under credential injection claude's settings.json is a per-run copy, so that
nothing the container writes there (hooks, above all) reaches the host's
claude. That also discarded what the operator expects to persist: on the host,
`/model` and `/effort` save the new default at once (measured 2026-10-29,
claude 2.1.312: `/model sonnet` changed `model`, `/effort low` changed
`modelSettings`, and nothing else). The reaper runs this every 5 seconds while
the container lives and once after, so those keys reach the host within
seconds, as on the host itself.

Only a key the CONTAINER changed is written: the state file holds what the
copy held when it was made (or last synced), and a key equal to that is left
alone, so a change made on the host meanwhile is not overwritten. The host
file is rewritten atomically with its mode kept.

The copy is the container's to write, and this runs on the host: the name may
hold a symlink to a host file, a FIFO, or any JSON. So the copy is opened
through a descriptor of its directory without following a link at either
name and without blocking, read only if it is a regular file of at most
MAX_COPY_BYTES, and used only if its root is an object; a key's value reaches
the host only in the shape claude itself saves (_SHAPES). Anything else is
logged and left out, and the round ends as one with no change.
"""

import argparse
import errno
import json
import math
import os
from pathlib import Path
import stat
import sys
import tempfile

MISSING = object()

# The host's own settings.json is the copy's starting content, and one with a
# long permissions list is tens of KiB (63 KiB measured 2026-12-22), so the
# bound sits far above that: it is there to bound memory, not to judge content.
MAX_COPY_BYTES = 1 << 20
MAX_STR = 256      # a model name, a settings key, a settings value
MAX_ENTRIES = 64   # keys of modelSettings, and of each model's settings


class Refused(ValueError):
    """The copy, or one key's value, is not something to carry to the host."""


def _load(path):
    try:
        return json.loads(Path(path).read_text())
    except FileNotFoundError:
        return {}


def _open_nofollow(name, flags, dir_fd=None):
    try:
        return os.open(name, flags | os.O_NOFOLLOW | os.O_CLOEXEC, dir_fd=dir_fd)
    except OSError as e:
        # ELOOP is the link itself; ENOTDIR is a link where a directory was
        # asked for. ENOENT stays the caller's: an absent copy is not refused.
        if e.errno in (errno.ELOOP, errno.ENOTDIR):
            raise Refused(f"{name} is a symlink or not a directory") from None
        if e.errno == errno.ENOENT:
            raise
        raise Refused(f"{name}: {e.strerror}") from None


def _no_constant(name):
    # json reads NaN and Infinity and writes them back; a strict parser, the
    # host claude's among them, then rejects the whole host file.
    raise Refused(f"{name} is not JSON")


def _load_copy(path):
    """The copy's JSON object, {} when there is no copy; Refused otherwise.

    JSON that does not parse is json's ValueError, not Refused: the agent may
    be mid-write, and the next round reads the file whole.
    """
    parent, name = os.path.split(os.fspath(path))
    try:
        dfd = _open_nofollow(parent or ".", os.O_RDONLY | os.O_DIRECTORY)
    except FileNotFoundError:
        return {}
    try:
        try:
            # O_NONBLOCK: opening a FIFO for reading otherwise waits for a writer.
            fd = _open_nofollow(name, os.O_RDONLY | os.O_NONBLOCK | os.O_NOCTTY, dir_fd=dfd)
        except FileNotFoundError:
            return {}
    finally:
        os.close(dfd)
    try:
        st = os.fstat(fd)
        if not stat.S_ISREG(st.st_mode):
            raise Refused(f"{name} is not a regular file")
        # The read is bounded too: the file can grow after the fstat.
        data = b""
        while st.st_size <= MAX_COPY_BYTES and len(data) <= MAX_COPY_BYTES:
            chunk = os.read(fd, MAX_COPY_BYTES + 1 - len(data))
            if not chunk:
                break
            data += chunk
    finally:
        os.close(fd)
    if st.st_size > MAX_COPY_BYTES or len(data) > MAX_COPY_BYTES:
        raise Refused(f"{name} is larger than {MAX_COPY_BYTES} bytes")
    try:
        root = json.loads(data.decode("utf-8"), parse_constant=_no_constant)
    except RecursionError:
        raise Refused(f"{name} is nested too deeply") from None
    if not isinstance(root, dict):
        raise Refused(f"{name} is not a JSON object")
    return root


def _short_str(v):
    # Printable: the host prints a model name, and an escape sequence in one
    # would reach the operator's terminal.
    return isinstance(v, str) and len(v) <= MAX_STR and v.isprintable()


def _scalar(v):
    if v is None or isinstance(v, bool):
        return True
    if isinstance(v, int):
        return abs(v) < 1 << 53
    if isinstance(v, float):
        return math.isfinite(v)  # 1e999 parses to inf, which is written as Infinity
    return _short_str(v)


def _flat(v):
    return (isinstance(v, dict) and len(v) <= MAX_ENTRIES
            and all(_short_str(k) and _scalar(x) for k, x in v.items()))


def _model_settings(v):
    # Measured 2026-10-29 (claude 2.1.312): {"<model>": {"effortLevel": "low"}}.
    return (isinstance(v, dict) and len(v) <= MAX_ENTRIES
            and all(_short_str(k) and (_scalar(x) or _flat(x)) for k, x in v.items()))


# What a synced key's value may be. A key --keys names and this does not is
# not carried: a value of unknown shape is not written into the host's config.
_SHAPES = {
    "model": (_short_str, f"a string of at most {MAX_STR} characters"),
    "modelSettings": (_model_settings, "an object of scalars or of objects of scalars"),
}


def _check(key, value):
    ok, want = _SHAPES.get(key, (lambda v: False, "a key this script knows the shape of"))
    if not ok(value):
        raise Refused(f"{key} is not {want}")


def init(copy, state, keys):
    """Record the copy's values of keys as the baseline."""
    data = _load_copy(copy)
    Path(state).write_text(json.dumps({k: data[k] for k in keys if k in data}))


def sync(copy, host, state, keys, log=sys.stderr):
    """Write each key the copy changed since the baseline into host."""
    try:
        cur = _load_copy(copy)
    except Refused as e:
        print(f"config_sync: {copy} not read ({e}); nothing synced", file=log)
        return False
    except ValueError:
        return False  # mid-write by the agent; the next round reads it whole
    base = _load(state)
    changed = []
    for k in keys:
        if cur.get(k, MISSING) == base.get(k, MISSING):
            continue
        try:
            if k in cur:
                _check(k, cur[k])
        except Refused as e:
            print(f"config_sync: {copy}: {e}; not synced", file=log)
            continue
        changed.append(k)
    if not changed:
        return False
    try:
        h = _load(host)
    except ValueError as e:
        print(f"config_sync: {host} unreadable ({e}); not syncing {changed}", file=log)
        return False
    for k in changed:
        if k in cur:
            h[k] = cur[k]
            base[k] = cur[k]
        else:
            h.pop(k, None)
            base.pop(k, None)
    hp = Path(host)
    mode = hp.stat().st_mode & 0o777 if hp.exists() else 0o600
    fd, tmp = tempfile.mkstemp(dir=hp.parent, prefix=hp.name + ".sync.")
    try:
        with os.fdopen(fd, "w") as f:
            json.dump(h, f, indent=2)
            f.write("\n")
        os.chmod(tmp, mode)
        os.replace(tmp, hp)
    except BaseException:
        os.unlink(tmp)
        raise
    Path(state).write_text(json.dumps(base))
    print(f"config_sync: {host}: {', '.join(changed)} from the container", file=log)
    return True


def main(argv=None):
    ap = argparse.ArgumentParser(prog="config_sync.py")
    ap.add_argument("--copy", required=True)
    ap.add_argument("--host", required=True)
    ap.add_argument("--state", required=True)
    ap.add_argument("--keys", required=True)
    ap.add_argument("--init", action="store_true", help="record the baseline and stop")
    a = ap.parse_args(argv)
    keys = [k for k in a.keys.split(",") if k]
    if a.init:
        try:
            init(a.copy, a.state, keys)
        except Refused as e:
            # The wrapper has just made this copy from the host's file.
            print(f"config_sync: {a.copy} cannot be the baseline ({e})", file=sys.stderr)
            return 1
    else:
        sync(a.copy, a.host, a.state, keys)
    return 0


if __name__ == "__main__":
    sys.exit(main())
