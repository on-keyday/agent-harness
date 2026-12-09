package runner

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"sync"

	"github.com/on-keyday/objtrsf/trsf"
)

// sessionRelay is the runner's own trsf.BidirectionalStream, handed to
// agentexec in place of the server's stream.
//
// agentexec takes its stream as a CONSTRUCTOR ARGUMENT to a call that blocks
// for the whole session and defers CloseBoth, and the package has no
// stream-swap entry point — so a rebind is impossible from outside unless the
// stream it holds is one we control. The parameter is an interface, so it can
// be.
//
// Everything the hold needs turns out to be a property of this one object,
// which is why it is the right shape rather than a workaround:
//
//   - stop draining: Read blocks instead of returning, so the PTY buffer fills
//     and the child blocks in write() with nothing dropped.
//   - never close the PTY master: CloseBoth is not forwarded while held. The
//     child is a session leader with that PTY as its controlling terminal
//     (go-pty sets Setsid+Setctty), so closing the master would hang up its
//     session — the exact thing being preserved.
//   - the EOF→SIGHUP ladder becomes UNREACHABLE rather than suppressed. That
//     ladder fires when the stream agentexec holds reaches EOF; the stream it
//     holds is this, and this does not EOF because a server went away.
//
// The alternative was teaching objtrsf's exec package about holds. That would
// put harness policy inside a general-purpose package which cannot know when
// "do not close the PTY" is right — it runs a command against a stream and has
// no notion of a server that will come back.
type sessionRelay struct {
	mu sync.Mutex
	// far is the stream currently pointed at the server. nil means the link is
	// gone: reads park and writes are held rather than failing.
	far trsf.BidirectionalStream
	// wake is closed and replaced whenever far changes, so a parked reader
	// re-checks.
	wake chan struct{}
	// pending is the one chunk read from the far side that could not be
	// delivered, or the bytes that must be written first after a rebind. It is
	// what keeps the gap continuous: a chunk already taken off the wire exists
	// nowhere else.
	pending []byte
	closed  bool
	// inputEnded is set by endInput: Read reports EOF from then on while Write
	// keeps draining. See endInput.
	inputEnded bool

	// held reports whether a hold is armed. It is what separates a GAP from an
	// END, and without it the relay cannot tell them apart: an error from the
	// far stream is a gap to wait out while a hold is in force, and the real
	// end of the session otherwise. Parking unconditionally hung every
	// ordinary session teardown.
	held func() bool

	// log names which branch a gap took. The failure this instruments is
	// silent by construction: agentexec stays parked in its other goroutines,
	// so a relay that ends a session reports nothing anywhere.
	log *slog.Logger
	// task identifies the session in those lines.
	task string
}

func (r *sessionRelay) logf(msg string, args ...any) {
	if r.log == nil {
		return
	}
	r.log.Info("relay: "+msg, append([]any{"task", r.task}, args...)...)
}

func (r *sessionRelay) isHeld() bool { return r.held != nil && r.held() }

// Compile-time proof that the relay can stand in for the server's stream.
// Without this the file builds happily until the first assignment, and the
// whole design rests on this substitution being legal.
var _ trsf.BidirectionalStream = (*sessionRelay)(nil)

func newSessionRelay(far trsf.BidirectionalStream, held func() bool) *sessionRelay {
	return &sessionRelay{far: far, wake: make(chan struct{}), held: held}
}

// withLog attaches the observability the silent-failure mode demands.
func (r *sessionRelay) withLog(log *slog.Logger, task string) *sessionRelay {
	r.log = log
	r.task = task
	return r
}

// rebind points the relay at a new far stream and wakes anything parked.
func (r *sessionRelay) rebind(far trsf.BidirectionalStream) {
	r.mu.Lock()
	r.far = far
	close(r.wake)
	r.wake = make(chan struct{})
	r.mu.Unlock()
}

// detach drops the far stream without closing the near side, which is what a
// disconnect does while a hold is armed.
func (r *sessionRelay) detach() {
	r.mu.Lock()
	r.far = nil
	close(r.wake)
	r.wake = make(chan struct{})
	r.mu.Unlock()
}

func (r *sessionRelay) current() (trsf.BidirectionalStream, chan struct{}, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.far, r.wake, r.closed
}

// wasInputEnded reports whether endInput ran: a cancel, not the far side, ended
// this session's input.
func (r *sessionRelay) wasInputEnded() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inputEnded
}

func (r *sessionRelay) inputDone() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed || r.inputEnded
}

// Read carries the server's bytes toward the child. With no far stream it
// PARKS rather than returning EOF: an EOF here is what agentexec's reaper
// ladder watches for, and the child must not be reaped because a server went
// away.
func (r *sessionRelay) Read(p []byte) (int, error) {
	for {
		far, wake, closed := r.current()
		if closed || r.inputDone() {
			return 0, io.EOF
		}
		if far == nil {
			if !r.isHeld() {
				// No hold: there is nothing to wait for and the session is
				// over. Surfacing EOF is what lets agentexec's ladder reap
				// the child, which is the correct end of an ordinary session.
				r.logf("read: ENDING the session (no far stream, no hold)")
				return 0, io.EOF
			}
			r.logf("read: parking (no far stream, hold armed)")
			<-wake
			continue
		}
		n, err := far.Read(p)
		if err == nil {
			return n, err
		}
		if r.inputDone() {
			return n, io.EOF // endInput cancelled the far stream to wake this read
		}
		if !r.isHeld() {
			r.logf("read: ENDING the session (far error, no hold)", "err", err, "n", n)
			return n, err // an ordinary end: pass it through unchanged
		}
		// Held, and the far side errored. A dying trsf stream can hand back
		// buffered bytes TOGETHER with the error, and the caller here is a
		// frame decoder: give it the bytes and swallow the error, or its
		// io.ReadFull fails mid-header, handleInput returns, agentexec's stdin
		// pipe closes, and its SIGHUP -> SIGTERM -> SIGKILL ladder reaps the
		// child. That is what killed every held session before this branch
		// existed — and it never showed up as an error anywhere, because
		// ExecuteCommandWithOption stays parked in the other goroutines and so
		// no TaskFinished is ever sent.
		if n > 0 {
			r.logf("read: swallowed an error that came with bytes", "err", err, "n", n)
			return n, nil
		}
		r.logf("read: far stream errored while held; dropping it", "err", err)
		// A hold is armed, so the far side dying is a GAP. Drop it and park
		// for the rebind rather than surfacing an error the reaper watches.
		r.mu.Lock()
		if r.far == far {
			r.far = nil
			close(r.wake)
			r.wake = make(chan struct{})
		}
		closedNow := r.closed
		r.mu.Unlock()
		if closedNow {
			return 0, io.EOF
		}
	}
}

// Write carries the child's bytes toward the server. With no far stream the
// bytes are RETAINED, not dropped: they were already taken off the PTY, so
// they exist nowhere else. The retained chunk is flushed ahead of the first
// write after a rebind.
func (r *sessionRelay) Write(p []byte) (int, error) {
	r.mu.Lock()
	far, closed := r.far, r.closed
	if closed {
		r.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	if r.inputEnded && far == nil {
		r.mu.Unlock()
		return len(p), nil // draining a cancelled session: nobody to send it to
	}
	if far == nil {
		if !r.isHeld() {
			r.mu.Unlock()
			r.logf("write: ENDING the session (no far stream, no hold)")
			return 0, io.ErrClosedPipe // an ordinary end, reported as one
		}
		r.logf("write: parking, retaining the chunk", "bytes", len(p))
		// Bounded by one chunk per gap: the drain stops after this, because
		// agentexec's copier blocks on the next Write until a rebind.
		if r.pending == nil {
			r.pending = append([]byte(nil), p...)
		}
		wake := r.wake
		r.mu.Unlock()
		<-wake // park: the PTY buffer fills behind us, and nothing is lost
		return len(p), nil
	}
	pending := r.pending
	r.pending = nil
	draining := r.inputEnded
	r.mu.Unlock()
	if len(pending) > 0 {
		if _, err := far.Write(pending); err != nil && !draining {
			return 0, err
		}
	}
	n, err := far.Write(p)
	if err != nil && draining {
		return len(p), nil
	}
	return n, err
}

// CloseBoth is NOT forwarded: agentexec defers it, and forwarding it would
// close the PTY master and hang up the child's session. The relay closes when
// the task really ends, through close().
func (r *sessionRelay) CloseBoth() error { return nil }

// close ends the relay for good and unblocks anything parked.
func (r *sessionRelay) close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	close(r.wake)
	r.wake = make(chan struct{})
	far := r.far
	r.far = nil
	r.mu.Unlock()
	if far != nil {
		_ = far.CloseBoth()
	}
}

// The rest of trsf.BidirectionalStream. agentexec uses Read/Write/CloseBoth
// (and ID for logging); the remainder is delegated to whatever far stream is
// current, or answered conservatively while there is none — "no data, not
// completed, not EOF" is the truthful answer during a gap, and it is also the
// answer that keeps a poller from concluding the session ended.

func (r *sessionRelay) ID() trsf.StreamID {
	if far, _, _ := r.current(); far != nil {
		return far.ID()
	}
	return 0
}

func (r *sessionRelay) Close() error { return nil } // see CloseBoth

func (r *sessionRelay) WriteContext(ctx context.Context, data []byte) (int, error) {
	done := make(chan struct{})
	var n int
	var err error
	go func() { defer close(done); n, err = r.Write(data) }()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-done:
		return n, err
	}
}

func (r *sessionRelay) HasSendData() bool {
	if far, _, _ := r.current(); far != nil {
		return far.HasSendData()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending) > 0
}

func (r *sessionRelay) Completed() bool {
	_, _, closed := r.current()
	return closed
}

// AppendData is ONE Write, never one per slice: agentexec frames each chunk as
// AppendData(header, payload) from its stdout and stderr goroutines at once,
// and a trsf stream keeps each call whole. Split, the other writer's frame
// lands between a header and its payload, and the server's readOneFrame then
// takes payload bytes for a header (TestRelayKeepsEachAppendDataCallWhole).
func (r *sessionRelay) AppendData(eof bool, data ...[]byte) error {
	if len(data) == 0 {
		return nil
	}
	_, err := r.Write(bytes.Join(data, nil))
	return err
}

func (r *sessionRelay) AppendDataContext(ctx context.Context, eof bool, data ...[]byte) error {
	if len(data) == 0 {
		return nil
	}
	_, err := r.WriteContext(ctx, bytes.Join(data, nil))
	return err
}

func (r *sessionRelay) ReadContext(ctx context.Context, p []byte) (int, error) {
	done := make(chan struct{})
	var n int
	var err error
	go func() { defer close(done); n, err = r.Read(p) }()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-done:
		return n, err
	}
}

func (r *sessionRelay) ReadDirect(maxN uint64) ([]byte, bool, error) {
	buf := make([]byte, maxN)
	n, err := r.Read(buf)
	return buf[:n], false, err
}

func (r *sessionRelay) ReadDirectContext(ctx context.Context, maxN uint64) ([]byte, bool, error) {
	buf := make([]byte, maxN)
	n, err := r.ReadContext(ctx, buf)
	return buf[:n], false, err
}

func (r *sessionRelay) HasRecvData() bool {
	if far, _, _ := r.current(); far != nil {
		return far.HasRecvData()
	}
	return false
}

// EOF stays false while a hold is in force. It is the predicate the reaper
// ladder consults, and during a gap the session has not ended.
func (r *sessionRelay) EOF() bool {
	_, _, closed := r.current()
	return closed
}

func (r *sessionRelay) Cancel() {
	if far, _, _ := r.current(); far != nil {
		far.Cancel()
	}
}

// endInput is how a cancel reaches the child (pillar A spec, A-D16): Read
// reports EOF from now on, which ends agentexec's input copy and so runs its
// SIGHUP → SIGTERM → SIGKILL ladder — the path every other end of a session
// takes — instead of the bare SIGKILL a context cancel gives a PTY child. An
// agent that is hung up can end the tool processes it started in sessions of
// their own; one that is SIGKILLed cannot (F5).
//
// Write keeps succeeding, discarding what it can no longer forward: a child on
// its way out still writes, and a PTY nobody drains would block it there until
// the ladder's SIGKILL. The far stream is cancelled so a Read parked in it
// returns. Unlike close, this works while a hold is armed: a cancel is an end,
// not a gap.
func (r *sessionRelay) endInput() {
	r.mu.Lock()
	if r.inputEnded || r.closed {
		r.mu.Unlock()
		return
	}
	r.inputEnded = true
	close(r.wake)
	r.wake = make(chan struct{})
	far := r.far
	r.mu.Unlock()
	r.logf("input ended: the child is being hung up")
	if far != nil {
		far.Cancel()
	}
}
