// Package forwardmux carries the sockets of a task's port forwards between the
// runner and a helper process it starts where the task's agent runs, over the
// helper's stdin and stdout (docs/superpowers/specs/2026-12-23-forward-place-design.md
// §4). It holds both ends: Client is the runner's, Serve the helper's
// (`sandbox-connect-proxy forward-stdio`).
//
// The helper shares a uid with the agent, which can alter or kill it, so
// neither end believes the other: a frame that breaks a rule below ends the
// session, and nothing a peer sends can make this end block or buffer without
// bound. What each channel may have in flight:
//
//   - tcp: Window bytes each way, returned as the receiver consumes them;
//   - udp: packetQueue datagrams each way, later ones dropped and counted.
//
// An id is free for the peer once it has closed the channel; what this end
// keeps for one is bounded on its own: a channel this end issued counts until
// its close is written, a connection the peer handed over until its user has
// closed it and that close is written, and frames that answer the peer's own
// (closes, windows, results) are at most maxControl in the queue.
package forwardmux

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/forwardmux/wire"
)

const (
	// Version is what Hello carries. Both ends are built from one tree and
	// upgraded together, so any other value is a stale sandbox image.
	Version = 1
	// MaxData is the most tcp bytes, or datagram bytes, one frame carries.
	MaxData = 64 << 10
	// maxPayload is MaxData plus the peer address a data_from frame puts in
	// front of its datagram.
	maxPayload = MaxData + 256
	// Window is how many tcp bytes a channel may have unconsumed each way.
	Window = 256 << 10
	// MaxChannels is how many channels each end may have opened and not yet
	// closed.
	MaxChannels = 1024
	// packetQueue and packetQueueBytes bound one udp channel's queue each way.
	packetQueue      = 256
	packetQueueBytes = 1 << 20
	// maxControl is how many frames other than data may wait for the peer.
	// Channels within the rules need a few each: a dial, a result, a window for
	// each quarter of Window, a close.
	maxControl = 16 * MaxChannels
)

// writeStall is how long one write to the peer may take before the session is
// ended: a peer that stops reading (a helper the agent has stopped) must not
// keep the forwards of its task open and silent. A variable for tests.
var writeStall = 30 * time.Second

var (
	// ErrQueueFull is a datagram refused because its channel's queue toward the
	// peer is full.
	ErrQueueFull = errors.New("forward helper: datagram queue full")
	// ErrTooManyChannels is a dial, listen or accept refused at MaxChannels.
	ErrTooManyChannels = fmt.Errorf("forward helper: %d sockets already open", MaxChannels)
	errEnded           = errors.New("forward helper: ended")
)

// channel is one entry of a mux's table. Neither method may block: both run on
// the read loop.
type channel interface {
	// deliver takes one frame of the peer's for this channel, never a close.
	// An error is a broken rule and ends the session.
	deliver(t wire.FrameType, payload []byte) error
	// end says the channel is over: io.EOF for the peer's close, the session's
	// error otherwise. The channel is already out of the table.
	end(err error)
}

// mux is what both ends share: the table of channels, the read loop and the
// write queue.
type mux struct {
	in  io.Reader
	out *outQueue
	// parity of the ids this end issues: the runner even, the helper odd.
	parity uint32
	// open takes a frame naming a channel not in the table that may create one
	// (dial, listen). nil where the peer may not.
	open func(id uint32, t wire.FrameType, payload []byte) error
	// hello is called with the peer's Hello; nil where the peer sends none.
	hello func(wire.Hello) error

	mu      sync.Mutex
	chans   map[uint32]channel
	nextID  uint32 // the next id this end issues
	peerMax uint32 // the highest id the peer has issued
	mine    int    // open channels this end issued
	theirs  int    // open channels the peer issued
	held    int    // connections the peer handed over that this end still keeps
	idle    time.Time
	err     error
	done    chan struct{}
}

func newMux(in io.Reader, out io.Writer, parity uint32) *mux {
	m := &mux{in: in, parity: parity, chans: map[uint32]channel{}, nextID: 2 + parity, idle: time.Now(), done: make(chan struct{})}
	m.out = newOutQueue(out, m.fail)
	return m
}

// issue puts ch in the table under a new id and sends the frame that tells the
// peer, both under m.mu: the peer refuses an id lower than one it has seen, and
// counts channels in the order the frames arrive.
func (m *mux) issue(ch channel, announce func(id uint32)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	if m.mine >= MaxChannels {
		return ErrTooManyChannels
	}
	if m.nextID > math.MaxUint32-2 {
		return errors.New("forward helper: out of channel ids")
	}
	id := m.nextID
	m.nextID += 2
	m.chans[id] = ch
	m.mine++
	announce(id)
	return nil
}

// admit puts ch in the table under an id the peer issued. Ids of one end only
// grow, which is what lets a frame of a closed channel be told from one of a
// channel that never was.
func (m *mux) admit(id uint32, ch channel) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	if id%2 == m.parity || id <= m.peerMax || id == 0 {
		return fmt.Errorf("channel %d is not a new id of the peer's", id)
	}
	if m.theirs >= MaxChannels {
		return fmt.Errorf("the peer opened more than %d channels", MaxChannels)
	}
	m.peerMax = id
	if ch != nil {
		m.chans[id] = ch
		m.theirs++
	}
	return nil
}

// drop takes id out of the table and reports whether it was there: the one
// that took it out is the one that tells the peer, with the frame last sends,
// under m.mu for the reason issue gives.
func (m *mux) drop(id uint32, last func()) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.chans[id]; !ok {
		return false
	}
	delete(m.chans, id)
	if id%2 != m.parity {
		m.theirs--
	} else if last == nil {
		m.mine--
	} // else its last frame's writing counts it down
	m.idle = time.Now()
	if last != nil {
		last()
	}
	return true
}

// closeChannel ends id from this end.
func (m *mux) closeChannel(id uint32) bool {
	return m.drop(id, func() { m.sendLast(id, wire.FrameType_Close, nil, false) })
}

// closeHeld is closeChannel for a connection taken with hold.
func (m *mux) closeHeld(id uint32) {
	if !m.drop(id, func() { m.sendLast(id, wire.FrameType_Close, nil, true) }) {
		m.release(false, true) // the peer closed it first
	}
}

// hold counts a connection the peer handed over, for as long as this end keeps
// anything of it: false at the limit.
func (m *mux) hold() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.held >= MaxChannels {
		return false
	}
	m.held++
	return true
}

func (m *mux) release(mine, held bool) {
	if !mine && !held {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return // fail has cleared the counts
	}
	if mine {
		m.mine--
	}
	if held {
		m.held--
	}
	m.idle = time.Now()
}

// send queues one frame. It never blocks, and may be called with m.mu held;
// what bounds the queue is the tcp window, the datagram count, maxControl and
// writeStall.
func (m *mux) send(id uint32, t wire.FrameType, payload []byte) {
	m.out.push(outFrame{id: id, b: encodeFrame(id, t, payload), data: t == wire.FrameType_Data})
}

// sendLast queues the frame that ends a channel. Its counts go down as it is
// written, not now: the data queued before it is still this end's memory. They
// go down before the peer can read it, so the peer never sees a free id that
// this end counts as used.
func (m *mux) sendLast(id uint32, t wire.FrameType, payload []byte, held bool) {
	mine := id%2 == m.parity
	m.out.push(outFrame{id: id, b: encodeFrame(id, t, payload), written: func() { m.release(mine, held) }})
}

func encodeFrame(id uint32, t wire.FrameType, payload []byte) []byte {
	h := wire.FrameHeader{Type: t, Channel: id, Length: uint32(len(payload))}
	return append(h.MustAppend(make([]byte, 0, frameHeaderLen+len(payload))), payload...)
}

// frameHeaderLen is the encoded size of wire.FrameHeader.
const frameHeaderLen = 9

// fail ends the session once: every channel ends with err, and Done closes.
func (m *mux) fail(err error) {
	m.mu.Lock()
	if m.err != nil {
		m.mu.Unlock()
		return
	}
	m.err = err
	chans := m.chans
	m.chans = map[uint32]channel{}
	m.mine, m.theirs, m.held = 0, 0, 0
	m.mu.Unlock()
	m.out.close()
	for _, ch := range chans {
		ch.end(err)
	}
	close(m.done)
}

// readLoop handles the peer's frames until its stream ends or it breaks a
// rule, and returns which. The caller fails the mux with it.
func (m *mux) readLoop() error {
	br := bufio.NewReaderSize(m.in, 128<<10)
	for {
		var h wire.FrameHeader
		if err := h.Read(br); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
				return io.EOF
			}
			return err
		}
		if !wire.IsFrameTypeDefined(h.Type) {
			return fmt.Errorf("unknown frame type %d", uint8(h.Type))
		}
		if h.Length > maxPayload {
			return fmt.Errorf("a %v frame of %d bytes is over the limit", h.Type, h.Length)
		}
		payload := make([]byte, h.Length)
		if _, err := io.ReadFull(br, payload); err != nil {
			return io.EOF
		}
		if err := m.handle(h.Channel, h.Type, payload); err != nil {
			return fmt.Errorf("%v on channel %d: %w", h.Type, h.Channel, err)
		}
	}
}

func (m *mux) handle(id uint32, t wire.FrameType, payload []byte) error {
	if m.hello != nil {
		// The first frame, and only the first.
		if t != wire.FrameType_Hello || id != 0 {
			return errors.New("the first frame is not a hello")
		}
		var hello wire.Hello
		if err := hello.DecodeExact(payload); err != nil {
			return err
		}
		take := m.hello
		m.hello = nil
		return take(hello)
	}
	if t == wire.FrameType_Dial || t == wire.FrameType_Listen {
		if m.open == nil {
			return errors.New("only the runner asks for sockets")
		}
		return m.open(id, t, payload)
	}
	m.mu.Lock()
	ch := m.chans[id]
	known := id != 0 && ((id%2 == m.parity && id < m.nextID) || (id%2 != m.parity && id <= m.peerMax))
	m.mu.Unlock()
	switch {
	case ch == nil && !known:
		return errors.New("no such channel was ever opened")
	case ch == nil && t == wire.FrameType_Accepted:
		// A connection that arrived while its listener was being closed here.
		var a wire.Accepted
		if err := a.DecodeExact(payload); err != nil {
			return err
		}
		if err := m.admit(a.Conn, nil); err != nil {
			return err
		}
		m.send(a.Conn, wire.FrameType_Close, nil)
		return nil
	case ch == nil:
		return nil // in flight when this end closed the channel
	case t == wire.FrameType_Close:
		if len(payload) != 0 {
			return errors.New("a close carries no payload")
		}
		if m.drop(id, nil) {
			ch.end(io.EOF)
			m.out.forget(id)
		}
		return nil
	}
	return ch.deliver(t, payload)
}

// outFrame is one queued frame.
type outFrame struct {
	id   uint32
	b    []byte
	data bool // tcp data or a datagram: bounded by its channel, not by maxControl
	// ch is the udp channel whose queue it counts against, nil for every other
	// frame.
	ch *PacketConn
	// written, if set, is called just before the frame is.
	written func()
}

// outQueue is the frames waiting for the peer, written by one goroutine so no
// caller waits on the pipe.
type outQueue struct {
	w    *bufio.Writer
	fail func(error)

	mu      sync.Mutex
	cond    *sync.Cond
	frames  []outFrame
	control int // how many of frames, or of the batch being written, are not data
	closed  bool
}

func newOutQueue(w io.Writer, fail func(error)) *outQueue {
	q := &outQueue{fail: fail}
	q.cond = sync.NewCond(&q.mu)
	q.w = bufio.NewWriterSize(stallWriter{w: w, fail: fail}, 128<<10)
	return q
}

func (q *outQueue) push(f outFrame) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	if !f.data {
		if q.control >= maxControl {
			q.closed = true
			q.frames = nil
			q.cond.Signal()
			// Not here: the caller may hold the mux's lock, which fail takes.
			go q.fail(fmt.Errorf("forward helper: %d frames wait for a peer that does not read them", maxControl))
			return
		}
		q.control++
	}
	q.frames = append(q.frames, f)
	q.cond.Signal()
}

// forget drops the data queued for a channel the peer has closed: it would
// ignore them.
func (q *outQueue) forget(id uint32) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.frames = slices.DeleteFunc(q.frames, func(f outFrame) bool { return f.data && f.id == id })
}

func (q *outQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.frames = nil
	q.cond.Signal()
	q.mu.Unlock()
}

// run writes until the queue is closed or a write fails.
func (q *outQueue) run() {
	for {
		q.mu.Lock()
		for len(q.frames) == 0 && !q.closed {
			q.cond.Wait()
		}
		frames := q.frames
		q.frames = nil
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return
		}
		for i, f := range frames {
			frames[i] = outFrame{} // written ones are garbage while the rest wait
			if !f.data {
				q.mu.Lock()
				q.control--
				q.mu.Unlock()
			}
			if f.written != nil {
				f.written()
			}
			if _, err := q.w.Write(f.b); err != nil {
				q.fail(err)
				return
			}
			if f.ch == nil {
				continue
			}
			if n := f.ch.sent(len(f.b)); n > 0 {
				d := wire.Drops{Count: n}
				if _, err := q.w.Write(encodeFrame(f.ch.id, wire.FrameType_Drops, d.MustAppend(nil))); err != nil {
					q.fail(err)
					return
				}
			}
		}
		if err := q.w.Flush(); err != nil {
			q.fail(err)
			return
		}
	}
}

// stallWriter ends the session when one write takes longer than writeStall.
type stallWriter struct {
	w    io.Writer
	fail func(error)
}

func (s stallWriter) Write(p []byte) (int, error) {
	t := time.AfterFunc(writeStall, func() {
		s.fail(fmt.Errorf("forward helper: the peer read nothing for %v", writeStall))
	})
	defer t.Stop()
	return s.w.Write(p)
}
