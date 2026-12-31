package directpath

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

func testLogger(t *testing.T) *slog.Logger {
	return slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn}))
}

// hostAddr is an address of this host that may be a candidate. Loopback may
// not, so a host without another one runs none of the socket tests.
func hostAddr(t *testing.T) netip.Addr {
	t.Helper()
	for _, a := range localAddrs(netip.AddrPort{}) {
		if a.Is4() {
			return a
		}
	}
	t.Skip("this host has no global-scope IPv4 address")
	return netip.Addr{}
}

func openSocket(t *testing.T, mode objproto.EndpointMode) *transport.UDPSocket {
	t.Helper()
	u, err := transport.OpenUDPSocket(testLogger(t), netip.AddrPort{}, mode)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	return u
}

func endOf(kind protocol.CandidateKind, aps ...netip.AddrPort) protocol.PathEnd {
	var cs []protocol.PathCandidate
	for _, ap := range aps {
		c, _ := protocol.NewPathCandidate(kind, ap)
		cs = append(cs, c)
	}
	var e protocol.PathEnd
	e.SetCandidates(cs)
	return e
}

func ap(s string) netip.AddrPort { return netip.MustParseAddrPort(s) }

// What an end says of itself: outside addresses first, an interface's own as
// local, and what two observers' answers show about its NAT.
func TestPathEnd(t *testing.T) {
	obs := func(n int) (out []protocol.PathObserver) {
		for i := range n {
			out = append(out, protocol.PathObserver{Token: [16]byte{byte(i + 1)}})
		}
		return
	}
	local := []netip.Addr{netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("2001:db8::5")}
	for _, tc := range []struct {
		name    string
		answers map[objproto.PathToken][]netip.AddrPort
		local   []netip.Addr
		want    string
		ports   protocol.ObservedPorts
	}{
		{"no answer", nil, local, "local 10.0.0.5:7000, local [2001:db8::5]:7000", protocol.ObservedPorts_Unknown},
		{"one NAT, one port", map[objproto.PathToken][]netip.AddrPort{{1}: {ap("192.0.2.1:41")}, {2}: {ap("192.0.2.1:41")}}, local[:1],
			"observed 192.0.2.1:41, local 10.0.0.5:7000", protocol.ObservedPorts_Same},
		{"a port per destination", map[objproto.PathToken][]netip.AddrPort{{1}: {ap("192.0.2.1:41")}, {2}: {ap("192.0.2.1:42")}}, local[:1],
			"observed 192.0.2.1:41, observed 192.0.2.1:42, local 10.0.0.5:7000", protocol.ObservedPorts_Changes},
		{"an observer inside sees the local address", map[objproto.PathToken][]netip.AddrPort{{1}: {ap("10.0.0.5:7000")}, {2}: {ap("192.0.2.1:41")}}, local[:1],
			"observed 192.0.2.1:41, local 10.0.0.5:7000", protocol.ObservedPorts_Unknown},
		{"two families are not two ports", map[objproto.PathToken][]netip.AddrPort{{1}: {ap("192.0.2.1:41"), ap("[2001:db8:1::1]:42")}}, local[:1],
			"observed 192.0.2.1:41, observed [2001:db8:1::1]:42, local 10.0.0.5:7000", protocol.ObservedPorts_Unknown},
	} {
		e := pathEnd(obs(3), tc.answers, tc.local, 7000)
		var got []string
		for _, c := range e.Candidates {
			got = append(got, c.Kind.String()+" "+c.AddrPort().String())
		}
		if s := strings.Join(got, ", "); s != tc.want || e.Ports != tc.ports || e.ObserversAsked != 3 || int(e.ObserversAnswered) != len(tc.answers) {
			t.Errorf("%s: %s, ports %v, %d of %d", tc.name, s, e.Ports, e.ObserversAnswered, e.ObserversAsked)
		}
	}
	// Room is left for what the other end learns.
	var many []netip.Addr
	many4 := map[objproto.PathToken][]netip.AddrPort{}
	for i := range 6 {
		a := netip.AddrFrom4([4]byte{10, 1, 0, byte(i + 1)})
		many = append(many, a)
		many4[objproto.PathToken{1}] = append(many4[objproto.PathToken{1}], netip.AddrPortFrom(netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)}), 9))
	}
	if e := pathEnd(obs(1), many4, many, 7000); len(e.Candidates) != maxObserved+maxLocal {
		t.Errorf("%d candidates", len(e.Candidates))
	}
}

// An observer is asked and believed; one that does not answer costs only its
// share of the wait.
func TestGather(t *testing.T) {
	host := hostAddr(t)
	observer := openSocket(t, objproto.EndpointModeMutual)
	asker := openSocket(t, objproto.EndpointModeClient)
	o := protocol.PathObserver{Port: observer.LocalPort(), Token: [16]byte{1}}
	o.SetHost([]byte(host.String()))
	dead := protocol.PathObserver{Port: 9, Token: [16]byte{2}}
	dead.SetHost([]byte(host.String()))
	observer.ExpectPathChecks(o.Token, objproto.PathCheckConfig{Until: time.Now().Add(time.Minute), Answer: true})

	start := time.Now()
	e := Gather(context.Background(), asker, []protocol.PathObserver{o}, netip.AddrPort{}, false)
	if e.ObserversAnswered != 1 || time.Since(start) > gatherAfterFirst {
		t.Fatalf("%+v after %v", e, time.Since(start))
	}
	found := false
	for _, c := range e.Candidates {
		found = found || c.AddrPort() == netip.AddrPortFrom(host, asker.LocalPort())
	}
	if !found {
		t.Fatalf("its own address is not among %v", e.Candidates)
	}

	start = time.Now()
	e = Gather(context.Background(), asker, []protocol.PathObserver{dead, o}, netip.AddrPort{}, false)
	if d := time.Since(start); e.ObserversAsked != 2 || e.ObserversAnswered != 1 || d > gatherMax {
		t.Fatalf("%+v after %v", e, d)
	}
	start = time.Now()
	e = Gather(context.Background(), asker, []protocol.PathObserver{dead}, netip.AddrPort{}, false)
	if d := time.Since(start); e.ObserversAnswered != 0 || d < gatherMax || d > 2*gatherMax {
		t.Fatalf("%+v after %v", e, d)
	}
	// The server is an observer at the address this end reaches it at over udp,
	// and at the port it names otherwise.
	o.SetHost(nil)
	at := netip.AddrPortFrom(host, observer.LocalPort())
	if e = Gather(context.Background(), asker, []protocol.PathObserver{o}, netip.AddrPortFrom(host, 1), false); e.ObserversAnswered != 1 {
		t.Fatal("the server over ws did not answer")
	}
	o.Port = 1
	if e = Gather(context.Background(), asker, []protocol.PathObserver{o}, at, true); e.ObserversAnswered != 1 {
		t.Fatal("the server over udp did not answer")
	}
}

// Both ends find each other, one of them only through the address it learns.
func TestChecksFindAPath(t *testing.T) {
	host := hostAddr(t)
	client, runner := openSocket(t, objproto.EndpointModeClient), openSocket(t, objproto.EndpointModeMutual)
	token := objproto.PathToken{7}
	at := netip.AddrPortFrom(host, runner.LocalPort())
	// The runner is told an address of the client nothing answers at.
	rc := NewChecks(runner, token, endOf(protocol.CandidateKind_Observed, ap("192.0.2.9:9")), protocol.PathEnd{})
	done := make(chan struct{})
	go func() {
		rc.Run(context.Background(), func() bool { return rc.Heard && len(rc.Paths) > 0 })
		close(done)
	}()
	cc := NewChecks(client, token, endOf(protocol.CandidateKind_Local, at), protocol.PathEnd{})
	p, ok := cc.Find(context.Background())
	if !ok || p.Addr != at || p.Kind != protocol.CandidateKind_Local || p.RTT <= 0 {
		t.Fatalf("%+v %v", p, ok)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the runner did not see both directions")
	}
	if q, _ := rc.Best(); q.Addr != netip.AddrPortFrom(host, client.LocalPort()) || q.Kind != protocol.CandidateKind_Learned {
		t.Fatalf("the runner's: %+v", q)
	}
	if !runner.PathChecked(netip.AddrPortFrom(host, client.LocalPort())) {
		t.Fatal("the runner would refuse the client's key exchange")
	}
}

// S1: however many addresses an end names, and however many it is heard from,
// no more than MaxPathCandidates are sent to.
func TestChecksBoundAddresses(t *testing.T) {
	sock := openSocket(t, objproto.EndpointModeMutual)
	var named []netip.AddrPort
	for i := range 20 {
		named = append(named, netip.AddrPortFrom(netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)}), 9))
	}
	if c := NewChecks(sock, objproto.PathToken{1}, endOf(protocol.CandidateKind_Observed, named...), protocol.PathEnd{}); len(c.order) != protocol.MaxPathCandidates {
		t.Errorf("sends to %d of 20 named", len(c.order))
	}
	c := NewChecks(sock, objproto.PathToken{2}, endOf(protocol.CandidateKind_Observed, named[:3]...), protocol.PathEnd{})
	for _, a := range named {
		c.note(objproto.PathCheckEvent{Peer: a})
	}
	if len(c.order) != protocol.MaxPathCandidates {
		t.Errorf("sends to %d after hearing from 20", len(c.order))
	}
	c.note(objproto.PathCheckEvent{Peer: ap("127.0.0.1:9")})
	for _, o := range c.order {
		if !protocol.UsablePathAddress(o) {
			t.Errorf("sends to %v", o)
		}
	}
	// Its own address, on a network numbered as the other end's is.
	own := endOf(protocol.CandidateKind_Local, named[0])
	if c := NewChecks(sock, objproto.PathToken{3}, endOf(protocol.CandidateKind_Local, named[0], named[1]), own); len(c.order) != 1 || c.order[0] != named[1] {
		t.Errorf("sends to itself: %v", c.order)
	}
}

// S1: at most 15 packets to one address, for no more than 5 s, counted where
// they arrive.
func TestChecksBoundPackets(t *testing.T) {
	host := hostAddr(t)
	sink, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(host, 0)))
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	to := sink.LocalAddr().(*net.UDPAddr).AddrPort()
	sock := openSocket(t, objproto.EndpointModeMutual)
	c := NewChecks(sock, objproto.PathToken{1}, endOf(protocol.CandidateKind_Observed, to), protocol.PathEnd{})
	start := time.Now()
	ran := make(chan time.Duration, 1)
	go func() {
		c.Run(context.Background(), func() bool { return false })
		ran <- time.Since(start)
	}()
	var at []time.Duration
	size := 0
	buf := make([]byte, 2048)
	for {
		sink.SetReadDeadline(start.Add(CheckFor + time.Second)) //nolint:errcheck
		n, _, err := sink.ReadFromUDPAddrPort(buf)
		if err != nil {
			break
		}
		at, size = append(at, time.Since(start)), max(size, n)
	}
	if d := <-ran; d < CheckFor-100*time.Millisecond || d > CheckFor+500*time.Millisecond {
		t.Errorf("ran for %v", d)
	}
	if len(at) > maxChecksPerAddress || len(at) < 10 || size > 64 || at[len(at)-1] > CheckFor+100*time.Millisecond {
		t.Errorf("%d packets of up to %d bytes, at %v", len(at), size, at)
	}
	for i, want := range checkSchedule {
		if d := at[i] - want; d < -20*time.Millisecond || d > 200*time.Millisecond {
			t.Errorf("packet %d at %v, want %v", i, at[i], want)
		}
	}
	// Whatever the schedule says.
	d := NewChecks(sock, objproto.PathToken{2}, endOf(protocol.CandidateKind_Observed, to), protocol.PathEnd{})
	for range 40 {
		d.send(to)
	}
	n := 0
	for {
		sink.SetReadDeadline(time.Now().Add(300 * time.Millisecond)) //nolint:errcheck
		if _, _, err := sink.ReadFromUDPAddrPort(buf); err != nil {
			break
		}
		n++
	}
	if n != maxChecksPerAddress {
		t.Errorf("%d packets of 40 asked for, want %d", n, maxChecksPerAddress)
	}
}

// The socket is opened when first asked for, stays while it is in use, and
// closes when it has been idle; the next use opens another.
func TestSocketClosesWhenIdle(t *testing.T) {
	opened := 0
	s := &Socket{Mode: objproto.EndpointModeMutual, Logger: testLogger(t), Idle: 300 * time.Millisecond, OnOpen: func(*transport.UDPSocket) { opened++ }}
	defer s.Close()
	if opened != 0 {
		t.Fatal("opened before use")
	}
	u, release, err := s.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	again, releaseAgain, _ := s.Acquire()
	if again != u || opened != 1 {
		t.Fatal("a second use opened another socket")
	}
	releaseAgain()
	releaseAgain() // twice is once
	select {
	case <-u.Done():
		t.Fatal("closed while in use")
	case <-time.After(800 * time.Millisecond):
	}
	release()
	select {
	case <-u.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("not closed though idle")
	}
	v, release, err := s.Acquire()
	if err != nil || v == u {
		t.Fatalf("%v, the same socket: %v", err, v == u)
	}
	release()
	s.Close()
	select {
	case <-v.Done():
	default:
		t.Fatal("Close left it open")
	}
	if _, _, err := s.Acquire(); err == nil {
		t.Fatal("opened after Close")
	}
}

func TestExplain(t *testing.T) {
	ours := endOf(protocol.CandidateKind_Local, ap("10.0.0.1:1"), ap("10.0.0.2:1"))
	ours.ObserversAsked, ours.ObserversAnswered = 2, 1
	theirs := endOf(protocol.CandidateKind_Observed, ap("192.0.2.1:1"))
	theirs.ObserversAsked, theirs.ObserversAnswered, theirs.Ports = 2, 2, protocol.ObservedPorts_Changes
	want := "tried 2 of ours x 1 of theirs (2 local x 1 observed); 1 of 2 observers answered this end; the runner's port changes per destination"
	if got := Explain(ours, theirs); got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
	if got := Explain(protocol.PathEnd{}, protocol.PathEnd{}); !strings.Contains(got, "this end had no observer") {
		t.Error(got)
	}
}
