# An agent loop outside the sandbox

Status: proposed. Written against main 5a4dac86 and checked
against its code by a second reader; nothing here has been run yet.

## 1. Intent

An agent whose model loop runs on the runner's host, while every command and
every file access runs in a sandbox with no network at all. It is for work that
reads text an attacker may have written.

Today's sandboxed agents run their loop inside. The sandbox must then reach the
model API, and that API can fetch URLs, search and call MCP servers on the
provider's side, where the egress allowlist does not apply. The credential
injector sees method and path only; issue baa41b46 adds a check of the body.
Here the sandboxed code has no path to the API, so it cannot ask for any of it.

- **Goals:** a sandbox that can run with no network; requests composed only by the loop;
  the provider key never in the sandbox; usable from the existing stream UIs.
- **Non-goals:** replacing Claude Code, codex or pi for daily work; subagents,
  MCP, web tools; Windows and macOS runners.
- **Failure even if it works:** the loop opening a path in the worktree itself,
  or a fallback that runs a tool on the host when the sandbox does not start.

## 2. Approaches

| | For | Against |
|---|---|---|
| A. Claude Agent SDK / CLI with `--tools ""` and custom tools | compaction, resume and permissions exist | reads host config from many places, each switched off separately, and a release can add more; Claude only |
| **B. A loop of our own, in Go (chosen)** | the request has only the fields we write; any provider; one static binary | compaction and resume are ours to write; fewer features |

B: operator, 2026-12-24.

## 3. Shape

Not a second sandbox: the wrapper, image, worktree mounts, toolchains, seccomp
profile and the exec and forward entries are today's. New are the loop on the
host, the tool server that runs in the container instead of an agent, and the
no-network mode.

```
runner ── harness-agent --dir D --prompt P -- harness-agent-in-podman.sh <args>     (host)
              │  │ HTTPS: provider, with the key
              │  └─ child: the sandbox wrapper, stdio = tool protocol
              ▼
        neutral stream protocol (runner/streamagent)
                     container, no network:  harness-agent tool-server
```

- The runner already starts `<streamAdapter> --dir … --prompt … -- <agent argv>`
  with the wrapper as the agent argv (`runner/streamtask.go`, read).
  `harness-agent` is a second adapter in that place. The wire does not change.
  The runner gains one thing any profile can say: it serves streams only (below).
- One container for the task's life. When it ends, the loop reports `exit`; it
  does not start another and does not run tools elsewhere.
- `harness-agent` becomes an agent of the wrapper's table: the same static binary
  (`CGO_ENABLED=0`), bind-mounted read-only, run as `tool-server`. No config
  mounts, no credential.
- The profile is stream-only. A PTY or one-shot open on it is refused at the
  open, before a worktree exists. Today only the reverse is refused, a stream
  without an adapter (`runner/session.go`); a PTY open would run the wrapper.
- **Agentboard.** It is woken as any other agent is. The wake is a user turn
  that says there is mail, and other agents then read it with `harness-cli`; here
  the loop reads the inbox itself, on the host with the task's ticket, and gives
  the model the text. So the board works under
  `--no-network` too. The sending half is a fifth tool, `agent_send`: what
  `harness-cli agent send` is to other agents (topic, text, the message it
  answers), run by the loop on the host, because the container may have no way to
  the server. Where it may go is the server's board reach for the task, as for
  any agent; the loop adds no rule of its own. A message is a way out for what
  the agent read, and its reader may follow what it says.
- **`--omit-harness-cli` takes the board away too.** The flag means that the
  agent has no control plane, not that one file is missing. With it in the
  wrapper's arguments the loop offers no `agent_send`, reads no inbox and drops
  wakes without a model call. It decides from the arguments it was started with,
  never from what the tool server says. There is no second switch.
- The loop reports `working` / `idle` itself, on the host, through
  `harness-cli lifecycle`: a background stream run ends on that signal only
  (`server/runmode.go`).
- The loop passes `HARNESS_TASK_ID` to the wrapper: exec and forward find the
  container by it.

## 4. No network: `--no-network`

An ordinary flag of the wrapper, for any sandboxed agent: podman's
`--network=none`, with no proxy, injector or harness-server carve-out. It says
nothing about `harness-cli`, which stays in the container unless
`--omit-harness-cli` is given, as in every mode: `harness-cli skill` and `help`
need no server (measured with no network), and a verb that dials one fails with
the network's own error. (An agent whose own loop
is inside, such as claude, starts under it and cannot reach its model.)

`harness-agent`'s profile passes it by default, and a task may choose another mode with
the wrapper's usual flags, as for any other agent. Nothing about `harness-agent` is
locked: arguments come from whoever starts the task, never from the sandboxed
code, and that caller can already start a sandbox with a network. The summary
line and `probe.sh` say which mode a run has.

- Flags that contradict each other in one task's arguments (`--no-network
  --allow-domain=…`) exit 2, as the wrapper's other conflicts do. A mode the task
  names replaces the profile's default; it is not a conflict with it.
- Host-wide settings that open something (`SANDBOX_PROXY_ALLOW`,
  `HARNESS_SANDBOX_HOST_HTTP`) have no effect under it.
- It is a mode of its own, not `--no-firewall` with a flag added: that mode warns
  about `--allow-domain` and goes on. Every place that tests the mode has to be
  read for this one. Not under `--runtime=firecracker` yet, which builds its own
  network: exit 2.
- Dependencies come from the toolchain mounts, prepared before the start. The Go
  build cache is read-write and shared by the host's sandboxes; under this flag
  it is one per task, or the output would reach a networked sandbox by it.

`exec` and `forward` enter the container through `podman exec`. Whoever holds
those bits can carry data in and out; that is the holder's act, not the agent's.

What still leaves: the conversation, to the provider; the worktree, to whoever
reads it; the answer, to whoever reads the session.

## 5. The request

Built from Go structs, never from a decoded map or text the sandbox returned:

- `POST /api/v1/chat/completions`, streamed. Fields: `model`, `messages`,
  `tools` (`type: "function"` only), `max_tokens`, `stream`, usage reporting,
  and a fixed `plugins` entry switching the web plugin off, since an account
  default can switch it on for a request that does not name it.
- `model` comes from the operator's config. A `:online` suffix and `@preset/`
  are refused at start: both turn on provider-side tools.
- Images only as `data:` URLs the loop encodes from bytes the tool server
  returned, for listed image types under a size cap. No PDFs.
- Redirects are not followed. The base URL must be https.

A tool result is always a JSON string value, so text in it cannot become a field.

## 6. Tools

`shell`, `read`, `write`, `edit`. All four run in the tool server; `agent_send`
(§3) is the only tool the loop runs itself. The loop
never opens the worktree, so links and FIFOs planted there are the sandbox's
problem; instruction files (`AGENTS.md`, `CLAUDE.md`) are read through `read`
as well, and enter the conversation as data from the repository.

- **Skills.** At the start the tool server lists the skills in the worktree
  (`.agents/skills`, else `.claude/skills`: the injected ones and the
  repository's own); the loop puts each name and description in the conversation,
  and the model opens one with `read`. None is filtered out; `harness-cli skill
  <name>` works too where the binary is there. The loop tells the model whether
  it is, and whether the server can be reached from the container: some skills,
  and the instruction file the runner writes when a repository has none, assume
  both. The user's own skills under the host's home are not mounted.

- NDJSON over the child's stdio: `{id, tool, args}` and
  `{id, content, is_error, exit_code, truncated}`.
- The loop treats the tool server as hostile: bounded line length, an unknown
  or repeated id is an error, a deadline per call, results cut at a cap that
  says so.
- A command runs under the tool server's uid, so it can kill the server or forge
  its answers. That changes what the model is told and nothing on the host.
- `shell` has a timeout and kills its process group; what left the group by
  `setsid` ends with the container. An interrupt cancels the
  HTTP request and the running command; the session goes on.
- No approvals: the sandbox is the bound. The adapter does not advertise them.

## 7. Limits, failures, records

- Per turn: a maximum of model calls. Per session: a cost ceiling from the
  provider's reported cost, and a token ceiling where it reports none. Reaching
  one ends the turn with an error naming it.
- 429 and 5xx are retried with backoff, a bounded number of times.
- A full context ends the turn with an error in step 1; nothing is dropped
  silently.
- Config and key: `~/.config/harness/`, the key in a file of its own that must
  not be readable by others. The key is in no argv and no child's environment.
- Each session is appended as JSONL under `<state>/harness/harness-agent/`, on the host.

- **Results the runner does not keep.** Task-end cleanup removes a worktree whose
  only changes are gitignored files or files the harness injects (`AGENTS.md`,
  `CLAUDE.md`, ...), as for every agent. Step 1 leaves that; the session record
  holds what `write` and `edit` were given.
- **What the model can be shown.** The repository's git directory is mounted
  whole, so other branches, and a credential kept in `.git/config`, can reach the
  provider. Do not keep one there.

## 8. Steps

1. This document without resume and compaction. Done when one real job (read an
   untrusted file, change code, run its tests) finishes from the TUI and WebUI.
2. Resume, compaction, `transcript` / `usage` support.
3. Later, if wanted: gVisor and Firecracker, more providers, selected harness
   operations as tools the loop runs.

## 9. Tests

- Against a fake provider: every request holds only the §5 fields, also when a
  tool result contains `mcp_servers`, `openrouter:web_fetch` or an image URL.
- In a real container (`probe.sh`): DNS, the provider, the harness server, the
  LAN and the host's loopback are unreachable, and the key is in no readable
  environment or file. Control: the same probe under `sandbox-bash
  --no-firewall` reaches them.
- Each refusal of §4 and §5 beside an accepted twin; a task's own network mode
  replacing the profile's default.
- A wake brings the message text into the conversation; `agent_send` arrives, and
  one outside the task's board reach is refused by the server. Under
  `--omit-harness-cli` the tool is in no request and a wake starts no turn; under
  `--no-network` alone both work.
- A tool server that floods, stalls, repeats an id or exits: the loop reports it
  and runs nothing on the host.
- Interrupt during a request and during a command; `finish`; cancel leaves no
  container.
- Live, TUI and WebUI: a turn, a follow-up turn, an interrupt.

## 10. Decisions

| # | Decision | Decided-by |
|---|---|---|
| D1 | Own loop in Go; OpenRouter; four tools; embedded images only; prove one job first | operator, 2026-12-24 |
| D2 | It is a stream adapter; the sandbox wrapper is its child | author |
| D3 | `--network=none` rather than an empty allowlist: no proxy is left to get wrong | author |
| D4 | Chat Completions, not Responses: fewer provider-side tools in its schema | author |
| D5 | Its own key file, not pi's `auth.json` | author |
| D6 | Git directories as in every other sandbox (writable unless `--git-readonly`); the agent may commit | author; no special case for `harness-agent`: operator, 2026-12-24 |
| D7 | podman (runc) first; gVisor and Firecracker later | author |
| D8 | `--no-network` is a general flag and `harness-agent`'s default, not locked, and independent of `--omit-harness-cli` | operator questioned the lock and the coupling, 2026-12-24 |
| D9 | Stream-only is a property any profile may declare; refused at the open. Clients learning it (a wire change) comes later | author |
| D10 | Board: woken, reads and sends (`agent_send`) under the task's ordinary reach, done by the loop; none of it under `--omit-harness-cli` | author; no special case: operator, 2026-12-24 |
| D11 | Named `harness-agent`: profile, binary, wrapper agent | operator, 2026-12-24 |

## 11. For the builder to settle

- Numbers for the caps in §6 and §7, from the real job in step 1.
