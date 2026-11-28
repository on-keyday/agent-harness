# A resume from the TUI or WebUI carries the task's agent args — Design

Date: 2026-11-29

Extends pillar A's A-D15 ("on a resume, the TUI and WebUI prefill the prompt
and every condition from the task's last run",
`2026-11-13-pillar-a-run-modes-design.md`) to the per-task agent args. A-D7
is unchanged: the server reuses nothing on a plain resume.

## 1. Problem

A sandbox task is opened with wrapper flags as per-task agent args
(`--agent-arg --toolchain=go`, `--agent-arg --history-window`,
`scripts/sandbox/README.md`). A plain resume carries only what its own request
sends (A-D7), and the TUI's `r`/`R`/`u`/`U` sent no args
(`DoResumeSession(c, t.AssignedTo, nil, …)`), so every resume from the TUI ran
the task without them — silently: `history=shared` in the wrapper's summary
line was the only trace. Getting them back meant typing the whole
`session new --resume <id> --agent-arg …` on the command line, every time.
The operator reported both halves (2026-11-29): re-specifying `--toolchain`
on each resume, and that adding `--history-window` to a resume from the TUI
was awkward.

The client could not do better: `TaskInfo` carried the prompt and the
conditions a front-end prefills from, but not the args.

## 2. The mechanism

- **Wire.** `TaskInfo.extra_args :AgentArgs`, appended. The server fills it
  from `TaskEntry.ExtraArgs` (`toTaskInfo`), the current run's args. The
  parent row a confined caller sees (`redactParentTaskInfo`) drops it, as it
  drops the prompt: an arg can name a path or a host.
- **A resume sends them** under the task's own agent profile only. The args
  belong to that agent — `--toolchain=go` is an unknown option to an
  unsandboxed claude — so a resume whose agent is another one (a u/U pick, the
  WebUI row's agent dropdown) sends none. An agent left empty is the task's
  own (A-D5), so it sends them. `tui.resumeArgs` and JS `resumeArgsModel` are
  that rule, one per runtime, each tested.
- **Editing them on a resume.** The forms prefill the args into an editable
  field; the TUI's new `y` writes the resume `r` would send onto the command
  line for the operator to edit, one `--agent-arg` per arg.

## 3. Decisions taken

| # | Decision | Decided-by |
|---|---|---|
| R1 | The args reach the client on `TaskInfo` and the front-ends send them; the server's plain resume keeps reusing nothing (A-D7). Rejected: a server-side carry-over (reverses A-D7, and an args-free resume would need a new flag to say so); a slot-wide default in the runner's env (does not cover per-task flags) | operator, 2026-11-29 |
| R2 | Sent only under the task's own agent profile | author |
| R3 | The CLI's `session new --resume` stays as A-D15 has it: it prefills nothing, and its plain resume sends only the `--agent-arg`s typed; `--exact` remains the CLI's way to reuse them | author, per A-D15 |
| R4 | The WebUI's one-click resumes send the task's args instead of the Compose box's: the box holds a fresh spawn's settings, and a resume must not inherit them (surface-parity checklist 26) | author |
| R5 | The TUI key is `y` ("yank the resume onto the command line"), not `m`: m was the old watch key and stays unbound on the tasks pane (`TestAwaitKeysOpenWatchPicker`) | author |
| R6 | `ls` rows print `extra-args=` always, `none` included; `ls --json` carries `extra_args` always, `[]` included (checklist 31) | author |

## 4. Surfaces

| Surface | What it does with the args |
|---|---|
| TUI `r`/`R` (pinned) and its retry, `u`/`U` | send the task's args (R2) |
| TUI `D` (resume with X11) | sends the task's args |
| TUI workspace apply (a declared resume) | sends the task's args |
| TUI background resume form (r/R/u/U/`y` on a background task) | a new `agent args` field, prefilled with the task's, shell-quoted; also on a new background open, empty |
| TUI `y` | prefills `session new --resume <id> --resume-conversation [--agent P] [--runner R] --agent-arg …` (runner only while connected); a background task opens the form above |
| TUI detail popup (`d`) | `extra args:` line, `none` included |
| TUI command line `session new --resume` | unchanged: the args typed |
| TUI one-shot popup's resume field | unchanged: its own args field, not prefilled. **Omitted**: the popup names a task by a typed id, and refilling a field the operator may already have typed into on each keystroke of the id is a different control |
| TUI schedule form (`N` / `E` on the schedules table) | the same `agent args` field (added 2026-11-29 at the operator's request; the form had none before, though `cli.ScheduleForm.AgentArgs` existed). New: one `--agent-arg` per arg on `schedule new`. Edit: prefilled with the stored list, sent only when changed (`cli.ScheduleEditArgs`: `--agent-arg`s replace it, an emptied field sends `--no-agent-args`) |
| WebUI one-click resumes (task sheet, id dialog) | send the task's args (R2, R4) |
| WebUI Resume… dialog | the args box is prefilled with the task's |
| WebUI feed's quick resume (`resumeTaskById`) | the task's args when the listing has the task, none otherwise |
| WebUI task sheet | `extra args:` line, `none` included |
| WebUI task row | **Omitted**: the row carries neither the prompt nor the agent's flags; the sheet is where a task's launch settings are shown, as in the TUI |
| CLI `ls` / `ls --json` / `session ls` | `extra-args=` / `extra_args` (R6) |
| CLI `session new --resume` | unchanged (R3) |

## 5. Rollout

`TaskInfo` travels only in `ListResultBody`, which no runner decodes and
nothing writes to disk. Between an old and a new end the list's task records
no longer line up (a record is variable-length and the new field is its last),
so a client and the server must be rebuilt together — inferred from the
generated decoder, not run. So: restart the server and rebuild the clients
together (`make build`, browser reload for the WebUI). No runner restart.

## 6. Verification

- `server`: `TestToTaskInfoMapsEveryField` (the field is mapped),
  `TestRedactParentClearsExtraArgs`.
- `cli`: `TestShellQuoteArgsRoundTripsThroughShlex`.
- `tui`: `TestResumeArgsFollowTheTasksOwnAgent`,
  `TestResumeEditLineParsesBackToTheResume` (through `ParseCommand`),
  `TestBgFormResumePrefillsAgentArgs`, `TestDetailShowsExtraArgs`,
  `TestScheduleArgsCarryAgentArgs` (through `verb.ParseCmdScheduleNew`),
  `TestScheduleEditAgentArgs`.
- WebUI (`cmd_test.mjs`): `resumeArgsModel`, the dialog's prefill, and
  `argsLine` round-tripping through `tokenize`.
- A dummy harness: a task opened with `--agent-arg`s, resumed with `r` from
  the TUI, reached the runner with the same args (§7 records the run).

## 7. Measured (2026-11-29, dummy harness, `--agent fake --known-psk`)

A `bash`-profile interactive task opened with
`--agent-arg --norc --agent-arg --noprofile`; the shell's own
`/proc/$$/cmdline` read after each step.

| # | Step | Result |
|---|---|---|
| M1 | `ls` / `ls --json` on the task | `extra-args="--norc" "--noprofile"`; `"extra_args": ["--norc", "--noprofile"]` |
| M2 | TUI `d` | `extra args:    "--norc" "--noprofile"` |
| M3 | TUI `y`, then ` --agent-arg --posix` typed and Enter | the line read `session new --resume <id> --resume-conversation --agent bash --runner <id> --agent-arg --norc --agent-arg --noprofile`; the resumed shell ran `bash --norc --noprofile --posix` |
| M4 | cancelled, then TUI `r` | `resumed_by=tui`; `bash --norc --noprofile --posix` |
| M5 | cancelled, WebUI task sheet | `extra args: "--norc" "--noprofile" "--posix"`; Resume…'s args box read `--norc --noprofile --posix` |
| M6 | WebUI "▶ Resume conversation assigned" | `resumed_by=webui`; `bash --norc --noprofile --posix` |
| M7 | a background task opened with `--agent-arg --norc --agent-arg '--rcfile=/a b'`, TUI `r` | the form's `agent args:` read `--norc '--rcfile=/a b'`; Ctrl+J resumed it with `extra-args="--norc" "--rcfile=/a b"`, `resumed_by=tui` (the run itself fails `prompt_unsupported`: the bash profile has no `{prompt}` in its interactive template, which is beside this check) |
| M8 | TUI schedules table: `N` with `agent args: --norc '--rcfile=/a b'`, then `E` | `schedule show`: `extra-args: "--norc" "--rcfile=/a b"`; the edit form prefilled that line; changed to `--norc --posix` → `changed agent-arg`, `extra-args: "--norc" "--posix"`; emptied → `extra-args: none` |
