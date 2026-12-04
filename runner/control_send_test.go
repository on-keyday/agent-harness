package runner

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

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
