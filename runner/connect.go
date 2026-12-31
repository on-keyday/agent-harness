package runner

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/buildinfo"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/hostlog"
	"github.com/on-keyday/agent-harness/iplink"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
	"github.com/on-keyday/objtrsf/trsf"
)

// agentBinBase is the basename of the agent binary the runner runs, for peer
// identification over the wire. Empty stays empty (callers treat "" as unknown).
func agentBinBase(agentBin string) string {
	if agentBin == "" {
		return ""
	}
	return filepath.Base(agentBin)
}

// skillsInjected reports whether every root injects .claude/{settings.json,skills}
// for its tasks: RunnerHello.skills_injected's meaning since per-root modes
// (roots-file spec §5.3).
func skillsInjected(roots []Root) bool {
	for _, r := range roots {
		if !r.Inject {
			return false
		}
	}
	return true
}

// rootsOf is the roots cfg serves: Roots, or AllowedRoots under the
// runner-wide NoWorktree / ForceInjectHarnessSettings.
func rootsOf(cfg Config) []Root {
	if cfg.RootsState != nil {
		return cfg.RootsState.Load().Roots
	}
	if cfg.Roots != nil {
		return cfg.Roots
	}
	return RootsFromFlags(cfg.AllowedRoots, cfg.NoWorktree, cfg.ForceInjectHarnessSettings)
}

// configInUse is the roots-file configuration of cfg, as the flags make it
// for a runner started without a file.
func configInUse(cfg Config) RootsConfig {
	if cfg.RootsState != nil {
		return cfg.RootsState.Load()
	}
	return RootsConfig{Roots: rootsOf(cfg), MaxTasks: max(cfg.MaxTasks, 1)}
}

// profilesOf is the agent profiles cfg serves now.
func profilesOf(cfg Config) ProfileSet {
	if cfg.AgentsState != nil {
		return cfg.AgentsState.Load()
	}
	return cfg.Profiles
}

// Config holds the configuration for the runner connection.
type Config struct {
	// ServerCandidates are the server addresses this runner dials, tried in
	// order until one answers. Empty in listen mode, where the server dials the
	// runner and there is no address to try. Held as text so every attempt
	// re-resolves — see the type's comment for why that is load-bearing.
	ServerCandidates ServerCandidates

	// RunnerID identifies this runner PROCESS, and must be minted ONCE by the
	// caller before PersistLoop starts — NewRunnerID does it. Minting it per
	// connection instead would silently undo the whole point: the server would
	// see a different runner on every reconnect, agent credentials would keep
	// expiring exactly as they used to, and nothing would look broken.
	//
	// A restart SHOULD change it: the value differing is what tells the server
	// the children this runner had are gone.
	RunnerID protocol.RunnerID

	// HostLog reads this runner's process log for RunnerRequestType_HostLog (pillar C).
	HostLog *hostlog.Reader

	// Roots are the repos this runner serves with their worktree and inject
	// modes (--roots-file). When nil, AllowedRoots with NoWorktree /
	// ForceInjectHarnessSettings describe them (--roots).
	Roots []Root
	// RootsState, when set, is the current roots and max_tasks, which a
	// reread of the roots file replaces (roots-reload spec §5.2); it wins
	// over Roots, AllowedRoots and MaxTasks.
	RootsState *RootsState
	// RootsWatcher, when set, rereads the roots file; each connection tells
	// it once its hello has registered the runner (OnConnected).
	RootsWatcher *RootsWatcher
	// udpEndpoint: the endpoint listens on a udp port others can be told, so a
	// roots file's observer can be served. Set by ListenAndServe.
	udpEndpoint bool
	// HostStats, when set, reports this runner's machine; each connection
	// tells it once its hello is answered (OnConnected), so the server has a
	// reading at once rather than up to HostStatsInterval later.
	HostStats    *HostStatsReporter
	AllowedRoots []string // absolute repo paths this runner serves; a task's repo must equal one
	MaxTasks     int      // maximum concurrent tasks (0 → defaults to 1)
	Hostname     string   // hostname reported in Hello (empty → no hostname sent)

	// Profiles is the set of agent launch profiles this runner exec's: the
	// default profile (basename becomes RunnerHello.agent_bin) plus any
	// extra profiles (advertised as RunnerHello.agent_profiles). See
	// runner/agent_profile.go and buildRunnerHello.
	Profiles ProfileSet
	// AgentsState, when set, is the current profiles, which a reread of the
	// agents file replaces; it wins over Profiles.
	AgentsState *AgentsState
	// AgentsWatcher, when set, rereads the agents file; told of each
	// connection as RootsWatcher is.
	AgentsWatcher *AgentsWatcher

	// TranscriptHelper is --transcript-helper (Session.TranscriptHelper).
	TranscriptHelper string

	Logger *slog.Logger
	// ServerPubKey, when non-nil, is the server's Ed25519 public key: the
	// handshake refuses a PskAuthResponse whose signature does not verify
	// against it, and every spawned agent gets it as HARNESS_SERVER_PUBKEY.
	// nil = no verification. agent-runner resolves it at startup.
	ServerPubKey ed25519.PublicKey
	// RunnerKey is this runner's enrolled Ed25519 key (--runner-key-file),
	// which signs the transcript under AuthRole.runner.
	RunnerKey ed25519.PrivateKey
	// NotEnrolledOnce, when set, makes the first not_enrolled refusal log the
	// key and the command that enrolls it; later attempts log through
	// PersistLoop as usual. Shared across reconnects, so main sets it.
	NotEnrolledOnce *sync.Once

	// NoWorktree disables the per-task git worktree creation. Tasks run with
	// cwd = the request's RepoPath. Settings/skills injection and worktree
	// cleanup are skipped by default. See spec
	// docs/superpowers/specs/2026-05-08-runner-no-worktree-mode-design.md.
	NoWorktree bool

	// ForceInjectHarnessSettings is only meaningful with NoWorktree=true:
	// it re-enables WriteAgentSettings / WriteAgentSkills (target = RepoPath).
	// Worktree cleanup remains disabled in NoWorktree mode regardless.
	ForceInjectHarnessSettings bool

	// AgentSkillsFS, when non-nil, replaces the embedded skill tree as the
	// source WriteAgentSkills copies into each task worktree. agent-runner sets
	// it from --agentskills-dir (an os.DirFS). Since it is read per task assign
	// rather than at process start, an edited SKILL.md reaches the next task
	// without restarting the runner — which the embedded copy cannot do, a
	// running process keeping its loaded binary across `make build`.
	AgentSkillsFS fs.FS

	// TunOpener creates an ip link's tun device. nil means iplink.OpenTun, the
	// real kernel device; an in-process test passes a fake.
	TunOpener iplink.Opener

	// ControlBudgetOverride, when > 0, is a test's datagram budget: the
	// connection's control messages are checked against it as if they rode
	// udp, so a loopback test reaches the streamed path (sinkFor).
	ControlBudgetOverride int
	// PostHelloBudgetOverride, when > 0, replaces ControlBudgetOverride for
	// the messages after the hello (the hold ack, a RunnerConfig): a test
	// streams a small ack while the hello's own streamed form still fits.
	PostHelloBudgetOverride int

	// PingInterval overrides peer.DialConfig.PingInterval (default 15s).
	PingInterval time.Duration

	// Tasks is this runner PROCESS's task registry, and supplying it is what
	// enables holding tasks across a deliberate server restart. Like RunnerID
	// it must be minted ONCE by the caller, before PersistLoop starts: a
	// registry made per connection would take every held child's cancel func
	// with it when the link drops, which is the exact thing a hold prevents.
	// nil is fine and means "no holds" — Session then makes its own per
	// connection and everything behaves as it did before.
	Tasks *TaskRegistry

	// ProcessCtx is the context task goroutines are rooted at when Tasks is
	// supplied. It must OUTLIVE any single connection, or a disconnect
	// cancels every held child by parentage and the hold is inert. The
	// disconnect decision becomes explicit instead: see
	// Session.cancelTasksUnlessHeld.
	ProcessCtx context.Context

	// ProxyVia, when non-empty, is propagated into spawned agent env as
	// HARNESS_PROXY_VIA_RUNNER (Phase B). ListenAndServe sets this from its
	// listen addr; dial mode leaves it empty.
	ProxyVia string

	// OnLeave is called when the server asks this runner to leave (runner
	// kick). agent-runner cancels the process context: the tasks end, the
	// connection closes, and the process exits 0 without reconnecting.
	OnLeave func(by string)
}

// RunHandle wraps the live connection + session so Connect and OnConnect can
// be called by separate callers (e.g. cli.PersistLoop).
type RunHandle struct {
	pc      *peer.Conn
	session *Session
	sender  *peerSender
	cfg     Config

	pskRespCh chan connauth.PskAuthReply
	closeOnce sync.Once

	// Control-message handling spans two phases. During the merged handshake
	// (Connect) the server re-dispatches the embedded RunnerHello and replies
	// RunnerHelloResponse — and may OpenExec — BEFORE OnConnect installs the
	// runner-control dispatcher. The persistent handler set in Connect buffers
	// such non-PSK messages here while ctlDispatch is nil, then OnConnect sets
	// ctlDispatch and replays the buffer. Dropping these (as the old
	// "ignore non-PSK" handler did) loses the canonical RunnerID, so spawned
	// agents inherit HARNESS_RUNNER_ID=":invalid AddrPort-0".
	ctlMu       sync.Mutex
	ctlDispatch func(appwire.AppKind, []byte)
	ctlBuf      []bufferedControl

	// helloSeen closes when the server's RunnerHelloResponse arrives on this
	// connection, i.e. the server registered the runner on it. A listen-mode
	// runner switches to a new server connection only then (spec 2026-11-04
	// D13): the signature check alone does not say the server accepted it.
	helloSeen     chan struct{}
	helloSeenOnce sync.Once
}

// noteHello closes helloSeen when payload is a RunnerHelloResponse.
func (h *RunHandle) noteHello(kind appwire.AppKind, payload []byte) {
	if kind != appwire.AppKind_RunnerControl || h.helloSeen == nil {
		return
	}
	var req protocol.RunnerRequest
	if _, err := req.Decode(payload); err != nil || req.Kind != protocol.RunnerRequestType_RunnerHelloResponse {
		return
	}
	// Before helloSeen: what it releases (the first RunnerConfig) reads this
	// (bodies-streamed spec B6).
	if r := req.RunnerHelloResponse(); r != nil && r.ReadsStreamedBodies() {
		h.cfg.Tasks.setServerReadsStreamed(h.sender)
	}
	if r := req.RunnerHelloResponse(); r != nil && r.ReadsUpdateTargets() {
		h.cfg.Tasks.setServerReadsUpdateTargets(h.sender)
	}
	if r := req.RunnerHelloResponse(); r != nil && r.ReadsMaintenanceTargets() {
		h.cfg.Tasks.setServerReadsMaintenanceTargets(h.sender)
	}
	if r := req.RunnerHelloResponse(); r != nil && r.ReadsHostTmp() {
		h.cfg.Tasks.setServerReadsHostTmp(h.sender)
	}
	if r := req.RunnerHelloResponse(); r != nil && r.ReadsTaskExecPlace() {
		h.cfg.Tasks.setServerReadsTaskExecPlace(h.sender)
	}
	if r := req.RunnerHelloResponse(); r != nil && r.ReadsTaskUsage() {
		h.cfg.Tasks.setServerReadsTaskUsage(h.sender)
	}
	h.helloSeenOnce.Do(func() { close(h.helloSeen) })
}

// bufferedControl is a runner-control message captured during the handshake
// window for replay once OnConnect installs the dispatcher.
type bufferedControl struct {
	kind    appwire.AppKind
	payload []byte
}

// bufferOrDispatch routes a runner-control message: buffered while the
// dispatcher is not yet active (the merged-handshake window), otherwise live.
// Never drops — losing RunnerHelloResponse here leaves the canonical RunnerID
// zero and spawned agents inherit HARNESS_RUNNER_ID=":invalid AddrPort-0".
func (h *RunHandle) bufferOrDispatch(kind appwire.AppKind, payload []byte) {
	h.noteHello(kind, payload)
	h.ctlMu.Lock()
	d := h.ctlDispatch
	if d == nil {
		h.ctlBuf = append(h.ctlBuf, bufferedControl{kind: kind, payload: append([]byte(nil), payload...)})
		h.ctlMu.Unlock()
		return
	}
	h.ctlMu.Unlock()
	d(kind, payload)
}

// activateDispatch installs the runner-control dispatcher and replays any
// messages buffered during the handshake window, in order. The replay holds
// ctlMu so a concurrently-arriving live message is ordered after the buffered
// ones and none is lost during the transition.
func (h *RunHandle) activateDispatch(d func(appwire.AppKind, []byte)) {
	h.ctlMu.Lock()
	h.ctlDispatch = d
	for _, m := range h.ctlBuf {
		d(m.kind, m.payload)
	}
	h.ctlBuf = nil
	h.ctlMu.Unlock()
}

func (h *RunHandle) Done() <-chan struct{} { return h.pc.Done() }
func (h *RunHandle) Close() {
	h.closeOnce.Do(func() {
		// Release this connection's forward state before dropping the peer
		// conn: -R listeners, udp registrations and sockets, ip links.
		// PersistLoop calls Close() on every disconnect and then builds a
		// fresh Session on reconnect, so skipping this leaks bound ports,
		// sockets and tun devices across reconnects -- and the server ends
		// those forwards (runner_gone) when this connection goes.
		if h.session != nil {
			h.session.releaseForwardState()
		}
		h.pc.Close()
	})
}

// Connect performs the WS dial, ECDH handshake, PSK exchange, and session
// scaffolding. The caller drives the rest of the lifecycle via OnConnect.
//
// It walks cfg.ServerCandidates in order and returns on the first one that
// answers. PersistLoop calls this again on every reconnect, so the walk starts
// from the top each time: a runner that failed over to a second address goes
// back to the first one as soon as that address works again.
//
// Returns *cli.PSKAuthError when the server rejects the PSK so PersistLoop
// can treat it as fatal.
// NewDialEndpoint builds the endpoint a dial-mode runner keeps for its whole
// life, and starts its sweepers. Call it ONCE, above PersistLoop, and pass the
// result to ConnectWith on every attempt — peer.StartEndpointMaintenance says
// why that is the rule.
//
// ONE endpoint carries a leg per transport the candidate list names. A list may
// legitimately span ws and udp (that is what a dualstack server is for), and
// the construct for "one runner process, both transports" already exists in
// this package: ListenAndServe builds a single UDPWebsocketDualStackEndpoint
// rather than one endpoint per leg.
//
// The legs are decided from the list's TEXT, which is why this can happen
// before any candidate is resolved — and therefore before any DNS lookup that
// may be failing right now.
func NewDialEndpoint(cfg Config) (objproto.Endpoint, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.ServerCandidates.Len() == 0 {
		return nil, errors.New("runner: no --server-cid candidate to dial")
	}
	legs, err := endpointLegsFor(cfg.ServerCandidates.Schemes())
	if err != nil {
		return nil, err
	}
	ep, err := buildRunnerEndpoint(cfg, legs)
	if err != nil {
		return nil, err
	}
	peer.StartEndpointMaintenance(ep)
	return ep, nil
}

// Connect builds an endpoint of its own and dials on it: the single-shot entry,
// for runner.Run and the integration suite. A process that RECONNECTS must not
// use it — see ConnectWith.
func Connect(ctx context.Context, cfg Config) (*RunHandle, error) {
	ep, err := NewDialEndpoint(cfg)
	if err != nil {
		return nil, err
	}
	return ConnectWith(ctx, ep, cfg)
}

// ConnectWith is Connect on an endpoint the caller owns and keeps across
// reconnects. PersistLoop calls it again on every attempt, so the candidate
// walk starts from the top each time while the socket underneath stays put.
func ConnectWith(ctx context.Context, ep objproto.Endpoint, cfg Config) (*RunHandle, error) {
	clearInheritedCtrlCIgnore()
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	roots := rootsOf(cfg)
	modes := make([]string, len(roots))
	for i, r := range roots {
		modes[i] = fmt.Sprintf("%s worktree=%t inject=%t", r.Path, r.Worktree, r.Inject)
	}
	cfg.Logger.Info("runner config", "roots", modes)

	var lastErr error
	all := cfg.ServerCandidates.All()
	for i, spec := range all {
		h, err := dialServerCandidate(ctx, cfg, ep, spec)
		if err == nil {
			return h, nil
		}
		// A credential the server refused is not an address problem. Walking on
		// would turn "wrong PSK" into a slow trip down the list and then a
		// reconnect loop, when driveAfterConn has already classified it as the
		// one failure no retry can fix.
		var fatal *connauth.PSKAuthError
		if errors.As(err, &fatal) {
			return nil, err
		}
		lastErr = err
		// Logged per candidate, with its place in the list, because a single
		// returned error cannot say which addresses were tried. Silent on a
		// one-entry list: there the returned error IS the whole story, and
		// PersistLoop already reports it.
		if len(all) > 1 {
			cfg.Logger.Warn("server candidate did not answer",
				"candidate", spec, "position", fmt.Sprintf("%d/%d", i+1, len(all)), "err", err)
		}
	}
	return nil, lastErr
}

// dialServerCandidate resolves one candidate and runs the whole establish on
// it. Split out of Connect so the candidate walk above reads as the policy it
// is, and so each attempt's endpoint bookkeeping stays in one place.
func dialServerCandidate(ctx context.Context, cfg Config, ep objproto.Endpoint, spec string) (*RunHandle, error) {
	// DNS runs HERE, on every attempt. A name that resolves only on the home
	// LAN must be allowed to fail now and succeed later (and the other way
	// round) without the runner having to restart.
	cid, err := ResolveServerCandidate(spec)
	if err != nil {
		return nil, err
	}

	// No deadline of our own: objproto bounds the ECDH handshake at 10s
	// (DoECDHHandshake's WaitWithTimeout), which is what makes the walk
	// terminate. A context deadline here could not do the job anyway — peer.Dial
	// hands its ctx to the CONNECTION, so a timeout would kill the established
	// session ten seconds in rather than cut the dial short.
	pc, err := peer.Dial(ctx, ep, cid, peer.DialConfig{
		Logger:       cfg.Logger,
		PingInterval: cfg.PingInterval, // zero → peer.Dial default (15s post-Task 1)
	})
	if err != nil {
		return nil, err
	}
	// driveAfterConn closes pc itself on failure, so a candidate that hands back
	// an error leaves nothing behind for the next one to trip over.
	h, err := driveAfterConn(ctx, cfg, pc)
	if err != nil {
		return nil, err
	}
	// Store ep in session so dispatchRunnerRequest can call SetProxy for
	// EstablishRelay without needing the endpoint threaded through every call.
	h.session.Endpoint = ep

	// A dial-mode runner's endpoint is EndpointModeMutual on a bound socket
	// (buildRunnerEndpoint), so objproto will complete a handshake that arrives
	// on it — but until now nothing read the accept channel, so a connection
	// the server forwards here would exist at the objproto layer and be
	// serviced by nobody. Listen mode has had this loop all along; this is the
	// same one.
	//
	// The session is looked up through a variable of this connection's own. It
	// was the process-wide one of listen mode, so of two runners in one process
	// each took what was granted to the other, and a test of a runner behind a
	// relay passed with nothing relayed.
	startAcceptLoop(ctx, cfg, ep, new(atomic.Pointer[Session]), h.session)
	return h, nil
}

// startAcceptLoop services connections that arrive at a dial-mode runner's own
// socket. sessionRef is published so the data-plane handler can find the live
// server session the grants were pushed to.
func startAcceptLoop(ctx context.Context, cfg Config, ep objproto.Endpoint, sessionRef *atomic.Pointer[Session], sess *Session) {
	sessionRef.Store(sess)
	connCh := ep.GetNewActiveConnectionChannel()
	// A dial-mode runner's server connection is the one it dialed, not one in
	// this slot; the slot only keeps a stray server-dialed connection to one.
	slot := &serverConnSlot{}
	go func() {
		defer sessionRef.CompareAndSwap(sess, nil)
		for {
			select {
			case <-ctx.Done():
				return
			case conn, ok := <-connCh:
				if !ok {
					return
				}
				pc := peer.WrapAcceptedConn(ctx, conn, peer.DialConfig{
					Logger:       cfg.Logger,
					PingInterval: cfg.PingInterval,
					// Sized before the hello is read, because the trsf layer is
					// built here: a forwarded connection may join two different
					// transports, and the server put the size it picked next to
					// the grant, findable by this connection's slot.
					MTU: dataPlaneMTUFor(sessionRef, conn.ConnectionID()),
				})
				go handleAcceptedConn(ctx, cfg, sessionRef, slot, ep, pc)
			}
		}
	}()
}

// driveAfterConn is the half of Connect that runs after the peer.Conn is
// established (regardless of who dialed). PSK send, session build, and
// handle wrap-up. Returns the RunHandle ready for OnConnect.
func driveAfterConn(ctx context.Context, cfg Config, pc *peer.Conn) (*RunHandle, error) {
	// Resolve the runner binary's directory so we can prepend it to the
	// agent's PATH. Errors are non-fatal: the agent simply won't have
	// harness-cli on its PATH (legacy behaviour).
	var binDir string
	if exe, err := os.Executable(); err == nil {
		binDir = filepath.Dir(exe)
	} else {
		cfg.Logger.Warn("os.Executable failed; agent PATH will not include runner bin dir", "err", err)
	}

	// Use the actual peer.Conn's ConnectionID as the server CID so that
	// HARNESS_SERVER_CID injected into spawned agent processes points to
	// the live server endpoint. In dial mode this is the candidate that
	// ANSWERED, already resolved — which is what keeps the --server-cid
	// candidate list off every agent: harness-cli takes one address, and the
	// podman wrapper splits this value into ip/proto/port for its firewall
	// carve-out. In listen mode there is no candidate at all and
	// `pc.Connection().ConnectionID()` is the only source of the server-side
	// identity.
	serverCID := pc.Connection().ConnectionID()

	sender := &peerSender{pc: pc}
	// Made here, not on first use: the receive loop and the task goroutines
	// read session.reg without a lock.
	reg := cfg.Tasks
	if reg == nil {
		reg = NewTaskRegistry()
	}
	session := &Session{
		reg:              reg,
		processCtx:       cfg.ProcessCtx,
		Roots:            rootsOf(cfg),
		rootsState:       cfg.RootsState,
		udpEndpoint:      cfg.udpEndpoint,
		rootsWatcher:     cfg.RootsWatcher,
		AllowedRoots:     cfg.AllowedRoots,
		Profiles:         cfg.Profiles,
		agentsState:      cfg.AgentsState,
		TranscriptHelper: cfg.TranscriptHelper,
		ServerCID:        serverCID,
		Hostname:         cfg.Hostname,
		MintedRunnerID:   cfg.RunnerID,
		WSPath:           connauth.WebSocketPath,
		BinDir:           binDir,
		ServerPubKey:     cfg.ServerPubKey,
		OnLeave:          cfg.OnLeave,
		ProxyVia:         cfg.ProxyVia,
		Sender:           sender,
		Streams:          pc.Transport(),
		creator:          pc.Transport(),
		// The uplink is the connection every task shares. Registered here
		// because this is where it becomes the Session's, and it is the end
		// that SENDS every pull -- the state nobody could see before.
		Logger:        cfg.Logger,
		HostLog:       cfg.HostLog,
		Now:           time.Now,
		AgentSkillsFS: cfg.AgentSkillsFS,
		openTun:       cfg.TunOpener,
		// Endpoint is set by Connect (dial mode) or handleServerConn (listen
		// mode) after driveAfterConn returns, so the ep is available.
	}
	// The udp forwards' periodic work. ctx here is NOT the connection's: in
	// dial mode it is PersistLoop's (cli/persist.go hands its own ctx to
	// dial), which outlives every connection. The sweep therefore also stops
	// when RunHandle.Close releases the registry (udpForwards.closeAll), or
	// each reconnect would leave one more sweeper running.
	go session.udpForwardRegistry().sweep(ctx)

	// The registry outlives this Session, so a held task's output can find
	// whatever connection is current instead of the one it started on.
	cfg.Tasks.setSender(sender)
	sink := sinkFor(pc, cfg)
	cfg.Tasks.setControlSink(sender, withBudgetOverride(sink, cfg.PostHelloBudgetOverride))

	// The uplink: one connection multiplexing every task on this runner, and the
	// end that SENDS every pull. Its congestion state was unobservable before
	// this -- the server's dump only ever saw the server's own side.
	session.registerTrsfConn(pc.Connection().ConnectionID().String(),
		protocol.ConnRole_Server, pc.Transport(), protocol.TaskID{})

	if cfg.RootsState != nil {
		enforce := session.endRefusedForwards
		cfg.RootsState.onDataRoutes.Store(&enforce)
	}

	h := &RunHandle{
		pc:        pc,
		session:   session,
		sender:    sender,
		cfg:       cfg,
		pskRespCh: make(chan connauth.PskAuthReply, 1),
		helloSeen: make(chan struct{}),
	}

	// During PSK phase, only route PskAuth responses (brgen-decoded); runner
	// control messages arrive only after the server has accepted the connection.
	pc.SetOnControl(func(kind appwire.AppKind, payload []byte) {
		if kind == appwire.AppKind_PskAuth && len(payload) > 0 {
			select {
			case h.pskRespCh <- connauth.DecodePskAuthReply(payload):
			default:
			}
			return
		}
		// Non-PSK (runner-control) may arrive DURING the merged handshake — the
		// server replies RunnerHelloResponse (and may OpenExec) right after
		// PskAuthResponse, before OnConnect installs the dispatcher. Buffer until
		// then (replayed by OnConnect); never drop, or the canonical RunnerID is
		// lost.
		h.bufferOrDispatch(kind, payload)
	})
	// Datagrams need no buffering across the handshake the way control messages
	// do: a forward's datagrams cannot arrive before the forward is registered,
	// and registration is a control message that this connection has to accept
	// first. So the seam can be its final form from the start.
	pc.SetOnDatagram(func(kind appwire.AppKind, payload []byte) {
		session.handleDatagram(kind, payload)
	})
	pc.Start(ctx)

	// Build and send the merged PSK+identity request (role=runner).
	// The RunnerHello is embedded here so the server's gate can register the
	// runner in one round-trip and reply with both PskAuthResponse{ok} AND
	// RunnerHelloResponse (carrying YourRunnerId). Do NOT use SendMergedHandshake
	// — that is role=client only.
	pskCtx, pskCancel := connauth.HandshakeContext(ctx, pc.Done())
	sentHeld, pskErr := sendRunnerMergedHandshake(pskCtx, sink, pc.Connection().GetTranscript(), cfg, h.pskRespCh)
	// Before anything can dispatch the answer: OnConnect replays it, and
	// OnConnect runs after this returns.
	session.sentHeld = sentHeld
	pskCancel()
	if pskErr != nil {
		// h.Close, not pc.Close: the udp sweep started above runs on the
		// reconnect loop's ctx and stops only when the forward state is
		// released, so a refused attempt would leave one behind per try.
		h.Close()
		// Only a NON-retryable rejection is fatal — a wrong PSK/ticket won't fix
		// itself. Everything else must be RETRYABLE so PersistLoop reconnects
		// instead of killing the runner — otherwise a routine server restart, or
		// a server that is briefly behind us on the wire schema, wipes the whole
		// fleet. Both cases are real: a transport drop mid-handshake, and a
		// NoIdentity rejection from a version-skewed server that cannot decode
		// our RunnerHello (see cli.PskRejectedError.Retryable).
		var rej *connauth.PskRejectedError
		if errors.As(pskErr, &rej) && rej.Code == protocol.PskAuthStatus_NotEnrolled && cfg.NotEnrolledOnce != nil {
			cfg.NotEnrolledOnce.Do(func() {
				pub := hex.EncodeToString(cfg.RunnerKey.Public().(ed25519.PublicKey))
				slog.Warn("runner key is not enrolled; this runner retries until it is",
					"pubkey", pub, "enroll", "harness-cli runner enroll "+pub+" --label "+cfg.Hostname)
			})
		}
		if errors.As(pskErr, &rej) && !rej.Retryable() {
			return nil, &connauth.PSKAuthError{Err: pskErr}
		}
		return nil, pskErr
	}
	// Once the server answered the hello, the runner may speak unasked: the
	// hello registered the roots but not a reread's failure reason, which the
	// watcher sends again on this connection. Before the answer a message of
	// its own would reach the server ahead of the authentication, and the
	// server closes such a connection (roots-reload review C1).
	go func() {
		select {
		case <-h.helloSeen:
		case <-pc.Done():
			return
		}
		cfg.Tasks.markHelloSeen(sender)
		if cfg.RootsWatcher != nil {
			cfg.RootsWatcher.OnConnected()
		} else if err := cfg.Tasks.SendRunnerConfig(RunnerConfigOf(configInUse(cfg), "")); err != nil {
			// A runner without a roots file has no watcher, and nothing in its
			// hello says that it knows the data routes (every bit there is
			// spoken for): without this the server would take it for one from
			// before them, and give it no port forward's grant.
			slog.Info("runner configuration not sent", "err", err)
		}
		ReportDirectSocket(cfg, cfg.udpEndpoint)
		if cfg.AgentsWatcher != nil {
			cfg.AgentsWatcher.OnConnected()
		}
		if cfg.HostStats != nil {
			cfg.HostStats.OnConnected()
		}
	}()
	return h, nil
}

// runnerBuild is the hello's RunnerBuild for a stamp (protocol.BuildFromStamp,
// the mapping the server uses for its own row).
func runnerBuild(s buildinfo.Stamp) protocol.RunnerBuild {
	return protocol.BuildFromStamp(s)
}

// buildRunnerHello constructs the RunnerHello from the given Config, identical
// to the message previously sent in OnConnect. It is now embedded in the merged
// PskAuthRequest so the server can register the runner in one round-trip.
func buildRunnerHello(cfg Config) protocol.RunnerHello {
	// Version 2 carries build: which commit this process runs, so whether a
	// slot already runs a landed change is read from `ls`, not from the host.
	// Version 3 carries features: what this build answers that an older one
	// would answer in a shape a client cannot tell from a cut stream.
	// Version 4 carries build_order: where that commit sits in the history,
	// so `ls` says whether this slot is behind or ahead of the server.
	hh := protocol.RunnerHello{Version: 4, RunnerId: cfg.RunnerID}
	stamp := buildinfo.Read()
	hh.SetBuild(runnerBuild(stamp))
	hh.SetBuildOrder(protocol.OrderFromStamp(stamp))
	var features protocol.RunnerFeatures
	features.SetTranscriptMessages(true)
	features.SetTranscriptTiming(true)
	features.SetTranscriptUsage(true)
	features.SetUsageSamples(true)
	features.SetRunnerUpdate(true)
	features.SetRunnerMaintenance(true)
	features.SetEditRoots(true)
	features.SetTranscriptStores(true)
	hh.SetFeatures(features)
	// What this process is still holding from a previous server's shutdown.
	// Empty for every ordinary reconnect. It rides the hello so the server can
	// register and re-adopt in one step, rather than holding a window open
	// before it may fail held tasks.
	hh.Held = cfg.Tasks.heldReport()
	// The harness had no idea what OS a runner ran on, and the ssh gateway was
	// guessing (`sh -c` for every command, on every platform). Reported once at
	// hello time; it cannot change without a reconnect.
	hh.SetGoos([]byte(runtime.GOOS))
	maxTasks := cfg.MaxTasks
	if cfg.RootsState != nil {
		maxTasks = cfg.RootsState.Load().MaxTasks
	}
	if maxTasks < 1 {
		maxTasks = 1
	}
	hh.MaxTasks = uint16(maxTasks)
	if cfg.Hostname != "" {
		hh.SetHostname([]byte(cfg.Hostname))
	}
	served := rootsOf(cfg)
	roots := make([]protocol.AllowedRoot, 0, len(served))
	modes := make([]protocol.TaskWorkMode, 0, len(served))
	for _, r := range served {
		var ar protocol.AllowedRoot
		ar.SetPath([]byte(r.Path))
		roots = append(roots, ar)
		var m protocol.TaskWorkMode
		m.SetNoWorktree(!r.Worktree)
		m.SetInject(r.Inject)
		modes = append(modes, m)
	}
	hh.SetAllowedRoots(roots)
	// Per-root modes, always declared by this build (roots-file spec D4); the
	// server writes a task's recorded mode only to a runner that did.
	hh.SetRootModesPresent(true)
	hh.SetRootModes(modes)
	// The agents as runner_agents carries them after a reread (agents_watch.go).
	agents := RunnerAgentsOf(profilesOf(cfg), "")
	hh.SetAgentBin(agents.AgentBin)
	hh.SetAgentProfiles(agents.AgentProfiles)
	hh.SetSkillsInjected(skillsInjected(served))
	// This build answers RunnerRequestType.transcript (pillar B); the server
	// asks no runner that does not say so.
	hh.SetTranscripts(true)
	hh.SetOneshotSessions(true)
	hh.SetHostLogs(true)
	hh.SetIsolatedState(agents.IsolatedState())
	return hh
}

// sendRunnerMergedHandshake builds a PskAuthRequest{role=runner,
// runner_auth=<key, signature over transcript, RunnerHello from cfg>}, sends
// [0x45]+PskAuthRequest via sendFn, then blocks until a PskAuthResponse
// arrives on respCh or ctx is cancelled.
//
// This is the runner-side counterpart to cli.SendMergedHandshake (which is
// role=client).
//
// When the request does not fit one datagram, the hello's lists go in a
// RunnerHelloBody on a stream (bodies-streamed spec B2, §5.2): the hello is
// the one message streamed toward any server, since a server that cannot read
// the body cannot read the hello that does not fit either. It returns the
// held.tasks order the hello sent, which the answer's bitmap indexes (B10).
func sendRunnerMergedHandshake(ctx context.Context, sink controlSink, transcript []byte, cfg Config, respCh <-chan connauth.PskAuthReply) ([]protocol.TaskID, error) {
	// role=runner proves the enrolled key by signing this connection's
	// transcript; there is no binder.
	if len(cfg.RunnerKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("runner: no runner key configured (Config.RunnerKey)")
	}
	hello := buildRunnerHello(cfg)
	hello.SetBodiesV2(true)
	sentHeld := make([]protocol.TaskID, len(hello.Held.Tasks))
	for i, t := range hello.Held.Tasks {
		sentHeld[i] = t.TaskId
	}
	encode := func(hl protocol.RunnerHello) ([]byte, error) {
		req := protocol.PskAuthRequest{Role: protocol.AuthRole_Runner}
		req.SetBinder(nil)
		auth := protocol.RunnerAuth{Hello: hl}
		copy(auth.Key[:], cfg.RunnerKey.Public().(ed25519.PublicKey))
		copy(auth.Sig[:], connauth.SignRunnerAuth(cfg.RunnerKey, transcript))
		if !req.SetRunnerAuth(auth) {
			return nil, fmt.Errorf("psk: SetRunnerAuth failed")
		}
		data, err := req.Append([]byte{byte(appwire.AppKind_PskAuth)})
		if err != nil {
			return nil, fmt.Errorf("psk: encode: %w", err)
		}
		return data, nil
	}
	data, err := encode(hello)
	if err != nil {
		return nil, err
	}
	var body protocol.RunnerHelloBody
	body.SetAllowedRoots(hello.AllowedRoots)
	if m := hello.RootModes(); m != nil {
		body.SetRootModes(*m)
	}
	body.SetAgentProfiles(hello.AgentProfiles)
	body.Held = hello.Held
	bodyBytes, err := body.Append(nil)
	if err != nil {
		return nil, fmt.Errorf("psk: encode hello body: %w", err)
	}
	streamed := func(streamID uint64) ([]byte, error) {
		hl := hello
		hl.SetRootModesPresent(false)
		hl.SetAllowedRoots(nil)
		hl.SetAgentProfiles(nil)
		hl.Held.SetTasks(nil) // hold_id stays inline too; the server uses the body's
		hl.SetBodyStreamed(true)
		hl.SetBodyStreamId(streamID)
		return encode(hl)
	}
	if _, err := sendInlineOrStreamed(ctx, sink, data, bodyBytes, streamed, true); err != nil {
		return nil, fmt.Errorf("psk: send: %w", err)
	}

	select {
	case reply := <-respCh:
		// Signature before status (cli.CheckPskAuthReply): a forged bad_psk
		// must come back as a retryable ServerAuthError, not as the
		// PskRejectedError that Connect turns fatal. A rejection that DOES
		// verify still gets its Code via cli.NewPskRejectedError — this is the
		// third PskRejectedError creation site the 2026-07-16 note warns about
		// (the runner sends a RunnerHello, so it has its own handshake here).
		return sentHeld, connauth.CheckPskAuthReply(reply, cfg.ServerPubKey, transcript)
	case <-ctx.Done():
		// Transport drop / cancellation mid-handshake — RETRYABLE: a server
		// restart that interrupts the handshake must trigger reconnect, not exit.
		// So must an answer that never came (connauth.HandshakeContext).
		return nil, context.Cause(ctx)
	}
}

// OnConnect performs the post-PSK lifecycle: install the runner-control
// dispatcher rooted at runCtx, and block until the peer connection terminates
// or runCtx is cancelled.
//
// The RunnerHello is now embedded in the merged PskAuthRequest sent during
// driveAfterConn (Connect). The server's gate re-dispatches it to the runner
// handler, which registers the runner and replies with RunnerHelloResponse.
// No separate Hello send is needed here.
func OnConnect(runCtx context.Context, h *RunHandle) error {
	pc := h.pc
	session := h.session
	cfg := h.cfg

	// Activate the runner-control dispatcher and replay any control messages
	// buffered during the handshake window (RunnerHelloResponse / early
	// OpenExec). The persistent handler installed in Connect keeps routing
	// PskAuth and, once ctlDispatch is set, routes runner-control here.
	h.activateDispatch(func(kind appwire.AppKind, payload []byte) {
		dispatchRunnerRequest(runCtx, session, cfg.Logger, kind, payload)
	})

	// Block until either the connection dies or the run is cancelled, then
	// make the ONE decision this design turns from a side effect into a
	// statement: with a hold armed the children stay, otherwise they go.
	//
	// Task contexts used to descend from runCtx, so a dropped link cancelled
	// them by parentage. They now descend from the process, which means
	// nothing happens here unless it is written here.
	select {
	case <-pc.Done():
	case <-runCtx.Done():
	}
	// Retire this connection's sender FIRST. The registry outlives the
	// Session, so without this it keeps handing tasks a sender pointing at a
	// socket nobody reads — and a task reporting its finish on the way out
	// (cancelTasksUnlessHeld is about to cause exactly that) writes into it and
	// is told nothing went wrong, because over UDP nothing does for another
	// minute. Both modes end here: listen mode's handleServerConn calls
	// OnConnect too.
	session.retireSender()
	session.cancelTasksUnlessHeld()
	return nil
}

// ErrTasksLeft is Run's error when task goroutines outlived its wait.
var ErrTasksLeft = errors.New("runner: tasks still running")

// runTaskEndTimeout is Run's EndTasks wait. No supervisor's kill bounds it, as
// one does TaskEndTimeout, so it only has to end a hang.
const runTaskEndTimeout = 30 * time.Second

// Run is the single-shot entry point: sequential Connect → OnConnect, then
// EndTasks, so its tasks have ended once it returns, unless with ErrTasksLeft. The
// integration suite is what uses it — agent-runner does NOT. Its listen mode
// calls ListenAndServe and its dial mode hands Connect/OnConnect to
// cli.PersistLoop, so anything that must happen once per runner process has to
// be attached to those two, not to this.
func Run(ctx context.Context, cfg Config) error {
	h, err := Connect(ctx, cfg)
	if err != nil {
		return err
	}
	err = OnConnect(ctx, h)
	h.Close()
	if left := h.session.registry().EndTasks(runTaskEndTimeout); left > 0 {
		return errors.Join(err, fmt.Errorf("%w: %d after %v", ErrTasksLeft, left, runTaskEndTimeout))
	}
	return err
}

// dispatchRunnerRequest decodes an inbound control payload and dispatches it to
// the appropriate session handler. Extracted from the OnControl closure so that
// tests can call it directly without a live peer connection.
func dispatchRunnerRequest(ctx context.Context, session *Session, log *slog.Logger, kind appwire.AppKind, payload []byte) {
	if kind == appwire.AppKind_Telemetry {
		// The server asking this runner about itself. Its own kind rather than
		// a RunnerRequest case because the same question, in the same bytes,
		// goes to a cli client too -- and a client speaks no RunnerRequest.
		//
		// Read-only and synchronous: a map walk plus one reply.
		handleTelemetry(session, payload)
		return
	}
	if kind != appwire.AppKind_RunnerControl {
		return // server side never sends TaskControl/Pubsub-other to runners
	}
	req := &protocol.RunnerRequest{}
	if _, derr := req.Decode(payload); derr != nil {
		log.Error("runner_request decode", "err", derr)
		return
	}
	switch req.Kind {
	case protocol.RunnerRequestType_AssignTask:
		// Retired (A3, A-D32): the oneshot kind is gone and a current server
		// never sends this. An older server would mark the task Running
		// before it sent it, so say so rather than drop it unseen; the
		// restart order (server first) keeps the pair from meeting.
		if at := req.AssignTask(); at != nil {
			log.Error("assign_task from a server older than this runner: oneshot tasks are retired; restart the server first",
				"task_id", hex.EncodeToString(at.TaskId.Id[:]))
		}
	case protocol.RunnerRequestType_CancelTask:
		ct := req.CancelTask()
		if ct == nil {
			return
		}
		session.handleCancelTask(ct.TaskId)
	case protocol.RunnerRequestType_OpenExec:
		oer := req.OpenExec()
		if oer == nil {
			return
		}
		done, ok := session.registry().startTask()
		if !ok {
			log.Warn("open_exec refused: this runner is ending", "task_id", hex.EncodeToString(oer.TaskId.Id[:]))
			return
		}
		endPending := session.beginPendingTask(oer.TaskId)
		go func() {
			defer done()
			if session.runOpenExec(ctx, oer, endPending) {
				// Past the run, whose id is free for a resume; before done, so
				// a runner that waits for its tasks waits for this.
				session.endUsage(ctx, oer.TaskId)
			}
		}()
	case protocol.RunnerRequestType_RunnerHelloResponse:
		// Stored synchronously: peer.Conn delivers messages serially, so
		// by the time the next OpenExec is dispatched, this field is set.
		rhr := req.RunnerHelloResponse()
		if rhr == nil {
			return
		}
		session.SetRunnerCanonicalID(rhr.YourRunnerId)
		// The ACCEPTED ids. Anything this runner is holding and the server did
		// not name is over: it refused the task, or never had it. Absence is
		// the signal on purpose — a list the server forgot to fill kills
		// children, which is loud and recoverable, where a refused-list it
		// forgot to fill would strand them silently. It is also the only path
		// that reaches a task cancelled while it was held, since CancelTask
		// can never be delivered to one.
		if session.reg.holdArmed() {
			// Declined means the server did not look at the report at all —
			// it is shutting down and its answer says nothing about what to
			// keep. Treating that empty list as a refusal would kill the
			// children this hold exists to preserve, which is what happened
			// on a dummy instance before this branch existed: the runner
			// reconnected to the DYING server inside its first backoff.
			if rhr.Declined() {
				session.logger().Info("hold: the server declined to reconcile (it is going down); keeping the children and waiting for the next one")
			} else {
				accepted := make(map[string]bool, len(rhr.Accepted))
				if rhr.AcceptedBitmapPresent() {
					// Bit i is the i-th task this connection's hello SENT
					// (B10). A length that does not match accepts nothing:
					// loud, like an empty list.
					var bm []byte
					if p := rhr.AcceptedBitmap(); p != nil {
						bm = *p
					}
					if got, ok := protocol.DecodeAcceptedBitmap(bm, len(session.sentHeld)); ok {
						for i, a := range got {
							if a {
								accepted[hex.EncodeToString(session.sentHeld[i].Id[:])] = true
							}
						}
					} else {
						session.logger().Warn("hold: the accepted bitmap does not match the report; keeping none",
							"bitmap_bytes", len(bm), "reported", len(session.sentHeld))
					}
				} else {
					for _, t := range rhr.Accepted {
						accepted[hex.EncodeToString(t.Id[:])] = true
					}
				}
				session.reg.killHeldExcept(accepted, session.logger())
			}
		}
		if !rhr.Declined() {
			session.registry().resendUsage(session.logger())
		}
	case protocol.RunnerRequestType_Leave:
		l := req.Leave()
		if l == nil {
			return
		}
		session.logger().Warn("leaving on the server's request (runner kick): ending tasks and exiting", "by", string(l.By))
		if session.OnLeave != nil {
			session.OnLeave(string(l.By))
		}
	case protocol.RunnerRequestType_HoldTasks:
		ht := req.HoldTasks()
		if ht == nil {
			return
		}
		session.handleHoldTasks(ht)
	case protocol.RunnerRequestType_RebindSession:
		rb := req.RebindSession()
		if rb == nil {
			return
		}
		// On its own goroutine, like OpenExec: the rebind waits for the stream
		// the server just created, and this function runs ON the receive loop
		// (trsf.AutoReceive calls it synchronously) — the same loop that has to
		// read the frame making that stream visible. Waiting here could only
		// end by timing out, and stalled every control message behind it (a
		// HoldTasks ack missed its window that way). Live: 5 of 102 rebinds
		// failed "stream lookup failed", each 2s after the one before.
		go session.handleRebindSession(rb)
	case protocol.RunnerRequestType_TaskWake:
		tw := req.TaskWake()
		if tw == nil {
			break
		}
		taskIDHex := hex.EncodeToString(tw.TaskId.Id[:])
		// Off the receive loop, like the rebind above: the write into the
		// agent's stdin blocks for as long as the agent leaves its input
		// unread, and every control message for every task waits behind it.
		go session.WakeStdin(taskIDHex)
	case protocol.RunnerRequestType_OpenFileTransfer:
		oft := req.OpenFileTransfer()
		if oft == nil {
			return
		}
		go session.handleOpenFileTransfer(ctx, oft)
	case protocol.RunnerRequestType_ListFiles:
		lf := req.ListFiles()
		if lf == nil {
			return
		}
		go session.handleListFiles(ctx, lf)
	case protocol.RunnerRequestType_GitQuery:
		gq := req.GitQuery()
		if gq == nil {
			return
		}
		go session.handleGitQuery(ctx, gq)
	case protocol.RunnerRequestType_Transcript:
		tr := req.Transcript()
		if tr == nil {
			return
		}
		go session.handleTranscript(ctx, tr)
	case protocol.RunnerRequestType_SampleUsage:
		su := req.SampleUsage()
		if su == nil {
			return
		}
		go session.handleSampleUsage(session.taskRootCtx(ctx), su)
	case protocol.RunnerRequestType_HostLog:
		hl := req.HostLog()
		if hl == nil {
			return
		}
		go session.handleHostLog(ctx, hl)
	case protocol.RunnerRequestType_RunUpdate:
		ru := req.RunUpdate()
		if ru == nil {
			return
		}
		go session.handleRunUpdate(ru)
	case protocol.RunnerRequestType_RunMaintenance:
		rm := req.RunMaintenance()
		if rm == nil {
			return
		}
		go session.handleRunMaintenance(rm)
	case protocol.RunnerRequestType_EditRoots:
		er := req.EditRoots()
		if er == nil {
			return
		}
		// git is asked about a new worktree root, so off this goroutine.
		go session.handleEditRoots(er)
	case protocol.RunnerRequestType_OpenExecRun:
		er := req.OpenExecRun()
		if er == nil {
			return
		}
		go session.handleExecRun(ctx, er)
	case protocol.RunnerRequestType_CloseExecRun:
		ce := req.CloseExecRun()
		if ce == nil {
			return
		}
		session.handleCloseExecRun(ce)
	case protocol.RunnerRequestType_OpenPortForward:
		pf := req.OpenPortForward()
		if pf == nil {
			return
		}
		go session.handleSplicedPortForward(ctx, pf)
	case protocol.RunnerRequestType_PrepareForward:
		pf := req.PrepareForward()
		if pf == nil {
			return
		}
		go session.handlePrepareForward(ctx, pf)
	case protocol.RunnerRequestType_ClosePortForward:
		cpf := req.ClosePortForward()
		if cpf == nil {
			return
		}
		// A forward on a data plane: its grant, redeemed or not.
		session.ensureGrants().endForwards(func(id uint64, _ bool) bool { return id == cpf.ForwardId })
		session.rforwardListeners().close(cpf.ForwardId)
		// Both, unconditionally: the id names one registration and only one of
		// the two registries holds it. Asking which first would mean carrying
		// the protocol on the close request for no other reason, and a close
		// that reached the wrong registry would leave the sockets open.
		session.udpForwardRegistry().close(cpf.ForwardId)
		// And the link registry. Closed here, the link's pump returns nil and
		// sends no ForwardEnded: the server asked for this.
		if l := session.ipLinkRegistry().remove(cpf.ForwardId); l != nil {
			_ = l.Close()
		}
	case protocol.RunnerRequestType_EstablishRelay:
		er := req.EstablishRelay()
		if er == nil {
			return
		}
		st := &relayHandlerState{serverCID: session.ServerCID}
		handleEstablishRelay(ctx, log, st, session.Endpoint, *er, func(resp protocol.EstablishRelayResponse) error {
			var rm protocol.RunnerMessage
			rm.Kind = protocol.RunnerMessageType_EstablishRelayResponse
			rm.SetEstablishRelayResponse(resp)
			payload := rm.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)})
			return session.Sender.Send(payload)
		})
	case protocol.RunnerRequestType_ChainedRelayResponse:
		rcr := req.ChainedRelayResponse()
		if rcr == nil {
			log.Error("dispatch: ChainedRelayResponse nil")
			return
		}
		if !session.DeliverChainedRelayResponse(*rcr) {
			log.Warn("dispatch: ChainedRelayResponse without waiter", "status", rcr.Status, "slot_id", rcr.SlotId)
		}
	case protocol.RunnerRequestType_AuthorizeDataPlane:
		ad := req.AuthorizeDataPlane()
		if ad == nil {
			return
		}
		answer := func(resp protocol.AuthorizeDataPlaneResponse) error {
			var rm protocol.RunnerMessage
			rm.Kind = protocol.RunnerMessageType_AuthorizeDataPlaneResponse
			rm.SetAuthorizeDataPlaneResponse(resp)
			payload := rm.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)})
			return session.Sender.Send(payload)
		}
		if ad.DirectOffer() != nil {
			go session.handleAuthorizeDirect(ctx, *ad, answer)
			return
		}
		// Synchronous, like EstablishRelay above: a map insert plus one reply,
		// and the server is blocked on that reply.
		handleAuthorizeDataPlane(ctx, log, session, session.Endpoint, *ad, answer)
	case protocol.RunnerRequestType_GatherCandidates:
		if g := req.GatherCandidates(); g != nil {
			session.handleGatherCandidates(ctx, *g)
		}
	case protocol.RunnerRequestType_CheckPaths:
		if c := req.CheckPaths(); c != nil {
			go session.handleCheckPaths(ctx, *c)
		}
	case protocol.RunnerRequestType_ExpectPathChecks:
		if e := req.ExpectPathChecks(); e != nil {
			session.handleExpectPathChecks(*e)
		}
	case protocol.RunnerRequestType_RevokeDataPlane:
		rd := req.RevokeDataPlane()
		if rd == nil {
			return
		}
		handleRevokeDataPlane(session, *rd, func(resp protocol.RevokeDataPlaneResponse) error {
			var rm protocol.RunnerMessage
			rm.Kind = protocol.RunnerMessageType_RevokeDataPlaneResponse
			rm.SetRevokeDataPlaneResponse(resp)
			payload := rm.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)})
			return session.Sender.Send(payload)
		})
	}
}

// peerSender adapts *peer.Conn to the runner.Sender interface so existing
// session code (and its tests via mockSender) doesn't have to know about
// peer at all. Send writes raw control bytes through the objproto connection.
type peerSender struct {
	pc *peer.Conn
}

func (s *peerSender) Send(data []byte) error {
	_, _, err := s.pc.Connection().SendMessage(data)
	return err
}

func (s *peerSender) ID() objproto.ConnectionID {
	return s.pc.Connection().ConnectionID()
}

func (s *peerSender) SendDatagram(b []byte) error { return s.pc.SendDatagram(b) }

func (s *peerSender) MaxDatagramSize() int { return s.pc.MaxDatagramSize() }

// buildRunnerEndpoint constructs an objproto.Endpoint for dial-mode runner.
//
// Mode is Mutual at the objproto layer: the runner dials the server outbound,
// but once the WS / UDP socket is established, incoming Handshake packets
// (from the server at a fresh connection_id) are accepted instead of dropped.
// This lets a dial-mode runner serve as a Phase C relay proxy when the server
// uses it as a --via target. The WS transport stays dial-only (nil mux, no
// HTTP listener registered) — this is the new "Mutual + nil mux" configuration
// that the transport layer accepts.
//
// UDP transport was already symmetric (binds a socket regardless of mode), so
// the mode bump there only affects objproto-level handshake acceptance; the
// vsock leg, like ws, only dials.
// The legs come from the whole --server-cid list rather than from one
// candidate: a list may span several transports, and all must dial from a
// single endpoint (see Connect).
func buildRunnerEndpoint(cfg Config, legs endpointLegs) (objproto.Endpoint, error) {
	var ls []transport.Leg
	if legs.ws {
		// Mux is nil where listen mode passes one: nil means dial-only at the
		// transport layer while objproto still accepts incoming handshakes
		// under Mutual, which is the "Mutual + nil mux" configuration
		// WebSocketEndpointEx documents.
		ls = append(ls, transport.WebSocketLeg(nil, transport.WebSocketConfig{
			Logger: cfg.Logger,
			Path:   connauth.WebSocketPath,
			TLS:    connauth.ClientTLSConfig(),
		}))
	}
	if legs.udp {
		ls = append(ls, transport.UDPLeg(cfg.Logger, netip.AddrPort{})) // every interface, OS-assigned port
	}
	if legs.vsock {
		ls = append(ls, transport.VsockLeg(transport.VsockConfig{Logger: cfg.Logger})) // dial-only
	}
	if len(ls) == 0 {
		// endpointLegsFor refuses this case, so reaching it means the two went
		// out of step rather than that the operator typed something.
		return nil, errors.New("runner: no transport leg to build")
	}
	ep, err := transport.MultiLegEndpoint(cfg.Logger, objproto.EndpointModeMutual, ls...)
	if err != nil {
		return nil, fmt.Errorf("runner endpoint: %w", err)
	}
	return ep, nil
}

// endpointLegs is which transport legs one endpoint must carry.
type endpointLegs struct{ ws, udp, vsock bool }

// endpointLegsFor maps the --server-cid list's transports onto those legs.
//
// An unrecognised transport is NOT fatal: it is one candidate that will fail
// when dialed, and a typo in the last entry must not stop the runner reaching
// the first one. A list with nothing dialable in it has no endpoint to build at
// all, and that error names what it found — otherwise the operator gets
// "no transport leg" for a value they can see is wrong.
func endpointLegsFor(schemes []string) (endpointLegs, error) {
	var legs endpointLegs
	for _, s := range schemes {
		switch s {
		case "ws", "wss":
			legs.ws = true
		case "udp":
			legs.udp = true
		case objproto.TransportVsock:
			legs.vsock = true
		}
	}
	if legs == (endpointLegs{}) {
		return endpointLegs{}, fmt.Errorf(
			"--server-cid: no dialable transport in %v (want ws, wss, udp or vsock)", schemes)
	}
	return legs, nil
}

// waitForPromptBody reads a session's initial prompt (a PromptBody) from the
// server's send stream (pillar A spec, A-D17), refusing one over
// protocol.PromptMax.
func waitForPromptBody(ctx context.Context, p peer.BidirectionalStreamLookup, id trsf.StreamID) (string, error) {
	raw, err := waitForStreamBody(ctx, p, id, "prompt")
	if err != nil {
		return "", err
	}
	if len(raw) > protocol.PromptMax+4 {
		return "", fmt.Errorf("prompt body of %d bytes exceeds %d", len(raw), protocol.PromptMax)
	}
	var body protocol.PromptBody
	if err := body.DecodeExact(raw); err != nil {
		return "", fmt.Errorf("decode PromptBody (%d bytes): %w", len(raw), err)
	}
	return string(body.Prompt), nil
}

// waitForStreamBody resolves a server-initiated send-stream, reads it to EOF
// and returns the bytes. A session's prompt and exec both ship their bodies
// this way (a small envelope over the control channel, the variable-length part
// on a stream, so neither has to fit one UDP datagram); each caller decodes its
// own format. what names the body in errors. Mirrors cli/response_body.go's
// waitForReceiveStream pattern: the trsf stream-creation frame may not have
// arrived by the time the envelope is dispatched, so we poll
// Transport.GetReceiveStream briefly before reading.
func waitForStreamBody(ctx context.Context, p peer.BidirectionalStreamLookup, id trsf.StreamID, what string) ([]byte, error) {
	if id == 0 {
		return nil, fmt.Errorf("%s stream id is 0 (server failed to allocate)", what)
	}
	st := p.GetReceiveStream(id)
	if st == nil {
		deadline := time.NewTimer(2 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
	wait:
		for st == nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-deadline.C:
				return nil, fmt.Errorf("%s stream %d not visible after 2s", what, id)
			case <-tick.C:
				st = p.GetReceiveStream(id)
				if st != nil {
					break wait
				}
			}
		}
	}
	var raw []byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, eof, err := st.ReadDirect(64 * 1024)
		if err != nil {
			return nil, fmt.Errorf("%s stream %d read: %w", what, id, err)
		}
		if len(data) > 0 {
			raw = append(raw, data...)
		}
		if eof {
			return raw, nil
		}
	}
}
