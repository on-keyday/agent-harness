// Package peer is the shared endpoint-side wrapper that both the cli and the
// runner build on top of. It owns the ECDH + trsf + objproto plumbing on top
// of a caller-supplied objproto.Endpoint, and the receive-loop dispatch,
// leaving each side to layer its own control payload handler (TaskControl
// RPC pending for cli, RunnerRequest dispatch for the runner) on top via
// SetOnControl.
//
// Lifecycle:
//
//	pc, err := peer.Dial(ctx, ep, peerCID, peer.DialConfig{...})  // ECDH+trsf+AutoSend+AutoPing only
//	pc.SetOnControl(handler)                          // optional; before Start
//	pc.Start(ctx)                                     // spawns AutoReceive goroutine
//	defer pc.Close()
//	... use pc.Connection() / pc.Transport() / pc.Pubsub() / pc.JoinAndGetStream(...) ...
//	return pc.Wait(ctx)                               // long-running endpoints only
package peer

import (
	"context"
	"crypto/ecdh"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/pubsub"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// ControlHandler receives every application-kind payload that isn't Pubsub
// (those are routed to the embedded pubsub.Client first). The kind argument
// is the application appwire.AppKind from msg.Data[0]; payload is
// msg.Data[1:].
type ControlHandler func(kind appwire.AppKind, payload []byte)

// DatagramHandler receives every payload that arrived on trsf's datagram
// frame, split the same way ControlHandler's is: kind is the leading
// appwire.AppKind byte, payload is the rest.
//
// A SEPARATE seam from ControlHandler even though the split is identical,
// because what reaches it differs in the properties that matter. A control
// message rides objproto directly: unreliable, unacknowledged, outside
// congestion control. A datagram is acknowledged, and in its controlled mode
// congestion controlled — and it can be dropped by a bounded queue at either
// end. A handler written for one is not automatically right for the other, so
// they do not share a registration.
type DatagramHandler func(kind appwire.AppKind, payload []byte)

// Conn wraps an objproto.Connection together with its trsf.Transport and a
// pubsub.Client correlator. Both cli.Client and the runner embed one of
// these and layer their RPC / dispatch logic on top.
type Conn struct {
	conn  objproto.Connection
	trans trsf.Transport
	// ep is the endpoint this conn was DIALED on, remembered so a caller can
	// open a second connection from the same socket. Nil for an accepted conn:
	// WrapAcceptedConn is handed a Connection the endpoint already produced and
	// has no reason to know which one. Callers that need it dialed.
	ep  objproto.Endpoint
	pub *pubsub.Client
	log *slog.Logger

	onControl  atomic.Pointer[ControlHandler]
	onDatagram atomic.Pointer[DatagramHandler]
	started    atomic.Bool
	done       chan struct{}
	// dgDone closes when the datagram pump exits. Separate from done, which
	// belongs to AutoReceive: the two goroutines end for different reasons (the
	// pump on ctx alone), and folding them would make Wait report the receive
	// loop's lifetime as the pump's.
	dgDone chan struct{}
	// streamCancel ends the ctx trsf.Streams, AutoSend and AutoPing run on.
	// Start calls it when AutoReceive returns; see there.
	streamCancel context.CancelFunc
}

// DialConfig configures a peer.Conn.
type DialConfig struct {
	// Logger; defaults to slog.Default() when nil.
	Logger *slog.Logger
	// PingInterval; defaults to 15s when zero.
	PingInterval time.Duration

	// CreatesServerInitiatedStreams picks which half of the trsf stream-id
	// space this end may create, and therefore which half it will ACCEPT from
	// its peer. Streams are QUIC-shaped (trsf/conn.go:258): an end that creates
	// client-initiated ids accepts server-initiated ones, and two ends on the
	// SAME half can create nothing the other will take.
	//
	// It is named for what it does rather than for who holds it, because the
	// end that sets it is not necessarily a server: on a client-to-runner data
	// plane both ends are peer.Conn, and the CLIENT sets this so the runner's
	// side stays exactly as it is for every other connection it holds.
	//
	// False by default, which is right for every connection whose far end is
	// the harness server -- server/server.go:1002 builds those with isServer
	// true already.
	CreatesServerInitiatedStreams bool

	// MTU overrides the packet size this end would otherwise derive from its
	// own transport. Zero keeps that derivation, which is right whenever both
	// ends are on the same transport.
	//
	// It exists because a forwarded connection can join two DIFFERENT
	// transports, and MTUForTransport's symmetry assumption does not hold
	// there: the WebSocket end would emit 16 KB packets that the UDP leg
	// cannot carry, and forwarding re-emits a packet byte for byte rather than
	// re-fragmenting it. The party that can see both ends -- the server -- picks
	// the smaller and tells each of them.
	MTU int
}

// Dial wires up an objproto Connection (via ECDH on the supplied Endpoint),
// a trsf transport, AutoSend, and AutoPing on top of the given peerCID. The
// caller owns ep — its lifetime is independent of the returned *Conn.
// AutoReceive is NOT started yet; the caller must call SetOnControl
// (optional) and then Start before any inbound message can be processed.
// This split exists so callers whose handler depends on values produced
// by Dial (e.g. the runner's session, which holds the peer.Conn-backed
// Sender) can finish wiring before the receive loop begins.
func Dial(ctx context.Context, ep objproto.Endpoint, peerCID objproto.ConnectionID, cfg DialConfig) (*Conn, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.PingInterval <= 0 {
		// 15s strikes a balance between idle-disconnect detection latency
		// (worst case ≈ PingInterval after a silent WS underlay drop) and
		// wire chatter. Persist mode relies on this for responsive reconnects;
		// see docs/superpowers/specs/2026-05-09-persist-reconnect-design.md §3.1.
		cfg.PingInterval = 15 * time.Second
	}

	conn, err := objproto.DoECDHHandshake(ctx, ep,
		peerCID,
		ecdh.P521(), objproto.AES128GCM)
	if err != nil {
		return nil, fmt.Errorf("ecdh: %w", err)
	}
	c := WrapAcceptedConn(ctx, conn, cfg)
	c.ep = ep
	return c, nil
}

// WrapAcceptedConn wraps an objproto.Connection produced by an Endpoint's
// accept path (GetNewActiveConnectionChannel) into a *peer.Conn ready for
// PSK and application-layer message exchange. Mirrors the post-handshake
// portion of Dial; does not initiate ECDH (the endpoint did that already
// when it produced the conn).
//
// The caller must call (*Conn).Start once any SetOnControl wiring is in
// place, identical to the post-Dial protocol.
// StreamMTU is the trsf packet size used over stream transports (ws/wss),
// where the underlying TCP/WebSocket carries arbitrary-length frames so there
// is no datagram-fragmentation limit. Far above the 1500-byte datagram cap, it
// cuts trsf packet count ~10x (less per-packet ack/cwnd/framing CPU) and — since
// the NewReno initial cwnd is 2*MTU — widens the initial congestion window ~14x,
// the two limiters that pin loopback file transfer to <1% of line rate. Kept
// under the 16-bit wire length fields (<65535) and well within the x/net and
// browser WebSocket message-size limits.
const StreamMTU = 16384

// MTUForTransport returns the (initial, max) trsf MTU for an objproto transport
// scheme. Stream transports (ws/wss/vsock) get StreamMTU; datagram transports (udp)
// keep the path-MTU-safe trsf defaults so real-network datagrams never
// fragment. Both ends of a connection derive it from the same scheme, so the
// choice is always symmetric.
func MTUForTransport(transport string) (initialMTU, maxMTU int) {
	switch transport {
	case "ws", "wss", objproto.TransportVsock:
		return StreamMTU, StreamMTU
	default:
		return trsf.DefaultInitialMTU, trsf.DefaultMaxMTU
	}
}

func WrapAcceptedConn(ctx context.Context, conn objproto.Connection, cfg DialConfig) *Conn {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = 15 * time.Second
	}
	// Derive a stream-lifetime ctx that fires either when caller cancels
	// or when the underlying objproto.Connection signals Done (peer Close,
	// network error, local Close). trsf.Streams only watches the ctx it
	// was constructed with, so without this bridge a connection death
	// would leave blocked recvStream.Read calls hanging forever.
	streamCtx, streamCancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-conn.Done():
		case <-ctx.Done():
		}
		streamCancel()
	}()
	initialMTU, maxMTU := MTUForTransport(conn.ConnectionID().Transport)
	if cfg.MTU > 0 {
		// Also the max, so PLPMTUD cannot probe back above what the other end
		// can carry.
		initialMTU, maxMTU = cfg.MTU, cfg.MTU
	}
	p := trsf.NewStreams(streamCtx, cfg.CreatesServerInitiatedStreams, initialMTU, maxMTU, conn, cfg.Logger)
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

	c := &Conn{
		conn:   conn,
		trans:  p,
		pub:    pubsub.NewClient(),
		log:    cfg.Logger,
		done:   make(chan struct{}),
		dgDone: make(chan struct{}),

		streamCancel: streamCancel,
	}
	go trsf.AutoSend(streamCtx, p, conn, nil)
	go trsf.AutoPing(streamCtx, conn, cfg.PingInterval)
	return c
}

// SetOnControl registers (or replaces) the handler invoked from the receive
// goroutine for every non-Pubsub payload kind. Safe to call before or after
// Start; safe to call concurrently with the receive loop.
func (c *Conn) SetOnControl(h ControlHandler) {
	if h == nil {
		c.onControl.Store(nil)
		return
	}
	c.onControl.Store(&h)
}

// SetOnDatagram registers (or replaces) the handler invoked from the datagram
// pump. Safe before or after Start, and concurrently with it.
func (c *Conn) SetOnDatagram(h DatagramHandler) {
	if h == nil {
		c.onDatagram.Store(nil)
		return
	}
	c.onDatagram.Store(&h)
}

// SendDatagram sends one payload on trsf's datagram frame, subject to
// congestion control. b must already carry its leading appwire.AppKind byte,
// exactly as Connection().SendMessage's payload does — the two send paths are
// spelled the same way so a caller moving between them changes only which one
// it calls.
//
// It never blocks and never retransmits. A closed window, a full queue or an
// oversized payload all come back as an error, and the caller decides what that
// means for its own accounting: for a tunnel the answer is usually to count it
// and carry on, because that is what the path would have done.
func (c *Conn) SendDatagram(b []byte) error { return c.trans.SendDatagram(b) }

// SendDatagramUncontrolled is SendDatagram outside congestion control. Reserved
// for senders whose rate is bounded by construction — a bulk sender here
// starves the congestion-controlled streams sharing this connection, because
// those are the only ones that yield.
func (c *Conn) SendDatagramUncontrolled(b []byte) error {
	return c.trans.SendDatagramUncontrolled(b)
}

// MaxDatagramSize is the largest payload SendDatagram will accept right now,
// INCLUDING the appwire kind byte the caller prepends. It moves with PLPMTUD,
// so callers read it per send rather than caching it.
func (c *Conn) MaxDatagramSize() int { return c.trans.MaxDatagramSize() }

// Start spawns the AutoReceive goroutine. Idempotent — second and later
// calls are no-ops, so callers can defensively call Start without tracking
// state. The goroutine runs until ctx is cancelled or the underlying
// connection closes (peer-sent Close, network error, etc).
func (c *Conn) Start(ctx context.Context) {
	if !c.started.CompareAndSwap(false, true) {
		return
	}
	// The datagram pump stops when AutoReceive does. ReceiveDatagram watches only
	// the ctx it is given, and every caller's ctx outlives the connection (a
	// reconnect loop, an accept loop), so without this each dead connection
	// left its pump behind.
	dgCtx, stopDatagrams := context.WithCancel(ctx)
	// The streams stop with it too. A peer's wire Close ends AutoReceive while
	// the objproto connection stays open until its idle GC, and the stream ctx
	// watched nothing but that connection: every stream read — `exec`'s
	// outcome, `watch`'s topics, a forward's control stream — stayed parked,
	// and AutoPing kept pinging a server that had already dropped the
	// connection. Nothing more can arrive on a stream once AutoReceive is gone
	// anyway: it is what feeds them. A read still returns what was already
	// queued on its stream before it reports the cancel.
	go func() {
		defer close(c.done)
		defer stopDatagrams()
		defer c.streamCancel()
		trsf.AutoReceive(ctx, c.trans, c.conn, c.dispatch)
	}()
	// A SECOND pump, because trsf delivers datagrams on their own queue rather
	// than through AutoReceive's seam — that is what being acknowledged costs:
	// the packet goes to the run loop, and the run loop hands the payload out
	// here. One goroutine cannot drain both without one starving the other.
	go func() {
		defer close(c.dgDone)
		c.pumpDatagrams(dgCtx)
	}()
}

// pumpDatagrams drains received datagrams and dispatches them by kind. It
// returns when ctx ends, which is also what unblocks ReceiveDatagram; Start
// ends that ctx when the connection does.
func (c *Conn) pumpDatagrams(ctx context.Context) {
	for {
		b, err := c.trans.ReceiveDatagram(ctx)
		if err != nil {
			return // ctx ended: Start's caller, or the connection (see Start)
		}
		if len(b) == 0 {
			continue
		}
		if h := c.onDatagram.Load(); h != nil {
			(*h)(appwire.AppKind(b[0]), b[1:])
		}
	}
}

// Done returns a channel that is closed when the AutoReceive goroutine exits
// (peer sent Close, network error, or the connection was GC'd). Callers can
// select on this to detect connection loss without blocking on Wait.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Wait blocks until the AutoReceive goroutine returns OR ctx is cancelled.
// Returns ctx.Err() in the latter case, nil in the former. If Start was
// never called, returns immediately with nil — there is nothing to wait on.
func (c *Conn) Wait(ctx context.Context) error {
	if !c.started.Load() {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return nil
	}
}

// Close sends a wire-level Close to the peer (best-effort; lets the server
// deregister the runner / drop the subscriber immediately instead of
// waiting for the idle GC) and then releases the underlying objproto
// connection. The owning objproto.Endpoint is owned by the caller and is
// NOT torn down here — peer.Dial accepts an externally constructed Endpoint
// and does not assume ownership.
//
// The brief sleep between SendClose and conn.Close gives the endpoint's
// sender goroutine (which reads from objproto's pktQueue and issues the
// actual UDP / WS write) a scheduling window to drain the just-enqueued
// Close packet before the calling process tears down. Without it the
// process can exit between push-to-queue and write-to-socket, in which
// case the Close never leaves the host and the peer falls back to its
// ping-timeout disconnect path (~15s on the default --ping-interval).
func (c *Conn) Close() {
	_ = trsf.SendClose(c.conn)
	time.Sleep(50 * time.Millisecond)
	_ = c.conn.Close()
}

// Connection returns the underlying objproto.Connection. Callers use it for
// raw SendMessage when they want bypass the pubsub.Client / JOIN helpers
// (e.g. issuing a TaskControl request, sending the runner Hello).
func (c *Conn) Connection() objproto.Connection { return c.conn }

// Endpoint returns the endpoint this conn was dialed on, or nil if it was
// accepted rather than dialed. A second connection opened on it leaves the
// same socket, which is what lets a peer that has already seen this one
// recognise where the packets come from.
func (c *Conn) Endpoint() objproto.Endpoint { return c.ep }

// Transport returns the trsf.Transport. Callers use it to look up streams
// by id (GetBidirectionalStream / GetReceiveStream) when an RPC response
// hands back a stream_id.
func (c *Conn) Transport() trsf.Transport { return c.trans }

// Pubsub returns the request_id-correlator for JOIN/LEAVE responses on
// this connection. Outbound JOIN/LEAVE bytes still go through Connection's
// SendMessage; this just bookkeeps the response handler map.
func (c *Conn) Pubsub() *pubsub.Client { return c.pub }

// Logger returns the logger this Conn was constructed with.
func (c *Conn) Logger() *slog.Logger { return c.log }

// dispatch is the AutoReceive callback. It strips the wire kind byte,
// routes Pubsub-kind messages to the embedded pubsub.Client (always —
// this is the one piece of routing peer owns), and forwards the rest to
// the registered ControlHandler. With no handler set, non-Pubsub kinds
// are dropped silently.
func (c *Conn) dispatch(msg *objproto.Message, err error) {
	if err != nil {
		// io.EOF when the peer sent Close; any other err signals network failure.
		return
	}
	if msg == nil || len(msg.Data) == 0 {
		return
	}
	kind := appwire.AppKind(msg.Data[0])
	if kind == appwire.AppKind_Pubsub {
		c.pub.HandleResponse(msg.Data[1:])
		return
	}
	if h := c.onControl.Load(); h != nil {
		(*h)(kind, msg.Data[1:])
	}
}
