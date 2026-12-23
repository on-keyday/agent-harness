package forwardmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/forwardmux/wire"
)

// bothEnds runs Serve against a Client over two OS pipes, as the runner and
// the helper have them.
func bothEnds(t *testing.T) *Client {
	t.Helper()
	toHelper, fromRunner := osPipe(t)
	toRunner, fromHelper := osPipe(t)
	served := make(chan error, 1)
	go func() {
		served <- Serve(toHelper, fromHelper)
		fromHelper.Close()
	}()
	c := NewClient(toRunner, fromRunner)
	ctx, cancel := testCtx()
	defer cancel()
	if err := c.Hello(ctx); err != nil {
		t.Fatalf("hello: %v", err)
	}
	t.Cleanup(func() {
		c.Close()
		fromRunner.Close()
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Serve did not return after its input ended")
		}
	})
	return c
}

func osPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return r, w
}

func testCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}

// waitIdle waits until no socket is open on c.
func waitIdle(t *testing.T, c *Client) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		n, _ := c.Open()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d sockets still open", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func echoTCP(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return ln.Addr().String()
}

// until waits for cond, for what the read loop does after a frame was written.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

func TestDialTCPCarriesBytesBothWays(t *testing.T) {
	c := bothEnds(t)
	addr := echoTCP(t)
	// Several at once, each well past one window.
	payload := bytes.Repeat([]byte("0123456789abcdef"), 5*Window/16)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := testCtx()
			defer cancel()
			conn, err := c.DialTCP(ctx, addr)
			if err != nil {
				t.Errorf("dial %d: %v", i, err)
				return
			}
			defer conn.Close()
			go func() { _, _ = conn.Write(payload) }()
			got := make([]byte, len(payload))
			if _, err := io.ReadFull(conn, got); err != nil {
				t.Errorf("read %d: %v", i, err)
			} else if !bytes.Equal(got, payload) {
				t.Errorf("conn %d: bytes differ", i)
			}
		}()
	}
	wg.Wait()
	waitIdle(t, c)
}

func TestDialTCPRefusedSaysWhy(t *testing.T) {
	c := bothEnds(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := testCtx()
	defer cancel()
	if _, err := c.DialTCP(ctx, addr); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("dial a closed port: %v", err)
	}
	waitIdle(t, c)
}

// What the target sent before it closed arrives, then io.EOF, then the channel
// is gone on both ends.
func TestTargetCloseDeliversWhatCameBefore(t *testing.T) {
	c := bothEnds(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	want := bytes.Repeat([]byte("x"), Window+12345)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_, _ = conn.Write(want)
		conn.Close()
	}()
	ctx, cancel := testCtx()
	defer cancel()
	conn, err := c.DialTCP(ctx, ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(conn)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("read %d bytes, %v; want %d", len(got), err, len(want))
	}
	conn.Close()
	waitIdle(t, c)
}

// The runner closing right after a write still gets the bytes to the target.
func TestRunnerCloseDeliversWhatCameBefore(t *testing.T) {
	c := bothEnds(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan []byte, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		b, _ := io.ReadAll(conn)
		got <- b
	}()
	ctx, cancel := testCtx()
	defer cancel()
	conn, err := c.DialTCP(ctx, ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte("y"), Window)
	if _, err := conn.Write(want); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	select {
	case b := <-got:
		if !bytes.Equal(b, want) {
			t.Fatalf("the target read %d bytes, want %d", len(b), len(want))
		}
	case <-ctx.Done():
		t.Fatal("the target never saw the connection end")
	}
}

// A connection nobody reads holds its own window and nothing else.
func TestStalledConnectionDoesNotHoldTheOthers(t *testing.T) {
	c := bothEnds(t)
	addr := echoTCP(t)
	ctx, cancel := testCtx()
	defer cancel()
	stalled, err := c.DialTCP(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		_, _ = stalled.Write(make([]byte, 64<<20)) // echoed back, never read
	}()
	time.Sleep(200 * time.Millisecond)
	select {
	case <-wrote:
		t.Fatal("64 MiB were taken from a connection whose echo is never read")
	default:
	}
	other, err := c.DialTCP(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 5)
	if _, err := io.ReadFull(other, b); err != nil || string(b) != "hello" {
		t.Fatalf("beside a stalled connection: %q %v", b, err)
	}
	stalled.Close()
	other.Close()
	<-wrote
	waitIdle(t, c)
}

func TestListenTCPAccepts(t *testing.T) {
	c := bothEnds(t)
	ctx, cancel := testCtx()
	defer cancel()
	ln, err := c.ListenTCP(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if _, port, err := net.SplitHostPort(addr); err != nil || port == "0" {
		t.Fatalf("bound address %q", addr)
	}
	if _, err := c.ListenTCP(ctx, addr); err == nil {
		t.Fatal("a port in use was bound twice")
	}
	// Many at once: their ids have to reach the runner in order.
	const n = 100
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _, _ = io.Copy(conn, conn) }()
		}
	}()
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Errorf("dial: %v", err)
				return
			}
			defer conn.Close()
			want := fmt.Sprintf("connection %03d", i)
			_, _ = io.WriteString(conn, want)
			got := make([]byte, len(want))
			if _, err := io.ReadFull(conn, got); err != nil || string(got) != want {
				t.Errorf("%q came back as %q, %v", want, got, err)
			}
		}()
	}
	wg.Wait()
	ln.Close()
	waitIdle(t, c)
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			break
		}
		conn.Close()
		if time.Now().After(deadline) {
			t.Fatal("the port is still bound after the listener was closed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := c.Err(); err != nil {
		t.Fatalf("the session ended: %v", err)
	}
}

func TestDialUDPKeepsDatagrams(t *testing.T) {
	c := bothEnds(t)
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		b := make([]byte, 65536)
		for {
			n, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(b[:n], from)
		}
	}()
	ctx, cancel := testCtx()
	defer cancel()
	conn, err := c.DialUDP(ctx, pc.LocalAddr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, MaxData)
	for _, want := range []string{"one", "", strings.Repeat("z", 9000)} {
		if _, err := conn.Write([]byte(want)); err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err := conn.Read(b)
		if err != nil || string(b[:n]) != want {
			t.Fatalf("sent %d bytes, read %d, %v", len(want), n, err)
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	if _, err := conn.Read(b); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read past the deadline: %v", err)
	}
	conn.Close()
	waitIdle(t, c)
}

func TestListenUDPAnswersThePeer(t *testing.T) {
	c := bothEnds(t)
	ctx, cancel := testCtx()
	defer cancel()
	conn, err := c.ListenUDP(ctx, "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		peer, err := net.Dial("udp", conn.LocalAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		want := fmt.Sprintf("peer %d", i)
		_, _ = io.WriteString(peer, want)
		b := make([]byte, 100)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, from, err := conn.ReadFrom(b)
		if err != nil || string(b[:n]) != want || from.String() != peer.LocalAddr().String() {
			t.Fatalf("got %q from %v, %v", b[:n], from, err)
		}
		if _, err := conn.WriteTo([]byte("re: "+want), from); err != nil {
			t.Fatal(err)
		}
		_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err = peer.Read(b)
		if err != nil || string(b[:n]) != "re: "+want {
			t.Fatalf("the peer got %q, %v", b[:n], err)
		}
	}
	conn.Close()
	waitIdle(t, c)
}

// A udp socket nobody reads drops and counts; it holds nothing back.
func TestUnreadDatagramsAreDroppedAndCounted(t *testing.T) {
	c := bothEnds(t)
	ctx, cancel := testCtx()
	defer cancel()
	var mu sync.Mutex
	var dropped uint64
	conn, err := c.ListenUDP(ctx, "127.0.0.1:0", func(n uint64) { mu.Lock(); dropped += n; mu.Unlock() })
	if err != nil {
		t.Fatal(err)
	}
	peer, err := net.Dial("udp", conn.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, _ = peer.Write([]byte("d"))
		mu.Lock()
		n := dropped
		mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no drop was ever counted")
		}
	}
	if err := c.Err(); err != nil {
		t.Fatalf("the session ended: %v", err)
	}
}

// The helper's own drops, and a write this end refuses, both count once.
func TestFullQueueTowardThePeer(t *testing.T) {
	r, w := io.Pipe() // nobody reads yet
	m := newMux(strings.NewReader(""), w, helperParity)
	c := newPacketConn(m, Addr{}, false, nil)
	if err := m.issue(c, func(id uint32) { c.id = id }); err != nil {
		t.Fatal(err)
	}
	for i := range packetQueue {
		if _, err := c.Write([]byte("d")); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	for range 3 {
		if _, err := c.Write([]byte("d")); err != ErrQueueFull {
			t.Fatalf("a write on a full queue: %v", err)
		}
	}
	go m.out.run()
	var h wire.FrameHeader
	for data := 0; ; {
		if err := h.Read(r); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, h.Length)
		if _, err := io.ReadFull(r, b); err != nil {
			t.Fatal(err)
		}
		if h.Type == wire.FrameType_Data {
			data++
			continue
		}
		var d wire.Drops
		if err := d.DecodeExact(b); h.Type != wire.FrameType_Drops || err != nil || d.Count != 3 {
			t.Fatalf("%v %+v %v after %d datagrams, want 3 drops", h.Type, d, err, data)
		}
		break
	}
	r.Close()
}

func TestHelperEndEndsEverySocket(t *testing.T) {
	toHelper, fromRunner := osPipe(t)
	toRunner, fromHelper := osPipe(t)
	go func() { _ = Serve(toHelper, fromHelper) }()
	c := NewClient(toRunner, fromRunner)
	ctx, cancel := testCtx()
	defer cancel()
	conn, err := c.DialTCP(ctx, echoTCP(t))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := c.ListenTCP(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fromHelper.Close()
	if _, err := conn.Read(make([]byte, 1)); err == nil || err == io.EOF {
		t.Fatalf("read after the helper went: %v", err)
	}
	if _, err := ln.Accept(); err == nil {
		t.Fatal("accept after the helper went")
	}
	<-c.Done()
	if _, err := c.DialTCP(ctx, "127.0.0.1:1"); err == nil {
		t.Fatal("dial after the helper went")
	}
}

// A peer that stops reading ends the session instead of holding it.
func TestPeerThatStopsReadingEndsTheSession(t *testing.T) {
	old := writeStall
	writeStall = 50 * time.Millisecond
	defer func() { writeStall = old }()
	in, helperOut := io.Pipe()
	defer helperOut.Close()
	_, out := io.Pipe()
	c := NewClient(in, out)
	ctx, cancel := testCtx()
	defer cancel()
	if _, err := c.DialTCP(ctx, "127.0.0.1:1"); err == nil || ctx.Err() != nil {
		t.Fatalf("dial through a helper that reads nothing: %v (ctx %v)", err, ctx.Err())
	}
	_ = out.Close()
	time.Sleep(20 * time.Millisecond) // let the writer return before writeStall is restored
}

// fakeHelper lets a test write the helper's frames by hand.
type fakeHelper struct {
	t   *testing.T
	c   *Client
	out *io.PipeWriter
	in  *io.PipeReader
}

func newFakeHelper(t *testing.T) *fakeHelper {
	toRunner, out := io.Pipe()
	in, fromRunner := io.Pipe()
	f := &fakeHelper{t: t, c: NewClient(toRunner, fromRunner), out: out, in: in}
	t.Cleanup(func() { f.c.Close(); out.Close(); in.Close() })
	go func() { <-f.c.Done(); toRunner.Close() }() // as the runner does
	return f
}

func (f *fakeHelper) frame(id uint32, typ wire.FrameType, payload []byte) {
	_, _ = f.out.Write(encodeFrame(id, typ, payload))
}

func (f *fakeHelper) hello() {
	h := wire.Hello{Version: Version}
	f.frame(0, wire.FrameType_Hello, h.MustAppend(nil))
}

// next reads one frame of the runner's.
func (f *fakeHelper) next() (uint32, wire.FrameType, []byte) {
	f.t.Helper()
	var h wire.FrameHeader
	if err := h.Read(f.in); err != nil {
		f.t.Fatal(err)
	}
	b := make([]byte, h.Length)
	if _, err := io.ReadFull(f.in, b); err != nil {
		f.t.Fatal(err)
	}
	return h.Channel, h.Type, b
}

func okResult() []byte {
	var r wire.Result
	r.SetOk(true)
	r.SetAddr([]byte("127.0.0.1:80"))
	return r.MustAppend(nil)
}

// listener completes one ListenTCP and returns its channel id.
func (f *fakeHelper) listener() uint32 {
	f.t.Helper()
	got := make(chan error, 1)
	go func() {
		ctx, cancel := testCtx()
		defer cancel()
		_, err := f.c.ListenTCP(ctx, "127.0.0.1:0")
		got <- err
	}()
	id, typ, _ := f.next()
	if typ != wire.FrameType_Listen {
		f.t.Fatalf("the runner sent %v", typ)
	}
	f.frame(id, wire.FrameType_Result, okResult())
	if err := <-got; err != nil {
		f.t.Fatal(err)
	}
	return id
}

// conn completes one DialTCP and returns it with its channel id.
func (f *fakeHelper) conn() (*StreamConn, uint32) {
	f.t.Helper()
	got := make(chan *StreamConn, 1)
	go func() {
		ctx, cancel := testCtx()
		defer cancel()
		c, _ := f.c.DialTCP(ctx, "127.0.0.1:80")
		got <- c
	}()
	id, _, _ := f.next()
	f.frame(id, wire.FrameType_Result, okResult())
	c := <-got
	if c == nil {
		f.t.Fatal("the dial failed")
	}
	return c, id
}

func accepted(id uint32) []byte { a := wire.Accepted{Conn: id}; return a.MustAppend(nil) }

// Each rule a helper can break ends the session; each has a twin that keeps
// it and does not.
func TestHelperThatBreaksARuleEndsTheSession(t *testing.T) {
	cases := []struct {
		name      string
		breaks    func(f *fakeHelper)
		keeps     func(f *fakeHelper)
		wantInErr string
	}{
		{"the first frame is no hello",
			func(f *fakeHelper) { f.frame(0, wire.FrameType_Close, nil) },
			func(f *fakeHelper) { f.hello() }, "hello"},
		{"another version",
			func(f *fakeHelper) {
				h := wire.Hello{Version: Version + 1}
				f.frame(0, wire.FrameType_Hello, h.MustAppend(nil))
			},
			func(f *fakeHelper) { f.hello() }, "version"},
		{"a second hello",
			func(f *fakeHelper) { f.hello(); f.hello() },
			func(f *fakeHelper) { f.hello() }, "no such channel"},
		{"a frame over the limit",
			func(f *fakeHelper) {
				f.hello()
				h := wire.FrameHeader{Type: wire.FrameType_Data, Channel: 2, Length: maxPayload + 1}
				_, _ = f.out.Write(h.MustAppend(nil))
			},
			func(f *fakeHelper) {
				f.hello()
				_, id := f.conn()
				f.frame(id, wire.FrameType_Data, make([]byte, MaxData))
			}, "over the limit"},
		{"an unknown frame type",
			func(f *fakeHelper) { f.hello(); f.frame(0, wire.FrameType(200), nil) },
			func(f *fakeHelper) { f.hello() }, "unknown frame type"},
		{"accepted for a listener nobody asked for",
			func(f *fakeHelper) { f.hello(); f.frame(2, wire.FrameType_Accepted, accepted(3)) },
			func(f *fakeHelper) { f.hello(); f.frame(f.listener(), wire.FrameType_Accepted, accepted(3)) }, "no such channel"},
		{"accepted on a connection",
			func(f *fakeHelper) { f.hello(); _, id := f.conn(); f.frame(id, wire.FrameType_Accepted, accepted(3)) },
			func(f *fakeHelper) { f.hello(); f.conn() }, "not a frame of a tcp connection"},
		{"accepted under an id of the runner's",
			func(f *fakeHelper) { f.hello(); f.frame(f.listener(), wire.FrameType_Accepted, accepted(4)) },
			func(f *fakeHelper) { f.hello(); f.frame(f.listener(), wire.FrameType_Accepted, accepted(5)) }, "not a new id"},
		{"accepted under an id already used",
			func(f *fakeHelper) {
				f.hello()
				id := f.listener()
				f.frame(id, wire.FrameType_Accepted, accepted(3))
				f.frame(id, wire.FrameType_Accepted, accepted(3))
			},
			func(f *fakeHelper) {
				f.hello()
				id := f.listener()
				f.frame(id, wire.FrameType_Accepted, accepted(3))
				f.frame(id, wire.FrameType_Accepted, accepted(5))
			}, "not a new id"},
		{"data on a channel never issued",
			func(f *fakeHelper) { f.hello(); f.frame(7, wire.FrameType_Data, []byte("x")) },
			func(f *fakeHelper) {
				f.hello()
				f.frame(f.listener(), wire.FrameType_Accepted, accepted(7))
				f.frame(7, wire.FrameType_Data, []byte("x"))
			}, "no such channel"},
		{"more data than the window",
			func(f *fakeHelper) {
				f.hello()
				_, id := f.conn()
				for range Window/MaxData + 1 {
					f.frame(id, wire.FrameType_Data, make([]byte, MaxData))
				}
			},
			func(f *fakeHelper) {
				f.hello()
				_, id := f.conn()
				for range Window / MaxData {
					f.frame(id, wire.FrameType_Data, make([]byte, MaxData))
				}
			}, "window"},
		{"window that was never used",
			func(f *fakeHelper) {
				f.hello()
				_, id := f.conn()
				w := wire.Window{Bytes: 1}
				f.frame(id, wire.FrameType_Window, w.MustAppend(nil))
			},
			func(f *fakeHelper) {
				f.hello()
				c, id := f.conn()
				go func() { _, _ = c.Write([]byte("x")) }()
				f.next()
				w := wire.Window{Bytes: 1}
				f.frame(id, wire.FrameType_Window, w.MustAppend(nil))
			}, "window"},
		{"two answers to one dial",
			func(f *fakeHelper) { f.hello(); _, id := f.conn(); f.frame(id, wire.FrameType_Result, okResult()) },
			func(f *fakeHelper) { f.hello(); f.conn() }, "answered twice"},
		{"a dial of the helper's",
			func(f *fakeHelper) {
				f.hello()
				ep := wire.Endpoint{Network: wire.Network_Tcp, Port: 22}
				ep.SetHost([]byte("127.0.0.1"))
				f.frame(3, wire.FrameType_Dial, ep.MustAppend(nil))
			},
			func(f *fakeHelper) { f.hello() }, "only the runner"},
		{"more connections than allowed",
			func(f *fakeHelper) {
				f.hello()
				id := f.listener()
				for i := range uint32(MaxChannels + 1) {
					f.frame(id, wire.FrameType_Accepted, accepted(3+2*i))
				}
			},
			func(f *fakeHelper) {
				f.hello()
				id := f.listener()
				for i := range uint32(MaxChannels) {
					f.frame(id, wire.FrameType_Accepted, accepted(3+2*i))
				}
			}, "more than"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeHelper(t)
			tc.breaks(f)
			select {
			case <-f.c.Done():
				if err := f.c.Err(); !strings.Contains(err.Error(), tc.wantInErr) {
					t.Fatalf("ended with %v, want something about %q", err, tc.wantInErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the session went on")
			}
		})
		t.Run(tc.name+": the twin", func(t *testing.T) {
			f := newFakeHelper(t)
			tc.keeps(f)
			// The session still carries a dial after it.
			f.conn()
			if err := f.c.Err(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// What the helper says reaches the operator bounded and without control
// characters.
func TestHelperTextIsCleaned(t *testing.T) {
	f := newFakeHelper(t)
	f.hello()
	got := make(chan error, 1)
	go func() {
		ctx, cancel := testCtx()
		defer cancel()
		_, err := f.c.DialTCP(ctx, "127.0.0.1:80")
		got <- err
	}()
	id, _, _ := f.next()
	var r wire.Result
	r.SetDetail([]byte("no\x1b[2J\n route" + strings.Repeat("x", 60000)))
	f.frame(id, wire.FrameType_Result, r.MustAppend(nil))
	err := <-got
	if err == nil || len(err.Error()) > maxDetail || !strings.HasPrefix(err.Error(), "no[2J route") {
		t.Fatalf("%q", err)
	}
}

// A dial given up on tells the helper, whose late answer is then ignored.
func TestDialGivenUp(t *testing.T) {
	f := newFakeHelper(t)
	f.hello()
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() { _, err := f.c.DialTCP(ctx, "127.0.0.1:80"); got <- err }()
	id, _, _ := f.next()
	cancel()
	if err := <-got; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if gone, typ, _ := f.next(); gone != id || typ != wire.FrameType_Close {
		t.Fatalf("the runner sent %v on %d", typ, gone)
	}
	f.frame(id, wire.FrameType_Result, okResult())
	f.conn()
}

// newListener completes one ListenTCP and returns the listener with its id.
func (f *fakeHelper) newListener() (*Listener, uint32) {
	f.t.Helper()
	got := make(chan *Listener, 1)
	go func() {
		ctx, cancel := testCtx()
		defer cancel()
		l, _ := f.c.ListenTCP(ctx, "127.0.0.1:0")
		got <- l
	}()
	id, _, _ := f.next()
	f.frame(id, wire.FrameType_Result, okResult())
	l := <-got
	if l == nil {
		f.t.Fatal("the listen failed")
	}
	return l, id
}

// Every frame below is within the rules and has the runner answer; a helper
// that makes it answer without reading must not fill the runner's memory.
func TestAnswersTowardAPeerThatReadsNothingAreBounded(t *testing.T) {
	for _, closed := range []bool{true, false} {
		t.Run(fmt.Sprintf("listener closed %v", closed), func(t *testing.T) {
			f := newFakeHelper(t)
			f.hello()
			l, lid := f.newListener()
			if closed {
				l.Close()
			}
			conn := uint32(3)
			for range 3 * maxControl {
				select {
				case <-f.c.Done():
					return
				default:
				}
				f.frame(lid, wire.FrameType_Accepted, accepted(conn))
				if !closed { // the queue is full after MaxChannels of these
					f.frame(conn, wire.FrameType_Close, nil)
				}
				conn += 2
				f.c.m.out.mu.Lock()
				n := len(f.c.m.out.frames)
				f.c.m.out.mu.Unlock()
				if n > maxControl {
					t.Fatalf("%d frames queued", n)
				}
			}
			if !closed {
				return // refused connections the peer closed first need no answer
			}
			select {
			case <-f.c.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("the session goes on")
			}
		})
	}
}

// A connection the helper has closed stays the runner's until it is read and
// closed here, and counts until then; what is over the limit is refused, and
// the session, whose helper broke no rule, goes on.
func TestConnectionsKeptAfterTheirCloseAreBounded(t *testing.T) {
	f := newFakeHelper(t)
	f.hello()
	l, lid := f.newListener()
	go func() { _, _ = io.Copy(io.Discard, f.in) }()
	conn := uint32(3)
	give := func() {
		f.frame(lid, wire.FrameType_Accepted, accepted(conn))
		f.frame(conn, wire.FrameType_Data, []byte("x"))
		f.frame(conn, wire.FrameType_Close, nil)
		conn += 2
	}
	for range MaxChannels + 100 {
		give()
	}
	queued := func() int {
		l.mu.Lock()
		defer l.mu.Unlock()
		return len(l.queue)
	}
	last := conn - 2
	until(t, "the frames were not taken", func() bool {
		f.c.m.mu.Lock()
		defer f.c.m.mu.Unlock()
		return f.c.m.peerMax == last && f.c.m.theirs == 0
	})
	if n := queued(); n != MaxChannels {
		t.Fatalf("%d connections kept, want %d", n, MaxChannels)
	}
	if err := f.c.Err(); err != nil {
		t.Fatal(err)
	}
	// Closing them makes room again, and none of the data was lost.
	for range MaxChannels {
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if b, err := io.ReadAll(c); err != nil || string(b) != "x" {
			t.Fatalf("read %q, %v", b, err)
		}
		c.Close()
	}
	give()
	until(t, "no room after all were closed", func() bool { return queued() == 1 })
}

// A channel this end closed counts until its close is written, with the data
// queued before it; what is queued for one the peer closed is dropped.
func TestQueueTowardASlowPeerIsBounded(t *testing.T) {
	f := newFakeHelper(t)
	f.hello()
	c, _ := f.conn()
	d, did := f.conn()
	payload := make([]byte, Window)
	if _, err := c.Write(payload); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if n, _ := f.c.Open(); n != 2 {
		t.Fatalf("%d open, want both: the close is not written", n)
	}
	if _, err := d.Write(payload); err != nil {
		t.Fatal(err)
	}
	f.frame(did, wire.FrameType_Close, nil)
	if _, err := d.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal(err)
	}
	until(t, "data for a channel the peer closed is still queued", func() bool {
		f.c.m.out.mu.Lock()
		defer f.c.m.out.mu.Unlock()
		return !slices.ContainsFunc(f.c.m.out.frames, func(fr outFrame) bool { return fr.id == did && fr.data })
	})
	go func() { _, _ = io.Copy(io.Discard, f.in) }()
	waitIdle(t, f.c)
}

// Connections given before the answer to a listen that then fails are closed.
func TestFailedListenKeepsNoConnection(t *testing.T) {
	f := newFakeHelper(t)
	f.hello()
	got := make(chan error, 1)
	go func() {
		ctx, cancel := testCtx()
		defer cancel()
		_, err := f.c.ListenTCP(ctx, "127.0.0.1:0")
		got <- err
	}()
	id, _, _ := f.next()
	f.frame(id, wire.FrameType_Accepted, accepted(3))
	var no wire.Result
	no.SetDetail([]byte("in use"))
	f.frame(id, wire.FrameType_Result, no.MustAppend(nil))
	if err := <-got; err == nil || err.Error() != "in use" {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, f.in) }()
	waitIdle(t, f.c)
}
