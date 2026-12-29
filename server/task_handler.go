package server

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"path"
	"slices"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/hostlog"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// TaskHandler decodes inbound TaskControlRequest payloads from the CLI
// and replies with a TaskControlResponse. It also triggers the scheduler
// via OnChange after mutating operations (a background open, Cancel, ...).
type TaskHandler struct {
	// RunnerKeys is the enrollment store: the runner key verbs act on it, and
	// the list handler reads a runner's key label from it.
	RunnerKeys *RunnerKeyStore
	// Actions is the server-defined action store: the action verbs act on it,
	// and an exec naming an action resolves through it.
	Actions *ActionStore
	// RunnerDials / Dials: the dial records and the loops dialing them;
	// DialLegs says whether this server can dial a transport at all.
	RunnerDials *RunnerDialStore
	Dials       *dialManager
	DialLegs    func(transport string) bool
	// KickWait is how long runner kick waits for the runner to end its
	// connection before closing it (0 → 10 s).
	KickWait time.Duration
	// RootsEditWait is how long a change of a runner's roots file waits for
	// the runner's answer (0 → 10 s); rootsEdits is the ones waiting.
	RootsEditWait time.Duration
	rootsEdits    rootsEditPending
	// KickConn ends one connection from the server side (a wire close, then
	// the local close), so the peer notices at once instead of at its GC.
	// runner unenroll --force uses it on the runners of the removed key.
	KickConn func(cid objproto.ConnectionID)
	// UpdateReturnWindow is how long runner update watches for its target to
	// come back; 0 = defaultUpdateReturnWindow.
	UpdateReturnWindow time.Duration
	// updates is runner update's per-key lock and return watch.
	updates  updateWatch
	Tasks    *TaskStore
	Registry *Registry
	// OnRunnerUpdated, when non-nil, is told a runner's row changed (runner
	// drain), as RunnerHandler.OnRunnerUpdated is.
	OnRunnerUpdated func(RunnerEntry)

	OnChange func() // called after mutations that can free or queue work (Cancel, a background open, a run's end, ...)
	// ServerHostStats is the server's reading of its own machine, listed with
	// the runners; nil (test wiring) lists none.
	ServerHostStats *ServerHostStats

	// OnSessionActivity fires when a live detachable session's PTY output
	// crosses the busy/idle edge (SessionHooks.OnActivity, forwarded per
	// mux). Server.New wires this to a task_activity event publish; nil-safe
	// for tests that construct TaskHandler directly.
	OnSessionActivity func(taskID string, busy bool, lastOutputUnixNano int64)

	// OnTaskProgress fires after a successful progress_set, before the
	// response is sent. Server.New wires it to a task_progress event publish;
	// nil-safe for tests that construct TaskHandler directly.
	OnTaskProgress func(taskHex string)
	// OnTaskLifecycle fires after an accepted (not stale) lifecycle_set,
	// before the response is sent.
	OnTaskLifecycle func(taskHex string)
	// OnTurnEnded fires after an accepted lifecycle_set of idle or error.
	OnTurnEnded func(taskHex string)

	// Sched is the schedule verbs' reach into the server (pillar S, S-D12..S-D20);
	// nil on a handler built without a Server, whose schedule verbs answer
	// internal_error.
	Sched *ScheduleOps

	// Issues is the issue verbs' reach into the server (the issue tracker);
	// nil on a handler built without a Server.
	Issues *IssueOps

	// CapsRequests records what tasks ask for and are refused
	// (caps_request_record.go); nil records nothing.
	CapsRequests *CapsRequestStore

	// Workspaces is the server-kept workspace copies (workspace_handler.go);
	// nil on a handler built without a Server, whose workspace verbs answer
	// internal_error.
	Workspaces *WorkspaceStore

	// runWatchSet holds the background run watchers (run_watch.go).
	runWatchOnce sync.Once
	runWatchSet  *runWatchers
	// runModeMu serializes a run-mode switch's store write with its watcher
	// arm/disarm, and re-adoption's arm with any switch (session_mode.go).
	runModeMu sync.Mutex

	// OnSessionObservers fires when a session's observer set changes (a viewer
	// or cowriter attached or left). Those attaches move no task status by
	// design, so this is the only signal an event-driven client gets that the
	// counts changed.
	OnSessionObservers func(taskID string)

	// SetupDataPlane, when non-nil, mints and installs the packet-forwarding
	// route for one request and answers with the slot id the client should
	// dial. A nil hook, an incompatible transport pair, or an error all fall
	// back to the splice path -- both routes coexist and this is where the
	// choice is made. Server.New wires it to Server.setupDataPlane.
	// requester is the requesting connection's principal (hex; "" for the
	// operator): the grant is remembered under it as well as under its
	// target, so the requester's end withdraws it (RevokeDataPlaneForTask).
	SetupDataPlane func(ctx context.Context, clientCID objproto.ConnectionID, entry *RunnerEntry, grant protocol.DataPlaneGrant, direct bool, requester string) (uint16, error)

	// NotifyHook is the configured external command for the egress leg of
	// notify (empty = egress disabled). See server/notify_hook.go.
	NotifyHook string

	// HostLog reads the server's own process log for `server log` (pillar C).
	// Nil answers HostLogStatus_Unavailable.
	HostLog *hostlog.Reader

	// OnNotify runs the live leg for a notify (ring append + topic publish)
	// and returns the event as recorded, its identity (server_epoch, seq)
	// stamped, for the hook to carry too. nil-safe: tests may leave it nil to
	// exercise egress in isolation. source is the hex id of the task the
	// notification is from, "" for one from no task (the operator's): the
	// sender of a notify, the watched task of an await-idle / await-progress
	// fire, whose event does not name it. It decides whose notify_view scope
	// the event is in.
	OnNotify func(source string, ev protocol.NotifyEvent) protocol.NotifyEvent

	// OnForwardEvent / OnExecEvent publish to forwards.status / execs.status.
	// Hooks rather than a pubsub reference, matching every other publication
	// out of this handler: the handler raises, the server decides who may see
	// it.
	OnForwardEvent func(kind protocol.StatusEventKind, pf *portForward)
	OnExecEvent    func(kind protocol.StatusEventKind, e *execRun)

	// portForwardsOnce guards the lazy init of portForwards so concurrent
	// callers racing on the first use cannot create two separate registries or
	// observe a torn pointer write.
	portForwardsOnce sync.Once
	// portForwards tracks active port-forward registrations, both -L and -R
	// (forwardId → registration). Lazily initialised via pforwards() (guarded by
	// portForwardsOnce) so struct-literal construction in tests need not set it.
	portForwards *portForwardRegistry

	// execRunsOnce / execRuns are the same lazy pair for out-of-band execs
	// (execId → registration). Separate from portForwards because they answer
	// different questions and are listed and killed by different verbs.
	execRunsOnce sync.Once
	execRuns     *execRegistry
	// idleWatchersOnce / idleWatcherReg are the same lazy pair for armed
	// await-idle watchers; see idleWatchers().
	idleWatchersOnce sync.Once
	idleWatcherReg   *idleWatcherRegistry

	// PruneFn handles a CLI-driven prune request. If nil, prune requests reply
	// with all-zero counts. Server.New wires this to a closure that dispatches
	// to TaskStore.PruneTerminal (time mode) or TaskStore.PruneByIDs (id mode).
	PruneFn func(allowed map[string]bool, req *protocol.PruneTasksRequest) (removed, skippedActive, skippedMissing int)

	// RestoreFn puts back records a prune forgot, rebuilt from the WAL. It
	// takes no scope set: the handler gates on operator identity, so there is
	// no narrower caller to confine.
	// only, when set, is the user whose records it may put back; another's
	// count as not in the WAL.
	RestoreFn func(ids []string, only *protocol.TaskID) (restored, alreadyPresent, notInWAL []string)

	// RestorableFn lists what a restore could put back. Separate from
	// RestoreFn because listing must change nothing.
	// The second return says WHY a listing is empty. Zero candidates is a
	// measurement -- no prune is standing -- and it used to look identical to
	// three failures that measure nothing: no --data-dir, an absent
	// events.log (ReadWAL reports ErrNotExist as an empty list, not an
	// error), and a WAL that would not parse. All four printed "nothing to
	// put back", and the only record of the last two was a line in the
	// server's own log, which the operator asking the question cannot see.
	RestorableFn func() ([]Restorable, protocol.RestoreWALStatus)

	// RestoreEventsFn returns the WAL, for the scope walk: a pruned task's
	// creator edge survives only in its task_created record, and without it
	// every forgotten task falls outside every subtree.
	RestoreEventsFn func() []WALEvent

	// Board is the agentboard instance for ticket lifecycle management.
	// When nil, ticket registration is skipped (safe for tests that do not wire a Board).
	Board *agentboard.Board

	// Sessions is the registry for active detachable SessionMux instances.
	// Required for the Detachable=1 branch of handleOpenInteractive.
	// When nil, Detachable=1 requests fall through to an InternalError response.
	Sessions *SessionRegistry

	// Ctx is the server's root context, used as the parent for SessionMux
	// instances (which must outlive any single request).
	// When nil, context.Background() is used (safe for tests that don't need
	// cancellation propagation).
	Ctx context.Context

	// ConnListFn is wired by Server.New to s.ConnList. It is called from the
	// list_conns TaskControl handler. When nil, list_conns responds with
	// StreamId=0 (error; safe for tests that don't exercise the conn-list path).
	ConnListFn func(v connView) []protocol.ConnInfo

	// TrsfStateFn reads this server's own connections; RunnerTrsfStateFn asks a
	// named runner for its. Both nil on a server built without a listener,
	// which answers unavailable rather than pretending.
	//
	// Both report WHEN they sampled, by the clock of the host that did: every
	// counter on a row is read as a rate, and timing the interval at the caller
	// instead divides one host's delta by another's elapsed.
	TrsfStateFn       func(v connView) ([]protocol.TrsfConnState, int64)
	RunnerTrsfStateFn func(ctx context.Context, runner protocol.ConnID) ([]protocol.TrsfConnState, int64, error)

	// ClientTrsfStateFn asks a named CLIENT for its own. The only place this
	// server makes a request of a client rather than answering one, and it
	// exists because nothing else can see that state: the client running a port
	// forward is neither this server nor a runner.
	ClientTrsfStateFn func(ctx context.Context, v connView, client protocol.ConnID) ([]protocol.TrsfConnState, int64, error)

	// ForwardEndpointDropsFn asks both ends of each udp row what THEY dropped
	// and writes the answers onto the rows. Called only for a listing that
	// asked, because it is a round trip per endpoint. Nil on a server built
	// without a listener, which then reports the relay's numbers alone --
	// absent endpoint keys, which is the honest statement.
	ForwardEndpointDropsFn func(ctx context.Context, rows []protocol.PortForwardInfo)

	// RingBufferSize is the capacity of the RingBuffer allocated for each
	// detachable session. When zero, defaults to 1 MiB (1 << 20 bytes).
	RingBufferSize int

	// Records keeps PTY records; nil = none (no data dir). RecordDefault is
	// whether an open that says nothing is recorded (--record, A-D22).
	Records       *RecordStore
	RecordDefault bool

	// ServerRevision / ServerDirty are this server binary's build, answered to
	// whoami. Fields rather than a buildinfo.Read() inside the handler: the
	// value cannot change while the process lives, so reading it per request
	// would be work for nothing — and a handler that reaches for process
	// globals mid-request cannot be tested for having copied them, which is
	// exactly what TestWhoamiResponseMapsEveryField exists to check.
	// Server.New wires both; a test can set them.
	ServerRevision string
	ServerDirty    bool
	// ServerOrder is that build's place in the history
	// (protocol.OrderFromStamp); stamped 0 when the binary carries none,
	// which whoami and the listing send as it is and a client shows as
	// unknown.
	ServerOrder protocol.BuildOrder
	// ServerMaint is the server's own maintenance operations
	// (<data-dir>/maintenance.json); nil without a data dir.
	ServerMaint *serverMaint

	// Endpoint is the server's objproto Endpoint, used by the DialRunner
	// handler to initiate outbound ECDH handshakes. Required only when
	// handling TaskControlKind_DialRunner; safe to leave nil in tests that
	// don't exercise that path.
	Endpoint objproto.Endpoint

	// OnDialed is called by the DialRunner handler on a successful dial with
	// the server root context, the newly-active objproto.Connection, and optional
	// via-registration metadata (non-nil only for Phase C HandleWithVia calls).
	// Server.New wires this to: func(ctx, conn, viaInfo) { stash viaInfo; go s.handleConnection(ctx, conn) }
	// Safe to leave nil in tests.
	OnDialed func(ctx context.Context, conn objproto.Connection, origin *DialOrigin)

	// ResolveVia resolves a via-relay proxy runner by IDENTITY.
	// Server.Run wires this to Registry.GetByConnectionID. Tests that exercise
	// the via-relay branch (TaskControlKind_DialRunner with non-empty Via)
	// wire a stub directly.
	ResolveVia func(via protocol.RunnerID) (*RunnerEntry, bool)

	// ViaSendEstablishRelay sends an EstablishRelayRequest to the resolved
	// proxy_runner and blocks for the EstablishRelayResponse. Server.Run wires
	// this to Server.sendEstablishRelayRequest, which uses a per-conn response
	// channel registered before send.
	ViaSendEstablishRelay func(ctx context.Context, entry *RunnerEntry, req protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error)

	// OnAgentHello validates+establishes an agent principal for a role=agent
	// handshake. Implemented by Server (Validate + Board.Attach). nil => identity
	// not established (minimal test wiring); RecordAgentIdentity then accepts.
	OnAgentHello func(conn ConnHandle, info *protocol.AgentInfo) protocol.ClientHelloStatus

	// OnCredentialHello attaches the board identity of a credential
	// connection RecordCredentialIdentity accepted (credential-tasks D10).
	// Implemented by Server (establishCredentialBoard). nil => no board
	// identity (minimal test wiring).
	OnCredentialHello func(conn ConnHandle, tid protocol.TaskID)

	// BoardConnState resolves the agentboard ConnState for a connection id, or
	// nil when that connection never completed an agent handshake. It never
	// creates anything: the gate's board facts ask it by id. Wired by
	// Server.New; nil in tests that do not exercise an agent verb.
	//
	// It exists because the agent_* kinds need the caller's BOARD identity —
	// which subscriptions are its own, which messages it authored — and that
	// lives on the Server, in the per-connID agentConns map, while this
	// handler holds no *Server by design. Every other cross-boundary need on
	// this struct is a function field (OnAgentHello immediately above,
	// ConnListFn, DropConnsForPrincipal); this follows them rather than
	// introducing a back-reference.
	//
	// Read it through boardState, never directly: a nil hook and a
	// non-agent connection are the same answer to a handler, and one place
	// deciding that is why no verb has to.
	BoardConnState func(cid objproto.ConnectionID) *agentboard.ConnState

	// DataPlaneGrantRunner is the runner connection a data-plane grant was
	// issued on, and AwaitsAnswer whether an answer of kind to requestID is
	// awaited from cid (the server's pending tables). The gate's runner facts
	// read them; nil (test wiring) knows of no grant and awaits nothing.
	DataPlaneGrantRunner func(grant [16]byte) (objproto.ConnectionID, bool)
	AwaitsAnswer         func(cid objproto.ConnectionID, kind gate.AnswerKind, requestID uint32) bool

	// DropConnsForPrincipal, when non-nil, closes every live connection whose
	// principal is the given task, and returns how many it closed. Wired by
	// Server to reach activeConns. set_caps calls it when a re-grant removes
	// authority, so attaches, file transfers and port forwards opened under
	// the old grant do not outlive it. nil in tests that do not need it.
	DropConnsForPrincipal func(taskIDHex string) int

	// DropStaleCredentialConns, when non-nil, closes the live connections of
	// the credential taskIDHex that hold nothing any more (principalRecord):
	// its key was replaced, or the credential ended. A connection that proved
	// the current key of a live credential stays. Wired by Server. Returns how
	// many it closed.
	DropStaleCredentialConns func(taskIDHex string) int

	// RevokeDataPlaneForTask, when non-nil, withdraws every data-plane grant
	// issued for a task — into its worktree, or requested by it as a
	// principal — and stops forwarding their packets. Closing the task's
	// outward connections does not reach those: their bytes cross a connection
	// whose far end is the RUNNER, so this process is not on it as an
	// application and has nothing to close. Returns how many it withdrew.
	RevokeDataPlaneForTask func(taskIDHex string) int

	// OnConnIdentified, when non-nil, is called after a client connection's
	// identity is successfully recorded (the handshake accepted). It fires with
	// the connection ID string so the server can emit a conn_identified event.
	// Called outside the callersMu lock. Safe to leave nil in tests.
	OnConnIdentified func(cid objproto.ConnectionID)

	// callers maps connection ID → who its handshake said it is and the
	// program at its other end, for attribution (a task's origin, a history
	// entry) and for the conn rows. The program is the peer's own word; no
	// check reads it. Entries are added by the handshake and never explicitly
	// removed; for individual-dogfood scale the leak is acceptable. A
	// connection with none reads as the zero Caller.
	callersMu sync.Mutex
	callers   map[objproto.ConnectionID]protocol.Caller
	// identities maps connection ID → who the handshake authenticated it as
	// (recordIdentity), with the generation of the connection that recorded
	// it. Every check resolves the caller through it; a connection with no
	// entry holds nothing. Same lifetime as callers.
	identities map[objproto.ConnectionID]identityEntry
	// connGens is each connection id's current generation: a reconnecting
	// client comes back on the same id, and the generation tells its old
	// connection's teardown apart from the new connection (ConnectionStarted).
	connGens map[objproto.ConnectionID]uint64
	// nextConnGen is the last generation ConnectionStarted gave out.
	nextConnGen uint64

	// credentialMu serialises the transitions of a credential's identity, so
	// the board state a connection attaches to always belongs to the key it
	// proved:
	//   - acceptance: RecordCredentialIdentity's liveness+key re-check and
	//     its board attach (OnCredentialHello);
	//   - re-key: rekeyLocked's store re-key and board revoke;
	//   - end: the board revoke in the credential branch of
	//     TaskStore.OnCancel.
	// Without it a new-key connection accepted between a re-key's store write
	// and its board revoke attached to the OLD holder's state (inheriting its
	// contacts) and was then orphaned by the revoke.
	//
	// Rule: no blocking I/O under this lock — nothing that writes to the
	// network or waits on a peer. A task-event publication waits on every
	// tasks.status subscriber's stream flow control, and a wire close on the
	// connection's transport; under this lock one slow peer would stall every
	// credential handshake, re-key and end, and a peer whose stream ACKs are
	// read by a goroutine waiting here would never drain. Those run after the
	// unlock (RekeyCredentialDeferred's publish, DropStaleCredentialConns).
	// The WAL write inside the store's re-key is a local file append.
	//
	// One mutex for the server, not one per credential: these transitions are
	// rare (a credential handshake, a re-key, a credential's end), each holds
	// it only for in-memory map, store and board operations, and a per-id map
	// would need its own lifetime.
	//
	// Lock order: credentialMu first. It is never taken while holding another
	// lock (OnCancel runs after TaskStore releases mu; the gate dispatch holds
	// none; RecordCredentialIdentity releases callersMu before taking
	// it), and under it the code takes, one at a time and each released
	// before the next, TaskStore.mu, Server.agentConnsMu (the board attach,
	// establishCredentialBoard) and the board's locks. None of those paths
	// takes credentialMu.
	credentialMu sync.Mutex
	// router authorizes every request (routes.go); built on first use.
	router routerState

	// afterCredentialRekeyStore is a test seam: when set, rekeyLocked calls
	// it under credentialMu between the store's re-key and the board revoke.
	afterCredentialRekeyStore func()
}

// lookupCaller returns the Caller recorded for connID, the zero Caller for an
// unknown connection.
func (h *TaskHandler) lookupCaller(connID objproto.ConnectionID) protocol.Caller {
	h.callersMu.Lock()
	defer h.callersMu.Unlock()
	return h.callers[connID]
}

// lookupPrincipal returns the task connID acts as: an agent's or a
// credential's. Zero for the operator and for a connection with no identity.
// Attribution only.
func (h *TaskHandler) lookupPrincipal(connID objproto.ConnectionID) protocol.TaskID {
	return h.identityOf(connID).Task()
}

// denyTaskControl rejects a capability-gated request with a typed
// PermissionDenied response carrying the requested kind and the missing cap,
// and records the refusal (recordDenial). required is a Report or a later
// requirement's bit, never a clause, so the recorded bit is
// authority.LeastOfReport's.
func (h *TaskHandler) denyTaskControl(conn ConnHandle, reqKind protocol.TaskControlKind, requestID uint32, required protocol.Capability) {
	slog.Warn("capability denied", "kind", reqKind, "required_cap", required)
	recorded := h.recordDenial(conn.ConnectionID(), h.identityOf(conn.ConnectionID()), reqKind, authority.LeastOfReport(required))
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_PermissionDenied, RequestId: requestID}
	resp.SetPermissionDenied(protocol.PermissionDeniedResponse{RequestedKind: reqKind, RequiredCap: required, RecordedCap: recorded})
	out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	conn.SendMessage(out) //nolint:errcheck
}

// requestHeaderOf names the kind and request id of a TaskControlRequest whose
// body may not decode, through TaskControlRequestHeader alone. ("?", 0) when
// even the header is incomplete.
func requestHeaderOf(payload []byte) (string, uint32) {
	var h protocol.TaskControlRequestHeader
	if len(payload) < protocol.TaskControlRequestHeaderSize ||
		h.DecodeExact(payload[:protocol.TaskControlRequestHeaderSize]) != nil {
		return "?", 0
	}
	return h.Kind.String(), h.RequestId
}

// Handle decodes a TaskControlRequest payload (bytes after the wire-kind byte)
// and hands it to the gate, which authorizes it and runs its kind's route
// (routes.go). Decode failures are logged and dropped (no panic).
func (h *TaskHandler) Handle(conn ConnHandle, payload []byte) {
	var req protocol.TaskControlRequest
	if err := req.DecodeExact(payload); err != nil {
		// An undecodable request gets no response at all, so a version-skewed
		// client sees a hang rather than an error. Its header decodes on its
		// own, so name kind and request_id here: one server log line identifies
		// the skewed peer instead of leaving the hang to be diagnosed from the
		// other end.
		kind, reqID := requestHeaderOf(payload)
		slog.Error("TaskHandler: failed to decode TaskControlRequest",
			"error", err, "kind", kind, "request_id", reqID, "payload_len", len(payload))
		return
	}
	h.gateRouter().Serve(conn, h.identityOf(conn.ConnectionID()), &req)
}

// serveList serves List.
func (h *TaskHandler) serveList(c *call) {
	req := c.Req()
	conn := c.Conn()
	var q protocol.ListQuery
	if l := req.List(); l != nil {
		q = *l
	}
	h.handleList(conn, req.Header.RequestId, c.Principal, q)
}

// serveListConns serves ListConns.
func (h *TaskHandler) serveListConns(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleListConns(conn, req.Header.RequestId, c.Principal)
}

// serveCancel ends the task the gate admitted: the cancel bit, and the task
// in cancel's scope (no_such_task otherwise).
func (h *TaskHandler) serveCancel(c *call) {
	conn := c.Conn()
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_Cancel, RequestId: c.Req().Header.RequestId}
	if h.Tasks.IsUser(c.Target()) && !c.IsOperator() {
		// Only the operator disables a user (users U4), itself included.
		resp.SetCancel(protocol.CancelStatus{Status: protocol.CancelResult_NoSuchTask})
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
		return
	}
	h.Tasks.Cancel(c.Target(), protocol.EndReason_Cancelled, h.lookupPrincipal(conn.ConnectionID()))
	resp.SetCancel(protocol.CancelStatus{Status: protocol.CancelResult_Ok})
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	if h.OnChange != nil {
		h.OnChange()
	}
}

// servePruneTasks serves PruneTasks.
func (h *TaskHandler) servePruneTasks(c *call) {
	req := c.Req()
	conn := c.Conn()
	pr := req.Prune()
	if pr == nil {
		slog.Error("TaskHandler: Prune variant is nil")
		return
	}
	var removed, skippedActive, skippedMissing uint32
	if h.PruneFn != nil {
		// nil allowed = unrestricted (operator, or a global base).
		var allowed map[string]bool
		if all, set := c.ActionSet(requiredCentral(protocol.TaskControlKind_PruneTasks)); !all {
			allowed = set
		}
		r, sa, sm := h.PruneFn(allowed, pr)
		removed = uint32(r)
		skippedActive = uint32(sa)
		skippedMissing = uint32(sm)
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_PruneTasks, RequestId: req.Header.RequestId}
	resp.SetPrune(protocol.PruneTasksResponse{
		Removed:        removed,
		SkippedActive:  skippedActive,
		SkippedMissing: skippedMissing,
	})

	out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	conn.SendMessage(out) //nolint:errcheck
}

// serveOpenInteractive serves OpenInteractive.
func (h *TaskHandler) serveOpenInteractive(c *call) {
	req := c.Req()
	conn := c.Conn()
	cid := conn.ConnectionID()
	oi := req.OpenInteractive()
	if oi == nil {
		slog.Error("TaskHandler: OpenInteractive variant is nil")
		return
	}
	// A refused open's prompt body is cancelled, not left buffered until
	// the connection ends (the central gate does the same, discardPayloadStreams).
	deny := func(want protocol.Capability) {
		// Off the receive loop: the stream's frames arrive on the loop
		// this runs on, as the central gate's discard knows.
		discardPayloadStreams(conn, req)
		h.denyTaskControl(conn, req.Header.Kind, req.Header.RequestId, want)
	}
	// The gate checked the request-dependent bit (authority.ResumeCap): spawn
	// for a fresh task, resume / resume_exact for a resume. The rest are
	// checked here, in this order (the route defers them).
	//
	// S-D15: a foreground resume of a task bound to a schedule unbinds it,
	// which needs the schedule bit as well as the resume bit.
	// Only for a caller that reaches the task through the resume gate
	// (handleOpenInteractive answers resume_not_found otherwise): the bit's
	// absence must not say whether an unreachable task is bound.
	if !isZeroTaskID(oi.ResumeTaskId) {
		if target, ok := c.RequireResumeTarget(oi.ResumeExact(), hex.EncodeToString(oi.ResumeTaskId.Id[:])); ok &&
			h.openUnbinds(oi, target) && !c.Has(authority.UnbindCap) {
			deny(authority.UnbindCap)
			return
		}
	}
	// An attached open hands the opener the control seat, so it needs what
	// an attach --control needs. Detached opens attach nobody.
	if want := authority.AttachModeCap(protocol.AttachMode_Control); !oi.Detached() && !c.HasAny(want) {
		deny(want)
		return
	}
	origin := h.lookupCaller(cid)
	// The bits the open is computed with are the ones held now, at dispatch:
	// the prompt and grant conditions may arrive later, on streams.
	held := c.Held()
	requestID := req.Header.RequestId
	send := func(r protocol.OpenInteractiveResponse) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_OpenInteractive, RequestId: requestID}
		resp.SetOpenInteractive(r)
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	open := func(oi *protocol.OpenInteractiveRequest, prompt string, conds protocol.GrantConditions) {
		oresp, body := h.handleOpenInteractiveWith(c.Principal, held, conn, oi, origin, prompt, conds)
		if body != nil {
			respondWithBody(conn, "open candidates", body, func(streamID uint64) {
				oresp.SetCandidatesStreamId(streamID)
				send(oresp)
			})
		} else {
			send(oresp)
		}
	}
	condStream := openGrantConditionsStream(oi)
	if !oi.PromptPresent() && condStream == 0 {
		open(oi, "", protocol.GrantConditions{})
		return
	}
	// Off the receive loop: the prompt and the grant conditions arrive on
	// streams the client writes AFTER this request (A-D17, grant
	// conditions C6), and those streams' frames are delivered by the very
	// loop this handler runs on — exec_run's shape. The request is the
	// decoded frame; a re-decoded copy owns its bytes.
	var oiCopy protocol.OpenInteractiveRequest
	if err := oiCopy.DecodeExact(oi.MustAppend(nil)); err != nil {
		for _, id := range payloadStreamsOf(req) {
			discardPayloadStream(conn, id)
		}
		send(protocol.OpenInteractiveResponse{Status: protocol.OpenInteractiveStatus_InternalError})
		return
	}
	go func() {
		var prompt string
		if oiCopy.PromptPresent() {
			var streamID uint64
			if id := oiCopy.PromptStreamId(); id != nil {
				streamID = *id
			}
			var st protocol.OpenInteractiveStatus
			var msg string
			if prompt, st, msg = readOpenPrompt(conn, streamID); st != protocol.OpenInteractiveStatus_Ok {
				if condStream != 0 {
					discardPayloadStream(conn, condStream)
				}
				r := protocol.OpenInteractiveResponse{Status: st}
				r.SetErrorMsg([]byte(msg))
				send(r)
				return
			}
		}
		conds, err := readGrantConditions(conn, condStream)
		if err != nil {
			r := protocol.OpenInteractiveResponse{Status: protocol.OpenInteractiveStatus_BadGrantConditions}
			r.SetErrorMsg([]byte(err.Error()))
			send(r)
			return
		}
		open(&oiCopy, prompt, conds)
	}()
}

// serveOpenFileTransfer: the gate admitted the direction's bit and the task in
// that bit's scope.
func (h *TaskHandler) serveOpenFileTransfer(c *call) {
	req, conn := c.Req(), c.Conn()
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_OpenFileTransfer, RequestId: req.Header.RequestId}
	r := h.handleOpenFileTransfer(conn, c.TargetPermit(), req.OpenFileTransfer())
	h.withholdAsked(c.Principal.RunnerView(), &r.AnsweredBy)
	resp.SetOpenFileTransfer(r)
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

// serveListFiles: the gate admitted either file bit and the task in the scope
// of the one held (file_read first), since the two may carry different
// overrides.
func (h *TaskHandler) serveListFiles(c *call) {
	req, conn := c.Req(), c.Conn()
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ListFiles, RequestId: req.Header.RequestId}
	r := h.handleListFiles(conn, c.TargetPermit(), req.ListFiles())
	h.withholdAsked(c.Principal.RunnerView(), &r.AnsweredBy)
	resp.SetListFiles(r)
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

// serveGitQuery: the gate admitted file_read and the task in its scope.
func (h *TaskHandler) serveGitQuery(c *call) {
	req, conn := c.Req(), c.Conn()
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_GitQuery, RequestId: req.Header.RequestId}
	r := h.handleGitQuery(conn, c.TargetPermit(), req.GitQuery())
	h.withholdAsked(c.Principal.RunnerView(), &r.AnsweredBy)
	resp.SetGitQuery(r)
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

// serveOpenExecRun serves OpenExecRun.
func (h *TaskHandler) serveOpenExecRun(c *call) {
	req := c.Req()
	conn := c.Conn()
	// The gate admitted the bit of the exec's place (exec_run, or exec_host
	// for host) and the task in its scope with the bit's grant condition left
	// unapplied: the object (an action, or a raw argv) is only known once the
	// body is read, and execGate decides it (C7).
	er := req.OpenExecRun()
	if er == nil {
		slog.Error("TaskHandler: OpenExecRun variant is nil")
		return
	}
	// Off the receive loop: the command arrives on a stream the client
	// writes AFTER this request (ExecRunRequest.payload_stream_id), and
	// that stream's frames are delivered by the very loop this handler runs
	// on, so reading it here would wait out its own timeout. board_send's
	// shape. Copied first: the request is the decoded frame, and the
	// envelope has only fixed-size fields, so a value copy is the whole of it.
	envCopy := *er
	requestID := req.Header.RequestId
	go func() {
		eresp := h.handleOpenExecRun(conn, c.Principal, c.TargetPermit(), &envCopy)
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_OpenExecRun, RequestId: requestID}
		resp.SetOpenExecRun(eresp)
		out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
		conn.SendMessage(out) //nolint:errcheck
	}()
}

// serveExecRunList serves ExecRunList.
func (h *TaskHandler) serveExecRunList(c *call) {
	req := c.Req()
	conn := c.Conn()
	// No capability: the listing is bounded by task VISIBILITY inside the
	// handler, like list_port_forwards.
	el := req.ExecRunList()
	if el == nil {
		slog.Error("TaskHandler: ExecRunList variant is nil")
		return
	}
	h.handleExecRunList(conn, req.Header.RequestId, c.Principal, el.TaskFilter)
}

// serveExecRunKill serves ExecRunKill.
func (h *TaskHandler) serveExecRunKill(c *call) {
	req := c.Req()
	conn := c.Conn()
	// Gated inline: the target task is only known after the registry
	// lookup, exactly as kill_port_forward's direction is.
	ek := req.ExecRunKill()
	if ek == nil {
		slog.Error("TaskHandler: ExecRunKill variant is nil")
		return
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ExecRunKill, RequestId: req.Header.RequestId}
	resp.SetExecRunKill(h.handleExecRunKill(c.Principal, ek))
	out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	conn.SendMessage(out) //nolint:errcheck
}

// serveAwaitList serves AwaitList.
func (h *TaskHandler) serveAwaitList(c *call) {
	req := c.Req()
	conn := c.Conn()
	// No capability: bounded inside the handler by idleWatcherVisibleTo.
	al := req.AwaitList()
	if al == nil {
		slog.Error("TaskHandler: AwaitIdleList variant is nil")
		return
	}
	h.handleAwaitIdleList(conn, req.Header.RequestId, c.Principal, al.TaskId)
}

// serveAwaitKill serves AwaitKill.
func (h *TaskHandler) serveAwaitKill(c *call) {
	req := c.Req()
	conn := c.Conn()
	// No capability, and gated inline for exec_run_kill's reason: the
	// target is only known after the registry lookup.
	ak := req.AwaitKill()
	if ak == nil {
		slog.Error("TaskHandler: AwaitIdleKill variant is nil")
		return
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_AwaitKill, RequestId: req.Header.RequestId}
	resp.SetAwaitKill(h.handleAwaitIdleKill(c.Principal, ak))
	out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	conn.SendMessage(out) //nolint:errcheck
}

// serveOpenPortForward serves OpenPortForward.
func (h *TaskHandler) serveOpenPortForward(c *call) {
	req := c.Req()
	conn := c.Conn()
	pf := req.OpenPortForward()
	if pf == nil {
		slog.Error("TaskHandler: OpenPortForward variant is nil")
		return
	}
	// An open is always -L: RegisterPortForward carries -R and --ip. The gate
	// admitted the bit and the task with the bit's condition left out; the
	// host and port are checked here, on EVERY connection's open, not only at
	// registration: each open names its own remote_host and remote_port, so
	// a check at registration alone would let a conditioned holder register
	// an allowed destination and open any other through it (grant conditions
	// C14). The host checked is the text handleOpenPortForward hands the
	// runner.
	openNeed := authority.ForwardCap(protocol.PortForwardDirection_Local, pf.Host())
	presp := protocol.OpenPortForwardResponse{Status: protocol.OpenPortForwardStatus_OutsideCondition}
	if p, v := c.RequireObject(c.TargetPermit(), protocol.TaskControlKind_OpenPortForward, openNeed, gate.ForwardObject(string(pf.RemoteHost), pf.RemotePort)); v.Kind == gate.Allowed {
		presp = h.handleOpenPortForward(p, conn, pf)
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_OpenPortForward, RequestId: req.Header.RequestId}
	resp.SetOpenPortForward(presp)
	out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	conn.SendMessage(out) //nolint:errcheck
}

// serveRegisterPortForward serves RegisterPortForward.
func (h *TaskHandler) serveRegisterPortForward(c *call) {
	req := c.Req()
	conn := c.Conn()
	cid := conn.ConnectionID()
	rf := req.RegisterPortForward()
	if rf == nil {
		slog.Error("TaskHandler: RegisterPortForward variant is nil")
		return
	}
	// The gate admitted the direction's bit and the task with the bit's
	// condition left out; the registration's host and port are checked here
	// (C14).
	// RegisterPortForwardResponse shares OpenPortForwardStatus.
	need := authority.ForwardCap(rf.Direction, rf.Host())
	reqID := req.Header.RequestId
	send := func(rresp protocol.RegisterPortForwardResponse) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RegisterPortForward, RequestId: reqID}
		resp.SetRegisterPortForward(rresp)
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	rresp := protocol.RegisterPortForwardResponse{Status: protocol.OpenPortForwardStatus_OutsideCondition}
	if p, v := c.RequireObject(c.TargetPermit(), protocol.TaskControlKind_RegisterPortForward, need, gate.RegistrationObject(rf.Direction, string(rf.TargetHost), rf.TargetPort, string(rf.BindAddr), rf.BindPort)); v.Kind == gate.Allowed {
		// The request aliases the receive loop's buffer, which finish outlives.
		var own protocol.RegisterPortForwardRequest
		if err := own.DecodeExact(rf.MustAppend(nil)); err != nil {
			send(protocol.RegisterPortForwardResponse{Status: protocol.OpenPortForwardStatus_InternalError})
			return
		}
		var finish func() protocol.RegisterPortForwardResponse
		if rresp, finish = h.beginRegisterPortForward(p, conn, &own, cid); finish != nil {
			go func() { send(finish()) }()
			return
		}
	}
	send(rresp)
}

// serveListPortForwards serves ListPortForwards.
func (h *TaskHandler) serveListPortForwards(c *call) {
	req := c.Req()
	conn := c.Conn()
	lp := req.ListPortForwards()
	if lp == nil {
		slog.Error("TaskHandler: ListPortForwards variant is nil")
		return
	}
	h.handleListPortForwards(conn, req.Header.RequestId, c.Principal, lp.TaskId, lp.AskEndpoints == 1)
}

// serveKillPortForward serves KillPortForward.
func (h *TaskHandler) serveKillPortForward(c *call) {
	req := c.Req()
	conn := c.Conn()
	kr := req.KillPortForward()
	if kr == nil {
		slog.Error("TaskHandler: KillPortForward variant is nil")
		return
	}
	// The check (the bit and its scope, then the condition) is
	// RequireForward's, which never says Denied; the kill touches only the forward it admitted (B1).
	var killStatus protocol.KillPortForwardStatus
	switch p, v := c.RequireForward(kr.ForwardId); v.Kind {
	case gate.Allowed:
		killStatus = h.killPortForward(p, kr.ForwardId)
	case gate.OutsideCondition:
		killStatus = protocol.KillPortForwardStatus_OutsideCondition
	default:
		killStatus = protocol.KillPortForwardStatus_NoSuchForward
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_KillPortForward, RequestId: req.Header.RequestId}
	resp.SetKillPortForward(protocol.KillPortForwardResponse{Status: killStatus})
	out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	conn.SendMessage(out) //nolint:errcheck
}

// serveOpenForwardTap serves OpenForwardTap.
func (h *TaskHandler) serveOpenForwardTap(c *call) {
	req := c.Req()
	conn := c.Conn()
	tr := req.OpenForwardTap()
	if tr == nil {
		slog.Error("TaskHandler: OpenForwardTap variant is nil")
		return
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_OpenForwardTap, RequestId: req.Header.RequestId}
	resp.SetOpenForwardTap(h.handleOpenForwardTap(conn, tr, c.Principal))
	out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	conn.SendMessage(out) //nolint:errcheck
}

// serveOpenExecTap serves OpenExecTap.
func (h *TaskHandler) serveOpenExecTap(c *call) {
	req := c.Req()
	conn := c.Conn()
	tr := req.OpenExecTap()
	if tr == nil {
		slog.Error("TaskHandler: OpenExecTap variant is nil")
		return
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_OpenExecTap, RequestId: req.Header.RequestId}
	resp.SetOpenExecTap(h.handleOpenExecTap(conn, tr, c.Principal))
	out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	conn.SendMessage(out) //nolint:errcheck
}

// serveAttachSession: the gate admitted the mode's bit (any stronger mode's
// satisfies it) and the task in the MODE's own bit's scope.
func (h *TaskHandler) serveAttachSession(c *call) {
	req, conn := c.Req(), c.Conn()
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_AttachSession, RequestId: req.Header.RequestId}
	resp.SetAttach(h.handleAttachSession(conn, c.Principal, c.TargetPermit(), req.Attach()))
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

// serveNotify serves Notify. Off the receive loop: the title and text arrive
// on a stream the client writes AFTER this request, and that stream's frames
// are delivered by the very loop this runs on (board_send's shape). The
// request's scalars are copied first: the decoded request aliases a buffer
// the loop reuses.
func (h *TaskHandler) serveNotify(c *call) {
	req := c.Req()
	nr := req.Notify()
	if nr == nil {
		slog.Error("TaskHandler: Notify variant is nil")
		return
	}
	held := &protocol.TaskControlRequest{Header: req.Header}
	held.SetNotify(*nr)
	conn, p := c.Conn(), c.Principal
	go h.handleNotify(conn, p, held)
}

// serveBoardTopics serves BoardTopics.
func (h *TaskHandler) serveBoardTopics(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleBoardTopics(conn, req.Header.RequestId, gate.Observing(c.KindPermit()))
}

// serveBoardPurge serves BoardPurge.
func (h *TaskHandler) serveBoardPurge(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.BoardPurge(); r != nil {
		h.handleBoardPurge(conn, req.Header.RequestId, string(r.Topic), r.Seq)
	} else {
		slog.Error("board_purge variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveBoardRetract serves BoardRetract.
func (h *TaskHandler) serveBoardRetract(c *call) {
	req := c.Req()
	conn := c.Conn()
	cid := conn.ConnectionID()
	if r := req.BoardRetract(); r != nil {
		// The caller's principal is read from the CONNECTION, never from the
		// request: it is recorded on the withdrawn message as who withdrew
		// it, and a caller that could name itself could blame another task
		// for its own retract. An operator client has no principal task, so
		// this is the zero id — see BoardMessageRow.retracted_by_task.
		h.handleBoardRetract(conn, req.Header.RequestId, string(r.Topic), r.Seq, h.lookupPrincipal(cid))
	} else {
		slog.Error("board_retract variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveBoardContactsClear serves BoardContactsClear.
func (h *TaskHandler) serveBoardContactsClear(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.BoardContactsClear(); r != nil {
		h.handleBoardContactsClear(conn, req.Header.RequestId, c.Principal, r.Task, string(r.Topic))
	} else {
		slog.Error("board_contacts_clear variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveBoardSubscribers serves BoardSubscribers.
func (h *TaskHandler) serveBoardSubscribers(c *call) {
	req := c.Req()
	conn := c.Conn()
	var topic string
	if bs := req.BoardSubscribers(); bs != nil {
		topic = string(bs.Topic)
	}
	h.handleBoardSubscribers(conn, req.Header.RequestId, gate.Observing(c.KindPermit()), topic)
}

// serveBoardSend serves BoardSend.
func (h *TaskHandler) serveBoardSend(c *call) {
	req := c.Req()
	conn := c.Conn()
	cid := conn.ConnectionID()
	bs := req.BoardSend()
	if bs == nil {
		slog.Error("TaskHandler: BoardSend variant is nil")
		return
	}
	h.handleBoardSend(conn, req.Header.RequestId, c.KindPermit(), bs, h.lookupPrincipal(cid))
}

// serveBoardWake serves BoardWake.
func (h *TaskHandler) serveBoardWake(c *call) {
	req := c.Req()
	conn := c.Conn()
	bw := req.BoardWake()
	if bw == nil {
		slog.Error("TaskHandler: BoardWake variant is nil")
		return
	}
	h.handleBoardWake(conn, req.Header.RequestId, string(bw.Topic))
}

// serveBoardRetain serves BoardRetain.
func (h *TaskHandler) serveBoardRetain(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.BoardRetain(); r != nil {
		// The setter is the connection's principal, never a request field:
		// it is what board topics shows as by=, the operator's lead when a
		// retention needs undoing.
		h.handleBoardRetain(conn, req.Header.RequestId, r, c.Principal)
	} else {
		slog.Error("board_retain variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveBoardFlush serves BoardFlush.
func (h *TaskHandler) serveBoardFlush(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.BoardFlush(); r != nil {
		h.handleBoardFlush(conn, req.Header.RequestId, string(r.Topic), c.Principal)
	} else {
		slog.Error("board_flush variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveBoardArchive serves BoardArchive.
func (h *TaskHandler) serveBoardArchive(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.BoardArchive(); r != nil {
		// The creator is the connection's principal, never a request
		// field: board archives shows it as by=.
		h.handleBoardArchive(conn, req.Header.RequestId, string(r.Topic), c.Principal)
	} else {
		slog.Error("board_archive variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveBoardArchives serves BoardArchives.
func (h *TaskHandler) serveBoardArchives(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.BoardArchives(); r != nil {
		h.handleBoardArchives(conn, req.Header.RequestId, protocol.TaskControlKind_BoardArchives, gate.Observing(c.KindPermit()), string(r.Topic))
	} else {
		slog.Error("board_archives variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveBoardArchiveRead serves BoardArchiveRead.
func (h *TaskHandler) serveBoardArchiveRead(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.BoardArchiveRead(); r != nil {
		h.handleBoardArchiveRead(conn, req.Header.RequestId, gate.Observing(c.KindPermit()), string(r.Id), r.BeforeSeq, r.Limit)
	} else {
		slog.Error("board_archive_read variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveBoardArchivePurge serves BoardArchivePurge.
func (h *TaskHandler) serveBoardArchivePurge(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.BoardArchivePurge(); r != nil {
		h.handleBoardArchivePurge(conn, req.Header.RequestId, string(r.Id), r.Seq)
	} else {
		slog.Error("board_archive_purge variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveBoardMembership serves BoardMembership.
func (h *TaskHandler) serveBoardMembership(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.BoardMembership(); r != nil {
		h.handleBoardMembership(conn, req.Header.RequestId, c.Principal, r)
	} else {
		slog.Error("board_membership variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveBoardRead serves BoardRead.
func (h *TaskHandler) serveBoardRead(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.BoardRead(); r != nil {
		h.handleBoardRead(conn, req.Header.RequestId, gate.Observing(c.KindPermit()), string(r.Topic), r.BeforeSeq, r.Limit)
	} else {
		slog.Error("board_read variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveProgressSet serves ProgressSet.
func (h *TaskHandler) serveProgressSet(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleProgressSet(conn, c.Principal, req)
}

// serveLifecycleSet serves LifecycleSet.
func (h *TaskHandler) serveLifecycleSet(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleLifecycleSet(conn, c.Principal, req)
}

// serveProgressClear serves ProgressClear.
func (h *TaskHandler) serveProgressClear(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleProgressClear(conn, req)
}

// serveTrsfState serves TrsfState.
func (h *TaskHandler) serveTrsfState(c *call) {
	req := c.Req()
	conn := c.Conn()
	ts := req.TrsfState()
	if ts == nil {
		slog.Error("TaskHandler: TrsfState variant is nil")
		return
	}
	h.handleTrsfState(conn, req.Header.RequestId, c.Principal, ts)

	// The agentboard's agent face. None of these appears in authority.CentralCap: each
	// is keyed to the caller's own subscriptions or authorship, which is the
	// line drawn in TaskControlKind's own comment. board_topics and
	// board_purge, the two that ARE gated, are ordinary entries above.
}

// serveAgentSend serves AgentSend.
func (h *TaskHandler) serveAgentSend(c *call) {
	req := c.Req()
	conn := c.Conn()
	asend := req.AgentSend()
	if asend == nil {
		slog.Error("TaskHandler: AgentSend variant is nil")
		return
	}
	h.handleAgentSend(conn, req.Header.RequestId, c.Principal, asend)
}

// serveAgentSubscribe serves AgentSubscribe.
func (h *TaskHandler) serveAgentSubscribe(c *call) {
	req := c.Req()
	conn := c.Conn()
	as := req.AgentSubscribe()
	if as == nil {
		slog.Error("TaskHandler: AgentSubscribe variant is nil")
		return
	}
	h.handleAgentSubscribe(conn, req.Header.RequestId, string(as.Pattern), false)
}

// serveAgentUnsubscribe serves AgentUnsubscribe.
func (h *TaskHandler) serveAgentUnsubscribe(c *call) {
	req := c.Req()
	conn := c.Conn()
	au := req.AgentUnsubscribe()
	if au == nil {
		slog.Error("TaskHandler: AgentUnsubscribe variant is nil")
		return
	}
	h.handleAgentSubscribe(conn, req.Header.RequestId, string(au.Pattern), true)
}

// serveAgentListContacts serves AgentListContacts.
func (h *TaskHandler) serveAgentListContacts(c *call) {
	req := c.Req()
	conn := c.Conn()
	if req.AgentListContacts() == nil {
		slog.Error("TaskHandler: AgentListContacts variant is nil")
		return
	}
	h.handleAgentListContacts(conn, req.Header.RequestId)
}

// serveAgentListSubscriptions serves AgentListSubscriptions.
func (h *TaskHandler) serveAgentListSubscriptions(c *call) {
	req := c.Req()
	conn := c.Conn()
	if req.AgentListSubscriptions() == nil {
		slog.Error("TaskHandler: AgentListSubscriptions variant is nil")
		return
	}
	h.handleAgentListSubscriptions(conn, req.Header.RequestId)
}

// serveAgentWait serves AgentWait.
func (h *TaskHandler) serveAgentWait(c *call) {
	req := c.Req()
	conn := c.Conn()
	aw := req.AgentWait()
	if aw == nil {
		slog.Error("TaskHandler: AgentWait variant is nil")
		return
	}
	// On its own goroutine: this one blocks for the caller's whole timeout,
	// and the receive loop must stay free for every other request on the
	// connection.
	go h.handleAgentWait(conn, req.Header.RequestId, aw)
}

// serveAgentInbox serves AgentInbox.
func (h *TaskHandler) serveAgentInbox(c *call) {
	req := c.Req()
	conn := c.Conn()
	ai := req.AgentInbox()
	if ai == nil {
		slog.Error("TaskHandler: AgentInbox variant is nil")
		return
	}
	h.handleAgentInbox(conn, req.Header.RequestId, ai)
}

// serveAgentInboxAdvance serves AgentInboxAdvance.
func (h *TaskHandler) serveAgentInboxAdvance(c *call) {
	req := c.Req()
	conn := c.Conn()
	if req.AgentInboxAdvance() == nil {
		slog.Error("TaskHandler: AgentInboxAdvance variant is nil")
		return
	}
	h.handleAgentInboxAdvance(conn, req.Header.RequestId)
}

// serveAgentListRetained serves AgentListRetained.
func (h *TaskHandler) serveAgentListRetained(c *call) {
	req := c.Req()
	conn := c.Conn()
	alr := req.AgentListRetained()
	if alr == nil {
		slog.Error("TaskHandler: AgentListRetained variant is nil")
		return
	}
	h.handleAgentListRetained(conn, req.Header.RequestId, c.Principal, alr)
}

// serveAgentReadSeq serves AgentReadSeq.
func (h *TaskHandler) serveAgentReadSeq(c *call) {
	req := c.Req()
	conn := c.Conn()
	ars := req.AgentReadSeq()
	if ars == nil {
		slog.Error("TaskHandler: AgentReadSeq variant is nil")
		return
	}
	h.handleAgentReadSeq(conn, req.Header.RequestId, c.Principal, ars)
}

// serveAgentArchives serves AgentArchives.
func (h *TaskHandler) serveAgentArchives(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.AgentArchives(); r != nil {
		h.handleAgentArchives(conn, req.Header.RequestId, c.Principal, string(r.Topic))
	} else {
		slog.Error("agent_archives variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveAgentArchiveRead serves AgentArchiveRead.
func (h *TaskHandler) serveAgentArchiveRead(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.AgentArchiveRead(); r != nil {
		h.handleAgentArchiveRead(conn, req.Header.RequestId, c.Principal, r)
	} else {
		slog.Error("agent_archive_read variant is nil", "request_id", req.Header.RequestId)
	}
}

// serveAgentReadPage serves AgentReadPage.
func (h *TaskHandler) serveAgentReadPage(c *call) {
	req := c.Req()
	conn := c.Conn()
	arp := req.AgentReadPage()
	if arp == nil {
		slog.Error("TaskHandler: AgentReadPage variant is nil")
		return
	}
	h.handleAgentReadPage(conn, req.Header.RequestId, c.Principal, arp)
}

// serveAgentRetract serves AgentRetract.
func (h *TaskHandler) serveAgentRetract(c *call) {
	req := c.Req()
	conn := c.Conn()
	art := req.AgentRetract()
	if art == nil {
		slog.Error("TaskHandler: AgentRetract variant is nil")
		return
	}
	h.handleAgentRetract(conn, req.Header.RequestId, art)
}

// serveRestoreTasks serves RestoreTasks.
func (h *TaskHandler) serveRestoreTasks(c *call) {
	req := c.Req()
	conn := c.Conn()
	// Both halves are gated on prune by authority.CentralCap; which tasks they
	// reach is handleRestoreTasks'.
	rt := req.RestoreTasks()
	if rt == nil {
		slog.Error("TaskHandler: RestoreTasks variant is nil")
		return
	}
	h.handleRestoreTasks(conn, req.Header.RequestId, callerOf(c), rt)
}

// serveTaskRename serves TaskRename.
func (h *TaskHandler) serveTaskRename(c *call) {
	req := c.Req()
	conn := c.Conn()
	cid := conn.ConnectionID()
	// Gated in the handler like set_caps: operator, or R1 (resume over a
	// strict descendant), which authority.CentralCap cannot express.
	tr := req.TaskRename()
	if tr == nil {
		slog.Error("TaskHandler: TaskRename variant is nil")
		return
	}
	h.handleTaskRename(conn, req.Header.RequestId, cid, c.Principal, tr)
}

// serveSetCaps serves SetCaps.
func (h *TaskHandler) serveSetCaps(c *call) {
	req := c.Req()
	conn := c.Conn()
	cid := conn.ConnectionID()
	// Deliberately NOT in authority.CentralCap: the operator path has no bit at all,
	// and a task's path is R1 + grantFor, checked in the handler.
	sc := req.SetCaps()
	if sc == nil {
		slog.Error("TaskHandler: SetCaps variant is nil")
		return
	}
	// The grant conditions are read first (grant conditions C6), off the
	// receive loop when a stream is named; that needs an owned copy.
	requestID := req.Header.RequestId
	refuse := func(err error) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_SetCaps, RequestId: requestID}
		body := protocol.SetCapsResponse{Status: protocol.SetCapsStatus_BadGrantConditions}
		body.SetMessage([]byte(err.Error()))
		resp.SetSetCaps(body)
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	own, err := ownCopy(sc)
	if err != nil {
		discardStream(conn, sc.GrantConditionsStreamId)
		slog.Error("TaskHandler: SetCaps copy", "err", err)
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_SetCaps, RequestId: requestID}
		resp.SetSetCaps(protocol.SetCapsResponse{Status: protocol.SetCapsStatus_InternalError})
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
		return
	}
	withGrantConditions(conn, own.GrantConditionsStreamId, refuse, func(conds protocol.GrantConditions) {
		h.handleSetCaps(conn, requestID, cid, c.Principal, own, conds)
	})
}

// serveSetParent serves SetParent.
func (h *TaskHandler) serveSetParent(c *call) {
	req := c.Req()
	conn := c.Conn()
	cid := conn.ConnectionID()
	// Same operator-identity gate as SetCaps; deliberately NOT in
	// authority.CentralCap for the same reason.
	sp := req.SetParent()
	if sp == nil {
		slog.Error("TaskHandler: SetParent variant is nil")
		return
	}
	h.handleSetParent(conn, req.Header.RequestId, cid, c.Principal, sp)
}

// serveAwaitIdle serves AwaitIdle.
func (h *TaskHandler) serveAwaitIdle(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleAwaitIdle(conn, c.Principal, c.TargetPermit(), req)
}

// serveAwaitProgress serves AwaitProgress.
func (h *TaskHandler) serveAwaitProgress(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleAwaitProgress(conn, c.Principal, c.TargetPermit(), req)
}

// serveRunnerEnroll serves RunnerEnroll.
func (h *TaskHandler) serveRunnerEnroll(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.RunnerEnroll(); r != nil {
		h.handleRunnerEnroll(conn, req.Header.RequestId, c.Principal, r)
	}
}

// serveRunnerUnenroll serves RunnerUnenroll.
func (h *TaskHandler) serveRunnerUnenroll(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.RunnerUnenroll(); r != nil {
		h.handleRunnerUnenroll(conn, req.Header.RequestId, c.Principal, r)
	}
}

// serveRunnerKeys serves RunnerKeys.
func (h *TaskHandler) serveRunnerKeys(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleRunnerKeys(conn, req.Header.RequestId, c.Principal)
}

// serveActionPut serves ActionPut.
func (h *TaskHandler) serveActionPut(c *call) {
	req := c.Req()
	conn := c.Conn()
	// action_admin is checked centrally before dispatch. Off the receive
	// loop: the definition arrives on a stream the client writes after this
	// request, whose frames this loop delivers (OpenExecRun's shape).
	ap := req.ActionPut()
	if ap == nil {
		return
	}
	apCopy, requestID := *ap, req.Header.RequestId
	go func() {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ActionPut, RequestId: requestID}
		resp.SetActionPut(h.handleActionPut(conn, callerOf(c), apCopy))
		respondAgent(conn, resp)
	}()
}

// serveActionRemove serves ActionRemove.
func (h *TaskHandler) serveActionRemove(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.ActionRemove(); r != nil {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ActionRemove, RequestId: req.Header.RequestId}
		resp.SetActionRemove(h.handleActionRemove(callerOf(c), *r))
		respondAgent(conn, resp)
	}
}

// serveActionList: the gate admitted either bit (C13): who may define actions
// and who may run them.
func (h *TaskHandler) serveActionList(c *call) {
	h.handleActionList(c)
}

// serveRunnerDialAdd serves RunnerDialAdd.
func (h *TaskHandler) serveRunnerDialAdd(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.RunnerDialAdd(); r != nil {
		h.handleRunnerDialAdd(conn, req.Header.RequestId, c.Principal, r)
	}
}

// serveRunnerDialList serves RunnerDialList.
func (h *TaskHandler) serveRunnerDialList(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleRunnerDialList(conn, req.Header.RequestId, c.Principal)
}

// serveRunnerKick serves RunnerKick.
func (h *TaskHandler) serveRunnerKick(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.RunnerKick(); r != nil {
		h.handleRunnerKick(conn, req.Header.RequestId, c.Principal, r)
	}
}

// serveRunnerDrain serves RunnerDrain.
func (h *TaskHandler) serveRunnerDrain(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.RunnerDrain(); r != nil {
		h.handleRunnerDrain(conn, req.Header.RequestId, c.Principal, r)
	}
}

// serveRunnerServes serves RunnerServes.
func (h *TaskHandler) serveRunnerServes(c *call) {
	if r := c.Req().RunnerServes(); r != nil {
		h.handleRunnerServes(c.Conn(), c.Req().Header.RequestId, c.Principal, r)
	}
}

// serveRunnerUpdate serves RunnerUpdate.
func (h *TaskHandler) serveRunnerUpdate(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.RunnerUpdate(); r != nil {
		h.handleRunnerUpdate(conn, req.Header.RequestId, c.Principal, r)
	}
}

// serveServerMaint serves ServerMaint.
func (h *TaskHandler) serveServerMaint(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.ServerMaint(); r != nil {
		h.handleServerMaint(conn, req.Header.RequestId, c.Principal, r)
	}
}

// serveRunnerRootsEdit serves RunnerRootsEdit.
func (h *TaskHandler) serveRunnerRootsEdit(c *call) {
	if r := c.Req().RunnerRootsEdit(); r != nil {
		h.handleRunnerRootsEdit(c.Conn(), c.Req().Header.RequestId, c.Principal, r)
	}
}

// serveRunnerMaint serves RunnerMaint.
func (h *TaskHandler) serveRunnerMaint(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.RunnerMaint(); r != nil {
		h.handleRunnerMaint(conn, req.Header.RequestId, c.Principal, r)
	}
}

// serveRunnerDialRemove serves RunnerDialRemove.
func (h *TaskHandler) serveRunnerDialRemove(c *call) {
	req := c.Req()
	conn := c.Conn()
	if r := req.RunnerDialRemove(); r != nil {
		h.handleRunnerDialRemove(conn, req.Header.RequestId, c.Principal, r)
	}
}

// serveSessionMode serves SessionMode.
func (h *TaskHandler) serveSessionMode(c *call) { h.handleSessionMode(c) }

// serveSchedule serves ScheduleCreate, ScheduleEdit, ScheduleDelete, ScheduleRun, ScheduleList, ScheduleShow.
func (h *TaskHandler) serveSchedule(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleSchedule(callerOf(c), conn, req)
}

// serveIssue serves the nine issue verbs.
func (h *TaskHandler) serveIssue(c *call) {
	h.handleIssue(c)
}

// serveCredentialIssue serves CredentialIssue.
func (h *TaskHandler) serveCredentialIssue(c *call) {
	req := c.Req()
	conn := c.Conn()
	cid := conn.ConnectionID()
	ci := req.CredentialIssue()
	if ci == nil {
		slog.Error("TaskHandler: CredentialIssue variant is nil")
		return
	}
	h.handleCredentialIssue(conn, req.Header.RequestId, cid, c.Principal, ci)
}

// serveCredentialRekey serves CredentialRekey.
func (h *TaskHandler) serveCredentialRekey(c *call) {
	req := c.Req()
	conn := c.Conn()
	cr := req.CredentialRekey()
	if cr == nil {
		slog.Error("TaskHandler: CredentialRekey variant is nil")
		return
	}
	h.handleCredentialRekey(conn, req.Header.RequestId, c.Principal, cr)
}

// serveRecord serves RecordList, RecordGet, RecordDelete, RecordKeep, RecordSwitch.
func (h *TaskHandler) serveRecord(c *call) { h.handleRecord(c) }

// serveTranscript serves TranscriptList, TranscriptGet, TranscriptMessages,
// TranscriptTiming, TranscriptUsage.
func (h *TaskHandler) serveTranscript(c *call) {
	req := c.Req()
	conn := c.Conn()
	h.handleTranscript(callerOf(c), conn, c.TargetPermit(), req)
}

// serveHostLog serves HostLog.
func (h *TaskHandler) serveHostLog(c *call) {
	req := c.Req()
	conn := c.Conn()
	cid := conn.ConnectionID()
	h.handleHostLog(cid, conn, c.Principal, req)
}

// serveDialRunner serves DialRunner.
func (h *TaskHandler) serveDialRunner(c *call) {
	req := c.Req()
	conn := c.Conn()
	dr := req.DialRunner()
	if dr == nil {
		slog.Error("TaskHandler: DialRunner variant is nil")
		return
	}
	// A single dial names an address and no key, so neither a scope nor a
	// host_set can admit it: runner_admin global and unconditioned (R9). The
	// caller holds the bit (the central gate checked it), so the answer names
	// the reach it lacks: a permission_denied would tell it to ask for the bit
	// it holds, and record a caps request for it.
	if !c.Principal.DialReach().Unrestricted() {
		out := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_DialRunner, RequestId: req.Header.RequestId}
		out.SetDialRunner(protocol.DialRunnerResponse{Status: protocol.DialRunnerStatus_OutsideReach})
		conn.SendMessage(out.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
		return
	}
	dialCtx := h.Ctx
	if dialCtx == nil {
		dialCtx = context.Background()
	}
	handler := &DialRunnerHandler{
		Logger:                slog.Default(),
		Endpoint:              h.Endpoint,
		OnDialed:              h.OnDialed,
		ResolveVia:            h.ResolveVia,
		ViaSendEstablishRelay: h.ViaSendEstablishRelay,
	}
	var dialResp protocol.DialRunnerResponse
	if dr.Via.IsZero() {
		dialResp = handler.Handle(dialCtx, dr.Target)
	} else {
		dialResp = handler.HandleWithVia(dialCtx, dr.Target, dr.Via)
	}
	out := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_DialRunner, RequestId: req.Header.RequestId}
	out.SetDialRunner(dialResp)
	bytes := out.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	conn.SendMessage(bytes) //nolint:errcheck
}

// grantRequest is the authority half of an interactive open (fresh or
// resumed), read once so the paths cannot read it differently. The presence bits
// matter on a resume only; a fresh task writes every half.
type grantRequest struct {
	Caps          protocol.Capability
	Scope         authority.Scope
	DelegateCaps  protocol.Capability
	DelegateScope authority.Scope

	CapsPresent, ScopePresent, DelegateCapsPresent, DelegateScopePresent bool

	SpawnDepth, MaxDescendants               protocol.SpawnLimit
	SpawnDepthPresent, MaxDescendantsPresent bool
}

// openGrantRequest reads an open as a grant request, with its grant
// conditions attached to the scope (a fresh open always writes its scope; a
// resume only behind scope_present). A refused body is a
// *BadGrantConditionsError.
func openGrantRequest(req *protocol.OpenInteractiveRequest, conds protocol.GrantConditions, namer authority.RunnerNamer) (grantRequest, error) {
	r := grantRequest{
		Caps: req.RequestedCaps, Scope: authority.ScopeFromWire(req.Scope, req.Overrides),
		DelegateCaps: req.DelegateCaps, DelegateScope: authority.ScopeFromWire(req.DelegateScope, nil),
		CapsPresent: req.ResumeCapsOverride(), ScopePresent: req.ScopePresent(),
		DelegateCapsPresent: req.DelegateCapsPresent(), DelegateScopePresent: req.DelegateScopePresent(),
		SpawnDepth: req.SpawnDepth, MaxDescendants: req.MaxDescendants,
		SpawnDepthPresent: req.SpawnDepthPresent(), MaxDescendantsPresent: req.MaxDescendantsPresent(),
	}
	if err := conditionsOnto(&r.Scope, conds, isZeroTaskID(req.ResumeTaskId) || req.ScopePresent(), namer); err != nil {
		return grantRequest{}, err
	}
	return r, nil
}

// openGrantConditionsStream is the grant-conditions stream an open names in
// its ext byte, or 0.
func openGrantConditionsStream(req *protocol.OpenInteractiveRequest) uint64 {
	if !req.ExtPresent() {
		return 0
	}
	ext := req.Ext()
	if ext == nil || !ext.GrantConditionsPresent() {
		return 0
	}
	if id := ext.GrantConditionsStreamId(); id != nil {
		return *id
	}
	return 0
}

// grantFor is the authority g writes for r onto the task base names (id "" =
// a task it is creating), as the halves to write. Every grant site goes through it,
// so caps, scope and bound are bounded by the granter the same way on a fresh
// open and a resumed one.
//
// A fresh task writes every half. A resume writes a half only behind its
// presence bit and keeps the recorded one otherwise; the scope is still
// bounded for the caps the task will END UP holding, re-granted or kept.
// A refusal is reported only for a half that is being written.
//
// The error's text is the client's refusal message: the authority package's
// errors already tell an id outside the granter's own reach from one outside
// what it may delegate, and an inconsistent scope from both.
func (h *TaskHandler) grantFor(g *authority.Granter, r grantRequest, base grantBase) (GrantUpdate, error) {
	idHex := base.id
	fresh := idHex == ""
	u := GrantUpdate{
		Caps: fresh || r.CapsPresent, Scope: fresh || r.ScopePresent,
		DelegateCaps: fresh || r.DelegateCapsPresent, DelegateScope: fresh || r.DelegateScopePresent,
		SpawnDepth: fresh || r.SpawnDepthPresent, MaxDescendants: fresh || r.MaxDescendantsPresent,
	}
	// A bit, or a scope rank, the granter cannot write is refused by name,
	// never dropped: a success that quietly granted less is read as having
	// granted it. Only a half being written is checked, as with the ids
	// below, and every reason is given in one message, so one retry can fix
	// the whole request.
	// A user's task is bounded whoever writes the grant (users spec §4.2). A
	// fresh one is bounded by its creator already: every owned task is.
	if !isZeroOwner(base.owner) {
		if _, why := ownedGrantProblem(orZero(u.Caps, r.Caps), orZero(u.DelegateCaps, r.DelegateCaps),
			orZero(u.Scope, r.Scope), orZero(u.DelegateScope, r.DelegateScope)); why != "" {
			return GrantUpdate{}, errors.New(why)
		}
	}
	if err := g.RefuseGrant(writtenHalf(u.Caps, &r.Caps), writtenHalf(u.DelegateCaps, &r.DelegateCaps),
		writtenHalf(u.Scope, &r.Scope), writtenHalf(u.DelegateScope, &r.DelegateScope)); err != nil {
		return GrantUpdate{}, err
	}
	// The spawn limits (spawn_limit.go): the depth only shrinks down a chain.
	// On a fresh task the descendant limit is written as asked, since every
	// ancestor's own is checked on each creation anyway. On a resume by a
	// task it only tightens, except that max_descendants of a task BELOW the
	// resumer is written as asked: the task resumed may be the resumer itself
	// or an ancestor, whose limit is the one bounding it, and widening that
	// would let an agent lift its own bound; but a limit given to a descendant
	// cannot widen the resumer's, since each ancestor's is checked on every
	// creation (the same reason a fresh child's is written as asked). A nil
	// granter is the root and writes as asked, as it does for every other half.
	u.To.SpawnDepth = g.ChildSpawnDepth(r.SpawnDepth)
	u.To.MaxDescendants = r.MaxDescendants
	if !fresh && g != nil {
		if base.found {
			if !g.StrictDescendant(idHex) {
				u.To.MaxDescendants = authority.MinLimit(r.MaxDescendants, base.maxDescendants)
			}
			// The depth only tightens too. ChildSpawnDepth is "granter − 1",
			// right for a CHILD but not for a target further down: widening a
			// grandchild's depth to the granter's − 1 would let the granter's
			// subtree grow past the granter's own limit (a task lifting its
			// own bound through a descendant). Found in the delegated-regrant
			// final review; it applied to a re-granting resume as well.
			u.To.SpawnDepth = authority.MinLimit(u.To.SpawnDepth, base.spawnDepth)
		}
	}
	if fresh {
		u.To.Caps = g.ChildCaps(r.Caps)
	} else {
		u.To.Caps = resumedCaps(base, r.CapsPresent, g, r.Caps)
	}
	if u.Caps && !u.Scope && base.found {
		if err := g.RefuseKeptScope(base.caps, u.To.Caps, base.scope); err != nil {
			return GrantUpdate{}, err
		}
	}
	scope, err := g.ChildScope(r.Scope, u.To.Caps)
	if err != nil && u.Scope {
		return GrantUpdate{}, err
	}
	u.To.Scope = scope
	if u.Scope && base.found {
		before := authority.Grant{Caps: base.caps, Scope: base.scope}
		if err := g.RefuseWidened(idHex, before, u.To); err != nil {
			return GrantUpdate{}, err
		}
		u.Unrestorable = g.Unrestorable(idHex, before, u.To)
	}
	dcaps, dscope, err := g.ChildBound(r.DelegateCaps, r.DelegateScope, idHex)
	if err != nil && u.DelegateScope {
		return GrantUpdate{}, err
	}
	u.To.DelegateCaps, u.To.DelegateScope = dcaps, dscope
	return u, nil
}

// orZero is v when the half is written, its zero value when it is not.
func orZero[T any](written bool, v T) T {
	if written {
		return v
	}
	var zero T
	return zero
}

// writtenHalf is v when the half is being written, nil when it is not
// (Granter.RefuseGrant checks only written halves).
func writtenHalf[T any](written bool, v *T) *T {
	if written {
		return v
	}
	return nil
}

// previousRunStopping refuses a resume of a task whose last run a runner has
// not yet reported finished. The task already reads terminal (a cancel writes
// that at once), but the runner's report comes only after the agent answers
// its hangup (A-D16), and a report or session teardown landing after the
// resume would act on the NEW run: finish it unrun, or drop its session.
// Reports carry no run identity before A1, so the window is closed here.
func (h *TaskHandler) previousRunStopping(target gate.Permit[gate.ResumeTarget]) (string, bool) {
	if !runnerBound(h, target) {
		return "", false
	}
	return "task " + target.Target()[:8] + "'s previous run is still stopping on its runner; retry in a few seconds", true
}

// filterByProfile narrows cands to those whose HasProfile(profile) is true.
// Preserves the input order (Candidates already returns a deterministic
// ConnectedAt/ID-sorted slice).
func filterByProfile(cands []RunnerEntry, profile string) []RunnerEntry {
	var out []RunnerEntry
	for _, c := range cands {
		if c.HasProfile(profile) {
			out = append(out, c)
		}
	}
	return out
}

// exactFields are the settings an exact resume request must leave empty, plus
// the kind the request's path opens. handleOpenInteractive fills it from its
// request.
type exactFields struct {
	Prompt       string
	ExtraArgs    []string
	AgentProfile string
	CapsOverride bool
	ScopePresent bool
	// The delegation bound's two halves: a re-grant like caps and scope.
	DelegateCapsPresent  bool
	DelegateScopePresent bool
	// The spawn limits: a re-grant too.
	SpawnDepthPresent     bool
	MaxDescendantsPresent bool
	Kind                  protocol.TaskKind
}

// exactMismatch names the first setting an exact resume request carries, or the
// kind if the path does not open what the task was recorded as; "" when the
// request is a valid exact resume of rec. A setting is refused rather than
// ignored: a typed option either takes effect or errors.
func exactMismatch(req exactFields, rec TaskEntry) string {
	switch {
	case req.Prompt != "":
		return "prompt"
	case len(req.ExtraArgs) != 0:
		return "--agent-arg"
	case req.AgentProfile != "":
		return "--agent"
	case req.CapsOverride:
		return "--caps"
	case req.ScopePresent:
		return "--scope"
	case req.DelegateCapsPresent:
		return "--delegate-caps"
	case req.DelegateScopePresent:
		return "--delegate-scope"
	case req.SpawnDepthPresent:
		return "--spawn-depth"
	case req.MaxDescendantsPresent:
		return "--max-descendants"
	case req.Kind != rec.Kind && !(rec.Kind == protocol.TaskKind_Oneshot && req.Kind == protocol.TaskKind_Interactive):
		return "kind (the task was recorded as " + rec.Kind.String() + ")"
	}
	return ""
}

// preferLastRunner narrows cands to the runner the task last ran on when it is
// among them, else returns cands unchanged. An exact resume with an Any
// selector uses it: every fleet slot advertises every preset, so Any alone is
// ambiguous, and another host's runner lacks the task's worktree.
func preferLastRunner(cands []RunnerEntry, last protocol.RunnerID) []RunnerEntry {
	if last == (protocol.RunnerID{}) {
		return cands
	}
	for _, c := range cands {
		if c.Identity == last {
			return []RunnerEntry{c}
		}
	}
	return cands
}

// interactiveCombo is one (runner, profile) candidate for the interactive
// picker. The picker's unit is a combo, not a bare runner, so a single
// multi-profile runner still surfaces one row per advertised profile (§4a).
type interactiveCombo struct {
	Entry   RunnerEntry
	Profile string
}

// expandCombos turns the roots/selector-matched candidate runners
// into (runner, profile) combos, following the §4a/§4b rules:
//
//   - profile != "" (explicit --agent, or the resume-defaulted recorded
//     profile): one combo per candidate that advertises it. None → empty
//     result (caller maps to the no-runner/pinned-not-found status).
//   - profile == "" AND selector is Any (unpinned): expand each candidate ×
//     each of its advertised profiles. A multi-profile runner thus yields ≥2
//     combos → the picker fires and stays the agent selector (u/U experience).
//   - profile == "" AND pinned (selector != Any): one combo per candidate using
//     its DefaultProfile() — no expansion, the pin already chose the runner.
func expandCombos(cands []RunnerEntry, profile string, selKind protocol.RunnerSelectorKind) []interactiveCombo {
	var combos []interactiveCombo
	switch {
	case profile != "":
		for _, c := range cands {
			if c.HasProfile(profile) {
				combos = append(combos, interactiveCombo{Entry: c, Profile: profile})
			}
		}
	case selKind == protocol.RunnerSelectorKind_Any:
		for _, c := range cands {
			for _, p := range advertisedProfiles(c) {
				combos = append(combos, interactiveCombo{Entry: c, Profile: p})
			}
		}
	default:
		for _, c := range cands {
			combos = append(combos, interactiveCombo{Entry: c, Profile: c.DefaultProfile()})
		}
	}
	return combos
}

// advertisedProfiles returns the profile names to expand a runner over: its
// advertised AgentProfiles, or the single implicit AgentBin profile for a
// legacy runner that advertised none (mirrors HasProfile/DefaultProfile's
// legacy fallback). A runner with neither still contributes exactly one combo
// with an empty profile name, resolving to the runner's own default at exec
// time — so the Any-expansion never silently drops a matched runner.
func advertisedProfiles(e RunnerEntry) []string {
	if len(e.AgentProfiles) > 0 {
		return e.AgentProfiles
	}
	if e.AgentBin != "" {
		return []string{e.AgentBin}
	}
	return []string{""}
}

// isZeroTaskID reports whether t is the all-zero sentinel used by the wire
// to encode "no resume target — create a new task".
func isZeroTaskID(t protocol.TaskID) bool {
	return t.Id == [16]byte{}
}

// handleOpenInteractive resolves the runner selector, gates on capacity, and
// (when all checks pass) allocates two bidirectional streams, binds the task,
// sends OpenExec to the runner, and starts the splice goroutine.
//
// Return value is the synchronous protocol response; the caller sends it over
// tuiConn. tuiConn may be nil when called from tests that only exercise the
// error paths (NoRunnerForRepo, RunnerBusy, AmbiguousRunner, PinnedNotFound).
//
// Synchronous decision logic (four cases):
//   - PinnedLacksRoot  — pinned selector, no candidates, and runners it picks
//     are connected but none has the repo as a root
//   - PinnedNotFound   — pinned selector (Kind != Any) but no candidates match
//   - RunnerDraining   — a runner that could take it is drained, and no other
//     could
//   - NoRunnerForRepo  — Any selector and no candidates match
//   - AmbiguousRunner  — more than one candidate matches
//   - RunnerBusy       — exactly one candidate but it is at capacity
//
// If none of the above apply, the method proceeds with stream setup. Stream
// errors (CreateBidirectionalStream, SendMessage) return InternalError.
//
// The task is registered as Running before the splice begins so the scheduler
// does not pick it up for a parallel AssignTask. The runner finalizes the task
// lifecycle by sending TaskStarted (worktree dir filled in) and TaskFinished
// (exit code from claude) over the regular RunnerControl path.
// handleOpenInteractive is handleOpenInteractiveWith for an open that names no
// grant conditions.
func (h *TaskHandler) handleOpenInteractive(p gate.Principal, held gate.Held, tuiConn ConnHandle, req *protocol.OpenInteractiveRequest, origin protocol.Caller, prompt string) (protocol.OpenInteractiveResponse, *protocol.RunnerCandidatesBody) {
	return h.handleOpenInteractiveWith(p, held, tuiConn, req, origin, prompt, protocol.GrantConditions{})
}

// handleOpenInteractiveWith opens with conds, the grant conditions the open's
// stream carried (grant conditions C6).
func (h *TaskHandler) handleOpenInteractiveWith(p gate.Principal, held gate.Held, tuiConn ConnHandle, req *protocol.OpenInteractiveRequest, origin protocol.Caller, prompt string, conds protocol.GrantConditions) (protocol.OpenInteractiveResponse, *protocol.RunnerCandidatesBody) {
	creator := p.Actor()
	// repo is the one the runner search uses: req.RepoPath on a fresh open,
	// the task's recorded repo on a resume (whose request carries none). The
	// log names it once it is known, so a resume refusal does not read repo="".
	var repo string
	errResp := func(status protocol.OpenInteractiveStatus) (protocol.OpenInteractiveResponse, *protocol.RunnerCandidatesBody) {
		logRepo := repo
		if logRepo == "" {
			logRepo = string(req.RepoPath)
		}
		slog.Error("handleOpenInteractive: rejecting request", "status", status.String(), "repo", logRepo, "selector", req.Selector)
		return protocol.OpenInteractiveResponse{Status: status}, nil
	}

	// Resume vs fresh: on resume we ignore req.RepoPath and use the existing
	// TaskEntry's repo, then run the same candidate-resolution gate. The
	// task entry is then transitioned via Tasks.Resume (atomic) instead of
	// Tasks.Create. The downstream stream-allocation + open_exec block is
	// shared between the two paths.
	// Request validation before runner resolution: whether the caller may ask
	// for this scope or kind does not depend on which runners happen to be up,
	// and resolving first would answer no_runner_for_repo to a request that is
	// malformed either way.
	kind, kindOK := interactiveKind(req)
	if !kindOK {
		resp, body := errResp(protocol.OpenInteractiveStatus_KindUnsupported)
		resp.SetErrorMsg([]byte("kind " + kind.String() + ": a session opens as oneshot, interactive or stream"))
		return resp, body
	}
	grantTarget := ""
	if !isZeroTaskID(req.ResumeTaskId) {
		grantTarget = hex.EncodeToString(req.ResumeTaskId.Id[:])
	}
	greq, err := openGrantRequest(req, conds, h.runnerNamer(p))
	if err != nil {
		resp, body := errResp(protocol.OpenInteractiveStatus_BadGrantConditions)
		resp.SetErrorMsg([]byte(err.Error()))
		return resp, body
	}
	// The resume target is gated by the resume rank's scope; a target out of
	// it answers resume_not_found, never "exists but not yours". This runs
	// before grantFor, which reads the target's record: a refusal computed
	// from that record would tell an unreachable target's existence.
	var resumeTarget gate.Permit[gate.ResumeTarget]
	if grantTarget != "" {
		var ok bool
		if resumeTarget, ok = p.RequireResumeTarget(req.ResumeExact(), grantTarget); !ok {
			return errResp(protocol.OpenInteractiveStatus_ResumeNotFound)
		}
	}
	grant, err := h.grantFor(p.Granter(held), greq, grantOnto(h, resumeTarget, grantTarget))
	if err != nil {
		resp, body := errResp(protocol.OpenInteractiveStatus_ScopeNotPermitted)
		resp.SetErrorMsg([]byte(err.Error()))
		return resp, body
	}

	resuming := !isZeroTaskID(req.ResumeTaskId)
	if req.ResumeExact() && !resuming {
		return errResp(protocol.OpenInteractiveStatus_ResumeExactMismatch)
	}
	// The spawn limits, also before runner resolution, so a creation they
	// refuse is not first answered no_runner_for_repo or a runner picker.
	// Advisory: CreateWithinLimits re-checks under the lock that inserts.
	if !resuming {
		if err := h.spawnRoomOf(p); err != nil {
			resp, body := errResp(protocol.OpenInteractiveStatus_SpawnLimit)
			resp.SetErrorMsg([]byte(err.Error()))
			return resp, body
		}
	}
	var existingTaskIDHex string
	var unbinds bool           // the S-D15 gate ran and passed: this resume unbinds its task
	var resume gate.ResumeAuth // the resume target's permit; nil on a create
	var unbind gate.Permit[gate.ScheduleBinding]
	args := req.ExtraArgs.AsStrings()
	var exactRec *TaskEntry
	if resuming {
		idHex := grantTarget
		resume = gate.ResumeBy(resumeTarget)
		// A credential's resume is its re-key (D18); this path would queue it
		// for a runner. Answered here, before the mode is resolved, for the
		// foreground and the background open alike (openBackground is reached
		// only from below); TaskStore.Resume refuses it as well.
		if _, kind, ok := peekResume(h, resumeTarget); ok && kind == protocol.TaskKind_Credential {
			resp, body := errResp(protocol.OpenInteractiveStatus_ResumeNotFound)
			resp.SetErrorMsg([]byte(credentialResumeRefusal(idHex)))
			return resp, body
		}
		// Mode (Kind) is per-open, latest-recorded (spec §4c) — a resume
		// through the interactive-open path is valid regardless of the
		// task's previously recorded Kind; the invoked path (open ⇒
		// Interactive) is what Tasks.Resume records below. Existence is the
		// only precondition here.
		// S-D15 / S-D20: unbinding is within the schedule bit's reach, and a
		// schedule's own task cannot do it to itself.
		if h.resolveRunMode(req, resumeTarget) == protocol.RunMode_Foreground && boundScheduleOf(h, resumeTarget) != "" {
			unbinds = true
			var hasBit, reach bool
			unbind, hasBit, reach = p.RequireUnbind(held, idHex)
			self := actorHex(p) == idHex
			switch {
			case !reach:
				return errResp(protocol.OpenInteractiveStatus_ResumeNotFound)
			case self:
				resp, body := errResp(protocol.OpenInteractiveStatus_ScopeNotPermitted)
				resp.SetErrorMsg([]byte("a schedule's own task cannot unbind itself"))
				return resp, body
			}
			if !hasBit {
				// The dispatch checked the bit against the binding it saw; this
				// gate reads the binding again, so it checks the bit itself.
				resp, body := errResp(protocol.OpenInteractiveStatus_ScopeNotPermitted)
				resp.SetErrorMsg([]byte("unbinding a task from its schedule needs the schedule bit"))
				return resp, body
			}
		}
		var ok bool
		repo, _, ok = peekResume(h, resumeTarget)
		if !ok {
			return errResp(protocol.OpenInteractiveStatus_ResumeNotFound)
		}
		existingTaskIDHex = idHex
		if msg, stopping := h.previousRunStopping(resumeTarget); stopping {
			resp, body := errResp(protocol.OpenInteractiveStatus_ResumeNotTerminal)
			resp.SetErrorMsg([]byte(msg))
			return resp, body
		}
		if req.ResumeExact() {
			rec, ok := taskFor(h, resumeTarget)
			if !ok {
				return errResp(protocol.OpenInteractiveStatus_ResumeNotFound)
			}
			if field := exactMismatch(exactFields{
				Prompt:    prompt,
				ExtraArgs: args, AgentProfile: string(req.AgentProfile),
				CapsOverride: req.ResumeCapsOverride(), ScopePresent: req.ScopePresent(),
				DelegateCapsPresent: req.DelegateCapsPresent(), DelegateScopePresent: req.DelegateScopePresent(),
				SpawnDepthPresent: req.SpawnDepthPresent(), MaxDescendantsPresent: req.MaxDescendantsPresent(),
				Kind: kind,
			}, rec); field != "" {
				resp, body := errResp(protocol.OpenInteractiveStatus_ResumeExactMismatch)
				resp.SetErrorMsg([]byte("resume_exact: " + field + " is a setting; an exact resume takes the task's recorded one"))
				return resp, body
			}
			exactRec = &rec
			if exactRec.Kind == protocol.TaskKind_Oneshot && kind == protocol.TaskKind_Interactive {
				kind = protocol.TaskKind_Oneshot
			}
			args = rec.ExtraArgs
			// The prompt is the last run's too: resume_exact permits no new
			// one, and a background open needs one.
			prompt = rec.Prompt
		}
	} else {
		repo = path.Clean(string(req.RepoPath))
	}

	// The record switch (A-D22): saying on needs record_persist, within the
	// bit's scope when the open resumes a task.
	record, rec, recordOK := h.recordForOpen(p, req, held, existingTaskIDHex)
	if !recordOK {
		resp, body := errResp(protocol.OpenInteractiveStatus_RecordNotPermitted)
		resp.SetErrorMsg([]byte("recording a session needs record_persist"))
		return resp, body
	}
	// --oneshot (TaskKind_Oneshot) runs the profile's oneshot argv, which exists
	// to run a prompt: none is refused here, in either run mode.
	oneshot := kind == protocol.TaskKind_Oneshot
	if oneshot && prompt == "" {
		resp, body := errResp(protocol.OpenInteractiveStatus_PromptRequired)
		resp.SetErrorMsg([]byte("--oneshot needs a prompt"))
		return resp, body
	}
	if pty, set := ptyOpen(req); set && pty && kind == protocol.TaskKind_Stream {
		resp, body := errResp(protocol.OpenInteractiveStatus_PtyStream)
		resp.SetErrorMsg([]byte("--pty: an event-stream session has no PTY"))
		return resp, body
	}
	// The server resolves the PTY choice (A-D33) and sends the runner the
	// final answer, so a runner never applies a default of its own.
	noPTY := resolveNoPTY(req, kind, exactRec)

	// The opener's layout choice (roots-file spec D10, D11): it needs
	// worktree_mode; an exact resume takes the recorded one; a resume that
	// moves the working directory cannot continue the agent's conversation,
	// which the agent keeps per directory.
	layout := layoutChoiceOf(authority.OpenLayout(req))
	if layout != nil {
		if !held.Has(authority.WorktreeModeCap) {
			resp, body := errResp(protocol.OpenInteractiveStatus_WorktreeModeNotPermitted)
			resp.SetErrorMsg([]byte("choosing a task's worktree mode or skill injection needs worktree_mode"))
			return resp, body
		}
		if exactRec != nil {
			resp, body := errResp(protocol.OpenInteractiveStatus_ResumeExactMismatch)
			resp.SetErrorMsg([]byte("resume_exact: the worktree mode is a setting; an exact resume takes the task's recorded one"))
			return resp, body
		}
		if resuming && req.ResumeConversation() {
			if existing, ok := taskFor(h, resumeTarget); ok {
				if base := existing.recordedMode(); base != nil && layout.changesWorktree(*base) {
					resp, body := errResp(protocol.OpenInteractiveStatus_ModeChangeWithConversation)
					resp.SetErrorMsg([]byte("a resume that switches the worktree mode starts in another directory, where the agent has no conversation to continue: resume without --resume-conversation (TUI R, not r)"))
					return resp, body
				}
			}
		}
	}

	// A background open is queued, never placed here (A-D4); Tick places it.
	if h.resolveRunMode(req, resumeTarget) == protocol.RunMode_Background {
		return h.openBackground(backgroundOpen{
			view: p.RunnerView(),
			req:  req, kind: kind, origin: origin, creator: creator, grant: grant,
			resumeHex: existingTaskIDHex, target: resumeTarget, exactRec: exactRec, repo: repo, args: args, prompt: prompt,
			record: record, noPTY: noPTY, layout: layout, resume: resume, rec: rec,
		}), nil
	}
	// Background conditions on an open that resolved to foreground would
	// start an unattended session with no deadline: refused, not dropped.
	if req.ConditionsPresent() || (!req.RunModeSet() && req.Background()) {
		resp, body := errResp(protocol.OpenInteractiveStatus_ConditionsWithoutBackground)
		resp.SetErrorMsg([]byte("background conditions on a foreground open: pass --background"))
		return resp, body
	}

	// The scope half of the seat (the bit half is in the dispatch case): the
	// task must be inside the opener's exec_control scope. Decided before
	// anything is created, so a refusal leaves no task behind.
	var seat gate.Permit[gate.ControlSeatClause]
	if !req.Detached() {
		var seatOK bool
		if seat, seatOK = p.RequireControlSeat(held, existingTaskIDHex); !seatOK {
			return errResp(protocol.OpenInteractiveStatus_DetachRequired)
		}
	}

	// Resolve the requested agent profile. On a PINNED resume (selector Kind
	// != Any, e.g. TUI r/R which pin to the last runner via by_runner_id)
	// with an empty request profile, default to the resumed task's recorded
	// AgentProfile — resuming stays on the same agent unless the caller
	// explicitly switches (§4b), and the pin already chose the runner so
	// there is no picker to fire. An UNPINNED resume (selector Kind == Any,
	// e.g. TUI u/U) with an empty request profile must NOT default to the
	// recorded profile: leaving it "" routes into expandCombos's
	// Any-expansion branch below, which expands each candidate runner across
	// its advertised profiles so the (runner, profile) picker can re-fire and
	// let the caller pick a different agent. A fresh open (not resuming) with
	// no --agent also leaves profile "" and takes the same expansion path.
	profile := string(req.AgentProfile)
	if profile == "" && resuming && req.Selector.Kind != protocol.RunnerSelectorKind_Any {
		if existing, ok := taskFor(h, resumeTarget); ok {
			profile = existing.AgentProfile
		}
	}
	if exactRec != nil {
		// The recorded profile is a setting: an exact resume never re-fires
		// the picker, pinned or not.
		profile = exactRec.AgentProfile
	}

	placed := h.Tasks.placing(existingTaskIDHex, creator)
	// A foreground open cannot wait, so a drained runner is its answer when no
	// other could take it, before any answer that reads the candidates.
	if msg, ok := h.drainRefusal(p.RunnerView(), repo, req.Selector, placed, profile, oneshot); ok {
		resp, body := errResp(protocol.OpenInteractiveStatus_RunnerDraining)
		resp.SetErrorMsg([]byte(msg))
		return resp, body
	}

	cands := h.Registry.Candidates(repo, req.Selector, placed)
	if oneshot && len(cands) > 0 {
		// Only a runner that said it runs --oneshot may take one; another
		// would ignore the bit and start the interactive argv.
		var runs []RunnerEntry
		for _, c := range cands {
			if c.OneshotSessions {
				runs = append(runs, c)
			}
		}
		if len(runs) == 0 {
			resp, body := errResp(protocol.OpenInteractiveStatus_ProfileUnavailable)
			resp.SetErrorMsg([]byte("no connected runner for " + repo + " runs --oneshot; restart it with a current build"))
			return resp, body
		}
		cands = runs
	}
	switch {
	case len(cands) == 0 && req.Selector.Kind != protocol.RunnerSelectorKind_Any:
		// A runner the selector names is connected but none it picks has the
		// repo as a root: said as that, not as "not found".
		if msg, ok := h.lacksRootRefusal(p, req.Selector, repo, placed); ok {
			resp, body := errResp(protocol.OpenInteractiveStatus_PinnedLacksRoot)
			resp.SetErrorMsg([]byte(msg))
			return resp, body
		}
		resp, body := errResp(protocol.OpenInteractiveStatus_PinnedNotFound)
		if msg, ok := h.notServedRefusal(p, req.Selector, placed); ok {
			resp.SetErrorMsg([]byte(msg))
		}
		return resp, body
	case len(cands) == 0:
		// Named here because only the server knows which repo it searched: a
		// resume request carries none, and a client that composed the message
		// from its own argument printed `no idle runner for repo ""`. "Idle"
		// was wrong too -- Candidates ignores capacity; an empty list means no
		// connected runner has the repo as one of its roots.
		resp, body := errResp(protocol.OpenInteractiveStatus_NoRunnerForRepo)
		msg := "no connected runner serves " + repo
		if resuming {
			msg += ", the repo task " + existingTaskIDHex[:8] + " was recorded with"
		}
		resp.SetErrorMsg([]byte(msg))
		return resp, body
	}
	if exactRec != nil && req.Selector.Kind == protocol.RunnerSelectorKind_Any {
		// Profile first: a last runner that no longer
		// offers the recorded profile is not preferred over one that does.
		pool := cands
		if exactRec.AgentProfile != "" {
			pool = filterByProfile(cands, exactRec.AgentProfile)
		}
		if last := preferLastRunner(pool, exactRec.AssignedTo); len(last) == 1 && len(pool) > 1 {
			cands = last
		}
	}

	// Expand candidate runners into (runner, profile) combos (§4a). The picker
	// unit is a combo, not a bare runner, so one multi-profile runner produces
	// ≥2 combos and the picker (=the agent selector) still fires.
	combos := expandCombos(cands, profile, req.Selector.Kind)
	rv := p.RunnerView() // read once: the candidates are shown under one grant
	switch {
	case len(combos) == 0:
		// len(cands) > 0 is guaranteed here (the cands==0 cases returned above),
		// so zero combos means exactly one thing: the requested/resolved profile
		// is advertised by none of the repo's candidate runners. Report the
		// dedicated interactive profile-unavailable status (mirrors the oneshot
		// SubmitStatus.profile_unavailable) rather than a generic "no runner" —
		// never silently fall back to a runner's own default.
		slog.Info("handleOpenInteractive: profile unavailable", "repo", repo, "profile", profile)
		resp, body := errResp(protocol.OpenInteractiveStatus_ProfileUnavailable)
		resp.SetErrorMsg([]byte(profileUnavailableText(p.RunnerView(), profile, repo, cands)))
		return resp, body
	case len(combos) > 1 && slices.ContainsFunc(combos, func(c interactiveCombo) bool { return !rv.Shows(c.Entry.Key) }):
		// The candidates name a runner this caller may not be shown
		// (runner-view spec §5.3): it is told what it can fix and nothing more.
		slog.Info("handleOpenInteractive: ambiguous, runners withheld", "repo", repo, "combos", len(combos))
		status, msg := hiddenChoice(combos, profile != "", rv.Limited())
		resp := protocol.OpenInteractiveResponse{Status: status}
		resp.SetErrorMsg([]byte(msg))
		return resp, nil
	case len(combos) > 1:
		// Ambiguous is an expected, user-recoverable condition (the caller
		// re-issues pinned to a candidate cid + profile) — not a server-side error.
		slog.Info("handleOpenInteractive: ambiguous", "repo", repo, "combos", len(combos))
		return protocol.OpenInteractiveResponse{Status: protocol.OpenInteractiveStatus_AmbiguousRunner}, candidatesBody(combos, repo)
	}
	runner := combos[0].Entry
	resolved := combos[0].Profile

	// Capacity gate — interactive sessions cannot queue; fail fast if runner is full.
	if len(runner.ActiveTasks) >= runner.MaxTasks {
		return errResp(protocol.OpenInteractiveStatus_RunnerBusy)
	}

	// tuiConn is nil in test invocations that only exercise the error paths above.
	// A nil conn here indicates a programming error in production callers — on
	// an attached open; a detached one creates no client stream.
	if tuiConn == nil && !req.Detached() {
		slog.Error("handleOpenInteractive: tuiConn is nil on Ok path")
		return errResp(protocol.OpenInteractiveStatus_InternalError)
	}

	// Allocate or revive the task entry.
	var taskIDHex string
	if resuming {
		// Invoked mode is Interactive (this is the open_interactive path);
		// resolved is the (runner,profile) combo's profile computed above —
		// persisting it here closes the Task 6 gap where handleOpenInteractive
		// threaded `resolved` to OpenExec but never wrote it back through
		// Tasks.Resume.
		if _, err := h.Tasks.Resume(resume, rec, existingTaskIDHex, prompt, args, req.Selector, runner.ID.String(), origin, grant, kind, resolved, creator, req.ResumeConversation(), RunSpec{Mode: protocol.RunMode_Foreground, Record: record, NoPTY: noPTY, Layout: layout}); err != nil {
			if errors.As(err, new(*AgentRefusedError)) {
				resp, body := errResp(protocol.OpenInteractiveStatus_AgentNotPermitted)
				resp.SetErrorMsg([]byte(err.Error()))
				return resp, body
			}
			switch err {
			case ResumeErrNotFound:
				return errResp(protocol.OpenInteractiveStatus_ResumeNotFound)
			case ResumeErrCredential:
				resp, body := errResp(protocol.OpenInteractiveStatus_ResumeNotFound)
				resp.SetErrorMsg([]byte(credentialResumeRefusal(existingTaskIDHex)))
				return resp, body
			case ResumeErrNotTerminal:
				return errResp(protocol.OpenInteractiveStatus_ResumeNotTerminal)
			case ResumeErrModeChangeWithConversation:
				resp, body := errResp(protocol.OpenInteractiveStatus_ModeChangeWithConversation)
				resp.SetErrorMsg([]byte(err.Error()))
				return resp, body
			default:
				return errResp(protocol.OpenInteractiveStatus_InternalError)
			}
		}
		taskIDHex = existingTaskIDHex
		if unbinds {
			h.unbindSchedule(unbind, taskIDHex, origin, creator)
		}
	} else {
		// The TaskKind_Interactive value is the authoritative marker — empty
		// prompt is incidental.
		// resolved is the (runner,profile) combo's profile — the server-chosen
		// profile the runner must exec with (empty only when the sole candidate
		// advertises no profile, i.e. a legacy runner → its AgentBin default).
		created, err := h.Tasks.CreateWithinLimits(rec, repo, prompt, kind, origin, creator, runner.ID.String(), req.Selector, req.ExtraArgs.AsStrings(), grant.To, resolved, RunSpec{Mode: protocol.RunMode_Foreground, Record: record, NoPTY: noPTY, Layout: layout})
		if err != nil {
			resp, body := errResp(createRefusalStatus(err))
			resp.SetErrorMsg([]byte(err.Error()))
			return resp, body
		}
		taskIDHex = created
		// The seat was checked for a new child before anything was created;
		// it is bound to the task now that it has an id.
		if !req.Detached() {
			var seatOK bool
			if seat, seatOK = p.BindNewChild(seat, created); !seatOK {
				h.Tasks.MarkFailed(created, "control_seat_out_of_scope")
				return errResp(protocol.OpenInteractiveStatus_DetachRequired)
			}
		}
		h.Tasks.SetResumeConversation(taskIDHex, req.ResumeConversation())
	}
	var tid protocol.TaskID
	raw, _ := hex.DecodeString(taskIDHex)
	copy(tid.Id[:], raw)

	// Mark the task Running and bound to this runner immediately so the
	// scheduler doesn't try to AssignTask it. The runner will fill in the
	// real worktree dir via TaskStarted shortly after open_exec arrives.
	// Reserve the slot under the registry lock: the capacity check above read
	// a snapshot, and Tick may have taken the last slot since. On a refusal
	// the just-created or resumed task is failed (still resumable).
	if !h.Registry.BindTask(runner.ID, taskIDHex) {
		if msg, ok := h.drainRefusal(p.RunnerView(), repo, req.Selector, h.Tasks.placing(taskIDHex, creator), resolved, oneshot); ok {
			h.Tasks.MarkFailed(taskIDHex, "runner_draining")
			resp, body := errResp(protocol.OpenInteractiveStatus_RunnerDraining)
			resp.SetErrorMsg([]byte(msg))
			return resp, body
		}
		h.Tasks.MarkFailed(taskIDHex, "runner_busy")
		return errResp(protocol.OpenInteractiveStatus_RunnerBusy)
	}
	h.Tasks.Assign(taskIDHex, runner.Identity, runner.Host(), "", workModeOf(runner, repo), runner.SkillsInjected)

	// From here the session start is shared with Tick's placement of a
	// queued background task (A-D12): startSession.
	var x11 *protocol.X11Forward
	if req.X11Enabled() {
		x11 = req.X11()
	}
	var rows, cols uint16
	if r, c := req.InitialRows(), req.InitialCols(); r != nil && c != nil {
		rows, cols = *r, *c
	}
	tuiStream, st, msg := h.startSession(sessionStart{
		TaskIDHex: taskIDHex, Runner: runner, Profile: resolved, Repo: repo, Args: args,
		ResumeConversation: req.ResumeConversation(), EventStream: kind == protocol.TaskKind_Stream,
		Detached: req.Detached(), Rows: rows, Cols: cols, X11: x11, TUIConn: tuiConn, Prompt: prompt,
		Oneshot: oneshot, NoPTY: noPTY, Seat: seat,
	})
	if st != protocol.OpenInteractiveStatus_Ok {
		resp, cands := errResp(st)
		if msg != "" {
			resp.SetErrorMsg([]byte(msg))
		}
		return resp, cands
	}

	resp := protocol.OpenInteractiveResponse{Status: protocol.OpenInteractiveStatus_Ok, TaskId: tid}
	if tuiStream != nil {
		resp.SetAttached(true)
		resp.SetStreamId(uint64(tuiStream.ID()))
	}
	resp.SetErrorMsg([]byte(authority.UnrestorableWarning(grant.Unrestorable)))
	return resp, nil
}

// afterMuxStopped cleans up task and registry state once an interactive
// session's mux has stopped (runner EOF or Stop()), but only if the state we
// set is still in place: a TaskFinished that genuinely arrived first already
// moved the task terminal and the runner Idle, and must not be undone. Cancel
// is idempotent (skips terminal states) and UnbindTask is idempotent (no-op
// if the task slot is no longer present), so neither can clobber a fresh
// scheduler assignment.
//
// The slot is released only once the task is terminal. A Detached task whose
// mux died without a TaskFinished (runner death) must STAY in the runner's
// ActiveTasks so Registry.OnRemove can MarkFailed it "runner_disconnected" —
// unbinding it here would empty the OnRemove snapshot and strand the task in
// Detached forever. For a still-non-terminal task the slot is instead released
// by whichever event lands next: TaskFinished (Finish + UnbindTask in the
// runner_handler) or runner deregistration (the whole entry is deleted).
// sessionHooks is the hook set every SessionMux in this server gets.
//
// One constructor rather than a literal per creation site: re-adoption builds a
// mux too (rebindHeldSessions), and a second literal is how one of them ends up
// missing OnDetach or OnStop — a session that then never releases its registry
// entry, or never moves the task back to Detached.
func (h *TaskHandler) sessionHooks() SessionHooks {
	return SessionHooks{
		OnAttach: func(id string) { h.Tasks.MarkAttached(id, true) },
		OnDetach: func(id string) { _ = h.Tasks.SetDetached(id) },
		OnStop:   func(id string) { h.Sessions.Remove(id) },
		OnObservers: func(id string) {
			if h.OnSessionObservers != nil {
				h.OnSessionObservers(id)
			}
		},
		OnActivity: func(id string, busy bool, lo int64) {
			if h.OnSessionActivity != nil {
				h.OnSessionActivity(id, busy, lo)
			}
		},
	}
}

func (h *TaskHandler) afterMuxStopped(taskIDHex string, runnerID objproto.ConnectionID) {
	h.Sessions.Remove(taskIDHex) // defensive — handles race where OnStop fired before Sessions.Add
	if t, ok := h.Tasks.Get(taskIDHex); ok && t.Status == protocol.TaskStatus_Running {
		// The runner stream ended while the task still read Running: the
		// session is over without a cancel, so the process ended it.
		h.Tasks.Cancel(taskIDHex, protocol.EndReason_ProcessExit, protocol.TaskID{})
	}
	terminal := true
	if t, ok := h.Tasks.Get(taskIDHex); ok {
		switch t.Status {
		case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed, protocol.TaskStatus_Cancelled:
		default:
			terminal = false
		}
	}
	if terminal {
		h.Registry.UnbindTask(runnerID, taskIDHex)
		// The session is over: close its record (FinishRun is idempotent, and
		// the task's own end may already have done it).
		h.finishRecording(taskIDHex)
	}
	if h.OnChange != nil {
		h.OnChange()
	}
}

// handleAttachSession re-attaches a client to an existing interactive
// session identified by req.TaskId. It validates that the task exists, is
// interactive, is non-terminal, and has a live SessionMux.
// On success it allocates a new bidi stream toward the client and calls
// mux.Attach, which replays the ring buffer and resumes the splice.
func (h *TaskHandler) handleAttachSession(conn ConnHandle, p gate.Principal, target gate.TaskPermit, req *protocol.AttachSessionRequest) protocol.AttachSessionResponse {
	errResp := func(s protocol.AttachSessionStatus) protocol.AttachSessionResponse {
		return protocol.AttachSessionResponse{Status: s}
	}
	idHex := hex.EncodeToString(req.TaskId.Id[:])

	info, ok := taskFor(h, target)
	if !ok {
		slog.Warn("AttachSession: task_not_found", "task", idHex)
		return errResp(protocol.AttachSessionStatus_NotFound)
	}
	if !protocol.IsSessionKind(info.Kind) {
		return errResp(protocol.AttachSessionStatus_NotInteractive)
	}
	switch info.Status {
	case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed, protocol.TaskStatus_Cancelled:
		return errResp(protocol.AttachSessionStatus_AlreadyTerminal)
	}
	if h.Sessions == nil {
		slog.Error("AttachSession: handler missing Sessions registry")
		return errResp(protocol.AttachSessionStatus_InternalError)
	}
	mux := h.Sessions.Get(idHex)
	if mux == nil {
		return errResp(protocol.AttachSessionStatus_RunnerUnreachable)
	}

	if conn == nil {
		slog.Error("AttachSession: nil conn")
		return errResp(protocol.AttachSessionStatus_InternalError)
	}
	tuiStream := conn.CreateBidirectionalStream()
	if tuiStream == nil {
		slog.Error("AttachSession: open client stream failed", "task", idHex)
		return errResp(protocol.AttachSessionStatus_InternalError)
	}

	parentCtx := h.Ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	// Every mode replays what the client asked for (req.Replay, capped by
	// req.ReplayLimit): a monitoring grid pane isn't shipped ~1 MiB of
	// scrollback it will never render, and a client on a slow link can take
	// the screen alone.
	// exec_resize is orthogonal to the mode: it says this observer's
	// TerminalWindowSize frames are honoured rather than discarded. Resolved
	// here because this is the only point the principal is known — the frames
	// themselves carry no identity. A CONTROL attach needs no bit: owning the
	// PTY size is what control means.
	allowResize := p.ResizeAllowed(idHex)
	attach := mux.Attach
	switch req.Mode {
	case protocol.AttachMode_View:
		attach = func(ctx context.Context, s trsf.BidirectionalStream, r protocol.AttachReplay, limit uint32) (uint64, error) {
			return mux.AttachViewer(ctx, s, r, limit, allowResize)
		}
	case protocol.AttachMode_Cowrite:
		attach = func(ctx context.Context, s trsf.BidirectionalStream, r protocol.AttachReplay, limit uint32) (uint64, error) {
			return mux.AttachCoWriter(ctx, s, r, limit, allowResize)
		}
	}
	// replayBytes is the history actually replayed, which the client may print
	// ("replaying N bytes"); informational.
	replayBytes, err := attach(parentCtx, tuiStream, req.Replay, req.ReplayLimit)
	if err != nil {
		slog.Error("AttachSession: attach", "task", idHex, "mode", req.Mode, "err", err)
		_ = tuiStream.CloseBoth()
		return errResp(protocol.AttachSessionStatus_InternalError)
	}

	return protocol.AttachSessionResponse{
		Status:      protocol.AttachSessionStatus_Ok,
		StreamId:    uint64(tuiStream.ID()),
		ReplayBytes: replayBytes,
		// The client cannot interpret the stream without the kind (terminal
		// bytes vs neutral NDJSON), and it must come from here rather than
		// from ls/snapshot: an attach may be authorized for a caller whose
		// visibility shows nothing. Set only on Ok — the error responses
		// leave it zero, which decodes as oneshot (no attachable task is).
		Kind: info.Kind,
	}
}

// The tear-down-on-either-close variant lives in forward_splice.go as
// spliceBidiCounted: port forwarding was its only caller, and a forward's
// splice now also has a registration to count bytes against.
//
// spliceBidiHalfClose is a non-tear-down variant of that shape, for request /
// response patterns over a bidi stream — like file_transfer push (client EOFs
// → runner ACKs back) and pull / list_files (runner EOFs → client closes its
// idle send side). Both relays complete on natural EOF; the streams are
// CloseBoth'd only after both have returned.
//
// Use this when the application protocol on top of the stream guarantees that
// both directions will EOF on their own. When one side going away should kill
// the other, use spliceBidiCounted.
func spliceBidiHalfClose(a, b trsf.BidirectionalStream, taskIDHex string) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); relayBytes(a, b) }()
	go func() { defer wg.Done(); relayBytes(b, a) }()
	wg.Wait()
	_ = a.CloseBoth()
	_ = b.CloseBoth()
	slog.Info("file_transfer: splice ended", "task_id", taskIDHex)
}

// relayBytes copies bytes from src to dst, propagating EOF. Returns on the
// first read error or write error — a tear-down caller force-closes both
// streams once either direction returns, which unblocks the reverse relay.
// relayBytesCounted (forward_splice.go) is this loop plus a forward's
// accounting, and relayExecFrames (exec_splice.go) this loop plus an exec's;
// keep the three in step.
func relayBytes(src, dst trsf.BidirectionalStream) {
	for {
		data, eof, err := src.ReadDirect(64 * 1024)
		if err != nil {
			return
		}
		if len(data) > 0 {
			if werr := dst.AppendData(eof, data); werr != nil {
				return
			}
		} else if eof {
			_ = dst.AppendData(true)
		}
		if eof {
			return
		}
	}
}

// handleList streams the snapshot (runners + tasks) over a server-initiated
// trsf send-stream. The TaskControlResponse{List} carries only the stream
// id; the actual ListResultBody is encoded onto the stream so the response
// fits in any path MTU on UDP.
//
// Body is written synchronously (full payload already in memory). On
// stream-creation failure (test stub or non-streaming connection) the
// response carries StreamId=0; client treats
// that as an error.
// sessionMux returns the live SessionMux for a task, or nil (unknown task,
// session already ended, or Sessions not wired — some tests run without it).
func (h *TaskHandler) sessionMux(taskID string) *SessionMux {
	if h.Sessions == nil {
		return nil
	}
	return h.Sessions.Get(taskID)
}

// handleList's q.finished_limit bounds history, because with --task-retain
// unset nothing is forgotten and every client lists on a poll. Which rows it
// keeps is listRows -- or, when q names a task, listOneRow.
func (h *TaskHandler) handleList(conn ConnHandle, requestID uint32, p gate.Principal, q protocol.ListQuery) {
	respond := func(streamID uint64) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_List, RequestId: requestID}
		resp.SetList(protocol.ListResult{StreamId: streamID})
		out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
		conn.SendMessage(out) //nolint:errcheck
	}

	v, hop := p.Listing()
	// parentHex is the hop's id: the creator a row's actor or canceller may
	// name without being hidden.
	parentHex := hop.Task()
	one := q.TaskId.Id != ([16]byte{})
	var tasks []TaskEntry
	var omitted uint32
	if one {
		tasks, parentHex = h.listOneRow(q.TaskId, v, hop)
	} else {
		tasks, omitted = listRows(h.visibleTasks(v), func(string) bool { return true }, q.FinishedLimit)
	}
	// RUNNERS follow runner_view, not the visibility of tasks (runnersFor;
	// runner-view spec D1, D3), and a list withheld from a caller without it
	// says so (D7). A list naming one task carries none for anyone: the
	// question is that task.
	rv := p.RunnerView()
	var runnerInfos []protocol.RunnerInfo
	var runnerOrders []protocol.BuildOrder
	if !one {
		runnerInfos, runnerOrders = h.runnersAndOrdersFor(rv)
	}
	filteredTasks := tasks
	redactedHex := ""
	if one {
		// listOneRow already chose the row; parentHex now says whether it is
		// the parent, which is projected as in a full list.
		redactedHex = parentHex
	} else if parentHex != "" {
		// The one upward hop (gate.Principal.RedactedParent), outside what
		// the caller may see and so outside listRows. Prepended so the list
		// stays in creation order: a parent is older than its child.
		if p, ok := h.parentEntry(hop); ok {
			filteredTasks = append([]TaskEntry{p}, tasks...)
			redactedHex = parentHex
		}
	}
	taskInfos := make([]protocol.TaskInfo, len(filteredTasks))
	descendants := h.descendantsFor(v, hop)
	scheduleOf := h.schedulesFor(v, hop)
	issueOf := h.issuesFor(v, hop)
	children := h.childIndex()
	for i, t := range filteredTasks {
		taskInfos[i] = toTaskInfo(t, children)
		if sid, ok := scheduleOf[t.ID]; ok {
			taskInfos[i].SetSchedulePresent(true)
			taskInfos[i].SetScheduleId(scheduleIDFromHex(sid))
		}
		if iid, ok := issueOf[t.ID]; ok {
			taskInfos[i].SetIssuePresent(true)
			taskInfos[i].SetIssueId(issueIDFromHex(iid))
		}
		taskInfos[i].Descendants = descendants[t.ID]
		// Before the live-session enrichment below, never after: the parent row
		// keeps its live signals — busy/idle AND the observer counts, which the
		// enrichment writes after this runs — because that liveness is what the
		// hop is for. It loses only the stored fields.
		if t.ID == redactedHex {
			taskInfos[i] = parentRow(taskInfos[i])
		}
		// The actor of a row is withheld from a caller that cannot see it,
		// as every other fact about an unseen task is. The one-hop parent
		// counts as seen: its id is on its own redacted row already.
		if a := t.AuthorityActor; a.Id != ([16]byte{}) {
			if aHex := hex.EncodeToString(a.Id[:]); !v.Has(aHex) && aHex != parentHex {
				taskInfos[i].AuthorityActor = protocol.TaskID{}
				taskInfos[i].SetAuthorityActorHidden(true)
			}
		}
		// Who moved the parent link, by the same rule. The parent-hop row
		// carries none of it, so it has nothing to hide.
		if a := t.ParentChangedBy; a.Id != ([16]byte{}) && t.ID != redactedHex {
			if aHex := hex.EncodeToString(a.Id[:]); !v.Has(aHex) && aHex != parentHex {
				taskInfos[i].ParentChangedBy = protocol.TaskID{}
				taskInfos[i].SetParentChangedByHidden(true)
			}
		}
		// The selector a lacks_root names is a stored field: the parent-hop
		// row gets the zero one.
		waitSel := t.Selector
		if t.ID == redactedHex {
			waitSel = protocol.RunnerSelector{}
		}
		setWaitReason(&taskInfos[i], h.waitReasonFor(rv, t), waitSel)
		// Who cancelled a run, by the same rule.
		if c := t.CancelledBy; c.Id != ([16]byte{}) {
			if cHex := hex.EncodeToString(c.Id[:]); !v.Has(cHex) && cHex != parentHex {
				taskInfos[i].CancelledBy = protocol.TaskID{}
				taskInfos[i].SetCancelledByHidden(true)
			}
		}
		// Live-session enrichment: these are point-in-time reads of the
		// SessionMux, not stored task state (the mux is gone once the session
		// ends, and idleness of a dead session is meaningless).
		if mux := h.sessionMux(t.ID); mux != nil {
			if lo := mux.LastOutputUnixNano(); lo > 0 {
				taskInfos[i].LastOutputAt = uint64(lo)
				// Server-clock idle age: consumers use this instead of
				// now()-last_output_at so cross-host clock skew cannot
				// distort the busy/idle derivation.
				taskInfos[i].OutputIdleMs = uint64(time.Since(time.Unix(0, lo)) / time.Millisecond)
			}
			taskInfos[i].RingBufferBytes = uint64(mux.RingBufferLen())
			// The window title is live too, but it is content, not liveness:
			// this enrichment runs AFTER parentRow, so the parent
			// row must be skipped here or the redaction would be undone.
			taskInfos[i].SetLiveTerminal(mux.HasTerminal())
			taskInfos[i].SetRecording(mux.Recording())
			if t.ID != redactedHex {
				taskInfos[i].SetTitle([]byte(mux.Title()))
			}
			// The program's own report: its state and kind are liveness and
			// reach the parent-hop row too; its msg is content, like the title.
			pst, pkind, pmsg := mux.Program()
			taskInfos[i].ProgramState = pst
			taskInfos[i].ProgramKind = pkind
			if t.ID != redactedHex {
				taskInfos[i].SetProgramMsg([]byte(pmsg))
			}
			// Observers, split by kind. Read here rather than stored because
			// they describe who is watching RIGHT NOW; a terminal task's
			// observer set is not a fact that outlives its session.
			v, cw := mux.ObserverCounts()
			taskInfos[i].Viewers = uint16(v)
			taskInfos[i].Cowriters = uint16(cw)
		}
		// Out-of-band execs running in this task's worktree. Read from the
		// registry rather than stored, for the same reason as the observer
		// counts — and OUTSIDE the sessionMux branch, because an exec needs no
		// live session: a task that ended dirty keeps its worktree and can be
		// exec'd into long after its mux is gone.
		taskInfos[i].ExecCount = h.execCountFor(v, hop, t.ID)
	}
	var body protocol.ListResultBody
	body.SetRunners(runnerInfos)
	body.SetTasks(taskInfos)
	body.FinishedOmitted = omitted
	body.SetRunnersWithheld(!one && rv.None())
	// By the grant alone, whether or not a runner was left out: the caller is
	// not to learn from it that one is connected.
	body.SetRunnersLimited(!one && rv.Limited())
	// The server's own machine is none of the runners a condition names, so
	// it goes only to a caller shown every runner, and not on a list naming
	// one task, which carries no runners.
	if !one && rv.All() {
		setServerHostStats(&body, h.ServerHostStats, time.Now())
		// Its maintenance operations and their records, to the same callers.
		if h.ServerMaint != nil {
			body.SetServerMaintenancePresent(true)
			body.SetServerMaintenance(h.ServerMaint.info())
		}
	}
	if !one && !rv.None() {
		// Its build, so the server row has a rev= as a runner row does.
		var b protocol.RunnerBuild
		b.SetRevision([]byte(h.ServerRevision))
		b.SetDirty(h.ServerDirty)
		body.SetServerBuildPresent(true)
		body.SetServerBuild(b)
		// Each build's place in the history, at the end of the body: the
		// server's and one per runner row, in the rows' order.
		body.SetBuildOrdersPresent(true)
		body.SetServerBuildOrder(h.ServerOrder)
		body.SetRunnerBuildOrders(runnerOrders)
	}

	bodyBytes, err := body.EncodeCopy(nil)
	if err != nil {
		slog.Error("List: encode body failed", "err", err)
		respond(0)
		return
	}

	stream := conn.CreateSendStream()
	if stream == nil {
		respond(0)
		return
	}
	if werr := stream.AppendData(false, bodyBytes); werr != nil {
		slog.Warn("List: stream write failed", "err", werr)
		respond(0)
		return
	}
	if werr := stream.AppendData(true); werr != nil {
		slog.Warn("List: stream EOF failed", "err", werr)
		respond(0)
		return
	}
	respond(uint64(stream.ID()))
}

// handleListConns streams the live-connection snapshot over a server-initiated
// trsf send-stream. Mirrors handleList: the TaskControlResponse{ListConns}
// carries only the stream id; the actual ConnListResultBody is encoded onto the
// stream so the response fits in any path MTU.
//
// Gating is the caller's visible set, as for ls and the conns.status stream:
// an operator or a global-visibility caller gets the full set; a confined
// caller gets the connections of the tasks it can see.
//
// When ConnListFn is nil (test stubs that don't wire the server), the response
// carries StreamId=0 (client treats as error).
func (h *TaskHandler) handleListConns(conn ConnHandle, requestID uint32, p gate.Principal) {
	respond := func(streamID uint64) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ListConns, RequestId: requestID}
		resp.SetListConns(protocol.ConnListResult{StreamId: streamID})
		out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
		conn.SendMessage(out) //nolint:errcheck
	}

	if h.ConnListFn == nil {
		respond(0)
		return
	}

	// Connection visibility is a PROJECTION of task visibility for every row
	// but a runner's: connInfoFor shows such a row only when the conn's
	// principal task is in the caller's visible set, and a row carries its
	// PrincipalTask, so "visible conn, invisible task" is not a state the data
	// can hold. A runner's row has no principal task and follows runner_view
	// instead (runner-view spec §5.2). A connection with no identity, or a
	// principal no longer live, holds nothing and sees no connection.
	conns := h.ConnListFn(connViewOf(p))

	var body protocol.ConnListResultBody
	body.SetConns(conns)

	bodyBytes, err := body.EncodeCopy(nil)
	if err != nil {
		slog.Error("ListConns: encode body failed", "err", err)
		respond(0)
		return
	}

	stream := conn.CreateSendStream()
	if stream == nil {
		respond(0)
		return
	}
	if werr := stream.AppendData(false, bodyBytes); werr != nil {
		slog.Warn("ListConns: stream write failed", "err", werr)
		respond(0)
		return
	}
	if werr := stream.AppendData(true); werr != nil {
		slog.Warn("ListConns: stream EOF failed", "err", werr)
		respond(0)
		return
	}
	respond(uint64(stream.ID()))
}

// writeStreamAll writes p to s as a single non-EOF AppendData call.
// The caller is responsible for signalling EOF (e.g. via s.Close() or
// AppendData(true)). This is the canonical write helper reused by any
// handler that streams pre-assembled byte slices (handleRecord's entry
// writes).
func writeStreamAll(s trsf.SendStream, p []byte) error {
	return s.AppendData(false, p)
}

// toRunnerInfo converts a RunnerEntry value snapshot to the wire-format RunnerInfo.
// NOTE: RunnerInfo.Id is filled with an IPv4 placeholder; the real objproto.ConnectionID
// → protocol.RunnerID round-trip is deferred to a later task (CLI-side display will not show
// the runner identity precisely, but server-internal logic uses RunnerEntry.ID directly).
func toRunnerInfo(r RunnerEntry) protocol.RunnerInfo {
	return toRunnerInfoAt(r, time.Now())
}

// toRunnerInfoAt is toRunnerInfo with the clock the host-stats age is
// measured against.
func toRunnerInfoAt(r RunnerEntry, now time.Time) protocol.RunnerInfo {
	info := protocol.RunnerInfo{
		Status:           r.Status(),
		MaxTasks:         uint16(r.MaxTasks),
		ConnectedAt:      uint64(r.ConnectedAt.UnixNano()),
		LastTaskActivity: uint64(r.LastTaskActivity.UnixNano()),
	}
	info.SetHostname([]byte(r.Hostname))
	info.SetGoos([]byte(r.GOOS))
	info.SetAgentBin([]byte(r.AgentBin))
	// Echo the advertised profile set so operator surfaces (TUI/WebUI agent
	// pickers, CLI list) can offer every selectable profile — not just the
	// default AgentBin. Without this the pickers only ever show the default.
	profs := make([]protocol.AgentProfileName, len(r.AgentProfiles))
	for i, p := range r.AgentProfiles {
		var ap protocol.AgentProfileName
		ap.SetName([]byte(p))
		profs[i] = ap
	}
	info.SetAgentProfiles(profs)
	info.SetSkillsInjected(r.SkillsInjected)
	info.SetEditRoots(r.EditRoots)
	info.SetRemoteEdit(r.RemoteEdit)
	copy(info.Key[:], r.Key)
	info.Id = r.Identity
	info.Link = r.Link
	info.LinkRecord = r.LinkRecord
	info.LinkVia = r.LinkVia
	info.SetLinkTarget([]byte(r.LinkTarget))
	info.SetBound(r.boundTaskIDs())
	// WHERE it is reached, which id used to answer by being an address.
	info.Cid = protocol.ConnIDFromObjproto(r.Conn.ConnectionID())

	// Populate AllowedRoots.
	roots := make([]protocol.AllowedRoot, len(r.AllowedRoots))
	for i, root := range r.AllowedRoots {
		var ar protocol.AllowedRoot
		ar.SetPath([]byte(root))
		roots[i] = ar
	}
	info.SetAllowedRoots(roots)
	if r.RootModes != nil {
		info.SetRootModesPresent(true)
		info.SetRootModes(r.RootModes)
	}
	if r.RootsFileError != "" {
		info.SetRootsFileErrorPresent(true)
		info.SetRootsFileError([]byte(r.RootsFileError))
	}
	if r.AgentsFileError != "" {
		info.SetAgentsFileErrorPresent(true)
		info.SetAgentsFileError([]byte(r.AgentsFileError))
	}
	if r.Build != nil {
		info.SetBuildReported(true)
		info.SetBuild(*r.Build)
	}
	if r.HostStats != nil {
		info.SetHostStatsPresent(true)
		info.SetHostStats(*r.HostStats)
		info.SetHostStatsAgeMs(ageMs(now, r.HostStatsAt))
		// Shown with that reading, under its age: one the runner stopped
		// sending while the readings go on is no longer this machine's.
		if r.HostCPU != nil && r.HostStatsAt.Sub(r.HostCPUAt) <= hostCPUKeptBeside {
			info.SetHostCpuUsagePresent(true)
			info.SetHostCpuUsage(*r.HostCPU)
		}
	}

	// Populate ActiveTasks.
	activeTasks := make([]protocol.ActiveTaskRef, 0, len(r.ActiveTasks))
	for taskID := range r.ActiveTasks {
		var ref protocol.ActiveTaskRef
		raw, _ := hex.DecodeString(taskID)
		copy(ref.TaskId.Id[:], raw)
		activeTasks = append(activeTasks, ref)
	}
	info.ActiveTasksLen = uint16(len(activeTasks))
	info.ActiveTasks = activeTasks

	return info
}

// toTaskInfo converts a TaskEntry value snapshot to the wire-format TaskInfo.
// NOTE: TaskInfo.AssignedTo is filled with an IPv4 placeholder for the same reason
// as RunnerInfo.Id — the real round-trip is deferred (see comment in toRunnerInfo).
//
// children is the live creator index: action_overlap (grant conditions spec,
// § Surfaces) compares target sets, which subtree bases resolve through it.
func toTaskInfo(t TaskEntry, children map[string][]string) protocol.TaskInfo {
	var tid protocol.TaskID
	raw, _ := hex.DecodeString(t.ID)
	copy(tid.Id[:], raw)

	info := protocol.TaskInfo{
		Id: tid,
		// Stored, not live: the hold deadline belongs to the server that
		// arranged the hold and reached this one through the WAL, which is
		// exactly why a client cannot derive it. Zero for any task that is
		// not Held.
		HoldDeadlineNs: uint64(t.HoldDeadline),
		Status:         t.Status,
		Kind:           t.Kind,
		Origin:         t.Origin,
		ResumedBy:      t.ResumedBy,
		CreatorTaskId:  t.CreatorTaskID,
		Capabilities:   t.Capabilities,
		Scope:          t.Scope.ToWire(),
		Overrides:      t.Scope.OverridesToWire(),
		DelegateCaps:   t.DelegateCaps,
		DelegateScope:  t.DelegateScope.ToWire(),
		SpawnDepth:     t.SpawnDepth,
		MaxDescendants: t.MaxDescendants,
		OverridesLen:   uint8(len(t.Scope.Overrides)),
		CreatedAt:      uint64(t.CreatedAt.UnixNano()),
	}
	// The bodies of the conditioned overrides (grant conditions C6): TaskInfo
	// travels on the list stream, never in a datagram.
	info.SetGrantConditions(t.Scope.ConditionsToWire())
	info.ActionOverlap = authority.ActionOverlap(t.ID, t.Capabilities, t.Scope, children)
	info.SetRepoPath([]byte(t.RepoPath))
	info.SetWorktreeDir([]byte(t.WorktreeDir))
	info.SetPrompt([]byte(t.Prompt))
	info.SetErrorMessage([]byte(t.ErrorMsg))
	// The resolved agent profile this task ran under (latest per-open value);
	// without this, operator surfaces fall back to the runner's default AgentBin
	// and never show that a task was resumed under a different agent.
	info.SetAgentProfile([]byte(t.AgentProfile))
	// The current run's per-task agent args, for a front-end resuming with
	// them (specs/2026-11-29-resume-agent-args-design.md); a plain resume still reuses none.
	info.ExtraArgs = protocol.AgentArgsFromStrings(t.ExtraArgs)
	info.AssignedTo = t.AssignedTo

	if t.StartedAt != nil {
		info.StartedAt = uint64(t.StartedAt.UnixNano())
	}
	if t.EndedAt != nil {
		info.EndedAt = uint64(t.EndedAt.UnixNano())
	}
	if t.ExitCode != nil {
		info.ExitCode = *t.ExitCode
	}
	// Detach/reattach fields.
	info.SetIsAttached(t.IsAttached)
	// Carried on the task, not derived from RunnerInfo by the client: a
	// confined caller receives zero runners from handleList, so a
	// runner-side lookup is unavailable to exactly the callers that need it.
	info.SetSkillsInjected(t.SkillsInjected)
	// The current run's child has no PTY (A-D33): per run.
	info.SetNoPty(t.NoPTY)
	info.RingBufferBytes = t.RingBufferBytes
	info.SetProgress([]byte(t.Progress))
	info.ProgressAt = uint64(t.ProgressAt)
	info.ProgressAgeMs = progressAgeMs(t.ProgressAt)
	info.Lifecycle = t.Lifecycle
	info.LifecycleAt = uint64(t.LifecycleAt)
	info.LifecycleAgeMs = progressAgeMs(t.LifecycleAt)
	info.RunMode = t.RunMode
	info.EndReason = t.EndReason
	info.CancelledBy = t.CancelledBy
	info.DeadlineNs = uint64(t.DeadlineAt)
	info.DeadlineRemainingMs = remainingMs(t.DeadlineAt)
	info.QueueDeadlineNs = uint64(t.QueueDeadlineAt)
	info.Conditions = t.Cond.Wire()
	info.Run = t.Run
	info.AuthoritySource = t.AuthoritySource
	info.AuthorityActor = t.AuthorityActor
	if !t.AuthorityAt.IsZero() {
		info.AuthorityAt = uint64(t.AuthorityAt.UnixNano())
		// Server clock, as progress_age_ms: a client never subtracts.
		info.AuthorityAgeMs = progressAgeMs(t.AuthorityAt.UnixNano())
	}
	// Who last moved the parent link and when (set_parent), apart from the
	// authority record above: a move grants nothing.
	info.ParentChangedBy = t.ParentChangedBy
	if !t.ParentChangedAt.IsZero() {
		info.ParentChangedAt = uint64(t.ParentChangedAt.UnixNano())
		info.ParentChangedAgeMs = progressAgeMs(t.ParentChangedAt.UnixNano())
	}
	// Credential tasks (credential-tasks D7, D20); zero on any other kind.
	info.CredentialExpiresAt = unixNano(t.ExpiresAt)
	info.CredentialLastUsedAt = unixNano(t.LastUsedAt)
	info.SetName([]byte(t.Name))
	info.ExecRunPlace = t.ExecRunPlace
	info.Usage = usageInfo(&t)
	info.Owner = t.Owner
	info.SetIsUser(t.IsUser)
	return info
}

// parentRow is the row of the single upward hop a confined caller gets in
// `ls` / `session ls` (gate.Principal.RedactedParent): identity, lifecycle and
// liveness, built from the fields named below and nothing else. A TaskInfo
// field added later is absent from this row until it is named here (authz
// gate spec §5.6, B3); the row is never begun from a copy of full. It leaves
// out exactly the fields that say WHERE the task runs and WHAT it was told
// to do:
//
//   - RepoPath / WorktreeDir — filesystem paths outside the caller's sandbox
//   - AssignedTo — runner identity, which the RUNNERS gate in handleList
//     already withholds from this same caller
//   - Prompt / ErrorMessage / AgentProfile / ExtraArgs — task content
//     (ErrorMsg routinely embeds paths, and so can an --agent-arg)
//   - SkillsInjected — a property of the parent's RUNNER, left out for the
//     same reason as AssignedTo. A confined caller reads this bit off the
//     tasks in its own scope, which arrive whole; the upward hop exists to
//     show that a creator exists and how it is doing, not how it was launched.
//   - Progress / Title — what the parent says it is doing and what its
//     program titled itself are as much "what it was told to do" as the
//     prompt.
//   - Usage — how much the parent worked is not the child's to know; it reads
//     withheld, so that it is not taken for "none reported".
//   - ExecRunPlace — whether the parent runs in a sandbox is how it was
//     launched, left out with AgentProfile. The row says withheld rather
//     than the zero value, which would read "its runner reported nothing".
//
// Capabilities, CreatorTaskId, the origin kinds and the timestamps stay.
// Spawn-time attenuation guarantees caps_parent ⊇ caps_self for links Create
// made (an operator set_parent can re-point the link afterwards, so the
// superset relation is not an invariant of the CURRENT parent). The disclosure
// argument is unaffected either way: seeing the exact bitmask was always
// strictly more information than the superset relation implied, and a subset
// bitmask is not a larger disclosure than a superset one. Zeroing it would
// instead make the row read as "caps: none" (cli.CapsLabel), which is not
// redaction but a false claim. Same reason for CreatorTaskId: a zeroed one
// reads as "operator-created". An absent string field is honestly absent; a
// zeroed enum is a different statement. Lifecycle stays: whether the parent
// is working or waiting on a human is liveness, like output_idle_ms, not
// content.
func parentRow(full protocol.TaskInfo) protocol.TaskInfo {
	var row protocol.TaskInfo
	row.Id = full.Id
	row.Status = full.Status
	row.Kind = full.Kind
	row.Origin = full.Origin
	row.ResumedBy = full.ResumedBy
	row.CreatorTaskId = full.CreatorTaskId
	row.Capabilities = full.Capabilities
	row.CreatedAt = full.CreatedAt
	row.StartedAt = full.StartedAt
	row.ExecRunPlace = protocol.ExecRunPlace_Withheld
	row.Usage.Status = protocol.TaskUsageStatus_Withheld
	row.EndedAt = full.EndedAt
	row.ExitCode = full.ExitCode
	row.SetIsAttached(full.IsAttached())
	row.SetLiveTerminal(full.LiveTerminal())
	row.SetAuthorityActorHidden(full.AuthorityActorHidden())
	// The flag byte it shares with the hidden-actor bit, so the byte is kept;
	// the move itself (who, when) is another task's stored field and is left
	// out, like the progress line.
	row.SetParentChangedByHidden(full.ParentChangedByHidden())
	row.SetCancelledByHidden(full.CancelledByHidden())
	row.SetRecording(full.Recording())
	row.SetReservedOneshot(full.ReservedOneshot())
	row.SetNoPty(full.NoPty())
	row.RingBufferBytes = full.RingBufferBytes
	row.LastOutputAt = full.LastOutputAt
	row.OutputIdleMs = full.OutputIdleMs
	row.Scope = full.Scope
	row.SetOverrides(full.Overrides)
	row.Viewers = full.Viewers
	row.Cowriters = full.Cowriters
	row.ExecCount = full.ExecCount
	row.HoldDeadlineNs = full.HoldDeadlineNs
	row.Lifecycle = full.Lifecycle
	row.LifecycleAt = full.LifecycleAt
	row.LifecycleAgeMs = full.LifecycleAgeMs
	row.ProgramState = full.ProgramState
	row.ProgramKind = full.ProgramKind
	// The program's msg is content like the title, but handleList fills it
	// after this runs and skips the parent row there; it is copied so that a
	// row given one keeps today's bytes.
	row.SetProgramMsg(full.ProgramMsg)
	row.AuthoritySource = full.AuthoritySource
	row.AuthorityActor = full.AuthorityActor
	row.AuthorityAt = full.AuthorityAt
	row.AuthorityAgeMs = full.AuthorityAgeMs
	row.DelegateCaps = full.DelegateCaps
	row.DelegateScope = full.DelegateScope
	row.SpawnDepth = full.SpawnDepth
	row.MaxDescendants = full.MaxDescendants
	row.Descendants = full.Descendants
	row.RunMode = full.RunMode
	row.EndReason = full.EndReason
	row.CancelledBy = full.CancelledBy
	row.DeadlineNs = full.DeadlineNs
	row.DeadlineRemainingMs = full.DeadlineRemainingMs
	row.QueueDeadlineNs = full.QueueDeadlineNs
	setWaitReason(&row, full.WaitReason, protocol.RunnerSelector{})
	row.Conditions = full.Conditions
	row.Run = full.Run
	row.SetSchedulePresent(full.SchedulePresent())
	if id := full.ScheduleId(); id != nil {
		row.SetScheduleId(*id)
	}
	// The issue binding rides with the schedule's: a fact about how the row's
	// own task started. The id opens nothing by itself, every issue verb
	// checks the caller's reach (issue tracker D21).
	row.SetIssuePresent(full.IssuePresent())
	if id := full.IssueId(); id != nil {
		row.SetIssueId(*id)
	}
	row.SetReserved(full.Reserved())
	row.CredentialExpiresAt = full.CredentialExpiresAt
	row.CredentialLastUsedAt = full.CredentialLastUsedAt
	row.SetName(full.Name)
	// The caller has the same owner, and names it by this row when the creator
	// is the user.
	row.Owner = full.Owner
	row.SetIsUser(full.IsUser())
	row.SetReservedUser(full.ReservedUser())
	row.SetGrantConditions(full.GrantConditions)
	row.ActionOverlap = full.ActionOverlap
	return row
}

// notifyWorkerInfo is the sender identity of a notify, derived from what the
// server already knows about the connection rather than from the request:
// the principal names the task, the board identity (validated against the
// auth ticket) names the runner, the registry entry of the task's assigned
// runner supplies the hostname from that runner's own hello, and the store
// supplies the repo. The agent hello's hostname is NOT used — the client fills
// it from HARNESS_HOSTNAME and nothing checks it. false for a connection with
// no principal (an operator), whose notify is external.
func (h *TaskHandler) notifyWorkerInfo(conn ConnHandle, p gate.Principal) (protocol.WorkerInfo, bool) {
	pid := p.Actor()
	if pid.Id == ([16]byte{}) {
		return protocol.WorkerInfo{}, false
	}
	taskHex := hex.EncodeToString(pid.Id[:])
	var w protocol.WorkerInfo
	w.SetTaskId([]byte(taskHex))
	if st := h.boardState(conn); st != nil {
		rid, _, _, _ := st.Identity()
		w.SetRunnerId([]byte(rid.Hex()))
	}
	if t, ok := h.ownTask(p); ok {
		w.SetRepo([]byte(t.RepoPath))
		if e, ok := h.ownRunner(p, t); ok {
			w.SetHostname([]byte(e.Hostname))
		}
	}
	return w, true
}

// handleNotify reads a notify's body from its payload stream, refuses it
// past the limits (too_long) or unreadable (bad_body) with nothing delivered,
// and otherwise runs both legs: the live leg (OnNotify → ring + topic) and the
// egress leg (NotifyHook exec), then replies with the resulting NotifyStatus.
// accepted = hook launched; no_hook = egress disabled (live leg still ran);
// spawn_failed = hook failed to start.
func (h *TaskHandler) handleNotify(conn ConnHandle, p gate.Principal, req *protocol.TaskControlRequest) {
	nr := req.Notify()
	if nr == nil {
		slog.Error("TaskHandler: Notify variant is nil")
		return
	}
	respond := func(status protocol.NotifyStatus) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_Notify, RequestId: req.Header.RequestId}
		resp.SetNotify(protocol.NotifyResponse{Status: status})
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	cid := conn.ConnectionID()
	raw, err := readAgentPayloadStream(conn, nr.PayloadStreamId, protocol.NotifyBodyMax)
	if err != nil {
		slog.Warn("notify: body", "cid", cid, "err", err)
		if errors.Is(err, errPayloadTooLarge) {
			respond(protocol.NotifyStatus_TooLong)
		} else {
			respond(protocol.NotifyStatus_BadBody)
		}
		return
	}
	var body protocol.NotifyBody
	if err := body.DecodeExactCopy(raw); err != nil {
		slog.Warn("notify: body decode", "cid", cid, "err", err)
		respond(protocol.NotifyStatus_BadBody)
		return
	}
	if st, field, n := protocol.CheckNotifyBody(body.Title, body.Text); st != protocol.NotifyStatus_Accepted {
		slog.Info("notify refused", "cid", cid, "status", st.String(), "field", field, "characters", n)
		respond(st)
		return
	}
	ck := h.lookupCaller(cid)

	ts := time.Now().Unix()
	ev := protocol.NotifyEvent{
		Ts:       uint64(ts),
		Client:   ck,
		Level:    nr.Level,
		Origin:   protocol.NotifyOrigin_External,
		TitleLen: body.TitleLen,
		Title:    body.Title,
		TextLen:  body.TextLen,
		Text:     body.Text,
	}
	w, isWorker := h.notifyWorkerInfo(conn, p)
	if isWorker {
		ev.Origin = protocol.NotifyOrigin_Worker
		ev.SetWorker(w)
	}

	if h.OnNotify != nil {
		ev = h.OnNotify(actorHex(p), ev)
	}

	payload := notifyHookPayload{
		Level:  nr.Level.String(),
		Origin: ev.Origin.String(),
		Title:  string(body.Title),
		Text:   string(body.Text),
		ConnID: cid.String(),
		Ts:     ts,
	}
	if isWorker {
		payload.TaskID = string(w.TaskId)
		payload.RunnerID = string(w.RunnerId)
		payload.Repo = string(w.Repo)
		payload.Hostname = string(w.Hostname)
	}
	respond(runNotifyHook(h.NotifyHook, payload.withIdentity(ev)))
}

// interactiveKind validates the TaskKind an open-interactive request asks for:
// oneshot, interactive or stream are permitted; anything else (credential, or
// an unknown value) reports ok=false.
func interactiveKind(req *protocol.OpenInteractiveRequest) (protocol.TaskKind, bool) {
	if !protocol.IsSessionKind(req.Kind) {
		return req.Kind, false
	}
	return req.Kind, true
}
