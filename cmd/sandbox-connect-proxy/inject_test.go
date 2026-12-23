package main

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// testAllow covers the requests the tests below send through a keyed injector.
var testAllow = []injectRule{{"POST", "/api/v1"}, {"GET", "/stream"}, {"GET", "/x"}, {"GET", "/v1/messages"}}

// startInjector fronts upstream with the injector and returns its base URL.
func startInjector(t *testing.T, upstream *httptest.Server, key string) string {
	t.Helper()
	u, _, err := parseUpstream(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(newInjector(u, staticKey(key), upstream.Client().Transport, testAllow, nil))
	t.Cleanup(front.Close)
	return front.URL
}

func TestInjectReplacesTheAgentsAuthorization(t *testing.T) {
	type seen struct{ auth, host, path, xff string }
	got := make(chan seen, 1)
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- seen{r.Header.Get("Authorization"), r.Host, r.URL.Path, r.Header.Get("X-Forwarded-For")}
	}))
	defer up.Close()
	base := startInjector(t, up, "real-key")

	req, _ := http.NewRequest("POST", base+"/api/v1/chat/completions", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer sandbox-placeholder")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	s := <-got
	if s.auth != "Bearer real-key" {
		t.Errorf("upstream saw Authorization %q, want the injected key", s.auth)
	}
	if want := strings.TrimPrefix(up.URL, "https://"); s.host != want {
		t.Errorf("upstream saw Host %q, want %q (not the loopback listener's)", s.host, want)
	}
	if s.path != "/api/v1/chat/completions" {
		t.Errorf("upstream saw path %q", s.path)
	}
	if s.xff != "" {
		t.Errorf("X-Forwarded-For %q reached the upstream", s.xff)
	}
}

// A streamed completion must reach the agent event by event, not when the
// upstream finishes.
func TestInjectStreamsResponses(t *testing.T) {
	release := make(chan struct{})
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: first\n\n"))
		w.(http.Flusher).Flush()
		<-release
		w.Write([]byte("data: second\n\n"))
	}))
	defer up.Close()
	defer close(release)
	base := startInjector(t, up, "k")

	resp, err := http.Get(base + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(resp.Body).ReadString('\n')
		line <- s
	}()
	select {
	case s := <-line:
		if s != "data: first\n" {
			t.Errorf("first line %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first event did not arrive while the upstream held the response open")
	}
}

func TestInjectUpstreamFailureIs502(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	base := startInjector(t, up, "k")
	up.Close()
	resp, err := http.Get(base + "/x")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status %d, want 502", resp.StatusCode)
	}
}

func TestParseUpstream(t *testing.T) {
	for _, s := range []string{"https://openrouter.ai", "https://openrouter.ai/", "https://127.0.0.1:8443"} {
		u, _, err := parseUpstream(s)
		if err != nil {
			t.Errorf("%q: %v", s, err)
			continue
		}
		if u.Path != "" {
			t.Errorf("%q: path %q kept", s, u.Path)
		}
	}
	for _, s := range []string{
		"http://openrouter.ai",         // the key would cross the wire in clear
		"https://openrouter.ai/api/v1", // a path belongs in the agent's base URL
		"https://openrouter.ai?x=1",
		"https://u:p@openrouter.ai",
		"https://",
		"openrouter.ai",
		"unix:relative/sock", // resolved against whatever the cwd is
	} {
		if _, _, err := parseUpstream(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestParseUpstreamUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the relay socket is Unix only (relay_unix.go)")
	}
	u, p, err := parseUpstream("unix:/run/harness-relay/sock")
	if err != nil {
		t.Fatal(err)
	}
	if p != "/run/harness-relay/sock" || u.String() != "http://"+relayHost {
		t.Errorf("got %q %q", u, p)
	}
}

// The container half of the relay path: no credential is added, and the
// agent's placeholder does not travel on either.
func TestInjectToRelaySocketCarriesNoCredential(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan http.Header, 1)
	relay := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Clone()
	})}
	go relay.Serve(ln)
	defer relay.Close()
	u, p, _ := parseUpstream("unix:" + sock)
	front := httptest.NewServer(newInjector(u, nil, injectTransport(p), nil, nil))
	defer front.Close()

	req, _ := http.NewRequest("POST", front.URL+"/v1/messages", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer sk-ant-oat01-sandbox-placeholder")
	req.Header.Set("X-Api-Key", "placeholder")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	h := <-got
	if h.Get("Authorization") != "" || h.Get("X-Api-Key") != "" {
		t.Errorf("the relay received credentials: %v", h)
	}
}

func TestInjectKeyFailureIs502AndSendsNothing(t *testing.T) {
	hit := false
	up := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer up.Close()
	u, _, _ := parseUpstream(up.URL)
	failing := func() (string, error) { return "", errors.New("credential file unreadable") }
	front := httptest.NewServer(newInjector(u, failing, up.Client().Transport, testAllow, nil))
	defer front.Close()
	resp, err := http.Get(front.URL + "/v1/messages")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway || hit {
		t.Errorf("status %d, upstream reached=%v; want 502 and no request", resp.StatusCode, hit)
	}
}

func TestParseInjectAllow(t *testing.T) {
	got, err := parseInjectAllow(" POST /v1/messages , GET  /api/v1/models/ ")
	if err != nil {
		t.Fatal(err)
	}
	want := []injectRule{{"POST", "/v1/messages"}, {"GET", "/api/v1/models/"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if r, err := parseInjectAllow("  "); r != nil || err != nil {
		t.Errorf("blank: %v %v", r, err)
	}
	for _, s := range []string{
		"/v1/messages",            // no method
		"post /v1/messages",       // lower case
		"POST v1/messages",        // not absolute
		"POST /",                  // every path
		"POST /v1/../admin",       // not clean
		"POST /v1/%2e%2e",         // percent-encoding
		"POST /v1/messages extra", // three fields
		"POST /v1/messages,",      // empty entry
	} {
		if _, err := parseInjectAllow(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

// captureLog collects what logf writes until the test ends.
func captureLog(t *testing.T) func() string {
	t.Helper()
	var mu sync.Mutex
	var b strings.Builder
	old := logOut
	logOut = writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return b.Write(p) })
	t.Cleanup(func() { logOut = old })
	return func() string { mu.Lock(); defer mu.Unlock(); return b.String() }
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// The issue's case: a path of the provider's host that is not its API, such as
// a CDN's /cdn-cgi/trace, never reaches it, and the credential is not read for
// it. The allowed request beside it is the positive control.
func TestInjectRefusesWhatItsRulesDoNotName(t *testing.T) {
	logs := captureLog(t)
	var hits []string
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
	}))
	defer up.Close()
	u, _, _ := parseUpstream(up.URL)
	keyReads := 0
	key := func() (string, error) { keyReads++; return "real", nil }
	front := httptest.NewServer(newInjector(u, key, up.Client().Transport, []injectRule{{"POST", "/v1/messages"}}, nil))
	defer front.Close()

	do := func(method, path string, hdr ...string) int {
		req, _ := http.NewRequest(method, front.URL+path, strings.NewReader("{}"))
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/cdn-cgi/trace"},
		{"GET", "/v1/messages"},                      // the path, another method
		{"POST", "/v1/messagesX"},                    // not under the prefix
		{"POST", "/v1/messages/../../cdn-cgi/trace"}, // dot segments (the client may clean them; either way not forwarded as such)
		{"POST", "/v1/messages/%2e%2e/cdn-cgi/trace"},
		{"POST", "/v1//messages"},
	} {
		if got := do(tc.method, tc.path); got != http.StatusForbidden {
			t.Errorf("%s %s = %d, want 403", tc.method, tc.path, got)
		}
	}
	if got := do("POST", "/v1/messages", "Upgrade", "websocket", "Connection", "Upgrade"); got != http.StatusForbidden {
		t.Errorf("an upgrade on an allowed path = %d, want 403", got)
	}
	if len(hits) != 0 || keyReads != 0 {
		t.Fatalf("refused requests reached the upstream %v and read the key %d times", hits, keyReads)
	}
	if !strings.Contains(logs(), "DENY  inject GET "+u.Host+" /cdn-cgi/trace") {
		t.Errorf("no DENY line for /cdn-cgi/trace in the log:\n%s", logs())
	}

	for _, p := range []string{"/v1/messages?beta=true", "/v1/messages/count_tokens"} {
		if got := do("POST", p); got != http.StatusOK {
			t.Errorf("POST %s = %d, want 200", p, got)
		}
	}
	if len(hits) != 2 || hits[0] != "POST /v1/messages Bearer real" || hits[1] != "POST /v1/messages/count_tokens Bearer real" {
		t.Errorf("upstream saw %v", hits)
	}
}

// With a credential to add and no rules, nothing is forwarded: the empty list
// is not "everything".
func TestInjectWithAKeyAndNoRulesForwardsNothing(t *testing.T) {
	hit := false
	up := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer up.Close()
	u, _, _ := parseUpstream(up.URL)
	front := httptest.NewServer(newInjector(u, staticKey("k"), up.Client().Transport, nil, nil))
	defer front.Close()
	resp, err := http.Post(front.URL+"/v1/messages", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || hit {
		t.Errorf("status %d, upstream reached=%v; want 403 and no request", resp.StatusCode, hit)
	}
}

// The container's half of the relay path adds no credential and leaves the
// rules to the relay, but an upgrade is still refused there.
func TestInjectToRelayPassesEveryPathButNoUpgrade(t *testing.T) {
	var paths []string
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
	}))
	defer relay.Close()
	u, _ := url.Parse(relay.URL)
	front := httptest.NewServer(newInjector(u, nil, relay.Client().Transport, nil, nil))
	defer front.Close()
	for _, p := range []string{"/v1/messages", "/cdn-cgi/trace", relayHealthPath} {
		resp, err := http.Get(front.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if len(paths) != 3 {
		t.Errorf("the relay saw %v, want all three", paths)
	}
	req, _ := http.NewRequest("GET", front.URL+"/v1/messages", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || len(paths) != 3 {
		t.Errorf("an upgrade: status %d, relay saw %v; want 403 and nothing new", resp.StatusCode, paths)
	}
}

func TestInjectAllowSpecExitCodes(t *testing.T) {
	for spec, want := range map[string]int{
		"POST /v1/messages,GET /v1/models": 0,
		"":                                 0, // no extra rules
		"/v1/messages":                     2,
		"POST /v1/../x":                    2,
	} {
		if got := runInjectAllowSpec([]string{spec}); got != want {
			t.Errorf("inject-allow-spec %q = %d, want %d", spec, got, want)
		}
	}
	// With the second argument the binary is also known to check bodies.
	for arg, want := range map[string]int{"web-search=on": 0, "web-search=off": 0, "web-search=maybe": 2, "": 2} {
		if got := runInjectAllowSpec([]string{"POST /v1/messages", arg}); got != want {
			t.Errorf("inject-allow-spec SPEC %q = %d, want %d", arg, got, want)
		}
	}
	if got := runInjectAllowSpec(nil); got != 2 {
		t.Errorf("no argument = %d, want 2", got)
	}
}
