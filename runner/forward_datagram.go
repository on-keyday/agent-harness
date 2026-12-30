package runner

import (
	"context"
	"encoding/hex"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/forwardmux"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// udpFlowIdleTimeout is how long a flow with no traffic survives.
//
// UDP has no close, so a flow ends only by going quiet. 60s sits between
// conntrack's two UDP timeouts — 30s while a reply is still unseen, 180s once
// one has arrived — which are the numbers every middlebox on the path is
// already applying to the same traffic.
const udpFlowIdleTimeout = 60 * time.Second

// udpFlowSweepInterval is how often idle flows are reaped. Coarse relative to
// the timeout, because the cost of a flow living a few seconds too long is one
// socket and the cost of sweeping often is a lock taken on every tick.
const udpFlowSweepInterval = 15 * time.Second

// udpFlowsPerForward caps the sockets one registration may hold open.
//
// Without it a peer that varies its source port makes the runner open sockets
// without bound — every new port is a new flow, and nothing in UDP says when
// the old one ended. The cap evicts the least recently used, which for this
// traffic is the flow most likely to be finished.
const udpFlowsPerForward = 512

// udpForward is one udp -L registration as the runner sees it: a target to dial
// and the per-flow sockets dialled so far.
//
// The target arrives ONCE, in the RunnerOpenPortForwardRequest that registration
// sends — unlike tcp, where one such request arrives per accepted connection and
// carries the stream for it. A udp flow has no open of its own, so the standing
// instruction is all the runner gets and all it needs.
type udpForward struct {
	drops     protocol.ForwardDropCounters
	forwardID uint64
	target    string
	sockets   forwardSockets
	send      datagramSender

	mu    sync.Mutex
	flows map[uint32]*udpFlow
}

// udpFlow is one 5-tuple: the socket the runner dialled for it, and when it was
// last used. The socket is per flow rather than shared because the target's
// reply has to come back on the socket the request left from — that is what
// makes a reply a reply.
//
// conn is nil while it is being dialled, which may mean starting a helper or
// asking a resolver; datagrams wait in pending meanwhile. All under
// udpForward.mu but ctx, which ends with the flow.
type udpFlow struct {
	conn     net.Conn
	pending  [][]byte
	lastSeen time.Time
	ctx      context.Context
	cancel   context.CancelFunc
}

// udpFlowPending is how many datagrams wait for a flow's dial; more are dropped
// and counted.
const udpFlowPending = 64

// endLocked releases the flow, which its caller has taken out of the table.
// Caller holds udpForward.mu.
func (fl *udpFlow) endLocked() {
	fl.cancel()
	if fl.conn != nil {
		_ = fl.conn.Close()
	}
}

// datagramSender is the outbound half a udp forward needs. Narrower than Sender
// on purpose: the flow reader goroutines hold one of these, and handing them
// the whole Sender would let a reply path reach the control frame.
type datagramSender interface {
	SendDatagram(b []byte) error
	MaxDatagramSize() int
}

// udpForwards is the runner's registry of udp -L forwards, keyed by the
// server-assigned forward id.
type udpForwards struct {
	mu sync.Mutex
	m  map[uint64]*udpForward
	// remotes holds the -R half. A separate map rather than one interface,
	// because the two are not variations on a type: one dials per flow and the
	// other listens once, and a forward id belongs to exactly one of them.
	remotes map[uint64]*udpRemoteForward
	// closed is set by closeAll: the connection holding these registrations
	// has ended, and a socket registered after that would be owned by nothing.
	closed bool

	// done closes when closeAll releases the registry, which also ends sweep:
	// the ctx sweep runs on outlives the connection (see connect.go).
	doneOnce sync.Once
	done     chan struct{}
}

func (u *udpForwards) doneCh() chan struct{} {
	u.doneOnce.Do(func() { u.done = make(chan struct{}) })
	return u.done
}

// closeAll releases every registration and every socket under it, and stops
// the sweep. Called when the connection that holds them ends: a reconnect
// builds a fresh Session, and the server ends these forwards with runner_gone.
func (u *udpForwards) closeAll() {
	u.mu.Lock()
	locals, remotes := u.m, u.remotes
	u.m, u.remotes = nil, nil
	u.closed = true
	u.mu.Unlock()
	for _, f := range locals {
		f.closeAll()
	}
	for _, r := range remotes {
		_ = r.conn.Close()
	}
	done := u.doneCh()
	select {
	case <-done:
	default:
		close(done)
	}
}

// add records a -L registration, and returns nil when the registry was already
// released.
func (u *udpForwards) add(id uint64, target string, sockets forwardSockets, send datagramSender) *udpForward {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil
	}
	if u.m == nil {
		u.m = map[uint64]*udpForward{}
	}
	f := &udpForward{forwardID: id, target: target, sockets: sockets, send: send, flows: map[uint32]*udpFlow{}}
	u.m[id] = f
	return f
}

func (u *udpForwards) get(id uint64) (*udpForward, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	f, ok := u.m[id]
	return f, ok
}

// addRemote records a -R registration, whose conn is its listening socket, and
// reports false when the registry was already released -- the caller then owns
// the socket and must close it.
func (u *udpForwards) addRemote(r *udpRemoteForward) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return false
	}
	if u.remotes == nil {
		u.remotes = map[uint64]*udpRemoteForward{}
	}
	u.remotes[r.forwardID] = r
	return true
}

func (u *udpForwards) getRemote(id uint64) (*udpRemoteForward, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	r, ok := u.remotes[id]
	return r, ok
}

// close drops one registration and every socket under it. Called when the
// server says the forward is over; without it a registration's sockets outlive
// the forward that justified them.
//
// Both maps, unconditionally: the id names one registration and only one map
// holds it, so asking which first would mean carrying the direction on the
// close request for no other reason. It reports whether either held it.
func (u *udpForwards) close(id uint64) bool {
	u.mu.Lock()
	f := u.m[id]
	delete(u.m, id)
	r := u.remotes[id]
	delete(u.remotes, id)
	u.mu.Unlock()
	if f != nil {
		f.closeAll()
	}
	if r != nil {
		_ = r.conn.Close()
	}
	return f != nil || r != nil
}

// closeAll drops every flow. Each reader goroutine ends when its socket closes.
func (f *udpForward) closeAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, fl := range f.flows {
		fl.endLocked()
	}
	f.flows = nil
}

// udpForwardRegistry lazily builds the session's registry.
func (s *Session) udpForwardRegistry() *udpForwards {
	if s.udpForwards == nil {
		s.udpForwards = &udpForwards{}
	}
	return s.udpForwards
}

// handleForwardDatagram delivers one datagram to its flow's socket, dialling
// the target the first time a flow id is seen.
//
// A flow is created by its first datagram arriving. That is the whole
// difference from tcp, where the client's accept is what starts a connection
// and a request has to cross the wire before any byte does.
func (s *Session) handleForwardDatagram(dg *protocol.ForwardDatagram) {
	log := s.logger()
	// An ip link's datagram is one IP packet for its tun. flow_id is ignored
	// rather than checked, so a later stage can give it a meaning.
	if l, ok := s.ipLinkRegistry().get(dg.ForwardId); ok {
		if err := l.Deliver(dg.Payload); err != nil {
			s.endIPLink(dg.ForwardId, err)
		}
		return
	}
	// A -R forward's datagrams are REPLIES from the client, routed back to the
	// source that started the flow. Checked first because the two registries
	// are disjoint and this one needs no dial at all.
	if rem, ok := s.udpForwardRegistry().getRemote(dg.ForwardId); ok {
		rem.deliver(dg)
		return
	}
	fwd, ok := s.udpForwardRegistry().get(dg.ForwardId)
	if !ok {
		// The registration is gone, or never reached this runner. Silent: at
		// teardown the far end may still have packets in flight, and one log
		// line per in-flight datagram would drown the reason the forward ended.
		return
	}
	fwd.deliver(dg.FlowId, dg.Payload, log)
}

// deliver sends one datagram to id's socket, dialling it on first use. It does
// not wait for the dial: this runs on the connection's datagram pump, which
// every other forward on the runner shares.
func (f *udpForward) deliver(id uint32, payload []byte, log *slog.Logger) {
	f.mu.Lock()
	if f.flows == nil {
		f.mu.Unlock()
		return // the forward ended
	}
	fl, ok := f.flows[id]
	if !ok {
		if len(f.flows) >= udpFlowsPerForward {
			f.evictOldestLocked()
		}
		fl = &udpFlow{}
		fl.ctx, fl.cancel = context.WithCancel(context.Background())
		f.flows[id] = fl
		go f.dial(id, fl, log)
	}
	fl.lastSeen = time.Now()
	conn := fl.conn
	if conn == nil {
		if len(fl.pending) >= udpFlowPending {
			f.drops.NoteQueue(1)
		} else {
			fl.pending = append(fl.pending, append([]byte(nil), payload...))
		}
	}
	f.mu.Unlock()
	if conn != nil {
		f.write(conn, payload, log)
	}
}

// dial opens fl's socket, sends what waited for it in order, and starts its
// reader.
func (f *udpForward) dial(id uint32, fl *udpFlow, log *slog.Logger) {
	conn, err := f.sockets.DialUDP(fl.ctx, f.target, f.drops.NoteQueue)
	if err != nil {
		if fl.ctx.Err() == nil {
			log.Info("udp forward: dial failed", "fwd", f.forwardID, "target", f.target, "err", err)
		}
		f.drop(id, fl)
		return
	}
	for {
		f.mu.Lock()
		if fl.ctx.Err() != nil { // ended while this was dialling
			f.mu.Unlock()
			_ = conn.Close()
			return
		}
		pending := fl.pending
		fl.pending = nil
		if len(pending) == 0 {
			fl.conn = conn
			f.mu.Unlock()
			break
		}
		f.mu.Unlock()
		for _, p := range pending {
			f.write(conn, p, log)
		}
	}
	f.readReplies(id, fl, conn, log)
}

func (f *udpForward) write(conn net.Conn, payload []byte, log *slog.Logger) {
	switch _, err := conn.Write(payload); {
	case err == forwardmux.ErrQueueFull:
		f.drops.NoteQueue(1)
	case err != nil:
		log.Info("udp forward: write to target failed", "fwd", f.forwardID, "err", err)
	}
}

// drop ends fl, unless another flow has taken its id.
func (f *udpForward) drop(id uint32, fl *udpFlow) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.flows[id] == fl {
		delete(f.flows, id)
	}
	fl.endLocked()
}

// evictOldestLocked drops the least recently used flow. Caller holds f.mu.
func (f *udpForward) evictOldestLocked() {
	var oldestID uint32
	var oldest *udpFlow
	for id, fl := range f.flows {
		if oldest == nil || fl.lastSeen.Before(oldest.lastSeen) {
			oldestID, oldest = id, fl
		}
	}
	if oldest == nil {
		return
	}
	delete(f.flows, oldestID)
	oldest.endLocked()
}

// readReplies pumps the target's answers back under the same flow id, which is
// what makes them answers: the client keyed its own source address by that id
// and has no other way to know where to write them.
func (f *udpForward) readReplies(id uint32, fl *udpFlow, conn net.Conn, log *slog.Logger) {
	// A socket that failed -- the target refused, the helper holding it ended --
	// carries nothing more: the flow's next datagram dials a new one.
	defer f.drop(id, fl)
	buf := make([]byte, 64*1024)
	for fl.ctx.Err() == nil {
		// A read deadline rather than a bare Read, so a flow whose target never
		// answers still wakes often enough to be reaped.
		_ = conn.SetReadDeadline(time.Now().Add(udpFlowSweepInterval))
		n, err := conn.Read(buf)
		if n > 0 {
			f.mu.Lock()
			fl.lastSeen = time.Now()
			f.mu.Unlock()
			f.sendBack(id, buf[:n], log)
		}
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return // socket closed (reaped, or the forward ended)
		}
	}
}

// sendBack wraps one reply in its framing and hands it to the transport.
func (f *udpForward) sendBack(id uint32, payload []byte, log *slog.Logger) {
	if f.send == nil {
		return
	}
	send := f.send
	dg := protocol.ForwardDatagram{ForwardId: f.forwardID, FlowId: id, Payload: payload}
	b, err := dg.Append([]byte{byte(appwire.AppKind_ForwardDatagram)})
	if err != nil {
		log.Warn("udp forward: encode reply", "err", err)
		return
	}
	if len(b) > send.MaxDatagramSize() {
		// No fragmentation anywhere below this, so the reply cannot cross.
		// Counted here and reported: the server's oversize counter only sees a
		// datagram that reached it, and one too large for this leg never does.
		f.drops.NoteOversize()
		return
	}
	f.drops.NoteSendError(send.SendDatagram(b))
}

// sweep reaps idle flows until ctx ends.
//
// It had no caller at all until 2026-09-17. sweepIdleFlows was written, and the
// comment below already said "runs for the session", but nothing ever started
// it -- so a runner-side flow was never reaped on its idle timeout and its
// socket stayed open until the 512-flow cap evicted it. Started here, off the
// connection's lifetime, so it dies with the connection rather than outliving
// it on every reconnect: it returns on ctx or when closeAll releases the
// registry.
func (u *udpForwards) sweep(ctx context.Context) {
	t := time.NewTicker(udpFlowSweepInterval)
	defer t.Stop()
	done := u.doneCh()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case now := <-t.C:
			u.sweepIdleFlows(now)
		}
	}
}

// dropsFor reports what this runner refused to send for one forward, and false
// when it holds neither a local nor a remote registration by that id.
//
// Both maps are searched because a forward_id names one registration and which
// map it lives in is a property of its direction, not of the id. A caller
// asking about a -R forward should not have to know that.
func (u *udpForwards) dropsFor(id uint64) (protocol.ForwardDropsBody, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if f, ok := u.m[id]; ok {
		return f.drops.Snapshot(id), true
	}
	if r, ok := u.remotes[id]; ok {
		return r.drops.Snapshot(id), true
	}
	return protocol.ForwardDropsBody{}, false
}

// sweepIdleFlows reaps flows that have gone quiet. Runs for the session, not
// per forward: one ticker is enough for a registry this size, and a ticker per
// forward would be a goroutine per registration doing nothing.
func (u *udpForwards) sweepIdleFlows(now time.Time) {
	u.mu.Lock()
	forwards := make([]*udpForward, 0, len(u.m))
	for _, f := range u.m {
		forwards = append(forwards, f)
	}
	u.mu.Unlock()
	for _, f := range forwards {
		f.reapIdle(now)
	}
}

func (f *udpForward) reapIdle(now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, fl := range f.flows {
		if now.Sub(fl.lastSeen) < udpFlowIdleTimeout {
			continue
		}
		delete(f.flows, id)
		fl.endLocked()
	}
}

// targetAddr renders the dial target the standing instruction named.
func targetAddr(host string, port uint16) string {
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}

// handleDatagram is the runner's datagram seam. One kind reaches it today; the
// switch exists so a second one is a case rather than a rewrite of the caller.
func (s *Session) handleDatagram(kind appwire.AppKind, payload []byte) {
	if kind != appwire.AppKind_ForwardDatagram {
		return
	}
	var dg protocol.ForwardDatagram
	if err := dg.DecodeExact(payload); err != nil {
		s.logger().Warn("udp forward: undecodable datagram", "err", err)
		return
	}
	s.handleForwardDatagram(&dg)
}

// --- udp -R: the runner LISTENS, the client dials -----------------------
//
// The mirror of the -L pair above, and the roles swap with it: here the runner
// holds one socket every source arrives on and allocates the flow ids, while
// the client dials one socket per flow. Whichever end listens is the end that
// sees source addresses, and therefore the end that must name the flows.

// udpRemoteForward is one udp -R registration on the runner: the listening
// socket, and a flow id per source address heard on it.
type udpRemoteForward struct {
	drops     protocol.ForwardDropCounters
	forwardID uint64
	conn      net.PacketConn
	send      datagramSender

	mu     sync.Mutex
	nextID uint32
	byAddr map[string]uint32
	byID   map[uint32]*udpRemotePeer
}

type udpRemotePeer struct {
	addr     net.Addr
	lastSeen time.Time
}

func (r *udpRemoteForward) flowFor(addr net.Addr) uint32 {
	key := addr.String()
	r.mu.Lock()
	defer r.mu.Unlock()
	if id, ok := r.byAddr[key]; ok {
		r.byID[id].lastSeen = time.Now()
		return id
	}
	if len(r.byID) >= udpFlowsPerForward {
		r.evictOldestLocked()
	}
	r.nextID++
	id := r.nextID
	r.byAddr[key] = id
	r.byID[id] = &udpRemotePeer{addr: addr, lastSeen: time.Now()}
	return id
}

func (r *udpRemoteForward) evictOldestLocked() {
	var oldestID uint32
	var oldest *udpRemotePeer
	for id, p := range r.byID {
		if oldest == nil || p.lastSeen.Before(oldest.lastSeen) {
			oldestID, oldest = id, p
		}
	}
	if oldest == nil {
		return
	}
	delete(r.byID, oldestID)
	delete(r.byAddr, oldest.addr.String())
}

// deliver writes one client-side reply back to the source that started its flow.
func (r *udpRemoteForward) deliver(dg *protocol.ForwardDatagram) {
	r.mu.Lock()
	p, ok := r.byID[dg.FlowId]
	if ok {
		p.lastSeen = time.Now()
	}
	r.mu.Unlock()
	if !ok {
		// Reaped while a reply was in flight: no address left to write to, which
		// is also what a NAT box would do with the same packet.
		return
	}
	if _, err := r.conn.WriteTo(dg.Payload, p.addr); err == forwardmux.ErrQueueFull {
		r.drops.NoteQueue(1)
	}
}

func (r *udpRemoteForward) reapIdle(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, p := range r.byID {
		if now.Sub(p.lastSeen) < udpFlowIdleTimeout {
			continue
		}
		delete(r.byID, id)
		delete(r.byAddr, p.addr.String())
	}
}

// readLoop carries each arriving datagram to the client under its flow id until
// the socket fails or is closed, and returns why.
func (r *udpRemoteForward) readLoop() error {
	buf := make([]byte, 64*1024)
	for {
		n, addr, err := r.conn.ReadFrom(buf)
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		id := r.flowFor(addr)
		dg := protocol.ForwardDatagram{ForwardId: r.forwardID, FlowId: id, Payload: buf[:n]}
		b, eerr := dg.Append([]byte{byte(appwire.AppKind_ForwardDatagram)})
		if eerr != nil {
			continue
		}
		if len(b) > r.send.MaxDatagramSize() {
			// No fragmentation below this, so it cannot cross. Counted here:
			// the server never sees a datagram refused on this leg.
			r.drops.NoteOversize()
			continue
		}
		r.drops.NoteSendError(r.send.SendDatagram(b))
	}
}

// startUDPRemoteForward binds the runner-side listener for a udp -R and starts
// carrying what arrives on it.
//
// Unlike tcp there is no accept and so no RemoteForwardConn notification: a
// flow is announced by its first datagram arriving with an id the client has
// not seen, which is the same rule the client's own -L side already applies in
// the other direction.
func (s *Session) startUDPRemoteForward(ctx context.Context, req *protocol.RunnerOpenPortForwardRequest) {
	log := s.logger()
	sockets, refusal := s.forwardSocketsFor(hex.EncodeToString(req.TaskId.Id[:]), string(req.AgentProfile), req.Host())
	if refusal != "" {
		log.Error("udp remote forward: refused", "task_id", hex.EncodeToString(req.TaskId.Id[:]), "why", refusal)
		s.sendSetupResult(req.ForwardId, false, refusal)
		return
	}
	if s.Sender == nil {
		log.Error("udp remote forward: no sender wired")
		s.sendSetupResult(req.ForwardId, false, "no sender wired")
		return
	}
	bindAddr := string(req.BindAddr)
	if bindAddr == "" {
		bindAddr = "127.0.0.1"
	}
	addr := targetAddr(bindAddr, req.BindPort)
	rem := &udpRemoteForward{forwardID: req.ForwardId, send: s.Sender,
		byAddr: map[string]uint32{}, byID: map[uint32]*udpRemotePeer{}}
	lctx, cancel := context.WithTimeout(ctx, forwardSetupTimeout)
	defer cancel()
	var err error
	if rem.conn, err = sockets.ListenUDP(lctx, addr, rem.drops.NoteQueue); err != nil {
		log.Info("udp remote forward: listen failed", "addr", addr, "err", err)
		s.sendSetupResult(req.ForwardId, false, err.Error())
		return
	}
	if !s.udpForwardRegistry().addRemote(rem) {
		// The connection ended while the socket was being bound. Nothing would
		// ever close a socket registered on this session now.
		_ = rem.conn.Close()
		s.sendSetupResult(req.ForwardId, false, "connection ended during setup")
		return
	}
	s.sendSetupResult(req.ForwardId, true, "")
	log.Info("udp remote forward: listening", "fwd", req.ForwardId, "addr", rem.conn.LocalAddr().String())
	go func() {
		err := rem.readLoop()
		if s.udpForwardRegistry().close(req.ForwardId) {
			// Not closed by the server: the socket failed, or the helper holding
			// it ended.
			log.Info("udp remote forward: ended", "fwd", req.ForwardId, "err", err)
			s.sendForwardEnded(req.ForwardId, err.Error())
		}
	}()
}
