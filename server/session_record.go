package server

import (
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/exec/frame"
)

// ptyRecordSink is where a session's record goes: *RunWriter in the server, a
// memory sink in tests.
type ptyRecordSink interface {
	SegmentLimit() int64
	Append(protocol.RecordEntry) error
	Rotate(head []protocol.RecordEntry) error
	Flush() error
	Detach() error
	Close(now time.Time) error
}

// recordStart says how a record begins (pillar A spec, A-D22, A-D23).
type recordStart uint8

const (
	// recordFresh: the run's first record, from the PTY's first byte. No head.
	recordFresh recordStart = iota
	// recordFromRing: switched on with no record yet; the frames an attach
	// would replay come first, stamped with the start time. No head.
	recordFromRing
	// recordAgain: switched on with a record already; a new segment starting
	// with the screen as it is now.
	recordAgain
	// recordContinue: re-adoption; append where the previous server stopped.
	recordContinue
)

// recorderQueue bounds the frames waiting for the disk. A full queue blocks
// the runner pump: a record that drops or reorders frames cannot be played,
// and the bound keeps memory finite (plan Review Focus 5).
const recorderQueue = 1024

type recItem struct {
	entry  protocol.RecordEntry
	rotate bool
	head   []protocol.RecordEntry
}

// sessionRecorder moves a session's entries to its sink on one goroutine, so
// disk I/O never runs on the runner pump.
type sessionRecorder struct {
	sink     ptyRecordSink
	taskID   string // for the log
	ch       chan recItem
	done     chan struct{}
	segBytes int64 // bytes enqueued into the current segment (pump side)
	limit    int64
	close    bool // set before ch closes: Close rather than Detach
}

func newSessionRecorder(sink ptyRecordSink, taskID string) *sessionRecorder {
	r := &sessionRecorder{sink: sink, taskID: taskID, ch: make(chan recItem, recorderQueue), done: make(chan struct{}), limit: sink.SegmentLimit()}
	go r.run()
	return r
}

func (r *sessionRecorder) run() {
	defer close(r.done)
	// Only the first error is logged: on a failing disk every later entry
	// fails too, usually with the same error.
	logged := false
	check := func(op string, err error) {
		if err == nil || logged {
			return
		}
		logged = true
		slog.Warn("record: writing the session's record failed; later errors of this recording are not logged", "task", r.taskID, "op", op, "err", err)
	}
	for it := range r.ch {
		if it.rotate {
			check("rotate", r.sink.Rotate(it.head))
		} else {
			check("append", r.sink.Append(it.entry))
		}
		if len(r.ch) == 0 {
			check("flush", r.sink.Flush())
		}
	}
	if r.close {
		check("close", r.sink.Close(time.Now()))
	} else {
		check("detach", r.sink.Detach())
	}
}

// add queues one entry and reports whether the segment is now full.
func (r *sessionRecorder) add(e protocol.RecordEntry) bool {
	r.ch <- recItem{entry: e}
	r.segBytes += int64(len(e.Payload)) + recordEntryOverhead
	return r.segBytes >= r.limit
}

func (r *sessionRecorder) rotate(head []protocol.RecordEntry) {
	r.ch <- recItem{rotate: true, head: head}
	r.segBytes = 0
	for _, e := range head {
		r.segBytes += int64(len(e.Payload)) + recordEntryOverhead
	}
}

// finish stops the recorder after everything queued has reached the sink.
func (r *sessionRecorder) finish(closeRecord bool) {
	r.close = closeRecord
	close(r.ch)
	<-r.done
}

// recordEntryOverhead is a RecordEntry's fixed part: ts_ns, frame_type,
// payload_len.
const recordEntryOverhead = 8 + 1 + 4

// frameEntry turns one wire frame (header + payload) into a record entry.
func frameEntry(ts int64, fb []byte) (protocol.RecordEntry, bool) {
	if len(fb) < frame.FrameHeaderSize {
		return protocol.RecordEntry{}, false
	}
	h := frameHeaderAt(fb)
	end := frame.FrameHeaderSize + int(h.Len)
	if end > len(fb) {
		return protocol.RecordEntry{}, false
	}
	e := protocol.RecordEntry{TsNs: uint64(ts), FrameType: uint8(h.Type)}
	e.SetPayload(append([]byte(nil), fb[frame.FrameHeaderSize:end]...))
	return e, true
}

func synthEntry(ts int64, payload []byte) protocol.RecordEntry {
	e := protocol.RecordEntry{TsNs: uint64(ts), FrameType: uint8(frame.FrameType_Synth)}
	e.SetPayload(payload)
	return e
}

// recState is the mux's recording state. recMu serialises recordFrame's
// whole body against StartRecording, so a ring seed and the live frames
// after it neither overlap nor leave a gap.
type recState struct {
	recMu    sync.Mutex
	recorder *sessionRecorder
	// recStopped: the mux has stopped; a switch-on racing that must not start
	// a recorder nothing would ever finish (review I2).
	recStopped bool
	// recLive mirrors recorder for readers that must not wait on recMu:
	// List and every task event ask Recording(), and the pump holds recMu
	// while a stalled disk keeps the queue full (final review).
	recLive atomic.Pointer[sessionRecorder]
}

// errMuxStopped answers a StartRecording on a mux that has stopped.
var errMuxStopped = errors.New("session has ended")

// StartRecording begins recording the session into sink. A second call while
// recording is a no-op.
func (m *SessionMux) StartRecording(sink ptyRecordSink, how recordStart) error {
	m.recMu.Lock()
	defer m.recMu.Unlock()
	if m.recStopped {
		return errMuxStopped
	}
	if m.recorder != nil {
		return nil
	}
	r := newSessionRecorder(sink, m.taskID)
	now := time.Now().UnixNano()
	switch how {
	case recordFromRing:
		// What an attach puts in front of the same frames: the size and the
		// terminal modes, so the seed plays at the right geometry and on the
		// right screen (review I4). Empty at a session's start.
		for _, e := range m.sizeAndModes(now) {
			r.add(e)
		}
		data := m.replaySnapshot()
		for off := 0; off+frame.FrameHeaderSize <= len(data); {
			end := off + frame.FrameHeaderSize + int(frameHeaderAt(data[off:]).Len)
			if end > len(data) {
				break
			}
			if e, ok := frameEntry(now, data[off:end]); ok {
				r.add(e)
			}
			off = end
		}
	case recordAgain:
		r.rotate(m.segmentHead(now))
	}
	m.recorder = r
	m.recLive.Store(r)
	return nil
}

// StopRecording is a switch-off: the record's current segment closes and the
// record stays.
func (m *SessionMux) StopRecording() { m.endRecording(true) }

// detachRecording is the mux stopping: the writer is released with its
// segment open, for a re-adopting server to continue.
func (m *SessionMux) detachRecording() { m.endRecording(false) }

func (m *SessionMux) endRecording(closeRecord bool) {
	m.recMu.Lock()
	r := m.recorder
	m.recorder = nil
	m.recLive.Store(nil)
	if !closeRecord {
		m.recStopped = true // only the mux's Stop detaches
	}
	m.recMu.Unlock()
	if r != nil {
		r.finish(closeRecord)
	}
}

// Recording reports whether the session is being recorded.
func (m *SessionMux) Recording() bool {
	r := m.recLive.Load()
	if r == nil {
		return false
	}
	if w, ok := r.sink.(*RunWriter); ok && w.gone.Load() {
		return false
	}
	return true
}

// segmentHead is what a segment after a record's first begins with: the size,
// the terminal modes and the screen as it is now — the screen tail an attach
// ends its replay with (repaint, the modes it cleared, the cursor) — so the
// segment plays alone (A-D23).
func (m *SessionMux) segmentHead(ts int64) []protocol.RecordEntry {
	head := m.sizeAndModes(ts)
	if tail := m.screenTailPayload(); len(tail) > 0 {
		head = append(head, synthEntry(ts, tail))
	}
	return head
}

// sizeAndModes is the size frame (if any) and the mode preamble, as entries.
func (m *SessionMux) sizeAndModes(ts int64) []protocol.RecordEntry {
	var out []protocol.RecordEntry
	m.mu.Lock()
	size := append([]byte(nil), m.lastWinSize...)
	pre := m.modes.Preamble()
	m.mu.Unlock()
	if e, ok := frameEntry(ts, size); ok {
		out = append(out, e)
	}
	if len(pre) > 0 {
		out = append(out, synthEntry(ts, pre))
	}
	return out
}

// recordOutputLocked queues one frame the session showed, rotating when the
// segment is full. The caller holds recMu.
func (m *SessionMux) recordOutputLocked(fb []byte) {
	r := m.recorder
	if r == nil {
		return
	}
	now := time.Now().UnixNano()
	e, ok := frameEntry(now, fb)
	if !ok {
		return
	}
	if r.add(e) {
		r.rotate(m.segmentHead(now))
	}
}
