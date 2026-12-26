#!/usr/bin/env python3
"""An agent-runner slot inside a KVM guest, so a task can break the kernel.

The guest is an ordinary runner host — the same thing the Windows slot is,
only reached over a local port forward instead of the LAN. It joins the
server by dialling out, so no bridge, no inbound rule and no root: this
host's /dev/kvm is world-rw and libvirt runs in session mode
(``qemu:///session``), with passt providing user-mode networking.

Why a VM and not the podman sandbox (scripts/sandbox/): loading a BPF
program needs CAP_BPF against a *shared* kernel, so a container can only
either refuse the capability or hand over the host's kernel. Neither is a
place to develop eBPF. Here the kernel the agent can wedge is the guest's.

**README.md beside this file is the operator document** — what the guest
does not give you (no fresh kernel per task; a guest panic fails EVERY task
on the slot; no isolation whatsoever inside it), how the two slots are
addressed, how auth is arranged and why the podman kit's reasoning does not
transfer, and how to check each of those claims instead of trusting it.
Read it before relying on this.

Usage:
  kvm-runner.py [--name N] up          [--memory MB] [--vcpus N] [--disk GB]
                                       [--share HOSTDIR[,...]] [--image-url URL]
                                       [--no-agent-sudo]
  kvm-runner.py [--name N] provision   [--auth none|token] [--agent-bin PATH]
  kvm-runner.py [--name N] runner up   [--server-cid CID] [--max-tasks N]
                                       [--slot S] [--no-worktree]
  kvm-runner.py [--name N] runner down [--slot S]
  kvm-runner.py [--name N] status
  kvm-runner.py [--name N] ssh         [--admin] [-- <cmd...>]
  kvm-runner.py [--name N] snapshot    [--tag TAG]
  kvm-runner.py [--name N] revert      [--tag TAG]
  kvm-runner.py [--name N] down | destroy

First bring-up is three commands:

  scripts/kvm-runner/kvm-runner.py up
  scripts/kvm-runner/kvm-runner.py provision
  scripts/kvm-runner/kvm-runner.py runner up

then `harness-cli ls --json` lists the slot under "runners", and a task
reaches it with `session new -d --oneshot --host <name> --agent <profile>
--repo <guest lab path> --prompt '...'`.

A second slot in the same guest — a bash one that runs commands in the lab
directory itself rather than in a per-task worktree — is:

  scripts/kvm-runner/kvm-runner.py --agent bash runner up --no-worktree

Both slots report the SAME hostname, and that is fine: they are told apart
by profile, not by host. A runner's default profile is named after its
--agent-bin basename (cmd/agent-runner/main.go), so these advertise
"claude" and "bash", and `session new --agent bash` narrows the candidates
to one (server/task_handler.go expandCombos; a name no candidate has answers
ProfileUnavailable, not ambiguous). An open naming no profile lists one row
per (runner, profile) combo, so with two slots on one host it comes back
ambiguous and the picker separates them.
"""

from __future__ import annotations

import argparse
import copy
import hashlib
import ipaddress
import json
import os
import pwd
import re
import shlex
import shutil
import struct
import subprocess
import sys
import tarfile
import time
from pathlib import Path

_HERE = Path(__file__).resolve().parent
_SCRIPTS = _HERE.parent
_ROOT = _SCRIPTS.parent
sys.path.insert(0, str(_SCRIPTS))

import agent_binaries  # noqa: E402
import agent_presets  # noqa: E402  (path set above; stdlib-only, no venv needed)

# The shell side's helper for the harness's directories in a home. This script asks
# it (here, and on HOST under --on) rather than resolving XDG_STATE_HOME itself, so
# it and the sandbox wrapper cannot disagree on where <state> is.
HARNESS_DIRS = _SCRIPTS / "harness_dirs.sh"
VM_SUBDIR = "kvm-runner"


def default_vm_dir(env: dict[str, str] | None = None) -> Path:
    """<state>/harness/kvm-runner on this machine, as scripts/harness_dirs.sh resolves it
    under `env` (default: this process's). Without HOME there the passwd entry's home is
    used, as Path.home() did, not the filesystem root."""
    env = dict(os.environ if env is None else env)
    home = env.get("HOME") or pwd.getpwuid(os.getuid()).pw_dir
    try:
        p = subprocess.run(["bash", "-c", '. "$1"; harness_dirs "$2"; printf %s "$harness_state_dir"',
                            "kvm-runner", str(HARNESS_DIRS), home],
                           capture_output=True, text=True, env=env)
        out, why = (p.stdout, p.stderr.strip()) if p.returncode == 0 else ("", p.stderr.strip())
    except OSError as e:
        out, why = "", str(e)
    if not out.startswith("/"):
        print(f"kvm-runner: no state directory from {HARNESS_DIRS}: {why}", file=sys.stderr)
        raise SystemExit(1)
    return Path(out) / VM_SUBDIR


# Where the pristine download, the per-guest disk and the per-guest files live.
# Outside the repo: these are multi-hundred-MB artifacts, not source. A running
# guest's libvirt domain holds its disk's absolute path, so moving this directory
# under an existing guest is a manual step (README.md, "Where the guest's files are").
VM_DIR = default_vm_dir()

# Default image, overridable with --image-url. Note what `latest` means for the
# cache: the file it downloads to is named from the URL, which carries no
# version, so once VM_DIR/<basename> exists nothing ever re-fetches it. The guest
# is then pinned to whenever `up` first ran, silently, while the URL keeps
# claiming to be current. `up` prints the cached file's date for that reason,
# and --refresh-image re-fetches.
DEFAULT_IMAGE_URL = "https://geo.mirror.pkgbuild.com/images/latest/Arch-Linux-x86_64-cloudimg.qcow2"
DEFAULT_OSINFO = "archlinux"

# Guest-side layout. GUEST_USER matches the host user so that a shared
# filesystem, if one is ever added, needs no uid mapping.
GUEST_USER = os.environ.get("USER") or "agent"
GUEST_HOME = f"/home/{GUEST_USER}"
# With `up --no-agent-sudo` the agent's own user holds no sudo; this second
# account does, and only this script reaches it (the key is on the host, and the
# guest holds only the matching public half). The choice is recorded per guest in
# VM_DIR/<name>/admin-user so `provision` and a later `up --share` find it.
GUEST_ADMIN = "hadmin"
ADMIN_MARKER = "admin-user"
GUEST_BIN = f"{GUEST_HOME}/.local/bin"
GUEST_RUN = f"{GUEST_HOME}/.run"
GUEST_TOKEN = f"{GUEST_HOME}/.config/harness/agent-token"

# Packages cloud-init installs. The eBPF set is the point of the guest; the
# rest is what an agent needs to be useful in a checkout. These are PACMAN
# names, so they travel with DEFAULT_IMAGE_URL — a non-Arch --image-url needs
# --packages and a matching --osinfo, or cloud-init installs nothing and the
# guest comes up without a toolchain.
GUEST_PACKAGES = [
    "git", "base-devel", "python", "ripgrep",
    "clang", "llvm", "linux-headers",
    "bpf", "libbpf", "bpftrace",
    "strace", "tcpdump", "iproute2",
]

# Agents whose binary is bridged in from the host, because the guest image has
# no install of them. `bash` is deliberately absent: the image's own
# /usr/bin/bash IS the agent, and rewriting --agent-bin for it would point the
# slot at a path that does not exist in the guest.
BRIDGED_AGENTS = {"claude", "codex", "agy", "opencode"}

# Only claude has a revocable-token mode (scripts/sandbox/README.md). A slot
# whose agent has no entry here never sees the token in its environment — a
# bash slot does not need the credential and should not carry it.
#
# It is NOT the default here, and the podman kit's reasoning does not carry
# over. That kit trades resume away for token auth because the container's HOME
# is ephemeral; a guest's home is a real disk, so `~/.claude` keeps both the
# credentials and the session store across tasks and resume works either way.
# And measured 2026-09-08 in this guest: after one run under
# CLAUDE_CODE_OAUTH_TOKEN, claude had written a full `claudeAiOauth` blob
# *including a refreshToken* plus a trustedDeviceToken into
# ~/.claude/.credentials.json — so token auth does not keep a refresh token out
# of the guest either. Logging in inside the guest is the honest default.
TOKEN_ENV_BY_AGENT = {"claude": "CLAUDE_CODE_OAUTH_TOKEN"}

CONNECT = "qemu:///session"


def agent_names(args) -> list[str]:
    """--agent as a list: one runner carries every named preset as a profile, the
    first being the default, which is how a host runner is started (--agents
    claude,codex,bash). `all` names a set of presets by what is launchable on THIS
    host, which says nothing about a guest, so it is refused."""
    names = [n.strip() for n in args.agent.split(",") if n.strip()]
    if not names:
        die("--agent names no agent")
    if any(n in agent_presets._SET_KEYWORDS for n in names):
        die(f"--agent {args.agent}: a set keyword names what this HOST can launch; "
            f"name the guest's agents (e.g. claude,bash)")
    return names


def slot_label(args) -> str:
    """What a slot is called in its files and messages: --slot, else its agents."""
    return args.slot or "-".join(agent_names(args))


def die(msg: str) -> "NoReturn":  # type: ignore[valid-type]
    print(f"kvm-runner: {msg}", file=sys.stderr)
    raise SystemExit(1)


def run(argv: list[str], *, check: bool = True, capture: bool = False,
        stdin: str | None = None, env: dict[str, str] | None = None) -> subprocess.CompletedProcess:
    return subprocess.run(
        argv, check=check, text=True, input=stdin, env=env,
        stdout=subprocess.PIPE if capture else None,
        stderr=subprocess.STDOUT if capture else None,
    )


def virsh(*args: str, capture: bool = False, check: bool = True) -> subprocess.CompletedProcess:
    # LC_ALL=C because domstate is translated: on a Japanese host it answers
    # 実行中, and every `== "running"` test in here would read it as off.
    return run(["virsh", "-c", CONNECT, *args], capture=capture, check=check,
               env={**os.environ, "LC_ALL": "C"})


def domain_state(name: str) -> str:
    """"running" / "shut off" / "" when the domain is not defined."""
    p = virsh("domstate", name, capture=True, check=False)
    return p.stdout.strip() if p.returncode == 0 else ""


# ---------------------------------------------------------------- ssh plumbing

# The key this script makes for a guest. It is a file of the harness's own, so it lives with the
# harness's other config (the relay keys are beside it), not in ~/.ssh, which is ssh's.
DEFAULT_SSH_KEY = "~/.config/harness/kvm-runner/guest_ed25519"


def ssh_key_path(args) -> Path:
    return Path(args.ssh_key).expanduser()


def ensure_ssh_key(args) -> Path:
    """The guest is reached by key only; make one on first use.

    Kept out of the repo tree deliberately — a key committed next to the
    script that provisions it into every guest is a key with no revocation.
    """
    key = ssh_key_path(args)
    if not key.exists():
        if not key.parent.exists():
            key.parent.mkdir(parents=True, mode=0o700)  # the leaf only: a private key's directory
        run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C",
             f"kvm-runner:{args.name}", "-f", str(key)])
        print(f"generated {key}")
    return key


def admin_user(args) -> str:
    """The guest account this script runs privileged steps as: the agent's own
    user unless the guest was made with --no-agent-sudo."""
    marker = VM_DIR / args.name / ADMIN_MARKER
    if marker.exists():
        return marker.read_text().strip() or GUEST_USER
    return GUEST_USER


def ssh_argv(args, *, tty: bool = False, user: str | None = None) -> list[str]:
    key = ssh_key_path(args)
    argv = ["ssh", "-i", str(key),
            "-o", "StrictHostKeyChecking=no",
            "-o", f"UserKnownHostsFile={VM_DIR / args.name / 'known_hosts'}",
            "-o", "ConnectTimeout=5",
            # A session the guest's own firewall cuts off would otherwise wait for ever.
            "-o", "ServerAliveInterval=2", "-o", "ServerAliveCountMax=2",
            "-p", str(args.port)]
    if getattr(args, "ssh_agent", False):
        # --ssh-agent: `key` is the PUBLIC half; ssh asks the forwarded agent to sign.
        argv += ["-o", "IdentitiesOnly=yes"]
    if tty:
        argv.append("-t")
    argv.append(f"{user or GUEST_USER}@127.0.0.1")
    return argv


def guest_sh(args, script: str, *, capture: bool = False,
             check: bool = True) -> subprocess.CompletedProcess:
    """Run a shell script in the guest, passed on stdin rather than as argv.

    stdin keeps the caller free of the double quoting that an inline
    `ssh host "..."` demands, which is where these scripts go wrong.
    """
    # The guest's output goes straight to our inherited stdout, so anything we
    # printed and have not flushed would appear AFTER it.
    sys.stdout.flush()
    return run([*ssh_argv(args), "bash", "-s"], stdin=script,
               capture=capture, check=check)


def admin_sh(args, script: str, *, capture: bool = False,
             check: bool = True) -> subprocess.CompletedProcess:
    """guest_sh as the account that may sudo. Same user as guest_sh unless the
    guest was made with --no-agent-sudo; the scripts it runs say `sudo` themselves."""
    sys.stdout.flush()
    return run([*ssh_argv(args, user=admin_user(args)), "bash", "-s"], stdin=script,
               capture=capture, check=check)


def scp_to(args, sources: list[Path], dst: str, *, preserve: bool = False) -> None:
    key = ssh_key_path(args)
    argv = ["scp", "-q", "-i", str(key),
            "-o", "StrictHostKeyChecking=no",
            "-o", f"UserKnownHostsFile={VM_DIR / args.name / 'known_hosts'}",
            "-P", str(args.port)]
    if getattr(args, "ssh_agent", False):
        argv += ["-o", "IdentitiesOnly=yes"]
    if preserve:
        argv.append("-p")
    argv += [str(s) for s in sources]
    argv.append(f"{GUEST_USER}@127.0.0.1:{dst}")
    run(argv)


def wait_for_ssh(args, timeout: int = 600, user: str | None = None) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        p = run([*ssh_argv(args, user=user), "true"], check=False, capture=True)
        if p.returncode == 0:
            return
        time.sleep(5)
    die(f"guest did not accept ssh on 127.0.0.1:{args.port} within {timeout}s "
        f"(try: virsh -c {CONNECT} console {args.name})")


# ------------------------------------------------------- remote VM host (--on)

# `--on HOST` runs this script on another machine: it ships what the subcommand
# reads into VM_DIR/.ship there and re-runs the SAME script with `--on` removed, so
# libvirt, the disks and the ssh forward are all on HOST, where they have to be.
# HOST's VM_DIR is HOST's own <state>: every command sent there starts with
# ship_prelude(), which sets $ship from the helper's text, so HOST needs nothing of
# ours beforehand.
SHIP_DIR_SHOWN = f"<state>/harness/{VM_SUBDIR}/.ship"
# Set by the remote shell line so the shipped run knows --ssh-agent was resolved.
SHIPPED_ENV = "KVM_RUNNER_SHIPPED"


def ship_prelude() -> str:
    """Shell text that sets $ship to HOST's ship dir: scripts/harness_dirs.sh (its
    comment lines dropped), then a call to it."""
    helper = "".join(line for line in HARNESS_DIRS.read_text().splitlines(keepends=True)
                     if not line.lstrip().startswith("#"))
    return (helper + 'harness_dirs "$HOME"\n'
            f'ship="$harness_state_dir/{VM_SUBDIR}/.ship"\n')


def on_host(script: str) -> str:
    """A command for HOST: ship_prelude() and `script`, run by sh. HOST's login shell
    parses only `exec sh -c '<one word>'`, so a fish or csh login can run it too."""
    return "exec sh -c " + shlex.quote(ship_prelude() + script)


def ship_probe_command(rels: list[str]) -> str:
    """The remote command that prints what HOST's ship dir holds of `rels` (parse_sums)."""
    return on_host(sums_probe('"$ship"', rels))


def ship_extract_command() -> str:
    """The remote command that unpacks a tar stream on stdin into HOST's ship dir."""
    return on_host('mkdir -p "$ship" && flock "$ship/.lock" tar -xf - -C "$ship"')


def strip_on(argv: list[str]) -> list[str]:
    out, it = [], iter(argv)
    for tok in it:
        if tok == "--":
            out.append(tok)
            out.extend(it)  # what follows is the guest command, not ours
            break
        if tok == "--on":
            next(it, None)
        elif not tok.startswith("--on="):
            out.append(tok)
    return out


def check_on_flags(args) -> None:
    if (getattr(args, "ssh_agent", False) and not getattr(args, "on", "")
            and not os.environ.get(SHIPPED_ENV)):
        die("--ssh-agent only means something with --on (a local run needs no agent forwarding)")


def _bin_dir(args) -> Path:
    return Path(args.bin_dir).expanduser() if args.bin_dir else default_bin_dir()


def _pub_of(args) -> Path:
    return Path(str(ssh_key_path(args)) + ".pub")


def ship_cmd(args) -> str:
    """The command whose files --on ships. `runner update` provisions, and for a
    slot with a sandbox-* profile also sends the sandbox kit again, so it ships
    what `sandbox` does (a superset of provision's). Which agents the slot runs
    is known only in the guest (refresh_launch_in_guest), after shipping."""
    if args.cmd == "runner" and getattr(args, "rcmd", "") == "update":
        return "sandbox"
    return args.cmd


# The scripts every shipped command needs on HOST, in the repo's layout.
# kvm-runner.py imports agent_presets, which imports binpaths; a scripts/ module
# either of them imports must be named here too (test_kvm_runner checks that
# this set imports on its own).
SHIPPED_SCRIPTS = ("scripts/kvm-runner/kvm-runner.py", "scripts/agent_presets.py",
                   "scripts/agent_binaries.py",
                   "scripts/binpaths.py", "scripts/harness_dirs.sh")


def bridged_files(args) -> list[tuple[Path, str]]:
    """(host file, name in the guest) for the program of every bridged agent in --agent,
    helpers included (agent_binaries). --agent-bin names the first agent's binary; the
    others come from PATH."""
    files: list[tuple[Path, str]] = []
    for i, name in enumerate(agent_names(args)):
        if name not in BRIDGED_AGENTS:
            continue
        src = (getattr(args, "agent_bin", "") if i == 0 else "") or shutil.which(name)
        if not src:
            die(f"no {name} binary on PATH" + ("; pass --agent-bin" if i == 0 else ""))
        try:
            files += agent_binaries.program_files(name, src)
        except agent_binaries.AgentBinaryError as e:
            die(str(e))
    return files


def ship_files(args, cmd: str) -> list[tuple[Path, str]]:
    """(local file, path under the ship dir) for everything `cmd` reads on HOST.

    The layout under the ship dir is the repo's own, so the script's `_HERE` /
    `_SCRIPTS` and the sandbox wrapper's `$sandbox_dir/..` resolve unchanged.
    """
    files: list[tuple[Path, str]] = [
        (_ROOT / rel, rel) for rel in SHIPPED_SCRIPTS]
    if cmd in ("provision", "sandbox"):
        bindir = _bin_dir(args)
        names = ["agent-runner", "harness-cli", "harness-stream-adapter", "harness-transcript"]
        if cmd == "sandbox":
            # harness-agent is the loop and, mounted in the container, the tool
            # server: its wrapper looks for it in the kit's bin/.
            names += ["sandbox-connect-proxy", "harness-agent"]
        missing = [str(bindir / n) for n in names if not (bindir / n).exists()]
        if missing:
            die("missing " + ", ".join(missing) + f" — run `make build` in {bindir.parent}")
        files += [(bindir / n, f"bin/{n}") for n in names]
        # Named for the agent, so `shutil.which(name)` finds it on HOST (remote_shell's PATH).
        files += [(p, f"agents/{n}") for p, n in bridged_files(args)]
    if cmd == "sandbox":
        kit = _ROOT / "scripts" / "sandbox"
        for p in sorted(kit.rglob("*")):
            if p.is_dir() or "__pycache__" in p.parts or p.name.startswith("test_"):
                continue
            files.append((p, str(p.relative_to(_ROOT))))
    if cmd == "runner" and getattr(args, "listen", 0):
        files.append((resolve_server_key_file(args), "keys/server-pubkey"))
    if getattr(args, "ssh_agent", False):
        pub = _pub_of(args)
        files.append((pub, f"keys/{pub.name}"))
    return files


def _sha256(path: Path) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def parse_sums(text: str) -> dict[str, str]:
    """What sums_probe printed: `<sha256>  <path>` for a file, and `LINK<TAB>path<TAB>target`
    for a symlink, kept as "link:<target>" (it replaces the sum sha256sum gave for what the
    link points at). Anything else — ssh's own warnings, a missing file — is ignored."""
    sums: dict[str, str] = {}
    for line in (text or "").splitlines():
        m = re.match(r"^([0-9a-f]{64})  (.+)$", line)
        if m:
            sums[m.group(2)] = m.group(1)
            continue
        m = re.match(r"^LINK\t([^\t]+)\t(.*)$", line)
        if m:
            sums[m.group(1)] = "link:" + m.group(2)
    return sums


def sums_probe(dest: str, rels: list[str]) -> str:
    """Shell text that prints, for `rels` under `dest`, what parse_sums reads."""
    q = " ".join(shlex.quote(r) for r in rels)
    return (f"cd {dest} 2>/dev/null || exit 0\n"
            f"sha256sum -- {q} 2>/dev/null\n"
            f"for f in {q}; do if [ -L \"$f\" ]; then "
            f"printf 'LINK\\t%s\\t%s\\n' \"$f\" \"$(readlink \"$f\")\"; fi; done\n")


def plan_transfer(files: list[tuple[Path, str]], remote_sums: dict[str, str]) -> list[tuple[Path, str]]:
    """The files HOST does not already hold: a file whose sha256 differs, a symlink whose
    target text differs, anything absent."""
    todo = []
    for p, rel in files:
        have = remote_sums.get(rel)
        if p.is_symlink():
            if have != "link:" + os.readlink(p):
                todo.append((p, rel))
        elif not p.is_file() or have != _sha256(p):
            todo.append((p, rel))
    return todo


def remote_args(args, argv: list[str]) -> list[str]:
    """argv for the shipped run: `--on` gone, and each path that named something on the
    machine you ran from pointed at where it was shipped."""
    pub_rel = f"keys/{_pub_of(args).name}"
    first_agent = next((n for n in agent_names(args) if n in BRIDGED_AGENTS), "")
    out: list[str] = []
    seen_key = seen_bin = seen_srvkey = False
    it = iter(strip_on(argv))
    for tok in it:
        if tok == "--":
            out.append(tok)
            out.extend(it)
            break
        name, eq, val = tok.partition("=") if tok.startswith("--") else (tok, "", "")
        if name in ("--bin-dir", "--agent-bin", "--ssh-key", "--server-pubkey-file") and not eq:
            val = next(it, "")
        if name == "--bin-dir":
            out += ["--bin-dir", "bin"]
            seen_bin = True
        elif name == "--agent-bin" and first_agent:
            out += ["--agent-bin", f"agents/{first_agent}"]
        elif name == "--ssh-key" and getattr(args, "ssh_agent", False):
            out += ["--ssh-key", pub_rel]
            seen_key = True
        elif name == "--server-pubkey-file":
            out += ["--server-pubkey-file", "keys/server-pubkey"]
            seen_srvkey = True
        elif name in ("--agent-bin", "--ssh-key"):
            out += [name, val]  # nothing shipped for it: the path means HOST's own file
        else:
            out.append(tok)
    if getattr(args, "ssh_agent", False) and not seen_key:
        out = ["--ssh-key", pub_rel, *out]
    if args.cmd == "runner" and getattr(args, "listen", 0) and not seen_srvkey:
        out = [*out, "--server-pubkey-file", "keys/server-pubkey"]  # the env default is HOST's
    if ship_cmd(args) in ("provision", "sandbox") and not seen_bin:  # bin/ was shipped (ship_files)
        # Without it the remote run asks `git worktree list` in the ship dir, and on a HOST
        # whose home sits inside a work tree that finds some other repository's bin/; on one
        # with no git it raises.
        out = ["--bin-dir", "bin", *out]
    return out


def remote_shell(args, argv: list[str]) -> str:
    """The one shell line run on HOST. A line, not an argv, because it has to `cd` into
    the ship dir and put the shipped agent binaries on PATH ($PWD is HOST's)."""
    words = ["python3", "scripts/kvm-runner/kvm-runner.py", *remote_args(args, argv)]
    return on_host(f'cd "$ship" && exec env {SHIPPED_ENV}=1 PATH="$PWD/agents:$PATH" '
                   + shlex.join(words))


def on_ssh_argv(args, cmd: str) -> list[str]:
    argv = ["ssh"]
    if getattr(args, "ssh_agent", False):
        argv.append("-A")
    if cmd == "ssh":
        argv.append("-t")
    argv.append(args.on)
    return argv


def remote_sums(host: str, rels: list[str]) -> dict[str, str]:
    p = run(["ssh", host, ship_probe_command(rels)], capture=True, check=False)
    return parse_sums(p.stdout)


def send_files(host: str, todo: list[tuple[Path, str]]) -> None:
    """One tar stream over one ssh connection, extracted under a lock so two runs do
    not interleave. tar unlinks before it writes, so replacing a binary a running
    process holds open is not ETXTBSY."""
    sys.stdout.flush()
    proc = subprocess.Popen(["ssh", host, ship_extract_command()], stdin=subprocess.PIPE)
    with tarfile.open(fileobj=proc.stdin, mode="w|") as tf:
        for p, rel in todo:
            tf.add(str(p), arcname=rel, recursive=False)
    proc.stdin.close()
    if proc.wait() != 0:
        die(f"could not ship files to {host}:{SHIP_DIR_SHOWN}")


def cmd_on(args, argv: list[str]) -> int:
    if args.ssh_agent:
        key = ensure_ssh_key(args)  # made HERE if absent: the private half never leaves
        blob = _pub_of(args).read_text().split()[1]
        if blob not in (run(["ssh-add", "-L"], capture=True, check=False).stdout or ""):
            die(f"{key} is not loaded in your ssh-agent: ssh-add {key}")
    files = ship_files(args, ship_cmd(args))
    todo = plan_transfer(files, remote_sums(args.on, [rel for _, rel in files]))
    if todo:
        send_files(args.on, todo)
    print(f"shipped {len(todo)} of {len(files)} file(s) to {args.on}:{SHIP_DIR_SHOWN}", flush=True)
    return subprocess.run([*on_ssh_argv(args, args.cmd), remote_shell(args, argv)]).returncode


# ------------------------------------------------------------------- sandbox

# `sandbox` makes a guest able to run the podman sandbox (scripts/sandbox/): the
# packages, the kit, the image and the agent binary the wrapper bind-mounts. It
# creates no agent login and copies none; an agent in the sandbox gets its
# credential some other way (docs/superpowers/specs/2026-12-17-kvm-runner-remote-sandbox-design.md, 8).
GUEST_KIT = f"{GUEST_HOME}/harness"
SANDBOX_IMAGE = "harness-agent-sandbox:latest"
ELF_MACHINE = {0x3E: "x86_64", 0xB7: "aarch64"}


def _is_elf(path: Path) -> bool:
    with open(path, "rb") as f:
        return f.read(4) == b"\x7fELF"


def elf_machine(path: Path) -> str:
    """The machine type (`uname -m` spelling) in an ELF header, read from its first 20
    bytes: the binaries shipped here run on the guest, so they have to match it."""
    with open(path, "rb") as f:
        head = f.read(20)
    if len(head) < 20 or head[:4] != b"\x7fELF":
        die(f"{path} is not an ELF binary")
    (m,) = struct.unpack_from("<H" if head[5] == 1 else ">H", head, 18)
    return ELF_MACHINE.get(m, f"machine-{m:#x}")


def _kvmr(text: str, key: str) -> str:
    """`KVMR|KEY=value` from a guest's output, whose other lines (ssh's own warnings)
    are ignored."""
    for line in (text or "").splitlines():
        if line.startswith(f"KVMR|{key}="):
            return line.split("=", 1)[1].strip()
    return ""


_SANDBOX_PROBE = ('echo "KVMR|ARCH=$(uname -m)"\n'
                  'echo "KVMR|PACMAN=$(command -v pacman >/dev/null && echo yes || echo no)"\n')


def sandbox_precheck(args, binaries: list[Path]) -> None:
    """Refuse, before the guest is touched, a guest the shipped binaries cannot run on
    or that this script cannot install packages in. No cross-build, and `pacman` only
    (the script's default image): both are refusals with a reason, not silent failures."""
    p = guest_sh(args, _SANDBOX_PROBE, capture=True, check=False)
    arch, pacman = _kvmr(p.stdout, "ARCH"), _kvmr(p.stdout, "PACMAN")
    if not arch:
        die("could not read the guest's machine type over ssh")
    for b in binaries:
        if b.is_file() and _is_elf(b) and elf_machine(b) != arch:
            die(f"{b} is {elf_machine(b)} and the guest is {arch}; build for the guest "
                f"(there is no cross-build here)")
    if pacman != "yes":
        die("the guest has no pacman; `sandbox` installs packages with pacman only "
            "(the default image's package manager)")


def sandbox_install_script() -> str:
    """Admin script: podman and catatonit, and a subordinate id range for the agent's
    user (rootless podman cannot map ids without one)."""
    return f"""set -e
if pacman -Q podman catatonit >/dev/null 2>&1; then
  echo "install: skipped (podman and catatonit are already installed)"
else
  sudo pacman -S --needed --noconfirm podman catatonit
  echo "install: done (podman, catatonit)"
fi
for f in /etc/subuid /etc/subgid; do
  grep -q '^{GUEST_USER}:' "$f" || {{
    sudo usermod --add-subuids 100000-165535 --add-subgids 100000-165535 {GUEST_USER}
    echo "install: gave {GUEST_USER} a subordinate id range"
    break
  }}
done
"""


def sandbox_build_script() -> str:
    """Agent-user script: build the image from the shipped kit and the prebuilt proxy
    (the guest has no Go toolchain), unless it was built from the same files."""
    return f"""set -e
cd {GUEST_KIT}
chmod +x bin/* scripts/sandbox/*.sh
if ! HARNESS_SANDBOX_PROXY_BIN="$PWD/bin/sandbox-connect-proxy" HARNESS_SANDBOX_IMAGE={SANDBOX_IMAGE} \\
     scripts/sandbox/build.sh --if-changed < /dev/null > /tmp/sandbox-build.log 2>&1; then
  tail -20 /tmp/sandbox-build.log
  echo "build: FAILED"
  exit 1
fi
tail -1 /tmp/sandbox-build.log
"""


def sandbox_smoke_script() -> str:
    """Agent-user script: a bash task in the sandbox must run as a non-root user, write
    its worktree, and be refused a public name (the allow-list is empty by default).

    The wrapper gets `< /dev/null`: guest_sh feeds this script to `bash -s` on stdin, and a
    child that reads stdin eats the rest of it, so the checks below would never run and the
    step would exit 0 having verified nothing (seen live)."""
    return f"""set -u
d=$(mktemp -d); trap 'rm -rf "$d"' EXIT; cd "$d"
git init -q && git -c user.email=smoke@example.invalid -c user.name=smoke commit -q --allow-empty -m init
out=$({GUEST_KIT}/scripts/sandbox/bash-in-podman.sh --omit-harness-cli -c 'id -u; touch smoke-file && echo wrote; curl -sS -m5 -o /dev/null -w "net=%{{http_code}}\\n" https://example.com 2>&1 | tail -1' < /dev/null 2>&1)
echo "$out" | sed 's/^/  smoke: /'
uid=$(echo "$out" | grep -E '^[0-9]+$' | head -1)
ok=1
[ -n "$uid" ] && [ "$uid" != 0 ] || {{ echo "smoke: FAILED - the task did not run as a non-root user"; ok=0; }}
echo "$out" | grep -qx wrote || {{ echo "smoke: FAILED - the task could not write its worktree"; ok=0; }}
echo "$out" | grep -q 'net=000' || {{ echo "smoke: FAILED - a public name was reachable (the allow-list should be empty)"; ok=0; }}
[ "$ok" = 1 ] && echo "smoke: passed" || exit 1
"""


def guest_sums(args, dest: str, rels: list[str]) -> dict[str, str]:
    """What is already under `dest` in the guest, by path relative to it (see parse_sums)."""
    p = guest_sh(args, sums_probe(dest, rels), capture=True, check=False)
    return parse_sums(p.stdout)


def guest_tar(args, dest: str, todo: list[tuple[Path, str]]) -> None:
    """Send files into `dest` in the guest as one tar stream, symlinks kept as links
    (the wrapper picks its agent from the name it was invoked by)."""
    sys.stdout.flush()
    proc = subprocess.Popen([*ssh_argv(args), f"mkdir -p {dest} && tar -xf - -C {dest}"],
                            stdin=subprocess.PIPE)
    with tarfile.open(fileobj=proc.stdin, mode="w|") as tf:
        for p, rel in todo:
            tf.add(str(p), arcname=rel, recursive=False)
    proc.stdin.close()
    if proc.wait() != 0:
        die(f"could not send files to {args.name}:{dest}")


def _sync(args, label: str, dest: str, files: list[tuple[Path, str]]) -> None:
    todo = plan_transfer(files, guest_sums(args, dest, [rel for _, rel in files]))
    if todo:
        guest_tar(args, dest, todo)
        print(f"{label}: sent {len(todo)} of {len(files)} file(s) to {dest}")
    else:
        print(f"{label}: skipped (all {len(files)} file(s) are already in {dest})")


def sandbox_kit(files: list[tuple[Path, str]]) -> list[tuple[Path, str]]:
    """What of ship_files(args, "sandbox") goes to GUEST_KIT: the binaries, the
    sandbox scripts (the wrappers, and the exec entry the slot's profiles name),
    and the scripts they read. `sandbox` sends it, and `runner update` sends it
    again to a slot with a sandbox-* profile, so the kit is never older than the
    launch that names it."""
    return [(p, rel) for p, rel in files
            if rel.startswith(("bin/", "scripts/sandbox/"))
            or rel in SHIPPED_SCRIPTS and rel != "scripts/kvm-runner/kvm-runner.py"]


def cmd_sandbox(args) -> int:
    if domain_state(args.name) != "running":
        die(f"domain {args.name} is not running (try `up`)")
    files = ship_files(args, "sandbox")
    kit = sandbox_kit(files)
    agents = [(p, rel.split("/", 1)[1]) for p, rel in files if rel.startswith("agents/")]
    sandbox_precheck(args, [p for p, rel in files if rel.startswith(("bin/", "agents/"))])

    if admin_sh(args, sandbox_install_script(), check=False).returncode != 0:
        die("installing podman in the guest failed")
    _sync(args, "kit", GUEST_KIT, kit)
    if agents:
        _sync(args, "agent", GUEST_BIN, agents)
    else:
        print("agent: skipped (no bridged agent named: nothing to copy; no login is created)")
    if guest_sh(args, sandbox_build_script(), check=False).returncode != 0:
        die("building the sandbox image in the guest failed")
    if guest_sh(args, sandbox_smoke_script(), check=False).returncode != 0:
        die("the sandbox smoke run failed")
    return 0


# ------------------------------------------------------------ LAN isolation

# What a guest on the host's network (passt shares the host's own address) must
# not open NEW connections to: the host's LAN and every other private or shared
# range, a VPN's peers included. Replies to connections that came in stay open.
PRIVATE_V4 = ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",  # local-identifier-ok: the RFC 1918 ranges
              "100.64.0.0/10", "169.254.0.0/16"]
PRIVATE_V6 = ["fc00::/7", "fe80::/10"]
_PRIVATE_NETS = [ipaddress.ip_network(n) for n in PRIVATE_V4 + PRIVATE_V6]


def parse_lan_allow(value: str) -> list[str]:
    """--lan-allow as normalised networks; anything that is not an address or a
    CIDR is refused, because these strings are written into nftables rules."""
    out = []
    for raw in value.split(","):
        item = raw.strip()
        if not item:
            continue
        # A whitelist first: ipaddress accepts any text after a % as an IPv6 scope id and
        # str() keeps it, which would carry a second nft statement into the rules.
        try:
            if not re.fullmatch(r"[0-9A-Fa-f:.]+(/[0-9]{1,3})?", item):
                raise ValueError(item)
            out.append(str(ipaddress.ip_network(item, strict=False)))
        except ValueError:
            die(f"--lan-allow {item!r} is not an address or a CIDR")
    return out


def block_lan_allow(args) -> list[str]:
    allow = parse_lan_allow(getattr(args, "lan_allow", "") or "")
    if allow and not getattr(args, "block_lan", False):
        die("--lan-allow only means something with --block-lan")
    return allow


def _address(text: str):
    """An ip_address from a resolver or gateway string (a %zone is dropped), or None."""
    try:
        return ipaddress.ip_address(text.split("%", 1)[0])
    except ValueError:
        return None


def lan_block_ruleset(gateway: str, resolvers: list[str], allow: list[str]) -> str:
    """The guest's /etc/nftables.conf: an output hook that drops new connections into
    PRIVATE_V4/PRIVATE_V6, after the few things the guest still needs.

    Replaces its own table, not the whole ruleset, so it is safe to load again and
    does not take away rules something else installed.
    """
    gw = _address(gateway)
    if gw is None or gw.version != 4:
        die(f"the guest's default gateway {gateway!r} is not an IPv4 address")
    rows = ["oif lo accept",
            "ct state established,related accept",
            # The lease renewal; the address is read from the running guest.
            f"ip daddr {gw} udp dport 67 accept"]
    seen: set[str] = set()
    for r in resolvers:
        a = _address(r)
        # Only a resolver inside a dropped range needs a rule: a public one is
        # reached anyway, and a loopback stub never leaves the guest.
        if a is None or str(a) in seen or not (a == gw or any(
                a in n for n in _PRIVATE_NETS if n.version == a.version)):
            continue
        seen.add(str(a))
        fam = "ip" if a.version == 4 else "ip6"
        rows += [f"{fam} daddr {a} udp dport 53 accept",
                 f"{fam} daddr {a} tcp dport 53 accept"]
    for item in allow:
        net = ipaddress.ip_network(item, strict=False)
        rows.append(f"{'ip' if net.version == 4 else 'ip6'} daddr {net} accept")
    # passt can map the gateway's address to the HOST's own loopback; a public gateway
    # is outside the ranges below, so it is dropped by name once the guest has what it
    # needs from it (a private one is dropped again by its range, harmlessly).
    rows.append(f"ip daddr {gw} drop")
    rows.append(f"ip daddr {{ {', '.join(PRIVATE_V4)} }} counter drop")
    rows.append(f"ip6 daddr {{ {', '.join(PRIVATE_V6)} }} counter drop")
    body = "".join(f"    {r}\n" for r in rows)
    return ("#!/usr/sbin/nft -f\n"
            "# Written by kvm-runner.py up --block-lan.\n"
            "table inet lanblock\n"
            "delete table inet lanblock\n"
            "table inet lanblock {\n"
            "  chain out {\n"
            "    type filter hook output priority 0; policy accept;\n"
            f"{body}"
            "  }\n"
            "}\n")


# Run as the admin account. `KVMR|` marks our lines: ssh's own warnings share the
# stream. The resolvers are what resolvectl reports plus /etc/resolv.conf.
_LAN_PROBE = r"""
sudo -n true 2>/dev/null || { echo "KVMR|NOSUDO"; exit 3; }
echo "KVMR|GW=$(ip -4 route show default | awk '{print $3; exit}')"
dns=$( { resolvectl dns 2>/dev/null | sed 's/^[^:]*: *//'; awk '$1=="nameserver"{print $2}' /etc/resolv.conf; } \
       | tr ' ' '\n' | sed '/^$/d' | sort -u | tr '\n' ' ')
echo "KVMR|DNS=$dns"
"""


def apply_block_lan(args) -> None:
    """Write the rules into the guest and enable the distribution's nftables service.

    Needs an account that can sudo (the admin account under --no-agent-sudo, else the
    agent's own user). With none it stops with a non-zero exit: reporting success for
    a guest that was left open is the failure this exists to prevent.
    """
    allow = block_lan_allow(args)
    p = admin_sh(args, _LAN_PROBE, capture=True, check=False)
    out = p.stdout or ""
    if p.returncode != 0 or "KVMR|NOSUDO" in out:
        die("--block-lan needs an account in the guest that can sudo and none answered; "
            "the guest is NOT isolated")
    gw = dns = ""
    for line in out.splitlines():
        if line.startswith("KVMR|GW="):
            gw = line.split("=", 1)[1].strip()
        elif line.startswith("KVMR|DNS="):
            dns = line.split("=", 1)[1]
    rules = lan_block_ruleset(gw, dns.split(), allow)
    tag = hashlib.sha256(rules.encode()).hexdigest()[:12]
    marker = f"/run/kvmr-lanblock-{tag}"
    # The rules are installed here but LOADED by a timer 3 s later, after this ssh
    # session has ended. Loading them inside it cuts it off (it began before
    # connection tracking did, so its replies read as new connections to a private
    # range) and the command hangs until ssh gives up. A fresh connection checks, and
    # what it checks is a marker THIS run's unit leaves after loading: a table left by an
    # earlier run says nothing about whether these rules arrived. The file is staged under
    # /etc, not /tmp: the agent's own user, whom this guards against, can write /tmp and
    # could swap the content between the syntax check and the install. The unit runs
    # `nft -f` (which replaces only our table) rather than restarting the service, whose
    # ExecStop flushes the whole ruleset.
    p = admin_sh(args, f"""set -e
command -v nft >/dev/null || sudo pacman -S --needed --noconfirm nftables < /dev/null
sudo tee /etc/nftables.conf.new >/dev/null <<'KVMR_RULES'
{rules}KVMR_RULES
sudo nft -c -f /etc/nftables.conf.new
sudo cp -n /etc/nftables.conf /etc/nftables.conf.orig 2>/dev/null || true
sudo mv -f /etc/nftables.conf.new /etc/nftables.conf
sudo systemctl enable nftables
sudo systemctl stop kvmr-lanblock.timer kvmr-lanblock.service 2>/dev/null || true
sudo systemctl reset-failed kvmr-lanblock.service 2>/dev/null || true
sudo rm -f /run/kvmr-lanblock-*
sudo systemd-run --quiet --unit kvmr-lanblock --on-active=3s --timer-property=AccuracySec=100ms /bin/sh -c 'nft -f /etc/nftables.conf && touch {marker}'
echo "lan block: rules installed; they load in 3 s, after this session ends"
""", check=False)
    if p.returncode != 0:
        die("installing the --block-lan rules in the guest failed; the guest is NOT isolated")
    for _ in range(30):
        time.sleep(2)
        p = admin_sh(args, f'[ -e {marker} ] && sudo nft list table inet lanblock >/dev/null 2>&1 '
                           f'&& echo "KVMR|LOADED"', capture=True, check=False)
        if "KVMR|LOADED" in (p.stdout or ""):
            print("lan block on: new connections to private ranges are dropped")
            return
    die("the rules were installed but did not load; the guest may be OPEN "
        "(see: systemctl status nftables kvmr-lanblock in the guest)")


# ------------------------------------------------------------------------- up

_TZ_NAME = re.compile(r"^[A-Za-z0-9_+\-]+(/[A-Za-z0-9_+\-]+)*$")


def host_timezone() -> str:
    """The host's time zone name (an Olson name such as Continent/City), or "" when
    it cannot be read. The guest image is UTC, so without this a guest on a
    non-UTC host shows every file time and `date` nine hours (or whatever the
    offset is) from the host's."""
    p = run(["timedatectl", "show", "-p", "Timezone", "--value"], capture=True, check=False)
    name = p.stdout.strip() if p.returncode == 0 else ""
    if not name:
        try:
            link = os.readlink("/etc/localtime")
            name = link.split("zoneinfo/", 1)[1] if "zoneinfo/" in link else ""
        except OSError:
            name = ""
    return name if _TZ_NAME.match(name) else ""


def guest_timezone(args) -> str:
    """--timezone, else the host's. A name that is not an Olson name is refused,
    because it is written into the guest's cloud-config."""
    tz = getattr(args, "timezone", "") or host_timezone()
    if tz and not _TZ_NAME.match(tz):
        die(f"--timezone {tz!r} is not a time zone name (e.g. UTC, Continent/City)")
    return tz


def cloud_init_users(args, pubkey: str) -> str:
    """The `users:` entries. By default the agent's user may sudo without a
    password (eBPF work needs root). With --no-agent-sudo it may not, and a second
    account, GUEST_ADMIN, may: the script's privileged steps (waiting on
    cloud-init, the fstab entry for a share) run as that account, whose private
    key never enters the guest."""
    agent = f"""  - name: {GUEST_USER}
    uid: 1000
    shell: /bin/bash
    ssh_authorized_keys:
      - {pubkey}"""
    sudo_line = '    sudo: ["ALL=(ALL) NOPASSWD:ALL"]'
    if not getattr(args, "no_agent_sudo", False):
        return agent.replace("    shell:", f"    groups: [wheel]\n{sudo_line}\n    shell:")
    return agent + f"""
  - name: {GUEST_ADMIN}
    groups: [wheel]
{sudo_line}
    shell: /bin/bash
    ssh_authorized_keys:
      - {pubkey}"""


def cloud_init_user_data(args, pubkey: str) -> str:
    names = list(args.packages.split(",") if args.packages else GUEST_PACKAGES)
    if getattr(args, "block_lan", False):
        names.append("nftables")  # the rules are written after first boot (apply_block_lan)
    packages = "\n".join(f"  - {p.strip()}" for p in names if p.strip())
    return f"""#cloud-config
hostname: {args.name}
fqdn: {args.name}
{f"timezone: {guest_timezone(args)}" + chr(10) if guest_timezone(args) else ""}users:
{cloud_init_users(args, pubkey)}
ssh_pwauth: false
disable_root: true
package_update: true
packages:
{packages}
growpart:
  mode: auto
  devices: ['/']
resize_rootfs: true
runcmd:
  - [ bash, -lc, 'install -d -o {GUEST_USER} -g {GUEST_USER} {GUEST_HOME}/workspace' ]
"""


def keepid_idmap(indent: str) -> str:
    """A <idmap> that maps the guest's own uid/gid to the host user's.

    Without one, libvirt writes its own for a rootless virtiofsd: guest ROOT
    becomes the host user and guest 1000 lands in the subuid range. The agent
    then cannot write the share at all (host files read as root-owned inside
    the guest, and git adds "dubious ownership" on top) — measured, not
    guessed. This is the keep-id equivalent: the one uid the agent runs as maps
    through unchanged, everything else goes to subuids.
    """
    uid, gid = os.getuid(), os.getgid()
    user = GUEST_USER

    def sub(path: str) -> tuple[int, int]:
        for line in Path(path).read_text().splitlines():
            f = line.split(":")
            if len(f) == 3 and f[0] == user:
                return int(f[1]), int(f[2])
        die(f"no {user} entry in {path}; --share needs a subordinate id range")

    su, sun = sub("/etc/subuid")
    sg, sgn = sub("/etc/subgid")
    if sun < 65535 or sgn < 65535:
        die(f"{user}'s subordinate id range is too small for --share "
            f"({sun}/{sgn}, need >= 65535)")

    rows = []
    for kind, own, base in (("uid", uid, su), ("gid", gid, sg)):
        if own > 0:
            rows.append(f"<{kind} start='0' target='{base}' count='{own}'/>")
        rows.append(f"<{kind} start='{own}' target='{own}' count='1'/>")
        rows.append(f"<{kind} start='{own + 1}' target='{base + own}' "
                    f"count='{65536 - own - 1}'/>")
    body = "".join(f"{indent}  {r}\n" for r in rows)
    return f"{indent}<idmap>\n{body}{indent}</idmap>\n"


# A virtiofs tag is at most 36 bytes (qemu: "tag property must be 36 bytes or
# less"). The tag used to BE the share's absolute path, which a repo nested two
# directories below the home overruns; such a path now gets a short hashed tag
# and the guest mounts the tag at the path, so the guest path is unchanged. A
# path that fits keeps itself as its tag, which is what guests made before this
# carry in their domain XML.
VIRTIOFS_TAG_MAX = 36


def share_tag(src: "Path | str") -> str:
    s = str(src)
    if len(s.encode()) <= VIRTIOFS_TAG_MAX:
        return s
    return "hs-" + hashlib.sha1(s.encode()).hexdigest()[:16]


def missing_shares(args, wanted: list[Path]) -> list[Path]:
    """Which of `wanted` the domain does not carry yet.

    Separate from applying them so the live-task guard runs BEFORE anything is
    defined: attaching first left the config changed and the guest un-bounced,
    i.e. a share that silently does not work until someone reboots.
    """
    xml = virsh("dumpxml", "--inactive", args.name, capture=True).stdout
    return [d for d in wanted if f"<source dir='{d}'/>" not in xml]


# virtiofs needs the guest's memory shareable with virtiofsd (access
# mode=shared). Without an explicit source, libvirt backs that memory with a
# FILE under ~/.config/libvirt/qemu/ram, so every page the guest dirties is
# written back to disk: one guest wrote 66 TB in 4.5 days at ~600 MB/s while
# looking CPU-starved from inside. memfd is shared and stays in RAM.
MEMORY_BACKING_ARGS = ["--memorybacking", "source.type=memfd,access.mode=shared"]


def with_memfd_backing(xml: str) -> str:
    """Return domain XML whose <memoryBacking> is shared and memfd-sourced."""
    if "<memoryBacking>" not in xml:
        return xml.replace("</currentMemory>",
                           "</currentMemory>\n  <memoryBacking>\n"
                           "    <source type='memfd'/>\n"
                           "    <access mode='shared'/>\n  </memoryBacking>", 1)
    if re.search(r"<memoryBacking>.*?<source\b.*?</memoryBacking>", xml, re.S):
        return xml
    return xml.replace("<memoryBacking>",
                       "<memoryBacking>\n    <source type='memfd'/>", 1)


def attach_shares(args, missing: list[Path]) -> int:
    """Add the given virtiofs shares to a domain that already exists."""
    if not missing:
        return 0
    xml = virsh("dumpxml", "--inactive", args.name, capture=True).stdout
    ind = "    "
    devs = ""
    for src in missing:
        devs += (f"{ind}<filesystem type='mount' accessmode='passthrough'>\n"
                 f"{ind}  <driver type='virtiofs'/>\n"
                 f"{keepid_idmap(ind + '  ')}"
                 f"{ind}  <source dir='{src}'/>\n"
                 f"{ind}  <target dir='{share_tag(src)}'/>\n"
                 f"{ind}</filesystem>\n")
    lines = []
    for line in xml.splitlines(keepends=True):
        if line.strip() == "</devices>":
            lines.append(devs)
        lines.append(line)
    # virtiofs cannot attach without a shared memoryBacking, and there is no
    # virsh subcommand for that element: it goes in with the device.
    out = with_memfd_backing("".join(lines))
    dom = VM_DIR / args.name / "domain-shares.xml"
    dom.parent.mkdir(parents=True, exist_ok=True)
    dom.write_text(out)
    virsh("define", str(dom))
    for src in missing:
        print(f"share attached: {src} (guest path identical)")
    return len(missing)


def install_share_idmap(args) -> None:
    """Put keepid_idmap() into every virtiofs device of the defined domain.

    Idempotent: a domain that already carries an <idmap> is left alone, so
    re-running `up` on an existing guest does not stack them.
    """
    xml = virsh("dumpxml", "--inactive", args.name, capture=True).stdout
    if "<idmap>" in xml:
        print("share idmap already present")
        return
    out, n = [], 0
    for line in xml.splitlines(keepends=True):
        out.append(line)
        m = re.match(r"([ \t]*)<driver type=[\'\"]virtiofs[\'\"]/>", line)
        if m:
            out.append(keepid_idmap(m.group(1)))
            n += 1
    if not n:
        return
    dom = VM_DIR / args.name / "domain-idmap.xml"
    dom.write_text("".join(out))
    virsh("define", str(dom))
    print(f"idmap installed on {n} share(s): guest uid {os.getuid()} stays "
          f"uid {os.getuid()} on the host")


def parse_forward_runner(value: str) -> tuple[str, int]:
    """--forward-runner ADDR:PORT: one IPv4 address of this machine and a port. Never an
    unspecified address (every interface: the machine may carry a public address on its
    loopback), a name, or an IPv6 address."""
    addr, _, port = value.rpartition(":")
    try:
        ip = ipaddress.IPv4Address(addr)
    except ValueError:
        die(f"--forward-runner {value!r}: want ADDR:PORT with ADDR one IPv4 address")
    if ip.is_unspecified:
        die(f"--forward-runner {value!r}: name one address, not every interface")
    if not port.isdigit() or not 1 <= int(port) <= 65535:
        die(f"--forward-runner {value!r}: PORT must be 1-65535")
    return str(ip), int(port)


def net_arg(args) -> str:
    """cmd_up's --network value. portForward needs the passt backend (libvirt does not
    implement it for SLIRP). Forward 0 is our own ssh; forward 1, when asked for, is the
    guest's runner port on one LAN address of this machine."""
    net = ("user,model=virtio,backend.type=passt,"
           "portForward0.proto=tcp,portForward0.address=127.0.0.1,"
           f"portForward0.range0.start={args.port},portForward0.range0.to=22")
    fr = getattr(args, "forward_runner", "")
    if fr:
        addr, port = parse_forward_runner(fr)
        net += (f",portForward1.proto=tcp,portForward1.address={addr},"
                f"portForward1.range0.start={port},portForward1.range0.to={port}")
    return net


def add_runner_forward(xml: str, addr: str, port: int) -> str:
    """Domain XML with a passt forward of addr:port to the guest's port added to the
    passt interface, after the forwards already there; unchanged if it is already there."""
    want = f"<portForward proto='tcp' address='{addr}'>"
    rng = f"<range start='{port}' to='{port}'/>"

    def edit(m: "re.Match[str]") -> str:
        body = m.group(0)
        if "<backend type='passt'/>" not in body:
            return body
        for fwd in re.findall(r"<portForward .*?</portForward>", body, re.S):
            if want in fwd and rng in fwd:
                return body
        last = body.rfind("</portForward>")
        if last >= 0:
            at = body.index("\n", last) + 1
            first = body.index("<portForward")
            ind = body[body.rfind("\n", 0, first) + 1:first]
        else:
            at = body.index("<model")
            ind = body[body.rfind("\n", 0, at) + 1:at]
            at = body.rfind("\n", 0, at) + 1
        block = f"{ind}{want}\n{ind}  {rng}\n{ind}</portForward>\n"
        return body[:at] + block + body[at:]

    return re.sub(r"<interface type='user'>.*?</interface>", edit, xml, flags=re.S)


def cmd_up(args) -> int:
    for tool in ("virt-install", "virsh", "qemu-img", "curl", "passt"):
        if not shutil.which(tool):
            die(f"{tool} not found on PATH")
    if not os.access("/dev/kvm", os.R_OK | os.W_OK):
        die("/dev/kvm is not readable+writable by this user "
            "(join the kvm group, or check its mode)")

    shares = [Path(x).expanduser().resolve()
              for x in args.share.split(",") if x.strip()]
    for src in shares:
        if not src.is_dir():
            die(f"--share {src}: not a directory")
    block_lan_allow(args)  # refuse a bad --lan-allow before anything is created
    if args.forward_runner:
        parse_forward_runner(args.forward_runner)  # and a bad --forward-runner

    state = domain_state(args.name)
    if state and getattr(args, "no_agent_sudo", False) and admin_user(args) == GUEST_USER:
        die(f"--no-agent-sudo only applies when the guest is created: {args.name} already "
            f"exists with sudo on {GUEST_USER} (destroy it and `up` again)")
    if state:
        missing = missing_shares(args, shares) if shares else []
        fwd_xml = None
        if args.forward_runner:
            cur = virsh("dumpxml", "--inactive", args.name, capture=True).stdout
            new = add_runner_forward(cur, *parse_forward_runner(args.forward_runner))
            fwd_xml = new if new != cur else None
        if missing or fwd_xml:
            # A filesystem device and the shared memory backing it needs are
            # both boot-time, and so is a passt forward, so the guest has to go
            # around once — and that fails every task on it, hence the same
            # guard `down` uses. Checked before the define, so a refusal leaves
            # nothing half-applied.
            guard_live_agents(args, f"changing the devices of {args.name}")
        added = attach_shares(args, missing)
        if fwd_xml:
            # attach_shares redefined the domain from the inactive XML when it had
            # something to add; read again so that is not undone.
            cur = virsh("dumpxml", "--inactive", args.name, capture=True).stdout
            fwd_xml = add_runner_forward(cur, *parse_forward_runner(args.forward_runner))
            dom = VM_DIR / args.name / "domain-runner-forward.xml"
            dom.parent.mkdir(parents=True, exist_ok=True)
            dom.write_text(fwd_xml)
            virsh("define", str(dom))
            print(f"runner forward {args.forward_runner} added; takes effect at the restart")
            added = added or 1
        if added:
            if state == "running":
                stop_all_slots(args)
                virsh("shutdown", args.name)
                for _ in range(60):
                    if domain_state(args.name) != "running":
                        break
                    time.sleep(1)
                else:
                    virsh("destroy", args.name, check=False)
            virsh("start", args.name)
        elif state != "running":
            virsh("start", args.name)
        print(f"domain {args.name} already defined ({state}); waiting for ssh")
        wait_for_ssh(args)
        if added:
            mount_shares(args)
        if args.block_lan:
            apply_block_lan(args)
        return cmd_status(args)

    vmd = VM_DIR / args.name
    vmd.mkdir(parents=True, exist_ok=True)
    base = VM_DIR / Path(args.image_url).name
    if args.refresh_image or not base.exists():
        print(f"fetching {args.image_url}")
        tmp = base.with_suffix(base.suffix + ".part")
        run(["curl", "-fsSL", "-o", str(tmp), args.image_url])
        tmp.replace(base)
    st = base.stat()
    print(f"base image: {base} ({st.st_size // (1 << 20)} MiB, fetched "
          f"{time.strftime('%Y-%m-%d', time.localtime(st.st_mtime))}"
          f"{' — --refresh-image to re-fetch' if not args.refresh_image else ''})")

    disk = vmd / f"{args.name}.qcow2"
    if not disk.exists():
        run(["cp", "--reflink=auto", str(base), str(disk)])
        run(["qemu-img", "resize", str(disk), f"{args.disk}G"])

    key = ensure_ssh_key(args)
    if args.no_agent_sudo:
        (vmd / ADMIN_MARKER).write_text(GUEST_ADMIN + "\n")
    user_data = vmd / "user-data"
    user_data.write_text(cloud_init_user_data(
        args, key.with_suffix(".pub").read_text().strip()))

    # portForward needs the passt backend: libvirt does not implement it for
    # the SLIRP user backend. Outbound to the LAN — which is where the harness
    # server is — works either way, so the forward is only for our own ssh.
    net = net_arg(args)

    # Shares are mounted at the SAME absolute path in the guest, so a path
    # means the same thing on both sides — the podman kit's reason for
    # identical-path bind mounts, and what lets a repo's git worktree links
    # and an agent's cwd survive the boundary.
    fs_args: list[str] = []
    for src in shares:
        fs_args += ["--filesystem",
                    f"type=mount,accessmode=passthrough,driver.type=virtiofs,"
                    f"source.dir={src},target.dir={share_tag(src)}"]
    if fs_args:
        fs_args += MEMORY_BACKING_ARGS

    vi = ["virt-install", "--connect", CONNECT,
         "--name", args.name,
         "--memory", str(args.memory),
         # freePageReporting hands unused guest pages back to a host that has
         # no swap; without it the whole --memory is gone for the VM's life.
         "--memballoon", "model=virtio,freePageReporting=on",
         "--vcpus", str(args.vcpus),
         "--cpu", "host-passthrough",
         "--import",
         # discard=unmap + detect_zeroes=unmap, or the image only ever grows:
         # the guest's virtio-blk advertises discard by default and issues it
         # (fstrim reports success), but qemu's blockdev drops it unless asked,
         # so freed guest blocks never come back to the host. Measured: fstrim
         # trimmed 35.8 GiB inside the guest and the qcow2 did not shrink.
         "--disk", f"path={disk},format=qcow2,bus=virtio,discard=unmap,detect_zeroes=unmap",
         "--osinfo", args.osinfo,
         "--network", net,
         "--graphics", "none",
         "--console", "pty,target_type=serial",
         "--cloud-init", f"user-data={user_data}",
         *fs_args,
         "--noautoconsole"]
    run(vi)

    print("waiting for ssh (cloud-init installs the toolchain on first boot)")
    wait_for_ssh(args)
    if admin_user(args) != GUEST_USER:
        wait_for_ssh(args, user=admin_user(args))
    admin_sh(args, "sudo cloud-init status --wait >/dev/null 2>&1 || true")
    if args.block_lan:
        apply_block_lan(args)

    if fs_args:
        # The idmap goes in AFTER the first boot, and the guest is bounced once.
        # Two things force that order: virt-install has no --filesystem idmap
        # suboption, and its --print-xml does not materialise the cloud-init
        # seed ISO it references (nor does --noreboot apply to --import), so
        # generating the XML ourselves trades a wrong idmap for a guest that
        # cannot boot at all. Nothing writes the share before `provision`, so
        # one boot under libvirt's own mapping costs nothing.
        install_share_idmap(args)
        print("bouncing the guest once so the share mapping takes effect")
        virsh("shutdown", args.name)
        for _ in range(60):
            if domain_state(args.name) != "running":
                break
            time.sleep(1)
        else:
            virsh("destroy", args.name, check=False)
        virsh("start", args.name)
        wait_for_ssh(args)
    return cmd_status(args)


# ------------------------------------------------------------------ provision

def default_bin_dir() -> Path:
    """The MAIN checkout's bin/, even when this script runs from a worktree.

    Not `_ROOT/bin`: a harness task worktree has no bin/ of its own, and one
    built there is a private artifact that nothing refreshes — not the
    post-landing `make build`, not build_and_restart_all.py — so the guest
    would drift into running a build no other slot runs, which is the wire
    skew this fleet is careful about. The main checkout's bin/ is the trunk
    build every other slot runs. Pass --bin-dir to deliberately ship an
    unlanded build into the guest.
    """
    p = run(["git", "-C", str(_ROOT), "worktree", "list", "--porcelain"],
            capture=True, check=False)
    for line in p.stdout.splitlines() if p.returncode == 0 else []:
        if line.startswith("worktree "):
            return Path(line[len("worktree "):].strip()) / "bin"
    return _ROOT / "bin"


def host_binaries(args) -> list[Path]:
    """The harness binaries the guest slot needs.

    Deliberately built binaries and not a guest-side `go build`: the slot must
    be wire-compatible with the running server, so it ships the same bytes the
    rest of the fleet runs.
    """
    bindir = Path(args.bin_dir).expanduser() if args.bin_dir else default_bin_dir()
    missing, found = [], []
    for name in ("agent-runner", "harness-cli", "harness-stream-adapter", "harness-transcript"):
        b = bindir / name
        (found if b.exists() else missing).append(b)
    if missing:
        die("missing " + ", ".join(str(m) for m in missing) +
            f" — run `make build` in {bindir.parent}")
    print(f"binaries from {bindir}")
    return found


def host_git_config(key: str) -> str:
    """The git setting `key` of the machine this runs on, "" when it is unset or
    there is no git: a VM host under --on needs none."""
    if not shutil.which("git"):
        return ""
    return run(["git", "config", "--get", key], capture=True, check=False).stdout.strip()


def seed_lab_script(lab: str, email: str, who: str, name: str = "kvm") -> str:
    """Guest shell that makes `lab` a git repo with one commit, for `git worktree add` to
    branch from. The commit carries an identity of its own when the machine the script
    runs on has none: a remote VM host (--on) often has no git config, and a failed
    commit AFTER `git init` used to leave a repo the next run took for done."""
    q = shlex.quote
    return f"""set -e
mkdir -p {q(lab)}
cd {q(lab)}
[ -d .git ] || git init -q
if ! git rev-parse -q --verify HEAD >/dev/null 2>&1; then
  [ -f README.md ] || printf '# %s\\n\\nBPF experiments run in the {name} guest.\\nA bad program wedges THIS kernel, not the host.\\n' "$(basename {q(lab)})" > README.md
  git add README.md
  git -c user.name={q(who or "kvm-runner")} -c user.email={q(email or "kvm-runner@localhost")} \\
      commit -q -m 'chore: seed the runner worktree root'
fi
"""


def cmd_provision(args) -> int:
    if domain_state(args.name) != "running":
        die(f"domain {args.name} is not running (try `up`)")

    agent_files = bridged_files(args)  # refuses before the guest is touched
    stage = f"{GUEST_BIN}/.staged"
    guest_sh(args, f"mkdir -p {stage} {GUEST_RUN} "
                   f"{shlex.quote(str(Path(GUEST_TOKEN).parent))} {GUEST_HOME}/workspace")
    # Everything lands in a staging dir and is then renamed into place. Writing
    # over a binary a live slot is executing fails with ETXTBSY; a rename does
    # not, because the running process keeps the old inode.
    scp_to(args, host_binaries(args), f"{stage}/")

    names = agent_names(args)
    for src, name in agent_files:
        scp_to(args, [src], f"{stage}/{name}", preserve=True)
    for name in names:
        if name not in BRIDGED_AGENTS:
            # Copying the host's /usr/bin/bash into ~/.local/bin would shadow the
            # guest's own on PATH with a binary built against a different libc.
            print(f"{name}: using the guest image's own binary, nothing bridged")
    token_agent = next((n for n in names if n in TOKEN_ENV_BY_AGENT), None)

    token = Path(args.token_file).expanduser() if args.token_file else None
    if token_agent is None or args.auth == "none":
        # The guest logs itself in, and its home is persistent, so that login
        # and its session store survive every task and every slot restart.
        # Removing any token file left by an earlier `--auth token` keeps the
        # answer to "how does this slot authenticate" a single one: the launch
        # script exports the token only when that file exists.
        guest_sh(args, f"rm -f {GUEST_TOKEN}")
        if token_agent:
            print(f"auth=none: log in inside the guest once —\n"
                  f"  scripts/kvm-runner/kvm-runner.py --name {args.name} ssh -- {token_agent}\n"
                  f"  (or `{token_agent} setup-token`); it persists in the guest's ~/.claude")
    elif token and token.exists():
        # Passed straight to scp: the bytes never enter this process.
        scp_to(args, [token], GUEST_TOKEN)
        print(f"auth=token: installed from {token}")
    else:
        die(f"--auth token but no token file at {token} (pass --token-file, or --auth none)")

    mount_shares(args)

    email = host_git_config("user.email")
    who = host_git_config("user.name")
    lab = args.roots or f"{GUEST_HOME}/workspace/ebpf-lab"
    versions = "\n".join(
        f"{GUEST_BIN + '/' + n if n in BRIDGED_AGENTS else n} --version 2>&1 | head -1"
        for n in names)
    guest_sh(args, f"""set -e
for f in {stage}/*; do mv -f "$f" {GUEST_BIN}/"$(basename "$f")"; done
rmdir {stage}
chmod 700 {GUEST_BIN}/*
if [ -f {GUEST_TOKEN} ]; then chmod 600 {GUEST_TOKEN}; fi
git config --global init.defaultBranch main
{f'git config --global user.email {shlex.quote(email)}' if email else ':'}
{f'git config --global user.name {shlex.quote(who)}' if who else ':'}
# --roots wants a repo, and `git worktree add` wants a commit to branch from.
(
{seed_lab_script(lab, email, who, args.name)}
)
echo "--- guest ---"; uname -n; uname -r
ls -l /sys/kernel/btf/vmlinux || echo "NO BTF: CO-RE will not work"
{versions}
{GUEST_BIN}/harness-cli version 2>&1 | head -1
""")
    return 0


# --------------------------------------------------------------------- runner

def slot_base(args) -> str:
    """Per-slot file prefix in the guest. One guest can carry several slots."""
    return f"{GUEST_RUN}/agent-runner-{slot_label(args)}"


def slot_unit_name(args) -> str:
    """The user unit a slot runs under in the guest."""
    return f"agent-runner-{slot_label(args)}.service"


def slot_unit_text(base: str, label: str) -> str:
    """A slot's user unit. It runs the launch file, so the unit and a hand start
    run the same thing; it logs where `status` reads; and a crash brings it back
    while a stop by the shutdown file (exit 0) or TERM does not."""
    return (f"[Unit]\nDescription=harness agent-runner (kvm-runner slot {label})\n\n"
            f"[Service]\nExecStart={base}.launch\n"
            "Restart=on-failure\nRestartSec=5\n"
            f"StandardOutput=append:{base}.log\nStandardError=append:{base}.log\n\n"
            "[Install]\nWantedBy=default.target\n")


def launch_text(export: str, base: str, argv: list[str]) -> str:
    """The slot's launch file. It records its own pid, which the exec makes the
    runner's, so `status`, `down` and the snapshot stop find the runner however
    the file was started."""
    return ("#!/bin/bash\nset -e\n" + export +
            f"rm -f {base}.shutdown\n" +
            f"echo $$ > {base}.pid\n" +
            "exec " + " ".join(shlex.quote(a) for a in argv) + "\n")


def is_preset_flag(flag: str) -> bool:
    """Whether *flag* is one runner_flags writes from the presets: every one of
    them is --agent-* or --transcript-helper and takes one value. The launch's
    other flags (the link, --hostname, --roots-file, --shutdown-file,
    --agentskills-dir) are none of these."""
    return flag.startswith("--agent-") or flag == "--transcript-helper"


def launch_exec_argv(launch: str) -> tuple[list[str], list[str]]:
    """(the launch file's lines before its exec line, the exec line's argv)."""
    lines = launch.splitlines()
    for i, line in enumerate(lines):
        if line.startswith("exec "):
            return lines[:i], shlex.split(line[len("exec "):])
    raise ValueError("the launch file has no exec line")


def refreshed_launch(launch: str, fresh: list[str]) -> str:
    """*launch* with the flags the presets made replaced by *fresh* (runner_flags
    now), at the place the first of them was, and every other line and flag as it
    was. `runner update` writes this, so a preset change reaches a guest slot the
    way a host unit's ExecStart re-expanding --agents brings it to a host slot."""
    head, argv = launch_exec_argv(launch)
    kept: list[str] = []
    at = None
    i = 1
    while i < len(argv):
        if is_preset_flag(argv[i]) and i + 1 < len(argv):
            if at is None:
                at = len(kept)
            i += 2
            continue
        kept.append(argv[i])
        i += 1
    if at is None:
        at = len(kept)
    new_argv = [argv[0], *kept[:at], *fresh, *kept[at:]]
    return "\n".join(head) + "\nexec " + " ".join(shlex.quote(a) for a in new_argv) + "\n"


def launch_agent_names(launch: str) -> list[str] | None:
    """The --agent list a launch file was made from, for a slot started before
    `runner up` recorded it: the default profile (named after its --agent-bin's
    basename when that is a preset's name) and then --agent-profiles' names.
    None when the default is not a preset's name (a sandbox-* default runs its
    wrapper, whose basename is not the preset's): then only `runner up` knows."""
    _, argv = launch_exec_argv(launch)
    flags: dict[str, str] = {}
    for i in range(1, len(argv) - 1):
        if argv[i].startswith("--"):
            flags.setdefault(argv[i], argv[i + 1])
    default = Path(flags.get("--agent-bin", "")).name
    if default not in agent_presets.KNOWN_AGENT_PRESETS:
        return None
    names = [default]
    if flags.get("--agent-profiles"):
        try:
            names += [p["name"] for p in json.loads(flags["--agent-profiles"])]
        except (ValueError, KeyError, TypeError):
            return None
    return names


def foreign_runner_guard(run_dir: str) -> str:
    """Shell that exits 1 when an agent-runner runs in the guest that no slot's
    pid file records: one started some other way (a unit written by hand) would
    otherwise run next to the new slot under the same key. Another slot's runner
    is fine: one guest can carry several slots."""
    return f"""known=""
for pf in {run_dir}/agent-runner-*.pid; do [ -f "$pf" ] && known="$known $(cat "$pf")"; done
foreign=""
for p in $(pgrep -x agent-runner -u "$(id -u)" || true); do
  case " $known " in *" $p "*) ;; *) foreign="$foreign $p";; esac
done
if [ -n "$foreign" ]; then
  echo "an agent-runner no slot started already runs in this guest (pid$foreign):"
  echo "stop it first (one started by a unit: systemctl --user list-units 'agent-runner*')"
  exit 1
fi
"""


def runner_up_script(base: str, label: str, roots_file: str, roots_text: str, launch: str,
                     unit: str, unit_text: str, *, rewrite_roots: bool, agents: str = "") -> str:
    """What `runner up` runs in the guest: the roots file, the launch file, the
    unit, and the start. A slot runs under its user unit, never setsid nohup: a
    nohup'd slot lives in the ssh login's scope and does not come back after the
    guest reboots. Linger, which keeps the unit past the login and starts it at
    boot, is linger_script's, run by the account that may sudo."""
    unit_path = f"{GUEST_HOME}/.config/systemd/user/{unit}"
    return f"""set -e
if [ -f {base}.pid ] && kill -0 "$(cat {base}.pid)" 2>/dev/null; then
  echo "slot already running (pid $(cat {base}.pid))"; exit 0
fi
{foreign_runner_guard(GUEST_RUN)}mkdir -p {shlex.quote(str(Path(roots_file).parent))}
if [ ! -f {shlex.quote(roots_file)} ] || [ -n {shlex.quote("1" if rewrite_roots else "")} ]; then
  cat > {shlex.quote(roots_file)} <<'ROOTSFILE'
{roots_text}ROOTSFILE
  echo "roots file written: {roots_file}"
else
  echo "roots file kept as it is (it is reread while the runner runs; --rewrite-roots to replace it from the flags): {roots_file}"
fi
cat > {base}.launch <<'LAUNCH'
{launch}LAUNCH
chmod 700 {base}.launch
{agents_record_line(base, agents)}mkdir -p {shlex.quote(str(Path(unit_path).parent))}
cat > {shlex.quote(unit_path)} <<'UNIT'
{unit_text}UNIT
systemctl --user daemon-reload
systemctl --user enable {unit}
rm -f {base}.pid
systemctl --user start {unit}
sleep 3
if ! systemctl --user is-active --quiet {unit} || ! [ -f {base}.pid ] || ! kill -0 "$(cat {base}.pid)" 2>/dev/null; then
  echo "slot died on start:"; tail -20 {base}.log; exit 1
fi
echo "slot {label}: pid $(cat {base}.pid), unit {unit}"
tail -6 {base}.log
"""


def linger_script(user: str) -> str:
    """Turn linger on for the agent's user, so its slot units outlive the ssh
    login and start at boot. Run with admin_sh: on a guest made with
    --no-agent-sudo the agent's user cannot (measured)."""
    return (f'if [ "$(loginctl show-user {user} -p Linger --value 2>/dev/null)" != yes ]; then\n'
            f'  sudo -n loginctl enable-linger {user} || echo "WARNING: linger is off and could not be '
            f'turned on: the slot stops at logout and does not start at boot (sudo loginctl enable-linger {user})"\n'
            'fi\n')


def agents_record_line(base: str, agents: str) -> str:
    """Shell that records the --agent list a slot's launch was made from, beside
    the launch file: `runner update` expands the presets from it again (the
    roots file's update entry names only the agent whose binary it ships)."""
    if not agents:
        return ""
    return f"printf '%s\\n' {shlex.quote(agents)} > {base}.agents\n"


_LAUNCH_SPLIT = "----- kvm-runner: agents -----"


def refresh_launch_in_guest(args) -> list[str] | None:
    """Rewrite the slot's launch file with the presets expanded now (what
    `runner update` adds to provision + restart). The agent list is the one
    `runner up` recorded, or, for a slot started before it recorded one, the one
    the launch itself was made from (launch_agent_names), which is then recorded.
    A slot whose list cannot be known keeps its launch, and says so."""
    base = slot_base(args)
    r = guest_sh(args, f"cat {base}.launch 2>/dev/null; echo {shlex.quote(_LAUNCH_SPLIT)}; "
                       f"cat {base}.agents 2>/dev/null || true", capture=True, check=False)
    out = r.stdout or ""
    if r.returncode != 0 or _LAUNCH_SPLIT not in out:
        print(f"launch: not read ({(r.stderr or '').strip() or 'no output'}); kept as it is", flush=True)
        return None
    launch, _, recorded = out.partition(_LAUNCH_SPLIT)
    if not launch.strip():
        print(f"launch: no {base}.launch (runner up makes it); nothing to refresh", flush=True)
        return None
    agents = recorded.strip()
    try:
        names = [n for n in agents.split(",") if n] if agents else launch_agent_names(launch)
    except ValueError as e:
        print(f"launch: {e}; kept as it is", flush=True)
        return None
    if not names:
        print("launch: the agent list it was made from is not known (a sandbox-* default and no "
              "record): kept as it is, so the presets are NOT re-expanded; `runner down` then "
              "`runner up --agent ...` records it", flush=True)
        return None
    up_args = copy.copy(args)
    up_args.agent = ",".join(names)
    fresh = refreshed_launch(launch, runner_flags(up_args))
    record = agents_record_line(base, up_args.agent) if not agents else ""
    if fresh == launch and not record:
        print(f"launch: already the presets of {up_args.agent}", flush=True)
        return names
    guest_sh(args, f"""set -e
cat > {base}.launch.new <<'LAUNCH'
{fresh}LAUNCH
chmod 700 {base}.launch.new
mv {base}.launch.new {base}.launch
{record}""")
    print(f"launch: presets of {up_args.agent} expanded again"
          f"{' (agent list recorded from the launch)' if record else ''}", flush=True)
    return names



def runner_restart_script(unit: str) -> str:
    """What `runner update` runs in the guest after provision: restart the
    slot's unit, so the slot runs the binaries just staged. A slot with no unit
    (started before units, or never) is refused rather than left on the old
    build: `runner down`, then `runner up`, moves it under one."""
    return f"""set -e
if ! systemctl --user cat {unit} >/dev/null 2>&1; then
  echo "no unit {unit}: the slot was not started by runner up (runner down, then runner up)"; exit 1
fi
systemctl --user restart {unit}
sleep 3
systemctl --user is-active {unit}
"""


def cmd_runner_update(args) -> int:
    """provision, expand the presets into the slot's launch file again
    (refresh_launch_in_guest), for a slot with a profile of the kit's bring the kit
    and the image up to date, then restart the slot's unit: the one command a
    roots file's `update` entry runs to update a guest (runner update,
    docs/operations.md).
    The slot's tasks end, as on any runner restart; the server asked for
    --force before sending the update."""
    rc = cmd_provision(args)
    if rc:
        return rc
    names = refresh_launch_in_guest(args)
    if names and any(runs_in_kit(n) for n in names):
        _sync(args, "kit", GUEST_KIT, sandbox_kit(ship_files(args, "sandbox")))
        # The kit and the image go together: the wrapper calls programs of the
        # image. Before the restart, so a failed build leaves the slot running.
        if guest_sh(args, sandbox_build_script(), check=False).returncode != 0:
            die("building the sandbox image in the guest failed; the slot was not restarted")
    guest_sh(args, runner_restart_script(slot_unit_name(args)))
    return 0


def runner_down_script(base: str, label: str, unit: str) -> str:
    """What `runner down` runs in the guest. The unit is disabled first, so the
    slot stays down past a guest reboot; a slot started before units (no unit)
    stops the same way."""
    return f"""
systemctl --user disable {unit} 2>/dev/null || true
[ -f {base}.pid ] || {{ echo "no pid file for slot {label}"; exit 0; }}
pid=$(cat {base}.pid)
touch {base}.shutdown
for _ in $(seq 1 20); do
  kill -0 "$pid" 2>/dev/null || {{ echo "slot $pid exited via shutdown-file"; rm -f {base}.pid; exit 0; }}
  sleep 1
done
echo "shutdown-file did not take after 20s; sending TERM to $pid"
kill -TERM "$pid" 2>/dev/null || true
"""


def domain_shares(args) -> list[tuple[str, str]]:
    """(tag, guest path) of the domain's virtiofs filesystems, from libvirt.

    Read back from the domain rather than from a flag, so `provision` mounts
    what the guest actually has however it was attached. The guest path is the
    share's source dir (the same path on both sides); the tag is its target dir,
    which is the path itself on a guest made before share_tag() and a short
    hash on a path too long to be a tag.
    """
    p = virsh("dumpxml", args.name, capture=True, check=False)
    if p.returncode != 0:
        return []
    out: list[tuple[str, str]] = []
    in_fs, src, tag = False, "", ""
    for line in p.stdout.splitlines():
        if "<filesystem" in line:
            in_fs, src, tag = True, "", ""
        elif "</filesystem>" in line:
            if in_fs and src and tag:
                out.append((tag, src))
            in_fs = False
        elif in_fs:
            m = re.search(r"dir='([^']+)'", line)
            if m and "<source" in line:
                src = m.group(1)
            elif m and "<target" in line:
                tag = m.group(1)
    return out


def mount_shares(args) -> None:
    """Mount the domain's virtiofs shares in the guest, persistently.

    The tag is what the guest mounts; nothing mounts it for you. An fstab entry
    rather than a bare mount, so a guest reboot does not silently come back with
    the share missing and the agent writing into an empty directory that looks
    like the real one. An entry already there is left alone.
    """
    shares = domain_shares(args)
    if not shares:
        return
    rows = "\n".join(f"{shlex.quote(t)} {shlex.quote(d)}" for t, d in shares)
    admin_sh(args, f"""set -e
while read -r tag dir; do
  sudo mkdir -p "$dir"
  grep -qF " $dir virtiofs " /etc/fstab || {{
    printf '%s %s virtiofs defaults,nofail 0 0\\n' "$tag" "$dir" | sudo tee -a /etc/fstab >/dev/null
    NEED=1
  }}
done <<'ROWS'
{rows}
ROWS
if [ -n "${{NEED:-}}" ]; then sudo systemctl daemon-reload; fi
sudo mount -a
while read -r tag dir; do
  findmnt -no FSTYPE,TARGET "$dir" | sed 's/^/share     /'
done <<'ROWS'
{rows}
ROWS
""")


def runner_flags(args) -> list[str]:
    """The host's own preset for this agent, retargeted at guest paths.

    Read out of scripts/agent_presets.py rather than restated here: a slot
    whose argv templates drift from the host's presets fails in the way that
    is hardest to see — the agent runs, and only its streamed progress is
    wrong (one final blob instead of events).

    --agent-bin is rewritten for a bridged agent and a sandbox-* wrapper
    (guest_agent_bin). Leaving any other one as the preset's bare name is
    load-bearing twice over: the guest's own PATH then resolves it, and the
    runner names its default profile after the basename, which is what
    `session new --agent <name>` matches on.
    """
    names = agent_names(args)
    flags = agent_presets.expand_agents_preset(",".join(names), [])
    out: list[str] = []
    it = iter(flags)
    for flag in it:
        val = next(it)
        if flag == "--agent-bin":
            val = guest_agent_bin(names[0], val)
        elif flag == "--agent-stream-adapter" and val:
            val = guest_stream_adapter(val)
        elif flag == "--agent-profiles" and val:
            val = guest_profiles_json(val)
        elif flag == "--transcript-helper" and val:
            val = f"{GUEST_BIN}/harness-transcript"
        elif flag in ("--agent-exec-entry", "--agent-forward-entry") and val:
            val = shlex.join(guest_entry(shlex.split(val)))
        out += [flag, val]
    return out


def guest_entry(entry: list[str]) -> list[str]:
    """A sandbox-* preset's exec or forward entry (how `exec` and `forward` get into the
    task's container) as the guest has it: its program is a script of this checkout's
    scripts/sandbox, and the guest's copy is the one `sandbox` shipped under GUEST_KIT, at
    the same name. What follows the program is the container's, not the guest's: kept."""
    if not entry:
        return entry
    return [f"{GUEST_KIT}/scripts/sandbox/{Path(entry[0]).name}", *entry[1:]]


def runs_in_kit(name: str) -> bool:
    """Whether a preset's bin is a wrapper of the sandbox kit (GUEST_KIT)."""
    return name in ("sandbox", "harness-agent") or name.startswith("sandbox-")


def guest_stream_adapter(host_adapter: str) -> str:
    """A preset's stream adapter as the guest has it: harness-agent, which is the agent
    itself, is in the kit beside the wrapper that mounts it; any other is `provision`'s."""
    name = Path(host_adapter).name
    return f"{GUEST_KIT}/bin/{name}" if name == "harness-agent" else f"{GUEST_BIN}/{name}"


def guest_agent_bin(name: str, host_bin: str) -> str:
    """A preset's bin as the guest has it. A bridged agent is where `provision` put it; a
    sandbox-* preset's or harness-agent's bin is its podman wrapper in this checkout, and the guest's copy is
    the one `sandbox` shipped under GUEST_KIT, at the same name; anything else (bash) is
    left to the guest's PATH."""
    if name in BRIDGED_AGENTS:
        return f"{GUEST_BIN}/{name}"
    if runs_in_kit(name):
        return f"{GUEST_KIT}/scripts/sandbox/{Path(host_bin).name}"
    return host_bin


def guest_profiles_json(host_json: str) -> str:
    """The --agent-profiles JSON (every agent after the default) with the paths a
    host preset carries turned into the guest's, by the rules the default profile
    gets above: the bin by guest_agent_bin, and a stream adapter is the guest's copy."""
    profiles = json.loads(host_json)
    for p in profiles:
        p["bin"] = guest_agent_bin(p.get("name", ""), p["bin"])
        if p.get("streamAdapter"):
            p["streamAdapter"] = guest_stream_adapter(p["streamAdapter"])
        for key in ("execEntry", "forwardEntry"):
            if p.get(key):
                p[key] = guest_entry(p[key])
    return json.dumps(profiles)


def guest_path_export() -> str:
    """The launch script's PATH line. Where `provision` puts harness-cli and the
    agent binaries is GUEST_BIN, which no login shell of the guest image puts on
    PATH, and the runner hands its agents its own environment: without this an
    agent cannot call harness-cli (or anything else installed there) by name. It
    goes FIRST so a bridged agent is the one a task finds, not a stray copy."""
    return f'export PATH="{GUEST_BIN}:$PATH"\n'


def roots_file_text(roots: str, max_tasks: int, no_worktree: bool) -> str:
    """The slot's roots file (docs/operations.md, "roots file"): the repos it serves
    and its concurrency. agent-runner rereads it while it runs, so editing the file
    changes the roots and `max_tasks` with no restart and no task stopped, which a
    --roots / --max-tasks flag, fixed at start, cannot do."""
    entries = []
    for path in (r.strip() for r in roots.split(",")):
        if not path:
            continue
        e: dict = {"path": path}
        if no_worktree:
            # Tasks then run in the root itself, as --no-worktree did.
            e["worktree"] = False
        entries.append(e)
    return json.dumps({"max_tasks": max_tasks, "roots": entries}, indent=2) + "\n"


def slot_roots_file(args) -> str:
    return f"{GUEST_HOME}/.config/harness/roots/{slot_label(args)}.json"


# A listening runner takes the server's public key from this file, so it does not take any
# dialer for its server (agent-runner refuses --listen without it). Public, not a secret.
GUEST_SERVER_KEY = f"{GUEST_HOME}/.config/harness/server-pubkey"


def resolve_server_key_file(args) -> Path:
    """The server's public key for `runner up --listen`: --server-pubkey-file, else
    $HARNESS_SERVER_PUBKEY_FILE, else $HARNESS_SERVER_PUBKEY (a value, written to a file
    under the guest's directory). A path on the machine this runs on."""
    raw = getattr(args, "server_pubkey_file", "") or os.environ.get("HARNESS_SERVER_PUBKEY_FILE", "")
    value = os.environ.get("HARNESS_SERVER_PUBKEY", "").strip()
    if not raw and value:
        # A task's environment carries the key as a value; the guest wants a file.
        out = VM_DIR / args.name / "server-pubkey"
        out.parent.mkdir(parents=True, exist_ok=True)
        out.write_text(value + "\n")
        return out
    if not raw:
        die("--listen needs the server's public key: --server-pubkey-file FILE "
            "(or HARNESS_SERVER_PUBKEY_FILE); without it the runner would take any dialer "
            "for its server")
    path = Path(raw).expanduser()
    if not path.is_file() or path.stat().st_size == 0:
        die(f"the server's public key file {path} is missing or empty")
    return path


def runner_link_flags(args, cid: str, guest_key: str) -> list[str]:
    """How the slot meets the server: dial out to `cid`, or listen for the server to dial
    it (--listen). The explicit flag wins over HARNESS_SERVER_CID in the environment; both
    flags together are refused."""
    listen = getattr(args, "listen", 0)
    if listen and args.server_cid:
        die("--listen and --server-cid are exclusive: a runner either dials the server "
            "or is dialed by it")
    if not listen:
        return ["--server-cid", cid]
    if not 1 <= listen <= 65535:
        die(f"--listen {listen}: a port is 1-65535")
    return ["--listen", f"0.0.0.0:{listen}", "--server-pubkey-file", guest_key]


def registration_text(args) -> str:
    """What the operator runs after `runner up --listen`: this tool cannot, the commands
    need the operator's authority over the server (runner_enroll, runner_admin)."""
    port = args.listen
    return (f"\nthe slot listens on port {port} of the guest; the server must dial it. With "
            f"that port forwarded on a LAN address of the guest's host\n"
            f"(`up --forward-runner ADDR:{port}`), run, with the operator's authority:\n"
            f"  harness-cli runner enroll --label {args.name} <the key from "
            f"`kvm-runner.py --name {args.name} ssh -- .local/bin/agent-runner --print-pubkey`>\n"
            f"  harness-cli server dial-runner --via <id of a registered listening runner> "
            f"ws:<ADDR>:{port}-*      (runner_admin)\n"
            f"`server dial-runner` is ONCE: run it again whenever the guest, the relaying "
            f"runner or the server restarts. A lasting registration is a dial record that "
            f"goes through the relay runner's own record (`harness-cli runner dial ls` prints "
            f"its id),\n"
            f"  harness-cli runner dial add --key <the enrolled key's prefix> --label {args.name} "
            f"--via-record <the relay's record id> ws:<ADDR>:{port}-*      (runner_admin)\n"
            f"so the server needs no route to the forwarded port: it asks the relay runner to "
            f"open the connection, again after any restart.\n")


def cmd_runner_up(args) -> int:
    if domain_state(args.name) != "running":
        die(f"domain {args.name} is not running (try `up`)")
    keyfile = resolve_server_key_file(args) if args.listen else None
    cid = "" if args.listen else (args.server_cid or os.environ.get("HARNESS_SERVER_CID", ""))
    if not args.listen and not cid:
        die("no --server-cid and no HARNESS_SERVER_CID in the environment")
    link = runner_link_flags(args, cid, GUEST_SERVER_KEY)

    # A no-worktree slot runs tasks IN its root, so the useful root is the
    # whole workspace rather than one repo inside it — and it needs no git repo
    # there, because --roots is only made absolute (no existence or repo check)
    # and the worktree path never runs. A worktree slot keeps the lab repo,
    # which `git worktree add` requires.
    #
    # The two roots differ on purpose. A root matches only a repo EQUAL to it
    # (protocol.RootMatches; one that merely contains the repo does not), so
    # `--repo <lab>` resolves to the worktree slot alone and `--repo <workspace>`
    # to this one; they never make each other ambiguous. The corollary to know:
    # `--repo <lab> --agent bash` is then ProfileUnavailable, not a fallback.
    default_root = (f"{GUEST_HOME}/workspace" if args.no_worktree
                    else f"{GUEST_HOME}/workspace/ebpf-lab")
    lab = args.roots or default_root
    base = slot_base(args)
    argv = [f"{GUEST_BIN}/agent-runner",
            "--shutdown-file", f"{base}.shutdown",
            *runner_flags(args),
            *link,
            "--hostname", args.name,
            # The roots and the concurrency live in a file the runner rereads, not in
            # flags it cannot change after start. --roots-file refuses --roots and
            # --no-worktree, which the file carries instead.
            "--roots-file", slot_roots_file(args)]
    # --max-tasks defaults to 1, not the 4-8 a host slot carries: a guest panic fails
    # every task on the slot at once, and each one is resumed by hand. A no-worktree
    # slot also shares one working tree between concurrent tasks.
    roots_file = slot_roots_file(args)
    text = roots_file_text(lab, args.max_tasks, args.no_worktree)

    token_env = next((TOKEN_ENV_BY_AGENT[n] for n in agent_names(args)
                      if n in TOKEN_ENV_BY_AGENT), None)
    # `-s`, and only then: exporting the variable EMPTY (which
    # `$(cat missing-file)` does) is worse than not exporting it, because the
    # agent sees its token env set and can take the token path with nothing in
    # it instead of reading the credentials the guest holds. Measured: after
    # `--auth none` removed the file, the slot still carried an empty
    # CLAUDE_CODE_OAUTH_TOKEN.
    export = (f"if [ -s {GUEST_TOKEN} ]; then export {token_env}=\"$(cat {GUEST_TOKEN})\"; fi\n"
              if token_env else "")
    # TERM, explicitly, because nothing downstream supplies it: the runner does
    # not set one on the PTY it opens for the agent, so the agent inherits the
    # runner's, and a daemon started over a TTY-less ssh has none at all. The
    # agent then renders monochrome. A host slot started from a terminal picks
    # up xterm-256color by accident; here it has to be said.
    export += f"export TERM={shlex.quote(args.term)}\n"
    export += guest_path_export()
    # Written into the guest as a file rather than interpolated into an ssh
    # command line: the argv templates contain spaces and braces, and this
    # leaves the exact launch inspectable next to its log.
    launch = launch_text(export, base, argv)
    if keyfile:
        guest_sh(args, f"mkdir -p {shlex.quote(str(Path(GUEST_SERVER_KEY).parent))}")
        scp_to(args, [keyfile], GUEST_SERVER_KEY)
    label = slot_label(args)
    unit = slot_unit_name(args)
    admin_sh(args, linger_script(GUEST_USER), check=False)
    guest_sh(args, runner_up_script(base, label, roots_file, text, launch, unit,
                                    slot_unit_text(base, label), rewrite_roots=args.rewrite_roots,
                                    agents=",".join(agent_names(args))))
    names = agent_names(args)
    print(f"\nhostname={args.name}, profiles={','.join(names)} (default {names[0]})"
          f"{' (no-worktree)' if args.no_worktree else ''}; reach it with:\n"
          f"  harness-cli session new -d --oneshot --host {args.name} "
          f"--agent {names[0]} --repo {lab.split(',')[0]} --prompt '...'")
    if args.listen:
        print(registration_text(args))
    return 0


def cmd_runner_down(args) -> int:
    if domain_state(args.name) != "running":
        print(f"domain {args.name} is not running; nothing to stop")
        return 0
    guest_sh(args, runner_down_script(slot_base(args), slot_label(args), slot_unit_name(args)),
             check=False)
    return 0


# --------------------------------------------------------- snapshots / status

def cmd_snapshot(args) -> int:
    tag = args.tag or time.strftime("clean-%Y%m%d-%H%M%S")
    # Internal qcow2 snapshot of a live domain: this is the only cheap answer
    # to kernel state (pinned programs, attached hooks) surviving a task.
    virsh("snapshot-create-as", "--domain", args.name, "--name", tag,
          "--description", "kvm-runner clean point", "--atomic")
    virsh("snapshot-list", args.name)
    return 0


def live_agents(args) -> list[str]:
    """Slots that currently have an agent process under them.

    Reported per slot rather than as a count: what the operator needs to
    decide is whose work is about to die, not how many.
    """
    p = guest_sh(args, f"""
shopt -s nullglob
for pidf in {GUEST_RUN}/agent-runner-*.pid; do
  slot=$(basename "$pidf" .pid); slot=${{slot#agent-runner-}}
  pid=$(cat "$pidf") || continue
  kids=$(ps --ppid "$pid" -o comm= 2>/dev/null | tr '\n' ' ')
  [ -n "$kids" ] && echo "LIVE|$slot: $kids"
done
""", capture=True, check=False)
    # A marker, because capture merges the guest's stderr in: ssh's own
    # "Permanently added ... to the list of known hosts" warning contains a
    # colon and was read as a live agent.
    if p.returncode != 0:
        return []
    return [l.split("|", 1)[1] for l in p.stdout.splitlines() if l.startswith("LIVE|")]


def guard_live_agents(args, what: str) -> None:
    """Refuse a whole-guest operation while a task is running on the guest.

    Taking the guest down under a live task is not a partial loss: the runner's
    connection drops and the server marks every task active on it Failed, and
    each one is then resumed BY HAND. This guard exists because that was done
    here once, with the evidence of the live children already on screen.
    """
    if getattr(args, "force", False):
        return
    live = live_agents(args)
    if live:
        for l in live:
            print(f"  live: {l}")
        # die() writes to stderr, which is unbuffered: without this the reason
        # prints BEFORE the list it refers to.
        sys.stdout.flush()
        die(f"{what} would fail those task(s) — the server marks every task on a "
            f"dropped runner Failed, and a human resumes each one. Wait for them, "
            f"kill them deliberately, or pass --force.")


def stop_all_slots(args) -> None:
    """Stop every slot in the guest, not just --slot's.

    Whole-guest operations (shutdown, snapshot revert) take the kernel out
    from under all of them, so leaving one running means the server marks its
    tasks Failed on a drop we chose to cause.
    """
    if domain_state(args.name) != "running":
        return
    guest_sh(args, f"""
shopt -s nullglob
for pidf in {GUEST_RUN}/agent-runner-*.pid; do
  slot=$(basename "$pidf" .pid); slot=${{slot#agent-runner-}}
  pid=$(cat "$pidf")
  touch "{GUEST_RUN}/agent-runner-$slot.shutdown"
  for _ in $(seq 1 20); do
    kill -0 "$pid" 2>/dev/null || break
    sleep 1
  done
  kill -0 "$pid" 2>/dev/null && kill -TERM "$pid" 2>/dev/null || true
  rm -f "$pidf"
  echo "stopped slot $slot"
done
""", check=False)


def cmd_revert(args) -> int:
    tag = args.tag
    if not tag:
        p = virsh("snapshot-list", args.name, "--name", capture=True)
        names = [n for n in p.stdout.split() if n]
        if not names:
            die("no snapshots to revert to")
        tag = names[-1]
    guard_live_agents(args, f"reverting {args.name} to {tag}")
    print(f"reverting {args.name} to {tag} — every task on this guest dies with it")
    stop_all_slots(args)
    virsh("snapshot-revert", "--domain", args.name, "--snapshotname", tag, "--running")
    wait_for_ssh(args)
    return 0


def cmd_status(args) -> int:
    state = domain_state(args.name) or "(not defined)"
    print(f"domain    {args.name}: {state}")
    fwd = run(["ss", "-tln"], capture=True, check=False).stdout
    listening = any(f":{args.port} " in line for line in fwd.splitlines())
    print(f"ssh fwd   127.0.0.1:{args.port}: {'listening' if listening else 'absent'}")
    if state != "running":
        return 0
    guest_sh(args, f"""
echo "guest     $(uname -n)  kernel $(uname -r)"
echo -n "btf       "; [ -r /sys/kernel/btf/vmlinux ] && echo present || echo "MISSING (no CO-RE)"
echo -n "mem       "; free -m | awk 'NR==2{{printf "%s MiB total, %s available\\n", $2, $7}}'
shopt -s nullglob
found=0
for pidf in {GUEST_RUN}/agent-runner-*.pid; do
  found=1
  slot=$(basename "$pidf" .pid); slot=${{slot#agent-runner-}}
  pid=$(cat "$pidf")
  if kill -0 "$pid" 2>/dev/null; then
    echo "slot      $slot: pid $pid alive, $(grep -c 'persist: connected' "{GUEST_RUN}/agent-runner-$slot.log" 2>/dev/null || echo 0) connect(s)"
    tail -2 "{GUEST_RUN}/agent-runner-$slot.log" 2>/dev/null | sed "s/^/  $slot  /"
  else
    echo "slot      $slot: pid $pid DEAD (stale pid file)"
  fi
done
[ "$found" = 1 ] || echo "slot      none running"
""", check=False)
    return 0


def cmd_ssh(args, extra: list[str]) -> int:
    argv = ssh_argv(args, tty=True, user=admin_user(args) if getattr(args, "admin", False) else None)
    if extra:
        argv += extra
    return subprocess.run(argv).returncode


def cmd_down(args) -> int:
    if domain_state(args.name) != "running":
        print("already off")
        return 0
    guard_live_agents(args, f"shutting {args.name} down")
    stop_all_slots(args)
    virsh("shutdown", args.name)
    for _ in range(60):
        if domain_state(args.name) != "running":
            print("guest off")
            return 0
        time.sleep(1)
    print("still running after 60s; destroying")
    virsh("destroy", args.name, check=False)
    return 0


def cmd_destroy(args) -> int:
    if not args.force:
        die("destroy removes the domain AND its disk; pass --force")
    # --force already means "yes, destroy it", so it cannot also mean "and I
    # know what is running": say what dies.
    for l in live_agents(args):
        print(f"  live: {l} — will be marked Failed")
    # Ask libvirt where the disk actually is instead of assuming this script's
    # own layout: a domain defined by hand, or before a layout change, points
    # somewhere else, and the assumed path would unlink nothing while
    # reporting success.
    disks = []
    p = virsh("domblklist", args.name, "--details", capture=True, check=False)
    if p.returncode == 0:
        for line in p.stdout.splitlines():
            f = line.split()
            if len(f) == 4 and f[0] == "file" and f[3].startswith("/"):
                disks.append(Path(f[3]))
    virsh("destroy", args.name, check=False)
    virsh("undefine", args.name, "--nvram", "--snapshots-metadata", check=False)
    for disk in disks:
        if disk.parent == VM_DIR:
            # Per-guest disks live in VM_DIR/<name>/; anything directly in
            # VM_DIR is a base image other guests share.
            print(f"kept {disk} (a shared base image)")
            continue
        if disk.exists():
            disk.unlink()
            print(f"removed {disk}")
    # The per-guest directory otherwise keeps a cloud-init seed for a guest
    # that no longer exists, which a later `up` of the same name would look
    # like it reused (it regenerates it).
    vmd = VM_DIR / args.name
    if vmd.is_dir() and all(f.name in ("user-data", "known_hosts") for f in vmd.iterdir()):
        for f in vmd.iterdir():
            f.unlink()
        vmd.rmdir()
        print(f"removed {vmd}")
    return 0


# ----------------------------------------------------------------------- main

# --- relay: keeping the agent's login on the operator's machine ------------------------
# docs/superpowers/specs/2026-12-17-sandbox-relay-tunnel-design.md. What follows is text and
# argv only (no I/O, no ssh): the lines a key may carry, the two user units, the tunnel's ssh
# command and the script the guest half runs. Every one is checked by the tests, among other
# things for carrying nothing of the login.

RELAY_UPSTREAM = "https://api.anthropic.com"
RELAY_SETTING = "HARNESS_SANDBOX_RELAY_SOCKET"
# The only variables the guest is given from the login: neither is a credential (they make
# claude label itself with the right plan and pick that plan's default model).
RELAY_ENV_NAMES = ("CLAUDE_CODE_SUBSCRIPTION_TYPE", "CLAUDE_CODE_RATE_LIMIT_TIER")
RELAY_DROPIN_NAME = "50-kvm-runner-relay.conf"
RELAY_NO_DESTINATION = 1  # a port nothing listens on: see relay_authorized_line
_RELAY_TAG = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]*")
# An ed25519 public key's base64 always opens with the key type's own name ("ssh-ed25519").
_RELAY_PUB = re.compile(r"ssh-ed25519 (AAAAC3NzaC1lZDI1NTE5[A-Za-z0-9+/]{20,}={0,2})(?: [^\r\n]*)?")
_RELAY_ENV_VALUE = re.compile(r"[A-Za-z0-9_.:-]+")


def _no_control(what: str, value: str) -> str:
    """Never empty and no control character: a newline in a unit would start another directive."""
    if not value or any(ord(c) < 32 or ord(c) == 127 for c in value):
        die(f"relay: {what} {value!r} is empty or holds a control character")
    return value


def _plain(what: str, value: str) -> str:
    """A value handed to ssh or a unit as an operand: _no_control, and not an option."""
    if _no_control(what, value).startswith("-"):
        die(f"relay: {what} {value!r} starts with '-'")
    return value


def _abs_path(what: str, value: str) -> str:
    if not _plain(what, value).startswith("/") or ":" in value:
        die(f"relay: {what} {value!r} must be an absolute path without ':'")
    return value


def relay_pub(pub: str) -> str:
    """The one `ssh-ed25519 <base64>` of a public-key line; its comment is dropped, so
    nothing a file's author wrote travels into an authorized_keys option position."""
    m = _RELAY_PUB.fullmatch(pub.strip())
    if not m:
        die("relay: the key must be one 'ssh-ed25519 <base64>' public key line")
    return f"ssh-ed25519 {m.group(1)}"


def relay_authorized_line(pub: str, *, tag: str, guest_port: int | None = None) -> str:
    """The authorized_keys line for the relay's tunnel key. `restrict` turns off the terminal,
    agent and X11 forwarding and ~/.ssh/rc and `port-forwarding` turns port forwarding back on;
    it does NOT stop a command (sshd(8)), so the forced command makes whatever a holder of the
    key asks to run into `false`. On HOST (guest_port given) it is also pinned to the one
    destination the jump may open."""
    if not _RELAY_TAG.fullmatch(tag):
        die(f"relay: tag {tag!r} must be letters, digits, '.', '_' or '-'")
    opts = 'restrict,port-forwarding,command="false"'
    # `port-forwarding` allows both directions. The tunnel only listens (-R), which permitopen
    # does not govern, so permitopen is spent on what the key must NOT do: on the guest it names
    # a port nothing listens on (measured 2026-12-18, OpenSSH 10.6: -R of a unix socket still
    # works, and -W / -L through the key is refused: the guest's loopback services stay out of
    # reach of a leaked key), and on HOST the one destination the hop needs. `none` is not
    # accepted by permitopen there (the line is refused whole), and permitlisten cannot pin a
    # unix socket (a path is refused whole, a TCP address does not govern it).
    opts += f',permitopen="127.0.0.1:{int(guest_port) if guest_port is not None else RELAY_NO_DESTINATION}"'
    # Nor may the key listen on a TCP port: -R of a unix socket is what the tunnel does, and a TCP
    # permitlisten leaves it alone (measured). A unix socket cannot be pinned, so that listen stays.
    opts += f',permitlisten="127.0.0.1:{RELAY_NO_DESTINATION}"'
    return f"{opts} {relay_pub(pub)} kvm-runner-relay:{tag}"


def relay_sshd_dropin() -> str:
    """A socket left behind by a dropped tunnel would refuse the next `-R` to its path."""
    return "StreamLocalBindUnlink yes\n"


def tunnel_ssh_argv(*, host: str, port: int, relay_key: str, known_hosts: str, alias: str,
                    guest_user: str, guest_sock: str, home_sock: str) -> list[str]:
    """The tunnel's ssh: no terminal, no command, one reverse forward of a unix socket, through
    HOST to the guest's forwarded ssh port. The key is a file and ssh-agent is never involved
    (the unit has no agent to ask); the host keys of HOST and the guest are checked against a
    known_hosts of the tunnel's own, under an alias per guest because two guests behind
    different HOSTs can both be 127.0.0.1:<port>. accept-new records a first key and refuses a
    changed one: a unit cannot answer the first-use prompt.

    The hop to HOST is an explicit ProxyCommand and not `-J`: measured 2026-12-18 (OpenSSH
    10.x, `ssh -vv -J`), -J builds its own `ssh -l <user> -W ... <host>` and passes on none of
    -i / -o, so the dedicated key would never reach the first hop."""
    key = _plain("relay key", relay_key)
    kh = _plain("known_hosts", known_hosts)
    hop = shlex.join(["ssh", "-i", key, "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
                      "-o", "StrictHostKeyChecking=accept-new", "-o", f"UserKnownHostsFile={kh}",
                      "-o", "ServerAliveInterval=15", "-W", "%h:%p", _plain("host", host)])
    return ["ssh", "-N", "-T", "-p", str(int(port)), "-i", key,
            "-o", f"ProxyCommand={hop}",
            "-o", "ExitOnForwardFailure=yes", "-o", "ServerAliveInterval=15",
            "-o", "ServerAliveCountMax=3", "-o", "IdentitiesOnly=yes",
            "-o", "StrictHostKeyChecking=accept-new",
            "-o", f"UserKnownHostsFile={kh}",
            "-o", f"HostKeyAlias={_plain('alias', alias)}",
            "-R", f"{_abs_path('guest socket', guest_sock)}:{_abs_path('home socket', home_sock)}",
            f"{_plain('guest user', guest_user)}@127.0.0.1"]


def _unit_word(word: str) -> str:
    """One word of an ExecStart= line: systemd splits on spaces and expands % and $."""
    t = _no_control("unit word", word).replace("\\", "\\\\").replace('"', '\\"').replace("%", "%%").replace("$", "$$")
    return t if re.fullmatch(r"[A-Za-z0-9_@%+=:,./$-]+", t) else f'"{t}"'


def _unit_line(*words: str) -> str:
    return " ".join(_unit_word(w) for w in words)


def relay_unit_text(*, relay_bin: str, claude_bin: str, sock: str, creds: str, lock: str,
                    allow: str = "") -> str:
    """The relay as a service on the operator's machine (spec §4): no --parent-pid, so it
    serves until stopped, on a socket under a directory only the operator can enter. allow
    (`relay up --allow`) adds requests to the ones the relay sends on by default; the relay
    checks its form and refuses to start on a bad one."""
    sock_dir = os.path.dirname(_abs_path("relay socket", sock))
    if sock_dir in ("", "/"):
        die(f"relay: socket {sock!r} needs a directory of its own")
    return ("[Unit]\n"
            "Description=kvm-runner relay: the agent login's relay, on a private unix socket\n"
            "\n[Service]\n"
            f"ExecStartPre={_unit_line('/usr/bin/install', '-d', '-m', '0700', sock_dir)}\n"
            f"ExecStart={_unit_line(relay_bin, 'relay', '--kind', 'claude', '--socket', sock, '--upstream', RELAY_UPSTREAM, '--credentials', creds, '--agent-bin', claude_bin, '--lock', lock, *(('--allow', allow) if allow else ()))}\n"
            "Restart=always\nRestartSec=3\n"
            "\n[Install]\nWantedBy=default.target\n")


def tunnel_unit_text(*, name: str, argv: list[str]) -> str:
    if not _RELAY_TAG.fullmatch(name):
        die(f"relay: guest name {name!r} must be letters, digits, '.', '_' or '-'")
    return ("[Unit]\n"
            f"Description=kvm-runner relay tunnel to {name}: a reverse unix-socket forward\n"
            "\n[Service]\n"
            f"ExecStart={_unit_line(*argv)}\n"
            "Restart=always\nRestartSec=5\n"
            "\n[Install]\nWantedBy=default.target\n")


def relay_env_text(text: str) -> str:
    """The `.env` file the guest is given: exactly the two plain variables, and nothing else
    can pass, so a token handed to this by mistake is refused rather than written."""
    lines = [l for l in text.splitlines() if l.strip()]
    for l in lines:
        name, eq, value = l.partition("=")
        if name not in RELAY_ENV_NAMES or not eq or not _RELAY_ENV_VALUE.fullmatch(value):
            die(f"relay: {l.split('=')[0]!r} cannot go into the guest's relay env "
                f"(only {', '.join(RELAY_ENV_NAMES)}, with plain values)")
    return "".join(l.strip() + "\n" for l in lines)


# Shell helpers shared by the guest script and the HOST script: line editing that keeps a file's
# inode and mode, deletes it when nothing is left, and never touches a line it did not add.
_SH_LINE_HELPERS = (
    # drop_exact FILE LINE: delete the lines that are exactly LINE, in place, and delete the file
    # when nothing is left of it.
    'drop_exact() {\n'
    '  [ -f "$1" ] && grep -qxF -- "$2" "$1" || return 0\n'
    '  t=$(mktemp); { grep -vxF -- "$2" "$1" || true; } > "$t"; cat "$t" > "$1"; rm -f "$t"\n'
    '  [ -s "$1" ] || rm -f "$1"\n'
    '}\n'
    # drop_prefix FILE PREFIX: delete the lines that start with PREFIX (a plain name here).
    'drop_prefix() {\n'
    '  [ -f "$1" ] || return 0\n'
    '  t=$(mktemp); { grep -v -- "^$2" "$1" || true; } > "$t"; cat "$t" > "$1"; rm -f "$t"\n'
    '}\n'
    # drop_tagged FILE TAG: delete the lines this tool wrote for TAG (they end in the marker
    # comment), whatever key options they carried, and the file when nothing is left of it.
    'drop_tagged() {\n'
    '  [ -f "$1" ] || return 0\n'
    '  t=$(mktemp); awk -v s=" kvm-runner-relay:$2" \'substr($0, length($0) - length(s) + 1) != s\' "$1" > "$t" || true\n'
    '  if cmp -s "$t" "$1"; then rm -f "$t"; return 0; fi\n'
    '  cat "$t" > "$1"; rm -f "$t"\n'
    '  [ -s "$1" ] || rm -f "$1"\n'
    '}\n'
    # append_line FILE LINE: add LINE as a line of its own, even to a file with no final newline.
    'append_line() {\n'
    '  { [ ! -s "$1" ] || [ -z "$(tail -c1 "$1")" ]; } || echo >> "$1"\n'
    "  printf '%s\\n' \"$2\" >> \"$1\"\n"
    '}\n')


def relay_guest_script(action: str, *, pub: str = "", env_text: str = "", sock: str = "",
                       agent_user: str = "") -> str:
    """The guest half of `relay up|down`, run in the guest by the internal `relay-guest`
    subcommand as the admin account. install: the key's line in authorized_keys (once),
    ~/.config/harness/relay-claude.env (0600) and the setting that names the tunnel's socket in
    sandbox.conf, all in the AGENT's home and owned by the agent (the tunnel logs in as it and
    the wrapper runs as it; that is `agent_user` when the admin account is another one, as
    with --no-agent-sudo), then the sshd drop-in, which needs root, and a reload. remove:
    exactly those; a line it did not add is not touched. Both are idempotent. The
    KVM_RUNNER_RELAY_* variables let a test run it without sudo and a real sshd; they are not
    set in the guest."""
    if action not in ("install", "remove"):
        die(f"relay: unknown guest action {action!r}")
    if not re.fullmatch(r"(/|~/)[A-Za-z0-9_@%+=,./-]+", sock or ""):
        die(f"relay: the guest socket {sock!r} must be absolute or ~/..., with plain characters")
    if agent_user and not re.fullmatch(r"[a-z_][a-z0-9_-]*", agent_user):
        die(f"relay: the agent user {agent_user!r} is not a plain account name")
    q = shlex.quote
    user_head = (
        "set -eu\n"
        f"LINE={q(relay_authorized_line(pub, tag='guest'))}\n"
        "TAG=guest\n"
        f"SETTING={q(RELAY_SETTING + '=' + sock)}\n"
        'AK=$HOME/.ssh/authorized_keys\n'
        'CONF=$HOME/.config/harness/sandbox.conf\n'
        'ENVF=$HOME/.config/harness/relay-claude.env\n'
        'SOCKP=${SETTING#*=}; case "$SOCKP" in "~/"*) SOCKP=$HOME/${SOCKP#\\~/} ;; esac\n'
        + _SH_LINE_HELPERS)
    if action == "install":
        user_body = (
            f"ENV_TEXT={q(relay_env_text(env_text))}\n"
            '[ -d "$HOME/.ssh" ] || { mkdir "$HOME/.ssh"; chmod 700 "$HOME/.ssh"; }\n'
            '[ -e "$AK" ] || { : > "$AK"; chmod 600 "$AK"; }\n'
            'grep -qxF -- "$LINE" "$AK" || { drop_tagged "$AK" "$TAG"; [ -e "$AK" ] || { : > "$AK"; chmod 600 "$AK"; }; append_line "$AK" "$LINE"; }\n'
            'mkdir -p "$HOME/.config/harness"\n'
            '( umask 077; printf %s "$ENV_TEXT" > "$ENVF" ); chmod 600 "$ENVF"\n'
            '[ -f "$CONF" ] || : > "$CONF"\n'
            'if ! grep -qxF -- "$SETTING" "$CONF"; then\n'
            f'  drop_prefix "$CONF" {RELAY_SETTING}=\n'
            '  append_line "$CONF" "$SETTING"\n'
            'fi\n'
            # sshd creates the socket but not the directory it lives in.
            'mkdir -p "$(dirname "$SOCKP")"\n')
        root_part = (
            'if [ ! -f "$DROPIN" ] || [ "$(cat "$DROPIN")" != "$(printf %s "$DROPIN_TEXT")" ]; then\n'
            '  printf %s "$DROPIN_TEXT" | $SUDO tee "$DROPIN" > /dev/null\n'
            '  eval "$RELOAD"\n'
            'fi\n')
    else:
        user_body = (
            'drop_tagged "$AK" "$TAG"\n'
            'drop_exact "$CONF" "$SETTING"\n'
            'rm -f "$ENVF"\n'
            # sshd leaves the -R socket behind when the tunnel closes; only a socket is ours.
            'if [ -S "$SOCKP" ]; then rm -f "$SOCKP"; fi\n')
        root_part = 'if [ -f "$DROPIN" ]; then $SUDO rm -f "$DROPIN"; eval "$RELOAD"; fi\n'
    return (
        "set -eu\n"
        'SUDO=${KVM_RUNNER_RELAY_SUDO-sudo}\n'
        'DROPIN_DIR=${KVM_RUNNER_RELAY_DROPIN_DIR:-/etc/ssh/sshd_config.d}\n'
        'RELOAD=${KVM_RUNNER_RELAY_RELOAD:-"$SUDO systemctl reload sshd || $SUDO systemctl reload ssh"}\n'
        f"AGENT={q(agent_user)}\n"
        f"DROPIN_TEXT={q(relay_sshd_dropin())}\n"
        f'DROPIN=$DROPIN_DIR/{RELAY_DROPIN_NAME}\n'
        f"USER_PART={q(user_head + user_body)}\n"
        'if [ -z "$AGENT" ] || [ "$(id -un)" = "$AGENT" ]; then sh -c "$USER_PART"\n'
        'else $SUDO -H -u "$AGENT" sh -c "$USER_PART"; fi\n'
        + root_part)


def relay_host_script(action: str, *, pub: str, tag: str, guest_port: int) -> str:
    """HOST's half: the one line (restricted, pinned to the guest's ssh port) in the operator's
    account's authorized_keys. Idempotent; `remove` deletes exactly the line `install` added,
    and the file too when nothing is left of it, so up then down leaves HOST as it was."""
    if action not in ("install", "remove"):
        die(f"relay: unknown HOST action {action!r}")
    head = ("set -eu\n"
            f"LINE={shlex.quote(relay_authorized_line(pub, tag=tag, guest_port=guest_port))}\n"
            f"TAG={shlex.quote(tag)}\n"
            'AK=$HOME/.ssh/authorized_keys\n' + _SH_LINE_HELPERS)
    if action == "install":
        return head + ('[ -d "$HOME/.ssh" ] || { mkdir "$HOME/.ssh"; chmod 700 "$HOME/.ssh"; }\n'
                       '[ -e "$AK" ] || { : > "$AK"; chmod 600 "$AK"; }\n'
                       'grep -qxF -- "$LINE" "$AK" || { drop_tagged "$AK" "$TAG"; [ -e "$AK" ] || { : > "$AK"; chmod 600 "$AK"; }; append_line "$AK" "$LINE"; }\n')
    return head + 'drop_tagged "$AK" "$TAG"\n'


def relay_probe_script(sock: str) -> str:
    """Does the tunnel's socket in the guest lead to a relay that answers? Run as the agent
    user, who owns the socket. 0 = a 200 from /__relay/health."""
    if not re.fullmatch(r"(/|~/)[A-Za-z0-9_@%+=,./-]+", sock or ""):
        die(f"relay: the guest socket {sock!r} must be absolute or ~/..., with plain characters")
    return (f"S={shlex.quote(sock)}\n"
            'case "$S" in "~/"*) S=$HOME/${S#\\~/} ;; esac\n'
            'if command -v curl >/dev/null 2>&1; then\n'
            '  exec curl -fsS --max-time 5 --unix-socket "$S" http://relay/__relay/health >/dev/null\n'
            'fi\n'
            "exec python3 -c 'import socket,sys\n"
            "s=socket.socket(socket.AF_UNIX); s.settimeout(5); s.connect(sys.argv[1])\n"
            's.sendall(b"GET /__relay/health HTTP/1.0\\r\\nHost: relay\\r\\n\\r\\n")\n'
            's.settimeout(5); d=s.recv(64)\n'
            "sys.exit(0 if d.startswith(b\"HTTP/1.\") and b\" 200 \" in d.split(b\"\\r\\n\")[0] else 1)' \"$S\"\n")


def cmd_relay_guest(args) -> int:
    """Internal (run on HOST by `relay up|down|status` through --on): the guest half. install and
    remove run as the guest's admin account; check asks as the agent. --env is the two plain
    variables as NAME=VALUE,NAME=VALUE."""
    if args.action == "check":
        return guest_sh(args, relay_probe_script(args.sock), check=False).returncode
    env_text = "".join(f"{item}\n" for item in args.env.split(",") if item)
    admin_sh(args, relay_guest_script(args.action, pub=args.pub, env_text=env_text,
                                      sock=args.sock, agent_user=GUEST_USER))
    return 0


# --- relay up | down | status: on the operator's machine --------------------------------
RELAY_UNIT = "kvm-runner-relay.service"


class RelayFx:
    """What `relay` does to the world, in one place: --dry-run prints these instead of doing
    them, and a test replaces them. A read-only command still runs under --dry-run."""

    def __init__(self, dry: bool = False):
        self.dry = dry

    def say(self, text: str) -> None:
        print(text, flush=True)

    def run(self, argv: list[str], *, stdin: str | None = None, check: bool = True,
            capture: bool = False, read_only: bool = False) -> subprocess.CompletedProcess:
        if self.dry and not read_only:
            self.say("would run: " + shlex.join(argv))
            if stdin:
                self.say("".join(f"    | {l}\n" for l in stdin.splitlines()).rstrip("\n"))
            return subprocess.CompletedProcess(argv, 0, "", "")
        return run(argv, stdin=stdin, check=check, capture=capture)

    def write(self, path: Path, text: str) -> bool:
        """Write path when it differs; True if it did (or would)."""
        if path.exists() and path.read_text() == text:
            return False
        if self.dry:
            self.say(f"would write {path}:\n" + "".join(f"    | {l}\n" for l in text.splitlines()).rstrip("\n"))
            return True
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
        return True

    def remove(self, path: Path) -> None:
        if not path.exists():
            return
        if self.dry:
            self.say(f"would remove {path}")
        else:
            path.unlink()

    def sleep(self, seconds: float) -> None:
        time.sleep(seconds)


class RelayPaths:
    """Where each piece lives on the operator's machine, and the tunnel's socket in the guest."""

    def __init__(self, args, fx: "RelayFx"):
        state = Path("~/.config/harness/kvm-runner").expanduser()
        # One key per guest: sshd stops at the FIRST line a key matches, so two guests behind one
        # HOST sharing a key would both be held to the first line's permitopen.
        self.key = Path(args.relay_key).expanduser() if args.relay_key else state / f"relay_ed25519-{args.name}"
        self.known_hosts = state / "relay_known_hosts"
        runtime = Path(os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}")
        self.home_sock = runtime / "kvm-runner-relay" / "relay.sock"
        # The lock the wrapper's own per-container relays take: the refresh token rotates on every
        # use, so every relay that may run `claude auth status` must serialise on one file.
        self.lock = runtime / f"harness-sandbox-relay-{os.getuid()}.lock"
        self.unit_dir = Path("~/.config/systemd/user").expanduser()
        self.relay_unit = self.unit_dir / RELAY_UNIT
        self.tunnel_unit = self.unit_dir / f"kvm-runner-tunnel-{args.name}.service"
        # The guest's account is the one HOST's login made it with, not this machine's.
        r = fx.run(["ssh", relay_need_on(args), "id", "-un"], capture=True, read_only=True)
        self.guest_user = (r.stdout or "").strip()
        if not re.fullmatch(r"[a-z_][a-z0-9_-]*", self.guest_user):
            die(f"relay: HOST did not name its account ({self.guest_user!r})")
        self.guest_sock = f"/home/{self.guest_user}/.run/relay-claude.sock"

    @property
    def tunnel_name(self) -> str:
        return self.tunnel_unit.name

    def other_tunnels(self) -> list[Path]:
        return [p for p in sorted(self.unit_dir.glob("kvm-runner-tunnel-*.service")) if p != self.tunnel_unit]


def relay_need_on(args) -> str:
    if not args.on:
        die("relay needs --on HOST: the login stays on THIS machine and the guest is on HOST "
            "(run on the machine that holds both, there is no hop to make and nothing to add to HOST)")
    return _plain("--on", args.on)


def relay_guest_run(args, fx: RelayFx, action: str, paths: RelayPaths, *, pub: str = "",
                    env: str = "", check: bool = True) -> subprocess.CompletedProcess:
    """The guest half, on HOST by the ordinary --on mechanism (this script is shipped and run
    there as `relay-guest`)."""
    argv = [sys.executable, str(Path(__file__).resolve()), "--on", args.on, "--name", args.name,
            "--port", str(args.port), "--ssh-key", args.ssh_key]
    if args.ssh_agent:
        argv.append("--ssh-agent")
    argv += ["relay-guest", action, "--sock", paths.guest_sock]
    if pub:
        argv += ["--pub", pub]
    if env:
        argv += ["--env", env]
    return fx.run(argv, check=check, read_only=(action == "check"))


def relay_host_run(args, fx: RelayFx, action: str, pub: str) -> None:
    """HOST's half, through the operator's usual ssh to HOST (a change to their account there)."""
    fx.run(["ssh", relay_need_on(args), "sh", "-s"],
           stdin=relay_host_script(action, pub=pub, tag=args.name, guest_port=args.port))


def relay_ensure_key(fx: RelayFx, paths: RelayPaths) -> str:
    pub_file = Path(str(paths.key) + ".pub")
    if not paths.key.exists():
        if not fx.dry:
            paths.key.parent.mkdir(parents=True, exist_ok=True)
        fx.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "kvm-runner-relay", "-f", str(paths.key)])
        if fx.dry:
            # Only so the HOST and guest texts can be shown: a real run makes the key first.
            return "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5THEKEYISMADEONAREALRUN00"
        fx.say(f"generated {paths.key}")
    return relay_pub(pub_file.read_text())


def relay_login_env(fx: RelayFx, creds: Path) -> str:
    """NAME=VALUE,NAME=VALUE of the two plain variables, from the login file on THIS machine
    (inject_auth.py prints only those); the file's contents go nowhere else."""
    r = fx.run([sys.executable, str(_SCRIPTS / "sandbox" / "inject_auth.py"), "claude",
                "--credentials", str(creds)], check=False, capture=True, read_only=True)
    if r.returncode != 0:
        die("relay: cannot read the login's plan: " + (r.stdout or "").strip())
    return ",".join(relay_env_text(r.stdout).splitlines())


def relay_unit_texts(args, paths: RelayPaths, claude: str, relay_bin: str, creds: Path) -> tuple[str, str]:
    relay = relay_unit_text(relay_bin=relay_bin, claude_bin=claude, sock=str(paths.home_sock),
                            creds=str(creds), lock=str(paths.lock), allow=args.allow)
    tunnel = tunnel_unit_text(name=args.name, argv=tunnel_ssh_argv(
        host=relay_need_on(args), port=args.port, relay_key=str(paths.key),
        known_hosts=str(paths.known_hosts), alias=f"kvm-runner-{args.name}", guest_user=paths.guest_user,
        guest_sock=paths.guest_sock, home_sock=str(paths.home_sock)))
    return relay, tunnel


def relay_systemctl(fx: RelayFx, *argv: str, check: bool = True) -> subprocess.CompletedProcess:
    return fx.run(["systemctl", "--user", *argv], check=check)


def relay_check_allow(args, fx: RelayFx, relay_bin: Path, unit: Path) -> None:
    """`--allow` is checked by the relay binary itself before the unit is written: a rule it
    refuses would make the shared relay exit on every start, and every guest would lose the
    provider. The same call, made without `--allow` too, refuses a binary that does not know
    `web-search=`: one built before the check of request bodies would forward them unread. The unit is one for every guest, so the latest `relay up` decides its rules; one
    that names none drops rules an earlier one wrote, which is said."""
    r = fx.run([str(relay_bin), "inject-allow-spec", args.allow or "", "web-search=on"],
               check=False, capture=True, read_only=True)
    if r.returncode != 0:
        why = (r.stdout or "").strip() or f"exit {r.returncode}"
        die(f"relay: --allow {args.allow or ''!r}: {why} (a {relay_bin.name} built before the rules or the check "
            f"of request bodies does not know this call: make helpers)")
    if not args.allow and unit.exists() and " --allow " in unit.read_text():
        fx.say("relay: the relay's unit carries --allow rules from an earlier `relay up`, and this one names none: "
               "they are dropped for every guest (pass --allow again to keep them)")


def relay_up(args, fx: RelayFx) -> int:
    relay_need_on(args)
    paths = RelayPaths(args, fx)
    creds = Path("~/.claude/.credentials.json").expanduser()
    if not creds.exists():
        die(f"relay: no login at {creds}: the relay serves THIS machine's login")
    claude = shutil.which("claude")
    if not claude:
        die("relay: no claude on PATH: the relay refreshes the login through it")
    relay_bin = _bin_dir(args) / "sandbox-connect-proxy"
    if not relay_bin.exists():
        die(f"relay: no {relay_bin} — run `make build` in {relay_bin.parent.parent}")
    relay_check_allow(args, fx, relay_bin, paths.relay_unit)
    env = relay_login_env(fx, creds)
    pub = relay_ensure_key(fx, paths)
    relay_host_run(args, fx, "install", pub)
    relay_guest_run(args, fx, "install", paths, pub=pub, env=env)
    relay_text, tunnel_text = relay_unit_texts(args, paths, os.path.abspath(claude),
                                               str(relay_bin.resolve()), creds)
    changed = {RELAY_UNIT: fx.write(paths.relay_unit, relay_text),
               paths.tunnel_name: fx.write(paths.tunnel_unit, tunnel_text)}
    if any(changed.values()):
        relay_systemctl(fx, "daemon-reload")
    for unit in (RELAY_UNIT, paths.tunnel_name):
        relay_systemctl(fx, "enable", "--now", unit)
        if changed[unit]:
            relay_systemctl(fx, "restart", unit)  # enable --now does not restart a running unit
    if fx.dry:
        fx.say("would check that the tunnel's socket answers in the guest")
        return 0
    for _ in range(20):
        if relay_guest_run(args, fx, "check", paths, check=False).returncode == 0:
            fx.say(f"relay: {paths.guest_sock} in the guest reaches the relay")
            return 0
        fx.sleep(1)
    die(f"relay: {paths.guest_sock} in the guest does not answer: `relay status`, and "
        f"`journalctl --user -u {paths.tunnel_name}`")


def relay_down(args, fx: RelayFx) -> int:
    relay_need_on(args)
    paths = RelayPaths(args, fx)
    failed: list[str] = []

    def step(what: str, fn) -> None:
        try:
            fn()
        except (subprocess.CalledProcessError, SystemExit) as exc:
            failed.append(what)
            print(f"relay: {what} failed ({exc}); going on", file=sys.stderr)

    step("stop the tunnel", lambda: relay_systemctl(fx, "disable", "--now", paths.tunnel_name, check=False))
    fx.remove(paths.tunnel_unit)
    if not paths.other_tunnels():
        step("stop the relay", lambda: relay_systemctl(fx, "disable", "--now", RELAY_UNIT, check=False))
        fx.remove(paths.relay_unit)
    relay_systemctl(fx, "daemon-reload", check=False)
    if Path(str(paths.key) + ".pub").exists():
        pub = relay_pub(Path(str(paths.key) + ".pub").read_text())
        step("remove the guest's side", lambda: relay_guest_run(args, fx, "remove", paths, pub=pub))
        step("remove the line from HOST", lambda: relay_host_run(args, fx, "remove", pub))
    else:
        print(f"relay: no key at {paths.key}: nothing was added to HOST or the guest by it "
              "(`--relay-key` names it when `up` was given one)", file=sys.stderr)
    if failed:
        die("relay down: " + ", ".join(failed) + " did not complete; run it again once they can")
    return 0


def relay_status(args, fx: RelayFx) -> int:
    relay_need_on(args)
    paths = RelayPaths(args, fx)
    for unit in (RELAY_UNIT, paths.tunnel_name):
        r = fx.run(["systemctl", "--user", "is-active", unit], check=False, capture=True, read_only=True)
        fx.say(f"{unit}: {(r.stdout or '').strip() or 'unknown'}")
    relay_bin = _bin_dir(args) / "sandbox-connect-proxy"
    h = fx.run([str(relay_bin), "relay-health", "--socket", str(paths.home_sock)],
               check=False, capture=True, read_only=True)
    fx.say(f"relay answers here ({paths.home_sock}): {'yes' if h.returncode == 0 else 'NO'}")
    g = relay_guest_run(args, fx, "check", paths, check=False)
    fx.say(f"the guest's {paths.guest_sock} reaches the relay: {'yes' if g.returncode == 0 else 'NO'}")
    j = fx.run(["journalctl", "--user", "-u", RELAY_UNIT, "-n", "300", "-o", "cat", "--no-pager"],
               check=False, capture=True, read_only=True)
    ran = [l for l in (j.stdout or "").splitlines() if "auth status" in l]
    fx.say("the login was last refreshed: " + (ran[-1] if ran else "not in the last 300 log lines"))
    return 0


def cmd_relay(args, fx: RelayFx | None = None) -> int:
    fx = fx or RelayFx(dry=args.dry_run)
    return {"up": relay_up, "down": relay_down, "status": relay_status}[args.rcmd](args, fx)


def main() -> int:
    ap = argparse.ArgumentParser(prog="kvm-runner.py", add_help=True,
                                 # --on, --bin-dir and --ssh-key are rewritten by their full
                                 # spelling for the remote run; an abbreviation would not be
                                 allow_abbrev=False)
    ap.add_argument("--name", default="kvm-ebpf", help="guest name; also the runner's --hostname")
    ap.add_argument("--port", type=int, default=2222, help="host-side ssh forward port")
    ap.add_argument("--ssh-key", default=DEFAULT_SSH_KEY,
                    help="key for the guest; generated if absent (default: %(default)s)")
    ap.add_argument("--agent", default="claude",
                    help="agent preset name(s) (scripts/agent_presets.py), comma-separated: one "
                         "runner carries them all, the first being the default profile "
                         "(e.g. claude,bash)")
    ap.add_argument("--slot", default="",
                    help="slot label for this guest's pid/log files (default: the agent name). "
                         "Slots share the guest's hostname and are told apart by profile.")
    ap.add_argument("--roots", default="", help="guest-side repo root the slot serves")
    ap.add_argument("--on", default="", metavar="HOST",
                    help="run this subcommand on HOST (anything ssh takes): the script and what "
                         f"it reads are shipped to {SHIP_DIR_SHOWN} there and run there. --ssh-key and "
                         "--share then name paths ON HOST; --bin-dir and --agent-bin name files "
                         "on THIS machine, which are shipped")
    ap.add_argument("--ssh-agent", action="store_true",
                    help="with --on: keep the guest's ssh key on THIS machine. Only the .pub is "
                         "shipped and the run is made with `ssh -A`, so HOST signs through your "
                         "ssh-agent (load the key with ssh-add; ssh-add -c asks on every use). "
                         "While the run lasts, root on HOST can use the agent")
    ap.add_argument("--bin-dir", default="",
                    help="harness bin/ to ship into the guest "
                         "(default: the MAIN checkout's, i.e. the build the rest of the fleet runs)")
    sub = ap.add_subparsers(dest="cmd", required=True)

    up = sub.add_parser("up", allow_abbrev=False, help="create (or start) the guest and wait for ssh")
    up.add_argument("--memory", type=int, default=4096)
    up.add_argument("--vcpus", type=int, default=2)
    up.add_argument("--disk", type=int, default=40, help="disk size in GiB")
    up.add_argument("--force", action="store_true",
                    help="attach a share even while a task is running on the guest "
                         "(it needs a reboot, which fails those tasks)")
    up.add_argument("--share", default="",
                    help="comma-separated HOST directories to expose over virtiofs, "
                         "mounted at the SAME path in the guest. An agent with root "
                         "in the guest can write them, so export one repo, not $HOME. "
                         "Commits made there land in the host's own .git, which is the "
                         "point: nothing to transfer, just push from the host.")
    up.add_argument("--image-url", default=DEFAULT_IMAGE_URL,
                    help=f"cloud image to import; cached in <state>/harness/{VM_SUBDIR}/ "
                         "under its basename (HOST's under --on)")
    up.add_argument("--no-agent-sudo", action="store_true",
                    help="the agent's user gets no sudo; a second account holds it and only "
                         "this script reaches it. Chosen when the guest is created (not for "
                         "eBPF work, which needs root); install packages with --packages, or "
                         "`ssh --admin`")
    up.add_argument("--timezone", default="",
                    help="the guest's time zone (e.g. UTC, Continent/City); default: the host's, "
                         "since the image is UTC")
    up.add_argument("--refresh-image", action="store_true",
                    help="re-fetch the image even when the cached copy exists "
                         "(a 'latest' URL is otherwise frozen at first use)")
    up.add_argument("--osinfo", default=DEFAULT_OSINFO,
                    help="virt-install --osinfo; must match --image-url")
    up.add_argument("--block-lan", action="store_true",
                    help="the guest may not open NEW connections into private, shared (CGNAT) or "
                         "link-local ranges: the host's LAN and a VPN's peers are out of reach. "
                         "Opt-in, because a guest whose runner dials a server on the LAN needs "
                         "that route (see --lan-allow). It stops the agent's own user; root in "
                         "the guest can remove the rules (--no-agent-sudo keeps root out). "
                         "Applied to an existing guest too.")
    up.add_argument("--lan-allow", default="",
                    help="with --block-lan: comma-separated addresses or CIDRs still reachable "
                         "(e.g. the harness server)")
    up.add_argument("--forward-runner", default="", metavar="ADDR:PORT",
                    help="forward ADDR:PORT on THIS machine to the guest's PORT, so a listening "
                         "runner elsewhere on the LAN can reach the guest's runner "
                         "(`runner up --listen PORT`). ADDR is one IPv4 address, never every "
                         "interface. On an existing guest the domain is redefined and restarted, "
                         "which is refused while a task runs")
    up.add_argument("--packages", default="",
                    help="comma-separated packages for cloud-init to install "
                         "(default: the Arch/pacman eBPF set; change it with a non-Arch image)")

    pv = sub.add_parser("provision", allow_abbrev=False, help="push binaries, settle auth, seed the lab repo")
    pv.add_argument("--agent-bin", default="", help="host path to the agent binary (default: from PATH)")
    pv.add_argument("--auth", choices=("none", "token"), default="none",
                    help="none (default): the guest holds its own login, done once "
                         "inside it and persistent. token: install --token-file and "
                         "export it to the slot instead.")
    pv.add_argument("--token-file", default="~/.config/harness/sandbox-claude-token",
                    help="the token --auth token installs")

    sb = sub.add_parser("sandbox", allow_abbrev=False, help="make the guest able to run the podman sandbox "
                                        "(packages, kit, image, agent binary; no login)")
    sb.add_argument("--agent-bin", default="",
                    help="path to the default agent's binary (default: from PATH)")

    rn = sub.add_parser("runner", allow_abbrev=False, help="start/stop the agent-runner in the guest")
    rnsub = rn.add_subparsers(dest="rcmd", required=True)
    rup = rnsub.add_parser("up", allow_abbrev=False)
    rup.add_argument("--server-cid", default="", help="dial this server (default: $HARNESS_SERVER_CID)")
    rup.add_argument("--listen", type=int, default=0, metavar="PORT",
                     help="instead of dialing out, listen on PORT in the guest for the SERVER to "
                          "dial (it needs --server-pubkey-file; reach the port with `up "
                          "--forward-runner`, register with `harness-cli server dial-runner "
                          "--via <a registered listening runner>` once, or `runner dial add "
                          "--via-record <its record id>` to keep it). For a guest whose site lets "
                          "nothing back out")
    rup.add_argument("--server-pubkey-file", default="", metavar="FILE",
                     help="with --listen: the server's PUBLIC key (default: "
                          "$HARNESS_SERVER_PUBKEY_FILE); a path on the machine the script runs on, "
                          "copied to the guest")
    rup.add_argument("--max-tasks", type=int, default=1,
                     help="written to the roots file as max_tasks; edit the file later to change "
                          "it without a restart")
    rup.add_argument("--rewrite-roots", action="store_true",
                     help="replace an existing roots file with one made from --roots / "
                          "--max-tasks (default: keep it, since it may have been edited)")
    rup.add_argument("--no-worktree", action="store_true",
                     help="run tasks in the bound repo path instead of a per-task worktree")
    rup.add_argument("--term", default="xterm-256color",
                     help="TERM for the slot, inherited by every agent it spawns "
                          "(without one the agent renders monochrome)")
    rnsub.add_parser("down", allow_abbrev=False)
    rupd = rnsub.add_parser("update", allow_abbrev=False,
                            help="provision, then restart the slot's unit (a roots file's runner-update entry)")
    rupd.add_argument("--agent-bin", default="", help="as provision's")
    rupd.add_argument("--auth", choices=("none", "token"), default="none", help="as provision's")
    rupd.add_argument("--token-file", default="~/.config/harness/sandbox-claude-token", help="as provision's")

    # Internal: `relay up|down` runs it on HOST through --on. Not in the subcommand list.
    rg = sub.add_parser("relay-guest", allow_abbrev=False)
    rg.add_argument("action", choices=("install", "remove", "check"))
    rg.add_argument("--pub", default="", help="the tunnel key's public half (install, remove)")
    rg.add_argument("--env", default="", help="NAME=VALUE,NAME=VALUE: the two plain variables")
    rg.add_argument("--sock", required=True, help="the tunnel's socket in the guest (absolute or ~/...)")

    rl = sub.add_parser("relay", allow_abbrev=False,
                        help="keep the agent's login on THIS machine: serve it to the guest's sandbox "
                             "through an ssh tunnel (needs --on HOST)")
    rl.add_argument("rcmd", choices=("up", "down", "status"))
    rl.add_argument("--relay-key", default="",
                    help="the tunnel's own ssh key on THIS machine, made if absent "
                         "(default ~/.config/harness/kvm-runner/relay_ed25519)")
    rl.add_argument("--dry-run", action="store_true",
                    help="print every command and file `up`/`down` would run or write; change nothing")
    rl.add_argument("--allow", default="",
                    help="'METHOD /PREFIX[,...]': requests the relay sends on with the login besides "
                         "its own (POST /v1/messages), for an endpoint a new claude calls (up)")
    sub.add_parser("status", allow_abbrev=False)
    sh = sub.add_parser("ssh", allow_abbrev=False)
    sh.add_argument("--admin", action="store_true",
                    help="log in as the account that may sudo (the agent's own user, "
                         "unless the guest was made with --no-agent-sudo)")
    sh.add_argument("rest", nargs=argparse.REMAINDER)
    sn = sub.add_parser("snapshot", allow_abbrev=False)
    sn.add_argument("--tag", default="")
    rv = sub.add_parser("revert", allow_abbrev=False)
    rv.add_argument("--tag", default="")
    rv.add_argument("--force", action="store_true",
                    help="revert even while a task is running on the guest")
    dn = sub.add_parser("down", allow_abbrev=False)
    dn.add_argument("--force", action="store_true",
                    help="take the guest down even while a task is running on it")
    ds = sub.add_parser("destroy", allow_abbrev=False)
    ds.add_argument("--force", action="store_true")

    args = ap.parse_args()
    check_on_flags(args)
    if args.cmd == "relay":
        # Not shipped and re-run on HOST as a whole: it runs where the login is. Its guest half
        # goes through --on as the internal relay-guest.
        return cmd_relay(args)
    if args.on:
        return cmd_on(args, sys.argv[1:])
    if args.cmd == "up":
        return cmd_up(args)
    if args.cmd == "provision":
        return cmd_provision(args)
    if args.cmd == "sandbox":
        return cmd_sandbox(args)
    if args.cmd == "runner":
        if args.rcmd == "update":
            return cmd_runner_update(args)
        return cmd_runner_up(args) if args.rcmd == "up" else cmd_runner_down(args)
    if args.cmd == "relay-guest":
        return cmd_relay_guest(args)
    if args.cmd == "status":
        return cmd_status(args)
    if args.cmd == "ssh":
        rest = args.rest[1:] if args.rest[:1] == ["--"] else args.rest
        return cmd_ssh(args, rest)
    if args.cmd == "snapshot":
        return cmd_snapshot(args)
    if args.cmd == "revert":
        return cmd_revert(args)
    if args.cmd == "down":
        return cmd_down(args)
    if args.cmd == "destroy":
        return cmd_destroy(args)
    die(f"unhandled subcommand {args.cmd}")


if __name__ == "__main__":
    raise SystemExit(main())
