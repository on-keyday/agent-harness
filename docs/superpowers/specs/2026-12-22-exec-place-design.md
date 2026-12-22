# Where an exec runs — `exec_run` inside the task's environment, `exec_host` on the runner's host — Design

Date: 2026-12-22

Status: IMPLEMENTED (2026-12-22) for the podman `sandbox-*` presets (runc and
gVisor). Firecracker stays refused (§7). Answers issue ca55f2ab, proposal [0].
P10 and P11 were added the same day, on the operator's reading of the first
build.

## 1. Intent

`exec <task> -- <cmd>` ran the command on the runner's host, as the runner's
user, in the task's worktree — also when the task's agent ran inside a
sandbox. A holder of `exec_run` over a sandboxed task therefore reached more
than that task's own agent: the host's network, the other worktrees, the
runner's files. Granting `exec_run` over a sandboxed task undid the sandbox
for whoever held the grant.

The invariant after this change: **`exec_run` over T reaches at most what T's
agent reaches.** Leaving T's environment is a second, separately grantable
bit, `exec_host`, which a grant condition can bound to named actions.

## 2. The code before

- `exec_run` was `OpenExecRun`'s central bit (`authority/need.go`,
  `centralCap`); the raw-argv / action split was `execGate`
  (`server/exec_run.go`), under an `ActionSet` condition that applied to
  `exec_run` alone (grant-conditions spec C9).
- The runner ran the argv with `exec.Command` in the worktree
  (`runner/exec_run.go`, `handleExecRun`), with the environment a task in that
  tree gets (`BuildAgentEnv`). Nothing asked which agent profile the task ran
  under.
- A sandboxed agent is an agent profile whose `bin` is the podman wrapper
  (`scripts/agent_presets.py`, the `sandbox-*` derivation). Nothing on the
  profile said so: "sandboxed" was a property of a file name.

## 3. Decisions

**operator** = chosen by the human (issue ca55f2ab, proposal [0] and its
decision text, 2026-12-22). **this spec** = chosen by the author while
building; those rows are the ones to check.

| # | Decision | Decided by |
| --- | --- | --- |
| P1 | **Two bits, one per place.** `exec_run` = run where T's own agent runs. `exec_host` (new, grantable, bit 44) = run on the runner's host as the runner's user. Neither implies the other. The request says which (`exec --host`); the server picks the bit from that flag alone (`authority.ExecPlaceCap`). `exec ls` lists and `exec kill` stops an exec through the bit of the place it runs in | operator (the split); this spec (the flag picks the bit) |
| P2 | **The profile declares the environment, not the agent's name.** An agent profile carries `isolated` (its agent does not run in the runner's own environment) and `execEntry` (an argv prefix that runs a command inside that environment). `sandbox-*` get both in the one derivation in `agent_presets.py`. An entry on a profile that is not isolated is refused at runner startup | operator |
| P3 | **The runner decides where an `exec_run` exec runs, from its own current profile of the task's recorded name.** The server sends the name (`RunnerExecRunBody.agent_profile`) and the flag (`host`). Isolated with an entry: through the entry. Not isolated: on the host, which is that task's environment. Isolated with no entry, or a name the runner does not have: refused, naming `exec --host`. **This replaces "the runner advertises each profile to the server"** in the decision text — see §4 | this spec |
| P4 | **The podman entry enters the task's running container** (`scripts/sandbox/exec-in-podman.sh`): found by a label the wrapper now sets (`harness.task=<task id>`), as the agent's uid and gid, with the agent process's own environment, in the task's working directory. No container (the agent ended; a runtime with none): refused, never the host | this spec |
| P5 | **`ActionSet` applies to both bits**, alone or together (`exec_run,exec_host=actions:<id>`). `exec_host=actions:<id>` is how the host is opened to named actions only. A condition bounds its own bit's place | operator (`exec_host=actions:<id>`); this spec (both in one override) |
| P6 | **Editing an action** (C11's R2) is checked once per place: for a holder whose `exec_host` is bounded to action sets, the editor's own `exec_host` must be held, unconditioned and cover the holder's reach. `exec_run` is checked as before | this spec |
| P7 | **On a task whose profile is not isolated the two places are the same place**, and the bits stay distinct: `--host` there still needs `exec_host`, and an unconditioned `exec_run` there does what a bounded `exec_host` forbids. The caps catalog says so. `warn=action_overlap` covers an `ActionSet`-conditioned `exec_host` as it does `exec_run`, and names the other place's bit when that one is held without such a condition over a common target: on any task, isolated or not, a command run through `exec_run` writes the worktree files a host action reads (found by the pre-commit review; the first version left it unwarned) | this spec |
| P8 | **A resume under another profile moves the place**, since P3 reads the task's current recorded profile. Keeping a task sandboxed is the launcher's job (`--agents all-sandbox` on the slot) | operator |
| P9 | **`exec_host` is tier strong**; `exec_run` stays mid | this spec |
| P10 | **Each task records where its `exec_run` runs**, from its runner's report at the start of the run (not from the runner's hello): `sandbox`, `host`, or `unknown` when no report came. A fourth value, `refused`, is the report for a profile that is isolated with no entry (P3's refusal): the runner does know the answer there, and showing it as `unknown` would hide that `exec_host` is the only exec on that task. The record is display only: P3 still decides each exec. CLI, TUI and WebUI show it (§8) | operator (record it per task from the start report; three values; all three UIs); this spec (`refused`; a message of its own, §6) |
| P11 | **`exec_run` is bound to the task's run.** On a task that is not running or detached it is refused (`task_ended`), a raw command and an action alike, on every profile. `exec_host` still reaches an ended task's worktree. Why: §5.1 | operator (2026-12-22, after the first build) |

## 4. Why the runner decides (P3), and what that costs

The decision text had the runner advertise, per profile, "isolated" and "has
an entry", and the server choose from that. Built differently, for these
reasons:

- **No stale answer.** An advertisement is a copy of the runner's
  configuration taken at registration. The runner's own `ProfileSet` at the
  moment of the exec is the configuration. A server acting on a copy could
  send "run on the host" for a profile that has since become isolated.
- **Fail-closed without a rule.** Under the advertised design a runner that
  advertises nothing (an old build) would have to be read as "not isolated"
  (wrong for a sandbox slot) or "isolated, no entry" (breaks every exec on an
  old runner anyway). Here an old runner cannot decode the new body at all and
  the exec fails (§6).
- **The registration handshake is unchanged.** `RunnerHello` is on the path
  the harness upgrades itself through; this change does not touch it.
- **The bits mean the same thing on every task.** With the server choosing, a
  bare `exec` on a non-isolated task could be admitted through either bit,
  and `exec_host=actions:<id>` would have had no effect there.

Costs:

- **The server does not know in advance where `exec_run` over T leads.** What
  the UIs show before an exec is the runner's report from the start of T's
  run (P10), which is a copy: a runner whose profiles were changed and
  reloaded since may decide an exec differently from what the task's row
  says. The runs view shows the place of an exec once it runs
  (`place=task|host`); the refusal names `exec --host`.
- **`--host` on a non-isolated task needs `exec_host`** although it runs where
  a bare `exec` does (P7).
- One more variable-length field on a streamed body (not a datagram).

## 5. What a holder of each bit gets

| T | `exec T -- cmd` (`exec_run`) | `exec --host T -- cmd` (`exec_host`) |
| --- | --- | --- |
| running or detached, profile not isolated | on the host, in the worktree (unchanged) | the same place |
| running or detached, isolated, entry | inside the agent's container | on the host |
| running or detached, isolated, no entry | refused by the runner | on the host |
| running or detached, a name the runner does not have | refused by the runner | on the host |
| any other status (ended, queued, held), every profile | refused by the server: `task_ended` (P11) | on the host |

Both go on needing the worktree to exist and the runner to hold the repo's
root. An action (`--action`) follows the same table: the place is the flag's,
the object is the action.

### 5.1 Why `exec_run` ends with the run (P11)

The first build checked nothing about the task's status: an exec needed the
worktree to exist and nothing else, and no test covered an ended task. What
followed from that:

- On an ended task with an isolated profile the entry refused it (no
  container), so `exec_run` already did not reach it.
- On an ended task whose profile is not isolated it ran on the host, in a
  tree no agent was working in. `exec_run` is "run where T's agent runs", and
  after the run there is no agent and no such place: what ran there was a host
  process, which is `exec_host`'s meaning.
- So whether `exec_run` reached an ended task depended on the profile, through
  a refusal made by a script on the runner.

P11 makes it one rule, on the server, for every profile, and the same rule
file transfer and forwards already go by (`handleOpenFileTransfer`,
`handleOpenPortForward`: the task is running or detached). The check sits
after the capability gate, so a caller without `exec_run` over T is answered
`permission_denied` as before and learns nothing of T's status from it.

Costs:

- Looking at what an ended task left in its worktree with a command now needs
  `exec_host` on every profile (before: only on an isolated one). The git and
  transcript reads do not go through exec and still answer for an ended task.
- A queued task and a task held across a deliberate server restart are
  refused too, as file transfer and forwards refuse them.
- The check is made when the exec opens. An exec opened while the task ran is
  not stopped when the task ends: inside a sandbox it ends with the
  container, on a profile that is not isolated it keeps running on the host
  (§11).

An entry for an ended sandboxed task is not built: the task's own wrapper
flags decide what its agent reached, and only the running container has them
applied.

**Grants persisted as a number.** A grant stored as the previous `all`
(43 bits) keeps `exec_run` and does not gain `exec_host`: over a sandboxed
task its holder now runs inside the sandbox. The operator's own connections
hold the current `all`.

## 6. Wire

`runner/protocol/message.bgn`:

- `Capability.exec_host = 0x80000000000`; `all = 0xfffffffffff`.
- `ExecRunRequest.host :u1`, `RunnerExecRunRequest.host :u1`,
  `ExecRunInfo.host :u1` — each taken from that message's reserved bits.
- `RunnerExecRunBody.agent_profile_len :u8` + `agent_profile` appended.
- `ExecRunStatus.task_ended` appended (P11).
- P10: `enum ExecRunPlace` (`unknown` 0, `host`, `sandbox`, `refused`, and
  `withheld`, which only the server says, below);
  `RunnerMessageType.task_exec_place` appended, carrying
  `TaskExecPlace{task_id, place}`; `RunnerHelloResponse.reads_task_exec_place`
  (from a reserved bit); `TaskInfo.exec_run_place` appended.

Skew: a runner that predates the body field cannot decode the body and
reports the exec failed; a new runner reading an old server's body fails the
same way. Exec works again when both are current.

The place report is a message of its own, sent just before `TaskStarted`,
and not a field of `TaskStarted`: a changed `TaskStarted` would stop tasks
from starting between a server and a runner of different builds. A runner
sends it only to a server whose hello answer set `reads_task_exec_place`, so
an older server never meets a message kind it cannot decode; a runner that
predates it sends none and its tasks read `unknown`. `TaskInfo` travels on
the list stream, so the appended byte is in no datagram; a client older than
the server fails to decode a listing, as with every appended `TaskInfo` field.

Persisted: the server's WAL gains the event `task_exec_place` with the place
as a number (`exec_run_place`), not as a wire-encoded format. A resume resets
the record to `unknown` until the new run's report; a run re-adopted after a
deliberate server restart keeps it (the runner does not report again).

## 7. Sandbox kinds

| Kind | `exec_run` | Evidence |
| --- | --- | --- |
| podman, runc, proxy firewall (the default) | inside the container | `scripts/sandbox/probe_exec.sh` |
| podman, runc, `--no-firewall` | inside the container | `probe_exec.sh --no-firewall` |
| podman, `--runtime=gvisor` | inside the container; the exec's bounding set lacks `net_raw`, which the agent's has | `probe_exec.sh --runtime=gvisor` |
| `--runtime=firecracker` | **refused** (no container to enter); `exec_host` required | the entry's "no running sandbox container" refusal |
| a remote sandbox behind a KVM guest runner | the guest's runner is the task's runner; its profiles decide as anywhere | not measured here |

What the probe measures: the uid and gid, `no_new_privs` and the seccomp mode
equal the agent's; every capability set is a subset of the agent's; the
environment equals the agent's plus `HARNESS_EXEC_ID`; the working directory;
the exit code; stdin; the refusal; and that killing the entry's process group
ends the command inside the container (podman's exec session outlives its
client, so the entry leaves a detached reaper that kills by that variable).

## 8. Surfaces

| | CLI | TUI | WebUI |
| --- | --- | --- | --- |
| run on the host | `exec --host` | cmdline `exec --host`; the action form's `where` row | cmdline `exec --host`; a checkbox in the action dialog and in the task sheet's command dialog (new UI) |
| see the place of a running exec | `exec ls` (`place=`), `--json` (`place`) | execs modal, `place` column | a `place=` badge on the connections screen's exec rows (new UI); `exec ls` on the cmdline |
| see where `exec_run` runs for a task (P10) | `ls` (`exec_run=sandbox\|host\|refused\|unknown`), `ls --json` / `session ls --json` (`exec_run_place`) | the task detail popup, `exec_run:` row | the task row's meta line (old page); the task sheet's 情報 rows (new UI) |
| grant `exec_host` | `--caps`, `--scope-for`, `--grant-condition exec_host=actions:<id>` | authority picker; the override's action checklist | caps chips; the override's action checklist |
| read what the bit means | `caps` | the same catalog text (`cli/verb/caps.go`) wherever the surface shows it | the same catalog text |

The place is shown once the task has started a run, every value printed,
`unknown` included; a task that has started none has no such field. It stays
on an ended task, where it says where the ended run's agent ran (`exec_run`
itself is refused there, P11).

The one row a confined caller gets of its direct creator (`parentRow`) does
not carry the place: sandboxed or not is how the creator was launched, left
out with its agent profile. That row keeps `started_at`, so a zeroed place
would have printed `unknown`, which means "the runner reported nothing"; the
row carries `withheld` instead and the clients print no place for it (found
by the pre-commit review). A runner reporting `withheld`, or a value this
server does not know, is stored as `unknown`.

Not offered: the ssh gateway's exec always runs in the task's environment
(`exec_run`), so `ssh` to a task whose profile is isolated goes through the
entry or is refused, and the gateway's sshd-parent mode is refused through an
entry; the old WebUI page's action modal and per-task command prompt have no
host control (its cmdline does: that page takes no new controls).

## 9. Upgrading a slot

A slot started from a recorded argv keeps that argv, which has no
`--agent-isolated` / `--agent-exec-entry` and no `isolated` key in
`--agent-profiles`. Until it is brought down and up again with `--agents …`,
its sandbox profiles read as not isolated and `exec_run` runs on the host as
before. Registered units re-expand `--agents` on restart. A container started
by the previous wrapper has no label; `exec_run` over it is refused until its
task is resumed.

`--agent-isolated` takes a value (`true` / `false`), unlike a Go bool flag:
the `--agents` expansion is a list of flag/value pairs that
`scripts/kvm-runner/kvm-runner.py` walks two at a time to turn host paths into
the guest's, the entry's program among them.

## 10. Tests

- `authority`: the need and scope bit per place; the overlap warning for a
  host condition.
- `server/gate`, `server`: each bit refused for the other place by name;
  `exec_host=actions:<id>` bounds the host alone; list and kill by place; the
  profile and flag reach the runner; the action-edit gate per place.
- `runner`: `execPlaceArgv` for every row of §5; profile validation; the
  place report per profile kind, sent before `TaskStarted` and only to a
  server that reads it.
- `server`: `exec_run` refused `task_ended` on every status but running and
  detached, with the same request allowed while live and `exec_host` allowed
  on the ended task; the report recorded from the task's own runner only,
  replayed from the WAL, reset by a resume.
- `scripts/verify_authz`, group `exec-place` (in `make authz-test`): each
  refusal against a running harness with its allowed twin beside it,
  including `exec_run`, file and forward on an ended sandboxed task (each
  allowed on it while live) and `exec_host` allowed on it.
- `scripts/sandbox/test_exec_in_podman.py`: the entry's refusals against a
  stand-in podman; `probe_exec.sh` for what only a real container shows.

## 11. Open

- The command of a host exec still gets T's auth ticket in its environment
  (issue b4b1b6c2); this change leaves that as it was. Inside the sandbox the
  command has the agent's own environment, so it carries what T's agent
  already carries and nothing else.
- **A host action that runs or reads worktree files is not a bound on the
  host.** T's own agent writes the worktree, so `exec_host=actions:<id>` over
  a sandboxed T keeps the host closed only for actions whose command and
  inputs live outside it. The warning (P7) covers the holder's own
  `exec_run` / `file_write`; nothing checks an action's definition.
- A profile whose bin is a podman wrapper and which declares no isolation
  (§9) is named in a runner startup warning; nothing shows it on a client.
- `exec kill`'s declared need (`authority.RequestNeed`) lists either place's
  bit with no later requirement, while the gate asks for the bit of the
  exec's own place; a reader of the need (`caps` hints) can say `exec_run`
  suffices for a host exec, which then answers not-found.
- If the `podman exec` client dies while the entry's shell survives, the
  entry stops its reaper and the command stays in the container, out of
  `exec kill`'s reach (it remains inside the sandbox).
- Firecracker has no entry (§7).
- An entry for an ended sandboxed task (§5.1).
- An exec opened through `exec_run` while the task ran is not stopped when
  the task ends (§5.1); forwards are reaped at that point, execs are not.
- A task that was already running when its runner or server was upgraded
  reads `exec_run=unknown` until its next run: the report is made at a start
  only (P10).
