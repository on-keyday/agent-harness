package server

import (
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/buildinfo"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/datadir"
	"github.com/on-keyday/agent-harness/hostlog"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/pubsub"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/agent-harness/topics"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
	"github.com/on-keyday/objtrsf/trsf"
)

// Config holds the configuration for a Server instance.
type Config struct {
	Addr          string        // host:port for the WebSocket listener; empty disables the WS leg (UDPAddr must then be set)
	UDPAddr       string        // host:port for the UDP listener; empty disables the UDP leg. Combine with Addr for ws+udp dualstack.
	VsockPort     uint32        // AF_VSOCK port to accept on from any CID (Linux); 0 disables the vsock leg. Combines with the others.
	TLS           *tls.Config   // non-nil: the WS/WebUI listener serves wss:// and https:// with it; nil: plaintext
	DataDir       string        // reserved for WAL/log persistence (Tasks 2.8 / 2.9 / 2.9b)
	TaskRetention time.Duration // if > 0, terminal tasks older than this are pruned at startup and every hour
	PruneInterval time.Duration // overrides the default 1h prune cadence (only used when TaskRetention > 0)
	Logger        *slog.Logger
	// HostLog reads the server's process log for `server log` (pillar C).
	HostLog *hostlog.Reader

	// HoldWindow is how long a runner keeps a held task's child alive with no
	// server, i.e. how long this server's successor has to come back and
	// re-adopt it. Zero disables holding entirely and leaves the pre-change
	// behaviour: a deliberate shutdown kills every task like a crash does.
	//
	// Non-zero by DEFAULT (see defaultHoldWindow), and that default is
	// load-bearing rather than a preference: the deployed restart procedure
	// replays the running process's argv, so a flag nobody has typed yet can
	// only take effect through its default.
	HoldWindow time.Duration
	// HoldAckTimeout bounds the wait for every runner's ack. It is squeezed
	// from both sides — a UDP ack may need a retransmit, and the whole
	// sequence sits inside daemon_down's hard-kill window — so it is short
	// and a runner that misses it simply holds nothing.
	HoldAckTimeout time.Duration

	// OperatorPSK is the secret operator-surface connections (kind=cli/tui/
	// webui) must prove via the binder. It is NEVER injected into agent task
	// environments, so an in-task agent cannot announce an operator kind and be
	// treated as operator (Capability_All). Empty = operator surfaces prove
	// nothing; server.Run logs a loud startup warning in that case, because
	// without it a confined task can escalate to operator by dropping its ticket.
	OperatorPSK []byte

	// RunnerKeys is the set of runner keys that may register under
	// AuthRole.runner (harness-server loads <data-dir>/runner-keys.json).
	// nil → New starts an empty in-memory set.
	RunnerKeys *RunnerKeyStore

	// Actions is the set of server-defined actions (harness-server loads
	// <data-dir>/actions.json). nil → New starts an empty in-memory set.
	Actions *ActionStore

	// OIDC is the identity providers users may log in through, and the logins
	// made (harness-server loads <data-dir>/oidc.json). nil → New starts an
	// empty in-memory one.
	OIDC *OIDCStore

	// Schedules is the set of cron schedules (harness-server loads
	// <data-dir>/schedules.json). nil → New starts an empty in-memory set.
	Schedules *ScheduleStore

	// Issues is the set of issues (harness-server loads <data-dir>/issues.json).
	// nil → New starts an empty in-memory set.
	Issues *IssueStore

	// CapsRequests is the caps-request list (harness-server loads
	// <data-dir>/caps_requests.json). nil → New starts an empty in-memory one.
	CapsRequests *CapsRequestStore

	// Workspaces is the set of server-kept workspace copies (harness-server
	// loads <data-dir>/workspaces.json). nil → New starts an empty in-memory set.
	Workspaces *WorkspaceStore

	// RunnerDials is the set of runners this server keeps dialing
	// (harness-server loads <data-dir>/runner-dials.json). nil → New starts an
	// empty in-memory set.
	RunnerDials *RunnerDialStore

	// ServerKey signs every PskAuthResponse (spec 2026-10-11 server signature
	// auth). nil → New generates an ephemeral one, so a server always signs;
	// harness-server passes the persistent key from <data-dir>/server-key.
	ServerKey ed25519.PrivateKey

	// WebUIFS, when non-nil, causes server.Run to register handlers on its
	// internal mux for "/" (serving "<root>/index.html") and "/static/" (serving
	// the directory tree). The fs.FS is expected to have index.html at its
	// root and static/* below. Typically supplied via //go:embed from
	// cmd/harness-server.
	WebUIFS fs.FS

	// WebUINoCache, when true, makes the server send `Cache-Control: no-cache`
	// on every WebUI response (index.html + static/*). Set by the --webui-dir
	// hot-reload path: without it browsers heuristically cache main.js /
	// main.wasm (http.FileServer sets Last-Modified but no Cache-Control) and
	// serve a stale copy that mismatches a freshly-edited index.html — which
	// silently breaks handlers wired to elements that moved/renamed. Leave
	// false for embedded assets (they change only on redeploy + restart).
	WebUINoCache bool

	// DetachRingBufferSize is the byte capacity of the per-session scrollback
	// ring buffer for detachable sessions. 0 means use the TaskHandler default
	// (1 MiB).
	DetachRingBufferSize int64

	// Record configures PTY records (pillar A spec, A1). Records live under
	// <DataDir>/records; with no DataDir there are none.
	Record RecordSettings

	// NotifyHook, when non-empty, is an executable invoked once per notify
	// request: stdin receives a JSON payload, env carries HARNESS_NOTIFY_*.
	// Empty disables the egress leg (notify still records to the ring + topic).
	// Invoked directly (no shell) — text is on stdin, never an argument.
	NotifyHook string
}

// Server wires all components together and manages the main accept loop.
type Server struct {
	cfg Config
	// wsTargets resolves the named addresses of dial records' URL
	// candidates for the WebSocket leg; nil without one (no Addr).
	wsTargets     *transport.WebSocketTargets
	registry      *Registry
	tasks         *TaskStore
	sessions      *SessionRegistry
	pubsub        *pubsub.PubSub
	scheduler     *Scheduler
	runnerHandler *RunnerHandler
	taskHandler   *TaskHandler
	dispatcher    *Dispatcher
	// dials keeps the dial records' runners connected; started by serve
	// after WAL replay.
	dials      *dialManager
	notifyRing *notifyRing

	// sched is the schedule firing machinery (server/schedule_fire.go).
	sched scheduleRuntime
	iss   issueRuntime

	// Board is the agentboard instance, wired in by the server binary (Task 9).
	// When nil, agent_message payloads are ignored silently.
	Board *agentboard.Board

	agentConnsMu sync.Mutex
	agentConns   map[objproto.ConnectionID]*agentConn

	// activeConnsMu / activeConns track every live wrapped connection so a
	// debug dump (DumpTrsfState, via SIGUSR1) can report each transport's trsf
	// internal state. Debug aid only.
	activeConnsMu sync.Mutex
	activeConns   map[objproto.ConnectionID]streamingConn

	// authFailures counts refused handshakes into the log.
	authFailures *authFailures

	// holdRespCh correlates a runner's hold ack with the shutdown sequence
	// waiting for it, keyed by the runner IDENTITY: one hold goes to every
	// registered runner and each answers exactly once, so the identity already
	// is the correlation key and no request id is needed.
	holdRespMu sync.Mutex
	holdRespCh map[string]chan protocol.HoldTasksAck
	// holdPending: a streamed ack's announcement, same key (deliverHoldTasksAckPending).
	holdPending map[string]chan struct{}

	// stopAccepting closes the listeners without touching live connections.
	// The hold sequence calls it the moment it has its acks, and that timing
	// is load-bearing: a runner whose link drops mid-sequence reconnects
	// within its first backoff (500ms), and if this server is still listening
	// it will register that runner, run re-adoption against a store it is
	// about to abandon, and answer with an accepted list the runner then acts
	// on — killing exactly the children it just promised to keep. Closing the
	// door first makes the reconnect fail and retry until the NEXT server is
	// up, which is the only server that can honour the report.
	stopAcceptingMu   sync.Mutex
	stopAcceptingFn   func()
	stopAcceptingOnce sync.Once
	// shuttingDown is set once the hold has run. A runner that still gets in
	// must not have its held tasks reconciled by this server.
	shuttingDown atomic.Bool
	// skipHold is set when the operator asked for a full stop rather than a
	// restart (SkipHold). Read by both entries to the hold.
	skipHold atomic.Bool

	// telemetry correlates a peer's answer with the caller waiting for it. One
	// table for runners and clients alike; see server/telemetry.go.
	telemetry telemetryPending

	// relayRespChMu / relayRespCh correlate inbound
	// RunnerMessageType_EstablishRelayResponse messages back to the goroutine
	// that sent the original EstablishRelayRequest, by the proxy_runner's
	// ConnectionID and the slot_id the response echoes. Several can be in flight
	// to one proxy_runner: every agent dial through a relayed runner sets up its
	// own slot, and an agent's hooks start two harness-cli in the same second.
	relayRespChMu sync.Mutex
	relayRespCh   map[relayWaitKey]chan protocol.EstablishRelayResponse

	// dpRespChMu / dpRespCh do the same for AuthorizeDataPlaneResponse. A
	// separate map rather than a shared one because the two requests can be in
	// flight to the same runner at once and their answers are different types.
	dpRespChMu sync.Mutex
	dpRespCh   map[dpWaitKey]chan dpAnswer

	// issuedGrants remembers the data-plane grants handed out, keyed by
	// target task and carrying their requester, so a narrowing caps change or
	// a credential's end can withdraw them. dataPlaneEndpoint holds their
	// forwarding entries and only exists once the listener is up, hence an
	// atomic rather than a constructor field.
	grantsMu          sync.Mutex
	issuedGrants      map[string][]issuedGrant
	dataPlaneEndpoint atomic.Pointer[objproto.Endpoint]

	// beforeCredentialEndRevoke is a test seam: when set, the credential
	// branch of TaskStore.OnCancel calls it after the task event is
	// published and before it takes credentialMu.
	beforeCredentialEndRevoke func()

	// pendingDialOriginMu / pendingDialOrigin carry what the server knew when
	// it made a connection (DialOrigin: one-shot, dial record, or via) from
	// the dialer to RunnerHandler.Handle's Hello case, where RunnerEntry is
	// built. Keyed by the conn's ConnectionID; consumed (deleted) when the
	// Hello arrives or when the connection closes before Hello.
	pendingDialOriginMu sync.Mutex
	pendingDialOrigin   map[objproto.ConnectionID]*DialOrigin

	// chainedRelay handles RunnerMessage{RequestChainedRelay} from runners
	// registered via Phase C. Wired in New; referenced by runnerHandler.ChainedRelay.
	chainedRelay *ChainedRelayHandler

	// connWG tracks in-flight handleConnection goroutines so serve() can wait
	// for their deferred trsf.SendClose (~50ms each) to actually leave the
	// wire before main() exits. Without this the Close packet often loses
	// the race against process termination on shutdown, and peers must wait
	// out AutoGarbageCollect's connectionTimeout (~1 min) to notice the death.
	connWG sync.WaitGroup

	// onConnEvent is the per-event hook wired in New to publish conn_opened /
	// conn_identified / conn_closed events to the conns.status topic.
	// It is stored on the struct so handleConnection (a method, not a closure)
	// can call it without passing an extra parameter through the call chain.
	// Nil-safe: set to a no-op when the server is constructed via makeTestServer
	// or other test helpers that do not call New.
	onConnEvent func(kind protocol.StatusEventKind, sc streamingConn)
}

// New constructs a Server with all components wired but NOT yet listening.
// Callers in tests can inspect / inject pieces after construction.
func New(cfg Config) *Server {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.ServerKey == nil {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			panic("server: generate ephemeral server key: " + err.Error())
		}
		cfg.ServerKey = priv
	}
	if cfg.RunnerKeys == nil {
		cfg.RunnerKeys, _ = LoadRunnerKeyStore("", nil)
	}
	if cfg.Actions == nil {
		cfg.Actions, _ = LoadActionStore("")
	}
	if cfg.OIDC == nil {
		cfg.OIDC, _ = LoadOIDCStore("")
	}
	if cfg.Schedules == nil {
		cfg.Schedules, _ = LoadScheduleStore("")
	}
	if cfg.Issues == nil {
		cfg.Issues, _ = LoadIssueStore("")
	}
	if cfg.CapsRequests == nil {
		cfg.CapsRequests = NewCapsRequestStore()
	}
	if cfg.Workspaces == nil {
		cfg.Workspaces, _ = LoadWorkspaceStore("")
	}
	if cfg.RunnerDials == nil {
		cfg.RunnerDials, _ = LoadRunnerDialStore("")
	}
	s := &Server{
		cfg:               cfg,
		wsTargets:         newWSTargets(cfg),
		registry:          NewRegistry(),
		tasks:             NewTaskStore(),
		sessions:          NewSessionRegistry(),
		pubsub:            pubsub.NewPubSub(cfg.Logger),
		relayRespCh:       make(map[relayWaitKey]chan protocol.EstablishRelayResponse),
		pendingDialOrigin: make(map[objproto.ConnectionID]*DialOrigin),
		activeConns:       make(map[objproto.ConnectionID]streamingConn),
		authFailures:      newAuthFailures(cfg.Logger),
	}
	// Tick starts queued background sessions through the same session start
	// an interactive open uses (A-D12). The task handler is built below.
	s.scheduler = NewScheduler(s.registry, s.tasks, func(runnerID objproto.ConnectionID, taskID string) error {
		if s.taskHandler == nil {
			return fmt.Errorf("start queued session %s: task handler not wired yet", taskID)
		}
		return s.taskHandler.StartQueuedSession(runnerID, taskID)
	})
	s.runnerHandler = &RunnerHandler{
		Registry:                        s.registry,
		Tasks:                           s.tasks,
		Now:                             time.Now,
		OnChange:                        s.scheduler.Tick,
		OnEstablishRelayResponse:        s.deliverEstablishRelayResponse,
		OnAuthorizeDataPlaneResponse:    s.deliverAuthorizeDataPlaneResponse,
		OnAuthorizeDataPlaneUndecodable: s.failAuthorizeDataPlane,
		OnDataPlaneFinished:             s.finishDataPlane,
	}
	s.chainedRelay = NewChainedRelayHandler(cfg.Logger, s.registry, s.sendEstablishRelayRequest)
	s.runnerHandler.ChainedRelay = s.chainedRelay
	restoreWALPath := ""
	restoreIdx := &restoreIndex{}
	var records *RecordStore
	if s.cfg.DataDir != "" {
		var err error
		records, err = NewRecordStore(RecordConfig{
			Dir: filepath.Join(s.cfg.DataDir, "records"), RunMax: cfg.Record.RunMax,
			TotalMax: cfg.Record.TotalMax, Retention: cfg.Record.Retention,
		})
		if err != nil {
			slog.Error("record store unavailable; sessions will not be recorded", "err", err)
			records = nil
		}
		// Same file serve() replays from at startup. Named here because
		// RestoreFn re-reads it per call, and both must be the one WAL.
		restoreWALPath = filepath.Join(s.cfg.DataDir, "events.log")
	}
	stamp := buildinfo.Read()
	s.dials = newDialManager(dialManagerConfig{
		Store: cfg.RunnerDials, Keys: cfg.RunnerKeys, Registry: s.registry,
		Dial: s.dialWithOrigin, DialVia: s.dialViaWithOrigin, SetLink: s.registry.SetLink, Logger: cfg.Logger,
		Resolve: resolveDialCandidate(s.wsTargets),
	})
	s.taskHandler = &TaskHandler{
		ServerHostStats: &ServerHostStats{},
		RunnerKeys:      cfg.RunnerKeys,
		Actions:         cfg.Actions,
		RunnerDials:     cfg.RunnerDials,
		Dials:           s.dials,
		HostLog:         cfg.HostLog,
		DialLegs: func(transport string) bool {
			switch transport {
			case "ws", "wss":
				return cfg.Addr != ""
			case "udp":
				return cfg.UDPAddr != ""
			case objproto.TransportVsock:
				return cfg.VsockPort != 0
			}
			return false
		},
		Tasks:    s.tasks,
		Registry: s.registry,
		Sessions: s.sessions,
		OnChange: s.scheduler.Tick,
		Sched: &ScheduleOps{
			Store: cfg.Schedules, Fire: s.fireScheduleChecked, Poke: s.pokeSchedules,
			Lock: s.sched.firingMutex, Ready: s.sched.started.Load, Now: s.sched.now,
		},
		CapsRequests: cfg.CapsRequests,
		Workspaces:   cfg.Workspaces,
		Issues: &IssueOps{
			Store: cfg.Issues, Lock: s.iss.lock, Now: s.iss.now, Ready: s.iss.started.Load,
			OnChanged: s.issueChanged, Decide: s.decideIssue,
		},
		RingBufferSize: int(cfg.DetachRingBufferSize),
		Records:        records,
		RecordDefault:  cfg.Record.Default,
		// Read once here rather than per whoami: it cannot change while this
		// process lives, and "which commit is the server running" is the check
		// the fleet's server-first deploy rule needs to be answerable at all.
		ServerRevision: stamp.Revision,
		ServerDirty:    stamp.Modified,
		ServerOrder:    protocol.OrderFromStamp(stamp),
		ServerMaint:    newServerMaintIn(cfg.DataDir, stamp.Revision),
		OnAgentHello:   s.establishAgentIdentity,
		// A credential's board identity, attached at its handshake with no
		// ticket (credential-tasks D10).
		OnCredentialHello: s.establishCredentialBoard,
		// The board identity OnAgentHello established, read back per request by
		// the agent_* task-control kinds and the gate's board facts.
		BoardConnState: s.agentBoardState,
		// allowed is the caller's effective target set, or nil for an operator
		// (and anyone whose base is global). Prune is the one kind whose
		// self-restriction lived only in prose: the supervising-workers skill
		// asks agents not to run the bare age sweep on a shared server because
		// it forgets everyone's tasks. Now the server enforces it.
		PruneFn: func(allowed map[string]bool, req *protocol.PruneTasksRequest) (removed, skippedActive, skippedMissing int) {
			if req.TaskIdsLen == 0 {
				cutoff := time.Unix(0, int64(req.BeforeTs))
				return s.tasks.PruneTerminal(allowed, cutoff), 0, 0
			}
			ids := make([]string, 0, req.TaskIdsLen)
			for i := range req.TaskIds {
				ids = append(ids, hex.EncodeToString(req.TaskIds[i].Id[:]))
			}
			// A user who still owns a schedule keeps its row, as one who owns a
			// task does (PruneByIDs): the schedule would name nobody.
			kept := 0
			ids = slices.DeleteFunc(ids, func(id string) bool {
				keep := s.tasks.IsUser(id) && s.ownsSchedule(id)
				if keep {
					kept++
				}
				return keep
			})
			users := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !s.tasks.IsUser(id) })
			removed, skippedActive, skippedMissing = s.tasks.PruneByIDs(allowed, ids)
			s.forgetPrunedUsers(users)
			s.forgetWorkspacesOf(users)
			return removed, skippedActive + kept, skippedMissing
		},
		// The undo half of PruneFn. It re-reads the WAL from disk each time
		// rather than holding the events in memory: a restore is rare, the
		// file is the authority, and keeping a parallel copy in RAM is a
		// second source for the same history.
		RestoreFn: func(ids []string, only *protocol.TaskID) (restored, alreadyPresent, notInWAL []string) {
			if restoreWALPath == "" {
				return nil, nil, ids // no DataDir: nothing was ever persisted
			}
			events, report, rerr := ReadWAL(restoreWALPath)
			if rerr != nil {
				s.cfg.Logger.Error("restore: WAL read did not complete", "path", restoreWALPath, "err", rerr)
			}
			report.LogTo(s.cfg.Logger, "restore", restoreWALPath)
			if len(events) == 0 {
				return nil, nil, ids
			}
			// Restored from what survived: an id whose own records were among
			// the skipped ones comes back as not_in_wal, which is the honest
			// answer, and every other id is unaffected by that damage.
			return s.tasks.RestoreFromWAL(events, ids, only)
		},
		RestoreEventsFn: func() []WALEvent {
			if restoreWALPath == "" {
				return nil
			}
			events, report, rerr := ReadWAL(restoreWALPath)
			if rerr != nil {
				s.cfg.Logger.Error("restore scope: WAL read did not complete", "path", restoreWALPath, "err", rerr)
			}
			report.LogTo(s.cfg.Logger, "restore scope", restoreWALPath)
			return events
		},
		RestorableFn: func() ([]Restorable, protocol.RestoreWALStatus) {
			return restoreIdx.list(restoreWALPath, s.liveTasks, s.cfg.Logger)
		},
		// Via-relay hooks for dial-runner --via path. Endpoint + OnDialed are
		// wired later in Run (they need the constructed Endpoint), but these
		// two don't depend on the transport so we set them here.
		ResolveVia:            s.resolveVia,
		ViaSendEstablishRelay: s.sendEstablishRelayRequest,
	}
	// The caps-request list forgets a pruned task's entries and tells
	// caps_requests.status of every change.
	cfg.CapsRequests.SetHooks(func(id string) bool { return (gateFacts{s.taskHandler}).TaskExists(id) },
		s.capsRequestChanged)
	// Wire the conn-drop hook so a set_caps narrowing reaches in-flight work.
	s.taskHandler.DropConnsForPrincipal = s.dropConnsForPrincipal
	s.taskHandler.DropStaleCredentialConns = s.dropStaleCredentialConns
	s.taskHandler.RevokeDataPlaneForTask = s.revokeDataPlaneForTask
	s.taskHandler.EndForwardPlane = s.endForwardPlane
	// Wire ConnListFn so the list_conns RPC handler can call s.ConnList.
	s.taskHandler.ConnListFn = s.ConnList
	s.taskHandler.TrsfStateFn = s.trsfConnStates
	s.taskHandler.RunnerTrsfStateFn = func(ctx context.Context, cid protocol.ConnID) ([]protocol.TrsfConnState, int64, error) {
		entry, ok := s.runnerByConn(cid.ToObjproto())
		if !ok {
			return nil, 0, errRunnerOffline
		}
		return s.peerTrsfState(ctx, entry.Conn)
	}
	s.taskHandler.ClientTrsfStateFn = s.clientTrsfState
	s.taskHandler.ForwardEndpointDropsFn = s.fillEndpointDrops
	// Wire notify ring + egress hook into the TaskHandler.
	s.notifyRing = newNotifyRing(64)
	s.taskHandler.NotifyHook = cfg.NotifyHook
	s.taskHandler.OnNotify = func(source string, ev protocol.NotifyEvent) protocol.NotifyEvent {
		return s.notifyRing.emit(source, ev, func(ev protocol.NotifyEvent) {
			s.pubsub.PublishFiltered("server", topics.Notifications(), ev.MustAppend(nil), func(cid objproto.ConnectionID) bool {
				return s.notifyView(cid).Shows(source)
			})
		})
	}
	s.pubsub.OnSubscribe = func(cid objproto.ConnectionID, topic string, send func([]byte) error) {
		replayNotifications(s.notifyRing, topic, func() gate.NotifyView { return s.notifyView(cid) }, send)
	}
	// Route runner-reported remote-forward connections into the TaskHandler
	// (wired here, after taskHandler construction, since runnerHandler is built
	// just above it).
	s.runnerHandler.OnRemoteForwardConn = s.taskHandler.handleRemoteForwardConn
	// A runner the registry accepted holds a runner identity (authz gate P4).
	s.runnerHandler.OnRunnerRegistered = s.taskHandler.RecordRunnerIdentity
	// A runner's report of an update it started (runner update).
	s.runnerHandler.OnUpdateEnded = s.taskHandler.updateEnded
	s.runnerHandler.OnMaintEnded = s.taskHandler.maintEnded
	// A runner's answer to a change of its roots file.
	s.runnerHandler.OnRootsEdited = s.taskHandler.rootsEdited
	s.runnerHandler.OnCheckPaths = s.taskHandler.direct.deliver
	// The runner routes check ownership against the server's facts; the
	// grant and answer tables they read live on the Server.
	s.runnerHandler.Facts = gateFacts{s.taskHandler}
	s.taskHandler.DataPlaneGrantRunner = s.dataPlaneGrantRunner
	s.taskHandler.AwaitsAnswer = s.awaitsAnswer
	// Same wiring, same reason: an out-of-band exec's outcome arrives on the
	// runner connection and belongs to the registry the TaskHandler holds.
	s.runnerHandler.OnExecRunFinished = s.taskHandler.handleExecRunFinished
	s.runnerHandler.OnForwardSetupResult = s.taskHandler.handleForwardSetupResult
	s.runnerHandler.OnForwardEnded = s.taskHandler.handleForwardEnded
	s.runnerHandler.OnRunnerDisplaced = func(id objproto.ConnectionID) {
		s.taskHandler.DropRunnerStateForwards(id)
	}
	s.runnerHandler.OnHoldTasksAck = s.deliverHoldTasksAck
	s.runnerHandler.OnHoldTasksAckPending = s.deliverHoldTasksAckPending
	s.runnerHandler.AckBodyTimeout = cfg.HoldAckTimeout // zero: defaultHoldAckTimeout (runner_bodies.go bodyOf)
	s.runnerHandler.OnHeldTasksReported = func(identity protocol.RunnerID, report protocol.HeldTasksReport) ReadoptResult {
		if s.shuttingDown.Load() {
			// This server is on its way out and has already handed its held
			// tasks to the log. Reconciling them here would fail tasks the
			// NEXT server is supposed to re-adopt, and the accepted list this
			// would return is what the runner uses to decide which children
			// to kill. Say nothing at all.
			s.cfg.Logger.Info("readopt: declining, this server is shutting down",
				"runner", identity.Hex(), "reported", len(report.Tasks))
			return ReadoptResult{Declined: true}
		}
		res := s.readoptHeldTasks(identity, report)
		// Rebinding needs a fresh session stream per task, which is the
		// server's move to make, not the runner's — see rebindHeldSessions.
		if len(res.Rebind) > 0 {
			go s.rebindHeldSessions(identity, res.Rebind)
		}
		return res
	}
	s.dispatcher = &Dispatcher{
		OnRunnerControl: s.runnerHandler.Handle,
		OnTaskControl:   s.taskHandler.Handle,
		// The reverse direction: a peer answering something this server asked
		// it. See server/telemetry.go.
		OnTelemetryResponse:    s.deliverTelemetryResponse,
		RecordOperatorIdentity: s.taskHandler.RecordOperatorIdentity,
		RecordAgentIdentity:    s.taskHandler.RecordAgentIdentity,
		// The credential handshake's principal (credential-tasks D4, D6).
		RecordCredentialIdentity: s.taskHandler.RecordCredentialIdentity,
		Registry:                 s.registry,
		Tasks:                    s.tasks,
		// Board is wired after construction via Server.SetBoard (Task 9).
	}

	// publishTaskEvent constructs and publishes a TaskStatusEvent to the
	// global tasks.status topic and the per-task task.<id>.status topic.
	// TaskKind is looked up from the TaskStore — it is immutable for a
	// task's lifetime, so emitting it on every event lets a fresh TUI
	// subscriber tell oneshot from interactive without waiting for the
	// next List snapshot.
	publishTaskEvent := func(taskID string, kind protocol.StatusEventKind, status protocol.TaskStatus, exitCode int32) {
		var taskKind protocol.TaskKind
		var progress string
		var progressAt int64
		var lifecycle protocol.LifecycleState
		var lifecycleAt int64
		var runMode protocol.RunMode
		var endReason protocol.EndReason
		var deadlineAt int64
		var run uint32
		var noPTY bool
		if t, ok := s.eventTask(taskID); ok {
			taskKind = t.Kind
			progress, progressAt = t.Progress, t.ProgressAt
			lifecycle, lifecycleAt = t.Lifecycle, t.LifecycleAt
			runMode, endReason, deadlineAt = t.RunMode, t.EndReason, t.DeadlineAt
			run, noPTY = t.Run, t.NoPTY
		}
		ev := protocol.TaskStatusEvent{
			Kind:       kind,
			Ts:         uint64(time.Now().UnixNano()),
			TaskStatus: status,
			TaskKind:   taskKind,
			ExitCode:   exitCode,
			RunMode:    runMode,
			EndReason:  endReason,

			DeadlineNs:          uint64(deadlineAt),
			DeadlineRemainingMs: remainingMs(deadlineAt),
			Run:                 run,
		}
		ev.SetNoPty(noPTY)
		// Stored, so stamped on every event like the kind: any event refreshes
		// a subscriber's progress column without waiting for a List.
		ev.SetProgress([]byte(progress))
		ev.ProgressAt = uint64(progressAt)
		ev.ProgressAgeMs = progressAgeMs(progressAt)
		// Stored too, and liveness rather than content: a parent-hop
		// subscriber keeps it (the redaction below leaves it alone).
		ev.Lifecycle = lifecycle
		ev.LifecycleAt = uint64(lifecycleAt)
		ev.LifecycleAgeMs = progressAgeMs(lifecycleAt)
		// Live-session act enrichment on EVERY task event (same point-in-time
		// mux read as List enrichment in handleList): any event keeps a
		// subscriber's busy/idle badge current, and task_activity events get
		// their payload of interest here. Zero fields = no live session.
		if mux := s.taskHandler.sessionMux(taskID); mux != nil {
			if lo := mux.LastOutputUnixNano(); lo > 0 {
				ev.LastOutputAt = uint64(lo)
				ev.OutputIdleMs = uint64(time.Since(time.Unix(0, lo)) / time.Millisecond)
			}
			// The title rides every event: a title change emits nothing by
			// itself (Claude Code rewrites it on every spinner tick). The
			// parent-hop copy below drops it.
			ev.SetLiveTerminal(mux.HasTerminal())
			ev.SetRecording(mux.Recording())
			ev.SetTitle([]byte(mux.Title()))
			// The program's OSC 7501 report rides every event like the
			// title; the parent-hop copy drops its msg.
			pst, pkind, pmsg := mux.Program()
			ev.ProgramState, ev.ProgramKind = pst, pkind
			ev.SetProgramMsg([]byte(pmsg))
			// Same reason as the act fields above: stamped on EVERY event so
			// any of them refreshes a subscriber's row. task_observers events
			// carry this as their payload of interest.
			v, cw := mux.ObserverCounts()
			ev.Viewers = uint16(v)
			ev.Cowriters = uint16(cw)
		}
		raw, err := hex.DecodeString(taskID)
		if err == nil {
			copy(ev.TaskId.Id[:], raw)
		}
		// The schedule the task is bound to, as TaskInfo carries it. Read here
		// with no TaskStore lock held (the store lock order: schedule store is
		// never taken under the task store's).
		if sid, ok := s.eventSchedule(taskID); ok {
			ev.SetSchedulePresent(true)
			ev.SetScheduleId(scheduleIDFromHex(sid))
		}
		// The issue whose decision started the task, likewise read outside the
		// TaskStore's lock.
		if iid, ok := s.eventIssue(taskID); ok {
			ev.SetIssuePresent(true)
			ev.SetIssueId(issueIDFromHex(iid))
		}
		// Schedule history (S-D7): outside the TaskStore's lock, which every
		// caller of this closure has released.
		s.scheduleTaskEvent(ev)
		// Issues: an ended task closes the issue it was started for.
		s.issueTaskEvent(ev)
		payload := ev.MustAppend(nil)
		// A task that ended or was forgotten will write no more progress:
		// end its progress watchers rather than leave them armed forever.
		if kind == protocol.StatusEventKind_TaskEnded || kind == protocol.StatusEventKind_TaskPruned {
			s.taskHandler.fireProgressWatchers(taskID, protocol.AwaitProgressStatus_TaskEnded, "", 0)
			// Its forwards too: a -R listener left up would keep relaying
			// connections for a task that no longer exists.
			s.taskHandler.reapTaskPortForwards(taskID)
		}
		// task_pruned goes to everyone: it carries only the id and kind, and
		// the visibility filter cannot be evaluated once the entry is gone
		// (OnPrune runs after removal), so filtering it would leave stale rows
		// in confined clients.
		if kind == protocol.StatusEventKind_TaskPruned {
			s.pubsub.Publish("server", topics.TasksStatus(), payload)
			s.pubsub.Publish("server", topics.TaskStatus(taskID), payload)
			return
		}
		// Every other event reaches whom `ls` would show the task to, and the
		// parent hop gets the redacted row `ls` gives it — one predicate for
		// the snapshot and the stream, as conns/forwards/execs already have.
		red := parentStatusEvent(ev)
		redPayload := red.MustAppend(nil)
		pick := func(subCID objproto.ConnectionID) []byte {
			switch s.taskHandler.taskEventAudience(subCID, taskID) {
			case audienceFull:
				return payload
			case audienceParentHop:
				return redPayload
			}
			return nil
		}
		s.pubsub.PublishSelect("server", topics.TasksStatus(), payload, pick)
		s.pubsub.PublishSelect("server", topics.TaskStatus(taskID), payload, pick)
	}

	// Busy/idle edges from live detachable sessions (SessionMux activity
	// watcher) publish as task_activity events, carrying the task's current
	// stored status so consumers can treat any event as a row refresh.
	s.taskHandler.OnSessionActivity = func(taskID string, busy bool, lastOutputUnixNano int64) {
		t, ok := s.eventTask(taskID)
		if !ok {
			return // task already forgotten; a badge refresh for it is meaningless
		}
		publishTaskEvent(taskID, protocol.StatusEventKind_TaskActivity, t.Status, 0)
	}

	// A task wrote its progress line: publish task_progress so event-driven
	// clients update the column without a List.
	s.taskHandler.OnTaskProgress = func(taskHex string) {
		t, ok := s.eventTask(taskHex)
		if !ok {
			return
		}
		publishTaskEvent(taskHex, protocol.StatusEventKind_TaskProgress, t.Status, 0)
	}

	// A task's schedule binding changed: publish task_schedule so event-driven
	// clients gain or drop its schedule_id without a List.
	s.taskHandler.Sched.OnBound = func(taskHex string) {
		t, ok := s.eventTask(taskHex)
		if !ok {
			return
		}
		publishTaskEvent(taskHex, protocol.StatusEventKind_TaskSchedule, t.Status, 0)
	}

	// A task's hooks reported a lifecycle state: publish task_lifecycle so
	// event-driven clients update the badge without a List.
	s.taskHandler.OnTaskLifecycle = func(taskHex string) {
		t, ok := s.eventTask(taskHex)
		if !ok {
			return
		}
		publishTaskEvent(taskHex, protocol.StatusEventKind_TaskLifecycle, t.Status, 0)
	}

	// A runner reported what a task used, and its turn ended (task_usage.go).
	s.runnerHandler.OnTaskUsage = func(taskHex string) {
		t, ok := s.eventTask(taskHex)
		if !ok {
			return
		}
		publishTaskEvent(taskHex, protocol.StatusEventKind_TaskUsage, t.Status, 0)
	}
	s.taskHandler.OnTurnEnded = s.requestUsageSample

	// An observer attaching to or leaving a live session changes nothing the
	// task state machine tracks — Running/Detached follows the CONTROL attach
	// alone — so without this event an event-driven client (the TUI refreshes
	// its snapshot on task events, it does not poll) shows a stale observer
	// count until something unrelated happens. Verified live before it existed:
	// `ls` reported a viewer while the TUI still showed none, and the TUI
	// corrected itself the moment an unrelated task event arrived.
	s.taskHandler.OnSessionObservers = func(taskID string) {
		t, ok := s.eventTask(taskID)
		if !ok {
			return // task already forgotten; a count for it is meaningless
		}
		publishTaskEvent(taskID, protocol.StatusEventKind_TaskObservers, t.Status, 0)
	}

	// publishRunnerEvent constructs and publishes a RunnerStatusEvent to
	// the global runners.status topic.
	//
	// Takes the entry's Identity, not the ConnectionID the registry is keyed
	// by: runner_id is what lets a subscriber update one row instead of
	// refetching the whole List, and an address-shaped value cannot serve that
	// — it changes under the subscriber on every reconnect.
	publishRunnerEvent := func(identity protocol.RunnerID, key ed25519.PublicKey, kind protocol.StatusEventKind, status protocol.RunnerStatus) {
		ev := protocol.RunnerStatusEvent{
			Kind:         kind,
			Ts:           uint64(time.Now().UnixNano()),
			RunnerStatus: status,
			RunnerId:     identity,
		}
		payload := ev.MustAppend(nil)
		// Whom `ls` shows this runner's row to (runner_view).
		s.pubsub.PublishFiltered("server", topics.RunnersStatus(), payload, func(cid objproto.ConnectionID) bool {
			return s.seesRunner(cid, key)
		})
	}

	// publishConnEvent constructs a ConnStatusEvent for sc and publishes it to
	// the conns.status topic with per-subscriber visibility gating.
	//
	// All eligible subscribers see the same encoded payload (ConnInfo is not
	// personalised per subscriber). The filter function is called per subscriber
	// to decide whether that subscriber receives the event; it mirrors the
	// ConnList visibility rules (connInfoFor): a runner's row goes to whom
	// runner_view shows that runner, every other row by the subscriber's
	// visibility of tasks.
	publishConnEvent := func(kind protocol.StatusEventKind, sc streamingConn) {
		// Build the full-visibility ConnInfo for encoding; the filter below gates
		// delivery without altering the payload content.
		globalInfo := s.connInfoFor(sc, operatorConnView)
		if globalInfo == nil {
			return
		}
		ev := protocol.ConnStatusEvent{
			Kind: kind,
			Ts:   uint64(time.Now().UnixNano()),
			Info: *globalInfo,
		}
		payload := ev.MustAppend(nil)
		// Per-subscriber gating: mirrors ConnList's visibility logic.
		s.pubsub.PublishFiltered("server", topics.ConnsStatus(), payload, func(subCID objproto.ConnectionID) bool {
			return s.connEventVisibleTo(subCID, sc)
		})
	}

	// Wire conn_opened / conn_identified / conn_closed hooks.
	s.taskHandler.OnConnIdentified = func(cid objproto.ConnectionID) {
		s.activeConnsMu.Lock()
		sc, ok := s.activeConns[cid]
		s.activeConnsMu.Unlock()
		if !ok {
			return
		}
		publishConnEvent(protocol.StatusEventKind_ConnIdentified, sc)
	}
	s.runnerHandler.AuthOf = s.authOf
	s.runnerHandler.BindingOf = s.runnerKeyBinding
	s.registry.ServesOf = func(key ed25519.PublicKey) servedOwners {
		if s.cfg.RunnerKeys == nil {
			return servedOwners{}
		}
		rec, _ := s.cfg.RunnerKeys.Lookup(key)
		return rec.Serves
	}
	s.tasks.RunnerServes = s.registry.runnerServes
	s.tasks.Logins = cfg.OIDC
	s.runnerHandler.KickConn = s.kickConn
	s.taskHandler.KickConn = s.kickConn
	s.runnerHandler.OnConnIdentified = func(cid objproto.ConnectionID) {
		s.activeConnsMu.Lock()
		sc, ok := s.activeConns[cid]
		s.activeConnsMu.Unlock()
		if !ok {
			return
		}
		publishConnEvent(protocol.StatusEventKind_ConnIdentified, sc)
	}

	// Wire task lifecycle hooks.
	// OnCreate publishes task_queued — except for a credential, which is never
	// queued: it is created (or re-keyed) active, so it publishes task_started
	// with the status its row holds (credential-tasks D19).
	s.tasks.OnCreate = func(id string) {
		if t, ok := s.eventTask(id); ok && t.Kind == protocol.TaskKind_Credential {
			publishTaskEvent(id, protocol.StatusEventKind_TaskStarted, t.Status, 0)
			return
		}
		publishTaskEvent(id, protocol.StatusEventKind_TaskQueued, protocol.TaskStatus_Queued, 0)
	}
	s.tasks.OnAssign = func(id, runnerID, worktreeDir string) {
		publishTaskEvent(id, protocol.StatusEventKind_TaskAssigned, protocol.TaskStatus_Running, 0)
	}
	s.tasks.OnFinish = func(id string, exit int32, status protocol.TaskStatus) {
		publishTaskEvent(id, protocol.StatusEventKind_TaskEnded, status, exit)
		s.taskHandler.finishRecording(id)
	}
	s.tasks.OnCancel = func(id string) {
		publishTaskEvent(id, protocol.StatusEventKind_TaskEnded, protocol.TaskStatus_Cancelled, 0)
		s.dispatcher.OnCancel(id)
		// A credential has no runner to tell; ending it (revoke, or expiry
		// through the same cancel) closes the connections it authenticated
		// (credential-tasks D9). callerCaps already answers none for them
		// (D8); this takes the connection itself away, and drops its board
		// state (D10).
		// The revoke under credentialMu, so a connection accepted just before
		// the end cannot attach a board state after it; the drop after the
		// unlock, since a wire close may wait on the peer (credentialMu's
		// rule). Only connections that hold nothing: a re-key reviving the
		// credential in between keeps its new holder's.
		// The data-plane grants it requested go too (anti-goal 3: nothing it
		// was handed outlives it); also after the unlock, since telling the
		// runner is a network write.
		//
		// The publication above may wait on subscribers, and a re-key can
		// revive the credential meanwhile and a new-key connection attach.
		// So liveness is read again under credentialMu: a live credential's
		// board state is its new holder's, and the re-key already dropped the
		// old holder's state and grants (rekeyLocked, credentialRekey).
		if t, ok := s.eventTask(id); ok && t.Kind == protocol.TaskKind_Credential {
			if s.beforeCredentialEndRevoke != nil {
				s.beforeCredentialEndRevoke()
			}
			s.taskHandler.credentialMu.Lock()
			revived := s.credentialRevived(id)
			if !revived {
				boardRevokeCredential(s.Board, id)
				if t.IsUser {
					s.endLogins(id)
				}
			}
			s.taskHandler.credentialMu.Unlock()
			s.dropStaleCredentialConns(id)
			if !revived {
				s.revokeDataPlaneForTask(id)
			}
			if t.IsUser {
				s.userEnded(id)
			}
		}
	}
	// A cancel of a task still waiting for its TaskFinished resends the
	// CancelTask; nothing is published, the transition already was.
	s.tasks.OnCancelRepeated = func(id string) {
		s.dispatcher.OnCancel(id)
	}
	s.tasks.OnPrune = func(id string) {
		// A prune deletes the task's records with it (GD G20, A-D26).
		if s.taskHandler.Records != nil {
			if _, err := s.taskHandler.Records.Delete(id, 0); err != nil {
				slog.Warn("record: delete on prune failed", "task", id, "err", err)
			}
		}
		// The task is already removed, so publishTaskEvent's TaskKind lookup
		// comes back zero — fine, clients key on the TaskPruned kind and drop
		// the row. task_status is left unset for the same reason.
		publishTaskEvent(id, protocol.StatusEventKind_TaskPruned, 0, 0)
	}
	// The hold axis. Unlike the other non-terminal transitions these cannot wait
	// to be repaired by the next task_activity, because a held task has no mux
	// to produce one (see the hooks' own comment in taskstore.go).
	s.tasks.OnHold = func(id string) {
		publishTaskEvent(id, protocol.StatusEventKind_TaskHeld, protocol.TaskStatus_Held, 0)
	}
	s.tasks.OnReadopt = func(id string, status protocol.TaskStatus) {
		publishTaskEvent(id, protocol.StatusEventKind_TaskReadopted, status, 0)
	}

	// Wire registry hooks.
	s.runnerHandler.OnRunnerUpdated = func(entry RunnerEntry) {
		publishRunnerEvent(entry.Identity, entry.Key, protocol.StatusEventKind_RunnerUpdated, entry.Status())
	}
	s.taskHandler.OnRunnerUpdated = s.runnerHandler.OnRunnerUpdated
	s.registry.OnAdd = func(entry RunnerEntry) {
		publishRunnerEvent(entry.Identity, entry.Key, protocol.StatusEventKind_RunnerRegistered, entry.Status())
		s.taskHandler.updateRunnerAdded(entry)
	}
	s.registry.OnRemove = func(id objproto.ConnectionID, snap RunnerEntry) {
		s.taskHandler.updateRunnerRemoved(id)
		s.dials.onConnRemoved(id)
		s.failAndRevokeTasksOf(id, snap)
		publishRunnerEvent(snap.Identity, snap.Key, protocol.StatusEventKind_RunnerOffline, protocol.RunnerStatus_Offline)
	}

	// Wire TaskStarted hook so the runner_handler can publish the event.
	s.runnerHandler.OnTaskStarted = func(taskID string) {
		publishTaskEvent(taskID, protocol.StatusEventKind_TaskStarted, protocol.TaskStatus_Running, 0)
	}

	// Store the conn event publisher so handleConnection can emit
	// conn_opened and conn_closed without threading a parameter.
	// forwards.status / execs.status: the same shape as publishConnEvent above,
	// with the same rule about the filter — one predicate for the snapshot and
	// the stream, so a subscriber is never told about a row its own listing
	// would deny.
	s.taskHandler.OnForwardEvent = func(kind protocol.StatusEventKind, pf *portForward) {
		payload := forwardStatusPayload(kind, pf)
		s.pubsub.PublishFiltered("server", topics.ForwardsStatus(), payload, func(subCID objproto.ConnectionID) bool {
			return s.forwardEventVisibleTo(subCID, pf)
		})
	}
	s.taskHandler.OnExecEvent = func(kind protocol.StatusEventKind, e *execRun) {
		payload := execStatusPayload(kind, e)
		s.pubsub.PublishFiltered("server", topics.ExecsStatus(), payload, func(subCID objproto.ConnectionID) bool {
			return s.execEventVisibleTo(subCID, e)
		})
	}

	s.onConnEvent = publishConnEvent

	return s
}

// Run builds the transport stack from cfg.Addr / cfg.UDPAddr and runs the
// server until ctx is cancelled or a listener errors. Returns the first
// fatal error.
//
// Transport selection: one endpoint with a leg per listener configured —
// WebSocket on cfg.Addr, UDP on cfg.UDPAddr, vsock on cfg.VsockPort. Without
// cfg.Addr the webui is not served; with none of the three, error.
//
// If cfg.DataDir is non-empty, Run creates the directory, replays any existing
// WAL into the TaskStore (rebuilding Queued tasks and marking interrupted
// Running tasks as Failed), then opens the WAL for new appends.
// If cfg.DataDir is empty, WAL setup is skipped entirely (safe for tests that
// do not need persistence).
func (s *Server) Run(ctx context.Context) error {
	if len(s.cfg.OperatorPSK) == 0 {
		s.cfg.Logger.Warn("operator authentication NOT configured: in-task agents can " +
			"escalate to operator (Capability_All) by connecting as kind=Client without " +
			"a ticket. Set --operator-psk / HARNESS_OPERATOR_PSK (a secret NOT shared with " +
			"agents) to require operator surfaces to prove it.")
	}
	ep, mux, httpAddr, err := s.buildEndpoint()
	if err != nil {
		return err
	}
	s.taskHandler.Endpoint = ep
	s.taskHandler.ObserverPort = observerPort(s.cfg.UDPAddr)
	// Wired here rather than in New because the endpoint only exists once the
	// listener is up, and SetProxy needs it. A nil hook is the splice path, so
	// a server built without a listener keeps working.
	s.taskHandler.SetupDataPlane = func(ctx context.Context, clientCID objproto.ConnectionID, entry *RunnerEntry, grant protocol.DataPlaneGrant, path directPath, requester string) (uint16, *protocol.DirectAnswer, error) {
		return s.setupDataPlane(ctx, ep, clientCID, entry, grant, path, requester)
	}
	s.dataPlaneEndpoint.Store(&ep)
	s.taskHandler.OnDialed = s.onDialed
	s.runnerHandler.TakePendingDialOrigin = s.takePendingDialOrigin
	return s.serve(ctx, ep, mux, httpAddr)
}

// buildEndpoint builds one endpoint with a leg per configured listener.
// Returns the endpoint, the http.ServeMux to mount webui on (nil without
// cfg.Addr), and the http listen address (empty without cfg.Addr).
func (s *Server) buildEndpoint() (objproto.Endpoint, *http.ServeMux, string, error) {
	var legs []transport.Leg
	var mux *http.ServeMux
	if s.cfg.Addr != "" {
		mux = http.NewServeMux()
		legs = append(legs, transport.WebSocketLeg(mux, transport.WebSocketConfig{
			Logger: s.cfg.Logger,
			Path:   connauth.WebSocketPath,
			// Reverse dials to wss runners, and to dial records' URLs.
			TLS:     connauth.ClientTLSConfig(),
			Targets: s.wsTargets,
		}))
	}
	if s.cfg.UDPAddr != "" {
		bind, err := connauth.UDPListenAddr(s.cfg.UDPAddr)
		if err != nil {
			return nil, nil, "", fmt.Errorf("server: %w", err)
		}
		legs = append(legs, transport.UDPLeg(s.cfg.Logger, bind))
	}
	if s.cfg.VsockPort != 0 {
		legs = append(legs, transport.VsockLeg(transport.VsockConfig{
			Logger:     s.cfg.Logger,
			ListenPort: s.cfg.VsockPort,
		}))
	}
	if len(legs) == 0 {
		return nil, nil, "", fmt.Errorf("server: at least one of Config.Addr, Config.UDPAddr or Config.VsockPort must be set")
	}
	ep, err := transport.MultiLegEndpoint(s.cfg.Logger, objproto.EndpointModeMutual, legs...)
	if err != nil {
		return nil, nil, "", fmt.Errorf("server endpoint: %w", err)
	}
	return ep, mux, s.cfg.Addr, nil
}

// serve runs the WAL / log-store / sweeper / accept loop against ep.
// Mux + httpAddr drive the webui+HTTP listener; both nil/empty for
// UDP-only setups.
func (s *Server) serve(ctx context.Context, ep objproto.Endpoint, mux *http.ServeMux, httpAddr string) error {
	// SessionMux instances hang off a SESSIONS context, not the root one.
	//
	// They used to take the root context directly, which made the mux teardown
	// race the hold sequence: both are triggered by the same cancellation, and
	// a stopping mux runs afterMuxStopped, which cancels a task still Running.
	// If the mux won, the WAL ended task_held then task_cancelled, replay said
	// Cancelled, and the child was killed at re-adoption — the hold silently
	// doing nothing for exactly the interactive sessions it exists for.
	//
	// With its own cancel the ordering is a statement: the shutdown path runs
	// the hold, THEN cancels this.
	sessionsCtx, sessionsCancel := context.WithCancel(ctx)
	defer sessionsCancel()
	s.taskHandler.Ctx = sessionsCtx

	if s.cfg.DataDir != "" {
		if err := datadir.Create(s.cfg.DataDir); err != nil {
			return fmt.Errorf("create data dir: %w", err)
		}
		// logs/ is what servers before the records store wrote; nothing reads it.
		if err := datadir.Tighten(s.cfg.DataDir, "events.log", "held", "board", "logs"); err != nil {
			s.cfg.Logger.Warn("files in the data dir stay readable by other users of this host", "err", err)
		}
		walPath := filepath.Join(s.cfg.DataDir, "events.log") // == restoreWALPath
		// Replay WAL if present. A file that cannot be opened is logged but does
		// not prevent server startup — an empty store is recoverable. Records
		// that cannot be READ cost only themselves (see ReadWAL), so whatever
		// came back is replayed even when some of it was skipped: booting with
		// an empty store while the history sits on disk is the failure this
		// arrangement exists to avoid.
		events, report, rerr := ReadWAL(walPath)
		if rerr != nil {
			s.cfg.Logger.Error("WAL read did not complete", "path", walPath, "err", rerr)
		}
		report.LogTo(s.cfg.Logger, "replay", walPath)
		if events != nil {
			s.tasks.ReplayEvents(events)
		}
		// Progress lines are not in the WAL: the previous server, if it was
		// stopped deliberately, left them in a snapshot beside it.
		if n, perr := loadProgressSnapshot(s.cfg.DataDir, s.tasks); perr != nil {
			s.cfg.Logger.Warn("progress snapshot not applied", "err", perr)
		} else if n > 0 {
			s.cfg.Logger.Info("progress snapshot applied", "tasks", n)
		}
		// Detached survivors cannot be restored: SessionMux state was in-memory.
		// Per spec §9, mark them Cancelled.
		for _, t := range s.tasks.List(0) {
			if t.Status == protocol.TaskStatus_Detached {
				s.tasks.Cancel(t.ID, protocol.EndReason_Failed, protocol.TaskID{})
			}
		}
		wal, err := OpenWAL(walPath)
		if err != nil {
			return fmt.Errorf("open WAL: %w", err)
		}
		defer wal.Close()
		s.tasks.SetWAL(wal)
		if n := s.tasks.PersistReplaySweep(); n > 0 {
			s.cfg.Logger.Info("replay: failed tasks a crash left running", "reason", "server_restart", "tasks", n)
		}

		// Auto-prune terminal tasks older than TaskRetention. Skipped when retention is 0.
		if s.cfg.TaskRetention > 0 {
			interval := s.cfg.PruneInterval
			if interval <= 0 {
				interval = time.Hour
			}
			runPrune := func() {
				cutoff := time.Now().Add(-s.cfg.TaskRetention)
				// nil = unrestricted: the retention sweep is the server's own,
				// not any caller's.
				if n := s.tasks.PruneTerminal(nil, cutoff); n > 0 {
					s.cfg.Logger.Info("auto-prune", "removed", n, "cutoff", cutoff)
				}
			}
			runPrune() // startup pass
			go func() {
				t := time.NewTicker(interval)
				defer t.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-t.C:
						runPrune()
					}
				}
			}()
		}
	}

	// The server's own machine, listed with the runners (issue 9907147f).
	// After the data dir exists, whose filesystem it reads; without one, the
	// working directory's.
	hostDisk := s.cfg.DataDir
	if hostDisk == "" {
		hostDisk = "."
	}
	go s.taskHandler.ServerHostStats.Run(ctx, hostDisk, serverHostStatsInterval)

	// Held tasks: drop captures nothing will read any more, then arm ONE timer
	// for the earliest outstanding deadline. Every task held by a given
	// shutdown shares that shutdown's deadline, so the replay already knows
	// the whole schedule — a ticker would be re-deriving it.
	if s.cfg.DataDir != "" {
		s.sweepHeldScreens()
		go s.watchHeldDeadlines(ctx)
	}

	// Schedules (pillar S): settle and run what was missed, then the loop.
	s.startSchedules()
	go s.runSchedules(ctx)
	// Issues: settle a decision a crash cut short, then accept decides.
	s.startIssues()
	go s.runIssueArchive(ctx)

	// PTY records (pillar A, A1): close the open segment of every run a
	// crash or a non-held stop left open, then expire records by retention.
	if rs := s.taskHandler.Records; rs != nil {
		if err := rs.CompressLeftovers(func(task string) bool {
			t, ok := s.tasks.Get(task)
			return ok && t.Status == protocol.TaskStatus_Held
		}); err != nil {
			slog.Warn("record: startup pass", "err", err)
		}
		go rs.RunRetention(ctx)
	}

	// Background deadlines and queueing periods (pillar A, A-D13), and
	// credential expiries (credential-tasks D8): one watcher, woken whenever
	// the store sets a deadline. Its startup pass ends whatever expired while
	// the server was down, after replay and with the WAL attached.
	deadlineWake := make(chan struct{}, 1)
	s.tasks.OnDeadlineSet = func() {
		select {
		case deadlineWake <- struct{}{}:
		default:
		}
	}
	go runDeadlineWatcher(ctx, s.tasks, deadlineWake, s.taskHandler.endDeadlineHit)
	loginWake := make(chan struct{}, 1)
	s.cfg.OIDC.OnChange = func() {
		select {
		case loginWake <- struct{}{}:
		default:
		}
	}
	// After replay: a stop between a user's removal and this file's write left
	// their identity linked to nobody.
	s.forgetPrunedUsers(s.cfg.OIDC.Users())
	go s.watchLogins(ctx, loginWake)

	// Coalesces the port-forward counters into forwards.status. One goroutine
	// for the whole server: the quantity moves per byte, so it can only be
	// published on a clock, and a per-forward publisher would have to
	// rediscover the coalescing each time.
	go s.taskHandler.runStatsSweeper(ctx)

	// Dial records start here, after WAL replay and the held-task watcher
	// (spec 2026-11-04 §1.2): a dialed connection skips the accept loop, so a
	// runner registered before replay would be told none of its held
	// children survive. Every stored record dials at once, which is what
	// lands a deliberate restart's re-adoption inside --hold-window.
	s.dials.Start(ctx)

	const shutdownGracePeriod = 2 * time.Second

	// Mount webui handlers when the caller supplied a mux and an embed FS
	// is configured. UDP-only callers skip both.
	if mux != nil && s.cfg.WebUIFS != nil {
		if _, err := fs.ReadFile(s.cfg.WebUIFS, "index.html"); err != nil {
			return fmt.Errorf("webui: index.html not in WebUIFS: %w", err)
		}
		if _, err := fs.Stat(s.cfg.WebUIFS, "static/main.wasm"); err != nil {
			return fmt.Errorf("webui: static/main.wasm missing (did you forget `make webui-build`?): %w", err)
		}
		// noCache stamps Cache-Control on responses when hot-reload mode is on,
		// so the browser always picks up freshly-rebuilt assets instead of a
		// heuristically-cached stale copy. No-op for embedded assets.
		noCache := func(w http.ResponseWriter) {
			if s.cfg.WebUINoCache {
				w.Header().Set("Cache-Control", "no-cache")
			}
		}
		// index.html is read from WebUIFS per request (not cached at startup)
		// so that --webui-dir / HARNESS_WEBUI_DIR hot-reload also covers index
		// edits. With the embedded FS this is an in-memory byte copy — cheap,
		// and "/" is hit only on page load.
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" {
				http.NotFound(w, r)
				return
			}
			indexBytes, err := fs.ReadFile(s.cfg.WebUIFS, "index.html")
			if err != nil {
				http.Error(w, "index.html unavailable", http.StatusInternalServerError)
				return
			}
			noCache(w)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(indexBytes)
		})
		staticFS, err := fs.Sub(s.cfg.WebUIFS, "static")
		if err != nil {
			return fmt.Errorf("webui: fs.Sub(static): %w", err)
		}
		staticServer := http.StripPrefix("/static/", http.FileServer(http.FS(staticFS)))
		gzipStaticCache := &gzipStaticFiles{}
		mux.Handle("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			noCache(w)
			// gzip compressible static assets. main.wasm is ~7.5 MiB uncompressed and
			// dominates first-load time, badly so over the port-forward tunnel (bulk
			// 64 KiB chunks over the interactive-tuned trsf relay). Only for clients
			// advertising gzip; Range is dropped since byte ranges and gzip don't mix
			// (the browser fetches the whole entity anyway).
			if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				// A file is compressed once per (modtime, size) and the result
				// served from memory: compressing 20 MiB of wasm on every page
				// load cost seconds of CPU on a small server host.
				if serveGzipStatic(w, r, staticFS, gzipStaticCache) {
					return
				}
				r.Header.Del("Range")
				gw := &gzipResponseWriter{rw: w}
				defer gw.Close()
				staticServer.ServeHTTP(gw, r)
				return
			}
			staticServer.ServeHTTP(w, r)
		}))
	}

	if mux != nil {
		logins, err := newOIDCHTTP(s.cfg.OIDC, func(user string) bool { return s.tasks.OwnerLive(taskIDFromHex(user)) })
		if err != nil {
			return fmt.Errorf("oidc: %w", err)
		}
		mux.Handle("/oidc/", logins)
	}

	// Spin the HTTP server only when both mux and httpAddr are present.
	// UDP-only servers skip this entirely; the connection-accept loop
	// below still runs against ep.
	// serverDone is CLOSED when the HTTP server stops, with serverErr set
	// before the close for a failure other than a requested shutdown. A close
	// rather than a send because two parties wait for that event: this loop
	// (a held stop leaves through it, below) and shutdownHTTP, which the hold
	// reaches through closeListeners. A single value went to one of them and
	// left the other blocked forever. nil when there is no HTTP listener,
	// which blocks the select's case as it always did.
	var (
		httpServer *http.Server
		serverDone chan struct{}
		serverErr  error
	)
	if mux != nil && httpAddr != "" {
		httpServer = &http.Server{Addr: httpAddr, Handler: mux, TLSConfig: s.cfg.TLS}
		serverDone = make(chan struct{})
		go func() {
			var err error
			if s.cfg.TLS != nil {
				// Certificates come from TLSConfig, so no file arguments.
				err = httpServer.ListenAndServeTLS("", "")
			} else {
				err = httpServer.ListenAndServe()
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				serverErr = err
			}
			close(serverDone)
		}()
	}

	shutdownHTTP := func() {
		if httpServer == nil {
			return
		}
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownGracePeriod)
		_ = httpServer.Shutdown(shutdownCtx)
		shutdownCancel()
		<-serverDone
	}
	// The hold sequence shuts the door mid-flight: once it has its acks, a
	// runner reconnecting to THIS server would be reconciled against a store
	// it is about to abandon. Registered rather than only deferred so
	// closeListeners can reach it.
	s.SetStopAccepting(shutdownHTTP)

	// waitConns tells every live peer we are going, then blocks (with a bound)
	// for the in-flight handleConnection goroutines to finish.
	//
	// It announces the close ITSELF rather than leaving it to each goroutine's
	// defer, because waiting for those to notice is not a plan on UDP. A
	// goroutine sits in trsf.AutoReceive, and what wakes it is the underlying
	// connection dying: on the WebSocket leg httpServer.Shutdown closes the
	// socket and every runner learns instantly, while on the UDP leg nothing
	// closes anything — so the goroutine never returns, its deferred SendClose
	// never runs, and the process exits having told the peer nothing.
	//
	// Measured 2026-09-10 on a UDP runner across a deliberate restart: the
	// server logged its own "connection drain timed out … may need to wait for
	// AutoGarbageCollect" warning, and the runner learned 68 SECONDS later —
	// not from a Close and not from a ping, but from objproto's inactivity GC
	// (`deleting inactive connection`). It then reconnected in 500 ms and was
	// re-adopted immediately, so the entire cost was DETECTION: a 90 s hold
	// window spent 77% of itself waiting for the runner to find out.
	//
	// Order is the point. SendClose only queues the packet, so every conn is
	// announced first, then one drain (the same 50 ms peer.Conn.Close relies on
	// — without scheduling slack the async packet queue can exit before the
	// packet leaves), and only then are the connections closed, which is what
	// releases the goroutines so the wait below can actually complete.
	waitConns := func() {
		s.activeConnsMu.Lock()
		conns := make([]streamingConn, 0, len(s.activeConns))
		for _, sc := range s.activeConns {
			conns = append(conns, sc)
		}
		s.activeConnsMu.Unlock()
		if len(conns) > 0 {
			for _, sc := range conns {
				_ = trsf.SendClose(sc)
			}
			time.Sleep(50 * time.Millisecond)
			for _, sc := range conns {
				_ = sc.Close()
			}
		}
		done := make(chan struct{})
		go func() {
			s.connWG.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(shutdownGracePeriod):
			s.cfg.Logger.Warn("server: connection drain timed out; some peers may need to wait for AutoGarbageCollect",
				"after", shutdownGracePeriod)
		}
	}

	defer s.authFailures.Flush()
	go objproto.AutoGarbageCollect(ep, 10*time.Second, 30*time.Second, 1*time.Minute, 5*time.Minute)
	go objproto.AutoKeyUpdate(ep, 1*time.Minute, objproto.DefaultKeyUpdateInterval)
	ch := ep.GetNewActiveConnectionChannel()
	// The progress snapshot, on every DELIBERATE stop (held or full: a finished
	// task's last line is worth keeping either way); a crash never reaches it.
	// Deferred, because a deliberate stop leaves this loop by more than one
	// branch: a held stop marks shuttingDown and closes the listeners, so the
	// loop returns through serverDone and main exits BEFORE the root context
	// is cancelled (measured: a SIGTERM'd harness-server wrote nothing while
	// this was gated on ctx alone); a full stop cancels ctx, which also closes
	// ch, so either of those branches may be the one taken.
	defer func() {
		if (ctx.Err() == nil && !s.shuttingDown.Load()) || s.cfg.DataDir == "" {
			return
		}
		if err := writeProgressSnapshot(s.cfg.DataDir, s.tasks); err != nil {
			s.cfg.Logger.Warn("shutdown: progress snapshot not written", "err", err)
			return
		}
		s.cfg.Logger.Info("shutdown: progress snapshot written", "path", progressSnapshotPath(s.cfg.DataDir))
	}()
	for {
		select {
		case <-ctx.Done():
			// The hold has already run, BEFORE this cancellation, in the
			// signal path (cmd/harness-server/main.go). It has to: cancelling
			// this context tears down the endpoint, so an exchange started
			// here talks over sockets that are already gone — measured, and it
			// looked exactly like a working hold on the runner side right up
			// to "no ack in time" on this one.
			//
			// RunHoldSequence is idempotent enough for a caller that arrives
			// here without one having run (an embedded server, a test), so it
			// stays reachable as the fallback rather than being removed.
			if s.tasks.CountByStatus(protocol.TaskStatus_Held) == 0 {
				if held := s.RunHoldSequence(); held > 0 {
					s.cfg.Logger.Info("shutdown: tasks held for the next server", "count", held)
				}
			}
			sessionsCancel()
			shutdownHTTP()
			waitConns()
			return ctx.Err()
		case <-serverDone:
			if serverErr != nil {
				return fmt.Errorf("http server: %w", serverErr)
			}
			waitConns()
			return nil
		case session, ok := <-ch:
			if !ok {
				shutdownHTTP()
				waitConns()
				return nil
			}
			s.connWG.Add(1)
			go func() {
				defer s.connWG.Done()
				s.handleConnection(ctx, session)
			}()
		}
	}
}

// dropConnsForPrincipal closes every live connection whose principal is
// taskIDHex and returns how many were closed. Its callers: set_caps when a
// re-grant removes authority, and the end of a credential task (OnCancel).
//
// Each one is closed as kickConn closes it: a wire close first, so the peer
// learns now instead of from its GC about a minute later. For set_caps that is
// a narrowed agent's harness-cli reconnecting at once under the new grant
// rather than sitting on a dead connection; for a credential it is the script
// told its key is finished.
//
// One close tears down every stream on that connection at once — attach, file
// transfer, port forwards — which is why a revoked grant is enforced here
// rather than per stream type (file transfers keep no registry at all).
//
// What gets closed is what the task opened OUTWARD. A task's own PTY rides the
// runner connection, not its client connection, so a narrowed agent keeps
// running and simply finds its next harness-cli call reconnecting under the
// new authority.
func (s *Server) dropConnsForPrincipal(taskIDHex string) int {
	return s.dropConnsOf(taskIDHex, func(objproto.ConnectionID) bool { return true })
}

// dropStaleCredentialConns is TaskHandler.DropStaleCredentialConns: the
// credential's connections that hold nothing any more (principalRecord — its
// key replaced, or the credential ended). One that proved the current key of
// a live credential is left open: after a re-key it is the new holder's.
func (s *Server) dropStaleCredentialConns(taskIDHex string) int {
	return s.dropConnsOf(taskIDHex, func(cid objproto.ConnectionID) bool {
		return !gate.Resolve(gateFacts{s.taskHandler}, s.taskHandler.identityOf(cid)).Holds()
	})
}

// dropConnsOf closes the connections whose principal is taskIDHex and that
// victim selects.
func (s *Server) dropConnsOf(taskIDHex string, victim func(cid objproto.ConnectionID) bool) int {
	var victims []streamingConn
	s.activeConnsMu.Lock()
	for cid, sc := range s.activeConns {
		p := s.taskHandler.lookupPrincipal(cid)
		if p.Id != ([16]byte{}) && hex.EncodeToString(p.Id[:]) == taskIDHex {
			victims = append(victims, sc)
		}
	}
	s.activeConnsMu.Unlock()
	kept := victims[:0]
	for _, sc := range victims {
		if victim(sc.ConnectionID()) {
			kept = append(kept, sc)
		}
	}
	victims = kept

	// Closed outside the lock: teardown re-enters connection bookkeeping that
	// takes activeConnsMu itself, and so does kickConn.
	for _, sc := range victims {
		s.kickConn(sc.ConnectionID())
	}
	return len(victims)
}

// streamingConn wraps an objproto.Connection together with the trsf transport
// so handlers can both reply with single messages and create server-initiated
// streams for bulk responses.
type streamingConn struct {
	objproto.Connection
	trans          trsf.Transport
	connectedSince time.Time // stamped at activeConns register; used by ConnList
	// Set when the gate accepts: the runner key a role=runner connection
	// proved.
	authKey ed25519.PublicKey
	// gen is this connection's generation (TaskHandler.ConnectionStarted):
	// what its identity, forwards and execs are recorded under, so a client
	// reconnecting on the same id is told apart from it.
	gen uint64
}

// RTT is the round trip to the peer as the transport smooths it, 0 before one
// was measured.
func (c streamingConn) RTT() time.Duration {
	if c.trans == nil {
		return 0
	}
	// SmoothedRTT starts at a guess, not at 0.
	if st := c.trans.GetInternalState(); st != nil && st.MinRTTValid {
		return st.SmoothedRTT
	}
	return 0
}

// ConnGen is the connection's own generation (TaskHandler.connGenFor).
func (c streamingConn) ConnGen() uint64 { return c.gen }

// recordAuth stores what the gate accepted on the connection's activeConns
// entry, before the hello is dispatched, so the registration and the conn
// listing can read it.
func (s *Server) recordAuth(cid objproto.ConnectionID, key ed25519.PublicKey) {
	s.activeConnsMu.Lock()
	defer s.activeConnsMu.Unlock()
	if sc, ok := s.activeConns[cid]; ok {
		sc.authKey = key
		s.activeConns[cid] = sc
	}
}

// kickConn ends one connection from the server side, the way shutdown does:
// a wire close so the peer notices now (a local close alone leaves it to the
// peer's GC, about a minute), then the local close.
func (s *Server) kickConn(cid objproto.ConnectionID) {
	s.activeConnsMu.Lock()
	sc, ok := s.activeConns[cid]
	s.activeConnsMu.Unlock()
	if !ok {
		return
	}
	_ = trsf.SendClose(sc)
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = sc.Close()
	}()
}

// authOf is RunnerHandler.AuthOf.
func (s *Server) authOf(cid objproto.ConnectionID) ed25519.PublicKey {
	s.activeConnsMu.Lock()
	defer s.activeConnsMu.Unlock()
	return s.activeConns[cid].authKey
}

// DumpTrsfState logs each active connection's trsf internal state (debug aid;
// wired to SIGUSR1 on Unix). role=runner/client makes a stuck remote-forward
// relay visible — e.g. a runner conn whose recvStreams aren't draining.
func (s *Server) DumpTrsfState() {
	log := s.cfg.Logger
	// The same walk the trsf_state request reads, with the operator's own view,
	// so the log and the wire cannot disagree.
	rows, _ := s.trsfConnStates(operatorConnView)
	log.Info("trsf dump: begin", "conns", len(rows))
	for _, r := range rows {
		// Every counter the answerer sent, by its own name, rather than a
		// hand-listed subset. A measurement added to the transport reaches this
		// dump with no edit here — and one this build does not know still
		// appears, under the enum's numeric fallback, instead of vanishing.
		//
		// Read as DELTAS across two dumps. loopIters separates a run loop that
		// is blocked (frozen) from one that is busy-spinning (exploding) from
		// one that is merely congestion-blocked (advancing slowly); spuriousLoss
		// climbing with a transfer says the sending rate is being set by a
		// measurement error rather than by the path.
		kv := []any{"cid", string(r.Cid), "role", r.Role}
		for _, c := range r.Counters {
			kv = append(kv, c.Key.String(), c.Value)
		}
		log.Info("trsf dump: conn", kv...)
	}
	if s.taskHandler != nil {
		for _, pf := range s.taskHandler.pforwards().snapshot() {
			log.Info("trsf dump: port-forward", "fwd", pf.forwardID, "dir", pf.direction, "task", pf.taskIDHex, "runner", pf.runnerID, "client_cid", pf.clientCID)
		}
	}
	log.Info("trsf dump: end")
}

func (s streamingConn) CreateSendStream() trsf.SendStream { return s.trans.CreateSendStream() }

func (s streamingConn) CreateBidirectionalStream() trsf.BidirectionalStream {
	return s.trans.CreateBidirectionalStream()
}

func (s streamingConn) GetReceiveStream(id trsf.StreamID) trsf.ReceiveStream {
	return s.trans.GetReceiveStream(id)
}

func (s streamingConn) GetBidirectionalStream(id trsf.StreamID) trsf.BidirectionalStream {
	return s.trans.GetBidirectionalStream(id)
}

// SendDatagram relays one payload on trsf's datagram frame. Congestion
// controlled: the relay is bulk traffic, and the uncontrolled mode is for
// senders whose rate is bounded by construction, which a tunnel is not.
//
// The error is returned rather than logged here because the CALLER is what
// knows which forward the payload belonged to, and a drop that is not counted
// against a row is a drop no operator can find.
func (s streamingConn) SendDatagram(b []byte) error { return s.trans.SendDatagram(b) }

// MaxDatagramSize is what currently fits one packet on this connection. It
// moves with PLPMTUD, so the relay reads it per datagram.
func (s streamingConn) MaxDatagramSize() int { return s.trans.MaxDatagramSize() }

// handleConnection manages a single active objproto connection for its lifetime.
func (s *Server) handleConnection(ctx context.Context, session objproto.Connection) {
	// Defer close announcement so peers (runners / clients) see an explicit
	// trsf Close instead of waiting for ping-timeout (~15s) on server
	// shutdown / connection teardown. Symmetric with peer.Conn.Close on the
	// runner side; the 50ms drain matches project_peer_close_send_drain —
	// without scheduling slack the async pktQueue may exit before the Close
	// packet leaves the wire.
	defer func() {
		_ = trsf.SendClose(session)
		time.Sleep(50 * time.Millisecond)
		_ = session.Close()
	}()
	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Bridge objproto.Connection lifetime into connCtx so trsf.Streams
	// (and the AutoSend / AutoReceive loops) cancel the moment the
	// connection dies, instead of waiting for AutoReceive's natural
	// return. Without this, blocked recvStream.Read on any sub-stream
	// would only unblock once AutoReceive itself has exited.
	go func() {
		select {
		case <-session.Done():
		case <-connCtx.Done():
		}
		cancel()
	}()
	initialMTU, maxMTU := peer.MTUForTransport(session.ConnectionID().Transport)
	p := trsf.NewStreams(connCtx, true, initialMTU, maxMTU, session, s.cfg.Logger)
	// The consumer's datagram kinds. trsf carries no datagram kind of its own:
	// the byte in the packet's kind position IS this one, and the core asks
	// this predicate rather than decoding a wrapper. Every appwire kind sent
	// through SendDatagram has to be listed, or the peer's core routes it to
	// the control seam and it is never acknowledged.
	p.SetDatagramKinds(func(kind uint8) bool {
		switch appwire.AppKind(kind) {
		case appwire.AppKind_ForwardDatagram:
			return true
		}
		return false
	})
	subscriber := pubsub.NewSubscriber(session.ConnectionID(), p)
	defer subscriber.LeaveAll(s.pubsub)

	go trsf.AutoSend(connCtx, p, session, nil)

	var connGen uint64
	if s.taskHandler != nil {
		connGen = s.taskHandler.ConnectionStarted(session.ConnectionID())
	}
	wrapped := streamingConn{Connection: session, trans: p, connectedSince: time.Now(), gen: connGen}
	s.activeConnsMu.Lock()
	s.activeConns[session.ConnectionID()] = wrapped
	s.activeConnsMu.Unlock()
	// conn_opened: fires before authentication so failed-handshake / probe /
	// half-open conns are visible (role Unspecified, Identified=false).
	if s.onConnEvent != nil {
		s.onConnEvent(protocol.StatusEventKind_ConnOpened, wrapped)
	}
	defer func() {
		// conn_closed: fires in teardown, before the activeConns entry is removed,
		// so connInfoFor can still build the ConnInfo from the registered state.
		// The entry, not wrapped: it holds the runner key the gate accepted,
		// and the runner is out of the registry by now.
		if s.onConnEvent != nil {
			closing := wrapped
			s.activeConnsMu.Lock()
			if sc, ok := s.activeConns[session.ConnectionID()]; ok && sc.gen == connGen {
				closing = sc
			}
			s.activeConnsMu.Unlock()
			s.onConnEvent(protocol.StatusEventKind_ConnClosed, closing)
		}
		s.activeConnsMu.Lock()
		delete(s.activeConns, session.ConnectionID())
		s.activeConnsMu.Unlock()
		// After conn_closed, which still names the principal.
		if s.taskHandler != nil {
			s.taskHandler.ConnectionEnded(session.ConnectionID(), connGen)
		}
	}()

	gate := newPSKGate()
	gate.operatorPSK = s.cfg.OperatorPSK
	gate.serverKey = s.cfg.ServerKey
	gate.runnerKeys = s.cfg.RunnerKeys
	gate.cid = session.ConnectionID().String()
	gate.noteFailure = func(role, reason string) {
		s.authFailures.Note(session.ConnectionID().Addr.Addr(), role, reason)
	}
	if s.Board != nil {
		gate.TicketFor = s.Board.Registry().Ticket
	}
	gate.CredentialFor = func(tid protocol.TaskID, now time.Time) ([32]byte, CredentialState, bool) {
		return s.tasks.CredentialLive(hex.EncodeToString(tid.Id[:]), now)
	}
	gate.LoginKeysFor = func(tid protocol.TaskID, now time.Time) [][32]byte {
		return s.tasks.CredentialLoginKeys(hex.EncodeToString(tid.Id[:]), now)
	}
	// Pubsub only flows once the gate has fixed the role (AllowsMessage), so
	// reading it per JOIN reads the authenticated one.
	subscriber.SetAuthorizer(func(topic string) pubsub.JoinGrant {
		return s.authorizeJoin(s.taskHandler.identityOf(session.ConnectionID()), topic)
	})

	// Datagrams arrive on their own queue, not through AutoReceive's callback —
	// that is what being acknowledged costs, since the packet has to reach the
	// run loop first. So they need their own pump.
	//
	// It reads gate.Authed() per datagram rather than being started after the
	// handshake: the pump has to exist before the first packet can arrive, and
	// an unauthenticated connection must not be able to reach the forward
	// registry at all. Same fail-closed rule the message path applies, stated
	// where the datagram path can honour it.
	go s.pumpForwardDatagrams(connCtx, wrapped, p, gate.Authed)

	trsf.AutoReceive(connCtx, p, session, func(msg *objproto.Message, err error) {
		if err != nil {
			// Includes io.EOF on peer-sent Close; AutoReceive returns next.
			s.cfg.Logger.Info("server: AutoReceive callback err", "cid", session.ConnectionID().String(), "err", err)
			return
		}
		if msg == nil || len(msg.Data) == 0 {
			return
		}
		// PSK gate: first message must be [0x45]+PskAuthRequest (merged handshake).
		// Identity is required regardless of PSK config (fail-closed).
		isPSKMsg, shouldClose, accepted := gate.Check(msg.Data, session.GetTranscript(), func(resp []byte) {
			session.SendMessage(resp) //nolint:errcheck
		})
		if isPSKMsg || !gate.Authed() {
			if shouldClose {
				if st, ok := gate.Rejected(); ok {
					s.noteDialRefusal(session.ConnectionID(), "refused by the server's gate: "+st.String())
				}
				trsf.SendClose(session) //nolint:errcheck
				cancel()
			}
			if accepted != nil {
				// Auth succeeded: record who the peer proved to be
				// (pskDispatchIdentity). A runner's hello is re-encoded as
				// [0x43]+RunnerMessage{Kind:Hello,...} and dispatched, so
				// RunnerHandler.Handle registers it.
				s.recordAuth(session.ConnectionID(), gate.RunnerKey())
				if !pskDispatchIdentity(s.dispatcher, wrapped, accepted, gate.CredentialKey()) {
					// Before the close: a message pipelined behind the
					// request must find the gate shut (RefuseIdentity).
					gate.RefuseIdentity()
					_ = trsf.SendClose(session)
					cancel()
				}
			}
			return
		}
		kind := appwire.AppKind(msg.Data[0])
		if kind == appwire.AppKind_PskAuth {
			return // stray PskAuth after auth complete — discard
		}
		if !gate.AllowsMessage(msg.Data) {
			s.cfg.Logger.Warn("server: message outside authenticated role", "cid", session.ConnectionID().String(), "kind", kind)
			_ = trsf.SendClose(session)
			cancel()
			return
		}
		if kind == appwire.AppKind_Pubsub {
			// HandleMessage already returns the response wire-kind prefixed.
			if resp := subscriber.HandleMessage(s.pubsub, msg.Data[1:]); resp != nil {
				session.SendMessage(resp) //nolint:errcheck
			}
			return
		}
		s.dispatcher.Dispatch(wrapped, msg.Data)
	})

	// Connection closed: clean up agent state, deregister runner, and trigger rescheduling.
	cid := session.ConnectionID().String()
	s.cfg.Logger.Info("server: connection closed, deregistering", "cid", cid)
	// Clean up any dial origin that was stashed at OnDialed time but not yet
	// consumed by the Hello handler (connection closed before Hello arrived).
	s.takePendingDialOrigin(session.ConnectionID())
	s.removeAgentConn(session.ConnectionID())
	// A runner message still waiting for its body is finished or abandoned
	// BEFORE the registry forgets this connection: a registration completing
	// after Remove would never be removed (bodies-streamed spec B11).
	s.runnerHandler.ConnectionClosing(session.ConnectionID())
	s.registry.Remove(session.ConnectionID())
	s.scheduler.Tick()
}

// RegisteredRunners returns a snapshot of currently registered runners.
// Test-only accessor; production code reads via the publishRunnerEvent
// hooks. Delegates to Registry.List, which already returns value snapshots
// independent of the internal map.
func (s *Server) RegisteredRunners() []RunnerEntry {
	return s.registry.List()
}

// ConnList builds a point-in-time snapshot of all live objproto connections,
// joined with the client-identity map (Caller → ConnRole + principal task)
// and the runner registry (CID → ConnRole_Runner).
//
// v is the caller's connView (connViewOf): which rows connInfoFor shows it.
// The conns.status stream filters by the same rule, so the snapshot and the
// stream cannot disagree.
//
// This is the server-side half; TaskHandler.HandleListConns is the RPC handler
// that calls it (wired via TaskHandler.ConnListFn in Server.New).
func (s *Server) ConnList(v connView) []protocol.ConnInfo {
	s.activeConnsMu.Lock()
	snapshot := make([]streamingConn, 0, len(s.activeConns))
	for _, c := range s.activeConns {
		snapshot = append(snapshot, c)
	}
	s.activeConnsMu.Unlock()

	infos := make([]protocol.ConnInfo, 0, len(snapshot))
	for _, sc := range snapshot {
		info := s.connInfoFor(sc, v)
		if info != nil {
			infos = append(infos, *info)
		}
	}
	// Deterministic order: activeConns is a Go map (randomized iteration), so
	// without this the snapshot row order — and the WebUI's IP-cluster layout —
	// would reshuffle on every poll. Cid is "transport:ip:port-id", so sorting
	// by it groups connections from the same address together (the ip:port sorts
	// before the trailing -id), then disambiguates by the per-connection id.
	sort.Slice(infos, func(i, j int) bool {
		return string(infos[i].Cid) < string(infos[j].Cid)
	})
	return infos
}

// connView is what a caller may be shown of the connection list: its
// visibility of tasks (all, allowed), for every row but a runner's, and its
// runner view, asked of the runner's key, for a runner's row (runner-view spec
// §5.2). The two are
// independent: a global view of tasks shows no runner row without runner_view,
// and runner_view shows runner rows to a confined caller.
type connView struct {
	all     bool
	allowed map[string]bool
	runners func(key []byte) bool
}

// operatorConnView shows every row: the operator's view, and the full row an
// event is encoded from before it is filtered per subscriber.
var operatorConnView = connView{all: true, runners: func([]byte) bool { return true }}

// connViewOf is p's connView.
func connViewOf(p gate.Principal) connView {
	all, allowed := p.VisibleSet()
	return connView{all: all, allowed: allowed, runners: p.RunnerView().Shows}
}

// connInfoFor derives a protocol.ConnInfo for one active connection, or nil
// when v does not show it.
func (s *Server) connInfoFor(sc streamingConn, v connView) *protocol.ConnInfo {
	cid := sc.ConnectionID()

	// Derive role + principal from identity map and runner registry.
	var role protocol.ConnRole
	var surface protocol.ClientSurface
	var principal protocol.TaskID
	var principalRunner protocol.RunnerID
	var identified bool
	runnerKey := []byte(sc.authKey)

	// Check runner registry first (a runner conn is in no client map).
	if entry, ok := s.registry.GetByConnectionID(cid); ok {
		role = protocol.ConnRole_Runner
		identified = true
		// Which runner PROCESS this connection belongs to. The registry entry
		// was already in hand here and discarded; before the identity split the
		// cid answered this by accident, because a runner's identity WAS its
		// connection id. Now nothing else can join a conn row to the runner
		// that owns it -- including TaskInfo.assigned_to, which is an identity.
		principalRunner = entry.Identity
		runnerKey = entry.Key
	} else if sc.authKey != nil {
		// It proved a runner key and is not registered: before its hello is
		// recorded, or after its registration went (conn_closed). It is a
		// runner's connection either way, so its row follows the runner view.
		role = protocol.ConnRole_Runner
	} else if s.taskHandler != nil {
		caller := s.taskHandler.lookupCaller(cid)
		surface = caller.Surface
		// The mapping is shared with the client that reports about itself, so
		// one connection cannot be given two roles by the two ends.
		role = protocol.ConnRoleForCaller(caller)
		// Unspecified means the handshake has not completed, which is the only
		// thing "not identified" means here.
		identified = role != protocol.ConnRole_Unspecified
		// A credential connection has a principal task as an agent's does
		// (credential-tasks D6), so its row names it and confined callers see
		// it exactly when they see that task.
		if caller.Kind.ActsAsTask() {
			principal = s.taskHandler.lookupPrincipal(cid)
		}
	}

	if role == protocol.ConnRole_Runner {
		// A runner's row follows runner_view alone: it names the runner.
		if !v.runners(runnerKey) {
			return nil
		}
	} else if !v.all {
		// Every other row follows the visibility of tasks: for a confined
		// caller, an agent or credential conn whose principal task is in the
		// allowed set. Unidentified and other client conns are not visible to
		// confined callers (they have no principal task link).
		principalHex := hex.EncodeToString(principal.Id[:])
		if !v.allowed[principalHex] {
			return nil
		}
	}

	info := &protocol.ConnInfo{
		Role:            role,
		Surface:         surface,
		ConnectedAt:     uint64(sc.connectedSince.UnixNano()),
		PrincipalTask:   principal,
		PrincipalRunner: principalRunner,
	}
	info.SetIdentified(identified)
	info.SetCid([]byte(cid.String()))
	return info
}

// Tasks returns the server's TaskStore. Intended for test/introspection use
// only; production code mutates the store only through the server's lifecycle
// hooks (Create, Assign, Finish, Cancel, etc.).
func (s *Server) Tasks() *TaskStore {
	return s.tasks
}

// SetBoard wires an agentboard.Board into all handlers that participate in the
// ticket lifecycle (Dispatcher, TaskHandler, RunnerHandler). Call this after
// New and before Run. Task 9 (cmd/harness-server/main.go) is responsible for
// constructing the Board and calling this method; tests that exercise the ticket
// flow construct a Board and set it directly on the individual handler structs.
// failAndRevokeTasksOf cleans up after a runner disconnect: every task that was
// active on it is marked Failed AND has its agentboard registration revoked.
// MarkFailed is idempotent, so this is safe when TaskFinished already handled
// some of them.
//
// The Revoke is the half that used to be missing. A runner going away kills the
// processes it spawned, but the board kept their taskStates: each one holds the
// task's subscriptions, so Board.Send went on matching it forever — pinging it
// and firing task_wake for a process that no longer exists — and the topic GC
// inside Revoke never ran because anyTaskMatchesLocked still saw a subscriber.
// A later resume registers the same task under the new runner's id, so the
// operator board then shows one task twice. This mirrors what TaskFinished
// already does (Finish + UnbindTask + Revoke); only the disconnect path was
// short.
//
// UnbindTask is deliberately absent: the runner entry itself is being removed,
// so its ActiveTasks set goes with it.
func (s *Server) failAndRevokeTasksOf(runnerID objproto.ConnectionID, snap RunnerEntry) {
	for taskID := range snap.ActiveTasks {
		s.tasks.MarkFailed(taskID, "runner_disconnected")
		boardRevokeTask(s.Board, snap.Identity, taskID)
	}
}

func (s *Server) SetBoard(b *agentboard.Board) {
	s.Board = b
	s.dispatcher.Board = b
	s.taskHandler.Board = b
	s.runnerHandler.Board = b
	s.wireAgentBoardWake(b)
	// Reach is decided from the task store on every board read and publish;
	// without this the board allows nothing (agentboard.SetReach, B4).
	b.SetReach(storeReach{s.tasks})
	// Each message freezes its sender task's display name (from_name).
	b.SetNameSource(func(tid protocol.TaskID) string {
		e, _ := s.tasks.Get(hex.EncodeToString(tid.Id[:]))
		return e.Name
	})
}

// onDialed receives every connection the server made (one-shot dial, via
// dial, dial record): it stashes the origin for the Hello handler and runs the
// ordinary connection path. connCtx is the server root context (long-lived);
// the ECDH-timeout context lives only inside the dial and is already cancelled
// by the time this runs. origin.OnClosed fires when the connection ends.
func (s *Server) onDialed(connCtx context.Context, conn objproto.Connection, origin *DialOrigin) {
	if origin != nil {
		s.pendingDialOriginMu.Lock()
		s.pendingDialOrigin[conn.ConnectionID()] = origin
		s.pendingDialOriginMu.Unlock()
	}
	s.connWG.Add(1)
	go func() {
		defer s.connWG.Done()
		s.handleConnection(connCtx, conn)
		if origin != nil && origin.OnClosed != nil {
			origin.OnClosed()
		}
	}()
}

// dialWithOrigin dials one runner address the way server dial-runner does,
// with the given origin. Fails until Run has built the endpoint.
func (s *Server) dialWithOrigin(ctx context.Context, cid objproto.ConnectionID, origin *DialOrigin) error {
	ep := s.dataPlaneEndpoint.Load() // published by Run once the listener is up
	if ep == nil {
		return errors.New("server endpoint not up yet")
	}
	h := &DialRunnerHandler{Logger: s.cfg.Logger, Endpoint: *ep, OnDialed: s.onDialed}
	return h.DialCandidate(ctx, cid, origin)
}

// dialViaWithOrigin dials target THROUGH the registered runner via, with the given origin: a
// dial record's relayed dial. The relay setup is the one `server dial-runner --via` does;
// what differs is that the record's origin (key, callbacks) rides along. Fails until Run has
// built the endpoint; a non-Ok relay status is an error naming it.
func (s *Server) dialViaWithOrigin(ctx context.Context, target objproto.ConnectionID, via protocol.RunnerID, origin *DialOrigin) error {
	ep := s.dataPlaneEndpoint.Load()
	if ep == nil {
		return errors.New("server endpoint not up yet")
	}
	h := &DialRunnerHandler{Logger: s.cfg.Logger, Endpoint: *ep, OnDialed: s.onDialed,
		ResolveVia: s.resolveVia, ViaSendEstablishRelay: s.sendEstablishRelayRequest}
	if resp := h.HandleWithViaOrigin(ctx, protocol.ConnIDFromObjproto(target), via, origin); resp.Status != protocol.DialRunnerStatus_Ok {
		return fmt.Errorf("relay dial: %v", resp.Status)
	}
	return nil
}

// noteDialRefusal tells the dialer that made cid why it was refused before its
// hello was handled — without consuming the origin, which teardown removes.
func (s *Server) noteDialRefusal(cid objproto.ConnectionID, reason string) {
	s.pendingDialOriginMu.Lock()
	o := s.pendingDialOrigin[cid]
	s.pendingDialOriginMu.Unlock()
	if o != nil && o.OnRefused != nil {
		o.OnRefused(reason)
	}
}

// takePendingDialOrigin removes and returns the DialOrigin stashed for the given
// conn CID. nil means the server did not make this connection: it was accepted,
// so the runner dialed in. Called by RunnerHandler's Hello case, and from
// handleConnection's teardown to clean up an origin no Hello consumed.
func (s *Server) takePendingDialOrigin(cid objproto.ConnectionID) *DialOrigin {
	s.pendingDialOriginMu.Lock()
	defer s.pendingDialOriginMu.Unlock()
	o := s.pendingDialOrigin[cid]
	delete(s.pendingDialOrigin, cid)
	return o
}

// deliverEstablishRelayResponse routes an inbound EstablishRelayResponse to
// the goroutine that sent the matching request. Called from
// RunnerHandler.Handle (case EstablishRelayResponse) on the runner's
// registered ConnHandle. Drops the message silently if no waiter is
// registered (e.g. the request timed out before the response arrived, or
// the runner sent an unsolicited reply).
func (s *Server) deliverEstablishRelayResponse(conn ConnHandle, resp protocol.EstablishRelayResponse) {
	cid := conn.ConnectionID()
	s.relayRespChMu.Lock()
	ch, ok := s.relayRespCh[relayWaitKey{conn: cid, slot: resp.SlotId}]
	s.relayRespChMu.Unlock()
	if !ok {
		s.cfg.Logger.Warn("server: EstablishRelayResponse without waiter",
			"runner", cid.String(), "slot_id", resp.SlotId, "status", resp.Status)
		return
	}
	select {
	case ch <- resp:
	default:
		// Buffer is size 1; full means the waiter already consumed and we
		// somehow saw a duplicate, OR the channel was closed by a replacement
		// (already drained by the close-path). Either way: log + drop.
		s.cfg.Logger.Warn("server: dropped EstablishRelayResponse (channel full or closed)",
			"runner", cid.String(), "status", resp.Status)
	}
}

// sendEstablishRelayRequest is the ViaSendEstablishRelay hook wired into
// TaskHandler / DialRunnerHandler. It sends an EstablishRelayRequest over
// entry.Conn (the proxy_runner's already-registered ConnHandle) and waits
// for the matching EstablishRelayResponse, routed to the per-entry response
// channel by RunnerHandler.Handle (case EstablishRelayResponse).
//
// Waiters are per (proxy_runner, slot_id), so requests for different slots run
// side by side. A second request for the SAME slot on the same proxy_runner
// replaces the first waiter, which then fails at once ("superseded").
// relayWaitKey names one EstablishRelay waiter: the proxy_runner's connection
// and the slot the request set up, which the response echoes.
type relayWaitKey struct {
	conn objproto.ConnectionID
	slot uint16
}

func (s *Server) sendEstablishRelayRequest(ctx context.Context, entry *RunnerEntry, req protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error) {
	if entry == nil || entry.Conn == nil {
		return protocol.EstablishRelayResponse{}, fmt.Errorf("nil entry / Conn")
	}
	connCID := entry.Conn.ConnectionID()
	key := relayWaitKey{conn: connCID, slot: req.SlotId}

	// Register the per-(conn, slot) response channel BEFORE sending so we cannot miss
	// a fast reply that arrives between SendMessage return and the select below.
	respCh := make(chan protocol.EstablishRelayResponse, 1)
	s.relayRespChMu.Lock()
	prev, hadPrev := s.relayRespCh[key]
	s.relayRespCh[key] = respCh
	s.relayRespChMu.Unlock()
	if hadPrev {
		// Earlier waiter is shadowed; signal it via close so its select unblocks
		// (it'll see the zero-value status and surface as ViaRelayFailed).
		// This is a defensive path — at dogfood scale we expect no overlap.
		close(prev)
		s.cfg.Logger.Warn("server: replacing in-flight relay waiter for the same slot",
			"via", connCID.String(), "slot_id", req.SlotId)
	}
	defer func() {
		s.relayRespChMu.Lock()
		// Only delete if our own channel is still the registered one; a later
		// call may have already replaced it.
		if cur, ok := s.relayRespCh[key]; ok && cur == respCh {
			delete(s.relayRespCh, key)
		}
		s.relayRespChMu.Unlock()
	}()

	var rr protocol.RunnerRequest
	rr.Kind = protocol.RunnerRequestType_EstablishRelay
	rr.SetEstablishRelay(req)
	if err := sendRunnerRequest(entry.Conn, &rr); err != nil {
		return protocol.EstablishRelayResponse{}, fmt.Errorf("send EstablishRelayRequest: %w", err)
	}

	select {
	case <-ctx.Done():
		return protocol.EstablishRelayResponse{}, ctx.Err()
	case resp, ok := <-respCh:
		if !ok {
			// Channel was closed by a later replacement.
			return protocol.EstablishRelayResponse{}, fmt.Errorf("relay waiter superseded")
		}
		return resp, nil
	}
}

// gzipResponseWriter wraps an http.ResponseWriter to gzip the body. It holds the
// underlying writer in a field (rather than embedding) on purpose: embedding would
// promote io.ReaderFrom/http.Flusher, and net/http's ServeContent would then copy
// file bytes straight to the underlying writer via ReadFrom — bypassing the gzip
// stream while Content-Encoding: gzip is set, i.e. a corrupt response. Compression
// is decided at WriteHeader: only 200s get gzipped, so 304/Range/error replies pass
// through untouched.
type gzipResponseWriter struct {
	rw       http.ResponseWriter
	gz       *gzip.Writer
	gzipping bool
	wrote    bool
}

func (w *gzipResponseWriter) Header() http.Header { return w.rw.Header() }

func (w *gzipResponseWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	if status == http.StatusOK {
		h := w.rw.Header()
		h.Del("Content-Length") // length differs after compression
		h.Del("Accept-Ranges")  // ranges are meaningless on the gzipped entity
		h.Set("Content-Encoding", "gzip")
		h.Add("Vary", "Accept-Encoding")
		w.gzipping = true
	}
	w.rw.WriteHeader(status)
	if w.gzipping {
		w.gz = gzip.NewWriter(w.rw)
	}
}

func (w *gzipResponseWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.gzipping {
		return w.gz.Write(b)
	}
	return w.rw.Write(b)
}

func (w *gzipResponseWriter) Close() error {
	if w.gz != nil {
		return w.gz.Close()
	}
	return nil
}

// The server's own reads, for its event hooks and wiring (registered in New):
// named so that G2 (server/gate/storeaccess.go) lists each, not New as a
// whole. A request handler holds no *Server, but three of these are wired
// into TaskHandler func fields a request path calls -- resolveVia
// (ResolveVia, dial-runner --via), runnerByConn (RunnerTrsfStateFn) and
// liveTasks (RestorableFn) -- each behind its verb's own bit; G2 does not
// follow a call through a func field (storeaccess.go says so).

// eventTask is a task's record, for a status event or a lifecycle hook about it.
func (s *Server) eventTask(id string) (TaskEntry, bool) { return s.tasks.Get(id) }

// eventSchedule is the schedule a task is bound to, for its status event.
func (s *Server) eventSchedule(taskID string) (string, bool) { return s.cfg.Schedules.BoundTo(taskID) }

// eventIssue is the issue whose decision started task id, if one did.
func (s *Server) eventIssue(taskID string) (string, bool) {
	if s.cfg.Issues == nil {
		return "", false
	}
	return s.cfg.Issues.IssueOfTask(taskID)
}

// liveTasks reports whether a task is live, for the restore scope.
func (s *Server) liveTasks(id string) bool { return s.tasks.Live(id) }

// resolveVia is the live runner a dial-runner --via names.
func (s *Server) resolveVia(r protocol.RunnerID) (*RunnerEntry, bool) {
	return s.registry.GetLiveByIdentity(r)
}

// runnerByConn is the runner on a connection, for its trsf state.
func (s *Server) runnerByConn(cid objproto.ConnectionID) (RunnerEntry, bool) {
	return s.registry.Get(cid)
}

// runnerKeyBinding is the tasks a runner key is bound to (true with none when
// no enrollment store is configured).
func (s *Server) runnerKeyBinding(key ed25519.PublicKey) ([]protocol.TaskID, bool) {
	if s.cfg.RunnerKeys == nil {
		return nil, true
	}
	rec, ok := s.cfg.RunnerKeys.Lookup(key)
	return rec.Bound, ok
}

// credentialRevived reports whether credential id is live again (a re-key
// revived it while its end was published).
func (s *Server) credentialRevived(id string) bool {
	state, found := s.tasks.CredentialStateOf(id, time.Now())
	return found && state == CredentialLive
}
