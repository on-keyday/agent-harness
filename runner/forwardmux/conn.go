package forwardmux

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/runner/forwardmux/wire"
)

// Addr is a socket address of the helper's place, as text: the runner neither
// resolves nor dials it.
type Addr struct{ Net, Address string }

func (a Addr) Network() string { return a.Net }
func (a Addr) String() string  { return a.Address }

// waiter is a mutex, the condition a reader waits on, and a read deadline.
type waiter struct {
	mu       sync.Mutex
	cond     *sync.Cond
	deadline time.Time
	timer    *time.Timer
}

func (w *waiter) init() { w.cond = sync.NewCond(&w.mu) }

func (w *waiter) SetReadDeadline(t time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deadline = t
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	if !t.IsZero() {
		w.timer = time.AfterFunc(time.Until(t), func() {
			w.mu.Lock()
			w.cond.Broadcast()
			w.mu.Unlock()
		})
	}
	w.cond.Broadcast()
	return nil
}

// expired is called with mu held.
func (w *waiter) expired() bool {
	return !w.deadline.IsZero() && !time.Now().Before(w.deadline)
}

// SetWriteDeadline is refused rather than ignored: a tcp write waits on the
// peer's window and nothing here bounds that wait but closing.
func (w *waiter) SetWriteDeadline(time.Time) error { return os.ErrNoDeadline }

// SetDeadline: see SetWriteDeadline.
func (w *waiter) SetDeadline(time.Time) error { return os.ErrNoDeadline }

// answer is the peer's Result to a dial or a listen, on the end that asked.
type answer struct {
	once sync.Once
	ch   chan wire.Result
}

func newAnswer() *answer { return &answer{ch: make(chan wire.Result, 1)} }

func (a *answer) take(payload []byte) error {
	var r wire.Result
	if err := r.DecodeExactCopy(payload); err != nil {
		return err
	}
	err := errors.New("answered twice")
	a.once.Do(func() { a.ch <- r; err = nil })
	return err
}

// StreamConn is one tcp connection in the other end's place.
type StreamConn struct {
	waiter
	m      *mux
	id     uint32
	remote Addr
	answer *answer // set on a connection this end dialled
	held   bool    // the peer handed it over, and mux.hold counts it

	wmu sync.Mutex // one Write at a time

	// Under waiter.mu:
	bufs     [][]byte
	inWindow int // bytes the peer may still send
	consumed int // bytes read since the last window frame
	credit   int // bytes this end may still send
	err      error
	closed   bool
	onEnd    func()
}

func newStreamConn(m *mux, remote Addr) *StreamConn {
	c := &StreamConn{m: m, remote: remote, inWindow: Window, credit: Window}
	c.init()
	return c
}

func (c *StreamConn) deliver(t wire.FrameType, payload []byte) error {
	if t == wire.FrameType_Result && c.answer != nil {
		return c.answer.take(payload)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch t {
	case wire.FrameType_Data:
		if len(payload) > c.inWindow {
			return errors.New("more data than the window allows")
		}
		if len(payload) == 0 {
			return nil
		}
		c.inWindow -= len(payload)
		if n := len(c.bufs); n > 0 && len(payload) < 1024 {
			// Joined, so a peer sending single bytes cannot make the window
			// cost many times its size in slices.
			c.bufs[n-1] = append(c.bufs[n-1], payload...)
		} else {
			c.bufs = append(c.bufs, payload)
		}
	case wire.FrameType_Window:
		var w wire.Window
		if err := w.DecodeExact(payload); err != nil {
			return err
		}
		if uint64(w.Bytes) > uint64(Window-c.credit) {
			return errors.New("more window than was used")
		}
		c.credit += int(w.Bytes)
	default:
		return errors.New("not a frame of a tcp connection")
	}
	c.cond.Broadcast()
	return nil
}

// whenEnded has f called once the peer or the session has ended the connection,
// at once if that has happened. f must not block.
func (c *StreamConn) whenEnded(f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		f()
		return
	}
	c.onEnd = f
}

func (c *StreamConn) end(err error) {
	c.mu.Lock()
	c.err = err
	if c.onEnd != nil {
		c.onEnd()
	}
	c.cond.Broadcast()
	c.mu.Unlock()
	if c.answer != nil {
		c.answer.once.Do(func() { close(c.answer.ch) })
	}
}

// Read gives what the peer sent before it closed, then io.EOF.
func (c *StreamConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		switch {
		case c.closed:
			return 0, net.ErrClosed
		case len(p) == 0:
			return 0, nil
		case len(c.bufs) > 0:
			n := copy(p, c.bufs[0])
			if c.bufs[0] = c.bufs[0][n:]; len(c.bufs[0]) == 0 {
				c.bufs = c.bufs[1:]
			}
			c.consumed += n
			if c.consumed >= Window/4 && c.err == nil {
				w := wire.Window{Bytes: uint32(c.consumed)}
				c.inWindow += c.consumed
				c.consumed = 0
				c.m.send(c.id, wire.FrameType_Window, w.MustAppend(nil))
			}
			return n, nil
		case c.err != nil:
			return 0, c.err
		case c.expired():
			return 0, os.ErrDeadlineExceeded
		}
		c.cond.Wait()
	}
}

// Write waits for window. After the peer's close it reports success and sends
// nothing: what the peer sent before closing may still be unread, and an error
// here would have the caller tear the connection down before reading it. The
// reader reaches io.EOF and ends the connection.
func (c *StreamConn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	sent := 0
	for sent < len(p) {
		c.mu.Lock()
		for c.credit == 0 && !c.closed && c.err == nil {
			c.cond.Wait()
		}
		if c.closed {
			c.mu.Unlock()
			return sent, net.ErrClosed
		}
		if c.err != nil {
			err := c.err
			c.mu.Unlock()
			if err == io.EOF {
				return len(p), nil
			}
			return sent, err
		}
		n := min(c.credit, MaxData, len(p)-sent)
		c.credit -= n
		c.m.send(c.id, wire.FrameType_Data, p[sent:sent+n])
		c.mu.Unlock()
		sent += n
	}
	return sent, nil
}

func (c *StreamConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.bufs = nil
	c.cond.Broadcast()
	c.mu.Unlock()
	if c.held {
		c.m.closeHeld(c.id)
	} else {
		c.m.closeChannel(c.id)
	}
	return nil
}

func (c *StreamConn) LocalAddr() net.Addr  { return Addr{Net: "tcp"} }
func (c *StreamConn) RemoteAddr() net.Addr { return c.remote }

// packet is one queued datagram; from is set on a listener's.
type packet struct {
	b    []byte
	from string
}

// PacketConn is one udp socket in the other end's place: dialled (Read and
// Write) or listening (ReadFrom and WriteTo).
type PacketConn struct {
	waiter
	m      *mux
	id     uint32
	addr   Addr // the peer of a dialled socket, the bound address of a listening one
	listen bool
	answer *answer
	// onDrop is told of datagrams lost between the two ends: this end's full
	// queue and, from its drops frames, the other's. May be nil.
	onDrop func(n uint64)

	// Under waiter.mu:
	queue      []packet
	queueBytes int
	err        error
	closed     bool

	outMu      sync.Mutex
	outCount   int
	outBytes   int
	outDropped atomic.Uint32 // refused by send and not yet told to the peer
}

func newPacketConn(m *mux, addr Addr, listen bool, onDrop func(uint64)) *PacketConn {
	c := &PacketConn{m: m, addr: addr, listen: listen, onDrop: onDrop}
	c.init()
	return c
}

func (c *PacketConn) deliver(t wire.FrameType, payload []byte) error {
	var p packet
	switch {
	case t == wire.FrameType_Result && c.answer != nil:
		return c.answer.take(payload)
	case t == wire.FrameType_Drops:
		var d wire.Drops
		if err := d.DecodeExact(payload); err != nil {
			return err
		}
		c.dropped(uint64(d.Count))
		return nil
	case t == wire.FrameType_Data && !c.listen:
		p.b = payload
	case t == wire.FrameType_DataFrom && c.listen:
		var from wire.DataFrom
		rest, err := from.Decode(payload)
		if err != nil {
			return err
		}
		p.from, p.b = string(from.Addr), rest
	default:
		return errors.New("not a frame of this udp socket")
	}
	c.mu.Lock()
	full := len(c.queue) >= packetQueue || c.queueBytes+len(p.b) > packetQueueBytes
	if !full {
		c.queue = append(c.queue, p)
		c.queueBytes += len(p.b)
		c.cond.Broadcast()
	}
	c.mu.Unlock()
	if full {
		c.dropped(1)
	}
	return nil
}

func (c *PacketConn) dropped(n uint64) {
	if c.onDrop != nil {
		c.onDrop(n)
	}
}

func (c *PacketConn) end(err error) {
	c.mu.Lock()
	c.err = err
	c.cond.Broadcast()
	c.mu.Unlock()
	if c.answer != nil {
		c.answer.once.Do(func() { close(c.answer.ch) })
	}
}

func (c *PacketConn) next() (packet, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		switch {
		case c.closed:
			return packet{}, net.ErrClosed
		case len(c.queue) > 0:
			p := c.queue[0]
			c.queue = c.queue[1:]
			c.queueBytes -= len(p.b)
			return p, nil
		case c.err != nil:
			return packet{}, c.err
		case c.expired():
			return packet{}, os.ErrDeadlineExceeded
		}
		c.cond.Wait()
	}
}

func (c *PacketConn) Read(b []byte) (int, error) {
	p, err := c.next()
	return copy(b, p.b), err
}

func (c *PacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	p, err := c.next()
	if err != nil {
		return 0, nil, err
	}
	return copy(b, p.b), Addr{Net: "udp", Address: p.from}, nil
}

func (c *PacketConn) Write(b []byte) (int, error) {
	if c.listen {
		return 0, errors.New("forward helper: Write on a listening udp socket")
	}
	return c.push(wire.FrameType_Data, b, len(b))
}

func (c *PacketConn) WriteTo(b []byte, to net.Addr) (int, error) {
	if !c.listen {
		return 0, net.ErrWriteToConnected
	}
	var d wire.DataFrom
	if !d.SetAddr([]byte(to.String())) {
		return 0, errors.New("forward helper: peer address too long")
	}
	return c.push(wire.FrameType_DataFrom, append(d.MustAppend(make([]byte, 0, 64+len(b))), b...), len(b))
}

func (c *PacketConn) push(t wire.FrameType, payload []byte, n int) (int, error) {
	if n > MaxData {
		return 0, errors.New("forward helper: datagram too large")
	}
	c.mu.Lock()
	closed, err := c.closed, c.err
	c.mu.Unlock()
	if closed {
		return 0, net.ErrClosed
	}
	if err != nil {
		return 0, err
	}
	f := outFrame{id: c.id, b: encodeFrame(c.id, t, payload), data: true, ch: c}
	c.outMu.Lock()
	full := c.outCount >= packetQueue || c.outBytes+len(f.b) > packetQueueBytes
	if !full {
		c.outCount++
		c.outBytes += len(f.b)
	}
	c.outMu.Unlock()
	if full {
		c.outDropped.Add(1)
		return 0, ErrQueueFull
	}
	c.m.out.push(f)
	return n, nil
}

// sent releases one queued frame of size bytes, and returns how many datagrams
// were refused meanwhile that the peer has to be told of: none on the runner,
// whose caller counted the refusal itself.
func (c *PacketConn) sent(size int) uint32 {
	c.outMu.Lock()
	c.outCount--
	c.outBytes -= size
	c.outMu.Unlock()
	n := c.outDropped.Swap(0)
	if c.m.parity == runnerParity {
		return 0
	}
	return n
}

func (c *PacketConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.queue = nil
	c.cond.Broadcast()
	c.mu.Unlock()
	c.m.closeChannel(c.id)
	return nil
}

// DialUDP opens a udp socket to addr, for both places. It resolves as net.ResolveUDPAddr does, which prefers IPv4: a Dialer
// takes the resolver's first address, and a udp socket gives no sign that
// nobody is at the other one ("localhost" is ::1 first on many hosts).
func DialUDP(addr string) (*net.UDPConn, error) {
	ra, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	return net.DialUDP("udp", nil, ra)
}

func (c *PacketConn) LocalAddr() net.Addr {
	if c.listen {
		return c.addr
	}
	return Addr{Net: "udp"}
}
func (c *PacketConn) RemoteAddr() net.Addr { return c.addr }

// Listener is one tcp listener in the helper's place.
type Listener struct {
	waiter
	m      *mux
	id     uint32
	addr   Addr
	answer *answer

	// Under waiter.mu:
	queue  []*StreamConn
	err    error
	closed bool
}

func newListener(m *mux) *Listener {
	l := &Listener{m: m, answer: newAnswer()}
	l.init()
	return l
}

func (l *Listener) deliver(t wire.FrameType, payload []byte) error {
	switch t {
	case wire.FrameType_Result:
		return l.answer.take(payload)
	case wire.FrameType_Accepted:
	default:
		return errors.New("not a frame of a tcp listener")
	}
	var a wire.Accepted
	if err := a.DecodeExact(payload); err != nil {
		return err
	}
	c := newStreamConn(l.m, Addr{Net: "tcp"})
	c.id = a.Conn
	if err := l.m.admit(a.Conn, c); err != nil {
		return err
	}
	// Refused at the limit rather than a broken rule: the peer has closed the
	// connections that are still kept here.
	c.held = l.m.hold()
	l.mu.Lock()
	refused := l.closed || !c.held
	if !refused {
		l.queue = append(l.queue, c)
		l.cond.Broadcast()
	}
	l.mu.Unlock()
	if refused {
		_ = c.Close()
	}
	return nil
}

func (l *Listener) end(err error) {
	l.mu.Lock()
	l.err = err
	l.cond.Broadcast()
	l.mu.Unlock()
	l.answer.once.Do(func() { close(l.answer.ch) })
}

func (l *Listener) Accept() (net.Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for {
		switch {
		case l.closed:
			return nil, net.ErrClosed
		case len(l.queue) > 0:
			c := l.queue[0]
			l.queue = l.queue[1:]
			return c, nil
		case l.err == io.EOF:
			return nil, errors.New("forward helper: the listener ended")
		case l.err != nil:
			return nil, l.err
		}
		l.cond.Wait()
	}
}

// Close stops listening. Connections already returned by Accept live on.
func (l *Listener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	queue := l.queue
	l.queue = nil
	l.cond.Broadcast()
	l.mu.Unlock()
	l.m.closeChannel(l.id)
	for _, c := range queue {
		_ = c.Close()
	}
	return nil
}

func (l *Listener) Addr() net.Addr { return l.addr }

// parsePeer reads a data_from address the runner sent back: one the helper
// itself gave, so a literal, never a name to resolve.
func parsePeer(b []byte) (netip.AddrPort, error) { return netip.ParseAddrPort(string(b)) }
