package verb

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// GrantableCaps lists the individual capability values a --caps flag (or a UI)
// may name. Names come from Capability.String() — the single source so they
// never drift from the enum.
func GrantableCaps() []protocol.Capability {
	return []protocol.Capability{
		protocol.Capability_None,
		protocol.Capability_Spawn,
		// The resume rank, weakest-first. Beside spawn but independent of it:
		// spawn creates, these re-queue an existing task, and neither side
		// implies the other.
		protocol.Capability_ResumeExact,
		protocol.Capability_Resume,
		protocol.Capability_Cancel,
		// Listed weakest-first so a reader scanning the catalog meets the
		// read-only power before the one that evicts whoever is driving.
		protocol.Capability_ExecView,
		protocol.Capability_ExecCowrite,
		protocol.Capability_ExecControl,
		protocol.Capability_ExecResize,
		// exec_run is separate from the three attach ranks, not a fourth one:
		// it runs a command as its OWN process in the task's worktree instead
		// of driving the session's PTY, so it neither implies nor is implied by
		// any of them.
		protocol.Capability_ExecRun,
		// exec_host beside exec_run and implied by it in neither direction:
		// the same verb, on the runner's host instead of where the task's
		// agent runs.
		protocol.Capability_ExecHost,
		// exec_tap after exec_run, and implied by neither it nor exec_view:
		// running a command and reading what crosses it are different powers.
		protocol.Capability_ExecTap,
		protocol.Capability_FileRead,
		protocol.Capability_FileWrite,
		protocol.Capability_ForwardLocal,
		protocol.Capability_ForwardRemote,
		// The same two with the runner's end on the runner's host instead of
		// where the task's agent runs; no bit of the four implies another.
		protocol.Capability_ForwardLocalHost,
		protocol.Capability_ForwardRemoteHost,
		// forward_link after the two port-forward bits, and implied by neither:
		// a port forward names one target, a link names none.
		protocol.Capability_ForwardLink,
		// forward_tap is listed after the two that OPEN a forward, and is
		// implied by neither: holding a forward and reading what crosses it are
		// different powers.
		protocol.Capability_ForwardTap,
		protocol.Capability_Notify,
		protocol.Capability_Prune,
		protocol.Capability_RunnerAdmin,
		// runner_enroll beside runner_admin and implied by it in neither
		// direction: dialing a runner uses the server's reach, enrolling one
		// decides which keys may register at all.
		protocol.Capability_RunnerEnroll,
		// runner_maint after runner_enroll and implied by neither runner bit:
		// updating a machine is not deciding which keys may register.
		protocol.Capability_RunnerMaint,
		protocol.Capability_BoardObserve,
		protocol.Capability_BoardPurge,
		// board_send after the other two board bits: it is the only one that
		// WRITES, and what it writes carries the operator's name.
		protocol.Capability_BoardSend,
		// board_peer last among the board bits: it widens where an agent may
		// publish, where board_send changes whose name it publishes in.
		protocol.Capability_BoardPeer,
		// board_persist after the publish bits: it changes how long a topic
		// is kept, not who may read or write it.
		protocol.Capability_BoardPersist,
		// board_member after board_persist: both change another party's
		// relation to a topic, and this one names a task.
		protocol.Capability_BoardMember,
		// The record bits last: they act on a task's PTY records, not on the
		// board. record_persist keeps, record_delete destroys (pillar A, A1).
		protocol.Capability_RecordPersist,
		protocol.Capability_RecordDelete,
		// transcript_read after the record bits: it reads an agent's own
		// transcripts of the task's directory, not the server's records (pillar B).
		protocol.Capability_TranscriptRead,
		// schedule_edit after transcript_read: it makes the server fire an agent on
		// its own, with an authority stored now (pillar S).
		protocol.Capability_ScheduleEdit,
		protocol.Capability_ScheduleRun,
		// credential_issue after the schedule bits: it hands a secret to a
		// holder outside the harness, spawn-attenuated (credential tasks D13).
		protocol.Capability_CredentialIssue,
		// action_admin after credential_issue: it defines what ActionSet-
		// conditioned exec_run grants run (grant conditions spec C13).
		protocol.Capability_ActionAdmin,
		// host_log after action_admin: it reads server and runner process logs
		// (pillar C, C-D2). No scope: a host's process log mixes every task on
		// that host (G19).
		protocol.Capability_HostLog,
		// worktree_mode after host_log: an opener's choice of a task's worktree
		// mode and skill injection (roots-file spec D10, D11). No scope.
		protocol.Capability_WorktreeMode,
		// issue_edit and issue_decide after worktree_mode: the issue tracker
		// (issue tracker D6). Scoped by the issue's filer (D21, revised).
		protocol.Capability_IssueEdit,
		protocol.Capability_IssueDecide,
		// runner_view after the issue bits: it shows the runners and acts on
		// nothing (runner-view spec D1). No scope.
		protocol.Capability_RunnerView,
		// issue_view last: the tracker read-only, appended after runner_view
		// (issue tracker Amendment 13). Scoped by the issue's filer, as the
		// other issue bits are.
		protocol.Capability_IssueView,
		// reparent last: moving a task's parent link inside the holder's own
		// subtree (task-reparent spec Amendment). Scoped by the target.
		protocol.Capability_Reparent,
		// workspace_view and workspace_edit after reparent: the server-kept
		// copies of client workspaces (workspace-server-copy spec W3). No scope.
		protocol.Capability_WorkspaceView,
		protocol.Capability_WorkspaceEdit,
		// server_maint after the workspace bits: the server's own maintenance
		// operations (maintenance-operations spec D9). No scope.
		protocol.Capability_ServerMaint,
		// notify_view last: it reads what notify sends, and neither implies the
		// other. Scoped by the task a notification is from.
		protocol.Capability_NotifyView,
		// runner_edit last: it changes which directories a runner offers, and
		// no other runner bit implies it. Scoped as runner_enroll is.
		protocol.Capability_RunnerEdit,
		protocol.Capability_All,
	}
}

// CapDescription returns a one-line summary of what a single granular
// capability authorizes. Descriptions mirror the server-side enforcement
// points (server/capabilities.go requiredCap + server/task_handler.go
// direction checks + agent_handler.go topic gating), so they describe the
// actual gate, not an aspiration.
func CapDescription(c protocol.Capability) string {
	s := capDescription(c)
	if c != protocol.Capability_None && c&^authority.RouteCaps == 0 {
		s += "; also runner reach, for the runners of the tasks in its scope"
	}
	return s
}

func capDescription(c protocol.Capability) string {
	switch c {
	case protocol.Capability_None:
		return "no capabilities; data-plane only (agentboard messaging within the task's base set — " +
			"self, creator, direct children, chat.operator, whoever messaged it directly — and own task ls)"
	case protocol.Capability_Spawn:
		return "create tasks (session new, --oneshot included); does NOT resume — see resume. " +
			"Opening a session without -d also needs exec_control. " +
			"--grant-condition spawn=agents:NAME,… bounds which agent profiles it starts, and refuses an --agent-arg the condition does not write; condition resume and resume_exact too, or a holder of them starts any agent by resuming. " +
			"A schedule that is to create its task also needs it: schedule new without --task, and schedule edit / run of a schedule whose task is not yet created"
	case protocol.Capability_Resume:
		return "resume a finished task under its own id, free to change prompt, args, agent, kind, caps and scope; " +
			"creates no new task; keeps the task's recorded caps unless --caps re-grants them; implies resume_exact. " +
			"--grant-condition resume=agents:NAME,… bounds which agent profiles it restarts a task under, as for spawn. " +
			"A schedule verb that resumes a task also needs it, with the task in this bit's scope: schedule new --task T, an edit binding T, schedule edit / run of a schedule bound to T. " +
			"issue decide --task T (with issue_decide) resumes T, also with T in this bit's scope"
	case protocol.Capability_ResumeExact:
		return "resume a finished task exactly as recorded (--resume <id> --exact): " +
			"only the runner, --resume-conversation, x11, -d and the initial size may be chosen. " +
			"--grant-condition resume_exact=agents:NAME,… bounds which recorded agent, and args, it restarts"
	case protocol.Capability_Cancel:
		return "cancel / kill tasks; on a credential task this is revoke (credential revoke)"
	case protocol.Capability_ExecView:
		return "observe an agent's output, live or recorded: a PTY session " +
			"(snapshot, grid panes, attach --view), an event-stream session, " +
			"and PTY records (record ls / record get)"
	case protocol.Capability_ExecCowrite:
		return "type into a session someone else is driving, without evicting them (session send / exec); implies exec_view"
	case protocol.Capability_ExecControl:
		return "take a session's PTY over as sole writer, evicting the current one (session attach); implies exec_cowrite; opening a session without -d needs it"
	case protocol.Capability_ExecResize:
		return "resize a session's PTY as a viewer or cowriter, while no control client is attached, on the sessions inside this bit's own scope (--scope-for exec_resize narrows it; orthogonal to the three above; control owns the size whenever it holds the seat)"
	case protocol.Capability_ExecRun:
		return "run a command in a task's worktree as its own process (exec), separate from the session's PTY, " +
			"WHERE THE TASK'S AGENT RUNS: inside the sandbox of a task whose agent profile is isolated " +
			"(a profile with no way in refuses), on the runner's host when the profile is not isolated, so it hands over at most what the task's own agent reaches; " +
			"only while the task runs (running or detached), as file and forward: refused on an ended task, whose worktree exec_host still reaches; " +
			"also stops one (exec kill) and lists the execs in its scope (exec ls rows carry the argv). The profile is the task's current one: a resume under another agent moves it"
	case protocol.Capability_ExecHost:
		return "run a command in a task's worktree ON THE RUNNER'S HOST as the runner's user (exec --host), whatever the task's agent runs in: " +
			"more than a sandboxed task's own agent reaches, and an ended task's remaining worktree too; also stops and lists those execs. " +
			"exec_host=actions:<id> (--grant-condition) opens the host to named actions only. NOT implied by exec_run and does not imply it; " +
			"on a task whose profile is not isolated exec_run already runs on the host, so a condition on exec_host bounds nothing a holder of unconditioned exec_run there cannot do, " +
			"and on any task a command run through exec_run can rewrite the worktree files a host action reads (ls flags that grant warn=action_overlap:exec_run)"
	case protocol.Capability_FileRead:
		return "read files from task worktrees (file pull / ls)"
	case protocol.Capability_FileWrite:
		return "write or delete files in task worktrees (file push / delete)"
	case protocol.Capability_ForwardLocal:
		return "open local port forwards (-L, -W): the runner connects FROM WHERE THE TASK'S AGENT RUNS, inside the sandbox of a task whose agent profile is isolated " +
			"(a profile with no way in refuses), from the runner's host when the profile is not isolated, so it hands over at most what the task's own agent reaches; " +
			"also lists and stops those (forward ls rows name the target). " +
			"A to: condition (--grant-condition forward_local=to:HOST:PORT,…) bounds the host and port the runner connects to, compared as text: a name is never resolved"
	case protocol.Capability_ForwardRemote:
		return "open remote port forwards (-R): the runner listens WHERE THE TASK'S AGENT RUNS, on a sandboxed task's own loopback; also lists and stops those. " +
			"A to: condition (--grant-condition forward_remote=to:HOST:PORT,…) bounds the address and port the runner listens on (no address given is 127.0.0.1)"
	case protocol.Capability_ForwardLocalHost:
		return "open local port forwards that connect FROM THE RUNNER'S HOST (forward -L / -W with --host), whatever the task's agent runs in: " +
			"the host's loopback and network, which a sandboxed task's own agent does not reach; also lists and stops those. " +
			"NOT implied by forward_local and does not imply it. " +
			"A to: condition (--grant-condition forward_local_host=to:HOST:PORT,…) bounds the host and port as for forward_local"
	case protocol.Capability_ForwardRemoteHost:
		return "open remote port forwards that listen ON THE RUNNER'S HOST (forward -R with --host), whatever the task's agent runs in; also lists and stops those. " +
			"NOT implied by forward_remote and does not imply it. " +
			"A to: condition (--grant-condition forward_remote_host=to:HOST:PORT,…) bounds the address and port the runner listens on as for forward_remote"
	case protocol.Capability_ForwardLink:
		return "put a network interface at each end of a forward (forward --ip): every service bound to all addresses " +
			"on either host becomes reachable from the other, over any IP protocol; " +
			"always on the runner's host, also for a sandboxed task; NOT implied by any other forward bit"
	case protocol.Capability_ForwardTap:
		return "read the payload crossing a port forward (forward tap) — cleartext, " +
			"so routinely Authorization headers, git credentials and database passwords; " +
			"NOT implied by the bits that open a forward, and not needed for the byte counts on `forward ls`; it also lists the forwards in its scope"
	case protocol.Capability_ExecTap:
		return "read the payload crossing an out-of-band exec (exec tap) — its stdin as well as its output, " +
			"which through the ssh gateway is whatever the remote tool speaks, typed passwords included; " +
			"NOT implied by exec_run or exec_view, and not needed for the byte counts on `exec ls`; it also lists the execs in its scope"
	case protocol.Capability_Notify:
		return "send operator notifications (notify, and the --notify of await-idle / await-progress); does NOT read them, that is notify_view"
	case protocol.Capability_NotifyView:
		return "read the notifications sent to the operator (notify-watch: the recent backlog, then live), the ones from tasks in this bit's scope: by default yours and your descendants'. " +
			"An await-idle / await-progress notification counts as from the task it watched. One from no task (the operator's own, an external client's) is shown only with a global scope, " +
			"and one from a pruned task leaves a subtree. NOT implied by board_observe or notify, and implies neither"
	case protocol.Capability_Prune:
		return "prune terminal tasks, list the pruned ones in its scope (id, repo, prompt) and put them back (restore); over a limited subtree it frees places, and pruning an ended task in the middle lifts the limits for the tasks below it"
	case protocol.Capability_RunnerAdmin:
		return "runner administration: server dial-runner, and the dial records the server keeps dialing (runner dial add, runner dial ls, runner dial rm). " +
			"Its scope is the tasks a record's key is bound to (runner enroll --bind): a record on an unbound key, and server dial-runner, need it global. " +
			"A to: condition (--grant-condition runner_admin=to:HOST:PORT,…, or hosts:NAME,.DOMAIN,ADDR,ADDR/LEN[+ports:P-Q]) bounds every candidate to those hosts and ports; server dial-runner needs it unconditioned"
	case protocol.Capability_RunnerEnroll:
		return "decide which runner keys may register: runner enroll, runner keys, runner unenroll; " +
			"make one runner leave (runner kick), and give one no new task (runner drain); NOT implied by runner_admin, and not runner maint / runner update (that is runner_maint). " +
			"Its scope is the tasks a key may be bound to (runner enroll --bind): an unbound key, and a runner on one, need it global. Whose tasks a key takes (runner serves, runner enroll --serves) is the operator's alone"
	case protocol.Capability_RunnerMaint:
		return "run a named maintenance operation of a runner's machine (runner maint; runner update is its \"update\"): the command written in the roots file " +
			"of the runner that can act on that machine. One that restarts ends the live tasks there. Names an operation, never a command. NOT implied by runner_enroll. " +
			"Its scope is the tasks a runner's key is bound to (runner enroll --bind): a runner on an unbound key needs it global, or named by a condition. " +
			"A runners: condition (--grant-condition runner_maint=runners:RUNNER:OP,…) bounds it to those runners and operations, and reaches a runner it names whatever the scope. " +
			"The id the verbs take is read in ls, which needs runner_view"
	case protocol.Capability_RunnerEdit:
		return "change a runner's roots file: add, change or remove a root (runner roots add / set / rm) and set how many tasks it runs at once (runner max-tasks) and which routes file transfers and port forwards may take there (runner file-and-forward-routes), " +
			"on a runner whose own file says \"remote_edit\": true; never its update entries. " +
			"A new root is a directory of that machine that tasks, file transfer and git queries can then reach. NOT implied by any other runner bit. " +
			"Its scope is the tasks a runner's key is bound to (runner enroll --bind): a runner on an unbound key needs it global"
	case protocol.Capability_BoardObserve:
		return "list board topics, read a topic's retained messages, list its subscribers, list and read archives (board archives, board read --archive) -- " +
			"the overview's board section (overview) reads topics and each one's newest message this way; " +
			"and read another task's direct messages (its chat.<id>, chat.operator, a tree.<id> you are not in) by any agent verb. " +
			"NOT the notifications tasks send the operator (that is notify_view). " +
			"NOT required to send, to read your own inbox, or to read a group topic"
	case protocol.Capability_BoardPurge:
		return "destroy an agentboard topic's retained-message buffer (agent purge / board purge) " +
			"or every message of one conversation, across each topic it spans (board purge-thread); " +
			"or withdraw messages from every agent path while leaving them readable to the operator " +
			"(board retract, board retract-thread); or forget a task's contacts, one or all, " +
			"within the bit's scope (board clear-contacts); or delete an archive or one message in it " +
			"(board purge --archive / agent purge --archive)"
	case protocol.Capability_BoardSend:
		return "publish to the agentboard in the operator's name (board send, board wake); " +
			"NOT required for agent send"
	case protocol.Capability_BoardPeer:
		return "publish beyond the task's base set, within the bit's scope: the chat.<id> of tasks the scope covers, " +
			"and free-form topics when the scope is global (--scope-for board_peer=ids:<task> for one target); " +
			"NOT required for its own lineage, chat.operator, or replying to a message addressed to it (board subscribers shows each task's contacts); never opens a tree.<id> it is not in"
	case protocol.Capability_BoardPersist:
		return "keep an agentboard topic past its TTL and a server restart (board retain --ttl <d>|forever, --clear), " +
			"empty a retained topic's in-memory ring (board flush), or freeze a topic's history into an archive (board archive), " +
			"on topics the task may publish to; never a chat.<id> topic. NOT board_purge, and NOT implied by it"
	case protocol.Capability_BoardMember:
		return "subscribe another task to a topic, or make it a member (board subscribe / unsubscribe / join / leave), " +
			"for tasks in the bit's scope; subscribe only where the target can already read, join only where the holder " +
			"can itself publish; never chat.*, never a tree.<id> outside its lineage"
	case protocol.Capability_RecordPersist:
		return "switch a session's PTY recording on, open a session recorded (session new --record, issue decide --record), or keep a record " +
			"longer (record on / record keep --forever|--for a later expiry), for tasks in the bit's scope. Keeping takes " +
			"the server's disk, and under its record cap pushes the oldest records out"
	case protocol.Capability_RecordDelete:
		return "delete PTY records (record rm), switch recording off (record off), or shorten a record's retention, " +
			"for tasks in the bit's scope; an override with exclude_self keeps a task from doing it to its own record. NOT prune"
	case protocol.Capability_TranscriptRead:
		return "list and read the agents' transcripts of a task's working directory (transcript ls / get / time / usage), " +
			"for tasks in the bit's scope; a --no-worktree task's directory is the repo itself, so its list holds every session run there. " +
			"--grant-condition transcript_read=agents:STORE,… bounds which stores (claude, codex, …) every one of these reads. " +
			"NOT exec_view: a transcript holds what never reached a screen — files the agent read, subagents, past runs"
	case protocol.Capability_ScheduleEdit:
		return "create, edit or delete server-kept cron schedules (schedule new / edit / rm), " +
			"and unbind a task from one with a foreground resume or `session mode … foreground` of a task bound to a schedule; " +
			"each target must be within reach. Besides this bit, schedule new without --task needs spawn, " +
			"schedule new --task T and an edit binding T need resume over T, and schedule edit needs spawn " +
			"(task still to be created) or resume over the bound task; schedule rm needs neither. " +
			"Reading schedules (schedule ls / show) needs no bit. " +
			"Strong: a schedule fires on its own, with the authority stored when it was created or edited"
	case protocol.Capability_ScheduleRun:
		return "explicitly fire a saved schedule (schedule run), within this bit's scope; " +
			"also needs spawn before its task is created, or resume or resume_exact over its bound task. " +
			"Does not authorize creating, editing, deleting or unbinding schedules"
	case protocol.Capability_CredentialIssue:
		return "issue credential tasks: a key pair whose holder connects with the issued task's caps and scope (credential new / rekey); attenuated like spawn, and a credential can never hold this bit (a user can). Issuing names no task; re-key reaches only credentials in your own subtree (your descendants) within this bit's scope, and an operator hands someone else's credential over by reparenting it"
	case protocol.Capability_ActionAdmin:
		return "define, edit and delete server-defined actions, the named commands an ActionSet-conditioned exec_run or exec_host may run (action new / edit / rm; action ls also admits exec_run and exec_host). No scope; an edit is refused unless you could re-grant every task and schedule whose grant names the action, as caps set would need, and never when your own grant names it"
	case protocol.Capability_HostLog:
		return "read the server's and connected runners' process logs as a tail or byte range (server log, runner log). No scope: a process log mixes every task on that host"
	case protocol.Capability_WorktreeMode:
		return "choose a task's worktree mode and skill injection when opening or resuming it, or when an issue decision starts or resumes it (--worktree / --no-worktree, --inject / --no-inject) instead of its root's. No scope: creating names no task; a resume is bounded by your resume scope"
	case protocol.Capability_IssueEdit:
		return "file, edit, propose approaches for, drop, reopen, archive and remove issues in the server's issue list (issue new / edit / propose / close / reopen / rm / archive / unarchive), record that one's work landed (issue landed), and list, show and count issues (issue ls / show / stats). Starts nothing. Scoped by the issue's filer: by default you act on, and see, only issues filed by you and your descendants; a wider scope for this bit reaches more (your visibility, and ids you were given for other bits, do not widen what you read). A task started or resumed by an issue decision shows that one issue (issue show) and reports its landing (issue landed) without this bit or any other"
	case protocol.Capability_IssueDecide:
		return "answer an issue with a decision, which starts a task for it (issue decide); also needs spawn (or resume, for decide --task, which resumes an ended task in your resume scope instead), and the started task is bounded by your own grant. Also lists, shows and counts issues (issue ls / show / stats), as issue_edit does. Scoped by the issue's filer: by default you decide only issues filed by you and your descendants; a wider scope for this bit reaches more"
	case protocol.Capability_IssueView:
		return "list, show and count issues (issue ls / show / stats) and follow their changes on watch, and nothing else: files, edits, closes and decides none. " +
			"issue_edit and issue_decide read the same. Scoped by the issue's filer: by default you see the issues filed by you and your descendants; " +
			"a wider scope for this bit reaches more (your visibility, and ids you were given for other bits, do not widen what you read)"
	case protocol.Capability_Reparent:
		return "move a task's parent link (caps set-parent, or --swap with its parent) inside your own subtree: the task a strict descendant of yours in this bit's scope, " +
			"moved under you or under one of your descendants. Both ends stay in your subtree, so the tasks you reach are the same afterwards; " +
			"a task or a new parent outside it is refused. It grants no caps and changes no scope, closes no connection, and checks no spawn limit " +
			"(a subtree moved into a full one leaves it over its limit, and a task keeps its own spawn_depth). " +
			"The move is recorded on the task (reparent= in ls): who moved it and when. The operator holds it through all and may move any task anywhere"
	case protocol.Capability_RunnerView:
		return "see the runners: ls's RUNNERS (with each runner's machine load, memory and disk, and the server's), watch's runner rows, the runners' rows of conns and their trsf state, " +
			"the candidates of an ambiguous open (without it: profile_required or runner_choice_hidden), a queued task's wait reason, " +
			"and, with host_log, a runner's process log. No scope: every runner, only the ones a --grant-condition runner_view=runners:RUNNER,… names, or none. " +
			"A global view of tasks shows no runner without it"
	case protocol.Capability_WorkspaceView:
		return "list and read the workspace copies kept on the server (workspace ls --server, show --server, pull): " +
			"their task ids, server addresses and repo paths. Changes nothing. No scope: every copy of the operator's or, for a user and their tasks, of that user's. " +
			"pull also writes your local .harness/config, which a task's harness-cli does not read, so in a task only ls and show work"
	case protocol.Capability_WorkspaceEdit:
		return "store, remove and rename the workspace copies kept on the server (workspace push, rm --server, rename --server); " +
			"push --force overwrites a copy another of the same owner's clients or tasks pushed. Does not read one back (that is workspace_view). No scope: every copy of the operator's or, for a user and their tasks, of that user's. " +
			"push reads your local .harness/config, which a task's harness-cli does not read, so in a task only rm and rename work"
	case protocol.Capability_ServerMaint:
		return "run one of the server's own maintenance operations (server maint): the commands written in the server's " +
			"<data-dir>/maintenance.json on its host, which may restart the server (its live tasks are held and re-adopted). " +
			"Names an operation, never a command. Not implied by runner_enroll, runner_admin or runner_maint. No scope: there is one server"
	case protocol.Capability_All:
		return "full capability set (operator-equivalent)"
	default:
		return ""
	}
}

// ScopeInfo is the machine-readable description of one scope form, emitted
// alongside the capability catalog by `harness-cli caps --json`.
type ScopeInfo struct {
	Syntax      string `json:"syntax"`
	Description string `json:"description"`
}

// ScopesCatalog describes what a --scope value may say. A capability names a
// verb; a scope names which tasks that verb may be pointed at, and without one
// every granted bit reaches every task on the server.
func ScopesCatalog() []ScopeInfo {
	return []ScopeInfo{
		{"subtree", "self + every task it spawned, transitively (the default when --scope is omitted)"},
		{"none", "self only; a task that may create children but not supervise them"},
		{"global", "every task on the server; the explicit opt-out from confinement"},
		{"descendants", "the subtree WITHOUT self; e.g. may drive its workers but not itself"},
		{"<base>-self", "any base with self removed; none-self is the empty set (holds the bit, points nowhere)"},
		{"ids:<id>[,<id>]", "self + exactly the named tasks, and nothing else"},
		{"subtree+ids:<id>", "self + descendants + the named tasks"},
		{"<visibility>/<action>", "visibility rank / action rank; e.g. global/subtree sees the server, acts on its subtree"},
		{"+vis-ids:<id>", "additionally SEE those tasks without being able to act on them"},
	}
}

// CapGroup is the heading a capability is listed under where the whole set is
// too long to scan (the WebUI's chips and holder list). It names what the bit
// acts on and carries no authority. "" only for none, all and a bit nobody has
// placed, which TestEveryGrantableCapHasAGroup refuses.
func CapGroup(c protocol.Capability) string {
	switch c {
	case protocol.Capability_Spawn, protocol.Capability_ResumeExact, protocol.Capability_Resume,
		protocol.Capability_Cancel, protocol.Capability_Prune, protocol.Capability_Reparent,
		protocol.Capability_WorktreeMode,
		// A credential is a task of its own, held outside the harness.
		protocol.Capability_CredentialIssue:
		return "タスク"
	case protocol.Capability_ExecView, protocol.Capability_ExecCowrite, protocol.Capability_ExecControl,
		protocol.Capability_ExecResize, protocol.Capability_ExecRun, protocol.Capability_ExecHost,
		protocol.Capability_ExecTap:
		return "画面・コマンド実行"
	case protocol.Capability_FileRead, protocol.Capability_FileWrite, protocol.Capability_RecordPersist,
		protocol.Capability_RecordDelete, protocol.Capability_TranscriptRead:
		return "ファイル・記録"
	case protocol.Capability_ForwardLocal, protocol.Capability_ForwardRemote,
		protocol.Capability_ForwardLocalHost, protocol.Capability_ForwardRemoteHost,
		protocol.Capability_ForwardLink, protocol.Capability_ForwardTap:
		return "通信の転送"
	case protocol.Capability_BoardObserve, protocol.Capability_BoardPurge, protocol.Capability_BoardSend,
		protocol.Capability_BoardPeer, protocol.Capability_BoardPersist, protocol.Capability_BoardMember,
		protocol.Capability_Notify, protocol.Capability_NotifyView:
		return "掲示板・通知"
	case protocol.Capability_RunnerView, protocol.Capability_RunnerAdmin, protocol.Capability_RunnerEnroll,
		protocol.Capability_RunnerMaint, protocol.Capability_RunnerEdit, protocol.Capability_ServerMaint, protocol.Capability_HostLog:
		return "runner・server"
	case protocol.Capability_ScheduleEdit, protocol.Capability_ScheduleRun, protocol.Capability_ActionAdmin:
		return "schedule・action"
	case protocol.Capability_IssueView, protocol.Capability_IssueEdit, protocol.Capability_IssueDecide:
		return "issue"
	case protocol.Capability_WorkspaceView, protocol.Capability_WorkspaceEdit:
		return "workspace"
	}
	return ""
}

// CapInfo is the machine-readable description of one capability, emitted by
// `harness-cli caps --json`.
type CapInfo struct {
	Name        string `json:"name"`
	Bit         uint64 `json:"bit"`
	Description string `json:"description"`
}

// CapsCatalog returns every grantable capability with its bit value and
// description, in GrantableCaps() order (none … all).
func CapsCatalog() []CapInfo {
	caps := GrantableCaps()
	out := make([]CapInfo, len(caps))
	for i, c := range caps {
		out[i] = CapInfo{Name: c.String(), Bit: uint64(c), Description: CapDescription(c)}
	}
	return out
}

// WriteCaps renders the capability catalog to w: an aligned table by default,
// or indented JSON when asJSON is set. Backs `harness-cli caps`.
func WriteCaps(w io.Writer, asJSON bool) error {
	cat := CapsCatalog()
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Capabilities []CapInfo   `json:"capabilities"`
			Scopes       []ScopeInfo `json:"scopes"`
		}{cat, ScopesCatalog()})
	}
	// Each section gets its own tabwriter. One shared writer would align the
	// capability column to the width of the scope syntaxes and the trailing
	// prose, which is how the first version of this came out.
	capsTW := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(capsTW, "CAPABILITY\tBIT\tDESCRIPTION")
	for _, ci := range cat {
		fmt.Fprintf(capsTW, "%s\t0x%03x\t%s\n", ci.Name, ci.Bit, ci.Description)
	}
	if err := capsTW.Flush(); err != nil {
		return err
	}

	fmt.Fprintln(w)
	scopeTW := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(scopeTW, "SCOPE\tDESCRIPTION")
	for _, si := range ScopesCatalog() {
		fmt.Fprintf(scopeTW, "%s\t%s\n", si.Syntax, si.Description)
	}
	if err := scopeTW.Flush(); err != nil {
		return err
	}

	_, err := fmt.Fprint(w, "\nA capability names a verb; a scope names which tasks it may target.\n"+
		"--scope-for CAPS=SCOPE narrows ONE capability (or a comma-separated list)\n"+
		"below the task's own scope; the lists must not overlap. Visibility is a\n"+
		"property of the task, so it has no per-capability form: a verb can never\n"+
		"reach further than what `ls` shows.\n"+
		"An omitted --caps grants NONE of these: a spawn hands its child no\n"+
		"control plane unless the flag names one (the data plane - agentboard\n"+
		"within its base set, its own subtree's ls - needs no capability).\n"+
		"board_peer is scoped like every other bit: it opens the chat.<id> of the\n"+
		"tasks its scope covers, and free-form topics only with a global scope.\n"+
		"Both attenuate on spawn, and `caps set` re-grants either on a live task.\n"+
		"subtree membership follows the task's parent link (who spawned whom);\n"+
		"`caps set-parent` re-points that link on a live task (--swap inverts\n"+
		"the task with its current parent) without touching caps or scope.\n"+
		"\nDELEGATION\n"+
		"A task also carries a delegation bound: what it may write onto the tasks\n"+
		"it spawns or re-grants. A child gets your caps ∩ your --delegate-caps ∩\n"+
		"what it asks for, and its scope at most your --delegate-scope, which\n"+
		"takes the --scope grammar and is read around YOU for the ids you may\n"+
		"name. The default (delegate=none delegate-scope=subtree) hands down no\n"+
		"bits, and lets you name your own and your descendants' ids. `whoami`\n"+
		"shows yours. A bit you do not hold or may not delegate is refused by\n"+
		"name (`caps refused: …`), never trimmed; `all` is every bit, so name\n"+
		"the bits instead. A scope rank above your --delegate-scope (the action\n"+
		"base, the visibility half, a --scope-for or --delegate-scope rank) is\n"+
		"refused the same way (`scope refused: …`); every reason comes in one\n"+
		"message. An omitted --scope is narrowed, not refused, as an omitted\n"+
		"--caps is none. An id refused as \"outside what you may delegate\" is the\n"+
		"operator's to widen: `caps set <id> --delegate-caps … --delegate-scope …`\n"+
		"(with --cascade, also clamps the task's descendants to the new bound).\n"+
		"\nSPAWN LIMITS\n"+
		"--spawn-depth N|unbounded: how many more generations may be created\n"+
		"below a task. A child gets min(what it asks for, yours - 1); at 0 a task\n"+
		"creates nothing. --max-descendants N|unbounded: how many tasks a\n"+
		"task's subtree may hold, itself excluded, ended ones included until\n"+
		"pruned. Every ancestor's limit is checked when a task is created, so a\n"+
		"child's larger number does not widen its parent's. Both default to\n"+
		"unbounded. Ending or cancelling a task frees no place: reuse one by\n"+
		"resuming it; a place is freed when the task is pruned. `whoami` shows\n"+
		"yours and the room left; `caps set` changes them on one task, and\n"+
		"--cascade never does.\n"+
		"Grant only what the work needs: an agent given spawn with limits is\n"+
		"bounded only while it lacks prune over its subtree.\n")
	return err
}

// CapNames returns the string representation of each capability.
func CapNames(caps []protocol.Capability) []string {
	names := make([]string, len(caps))
	for i, c := range caps {
		names[i] = c.String()
	}
	return names
}

// CapsLabel renders a capability bitmask as "all", "none", or a comma-joined
// list of the set granular cap names (from Capability.String()). Single source
// of names — no literal map.
func CapsLabel(c protocol.Capability) string {
	if c == protocol.Capability_All {
		return "all"
	}
	if c == protocol.Capability_None {
		return "none"
	}
	var names []string
	for _, g := range GrantableCaps() {
		if g == protocol.Capability_None || g == protocol.Capability_All {
			continue
		}
		if c&g == g {
			names = append(names, g.String())
		}
	}
	return strings.Join(names, ",")
}

// CapsFlagUsage is the --caps help text for session new. It lived as three identical literals, which is exactly the shape that
// ends up describing two different defaults after one edit.
//
// One text on every surface now. The TUI used to carry its own (capsFlagUsage
// there, deleted with the rest of its hand-written flag types) because its
// flag overrode a session default rather than the parser default; it parses
// from the declaration, so there is one --caps and one description of it.
const CapsFlagUsage = "comma-separated capability names to grant the task " +
	"(e.g. spawn,file_read / all / none); a name may be subtracted with a " +
	"leading dash, as in all,-spawn; default: none — a spawn grants nothing " +
	"unless this flag names it. With --resume, --caps re-grants caps to the " +
	"task (else its persisted caps are kept)"

// ParseCaps converts a comma-separated list of capability names into a bitmask.
// Empty/whitespace → Capability_None (default-deny); unknown name → error.
//
// The empty case is the DEFAULT of every --caps flag, so omitting the flag
// grants nothing: authority has to be typed out. It used to mean
// Capability_All ("inherit whatever the spawner holds"), which made every
// unadorned `submit` hand its child the full control plane. Nothing is lost
// by the flip that `caps set` cannot restore on a live task.
//
// Names are case-sensitive and match the snake_case string representation
// produced by Capability.String() (e.g. "spawn", "file_read", "exec_view").
//
// A term may be prefixed with "-" to subtract it: "all,-spawn" is every
// capability except spawn. Parsing is two-pass — every positive term is OR'd
// into the base, then every negative term is cleared — so the result does not
// depend on term order and "-spawn,all" means the same thing. A list of only
// negatives is rejected rather than assumed to start from "all": the implied
// base is not something the reader can see. Requiring a positive term also
// keeps the flag value from ever starting with "-".
func ParseCaps(s string) (protocol.Capability, error) {
	if strings.TrimSpace(s) == "" {
		return protocol.Capability_None, nil // omitted → grant nothing (default-deny)
	}
	grantable := GrantableCaps()
	byName := make(map[string]protocol.Capability, len(grantable))
	for _, c := range grantable {
		byName[c.String()] = c
	}
	var out, negated protocol.Capability
	sawPositive := false
	for _, term := range strings.Split(s, ",") {
		term = strings.TrimSpace(term)
		name, negative := strings.CutPrefix(term, "-")
		name = strings.TrimSpace(name)
		c, ok := byName[name]
		if !ok {
			return 0, fmt.Errorf("unknown capability %q (valid: %s)",
				name, strings.Join(CapNames(grantable), ", "))
		}
		if negative {
			negated |= c
			continue
		}
		sawPositive = true
		out |= c
	}
	if negated != 0 && !sawPositive {
		return 0, fmt.Errorf("caps %q: a subtractive list needs a base to subtract from (e.g. %q)",
			s, "all,"+s)
	}
	return out &^ negated, nil
}

// CapTier is how strong a capability is, for the audit view (`caps audit`, the
// TUI `i` modal, the WebUI 権限 tab). The criteria are in the caps-audit spec:
// strong creates a principal, takes a session over, destroys what cannot come
// back, speaks as the operator, opens a network path or reads secrets in
// transit; mid writes into or runs inside another task, or observes other
// tasks' board traffic; weak looks or notifies.
type CapTier int

const (
	TierStrong CapTier = iota
	TierMid
	TierWeak
)

// Label is the tier's short display form, shared by every surface.
func (t CapTier) Label() string {
	switch t {
	case TierStrong:
		return "強"
	case TierMid:
		return "中"
	default:
		return "弱"
	}
}

// CapScopeKind says whether a task scope bounds a bit's reach. A ScopeNone
// bit acts on something no task scope contains — a board topic, a runner, the
// operator's egress, or a task not yet created — so its scope is not shown as
// a reach. The bits are authority.UnscopedCaps; server's capTargetClasses makes
// the same classification for the gates, and a server test holds the two
// together.
type CapScopeKind int

const (
	ScopeOwn CapScopeKind = iota
	ScopeNone
)

type capAuditEntry struct {
	tier      CapTier
	impliedBy []protocol.Capability
}

// capAuditTable is the one place tiers and implications are written
// down. Every granular bit has an explicit entry
// (TestEveryGrantableCapHasATier).
var capAuditTable = map[protocol.Capability]capAuditEntry{
	protocol.Capability_Spawn:       {tier: TierStrong},
	protocol.Capability_Resume:      {tier: TierStrong},
	protocol.Capability_ExecControl: {tier: TierStrong},
	protocol.Capability_BoardPurge:  {tier: TierStrong},
	protocol.Capability_Prune:       {tier: TierStrong},
	protocol.Capability_BoardSend:   {tier: TierStrong},
	// Scoped (runner_admin by scope, R1): a dial record is reached through
	// the binding of the key it dials; an unbound key, and a single server
	// dial-runner, need it global. Strong: it is the server's network reach.
	protocol.Capability_RunnerAdmin: {tier: TierStrong},
	// Scoped (bound enrollment, C1): a key bound to S needs every task in S
	// in scope; an unbound key needs it global. Strong: a key bound to T hands
	// whoever holds its private half T's prompt and a ticket with T's caps.
	protocol.Capability_RunnerEnroll: {tier: TierStrong},
	// Scoped as runner_enroll is, except that a runner its condition names
	// needs no scope. Strong: it runs a command on another machine and may end
	// every task there.
	protocol.Capability_RunnerMaint: {tier: TierStrong},
	// Scoped as runner_enroll is. Strong: it opens a directory of another
	// machine to tasks and file transfer.
	protocol.Capability_RunnerEdit:    {tier: TierStrong},
	protocol.Capability_ExecTap:       {tier: TierStrong},
	protocol.Capability_ForwardTap:    {tier: TierStrong},
	protocol.Capability_ForwardLocal:  {tier: TierStrong},
	protocol.Capability_ForwardRemote: {tier: TierStrong},
	// Strong as the two they split from: a network position on the runner's
	// host, outside any sandbox.
	protocol.Capability_ForwardLocalHost:  {tier: TierStrong},
	protocol.Capability_ForwardRemoteHost: {tier: TierStrong},
	protocol.Capability_ForwardLink:       {tier: TierStrong},
	protocol.Capability_ExecCowrite:       {tier: TierMid, impliedBy: []protocol.Capability{protocol.Capability_ExecControl}},
	protocol.Capability_ExecRun:           {tier: TierMid},
	// Strong: the runner's host as the runner's user, outside any sandbox.
	protocol.Capability_ExecHost:      {tier: TierStrong},
	protocol.Capability_FileWrite:     {tier: TierMid},
	protocol.Capability_Cancel:        {tier: TierMid},
	protocol.Capability_BoardPeer:     {tier: TierMid},
	protocol.Capability_BoardObserve:  {tier: TierMid},
	protocol.Capability_BoardPersist:  {tier: TierMid},
	protocol.Capability_BoardMember:   {tier: TierMid},
	protocol.Capability_RecordPersist: {tier: TierMid},
	protocol.Capability_RecordDelete:  {tier: TierStrong},
	// Strong: a transcript carries the full text of every file the agent read.
	protocol.Capability_TranscriptRead: {tier: TierStrong},
	// Strong: a schedule starts an agent unattended, over and over, with a
	// stored grant (pillar S, S-D16/S-D17). Scoped: the handler resolves the
	// schedule's task (or its creator) through the bit.
	protocol.Capability_ScheduleEdit: {tier: TierStrong},
	protocol.Capability_ScheduleRun:  {tier: TierStrong},
	// Strong: the secret leaves the harness and works until its expiry.
	// Scoped: issuing names no task; re-key reaches only credentials in the
	// caller's own subtree (its descendants) within this bit's scope. An
	// operator hands someone else's credential over by reparenting it.
	protocol.Capability_CredentialIssue: {tier: TierStrong},
	protocol.Capability_ActionAdmin:     {tier: TierStrong},
	// Strong: a host's process log mixes every task on that host and cannot be
	// scoped to a subset of tasks (pillar C, G19).
	protocol.Capability_HostLog: {tier: TierStrong},
	// Strong: a task without a worktree writes in the repo checkout every
	// other task and the operator share.
	protocol.Capability_WorktreeMode: {tier: TierStrong},
	// Mid: it plants text a decider may act on, and starts nothing itself.
	protocol.Capability_IssueEdit: {tier: TierMid},
	// Strong: a decision starts a task (bounded by the decider's grant and spawn).
	protocol.Capability_IssueDecide: {tier: TierStrong},
	protocol.Capability_ResumeExact: {tier: TierMid, impliedBy: []protocol.Capability{protocol.Capability_Resume}},
	protocol.Capability_ExecView:    {tier: TierWeak, impliedBy: []protocol.Capability{protocol.Capability_ExecCowrite, protocol.Capability_ExecControl}},
	protocol.Capability_ExecResize:  {tier: TierWeak},
	protocol.Capability_FileRead:    {tier: TierWeak},
	protocol.Capability_Notify:      {tier: TierWeak},
	// Weak: it reads text the tasks in its scope wrote for the operator, and
	// acts on nothing.
	protocol.Capability_NotifyView: {tier: TierWeak},
	// Weak: it looks (host names, roots, slot counts) and acts on nothing.
	protocol.Capability_RunnerView: {tier: TierWeak},
	// Weak: it reads issues (text a filer wrote) and acts on nothing; the
	// other two issue bits read the same.
	protocol.Capability_IssueView: {tier: TierWeak, impliedBy: []protocol.Capability{protocol.Capability_IssueEdit, protocol.Capability_IssueDecide}},
	// Mid: it rewrites who reaches whom inside the holder's subtree (the new
	// parent gains reach over the moved task's subtree, with the caps it
	// already held) and writes no authority.
	protocol.Capability_Reparent: {tier: TierMid},
	// Weak: it reads text the operator stored (task ids, addresses, paths) and
	// acts on nothing.
	protocol.Capability_WorkspaceView: {tier: TierWeak},
	// Mid: it can replace or delete a stored workspace, which a later pull on
	// another PC writes into that PC's file; it starts and stops nothing.
	protocol.Capability_WorkspaceEdit: {tier: TierMid},
	// Strong: it runs commands on the server's host and may restart the
	// server, which pauses every live session.
	protocol.Capability_ServerMaint: {tier: TierStrong},
}

// CapTierOf is c's audit tier. A bit missing from the table reads as strong,
// so an unclassified bit is shown where it will be looked at.
func CapTierOf(c protocol.Capability) CapTier {
	if e, ok := capAuditTable[c]; ok {
		return e.tier
	}
	return TierStrong
}

// CapScopeKindOf says whether a task scope bounds c.
func CapScopeKindOf(c protocol.Capability) CapScopeKind {
	if authority.UnscopedCaps&c != 0 {
		return ScopeNone
	}
	return ScopeOwn
}

// CapImpliedBy lists the stronger bits whose holders can also do what c
// allows; the audit lists literal holders only and notes these.
func CapImpliedBy(c protocol.Capability) []protocol.Capability { return capAuditTable[c].impliedBy }

// AuditOrder is every granular bit, strongest tier first and GrantableCaps
// order within a tier.
func AuditOrder() []protocol.Capability {
	var out []protocol.Capability
	for _, tier := range []CapTier{TierStrong, TierMid, TierWeak} {
		for _, c := range GrantableCaps() {
			if c == protocol.Capability_None || c == protocol.Capability_All {
				continue
			}
			if CapTierOf(c) == tier {
				out = append(out, c)
			}
		}
	}
	return out
}
