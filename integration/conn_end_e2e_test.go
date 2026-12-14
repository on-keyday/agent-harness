//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server"
)

// A server that ends a credential's connection (expiry, revoke) sends it a
// wire close. Every long-running client verb on that connection has to end
// then: before, `forward -L`, `exec` and `watch` each stayed parked on a trsf
// stream that nothing would ever cancel, with the forward's local port still
// accepting connections it could not serve.
func TestCredentialEndStopsLongRunningClients(t *testing.T) {
	if testing.Short() {
		t.Skip("E2E test skipped in -short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the exec command is POSIX shell — skipping on Windows")
	}
	clearAgentEnv(t)

	cases := []struct {
		name string
		end  func(s *server.Server, id string) bool
	}{
		{"expired", func(s *server.Server, id string) bool {
			return s.Tasks().ExpireCredential(id, time.Now().Add(2*time.Hour))
		}},
		{"revoked", func(s *server.Server, id string) bool {
			s.Tasks().Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{})
			return true
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			serverCID, srv := startServerWithRunnerKeys(t, testRunnerKeys())
			repo := tempRepo(t)
			startRunner(t, serverCID, runnerOpts{MaxTasks: 1, Roots: []string{repo}, AgentBin: fakeClaudeSlowPath(t)})
			op := dialClient(t, serverCID)
			taskID := openLiveSession(t, op, repo)

			credID, cred := issueTaskCredential(t, srv, authority.Grant{
				Caps:  protocol.Capability_ForwardLocal | protocol.Capability_ExecRun,
				Scope: authority.Scope{Base: protocol.ScopeBase_None, IDs: []string{taskID}},
			})
			t.Setenv(connauth.CredentialEnv, cred.Secret())
			cc := dialClient(t, serverCID)

			target := echoListener(t)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			localPort := ln.Addr().(*net.TCPAddr).Port
			ln.Close()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			registered := make(chan struct{}, 1)
			fwdDone := make(chan error, 1)
			go func() {
				fwdDone <- cli.RunForward(ctx, cc, taskID, []cli.ForwardSpec{{
					BindAddr: "127.0.0.1", LocalPort: localPort, RemoteHost: "127.0.0.1", RemotePort: target,
				}}, func(s string) { t.Log(s) }, func(cli.ForwardSpec, uint64) { registered <- struct{}{} })
			}()

			started := make(chan struct{}, 1)
			execDone := make(chan error, 1)
			go func() {
				_, err := cc.ExecRun(ctx, taskID, []string{"sh", "-c", "echo started; sleep 30"},
					cli.ExecRunOpts{Stdout: io.Discard, Stderr: io.Discard,
						OnStarted: func(uint64) { started <- struct{}{} }})
				execDone <- err
			}()

			watchDone := make(chan error, 1)
			go func() { watchDone <- cc.Watch(ctx, io.Discard) }()

			for what, ch := range map[string]chan struct{}{"the forward to register": registered, "the exec to start": started} {
				select {
				case <-ch:
				case <-time.After(10 * time.Second):
					t.Fatalf("timed out waiting for %s", what)
				}
			}
			// Watch has no started signal; its JOINs are answered well inside this.
			time.Sleep(500 * time.Millisecond)
			for what, ch := range map[string]chan error{"forward -L": fwdDone, "exec": execDone, "watch": watchDone} {
				select {
				case err := <-ch:
					t.Fatalf("%s ended before the credential did: %v", what, err)
				default:
				}
			}

			if !tc.end(srv, credID) {
				t.Fatal("the credential did not end")
			}

			select {
			case <-cc.Peer().Done():
			case <-time.After(5 * time.Second):
				t.Fatal("no wire close reached the credential's client")
			}
			wantAllEnd(t, 5*time.Second, "the server closed its connection",
				map[string]chan error{"forward -L": fwdDone, "exec": execDone, "watch": watchDone})
			if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)), time.Second); err == nil {
				c.Close()
				t.Error("the forward's local port still accepts connections")
			}
		})
	}
}

// wantAllEnd fails for each of running that has not returned within d. One
// deadline for all of them: each is measured from the same moment.
func wantAllEnd(t *testing.T, d time.Duration, after string, running map[string]chan error) {
	t.Helper()
	deadline := time.Now().Add(d)
	for what, ch := range running {
		select {
		case err := <-ch:
			t.Logf("%s ended: %v", what, err)
		case <-time.After(time.Until(deadline)):
			t.Errorf("%s is still running %v after %s", what, d, after)
		}
	}
}

// issueTaskCredential mints a credential on the in-process server and returns
// its task id (hex) and the secret a client loads.
func issueTaskCredential(t *testing.T, s *server.Server, g authority.Grant) (string, connauth.Credential) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var k [32]byte
	copy(k[:], pub)
	id, err := s.Tasks().CreateCredential(protocol.TaskID{}, protocol.ClientKind_Cli, g, k, time.Now().Add(time.Hour), "conn-end")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := hex.DecodeString(id)
	var tid protocol.TaskID
	copy(tid.Id[:], raw)
	return id, connauth.Credential{TaskID: tid, Key: priv}
}

// echoListener serves io.Copy(conn, conn) on a loopback port until the test ends.
func echoListener(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// A runner that dies without a word (kill -9: no wire close, no
// exec_run_finished) must still end the execs it was running: the client is
// parked on the outcome stream, and only the server can write it. `forward -L`
// already ended here (the task fails, and its forwards with it); `exec` waited
// on an outcome that nothing would ever write.
//
// The runner is the real binary in its own process, because an in-process
// runner can only be stopped by cancelling it, and a cancelled runner shuts
// down in order — it may report the outcome itself, which is exactly what a
// SIGKILLed one cannot do.
func TestRunnerKillEndsExec(t *testing.T) {
	if testing.Short() {
		t.Skip("E2E test skipped in -short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("SIGKILL and the POSIX shell command are not Windows — skipping")
	}
	clearAgentEnv(t)

	dir := t.TempDir()
	bin := filepath.Join(dir, "agent-runner")
	build := exec.Command("go", "build", "-o", bin, "./cmd/agent-runner")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build agent-runner: %v\n%s", err, out)
	}
	keyFile := filepath.Join(dir, "runner-key")
	key, err := runner.LoadOrCreateRunnerKey(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := server.LoadRunnerKeyStore("", []server.RunnerKeyRecord{
		{Key: key.Public().(ed25519.PublicKey), Label: "killed", EnrolledBy: "operator"},
	})
	if err != nil {
		t.Fatal(err)
	}
	serverCID, _ := startServerWithRunnerKeys(t, keys)
	repo := tempRepo(t)

	var runnerLog bytes.Buffer
	proc := exec.Command(bin,
		"--server-cid", "ws:"+serverCID.Addr.String()+"-*",
		"--roots", repo,
		"--max-tasks", "1",
		"--agent-bin", fakeClaudeSlowPath(t),
		"--runner-key-file", keyFile,
	)
	proc.Env = append(os.Environ(), "HOME="+dir)
	proc.Stdout, proc.Stderr = &runnerLog, &runnerLog
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = proc.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = proc.Process.Kill()
		<-exited
		if t.Failed() {
			t.Logf("agent-runner output:\n%s", runnerLog.String())
		}
	})

	c := dialClient(t, serverCID)
	eventually(t, func() bool {
		lr, err := c.Snapshot(context.Background())
		return err == nil && len(lr.Runners) == 1
	}, 20*time.Second, 100*time.Millisecond, "the agent-runner to register")
	taskID := openLiveSession(t, c, repo)

	out := &syncBuffer{}
	execDone := make(chan error, 1)
	var res cli.ExecRunResult
	go func() {
		var err error
		res, err = c.ExecRun(context.Background(), taskID, []string{"sh", "-c", "echo exec-ok; sleep 30"},
			cli.ExecRunOpts{Stdout: out, Stderr: io.Discard})
		execDone <- err
	}()
	eventually(t, func() bool { return out.count("exec-ok") > 0 },
		10*time.Second, 50*time.Millisecond, "the exec's first line")

	if err := proc.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-exited

	select {
	case err := <-execDone:
		if err != nil {
			t.Fatalf("exec returned an error rather than an outcome: %v", err)
		}
		if res.Kind == protocol.ExecEventKind_Exited {
			t.Fatalf("outcome = %+v: the child cannot have exited on its own inside its sleep", res)
		}
		t.Logf("exec ended: %+v", res)
	case <-time.After(10 * time.Second):
		t.Fatal("exec is still running 10s after its runner was killed")
	}
}
