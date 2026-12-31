#!/usr/bin/env python3
"""Stand up a throwaway server + runner from this checkout's bin/, for manual
verification and debugging.

Why this exists: several checks can only be done against a live harness —
interactive wake, TUI reconnect, "does the operator actually see this" — and
standing one up by hand has two traps that cost real time each rediscovery:

  1. A task shell inherits HARNESS_* from the harness that spawned it.
     HARNESS_AUTH_TICKET is a ticket for the LIVE server; against a dummy one
     it fails as `psk auth: psk: server rejected: BadTicket`, which reads like
     a PSK mistake rather than a stale-ticket one.
  2. It also inherits CLAUDE_CODE_* / CLAUDECODE / AI_AGENT. A claude spawned
     with those set decides it is a child session and silently disables
     transcript saving, so `--continue` / `--resume` find nothing.

Both are scrubbed here. Do not "simplify" that away.

The live fleet is never touched: loopback only, an ephemeral port, a fresh
operator secret and runner key, and a temp data dir that goes away on
teardown.

The WebUI is served from webui/ on disk (--webui-dir), not from the binary's
embedded copy: an embedded one is frozen at compile time, so a JS/wasm edit
would need `make build` plus a new instance before the browser saw it, and until
then the page looks like the change did not work.

`up` runs `make build` into this checkout's bin/ first. `--bin-dir DIR` builds
nothing and runs the binaries in DIR instead, only reading them: for a check of
what is already built (the main checkout's bin/), not of this tree's changes.
`up` then prints the commit they were built from, warns when that is not this
tree, and serves the WebUI embedded in them. Do not link bin/ to another
checkout for this: a build would write through the link, and make refuses it.

Usage:
  scripts/dummy-harness.py up [--agent claude|kiro|fake] [--model NAME] [--detach] [--name N] [--udp]
                              [--tls] [--known-psk] [--worktree] [--bin-dir DIR] [--server-arg=--flag ...]
                              [-- <extra agent-runner flags>]
  scripts/dummy-harness.py env  [--name N]   # print `export` lines for an instance
  scripts/dummy-harness.py down [--name N]

Flags after `--` go to agent-runner verbatim, appended last. The runner here
defaults to --no-worktree, which switches skill/settings injection OFF; add
`-- --force-inject-harness-settings` when the check needs them injected. A check
that needs a task to have its own `harness/<id>` branch and worktree (a worker
pool resumed task after task, a branch read to see where a worker stands) passes
`--worktree` instead: the root then keeps the runner's own default, worktrees on.
`-- --roots-file FILE` replaces that default root with the file's roots (the
dummy repo is then a root only if the file lists it). `-- --agents-file FILE`
does the same for the agents: none of the profiles below is passed.

--tls serves wss:// and an https:// WebUI with a throwaway self-signed
certificate for 127.0.0.1 (needs openssl); the instance's CID is then wss:.

--known-psk uses the operator PSK written in this script (KNOWN_PSK) instead of
a fresh random one, and `up` / `env` print the WebUI URL with it (WEBUI_URL).
The URL then carries no secret, so a browser check can be driven without
reading one.

--name lets independent instances coexist. That is not a nicety: checking
what a client does when its server restarts needs the window you are
watching through to live on a DIFFERENT server than the one you restart.
Run a `host` instance and a `target` instance, drive the client from a
session on `host`, and bounce `target`.

  # foreground (Ctrl-C to stop), real claude on the cheapest model:
  scripts/dummy-harness.py up

  # detached, then drive it:
  scripts/dummy-harness.py up --detach
  eval "$(scripts/dummy-harness.py env)"
  harness-cli --server-cid "$CID" ls
  scripts/dummy-harness.py down

Every instance gets a `bash` profile alongside the agent one. A one-shot
session opened on it (`harness-cli session new -d --oneshot --agent bash
--repo "$REPO" --prompt '...'`) runs its prompt as a shell command with that
task's HARNESS_* in the environment — which is how you exercise agent-side
commands (`harness-cli agent send`, inbox, …) without hand-minting a ticket.
The `fake` agent's --agent-oneshot-argv is what `--oneshot` runs for it. On Windows
that bash is Git for Windows' own, resolved to an absolute path: bare `bash`
there is the WSL launcher, which every such task dies inside. If none is found
`up` says so and ships no bash profile.

This is the canonical implementation; dummy-harness.sh is a thin wrapper, the
same shape runner.sh and restart.sh already have. It is Python because the
shell version could not run on Windows at all — MSYS make dropped the Go
environment so `make build` failed, Git Bash's `-x` would not resolve `.exe`
so the binary check failed, and the rest (mktemp, /dev/urandom, kill -0, seq,
ss) was POSIX-shaped. Which mattered: the one check that has to happen on
Windows is the one this script exists to make repeatable.
"""

from __future__ import annotations

import argparse
import getpass
import importlib
import json
import os
import secrets
import shlex
import shutil
import socket
import subprocess
import sys
import tempfile
import time
from pathlib import Path, PurePath

sys.path.insert(0, str(Path(__file__).resolve().parent))
# The agents come from the preset table on purpose: a dummy instance
# that resolved its shell differently from a real runner would pass checks the
# thing it stands in for fails.
import agent_presets  # noqa: E402  (path set above)
import binpaths  # noqa: E402  (path set above)
import task_env  # noqa: E402  (path set above)
import daemon  # noqa: E402  (path set above)
import procutil  # noqa: E402  (path set above)

REPO_ROOT = Path(__file__).resolve().parent.parent

# Every text read/write below names its encoding, and that is load-bearing
# rather than defensive style. Python's default for read_text/write_text and for
# subprocess text mode is the LOCALE codec, which on a Japanese Windows install
# is cp932 — and this file's own text contains U+2014, so writing the fake agent
# died outright there. The same default silently covers the state file `down`
# reads its pids back out of, i.e. the one file whose loss leaves a server and a
# runner alive with nothing recorded to kill them by.

def scrub_own_env() -> None:
    """Drop the module docstring's two families from THIS process, so
    everything it starts inherits a clean environment without each spawn having
    to remember to filter. The names live in task_env, shared with every other
    script that stands up its own harness."""
    task_env.scrub_task_env()


def survive_undisplayable_output() -> None:
    """Same locale-codec default as the file I/O above, reaching the streams.

    `print(__doc__)` is the no-subcommand usage path and the docstring holds
    U+2014, so on a cp932 console a bare invocation answered with a traceback
    instead of the usage. Encoding is left alone — whoever reads these streams
    decodes with their own codec, and forcing UTF-8 would mangle a non-ASCII
    temp path in the `export` lines. Only the error policy changes, so an
    undisplayable character costs one glyph rather than the whole message.
    """
    for stream in (sys.stdout, sys.stderr):
        try:
            stream.reconfigure(errors="replace")  # type: ignore[union-attr]
        except (AttributeError, OSError, ValueError):
            pass


def die(msg: str) -> "NoReturn":  # type: ignore[valid-type]
    print(f"dummy-harness: {msg}", file=sys.stderr)
    raise SystemExit(1)


def setup_err(msg: str) -> "NoReturn":  # type: ignore[valid-type]
    print(f"dummy-harness: SETUP: {msg}", file=sys.stderr)
    raise SystemExit(2)


def tmp_root() -> Path:
    """The directory instances and state files live under.

    NOT tempfile.gettempdir(), and the reason is a bug this had: gettempdir()
    consults TMPDIR, then TEMP, then TMP — and `env` exports TMP as the
    INSTANCE's directory. So one `eval "$(dummy-harness.py env)"` in a shell
    made every later call in that shell resolve its state directory inside the
    instance, `down` reported "nothing to stop", and a server and runner were
    left running with their state file orphaned. The shell version was immune
    only because it read ${TMPDIR:-/tmp} and never TMP.

    Reading a variable this script also EXPORTS is the whole trap, so the root
    is resolved from one it does not.
    """
    if os.name == "nt":
        return Path(os.environ.get("TEMP") or tempfile.gettempdir())
    return Path(os.environ.get("TMPDIR") or "/tmp")


def state_dir() -> Path:
    # getpass.getuser() rather than the shell's `id -u`, which has no Windows
    # equivalent. The name only has to separate users sharing a temp dir.
    return tmp_root() / f"harness-dummy-{getpass.getuser()}"


def state_path(name: str) -> Path:
    return state_dir() / f"{name}.json"


def pick_port() -> int:
    s = socket.socket()
    try:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])
    finally:
        s.close()


def listening(port: int) -> bool:
    """Connect rather than parse `ss -ltn`, which does not exist on Windows and
    tells us less: a successful connect is the property actually wanted."""
    try:
        with socket.create_connection(("127.0.0.1", port), timeout=0.25):
            return True
    except OSError:
        return False


def go_env_for_make() -> dict[str, str]:
    """The environment to run `make build` under.

    On Windows the MSYS make that ships with Git for Windows does not pass the
    Go environment through to its recipes, so `make build` dies with "module
    cache not found: neither GOMODCACHE nor GOPATH is set" even when the parent
    shell has them. Resolving them from `go env` and setting them explicitly in
    the child's environment fixes it at the point where this script actually has
    control, which a wrapper shell does not.
    """
    env = daemon._clean_child_env()
    for key in ("GOPATH", "GOMODCACHE", "GOCACHE"):
        if env.get(key):
            continue
        try:
            out = subprocess.run(
                ["go", "env", key], capture_output=True, text=True,
                encoding="utf-8", errors="replace", timeout=30,
            )
        except (OSError, subprocess.SubprocessError):
            continue
        val = out.stdout.strip()
        if out.returncode == 0 and val:
            env[key] = val
    return env


def build() -> None:
    # make build, not go build: harness-server embeds webui/static/main.wasm and
    # refuses to start without it. A server that never starts makes every
    # subsequent check trivially "pass", which is worse than a loud failure.
    env = go_env_for_make()
    # The same values also go on the command line: make exports command-line
    # variables to its recipes, which is a second route to the recipe on a make
    # that ignores the inherited environment.
    overrides = [f"{k}={env[k]}" for k in ("GOPATH", "GOMODCACHE") if env.get(k)]
    proc = subprocess.run(
        ["make", "build", *overrides],
        cwd=str(REPO_ROOT),
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    if proc.returncode != 0:
        sys.stderr.write(proc.stdout[-2000:])
        sys.stderr.write(proc.stderr[-2000:])
        setup_err("make build failed")
    require_binaries("after make build")


def require_binaries(when: str) -> None:
    for name in ("harness-server", "agent-runner", "harness-cli"):
        path = daemon.bin_path(name)
        if not daemon._binary_is_executable(path):
            setup_err(f"{path} missing {when}")


def use_binaries(bin_dir: str) -> None:
    """Run the binaries in bin_dir, building nothing (--bin-dir)."""
    daemon.BIN_DIR = binpaths.BIN_DIR = Path(bin_dir).expanduser().resolve()
    # The preset table takes its helpers' paths (the stream adapter, the
    # transcript helper) from binpaths once, when it is imported.
    importlib.reload(agent_presets)
    require_binaries("in --bin-dir")
    out = subprocess.run(
        [str(daemon.bin_path("harness-cli")), "version", "--json"],
        capture_output=True, text=True, encoding="utf-8", errors="replace",
    )
    try:
        built = json.loads(out.stdout)
    except ValueError:
        built = {}
    git = ["git", "-C", str(REPO_ROOT)]
    head = subprocess.run([*git, "rev-parse", "HEAD"], capture_output=True, text=True).stdout.strip()
    changed = subprocess.run([*git, "status", "--porcelain", "--untracked-files=no"],
                             capture_output=True, text=True).stdout.strip()
    rev = str(built.get("revision") or "")
    print(f"dummy-harness: built nothing; running {daemon.BIN_DIR}, commit {rev[:12] or 'unknown'}"
          f"{'+dirty' if built.get('modified') else ''}")
    if why := not_this_tree(rev, bool(built.get("modified")), head, bool(changed)):
        print(f"dummy-harness: WARNING: these binaries may not be this tree's code: {why}", file=sys.stderr)


def not_this_tree(rev: str, dirty: bool, head: str, changed: bool) -> str:
    """Why binaries built from rev may differ from this tree at head; "" when
    both are the one commit, unmodified."""
    if not rev:
        return "they do not say which commit they were built from"
    if rev != head:
        return f"this tree is at {head[:12]}"
    if dirty:
        return "they were built from a tree with uncommitted changes"
    if changed:
        return "this tree has uncommitted changes"
    return ""


FAKE_AGENT = '''\
"""Deterministic stand-in for claude: emits claude's stream-json shapes with
pauses, for checks that must not depend on a model or a network.

Python rather than the /bin/sh it used to be, so the `fake` agent works on every
platform this script does. It ignores its arguments on purpose — the point is a
fixed, inspectable transcript, not an agent."""
import sys, time

def emit(s):
    sys.stdout.write(s + "\\n")
    sys.stdout.flush()

emit('{"type":"system","subtype":"init","session_id":"dummy-session"}')
time.sleep(1)
emit('{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"echo hi"}}]}}')
time.sleep(1)
emit('{"type":"user","message":{"content":[{"type":"tool_result","content":"hi"}]}}')
emit('{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}')
emit('{"type":"result","subtype":"success","duration_ms":2000,"total_cost_usd":0}')
'''


def spawn(args: list[str], log: Path) -> subprocess.Popen:
    """Start a child with its output to log, in its own process group so a
    Ctrl-C in this terminal does not reach it before `down` can tear it down in
    the right order."""
    fh = log.open("wb")
    kwargs: dict = {"stdout": fh, "stderr": subprocess.STDOUT, "env": os.environ.copy()}
    if os.name == "nt":
        kwargs["creationflags"] = subprocess.CREATE_NEW_PROCESS_GROUP
    else:
        kwargs["start_new_session"] = True
    return subprocess.Popen([str(a) for a in args], **kwargs)


def kill_pid(pid: int) -> None:
    """Terminate one process by PID, then kill it.

    By PID and never by name. The dummy runs the SAME binary names as the real
    fleet, so a name-matched kill on a developer machine takes the production
    runners with it — which has happened, and cost an afternoon. Recording the
    pids and killing only those makes that mistake unavailable rather than
    merely discouraged.
    """
    try:
        proc = procutil.Process(pid)
    except procutil.NoSuchProcess:
        return
    try:
        proc.terminate()
        proc.wait(timeout=5)
    except procutil.NoSuchProcess:
        return
    except procutil.Error:
        try:
            proc.kill()
        except procutil.Error:
            pass


def cmd_env(name: str) -> int:
    path = state_path(name)
    if not path.is_file():
        die(f"no instance (state file {path} missing); run 'up --detach' first")
    st = json.loads(path.read_text(encoding="utf-8"))
    # The scrub at the top of this script only cleans the script's own
    # environment; whoever evals this is a different shell (task_env).
    print(task_env.unset_line())
    # UDP_CID / RUNNER_CID are emitted too: `up --udp` puts the runner on the
    # UDP leg, and a client that must join it there — the direct data-plane
    # route refuses unless BOTH ends are on udp — has no other way to learn
    # the port, which is picked fresh per instance. Omitting them made --udp
    # reachable only by reading the state file by hand.
    for key in ("HARNESS_OPERATOR_PSK", "CID", "UDP_CID", "RUNNER_CID", "TMP", "BIN", "REPO",
                "SERVER_PID", "RUNNER_PID", "SERVER_PORT"):
        print(f"export {key}='{st[key]}'")
    if st.get("WEBUI_URL"):  # only a --known-psk instance has one
        print(f"export WEBUI_URL='{st['WEBUI_URL']}'")
    return 0


def cmd_down(name: str) -> int:
    path = state_path(name)
    if not path.is_file():
        print("dummy-harness: nothing to stop")
        return 0
    st = json.loads(path.read_text(encoding="utf-8"))
    for key in ("RUNNER_PID", "SERVER_PID"):
        pid = st.get(key)
        if pid:
            kill_pid(int(pid))
    tmp = st.get("TMP")
    if tmp and Path(tmp).is_dir():
        shutil.rmtree(tmp, ignore_errors=True)
    path.unlink(missing_ok=True)
    print("dummy-harness: stopped")
    return 0


def seed_runner_key(key_file: Path, data: Path, label: str) -> None:
    """Give the runner a key and enroll it BEFORE the server starts: the server
    reads <data>/runner-keys.json at startup, and a runner whose key it does not
    hold is refused not_enrolled. --print-pubkey creates the key file when it
    is absent and needs no other flag."""
    out = subprocess.run(
        [str(daemon.bin_path("agent-runner")), "--print-pubkey", "--runner-key-file", str(key_file)],
        check=True, capture_output=True, text=True,
    )
    pub = out.stdout.strip()
    rows = [{"key": pub, "label": label,
             "enrolled_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
             "enrolled_by": "operator"}]
    keys = data / "runner-keys.json"
    if keys.exists():
        rows = json.loads(keys.read_text(encoding="utf-8")) + rows
    keys.write_text(json.dumps(rows, indent=2) + "\n", encoding="utf-8")


def make_loopback_cert(tmp: Path) -> tuple[Path, Path]:
    """A throwaway self-signed pair for 127.0.0.1, for `up --tls`. Clients do
    not verify it (cli.ClientTLSConfig); a browser needs its warning clicked
    through once, or `thisisunsafe` typed on Chromium's interstitial."""
    openssl = shutil.which("openssl")
    if not openssl:
        setup_err("--tls needs openssl on PATH to mint a throwaway certificate")
    cert, key = tmp / "tls-cert.pem", tmp / "tls-key.pem"
    subprocess.run(
        [openssl, "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1",
         "-nodes", "-days", "1", "-subj", "/CN=harness-dummy",
         "-addext", "subjectAltName=IP:127.0.0.1",
         "-keyout", str(key), "-out", str(cert)],
        check=True, capture_output=True,
    )
    return cert, key


# --known-psk: an operator PSK written here, so it is not a secret. With it a
# WebUI URL for the instance can be built (and handed to a browser) without
# reading a credential, which an agent's permission check rightly refuses to do
# for a real one and cannot tell apart from a dummy's. The instance still
# listens on loopback only and is gone on `down`; the cost is that another
# local user could log in to it while it runs.
KNOWN_PSK = "dummy-not-a-secret"


def operator_psk(known: bool) -> str:
    """The instance's operator secret: KNOWN_PSK, or a fresh random one."""
    if known:
        return KNOWN_PSK
    return "dummy-" + secrets.token_urlsafe(12).replace("-", "").replace("_", "")


def webui_url(port: int, tls: bool, psk: str) -> str | None:
    """The WebUI URL with the PSK in its fragment — only for KNOWN_PSK, so a
    random secret is never printed."""
    if psk != KNOWN_PSK:
        return None
    return f"{'https' if tls else 'http'}://127.0.0.1:{port}/#psk={psk}"


def registered_repo(repo: PurePath) -> str:
    """*repo* as the runner registers it, which is the form `--repo` must
    match verbatim: agent-runner sends its roots '/'-separated on every OS
    (runner/roots.go, cleanRoot). The backslash form a Windows Path prints is
    refused no_runner_for_repo."""
    return repo.as_posix()


def default_root_args(repo: Path, extra: list[str], worktree: bool = False) -> list[str]:
    """The runner's root: the dummy repo, worktree-less by default (`worktree`
    gives every task its own harness/<id> checkout, as the live fleet's roots
    do) — unless the flags after `--` name a roots file, which agent-runner
    refuses beside --roots / --no-worktree. The file then decides every root,
    the dummy repo included only if it lists it."""
    for a in extra:
        if a.lstrip("-").split("=", 1)[0] == "roots-file":
            return []
    if worktree:
        return ["--roots", str(repo)]
    return ["--roots", str(repo), "--no-worktree"]


def names_agents_file(extra: list[str]) -> bool:
    """Whether the flags after `--` name an agents file: agent-runner refuses
    it beside any profile flag, so the instance then passes none of its own and
    the file decides every agent."""
    return any(a.startswith("-") and a.lstrip("-").split("=", 1)[0] == "agents-file" for a in extra)


def fake_agent_runner_args(fake: Path, python: str) -> list[str]:
    """The runner flags that make the `fake` agent a profile every launch path
    can use. agent-bin is the interpreter and the script leads every argv
    template, so the fake needs no shebang and no exec bit — which is what makes
    it work identically on Windows.

    The FRESH interactive template carries {prompt} on purpose: a decision
    (`issue decide`) and a schedule start a background run with a prompt, and a
    profile whose interactive template has no {prompt} ends that run `Failed`
    with `prompt_unsupported` — which is what the fake did before, so nothing
    that starts a task from an issue could be checked against it.

    The script's path is quoted: agent-runner splits a template with
    google/shlex, which takes a backslash as an escape, so an unquoted Windows
    path (C:\\Users\\...) reached the runner as C:Users... and no task could
    start the fake there."""
    fake = shlex.quote(str(fake))
    return [
        "--agent-bin", python,
        "--agent-oneshot-argv", f"{fake} --output-format stream-json --verbose {{args}} -p {{prompt}}",
        "--agent-resume-oneshot-argv", f"{fake} --output-format stream-json --verbose {{args}} --continue -p {{prompt}}",
        "--agent-interactive-argv", f"{fake} {{args}} {{prompt}}",
        "--agent-resume-interactive-argv", f"{fake} {{args}} {{prompt}} --continue",
    ]


def cmd_up(name: str, agent: str, model: str, detach: bool, udp: bool, tls: bool,
           extra: list[str], server_args: list[str], known_psk: bool = False,
           worktree: bool = False, bin_dir: str = "") -> int:
    if agent not in ("claude", "kiro", "fake"):
        die(f"unknown --agent: {agent} (want claude, kiro or fake)")

    if bin_dir:
        use_binaries(bin_dir)
    else:
        build()

    path = state_path(name)
    if path.is_file():
        die(f"an instance is already recorded at {path}; run 'down' first")
    state_dir().mkdir(parents=True, exist_ok=True)

    tmp = Path(tempfile.mkdtemp(prefix="harness-dummy.", dir=str(tmp_root())))
    port = pick_port()
    udp_port = pick_port()
    # The operator secret: what this instance's harness-cli proves.
    psk = operator_psk(known_psk)
    cid = f"{'wss' if tls else 'ws'}:127.0.0.1:{port}-*"
    # --udp points the RUNNER at the UDP leg while the client keeps the ws one,
    # which is the mixed-transport pair the live fleet actually has: a udp TUI
    # against ws runners, or a ws WebUI against udp runners. The data plane has
    # to negotiate a packet size for those, and nothing else here exercises it.
    runner_cid = f"udp:127.0.0.1:{udp_port}-*" if udp else cid

    repo = tmp / "repo"
    data = tmp / "data"
    repo.mkdir(parents=True)
    data.mkdir(parents=True)
    if tls:
        cert, key = make_loopback_cert(tmp)
        server_args = server_args + ["--tls-cert", str(cert), "--tls-key", str(key)]
    runner_key = tmp / "runner-key"
    seed_runner_key(runner_key, data, "dummy")
    subprocess.run(["git", "-C", str(repo), "init", "-q"], check=True)
    subprocess.run(
        ["git", "-C", str(repo), "-c", "user.email=dummy@example.invalid",
         "-c", "user.name=dummy", "commit", "-q", "--allow-empty", "-m", "dummy repo"],
        check=True,
    )

    # --webui-dir by DEFAULT, unlike the flag's own default of "serve the
    # embedded copy". An embedded WebUI is frozen at the server binary's compile
    # time, so a JS/wasm edit reaches a dummy only after `make build` AND a fresh
    # instance — and until then the browser shows the OLD page, which reads as
    # "my change did not work" rather than "you are looking at last build's
    # assets". That is the one class of change this script exists to check and
    # the one it silently could not, so the default is inverted here.
    #
    # It is placed BEFORE server_args so an explicit
    # --server-arg=--webui-dir=... still wins: Go's flag package keeps the last
    # occurrence. With --bin-dir the embedded copy is the right one: webui/ here
    # is another tree's page, and a fresh worktree has no main.wasm at all.
    webui = [] if bin_dir else ["--webui-dir", str(REPO_ROOT / "webui")]
    server = spawn(
        [daemon.bin_path("harness-server"), "--listen", f"127.0.0.1:{port}",
         "--udp-listen", f"127.0.0.1:{udp_port}",
         *webui,
         "--operator-psk", psk, "--data-dir", str(data)] + server_args,
        tmp / "server.log",
    )
    for _ in range(40):
        if listening(port):
            break
        time.sleep(0.25)
    if not listening(port):
        sys.stderr.write(
            (tmp / "server.log").read_text(encoding="utf-8", errors="replace")[:2000]
        )
        kill_pid(server.pid)
        setup_err(f"server never listened on {port}")

    # --max-tasks 4, not the default 1: an interactive session holds a slot for
    # its whole life, so with one slot every follow-up task sits Queued forever
    # and the symptom is silence, not an error.
    runner_args: list[str] = [
        str(daemon.bin_path("agent-runner")),
        "--server-cid", runner_cid, "--runner-key-file", str(runner_key),
        *default_root_args(repo, extra, worktree),
        "--max-tasks", "4",
    ]
    # No profile at all beats one that registers and then fails per task: an
    # absent `bash` agent is rejected at session open with a name you can act on,
    # where a WSL launcher answers with a namespace error about a path nobody
    # asked for. Said at `up` time because that is when it can still be fixed.
    bash = agent_presets.bash_bin()
    own_agents = not names_agents_file(extra)
    if not own_agents:
        pass
    elif bash:
        # The preset table's own profile, not a copy: the dummy must launch the
        # agents the way a real runner does, or it passes checks they fail.
        runner_args += ["--agent-profiles", agent_presets.agent_profiles_json(["bash"])]
    else:
        sys.stderr.write(
            "dummy-harness: no POSIX bash found (Git for Windows not installed?). "
            "This instance has no 'bash' profile, so the agent-side hands "
            "documented in the dummy-harness skill are unavailable on it.\n"
        )
    if not own_agents:
        pass
    elif agent == "claude":
        # Expanded from the preset table, exactly as `runner.sh up --agents
        # claude` does. The hand-copied argv this replaced had drifted: it
        # lacked the event-stream adapter, so every stream task on a claude
        # dummy failed with "no stream adapter configured".
        runner_args += agent_presets.expand_agents_preset("claude", [])
        runner_args += ["--agent-args", f"--model {model}"]
    elif agent == "kiro":
        # The kiro preset as `runner.sh up --agents kiro` expands it: the
        # host's kiro-cli and its own login, so it costs that account's
        # credits. --model is claude's and is not passed.
        runner_args += agent_presets.expand_agents_preset("kiro", [])
    else:
        fake = tmp / "fake-claude.py"
        fake.write_text(FAKE_AGENT, encoding="utf-8")
        runner_args += fake_agent_runner_args(fake, sys.executable)
    runner_args += extra

    runner = spawn(runner_args, tmp / "runner.log")

    os.environ["HARNESS_OPERATOR_PSK"] = psk
    registered = False
    for _ in range(40):
        if runner.poll() is not None:
            break
        out = subprocess.run(
            [str(daemon.bin_path("harness-cli")), "--server-cid", cid, "ls"],
            capture_output=True, text=True, encoding="utf-8", errors="replace",
        )
        if "agent=" in out.stdout:
            registered = True
            break
        time.sleep(0.25)
    if not registered:
        sys.stderr.write(
            (tmp / "runner.log").read_text(encoding="utf-8", errors="replace")[-2000:]
        )
        kill_pid(runner.pid)
        kill_pid(server.pid)
        setup_err("runner never registered")

    # JSON rather than shell `export` lines, because `down` reads it too and a
    # state file that only a POSIX shell can parse is how this script came to be
    # unusable on the platform it was most needed on. cmd_env renders the export
    # lines from it, so consumers are unchanged.
    path.write_text(json.dumps({
        "HARNESS_OPERATOR_PSK": psk,
        "CID": cid,
        "TMP": str(tmp),
        "BIN": str(daemon.BIN_DIR),
        "REPO": registered_repo(repo),
        "SERVER_PID": server.pid,
        "RUNNER_PID": runner.pid,
        "SERVER_PORT": port,
        "UDP_CID": f"udp:127.0.0.1:{udp_port}-*",
        "RUNNER_CID": runner_cid,
        "WEBUI_URL": webui_url(port, tls, psk) or "",
    }, indent=2), encoding="utf-8")

    me = Path(__file__).name
    print(f"dummy-harness: up  name={name}  agent={agent}  port={port}  tls={tls}  repo={registered_repo(repo)}")
    print(f"dummy-harness: eval \"$(scripts/{me} env)\" to drive it; 'scripts/{me} down' to stop")
    if url := webui_url(port, tls, psk):
        print(f"dummy-harness: webui {url}")

    if detach:
        return 0
    print("dummy-harness: foreground; Ctrl-C to stop")
    try:
        while server.poll() is None:
            time.sleep(2)
    except KeyboardInterrupt:
        pass
    return cmd_down(name)


def main(argv: list[str]) -> int:
    survive_undisplayable_output()
    scrub_own_env()

    p = argparse.ArgumentParser(add_help=False)
    p.add_argument("sub", nargs="?", default="")
    p.add_argument("--name", default="default")
    p.add_argument("--agent", default="claude")
    p.add_argument("--model", default="claude-haiku-4-5-20251001")
    p.add_argument("--detach", "-d", action="store_true")
    # Same shape as netem-lab's: repeatable, and the "=" form is required for
    # anything starting with a dash or argparse reads it as a flag of its own.
    p.add_argument("--server-arg", action="append", default=[],
                   help="extra flag for harness-server; repeatable (use --server-arg=--flag)")
    p.add_argument("--udp", action="store_true",
                   help="run the runner over the UDP leg while the client keeps ws, "
                        "so the pair is mixed-transport (the server is dualstack either way)")
    p.add_argument("--tls", action="store_true",
                   help="serve wss:// + https:// with a throwaway self-signed cert (needs openssl)")
    p.add_argument("--known-psk", action="store_true",
                   help=f"use the published operator PSK {KNOWN_PSK!r} and print the WebUI URL")
    p.add_argument("--worktree", action="store_true",
                   help="give every task its own harness/<id> worktree (the default root is worktree-less)")
    p.add_argument("--bin-dir", default="",
                   help="build nothing and run the binaries in this directory, only reading them")
    # Everything after a literal `--` goes to agent-runner verbatim, appended
    # last so it overrides the defaults built above. Needed for runner flags this
    # script has no opinion about — e.g. --agentskills-dir, or
    # --force-inject-harness-settings to re-enable skill injection, which the
    # --no-worktree default otherwise switches off.
    if "--" in argv:
        cut = argv.index("--")
        argv, extra = argv[:cut], argv[cut + 1:]
    else:
        extra = []
    args, unknown = p.parse_known_args(argv)
    if unknown:
        die(f"unknown flag: {unknown[0]}")

    if args.sub == "up":
        return cmd_up(args.name, args.agent, args.model, args.detach, args.udp, args.tls, extra,
                      args.server_arg, known_psk=args.known_psk, worktree=args.worktree, bin_dir=args.bin_dir)
    if args.sub == "env":
        return cmd_env(args.name)
    if args.sub == "down":
        return cmd_down(args.name)
    print(__doc__)
    return 1


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
