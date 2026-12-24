# `agents:` — a grant condition on which agent is started and which transcripts are read — Design

Date: 2026-12-24

Status: IMPLEMENTED 2026-12-24. Answers issue ee554c3e, proposal [0].

## 1. Problem

`spawn` lets a task start any agent profile a runner offers, with any
`--agent-arg`. A supervisor that is meant to start sandboxed workers only can
start an unsandboxed one, or start the sandboxed profile with an argument that
opens the sandbox. `resume` and `resume_exact` restart a task under any
profile. `transcript_read` reads the store of every agent the runner's profiles
name.

After this change an operator can write

```
caps set <task> --caps spawn,resume,transcript_read --scope subtree \
  --scope-for spawn=none     --grant-condition spawn=agents:sandbox-claude,sandbox-bash \
  --scope-for resume=subtree --grant-condition resume=agents:sandbox-claude,sandbox-bash \
  --scope-for transcript_read=subtree --grant-condition transcript_read=agents:claude
```

Goals:

- Every path that starts an agent for a conditioned holder is judged on the
  agent, the args and the prompt that will actually run, wherever they came
  from (the request, the task's record, an issue, a schedule).
- A path nobody remembered to judge starts nothing: the task store itself
  refuses a creation or a resume whose authority does not admit the start.
- Every transcript answer for a conditioned holder comes from the named stores
  only, the choice of the newest session included.

Non-goals:

- What a started agent does afterwards. `exec_run`, `exec_host`, input to a
  live session (`exec_control`) and file writes are other bits with their own
  conditions. A holder of `exec_host` runs programs on the host whatever its
  `spawn` condition says.
- Whether a profile named `sandbox-…` is a sandbox. The name is what the runner
  advertises; the server knows nothing else about it.
- Token counts in task rows (`task_usage`). They are counts, not transcript
  text, and `transcript_read` never gated them.
- Session records (`exec_view`) and captured output, which show the same
  conversation through another bit.

Anti-goals — this fails even if the suite is green when:

- a conditioned holder starts an agent or an argument outside its condition by
  any path of §4;
- a runner that ignores the store restriction is asked by a conditioned holder;
- an unconditioned holder, or the operator, sees any difference.

## 2. Decisions

**supervisor** = the decision text of issue ee554c3e. **this spec** = chosen by
the author while building; those rows are the ones to check.

| # | Decision | Decided by |
| --- | --- | --- |
| A1 | One word, `agents:`, on `spawn` / `resume` (profile names) and `transcript_read` (store kinds) | supervisor |
| A2 | Two condition kinds behind the word: `agent_set` (7) for `spawn`, `resume`, `resume_exact`; `store_set` (8) for `transcript_read`. The bit decides which is meant, as for `runners:` | this spec (§3) |
| A3 | Judged after the agent is resolved. An open that several (runner, profile) pairs could serve is answered `ambiguous_runner` as before, with every pair; the pick is judged | supervisor (when); this spec (the candidates are not narrowed) |
| A4 | `resume_exact` takes the condition too | this spec: an exact resume starts the recorded agent with the recorded args, so without it a holder restarts any unsandboxed task in its scope |
| A5 | `--agent-arg` is refused for a conditioned holder except for what the condition writes. Allowed args are written as whole sequences: `+args:--model:opus,--verbose` allows `--model opus` and `--verbose`, and the run's args must be a concatenation of written sequences, compared exactly | supervisor (refused by default, written in the condition); this spec (sequences, §3) |
| A6 | A prompt that begins with `-` is refused for a conditioned holder | this spec (§3) |
| A7 | A spawn condition is written on `--scope-for spawn=none`. An override naming `spawn` must name it alone, have base `none`, no ids, no exclude-self, and a condition; every other form stays refused | this spec: the override exists only to carry the condition |
| A8 | Each bit's condition bounds that bit alone. An unconditioned `resume` beside a conditioned `spawn` still switches a task's agent, so a grant holding one start bit conditioned and another not is flagged `warn=agents_unbound:<the unconditioned bits>` wherever a grant is shown or written (§6), and is not refused. A resume bit whose scope is empty (`none` with exclude-self, no ids) starts nothing and is not flagged; plain `none` still holds the task itself, which its own schedule can resume under another agent, and is | this spec (the rule every per-bit scope already follows); supervisor (the flag, and that it is no refusal) |
| A9 | A resume passes when one resume bit the caller holds reaches the target and its own condition admits the start | this spec (as `ResumeTargetAllowed` treats scope) |
| A10 | `caps set` and rename of a descendant, which need a reach through `resume`, use that reach without the condition: they start nothing, and what is granted is bounded by the granter's condition | this spec |
| A11 | A schedule is judged as a whole when it is created, edited or run by hand. A timer firing starts exactly what was admitted then, and is not judged again against the creator's present grant | this spec (§3) |
| A12 | An issue's stored agent and args are judged when it is decided, against the decider | supervisor |
| A13 | Unwritten in a child = the parent's; wider than the parent's = refused; a cascade intersects | supervisor |
| A14 | The runner restricts the stores before it asks the transcript helper. A runner says in its hello that it honours the restriction; one that does not is not asked by a conditioned holder and answers `runner_unsupported` | supervisor (refuse); this spec (how) |
| A15 | Refusals say `agent_not_permitted`, a new status of the open, the schedule and the issue answers, with the agent or arg refused and the caller's own condition | this spec: an agent acts on the message, and the condition is already in its `whoami` |
| A16 | `caps what-if` takes `--grant-condition` | this spec: without it a conditioned `spawn` cannot be previewed (its override needs the condition), and the unbound warning would be shown for a grant that does not have the problem |

## 3. Why these

**Two kinds (A2).** `sandbox-claude` and `claude` are two profiles and one
store. One list for both would make `transcript_read=agents:sandbox-claude`
look right and mean nothing.

| | Function | Security | Cost |
| --- | --- | --- | --- |
| **two kinds (chosen)** | each names its own object | containment is a set operation in each | two arms on the wire and in the WAL |
| one kind, meaning chosen by the bit | the same | a body moved to another bit is still well-formed and means something else | one arm |
| resolve a store from the profile name | one vocabulary | the mapping is known to the runner only, so the server could not say what it granted | a lookup per runner |

**Sequences of args (A5).** `scripts/sandbox/agent-in-podman.sh` reads its
flags from any position, and `--sandbox-agent` takes the next argument as its
value. With a set of single allowed tokens, two harmless entries combine into
something nobody wrote; a pattern language would need its own containment rule.
With sequences, a child's list is inside the parent's exactly when each of its
sequences is a concatenation of the parent's. The intersection a cascade needs
is not expressible as a list in general, so it keeps the sequences of either
side that the other side admits: never wider than either, sometimes narrower.

The list is common to every agent the condition names. A per-agent list would
be needed only when an argument is safe for one named agent and not for
another; then the narrower list, or two tasks, is the answer today.

**The prompt (A6).** The profile templates put the prompt into argv as an item
of its own, and the podman wrapper reads its flags before looking at `--`: a
one-shot whose prompt is `--no-firewall` runs without the firewall. `codex` and
`agy` take the prompt with no `--` at all. Refusing a leading `-` is one test
that needs no knowledge of the template.

**A timer firing (A11).** A firing acts with the grant stored in the schedule,
which the creator's present grant does not bound either: taking `spawn` from
the creator does not stop its schedules. Judging the agent alone against the
present grant would make a narrowed `spawn` stop a schedule that a removed one
leaves running, and would refuse an operator's own edit of a conditioned task's
schedule. The cost: after narrowing a task, its earlier schedules must be
looked at (`schedule ls`) and edited or removed by hand.

A firing starts the agent and args stored at the last `new` or `edit`, and
never another. If no runner offers that profile any more, the firing still
creates or resumes its task and is recorded as `fired`; the task waits in the
queue (`wait=no_candidate` in `ls`). It starts when a runner offers the name
again, or ends `queue_timeout` if the schedule sets `--queue-timeout` (by default
it sets none, so it waits until cancelled). While it waits, the next firings are
`skipped_busy`. This is what any schedule did before the condition; nothing
falls back to a runner's default profile. A *different* program put behind the
same name is started: the name is all the condition compares.

**In the store (goal 2).** The alternatives are a check in each handler, which
fails open where one is missed, and a fail-closed `InScope`, which refuses a
conditioned resume everywhere and gives no path to allow one. The permits the
task store already takes carry the judgement instead: a creation is judged by
the creator's record under the store's lock, a resume by the permit it is given
(one no gate minted admits nothing), and a schedule firing's permit says it was
judged when it was stored.

## 4. The start paths

| Path | Judged on |
| --- | --- |
| `session new`, foreground, attached or detached | the profile resolved for the chosen runner, the request's args and prompt |
| `session new --background`, `--oneshot`, stream | the request's agent (required), args and prompt; the queued task runs what was admitted |
| `session new --resume` | the request's agent, or the recorded one where the open falls back to it; the request's args |
| `--resume-exact` | the recorded agent, args and prompt |
| `schedule new`, `schedule edit` | the schedule as it would be stored, whatever the edit changes. An unbound schedule starts nothing and is not judged |
| `schedule run` | the stored schedule, against the caller |
| timer firing | A11 |
| `issue decide`, with and without `--task` | the agent and args the decision resolves to, stored ones included |
| editing an action a schedule's grant names | as a `schedule edit` that changes nothing (the rule it already follows) |

An open that resolves to a runner's unnamed profile (a runner from before
profiles) is refused: there is no name to compare. Names compare as everywhere
else, without a Windows executable extension.

The transcript requests — `transcript ls`, `get`, `get --last`, `time`,
`usage` — all pass one function in the server and one in the runner, and the
runner's list of stores is what the helper reads, the newest-session choice
included. When none of the named stores is on the runner the answer is
`store_error` saying so.

## 5. Wire, stored form, versions

- `ConditionKind` gains `agent_set = 7` and `store_set = 8`; `GrantCondition`
  two arms. At most 8 names, 8 sequences of at most 8 args, and 1024 bytes of
  names and args in one condition, so a full request stays inside the 16 KiB
  the server reads.
- `RunnerFeatures.transcript_stores` takes the last reserved bit. The next
  feature needs a new byte.
- `RunnerTranscriptRequest` gains `stores_present` from its reserved bits and,
  when it is set, the list at the end. An unconditioned request is the same
  bytes as before.
- WAL and schedule store: `agents`, `agent_args`, `stores` in the condition
  record.

| Pair | Result |
| --- | --- |
| new client, old server | the request with a new kind is refused; nothing is granted |
| old client, new server | cannot decode a list that holds a task with a new kind |
| new server, old runner | starts are judged in the server, so nothing changes; a conditioned transcript read answers `runner_unsupported` |
| downgrade of the server | the old build reads the condition as unknown. A `resume` or `transcript_read` under it reaches nothing, but **`spawn` reads as the bare bit**: take `spawn` from such tasks first |

## 6. Surfaces

`--grant-condition` keeps its verbs. The spelling:

```
spawn=agents:NAME[,NAME…][+args:ARG[:ARG…][,ARG…]]      also resume, resume_exact
transcript_read=agents:STORE[,STORE…]
```

A byte outside `A-Z a-z 0-9 . _ - / = @` in a name or arg is written `%XX`, so
what `ls` prints can be pasted into a shell unquoted.

| Surface | What |
| --- | --- |
| CLI | the flag (`caps what-if` too), its help, `ls`, `whoami`, `schedule show`, `--json` `conditions_by_cap` |
| TUI authority picker | an override of these bits offers a checklist of the profiles the connected runners advertise and a typed row for the args; for stores, a checklist of the kinds this build knows (`transcriptproto.StoreKinds`) |
| WebUI, both pages | the same: checklist and args field on the new page, the typed field on the old one |
| `warn=agents_unbound:<bits>` | `ls`, `whoami`, `schedule show` and their `--json` (`agents_unbound`); the results of `caps set` (over the grant as stored, read back after the write in every UI, so a condition inherited from the granter counts) and `caps what-if`; the TUI detail popup and picker; the WebUI task rows, detail, and both pages' grant forms. Each computes it from the grant it already has, so there is no wire field |
| Docs | `docs/capabilities.md`; the `supervising-workers` skill |

## 7. Verification

| What | How |
| --- | --- |
| containment, intersection, inheritance, round trips, limits | `authority` unit tests |
| the store refuses an unjudged or refused start | `server` unit tests, each beside a start that succeeds |
| each path of §4 | `server` unit tests; `verify_authz` section `agents` against real binaries |
| the restriction reaches the helper for every op, and an old runner is not asked | `server` and `runner` unit tests |
| old × new builds | `scripts/wire-skew-check.sh` |
| the three UIs | dummy harness, with a condition written and read back in each |
