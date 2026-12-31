package runner

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/directpath"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

// directRig is a session with a direct route, and a udp socket elsewhere on
// this host that counts what it is sent.
type directRig struct {
	sess *Session
	ms   *mockSender
	ctx  context.Context
	host netip.Addr
	sink *net.UDPConn
	slot uint16
}

func newDirectRig(t *testing.T, p protocol.DataRoutePolicy) *directRig {
	t.Helper()
	// Any address but loopback, which is never a candidate; nothing is sent.
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		t.Skipf("this host has no route to be reached by: %v", err)
	}
	host := c.LocalAddr().(*net.UDPAddr).AddrPort().Addr()
	c.Close()
	sink, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(host, 0)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); sink.Close() })
	r := &directRig{ms: &mockSender{}, ctx: ctx, host: host, sink: sink, slot: 100}
	r.sess = &Session{Sender: r.ms, ServerCID: testServerCID(7), rootsState: NewRootsState(RootsConfig{DataRoutes: p}, 1)}
	return r
}

// packets is how many arrive at the sink within d.
func (r *directRig) packets(d time.Duration) int {
	n, buf := 0, make([]byte, 2048)
	for end := time.Now().Add(d); ; n++ {
		r.sink.SetReadDeadline(end) //nolint:errcheck
		if _, _, err := r.sink.ReadFromUDPAddrPort(buf); err != nil {
			return n
		}
	}
}

func (r *directRig) at() netip.AddrPort { return r.sink.LocalAddr().(*net.UDPAddr).AddrPort() }

func (r *directRig) gather(attempt byte, observers ...protocol.PathObserver) {
	g := protocol.GatherCandidatesRequest{Attempt: [16]byte{attempt}}
	g.SetObservers(observers)
	r.sess.handleGatherCandidates(r.ctx, g)
}

// authorize asks for a grant with an offer that names to, and returns the
// answer and the slot.
func (r *directRig) authorize(t *testing.T, attempt byte, to netip.AddrPort) (protocol.AuthorizeDataPlaneResponse, uint16) {
	t.Helper()
	r.slot++
	req := protocol.AuthorizeDataPlaneRequest{SlotId: r.slot, Grant: liveGrant(byte(r.slot))}
	offer := protocol.DirectOffer{Attempt: [16]byte{attempt}}
	if c, ok := protocol.NewPathCandidate(protocol.CandidateKind_Observed, to); ok {
		offer.End.SetCandidates([]protocol.PathCandidate{c})
	}
	req.SetDirectOfferPresent(true)
	req.SetDirectOffer(offer)
	got := make(chan protocol.AuthorizeDataPlaneResponse, 1)
	go r.sess.handleAuthorizeDirect(r.ctx, req, func(a protocol.AuthorizeDataPlaneResponse) error { got <- a; return nil })
	select {
	case a := <-got:
		return a, req.SlotId
	case <-time.After(3 * time.Second):
		t.Fatal("no answer")
		return protocol.AuthorizeDataPlaneResponse{}, 0
	}
}

func (r *directRig) running() int {
	r.sess.direct.mu.Lock()
	defer r.sess.direct.mu.Unlock()
	return r.sess.direct.running
}

// S1: no-direct refuses before the first packet: the observer hears nothing,
// the client's addresses hear nothing, and no socket is opened. `any` is the
// control.
func TestNoDirectSendsNothing(t *testing.T) {
	for _, tc := range []struct {
		p     protocol.DataRoutePolicy
		sends bool
	}{{protocol.DataRoutesNoDirect, false}, {protocol.DataRoutesAny, true}, {protocol.DataRoutesNoSplice, true}} {
		t.Run(tc.p.String(), func(t *testing.T) {
			r := newDirectRig(t, tc.p)
			o := protocol.PathObserver{Port: r.at().Port(), Token: [16]byte{1}}
			o.SetHost([]byte(r.host.String()))
			r.gather(1, o)
			if n := r.packets(200 * time.Millisecond); (n > 0) != tc.sends {
				t.Errorf("%d packets to the observer", n)
			}
			// Even where the gather was let through and the setting came after.
			a, _ := r.authorize(t, 1, r.at())
			c := protocol.CheckPathsRequest{RequestId: 5, Offer: protocol.DirectOffer{Attempt: [16]byte{2}}}
			r.sess.handleCheckPaths(r.ctx, c)
			if tc.sends {
				if a.Status != protocol.AuthorizeDataPlaneStatus_OkDirect || a.Direct() == nil || a.Direct().IsZero() || len(a.Direct().End.Candidates) == 0 {
					t.Fatalf("%+v", a)
				}
			} else if a.Status != protocol.AuthorizeDataPlaneStatus_RouteRefused || r.sess.direct != nil {
				t.Fatalf("%v, socket %v", a.Status, r.sess.direct)
			}
			if n := r.packets(200 * time.Millisecond); (n > 0) != tc.sends {
				t.Errorf("%d packets to the client's address", n)
			}
		})
	}
	t.Run("set between the two", func(t *testing.T) {
		r := newDirectRig(t, protocol.DataRoutesAny)
		r.gather(1)
		r.sess.rootsState.Store(RootsConfig{DataRoutes: protocol.DataRoutesNoDirect})
		if a, _ := r.authorize(t, 1, r.at()); a.Status != protocol.AuthorizeDataPlaneStatus_RouteRefused || r.packets(200*time.Millisecond) != 0 {
			t.Fatalf("%v", a.Status)
		}
	})
}

// S1: four attempts at once; a fifth is refused and sends nothing, and there is
// room again when the connection of one has arrived. An attempt is good once.
func TestDirectAttemptsAtOnce(t *testing.T) {
	r := newDirectRig(t, protocol.DataRoutesAny)
	for i := range byte(6) {
		r.gather(i + 1)
	}
	var slots []uint16
	for i := range byte(maxDirectAttempts) {
		a, slot := r.authorize(t, i+1, netip.AddrPortFrom(netip.MustParseAddr("192.0.2.1"), 9))
		if a.Status != protocol.AuthorizeDataPlaneStatus_OkDirect {
			t.Fatalf("attempt %d: %v", i, a.Status)
		}
		slots = append(slots, slot)
	}
	if a, _ := r.authorize(t, 5, r.at()); a.Status != protocol.AuthorizeDataPlaneStatus_TooManyAttempts || r.packets(200*time.Millisecond) != 0 {
		t.Fatalf("a fifth: %v", a.Status)
	}
	r.sess.direct.arrived(slots[0])
	for end := time.Now().Add(2 * time.Second); r.running() == maxDirectAttempts; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the attempt whose connection arrived goes on")
		}
	}
	if a, _ := r.authorize(t, 6, r.at()); a.Status != protocol.AuthorizeDataPlaneStatus_OkDirect {
		t.Fatalf("with room again: %v", a.Status)
	}
	for _, spent := range []byte{1, 99} {
		if a, _ := r.authorize(t, spent, r.at()); a.Status != protocol.AuthorizeDataPlaneStatus_UnknownAttempt {
			t.Fatalf("attempt %d: %v", spent, a.Status)
		}
	}
}

func (r *directRig) dialer(t *testing.T) *transport.UDPSocket {
	t.Helper()
	u, err := transport.OpenUDPSocket(r.sess.logger(), netip.AddrPort{}, objproto.EndpointModeClient)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	return u
}

// S2: a key exchange from an address that took part in no check is dropped, a
// check with another token gets no answer, and after a check with the attempt's
// token both succeed.
func TestDirectSocketTakesOnlyCheckedAddresses(t *testing.T) {
	r := newDirectRig(t, protocol.DataRoutesAny)
	r.gather(1)
	a, slot := r.authorize(t, 1, r.at())
	if a.Direct() == nil {
		t.Fatalf("%v", a.Status)
	}
	var to netip.AddrPort
	for _, c := range a.Direct().End.Candidates {
		if c.AddrPort().Addr() == r.host {
			to = c.AddrPort()
		}
	}
	dial := func(u *transport.UDPSocket) error {
		ctx, cancel := context.WithTimeout(r.ctx, time.Second)
		defer cancel()
		pc, err := peer.Dial(ctx, u, objproto.NewConnectionID("udp", to, slot), peer.DialConfig{})
		if err == nil {
			t.Cleanup(pc.Close)
		}
		return err
	}
	check := func(u *transport.UDPSocket, token objproto.PathToken) bool {
		events := make(chan objproto.PathCheckEvent, 8)
		u.ExpectPathChecks(token, objproto.PathCheckConfig{Until: time.Now().Add(time.Minute), Events: events})
		if err := u.SendPathCheck(to, token); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-events:
			return ev.Response
		case <-time.After(300 * time.Millisecond):
			return false
		}
	}
	u := r.dialer(t)
	if check(u, objproto.PathToken{0xbb}) {
		t.Error("a check with an unknown token was answered")
	}
	if err := dial(u); err == nil {
		t.Error("a key exchange without a check was taken")
	}
	v := r.dialer(t)
	if !check(v, a.Direct().Token) {
		t.Fatal("a check with the attempt's token was not answered")
	}
	if err := dial(v); err != nil {
		t.Fatalf("after a check: %v", err)
	}
	if err := dial(r.dialer(t)); err == nil {
		t.Error("another address was let in by it")
	}
	for end := time.Now().Add(2 * time.Second); r.running() > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the checks go on though the connection is there")
		}
	}
}

// What a connection on the direct socket may say first is a grant; a greeting
// would make its sender this runner's server.
func TestDirectSocketServesGrantsOnly(t *testing.T) {
	r := newDirectRig(t, protocol.DataRoutesAny)
	r.gather(1)
	a, slot := r.authorize(t, 1, r.at())
	u := r.dialer(t)
	checks := directpath.NewChecks(u, a.Direct().Token, a.Direct().End, protocol.PathEnd{})
	p, ok := checks.Find(r.ctx)
	if !ok {
		t.Fatal("no path on one host")
	}
	pc, err := peer.Dial(r.ctx, u, objproto.NewConnectionID("udp", p.Addr, slot), peer.DialConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	pc.Start(r.ctx)
	if _, _, err := pc.Connection().SendMessage((&protocol.DialGreeting{Version: 1}).MustAppend([]byte{byte(appwire.AppKind_DialGreeting)})); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pc.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a connection that opened with a greeting was kept")
	}
}

// check_paths answers with this end's addresses, looks for the way, and leaves
// no grant behind.
func TestCheckPaths(t *testing.T) {
	r := newDirectRig(t, protocol.DataRoutesAny)
	r.gather(1)
	c := protocol.CheckPathsRequest{RequestId: 5, Offer: protocol.DirectOffer{Attempt: [16]byte{1}}}
	pcand, _ := protocol.NewPathCandidate(protocol.CandidateKind_Local, r.at())
	c.Offer.End.SetCandidates([]protocol.PathCandidate{pcand})
	go r.sess.handleCheckPaths(r.ctx, c)
	if r.packets(400*time.Millisecond) == 0 {
		t.Error("nothing was sent to the client's address")
	}
	r.ms.mu.Lock()
	defer r.ms.mu.Unlock()
	var m protocol.RunnerMessage
	if len(r.ms.sent) != 1 || m.DecodeExact(r.ms.sent[0][1:]) != nil {
		t.Fatalf("%d messages", len(r.ms.sent))
	}
	if a := m.CheckPathsResponse(); a == nil || a.RequestId != 5 || a.Status != protocol.AuthorizeDataPlaneStatus_OkDirect || a.Direct().IsZero() {
		t.Fatalf("%+v", a)
	}
	if r.sess.Grants != nil && len(r.sess.Grants.entries) != 0 {
		t.Error("a grant was made")
	}
}

// A runner observes only when its roots file names an address and it listens on
// udp; and the server is told the same.
func TestObserverIsOptIn(t *testing.T) {
	for _, tc := range []struct {
		name     string
		observer string
		listens  bool
		want     bool
	}{{"named", "out.example:8540", true, true}, {"not named", "", true, false}, {"does not listen", "out.example:8540", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newDirectRig(t, protocol.DataRoutesAny)
			ep := r.dialer(t)
			r.sess.Endpoint, r.sess.udpEndpoint = ep, tc.listens
			state := NewRootsState(RootsConfig{Observer: tc.observer}, 1)
			r.sess.rootsState = state
			e := protocol.ExpectPathChecksRequest{ForMs: 5000}
			e.SetTokens([]protocol.PathTokenValue{{Token: [16]byte{4}}})
			r.sess.handleExpectPathChecks(e)
			end := directpath.Gather(r.ctx, r.dialer(t), []protocol.PathObserver{{Port: ep.LocalPort(), Token: [16]byte{4}}}, netip.AddrPortFrom(r.host, 1), false)
			if (end.ObserversAnswered == 1) != tc.want {
				t.Errorf("%d answered", end.ObserversAnswered)
			}
			reg := NewTaskRegistry()
			reg.setSender(r.ms)
			reg.markHelloSeen(r.ms)
			ReportDirectSocket(Config{Tasks: reg, RootsState: state}, tc.listens)
			var m protocol.RunnerMessage
			if len(r.ms.sent) != 1 || m.DecodeExact(r.ms.sent[0][1:]) != nil || m.DirectSocket() == nil {
				t.Fatal("the server was not told of the direct socket")
			}
			if got := string(m.DirectSocket().Observer); (got == "out.example:8540") != tc.want || !tc.want && got != "" {
				t.Errorf("observer %q", got)
			}
		})
	}
}

func TestRootsFileObserver(t *testing.T) {
	file := func(o string) []byte {
		return []byte(`{"roots": [{"path": "/r"}], "observer": "` + o + `"}`)
	}
	c, err := ParseRootsConfig(file("out.example:8540"))
	if err != nil || c.Observer != "out.example:8540" {
		t.Fatalf("%v %q", err, c.Observer)
	}
	// An edit writes the file back from what was read.
	if back, err := ParseRootsConfig(MarshalRootsConfig(c)); err != nil || back.Observer != c.Observer {
		t.Fatalf("%v %q", err, back.Observer)
	}
	if strings.Contains(string(MarshalRootsConfig(RootsConfig{Roots: c.Roots})), "observer") {
		t.Error("an observer nobody named was written")
	}
	for _, bad := range []string{"out.example", "0.0.0.0:8540", "out.example:0"} {
		if _, err := ParseRootsConfig(file(bad)); err == nil || !strings.Contains(err.Error(), "observer") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
