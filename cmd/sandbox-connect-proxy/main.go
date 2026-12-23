// Command sandbox-connect-proxy is the allowlisting HTTPS CONNECT proxy for the
// podman sandbox container's --firewall-proxy mode (scripts/sandbox/).
//
// It runs INSIDE the container as a dedicated uid. The agent (claude) is
// L3-blocked from direct egress (iptables owner-match in
// init-firewall-proxy.sh) and pointed here via HTTPS_PROXY, so every API /
// WebFetch connection funnels through this allowlist. Injected code in the
// agent can neither open a raw socket (L3 denies its uid) nor reach a
// non-allowlisted host (this proxy refuses the CONNECT), nor use an allowlisted
// name that resolves to an internal address (dialguard.go).
//
// Only CONNECT is served: HTTPS tunnelling, no MITM. TLS bodies are not
// inspected, so the allowlist sees the requested host and nothing more — it
// closes raw-socket and non-allowlisted exfil, not exfil to an allowlisted
// domain. Plain-HTTP proxying (GET through the proxy) is refused outright.
// The exceptions are separate loopback listeners, each forwarding to one fixed
// upstream: the credential injector (inject.go), configured only when the
// wrapper hands this process an agent credential to add to requests, and the
// host HTTP services (hosthttp.go), configured by SANDBOX_HOST_HTTP.
//
// This replaces a Python implementation that had no way to notice a dead peer:
// it selected on both sockets with no timeout and cleared every socket
// deadline once the tunnel was up, so a connection that died WITHOUT a FIN/RST
// — NAT idle expiry, a Wi-Fi drop, a suspend — left both the proxy thread and
// the agent waiting forever, and each such tunnel leaked a thread plus two fds
// for the life of the process. Every deadline below exists for that failure
// mode; none of them is decoration.
package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/forwardmux"
)

const (
	// Budget for the CONNECT request line + headers. Separate from the tunnel
	// deadline: a client that opens a socket and says nothing must not hold a
	// slot.
	headerTimeout  = 30 * time.Second
	maxHeaderBytes = 64 << 10

	dialTimeout     = 15 * time.Second
	keepAlivePeriod = 30 * time.Second
)

// Shared dev hosts, needed whichever agent this proxy is fronting. The agent's
// own endpoints (api.anthropic.com and friends) arrive in SANDBOX_AGENT_DOMAINS
// from the wrapper's agent table, so this binary does not have to know which
// agent is running — and a codex container does not carry anthropic's API in
// its allowlist. Extend per task with SANDBOX_PROXY_ALLOW for WebFetch research
// domains.
//
// Each is written with its "*." twin because the list was built while every entry
// covered its subdomains (api. / codeload. under github.com, raw. / objects. under
// githubusercontent.com, registry. under npmjs.org, files. under
// pythonhosted.org): the twins keep what --default-domains reached then.
var defaultAllow = []string{
	"github.com", "*.github.com",
	"githubusercontent.com", "*.githubusercontent.com",
	"npmjs.org", "*.npmjs.org",
	"pypi.org", "*.pypi.org",
	"pythonhosted.org", "*.pythonhosted.org",
}

type config struct {
	allow []allowEntry
	// guard checks the address an allowed name resolved to (dialguard.go).
	guard dialGuard
	// idle bounds a tunnel by SILENCE, not by age: any byte in either
	// direction resets it, so a long-lived streaming response stays up while a
	// tunnel whose peer vanished is reclaimed.
	idle       time.Duration
	maxTunnels int
}

// logOut is where logf writes; a test swaps it to read the lines back.
var logOut io.Writer = os.Stderr

func logf(format string, a ...any) {
	fmt.Fprintf(logOut, "[sandbox-proxy] "+format+"\n", a...)
}

// normalizeDomain lower-cases and strips the leading/trailing dots that make
// "example.com.", ".example.com" and "example.com" the same allowlist entry.
func normalizeDomain(d string) string {
	return strings.Trim(strings.ToLower(strings.TrimSpace(d)), ".")
}

// defaultPort is the port a bare allowlist entry means. An entry names a host
// AND the single port it may be reached on: "example.com" is HTTPS, and another
// port is named "example.com:8443". Until 2026-12-19 the port was taken from the
// CONNECT request and never checked, so allowlisting a host opened EVERY port on
// it (github.com:22 included), not only the one the task meant.
const defaultPort = "443"

// An entry names one host, exactly. "*.example.com" names every host UNDER
// example.com (a.example.com, b.a.example.com) and not example.com itself; write
// both to mean both. Until 2026-12-20 every entry also covered its subdomains,
// which widened an entry past what its writer named:
// "storage.googleapis.com" also reached <any bucket>.storage.googleapis.com.
type allowEntry struct {
	host     string
	port     string
	wildcard bool
}

// String renders an entry for the startup log and a probe report; the default
// port is omitted so the common case reads as the host it always did.
func (e allowEntry) String() string {
	h := e.host
	if e.wildcard {
		h = "*." + h
	}
	if e.port == defaultPort {
		return h
	}
	return h + ":" + e.port
}

// normalizePort accepts a decimal TCP port 1..65535 and returns it without
// leading zeros, so "0443" and "443" are the same entry.
func normalizePort(p string) (string, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(p))
	if err != nil || n < 1 || n > 65535 {
		return "", false
	}
	return strconv.Itoa(n), true
}

// parseAllowEntry parses one allowlist item: a host name or "*." and a host
// name, optionally with a port ("host:port"). A bare host means defaultPort. ok
// is false for an empty or malformed item, and for a "*." over fewer than two
// labels ("*.com"); the caller drops it, which can only ever remove egress.
func parseAllowEntry(s string) (allowEntry, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return allowEntry{}, false
	}
	host, port := s, defaultPort
	if i := strings.LastIndex(s, ":"); i >= 0 {
		p, ok := normalizePort(s[i+1:])
		if !ok {
			return allowEntry{}, false
		}
		host, port = s[:i], p
	}
	wildcard := false
	if rest, ok := strings.CutPrefix(strings.TrimSpace(host), "*."); ok {
		wildcard, host = true, rest
	}
	host = normalizeDomain(host)
	if host == "" || strings.ContainsAny(host, ":*") || (wildcard && !strings.Contains(host, ".")) {
		return allowEntry{}, false
	}
	return allowEntry{host: host, port: port, wildcard: wildcard}, true
}

func loadAllow(env string) []allowEntry { return loadAllowFrom(defaultAllow, env) }

// loadAllowFrom is loadAllow with the shared defaults chosen by the caller:
// none under SANDBOX_NO_DEFAULT_DOMAINS, which the wrapper sets unless the task
// passed --default-domains, so a task reaches nothing it did not name.
func loadAllowFrom(defaults []string, env string) []allowEntry {
	seen := map[allowEntry]bool{}
	var out []allowEntry
	add := func(s string) {
		e, ok := parseAllowEntry(s)
		if !ok {
			// A stray comma (empty item) is normal; anything else is a typo and is
			// dropped. Both only narrow the allowlist, never widen it.
			if strings.TrimSpace(s) != "" {
				logf("WARN allowlist entry %q is not a host, *.host or either with :port — dropped", s)
			}
			return
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	for _, d := range defaults {
		add(d)
	}
	for _, d := range strings.Split(env, ",") {
		add(d)
	}
	return out
}

// joinAllow renders the allowlist for the startup log line.
func joinAllow(allow []allowEntry) string {
	parts := make([]string, 0, len(allow))
	for _, e := range allow {
		parts = append(parts, e.String())
	}
	return strings.Join(parts, ",")
}

// matchAllow returns the allowlist entry that covers host:port: the port equals
// the entry's AND the host equals it, or, for a "*." entry, lies under it on a
// label boundary ("notgithub.com" is not under "github.com"). A "*." entry's
// port applies to every host under it, so "*.example.com:8443" covers
// "api.example.com:8443" and not "api.example.com:443".
func matchAllow(allow []allowEntry, host, port string) (allowEntry, bool) {
	h := normalizeDomain(host)
	p, ok := normalizePort(port)
	if !ok || h == "" {
		return allowEntry{}, false
	}
	for _, e := range allow {
		if p != e.port {
			continue
		}
		if e.wildcard && strings.HasSuffix(h, "."+e.host) || !e.wildcard && h == e.host {
			return e, true
		}
	}
	return allowEntry{}, false
}

func permitted(allow []allowEntry, host, port string) bool {
	_, ok := matchAllow(allow, host, port)
	return ok
}

func envDuration(name string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		logf("WARN %s=%q is not a positive duration — using %s", name, v, def)
		return def
	}
	return d
}

func envInt(name string, def int) int {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		logf("WARN %s=%q is not a positive integer — using %d", name, v, def)
		return def
	}
	return n
}

func main() {
	// The host-side half of credential injection (relay_unix.go). Same binary
	// so the request handling is one implementation on both sides.
	if len(os.Args) > 1 && os.Args[1] == "relay" {
		os.Exit(runRelay(os.Args[2:]))
	}
	// The guest-side half of the tunnel design: the per-container link and the health check the
	// wrapper makes through it (relay_link_unix.go).
	if len(os.Args) > 1 && os.Args[1] == "relay-link" {
		os.Exit(runRelayLink(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "relay-health" {
		os.Exit(runRelayHealth(os.Args[2:]))
	}
	// The wrapper's validation of HARNESS_SANDBOX_HOST_HTTP (hosthttp.go).
	if len(os.Args) > 1 && os.Args[1] == "host-http-spec" {
		os.Exit(runHostHTTPSpec(os.Args[2:]))
	}
	// The wrapper's and kvm-runner's check of the injector's rules (inject.go).
	if len(os.Args) > 1 && os.Args[1] == "inject-allow-spec" {
		os.Exit(runInjectAllowSpec(os.Args[2:]))
	}
	// The wrapper's check of --allow-net, and --firewall's of the addresses it
	// allowlists (dialguard.go).
	if len(os.Args) > 1 && os.Args[1] == "allow-net-spec" {
		os.Exit(runAllowNetSpec(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "filter-ips" {
		os.Exit(runFilterIPs(os.Args[2:]))
	}
	// The host half of HARNESS_SANDBOX_HOST_HTTP (hostpipe_unix.go).
	if len(os.Args) > 1 && os.Args[1] == "host-pipe" {
		os.Exit(runHostPipe(os.Args[2:]))
	}
	// The end of a task's port forwards that is inside the container: opens
	// sockets here for the runner on the other side of stdin and stdout
	// (runner/forwardmux; the agent presets' forwardEntry).
	if len(os.Args) > 1 && os.Args[1] == "forward-stdio" {
		if err := forwardmux.Serve(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "[forward-stdio]", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	bind := os.Getenv("SANDBOX_PROXY_BIND")
	if bind == "" {
		bind = "127.0.0.1"
	}
	port := os.Getenv("SANDBOX_PROXY_PORT")
	if port == "" {
		port = "18080"
	}
	defaults := defaultAllow
	if os.Getenv("SANDBOX_NO_DEFAULT_DOMAINS") == "1" {
		defaults = nil
	}
	guard, err := guardFromEnv()
	if err != nil {
		logf("FATAL %v", err)
		os.Exit(2)
	}
	cfg := config{
		guard: guard,
		// Merged, not one-or-the-other: a per-task SANDBOX_PROXY_ALLOW must not
		// be able to drop the agent's own API host by replacing the list.
		allow:      loadAllowFrom(defaults, os.Getenv("SANDBOX_AGENT_DOMAINS")+","+os.Getenv("SANDBOX_PROXY_ALLOW")),
		idle:       envDuration("SANDBOX_PROXY_IDLE", 5*time.Minute),
		maxTunnels: envInt("SANDBOX_PROXY_MAX_TUNNELS", 256),
	}

	ln, err := net.Listen("tcp", net.JoinHostPort(bind, port))
	if err != nil {
		logf("FATAL listen %s:%s: %v", bind, port, err)
		os.Exit(1)
	}
	logf("listening on %s:%s; idle=%s max=%d; allow=%s; allow-net=%s",
		bind, port, cfg.idle, cfg.maxTunnels, joinAllow(cfg.allow), joinNets(cfg.guard.allowNets))

	// The credential injector (inject.go), when the wrapper configured one.
	// Any fault in its setup is fatal: the entrypoint refuses to start the
	// agent without it, rather than leave it to fail on every request.
	if up := os.Getenv("SANDBOX_INJECT_UPSTREAM"); up != "" {
		upstream, unixPath, err := parseUpstream(up)
		if err != nil {
			logf("FATAL SANDBOX_INJECT_UPSTREAM=%q: %v", up, err)
			os.Exit(1)
		}
		// A relay upstream holds the credential itself; one handed in here
		// as well would only sit in this container for nothing.
		var key keyFunc
		k := os.Getenv("SANDBOX_INJECT_KEY")
		switch {
		case unixPath != "" && k != "":
			logf("FATAL SANDBOX_INJECT_KEY is set for a relay upstream, which holds the credential itself")
			os.Exit(1)
		case unixPath == "" && k == "":
			logf("FATAL SANDBOX_INJECT_UPSTREAM is set but SANDBOX_INJECT_KEY is empty")
			os.Exit(1)
		case k != "":
			key = staticKey(k)
		}
		// What the injector forwards. Required where it adds a credential;
		// the relay path's container half may leave it out, as the relay
		// checks its own before adding one.
		allow, err := parseInjectAllow(os.Getenv("SANDBOX_INJECT_ALLOW"))
		switch {
		case err != nil:
			logf("FATAL SANDBOX_INJECT_ALLOW: %v", err)
			os.Exit(1)
		case key != nil && allow == nil:
			logf("FATAL SANDBOX_INJECT_ALLOW is empty: an injector that adds the credential forwards only the methods and paths it names")
			os.Exit(1)
		}
		// The body check (inject_body.go). Where this process adds the
		// credential there is always one; the container's half of the relay
		// path makes it when told to, because the relay makes its own.
		search := os.Getenv("SANDBOX_INJECT_WEB_SEARCH")
		if search == "" && key != nil {
			search = "on"
		}
		var body *bodyRules
		if search != "" {
			if body, err = parseWebSearch(search); err != nil {
				logf("FATAL SANDBOX_INJECT_WEB_SEARCH: %v", err)
				os.Exit(1)
			}
		}
		iport := os.Getenv("SANDBOX_INJECT_PORT")
		if iport == "" {
			iport = "18081"
		}
		iln, err := net.Listen("tcp", net.JoinHostPort(bind, iport))
		if err != nil {
			logf("FATAL listen %s:%s: %v", bind, iport, err)
			os.Exit(1)
		}
		logf("inject: listening on %s:%s -> %s allow=%s body=%s", bind, iport, upstream, joinInjectAllow(allow), body)
		go serveInject(iln, upstream, unixPath, key, allow, body)
	}
	// Host HTTP services (hosthttp.go), when the wrapper configured them.
	if spec := os.Getenv("SANDBOX_HOST_HTTP"); spec != "" {
		if err := startHostHTTP(spec); err != nil {
			logf("FATAL SANDBOX_HOST_HTTP=%q: %v", spec, err)
			os.Exit(1)
		}
	}
	serve(ln, cfg)
}

func serve(ln net.Listener, cfg config) {
	// Bounded, not unbounded: the Python version spawned a thread per
	// connection and never reclaimed the stuck ones, so exhaustion arrived
	// silently as "the proxy stopped answering". Refusing at the cap with a
	// logged 503 makes that state visible instead.
	slots := make(chan struct{}, cfg.maxTunnels)
	for {
		conn, err := ln.Accept()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			logf("accept: %v — stopping", err)
			return
		}
		go handle(conn, cfg, slots)
	}
}

func handle(client net.Conn, cfg config, slots chan struct{}) {
	defer client.Close()

	_ = client.SetDeadline(time.Now().Add(headerTimeout))
	head, err := readHead(client)
	if err != nil {
		return
	}
	line, _, _ := strings.Cut(head, "\r\n")
	parts := strings.Fields(line)
	if len(parts) < 2 || !strings.EqualFold(parts[0], "CONNECT") {
		_, _ = client.Write([]byte("HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n"))
		return
	}
	host, port := splitHostPort(parts[1])
	entry, ok := matchAllow(cfg.allow, host, port)
	if !ok {
		logf("DENY  %s:%s", host, port)
		_, _ = client.Write([]byte("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n"))
		return
	}
	if entry.wildcard {
		// Only "*." matches are logged: they are the hosts nobody named, and the
		// record that lets a "*." entry be narrowed to the hosts it was used for.
		logf("ALLOW %s:%s via %s", host, port, entry)
	}

	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		logf("BUSY  %s:%s — %d tunnels already open", host, port, cfg.maxTunnels)
		_, _ = client.Write([]byte("HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\n\r\n"))
		return
	}

	// tcp4 on purpose: the agent's IPv6 is blocked by the firewall anyway, and
	// dual-stack dialing tries the AAAA address first, burning the whole
	// connect timeout before falling back (observed on registry.npmjs.org at
	// 15s). It also skips the AAAA lookup, so cold names resolve faster.
	check := &dialCheck{guard: cfg.guard, entry: entry, denied: func(ip, why string) {
		logf("DENY  %s:%s -> %s: %s", host, port, ip, why)
	}}
	upstream, err := (&net.Dialer{Timeout: dialTimeout, Control: check.control}).Dial("tcp4", net.JoinHostPort(host, port))
	if err != nil && check.onlyRefused() {
		_, _ = client.Write([]byte("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n"))
		return
	}
	if errors.Is(err, errAddrRefused) {
		// Dial reports its first error, here the refusal already logged.
		err = errors.New("the name's other addresses did not answer")
	}
	if err != nil {
		logf("FAIL  %s:%s (%v)", host, port, err)
		_, _ = client.Write([]byte("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n"))
		return
	}
	defer upstream.Close()

	logf("ALLOW %s:%s", host, port)
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		return
	}
	keepAlive(client)
	keepAlive(upstream)
	tunnel(client, upstream, cfg.idle, net.JoinHostPort(host, port))
}

// readHead reads up to the end of the request headers, bounded by
// maxHeaderBytes so a client cannot stream headers forever.
func readHead(c net.Conn) (string, error) {
	var buf []byte
	chunk := make([]byte, 4096)
	for {
		n, err := c.Read(chunk)
		buf = append(buf, chunk[:n]...)
		if i := strings.Index(string(buf), "\r\n\r\n"); i >= 0 {
			return string(buf[:i]), nil
		}
		if err != nil {
			return "", err
		}
		if len(buf) > maxHeaderBytes {
			return "", errors.New("header too large")
		}
	}
}

func splitHostPort(target string) (host, port string) {
	if h, p, err := net.SplitHostPort(target); err == nil {
		return h, p
	}
	return target, "443"
}

func keepAlive(c net.Conn) {
	tcp, ok := c.(*net.TCPConn)
	if !ok {
		return
	}
	// Belt to the idle deadline's braces: the kernel probes a silent peer and
	// fails the socket, which surfaces as a read error rather than waiting out
	// the full idle window.
	_ = tcp.SetKeepAlive(true)
	_ = tcp.SetKeepAlivePeriod(keepAlivePeriod)
}

type closeWriter interface{ CloseWrite() error }

// tunnel splices both directions until both are done or one goes silent for
// longer than idle.
//
// An abnormal end is LOGGED. Until it was, the deadline path was the one thing
// in here that could kill a working tunnel while writing nothing to this log:
// the agent reported an API error, the log showed only the ALLOW that opened
// the tunnel, and the two read as unrelated. A teardown that a human has to
// infer from the absence of a line is not observable.
func tunnel(client, upstream net.Conn, idle time.Duration, target string) {
	var wg sync.WaitGroup
	wg.Add(2)
	pipe := func(dst, src net.Conn, dir string) {
		defer wg.Done()
		n, err := copyIdle(dst, src, idle)
		if err != nil {
			var ne net.Error
			why := "error"
			if errors.As(err, &ne) && ne.Timeout() {
				why = "idle"
			}
			logf("CLOSE %s %s after %d B (%s: %v)", target, dir, n, why, err)
			// A timeout or a hard error means nothing more will arrive on
			// either side worth waiting for: close both so the opposite
			// direction's Read returns instead of hanging.
			client.Close()
			upstream.Close()
			return
		}
		// EOF in ONE direction is a half-close, not the end of the tunnel: the
		// peer may still be streaming a response back. Forward the FIN and let
		// the other direction finish. (The Python version tore both sockets
		// down here, truncating responses to a client that had finished
		// sending.)
		if cw, ok := dst.(closeWriter); ok {
			_ = cw.CloseWrite()
		}
	}
	go pipe(upstream, client, "c>s")
	go pipe(client, upstream, "s>c")
	wg.Wait()
}

// copyIdle copies until EOF (nil) or the first error, refreshing deadlines so
// idle measures SILENCE rather than total duration.
//
// The refresh crosses directions on purpose. Each direction runs in its own
// goroutine over its own socket, so refreshing only src's read deadline makes
// the window per-DIRECTION — and an HTTP client sends nothing for the whole
// response it is receiving. At idle=5m that tore down live streaming tunnels
// mid-response on any agent turn that ran longer than the window, while the
// server was still sending: the client saw its connection die and reported an
// API error, and nothing appeared in this log to explain it, because a
// deadline teardown logs nothing. So forwarding a byte also refreshes the READ
// deadline of the peer it was forwarded to, which is what makes the window
// bound the TUNNEL instead of one half of it. Both peers silent is still
// reclaimed — that is the case the window exists for.
//
// idle <= 0 sets no deadline at all (the host pipe: a model's silence before
// its first byte is not a dead peer). Not now+0, which times out at once.
func copyIdle(dst, src net.Conn, idle time.Duration) (int64, error) {
	buf := make([]byte, 32<<10)
	var total int64
	for {
		if idle > 0 {
			if err := src.SetReadDeadline(time.Now().Add(idle)); err != nil {
				return total, err
			}
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if idle > 0 {
				if err := dst.SetWriteDeadline(time.Now().Add(idle)); err != nil {
					return total, err
				}
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return total, werr
			}
			total += int64(n)
			// Deadline setters are goroutine-safe, and one set while a Read is
			// already blocked re-arms that Read rather than waiting it out.
			if idle > 0 {
				_ = dst.SetReadDeadline(time.Now().Add(idle))
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return total, nil
			}
			return total, rerr
		}
	}
}
