//go:build integration

package integration

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server"
	"github.com/on-keyday/objtrsf/objproto"
)

// routeRig is a server on ws and udp, a udp runner with a running task, and a
// udp client. state is the runner's own configuration: changing it does not
// tell the server, so a refusal after that is the runner's.
type routeRig struct {
	ctx       context.Context
	ws, udp   objproto.ConnectionID
	c         *cli.Client
	taskID    string
	state     *runner.RootsState
	roots     []runner.Root
	endRunner context.CancelFunc
}

func newRouteRig(t *testing.T, mods ...func(cfg *runner.Config, ws objproto.ConnectionID)) *routeRig {
	t.Helper()
	clearAgentEnv(t)
	repo := initRepo(t)
	agent, err := filepath.Abs("../testdata/fake-claude-slow.sh")
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := bringUpServerOnFreePorts(t, func() server.Config {
		return server.Config{RunnerKeys: testRunnerKeys(), Addr: freePort(t), UDPAddr: freeUDPPort(t), DataDir: t.TempDir()}
	})
	udp := serverCIDAt(t, "udp", cfg.UDPAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	t.Cleanup(cancel)
	r := &routeRig{ctx: ctx, ws: serverCIDAt(t, "ws", cfg.Addr), udp: udp, roots: runner.RootsFromFlags([]string{repo}, false, false)}
	r.state = runner.NewRootsState(runner.RootsConfig{Roots: r.roots}, 4)
	rctx, endRunner := context.WithCancel(ctx)
	r.endRunner = endRunner
	rcfg := runner.Config{RunnerKey: testRunnerKey, RunnerID: runner.NewRunnerID(),
		ServerCandidates: runner.CandidatesOf(udp), RootsState: r.state, MaxTasks: 4, Tasks: runner.NewTaskRegistry(), Profiles: singleAgentProfile(agent)}
	for _, mod := range mods {
		mod(&rcfg, r.ws)
	}
	goRunner(t, rctx, rcfg)
	if r.c, err = cli.Dial(ctx, udp, protocol.ClientSurface_Cli); err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { r.c.Close() })
	if !waitForRegisteredRunner(t, r.c, repo, 10*time.Second) {
		t.Fatal("the runner did not register")
	}
	if r.taskID, err = openOneshotWith(ctx, r.c, repo, "routes", cli.SessionOpts{}); err != nil {
		t.Fatalf("open task: %v", err)
	}
	waitUntil(t, "the task's worktree", func() bool {
		_, err := os.Stat(filepath.Join(repo, ".harness-worktrees", r.taskID))
		return err == nil
	})
	return r
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("not within 20s: %s", what)
}

func (r *routeRig) rows(t *testing.T) []protocol.PortForwardInfo {
	t.Helper()
	ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
	defer cancel()
	fs, err := r.c.PortForwardListWith(ctx, cli.ForwardListQuery{})
	if err != nil {
		t.Fatalf("forward ls: %v", err)
	}
	return fs
}

// forward runs one spec until its context ends, and returns its id.
func (r *routeRig) forward(t *testing.T, sp cli.ForwardSpec) (id uint64, ended <-chan error, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(r.ctx)
	t.Cleanup(cancel)
	done, ids := make(chan error, 1), make(chan uint64, 1)
	go func() {
		done <- cli.RunForward(ctx, r.c, r.taskID, []cli.ForwardSpec{sp}, func(s string) { t.Log(s) },
			func(_ cli.ForwardSpec, id uint64) { ids <- id })
	}()
	select {
	case id = <-ids:
	case err := <-done:
		t.Fatalf("forward %+v: %v", sp, err)
	case <-time.After(30 * time.Second):
		t.Fatalf("forward %+v: not registered", sp)
	}
	return id, done, cancel
}

// greeter speaks first and then echoes lines: what an ssh or smtp server
// does. A stream whose opening is not announced until the client speaks would
// deadlock here.
func greeter(t *testing.T) int {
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
			go func() {
				defer c.Close()
				fmt.Fprintln(c, "hello")
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// talk dials port, expects the greeting and one echoed line, and returns the
// connection, still open.
func talk(t *testing.T, port int, line string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("dial the forward: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReader(c)
	if got, err := br.ReadString('\n'); err != nil || got != "hello\n" {
		t.Fatalf("greeting = %q, %v", got, err)
	}
	fmt.Fprintln(c, line)
	if got, err := br.ReadString('\n'); err != nil || got != line+"\n" {
		t.Fatalf("echo = %q, %v; want %q", got, err, line)
	}
	_ = c.SetDeadline(time.Time{})
	return c
}

// cut waits for c to end.
func cut(t *testing.T, c net.Conn, why string) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatalf("%s: the connection still delivers", why)
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("%s: the connection is still open", why)
	}
}

func alive(t *testing.T, c net.Conn, why string) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintln(c, "still")
	if got, err := bufio.NewReader(c).ReadString('\n'); err != nil || got != "still\n" {
		t.Fatalf("%s: echo = %q, %v", why, got, err)
	}
	_ = c.SetDeadline(time.Time{})
}

func udpEcho(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		b := make([]byte, 2048)
		for {
			n, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(b[:n], from)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr).Port
}

// pings sends until one comes back: a datagram may be lost, and the first can
// reach a -R's client before that end is up.
func pings(port int, tries int) bool {
	c, err := net.Dial("udp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	defer c.Close()
	for range tries {
		_, _ = c.Write([]byte("ping"))
		_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		b := make([]byte, 16)
		if n, err := c.Read(b); err == nil && string(b[:n]) == "ping" {
			return true
		}
	}
	return false
}

func local(port, target int) cli.ForwardSpec {
	return cli.ForwardSpec{BindAddr: "127.0.0.1", LocalPort: port, RemoteHost: "127.0.0.1", RemotePort: target}
}

// Every kind of port forward on every route that has a connection of its own,
// as the operator meets it: it carries, the listing says the route and no
// traffic figure, a tap says why it cannot, and a kill cuts what is open.
func TestForwardRoutesE2E(t *testing.T) {
	r := newRouteRig(t)
	waitUntil(t, "the runner's configuration", func() bool {
		s, err := r.c.Snapshot(r.ctx)
		return err == nil && len(s.Runners) == 1 && s.Runners[0].DataRoutesKnown()
	})
	tcp, udp := greeter(t), udpEcho(t)
	for _, route := range []protocol.DataPlaneRoute{protocol.DataPlaneRoute_Forwarded, protocol.DataPlaneRoute_Direct} {
		t.Run(route.String(), func(t *testing.T) {
			lp := portNum(t, freePort(t))
			sp := local(lp, tcp)
			sp.Route = route
			id, ended, _ := r.forward(t, sp)
			first := talk(t, lp, "one")
			talk(t, lp, "two").Close()
			alive(t, first, "after a second connection closed")

			rows := r.rows(t)
			if len(rows) != 1 || rows[0].Route != route || rows[0].ForwardId != id {
				t.Fatalf("rows = %+v", rows)
			}
			line := cli.PortForwardTrafficLine(&rows[0])
			if !strings.Contains(line, "route="+route.String()) || !strings.Contains(line, "traffic=unknown") || strings.Contains(line, "to-target=") {
				t.Errorf("traffic line = %q", line)
			}
			var j map[string]any
			if err := json.Unmarshal([]byte(cli.PortForwardInfoJSONLine(&rows[0])), &j); err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{"bytes_to_target", "bytes_from_target", "conns_total", "conns_open", "last_activity_unix_ms"} {
				if v, ok := j[k]; !ok || v != nil {
					t.Errorf("json %s = %v (present %v), want null", k, v, ok)
				}
			}
			if _, err := r.c.OpenForwardTap(r.ctx, id, cli.ForwardTapOpts{}); err == nil || !strings.Contains(err.Error(), "does not see its bytes") {
				t.Errorf("tap = %v, want a refusal that says why", err)
			}

			if err := r.c.KillPortForwardWith(r.ctx, id); err != nil {
				t.Fatalf("kill: %v", err)
			}
			cut(t, first, "after forward kill")
			select {
			case <-ended:
			case <-time.After(10 * time.Second):
				t.Fatal("RunForward goes on after the kill")
			}

			// -R, and its listener gone once it is stopped.
			rp := portNum(t, freePort(t))
			rctx, stop := context.WithCancel(r.ctx)
			defer stop()
			rs := cli.RemoteForwardSpec{BindAddr: "127.0.0.1", RunnerPort: rp, DialHost: "127.0.0.1", DialPort: tcp, Route: route}
			reg, err := r.c.OpenRemoteForward(rctx, r.taskID, rs)
			if err != nil {
				t.Fatalf("-R: %v", err)
			}
			served := make(chan struct{})
			go func() { defer close(served); r.c.ServeRemoteForward(rctx, rs, reg, func(s string) { t.Log(s) }) }()
			talk(t, rp, "back")
			// The port is taken: the runner's reason reaches the caller, and no
			// row is left behind.
			if _, err := r.c.OpenRemoteForward(r.ctx, r.taskID, rs); err == nil || !strings.Contains(err.Error(), "address already in use") {
				t.Errorf("-R on a taken port = %v, want the runner's reason", err)
			}
			waitUntil(t, "the refused -R's row to go", func() bool { return len(r.rows(t)) == 1 })
			stop()
			<-served
			waitUntil(t, "the -R's listener to close", func() bool {
				ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", rp))
				if err == nil {
					ln.Close()
				}
				return err == nil
			})

			// udp, both directions.
			ulp := portNum(t, freeUDPPort(t))
			us := local(ulp, udp)
			us.Protocol, us.Route = protocol.ForwardProtocol_Udp, route
			_, _, stopU := r.forward(t, us)
			if !pings(ulp, 10) {
				t.Error("udp -L carries nothing")
			}
			stopU()
			urp := portNum(t, freeUDPPort(t))
			urctx, stopUR := context.WithCancel(r.ctx)
			defer stopUR()
			urs := cli.RemoteForwardSpec{BindAddr: "127.0.0.1", RunnerPort: urp, DialHost: "127.0.0.1", DialPort: udp,
				Protocol: protocol.ForwardProtocol_Udp, Route: route}
			ureg, err := r.c.OpenRemoteForward(urctx, r.taskID, urs)
			if err != nil {
				t.Fatalf("udp -R: %v", err)
			}
			go r.c.ServeRemoteForward(urctx, urs, ureg, nil)
			if !pings(urp, 10) {
				t.Error("udp -R carries nothing")
			}
			stopUR()

			// -W's endpoint, opened under a context that ends at once.
			octx, ocancel := context.WithTimeout(r.ctx, 20*time.Second)
			rc, err := cli.OpenRawForward(octx, r.c, r.taskID, "127.0.0.1", tcp, false, route, protocol.ClientEndpointKind_InProcessPane, nil)
			ocancel()
			if err != nil {
				t.Fatalf("raw: %v", err)
			}
			if b, _, err := rc.Recv(r.ctx); err != nil || string(b) != "hello\n" {
				t.Errorf("raw greeting = %q, %v", b, err)
			}
			rc.Close()
			waitUntil(t, "every row to go", func() bool { return len(r.rows(t)) == 0 })
		})
	}

	// Neither the client nor what the listing says depends on udp toward the
	// server: the row names the path the client found.
	t.Run("direct from ws", func(t *testing.T) {
		c, err := cli.Dial(r.ctx, r.ws, protocol.ClientSurface_Cli)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		lp := portNum(t, freePort(t))
		sp := local(lp, tcp)
		sp.Route = protocol.DataPlaneRoute_Direct
		fctx, stop := context.WithCancel(r.ctx)
		defer stop()
		go cli.RunForward(fctx, c, r.taskID, []cli.ForwardSpec{sp}, func(string) {}, nil) //nolint:errcheck
		waitUntil(t, "the row's path", func() bool {
			rows := r.rows(t)
			if len(rows) != 1 {
				return false
			}
			_, ok := rows[0].Counter(protocol.ForwardCounterKey_DirectPathRttUs)
			return ok
		})
		talk(t, lp, "over ws").Close()
		stop()
		waitUntil(t, "the row to go", func() bool { return len(r.rows(t)) == 0 })
	})

	t.Run("ends with the runner's server connection", func(t *testing.T) {
		lp := portNum(t, freePort(t))
		sp := local(lp, tcp)
		sp.Route = protocol.DataPlaneRoute_Direct
		_, _, _ = r.forward(t, sp)
		c := talk(t, lp, "x")
		r.endRunner()
		cut(t, c, "after the runner left the server")
	})
}

// The setting is the runner's own refusal: the server is never told of these
// changes, so whatever it still allows, the runner turns away.
func TestDataRouteSettingE2E(t *testing.T) {
	r := newRouteRig(t)
	waitUntil(t, "the runner's configuration", func() bool {
		s, err := r.c.Snapshot(r.ctx)
		return err == nil && len(s.Runners) == 1 && s.Runners[0].DataRoutesKnown()
	})
	set := func(p protocol.DataRoutePolicy) { r.state.Store(runner.RootsConfig{Roots: r.roots, DataRoutes: p}) }
	tcp, udp := greeter(t), udpEcho(t)
	src := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	push := func(route protocol.DataPlaneRoute) error {
		return r.c.FilePush(r.ctx, r.taskID, src, "pushed", cli.FilePushOpts{Force: true, Route: route})
	}

	// Standing: a splice -L with an open connection, a splice udp -L, and a
	// forwarded -L.
	lp, up, fp := portNum(t, freePort(t)), portNum(t, freeUDPPort(t)), portNum(t, freePort(t))
	r.forward(t, local(lp, tcp))
	open := talk(t, lp, "one")
	us := local(up, udp)
	us.Protocol = protocol.ForwardProtocol_Udp
	_, udpEnded, _ := r.forward(t, us)
	if !pings(up, 10) {
		t.Fatal("udp splice carries nothing")
	}
	fs := local(fp, tcp)
	fs.Route = protocol.DataPlaneRoute_Forwarded
	r.forward(t, fs)
	viaForwarded := talk(t, fp, "f")
	if err := push(protocol.DataPlaneRoute_Splice); err != nil {
		t.Fatalf("splice push before the setting: %v", err)
	}

	set(protocol.DataRoutesNoSplice)
	select {
	case <-udpEnded:
	case <-time.After(10 * time.Second):
		t.Error("no-splice left the udp forward the server reads")
	}
	alive(t, open, "a splice connection already open")
	alive(t, viaForwarded, "a forwarded one")
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", lp))
	if err != nil {
		t.Fatal(err)
	}
	cut(t, c, "a new splice connection under no-splice")
	if err := push(protocol.DataPlaneRoute_Splice); err == nil || !strings.Contains(err.Error(), "file_and_forward_routes") {
		t.Errorf("splice push under no-splice = %v", err)
	}
	if _, err := r.c.ListFiles(r.ctx, r.taskID, "", protocol.DataPlaneRoute_Splice); err == nil {
		t.Error("splice ls under no-splice was answered")
	}
	_, err = r.c.OpenRemoteForward(r.ctx, r.taskID, cli.RemoteForwardSpec{BindAddr: "127.0.0.1", RunnerPort: portNum(t, freePort(t)), DialHost: "127.0.0.1", DialPort: tcp})
	if err == nil || !strings.Contains(err.Error(), "no-splice") {
		t.Errorf("splice -R under no-splice = %v", err)
	}
	for _, route := range []protocol.DataPlaneRoute{protocol.DataPlaneRoute_Forwarded, protocol.DataPlaneRoute_Direct} {
		if err := push(route); err != nil {
			t.Errorf("%v push under no-splice: %v", route, err)
		}
	}

	set(protocol.DataRoutesAny)
	dp := portNum(t, freePort(t))
	ds := local(dp, tcp)
	ds.Route = protocol.DataPlaneRoute_Direct
	r.forward(t, ds)
	viaDirect := talk(t, dp, "d")
	set(protocol.DataRoutesNoDirect)
	cut(t, viaDirect, "a direct forward under no-direct")
	alive(t, viaForwarded, "a forwarded one under no-direct")
	if err := push(protocol.DataPlaneRoute_Direct); err == nil {
		t.Error("direct push under no-direct succeeded")
	}
	for _, route := range []protocol.DataPlaneRoute{protocol.DataPlaneRoute_Splice, protocol.DataPlaneRoute_Forwarded} {
		if err := push(route); err != nil {
			t.Errorf("%v push under no-direct: %v", route, err)
		}
	}
}
