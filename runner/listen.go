package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

// ListenConfig extends Config with listen-side fields. WSListen / UDPListen
// follow the same convention as cmd/harness-server/main.go: either may be
// empty; at least one must be non-empty.
type ListenConfig struct {
	Config

	// WSListen is the WebSocket listen host:port (e.g. "0.0.0.0:8540").
	// Empty disables the WS leg.
	WSListen string

	// UDPListen is the UDP listen host:port (e.g. "0.0.0.0:8541").
	// Empty disables the UDP leg. Combine with WSListen for dualstack.
	UDPListen string

	// WSPath overrides the default WS mount path; empty → cli.WebSocketPath
	// ("/ws"), which matches what cli.BuildClientEndpoint / peer.Dial
	// expect on the client side.
	WSPath string
}

// ListenAndServe builds a Mutual endpoint, accepts incoming peer dials, and
// drives each one through the same PSK + Hello + dispatch lifecycle that
// runner.Connect uses for outbound dials. Returns when ctx is cancelled or
// a fatal listen error occurs.
func ListenAndServe(ctx context.Context, cfg ListenConfig) error {
	clearInheritedCtrlCIgnore()
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.WSListen == "" && cfg.UDPListen == "" {
		return fmt.Errorf("ListenAndServe: at least one of WSListen / UDPListen is required")
	}

	wsPath := cfg.WSPath
	if wsPath == "" {
		wsPath = connauth.WebSocketPath
	}

	// Phase B: tell driveAfterConn (and through it, BuildAgentEnv) where agents
	// should dial for the proxy. Checked before binding: a runner whose agents
	// would be refused by its own proxy must not start.
	if cfg.Config.ProxyVia == "" {
		via, err := deriveProxyVia(cfg)
		if err != nil {
			return err
		}
		cfg.Config.ProxyVia = via
	}
	if err := checkProxyViaDialsLoopback(cfg.Config.ProxyVia); err != nil {
		return fmt.Errorf("runner: listen address: %w", err)
	}

	ep, httpServer, httpServerDone, err := buildListenEndpoint(cfg, wsPath)
	if err != nil {
		return err
	}
	peer.StartEndpointMaintenance(ep)

	// Mirror server.go: shut the HTTP server down with a short grace
	// period when ctx ends so the listening port is released promptly
	// (otherwise the goroutine outlives ListenAndServe and the next
	// caller — including tests — hits EADDRINUSE).
	const shutdownGracePeriod = 2 * time.Second
	shutdownHTTP := func() {
		if httpServer == nil {
			return
		}
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownGracePeriod)
		_ = httpServer.Shutdown(shutdownCtx)
		shutdownCancel()
		<-httpServerDone
	}

	cfg.Logger.Info("runner listening",
		"ws", cfg.WSListen,
		"udp", cfg.UDPListen,
		"path", wsPath)

	// sessionRef is shared across all accepted conns so the agent-proxy
	// handler (for agent dials) can look up the live server-conn session
	// (set by the server-dial handler). atomic.Pointer is sufficient: at
	// most one server conn is alive at a time, and agent conns only read.
	// Backed by lastListenSession (package-scope) so test hooks can read
	// the established Session — see runner/test_hooks.go.
	sessionRef := &lastListenSession
	slot := &serverConnSlot{}

	connCh := ep.GetNewActiveConnectionChannel()
	for {
		select {
		case <-ctx.Done():
			// Drain: let the server connection's teardown finish — tasks
			// cancelled, the Close SENT — before the process can exit. Over
			// UDP nothing else tells the server, which would otherwise learn
			// from its inactivity GC a minute later (spec 2026-11-04 §2).
			slot.drain(listenDrainTimeout)
			shutdownHTTP()
			return ctx.Err()
		case err := <-httpServerDone:
			if err != nil {
				return fmt.Errorf("http server: %w", err)
			}
			return nil
		case conn, ok := <-connCh:
			if !ok {
				shutdownHTTP()
				return nil
			}
			pc := peer.WrapAcceptedConn(ctx, conn, peer.DialConfig{
				Logger:       cfg.Logger,
				PingInterval: cfg.PingInterval,
				// See the same call in runner/connect.go: sized before the
				// hello, because the trsf layer is built right here.
				MTU: dataPlaneMTUFor(sessionRef, conn.ConnectionID()),
			})
			go handleAcceptedConn(ctx, cfg.Config, sessionRef, slot, ep, pc)
		}
	}
}

// firstMsgT is the first inbound app payload captured by the OnControl
// shim installed in handleAcceptedConn, used to dispatch by wire kind.
type firstMsgT struct {
	kind    appwire.AppKind
	payload []byte
}

// lastListenSession holds the most recently established Session from
// ListenAndServe's accept path. Updated when a server conn completes
// driveAfterConn + OnConnect; cleared via CompareAndSwap on disconnect.
// Test-only access point (see runner/test_hooks.go). Production code does
// not depend on this — it's read by the agent-proxy handler via the
// sessionRef parameter passed into handleAcceptedConn.
var lastListenSession atomic.Pointer[Session]

// handleAcceptedConn peeks the first inbound payload on a freshly-accepted
// peer.Conn and routes to the server-dial path (DialGreeting) or the
// agent-proxy path (AgentProxyControl). Other kinds are logged and the
// conn closed. peer.Conn.Start is idempotent so driveAfterConn (server
// path) re-calling it is a no-op.
//
// With eager SetProxy (Task 4), relay-destined conns at a slot_id never
// reach handleAcceptedConn: objproto.receive forwards the rehandshake packet
// raw via proxySettings before the accept channel is notified. No deferred
// relay short-circuit is needed here.
func handleAcceptedConn(ctx context.Context, cfg Config, sessionRef *atomic.Pointer[Session], slot *serverConnSlot, ep objproto.Endpoint, pc *peer.Conn) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	firstMsg := make(chan firstMsgT, 1)
	pc.SetOnControl(func(kind appwire.AppKind, payload []byte) {
		// Copy: peer.Conn does not promise the slice is retained beyond
		// this callback (it sits over a pooled receive buffer).
		select {
		case firstMsg <- firstMsgT{kind: kind, payload: append([]byte(nil), payload...)}:
		default:
		}
	})
	pc.Start(ctx)

	select {
	case <-ctx.Done():
		pc.Close()
		return
	case msg := <-firstMsg:
		switch msg.kind {
		case appwire.AppKind_DialGreeting:
			// Best-effort: log the greeting version. Decode failure is
			// non-fatal — server-conn path proceeds regardless.
			var g protocol.DialGreeting
			if _, err := g.Decode(msg.payload); err == nil {
				cfg.Logger.Info("server greeting received", "version", g.Version)
			}
			handleServerConn(ctx, cfg, sessionRef, slot, ep, pc)
		case appwire.AppKind_AgentProxyControl:
			handleAgentProxyConn(ctx, cfg, sessionRef, ep, pc, msg)
		case appwire.AppKind_PskAuth:
			// A client redeeming a data-plane grant. Its packets reached this
			// socket because the server forwards them, but arrival is not
			// authorization: this socket accepts inbound handshakes from
			// anywhere reachable, so the grant is checked.
			handleDataPlaneConn(ctx, cfg, sessionRef, pc, msg)
		default:
			cfg.Logger.Warn("accepted conn sent unexpected first payload",
				"kind", msg.kind,
				"remote", pc.Connection().ConnectionID().String())
			pc.Close()
		}
	}
}

// handleServerConn drives the server-dial path (DialGreeting first). It
// invokes driveAfterConn — which replaces the OnControl shim, re-calls
// Start (no-op due to idempotence), and performs the PSK exchange — then
// publishes the resulting session to sessionRef so concurrent agent-proxy
// dials can read it. ep is stored on the session so dispatchRunnerRequest
// can call SetProxy for EstablishRelay (eager SetProxy, Task 4).
func handleServerConn(ctx context.Context, cfg Config, sessionRef *atomic.Pointer[Session], slot *serverConnSlot, ep objproto.Endpoint, pc *peer.Conn) {
	h, err := driveAfterConn(ctx, cfg, pc)
	if err != nil {
		// driveAfterConn already closes pc on PSK failure; do not double-close
		// (peer.Conn.Close re-sends a wire Close + sleeps 50ms each call).
		cfg.Logger.Error("server conn: PSK/setup failed", "err", err)
		return
	}
	// The server answered with a valid signature, but only its
	// RunnerHelloResponse says it registered us here: a dial record bound to
	// another key is refused after the signature (spec 2026-11-04 D12/D13).
	// Until then the previous server connection, if any, stays ours. Every
	// control message meanwhile sits in the handshake buffer, so nothing this
	// connection assigns can run before the previous one is retired below.
	select {
	case <-h.helloSeen:
	case <-h.Done():
		cfg.Logger.Info("server conn: closed before the server registered us; keeping the current one")
		h.Close()
		return
	case <-ctx.Done():
		h.Close()
		return
	}
	done := make(chan struct{})
	defer close(done) // after h.Close below: the drain waits for the Close to be sent
	if prevH, prevDone := slot.replace(h, done); prevH != nil {
		cfg.Logger.Info("server conn: a new server connection replaces the current one")
		prevH.Close()
		<-prevDone // its teardown (cancelTasksUnlessHeld) runs NOW, not after this one starts
	}
	h.session.Endpoint = ep
	sessionRef.Store(h.session)
	defer func() {
		sessionRef.CompareAndSwap(h.session, nil)
		h.Close()
	}()
	if err := OnConnect(ctx, h); err != nil {
		cfg.Logger.Error("server conn: OnConnect failed", "err", err)
	}
}

// listenDrainTimeout bounds how long a cancelled listen-mode runner waits for
// its server connection's teardown before returning.
const listenDrainTimeout = 5 * time.Second

// serverConnSlot is a listen-mode runner's ONE server connection. The task
// registry is process-wide and a connection's teardown cancels everything in
// it, so two live server connections would let the older one's teardown
// cancel the newer one's tasks; replace retires the older first.
type serverConnSlot struct {
	mu   sync.Mutex
	h    *RunHandle
	done chan struct{} // closed when h's handler has fully returned
}

// replace installs h and returns the connection it displaces, if any.
func (s *serverConnSlot) replace(h *RunHandle, done chan struct{}) (*RunHandle, chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prevH, prevDone := s.h, s.done
	s.h, s.done = h, done
	return prevH, prevDone
}

// drain waits, at most d, for the current connection's handler to return.
func (s *serverConnSlot) drain(d time.Duration) {
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(d):
	}
}

// handleAgentProxyConn drives the agent-proxy ceremony for an agent-dialed
// peer.Conn. Closes pc unconditionally on return (per spec ordering: SetProxy
// → ack → Close, all inside runAgentProxyCeremony, then this defer fires).
func handleAgentProxyConn(ctx context.Context, cfg Config, sessionRef *atomic.Pointer[Session], ep objproto.Endpoint, pc *peer.Conn, first firstMsgT) {
	defer pc.Close()

	if remote := pc.Connection().ConnectionID(); !agentProxySourceAllowed(remote) {
		// No EstablishResponse: this runner's own agents arrive from loopback
		// (ListenAndServe refuses to start otherwise), so whoever is refused
		// here is not one of them.
		cfg.Logger.Warn("agent proxy: refused a request from a non-loopback address",
			"remote", remote.String())
		return
	}

	var envelope protocol.ProxyControl
	if _, err := envelope.Decode(first.payload); err != nil {
		cfg.Logger.Warn("agent proxy: decode ProxyControl failed", "err", err)
		return
	}
	if envelope.Kind != protocol.ProxyControlKind_Request {
		cfg.Logger.Warn("agent proxy: first message is not Request", "kind", envelope.Kind)
		return
	}
	req := envelope.Request()
	if req == nil {
		cfg.Logger.Warn("agent proxy: Request variant nil")
		return
	}

	sess := sessionRef.Load()
	var serverCID objproto.ConnectionID
	hasServerConn := sess != nil
	if hasServerConn {
		serverCID = sess.ServerCIDForProxyAllocate()
	}
	taskExists := func(t protocol.TaskID) bool {
		if sess == nil {
			return false
		}
		return sess.HasTask(t)
	}

	st := &proxyHandlerState{
		serverCID:     serverCID,
		hasServerConn: hasServerConn,
		taskExists:    taskExists,
	}

	if err := runAgentProxyCeremony(ctx, cfg.Logger, st, ep, pc, *req, sess); err != nil {
		cfg.Logger.Error("agent proxy ceremony failed", "err", err)
	}
}

// buildListenEndpoint constructs a Mutual-mode endpoint matching the
// WSListen / UDPListen split, in parallel with server.buildEndpoint. The
// returned httpServer is non-nil when the WS leg is active; callers use
// it to invoke Shutdown on ctx cancel so the port releases promptly.
// httpServerDone receives the http.Server's terminal error (or nil) and
// is also the channel ListenAndServe waits on inside shutdownHTTP.
func buildListenEndpoint(cfg ListenConfig, wsPath string) (objproto.Endpoint, *http.Server, chan error, error) {
	httpServerDone := make(chan error, 1)

	switch {
	case cfg.WSListen != "" && cfg.UDPListen == "":
		mux := http.NewServeMux()
		ep, err := transport.WebSocketEndpoint(mux, transport.WebSocketConfig{
			Logger: cfg.Logger,
			Path:   wsPath,
			Mode:   objproto.EndpointModeMutual,
		})
		if err != nil {
			return nil, nil, nil, fmt.Errorf("ws endpoint: %w", err)
		}
		httpServer := &http.Server{Addr: cfg.WSListen, Handler: mux}
		go func() {
			if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				httpServerDone <- err
				return
			}
			httpServerDone <- nil
		}()
		return ep, httpServer, httpServerDone, nil

	case cfg.WSListen == "" && cfg.UDPListen != "":
		port, err := parseListenPortRunner(cfg.UDPListen)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("runner: udp listen %q: %w", cfg.UDPListen, err)
		}
		ep, err := transport.UDPEndpoint(cfg.Logger, port, objproto.EndpointModeMutual)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("udp endpoint: %w", err)
		}
		// UDP-only: no HTTP server to wait on. Leave the channel open so
		// the select arm in ListenAndServe never fires until shutdown.
		return ep, nil, httpServerDone, nil

	default: // both set → dualstack
		port, err := parseListenPortRunner(cfg.UDPListen)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("runner: udp listen %q: %w", cfg.UDPListen, err)
		}
		mux := http.NewServeMux()
		ds, err := transport.UDPWebsocketDualStackEndpoint(transport.UDPWebsocketDualStackConfig{
			Logger:  cfg.Logger,
			UDPPort: port,
			Mux:     mux,
			WS: transport.WebSocketConfig{
				Logger: cfg.Logger,
				Path:   wsPath,
				Mode:   objproto.EndpointModeMutual,
			},
		})
		if err != nil {
			return nil, nil, nil, fmt.Errorf("dualstack endpoint: %w", err)
		}
		httpServer := &http.Server{Addr: cfg.WSListen, Handler: mux}
		go func() {
			if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				httpServerDone <- err
				return
			}
			httpServerDone <- nil
		}()
		return ds.Endpoint, httpServer, httpServerDone, nil
	}
}

// deriveProxyVia is the address this runner's agents dial for the proxy.
// WSListen wins when set: the http.Server binds exactly that host. A UDP-only
// runner is always dialed at 127.0.0.1, because buildListenEndpoint passes the
// UDP leg only the port and the socket binds every interface; the host in
// UDPListen would otherwise send agents to a non-loopback address the proxy
// refuses (agentProxySourceAllowed).
func deriveProxyVia(cfg ListenConfig) (string, error) {
	if cfg.WSListen != "" {
		return "ws:" + cfg.WSListen + "-*", nil
	}
	port, err := parseListenPortRunner(cfg.UDPListen)
	if err != nil {
		return "", fmt.Errorf("runner: udp listen %q: %w", cfg.UDPListen, err)
	}
	return fmt.Sprintf("udp:127.0.0.1:%d-*", port), nil
}

// parseListenPortRunner accepts "host:port" or ":port" and returns the port.
// Named with a Runner suffix to avoid colliding with server.parseListenPort
// at the symbol level (different package, but keeps grep results unambiguous).
func parseListenPortRunner(addr string) (uint16, error) {
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, fmt.Errorf("expected host:port (got %q): %w", addr, err)
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return 0, fmt.Errorf("port %q: %w", portStr, err)
	}
	return uint16(port), nil
}
