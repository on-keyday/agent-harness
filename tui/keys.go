package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"
)

// Every key this TUI binds is declared in this file, once. mainKeyBindings is
// the main view's dispatch table as well as its help: a row's Keys say what
// fires it, Scope where, Do what happens (dispatchMainKey, actions.go), and the
// footer hint line plus the help window (helpmodal.go) render from the same
// rows — so a key cannot be dispatched without being documented, nor documented without being
// dispatched (keys_test.go checks both directions), which is exactly the drift
// that kept happening when the literals were scattered across a 400-line key
// switch.
//
// mainKeys is a struct rather than a const block on purpose: keys_test.go
// enumerates its fields with reflect and fails when a field has no matching
// row in mainKeyBindings. A const block cannot be enumerated, so the guard
// would not exist.

// mainKeyMap holds the keys the main view (no modal open) dispatches on.
type mainKeyMap struct {
	Quit            string
	Help            string
	Submit          string
	Session         string
	Detail          string
	Grid            string
	GridSubtree     string
	GridDescendants string
	Conns           string
	Overview        string
	Topology        string
	Board           string
	Tree            string
	Parents         string
	Order           string
	Forwards        string
	Execs           string
	IdleWatchers    string
	CapsAudit       string
	Influence       string
	Issues          string
	CapsRequests    string
	FinishedAll     string
	FilePicker      string
	Git             string
	// Actions opens the Actions screen; RunAction runs an action against the
	// selected task.
	Actions   string
	RunAction string
	// RunnerKeys opens the Runner keys screen. (Kicking the selected runner
	// is x on the runners table: ScheduleDelete's letter, in a scope of its
	// own, as the credentials table's revoke is.)
	RunnerKeys string
	// Users opens the Users screen; UserFilter steps the task table through
	// the owners.
	Users      string
	UserFilter string
	HostLog    string
	// LowBandwidth toggles low-bandwidth mode: attaches send the current
	// screen without the scrollback.
	LowBandwidth string

	Cancel                 string
	ReGrant                string
	SetParent              string
	ResumeAssignedContinue string
	ResumeAssignedFresh    string
	ResumeAnyContinue      string
	ResumeAnyFresh         string
	// ResumeEdit yanks the resume r would send onto the command line, its
	// agent args spelled out, for the operator to edit and send. Not m: that
	// was the old watch key, kept unbound on the tasks pane on purpose.
	ResumeEdit        string
	BackgroundOpen    string
	RunMode           string
	X11Open           string
	ViewOnly          string
	AwaitIdle         string
	AwaitIdleNotify   string
	ProgressClear     string
	ForwardLocal      string
	ForwardLocalStop  string
	ForwardRemote     string
	ForwardRemoteStop string
	ForwardLink       string
	RawConnect        string
	// Schedules table: n (now) fires the selected schedule, x deletes it
	// after a y/n confirm. r is the tasks pane's resume key and d is shared
	// with the other tables, so run-now takes the free letter n.
	ScheduleRunNow string
	ScheduleDelete string
}

var mainKeys = mainKeyMap{
	Quit:            "q",
	Help:            "?",
	Submit:          "s",
	Session:         "S",
	Detail:          "d",
	Grid:            "g",
	GridSubtree:     "z",
	GridDescendants: "Z",
	Conns:           "C",
	Overview:        "V",
	Topology:        "#",
	Board:           "O",
	Tree:            "T",
	Parents:         "^",
	Order:           "o",
	Forwards:        "f",
	Execs:           "e",
	IdleWatchers:    "I",
	CapsAudit:       "i",
	Influence:       "@",
	Issues:          "Y",
	CapsRequests:    "J",
	FinishedAll:     "H",
	FilePicker:      "F",
	Git:             "G",
	Actions:         "M",
	RunAction:       "!",
	RunnerKeys:      "K",
	Users:           "&",
	UserFilter:      "%",
	HostLog:         "l",
	LowBandwidth:    "h",

	Cancel:                 "c",
	ReGrant:                "a",
	SetParent:              "A",
	ResumeAssignedContinue: "r",
	ResumeAssignedFresh:    "R",
	ResumeAnyContinue:      "u",
	ResumeAnyFresh:         "U",
	ResumeEdit:             "y",
	BackgroundOpen:         "N",
	RunMode:                "E",
	X11Open:                "D",
	ViewOnly:               "v",
	AwaitIdle:              "w",
	AwaitIdleNotify:        "W",
	ProgressClear:          "X",
	ForwardLocal:           "p",
	ForwardLocalStop:       "P",
	ForwardRemote:          "b",
	ForwardRemoteStop:      "B",
	ForwardLink:            "L",
	RawConnect:             "t",

	ScheduleRunNow: "n",
	ScheduleDelete: "x",
}

// modalKeyMap holds keys dispatched by app.go while a full-screen overlay is
// open. They are deliberately separate from mainKeys: the same character can
// mean different things in a modal (`r` refreshes the board, but resumes a
// task in the main view), and modals render their own footers.
// A modal key must not collide with the viewport's own scroll bindings
// (pgup/pgdown, space, f, b, u, d, j, k, h, l and the ctrl forms). The App
// intercepts these before the viewport ever sees them, so a collision does not
// merely shadow scrolling — it silently runs the modal's action instead.
// `b` used to be set-base and `u` up-one-repo; paging up in a long diff
// therefore moved the baseline, and half-paging up left the nested repository.
// git_keys_test.go asserts the two sets stay disjoint.
type modalKeyMap struct {
	ConfirmYes       string
	ConfirmYesUpper  string
	ConfirmNo        string
	ConfirmNoUpper   string
	Escape           string
	ForwardKill      string
	ForwardTap       string
	ForwardKeep      string
	ExecTap          string
	ForwardRefresh   string
	BoardRefresh     string
	BoardPurgeTopic  string
	BoardPurgeMsg    string
	BoardRetractMsg  string
	BoardSubscribers string
	BoardChains      string
	BoardCompose     string
	BoardReply       string
	BoardWake        string
	// BoardRetain opens the retain editor on the highlighted topic.
	BoardRetain string
	// BoardOpenTopic opens a topic by name, one not published to yet included.
	BoardOpenTopic string
	// BoardUnretain stops retaining the highlighted / open topic.
	BoardUnretain string
	// BoardForgetContact forgets the highlighted contact in the subscribers
	// view, or every contact of the highlighted task.
	BoardForgetContact string
	// In the subscribers view of a topic: S / J open a task-id editor that
	// subscribes / joins a task to the topic; U / L unsubscribe / end the
	// membership of the highlighted task.
	BoardSubscribeTask   string
	BoardJoinTask        string
	BoardUnsubscribeTask string
	BoardLeaveTask       string
	// BoardOlder loads the page of messages before the oldest one shown.
	BoardOlder string
	// BoardFlush empties a retained topic's ring; BoardArchive freezes a
	// topic's history into an archive; BoardArchives lists the archives.
	BoardFlush      string
	BoardArchive    string
	BoardArchives   string
	GitSetBase      string
	GitStatus       string
	GitNextFile     string
	GitPrevFile     string
	GitSubmodule    string
	GitUp           string
	GitOpenFile     string
	ConnsTrsf       string
	ConnsReadRunner string
	ConnsReadServer string
	// DetailRecordKeep opens the retention form on the d popup's records.
	DetailRecordKeep string
	// DetailTranscripts lists the agents' transcripts in a task's d popup.
	DetailTranscripts string
	// DetailRunnerReach tries the routes to the runner of a runner's d popup.
	DetailRunnerReach string
	// The Actions screen's list: n new, e edit, x delete, r reload.
	ActionNew     string
	ActionEdit    string
	ActionDelete  string
	ActionRefresh string
	// The Runner keys screen's list: x unenroll / remove, n enroll, a add a
	// dial record, o dial once, r reload.
	RunnerKeysRemove   string
	RunnerKeysEnroll   string
	RunnerKeysDialAdd  string
	RunnerKeysDialOnce string
	RunnerKeysRefresh  string
	// RunnerKeysServes opens the checklist of whose tasks the key takes.
	RunnerKeysServes string
	UsersAdd         string
	UsersRekey       string
	UsersDisable     string
	UsersRemove      string
	UsersRefresh     string
	UsersInvite      string
	UsersEnable      string
	UsersExpiry      string
	// UsersLogins opens the selected user's identity links and logins.
	UsersLogins string
	// UsersProviders opens the identity providers' screen, whose own keys are
	// the four OIDC ones; it reloads with UsersRefresh.
	UsersProviders string
	OIDCAdd        string
	OIDCEdit       string
	OIDCRemove     string
	OIDCSettings   string
	// UsersCancelTasks answers the disable question with "and cancel its tasks".
	UsersCancelTasks string
}

var modalKeys = modalKeyMap{
	ConfirmYes:      "y",
	ConfirmYesUpper: "Y",
	ConfirmNo:       "n",
	ConfirmNoUpper:  "N",
	Escape:          "esc",
	ForwardKill:     "x",
	// `t` rather than a shift-variant of the kill key: tapping is a read, not
	// a stronger form of killing, and the two should not look like a pair.
	ForwardTap: "t",
	// `w` (workspace) keeps the row in, or drops it from, the installed
	// workspace — its own letter: it edits the file, not the forward.
	ForwardKeep: "w",
	// Same letter as ForwardTap, for the same reason: tapping reads.
	ExecTap: "t",
	// `r` refreshes, matching BoardRefresh — the forwards pane needs one now
	// that its rows carry counters rather than only configuration.
	ForwardRefresh:  "r",
	BoardRefresh:    "r",
	BoardPurgeTopic: "x",
	BoardPurgeMsg:   "X",
	// Withdraw, not destroy: its own letter rather than a shift-variant of the
	// purge keys, because the two differ in what survives, not in how much of
	// the topic they take.
	BoardRetractMsg:  "w",
	BoardSubscribers: "s",
	// `c` opens the chain view. Its own letter rather than a mode of Enter:
	// Enter drills into ONE topic, and the chain view is the opposite move —
	// it reads every topic at once because a conversation spans them.
	BoardChains: "c",
	// m (message) composes on the open topic and a (answer) replies to the
	// selected message, both as the operator. p (poke) wakes the topic's
	// subscribers: its own letter, because waking is not a stronger form of
	// sending, and the wake toggle for a send lives inside the editor.
	BoardCompose: "m",
	BoardReply:   "a",
	BoardWake:    "p",
	// t (TTL) sets or clears the highlighted topic's retention: its own
	// letter, because keeping is not a form of purging, waking or sending,
	// and k is a scroll key.
	BoardRetain: "t",
	// The same letter in the d popup, for the same act: how long a record is
	// kept. Not a scroll key there either.
	DetailRecordKeep: "t",
	// s (sessions) lists the agents' transcripts, which the popup no longer
	// asks for on opening. Not a scroll key there.
	DetailTranscripts: "s",
	// The runners table's own letter for it.
	DetailRunnerReach: "r",
	// o (open) reads a topic by name rather than from the list, which is how
	// a topic nothing was published to yet is reached at all.
	BoardOpenTopic: "o",
	// T stops retaining: the shifted retain key, offered only on a retained
	// topic. Its own key rather than a word in the period box, which nothing
	// on screen named.
	BoardUnretain: "T",
	// x removes the highlighted thing, as it kills a forward and purges a
	// topic; the views it means something in do not overlap.
	BoardForgetContact: "x",
	// Capitals: s already refreshes this view and j is a scroll key, so the
	// four membership verbs take S / U / J / L, none of which the view binds.
	BoardSubscribeTask:   "S",
	BoardJoinTask:        "J",
	BoardUnsubscribeTask: "U",
	BoardLeaveTask:       "L",
	// O (older) pages back past the 64-message ring on a retained topic. Not
	// b, which pages the content viewport.
	BoardOlder: "O",
	// F (flush) empties the ring of a retained topic. Not f, a scroll key.
	BoardFlush: "F",
	// A (archive) freezes the topic's history; a is reply.
	BoardArchive: "A",
	// v (vault) lists archives: of the open topic, or all of them from the
	// topic list. Not a scroll key, and no other board view binds it.
	BoardArchives: "v",
	GitSetBase:    "B",
	GitStatus:     "s",
	GitNextFile:   "n",
	GitPrevFile:   "N",
	GitSubmodule:  "m",
	GitUp:         "backspace",
	GitOpenFile:   "o",
	// Same letter and the same reasoning as ForwardTap: the trsf columns are a
	// READING of the rows already on screen, not a stronger form of anything
	// beside it.
	ConnsTrsf: "t",
	// enter reads the selected RUNNER's own transport, `s` goes back to the
	// server's. enter because the row is the subject — "act on the
	// highlighted row" — and `s` because the alternative subject has no row
	// to point at.
	ConnsReadRunner:    "enter",
	ConnsReadServer:    "s",
	ActionNew:          "n",
	ActionEdit:         "e",
	ActionDelete:       "x",
	ActionRefresh:      "r",
	RunnerKeysRemove:   "x",
	RunnerKeysEnroll:   "n",
	RunnerKeysDialAdd:  "a",
	RunnerKeysDialOnce: "o",
	RunnerKeysRefresh:  "r",
	RunnerKeysServes:   "s",
	UsersAdd:           "n",
	UsersRekey:         "r",
	UsersDisable:       "x",
	UsersRemove:        "D",
	UsersRefresh:       "R",
	UsersInvite:        "i",
	UsersEnable:        "e",
	UsersExpiry:        "t",
	UsersLogins:        "L",
	UsersProviders:     "P",
	OIDCAdd:            "n",
	OIDCEdit:           "e",
	OIDCRemove:         "x",
	OIDCSettings:       "s",
	UsersCancelTasks:   "c",
}

// keyScope is a bitmask of the panes a main-view binding applies to. These
// bits ARE the dispatcher's guard — a row fires only in a pane its Scope names
// — so the footer advertises exactly the keys that do something right now.
type keyScope uint8

const (
	scopeRunners keyScope = 1 << iota
	scopeTasks
	scopeSchedules
	scopeCredentials
	scopeNotify
	scopeCmdresult
	scopeCmdline
)

const (
	scopeAllPanes = scopeRunners | scopeTasks | scopeSchedules | scopeCredentials | scopeNotify | scopeCmdresult | scopeCmdline
	// scopeTables is the four tables, the panes ←/→ switch between.
	scopeTables = scopeRunners | scopeTasks | scopeSchedules | scopeCredentials
	// scopeGlobal is every pane but the command line, where a letter must
	// stay typeable text.
	scopeGlobal = scopeAllPanes &^ scopeCmdline
)

// keyBinding is one row of the main view's key table. Keys carries the exact
// key values so keys_test.go can prove every declared key is documented; Do is
// what pressing one does; Short is the footer wording and Long the `?` window's
// wording.
type keyBinding struct {
	Keys  []string
	Scope keyScope
	// Do runs the key and reports whether it consumed it; false lets the key
	// fall through to the focused pane. nil marks a row that documents a key
	// dispatched elsewhere: structurally in updateKey (tab, enter, q, ?).
	Do func(*App, tea.KeyMsg) (tea.Cmd, bool)
	// OutsideHint, when set, is what the operator is told for pressing the
	// key in a pane its Scope excludes — the command line excepted, which
	// types the letter instead.
	OutsideHint string
	Short       string
	Long        string
}

// isGlobal reports whether the binding applies to every pane. The footer
// lists pane-specific bindings first, so the keys that only work right here
// survive truncation on a narrow terminal.
func (b keyBinding) isGlobal() bool { return b.Scope == scopeGlobal }

// mainKeyBindings is the main view's key table: dispatch and help in one. Order within a scope is the order the
// footer uses. mainKeys.Quit / mainKeys.Help are pinned to the footer's tail
// by footerHints and so carry no Short text here.
var mainKeyBindings = []keyBinding{
	// --- tasks pane ---
	{Keys: []string{mainKeys.ResumeAssignedContinue, mainKeys.ResumeAssignedFresh}, Scope: scopeTasks, Do: (*App).onResume,
		Short: "r/R assigned resume", Long: "reattach / resume on the assigned runner (r keeps the agent's conversation, R starts fresh). On a live EVENT-STREAM task it opens the chat view instead — that kind has no terminal to take over, but it is driven from there; a finished one is resumed as an event stream too, into its chat"},
	{Keys: []string{mainKeys.ResumeAnyContinue, mainKeys.ResumeAnyFresh}, Scope: scopeTasks, Do: (*App).onResume,
		Short: "u/U any resume", Long: "same as r/R but unpinned — any runner may take it"},
	{Keys: []string{mainKeys.ResumeEdit}, Scope: scopeTasks, Do: (*App).onResumeEdit,
		Short: "y resume with args", Long: "put the resume r would send on the command line — `session new --resume <id> --resume-conversation`, the task's agent and runner, each of its agent args as --agent-arg, and --stream -d for an event-stream task (take both out to resume it on a terminal) — to edit (add --history-window, drop a --toolchain) and send with Enter; a background task opens the resume form instead, whose agent args field is prefilled the same way"},
	{Keys: []string{mainKeys.ViewOnly}, Scope: scopeTasks, Do: (*App).onViewOnly, Short: "v view-only", Long: "attach read-only (no input forwarded)"},
	{Keys: []string{mainKeys.Cancel}, Scope: scopeTasks, Do: (*App).onCancel, Short: "c cancel", Long: "cancel the selected task"},
	{Keys: []string{mainKeys.ReGrant}, Scope: scopeTasks, Do: (*App).onReGrant, Short: "a re-grant", Long: "open the re-grant picker for the selected task's caps/scope (operator-only)"},
	{Keys: []string{mainKeys.Influence}, Scope: scopeTasks, Do: (*App).onInfluence, OutsideHint: "who acts on a task: focus the tasks pane first", Short: "@ around",
		Long: "the selected task in the middle: the tasks that act on it above, the tasks it acts on below, with the capabilities and why (caps reach --around); enter puts another task in the middle"},
	{Keys: []string{mainKeys.SetParent}, Scope: scopeTasks, Do: (*App).onSetParent, Short: "A set parent", Long: "re-point the selected task's parent link (root / swap / another task; a task only inside its own subtree)"},
	{Keys: []string{mainKeys.AwaitIdle, mainKeys.AwaitIdleNotify}, Scope: scopeTasks, Do: (*App).onAwaitIdle,
		Short: "w/W watch", Long: "arm a one-shot watcher on the selected task, picking what to wake on: output quiet, the hooks' lifecycle, the program's status, any of them, or the next progress line (W notifies the operator)"},
	{Keys: []string{mainKeys.ProgressClear}, Scope: scopeTasks, Do: (*App).onProgressClear,
		Short: "X clear progress", Long: "empty the selected task's progress line (needs cancel on it; the operator has it)"},
	{Keys: []string{mainKeys.FilePicker}, Scope: scopeTasks, Do: (*App).onFilePicker, OutsideHint: "file picker: focus the tasks pane first", Short: "F files", Long: "open the file picker on the selected task's worktree"},
	{Keys: []string{mainKeys.Git}, Scope: scopeTasks, Do: (*App).onGit, OutsideHint: "git: focus the tasks pane first", Short: "G git", Long: "browse the selected task's git state — commit log, diff, status — read-only, without touching its shell"},
	{Keys: []string{mainKeys.ForwardLocal, mainKeys.ForwardLocalStop}, Scope: scopeTasks, Do: (*App).onForward,
		Short: "p/P L-forward", Long: "start / stop a local port forward for the selected task"},
	{Keys: []string{mainKeys.ForwardRemote, mainKeys.ForwardRemoteStop}, Scope: scopeTasks, Do: (*App).onForward,
		Short: "b/B R-forward", Long: "start / stop a remote port forward for the selected task"},
	{Keys: []string{mainKeys.ForwardLink}, Scope: scopeTasks, Do: (*App).onForward,
		Short: "L ip link", Long: "start an ip link (a tun device at each end) for the selected task; stop it from f"},
	{Keys: []string{mainKeys.RawConnect}, Scope: scopeTasks, Do: (*App).onRawConnect, Short: "t raw connect", Long: "raw-connect to a forwarded port"},
	{Keys: []string{mainKeys.RunAction}, Scope: scopeTasks, Do: (*App).onRunAction, OutsideHint: "run an action: focus the tasks pane first", Short: "! action",
		Long: "run a server-defined action against the selected task: pick it and its values (exec --action)"},
	{Keys: []string{mainKeys.GridSubtree, mainKeys.GridDescendants}, Scope: scopeTasks, Do: (*App).onGridSubtree, Short: "z/Z subtree grid",
		Long: "grid of the selected task's subtree — z includes the task itself, Z is its descendants only (for when you are watching that one elsewhere); g is the whole fleet"},
	{Keys: []string{mainKeys.BackgroundOpen}, Scope: scopeTasks | scopeSchedules | scopeCredentials, Do: (*App).onBackgroundOpen, Short: "N new",
		Long: "in the tasks table, open a background session (a prompt and a deadline, queued until a runner is free, ended by its conditions); in the schedules table, create a schedule (schedule new); in the credentials table, put `credential new --ttl ` on the command line to complete"},
	{Keys: []string{mainKeys.RunMode}, Scope: scopeTasks, Do: (*App).onRunMode, Short: "E run mode", Long: "switch the selected running session between foreground and background (background asks for a deadline)"},
	{Keys: []string{mainKeys.X11Open}, Scope: scopeTasks, Do: (*App).onX11Open, Short: "D x11",
		Long: "give the selected task X11: reattach if this TUI holds its tunnel, resume a finished task with X11, or restart a live one with X11 after a y/n (conversation kept). The tunnel then lives until the task ends or this TUI exits, Ctrl+] included"},

	// --- notifications pane ---
	{Keys: []string{"up", "down"}, Scope: scopeNotify, Short: "↑/↓ select",
		Long: "move the selection over the notifications; it stays on its entry as new ones arrive, and follows them while it is on the newest"},
	{Keys: []string{"enter"}, Scope: scopeNotify, Do: (*App).onNotifyDetail, Short: "enter read",
		Long: "open the selected notification whole — time, level, sender, title and its full text with line breaks (Esc closes)"},

	// --- cmdline ---
	{Keys: []string{"up", "down"}, Scope: scopeCmdline, Short: "↑/↓ history", Long: "walk the command history"},
	{Keys: []string{"enter"}, Scope: scopeCmdline, Short: "enter run", Long: "run the typed command"},

	// --- schedules pane ---
	{Keys: []string{mainKeys.ScheduleRunNow}, Scope: scopeSchedules, Do: (*App).onScheduleRunNow,
		Short: "n run now", Long: "fire the selected schedule now (schedule run): its next firing is unchanged"},
	{Keys: []string{mainKeys.RunMode}, Scope: scopeSchedules, Do: (*App).onScheduleEdit,
		Short: "E edit", Long: "edit the selected schedule in the schedule form, filled with what it holds (schedule edit): only what you change is sent"},
	{Keys: []string{mainKeys.ScheduleDelete}, Scope: scopeSchedules, Do: (*App).onScheduleDelete,
		Short: "x delete", Long: "delete the selected schedule after a y/n confirm (schedule rm): its task stays and a run in progress is not cancelled"},

	// --- credentials pane ---
	// The same letters as other tables' keys, in a scope none of them has:
	// dispatchMainKey runs the row whose scope holds the focused pane, and
	// TestSameKeyRowsHaveDisjointScopes keeps the scopes apart.
	{Keys: []string{mainKeys.ScheduleDelete}, Scope: scopeCredentials, Do: (*App).onCredentialRevoke,
		Short: "x revoke", Long: "revoke the selected credential after a y/n confirm (credential revoke): its connections close and its next handshake is refused; r brings the id back"},
	{Keys: []string{mainKeys.ResumeAssignedContinue}, Scope: scopeCredentials, Do: (*App).onCredentialRekey,
		Short: "r rekey", Long: "put `credential rekey <id> --ttl ` on the command line for the selected credential: complete the ttl (and --pubkey HEX to register a key made elsewhere); a generated secret is printed once in the results pane"},

	// --- runners pane ---
	{Keys: []string{mainKeys.ScheduleDelete}, Scope: scopeRunners, Do: (*App).onRunnerKick,
		Short: "x kick", Long: "make the selected runner leave after a y/n (runner kick): it ends its tasks and exits; refused while it runs tasks until you confirm force"},
	// X11Open's letter, in a scope of its own.
	{Keys: []string{mainKeys.X11Open}, Scope: scopeRunners, Do: (*App).onRunnerDrain,
		Short: "D drain", Long: "give the selected runner no new task (runner drain), before a restart of it: what it runs goes on, and its row reads Draining with the tasks left; D again takes tasks again, and so does its restart"},
	// ResumeAnyContinue's letter, in a scope of its own, as kick takes
	// ScheduleDelete's.
	{Keys: []string{mainKeys.ResumeAnyContinue}, Scope: scopeRunners, Do: (*App).onRunnerMaint,
		Short: "u maint", Long: "the selected machine's maintenance operations (runner maint; server maint on the server row): a list of what it offers; one that restarts asks once, listing the tasks that end, one that does not runs on Enter"},
	{Keys: []string{mainKeys.RunMode}, Scope: scopeRunners, Do: (*App).onRunnerRoots,
		Short: "E roots", Long: "the selected runner's roots and max tasks: add, change or remove a root and set how many tasks run at once, and which routes its file transfers and port forwards may take (runner roots, runner max-tasks, runner file-and-forward-routes), on a runner whose roots file says \"remote_edit\": true"},
	{Keys: []string{mainKeys.ResumeAnyFresh}, Scope: scopeRunners, Do: (*App).onRunnerServes,
		Short: "U serves", Long: "whose tasks the selected runner's key takes (runner serves): a checklist of the operator and every user, applied to the next task placed"},
	{Keys: []string{mainKeys.ResumeAssignedContinue}, Scope: scopeRunners, Do: (*App).onRunnerReach,
		Short: "r reach", Long: "try which routes (--route) reach the selected runner from this machine, and carry nothing (runner reach; `runner reach` on the command line tries every runner)"},
	{Keys: []string{mainKeys.HostLog}, Scope: scopeRunners, Do: (*App).onRunnerLog,
		Short: "l log", Long: "read the selected runner's process log (runner log; press s inside the viewer to switch to the server log)"},

	// --- runners + tasks + schedules + credentials ---
	{Keys: []string{mainKeys.Detail}, Scope: scopeTables, Do: (*App).onDetail, Short: "d detail", Long: "detail popup for the selected runner / task / schedule / credential (in a task's, s lists its agents' transcripts; a schedule's shows its history and wait statistics; a credential's, its name, expiry and last use)"},

	// --- global (every pane but the command line) ---
	{Keys: []string{"tab", "shift+tab"}, Scope: scopeGlobal, Short: "tab focus", Long: "cycle focus: the shown table, notifications, results, command line (shift-tab reverses)"},
	{Keys: []string{"left", "right"}, Scope: scopeTables, Short: "←/→ table", Long: "switch between the runners, tasks, schedules and credentials tables"},
	{Keys: []string{mainKeys.Submit}, Scope: scopeGlobal, Do: (*App).onSubmit, Short: "s one-shot", Long: "open the one-shot popup (a detached session new --oneshot)"},
	{Keys: []string{mainKeys.Session}, Scope: scopeGlobal, Do: (*App).onSession, Short: "S session", Long: "open a new detachable session"},
	{Keys: []string{mainKeys.Grid}, Scope: scopeGlobal, Do: (*App).onGrid, Short: "g grid", Long: "live session viewer grid"},
	{Keys: []string{mainKeys.Conns}, Scope: scopeGlobal, Do: (*App).onConns, Short: "C conns", Long: "connections view"},
	{Keys: []string{mainKeys.Overview}, Scope: scopeGlobal, Do: (*App).onOverview, Short: "V overview", Long: "one screen: needs you, tasks, hosts, forwards, board (enter opens the selected row)"},
	{Keys: []string{mainKeys.Topology}, Scope: scopeGlobal, Do: (*App).onTopology, Short: "# machines", Long: "topology: which machine holds which runner and task, and through what each reaches the server"},
	{Keys: []string{mainKeys.Board}, Scope: scopeGlobal, Do: (*App).onBoard, Short: "O board", Long: "agentboard topics view"},
	{Keys: []string{mainKeys.Tree}, Scope: scopeGlobal, Do: (*App).onTree, Short: "T tree", Long: "toggle the task list between flat and creator-tree order"},
	{Keys: []string{mainKeys.Parents}, Scope: scopeGlobal, Do: (*App).onParents, Short: "^ parents", Long: "show only the tasks at a root of the creator tree that have a child, each with its descendant count (+n); in the tree view (T), their whole trees. Again for every task"},
	{Keys: []string{mainKeys.LowBandwidth}, Scope: scopeGlobal, Do: (*App).onLowBandwidth, Short: "h low-bw",
		Long: "low-bandwidth mode on/off: attaches (reattach, view, chat, grid panes, the hosted ssh gateway) send the current screen without the scrollback; also --low-bandwidth. The header shows low-bw while it is on"},
	{Keys: []string{mainKeys.FinishedAll}, Scope: scopeGlobal, Do: (*App).onFinishedAll, Short: "H history", Long: "toggle the task list between the newest 100 finished tasks and every one (the last row says how many are not listed)"},
	{Keys: []string{mainKeys.Order}, Scope: scopeGlobal, Do: (*App).onOrder, Short: "o order", Long: "cycle the flat task list's order: created → activity → live → state → repo (the last three grouped under headers; not in the tree view)"},
	{Keys: []string{mainKeys.Forwards}, Scope: scopeGlobal, Do: (*App).onForwards, Short: "f forwards", Long: "port-forward list (t taps the selected row's traffic, r refreshes, x kills)"},
	{Keys: []string{mainKeys.RunnerKeys}, Scope: scopeGlobal, Do: (*App).onRunnerKeys, Short: "K runner keys",
		Long: "enrolled runner keys and the server's dial records: enroll (n), unenroll / remove (x), say whose tasks a key takes (s), add a dial record (a), dial a listening runner once (o)"},
	{Keys: []string{mainKeys.Users}, Scope: scopeGlobal, Do: (*App).onUsers, Short: "& users",
		Long: "the people who have a login of their own: add (n), invite to log in through an identity provider (i), links and logins (L), re-key (r), disable (x), enable (e), remove (D), show only one's tasks (enter); P sets up the identity providers"},
	{Keys: []string{mainKeys.UserFilter}, Scope: scopeGlobal, Do: (*App).onUserFilter, Short: "% by user",
		Long: "step the task list through the owners: every task, the operator's, then each user's"},
	{Keys: []string{mainKeys.Actions}, Scope: scopeGlobal, Do: (*App).onActions, Short: "M actions", Long: "the server's actions: list, define (n), edit (e), delete (x)"},
	{Keys: []string{mainKeys.Execs}, Scope: scopeGlobal, Do: (*App).onExecs, Short: "e execs", Long: "running-exec list (t taps the selected row's stdin/stdout/stderr, x kills)"},
	{Keys: []string{mainKeys.IdleWatchers}, Scope: scopeGlobal, Do: (*App).onIdleWatchers, Short: "I watchers", Long: "armed await-idle watchers (x kills the selected row)"},
	{Keys: []string{mainKeys.CapsAudit}, Scope: scopeGlobal, Do: (*App).onCapsAudit, Short: "i caps audit", Long: "who holds which capability (enter expands / opens re-grant, a ended, e empty bits)"},
	{Keys: []string{mainKeys.CapsRequests}, Scope: scopeGlobal, Do: (*App).onCapsRequests, Short: "J caps requests",
		Long: "the caps-request list (modal): pending bits tasks asked for or were refused (v adds the approved and rejected ones). a approves the selected bit (a caps set adding it, nothing else), A every pending bit of that task, x rejects it, f forgets it in any state (the next refusal asks again), d detail with the task's reason"},
	{Keys: []string{mainKeys.Issues}, Scope: scopeGlobal, Do: (*App).onIssues, Short: "Y issues",
		Long: "the issue list (modal): file one (N), decide one (enter: pick a proposal and/or type text — this STARTS a task), edit (E), propose (p), close (c), reopen (r), delete (x), detail (d); s steps the state filter, R the repo filter (all, then each repo listed), g steps the grouping (a heading per repo, a heading per key prefix, none); S shows filed / closed / open sparklines under the list (`issue stats`; S again steps the bucket 3h → 1h → 1d → off)"},
	{Keys: []string{mainKeys.Help}, Scope: scopeGlobal, Long: "this key list"},
	{Keys: []string{mainKeys.Quit}, Scope: scopeGlobal, Long: "quit"},
}

// scopeForFocus maps the focused pane to its scope bit.
func scopeForFocus(f focus) keyScope {
	switch f {
	case focusRunners:
		return scopeRunners
	case focusTasks:
		return scopeTasks
	case focusSchedules:
		return scopeSchedules
	case focusCredentials:
		return scopeCredentials
	case focusNotify:
		return scopeNotify
	case focusCmdresult:
		return scopeCmdresult
	case focusCmdline:
		return scopeCmdline
	}
	return 0
}

const hintSep = " · "

// footerWidth measures the hint conservatively. The separator `·` (U+00B7),
// the `…` marker and the arrow glyphs are all East-Asian *Ambiguous*: a CJK
// terminal draws them 2 cells wide, while go-runewidth's locale sniffing may
// report 1 (or vice versa — the TUI process and the terminal need not agree
// on the locale at all). Budgeting at the wider reading means the line can
// only ever come out narrower than the terminal, never wider, which is the
// failure being fixed here. ~10 ambiguous runes per hint, so the cost of
// being wrong in the safe direction is ~10 unused cells.
var footerWidth = &runewidth.Condition{EastAsianWidth: true}

// footerHints renders the one-line hint for the focused pane, never wider
// than width cells. The layout budgets exactly one row for the footer
// (App.layout), so overflowing it wraps and pushes the whole view off-screen
// — hence the hard clamp rather than a best-effort join.
//
// Ordering is deliberate: pane-specific bindings first, then global ones,
// with `? keys · q quit` pinned to the tail. What gets dropped on a narrow
// terminal is therefore the part `?` can still show, and the escape hatch is
// always visible. A `…` marks that something was dropped.
func footerHints(f focus, width int) string {
	scope := scopeForFocus(f)
	tail := []string{mainKeys.Help + " keys", mainKeys.Quit + " quit"}
	tailWidth := footerWidth.StringWidth(strings.Join(tail, hintSep))
	if width <= tailWidth {
		return clipLine(strings.Join(tail, hintSep), 0, width)
	}

	var picked []string
	budget := width - tailWidth
	truncated := false
	for _, pass := range []bool{false, true} { // pane-specific first, then global
		for _, b := range mainKeyBindings {
			if b.Short == "" || b.Scope&scope == 0 || b.isGlobal() != pass {
				continue
			}
			cost := footerWidth.StringWidth(b.Short) + footerWidth.StringWidth(hintSep)
			if cost > budget {
				truncated = true
				continue
			}
			picked = append(picked, b.Short)
			budget -= cost
		}
	}
	if truncated {
		const ell = "…"
		need := footerWidth.StringWidth(ell) + footerWidth.StringWidth(hintSep)
		for budget < need && len(picked) > 0 {
			last := picked[len(picked)-1]
			budget += footerWidth.StringWidth(last) + footerWidth.StringWidth(hintSep)
			picked = picked[:len(picked)-1]
		}
		if budget >= need {
			picked = append(picked, ell)
		}
	}
	return strings.Join(append(picked, tail...), hintSep)
}
