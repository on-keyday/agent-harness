package server

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/exec/frame"
)

// feedChunked queues data to the mux as chunk-sized stdout frames and waits
// until the ring holds all of them.
func feedChunked(t *testing.T, mux *SessionMux, runner *fakeBidiStream, data []byte, chunk int) {
	t.Helper()
	want := mux.RingBufferLen()
	for len(data) > 0 {
		n := min(chunk, len(data))
		f := makeWireFrame(1, data[:n])
		want += len(f)
		runner.QueueRead(f)
		data = data[n:]
	}
	waitFor(t, func() bool { return mux.RingBufferLen() == want })
}

// replayOf waits for an attach's replay to finish — its last frame is the
// synthesised screen on a terminal session — and returns it decoded.
func replayOf(t *testing.T, s *fakeBidiStream, terminal bool, minLen int) []decodedFrame {
	t.Helper()
	var frames []decodedFrame
	waitFor(t, func() bool {
		b := s.Written()
		if len(b) < minLen {
			return false
		}
		frames = decodeFrames(t, b)
		if !terminal {
			return true
		}
		return len(frames) > 0 && frames[len(frames)-1].Type == frame.FrameType_Synth
	})
	return frames
}

func joined(frames []decodedFrame) string {
	var sb strings.Builder
	for _, f := range frames {
		sb.Write(f.Data)
	}
	return sb.String()
}

func numberedLines(n int) []byte {
	var b bytes.Buffer
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %05d %s\r\n", i, strings.Repeat("x", 60))
	}
	return b.Bytes()
}

// attachPath is one of the three ways a client attaches, so each test can run
// against all of them.
type attachPath struct {
	name     string
	attach   func(ctx context.Context, m *SessionMux, s *fakeBidiStream, r protocol.AttachReplay, limit uint32) (uint64, error)
	observer bool
}

var attachPaths = []attachPath{
	{"control", func(ctx context.Context, m *SessionMux, s *fakeBidiStream, r protocol.AttachReplay, limit uint32) (uint64, error) {
		return m.Attach(ctx, s, r, limit)
	}, false},
	{"viewer", func(ctx context.Context, m *SessionMux, s *fakeBidiStream, r protocol.AttachReplay, limit uint32) (uint64, error) {
		return m.AttachViewer(ctx, s, r, limit, false)
	}, true},
	{"cowriter", func(ctx context.Context, m *SessionMux, s *fakeBidiStream, r protocol.AttachReplay, limit uint32) (uint64, error) {
		return m.AttachCoWriter(ctx, s, r, limit, false)
	}, true},
}

// The repaint turns autowrap back on at its end (it has to switch it off to
// address cells absolutely). The mode preamble used to go BEFORE the repaint,
// so a client attaching to an app that had turned autowrap off ended up with it
// on. Whatever the app set must be the last word.
func TestAttachReplayRestoresAutowrapAfterRepaint(t *testing.T) {
	for _, p := range attachPaths {
		t.Run(p.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			runner := newFakeStream(t)
			mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(1<<20), SessionHooks{})
			feedChunked(t, mux, runner, append([]byte("\x1b[?7l"), numberedLines(40)...), 4096)

			s := newFakeStream(t)
			if _, err := p.attach(ctx, mux, s, protocol.AttachReplay_Ring, 0); err != nil {
				t.Fatal(err)
			}
			all := joined(replayOf(t, s, true, 1))
			i := strings.LastIndex(all, "\x1b[?7")
			if i < 0 || !strings.HasPrefix(all[i:], "\x1b[?7l") {
				t.Fatalf("the replay's last autowrap word is %q, want ESC[?7l", all[i:min(i+5, len(all))])
			}
		})
	}
}

// screen: the current screen and the tracked modes, and nothing of the history.
func TestScreenReplaySendsNoHistory(t *testing.T) {
	for _, p := range attachPaths {
		t.Run(p.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			runner := newFakeStream(t)
			mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(1<<20), SessionHooks{})
			feedChunked(t, mux, runner, numberedLines(3000), 4096) // ~220 KiB

			s := newFakeStream(t)
			history, err := p.attach(ctx, mux, s, protocol.AttachReplay_Screen, 0)
			if err != nil {
				t.Fatal(err)
			}
			if history != 0 {
				t.Errorf("history = %d, want 0", history)
			}
			frames := replayOf(t, s, true, 1)
			for i, f := range frames {
				if f.Type == frame.FrameType_Stdout {
					t.Errorf("frame %d is ring history (%d bytes)", i, len(f.Data))
				}
			}
			all := joined(frames)
			if !strings.Contains(all, "line 03000") {
				t.Errorf("the screen is missing its last line")
			}
			if strings.Contains(all, "line 00001") {
				t.Errorf("history leaked into a screen-only replay")
			}
			if len(all) > 32<<10 {
				t.Errorf("screen-only replay is %d bytes", len(all))
			}
		})
	}
}

// A control attach used to replay the whole ring whatever it asked for.
func TestControlAttachHonoursReplayLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(1<<20), SessionHooks{})
	feedChunked(t, mux, runner, numberedLines(3000), 4096)

	s := newFakeStream(t)
	history, err := mux.Attach(ctx, s, protocol.AttachReplay_Ring, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	if history == 0 || history > 64<<10+4096+64 {
		t.Fatalf("history = %d, want (0, 64 KiB + one frame]", history)
	}
	var stdout int
	for _, f := range replayOf(t, s, true, 1) {
		if f.Type == frame.FrameType_Stdout {
			stdout += len(f.Data)
		}
	}
	if stdout == 0 || stdout > 64<<10+4096 {
		t.Fatalf("replayed %d bytes of history, want a 64 KiB tail", stdout)
	}
}

// A full-screen app is live: the screen-only replay must leave the client on
// the alternate screen with the cursor where the app left it.
func TestScreenReplayOnAltScreenEndsOnAltWithCursor(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(1<<20), SessionHooks{})
	feedChunked(t, mux, runner, []byte("\x1b[?1049h\x1b[2J\x1b[1;1Hpainted\x1b[5;10H"), 4096)

	s := newFakeStream(t)
	if _, err := mux.Attach(ctx, s, protocol.AttachReplay_Screen, 0); err != nil {
		t.Fatal(err)
	}
	all := joined(replayOf(t, s, true, 1))
	if !strings.Contains(all, "\x1b[?1049h") || !strings.Contains(all, "painted") {
		t.Fatalf("not on the alternate screen with its content: %q", all)
	}
	if !strings.HasSuffix(all, "\x1b[5;10H") {
		t.Fatalf("replay does not end with the cursor at 5;10: tail %q", all[max(0, len(all)-24):])
	}
}

// An event-stream session has no screen: a screen-only request is served as the
// ring capped at the request's limit, so a chat does not open empty — and, as
// for every attach of that kind, carries nothing synthesised.
func TestScreenReplayOnStreamSessionFallsBackToCappedRing(t *testing.T) {
	for _, p := range attachPaths {
		t.Run(p.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			runner := newFakeStream(t)
			mux := NewSessionMux(ctx, "task", protocol.TaskKind_Stream, runner, NewRingBuffer(1<<20), SessionHooks{})
			var b bytes.Buffer
			for i := 0; b.Len() < 300<<10; i++ {
				fmt.Fprintf(&b, `{"v":1,"kind":"event","event":{"kind":"text","text":"%05d %s"}}`+"\n", i, strings.Repeat("y", 40))
			}
			feedChunked(t, mux, runner, b.Bytes(), 4096)

			s := newFakeStream(t)
			history, err := p.attach(ctx, mux, s, protocol.AttachReplay_Screen, 128<<10)
			if err != nil {
				t.Fatal(err)
			}
			if history == 0 || history > 128<<10+4096+64 {
				t.Fatalf("history = %d, want (0, 128 KiB + one frame]", history)
			}
			for i, f := range replayOf(t, s, false, int(history)) {
				if f.Type == frame.FrameType_Synth {
					t.Errorf("frame %d is synthesised on a stream session", i)
				}
			}
		})
	}
}

// The held capture and an attach end the same way, from the same function.
func TestHeldCaptureUsesScreenTail(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(1<<20), SessionHooks{})
	feedChunked(t, mux, runner, []byte("\x1b[?2004h\x1b[?7lhello\x1b[3;4H"), 4096)
	tail := mux.screenTail()
	if len(tail) == 0 {
		t.Fatal("no screen tail for a terminal session")
	}
	if hc := mux.heldCapture(); !bytes.HasSuffix(hc, tail) {
		t.Fatalf("heldCapture does not end with screenTail:\n hc   %q\n tail %q", hc, tail)
	}
}

// A recording segment after the first begins the way an attach ends: the
// screen, then the modes the repaint cleared, then the cursor. It used to end
// with the bare repaint, so a segment of an app with autowrap off played back
// with it on.
func TestSegmentHeadRestoresAutowrapAfterRepaint(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(1<<20), SessionHooks{})
	feedChunked(t, mux, runner, []byte("\x1b[?7lhello\x1b[3;4H"), 4096)
	var all strings.Builder
	for _, e := range mux.segmentHead(1) {
		all.Write(e.Payload)
	}
	s := all.String()
	i := strings.LastIndex(s, "\x1b[?7")
	if i < 0 || !strings.HasPrefix(s[i:], "\x1b[?7l") {
		t.Fatalf("segment head's last autowrap word is %q, want ESC[?7l", s[i:min(i+5, len(s))])
	}
	if !strings.HasSuffix(s, "\x1b[3;4H") {
		t.Fatalf("segment head does not end with the cursor: %q", s[max(0, len(s)-16):])
	}
}

// vtgrid models no charsets and its repaint resets none, so a screen painted
// while the client is in an app's DEC graphics set would come out in
// line-drawing glyphs. The tail selects ASCII before the repaint; Modes() puts
// the app's charsets back after it.
func TestScreenTailPaintsInASCIIThenRestoresCharsets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(1<<20), SessionHooks{})
	feedChunked(t, mux, runner, []byte("hello\x1b(0\x1b)0\x0e"), 4096)
	tail := string(mux.screenTailPayload())
	paint := strings.Index(tail, "hello")
	ascii := strings.Index(tail, "\x1b(B\x1b)B\x0f")
	if ascii < 0 || ascii > paint {
		t.Fatalf("no ASCII selection before the repaint: %q", tail[:min(len(tail), 80)])
	}
	if i := strings.LastIndex(tail, "\x1b("); i < paint || !strings.HasPrefix(tail[i:], "\x1b(0") {
		t.Fatalf("the app's G0 is not restored after the repaint")
	}
}
