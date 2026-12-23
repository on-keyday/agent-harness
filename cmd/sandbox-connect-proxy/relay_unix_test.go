//go:build unix

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func writeCreds(t *testing.T, path, tok string, exp time.Time) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"claudeAiOauth": map[string]any{
		"accessToken": tok, "refreshToken": "r", "expiresAt": exp.UnixMilli()}})
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeClaude stands in for `claude auth status --json`: it counts its runs and
// rewrites the credential file with a fresh token, as the real CLI does — by
// renaming a staged file over it, which is claude's path whenever the rename
// succeeds (on the host it does). A plain `>` would truncate first, and a
// reader landing in between sees an empty file: TestRelayWaitsOutAnInPlaceRewrite
// covers that case on its own.
func fakeClaude(t *testing.T, dir, creds string) (bin string, runs func() int) {
	t.Helper()
	count := filepath.Join(dir, "runs")
	bin = filepath.Join(dir, "claude")
	exp := time.Now().Add(8 * time.Hour).UnixMilli()
	script := fmt.Sprintf("#!/bin/sh\n[ \"$*\" = \"auth status --json\" ] || exit 9\necho x >>%q\n"+
		"printf '%%s' '{\"claudeAiOauth\":{\"accessToken\":\"fresh\",\"refreshToken\":\"r2\",\"expiresAt\":%d}}' >%q && mv %q %q\n",
		count, exp, creds+".tmp", creds+".tmp", creds)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, func() int {
		b, _ := os.ReadFile(count)
		return strings.Count(string(b), "x")
	}
}

func newCreds(t *testing.T) (*claudeCreds, func() int) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".credentials.json")
	bin, runs := fakeClaude(t, dir, path)
	return &claudeCreds{path: path, bin: bin, lock: filepath.Join(dir, "lock"),
		refreshBefore: 5 * time.Minute, now: time.Now, sleep: time.Sleep}, runs
}

func TestRelayUsesAFreshTokenAsIs(t *testing.T) {
	c, runs := newCreds(t)
	writeCreds(t, c.path, "current", time.Now().Add(2*time.Hour))
	if k, err := c.key(); err != nil || k != "current" {
		t.Fatalf("key = %q, %v", k, err)
	}
	if runs() != 0 {
		t.Error("refreshed a token two hours from expiry")
	}
}

func TestRelayHasTheCLIRefreshNearExpiry(t *testing.T) {
	for _, left := range []time.Duration{3 * time.Minute, -time.Minute} {
		t.Run(left.String(), func(t *testing.T) {
			c, runs := newCreds(t)
			writeCreds(t, c.path, "stale", time.Now().Add(left))
			if k, err := c.key(); err != nil || k != "fresh" {
				t.Fatalf("key = %q, %v; want the token the CLI wrote", k, err)
			}
			if runs() != 1 {
				t.Errorf("auth status ran %d times, want 1", runs())
			}
		})
	}
}

// Every request of a busy agent arrives at once around expiry; the CLI must
// still run once, not once per request.
func TestRelayRefreshesOnceUnderConcurrency(t *testing.T) {
	c, runs := newCreds(t)
	writeCreds(t, c.path, "stale", time.Now().Add(time.Minute))
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if k, err := c.key(); err != nil || k != "fresh" {
				t.Errorf("key = %q, %v", k, err)
			}
		}()
	}
	wg.Wait()
	if runs() != 1 {
		t.Errorf("auth status ran %d times, want 1", runs())
	}
}

// A file the host's claude rewrites between requests is read anew: the relay
// holds no token of its own.
func TestRelayRereadsTheFileEachRequest(t *testing.T) {
	c, _ := newCreds(t)
	writeCreds(t, c.path, "one", time.Now().Add(time.Hour))
	k1, _ := c.key()
	writeCreds(t, c.path, "two", time.Now().Add(time.Hour))
	k2, _ := c.key()
	if k1 != "one" || k2 != "two" {
		t.Errorf("got %q then %q", k1, k2)
	}
}

func TestRelayFailedRefreshStillSendsWhatItHas(t *testing.T) {
	c, _ := newCreds(t)
	c.bin = "/nonexistent/claude"
	writeCreds(t, c.path, "expired", time.Now().Add(-time.Minute))
	if k, err := c.key(); err != nil || k != "expired" {
		t.Errorf("key = %q, %v; want the expired token (the upstream's 401 says more than a 502)", k, err)
	}
}

func TestRelayRefusesAFileWithoutAnOAuthToken(t *testing.T) {
	c, _ := newCreds(t)
	if err := os.WriteFile(c.path, []byte(`{"other":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.key(); err == nil || !strings.Contains(err.Error(), "accessToken") {
		t.Errorf("err = %v", err)
	}
}

// claude falls back to truncating the file and writing into it when its rename
// fails (EBUSY on a single-file bind mount: a --mount-auth --history-window
// sandbox's claude refreshing the same host file). A request landing between
// the truncate and the write reads an empty file; it is read again rather than
// answered with a 502.
func TestRelayWaitsOutAnInPlaceRewrite(t *testing.T) {
	c, _ := newCreds(t)
	if err := os.WriteFile(c.path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waits := 0
	c.sleep = func(time.Duration) {
		waits++
		if waits == 2 {
			writeCreds(t, c.path, "rewritten", time.Now().Add(time.Hour))
		}
	}
	if k, err := c.key(); err != nil || k != "rewritten" {
		t.Fatalf("key = %q, %v; want the token written after the truncate", k, err)
	}
}

// A file that stays unparsable is not waited on for ever.
func TestRelayGivesUpOnAFileThatStaysTorn(t *testing.T) {
	c, _ := newCreds(t)
	if err := os.WriteFile(c.path, []byte(`{"claudeAiOauth":{"accessT`), 0o600); err != nil {
		t.Fatal(err)
	}
	waits := 0
	c.sleep = func(time.Duration) { waits++ }
	if _, err := c.key(); err == nil {
		t.Fatal("a torn file read as a token")
	}
	if waits != tornRereads {
		t.Errorf("waited %d times, want %d", waits, tornRereads)
	}
}

// The relay is a service on the operator's machine in the tunnel design: nothing starts it per
// container, so it needs no parent to outlive, it answers a health check of its own that
// "the relay is there" can mean, and it ends cleanly when it is stopped.

func shortTempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "rl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func unixClient(sock string) *http.Client {
	return &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}}}
}

// "The relay answers" must not depend on the provider or on the credential: a connect to the
// tunnel's socket succeeds whenever sshd's listener is there, with the relay behind it dead,
// and a health check that read the token or called the provider would say the opposite of
// what it is for when the login is expired or the provider is down.
func TestRelayHealthAnswersWithoutTouchingCredentialsOrUpstream(t *testing.T) {
	var upstreamHits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("a proxied request reached the upstream with Authorization %q", r.Header.Get("Authorization"))
		}
		w.WriteHeader(204)
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	keyCalls := 0
	allow, err := parseInjectAllow(relayKinds["claude"].allow)
	if err != nil {
		t.Fatal(err)
	}
	h := relayMux(newInjector(u, func() (string, error) { keyCalls++; return "tok", nil }, http.DefaultTransport, allow, nil))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", relayHealthPath, nil))
	if rec.Code != 200 {
		t.Fatalf("health = %d, want 200", rec.Code)
	}
	if upstreamHits != 0 || keyCalls != 0 {
		t.Fatalf("health reached the upstream %d time(s) and read the credential %d time(s)", upstreamHits, keyCalls)
	}

	// The positive control: every other path still goes through the injector to the upstream.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/messages", nil))
	if rec.Code != 204 || upstreamHits != 1 || keyCalls != 1 {
		t.Fatalf("a proxied request: status %d, upstream hits %d, key calls %d; want 204, 1, 1", rec.Code, upstreamHits, keyCalls)
	}
}

func relayArgs(t *testing.T, sock string, extra ...string) []string {
	t.Helper()
	dir := shortTempDir(t)
	creds := filepath.Join(dir, "c.json")
	writeCreds(t, creds, "tok", time.Now().Add(2*time.Hour))
	return append([]string{"--kind", "claude", "--socket", sock, "--upstream", "https://127.0.0.1:1",
		"--credentials", creds, "--agent-bin", "/bin/true", "--lock", filepath.Join(dir, "lock")}, extra...)
}

func waitForSocket(t *testing.T, sock string) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(sock); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no socket at %s", sock)
}

func TestRelayWithoutParentPidKeepsServingUntilStopped(t *testing.T) {
	sock := filepath.Join(shortTempDir(t), "s")
	stop := make(chan os.Signal, 1)
	done := make(chan int, 1)
	go func() { done <- runRelayWith(relayArgs(t, sock), stop) }()
	waitForSocket(t, sock)
	time.Sleep(1200 * time.Millisecond) // the parent watcher polls every second: there is none to outlive
	resp, err := unixClient(sock).Get("http://relay" + relayHealthPath)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("health after 1.2 s with no parent pid: %v %v", resp, err)
	}
	stop <- syscall.SIGTERM
	select {
	case rc := <-done:
		if rc != 0 {
			t.Errorf("exit code after a stop = %d, want 0", rc)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the relay did not stop on SIGTERM")
	}
	if _, err := os.Stat(sock); err == nil {
		t.Error("the socket file was left behind")
	}
}

func TestRelayKindsAllowParses(t *testing.T) {
	for name, k := range relayKinds {
		if rules, err := parseInjectAllow(k.allow); err != nil || len(rules) == 0 {
			t.Errorf("relayKinds[%q].allow = %q: %v, %d rules", name, k.allow, err, len(rules))
		}
	}
}

// The relay as the wrapper starts it: its kind's rules plus --allow. Its upstream
// (127.0.0.1:1) refuses connections, so a request the relay sends on is a 502 and one it
// refuses is a 403: the two outcomes are told apart without a provider.
func TestRelayForwardsOnlyItsKindsRulesAndAllow(t *testing.T) {
	sock := filepath.Join(shortTempDir(t), "s")
	stop := make(chan os.Signal, 1)
	done := make(chan int, 1)
	go func() { done <- runRelayWith(relayArgs(t, sock, "--allow", "GET /v1/models"), stop) }()
	waitForSocket(t, sock)
	defer func() { stop <- syscall.SIGTERM; <-done }()
	c := unixClient(sock)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"POST", "/v1/messages?beta=true", 502},    // the kind's rule
		{"POST", "/v1/messages/count_tokens", 502}, // under it
		{"GET", "/v1/models", 502},                 // --allow
		{"GET", "/cdn-cgi/trace", 403},
		{"GET", "/v1/messages", 403},
		{"POST", "/v1/models", 403},
		{"POST", "/v1/messagesX", 403},
	} {
		var body io.Reader
		if tc.method == "POST" { // a GET with a body is refused for the body
			body = strings.NewReader("{}")
		}
		req, _ := http.NewRequest(tc.method, "http://relay"+tc.path, body)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, resp.StatusCode, tc.want)
		}
	}
}

// The relay as the wrapper starts it reads bodies without being asked, and
// --web-search off adds web search to what it refuses (502 = sent on, as above).
func TestRelayReadsBodies(t *testing.T) {
	const search = `{"tools":[{"type":"web_search_20250305"}]}`
	for _, tc := range []struct {
		name string
		args []string
		want map[string]int
	}{
		{"default", nil, map[string]int{`{}`: 502, search: 502, `{"mcp_servers":[{}]}`: 403}},
		{"off", []string{"--web-search", "off"}, map[string]int{`{}`: 502, search: 403, `{"mcp_servers":[{}]}`: 403}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := filepath.Join(shortTempDir(t), "s")
			stop := make(chan os.Signal, 1)
			done := make(chan int, 1)
			go func() { done <- runRelayWith(relayArgs(t, sock, tc.args...), stop) }()
			waitForSocket(t, sock)
			defer func() { stop <- syscall.SIGTERM; <-done }()
			for body, want := range tc.want {
				resp, err := unixClient(sock).Post("http://relay/v1/messages", "application/json", strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != want {
					t.Errorf("%s = %d, want %d", body, resp.StatusCode, want)
				}
			}
		})
	}
	if rc := runRelayWith(relayArgs(t, filepath.Join(shortTempDir(t), "s"), "--web-search", "no"), make(chan os.Signal)); rc != 2 {
		t.Errorf("--web-search no: exit %d, want 2", rc)
	}
}

func TestRelayRefusesAMalformedAllow(t *testing.T) {
	sock := filepath.Join(shortTempDir(t), "s")
	if rc := runRelayWith(relayArgs(t, sock, "--allow", "/v1/models"), make(chan os.Signal)); rc != 2 {
		t.Errorf("exit %d, want 2", rc)
	}
	if _, err := os.Stat(sock); err == nil {
		t.Error("the relay listened despite the refusal")
	}
}

// With --parent-pid the behaviour is the wrapper's: the relay ends with its parent.
func TestRelayWithAParentPidStillExitsWithTheParent(t *testing.T) {
	parent := exec.Command("sleep", "30")
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() { parent.Wait(); close(reaped) }()
	sock := filepath.Join(shortTempDir(t), "s")
	done := make(chan int, 1)
	go func() {
		done <- runRelayWith(relayArgs(t, sock, "--parent-pid", fmt.Sprint(parent.Process.Pid)), make(chan os.Signal))
	}()
	waitForSocket(t, sock)
	select {
	case <-done:
		t.Fatal("the relay ended while its parent was alive")
	case <-time.After(300 * time.Millisecond):
	}
	parent.Process.Kill()
	<-reaped
	select {
	case rc := <-done:
		if rc != 0 {
			t.Errorf("exit code once the parent is gone = %d, want 0", rc)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the relay outlived its parent")
	}
}
