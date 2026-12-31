# CLI Workflows

Run each command in its own terminal. `make build` produces all five
binaries under `bin/`; the examples below assume that.

Steps 1 and 2 for one machine are `scripts/local-harness.py up`: it builds,
starts a loopback server and a runner as `--as local` slots, enrolls this
host's runner key, and keeps its data under `.harness-local/`, the runner's
roots file included (`.harness-local/local/roots.json`, reread while the runner
runs; see [Runner roots](operations.md#runner-roots)). Then
`eval "$(scripts/local-harness.py env)"` points `harness-cli` at it, and
`scripts/local-harness.py down` stops both.

```bash
# 1. Start the server. --listen accepts host:port (use :8539 to bind all
# interfaces; defaults to 127.0.0.1:8539 / loopback). With no --operator-psk
# the operator secret is generated into <data-dir>/operator-psk; the CLI / TUI
# terminals below read it via HARNESS_OPERATOR_PSK_FILE. The WebUI is
# mounted on the same HTTP listener, so http://<server-host>:8539/ in a
# browser gives you the WASM frontend.
bin/harness-server --listen :8539 --data-dir ./harness-data
# Optional: add UDP underlay alongside WS (or use UDP only by leaving --listen
# empty — but UDP-only disables the WebUI).
# bin/harness-server --listen :8539 --udp-listen :8540 --data-dir ./harness-data
# Optional: serve wss:// and an https:// WebUI (then dial 'wss:HOSTNAME:8539-*').
# bin/harness-server --listen :8539 --tls-cert cert.pem --tls-key key.pem --data-dir ./harness-data

# 2. Enroll the runner host's key, then start a runner. The key is created on
# first use at <home>/.config/harness/runner-key; the enroll runs wherever the
# operator secret is (see docs/operations.md#runner-enrollment).
bin/agent-runner --print-pubkey                  # on the runner host
bin/harness-cli --server-cid 'ws:HOSTNAME:8539-*' runner enroll <that key> --label HOSTNAME
# --roots is a comma-separated list of repo paths this runner is allowed to
# serve (matched verbatim against session new --repo). --max-tasks N lets one
# runner process handle N concurrent tasks.
bin/agent-runner --server-cid 'ws:HOSTNAME:8539-*' \
                 --roots /abs/path/to/repo,/abs/path/to/other-repo \
                 --max-tasks 4
# On a machine that moves between networks, give --server-cid the addresses
# in preference order. Each dial tries them from the top, so coming home puts
# the runner back on the first one by itself.
# bin/agent-runner --server-cid 'ws:LANHOST:8539-*,ws:TAILNETHOST:8539-*' \
#                  --roots /abs/path/to/repo
# Non-Claude agents can be wired with argv templates, for example:
#   --agent-bin codex
#   --agent-oneshot-argv 'exec --json {args} {prompt}'
#   --agent-resume-oneshot-argv 'exec --json resume --last {args} {prompt}'
#   --agent-resume-interactive-argv 'resume --last {args}'
# (The oneshot pair is what `session new --oneshot` runs, on pipes unless
#  --pty; its output is shown as emitted — codex's --json event stream
#  included, unconverted. --agent-log-format is accepted and ignored.)

# 3. Run a one-shot task. --repo is required (or set HARNESS_REPO_PATH); it must
# match a runner's --roots entry verbatim (no client-side normalisation).
# Operator surfaces prove the operator secret: export it where the CLI runs.
# A runner never needs it: agent-runner drops it before spawning an agent, and
# scripts/runner.sh never hands it to the runner in the first place.
export HARNESS_OPERATOR_PSK_FILE=./harness-data/operator-psk
bin/harness-cli --server-cid 'ws:HOSTNAME:8539-*' \
                session new -d --oneshot --repo /abs/path/to/repo --prompt "test task"
# → prints task ID. A one-shot is an ordinary session running the profile's
# print-mode argv (claude `-p … --output-format stream-json`, codex
# `exec --json`, bash `-c`); it ends when the agent answers, and the agent's exit
# code is the task's. It has no PTY unless --pty: stdin is /dev/null and the
# output is the bytes the agent wrote. With --pty it runs in a terminal, with
# PAGER / GIT_PAGER / SYSTEMD_PAGER set to cat, and `ls` reads
# interactive+oneshot+pty. --prompt is required, --stream is refused with it, and a
# runner offering several agents needs --agent NAME. It does not queue: with
# every runner busy it is refused runner_busy — open it --background with a
# --deadline (5c) to wait for a free runner instead.

# 4. Inspect / control
bin/harness-cli ls                      # every task that has not ended, however old,
                                        # plus the 100 newest finished ones and the
                                        # creators of whatever is listed; the last
                                        # line counts the finished ones left out
bin/harness-cli ls --finished all       # every finished task too (or a number)
bin/harness-cli ls --tree               # order tasks under whoever spawned them
bin/harness-cli ls --parents            # only root tasks that have children (descendants=
                                        # counts them); with --tree, their whole trees
bin/harness-cli ls --order state        # created|activity|live|state|repo; live/state/repo
                                        # print an `== label (n) ==` line per group, and
                                        # with --json each row carries its "group"
bin/harness-cli session snapshot <task-id>  # its screen while it runs (a one-shot's raw output)
bin/harness-cli transcript ls <task-id>     # afterwards: the agent's own transcript (5e)
bin/harness-cli watch                   # stream task / runner status events
bin/harness-cli cancel <task-id>
bin/harness-cli prune --before 168h     # forget terminal tasks older than 7d
bin/harness-cli prune-local --before 168h   # remove old local worktrees
# There is no task log: `submit` and `logs` are retired, and each prints a
# one-line pointer to its replacement. A run is read with `session snapshot` /
# `session attach --view` while it lives, `transcript get` (5e) afterwards, or
# `record get` (5d) if it was opened with --record. Files under
# <data-dir>/logs/ from before are left on disk, unread.

# 4b. Progress: a task states which task it is on and at which stage, in one
# line (≤256 bytes, no control characters). Only from inside a task — the server
# writes the caller's own row, so an operator connection gets no_principal. The
# line is held in memory, not in the WAL: a deliberate server stop (held or
# full) writes every task's line to <data-dir>/progress.json, which the next
# server applies after the WAL replay and deletes. So it survives a resume, the
# task's end and a deliberate restart; a crash loses it. `ls` shows it as
# progress="…" (12m ago); `ls --json` carries progress / progress_at /
# progress_age_ms, plus title (the live window title) and live_terminal. The TUI
# "About" column shows the progress line, else the window title marked
# "(title)", else the prompt; the WebUI task row shows it too.
bin/harness-cli progress fixing the parser / writing tests
bin/harness-cli progress --clear
# Emptying ANOTHER task's line (a stale one its task will not replace) needs
# cancel with that task in cancel's scope — the operator holds every bit, and a
# supervisor holding cancel over its workers can clear theirs. Out of scope
# answers not_found, no cancel is a permission denial. It acts like the task's
# own --clear: a fresh progress_at, a task_progress event, and armed
# await-progress watchers fire. Setting text stays the task's own. TUI: `X` on
# the selected task; WebUI: 「🧹 進捗を消す」 on the task sheet (shown while the
# task has a line).
bin/harness-cli progress --clear --task <task-id>
# Hear the task's next write (set or clear). Works on any task kind; same
# long-poll / --topic / --notify shape as `session await-idle`
# (5 below) and the same watcher registry, so either verb's ls / kill sees both.
# --since takes a progress_at from `ls --json` and fires at once if the task has
# written since. Exit: 0 fired or armed, 3 task_ended, 4 cancelled. TUI: `w`
# (or `W` to fire as an operator notification) and pick "progress"; WebUI: the
# 🔔 通知… menu.
bin/harness-cli await-progress [--since <progress_at>] [--notify | --topic T] <task-id>
bin/harness-cli await-progress ls [--task <task-id>] [--json]
bin/harness-cli await-progress kill <watcher-id>

# 5. Open a detachable session: a PTY claude spliced to your terminal that
# SURVIVES client disconnect (Detached) — reattach from any client via
# `session attach <id>`. `-d` opens it without attaching anyone: the server
# creates no stream toward you, so it needs no exec_control — opening WITHOUT
# -d hands you the control seat and needs exec_control, new session or resumed.
bin/harness-cli session new --repo /abs/path/to/repo
# --rows/--cols size the session's PTY at open. They apply with -d, where they
# travel in the open request, and default to 40x120 there: otherwise a detached
# session would have NO size until someone attaches (only a CONTROL attach
# carries size authority), and some full-screen TUIs draw nothing at 0x0.
# --rows 0 --cols 0 sends no size and leaves it 0x0.
bin/harness-cli session new -d --repo /abs/path/to/repo --rows 40 --cols 150
# --no-pty runs the child on pipes instead of a PTY (`ls`: interactive+pipe):
# its stdin is what clients type or `session send`, nothing echoes it, and stdout
# and stderr arrive apart. The server stands in for the terminal's two
# translations toward everything that plays the session as one — LF becomes CRLF
# on the way to the screen model and attached clients, Enter's CR becomes LF on
# the way in — while `record get` keeps the bytes the child wrote. A cancel
# TERMs its process group and KILLs it 2 s later. An exact resume keeps the last
# run's choice unless it states one; a plain resume takes the mode's default.
# TUI: the flags on the command line and the N form's pty field
# (default|on|off); WebUI: the 新規作成 form's PTY select and the command line.
bin/harness-cli session new -d --no-pty --agent bash --repo /abs/path/to/repo
bin/harness-cli session resize --size 40x150 <task-id>   # size a live session
                                                 # without taking it over
                                                 # (needs exec_resize; only
                                                 #  while no control attach)
bin/harness-cli session ls                       # interactive sessions
bin/harness-cli session attach <task-id>
# --render draws the session through a terminal model in this client (vtgrid)
# instead of passing its bytes on: only the rows that changed, each at an
# absolute position, the position set again after every non-ASCII character. It
# is for a terminal that mis-draws an app's relative updates: an agent TUI with
# full-width text, attached from Windows Terminal, lost characters, left gaps and
# kept stale text, and drew correctly rendered. Input is raw as before (the same
# keys, the same Ctrl+] detach). Costs: your terminal's scrollback receives
# nothing (only the screen is painted); a character your terminal draws wider
# than the model counts (an emoji with VS16) shows as a blank instead of pushing
# the rest of the row; attached at a size other than the last controller's, the
# first screen is wrong until the app redraws for the new size. Also on an
# attached `session new`; refused with -d, --background, --stream, --oneshot
# and a background condition (--deadline, --turn-end, --quiet, --blocked,
# --queue-timeout), which detaches the open. TUI: the command line, and `a` on
# a grid pane (g).
bin/harness-cli session attach --render <task-id>
bin/harness-cli session kill   <task-id>
# Hear when a session goes quiet. The default long-polls; --topic / --notify
# arm a server-side watcher and return its watcher_id at once. An armed watcher
# can be listed and taken back: an agent sees the ones it armed, the operator
# all of them. A killed one delivers nothing, and a caller still blocked on it
# gets "cancelled" (exit 4). TUI: `I` (lists await-idle and await-progress
# watchers, each with its condition); WebUI: the Connections tab.
# --signal picks what "quiet" means: quiet (PTY output, the default),
# lifecycle (the agent hooks' state leaves working), program (the program's
# OSC 7501 state does), any (first of the three). Every fire reports fired_by
# and the lifecycle / program state it saw, so a finished turn and a permission
# prompt are told apart without a snapshot.
bin/harness-cli session await-idle <task-id> [--topic T | --notify] [--signal quiet|lifecycle|program|any]
bin/harness-cli session await-idle ls [--task <task-id>] [--json]
bin/harness-cli session await-idle kill <watcher-id>

# 5b. Event-stream sessions (TaskKind stream): same lifecycle as a PTY session,
# but the data plane is structured agent events (NDJSON from the profile's
# stream adapter, --agent-stream-adapter) instead of terminal bytes. The
# harness holds the stream (the server's ring), and the whole
# conversation is in claude's own session transcript on the runner host. The
# agent's stderr is interleaved into both chats. The attach response carries the
# task's kind, so a PTY verb pointed at a stream task refuses and names the
# right one (and vice versa); `session resize` / `session exec` refuse (no
# PTY, no shell), `session send` stays the raw low-level escape hatch for both
# kinds. `session stream requests` / `snapshot` are specified in the
# event-stream design spec and not built yet; until they are,
# `session snapshot --raw` reads this kind's stream verbatim, which is where a
# pending approval's tool input can be read whole (`session stream attach`
# renders a request as a one-liner and truncates a tool's arguments at 200 bytes).
# Only a profile that NAMES an adapter serves this kind; the rest refuse the
# task rather than handing it a PTY. `scripts/runner.sh up --agents claude`
# (also sandbox-claude) supplies bin/harness-stream-adapter, which `make build`
# writes; a runner configured by hand passes --agent-stream-adapter itself.
# The adapter speaks claude's protocol specifically, so pointing that flag at
# another agent's binary is not how that agent gains the kind. The harness-agent
# profile is an adapter that is its own agent, and serves this kind only: a
# terminal or --oneshot open on it is refused stream_only (docs/sandbox-agents.md).
# Resuming one with --resume-conversation replays the conversation the agent
# resumed first, read from claude's own session transcript on the runner host.
# That covers a conversation begun as a PTY session too. The replay is bounded
# (the most recent part), each replayed line is marked `↺`, it sits between
# `── previous conversation … ──` and `── resumed ──`. If no transcript can be
# found, one warning says so and the resume carries on.
bin/harness-cli session new --stream --repo /abs/path/to/repo   # open + follow
bin/harness-cli session new --stream -d --repo /abs/path/to/repo # open detached
# 5c. Background run mode (either kind; --stream composes). The open is QUEUED
# rather than refused when no runner is free, starts the agent with --prompt
# (≤16384 bytes; also accepted in foreground), and ends itself — by cancel, so
# the status usually reads Succeeded and `ls` carries the reason:
# run=bg end=deadline | turn_done_lifecycle | turn_done_program | turn_done_quiet
# | blocked_timeout | queue_timeout | agent_error | process_exit. While queued
# the row reads wait=all_busy, wait=no_candidate, or wait=lacks_root:<runner>
# (the runner pinned with --host / --runner / --ip is connected, and none of its
# roots is the repo; a foreground open says pinned_lacks_root), or
# wait=lacks_agent:<agent> (runners with the repo are connected and none offers
# the task's agent any more; it starts when one does), or wait=runner_draining
# (the only runners that could take it are drained, `runner drain`; an open that
# pins one, and a foreground one, are refused runner_draining); while running,
# deadline=<left> until=<clock time>. --deadline is required (no default), so is
# --agent on a new task; --turn-end any|lifecycle|program|quiet|off (default
# any; a stream session takes off|lifecycle|any), --blocked (default 5m: how long
# the agent may wait on a human), --quiet (5m), --queue-timeout (none). A
# detached or background open with no --rows/--cols gets 40x120; --rows 0
# --cols 0 sends none. A resume reuses only the agent and the run mode: a
# background task resumes in background unless --foreground, and needs --prompt
# and --deadline again. The harness does not answer an agent's folder-trust
# dialog: in a directory the agent has never trusted, attach and answer it once.
# Until then claude and codex end turn_done_quiet after --quiet (5m) with the
# prompt unprocessed, on every resume.
bin/harness-cli session new --background --repo /abs/path/to/repo --agent claude \
    --deadline 1h --prompt "triage the new issues"
# Switch a RUNNING session (needs cancel over it; a task may not switch its
# own run mode, in either direction). Foreground drops the deadline and conditions; background starts
# a deadline from now. TUI: `E` on the task row or a grid pane, `N` opens a
# background form; WebUI: the 新規作成 form's background tab, ⇄ on the task sheet.
bin/harness-cli session mode <task-id> foreground
bin/harness-cli session mode --deadline 30m <task-id> background
bin/harness-cli session stream attach <task-id>  # follow events (read-only,
                                                 #  Ctrl+C detaches)
# Driving one. Each verb writes ONE line of the adapter protocol and appends the
# newline that frames it; `session send` stays the raw route and appends nothing.
bin/harness-cli session stream turn <task-id> what changed in this repo?
bin/harness-cli session stream approve <task-id> <request-id> --allow
bin/harness-cli session stream approve <task-id> <request-id> --deny \
    --message "use the Makefile instead"      # the reason reaches the AGENT
bin/harness-cli session stream interrupt <task-id>   # abandon the running TURN
bin/harness-cli session stream finish    <task-id>   # close its stdin: the turn
                                                 #  completes and the agent
                                                 #  exits 0 (not a kill)
# A question the agent asks (claude's AskUserQuestion) is a request too, and is
# answered rather than approved. KEY is the question's text or its header. VALUE
# is an option label, or your own words. Repeat a KEY for a multi-select
# question. --reply sends a freeform answer to none in particular.
bin/harness-cli session stream answer <task-id> <request-id> \
    --answer Format=Summary --answer Sections=Intro --answer Sections=Outro
# In the TUI chat a question shows its options: tab moves between questions,
# digits pick, o types your own answer, r a freeform reply, enter sends (only
# once every question is answered), d declines. The WebUI chat shows radios or
# checkboxes per question, with a free-text box for each.
# In the TUI, `r` on a live stream task opens a chat screen that does all of the
# above with keys: enter sends, a/d answer a pending approval (with the tool's
# input shown whole), esc (or ctrl+x) interrupts, ctrl+d finishes, ctrl+] leaves
# — the same key that leaves a PTY attach and the grid's input mode. The grid
# (`g`) tiles a stream session as its transcript, marked ‹stream› (⚑ while a
# request waits); `i` on it takes these same keys in place, ctrl+] leaves input
# mode, and ⏎ opens the chat. Whether an
# approval is ever RAISED depends on the agent's own permission mode — a
# ~/.claude/settings.json with defaultMode "auto" pre-approves ordinary tools, so
# pass `--agent-arg --permission-mode --agent-arg default` to a session you want
# the gate armed on.
# Running vs Detached tracks ONLY the control attach (the sole writer). A
# read-only viewer or an input-forwarding cowriter — the WebUI preview, a TUI
# grid pane — takes no writer slot, so a session several people are watching
# still reads Detached. `ls` therefore shows `cowrite=N viewer=N` on every row
# that has a session, zeros included (`viewers` / `cowriters` in `ls --json`
# and `session ls`); the TUI `d` popup spells it out as
# `attached: no control, 1 cowrite, 2 viewer`. Detached ≠ abandoned.

# 5d. PTY records: `session snapshot --raw` kept on the server for a whole run
# (interactive sessions; never input, never the stream kind). Off by default:
# the server's --record makes it the default, an open says --record or
# --no-record (a resume takes the default again, not the last run's), and
# `record on|off` switches a live session. A record is per RUN — create is run
# 1, each resume the next — named <task-id>#<n> (bare = the latest). It keeps
# the most recent part: past --record-run-max (64 MiB of output) the oldest
# eighth is dropped and `record ls` says truncated-from; past --record-total-max
# (1 GiB on disk) the oldest segment on the server goes, whichever task's, even
# from a record kept forever. Kept forever by default (--record-retention), or
# for a period counted from the run's end; a prune deletes the task's records.
# Gates: reading is exec_view; switching on, an open that says --record and a
# longer `record keep` are record_persist (keeping takes disk and pushes older
# records out); switching off, `record rm` and a shorter keep are record_delete.
# A grant whose record_delete override has exclude_self keeps a task off its
# own record — for a subtree, none or id-list base; a global base is every task,
# the holder included. A deliberate server restart that re-adopts the session
# continues the same record.
bin/harness-cli session new -d --repo /abs/path/to/repo --agent bash --record
bin/harness-cli record ls [<task-id>]            # run, start/end, size, expiry
bin/harness-cli record get <task-id>#1 > run1.raw  # what snapshot --raw prints
bin/harness-cli record get --format asciicast -o run1.cast <task-id>#1
asciinema play run1.cast                        # asciicast v2, at its own pace
# --format text plays the record through a screen model and prints what a
# terminal would hold at the run's end — the lines that scrolled away, then the
# last screen — with no escape sequences. --tail N keeps its last N lines; it is
# refused with raw and asciicast, whose end does not replay on its own.
bin/harness-cli record get --format text --tail 40 <task-id>   # paste-sized
bin/harness-cli record keep --for 168h <task-id>#1   # or --forever
bin/harness-cli record rm <task-id>#1            # or <task-id> --all-runs
bin/harness-cli record on|off <task-id>
# TUI: the N form's record field (default|on|off), the records in `d` (`t`
# there changes a record's retention: forever or a duration), the verbs on the
# command line (`record get` there needs -o, except --format text, which prints
# in the results pane). WebUI: the 新規作成 form's
# "PTY 記録" select (under 録画など); the task sheet lists, downloads (raw / .cast / .txt), changes the retention
# (⏲ 期限), deletes and switches.

# 5e. Agent transcripts: the conversation as the agent itself stored it — tool
# results, subagents, every past run — fetched from the task's runner on demand.
# Nothing is kept on the server. When the task's runner is offline, as after a
# runner restart, the read goes to the runners a plain `resume` would place the
# task on: same repo root, the task's agent profile, same --isolated-state. A
# note names the runners asked. `ls` asks every one of them and marks each row
# runner=<id>; `ls <session>` and `get` take the first that has the session.
# None connected is runner_offline. A task without a worktree is read only when
# all candidates are on one host, else runner_ambiguous, because the repo itself
# holds each host's own sessions. `ls` lists the sessions any agent recorded for the task's
# working directory. claude, codex and pi store JSONL files, and kiro a
# session.json beside its messages.jsonl (V3 sessions only); opencode is read
# through its own CLI (`session list` / `session export`, so its size is unknown until
# read); agy's SQLite index through the `sqlite3` CLI, which must be on the
# runner host's PATH (Windows does not ship it). A runner profile names its
# store with --agent-transcript-store (preset key transcriptStore); a store that
# cannot be read is named on a `note:` line rather than listed as empty. These
# are the agents' private on-disk formats, read by the transcript helper
# bin/harness-transcript, which the runner starts per request (`make build`
# writes it; --transcript-helper names another): when an agent changes one, the
# helper needs a matching update, and a rebuilt helper is used from the next
# request on with no runner restart. Gate: transcript_read. exec_view is not enough, since
# a transcript holds what never reached a screen. A row marked `shared` was
# recorded in the repo itself: a --no-worktree task's directory, where other
# no-worktree tasks' sessions in that repo land too, so its list holds them.
bin/harness-cli transcript get <task-id>             # the newest session's last entry, as text
bin/harness-cli transcript get --last 10 <task-id>   # its last 10 entries (every role but thinking)
bin/harness-cli transcript get --last 5 --roles assistant,thinking <task-id> <session>
# Entries read the same for every agent: assistant / user / tool_use / tool_result
# / thinking, each under a line with its role, tool and time. The runner's
# transcript helper reads the agent's own format and caps one answer's text at
# 1 MiB (newest first; a cut entry says so with its full size). A turn that
# ended in tool calls has no assistant entry; the last assistant entry is the
# last text before them. A runner older than this answers runner_unsupported;
# a helper older than it, store_error naming `make build`. The TUI `d` popup and
# the WebUI task detail's 情報 show the last assistant text as "last message",
# read when shown and on s / 更新, never polled.
bin/harness-cli transcript time <task-id>            # where the newest session's time went
bin/harness-cli transcript time --top 30 <task-id> <session>   # one session, its 30 longest calls
# The session's span split three ways, each instant counted once: tool (any
# call running, from its call entry to its result; calls side by side count
# once), model (from the entry the model answered -- a user turn or a tool
# result -- to its last entry of that answer), gap (neither: waiting for a
# human, between runs). Then per tool (a shell tool by the command's first
# word: Bash git, Bash make) and the longest calls with what each was given
# (a shell command's text, cut at 512 bytes); a call with no result is marked
# and counted to the session's last entry. Summed on the runner by its
# transcript helper -- only the sums travel. --json prints every number exact.
# Measured for every agent whose transcripts the runner reads.
# The TUI `d` popup and the WebUI task detail's 情報 (時間) show the same text,
# read when shown and on s / 更新.
bin/harness-cli transcript usage <task-id>            # the tokens the task used, over all its sessions
bin/harness-cli transcript usage <task-id> <session>  # one session's
# Four counts that do not overlap: input (not read from the cache), output
# (reasoning included), cache-r (read from it), cache-w (written to it); in
# total, by model, by session, and the subagents' part apart. A request counts
# once however often the transcript repeats it, a fork's copies included. In a
# directory shared with other work (a --no-worktree task's) only the session
# last written is read. Cost is what the agent itself reported -- pi, opencode,
# claude and harness-agent do -- and a trailing + says it covers a part. Measured for claude,
# codex, pi, opencode, agy and harness-agent; kiro records no token counts and reads "not
# measured". A request the agent does not write to its transcript is not in it.
# --json prints every number exact. The TUI `d` popup and the WebUI task
# detail's 情報 (トークン) show the same text.
# Without asking: a task's row in `ls` carries tok=1.22M, every token it used as
# its runner read them at the end of its last turn or run -- to whoever may see
# the row, no transcript_read needed. A resume of the id adds up. A trailing +
# says some of its use is not in it; tok=n/a: its agent records no counts;
# tok=shared: its directory is shared with other work, so it is not summed; no
# tok=: nothing reported (yet), which is not 0. `ls --json` has the four counts,
# the subagents' part and the reported cost under "usage", with its status. The
# turn's end is seen through the agent's hooks: an agent without them is read
# only at the end of its run.
bin/harness-cli transcript ls <task-id>              # agent, session, created/updated, size
bin/harness-cli transcript ls <task-id> <session>    # the files that session is made of
bin/harness-cli transcript get <task-id> <session> <file> > s.jsonl   # one file, as stored
bin/harness-cli transcript get -o s.tar <task-id> <session>          # the whole session, as a tar
# -o is created only once the first byte arrives, so a refused fetch leaves no
# file behind. TUI: `s` in a task's `d` popup lists the sessions under the PTY
# records (`d` alone does not ask the runner); the verbs on the command line
# (`transcript get` there needs -o). WebUI: 「✎ 会話記録を表示」
# on the task sheet lists them, opens a session's files, and downloads one file
# or the session as a .tar.

# 6. File transfer against a running task's worktree (paths are confined
# to the worktree root; `..` escapes are rejected).
bin/harness-cli file ls     <task-id> [subdir]
bin/harness-cli file push   <task-id> ./local.txt rel/path.txt
bin/harness-cli file pull   <task-id> rel/path.txt ./local.txt
bin/harness-cli file delete <task-id> rel/path.txt
# Recursive directory transfer (tar over the wire) and force overwrite:
bin/harness-cli file push -r -f <task-id> ./local-dir/ rel/dir
bin/harness-cli file pull -r -f <task-id> rel/dir ./local-dir/

# 6b. Read a task's git state without touching its shell — the way to review
# what an agent changed while it is still running. Read-only (no commit / add /
# checkout); requires the file_read capability. Revisions are counted the way
# git counts them: none = the unstaged change, one = that revision against the
# working tree, two = commit against commit.
bin/harness-cli git log    <task-id> [--max N] [-- <path>]
bin/harness-cli git diff   <task-id> [--staged] [<base>] [<target>] [-- <path>]
bin/harness-cli git show   <task-id> [<rev>] [-- <path>]
bin/harness-cli git status <task-id> [-- <path>]
bin/harness-cli git subrepos <task-id>
bin/harness-cli git file   <task-id> [--staged | --rev REV] <path>
# An agent that has committed shows nothing under a plain `diff` — that is git,
# not a gap. Read `log`, then name a baseline: `git diff <task-id> <sha>` shows
# everything since it, committed or not. Untracked files appear in no diff;
# `status` is where a brand-new file shows up, as a `??` entry.
#
# While the task lives the query runs in its worktree. After it ends the
# worktree is gone and the query runs against the retained harness/<task-id>
# branch: committed work only, and `status` is empty because no working tree is
# left to be dirty. The runner that ran the task must still be online, or, if
# it restarted, exactly one runner a plain `resume` would place the task on
# (several answer runner_ambiguous; a note names the one that answered).
#
# A repository INSIDE the repository is invisible to all of the above: a plain
# nested repo (its own .git, not a submodule) collapses to one `?? nested/`
# status entry and appears in no diff, because it is untracked. `subrepos`
# lists them and `--subrepo <dir>` runs any of the four inside one — its own
# history, its own baseline. `--subrepo` chooses WHICH repository; `-- <path>`
# still only filters within it. Submodules are listed too, so the same route
# browses a submodule's history; `--submodule` on diff/show instead inlines a
# submodule's changes into one combined diff (off by default: that output is
# not an applyable patch). Inside a nested repository git reads the task's
# directory and the repository's own .git, nothing else of the host, and no
# query runs a filter or diff driver, git-lfs included (on Linux; see
# docs/sandbox-security.md for what that does to an LFS repository).
#
# `file` shows one file WHOLE rather than the lines that changed, from the
# side you name (working tree by default). The same view is on `G` in the
# TUI (keys in its `?` help) and the Git tab in the WebUI.

# 7. Port-forward a runner-side port to your machine (SSH -L style). The runner
# dials remote-host:remote-port; bytes relay over the harness transport. Handy
# for reaching a dev server the agent started inside its worktree. Foreground;
# Ctrl-C tears down. bind defaults to 127.0.0.1; -L is repeatable.
bin/harness-cli forward <task-id> -L 3000:127.0.0.1:3000
# A bare port is the same thing: it expands to port:127.0.0.1:port, so both
# ends are that port and the runner dials its own loopback. -R takes it too.
bin/harness-cli forward <task-id> -L 3000
# A trailing /udp carries datagrams instead. There is no fragmentation
# anywhere in the path, so a payload larger than one datagram is DROPPED and
# counted -- `forward ls` prints the size that currently fits beside the drop
# counts, which is what explains a protocol that will not come up.
bin/harness-cli forward <task-id> -L 5353:127.0.0.1:5353/udp
# The runner's end is where the task's AGENT runs: on a task under a sandbox-*
# preset that is the inside of its container, whose 127.0.0.1 is its own, so the
# lines above reach the server that agent started and nothing on the host. -R
# listens there too. --host puts the runner's end of every -L / -R / -W of the
# invocation on the runner's HOST instead, for a service running beside the
# sandbox. It needs forward_local_host (-L, -W) or forward_remote_host (-R),
# neither implied by forward_local / forward_remote. On a task that is not
# sandboxed both are the host. `forward ls` shows place=task|host. An --ip link
# is always on the host. TUI: Ctrl+G in the `p` / `b` and raw-connect forms;
# WebUI: a checkbox in the raw-connect card and beside a preview's API target.
bin/harness-cli forward --host <task-id> -L 5432:127.0.0.1:5432
# --route says how the bytes travel, here and on every `file` verb: splice (the
# default; the server can read them), forwarded (it passes packets it cannot
# read) or direct (your machine dials the runner over udp, through most NATs).
# `runner reach` tells beforehand which of them reach a runner. A route that
# cannot be taken is an error naming the ones that can, never another route. The
# server cannot count or tap a forwarded or direct one. The runner's owner may
# refuse a route: operations.md, "Which routes a runner takes".
bin/harness-cli forward --route direct <task-id> -L 3000
# An IP link: a tun device on this host (10.200.0.1/30) and one on the runner
# (10.200.0.2), and `ping 10.200.0.2` answers through the harness. The MTU starts
# at 1100 and follows the path, up and down; each end prints its own changes.
# Point-to-point only — nothing behind either end is routed. Linux at both ends,
# CAP_NET_ADMIN (a user + network namespace is enough), the forward_link
# capability. Alone in its invocation; exits non-zero when the link is closed
# from the other side. --route applies as above. The TUI's `L` opens the same
# thing (Ctrl+R there chooses the route).
bin/harness-cli forward <task-id> --ip 10.200.0.1/30 --ip-peer 10.200.0.2

# 7b. See what a forward is doing. `forward ls` reports traffic per row;
# `forward tap` shows the bytes, live, as a hexdump (--text for HTTP, --raw
# to pipe into a decoder, --json for one object per record). Needs the
# forward_tap capability; an operator holds it, an agent does not unless
# granted. Only plaintext protocols are legible — a forward carrying TLS
# yields TLS records.
bin/harness-cli forward ls
bin/harness-cli forward tap <forward-id> --text --dir to-target

# 8. Notifications. Push a status ping — from inside a task or by hand — that
# shows in the TUI / WebUI notification feed and `notify-watch`. Fire-and-
# forget; --level is info|warn|error, --title is optional. Keep it short: the
# text may be up to 4000 characters and the title 256 (Unicode code points),
# and past either the notify is refused with the count and exits 1 — nothing
# is cut and nothing is delivered. Long detail belongs on the board. The server derives
# the sender (task id / runner / hostname / repo) from the connection's
# authenticated identity — HARNESS_* is not read — and a connection with no task
# identity (the operator's) is `external`.
bin/harness-cli notify --level warn "need a decision on approach X"
bin/harness-cli notify-watch          # stream notifications (ring backlog + live)
#   in a task: needs notify_view, and shows those from the tasks in its scope

# External delivery: give the SERVER a notify-hook command line. The server
# runs it per notification (stdin: JSON event; env: HARNESS_NOTIFY_*); it
# relays the event onward (phone, chat, …) — no live client needed. The command
# is whitespace-split into executable + args. Resolution order: --notify-hook
# flag → HARNESS_NOTIFY_HOOK env → first non-# line of <data-dir>/notify-hook.
# Flag/env are forgotten on a restart from a clean shell — write the file once
# instead and every future restart keeps the hook:
#   echo '/abs/examples/notify-hooks/discord.py --url-file /secret/discord-url' \
#     > harness-data/notify-hook
# examples/notify-hooks/discord.py is a ready Discord-webhook hook (URL from
# --url / --url-file args or DISCORD_WEBHOOK_URL / _FILE env).
```
