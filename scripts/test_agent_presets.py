#!/usr/bin/env python3
"""Unit tests for scripts/agent_presets.py.

Run directly::

    python3 scripts/test_agent_presets.py
"""

from __future__ import annotations

import json
import os
import shlex
import shutil
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import agent_presets  # noqa: E402
from agent_presets import KNOWN_AGENT_PRESETS, AgentsPresetError, bash_bin, expand_agents_preset  # noqa: E402


class ExpandAgentsPresetTest(unittest.TestCase):
    def test_claude_codex_expansion(self) -> None:
        out = expand_agents_preset("claude,codex", [])

        # First name (claude) becomes the default profile: --agent-bin +
        # the three argv-template flags, all as flag-string values.
        self.assertIn("--agent-bin", out)
        self.assertEqual(out[out.index("--agent-bin") + 1], "claude")
        self.assertEqual(
            out[out.index("--agent-oneshot-argv") + 1],
            "--output-format stream-json --verbose {args} -p {prompt}",
        )
        self.assertEqual(
            out[out.index("--agent-resume-oneshot-argv") + 1],
            "--output-format stream-json --verbose {args} --continue -p {prompt}",
        )
        self.assertEqual(
            out[out.index("--agent-resume-interactive-argv") + 1],
            "{args} --continue -- {prompt}",
        )

        # Remaining names (codex) go into a single --agent-profiles JSON
        # array flag, argv fields as JSON string arrays.
        self.assertIn("--agent-profiles", out)
        profiles = json.loads(out[out.index("--agent-profiles") + 1])
        self.assertEqual(len(profiles), 1)
        codex = profiles[0]
        self.assertEqual(codex["name"], "codex")
        self.assertEqual(codex["bin"], "codex")
        self.assertEqual(
            codex["oneshotArgv"], ["exec", "--json", "{args}", "{prompt}"]
        )
        self.assertEqual(
            codex["resumeOneshotArgv"],
            ["exec", "--json", "resume", "--last", "{args}", "{prompt}"],
        )
        self.assertEqual(
            codex["resumeInteractiveArgv"],
            ["resume", "--last", "--no-daemon", "{args}", "--", "{prompt}"],
        )
        self.assertEqual(codex["interactiveArgv"], ["--no-daemon", "{args}", "--", "{prompt}"])

    def test_codex_pty_opens_bypass_the_shared_daemon(self) -> None:
        # codex >= 0.157 runs an interactive session's tools inside ONE
        # per-user app-server daemon holding the environment of whichever task
        # started it, so every codex task would carry that task's HARNESS_*
        # identity. Both PTY opens must opt out; the one-shot `exec` never
        # attaches and rejects the flag, so it must NOT carry it.
        out = expand_agents_preset("codex", [])
        self.assertIn("--no-daemon", out[out.index("--agent-interactive-argv") + 1].split())
        self.assertIn(
            "--no-daemon", out[out.index("--agent-resume-interactive-argv") + 1].split()
        )
        for flag in ("--agent-oneshot-argv", "--agent-resume-oneshot-argv"):
            self.assertNotIn("--no-daemon", out[out.index(flag) + 1].split())

    def test_every_preset_declares_a_fresh_interactive_template(self) -> None:
        # The fresh PTY open is a launch mode of its own; a preset without the
        # key would make agent_profiles_json raise for that name. A
        # conversational agent takes the session's initial prompt through
        # {prompt} on both PTY opens (pillar A spec, A-D3, F18); a shell has no
        # form that runs a command and stays interactive, so it has none. A
        # typed preset (kiro) is conversational and takes it typed, so its
        # templates hold none either — two would hand the prompt over twice.
        conversational = {"claude", "codex", "agy", "opencode", "pi", "kiro"}
        for name, preset in agent_presets.KNOWN_AGENT_PRESETS.items():
            base = name.removeprefix("sandbox-") if name != "sandbox" else "claude"
            with self.subTest(agent=name):
                self.assertIn("{args}", preset["interactiveArgv"].split())
                for key in ("interactiveArgv", "resumeInteractiveArgv"):
                    holds = [t for t in preset[key].split() if "{prompt}" in t]
                    if base in conversational and preset["interactivePrompt"] == "argv":
                        self.assertEqual(len(holds), 1, key)
                    else:
                        self.assertEqual(holds, [], key)

    def test_agy_preset_argv(self) -> None:
        out = expand_agents_preset("claude,agy", [])
        profiles = json.loads(out[out.index("--agent-profiles") + 1])
        self.assertEqual(len(profiles), 1)
        agy = profiles[0]
        self.assertEqual(agy["name"], "agy")
        self.assertEqual(agy["bin"], "agy")
        self.assertEqual(
            agy["oneshotArgv"], ["{args}", "--print", "{prompt}"]
        )
        self.assertEqual(
            agy["resumeOneshotArgv"],
            ["{args}", "--continue", "--print", "{prompt}"],
        )
        self.assertEqual(
            agy["resumeInteractiveArgv"],
            ["{args}", "--continue", "--prompt-interactive={prompt}"],
        )

    def test_opencode_preset_argv(self) -> None:
        out = expand_agents_preset("claude,opencode", [])
        profiles = json.loads(out[out.index("--agent-profiles") + 1])
        self.assertEqual(len(profiles), 1)
        oc = profiles[0]
        self.assertEqual(oc["name"], "opencode")
        self.assertEqual(oc["bin"], "opencode")
        # `run` is a SUBCOMMAND and the prompt is its positional message, so
        # {prompt} carries no flag of its own — codex's shape, not claude's.
        self.assertEqual(oc["oneshotArgv"], ["run", "--standalone", "{args}", "{prompt}"])
        self.assertEqual(
            oc["resumeOneshotArgv"],
            ["run", "--standalone", "--continue", "{args}", "{prompt}"],
        )
        # The resume flag must stay on the `run` subcommand for the one-shot
        # and on the bare binary for the TUI — opencode accepts --continue in
        # both places and they are different launch paths.
        self.assertEqual(
            oc["interactiveArgv"], ["--standalone", "{args}", "--prompt={prompt}"]
        )
        self.assertEqual(
            oc["resumeInteractiveArgv"],
            ["--standalone", "{args}", "--continue", "--prompt={prompt}"],
        )

    def test_opencode_opens_bypass_the_shared_service(self) -> None:
        # opencode 2.x attaches to one per-user `serve --service`: the TUI
        # starts it, `run` joins one already running. Tool processes then
        # live under that service, outside the task, and survive a cancel.
        # Unlike codex's `exec`, `run` accepts the opt-out, so all four carry it.
        for agent in ("opencode", "sandbox-opencode"):
            preset = agent_presets.KNOWN_AGENT_PRESETS[agent]
            for key in (
                "oneshotArgv",
                "resumeOneshotArgv",
                "interactiveArgv",
                "resumeInteractiveArgv",
            ):
                with self.subTest(agent=agent, key=key):
                    self.assertIn("--standalone", preset[key].split())

    def test_single_agent_emits_no_profiles_flag(self) -> None:
        out = expand_agents_preset("claude", [])
        self.assertNotIn("--agent-profiles", out)
        self.assertEqual(out[out.index("--agent-bin") + 1], "claude")

    def test_bash_preset_argv_only_no_worktree_or_roots_injected(self) -> None:
        out = expand_agents_preset("bash", [])
        emitted = out[out.index("--agent-bin") + 1]
        if os.name == "nt" and bash_bin():
            # Bare `bash` on Windows is the WSL launcher, so the preset must
            # emit the resolved one — see BashBinTest below.
            self.assertEqual(emitted, bash_bin())
            self.assertTrue(Path(emitted).is_absolute(), emitted)
        else:
            self.assertEqual(emitted, "bash")
        self.assertNotIn("--no-worktree", out)
        self.assertNotIn("--roots", out)

    def test_cmd_preset_matches_the_hand_written_cmd_slot(self) -> None:
        out = expand_agents_preset("cmd", [])
        emitted = out[out.index("--agent-bin") + 1]
        # Backslashed: a forward-slash cmd.exe path registers and then every
        # task dispatched to it dies at spawn.
        self.assertTrue(emitted.endswith("\\System32\\cmd.exe"), emitted)
        self.assertNotIn("/", emitted)
        self.assertEqual(out[out.index("--agent-oneshot-argv") + 1], "{args} /c {prompt}")
        self.assertEqual(out[out.index("--agent-resume-oneshot-argv") + 1], "{args} /c {prompt}")
        self.assertNotIn("--no-worktree", out)

    def test_unknown_agent_rejected_not_fabricated(self) -> None:
        with self.assertRaises(AgentsPresetError) as ctx:
            expand_agents_preset("gemini", [])
        msg = str(ctx.exception)
        self.assertIn("gemini", msg)
        self.assertIn("--agent-profiles", msg)

    def test_conflict_with_explicit_agent_bin_rejected(self) -> None:
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset("claude,codex", ["--agent-bin", "claude"])

    def test_conflict_with_explicit_interactive_argv_rejected(self) -> None:
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset("codex", ["--agent-interactive-argv", "{args}"])

    def test_conflict_with_explicit_agent_profiles_rejected(self) -> None:
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset("claude,codex", ["--agent-profiles", "[]"])

    def test_conflict_with_agent_oneshot_argv_eq_form_rejected(self) -> None:
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset(
                "claude,codex", ["--agent-oneshot-argv={args} -p {prompt}"]
            )

    def test_no_conflict_with_unrelated_flags(self) -> None:
        out = expand_agents_preset(
            "claude,codex", ["--server-cid", "ws:127.0.0.1:8539-*", "--max-tasks", "8"]
        )
        self.assertIn("--agent-bin", out)

    def test_claude_default_profile_requests_stream_json(self) -> None:
        out = expand_agents_preset("claude", [])
        oneshot = out[out.index("--agent-oneshot-argv") + 1]
        # Flags precede {args} so a per-task --agent-arg can still override them.
        self.assertTrue(
            oneshot.startswith("--output-format stream-json --verbose {args}")
        )
        self.assertTrue(oneshot.endswith("-p {prompt}"))
        resume = out[out.index("--agent-resume-oneshot-argv") + 1]
        self.assertTrue(
            resume.startswith("--output-format stream-json --verbose {args}")
        )
        self.assertIn("--continue", resume)

    def test_codex_extra_profile_requests_json(self) -> None:
        out = expand_agents_preset("claude,codex", [])
        profiles = json.loads(out[out.index("--agent-profiles") + 1])
        codex = next(p for p in profiles if p["name"] == "codex")
        self.assertEqual(codex["oneshotArgv"][:2], ["exec", "--json"])
        self.assertEqual(codex["resumeOneshotArgv"][:2], ["exec", "--json"])

    def test_log_format_is_not_emitted(self) -> None:
        # agent-runner ignores --agent-log-format and a profile's logFormat
        # since A3 (accepted only so a replayed argv still starts), so the
        # presets emit neither, and a caller's own is no longer a conflict.
        out = expand_agents_preset(",".join(agent_presets.KNOWN_AGENT_PRESETS), [])
        self.assertNotIn("--agent-log-format", out)
        for p in json.loads(out[out.index("--agent-profiles") + 1]):
            self.assertNotIn("logFormat", p, p["name"])
        expand_agents_preset("claude", ["--agent-log-format", "claude-stream-json"])

    def test_claude_preset_supplies_the_event_stream_adapter(self) -> None:
        out = expand_agents_preset("claude", [])
        adapter = Path(out[out.index("--agent-stream-adapter") + 1])
        # Absolute and beside the agent-runner daemon.py launches, so the
        # adapter's protocol_version matches the runner that reads it.
        self.assertTrue(adapter.is_absolute())
        self.assertEqual(adapter.parent.name, "bin")
        self.assertEqual(adapter.stem, "harness-stream-adapter")
        # NOT asserted: that it exists. bin/ is a build artifact, unlike the
        # checked-in sandbox wrappers, so a fresh checkout has none until
        # `make build` — the runner LookPaths it per task and fails that task.

    def test_non_claude_presets_declare_no_stream_adapter(self) -> None:
        # An empty value makes the profile REFUSE an event-stream task. That
        # is a fact about the adapter, which speaks claude's protocol
        # specifically: handing it to codex would append claude's
        # --input-format/--permission-prompt-tool flags to a CLI without them.
        for name in ("codex", "agy", "opencode", "bash"):
            with self.subTest(agent=name):
                out = expand_agents_preset(name, [])
                self.assertEqual(out[out.index("--agent-stream-adapter") + 1], "")

    def test_stream_adapter_flag_always_emitted(self) -> None:
        # Emitted even when empty, so `--dry-run` states that the agent has no
        # adapter instead of leaving it to be inferred from an absent flag.
        for name in ("claude", "codex", "bash"):
            with self.subTest(agent=name):
                self.assertIn("--agent-stream-adapter", expand_agents_preset(name, []))

    def test_extra_profile_carries_stream_adapter(self) -> None:
        # The default profile takes the flag; every OTHER name rides the
        # --agent-profiles JSON, which needs the key or the second claude slot
        # in `--agents codex,claude` would silently lose event-stream support.
        out = expand_agents_preset("codex,claude", [])
        profiles = json.loads(out[out.index("--agent-profiles") + 1])
        claude = next(p for p in profiles if p["name"] == "claude")
        # stem, not endswith: on Windows the module names the adapter .exe.
        self.assertEqual(Path(claude["streamAdapter"]).stem, "harness-stream-adapter")
        self.assertEqual(out[out.index("--agent-stream-adapter") + 1], "")

    def test_conflict_with_explicit_stream_adapter_rejected(self) -> None:
        # --agents now sets this flag, so it joins the conflict list: the
        # policy is that every flag --agents emits is refused rather than
        # silently overridden or merged.
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset("claude", ["--agent-stream-adapter", "/opt/mine"])

    # Pillar B: every agent that keeps transcripts names its store, the same
    # store for its sandboxed variant (which writes to the host store), and a
    # shell names none.
    def test_every_preset_names_its_transcript_store(self) -> None:
        want = {"claude": "claude", "codex": "codex", "agy": "agy", "opencode": "opencode", "pi": "pi", "kiro": "kiro", "bash": "", "cmd": ""}
        for name, store in want.items():
            self.assertEqual(agent_presets.KNOWN_AGENT_PRESETS[name]["transcriptStore"], store, name)
            sandboxed = agent_presets.KNOWN_AGENT_PRESETS.get(f"sandbox-{name}")
            if sandboxed is not None:
                self.assertEqual(sandboxed["transcriptStore"], store, f"sandbox-{name}")

    def test_transcript_store_reaches_the_runner(self) -> None:
        out = expand_agents_preset("claude,codex", [])
        self.assertEqual(out[out.index("--agent-transcript-store") + 1], "claude")
        profiles = json.loads(out[out.index("--agent-profiles") + 1])
        self.assertEqual(profiles[0]["transcriptStore"], "codex")

    def test_conflict_with_explicit_transcript_store_rejected(self) -> None:
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset("claude", ["--agent-transcript-store", "claude"])

    # The stores are read by the transcript helper, one per runner: emitted
    # once, beside the runner this module ships with, when any preset of the
    # slot names a store — and not for a slot of shells, which has none.
    def test_transcript_helper_reaches_the_runner(self) -> None:
        out = expand_agents_preset("bash,claude,codex", [])
        self.assertEqual(out.count("--transcript-helper"), 1)
        helper = Path(out[out.index("--transcript-helper") + 1])
        self.assertEqual(helper.stem, "harness-transcript")
        self.assertEqual(helper.parent, Path(agent_presets._STREAM_ADAPTER).parent)
        self.assertNotIn("--transcript-helper", expand_agents_preset("bash", []))

    def test_conflict_with_explicit_transcript_helper_rejected(self) -> None:
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset("claude", ["--transcript-helper", "/opt/mine"])

    # How a PTY open hands over the initial prompt reaches the runner for the
    # default profile (a flag) and for an extra one (the JSON key), and every
    # preset states it, so agent_profiles_json cannot KeyError on one.
    def test_kiro_types_its_prompt_and_pins_its_engine(self) -> None:
        # kiro-cli 3.8.0's TUI drops `chat [INPUT]`, so the prompt is typed;
        # its one-shots carry it after `--` (clap refuses a dash-leading one
        # otherwise). --v3 and --trust-workspace ride every template: without
        # the engine pinned, --no-interactive runs V2; without trust, V3 loads
        # none of the worktree's hooks.
        out = expand_agents_preset("kiro", [])
        self.assertEqual(out[out.index("--agent-bin") + 1], "kiro-cli")
        self.assertEqual(out[out.index("--agent-interactive-prompt") + 1], "typed")
        for flag in ("--agent-oneshot-argv", "--agent-resume-oneshot-argv",
                     "--agent-interactive-argv", "--agent-resume-interactive-argv"):
            argv = out[out.index(flag) + 1].split()
            with self.subTest(flag=flag):
                self.assertEqual(argv[0], "chat")
                self.assertIn("--v3", argv)
                self.assertIn("--trust-workspace", argv)
                # The runner-written custom agent that allows harness-cli.
                self.assertEqual(argv[argv.index("--agent") + 1], "harness")
                if "oneshot" in flag:
                    self.assertEqual(argv[-2:], ["--", "{prompt}"])
                    self.assertIn("--no-interactive", argv)
        for flag in ("--agent-resume-oneshot-argv", "--agent-resume-interactive-argv"):
            self.assertIn("--resume", out[out.index(flag) + 1].split())

    def test_interactive_prompt_reaches_the_runner(self) -> None:
        for name, preset in agent_presets.KNOWN_AGENT_PRESETS.items():
            with self.subTest(agent=name):
                self.assertIn(preset["interactivePrompt"], ("argv", "typed"))
        out = expand_agents_preset("claude,codex", [])
        self.assertEqual(out[out.index("--agent-interactive-prompt") + 1], "argv")
        profiles = json.loads(out[out.index("--agent-profiles") + 1])
        self.assertEqual(profiles[0]["interactivePrompt"], "argv")
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset("claude", ["--agent-interactive-prompt", "typed"])

    def test_sandbox_presets_derive_their_base_agent(self) -> None:
        # Each sandbox-* preset runs its BASE agent through a pass-through
        # wrapper, so its argv must be the base's with only the wrapper's own
        # --sandbox-agent selector prefixed. Anything else means a sandboxed
        # slot silently behaves unlike its unsandboxed twin — which is how the
        # first sandbox preset lost stream-json progress and delivered a whole
        # one-shot as one final blob.
        for base in ("claude", "codex", "agy", "bash", "opencode", "pi", "kiro"):
            with self.subTest(base=base):
                sb = expand_agents_preset(f"sandbox-{base}", [])
                plain = expand_agents_preset(base, [])
                for flag in (
                    "--agent-oneshot-argv",
                    "--agent-resume-oneshot-argv",
                    "--agent-interactive-argv",
                    "--agent-resume-interactive-argv",
                ):
                    self.assertEqual(
                        sb[sb.index(flag) + 1],
                        plain[plain.index(flag) + 1],
                        f"{flag} drifted from the {base} preset",
                    )
                # The adapter is a HOST process that execs the wrapper as its
                # agent argv, so the path must be the base's unchanged — a
                # container path here would name a binary the host cannot run.
                self.assertEqual(
                    sb[sb.index("--agent-stream-adapter") + 1],
                    plain[plain.index("--agent-stream-adapter") + 1],
                )
                # A preset bin may be a path, not only a bare command name.
                # The agent is carried by the BIN, because a fresh interactive
                # launch passes no argv template at all — a selector in the
                # templates is absent exactly there, and `session new --agent
                # sandbox-bash` opened Claude Code when it lived there.
                bin_path = Path(sb[sb.index("--agent-bin") + 1])
                self.assertTrue(bin_path.is_absolute())
                self.assertEqual(bin_path.name, f"{base}-in-podman.sh")
                # Resolved against this module, so a runner started from any
                # checkout gets the wrapper that ships beside the presets it
                # just expanded.
                self.assertTrue(bin_path.exists(), f"{bin_path} does not exist")

    def test_every_sandbox_preset_declares_where_an_exec_runs(self) -> None:
        # exec-place spec P2-P4: a preset whose bin is a sandbox wrapper says
        # so (isolated) and names the entry that runs a command in the task's
        # container. A sandbox preset without the declaration would put an
        # exec admitted through exec_run on the runner's host, so the pairing
        # is checked over the whole table, the legacy alias included.
        for name, p in KNOWN_AGENT_PRESETS.items():
            with self.subTest(name=name):
                wrapped = Path(p["bin"]).name.endswith("-in-podman.sh")
                self.assertEqual(p["isolated"], wrapped)
                if not wrapped:
                    self.assertEqual(p["execEntry"], [])
                    self.assertEqual(p["forwardEntry"], [])
                    continue
                entry = Path(p["execEntry"][0])
                self.assertTrue(entry.is_absolute())
                self.assertEqual(entry.name, "exec-in-podman.sh")
                self.assertTrue(os.access(entry, os.X_OK), f"{entry} is not executable")
                self.assertEqual(p["execEntry"][1:], ["--"])
                # The forward's way in is the same entry, running the image's
                # own helper (forward-place spec F6): the Containerfile puts
                # it at that path.
                self.assertEqual(p["forwardEntry"],
                                 [*p["execEntry"], "/usr/local/bin/sandbox-connect-proxy", "forward-stdio"])
                containerfile = (entry.parent / "Containerfile").read_text()
                self.assertRegex(containerfile, r"COPY sandbox-connect-proxy +/usr/local/bin/sandbox-connect-proxy")

    def test_an_isolated_default_tells_the_runner(self) -> None:
        sb = expand_agents_preset("sandbox-bash", [])
        self.assertEqual(sb[sb.index("--agent-isolated") + 1], "true")
        # Every consumer walks this list two at a time: no bare flag.
        self.assertEqual(len(sb) % 2, 0)
        self.assertTrue(all(f.startswith("--") for f in sb[::2]), sb[::2])
        entry = shlex.split(sb[sb.index("--agent-exec-entry") + 1])
        self.assertEqual(entry, KNOWN_AGENT_PRESETS["sandbox-bash"]["execEntry"])
        fwd = shlex.split(sb[sb.index("--agent-forward-entry") + 1])
        self.assertEqual(fwd, KNOWN_AGENT_PRESETS["sandbox-bash"]["forwardEntry"])
        # Control: an unsandboxed default says neither.
        plain = expand_agents_preset("bash", [])
        self.assertNotIn("--agent-isolated", plain)
        self.assertNotIn("--agent-exec-entry", plain)
        self.assertNotIn("--agent-forward-entry", plain)

    def test_an_isolated_extra_profile_tells_the_runner(self) -> None:
        out = expand_agents_preset("bash,sandbox-bash,codex", [])
        profiles = {p["name"]: p for p in json.loads(out[out.index("--agent-profiles") + 1])}
        self.assertIs(profiles["sandbox-bash"]["isolated"], True)
        self.assertEqual(profiles["sandbox-bash"]["execEntry"], KNOWN_AGENT_PRESETS["sandbox-bash"]["execEntry"])
        self.assertEqual(profiles["sandbox-bash"]["forwardEntry"], KNOWN_AGENT_PRESETS["sandbox-bash"]["forwardEntry"])
        self.assertIs(profiles["codex"]["isolated"], False)
        self.assertEqual(profiles["codex"]["execEntry"], [])
        self.assertEqual(profiles["codex"]["forwardEntry"], [])

    def test_conflict_with_explicit_isolation_flags_rejected(self) -> None:
        for flag in ("--agent-isolated", "--agent-exec-entry", "--agent-forward-entry"):
            with self.subTest(flag=flag), self.assertRaises(AgentsPresetError):
                expand_agents_preset("claude", [flag, "x"])

    def test_harness_agent_runs_its_tools_in_the_wrapper(self) -> None:
        out = expand_agents_preset("harness-agent", [])
        flags = dict(zip(out[::2], out[1::2]))
        self.assertEqual(Path(flags["--agent-bin"]).name, "harness-agent-in-podman.sh")
        self.assertTrue(Path(flags["--agent-bin"]).exists())
        self.assertEqual(Path(flags["--agent-stream-adapter"]).name, "harness-agent")
        self.assertEqual(flags["--agent-stream-only"], "true")
        self.assertEqual(flags["--agent-isolated"], "true")
        self.assertEqual(flags["--agent-args"], "--no-network=default")
        self.assertEqual(flags["--agent-interactive-argv"], "{args} tool-server")
        p = json.loads(agent_presets.agent_profiles_json(["harness-agent", "claude", "sandbox-claude"]))
        self.assertEqual([x["streamOnly"] for x in p], [True, False, False])
        self.assertEqual(p[0]["agentArgs"], ["--no-network=default"])
        # Control: no other default is stream-only.
        self.assertNotIn("--agent-stream-only", expand_agents_preset("sandbox-claude", []))
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset("claude", ["--agent-stream-only", "true"])

    def test_harness_agent_joins_all_only_when_set_up(self) -> None:
        def names(podman: bool, binary: bool, config: bool) -> list[str]:
            with tempfile.TemporaryDirectory() as d:
                b, c = Path(d) / "harness-agent", Path(d) / "harness-agent.json"
                if binary:
                    b.write_text("")
                    b.chmod(0o755)
                if config:
                    c.write_text("{}")
                which = lambda cmd, *a, **kw: f"/usr/bin/{cmd}" if cmd == "claude" or (podman and cmd == "podman") else None
                with mock.patch.object(shutil, "which", which), \
                        mock.patch.object(agent_presets, "_HARNESS_AGENT", str(b)), \
                        mock.patch.object(agent_presets, "_HARNESS_AGENT_CONFIG", c):
                    self.assertNotIn("harness-agent", agent_presets._keyword_presets("all-sandbox"))
                    return agent_presets.launchable_presets()

        self.assertIn("harness-agent", names(True, True, True))
        for missing in ((False, True, True), (True, False, True), (True, True, False)):
            with self.subTest(missing=missing):
                self.assertNotIn("harness-agent", names(*missing))

    def test_sandbox_is_an_alias_of_sandbox_claude(self) -> None:
        # `sandbox` is what the claude-only kit was called; existing runner
        # slots and docs still name it.
        self.assertEqual(
            expand_agents_preset("sandbox", []),
            expand_agents_preset("sandbox-claude", []),
        )


# Each sandboxed agent's own "act without asking" flag. The container is the
# boundary, so the prompt the flag removes protects nothing there. claude's is
# auto mode, not bypass: a task wanting bypass adds the skip flag itself, which
# wins over --permission-mode auto in either order (claude 2.1.345).
SANDBOX_AGENT_ARGS = {
    "claude": ["--permission-mode", "auto"],
    "codex": ["--dangerously-bypass-approvals-and-sandbox"],
    "agy": ["--dangerously-skip-permissions"],
    "opencode": ["--auto"],
    "bash": [],
    "pi": ["--approve"],
    "kiro": ["--trust-all-tools"],
}


class SandboxAgentArgsTest(unittest.TestCase):
    """A sandbox-* preset carries its agent's skip-the-prompt flag itself.

    It used to be the caller's `--agent-args`, which agent-runner applies to
    the DEFAULT profile only: on a slot whose default was sandbox-claude, the
    extra sandbox-codex / sandbox-agy profiles never received theirs, and on a
    slot whose default is the host claude the same flag would have landed on
    the UNSANDBOXED agent.
    """

    def test_extra_profiles_carry_their_own_agent_args(self) -> None:
        out = expand_agents_preset(
            "claude," + ",".join(f"sandbox-{b}" for b in SANDBOX_AGENT_ARGS), []
        )
        profiles = {
            p["name"]: p for p in json.loads(out[out.index("--agent-profiles") + 1])
        }
        for base, args in SANDBOX_AGENT_ARGS.items():
            with self.subTest(base=base):
                self.assertEqual(profiles[f"sandbox-{base}"]["agentArgs"], args)

    def test_unsandboxed_presets_carry_none(self) -> None:
        # The flags are safe only behind the container. A host agent with one
        # would act unprompted on the host.
        out = expand_agents_preset("codex,claude,agy,opencode,pi,bash", [])
        self.assertNotIn("--agent-args", out)
        for p in json.loads(out[out.index("--agent-profiles") + 1]):
            with self.subTest(agent=p["name"]):
                self.assertEqual(p["agentArgs"], [])

    def test_default_sandbox_profile_emits_agent_args(self) -> None:
        out = expand_agents_preset("sandbox-claude", [])
        self.assertEqual(out[out.index("--agent-args") + 1], "--permission-mode auto")

    def test_caller_agent_args_refused_when_the_default_carries_its_own(self) -> None:
        # Go's flag package keeps the LAST value, so a second --agent-args
        # would silently replace the preset's instead of adding to it.
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset(
                "sandbox-claude", ["--agent-args", "--dangerously-skip-permissions"]
            )

    def test_caller_agent_args_still_allowed_on_a_plain_default(self) -> None:
        out = expand_agents_preset("claude,codex", ["--agent-args", "--model x"])
        self.assertNotIn("--agent-args", out)


class ApplyAgentsPresetTest(unittest.TestCase):
    """runner.py folds a caller's --agent-args into the preset's.

    A sandbox slot's --agent-args is also how the wrapper gets its OWN control
    flags (--firewall, --omit-harness-cli), so refusing it would take those
    away from every slot whose default is a sandbox-* preset.
    """

    @staticmethod
    def _agent_args(out: list[str]) -> list[str]:
        values = [out[i + 1] for i, a in enumerate(out) if a == "--agent-args"]
        return values

    def test_wrapper_flags_join_the_preset_flag(self) -> None:
        for spelling in (["--agent-args", "--firewall"], ["--agent-args=--firewall"]):
            with self.subTest(spelling=spelling):
                out = agent_presets.apply_agents_preset(
                    "sandbox-claude", ["--max-tasks", "8"] + spelling
                )
                # Exactly one, so Go's last-wins cannot drop either half.
                self.assertEqual(
                    self._agent_args(out), ["--permission-mode auto --firewall"]
                )
                self.assertEqual(out[-2:], ["--max-tasks", "8"])

    def test_the_flag_the_preset_now_carries_is_not_doubled(self) -> None:
        # A slot that still passes the preset's own flag explicitly.
        out = agent_presets.apply_agents_preset(
            "sandbox-claude,sandbox-codex", ["--agent-args", "--permission-mode auto --firewall"]
        )
        self.assertEqual(self._agent_args(out), ["--permission-mode auto --firewall"])

    def test_a_flag_value_is_not_folded_away_from_its_flag(self) -> None:
        # The preset's flag takes a value. Folding token by token dropped the
        # caller's `--permission-mode` (the preset has that token) and kept
        # its value, leaving a stray `default` that claude reads as a prompt.
        out = agent_presets.apply_agents_preset(
            "sandbox-claude", ["--agent-args", "--permission-mode default"]
        )
        self.assertEqual(
            self._agent_args(out), ["--permission-mode auto --permission-mode default"]
        )

    def test_a_slot_can_opt_its_default_into_bypass(self) -> None:
        # claude's skip flag wins over --permission-mode auto in either order,
        # so appending it is enough.
        out = agent_presets.apply_agents_preset(
            "sandbox-claude", ["--agent-args", "--dangerously-skip-permissions"]
        )
        self.assertEqual(
            self._agent_args(out), ["--permission-mode auto --dangerously-skip-permissions"]
        )

    def test_plain_default_passes_caller_args_through(self) -> None:
        args = ["--agent-args", "--model x", "--max-tasks", "8"]
        self.assertEqual(
            agent_presets.apply_agents_preset("claude,codex", args),
            expand_agents_preset("claude,codex", args) + args,
        )

    def test_conflicts_still_refused(self) -> None:
        with self.assertRaises(AgentsPresetError):
            agent_presets.apply_agents_preset(
                "sandbox-claude", ["--agent-args", "--firewall", "--agent-bin", "x"]
            )


class AllAgentsTest(unittest.TestCase):
    """`--agents all`: every preset this host can launch, nothing it cannot."""

    def _expand(self, on_path: set[str], existing: list[str] | None = None) -> list[str]:
        def fake_which(cmd: str, *a, **kw):
            return f"/usr/bin/{cmd}" if cmd in on_path else None

        # harness-agent's own condition is a file of this host, not the PATH.
        with mock.patch.object(shutil, "which", fake_which), \
                mock.patch.object(agent_presets, "_HARNESS_AGENT_CONFIG", Path("/nonexistent")):
            return expand_agents_preset("all", existing or [])

    @staticmethod
    def _names(out: list[str]) -> list[str]:
        default = Path(out[out.index("--agent-bin") + 1]).name
        extra = []
        if "--agent-profiles" in out:
            extra = [p["name"] for p in json.loads(out[out.index("--agent-profiles") + 1])]
        return [default] + extra

    def test_every_launchable_preset_in_table_order(self) -> None:
        if os.name == "nt":
            self.skipTest("bash resolution differs on Windows; see BashBinTest")
        out = self._expand({"claude", "codex", "agy", "opencode", "pi", "bash", "podman"})
        self.assertEqual(
            self._names(out),
            [
                "claude", "codex", "agy", "opencode", "pi", "bash",
                "sandbox-claude", "sandbox-codex", "sandbox-agy",
                "sandbox-bash", "sandbox-opencode", "sandbox-pi",
            ],
        )

    def test_cmd_joins_all_where_cmd_exe_exists(self) -> None:
        # Its bin is an absolute Windows path, so on any other host it never
        # resolves and `all` leaves it out without an OS check of its own.
        cmd = agent_presets.KNOWN_AGENT_PRESETS["cmd"]["bin"]
        self.assertEqual(self._names(self._expand({"claude", "bash", cmd}))[-1], "cmd")
        self.assertNotIn("cmd", self._names(self._expand({"claude", "bash"})))

    def test_missing_bins_are_left_out(self) -> None:
        # agent-runner only WARNS on an unresolvable bin, so a profile for a
        # missing agent would be offered and then fail every task.
        out = self._expand({"claude", "codex", "podman"})
        self.assertEqual(
            self._names(out), ["claude", "codex", "sandbox-claude", "sandbox-codex"]
        )

    def test_no_podman_means_no_sandbox_profiles(self) -> None:
        # The wrappers ship in the repo, so their own existence says nothing.
        out = self._expand({"claude", "codex"})
        self.assertEqual(self._names(out), ["claude", "codex"])

    def test_legacy_sandbox_alias_is_not_a_second_profile(self) -> None:
        out = self._expand({"claude", "podman"})
        self.assertNotIn("sandbox", self._names(out))

    def test_first_launchable_becomes_the_default(self) -> None:
        out = self._expand({"codex"})
        self.assertEqual(out[out.index("--agent-bin") + 1], "codex")
        self.assertNotIn("--agent-profiles", out)

    def test_nothing_launchable_is_an_error(self) -> None:
        with self.assertRaises(AgentsPresetError):
            self._expand(set())

    def test_all_does_not_combine_with_names(self) -> None:
        with self.assertRaises(AgentsPresetError):
            expand_agents_preset("all,claude", [])


class AllRefusesSlotAgentArgsTest(unittest.TestCase):
    """An `all` slot refuses runner --agent-args, whatever they contain.

    agent-runner hands --agent-args to the DEFAULT profile only, which in an
    `all` slot is one agent out of eleven — the unsandboxed claude. A
    skip-the-prompt flag meant for the sandbox lands there, a wrapper control
    (--firewall) reaches a claude that does not know it, and a --model reaches
    one agent. Refused by meaning rather than by matching flag names, which
    differ per agent and have more than one spelling each.
    """

    def test_expand_refuses(self) -> None:
        for flag in (["--agent-args", "--model x"], ["--agent-args=--x"]):
            with self.subTest(flag=flag), self.assertRaises(AgentsPresetError) as ctx:
                expand_agents_preset("all", flag)
            self.assertIn("--agent-arg", str(ctx.exception))

    def test_apply_refuses_instead_of_folding(self) -> None:
        with self.assertRaises(AgentsPresetError):
            agent_presets.apply_agents_preset("all", ["--agent-args", "--dangerously-skip-permissions"])

    def test_named_lists_still_take_agent_args(self) -> None:
        out = agent_presets.apply_agents_preset("claude,codex", ["--agent-args", "--model x"])
        self.assertIn("--agent-args", out)


class AllSandboxTest(unittest.TestCase):
    """`--agents all-sandbox`: the sandbox-* part of `all`, so a slot whose
    every agent runs in the container — and sandbox-claude, not the host
    claude, is its default profile."""

    _names = staticmethod(AllAgentsTest._names)

    def _expand_sandbox(self, on_path: set[str], existing: list[str] | None = None) -> list[str]:
        def fake_which(cmd: str, *a, **kw):
            return f"/usr/bin/{cmd}" if cmd in on_path else None

        with mock.patch.object(shutil, "which", fake_which):
            return expand_agents_preset("all-sandbox", existing or [])

    def test_only_sandbox_presets_in_table_order(self) -> None:
        if os.name == "nt":
            self.skipTest("bash resolution differs on Windows; see BashBinTest")
        out = self._expand_sandbox({"claude", "codex", "agy", "opencode", "pi", "bash", "podman"})
        self.assertEqual(
            self._names(out),
            # The default is named by its bin: sandbox-claude's wrapper.
            ["claude-in-podman.sh", "sandbox-codex", "sandbox-agy",
             "sandbox-bash", "sandbox-opencode", "sandbox-pi"],
        )
        # The default profile carries its own skip-the-prompt flag, as any
        # sandbox-* default does.
        self.assertEqual(out[out.index("--agent-args") + 1], "--permission-mode auto")

    def test_no_podman_is_an_error_not_an_unsandboxed_slot(self) -> None:
        with self.assertRaises(AgentsPresetError) as ctx:
            self._expand_sandbox({"claude", "codex"})
        self.assertIn("podman", str(ctx.exception))

    def test_does_not_combine_with_names(self) -> None:
        for csv in ("all-sandbox,claude", "all,all-sandbox"):
            with self.subTest(csv=csv), self.assertRaises(AgentsPresetError):
                expand_agents_preset(csv, [])

    def test_refuses_slot_agent_args(self) -> None:
        # They would reach sandbox-claude alone, not the other five.
        with self.assertRaises(AgentsPresetError):
            agent_presets.apply_agents_preset("all-sandbox", ["--agent-args", "--firewall"])


class BashBinTest(unittest.TestCase):
    """`bash` must never be resolved by name on Windows.

    The bug: the preset shipped `"bin": "bash"`, the runner's exec.LookPath
    found C:\\Windows\\System32\\bash.exe — the WSL launcher — and every task
    submitted to the profile died with `execvpe(/bin/bash) failed` inside a
    Linux namespace that has none of this checkout. The profile registered
    fine, so the failure only showed up per task. Observed on a Windows runner,
    not hypothetical.

    Run on POSIX by faking the Windows layout, since that is where these tests
    run and the resolution is pure.
    """

    def setUp(self) -> None:
        self._dir = tempfile.TemporaryDirectory()
        # Resolved, because the search walks up from git.exe with
        # Path.resolve() and the temp root is a symlink on some platforms.
        self.root = Path(self._dir.name).resolve()
        # A System32 bash exists on every Windows box and must never be picked.
        self.wsl = self.root / "Windows" / "System32" / "bash.exe"
        self.wsl.parent.mkdir(parents=True)
        self.wsl.touch()

    def tearDown(self) -> None:
        self._dir.cleanup()

    def _git_install(self, git_rel: str) -> tuple[Path, Path]:
        """Lay out a Git for Windows tree; return (git.exe, bin/bash.exe)."""
        git = self.root / git_rel
        git.parent.mkdir(parents=True, exist_ok=True)
        git.touch()
        bash = self.root / "Program Files" / "Git" / "bin" / "bash.exe"
        bash.parent.mkdir(parents=True, exist_ok=True)
        bash.touch()
        return git, bash

    def _resolve(self, which_git: str | None, env: dict[str, str]) -> str:
        def fake_which(cmd: str, *a, **kw):
            return which_git if cmd == "git" else str(self.wsl)

        # _windows_bash rather than bash_bin: os.name cannot be faked here,
        # because Path() takes its flavour from it and WindowsPath refuses to
        # instantiate on POSIX, so the fake tree could not be built at all.
        with mock.patch.object(shutil, "which", fake_which), \
                mock.patch.dict(os.environ, env, clear=True):
            return agent_presets._windows_bash()

    def test_posix_uses_the_bare_name(self) -> None:
        if os.name == "nt":
            self.skipTest("POSIX branch")
        self.assertEqual(bash_bin(), "bash")

    def test_derived_from_git_on_path(self) -> None:
        git, bash = self._git_install("Program Files/Git/cmd/git.exe")
        self.assertEqual(self._resolve(str(git), {}), str(bash))

    def test_derived_from_git_bashs_own_git(self) -> None:
        # Inside Git Bash, `which git` answers <root>/usr/bin/git.exe, one level
        # deeper than the PATH install's <root>/cmd/git.exe.
        git, bash = self._git_install("Program Files/Git/usr/bin/git.exe")
        self.assertEqual(self._resolve(str(git), {}), str(bash))

    def test_found_via_program_files_without_git_on_path(self) -> None:
        _, bash = self._git_install("Program Files/Git/cmd/git.exe")
        env = {"ProgramFiles": str(self.root / "Program Files")}
        self.assertEqual(self._resolve(None, env), str(bash))

    def test_never_the_wsl_launcher(self) -> None:
        # No Git anywhere, but a bash IS on PATH. The old code took that one;
        # the answer has to be "none", not that one.
        self.assertEqual(self._resolve(None, {}), "")

    def test_absent_bash_is_falsy_for_the_dummy_harness_branch(self) -> None:
        # scripts/dummy-harness.py branches on the empty string to ship no bash
        # profile at all, so this must stay falsy rather than becoming a bare
        # name again.
        self.assertFalse(self._resolve(None, {}))


if __name__ == "__main__":
    unittest.main()
