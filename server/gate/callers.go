package gate

// The server functions allowed to make the gate values that grant authority,
// as "file.go:Function" of the package server source they sit in. The
// server's guard tests (server/gate_guard_test.go) fail on a call from any
// other function, and on an entry that no longer calls. There is no reason
// column: what makes the list a control is that changing it is a change to
// this directory, which is shown when it lands.

// IdentityCallers may call OperatorIdentity / TaskIdentity: the handshake
// functions that record who a connection authenticated as.
var IdentityCallers = []string{
	"task_handler.go:RecordClientIdentity",
	"task_handler.go:RecordCredentialIdentity",
}

// ResolveCallers may call Resolve: the server paths that need a connection's
// principal outside a request (a request's principal comes from the Router).
var ResolveCallers = []string{
	// The board's per-connection liveness, reached from every agent verb with
	// the connection alone.
	"agent_taskcontrol.go:boardState",
	// pubsub: the notifications JOIN, and the per-publish filters of the
	// conns / forwards / execs status topics (closures in New).
	"pubsub_authz.go:seesEverything",
	"server.go:New",
	"task_event_audience.go:taskEventAudience",
	// Closing a credential's connections that hold nothing any more.
	"server.go:dropStaleCredentialConns",
}
