package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// ForwardSpec is one parsed -L forward: listen on BindAddr:LocalPort, and
// for each accepted connection have the runner dial RemoteHost:RemotePort.
type ForwardSpec struct {
	BindAddr   string
	LocalPort  int
	RemoteHost string
	RemotePort int
	// Protocol is what this forward carries, from a trailing /tcp or /udp on
	// the spec. It decides the local listener's network and what the runner
	// dials, and it changes what the listing's conns_* counters mean: a udp
	// row counts FLOWS, which are created by a datagram arriving rather than
	// by an accept.
	Protocol protocol.ForwardProtocol
	// Host puts the runner's end on the runner's host (forward_local_host)
	// instead of where the task's agent runs (forward_local). The two differ
	// on a sandboxed task. Not part of the spec's grammar: --host beside it.
	Host bool
	// Route is how the bytes travel (--route); the zero value is splice.
	Route protocol.DataPlaneRoute
}

// ParseForwardSpec parses "port" or "[bind:]localport:remotehost:remoteport".
// bind defaults to 127.0.0.1 (do not expose the local port externally).
// IPv6 literal hosts are not supported (dogfood scope).
//
// The one-element form expands to "port:127.0.0.1:port" — same port both ends,
// target on the runner's loopback, which is what the three-element form is
// almost always spelling out by hand. The remote host is the literal address
// rather than "localhost" so the expansion names what the runner will actually
// dial: a name there is resolved on the runner, not on the host of whoever
// reads the `forward ls` row. Two elements stays an error on purpose — that
// shape is a `-W host:port` target, and reading it here as a port pair would
// make one string mean two different things depending on which flag carried it.
func ParseForwardSpec(s string) (ForwardSpec, error) {
	// Peeled before the colon split, so the bare-port form's expansion sees a
	// port and not "port/udp".
	s, proto, perr := splitForwardProtocol(s)
	if perr != nil {
		return ForwardSpec{}, perr
	}
	parts := strings.Split(s, ":")
	var bind, rhost, lportS, rportS string
	switch len(parts) {
	case 1:
		// Both ports come from one field, so the range check below runs twice
		// over the same string and reports it as the LOCAL port — the half the
		// operator typed.
		bind, rhost = "127.0.0.1", "127.0.0.1"
		lportS, rportS = parts[0], parts[0]
	case 3:
		bind = "127.0.0.1"
		lportS, rhost, rportS = parts[0], parts[1], parts[2]
	case 4:
		bind, lportS, rhost, rportS = parts[0], parts[1], parts[2], parts[3]
	default:
		return ForwardSpec{}, fmt.Errorf("forward: bad spec %q (want port, or [bind:]localport:remotehost:remoteport)", s)
	}
	lport, err := strconv.Atoi(lportS)
	if err != nil || lport <= 0 || lport > 65535 {
		return ForwardSpec{}, fmt.Errorf("forward: bad local port in %q", s)
	}
	rport, err := strconv.Atoi(rportS)
	if err != nil || rport <= 0 || rport > 65535 {
		return ForwardSpec{}, fmt.Errorf("forward: bad remote port in %q", s)
	}
	if rhost == "" {
		return ForwardSpec{}, fmt.Errorf("forward: empty remote host in %q", s)
	}
	return ForwardSpec{BindAddr: bind, LocalPort: lport, RemoteHost: rhost, RemotePort: rport, Protocol: proto}, nil
}

// ParseStdioForwardSpec parses "host:port" for -W: the runner dials host:port
// and this process's stdin/stdout is the other end. IPv6 literal hosts are
// unsupported, matching ParseForwardSpec / ParseRemoteForwardSpec.
func ParseStdioForwardSpec(s string) (string, int, error) {
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return "", 0, fmt.Errorf("forward: bad -W spec %q (want host:port)", s)
	}
	host := parts[0]
	if host == "" {
		return "", 0, fmt.Errorf("forward: empty host in %q", s)
	}
	port, err := strconv.Atoi(parts[1])
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, fmt.Errorf("forward: bad port in %q", s)
	}
	return host, port, nil
}

// OpenPortForward asks the server to wire a relayed stream to the runner
// for taskIDHex, which will dial remoteHost:remotePort. Returns the bidi
// stream the caller splices its accepted TCP connection against. Mirrors
// (*Client).OpenFileTransfer. This is a method on the long-lived *Client,
// so the TUI calls it directly on a.client (no fresh dial).
//
// forwardID names the registration these bytes belong to, so the server can
// count them against a row and a tap can name them. Every caller has one by
// the time it opens: RunForward registers at listener-bind time, OpenRawForward
// registers first, and PreviewPinFetch rides the pin's. The server refuses an
// id that names nothing, 0 included — there is no unattributed forward.
//
// host is the registration's own place, restated: it picks the capability bit
// this open needs, and the server refuses one that differs from the row's.
func (c *Client) OpenPortForward(ctx context.Context, taskIDHex, remoteHost string, remotePort int, host bool, forwardID uint64) (trsf.BidirectionalStream, error) {
	tid, err := parseTaskIDHex(taskIDHex)
	if err != nil {
		return nil, fmt.Errorf("forward: parse task id: %w", err)
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenPortForward}}
	body := protocol.OpenPortForwardRequest{
		TaskId:     tid,
		RemotePort: uint16(remotePort),
		ForwardId:  forwardID,
	}
	body.SetRemoteHost([]byte(remoteHost))
	body.SetHost(host)
	req.SetOpenPortForward(body)

	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.Kind != protocol.TaskControlKind_OpenPortForward {
		return nil, fmt.Errorf("forward: unexpected response kind %v", resp.Kind)
	}
	r := resp.OpenPortForward()
	if r == nil {
		return nil, errors.New("forward: response variant missing")
	}
	if err := openResponseError(r); err != nil {
		return nil, err
	}
	st := peer.WaitForBidirectionalStream(ctx, c.Transport(), trsf.StreamID(r.StreamId))
	if st == nil {
		return nil, fmt.Errorf("forward: stream %d not visible", r.StreamId)
	}
	return st, nil
}

// spliceConnStream pumps bytes between a net.Conn and a trsf bidi stream
// until either direction closes or errors, then tears down both. Same
// either-side-wins teardown as server.spliceBidiCounted (correct for TCP, where a
// half-closed/RST peer must not leave the reverse relay blocked forever).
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
				// asynchronously (see trsf/send_stream.go: "data must be
				// copied before calling AppendData"). buf is reused next
				// iteration, so hand AppendData its own copy.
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

// RunForward listens for each spec, registers it with the server (so a
// different client can list and kill it), and bridges accepted connections to
// the runner via OpenPortForward. Blocks until every spec's forward has
// stopped (killed remotely, or ctx cancelled), then closes all listeners.
// Per-connection errors are logged and isolated; the listener and sibling
// connections are unaffected.
//
// onRegistered, when non-nil, is called synchronously right after each spec's
// RegisterPortForward succeeds, with the server-assigned forward id. Callers
// that need to name their own forward later — e.g. the TUI's tasks-pane P/B
// stop keys, which must route through KillPortForwardWith like every other
// stop path — have no other way to learn the id: RunForward blocks for the
// whole lifetime of the forward(s) and only reports it via this callback, not
// a return value.
func RunForward(ctx context.Context, c *Client, taskIDHex string, specs []ForwardSpec, logf func(string), onRegistered func(sp ForwardSpec, id uint64)) error {
	if logf == nil {
		logf = func(s string) { slog.Info(s) }
	}
	var lns []net.Listener
	closeAll := func() {
		for _, l := range lns {
			_ = l.Close()
		}
	}
	// One context for the whole call, cancelled on every exit path including the
	// error returns below. Without this, a mid-loop failure would abandon the
	// specs already started: their listeners close but their control-stream
	// readers stay parked and their server-side registrations stay live until the
	// peer connection eventually errors out — a forward the list shows that is
	// not actually running. Control-stream EOF is what deregisters a forward
	// server-side, so every exit path must actually close the streams.
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	var wg sync.WaitGroup
	// abort cancels every started spec, waits for its goroutines, and closes the
	// listeners. Use it on every error return, never a bare closeAll().
	abort := func() {
		runCancel()
		wg.Wait()
		closeAll()
	}
	for _, sp := range specs {
		if sp.Protocol == protocol.ForwardProtocol_Udp {
			if err := runOneUDPForward(runCtx, c, taskIDHex, sp, logf, onRegistered, &wg, abort); err != nil {
				return err
			}
			continue
		}
		ln, err := net.Listen("tcp", net.JoinHostPort(sp.BindAddr, strconv.Itoa(sp.LocalPort)))
		if err != nil {
			abort()
			return fmt.Errorf("forward: listen %s:%d: %w", sp.BindAddr, sp.LocalPort, err)
		}
		lns = append(lns, ln)
		// Register the port the kernel actually gave us (sp.LocalPort may be 0).
		bound := ln.Addr().(*net.TCPAddr).Port
		reg, rerr := c.RegisterPortForward(ctx, taskIDHex, protocol.PortForwardDirection_Local,
			sp.BindAddr, bound, sp.RemoteHost, sp.RemotePort, protocol.ClientEndpointKind_OsSocket,
			sp.Protocol, sp.Route, sp.Host)
		if rerr != nil {
			// A forward the server does not know about cannot be listed or
			// killed, which is the whole point of registering — fail loudly.
			abort()
			return fmt.Errorf("forward: register %s:%d: %w", sp.BindAddr, bound, rerr)
		}
		if onRegistered != nil {
			onRegistered(sp, reg.id)
		}
		fwdCtx, cancel := reg.hold(runCtx, logf)
		logf(fmt.Sprintf("forwarding %s:%d -> %s:%d (task %s, fwd %d, place=%s, route=%s)",
			sp.BindAddr, bound, sp.RemoteHost, sp.RemotePort, taskIDHex[:min(12, len(taskIDHex))], reg.id, forwardPlaceWord(sp.Host), sp.Route))
		go acceptLoop(fwdCtx, c, taskIDHex, sp, reg, ln, logf)
		wg.Add(1)
		go func(ctrl trsf.BidirectionalStream) {
			defer wg.Done()
			defer cancel()
			serveForwardControl(fwdCtx, ctrl, logf, nil)
		}(reg.ctrl)
	}
	wg.Wait()
	closeAll()
	return nil
}

// serveForwardControl reads a registration's control stream until the forward
// ends: a Closed record (someone ran `forward kill`) or EOF (server gone).
// onEnd, when non-nil, runs exactly once on the way out — the raw endpoint uses
// it to close the data stream it owns. Callers whose teardown is driven by
// something else (RunForward's listener) pass nil. Returning cancels the
// forward's context, which closes the listener and every connection spliced
// through it. Closes ctrl itself (matching ServeRemoteForwardControl) — a Local
// registration is reaped server-side only on control-stream EOF, so a caller
// that forgot to close it would leave a permanent ghost registration.
//
// Deliberately not a method: it needs no Client state, and RawConn has none to
// give it.
//
// Returns the closed record when one ended the forward, nil otherwise -- so a
// caller that exits non-zero on a server-side end (an ip link) can tell it
// from a stop it asked for.
func serveForwardControl(ctx context.Context, ctrl trsf.BidirectionalStream, logf func(string), onEnd func()) *protocol.PortForwardClosed {
	defer ctrl.CloseBoth()
	if onEnd != nil {
		defer onEnd()
	}
	var buf []byte
	for {
		data, eof, err := ctrl.ReadDirectContext(ctx, 64*1024)
		if len(data) > 0 {
			buf = append(buf, data...)
			var evs []protocol.PortForwardEvent
			evs, buf = parsePortForwardEvents(buf)
			for _, ev := range evs {
				if ev.Kind == protocol.PortForwardEventKind_Closed {
					logf(closedReasonLine(ev.Closed()))
					return ev.Closed()
				}
			}
		}
		if eof || err != nil {
			if ctx.Err() == nil {
				logf("forward stopped: server connection lost")
			}
			return nil
		}
	}
}

// reg is the registration every accepted connection's data stream names,
// so its bytes are counted against the row `forward ls` shows. It is available
// here because RunForward registers when the listener binds, before any accept.
func acceptLoop(ctx context.Context, c *Client, taskIDHex string, sp ForwardSpec, reg *RegisteredForward, ln net.Listener, logf func(string)) {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return // listener closed (ctx done) or fatal accept error
		}
		go func() {
			st, err := reg.openConn(ctx, c, taskIDHex, sp.RemoteHost, sp.RemotePort, sp.Host)
			if err != nil {
				logf("forward: " + err.Error())
				_ = conn.Close()
				return
			}
			// A killed forward drops its established connections too. The CLI
			// exits straight after RunForward returns and would drop them
			// anyway; doing it here makes TUI/WebUI-started forwards behave
			// the same instead of leaking a live splice.
			stop := make(chan struct{})
			defer close(stop)
			go func() {
				select {
				case <-ctx.Done():
					_ = conn.Close()
					_ = st.CloseBoth()
				case <-stop:
				}
			}()
			spliceConnStream(conn, st)
		}()
	}
}

// RemoteForwardSpec is one parsed -R forward: the runner listens on
// BindAddr:RunnerPort, and for each accepted connection the client dials
// DialHost:DialPort.
type RemoteForwardSpec struct {
	BindAddr   string
	RunnerPort int
	DialHost   string
	DialPort   int
	// DialNetwork selects how the client dials the local target: "tcp"
	// (default; DialHost:DialPort), "udp" (set from Protocol), or "unix"
	// (DialHost is the socket path, DialPort ignored). Used by X11 forwarding
	// to reach a UNIX X server.
	//
	// A DIFFERENT axis from Protocol: this is the socket the client opens for
	// its own target, that is what crosses the tunnel. They agree for tcp and
	// udp and diverge only for unix, which is stream-oriented and so still a
	// tcp forward on the wire.
	DialNetwork string
	// Protocol is what this forward carries, from a trailing /tcp or /udp on
	// the spec. It decides what the RUNNER listens on.
	Protocol protocol.ForwardProtocol
	// Host puts the listener on the runner's host (forward_remote_host)
	// instead of where the task's agent runs (forward_remote).
	Host bool
	// Route is how the bytes travel; the zero value is splice.
	Route protocol.DataPlaneRoute
}

// ParseRemoteForwardSpec parses "port" or "[bind:]runnerport:dialhost:dialport".
// bind defaults to 127.0.0.1 (on the runner). IPv6 literal hosts unsupported.
//
// The one-element form mirrors ParseForwardSpec's: "port:127.0.0.1:port", so an
// operator who learned `-L 3000` does not have to learn a second rule for
// `-R 3000`. Here the dial side is the CLIENT's loopback and the listen side is
// the runner's, which is the direction this flag already means.
func ParseRemoteForwardSpec(s string) (RemoteForwardSpec, error) {
	s, proto, perr := splitForwardProtocol(s)
	if perr != nil {
		return RemoteForwardSpec{}, perr
	}
	parts := strings.Split(s, ":")
	var bind, dhost, rportS, dportS string
	switch len(parts) {
	case 1:
		bind, dhost = "127.0.0.1", "127.0.0.1"
		rportS, dportS = parts[0], parts[0]
	case 3:
		bind, rportS, dhost, dportS = "127.0.0.1", parts[0], parts[1], parts[2]
	case 4:
		bind, rportS, dhost, dportS = parts[0], parts[1], parts[2], parts[3]
	default:
		return RemoteForwardSpec{}, fmt.Errorf("forward: bad -R spec %q (want port, or [bind:]runnerport:dialhost:dialport)", s)
	}
	rport, err := strconv.Atoi(rportS)
	if err != nil || rport <= 0 || rport > 65535 {
		return RemoteForwardSpec{}, fmt.Errorf("forward: bad runner port in %q", s)
	}
	dport, err := strconv.Atoi(dportS)
	if err != nil || dport <= 0 || dport > 65535 {
		return RemoteForwardSpec{}, fmt.Errorf("forward: bad dial port in %q", s)
	}
	if dhost == "" {
		return RemoteForwardSpec{}, fmt.Errorf("forward: empty dial host in %q", s)
	}
	// DialNetwork follows the protocol. A caller that wants a unix socket
	// (X11) overrides it afterwards, which is why it is derived here rather
	// than hard-coded: a udp forward whose client dialled tcp would reach
	// nothing, silently.
	return RemoteForwardSpec{BindAddr: bind, RunnerPort: rport, DialHost: dhost, DialPort: dport,
		DialNetwork: forwardDialNetwork(proto), Protocol: proto}, nil
}

// parsePortForwardEvents consumes as many whole PortForwardEvent records from buf
// as possible, returning them and the unconsumed remainder. Records are no longer
// a fixed size (the tag selects the payload), so the decoder itself reports where
// each record ends.
func parsePortForwardEvents(buf []byte) (evs []protocol.PortForwardEvent, rest []byte) {
	for len(buf) > 0 {
		var ev protocol.PortForwardEvent
		r, err := ev.Decode(buf)
		if err != nil {
			break // partial record: keep it for the next read
		}
		evs = append(evs, ev)
		buf = r
	}
	return evs, buf
}

// RegisterPortForward registers one forward with the server and returns the
// server-created control stream plus the assigned forward id. The caller has
// already bound its listener (local) or is asking the runner to bind (remote).
// host puts the runner's end on the runner's host instead of where the task's
// agent runs; every caller states it, because it picks the capability bit.
func (c *Client) RegisterPortForward(ctx context.Context, taskIDHex string, dir protocol.PortForwardDirection,
	bindAddr string, bindPort int, targetHost string, targetPort int,
	endpoint protocol.ClientEndpointKind, proto protocol.ForwardProtocol,
	route protocol.DataPlaneRoute, host bool) (*RegisteredForward, error) {
	tid, err := parseTaskIDHex(taskIDHex)
	if err != nil {
		return nil, fmt.Errorf("forward: parse task id: %w", err)
	}
	body := protocol.RegisterPortForwardRequest{TaskId: tid, Direction: dir,
		BindPort: uint16(bindPort), TargetPort: uint16(targetPort), ClientEndpoint: endpoint,
		Protocol: proto, Route: route}
	body.SetBindAddr([]byte(bindAddr))
	body.SetTargetHost([]byte(targetHost))
	body.SetHost(host)
	return c.registerForward(ctx, body)
}

// errOutsideCondition is outside_condition on any forward request: the bit
// reaches the task, but its host and port grant condition (grant conditions
// C14) does not admit this host and port.
var errOutsideCondition = errors.New("forward: the host and port are outside the grant condition on your forward bit — -L: the host as you wrote it (a name is not resolved) and the port; -R: the listening address (127.0.0.1 when none is given) and the port (whoami: conditions=)")

// openResponseError maps a refused per-connection open to the error a caller
// prints; nil for Ok.
func openResponseError(r *protocol.OpenPortForwardResponse) error {
	switch r.Status {
	case protocol.OpenPortForwardStatus_Ok:
		return nil
	case protocol.OpenPortForwardStatus_NoSuchTask:
		return errors.New("forward: no such task (id unknown or task not running)")
	case protocol.OpenPortForwardStatus_RunnerOffline:
		return errors.New("forward: runner offline")
	case protocol.OpenPortForwardStatus_NoSuchForward:
		return errors.New("forward: registration is gone (killed, or its task ended)")
	case protocol.OpenPortForwardStatus_OutsideCondition:
		return errOutsideCondition
	case protocol.OpenPortForwardStatus_RouteUnavailable:
		return errors.New("forward: " + routeRefusedText(r.Routes))
	}
	return fmt.Errorf("forward: server error (status=%d)", r.Status)
}

// registerResponseError maps a refused registration to the error a caller
// prints, with the server's detail -- usually the runner's own reason -- after
// the status. nil for Ok.
func registerResponseError(r *protocol.RegisterPortForwardResponse) error {
	withDetail := func(s string) error {
		if len(r.Detail) > 0 {
			return errors.New(s + ": " + string(r.Detail))
		}
		return errors.New(s)
	}
	switch r.Status {
	case protocol.OpenPortForwardStatus_Ok:
		return nil
	case protocol.OpenPortForwardStatus_NoSuchTask:
		return errors.New("forward: no such task (id unknown or task not running)")
	case protocol.OpenPortForwardStatus_RunnerOffline:
		return errors.New("forward: runner offline")
	case protocol.OpenPortForwardStatus_BindFailed:
		return withDetail("forward: runner failed to bind the listen port")
	case protocol.OpenPortForwardStatus_PlaceUnavailable:
		return withDetail("forward: the runner cannot connect from where the task's agent runs")
	case protocol.OpenPortForwardStatus_LinkFailed:
		return withDetail("forward: ip link failed")
	case protocol.OpenPortForwardStatus_OutsideCondition:
		return errOutsideCondition
	case protocol.OpenPortForwardStatus_RouteUnavailable:
		return withDetail("forward: " + routeRefusedText(r.Routes))
	}
	if len(r.Detail) > 0 {
		return errors.New("forward: server refused: " + string(r.Detail))
	}
	return fmt.Errorf("forward: server error (status=%d)", r.Status)
}

// registerForward sends one registration and picks up its control stream. The
// one funnel RegisterPortForward and RegisterIPLink share, so the answer is
// read, and a stranded registration cleaned up, the same way for both.
//
// On the forwarded and direct routes it also opens the connection that carries
// the bytes. A failure there ends the registration and is returned: the caller
// named the route so that the server does not read them.
func (c *Client) registerForward(ctx context.Context, body protocol.RegisterPortForwardRequest) (_ *RegisteredForward, outErr error) {
	attempt, err := c.beginDirect(ctx, body.Route, body.TaskId)
	if err != nil {
		return nil, fmt.Errorf("forward: %w", err)
	}
	if attempt != nil {
		body.SetDirectOfferPresent(true)
		body.SetDirectOffer(attempt.offer())
	}
	var forwardID uint64
	defer func() { attempt.finish(outErr, forwardID) }()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RegisterPortForward}}
	req.SetRegisterPortForward(body)

	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	r := resp.RegisterPortForward()
	if resp.Kind != protocol.TaskControlKind_RegisterPortForward || r == nil {
		return nil, fmt.Errorf("forward: unexpected response kind %v", resp.Kind)
	}
	if err := registerResponseError(r); err != nil {
		return nil, err
	}
	ctrl := peer.WaitForBidirectionalStream(ctx, c.Transport(), trsf.StreamID(r.StreamId))
	if ctrl == nil {
		// The server already committed the registration — and, for -R, the
		// runner's listener is already bound — before this pickup failed.
		// harness-cli's process exit would reap it via connection death, but
		// the TUI/WebUI hold a long-lived Client and would otherwise carry a
		// permanent ghost row (and, for -R, an orphan runner listener)
		// forever: the spec's failure-mode table assumes control-stream EOF
		// always deregisters, which only holds if a registration whose
		// control stream was never even picked up doesn't just sit there.
		// Best-effort clean it up. ctx may already be why the wait failed
		// (cancelled), so the kill gets its own short-lived context rather
		// than reusing it.
		killCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if kerr := c.KillPortForwardWith(killCtx, r.ForwardId); kerr != nil {
			slog.Warn("forward: register pickup failed and best-effort cleanup kill also failed",
				"forward_id", r.ForwardId, "err", kerr)
		}
		cancel()
		return nil, fmt.Errorf("forward: control stream %d not visible", r.StreamId)
	}
	forwardID = r.ForwardId
	reg := &RegisteredForward{ctrl: ctrl, id: r.ForwardId}
	if body.Route == protocol.DataPlaneRoute_Splice {
		return reg, nil
	}
	target := dataPlaneTarget{GrantID: r.GrantId, TaskID: body.TaskId, SlotID: r.SlotId, MTU: r.Mtu, RunnerCID: r.RunnerCid}
	if !target.use() {
		_ = ctrl.CloseBoth()
		return nil, fmt.Errorf("forward: the server set up no %v connection", body.Route)
	}
	if target, err = attempt.directTarget(ctx, target, &r.Direct); err != nil {
		_ = ctrl.CloseBoth() // deregisters
		return nil, fmt.Errorf("forward: %w", err)
	}
	if reg.plane, err = c.openForwardPlane(ctx, r.ForwardId, target); err != nil {
		// No answer (a deadline) may be a refusal that was lost on the way.
		if errors.Is(err, ErrDataPlaneRevoked) || errors.Is(err, ErrDataPlaneRefused) || errors.Is(err, context.DeadlineExceeded) {
			if why := closedDetail(ctx, ctrl); why != "" {
				err = errors.New("the runner's end did not come up: " + why)
			}
		}
		_ = ctrl.CloseBoth() // deregisters
		return nil, fmt.Errorf("forward: %v route: %w", body.Route, err)
	}
	return reg, nil
}

// OpenRemoteForward registers a remote forward and returns once the runner is
// listening. ServeRemoteForward runs it.
func (c *Client) OpenRemoteForward(ctx context.Context, taskIDHex string, sp RemoteForwardSpec) (*RegisteredForward, error) {
	return c.RegisterPortForward(ctx, taskIDHex, protocol.PortForwardDirection_Remote,
		sp.BindAddr, sp.RunnerPort, sp.DialHost, sp.DialPort, protocol.ClientEndpointKind_OsSocket,
		sp.Protocol, sp.Route, sp.Host)
}

// RunRemoteForward registers each spec and reads its control stream, dialing the
// client-side target per arriving connection. Returns when every spec's forward
// has stopped — each one ends on a Closed event (someone ran `forward kill`) or
// on ctx cancellation. It is therefore NOT safe to assume this only returns at
// caller-cancel time: callers that print to a terminal the foreground has since
// flipped into raw mode, or that push onto a channel nothing is draining, must
// hold for a mid-flight return. See cli/x11.go and tui/interactive.go.
func RunRemoteForward(ctx context.Context, c *Client, taskIDHex string, specs []RemoteForwardSpec, logf func(string)) error {
	if logf == nil {
		logf = func(s string) { slog.Info(s) }
	}
	var wg sync.WaitGroup
	for _, sp := range specs {
		reg, err := c.OpenRemoteForward(ctx, taskIDHex, sp)
		if err != nil {
			return err
		}
		dialTarget := sp.DialHost
		if sp.DialNetwork != "unix" {
			dialTarget = fmt.Sprintf("%s:%d", sp.DialHost, sp.DialPort)
		}
		logf(fmt.Sprintf("remote-forwarding runner:%s:%d -> %s (task %s, fwd %d, place=%s, route=%s)",
			sp.BindAddr, sp.RunnerPort, dialTarget, taskIDHex[:min(12, len(taskIDHex))], reg.id, forwardPlaceWord(sp.Host), sp.Route))
		wg.Add(1)
		go func(sp RemoteForwardSpec, reg *RegisteredForward) {
			defer wg.Done()
			c.ServeRemoteForward(ctx, sp, reg, logf)
		}(sp, reg)
	}
	// Return once every spec's forward has stopped — killed remotely, or ctx
	// cancelled — not solely on ctx.Done(). Blocking on ctx.Done() alone
	// means a -R forward killed while ctx is still live (no Ctrl-C) would
	// never let this function return: the exact orphan-terminal symptom this
	// feature exists to remove.
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		wg.Wait()
	}
	return nil
}

// ServeRemoteForwardControl runs the control-stream loop for an already-opened
// remote forward (see OpenRemoteForward): it dispatches PortForwardEvent records
// off the control stream — dialing the client-side target per arriving
// connection, or stopping on an explicit close — and returns when ctx is
// cancelled, a `closed` event arrives, or the control stream itself EOFs.
// Buffers across ReadDirect boundaries so a coalesced/split record is handled.
// Callers that opened the forward themselves (e.g. the TUI, so it can confirm
// the bind before registering) use this to run the rest.
func (c *Client) ServeRemoteForwardControl(ctx context.Context, sp RemoteForwardSpec, ctrl trsf.BidirectionalStream, logf func(string)) {
	if logf == nil {
		logf = func(s string) { slog.Info(s) }
	}
	// CloseBoth on return is what tears the forward down: closing the control
	// stream makes the server's watcher send ClosePortForward to the runner so it
	// stops listening. Read with ctx so a forward stop (ctx cancel) actually
	// unblocks here — otherwise the goroutine leaks and the runner listener is
	// never released.
	defer ctrl.CloseBoth()
	var buf []byte
	for {
		data, eof, err := ctrl.ReadDirectContext(ctx, 64*1024)
		if len(data) > 0 {
			buf = append(buf, data...)
			var evs []protocol.PortForwardEvent
			evs, buf = parsePortForwardEvents(buf)
			for _, ev := range evs {
				switch ev.Kind {
				case protocol.PortForwardEventKind_ConnNotify:
					go c.dialAndSplice(ctx, sp, trsf.StreamID(ev.ConnNotify().StreamId), logf)
				case protocol.PortForwardEventKind_Closed:
					logf(closedReasonLine(ev.Closed()))
					return
				}
			}
		}
		if eof || err != nil {
			// ReadDirectContext returns ctx.Err() on cancellation, and
			// cancellation IS the ordinary stop path (X11 session end,
			// Ctrl-C, TUI stop). Reporting a lost server there would make
			// the server-died message the one thing printed on every clean
			// exit — destroying the distinction this record type exists for.
			if ctx.Err() == nil {
				logf("remote-forward: server connection lost")
			}
			return
		}
	}
}

// closedReasonLine renders why a forward stopped. Kept distinct from the EOF
// path so an operator can tell a deliberate kill from a dead server.
func closedReasonLine(c *protocol.PortForwardClosed) string {
	switch c.Reason {
	case protocol.PortForwardCloseReason_TaskGone:
		return "forward stopped: task is no longer running"
	case protocol.PortForwardCloseReason_RunnerGone:
		return "forward stopped: the runner's connection ended"
	case protocol.PortForwardCloseReason_EndpointFailed:
		return "forward stopped: the runner's end failed: " + string(c.Detail)
	default:
		return "forward stopped: killed remotely"
	}
}

// dialForwardTarget dials the client-side target described by sp, honoring
// sp.DialNetwork ("unix" → DialHost is a socket path; otherwise TCP).
func dialForwardTarget(sp RemoteForwardSpec) (net.Conn, error) {
	if sp.DialNetwork == "unix" {
		return net.Dial("unix", sp.DialHost)
	}
	return net.Dial("tcp", net.JoinHostPort(sp.DialHost, strconv.Itoa(sp.DialPort)))
}

// dialAndSplice picks up the server-created data stream by id, dials the
// client-side target, and splices. On dial failure it closes the stream so the
// runner-side connection sees EOF (connection-refused semantics).
func (c *Client) dialAndSplice(ctx context.Context, sp RemoteForwardSpec, streamID trsf.StreamID, logf func(string)) {
	st := peer.WaitForBidirectionalStream(ctx, c.Transport(), streamID)
	if st == nil {
		logf(fmt.Sprintf("remote-forward: data stream %d not visible (lookup timeout)", uint64(streamID)))
		return
	}
	spliceRemoteConn(sp, st, logf)
}

// spliceRemoteConn dials the client-side target for one connection the runner
// accepted and splices it with st.
func spliceRemoteConn(sp RemoteForwardSpec, st trsf.BidirectionalStream, logf func(string)) {
	conn, err := dialForwardTarget(sp)
	if err != nil {
		target := sp.DialHost
		if sp.DialNetwork != "unix" {
			target = net.JoinHostPort(sp.DialHost, strconv.Itoa(sp.DialPort))
		}
		logf(fmt.Sprintf("remote-forward: dial %s/%s failed: %v", sp.DialNetwork, target, err))
		_ = st.CloseBoth()
		return
	}
	spliceConnStream(conn, st)
}

// runOneUDPForward binds, registers and starts one udp -L, and is the udp half
// of RunForward's loop.
//
// A separate function rather than a branch inside that loop because almost
// nothing is shared: there is no accept, no per-connection open, and no
// net.Listener to add to the teardown list — the socket's lifetime is the
// forward's, and ctx is what ends it.
func runOneUDPForward(ctx context.Context, c *Client, taskIDHex string, sp ForwardSpec,
	logf func(string), onRegistered func(sp ForwardSpec, id uint64),
	wg *sync.WaitGroup, abort func()) error {
	ln, bound, err := listenUDPForward(sp)
	if err != nil {
		abort()
		return fmt.Errorf("forward: listen udp %s:%d: %w", sp.BindAddr, sp.LocalPort, err)
	}
	reg, rerr := c.RegisterPortForward(ctx, taskIDHex, protocol.PortForwardDirection_Local,
		sp.BindAddr, bound, sp.RemoteHost, sp.RemotePort, protocol.ClientEndpointKind_OsSocket,
		protocol.ForwardProtocol_Udp, sp.Route, sp.Host)
	if rerr != nil {
		_ = ln.Close()
		abort()
		return fmt.Errorf("forward: register udp %s:%d: %w", sp.BindAddr, bound, rerr)
	}
	if onRegistered != nil {
		onRegistered(sp, reg.id)
	}
	fwdCtx, cancel := reg.hold(ctx, logf)
	logf(fmt.Sprintf("forwarding %s:%d -> %s:%d/udp (task %s, fwd %d, place=%s, route=%s)",
		sp.BindAddr, bound, sp.RemoteHost, sp.RemotePort, taskIDHex[:min(12, len(taskIDHex))], reg.id, forwardPlaceWord(sp.Host), sp.Route))
	go runUDPForward(fwdCtx, reg.sender(c), sp, reg.id, ln, logf)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		// Same control stream contract as tcp: its EOF or a Closed record is
		// what ends the forward, and closing it is what deregisters server-side.
		serveForwardControl(fwdCtx, reg.ctrl, logf, func() { _ = ln.Close() })
	}()
	return nil
}

// ServeRemoteForward runs one already-registered -R for its whole lifetime.
//
// It exists so that "serve a remote forward" is ONE function rather than a
// sequence a caller has to remember. ServeRemoteForwardControl alone is only
// the tcp half: a udp -R also needs its dialer registry live, and a caller that
// reached for the control loop directly would register, bind, and carry
// nothing — which is precisely what the TUI did before this existed. The
// obligation belongs in a function, not in each call site's memory.
//
// A forward with a connection of its own (reg.plane) has a third part: the
// runner's streams arrive there, not as conn_notify records.
func (c *Client) ServeRemoteForward(ctx context.Context, sp RemoteForwardSpec, reg *RegisteredForward, logf func(string)) {
	if logf == nil {
		logf = func(s string) { slog.Info(s) }
	}
	ctx, cancel := reg.hold(ctx, logf)
	defer cancel()
	if sp.Protocol != protocol.ForwardProtocol_Udp {
		go reg.serveRemoteConns(ctx, sp, logf)
		c.ServeRemoteForwardControl(ctx, sp, reg.ctrl, logf)
		return
	}
	// The dialer has to be live BEFORE the control stream is read: nothing
	// announces a udp flow in advance, so the first datagram may arrive at any
	// moment after the runner's listener binds. The control stream still governs
	// the LIFETIME — its EOF or a Closed record is what ends the forward, which
	// is why the dialer's context is derived and cancelled here.
	dgCtx, dgCancel := context.WithCancel(ctx)
	defer dgCancel()
	go runUDPRemoteForward(dgCtx, reg.sender(c), sp, reg.id, logf)
	c.ServeRemoteForwardControl(ctx, sp, reg.ctrl, logf)
}
