package iplink

import (
	"context"
	"errors"
	"math/rand"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// path carries one end's datagrams to the other: conn is what the sender's
// connection says it takes, narrow the longest packet that arrives, lose one in
// how many vanishes whatever its size.
type path struct {
	conn, narrow, lose atomic.Int64
	held               chan *protocol.ForwardDatagram // with a capacity: that many stay behind until more come
	to                 *Link
	controls           atomic.Int64
}

func (p *path) MaxDatagramSize() int { return int(p.conn.Load()) + datagramOverhead }
func (p *path) SendDatagram(b []byte) error {
	if len(b) > p.MaxDatagramSize() {
		return trsf.ErrDatagramTooLarge
	}
	var dg protocol.ForwardDatagram
	if err := dg.DecodeExact(append([]byte(nil), b[1:]...)); err != nil {
		return err
	}
	if dg.FlowId == uint32(protocol.IpLinkFlow_Control) {
		p.controls.Add(1)
	}
	if int64(len(dg.Payload)) > p.narrow.Load() {
		return nil
	}
	if n := p.lose.Load(); n > 0 && rand.Int63n(n) == 0 {
		return nil
	}
	next := &dg
	if p.held != nil {
		p.held <- next
		if len(p.held) < cap(p.held) {
			return nil
		}
		next = <-p.held
	}
	go func() { _ = p.to.Deliver(next) }()
	return nil
}

type end struct {
	l   *Link
	dev *fakeDevice
	out *path
}

// pair joins two links, each end's device taking every packet.
func pair(t *testing.T, limit int64) (a, b end) {
	t.Helper()
	for _, e := range []*end{&a, &b} {
		e.dev, e.out = newFakeDevice(), &path{}
		e.out.conn.Store(limit)
		e.out.narrow.Store(limit)
		e.l = NewLink(7, e.dev, e.out, func(string) {})
		e.l.times = followTimes{tick: 5 * time.Millisecond, retry: time.Millisecond, answer: 100 * time.Millisecond, repeat: 10 * time.Millisecond, again: 50 * time.Millisecond}
	}
	a.out.to, b.out.to = b.l, a.l
	for _, e := range []end{a, b} {
		go func() { _ = e.l.Run(context.Background()) }()
		go func() {
			for {
				select {
				case <-e.dev.out:
				case <-e.dev.done:
					return
				}
			}
		}()
		t.Cleanup(func() { _ = e.l.Close() })
	}
	return a, b
}

// busy sends full packets from e until the test ends.
func (e end) busy() {
	go func() {
		for {
			select {
			case e.dev.in <- make([]byte, max(int(e.dev.mtu.Load()), protocol.IpLinkBaseMTU)):
				time.Sleep(time.Millisecond)
			case <-e.dev.done:
				return
			}
		}
	}()
}

func near(got *atomic.Int64, want int64) func() bool {
	return func() bool { n := got.Load(); return n <= want && n > want-searchStep }
}

// One end starts and the other joins in, each up to its own direction's limit.
// The narrow part may be out of the connection's sight, as splice's second one is.
func TestFollowRisesToWhatArrives(t *testing.T) {
	a, b := pair(t, 1409)
	b.out.conn.Store(16000)
	b.out.narrow.Store(1300)
	a.l.FollowPath()
	waitFor(t, near(&a.dev.mtu, 1409))
	waitFor(t, near(&b.dev.mtu, 1300))
}

// The log has where a search ended and why the size fell, not the steps.
func TestFollowLogsWhereItSettles(t *testing.T) {
	a, _ := pair(t, 1409)
	said := make(chan string, 8)
	a.l.log = func(s string) { said <- s }
	a.out.narrow.Store(1300)
	a.l.FollowPath()
	first := <-said
	a.busy()
	a.out.narrow.Store(1100)
	if fall := <-said; !strings.HasPrefix(first, "ip link: fake0 mtu 1100 -> 1") || fall != "ip link: fake0 mtu "+first[len(first)-4:]+" -> 1100: longer packets stopped arriving" {
		t.Fatalf("log = %q, then %q", first, fall)
	}
}

func TestFollowFallsWhenThePathNarrows(t *testing.T) {
	a, _ := pair(t, 1409)
	a.l.FollowPath()
	waitFor(t, near(&a.dev.mtu, 1409))
	a.busy()
	a.out.narrow.Store(1200) // the connection still says 1409
	waitFor(t, near(&a.dev.mtu, 1200))
	a.out.narrow.Store(1409)
	waitFor(t, near(&a.dev.mtu, 1409))
	a.out.conn.Store(1150) // and now the connection knows
	waitFor(t, near(&a.dev.mtu, 1150))
	a.out.conn.Store(1409)
	waitFor(t, near(&a.dev.mtu, 1409))
}

// A queue that gives up one datagram for each one put on it holds a question
// back; the size still falls.
func TestFollowFallsBehindAStandingQueue(t *testing.T) {
	a, _ := pair(t, 1409)
	a.out.held = make(chan *protocol.ForwardDatagram, 6)
	a.l.times.repeat, a.l.times.answer = time.Millisecond, 40*time.Millisecond
	a.l.FollowPath()
	waitFor(t, near(&a.dev.mtu, 1409))
	a.dev.in <- make([]byte, 1400) // one packet: tcp waiting out its timer sends no more
	a.out.narrow.Store(1200)
	waitFor(t, near(&a.dev.mtu, 1200))
}

// Loss that does not depend on size is not a narrow path.
func TestFollowKeepsItsSizeUnderLoss(t *testing.T) {
	a, _ := pair(t, 1409)
	a.l.FollowPath()
	waitFor(t, near(&a.dev.mtu, 1409))
	a.busy()
	a.out.lose.Store(3)
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if n := a.dev.mtu.Load(); n < 1400 {
			t.Fatalf("mtu fell to %d", n)
		}
	}
}

// An idle link asks nothing once it has its answer, and an end that nobody
// speaks to first sends nothing at all.
func TestFollowIsSilentWhenIdle(t *testing.T) {
	a, b := pair(t, 1409)
	a.busy()
	time.Sleep(50 * time.Millisecond)
	if n := a.out.controls.Load() + b.out.controls.Load(); n != 0 || a.dev.mtu.Load() != 0 {
		t.Fatalf("%d control datagrams, mtu set to %d, on a link of fixed mtu", n, a.dev.mtu.Load())
	}
	_ = a.l.Close()

	a, b = pair(t, 1409)
	a.l.FollowPath()
	waitFor(t, near(&a.dev.mtu, 1409))
	waitFor(t, near(&b.dev.mtu, 1409))
	time.Sleep(20 * time.Millisecond)
	before := a.out.controls.Load() + b.out.controls.Load()
	time.Sleep(100 * time.Millisecond)
	if n := a.out.controls.Load() + b.out.controls.Load() - before; n != 0 {
		t.Fatalf("%d control datagrams on an idle link", n)
	}
}

func TestFollowStopsWhenTheDeviceRefuses(t *testing.T) {
	a, b := pair(t, 1409)
	said := make(chan string, 8)
	a.l.log = func(s string) { said <- s }
	a.dev.mtuErr = errors.New("EPERM")
	a.l.FollowPath()
	waitFor(t, near(&b.dev.mtu, 1409)) // the other direction does not depend on it
	if s := <-said; s != "ip link: fake0 stays at mtu 1100: EPERM" {
		t.Fatalf("log = %q", s)
	}
}

// Only the packet flow is for the device: not the ends' own questions, and not a
// flow this build does not know.
func TestDeliverKeepsOtherFlowsFromTheDevice(t *testing.T) {
	dev := newFakeDevice()
	l := NewLink(7, dev, &fakeSender{max: 1170}, func(string) {})
	defer l.Close()
	ask := protocol.IpLinkControl{Kind: protocol.IpLinkControlKind_Ask, Round: 1}
	for flow, payload := range map[uint32][]byte{uint32(protocol.IpLinkFlow_Control): ask.MustAppend(nil), 9: []byte("x")} {
		if err := l.Deliver(&protocol.ForwardDatagram{FlowId: flow, Payload: payload}); err != nil || len(dev.out) != 0 {
			t.Fatalf("flow %d: err %v, %d packets on the device", flow, err, len(dev.out))
		}
	}
}
