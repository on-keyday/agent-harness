package runner

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// memSendStream records what a streamed body wrote.
type memSendStream struct {
	id     trsf.StreamID
	buf    bytes.Buffer
	eof    bool
	closed bool
}

func (m *memSendStream) ID() trsf.StreamID           { return m.id }
func (m *memSendStream) Write(p []byte) (int, error) { return m.buf.Write(p) }
func (m *memSendStream) Close() error                { m.closed = true; return nil }
func (m *memSendStream) HasSendData() bool           { return false }
func (m *memSendStream) Completed() bool             { return m.eof }
func (m *memSendStream) AppendData(eof bool, d ...[]byte) error {
	return m.AppendDataContext(context.Background(), eof, d...)
}
func (m *memSendStream) WriteContext(_ context.Context, p []byte) (int, error) { return m.buf.Write(p) }
func (m *memSendStream) AppendDataContext(_ context.Context, eof bool, d ...[]byte) error {
	for _, b := range d {
		m.buf.Write(b)
	}
	if eof {
		m.eof = true
	}
	return nil
}

// fakeSink is a controlSink that records sends and the streams it made.
type fakeSink struct {
	sent    [][]byte
	streams []*memSendStream
}

func (f *fakeSink) sink(transport string, budget int) controlSink {
	return controlSink{
		Send: func(b []byte) error { f.sent = append(f.sent, append([]byte(nil), b...)); return nil },
		CreateSendStream: func() trsf.SendStream {
			st := &memSendStream{id: trsf.StreamID(len(f.streams)*4 + 2)}
			f.streams = append(f.streams, st)
			return st
		},
		Transport: transport,
		Budget:    func() int { return budget },
	}
}

// streamedWith is the message a test's streamed() builds: 8 bytes of stream id.
func streamedWith(id uint64) ([]byte, error) {
	return binary.BigEndian.AppendUint64(nil, id), nil
}

func TestSendInlineOrStreamedFits(t *testing.T) {
	var f fakeSink
	inline := bytes.Repeat([]byte{1}, 50)
	got, err := sendInlineOrStreamed(context.Background(), f.sink("udp", 100), inline, []byte("body"), streamedWith, true)
	if err != nil || got {
		t.Fatalf("streamed=%v err=%v, want inline", got, err)
	}
	if len(f.streams) != 0 || len(f.sent) != 1 || !bytes.Equal(f.sent[0], inline) {
		t.Fatalf("streams=%d sent=%d: want the inline bytes alone", len(f.streams), len(f.sent))
	}
}

// ws rides TCP: an over-budget message still goes inline.
func TestSendInlineOrStreamedOverWs(t *testing.T) {
	var f fakeSink
	inline := bytes.Repeat([]byte{1}, 300)
	got, err := sendInlineOrStreamed(context.Background(), f.sink("ws", 100), inline, []byte("body"), streamedWith, true)
	if err != nil || got {
		t.Fatalf("streamed=%v err=%v, want inline", got, err)
	}
	if len(f.streams) != 0 || len(f.sent) != 1 || !bytes.Equal(f.sent[0], inline) {
		t.Fatalf("streams=%d sent=%d: want the inline bytes alone", len(f.streams), len(f.sent))
	}
}

func TestSendInlineOrStreamedStreams(t *testing.T) {
	var f fakeSink
	inline := bytes.Repeat([]byte{1}, 300)
	body := []byte("the lists")
	got, err := sendInlineOrStreamed(context.Background(), f.sink("udp", 100), inline, body, streamedWith, true)
	if err != nil || !got {
		t.Fatalf("streamed=%v err=%v, want streamed", got, err)
	}
	if len(f.streams) != 1 {
		t.Fatalf("%d streams, want 1", len(f.streams))
	}
	st := f.streams[0]
	if !bytes.Equal(st.buf.Bytes(), body) || !st.eof {
		t.Fatalf("stream holds %q eof=%v, want the body, finished", st.buf.Bytes(), st.eof)
	}
	if len(f.sent) != 1 || binary.BigEndian.Uint64(f.sent[0]) != uint64(st.id) {
		t.Fatalf("sent %x, want the message naming stream %d", f.sent, st.id)
	}
}

// §5.2 step 4: a server that cannot read a body gets nothing, and the caller
// gets the size error.
func TestSendInlineOrStreamedPeerCannotRead(t *testing.T) {
	var f fakeSink
	inline := bytes.Repeat([]byte{1}, 300)
	got, err := sendInlineOrStreamed(context.Background(), f.sink("udp", 100), inline, []byte("body"), streamedWith, false)
	if err == nil || got {
		t.Fatalf("streamed=%v err=%v, want the size error", got, err)
	}
	if len(f.sent) != 0 || len(f.streams) != 0 {
		t.Fatalf("sent=%d streams=%d, want nothing", len(f.sent), len(f.streams))
	}
}

// holdOf80 is a session whose registry holds 80 live children, on a
// connection whose control sink is f's (udp, 1170 B).
func holdOf80(t *testing.T, f *fakeSink, reads bool) (*Session, *bytes.Buffer) {
	t.Helper()
	reg := NewTaskRegistry()
	for i := 0; i < 80; i++ {
		k := false
		reg.put(fmt.Sprintf("%032x", i+1), heldEntry(&k))
	}
	ms := &mockSender{}
	reg.setSender(ms)
	reg.setControlSink(ms, f.sink("udp", 1170))
	if reads {
		reg.setServerReadsStreamed(ms)
	}
	var logs bytes.Buffer
	s := &Session{reg: reg, Sender: ms, Now: time.Now, Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	t.Cleanup(func() { reg.disarm() })
	return s, &logs
}

// B9: an ack of 80 tasks (16 B each) does not fit 1170 B; toward a server
// that reads streamed bodies it goes as hold_tasks_ack_streamed.
func TestHoldAckStreamedWhenServerReads(t *testing.T) {
	var f fakeSink
	s, _ := holdOf80(t, &f, true)
	var hold protocol.HoldID
	hold.Id[0] = 7
	s.handleHoldTasks(&protocol.HoldTasksRequest{HoldId: hold, HoldMs: 60000})
	if len(f.sent) != 1 || len(f.streams) != 1 {
		t.Fatalf("sent=%d streams=%d, want one message and one stream", len(f.sent), len(f.streams))
	}
	var m protocol.RunnerMessage
	if err := m.DecodeExact(f.sent[0][1:]); err != nil || m.Kind != protocol.RunnerMessageType_HoldTasksAckStreamed {
		t.Fatalf("kind %v err %v, want hold_tasks_ack_streamed", m.Kind, err)
	}
	a := m.HoldTasksAckStreamed()
	if a.HoldId != hold || a.TasksStreamId != uint64(f.streams[0].id) {
		t.Fatalf("ack %+v", a)
	}
	var l protocol.TaskIDList
	if err := l.DecodeExact(f.streams[0].buf.Bytes()); err != nil || len(l.Tasks) != 80 {
		t.Fatalf("body: %d ids, err %v; want 80", len(l.Tasks), err)
	}
}

// §5.2 step 4: toward a server that cannot read the body, nothing is sent
// (the datagram would have been dropped on the path) and the log says so.
func TestHoldAckNotSentWhenServerCannotRead(t *testing.T) {
	var f fakeSink
	s, logs := holdOf80(t, &f, false)
	s.handleHoldTasks(&protocol.HoldTasksRequest{HoldMs: 60000})
	if len(f.sent) != 0 || len(f.streams) != 0 {
		t.Fatalf("sent=%d streams=%d, want nothing", len(f.sent), len(f.streams))
	}
	if !strings.Contains(logs.String(), "hold: ack send failed") {
		t.Fatalf("no log line for the unsent ack:\n%s", logs.String())
	}
}

// B4: a RunnerConfig of 40 roots of 50 B does not fit; its roots go on a
// stream toward a server that reads them.
func TestRunnerConfigStreamedWhenServerReads(t *testing.T) {
	var f fakeSink
	reg := NewTaskRegistry()
	ms := &mockSender{}
	reg.setSender(ms)
	reg.setControlSink(ms, f.sink("udp", 1170))
	reg.markHelloSeen(ms)
	reg.setServerReadsStreamed(ms)
	paths := make([]string, 40)
	for i := range paths {
		paths[i] = fmt.Sprintf("/%s%02d", strings.Repeat("r", 47), i)
	}
	if err := reg.SendRunnerConfig(RunnerConfigOf(rootsAt(paths...), "")); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || len(f.streams) != 1 {
		t.Fatalf("sent=%d streams=%d", len(f.sent), len(f.streams))
	}
	var m protocol.RunnerMessage
	if err := m.DecodeExact(f.sent[0][1:]); err != nil || m.Kind != protocol.RunnerMessageType_RunnerConfig {
		t.Fatalf("kind %v err %v", m.Kind, err)
	}
	rc := m.RunnerConfig()
	if !rc.RootsStreamed() || len(rc.AllowedRoots) != 0 || rc.RootsStreamId() == nil || *rc.RootsStreamId() != uint64(f.streams[0].id) {
		t.Fatalf("streamed=%v inline=%d", rc.RootsStreamed(), len(rc.AllowedRoots))
	}
	var b protocol.RootsBody
	if err := b.DecodeExact(f.streams[0].buf.Bytes()); err != nil || len(b.AllowedRoots) != 40 || len(b.RootModes) != 40 {
		t.Fatalf("body: %d roots, err %v", len(b.AllowedRoots), err)
	}
}

// Review Focus 5: the bit is recorded before helloSeen closes, so the first
// RunnerConfig (sent on helloSeen) already knows the server reads bodies.
func TestReadsStreamedRecordedBeforeHelloSeen(t *testing.T) {
	reg := NewTaskRegistry()
	ps := &peerSender{}
	reg.setSender(ps)
	h := &RunHandle{cfg: Config{Tasks: reg}, sender: ps, helloSeen: make(chan struct{})}
	seen := make(chan bool, 1)
	go func() {
		<-h.helloSeen
		seen <- reg.serverReadsStreamed()
	}()
	var r protocol.RunnerHelloResponse
	r.SetReadsStreamedBodies(true)
	req := &protocol.RunnerRequest{Kind: protocol.RunnerRequestType_RunnerHelloResponse}
	req.SetRunnerHelloResponse(r)
	payload, err := req.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	h.bufferOrDispatch(appwire.AppKind_RunnerControl, payload)
	select {
	case ok := <-seen:
		if !ok {
			t.Fatal("helloSeen closed before the server's reads_streamed_bodies was recorded")
		}
	case <-time.After(time.Second):
		t.Fatal("helloSeen never closed")
	}
}
