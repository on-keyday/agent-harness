# Editing a runner's roots from a client

Status: approved (operator, 2026-12-24) and built; §11 says where the build differs. Read against main f26cd7e3.

## 1. Intent

A runner's repos and concurrency live in its roots file on its own host. Changing
them means getting onto that machine, finding the file and editing JSON. With
five machines the operator does not do it by hand and hands it to an agent, which
spends tokens on finding the same file and format each time.

The runner already rereads the file while running
(`2026-12-04-runner-roots-reload-design.md`). What is missing is a way to write it
from the TUI, the WebUI or one command.

- **Goals:** the four operations of §3 from a runner's row, with no JSON to
  write; a mistake refused by the runner before anything is written; the result
  in use when the answer arrives.
- **Non-goals:** the agents a runner offers and its other start arguments; the
  sandbox's or an agent's own config files; keys; a copy of the configuration
  kept by the server; changing several runners in one request; writing `update`
  entries.
- **Failure even if it works:** a runner that did not opt in is changed; a
  request changes a line it did not name; a client can write a command that the
  runner's host will run.

## 2. What this reverses

The roots-file and roots-reload designs both say roots are not set from the server
or a client: they are the runner owner's statement of what a remote server may
make the host touch. This gives that up **on runners that opt in** (E2).

What it is worth, per runner:

- A runner that offers an agent outside a sandbox: little is given up. Whoever may
  start a task there can already write the roots file from inside it.
- A runner that offers sandboxed agents only: something is. A new root is a
  directory that tasks, file transfer and git queries can then reach.

The new right separates people only where `spawn` does. Today `spawn` cannot be
limited to some agents, so a holder of it on a runner with an unsandboxed agent
has this right in effect. That is a separate issue
(`feature:spawn-limited-to-agents`).

## 3. Operations

| Operation | Input | Refused when |
|---|---|---|
| add a root | absolute path, `worktree`, `inject` | already listed; not an existing directory; `worktree` on and the path is not the top of a git work tree or bare repository with a commit |
| change a root | a listed path, `worktree` and/or `inject` | not listed; the same git check when `worktree` is turned on |
| remove a root | a listed path | not listed; it is the last one (a roots file must have one) |
| set `max_tasks` | 1..8192 | out of range |

- The defaults are the file's: `worktree` on, `inject` as `worktree`. In a change,
  what is not named keeps the value in effect, so turning `worktree` off on a
  default root leaves its injection on. The forms show both switches.
- The git check is `worktreeRootProblem` (`runner/worktree_check.go`). In a file
  edited by hand it only warns, because the repository may be made later. Here
  somebody is waiting for the answer, so it refuses.
- What exists stays: a running task on a removed root, a task's recorded worktree
  mode, tasks above a lowered `max_tasks` (reload design R7, R11). A removal's
  confirmation gives the number of live tasks on that root.
- `update` entries are not shown or written. The operations a machine offers are
  in its maintenance list already; their commands stay on the machine, where
  writing one is running anything as the runner's user, on other machines too when
  the entry targets them.

## 4. The runner's side

A request is an operation, not a new file, so two clients do not overwrite each
other. The runner, holding `RootsWatcher`'s lock:

1. refuses unless started with `--roots-file` and the file **on disk** says
   `"remote_edit": true`;
2. reads and parses the file as it is now, not the state in use. A file that does
   not parse refuses the request, with the reason: it may be somebody's
   half-finished edit;
3. applies the operation, checks it (§3), marshals, and parses its own output;
4. writes a temporary file beside the target, with its mode, and renames it over
   it. A symlink is followed and its target replaced. If the file's stat changed
   since step 2, it refuses instead;
5. takes the result into use as a reread does, reports it to the server
   (`runner_config`), and then answers. The next poll must not see it as another
   change.

Other settings survive because `RootsConfig` carries all of the file. Its layout
does not: `MarshalRootsConfig` writes its own indentation and leaves out values
equal to the default. JSON has no comments to lose. `RootsConfig` must gain
`remote_edit`, or the first edit would switch editing off.

Between the stat in step 4 and the rename, a save by hand can still be lost. The
window is microseconds and needs both at once; accepted.

## 5. Wire

- `RunnerRequestType` and `RunnerMessageType` each gain one kind (appended): the
  operation with a request id and who asked (`by`, as `RunUpdateRequest`), and
  its answer: a status, a message, and the entry as it is now.
- `RunnerConfig` gains `remote_edit` from its reserved bits. It is sent after
  every hello, so the hello needs no change. The server puts it on `RunnerInfo`,
  and the clients offer the controls only where it is 1. A runner from before
  never sets it, so it is never sent the new request.
- One datagram each way, checked with `CheckControlMessage`; a path that does not
  fit is refused, not cut.
- The server waits 10 s. Then the answer is "no answer; the change may have been
  made", since that is what is known.
- Order: server, then runners. **`remote_edit` goes into a file only after its
  runner is updated:** an older one refuses an unknown key, and with it in the
  file does not start.

## 6. Who may

A new capability bit, `runner_edit` (the 49th; the WebUI's numbers hold 53). No
other bit implies it.

- Scoped as `runner_maint` is: by the binding of the runner's key, and global for
  a runner on an unbound key. No grant condition at first; one naming runners
  (`runner_set`) can be added when somebody needs to hand the bit down.
- Tier strong. In the WebUI group `runner・server` (`verb.CapGroup`).
- An `all` granted before does not gain it, as with every bit.
- Server and runner each log who, which operation, and the entry before and after.

## 7. Surfaces

| Surface | |
|---|---|
| CLI | `runner roots add [--worktree=on\|off] [--inject=on\|off] <runner> <path>`, `runner roots set …` (the same flags), `runner roots rm <runner> <path>`, `runner max-tasks <runner> <N>` |
| TUI | a key on the runners table: the roots as a list with add, change and remove, and `max_tasks`; also typed |
| WebUI (new page) | the same on the runner's card; also typed |
| `ls`, `ls --json`, runner details | whether the runner takes edits |
| `agent-runner` | `--write-roots-file` can write the key |
| docs | `docs/operations.md`, "Runner roots" |

`<runner>` is the id prefix `runner maint` takes, or an enrollment label when only
one key has it. Every answer prints the entry as it is now, e.g.
`gate-1: added /srv/repo (worktree=on inject=on)`. A runner that does not take
edits says how to allow it, naming the file.

The old WebUI page gets nothing: it is not used any more.

## 8. Verification

- Runner tests: each operation, each refusal of §3 beside one that succeeds; the
  other keys of a full file unchanged after each operation, `update` and
  `remote_edit` included; no opt-in, a file that does not parse, and a file
  changed between read and write leave the bytes as they were; the poll after an
  edit reports nothing.
- Server tests: no bit, a scope that does not cover the runner, a runner without
  the flag, no answer in time. The refusals and their controls join
  `scripts/verify_authz`.
- Live on a dummy harness, TUI and WebUI by keys and clicks: add a repo and start
  a task in it without restarting the runner; remove it while the task runs, and
  the task goes on.
- An old runner with a new server, and the reverse (`scripts/wire-skew-check.sh`).
- Windows: the path as typed there (`C:\…`) is stored in the file's form, and the
  rename replaces the file.

## 9. Decisions

| # | Decision | Decided by |
|---|---|---|
| E1 | Operations as buttons and one-line commands, not a remote file editor | operator, 2026-12-24 (easier than asking an agent); the form is the author's |
| E2 | Opt-in per runner, in the roots file itself, off by default | author, put to the operator and approved 2026-12-24 |
| E3 | Its own capability bit | the same |
| E4 | `update` entries are not editable | the same |
| E5 | The four operations of §3 | the same |
| E6 | The agents a runner offers are left out | operator, 2026-12-24 |
| E7 | Refuse a worktree root that would not work, where the file only warns | author |
| E8 | The bit's name, scope and tier; no grant condition yet | author |
| E9 | The runner answers after the change is in use | author |

Alternatives: a server-kept configuration pushed to runners (paths differ per
machine, so little is shared, and it raises which copy is right); maintenance
operations that copy files (works today, but needs setup per machine and has no
form in the UIs).

## 10. Left to the builder

- Names on the wire, the TUI key, and how the list and the form look.
- Whether an older server ignores a set reserved bit of `RunnerConfig`; if not,
  the runner sends it only to a server that says it reads it.

## 11. Amendment — decided while building (2026-12-24)

Each is the builder's. The first two change §5.

- **The hello says that a build takes edits** (`RunnerFeatures.edit_roots`, a
  reserved bit). With `RunnerConfig.remote_edit` alone, a runner from before and
  one that did not opt in look the same, and only the second may be told to write
  the key: the first would not start on it. `ls` therefore shows
  `remote_edit=on`, `off` or `unsupported`.
- **A runner that did not opt in is sent the request**, and refuses it. §7 wants
  the refusal to name the file, whose path only the runner knows; and the file on
  disk decides (§4.1), which may be newer than what the server was told. A runner
  whose hello lacks the bit above is sent nothing: it would drop its connection.
- `RunnerInfo` had no reserved bits left, so it gains one byte. Clients are built
  with their server.
- The answer to a removal gives the number of live tasks on that root, counted by
  the server whether or not the caller sees them. The TUI and the WebUI also give it in
  the question before.
- A form sends only the switches that were changed, so one somebody else changed
  meanwhile is not put back.
- A name that is both one runner's id prefix and another's label is refused as
  ambiguous, as is a label shared by two keys or two connected runners.
- Names: `agent-runner --roots-remote-edit` (with `--write-roots-file`), TUI `E` on
  the runners table, WebUI **📁 Roots…** on the runner card.
- An answer goes out only on the connection its request came on. After a reconnect
  it is lost and the caller is told "no answer" (§5).

Open:

- **`update` can be reached indirectly.** Any existing directory can be added,
  also the one that holds the roots file. A holder of `runner_edit` who may also
  start tasks or write files there can then write `update` commands, on a runner
  that offers only sandboxed agents too. §2 accepts that a new root is reachable
  but does not name this case. Refusing such a root would also refuse a checkout
  that keeps its roots file inside (`make local-up`), and other directories of
  the runner's user (shell startup files) lead to the same. Nothing is refused;
  `docs/operations.md` says what the bit amounts to.
- The written file belongs to the runner's user. Its permission bits are kept,
  another owner, group or ACL is not.
- Windows was compiled for, not run. Paths are compared as written, so
  `c:/srv/repo` and `C:/srv/repo` count as two roots there.
