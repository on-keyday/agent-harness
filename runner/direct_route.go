package runner

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/directpath"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

// The runner's part in the direct route
// (docs/superpowers/specs/2026-12-31-direct-route-nat-traversal-design.md §2).

const (
	// maxDirectAttempts is how many attempts send checks at once (S1).
	maxDirectAttempts = 4
	// maxGathered and gatheredFor bound the candidates kept for requests to
	// come; the server forgets an attempt after the same minute.
	maxGathered = 64
	gatheredFor = time.Minute
	// directHelloTimeout ends a connection on the direct socket that says
	// nothing.
	directHelloTimeout = 10 * time.Second
	// maxObserveFor bounds how long a server may have this runner answer one
	// attempt's path checks.
	maxObserveFor = 30 * time.Second
)

// directRoute is a session's udp socket for the direct route and the attempts
// on it.
type directRoute struct {
	sock *directpath.Socket

	mu       sync.Mutex
	gathered map[[16]byte]*gathering
	running  int
	bySlot   map[uint16]context.CancelFunc // stops the checks once its connection is there
}

type gathering struct {
	made time.Time
	done chan struct{}
	end  protocol.PathEnd // once done is closed
	err  error
}

// directRoute makes the session's on first use. ctx is the connection
// lifetime of what the socket accepts, and its end closes the socket.
func (s *Session) directRoute(ctx context.Context) *directRoute {
	s.directOnce.Do(func() {
		d := &directRoute{gathered: map[[16]byte]*gathering{}, bySlot: map[uint16]context.CancelFunc{}}
		log := s.logger()
		d.sock = &directpath.Socket{Mode: objproto.EndpointModeMutual, Logger: log, OnOpen: func(u *transport.UDPSocket) {
			// S2: a key exchange only from an address that took part in a check
			// of a live attempt.
			u.SetNewConnectionFilter(func(cid objproto.ConnectionID) bool { return u.PathChecked(cid.Addr) })
			log.Info("direct route: udp socket opened", "port", u.LocalPort())
			go s.acceptDirect(ctx, log, d, u)
		}}
		context.AfterFunc(ctx, d.sock.Close)
		s.direct = d
	})
	return s.direct
}

// acceptDirect serves the connections on the direct socket. Each redeems a
// grant or is closed: nothing else is spoken there.
func (s *Session) acceptDirect(ctx context.Context, log *slog.Logger, d *directRoute, u *transport.UDPSocket) {
	ref := new(atomic.Pointer[Session])
	ref.Store(s)
	conns := u.GetNewActiveConnectionChannel()
	for {
		select {
		case <-ctx.Done():
			return
		case <-u.Done():
			return
		case conn, ok := <-conns:
			if !ok {
				return
			}
			d.arrived(conn.ConnectionID().ID)
			pc := peer.WrapAcceptedConn(ctx, conn, peer.DialConfig{Logger: log})
			go s.serveDirectConn(ctx, log, ref, pc)
		}
	}
}

func (s *Session) serveDirectConn(ctx context.Context, log *slog.Logger, ref *atomic.Pointer[Session], pc *peer.Conn) {
	first := make(chan firstMsgT, 1)
	pc.SetOnControl(func(kind appwire.AppKind, payload []byte) {
		select {
		case first <- firstMsgT{kind: kind, payload: append([]byte(nil), payload...)}:
		default:
		}
	})
	pc.Start(ctx)
	t := time.NewTimer(directHelloTimeout)
	defer t.Stop()
	select {
	case msg := <-first:
		if msg.kind == appwire.AppKind_PskAuth {
			handleDataPlaneConn(ctx, Config{Logger: log}, ref, pc, msg)
			return
		}
		log.Warn("direct route: a connection opened with something else than a grant", "kind", msg.kind)
	case <-pc.Done():
	case <-t.C:
	case <-ctx.Done():
	}
	pc.Close()
}

// arrived stops the checks of the attempt whose connection has come.
func (d *directRoute) arrived(slot uint16) {
	d.mu.Lock()
	stop := d.bySlot[slot]
	d.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// begin takes one of the maxDirectAttempts places.
func (d *directRoute) begin() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.running >= maxDirectAttempts {
		return false
	}
	d.running++
	return true
}

func (d *directRoute) finish() {
	d.mu.Lock()
	d.running--
	d.mu.Unlock()
}

// handleGatherCandidates finds out this runner's addresses for a request the
// client has yet to make, so that the request need not wait for them.
func (s *Session) handleGatherCandidates(ctx context.Context, req protocol.GatherCandidatesRequest) {
	if s.dataRoutes().RefuseDirect {
		return
	}
	d := s.directRoute(ctx)
	now := time.Now()
	g := &gathering{made: now, done: make(chan struct{})}
	d.mu.Lock()
	for id, o := range d.gathered {
		if now.Sub(o.made) > gatheredFor {
			delete(d.gathered, id)
		}
	}
	if _, twice := d.gathered[req.Attempt]; twice || len(d.gathered) >= maxGathered {
		d.mu.Unlock()
		return // the request is answered unknown_attempt
	}
	d.gathered[req.Attempt] = g
	d.mu.Unlock()
	go func() {
		defer close(g.done)
		sock, release, err := d.sock.Acquire()
		if err != nil {
			g.err = err
			s.logger().Warn("direct route: no udp socket", "err", err)
			return
		}
		defer release()
		g.end = directpath.Gather(ctx, sock, req.Observers, s.ServerCID.Addr, s.ServerCID.Transport == "udp")
	}()
}

// directAttempt is one attempt this runner takes part in: its addresses are
// known and its checks are answered. The caller sends the answer and calls run,
// or drop.
type directAttempt struct {
	answer protocol.DirectAnswer
	run    func(ctx context.Context, stop func(*directpath.Checks) bool)
	drop   func()
}

// answerOffer readies this end for the client's offer.
func (s *Session) answerOffer(ctx context.Context, offer *protocol.DirectOffer) (*directAttempt, protocol.AuthorizeDataPlaneStatus) {
	if s.dataRoutes().RefuseDirect {
		return nil, protocol.AuthorizeDataPlaneStatus_RouteRefused
	}
	d := s.directRoute(ctx)
	d.mu.Lock()
	g := d.gathered[offer.Attempt]
	delete(d.gathered, offer.Attempt)
	d.mu.Unlock()
	if g == nil || time.Since(g.made) > gatheredFor {
		return nil, protocol.AuthorizeDataPlaneStatus_UnknownAttempt
	}
	if !d.begin() {
		return nil, protocol.AuthorizeDataPlaneStatus_TooManyAttempts
	}
	select {
	case <-g.done:
	case <-ctx.Done():
		d.finish()
		return nil, protocol.AuthorizeDataPlaneStatus_NoDirectSocket
	}
	sock, release, err := d.sock.Acquire()
	if g.err != nil || err != nil {
		if err == nil {
			release()
		}
		d.finish()
		return nil, protocol.AuthorizeDataPlaneStatus_NoDirectSocket
	}
	a := &directAttempt{answer: protocol.DirectAnswer{End: g.end}}
	if _, err := rand.Read(a.answer.Token[:]); err != nil {
		panic(fmt.Sprintf("direct route: crypto/rand: %v", err))
	}
	checks := directpath.NewChecks(sock, a.answer.Token, offer.End, g.end)
	a.run = func(ctx context.Context, stop func(*directpath.Checks) bool) {
		defer d.finish()
		// The socket stays acquired while its token can still bring a
		// connection, so an idle close does not come between.
		time.AfterFunc(directpath.TokenLife, release)
		checks.Run(ctx, func() bool { return stop(checks) })
	}
	a.drop = func() {
		sock.ForgetPathChecks(a.answer.Token)
		release()
		d.finish()
	}
	return a, protocol.AuthorizeDataPlaneStatus_OkDirect
}

// handleAuthorizeDirect is handleAuthorizeDataPlane for a client that offers
// its addresses. It waits for this runner's own, so it runs off the receive
// loop.
func (s *Session) handleAuthorizeDirect(ctx context.Context, req protocol.AuthorizeDataPlaneRequest, sendResponse func(protocol.AuthorizeDataPlaneResponse) error) {
	log := s.logger()
	refuse := func(st protocol.AuthorizeDataPlaneStatus) {
		if err := sendResponse(protocol.AuthorizeDataPlaneResponse{SlotId: req.SlotId, Status: st}); err != nil {
			log.Warn("data plane: send authorize response failed", "err", err, "status", st)
		}
	}
	a, st := s.answerOffer(ctx, req.DirectOffer())
	if st != protocol.AuthorizeDataPlaneStatus_OkDirect {
		refuse(st)
		return
	}
	s.startGrantSweeper(ctx, log)
	if st := s.ensureGrants().insert(req.Grant, req.SlotId, req.Mtu(), true); st != protocol.AuthorizeDataPlaneStatus_Ok {
		a.drop()
		refuse(st)
		return
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	d := s.direct
	d.mu.Lock()
	d.bySlot[req.SlotId] = stop
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.bySlot, req.SlotId)
		d.mu.Unlock()
	}()
	resp := protocol.AuthorizeDataPlaneResponse{SlotId: req.SlotId, Status: protocol.AuthorizeDataPlaneStatus_OkDirect}
	resp.SetDirect(a.answer)
	if err := sendResponse(resp); err != nil {
		log.Warn("data plane: send authorize response failed", "err", err)
		s.ensureGrants().Forget(req.Grant.GrantId)
		a.drop()
		return
	}
	a.run(runCtx, func(*directpath.Checks) bool { return false })
}

// handleCheckPaths checks the way to a client that carries nothing over it.
func (s *Session) handleCheckPaths(ctx context.Context, req protocol.CheckPathsRequest) {
	log := s.logger()
	send := func(resp protocol.CheckPathsResponse) error {
		rm := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_CheckPathsResponse}
		rm.SetCheckPathsResponse(resp)
		return s.Sender.Send(rm.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)}))
	}
	resp := protocol.CheckPathsResponse{RequestId: req.RequestId}
	a, st := s.answerOffer(ctx, &req.Offer)
	resp.Status = st
	if a != nil {
		resp.SetDirect(a.answer)
	}
	if err := send(resp); err != nil {
		log.Warn("direct route: send check_paths response failed", "err", err)
		if a != nil {
			a.drop()
		}
		return
	}
	if a != nil {
		// Both directions shown: the client has, or is about to have, its answer.
		a.run(ctx, func(c *directpath.Checks) bool { return c.Heard && len(c.Paths) > 0 })
	}
}

// handleExpectPathChecks makes this runner an observer of an attempt between
// two others: it answers their checks with the address they came from.
func (s *Session) handleExpectPathChecks(req protocol.ExpectPathChecksRequest) {
	if s.observer() == "" || s.Endpoint == nil {
		return
	}
	until := time.Now().Add(min(time.Duration(req.ForMs)*time.Millisecond, maxObserveFor))
	for _, t := range req.Tokens {
		s.Endpoint.ExpectPathChecks(t.Token, objproto.PathCheckConfig{Until: until, Answer: true})
	}
}

// observer is the roots file's, "" for none or for a runner without a udp
// socket others could ask.
func (s *Session) observer() string {
	if s.rootsState == nil || !s.udpEndpoint {
		return ""
	}
	return s.rootsState.Load().Observer
}

// SendDirectSocket tells the server that this runner takes part in the direct
// route, and whether it observes. Not asked first whether the server reads it:
// one from before it drops the message and keeps the connection.
func (r *TaskRegistry) SendDirectSocket(observer string) error {
	m := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_DirectSocket}
	var d protocol.DirectSocket
	d.SetObserver([]byte(observer))
	m.SetDirectSocket(d)
	return r.sendAnswered(&m)
}

// ReportDirectSocket sends it for cfg's current configuration. listensUDP says
// that the endpoint has a port others can be told.
func ReportDirectSocket(cfg Config, listensUDP bool) {
	obs := configInUse(cfg).Observer
	if obs != "" && !listensUDP {
		slog.Warn("roots file: observer is not offered: this runner does not listen on udp (--udp-listen)", "observer", obs)
		obs = ""
	}
	if err := cfg.Tasks.SendDirectSocket(obs); err != nil {
		slog.Info("direct socket not reported", "err", err)
	}
}
