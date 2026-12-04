package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseHostHTTP(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"8090", "8090"},
		{"9000,8090/v1/", "8090/v1/,9000"},
		{"8090/v1/,8090/health,8090/v1/", "8090/health,8090/v1/"},
		{"65535,1", "1,65535"},
		{"", ""},
		{"  ", ""},
	} {
		ps, err := parseHostHTTP(c.in)
		if err != nil {
			t.Errorf("parseHostHTTP(%q): %v", c.in, err)
			continue
		}
		if got := formatHostHTTP(ps); got != c.want {
			t.Errorf("parseHostHTTP(%q) formats as %q, want %q", c.in, got, c.want)
		}
	}
	for _, bad := range []string{"0", "65536", "080", "x", "8090/", "8090/v1/../x", "8090/./v1",
		"8090//v1", "8090/v1%2f", "8090/v 1", "8090,", ",8090", "8090,8090/v1/", "8090/v1/,8090", "18080x", "-1"} {
		_, err := parseHostHTTP(bad)
		if err == nil {
			t.Errorf("parseHostHTTP(%q) accepted", bad)
			continue
		}
		named := strings.Contains(err.Error(), "empty entry")
		for _, e := range strings.Split(bad, ",") {
			if e = strings.TrimSpace(e); e != "" && strings.Contains(err.Error(), `"`+e+`"`) {
				named = true
			}
		}
		if !named {
			t.Errorf("parseHostHTTP(%q) = %v, want the error to name an entry", bad, err)
		}
	}
}

func TestParseHostHTTPTrimsSpaces(t *testing.T) {
	ps, err := parseHostHTTP(" 8090 , 9000/v1/ ")
	if err != nil {
		t.Fatal(err)
	}
	if got := formatHostHTTP(ps); got != "8090,9000/v1/" {
		t.Errorf("got %q", got)
	}
}

func TestHostHTTPSocket(t *testing.T) {
	if got := hostHTTPSocket(hostHTTPSocketDir, 8090); got != "/run/harness-host-http/8090.sock" {
		t.Errorf("got %q", got)
	}
}

func TestPathAllowed(t *testing.T) {
	prefixes := []string{"/health", "/v1/"}
	for _, p := range []string{"/v1/", "/v1/chat/completions", "/v1/models?x=1", "/health", "/health/x"} {
		u, _ := url.Parse(p)
		if !pathAllowed(prefixes, u) {
			t.Errorf("%q refused", p)
		}
	}
	for _, p := range []string{"/", "/v1", "/v1x", "/v1/../slots", "/v1/./x", "/v1//x", "/v1/%2e%2e/slots", "/v1/a%2fb", "/healthz"} {
		u, _ := url.Parse(p)
		if pathAllowed(prefixes, u) {
			t.Errorf("%q allowed", p)
		}
	}
	for _, p := range []string{"/", "/slots", "/v1/../x"} {
		u, _ := url.Parse(p)
		if !pathAllowed(nil, u) {
			t.Errorf("%q refused without prefixes", p)
		}
	}
}

// unixUpstream serves h on a unix socket, as the host pipe's socket appears
// to the container's proxy, and returns the socket path.
func unixUpstream(t *testing.T, h http.Handler) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "8090.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

func hostHTTPFront(t *testing.T, sock string, prefixes []string) string {
	t.Helper()
	front := httptest.NewServer(newHostHTTPProxy(8090, prefixes, injectTransport(sock)))
	t.Cleanup(front.Close)
	return front.URL
}

func TestHostHTTPPassesHeadersAndRewritesHost(t *testing.T) {
	type seen struct{ auth, key, host, path, body, xff string }
	got := make(chan seen, 1)
	sock := unixUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- seen{r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"), r.Host, r.URL.Path, string(b), r.Header.Get("X-Forwarded-For")}
	}))
	req, _ := http.NewRequest("POST", hostHTTPFront(t, sock, []string{"/v1/"})+"/v1/chat/completions", strings.NewReader(`{"m":1}`))
	req.Header.Set("Authorization", "Bearer agent-key")
	req.Header.Set("X-Api-Key", "k")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	want := seen{"Bearer agent-key", "k", "127.0.0.1:8090", "/v1/chat/completions", `{"m":1}`, ""}
	if s := <-got; s != want {
		t.Errorf("upstream saw %+v, want %+v", s, want)
	}
}

func TestHostHTTPStreamsSSE(t *testing.T) {
	second := make(chan struct{})
	sock := unixUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: 1\n\n")
		w.(http.Flusher).Flush()
		<-second
		io.WriteString(w, "data: 2\n\n")
	}))
	resp, err := http.Get(hostHTTPFront(t, sock, nil) + "/v1/chat/completions")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	r := bufio.NewReader(resp.Body)
	done := make(chan string, 1)
	go func() { l, _ := r.ReadString('\n'); done <- l }()
	select {
	case l := <-done:
		if l != "data: 1\n" {
			t.Errorf("first line %q", l)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the first event was held back until the response ended")
	}
	close(second)
}

func TestHostHTTPRefusesOutsidePrefix(t *testing.T) {
	called := make(chan struct{}, 1)
	sock := unixUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called <- struct{}{} }))
	resp, err := http.Get(hostHTTPFront(t, sock, []string{"/v1/"}) + "/slots")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status %d, want 403", resp.StatusCode)
	}
	select {
	case <-called:
		t.Error("a refused request reached the upstream")
	default:
	}
}

func TestHostHTTPBadGatewayWhenPipeCloses(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "8090.sock") // nothing listens
	resp, err := http.Get(hostHTTPFront(t, sock, nil) + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status %d, want 502", resp.StatusCode)
	}
}

// An upgraded connection is a raw byte stream after the 101, so no later
// request on it is path-checked: under a prefix, an upgrade is refused.
func TestHostHTTPRefusesUpgradeUnderPrefix(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prefixes []string
		want     int
		reaches  bool
	}{
		{"prefix", []string{"/v1/"}, http.StatusForbidden, false},
		{"no prefix", nil, http.StatusOK, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := make(chan struct{}, 1)
			sock := unixUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called <- struct{}{} }))
			req, _ := http.NewRequest("GET", hostHTTPFront(t, sock, tc.prefixes)+"/v1/models", nil)
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "websocket")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Errorf("status %d, want %d", resp.StatusCode, tc.want)
			}
			select {
			case <-called:
				if !tc.reaches {
					t.Error("a refused upgrade reached the upstream")
				}
			default:
				if tc.reaches {
					t.Error("the request did not reach the upstream")
				}
			}
		})
	}
}
