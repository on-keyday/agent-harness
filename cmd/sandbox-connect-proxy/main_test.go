package main

import (
	"bufio"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestPermitted(t *testing.T) {
	// api.anthropic.com is no longer a built-in default: it is claude's entry in
	// the wrapper's agent table, delivered through SANDBOX_AGENT_DOMAINS, which
	// this merged string stands in for.
	allow := loadAllow("api.anthropic.com,Example.COM, .research.example.org. , ,*.api.x.com:8443,storage.example.net,*.Wild.example")
	cases := []struct {
		host, port string
		want       bool
	}{
		{"api.anthropic.com", "443", true},
		{"API.Anthropic.COM", "443", true},         // case-insensitive
		{"api.anthropic.com.", "443", true},        // trailing root dot
		{"raw.githubusercontent.com", "443", true}, // the defaults keep their "*." twins
		{"codeload.github.com", "443", true},
		{"github.com", "443", true},
		{"example.com", "443", true},                // from the env list
		{"research.example.org", "443", true},       // a leading dot is not a wildcard
		{"deep.research.example.org", "443", false}, // ... so it names that host only
		{"storage.example.net", "443", true},
		{"bucket.storage.example.net", "443", false}, // an entry does not cover its subdomains
		{"a.wild.example", "443", true},              // "*." covers every host under it
		{"b.a.wild.example", "443", true},
		{"wild.example", "443", false}, // ... and not the name itself
		{"deep.api.x.com", "8443", true},
		{"deep.api.x.com", "443", false}, // a "*." entry's port applies under it
		{"api.x.com", "8443", false},     // "*.api.x.com" does not name api.x.com
		{"x.com", "8443", false},
		{"api.anthropic.com", "80", false}, // a bare host means 443, not every port
		{"notgithub.com", "443", false},    // "*." matches on a label boundary
		{"github.com.evil.test", "443", false},
		{"anthropic.com", "443", false}, // parent of an entry is not an entry
		{"", "443", false},
		{"example.com", "notaport", false}, // a non-numeric port never matches
	}
	for _, c := range cases {
		if got := permitted(allow, c.host, c.port); got != c.want {
			t.Errorf("permitted(%q, %q) = %v, want %v", c.host, c.port, got, c.want)
		}
	}
}

func TestParseAllowEntryWildcards(t *testing.T) {
	for _, s := range []string{"*.com", "*", "*.", "a.*.example.com", "*example.com", "**.example.com", "*.*.example.com"} {
		if e, ok := parseAllowEntry(s); ok {
			t.Errorf("parseAllowEntry(%q) = %v, want refused", s, e)
		}
	}
	e, ok := parseAllowEntry("*.Example.com:8443")
	if !ok || !e.wildcard || e.host != "example.com" || e.port != "8443" || e.String() != "*.example.com:8443" {
		t.Errorf("parseAllowEntry(*.Example.com:8443) = %+v, %v", e, ok)
	}
	// The exact and the "*." entry of one name are two entries, not duplicates.
	if got := loadAllowFrom(nil, "example.com,*.example.com,example.com"); len(got) != 2 {
		t.Errorf("loadAllowFrom kept %v, want example.com and *.example.com", got)
	}
}

func TestLoadAllowDedupesAndKeepsDefaults(t *testing.T) {
	allow := loadAllow("github.com,,  pypi.org  ")
	seen := map[allowEntry]int{}
	for _, d := range allow {
		seen[d]++
	}
	for d, n := range seen {
		if n != 1 {
			t.Errorf("%v appears %d times, want 1", d, n)
		}
	}
	// A shared default the env list did NOT name must survive it. (This used to
	// check api.anthropic.com, which is no longer a default — it is claude's
	// agent-table entry now, so it could not tell "extends the defaults" from
	// "the env happened to carry it".)
	if !permitted(allow, "files.pythonhosted.org", "443") {
		t.Error("env list must extend the defaults, not replace them")
	}
}

// guardExcept is the address guard with one loopback listener let through, for
// the tests whose upstream is one: the guard refuses loopback always.
func guardExcept(upstream string) dialGuard {
	return dialGuard{testUpstream: netip.MustParseAddrPort(upstream)}
}

// startProxy runs serve() on an ephemeral port and returns its address.
func startProxy(t *testing.T, cfg config) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); serve(ln, cfg) }()
	// serve logs once more when its listener closes: wait for that, or it reads
	// logOut while an earlier captureLog's cleanup puts it back.
	t.Cleanup(func() { ln.Close(); <-done })
	return ln.Addr().String()
}

// connectVia opens a tunnel through the proxy and returns the client side plus
// the proxy's status line.
func connectVia(t *testing.T, proxyAddr, target string) (net.Conn, string) {
	t.Helper()
	c, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if _, err := c.Write([]byte("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	status, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatalf("reading status: %v", err)
	}
	_ = c.SetReadDeadline(time.Time{})
	return c, strings.TrimSpace(status)
}

func TestConnectRefusals(t *testing.T) {
	addr := startProxy(t, config{allow: loadAllow(""), idle: time.Second, maxTunnels: 4})

	if _, status := connectVia(t, addr, "evil.test:443"); !strings.Contains(status, "403") {
		t.Errorf("non-allowlisted host: status = %q, want 403", status)
	}
	// An allowlisted host on a port its entry does not name: refused at the
	// CONNECT, before any dial. Loopback, so a proxy that ignored the port would
	// answer 502 from a refused dial here instead of reaching out anywhere.
	// The address guard is lifted for that very port, or its own 403 would hide
	// such a proxy.
	only := startProxy(t, config{allow: loadAllow("127.0.0.1:1"), guard: guardExcept("127.0.0.1:2"), idle: time.Second, maxTunnels: 4})
	if _, status := connectVia(t, only, "127.0.0.1:2"); !strings.Contains(status, "403") {
		t.Errorf("allowlisted host, other port: status = %q, want 403", status)
	}

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("GET http://github.com/ HTTP/1.1\r\nHost: github.com\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	status, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status, "405") {
		t.Errorf("plain-HTTP proxying: status = %q, want 405", status)
	}
}

// TestHalfCloseKeepsResponseFlowing is the regression the Python splice failed:
// a client that finishes sending must still receive the rest of the response.
func TestHalfCloseKeepsResponseFlowing(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()

	sawEOF := make(chan struct{})
	go func() {
		s, err := upstream.Accept()
		if err != nil {
			return
		}
		defer s.Close()
		if _, err := io.Copy(io.Discard, s); err != nil { // read until the client's half-close
			return
		}
		close(sawEOF)
		// The client is done sending; the response is still coming.
		_, _ = s.Write([]byte("late-response"))
	}()

	_, port, _ := net.SplitHostPort(upstream.Addr().String())
	addr := startProxy(t, config{
		allow:      loadAllow("127.0.0.1:" + port),
		guard:      guardExcept("127.0.0.1:" + port),
		idle:       5 * time.Second,
		maxTunnels: 4,
	})
	c, status := connectVia(t, addr, "127.0.0.1:"+port)
	if !strings.Contains(status, "200") {
		t.Fatalf("status = %q, want 200", status)
	}

	if _, err := c.Write([]byte("request")); err != nil {
		t.Fatal(err)
	}
	if err := c.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sawEOF:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream never saw the client's half-close: FIN was not forwarded")
	}

	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := io.ReadAll(c)
	if err != nil {
		t.Fatalf("reading after half-close: %v", err)
	}
	if string(got) != "late-response" {
		t.Errorf("got %q, want %q — the tunnel was torn down by the half-close", got, "late-response")
	}
}

// TestIdleTimeoutReclaimsSilentTunnel covers the stuck-forever case: a peer
// that stops speaking without FIN or RST must not hold the tunnel open.
func TestIdleTimeoutReclaimsSilentTunnel(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	go func() {
		s, err := upstream.Accept()
		if err != nil {
			return
		}
		// Hold the socket open and say nothing, ever.
		defer s.Close()
		<-time.After(30 * time.Second)
	}()

	_, port, _ := net.SplitHostPort(upstream.Addr().String())
	addr := startProxy(t, config{
		allow:      loadAllow("127.0.0.1:" + port),
		guard:      guardExcept("127.0.0.1:" + port),
		idle:       200 * time.Millisecond,
		maxTunnels: 4,
	})
	c, status := connectVia(t, addr, "127.0.0.1:"+port)
	if !strings.Contains(status, "200") {
		t.Fatalf("status = %q, want 200", status)
	}

	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(c); err != nil {
		t.Fatalf("tunnel should have been closed by the idle deadline, got %v", err)
	}
}

// TestIdleDoesNotKillStreamingResponse is the asymmetric case the two tests
// above leave open, and the one production actually hits: an HTTP client that
// has finished sending its request sends NOTHING for the whole response, while
// the server streams. A long agent turn makes that silence minutes long, so an
// idle window measured per-direction expires on the client's read side while
// the response is flowing perfectly — and the teardown is silent, so the only
// evidence is the agent reporting an API error and retrying.
func TestIdleDoesNotKillStreamingResponse(t *testing.T) {
	// The gap between chunks has to sit well inside the window, not merely
	// under it: a scheduling hiccup wider than idle is REAL silence and the
	// tunnel is then right to go. At 50ms into a 500ms window the margin is
	// 10x, while the 3s total stream is 6x the window — enough that a
	// per-direction window still cuts this off around chunk 10.
	const (
		idle     = 500 * time.Millisecond
		interval = 50 * time.Millisecond
		chunks   = 60
	)

	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	// The server holds the connection open for the whole test. Closing it after
	// the last chunk would drag a teardown race into a test about staying
	// alive: the proxy hard-closes both sockets the moment either direction
	// errors, which discards what is still queued for the client and costs the
	// final chunk — a truncation with the same shape as the bug and a
	// completely different cause.
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	sent := make(chan int, 1)
	go func() {
		s, err := upstream.Accept()
		if err != nil {
			sent <- -1
			return
		}
		defer s.Close()
		// Wait for the request before answering, like a real server. Streaming
		// straight off Accept races the proxy's own "200 Connection
		// Established": connectVia reads that status line through a
		// bufio.Reader and drops the buffer, so a payload byte that arrived in
		// the same segment is eaten by the TEST and never reaches the assert —
		// a one-chunk shortfall indistinguishable from the bug being measured.
		if _, err := s.Read(make([]byte, 64)); err != nil {
			sent <- -1
			return
		}
		go func() { _, _ = io.Copy(io.Discard, s) }()
		// Stream steadily and never expect another byte from the client —
		// exactly an SSE response after the request headers are in.
		n := 0
		for i := 0; i < chunks; i++ {
			if _, err := s.Write([]byte("x")); err != nil {
				t.Logf("upstream write %d/%d failed: %v", i+1, chunks, err)
				break
			}
			n++
			time.Sleep(interval)
		}
		sent <- n
		<-done
	}()

	_, port, _ := net.SplitHostPort(upstream.Addr().String())
	addr := startProxy(t, config{
		allow:      loadAllow("127.0.0.1:" + port),
		guard:      guardExcept("127.0.0.1:" + port),
		idle:       idle,
		maxTunnels: 4,
	})
	c, status := connectVia(t, addr, "127.0.0.1:"+port)
	if !strings.Contains(status, "200") {
		t.Fatalf("status = %q, want 200", status)
	}

	// The request goes out, then the client is silent for the whole response.
	// It does NOT half-close: a keep-alive HTTP client holds its write side
	// open for the next request on the same connection.
	if _, err := c.Write([]byte("GET /stream\r\n\r\n")); err != nil {
		t.Fatal(err)
	}

	// io.ReadFull, not a hand-rolled Read loop: a TCP Read hands back the final
	// data segment and its EOF in the SAME call, so a loop that treats any
	// non-nil error as failure reports a complete response as one byte short.
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, chunks)
	n, err := io.ReadFull(c, buf)
	if err != nil {
		t.Fatalf("response truncated after %d/%d chunks (upstream sent %d): %v — the idle window "+
			"expired on the CLIENT's read side while the server was still streaming",
			n, chunks, <-sent, err)
	}
}

func TestMaxTunnelsRefusesWithoutBlocking(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	go func() {
		for {
			s, err := upstream.Accept()
			if err != nil {
				return
			}
			go func() { defer s.Close(); <-time.After(30 * time.Second) }()
		}
	}()

	_, port, _ := net.SplitHostPort(upstream.Addr().String())
	target := "127.0.0.1:" + port
	addr := startProxy(t, config{
		allow:      loadAllow("127.0.0.1:" + port),
		guard:      guardExcept("127.0.0.1:" + port),
		idle:       10 * time.Second,
		maxTunnels: 1,
	})

	if _, status := connectVia(t, addr, target); !strings.Contains(status, "200") {
		t.Fatalf("first tunnel: status = %q, want 200", status)
	}
	if _, status := connectVia(t, addr, target); !strings.Contains(status, "503") {
		t.Errorf("second tunnel past the cap: status = %q, want 503", status)
	}
}

// TestLoadAllowMergesAgentAndTaskDomains pins that both env sources survive the
// merge. The failure this guards against is silent: if a per-task
// SANDBOX_PROXY_ALLOW replaced rather than extended the agent's list, the agent
// would lose its own API host the moment an operator named one WebFetch target,
// and the symptom would be a refused API call attributed to the firewall.
func TestLoadAllowMergesAgentAndTaskDomains(t *testing.T) {
	allow := loadAllow("api.anthropic.com" + "," + "research.example.org")
	for _, want := range []string{"api.anthropic.com", "research.example.org", "github.com"} {
		if !permitted(allow, want, "443") {
			t.Errorf("loadAllow dropped %q; got %v", want, allow)
		}
	}
}

// The wrapper's default (no --default-domains): only what the task named, not
// the shared dev hosts.
func TestLoadAllowFromWithoutDefaults(t *testing.T) {
	allow := loadAllowFrom(nil, ",docs.example.com,")
	if len(allow) != 1 || allow[0].host != "docs.example.com" || allow[0].port != "443" {
		t.Errorf("got %v, want only docs.example.com:443", allow)
	}
	if permitted(allow, "github.com", "443") || permitted(allow, "registry.npmjs.org", "443") {
		t.Error("a shared default survived")
	}
}

// TestAllowEntryPort pins host[:port]: a bare host means 443, an explicit port
// is honoured and normalized, and the two are distinct entries.
func TestAllowEntryPort(t *testing.T) {
	allow := loadAllow("a.example.com, b.example.com:8443, c.example.com:0443")
	present := func(e allowEntry) bool {
		for _, got := range allow {
			if got == e {
				return true
			}
		}
		return false
	}
	for _, e := range []allowEntry{
		{host: "a.example.com", port: "443"},
		{host: "b.example.com", port: "8443"},
		{host: "c.example.com", port: "443"}, // 0443 is 443
	} {
		if !present(e) {
			t.Errorf("missing entry %v; got %v", e, allow)
		}
	}
	// A malformed entry is dropped, never turned into a host (fail-closed).
	for _, bad := range []string{"bad.example.com:notaport", "bad.example.com:", ":8443"} {
		if got := loadAllow(bad); permitted(got, "bad.example.com", "443") {
			t.Errorf("loadAllow(%q) accepted a host it should not have: %v", bad, got)
		}
	}
	// A bare host is not reachable on another port.
	if permitted(loadAllow("only.example.com"), "only.example.com", "8443") {
		t.Error("a bare host matched a non-443 port")
	}
}
