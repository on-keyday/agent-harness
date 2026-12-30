package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/termmode"
	"github.com/on-keyday/agent-harness/vtgrid"
	"github.com/on-keyday/objtrsf/exec/frame"
	"github.com/on-keyday/objtrsf/trsf"
)

// frameHeaderAt decodes the exec/frame.FrameHeader at the start of b, which
// must hold at least frame.FrameHeaderSize bytes. The header's layout and size
// both come from exec/frame/frame.bgn; nothing here restates them.
func frameHeaderAt(b []byte) frame.FrameHeader {
	var h frame.FrameHeader
	// Cannot fail: the header is fixed-size and gets exactly that many bytes.
	_ = h.DecodeExact(b[:frame.FrameHeaderSize])
	return h
}

// viewerQueueDepth bounds per-viewer buffering. A viewer that cannot drain its
// queue this fast is dropped (it can never block the runner pump or the writer).
const viewerQueueDepth = 256

// viewerConn is one read-only observer of the session. Its output is delivered
// through a bounded channel by a dedicated pump; its input is read-and-discarded.
type viewerConn struct {
	stream trsf.BidirectionalStream
	ch     chan []byte
	cancel context.CancelFunc
	// cowriter distinguishes the two observer kinds that share this struct and
	// this map: a viewer's input is discarded, a cowriter's is forwarded to the
	// runner. They differ in what the operator can DO through them, so the
	// counts are reported apart rather than as one "observers" total.
	cowriter bool
	// allowResize is ORTHOGONAL to cowriter: it says this observer's
	// TerminalWindowSize frames are honoured. Recorded per attach from the
	// caller's exec_resize capability, because that is the only moment the
	// principal is known — the frames themselves carry no identity.
	allowResize bool
}

// readOneFrame reads exactly one wire-encoded frame (header + payload)
// from r and returns the concatenated bytes. Used by runnerPump to keep
// ring-buffer entries aligned to frame boundaries: a byte-level ring that
// wraps mid-frame would feed the client's parser a bogus header and
// deadlock it on a fake Len. Returns the read error verbatim — callers
// should stop the session on any non-nil error.
func readOneFrame(r io.Reader) ([]byte, error) {
	hdr := make([]byte, frame.FrameHeaderSize)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, err
	}
	payloadLen := frameHeaderAt(hdr).Len
	out := make([]byte, frame.FrameHeaderSize+int(payloadLen))
	copy(out, hdr)
	if payloadLen > 0 {
		if _, err := io.ReadFull(r, out[frame.FrameHeaderSize:]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// capReplayTail returns the suffix of frame-aligned replay data whose length is
// ≤ limit, starting at a frame boundary that is ALSO a VT ground-state boundary.
// limit==0 (or data already within limit) returns data unchanged.
//
// The ring stores complete frames, so dropping whole LEADING frames keeps the
// client's exec/frame parser aligned; the dropped frames are older scrollback an
// observer does not need to render the current screen. But a frame boundary is
// NOT a VT escape-sequence boundary: cropping in the middle of an OSC/DCS/CSI
// sequence delivers that sequence's TAIL to the client's emulator, which — fresh
// in ground state — renders it as stray printable text (the reported symptom: a
// window-title OSC whose head was evicted bleeds its trailing characters into
// the grid pane; see TestCapReplayTail_NoOSCLeak). So the crop must start where
// vtGroundScan reports ground state.
//
// Among ground-safe frame boundaries the smallest fitting suffix wins. If none
// fits the limit, we fall back to the LATEST ground-safe boundary seen (backing
// up to include a sequence's head is safe and cannot bleed a tail — correctness
// over the soft byte cap). The last frame is thus never split, and the result is
// never empty.
func capReplayTail(data []byte, limit uint32) []byte {
	if limit == 0 || len(data) <= int(limit) {
		return data
	}
	lim := int(limit)
	var sc vtGroundScan
	off := 0
	lastGround := 0 // start-of-stream is a ground-state boundary by definition
	for off < len(data) {
		if sc.ground() {
			// Smallest ground-safe suffix that fits the limit: take it.
			if off > 0 && len(data)-off <= lim {
				return data[off:]
			}
			lastGround = off
		}
		if len(data)-off < frame.FrameHeaderSize {
			break // malformed tail
		}
		total := frame.FrameHeaderSize + int(frameHeaderAt(data[off:]).Len)
		if total <= 0 || off+total > len(data) {
			break // malformed frame; don't split it
		}
		sc.scan(data[off+frame.FrameHeaderSize : off+total])
		off += total
	}
	return data[lastGround:]
}

// encodeStdoutFrame wraps payload in one exec/frame Stdout frame (1-byte type +
// 4-byte big-endian length + payload), matching the wire format runnerPump
// forwards and the ring stores, so a synthesised frame is indistinguishable
// from a live one to the client's parser.
func encodeStdoutFrame(payload []byte) []byte {
	return encodeFrame(frame.FrameType_Stdout, payload)
}

// encodeSynthFrame wraps payload as a Synth frame: bytes this SERVER invented —
// a terminal-mode preamble, a screen repaint — rather than bytes the PTY
// emitted.
//
// They reach the terminal exactly like output and at exactly this position in
// the stream, so the type changes nothing about where they go. It exists so a
// reader that cares which is which can tell — `session snapshot --raw` promises
// the bytes the process actually produced, and cannot keep that promise if
// invented ones wear the same label.
func encodeSynthFrame(payload []byte) []byte {
	return encodeFrame(frame.FrameType_Synth, payload)
}

func encodeFrame(typ frame.FrameType, payload []byte) []byte {
	h := frame.FrameHeader{Type: typ, Len: uint32(len(payload))}
	return append(h.MustAppend(make([]byte, 0, frame.FrameHeaderSize+len(payload))), payload...)
}

// SessionHooks lets the controller observe SessionMux state transitions.
// Any field may be nil. Hooks fire from goroutines other than the caller's,
// so callbacks must be safe to call concurrently with other SessionMux
// methods (do not call back into the same SessionMux's Stop()/Attach()
// synchronously without expecting reentrancy).
type SessionHooks struct {
	OnAttach func(taskID string)
	OnDetach func(taskID string)
	// OnStop names the mux too: by the time it fires the task may be on a
	// later run, with a mux of its own.
	OnStop func(taskID string, m *SessionMux)
	// OnActivity fires when the session's PTY output quiescence crosses the
	// protocol.ActivityBusyThreshold edge in either direction (busy=true on
	// the first tick that sees fresh output, busy=false once output has been
	// quiet for the threshold). Edge-triggered with idleWatchTick granularity;
	// no per-frame cost. lastOutputUnixNano is the timestamp at detection.
	OnActivity func(taskID string, busy bool, lastOutputUnixNano int64)
	// OnObservers fires when the observer set changes — a viewer or cowriter
	// attached or left. It exists because those attaches deliberately do NOT
	// touch the task state machine (only a control attach moves
	// Running/Detached), so nothing else tells an event-driven client that the
	// counts moved. Always dispatched off the mux lock: it is called from
	// under m.mu on the drop path.
	OnObservers func(taskID string)
}

// SessionMux owns the runner-side bidi stream for a detachable interactive
// session. It pumps runner output into a RingBuffer, forwards to whatever
// tuiStream is currently attached, and accepts new client tuiStreams that
// take over from any existing attach.
type SessionMux struct {
	ctx    context.Context
	cancel context.CancelFunc

	taskID string
	// terminal is false for a session whose frames are not terminal output
	// (the event-stream kind): see NewSessionMux.
	terminal bool
	// pipe: the session's child runs on pipes, not a PTY (A-D33). It writes
	// bare LF and reads LF, where a terminal's line discipline would have
	// turned LF into CRLF on output (ONLCR) and Enter's CR into LF on input
	// (ICRNL). The server makes both translations toward everything that
	// plays the session as a terminal — the screen model, every client's
	// output, and client input — and nowhere else: the ring and the record
	// keep the bytes the child wrote.
	pipe   bool
	runner trsf.BidirectionalStream
	ring   *RingBuffer
	modes  *termmode.Tracker

	// screen is the session's terminal state as a grid, fed from the same
	// frames the ring gets. It exists from the mux's first byte rather than
	// from the first attach, and that is the point: its whole value is having
	// seen output the ring has since evicted, so one created later could only
	// be seeded from the ring — which is the ring with extra steps.
	//
	// Its own mutex rather than m.mu, for the reason termmode.Tracker has one: the
	// feed sits on runnerPump's hot path, and m.mu is held by fan-out and by
	// attach. vtgrid.Terminal has no internal locking of its own.
	screenMu sync.Mutex
	screen   *vtgrid.Terminal

	// recState is the session's PTY record (pillar A, A1; session_record.go).
	recState

	// runnerWriteMu serializes writes to the runner stream and keeps them
	// frame-atomic. With multi-writer (one control tui + N cowriters all
	// forwarding input), an unsynchronised write could interleave a cowriter
	// frame into the middle of a control frame and desync the runner's
	// frame-aligned reader. Every forwarder writes ONE complete frame under
	// this lock. Distinct from mu (which guards attach/viewer state).
	runnerWriteMu sync.Mutex

	// lastOutput is the unix-nano timestamp of the most recent Stdout/Stderr
	// frame received from the runner (0 = none yet). Control frames do not
	// count. Stamped by runnerPump on every output frame; read by List
	// enrichment and idle watchers. Byte-level quiescence of this value is
	// the busy/idle signal: an in-flight agent TUI repaints its spinner
	// ~every 100ms, an idle prompt emits nothing at all.
	lastOutput atomic.Int64
	// endReason is the runner's End frame reason, once one arrived: why it
	// ended the session (e.g. refusing to start it). See EndReason.
	endReason atomic.Pointer[string]

	// The stamps await-idle's lifecycle/program legs compare (await-idle
	// signal spec D6, D7, D18), all server-clock unix nanos, 0 = never.
	// muxStart floors every comparison: a state reported before this session
	// began (lifecycle carried across a resume) is not this session's.
	// lastInput is the last client Stdin frame forwarded to the runner —
	// never a resize, a Control frame or the server's own 7501 probe reply.
	// programAt is the last change of the root 7501 record's state or kind;
	// programWorkingAt the last change TO working.
	muxStart         int64
	lastInput        atomic.Int64
	programAt        atomic.Int64
	programWorkingAt atomic.Int64
	// carried* are a background run's facts from before a deliberate restart
	// (carryRunFacts, A-D13); zero on a mux that was not re-adopted.
	carriedProgramWorkingAt atomic.Int64
	carriedSawOutput        atomic.Bool
	carriedLastInput        atomic.Int64
	// carriedProgramAt is when the restored program state was really
	// reported; loadedProgramAt is the stamp loadScreen gave it. While the
	// mux's programAt still equals loadedProgramAt, the state is the restored
	// one and carriedProgramAt is its time.
	carriedProgramAt atomic.Int64
	loadedProgramAt  atomic.Int64

	// mainMark is the ring append-index of the frame at which the session last
	// returned to the primary screen (a full-screen app's alt-screen exit).
	// On reattach, when the session is currently on the primary screen, replay
	// starts here instead of at the ring head, skipping the dead alt-screen
	// episode whose verbatim replay would corrupt the display. Zero (the
	// default) means "no alt-screen exit recorded" → full replay. Atomic so the
	// runner pump can publish it without coordinating with the attach path.
	mainMark atomic.Int64

	// altTransitions records, in ring append-index order, every alternate-screen
	// switch the session has made, so replaySnapshot can ask the one question
	// that decides whether a finished episode has to be trimmed: was the session
	// on the alternate screen at the ring's OLDEST surviving frame?
	//
	// "Is the most recent entry still in the ring" is the tempting predicate and
	// is unsound. With two episodes E1(a1..x1) and E2(a2..x2), a ring starting
	// between a1 and x1 leaves a2 present while E1 straddles the start — and it
	// is E1's fragments that would paint the primary screen.
	//
	// Pruned lazily, when read, so the per-frame hot path never touches it;
	// altBeforeOldest carries the direction of the most recently pruned entry,
	// which IS the state at the oldest surviving frame.
	altMu           sync.Mutex
	altTransitions  []altTransition
	altBeforeOldest bool

	// idleTick is ArmIdleWatcher's poll interval: idleWatchTick, set by
	// newSessionMux. A field so a test can shorten it on its own mux before
	// arming; nothing in production changes it.
	idleTick time.Duration

	mu        sync.Mutex
	tui       trsf.BidirectionalStream
	tuiCancel context.CancelFunc

	viewers map[*viewerConn]struct{}

	// lastWinSize is the raw wire bytes of the most recent TerminalWindowSize
	// control frame seen on the tui→runner direction (the controlling client's
	// PTY size). Replayed verbatim to a new viewer ahead of the ring so a
	// read-only snapshot can size its terminal grid to match the size the
	// absolute-positioned output was painted at. An observer's own size is
	// discarded unless it holds exec_resize, so without this it could not learn
	// the size and would mis-render full-screen TUIs. Guarded by mu.
	lastWinSize []byte

	onDetach    func(taskID string)
	onAttach    func(taskID string)
	onObservers func(taskID string)
	onStop      func(taskID string, m *SessionMux)

	stopOnce sync.Once
	stopped  chan struct{}
}

// NewSessionMux creates a SessionMux and starts the runner pump goroutine.
// parentCtx cancellation propagates to Stop. Hooks are installed before
// runnerPump starts, eliminating any race window.
//
// kind decides whether the session has a TERMINAL. Only a PTY kind does: for
// the event-stream kind the frames carry NDJSON, and the terminal model this
// mux keeps for a PTY — the mode tracker and the screen grid, and the
// preamble and repaint an attach is sent from them — has nothing to model.
// Sending them anyway is not harmless: the repaint is a terminal program with
// no trailing newline, so it arrived glued to the stream's next line, and the
// chat that read it wrote its escapes straight to the operator's terminal.
func NewSessionMux(parentCtx context.Context, taskID string, kind protocol.TaskKind, runner trsf.BidirectionalStream, ring *RingBuffer, hooks SessionHooks) *SessionMux {
	return newSessionMux(parentCtx, taskID, kind, false, runner, ring, hooks)
}

// newSessionMux is NewSessionMux for a session whose child may run on pipes
// (noPTY, A-D33): see SessionMux.pipe.
func newSessionMux(parentCtx context.Context, taskID string, kind protocol.TaskKind, noPTY bool, runner trsf.BidirectionalStream, ring *RingBuffer, hooks SessionHooks) *SessionMux {
	ctx, cancel := context.WithCancel(parentCtx)
	m := &SessionMux{
		ctx:      ctx,
		cancel:   cancel,
		taskID:   taskID,
		terminal: protocol.IsPTYKind(kind),
		pipe:     noPTY && protocol.IsPTYKind(kind),
		runner:   runner,
		ring:     ring,
		modes:    termmode.New(),
		// 80x24 because the server has no size to use: the PTY's size reaches
		// it only as a TerminalWindowSize frame — from the opener's
		// applyInitialWindowSize, or from a client as it attaches — and the
		// first of those arrives right after the stream opens. So the default
		// is what the grid renders for the handful of bytes before anyone has
		// said, and the conventional terminal size is the honest answer to
		// "what does this session believe it is" in that window.
		screen:      vtgrid.New(80, 24),
		muxStart:    time.Now().UnixNano(),
		idleTick:    idleWatchTick,
		stopped:     make(chan struct{}),
		viewers:     make(map[*viewerConn]struct{}),
		onAttach:    hooks.OnAttach,
		onDetach:    hooks.OnDetach,
		onObservers: hooks.OnObservers,
		onStop:      hooks.OnStop,
	}
	go m.runnerPump()
	if hooks.OnActivity != nil {
		go m.activityWatcher(hooks.OnActivity, protocol.ActivityBusyThreshold, idleWatchTick)
	}
	return m
}

// activityWatcher is the resident busy/idle edge detector behind
// SessionHooks.OnActivity. Same lazy-poll idiom as ArmIdleWatcher: sample the
// lastOutput atomic every tick instead of touching the per-frame hot path.
// Initial state is idle (no output yet renders no badge anyway), so the
// first output frame produces a busy edge within one tick. threshold/tick are
// parameters only so tests can run the edge logic at fast timescales;
// production always passes protocol.ActivityBusyThreshold / idleWatchTick.
func (m *SessionMux) activityWatcher(fn func(taskID string, busy bool, lastOutputUnixNano int64), threshold, tick time.Duration) {
	t := time.NewTicker(tick)
	defer t.Stop()
	busy := false
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
		}
		lo := m.lastOutput.Load()
		nowBusy := lo != 0 && time.Now().UnixNano()-lo < threshold.Nanoseconds()
		if nowBusy != busy {
			busy = nowBusy
			fn(m.taskID, busy, lo)
		}
	}
}

// runnerPump reads ONE frame at a time from the runner stream, appends the
// wire-encoded frame to the ring, and forwards it to the attached tui
// (if any). Reading per-frame (instead of per-arbitrary-byte-chunk) is
// what keeps the ring's drop policy aligned to frame boundaries: when a
// future Append wraps around, the dropped entry is one or more *whole*
// frames, never a partial header. It calls Stop on exit so that a
// runner-side EOF/error tears everything down.
// recordFrame applies one inbound frame to everything that must see it: the
// mode tracker, the screen model, the ring, and the alt-screen bookkeeping the
// replay start point depends on.
//
// Extracted so a second producer of frames cannot see a subset. The
// alt-transition mark in particular lives OUTSIDE the obvious
// feed-modes-and-write-screen block, so code that copied the visible part
// would silently keep a stale replay start point.
func (m *SessionMux) recordFrame(frameBytes []byte) {
	// Held for the whole frame so a record started now neither repeats nor
	// misses it (StartRecording seeds from the ring under the same lock).
	m.recMu.Lock()
	defer m.recMu.Unlock()
	output := false
	// Track DEC private-mode state from display output so a reattach can
	// re-establish modes (e.g. a hidden cursor) whose controlling sequence
	// has since been evicted from the ring. Only Stdout/Stderr carry it.
	wasAlt := m.modes.OnAltScreen()
	if len(frameBytes) >= frame.FrameHeaderSize {
		switch frame.FrameType(frameBytes[0]) {
		case frame.FrameType_Stdout, frame.FrameType_Stderr:
			output = m.terminal
			if m.terminal {
				shown := frameBytes[frame.FrameHeaderSize:]
				if m.pipe {
					shown = onlcr(shown)
				}
				m.modes.Feed(shown)
				m.screenMu.Lock()
				before := m.screen.ProgramStatus()
				_, _ = m.screen.Write(shown)
				m.stampProgramChange(before, m.screen.ProgramStatus())
				probes := m.screen.TakeProgramStatusQueries()
				m.screenMu.Unlock()
				m.answerProgramStatusProbes(probes)
			}
			m.lastOutput.Store(time.Now().UnixNano())
		}
	}
	m.ring.Append(frameBytes)
	// If this frame carried the alt-screen exit (alt → primary), mark it as
	// the replay start point: everything before is a now-finished
	// full-screen episode that must not be replayed verbatim. The mark is
	// the just-appended frame's index, so replay includes the ESC[?1049l
	// itself (ensuring a reattaching client also leaves the alt buffer).
	if nowAlt := m.modes.OnAltScreen(); nowAlt != wasAlt {
		idx := m.ring.AppendCount() - 1
		if wasAlt && !nowAlt {
			m.mainMark.Store(int64(idx))
		}
		m.altMu.Lock()
		m.altTransitions = append(m.altTransitions, altTransition{index: idx, entered: nowAlt})
		m.altMu.Unlock()
	}
	// After the screen took the frame, so a rotation's head shows it.
	if output {
		m.recordOutputLocked(frameBytes)
	}
}

// loadScreen seeds a freshly built mux with a screen the PREVIOUS server
// captured, by feeding those bytes to the grid and the mode tracker — and to
// nothing else.
//
// Not the ring, and that is the whole design. The ring is what the runner sent
// THIS server; a repaint program the previous one wrote is not history, and
// putting it there made two things wrong at once. It showed up in
// `snapshot --raw`'s replay as though it had crossed the wire, and — the bug
// that sent me looking — the model stayed blank, because recordFrame feeds the
// grid only for Stdout/Stderr. attachObserver ends every replay with a repaint
// built FROM that model, so the blank one went out LAST and erased the screen it
// was supposed to complete. Measured on a re-adopted session: 829 replayed
// bytes, 460 of them the restored screen and 369 the blank repaint that wiped
// it, and a client showing nothing but the window title.
//
// Feeding the model instead needs no new delivery path at all: the repaint every
// attach already sends becomes correct, for the control client, for a viewer,
// and for a grid pane that asked for no history.
//
// Callers must load BEFORE the runner is told to resume (see rebindHeldSessions)
// so the gap's buffered output paints on top of this rather than under it, and
// before the mux joins the session registry, so no observer can attach against a
// model that is still empty.
func (m *SessionMux) loadScreen(b []byte) {
	// A session with no terminal models nothing, including a screen a
	// previous server captured for it: a capture written before the stream
	// kind stopped being modelled still carries a repaint, and feeding it here
	// would hand every later attach a mode preamble built from it.
	if len(b) == 0 || !m.terminal {
		return
	}
	m.modes.Feed(b)
	m.screenMu.Lock()
	before := m.screen.ProgramStatus()
	_, _ = m.screen.Write(b)
	m.stampProgramChange(before, m.screen.ProgramStatus())
	// A probe in a loaded capture was asked of a previous server by a
	// program that settled its answer long ago: drop it, never answer it.
	_ = m.screen.TakeProgramStatusQueries()
	m.screenMu.Unlock()
}

// answerProgramStatusProbes writes the OSC 7501 probe reply into the PTY's
// input once per probe seen on the LIVE output. The operator's terminals do
// not know 7501, and claude probes once, at startup, often with nobody
// attached, so the server is the only party that can answer
// (docs/superpowers/specs/2026-10-27-task-lifecycle-design.md D18). This is
// the one terminal query the harness answers itself; every other one still
// round-trips to the client.
func (m *SessionMux) answerProgramStatusProbes(n int) {
	for ; n > 0; n-- {
		if err := m.writeFrameToRunner(encodeFrame(frame.FrameType_Stdin, []byte(vtgrid.ProgramStatusQueryReply))); err != nil {
			return
		}
	}
}

// loadHeldCapture applies a capture the previous server wrote for this session:
// wire frames, in order, each through the path its own type already has.
//
// The capture is FRAMES rather than a bare repaint program because a screen is
// not the only thing that has to survive the gap. The PTY size does too — the
// grid a repaint was painted at has dimensions, and an attach replays a size
// ahead of the ring — and a size is already a frame. Storing frames means no new
// on-disk format, no second file, and one reader: whatever the capture carries
// is applied by the code that would have applied it live.
//
// Applying the size frame does three jobs in one call, all of them needed here:
// it records lastWinSize (so every later attach replays a size), it resizes the
// grid (so the repaint lands on the geometry it was written for), and it writes
// the frame to the runner stream — which is also what makes that stream exist
// for the peer at all, the rebind's own precondition.
//
// Reports what was found so the caller can say which half is missing.
func (m *SessionMux) loadHeldCapture(b []byte) (gotSize, gotScreen bool, err error) {
	r := bytes.NewReader(b)
	for {
		fb, rerr := readOneFrame(r)
		if rerr != nil {
			return gotSize, gotScreen, nil // EOF, or a truncated tail we stop at
		}
		switch {
		case frameIsWinSize(fb):
			if aerr := m.applyWinSizeFrame(fb); aerr != nil {
				return gotSize, gotScreen, aerr
			}
			gotSize = true
		case len(fb) > frame.FrameHeaderSize && frame.FrameType(fb[0]) == frame.FrameType_Synth:
			m.loadScreen(fb[frame.FrameHeaderSize:])
			gotScreen = true
		}
	}
}

// heldCapture is what loadHeldCapture reads back: this session's PTY size and
// its screen, as frames. Empty when there is nothing worth keeping (a session
// nobody ever attached to has no size, and a blank grid still repaints, so the
// size alone can be the whole capture).
//
// The screen is the repaint followed by the tracker's Modes — the
// input-affecting modes (bracketed paste, mouse, application cursor keys) that
// Repaint deliberately leaves to the tracker. Without them the next server's
// tracker starts empty, and a program that set bracketed paste once at startup
// is never again reported as wanting it to an attaching terminal. Modes and not
// Preamble: the repaint already selects the screen and sets DECTCEM, and a
// second ESC[?1049h fed to the grid would enter the alternate screen over what
// it just painted.
//
// The cursor is positioned once more after the modes. Restoring DECOM homes
// it, and the tracker of a mux that loaded a capture has seen the repaint's own
// ESC[?6l — so from the second held restart on, the cursor came back at the
// top-left and claude, which draws relative to it, painted its prompt there.
func (m *SessionMux) heldCapture() []byte {
	var out []byte
	if wz := m.lastWinSizeBytes(); len(wz) > 0 {
		out = append(out, wz...)
	}
	return append(out, m.screenTail()...)
}

// screenTail is how a client is handed the current screen: the repaint, the
// tracker's Modes after it (the repaint clears DECOM/DECAWM to address cells
// and selects the screen itself, see vtgrid Repaint), and the cursor placed
// once more because restoring DECOM homes it. One synthesised frame; nil for a
// session with no terminal. A held capture ends with it, and so does every
// attach's replay.
func (m *SessionMux) screenTail() []byte {
	if p := m.screenTailPayload(); len(p) > 0 {
		return encodeSynthFrame(p)
	}
	return nil
}

// screenTailPayload is screenTail's bytes before framing, for a recording
// segment's head (synthEntry frames it there).
func (m *SessionMux) screenTailPayload() []byte {
	if !m.terminal {
		return nil
	}
	m.screenMu.Lock()
	rp := m.screen.Repaint()
	x, y, _ := m.screen.Cursor()
	m.screenMu.Unlock()
	if len(rp) == 0 {
		return nil
	}
	// ASCII in G0 and G1, G0 invoked, BEFORE the repaint: vtgrid models no
	// charsets and its repaint selects none, so a client left in an app's DEC
	// graphics set (by the preamble, or by the history) would draw the screen
	// in line-drawing glyphs. Modes() puts the app's own charsets back after.
	screen := append([]byte("\x1b(B\x1b)B\x0f"), rp...)
	screen = append(screen, m.modes.Modes()...)
	return fmt.Appendf(screen, "\x1b[%d;%dH", y+1, x+1)
}

func (m *SessionMux) runnerPump() {
	defer m.Stop()
	for {
		if m.ctx.Err() != nil {
			return
		}
		frameBytes, err := readOneFrame(m.runner)
		if err != nil {
			return
		}
		if reason, ok := endReasonOf(frameBytes); ok {
			m.endReason.Store(&reason)
		}
		m.recordFrame(frameBytes)
		frameBytes = m.clientFrames(frameBytes)
		m.mu.Lock()
		tui := m.tui
		m.mu.Unlock()
		if tui != nil {
			if werr := tui.AppendData(false, frameBytes); werr != nil {
				m.mu.Lock()
				m.detachLocked(tui)
				m.mu.Unlock()
			}
		}
		// Fan out to viewers (non-blocking). A viewer whose queue is full
		// cannot keep up and is dropped here — never blocking this pump.
		m.mu.Lock()
		for v := range m.viewers {
			select {
			case v.ch <- frameBytes:
			default:
				m.dropViewerLocked(v)
			}
		}
		m.mu.Unlock()
	}
}

// fanoutToViewersLocked delivers one complete frame to every observer
// (viewers AND cowriters, both live in m.viewers) non-blocking, dropping any
// whose bounded queue is full — identical policy to runnerPump's output
// fan-out. Caller MUST hold m.mu. Used to propagate a control-client resize to
// observers so a long-lived read-only renderer tracks the current PTY size
// instead of the stale attach-time size.
func (m *SessionMux) fanoutToViewersLocked(fb []byte) {
	for v := range m.viewers {
		select {
		case v.ch <- fb:
		default:
			m.dropViewerLocked(v)
		}
	}
}

// Attach installs a new tui stream. If one is already attached it is
// force-closed (takeover semantics). The ring buffer contents are replayed
// to the new tui before live forwarding resumes.
func (m *SessionMux) Attach(ctx context.Context, tui trsf.BidirectionalStream, r protocol.AttachReplay, limit uint32) (uint64, error) {
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return 0, errors.New("session_mux: stopped")
	}
	old := m.tui
	if m.tuiCancel != nil {
		m.tuiCancel()
	}
	m.tui = tui
	tuiCtx, tuiCancel := context.WithCancel(m.ctx)
	m.tuiCancel = tuiCancel
	m.mu.Unlock()

	// Force-close the previous tui (takeover).
	if old != nil {
		_ = old.CloseBoth()
	}

	replay, history := m.attachReplay(false, r, limit)
	if len(replay) > 0 {
		if err := tui.AppendData(false, replay); err != nil {
			m.mu.Lock()
			if m.tui == tui {
				m.tui = nil
				m.tuiCancel = nil
			}
			m.mu.Unlock()
			tuiCancel()
			return 0, err
		}
	}

	if m.onAttach != nil {
		m.onAttach(m.taskID)
	}

	go m.tuiPump(tuiCtx, tui)
	return history, nil
}

// attachReplay is everything an attaching client receives ahead of live
// output, and how many of those bytes are ring history. Both attach paths build
// it here, so they cannot drift again (the control path once replayed the
// whole ring whatever it asked for, and both sent the modes before the repaint
// that overrides some of them).
//
//   - An observer gets the PTY size first, so its emulator resizes before
//     anything positioned absolutely arrives. (The control client owns the
//     size; it is never told one.)
//   - AttachReplay_Screen on a session with a screen: screenTail alone. The
//     repaint selects the screen and sets the cursor visibility itself, so the
//     preamble's head has nothing to add.
//   - Otherwise (ring, or screen on a session with no screen model — the
//     event-stream kind, whose chat would open empty): the mode preamble, so
//     the history renders on the right screen with the right modes; the
//     history, capped at limit; then screenTail, which overwrites what the
//     history left on screen and restores the modes the repaint cleared.
//
// The observer path calls this under m.mu (lastWinSize lives there); it takes
// no lock of its own beyond the screen's.
func (m *SessionMux) attachReplay(observer bool, r protocol.AttachReplay, limit uint32) ([]byte, uint64) {
	var out []byte
	if observer && len(m.lastWinSize) > 0 {
		out = append(out, m.lastWinSize...)
	}
	if r == protocol.AttachReplay_Screen && m.terminal {
		return append(out, m.screenTail()...), 0
	}
	if pre := m.modes.Preamble(); len(pre) > 0 {
		out = append(out, encodeSynthFrame(pre)...)
	}
	history := capReplayTail(m.clientFrames(m.replaySnapshot()), limit)
	out = append(out, history...)
	// The screen is read AFTER the history: on the control path live frames
	// may already be flowing to the client, and a screen read first would be
	// older than the ring it follows.
	return append(out, m.screenTail()...), uint64(len(history))
}

// notifyObservers dispatches the observer-set-changed hook without holding
// m.mu — dropViewerLocked runs under the lock, and a hook that publishes to
// pubsub from there would invert the lock order against runnerPump's fan-out.
func (m *SessionMux) notifyObservers() {
	if m.onObservers != nil {
		go m.onObservers(m.taskID)
	}
}

// AttachViewer adds a read-only observer (its input is discarded). Unlike
// Attach it does NOT take the writer slot or fire onAttach. replayLimit caps the
// replayed ring bytes (0 = full).
func (m *SessionMux) AttachViewer(ctx context.Context, stream trsf.BidirectionalStream, r protocol.AttachReplay, replayLimit uint32, allowResize bool) (uint64, error) {
	return m.attachObserver(stream, false, r, replayLimit, allowResize)
}

// AttachCoWriter adds a non-takeover writer: it observes output like a viewer
// AND forwards its input to the runner, EXCEPT TerminalWindowSize frames, which
// are dropped — a cowriter has no size authority (only the control client owns
// the PTY size). Lets an agent co-drive a session alongside a human controller
// without kicking them; the human keeps size ownership so the PTY isn't resized
// out from under them.
func (m *SessionMux) AttachCoWriter(ctx context.Context, stream trsf.BidirectionalStream, r protocol.AttachReplay, replayLimit uint32, allowResize bool) (uint64, error) {
	return m.attachObserver(stream, true, r, replayLimit, allowResize)
}

// attachObserver registers a viewer (forwardInput=false) or cowriter
// (forwardInput=true): adds it to the output fan-out, replays size+modes+ring,
// and starts its output pump plus either an input drain or an input forwarder.
func (m *SessionMux) attachObserver(stream trsf.BidirectionalStream, forwardInput bool, r protocol.AttachReplay, replayLimit uint32, allowResize bool) (uint64, error) {
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return 0, errors.New("session_mux: stopped")
	}
	vctx, vcancel := context.WithCancel(m.ctx)
	v := &viewerConn{stream: stream, ch: make(chan []byte, viewerQueueDepth), cancel: vcancel, cowriter: forwardInput, allowResize: allowResize}
	m.viewers[v] = struct{}{}
	// Snapshot replay state under the SAME lock as the insert so runnerPump's
	// fan-out cannot interleave between "added" and "snapshotted".
	replay, history := m.attachReplay(true, r, replayLimit)
	// The replay is QUEUED, not written here, and it goes in while m.mu is
	// still held. That is what keeps it ahead of live frames: runnerPump's
	// fan-out needs the same lock to enqueue anything, so nothing can slip in
	// front of an entry made under it. Ordering comes from the lock rather than
	// from writing first.
	//
	// It used to be a synchronous AppendData, which was survivable only while
	// the replay could be empty — an attach to a session with nothing buffered
	// wrote nothing and could not block. The screen repaint is never empty (a
	// blank 80x24 screen still costs ~380 bytes), so that write would now
	// happen on EVERY attach and an observer that cannot take it would wedge
	// the attach call itself. This file's policy is that an observer which
	// cannot keep up is dropped and never blocks anyone, and the queue is where
	// that policy lives.
	//
	// The cost is that a doomed observer now fails asynchronously, by being
	// dropped, instead of returning an error from the attach. v.ch is fresh
	// here, so the send below cannot fail for want of room.
	if len(replay) > 0 {
		v.ch <- replay
	}
	m.mu.Unlock()

	go m.viewerOutputPump(vctx, v)
	go m.observerInputPump(vctx, v)
	// Announce only once the observer is actually streaming, so a subscriber
	// that refreshes on the event sees the count it is being told about.
	m.notifyObservers()
	return history, nil
}

// viewerOutputPump drains v.ch to the viewer stream. Drops the viewer on write error.
func (m *SessionMux) viewerOutputPump(ctx context.Context, v *viewerConn) {
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-v.ch:
			if err := v.stream.AppendData(false, b); err != nil {
				m.dropViewer(v)
				return
			}
		}
	}
}

// anyViewerForTest returns one attached observer, or nil. Test-only accessor:
// the viewers map is unexported and a test that wants to drop "one of them"
// has no other way to name a member.
func (m *SessionMux) anyViewerForTest() *viewerConn {
	m.mu.Lock()
	defer m.mu.Unlock()
	for v := range m.viewers {
		return v
	}
	return nil
}

func (m *SessionMux) dropViewer(v *viewerConn) {
	m.mu.Lock()
	m.dropViewerLocked(v)
	m.mu.Unlock()
}

// dropViewerLocked removes and tears down a viewer. Idempotent: if v is no
// longer in the set, it is a no-op (both viewer goroutines may call it).
// Must be called with m.mu held.
func (m *SessionMux) dropViewerLocked(v *viewerConn) {
	if _, ok := m.viewers[v]; !ok {
		return
	}
	delete(m.viewers, v)
	v.cancel()
	_ = v.stream.CloseBoth()
	m.notifyObservers()
}

// ObserverCounts reports the attached observers split by kind: viewers (input
// discarded) and cowriters (input forwarded to the runner). The CONTROL attach
// is not an observer and is not counted here — ask IsAttached for that.
//
// Both are read under one lock so a caller can never see a total that no single
// moment produced.
func (m *SessionMux) ObserverCounts() (viewers, cowriters int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for v := range m.viewers {
		if v.cowriter {
			cowriters++
		} else {
			viewers++
		}
	}
	return viewers, cowriters
}

// ViewerCount reports attached VIEWERS only (cowriters excluded). Delegates so
// the two never disagree.
func (m *SessionMux) ViewerCount() int {
	v, _ := m.ObserverCounts()
	return v
}

// tuiPump forwards control-client input frames to the runner, frame-atomically
// (under runnerWriteMu, so they never interleave with a cowriter's frames). The
// control client is the session's sole size authority: its TerminalWindowSize
// frames are forwarded AND recorded as m.lastWinSize for replay to
// viewers/cowriters. Detaches (without closing the runner) on tui EOF/error.
func (m *SessionMux) tuiPump(ctx context.Context, tui trsf.BidirectionalStream) {
	const maxRead = 32 * 1024
	var acc []byte
	for {
		if ctx.Err() != nil {
			return
		}
		data, eof, err := tui.ReadDirect(maxRead)
		if len(data) > 0 {
			var ok bool
			acc, ok = m.forwardControlFrames(append(acc, data...))
			if !ok {
				// Runner write failed: session unrecoverable (peer runner gone
				// or wire error). Stop the whole mux; onStop fires and the
				// controller moves the task to a terminal state. We do NOT fire
				// onDetach (that's for "client left, runner alive").
				m.Stop()
				return
			}
		}
		if eof || err != nil {
			m.detachOnly(tui)
			return
		}
	}
}

// forwardControlFrames forwards each COMPLETE frame from acc to the runner under
// runnerWriteMu, recording any TerminalWindowSize frame in m.lastWinSize (the
// control client owns the size). Returns the unconsumed tail and false on runner
// write failure.
func (m *SessionMux) forwardControlFrames(acc []byte) ([]byte, bool) {
	for len(acc) >= frame.FrameHeaderSize {
		total := frame.FrameHeaderSize + int(frameHeaderAt(acc).Len)
		if len(acc) < total {
			break // incomplete frame; carry to next read
		}
		fb := acc[:total]
		if frameIsWinSize(fb) {
			if err := m.applyWinSizeFrame(fb); err != nil {
				return nil, false
			}
			acc = acc[total:]
			continue
		}
		if err := m.writeFrameToRunner(m.clientInput(fb)); err != nil {
			return nil, false
		}
		m.stampInput(fb)
		acc = acc[total:]
	}
	return carryTail(acc), true
}

// observerInputPump reads an observer's incoming direction and decides each
// frame on TWO INDEPENDENT axes — whether this observer may type (cowriter) and
// whether its resizes are honoured (allowResize). One pump for both kinds: a
// viewer is simply an observer with neither, and reading is unconditional
// either way, because leaving the bidi recv side undrained backpressures and
// wedges the streams layer (project_trsf_accept_queue_wedge).
//
// Drops the observer on EOF/error; Stops the mux on runner write failure.
func (m *SessionMux) observerInputPump(ctx context.Context, v *viewerConn) {
	const maxRead = 32 * 1024
	var acc []byte
	for {
		data, eof, err := v.stream.ReadDirectContext(ctx, maxRead)
		if len(data) > 0 {
			var ok bool
			acc, ok = m.forwardObserverFrames(v, append(acc, data...))
			if !ok {
				m.Stop()
				return
			}
		}
		if eof || err != nil {
			m.dropViewer(v)
			return
		}
	}
}

// forwardObserverFrames applies the two axes per COMPLETE frame. Anything not
// permitted is read and discarded, exactly as the whole stream used to be for a
// viewer. Returns the unconsumed tail and false on runner write failure.
func (m *SessionMux) forwardObserverFrames(v *viewerConn, acc []byte) ([]byte, bool) {
	for len(acc) >= frame.FrameHeaderSize {
		total := frame.FrameHeaderSize + int(frameHeaderAt(acc).Len)
		if len(acc) < total {
			break
		}
		fb := acc[:total]
		switch {
		case frameIsWinSize(fb):
			// Goes through the SAME helper as the control client's resize, so
			// an observer resize cannot drift from it: the size has to be
			// remembered for the replay preamble and fanned out to the other
			// observers, not merely handed to the runner.
			if v.allowResize {
				if err := m.applyObserverWinSize(fb); err != nil {
					return nil, false
				}
			}
		case v.cowriter:
			if err := m.writeFrameToRunner(m.clientInput(fb)); err != nil {
				return nil, false
			}
			m.stampInput(fb)
		}
		acc = acc[total:]
	}
	return carryTail(acc), true
}

// applyObserverWinSize honours an observer's resize only while the CONTROL seat
// is EMPTY. The size belongs to the control attach — that is what "control"
// means and it has always been true; exec_resize does not take it away, it lets
// an observer stand in when nobody holds it.
//
// The alternative, last-writer-wins, was rejected after use: an observer resize
// would redraw a human's terminal at a size they did not choose, and their next
// SIGWINCH would silently undo it. Flapping neither party asked for. And the
// case exec_resize exists for is precisely the empty seat — someone who only
// wants to LOOK uses the grid view or the WebUI preview, which are view and
// cowrite attaches that need no size of their own.
//
// The check-then-apply is not atomic with a concurrent control attach; that
// race is benign, because a control client sends its own size as it attaches
// and therefore wins by arriving second.
func (m *SessionMux) applyObserverWinSize(fb []byte) error {
	m.mu.Lock()
	occupied := m.tui != nil
	m.mu.Unlock()
	if occupied {
		return nil // silently ignored: control owns the size
	}
	return m.applyWinSizeFrame(fb)
}

// applyWinSizeFrame records a new PTY size, replays it to the other observers,
// and hands it to the runner. The control client reaches this unconditionally;
// an observer only through applyObserverWinSize.
func (m *SessionMux) applyWinSizeFrame(fb []byte) error {
	cp := append([]byte(nil), fb...)
	m.mu.Lock()
	m.lastWinSize = cp
	m.fanoutToViewersLocked(cp)
	m.mu.Unlock()
	// The grid resizes here rather than at either caller, because this is where
	// the two entry points meet: a control client's frame and — while the
	// control seat is empty — an exec_resize observer's. A resize landing
	// between two feeds is what a real terminal does.
	if cols, rows, ok := winSizeOf(fb); ok && cols > 0 && rows > 0 {
		m.screenMu.Lock()
		m.screen.Resize(cols, rows)
		m.screenMu.Unlock()
	}
	m.recMu.Lock()
	m.recordOutputLocked(cp)
	m.recMu.Unlock()
	return m.writeFrameToRunner(fb)
}

// screenRepaint returns the bytes that reconstruct the session's current screen
// on an observer, whatever state that observer is in.
//
// Nil for a session with no terminal: even a blank grid repaints as a
// clear-screen program, which is exactly what must not reach an NDJSON reader.
func (m *SessionMux) screenRepaint() []byte {
	if !m.terminal {
		return nil
	}
	m.screenMu.Lock()
	defer m.screenMu.Unlock()
	return m.screen.Repaint()
}

// screenSize reports the grid's current dimensions.
func (m *SessionMux) screenSize() (cols, rows int) {
	m.screenMu.Lock()
	defer m.screenMu.Unlock()
	return m.screen.Size()
}

// onlcr is a terminal's output translation: every LF becomes CRLF. p itself
// when it holds no LF.
func onlcr(p []byte) []byte {
	n := bytes.Count(p, []byte{'\n'})
	if n == 0 {
		return p
	}
	out := make([]byte, 0, len(p)+n)
	for _, b := range p {
		if b == '\n' {
			out = append(out, '\r')
		}
		out = append(out, b)
	}
	return out
}

// clientFrames is what a client is sent for frame-aligned bytes b: b itself,
// except that a pipe session's Stdout and Stderr payloads go through onlcr,
// as a PTY's would have (SessionMux.pipe). A malformed tail passes as it is.
func (m *SessionMux) clientFrames(b []byte) []byte {
	if !m.pipe {
		return b
	}
	out := make([]byte, 0, len(b))
	off := 0
	for off+frame.FrameHeaderSize <= len(b) {
		end := off + frame.FrameHeaderSize + int(frameHeaderAt(b[off:]).Len)
		if end > len(b) {
			break
		}
		switch typ := frame.FrameType(b[off]); typ {
		case frame.FrameType_Stdout, frame.FrameType_Stderr:
			out = append(out, encodeFrame(typ, onlcr(b[off+frame.FrameHeaderSize:end]))...)
		default:
			out = append(out, b[off:end]...)
		}
		off = end
	}
	return append(out, b[off:]...)
}

// clientInput is the frame the runner is sent for a client's frame fb: fb
// itself, except that a pipe session's Stdin has each CR turned into LF, as a
// PTY's ICRNL would have — every client is a terminal, whose Enter is a CR,
// and a CR ends no line on a pipe (SessionMux.pipe). Length-preserving.
func (m *SessionMux) clientInput(fb []byte) []byte {
	if !m.pipe || len(fb) < frame.FrameHeaderSize || frame.FrameType(fb[0]) != frame.FrameType_Stdin ||
		bytes.IndexByte(fb[frame.FrameHeaderSize:], '\r') < 0 {
		return fb
	}
	out := append([]byte(nil), fb...)
	for i := frame.FrameHeaderSize; i < len(out); i++ {
		if out[i] == '\r' {
			out[i] = '\n'
		}
	}
	return out
}

// writeFrameToRunner writes one complete frame to the runner under
// runnerWriteMu, keeping multi-writer forwards frame-atomic.
func (m *SessionMux) writeFrameToRunner(fb []byte) error {
	m.runnerWriteMu.Lock()
	defer m.runnerWriteMu.Unlock()
	return m.runner.AppendData(false, fb)
}

// EndReason is why the runner ended the session, from the End frame it sends
// ahead of closing; ok is false when none arrived. Read after the mux stopped,
// it is final: the frame precedes the close on the same stream.
func (m *SessionMux) EndReason() (string, bool) {
	if r := m.endReason.Load(); r != nil {
		return *r, true
	}
	return "", false
}

// endReasonOf decodes fb as an End control frame, reporting false for
// anything else.
func endReasonOf(fb []byte) (string, bool) {
	if len(fb) < frame.FrameHeaderSize || frame.FrameType(fb[0]) != frame.FrameType_Control {
		return "", false
	}
	f := &frame.Frame{}
	if err := f.Read(bytes.NewReader(fb)); err != nil {
		return "", false
	}
	ctrl := f.Control()
	if ctrl == nil || ctrl.Type != frame.ControlType_End {
		return "", false
	}
	e := ctrl.End()
	if e == nil {
		return "", false
	}
	return string(e.Reason), true
}

// winSizeOf decodes fb as a TerminalWindowSize control frame, reporting false
// for anything else. Both callers need the same decode — one to route the
// frame, one to resize the grid — so it happens once.
func winSizeOf(fb []byte) (cols, rows int, ok bool) {
	if len(fb) < frame.FrameHeaderSize || frame.FrameType(fb[0]) != frame.FrameType_Control {
		return 0, 0, false
	}
	f := &frame.Frame{}
	if err := f.Read(bytes.NewReader(fb)); err != nil {
		return 0, 0, false
	}
	ctrl := f.Control()
	if ctrl == nil || ctrl.Type != frame.ControlType_TerminalWindowSize {
		return 0, 0, false
	}
	ws := ctrl.TerminalWindowSize()
	if ws == nil {
		return 0, 0, false
	}
	return int(ws.Columns), int(ws.Rows), true
}

// winSizeFrame encodes a TerminalWindowSize control frame, header included —
// the bytes a client's CommandExecutionStream.SetTerminalWindowSize writes. The
// server builds one itself only for a detached open, which has no client to
// send it.
func winSizeFrame(rows, cols uint16) []byte {
	ctrl := frame.Control{Type: frame.ControlType_TerminalWindowSize}
	ctrl.SetTerminalWindowSize(frame.TerminalWindowSize{Rows: rows, Columns: cols})
	enc := ctrl.MustAppend(nil)
	hdr := frame.FrameHeader{Type: frame.FrameType_Control, Len: uint32(len(enc))}
	return append(hdr.MustAppend(nil), enc...)
}

// frameIsWinSize reports whether fb is a complete TerminalWindowSize control frame.
func frameIsWinSize(fb []byte) bool {
	_, _, ok := winSizeOf(fb)
	return ok
}

// carryTail copies a partial-frame remainder off the read buffer so a later
// append cannot alias it.
func carryTail(acc []byte) []byte {
	if len(acc) == 0 {
		return nil
	}
	return append([]byte(nil), acc...)
}

func (m *SessionMux) detachOnly(tui trsf.BidirectionalStream) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tui != tui {
		return
	}
	m.detachLocked(tui)
}

// detachLocked must be called with m.mu held.
func (m *SessionMux) detachLocked(tui trsf.BidirectionalStream) {
	if m.tui != tui {
		return
	}
	m.tui = nil
	if m.tuiCancel != nil {
		m.tuiCancel()
		m.tuiCancel = nil
	}
	_ = tui.CloseBoth()
	if m.onDetach != nil {
		go m.onDetach(m.taskID)
	}
}

// IsAttached reports whether a tui stream is currently attached.
func (m *SessionMux) IsAttached() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tui != nil
}

// replaySnapshot returns the ring bytes to replay to a (re)attaching client,
// with every reply-soliciting sequence removed on the way out.
//
// The stripping is here rather than at either call site because BOTH of them
// want it and neither is the natural owner: a replay re-asks every question
// the session ever asked, of a terminal that answers all of them, at a moment
// when the asker is usually gone — so the answers arrive as INPUT to whatever
// reads the pty now. The live fan-out in runnerPump is deliberately NOT
// filtered; see stripReplyQueries for why that asymmetry is the whole point.
func (m *SessionMux) replaySnapshot() []byte {
	return stripReplyQueriesFrames(m.replayRing())
}

// replayRing chooses WHICH ring bytes replaySnapshot should hand out.
// On the primary screen it starts from the last alt-screen exit (mainMark),
// skipping a finished full-screen episode whose verbatim replay — absolute-
// cursor frame fragments with no enclosing alt-screen — corrupts the display.
// While a full-screen app is still live (in the alt screen) it replays the
// whole ring, since the app repaints over any partial frame on the next tick.
func (m *SessionMux) replayRing() []byte {
	if m.modes.OnAltScreen() {
		return m.ring.Snapshot()
	}
	if !m.altAtOldestSurviving() {
		// The ring begins on the primary screen, so any finished episode inside
		// it enters and leaves the alternate buffer on its own: its frames paint
		// THAT buffer and touch neither the primary screen nor the scrollback.
		// Trimming here would throw away the history from before the episode for
		// no benefit.
		return m.ring.Snapshot()
	}
	// The ring begins INSIDE an episode, so its opening frames are
	// absolute-cursor fragments with no ESC[?1049h ahead of them. Replayed as
	// they are, they paint the primary screen and scroll into the scrollback,
	// where the repaint that fixes the screen cannot reach them.
	return m.ring.SnapshotFrom(int(m.mainMark.Load()))
}

// altTransition is one alternate-screen switch and where it sits in the ring.
type altTransition struct {
	index   int
	entered bool
}

// altAtOldestSurviving reports whether the session was on the alternate screen
// at the ring's oldest surviving frame, pruning transitions that have fallen
// out of the window as it goes.
func (m *SessionMux) altAtOldestSurviving() bool {
	oldest := m.ring.OldestIndex()
	m.altMu.Lock()
	defer m.altMu.Unlock()
	for len(m.altTransitions) > 0 && m.altTransitions[0].index < oldest {
		m.altBeforeOldest = m.altTransitions[0].entered
		m.altTransitions = m.altTransitions[1:]
	}
	return m.altBeforeOldest
}

// RingAppendCount returns how many frames the ring has ever been given, which
// lets a test wait for a specific frame to have landed rather than for a byte
// count that eviction makes unstable.
func (m *SessionMux) RingAppendCount() int { return m.ring.AppendCount() }

// RingBufferLen returns the number of bytes currently stored in the ring buffer.
func (m *SessionMux) RingBufferLen() int { return m.ring.Len() }

// LastOutputUnixNano returns the unix-nano timestamp of the most recent
// Stdout/Stderr frame from the runner, or 0 if none has arrived yet.
func (m *SessionMux) LastOutputUnixNano() int64 { return m.lastOutput.Load() }

// MuxStartUnixNano is when this mux was created (server clock).
func (m *SessionMux) MuxStartUnixNano() int64 { return m.muxStart }

// LastInputUnixNano is when a client's Stdin frame was last forwarded to the
// runner; 0 = never.
func (m *SessionMux) LastInputUnixNano() int64 { return m.lastInput.Load() }

// ProgramStamps reports when the root 7501 record last changed and when it
// last changed to working; 0 = never.
func (m *SessionMux) ProgramStamps() (at, workingAt int64) {
	return m.programAt.Load(), m.programWorkingAt.Load()
}

// programSnapshot is the root 7501 state with its two stamps, read under the
// one screenMu hold stampProgramChange writes them under, so a watcher never
// pairs an old state with a new change's stamps (final review I1).
func (m *SessionMux) programSnapshot() (st protocol.ProgramState, kind protocol.ProgramKind, at, workingAt int64) {
	if !m.terminal {
		return protocol.ProgramState_None, protocol.ProgramKind_None, 0, 0
	}
	m.screenMu.Lock()
	defer m.screenMu.Unlock()
	ps := m.screen.ProgramStatus()
	return programStateOf(ps.State), programKindOf(ps.Kind), m.programAt.Load(), m.programWorkingAt.Load()
}

// stampInput records a forwarded client Stdin frame. Every other frame type a
// forwarder passes (Control: signals) is not input.
func (m *SessionMux) stampInput(fb []byte) {
	if len(fb) >= frame.FrameHeaderSize && frame.FrameType(fb[0]) == frame.FrameType_Stdin {
		m.lastInput.Store(time.Now().UnixNano())
	}
}

// stampProgramChange records a change of the root 7501 record's state or
// kind. Called under screenMu with the status before and after one write.
func (m *SessionMux) stampProgramChange(before, after vtgrid.ProgramStatus) {
	if before.State == after.State && before.Kind == after.Kind {
		return
	}
	now := time.Now().UnixNano()
	m.programAt.Store(now)
	if after.State == "working" {
		m.programWorkingAt.Store(now)
	}
}

// maxWireTitleBytes bounds the title a task row and a task event carry.
const maxWireTitleBytes = 256

// HasTerminal reports whether this mux models a terminal at all; the
// event-stream kind does not, and so has no title to report.
func (m *SessionMux) HasTerminal() bool { return m.terminal }

// Title is the session's current window title, sanitized and cut for the wire
// (vtgrid.SanitizeTitle). "" for a mux without a terminal, and for one whose
// program has not titled itself.
func (m *SessionMux) Title() string {
	if !m.terminal {
		return ""
	}
	m.screenMu.Lock()
	t := m.screen.Title()
	m.screenMu.Unlock()
	return vtgrid.SanitizeTitle(t, maxWireTitleBytes)
}

// Program is the root OSC 7501 record the session's program last reported,
// mapped to the wire enums; msg is sanitized and cut like the title. None for
// a mux without a terminal and for a program that never reported.
func (m *SessionMux) Program() (protocol.ProgramState, protocol.ProgramKind, string) {
	if !m.terminal {
		return protocol.ProgramState_None, protocol.ProgramKind_None, ""
	}
	m.screenMu.Lock()
	ps := m.screen.ProgramStatus()
	m.screenMu.Unlock()
	return programStateOf(ps.State), programKindOf(ps.Kind), vtgrid.SanitizeTitle(ps.Msg, maxWireTitleBytes)
}

func programStateOf(s string) protocol.ProgramState {
	switch s {
	case "idle":
		return protocol.ProgramState_Idle
	case "working":
		return protocol.ProgramState_Working
	case "done":
		return protocol.ProgramState_Done
	case "blocked":
		return protocol.ProgramState_Blocked
	case "error":
		return protocol.ProgramState_Error
	}
	return protocol.ProgramState_None
}

func programKindOf(k string) protocol.ProgramKind {
	switch k {
	case "permission":
		return protocol.ProgramKind_Permission
	case "question":
		return protocol.ProgramKind_Question
	case "auth":
		return protocol.ProgramKind_Auth
	}
	return protocol.ProgramKind_None
}

// lastWinSizeBytes is the most recent TerminalWindowSize frame as wire bytes,
// or nil. Re-adoption writes it into a freshly created runner stream, which
// both hands the runner the PTY size it needs and makes the stream exist for
// the peer at all — a stream nothing has crossed is not findable, and the
// runner's side of a rebind is a lookup that waits.
func (m *SessionMux) lastWinSizeBytes() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.lastWinSize) == 0 {
		return nil
	}
	return append([]byte(nil), m.lastWinSize...)
}

// idleWatchTick is the poll interval of an armed idle watcher. Worst-case
// fire latency is threshold+idleWatchTick — irrelevant at human/agent
// timescales, and polling an atomic avoids any per-frame timer churn.
const idleWatchTick = 500 * time.Millisecond

// ArmIdleWatcher registers fn to be called EXACTLY ONCE, from its own
// goroutine, when spec's signal is satisfied — or with Stopped=true when the
// session stops first. The quiet leg keeps await-idle's original semantics:
//   - already idle at arm time => fires immediately;
//   - no output ever yet (lastOutput==0) => waits for the first output frame,
//     then for the idle edge (arming during process boot means the caller
//     wants the boot turn's end, not an instant fire);
//   - one-shot: the watcher is gone after firing either way.
//
// The lifecycle and program legs are evaluateIdle's (idle_signal.go).
//
// A closed stop ends the watcher without calling fn; a nil stop never fires.
func (m *SessionMux) ArmIdleWatcher(spec IdleWatchSpec, stop <-chan struct{}, fn func(IdleFire)) {
	go func() {
		t := time.NewTicker(m.idleTick)
		defer t.Stop()
		stopped := func() {
			f := m.idleReadings(spec)
			f.Stopped = true
			fn(f)
		}
		for {
			if m.ctx.Err() != nil {
				stopped()
				return
			}
			if f, ok := m.evaluateIdle(spec, time.Now().UnixNano()); ok {
				fn(f)
				return
			}
			select {
			case <-m.ctx.Done():
				stopped()
				return
			case <-stop:
				// Killed or its requester went away. Whoever closed stop owns
				// what is sent; this goroutine only leaves.
				return
			case <-t.C:
			}
		}
	}()
}

// Stop shuts down the mux: cancels the context, closes both the tui (if any)
// and the runner stream, and fires onStop. Idempotent.
func (m *SessionMux) Stop() {
	m.stopOnce.Do(func() {
		m.cancel()
		m.mu.Lock()
		tui := m.tui
		m.tui = nil
		if m.tuiCancel != nil {
			m.tuiCancel()
			m.tuiCancel = nil
		}
		// Cleared directly rather than through dropViewerLocked, so no
		// OnObservers fires here: the session is ending, and the task status
		// event that follows carries the counts (zero — the mux is gone). An
		// extra observers event would be a second wake for one outcome.
		vs := make([]*viewerConn, 0, len(m.viewers))
		for v := range m.viewers {
			vs = append(vs, v)
		}
		m.viewers = make(map[*viewerConn]struct{})
		m.mu.Unlock()
		if tui != nil {
			_ = tui.CloseBoth()
		}
		for _, v := range vs {
			v.cancel()
			_ = v.stream.CloseBoth()
		}
		_ = m.runner.CloseBoth()
		// The record stays open for a server that re-adopts the run; the run's
		// end closes it (RecordStore.FinishRun).
		m.detachRecording()
		if m.onStop != nil {
			m.onStop(m.taskID, m)
		}
		close(m.stopped)
	})
}

// Wait returns a channel that is closed when Stop completes.
func (m *SessionMux) Wait() <-chan struct{} { return m.stopped }

// carryRunFacts applies a re-adopted background run's facts from the previous
// server (heldRunFacts).
func (m *SessionMux) carryRunFacts(f heldRunFacts) {
	m.carriedProgramWorkingAt.Store(f.ProgramWorkingAt)
	m.carriedSawOutput.Store(f.SawOutput)
	m.carriedLastInput.Store(f.LastInput)
	m.carriedProgramAt.Store(f.ProgramAt)
	m.loadedProgramAt.Store(m.programAt.Load())
}

// runFacts is what this mux would carry across a deliberate stop for a run
// that started at runStart.
func (m *SessionMux) runFacts(runStart int64) heldRunFacts {
	return heldRunFacts{
		ProgramWorkingAt: m.runProgramWorkingAt(),
		ProgramAt:        m.runProgramAt(m.programAt.Load()),
		LastInput:        m.runLastInput(),
		SawOutput:        m.sawOutputSince(runStart),
	}
}

// runProgramAt is when the current program state was reported: the carried
// time while the state is still the one restored from a capture (whose load
// re-stamped programAt), else at.
func (m *SessionMux) runProgramAt(at int64) int64 {
	if c := m.carriedProgramAt.Load(); c != 0 && at == m.loadedProgramAt.Load() {
		return c
	}
	return at
}

// runLastInput is the last client input of the run: on this mux, or carried.
func (m *SessionMux) runLastInput() int64 {
	return max(m.lastInput.Load(), m.carriedLastInput.Load())
}

// runProgramWorkingAt is the last program `working` of the run: on this mux,
// or carried from before a restart.
func (m *SessionMux) runProgramWorkingAt() int64 {
	return max(m.programWorkingAt.Load(), m.carriedProgramWorkingAt.Load())
}

// sawOutputSince reports output in a run that started at runStart: on this
// mux, or carried from before a restart.
func (m *SessionMux) sawOutputSince(runStart int64) bool {
	return m.carriedSawOutput.Load() || m.lastOutput.Load() > runStart
}
