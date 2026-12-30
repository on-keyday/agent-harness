package server

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// fakeDisk is the disk under a WAL: while full, a write stores what room it has
// and fails, through every file opened on it.
type fakeDisk struct {
	full  bool
	room  func(line []byte) int // bytes of the next write that still fit
	opens int
}

type fakeDiskFile struct {
	io.WriteCloser
	d *fakeDisk
}

func (f fakeDiskFile) Write(b []byte) (int, error) {
	if !f.d.full {
		return f.WriteCloser.Write(b)
	}
	n, err := f.WriteCloser.Write(b[:f.d.room(b)])
	return n, errors.Join(err, syscall.ENOSPC)
}

func openWALOn(t *testing.T, d *fakeDisk, path string) *WAL {
	t.Helper()
	wal, err := OpenWAL(path)
	must(t, err)
	t.Cleanup(func() { _ = wal.Close() })
	open := wal.openFile
	wal.openFile = func() (io.WriteCloser, error) {
		d.opens++
		f, err := open()
		if err != nil {
			return nil, err
		}
		return fakeDiskFile{f, d}, nil
	}
	wal.f = fakeDiskFile{wal.f, d}
	return wal
}

// walIDs is the task id of every record, and fails the test when a line of the
// file does not read.
func walIDs(t *testing.T, path string) []string {
	t.Helper()
	events, report, err := ReadWAL(path)
	must(t, err)
	if !report.Empty() {
		t.Errorf("unreadable lines: %+v", report.Defects)
	}
	var ids []string
	for _, ev := range events {
		ids = append(ids, ev.TaskID)
	}
	return ids
}

func wantIDs(t *testing.T, path string, want ...string) {
	t.Helper()
	if got := walIDs(t, path); !slices.Equal(got, want) {
		t.Errorf("records %q, want %q", got, want)
	}
}

func TestWALRecordsAgainOnceTheDiskHasRoom(t *testing.T) {
	for name, c := range map[string]struct {
		room func([]byte) int
		want []string
	}{
		"nothing fits":             {func([]byte) int { return 0 }, []string{"a", "d", "e"}},
		"half a line fits":         {func(b []byte) int { return len(b) / 2 }, []string{"a", "d", "e"}},
		"all but the newline fits": {func(b []byte) int { return len(b) - 1 }, []string{"a", "b", "c", "d", "e"}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.log")
			d := &fakeDisk{room: c.room}
			wal := openWALOn(t, d, path)
			must(t, wal.Write(WALEvent{Type: "task_created", TaskID: "a"}))
			d.full = true
			for _, id := range []string{"b", "c"} {
				if err := wal.Write(WALEvent{Type: "task_created", TaskID: id}); !errors.Is(err, syscall.ENOSPC) {
					t.Fatalf("%s: %v, want ENOSPC", id, err)
				}
			}
			d.full = false
			opens := d.opens
			must(t, wal.Write(WALEvent{Type: "task_created", TaskID: "d"}))
			must(t, wal.Write(WALEvent{Type: "task_created", TaskID: "e"}))
			if d.opens != opens+1 {
				t.Errorf("opened %d times after the failure, want once", d.opens-opens)
			}
			wantIDs(t, path, c.want...)
		})
	}
}

// The task store goes on while nothing can be recorded, and what it records
// after that is there for the next server.
func TestTaskStoreOutlivesAFullDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	d := &fakeDisk{room: func(b []byte) int { return len(b) / 2 }}
	s := NewTaskStore()
	s.SetWAL(openWALOn(t, d, path))
	before := runningTask(t, s, testRunnerID("r"))
	d.full = true
	during := runningTask(t, s, testRunnerID("r"))
	if e, ok := s.Get(during); !ok || e.Status != protocol.TaskStatus_Running {
		t.Fatalf("a task created on a full disk: %+v, %v", e, ok)
	}
	d.full = false
	s.Finish(during, 0, nil) // its creation was refused: nothing to apply this to
	s.Finish(before, 0, nil)
	after := runningTask(t, s, testRunnerID("r"))
	s.Finish(after, 0, nil)

	next := replayInto(t, path)
	for _, id := range []string{before, after} {
		if e, ok := next.Get(id); !ok || e.Status != protocol.TaskStatus_Succeeded {
			t.Errorf("task %s replays as %v (%v), want succeeded", id, e.Status, ok)
		}
	}
	if _, ok := next.Get(during); ok {
		t.Error("the task whose creation the disk refused replays")
	}
}

func TestOpenWALRepairsTheLastLine(t *testing.T) {
	for name, c := range map[string]struct {
		tail string
		want []string
	}{
		"torn":                  {`{"type":"task_created","task_`, []string{"a", "c"}},
		"whole but its newline": {`{"type":"task_created","task_id":"b"}`, []string{"a", "b", "c"}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.log")
			must(t, os.WriteFile(path, []byte(`{"type":"task_created","task_id":"a"}`+"\n"+c.tail), 0o600))
			wal, err := OpenWAL(path)
			must(t, err)
			defer wal.Close()
			must(t, wal.Write(WALEvent{Type: "task_created", TaskID: "c"}))
			wantIDs(t, path, c.want...)
		})
	}
}

// restore --list remembers how far it read, a whole last line without its
// newline included: the repair must not move the file's end below that.
func TestRestoreIndexSurvivesARepairedLastLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	d := &fakeDisk{room: func(b []byte) int { return len(b) - 1 }}
	wal := openWALOn(t, d, path)
	d.full = true
	if err := wal.Write(WALEvent{Type: "task_created", TaskID: "a"}); err == nil {
		t.Fatal("the write did not fail")
	}
	x := &restoreIndex{}
	none := func(string) bool { return false }
	x.list(path, none, nil)
	if x.offset == 0 {
		t.Fatal("the index did not consume the line; this test checks nothing")
	}
	d.full = false
	must(t, wal.Write(WALEvent{Type: "task_pruned", TaskID: "a"}))
	if got, _ := x.list(path, none, nil); len(got) != 1 {
		t.Errorf("restorable %+v, want the pruned task", got)
	}
}

// A last line that cannot be repaired when the server starts does not stop it,
// and nothing is appended to that line; it is repaired when it can be.
func TestOpenWALStartsWhenTheLastLineCannotBeRepaired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	torn := []byte(`{"type":"task_cr`)
	must(t, os.WriteFile(path, torn, 0o600))
	must(t, os.Chmod(path, 0o200)) // appending works, reading the last line does not
	if f, err := os.Open(path); err == nil {
		f.Close()
		t.Skip("permissions do not stop this user from reading")
	}
	wal, err := OpenWAL(path)
	must(t, err)
	defer wal.Close()
	if err := wal.Write(WALEvent{Type: "task_created", TaskID: "a"}); !errors.Is(err, errWALTail) {
		t.Fatalf("Write: %v, want errWALTail", err)
	}
	must(t, os.Chmod(path, 0o600))
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, torn) {
		t.Fatalf("file %q, %v; want it untouched", got, err)
	}
	must(t, wal.Write(WALEvent{Type: "task_created", TaskID: "b"}))
	wantIDs(t, path, "b")
}

// A late write must not open the file again behind the server that closed it.
func TestWALWriteAfterCloseFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	d := &fakeDisk{room: func([]byte) int { return 0 }}
	for _, failedFirst := range []bool{false, true} {
		wal := openWALOn(t, d, path)
		if d.full = failedFirst; failedFirst {
			if wal.Write(WALEvent{Type: "x"}) == nil {
				t.Fatal("the write did not fail")
			}
			d.full = false
		}
		must(t, wal.Close())
		if err := wal.Write(WALEvent{Type: "x"}); !errors.Is(err, os.ErrClosed) {
			t.Errorf("after a failure %v: %v, want ErrClosed", failedFirst, err)
		}
	}
	wantIDs(t, path)
}
