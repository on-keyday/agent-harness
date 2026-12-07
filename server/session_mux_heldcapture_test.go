package server

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/vtgrid"
	"github.com/on-keyday/objtrsf/exec/frame"
)

// A capture round-trips: what one mux hands over is what the next one comes back
// holding. Both halves are asserted, because a session is its screen AND the
// geometry that screen was painted at.
//
// The reason this is a test and not a comment: the first version of re-adoption
// injected the captured repaint into the RING, and the ring is not what an
// attach paints from last. attachObserver ends every replay with a repaint built
// from the screen MODEL, the model never saw the injected frame (recordFrame
// feeds it only for Stdout/Stderr), so a blank repaint went out after the
// restored content and erased it. Measured live: 829 replayed bytes, 460 of them
// the screen and 369 the blank repaint that wiped it, and a re-adopted session
// showing nothing but its window title. Asserting through screenRepaint is
// asserting on the thing that actually reaches a client.
func TestHeldCaptureRoundTripsScreenAndSize(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	before := newFakeStream(t)
	old := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, before, NewRingBuffer(1<<20), SessionHooks{})
	if err := old.applyWinSizeFrame(makeWinSizeFrame(30, 100)); err != nil {
		t.Fatalf("resize: %v", err)
	}
	before.QueueRead(makeWireFrame(1, []byte("\x1b[2J\x1b[1;1Hheld-content-here")))
	waitFor(t, func() bool { return strings.Contains(string(old.screenRepaint()), "held-content-here") })

	capture := old.heldCapture()
	if len(capture) == 0 {
		t.Fatal("heldCapture produced nothing")
	}

	// The next server: a fresh mux on a fresh stream, seeded from the capture
	// alone. Nothing else carries session state across a restart.
	after := newFakeStream(t)
	fresh := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, after, NewRingBuffer(1<<20), SessionHooks{})
	gotSize, gotScreen, err := fresh.loadHeldCapture(capture)
	if err != nil {
		t.Fatalf("loadHeldCapture: %v", err)
	}
	if !gotSize || !gotScreen {
		t.Fatalf("capture reported size=%v screen=%v, want both", gotSize, gotScreen)
	}

	if got := string(fresh.screenRepaint()); !strings.Contains(got, "held-content-here") {
		t.Errorf("the restored screen is blank; repaint = %q", got)
	}
	if cols, rows := fresh.screenSize(); cols != 100 || rows != 30 {
		t.Errorf("restored grid is %dx%d, want 100x30 — a repaint lands on the wrong geometry", cols, rows)
	}
	// Without this an attach replays no size at all and the client renders at
	// its own fallback, which is the "reported no terminal size" a re-adopted
	// session used to answer with.
	if len(fresh.lastWinSizeBytes()) == 0 {
		t.Error("the mux has no size to replay to an attaching client")
	}
	// Applying the size frame is ALSO what makes the runner stream findable for
	// the peer: the runner's side of a rebind is a lookup that waits, and a
	// trsf stream nothing has crossed does not exist yet. Over UDP that was the
	// difference between a rebind and a permanent "stream lookup failed".
	if w := after.WaitWritten(t, 1); !bytes.Contains(w, makeWinSizeFrame(30, 100)) {
		t.Errorf("the size frame never reached the runner stream; written = %q", w)
	}
}

// An input mode the program set once survives the restart. Bracketed paste is
// the case that motivated it: codex, agy, opencode and pi set ESC[?2004h only at
// startup, so a re-adopted session whose tracker starts empty never tells an
// attaching terminal to bracket pastes again.
func TestHeldCaptureCarriesInputModes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	before := newFakeStream(t)
	old := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, before, NewRingBuffer(1<<20), SessionHooks{})
	before.QueueRead(makeWireFrame(1, []byte("\x1b[?2004h\x1b[?1000hprompt> ")))
	waitFor(t, func() bool { return strings.Contains(string(old.screenRepaint()), "prompt>") })

	fresh := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, newFakeStream(t), NewRingBuffer(1<<20), SessionHooks{})
	if _, _, err := fresh.loadHeldCapture(old.heldCapture()); err != nil {
		t.Fatalf("loadHeldCapture: %v", err)
	}

	pre := string(fresh.modes.Preamble())
	for _, want := range []string{"\x1b[?2004h", "\x1b[?1000h"} {
		if !strings.Contains(pre, want) {
			t.Errorf("the re-adopted preamble %q lacks %q", pre, want)
		}
	}
	// The screen must still be the one painted: the modes ride in the same Synth
	// frame, after the repaint, and must not disturb it.
	if got := string(fresh.screenRepaint()); !strings.Contains(got, "prompt>") {
		t.Errorf("the restored screen lost its content; repaint = %q", got)
	}
}

// The program's OSC 7501 status survives the restart. claude reports only on a
// change, so a re-adopted session used to list no program status until its
// next turn — while the title, which the repaint carries, came back at once.
func TestHeldCaptureCarriesProgramStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	before := newFakeStream(t)
	old := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, before, NewRingBuffer(1<<20), SessionHooks{})
	before.QueueRead(makeWireFrame(1, []byte("\x1b]7501;state=blocked:kind=permission:msg=cT8\x1b\\prompt> ")))
	waitFor(t, func() bool { st, _, _ := old.Program(); return st == protocol.ProgramState_Blocked })

	fresh := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, newFakeStream(t), NewRingBuffer(1<<20), SessionHooks{})
	if _, _, err := fresh.loadHeldCapture(old.heldCapture()); err != nil {
		t.Fatalf("loadHeldCapture: %v", err)
	}
	st, kind, msg := fresh.Program()
	if st != protocol.ProgramState_Blocked || kind != protocol.ProgramKind_Permission || msg != "q?" {
		t.Errorf("re-adopted program status = %v/%v/%q, want blocked/permission/\"q?\"", st, kind, msg)
	}
	// The status rides the same Synth frame as the screen and must not disturb it.
	if w := fresh.screenRepaint(); !strings.Contains(string(w), "prompt>") {
		t.Errorf("the restored screen lost its content; repaint = %q", w)
	}
}

// The capture is not history and must not be replayed as though the runner had
// sent it. A client that asks for the PTY-only view (`snapshot --raw
// --without-synth`) is asking what the process produced, and bytes a previous
// server's grid emitted are not that.
func TestHeldCaptureDoesNotEnterTheRing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(1<<20), SessionHooks{})
	capture := append(makeWinSizeFrame(24, 80), makeWireFrame(4, []byte("\x1b[1;1Hrestored"))...)
	if _, _, err := mux.loadHeldCapture(capture); err != nil {
		t.Fatalf("loadHeldCapture: %v", err)
	}

	if mux.RingBufferLen() != 0 {
		t.Errorf("the ring holds %d bytes of a capture this server never received",
			mux.RingBufferLen())
	}
	// And it is on the screen, so this is about WHERE it went, not whether it
	// arrived.
	if got := string(mux.screenRepaint()); !strings.Contains(got, "restored") {
		t.Errorf("capture reached neither the ring nor the screen; repaint = %q", got)
	}
	// A restored screen is not the agent writing: the busy/idle badge reads this
	// timestamp, and drainHeldSessions waits on its quiescence before the NEXT
	// hold captures anything.
	if lo := mux.LastOutputUnixNano(); lo != 0 {
		t.Errorf("the capture stamped output activity (%d); no agent wrote anything", lo)
	}
}

// renderReplay feeds a replay burst through a VT emulator the way a client
// does, and returns what would be ON the screen.
//
// RENDERED, not searched. A byte-level assertion is the trap this bug sat in:
// the broken version delivered the restored content and then appended a repaint
// built from an empty model, so the marker was present in the bytes and absent
// from the screen. Only an emulator can tell those apart, and the emulator is
// what the operator is looking at.
func renderReplay(t *testing.T, replay []byte, cols, rows int) string {
	t.Helper()
	term := vtgrid.New(cols, rows)
	for off := 0; off+frame.FrameHeaderSize <= len(replay); {
		n := int(frameHeaderAt(replay[off:]).Len)
		end := off + frame.FrameHeaderSize + n
		if end > len(replay) {
			break
		}
		switch frame.FrameType(replay[off]) {
		case frame.FrameType_Stdout, frame.FrameType_Stderr, frame.FrameType_Synth:
			_, _ = term.Write(replay[off+frame.FrameHeaderSize : end])
		}
		off = end
	}
	return string(term.Repaint())
}

// An attaching client SEES the restored screen. This is the level the reported
// symptom lived at — a re-adopted session that came back black — so the guard
// is at that level too.
func TestAttachAfterCaptureShowsTheRestoredScreen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(1<<20), SessionHooks{})
	capture := append(makeWinSizeFrame(24, 80), makeWireFrame(4, []byte("\x1b[1;1Hvisible-after-attach"))...)
	if _, _, err := mux.loadHeldCapture(capture); err != nil {
		t.Fatalf("loadHeldCapture: %v", err)
	}

	// A control attach and an observer attach assemble their replays
	// separately, and the closing repaint is in BOTH — so a regression in
	// either one is a black screen for whoever uses that path (`r` in the TUI;
	// `session snapshot` and every grid pane).
	tui := newFakeStream(t)
	if _, err := mux.Attach(ctx, tui, protocol.AttachReplay_Ring, 0); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	viewer := newFakeStream(t)
	if _, err := mux.AttachViewer(ctx, viewer, protocol.AttachReplay_Ring, 0, false); err != nil {
		t.Fatalf("AttachViewer: %v", err)
	}

	for _, tc := range []struct {
		name   string
		stream *fakeBidiStream
	}{{"control attach", tui}, {"viewer attach", viewer}} {
		deadline := time.Now().Add(time.Second)
		for {
			if strings.Contains(renderReplay(t, tc.stream.Written(), 80, 24), "visible-after-attach") {
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("%s: the restored screen is not on the client's screen; replay rendered as %q",
					tc.name, renderReplay(t, tc.stream.Written(), 80, 24))
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

// The cursor survives held restarts in a row, not only the first. A capture is
// the repaint followed by the tracked modes, and the tracker of a mux that
// LOADED a capture has seen the repaint's own housekeeping — its ESC[?6l among
// it. Restoring DECOM homes the cursor, so from the second restart on the
// cursor sat at the top-left and claude, which draws relative to it, painted
// its prompt at the top of the screen (operator, 2026-10-31).
func TestHeldCaptureKeepsTheCursorAcrossRestarts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	src := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, src, NewRingBuffer(1<<20), SessionHooks{})
	if err := mux.applyWinSizeFrame(makeWinSizeFrame(30, 100)); err != nil {
		t.Fatalf("resize: %v", err)
	}
	src.QueueRead(makeWireFrame(1, []byte("\x1b[2J\x1b[1;1Htop\x1b[25;5Hprompt> ")))
	waitFor(t, func() bool { return strings.Contains(string(mux.screenRepaint()), "prompt>") })
	cursor := func(m *SessionMux) (int, int) {
		m.screenMu.Lock()
		defer m.screenMu.Unlock()
		x, y, _ := m.screen.Cursor()
		return x, y
	}
	wantX, wantY := cursor(mux)
	for restart := 1; restart <= 3; restart++ {
		next := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, newFakeStream(t), NewRingBuffer(1<<20), SessionHooks{})
		if _, _, err := next.loadHeldCapture(mux.heldCapture()); err != nil {
			t.Fatalf("restart %d: loadHeldCapture: %v", restart, err)
		}
		if x, y := cursor(next); x != wantX || y != wantY {
			t.Fatalf("restart %d: cursor at (%d,%d), want (%d,%d)", restart, x, y, wantX, wantY)
		}
		mux = next
	}
}
