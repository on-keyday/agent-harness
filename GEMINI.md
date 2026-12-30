If `HARNESS_TASK_ID` is unset, you are NOT inside a harness task (a plain clone,
say), and the rest of this section does not apply. Asked to use or set up the
harness, follow `.claude/skills/harness-setup/SKILL.md`: the server and runner
are long-lived daemons, not something to start and stop per task.

If it is set, this task runs inside a harness-managed worktree.

- `harness-cli` is on PATH; `HARNESS_*` env vars are pre-set by the runner.
- Read the harness-cli skill for agent-to-agent messaging on the agentboard:
  run `harness-cli skill harness-cli` (works in any agent), or open
  `.claude/skills/harness-cli/SKILL.md` / `.agents/skills/harness-cli/SKILL.md`.
- Your inbound agentboard topic is `chat.<first-8-hex-of-HARNESS_TASK_ID>`;
  the server subscribes you to it. There is no board-wide discovery topic.

Harness-injected files in this worktree are NOT your work — do not commit them
as your own: this file (CLAUDE.md/AGENTS.md/GEMINI.md), `.claude/`, and
`.agents/skills/`. If you intentionally add project-specific content to
one of them, that addition IS legitimate work and may be committed.
