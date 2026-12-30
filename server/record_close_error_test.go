package server

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// A disk error while a record is closed, finished or opened must not leave the
// record unusable until the server restarts.

// blockFile makes writing path fail for any user, root included: a directory
// with something in it stands where the file's rename has to land.
func blockFile(t *testing.T, path string) (unblock func()) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
}

// captureLogs sends the default logger to a buffer until the test ends.
func captureLogs(t *testing.T) (text func() string) {
	t.Helper()
	buf := &syncLogBuf{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buf.String
}

func TestFailedCloseReleasesTheRecord(t *testing.T) {
	for _, c := range []struct {
		name    string
		breakIt func(t *testing.T, s *RecordStore, w *RunWriter) (repair func())
		// want is what the record holds after the failure: an entry that never
		// reached the disk is lost.
		want string
	}{
		{"flush", func(t *testing.T, s *RecordStore, w *RunWriter) func() {
			_ = w.f.Close()
			return func() {}
		}, "flushed"},
		{"gzip", func(t *testing.T, s *RecordStore, w *RunWriter) func() {
			return blockFile(t, filepath.Join(s.runDir(recTask, 1).String(), segName(0, true)))
		}, "flushed,buffered"},
		{"meta", func(t *testing.T, s *RecordStore, w *RunWriter) func() {
			return blockFile(t, filepath.Join(s.runDir(recTask, 1).String(), "meta.json"))
		}, "flushed,buffered"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newRecStore(t, 64<<20, 1<<30)
			w, err := s.OpenRun(recTask, 1, time.Unix(0, 1))
			if err != nil {
				t.Fatal(err)
			}
			_ = w.Append(recEntry(1, "flushed"))
			_ = w.Flush()
			_ = w.Append(recEntry(2, "buffered"))
			repair := c.breakIt(t, s, w)

			if err := w.Close(time.Unix(0, 3)); err == nil {
				t.Fatal("Close reported no error; the test did not make it fail")
			}
			if err := w.Close(time.Unix(0, 9)); err != nil {
				t.Fatalf("a second Close: %v, want nothing left to do", err)
			}
			infos := s.List(recTask)
			if len(infos) != 1 || infos[0].Recording() || infos[0].EndedNs != 3 {
				t.Fatalf("list %+v, want one record, not recording, ended at 3", infos)
			}
			if got := strings.Join(payloads(readAll(t, s, recTask, 1)), ","); got != c.want {
				t.Fatalf("read %q, want %q", got, c.want)
			}

			repair()
			w2, err := s.OpenRun(recTask, 1, time.Unix(0, 4))
			if err != nil {
				t.Fatalf("the record cannot be continued: %v", err)
			}
			_ = w2.Append(recEntry(5, "after"))
			if err := w2.Close(time.Unix(0, 6)); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(payloads(readAll(t, s, recTask, 1)), ","); got != c.want+",after" {
				t.Fatalf("read %q, want %q", got, c.want+",after")
			}
		})
	}
}

// The segment that Close could not gzip fails again when the run ends; the
// end is stamped all the same, or the record would never expire.
func TestRecordExpiresThoughItsSegmentCannotBeClosed(t *testing.T) {
	s := newRecStore(t, 64<<20, 1<<30)
	now := time.Now()
	w, _ := s.OpenRun(recTask, 1, now.Add(-time.Hour))
	_ = w.Append(recEntry(1, "x"))
	blockFile(t, filepath.Join(s.runDir(recTask, 1).String(), segName(0, true)))
	if err := w.Close(now.Add(-time.Minute)); err == nil {
		t.Fatal("Close reported no error; the test did not make it fail")
	}
	if err := s.FinishRun(recTask, 1, now.Add(-2*time.Second), protocol.EndReason_ProcessExit); err == nil {
		t.Fatal("FinishRun hid that the segment is still open")
	}
	if infos := s.List(recTask); len(infos) != 1 || infos[0].EndReason != protocol.EndReason_ProcessExit {
		t.Fatalf("list %+v, want the run's end stamped", infos)
	}
	if err := s.SetRetention(gate.TestPermit[gate.RecordRetention]("", 0), recTask, 1, false, time.Second, now); err != nil {
		t.Fatal(err)
	}
	if infos := s.List(recTask); len(infos) != 0 {
		t.Fatalf("list %+v, want the record expired", infos)
	}
}

// OpenRun returning an error returns no writer to close, so it must not leave
// one registered.
func TestFailedOpenRunLeavesNoWriter(t *testing.T) {
	s := newRecStore(t, 64<<20, 1<<30)
	w, _ := s.OpenRun(recTask, 1, time.Unix(0, 1))
	_ = w.Append(recEntry(1, "kept"))
	if err := w.Close(time.Unix(0, 2)); err != nil {
		t.Fatal(err)
	}
	unblock := blockFile(t, filepath.Join(s.runDir(recTask, 1).String(), "meta.json"))
	if _, err := s.OpenRun(recTask, 1, time.Unix(0, 2)); err == nil {
		t.Fatal("OpenRun succeeded; the test did not make it fail")
	}
	if infos := s.List(recTask); len(infos) != 1 || infos[0].Recording() || infos[0].EndedNs != 2 {
		t.Fatalf("list %+v, want one record, not recording, still ended at 2", infos)
	}
	unblock()
	w, err := s.OpenRun(recTask, 1, time.Unix(0, 3))
	if err != nil {
		t.Fatalf("the record cannot be continued: %v", err)
	}
	_ = w.Detach()
}

// A run whose first OpenRun failed has no record, so the retry is its first
// one again (switchRecording seeds it from the ring only then).
func TestFailedFirstOpenRunLeavesNoRecord(t *testing.T) {
	s := newRecStore(t, 64<<20, 1<<30)
	unblock := blockFile(t, filepath.Join(s.runDir(recTask, 1).String(), "meta.json"))
	if _, err := s.OpenRun(recTask, 1, time.Unix(0, 1)); err == nil {
		t.Fatal("OpenRun succeeded; the test did not make it fail")
	}
	if infos := s.List(recTask); len(infos) != 0 {
		t.Fatalf("list %+v, want no record", infos)
	}
	unblock()
	w, err := s.OpenRun(recTask, 1, time.Unix(0, 2))
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Detach()
}

// An empty segment that Close could not remove is continued, rather than
// standing in the way of the next one.
func TestRecordContinuesAfterAnEmptySegmentCannotBeRemoved(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a read-only directory does not stop a removal here")
	}
	s := newRecStore(t, 64<<20, 1<<30)
	w, _ := s.OpenRun(recTask, 1, time.Unix(0, 1))
	w.mu.Lock()
	err := w.openSegmentLocked()
	w.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	dir := s.runDir(recTask, 1).String()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	cerr := w.Close(time.Unix(0, 2))
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if cerr == nil {
		t.Fatal("Close reported no error; the test did not make it fail")
	}
	w2, err := s.OpenRun(recTask, 1, time.Unix(0, 3))
	if err != nil {
		t.Fatal(err)
	}
	if err := w2.Append(recEntry(4, "after")); err != nil {
		t.Fatalf("the next recording cannot write: %v", err)
	}
	if err := w2.Close(time.Unix(0, 5)); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(payloads(readAll(t, s, recTask, 1)), ","); got != "after" {
		t.Fatalf("read %q, want after", got)
	}
}

// failSink fails every write, each time with a different error.
type failSink struct{ *memSink }

func (failSink) Append(protocol.RecordEntry) error   { return errors.New("append-failed") }
func (failSink) Rotate([]protocol.RecordEntry) error { return errors.New("rotate-failed") }
func (failSink) Flush() error                        { return errors.New("flush-failed") }
func (failSink) Close(time.Time) error               { return errors.New("close-failed") }
func (failSink) Detach() error                       { return errors.New("detach-failed") }

// endFailSink fails only at the end.
type endFailSink struct{ *memSink }

func (endFailSink) Close(time.Time) error { return errors.New("close-failed") }
func (endFailSink) Detach() error         { return errors.New("detach-failed") }

func TestRecorderLogsItsFirstErrorOnce(t *testing.T) {
	for _, c := range []struct {
		name  string
		sink  ptyRecordSink
		close bool
		want  string // the one error logged; "" for none
	}{
		{"write", failSink{newMemSink(1 << 20)}, true, "append-failed"},
		{"close", endFailSink{newMemSink(1 << 20)}, true, "close-failed"},
		{"detach", endFailSink{newMemSink(1 << 20)}, false, "detach-failed"},
		{"no error", newMemSink(1 << 20), true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			logs := captureLogs(t)
			r := newSessionRecorder(c.sink, recTask)
			r.add(recEntry(1, "a"))
			r.rotate(nil)
			r.add(recEntry(2, "b"))
			r.finish(c.close)
			got := logs()
			for _, e := range []string{"append-failed", "rotate-failed", "flush-failed", "close-failed", "detach-failed"} {
				want := 0
				if e == c.want {
					want = 1
				}
				if n := strings.Count(got, e); n != want {
					t.Errorf("%s logged %d times, want %d:\n%s", e, n, want, got)
				}
			}
			if c.want != "" && !strings.Contains(got, recTask) {
				t.Errorf("the log does not name the task:\n%s", got)
			}
		})
	}
}

// The whole path of a switch-off on a failing disk: the error is logged and
// the run can be recorded again.
func TestSwitchOffWithAFailingDisk(t *testing.T) {
	logs := captureLogs(t)
	s := newRecStore(t, 64<<20, 1<<30)
	w, _ := s.OpenRun(recTask, 1, time.Unix(0, 1))
	_ = w.Append(recEntry(1, "x"))
	_ = w.f.Close()
	mux, _, _ := newStampMux(t)
	if err := mux.StartRecording(w, recordContinue); err != nil {
		t.Fatal(err)
	}
	mux.StopRecording()
	if got := logs(); !strings.Contains(got, "record: ") || !strings.Contains(got, os.ErrClosed.Error()) {
		t.Fatalf("the failed close is not in the log:\n%s", got)
	}
	w2, err := s.OpenRun(recTask, 1, time.Unix(0, 2))
	if err != nil {
		t.Fatalf("recording cannot be switched on again: %v", err)
	}
	if err := mux.StartRecording(w2, recordAgain); err != nil {
		t.Fatal(err)
	}
	mux.StopRecording()
}
