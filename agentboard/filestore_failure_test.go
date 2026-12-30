package agentboard

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/datadir"
)

// fakeDisk is the disk under a FileStore's logs: while full, a write stores what
// room it has and fails, through every file opened on it.
type fakeDisk struct {
	full  bool
	room  func(b []byte) int // bytes of the next write that still fit
	opens int
}

type fakeDiskFile struct {
	logHandle
	d *fakeDisk
}

func (f fakeDiskFile) Write(b []byte) (int, error) {
	if !f.d.full {
		return f.logHandle.Write(b)
	}
	n, err := f.logHandle.Write(b[:f.d.room(b)])
	return n, errors.Join(err, syscall.ENOSPC)
}

func nothingFits([]byte) int { return 0 }

// putOn makes s open its logs on d from now on.
func putOn(s *FileStore, d *fakeDisk) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.logs {
		s.closeLogLocked(name)
	}
	open := s.openLog
	s.openLog = func(p datadir.File) (logHandle, error) {
		d.opens++
		f, err := open(p)
		if err != nil {
			return nil, err
		}
		return fakeDiskFile{f, d}, nil
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func flushNow(s *FileStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushAllLocked()
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// checkLog fails the test unless topic's log is a header and then records, every
// line of which reads, and returns the seqs of its messages.
func checkLog(t *testing.T, dir, topic string) []uint64 {
	t.Helper()
	raw, err := os.ReadFile(logFileOf(t, dir, topic))
	must(t, err)
	if !bytes.HasPrefix(raw, headerLine(topic)) {
		t.Errorf("the log does not start with its header: %.80q", raw)
	}
	if n := bytes.Count(raw, []byte(`"t":"hdr"`)); n != 1 {
		t.Errorf("%d headers, want 1", n)
	}
	logged := captureLog(t)
	meta, err := scanMeta(datadir.In(dir, storeFileName(topic)), topic)
	must(t, err)
	if logged.Len() > 0 {
		t.Errorf("unreadable lines: %s", logged)
	}
	seqs := meta.seqs()
	slices.Sort(seqs)
	return seqs
}

func wantSeqs(t *testing.T, what string, got []uint64, want ...uint64) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: seqs %v, want %v", what, got, want)
	}
}

func TestFileStore_RecordsAgainOnceTheDiskHasRoom(t *testing.T) {
	line := func(b []byte) int { return bytes.IndexByte(b, '\n') }
	for name, c := range map[string]struct {
		room func([]byte) int
		lost string
		want []uint64
	}{
		"nothing fits":                  {nothingFits, "lost=3", []uint64{1, 5, 6}},
		"half a record fits":            {func(b []byte) int { return line(b) / 2 }, "lost=3", []uint64{1, 5, 6}},
		"a record but its newline fits": {line, "lost=2", []uint64{1, 2, 5, 6}},
		"a record and a half fit":       {func(b []byte) int { return line(b) * 3 / 2 }, "lost=2", []uint64{1, 2, 5, 6}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := retainedStore(t, dir, "g", time.Hour)
			defer s.Close()
			d := &fakeDisk{room: c.room}
			putOn(s, d)
			must(t, s.Append("g", storeMsg(1, "m")))
			flushNow(s)
			for seq := uint64(2); seq <= 4; seq++ {
				must(t, s.Append("g", storeMsg(seq, "m")))
			}
			logged := captureLog(t)
			d.full = true
			flushNow(s)
			if !strings.Contains(logged.String(), c.lost+" ") {
				t.Errorf("logged %q, want %s", logged, c.lost)
			}
			d.full = false
			opens := d.opens
			must(t, s.Append("g", storeMsg(5, "m")))
			must(t, s.Append("g", storeMsg(6, "m")))
			page, err := s.Page("g", 0, 100)
			must(t, err)
			got := seqsOf(page)
			slices.Reverse(got)
			wantSeqs(t, "Page", got, c.want...)
			if d.opens != opens+1 {
				t.Errorf("opened %d times after the failure, want once", d.opens-opens)
			}
			must(t, s.Close())
			wantSeqs(t, "log", checkLog(t, dir, "g"), c.want...)

			next := openTestStore(t, dir, time.Hour)
			defer next.Close()
			topics, err := next.Load(64)
			must(t, err)
			wantSeqs(t, "Load", seqsOf(topics[0].Ring), c.want...)
		})
	}
}

// Every way to reach the disk reports the failure to its caller once, and works
// again after it.
func TestFileStore_EveryWriterRecovers(t *testing.T) {
	big := strings.Repeat("x", 2*storeFlushAt)
	for name, op := range map[string]func(*FileStore) error{
		"Append past the buffer": func(s *FileStore) error { return s.Append("g", storeMsg(3, big)) },
		"Page":                   func(s *FileStore) error { _, err := s.Page("g", 0, 9); return err },
		"Tail":                   func(s *FileStore) error { _, _, err := s.Tail("g", 9); return err },
		"Load":                   func(s *FileStore) error { _, err := s.Load(9); return err },
		"FlushRing":              func(s *FileStore) error { return s.FlushRing("g", 2) },
		"WriteMissing":           func(s *FileStore) error { return s.WriteMissing("g", nil) },
		"ArchiveLog":             func(s *FileStore) error { _, err := s.ArchiveLog("g", fsTask, time.Now()); return err },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := retainedStore(t, dir, "g", time.Hour)
			defer s.Close()
			d := &fakeDisk{room: nothingFits}
			putOn(s, d)
			must(t, s.Append("g", storeMsg(1, "m")))
			flushNow(s)
			must(t, s.Append("g", storeMsg(2, "m")))
			d.full = true
			if err := op(s); !errors.Is(err, syscall.ENOSPC) {
				t.Fatalf("on a full disk: %v, want ENOSPC", err)
			}
			d.full = false
			must(t, op(s))
			must(t, s.Append("g", storeMsg(4, "m")))
			flushNow(s)
			got := checkLog(t, dir, "g")
			if !slices.Contains(got, 1) || slices.Contains(got, 2) || !slices.Contains(got, 4) {
				t.Errorf("log holds %v, want 1 and 4 and not the lost 2", got)
			}
		})
	}
}

func TestFileStore_CloseReportsAFailedWrite(t *testing.T) {
	s := retainedStore(t, t.TempDir(), "g", time.Hour)
	d := &fakeDisk{room: nothingFits}
	putOn(s, d)
	must(t, s.Append("g", storeMsg(1, "m")))
	d.full = true
	if err := s.Close(); !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("Close: %v, want ENOSPC", err)
	}
}

func TestFileStore_AFailedHeaderIsWrittenAgain(t *testing.T) {
	for name, room := range map[string]func([]byte) int{
		"nothing fits":             nothingFits,
		"half fits":                func(b []byte) int { return len(b) / 2 },
		"all but the newline fits": func(b []byte) int { return len(b) - 1 },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTestStore(t, dir, time.Hour)
			defer s.Close()
			d := &fakeDisk{full: true, room: room}
			putOn(s, d)
			if err := s.SetRetention("g", Retention{Forever: true}); !errors.Is(err, syscall.ENOSPC) {
				t.Fatalf("SetRetention: %v, want ENOSPC", err)
			}
			d.full = false
			must(t, s.Append("g", storeMsg(1, "m")))
			flushNow(s)
			wantSeqs(t, "log", checkLog(t, dir, "g"), 1)
		})
	}
}

// Load reads a whole last record that lacks only its newline, so opening the log
// for the next one must not cut it.
func TestFileStore_RepairsTheLastLineOnStart(t *testing.T) {
	whole := strings.TrimSuffix(string(recordLine(msgRecord(storeMsg(2, "m")))), "\n")
	for name, c := range map[string]struct {
		tail string
		want []uint64
	}{
		"torn":                  {whole[:len(whole)/2], []uint64{1, 3}},
		"whole but its newline": {whole, []uint64{1, 2, 3}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			raw := append(headerLine("g"), recordLine(msgRecord(storeMsg(1, "m")))...)
			s := retainedStore(t, dir, "g", time.Hour)
			must(t, s.Close())
			must(t, os.WriteFile(logFileOf(t, dir, "g"), append(raw, c.tail...), 0o600))

			s = openTestStore(t, dir, time.Hour)
			defer s.Close()
			topics, err := s.Load(64)
			must(t, err)
			wantSeqs(t, "Load", seqsOf(topics[0].Ring), c.want[:len(c.want)-1]...)
			must(t, s.Append("g", storeMsg(3, "m")))
			flushNow(s)
			wantSeqs(t, "log", checkLog(t, dir, "g"), c.want...)
		})
	}
}

// A purge must not copy the torn part of a record as a line of its own: nothing
// could remove it after that.
func TestFileStore_RemoveDropsATornRecord(t *testing.T) {
	dir := t.TempDir()
	s := retainedStore(t, dir, "g", time.Hour)
	defer s.Close()
	d := &fakeDisk{room: func(b []byte) int { return len(b) - 10 }}
	putOn(s, d)
	must(t, s.Append("g", storeMsg(1, "m")))
	flushNow(s)
	must(t, s.Append("g", storeMsg(2, "torn")))
	d.full = true
	flushNow(s)
	d.full = false
	if removed, err := s.Remove("g", 1); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	wantSeqs(t, "log", checkLog(t, dir, "g"))
}

// failedBoard is a board whose disk lost, in turn, a message and the withdrawal
// of another; the ring still holds both.
func failedBoard(t *testing.T, dir string) (b *Board, s *FileStore, d *fakeDisk, seqs []uint64) {
	t.Helper()
	b, s = newRetainBoard(t, Config{}, dir)
	t.Cleanup(func() { b.Close(); s.Close() })
	d = &fakeDisk{room: nothingFits}
	putOn(s, d)
	must(t, b.Retain("g", Retention{Forever: true}))
	seqs = append(seqs, publish(t, b, "g", "withdrawn"))
	flushNow(s)
	d.full = true
	seqs = append(seqs, publish(t, b, "g", "lost"))
	if _, ok := b.RetireSeq(seqs[0], retTid); !ok {
		t.Fatal("retract failed")
	}
	flushNow(s)
	d.full = false
	seqs = append(seqs, publish(t, b, "g", "after"))
	return b, s, d, seqs
}

func wantHistory(t *testing.T, page []RetainedMessage, seqs []uint64) {
	t.Helper()
	got := seqsOf(page)
	slices.Reverse(got)
	wantSeqs(t, "history", got, seqs...)
	for _, m := range page {
		if m.RetractedAt.IsZero() == (m.Seq == seqs[0]) {
			t.Errorf("seq %d: withdrawn %v", m.Seq, !m.RetractedAt.IsZero())
		}
	}
}

// Flush empties the ring, which after a failed write is the only copy.
func TestFlush_WritesWhatAFailedWriteLost(t *testing.T) {
	dir := t.TempDir()
	b, s, d, seqs := failedBoard(t, dir)
	d.full = true
	if _, _, err := b.Flush("g"); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("Flush on a full disk: %v, want ENOSPC", err)
	}
	if msgs, _ := b.ListRetained("g"); len(msgs) != 2 {
		t.Fatalf("a refused flush left %v in the ring, want 2 messages", seqsOf(msgs))
	}
	d.full = false
	_, _, err := b.Flush("g")
	must(t, err)
	page, err := b.Page("g", 0, 100)
	must(t, err)
	wantHistory(t, page, seqs)
	must(t, s.Close())
	wantSeqs(t, "log", checkLog(t, dir, "g"), seqs...)
}

func TestArchive_HoldsWhatAFailedWriteLost(t *testing.T) {
	b, _, _, seqs := failedBoard(t, t.TempDir())
	info, err := b.Archive("g", retTid)
	must(t, err)
	page, err := b.ArchivePage(info.ID, 0, 100)
	must(t, err)
	if info.Count != len(seqs) {
		t.Errorf("archive counts %d, want %d", info.Count, len(seqs))
	}
	wantHistory(t, page, seqs)
}

// The disk does not know of the withdrawal; the board still does.
func TestAWithdrawalTheDiskLostStaysWithdrawn(t *testing.T) {
	b, _, _, seqs := failedBoard(t, t.TempDir())
	page, err := b.Page("g", 0, 100)
	must(t, err)
	wantHistory(t, page, []uint64{seqs[0], seqs[2]}) // seqs[1] was lost
	livePage, err := b.PageLive("g", 0, 100)
	must(t, err)
	wantSeqs(t, "PageLive", seqsOf(livePage), seqs[2])
}

// The end of a flushed topic's retention reads the log back into the ring.
func TestRetentionEndKeepsAWithdrawalTheDiskLost(t *testing.T) {
	b, s := newRetainBoard(t, Config{}, t.TempDir())
	defer b.Close()
	defer s.Close()
	d := &fakeDisk{room: nothingFits}
	putOn(s, d)
	must(t, b.Retain("g", Retention{Forever: true}))
	first := publish(t, b, "g", "flushed")
	_, _, err := b.Flush("g")
	must(t, err)
	seq := publish(t, b, "g", "withdrawn")
	flushNow(s)
	d.full = true
	if _, ok := b.RetireSeq(seq, retTid); !ok {
		t.Fatal("retract failed")
	}
	flushNow(s)
	d.full = false
	must(t, b.ClearRetain("g"))
	live, _ := b.ListRetained("g")
	wantSeqs(t, "live", seqsOf(live), first)
	withdrawn, _ := b.ListRetracted("g")
	wantSeqs(t, "withdrawn", seqsOf(withdrawn), seq)
}

// An archive writes the ring into the log, so it must not overlap a purge, which
// holds retainMu while it empties both.
func TestArchive_WaitsForAPurge(t *testing.T) {
	b, _, _, _ := failedBoard(t, t.TempDir())
	b.retainMu.Lock()
	done := make(chan error, 1)
	go func() { _, err := b.Archive("g", retTid); done <- err }()
	select {
	case err := <-done:
		t.Errorf("Archive ran while retainMu was held (%v)", err)
		b.retainMu.Unlock()
		return
	case <-time.After(100 * time.Millisecond):
	}
	b.retainMu.Unlock()
	must(t, <-done)
}

func TestFileStore_WriteMissing(t *testing.T) {
	dir := t.TempDir()
	s := retainedStore(t, dir, "g", time.Hour)
	defer s.Close()
	for seq := uint64(1); seq <= 2; seq++ {
		must(t, s.Append("g", storeMsg(seq, "m")))
	}
	_, err := s.Remove("g", 1)
	must(t, err)
	before, err := os.ReadFile(logFileOf(t, dir, "g"))
	must(t, err)
	// 2 is there, and 1 was purged after the caller read its ring.
	must(t, s.WriteMissing("g", []RetainedMessage{storeMsg(1, "m"), storeMsg(2, "m")}))
	after, err := os.ReadFile(logFileOf(t, dir, "g"))
	must(t, err)
	if !bytes.Equal(before, after) {
		t.Errorf("wrote %q, want nothing", after[len(before):])
	}
	must(t, s.WriteMissing("g", []RetainedMessage{storeMsg(3, "m")}))
	wantSeqs(t, "log", checkLog(t, dir, "g"), 2, 3)
}
