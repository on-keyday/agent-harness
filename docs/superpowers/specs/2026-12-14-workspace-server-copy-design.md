# A workspace can be kept on the server and pulled on another PC

Date: 2026-12-14
Issue: 4252b21c6cdc1d7eca9cd78261cd3619 (proposal 0)
Extends: `2026-08-24-workspace-startup-config-design.md` (the workspace file)

## Problem

A workspace lives only in the client's `.harness/config`. To use it from a
second PC the operator copies that file by hand. Nothing else works: its task
ids are 32 hex characters, which the workspace spec itself names as the reason
the file is written by tools and not by hand ("The values that would be written
down are not typeable by hand").

The workspace spec ruled out server state because "a declaration held
server-side could never enact itself" — the forwards and the resume are a
client's acts. That reason is about EXECUTING a workspace. Keeping a copy of its
text so another client can fetch it executes nothing, so the reason does not
reach this.

## Scope

IN: a named copy of one workspace's text on the server, and verbs to push a
local workspace there, pull it back into a local file, list, show, remove and
rename the copies. The local file stays the only thing any client applies.

OUT:

- **Applying from the server.** `apply`, the start-up apply and the reconnect
  apply read the local file only (operator, proposal 0). A client with no local
  copy pulls first. Reading the server copy directly at start-up was proposal 1,
  which the operator did not choose.
- **Merging two edited copies.** A push or pull over a copy that changed on the
  other side is refused; `--force` replaces. No line-level merge.
- **Remembering which PC pushed.** A copy records when it was written and by
  which principal (`operator`, or a task id). All operator connections are the
  same principal, so two PCs are not told apart. Not built: the refusal names the
  time, which is what tells the operator a different PC wrote it.

## Decisions

| # | Decision | Decided by |
| --- | --- | --- |
| W0 | Local file stays authoritative; add push / pull / `ls --server` / `rm --server` and rename; apply reads the local file only | operator (proposal 0, 2026-12-14) |
| W1 | The collision rules: push refuses when the rev it last pulled or pushed differs from the server's, `--force` overwrites; pull refuses when a local block of that name exists with different content, `--force` replaces, `--as OTHER` imports under another name; `rename OLD NEW` locally and `rename --server` (refused when NEW exists); a refusal names the other side's task count and last update | operator (proposal 0, 2026-12-14) |
| W2 | **Unit and name (issue question 1)**: one copy per workspace, keyed by its `[workspace NAME]` name. The stored text is that workspace's block exactly as `workspace show NAME` prints it | proposed, not operator-decided |
| W3 | **Whose (issue question 2)**: one namespace per server, shared by every principal that holds the bit. Two new grantable bits, `workspace_view` (list, show, pull) and `workspace_edit` (push, rm, rename); neither is in a task's default grant, the operator holds both through `all`. No task scope | proposed, not operator-decided — **open question for the operator**: who may read and write |
| W4 | **Persistence (issue question 3)**: `<data-dir>/workspaces.json`, rewritten whole and atomically, outside the WAL — the schedules / issues pattern. No `--data-dir`: memory only, with a logged warning. A file that does not parse stops the server from starting | proposed, not operator-decided |
| W5 | **Collision (issue question 4)**: a server-wide revision counter. Every push and every server rename takes the next value; the server checks the rev a push expects under its lock, so two PCs cannot both pass | proposed, not operator-decided |
| W6 | The client records the rev it last pulled or pushed as a `server-rev` key in `[workspace NAME]` | proposed, not operator-decided |
| W7 | The server checks a pushed text with `wsconfig.Parse` (the file grammar, moved out of `cli/workspace`); the forward / grid / ssh-gateway value grammars are checked by the pushing client and again by the pulling client | proposed, not operator-decided |
| W8 | `workspace show --server [NAME]` prints a stored copy without writing anything | proposed, not operator-decided |
| W9 | Limits: name 1–64 bytes, text 64 KiB, 256 copies; refused, never cut | proposed, not operator-decided |
| W10 | WebUI: `ls --server`, `show --server`, `rm --server`, `rename --server` only; push and pull are omitted | proposed, not operator-decided |

### W2 — one copy per workspace

The workspace is the unit the operator names in every other verb (`save`,
`apply`, `rm`, `forward add`), and a file holds several of them, some of which
belong to one PC only. A whole-file copy would make a push from PC A delete a
workspace that only PC B has. So the unit is the workspace, and the stored text
is its block: the `[workspace NAME]` header, its keys and its task blocks, as
`wsconfig.Block` renders them. Comments are not carried; the D12 rule of the
workspace spec (a write re-renders the span) already drops them inside a span.

### W3 — who may read and write

Discovery, content read and destruction, by the classification the board and
issue verbs use:

| verb | class | bit |
| --- | --- | --- |
| `ls --server` | discovery | `workspace_view` |
| `show --server`, `pull` | content read | `workspace_view` |
| `push`, `rm --server`, `rename --server` | write / destruction | `workspace_edit` |

The bits are independent: `workspace_edit` alone may push but not read back. A
read-only grant is the case the split exists for (a task that may look up which
tasks a workspace declares, not change it).

The content holds task ids, server addresses and repo paths, and no secret (the
workspace spec has no PSK key). A task id reveals that a task exists. No task
scope is applied: a stored workspace has no owning task to scope against, and
filtering task blocks by the reader's scope would make a pull write a partial
workspace and the next push delete the blocks the reader could not see. The bit
is the whole gate, and granting it is the operator saying the holder may see
those ids. This is the "who may read and write" question the issue reserved for
the operator, and it is answered here only as a proposal.

Not operator-only: the memory rule that only the power to re-grant is
operator-only applies, and both bits are grantable with `caps set` like any
other.

**What an in-task agent can do.** A task's `harness-cli` does not read
`.harness/config` at all (`HARNESS_AUTH_TICKET` set — workspace spec,
"Location"). So in a task, `push` and `pull` refuse with that reason, and
`ls --server`, `show --server`, `rm --server` and `rename --server` work, gated
by the bits.

### W4 — a file beside `issues.json`

The copies are not task state and nothing replays them, so the WAL has no
business holding them. `schedules.json` and `issues.json` are the precedent: a
JSON file in the data dir, rewritten whole and atomically (`writeFileAtomic`),
`version: 1`. It is a new file, so there is no older format on disk to read,
and no WAL record changes: the DISK axis of a `.bgn` change (a wire format
embedded in a persisted record) is not reached. The `.bgn` change is wire only.

### W5, W6 — the revision

A rev that restarted at 1 per name would let a deleted-and-recreated copy reuse
a rev a stale PC still holds, and that PC's push would pass the check and
overwrite a copy it never saw. A server-wide counter (`next_rev` in the file)
never reuses a value, so equality means "the copy I last saw".

The client keeps that value in its own file, as `server-rev = N` under
`[workspace NAME]`:

- A push sends `expected_rev = server-rev` (0 when the key is absent). The
  server compares it with the copy's rev (0 when there is no copy) and refuses
  on a difference unless `force`. On success it answers the new rev, and the
  client writes it to `server-rev`.
- A pull writes `server-rev` = the copy's rev, except under `--as OTHER`: that
  block is a COPY, and tracking NAME's rev under OTHER would make a later
  `push OTHER` compare against the wrong copy. It is written with no
  `server-rev`.
- A local `rename OLD NEW` drops `server-rev`: NEW has never been pushed.
- `workspace save` keeps it (`Merge` carries it from the existing block).
- The key is never sent: a push strips it, and the server refuses a text that
  carries one. A pull's comparison ignores it.

Literal consequences of W1 that this spec keeps rather than softens:

- A local block that was never pushed (no `server-rev`) pushed over an existing
  copy is refused — the operator has not seen that copy.
- A block whose copy was removed on the server (`rm --server` from another PC)
  is refused on push, expected N against 0: the other PC changed it, by
  deleting it. `--force` recreates it.
- `rm --server` and `rename --server` take no expected rev. The proposal gives
  them none; both are typed by name and print what they removed or moved.

### W7 — where the text is checked

The operator's text says the server checks the text with the existing parser
when it saves. The daemons may not build package `cli` or anything under it
except `cli/cliopts` (`connauth/daemon_deps_test.go`,
`TestDaemonsDoNotBuildPackageCli`), and `cli/workspace` imports `cli` for the
forward parser. So the file grammar — `Parse`, the `File` / `Workspace` /
`Task` types, `Set`, `Remove`, `Block` — moves to a new top-level package
`wsconfig`, which imports only `runner/protocol` and `shlex`. `cli/workspace`
keeps the parts that need `cli` (`Validate`, `ForwardIdentity`, `Merge`,
`Load`) and re-exports the moved types as aliases, so its callers are
unchanged apart from four methods that become functions
(`Validate`, `Declares`, `AddForward`, `RemoveForward`: a method cannot be
declared on a type from another package).

The server runs `wsconfig.Parse` on a pushed text and refuses it unless it
holds exactly one workspace, named as the request names it, with no
`server-rev` key. That covers every header, key and enum, the task ids and the
`resume-prompt` grammar. The value grammars owned by `cli` (forward specs, the
grid string, the ssh-gateway address) are checked by `workspace.Validate` in the
pushing client before it sends and in the pulling client before it writes. A
copy a client cannot apply therefore never reaches a local file even if a
client skipped its check. What this costs: a text with a bad forward value can
be stored by a client that does not run `Validate`; every client in this
repository runs it.

The server rename re-renders the stored text with the new name through the same
package, so the headers of the workspace and of every task block follow.

### W8 — `show --server`

`pull` writes the file; there was no way to look at a copy before deciding to
pull it, or to see what a refusal is talking about. `show --server NAME` prints
the stored text and a `# rev N, K task(s), updated … by …` line before it.
Without NAME it prints every copy.

### W9 — limits

A name is a header token: 1–64 bytes, no whitespace, no control character, no
`[` or `]`. The text is at most 64 KiB (a task block with two forwards is about
150 bytes, so this is several hundred tasks). At most 256 copies. Over a limit
is refused with the number, never cut. The text travels on a payload stream
both ways (a control message is one datagram; over UDP an oversized one is
dropped silently), so 64 KiB is a storage bound, not a datagram one.

### W10 — the WebUI

The workspace spec omitted the WebUI because a browser has no file. That still
holds for push and pull, which move text between the server and a local file:
there is no local file to move it to. It does not hold for the verbs that only
touch the server copy, so `ls --server`, `show --server`, `rm --server` and
`rename --server` are reachable from the WebUI command input. Applying a
workspace in the browser remains out (proposal 1).

## Verbs

All on the CLI and the TUI command line.

```
workspace push [NAME] [--force]
workspace pull [NAME] [--force] [--as OTHER]
workspace ls --server
workspace show --server [NAME]
workspace rm --server NAME
workspace rename OLD NEW [--server]
```

`NAME` for push and pull defaults to the CLI's `--workspace` value and to the
TUI's installed workspace; with neither, the verb refuses and says to name one.
`ls`, `show` and `rm` without `--server` are unchanged. `--force` and `--as` are
refused together (a copy under another name collides with nothing).

### push

1. Load the local file; the workspace must exist and pass `Validate`.
2. Send its block without `server-rev`, with `expected_rev` and `force`.
3. On success write the answered rev to `server-rev` and save the file.
   `workspace push dev: rev 12 (3 task(s))`.
4. On a rev mismatch nothing is written:
   `workspace push dev: refused — the server copy changed since rev 9 (server: rev 11, 4 task(s), updated 2026-12-14 10:02 (5m ago) by operator); pull it, or push --force to overwrite`.
   With no `server-rev` the clause reads `you have never pulled or pushed it`.

### pull

1. Fetch the copy (row + text).
2. Parse it and `Validate`; a copy that fails is refused, the file untouched.
3. The target name is `--as OTHER`, else NAME; the copy is renamed to it.
4. No local block of that name: add it. Same content (ignoring `server-rev`):
   only `server-rev` is updated — `already the same as rev 11`. Different
   content without `--force`: refused, naming the local side —
   `workspace pull dev: refused — local dev differs from server rev 11 (local: 2 task(s), server-rev 9, file modified 2026-12-14 09:40 (27m ago)); push it, pull --force to replace, or pull --as OTHER`.
5. In the TUI, pulling the INSTALLED workspace replaces the installed copy, by
   the D10 rule (the file is re-read at every workspace operation); it is not
   applied until `workspace apply`.

### ls --server

One row per copy: `NAME  rev N  K task(s)  updated <time> (<age>) by <who>`,
`--json` for the rows. An empty server prints `no workspaces on the server`.

### rm --server

Removes the copy, prints `workspace rm --server dev: removed rev 11 (4 task(s))`.
The local file is not touched.

### rename

Local: renames the block (the workspace header and every task header), drops
`server-rev`, refuses when OLD is absent or NEW exists. In the TUI, renaming the
installed workspace keeps it installed under NEW.

`--server`: the server renames the copy and gives it the next rev; refused when
OLD is absent or NEW exists. The local file is not touched.

## Wire

- `Capability`: `workspace_view = 0x10000000000`, `workspace_edit =
  0x20000000000`, `all` widens to `0x3ffffffffff` (42 bits, under the WebUI's
  53).
- `TaskControlKind` (appended): `workspace_push`, `workspace_pull`,
  `workspace_list`, `workspace_rm`, `workspace_rename`.
- Requests: `WorkspacePushRequest {force:u1, expected_rev:u64, name,
  body_stream_id:u64}` — the stream carries a `WorkspaceText`;
  `WorkspaceNameRequest {name}` (pull, rm); `WorkspaceRenameRequest {name,
  new_name}`; `WorkspaceListRequest {}`.
- One response format, `WorkspaceResponse {status, row (when present),
  stream_id, message}`. `status` is `WorkspaceStatus`: `ok`,
  `no_such_workspace`, `exists`, `rev_mismatch`, `bad_text`, `too_long`,
  `too_many`, `internal_error`. `row` is the copy the answer is about —
  on `rev_mismatch` the server's current copy (absent when it has none), on
  `exists` the copy in the way. The pull and list answers carry their payload
  on a stream: `WorkspacePullBody {row, text}` and `WorkspaceListBody {rows}`.
- `WorkspaceRow {name, rev:u64, task_count:u16, updated_at_ms:u64,
  updated_by}`.
- `scripts/wire-skew-check.sh` runs before landing. No WAL record changes.

## Surfaces

| surface | verdict |
| --- | --- |
| `harness-cli workspace push / pull / rename` | new rows in `cli/verb/table.go` |
| `harness-cli workspace ls / show / rm` | `--server` flag on the existing rows |
| TUI command line | the same rows (`CmdlineSurfaces: CLI \| TUI`) |
| TUI keybindings / pickers | omitted — the command line reaches every verb and none is routine enough for a key |
| WebUI command input / wasm | `ls --server`, `show --server`, `rm --server`, `rename --server` (W10); push / pull omitted — no local file |
| WebUI buttons | omitted — no workspace pane exists in the WebUI to put them in |
| `caps` catalog | the two bits, with the verbs they authorize |
| server | `workspaces.json`, the handler, the central gate |
| `.harness/config` | `server-rev` key |

## Tests

- `wsconfig`: a `server-rev` key round-trips; `Rename` rewrites every header;
  the server-side check refuses two workspaces, a name mismatch, a
  `server-rev` key and an over-long text.
- Store: round trip through the file, `next_rev` never reuses a value across
  rm and re-push, a bad file refuses to load.
- Handler: push with the right rev, with a stale rev (refused, row is the
  server's), with `force`; pull of a missing copy; rename onto an existing name;
  each verb refused without its bit.
- Client: push writes `server-rev`; pull into an empty file, onto an identical
  block (rev only), onto a different block (refused / `--force` / `--as`).
- The CLI's argv in the spelling the help prints, against a dummy harness
  (Pitfall 13).
