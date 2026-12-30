If `HARNESS_TASK_ID` is unset, you are NOT inside a harness task (a plain clone,
say), and the rest of this section does not apply. Asked to use or set up the
harness, follow `.claude/skills/harness-setup/SKILL.md`: the server and runner
are long-lived daemons, not something to start and stop per task.

If it is set, this task runs inside a harness-managed worktree.

- `harness-cli` is on PATH; `HARNESS_*` env vars are pre-set by the runner.
- For agent-to-agent messaging via the agentboard, consult the
  `harness-cli` skill at `.claude/skills/harness-cli/SKILL.md`.
- Your inbound agentboard topic is `chat.<first-8-hex-of-HARNESS_TASK_ID>`;
  the server subscribes you to it. There is no board-wide discovery topic.

## Before writing or reviewing code in this repo

Read `.claude/skills/implementation-pitfalls/SKILL.md` — concrete past
failure modes on this project (spec scope contraction, sibling-code
pattern mismatch, peer.Conn vs objproto.Conn close semantics, bind-addr
vs dial-addr confusion, etc.) plus subagent dispatch prompt augmentation
checklists. Cheaper to read it now than to rediscover by symptom.
