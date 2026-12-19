//go:build unix

package main

// relay: the HOST half of claude's credential injection, started by
// agent-in-podman.sh for one container and gone with it.
//
//	sandbox-connect-proxy relay --kind claude --socket PATH --upstream https://api.anthropic.com \
//	    --credentials ~/.claude/.credentials.json --agent-bin BIN --parent-pid PID --lock FILE \
//	    [--allow 'METHOD /PREFIX,...']
//
// It sends on only the methods and paths its kind names (relayKinds) and --allow adds; any
// other request is a 403 and a DENY line, without the credential being read.
//
// It serves plain HTTP on a unix socket the wrapper bind-mounts into the
// container, where the proxy's inject listener forwards the agent's requests
// to it. For each request it asks its credential source for the current
// token and sends the request on with it, so the credential is never in the
// container. --kind picks the source (how the credential file reads, and how
// the agent is made to refresh it); claude is the one there is.
//
// claude's source never refreshes the token itself. The refresh token rotates on every use
// (a second client refreshing without writing back logs the CLI out), so the
// CLI stays its only owner: when the token is within refreshBefore of expiry,
// the relay runs `claude auth status --json` once, which refreshes and writes
// the file back (measured 2026-10-29, claude 2.1.312: with expiresAt one minute
// past, and again with three minutes left, both tokens changed and expiresAt
// moved 480 minutes out). Without that, a token nobody on the host refreshed
// expires after 8 hours and every request is a 401.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// credSource is what a --kind provides: the token for one request, and a
// check run at start so a relay that cannot serve says so while the wrapper
// is still waiting.
type credSource interface {
	key() (string, error)
	check() error
}

// relayKind is a credential source and the requests the relay sends on with its credential by
// default; --allow adds to them.
type relayKind struct {
	source func(path, agentBin, lock string, refreshBefore time.Duration) credSource
	allow  string
}

var relayKinds = map[string]relayKind{
	"claude": {
		source: func(path, agentBin, lock string, refreshBefore time.Duration) credSource {
			return &claudeCreds{path: path, bin: agentBin, lock: lock, refreshBefore: refreshBefore, now: time.Now, sleep: time.Sleep}
		},
		// Measured 2026-12-20, claude 2.1.353 in the sandbox, by the relay's INJECT lines: a
		// one-shot (also with --nonessential-traffic), and an interactive session with /model,
		// /context, /compact and a WebFetch sent POST /v1/messages and POST
		// /v1/messages/count_tokens and nothing else; so did the 11 older relay logs on that
		// host. The prefix covers both. The rest of claude's traffic (telemetry, WebFetch's
		// preflight) goes past the base URL, through the CONNECT proxy.
		allow: "POST /v1/messages",
	},
}

type claudeCreds struct {
	path          string // claude's .credentials.json
	bin           string // the host claude, for `auth status`
	lock          string // flock'd across relays so they refresh once between them
	refreshBefore time.Duration
	now           func() time.Time
	sleep         func(time.Duration)
	mu            sync.Mutex
}

// tornRereads bounds how often read waits out an unparsable file. claude
// renames a staged file over the credential file, so a reader sees the old
// file or the new one; but when the rename fails (EXDEV, EPERM, EEXIST or
// EBUSY — EBUSY on a single-file bind mount, which a --mount-auth
// --history-window sandbox gives its claude) it truncates the file and writes
// into it, and a read in between finds it empty or cut short. Read from claude
// 2.1.310; see docs/superpowers/specs/2026-10-26-sandbox-history-window-design.md.
// The gap is the writer's truncate-then-write of a few hundred bytes; 10
// rereads 10ms apart outlast a descheduled writer, and a file that is really
// broken fails every request anyway.
const (
	tornRereads   = 10
	tornRereadGap = 10 * time.Millisecond
)

// read returns the access token and its expiry, rereading a file that does not
// parse as JSON (tornRereads).
func (c *claudeCreds) read() (string, time.Time, error) {
	for i := 0; ; i++ {
		tok, exp, err := c.readOnce()
		var torn *json.SyntaxError
		if !errors.As(err, &torn) || i == tornRereads {
			return tok, exp, err
		}
		c.sleep(tornRereadGap)
	}
}

func (c *claudeCreds) readOnce() (string, time.Time, error) {
	b, err := os.ReadFile(c.path)
	if err != nil {
		return "", time.Time{}, err
	}
	var f struct {
		OAuth struct {
			AccessToken string `json:"accessToken"`
			ExpiresAt   int64  `json:"expiresAt"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return "", time.Time{}, fmt.Errorf("%s: %w", c.path, err)
	}
	if f.OAuth.AccessToken == "" {
		return "", time.Time{}, fmt.Errorf("%s holds no claudeAiOauth.accessToken (is claude logged in with /login?)", c.path)
	}
	return f.OAuth.AccessToken, time.UnixMilli(f.OAuth.ExpiresAt), nil
}

func (c *claudeCreds) check() error { _, _, err := c.read(); return err }

func (c *claudeCreds) fresh(exp time.Time) bool { return c.now().Add(c.refreshBefore).Before(exp) }

// key returns the current access token, having the CLI refresh it first when
// it is close to expiry. A failed refresh still returns the token read: the
// upstream's answer (a 401) is more informative to the agent than a 502.
func (c *claudeCreds) key() (string, error) {
	tok, exp, err := c.read()
	if err != nil || c.fresh(exp) {
		return tok, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if tok, exp, err = c.read(); err != nil || c.fresh(exp) {
		return tok, err
	}
	if err := c.refresh(); err != nil {
		logf("WARN relay: refresh: %v", err)
	}
	tok, exp, err = c.read()
	if err == nil && !c.now().Before(exp) {
		logf("WARN relay: the access token is still expired after a refresh attempt")
	}
	return tok, err
}

func (c *claudeCreds) refresh() error {
	lf, err := os.OpenFile(c.lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
	// Another relay may have refreshed while this one waited for the lock.
	if _, exp, err := c.read(); err == nil && c.fresh(exp) {
		return nil
	}
	cmd := exec.Command(c.bin, "auth", "status", "--json")
	// Not the worktree: the container can write there, and a CLI started in a
	// directory reads that directory's project config.
	cmd.Dir = "/"
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		logf("relay: ran %s auth status (%v)", c.bin, err)
		return err
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		return errors.New("claude auth status timed out after 60s")
	}
}

// relayHealthPath is answered by the relay itself, before its injector: 200, without reading the
// credential source and without contacting the upstream. It is what "the relay answers" means to
// whoever checks it through the tunnel and the per-container link (a connect to the tunnel's socket
// succeeds whenever sshd's listener exists, with the relay behind it dead).
const relayHealthPath = "/__relay/health"

// relayMux answers relayHealthPath and hands every other request to the injector.
func relayMux(injector http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == relayHealthPath {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		injector.ServeHTTP(w, r)
	})
}

// runRelay is the subcommand: it stops on SIGTERM or SIGINT when it has no parent to follow.
func runRelay(args []string) int {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	return runRelayWith(args, stop)
}

// runRelayWith serves until the parent is gone (--parent-pid), a value arrives on stop, or the
// listener fails. Without --parent-pid it is a service and serves until stopped.
func runRelayWith(args []string, stop <-chan os.Signal) int {
	fs := flag.NewFlagSet("relay", flag.ContinueOnError)
	kind := fs.String("kind", "", "credential source: claude")
	sock := fs.String("socket", "", "unix socket to serve on")
	up := fs.String("upstream", "", "https origin to forward to")
	creds := fs.String("credentials", "", "the agent's credential file")
	bin := fs.String("agent-bin", "", "the host agent binary the source has refresh the credential")
	ppid := fs.Int("parent-pid", 0, "exit once this pid is gone (absent or 0: serve until stopped)")
	lock := fs.String("lock", "", "flock file shared by every relay of this user")
	before := fs.Duration("refresh-before", 5*time.Minute, "have the agent refresh this long before expiry")
	extra := fs.String("allow", "", "METHOD /PREFIX[,...]: requests to send on besides the kind's own")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *kind == "" || *sock == "" || *up == "" || *creds == "" || *bin == "" || *lock == "" {
		logf("FATAL relay: --kind, --socket, --upstream, --credentials, --agent-bin and --lock are required")
		return 2
	}
	rk, ok := relayKinds[*kind]
	if !ok {
		logf("FATAL relay: unknown --kind %q", *kind)
		return 2
	}
	allow, _ := parseInjectAllow(rk.allow) // a constant, parsed by TestRelayKindsAllowParses
	more, err := parseInjectAllow(*extra)
	if err != nil {
		logf("FATAL relay: --allow: %v", err)
		return 2
	}
	allow = append(allow, more...)
	upstream, unixPath, err := parseUpstream(*up)
	if err != nil || unixPath != "" {
		logf("FATAL relay: --upstream %q must be an https origin (%v)", *up, err)
		return 2
	}
	c := rk.source(*creds, *bin, *lock, *before)
	// Refuse at start, while the wrapper is still waiting and can say why,
	// rather than 502 every request of a container that has already started.
	if err := c.check(); err != nil {
		logf("FATAL relay: %v", err)
		return 1
	}
	// The wrapper starts this as a plain background job of a shell that may
	// sit on the agent's PTY; a ^C or a hangup meant for the agent must not
	// end the relay under it. Its end is the parent's. (Ignore also undoes
	// runRelay's Notify of SIGINT; SIGTERM still stops it cleanly.)
	if *ppid != 0 {
		signal.Ignore(syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT)
	}

	_ = os.Remove(*sock)
	ln, err := net.Listen("unix", *sock)
	if err != nil {
		logf("FATAL relay: listen %s: %v", *sock, err)
		return 1
	}
	// Reached through the bind mount by the container's proxy uid, which is a
	// different host uid. Access is gated by the directories around it: the
	// host one is mktemp's 0700, the container one is chmod'ed to the proxy
	// uid by entrypoint.sh.
	if err := os.Chmod(*sock, 0o666); err != nil {
		logf("FATAL relay: chmod %s: %v", *sock, err)
		return 1
	}
	done := make(chan int, 2)
	if *ppid != 0 {
		go func() {
			for syscall.Kill(*ppid, 0) == nil {
				time.Sleep(time.Second)
			}
			logf("relay: parent %d gone; exiting", *ppid)
			done <- 0
		}()
	}
	logf("relay: serving %s -> %s, credentials %s, allow=%s", *sock, upstream, *creds, joinInjectAllow(allow))
	srv := &http.Server{
		Handler:           relayMux(newInjector(upstream, c.key, injectTransport(""), allow)),
		ReadHeaderTimeout: headerTimeout,
	}
	go func() {
		logf("relay: stopped: %v", srv.Serve(ln))
		done <- 1
	}()
	rc := 0
	select {
	case rc = <-done:
	case sig := <-stop:
		logf("relay: %v; exiting", sig)
	}
	_ = ln.Close()
	_ = os.Remove(*sock)
	return rc
}
