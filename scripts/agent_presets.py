"""Built-in ``--agents`` preset expansion for ``scripts/runner.py``.

``KNOWN_AGENT_PRESETS`` below is the SINGLE SOURCE OF TRUTH for the
built-in agent presets' bin + argv-template + streamAdapter
shapes.
``.claude/commands/runner-up.md`` ("Codex preset details" / shell-sandbox
presets table) references this table by name and MUST NOT restate the
literal argv strings, so the doc and the code cannot diverge. This module
lets ``runner.py up --agents claude,codex`` expand to concrete
agent-runner flags without the caller hand-typing the JSON.

Every preset here MUST be verified against the real binary before being
added — inventing an argv would silently ship an unverified CLI invocation.
No preset exists for "gemini": the individual Code Assist tier it used is
discontinued and the installed CLI now fails at auth with
IneligibleTierError, so no invocation of it can be verified at all. Its
successor "agy" (Antigravity) is present instead, verified against 1.1.12.
``expand_agents_preset`` raises ``AgentsPresetError`` for any name not in
``KNOWN_AGENT_PRESETS``, telling the caller to pass ``--agent-profiles``
JSON directly instead.
"""

from __future__ import annotations

import json
import os
import shlex
import shutil
from pathlib import Path

from binpaths import bin_path  # not daemon: see binpaths.py (kvm-runner ships this file)


def bash_bin() -> str:
    """Absolute path to a POSIX bash, or "" if this machine has none.

    Never the bare name on Windows. `bash` on PATH there is
    C:\\Windows\\System32\\bash.exe, the WSL launcher, and the runner's
    exec.LookPath finds it: the profile registers, tasks spawn, and each one
    dies with `execvpe(/bin/bash) failed` inside a Linux namespace that has
    never seen this checkout. Observed on a Windows runner, not deduced.

    Git for Windows ships a real bash beside the git that a clone of this repo
    already required, so it is derived from there rather than searched for by
    name. POSIX bash on every platform rather than cmd on Windows, because the
    prompts are written once — in a skill, in a task spawned from Linux — and
    a shell profile is only worth having if the same prompt runs on both.

    Shared with scripts/dummy-harness.py, which builds the same profile for its
    throwaway instances: a dummy that resolved bash differently from the real
    runner would pass checks the thing it stands in for fails.
    """
    if os.name != "nt":
        return "bash"
    return _windows_bash()


def _windows_bash() -> str:
    """The search itself, split from the platform gate above so it can be tested
    on POSIX, where these tests run: Path() takes its flavour from os.name at
    construction, so a test that forced os.name to "nt" could not build the tree
    it needs to search."""
    roots: list[Path] = []
    git = shutil.which("git")
    if git:
        # <root>/cmd/git.exe (a PATH install) and <root>/usr/bin/git.exe (what
        # Git Bash itself puts first) both sit under the root holding bash.
        here = Path(git).resolve().parent
        roots += [here, here.parent, here.parent.parent]
    for var in ("ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"):
        base = os.environ.get(var)
        if base:
            roots += [Path(base) / "Git", Path(base) / "Programs" / "Git"]
    for root in roots:
        for cand in (root / "bash.exe", root / "bin" / "bash.exe",
                     root / "usr" / "bin" / "bash.exe"):
            if cand.is_file():
                return str(cand)
    return ""

# The event-stream adapter (TaskKind stream), for the presets whose agent it
# speaks. It is a harness binary, so it is taken from the checkout this module
# ships in — beside the agent-runner daemon.py will launch (binpaths.bin_path).
# Pinning it to the sibling build also pins the adapter's protocol_version to
# the runner that reads it.
#
# It is a BUILD ARTIFACT, unlike the checked-in sandbox wrappers below: a fresh
# checkout has no bin/ until `make build`. Nothing here checks for it — the
# runner LookPaths it per task and fails that task loudly
# (runner/streamtask.go), which is the right place for a missing-binary error.
_STREAM_ADAPTER = str(bin_path("harness-stream-adapter"))

# The transcript helper (`transcript ls/get`), for a slot any of whose presets
# names a transcriptStore. Unlike the adapter it is one per RUNNER, not per
# agent: it reads every store the slot's profiles name, so it is emitted once
# as --transcript-helper rather than carried in each preset. Taken from the
# same sibling build for the same reason, and a build artifact in the same
# way: the runner resolves it per request and fails that request, naming
# `make build`, when it is missing. agent-runner without the flag runs the
# harness-transcript beside itself, which from bin/ is this same file; the
# flag is emitted anyway so --dry-run says which helper the slot reads with.
_TRANSCRIPT_HELPER = str(bin_path("harness-transcript"))

# harness-agent, the adapter that is itself the agent loop (cmd/harness-agent).
_HARNESS_AGENT = str(bin_path("harness-agent"))

# The interactive templates carry {prompt}: a session's initial prompt is the
# agent's first turn (pillar A spec, A-D3; each form read from the agent's own
# --help, F18). A positional prompt follows `--` so a prompt starting with a
# dash, or naming a subcommand, is not parsed as one (codex's own parser
# recommends it). A token holding {prompt} is dropped when there is no
# prompt, and the `--` before a whole {prompt} with it;
# a shell preset has no {prompt}, so a prompt sent to it fails the task
# prompt_unsupported.
#
# name -> {bin, oneshotArgv, resumeOneshotArgv, interactiveArgv,
# resumeInteractiveArgv, interactivePrompt, streamAdapter, transcriptStore,
# agentArgs}, plus isolated, execEntry and forwardEntry, which are not written per entry
# but set for the whole table below the sandbox derivation's comment. interactivePrompt is how a PTY open hands over that prompt:
# "argv" fills the interactive templates' {prompt}; "typed" types it into the
# terminal once the agent turns bracketed paste on, for an agent whose TUI has
# no argv form for a first turn, and its interactive templates then hold no
# {prompt} (runner.InteractivePromptTyped; pillar A spec, A-D3 amendment).
# transcriptStore names where the agent keeps its transcripts, as the
# transcript helper (cmd/harness-transcript) knows them (pillar B); "" for a
# shell. agentArgs is
# empty here and set only by the sandbox derivation below. The argv values are the
# flag-STRING template form ({args}/{prompt} tokens, shlex-split by agent-runner itself for the
# default profile — see cmd/agent-runner/main.go parseAgentArgsFlag). For
# extra profiles (carried via --agent-profiles JSON) expand_agents_preset()
# below splits these on whitespace into the argv-array form
# runner.ParseAgentProfilesJSON expects (runner/agent_profile.go); none of
# these templates need shell quoting, so a plain .split() matches what
# shlex.Split would produce. There is no logFormat key: agent-runner ignores
# --agent-log-format and a profile's logFormat since A3 (the oneshot path that
# decoded stdout is gone), so this table no longer emits either.
#
# streamAdapter is empty for every agent but claude, and that is a statement
# about the ADAPTER, not about the agent: harness-stream-adapter speaks claude's
# protocol specifically (runner/streamagent RunClaude appends --input-format
# stream-json / --permission-prompt-tool stdio and refuses an argv that already
# names one). Handing it codex or agy would append claude's flags to a CLI that
# does not have them. A second agent gets event-stream support by getting its
# own adapter, which the design deliberately does not speculate about
# (docs/superpowers/specs/2026-08-20-event-stream-agent-design.md, "Not in this
# design"). An empty value means the profile REFUSES an event-stream task
# rather than silently serving it a PTY.
KNOWN_AGENT_PRESETS: dict[str, dict[str, str]] = {
    "claude": {
        "bin": "claude",
        # --output-format/--verbose precede {args} so a per-task --agent-arg
        # can still override them (claude flags are last-wins). Verified
        # against claude 2.1.220: --output-format stream-json --verbose is
        # accepted ahead of -p.
        "oneshotArgv": "--output-format stream-json --verbose {args} -p {prompt}",
        "resumeOneshotArgv": "--output-format stream-json --verbose {args} --continue -p {prompt}",
        "interactiveArgv": "{args} -- {prompt}",
        "resumeInteractiveArgv": "{args} --continue -- {prompt}",
        "interactivePrompt": "argv",
        "transcriptStore": "claude",
        # The one preset the adapter speaks for. Its own flags are NOT listed
        # in the argv templates above: the adapter appends them itself and
        # refuses an argv that already names one, so the oneshot templates and
        # the event-stream launch stay independent.
        "streamAdapter": _STREAM_ADAPTER,
        "agentArgs": "",
    },
    "codex": {
        "bin": "codex",
        # --json precedes {args} for the same last-wins override reason.
        # Verified against codex-cli 0.145.0: --json is an option of the
        # `codex exec resume` subcommand, so it is valid after `resume`.
        "oneshotArgv": "exec --json {args} {prompt}",
        "resumeOneshotArgv": "exec --json resume --last {args} {prompt}",
        # --no-daemon on both PTY opens. Since codex 0.157 (openai/codex#47179)
        # an interactive codex attaches by default to ONE per-user app-server
        # daemon and runs its tools there, with the environment of whichever
        # codex started that daemon — codex documents "per-client environment
        # isolation is not provided" (codex-rs/app-server-daemon/README.md).
        # Every codex task's shell then carries the FIRST task's
        # HARNESS_TASK_ID / HARNESS_AUTH_TICKET: BadTicket once that task is
        # gone, and while it lives, a silent act-as-another-task. Observed
        # 2026-10-07 on 0.160.1 (daemon environ held a Failed task's ids).
        # The one-shot templates do not carry it: `codex exec` never attaches
        # to the daemon and rejects the flag (exit 2 on 0.160.1).
        "interactiveArgv": "--no-daemon {args} -- {prompt}",
        # --include-non-interactive: without it `resume --last` passes over a
        # conversation `codex exec` started, and opens an older interactive one
        # or a new one, saying nothing (measured on 0.179.0).
        "resumeInteractiveArgv": "resume --last --include-non-interactive --no-daemon {args} -- {prompt}",
        "interactivePrompt": "argv",
        "transcriptStore": "codex",
        "streamAdapter": "",
        "agentArgs": "",
    },
    "agy": {
        "bin": "agy",
        # Antigravity CLI, the successor to gemini-cli (see module docstring
        # for why no "gemini" preset exists). Flag shape happens to mirror
        # claude's: --print for the one-shot, --continue for "resume the most
        # recent conversation in this cwd" — the same resume model claude's
        # --continue and codex's `resume --last` use, so no session id is
        # threaded here either.
        #
        # No --output-format is requested, unlike claude/codex: agy's
        # stream-json is its own schema ({"event":"init"|"step_update"|
        # "result"}), NOT claude's, and nothing in the harness renders it.
        # `session new --oneshot` shows the template's output in the PTY
        # unchanged (A3), so asking for it would only put raw events on the
        # screen; plain text passes through instead.
        #
        # Verified against agy 1.1.12: `--print` one-shot exits 0 with the
        # response on stdout; `--continue --print` carries context across
        # separate invocations; `--continue` starts the TUI under a PTY
        # (without one it exits with a "could not open TTY" error, which is
        # the interactive path working as intended).
        "oneshotArgv": "{args} --print {prompt}",
        "resumeOneshotArgv": "{args} --continue --print {prompt}",
        "interactiveArgv": "{args} --prompt-interactive={prompt}",
        "resumeInteractiveArgv": "{args} --continue --prompt-interactive={prompt}",
        "interactivePrompt": "argv",
        "transcriptStore": "agy",
        "streamAdapter": "",
        "agentArgs": "",
    },
    "opencode": {
        "bin": "opencode",
        # `run` is a SUBCOMMAND and the prompt is its positional `message..`,
        # so {prompt} carries no flag of its own — the same subcommand shape
        # codex needs, not claude's `-p {prompt}`.
        #
        # No --format is requested, for agy's reason: opencode's
        # `run --format json` emits its OWN event schema, not claude's, and
        # nothing in the harness renders it, so plain text passes through.
        #
        # RESUME SCOPE — the reason this preset could not exist before. The
        # harness gives each task its own linked git worktree, and opencode
        # groups sessions by the git COMMON dir, so every task on one repo
        # shares a project. Measured on 1.1.35: seeding a session in worktree
        # A and running `run --continue` from worktree B attached to A's
        # session — a resumed task would have continued a SIBLING task's
        # conversation. Measured on 1.18.18 (2026-08-19) the project is still
        # shared but --continue now filters by the session's recorded
        # directory: two worktrees of one repo were seeded with distinct
        # codewords and each --continue recalled its own. 2.4.2 (2026-11-28)
        # repeated that with `run --standalone --continue`.
        #
        # SHARED SERVICE — --standalone on all four templates, and the reason
        # this preset needs 2.x (1.x exits 1 on the unknown flag). 2.x attaches
        # to one per-user `opencode serve --service`: the TUI starts it, `run`
        # joins one that is already running. Measured on 2.4.2: the tool shell
        # gets the CLIENT's environment (unlike codex's daemon above), but runs
        # under the service's `opencode-pty`, outside the task's process tree,
        # and the service outlived the TUI that started it (killed by
        # `timeout`), holding that task's environment. So a cancel would not
        # reach the tool processes — read from the tree, not run as a cancel.
        # With --standalone the server is the agent's own child and exited
        # with it.
        # docs/superpowers/specs/2026-11-28-opencode-2x-design.md has the runs.
        #
        # Verified against opencode 2.4.2: `run <prompt>` exits 0 with the
        # response on stdout (logs go to stderr); `run --continue <prompt>`
        # recalls the prior turn in the same worktree; bare `opencode` starts
        # the TUI under a PTY and runs --prompt as its first turn. Note it does
        # NOT refuse a missing TTY the way agy does — 1.18.18 without a PTY
        # rendered the TUI into the pipe and hung, so a non-PTY launch fails by
        # timeout rather than by error. Through a dummy harness (2026-11-28),
        # an interactive resume (`--standalone --continue --prompt=`) recalled
        # the previous turn, and a cancel mid-tool-call left no opencode or
        # tool process behind.
        "oneshotArgv": "run --standalone {args} {prompt}",
        "resumeOneshotArgv": "run --standalone --continue {args} {prompt}",
        "interactiveArgv": "--standalone {args} --prompt={prompt}",
        "resumeInteractiveArgv": "--standalone {args} --continue --prompt={prompt}",
        "interactivePrompt": "argv",
        "transcriptStore": "opencode",
        "streamAdapter": "",
        "agentArgs": "",
    },
    "pi": {
        "bin": "pi",
        # --print is a BOOLEAN (non-interactive mode) and the prompt is a
        # positional `messages..`, so {prompt} carries no flag of its own —
        # agy's shape, not claude's `-p {prompt}`.
        #
        # The `--` is the one deviation from every sibling preset here. pi
        # documents it as "End option parsing; treat remaining arguments as
        # messages/files", so it is what keeps a task prompt beginning with a
        # dash from being read as a flag. codex/agy/opencode carry that
        # exposure because their CLIs offer no separator; pi does not have to.
        #
        # No --mode json is requested, for agy's reason: pi's json mode emits
        # its OWN event schema, not claude's, and nothing in the harness
        # renders it, so plain text passes through.
        #
        # RESUME SCOPE — the question opencode's entry above had to measure
        # twice. Here it is answered by construction: pi stores sessions
        # "organized by working directory" (its own docs/sessions.md) under
        # ~/.pi/agent/sessions/<escaped-cwd>/, and the directory name is
        # literally that path. The harness gives each task its own linked
        # worktree, so each task gets its own bucket and --continue has no way
        # to reach a SIBLING task's conversation the way opencode 1.1.35 did.
        #
        # STDIN — --print reads stdin and blocks until EOF, so pi hangs forever
        # when handed a pipe nobody closes. `session new --oneshot` runs these
        # oneshot templates in the task's PTY, so there pi's stdin is a TTY:
        # not a pipe, and not the /dev/null the retired oneshot path gave it.
        # Whether --print reads a TTY stdin, and whether it then waits for
        # input, has NOT been measured (docs/superpowers/plans/
        # 2026-11-15-a3-retire-oneshot.md, Task 7, runs it live). Anything
        # launching pi with an inherited pipe on stdin has to redirect it.
        #
        # NODE — pi's package engines require Node >= 22.19.0, and this bare
        # name is PATH-resolved by ResolveBinPaths at startup. A runner whose
        # PATH froze on an older node needs `pi` to be a wrapper pinning a new
        # enough interpreter; a plain symlink would resolve the script's
        # `#!/usr/bin/env node` against that stale PATH and fail the engine.
        #
        # VERIFIED against pi 0.85.1 with NO provider credentials configured
        # (2026-09-17): all three templates parse and reach pi's own "No API
        # key found for the selected model" at exit 1, and bare `pi` renders
        # its TUI under a PTY. Without a PTY it exits 0 immediately — neither
        # agy's "could not open TTY" error nor opencode's hang.
        # VERIFIED against pi 1.0.3 with a provider credential (2026-10-17),
        # through the sandbox-pi wrapper: a one-shot exits 0 with the response
        # on stdout, and --continue recalls the previous turn.
        #
        # The sandbox-pi twin below needs the wrapper's own `pi` arm: the
        # wrapper's default arm is AGENT=claude, so a twin without that arm
        # would run Claude Code while the task row read agent=sandbox-pi.
        "oneshotArgv": "{args} --print -- {prompt}",
        "resumeOneshotArgv": "{args} --continue --print -- {prompt}",
        "interactiveArgv": "{args} -- {prompt}",
        "resumeInteractiveArgv": "{args} --continue -- {prompt}",
        "interactivePrompt": "argv",
        "transcriptStore": "pi",
        "streamAdapter": "",
        "agentArgs": "",
    },
    "kiro": {
        # Kiro CLI (AWS). The bin is `kiro-cli`, and the two differ where it
        # matters: as an extra profile (--agent-profiles, e.g. under
        # `--agents all`) it is named `kiro`, but a slot's DEFAULT profile is
        # named by the runner after its bin, so `--agents kiro` advertises
        # `kiro-cli` (as a sandbox-* default advertises its wrapper's name).
        "bin": "kiro-cli",
        # `chat` is the subcommand on all four templates (bare `kiro-cli` is
        # chat too, but stating it keeps a prompt from being read as one of
        # kiro-cli's other subcommands). Its parser is clap's: `--` ends option
        # parsing, and without it a prompt starting with a dash is refused at
        # exit 2, so the one-shots carry it, as pi's do.
        #
        # --v3 on all four. With no engine named, kiro-cli 3.8.0 picks V3 for
        # an interactive chat but V2 for --no-interactive (V3 again with
        # --trust-all-tools), and the two engines differ in hooks and
        # permissions; pinning one keeps the sandbox twin's flag from
        # silently switching engines.
        #
        # --trust-workspace on all four (operator, 2026-12-02, host included).
        # V3 asks "Trust this workspace?" in every folder it has not been
        # told to trust, and until it is answered it loads none of the
        # folder's hooks, agents or MCP servers. Each harness task is a new
        # worktree, so without the flag every interactive task opens on that
        # dialog and the runner's .kiro/hooks never load: no inbox, no
        # lifecycle. What it costs: a repo that commits its own .kiro/ hooks
        # gets them run without the question.
        #
        # The initial prompt is TYPED, not passed (interactivePrompt typed;
        # runner.InteractivePromptTyped). 3.8.0's TUI documents `chat
        # [INPUT]` and drops INPUT under --v3 and --v2 alike, so the
        # interactive templates carry no {prompt}; the one-shots do.
        #
        # RESUME SCOPE — per directory by construction: `--resume` is "the
        # most recent conversation from this directory", and sessions are
        # keyed by the cwd. Measured: a session seeded in one worktree was
        # absent from `--list-sessions` in a sibling worktree of the same repo.
        #
        # HOST TOOLS — a --no-interactive run cannot ask for approval and
        # denies every tool call that is not pre-trusted. Nothing here trusts
        # tools on the host but harness-cli (the agent's one allow rule); a
        # host one-shot answers without other tools unless the
        # task passes `--agent-arg --trust-tools=...` or --trust-all-tools.
        # The sandbox twin carries --trust-all-tools.
        #
        # No --output-format: kiro's stream-json is its own (ACP) event
        # schema, and nothing in the harness renders it (agy's reason).
        #
        # VERIFIED against kiro-cli 3.8.0 logged in through GitHub (free tier,
        # 2026-12-02): `chat --no-interactive --v3 -- <prompt>` exits 0 with the
        # answer alone on stdout (one "[sandbox] Sandbox is off" line on
        # stderr); `--resume` added recalls the previous turn; the interactive
        # forms start the TUI under a PTY and an interactive `--resume` shows
        # the earlier turns. No kiro process outlived any run.
        #
        # --agent harness on all four: the custom agent the runner writes into
        # every worktree (runner/settings.go kiroAgentName), kiro_default plus
        # one allow rule, so harness-cli runs without an approval prompt. Kiro
        # reads no allow rule from a worktree file except an agent's, and an
        # agent's rule holds only while it runs. Measured (2026-12-02): under
        # it AGENTS.md, steering and listed skills load, `harness-cli ping` ran
        # headless and `ls` was refused.
        "oneshotArgv": "chat --no-interactive --v3 --trust-workspace --agent harness {args} -- {prompt}",
        "resumeOneshotArgv": "chat --no-interactive --v3 --trust-workspace --agent harness --resume {args} -- {prompt}",
        "interactiveArgv": "chat --v3 --trust-workspace --agent harness {args}",
        "resumeInteractiveArgv": "chat --v3 --trust-workspace --agent harness --resume {args}",
        "interactivePrompt": "typed",
        "transcriptStore": "kiro",
        "streamAdapter": "",
        "agentArgs": "",
    },
    # Shell-sandbox preset, not a conversational agent — included because
    # it's a trivial copy of the runner-up.md "bash" preset row. --agents
    # only emits the bin/argv triplet; the accompanying --no-worktree and
    # --roots that a real bash runner needs are deliberately NOT injected
    # here (out of scope: --agents is about agent profiles, not
    # shell-sandbox concerns).
    "bash": {
        # Resolved, not the bare name — see bash_bin() for what the bare name
        # finds on Windows. The bare name survives as the fallback only for a
        # Windows box with no Git for Windows at all, which cannot have cloned
        # this repo; there is no better answer there, and it leaves that machine
        # behaving exactly as it did before.
        "bin": bash_bin() or "bash",
        "oneshotArgv": "{args} -c {prompt}",
        "resumeOneshotArgv": "{args} -c {prompt}",
        "interactiveArgv": "{args}",
        "resumeInteractiveArgv": "{args}",
        "interactivePrompt": "argv",
        "transcriptStore": "",
        "streamAdapter": "",
        "agentArgs": "",
    },
    # The Windows command prompt, the same argv the hand-written `cmd` slot in
    # runner-up.md has always run with, so `--agents all` on Windows carries it
    # beside Git Bash. Absolute and BACKSLASHED: a forward-slash cmd.exe path
    # registers fine and every task dispatched to it dies at spawn. On any other
    # OS the path resolves to nothing, so `all` leaves it out there. No
    # sandbox-cmd twin: the podman container is Linux.
    "cmd": {
        "bin": os.environ.get("SystemRoot", "C:\\Windows") + "\\System32\\cmd.exe",
        "oneshotArgv": "{args} /c {prompt}",
        "resumeOneshotArgv": "{args} /c {prompt}",
        "interactiveArgv": "{args}",
        "resumeInteractiveArgv": "{args}",
        "interactivePrompt": "argv",
        "transcriptStore": "",
        "streamAdapter": "",
        "agentArgs": "",
    },
}

# The podman sandbox runs the SAME agent binaries through a wrapper that is a
# pure pass-through (scripts/sandbox/README.md), so each sandbox-* preset is
# DERIVED from its base entry rather than copied: its argv templates and
# adapter stay the base's, and only `bin` (that agent's
# <agent>-in-podman.sh symlink) and `agentArgs` (below) change. Spawned without
# this derivation, the first sandbox slot fell back to the runner's raw
# defaults and one-shot progress was invisible — a whole task arrived as one
# final blob instead of streamed events.
#
# The agent is carried by the BIN, not by a flag in the argv templates. A fresh
# interactive launch once used NO argv template, so a template-borne selector
# vanished on that path: `session new --agent sandbox-bash` opened Claude Code
# while the task row still read agent=sandbox-bash. That path now has its own
# template (interactiveArgv), but the bin stays the carrier: it is the one
# thing every launch path carries without each template having to repeat it.
#
# `bin` is an absolute path, which presets fully support: nothing constrains it
# to a bare command name (runner/agent_profile.go ResolveBinPaths LookPath+Abs's
# every profile bin — a path is in fact the better-behaved form there — and
# runner/connect.go reports agentBinBase(bin) for display).
#
# `agentArgs` is each sandboxed agent's own act-without-asking flag (claude's
# is auto mode, which still declines some actions; see its entry), and is
# empty on every unsandboxed preset: the container is the boundary, so the
# prompt it removes protects nothing there, and on the host it would. It was
# the caller's `--agent-args` until 2026-10-17 (operator, deciding that
# sandbox-* profiles may share a slot with unsandboxed ones), and that could
# not work: agent-runner applies --agent-args to the DEFAULT profile only
# (cmd/agent-runner/main.go), so the extra sandbox-codex/agy profiles never got
# theirs, and with the host claude as default the flag would land on the
# unsandboxed agent. Each flag was
# checked against the real CLI's --help on every subcommand its templates use
# (claude; codex 0.162.1 top-level/exec/exec resume/resume; agy 1.3.5;
# opencode 1.18.18 and 2.4.2 top-level/run; pi 1.0.3). What it does INSIDE the container
# is measured for claude (its entry below), and
# for pi (2026-10-17: no trust dialog, the injected skills load).
#
# `streamAdapter` rides the derivation unchanged, and must: the adapter is a
# HOST process that execs the wrapper as its agent argv, so the container never
# sees that path. The wrapper's `podman run -i` carries the adapter's stdio to
# the agent inside, and the flags the adapter appends pass through it like any
# other argv. What that inherits is the launch WIRING; whether an approval
# round-trips through the container has not been measured — the plain claude
# path is what was E2E-verified.
_SANDBOX_DIR = Path(__file__).resolve().parent / "sandbox"

_SANDBOX_AGENT_ARGS = {
    # Auto mode, not --dangerously-skip-permissions (operator, 2026-12-12):
    # the skip flag wins over --permission-mode auto in either order (claude
    # 2.1.345), so a preset carrying it left a task no way to ask for auto,
    # while a task that wants bypass can still add the skip flag with
    # --agent-arg. Measured in the container through a dummy harness on
    # 2.1.345: a Bash call the classifier declines shows "Blocked by auto
    # mode", claude reports it and ends the turn without working around it
    # (a background run ends turn_done_*); after 3 consecutive blocks claude
    # opens a permission prompt, the task reads waiting blocked:permission, a
    # background run ends blocked_timeout and a detached one waits for a
    # human. A model without auto mode (Haiku 4.5) starts in `default` with no
    # error, and every tool call then prompts.
    "claude": "--permission-mode auto",
    "codex": "--dangerously-bypass-approvals-and-sandbox",
    "agy": "--dangerously-skip-permissions",
    "bash": "",
    "opencode": "--auto",
    # pi asks nothing per tool call; what it asks is whether to trust the
    # project folder, and every harness worktree carries the injected
    # .agents/skills that its trust gate covers. Unanswered, an interactive task
    # opens on that dialog, and --print (which cannot show it) skips the skills
    # silently unless ~/.pi/agent/trust.json already trusts the path. Each task
    # is a new worktree path, so a saved answer never carries to the next one.
    "pi": "--approve",
    # kiro's act-without-asking flag. Without it a --no-interactive run denies
    # every tool call (it cannot ask), and it is also what makes 3.8.0 pick V3
    # for a one-shot, which the templates' --v3 pins anyway. The workspace
    # trust it would otherwise ask about is already --trust-workspace in every
    # template. Measured in the container 2026-12-02: a one-shot read and wrote
    # files in the worktree, owned by the host user.
    "kiro": "--trust-all-tools",
}

# Where an `exec` runs (docs/superpowers/specs/2026-12-22-exec-place-design.md,
# P2-P4). `isolated` declares that the preset's agent does not run as a plain
# process of the runner's user on the runner's host, and `execEntry` is the
# argv prefix that runs a command where that agent runs. Every sandbox-*
# preset gets both HERE and nowhere else, so a sandbox preset cannot exist
# without the declaration: an exec admitted through exec_run on its tasks
# enters the task's container (exec-in-podman.sh) or is refused, and only
# `exec --host` (exec_host) runs on the host. An unsandboxed preset declares
# neither: its agent runs on the host, so exec_run does too.
#
# One entry serves every sandbox preset because it finds the container by the
# task's label, not by the agent. Under --runtime=firecracker there is no
# container to enter and the entry refuses, which leaves exec_run refused
# there (fail-closed) until that runtime has an entry of its own.
_SANDBOX_EXEC_ENTRY = [str(_SANDBOX_DIR / "exec-in-podman.sh"), "--"]

# Where the runner's end of a `forward` is
# (docs/superpowers/specs/2026-12-23-forward-place-design.md, F6): the argv of
# one process per task that opens sockets where the agent runs and carries them
# over its stdio. It goes in through the exec entry, so it has the agent's uid
# and limits, and it is the image's own binary, so an image built before this
# has none and a sandbox forward is refused until scripts/sandbox/build.sh.
_SANDBOX_FORWARD_ENTRY = [*_SANDBOX_EXEC_ENTRY, "/usr/local/bin/sandbox-connect-proxy", "forward-stdio"]

for _entry in KNOWN_AGENT_PRESETS.values():
    _entry["isolated"] = False
    _entry["execEntry"] = []
    _entry["forwardEntry"] = []
    _entry["streamOnly"] = False

for _base, _args in _SANDBOX_AGENT_ARGS.items():
    _entry = dict(KNOWN_AGENT_PRESETS[_base])
    _entry["bin"] = str(_SANDBOX_DIR / f"{_base}-in-podman.sh")
    _entry["agentArgs"] = _args
    _entry["isolated"] = True
    _entry["execEntry"] = list(_SANDBOX_EXEC_ENTRY)
    _entry["forwardEntry"] = list(_SANDBOX_FORWARD_ENTRY)
    KNOWN_AGENT_PRESETS[f"sandbox-{_base}"] = _entry

# harness-agent (docs/superpowers/specs/2026-12-24-host-side-agent-loop-design.md)
# is not the sandbox twin of a host agent, so it is written here and not derived:
# its adapter is the agent, a model loop on this host, and its bin is the
# sandbox wrapper, in which the loop's tools run (`tool-server`). Hence
# stream-only: a terminal would open the tool server.
#
# --no-network=default: the container has no network unless the task's own
# --agent-arg names another mode (--firewall-proxy, --allow-domain, ...).
#
# The one-shot templates are never run (a one-shot is refused) and hold the
# {prompt} agent-runner requires of them; tool-server refuses an argument.
KNOWN_AGENT_PRESETS["harness-agent"] = {
    "bin": str(_SANDBOX_DIR / "harness-agent-in-podman.sh"),
    "oneshotArgv": "{args} tool-server {prompt}",
    "resumeOneshotArgv": "{args} tool-server {prompt}",
    "interactiveArgv": "{args} tool-server",
    "resumeInteractiveArgv": "{args} tool-server",
    "interactivePrompt": "argv",
    "transcriptStore": "harness-agent",
    "streamAdapter": _HARNESS_AGENT,
    "streamOnly": True,
    "agentArgs": "--no-network=default",
    "isolated": True,
    "execEntry": list(_SANDBOX_EXEC_ENTRY),
    "forwardEntry": list(_SANDBOX_FORWARD_ENTRY),
}

# Back-compat: `sandbox` is what the claude-only kit was called, and existing
# runner slots / docs still name it.
KNOWN_AGENT_PRESETS["sandbox"] = dict(KNOWN_AGENT_PRESETS["sandbox-claude"])

# Flags --agents would itself set. If the caller already passed one of
# these explicitly alongside --agents, expand_agents_preset() refuses
# rather than guessing whether to override or merge (see its docstring for
# the conflict policy rationale).
_CONFLICTING_FLAGS = (
    "--agent-bin",
    "--agent-oneshot-argv",
    "--agent-resume-oneshot-argv",
    "--agent-interactive-argv",
    "--agent-resume-interactive-argv",
    "--agent-interactive-prompt",
    "--agent-stream-adapter",
    "--agent-stream-only",
    "--agent-transcript-store",
    "--agent-isolated",
    "--agent-exec-entry",
    "--agent-forward-entry",
    "--agent-profiles",
    "--transcript-helper",
)


class AgentsPresetError(ValueError):
    """Raised by expand_agents_preset for an unknown agent name or a flag conflict."""


ALL = "all"
# Every launchable sandbox-* preset and nothing unsandboxed: a slot whose every
# agent runs in the podman container. Not spelled `sandbox-all`, because the
# `sandbox-` prefix means "the sandbox twin of <base>" to _launchable and to the
# wrapper naming, and `all` is no base.
ALL_SANDBOX = "all-sandbox"


def _launchable(name: str) -> bool:
    """Whether this host can start preset *name*, judged by the PATH this
    process has — which is the PATH agent-runner inherits and LookPaths
    against at startup (runner/agent_profile.go ResolveBinPaths).

    Checked here rather than left to the runner because the runner only WARNS
    on an unresolvable bin: the profile would be advertised, offered by every
    picker, and then fail each task.

    A sandbox-* wrapper ships in this repo, so its own existence proves
    nothing; it needs podman and the base agent's host binary, which the
    wrapper bind-mounts. Whether the image is built is not checked. bash goes
    through bash_bin(), because on Windows the bare name finds the WSL
    launcher. harness-agent needs podman and its own binary, which `make build`
    writes on Linux only. Its config file is not asked for: the loop reads it at
    each session's start and says what to write, so one written later needs no
    restart, which would end the slot's agents.
    """
    if name == "harness-agent":
        return shutil.which("podman") is not None and os.access(_HARNESS_AGENT, os.X_OK)
    if name.startswith("sandbox-"):
        return shutil.which("podman") is not None and _launchable(name[len("sandbox-"):])
    if name == "bash":
        b = bash_bin()
        return bool(b) and shutil.which(b) is not None
    return shutil.which(KNOWN_AGENT_PRESETS[name]["bin"]) is not None


def launchable_presets() -> list[str]:
    """Every preset this host can start, in table order — what ``--agents
    all`` expands to. The first is the default profile. The legacy ``sandbox``
    alias is left out: it is sandbox-claude a second time."""
    return [n for n in KNOWN_AGENT_PRESETS if n != "sandbox" and _launchable(n)]


def _keyword_presets(keyword: str) -> list[str]:
    """What a set keyword (``all`` / ``all-sandbox``) expands to on this host.
    harness-agent is not in all-sandbox: its tools are contained, its loop is a
    process of this host. all-sandbox's first is sandbox-claude where it is launchable, by table
    order, so that is its default profile."""
    names = launchable_presets()
    if keyword == ALL_SANDBOX:
        return [n for n in names if n.startswith("sandbox-")]
    return names


_SET_KEYWORDS = (ALL, ALL_SANDBOX)


def _set_keyword(agents_csv: str) -> str | None:
    """The set keyword *agents_csv* consists of, or None if it names presets."""
    names = [n.strip() for n in agents_csv.split(",") if n.strip()]
    return names[0] if len(names) == 1 and names[0] in _SET_KEYWORDS else None


def _has_flag(args: list[str], name: str) -> bool:
    eq_prefix = f"{name}="
    return any(a == name or a.startswith(eq_prefix) for a in args)


def _profile_entry(name: str) -> dict:
    """Preset *name* as one agent profile, every key written out."""
    p = KNOWN_AGENT_PRESETS[name]
    return {
        "name": name,
        "bin": p["bin"],
        "oneshotArgv": p["oneshotArgv"].split(),
        "resumeOneshotArgv": p["resumeOneshotArgv"].split(),
        "interactiveArgv": p["interactiveArgv"].split(),
        "resumeInteractiveArgv": p["resumeInteractiveArgv"].split(),
        "interactivePrompt": p["interactivePrompt"],
        "streamAdapter": p["streamAdapter"],
        "streamOnly": p["streamOnly"],
        "transcriptStore": p["transcriptStore"],
        "agentArgs": p["agentArgs"].split(),
        "isolated": p["isolated"],
        "execEntry": list(p["execEntry"]),
        "forwardEntry": list(p["forwardEntry"]),
    }


def agent_profiles_json(names: list[str]) -> str:
    """The ``--agent-profiles`` JSON for preset *names*, in the wire shape
    runner.ParseAgentProfilesJSON expects (runner/agent_profile.go): argv
    fields as string arrays, split on whitespace (no template needs quoting).

    Its own function so scripts/dummy-harness.py registers its extra profiles
    from this table rather than from a copy of it. Raises KeyError for a name
    that is not a preset; expand_agents_preset validates names first.
    """
    return json.dumps([_profile_entry(n) for n in names])


def preset_names(agents_csv: str, with_agent_args: bool = False) -> list[str]:
    """The presets *agents_csv* names, a set keyword expanded for this host,
    the default first. Raises AgentsPresetError as expand_agents_preset says;
    *with_agent_args*: the caller gave runner --agent-args, which a set
    refuses."""
    names = [n.strip() for n in agents_csv.split(",") if n.strip()]
    if not names:
        raise AgentsPresetError("--agents requires at least one agent name")
    if keyword := next((n for n in names if n in _SET_KEYWORDS), None):
        if names != [keyword]:
            raise AgentsPresetError(f"--agents {keyword} names a set of presets; do not combine it with others: {names!r}")
        if with_agent_args:
            _refuse_slot_agent_args_with_all([_AGENT_ARGS_FLAG], keyword)
        names = _keyword_presets(keyword)
        if not names:
            needs = "podman plus a base agent's binary" if keyword == ALL_SANDBOX else "a preset's binary"
            raise AgentsPresetError(
                f"--agents {keyword}: nothing launchable here (needs {needs} on this PATH; "
                f"known presets: {sorted(KNOWN_AGENT_PRESETS)})"
            )

    unknown = [n for n in names if n not in KNOWN_AGENT_PRESETS]
    if unknown:
        raise AgentsPresetError(
            f"no built-in preset for {unknown!r}; use --agent-profiles JSON "
            f"directly (known presets: {sorted(KNOWN_AGENT_PRESETS)})"
        )
    return names


def expand_agents_preset(agents_csv: str, existing_args: list[str]) -> list[str]:
    """Expand ``--agents claude,codex`` into concrete agent-runner flags.

    The FIRST name in *agents_csv* becomes the default profile: emitted as
    ``--agent-bin``, ``--agent-oneshot-argv``, ``--agent-resume-oneshot-argv``,
    ``--agent-interactive-argv``, ``--agent-resume-interactive-argv``,
    ``--agent-interactive-prompt``, ``--agent-stream-adapter`` and
    ``--agent-transcript-store``. All eight are
    always emitted together for the
    default profile — agent-runner's startup validation requires
    --agent-resume-oneshot-argv whenever --agent-oneshot-argv is customized
    (cmd/agent-runner/main.go validate()), and a Claude-shaped resume default
    would silently misfire on a non-Claude default bin. The last three are
    emitted even when the preset's value is the default or empty, so
    ``--dry-run`` states how the prompt is handed over and that the agent has
    no event-stream adapter / no transcript store rather than leaving the
    reader to infer it from an absent flag. ``--transcript-helper`` (one per
    runner, not per preset) is emitted when any named preset has a
    transcriptStore. ``--agent-args`` is
    emitted only when the default preset carries agentArgs (a sandbox-*
    preset), because emitting it empty would collide with a caller's own.
    ``--agent-stream-only`` is emitted only for a stream-only default
    (harness-agent). ``--agent-isolated``, ``--agent-exec-entry`` and
    ``--agent-forward-entry`` are emitted only for an isolated default (a sandbox-* preset,
    harness-agent): where an
    `exec` on its tasks runs, and where a `forward` on them opens its sockets.

    Any REMAINING names are serialized into a single ``--agent-profiles``
    JSON array flag, matching the wire shape
    runner.ParseAgentProfilesJSON expects: objects with
    name/bin/oneshotArgv/resumeOneshotArgv/interactiveArgv/
    resumeInteractiveArgv/interactivePrompt/streamAdapter/streamOnly/transcriptStore/agentArgs/
    isolated/execEntry/forwardEntry,
    argv fields as
    JSON string arrays (runner/agent_profile.go).

    Conflict policy: if *existing_args* already contains any of
    --agent-bin/--agent-oneshot-argv/
    --agent-resume-oneshot-argv/--agent-interactive-argv/
    --agent-resume-interactive-argv/--agent-interactive-prompt/
    --agent-stream-adapter/--agent-transcript-store/
    --agent-profiles/--transcript-helper, this raises
    AgentsPresetError instead of silently overriding or merging. --agents is
    an all-or-nothing shortcut for the known presets; use the explicit
    per-flag form instead of mixing it with --agents in the same invocation.
    A caller's --agent-args is refused on the same grounds when
    the default preset carries its own (Go's flag package keeps the last
    value, so one would silently replace the other), and allowed otherwise.
    apply_agents_preset folds the caller's into
    the preset's instead of refusing.

    ``all`` (alone) expands to launchable_presets(): every preset whose
    binary this host can start, in table order, so the default profile is
    the first of them (claude where it is installed). ``all-sandbox`` (alone)
    is the sandbox-* part of the same list, so sandbox-claude is its default.
    Both refuse a runner --agent-args (_refuse_slot_agent_args_with_all).

    Raises AgentsPresetError for any name not in KNOWN_AGENT_PRESETS (e.g.
    "gemini" — no authoritative built-in argv exists in this repo for it;
    pass --agent-profiles JSON directly).
    """
    names = preset_names(agents_csv, _has_flag(existing_args, _AGENT_ARGS_FLAG))
    default = KNOWN_AGENT_PRESETS[names[0]]
    flags = _CONFLICTING_FLAGS
    if default["agentArgs"]:
        flags += (_AGENT_ARGS_FLAG,)
    conflicting = [f for f in flags if _has_flag(existing_args, f)]
    if conflicting:
        raise AgentsPresetError(
            f"--agents conflicts with explicit {conflicting}; pass one or "
            "the other, not both, in a single runner.py up invocation"
        )

    out: list[str] = [
        "--agent-bin", default["bin"],
        "--agent-oneshot-argv", default["oneshotArgv"],
        "--agent-resume-oneshot-argv", default["resumeOneshotArgv"],
        "--agent-interactive-argv", default["interactiveArgv"],
        "--agent-resume-interactive-argv", default["resumeInteractiveArgv"],
        "--agent-interactive-prompt", default["interactivePrompt"],
        "--agent-stream-adapter", default["streamAdapter"],
        "--agent-transcript-store", default["transcriptStore"],
    ]
    if default["agentArgs"]:
        out += ["--agent-args", default["agentArgs"]]
    # Emitted only for an isolated default, like --agent-args. The flag takes
    # a value so that this list stays flag/value pairs, which its consumers
    # walk two at a time (kvm-runner's runner_flags); an entry is shlex-joined
    # because agent-runner shlex-splits it (parseAgentArgsFlag).
    if default["streamOnly"]:
        out += ["--agent-stream-only", "true"]
    if default["isolated"]:
        out += ["--agent-isolated", "true"]
    if default["execEntry"]:
        out += ["--agent-exec-entry", shlex.join(default["execEntry"])]
    if default["forwardEntry"]:
        out += ["--agent-forward-entry", shlex.join(default["forwardEntry"])]

    extra_names = names[1:]
    if extra_names:
        out += ["--agent-profiles", agent_profiles_json(extra_names)]
    if any(KNOWN_AGENT_PRESETS[n]["transcriptStore"] for n in names):
        out += ["--transcript-helper", _TRANSCRIPT_HELPER]

    return out


_AGENT_ARGS_FLAG = "--agent-args"


def _refuse_slot_agent_args_with_all(args: list[str], keyword: str = ALL) -> None:
    """An `all` / `all-sandbox` slot takes no runner --agent-args. agent-runner
    applies them to the DEFAULT profile only, which here is one agent of many
    — the unsandboxed claude under `all`, sandbox-claude under `all-sandbox` —
    so whatever they say, they reach the wrong audience: a skip-the-prompt
    flag meant for a sandbox lands on the host agent, a wrapper control
    reaches one sandboxed agent of six, a --model reaches one agent. Refused
    by that meaning, not by matching flag names, which differ per agent and
    have several spellings each. Per-task --agent-arg reaches the agent a task
    actually runs; the sandbox presets carry their own flags.
    """
    if _has_flag(args, _AGENT_ARGS_FLAG):
        raise AgentsPresetError(
            f"--agents {keyword} does not take --agent-args: they would reach only the default "
            "profile, one agent of the set. Pass per-task --agent-arg instead; the "
            "sandbox-* presets already carry their own flags"
        )


def split_agent_args(args: list[str]) -> tuple[str | None, list[str]]:
    """The caller's --agent-args value (None when not given) and *args* without
    it."""
    caller: str | None = None
    rest: list[str] = []
    i = 0
    while i < len(args):
        a = args[i]
        if a == _AGENT_ARGS_FLAG and i + 1 < len(args):
            caller = args[i + 1]  # repeated: the last wins, as in Go's flag package
            i += 2
            continue
        name, eq, value = a.partition("=")
        if eq and name == _AGENT_ARGS_FLAG:
            caller = value
            i += 1
            continue
        rest.append(a)
        i += 1
    return caller, rest


def _fold_agent_args(preset_args: str, caller: str) -> list[str]:
    """The preset's own agent args followed by the caller's."""
    preset = preset_args.split()
    extra = caller.split()
    # The preset's flags are dropped from the caller's only as the whole
    # sequence: `--permission-mode auto` is a flag and its value, and folding
    # token by token would drop a caller's `--permission-mode` and strand its
    # value as a positional argument.
    n = len(preset)
    for i in range(len(extra) - n + 1):
        if extra[i:i + n] == preset:
            del extra[i:i + n]
            break
    return preset + extra


# What an agents file leaves out: a key at the value agent-runner takes when it
# is absent. An agent-runner older than a key refuses a file that names it, so
# naming it only where it says something keeps the rest readable there.
_PROFILE_DEFAULTS = {"interactivePrompt": "argv", "streamAdapter": "", "streamOnly": False,
                     "transcriptStore": "", "isolated": False}


def agents_file_profiles(agents_csv: str, agent_args: str | None = None) -> list[dict]:
    """What ``--agents`` *agents_csv* with ``--agent-args`` *agent_args* offers,
    as the "agents" of an agent-runner --agents-file: the profiles
    apply_agents_preset makes the flags of. The first is the default; it has no
    "name", so agent-runner names it after its bin, as --agent-bin does and as
    tasks and schedules have recorded it."""
    entries = [_profile_entry(n) for n in preset_names(agents_csv, agent_args is not None)]
    del entries[0]["name"]
    if agent_args is not None:
        entries[0]["agentArgs"] = _fold_agent_args(" ".join(entries[0]["agentArgs"]), agent_args)
    return [{k: v for k, v in e.items() if v != [] and _PROFILE_DEFAULTS.get(k) != v} for e in entries]


def refuse_profile_flags(args: list[str]) -> None:
    """Refuse a caller's explicit profile flags beside --agents."""
    if conflicting := [f for f in _CONFLICTING_FLAGS if _has_flag(args, f)]:
        raise AgentsPresetError(
            f"--agents conflicts with explicit {conflicting}; pass one or "
            "the other, not both, in a single runner.py up invocation"
        )


def apply_agents_preset(agents_csv: str, args: list[str]) -> list[str]:
    """For a runner started from flags (local-harness.py; runner.py writes an
    agents file instead, agents_file.py): the preset flags followed by *args*,
    with a caller's --agent-args FOLDED into the default preset's own.

    Folded rather than refused because runner --agent-args is also how a
    sandbox slot hands the wrapper its own control flags (`--firewall`,
    `--omit-harness-cli`; scripts/sandbox/README.md), which must keep working
    beside the preset's skip-the-prompt flag. The preset's tokens come first,
    and a caller token equal to one of them is dropped, so a slot still passing
    the flag the preset now carries does not hand the agent it twice.

    When the default preset carries no agentArgs this is
    ``expand_agents_preset(agents_csv, args) + args`` unchanged.
    """
    if keyword := _set_keyword(agents_csv):
        _refuse_slot_agent_args_with_all(args, keyword)
    caller, rest = split_agent_args(args)
    out = expand_agents_preset(agents_csv, rest)
    if caller is None or "--agent-args" not in out:
        return expand_agents_preset(agents_csv, args) + args
    at = out.index("--agent-args") + 1
    out[at] = " ".join(_fold_agent_args(out[at], caller))
    return out + rest
