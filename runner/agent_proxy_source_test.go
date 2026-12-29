package runner

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

func TestAgentProxySourceAllowed(t *testing.T) {
	cases := []struct {
		addr string
		want bool
	}{
		{"127.0.0.1:55001", true},
		{"127.0.0.2:55001", true},
		{"[::1]:55001", true},
		{"[::ffff:127.0.0.1]:55001", true},
		{"192.0.2.14:55001", false},
		{"[2001:db8::1]:55001", false},
		{"[::ffff:192.0.2.14]:55001", false},
	}
	for _, c := range cases {
		cid := objproto.NewConnectionID("ws", netip.MustParseAddrPort(c.addr), 7)
		if got := agentProxySourceAllowed(cid); got != c.want {
			t.Errorf("agentProxySourceAllowed(%s) = %v; want %v", c.addr, got, c.want)
		}
	}
}

func TestCheckProxyViaDialsLoopback(t *testing.T) {
	ok := []string{
		"ws:0.0.0.0:8540-*",
		"ws::8540-*",
		"ws:[::]:8540-*",
		"ws:127.0.0.1:8540-*",
		"ws:[::1]:8540-*",
		"ws:localhost:8540-*",
		"udp::8541-*",
		"udp:0.0.0.0:8541-*",
	}
	for _, via := range ok {
		if err := checkProxyViaDialsLoopback(via); err != nil {
			t.Errorf("checkProxyViaDialsLoopback(%q) = %v; want nil", via, err)
		}
	}
	bad := []string{
		"ws:192.0.2.14:8540-*",
		"ws:[fe80::1]:8540-*",
		"ws:no-such-host.invalid:8540-*",
		"udp:192.0.2.14:8541-*",
	}
	for _, via := range bad {
		if err := checkProxyViaDialsLoopback(via); err == nil {
			t.Errorf("checkProxyViaDialsLoopback(%q) = nil; want an error", via)
		}
	}
}

func TestDeriveProxyVia(t *testing.T) {
	cases := []struct {
		ws, udp, want string
	}{
		{"0.0.0.0:8540", "", "ws:0.0.0.0:8540-*"},
		{"0.0.0.0:8540", "192.0.2.14:8541", "ws:0.0.0.0:8540-*"},
		{"", "127.0.0.1:8541", "udp:127.0.0.1:8541-*"},
		{"", ":8541", "udp::8541-*"},
	}
	for _, c := range cases {
		if got := deriveProxyVia(ListenConfig{WSListen: c.ws, UDPListen: c.udp}); got != c.want {
			t.Errorf("deriveProxyVia(ws=%q udp=%q) = %q; want %q", c.ws, c.udp, got, c.want)
		}
	}
}

// TestListenRefusesNonLoopbackUDPOnlyAddr: the UDP leg binds the host it is
// given, so a UDP-only runner on a non-loopback host is refused like a WS one.
func TestListenRefusesNonLoopbackUDPOnlyAddr(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := ListenAndServe(ctx, ListenConfig{
		Config: Config{
			AllowedRoots: []string{t.TempDir()},
			MaxTasks:     1,
			Hostname:     "test-runner",
		},
		UDPListen: "192.0.2.14:18548",
	})
	if err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("ListenAndServe = %v; want a startup error naming loopback", err)
	}
}

func TestUDPListenAddrKeepsTheHost(t *testing.T) {
	cases := map[string]string{
		":8541":          "invalid AddrPort", // zero Addr: every interface
		"0.0.0.0:8541":   "0.0.0.0:8541",
		"[::]:8541":      "[::]:8541",
		"127.0.0.1:8541": "127.0.0.1:8541",
	}
	for in, want := range cases {
		got, err := connauth.UDPListenAddr(in)
		if err != nil {
			t.Errorf("UDPListenAddr(%q): %v", in, err)
			continue
		}
		if got.Addr().IsValid() || want != "invalid AddrPort" {
			if got.String() != want {
				t.Errorf("UDPListenAddr(%q) = %v; want %s", in, got, want)
			}
		} else if got.Port() != 8541 {
			t.Errorf("UDPListenAddr(%q) = %v; want port 8541 on the zero Addr", in, got)
		}
	}
}

// TestListenRefusesNonLoopbackProxyAddr: a --listen whose host is neither
// unspecified nor loopback makes the runner's own agents dial the proxy from a
// non-loopback address, which the proxy refuses. ListenAndServe must say so at
// startup instead of starting a runner whose agents cannot reach the server.
func TestListenRefusesNonLoopbackProxyAddr(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := ListenAndServe(ctx, ListenConfig{
		Config: Config{
			AllowedRoots: []string{t.TempDir()},
			MaxTasks:     1,
			Hostname:     "test-runner",
		},
		WSListen: "192.0.2.14:18547",
	})
	if err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("ListenAndServe = %v; want a startup error naming loopback", err)
	}
}

// nonLoopbackLocalIPv4 returns one of this host's own non-loopback IPv4
// addresses, or "" when it has none.
func nonLoopbackLocalIPv4(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatalf("InterfaceAddrs: %v", err)
	}
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip4 := ipn.IP.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
			continue
		}
		return ip4.String()
	}
	return ""
}

// sendProxyRequest dials the runner at host:port, sends a ProxyRequest and
// reports the EstablishResponse status, or ok=false if none arrives within wait.
func sendProxyRequest(t *testing.T, ctx context.Context, host string, port uint16, wait time.Duration) (status protocol.ProxyEstablishStatus, ok bool) {
	t.Helper()
	cid, err := objproto.ParseConnectionID(fmt.Sprintf("ws:%s:%d-*", host, port), objproto.ParseOption_AllowRandomID)
	if err != nil {
		t.Fatalf("parse CID: %v", err)
	}
	ep, err := connauth.BuildClientEndpoint(cid, nil)
	if err != nil {
		t.Fatalf("BuildClientEndpoint: %v", err)
	}
	pc, err := peer.Dial(ctx, ep, cid, peer.DialConfig{})
	if err != nil {
		t.Fatalf("dial %s: %v", host, err)
	}
	defer pc.Close()
	respCh := make(chan protocol.ProxyEstablishStatus, 1)
	pc.SetOnControl(func(kind appwire.AppKind, payload []byte) {
		if kind != appwire.AppKind_AgentProxyControl {
			return
		}
		var env protocol.ProxyControl
		if _, err := env.Decode(payload); err != nil || env.Kind != protocol.ProxyControlKind_EstablishResponse {
			return
		}
		if r := env.EstablishResponse(); r != nil {
			select {
			case respCh <- r.Status:
			default:
			}
		}
	})
	pc.Start(ctx)
	var req protocol.ProxyControl
	req.Kind = protocol.ProxyControlKind_Request
	req.SetRequest(protocol.ProxyRequest{})
	if _, _, err := pc.Connection().SendMessage(req.MustAppend([]byte{byte(appwire.AppKind_AgentProxyControl)})); err != nil {
		t.Fatalf("send ProxyRequest: %v", err)
	}
	select {
	case s := <-respCh:
		return s, true
	case <-time.After(wait):
		return 0, false
	}
}

// TestListenAgentProxyAnswersOnlyLoopback drives a real listening runner from
// two source addresses of the same host: loopback is answered (no server is
// connected, so ServerNotConnected), the host's own non-loopback address is
// not answered at all.
func TestListenAgentProxyAnswersOnlyLoopback(t *testing.T) {
	lan := nonLoopbackLocalIPv4(t)
	if lan == "" {
		t.Skip("host has no non-loopback IPv4 address to dial from")
	}
	port := freePort(t, "tcp")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listenDone := make(chan error, 1)
	go func() {
		listenDone <- ListenAndServe(ctx, ListenConfig{
			Config: Config{
				AllowedRoots: []string{t.TempDir()},
				MaxTasks:     1,
				Hostname:     "test-runner",
			},
			WSListen: fmt.Sprintf("0.0.0.0:%d", port),
		})
	}()
	time.Sleep(200 * time.Millisecond) // bind

	if s, ok := sendProxyRequest(t, ctx, "127.0.0.1", port, 3*time.Second); !ok || s != protocol.ProxyEstablishStatus_ServerNotConnected {
		t.Errorf("loopback source: status=%v answered=%v; want ServerNotConnected", s, ok)
	}
	if s, ok := sendProxyRequest(t, ctx, lan, port, 2*time.Second); ok {
		t.Errorf("source %s: answered with %v; want no answer", lan, s)
	}

	cancel()
	if err := <-listenDone; err != nil && err != context.Canceled {
		t.Fatalf("listen returned: %v", err)
	}
}
