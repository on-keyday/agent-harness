package server

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// authLog is a log a server writes and a test reads.
type authLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *authLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *authLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *authLog) logger() *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

// failures is the auth_failed lines, without their times.
func (l *authLog) failures() []string {
	var out []string
	for _, line := range strings.Split(l.String(), "\n") {
		if _, rest, ok := strings.Cut(line, "msg=auth_failed "); ok {
			out = append(out, regexp.MustCompile(` last=\S+`).ReplaceAllString(rest, ""))
		}
	}
	return out
}

func wantFailures(t *testing.T, l *authLog, want ...string) {
	t.Helper()
	if got := l.failures(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("auth_failed lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func host(i int) netip.Addr { return netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}) }

func TestAuthFailuresAreAggregatedPerWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &authLog{}
		f := newAuthFailures(l.logger())
		first := "remote=192.0.2.1 role=Operator reason=BadPsk count=1 total=1"

		f.Note(host(1), "Operator", "BadPsk")
		wantFailures(t, l, first) // without waiting

		for range 99 {
			f.Note(host(1), "Operator", "BadPsk")
		}
		wantFailures(t, l, first)
		time.Sleep(authFailureWindow)
		synctest.Wait()
		rest := "remote=192.0.2.1 role=Operator reason=BadPsk count=99 total=100"
		wantFailures(t, l, first, rest)

		// Still failing: one line a window, not a "first" again.
		f.Note(host(1), "Operator", "BadPsk")
		f.Note(host(1), "Operator", "BadPsk")
		wantFailures(t, l, first, rest)
		time.Sleep(authFailureWindow)
		synctest.Wait()
		more := "remote=192.0.2.1 role=Operator reason=BadPsk count=2 total=102"
		wantFailures(t, l, first, rest, more)

		// Nothing failed: nothing is written, and nothing is kept.
		time.Sleep(10 * authFailureWindow)
		synctest.Wait()
		wantFailures(t, l, first, rest, more)
		if len(f.rows) != 0 || f.sources != 0 || f.timer != nil {
			t.Fatalf("after quiet windows: rows=%d sources=%d timer=%v", len(f.rows), f.sources, f.timer != nil)
		}

		f.Note(host(1), "Operator", "BadPsk")
		wantFailures(t, l, first, rest, more, "remote=192.0.2.1 role=Operator reason=BadPsk count=1 total=103")
	})
}

func TestAuthFailuresKeepRolesReasonsAndHostsApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &authLog{}
		f := newAuthFailures(l.logger())
		f.Note(host(1), "Operator", "BadPsk")
		f.Note(host(1), "Runner", "BadPsk")
		f.Note(host(1), "Runner", "NoIdentity")
		f.Note(host(2), "Runner", "NoIdentity")
		// The same host over a dual-stack socket.
		f.Note(netip.MustParseAddr("::ffff:192.0.2.2"), "Runner", "NoIdentity")
		f.Flush()
		wantFailures(t, l,
			"remote=192.0.2.1 role=Operator reason=BadPsk count=1 total=1",
			"remote=192.0.2.1 role=Runner reason=BadPsk count=1 total=1",
			"remote=192.0.2.1 role=Runner reason=NoIdentity count=1 total=1",
			"remote=192.0.2.2 role=Runner reason=NoIdentity count=1 total=2",
			"remote=192.0.2.2 role=Runner reason=NoIdentity count=1 total=3",
		)
	})
}

// However many sources there are, the rows and the lines stay bounded, and no
// failure is lost from the count.
func TestAuthFailuresAreBoundedInSources(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &authLog{}
		f := newAuthFailures(l.logger())
		const n = 5000
		for i := range n {
			f.Note(netip.AddrFrom4([4]byte{198, 51, byte(i >> 8), byte(i)}), "Operator", "BadPsk")
		}
		// Every source that got a row, and the one for all the others.
		if got, want := len(f.rows), maxAuthFailureSources+1; got != want {
			t.Fatalf("rows %d, want %d", got, want)
		}
		if got, want := len(l.failures()), maxAuthFailureSources+1; got != want {
			t.Fatalf("lines before the window ends %d, want %d", got, want)
		}
		time.Sleep(authFailureWindow)
		synctest.Wait()
		lines := l.failures()
		if got, want := len(lines), maxAuthFailureSources+2; got != want {
			t.Fatalf("lines %d, want %d", got, want)
		}
		if want := fmt.Sprintf("remote=other_sources role=Operator reason=BadPsk count=%d total=%d", n-maxAuthFailureSources-1, n); lines[len(lines)-1] != want {
			t.Fatalf("last line %q, want %q", lines[len(lines)-1], want)
		}
		sum := 0
		for _, line := range lines {
			c, err := strconv.Atoi(regexp.MustCompile(`count=(\d+)`).FindStringSubmatch(line)[1])
			if err != nil {
				t.Fatal(err)
			}
			sum += c
		}
		if sum != n {
			t.Fatalf("the lines count %d failures, want %d", sum, n)
		}
		// Forgotten sources free their places.
		time.Sleep(2 * authFailureWindow)
		synctest.Wait()
		f.Note(host(9), "Operator", "BadPsk")
		if last := l.failures(); !strings.HasPrefix(last[len(last)-1], "remote=192.0.2.9 ") {
			t.Fatalf("a new source after quiet windows is written as %q", last[len(last)-1])
		}
	})
}

func TestAuthFailuresFlushWritesTheUnfinishedWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &authLog{}
		f := newAuthFailures(l.logger())
		f.Flush()
		wantFailures(t, l)
		f.Note(host(1), "Agent", "BadTicket")
		f.Note(host(1), "Agent", "BadTicket")
		f.Flush()
		f.Flush()
		wantFailures(t, l,
			"remote=192.0.2.1 role=Agent reason=BadTicket count=1 total=1",
			"remote=192.0.2.1 role=Agent reason=BadTicket count=1 total=2")
	})
}

// One case for each way the gate refuses, and for each role a control that is
// accepted and not counted.
func TestGateCountsEachRefusalByRoleAndReason(t *testing.T) {
	enrolled, enrolledPriv, _ := ed25519.GenerateKey(nil)
	_, strangerPriv, _ := ed25519.GenerateKey(nil)
	credPriv, credPub := newCredentialKey(t)
	rid, ticket := testRunnerID("r"), [16]byte{9}
	agentTask := protocol.TaskID{Id: [16]byte{1}}
	live, expired, revoked := protocol.TaskID{Id: [16]byte{2}}, protocol.TaskID{Id: [16]byte{3}}, protocol.TaskID{Id: [16]byte{4}}

	gate := func(t *testing.T, got *[]string) *pskGate {
		g := gateWithKeys(t, enrolled)
		g.operatorPSK = []byte("op")
		g.TicketFor = agentGate(rid, agentTask, ticket).TicketFor
		g.CredentialFor = func(tid protocol.TaskID, _ time.Time) ([32]byte, CredentialState, bool) {
			switch tid {
			case live:
				return credPub, CredentialLive, true
			case expired:
				return credPub, CredentialExpired, true
			case revoked:
				return credPub, CredentialRevoked, true
			}
			return [32]byte{}, 0, false
		}
		g.noteFailure = func(role, reason string) { *got = append(*got, role+" "+reason) }
		return g
	}
	zeroID := testRunnerHello("h")
	zeroID.RunnerId = protocol.RunnerID{}
	req := func(r *protocol.PskAuthRequest) []byte { return buildPskAuthData(t, r) }
	for _, c := range []struct {
		name string
		data []byte
		want string // "" = accepted
	}{
		{"operator", req(buildOperatorReq([]byte("op"), testTranscript)), ""},
		{"operator, wrong secret", req(buildOperatorReq([]byte("no"), testTranscript)), "Operator BadPsk"},
		{"agent", req(buildAgentBinderReq(ticket, testTranscript, rid, agentTask)), ""},
		{"agent, wrong ticket", req(buildAgentBinderReq([16]byte{8}, testTranscript, rid, agentTask)), "Agent BadTicket"},
		{"runner", req(buildRunnerAuthReq(enrolledPriv, testTranscript, testRunnerHello("h"))), ""},
		{"runner, bad signature", req(buildRunnerAuthReq(enrolledPriv, []byte("another"), testRunnerHello("h"))), "Runner BadPsk"},
		{"runner, not enrolled", req(buildRunnerAuthReq(strangerPriv, testTranscript, testRunnerHello("h"))), "Runner NotEnrolled"},
		{"runner, zero id", req(buildRunnerAuthReq(enrolledPriv, testTranscript, zeroID)), "Runner NoIdentity"},
		{"credential", req(buildCredentialAuthReq(live, credPriv, testTranscript)), ""},
		{"credential, bad signature", req(buildCredentialAuthReq(live, strangerPriv, testTranscript)), "Credential BadTicket"},
		{"credential, expired", req(buildCredentialAuthReq(expired, credPriv, testTranscript)), "Credential Expired"},
		{"credential, revoked", req(buildCredentialAuthReq(revoked, credPriv, testTranscript)), "Credential Revoked"},
		{"undecodable", []byte{byte(appwire.AppKind_PskAuth), byte(protocol.AuthRole_Operator)}, "None NoIdentity"},
		{"not a handshake", []byte{byte(appwire.AppKind_TaskControl), 0}, "None NoAuthRequest"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			g := gate(t, &got)
			g.Check(c.data, testTranscript, func([]byte) {})
			if g.Authed() != (c.want == "") {
				t.Fatalf("authed=%v, want %v", g.Authed(), c.want == "")
			}
			if strings.Join(got, ",") != c.want {
				t.Fatalf("counted %q, want %q", got, c.want)
			}
		})
	}
	// The peer chooses the role number; it must not choose the label. A request
	// of an empty binder and a role: a role with a body does not decode so.
	for role := range 256 {
		want := "Unknown NoIdentity"
		if role >= int(protocol.AuthRole_Runner) && role <= int(protocol.AuthRole_DataPlane) {
			want = "None NoIdentity"
		}
		var got []string
		gate(t, &got).Check([]byte{byte(appwire.AppKind_PskAuth), 0, 0, byte(role)}, testTranscript, func([]byte) {})
		if strings.Join(got, ",") != want {
			t.Errorf("role %d is counted as %q, want %q", role, got, want)
		}
	}
	if got := authRoleLabel(protocol.AuthRole_DataPlane); got != authRoleUnknown {
		t.Errorf("data_plane, a runner's role, is labelled %q", got)
	}
}

func TestGateCountsAnUnrecordedIdentity(t *testing.T) {
	var got []string
	g := newPSKGate()
	g.noteFailure = func(role, reason string) { got = append(got, role+" "+reason) }
	g.Check(buildPskAuthData(t, buildOperatorReq(nil, testTranscript)), testTranscript, func([]byte) {})
	if !g.Authed() || len(got) != 0 {
		t.Fatalf("authed=%v counted=%q", g.Authed(), got)
	}
	g.RefuseIdentity()
	if len(got) != 1 || got[0] != "Operator IdentityNotRecorded" {
		t.Fatalf("counted %q", got)
	}
}

// Messages that are no login, pipelined behind a refused first message, are not
// further attempts. (A second login request is one, and is counted.)
func TestGateCountsPipelinedMessagesOnce(t *testing.T) {
	stray := []byte{byte(appwire.AppKind_TaskControl), 0}
	bad := buildPskAuthData(t, buildOperatorReq([]byte("no"), testTranscript))
	for name, c := range map[string]struct {
		first []byte
		want  string
	}{
		"behind a refused request": {bad, "BadPsk"},
		"behind a stray message":   {stray, authReasonNoRequest},
	} {
		var got []string
		g := newPSKGate()
		g.operatorPSK = []byte("op")
		g.noteFailure = func(_, reason string) { got = append(got, reason) }
		for _, data := range [][]byte{c.first, stray, stray} {
			g.Check(data, testTranscript, func([]byte) {})
		}
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: counted %q, want one %s", name, got, c.want)
		}
	}
}

// Through a real server: the source is the connection's address, an accepted
// connection writes nothing, and what the peer sent is in no auth_failed line.
func TestServerLogsRefusedHandshakes(t *testing.T) {
	l := &authLog{}
	ctx, e := startPubsubAuthzServer(t, func(c *Config) { c.Logger = l.logger() })

	e.dialOperator(ctx, t)
	stop := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(stop) {
		if got := l.failures(); len(got) != 0 {
			t.Fatalf("an accepted operator is counted: %q", got)
		}
		time.Sleep(20 * time.Millisecond)
	}

	secret, _ := newCredentialKey(t)
	c := e.dialCredential(ctx, t, protocol.TaskID{Id: [16]byte{0xab, 0xcd, 0xef}}, secret)
	if c.status != protocol.PskAuthStatus_BadTicket {
		t.Fatalf("status %v", c.status)
	}
	wantFailures(t, l, "remote=127.0.0.1 role=Credential reason=BadTicket count=1 total=1")

	pc, err := cli.DialPeerConn(ctx, e.cid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	pc.Start(ctx)
	binder, _ := connauth.ComputePSKBinder([]byte("wrong-secret"), pc.Connection().GetTranscript())
	r := &protocol.PskAuthRequest{Role: protocol.AuthRole_Operator}
	r.SetBinder(binder)
	r.SetOperatorAuth(protocol.OperatorAuth{Surface: protocol.ClientSurface_Cli})
	if _, _, err := pc.Connection().SendMessage(buildPskAuthData(t, r)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pc.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the server did not close a refused connection")
	}
	wantFailures(t, l,
		"remote=127.0.0.1 role=Credential reason=BadTicket count=1 total=1",
		"remote=127.0.0.1 role=Operator reason=BadPsk count=1 total=1")
}

// A stopping server writes its last, unfinished window.
func TestServerStopWritesPendingAuthFailures(t *testing.T) {
	l := &authLog{}
	t.Run("server", func(t *testing.T) {
		ctx, e := startPubsubAuthzServer(t, func(c *Config) { c.Logger = l.logger() })
		priv, _ := newCredentialKey(t)
		for range 3 {
			e.dialCredential(ctx, t, protocol.TaskID{Id: [16]byte{1}}, priv)
		}
		wantFailures(t, l, "remote=127.0.0.1 role=Credential reason=BadTicket count=1 total=1")
	})
	wantFailures(t, l,
		"remote=127.0.0.1 role=Credential reason=BadTicket count=1 total=1",
		"remote=127.0.0.1 role=Credential reason=BadTicket count=2 total=3")
}
