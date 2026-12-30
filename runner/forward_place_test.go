package runner

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/forwardmux"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// TestForwardHelperProcess is not a test: it is the helper the tests below
// start as a profile's forward entry, this test binary run again.
func TestForwardHelperProcess(t *testing.T) {
	i := 0
	for i < len(os.Args) && os.Args[i] != "forward-helper" {
		i++
	}
	if i == len(os.Args) {
		return
	}
	switch os.Args[i+1] {
	case "serve":
		if os.Getenv("HARNESS_TASK_ID") == "" {
			os.Stderr.WriteString("no HARNESS_TASK_ID")
			os.Exit(3)
		}
		_ = os.WriteFile(helperPIDFile, []byte(strconv.Itoa(os.Getpid())), 0o600) // in the task's directory
		_ = forwardmux.Serve(os.Stdin, os.Stdout)
	case "refuse":
		os.Stderr.WriteString("no running sandbox\ncontainer")
		os.Exit(125)
	case "silent": // and deaf to the end of its stdin, as an old image's proxy is
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

const helperPIDFile = "helper.pid"

func helperEntry(mode string) []string {
	return []string{os.Args[0], "-test.run=^TestForwardHelperProcess$", "forward-helper", mode}
}

const (
	placeHost = "plain"
	placeIn   = "boxed"
)

// placeSession has one running task and a profile for each row of the spec's
// table (§3).
func placeSession(t *testing.T) (*Session, *mockSender, protocol.TaskID, *fakeBidiLookup) {
	t.Helper()
	ps, err := NewProfileSet(AgentProfile{Name: placeHost, Bin: "plain"}, []AgentProfile{
		{Name: placeIn, Bin: "x", Isolated: true, ForwardEntry: helperEntry("serve")},
		{Name: "sealed", Bin: "x", Isolated: true, ExecEntry: []string{"/opt/enter"}},
		{Name: "refusing", Bin: "x", Isolated: true, ForwardEntry: helperEntry("refuse")},
		{Name: "silent", Bin: "x", Isolated: true, ForwardEntry: helperEntry("silent")},
		{Name: "missing", Bin: "x", Isolated: true, ForwardEntry: []string{filepath.Join(t.TempDir(), "absent")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ms := &mockSender{}
	streams := &fakeBidiLookup{}
	s := &Session{Sender: ms, Now: time.Now, Profiles: ps, Streams: streams, reg: NewTaskRegistry()}
	var tid protocol.TaskID
	tid.Id[0] = 0xab
	s.reg.put(hex.EncodeToString(tid.Id[:]), &taskEntry{repoPath: t.TempDir(), mode: taskMode{noWorktree: true}})
	t.Cleanup(s.releaseForwardState)
	return s, ms, tid, streams
}

func helperCount(s *Session) int {
	r := s.forwardHelperRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.m)
}

func theHelper(t *testing.T, s *Session, tid protocol.TaskID) *forwardmux.Client {
	t.Helper()
	r := s.forwardHelperRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.m[hex.EncodeToString(tid.Id[:])]
	if h == nil {
		t.Fatal("no helper for the task")
	}
	return h.client
}

func openReq(tid protocol.TaskID, dir protocol.PortForwardDirection, proto protocol.ForwardProtocol, profile string, host bool, addr string) *protocol.RunnerOpenPortForwardRequest {
	h, p, _ := net.SplitHostPort(addr)
	port, _ := net.LookupPort("tcp", p)
	req := &protocol.RunnerOpenPortForwardRequest{TaskId: tid, StreamId: 11, ForwardId: 5, Direction: dir, Protocol: proto}
	req.SetHost(host)
	req.SetAgentProfile([]byte(profile))
	if dir == protocol.PortForwardDirection_Remote {
		req.SetBindAddr([]byte(h))
		req.BindPort = uint16(port)
	} else {
		req.SetRemoteHost([]byte(h))
		req.RemotePort = uint16(port)
	}
	return req
}

func freeAddr(t *testing.T, network string) string {
	t.Helper()
	if network == "udp" {
		c, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		return c.LocalAddr().String()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// placeRow is one row of the spec's table: which place a forward's runner end
// goes to, or why there is none.
type placeRow struct {
	profile string
	host    bool
	helper  bool   // the sockets are the helper's
	refusal string // no socket at all
}

var placeRows = []placeRow{
	{profile: placeHost},
	{profile: placeHost, host: true},
	{profile: placeIn, helper: true},
	{profile: placeIn, host: true},
	{profile: "sealed", refusal: "declares no forward entry"},
	{profile: "sealed", host: true},
	{profile: "gone", refusal: "not one of this runner's"},
	{profile: "gone", host: true},
	{profile: "refusing", refusal: "no running sandbox container"},
	{profile: "missing", refusal: "absent"},
}

func (r placeRow) name() string {
	if r.host {
		return r.profile + " --host"
	}
	return r.profile
}

func checkPlace(t *testing.T, s *Session, r placeRow) {
	t.Helper()
	want := 0
	if r.helper {
		want = 1
	}
	if n := helperCount(s); n != want {
		t.Errorf("%d helpers run, want %d", n, want)
	}
}

func TestPrepareForward(t *testing.T) {
	for _, r := range placeRows {
		if r.host {
			continue // never asked
		}
		t.Run(r.name(), func(t *testing.T) {
			s, ms, tid, _ := placeSession(t)
			req := &protocol.PrepareForwardRequest{TaskId: tid, ForwardId: 9}
			req.SetAgentProfile([]byte(r.profile))
			s.handlePrepareForward(context.Background(), req)
			res := setupResults(t, ms)
			if len(res) != 1 || res[0].ForwardId != 9 || res[0].Ok() != (r.refusal == "") || !strings.Contains(string(res[0].Detail), r.refusal) {
				t.Fatalf("answered %+v", res)
			}
			checkPlace(t, s, r)
		})
	}
	t.Run("unknown task", func(t *testing.T) {
		s, ms, _, _ := placeSession(t)
		s.handlePrepareForward(context.Background(), &protocol.PrepareForwardRequest{ForwardId: 9})
		if res := setupResults(t, ms); len(res) != 1 || res[0].Ok() {
			t.Fatalf("answered %+v", res)
		}
	})
}

// A helper that never says hello: the refusal says what to do, and arrives
// before the server stops waiting.
func TestPrepareForwardWithoutHello(t *testing.T) {
	if defaultHelperTimes.hello >= 5*time.Second || forwardSetupTimeout >= 5*time.Second {
		t.Errorf("hello %v and setup %v are not inside the server's 5 s", defaultHelperTimes.hello, forwardSetupTimeout)
	}
	s, ms, tid, _ := placeSession(t)
	s.forwardHelperRegistry().times.hello = 200 * time.Millisecond
	req := &protocol.PrepareForwardRequest{TaskId: tid}
	req.SetAgentProfile([]byte("silent"))
	start := time.Now()
	s.handlePrepareForward(context.Background(), req)
	if d := time.Since(start); d > 200*time.Millisecond+defaultHelperTimes.exit/2 {
		t.Errorf("answered after %v: the entry's end was waited for", d)
	}
	res := setupResults(t, ms)
	if len(res) != 1 || res[0].Ok() || !strings.Contains(string(res[0].Detail), "rebuilt") {
		t.Fatalf("answered %+v", res)
	}
	if n := helperCount(s); n != 0 {
		t.Errorf("%d helpers left", n)
	}
}

// tcp -L: every row, against a listener on this host. A refused place must not
// reach it.
func TestForwardLocalTCPPlace(t *testing.T) {
	for _, r := range placeRows {
		t.Run(r.name(), func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			conns := make(chan net.Conn, 1)
			go func() {
				if c, err := ln.Accept(); err == nil {
					conns <- c
				}
			}()
			s, _, tid, streams := placeSession(t)
			st := &heldStream{noopBidiStream: &noopBidiStream{streamID: 11}, release: make(chan struct{})}
			streams.streams = map[trsf.StreamID]trsf.BidirectionalStream{11: st}
			done := make(chan struct{})
			go func() {
				defer close(done)
				s.handleOpenPortForward(context.Background(), openReq(tid, protocol.PortForwardDirection_Local, protocol.ForwardProtocol_Tcp, r.profile, r.host, ln.Addr().String()))
			}()
			if r.refusal != "" {
				<-done
				select {
				case <-conns:
					t.Fatal("a refused forward reached this host's listener")
				case <-time.After(50 * time.Millisecond):
				}
				checkPlace(t, s, r)
				return
			}
			select {
			case c := <-conns:
				checkPlace(t, s, r)
				if r.helper {
					if n, _ := theHelper(t, s, tid).Open(); n != 1 {
						t.Errorf("the helper holds %d sockets, want this one", n)
					}
				}
				st.Cancel()
				c.Close()
				<-done
			case <-time.After(5 * time.Second):
				t.Fatal("never reached the listener")
			}
		})
	}
}

// -R, both protocols: every row. A refused place binds nothing on this host.
func TestForwardRemotePlace(t *testing.T) {
	for _, proto := range []protocol.ForwardProtocol{protocol.ForwardProtocol_Tcp, protocol.ForwardProtocol_Udp} {
		network := strings.ToLower(proto.String())
		for _, r := range placeRows {
			t.Run(network+" "+r.name(), func(t *testing.T) {
				s, ms, tid, _ := placeSession(t)
				s.creator = &fakeStreamCreator{id: 4242}
				addr := freeAddr(t, network)
				s.handleOpenPortForward(context.Background(), openReq(tid, protocol.PortForwardDirection_Remote, proto, r.profile, r.host, addr))
				res := setupResults(t, ms)
				if len(res) != 1 || res[0].Ok() != (r.refusal == "") || !strings.Contains(string(res[0].Detail), r.refusal) {
					t.Fatalf("answered %+v", res)
				}
				checkPlace(t, s, r)
				if bound := !canBind(network, addr); bound != (r.refusal == "") {
					t.Fatalf("bound = %v", bound)
				}
				if r.refusal != "" {
					return
				}
				c, err := net.Dial(network, addr)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				_, _ = io.WriteString(c, "hi")
				eventually(t, func() bool {
					if network == "udp" {
						return len(sentDatagrams(ms)) > 0
					}
					for _, m := range runnerMessages(t, ms) {
						if m.Kind == protocol.RunnerMessageType_RemoteForwardConn {
							return true
						}
					}
					return false
				})
				// The server ends it: nothing is reported back, and the port is free.
				if !s.rforwardListeners().close(5) && !s.udpForwardRegistry().close(5) {
					t.Fatal("no registry held the forward")
				}
				eventually(t, func() bool { return canBind(network, addr) })
				if e := forwardEndeds(t, ms); len(e) != 0 {
					t.Fatalf("reported %+v for a forward the server ended", e)
				}
			})
		}
	}
}

func canBind(network, addr string) bool {
	if network == "udp" {
		c, err := net.ListenPacket("udp", addr)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	c, err := net.Listen("tcp", addr)
	if err == nil {
		c.Close()
	}
	return err == nil
}

// udpEcho answers every datagram with "re: " and the datagram.
func udpEcho(t *testing.T) string {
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
			_, _ = pc.WriteTo(append([]byte("re: "), b[:n]...), from)
		}
	}()
	return pc.LocalAddr().String()
}

func sentDatagrams(ms *mockSender) [][]byte {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return append([][]byte(nil), ms.datagrams...)
}

func payloads(t *testing.T, ms *mockSender) []string {
	t.Helper()
	var out []string
	for _, b := range sentDatagrams(ms) {
		var dg protocol.ForwardDatagram
		if err := dg.DecodeExactCopy(b[1:]); err != nil {
			t.Fatal(err)
		}
		out = append(out, string(dg.Payload))
	}
	return out
}

// udp -L: every row. The datagrams that arrive while the first one's socket is
// being opened follow it in order.
func TestForwardLocalUDPPlace(t *testing.T) {
	for _, r := range placeRows {
		t.Run(r.name(), func(t *testing.T) {
			s, ms, tid, _ := placeSession(t)
			s.handleOpenPortForward(context.Background(), openReq(tid, protocol.PortForwardDirection_Local, protocol.ForwardProtocol_Udp, r.profile, r.host, udpEcho(t)))
			for _, p := range []string{"a", "b", "c"} {
				s.handleForwardDatagram(&protocol.ForwardDatagram{ForwardId: 5, FlowId: 1, Payload: []byte(p)})
			}
			if r.refusal != "" {
				time.Sleep(100 * time.Millisecond)
				if got := payloads(t, ms); len(got) != 0 {
					t.Fatalf("a refused forward carried %q", got)
				}
				checkPlace(t, s, r)
				return
			}
			eventually(t, func() bool { return len(sentDatagrams(ms)) == 3 })
			if got := payloads(t, ms); !reflect.DeepEqual(got, []string{"re: a", "re: b", "re: c"}) {
				t.Fatalf("got back %q", got)
			}
			checkPlace(t, s, r)
		})
	}
}

// One helper serves a task's forwards, however many ask at once.
func TestForwardHelperIsShared(t *testing.T) {
	s, _, tid, _ := placeSession(t)
	sockets, why := s.forwardSocketsFor(hex.EncodeToString(tid.Id[:]), placeIn, false)
	if why != "" {
		t.Fatal(why)
	}
	addr := freeAddr(t, "tcp")
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := sockets.DialTCP(context.Background(), addr); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n, _ := theHelper(t, s, tid).Open(); n != 8 || helperCount(s) != 1 {
		t.Fatalf("%d sockets in this helper of %d, want 8 in 1", n, helperCount(s))
	}
}

func TestForwardHelperEnds(t *testing.T) {
	start := func(t *testing.T, idle time.Duration) (*Session, protocol.TaskID, forwardSockets, *forwardmux.Client) {
		s, _, tid, _ := placeSession(t)
		s.forwardHelperRegistry().times.poll = 10 * time.Millisecond
		s.forwardHelperRegistry().times.idle = idle
		sockets, _ := s.forwardSocketsFor(hex.EncodeToString(tid.Id[:]), placeIn, false)
		if err := sockets.Ready(context.Background()); err != nil {
			t.Fatal(err)
		}
		return s, tid, sockets, theHelper(t, s, tid)
	}
	gone := func(t *testing.T, s *Session, c *forwardmux.Client) {
		t.Helper()
		eventually(t, func() bool {
			select {
			case <-c.Done():
				return helperCount(s) == 0
			default:
				return false
			}
		})
	}
	t.Run("idle, not while a socket is open", func(t *testing.T) {
		s, _, sockets, c := start(t, 100*time.Millisecond)
		ln, err := sockets.ListenTCP(context.Background(), "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		if helperCount(s) != 1 || c.Err() != nil {
			t.Fatal("ended with a listener open")
		}
		ln.Close()
		gone(t, s, c)
		// The next use starts another.
		if err := sockets.Ready(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("its task ended", func(t *testing.T) {
		s, tid, _, c := start(t, time.Hour)
		e, _ := s.reg.get(hex.EncodeToString(tid.Id[:]))
		s.reg.remove(hex.EncodeToString(tid.Id[:]), e)
		gone(t, s, c)
	})
	t.Run("the connection ended", func(t *testing.T) {
		s, _, sockets, c := start(t, time.Hour)
		s.releaseForwardState()
		gone(t, s, c)
		if err := sockets.Ready(context.Background()); err == nil {
			t.Fatal("a helper was started for a connection that has ended")
		}
	})
}

// The helper dies under its forwards: a -R of either protocol ends and says so,
// a -L stays and its next connection or datagram starts a new helper.
func TestForwardHelperDeath(t *testing.T) {
	kill := func(t *testing.T, s *Session, tid protocol.TaskID) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(s.worktreeDirFor(hex.EncodeToString(tid.Id[:])), helperPIDFile))
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(string(b))
		if err != nil {
			t.Fatal(err)
		}
		p, err := os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Kill(); err != nil {
			t.Fatal(err)
		}
		eventually(t, func() bool { return helperCount(s) == 0 })
	}
	for _, proto := range []protocol.ForwardProtocol{protocol.ForwardProtocol_Tcp, protocol.ForwardProtocol_Udp} {
		t.Run("-R "+proto.String(), func(t *testing.T) {
			s, ms, tid, _ := placeSession(t)
			s.creator = &fakeStreamCreator{id: 4242}
			s.handleOpenPortForward(context.Background(), openReq(tid, protocol.PortForwardDirection_Remote, proto, placeIn, false, "127.0.0.1:0"))
			if res := setupResults(t, ms); len(res) != 1 || !res[0].Ok() {
				t.Fatalf("answered %+v", res)
			}
			kill(t, s, tid)
			eventually(t, func() bool { return len(forwardEndeds(t, ms)) == 1 })
			if e := forwardEndeds(t, ms)[0]; e.ForwardId != 5 || !bytes.Contains(e.Detail, []byte("helper")) {
				t.Fatalf("reported %+v", e)
			}
		})
	}
	t.Run("-L udp", func(t *testing.T) {
		s, ms, tid, _ := placeSession(t)
		s.handleOpenPortForward(context.Background(), openReq(tid, protocol.PortForwardDirection_Local, protocol.ForwardProtocol_Udp, placeIn, false, udpEcho(t)))
		send := func() {
			s.handleForwardDatagram(&protocol.ForwardDatagram{ForwardId: 5, FlowId: 1, Payload: []byte("x")})
		}
		send()
		eventually(t, func() bool { return len(sentDatagrams(ms)) == 1 })
		kill(t, s, tid)
		eventually(t, func() bool {
			f, _ := s.udpForwardRegistry().get(5)
			f.mu.Lock()
			defer f.mu.Unlock()
			return len(f.flows) == 0
		})
		send()
		eventually(t, func() bool { return len(sentDatagrams(ms)) == 2 })
		if len(forwardEndeds(t, ms)) != 0 {
			t.Fatal("a -L ended with its helper")
		}
	})
	t.Run("-L tcp", func(t *testing.T) {
		s, _, tid, _ := placeSession(t)
		sockets, _ := s.forwardSocketsFor(hex.EncodeToString(tid.Id[:]), placeIn, false)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		c, err := sockets.DialTCP(context.Background(), ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		kill(t, s, tid)
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatal("a connection outlived its helper")
		}
		if _, err := sockets.DialTCP(context.Background(), ln.Addr().String()); err != nil {
			t.Fatal(err)
		}
	})
}

// forwardEntry is refused at startup where execEntry is.
func TestForwardEntryNeedsIsolated(t *testing.T) {
	for _, tc := range []struct {
		p    AgentProfile
		want string
	}{
		{AgentProfile{Name: "p", Bin: "b", ForwardEntry: []string{"x"}}, "not isolated"},
		{AgentProfile{Name: "p", Bin: "b", Isolated: true, ForwardEntry: []string{""}}, "names no program"},
		{AgentProfile{Name: "p", Bin: "b", Isolated: true, ForwardEntry: []string{"x"}}, ""},
	} {
		_, err := NewProfileSet(tc.p, nil)
		if (err == nil) != (tc.want == "") || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%+v: %v, want %q", tc.p, err, tc.want)
		}
	}
	ps, err := ParseAgentProfilesJSON(`[{"name":"p","bin":"b","isolated":true,"forwardEntry":["x","y"]}]`)
	if err != nil || len(ps) != 1 || !reflect.DeepEqual(ps[0].ForwardEntry, []string{"x", "y"}) {
		t.Errorf("parsed %+v, %v", ps, err)
	}
}

// A name with an IPv6 and an IPv4 address goes to the IPv4 one, in both places:
// a server on 127.0.0.1 is what "localhost" has to reach.
func TestForwardLocalUDPToLocalhost(t *testing.T) {
	for _, r := range placeRows {
		if r.refusal != "" {
			continue
		}
		t.Run(r.name(), func(t *testing.T) {
			s, ms, tid, _ := placeSession(t)
			_, port, _ := net.SplitHostPort(udpEcho(t))
			s.handleOpenPortForward(context.Background(), openReq(tid, protocol.PortForwardDirection_Local, protocol.ForwardProtocol_Udp, r.profile, r.host, net.JoinHostPort("localhost", port)))
			s.handleForwardDatagram(&protocol.ForwardDatagram{ForwardId: 5, FlowId: 1, Payload: []byte("x")})
			eventually(t, func() bool { return len(sentDatagrams(ms)) == 1 })
		})
	}
}

// An open the helper does not answer ends by itself.
func TestForwardOpenIsBounded(t *testing.T) {
	s, _, tid, _ := placeSession(t)
	s.forwardHelperRegistry().times.answer = time.Nanosecond
	sockets, _ := s.forwardSocketsFor(hex.EncodeToString(tid.Id[:]), placeIn, false)
	if _, err := sockets.DialTCP(context.Background(), "127.0.0.1:1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("dial: %v, want the deadline", err)
	}
}

func TestHelperStderrIsCleaned(t *testing.T) {
	b := &tailBuffer{max: forwardStderrTail}
	_, _ = b.Write([]byte("no\x1b[31m such\ncontainer\u009b2J \u202eab\x7f\n"))
	if got, want := oneLine(b), "no [31m such container 2J ab"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
