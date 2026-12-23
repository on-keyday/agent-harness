package main

// The credential injector: a plain-HTTP reverse proxy on loopback that
// forwards every request to ONE upstream with the provider credential put in
// its Authorization header. The agent is configured with this listener as its
// API base URL and a placeholder key, so the real credential is held only by
// processes the agent's uid cannot read: this one, under the proxy uid, and
// PID 1 (measured 2026-10-29: /proc/<pid>/environ of both refuse the agent
// uid; probe.sh's config_credential re-measures it).
//
// Or by neither: with a `unix:` upstream this listener adds nothing and
// forwards to a socket the wrapper bind-mounts from the HOST, where the same
// binary's relay mode (relay_unix.go) adds the credential and makes the TLS
// connection. claude is wired that way, because its credential is a short-lived
// token the host's own claude keeps refreshing, which nothing inside the
// container could read fresh.
//
// What it does NOT stop: the agent can still SPEND the credential for as long
// as the container runs, on the methods and paths its allow rules name. What
// it stops is the credential leaving the container to be used afterwards or
// elsewhere — under mount auth the key file is readable and every allowlisted
// host (github.com among them) is a way out.
//
// The allow rules (injectRule) exist because until 2026-12-20 every path went
// out with the credential: /cdn-cgi/trace on the provider's CDN answered with
// the host's public address, and a pi agent read openrouter.ai's /docs and
// /api/v1/models through the injector (measured in the proxy logs). Any path
// of that host that echoes request headers would hand the agent the
// credential. The agent talks plain HTTP to this listener, so unlike a CONNECT
// tunnel the method and path can be read here, and so can the body, which can
// have the PROVIDER contact a third party (inject_body.go).
//
// Plain HTTP on loopback rather than CONNECT: a CONNECT tunnel carries TLS end
// to end, so a header can only be added by terminating that TLS (a MITM CA in
// the agent's trust store). Pointing the agent at http://127.0.0.1 keeps the
// TLS where it was — between this process (or the relay) and the upstream.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// keyFunc returns the credential for one request. Called per request, so a
// source that changes underneath (the relay's credential file) is read fresh.
type keyFunc func() (string, error)

func staticKey(k string) keyFunc { return func() (string, error) { return k, nil } }

// relayHost is the Host the container side sends to the relay socket. The
// relay replaces it with the upstream's; it only has to be a valid name.
const relayHost = "sandbox-relay"

// parseUpstream accepts an https origin, or `unix:<absolute path>` for the
// host relay, and nothing else. A path would be joined in front of every
// request path, which nothing here needs (the agent's base URL carries the
// path), and plain http to a remote host would put the credential on the wire
// in the clear. For unix it returns the socket path and an http target whose
// host is relayHost.
func parseUpstream(s string) (target *url.URL, unixPath string, err error) {
	s = strings.TrimSpace(s)
	if p, ok := strings.CutPrefix(s, "unix:"); ok {
		if !filepath.IsAbs(p) {
			return nil, "", errors.New("unix: needs an absolute socket path")
		}
		return &url.URL{Scheme: "http", Host: relayHost}, p, nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, "", err
	}
	switch {
	case u.Scheme != "https":
		return nil, "", errors.New("scheme must be https (or unix:<path> for the relay)")
	case u.Host == "":
		return nil, "", errors.New("no host")
	case u.Path != "" && u.Path != "/", u.RawQuery != "", u.User != nil:
		return nil, "", errors.New("must be an origin (https://host[:port]) alone")
	}
	u.Path = ""
	return u, "", nil
}

// injectRule lets one method through under one path prefix, in pathAllowed's
// sense: the prefix itself and the paths under it, clean paths only.
type injectRule struct {
	method string
	prefix string
}

func (r injectRule) String() string { return r.method + " " + r.prefix }

var injectMethodRe = regexp.MustCompile(`^[A-Z]+$`)

// parseInjectAllow parses "METHOD /PREFIX[,METHOD /PREFIX...]", the form of
// the relay's --allow, SANDBOX_INJECT_ALLOW and the wrapper's
// HARNESS_SANDBOX_INJECT_ALLOW_<AGENT>. A blank spec is no rules and no error.
func parseInjectAllow(spec string) ([]injectRule, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	var out []injectRule
	for _, raw := range strings.Split(spec, ",") {
		f := strings.Fields(raw)
		if len(f) != 2 || !injectMethodRe.MatchString(f[0]) || !validPrefix(f[1]) {
			return nil, fmt.Errorf("%q: not METHOD /PREFIX (an upper-case method, then a clean path of [A-Za-z0-9._~/-] other than /)", strings.TrimSpace(raw))
		}
		out = append(out, injectRule{method: f[0], prefix: f[1]})
	}
	return out, nil
}

// runInjectAllowSpec is `sandbox-connect-proxy inject-allow-spec SPEC
// [web-search=on|off]`: the rules on one line as the injector logs them; exit 2
// naming the bad entry.
// The wrapper and kvm-runner run it on the host binary before anything
// starts, to refuse a malformed rule with its reason, and to find a binary
// built before the rules, which does not know the subcommand (a container's
// proxy under firecracker, and the relay, are that host binary). The second
// argument does the same for the body check: a binary without it takes one
// argument only and answers with its usage.
func runInjectAllowSpec(args []string) int {
	if len(args) != 1 && len(args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: sandbox-connect-proxy inject-allow-spec SPEC [web-search=on|off]")
		return 2
	}
	rules, err := parseInjectAllow(args[0])
	if err == nil && len(args) == 2 {
		v, ok := strings.CutPrefix(args[1], "web-search=")
		if !ok {
			v = args[1]
		}
		_, err = parseWebSearch(v)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "inject-allow-spec: %v\n", err)
		return 2
	}
	fmt.Println(joinInjectAllow(rules))
	return 0
}

func joinInjectAllow(rules []injectRule) string {
	s := make([]string, len(rules))
	for i, r := range rules {
		s[i] = r.String()
	}
	return strings.Join(s, ",")
}

// injectAllowed: a request asking for no protocol upgrade whose method and
// path one rule names. An upgrade is refused whatever its path: after a 101
// the connection is a byte stream nothing here reads again (as in host-http).
func injectAllowed(rules []injectRule, r *http.Request) bool {
	if r.Header.Get("Upgrade") != "" {
		return false
	}
	for _, x := range rules {
		if r.Method == x.method && pathAllowed([]string{x.prefix}, r.URL) {
			return true
		}
	}
	return false
}

// relayHealthPath is answered by the relay itself, before its injector: 200, without reading the
// credential source and without contacting the upstream. It is what "the relay answers" means to
// whoever checks it through the tunnel and the per-container link (a connect to the tunnel's socket
// succeeds whenever sshd's listener exists, with the relay behind it dead).
const relayHealthPath = "/__relay/health"

// newInjector forwards to upstream through rt. With key nil it forwards the
// request with the agent's own Authorization removed (the relay adds the real
// one); otherwise it sets Authorization: Bearer <key()> on each request.
//
// allow is what may be forwarded; anything else is a 403 and a DENY line, and
// the upstream never sees it. A request upgrading its protocol is refused
// always. The one injector that forwards with no rules is the container's half
// of the relay path (key nil, allow nil): it adds nothing, and the relay it
// forwards to checks its own rules before adding the credential. With a key,
// no rules forwards nothing.
//
// body is the check of what an allowed request's body asks the provider to do
// (inject_body.go), nil for none. It runs before the credential is read. A
// request it passes is sent on byte for byte, after the whole body arrived.
func newInjector(upstream *url.URL, key keyFunc, rt http.RoundTripper, allow []injectRule, body *bodyRules) http.Handler {
	rp := &httputil.ReverseProxy{
		// Rewrite, not Director: it adds no X-Forwarded-* headers, so the
		// upstream learns nothing about the container, and SetURL also sets
		// the outbound Host to the upstream's.
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(upstream)
			r.Out.Header.Del("Authorization")
			r.Out.Header.Del("X-Api-Key")
		},
		// No FlushInterval: ReverseProxy already flushes every write of a
		// text/event-stream or unknown-length response, which is what a
		// streamed completion is (measured: setting it changed nothing).
		Transport: authTransport{rt, key},
		ModifyResponse: func(resp *http.Response) error {
			logf("INJECT %s %s %s -> %d", resp.Request.Method, upstream.Host, resp.Request.URL.Path, resp.StatusCode)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			logf("FAIL  inject %s %s %s (%v)", r.Method, upstream.Host, r.URL.Path, err)
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	passAll := key == nil && allow == nil
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (passAll && r.Header.Get("Upgrade") == "") || injectAllowed(allow, r) {
			if body != nil {
				// The container's half of the relay path has no path rules of
				// its own: an endpoint without body rules is the relay's to refuse.
				rc := http.NewResponseController(w)
				_ = rc.SetReadDeadline(time.Now().Add(bodyReadTimeout))
				held, err := body.inspect(r, passAll || exactRule(allow, r))
				defer body.held.Add(-held)
				_ = rc.SetReadDeadline(time.Time{})
				if err != nil {
					logf("DENY  inject %s %s %s: %v", r.Method, upstream.Host, r.URL.EscapedPath(), err)
					writeBodyRefusal(w, err)
					return
				}
			}
			rp.ServeHTTP(w, r)
			return
		}
		logf("DENY  inject %s %s %s", r.Method, upstream.Host, r.URL.EscapedPath())
		w.WriteHeader(http.StatusForbidden)
	})
}

// authTransport adds the credential at send time rather than in Rewrite, so a
// key source that fails (an unreadable credential file) fails the request with
// a 502 and a logged reason instead of sending it without one.
type authTransport struct {
	base http.RoundTripper
	key  keyFunc
}

func (t authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.key == nil {
		return t.base.RoundTrip(r)
	}
	k, err := t.key()
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+k)
	return t.base.RoundTrip(r)
}

// injectTransport dials tcp4 for the reason handle() does (a v6 attempt burns
// the whole connect timeout first), or the relay's socket when unixPath is
// set. There is no response or idle deadline: a model may think for minutes
// before its first byte. A peer that vanished without a FIN is caught by TCP
// keepalive instead.
func injectTransport(unixPath string) *http.Transport {
	d := &net.Dialer{Timeout: dialTimeout, KeepAlive: keepAlivePeriod}
	return &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if unixPath != "" {
				return d.DialContext(ctx, "unix", unixPath)
			}
			return d.DialContext(ctx, "tcp4", addr)
		},
		ForceAttemptHTTP2:   unixPath == "",
		TLSHandshakeTimeout: dialTimeout,
	}
}

func serveInject(ln net.Listener, upstream *url.URL, unixPath string, key keyFunc, allow []injectRule, body *bodyRules) {
	srv := &http.Server{
		Handler:           newInjector(upstream, key, injectTransport(unixPath), allow, body),
		ReadHeaderTimeout: headerTimeout,
	}
	logf("inject: stopped: %v", srv.Serve(ln))
}
