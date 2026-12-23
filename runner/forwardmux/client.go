package forwardmux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/on-keyday/agent-harness/runner/forwardmux/wire"
)

const (
	runnerParity = 0
	helperParity = 1
)

// Client is the runner's end: it asks the helper for sockets.
type Client struct {
	m     *mux
	hello chan struct{}
}

// NewClient starts talking to a helper whose stdout is in and stdin is out.
// The session ends when in does; the caller owns the process and both pipes,
// and must unblock them (kill the helper) once Done closes.
func NewClient(in io.Reader, out io.Writer) *Client {
	c := &Client{m: newMux(in, out, runnerParity), hello: make(chan struct{})}
	c.m.hello = func(h wire.Hello) error {
		if h.Version != Version {
			return fmt.Errorf("the helper speaks version %d, this runner %d", h.Version, Version)
		}
		close(c.hello)
		return nil
	}
	go c.m.out.run()
	go func() {
		err := c.m.readLoop()
		if err == io.EOF {
			err = errEnded
		} else {
			err = fmt.Errorf("forward helper: ended for breaking its protocol: %w", err)
		}
		c.m.fail(err)
	}()
	return c
}

// Hello waits until the helper has said it is there.
func (c *Client) Hello(ctx context.Context) error {
	select {
	case <-c.hello:
		return nil
	case <-c.m.done:
		return c.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Done closes when the session is over; Err then says why.
func (c *Client) Done() <-chan struct{} { return c.m.done }

func (c *Client) Err() error {
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	return c.m.err
}

// Close ends the session and every socket under it.
func (c *Client) Close() { c.m.fail(errEnded) }

// Open is how many sockets are open, and since when there has been none (the
// start, before the first).
func (c *Client) Open() (n int, idleSince time.Time) {
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	return c.m.mine + c.m.theirs, c.m.idle
}

// ask sends one dial or listen on ch's channel and waits for the answer.
func (c *Client) ask(ctx context.Context, t wire.FrameType, network wire.Network, addr string, ch channel, a *answer, set func(uint32)) (string, error) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return "", fmt.Errorf("port %q: %w", portText, err)
	}
	ep := wire.Endpoint{Network: network, Port: uint16(port)}
	if !ep.SetHost([]byte(host)) {
		return "", errors.New("host name too long")
	}
	var id uint32
	if err := c.m.issue(ch, func(v uint32) {
		id = v
		set(v)
		c.m.send(id, t, ep.MustAppend(nil))
	}); err != nil {
		return "", err
	}
	select {
	case r, ok := <-a.ch:
		if !ok {
			if err := c.Err(); err != nil {
				return "", err
			}
			return "", errors.New("forward helper: the socket was closed before it opened")
		}
		if !r.Ok() {
			c.m.closeChannel(id)
			return "", errors.New(printable(r.Detail))
		}
		return printable(r.Addr), nil
	case <-ctx.Done():
		c.m.closeChannel(id)
		return "", ctx.Err()
	}
}

func (c *Client) DialTCP(ctx context.Context, addr string) (*StreamConn, error) {
	conn := newStreamConn(c.m, Addr{Net: "tcp", Address: addr})
	conn.answer = newAnswer()
	if _, err := c.ask(ctx, wire.FrameType_Dial, wire.Network_Tcp, addr, conn, conn.answer, func(id uint32) { conn.id = id }); err != nil {
		return nil, err
	}
	return conn, nil
}

// DialUDP's onDrop is told of datagrams lost between this process and the
// socket; a Write refused with ErrQueueFull is the caller's to count.
func (c *Client) DialUDP(ctx context.Context, addr string, onDrop func(n uint64)) (*PacketConn, error) {
	conn := newPacketConn(c.m, Addr{Net: "udp", Address: addr}, false, onDrop)
	conn.answer = newAnswer()
	if _, err := c.ask(ctx, wire.FrameType_Dial, wire.Network_Udp, addr, conn, conn.answer, func(id uint32) { conn.id = id }); err != nil {
		return nil, err
	}
	return conn, nil
}

func (c *Client) ListenTCP(ctx context.Context, addr string) (*Listener, error) {
	l := newListener(c.m)
	bound, err := c.ask(ctx, wire.FrameType_Listen, wire.Network_Tcp, addr, l, l.answer, func(id uint32) { l.id = id })
	if err != nil {
		_ = l.Close() // with the connections the helper gave before the answer
		return nil, err
	}
	l.addr = Addr{Net: "tcp", Address: bound}
	return l, nil
}

// ListenUDP: see DialUDP for onDrop.
func (c *Client) ListenUDP(ctx context.Context, addr string, onDrop func(n uint64)) (*PacketConn, error) {
	conn := newPacketConn(c.m, Addr{}, true, onDrop)
	conn.answer = newAnswer()
	bound, err := c.ask(ctx, wire.FrameType_Listen, wire.Network_Udp, addr, conn, conn.answer, func(id uint32) { conn.id = id })
	if err != nil {
		return nil, err
	}
	conn.addr = Addr{Net: "udp", Address: bound}
	return conn, nil
}

// printable is a text of the helper's as this process passes it on: at most
// maxDetail bytes and no control characters, whatever the helper sent.
func printable(b []byte) string {
	if len(b) > maxDetail {
		b = b[:maxDetail]
	}
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(string(b), ""))
}
