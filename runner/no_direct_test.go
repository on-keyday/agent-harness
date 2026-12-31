package runner

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// A client that knows this runner's address can dial it with a grant the server
// made for forwarded. What no-direct refuses is the connection, not only the
// request for one: only a connection from the server's address is forwarded.
func TestNoDirectRefusesAClientsOwnConnection(t *testing.T) {
	for _, tc := range []struct {
		p          protocol.DataRoutePolicy
		fromServer bool
		want       protocol.PskAuthStatus
		direct     bool
	}{
		{protocol.DataRoutesNoDirect, false, protocol.PskAuthStatus_NotPermitted, true},
		{protocol.DataRoutesNoDirect, true, protocol.PskAuthStatus_Ok, false},
		{protocol.DataRoutesAny, false, protocol.PskAuthStatus_Ok, true},
	} {
		t.Run(fmt.Sprintf("%v server=%v", tc.p, tc.fromServer), func(t *testing.T) {
			s, _ := routesSession(tc.p)
			g := liveGrant(5)
			s.ensureGrants().Insert(g, 0x20, 0)
			got := dialWithGrant(t, s, g, tc.fromServer)
			if got != tc.want {
				t.Fatalf("answered %v, want %v", got, tc.want)
			}
			s.Grants.mu.Lock()
			defer s.Grants.mu.Unlock()
			if e := s.Grants.entries[g.GrantId]; e != nil && e.direct != tc.direct {
				t.Errorf("the grant is marked direct=%v", e.direct)
			}
		})
	}
}

// slowSender is a server connection whose sends take a while.
type slowSender struct{ *mockSender }

func (s slowSender) Send(b []byte) error {
	time.Sleep(3 * time.Second)
	return s.mockSender.Send(b)
}

// The client hears that its forward did not come up before the server does: on
// forwarded the server then takes the client's path away, and the answer with it.
func TestTheClientHearsOfARefusedForwardFirst(t *testing.T) {
	s, ms := routesSession(protocol.DataRoutesAny)
	s.Sender = slowSender{ms}
	g := forwardGrant(5, 11) // for a task this runner does not have
	s.ensureGrants().Insert(g, 0x20, 0)
	began := time.Now()
	if st := dialWithGrant(t, s, g, true); st != protocol.PskAuthStatus_NotPermitted {
		t.Fatalf("answered %v", st)
	}
	if d := time.Since(began); d > 2*time.Second {
		t.Fatalf("answered after %v, when the server had been told", d)
	}
}

// dialWithGrant connects to a runner holding s over udp, redeems g, and returns
// the runner's answer. fromServer makes the dialing address the server's.
func dialWithGrant(t *testing.T, s *Session, g protocol.DataPlaneGrant, fromServer bool) protocol.PskAuthStatus {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	l, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.LocalAddr().String()
	l.Close()
	var ref atomic.Pointer[Session]
	ref.Store(s)
	ep, _, _, err := buildListenEndpoint(ListenConfig{UDPListen: addr, Config: Config{Logger: slog.Default()}}, connauth.WebSocketPath)
	if err != nil {
		t.Fatal(err)
	}
	peer.StartEndpointMaintenance(ep)
	accepted := ep.GetNewActiveConnectionChannel()
	go func() {
		conn, ok := <-accepted
		if !ok {
			return
		}
		if fromServer {
			s.ServerCID = conn.ConnectionID()
		}
		handleAcceptedConn(ctx, Config{}, &ref, nil, ep, peer.WrapAcceptedConn(ctx, conn, peer.DialConfig{}))
	}()

	cid, err := objproto.ParseConnectionID("udp:"+addr+"-*", objproto.ParseOption_AllowRandomID)
	if err != nil {
		t.Fatal(err)
	}
	cep, err := connauth.BuildClientEndpoint(cid)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := peer.Dial(ctx, cep, cid, peer.DialConfig{CreatesServerInitiatedStreams: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pc.Close)
	answers := make(chan protocol.PskAuthStatus, 1)
	pc.SetOnControl(func(kind appwire.AppKind, payload []byte) {
		var r protocol.PskAuthResponse
		if _, err := r.Decode(payload); kind == appwire.AppKind_PskAuth && err == nil {
			select {
			case answers <- r.Status:
			default:
			}
		}
	})
	pc.Start(ctx)
	if _, _, err := pc.Connection().SendMessage(boundDataPlaneHello(t, g.GrantId, 7, pc.Connection().GetTranscript())); err != nil {
		t.Fatal(err)
	}
	select {
	case st := <-answers:
		return st
	case <-ctx.Done():
		t.Fatal("no answer")
		return 0
	}
}
