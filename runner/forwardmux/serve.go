package forwardmux

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/on-keyday/agent-harness/runner/forwardmux/wire"
)

const (
	// dialTimeout bounds a tcp dial made for the runner.
	dialTimeout = 30 * time.Second
	// drainTimeout is how long a connection the runner has closed may take to
	// accept the bytes that came before the close.
	drainTimeout = 30 * time.Second
)

// Serve is the helper's end: it opens sockets here for the runner whose
// requests arrive on in, and returns when in ends, either pipe fails or the
// runner breaks a rule. The caller then exits: goroutines may still be parked on
// the pipes.
func Serve(in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newMux(in, out, helperParity)
	m.open = func(id uint32, t wire.FrameType, payload []byte) error {
		var ep wire.Endpoint
		if err := ep.DecodeExactCopy(payload); err != nil {
			return err
		}
		addr := net.JoinHostPort(string(ep.Host), strconv.Itoa(int(ep.Port)))
		p := &pending{cancel: func() {}}
		switch {
		case ep.Network != wire.Network_Tcp && ep.Network != wire.Network_Udp:
			return errors.New("unknown network")
		case t == wire.FrameType_Dial && ep.Network == wire.Network_Tcp:
			c := newStreamConn(m, Addr{Net: "tcp", Address: addr})
			c.id, p.channel = id, c
			p.start = func(ctx context.Context) { serveDialTCP(ctx, m, c, addr) }
		case t == wire.FrameType_Dial:
			c := newPacketConn(m, Addr{Net: "udp", Address: addr}, false, nil)
			c.id, p.channel = id, c
			p.start = func(context.Context) { serveDialUDP(m, c, addr) }
		case ep.Network == wire.Network_Tcp:
			l := &servedListener{gone: make(chan struct{})}
			p.channel = l
			p.start = func(ctx context.Context) { serveListenTCP(ctx, m, id, l, addr) }
		default:
			c := newPacketConn(m, Addr{}, true, nil)
			c.id, p.channel = id, c
			p.start = func(ctx context.Context) { serveListenUDP(ctx, m, c, addr) }
		}
		var opCtx context.Context
		opCtx, p.cancel = context.WithCancel(ctx)
		if err := m.admit(id, p); err != nil {
			p.cancel()
			return err
		}
		go func() { defer p.cancel(); p.start(opCtx) }()
		return nil
	}
	hello := wire.Hello{Version: Version}
	m.send(0, wire.FrameType_Hello, hello.MustAppend(nil))
	go m.out.run()
	go func() { m.fail(m.readLoop()) }()
	<-m.done
	if m.err == io.EOF {
		return nil
	}
	return m.err
}

// pending is a channel the runner asked for: its frames go to the socket's own
// end, and its closing also cancels a dial still being made.
type pending struct {
	channel
	cancel context.CancelFunc
	start  func(ctx context.Context)
}

func (p *pending) end(err error) {
	p.cancel()
	p.channel.end(err)
}

func (m *mux) refuse(id uint32, err error) {
	var r wire.Result
	detail := err.Error()
	if len(detail) > maxDetail {
		detail = detail[:maxDetail]
	}
	r.SetDetail([]byte(detail))
	// Nothing is sent when the runner closed it meanwhile.
	m.drop(id, func() { m.send(id, wire.FrameType_Result, r.MustAppend(nil)) })
}

// maxDetail keeps a socket error's text inside the one datagram that carries
// it on from the runner.
const maxDetail = 300

func (m *mux) accept(id uint32, bound string) {
	var r wire.Result
	r.SetOk(true)
	r.SetAddr([]byte(bound))
	m.send(id, wire.FrameType_Result, r.MustAppend(nil))
}

func serveDialTCP(ctx context.Context, m *mux, c *StreamConn, addr string) {
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		m.refuse(c.id, err)
		return
	}
	m.accept(c.id, "")
	spliceStream(conn, c)
}

// spliceStream carries one tcp connection until either side closes, then
// closes the other, as the runner's own splice does.
func spliceStream(conn net.Conn, c *StreamConn) {
	go func() { // socket -> runner
		buf := make([]byte, MaxData)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				if _, werr := c.Write(buf[:n]); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		_ = c.Close()
		_ = conn.Close()
	}()
	// runner -> socket. Read gives the bytes that preceded the runner's close
	// before its io.EOF, and once that close is here they get drainTimeout.
	c.whenEnded(func() { _ = conn.SetWriteDeadline(time.Now().Add(drainTimeout)) })
	buf := make([]byte, MaxData)
	for {
		n, err := c.Read(buf)
		if n > 0 {
			if _, werr := conn.Write(buf[:n]); werr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	_ = conn.Close()
	_ = c.Close()
}

func serveDialUDP(m *mux, c *PacketConn, addr string) {
	conn, err := DialUDP(addr)
	if err != nil {
		m.refuse(c.id, err)
		return
	}
	m.accept(c.id, "")
	go func() { // socket -> runner
		buf := make([]byte, MaxData)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				break // refused by the target, or closed below
			}
			if _, err := c.Write(buf[:n]); err != nil && err != ErrQueueFull {
				break
			}
		}
		_ = c.Close()
	}()
	buf := make([]byte, MaxData)
	for {
		n, err := c.Read(buf)
		if err != nil {
			break
		}
		_, _ = conn.Write(buf[:n]) // an error here is the read's to report
	}
	_ = conn.Close()
}

func serveListenUDP(ctx context.Context, m *mux, c *PacketConn, addr string) {
	pc, err := (&net.ListenConfig{}).ListenPacket(ctx, "udp", addr)
	if err != nil {
		m.refuse(c.id, err)
		return
	}
	conn := pc.(*net.UDPConn)
	m.accept(c.id, conn.LocalAddr().String())
	go func() { // socket -> runner
		buf := make([]byte, MaxData)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				break
			}
			if _, err := c.WriteTo(buf[:n], Addr{Net: "udp", Address: from.String()}); err != nil && err != ErrQueueFull {
				break
			}
		}
		_ = c.Close()
	}()
	buf := make([]byte, MaxData)
	for {
		n, to, err := c.ReadFrom(buf)
		if err != nil {
			break
		}
		if peer, perr := parsePeer([]byte(to.String())); perr == nil {
			_, _ = conn.WriteToUDPAddrPort(buf[:n], peer)
		}
	}
	_ = conn.Close()
}

// servedListener is a tcp listener's channel on the helper: the runner sends
// nothing on it but its close.
type servedListener struct{ gone chan struct{} }

func (l *servedListener) deliver(wire.FrameType, []byte) error {
	return errors.New("not a frame the runner sends a listener")
}

func (l *servedListener) end(error) { close(l.gone) }

func serveListenTCP(ctx context.Context, m *mux, id uint32, l *servedListener, addr string) {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		m.refuse(id, err)
		return
	}
	m.accept(id, ln.Addr().String())
	go func() {
		<-l.gone
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			if m.closeChannel(id) { // not the runner's close: it has to hear
				close(l.gone)
			}
			return
		}
		c := newStreamConn(m, Addr{Net: "tcp"})
		if err := m.issue(c, func(v uint32) {
			c.id = v
			a := wire.Accepted{Conn: v}
			m.send(id, wire.FrameType_Accepted, a.MustAppend(nil))
		}); err != nil {
			_ = conn.Close() // at the limit, or the session is over
			continue
		}
		go spliceStream(conn, c)
	}
}
