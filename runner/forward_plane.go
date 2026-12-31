package runner

import (
	"context"
	"encoding/hex"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// This runner's file_and_forward_routes setting, and the port forwards whose
// bytes cross a data-plane connection of their own instead of the server's
// (docs/superpowers/specs/2026-12-31-runner-data-routes-design.md).

// dataRoutes is the setting in use. It is read at every use, never kept: a
// reread of the roots file replaces it under a live connection.
func (s *Session) dataRoutes() protocol.DataRoutePolicy {
	if s.rootsState == nil {
		return protocol.DataRoutesAny
	}
	return s.rootsState.Load().DataRoutes
}

const (
	refusedSplice = "this runner's file_and_forward_routes=no-splice refuses a forward the server can read"
	refusedDirect = "this runner's file_and_forward_routes=no-direct refuses a direct connection"
)

// handleSplicedPortForward is a forward whose bytes come through the server:
// what the server connection's dispatch calls, and where no-splice refuses it.
func (s *Session) handleSplicedPortForward(ctx context.Context, req *protocol.RunnerOpenPortForwardRequest) {
	if !s.dataRoutes().RefuseSplice {
		s.handleOpenPortForward(ctx, req)
		// The setting may have changed after the check above and before the
		// forward was in a registry endRefusedForwards reads.
		if s.dataRoutes().RefuseSplice {
			s.endRefusedForwards()
		}
		return
	}
	s.logger().Warn("port_forward: refused", "forward_id", req.ForwardId, "task_id", hex.EncodeToString(req.TaskId.Id[:]), "why", refusedSplice)
	switch {
	case req.Direction != protocol.PortForwardDirection_Local:
		s.sendSetupResult(req.ForwardId, false, refusedSplice)
	case req.Protocol == protocol.ForwardProtocol_Udp:
		s.sendForwardEnded(req.ForwardId, refusedSplice)
	default:
		if st := peer.WaitForBidirectionalStream(ctx, s.Streams, trsf.StreamID(req.StreamId)); st != nil {
			_ = st.CloseBoth()
		}
	}
}

// endRefusedForwards ends every standing forward the setting in use refuses,
// and tells the server why. What stands is what would go on taking new
// connections or datagrams: a -R listener, a udp registration, an ip link, and
// a forward on a data plane. A tcp -L through the server holds nothing here;
// its next connection is refused above. Connections already open through the
// server, and transfers in progress, run to their end.
func (s *Session) endRefusedForwards() {
	p := s.dataRoutes()
	if p.RefuseSplice {
		for _, id := range s.endSplicedForwards() {
			s.sendForwardEnded(id, refusedSplice)
		}
	}
	if p.RefuseDirect {
		for _, id := range s.ensureGrants().endForwards(func(_ uint64, direct bool) bool { return direct }) {
			s.sendForwardEnded(id, refusedDirect)
		}
	}
}

// endSplicedForwards releases every forward the server connection carries,
// leaving the registries open for the next one, and returns their ids.
func (s *Session) endSplicedForwards() []uint64 {
	ids := s.rforwardListeners().ids()
	ids = append(ids, s.udpForwardRegistry().ids()...)
	ids = append(ids, s.ipLinkRegistry().ids()...)
	var ended []uint64
	for _, id := range ids {
		closed := s.rforwardListeners().close(id)
		closed = s.udpForwardRegistry().close(id) || closed
		if l := s.ipLinkRegistry().remove(id); l != nil {
			_ = l.Close()
			closed = true
		}
		if closed {
			ended = append(ended, id)
		}
	}
	return ended
}

func (r *remoteForwardListeners) ids() (ids []uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := range r.m {
		ids = append(ids, id)
	}
	return ids
}

func (u *udpForwards) ids() (ids []uint64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for id := range u.m {
		ids = append(ids, id)
	}
	for id := range u.remotes {
		ids = append(ids, id)
	}
	return ids
}

func (r *ipLinks) ids() (ids []uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := range r.m {
		ids = append(ids, id)
	}
	return ids
}

// planeForwards are the drop counters of the udp forwards that have a
// connection of their own, by forward id. The forwards themselves are held by
// their grants (grantStore.ClaimForward), which is what ends them.
type planeForwards struct {
	mu    sync.Mutex
	drops map[uint64]*protocol.ForwardDropCounters
}

func (p *planeForwards) set(id uint64, c *protocol.ForwardDropCounters) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.drops == nil {
		p.drops = map[uint64]*protocol.ForwardDropCounters{}
	}
	if c == nil {
		delete(p.drops, id)
		return
	}
	p.drops[id] = c
}

func (p *planeForwards) dropsFor(id uint64) (protocol.ForwardDropsBody, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.drops[id]
	if !ok {
		return protocol.ForwardDropsBody{}, false
	}
	return c.Snapshot(id), true
}

// serveForwardPlane carries one port forward over the client's own connection
// pc until either end of it goes. What it dials or listens on is the grant's,
// never the client's word. The handshake is answered ok only once this end is
// up, so a client that sees ok has a forward that works.
//
// The connection ends when the server says the forward is over
// (ClosePortForward), when this runner's setting comes to refuse it, when the
// server connection the grant came on ends (nothing could withdraw it after
// that), or when the client goes. The last is reported, so the server drops
// the row.
func (s *Session) serveForwardPlane(ctx context.Context, pc *peer.Conn, grant protocol.DataPlaneGrant) {
	log := s.logger()
	f := grant.Forward()
	if f == nil {
		sendPskAuthStatus(pc, protocol.PskAuthStatus_NotPermitted)
		return
	}
	taskIDHex := hex.EncodeToString(grant.TaskId.Id[:])
	log = log.With("fwd", f.ForwardId, "task_id", taskIDHex)
	if st := s.ensureGrants().Validate(grant.GrantId, grant.TaskId, grant.Kind, 0, time.Now()); st != protocol.ClientHelloStatus_Ok {
		log.Warn("forward plane: grant refused", "status", st)
		sendPskAuthStatus(pc, pskStatusFor(st))
		return
	}
	// cancel is how the forward is ended from this side: serveForwardPlane
	// returns, and its caller closes pc, telling the client. ctx itself is the
	// accept loop's and outlives the connection.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !s.ensureGrants().ClaimForward(grant.GrantId, cancel) {
		log.Warn("forward plane: refused, the forward is gone or already has its connection")
		sendPskAuthStatus(pc, protocol.PskAuthStatus_NotPermitted)
		return
	}
	defer s.ensureGrants().Forget(grant.GrantId)

	run, stop, err := s.startForwardPlane(ctx, pc, f, taskIDHex)
	if err != nil {
		log.Info("forward plane: this end did not come up", "err", err)
		// The client first: the server stops forwarding this connection's packets
		// when it hears of the end, and the answer goes the same way before it.
		sendPskAuthStatus(pc, protocol.PskAuthStatus_NotPermitted)
		s.sendForwardEnded(f.ForwardId, err.Error())
		return
	}
	defer stop()
	// The setting may have changed between the authorize answer and the claim.
	if s.dataRoutes().RefuseDirect {
		s.endRefusedForwards()
	}
	cid := pc.Connection().ConnectionID().String()
	s.registerTrsfConn(cid, protocol.ConnRole_Cli, pc.Transport(), grant.TaskId)
	defer s.unregisterTrsfConn(cid)

	sendPskAuthStatus(pc, protocol.PskAuthStatus_Ok)
	log.Info("forward plane: up", "direction", f.Direction, "protocol", f.Protocol.String(), "peer", cid)
	ended := make(chan error, 1)
	go func() { ended <- run() }()
	why := "the client's connection for this forward ended"
	select {
	case <-pc.Done():
	case <-ctx.Done():
		log.Info("forward plane: ended by this side")
		return // whoever ended it knows; the server connection may be gone too
	case err := <-ended:
		if err != nil {
			why = err.Error()
		}
	}
	if ctx.Err() != nil {
		return
	}
	log.Info("forward plane: ended", "why", why)
	s.sendForwardEnded(f.ForwardId, why)
}

// startForwardPlane brings up this runner's end of f on pc. run serves until
// the end fails or ctx ends; stop releases what start opened.
func (s *Session) startForwardPlane(ctx context.Context, pc *peer.Conn, f *protocol.RunnerOpenPortForwardRequest, taskIDHex string) (run func() error, stop func(), err error) {
	if f.Direction == protocol.PortForwardDirection_Link {
		return s.startLinkPlane(ctx, pc, f)
	}
	sockets, refusal := s.forwardSocketsFor(taskIDHex, string(f.AgentProfile), f.Host())
	if refusal != "" {
		return nil, nil, forwardPlaneError(refusal)
	}
	log := s.logger()
	udp := f.Protocol == protocol.ForwardProtocol_Udp
	target := net.JoinHostPort(string(f.RemoteHost), strconv.Itoa(int(f.RemotePort)))
	switch {
	case f.Direction == protocol.PortForwardDirection_Local && f.Protocol == protocol.ForwardProtocol_Tcp:
		return func() error { return s.servePlaneStreams(ctx, pc, f.ForwardId, sockets, target) }, func() {}, nil

	case f.Direction == protocol.PortForwardDirection_Remote && f.Protocol == protocol.ForwardProtocol_Tcp:
		ln, err := listenRemoteForward(ctx, sockets, string(f.BindAddr), int(f.BindPort))
		if err != nil {
			return nil, nil, err
		}
		return func() error { return acceptPlaneConns(pc, f.ForwardId, ln) }, func() { _ = ln.Close() }, nil

	case f.Direction == protocol.PortForwardDirection_Local && udp:
		u := &udpForward{forwardID: f.ForwardId, target: target, sockets: sockets, send: pc, flows: map[uint32]*udpFlow{}}
		onPlaneDatagram(pc, f.ForwardId, func(dg *protocol.ForwardDatagram) { u.deliver(dg.FlowId, dg.Payload, log) })
		s.planeForwards.set(f.ForwardId, &u.drops)
		return func() error { sweepUntil(ctx, u.reapIdle); return nil },
			func() { s.planeForwards.set(f.ForwardId, nil); u.closeAll() }, nil

	case f.Direction == protocol.PortForwardDirection_Remote && udp:
		rem := &udpRemoteForward{forwardID: f.ForwardId, send: pc, byAddr: map[string]uint32{}, byID: map[uint32]*udpRemotePeer{}}
		lctx, cancel := context.WithTimeout(ctx, forwardSetupTimeout)
		defer cancel()
		bind := string(f.BindAddr)
		if bind == "" {
			bind = "127.0.0.1"
		}
		if rem.conn, err = sockets.ListenUDP(lctx, targetAddr(bind, f.BindPort), rem.drops.NoteQueue); err != nil {
			return nil, nil, err
		}
		onPlaneDatagram(pc, f.ForwardId, rem.deliver)
		s.planeForwards.set(f.ForwardId, &rem.drops)
		go sweepUntil(ctx, rem.reapIdle)
		return rem.readLoop, func() { s.planeForwards.set(f.ForwardId, nil); _ = rem.conn.Close() }, nil
	}
	return nil, nil, forwardPlaneError("this runner carries no " + f.Protocol.String() + " forward of this direction on a connection of its own")
}

// startLinkPlane is startForwardPlane for an ip link. Its device is on the
// runner's host, whatever the task's agent runs in.
func (s *Session) startLinkPlane(ctx context.Context, pc *peer.Conn, f *protocol.RunnerOpenPortForwardRequest) (run func() error, stop func(), err error) {
	l, up, err := s.openIPLink(f, pc)
	if err != nil {
		return nil, nil, err
	}
	s.logger().Info(up, "fwd", f.ForwardId)
	broken := make(chan error, 2) // the device failed: one from each direction, and no more is read
	onPlaneDatagram(pc, f.ForwardId, func(dg *protocol.ForwardDatagram) {
		if err := l.Deliver(dg); err != nil {
			select {
			case broken <- err:
			default:
			}
		}
	})
	s.planeForwards.set(f.ForwardId, &l.Drops)
	run = func() error {
		go func() { broken <- l.Run(ctx) }()
		return <-broken
	}
	return run, func() { s.planeForwards.set(f.ForwardId, nil); _ = l.Close() }, nil
}

type forwardPlaneError string

func (e forwardPlaneError) Error() string { return string(e) }

// servePlaneStreams dials target for every stream the client opens.
func (s *Session) servePlaneStreams(ctx context.Context, pc *peer.Conn, id uint64, sockets forwardSockets, target string) error {
	log := s.logger()
	for {
		st, err := pc.Transport().AcceptBidirectionalStream(ctx)
		if err != nil {
			return err
		}
		go func() {
			if err := protocol.ReadForwardStreamHead(st, id); err != nil {
				log.Warn("forward plane: stream refused", "fwd", id, "err", err)
				_ = st.CloseBoth()
				return
			}
			conn, err := sockets.DialTCP(ctx, target)
			if err != nil {
				log.Info("forward plane: dial failed", "fwd", id, "addr", target, "err", err)
				_ = st.CloseBoth()
				return
			}
			spliceConnStream(conn, st)
		}()
	}
}

// acceptPlaneConns opens one stream to the client per connection ln accepts.
func acceptPlaneConns(pc *peer.Conn, id uint64, ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			st := pc.Transport().CreateBidirectionalStream()
			if st == nil {
				_ = conn.Close()
				return
			}
			if err := protocol.WriteForwardStreamHead(st, id); err != nil {
				_ = st.CloseBoth()
				_ = conn.Close()
				return
			}
			spliceConnStream(conn, st)
		}()
	}
}

// onPlaneDatagram hands pc's datagrams for forward id to deliver, and drops
// any other: this connection was authorized for one forward.
func onPlaneDatagram(pc *peer.Conn, id uint64, deliver func(*protocol.ForwardDatagram)) {
	pc.SetOnDatagram(func(kind appwire.AppKind, payload []byte) {
		if kind != appwire.AppKind_ForwardDatagram {
			return
		}
		var dg protocol.ForwardDatagram
		if err := dg.DecodeExact(payload); err != nil || dg.ForwardId != id {
			return
		}
		deliver(&dg)
	})
}

// sweepUntil runs reap on the idle sweep's interval until ctx ends.
func sweepUntil(ctx context.Context, reap func(now time.Time)) {
	t := time.NewTicker(udpFlowSweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			reap(now)
		}
	}
}
