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
| W3 | **Whose (issue question 2)**: one namespace per server, shared by every principal that holds the bit. Two new grantable bits, `workspace_view` (list, show, pull) and `workspace_edit` (push, rm, rename); neither is in a task's default grant, the operator holds both through `all`. No task scope. **One namespace per owner since Amendment 2** | operator (2026-12-14) |
| W4 | **Persistence (issue question 3)**: `<data-dir>/workspaces.json`, rewritten whole and atomically, outside the WAL — the schedules / issues pattern. No `--data-dir`: memory only, with a logged warning. A file that does not parse stops the server from starting | proposed, not operator-decided |
| W5 | **Collision (issue question 4)**: a server-wide revision counter. Every push and every server rename takes the next value; the server checks the rev a push expects under its lock, so two PCs cannot both pass | proposed, not operator-decided |
| W6 | The client records the rev it last pulled or pushed as a `server-rev` key in `[workspace NAME]` | proposed, not operator-decided |
| W7 | The server checks a pushed text with `wsconfig.Parse` (the file grammar, moved out of `cli/workspace`); the forward / grid / ssh-gateway value grammars are checked by the pushing client and again by the pulling client | proposed, not operator-decided |
| W8 | `workspace show --server [NAME]` prints a stored copy without writing anything | proposed, not operator-decided |
| W9 | Limits: name 1–64 bytes, text 64 KiB, 256 copies; refused, never cut | proposed, not operator-decided |
| W10 | WebUI: nothing was built in this change. **Superseded by Amendment 1 (below): the WebUI gets a screen over the server copies, with an editor** | proposed, not operator-decided — **revised during the build**, then **superseded 2026-12-16** |
| W11 | TUI: `workspace ls --server` opens a screen (`WorkspaceCopiesModal`) with push / pull / rename / rm on keys | proposed, not operator-decided (added during the build) |
| W12 | A `--config PATH` that does not exist yet no longer stops `harness-cli` at start-up unless `--workspace` needs it; `workspace pull` creates the file | proposed, not operator-decided (found by the live check) |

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
the operator; the operator approved this answer on 2026-12-14, after the
implementation had landed with it.

Not operator-only: in this repository only the power to re-grant authority
(`caps set` and its surfaces) is reserved to the operator, so both bits are
grantable with `caps set` like any other.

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
the stored text after a `# server copy: rev N, K task(s), updated … by …` line
(a comment, so the output parses back as a config).
Without NAME it prints every copy.

### W9 — limits

A name is a header token: 1–64 bytes, no whitespace, no control character, no
`[` or `]`. The text is at most 64 KiB (a task block with two forwards is about
150 bytes, so this is several hundred tasks). At most 256 copies. Over a limit
is refused with the number, never cut. The text travels on a payload stream
both ways (a control message is one datagram; over UDP an oversized one is
dropped silently), so 64 KiB is a storage bound, not a datagram one.

### W10 — the WebUI (revised during the build; superseded by Amendment 1)

**Superseded:** see "Amendment 1 — a WebUI screen with an editor" at the end. What
follows is the original reasoning, kept because Amendment 1 overturns one claim
in it (that push cannot exist in a browser).

The workspace spec omitted the WebUI because a browser has no file. That still
holds for push and pull, which move text between the server and a local file:
there is no local file to move it to.

It does not hold for the verbs that only touch the server copy (`ls`, `show`,
`rm`, `rename` with `--server`). The first draft put those four on the WebUI
command input. They are **not built**, and the reason is cost, not
impossibility, so it is recorded as a scope cut rather than as a property of
the browser: the verb table requires a verb typable on a UI's command line to
have a screen on that UI (`cli/verb` `TestTypableOnAUIMeansAScreenThere`), the
WebUI has no workspace view to host one, and the `workspace` rows are CLI | TUI
today. Building it means a WebUI panel for the copies (the TUI's W11 screen is
the model) plus the four rows gaining `WebUI`. Applying a workspace in the
browser remains out either way (proposal 1).

### W11 — the TUI screen

The same verb-table rule applies to the TUI, where the verbs ARE typable, so
the TUI gets a screen rather than a declared gap: `workspace ls --server` opens
`WorkspaceCopiesModal` (`tui/workspacecopies.go`), one row per name across the
local file and the server — `local: N task(s), server-rev R | server: rev N, K
task(s), updated … by …`. Keys: `p` / `P` push (`--force`), `l` / `L` pull, `n`
/ `N` rename locally / on the server (a name input pre-filled with the current
name), `x` twice removes the server copy (nothing brings it back), `r`
refreshes, Esc closes. Each key runs the command-line verb through
`runWorkspaceAction` and then refreshes, in sequence. The screen covers the
results pane, so it has its own status line carrying the outcome of the last
key — a refused push was invisible without it (found on the dummy harness).

### W12 — a named config that does not exist yet

The workspace spec made a missing `--config PATH` an error ("Location"). The
first live pull on a fresh "PC" — `harness-cli --config PATH workspace pull
dev` — died in `main()` on exactly that, before the verb ran, so the one verb
whose job is to create the file could not. `main()` now stops on it only when
`--workspace` needs a value from the file; every verb that reads the file
still reports it, and `workspace pull` creates it. A missing default path
stays silent, as before.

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
   `workspace push dev: refused — it changed since rev 9 (server: rev 11, 4 task(s), updated 2026-12-14 10:02 (5m0s ago) by operator); pull it, or push --force to overwrite`.
   With no `server-rev` the clause reads `you have never pulled or pushed it`;
   with no copy on the server, `(the server no longer keeps it: removed or
   renamed)`.

### pull

1. Fetch the copy (row + text).
2. Parse it and `Validate`; a copy that fails is refused, the file untouched.
3. The target name is `--as OTHER`, else NAME; the copy is renamed to it.
4. No local block of that name: add it. Same content (ignoring `server-rev`):
   only `server-rev` is updated — `already the same as rev 11`. Different
   content without `--force`: refused, naming the local side —
   `workspace pull dev: refused — local dev differs from server rev 11, 4 task(s), updated … by operator (local: 2 task(s), server-rev 9, file modified 2026-12-14 09:40 (27m0s ago)); push it, pull --force to replace, or pull --as OTHER`.
5. In the TUI, pulling the INSTALLED workspace replaces the installed copy, by
   the D10 rule (the file is re-read at every workspace operation); it is not
   applied until `workspace apply`.

### ls --server

One row per copy: `NAME  rev N, K task(s), updated <time> (<age>) by <who>`,
`--json` for the rows (refused without `--server`). An empty server prints `no
workspaces on the server`. In the TUI it opens the W11 screen instead.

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
- `WorkspaceRow {name, rev:u64, task_count:u16, updated_at:u64 (unix nanos),
  updated_by:TaskID (zero = the operator)}`.
- `scripts/wire-skew-check.sh` runs before landing. No WAL record changes.

## Surfaces

| surface | verdict |
| --- | --- |
| `harness-cli workspace push / pull / rename` | new rows in `cli/verb/table.go` |
| `harness-cli workspace ls / show / rm` | `--server` flag on the existing rows |
| TUI command line | the same rows (`CmdlineSurfaces: CLI \| TUI`) |
| TUI screen | `WorkspaceCopiesModal`, opened by `workspace ls --server` (W11); declared as the `ModalSurfaces` row of push, pull, rename and ls |
| TUI keybinding on the main screen | omitted — the screen is opened from the command line, as the save picker is |
| WebUI command input | omitted — the verbs read or write a local file (push / pull) or are listed in the Workspaces screen (ls / show / rm / rename --server); none is typable there (`CmdlineSurfaces` unchanged) |
| WebUI screen / wasm / buttons | built by Amendment 1: the Workspaces dialog, declared as a `ModalSurfaces` row on ls, show, push, rm and rename |
| `caps` catalog | the two bits, with the verbs they authorize; audit tiers `workspace_view` weak, `workspace_edit` mid, both unscoped |
| MCP | `workspace_push`, `workspace_pull`, `workspace_rename` tools; ls / show / rm gain `--server` |
| server | `workspaces.json`, the handler, the central gate |
| `.harness/config` | `server-rev` key |

## Tests

- `wsconfig`: a `server-rev` key round-trips; `Rename` rewrites every header;
  the server-side check refuses two workspaces, a name mismatch, a
  `server-rev` key and an over-long text.
- Store: round trip through the file, `next_rev` never reuses a value across
  rm and re-push, a bad file refuses to load.
- Handler: push with the right rev, with a stale rev (refused, row is the
  server's), with `force`; pull of a missing copy; rename onto an existing name
  — through the real client against an in-process server
  (`cli/workspace_copy_test.go`).
- Gate: the five kinds are pure central-map kinds (`authority`
  `TestMapKindsNeedTheirCentralBit`); the refusal without the bit was seen live
  (below).
- Client: push writes `server-rev`; pull into an empty file, onto an identical
  block (rev only), onto a different block (refused / `--force` / `--as`).
- TUI: the screen's row merge, a batched key burst, the two-step remove, the
  status line (`tui/workspacecopies_test.go`).
- The CLI's argv in the spelling the help prints, against a dummy harness
  (Pitfall 13).

## What the live check showed (2026-12-14, dummy harness, `--agent fake`)

Two config files stood for two PCs (`--config a/config`, `--config b/config`).

- CLI: `push dev` → `rev 1 (1 task(s))`, `server-rev  = 1` written; `pull dev`
  into a config that did not exist (after W12) → `added from rev 1`; again →
  `already the same as rev 1; nothing written`; B `forward add` + `push` → rev
  2; A `push` → `refused — it changed since rev 1 (server: rev 2, 1 task(s),
  updated … by operator)`, exit 1; A `pull` → `refused — local dev differs …
  (local: 1 task(s), server-rev 1, file modified …)`; `--as dev-b` and
  `--force` as specified; `rename --server` onto a taken name refused naming
  that copy; `rm --server` twice → the second `no_such_workspace`, exit 1;
  `ls --server --json` and `show --server` as specified.
- Agent face: a `bash` oneshot with `--caps file_read` got `permission denied:
  WorkspaceList requires capability workspace_view`, recorded as a caps
  request; with `file_read,workspace_view` it listed and showed; `pull` in
  either answered the no-local-file refusal (a task reads no config).
- TUI (harness-tui in a dummy PTY, 45x200): `workspace ls --server` opened the
  screen; `p` on a copy renamed away was refused (visible only after the W11
  status line was added), `P` pushed, a batched `jjp` moved twice and pushed,
  `l` pulled, `N` + input renamed on the server, `x` armed and `x` removed;
  the command-line forms (`show --server`, local `rename`, `pull --as`, `rm
  --server` of a missing name) answered on the results pane.
- `scripts/wire-skew-check.sh` e7c36020 → this branch: PASS in both directions
  (the old server accepted the new hello and the reverse; the runner
  re-registered after the upgrade).

## Surface walk (surface-parity-checklist 1–39)

Walked after the code. S1–S6: not triggered (no agent, preset or launch env
changes).

| # | verdict |
| --- | --- |
| 1 | done — three rows and `--server` / `--force` / `--as` / `--json` in `cli/verb/table.go`; `--json` is CLI-only with its reason |
| 2 | done — `--as` with `--force` is refused in `workspace.Pull`, the one funnel every surface reaches |
| 3 | done — the screen's keys are items 4–5 |
| 4 | n/a — no main-screen key (Surfaces table) |
| 5 | done — `WorkspaceCopiesModal`; batched runes handled per rune and tested |
| 6 | done by Amendment 1 — the `workspaces` view in `webui/static/next/` (`manage/workspaces.js`, listed in `kernel/views.js`'s 管理 group) |
| 7 | n/a — no verb is typable on the WebUI command input, so no `WebUIDispatch` (the screen reaches the same client calls through the wasm bridge) |
| 8 | done by Amendment 1 — `cmd/harness-webui-wasm/workspace.go`: the form is serialized and checked in Go (`cli/workspace.Form`), never in JS |
| 9 | n/a — no spawn |
| 10 | done — CLI stdout + exit code, TUI `RecordResultMsg` + the screen's status line |
| 11–14 | n/a — no task / runner / session field |
| 15 | done — `CapDescription` names the verbs each bit authorizes; audit table tiers |
| 16–23 | n/a — no task / runner row or snapshot field; the bits reach the TUI authority picker and WebUI chips through `GrantableCaps` with no per-surface edit |
| 24 | done — NAME default per surface (CLI `--workspace`, TUI installed workspace); `--server` means the server copy on each of ls / show / rm / rename and is implied by push / pull |
| 25 | done — `force` is a bit; `expected_rev = 0` means "never synced", which is the literal rule W1 states |
| 26 | n/a — no session defaults |
| 27 | done — `cli/workspace.Push` / `Pull` / `RenameLocal`, called by the CLI, the TUI command line and the screen |
| 28 | done — `workspaces.json` is a new file; no WAL record changes; an old server never wrote one |
| 28a | done — one request builder per kind in `cli/workspace_copy.go` |
| 29 | done — every result names the workspace and the rev; refusals name the other side's task count and last update (W1) |
| 30 | done — found missed live (the screen hid the results pane); fixed with the status line |
| 31 | done — `0 task(s)` and `never pushed or pulled` are printed, not elided |
| 32 | n/a — the text is rendered by `wsconfig.Block` everywhere |
| 33 | done — `ls --json` without `--server` is refused (`--json is for --server's rows`) rather than ignored |
| 34 / 34a | n/a — no varying column set; the rename input is the one text field and a name is typed |
| 35 | done — `docs/workspace-config.md` and its README index line |
| 36 | n/a — no agent-facing skill mentions the workspace verbs |
| 37 | done — this spec, and an Amendment in `2026-08-24-workspace-startup-config-design.md` |
| 38 | n/a — no screen-rendering surface |
| 39 | done — this spec's Surfaces table checked row by row against the code above |

## Amendment 1 (2026-12-16) — a WebUI screen with an editor

Decided by: operator, 2026-12-16 (asked to view the copies, then to edit them
from the WebUI instead of the TUI picker, and approved this scope).

**What it overturns.** W10 said push cannot exist in a browser because there is
no local file. That is true of the verb as written (its source is the
`.harness/config` block) and false of the act: a push stores a workspace's text,
and the text can be built from a form. The browser edits the SERVER copy; it
never reads or writes a `.harness/config`. The way a WebUI edit reaches a PC is
unchanged: `workspace pull`, then `workspace apply`, on a client with a file.

**Where.** The new WebUI (`webui/static/next/`) only. The old page (`main.js`)
takes bug fixes only (operator, 2026-12-09; `kernel/ratchet_test.mjs` freezes
it), so it gets no screen and no `ModalSurfaces` row of its own.

**Scope.** IN: the **Workspaces** screen (view `workspaces`, in the 管理 group
beside Schedules and Issues) —

- a list of the copies (`workspace ls --server`, same row text);
- an editor for one copy: `server-cid`, `ws-path`, `repo`, `grid` and
  `ssh-gateway` (the last two with a "key is written" box, because an empty value
  differs from no key), and per task `resume` and `runner` as selections,
  `resume-prompt` and `forward` as inputs, tasks added from the snapshot's task
  list and removed;
- **Save** = `workspace push` with the rev the copy was opened at; a refusal
  because the copy moved shows the CLI's sentence and reveals **Overwrite**
  (`--force`), a separate button with its own confirmation;
- **New** (a blank copy, pushed with expected rev 0, so a name already taken is
  refused like any push), **Rename** and **Delete** (`rename|rm --server`;
  Delete's confirmation says what happens: other PCs cannot pull it until it is
  pushed again, local files are untouched).

OUT: `apply` and `detach` (they bind local ports and resume tasks from a client
that holds the workspace; TUI only), local files, merging.

**Where the rules live.** The page holds a `workspace.Form` (`cli/workspace/form.go`)
and asks Go for everything that is a rule: `Form.Text` renders the one block
every writer uses (`Block`), `Form.Workspace` refuses what the file could not
hold (bad name, id not 32 hex, a task listed twice, unknown resume / runner, and
`Validate`'s forward / grid / ssh-gateway / resume-prompt rules), `FormOfText`
opens a copy the way `pull` does. The page's per-keystroke check is
`harness.workspaceFormCheck`, which is that same function. `PushForm` and the
`RmServerLine` / `RenameServerLine` / `RenameServerRefusal` sentences are shared
by the CLI, the TUI and the page, so a result reads the same on all three.

**Verb table.** `ls`, `show`, `push`, `rm` and `rename` gain a `ModalSurfaces`
row for the WebUI (`webui/static/next/manage/workspaces.js:WorkspacesView`). `CmdlineSurfaces` is
unchanged: typed without `--server` they read a local file the browser does not
have, and push / pull need one.

**Caps.** Reading the list and opening a copy need `workspace_view`; Save, New,
Rename and Delete need `workspace_edit`. A refusal is shown on the screen (list,
open) or in the command output (the writes), as the server words it.

**Tests.** `cli/workspace/form_test.go` (round trip; absent-versus-empty
grid / ssh-gateway; every refusal beside a passing control, and the negative
control — removing `Validate` from `Form.Workspace` turns four of them red; what
`FormOfText` refuses that `pull` refuses); `webui/static/workspace_test.mjs`
(the real wasm: a valid form passes, each broken rule answers Go's message,
`workspaceBlank` checks the name). Live, on a dummy harness with Playwright:
New → add task → an invalid forward disables Save with Go's message → Save
(`rev 1`, `workspace show --server` prints the stored block) → the copy changed
from the CLI → Save refused with Overwrite shown → Overwrite (`rev 3`) → Rename
→ Delete, each result in the command output.

**Surface walk (1–39) for this amendment.** 1 done — five `ModalSurfaces` rows,
no new option; 2 n/a; 3 done (items 4–6, 9); 4 n/a — no TUI change beyond the
shared result lines; 5 n/a; 6 done — `next/manage/workspaces.js`,
`kernel/views.js`; 7 n/a — nothing typable, so no `WebUIDispatch`; 8 done —
`cmd/harness-webui-wasm/workspace.go`; 9 n/a; 10 done — results go to
`appendCmdOutput`; 11–14 n/a; 15 n/a — no new capability or verb; 16–19, 20–23
n/a — no task / runner field; 24 done — Save's path (new versus existing)
differs only in the expected rev; 25 done — expected rev 0 means "never synced",
as in W1; 26 n/a; 27 done — `PushForm` is the one funnel for the page; 28 n/a —
nothing persisted beyond the existing copies; 28a n/a; 29 done — every result
names the workspace and the rev; 30 done — results to the command output, not
the connection badge; 31 done — `0 task(s)` printed; 32 done — the form's text
is Go's `Block`, never built in JS (34a: the controls are selections and
per-row inputs, not a typed grammar, except `forward` / `grid`, which are
free-form values the CLI also takes, checked live by Go); 33 done — a rule the
form breaks disables Save and says why, it is not dropped; 34 / 34a see 32;
35 done — `docs/workspace-config.md`; 36 n/a; 37 done — this amendment; 38 n/a;
39 done — the Surfaces table's WebUI rows were updated and checked against the
code above.

## Amendment 2 (2026-12-29) — one namespace per owner

Decided by: operator, 2026-12-29. Replaces W3's "one namespace per server" and
W9's 256 copies per server (now per owner), and changes W4's file (`owner` per
copy, version 2 once a user has one). The bits, the verbs, the wire and the
revision counter, which stays server-wide, are as they were. Without users
nothing changes. The rules and their reasons are in
`2026-12-29-users-design.md` §13.

