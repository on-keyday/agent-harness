package main

import (
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// acceptCounter listens on addr and reports each connection it accepts.
func acceptCounter(t *testing.T, addr string) (net.Listener, chan struct{}) {
	t.Helper()
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	seen := make(chan struct{}, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			seen <- struct{}{}
			t.Cleanup(func() { c.Close() })
		}
	}()
	return ln, seen
}

// An allowlisted NAME that resolves to loopback: the case of the issue. The
// name is on the list with its port, so only the address check can refuse it.
func TestConnectNameResolvingToLoopbackRefused(t *testing.T) {
	ln, seen := acceptCounter(t, "127.0.0.1:0")
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	logs := captureLog(t)
	addr := startProxy(t, config{allow: loadAllowFrom(nil, "localhost:"+port), idle: time.Second, maxTunnels: 4})
	if _, status := connectVia(t, addr, "localhost:"+port); !strings.Contains(status, "403") {
		t.Errorf("localhost: status = %q, want 403", status)
	}
	select {
	case <-seen:
		t.Error("the upstream saw a connection: refused only after dialing")
	case <-time.After(200 * time.Millisecond):
	}
	if !strings.Contains(logs(), "DENY  localhost:"+port+" -> 127.0.0.1") {
		t.Errorf("no DENY line naming the address:\n%s", logs())
	}
}

// The same request with the guard lifted for that listener tunnels: the 403
// above is the address check's and nothing else's.
func TestConnectNameTunnelsWhenItsAddressMayBeDialed(t *testing.T) {
	ln, seen := acceptCounter(t, "127.0.0.1:0")
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	addr := startProxy(t, config{
		allow: loadAllowFrom(nil, "localhost:"+port),
		guard: guardExcept("127.0.0.1:" + port), idle: time.Second, maxTunnels: 4,
	})
	if _, status := connectVia(t, addr, "localhost:"+port); !strings.Contains(status, "200") {
		t.Errorf("status = %q, want 200", status)
	}
	select {
	case <-seen:
	case <-time.After(2 * time.Second):
		t.Error("the upstream saw no connection")
	}
}

// Loopback stays closed to a literal entry and to an --allow-net that covers it.
func TestConnectLoopbackNeverAllowed(t *testing.T) {
	ln, _ := acceptCounter(t, "127.0.0.1:0")
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	for _, host := range []string{"127.0.0.1", "0.0.0.0", "localhost"} {
		addr := startProxy(t, config{
			allow: loadAllowFrom(nil, host+":"+port),
			guard: dialGuard{allowNets: mustNets(t, "0.0.0.0/0")}, idle: time.Second, maxTunnels: 4,
		})
		if _, status := connectVia(t, addr, host+":"+port); !strings.Contains(status, "403") {
			t.Errorf("%s: status = %q, want 403", host, status)
		}
	}
}

// An allowed address that refuses the connection is a 502, not the guard's 403.
func TestConnectRefusedByTheUpstreamStays502(t *testing.T) {
	ln, _ := acceptCounter(t, "127.0.0.1:0")
	target := ln.Addr().String()
	ln.Close()
	addr := startProxy(t, config{allow: loadAllowFrom(nil, target), guard: guardExcept(target), idle: time.Second, maxTunnels: 4})
	if _, status := connectVia(t, addr, target); !strings.Contains(status, "502") {
		t.Errorf("status = %q, want 502", status)
	}
}

// The whole path on a real non-public address of this machine, when it has one:
// refused by name, let through by --allow-net and by a literal entry. A "*."
// entry stands in for a name that resolves there.
func TestConnectPrivateAddress(t *testing.T) {
	var ip string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		p, err := netip.ParsePrefix(a.String())
		if err == nil && p.Addr().Is4() && inAny(nonPublicNets, p.Addr()) {
			ip = p.Addr().String()
			break
		}
	}
	if ip == "" {
		t.Skip("no non-public IPv4 address on this machine")
	}
	ln, _ := acceptCounter(t, ip+":0")
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	_, rest, _ := strings.Cut(ip, ".")
	byName := "*." + rest + ":" + port
	for _, c := range []struct{ what, allow, nets, want string }{
		{"by name", byName, "", "403"},
		{"by name, another network allowed", byName, "203.0.113.0/24", "403"},
		{"by name, its address allowed", byName, ip + "/32", "200"},
		{"a literal entry", ip + ":" + port, "", "200"},
	} {
		addr := startProxy(t, config{
			allow: loadAllowFrom(nil, c.allow),
			guard: dialGuard{allowNets: mustNets(t, c.nets)}, idle: time.Second, maxTunnels: 4,
		})
		if _, status := connectVia(t, addr, ip+":"+port); !strings.Contains(status, c.want) {
			t.Errorf("%s: status = %q, want %s", c.what, status, c.want)
		}
	}
}

// A name with a refused address and a permitted one that is down failed for the
// second reason too: not the guard's 403 alone.
func TestDialCheckMixedAddresses(t *testing.T) {
	var ips []string
	c := &dialCheck{entry: allowEntry{host: "x.example"}, denied: func(ip, _ string) { ips = append(ips, ip) }}
	if err := c.control("tcp4", "10.0.0.5:443", nil); err != errAddrRefused || !c.onlyRefused() {
		t.Errorf("private: err %v, onlyRefused %v", err, c.onlyRefused())
	}
	if err := c.control("tcp4", "140.82.112.3:443", nil); err != nil || c.onlyRefused() {
		t.Errorf("then public: err %v, onlyRefused %v", err, c.onlyRefused())
	}
	if strings.Join(ips, ",") != "10.0.0.5" {
		t.Errorf("denied %v", ips)
	}
}

func mustNets(t *testing.T, spec string) []netip.Prefix {
	t.Helper()
	nets, err := parseAllowNet(spec)
	if err != nil {
		t.Fatal(err)
	}
	return nets
}

func TestGuardRefuse(t *testing.T) {
	name := allowEntry{host: "x.example", port: "443"}
	lit := func(ip string) allowEntry { return allowEntry{host: ip, port: "443"} }
	lan := dialGuard{allowNets: mustNets(t, "10.0.0.0/8")}
	fc := dialGuard{allowNets: mustNets(t, "10.0.0.0/8"), hostLoopback: netip.MustParseAddr("10.0.0.1")}
	cases := []struct {
		what  string
		guard dialGuard
		entry allowEntry
		ip    string
		want  string // a part of the reason; "" = may be dialed
	}{
		{"public", dialGuard{}, name, "140.82.112.3", ""},
		{"just below 10/8", dialGuard{}, name, "9.255.255.255", ""},
		{"just above 172.16/12", dialGuard{}, name, "172.32.0.1", ""},
		{"just above CGNAT", dialGuard{}, name, "100.128.0.1", ""},
		{"10/8", dialGuard{}, name, "10.0.0.5", "--allow-net=10.0.0.5/32"},
		{"172.16/12", dialGuard{}, name, "172.31.255.255", "--allow-net=172.31.255.255/32"}, // local-identifier-ok: the block's last address
		{"192.168/16", dialGuard{}, name, "192.168.1.1", "--allow-net=192.168.1.1/32"},      // local-identifier-ok: an address of the block
		{"CGNAT", dialGuard{}, name, "100.100.100.200", "--allow-net=100.100.100.200/32"},
		{"benchmarking", dialGuard{}, name, "198.19.0.1", "--allow-net="},
		{"documentation", dialGuard{}, name, "192.0.2.1", "--allow-net="},
		{"multicast", dialGuard{}, name, "224.0.0.1", "--allow-net="},
		{"broadcast", dialGuard{}, name, "255.255.255.255", "--allow-net="},
		{"allowed network", lan, name, "10.0.0.5", ""},
		{"outside the allowed network", lan, name, "198.51.100.1", "--allow-net=198.51.100.1/32"},
		{"literal entry", dialGuard{}, lit("10.0.0.5"), "10.0.0.5", ""},
		{"literal entry, another address", dialGuard{}, lit("10.0.0.5"), "10.0.0.6", "--allow-net="},
		{"a *. entry is not a literal", dialGuard{}, allowEntry{host: "10.0.0.5", wildcard: true}, "10.0.0.5", "--allow-net="},
		{"loopback", dialGuard{}, name, "127.0.0.1", "never"},
		{"loopback, literal", dialGuard{}, lit("127.0.0.1"), "127.0.0.1", "never"},
		{"metadata, literal", dialGuard{}, lit("169.254.169.254"), "169.254.169.254", "never"},
		{"metadata, everything allowed", dialGuard{allowNets: mustNets(t, "0.0.0.0/0")}, name, "169.254.169.254", "never"},
		{"0.0.0.0", dialGuard{allowNets: mustNets(t, "0.0.0.0/0")}, name, "0.0.0.0", "never"},
		{"the host's loopback under another address", fc, name, "10.0.0.1", "the host's loopback"},
		{"... and as a literal", fc, lit("10.0.0.1"), "10.0.0.1", "the host's loopback"},
		{"its neighbour", fc, name, "10.0.0.2", ""},
		{"mapped v4", dialGuard{}, name, "::ffff:127.0.0.1", "never"},
		{"IPv6", dialGuard{}, name, "2606:4700::1", "never"},
	}
	for _, c := range cases {
		got := c.guard.refuse(c.entry, netip.AddrPortFrom(netip.MustParseAddr(c.ip), 443))
		if (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s (%s): refuse = %q, want %q", c.what, c.ip, got, c.want)
		}
	}
}

func TestParseAllowNet(t *testing.T) {
	for spec, want := range map[string]string{
		"":                               "",
		" ":                              "",
		"10.0.0.0/8":                     "10.0.0.0/8",
		" 10.0.0.0/8 , 198.51.100.5/32 ": "10.0.0.0/8,198.51.100.5/32",
		"10.0.0.0/8,10.0.0.0/8":          "10.0.0.0/8",
		"0.0.0.0/0":                      "0.0.0.0/0",
	} {
		nets, err := parseAllowNet(spec)
		if err != nil || joinNets(nets) != want {
			t.Errorf("parseAllowNet(%q) = %q, %v; want %q", spec, joinNets(nets), err, want)
		}
	}
	for _, spec := range []string{
		"10.0.0.5", "10.0.0.5/8", "10.0.0.0/33", "lan", "10.0.0.0/8,", ",", "10.0.0.0/8 198.18.0.0/15",
		"fd00::/8", "::ffff:10.0.0.0/104",
		"127.0.0.0/8", "127.0.0.1/32", "169.254.169.254/32", "169.254.0.0/16", "0.0.0.0/8",
	} {
		if nets, err := parseAllowNet(spec); err == nil {
			t.Errorf("parseAllowNet(%q) = %v, want refused", spec, nets)
		}
	}
}

func TestGuardFromEnv(t *testing.T) {
	t.Setenv("SANDBOX_PROXY_ALLOW_NET", "10.0.0.0/8")
	t.Setenv("SANDBOX_PROXY_HOST_LOOPBACK", "10.0.2.2")
	g, err := guardFromEnv()
	if err != nil || joinNets(g.allowNets) != "10.0.0.0/8" || g.hostLoopback.String() != "10.0.2.2" || g.testUpstream.IsValid() {
		t.Errorf("guardFromEnv = %+v, %v", g, err)
	}
	t.Setenv("SANDBOX_PROXY_HOST_LOOPBACK", "gateway")
	if _, err := guardFromEnv(); err == nil {
		t.Error("a bad SANDBOX_PROXY_HOST_LOOPBACK accepted")
	}
	t.Setenv("SANDBOX_PROXY_HOST_LOOPBACK", "")
	t.Setenv("SANDBOX_PROXY_ALLOW_NET", "lan")
	if _, err := guardFromEnv(); err == nil {
		t.Error("a bad SANDBOX_PROXY_ALLOW_NET accepted")
	}
}
