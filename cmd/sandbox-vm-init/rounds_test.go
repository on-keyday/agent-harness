//go:build linux

package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

// rec is a recording send: every frame, in order.
type rec struct {
	mu     sync.Mutex
	frames []frame
	gate   chan struct{} // when set, each SyncFile waits on it
	onFile func()        // when set, called once at the first SyncFile
}

func (r *rec) send(t sandboxvm.FrameType, b []byte) error {
	if r.gate != nil && t == sandboxvm.FrameSyncFile {
		<-r.gate
	}
	if r.onFile != nil && t == sandboxvm.FrameSyncFile {
		f := r.onFile
		r.onFile = nil
		f()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frames = append(r.frames, frame{t, append([]byte(nil), b...)})
	return nil
}

func (r *rec) take() []frame {
	r.mu.Lock()
	defer r.mu.Unlock()
	f := r.frames
	r.frames = nil
	return f
}

func paths(fs []frame) []string {
	var out []string
	for _, f := range fs {
		switch f.t {
		case sandboxvm.FrameSyncFile:
			var s sandboxvm.SyncFile
			s.Decode(f.p)
			if s.Offset == 0 {
				out = append(out, "file:"+s.Path)
			}
		case sandboxvm.FrameSyncDir:
			var s sandboxvm.SyncDir
			s.Decode(f.p)
			out = append(out, "dir:"+s.Path)
		case sandboxvm.FrameSyncDelete:
			var s sandboxvm.SyncDelete
			s.Decode(f.p)
			out = append(out, "delete:"+s.Path)
		case sandboxvm.FrameSyncRound:
			out = append(out, "round")
		case sandboxvm.FrameSyncDone:
			out = append(out, "done")
		}
	}
	return out
}

func aged(t *testing.T, p string, ago time.Duration) {
	t.Helper()
	when := time.Now().Add(-ago)
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
}

func newTestSyncer(t *testing.T) (*syncer, *rec, string) {
	t.Helper()
	root := t.TempDir()
	r := &rec{}
	return newSyncer(r.send, root, sandboxvm.Record{}, 0), r, root
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestRoundSendsQuietChanges(t *testing.T) {
	s, r, root := newTestSyncer(t)
	os.WriteFile(filepath.Join(root, "f"), []byte("x"), 0o644)
	aged(t, filepath.Join(root, "f"), 3*time.Second)
	if err := s.round(time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := paths(r.take()); !eq(got, []string{"file:f", "round"}) {
		t.Fatalf("first round %v", got)
	}
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"round"}) {
		t.Fatalf("second round %v", got)
	}
}

func TestRoundSkipsFreshFiles(t *testing.T) {
	s, r, root := newTestSyncer(t)
	os.WriteFile(filepath.Join(root, "f"), []byte("x"), 0o644)
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"round"}) {
		t.Fatalf("a fresh file was sent: %v", got)
	}
	aged(t, filepath.Join(root, "f"), 3*time.Second)
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"file:f", "round"}) {
		t.Fatalf("after it went quiet %v", got)
	}
}

func TestRoundSendsDirOnce(t *testing.T) {
	s, r, root := newTestSyncer(t)
	os.Mkdir(filepath.Join(root, "empty"), 0o755)
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"dir:empty", "round"}) {
		t.Fatalf("first round %v", got)
	}
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"round"}) {
		t.Fatalf("second round %v", got)
	}
}

func TestRoundSendsDeleteOnce(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "old"), []byte("o"), 0o644)
	base, _ := sandboxvm.BuildRecord(root)
	r := &rec{}
	s := newSyncer(r.send, root, base, 0)
	os.Remove(filepath.Join(root, "old"))
	s.round(time.Now())
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"delete:old", "round", "round"}) {
		t.Fatalf("frames %v", got)
	}
}

func TestFinalAfterRoundsSendsTheRest(t *testing.T) {
	s, r, root := newTestSyncer(t)
	os.WriteFile(filepath.Join(root, "a"), []byte("a"), 0o644)
	aged(t, filepath.Join(root, "a"), 3*time.Second)
	s.round(time.Now())
	r.take()
	os.WriteFile(filepath.Join(root, "b"), []byte("b"), 0o644) // fresh: the final sync sends it anyway
	if err := s.final(); err != nil {
		t.Fatal(err)
	}
	if got := paths(r.take()); !eq(got, []string{"file:b", "done"}) {
		t.Fatalf("final %v", got)
	}
}

func TestRoundChangeAfterSendIsResent(t *testing.T) {
	s, r, root := newTestSyncer(t)
	p := filepath.Join(root, "f")
	os.WriteFile(p, []byte("v1"), 0o644)
	aged(t, p, 5*time.Second)
	s.round(time.Now())
	r.take()
	os.WriteFile(p, []byte("v2-longer"), 0o644)
	aged(t, p, 3*time.Second)
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"file:f", "round"}) {
		t.Fatalf("a change after the send was not resent: %v", got)
	}
}

func TestHangupDuringRoundThenFinalSync(t *testing.T) {
	s, r, root := newTestSyncer(t)
	r.gate = make(chan struct{})
	os.WriteFile(filepath.Join(root, "a"), []byte("a"), 0o644)
	aged(t, filepath.Join(root, "a"), 3*time.Second)
	roundDone := make(chan struct{})
	go func() { s.round(time.Now()); close(roundDone) }()
	time.Sleep(100 * time.Millisecond) // the round is blocked sending a
	finalDone := make(chan struct{})
	go func() { s.final(); close(finalDone) }()
	select {
	case <-finalDone:
		t.Fatal("the final sync ran while a round was in progress")
	case <-time.After(200 * time.Millisecond):
	}
	close(r.gate)
	<-roundDone
	<-finalDone
	if got := paths(r.take()); !eq(got, []string{"file:a", "round", "done"}) {
		t.Fatalf("frames %v", got)
	}
	// A round after the final sync sends nothing.
	s.round(time.Now())
	if got := paths(r.take()); len(got) != 0 {
		t.Fatalf("a round after the final sync: %v", got)
	}
}

func TestNoRoundsWhenIntervalZero(t *testing.T) {
	m := manifest(t, `sleep 1.5`)
	c, _ := guest(t, m)
	if fs := collect(t, c); has(fs, sandboxvm.FrameSyncRound) {
		t.Fatal("a round ran with SyncInterval 0")
	}
}

func TestRoundsRunOnTheInterval(t *testing.T) {
	m := manifest(t, `echo x > f; touch -d '-10 seconds' f; sleep 3`)
	m.SyncInterval = 1
	c, _ := guest(t, m)
	got := paths(collect(t, c))
	first := -1
	for i, p := range got {
		if p == "round" {
			first = i
			break
		}
	}
	if first < 1 || got[first-1] != "file:f" || got[len(got)-1] != "done" {
		t.Fatalf("frames %v: want f in a round before the final sync", got)
	}
	for _, p := range got[first:] {
		if p == "file:f" {
			t.Fatalf("f sent again after its round: %v", got)
		}
	}
}

// Review of stage 3, I2: a send torn after the host committed it, then the
// file deleted — the next round sends the delete.
func TestTornThenDeletedIsDeleted(t *testing.T) {
	s, r, root := newTestSyncer(t)
	p := filepath.Join(root, "f")
	os.WriteFile(p, []byte("v1"), 0o644)
	aged(t, p, 3*time.Second)
	r.onFile = func() { os.WriteFile(p, []byte("v2 longer"), 0o644) } // tears the send
	s.round(time.Now())
	r.take()
	os.Remove(p)
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"delete:f", "round"}) {
		t.Fatalf("after a torn send and a delete: %v", got)
	}
}

// I4: a file skipped over the limit is retried once room frees.
func TestOverLimitRetriedAfterSpaceFrees(t *testing.T) {
	root := t.TempDir()
	r := &rec{}
	s := newSyncer(r.send, root, sandboxvm.Record{}, 100)
	os.WriteFile(filepath.Join(root, "tmp"), make([]byte, 80), 0o644)
	os.WriteFile(filepath.Join(root, "z"), make([]byte, 50), 0o644)
	aged(t, filepath.Join(root, "tmp"), 3*time.Second)
	aged(t, filepath.Join(root, "z"), 3*time.Second)
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"file:tmp", "round"}) {
		t.Fatalf("first round %v", got)
	}
	os.Remove(filepath.Join(root, "tmp"))
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"delete:tmp", "file:z", "round"}) {
		t.Fatalf("after room freed %v", got)
	}
}

// M3: a round that cannot scan says so, once.
func TestRoundScanErrorLoggedOnce(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	s, r, root := newTestSyncer(t)
	os.Mkdir(filepath.Join(root, "closed"), 0o755)
	os.WriteFile(filepath.Join(root, "closed", "x"), nil, 0o644)
	os.Chmod(filepath.Join(root, "closed"), 0)
	t.Cleanup(func() { os.Chmod(filepath.Join(root, "closed"), 0o755) })
	s.round(time.Now())
	s.round(time.Now())
	n := 0
	for _, f := range r.take() {
		if f.t == sandboxvm.FrameLog {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d log lines for a failing scan over two rounds, want 1", n)
	}
}

// Final review of stage 3, I-2: a directory a round sent, gone in the guest,
// is deleted on the host too.
func TestRoundSendsDirDelete(t *testing.T) {
	s, r, root := newTestSyncer(t)
	os.Mkdir(filepath.Join(root, "out"), 0o755)
	s.round(time.Now())
	r.take()
	os.Remove(filepath.Join(root, "out"))
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"delete:out", "round"}) {
		t.Fatalf("frames %v", got)
	}
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"round"}) {
		t.Fatalf("the delete was sent again: %v", got)
	}
}

// I-2, in one round: the directory replaced by a file of its name (live
// check: rmdir out; echo file > out).
func TestRoundDirReplacedByFile(t *testing.T) {
	s, r, root := newTestSyncer(t)
	os.Mkdir(filepath.Join(root, "out"), 0o755)
	s.round(time.Now())
	r.take()
	os.Remove(filepath.Join(root, "out"))
	os.WriteFile(filepath.Join(root, "out"), []byte("file"), 0o644)
	aged(t, filepath.Join(root, "out"), 3*time.Second)
	s.round(time.Now())
	if got := paths(r.take()); !eq(got, []string{"delete:out", "file:out", "round"}) {
		t.Fatalf("frames %v", got)
	}
}
