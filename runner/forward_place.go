package runner

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/on-keyday/agent-harness/runner/forwardmux"
	"github.com/on-keyday/agent-harness/runner/hostcmd"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// forwardSockets opens the runner-end sockets of a forward in one place: this
// host (hostSockets), or where an isolated task's agent runs (helperSockets).
// Everything above it — the splice, the flow tables, the sweeps, the counters —
// is one implementation for both.
//
// onDrop is told of datagrams lost between this process and the socket, which
// only a helper's queue can do.
type forwardSockets interface {
	DialTCP(ctx context.Context, addr string) (net.Conn, error)
	DialUDP(ctx context.Context, addr string, onDrop func(n uint64)) (net.Conn, error)
	ListenTCP(ctx context.Context, addr string) (net.Listener, error)
	ListenUDP(ctx context.Context, addr string, onDrop func(n uint64)) (net.PacketConn, error)
	// Ready reports whether sockets can be opened there at all.
	Ready(ctx context.Context) error
}

type hostSockets struct{}

func (hostSockets) DialTCP(ctx context.Context, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
}

func (hostSockets) DialUDP(_ context.Context, addr string, _ func(uint64)) (net.Conn, error) {
	conn, err := forwardmux.DialUDP(addr)
	if err != nil {
		return nil, err // not conn: a nil *net.UDPConn is a non-nil net.Conn
	}
	return conn, nil
}

func (hostSockets) ListenTCP(ctx context.Context, addr string) (net.Listener, error) {
	return (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
}

func (hostSockets) ListenUDP(ctx context.Context, addr string, _ func(uint64)) (net.PacketConn, error) {
	return (&net.ListenConfig{}).ListenPacket(ctx, "udp", addr)
}

func (hostSockets) Ready(context.Context) error { return nil }

// forwardSocketsFor is where the runner end of a forward on a task goes
// (forward-place spec F1, F3), or why it must not be opened. host=1 was
// admitted through forward_local_host / forward_remote_host. host=0 goes where
// the task's agent runs, which this runner reads from the profile it started
// the task under (profilesFor); the name of the profile is the one the server
// recorded for the task, no part of the client's request. It never falls back
// to the host.
func (s *Session) forwardSocketsFor(taskIDHex, agentProfile string, host bool) (sockets forwardSockets, refusal string) {
	if s.worktreeDirFor(taskIDHex) == "" {
		return nil, "unknown task"
	}
	if host {
		return hostSockets{}, ""
	}
	entry, refusal := s.profilesFor(taskIDHex, agentProfile).ForwardPlace(agentProfile)
	switch {
	case refusal != "":
		return nil, refusal
	case len(entry) == 0:
		return hostSockets{}, ""
	}
	return helperSockets{s: s, taskIDHex: taskIDHex, entry: entry}, ""
}

// handlePrepareForward answers whether a forward's runner end can be where the
// task's agent runs, starting the helper that will hold it when that is a
// place of its own (forward-place spec F8).
func (s *Session) handlePrepareForward(ctx context.Context, req *protocol.PrepareForwardRequest) {
	sockets, refusal := s.forwardSocketsFor(hex.EncodeToString(req.TaskId.Id[:]), string(req.AgentProfile), false)
	if refusal != "" {
		s.sendSetupResult(req.ForwardId, false, refusal)
		return
	}
	if err := sockets.Ready(ctx); err != nil {
		s.sendSetupResult(req.ForwardId, false, err.Error())
		return
	}
	s.sendSetupResult(req.ForwardId, true, "")
}

// helperSockets opens sockets through the task's forward helper.
type helperSockets struct {
	s         *Session
	taskIDHex string
	entry     []string
}

// with bounds the whole of it by times.answer: neither a client's hanging up
// nor a killed forward ends an open that the helper does not answer, and each
// one holds a channel.
func (h helperSockets) with(ctx context.Context, use func(ctx context.Context, c *forwardmux.Client) error) error {
	ctx, cancel := context.WithTimeout(ctx, h.s.forwardHelperRegistry().times.answer)
	defer cancel()
	c, release, err := h.s.forwardHelperRegistry().acquire(ctx, h.s, h.taskIDHex, h.entry)
	if err != nil {
		return err
	}
	defer release()
	return use(ctx, c)
}

func (h helperSockets) Ready(ctx context.Context) error {
	return h.with(ctx, func(context.Context, *forwardmux.Client) error { return nil })
}

func (h helperSockets) DialTCP(ctx context.Context, addr string) (conn net.Conn, err error) {
	err = h.with(ctx, func(ctx context.Context, c *forwardmux.Client) error {
		sc, err := c.DialTCP(ctx, addr)
		if err == nil {
			conn = sc
		}
		return err
	})
	return conn, err
}

func (h helperSockets) DialUDP(ctx context.Context, addr string, onDrop func(uint64)) (conn net.Conn, err error) {
	err = h.with(ctx, func(ctx context.Context, c *forwardmux.Client) error {
		pc, err := c.DialUDP(ctx, addr, onDrop)
		if err == nil {
			conn = pc
		}
		return err
	})
	return conn, err
}

func (h helperSockets) ListenTCP(ctx context.Context, addr string) (ln net.Listener, err error) {
	err = h.with(ctx, func(ctx context.Context, c *forwardmux.Client) error {
		l, err := c.ListenTCP(ctx, addr)
		if err == nil {
			ln = l
		}
		return err
	})
	return ln, err
}

func (h helperSockets) ListenUDP(ctx context.Context, addr string, onDrop func(uint64)) (conn net.PacketConn, err error) {
	err = h.with(ctx, func(ctx context.Context, c *forwardmux.Client) error {
		pc, err := c.ListenUDP(ctx, addr, onDrop)
		if err == nil {
			conn = pc
		}
		return err
	})
	return conn, err
}

// helperTimes are the timings of a helper's life.
type helperTimes struct {
	// hello is how long a helper has to say it is there: inside the server's
	// wait for a setup result (remoteForwardBindTimeout, 5 s), so the client
	// hears the reason and not a timeout.
	hello time.Duration
	// answer is how long a helper has to open a socket: longer than its own
	// limit on a tcp dial (30 s), whose error says more.
	answer time.Duration
	// idle is how long a helper with no socket stays.
	idle time.Duration
	// poll is how often a helper's task and idleness are looked at.
	poll time.Duration
	// exit is how long a helper has to go after its stdin closed, before it is
	// killed.
	exit time.Duration
}

var defaultHelperTimes = helperTimes{hello: 4 * time.Second, answer: 35 * time.Second, idle: 60 * time.Second, poll: time.Second, exit: 2 * time.Second}

// forwardHelpers is this connection's helper processes, one per task
// (forward-place spec F7).
type forwardHelpers struct {
	times  helperTimes // set before the first use
	mu     sync.Mutex
	m      map[string]*forwardHelper
	closed bool
}

// forwardHelper is one of them. client and err are set when ready closes.
type forwardHelper struct {
	ready  chan struct{}
	client *forwardmux.Client
	err    error
	// users is how many acquires are not released: an operation about to open
	// a socket must not find the helper ended as idle. Under forwardHelpers.mu.
	users int
}

var errForwardConnEnded = errors.New("connection ended during setup")

func (s *Session) forwardHelperRegistry() *forwardHelpers {
	s.fwdHelpersOnce.Do(func() { s.fwdHelpers = &forwardHelpers{times: defaultHelperTimes} })
	return s.fwdHelpers
}

// acquire returns the task's helper, starting it when there is none. release
// must be called once the caller has opened its socket or given up.
func (r *forwardHelpers) acquire(ctx context.Context, s *Session, taskIDHex string, entry []string) (_ *forwardmux.Client, release func(), _ error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, errForwardConnEnded
	}
	h := r.m[taskIDHex]
	if h == nil {
		h = &forwardHelper{ready: make(chan struct{})}
		if r.m == nil {
			r.m = map[string]*forwardHelper{}
		}
		r.m[taskIDHex] = h
		go r.run(s, taskIDHex, entry, h)
	}
	h.users++
	r.mu.Unlock()
	release = func() {
		r.mu.Lock()
		h.users--
		r.mu.Unlock()
	}
	select {
	case <-h.ready:
	case <-ctx.Done():
		release()
		return nil, nil, ctx.Err()
	}
	if h.err != nil {
		release()
		return nil, nil, h.err
	}
	return h.client, release, nil
}

// forget takes h out of the table, so the next acquire starts a new one.
func (r *forwardHelpers) forget(taskIDHex string, h *forwardHelper) {
	r.mu.Lock()
	if r.m[taskIDHex] == h {
		delete(r.m, taskIDHex)
	}
	r.mu.Unlock()
}

// retire is forget for a helper nobody uses: false when somebody does.
func (r *forwardHelpers) retire(taskIDHex string, h *forwardHelper) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, since := h.client.Open()
	if h.users > 0 || n > 0 || time.Since(since) < r.times.idle {
		return false
	}
	if r.m[taskIDHex] == h {
		delete(r.m, taskIDHex)
	}
	return true
}

func (r *forwardHelpers) isClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// closeAll ends every helper: the connection holding their forwards has ended.
func (r *forwardHelpers) closeAll() {
	r.mu.Lock()
	r.closed = true
	hs := r.m
	r.m = nil
	r.mu.Unlock()
	for _, h := range hs {
		select {
		case <-h.ready:
			if h.client != nil {
				h.client.Close()
			}
		default: // run looks at closed once the helper has answered
		}
	}
}

// run is one helper's life: it starts the process, waits for its hello, and
// ends it when its task has ended, nothing used it for times.idle, the
// connection ended or the helper broke its protocol.
func (r *forwardHelpers) run(s *Session, taskIDHex string, entry []string, h *forwardHelper) {
	log := s.logger().With("task_id", taskIDHex)
	proc, client, err := s.startForwardHelper(taskIDHex, entry, r.times)
	if err == nil && r.isClosed() {
		client.Close()
		proc.end()
		err = errForwardConnEnded
	}
	if err != nil {
		log.Info("forward helper: not started", "err", err)
		r.forget(taskIDHex, h)
		h.err = err
		close(h.ready)
		return
	}
	h.client = client
	close(h.ready)
	log.Info("forward helper: started", "pid", proc.cmd.Process.Pid)
	// closeAll may have run between the check above and ready closing.
	if r.isClosed() {
		client.Close()
	}

	t := time.NewTicker(r.times.poll)
	defer t.Stop()
	why := ""
	for why == "" {
		select {
		case <-client.Done():
			why = client.Err().Error()
		case <-t.C:
			switch {
			case s.worktreeDirFor(taskIDHex) == "":
				why = "its task ended"
			case r.retire(taskIDHex, h):
				why = "idle"
			}
		}
	}
	r.forget(taskIDHex, h)
	client.Close()
	proc.end()
	log.Info("forward helper: ended", "why", why, "stderr", oneLine(proc.stderr))
}

// helperProcess is a started forwardEntry.
type helperProcess struct {
	cmd    *exec.Cmd
	stdin  io.Closer
	stderr *tailBuffer
	exited chan struct{}
	grace  time.Duration // times.exit
}

// startForwardHelper starts entry in the task's directory, with the
// environment an exec there gets less the board ticket, and waits for its hello.
func (s *Session) startForwardHelper(taskIDHex string, entry []string, times helperTimes) (*helperProcess, *forwardmux.Client, error) {
	var tid protocol.TaskID
	if _, err := hex.Decode(tid.Id[:], []byte(taskIDHex)); err != nil {
		return nil, nil, err
	}
	dir := s.worktreeDirFor(taskIDHex)
	te, ok := s.reg.get(taskIDHex)
	if dir == "" || !ok {
		return nil, nil, errors.New("unknown task")
	}
	cmd := hostcmd.Command(entry[0], entry[1:]...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), BuildAgentEnv(AgentEnvSpec{
		ServerCID:    s.ServerCID,
		RunnerID:     s.runnerCanonicalRunnerID(),
		TaskID:       tid,
		RepoPath:     te.repoPath,
		Hostname:     s.Hostname,
		WSPath:       s.WSPath,
		BinDir:       s.BinDir,
		ServerPubKey: s.ServerPubKey,
		ProxyVia:     s.ProxyVia,
	})...)
	cmd.Env = append(cmd.Env, AgentCwdEnv(dir)...)
	ownProcessGroup(cmd)
	p := &helperProcess{cmd: cmd, stderr: &tailBuffer{max: forwardStderrTail}, exited: make(chan struct{}), grace: times.exit}
	cmd.Stderr = p.stderr
	// A process of another group may hold stderr past the helper's own exit.
	cmd.WaitDelay = times.exit
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	p.stdin = stdin
	// Not StdoutPipe: Wait would close it under the reader.
	stdout, stdoutW := io.Pipe()
	cmd.Stdout = stdoutW
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("forward helper: %w", err)
	}
	go func() {
		_ = cmd.Wait()
		close(p.exited)
		_ = stdoutW.Close()
	}()
	client := forwardmux.NewClient(stdout, stdin)
	// Unblocks the copy into stdoutW once nobody reads it any more.
	go func() { <-client.Done(); _ = stdout.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), times.hello)
	defer cancel()
	if err := client.Hello(ctx); err != nil {
		client.Close()
		// Not waited for: the server's wait for this answer may be over before
		// an entry that ignores the end of its stdin is killed.
		go p.end()
		why := err.Error()
		if ctx.Err() != nil {
			why = fmt.Sprintf("no answer within %v", times.hello)
		}
		// All of it when the process has gone: its stdout ends after that.
		if said := oneLine(p.stderr); said != "" {
			why += " (" + said + ")"
		}
		return nil, nil, fmt.Errorf("the forward helper did not start: %s; a sandbox image built before forwards could enter it has to be rebuilt", why)
	}
	return p, client, nil
}

// end closes the helper's stdin, which it exits on, and kills it with what it
// started when it has not gone within grace.
func (p *helperProcess) end() {
	_ = p.stdin.Close()
	select {
	case <-p.exited:
		return
	case <-time.After(p.grace):
	}
	killProcessGroup(p.cmd)
	<-p.exited
}

// forwardStderrTail bounds how much of a helper's stderr a refusal carries: the
// refusal travels in one datagram.
const forwardStderrTail = 400

// oneLine is a helper's stderr as one printable line: it ends up on the
// operator's terminal.
func oneLine(t *tailBuffer) string {
	return strings.Join(strings.FieldsFunc(strings.ToValidUTF8(t.String(), ""), func(r rune) bool { return r == ' ' || !unicode.IsPrint(r) }), " ")
}
