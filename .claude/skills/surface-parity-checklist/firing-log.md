# Firing log

Append-only record of what each checklist item actually DID, per walk. The
point is not bookkeeping — it is to answer two questions the list cannot answer
about itself:

- **Which items keep getting MISSED?** A defect that ships past item N twice is
  evidence that N's wording is wrong, not that the walker was careless. Item 31
  is the worked example below.
- **Which items never fire at all?** `n/a` on every walk is dead weight, and the
  skill says why that matters: "a list that trains you to type `n/a` is how the
  walk decays." Those are pruning candidates.

## How to record

One entry per walk. Record **`done`** and **`missed`** only — everything not
listed was `n/a`, so writing n/a out would triple the size and bury the signal.

```
### <date> <commit> — <one line>
done:    11, 12, 14, 17, 20, 23, 28, 35, 36, 37
omitted: 16 (reason)
missed:  31 (what shipped, and how it was caught)
```

`missed` is filled in **later**, when the defect surfaces — edit the original
entry rather than adding a new one, so an item's miss count is countable by
grepping `missed:`. A walk that was never done at all is worth an entry saying
so: skipping the walk is itself a datum about when the trigger fails to fire.

## Entries

### 2026-12-29 — users, stage 1: `user {add,ls,rekey,disable,rm}`, `runner serves`, an owner on tasks and schedules

done:    1, 2 (`--out` with `--pubkey`), 4 (`&`, `%`, `U`; `s` in Runner keys), 5 (the serves checklist), 6 (new
         page: Users, the user filter, Serves…), 7, 8, 11, 12 (`owner_id`, `owner`, `is_user`, `serves`), 13, 14, 15
         (`runner_enroll`, `credential_issue`), 16 (a prefix of About, no column), 17, 18, 20, 21 (a user's row
         offers its own actions, not a credential's), 23, 24 (every way to start or place a task: open, resume,
         queued, schedule, issue, reparent), 25 (no `--serves` keeps nothing: it means the operator), 27, 28
         (old records read as the operator's), 29, 31, 32 (`cli.ServesLabel`, `UserNames`), 33, 34a (checklists,
         not text), 35 (users.md new), 36 (the skill's trust model), 37, 39.
omitted: 6 (the old page has no Users or Serves screen, whose replacement is in progress; its rows and command
         line have both), 18a (`serves` is in the runner detail; the table is over-subscribed), 19 (the
         pickers show id, repo and prompt), caps fields on the TUI and WebUI add forms (re-grant narrows).
n/a:     the rest (no session default, live screen or agent launch change).
missed:  1, found on a dummy harness: `runner enroll --serves NAME` was refused because the verb did not declare
         that it sends a listing, and `runner keys` and `schedule ls` printed ids where names belong. No unit
         test ran a verb through its declaration; `TestVerbsThatNameUsersDeclareTheListing` does. 24, found by
         the independent review: the walk asked what each path does with an owner, not what a CHANGE of owner or
         of `serves` leaves behind (a moved task's schedules, an ended task's last runner, a record pruned
         before the move).

### 2026-12-29 — the WebUI, then the CLI and the TUI, reach a server by host name (`wss://host/path`)

done:    1 (help of `--server-cid`, global and on the agent verbs), 24 (flag, env, workspace: one reader,
         `cliopts.ResolveServerCID`; `--ws-path` does not apply to a URL; a page opened by name, by IP and
         through a TLS front takes the same path), 30 (the new page's banner says why the first connect
         failed), 32 (`cliopts.ResolveURL`, shared with the server's dial records), 33 (a host it cannot dial
         is an error on both pages; a URL for `agent-runner` is refused by name), 35 (architecture, webui,
         operations, workspace-config), 37, 39 (no row of the spec's Surfaces table changes).
omitted: a URL in `agent-runner --server-cid`: it hands that address on to its agents (spec, Scope).
n/a:     the rest (no field, flag, verb, capability, wire format or launch change).
missed:  none known.

### 2026-12-29 — a machine reading says how busy each logical CPU was (`cpu=23%(max 100%)`)

done:    11, 12 (`cpu_percent`, `cpu_max_percent`, `cpu_per_core`, `cpu_interval_ms`), 18 (also the server
         row's detail), 18a (the column grew 8 cells: thresholds measured again), 23 (label strings and the
         raw list `cores`), 25 (absent is `n/a`, never 0%), 31 (an idle machine prints 0%), 32 (every form
         from `cli.HostReading`), 34 (terminals 91, 95, 96 and 140 wide drawn in a PTY), 35 (operations.md, README).
omitted: 6 (the old WebUI page shows no machine reading at all, as before).
n/a:     the rest (no task field, option, capability, stored record or launch change; no spec).
missed:  none known.

### 2026-12-26 — who a client is (`CallerKind`) and which program (`ClientSurface`) are two fields

done:    11, 12 (`from_surface`, `resumed_by_surface` beside the kinds), 13 (`surface=`, text and JSON),
         16 (the From column cuts `credential/cli` to `credent…`; the detail popup has it whole), 17, 20,
         23 (`origin`, `roleLabel`), 28 (old WAL, issue and schedule records read as before), 29 (a refusal
         on the WebUI says how to ask, not that it was recorded), 32 (`Caller.Label`), 33, 35
         (credentials, capabilities, schedules, issues, architecture), 36 (lifetimes), 37 (three specs),
         39 (dummy harness: CLI, TUI and both WebUI pages, each as the operator and as a credential;
         an agent's CLI; file push on splice and forwarded).
omitted: a screen for `caps request` on the TUI and WebUI (now in `screenGaps`: a credential there could
         use one); the TUI's refusals of a credential are still recorded, and opening it files `issue_view`.
n/a:     the rest (no new flag, verb, capability or launch change).
missed:  none known.

### 2026-12-26 — `topology`: addresses and clients; the WebUI connects by `#cred=`

done:    1 (no new flag; notes and `Sends` on the `topology` row), 23 (the wasm
         hands `topology` the conns of the last poll), 24 (`#cred=` beside
         `#psk=`: cred wins; malformed: error), 31 (`addr=?` where the listing
         does not say, `client connections in the list: 0`), 32 (one builder and
         one text form, `cli.BuildTopology`), 33, 35 (architecture, tui, webui,
         credentials docs), 37 (credential spec amendment)
omitted: the old WebUI page has no machines screen (as before); no control that
         builds a `#cred=` link

### 2026-09-10 `546d6899` — the runner identity becomes visible and joinable again

Post-landing repair walk, not a feature walk: `20d13b5c` made `RunnerID` an
opaque 16 bytes, and this is the walk that should have run WITH it. Two operator
questions started it — 「TUIのあれもrunnerにIDを表示してもええんちゃうか?」 and
「あとconnsはどうなっとるんだ?」 — and a third
(「assigned_toでもともとcidが見えてたのに見えなくなったのはどうなんです?」) found the
regression the first two had not.

done:    11 (`ls` runner rows already carried `id=`/`cid=` from the landing
         itself), 12 (`ls --json` task rows gain `assigned_to`; the conns JSON
         gains `principal_runner`), 17 (`assigned to:` in the task detail popup
         now performs the join — `<identity>  at <cid> (<host>)`, or says the
         runner is not connected), **18a** (NEW — the runners table's ID column;
         see below), 20/21 (checked, not changed: the WebUI task row meta and
         action sheet never displayed `assignedTo` — it feeds the pinned-resume
         control only, item 6's answer), 23 (`principalRunner` on the conns map,
         and `assignedTo` now `""` rather than 32 zeros for an unassigned task),
         31 (both principal columns report `-` on absence; the runner-id chip is
         gated on EXISTENCE of the link, not on its value; `assigned_to` is not
         omitempty), 32 (three collapses in one walk — the two TUI copies of
         `cli.principalShort`/`connAge` deleted and the originals exported, the
         conns header and row format collapsed onto one `connRowFormat`, and the
         two JS join sites collapsed onto `tasksOnRunner`), 34 (the ID column is
         width-conditional, so the swap invariant applies: `rebuild()` is the
         only cell builder and both directions of the swap are pinned), 37, 39
omitted: 6/7/8 for the conns view's INPUT half — nothing new is typed anywhere;
         the change is display-only, so 1–5, 9, 10 are `n/a` rather than omitted.
         35 (grep: the README documents `conns` nowhere — two mentions, both
         `--keep-conns` on a different verb — and has no runners-table
         reference. Pre-existing gap this neither creates nor widens, same
         verdict as the `conns --trsf` entries.)
         36 (grep: no `runner/agentskills/*/SKILL.md` mentions `conns` or the
         runner table; both are operator surfaces.)
missed:  **39 — retroactively, again, and that answers the open question this
         row has been carrying.** Its note asked whether 39 would ever fire as
         `done` on a feature's last walk or only as a post-mortem. Second
         firing, second post-mortem. The identity spec's §7 row said
         "`ls` task rows | assigned_to renders the runner's identity; **the
         address comes from the join**" — the join was written into the row and
         then built nowhere. `tui/detail.go:202` had printed
         `RunnerIDToConnID(t.AssignedTo).String()`, a dial ADDRESS, and shipped
         as a bare 32-hex; the wasm snapshot's `assignedTo` did the same. On
         `ls` the row's claim is fair (the runner rows sit beside the task rows
         carrying `cid=`), but the detail popup REPLACES the view, so there the
         join has to be performed and was not. Caught by the operator one day
         after landing. The item now has its teeth used rather than admired:
         the row is TRUE as of this commit instead of struck through.
missed:  **34a — second miss, same shape as its first.** The identity was added
         to the WebUI conn LIST and not to its sibling, the topology. Those two
         are not alternatives: `.conn-list-mobile` is hidden at >=601px, so the
         half a desktop operator actually sees named no runner at all, and the
         topology's leaf labels are three characters ("run") so it could not
         carry one in a label. Caught by the operator asking "chip renders?",
         which is what made me measure PAINT state at 1200px instead of DOM
         presence — the chip was in the DOM and contributing zero pixels.
         Answered with a native SVG `<title>` (zero-sized, verified: the
         topology's visible text is byte-identical before and after). Its first
         miss was a control not carried to a sibling ROW; this is a value not
         carried to a sibling VIEW of the same data.
missed:  **18a — the item did not exist, which is why it is now item 18a.** The
         operator's request had no cell on this list to land in: 16 is the task
         table, 18 is runner DETAIL, and the runner ROW was unlisted. Per the
         skill's closing rule the number is added rather than the walk excused.

**The three defects were one shape, and it is worth naming.** Identity replaced
the connection id in a field that had been carrying both meanings, and every
consumer that needed the second meaning kept only the first. `conns` had a
`principal_runner` field in the schema and the generated Go, encoded on every
row, that nothing set and nothing read — so the WebUI joined tasks to runner
rows on the CID, which WAS the identity right up until the landing, and both
renderers then matched nothing and drew childless runners however many tasks
were running. A dead wire field is not a neutral placeholder: it is what let the
join look implemented.

**Item 34's cost is worth recording against its own row.** Shipping the ID
column unconditionally put it at 3 cells on an 80-column terminal — two hex
digits and an ellipsis — while taking 5 cells from the columns most starved at
that width. The threshold (72) was set by calling `fitColumns` itself across
panel widths 40–120 and reading where it first hands the column 6 cells, then
pinned by a test that fails if a NEIGHBOURING column's width ever pushes it back
under. That is the difference between a constant and a measured constant, and
the test is what makes the difference survive.

**What no item asked, and the operator did.** 「見づらくはならないん?」 about the
topology tooltip. Nothing on this list asks whether an addition COSTS anything
on the surface it lands on — 31 asks whether a value is shown, 34/34a about
arity and control kind. The answer here was measurable (a `<title>` has a
0x0 box and the visible text set is unchanged), and the honest part of the
answer was that the tooltip is not load-bearing: it was added because 34a fired
at me, not because anyone needed it. Recorded rather than defended.

**Items 11 and 16 closed as `omitted` by the OPERATOR, not by me.** The walk
left one asymmetry open — `ls`'s text rows and the TUI task table do not name
the runner a task runs on — and reported it as a live question rather than
deciding it. Answer: 「task tableにはまあいいよ今はなくても困ってないし」. That is
assent, which is a different verdict from an omission I would have written
myself, so it is recorded with its provenance in the spec's addendum. Worth a
line here because the log's purpose is which items keep firing: 11/16 are now
answered for this field and a later walk should not reopen them as a gap.

### 2026-08-22 `fe894b4` — cursor + alt_screen on the session snapshot object

done:    10 (`session send --snapshot` shares `printSessionScreen`, so the two
         paths cannot render different objects — verified it is the only path,
         and its `--json` help still says "same shape" truthfully), 24 (same:
         one renderer, so the meaning is identical by construction rather than
         by agreement), 31 (reported unconditionally — collecting is free, and
         a field present only sometimes is one a reader cannot rely on; also
         kept `visible` separate from the position, since a hidden cursor still
         has one), 32 (the struct tags are the only spelling of the grammar;
         the text forms deliberately do not restate it), 33 (a `--cursor` flag
         was considered and REJECTED: it would be inert under `--json`, which
         is this item's failure shape — no flag means nothing can be ignored),
         36, 38
omitted: 35 (README documents `session snapshot`'s existence and its capability,
         never its JSON shape — verified by grep; adding the first such
         description here would put a second source of truth next to the
         `--json` help text)
         37 (no snapshot spec exists — the specs that mention it do so in
         passing about other features)
         38's second half: neither live pane DRAWS a cursor (TUI grid pane
         reads `emu.Cursor()` for scroll anchoring only; the WebUI preview does
         not touch it). Rendering a caret is a different deliverable from
         reporting terminal state, with its own question — what style, and how
         it composes with reverse-video content. Named rather than silently
         skipped.
missed:  —

Note on 11–23: `n/a` for all of them, and for an honest reason rather than a
reflex — they walk TASK fields across listings and detail views, and this field
belongs to a SCREEN. That is what produced item 38.

### 2026-08-20 `d6be39c` — skills_injected on TaskInfo

done:    11, 12, 14, 16, 17, 19, 20, 23, 24, 28, 31, 32, 35, 36, 37
omitted: 13 (whoami reports the caller's own authority; skills_injected is not
         authority, and a task can observe its own worktree directly — a
         strictly stronger check than the declaration)
missed:  —

Full walk, done before landing. Items 1–10 all `n/a`: the field is
server-derived and adds no input surface anywhere.

### 2026-08-20 `74ff10d` — observer counts (viewers / cowriters)

done:    11, 12, 14, 17, 20, 23, 24, 28, 31, 32, 35, 36, 37
omitted: 16 (an 8th column overflows an 80-cell frame), 19 (picker selects
         targets; observers are not a selection criterion)
missed:  **31** — the row elided `cowrite=0 viewer=0` at zero, so "nobody is
         watching" and "this row does not report watchers" rendered the same:
         the exact ambiguity the field was added to remove, reintroduced in the
         change that added it. Caught by the operator, not by the walk.
missed:  **16** — recorded as `omitted` on a real constraint, but the constraint
         was the column COUNT, not the feature. A width-conditional column set
         (`8f4791f`) fits it at >= 60 cells. "Omitted" was accurate and still
         cost the TUI the surface for a day.

**The walk itself was skipped before landing** and reconstructed only when the
operator asked "checklist は確認した?". That is the first datum: the trigger
("adding a field to TaskInfo") fired in the text of the skill and not in
practice, on the second and third change of the same session.

### 2026-08-20 `7004296` — exec_attach split into view/cowrite/control

done:    1, 2, 15, 35, 36, 37 (+ 3, 4, 5, 6, 11, 12, 13, 14, 17, 19, 23
         automatically: every UI enumerates from `cli.GrantableCaps()` /
         `CapsCatalog()`, so the new bits appeared with no edit)
missed:  — but the walk surfaced a **missing guard**: nothing tied
         `GrantableCaps()` to `Capability_All`, so a future cap added to the
         enum but not the list would silently make the WebUI `[all]` button
         grant a SUBSET of the server's `all`. Fixed in `db75eeb`. No item
         covers "the catalog must stay complete"; item 15 asks for the catalog
         to be updated, not for a test that catches the next omission.

Walk also skipped before landing; reconstructed with the one above.

### 2026-08-20 `8f4791f` — width-conditional Obs column

done:    16, 17, 34 (new)
missed:  —

Item **34 was born here**: making the column set dynamic panics inside bubbles'
`renderRow` if the rows and columns are ever swapped separately. Found by a
probe run, not by review. Per the skill's closing rule the number was added and
the list renumbered to 1–37.

### 2026-08-20 `06c534e` + `session resize` — exec_resize and its verb

done:    1 (session.go verb + flags), 2 (parseResizeSpec — one grammar, one
         parser), 15 (caps catalog), 33 (--resize refused on a bad spec; an
         unapplied resize exits 3 instead of passing silently), 36, 37
n/a:     3, 4, 5, 6, 7, 9 — the TUI and WebUI already emit winsize frames from
         their own terminals, so they gained the ability with no edit; nothing
         to type there. 11–14, 16–23: nothing new is DISPLAYED.
omitted: 10 — `session resize` is a new member of the `session` family, and the
         TUI cmdline / WebUI runCmd do not parse it. Neither parses
         `session snapshot`/`send`/`exec` either: the non-TTY trio is an
         agent-facing surface. Consistent, but it IS an omission.
missed:  —

Item **33 earned its keep** here rather than merely being satisfied: the server
discards a disallowed resize SILENTLY, which is right for the implicit
per-SIGWINCH stream and wrong for a typed command. Noticing that is what
produced the echo-wait acknowledgement and the exit-3, instead of a command
that prints success and changes nothing.

### 2026-08-20 `?` popup overflowed the terminal — DetailPopup gains a viewport

done:    17 (the popup is the surface), 34 (a fixed frame whose content is
         unbounded is the same class: the box must derive from the terminal,
         never from what it holds)
missed:  **17** — and it had been broken for as long as the key list has been
         long. Nothing in the checklist asks "does this VIEW fit the screen",
         only "is the field visible IN it". Operator found it by pressing `?`.

The popup rendered at its content's full height: 45 rows on a 24-row terminal,
so `?` pushed its own top border, title and first two groups off the top with
no way to scroll back. The task detail (`d`) shares it, and this session added
two lines to that body — so the sibling case got worse today even though `?`
was already broken.

Worth noting for item 32's "fixed frames" clause, which already says
popup/dialog WIDTH must derive from the viewport, never content. Height was
not covered, and that is exactly the axis that broke.

### 2026-08-20 `a280738` — per-capability scope (`--scope-for`): the TUI never sent it

**No entry was made when the feature landed** (`32c2417`…`c8965b3`). That is the
largest option-adding change in this log — a new spawn flag, a new wire field, a
new display column on every surface — and precisely the shape the tallies said
items 8, 9, 21, 22, 25, 26 and 27 were waiting for. The walk was not recorded,
and this entry is reconstructed from what the operator hit afterwards.

done (reconstructed, verified after the fact): 1, 2, 3, 6, 7, 8, 15, 17, 20, 22,
         23, 25 (`scope_present`), 33, 34a, 35, 37
missed:  **27** — its first firing, and a miss. `Overrides` was added to
         `cli.SessionOpts` and copied by BOTH shared builders, so the item was
         genuinely satisfied as written. But `SessionOpts` is a struct its
         callers fill by hand: seven literals in `tui/`, and the six in
         `interactive.go` predated the field. `session new --resume … --caps
         spawn --scope-for spawn=global` therefore spawned with the bare scope.
         `--caps` DID arrive, which made it read as a scope-parsing bug rather
         than a dropped field. Item **28a was born here**: reaching the funnel is
         not reaching the wire, and one input-surface cell hides N request
         builds ("TUI cmdline" hides six). Fixed by collapsing all seven onto
         `Authority.opts` with a test that fails when a second literal appears.
missed:  **32** — first firing, also a miss. `OverridesLabel` prints
         `spawn:global`; `ParseScopeFor` accepted only `spawn=global`; and the
         label's own doc comment claimed ls output "can be pasted back as
         flags". A serializer/parser pair with no round-trip test is exactly
         what 32 exists to prevent, and the false claim sat in the comment that
         should have prompted the test. Now accepts both spellings, with the
         round trip asserted.

Both defects were found by the operator using the feature, not by review — the
same pattern as `c8965b3`, where the invariant this feature was built around
was falsified by a live `ls`.

### 2026-08-20 `f4bb369` — exclude self, on the task's own scope

Operator question, not a bug report: 「webui ってデフォルトについては自分を除く
はできないんだっけ」. It could not, and the follow-on was worse than the gap.

done:    2 (`cli.ScopeSpec`, one builder), 6, 8, 22 (`scopeExcludeSelf` raw
         beside `scopeBase`), 23, 28a, 34a, 37
missed:  **34a** — the exclude-self checkbox went onto the OVERRIDE rows
         (`b7b4d35`) and not onto the task's own base row directly above them,
         in the same dialog. So the WebUI could say `descendants` for one
         capability and not for the task: three of the six bases unreachable
         from every graphical control, TUI picker included. A control added to
         one row must be carried to its siblings in the same walk.
missed:  **32** — second miss, same session, and the wording was the licence.
         "One serializer per grammar per RUNTIME" made two hand-written copies
         of the scope grammar sound correct; both were lossy in the same two
         ways and neither had the round-trip test the item claimed. Reworded to
         one serializer, full stop: the browser now calls `cli.ScopeSpec`
         through the wasm bridge and `scopeSpecJS` is deleted.
missed:  **31** — third miss, in its "do not lose what you do not show" form.
         The re-grant dialog rebuilt the scope from `scopeBase` + `scopeIds`,
         so `exclude_self` and the whole visibility pair were dropped on every
         apply: opening the dialog on a `global/descendants` task and pressing
         適用 wrote `subtree`. The scope string was already in the snapshot the
         entire time. Now carried through `ScopeSpec(..., carry)`.

Verified in a browser at 1280 and 390: all six bases reachable from the two
controls, and applying the dialog unchanged on a `global/descendants` task
leaves it `global/descendants`.


### 2026-08-21 `87c10a2` — AttachSessionResponse.kind + `session stream attach`

done:    1 (stream namespace, --stream open-then-follow, conflicts), 3, 8 (the
         wasm attach gate), 10 (the kind decision carried to EVERY attach-based
         verb: exec and resize refuse — resize would otherwise time out into
         the misleading exec_resize hint — send and raw snapshot deliberately
         agnostic with the reason in a comment, grid panes defensively stop,
         TUI `session attach` refuses and redirects), 24 (--stream on resume:
         kind is a per-open latest-recorded attribute, TaskStore.Resume §4c —
         the existing oneshot↔interactive conversion already answers it; read,
         not changed), 25 (event_stream=0 legitimately means PTY under that
         semantic, so no presence bit is owed), 27, 28a, 29, 30, 32
         (RenderText is THE renderer for event/request lines, used by the
         runner tap and the follow view, pinned from both sides), 33, 35, 37
omitted: 5 (the S session popup gains no stream toggle — TUI spawn of a stream
         session is the cmdline route until the stream write verbs land),
         6, 7 (the WebUI has no `session` command family at all and no spawn
         control for the kind; its attach paths refuse with guidance to the
         logs view, which is this kind's follower), 36 (session-debugging
         SKILL.md does not describe the stream verbs yet; the refusals
         self-describe, and the write verbs are the moment that text earns
         updating)
missed:  —

Item **28a caught a real defect before landing** for the first time: counting
the request builds surfaced that the CLI's own non-detach `session new
--stream` route ran `c.Interactive`, which splices NDJSON into a raw-mode
terminal. It became open-then-follow. The TUI's six builds are unreachable for
the kind by parse-time refusal (--stream needs -d there), which is a smaller
surface than wiring six literals.

The dummy-harness E2E also exercised `ErrBadLine` live: two raw `session send`
lines rendered as ⚠ warnings in both the follow view and the task log, and the
session survived — plus one send-without-newline sitting invisibly in the
adapter's line buffer until the next newline flushed it, which is the PTY
"text sits on the prompt" semantic and worth remembering when `stream turn`
is built (it must append the newline itself).

### 2026-08-21 — the claude preset supplies the event-stream adapter

Operator question, not a bug report: 「アダプターバイナリはどう指定するんだ…?」.
Reading the config path turned up that the answer was "not through any
documented route": `--agents claude` — the way
`feedback_use_runner_scripts` says to spawn a runner — produced a slot that
refused every event-stream task, because `KNOWN_AGENT_PRESETS` had no
`streamAdapter` key. `87c10a2`'s E2E passed the flag by hand and so never met
it.

done:    **S1** (the key goes in the preset map; the `sandbox-*` twins inherit
         it through the existing derivation, asserted equal to the base), 24
         (the value must ride BOTH expansion paths — `--agent-stream-adapter`
         for the default profile, the `streamAdapter` JSON key for every other
         name; a second claude slot in `--agents codex,claude` would otherwise
         lose the kind silently), 31 (the flag is emitted even when the value
         is EMPTY, so `--dry-run` states "this agent has no adapter" instead of
         leaving it inferred from an absent flag — gate on existence, not on
         value), 33 (`--agent-stream-adapter` joins `_CONFLICTING_FLAGS`: the
         list's invariant is "every flag `--agents` sets", so an explicit one
         alongside is refused rather than silently last-wins overridden), 35
         (README: the 5b block says which profiles serve the kind; also fixed
         two stale facts the event-stream work left — "all four binaries" and a
         Layout tree missing `cmd/harness-stream-adapter/`)
omitted: **S6 sandbox half** — `scripts/sandbox/README.md` and `probe.sh` gain
         nothing. The wrapper, its agent table and the container's security
         model are untouched: the adapter is a HOST process and the container
         only ever sees the agent argv it already got. Adding a "sandbox-claude
         serves event-stream tasks" line there would be exactly the unmeasured
         claim S6 warns about, since nothing has driven an approval through
         `podman run -i` yet. `.claude/commands/runner-up.md` (the other S6
         half) IS updated.
         **37** — the spec is not amended. It never said where the adapter path
         comes from (§2 places the adapter; `--agent-stream-adapter` names it),
         so there is no shipped behaviour for it to contradict. Recorded as
         entry 22 of the wiring log instead, which is where entry 21's handoff
         lives and where a next session would look.
missed:  —

**S1–S6's first firing in this log**, and it fired on the axis the section was
split out for: a 1–37 walk cannot reach `scripts/agent_presets.py`, and nothing
in `cli/`, `tui/` or `webui/` mentions it. The defect was not a missing pixel
or a dropped field — every UI surface for the kind was correct and complete
(`87c10a2`'s walk was thorough) — it was that no documented way existed to
LAUNCH a runner that serves the kind. Worth naming as a class: a feature can
pass a full 1–37 walk and still be unreachable, when what is missing is the
agent-launch config rather than an operator surface.

One thing S1's own wording got right in advance: "the twin must stay DERIVED
(only `bin` changes)". That rule produces the correct answer here for a reason
it does not state — the adapter runs on the host, so a hand-copied twin that
"helpfully" rewrote the path into the container would have been wrong. Added
the reason to the derivation comment and pinned it with the equality assertion.

### 2026-08-21 `9fef2b1` — the event-stream write verbs and the TUI chat

done:    1 (four CLI verbs + their flags), 3 (TUI cmdline parses all four), 4
         (`r` gains a third meaning; keys_test forced the help row with it), 10
         (the `session stream` family: every member that exists is on BOTH the
         CLI and the TUI cmdline — the deciding argument was that a family with
         one member parsed and its companions dropped is this item's own
         failure shape), 24 (the same option on the two write paths: the
         short-lived per-call attach and the chat's held one, which is why both
         route through cli rather than each building a message), 27 + 28a (both
         writers go through `cli.EncodeStreamMsg`; the TUI assembles no
         `streamagent.Msg` of its own, so the "reaching the funnel is not
         reaching the wire" gap cannot open here), 29 (`stream <verb> <id8>:
         sent`, never a bare ok), 30 (results to `a.cmdresult`), 32 (ONE builder
         for the grammar, newline included, pinned by a round-trip through the
         ADAPTER's decoder rather than through encoding/json), 33 (approve
         refuses neither-or-both of --allow/--deny, and refuses --message on an
         allow, instead of picking), 35, 37
omitted: 6, 7, 8 (WebUI) — **deferred to the next increment at the operator's
         direction**, which is a different verdict from the `87c10a2` walk's
         omission. It has no `session` command family in `runCmd` at all, so
         this is a family to add rather than a flag to thread.
         36 — no agent-facing skill describes the stream verbs yet; the CLI's
         own usage text carries them, and session-debugging's text earns
         updating when an agent is expected to drive this kind.
missed:  —

Item **4 is worth a note for its own sake**: `r` now means three things by
kind (take over a PTY, resume a finished task, open the chat), and the binding
table forced the help to say so because keys_test pairs every dispatched key
with a row. That guard did the work here without anyone remembering it.

**What the walk did NOT catch, and no item covers.** The chat rendered CENTRED
— its View branch was copied from the grid's, which centres fixed-width panes
deliberately, and full-width prose centred puts every line at its own indent.
Items 34/34a are the nearest neighbours and both are about a control's KIND or
a column set's arity, not about a layout constant copied from a sibling whose
reason did not travel with it. Found by driving a real turn through the view.
Not proposing a new number for one instance: the general form ("a constant
copied from a sibling carries that sibling's reason, which may not hold") is
too broad to walk. Recorded so a second instance can be counted against it.

### 2026-08-22 (pre-landing) — `--json` on `session snapshot` / `session send --snapshot`

done:    1 (both usage strings + the `main.go` help block), 10 (the option went
         onto BOTH members that share the render path, and the walk closed the
         pre-existing asymmetry it found rather than matching it: `send
         --snapshot` accepted `--style` but not `--color`, so `--json` would
         have shipped a `spans[]` that can carry colour on one verb and never on
         the other), 24 (`--json` means the same thing on both paths, and the
         snapshot-only flags stay refused without `--snapshot`), 31, 32, 33
         (`--raw` + `--json` refused instead of one silently winning; `--json`
         / `--color` without `--snapshot` join the existing stray-flag guard),
         36
omitted: 3, 6, 7 — the TUI cmdline's `parseSession` and the WebUI `runCmd` do
         not parse `session snapshot`/`send`/`exec` at ALL, same standing
         omission as the `06c534e` entry: the non-TTY trio is agent-facing.
         **8 is stronger than an omission and worth separating**: `--json`
         cannot exist in wasm, because the whole VT render does not — 
         `cli/snapshot_native.go` is `//go:build !js` and the browser renders
         through xterm.js instead. Structurally impossible, not unbuilt.
         35 — the README has no `session snapshot` flag reference to update; its
         session block lists commands, and the only two mentions are a `--raw`
         line in the stream section and the `exec_view` caps row.
         37 — no spec under `docs/superpowers/specs/` states snapshot's output
         format, so there is no shipped behaviour for this to contradict.
missed:  —

**27/28a are `n/a` for an unusual reason worth recording**: the count of request
builds this option reaches is ZERO. `--json` never becomes a wire field — it
selects an encoding of a response the client already has. That is the first
entry where 28a's counting question has a legitimate answer of none, as opposed
to "I did not count".

Item **32 shaped the diff rather than being satisfied by it.** The obvious
implementation is a second walk of the VT grid that emits JSON, next to
`scanSpans` which emits the `--- styles ---` text — two descriptions of one
screen, which is the drift 32 exists to forbid. Instead `collectSpans` became
the only scan and the text report is now RENDERED FROM its result through
`ScreenSpan.label()`, so the human form is a projection of the structured one.
Pinned two ways: `TestFormatSpansIsAProjectionOfCollectSpans`, and a live
byte-for-byte diff of `--style --color` output between the pre- and post-change
binaries against the same session (2664 bytes, identical).

Item **31 decided a field that would otherwise not exist.** `spans: []` alone
cannot separate "no style dimension was requested" from "requested, and the
screen has none" — the same not-shown/not-measured collapse the item keeps
catching, one level up: here the ambiguity is about whether the MEASUREMENT was
taken. So the object carries `attrs` and `color` booleans reporting what was
COLLECTED, and `collectSpans` returns `[]` rather than nil so the field is never
JSON `null`. Gate on existence, not on value.

Item **36 caught a real drift inside this walk**: the embedded SKILL.md was
edited again after being mirrored (a correction that `start`/`end` are grid
COLUMNS, not offsets into `lines[row]` — they coincide only while every earlier
cell is single-width). `TestMirrorsMatchEmbeddedSkills` failed on the byte
difference. The item is a reminder; the test is what actually held.

### 2026-08-22 (pre-landing) — the visibility half becomes editable (WebUI + TUI picker)

Operator question, not a bug report: 「webui って visibility の scope いじれないん
か?」. It could not: the two graphical surfaces CARRIED that half and edited only
the action one, so three of its states were reachable from typed grammar alone.

done:    2 (`cli.ScopeSpec` stays the one serializer; its `carry` parameter is
         GONE — see 32), 4 (picker key `v`; picker-local rune switch, so
         `tui/keys.go`'s mainKeyMap is untouched — the `A`/`N` precedent),
         5 (picker gains a `see:` row and a second checkbox per task row),
         6 (spawn form + re-grant dialog: rank radios + a `+vis-ids:`
         checklist), 8 + 22 + 23 (`visBase`/`visIds` across the bridge;
         `scopeVisBase`/`scopeVisIds` raw on the snapshot — `""` for NOT
         STATED, which no label form can express), 9, 24 (identical meaning on
         the spawn and re-grant paths), 25, 27 + 28a (both JS request builds
         and the picker's single `Result()`), 31, 32, 33 (an exclude-self
         visibility rank is REFUSED, not silently dropped — self is always
         visible), 34a, 35
n/a:     1, 3 (the CLI and the TUI cmdline already took the whole grammar
         through `cli.ParseScope`; this walk adds no flag), 11–21 (the scope
         label already printed both halves everywhere), 28 (`VisBase`/`VisIds`
         were already persisted), 36, 37 (no skill or spec states the UI's
         control set; `server/scope.go` is the semantic authority and already
         does)
missed:  —

Item **31 fired twice, and the second one changed the design.** First as the
three-state radio: an unstated rank is its own value ("follows the action
rank"), so `base に従う` is a radio option rather than the absence of one —
without it, opening either surface would have promoted every default to an
explicit rank. Then, harder: I wrote a rule that vis-ids are dropped at a global
visibility rank, mirroring the action set. The picker test caught it
immediately — seeding a `global/subtree+vis-ids:X` task and applying it
UNCHANGED erased the clause. The mirror was false: `global+ids:` does not parse,
so dropping the action set is the grammar's rule, while `global/…+vis-ids:`
parses and is merely redundant. **The invented rule was deleted rather than
scaffolded** (Pitfall 11), in the Go picker and in the JS, along with the
`disabled` styling that would have hidden a value still being sent.

Item **32 got to delete a parameter instead of adding one.** `ScopeSpec(base,
excludeSelf, ids, carry)` took the target's whole scope string and read only the
visibility half back out of it, purely because no graphical control could edit
that half. Carrying was never the goal — not erasing was — so the honest fix
once controls exist is `ScopeSpec(base, excludeSelf, ids, visBase, visIds)` and
no second way to set the same field. Scaffolding a rule outlives the rule unless
someone goes back for it.

Item **34a is the reason the TUI picker is in this diff at all.** Its recorded
miss was a control added to one row and not carried to its sibling in the same
dialog; the sibling here is a whole surface. Both were built from controls each
already had — a radio row and a task checklist — so neither grew a text box, and
the parser stayed in Go.

Item **35 turned up a stale paragraph, on exactly this axis.** The README still
said a visibility rank narrower than the action rank "is refused, and not as
policy", describing an invariant deleted in `c8965b3` — `server/scope.go` says
in bold that the two ranks are deliberately NOT compared. The new controls can
build that combination and the server accepts it, so the doc would have taught
the opposite of what the UI does. Rewritten from the code comment, which is the
authority.

Verified live against a throwaway instance, both viewports: the spawn form
serialized `global/subtree+ids:…+vis-ids:…` end to end through the bridge; the
re-grant dialog seeded `global` + one vis-id from a task set that way and echoed
its stored scope byte-for-byte (an untouched apply is a no-op); editing the rank
to `none` and unticking the see-only task applied, and the server then reported
`none/subtree`. At 390px every radio stayed `inline-block` beside its own label
with no sideways scroll — the container-selector CSS from 34a's own fix covers
the new row without touching it.

### 2026-08-22 (pre-landing) — `session snapshot --detect`: screen → agent state

Follows the herdr read ([[reference_herdr_for_harness_design]]): a rendered
screen plus the OSC title, judged by priority-ordered rules held as DATA, with
the evidence for the verdict. The point is `blocked` — waiting on a HUMAN —
which PTY byte-quiescence cannot tell from thinking, because both are silent.

done:    1 (`--detect` / `--detect-agent` on both snapshot-rendering commands,
         both usage strings, the `main.go` help block), 2 (one rule format, one
         loader, one evaluator; the rules are validated AT LOAD so a rule with
         no condition or an unknown region is a named error rather than a
         detection bug months later), 10, 24, 29 (the report names the state,
         the rule, its region and priority, AND the text that rule read — a
         bare "blocked" would be the count-without-a-target this item exists
         for), 31, 32, 33 (three refusals: `--raw`+`--detect`, `--detect-agent`
         without `--detect`, and an unknown agent that NAMES what is
         available), 36
omitted: 3, 6, 7 — standing omission, unchanged: the TUI cmdline and the WebUI
         `runCmd` parse no `session snapshot` at all.
         8 — the evaluator itself builds for wasm (no build tag), but the
         browser has no screen to feed it: `cli/snapshot_native.go` is
         `//go:build !js` and the WebUI renders through xterm.js. Available,
         unreachable — worth separating from "not built".
         35 — the README has no `session snapshot` flag reference to extend.
missed:  —

Item **31 decided two fields.** `unknown` is a first-class state with a
`fallback_reason`, so "no rule claimed this screen" and "the agent is free"
cannot be the same answer — the collapse that makes a silent misdetection read
as a confident verdict. And `title` is reported even when empty, because an
empty title is a measurement (a long-quiet session's title can age out of the
replay ring) rather than a missing field.

Item **29 is the whole feature, not a formatting note.** A verdict that says
only `blocked` is unfalsifiable; one that says which rule fired, on which
region, at which priority, and prints the text that rule read, can be argued
with. That is the property worth copying from herdr — not their regexes, which
we did not take.

**A live run contradicted the fixtures and improved the rules.** Pointing
`--detect` at THIS session mid-turn returned `working`, and the `--json` explain
showed THREE rules matching at once: the title spinner (1100), the interrupt
hint (960) and — the surprise — `prompt_box_idle` (950). Claude keeps its input
box on screen for the entire turn, so a screen-only idle rule reads a working
agent as free, and only the priority ordering saves it. The same run surfaced
`· esc to interrupt` in the footer, which became a second working rule: it does
not depend on the title, which a replay ring can drop. Both are now fixtures.
Negative control: the same command against a plain bash pane returns `unknown`
with `no_rule_matched`, not `idle`.

### 2026-08-22 (pre-landing, follow-up) — the detection defects the operator found within the hour

Two, from one pasted `--detect --json`. Both were caught by the explain output
itself, which is the case FOR that output: the verdict said `unknown`, and the
per-rule evidence said which region each rule had read, so the diagnosis started
from data rather than from a re-run.

done:    2, 29, 31, 32, 33 — unchanged shapes, re-exercised.
missed:  — but recorded because the FEATURE shipped two defects a live operator
         hit immediately, on a change whose own walk was clean.

**1. The window title came back as one byte.** Chased the wrong way first: the
capture is cut on a settle timer, so a mid-sequence tail looked like the answer.
A probe killed it — x/vt only fires its Title callback on a TERMINATED sequence,
and the raw capture held the full 36-byte title, BEL-terminated, a kilobyte from
the end. Isolating the sequence found the real cause: **x/vt's Title callback
truncates at the first multi-byte character**, unconditionally (tried with no
prefix, ASCII text, UTF-8 text, an earlier ASCII title, an earlier UTF-8 title).
Now the title is scanned out of the captured bytes instead, with a test that
asserts the library path is STILL wrong — so if x/vt is fixed, the scan's reason
for existing is visible rather than folklore.

**2. `!` is a prompt marker.** Typing `!` replaces Claude's `❯` with it (shell
mode), so the idle rule missed a session plainly waiting for input. The
operator's one-line correction — "`!` does not appear unless I type it" —
converted this from "a hint row cycles" (my guess, wrong) into a marker-set gap.
`/` and `@` are deliberately NOT added: their rendering has not been observed,
and guessing them is how a rule set starts matching screens nobody has seen.

**The lesson is about the fixtures, not the rules.** Every fixture came from a
screen I had captured, which felt like the disciplined choice and still only
covered the states I happened to drive: I never typed `!`, so shell mode did not
exist for me. Screens an OPERATOR produces are a different distribution from
screens an agent produces, and only one of those was in the test set.

### 2026-08-23 (pre-landing) — the repaint carries the title; `--with-synth` inverts to `--without-synth`

Operator report, not a bug filing: 「snapshot したときに title がない判定になるのよね
しばらくしたときに」. One symptom, three causes stacked.

done:    1, 10 (the flag went onto BOTH members that share `printSessionScreen`
         — `session snapshot` and `session send --snapshot` — rather than onto
         the one where `--raw` lives), 24 (the option now has a written meaning
         on THREE paths: drop them from the emitted stream (`--raw`), from what
         the emulator is fed (the render), and the same again under `send
         --snapshot`; before this it had a meaning on one and was refused on the
         others), 27 (`screenOpts` is this family's funnel and says so in its own
         doc comment), 28a, 29, 31, 33, 35 (checked: the README's single mention
         does not describe the withholding, so nothing contradicts), 36, 37, 38
omitted: 3, 6, 7 — standing omission, unchanged: the TUI cmdline and the WebUI
         `runCmd` parse no `session snapshot`/`send` at all.
         8 — structurally impossible rather than unbuilt, same as the `--json`
         and `--detect` entries: `cli/snapshot_native.go` is `//go:build !js`,
         so there is no wasm render for the flag to steer.
missed:  —

**Item 38's first firing that changed the diff**, and on exactly the axis it was
split out for. Asking "do the live panes render this?" is what turned up that
`tui/pane_streamer.go` and `cli/preview_wasm.go` both read
`CommandExecutionStream.Stdout()` — which MERGES Stdout and Synth — while the
native snapshot renderer passed `includeSynth=false`. Three renderers, one
deprived, and the deprived one is the only one anybody had complained about.
That comparison is what converted "should the default change?" from taste into
evidence: two thirds of the surfaces already behaved the new way.

**Item 33 caught a live defect DURING the walk.** `--without-synth` was added to
`session send`'s flag set and not to the `fs.Visit` stray-flag switch beside it,
so without `--snapshot` it would have parsed and done nothing — this item's exact
failure shape, in the same edit that invoked the item. Verified after fixing:
`session send --without-synth <id> hello` now errors.

**Item 28a found the caller untagged tooling cannot see.** Counting the builds
turned up `c1.SessionSnapshot(...)` in `integration/session_snapshot_raw_test.go`,
invisible to `go build ./...`, `go test ./...` and the untagged vet — caught by
`make vet`'s second, `-tags integration` pass, which exists for this.

**Item 36 caught a doc sentence the change FALSIFIED**, which is a different job
from the mirror-drift it usually catches. `session-debugging`'s SKILL.md told
agents that an empty `title` is a measurement because "a long-quiet session's
title may have aged out of the replay ring". True when written; false the moment
the repaint carried the title. A doc that stays byte-identical across its mirrors
can still be wrong in all three.

**The walk was skipped and then requested.** I had already written and tested the
flag change before the operator asked 「そもそも checklist あるよな」. Same datum as
the `74ff10d` entry: the trigger ("adding an option to any verb family") fires in
the skill's text and not in practice. Two of the four items that did work here
(33 and 28a) were found only because the walk ran, so the cost of skipping it was
not hypothetical.

### 2026-08-23 (pre-landing) — `live` on the snapshot object: what arrived, not what is drawn

Operator question, not a bug report: 「frame update rate みたいなのって snapshot 時に
出せないんだっけ」. It could not. The material was already flowing and being
discarded — `CollectRaw` classifies Stdout/Stderr vs Synth per frame and already
returned a `synthesised` count that `collectScreen` threw away with `_`.

done:    1 (no new flag; the `--json` help text's KEY LIST is the surface, and it
         enumerates every field — leaving `live` out of it would make the help
         text lie about the object beside it), 10 (`session send --snapshot`
         shares `printSessionScreen`, so both members carry the field and the
         `--detect` line with no second rendering), 24 (all four render paths
         produce it identically because all four funnel through `collectScreen`),
         27 + 28a (counted: `ScreenSnapshot{` is constructed in exactly ONE place,
         `buildSnapshot`, whose doc comment already says that is the reason it
         exists — so the "reaching the funnel is not reaching the wire" gap cannot
         open), 29, 30, 31, 36, 37
omitted: 24's `--raw` half — `SessionSnapshotRaw` does NOT surface it. That path
         promises bytes and already spends its one stderr line on the synthesised
         count; a second note would compete with it for the same channel, and a
         measurement ABOUT a capture belongs with the structured form. Recorded
         rather than left to look like an oversight.
         35 — the README still has no `session snapshot` output reference to
         extend (re-verified by grep: two mentions, `--raw` in the stream section
         and the `exec_view` caps row).
         38 — `tui/pane_streamer.go` and the WebUI preview hold the SAME stream
         and could measure this CONTINUOUSLY rather than by a 1500 ms sample,
         which would be strictly better. Not built: they have no verdict to print
         it beside, and the measurement's intended consumer — a detection rule —
         does not exist yet. Building half of it there would ship an asymmetry
         nobody had looked at, which is the outcome this item exists to force.
missed:  **38** — the omission above was recorded with a FALSE reason, and the
         operator falsified it within the hour: 「tui に rate 足すみたいなのって既に
         デバッグ用表示のあれなかったっけ」. The TUI grid pane has had a per-pane
         diagnostic overlay the whole time — `HARNESS_GRID_DIAG` →
         `PaneStreamer.DiagLine()`, overlaid on each pane's first body row
         (`tui/grid.go`) — already counting `rxBytes` and `reads`. So "no verdict
         to print it beside" was simply wrong: there was a surface, it was
         printing the same two quantities CUMULATIVELY, and cumulative counters
         are the thing a rate exists to replace (`rx=41230` cannot say whether
         anything is arriving now; reading it needs two screenshots and a
         subtraction, on exactly the pane you are watching because it looks
         stuck). Fixed in the same session: `DiagLine` now carries `B/s` and
         `rd/s` over a rolling one-second window, and the overlay gained a `diag
         [on|off]` cmdline verb because an env var can only be set before launch
         — a grid that goes wrong after ten minutes cannot be relaunched without
         losing the state being diagnosed.

         **What made the reason false is worth naming.** I searched for a place
         to print a VERDICT, because that is what the CLI change had just built.
         The TUI surface is not a verdict, it is a diagnostic overlay, so the
         search that would have found it is "does this surface already report
         anything about the stream" — the question item 38 actually asks. An
         `omitted` verdict is only as good as the search behind it, and this one
         searched for the wrong noun.

**And the fix itself then shipped a rendering defect no item covers.** The rate
was derived from the OPEN window as count/elapsed, so an idle pane "decayed to
zero on its own" — visibly, one render per tick. Operator, within minutes:
「なんかすげー勢いで数値がカウントダウンするみたいになってますけど」. Nothing in 1–38
asks whether a displayed value is STILL when its subject is; item 34 is the
nearest neighbour and is about a column set's arity, 34a about a control's kind.
This is the second instance of the general form the `9fef2b1` entry declined to
number ("a property of the render that no item interrogates" — there, a centred
chat pane). Two instances, still different enough not to share a number: one was
a layout constant copied from a sibling, this one is a value that animates while
its subject is static. Recorded so a third can be counted against them.

Worth keeping for the test discipline rather than the checklist: the first
negative control **passed**, i.e. failed to falsify. A rolled window resets its
count, so count/elapsed yields a steady 0 and the buggy implementation looks
correct — the bug only shows for a burst shorter than one window. A negative
control that goes green is not a clean bill; it means the control did not reach
the defect.
n/a:     2–9, 11–23 — no grammar, no input surface, and 11–23 walk TASK fields
         across listings while this belongs to a CAPTURE. Same reasoning as the
         `fe894b4` entry that produced item 38.
missed:  —

Item **31 fired hardest, and it decided the field's shape rather than its
visibility.** A count alone cannot be read: `0 frames` is indistinguishable from
"not measured", so `window_ms` travels with it and both are printed and
marshalled unconditionally, zero included. The same axis produced `anchored` —
without an end-of-replay repaint the window still holds replayed history
delivered at wire speed, so the numbers look identical and mean nothing. That is
the not-shown / not-kept / not-measured progression this row keeps extending,
now with a fourth face: **not-VALID**. A measurement that cannot say whether it
is meaningful is worse than an absent one, because it reads as data.

**A negative control, per Pitfall 10.** The anchoring IS the feature, so it was
removed to confirm the test goes red: the same capture then reads 4 frames /
34 B / 1500 ms instead of 2 / 8 / 1300 — the replay burst counted as live output,
which is exactly the fictitious rate the field would otherwise report.

Item **29 fired on a measurement rather than a mutation**, the same one-layer-out
shape as the `--detect` entry: the line names all three quantities and appends
`(no rule reads this yet)`, because a number printed beside a verdict will be
read as part of it unless it says otherwise.

**What the change did NOT do, deliberately.** No detection rule consumes `live`.
`detect_rules.json`'s condition language matches text against screen regions;
giving it a numeric input is a schema change that should follow evidence about
which thresholds separate the states, not precede it.

**The trigger fired late again.** The implementation, its tests and the negative
control were done before the checklist was invoked — third entry in a row saying
so (`74ff10d`, the `9580515` entry, this one). Unlike those two, nothing was
found by the walk that the diff had missed; what the walk produced here was the
three `omitted` verdicts, which are the part that would otherwise have been
silent.

### 2026-08-23 (pre-landing) — `board subscribers` carries the delivery position

The agentboard's "how far has this task been shown its messages" mark moved from
a client-side cursor file into server state, and the whole point of moving it was
that a file on the runner host is on NO operator surface. So the field exists
because of this checklist's own axis, not merely subject to it.

done:    5 (`tui/board.go` subscribers view), 6 (`renderBoardSubscribers`), 8
         (the wasm bridge), 10 (`board topics` also consumes `BoardSubscribers`
         for its per-topic counts — the same type change reached it on all three
         surfaces), 24 (`board subscribers` with and without a topic: the mark is
         per (task, topic), so both paths report identically), 27 (one builder,
         `Board.ListSubscribers`; all three UIs read it through
         `cli.BoardSubscribers`), 28a, 29, 31, 37
omitted: 32 — the display string `name(shown=N pending=M)` is hand-written in
         THREE places (CLI, TUI, JS). It is not a grammar: nothing re-parses it,
         and each surface embeds it in a different row format. Recorded rather
         than left implicit, because three copies of one format is the drift this
         item exists for even when the format is display-only.
         36 — the harness-cli skill's rewrite is a separate task in this plan;
         it names `board subscribers` as the way to SEE the position.
n/a:     1, 2, 9 (no flag, no grammar, not a spawn field). 3 and 7 for a reason
         worth stating rather than assuming: `tui/cmdline.go` has no `board` verb
         and `runCmd` has no `board` case — both verified by grep. The board is a
         keybinding-reached modal and a tab panel respectively, so unlike the
         `session snapshot` standing omission there is no parser that COULD have
         taken it. 11–23 walk TASK fields across listings; this is a board row.
         28 (the mark is in-memory taskState and dies with the board it indexes —
         a spec Decision, not an oversight). 34, 34a, 38. 35 (grep: the README
         has no `board subscribers` output reference). S1–S6 (no agent, bin,
         argv, credential, egress or env change; also grepped `scripts/` for
         `agent-cursor` / `since-last` to confirm the sandbox never referenced
         the file being deleted).
missed:  —

Item **28a answered its counting question in two different ways in one walk**,
which is worth recording because only one half was compiler-checked. Changing
`Patterns` from `[]string` to `[]SubscriberPattern` made the Go compiler
enumerate every consumer for me — five sites across `cli/`, `tui/` and the wasm
bridge, each a build error until fixed. **JS has no such guard**, so the browser
half was counted by grep instead: exactly two `.patterns` consumers in
`main.js`, both updated. A type change is a free 28a walk on one side of the
bridge and no help at all on the other.

Item **8 nearly shipped a runtime panic that `make wasm-check` passed.** The
bridge builds `[]any` and appended the pattern value into it — a struct satisfies
`any`, so the compiler was content, and `js.ValueOf` would have panicked on a Go
struct at runtime. The same edit surfaced a second, quieter one: board seq is
UnixNano-seeded (~1.9e18), past `Number.MAX_SAFE_INTEGER`, so `shown` had to
cross as a decimal STRING like `lastSeq` already does. A `float64` would have
rounded to the nearest ~256 and nobody would have seen it.

Item **31 is why the zero case has its own test.** A topic nothing has been
published to reports `shown=0 pending=0`, not an omitted pattern — "subscribed,
nothing yet" and "subscribed, all read" are different states and the whole field
exists to separate them. `TestBoard_ListSubscribersShowsUnpublishedTopic` pins
it. Gate on existence (is this topic subscribed), never on value.

### 2026-08-24 (pre-landing) — `.harness/config`: a client workspace restored on start and reconnect

A named set of connection values, a task to bring back, its forwards and a grid
selection, applied by the TUI on start, on reconnect and on `workspace apply`.
Walked BEFORE the spec was written, which is the first entry in this log where
the trigger fired on time — and the walk changed the design twice before any
code existed.

done:    1 (`--config` / `--workspace` on both binaries, both usage blocks), 2
         (the config delegates every value grammar it does not own: `forward`
         to `cli.ParseForwardSpec` / `ParseRemoteForwardSpec`, `grid` to a
         `cli.ParseGridArgs` EXTRACTED from `tui.parseGrid` for this — the new
         package cannot import `tui`, and a copy would have been a mirror with
         no way to fail loudly), 3 (`workspace save|apply|ls|show` in the TUI
         cmdline), 9 (the workspace feeds `tui.Config`'s existing
         `Server`/`DefaultRepo`, adding no second state), 10 (a new verb family
         on the CLI and the TUI cmdline; `harness-cli forward` deliberately does
         NOT read the file's forward lines — that verb takes its specs as
         arguments and mixing an implicit source in makes "which one took
         effect" unanswerable), 24 (per-path meaning written down: `harness-cli`
         reads only server-cid / ws-path / repo, the TUI reads all of it, and
         there is no `harness-cli workspace apply` at all), 25 (`GridSet` is a
         presence bit — `grid =` with an empty value is the unnarrowed grid and
         is NOT the same as omitting the key), 27 + 28a (the detached resume
         goes through `auth.opts(sessionRequest{…})`, the funnel
         `TestSessionOptsIsBuiltInOnePlace` guards; counted the starter call
         sites before changing their signature — two, plus the ONE
         `PortForwardSession{` construction site), 29 (every apply line names
         its subject: `workspace default: -L 3000:… on 3f2a9c… failed: …`, never
         a bare count), 30 (results to `a.cmdresult`), 31 (the save prints
         `N in-process skipped` even at zero — the operator wondering where
         their `t` pane went needs the zero), 32 (`cli.GridArgsString` is the
         other half of `ParseGridArgs` and its round trip is pinned;
         `cli.PortForwardConfigSpec` is pinned by feeding its output back
         through the forward parsers), 33 (an unknown key, header or enum value
         in the file is a parse ERROR, not a skipped line — a typo'd `fowardd`
         would otherwise establish nothing while the file looks right), 35, 37,
         **S5**
omitted: 4 (no keybinding: re-applying is rare and the cmdline reaches it; a
         dedicated key would need a free letter for an action taken once a day)
         6, 7, 8 (WebUI): a browser has no file to read, which IS the reason
         this design is client-local; and independently it cannot listen, so
         `-L` has no equivalent there — its analogue is the preview pin, which
         binds nothing locally, and `-R` (dial back to the viewer's own host)
         means nothing on a phone. A workspace applied in the WebUI would mean
         something different from the same file applied in the TUI.
         36 — no agent-facing skill mentions the config, deliberately: an agent
         must never read an operator's workspace, and documenting the flag in a
         skill agents read would invite exactly that.
n/a:     5, 11–23, 26, 28, 34, 34a, 38 — nothing new is DISPLAYED on a task or
         runner row and nothing crosses the wire; `FromWorkspace` on
         `PortForwardSession` is client-local teardown bookkeeping, which is why
         it is NOT surfaced: the server-side registry has no notion of a
         workspace and giving it one would mean a wire field. S1–S4, S6 (no
         agent, bin, argv, credential or egress change).
missed:  —

Item **S5 fired, and it is the only item that could have caught this.** The
sandbox wrapper forwards environment into the container BY PREFIX
(`scripts/sandbox/agent-in-podman.sh:385`: `case "$name" in HARNESS_*) CLI+=(
--env "$name" ) ;;`), so a `HARNESS_CONFIG` left in a runner's environment would
ride into EVERY sandboxed agent — pointing at a path that inside the container
either does not exist or is a different operator's file. Nothing in `cli/`,
`tui/` or `cmd/` mentions that forwarding. The answer was to refuse to read any
config when `HARNESS_AUTH_TICKET` is set, which is the unambiguous "I am an
in-task agent" marker (`cli/cliopts/cliopts.go` requires it with no flag
fallback). **Verified live, by accident and then on purpose**: running the new
binary from inside this task silently ignored a malformed config, and the same
file with the variable scrubbed exited 2 naming the line.

Item **33 decided the parser's whole error posture**, not one flag. The
alternative — skip what you do not recognise, the way most ini readers do —
fails silently in the one direction that matters here: a workspace that
establishes nothing looks identical to one that was never applied.

Item **1 turned up a defect in code the change did not add.** `harness-tui`'s
`--server-cid` and `--ws-path` carried their defaults INSIDE `flag.String`, and
a flag default is indistinguishable from an operator typing that value — so the
built-in would have beaten the workspace on every run and `--workspace default`
could never have supplied a server-cid. Both defaults moved out of the flag and
are applied after resolution. The pre-existing tier order (flag > env) was
correct; adding a third tier below it is what exposed that the first tier was
being populated by nobody.

Item **2 is why a package boundary moved.** `cli/workspace` must not import
`tui` (the dependency runs the other way), so the `grid` argument grammar could
not stay in `tui/cmdline.go` if the config was to accept the same string an
operator types. Extracting it to `cli.ParseGridArgs` is what let the config
reuse the parser instead of mirroring it — the item's rule producing a
refactor rather than a check.

**Two design reversals came from the operator, not the walk**, and both are
worth recording because the walk would not have caught either. The first: the
config's `forward` lines had no task binding at all, because I wrote them as a
flat list under the workspace — 「forwardタスクに紐づいてるよね??」. A forward is
registered against a task id and a `-R` is bound to that task's RUNNER, so the
binding belongs in the section header. The second: an `attach` key that
collapsed the wire's three attach modes into one and, being `control`, would
have silently taken a session back from another client on every reconnect —
「そもそも欲しいのはresumeしてはほしいけどattachは別にしてほしくない」. The answer
was to delete the key: resume runs DETACHED and the grid restores the screen,
and grid panes attach as `cowrite`, which the schema defines as non-takeover.

### 2026-08-25 (pre-landing) — `ssh-gateway`: an ssh front door to a session

A listener inside an ordinary harness client. The ssh user name names the task
and the attach mode; the channel is spliced to the existing AttachSession
stream. No wire change, no server change.

done:    1 (`ssh-gateway` verb + usage block in `cmd/harness-cli/main.go`), 3
         (`parseSSHGateway` in `tui/cmdline.go`, beside `parseForward`), 10 (a
         new verb family on the CLI and the TUI cmdline; nothing added to an
         existing family), 24 (per-path meaning written down for the one option
         that has paths: the three user-name forms, what each does to the
         control seat and to the PTY size, and `--authorized-keys` being
         optional on loopback and mandatory off it), 27 (both surfaces call
         `sshgw.Listen`/`Run` with the same `Options`; the host-key default and
         the address-splitting hints live in `sshgw` — `DefaultHostKeyPath`,
         `HostOf`, `PortOf` — rather than being recomputed per surface), 28a
         (counted the builds: `grep -rn 'sshgw.Options{'` returns exactly two,
         one per surface, and the attach itself is built at ONE site inside the
         package), 29 (start names the bound address and the invocation to
         paste into `~/.ssh/config`; stop names the address it is stopping), 30
         (TUI → `a.cmdresult`; the CLI writes to stderr and never to stdout),
         31 (`ssh-gateway` with no argument prints "not running" rather than
         nothing, and an unusable `pty-req` size is reported rather than
         silently defaulted), 32 (the user-name grammar is parsed in ONE place,
         `sshgw.ParseUserName`; the hint line that produces an example is built
         from the same package's `HostOf`/`PortOf`. No JS mirror exists to
         drift, because 6–8 are structurally n/a), 33 (a non-loopback
         `--listen` with no keys is a startup REFUSAL, not a quietly open
         listener; an unparseable host key is an error, not a regeneration; an
         unknown user-name suffix is rejected naming the accepted forms), 35
         (README: the harness-cli summary list, a new **SSH gateway** section,
         and the TUI cmdline verb list), 37 (the spec was amended twice DURING
         implementation — see the miss below)
omitted: 4 (no keybinding: every task-pane key acts on the selected task, and a
         gateway is process-scoped, so there is no row for a key to act on)
         5 (no modal: `PortForwardModal` exists because a forward spec is four
         fields with no default; a gateway takes one optional address)
         36 (no agent-facing skill: this is an operator surface, and a listener
         that hands out operator-grade attaches is not something to document to
         agents)
n/a:     2 (no caps/scope grammar), 6, 7, 8 (a browser cannot accept an inbound
         TCP connection, so no wasm build can host a listener — `cli/sshgw` is
         `!js` and `make wasm-check` proves it never enters that build), 9, 26
         (no spawn), 11–23 (no new task or runner field; a gateway attach shows
         up in the observer counts that already exist — verified in the live
         run's `ls` row), 25, 28 (no wire field, no WAL), 34, 34a (no table
         column, no form), 38 (the gateway renders no screen of its own; it
         hands PTY bytes to an ssh client, and neither live pane is involved).
         S1–S6: no agent added, renamed, or changed in bin, argv, log format,
         credential mode, egress or launch env.
missed:  33 — caught before landing, by the end-to-end test rather than by the
         walk. `exec` was REFUSED with the reason written to the channel's
         stderr, which reads as "takes effect or errors" and is neither: a
         client whose request is refused tears the session down without ever
         draining stderr, so the sentence was written and never seen. The test
         asserted the reason ARRIVES, which is the assertion the item implies
         and the walk does not make. Now accepted-then-answered with exit 1.
         The item's wording is fine; what was missing is that "errors" has to
         mean an error the operator can READ.

Two things this walk is worth recording for beyond the numbers. First, item 6–8
came back `n/a` for a structural reason rather than a scope decision, and that
is the first time in this log that a whole UI is unreachable **by
construction** — worth stating in the spec rather than leaving as three empty
cells, because a later reader would otherwise read it as an omission someone
might close. Second, the walk was run AFTER the code and found nothing 1–10
had not already forced; the value came from 24, 32 and 33, which are the
meaning items. On a verb whose whole content is a grammar and a set of
refusals, the semantics axes are the checklist and the surface list is the
formality.

### 2026-08-25 (pre-landing) — `exec`: a command in a task's worktree, and `exec_count`

A verb family AND a displayed field in one change, so both halves of the list
fire — unlike the `ssh-gateway` walk immediately above, where 11–23 were all
`n/a`.

done:    1 (the verb, its per-verb usage, the `main.go` help block, AND a
         cross-reference added to `session exec`'s line so the two are told
         apart at the point of use rather than only in the README), 3
         (`parseExecRun` in `tui/cmdline.go`, beside `parseForward`), 6 (WebUI
         task-sheet action), 7 (`exec` case in `runCmd`), 8 (`harness.execRun` /
         `execRunList` / `execRunKill` / `execArgvText`), 10 (a new family on all
         three command surfaces plus ssh — and the walk CLOSED an asymmetry it
         found rather than copying it: `forward ls` takes a `-task` filter on the
         CLI and not in the TUI, so `exec ls` got the filter on both), 11
         (`execs=N`), 12, 14 (free: `sessionJSON` embeds `taskJSON`), 15
         (`exec_run` in the catalog, verified against a live server), 16, 17, 20,
         **21**, 23, 24, 28a, 29, 30, 31, 32, 33, 34, 34a, 35, 36, 37
omitted: 2 — there is no grammar to share: the argv is positional and each
         surface's three-line `--` peel differs in shape (the CLI's returns
         (taskID, argv), the TUI's also decides the sub-verb, the JS one is
         inside a switch). The one thing that IS a grammar — argv QUOTING for
         display — has a single implementation, `cli.ExecArgvString`, with the
         wire form as an adapter and the browser calling it over the bridge.
         4, 5 — no keybinding and no modal. The TUI cmdline resolves id
         PREFIXES, so `exec ab12 -- make test` is already short, and a key would
         have to open a text modal that duplicates the line directly below it.
         The WebUI DOES get a sheet action, and the asymmetry is deliberate:
         there the row you tapped supplies the 32-hex id, which is the friction
         on a phone.
         38 — a live pane renders a SESSION's screen, and an exec touches no
         session; that is the property it exists for. Asked the question the way
         the item's own recorded miss says to — "does this surface already
         report anything about this?" — and grepped `PaneStreamer.DiagLine`: it
         reports STREAM quantities for the pane's own attach (rx, reads, B/s),
         not task fields. The count belongs on the row above the pane, where it
         now is.
n/a:     9, 26 (no spawn option), 13 (whoami reports the CALLER's own authority,
         not per-task worktree state), 18 (runner detail describes a runner), 19
         (the picker selects capability/scope TARGETS; a running command is not
         a selection criterion), 22 (no dialog prefills from exec state), 25 (no
         set-style RPC — nothing has to tell absent from zero on the wire), 27
         (no shared request builder is involved; see 28a), 28 (`exec_count` is
         DERIVED at read time from the registry, so there is no WAL field and no
         replay meaning to decide for old records). S1–S6 (no agent added or
         changed in bin, argv, log format, credential mode, egress or env).
missed:  —

Item **21 fires for the first time in this log**, and it came off the
"never fired yet" list. Its shape is worth stating for the next walk: the WebUI
task sheet is an ACTION list, not a field view, so what a verb owes it is the
action — the field went to the row meta (item 20) directly above it.

Item **36 found a real gap and a pre-existing one beside it.** `exec_run` is a
GRANTABLE capability, so an agent can be given it — and no agent-facing text had
the verb at all. `supervising-workers` gained a section (with the table that
separates it from `session exec`, which is the confusion the whole feature
exists to resolve). The same list turned out to be missing `exec_resize` too,
from a change months earlier; both added, and the list now points at
`harness-cli caps` as the authority so the next omission is recoverable.

Item **31 fired twice with opposite answers, and both are right.** In `ls`, the
JSON, the WebUI row and the TUI `d` popup the count prints at ZERO, because
every task can be asked how many commands run in its tree and none is a real
answer — and it is deliberately NOT gated on a live session, unlike the observer
counts beside it, because a task that ended dirty keeps its tree and can still
be exec'd. In the TUI table row it appears only when non-zero, which is a column
ARITY constraint (the same one that already makes Obs itself width-conditional)
and not a value judgement — recorded here rather than left to look like the
elision this item keeps catching.

**What the walk did NOT catch, and what did.** Running the verb against the
dummy harness — whose runner is `--no-worktree` — refused EVERY exec with "no
worktree for task". `execRunDir` knew only the worktree shape while the runner
has two, and `gitSourceFor` in the same package has known both the whole time.
Nothing in 1–38 asks it: the items walk operator SURFACES, and this was a
resource-resolution shape on the runner. Item 24 is the nearest neighbour ("the
same operation, other path") one layer out from an option's paths. Not proposing
a number for one instance — but the general form is cheap to state and worth
counting a second instance against: **when a feature resolves a path the runner
already resolves elsewhere, read that sibling before writing a second
resolution.** The e2e was green throughout, because it runs against a runner
configured the canonical way.

### 2026-08-25 (pre-landing) — `exec --shell`, the runner's OS on the wire, and killing the tree

Three changes that turned out to be one, and none of them found by a walk: an
operator ran `sleep` through the ssh gateway against a WINDOWS runner, killed
it, and the process stayed.

done:    1 (`exec --shell` + both usage layers), 3 (TUI cmdline), 7 (WebUI
         `runCmd`), 8 (`shell` on the bridge), 10 (the option went onto the
         `exec` family on every command surface, not only the one that needed
         it — a pipe is what an operator reaches for and an argv cannot express
         one), 11 + 12 (`os=` on the `ls` runner row and in `--json`), 18 (TUI
         runner detail), 23 (the wasm snapshot's runner row), 24 (`--shell` has
         a written meaning on the run path and is REFUSED on `ls`/`kill`, where
         it would otherwise be a typed option doing nothing), 27 + 28a
         (`ExecRunOpts` is the funnel; counted the builds — `ExecRunRequest{` is
         constructed in exactly ONE place, `cli.ExecRun`), 31 (`unknown`, never
         blank, for a runner that predates the field: blank would read as "this
         row does not report the OS"), 32 (`cli.RunnerGOOSStr` is the one
         renderer, exported for the TUI and crossing the wasm bridge rather
         than mirrored in JS), 33 (`--shell` with a multi-element argv is
         refused at the CLIENT, before a round trip — a caller that built an
         argv AND asked for shell interpretation cannot have meant both), 35,
         36 (`n/a` — no agent-facing text describes the gateway or the shell
         choice; the `exec` section added earlier stands), 37
omitted: 4, 5 (no keybinding, no modal — `--shell` is a word on a line that
         already exists, and the WebUI's runner section has no detail sheet to
         extend)
         19 (the authority picker selects capability TARGETS; a runner's OS is
         not a selection criterion)
         38 (a live pane renders a SESSION's screen; a runner's platform is a
         row field and an exec touches no session)
n/a:     2 (no new grammar — `--shell` is a boolean and the argv quoting rule
         already has its one implementation),
         9, 26 (no spawn), 13 (whoami reports the caller's own authority), 14
         (`session ls` carries TASK rows; goos is a runner field), 15, 16, 17,
         20, 21, 22 (task surfaces — this is a runner field and a verb option),
         25, 28 (nothing persisted; goos is re-reported on every hello), 34,
         34a. S1–S6 (no agent added or changed).
missed:  **6 — twice, and the entry above originally recorded it as `n/a`.**
         The verdict was written from MEMORY of this list rather than from
         reading it, which is the decay the skill's own text warns about; the
         operator asked "checklist は見てますかね?" and re-reading it found both
         in minutes.
         (a) The WebUI task sheet's 「⌨ コマンド実行」 prompts for a COMMAND and
         then `tokenize`d the line into an argv sent verbatim — so `ls | wc -l`,
         the first thing anyone types into a one-line prompt, reached `ls` with
         a literal `|` as an argument. A one-line prompt labelled "command" IS
         the shell case by construction; nobody types an argv into one. It now
         sends the line with ShellLine and says so in its own label.
         (b) The Compose **host-pin dropdown** showed `host [status]` and not
         the OS. That dropdown is where an operator CHOOSES where to spawn, and
         this fleet is deliberately mixed (Windows and Linux runners on one
         server), so the platform a task lands on — its paths, its shell — was
         the one fact missing from the one control that decides it. Adding
         `os=` to the runner ROW and stopping there is what "6" is for.

**The walk found nothing. The operator did, and then the code did.** Worth
recording plainly, because three separate defects reached a live fleet through
walks that were clean:

1. The gateway hard-coded `sh -c` for every platform. No item asks "does this
   value depend on the far side's platform, and do we know it?" — items 1–10
   check that a surface ACCEPTS an option, 11–23 that a field is VISIBLE, and
   24 that an option means the same thing on each PATH. A hard-coded constant
   that is wrong on one OS is none of those.
2. Killing an exec killed one process. Also no item's question.
3. And the fix for (1) put a new bit in FRONT of an existing one in the same
   byte, which is a silent misreading on the old build rather than a decode
   failure. Caught by running the ssh path against the not-yet-restarted live
   server — not by the walk, and not by `wire-skew-check.sh` either, which was
   run only afterwards.

The general form of all three: **they are about the far side's platform and the
wire's layout, and this checklist is about surfaces.** `implementation-pitfalls`
Pitfall 10 owns the wire half and names the script; nothing owns "a constant
whose correctness depends on the peer's OS". Not proposing a number for one
instance — the second one can be counted against this note.

### 2026-08-28 (pre-landing) — `board retract`: the operator withdraws a message

Operator complaint, not a bug report: 「履歴はしばらく保持しときたいけど不都合だから
こっちで消したいって時に purge しかないの不便だな」. A new verb on an existing family
plus two new fields on an existing row, so both halves of the list fire.

done:    1 (`board retract <topic> --seq N` + `boardUsage()` + the top-level help
         line), 4 (`modalKeys.BoardRetractMsg` = `w`, dispatcher case, modal-key
         help line), 6 (⊘ per live message card + `.board-msg-retract`, incl. the
         ≤390px rule), 8 (`harness.boardRetract`, seq as a decimal STRING like
         `boardPurge` — board seq is past `Number.MAX_SAFE_INTEGER`), 10 (the
         `board` family: the verb exists on the CLI, the TUI modal and the WebUI
         panel — the three surfaces this family HAS), 15 (the `purge` catalog
         line now names both verbs it gates), 24 (`--seq` has a different meaning
         on each verb and the difference is written down: 0 means the whole topic
         on `purge` and is an ERROR on `retract`), 27 + 28a (counted:
         `BoardRetractRequest{` is constructed in exactly ONE place,
         `cli.BoardRetract`; every surface reaches the wire through it — the CLI
         wrapper, `DoBoardRetract`, the wasm bridge), 29 (`retracted #<seq>
         (still readable here)`; the CLI's JSON line names topic and seq), 30
         (TUI → `SetStatus` like its purge sibling; WebUI → `appendCmdOutput`),
         31, 32 (`cli.RetractedByLabel` is the one spelling; the bridge ships its
         RESULT rather than letting JS re-derive it from two fields), 33 (a
         missing or zero `--seq` errors and names `board read` for finding one;
         the bridge rejects seq 0 too), 35, 36, 37
omitted: 3, 7 — the TUI cmdline and the WebUI `runCmd` get no `board retract`,
         because neither parses a `board` verb at ALL (re-verified by grep, as
         the `board subscribers` entry did). Unlike the `session snapshot`
         standing omission there is no parser that COULD have taken it; retract
         is at parity with `topics`/`read`/`purge`/`subscribers` in being absent.
         Adding the family is a separate change.
n/a:     2 (no grammar — a topic string and a u64), 5, 9, 11–14, 16–23 (task
         surfaces; this is a board row, same reasoning as the `board
         subscribers` entry), 25 (nothing has to tell absent from zero: seq 0 is
         refused rather than defaulted, and the two new row fields are gated on
         the existing `retracted` bit), 26, 28 (the board is in-memory by design;
         no WAL), 34, 34a (a button beside its purge sibling, not a form field),
         38 (nothing renders a session screen). S1–S6 (no agent, bin, argv, log
         format, credential mode, egress or launch env change).
missed:  —

Item **31 decided the wire, not the rendering.** The base spec had refused a
`retracted_by` field on the grounds that it "would always repeat `from_task`" —
true while one path could withdraw a message. Adding a second path makes the
absent field an active lie: every withdrawn row would read as the author having
done it. So the reversal was recorded AS a reversal (spec §2 and Decision 4 now
point at the amendment) rather than the amendment quietly contradicting them.
The same item then decided the ZERO case twice: `by=` prints on every withdrawn
row including the author's (not elided as "the common case"), and a zero caller
id renders `purge_cap:operator` rather than 32 zeros or a blank — an operator
client holds capabilities directly and has no principal task, which is a real
state. Reading the id alone is wrong in both directions, so the enum and the id
are documented as one field.

Item **15 fired on a capability whose NAME did not change**, which is the shape
worth recording: no new bit, so nothing in the catalog was missing — but `purge`
now gates two verbs with different outcomes, and a description naming only the
destructive one understates what a grant permits. The `.bgn` comment on the bit
carries the same addition, plus the consequence the reuse creates: "may withdraw
but may not destroy" is not a grantable shape.

Item **10's answer differed from the `session snapshot` standing omission**, and
the distinction is worth keeping: there the TUI cmdline HAS a `session` parser
that skips three verbs; here neither command line has the family at all. One is
a gap inside a parser, the other is an absent parser. Both are `omitted`, but
only the first is a candidate for closing without designing a new surface.

**The trigger fired on time for once** — the walk was promised in the design and
run before landing — and it earned two of the numbers above: 15 (the catalog
line, which nothing else would have prompted since no capability was added) and
the 3/7 verdicts, which would otherwise have been silent.

### 2026-08-29 (pre-landing) — the exec LIST gets a view of its own on the TUI and the WebUI

Triggered by the operator asking whether `exec ls` is command-line-only. It was.
The count (`execs=N`) had reached every surface months ago; the LIST had not.

done:    4 (`Execs: "e"` in mainKeyMap AND its mainKeyBindings row — keys_test
         enforces the pair, so a key added to one alone fails the build),
         6 (the 「実行中の exec」 panel on the Connections tab, beside the
         port-forward list, each row with its own kill button — not a new
         control TYPE, deliberately: see 34a),
         8/23 (`execs` on the wasm snapshot, RAW `started_unix_ms` rather than a
         rendered age — the page redraws on every poll, so a formatted age
         would freeze while the row kept being drawn, a clock that looks live
         and is not; the TUI formats at snapshot time because its table holds
         strings and does NOT redraw),
         10 (this walk WAS the item: `exec` is the verb family that had the
         list-and-kill pair without the view its sibling `forward` has had all
         along),
         24 (`DoExecRunList` is now reached from two paths — the `exec ls`
         cmdline verb and the `e` modal, plus the refresh a kill triggers. The
         meaning is written down per path as `ToCmdresult`, copied from
         ForwardsSnapshotMsg, rather than inferred from whether the modal
         happens to be open),
         28a (two call sites, both audited: `grep -c 'DoExecRunList('` = 2),
         29 (the kill reports `killed exec N` and the refresh is SILENT — a
         listing after the report would be a second report nobody asked for),
         30 (TUI → cmdresult, WebUI → appendCmdOutput, neither to a status
         badge),
         31 (empty state prints `running execs (0)` AND `no running execs`
         rather than an absent panel; age prints `-` when started_unix_ms is 0
         rather than eliding the column),
         32 (added `cli.ExecRunOrigin` and routed the CLI table, the TUI modal
         and the wasm bridge through it — the origin was being built inline in
         `ExecRunInfoLines` and would have been re-built twice more by this
         change, which is exactly how the three surfaces come to disagree about
         what an origin is),
         34a (the WebUI row shares the forward row's DOM shape AND its CSS —
         the selectors are grouped (`.forward-row, .exec-row`) rather than
         copied, because a second copy is precisely how the 600px stacking rule
         ends up applying to only one of them; verified at 390px:
         flex-direction column, no horizontal overflow, kill button
         flex-start),
         35 (README: the exec section now says the count and the list answer
         different questions, and names `e` / the Connections panel),
         39 (NEW, and this walk is why it exists — see below)
omitted: 33 (`x` on an empty list is a silent no-op: BeginKillConfirm returns
         false and nothing is said. There is no target to name, and the footer
         one line below already reads `no running execs`. Recorded rather than
         defaulted),
         38 (neither live pane renders this: an exec is not a session — it has
         separate stdout/stderr streams and no PTY, so there is no screen for a
         pane to draw. Searched before recording, per that item's own lesson),
         36 (agent-facing texts describe `exec ls` as a COMMAND, which is still
         exactly true; the two new views are operator surfaces and no agent
         reaches them)
missed:  39 — and it is the reason the item now exists. The task-exec spec's own
         Surfaces table has said "TUI display | running execs listed **like
         forwards**" and "WebUI | a listing **beside the forwards one**" since
         `2026-08-25-task-exec-design.md` was written. Neither shipped. What
         shipped was the cmdline dump into a five-line viewport that
         `GotoBottom`s on every write, so a listing of more than four execs
         showed its tail and hid its own header — which is how the operator met
         it. Every 1–37 item was `n/a` for the change that omitted them,
         correctly: they all walk what a CHANGE must reach, and none of them
         asks whether the feature's own table was ever built. Four days.
         Note that 37 does NOT cover this. 37 keeps the spec from contradicting
         shipped behaviour by amending the SPEC; here the spec was right and the
         CODE was behind it, which 37 has no direction for.


### 2026-08-29 (pre-landing) — `ssh-gateway` becomes workspace state, and `workspace detach`

done:    3 (TUI cmdline: `detach` sub-verb and its `--stop`),
         5 (the save picker gains an ssh-gateway row on `s`, cycling
         keep / running now / none — the grid row's three states, because both
         are one workspace-level value and an enum-shaped choice belongs on a
         control rather than in a text field),
         10 (the `workspace` family: a verb added and a flag added to it, both
         parsed beside the family's existing ones),
         24 (`--stop` has ONE meaning and it is written down: detach clears the
         install either way, and --stop additionally stops the workspace's own
         forwards and its gateway — never a hand-started forward, never a
         session),
         29 (`workspace mine: detached — 0 forward(s) stopped; resumed sessions
         left running` names the target, the count and what was deliberately
         NOT touched),
         31 (the zero prints: "0 forward(s) stopped" is a measurement, and a
         detach that stopped nothing must not read as one that stopped
         something unspecified),
         32 (the config validates the address with the SAME shape check the
         file's other values follow — one grammar, one parser — but see the
         omission below for the half it cannot reach),
         33 (`--stop` on any verb but detach is refused, and `detach <name>` is
         refused: there is only ever one installed workspace, so a name would
         read as "detach that one instead of mine"),
         35 (README: the file example, the detach paragraph, and the reconcile
         sentence),
         37 (BOTH specs — the workspace design gets a fourth-round amendment,
         and the ssh-gateway design's `Workspace config | Intentionally
         omitted` row is struck through with the half of its reasoning that did
         not hold),
         39 (walked the workspace spec's own Surfaces table against the code
         before starting; that is what surfaced `harness-cli workspace` having
         no `apply` — and therefore no `detach` either — as a DECIDED row
         rather than an omission to repair)
omitted: 32, second half (the loopback / authorized-keys refusal is NOT
         validated in the config. `cli/workspace` compiles for js/wasm and
         `cli/sshgw` is //go:build !js, so importing the owning parser there
         would break the wasm build — caught by `make wasm-check`, which is the
         target that exists for it. What a config can check is that the address
         is well formed; the rest stays a runtime refusal in sshgw.Run, where
         the flags are also visible. Recorded because "one serializer" is
         satisfied only in part),
         6/20/21/23 (WebUI: a workspace is a client-local FILE and a browser has
         no file — the design's own Scope says so. Not a surface this can reach)


### 2026-08-29 — port-forward traffic counters + `forward tap`

done:    1, 2, 3, 4, 6, 7, 8, 10, 13, 15, 23, 24, 27, 28a, 29, 30, 31, 32, 33,
         34, 34a, 35, 36, 37, 39
omitted: 25 (`max_record_bytes = 0` is a real value — "the whole payload" — not
         an absent one, so presence needs no bit; stated in the schema comment)
         28 (counters are per REGISTRATION and die with it; a forward does not
         outlive its row, so there is nothing for the WAL to replay. Deliberate:
         persisting them would mean inventing a lifetime the object lacks)
         38 (the TUI grid pane and the WebUI session preview render a SESSION's
         screen; a forward has no screen. Asked properly rather than assumed —
         grepped both panes for what they draw before recording it)

Notes worth keeping:

- **36 fired as a real gap, for the second time in the same shape.** Its own row
  below records `exec_run` shipping grantable-to-an-agent with no agent-facing
  text naming the verb. `forward_tap` is grantable to an agent too, and the
  granular-names list in `supervising-workers/SKILL.md` would have shipped
  without it — the same list, the same omission, one feature later. The list now
  also says what the bit reaches and what it is NOT implied by, because "a name
  in a list" was what let the previous one hide.

- **31 fired on a whole row rather than one field.** Every counter prints at
  zero (`conns=0/0 to-target=0 from-target=0 taps=0`); `last` is the one that
  reads as a word, and it gates on EXISTENCE — no byte has ever crossed — not on
  the value being small. That is the item's own distinction, applied without
  having to be reminded of it this time.

- **34 answered by REMOVING the condition.** The traffic columns are
  unconditional and sit before the flex column, so the column set never varies
  and the swap invariant is untouched. A test now pins row length == column
  count, which is cheaper than the `applyColumns` dance the item describes and
  is available only because nothing here is width-conditional.

- **A guard OUTSIDE this checklist did the work three times.** The repo's own
  completeness tests — `TestPortForwardInfoMapsEveryField`,
  `TestEveryTaskControlKindIsClassified`,
  `TestEveryCapabilityDeclaresHowItsTargetIsResolved`,
  `TestGrantableCapsCoversEveryBitOfAll` — each went red on a half-done step and
  named exactly what was missing. Two of them found things this checklist does
  not ask about at all: that a new capability needs a target-resolution
  classification, and that its handler must pass the bit to `inScope` BY NAME.
  Worth noting because it is the counter-example to the log's premise: not every
  parity failure is a UI surface, and the cheapest guards here are executable.

### 2026-08-29 (2) — forwards.status / execs.status push

done:    10, 23, 29, 31, 32, 35, 37
omitted: 6, 7, 8 (the WebUI keeps its 5s poll: it is NOT stale — the snapshot
         already carries forwards — and the wasm bridge has no pubsub
         subscription machinery, so this would mean building a mechanism, not
         using one. The gap is responsiveness, not correctness)
         38 (neither live screen pane renders a registry listing)

Notes worth keeping:

- **The trigger for this walk was an operator question, not a diff.** "How does
  it feel in the TUI?" is what surfaced a fetch-once pane showing `0/0` while
  bytes crossed. No item on this list asks "does this stay fresh once it is on
  screen" — 11-23 ask whether a field is VISIBLE, and it was. Worth watching
  whether that becomes an item: the defect is invisible to a walk and obvious
  within ten seconds of using the thing.

- **32 fired on a PREDICATE rather than a serializer**, which is the shape the
  item keeps growing into. `publishConnEvent`'s comment already required "one
  predicate for the snapshot and the stream"; honouring it for two more topics
  meant extracting `execVisibleTo` from the listing, and reusing
  `forwardVisibleTo`, which the tap change had already extracted for its own
  gate. The second use is what proved the first extraction was in the right
  place.

- **The fix carried to the sibling in the same change** (execs), which is the
  `feedback_carry_invariants_across_surfaces` rule applied without waiting to be
  told. Execs had the same fetch-once staleness, milder only because their rows
  are discrete.

### 2026-09-06 (pre-landing) `43021f76` + `7a55f0f4` — wake counters on `conns --trsf`

Five counters from the trsf run loop reach the wire and become two derived
columns, `BLOCK%` and `WAIT`. A diagnostic field rather than a task field, so
11–23 are `n/a` for the same reason the `fe894b4` entry gives — they walk TASK
listings and this belongs to a CONNECTION.

done:    1 (the `conns` Notes and the `--trsf` / `--watch` help say what is now
         read; `go generate ./cli/verb` regenerated, and `TestGeneratedFileIsCurrent`
         caught that I had not), 24 (the two paths of `--trsf` — the server about
         its own connections and `--runner` about a runner's — must report
         identically, which is what 27 below is about), 27 + 28a + 32 (see
         below), 29, 30, 31 (`BLOCK% 0%` prints as `0%`; the `-` is for a missing
         previous reading, which is absence, not a zero — and a park count of
         zero makes `WAIT` undefined rather than zero, because a share of no
         parks has no subject), 34 (the header and the row format string are one
         edit; the column set is fixed, so the swap invariant is untouched), 37,
         39
omitted: 6 (the WebUI has no `--trsf` surface AT ALL — not a missing control but
         an absent view, the `board` shape rather than the `session snapshot`
         shape. The verb table already records it as "only the --trsf reading is
         CLI-only so far", and building the view is a separate feature)
         35 (grep: the README does not document `conns` at all — only
         `--keep-conns` on a different verb. A pre-existing gap this change
         neither creates nor widens)
         36 (grep: no `runner/agentskills/*/SKILL.md` mentions trsf; the two hits
         are repo-dev skills that live in `.claude/` only)
missed:  —

**27/28a/32 fired as ONE finding, and it is why this walk was worth running.**
`server/trsf_state.go` and `runner/trsf_state.go` each built `TrsfConnState` by
hand from the same `trsf.InternalState` — two hand-written copies of one
projection, and I was about to add five fields to it. The failure mode is the
worst kind for a diagnostic: a counter added to the server and missed on the
runner reads as ZEROS from a runner, which is indistinguishable from a runner
whose loop genuinely is idle. Collapsed onto `protocol.TrsfRowFrom`, with
`TestTrsfRowFromCarriesEveryCounter` (no field may come back zero from a
non-zero state) and `TestNoHandWrittenTrsfRowsRemain` (a grep guard, **verified
to catch a reintroduced literal** rather than assumed to).

**Two defects the walk did NOT catch, and no item asks about either.** Both were
found by pointing the finished instrument at a live transfer, and both made its
own numbers lie:

1. `BLOCK%` printed **135%** — a share of an interval, larger than the interval.
   The counters advance on the ANSWERER and the interval was being timed at the
   CLIENT, so the two differed by the change in round-trip time between
   readings.
2. A connection parked for a whole interval printed **0%**, i.e. "busy" — the
   opposite of the truth, because `blocked_ns` only accrued when a park ENDED.

The general form is worth naming and counting a second instance against: **a
DERIVED display value has a domain, and nothing on this list asks whether it can
leave it.** Item 31 is the nearest neighbour and is about whether a value is
shown; 32 is about whether one grammar has two spellings. Neither asks "can this
percentage exceed 100, and is the denominator measured by the same clock as the
numerator". Both defects were invisible to `make test` and to the walk, and both
were obvious within one screen of a running harness — the same shape as the
`forwards.status` entry's note about staleness.

### 2026-09-06 (2, pre-landing) `9700aeeb` — the send trigger's push reasons

Six more counters, on the row the walk above added. Same surfaces, same
verdicts, and worth an entry only for what it says about the FIRST walk.

done:    1 (the `conns` Notes now spell the send/<reason> labels), 24, 27 + 28a
         + 32 (`protocol.TrsfRowFrom` absorbed all six with no second
         projection — the guard added last walk did its job, and
         `TestTrsfRowFromCarriesEveryCounter` failed until every one was
         carried), 29, 30, 31, 34 (WAIT's pad already fits `send/other`, checked
         rather than assumed), 37 (the previous amendment is struck through, not
         quietly edited), 39
omitted: 6, 35, 36 — unchanged from the walk above, same reasons.
missed:  —

**The first walk shipped a counter whose MEANING was wrong, and nothing on this
list asks about meaning.** `wake_send` reached every surface correctly, was
projected once, printed its zero, and had a doc comment saying what it meant —
and what it meant was false, because it is attributed at a channel that ten
different events pass through. Items 24 and 32 are the nearest neighbours: 24
asks whether an option means the same thing on each PATH, 32 whether a grammar
has one spelling. Neither asks whether a MEASUREMENT measures what its name
says.

The general form, and the rule that came out of it: **attribute a counter where
the decision is made, never at the channel the event passes through.** In the
same change `armed_pacer` was counted inside `nextWakeDeadline`, where the
choice happens, and it was the one counter that meant the same thing on a clean
path and a lossy one. Not proposing a number for one instance — but this is the
third entry in this log recording a defect that is invisible to a surface walk
and obvious within one screen of a running system (the others: `forwards.status`
staleness, and the rate that animated while its subject was still).

### 2026-09-08 (pre-landing) — `reconnect` verb + grid-pane vertical scroll

Two small TUI additions from one operator ask: force the client↔server link to
re-dial (a dead UDP path otherwise hangs until its idle timeout), and shift a
grid cell's crop up so a full-screen app's TOP rows (htop's CPU meters over its
process list) can be pinned above the auto-followed bottom.

done:    1 (`reconnect` is a TUI-only ScreenAction verb in `table.go`, twin of
         `refresh`/`sync`; `go generate ./cli/verb` regenerated and the generated
         `TUIDispatch` then REQUIRED `tuiVerbs.Reconnect`, so a missing handler
         would not compile — the point of that shape), 10 + 30 (result to
         `a.cmdresult`, never the connection badge — the badge keeps flowing
         through `ConnectionMsg` as it does for a real drop), 35 (help via
         `tuiVerbHelp["reconnect"]`, which `TestEveryTuiVerbHasADescription` and
         `TestHelpDescribesEveryDeclaredVerb` enforce), 38 (the grid-pane scroll
         IS a `pane_streamer.go` change — a per-pane `viewOff` shifting `Render`'s
         content-anchored bottom up, clamped against the live content height in
         Render so a stored offset survives the pane growing/shrinking; the pane
         header marks a scrolled pane `↑N` so a parked pane is not read as stuck)
omitted: 4 (the grid's own keys — h/j/k/l, H/J/K/L — are hardcoded literals in
         `grid.go`'s switch, NOT `mainKeyMap`; shift+up/down/`0` join them there,
         and keys_test covers only main/modal keys, so there is no pair to add.
         `reconnect` is a cmdline verb, not a keybinding)
         6, 7 (WebUI): `reconnect` is declared TUI-only like every other screen
         verb — it acts on THIS client's link, not server state — so
         `pathsForSurface("webui")` never yields it and no `WEBUI_DISPATCH` case
         is owed. The WebUI WASM also runs PersistLoop and could grow its own
         reconnect, but that is a separate change. The grid-pane scroll's WebUI
         analogue is the session preview (item 38's other half), left for the
         same reason
         35 (README): its cmdline verb list already OMITS the sibling screen
         verbs `refresh`/`sync`/`trsf`/`diag` and says the TUI `help` is
         authoritative; adding `reconnect` alone would be inconsistent, and the
         `tuiVerbHelp` entry above is the authoritative description
missed:  —

**Verified live, not only in unit tests.** Stood up a dummy harness, ran
`harness-tui` (this worktree's build, via the script's own `make build`) inside a
dummy bash session pointed at the same server, and typed `reconnect`: the
cmdresult showed `reconnecting (attempt 1, next try in 0s)` and the log went
`persist: reconnecting … → persist: connected`, settling back to CONNECTED — the
peer close, the PersistLoop re-dial and the badge flow, end to end. The grid
scroll is unit-tested through a real `tea.KeyShiftUp` fed to `GridModel.Update`
(not only `Render`), so its key path is exercised too.

**A driving lesson — recorded first WRONG, then corrected, and the correction
is the lesson.** During the drive several keystroke sends "did nothing", and I
theorised in turn: input was unstable, then that separate send/snapshot
connections do not deliver while a single `--snapshot` send does. Both were
wrong. The sends that "failed" every carried `--settle-ms` WITHOUT `--snapshot`,
which `session send` REJECTS at parse time (`session send: --settle-ms needs
--snapshot`, exit 1) — so nothing was ever sent. I had piped stderr to
`/dev/null` and read the rejections as undelivered input. `c.SessionSend`
delivers UNCONDITIONALLY; `--snapshot` only adds a readback and gates the
snapshot-only flags (`--settle-ms`/`--rows`/`--cols`/`--style`/`--color`/…). The
real rules: a plain `session send <id> <keys>` delivers on its own; pass
`--settle-ms` only alongside `--snapshot`; and NEVER discard stderr while driving
— the one-line rejection was the answer the entire time. Proven without a server
(the guard fires pre-dial): `session send --settle-ms 3000 <id> x` errors, `session
send <id> x` gets past validation to the dial.

**Item 38's search, done the way its own recorded miss says to.** Before
recording the WebUI-preview half as omitted, checked what that surface actually
renders rather than assuming — a separate xterm.js renderer with no crop-window
concept, so a scroll offset there is a different mechanism, not a missing pixel.

**Addendum (same session): horizontal scroll, and a clamp-and-store UX fix on
both axes.** The operator corrected a wrong assumption I had stated aloud — that
a width-filling app like htop needs no horizontal scroll. It does: the grid
emulator is the SESSION's full width (the pane has no size authority), so a cell
shows only a left slice and even htop is cut on the right; horizontal truncation
is the norm, not the exception. Added `colOff` symmetric to `viewOff`
(shift+←/→, `0` now clears both). Surface verdicts identical to the vertical add
(item 38 done; grid keys item 4 n/a — grid-local literals; WebUI preview 38/6/7
omitted, same reason). The operator also caught a UX defect that applied to both
axes: the offset was a raw request that `Render` only clamped for DISPLAY, so
holding the key past the limit inflated the stored counter (and the `↑N`/`→M`
header) without bound and then needed an equal number of reverse presses to
undo. `Render` now clamps-and-STORES the offset back — it is the only place that
knows height/width/content — so the counter caps at the reachable max and one
reverse press moves immediately, and the header reads the offsets AFTER `Render`
so it shows the capped value. Pinned by `TestPaneStreamer_ScrollOffsetCapsAtRenderedMax`
and its horizontal twin.

## Standing tallies

Update when adding an entry.

| item | done | missed | note |
|---|---|---|---|
| 31 (don't hide a value for what it IS) | 20 | **3** | The first two were elisions the item's own text licensed, and the row-width exception was withdrawn for them. The third is a different shape and the most expensive: the re-grant dialog did not merely hide `exclude_self` and the visibility pair, it ERASED them on apply, because it rebuilt the scope from parts instead of carrying the whole. Not-shown and not-kept are one item's problem. The fourth extends the axis again: an empty `spans[]` could not say whether the measurement was TAKEN, so the object reports which style dimensions were collected. The fifth adds not-VALID: `live`'s counts are meaningless without the window they were taken over and without `anchored`, so all three ship together. Not-shown, not-kept, not-measured, not-valid. The thirteenth fired TWICE in one walk with opposite answers: `exec_count` prints at zero on every surface that has room, and appears only when non-zero in the TUI table row — because that one is a column ARITY constraint, not a judgement about the value. Both recorded, so the conditional one cannot later read as this item's failure shape. The twentieth is the first time the answer was to STAY silent: a per-candidate dial warning is suppressed on a one-entry `--server-cid`, because there the line duplicates the error PersistLoop already reports rather than withholding a measurement. Recorded in its entry precisely because it wears this item's failure shape. |
| 16 (TUI task table) | 3 | 1 | Missed once as a defensible `omitted`; the constraint was real, the conclusion was not. |
| 13 (whoami) | 0 | 1 | Also elided `scope=subtree` until `d437f6e`. Easy to forget because it is not a task listing.
| 34 (dynamic column sets) | 6 | 0 | New. Second firing was the popup: same class, different widget. Third was the cheapest kind: a cell's CONTENT grew (`Nx` beside the observer pair) while the column COUNT stayed put, so the swap invariant was untouched — the item's question answered by checking that `rebuild()` is still the only cell builder. Sixth is the first where the item decided WHETHER to ship a column rather than how: unconditional, the runners table's ID cell was 3 cells at 80 columns, so the item's machinery (conditional set + one cell builder + a pinned swap) was the price of the column existing at all. |
| 17 (TUI detail popup) | 5 | **1** | Missed the popup's own HEIGHT. The item asks whether a field is visible in the view, never whether the view fits the screen. Fifth firing is the one that shows why this popup is not interchangeable with a row: it REPLACES the view, so a field whose value is only meaningful joined to another listing has to be joined HERE — `assigned to:` printed a bare identity while `ls` could get away with pointing at the runner rows beside it. |
| 18a (TUI runner table) | 1 | **1** | Born as a MISS, like 39: the runner ROW was the one display surface with no cell, while the task row, the task detail and the runner detail all had one. A field can therefore read `done` on every number and still be absent from the table an operator looks at first. Its constraint is the opposite of 18's — that table is over-subscribed, so the answer is usually a width-conditional column, which pulls 34 in. |
| 33 (take effect or error) | 18 | **1** | First real firing: it turned "the server drops it silently" from acceptable into a bug worth an acknowledgement path. Third firing applied it to a flag-expansion collision rather than a wire value — the same axis one layer out. Fifth was two mutually-exclusive OUTPUT selectors (`--raw` vs `--json`), refused rather than ranked. The tenth is the first where the item caught a defect in the very edit that invoked it: a new flag added to the flag set and not to the stray-flag guard beside it. The twelfth is the first MISS: an ssh `exec` request was refused with the reason written to a stderr no refused-request client ever drains, so "errors" was satisfied while the operator saw nothing. "Errors" has to mean an error someone can READ, and the end-to-end test caught that, not the walk. |
| S1 (preset derivation) | 1 | 0 | First firing of S1–S6 at all. Caught a feature that passed a full 1–37 walk and was still unlaunchable: the gap was agent-launch config, which no UI grep reaches. |
| S5 (env and addressing contract) | 2 | 0 | New, and the second S-item to fire. Same lesson as S1 one axis over: the defect was invisible to every 1–37 item because it lived in the sandbox wrapper's `HARNESS_*` PREFIX forwarding, which no `cli/` / `tui/` / `cmd/` grep reaches. A new client-side env var is automatically an agent-side one, and the item's own wording predicted it: "a new `HARNESS_…` var rides along automatically". Second firing is the other half of the same contract — the FORMAT rather than the name. The wrapper peels `HARNESS_SERVER_CID` into ip/proto/port with shell substring ops, so widening that value's grammar anywhere would have skipped the carve-out fail-closed and cost the container its control plane silently. Reading the code S5 names is what turned "agents should still get one address" from a preference into a requirement with a guard test behind it. |
| 10 (other verb families) | 13 | 0 | First `omitted`: a new `session` verb that the TUI/WebUI command lines do not parse — consistent with the rest of the non-TTY trio, but recorded rather than assumed. Third firing was the useful one: walking the family surfaced an asymmetry that PREDATED the change (`send --snapshot` took `--style` but not `--color`), and the item's answer was to close it in the same walk rather than to match it. |
| 1–10 (input surfaces) | 6 walks | 0 | `n/a` for every field-only change. Do NOT prune: they fired fully for the caps split, which is exactly the change that needed them. Sixth walk added the `reconnect` verb (item 1), a TUI-only ScreenAction whose generated dispatch method the compiler then demanded. |
| 27 (shared funnel) | 8 | **1** | Same walk. Satisfied as written and still shipped the defect: it names the BUILDERS, and the loss was in the builders' callers. 28a is the missing half; if 27 misses again, split it rather than reword it. Eighth firing was 27, 28a and 32 arriving as ONE finding on a diagnostic row: two hand-written projections of `trsf.InternalState`, one per answerer, about to gain five fields. Worth noting that for a DIAGNOSTIC the miss is worse than for a display field — a counter present on one answerer and zero on the other is indistinguishable from a real zero. |
| 32 (one serializer, round-trip tested) | 17 | **2** | Both misses in one session, both the same wording defect: the item claimed round-trip tests that never existed, and "per RUNTIME" licensed the JS mirror that made the loss possible. `OverridesLabel` could not be pasted back; `scopeSpecFor`/`scopeSpecJS` each knew half the grammar. Reworded to one serializer, full stop. A third miss means the problem is not the wording. Fourth firing was PREVENTIVE and is the shape to aim for: it rejected the obvious two-scans implementation of `--json` before it existed, making the text report a projection of the structured form. Sixteenth collapsed three at once, and one of them is the cheapest case there is: two functions in `tui/` whose own comments said "mirrors cli.X but lives in the tui package", where `tui` already imports `cli`. No runtime boundary, no reason, only drift — worth grepping for that comment shape directly. |
| 28a (follow the value to the request build) | 14 | 0 | Second firing caught the CLI's non-detach --stream splicing NDJSON into a raw terminal BEFORE landing — the first pre-landing catch in this log. Sixth is the cheap-check form the item describes: `grep -rn 'ScreenSnapshot{'` returns exactly one site, so the count answered the question outright. Seventh split the walk in half by language: a Go type change enumerated five consumers as build errors, while the browser's two had to be grepped — the item is free on one side of the wasm bridge and unassisted on the other. |
| 34a (same KIND of control as its neighbours) | 5 | **2** | Missed by omission rather than by wrong shape: the control was right and was not carried to the sibling row in the same dialog. SECOND miss, same shape one level up: a value carried to the WebUI conn list and not to the topology — two VIEWS of the same data where a media query decides which one a viewer gets, so "added to the WebUI" was true and half the operators saw nothing. Two misses, both "carried, but not to the sibling". If it misses a third time the wording should lead with the sibling sweep rather than close on it. |
| 38 (live screen-rendering surfaces) | 7 | **1** | Born as an `omitted` (neither live pane draws a cursor). Second firing is the one that justifies the number: asking it revealed that both live panes ALREADY merged the Synth frames the native snapshot renderer was dropping, which turned a default-value argument into a three-surface asymmetry with two votes against one. Third was recorded as `omitted` and was a MISS: the reason given ("no verdict to print it beside") was false — the TUI grid pane already had a diagnostic overlay printing the same quantities cumulatively, and the operator named it within the hour. The lesson is about the search, not the item: it asks whether the live panes report this, and I searched for a place to print a VERDICT because that is what I had just built elsewhere. An `omitted` is only as good as the search behind it. Fourth firing applied that lesson deliberately: grepped `DiagLine` for what the pane ALREADY reports before recording the omission, and found stream quantities rather than task fields. Latest firing is the grid-pane vertical scroll itself — the pane IS the surface — with its WebUI-preview half recorded `omitted` only after checking that renderer has no crop window to offset. |
| 29 (result messages name the target and the change) | 11 | 0 | First row. Fired on a VERDICT rather than a mutation: `--detect` printing only a state would have been unarguable, so the report names the rule, its region and priority, and the text it read. Same item, one layer out from a caps/scope result line. Third firing went further out still — a MEASUREMENT printed beside a verdict, which needed `(no rule reads this yet)` to stop being read as part of it. |
| 36 (agent-facing skill texts) | 4 | 0 | First row. Fired as a real gap rather than mirror drift: `exec_run` is grantable to an AGENT and no agent-facing text had the verb, so a task could hold a capability it could not find. The same list was also missing `exec_resize` from months earlier — one omission hides the next, which is why the list now points at `harness-cli caps` as the authority. |
| 6 (WebUI controls) | 5 | **2** | Both misses in one walk, and both because the verdict was written from memory instead of from the list. A one-line prompt labelled "command" is a shell line, not an argv — `ls \| wc -l` reached `ls` with a literal pipe. And the host-pin dropdown, the control that decides WHICH platform a task lands on, was the one place the new `os=` was not added. The shape to remember: item 6 is not "did the WebUI get a form field", it is "does every control that ALREADY decides this now say so". |
| 39 (feature's own surface matrix vs. what shipped) | 5 | **2** | Born as a MISS, which is the only way this one could have been born: it exists because two rows of the task-exec spec's Surfaces table shipped unimplemented and no other item asks about the spec. Watch whether it fires again as `done` on a feature's LAST walk — if it only ever fires retroactively, the item is a post-mortem rather than a check, and belongs at the end of the walk with teeth (strike the row in the spec, or build it). **That question now has an answer: second firing, second post-mortem.** The identity spec's §7 row promised "the address comes from the join" and no join was built; the operator found it one day after landing. Two for two retroactive means the item as written does not fire during a walk — the walk reads the spec's table as a description of what exists. Treat it as a landing gate, not a checklist line: the row is not `done` until someone has opened the file it names. **Fifth firing is the first `done` during a walk** — six design rows checked against the code before landing, all six shipped — but it came with a caveat that weakens the answer: there was no spec table to open, because the design was agreed in a conversation. An in-chat agreement is not an artefact a later reader can re-open, which is what the row is actually about; the fix was to write those rows into a spec Amendment so the next walk has a table. |
| 15 (caps catalog) | 2 | 0 | First row, and it fired on a change that added NO capability: `purge` now gates two verbs with different outcomes (`board purge` destroys, `board retract` withdraws), so the catalog line understated the grant while being literally accurate. The item's question is not "was a bit added" but "does the description still name everything the bit reaches". |

**Never fired yet:** 26. (21 came off this list with the `exec` entry: the WebUI task sheet is an ACTION list, so a verb owes it the action while the field goes to the row meta above it.) Too few walks to call either dead — revisit after
another change that adds a spawn OPTION rather than a display field. (29, 30
and 24 came off this list with the `87c10a2` entry.) 25 fired again on the
workspace entry, in its cleanest form yet: `grid =` with an empty value is a
real selection and an omitted `grid` key is not, so presence needed its own bit
in a plain Go struct — the same question the wire asks, one layer up from it.

(8, 9, 22 and 25 came off this list with the `--scope-for` entry above; 27
came off it by MISSING, which is still a firing.)

(33 was on this list until `aa4a1dd`. Keeping the two halves consistent is
manual, so check the tallies against the entries when adding one — a log that
contradicts itself is worse than no log.)

### 2026-09-10 (pending) — `conns --trsf` reaches the TUI and the WebUI

The verb's own Notes had carried "only the --trsf reading is CLI-only so far"
since the reading was built, which is the rare case of a declared gap closing
on request rather than a defect being found.

done:    **1** (CmdlineSurfaces CLI → CLI|TUI|WebUI, WebUIDispatch{connsView,
         Local}, SurfaceNotes per surface, the stale note deleted),
         **2** (the walk's find: `--runner` / `--watch` without `--trsf` were
         answered by each surface — the CLI dropped them silently, the TUI and
         WebUI warned in their own handlers, which is three answers to one
         cross-flag question. Moved to `Requires` on the VerbSpec, so it is one
         refusal everywhere and both handler branches became unreachable),
         3, **4** (modalKeys.ConnsTrsf/ConnsReadRunner/ConnsReadServer + the
         `?` popup's modal line; no new MAIN key — `C` already opens it),
         **6** (`<details id="trsf-panel">` + two `<select>`), **7**, **8**
         (new bridge exports `trsfState` and `parseDurationMs`), **10**,
         **24** (each flag's meaning written per surface in SurfaceNotes:
         --watch loops a printer on the CLI and paces a view on the other two;
         -f is what those two already ARE), **29** (the reading names its
         answerer — `trsf (server)` or the cid — in the TUI header and the
         WebUI picker), **30** (TUI errors go to the modal's own header, not
         cmdresult: a full-screen overlay covers that pane), **31** (the whole
         point — absent `-` vs measured `0`, pinned in cli/trsf_render_test.go
         and dimmed rather than dropped in the WebUI), **32** (the derivation
         moved out of `cmd/harness-cli` into `cli.TrsfSampler`; the CLI's
         `delta`/`parkSummary`/`dominantPush`/`queueDelay`/`trsfJSON` deleted;
         JS does no arithmetic and `parseDurationMs` is exported rather than a
         JS duration parser), **34** (12 columns swapped for 6 on a keystroke —
         `swapColumnsAndRebuild` copied from RunnersModel, tested at 4 widths ×
         3 row counts), **34a** (target and interval are `<select>`s, and the
         target list is built on `toggle` as well as from the snapshot),
         **35** (README: a `conns` bullet, a "Reading a connection's transport
         state" section with the per-surface table, the TUI cmdline verb list,
         the WebUI tab list — **and the two hand-written verb lists in
         `tui/app.go`**, `cmdlinePlaceholder` and `cmdlineHelpLines`, which the
         E2E caught: the placeholder is the first thing an operator reads and
         it did not name the verb), **37** (an Amendment on the conn-visibility
         spec, whose Non-goal was routing readers to the TUI `trsf` command as
         the place to see cwnd), **39** (that Amendment's own surface table,
         each row built)
omitted: **33** for `--json` on the TUI and WebUI — declared `CmdlineSurfaces:
         CLI` with a SurfaceReason instead of implemented. Those two answer
         with a live view and have nothing downstream to pipe a dump into. It
         is a refusal, not a silent drop: `conns --json` typed there is
         rejected by the declaration, and cmd_test.mjs pins that.
         **36**: no agent-facing skill mentions conns or the reading (grepped),
         so nothing to mirror.

### 2026-09-11 (pre-landing) — `agent-runner --server-cid` takes an ordered candidate list

Operator ask, not a bug: a runner on a laptop should find the server whether the
machine is on the home LAN or out on the tailnet, so that the autostart slot
that comes up at login connects with nobody present. One flag's grammar widens
on ONE binary, which makes this the rare walk whose most useful verdicts are the
`omitted` ones.

done:    **2** (the cross-flag rule lives in `mainConfig.validate()` beside the
         existing `--server-cid` × `--listen` exclusion, not in a surface — a
         stray comma is refused there, argv-verified against the built binary),
         **24** (the option's meaning written down per path: dial mode walks the
         list, listen mode has NO candidates and the field is empty, and the
         agents a runner spawns get the single winner — all three in the flag
         help, the type comment and the spec amendment),
         **27 + 28a** (counted: `ServerCandidates:` is set at 23 sites, and the
         type change made the Go compiler enumerate every one of them as a build
         error — the free-28a-walk-on-the-Go-side shape the `board subscribers`
         entry recorded. The resolve itself is ONE function,
         `ResolveServerCandidate`, called from one site),
         **29** (the per-candidate line names the candidate AND its place —
         `candidate=… position=1/2` — and startup logs the whole order when
         there is more than one; a bare "dial failed" cannot say which
         addresses were tried),
         **31** (see the note below — this one needed a decision, not a check),
         **32** (`ServerCandidates.String()` renders back in the spelling
         `--server-cid` accepts and `TestCandidatesOfRoundTripsThroughText`
         pins CID → String → Resolve. It also DELETED one of the two copies of
         the objproto parse-option pair: `cmd/agent-runner/main.go` named
         `AllowRandomID|ResolveAddr` itself and now does not.
         `cli/cliopts.ResolveServerCID` still names it for harness-cli, whose
         tier logic differs — one copy removed, one left, recorded rather than
         claimed as collapsed),
         **33** (a stray comma errors at startup; an unresolvable candidate is
         logged with its text on every attempt rather than skipped),
         **35** (README: the architecture paragraph, the Quick start runner
         block, and the autostart section — which is the one an operator
         actually needs, since `register` freezes the command line),
         **37** (an Amendment on the persist-reconnect spec, whose §5.3/§5.4
         describe one dial against one address parsed at startup),
         **39** (first `done` firing in this log — see below),
         **S5**
omitted: **1** — and the walk is what made this explicit rather than assumed.
         `server-cid` IS a row in `cli/verb/table.go` (`agentCommonFlags`, "the
         one flag every agent verb carries"), and it stays SINGLE. The runner's
         flag is not that row: `agent-runner` has always built its own
         `flag.FlagSet` in `bindFlags`, so the two are different grammars behind
         one name. That asymmetry is deliberate — the operator who moved
         networks knows which one they are on, and a runner has to cross the
         change unattended — and it is now written in the flag help, the type
         comment and the amendment rather than left for a reader to infer.
         **11 / 18 / 18a** — the candidate LIST is on no display surface, and
         the reason is that the answer already is: a runner row's `cid=` names
         the address it actually connected on, which is the only part an
         operator can act on. Asked rather than reflexed, because "which
         candidate won" is exactly the kind of thing this list catches missing.
         **36** — no `runner/agentskills/*/SKILL.md` mentions `--server-cid` or
         `HARNESS_SERVER_CID` (grepped, zero hits), so there is nothing to
         mirror. Agents are unaffected by construction, which is S5's subject.
         **S6** — `.claude/commands/runner-up.md` IS updated (step 2 and a Notes
         bullet: the list is forwarded verbatim, and every entry's `-<digits>`
         suffix needs the `-*` rewrite, not just the first).
         `scripts/sandbox/README.md` and `probe.sh` gain nothing: the wrapper's
         parse is unchanged and still correct, and a "the runner may hold a
         list" line there would describe something the container never sees —
         the unmeasured claim S6 warns about.
n/a:     3–10 (a daemon's argv reaches no button, key, picker or dispatch; there
         is no result surface to render to), 12–17, 19–23 (nothing new is
         displayed on a task or runner row), 25, 26, 28 (no wire field, no WAL,
         no spawn option — the value never leaves the runner process), 30, 34,
         34a, 38. S1–S4 (no agent added or renamed, no bin, argv, log format,
         credential mode or egress change; `scripts/agent_presets.py` never
         mentions `--server-cid`, grepped).
missed:  —

**S5 is the item that shaped the change rather than checking it.** Its wording
says the wrapper "parses `HARNESS_SERVER_CID` into ip/proto/port to build the
harness-server carve-out; if the format changes and the parse fails, the
carve-out is skipped entirely (deliberately fail-closed)". Reading the code it
names (`scripts/sandbox/agent-in-podman.sh`, the `cid#*:` / `%-*` / `##*:`
substring peel) is what turned "agents should keep getting one address" from a
preference into a hard requirement: a comma list there yields a non-numeric
port, `server_port=""`, no carve-out, and a bridged `harness-cli` inside the
container that silently cannot reach the server. That is what
`TestSpawnedAgentGetsOneServerCIDNotTheCandidateList` exists for, and per
Pitfall 10 its negative control was run — with the injection removed the agent
receives the literal list, which is the failure the guard forbids. Verified live
too: a runner started from a real command line with a dead first candidate
handed its task `AGENT_SEES=[ws:127.0.0.1:45353-34604]`, the winner, no comma.

**Item 31 needed a decision, and it is recorded because it LOOKS like this
item's failure shape.** The per-candidate warn is silent on a one-entry list.
That is gating on a value, which is what the row keeps catching — but the value
being withheld is not a measurement: for a single candidate the line would
duplicate the error `PersistLoop` already reports through `OnState`, on every
reconnect, in every existing runner's log. Dedup, not elision. Written here so a
later reader counts it as a decision rather than as a fourth miss.

**Item 39 fires as `done` during a walk for the first time, and the datum is
weaker than the row wants.** The row asks whether it will ever fire as anything
but a post-mortem. It did here — I walked the design's rows against the code
before landing (runner-only flag / `cliopts` untouched / `scripts/` untouched /
sequential walk only / agents get one address / a guard test with a negative
control), and all six shipped. But there was no spec Surfaces table to open,
because this was a bounded in-chat design: what I walked was an agreement in a
conversation, which is exactly the artefact the row says cannot be re-opened
later. The Amendment now carries those rows, so the NEXT reader has a table.
Counting it `done` with that caveat rather than claiming the row's question is
settled.

**Two things the walk did not catch, both found by reading the code it touches.**
Neither is a surface question and neither belongs on this list, but they are the
two places this change could have gone wrong:

1. **Nothing closes an `objproto.Endpoint`** — no `Close` on the interface, and
   `AutoGarbageCollect` / `AutoKeyUpdate` tick forever. `PersistLoop` already
   leaks one per reconnect; building one per CANDIDATE would have multiplied
   that by the list length on a runner that reconnects all day.

   **First answered wrong, and the correction is the entry worth reading.** I
   memoised per TRANSPORT inside one `Connect` call and wrote off the remaining
   case — a list spanning ws and udp, where the losing leg's endpoint is left
   unserviced — as theoretical, on the sentence "混在リストを書く理由は今のところ
   無い". The operator answered 「dual stackとかあるのに...?」. That is not a corner:
   `harness-server` serves ws+udp together, the README documents it, and
   **`runner/listen.go:326` already builds a single
   `transport.UDPWebsocketDualStackEndpoint` for exactly this job — one runner
   process, two transports — in the same package as the file I was editing.**
   Replaced with one endpoint whose legs are decided from the list's text
   (`ServerCandidates.Schemes`, no DNS needed to read a transport prefix).

   **No item on this list asks the question that would have caught it**, and the
   one that does is `implementation-pitfalls` Pitfall 3 ("sibling-code grep
   skipped, wrong pattern copied") — which I read IN FULL at the start of this
   task, ten minutes before writing the map. Reading the pitfall is not the same
   as running its check: it says grep how adjacent code in the same layer solves
   the same job, and the layer here was the package I had open. The cheap
   falsifier I skipped is one grep for the constructor I was about to
   hand-roll around (`grep -rn UDPWebsocketDualStack`), which returns the
   sibling and the server. Worth counting against Pitfall 3 rather than
   proposing a new number here.
2. **A per-candidate context deadline would have killed the session, not the
   dial** — `peer.Dial` hands its ctx to the CONNECTION. That trap is already
   written down in `cli/dataplane_dial.go`, where it was hit and cost a
   ten-second death on every transfer. No deadline was added: objproto's own
   `DoECDHHandshake` bounds the handshake at 10s, which is what makes the walk
   terminate.

---

## 2026-09-17 — udp forwarding: `protocol` and `route` on port forwards

Walked 1–39 for a change adding two axes to `PortForwardInfo` /
`RegisterPortForwardRequest` (`protocol` tcp/udp, `route`) plus four datagram
counters. S1–S6 `n/a`: no agent added, renamed, or relaunched differently.

**done:** 5 (TUI forwards modal: the spec cell via the shared renderer, plus a
new `udp` column), 19, 20, 22, 23, 24, 27, 28a, 29, 31, 32, 33, 34, 35, 37, 39.
Plus the two non-numbered listing surfaces `forward ls` / `forward ls --json`,
which items 11–12 name for TASKS and have no forward equivalent on this list.

**omitted:**

- **1 / 33 — `--route` is not a flag.** splice is the only implemented route, so
  every non-default value of the flag would error. The axis is on the wire, in
  `RegisterPortForward`, and refused server-side with `route_unavailable`; only
  the flag is deferred until a second route works. Recorded in the spec's
  matrix as an `omitted` row rather than left as an unstated gap.
- **6 / 34a — no WebUI control.** Starting a forward is CLI+TUI only
  (`forward`'s `CmdlineSurfaces: CLI` plus two TUI modals). The WebUI's forward
  surface is the LISTING, covered at 20/22/23.
- **25 — no presence bit.** Neither axis has a "not given" that differs from its
  zero value: zero is `tcp`/`splice`, which is exactly the pre-change behaviour,
  so an older peer's zeros decode as what it actually meant.

**Two findings the walk produced that nothing else would have:**

1. **Item 39 caught a serving path the spec's matrix did not name.** The matrix
   row said "TUI input — `tui/portforward.go`", which was true for `-L` and
   incomplete for `-R`: `DoStartRemoteForward` called
   `ServeRemoteForwardControl` directly. That is only the tcp half — a udp `-R`
   also needs its dialer registry live — so a udp `-R` started from the TUI
   bound a listener on the runner and carried nothing. Silent: the forward
   listed fine.
   Fixed by collapsing the obligation into `(*Client).ServeRemoteForward` and
   adding a grep guard, then **verifying the guard by reintroducing the exact
   violation** and watching it fail. Worth noting the shape: the CLI path was
   written first and correctly, and the TUI path was a second call site of the
   *narrower* function — which the compiler cannot distinguish from the right
   one.
2. **Item 34 was satisfied by NOT varying the column set.** The forwards table
   needed the datagram numbers, and the tempting shape — a column present only
   for udp rows — is the `SetRows`/`SetColumns` swap hazard this item exists
   for. Shipped as an always-present column that is EMPTY on tcp rows, which is
   item 31's permitted existence gate (a tcp forward has no max datagram size)
   rather than a forbidden value gate.

**Item 31 was the design's spine rather than a checkbox.** The whole datagram
accounting turns on emitting `oversize=0` on a udp row and nothing at all on a
tcp one, and both directions are pinned by tests in
`cli/forward_protocol_render_test.go`.

### 2026-09-18 (pre-landing) — `Flag.Help` is printed by `<verb> -h`

Walked 1–39 for a change that adds no flag and no field: it RENDERS a part of
the declaration that already existed and reached no operator. S1–S6 `n/a` — no
agent added, renamed, or launched differently.

**done:** 1 (the rendering is one function over the existing declaration, plus
`table.go`/`spawn.go` edits folding two dozen flag-leading `Notes` back into the
`Help` beside the flag), 7 (`runVerbCommand` is now a wrapper around
`runVerbCommandDispatch`; the startup assertion and `page.runVerbCommand` both
still resolve to the same name), 8, 10, 24, 29, 30, 31, 32, 36 (checked, no edit
needed), 37, 39.

**omitted:**

- **35 — README says nothing about per-verb help.** `grep -- '--help' README.md`
  is empty, so there is no claim to correct. The TUI cmdline verb list it
  carries is about which verbs exist, which did not change.
- **36 — the agent-facing skill is left alone.** Its two `--help` sentences
  (`harness-cli/SKILL.md` :422, :429) stay true. Telling agents that `-h` now
  lists every flag would be useful and is a separate, three-mirror edit.
- **WebUI wrap.** The CLI wraps to its terminal and the TUI to its result panel;
  the browser is handed width 0. `#cmd-output` is a `<pre>` with
  `overflow:auto`, so it scrolls a long line rather than folding it — the same
  treatment `help` and every wide listing already get there. Making it wrap
  would need a character-width measurement in JS, and changing the pane to
  `pre-wrap` would fold the tabular output that shares it.

**What the walk produced that the diff would not have:**

1. **Item 8 was the whole WebUI half.** Sixteen cases parse through
   `harness.parseCommand`, and `git` does NOT — it has its own bridge function
   because its `Build` interprets its positionals. Wiring only `parseCommand`
   would have left `git diff -h` painting the answer as a red error, with every
   other verb fixed. Two tests, one per bridge function.
2. **Item 30 WAS the defect on two of the three surfaces.** `-h` is answered by
   `VerbSpec.Parse`, which all three share, so the TEXT was never the problem:
   the TUI rendered it through `ErrorStyle` behind an `error: ` prefix and the
   WebUI threw it as an `Error`. The operator who asked what a flag does was
   told they had made a mistake.

**missed: 24 — and the walk that was skipped is the mechanism.** The follow-up
commit twenty-five minutes later (`1a539a68`, "print a flag's default when it is
not a sentinel") added `(default X)` to that same block and ran NO walk — it is
absent from this log. It reads as a continuation of the change above, so the
trigger did not feel like it fired again; what it actually did was put a new
operator-visible statement on three surfaces.

Item 24 is the one that would have asked. `Flag.Resolve` (D7) reaches the
declared `Default` only after env and the workspace config answer empty, so the
printed note is the ladder's BOTTOM tier — "same option, other path", where the
path is the environment the process runs in. `prune-local --repo` is the only
flag with both a non-zero `Default` and tiers above it, and it printed
`(default ".")` while `HARNESS_REPO_PATH`, set in every runner-spawned task,
decided which repo that verb removes worktrees from. Item 24 reads `done` above
because it was asked of `Flag.Help`, which has no per-path semantics; nobody
re-asked it of `Flag.Default`, which does.

Two things this says about the list rather than about the diff:

- **A continuation commit is a new walk.** "Same surface, one commit later" is
  where the trigger fails in practice, and this is the second time the log has
  recorded a skip of that shape. The cheap version is to re-read only the items
  the first walk marked `done` for a DIFFERENT field, and ask them of the new
  one.
- **Item 24's wording says "multi-path verb", which reads as sub-verbs.** A
  resolution ladder is a per-path axis too, and nothing in the item's text
  reaches it. Fixed by naming the ladder in item 24 rather than by adding a
  number: it is the same question.

## 2026-09-18 — agentboard reply-chain view (`board thread` / `agent thread`)

Walked 1–39 for a new operator action with two capability faces, a shared
assembly (`cli.BuildThreads` / `SelectThreads` / `CollectThreadsWith`) and a
view on all three surfaces. S1–S6 `n/a`: no agent added, renamed or relaunched
differently.

**done:** 1, 4, 6, 10, 23, 24, 29, 31, 32, 33, 35, 36, 37, 39.

- **1** — two rows in `cli/verb/table.go` (`board thread`, `agent thread`),
  five flags each, no hand-written FlagSet anywhere.
- **4** — `BoardChains: "c"` + its `mainKeyBindings` row; dispatched in
  `tui/overlays.go` from the topics list and for refresh inside the view.
- **6** — the `Topics | Chains` toggle in `webui/index.html` + `main.js`.
- **10** — result rendering is shared here, against this item's default. The
  "result" IS the rows, and three formatters would be three trees; what stays
  per surface is placement, not format. The TUI draws `cli.RenderThreads` into
  a viewport and the browser draws rows Go ordered.
- **23** — `boardThread` on the bridge carries the label AND the raw value for
  every seq: decimal strings, per D6.
- **24** — `--raw` now exists on three paths (`board read`, `board thread`,
  `agent thread`) and means the same on each: exact bytes. `--headers-only` and
  `--json` likewise. Written into the spec's destination table rather than
  implied.
- **29 / 31** — every row names its target (`#seq topic= from=`), and `size=0`
  prints because Amendment C made the field always-populated; a zero is a
  zero-byte publish, not an unset field. ORPHAN is marked, never hidden.
- **32** — one serializer per grammar, and the browser does not own a copy:
  `TreePrefix` renders the gutter, `RenderThreads` the rows, and
  `cli.ThreadWindowOperator` crosses the bridge so the WebUI cannot word the
  window statement differently from the CLI.
- **33** — a `--seq` outside the visible set is an error naming the seq, not an
  empty result; `--task` matching nothing returns empty, never the unfiltered
  board (a real defect found and fixed on both faces during implementation).
- **35** — README: a "Reading a conversation, not a topic" section, and the
  `agent {…}` summary list, which had been missing `read`/`retained`/`retract`/
  `purge` as well.
- **36** — `agent thread` section in the embedded skill + both mirrors.
- **37** — spec Amendments A–D.
- **39** — **this is the item that fired.** Two rows of the feature's own matrix
  had gone stale against what shipped: the WebUI row still said "a tab beside
  Board" when the operator had asked for a toggle inside it, and the verb
  declaration still carried `NoModalSurface: "…the TUI chain view and WebUI tab
  do not exist yet"` after both had landed. Nothing in 1–38 asks either
  question. Both fixed; `ModalSurfaces` now names `tui/board.go:BoardModal` and
  `webui/index.html#board-chains-view`, which `TestModalSurfaceEntryPointsExist`
  verifies exist.

**omitted:**

- **7 — no `WEBUI_DISPATCH` entry.** The whole `board` family is
  `CmdlineSurfaces: CLI`; neither the TUI nor the WebUI has a `board` verb to
  type. The chain view is reached by its toggle, so there is no path for the
  startup assertion to check. Matches `board read` / `board retract`.
- **34a — no decomposed control.** The WebUI view takes no options: it shows
  every chain. `--seq` / `--task` are selectors for a command line, and this
  item's rule (build a form field from the controls its siblings use) has
  nothing to apply to until the view grows filters.
- **38 — the live screen panes do not render this.** `tui/pane_streamer.go` and
  the WebUI session preview draw a session's SCREEN; a chain is board state, not
  a screen. Asked and answered rather than skipped, per the item's own note.

Everything unlisted was `n/a`: the change adds no task or runner field (11–18a,
19–22), no request field or spawn option (25–28a), and no table whose column set
varies (34).

**Worth recording about the walk itself:** item 39 is the only reason the two
stale statements were found, and both had been written by the same author who
then built the thing they described. The spec row and the declaration were
consistent with each OTHER the whole time — they were written together and
never re-read against the code. A walk that had stopped at 38 would have
reported full parity.

## 2026-09-18 — conversation grouping on the chain view (continuation walk)

Same surfaces as the entry above, one increment later: the chain view now
groups chains into conversations and prints a section header per conversation.
**Walked as a NEW walk rather than as a continuation of the one above**, which
is what that entry's own closing note says to do. S1–S6 `n/a`.

**done:** 10, 23, 31, 32, 37, 39.

- **10** — result rendering stays shared and now carries one more shared piece:
  `cli.ConversationHeader`. The browser receives the rendered header and picks
  it by key; it composes nothing.
- **23 / 32** — the wasm row gains `conversation`, and the headers cross as a
  `conversations` list rather than being assembled in JS. Same rule as
  `cli.ShownTo`: the RESULT crosses, not the inputs.
- **31** — a conversation of one message still gets a header. The section is
  gated on existing, not on being interesting.
- **37** — the design spec gained a Risks entry for something the live run
  surfaced: a one-shot task is a new identity per message, so a "supervisor"
  that sends each instruction from a fresh task splits into several
  conversations. Recorded rather than fixed; a stable identity above the task
  id would be a wire concept, and inventing one to tidy a view is the wrong
  order.
- **39** — the new spec's own Surfaces table, walked row by row against the
  code. The TUI row claims it inherits the sections "because it draws
  RenderThreads". That claim had no test, and writing one **failed**: the TUI
  test built `ThreadRow` values by hand, a shape production never produces
  because every row reaches `ApplyChains` through `SelectThreads`, which is what
  stamps the key. The renderer was right; the test was feeding it something
  real code cannot. Fixed by running the test's fixture through the real
  pipeline.

**omitted:**

- **1 / 6 / 34a — no option, no control.** Grouping is the view, not a mode:
  there is no flag to turn it off and no form field anywhere. If one is ever
  wanted it is a new declaration row, which is item 1's job then rather than
  now.
- **11–22 — no task or runner field.** Unchanged from the previous walk.

**The lesson this one paid for:** "surface X inherits it from the shared
renderer" is a claim about a code path, and a passing test suite does not check
it — the assertion has to exist. Writing it cost one line and immediately found
that the test around it was fictional.

## 2026-09-22 — thread-scoped retract / purge on the agentboard

Two new destructive verbs (`board retract-thread` / `board purge-thread`), a
third selector (`--conversation`) on the read verb, a TUI chain view rebuilt as
list → detail, and two WebUI buttons. S1–S6 `n/a` — no agent touched.

**done:** 1, 2, 3, 4, 6, 8, 10, 15, 24, 27, 28a, 29, 30, 31, 32, 33, 34a, 35,
36, 37, 39.

- **1** — two `VerbSpec` rows plus `--conversation` on `board thread`. Adding
  the option was one declaration, not three edits, and the generated
  `BoardAction` picked the field up from `Field:` alone.
- **1 (the item's own machinery bit back, usefully)** — declaring a verb with
  **no positional and a real `AtLeastOne`** broke `TestUsageNamesItsVerb`,
  whose bare-form check reads "no positionals ⇒ requires nothing". **No verb
  had ever been in that position**: the four verbs carrying a rule all have
  positionals, and the one Args-less candidate (`caps set-defaults`) records in
  its own comment that it deliberately has no rule. The fix was NOT to render
  the rule in the synopsis — `TestUsagePositionalsParse` requires every
  non-Required flag to be bracketed, and its comment already states the
  decision, *"those are rules the synopsis does not render"* — but to satisfy
  the rules the way the sibling test already does.
- **15** — the one display item that fired. `CapDescription` enumerates the
  verbs the `purge` bit authorizes, so two more forms means the sentence
  understated what granting it hands over. 11–14 and 16–23 are `n/a` (no task
  or runner field), and **only walking 1–39 mechanically found 15** — a
  feature-shaped reading of "does this change a display surface?" answers no.
- **15 (the item's PATH is stale)** — it says `cli/caps.go`, which does not
  exist. `CapDescription` / `WriteCaps` live in `cli/verb/caps.go`, with thin
  forwarders in `cli/grammar.go`. Cost one failed edit. **Fixed in the
  checklist text in the same commit**, along with the reason the item is easy
  to skip: `CapDescription` enumerates the verbs a bit authorizes, so a new
  verb gated on an EXISTING capability fires item 15 even when no field, row or
  dialog changes anywhere.
- **24** — `--conversation` is reachable from three verbs and means the same on
  all three by construction (one `SelectThreads` call). What needed writing
  down is the OTHER flag: `--seq` also means the same everywhere, but on a read
  a narrower selection is a smaller view, while on a destroy it is a
  half-cleared thread. Both help strings say so.
- **27 / 28a** — one fan-out helper (`cli.FanoutThread`) reached by the CLI
  verbs, the TUI action and the wasm bridge. Pinned by
  `TestThreadDestructionCallSitesArePinned`, which fails when a new file calls
  the per-seq client methods. Its first version matched on the bare method name
  and swept in the generated verb dispatch and the wire response accessors —
  an expected set full of unrelated files, which is how a guard trains its
  readers to skip it. Matching the call SHAPE (`…, topic, seq)`) cut it to four.
- **31** — the item this feature's reporting turns on. The summary prints every
  category with its count, zeros included, and the category set comes from the
  **op** rather than from the outcomes seen: a set derived from the rows drops
  `retracted 0` on a run where every message was already withdrawn, which is
  exactly the run where a reader needs to see that nothing new was.
- **32** — the conversation key is produced in Go and handed to the browser,
  which passes back the string it was given. No JS-side `conversationKey`, for
  the `scopeSpecJS` reason.
- **34a** — the WebUI control is an action button among action buttons, and
  the operator never types a conversation key in the browser.
- **39** — the spec's Surfaces table, walked row by row. Every row built. The
  one row a build cannot demonstrate is **Export modal: unchanged**, so it was
  checked by diff instead: of its ten references in `main.js`, the change
  touches zero.

**omitted:**

- **34 — no varying column set, stated as a decision rather than assumed.** The
  TUI chain list renders as text lines, not a `table.Model`. If a later change
  reaches for one, this item fires and the `applyColumns` shape applies.
- **4 — the key pair is not under `keys_test`'s rule.** The board modal's keys
  are dispatched inside `tui/board.go`, not `mainKeyMap`, so the map/binding
  pairing test does not reach them. Covered instead by a footer assertion in
  `tui/board_test.go`, which is what makes the two keys discoverable at all.
- **6 / js-test — the WebUI button has no unit test.** `node --test` only
  reaches what lives outside the page's IIFE, and this is a DOM function;
  `preview_test.mjs` says as much in its own header. Verified in a browser
  instead rather than hoisting a DOM function out for testability.

**The lesson this one paid for:** *a test that fails on a new declaration is
worth reading twice before it is "fixed".* The first reading — "the synopsis
omits `AtLeastOne`, so let it render it" — would have broken a second invariant
and reversed a decision already written down in the neighbouring test's
comment. The item that actually needed changing was the one whose CONDITION had
silently become a proxy: "declares no positional" had been standing in for
"requires nothing" since before any verb could make the two differ.

## 2026-09-28 — await-idle watchers get an id, a list and a kill

Two new sub-verbs (`session await-idle ls` / `kill`) on a verb that already
existed, a watcher id on every arm, a `cancelled` status, a TUI modal (`I`) and
a WebUI panel. Walked 1–39 before implementation (the spec carries the walk)
and item 39 after a live run on all three UIs. S1–S6 `n/a`.

**done:** 1, 4, 6, 7, 8, 10, 24, 25, 27, 28a, 29, 30, 31, 32, 33, 34a, 35, 36,
37, 39.

- **1** — two rows, and the first depth-2 verb-and-parent in the table
  (`session await-idle <task>` beside `session await-idle ls`). Routing it was
  untested ground; `ParseCLICommand` / `ParseTUICommand` already match
  longest-first, and a test now pins the four spellings on both grammars.
- **1 (the table's invariants shaped the commits)** —
  `TestEveryVerbHasASurfaceVerdict` requires a verb's modal surfaces to exist
  the moment the verb is declared, and `TestModalSurfaceEntryPointsExist`
  checks the files. So the verb rows, the TUI modal and the WebUI panel landed
  as ONE commit instead of the plan's three. Declaring the verb with a false
  `NoModalSurface` to keep the commits small was the other way out; the
  invariant is the reason not to.
- **7 (the item's text was stale)** — it named a `WEBUI_DISPATCH` map and a
  startup assertion in `main.js`. Neither exists: dispatch is declared as
  `WebUIDispatch` on the row and `TestEveryWebUIVerbDeclaresDispatch` enforces
  it. Fixed in the checklist text in the same commit, as item 15's stale path
  was on 2026-09-22.
- **25** — `watcher_id` 0 means "none" with no presence bit, because the
  registry counts from 1 (the exec registry's line).
- **28a** — `AwaitIdleListRequest` / `AwaitIdleKillRequest` are built in the
  two client methods only; TUI and wasm go through the `*With` forms.
- **31** — `no armed watchers` on every surface when empty.
- **32** — the snake_case status renderer existed TWICE (CLI and wasm) and the
  copies already disagreed on an unknown value. Collapsed onto
  `cli.AwaitIdleStatusString`; the new `cancelled` reached one function.
- **36** — `supervising-workers` said "an armed watcher cannot be disarmed".
  True when written, false now; replaced with the kill procedure.
- **39** — every Surfaces row driven live against a dummy harness: CLI arm
  prints `watcher_id`, `ls`/`--json`, kill, stale kill exits 1, a killed
  blocking arm prints `cancelled` and exits 4, SIGINT on a blocking arm drops
  its watcher (listed while blocked, gone after — the positive control), a
  killed board watcher publishes nothing after the session idles; TUI `W`
  result names the watcher, `I` modal, `x`/`y`, cmdline `ls`/`kill`; WebUI
  panel at desktop and 390px (no page overflow), kill via the confirm dialog,
  command input arm/`ls`/`kill`.

**omitted:**

- **34** — fixed column set in the TUI modal, stated as a decision.
- **15** — no capability gates either verb, so `CapDescription` names nothing
  new; `notify`'s line is unchanged because arming with `--notify` is.

**What the walk did not produce and the code reading did:** the
scope-completeness table (`kindTargetClass`) asked "does this kind name a
task?" of the two new kinds, and answering it honestly added a conjunct to the
authorization — an agent's own watcher on a task its scope no longer covers is
now hidden, like every other surface hides that task. Recorded in the spec as
a claude decision not yet seen by the operator. And
`TestAgentRetractIsStillTheLastKind` (renamed `…AwaitIdleKill…`) did its job:
appending two kinds would otherwise have left both completeness loops stopping
short of them.

**The Standing tallies table above is stale** — it was not updated by the
2026-09-17, 09-18 (×2) or 09-22 entries (row 39 still reads 5 `done`), so it is
not bumped here either: a partial update would make it look reconciled. It
needs one pass against the entries, not another increment.

## 2026-09-28 — wss: TLS on the WebSocket underlay

`harness-server --tls-cert/--tls-key`, `cli.ClientTLSConfig()` at the native
dial sites, and objtrsf choosing ws/wss per connection from the CID transport.
Two daemon flags and a CID grammar that already existed, so most of 1–23 have
no surface to reach. S1–S6 walked because the trigger names "the server's
addressing".

**done:** 2, 24, 28a, 33, 35, 36, 39, S5.

- **2** — the flag rules live in one function, `loadListenTLS`, not in a
  surface. It is exercised through the built binary as well as through unit
  tests: its tests call the function, which is one layer below argv
  (Pitfall 13).
- **24** — the option's meaning is written down per leg: TLS covers the WS/WebUI
  listener, a UDP-only server refuses the flags, and in dualstack the UDP leg is
  untouched. The server's OWN WS leg still dials listen-mode runners over `ws:`.
  That is the path the per-connection scheme exists to keep working.
- **28a** — counted: `WebSocketConfig{` has exactly 8 non-test sites, the
  spec's table. `TLS:` is set at the 3 native dial sites; the other 5 are
  unchanged by design.
- **33** — one flag without the other, TLS flags with no `--listen`, and a `wss:`
  dial without a TLS config all ERROR. The last is the one that mattered:
  before this change it went out in plaintext, and its HandshakeAck then came
  back labelled `ws` and matched nothing. An objtrsf test pins "zero requests
  reached the server".
- **35** — README: the transport paragraph, the ConnectionID forms (plus the
  sentence that ws and wss never fall back to each other), the Quick start, and
  the WebUI URL.
- **36** — the `dummy-harness` skill gains `--tls`. No agent-facing skill lists
  CID transports; grepped `*.md`, the Go help strings,
  `scripts/sandbox/README.md` and `probe.sh`.
- **39** — the spec's §3 site table, row by row. The wasm row ("none; the
  browser does TLS") is the one a unit test cannot show, and it was shown live:
  over https the page connected with `cid=wss:127.0.0.1:…` in its console, and
  `isSecureContext` was true.
- **S5** — the podman wrapper maps every transport but `udp` to tcp
  (`agent-in-podman.sh`), and `probe.sh` peels `HARNESS_SERVER_CID` with the
  same transport-agnostic substring ops, so `wss:` keeps the carve-out. The
  agent-side half was checked live: a `bash`-profile task was handed
  `wss:127.0.0.1:…`, and its own `harness-cli ls` succeeded.

**omitted:** 1 — `harness-server` builds its flags with the stdlib `flag`
package, not a `cli/verb` row, the same as every other daemon flag. `--server-cid`
already accepted `wss`, so no grammar changed.

**What the walk did not catch and the live run nearly produced:** a wrong
defect report. The https WebUI "showed no tasks", but that was a probe error:
`innerText` skips hidden nodes, and the list defaults to Active. A plaintext
control instance, set up the same way, read the same, and that is what kept the
report from being filed. When a live check on the changed path looks wrong,
run the unchanged path through the same probe before attributing the result.

## 2026-09-30 (pre-landing) — a resumed stream session replays the agent's transcript

The adapter reads claude's session transcript on `--resume-conversation` and
emits it as `replay`-marked events before the live ones. Two additions to the
neutral vocabulary (`user_text`, `Event.replay`) and one to `agentlog`
(`KindUserText`, plus decoding of string content). No flag, no wire field, no
task field. The operator decided that there is no switch
(spec §Decisions taken with the operator), which is why 1–9 have nothing to
reach.

**done:** 10, 24, 25, 29, 31, 35, 37, 39.

- **10** — result rendering stays shared: the runner tap, `session stream
  attach` and the TUI chat all render through `streamagent.RenderText`, which
  now prefixes `ReplayPrefix`. So the three Go surfaces cannot word a replayed
  line differently.
- **24** — `--resume-conversation` now has a written meaning per kind. On a
  STREAM resume it replays. On a PTY resume nothing new happens, because
  claude's own TUI already redraws. Oneshot has no chat to replay into. All in
  the spec's Problem section and §Not in this design.
- **25** — `replay` has no presence bit, and needs none: absent and false both
  mean "live", which is exactly what an old adapter's events are.
- **29** — the opening bracket names what was kept and what there was (`last N
  of M events`), rather than only announcing that a replay happened.
- **31** — nothing is silent. A resume that finds no transcript emits ONE
  warning saying why. The bracket's `M` is the pre-bound total, so a bounded
  replay says it was bounded. The task log keeps the two bracket lines, so the
  durable record still shows that a replay happened.
- **35** — README §5b.
- **37** — the new spec, plus an Amendment on the event-stream spec. It says
  outright that §2's "every new field bumps `protocol_version`" rule was
  departed from, and why.
- **39** — the new spec's §5 Surfaces table, walked row by row:
  - runner task log: `TestStreamTaskDoesNotLogReplayedHistory`, whose negative
    control went red with the filter removed
  - `session stream attach`: driven live on a dummy harness, PTY → stream route
  - TUI chat: unit test only (see omitted)
  - WebUI chat: driven live in a browser, same session
  - wasm, `snapshot --raw`, the live panes: unchanged, as the table says
  - README: done

**omitted:**

- **32 — the JS chat renderer is still a mirror.** `chatRenderEvent` was
  already one ("the JS side of `streamagent.RenderText`"), and this change
  extends it with the `↺` prefix and a `user_text` case rather than replacing
  it with a bridge export of `RenderText`. The item says to export the Go
  serializer instead of mirroring it. Doing that means routing every chat line
  through wasm, which is a separate change. What this change did do: it split
  the JS text half out into `chatEventLine`, so a live and a replayed event
  are worded by one function, and it put a comment on `ReplayPrefix` naming the
  JS site. It also fixed a drift the mirror already had: JS rendered `raw` as
  the event's JSON, while Go renders its text.
- **39's TUI chat row — not driven live.** The change there is `eventStyle`
  (muted for replay, `OKStyle` for `user_text`) and the text comes from
  `RenderText`, so `TestChatRendersAReplayedConversation` covers the lines and
  the styles. What it does not cover is `r` opening the chat on a resumed task.
  That path is unchanged by this diff, but by Pitfall 13's rule it is a layer
  the test does not enter.
- **36** — no agent-facing skill describes what `session stream attach`
  prints (grepped `runner/agentskills/*/SKILL.md`: only `--resume-conversation`
  as a spawn flag). An agent following a resumed stream task meets lines the
  brackets describe themselves.
- **S3 — sandboxed agents.** Under `agent-in-podman.sh` claude writes its
  transcript inside the container, so the adapter, which runs on the host,
  finds nothing and emits the §3.7 warning. The mount would be the wrapper's
  agent-table business. It is recorded in the spec's "Not in this design"
  rather than built here.

Everything unlisted was `n/a`: no flag or option (1–9, 26–28a), no task or
runner field (11–23), no varying column set (34/34a), and no screen (38 — the
kind has none). S1, S2, S4–S6 `n/a`: no agent added or renamed, no bin, argv
template, credential mode, egress or launch-env change. The adapter gained a
behaviour, not a flag.

**What the walk did not produce and the live run did:** the dummy harness's
claude profile carries no `--agent-stream-adapter`, so on a stock
`dummy-harness.sh up --agent claude` every stream task fails with "no stream
adapter configured". The script's `-- <extra agent-runner flags>` route
worked around it. It is the same gap the 2026-08-21 preset entry closed for
`--agents claude`, one consumer over. Not fixed here; recorded so the next
stream E2E does not rediscover it. (Fixed in the continuation walk below: the
dummy now expands the preset instead of copying it.)

## 2026-09-30 (continuation) — one display decision for both chats, and the TUI driven live

The operator asked for the TUI to be driven for real and for everything
shareable to be shared. This is a continuation of the walk above, run as a new
walk per the skill's rule.

**done:** 10, 24, 28, 31, 32, 37, 39.

- **10 / 32** — the item this continuation exists for.
  - `streamagent.DisplayOf` decides each message's line, tone and status
    effect, and `cli.LineDisplay` adds the non-protocol case.
  - The TUI and the WebUI both apply that Display. The WebUI gets it from Go
    over the wasm pump, and its own renderer is deleted — the first walk's
    `omitted: 32` is closed.
  - Also collapsed into one place each: `RenderExit`, `UserTurnLine` (with a
    bridge export for the page's echo), `agentlog.UserTurnPrefix`,
    `agentlog.TruncateBytes`, and the agentlog → neutral mapper, which is now
    exported and tested in place rather than through a hand-written copy in
    the runner package.
  - The dummy harness builds its profiles from `agent_presets.py`.
- **24** — `NewSessionMux` takes the kind, and the gate has a written meaning
  on every path that reads the terminal model:
  - frame recording
  - the control attach replay
  - the observer replay
  - the held capture written at shutdown
  - the captured screen loaded at rebind
  Each has a test for the stream kind.
- **28** — the disk axis of that same gate. A held capture a PRE-FIX server
  wrote for a stream session still contains a repaint, and without the
  `loadScreen` gate the first attach after the upgrade restart would have
  replayed a preamble built from it. Found while writing this entry, not by a
  test. It now has one (`TestStreamSessionIgnoresACapturedScreen`), whose
  negative control went red.
- **31** — a line that is not the protocol is still shown, never dropped, but
  now escaped (`cli.NotProtocolLine`).
- **37** — Amendments on both specs.
- **39** — the TUI row, recorded as `omitted` in the first walk, is now driven
  live under `script(1)`: 0 NDJSON bytes and 0 "(not the protocol)" lines
  reached the terminal, and the styles were right. The WebUI was re-driven
  too, including a turn sent from the page.

**omitted:** none new.

**missed (both before this feature existed, and found only because 39 was
driven rather than unit-tested):**

- **The server wrote terminal bytes into a stream session.** Every attach
  replay ended with a mode preamble and a screen repaint from a terminal
  model the mux kept for EVERY kind. For the stream kind the repaint joined
  the next NDJSON line, the TUI chat printed that line with its escapes, and
  the escapes took the TUI out of its alternate screen. Reproduced with a TUI
  built from `c0af1551`, before any of this work.
  - No item asks it: 38 is about which screens RENDER state, not about a
    server synthesizing a screen for a session that has none.
  - General form, worth counting a second instance against: **a model the
    server keeps for one kind, applied to every kind** — a "does this path
    assume a PTY?" question, one layer below the surfaces.
- **A follower printed a non-protocol line verbatim**, so anyone who can write
  a stream could inject terminal escapes into an operator's TUI or CLI. Item
  31 asks whether a value is SHOWN; nothing asks whether showing it is SAFE.
  `board read` has escaped peer bytes since its own design, and the stream
  followers never got the same treatment. Carrying that invariant to the
  sibling surfaces is `feedback_carry_invariants_across_surfaces`, applied
  late.

## 2026-09-30 — the WebUI task sheet had no action for a live stream task

Operator report: a stream session driven from the TUI could not be opened from
the WebUI's task list. The sheet offers Reattach / preview / the grid toggle /
idle-notify only when `t.kind === "Interactive"`, and nothing for the stream
kind. The chat was reachable only from the notification feed's actions and by
typing `session stream attach <id>`.

**done:** 6, 21, 39.

- **6 / 21** — `💬 チャット` and `🔔 idleで通知` on the sheet for a live stream
  task. The sheet now gates on `isStreamKind` / `isPTYKind`, the same helpers
  the feed's actions use, instead of a bare kind literal.
- **39** — driven in a browser at 1280px and 390px: the sheet shows both
  items, the chat opens with the stream's history, and there is no page
  overflow.

**missed:** **21**, in the WebUI increment of the event-stream work. The feed
got the chat action and the task sheet, which is its sibling for the same
task, did not. That is 34a's "carried, but not to the sibling" shape on an
action list rather than a form.

## 2026-09-30 — the stream chat, four increments in one sitting

Four increments, each landed on its own, all driven live against real claude
on a dummy harness:

1. `resolved`: a request's end is on the stream.
2. the progress heartbeat.
3. a sent turn on the stream, plus thinking summaries.
4. answering AskUserQuestion.

They are recorded together because they share every surface and one lesson.

**done:** 1, 3, 7, 8, 10, 24, 28a, 29, 31, 32, 33, 35, 37, 39.

- **1** — `session stream answer`: one row, `AtLeastOne(answer, reply)`, and
  `--answer` repeatable through `argListValue`. The generated dispatch made
  all three command lines demand a handler.
- **3 / 7 / 8** — the TUI cmdline and the WebUI `runCmd` reach it through the
  declaration. The bridge gained `streamAnswer` (it takes the chat's answer
  object OR the command line's specs) and two Go helpers for the page.
- **10 / 32** — every new wording or rule lives once in Go:
  - the question notice (`QuestionSummary`)
  - the send gate (`QuestionComplete`)
  - the answer builder
  - the `KEY=VALUE` grammar (`cli.ParseAnswers`)
  - the progress status (`ProgressStatus`)

  The page calls the bridge for each instead of re-deriving it.
- **24** — `--answer` on a tool approval is REFUSED by the adapter, not
  dropped. The same goes for answers on a deny, and for a key that names no
  question; the request stays pending in each case.
- **28a** — the answer `Response` has one builder (`AnswerResponse`), used by
  the TUI, the CLI, the TUI cmdline and the bridge.
- **31** — `thinking… 0 tokens` prints its zero, and `resolved` makes an
  answered request visibly END on every surface rather than silently vanish
  from one.
- **33** — every refusal is an error the operator reads: an empty answer, an
  unknown key, answers on an approval, and a suggestion index out of range.
- **39** — each spec's Surfaces table, walked against the code, plus live
  runs:
  - the CLI, TUI and WebUI all answered a two-question AskUserQuestion, and
    the agent quoted each answer back;
  - the heartbeat was sampled on the TUI and the WebUI chat;
  - a CLI-sent turn appeared in the TUI chat.

**missed (found by driving the feature, not by the walk):**

- **24, one layer down: `AcceptSuggestion` was accepted on the wire and
  ignored by the adapter.** Three surfaces sent it — the TUI digits,
  `approve --suggestion` and the WebUI's ＋ buttons — and the adapter never
  read it. Every item that asks about a surface said `done` for the
  suggestion when it shipped, because each surface did send it. No item asks
  whether the far end USES a field the surfaces send.
  - General form, for a second instance to count against: **a field every
    surface fills and nothing consumes reads as a finished feature on every
    surface walk.** 28a counts request builds; the consumer is the other
    end of the same wire.
- **The sent turn lived only in the chat that sent it.** Each chat echoed
  locally, so the WebUI and the TUI each showed only their own turns. No item
  asks whether an operator's own input is visible to the OTHER operator
  surfaces — 38 is about screens, 11–23 about fields.

### 2026-10-04 — operator `board send` / `board wake`, `sender_kind`, `chat.operator`

done:    1, 2, 4, 6, 8, 10, 15, 24, 27, 28a, 29, 30, 31, 32, 33, 34a, 35, 36, 37, 39
omitted: 7 (board send/wake are CLI-command verbs like the rest of the board family; TUI and WebUI reach them through the board panes, ModalSurfaces declared)

- **2** — fired late: "--topic or --in-reply-to" lived only in `cli.BoardSend`
  until the walk moved it to an `AtLeastOne` rule on the row. An opaque
  `Validate` was tried first and `TestEveryDeclaredFlagIsReadByItsBuild`
  refused it (the probe cannot synthesise a line past a function).
- **4 / 6** — TUI `m`/`a`/`p` in the board modal (plus the `?` help string,
  which lists modal keys by hand); WebUI ✉ Send / ⏰ Wake / ↩ and a dialog.
- **24** — `--reply-to` means the same on `agent send` and `board send`;
  `--no-wake` exists on the operator path only; `--in-reply-to` against an
  operator/server parent with no route is refused (`no_reply_route`) on both.
- **27 / 28a** — one payload-stream helper (`cli.TaskControlWithPayload`)
  for agent send, agent dispatch and board send; one `BoardSendRequest`
  construction.
- **31** — `sender=agent` printed like the other kinds; `woken 0` printed.
- **32** — `cli.SenderParty` decides the short sender name; the bridge ships
  it (`senderParty`) rather than JS re-deriving it.
- **39** — the spec's Surfaces table walked against the code and driven live
  on a dummy harness: CLI (exact help spellings), TUI by keystroke through
  `session send`, WebUI by Playwright clicks.

Display surfaces outside 11–23 that this change needed and the list does not
name: the board's own rows (`board read`, `board thread`, `agent inbox` JSON,
`agent retained`, TUI board modal, WebUI board cards and chains, the
board-render example). Recorded here rather than as a new number: the list's
display items are task/runner fields, and a board-message field is the first
of its kind to come through.

### 2026-10-09 (pre-landing) — `exec tap`, the `exec_tap` capability, per-channel counters on `exec ls`

A verb on all three command lines, a capability, five `ExecRunInfo` fields and a
push kind (`exec_stats`). Walked 1–39 against the plan before implementing and
again at the end; 39 walked the spec's Surfaces table row by row and drove every
row live. S1–S6 `n/a`: no agent added, renamed or launched differently.

done:    1, 2, 4, 6, 7, 11, 12, 15, 23, 24, 27, 28a, 29, 30, 31, 32, 33, 35,
         36, 37, 39
omitted: 25 (`channel_filter` all = 0 and `max_record_bytes` 0 = whole payload
         are real values, not absences — the forward-tap entry's verdict)
         28 (`execRun` lives in memory and dies with the exec; nothing to replay)
         34 (the execs modal's column set is fixed — five columns added, none
         conditional, so the swap invariant is untouched)
         38 (an exec has no screen; neither live pane renders a registry row)

- **1 / 2** — one row, `exec tap`, widened CLI → CLI|TUI → CLI|TUI|WebUI one
  commit at a time, because each surface's generated dispatch interface gains
  the method only when the row names the surface. `--raw` with `--chan all` and
  an out-of-range `--max-bytes` are refused in the row's `Validate`; the `exec`
  family's `Validate` also refuses `tap` where a task id belongs.
- **4 / 6 / 7** — `modalKeys.ExecTap = "t"` on the execs modal (and the `e`
  row's help); a per-row `tap` button whose panel is SHARED with forward tap
  (`toggleTapPanel`); `WebUIDispatch{Cache: "lastExecs"}`.
- **11 / 12 / 23** — not task rows: the `exec ls` row gained its traffic line
  and the five JSON fields; the wasm exec row carries them raw plus the rendered
  line (`cli.ExecSnapshotRow`).
- **15** — `exec_tap` in `GrantableCaps` + `CapDescription`. The TUI picker
  and the WebUI chips enumerate the catalog, so they needed no edit (checked by
  grep rather than assumed).
- **24 / 33** — the item that changed the diff. The verb table's consumer check
  (`TestEverySurfaceReadsEveryActionField`) found the TUI ignoring `Mode`: the
  plan had hard-coded hexdump there, copying forward tap, whose TUI ignores its
  four mode flags under a `surfaceLocal` exemption. A typed `--text` that does
  nothing is this item's failure shape, so the TUI now renders hex/text/json
  and `--raw` is declared CLI-only with a reason; the browser takes none of the
  four, as for forward tap. Forward tap's own exemption is left as it was.
- **27 / 28a** — `OpenExecTapRequest` is built once (`cli/exec_tap.go`); the
  three surfaces reach it through `RunExecTapDial` / `StreamExecTap`.
- **29 / 30 / 31** — `tapping exec N` / `stopped tapping exec N` to the result
  pane; every counter prints at zero, `last=never` gates on no byte ever having
  crossed, and the tap's end line names the outcome (`-- exec #N ended: exited
  0 --`).
- **32** — `cli.ExecRunTrafficLine` is the one renderer for the line; the
  mode-name mapping moved from `cmd/harness-cli` into `cli.TapModeByName` so the
  TUI did not grow a second one.
- **36** — `supervising-workers` (+ both mirrors): the verb, the traffic line,
  and `exec_tap` in the granular-names list — the list that missed `exec_run`
  and then `forward_tap` in earlier entries.
- **39** — every Surfaces row built; driven live on a dummy harness by CLI,
  by keystroke into a TUI running inside a session, through an ssh gateway
  hosted by that TUI, and by Playwright at 1280px and 390px. The walk also found
  a Testing-section line (the `t` dispatch unit test) the plan had not carried;
  added.

**What the walk did not produce and the completeness tests did:** the
last-kind sentinel and the cap-verdict table (`cap_completeness_test.go`) both
had to learn `open_exec_tap`, and the plan named neither. Same shape as the
forward-tap entry's note — the executable guards found it, not this list.

**A live-run false alarm worth keeping for the next driver.** The first FIFO
run showed `exec tap` and the exec both hanging after stdin closed. A server
goroutine dump showed both relays idle in `ReadDirect` — nothing stuck — and the
cause was the test script: the tap process, started in the background, had
inherited the FIFO's writer fd, so closing the script's copy left a writer open
and `cat` never saw EOF. Killing the tap "unstuck" the exec, which is what made
it look like the tap was holding it. `3>&-` on the tap's command line fixed it.
When a background reader appears to block a pipe's EOF, check which processes
hold the writer before suspecting the code.

### 2026-10-10 (pre-landing) — `exec` under a PTY: `ssh -t` through the gateway, `exec -t`, `io=` on `exec ls`

A `pty` bit and a `term` string on `ExecRunRequest` / `RunnerExecRunRequest`, a
`pty` bit on `ExecRunInfo`, the gateway mapping `pty-req` + `exec` onto it, and a
CLI-only `-t`. Walked 1–39 at the end; 39 walked the spec's Surfaces table and
drove every row live. S1–S6 `n/a`: no agent added, renamed or launched
differently — the child's `TERM` comes from the CALLER, not from a preset.

done:    1 (`-t` on the `exec` row, `CmdlineSurfaces: CLI` with a reason; the
         sub-verb refusal names it), 11, 12 (`io=pty|pipe` leads the traffic
         line; `"pty"` in `--json`), 23 (`pty` raw on the wasm exec row, the
         rendered line beside it), 24, 25, 27, 28a, 31, 32, 33, 34, 35, 36, 39
omitted: 4, 5, 6 (no TUI key or WebUI control for `-t`: those two run an exec
         with no stdin path, so a terminal has nothing to read from — the row's
         `SurfaceReason`)
         28 (`execRun` lives in memory and dies with the exec)
         38 (a PTY exec has a terminal but no server-side screen model; neither
         live pane renders an exec, and `exec tap` is its only view)

- **24** — `pty` has a written meaning on every path: the gateway's `exec` after
  a `pty-req` (PTY, the pty-req's `TERM` and size) and without one (pipes, as
  before); `shell` still discards the pty-req's `TERM`, because the session's
  is fixed; `-t` hands the local terminal over, a plain `exec` keeps the
  stdin-only-when-not-a-tty rule.
- **25** — no presence bit: `pty=0` is exactly the pre-change behaviour and an
  empty `term` is a real "do not override", not an absence.
- **27 / 28a** — `ExecRunRequest{` is still built once (`cli.ExecRun`); the
  gateway and `-t` both reach it through `ExecRunOpts`; the server's one relay
  site gained both fields and `TestRunnerExecRunRequestCarriesEveryField` and
  `TestExecRunInfoMapsEveryField` both went red until it did.
- **31** — the mode prints for BOTH values. A row that said only `pty` would
  leave a pipe row silent, and under a PTY `stderr=0` is not a measurement of
  errors, so the row has to say why.
- **32** — one `TERM` rule, `protocol.ValidateExecTerm`, called by the client
  before sending and by the runner before applying; one `cli.ExecRunIOMode` for
  the three surfaces.
- **33** — `pty` without stdin, `term` without `pty`, an invalid `term`, and
  `-t` on a non-terminal stdin are all refusals that name the rule. The last one
  first used `isTTY`, which tests for a character device — `/dev/null` is one —
  so `exec -t … < /dev/null` would have passed it and died in raw mode with an
  ioctl error instead of the sentence. `term.IsTerminal` instead.
- **39** — every row driven live on a dummy harness: `ssh -t … 'exec bash -l'`
  through a gateway hosted by a TUI running inside a session (prompt, echo,
  `/dev/pts/N`, the client's size and `TERM`, a resize followed), `exec -t`
  inside a session, the non-terminal refusal from a pipe, `exec ls` showing
  `io=pty` beside `io=pipe`, and the WebUI exec list at 1280px and 390px.

**What the walk did not produce and the live run did:** `exec -t` returned
cleanly and the shell's next prompt landed on ROW 1, over what was on screen.
`RemoteShell`'s exit reset (objtrsf `WriteTerminalReset`) carries `\x1b[r` and
`\x1b[?6l`, and both home the cursor; its doc comment called the reset
"idempotent on a terminal already at defaults", which is true of the MODES and
false of the cursor. It had been invisible because its callers until now left
a full-screen app, where the cursor position means nothing. Fixed upstream
(objtrsf `a6067fd`, DECSC/DECRC around the two) and pinned on this side by
`vtgrid`'s `TestTerminalResetLeavesTheCursorWhereItWas`, which feeds the real
reset bytes to the emulator. Detaching `session attach` from a shell session
had the same artefact (inferred, not observed). No item asks what a sequence a
client writes on the way OUT does to the screen it leaves behind; recorded
rather than numbered, for a second instance to count against.

**A live-run probe error worth keeping:** the first read of that screen took
the snapshot's TAIL and saw no `rc=` — which read as a hang. The process had
exited; the output was on row 1, above the window being read. When a terminal
check looks like a hang, read the whole screen before reading the process
table.

### 2026-10-16 (pre-landing) — board reach: the `board_peer` capability, `list_retained` `own_only`

A capability bit, one response field (`AgentListRetainedResponse.own_only`), and
new refusals on agent `send` / `subscribe` / `wait`. No verb, flag or row was
added. Walked 1–39 at the end of implementation. S1–S6 `n/a`: no agent added
or launched differently.

done:    5, 6, 9, 13, 15, 22, 23, 24, 29, 30, 35, 36, 37, 39
omitted: 5 live (the TUI `a` picker enumerates `cli.CapsCatalog()`,
         `tui/authoritypicker.go:191` — checked in code, not driven)

- **5 / 6 / 9 / 22 / 23** — no edit. The TUI picker and the WebUI chips
  enumerate the catalog, and the wasm snapshot carries raw bits. The WebUI
  spawn form was opened on a dummy harness and shows a `board_peer` chip beside
  `board_send` (screenshot `.playwright-mcp/webui-caps-board_peer.png`, kept).
- **13 / 15** — `GrantableCaps` + `CapDescription` for `board_peer`. The
  descriptions of `none` and `board_observe` were rewritten too, because both
  described the board as reachable without a bit.
- **24** — the semantics live per topic, not per verb: the same `agent send`
  needs no bit to its lineage, to `chat.operator` or to a reply route, and
  `board_peer` elsewhere. `list_retained` has two paths, whole ring vs own
  rows, and says which (`own_only`).
- **29 / 30** — a refusal names the topic and what IS reachable, appended to
  the ordinary denial line. `agent retained` / `agent thread` say on stderr
  when a list is own-rows-only.
- **36** — `harness-cli` skill: a "Who you can reach" section, and the two
  "no capability, because subscribe + inbox already expose it" sentences
  (retained, thread) corrected where they stand. `supervising-workers`: the
  `board_observe` bullet, a board-reach bullet, `board_send` / `board_peer`
  in the granular-names list (`board_send` had been missing since it landed).
- **39** — spec §8 rows: catalog ✓, skill ✓, README ✓.

**What the walk did not produce and the operator did:** the first
implementation answered refusals with `not_permitted` statuses of each verb's
own, beside the harness's one capability denial (`denyTaskControl` →
`CapabilityDeniedError`). Every 1–39 item read `done` against it. Nothing here
asks whether a NEW refusal uses the existing refusal vocabulary, and the
sibling it should have copied was a request-dependent denial
(`await-idle --notify`), which a per-kind reading of "how are caps checked"
does not reach. Reversed before landing (`757fe7a4`). Recorded rather than
numbered, for a second instance to count against.

### 2026-10-17 (pre-landing) — each `sandbox-*` preset carries its agent's act-without-asking flag

The flag moves from runner `--agent-args` into the preset's `agentArgs`, so an
extra `sandbox-codex` / `sandbox-agy` / `sandbox-opencode` profile receives one
at all. The operator decided sandbox profiles may share a slot with
unsandboxed ones. No UI surface, wire field or verb changes, so 1–39 is
almost all `n/a`.

done:    **S1** (`_SANDBOX_AGENT_ARGS` replaces the derivation tuple; the
         twin's derived fields are now `bin` + `agentArgs`, and S1's own
         wording is updated to say so), **S6** (`scripts/sandbox/README.md`:
         the per-agent paragraphs that said "the caller's business via
         `--agent-args`", the derivation sentence, and a paragraph on why the
         flag is on the profile; `.claude/commands/runner-up.md`: the
         `sandbox` row, the preset paragraph, the wrapper-controls sentence,
         `{args}`, and the opencode `--auto` note), 24 (runner `--agent-args`
         has a meaning per path, written down in runner-up.md and
         `scripts/sandbox/README.md`:
         it is the DEFAULT profile's baseline, while an extra profile's
         baseline is its preset `agentArgs`), 33 (a slot's own `--agent-args`
         beside a sandbox default is FOLDED into the preset's flag rather
         than refused or silently replaced — see below)
omitted: 35 — the top-level README's Sandboxing section says the presets
         "carry the wrapper path and each agent's argv". That is still true,
         and the flag's details live in `scripts/sandbox/README.md`, which
         that section points at.
         S6's probe half — `probe.sh` gains no line. Inside the container,
         each flag is measured for claude only (the existing slot), and the
         README says the other three are unmeasured instead of adding a
         claim.
n/a:     1–23, 25–28a, 29–32, 34–34a, 36–39 (no verb, flag, field, wire value
         or UI control; no agent-facing skill names `--agent-args` or a
         sandbox preset, grepped `runner/agentskills/`). S2–S5 (no agent
         added or renamed, wrapper and its agent table untouched, no egress,
         env or addressing change).
missed:  —

**Item 33 changed the design before landing.** The first implementation
REFUSED a caller's `--agent-args` whenever the default preset carried its own,
following the all-or-nothing conflict policy every other preset flag has. A
grep of the flag's callers turned up that runner `--agent-args` is also how a
sandbox slot hands the WRAPPER its own controls (`--firewall`,
`--omit-harness-cli`). The refusal would have taken those away from every
sandbox-default slot. `apply_agents_preset` now folds the two (preset tokens
first, a caller token already present dropped), and `expand_agents_preset`
keeps the refusal for direct callers that cannot fold. The live sandbox slot
passes exactly the flag the preset now carries, and its `--dry-run` expands to
one copy of it.

**S6's upgrade step applies here.** A running slot's recorded argv has no
`agentArgs` on its extra profiles, and `build_and_restart_all.py` replays that
argv. The extras gain their flags only when the slot is brought up through
`runner.py` again (`systemctl --user restart` for a registered slot).

**Verified live on a dummy harness.** A runner brought up with `runner.py up
--agents bash,sandbox-codex,sandbox-claude --agent-args --norc` registered all
three profiles. A detached `session new --agent sandbox-codex` started a
container whose argv ended `sandbox-agent-launch.sh --no-daemon
--dangerously-bypass-approvals-and-sandbox`. The default bash profile kept
`--norc`. codex accepted the flag and stopped at its own folder-trust screen,
which the flag does not cover. A harness worktree is a new folder each time,
so an interactive `sandbox-codex` will ask for trust on every fresh session.

### 2026-10-17 (pre-landing) — ambiguous-spawn candidates on a stream, one rule for interactive and submit

Spec: `2026-10-17-ambiguous-candidates-streamed-design.md`. A wire change
(candidates move to a stream body, one row per runner), a rule change (a fresh
submit with no `--agent` is ambiguous on a multi-profile runner), and the
picker on every surface's submit path. S1–S6 `n/a`: no agent added or launched
differently.

done:    3, 5 (TUI picker: two steps, j/k+Enter past nine rows), 6 (WebUI
         modal: a block per runner, a button per agent), 7 (the command input's
         `submit` routes to the same picker), 8 (both wasm spawn exports reject
         through one `rejectAmbiguous`), 10 (CLI `submit` and `session new`
         share `formatAmbiguousCandidates` and exit 3), 24 (§2's table: the rule
         per path, the two resume rows unchanged — see the ruling below), 27
         (`readCandidates` is the one reader, native and wasm), **28a** (see
         below), 29, 30, 31 (an unnamed legacy profile prints `(default)`;
         `[0/8]` prints its zero), 32 (`RunnerCandidate.Pin` is the one pin
         decision, the wasm hands the page `pin` rather than letting JS choose),
         33 (a stream id of 0 is an error, never an empty candidate list), 34a
         (agents are buttons like the modal's Cancel; the runner block became a
         container, so no button nests in a button), 36 (`supervising-workers`:
         how an `ambiguous_runner` answer reads and how to re-run), 37, 39
omitted: 35 — the README's quick start runs a runner with one profile, where a
         bare `submit` still binds, and the README describes no ambiguous-runner
         answer to correct.
         4 — the picker's j/k/Enter are picker-local keys, like the board
         modal's, outside `mainKeyMap`; covered by `tui/runnerpicker_test.go`.
n/a:     1, 2, 9, 11–23 (no flag, no task or runner field), 25 (the stream id
         sits inside the `ambiguous_runner` branch, so status is its presence),
         26 (a pick re-issues the failing request's own authority, captured at
         dispatch, not the session defaults), 28, 34, 38.
missed:  —

**28a caught a pre-existing drop while the funnel was being changed.** The
TUI command line's `submit` (`tui/dispatch.go`, and `runSpawnAction` in
`tui/app.go`) parsed `--host` / `--runner` / `--ip` from the declaration and
handed `DoSubmitWithOpts` an empty host in their place, so a pinned submit typed
there went to any runner. Changing the parameter from a host string to
`SelectorOpts` is what made the drop visible: the call sites had to name what
they passed.

**A live negative control on the rule.** `scripts/e2e-oneshot-progress.sh`
submitted its claude probe with no `--agent` to a three-profile runner. With
the probe left bare against this tree's `bin/`, the real CLI printed
`ambiguous agent: 3 agents on this runner` and the script stopped at setup;
naming `fake-claude.sh` restores it. The first run of the script had PASSED
against a `bin/` built before the change, which proved nothing — the
stale-binary trap, caught by checking the build time before believing the
green.

### 2026-10-17 (pre-landing) — `runner.py up --agents all`

`all` expands to every preset this host can launch, judged against the PATH
`runner.py` runs with (the one the runner inherits). No agent is added or
changed; the trigger is a new way to choose which presets a slot carries.

done:    **S1** (`launchable_presets` reads `KNOWN_AGENT_PRESETS` in table order
         and gates each `sandbox-*` twin on podman AND its base agent's host
         binary, since the wrapper script itself always exists), **S6**
         (`.claude/commands/runner-up.md` gains the `--agents all` paragraph;
         the sandbox README needs nothing — no wrapper, mount or egress change)
omitted: S6's probe half — nothing new is claimed about the container.
n/a:     1–39 (no verb, flag, field or UI surface; `runner.py` is not a
         `cli/verb` command), S2–S5.
missed:  —

Verified live: a runner brought up with `--agents all` on a dummy harness
registered `claude,codex,agy,opencode,pi,bash,sandbox-claude,sandbox-codex,
sandbox-agy,sandbox-bash,sandbox-opencode` with no unresolvable-bin warning in
its log, and a submit pinned to it with `--agent bash` ran.

### 2026-10-17 `1a246d07` — the WebUI Runners list becomes rows

Operator ask: make the runner list read like the task list. Display only; no
field is added anywhere.

done:    31 (a field a runner did not report reads as `-` / `unknown` /
         `(any)`, never blank; `0/2` prints its zero), 32 (`runnerRowModel` is
         the one statement of what a row says; the DOM is drawn from it and the
         node tests pin it), 34a (agents are chips, the same kind of control as
         the task row's badges)
omitted: 18a — the TUI runner table's Agent column truncates
         (`bash,sandbo…`) now that a runner carries every preset. Same
         readability problem on the TUI side; not asked for, recorded so it is
         not mistaken for done.
n/a:     1–17, 19–30, 33, 34, 35–39 (no verb, flag, wire field or task field).
missed:  —

Checked in a browser at 1280px and 390px against a runner with eleven agents
and two roots: chips wrap, roots stack, no horizontal scroll.

### 2026-10-17 `49e73ae1` + `c21322af` — `all` refuses slot `--agent-args`; a runner row lists its tasks

done:    **S1** (`_refuse_slot_agent_args_with_all`: refused by meaning — the
         flags reach only the default, unsandboxed profile — not by a list of
         skip-flag names, which differ per agent and have several spellings),
         **S6** (runner-up.md), 32 (`runnerTasks` joins on identity with the
         same live rule as `tasksOnRunner`; the jump reuses `revealTaskInList`)
omitted: 18a — the TUI runner table still has no task column, as before this
         change (the TUI's own route to a runner's tasks is the conns view).
n/a:     everything else (no wire, verb or task field).
missed:  —

Before landing the refusal, every `--agents all` unit was checked to carry no
`--agent-args` (10 units, 0 hits): the guard would otherwise have turned the
next restart of one into a slot that does not come up.

### 2026-10-17 (pre-landing) — a `cmd` preset, so a Windows `all` slot carries it

Operator ask: the default (`--agents all`) setup on Windows should offer cmd
beside Git Bash. Adds an agent, so S1–S6 fire.

done:    **S1** (`cmd` entry in `KNOWN_AGENT_PRESETS`, same bin + argv as the
         hand-written `cmd` slot; deliberately NOT in `_SANDBOX_AGENT_ARGS` —
         the podman container is Linux, so there is no twin to derive),
         **S6** (`.claude/commands/runner-up.md` `all` paragraph names both
         Windows shells)
omitted: —
n/a:     1–39 (no verb, flag, field or UI surface), S2–S5 (no wrapper,
         mount, egress or env change — cmd has no sandbox twin).
missed:  —

Verified on this Windows host: `runner.py up --agents all --dry-run` expands to
`claude,codex,opencode,bash,cmd` with `cmd`'s bin `C:\WINDOWS\System32\cmd.exe`
(backslashed). Not yet verified live: a task dispatched to the `cmd` profile
of an `all` slot.

### 2026-10-17 (pre-landing) — `sandbox-pi`

Operator ask. A new agent in the podman wrapper, so S1–S6 fire.

done:    **S1** (`"pi": "--approve"` in `_SANDBOX_AGENT_ARGS`; the pi entry's
         "no sandbox-pi twin" comment replaced. `--approve` was checked against
         pi 1.0.3's `--help`), **S2** (`pi-in-podman.sh` symlink plus a
         `basename` arm), **S3** (a `pi` arm plus a new table field,
         `A_RO_MOUNTS`. pi is a node package, so its whole directory is mounted
         read-only at the host path, because the one-file bridge cannot carry
         it. The package is located through `HARNESS_SANDBOX_PI_PKG`, then
         `pi`'s symlink, then the highest nvm copy. Mount-auth only, `~/.pi`),
         **S4** (`A_DOMAINS`, `A_FW_ENV` and `A_ALWAYS_ENV` measured under
         `--firewall-proxy`; see below), **S6** (README agent table, the pi
         paragraph, the mount-auth-only lists, a `--approve` paragraph and the
         runner example; runner-up.md's table row, the "all six" count and the
         pi section. **probe.sh**: see below)
omitted: —
n/a:     1–39 (no verb, flag, field or UI surface). S5 (no new `HARNESS_*`
         variable reaches the agent: the two new ones are read by the wrapper
         on the host and not forwarded by name. They still ride in by prefix,
         harmlessly).
missed:  —

**S6's verifier half found a real gap.** `probe.sh`'s `cfg_re`, which decides
`config_auth`, did not know `~/.pi`, so a sandbox-pi probe would have reported
`token-or-ephemeral` for a container with `~/.pi` mounted read-write. That
understates the exposure. Fixed, and run inside sandbox-pi: it reads `mount`
and lists `/home/…/.pi`.

**S4 was measured, not copied.** Two runs:

- A one-shot run with the list empty showed only `openrouter.ai:443` DENY lines.
- An interactive session added `pi.dev:443`, the version check.

That check is turned off with `PI_SKIP_VERSION_CHECK` (always: the read-only
package cannot update). `PI_OFFLINE` is set under a firewall, pi's own switch
for its catalog refresh. After that, the same interactive run reached only
openrouter.ai. Both firewall modes passed a one-shot.

openrouter.ai is the provider of the host it was measured on, not pi's. So the
list is overridable per host (`HARNESS_SANDBOX_PI_DOMAINS`, both modes). The
override was verified by replacing the list and watching openrouter.ai get
refused.

**What no item asked and the live run found: pi's project-trust dialog.** An
interactive sandbox-pi task opened on "Trust project folder?", because the
runner injects `.agents/skills` into every worktree and pi gates project skills
behind trust. A keystroke sent to drive the session answered the dialog "Trust".
That wrote the dummy worktree's path into the HOST's `~/.pi/agent/trust.json`
through the read-write mount, and the entry is still there.

`--approve` removes the dialog. It also makes `--print` load the skills, which
it skips silently on an untrusted path. Verified after the change: no dialog,
and pi listed the six injected skills. S1's wording ("act-without-asking flag")
covered it only because "asking" turned out to include a trust prompt. Recorded
for a second instance to count against: **an agent's prompt that is not about
tool permissions can still be what the sandbox flag must remove.**

Verified live on a dummy harness in worktree mode, with a runner whose profiles
came from `agent_profiles_json(["bash","sandbox-pi"])`:

- a one-shot ran in the linked worktree with harness-cli bridged;
- `--resume-conversation` recalled the codeword;
- an interactive session took a turn through `session send`;
- pi wrote a file in the worktree, which the host saw as owned by its own user.

### 2026-10-18 (pre-landing) — `agent send --no-contact` (reach spec D17)

Operator ask: memviewer's send should not make the launching task a contact of
the recipient. A new agent-face option plus a request bit.

done:    1 (`agentSendFlags(false)` row, so `send` only), 24 (`dispatch` does
         not declare it: it waits for the reply whose route the flag exists not
         to open — pinned by `TestNoContactIsOnlyOnAgentSend`), 27 + 28a (two
         `AgentSendRequest{` builds in production: `send.go` sets the bit,
         `dispatch.go` is the omitted path above), 35 (README Board reach),
         36 (`harness-cli` and `harness-cli-from-a-tool` skills, both mirrors),
         37 (reach spec Amendment D17)
omitted: 4–7 — `agent send` is CLI-only (`NoModalSurface` already says no TUI
         action or WebUI element reaches it); the operator face (`board send`,
         TUI/WebUI composers) gets nothing, because an operator message without
         `--reply-to` already makes no contact (spec D17).
n/a:     everything else (no task/runner field, no persistence: the board is in
         memory; 25: negative bit, zero = old behaviour, no set-style RPC).
missed:  —

### 2026-10-19 (pre-landing) — `resume` / `resume_exact` split from `spawn`, `--exact`, detached open

Spec `2026-10-19-resume-caps-design.md`. Two new capability bits, one spawn-family
option, two request bits and a response bit.

done:    1 (`--exact` in `spawnFlags`, all three spawn verbs), 2 (`--exact`
         needs `--resume`, excludes every setting flag; submit's Validate takes
         no prompt under it), 7 + 8 (WebUI command-input submit sends
         `resumeExact`; both wasm bridges read it), 9 + 26 (an exact resume
         carries no Compose agent/args/re-grant: `sessionReq` drops them; the
         TUI re-grants only typed caps, which the rules refuse beside --exact),
         11–23 (caps labels and raw bits come from `GrantableCaps` — TUI picker
         `CapsCatalog`, cmdline, WebUI `harnessCapList` — so the two bits appear
         with no per-surface code; `whoami` showed `caps=resume_exact,exec_cowrite`
         live), 15 (catalog rows + spawn/exec_control descriptions), 24 (fresh
         path refuses --exact; submit and open paths each check their own kind),
         25 (`resume_exact` / `detached` are bits; zero = old behaviour), 27 +
         28a (SessionOpts carries both; every TUI Do* build sets ResumeExact,
         the workspace detached resume sets Detached), 33 (server answers
         `resume_exact_mismatch`, never ignores), 35, 36 (supervising-workers,
         both mirrors), 39 (spec § Surfaces checked row by row; the WebUI
         command-input row was wrong — see the spec's Amendment)
omitted: 4–6 for `--exact` (TUI r/R/u/U, popups, WebUI Compose/resume buttons):
         operator surfaces, and the operator holds `all`; exact resume is for
         confined agents. WebUI `-d`: its command input has no `session new`
         (`CmdlineSurfaces: CLI | TUI`); the only browser detached open is the
         event-stream button, moved onto `detached`.
n/a:     everything else (28: no new task field — caps numbers persist as
         before and are not migrated, spec D22).
missed:  —

### 2026-10-19 (pre-landing) — `caps audit`: who holds which capability

Spec `2026-10-19-caps-audit-design.md`. A read-only verb on all three command
lines, a TUI modal on `i`, a WebUI tab, and one shared row builder
(`cli.CapsAudit`). No wire field, no task field. S1–S6 `n/a`.

done:    1 (one row, CLI → CLI|TUI → CLI|TUI|WebUI one task at a time), 2
         (`--cap` must name one bit, in the row's `Validate`), 4 (`CapsAudit:
         "i"` + its binding row), 5, 6 (the 「権限」 tab), 7
         (`WebUIDispatch{Fn: "capsAuditText"}`), 19 (holders are labelled like
         the picker's rows, `cli.AuditLabel`), 22 (a holder chip opens
         `openRegrantDialog` on the `lastTasks` row, which carries the raw
         values), 24 (`--cap` brings in unheld bits and narrows `--json` too, on
         the CLI and the bridge alike, through `cli.WriteCapsAuditReport`), 29,
         30, 31 (`scope 対象外` for a bit no scope bounds, never a blank or a
         green chip; a root holder's parent prints `operator`), 32, 33, 34a (the
         two toggles are checkboxes like the page's other option rows), 35, 36,
         37, 39
omitted: 15 — no capability gates the verb; it reads the caller's own listing.
         34 — the TUI modal is a plain line list, not a `table.Model`.
n/a:     8, 9, 11–14, 16–18a, 20, 21, 23, 25–28a, 38 (no task or runner field,
         no request field, no screen).
missed:  —

Three items found defects in this change during the walk, before landing:

- **5** — a fast `jj` arrives as ONE KeyRunes message, and the modal's
  `msg.String()` switch matched none of it. The item's own text says so.
- **32** — the modal's frame took its width from its content, so expanding a
  bit moved the border. Now `Width(m.width-2)` with every line clipped to the
  inner width.
- **33** — `caps audit --json` parsed on the TUI and did nothing, because the
  modal has no JSON form. Declared `CLI | WebUI` with a `SurfaceReason`; the TUI
  now refuses it.

Each has a test that failed first. **39** was driven live on a dummy harness
with four tasks: a `spawn` holder, an old-`all`-like mask, an `exec_control`
override to `ids:`, and `board_observe` under `none`. The CLI text, `--cap` and
`--json` were read. In the TUI (running inside a second dummy's session), `i`
showed the CLI's rows, global red and the narrow `ids:` override green. A holder
was revoked through the picker and was gone on the next `i`. The WebUI tab
showed the same rows, a chip opened the re-grant dialog, and a revoke there
removed the `spawn` row. At 390px `scrollWidth == clientWidth`.

The live run also found a cosmetic defect no item asks about: the `--cap`
header carried two trailing spaces when no implied note followed.

### 2026-10-19 (pre-landing) — the caps audit leads into the creator tree (Amendment 2)

Continuation of the entry above, walked as a new walk. The operator used the
audit on the live fleet and asked for two changes: a holder's label could not
be recognised, and choosing it should show the task in the tree, not open
re-grant. S1–S6 `n/a`.

done:    5 (the modal's `enter` now jumps into the tree, and `t` marks a
         bit), 6 (the 「権限で強調」 select and the `<details>` under the tree
         replace the tab), 16 (the TUI tree's ID cell carries `◆` and the tier
         mark), 23 (`tierMark` / `tierClass` on the snapshot task row), 24 (D22:
         the tree marks cover ended tasks while the audit row counts live ones
         by default; both written down as different questions), 31 (a task with
         no granular bit gets no mark at all, not `弱0`), 32 (see below), 34
         (the tree's ID and Repo widths changed, and the mark title is set
         through `swapColumnsAndRebuild`), 34a, 35, 37, 39
omitted: 11 / 12 — no tier mark on `ls --tree`. Every row already prints its
         full `caps=`, and `caps audit --cap` is the one-bit view (spec D18,
         CLI row).
         36 — grepped: no agent-facing sentence names the tab or the old
         label.
missed:  —

**32 caught a mirror in the spec before any code existed.** The first draft
of Amendment 2 had the page fetch a `{bit: tier}` table and work out each
node's strongest tier and count in JS. That is a second copy of
`cli.TierMark`. Now the mark arrives rendered on the snapshot row, and the
holder's scope text arrives as `scope_text`, so the page composes neither.

**The live run found a layout defect no item asks about.** The tier mark sat
over the end of the node's id label. Moving it right of the ring fixed it, and
a bounding-box check counted zero overlaps afterwards. This is the third note
in this log of a property of the render that no item interrogates: the
centred chat, the counting-down rate, and now this overlap.

### 2026-10-22 (pre-landing) — authority provenance on every task (`auth=`)
done:    11 (`auth=` on every row, `unknown` included), 12 / 14 (five
         `authority_*` fields through the shared `taskJSON`), 17 (TUI `d`
         popup line), 21 (WebUI task sheet line), 23 (`authority` on the
         snapshot task, rendered in Go), 24 (every authority write path has a
         stated source — create / caps set / cascade / resume-with-regrant /
         reparent — and a resume that keeps writes nothing), 28 (WAL keys on
         task_created / task_caps_changed / task_parent_changed, legacy replays
         as `unknown`), 31, 32 (one `cli.AuthorityLabel` for every surface), 35,
         36, 39
omitted: 13 — `whoami` is not a Phase 2 surface in the spec.
         16 — the TUI task table is width-bound; the popup carries it.
         20 — the WebUI row meta is crowded; the sheet carries it.
         22 — nothing edits provenance, so there is no dialog to prefill.
missed:  —

**36 fired where the plan did not look.** The plan's walk expectation listed 35
and not 36. `supervising-workers` spells out the `ls --json` vocabulary field by
field, so five new fields made that sentence stale. Walking the item caught it.

### 2026-10-22 (pre-landing) — delegation bound (`--delegate-caps` / `--delegate-scope`)
done:    1 (spawnFlags + caps set + caps set-defaults / scope rows), 2 (both
         flags in spawnRules' --exact conflicts; caps set AtLeastOne widened to
         four flags), 5 (TUI picker: a delegation section of the same row kinds,
         own controls now one embedded pickerScope), 6 (WebUI: buildScopeControls
         for compose + re-grant), 8 (bridge: boundFromOpts on submit / open,
         setCaps halves, parseAuthority decomposes the bound), 9 (TUI
         sessionDelegate*, WebUI spawnDeleg), 11, 12 / 14 (`delegate_caps` /
         `delegate_scope` on the shared taskJSON), 13 (both branches; operator
         from the wire), 15 (DELEGATION section in WriteCaps), 17, 19 (n/a in
         effect: picker task rows name tasks, not bounds), 20, 21, 22 / 23
         (eight raw keys incl. delegateScopeExcludeSelf), 24 (fresh writes all
         halves; resume each behind its bit; exact refuses both; caps set writes
         either; cascade clamps the bound ONLY when the call writes one — D19),
         25 (two presence bits per request), 26 (TUI `r`/`R`/`u`/`U` and the
         WebUI caps-on-resume checkbox never re-grant the bound; pinned in
         tui/delegation_test.go and live), 27 (SessionOpts / SetCapsOpts /
         Authority.opts), 28 (seven WAL keys on task_created + every
         task_caps_changed; legacy replays as the default bound), 28a (5
         SessionOpts literals, 4 SetCapsOpts literals — each sets the bound or
         is a zero-value fresh submit), 29 (see below), 30, 31 (default printed:
         `delegate=none delegate-scope=subtree`), 32 (cli.ScopeLabel /
         harness.scopeSpec only), 33, 34a (same control kinds, built on
         `toggle`, 390px checked), 35, 36 (embed + both mirrors), 37 (spec
         Amendment section), 39 (spec Surfaces table walked row by row)
omitted: 16 — the TUI task table is width-bound; the spec omits it, the `d`
         popup carries the bound.
n/a:     3, 4 (no new key), 7 (no new verb path), 10, 18 / 18a (task field,
         not a runner one), 34 (no column set changed), 38 (not a screen
         property); S1–S6 — no agent preset, launch argv or agent env changed.
missed:  29 — DoSetCaps' result line named `caps=` / `scope=` only, so a
         bound-only TUI re-grant printed an empty summary. Found by walking 29,
         fixed with setCapsSummary + TestSetCapsSummaryNamesTheBound.

**The consumers guard did 28a's job across tasks.** `cli/verb`'s
TestEverySurfaceReadsEveryActionField went red the moment the CLI declared the
flags, naming each surface that did not yet read them, and stayed red until the
TUI did — the plan had put the TUI two tasks later.

### 2026-10-22 (pre-landing) — visualizer Phase 3: `caps reach` + the tree's reach mode
done:    1 (`caps reach` row, CLI|TUI|WebUI, `--json` CLI|WebUI with reason), 2
         (`--cap` one bit, in Validate), 6 (task sheet 「🎯 到達範囲を見る」, the
         reach selector replacing 権限で強調), 7 (WebUIDispatch capsReachText,
         main.js `caps reach` case), 8 (bridges capsReachText / reachOf), 10, 23
         (snapshot node `wider`), 29 (banner names the task and the entry), 30
         (report → command output), 31 (`see +0`, `act 0` printed), 32 (one
         `cli.WiderLine` for the report and the tooltip; one report writer for
         three command lines), 34a (a `<select>` like the one it replaces), 35
         (README: section + the TUI cmdline verb list), 36 (skill + mirrors), 37
         (spec "As implemented"; V19 overtaken), 39
n/a:     3–5 (no TUI key or picker: the TUI's form is the text, V12), 9, 11–22
         (no new task field; `wider` is derived per draw), 24–28a (no request
         field), 33, 34, 38; 15 — `caps reach` needs no capability, so no bit's
         CapDescription gains a verb; S1–S6 — no agent launch change.
missed:  — (the live run, not the walk, found `spawn` listed as reaching tasks;
         fixed with cli.ReachBits before landing)

### 2026-10-22 (pre-landing) — visualizer Phase 4: `caps what-if` + the tree's what-if overlay
done:    1 (`caps what-if` row, CLI|TUI|WebUI, `--json` CLI|WebUI with reason), 2
         (Exclusive: spawn vs cascade/parent flags, parent flags vs every
         authority flag; AtLeastOne; Validate: `--parent ""`, a re-grant's
         `--scope-for` without `--scope`), 6 (sheet 「🔮 もし…」, dialog
         「もし（送らない）」 and 「仮の子を置く」), 7 (WebUIDispatch capsWhatIfText,
         main.js `caps what-if` case), 8 (bridges capsWhatIfText / whatIf, both
         parsing the request through ParseCmdCapsWhatIf), 10, 24 (`--caps` /
         `--scope` / bound: omitted = keep on a re-grant, none / subtree on a
         spawn — in each Help), 25 (a re-grant's halves are pointers), 27 (one
         cli.WhatIfChange for CLI, TUI and wasm), 29 (diff lines name the task and
         the change; `nothing changes`), 30 (CLI stdout / TUI cmdresult / WebUI
         panel + command output), 32 (WhatIfCommand through CapsLabel /
         ScopeLabel / OverridesLabel, TestWhatIfCommandRoundTrips parses it back
         through caps set and caps set-parent), 33 (no flag ignored: the
         exclusions refuse), 34a (the dialog's own chips / radios / checklists; the
         phantom is a checkbox; 390px checked), 35, 36 (skill + mirrors), 37
         (spec "As implemented"), 39 (Surfaces rows for Phase 4 checked: dialog +
         sheet, three command lines, skill row widened to 3–4)
n/a:     3–5 (no TUI key or picker, V12), 9 and 26 — a spawn what-if models a
         spawn BY A TASK, whose CLI has no session defaults; the dialog's phantom
         requests what the dialog shows, 11–23 (no task field), 15 (`caps what-if`
         needs no capability), 28, 28a (the what-if builds no request), 31, 34,
         38, S1–S6
missed:  — (the live run found the R+10 ring running into the node's labels; set to
         reach mode's R+6 before landing)

### 2026-10-25 (pre-landing) — IP link forwarding, stage 1 (`forward --ip`, TUI `L`, `forward_link`)

Spec `2026-10-25-ip-link-forward-design.md`, plan Appendix A (walked BEFORE
implementation, on time) and the item 39 walk at the end. A new forward shape,
a capability bit, a verb option, a TUI key, and datagram records on the taps.

done:    1 (`ip` / `ip-peer` on `forward`'s row), 2 (Exclusive with L/R/W,
         Requires both ways, ip in AtLeastOne), 4 (`L` + its binding row), 5
         (`PortForwardModal`'s `ForwardLink` mode), 15 (`forward_link` in
         `GrantableCaps`, `CapDescription`, `capAuditTable`), 24 (a link row on
         every other path: kill via `forwardCapFor`, tap, workspace save
         refused, listing), 25, 27 (`registerForward` funnel shared by -L/-R and
         the link), 28a (`RegisterPortForwardRequest{` once;
         `RunnerOpenPortForwardRequest{` three times, one carries the link), 29,
         30, 31 (`conns=` omitted on link rows by direction, never by value),
         32 (one parser for the CLI flags and the TUI line), 33, 35, 36 (embed
         + BOTH mirrors — the plan named one), 37 (spec Amendment 1), 39
omitted: 6 (a browser opens no tun; listing and kill already on the WebUI)
n/a:     3 (verb is CmdlineSurfaces CLI), 7, 8, 9, 11–23 (no task field — the
         forward listing surfaces were walked under 31/39), 26, 28 (forwards
         are in memory), 34 (no column set change), 34a, 38, S1–S6
missed:  —

**The executable guards did the catching again.** `TestPortForwardInfoMapsEveryField`
went red the moment the schema gained the `if protocol == ip` arm — before any
server code — which pulled the listing change one task earlier than planned;
`TestAuditOrderIsStrongFirstAndComplete` and the scope-completeness table each
named the new bit. Same shape as the forward-tap entry's note.

**What no item asked and netem-lab answered:** a runner process killed and
started again is a NEW RunnerID, so the server's identity takeover never fires
and the link's far end is noticed only by the GC, ~60 s later (measured 61 s).
The spec had said the reconnect bounds it. Not a surface question; recorded so
a second "this path assumes the same process came back" can be counted against
it.

### 2026-10-25 — sandbox wrapper defaults: proxy firewall, proxy log to a file, mount auth

`agent-in-podman.sh` only (no UI field, no verb), so S1–S6 is the walk; 1–39
fired only for the docs.

done:    S3 (token auth opt-in via `--token-auth`; the agent-table comment says
         which agents error on it), S4 (`A_DOMAINS` / `A_FW_ENV` now apply to
         every task that does not pass `--no-firewall` — a missing domain fails
         closed by default, named in the proxy log), S5 (the default mode now
         depends on parsing `HARNESS_SERVER_CID`; a real-podman run printed the
         one-port carve-out), S6 (sandbox README, runner-up.md; probe.sh's
         egress control comment), 35, 37 (spec Amendment 1)
n/a:     S1 (no preset change), S2, 1–34a, 36, 38, 39
missed:  —

**No upgrade step**: the presets point at the wrapper script, and every task
execs it fresh, so a running slot picks up the new defaults with its next task —
the opposite of a bin rename, which S6 warns about.

### 2026-10-26 (pre-landing) — `--history-window`: a container sees only its own task's conversations

Spec `2026-10-26-sandbox-history-window-design.md`. A wrapper flag that
changes what an agent's config directory is in the container (claude, pi and
codex; refused for the rest), so S1–S6 is the walk. Also `--tz=local` on every
container, found by a gate.

done:    S3 (new table fields — `A_HISTORY`, `A_HISTORY_STORE`, `history_name`,
         `A_HISTORY_NAME_MAX`, `A_HISTORY_ROOTS`, `A_HISTORY_ROOT_FILES`,
         `A_CRED_FILES`, `A_RO_CONFIG`, `A_RO_DIRS`, `A_SHARED_DIRS`,
         `A_HISTORY_SEED` — all inside the `case "$AGENT"` arms, so no per-agent
         `case` appears outside the table), S5 (`SANDBOX_HISTORY` is not a
         `HARNESS_*` name, so it is set explicitly on `podman run` rather than
         forwarded by prefix; the wrapper reads `HARNESS_TASK_ID` itself for the
         codex per-task directory), S6 (sandbox README: a History window
         section, `config_history` under Verifying, the codex storage checks
         and the operator's after-update step; `probe.sh`: `config_history`
         and a `window-root` reading of `config_auth`), 24 (the flag's meaning
         per path is written down: per-task `--agent-arg` only; a slot's
         `--agent-args` reaches the default profile; a plain resume drops it
         and runs shared, `--exact` keeps it), 33 (every refusal exits 2 with
         its reason and starts no container — driven against real podman), 35,
         37 (spec §4 rows 16–20 and the §11 results), 39 (the spec's §11/§12
         gates, each driven live through the wrapper with real model turns)
omitted: S1 — no `sandbox-*-window` preset, by the operator's decision (spec §4
         row 16). runner-up.md gains nothing for the same reason.
n/a:     S2 (no agent added or renamed), S4 (no domain or firewall-only env
         change), 1–23, 25–32, 34–34a, 36, 38 (no verb, flag on a `cli/verb`
         row, wire field, task field or UI control — the flag is the wrapper's
         own argv, reached through the existing per-task args field on all
         three UIs).
missed:  —

**S6's verifier half fired twice during the gates, both times as a probe that
would have misreported.** First, `config_auth`'s pattern matches the config
mount point, and under the window that point IS a bind mount — of the per-run
temp root — so it would have read `mount (host config …)` for a container that
has no host config at all; it now checks mountinfo's root field. Second, the
first window run listed TWO conversation directories for claude, which reads as
a leak: the second was claude's auto-memory directory for the repo root,
created inside the ephemeral root on the first turn. Each entry is now marked
`(host)` when it is a host bind mount, which separates the two without a
special case.

**What no item asked and the gates found, three times.** (1) The image runs in
UTC and codex files rollouts by local time, so a container's rollout sorted nine
hours behind the host's; fixed for every mode with `--tz=local`, because
sandboxed codex in the shared mode writes into the host store too. (2) The
host's `codex exec resume --last` trusts its SQLite row for the cwd and scans
files only on a miss, so a thread created in the container — linked into the
host store, never registered in its DB — was invisible to it; the reaper now
has the host's codex run its own scan-and-repair listing. (3) pi's helper
binary (`~/.pi/agent/bin/fd`) lives inside the config root the window replaces,
so pi warned `fd not found`. All three are "the agent keeps something beside its
history that the history depends on", which no S-item asks; S3 lists table
fields, not what an agent's state directory contains. Recorded for a second
instance to count against.

**The earlier S3 note this closes.** The 2026-09-30 stream-replay entry
recorded that the host-side adapter finds no transcript for a sandboxed claude
under token auth. With `--history-window --token-auth` the transcript is
written into the host's `projects/<enc>/` and the replay finds it.

### 2026-10-27 (pre-landing) — runner enrollment: `runner enroll / keys / unenroll`, key on runner and conn rows, the connect PSK removed

Spec `2026-10-27-runner-enrollment-design.md`, plan (walked in the plan,
BEFORE implementation, and the item 39 walk at the end against the spec's
Operator surfaces section). A verb family, a capability bit, two row fields,
and an env var the runner no longer hands agents.

done:    1 (three `VerbSpec`s, family `runner`), 2 (key / prefix checked by the
         client decode and the server's `invalid_key` — not in the
         declaration: its guards synthesise positionals), 7 (`WebUIDispatch`
         per verb + `main.js` `case "runner"`), 11, 12 (`key=` on both `ls`
         renderers; `key` / `key_label` / `legacy_auth` in `--json`), 15
         (`runner_enroll` in the audit order, `capAuditTable`, `CapDescription`),
         18 (detail `key:` line), 18a + 34 (a width-conditional `Key` column,
         built in `runnerColsFor` + `rebuild` together), 23 (wasm runner and
         conn maps), 24, 25, 29, 30, 31 (`runners=0`, `legacy runners=0`
         printed), 32 (one `cli.FormatRunner*` set; the wasm bridge returns
         its text), 33 (unenroll of a key in use refused without `--force`), 35,
         37 (spec Amendment), 39, S5 (`HARNESS_PSK` no longer handed to agents;
         `HARNESS_RUNNER_KEY_FILE` unset before spawning), S6 (sandbox docs and
         probe checked: no PSK, `~/.config/harness` not mounted)
omitted: 4, 6 (no key or button: rare administrative verbs, reached from the
         command line on every surface, like `server dial-runner`)
n/a:     3, 5, 8, 9, 10, 13 (cap names come from the enum), 14, 16, 17, 19–22,
         26–28a, 34a, 36 (no embedded skill named the connect PSK), 38, S1–S4
missed:  —

**The executable guards did the catching again**, five of them in Task 1:
`TestAuditOrderIsStrongFirstAndComplete`, the tier table, `TestCapabilityBits`,
`TestToRunnerInfoMapsEveryField` and the scope / cap completeness pair each
named the new bit, kind or field before any handler existed. The verb table's
`TestExamplesParse` / `TestUsagePositionalsParse` /
`TestEveryDeclaredFlagIsReadByItsBuild` then refused a hex `Validate` on the
declarations, which is why item 2 lands in the client and the server here.

### 2026-10-29 (pre-landing) — workspace: keep one forward (`w`, start-modal Tab, `workspace forward add/rm`), the picker writes what it shows

Spec `2026-08-24-workspace-startup-config-design.md` fifth-round amendment,
plan `2026-10-29-workspace-keep-forward.md`. A verb pair, two TUI keys, a
forwards-pane column, and a file-semantics change (`Merge` takes the caller's
decisions; saves add forwards and never remove them).

done:    1 (two `VerbSpec`s under `workspace forward`), 2 (`AtLeastOne` -L/-R),
         4 (`modalKeys.ForwardKeep = "w"`; the disjointness test stayed green),
         5 (forwards pane `w`; start modal Tab, not shown in link mode), 24
         (`-L`/`-R` mean "declare", not "start", here; the TUI form adopts only
         when <name> is the installed workspace — written in SurfaceNotes),
         29, 30, 31 (`ws` cell empty only when nothing is installed or the row
         cannot be written down — an existence gate), 32 (the start-modal value
         goes through `cli.PortForwardConfigSpec`, the save's renderer), 33
         (a bad -L/-R value errors), 34 (`ws` column unconditional, before
         origin), 35 (README Workspace config + cmdline verb lists), 37
omitted: 6, 7, 20–23 (WebUI: a browser has no `.harness/config` — the spec's
         Scope section), 11/12 (`forward ls` shows no `ws` column: a CLI process
         has no installed workspace to compare against)
n/a:     3, 8, 9, 10, 13–19, 25–28a, 34a, 36, 38, S1–S6
missed:  —

Item 39 (the spec's own Surfaces table) is walked at the end of the plan, after
the dummy-harness run.

### 2026-10-29 (pre-landing) — sandbox: user namespaces refused by default, `--allow-userns`

A wrapper control flag (reached through `--agent-arg`, no verb, no UI field) and
a default change in `agent-in-podman.sh`. Neither trigger names this shape
exactly: 1–39 is about verbs and fields, S1–S6 about agents. Both were walked,
because S6 is where the sandbox docs and `probe.sh` live.

done:    31 (the runner log line always prints `userns=deny|allow`), 33 (no
         profile file to derive from exits 2; never a silent start on podman's
         default), 35 (sandbox README security model + prerequisites, top-level
         README sandbox paragraph), 37 (generic-agent-sandbox spec Amendment 2),
         S6 (README, `.claude/commands/runner-up.md` wrapper-controls list,
         `probe.sh` `userns_create` line)
n/a:     1–30, 32, 34–36, 38, 39, S1–S5 (no agent-specific field; the profile
         applies to every agent alike)
missed:  —

### 2026-10-29 (pre-landing) — sandbox: pi's credential injected by default, `--inject-auth`

A wrapper control flag and a per-agent credential-mode change (S1–S6 trigger:
"credential mode"). 1–39 walked too, for the same reason as the userns entry.

done:    31 (the runner log line always prints `auth=inject`; `probe.sh`
         `config_credential` prints `key_in_readable_environs=0` rather than
         eliding a zero), 33 (injection outside the proxy mode, any two auth
         flags together, and every `inject_auth.py` refusal exit 2 naming
         `--mount-auth`; never a silent mount of the credential), 35 (sandbox
         README agent table, auth + new injection section, history-window
         table, probe text; top-level README sandbox paragraph), 37 (new spec
         2026-10-29-sandbox-credential-injection-design.md; generic-agent-sandbox
         Amendment 3), S3 (agent table gains A_INJECT / A_INJECT_CONFIG; pi no
         longer stated mount-auth only), S4 (injection needs the proxy mode;
         A_DOMAINS unchanged — the proxy uid dials the upstream, not the
         agent), S6 (README, runner-up.md wrapper controls + sandbox-pi
         paragraph, probe.sh config_credential)
n/a:     1–30, 32, 34–36, 38, 39 (no verb, field or UI; the flag rides
         --agent-arg text), S1 (preset unchanged: the default lives in the
         wrapper's table, so no agentArgs change), S2 (no new agent or
         symlink), S5 (no HARNESS_* or CID change; SANDBOX_INJECT_* are set
         by the wrapper itself)
missed:  —

### 2026-10-29 (pre-landing) — sandbox: claude's credential injected through a host relay

Continuation of the pi injection walk (same day): a second agent's credential
mode, so S1–S6 again, plus 1–39 for the new wrapper behaviour.

done:    31 (`auth=inject` always printed; `probe.sh` adds
         `relay_socket=reachable|unreachable` only when a relay is declared —
         gated on existence, not value), 33 (relay binary or host claude
         missing, an unreadable login, a relay that does not start, and
         injection outside the proxy mode all exit 2 naming `--mount-auth`;
         a new wrapper on the old image fails closed in the entrypoint), 35
         (sandbox README agent table, prerequisites, security model,
         authentication, history-window table, injection section rewritten
         for both agents; top-level README sandbox paragraph), 37 (injection
         spec Amendment 1, generic-agent-sandbox Amendment 4, history-window
         Amendment 1), S3 (claude table entry: A_INJECT_VIA=relay and its
         fields), S4 (injection needs the proxy mode; A_DOMAINS unchanged),
         S6 (README, runner-up.md, probe.sh relay_socket)
omitted: 24 for `/model`'s "saved as your default": on the host it persists;
         in the container it lands in a per-run copy — carried back for
         `model`/`modelSettings` only (config_sync.py), other keys discarded,
         stated in the README
n/a:     1–23, 25–30, 32, 34–36, 38, 39 (no verb, field or UI), S1 (preset
         unchanged; the default lives in the wrapper table), S2 (no new agent),
         S5 (no HARNESS_* or CID change)
missed:  — (the previous walk's S6 missed the upstream smoke: pi's new default
         made `check_codex_release.py --smoke` exit 2 under its `--no-firewall`;
         found in this change, fixed by passing `--mount-auth` there)

### 2026-10-29 (pre-landing) — sandbox: `--allow-domain`, and no API hosts on an injected agent's allowlist

A new wrapper control flag (per task via --agent-arg) and an egress change for
the two injected agents (S4 trigger: endpoint domains).

done:    24 (the flag per path: proxy mode merges it, ip mode resolves it,
         --no-firewall ignores it with a warning; a plain resume drops it,
         --exact keeps it — stated in the README), 31 (`allow+=` in the
         runner log line only when the task added hosts — existence-gated;
         probe.sh prints the agent's whole list, `agent_domains=` empty when
         empty), 33 (empty or non-host-name values exit 2), 35 (sandbox README
         network section and pi paragraph; top-level README), 37 (injection
         spec Amendment 2, generic-agent-sandbox Amendment 5), S4 (injected
         agents' A_DOMAINS dropped; measured with no DENY, one-shot and
         interactive, both agents), S6 (README, runner-up.md wrapper controls,
         probe.sh config_firewall)
n/a:     1–23, 25–30, 32, 34–36, 38, 39 (no verb or UI; the flag rides
         --agent-arg text), S1, S2, S3 (no table entry changed), S5
missed:  —

### 2026-10-29 (pre-landing) — sandbox: `--no-default-domains`

A continuation of the `--allow-domain` walk, one commit later: re-asked the
items that walk marked `done` of the new flag.

done:    24 (per path: proxy mode skips defaultAllow, ip mode skips the GitHub
         ranges and npm/PyPI, --no-firewall ignores it with a warning; resume
         as for every --agent-arg), 31 (`default-domains=off` only when set;
         probe.sh prints `shared_defaults=on|off` always), 33 (ignored only
         with a warning, under --no-firewall), 35 (sandbox README network
         section), 37 (injection spec Amendment 3), S4 (measured both modes),
         S6 (README, runner-up.md, probe.sh)
n/a:     1–23, 25–30, 32, 34–36, 38, 39, S1, S2, S3, S5
missed:  —

### 2026-10-30 (pre-landing) — capability `board_persist`

done:    15 (`cli/verb/caps.go`: ordering list, `CapDescription`,
         `capAuditTable` TierMid/ScopeNone — the TUI picker and WebUI chips
         enumerate `GrantableCaps`, pinned by `TestGrantableCapsCoversEveryBitOfAll`),
         28 (WAL keeps the stored number: an old `all` replays without the
         bit — `TestWALReplay_OldAllMaskLacksBoardPersist`), 35 (README
         capability enumeration), 37 (spec §3.6)
n/a:     1–14, 16–27, 29–34, 36, 38, 39 (a bit, not a verb or a field; the
         verb that uses it is walked with Task 5–7 of the retention plan),
         S1–S6
missed:  —

### 2026-10-30 (pre-landing) — `board retain` verb, `board topics` retention columns, `board read --limit/--before`

done:    1 (`cli/verb/table.go`: `board retain` row, Exclusive+AtLeastOne
         ttl/clear; `board read` --limit/--before with a Requires rule),
         2 (cross-flag rules in the declaration), 4 (TUI `t` on a topic —
         `k` rejected by TestModalKeysDoNotShadowScrolling), 6 (WebUI
         `#board-retain-btn` in the topic detail header; prompt, parsed in Go
         via `harness.boardRetain` → `cli.ParseRetainTTL`), 8 (wasm
         `harnessBoardRetain`), 15 (`CapDescription` names `board retain`),
         23 (wasm `boardTopics` carries retain/retainBy/diskBytes), 29 (result
         lines name the topic and the period on all three), 30 (WebUI
         `appendCmdOutput`; TUI status after refresh), 31 (retention shown
         only on a retained topic — existence-gated, the subject is whether it
         is retained), 32 (one `--ttl` parser, `cli.ParseRetainTTL`, used by
         CLI, TUI and the wasm bridge), 33 (bad --ttl errors on every
         surface), 36 (skill text, Task 8), 37 (spec), 39 (spec §3.1
         surfaces: CLI/TUI/WebUI show retain/by/disk and set/clear — all
         three built)
omitted: `board read` paging on TUI/WebUI — their message views read the
         ring as before; paging into a disk log is CLI-only for now (spec
         D11 puts paging on the operator face; the panes did not get a
         pager). 7 n/a: board verbs are CmdlineSurfaces CLI only.
n/a:     3, 5, 9–14, 16–22, 24–28, 28a, 34, 34a (no form), 35, 38, S1–S6
missed:  34a's corollary (found in a live Playwright check the same day, after
         landing): Retain was pressable on chat.* topics, which the server
         always refuses — now disabled with the reason, and the TUI's `t`
         says why instead of opening the editor, both via
         agentboard.Retainable. Also missed at that walk: the 390px row
         overflowed (the meta span is nowrap and retain= made it 543px), and
         Retain's result went only to #cmd-output, which is hidden on the
         Board tab — so the press had no visible answer. "n/a (no form)" on
         34a was the wrong reading: a control that can only be refused is
         the item's subject whether or not there is a form.

### 2026-10-31 (pre-landing) — open a board topic by name (TUI `o`, WebUI input)

done:    4 (TUI `o` on the topic list; `t` in the message view retains the
         open topic), 6 (WebUI `#board-open-form` above the list, hidden in
         the detail and Chains views), 30 (the topic opens — the view itself
         is the answer), 34a (a text input, as the CLI's topic argument; no
         neighbouring control expresses a free name), 37 (spec §3.1),
         and checked live at 1280 and 390px (Playwright, dummy harness)
n/a:     1–3, 5, 7–29, 31–36, 38, 39, S1–S6 (no new verb or request field:
         it reads with board_read and sends with board_send as before)
missed:  —

### 2026-10-31 (pre-landing) — separate unretain control (WebUI button, TUI `T`)

done:    4 (TUI `T`, footer hint only on a retained topic, in the list and
         the message view), 6 (WebUI 保持を解除 beside ⏳, shown only while
         retained; ⏳ reads 期間を変更 then), 8 (bridge boardUnretain), 29/30
         (result lines and the header refresh), 31 (both controls gated on the
         topic BEING retained), 33 (the period editors refuse `clear` with the
         reason), 34a (a button for an action, not a word in a text box), 37
         (spec §3.1); driven live in both — Playwright 1280/390 and
         harness-tui in a dummy PTY
missed:  —

### 2026-10-31 (pre-landing) — retention expiry (`until=`)

done:    11/12-equivalent for board topics (CLI line `until=`, `--json`
         `retain_until`), 16 (TUI Retain cell, plus a full line for the
         highlighted retained topic: at 80 columns the cell is cut right
         after `until=2026-`, which the live PTY run showed), 20/21 (WebUI row
         and detail header), 23 (wasm `retainUntilMs`), 31 (forever prints no
         until — the subject is "when does it end", and forever has no end),
         32 (one spelling: `cli.TopicRetention.Summary`/`UntilLabel`; the
         page formats through `boardTimeLabel`), 37 (spec); live: CLI,
         Playwright 1280/390 (a send moved until= 17:37:13 → 17:37:38),
         harness-tui in a dummy PTY at 200/100/80 columns
missed:  —

### 2026-10-31 (pre-landing) — capability rename `purge` → `board_purge` (0x800 kept)

done:    15 (`caps` catalog lists board_purge 0x800; `CapDescription` text),
         28 (WAL stores the number: no record migrates, as for
         exec_attach→exec_control and info_global→board_observe), 35 (README
         capability lists and gating sentences), 36 (harness-cli,
         supervising-workers, harness-cli-from-a-tool skills, all three
         mirrors), help notes `(cap: board_purge)` on six board verbs
omitted: no alias for the old name (the two earlier renames kept none);
         `--caps …,purge` now fails with the valid-name list. The
         RetractedBy value `purge_cap` (board read's `by=purge_cap:`) still
         carries the old word — a display rename, left for its own change.
n/a:     the rest; TUI/WebUI pickers enumerate the enum
missed:  —

### 2026-11-02 (pre-landing) — board flush and archives (7 kinds, `ring_floor`)

done:    1 (table.go: board flush / archive / archives, `--archive` on board
         read / purge and agent read / purge, agent archives), 2 (ExactlyOne
         topic|archive, `--in-reply-to` refused with `--archive`), 4/5 (TUI
         board modal F / A / v, archive list mode, read-only archive view),
         6 (WebUI ⇣ Flush, 🗄 Archive, アーカイブ一覧, 🗄 Archives, archive
         view with delete), 15 (CapDescription for board_persist,
         board_observe, board_purge name the new verbs — caught by this
         walk, not before), 23 (wasm boardTopics `retainFlushed`, five new
         bridge calls), 24 (`--limit` defaults 64 with `--archive`, 0 = ring
         without; `--seq` omitted = whole archive, as for a topic), 29/30
         (results name topic / archive id and through-seq; WebUI to
         appendCmdOutput and the detail status line), 31 (`flushed≤` gated
         on a flush having happened, not on a value), 35 (README agent verb
         list), 36 (harness-cli skill, both mirrors), 37 (spec §4–§6 record
         the decided kinds, id form and CLI shapes), 39 (spec §4.4: the TUI
         table cell lacked `flushed≤` while CLI / WebUI / the TUI selection
         line had it — caught by this walk); live: dummy harness across a
         deliberate server restart, caps=none bash task for the agent face,
         netem-lab UDP (20 archive rows, 64 message rows), harness-tui in a
         dummy PTY, Playwright 1280/390
omitted: 7 (board verbs are CLI-cmdline only, as every board sub-verb);
         32 — `boardRetainMeta` in JS stays a mirror of
         `TopicRetention.Summary` (pre-existing), now carrying `flushed≤` too
n/a:     the rest; no task/runner field, no spawn option, no column-set change
missed:  —

### 2026-11-03 (pre-landing) — `caps reach --tree`

done:    1 (table.go: `--tree` flag, Exclusive tree|json as on `ls`), 7/8
         (WebUI `caps reach` case passes `tree`; wasm `capsReachText({tree})`
         — cmd_test.mjs pins both shapes), 10 (one renderer:
         `cli.WriteReachReport(…, cli.ReachTree)` on CLI / TUI / wasm), 31
         (`act=` / `see=` / `delegate=` printed on every row, `none` / `no`
         included — a creator drawn only to carry the tree reads all-none
         rather than eliding), 33 (`--tree --json` errors, exit 1), 35
         (README caps reach section + sample), 37 (authority-visualizer spec:
         V22 + Amendment, Surfaces row), 39 (that row checked against the
         three dispatchers); live: dummy harness, 3-level tree via
         `caps set-parent`, argv spelling from the help line
omitted: 36 — supervising-workers names `caps reach <own id>` as a pre-spawn
         check; `--tree` adds identification, not a new step, so the skill
         is unchanged. Live TUI / WebUI runs: covered by tui
         `TestCapsReachTree` and cmd_test.mjs at the dispatch layer, not by a
         PTY or Playwright run
n/a:     the rest; no task/runner field, no spawn option, no column-set change
missed:  —

### 2026-11-03 (pre-landing) — `--json` on the JSON-only agent verbs

done:    1 (table.go: `agentJSONEitherWay()` on inbox / wait / topics /
         archives / subscriptions / contacts / retained / read; inbox's old
         Help "JSON Lines instead of text" was false — `inbox.go` discards
         it), 24 (one meaning on every path: no-op, said in the Help), 33
         (accepted-and-ignored is stated, not silent — `session ls`
         precedent; `TestAgentJSONOnlyVerbsAcceptJSONAndSaySo` pins Help +
         parse + build); live: worktree `bin/harness-cli` against the real
         board, `agent subscriptions|contacts|inbox|read … --json` exit 0
omitted: 36 — the skill already says these emit JSON Lines; accepting a
         flag that changes nothing adds no step to teach
n/a:     the rest; CLI-only verbs (NoModalSurface), no field, no output change
missed:  —

### 2026-11-04 (pre-landing) — `runner dial add / ls / rm`, `runner kick`

done:    1 (table.go: four rows, `--key` Required, `--json` CLI-only with
         the `runner keys` SurfaceReason), 2 (`--key` required in the
         declaration; candidate and id parsing in shared `cli.SplitCandidates`
         / `cli.ParseDialID`, called by all three surfaces), 7
         (WebUIDispatch on all four; main.js `case "runner"` routes `dial` on
         `b.path[2]`), 10 (every surface prints `cli.FormatRunnerDial*` /
         `FormatRunnerKick`), 15 (caps.go: runner_admin names the dial verbs,
         runner_enroll names kick; `TestCapDescriptionNamesDialAndKick`), 24
         (`--force` means "end its tasks" on kick as on unenroll; `dial rm`
         deliberately does not disconnect, said in Notes and the result
         line), 28 (records persist in `runner-dials.json`, not the WAL — no
         task field), 29 (`dial <id> added: …`, `kicked <id8> <host>: …`), 30
         (TUI cmdresult via `appendRunnerKeyResult`; WebUI command output),
         31 (`records=0`, `removed 0 dial record(s)`, runner=- only when there
         is none), 32 (one `FormatDialID`/`ParseDialID` pair), 33 (missing
         `--key`, malformed id, bad candidate list all error), 35 (README:
         new "Dial records and runner kick" section, enrollment paragraph,
         TUI cmdline verb list)
omitted: 3/4/5/6 — no key, button or picker (spec D19: administrative verbs,
         like `runner enroll` / `server dial-runner`; NoModalSurface says so);
         36 — no agent skill describes runner enrollment or reverse dial
         today, so there is no text to extend; 37/39 — the spec amendment and
         the Surfaces-table check are the last step of the feature, not of
         this commit
n/a:     the rest; no task field, no spawn option. The runner-row `link`
         field is the next commit's walk.
missed:  —

### 2026-11-04 (pre-landing, continuation) — `RunnerInfo.link` on runner rows

done:    11 (`ls` rows, BOTH renderers — renderList and renderListTree carry
         the same format string; `link=` after `key=`), 12 (`ls --json`:
         `link` enum name, `link_record` 8 hex / "", `link_via` 32 hex / ""),
         18 (`formatRunnerDetail`: `link:` at every width, the relay's full
         identity for via), 18a (`Link` column from 120 cells before Roots;
         `TestRunnerTableLinkColumnFrom120` walks 200→119→120→60→200 with
         the cell count checked against the columns), 23 (wasm runner map:
         `link` display string + `linkKind` / `linkRecord` / `linkVia` raw),
         31 (link is printed for every runner — it always has one; the two
         id fields are "" when the link kind has none, absence not value),
         32 (`cli.RunnerLinkStr` is the only formatter: ls, TUI, wasm), 34
         (the column set varies with width: goes through
         `swapColumnsAndRebuild`, as Key does); WebUI runner row meta
         `link=` (cmd_test.mjs runnerRowModel cases)
omitted: 16/17/19/20/21 — task surfaces; a link is a runner's, and a task
         row joins its runner by id already
n/a:     13 (whoami describes the caller), 14 (session ls lists sessions),
         22 (no dialog edits it), the rest
missed:  —

### 2026-11-04 (pre-landing, end of feature) — dial records / kick / link: items 37, 39

done:    37 (spec Amendment A1–A7, rows D4/D13/D20/D22 marked, §5 TUI row
         rewritten), 39 (spec §5 walked row by row against the code: verb
         rows, wasm bridge, omitted buttons, `runner dial ls`, ls rows+json,
         TUI table, TUI detail, WebUI rows, wasm snapshot, caps catalog,
         unenroll output, README, agent skills — all as stated); live:
         dummy harness, TUI in a PTY at 270 and 200 columns + detail popup +
         typed `runner dial ls`, WebUI at 1280 and 390 via Playwright
missed:  18a — the first `Link` column (12 wide, from 120) truncated
         `dial:2aaa3b9a` to `dial:2aaa…`; caught only by the live TUI run,
         because the table test asserted the cell VALUE, never the column's
         width against it. Fixed: 13 wide from a measured 129, and the test
         now checks the widest value fits

### 2026-11-05 — `harness-cli skill`: --files, <file>, --extract, -f

A skill's files beside SKILL.md were unreachable where no worktree received
them; the verb gains three ways to them. CLI-only by declaration (the row's
`NoModalSurface` survey still holds: no TUI action or WebUI element reaches
`skill`).

done:    1 (`cli/verb/table.go` row: second Optional positional `file`, flags
         files/extract/force, Exclusive list×files, list×extract,
         files×extract, Requires force→extract), 2 (the cross-flag rules
         live in the declaration; `<file>` with --files/--extract stays in
         the handler because a Rule naming a positional counts ANY
         positional as given — tried, refused `skill <name> --files`), 10
         (stdout + exit code; --extract prints the paths it wrote), 24
         (`skill ls` takes none of the new flags; no env ladder), 29
         (errors name the skill and the file, a missing file lists the
         skill's files), 33 (-f without --extract, `<file>` with --files,
         and the exclusive pairs all error), 36 (harness-cli and
         running-parallel-workers SKILL.md, mirrored)
omitted: 35 (README's one `harness-cli skill` line is about
         --agentskills-dir; the verb's reference is the harness-cli skill
         and its --help), 37/39 (no spec: a CLI-only addition, described in
         the commit)
missed:  —

### 2026-11-08 — `session await-idle --signal` and the fire's readings

A request enum (`signal`), four response fields (`fired_by`, `lifecycle`,
`program_state`, `program_kind`) and a watcher-row field (`signal`). Spec
`2026-11-08-await-idle-signal-design.md`.

done:    1 (`cli/verb/table.go` flag with OneOf; CLI/TUI/WebUI parse it), 7
         (no new path: `session await-idle` already dispatches `awaitIdle`),
         8 (`harness.awaitIdle` reads `signal`, returns the readings and
         `firedDetail`), 12 (watcher `ls --json` carries `signal`), 23 (wasm
         snapshot and list rows carry `signal` + `waits_for`), 24 (one path:
         the arm; the same meaning under reply/notify/board; no env ladder),
         25 (zero = quiet = the default, deliberately), 27 (one request
         builder, `Client.AwaitIdle`, signal positional so the compiler found
         all three callers), 28a (`grep AwaitIdleRequest{` = 1 site), 29/30
         (TUI cmdresult and WebUI cmdline name the task and the leg/state),
         31 (found: the quiet signal was the one value left unnamed in the
         TUI modal and WebUI list — every cell names it now), 32 (found: the
         condition cell was spelled in Go AND JS; now `cli.AwaitWatcherWaitsFor`
         over the bridge, as `cli.AwaitIdleFiredDetail` is for the fire), 33
         (OneOf refuses an unknown word on every cmdline; the bridge refuses
         one too), 35 (README await-idle block), 36 (supervising-workers,
         mirrored), 37 (spec Amendment A1 for 31/32), 39 (spec Surfaces table
         walked row by row against the code)
omitted: 4/6 (TUI `w`/`W`, WebUI button, grid bell, task sheet keep the
         default signal — spec D15: choosing one is a command-line act)
missed:  —

### 2026-11-08 — watch picker: `w`/`W` and 🔔 choose the signal, await-progress folded in

Continuation of the `--signal` walk above (a new walk, per the rule): spec
D15 reversed (Amendment A2). TUI `w`/`W` open `WatchPicker` (five choices);
`m`/`M` removed. WebUI 🔔/📝 merged into one menu (`#watch-modal`) on the
terminal tab, the grid cells and the task sheet.

done:    3/4 (`w`/`W` rows; `m`/`M` rows removed — keys_test and the
         overlay-coverage guard both fired and were answered), 5 (new
         `WatchPicker`, ForwardPicker-shaped: digit / ↑↓ Enter / Esc; named by
         both verbs' ModalSurfaces), 6 (one 🔔 通知… button, grid 🔔 and one
         sheet item all open the same dialog; picker-modal shaped), 7 (no new
         path; ModalSurfaces repointed from the removed button/handler), 29/30
         (TUI cmdresult "watching for <signal>", WebUI appendCmdOutput naming
         the verb, task and choice), 34a (the menu is buttons in a
         picker-modal dialog, like the runner picker beside it), 35 (README:
         the await-progress block and the TUI key list), 37 (spec Amendment
         A2, D15 struck), 39 (spec Surfaces rows for the keys and buttons
         struck and repointed)
omitted: 32 (the five choice KEYS are spelled in Go and JS: they are the
         AwaitIdleSignal wire words plus "progress", and a renamed signal key
         is refused loudly at the bridge by cli.ParseAwaitIdleSignal; the
         labels differ by language on purpose. The live-session predicate is
         duplicated too — `watchLive` / `watchChoices` — a drift there shows
         as a choice offered or missing, not a wrong arm)
missed:  —

### 2026-11-09 — `prune --force` removed (walk SKIPPED at the time)

An option REMOVED from a verb family (`380aba71`). No walk ran: removal read
as "less surface", and the trigger wording is "adding". What a walk would have
found, recorded after the fact: 1 (table row and examples), 5/6 none, 8 (the
wasm `harness.prune` opts lost `force`), 24 (the force path is gone; the age
sweep never had it), 33 (`--force` / `-f` now error on every cmdline instead
of being accepted — `TestParsePruneRefusesForce`, the differential corpus),
35 (README had no `prune --force`), 36 (supervising-workers, mirrored).
missed:  — (nothing found missing; the skip is the fact being recorded)

### 2026-11-09 — spawn limits: `spawn_depth`, `max_descendants`, `descendants`, `spawn_room`

Two request/grant fields on spawn, resume and `caps set`; three TaskInfo /
WhoAmI fields; one status. Spec `2026-11-09-spawn-limits-design.md`.

done:    1 (`--spawn-depth` / `--max-descendants` in `spawnFlags`, `caps set`,
         `caps set-defaults`, `scope`, `caps what-if`), 2 (exact conflicts;
         what-if refuses the limits without `--spawn`), 5 (TUI picker: a
         limits section, digits per rune in the batched-KeyRunes loop,
         backspace, space = unbounded/0), 6 (WebUI compose + re-grant
         `<details>` with two inputs), 9 (TUI `sessionSpawnDepth` /
         `sessionMaxDescendants`; WebUI `spawnLimits`, read by `sessionReq`),
         11 (`spawn-depth=… max-descendants=… descendants=…` on every row),
         12/14 (`spawn_depth` / `max_descendants` null-when-unbounded,
         `descendants`; `session ls` shares `newTaskJSON`), 13 (both branches,
         `room=`), 15 (SPAWN LIMITS section; `prune` description names what it
         does to limits), 17 (`spawn limits:` line), 20 (row meta), 22/23
         (snapshot `{label, limited, value}` per limit, `descendants`), 24
         (fresh: written; resume: only behind a presence bit, never checked;
         `caps set`: target only; `--cascade`: never; set-defaults: fresh
         spawns only; what-if: `--spawn` only), 25 (presence bits from
         reserved bits), 26 (`TestResumeNeverSendsSessionDefaultLimits`, the
         mjs resume case), 27 (`buildSubmitRequest` /
         `buildOpenInteractiveRequest`), 28 (four WAL keys, omitted = unbounded
         = pre-change behaviour), 28a (`grep SessionOpts{`: tui 1, harness-cli
         1, wasm 2 — all set; `cli/submit.go`'s empty literal is the no-option
         convenience), 29/30 (TUI cmdresult and WebUI appendCmdOutput name the
         limit and value), 31 (unbounded printed, never elided), 32
         (`authority.LimitLabel` / `verb.ParseSpawnLimit`, the bridge calls
         the Go parser), 33 (a bad value errors on every surface), 34a (a
         number has no existing control kind; numeric text input, parsed in
         Go), 35 (README `### Spawn limits`), 36 (supervising-workers,
         mirrored), 37 (spec Amendment), 39 (spec Surfaces table walked row by
         row; the wasm snapshot ships `{label, limited, value}` objects, not
         the table's flat `spawnDepthLimited` names — recorded in the
         Amendment)
omitted: 16 (TUI task table: width-bound, as the delegation bound), 21 (WebUI
         task sheet repeats no authority field), `caps audit` / `reach`
         (bits and target sets; neither limit is either)
missed:  —

### 2026-11-14 — PTY records (pillar A1): `record` verbs, `--record`, `run` / `recording`

Six verbs, one open switch (an ext byte), two TaskInfo / TaskStatusEvent
fields, two capability bits. Spec `2026-11-13-pillar-a-run-modes-design.md`
§A1 (A-D20..A-D28). Walked once after the CLI, TUI and WebUI tasks.

done:    1 (`record ls/get/rm/keep/on/off`, `--record` / `--no-record` in
         `spawnFlags`), 2 (record/no-record and forever/for exclusive in the
         declaration; `record rm <id>` without a run or `--all-runs` is
         `cli.CheckRecordRm`, called by CLI, TUI and wasm — not `Validate`,
         whose probes synthesise positionals, the `session mode` precedent),
         5 (TUI background form `record` field; `d` popup records block),
         6 (Compose "PTY 記録" select; task sheet list / download / delete /
         switch), 8 (wasm `recordList/Get/Delete/Keep/Switch`), 11 (`rec=on|off`
         on a live terminal's row), 12/14 (`run`, `recording`), 15 (both bits'
         `CapDescription`; exec_view's now names `record ls / get` — found by
         this walk), 17 (records block; `run number:` line — found by this
         walk), 19 (picker chips derive from GrantableCaps), 20 (WebUI row
         `rec=` — found by this walk), 21, 23 (`run`, `recording`), 24 (an
         open that says nothing takes the server default on create AND resume;
         never the previous run's), 25 (`record_set`), 27 (RunModeFlags →
         SessionOpts, the one struct every surface's open goes through), 28
         (`run`, `record`, `task_record_changed`; old records count runs, record
         off), 28a (CLI `session new`, TUI cmdline + background form, wasm
         `startInteractive` all set it via RunModeFlags.Apply), 29/30, 31
         (both answers printed), 32 (raw/asciicast rendered only in Go; the
         bridge calls `cli.RecordGetWith`), 33, 34a (text field like turn end
         in the TUI form; a select like turn end in Compose), 35 (README 5d,
         capability list), 36 (session-debugging, mirrored), 37 (A-D22 amended:
         exclude_self does not narrow a global base), 39 (A-D28 walked row by
         row against the code)
omitted: 7 (the WebUI command input does not take the record verbs; the task
         sheet does them, per A-D28), 16 (TUI task table: width-bound; the
         popup and `ls` carry it), 36 (supervising-workers' capability list
         says it may lag and points at `harness-cli caps`; not updated)
missed:  —

### 2026-11-15 (pre-landing) — agent transcripts (pillar B): `transcript ls / get`, `transcript_read`, `transcriptStore`

Two verbs (the CLI and TUI command lines, the TUI `d` popup, the WebUI task
sheet through the wasm bridge), a capability bit, a RunnerHello bit
(`transcripts`, kept on `RunnerEntry` only) and a runner profile key
(`transcriptStore` / `--agent-transcript-store`) that every preset sets. Spec
`2026-11-14-pillar-b-transcripts-design.md` B-D7. Walked after the CLI, TUI,
WebUI and agy-store commits; the README and supervising-workers edits were in
the working tree, uncommitted, at walk time. S1–S6 walked: the profile key is a
per-agent preset field, as `logFormat` and `streamAdapter` are.

done:    1 (two `VerbSpec` rows, `CmdlineSurfaces: CLI | TUI`; ModalSurfaces
         name the popup and the sheet), 2 (`cli.CheckTranscriptNames` inside
         the client methods every surface calls, the server re-checks the
         bounds; `-o` required on the TUI in its handler, the `record get`
         precedent), 5 (`formatTranscriptsBlock` in the `d` popup, under the
         records; the caps picker enumerates `CapsCatalog`), 6 (sheet
         「✎ 会話記録を表示」, per session 📂 and ⤓ .tar, per file ⤓; caps chips
         from the catalog), 8 (`transcriptSessions` / `transcriptFiles` /
         `transcriptGet`), 10, 13 / 19 / 22 (no edit: whoami's `CapsLabel`, the
         picker and the chips enumerate `GrantableCaps`), 15 (`CapDescription`
         names `transcript ls / get` and the exec_run conjunct; strong in
         `capAuditTable`. exec_run's own line does not mention it), 17, 21, 24
         (the session positional selects sessions or files; no file means a
         tar; a shared directory with and without exec_run — rows dropped with
         a note on ls, `no_such_session` on get; a queued task answers
         `runner_offline`; all in the row Notes), 25 (`size_known`,
         `include_shared`), 27 + 28a (`TranscriptListRequest{` ×2 and
         `TranscriptGetRequest{` ×1, all in `cli/transcript.go`;
         `RunnerTranscriptRequest{` once, in `runnerTranscriptRequest`), 28
         (`all` widened; `TestWALReplay_OldAllMaskLacksTranscriptRead`; nothing
         else persisted, spec §Persistence), 29, 30, 32
         (`cli.TranscriptSessionRow` / `TranscriptFileRow` for the CLI, the
         popup and the bridge's `row`), 34a (action buttons, like the records
         rows beside them), 35 (README 5e, the capability list, the `exec_view`
         row — uncommitted), 36 (supervising-workers, three copies byte-equal —
         uncommitted), 39 (B-D7 row by row: every row built; WebUI screenshots
         exist; no TUI PTY, sandboxed or Windows live run is recorded), S1
         (`transcriptStore` on every preset, the sandbox twins derive it,
         `--agent-transcript-store` in `_CONFLICTING_FLAGS`, pinned in
         `test_agent_presets.py`)
omitted: 4 (no new key: `d` fetches the list, and fetching a file is
         `transcript get -o` on the command line, B-D7), 7 (the WebUI command
         input takes no `transcript` verb; the sheet does, as for `record`).
         11 / 12 / 18 / 18a / 23 for the runner's `transcripts` bit — decided
         nowhere. The sibling `skills_injected` is mirrored onto `RunnerInfo`
         and reaches every runner surface; this bit stops at `RunnerEntry`, so
         a runner that cannot answer is found only by a failed fetch
         (`runner_unsupported`).
n/a:     3, 9, 14, 16, 20, 26, 34, 38. S2 (no agent added or renamed), S3 (the
         wrapper table is unchanged; B-F4's host-store placement is relied on,
         not changed), S4 (the runner reads the stores on the host; no
         egress), S5 (no `HARNESS_*` variable; the runner resolves each store
         through its own environment)
open:    found by this walk, not fixed at walk time:
         **31 + 33** — `-o` on a zero-byte file. `cli.LazyFile` creates the
         file on the first Write, and `io.CopyN(w, r, 0)` never writes, so a
         successful get of an empty file (an agy `.db-wal`, any empty file of
         a session) leaves no file: the CLI exits 0 and the TUI prints
         `written to <path>`. The WebUI downloads an empty Blob, correctly.
         `LazyFile.Opened()` exists and no caller reads it.
         **35** — the README's TUI cmdline verb list (the "The cmdline accepts"
         paragraph) names neither `transcript {ls,get}` nor A1's `record`
         verbs.
         **37** — the spec has no Amendment, and what shipped differs from
         it: a `runner_unsupported` status and the RunnerHello bit, which the
         Wire section does not name; no "not permitted" status (out of scope
         answers `no_such_task`, a shared session `no_such_session` or an ok
         with a note); "an agent without transcripts" is `store_error`, not a
         status of its own; the SQLite reader (the `sqlite3` CLI), which "Left
         to the builder" asks to be stated, is stated only in the README;
         B-D5's pi `--session-dir` is not read; B-D2's "the server drops shared
         rows" is done by the runner.
         **S6** — `.claude/commands/runner-up.md` names `--agent-log-format`
         and `--agent-stream-adapter` in its argument hint and both command
         templates, and not `--agent-transcript-store`. The upgrade step is
         only in the spec's Wire section: a slot replayed by
         `build_and_restart_all.py` keeps an argv without the key, sets
         `transcripts=1`, and answers every `transcript ls` with `store_error:
         no agent on this runner keeps transcripts` until it is restarted
         through its unit. The sandbox README and `probe.sh` gain nothing (no
         new claim about the container).
missed:  —

### 2026-11-15 (pre-landing) — A3 retire oneshot: `session new --oneshot`; `submit`, `logs`, the task log and the TUI log pane retired

One new spawn option (`--oneshot`: CLI flag, TUI `s` popup, WebUI Compose
checkbox, wasm `oneshot` option), one open status (`oneshot_stream`), a
RunnerHello bit (`oneshot_sessions`, kept on `RunnerEntry` only), a persisted
per-run `TaskEntry.Oneshot`, and removals on every surface: `submit`, `logs`,
the TUI log pane (its rows go to the task table; Enter on the task table is
unbound), `--agent-log-format` / `logFormat` (accepted, ignored). Spec
`2026-11-13-pillar-a-run-modes-design.md` §A3 (A-D29..A-D32), plan
`2026-11-15-a3-retire-oneshot.md`. Walked after the wire, runner, server,
client and retirement commits, before plan Task 7 (docs, live checks); the
skill edits were in the working tree, uncommitted, at walk time. S1–S6 walked:
the oneshot argv templates now run in a PTY and `logFormat` left the presets.

done:    1 (one `Flag` in `spawnFlags`, so `session new` on the CLI and TUI
         command lines; `SpawnAction.Oneshot` generated for both), 2 (Rule
         oneshot×stream; `spawnValidate` refuses `--oneshot` without
         `--prompt`; the server re-checks both), 3, 4 (`s` row relabelled;
         the `enter follow` row, `/` LogFilter and `scopeLogs` removed —
         keys_test pairs held), 5 (popup placeholder/footer; it opens a
         detached `--oneshot` via `startDetachedSession`), 6 (Compose
         `#compose-oneshot`, beside the background checkbox), 8
         (`runModeFromOpts` reads `oneshot`), 9 / 26 (the popup reads
         `a.authority()` for a fresh open; a popup resume passes no presence
         bit, as the submit popup did), 15 (`spawn`, `none`, `exec_view`
         descriptions lose submit / task logs), 16 (the table takes the
         pane's rows: `tableHeight = height-18`; column set unchanged), 24
         (see below), 25 (0 = the interactive template, which is the pre-A3
         open; a resume reuses nothing, A-D29, so no presence bit), 27
         (`buildOpenInteractiveRequest` sets the ext bit), 28 (`oneshot` on
         task_created / task_resumed; absent replays as interactive; a pre-A3
         oneshot-kind task left Queued or Held replays Failed
         `oneshot_retired`), 28a (`cli.SessionOpts{` ×3 — CLI `spawnOpts`,
         TUI `Authority.opts`, wasm interactive — each followed by
         `RunModeFlags.Apply`; session-opening `RunModeFlags{` sites: CLI
         `runSessionNewWith` and TUI `spawnRunMode` copy the flag, the `s`
         popup sets it, `S` and `u`/`U` pass none by design; `sessionRequest{`
         ×5 in `tui/interactive.go`, three carry the typed run mode, `r`/`R`
         and the workspace resume carry none (A-D29); JS `sessionReq` ×3 —
         Compose sets it, the two task-sheet resumes do not), 29 (`started
         detached: <id>`; the foreground refusal names the repo and says to
         restart the runner), 30, 33 (stream and missing prompt refused at
         parse and at the server; CLI `submit` / `logs` print their
         replacement and exit 2), 34a (a checkbox like its neighbour)
omitted: 18 / 18a / 11–12 / 23 for `oneshot_sessions` — decided nowhere, the
         pillar B `transcripts` bit's shape. A background `--oneshot` that
         only old runners could take waits with `wait=no_candidate` while
         those runners read Idle on every runner surface.
         7 — `submit` was the WebUI command input's only spawn verb and
         `session new` is `CmdlineSurfaces: CLI | TUI`, so that input now
         creates nothing; Compose is the WebUI's only way. Not recorded in
         the spec.
n/a:     13, 14 (listed as an interactive session, which it is), 19, 22 (no
         raw value to prefill from — but see 6 below), 32 (a boolean; no
         grammar), 34 (no column change), 38 (an ordinary PTY session: both
         live panes render it unchanged), S2, S4
open:    found by this walk, not fixed at walk time:
         **24 + 2 + 33 — `--exact` with `--oneshot` (or any `--prompt`)
         is accepted.** `exactConflicts` (`cli/verb/spawn.go:153`) lists
         neither, and the open path's `exactFields`
         (`server/task_handler.go:1575-1581`) passes no prompt and no
         oneshot to `exactMismatch`, which has a prompt case the submit path
         used. `session new --resume <id> --exact --oneshot --prompt P`
         parses (checked against a built CLI: it reached the dial, where
         `--exact --agent x` is refused at parse) and runs P through the
         oneshot argv on a resume whose Help says "no new prompt", with only
         `resume_exact`. The other half: an exact resume of a task whose last
         run was `--oneshot` opens the interactive template, so "exactly as
         recorded" does not restore `TaskEntry.Oneshot`. The prompt half
         predates A3 (A2 put `--prompt` on `session new`); A3 is what turns
         it into a new argv.
         **31 — a `--oneshot` task looks like any interactive session on
         every display surface.** `TaskInfo` (`runner/protocol/message.bgn`
         `format TaskInfo`) has no oneshot field, so `ls`, `ls --json`, the
         TUI table and `d` popup, the WebUI row and sheet and the wasm
         snapshot all say `interactive`. Whether the session will end on its
         own, and why `r`/`R` reopens it as an interactive agent, is on no
         surface. The TUI table's About cell is worse than before:
         `renderPromptCell` (`tui/tasks.go:647-650`) prints `<interactive>`
         by kind, so the prompt a submit row showed truncated is now hidden
         unless the agent sets a title or progress (`ls`, `d` and the WebUI
         row do print it).
         **5 — the `s` popup lost the runner/agent picker.** Submit's
         `SubmitResultMsg` carried a `Retry` that opened the picker on
         `ambiguous_runner`; `startDetachedSession` returns
         `SessionStartedMsg`, which has none (`tui/overlays.go:683`,
         `tui/app.go:1538-1559`), so on a multi-profile runner a popup left
         on the default agent ends in a flat `session start failed`.
         **5 / 34a sibling — the TUI background form has no one-shot
         control** (`tui/bgform.go:238` `Values` never sets `Oneshot`), while
         WebUI Compose offers background + one-shot together. A background
         one-shot is reachable from the TUI command line only; `r`/`R` on a
         background one-shot opens that form and resumes it interactive.
         **10 / 33 — the retired-verb hint is CLI-only.** `retiredVerbs`
         (`cmd/harness-cli/main.go:139-147`); `submit` / `logs` typed in the
         TUI command line or the WebUI input get `unknown command`
         (`tui/cmdline.go:58`, `webui/static/cmdline.js:705`), on two
         surfaces that had `submit`.
         **6 / 34a corollary** — Compose can build what the server refuses:
         one-shot + stream, one-shot with an empty prompt. And
         `prefillComposeFromTask` (`webui/static/main.js:4097-4116`) sets the
         stream box from the task but leaves the one-shot box as last used.
         **35** — `README.md` is untouched by the branch: `submit` / `logs`
         in the harness-cli summary, the Quick start, the caps table
         (`spawn`, `exec_view`), the TUI footer (`s submit · enter follow`),
         the TUI cmdline verb list and the WebUI paragraph (plan Task 7).
         **36** — the embedded `harness-cli` / `supervising-workers` edits
         are uncommitted at walk time (mirrors byte-equal).
         **37** — no as-built note under §A3; the author's two calls are
         still unconfirmed, and the exact-resume, picker, WebUI-input and
         display points above are decided nowhere.
         **39** — A-D29..A-D32 and plan Task 4 walked against the code: every
         row is built (bits, hello filter in foreground and in `Tick`,
         `oneshot_retired`, retired flags accepted, `s`, Compose, wasm). Not
         done: Task 4's JS test (no `*_test.mjs` asserts the Compose box
         reaches `oneshot`) and every Task 7 live check (TUI `s` in a PTY,
         Compose in a browser, real agents in the PTY).
         **S1** (done: `logFormat` and `--agent-log-format` gone from the
         presets, `agent_profiles_json` and `_CONFLICTING_FLAGS`; twins still
         derived) — open half: the oneshot templates now run with a TTY, and
         only claude's has a stated plan to be driven; pi's own preset
         comment says its TTY behaviour is unmeasured.
         **S3** — the wrapper gives a one-shot `-t` now (stdin is the PTY);
         its "one-shot (`-p`) verified end-to-end" was measured on the pipe
         path.
         S5 (no `HARNESS_*` name added; a one-shot now gets the session
         path's env and a TTY) and S6 (done: runner-up.md, sandbox README,
         `probe.sh` usage; the upgrade step is A-D32's accept-and-ignore,
         `TestRunnerAcceptsRetiredFlags`) need no further edit.
missed:  —

### 2026-11-15 (uncommitted) — `session new` on the WebUI command line
done:    1 (`cli/verb/table.go` row: `CLI | TUI | WebUI`; `--x11` /
         `--x11-display` narrowed to `CLI | TUI` in `cli/verb/spawn.go`),
         7 (`WebUIDispatch{Fn: "openSession", Local: true}`; `case "session"`
         routes `new` to `runSessionNew`, `webui/static/cmdline.js`),
         9 + 26 (untyped caps / scope / bound / limits pass `null`, so
         `sessionReq` applies the panel; a resume re-grants only typed values,
         caps / scope behind the apply-on-resume checkbox as for Compose),
         24 (per open path: `--background` queues, `-d --stream` opens the
         chat, `-d` opens detached, none attaches the terminal; the dropdown
         host is the fallback only when NO selector is typed, since the
         bridge's `ValidateSelector` refuses two),
         27 + 28a (one `sessionReq` call; the picker re-issues that request;
         `openSession` in `main.js` is now the one open function for Compose's
         button and the command line; `detached` added to `sessionReq` and
         the bridge's `startInteractive`),
         29 + 30 (the result line names the id and how it opened, into the
         command output), 33 (`--x11` is refused here, not ignored),
         35 (README WebUI paragraph), 37 (spec §A3 As built; the Open bullet
         moved there), 39 (A-D15's WebUI row is Compose; unchanged).
omitted: 6 — Compose's prompt, background, record, one-shot and stream fields
         are not inherited by a typed line: they are that button's request,
         not session defaults, and a line inheriting a checked one-shot box
         would run something not typed.
missed:  —

### 2026-11-15 (uncommitted) — `session new --pty` / `--no-pty` (A-D33)

Two spawn flags, one open-ext presence+value pair, an `OpenExecRunnerRequest`
bit (runner-decoded), a `TaskInfo` / `TaskStatusEvent` bit, a per-run WAL key
and a new open status (`pty_stream`). Spec §A3 A-D33. Walked after the code,
before the live checks. S1–S6 `n/a`: no agent, bin, argv template, credential,
egress or `HARNESS_*` change — the same templates run on pipes.

done:    1 (two `Flag`s in `spawnFlags`; `SpawnAction.Pty` / `NoPty`
         generated for all three command lines), 2 (Rules pty×no-pty and
         pty×stream; `--exact` deliberately NOT in `exactConflicts` — the PTY
         is a terminal-shape setting like `-d`), 3 (driven in harness-tui under
         tmux: `session new -d --no-pty` from the command line), 5 (the N
         background form gains a `pty` field beside `record`, the record
         field's three words — the sibling 34a asks for), 6 (Compose
         `#compose-pty` select, `server 既定/on/off`, the record select's kind),
         8 (`runModeFromOpts` reads `pty`), 11 (`ls` kind column via
         `cli.KindLabel`), 12/14 (`pty` boolean on every row, `TaskHasPTY`),
         16 (About cell `<interactive+pipe>` / `(oneshot+pty) …`), 17 (`d`
         popup kind line via `cli.RunMark`; seen live: `interactive+pipe`),
         20 (WebUI row through the Go `kindLabel`; seen live), 22 (Compose
         prefill sets the select from the raw `noPty`, naming only a
         non-default choice), 23 (`noPty` raw beside `kindLabel`), 24 (per
         path: plain resume = mode default, exact resume = recorded unless
         stated, background queue = stored and sent by `StartQueuedSession`,
         stream = `--pty` refused / `--no-pty` stored false), 25 (`pty_set`),
         26 (Compose state feeds only Compose's request; `r`/`R`/`u`/`U` pass
         none and get the mode default), 27 + 28a (`RunModeFlags` →
         `SessionOpts` → `buildOpenInteractiveRequest`; the three TUI
         `session new` builds all go through `spawnRunMode`, the CLI's one
         `RunModeFlags{` literal and the wasm `runModeFromOpts` set it;
         `sessionReq` names `pty`, `runSessionNew` passes it), 28 (`no_pty`
         on task_created / task_resumed, zero = a PTY, which every earlier
         run had), 29/30 (unchanged result lines; the label carries it), 31
         (`pty` printed true AND false in JSON; the row marks only a
         non-default choice — a value decision recorded in `KindLabel`'s doc,
         with `--json` as the always-present form), 32 (one `cli.RunMark`
         for `ls`, the `d` popup and the wasm label; the TUI About cell uses
         its words), 33 (pty×no-pty and pty×stream refused at parse and at
         the server), 34a (a select like the record select; a form text field
         like the form's record field), 35 (README Quick start 2/3/5, WebUI
         paragraph), 36 (supervising-workers ×3: one-shot bullet, `--exact`,
         cancel), 37 (A-D33 row; A-D29 and two As-built bullets point at it),
         38 (see below), 39 (A-D33 names no Surfaces table; the brief's
         surface list was walked and each driven live — CLI, TUI tmux,
         WebUI Playwright)
omitted: 4 (no key: the choice is per open), 5 for the `s` popup (a one-shot's
         default is the no-PTY run it exists for; `--pty` is the command
         line's), 7 (no new path), 18 / 18a (a run property, not a runner's)
n/a:     9, 10, 13, 15, 19, 21, 34
missed:  —

**Item 38, and the 2026-09-30 note it extends.** That entry named "a model the
server keeps for one kind, applied to every kind". This change made the
INTERACTIVE kind itself sometimes PTY-less, so the same question came back one
level down: the server's screen model, every attach replay and the live
fan-out all assumed the line discipline a PTY provides. Answered by making the
server do a PTY's two translations for a pipe session — LF→CRLF toward the
screen model and every client, CR→LF on client input — while the ring and the
record keep the child's bytes. Driven in the browser: Enter in xterm ran the
line and `one`/`two` rendered at column 0. The cost is recorded in A-D33:
`snapshot --raw` is a client's view and carries the added CRs.

**What the live run found that no item asks.** The first build installed the
agentboard wake on a pipe session as a marker+LF line. A `board wake` then
ended the task `Failed exit=2`: bash on a pipe is non-interactive and exits on
the marker's syntax error. Unit tests passed (they checked a wake was
installed). Removed for pipe sessions, with the measurement in A-D33. Second
instance of "a field every surface fills and nothing safely consumes", one
layer over from the 2026-09-30 suggestion entry.

### 2026-11-15 (pre-landing) — pillar S: the `schedule` verb family, the `schedule` bit, a task's `schedule_id` / `task_schedule`

Walk at the end of the feature (Task 8), over the verbs `schedule new/edit/run/rm/ls/show`,
`Capability_Schedule`, `TaskInfo.schedule_id` and the `task_schedule` event kind.
Evidence is the code at HEAD and a dummy-harness run (`--agent bash` schedules;
CLI, TUI in tmux at 120x40 and 80x24, WebUI in Playwright).

done:    1 (six rows `schedule new|edit|run|rm|ls|show` in `cli/verb/table.go`, CLI|TUI|WebUI),
         2 (cross-flag rules in the builder: `repo_conflict`, `--task` vs `--repo`, `--stream` not offered,
         `--runner any` / `--no-agent-args` edit-only), 4 (`tui/keys.go`: `n` run now, `x` delete with
         confirm, `d` detail, on the Schedules scope; pressed for real, both widths), 5 (the `d` popup,
         the `x` y/any-other-key confirm line; the N form needs nothing: a schedule is created from the
         command line), 6 (Schedules button + dialog, Compose cron + zone, `Create schedule` relabel,
         Run now / Delete buttons; seen in Playwright), 7 (six `WebUIDispatch{Fn: schedule…}` declarations),
         8 (the bridge functions `scheduleCreate/Edit/Delete/Run/List/Show` in
         `cmd/harness-webui-wasm/main.go`; one builder `cli.ScheduleSpecOptsFromAction`), 11 (`ls` row:
         `schedule=<id8>`; seen live), 12 (`ls --json` `schedule_id`, omitempty on absence of a binding),
         14 (`session ls` rows share the `ls --json` vocabulary and carried `schedule_id` live),
         15 (`CapDescription` + `TierStrong` entry for `Capability_Schedule` in `cli/verb/caps.go`),
         17 (`schedule:` line in the task detail popup, `tui/detail.go`), 18a (the Schedules table
         `tui/schedules.go` is a NEW width-conditional table: About / Agent / Repo appear with width;
         seen at 120 and 80 cols), 20 (WebUI task row `schedule=<id8>`; seen), 21 (task sheet button to the
         schedule, `main.js` `schedBtn`), 22 (the dialog edits nothing by prefill: edit is the command
         line; Compose's cron/zone/caps feed only a create), 23 (wasm snapshot `scheduleId`, raw 32 hex),
         24 (per path: `new` needs the five condition fields; `edit` overlays only present ones, with
         present-zero meanings per R17; `--runner any` edit-only; `--task` rebind edit-only; `--repo` refused
         on a bound edit), 25 (per-field presence for the five conditions, R17), 26 (Compose caps chips feed
         a schedule create only through the create request; the Compose `apply caps/scope on
         resume` checkbox is disabled while a schedule is being created), 27 + 28a (one builder
         `ScheduleSpecOptsFromAction`, pinned by `TestScheduleSpecOptsHasOneBuilder`; CLI, TUI and wasm all
         call it), 28 (`schedules.json` with a version field, atomic rewrite; the task's binding is not
         a WAL field — TaskInfo is client↔server only; replay meaning of a pre-existing store: absent file =
         no schedules), 29 (every result line names the schedule: `schedule run <id32>: fired now`,
         `schedule rm <id8>: delete it?`), 30 (results to `a.cmdresult` in the TUI and `appendCmdOutput`
         in the WebUI; seen), 31 (zero printed: `queue-timeout=none`, `last=none`;
         an absent next firing is the one word `none` in text and JSON), 32 (one serializer: the WebUI
         dialog words are rendered in Go, `cli.Schedule*`), 33 (a typed option takes effect or errors:
         `--queue-timeout 0` clears, `--deadline 0` refused; negative durations are NOT yet refused, see
         missed), 34 (the Schedules table's column set varies by width and rebuilds rows with its columns;
         seen at both widths), 34a (Compose cron is a text box beside the existing prompt box, the zone is a
         select over the IANA names, the caps are the existing chips), 35 (README "Schedules" section,
         capability paragraph, TUI section already carried the table), 36 (supervising-workers: the verbs,
         the bit, S-D20, granular names; mirrored to `.claude/skills` and `.agents/skills`,
         `TestMirrorsMatchEmbeddedSkills` green), 37 (spec amended during execution: S-D2, S-D3a, R14–R19
         readings), 39 (spec's Surfaces: CLI `ls`/task detail naming the schedule and `from=schedule`; TUI
         third table in the focus cycle with `d`, run-now, delete+confirm, task popup line; WebUI dialog with
         history + waits + Run now + Delete, Compose cron+zone, task row and sheet; each seen live)
omitted: 16 (the TUI task table has no schedule column: the spec names only the detail popup (17); the
         From cell reads `schedule` — truncated `sch…` at 120 cols), 9 (no session-default state feeds a
         schedule from the TUI: `schedule new` is typed whole on the command line, so nothing can go stale)
n/a:     3, 10, 13 (`whoami` lists the new bit by name through the shared capability names; no new field),
         18, 19 (picker rows show no schedule), 38 (no screen model involved)
S1–S6:   n/a — no agent, preset, bin, argv template, credential mode or launch env changed
missed:  33 (negative durations on `schedule edit` — `--queue-timeout -5m`, `--quiet -1m` — silently mean
         none / default instead of erroring; found in the Task 5 review, still open at this walk)

### 2026-11-17 (pre-landing) — `overview`: one summary on the CLI, a TUI overlay (`V`) and a WebUI 概要 tab

Spec `2026-11-17-overview-design.md` (and its "Amendment 2026-11-17 — as
built"). A new verb on all three command lines, a new display surface on each,
and a remembered WebUI tab. No wire, schema or task field change. S1–S6 `n/a`.

done:    1 (`overview` row in `cli/verb/table.go`; `--json` CLI-only with a
         SurfaceReason), 4 (`V` in `tui/keys.go`: mainKeyMap + its
         mainKeyBindings row), 6 (`webui/index.html` 概要 tab button + section;
         row buttons in `webui/static/overview.js`), 7
         (`WebUIDispatch{Fn: "overviewView", Local: true}`; the
         `webui/static/cmdline.js` case; a `cmd_test.mjs` test), 10 (CLI writes
         stdout through `cli.WriteOverview`; TUI overlay; WebUI tab), 15 (see
         below), 29 (WebUI command result `overview: showing the 概要 tab`), 30
         (a section's error renders inside the overview; TUI not-connected goes
         to cmdresult), 31 (every section header prints its count, zero
         included; host rows print idle / busy / offline, zeros included), 32
         (one builder, `cli.BuildOverview`, and its JSON; the WebUI prints Go's
         strings — the topic age moved into Go as `OverviewTopic.Age` rather
         than being re-derived in JS), 35 (README: an Overview bullet in the
         harness-cli summary list; in the TUI section `V` in the key list,
         `overview` in the cmdline verb list and a paragraph on the overlay;
         in the WebUI section 概要 in the tab list, the remembered tab, and an
         Overview bullet), 37 (spec Amendment section), 39 (every row of the
         spec's Sections table and Architecture list checked against the
         build, the drill-downs on the TUI and the WebUI included)
omitted: 36 — an operator-facing view; no agent skill text changed. An agent
         can still run `harness-cli overview`; its board section needs
         `board_observe`, as `board read` does.
missed:  —

**Item 15 fired on a verb that adds no field or row**, the shape the
2026-09-22 entry wrote into the item: a new verb on an EXISTING capability.
`board_observe`'s description (`cli/verb/caps.go`) now names `overview`,
because its board section reads topics and each one's newest message.

**What no item asked and the 390px screenshot showed.** An eighth WebUI tab
made the existing labels break inside a word (タ/ス/ク): this change altered
how OTHER surfaces look, and no numbered item asks about that. Caught only by
looking at the screenshot. Fixed in `webui/static/style.css` (at phone width:
`keep-all`, `nowrap`, smaller gaps and padding, `overflow-x: auto`). Second
instance of the 2026-09-10 entry's note that nothing on this list asks what an
addition costs on the surface it lands on.

### 2026-11-17 (pre-landing) — `schedule new/edit --stream`: a schedule stores its task kind

Spec `2026-11-17-schedule-stream-kind-design.md` (K1–K9): withdraws pillar S's
exclusion of the stream kind, per GD G1. `ScheduleSpec.kind_present` + `kind`,
`ScheduleDetail.kind`, three new `ScheduleStatus` values, `schedules.json`
`"kind"`. S1–S6 `n/a`: no agent, preset, bin, argv template, credential mode or
launch env changed.

done:    1 (`cli/verb/spawn.go`: `--stream` dropped from `scheduleOff`;
         `StreamPresent` presence; `scheduleExclusive` gains oneshot×stream and
         pty×stream), 4 (a TUI form field, not a key: `tui/bgform.go`
         `bgFieldStream` in the schedule form's Tab order), 6 (the WebUI Compose
         schedule tab reads the existing stream checkbox:
         `webui/static/task_models.js` `COMPOSE_TAB_DEFS` +
         `composeScheduleTokens`), 7 (WebUI command line: `schedule new …
         --stream` reaches `scheduleCreate`; a test in `schedule_test.mjs`), 10,
         24 (the kind on each path: a create without it is interactive; an edit
         that does not name it keeps it; a `--task` binding takes the flag, not
         the bound task's current kind), 25 (presence: `ScheduleSpec.kind_present`,
         so an edit tells `--stream=false` from not naming it), 28 (persistence:
         `schedules.json` `"kind"` by NAME — `TaskKind`'s numeric zero is
         oneshot, so an old file without the field must read interactive; and
         `Schedule.Kind` is read through `runKind()`, so a zero-valued struct
         fires interactive), 29 (the edit result line names `stream` — it said
         "changed nothing named" until the live check caught it), 31 (`schedule
         show` prints the kind for both kinds; `pty: none` for stream instead of
         the misleading stored `on`), 32 (one renderer: `cli`
         `ScheduleDetailText` / `Parts` / JSON feed the CLI, the TUI and the
         WebUI), 33 (stream+oneshot refused also after an edit's overlay;
         stream+pty refused when the request names `--pty` — the store keeps no
         "pty named" bit, so a stored PTY is kept and ignored while the kind is
         stream; by the server: `oneshot_stream` / `pty_stream`), 35
         (README), 37 (spec + a pillar S Decisions row), 39 (spec K8's surfaces
         checked live: the CLI, the TUI form and the WebUI form each created a
         stream schedule that `schedule show` reads back as `kind: stream`)
missed:  — (caught before landing, not after: item 29's result line and item
         31's `pty: on` by the live check; and an item 24 defect by the
         whole-branch review — the edit path's kind switch wrote the stream
         defaults (turn-end lifecycle, PTY bit) over the stored interactive
         settings, so switching back did not restore them)

**Four tests pinned the exclusion, and no Decisions row stood behind it.**
`TestScheduleRefusesWhatAFiringCannotCarry`, `TestScheduleFlagsAreSpawnFlags`,
the WebUI parse-error case in `schedule_test.mjs` and `composeFormFor` in
`cmd_test.mjs` all asserted that a schedule refuses `--stream`, and
`composeScheduleTokens` threw at runtime on a checked stream box. A design
exclusion copied into five guards, none of them traceable to a decision: the
pillar S entry above recorded it as item 2's "`--stream` not offered", which
reads as a cross-flag rule rather than as a scope cut someone made.

### 2026-11-21 (pre-landing) — `RunnerInfo.link_target` and URL candidates for `runner dial add`

Spec `2026-11-21-named-websocket-dial-targets-design.md` (D1–D16). A dial-record
candidate may be `ws(s)://host[:port]/path`; a runner reached through one shows
the URL as `link_target`. S1–S6 `n/a`: a named cid never reaches an agent — a
listen-mode runner hands agents the accepted server cid and
`HARNESS_PROXY_VIA_RUNNER` (spec D2), so `HARNESS_SERVER_CID`'s format is
unchanged.
done:    1 (`runner dial add` notes + a URL example in `cli/verb/table.go`; the
         candidate is the existing positional, no new flag), 11 (`ls` rows,
         both renderers: `target=` after `link=`), 12 (`ls --json`
         `link_target`, always present, `""` without one), 18 (TUI runner
         detail `target:`), 23 (wasm runner conversion `linkTarget`), 24
         (per path: dial record → accepted; `--server-cid` → refused by its
         existing grammar; `server dial-runner` / `--via` with a named cid →
         `invalid_target`, spec D3), 27/28a (one request build,
         `cli.RunnerDialAddWith`; the CLI, TUI `DoRunnerDialAdd` and wasm
         `harnessRunnerDialAdd` all call it, so the client-side URL check
         reaches all three), 29 (a refused URL's error names its rule, e.g.
         `query is not supported`), 32 (one canonicalizer,
         `transport.ParseWebSocketTarget`, used by the client check, the add
         handler and the dial manager), 33 (a URL with a query is an error, not
         a silently dropped part), 35 (README reverse-dial section), 39 (spec
         §4 rows checked: verb help, `ls`, `ls --json`, TUI detail, WebUI row
         meta in `task_models.js` `runnerRowModel`, wasm snapshot, `runner dial
         ls` unchanged, README)
omitted: 18a (TUI runner table: the `Link` column already reads
         `dial:<8 hex>`, and a URL does not fit an over-subscribed row; spec §4
         says unchanged)
missed:  —


### 2026-11-21 — schedule_edit / schedule_run split and review follow-up

The initial commit a63ced25 skipped this walk. Peer review caught the stale
embedded worker skill and absent spec amendment, and run-only callers could
execute a known id but not discover it through ls/show. The full ordered
1–39 walk (including 18a/28a/34a) is recorded in the Pillar S amendment's
Surface audit table. Agent-launch S1–S6 do not apply: no launch contract changed.

done: 1, 3–7, 10–13, 15, 19, 23–24, 27–29, 28a, 31–33, 35–37, 39
      (`cli/verb/table.go`, shared capability catalog and Schedule methods;
      server action scopes remain separate from the read predicate;
      README, embedded supervising-workers skill and both mirrors;
      Pillar S amendment and GD amendment reference).
omitted: —
missed: 31 (run-only discovery), 36 (embedded skill), 37 (amendment) in the
        initial commit; corrected by this follow-up. README already documented
        narrowed old grants; the amendment and commit body now state it too.

### 2026-11-22 (pre-landing) — credential tasks: `TaskKind.credential`, `TaskStatus.active`, `name` / `credential_expires_at` / `credential_last_used_at` / `principal_kind`, the `credential` verb family

Spec `2026-11-21-credential-tasks-design.md` (D1–D21). One walk over Tasks 7–9
(CLI `f946904c`+, TUI/WebUI `14ee28b4`, docs this commit). Verdicts per number;
S1–S6 `n/a`: no agent preset, bin, argv template or launch env changed (the
runner scrubs `HARNESS_CREDENTIAL*` from what an agent inherits, which is an env
REMOVAL covered by `TestScrubOperatorSecretDropsOnlyTheOperatorNames`).
done:    1 (`cli/verb/table.go` rows `credential new|rekey|ls|revoke` on
         CLI|TUI|WebUI; `keygen`/`bind` CLI-only; `--out` CLI|TUI with a
         SurfaceReason), 2 (out xor pubkey in `Exclusive`; ttl bound in
         `ParseCredentialTTL` and the server), 3 (via 4/5/6/9), 4 (`tui/keys.go`
         x / r / N / d / ←→, `TestSameKeyRowsHaveDisjointScopes`), 5 (revoke y/n
         overlay; no picker), 6 (`#credentials-modal`, issue form from
         `buildCapChips` / `buildScopeControls`), 7 (`WebUIDispatch` on the four
         rows; `case "credential"` in `cmdline.js`), 10 (stdout / cmdresult /
         DOM), 11 (`ls` row: kind column `credential`, `expires= name=
         last_used=`, no `lifecycle=-`), 12 (`ls --json`: `name`,
         `credential_expires_at`, `credential_last_used_at`; `credential ls
         --json`), 13 (`whoami` task branch: `kind=credential expires=`;
         `--json` `principal_kind`, `credential_expires_at`), 15 (FOUND HERE:
         `CapDescription` for `cancel` did not name revoke; now "on a credential
         task this is revoke (credential revoke)"; `credential_issue`'s own
         description landed with the bit), 16 (`Active` status word, About
         `credential <name|id8> expires …`), 17 (detail: kind, name, expires,
         last used `unknown` at 0; process-only lines absent), 20 (`expires=
         name= last_used=` in `renderTaskList` meta), 21 (credential task sheet:
         Credentials, Re-key…, Revoke), 22 (raw `credentialExpiresAt` /
         `credentialLastUsedAt` ns + `name` in the snapshot), 23 (wasm snapshot
         map + `credentialMeta` from `cli.CredentialColumns`), 24 (`--out` per
         path: CLI/TUI file, WebUI refused and downloaded; generic resume paths
         refuse a credential and name `credential rekey`), 25 (re-key request
         carries presence for caps/scope; dialog re-key sends none), 26
         (issue takes only typed or dialog-chosen authority, never
         `sessionCaps`/`spawnCaps`), 27 (one core `cli.IssueCredential`; CLI,
         TUI and wasm reach it), 28 (WAL: appended `task_created` fields, replay
         tested; `LastUsedAt` deliberately not persisted, D20), 28a
         (`credentialIssueRequest` is the only builder; reached by every surface
         through `Client.CredentialIssue`), 29 (`credential <id8>: issued /
         revoked …`, `revoke … cancelled; nothing revoked`), 30 (TUI `cmdresult`,
         WebUI `appendCmdOutput`; the secret alone goes to the dialog), 31 (`-`
         name, `unknown` last use; process lines gated on the subject existing;
         the JSON field never dropped for being unknown), 32 (one serializer:
         `Credential.Secret()`, `cli.ScopeSpec` over the bridge,
         `credentialIssueTokens` parsed by the real bridge), 33 (`--out` on the
         WebUI errors; out+pubkey refused), 34 (`credColsFor` +
         `swapColumnsAndRebuild`, `TestCredentialsColumnsAndRowsAgreeAcrossWidths`),
         34a (chips / radios / checklists; `credential_issue` / `schedule_edit`
         unbuildable, checked at 390px), 35 (README: **Credential tasks**,
         architecture bullets, TUI paragraph and cmdline verb list, caps
         sentence), 36 (`harness-cli` `references/reach.md` gained `credential`
         and `from_name`; `harness-cli-from-a-tool` §7–§8 gained credential use
         and the `Revoked` row; source under `runner/agentskills/`, both mirrors
         byte-identical), 37 (spec: Status implemented, `AttachTicketless`
         correction to D10, `credential bind` in D3 and Verbs, shipped surface
         matrix), 39 (the spec's Surfaces paragraph checked row by row against
         the code and the Task 8 live checks: TUI credentials table beside
         schedules with revoke / detail / re-key, WebUI dialog, issue both D3
         ways on TUI and WebUI, secret never in a log / history / storage,
         credential tasks in the ordinary list with expiry; the shipped matrix
         is now written into the spec)
omitted: 8 (n/a really: the bridge re-parses the argument line, nothing
         positional is interpreted), 14 (`session ls` lists interactive
         sessions; a credential is none), 18/18a (a credential has no runner),
         19 (TUI authority picker row for a credential reads `<id8> Active` with
         blank agent and repo — no kind or name; a credential is a legitimate
         scope target, so the row exists, and it is unambiguous only by id —
         cosmetic, left), 38 (no screen), WebUI issue form carries caps and
         scope only — delegate caps/scope, spawn limits and `--scope-for` are
         typed (spec Surfaces "Not offered" row), `keygen` / `bind` on TUI and
         WebUI (they run on the script's host; spec D3 gives the UIs a paste
         field instead)
missed:  15 (the `cancel` catalog description, found by this walk, not by an
         operator), 36 (`from-a-tool` skill had no credential path until this
         commit)

### 2026-11-22 (pre-landing) — delegated re-grant (`caps set` from a task) and `session rename`

Spec `2026-11-22-delegated-regrant-and-rename-design.md` (R1–R10). Native
execution; walk over the items the diff touches. S1–S6 `n/a` (no agent preset,
argv or launch env changed).
done:    1 (`session rename` row, CLI|TUI|WebUI, `WebUIDispatch{taskRename}`;
         `caps set` row unchanged — the gate moved server-side), 2 (name rules
         and the R1 gate are server-side, one place each: `taskNameProblem`,
         `regrantReaches`), 4/5 (no new key: the TUI reaches rename through its
         cmdline, ledgered ruling), 6 (WebUI task sheet "✎ 名前を変える" →
         prompt → bridge), 7 (dispatch + `TestEveryWebUIVerbDeclaresDispatch`),
         10/29/30 (result line `session rename <id8>: name=<n>` on every
         surface, into the result pane), 11/12 (`name=` already in `ls` rows and
         JSON since credential D21), 13 (whoami unchanged: a re-grant changes
         the target, not the caller), 15 (no new bit), 17 (detail popup already
         shows `name:`), 20/23 (snapshot `name` already present), 35 (README
         `caps set` paragraph, `task_caps_set` granter source, verb example),
         36 (`supervising-workers`: live re-grant bullet, rename line,
         `task_caps_set@<task>`; source + both mirrors byte-identical), 37 (spec
         status), live checks: CLI on a dummy (credential as task caller:
         re-grant clamped to delegate, rename ok, self → not_found), TUI cmdline
         in tmux (`name=tui-named`), WebUI task sheet in Playwright
         (`name=web-named`)
omitted: 9/26 (no session default involved), 14 (`session ls` unaffected),
         18/18a/19/21/22/31–34a (no new field, column or form), 38 (no screen)
missed:  none found by this walk

### 2026-11-24 (pre-landing) — the list's history bound: `ls --finished`, TUI `H`, WebUI note

Spec `2026-11-24-list-finished-bound-design.md` (D1–D7). Native execution.
S1–S6 `n/a` (no agent preset, argv or launch env changed).
done:    1 (`ls --finished`, CLI only with SurfaceReason: the TUI/WebUI keep
         the choice across polls), 2 (grammar in `verb.ParseFinished`), 4 (`H`,
         mainKeys + binding row), 6 (note + button under the WebUI task list;
         「id で開く」 widens when the list is cut), 8 (`harness.snapshot` /
         `harness.list` take `{allFinished}`), 11/12 (last `ls` line, printed
         at 0; `finished_omitted` in `--json`), 16 (a trailing header row, so
         the column set is untouched — 34 by construction), 23
         (`finishedOmitted` in the snapshot), 24 (per path: caps
         audit/reach/what-if and `credential ls` ask for every finished task,
         listings take the default — written in the spec), 27/28a (one funnel
         per surface: `SnapshotFinished`; the TUI's 14 `RefreshSnapshot`
         sites through `a.refreshSnapshot`, the page's 5 `harness.snapshot`
         sites through `takeSnapshot`), 29/30 (TUI result line on `H`), 33
         (a bad `--finished` errors), 35, 36 (harness-cli skill + both
         mirrors), 37, 39 (spec Surfaces table checked row by row), live checks
         on a dummy with 104 finished tasks: CLI all four forms + bad value,
         TUI note row and `H` both ways in a PTY, WebUI note, button both
         ways, typed `ls`, id-open of an omitted task (Playwright, 1280/390)
omitted: 14 (`session ls` is JSON Lines with no envelope to carry a count; it
         keeps the default bound), 31 for the TUI/WebUI note (shown only when
         something is left out or every task is listed: a hint with nothing
         to say or change; the CLI line carries the zero)
missed:  none found by this walk

### 2026-11-26 (pre-landing) — grant conditions: `--grant-condition` and the condition display

Spec `2026-11-26-grant-conditions-and-bound-enrollment-design.md` (C4–C7, C9,
C14), plan `2026-11-26-grant-conditions.md` Task 7. Native execution. S1–S6
`n/a` (no agent preset, argv or launch env changed).
done:    1 (`--grant-condition` row in the spawn grammar — session new,
         schedule new/edit, credential new/rekey share it — and on `caps set`,
         with Requires scope-for), 2 (exact-mask match and applicability in
         `verb.MarkGrantConditions` / `ParseGrantCondition`, called by every
         request builder), 5 (TUI re-grant picker carries the target's
         conditions with its overrides — sending the markers without bodies
         would be refused, dropping both would widen the task), 6 (WebUI
         override rows gain a condition field; re-grant dialog prefills it
         from `grantConditionSpecs`; resume dialog's open override sends them),
         8 (wasm `grantConditionsFromOpts` on setCaps / startInteractive), 11
         (`conditions=CAPS:COND` on the `ls` row), 12 (`conditions_by_cap`), 13
         (CLI whoami fetches its own row for the bodies), 17 (TUI detail
         `conditions:` line), 20 (WebUI row meta), 22/23 (snapshot
         `grantConditions` / `grantConditionsByCap` / `grantConditionSpecs`),
         24 (resume without scope keeps the recorded conditions server-side;
         a body for a scope the request does not write is refused), 25
         (`grant_conditions_present` on the open; stream id 0 = none
         elsewhere), 27/28a (cli builders `openBodies`, `SetCapsWith`,
         `credentialIssueRequest`, `scheduleBodies`; TUI `Authority.opts`
         guard extended), 28 (WAL `cond`, schedule store `cond`), 31 (a marker
         without its body reads `(condition unknown)`, never elided), 32 (Go
         renders and parses; JS only joins a row's caps label to the typed
         text), 33 (a condition with no matching --scope-for errors before
         sending), 34a (the field appears only where one condition kind applies
         to every bit of the row), 37 (spec: outside_condition status), 39
         (spec Surfaces rows walked), caps audit scope cell (`… if COND`).
         Live: CLI ls / --json / caps audit, TUI detail + `a` re-grant apply +
         cmdline open in a PTY, WebUI re-grant dialog prefill + apply, command
         input open, Compose background open with a row condition (headless
         Playwright; the MCP browser had no X server), all on a dummy.
omitted: 9/26 (`caps set-defaults` takes no condition: a condition belongs to
         the override named on the same line; Compose rows feed fresh spawns
         only, a resume never takes them — tested), 15 (no new bit), 16 (TUI
         task table has no scope column), 29 (the caps set result line prints
         no overrides either), credential ls row (prints base scope only, no
         overrides — pre-existing; the credential's `ls` row shows both),
         35/36 (README and agent skills: deferred to the spec's last plan,
         when exec_run actions exist — ledgered), what-if (predicts targets,
         not objects)
missed:  none found by this walk

### 2026-11-29 (pre-landing) — `TaskInfo.extra_args`: a TUI/WebUI resume sends the task's agent args

done:    4 (`y` ResumeEdit: the resume `r` sends, as a `session new` line on
         the command line, one `--agent-arg` per recorded arg), 5 (background
         form gains an `agent args` field — new open empty, resume prefilled,
         shell-quoted), 6 (WebUI Resume… args box prefilled; task sheet
         `extra args:` line), 11 (`extra-args=` on the `ls` row, `none`
         included), 12/14 (`extra_args` in the shared taskJSON, `[]` included),
         17 (TUI detail `extra args:`), 21, 22/23 (wasm snapshot `extraArgs`),
         24 (per path: r/R/u/U, D, workspace apply and WebUI one-click send the
         recorded args under the task's own agent only; TUI cmdline, CLI and
         the one-shot popup send what is typed; `--exact` unchanged), 26 (the
         WebUI one-click resumes and the feed's quick resume stopped sending
         Compose's args box), 27/28a (every TUI resume build enumerated: r
         pinned and its picker retry, u/U, D, workspace, background form),
         31 (`none` printed, never elided; the redacted parent row drops the
         args like the prompt), 32 (Go `cli.ShellQuoteArgs` for shlex lines,
         JS `argsLine` as `tokenize`'s inverse, each round-trip tested), 35
         (README orientation keys, sandbox README "Resuming keeps the args"),
         37 (new spec 2026-11-29-resume-agent-args-design.md), 39 (its
         Surfaces table walked live on a dummy: TUI d / y / r / background
         form, WebUI sheet / Resume… / one-click, CLI ls / --json).
omitted: 16 (TUI task table: no launch-settings column), 20 (WebUI row meta
         carries neither prompt nor flags; the sheet shows them), the TUI
         one-shot popup's resume field (typed id; refilling a field the
         operator may have typed into is a different control), the TUI
         schedule form (had no args field before; not a resume).
missed:  none found by this walk

### 2026-11-29 (pre-landing, continuation) — TUI schedule form gains `agent args`

A continuation of the walk above, re-asked of the new field rather than
carried over.
done:    5 (schedule form `N`/`E`: the background form's `agent args` field,
         now in both schedule Tab orders), 24 (new: one `--agent-arg` per arg
         on `schedule new`; edit: prefilled from `ScheduleForm.AgentArgs`,
         sent only when changed — replace, or `--no-agent-args` when emptied
         — through the existing `cli.ScheduleEditArgs`, no second builder),
         25 (edit presence: untouched field sends nothing, as the other edit
         fields), 28a (the form's two builds, `ScheduleArgs` and
         `scheduleFormValue`, both read the field), 33 (an unparsable field
         errors before sending), 37/39 (spec Surfaces row flipped from
         omitted, M8 measured live on a dummy: new, change, empty).
omitted: none new. The previous walk's "TUI schedule form" omission is
         withdrawn by this one.
missed:  the previous walk's omission was a missing field, not a design
         choice — found when the operator asked which surfaces take args

### 2026-12-01 (pre-landing) — sandbox reaches a server on the host's loopback

S-trigger only ("changing the server addressing an agent is launched with");
1–39 `n/a`: no operator-visible field, option or action.
done:    S4 (the gVisor map is used only with a firewall, since the mapped
         address reaches every host-loopback port; measured live through
         local-harness + `sandbox-bash`: runc proxy / `--firewall` /
         `--no-firewall` and gVisor proxy connect, an unrelated host-loopback
         port is blocked under each firewall and open with none),
         S5 (`HARNESS_SERVER_CID` is now passed by value, not by the
         `HARNESS_*` prefix loop, because gVisor rewrites its host; the CID
         parse moved out of the firewall block, and an unparsable port still
         means no carve-out AND no forward),
         S6 (sandbox README: the control-plane bridge and "gVisor runtime";
         `probe.sh` unchanged — its `server_other_port` already probes port 22
         of the CID's host, which is the mapped host loopback under gVisor;
         no image rebuild or slot restart: the wrapper is read per launch).
omitted: gVisor with an IPv6-loopback server (warns; pasta's map is IPv4),
         a server behind `HARNESS_PROXY_VIA_RUNNER` (unchanged, still unhandled).
missed:  —

### 2026-12-02 (pre-landing) — a kiro agent, and a typed initial prompt

S-trigger (adding an agent) and 1–39 for `agent inbox --hook` (a hook-only
CLI flag) and the runner's `--agent-interactive-prompt` (not an operator verb).
done:    1 (`agent inbox --hook claude|codex|kiro` declared in
         `cli/verb/table.go`; CLI-only, as the row already was),
         2 (`--hook` requires `--user-prompt-submit-hook`, a `Requires` rule),
         35 (README: preset list, the argv-template paragraph, transcripts),
         36 (supervising-workers: kiro's transcript files; mirrors copied),
         37 (pillar A spec: "Amendment to A-D3", the reversal recorded as one),
         S1 (`kiro` in `KNOWN_AGENT_PRESETS`, `sandbox-kiro` derived through
         `_SANDBOX_AGENT_ARGS` with `--trust-all-tools`),
         S2 (`kiro-in-podman.sh` symlink and its basename arm),
         S3 (wrapper arm: host bin, two config mounts, mount auth only),
         S4 (`A_DOMAINS` measured under `--firewall-proxy` by reading DENY
         lines with the list empty),
         S6 (sandbox README, runner-up.md, probe.sh's config regex and
         credential list).
omitted: S4 under `--firewall` (ip mode) and a region other than us-east-1
         (unmeasured, said in the wrapper and README); interactive kiro inside
         the container (unmeasured); `check_agent_releases.py` has no kiro
         source (not on this list, noted so it is not read as covered).
missed:  —

### 2026-12-04 (pre-landing) — roots file: per-root worktree / inject, the open's choice, worktree_mode

1–39 for a runner field (per-root modes), two open options
(`--worktree` / `--inject` pairs) and a capability bit.
done:    1, 2, 5 (TUI background / resume / schedule form), 6 (Compose
         selects, the Resume… dialog, schedule-edit "default" only while none
         is stored), 11, 12, 15, 18, 18a (first root keeps its mark; the path
         is truncated, not the mark), 22, 23 (`rootLabels` beside raw
         `roots`), 24, 25, 26, 27, 28, 28a, 30, 32 (`cli.RootLabel`), 33, 34a,
         35 (operations.md "Runner roots", architecture.md), 36, 37 (spec §8),
         39 (§5.6 walked: the startup log did not name the roots file — fixed
         in this walk).
omitted: 4 (r/R carry no choice; `y`'s prefilled line takes the flags),
         16/17/20 (a task's recorded worktree mode is displayed nowhere; only
         `+skills` shows its injection — not in the spec's surfaces),
         31 (marks only on a root that differs from the default, per the
         spec; unmarked is ambiguous only for a runner that declared no
         modes — put to the operator).
missed:  —

### 2026-12-04 (pre-landing) — roots file reread: roots_file_error, runner_updated, max_tasks in the file

1–39 for a runner field (`roots_file_error`), a status event kind
(`runner_updated`) and a file key (`max_tasks`, no verb).
done:    11, 12 (`roots_file_error` on the row and in `--json`, omitted when
         absent), 18 (TUI detail `roots file:` line), 18a (`!` before the
         roots cell — the path is truncated, never the mark), 6 / 23 (WebUI
         runner row under its roots; `rootsFileError` on the bridge), 24 (a
         removed root: new opens refused, a held task keeps git/exec/
         transcript — the per-path meaning written as spec R11), 31 (shown
         only when an error exists: an existence gate, not a value elision),
         35 (operations.md, /runner-up), 37 (roots-file spec §8 notes D9
         revisited), 39 (reload spec §5.5 walked: agent-runner help, ls,
         watch — prints every kind by name, no change —, TUI refresh on the
         event, WebUI polls).
omitted: 36 (the harness-cli skill's `ls` example row does not list every
         optional suffix; the error is an operator concern, not an agent's).
missed:  —

### 2026-12-04 — SKIPPED: image claude and `--image-agent` removed (ad9fc20b)

S1–S6 trigger (an agent's bin resolution changed: claude lost its image
fallback) did not fire; noticed on the next walk, when S3 still listed
"image fallback". S3's wording fixed in that walk.

### 2026-12-04 — `HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>` (egress domains per agent)

S1–S6 for an egress-domain change (replaces `HARNESS_SANDBOX_PI_DOMAINS`).
done:    S3 (override applied after the table, per agent; S3 wording updated),
         S4 (firewall modes only; injection still empties it; measured under
         `--firewall-proxy`), S5 (rides the `HARNESS_*` forward like the pi
         variable it replaces), S6 (docs/sandbox-agents.md, sandbox-security.md,
         wrapper header; summary line `agent-domains=<list>|none`).
missed:  —

### 2026-12-04 — `--isolated-state`, `HARNESS_SANDBOX_ISOLATED_SEED`, `HARNESS_SANDBOX_RUN_ARCHIVE`

S1–S6 for a new credential mode on every agent (and injection no longer the
default under it).
done:    S3 (`A_RESUME_ARGS` per agent, from the presets' resume templates and
         each host `--help`; the isolated root derives from `A_CONFIG_MOUNTS`;
         S3 wording names the new field), S5 (both new variables were forwarded
         into the container by the `HARNESS_*` prefix — the archive's path
         included; added to the exclusion arm, test
         `test_host_paths_not_forwarded`; S5 wording names the arm), S6
         (docs/sandbox-features.md section, sandbox-agents.md, sandbox-security.md,
         README's docs table, wrapper header; probe's `config_history` already
         prints `SANDBOX_HISTORY`, which now reads `isolated`).
omitted: S1 (no preset change: every sandbox preset's resume template passes
         its resume argument, so a resume of an isolated task exits 2 by
         design, said in the docs), S4 (no domain change; `--inject-auth` under
         isolation keeps its proxy-only check). Pre-existing, not fixed here:
         `HARNESS_SANDBOX_CLAUDE_TOKEN_FILE`, `…_RELAY_BIN`, `…_PI_PKG`,
         `…_OPENCODE_BIN` (host paths) still reach the container's env.
missed:  —

### 2026-12-09 — issue tracker (`issue` verbs, `issue_edit` / `issue_decide`, Issues modal / dialog / compose tab)

1–39 for a new verb family plus two capability bits; walked once at the end of the
feature, the verdict per number is in the spec's "Surface audit"
(`docs/superpowers/specs/2026-12-09-issue-tracker-design.md`). S1–S6 did not fire.
done:    1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 14, 15, 17, 20, 21, 22, 23, 24, 25,
         26, 27, 28, 28a, 29, 30, 31, 32, 33, 34a, 35, 36, 37, 39.
omitted: 16 (no issue column in the TUI tasks table; `From` reads `issue`, the
         detail popup names it), 19 (picker rows choose a task, an issue is not one),
         and from item 39: the WebUI sketch's `[open ▾]` state filter.
         The spec said "an Issues table" for the TUI; shipped as a `Y` modal because
         a fifth table broke the 80-cell tab bar — recorded as an amendment.
missed:  none by the walk. Found by DRIVING it, not by a number: an issue closed
         `task_cancelled` while its task read Succeeded (Cancelled is provisional
         for a started task). Items 1–39 ask about surfaces, not about a status
         the feature derives from another subsystem; the closest is 39's "check
         against what shipped", which needs a live run to see this.

### 2026-12-10 — `issue decide --task` / `--resume-conversation` (resume an ended task for an issue)

A new option on an existing verb, walked at the end; verdicts in the issue-tracker
spec's Amendment 4. S1–S6 did not fire.
done:    1, 2, 3, 5, 6, 9, 11, 12, 14, 15, 20, 21, 24, 25, 26, 27, 28, 28a, 29, 30,
         32, 33, 34a, 35, 36, 37, 39.
omitted: 6 for the OLD page's dialog (bug fixes only while both pages run,
         operator 2026-12-09; `next/kernel/ratchet_test.mjs` fails on new
         createElement there) — the option reaches it through its command line.
missed:  none by the walk. Item 15 nearly: `issue_decide`'s catalog line was
         updated first and `resume`'s, which ALSO enumerates its verbs, only on
         re-reading the item. Found by driving: the picker's radio/checkbox were
         squeezed to dots by long labels in the narrow detail pane (34a's
         "same kind of control" passed; nothing asks about the control's SIZE).

### 2026-12-10 — caps requests counted where the operator looks (issue 155514e5: `ls wanted=`, `overview`, TUI header on every screen, WebUI chip / nav)

1–39 walked at the end, for a display-only change (no wire, no option). Verdicts
in the caps-request spec's D13 amendment and Surfaces table. S1–S6 did not fire.
done:    11 (`ls` rows `wanted=`, and a `wanted: unknown` line when the list fails),
         12 (`ls --json` `wanted` on every row, `caps_requests_err`), 7 / 1
         (`ls` and `overview` declared Sends gained `caps_request_list` — the
         client guard refuses an undeclared kind), 23 (the wasm overview JSON
         reads the list), 31 (zeros printed on `overview`, the TUI header, the
         chip and the hub row; the nav badge alone is absent at zero, recorded as
         a decision in D13), 35 n/a → docs/capabilities.md + docs/tui.md instead
         (README has no caps-request section), 37, 39.
omitted: 14 (`session ls` reads no caps-request list: its rows carry no
         `wanted`, absent rather than `[]`), 16 / 17 / 20 / 21 (the TUI task
         table and detail, the WebUI row and detail carry no `wanted`: the
         operator named five places, and each of them leads to the list),
         36 (agent skills: a task's own `ls` shows its `wanted=`; no new action
         for an agent to take).
missed:  none by the walk. Found by DRIVING: the wide nav badge, absolutely
         positioned on the icon, covered the label; and C2's bitwise regex reads
         `&& capsReq` as a mask operation (renamed the variable, not the rule).


### 2026-12-10 — `issue stats` (filed / closed / open per time bucket; TUI `S`, WebUI 統計)

A new verb with a new wire kind, walked at the end; verdicts in the issue-tracker
spec's Amendment 10. S1–S6 did not fire.
done:    1, 2, 3, 4, 6, 7, 8, 10, 15, 24, 25, 27, 28a, 29, 30, 31, 32, 33, 34a,
         35, 36, 37, 39.
omitted: 6 for the OLD page (frozen while both pages run): no 統計 view there,
         `issue stats` on its command line only.
missed:  none by the walk. Item 15 fired as the item says it would for a new
         verb on an existing bit, and found an older gap with it: `issue_decide`'s
         catalog line never named ls / show. Found by driving: the 期間 select's
         label was cut at 390px (nothing in 1–39 asks about a control's text
         fitting; 34a asks only for its kind).
### 2026-12-10 — reads after a runner restart answered by a runner on the same host (issue 16a78b4f: `runner_ambiguous`, `ReadRunnerAnswer.other_runner`, `RunnerHello.isolated_state`)

1–39 walked after the code, for a new status on five enums, a response note
and a persisted task field; no option, no verb. S1–S6 did not fire (no agent
argv changes; the runner only READS its profiles' args for `--isolated-state`).
done:    28 (`task_assigned` `runner_key` / `runner_hostname` / `runner_isolated`;
         an older record replays as an unknown host, which matches no runner —
         the walEventJSON round-trip guard caught the first omission), 29 / 30
         (the note says which runner answered; the TUI's goes to the git header
         and the `transcript get` result line), 31 (the note is gated on another
         runner having answered, never shown blank), 36 (supervising-workers
         transcript paragraph, embed + both mirrors), 37 (pillar B and C
         amendments), 39 (the operator's decision is the matrix: transcript,
         git, file ls/pull, host log; exec / forward / writes stay on runnerOf,
         each tested).
omitted: 17 / 18 / 18a / 20 / 21 / 23 (`AssignedHost` and `isolated_state` are
         shown nowhere: they need TaskInfo / RunnerInfo fields; recorded in the
         pillar B amendment), file pickers in the TUI and both WebUIs (ListFiles
         drops the note: a file op needs a Running/Detached task and the server
         fails a runner's tasks when it disconnects, so another runner answers
         only during that teardown; `file ls` on CLI/TUI cmdline prints it),
         the WebUI transcript files list and download (reached only from under
         the session list's note).
missed:  —

### 2026-12-12 — the re-grant UIs open on --also-schedule for a schedule-bound task (issue ad62780f)

A default change on two controls; server, CLI and wire unchanged. The change
it follows (e4534200, `caps set --also-schedule / --task-only`) has no entry
here: that walk was not recorded. S1–S6 did not fire.
done:    5 (TUI picker row opens on also-schedule; `Problem` no longer holds
         apply), 6 (new WebUI dialog: also-schedule radio checked, 適用 enabled;
         both driven live, each path checked against the schedule's
         `edited_at`), 26 (the default is per-dialog, from the target's own
         binding, not a session default), 29 / 30 (result lines unchanged: they
         already named the schedule write), 33 (the server still refuses a caps
         set naming neither flag: the UIs now always send one), 37 (spawn-limits
         spec amendment, recorded as a reversal of S's "no default"),
         docs/schedules.md.
omitted: 6 for the OLD page (bug fixes only while both pages run): its dialog
         keeps the no-default radios; said in docs/schedules.md and the spec.
missed:  —

### 2026-12-12 — `issue edit --proposal N --text T` (issue 7be6cca3)

1–39 walked after the code, for two flags on an existing verb and a wire
field; S1–S6 did not fire.
done:    1 / 2 (two rows, Requires both ways, AtLeastOne, validate), 5 (TUI `E`
         form rows), 6 (new page edit form boxes), 8 (MCP schema golden),
         10 / 29 / 30, 22 / 23 (both forms fill from raw texts), 24 / 25 / 33
         (`proposal_present`; proposal 0 is a number), 27 / 28a, 36, 37, 39.
omitted: 6 / 34a on the old WebUI page (frozen; command line only).
missed:  none by the walk. Found by building the TUI rows, not by an item: a
         bubbles textinput turns `\n` into a space, so an edit form compared
         against the STORED text reads an untouched multi-line value as changed
         and re-sends it flattened. The body row had shipped that way; nothing
         in 22 ("prefill from raw values") asks whether the control can HOLD
         the raw value it is filled with.

### 2026-12-12 — a runner's build revision (issue 775b6457: `RunnerHello.build` behind `version >= 2`, `RunnerInfo.build_reported` + `build`, `agent-runner --version`)

1–39 walked after the code, for a new runner field; no option, no verb on the
operator grammar. S1–S6 did not fire (no agent argv or env change).
done:    11 (both `ls` row renderers, `rev=<12 hex>`), 12 (`build_reported` /
         `build_revision` / `build_dirty`, never omitempty), 18 (`build:` full
         commit), 18a (`Rev` column from 145 cells, measured; the Link test's
         "Link sits before Roots" now admits Rev between), 23 (`rev` /
         `revDetail`; no raw value: nothing re-parses it), 24 (a streamed hello
         keeps the build inline; a roots reread carries none: fixed per
         process), 25 (presence is the version gate on the hello and a bit on
         RunnerInfo: unreported ≠ unstamped), 27 / 28a (one builder,
         `buildRunnerHello`), 31 (`unreported` / `unstamped` spelled out), 32
         (`cli.RunnerRevisionStr` / `RunnerRevisionDetail` render for all three
         UIs), 34 (`runnerColsFor` + `rebuild`), 35 (docs/operations.md).
omitted: 13 (`whoami` describes the caller; a runner's build is a runner field,
         which `ls` shows under runner_view), 19 (the runner selects in both
         WebUIs pick a host; a build does not choose one).

### 2026-12-12 — a decision's task shows its own issue with no bit (issue 6de720e0: IssueShow defers `ClauseIssueRead`, `Principal.OwnIssue`)

1–39 walked after the code, for an authorization rule on an existing verb; no
option, field, wire or display change. S1–S6 did not fire.
done:    15 (`issue_edit`'s catalog line names the exception), 24 (show's two
         paths written down: the own issue with no bit and no scope, any other
         through the bit and its reach; a held bit never narrows the own issue),
         35 (`docs/issues.md`), 36 (supervising-workers' issue paragraph, embed
         + both mirrors; the worker itself learns it from the decision prompt,
         D14's template), 37 (Amendment 11 + D7), 39 (the decision line by
         line: show own w/o bit, others refused and still recorded, reach from
         the task row, the three requested tests).
missed:  1 / 24 — `issue show`'s own help (its row in `cli/verb/table.go`, and
         the MCP golden built from it) still said "Needs issue_edit or
         issue_decide". The walk read 1 as "no new option" and 24 as "the docs
         say both paths"; the verb's help is where a path's rule is stated
         too. Found by the next walk (issue_view) grepping that sentence.
### 2026-12-12 — `issue_view`, a read-only issue bit (0x4000000000; `all` 0x7fffffffff; ClauseIssueRead reports issue_view)

1–39 walked after the code, for a new capability bit on an existing gate; S1–S6
did not fire.
done:    4 / 5 / 6 / 8 (the TUI picker, the WebUI chips and the wasm
         `capList` all list `cli.GrantableCaps()`, so the bit is there with no
         per-surface edit; bit 38 through capHas / capOr / capXor tested), 1
         (three verbs' help: `issue ls / show / stats` name the bit; MCP golden
         regenerated), 15 (catalog line, audit tier weak with "also done by"),
         24 (a read refusal now names and records issue_view, not issue_edit),
         28 (persisted grants are numbers: an old `all` lacks the bit,
         documented), 35 (`docs/capabilities.md`, `docs/issues.md`), 36
         (granular names + issue paragraph, embed + both mirrors), 37
         (Amendment 12, D6, D7), 39 (the supervisor's list item by item).
omitted: the WebUI "issue を見張る" preset stays `issue_edit` (a watcher files;
         the preset is the IA spec's to change); its comment is corrected.
missed:  —

### 2026-12-12 — `--nonessential-traffic` (issue 3aee55d8: claude's `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC` left out, for Remote Control with `--mount-auth`)

S1–S6 for a change to what env an agent is launched with; 1–39 too, since it
is a new option, but it reaches the operator grammar only as an opaque
`--agent-arg` value, so no verb row changes.
done:    24 (resume: the TUI / WebUI resumes and `--exact` resend a task's
         args, so the flag carries over like every wrapper control; plain
         `session new --resume` does not, as documented), 33 (another agent
         exits 2; `--no-firewall` warns that it never sets the variable rather
         than ignoring the flag silently), S3 (`A_NONESSENTIAL_ENV` in the
         agent table, filtered right after it so the podman and firecracker
         paths both read the result; S3 wording names the field), S4 (firewall
         only: argv tested in proxy and ip modes, `--no-firewall` warns; live
         in proxy mode, the container's env had the variable without the flag
         and lacked it with), S6 (docs/sandbox-security.md, runner-up.md,
         wrapper header, summary `disable-nonessential-traffic=set|omitted`,
         probe's `config_firewall`).
omitted: 37 (no spec: the default is unchanged and the issue's decision is the
         record), the firecracker path untested (its `fc_env` reads the same
         filtered `A_FW_ENV`; no KVM run here), S1 (no preset change: a
         per-task `--agent-arg`).
missed:  —

### 2026-12-12 — `issue decide` takes `session new`'s options minus a stated list (issue b622841c)

1–39 walked after the code, for fifteen `session new` rows newly taken by one
verb; verdicts in the issue-tracker spec's amendment for it. S1–S6 did not fire.
done:    1, 2, 3, 5, 6, 7, 8, 15, 24, 25, 27, 28a, 32, 34a, 35, 36, 37, 39.
omitted: 6 for the OLD page (frozen): the options are on its command line only.
missed:  none by the walk. Item 15 fired: `record_persist` and `worktree_mode`
         gate the new options, and their catalog lines named only spawns. Found
         by a test, not the list: nine more rows made the TUI decision form
         taller than 24 lines (nothing in 1–39 asks whether a form still fits;
         34a asks only for the kind of control) — the form now scrolls.

### 2026-12-14 — `reparent` bit: a task moves a descendant inside its own subtree; the mover is recorded

1–39 walked after the code; the reversal of "operator-only" and every decision are
in the task-reparent spec's Amendment. S1–S6 did not fire.
done:    1 (`caps set-parent` row: help text and notes name the bit and the
         bound), 7 (dispatch unchanged), 11 (`reparent=<actor> (<age>)`, only
         for a moved task), 12 and 14 (four `parent_changed_*` JSON fields, the
         row struct is shared with `session ls`), 15 (`CapDescription`, tier
         mid), 17 (TUI popup `reparent:` line), 20 and 21 (WebUI old row, new
         sheet), 23 (wasm `reparent` label), 24 (plain / swap / operator / task
         paths each written down), 28 (WAL `parent_changed_by` / `_at`; a record
         without them replays as never moved), 31 (printed only when moved:
         absence, not a measurement), 33 (an out-of-reach target or parent is
         refused, never clamped), 36 (supervising-workers, embedded source and
         both mirrors), 37 (Amendment), 39 (the spec's Surfaces rows 24 and 35
         marked reversed).
omitted: 13 (`whoami` states the caller's authority, not its link history),
         16 (TUI table has no creator column either), TUI `ParentChanged` age
         does not tick between snapshots, unlike `authority_age_ms` (the next
         snapshot refreshes it).
missed:  none by the walk.

### 2026-12-14 — a grant outside the granter's bound is refused, not trimmed; `all` is every bit (issue ebd67840)

Walk of 1–39 for a behaviour change with no new field and no wire change. `done`/`omitted`; everything unlisted `n/a`.

- 15 `done` — `cli/verb/caps.go` DELEGATION help paragraph says a bit not held / not delegable is refused by name and that `all` is every bit (the `all` description there already read "full capability set").
- 24 `done` — every grant site: all go through `grantFor` (open, resume re-grant, schedule new/edit, task `caps set`, issue decide, credential new/rekey); a schedule firing and an issue start write the stored grant and refuse nothing (written down in the spec Amendment and `docs/capabilities.md`). Scope ranks and `caps set --cascade` stay clamped: `omitted`, not decided (spec marks it an open question).
- 25 `n/a` — presence bits are unchanged: only a half that is being written is checked (`u.Caps`, `u.DelegateCaps`).
- 29 `done` — the refusal names the bits and the reason (`caps refused: cancel not held by you; spawn outside what you may delegate (whoami: delegate=…)`).
- 33 `done` — this is the item: the typed `--caps` / `--delegate-caps` either takes effect or errors.
- 36 `done` — `runner/agentskills/supervising-workers/SKILL.md` and both mirrors (byte-identical, `TestMirrorsMatchEmbeddedSkills`).
- 37 `done` — `docs/superpowers/specs/2026-10-22-delegation-bound-design.md` (rows marked REPLACED + Amendment) and `docs/capabilities.md`.
- 39 `done` — the spec's own matrix is the grant sites above.
- TUI and WebUI forms (items 5, 6, 9, 19, 22, 34a) `omitted` — they send `--caps` through the same wire request and show the server's refusal text through their existing error path; the new text was not looked at in a browser or the TUI.
- Live check: `scripts/verify_authz` `bound-caps/*` (4 new cases) run against a dummy harness built from this tree, 13/13 PASS. `verify_authz` is not part of `make test` or `land.py`.

### 2026-12-14 — `schedule run` reports the firing's outcome; `--allow-skip` (issue 903210b2)

1–39 walked after the code, for a new response field (`ScheduleResponse.outcome`)
and a new flag on one verb. S1–S6 did not fire.
done:    1 (`schedule run` row: `--allow-skip` and a note on the skip error),
         4 (TUI `n` sends no flag: a skip is an error line naming the outcome),
         6 (old and new WebUI Run-now buttons: unchanged calls, the skip arrives
         through their existing failure line), 7 (`cmdline.js` passes the flag to
         `scheduleRun`), 8 (wasm `scheduleRun(id, {allowSkip})`), 24 (the flag is
         declared on `run` only; key and buttons never carry it), 27 and 28a (one
         funnel, `cli.ScheduleIDWith`; the TUI now hands it the whole action
         instead of rebuilding it from sub + id, which would have dropped the
         flag), 29 (`schedule run <id>: not fired: skipped_busy: …`), 33 (the item:
         a skip is no longer reported as a run), 36 (supervising-workers, embedded
         and both mirrors), 37 (pillar S Amendment 2026-12-14), 39 (pillar S
         Surfaces: CLI, TUI key and cmdline, WebUI dialog and cmdline all reach
         `ScheduleIDWith`).
omitted: none.
missed:  none by the walk.

### 2026-12-14 — workspace copies on the server: push / pull / rename, `--server` (issue 4252b21c)

1–39 walked after the code, for three new verbs, a `--server` flag on three
verbs, two capability bits and a new config key (`server-rev`). S1–S6 did not
fire. The per-number verdicts are in the spec
(`2026-12-14-workspace-server-copy-design.md`, "Surface walk").
done:    1, 2 (`--as` with `--force` refused in `workspace.Pull`), 3, 5 (new
         `WorkspaceCopiesModal`, batched runes tested), 7/8 n/a by 10's omission,
         10, 15 (`caps` catalog + audit tiers for both bits), 24 (NAME default
         per surface; `--server` per verb), 27/28a (one funnel:
         `cli/workspace.Push` / `Pull`, called by CLI, TUI cmdline and the
         screen), 28 (`workspaces.json`, a new file; no WAL record), 29, 30 (the
         screen covers the results pane — found live, fixed with a status line),
         31, 33, 35, 37, 39.
omitted: 6 / 7 / 8 (WebUI: not built — spec W10 revised to say so).
missed:  30 at first — caught by the dummy-harness run, not by the walk.

### 2026-12-14 — `record get --format text` and `--tail N` (issue d39f9814)

1–39 walked after the code, for a new format value and a new flag on one verb.
S1–S6 did not fire.
done:    1 (`record get` row: `text` in `--format`, `--tail` FlagUint, the
         raw/asciicast + tail refusal in Validate; MCP's `record_get` gains
         `tail` from it), 2 (the same refusal in `cli.CheckRecordGetTail`,
         which RecordGetWith runs, so the wasm path that skips Validate is
         covered), 6 (both WebUIs: `⤓ .txt` beside raw / .cast via the shared
         `recordSheetModel` / `recordDownloadName`), 8 (wasm `recordGet` passes
         tail 0), 24 (tail per format: text applies, raw/asciicast refuse; on
         the TUI, text needs no `-o`), 27/28a (one funnel, `cli.RecordGetWith`,
         called by CLI, TUI cmdline and wasm), 33, 35 (`docs/cli-workflows.md`,
         `docs/tui.md`), 36 (session-debugging, embedded and both mirrors), 37
         (pillar A amendment to A-D27/A-D28), 39 (A-D28's surfaces).
omitted: --tail on the WebUI (a download is the whole record; tail exists to
         keep a paste short), 38 (live panes render the ring, not records).
missed:  none by the walk. Live, each on a dummy harness: CLI, TUI cmdline,
         the classic WebUI dialog and the `next/` records screen in
         Playwright (⤓ .txt pressed, the file plain text), MCP `record_get`
         over stdio (text + tail, and the raw + tail refusal).

### 2026-12-14 — the workspace picker's `p` edits a task's `resume-prompt` (issue 1323a7ab)

1–39 walked after the code, for a new picker key over an existing file key.
S1–S6 did not fire.
done:    1 (`workspace save` row: `--resume-prompt` stays `CmdlineSurfaces:
         CLI`, its SurfaceReason now names the picker's `p`; the TUI
         SurfaceNote lists resume-prompt), 5 (`tui/workspacepicker.go`
         `BeginPromptEdit` on the `f` editor's input; `tui/overlays.go` binds
         `p`; a batched burst after `f`/`p` now goes to the input — it was
         read as picker commands for `f` already), 19 (the picker row shows
         `prompt: <24 cols>`), 24 (per path: picker writes and removes it
         under `Policy`; CLI save first-time blocks only; TUI `--all` keeps
         it; TUI line refuses the flag), 25 (an empty value is a parse
         error, so `""` is unambiguously "no key"), 27/28a (the picker's one
         `workspace.Task` literal in `Result` carries it; `Merge` is the one
         funnel), 30, 31 (shown on the key's existence), 32
         (`workspace.ValidateResumePrompt`, no copy), 33 (TUI `workspace save
         --resume-prompt x` → "flag provided but not defined", seen live),
         34a (same one-line input as `f`), 35 (`docs/workspace-config.md`;
         README defers to it), 37 (third 2026-12-14 amendment; N5 marked
         reversed in place), 39 (that amendment's surfaces table).
omitted: 6 / 7 / 8 (WebUI: no workspace — no file).
missed:  none by the walk. Live on a dummy harness, keys sent one per
         `session send`: `p` → typed → Enter → Enter wrote the line; reopen
         showed it, Ctrl-U + Enter + Enter removed it; a hand-written value
         survived an untouched save.

## 2026-12-16 — workspace server copies on the WebUI (Amendment 1)

done:    1 (five `ModalSurfaces` WebUI rows), 6 (`next/manage/workspaces.js`; the old page is frozen), 8
         (`cmd/harness-webui-wasm/workspace.go`), 10, 24, 25, 27 (`PushForm`),
         29, 30, 31, 32/34a (the form's text is Go's `Block`; the page asks
         `workspaceFormCheck` per keystroke), 33, 35, 37 (Amendment 1), 39
         (the Surfaces table's WebUI rows).
omitted: `apply` / `detach` on the WebUI (bind local ports; TUI only).
n/a:     7 (nothing typable, no `WebUIDispatch`).
missed:  none by the walk. Live on a dummy harness with Playwright: invalid
         forward disabled Save with Go's message; Save `rev 1`; a CLI push
         made it stale; Save refused and revealed Overwrite; Overwrite `rev 3`;
         Rename and Delete confirmed and reported. The first screenshot showed
         the forward input too narrow (CSS fixed).

## 2026-12-16 — issue archive (Amendment 15 of the issue tracker; `2026-12-16-issue-archive-design.md`)

done:    1 (rows `issue archive` / `issue unarchive`, `ls --archived`), 3/4/5 (TUI `A` `a` `u`), 6 (`next/manage/issues.js`: 📦 toggle,
         Archive, Unarchive; old page frozen), 7 (`WebUIDispatch` Fns), 8 (`issueArchive` / `issueUnarchive`, `issueList({archived})`,
         `issueShow.archived`), 10/29/30, 15 (`issue_edit` description), 24/25/33 (per-path rules; wire bits for `ls`'s flag and
         `show`'s answer), 27/28a (`IssueIDWith`, `issueList`), 28 (`issues-archive.json`, crash-between-writes rule),
         31 (`archived` always in `--json`), 32, 35 (README, `docs/issues.md`, `docs/tui.md`), 36 (supervising-workers x3), 37 (spec +
         pointer + D24 marked in place), 39 (the operator's table row by row).
omitted: 6 on the old page (frozen, bug fixes only).
n/a:     9/26, 11–14, 16–21, 18a, 22/23, 34, 38.
missed:  none by the walk.

## 2026-12-18 — machine readings on the runners list (issue 9907147f)

done:    4 (`d` on the TUI's new server row, `tui/actions.go` onDetail), 6 (`next/manage/runners.js`
         MachineGauges + server card), 11/12 (`cli/list.go`: both RUNNERS renderers, a `server` line,
         `host_stats` / `server_host_stats` in `--json`), 15 (`runner_view`'s description), 18
         (`formatRunnerDetail` + `formatServerHostDetail`), 18a (a `Load Mem% Disk%` column at 84 cells,
         Key / Link / Rev re-measured to 116 / 147 / 163, the server as row 0), 23 (`host` / `serverHost`,
         every string from `cli.HostReading`), 24 (a one-task list and a caller without runner_view carry
         no server reading), 25 (a present bit per value and per reading), 31 (`n/a`, `unreported`, stale
         shown, zero printed), 32 (one formatter: `cli/hoststats.go`), 34 (one `rebuild`, cells per
         column pinned across every threshold), 35 (`docs/operations.md`, README table), 39 (the issue's
         design list row by row).
omitted: 6 on the old page (frozen: the row model carries `machine`, nothing draws it); 37 (no spec
         file: the issue body is the design; deviations are in the commit message); 28 (in memory by
         the issue's design).
n/a:     1–3, 5, 7–10, 13, 14, 16, 17, 19–22, 26, 27, 28a, 29, 30, 33, 34a, 36, 38.
missed:  none by the walk. Live on a dummy harness: CLI `ls` / `--json`, TUI at 170 cells (server row,
         column, both `d` popups, a 30 s self-refresh seen as changed load), WebUI next at 1280 and 390.
         The issue's "stop the runner -> stale" is NOT observable: a SIGSTOPped runner's row was dropped
         by the server's GC with its reading 76-86 s old, under the 90 s stale line.

## 2026-12-19 — rendered attach (`--render` on session attach / session new, the grid's `a`)

done:    1 (`cli/verb/table.go` session attach, `cli/verb/spawn.go`: one `render` flag, CmdlineSurfaces
         CLI|TUI with RenderSurfaceReason), 2 (four Exclusive rules: -d / --background / --stream /
         --oneshot), 4 (`tui/grid.go` `a` + its key line; the grid's keys are not in `tui/keys.go`),
         7 (the WebUI refuses the flag — `TestRenderFlagSurfaces`, red when WebUI is declared), 24 (per
         path: attach / attached new / --x11 render; detached forms refused; schedule and issue decide
         drop the flag — they start nothing attached), 28a (the value followed to every splice: CLI
         SessionAttach / Interactive / RunInteractiveX11, TUI DoAttachSession / DoOpenDetachableSession
         / DoOpenX11Session, one splice builder `App.interactiveExecFor`; one objtrsf caller
         `cli.RemoteShell`, test-held), 33 (refused, never ignored), 37 (spec status + §4 items 1/4 +
         §6 as built), 38 (the mirror is itself a screen surface: cursor, title, program status drawn),
         39 (spec §6 row by row).
omitted: 5 (the task list's keys keep the raw attach — spec §6, operator), 29 (the attach message
         does not say "rendered": drawn behind the session, spec §8 left it to the builder).
n/a:     3, 6, 8–23, 25–28, 30–32, 34, 34a, 35, 36.
missed:  the MCP tool surface (no item names it): `session_new` advertised `render`, which its fixed
         `--detach` always refuses. Caught before landing by `TestMCPToolsGolden`; now in its Omit, held
         by `TestMCPSessionNewIsDetached`. Found by the walk: the grid's key line got 21 cells longer
         and pushed `v:view` out below 147 cells — `a` moved after `v`.

## 2026-12-19 — runner update (`runner update <id> [--force]`, TUI `u`, WebUI ⟳ Update)

done:    1 (`cli/verb/table.go` row beside kick), 3/4 (`tui/keys.go` `u` in scopeRunners),
         5 (one confirmation, `tui/runner_keys_modal.go` startRunnerUpdate), 6 (`runners.js` RunnerCard
         ⟳ Update + update line), 7 (WebUIDispatch runnerUpdate, `cmdline.js` case), 11/12 (`ls`
         update=<host>|none; `--json` updater_id / updater_host always present), 15 (`caps.go`
         runner_enroll text), 18 (`formatRunnerDetail` update:), 23 (wasm snapshot updaterHost /
         updaterId), 24 (one verb; CLI needs --force with tasks, TUI/WebUI confirmation = force, MCP
         tool takes force), 28a (one request builder `RunnerUpdateWith`; CLI, TUI, wasm call it), 29/30
         (answer names target and updater, goes to the result surface; outcome as notifications),
         31 (update=none printed), 33 (refused, not ignored), 35 (README docs row), 37 (spec
         amendments), 39 (spec §7 row by row, live).
omitted: 18a (no runner-table column: the detail and ls carry it, the table's width is spent).
n/a:     2, 8–10, 13, 14, 16, 17, 19–22, 25–28, 32, 34, 34a, 36, 38.
missed:  the WebUI parity ledger was planned as a surface and is not one (fixed 219-row audit).

## 2026-12-19 — runner update, continuation: the outcome on the row, not notified

done:    11/12 (`ls` last_update="…" when one exists; `--json` last_update, null when none), 18 (TUI
         runner detail `last update:`, "none since the server started" when none), 23 (wasm snapshot
         lastUpdate, one formatter `cli.RunnerLastUpdateStr`), 31 (absence printed in the detail and the
         card; the ls row gates on the record existing, not its value), 37 (spec decision 10, G4, §7).
n/a:     the rest, as the first walk.
missed:  the first walk did not ask who may READ a notification the server emits for a request whose
         caller holds no `notify` (operator caught it): a server-originated notification is a send
         path too.

## 2026-12-19 — maintenance operations (runner maint / server maint, the server_maint bit)

done:    1 (`cli/verb/table.go` rows runner maint / server maint; runner update kept), 3/4 (`tui/keys.go`
         `u` → maint, server row too), 5 (`tui/maint_modal.go` MaintModal list + one y/n for a restarting
         operation only), 6 (`runners.js` MaintMenu on runner and server cards), 7 (WebUIDispatch
         runnerMaint / serverMaint, `cmdline.js` cases), 11/12 (`ls` maint= / last_<name>= on runner rows
         and the server line, maintenance_error=; `--json` maintenance / server_maintenance, null when
         none), 15 (`caps.go` server_maint entry; runner_enroll names runner maint), 17/18 (runner and
         server detail popups: maint: and records), 23 (wasm snapshot maint / serverMaint, the bridge's
         own strings), 24 (no name = list on every path; only a restarting operation needs --force /
         the confirmation; runner update = runner maint … update), 28a (one builder each:
         RunnerMaintWith / ServerMaintWith; CLI, TUI, wasm call them), 29/30 (answers name the machine,
         the operation and what ends), 31 (maint=none printed; records gated on existence), 33 (unknown
         name refused with the list, not ignored), 35 (README row, operations.md, tui.md), 37 (spec
         amendments), 39 (spec §7 row by row, live: CLI, TUI in tmux, WebUI in Playwright).
omitted: 18a (no runner-table column: detail and ls carry it).
n/a:     2, 8–10, 13, 14, 16, 19–22, 25–28, 32, 34, 34a, 36, 38.
missed:  none found yet. Found live and fixed before landing: a non-restarting operation's answer said
         its machine's tasks would pause or end, and the server's list said its tasks "end" where they
         pause and are re-adopted.

## 2026-12-19 — the server's build on its row (ListResultBody.server_build)

done:    11/12 (`ls` server line rev=<12>, never elided: unreported / unstamped; `--json` server_build,
         null when absent), 18/18a (TUI server row's Rev cell + `build:` in its detail), 23 (wasm
         snapshot serverRevDetail, one formatter cli.ServerRevisionDetail shared with the runner's),
         31 (rev= printed on the server line whenever the line is; gated on the listing carrying any
         server fact, not on the value), 35 (operations.md "Which build the server runs").
n/a:     1–10 (no input), 13 (whoami already prints it), 14–17, 19–22, 24–30, 32–34a, 36–39.

## 2026-12-19 — which machines run the server's build (cli.RunnerBuildVsServer / BuildGroups)

done:    6/20 (WebUI Runners: a build summary, one line per build, and a build badge on every card,
         the server's included), 18a (TUI runner table: the Rev cell leads with ≠ for a build not the
         server's), 23 (wasm snapshot revShort / revVsServer per runner, serverRevShort, buildGroups;
         the comparison is Go's, not restated in JS), 31 (an uncomparable build is said, never
         called same or differs), 35 (operations.md).
omitted: 11/12 (`ls`: rev= already prints on every row and the server line side by side; a marker
         there would change a field scripts read), 18 (TUI detail: the Rev cell carries it).
n/a:     the rest (no input, no option, no new wire).

## 2026-12-20 — skills per root, not per runner (RootLabel [skills]; no runner-row +skills)

done:    11 (`ls` runner rows: agent= without +skills; roots marked [skills] / [no-worktree] /
         [no-worktree+skills]), 18/18a (TUI runner Agent cell and detail without it, roots cell and
         detail marked), 20/23 (WebUI runner card: the +skills badge gone, roots from the bridge's
         RunnerRootLabels; classic page too), 35/36 (operations.md, architecture.md, the embedded
         harness-cli SKILL.md and both mirrors, runner-up.md's mark list).
omitted: 12 (`--json` keeps skills_injected and root_modes: data, not a display).
n/a:     the rest (task rows keep their own +skills: it is that task's root's setting).

## 2026-12-20 — caps approve --scope-for / --grant-condition (caps-request spec D18)

done:    1/2 (two flags on the `caps approve` row, `--grant-condition` Requires `--scope-for`; no
         `--scope` rule, unlike caps set), 4/5 (TUI J `s` / `S` open the authority picker's approve
         mode: override rows only, bits limited to the approved ones, the task's own override bits
         disabled), 6/34a (WebUI 権限 card: 範囲を指定して承認… per bit and …全部承認… per task; the
         dialog is radios + the task checklist + the ports field / action checklist, and 承認 is
         disabled for a state the server refuses), 7 (dispatch unchanged: the bridge parses with the
         grammar), 22 (the dialog reads scopeForSpecs / scope off the snapshot row), 24 (--scope-for
         on caps set REPLACES the overrides with --scope; on caps approve it is ADDED; on reject /
         withdraw / forget refused — in the help Notes, docs and spec), 25 (scope_stream_id 0 =
         none), 27/28a (one builder: cli.CapsRequestDecide; CapsDecideAction literals counted: J's
         a/A/x carry none, the picker's enter carries both), 29/31 (result line names the override
         and condition, or "(the task's own scope)"), 33 (a range on reject refused, not dropped),
         36 (supervising-workers embed + both mirrors), 37 (spec D18), 39 (D18's surfaces, live:
         CLI, TUI J s/S in tmux and the TUI command line, WebUI per-bit and per-task in Playwright).
omitted: 32 (the WebUI builds the CAPS=SCOPE spelling with the existing caps_model.js overrideSpecs,
         a JS mirror older than this change; not moved to a Go export here).
n/a:     3, 8–21, 23, 26, 28, 30 (results go where the siblings' do), 34, 35 (README has no caps
         request section), 38, S1–S6.
missed:  none found yet.

## 2026-12-20 — the credential injector's path rules (SANDBOX_INJECT_ALLOW, relay --allow)

S-walk only: no verb, option or task/runner field changed, so 1–39 did not fire.
done:    S3 (the rules follow A_INJECT; HARNESS_SANDBOX_INJECT_ALLOW_<AGENT> read below the table,
         like AGENT_DOMAINS), S4 (injection already proxy-only), S5 (a runner-env setting rides the
         HARNESS_* bridge: not a host path, left bridged; SANDBOX_INJECT_ALLOW reaches the firecracker
         proxy by the SANDBOX_INJECT_* arm, tested), S6 (probe.sh inject_outside_rules; the features
         doc and kvm-runner README; scripts/sandbox/README.md needed nothing: it points at the doc).
n/a:     S1, S2 (no preset, bin or argv change).

## 2026-12-21 — runner_admin by scope, and the hosts: grant condition

done:    1 (no new flag: --grant-condition's grammar gains hosts:, parsed by one Go function the
         three command lines share; GrantConditionHelp names it), 5 (TUI authority picker: a hosts
         row for exactly runner_admin; on it every rune is text, offered before the key switch, so a
         batched "jjj" lands in the field — seen live), 6/34a (WebUI classic and next: the typed
         condition field ports: already used, with a hosts placeholder and title via
         conditionInputHint; a host list has no existing control to build it from), 8 (the bridge
         parses through verb.ParseGrantConditionList; seen live from the command input), 9 (the
         picker's session-defaults mode reaches it), 11/12/13/17/20/23 (Label prints hosts:…+ports:…
         wherever conditions show; seen live in whoami, ls --json, the WebUI row and next 権限), 15
         (runner_admin's catalog text names the scope reading and hosts:; ScopeNone dropped), 19
         (picker head prints condition=hosts:…), 24 (one condition, every grant-writing path through
         ConditionFromWire; attenuation by containment incl. ports), 28 (WALCondition.hosts; an older
         build reads kind 3 as reaching nothing), 29/30 (outside_condition and outside_reach worded
         by the shared formatters every surface prints), 32 (Label and the parser are the one Go
         pair; JS passes the text through), 33 (a bad name, an IP or port 0 refused at parse), 35
         (capabilities.md, operations.md), 36 (supervising-workers embed + both mirrors), 37 (spec,
         R7 and R9 reversals recorded), 39 (the spec's Surfaces rows, each checked live).
omitted: 22 (the classic re-grant dialog's prefill of a hosts condition was not exercised live; it
         goes through the generic grantConditionSpecs string path).
n/a:     2, 3, 4, 7, 10, 14, 16, 18, 18a, 21, 25–27, 28a, 31, 34, 38, S1–S6.
missed:  34a (operator, same day): the hosts: field was typed whole, kind word and all, on the
         WebUI, and ports: has had the same shape since grant conditions. Continuation walk below.

## 2026-12-21 (continued) — conditions edited without their spelling

done:    5 (TUI: hosts: is two rows, names then ports; the ports row takes digits as the forward
         ports row does; seen live), 6/34a (WebUI next: hosts: as name chips + a port field,
         ports: as a port field, the kind word added when sent; classic: one field each without
         the kind word — the classic page is frozen at its createElement count by
         kernel/ratchet_test.mjs, so no chips there; seen live on both pages).
n/a:     the rest (no grammar, wire or display change).

## 2026-12-22 — to: (host_port_set), the one host and port condition

done:    1 (no new flag: --grant-condition's grammar gains to:, parsed by ParseConditionBody, the one
         function the three command lines share; GrantConditionHelp rewritten), 5/19 (TUI picker:
         one typed to: row for an override of forward_local / forward_remote / runner_admin in any
         combination, replacing the ports row and the two hosts rows; loads the condition's Spec,
         every rune on it is text; a condition admitting nothing is not editable; seen live: the
         row prefilled from a to: and from a ports: condition, a batched "jjj" landing in the
         field, a malformed range refused on enter, the applied grant in ls), 6/34a (WebUI next:
         item chips with a host field and a port field — the kind of control hosts: already had —
         in the override rows and the scoped approval; classic: one field without the kind word,
         the page being frozen at its createElement count; seen live on both: prefill, add with an
         IPv6 host bracketed for the operator, remove, apply), 8 (the bridge still parses through
         verb.ParseGrantConditionList), 9/26 (session-defaults mode of the picker and the WebUI
         spawn form use the same rows), 11/12/17/20 (Label prints the shortest spelling; seen live
         in ls, ls --json, the TUI d popup and the next task sheet), 15 (catalog text of the three
         bits), 22/23 (grantConditionSpecs is now Spec — always to: — so a form splits one
         spelling; the classic re-grant prefill, omitted in the 2026-12-21 walk, seen live), 24
         (every grant-writing path converts through NewCondition; a ports: or hosts: request
         from an older client becomes the same kind; attenuation is per pair), 28 (WALCondition
         .pairs; kinds 2 and 3 replay converted, kind 4 on an older server reaches nothing; the
         schedule store holds the same JSON), 29 (the forward refusals name the host and which
         side is compared), 33 (a host with no port, an unbracketed ':' address, port 0 and a
         ninth host are refused at parse), 35 (capabilities.md; README.md has no condition
         section), 36 (supervising-workers embed + both mirrors), 37 (C14's amendment in the
         grant-conditions spec, and the runner_admin spec's note), 39 (the amendment's Surfaces
         paragraph, each seen live).
omitted: 13 (whoami was not run live; it prints through ConditionsLabel like ls, and the cli
         tests cover it), 32 (admin_models.js knows two facts of the grammar — items are split on
         ',' and an address holding ':' is bracketed — to build chips; everything else, including
         every refusal, is the Go parser's), 34a in the TUI (the row is one typed list of
         HOST:PORT items, not a pair editor; the kind word is not typed), the TUI J s/S approval
         picker and the next page's 範囲を指定して承認 were not opened live (same row code and
         the same ToCondition component as the re-grant dialogs that were).
n/a:     2, 3, 4, 7, 10, 14, 16, 18, 18a, 21, 25, 27, 28a, 30, 31, 34, 38, S1–S6.
missed:  none found yet.

## 2026-12-22 — exec's place: exec_run where the task's agent runs, exec_host on the host

done:    1 (`exec --host` in cli/verb/table.go, notes and an example; actions_gen.go regenerated),
         2 (--host beside --action allowed, the action's own refusals unchanged; sshd_parent
         through an entry is refused by the runner, where the entry is known), 3/4/5 (TUI: no new
         key; the `!` action form gains a `where` row, the authority picker offers the actions
         checklist for any subset of exec_run/exec_host; seen live in a dummy PTY), 6/34a (WebUI
         next: a checkbox in the action dialog and in the task sheet's コマンド実行 dialog, which
         kit/dialog.js askText now takes as `check`; the override checklist for exec_run/exec_host;
         seen live), 7/8 (cmdline.js and the wasm bridge carry `host`; js-test), 10/30 (the runner's
         refusal names `exec --host`; the next task sheet's command dialog dropped its result line,
         so the refusal was silent there: it echoes it now, seen live), 15 (caps.go: exec_host's
         entry, exec_run's rewritten for where it runs, action_admin's names both; tier strong),
         11/12/13/17/19/20/23 (exec_host is a catalog bit, so every caps display prints it from
         the catalog; `exec ls` text, --json and the wasm row carry place=task|host), 24 (the same
         flag on raw exec, --action, --shell, -t; exec ls / kill / tap and action ls / edit gated
         by the exec's place; server/exec_place_test.go), 25 (host is one bit: absent = the task's
         environment, which is also what an older client sends), 27 (ExecRunOpts.Host is the one
         field every client build sets), 28 (nothing persisted in the changed formats; a grant
         saved as the old `all` keeps exec_run and does not gain exec_host), 28a (builds counted:
         cmd/harness-cli/exec.go x2, tui/dispatch.go, tui/overlays.go action form, wasm execRun;
         the ssh gateway's build sets no host: see omitted), 29 (TUI echo says "(on the host)",
         WebUI echo spells --host), 33 (--host without exec_host is a denial naming the bit),
         34 (execs modal: `place` is a fixed column after `io`, rows and columns from one
         function; test updated), 35 (capabilities.md, exec-ssh-x11.md, operations.md, tui.md;
         README.md names no capability and no exec verb), 36 (supervising-workers embed + both
         mirrors), 37 (docs/superpowers/specs/2026-12-22-exec-place-design.md), 39 (its §8
         Surfaces rows, each checked live against a dummy harness with a non-isolated, an
         isolated-with-entry and an isolated-without-entry profile).
         S1 (isolated / execEntry derived for every sandbox-* twin in one loop of
         agent_presets.py; --agent-isolated takes a value so the expansion stays flag/value pairs:
         kvm-runner's runner_flags walks it two at a time and the bare flag broke it, caught by
         scripts-test), S5 (exec-in-podman.sh takes the task id from HARNESS_TASK_ID and copies
         the agent process's environment), S6 (scripts/sandbox/README.md: the exec section and
         the upgrade step for slots replaying a recorded argv; probe_exec.sh measures user, cwd,
         environment, capability bounding set, exit code, stdin, refusal and stop on runc, runc
         without firewall and gVisor).
omitted: 6 (classic WebUI page: its action modal has no host control, kernel/ratchet_test.mjs
         freezes its createElement count; its command input takes --host), 9 (no session default
         for the place: an exec names it each time), 28a (ssh gateway: no way to ask for the host,
         so `ssh` to an isolated task runs through the entry or is refused; recorded in the spec's
         open items), S6 (.claude/commands/runner-up.md: its preset table says nothing of exec and
         was left as is; probe_exec.sh was not run under --runtime=firecracker, where the entry
         refuses by design; a KVM guest's rewritten entry path is unit-tested, not run in a guest).
n/a:     14, 16, 18, 18a, 21, 22, 26, 31, 32, 38, S2, S3, S4.
missed:  28a/10, found by the live walk the same day: the next task sheet's raw command dialog had
         no host control and printed no result line. Both fixed before the commit.

## 2026-12-22 — exec_run bound to the run; a task's row says where its exec_run runs (continuation)

done:    1 (no new flag; the exec verb's notes in cli/verb/table.go say run-bound,
         actions_gen.go regenerated), 10/29/30 (one refusal text from cli.execRunStatusError on
         the CLI, the TUI cmdline and the WebUI command lines, naming `exec --host`; seen live
         on the CLI, the TUI and the next page, not on the classic page's cmdline), 11 (`ls` row: exec_run=<word> after execs=N), 12 (TUI d popup: `exec_run:`
         row after `execs:`; seen live for host, refused, sandbox on an ended task, and absent
         on a queued one), 14 (ls --json / session ls --json: exec_run_place, always present,
         "" before a first run; one newTaskJSON), 15 (caps.go: exec_run and exec_host say
         run-bound), 17/20 (WebUI classic: the row's meta line; next: an 情報 row; seen live),
         23 (the wasm snapshot carries execRunPlace from the same Go function), 24 (raw argv,
         --action, --shell, -t and the ssh gateway all open through openExecRun, where the
         status check sits; the server test walks every TaskStatus for raw and action),
         25 (unknown = 0 is "no report"; refused is the runner's own answer; withheld is the
         server's for the one-hop parent row, printed as no place), 28 (WAL event
         task_exec_place holding a number; a log without it replays unknown; a resume resets,
         live and on replay; a value the store does not keep is kept as unknown), 28a (one
         mapper, toTaskInfo; parentRow names the field and sets withheld; pin updated),
         31 (unknown is printed; the row is gated on a run having started, not on the value),
         32 (the word comes from cli.TaskExecRunPlace on all three; no JS restates it),
         34a (the next sheet's コマンド実行 dialog says, on a task that is not live, that the
         task's environment refuses and the host box is the way; the box is not pre-checked;
         seen live, bare run refused and host run exit 0), 35 (exec-ssh-x11.md, capabilities.md,
         tui.md), 36 (supervising-workers embed + both mirrors), 37 (the spec's P10, P11, §5.1,
         §6, §8), 39 (§8's new row, each cell seen live on a dummy harness with a plain, an
         isolated-with-entry and an isolated-without-entry profile).
omitted: 16 (no TUI table column: the task table has no free width, the place is in the d
         popup), 6/21 (classic page: no note in its per-task prompt, that page takes no new
         controls; its row shows the place and its cmdline prints the refusal), 13 (whoami
         prints no task row), a resume moving the place was not run live (unit-tested in the
         store and its replay), the parent row's missing place was not seen live from a
         confined task (pinned byte for byte in parent_row_pin_test.go; the clients' empty
         word is unit-tested).
n/a:     2, 3, 4, 5, 7, 8, 9, 18, 18a, 19, 22, 26, 27, 33, 34, 38, S1–S6 (no preset, wrapper or
         launch change; scripts/sandbox/README.md's entry refusal for an ended task is still
         true, the server now answers first).
missed:  25/28a, found by the pre-commit review: the parent row kept started_at and zeroed the
         place, so a confined task read exec_run=unknown for its creator. Fixed before the
         commit with the withheld value.

## 2026-12-22 — a build's place in the history: each runner's build against the server's

done:    11 (`ls` runner rows, flat and tree: `vs-server=` after `rev=`; the server line ends
         with `commit=`, `unknown` printed, never elided), 12/14 (`ls --json`: `build_order`,
         `build_vs_server`, `build_vs_server_commits` per runner, always present;
         `server_build.order`, null when none), 13 (`whoami`: `commit=` after `server=` on the
         operator and the task form; `--json` `server_order`), 18 (TUI runner detail:
         `build order:` and `vs server:`; server detail: `build order:`), 18a (TUI runners
         table: the `Rev` cell leads with `↓N ` / `↑N ` / `≠`; no new column, the width
         threshold is unchanged), 17/20 (WebUI next: the per-build summary lines, the card
         badge and the `build order` / `vs server` rows; legacy page: `vs-server=` on the
         runner row), 23 (the wasm snapshot carries the relation and both detail strings from
         the cli functions), 25 (five answers besides `same`: an order is compared only when
         both sides carry one and both are on the trunk; absent is `differs` or `unknown`,
         never a direction), 28a (the hello's order reaches the registry in
         runnerEntryFromHello and the listing in runnersAndOrdersFor; whoami's completeness
         test covers server_order), 31 (a zero distance and an absent order are printed),
         32 (label, token and detail come from cli.BuildRelation and cli.Build on all three;
         build_model.js maps the kind to a tone and restates no text), 35 (docs/operations.md),
         39 (every cell seen live on a dummy harness with seven runners: same, 3 older,
         2 newer, off-trunk, stamped without an order, unstamped, and a runner built from the
         previous trunk commit; CLI, TUI in a PTY, WebUI next at 1280 and 390, legacy page).
omitted: 16 (no new TUI column), 36 (no skill text names `rev=`), the TUI detail of the
         off-trunk runner was not opened live (unit-tested), the Windows build was not run
         (it goes through the same Makefile variables).
n/a:     1–10, 15, 19, 21, 22, 24, 26, 27, 28, 29, 30, 33, 34, 34a, 37, 38, S1–S6.
missed:  a wire-shape defect, found by the live walk: the order was first put inside
         RunnerBuild, which sits inside each RunnerInfo, so a client from before the change
         misread every later runner row. It now rides at the end of each message.

## 2026-12-23 — runner_maint: a bit for runner maint / update, with a runner and operation condition

done:    1 (help text of runner update / maint; --grant-condition is unchanged, the runners:
         form is in its one parser), 2 (a kind on a bit it does not apply to is refused in the
         shared parser), 5/19 (TUI picker: checklist rows per machine and operation, driven in a
         terminal), 6/22 (WebUI: old page's typed field, new page's checklist and the scoped
         approval; whole keys prefilled from the snapshot, applied and read back), 11/12/13/17
         (condition text on ls, --json, whoami, the TUI detail, through the one Label), 15
         (catalog, tier, scope kind, audit), 21 (re-grant dialog), 24 (runner update answers as
         runner maint of update, both outside_condition), 25 (hidden_tasks is a count, 0 prints
         nothing because no task is hidden), 28 (WAL and schedule store; an older server reads
         the kind as reaching nothing), 29/30 (refusals name the runner, the operation and what
         is admitted), 32 (Go serializes; the JS model splits the one full spelling), 33 (an
         unknown label is refused, never dropped), 34a (a checklist, not a text box; only a mask
         of runner_maint alone offers it), 35 (capabilities.md, operations.md, agentboard.md,
         tui.md), 36 (supervising-workers embed + both mirrors), 37 (amendments in the three
         earlier specs), 39 (the spec's Surfaces table, row by row, live).
omitted: 34a on the old page (a typed field, as to: has there), a WebUI purpose preset (spec
         "Not done").
n/a:     3, 4, 7–10, 14, 16, 18, 18a, 20, 23, 26, 27, 28a, 31, 34, 38, S1–S6 (no new verb, key,
         column, snapshot field or launch change).
missed:  24, found by the pre-commit review: on the path that adds the bit without a scope (caps
         set --caps, a resume, an approval) the granter's condition was lost. 25, same review: the
         WebUI's restart question said "No task runs there" for tasks its list does not hold, and
         the operation is then sent forced.

## 2026-12-23 — runner_view: a condition naming the runners it shows

done:    1/2 (no new flag: `runners:` in the one --grant-condition parser reads by the bit, and a
         mask of runner_view with another bit, `*` and a ninth runner are refused there), 5/19 (TUI
         picker: a checklist of the connected runners in the re-grant and in `J`'s scoped approval,
         both driven with real keys and read back with whoami), 6/21/22 (WebUI: the new page's
         re-grant dialog and scoped approval as a checklist, the old page's typed field; each loaded
         the held condition, was changed, and the server's answer read back), 11/12 (`ls` line under
         the head, `runners_limited` in --json), 13/17/20 (the condition through the one Label), 15
         (the bit's description), 23 (the snapshot carries `runnersLimited` and the note's text), 24
         (spawn inherits, caps set --cascade narrows, an approval without a scope keeps the
         granter's), 28 (WAL record; an older server's reading is in the spec's §5), 29 (a refusal
         names the label it could not find), 31 (`limited` is set for every conditioned holder, so
         it is never read off a count), 32 (one parser and Label; the JS model splits the full
         spelling), 34a (checklists; an empty one says it means every runner), 35
         (capabilities.md, operations.md, tui.md), 36 (two embedded skills and their mirrors), 37
         (the runner-view spec's D1 and the grant-conditions spec's C9), 39 (the spec's Surfaces
         table, row by row, live).
omitted: 34a on the old page (a typed field, as every other condition there). 39 in part: a browser
         connects with the operator key, so no WebUI session is ever a conditioned holder; its
         "limited" line was seen live only with the flag set on the snapshot by hand. 35: README.md
         names neither this bit nor --grant-condition.
n/a:     3, 4, 7–10, 14, 16, 18, 18a, 25, 26, 27, 28a, 30, 33, 34, 38, S1–S6 (no new verb, key,
         column, request field or launch change).
missed:  24, found by the pre-commit review: the trsf state of a CLIENT takes any connection id, so a
         runner's id given there read a runner the view hides (the runner path beside it was gated).
         11, same review: a runner behind a relay that is not shown printed `link=via:00000000`.

## 2026-12-23 — a forward's place: the runner's end where the task's agent runs, `--host` on the host

done:    1 (`forward --host`, `workspace forward add|rm --host` in cli/verb/table.go;
         actions_gen.go and the MCP golden regenerated), 2 (`--host` with `--ip` refused in the
         verb), 3/4/5 (TUI: Ctrl+G in the `p` / `b` and raw-connect forms, driven with real keys;
         the authority picker offers the `to:` row for the four bits), 6/34a (WebUI next: a
         checkbox in the raw-connect card, used by Connect and the page preview, and one beside
         the API target; driven in a browser), 7/8 (the bridge's rawOpen, httpFetch and
         previewPinOpen take the place), 10/30 (the runner's refusal, naming `--host`, on the CLI,
         ssh's channel error and the bridge), 11/12 (`forward ls` place=, `--json` place), 15 (the
         two bits' entries, the two old ones rewritten for where they reach), 23 (`place` in the
         forward rows), 24 (tcp and udp, -L, -R and -W, register and open, list and kill by the
         row's own place; server/forward_place_test.go and verify_authz `forward-place`), 25 (one
         bit: absent = the task's place), 28 (forwards are not persisted; a stored `all` does not
         gain the bits), 28a (every OpenPortForward / registration call takes the place as an
         argument, so a caller that says nothing does not compile), 32 (the word comes from
         cli.PortForwardPlace), 34 (forwards pane: a fixed `place` column; it squeezed `ws` to
         "k…" at 150 columns, seen live, fixed and pinned), 35 (capabilities, cli-workflows,
         exec-ssh-x11, workspace-config, sandbox-features, architecture, tui, webui; README.md
         names no forward capability), 36 (supervising-workers embed + both mirrors), 37, 39 (the
         spec's §7 table, row by row, live with a plain, a really sandboxed and a sealed task).
         S1 (forwardEntry derived for every sandbox-* twin; --agent-forward-entry), S5 (the
         helper gets an exec's environment less the board ticket), S6 (scripts/sandbox/README.md,
         probe_forward.sh under the proxy firewall, --no-firewall and gVisor).
omitted: 6 (the classic page gets no control and opens in the task's place: spec §7), 9 (no
         session default), S6 (.claude/commands/runner-up.md says nothing of exec or forward).
n/a:     13, 14, 16–22, 18a, 26, 27, 29, 31, 33, 38, S2–S4.
missed:  26, found by the pre-commit review: a tick given to a page preview stayed on for the file
         preview opened next. Found beside the walk, older than this change: WebUI next's preview
         listens for another message name than the shim sends, so a pinned API never answers.

## 2026-12-23 — notify_view: a scoped bit that alone reads the notifications topic

done:    1 (notify-watch's Notes name the bit; no flag, actions_gen.go unchanged), 5/19 (TUI `a`
         picker: taken away and given back with real keys, read back with `ls --json`), 6/21/22 (the
         new page's re-grant dialog, both ways; the old page's, taken away; the old page's tree
         filter lists it with its tier), 11/12 (`ls` caps=), 15 (its description, and board_observe's
         and notify's, which said or hid who reads the topic), 24 (the JOIN, each publish and the
         backlog ask one gate value; server/notify_view_test.go has a refusal and a delivery for
         each), 28 (no new persisted field; a stored `all` does not gain the bit), 32 (one catalog),
         35 (capabilities.md, whose sentence on the stream named a visibility rank, and
         cli-workflows.md; README.md does not name it), 36 (supervising-workers embed + both
         mirrors), 37 (pubsub-authorization amendment), 39 (its Surfaces paragraph, live).
omitted: 39 in part: the TUI pane and the WebUI feed connect as the operator, so neither was ever a
         scoped reader; the scoped cases ran through `notify-watch` inside tasks.
n/a:     2–4, 7–10, 13, 14, 16–18a, 20, 23, 25–27, 28a, 29–31, 33, 34, 34a, 38, S1–S6 (no new verb,
         key, column, request field or launch change).
missed:  none known. The pre-commit review found, outside this list, the bit and its scope read from
         two readings of the grant.

## 2026-12-23 — overview without board_observe: the board is withheld, not refused

done:    1 (`overview`'s Sends gain Whoami, Notes say what the line means; actions_gen.go and the MCP
         golden unchanged), 4/5 (TUI `V`, real keys in a dummy PTY, as a task and as a credential),
         12 (its analogue, `overview --json`: board_withheld always present), 24 (operator, task,
         credential; with and without the bit; cli/overview_board_e2e_test.go), 31 (a board not read
         is never "0 topics"), 35 (docs/architecture.md; README.md does not describe overview), 37
         (overview spec amendment), 39 (its Board row: CLI and TUI live, both ways; the WebUI tab live
         as the operator).
omitted: 39 in part: the page connects with the operator key, so its withheld line was drawn from an
         Overview with the flag set by hand. The new WebUI has no overview screen (IA N4).
n/a:     2, 3, 6–11, 13–23, 18a, 25–30, 28a, 32–34, 34a, 36, 38, S1–S6 (no new verb, key, column,
         request field, capability or launch change; the caps text for board_observe stays true).
missed:  none known. Seen beside the walk, not part of it: the TUI lists issues when it starts, so a
         caller without issue_view still files a request for that bit by opening it.

## 2026-12-24 — issue ls --group key-prefix: the list under a heading per kind of key

done:    1, 2 (`--group`'s word list, help and Notes; actions_gen.go and the MCP golden regenerated),
         4 (TUI `g` steps repo → key prefix → none; the `Y` help line), 6, 34a (new page: a second toggle
         beside "repo でまとめる"), 7, 8 (the bridge's `group` is the word, a bad one refused), 24, 33
         (with the filters, an empty answer, --json), 27, 32 (one GroupIssueRows for both groupings; a
         heading is what --key-prefix takes, pinned by a test), 34, 38 (headings through the existing
         rows), 35 (docs/issues.md, docs/tui.md), 37 (issue-tracker spec amendment), 39 (that
         amendment: CLI, TUI and the new page driven on a dummy harness).
omitted: 6 for the old page (frozen; its command line takes the flag). 36: supervising-workers shows
         `issue ls [--json]` only, as before.
n/a:     3, 5, 9–23, 18a, 25, 26, 28, 28a, 29–31, S1–S6 (no field, request, authority or launch change).
missed:  7/33, found by the diff-only review: the WebUI command line dropped --group, and --repo,
         --key-prefix and --archived with it since they were added; the walk of 2026-12-10 read "7
         done" off the bridge's parameters without following the command line to its call. Fixed, and
         webui/static/issue_test.mjs pins every flag.

## 2026-12-24 — the credential injector reads request bodies; `--no-web-search`

done:    S2 (the flag is the one wrapper's, so every `<agent>-in-podman.sh` symlink takes it; it exits 2
         for an agent without injection), S3 (keyed on A_INJECT / A_INJECT_VIA, no new table column),
         S5 (SANDBOX_INJECT_WEB_SEARCH reaches pi's proxy and, behind HARNESS_SANDBOX_RELAY_SOCKET,
         claude's; under Firecracker it goes with the other SANDBOX_INJECT_* to the proxy, not the
         guest; no new HARNESS_* variable), S6 (sandbox-security.md, sandbox-features.md,
         kvm-runner/README.md, runner-up.md, probe.sh's `inject_body_outward`).
omitted: S6 for scripts/sandbox/README.md, which points at sandbox-features.md for `--inject-auth`
         and lists no flag of it.
n/a:     S1 (no preset passes the flag), S4 (not a firewall-only field), 1–39 (no task or runner field,
         verb, key, column, capability or request field: the flag travels as an `--agent-arg`).
missed:  none known.

## 2026-12-24 — `harness-agent`: a model loop on the host, its tools in a no-network sandbox

done:    S1 (the preset is written out, not derived as a `sandbox-<base>` twin: it has no unsandboxed
         form), S2 (`harness-agent-in-podman.sh`; the arm's name has a `-`, so the per-agent env var
         maps it to `_`), S3 (new arm: no config mount, no credential, no domains), S4 (every place that
         tests the firewall mode read for the new `no-network`), S5 (server forward, host HTTP and the
         shared toolchain cache are off under it; the summary line and SANDBOX_NO_NETWORK say so),
         S6 (sandbox-agents.md, sandbox-security.md, README, runner-up.md, probe.sh's `net_*` lines),
         24 (the profile on every open path: --stream serves, a terminal and --oneshot are refused
         before a worktree exists, --resume-conversation is refused by the agent), 33 (the PTY open
         errors instead of running the wrapper in a terminal), 35 (README layout, cli-workflows.md),
         37 (the spec's §12), 39 (the spec has no Surfaces table; its live row, a turn, a follow-up and
         an interrupt in the TUI and the new WebUI, was driven on a dummy harness).
omitted: 11–14, 16–20, 23: no listing or picker says that a profile serves streams only, so a client
         learns it from the refusal. A wire change, left for later in the spec (D9).
n/a:     1–10, 15, 21, 22, 25–32, 34, 34a, 36, 38 (no verb, key, form, capability, request or task
         field; the stream chats show the agent as they show any).
missed:  S6, found by the diff-only review: sandbox-security.md's list of what still carries data out
         under `--no-network` left out `agent_send`, the one way out that the new agent itself adds.

## 2026-12-24 — `runner roots add / set / rm`, `runner max-tasks`; `runner_edit`; `remote_edit` on a runner row

done:    1, 2 (the switches are OneOf; a set naming neither is refused by the shared builder on every
         surface, and by the runner), 4 (`E`), 5 (tui/roots_modal.go; a batched KeyRunes reaches the text
         inputs whole), 6 (📁 Roots… on the new page's runner card), 7, 8 (four bridge functions;
         structure_test counts them), 11, 12 (`remote_edit=`, `"remote_edit"`), 15 (caps.go), 18, 23,
         24 (a switch not named: the file's default on add, the value kept on set), 25 (presence bits),
         29, 30, 31 (`off` and `unsupported` are printed), 32 (one FormatRootsEdit for the three), 33,
         34a (checkboxes, a path field, a number), 35 (operations.md, tui.md, capabilities.md), 36, 37,
         39 (each row of the spec's §7 driven on a dummy harness).
omitted: 18a (no column in the TUI runner table: it is over-subscribed, and the detail and the `E` dialog
         say it).
n/a:     3, 9, 10, 13, 14, 16, 17, 19–22, 26–28a, 34, 38, S1–S6 (no task field, session default, spawn
         option or agent launch change; the old WebUI page gets no dialog, by the spec).
missed:  none known.

## 2026-12-24 — `agents:` grant condition on spawn / resume / transcript_read; `warn=agents_unbound`

done:    1, 2 (`--scope-for spawn=none` without its condition is refused by the shared validator, not by
         a surface), 5 (picker rows: agents, args, stores), 6 (both pages' forms), 7, 8 (`agentsUnbound`,
         `condNameText`, `storeKinds`), 11, 12, 13 (`agents_unbound`, text and JSON), 15, 17, 20, 23, 24
         (fresh, resume, exact resume, schedule new / edit / run, firing, issue decide: spec §4), 28
         (WAL and schedule records; what an older server reads is in the spec's §5), 29, 31 (JSON prints
         `[]`), 32 (names escaped by Go over the bridge), 33, 34a (checklists; an override of spawn
         cannot be joined by another bit), 35 (capabilities.md), 36, 37, 39 (each row of the spec's §6
         driven on a dummy harness).
omitted: 34a on the old page: the typed field its other conditions use (frozen page).
         16, 19: no table column or picker row says it, as none says action_overlap.
n/a:     3, 4, 9, 10, 14, 18, 18a, 21, 22, 25–28a, 30, 34, 38, S1–S6 (no key, session default, runner
         field, request build or agent launch change: the condition rides the existing
         grant-conditions list, whose absence already means "none written").
missed:  1, 7 and 30, found after the walk with every unit test green. `caps set` reads the task back for
         the warning, and the verb's declaration (`VerbSpec.Sends`) did not list that request, so the
         client refused to send it (dummy harness). The new page put the warning on the second line of
         a result whose notice shows only the first (dummy harness). The WebUI command line printed
         the result's message and dropped its warning (reading every caller of the bridge function).

## 2026-12-24 — the TUI help window (`?`, `help [<word>...]`)

done:    1 (`help`'s words are a TUI-only positional, with its SurfaceReason), 4 (`?` unchanged), 5 (its
         filter takes every letter while it is open), 24 (`?` opens the pane's keys, `help` the commands),
         34 (rows are built once per opening, not per column set), 35 (tui.md).
omitted: 6, 7: the WebUI's `help` still prints its whole list as text; it has no filter to fill.
n/a:     the rest (no task or runner field, request, capability or session default; no spec).
missed:  none known.

## 2026-12-24 — `--agents-file`: agent profiles reread while the runner runs; `agents_file_error`; `wait=lacks_agent`

done:    11, 12, 18, 18a (the table's `!`, shared with the roots file), 23 (`agents_file_error`), 17, 20
         (`lacks_agent:<agent>` through the one WaitReason text), 24 (a removed agent on open,
         background open, schedule new, issue decide, a firing, and a task already queued: spec A17), 31
         (gated on there being an error), 35 (operations.md, cli-workflows.md, capabilities.md), 36, 37,
         39 (each row of the spec's §5.5 seen on a dummy harness, both WebUI pages included), S1 (the
         file is checked against the flags for every preset), S6 (sandbox-agents.md: what a changed
         default does to its name).
omitted: 1–10 for changing the file: on the machine only, by the spec (A4).
n/a:     13–16, 19, 21, 22, 25–30, 32–34a, 38, S2–S5 (no task field, request option, form, capability,
         or change to a preset or the wrapper).
missed:  24 and S6, found by the diff-only review: the doc said that a schedule naming the former default is
         refused; its firing queues a task that waits.

## 2026-12-24 — a re-grant against the condition the task holds: refusal and warning

done:    1–3 (no new option), 8, 23 (the two bridges' `warning`, and `onOpenWarning` for an open), 24 (fresh
         open: nothing recorded; resume foreground, background and detached; caps set with and without
         a scope; cascade; schedule edit and issue decide: a bit the granter may not grant is refused), 27, 28a (every open, not
         every request build: one store in the client), 29, 30, 31 (`unrestorable_conditions: []`), 32
         (Go's text on every surface), 35 (capabilities.md), 36, 37.
omitted: 24 for `credential rekey`, a task's `caps approve`, `schedule new --task` / `edit` and `issue decide`
         onto a task: refused as before, not warned (the spec's "Not covered").
n/a:     the rest (no task or runner field, key, form, capability or agent launch change).
missed:  24, found by the diff-only review: an open that fails after the ok answer lost its warning on the CLI and
         the WebUI, and a cascade repeated one change per task.

## 2026-12-24 — `caps reach --around`: one task with what acts on it and what it acts on

done:    1, 2 (exclusive with `--tree` / `--json`), 4 (`@`), 5 (`jj` as one message, tested), 7 (the
         existing bridge function carries the flag), 8 (`influenceOf`), 21 (new WebUI task detail), 24
         (`--cap` narrows it on every surface; the TUI's command line opens the screen instead of
         printing), 31 (both counts print at 0), 34a (cards, not text, in the WebUI), 35 (tui.md,
         capabilities.md, backlog.md), 36, 37, 39 (each row seen on a dummy harness: CLI, TUI in a PTY,
         new WebUI at 1280 and 390 px).
omitted: 6 (no button on the old WebUI page, whose replacement is in progress; its command line has the
         flag), 32 (the new WebUI words the reasons in Japanese from Go's `via` values; the caps and the
         condition are Go's text).
n/a:     the rest (no task or runner field, request, capability or session default).
missed:  none known.

## 2026-12-25 — an override row's capability edit that would lose its condition is refused

done:    5 (the picker, in every mode that has override rows, `J`'s approval included), 6 (both pages'
         rows, the new page's [all] included), 24 (re-grant, session defaults, schedule, decision and
         approval all edit through the same rows), 30 (said on the row, not the connection badge), 32
         (one JS function for both pages; Go's `condKind` stays its own, as before), 33, 35
         (capabilities.md), 37.
omitted: 1, 2, 7, 8 (typed command lines write a row whole: a condition that does not apply is refused
         there already), 36 (nothing an agent types changed).
n/a:     the rest (no field, verb, capability, wire or launch change).
missed:  6, found by the diff-only review: the old page's spawn form is rebuilt on every snapshot, which
         wiped the reason a chip was refused.

## 2026-12-25 — `topology`: machines, their runners and tasks, and how each is reached

done:    1, 4 (`#`), 5 (`jj` as one message, tested), 7, 10 (one tree writer for the CLI and the TUI;
         the page draws the JSON), 31 (0/4, 0 runners), 32 (Go decides relay, unknown and inferred; the
         page only words them in Japanese), 35 (tui.md, webui.md, architecture.md, capabilities.md), 38
         (dummy harness: a chain of two relays, a one-shot via, udp, one name on two keys, no
         runner_view; TUI at 80x24 and 140x45, WebUI at 390 and 1280 px), 39.
omitted: 6 (no screen on the old WebUI page, whose replacement is in progress: its command line says
         where the screen is), 36 (nothing an agent has to do changed; the verb is in `-h` and MCP).
n/a:     the rest (no field, capability, request, wire, session default or launch change; no spec, the
         decision is in the commit message).
missed:  23's sibling, found by the diff-only review: a task event carries no runner and no runner count,
         so the TUI overlay missed a task that left the queue. Also from it: rows whose runner the server
         blanks, a reconnected runner listed twice, "no runner is connected" under a limited view, and
         doubts cut off the right edge at 80 columns.

## 2026-12-25 — `runner drain`: a runner given no new task; status `Draining`, `wait=runner_draining`

done:    1, 2, 4 (`D` on the runners table), 6 (both pages' runner row), 7, 11, 12, 15 (`runner_enroll`),
         17, 18, 18a, 20, 23 (the status word goes through one Go function), 24 (new, resume, queued,
         issue decide, schedule create and firing; pinned and not; `--off`; a reconnect, a restart), 29,
         30, 31 (the tasks left print at 0), 35 (operations.md, cli-workflows.md, capabilities.md), 36,
         39 (the issue's screens each seen on a dummy harness: CLI, TUI in a PTY, both WebUI pages).
omitted: 28 (the mark is in memory only, by the decision), 37 (no spec: the design is in the commit
         message and operations.md).
n/a:     the rest (no task field, capability, session default, picker or agent launch change).
missed:  6, 23 and 24, found by the diff-only review: the old page's resume dialog still preselected a
         drained runner, a drained runner's reconnect was announced as Idle, and the docs said a task
         queued with `--runner` starts after the restart, whose id is new.

## 2026-12-25 — an override row's [all] on the new WebUI page takes only what the row can hold

done:    2 (the disabled chips and [all] read one rule, `chipBlock`), 6 (the new page's rows; the old page's
         rows have no [all]), 32 (the grammar stays Go's), 34a (an overlap or a spawn mix cannot be built).
omitted: 5 (no [all] on a TUI override row: `A` / `N` set the task's own capabilities wherever the cursor
         is outside the delegation section, an override row included; reported, not changed here), 35
         (nothing documented says what [all] takes).
n/a:     the rest (no field, verb, capability, request, wire or launch change).
missed:  none known.

## 2026-12-25 — a written scope that widens the range of a bit the granter could not grant is refused

done:    10 (CLI and TUI print the server's text; `caps what-if --json` gains `unrestorable_ranges`), 24
         (`caps set`, with `--cascade`, resume and `caps what-if` go through one judgement; no `--scope`
         keeps the range), 25 (`scope_present`, as it was), 27, 29, 33, 35 (capabilities.md), 36, 37, 38
         (no screen rendering), 39 (each answer seen on a dummy harness: CLI, and the TUI run inside the
         granting task at 150 and 80 columns).
omitted: 6, 7, 20 to 22 (the WebUI connects as the operator, who is refused and warned of neither).
n/a:     the rest (no field, flag, verb, capability, wire format, session default or launch change).
missed:  29, found by the diff-only review: two long id lists were cut before the id that differs, so both
         ranges read the same. 35 and 36 too: the docs sent the reader to `scope_by_cap`, which leaves
         out a bit held by implication. Seen, not changed: the TUI's result panel cuts a line at its right
         edge, so at 80 columns the refusal and the warning lose the bit and the ranges, as the
         condition ones did.

## 2026-12-25 — a parents filter on every task listing (`ls --parents`, TUI `^`, WebUI 親のみ)

done:    1, 2 (`--parents` with `--filtered` refused by the declaration), 4, 6 (both pages), 7, 11, 12, 16, 20,
         23, 29, 32 (one judgement, `cli.ParentRoots`), 33, 34 (the note is a header row, no new column), 35,
         37, 39 (each row seen on a dummy harness: CLI, TUI, both pages at 1280px, the new page at 390px).
omitted: 5 (the pickers keep offering every task), 36 (no agent workflow needs it).
n/a:     the rest (no task field, capability, scope, request, session default or launch change).
missed:  none known. Caught in the walk of 12: `descendants` was already on the row and the wire; the first
         draft counted listed rows instead, which lost a parent whose children the finished bound left out.

## 2026-12-29 — users log in through an identity provider (`login`, `logout`, `oidc …`, `user invite` / `enable` / `unlink` / `logins`)

done:    1, 2, 4 (`i`, `L`, `e`, `P` in the TUI's Users screen), 6 (the new page's login screen, its ログイン(IdP)
         view, the Users rows and the connection pill), 7, 8, 11 (`user ls`), 12 (`user ls --json`), 13 (a login
         reads as its user), 22, 23 (`userList` rows carry `access`), 24 (a user with and without a key; `rekey`,
         `disable`, `enable`; an issuer set again), 25 (`oidc set` and `provider set` keep what is not named; a
         client secret is kept, replaced or removed), 28 (`oidc.json`; a user's removal is repeated at startup), 29,
         30, 31 (logins print at 0, `links=none`), 32 (`LoginTTLText` is read back by the flag's parser), 33, 34a, 35
         (users.md, tui.md, webui.md, README), 37, 39 (each row seen against Dex on a dummy harness: CLI, the TUI
         in a PTY at 130 columns, the new page at 390 px; the old page forwards).
omitted: 6 on the old page (its replacement is in progress: its command line has the verbs), 1 for `login` on the
         TUI's and the WebUI's command lines (`harness-tui --login` and the page's button do it), 36 (nothing an
         agent does changed; the verbs are in `-h` and MCP).
n/a:     the rest (no task or runner field, capability, scope, spawn option, table column or launch change).
missed:  31 (a lifetime read `12h0m0s`) and 34 (the Users screen's key line was cut at 130 columns), both seen on
         the dummy harness. The diff-only review found, on no item of this list: a cookie set by another page on
         the same host completed the browser's login, an issuer set back revived logins, and `logout` ended the
         login in the file instead of the connection's.

## 2026-12-29 — workspace copies on the server are per user; a user may hold `workspace_view` / `workspace_edit`

done:    1 (notes of `user add` and `user rm`), 15 (both bits say whose copies), 28 (`workspaces.json`: `owner`,
         version 2 once a user has a copy, refused by an older server), 35 (users.md, workspace-config.md), 37
         (users spec §13, workspace-copy spec Amendment 2), 39 (dummy harness: two users and the operator each
         with a `dev` in the CLI; the new page as a user).
omitted: 11 and 12 (a copy's row names no owner: every caller sees one owner's only).
n/a:     the rest (no field, option, request, screen or launch change). Not run live: the TUI's screen, whose
         code and requests did not change.
missed:  none known. The black node in the 接続 graph, fixed beside this, is a miss of an earlier walk: the
         connection role `credential` got a word on every surface and a colour on none, and no item asks about
         a role's colour. `webui/conn_role_style_test.go` now does.

## 2026-12-30 — the new WebUI page dims or leaves out what its caller is sure to be refused

done:    6 (each button that sends a request names its act; dialogs' submit buttons too), 23 (`refused` in the
         snapshot), 30 (the reason is a notice), 32 (`authority.Refused` is the one rule), 35 (webui.md), 37 (users
         spec §14), 39 (dummy harness: a user and the operator over nine screens at 1200 px, a user at 390 px, and
         a `caps set` while the page was open).
omitted: 4 and 5 (the TUI's keys still send and show the refusal; reported to the operator), 6 on the old page
         (fixes only), 7 (a typed command is answered by the server).
n/a:     the rest (no field, option, capability, request or launch change).
missed:  none known.

## 2026-12-30 — a user's optional expiry (`user expiry`, `--ttl` on `user add` / `user rekey`)

done:    1, 2 (one of --ttl and --never), 4 (`t` in Users), 5 (add, re-key and expiry forms), 6 (⏳ 期限…, the
         form's field), 7, 11 and 12 (`user ls`; `ls --json` said "never" for every user before), 13 (whoami had
         it), 16 (About), 23, 24 (add: none; rekey: kept, or refused once passed; enable: kept), 25 (ttl 0 = none
         at add, kept at rekey), 28 (`user_expiry_changed`; a record without it = no expiry), 29, 31 (`expires=never`
         is printed), 33, 35, 36 (no skill names the user verbs), 37 (users spec §15), 39.
omitted: 6 on the old page (command line only, as the other user verbs).
n/a:     the rest.
missed:  none known.

## 2026-12-30 — a machine reading says whether it is a VM, and which kind (`vm=kvm`)

done:    11, 12 (`vm`, `vm_kind`), 18 (also the server row's detail), 23 (through the detail lines), 25 (absent is
         `n/a`, no sign is `unknown`, physical is `no`), 31 (`vm=no` is printed), 32 (every form from
         `cli.HostReading`), 35 (operations.md), 39 (dummy harness: CLI, TUI, new page; the detection itself on
         physical Linux machines, a KVM guest and a Firecracker guest).
omitted: 18a (the runners table is over-subscribed, and the value never changes), 6 (the old WebUI page shows no
         machine reading at all, as before), 37 (host stats have no spec; the schema comments carry it).
n/a:     the rest (no task field, option, capability, stored record or launch change). Not run on a real Windows.
missed:  none known.

## 2026-12-31 — `file_and_forward_routes` per runner; `forward --route`, ip links on every route, a link's MTU

done:    1, 4 (Ctrl+R in the forward dialogs), 5 (roots dialog, `f`), 6 (the new page's roots dialog), 7, 8
         (`runnerDataRoutes`), 11, 12 (`forward ls --json`: null, not 0, for what the server does not see and for
         an MTU the ends choose), 15 (`forward_tap`), 18, 18a (a mark when something is refused, in the roots
         cell), 23, 24 (-L, -R, -W, udp, --ip; file verbs; a saved workspace; the TUI's file picker; the ssh
         gateway; the browser's preview), 25 (a runner that does not report the setting is `unsupported`), 27 and
         28a (`cli/forward_registration.go` is the one build), 29, 30, 31 (`traffic=unknown`), 32, 33 (an error
         naming the routes that are left), 34a (a select), 35, 36, 37, 39 (throwaway instance: CLI, TUI, new page).
omitted: 6 (choosing a route in the WebUI: out of scope, R1; the old page does not show the setting, and has no
         roots dialog), 11 (the route has no column in the TUI's forwards table: the line under it names the
         selected row's).
n/a:     the rest (no task field, session default, stored record, live screen or agent launch change).
missed:  18, found by looking at the TUI: the runner detail had the words, on a line the popup cut at 130 cells,
         and the part cut off was that terminals, exec and git are not covered. The test looked at the string,
         not at what fits. It checks the width now.

## 2026-12-31 — `issue landed`; `issue stats` with waits, ages, pace and a split by kind

done:    1, 2, 4 (`S` shows more), 6 and 34a (new page), 7, 8, 10, 15, 24, 25, 27, 28 (`landed` in `issues.json`),
         28a, 29–33, 35, 36, 37, 39 (dummy harness: CLI, TUI in a PTY, new page at 390 and 1280).
omitted: 3, 4, 6 for `issue landed` (CLI and MCP only: it is sent at the push, by what pushed; a button pressed
         later records the wrong time), 6 on the old page (frozen), 39 in part (the TUI has the main figures,
         the CLI's text the buckets: the operator's order).
n/a:     the rest (no task or runner field, option of a launch, capability bit or live screen).
missed:  4, found by looking at the TUI: the list under `Y` takes every row the window has, so the new lines
         showed at no window size, while the test of the panel alone passed. The list gives them rows now, and
         the test draws the whole screen.

## 2026-12-31 — `runner reach`; `routes=` and the last direct outcome per runner; `path=` on a direct forward

done:    1, 3 and 4 (`r` on the runners table and in the runner's detail), 6 (the new page's card: what others got,
         and that a browser cannot try), 10, 11, 12 (`routes`), 15 (the bits that name a route), 18, 23
         (`routeLines`), 24 (every route of `file` and `forward`), 29, 30, 31 (`untried`, `path=unknown`), 32 (one
         text for the three UIs), 33, 35, 36, 37, 39 (throwaway instance: CLI, TUI at 90 and 150 cells, new page at
         390 and 1280).
omitted: 7 (`runner reach` in the WebUI: a browser has no udp), 18a (no column: the table is over-subscribed, and it
         marks a refusing setting already), 6 on the old page (frozen).
n/a:     the rest (no task field, launch option, session default, stored record, live screen or agent launch).
missed:  none by number. Found by looking at the CLI: `forwarded` read `ok 334ms` on one machine, the round trip a
         connection assumes before it has measured one. The test asked only that it be above zero.
