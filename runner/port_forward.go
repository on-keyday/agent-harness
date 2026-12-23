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

// bidiStreamCreator makes a bidi stream toward the server. Satisfied by
// trsf.Transport (= pc.Transport()); the remote port-forward path creates one
// stream per accepted connection.
type bidiStreamCreator interface {
	CreateBidirectionalStream() trsf.BidirectionalStream
}

// remoteForwardListeners tracks remote port-forward TCP listeners by forwardId.
type remoteForwardListeners struct {
	mu sync.Mutex
	m  map[uint64]net.Listener
	// closed is set by closeAll: the connection holding these listeners has
	// ended, and a listener registered after that would be owned by nothing.
	closed bool
}

// add registers ln, and reports false when the registry was already released
// -- the caller then owns ln and must close it.
func (r *remoteForwardListeners) add(id uint64, ln net.Listener) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	if r.m == nil {
		r.m = map[uint64]net.Listener{}
	}
	r.m[id] = ln
	return true
}

// close reports whether id was held.
func (r *remoteForwardListeners) close(id uint64) bool {
	r.mu.Lock()
	ln := r.m[id]
	delete(r.m, id)
	r.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	return ln != nil
}

// closeAll shuts down every tracked listener. Called on connection teardown:
// each server reconnect builds a fresh Session, so without this the previous
// Session's bound listener ports leak (the forwards are dead anyway — their
// control streams lived on the now-closing connection).
func (r *remoteForwardListeners) closeAll() {
	r.mu.Lock()
	lns := r.m
	r.m = nil
	r.closed = true
	r.mu.Unlock()
	for _, ln := range lns {
		_ = ln.Close()
	}
}

// rforwardListeners returns the session's listener registry, created once.
// Asked concurrently from the open path, the close dispatch (for every
// ClosePortForward, whatever its protocol) and RunHandle.Close, so the
// creation is guarded rather than a bare nil check.
func (s *Session) rforwardListeners() *remoteForwardListeners {
	s.rforwardsOnce.Do(func() { s.rforwards = &remoteForwardListeners{} })
	return s.rforwards
}

// handleOpenPortForward waits for the relayed stream, dials the requested
// TCP target from the forward's place (forwardSocketsFor), and splices the two.
// On dial failure it
// closes the stream (the server splice propagates EOF to the client, which
// closes the accepted local connection — connection-refused semantics).
func (s *Session) handleOpenPortForward(ctx context.Context, req *protocol.RunnerOpenPortForwardRequest) {
	if req.Direction == protocol.PortForwardDirection_Link {
		s.startIPLink(ctx, req)
		return
	}
	if req.Direction == protocol.PortForwardDirection_Remote {
		if req.Protocol == protocol.ForwardProtocol_Udp {
			s.startUDPRemoteForward(ctx, req)
			return
		}
		s.startRemoteForward(ctx, req)
		return
	}
	if req.Protocol == protocol.ForwardProtocol_Udp {
		s.registerUDPForward(req)
		return
	}
	log := s.logger()
	stream := peer.WaitForBidirectionalStream(ctx, s.Streams, trsf.StreamID(req.StreamId))
	if stream == nil {
		log.Error("port_forward: stream not visible", "stream_id", req.StreamId)
		return
	}
	sockets, refusal := s.forwardSocketsFor(hex.EncodeToString(req.TaskId.Id[:]), string(req.AgentProfile), req.Host())
	if refusal != "" {
		log.Error("port_forward: refused", "task_id", hex.EncodeToString(req.TaskId.Id[:]), "why", refusal)
		_ = stream.CloseBoth()
		return
	}
	addr := net.JoinHostPort(string(req.RemoteHost), strconv.Itoa(int(req.RemotePort)))
	conn, err := sockets.DialTCP(ctx, addr)
	if err != nil {
		log.Info("port_forward: dial failed", "addr", addr, "err", err)
		_ = stream.CloseBoth()
		return
	}
	spliceConnStream(conn, stream)
}

// startRemoteForward (ssh -R) opens a listener for a remote-forward
// registration. Each accepted connection becomes a new stream to the server,
// announced via RunnerMessage{RemoteForwardConn}; the server then drives the
// client to dial the real target.
func (s *Session) startRemoteForward(ctx context.Context, req *protocol.RunnerOpenPortForwardRequest) {
	log := s.logger()
	sockets, refusal := s.forwardSocketsFor(hex.EncodeToString(req.TaskId.Id[:]), string(req.AgentProfile), req.Host())
	if refusal != "" {
		log.Error("remote_forward: refused", "task_id", hex.EncodeToString(req.TaskId.Id[:]), "why", refusal)
		s.sendSetupResult(req.ForwardId, false, refusal)
		return
	}
	if s.creator == nil {
		log.Error("remote_forward: no stream creator wired")
		s.sendSetupResult(req.ForwardId, false, "no stream creator wired")
		return
	}
	ln, err := listenRemoteForward(ctx, sockets, string(req.BindAddr), int(req.BindPort))
	if err != nil {
		log.Info("remote_forward: listen failed", "addr", net.JoinHostPort(string(req.BindAddr), strconv.Itoa(int(req.BindPort))), "err", err)
		s.sendSetupResult(req.ForwardId, false, err.Error())
		return
	}
	if !s.rforwardListeners().add(req.ForwardId, ln) {
		// The connection ended while the listener was being opened. Nothing
		// would ever close a listener registered on this session now.
		_ = ln.Close()
		s.sendSetupResult(req.ForwardId, false, "connection ended during setup")
		return
	}
	s.sendSetupResult(req.ForwardId, true, "")
	log.Info("remote_forward: listening", "forward_id", req.ForwardId, "addr", ln.Addr().String())
	go func() {
		err := s.acceptRemoteForward(req.ForwardId, ln)
		if s.rforwardListeners().close(req.ForwardId) {
			// Not closed by the server: the listener failed, or the helper
			// holding it ended.
			log.Info("remote_forward: ended", "forward_id", req.ForwardId, "err", err)
			s.sendForwardEnded(req.ForwardId, err.Error())
		}
	}()
}

// sendSetupResult tells the server whether this runner's setup for a forward
// worked -- an -R listener bound, a link's tun came up -- so the server can
// answer the client instead of silently succeeding. detail is why, when it
// did not; the operator usually cannot read this runner's log.
func (s *Session) sendSetupResult(forwardID uint64, ok bool, detail string) {
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_ForwardSetupResult}
	br := protocol.ForwardSetupResult{ForwardId: forwardID}
	br.SetOk(ok)
	br.SetDetail([]byte(detail))
	m.SetForwardSetupResult(br)
	_ = s.Sender.Send(m.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)}))
}

// listenRemoteForward binds a -R's TCP listener where sockets opens them.
func listenRemoteForward(ctx context.Context, sockets forwardSockets, bindAddr string, bindPort int) (net.Listener, error) {
	ctx, cancel := context.WithTimeout(ctx, forwardSetupTimeout)
	defer cancel()
	if bindAddr == "" {
		bindAddr = "127.0.0.1"
	}
	return sockets.ListenTCP(ctx, net.JoinHostPort(bindAddr, strconv.Itoa(bindPort)))
}

// forwardSetupTimeout bounds opening a -R's socket: past the server's own wait
// (remoteForwardBindTimeout, 5 s) nobody is left to own it.
const forwardSetupTimeout = 4800 * time.Millisecond

// acceptRemoteForward routes each connection through onRemoteForwardConn until
// ln fails or is closed, and returns why.
func (s *Session) acceptRemoteForward(forwardID uint64, ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.onRemoteForwardConn(forwardID, conn)
	}
}

// onRemoteForwardConn creates a stream for one accepted connection, tells the
// server about it, and splices the connection to the stream.
func (s *Session) onRemoteForwardConn(forwardID uint64, conn net.Conn) {
	stream := s.creator.CreateBidirectionalStream()
	if stream == nil {
		_ = conn.Close()
		return
	}
	msg := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_RemoteForwardConn}
	msg.SetRemoteForwardConn(protocol.RemoteForwardConn{ForwardId: forwardID, StreamId: uint64(stream.ID())})
	if err := s.Sender.Send(msg.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)})); err != nil {
		_ = stream.CloseBoth()
		_ = conn.Close()
		return
	}
	spliceConnStream(conn, stream)
}

// spliceConnStream pumps bytes between a net.Conn and a trsf bidi stream
// until either direction closes or errors, then tears down both. Mirrors
// cli.spliceConnStream (kept per-package; the file-transfer handlers follow
// the same no-cross-package-sharing convention).
func spliceConnStream(conn net.Conn, st trsf.BidirectionalStream) {
	var once sync.Once
	teardown := func() {
		once.Do(func() {
			_ = conn.Close()
			_ = st.CloseBoth()
		})
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // conn -> stream
		defer wg.Done()
		defer teardown()
		buf := make([]byte, 64*1024)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				// AppendData stores the slice by reference and copies it
				// asynchronously (trsf/send_stream.go: "data must be copied
				// before calling AppendData"). buf is reused next iteration.
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				if werr := st.AppendData(false, chunk); werr != nil {
					return
				}
			}
			if err != nil {
				_ = st.AppendData(true)
				return
			}
		}
	}()
	go func() { // stream -> conn
		defer wg.Done()
		defer teardown()
		for {
			data, eof, err := st.ReadDirect(64 * 1024)
			if err != nil {
				return
			}
			if len(data) > 0 {
				if _, werr := conn.Write(data); werr != nil {
					return
				}
			}
			if eof {
				return
			}
		}
	}()
	wg.Wait()
}

// registerUDPForward records a standing instruction: datagrams naming this
// forward_id are to be sent to remote_host:remote_port, one socket per flow.
//
// Nothing is dialled here. A udp forward has no per-connection open — a flow
// begins when its first datagram arrives — so registration only has to make the
// target findable by the time one does.
func (s *Session) registerUDPForward(req *protocol.RunnerOpenPortForwardRequest) {
	log := s.logger()
	sockets, refusal := s.forwardSocketsFor(hex.EncodeToString(req.TaskId.Id[:]), string(req.AgentProfile), req.Host())
	if refusal != "" {
		log.Error("udp forward: refused", "task_id", hex.EncodeToString(req.TaskId.Id[:]), "why", refusal)
		return
	}
	if s.Sender == nil {
		log.Error("udp forward: no sender wired; replies would have nowhere to go")
		return
	}
	target := targetAddr(string(req.RemoteHost), req.RemotePort)
	if s.udpForwardRegistry().add(req.ForwardId, target, sockets, s.Sender) == nil {
		log.Info("udp forward: not registered, the connection has ended", "fwd", req.ForwardId)
		return
	}
	log.Info("udp forward: registered", "fwd", req.ForwardId, "target", target)
}
