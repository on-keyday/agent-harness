package runner

import (
	"bytes"
	"context"
	"runtime"
	"sync"
	"testing"

	"github.com/on-keyday/objtrsf/exec/frame"
)

// lockedFar takes each Write whole, as a trsf stream takes each AppendData
// call whole: concurrent callers never interleave inside one call.
type lockedFar struct {
	trsfStub
	mu  sync.Mutex
	buf bytes.Buffer
}

func (f *lockedFar) Read([]byte) (int, error) { select {} }

func (f *lockedFar) Write(p []byte) (int, error) {
	f.mu.Lock()
	f.buf.Write(p)
	f.mu.Unlock()
	runtime.Gosched() // let the other writer in between two calls
	return len(p), nil
}

// agentexec writes a non-PTY child's stdout and stderr from two goroutines,
// each frame as ONE AppendData(hdr, payload) call. The server reads the stream
// back frame by frame (readOneFrame), so a header separated from its payload
// by the other writer's frame makes it read payload bytes as a header and
// allocate whatever length they spell — gigabytes, for "...named-a\n".
func TestRelayKeepsEachAppendDataCallWhole(t *testing.T) {
	for _, tc := range []struct {
		name   string
		append func(r *sessionRelay, hdr, payload []byte) error
	}{
		{"AppendData", func(r *sessionRelay, hdr, payload []byte) error {
			return r.AppendData(false, hdr, payload)
		}},
		{"AppendDataContext", func(r *sessionRelay, hdr, payload []byte) error {
			return r.AppendDataContext(context.Background(), false, hdr, payload)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			far := &lockedFar{}
			r := newSessionRelay(far, func() bool { return false })
			const perWriter = 500
			payloads := map[frame.FrameType][]byte{
				frame.FrameType_Stdout: []byte("stdout: prompt=-p echo on named-a\n"),
				frame.FrameType_Stderr: []byte("stderr line\n"),
			}
			var wg sync.WaitGroup
			for typ, payload := range payloads {
				hdr := frame.FrameHeader{Type: typ, Len: uint32(len(payload))}
				wg.Add(1)
				go func() {
					defer wg.Done()
					for range perWriter {
						if err := tc.append(r, hdr.MustAppend(nil), payload); err != nil {
							t.Errorf("append: %v", err)
							return
						}
					}
				}()
			}
			wg.Wait()

			data := far.buf.Bytes()
			for n := 0; len(data) > 0; n++ {
				h := frameHeaderAtForTest(t, data)
				want, ok := payloads[h.Type]
				if !ok || int(h.Len) != len(want) {
					t.Fatalf("frame %d: header type=%v len=%d is not a frame either writer sent — a header was split from its payload", n, h.Type, h.Len)
				}
				data = data[frame.FrameHeaderSize+int(h.Len):]
			}
		})
	}
}

func frameHeaderAtForTest(t *testing.T, b []byte) frame.FrameHeader {
	t.Helper()
	var h frame.FrameHeader
	if len(b) < frame.FrameHeaderSize {
		t.Fatalf("%d trailing bytes, shorter than a header", len(b))
	}
	if err := h.DecodeExact(b[:frame.FrameHeaderSize]); err != nil {
		t.Fatalf("decode header: %v", err)
	}
	return h
}
