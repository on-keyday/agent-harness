package gate

// The server functions allowed to make the gate values that grant authority,
// as "file.go:Function" of the package server source they sit in. The
// server's guard tests (server/gate_guard_test.go) fail on a call from any
// other function, and on an entry that no longer calls. There is no reason
// column: what makes the list a control is that changing it is a change to
// this directory, which is shown when it lands.

// IdentityCallers may call OperatorIdentity / TaskIdentity / RunnerIdentity:
// the handshake functions that record who a connection authenticated as.
var IdentityCallers = []string{
	"gate_facts.go:RecordOperatorIdentity",
	"gate_facts.go:RecordAgentIdentity",
	"gate_facts.go:RecordCredentialIdentity",
	"gate_facts.go:RecordRunnerIdentity",
}

// ResolveCallers may call Resolve: the server paths that need a connection's
// principal outside a request (a request's principal comes from the Router).
var ResolveCallers = []string{
	// The board's per-connection liveness, reached from every agent verb with
	// the connection alone.
	"agent_taskcontrol.go:boardStateOf",
	// pubsub: the notifications JOIN, its delivery and backlog, and the per-publish filters of the
	// runners / conns / forwards / execs status topics.
	"pubsub_authz.go:notifyViewAs",
	// runners.status: told to those whose runner view shows the runner, as `ls`'s RUNNERS.
	"pubsub_authz.go:runnerViewAs",
	"pubsub_authz.go:connEventVisibleTo",
	"pubsub_authz.go:forwardEventVisibleTo",
	"pubsub_authz.go:execEventVisibleTo",
	// issues.status: told only to the subscribers whose `issue ls` shows the issue.
	"issue_handler.go:issueEventVisibleTo",
	// The caps-request record: whether a task refused through denyTaskControl,
	// which has the connection alone, already holds the bit it was refused.
	// Read only; it decides whether a refusal is recorded, never an answer.
	"caps_request_record.go:recordDenial",
	// caps_requests.status: told only to the subscribers whose
	// caps_request_list shows the task's entries.
	"caps_request_handler.go:capsRequestEventVisibleTo",
	"task_event_audience.go:taskEventAudience",
	// Closing a credential's connections that hold nothing any more.
	"server.go:dropStaleCredentialConns",
}

// InternalPermitCallers may mint each internal permit (spec §5.5): the server
// paths that end a forward or an exec, or write a grant, without a request.
// The key is the gate function's name. Each constructor can only check its
// fact; this list is what keeps a request handler from calling it. TestPermit
// has no caller outside tests.
var InternalPermitCallers = map[string][]string{
	"OnRunEnded": {
		"port_forward_list.go:reapTaskPortForwards",
		"port_forward_list.go:visiblePortForwards",
	},
	"OnConnGone": {
		"exec_run.go:DropExecRunsForConn",
		"port_forward_list.go:DropPortForwardsForConn",
	},
	"OnRunnerGone": {
		"exec_run.go:DropExecRunsForRunner",
		"port_forward_list.go:DropRunnerStateForwards",
	},
	// Minted by the RunnerRouter (runner_route.go) from the message's own
	// ownership check; no server function calls them.
	"OnRunnerForward": {},
	"OnRunnerExec":    {},
	"CascadeFrom":     {"set_caps_handler.go:finishSetCaps"},
	// Derived from a request's own Condition permit; listed so that a
	// handler holding one for another kind cannot end a forward or an exec it
	// did not register.
	"RegisteredBy": {
		"port_forward.go:finishLocalForward",
		"port_forward.go:finishPlaneForward",
		"port_forward.go:finishRemoteForward",
		"port_forward.go:prepareForwardPlace",
	},
	"RollbackOf": {"exec_run.go:openExecRun"},
	// A watcher's fire, checked against its requester as it stands (D20).
	"RequireWatcherFire": {
		"await_idle_handler.go:fireIdleBoard",
		"await_idle_handler.go:fireIdleNotify",
		"await_progress_handler.go:fireProgressBoard",
		"await_progress_handler.go:fireProgressNotify",
	},
	// A schedule firing's act: the stored grant, record flag and bound task.
	"FromSchedule": {"schedule_fire.go:fireScheduleChecked"},
	// An issue's decision starts a task with the decider's grant.
	"FromDecision": {"issue_handler.go:issueDecide"},
	// The same decision naming an ended task to resume (Amendment 4).
	"FromResumeDecision": {"issue_handler.go:issueDecide"},
	"TestPermit":         {},
	// Their board counterparts: test-only, like TestPermit.
	"TestTopicPermit":           {},
	"TestObserving":             {},
	"TestRunnerForwardReport":   {},
	"TestRunnerDataPlaneReport": {},
}

// ServeCallers may serve the Router (gateRouter().Serve): Router.Serve
// accepts any Identity, so only the function that serves a request with the
// identity of the connection it arrived on may call it.
var ServeCallers = []string{"task_handler.go:Handle"}

// RunnerServeCallers may serve the RunnerRouter (router().Serve): it checks
// ownership against the connection it is handed, so only the function that
// serves a message with the connection it arrived on may call it.
//
// handleNow serves a message as it arrives; finishBody serves one whose body
// was on a stream, once read, with the same connection the message arrived on
// (docs/superpowers/specs/2026-12-04-runner-control-bodies-streamed-design.md
// B7). Both are reached only from RunnerHandler.Handle.
var RunnerServeCallers = []string{"runner_bodies.go:handleNow", "runner_bodies.go:finishBody"}
