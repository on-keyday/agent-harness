//go:build unix

package sandboxvm

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type logBuf struct{ lines []string }

func (l *logBuf) log(format string, args ...any) {
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logBuf) has(sub string) bool {
	for _, s := range l.lines {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func newReceiver(t *testing.T, root string, writable []string) (*Receiver, *logBuf) {
	t.Helper()
	rec, err := BuildRecord(root)
	if err != nil {
		t.Fatal(err)
	}
	lb := &logBuf{}
	return &Receiver{Worktree: root, Record: rec, Writable: writable, Limit: 8 << 20, Log: lb.log}, lb
}

func whole(r *Receiver, rel string, mode uint32, data []byte) (Outcome, error) {
	return r.File(rel, mode, 0, int64(len(data)), data)
}

func TestValidatePathRefuses(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		rel      string
		writable []string
	}{
		{"../x", nil}, {"/abs", nil}, {"a/../../x", nil}, {"", nil},
		{".git", nil}, {".git/config", nil}, {"sub/.git/x", nil},
		{"out/x", nil}, {"docs/a", []string{"src"}}, {"srcx/a", []string{"src"}},
	} {
		if err := ValidatePath(root, tc.rel, tc.writable); err == nil {
			t.Errorf("ValidatePath(%q, %v) = nil, want an error", tc.rel, tc.writable)
		}
	}
	for _, tc := range []struct {
		rel      string
		writable []string
	}{
		{"src/a.go", []string{"src"}}, {"a/b", nil}, {"src", []string{"src"}},
	} {
		if err := ValidatePath(root, tc.rel, tc.writable); err != nil {
			t.Errorf("ValidatePath(%q, %v) = %v, want nil", tc.rel, tc.writable, err)
		}
	}
}

func TestReceiverConflictKeepsHost(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a.txt"), "orig", 0o644)
	write(t, filepath.Join(root, "b.txt"), "orig", 0o644)
	r, lb := newReceiver(t, root, nil)
	write(t, filepath.Join(root, "a.txt"), "host edit", 0o644)
	if o, err := whole(r, "a.txt", 0o644, []byte("guest")); err != nil || o != Conflict {
		t.Fatalf("changed host file: %v, %v; want Conflict", o, err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "host edit" {
		t.Fatalf("host content replaced: %q", got)
	}
	if !lb.has("a.txt") {
		t.Fatalf("no conflict line naming a.txt: %v", lb.lines)
	}
	if o, err := whole(r, "b.txt", 0o644, []byte("guest")); err != nil || o != Written {
		t.Fatalf("unchanged host file: %v, %v; want Written", o, err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(got) != "guest" {
		t.Fatalf("b.txt = %q", got)
	}
	write(t, filepath.Join(root, "both"), "host", 0o644)
	if o, _ := whole(r, "both", 0o644, []byte("guest")); o != Conflict {
		t.Fatalf("new on both sides, different: %v; want Conflict", o)
	}
	if o, _ := whole(r, "guestonly", 0o644, []byte("guest")); o != Written {
		t.Fatalf("new in guest only: %v; want Written", o)
	}
}

func TestReceiverAssemblesChunks(t *testing.T) {
	root := t.TempDir()
	r, lb := newReceiver(t, root, nil)
	payload := bytes.Repeat([]byte("0123456789abcdef"), 3<<20/16)
	third := len(payload) / 3
	for i, off := range []int{0, third, 2 * third} {
		end := off + third
		if i == 2 {
			end = len(payload)
		}
		if _, err := r.File("big.bin", 0o644, int64(off), int64(len(payload)), payload[off:end]); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(filepath.Join(root, "big.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("assembled file differs (err %v, %d bytes)", err, len(got))
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 1 {
		t.Fatalf("leftover temp files: %v", entries)
	}
	r.Limit = int64(len(payload)) + 10
	if o, err := whole(r, "over.bin", 0o644, make([]byte, 64)); err != nil || o != Refused {
		t.Fatalf("over the limit: %v, %v; want Refused", o, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "over.bin")); !os.IsNotExist(err) {
		t.Fatalf("refused file left behind: %v", err)
	}
	if !lb.has("limit") {
		t.Fatalf("no limit line: %v", lb.lines)
	}
}

func TestReceiverKeepsModeAndEmptyDirs(t *testing.T) {
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	if _, err := whole(r, "bin/run.sh", 0o755, []byte("#!/bin/sh\n")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(root, "bin/run.sh"))
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v, %v; want 0755", fi.Mode().Perm(), err)
	}
	if o, err := r.Dir("empty", 0o755); err != nil || o != Written {
		t.Fatalf("Dir: %v, %v", o, err)
	}
	if fi, err := os.Stat(filepath.Join(root, "empty")); err != nil || !fi.IsDir() {
		t.Fatalf("empty dir not created: %v", err)
	}
}

func TestReceiverSymlinks(t *testing.T) {
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	if o, err := r.Symlink("l", "sub/t"); err != nil || o != Written {
		t.Fatalf("inside link: %v, %v", o, err)
	}
	if got, _ := os.Readlink(filepath.Join(root, "l")); got != "sub/t" {
		t.Fatalf("link target = %q", got)
	}
	for _, target := range []string{"../../etc/passwd", "/etc/passwd", "a/../../x"} {
		if o, _ := r.Symlink("l2", target); o != Refused {
			t.Errorf("Symlink(l2, %q) = %v, want Refused", target, o)
		}
	}
}

func TestReceiverDeleteRespectsConflict(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "gone"), "x", 0o644)
	write(t, filepath.Join(root, "edited"), "x", 0o644)
	r, _ := newReceiver(t, root, nil)
	write(t, filepath.Join(root, "edited"), "host", 0o644)
	if o, err := r.Delete("edited"); err != nil || o != Conflict {
		t.Fatalf("delete of a host-edited file: %v, %v; want Conflict", o, err)
	}
	if _, err := os.Stat(filepath.Join(root, "edited")); err != nil {
		t.Fatalf("host file removed: %v", err)
	}
	if o, err := r.Delete("gone"); err != nil || o != Written {
		t.Fatalf("delete: %v, %v", o, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "gone")); !os.IsNotExist(err) {
		t.Fatalf("not deleted: %v", err)
	}
}

// Live sync (stage 3): the baseline moves with each write, so a path the
// guest changes again is not a conflict with its own earlier version.
func TestReceiverBaselineMovesOnWrite(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("v1"), 0o644)
	r, lb := newReceiver(t, root, nil)
	for _, v := range []string{"v2", "v3"} {
		if out, err := whole(r, "a.txt", 0o644, []byte(v)); err != nil || out != Written {
			t.Fatalf("%s: %v %v", v, out, err)
		}
	}
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("host"), 0o644)
	for _, v := range []string{"v4", "v5"} {
		if out, err := whole(r, "a.txt", 0o644, []byte(v)); err != nil || out != Conflict {
			t.Fatalf("%s after a host edit: %v %v", v, out, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(b) != "host" {
		t.Fatalf("host content %q", b)
	}
	n := 0
	for _, l := range lb.lines {
		if strings.Contains(l, "a.txt") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d log lines name a.txt, want 1: %v", n, lb.lines)
	}
}

func TestReceiverDeleteThenRecreate(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("v1"), 0o644)
	r, _ := newReceiver(t, root, nil)
	if out, err := r.Delete("a.txt"); err != nil || out != Written {
		t.Fatalf("delete: %v %v", out, err)
	}
	if out, err := whole(r, "a.txt", 0o644, []byte("new")); err != nil || out != Written {
		t.Fatalf("recreate: %v %v", out, err)
	}
	if out, err := whole(r, "a.txt", 0o644, []byte("newer")); err != nil || out != Written {
		t.Fatalf("rewrite after recreate: %v %v", out, err)
	}
}

func TestReceiverSymlinkBaselineMoves(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "t1"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "t2"), nil, 0o644)
	r, _ := newReceiver(t, root, nil)
	if out, _ := r.Symlink("l", "t1"); out != Written {
		t.Fatalf("first link: %v", out)
	}
	if out, _ := r.Symlink("l", "t2"); out != Written {
		t.Fatalf("relinked: %v", out)
	}
}

func TestReceiverChargesPerPath(t *testing.T) {
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	// A rewrite is admitted without its own earlier version; once in, only
	// one counts.
	one := int64(entryCost + 1 + 8)
	r.Limit = 2 * one
	eight := []byte("12345678")
	for i := 0; i < 5; i++ {
		if out, err := whole(r, "a", 0o644, eight); err != nil || out != Written {
			t.Fatalf("a #%d: %v %v", i, out, err)
		}
	}
	if r.received != one {
		t.Fatalf("after five writes of a, %d bytes counted, want %d", r.received, one)
	}
	if out, _ := whole(r, "b", 0o644, eight); out != Written {
		t.Fatalf("b beside a: %v", out)
	}
	if out, _ := whole(r, "c", 0o644, eight); out != Refused {
		t.Fatalf("c over the limit: %v", out)
	}
	if out, _ := r.Delete("a"); out != Written {
		t.Fatalf("delete a: %v", out)
	}
	// A refused version frees its bytes (final review of stage 3, I-1), so
	// a's release makes room for c.
	if out, _ := whole(r, "c", 0o644, eight); out != Written {
		t.Fatalf("c after a's delete: %v", out)
	}
}

// Review of stage 3, C1: a file torn mid-stream in a live round leaves a
// partial; the next file (or the same one again) starts over instead of
// ending the relay.
func TestReceiverNewFileAbandonsTornPartial(t *testing.T) {
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	if _, err := r.File("big", 0o644, 0, 10, []byte("1234")); err != nil {
		t.Fatal(err)
	}
	if out, err := whole(r, "z", 0o644, []byte("hi")); err != nil || out != Written {
		t.Fatalf("next file after a torn one: %v %v", out, err)
	}
	if _, err := r.File("big", 0o644, 0, 10, []byte("12345")); err != nil {
		t.Fatalf("restart of the torn file: %v", err)
	}
	if out, err := r.File("big", 0o644, 0, 5, []byte("12345")); err != nil || out != Written {
		t.Fatalf("the torn file sent again whole: %v %v", out, err)
	}
	left, _ := filepath.Glob(filepath.Join(root, ".sandboxvm-sync-*"))
	if len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

// I1: a directory a round made, emptied and replaced by a file of its name.
func TestReceiverMadeDirReplacedByFile(t *testing.T) {
	root := t.TempDir()
	r, lb := newReceiver(t, root, nil)
	if out, _ := r.Dir("out", 0o755); out != Written {
		t.Fatalf("dir: %v", out)
	}
	if out, _ := whole(r, "out/a", 0o644, []byte("a")); out != Written {
		t.Fatalf("out/a: %v", out)
	}
	// The guest sends its deletes deepest first: the file, then the
	// directory it made (final review of stage 3, I-2).
	if out, _ := r.Delete("out/a"); out != Written {
		t.Fatalf("delete: %v", out)
	}
	if out, _ := r.Delete("out"); out != Written {
		t.Fatalf("delete of the dir: %v", out)
	}
	if out, err := whole(r, "out", 0o644, []byte("x")); err != nil || out != Written {
		t.Fatalf("file over the emptied dir: %v %v %v", out, err, lb.lines)
	}
	if fi, err := os.Lstat(filepath.Join(root, "out")); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("out is not the file: %v %v", fi, err)
	}
}

// I3: releasing a replaced version's charge before the new one is in, and
// a refused entry's charge on a delete, let a guest exceed the limit.
func TestReceiverLimitNotBypassed(t *testing.T) {
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	n := 20000
	r.Limit = int64(n + 3*entryCost)
	big := bytes.Repeat([]byte("a"), n)
	if out, _ := whole(r, "A", 0o644, big); out != Written {
		t.Fatalf("A: %v", out)
	}
	for i := 0; i < 8; i++ { // refused once over the limit
		whole(r, fmt.Sprintf("junk%d", i), 0o644, nil)
	}
	whole(r, "A", 0o644, big) // refused: A's earlier version stays, and so does its charge
	for i := 0; i < 8; i++ {
		r.Delete(fmt.Sprintf("junk%d", i))
	}
	if out, _ := whole(r, "B", 0o644, big); out == Written {
		var total int64
		filepath.Walk(root, func(_ string, fi os.FileInfo, err error) error {
			if err == nil && fi.Mode().IsRegular() {
				total += fi.Size()
			}
			return nil
		})
		t.Fatalf("B written past the limit: %d bytes on the host, limit %d", total, r.Limit)
	}
}

// I5: the moving record is saved, so a rescue knows what a round brought.
func TestReceiverSaveRecord(t *testing.T) {
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	whole(r, "made", 0o644, []byte("m"))
	p := filepath.Join(t.TempDir(), "record.json")
	if err := r.SaveRecord(p); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !bytes.Contains(b, []byte(`"made"`)) {
		t.Fatalf("record.json: %s", b)
	}
}

// Final review of stage 3, C-1: a file the agent made unreadable to its
// owner (the guest syncer is root) must not end the relay.
func TestReceiverUnreadableModeFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	for i, m := range []uint32{0o000, 0o200, 0o000} {
		if out, err := whole(r, "secret", m, []byte(fmt.Sprintf("v%d", i))); err != nil || out != Written {
			t.Fatalf("write %d (mode %o): %v %v", i, m, out, err)
		}
	}
	if out, err := r.Delete("secret"); err != nil || out != Written {
		t.Fatalf("delete: %v %v", out, err)
	}
}

// C-2: parents a file brings count against the limit, so a guest cannot
// leave unbounded directories behind by writing and deleting deep files.
func TestReceiverParentDirsCharged(t *testing.T) {
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	r.Limit = 40 * entryCost
	refused := false
	for i := 0; i < 50 && !refused; i++ {
		rel := fmt.Sprintf("x%d/a/b/c/f", i)
		out, _ := whole(r, rel, 0o644, []byte("f"))
		if out == Refused {
			refused = true
			break
		}
		r.Delete(rel)
	}
	if !refused {
		t.Fatal("200 directories left behind under a 40-entry limit")
	}
}

// I-1: a version refused, in conflict or abandoned frees its bytes; only
// what the host holds counts.
func TestReceiverRefusedBytesFreed(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "edited"), []byte("v0"), 0o644)
	r, _ := newReceiver(t, root, nil)
	r.Limit = 1 << 20
	os.WriteFile(filepath.Join(root, "edited"), []byte("host"), 0o644) // host edit: every send conflicts
	chunk := bytes.Repeat([]byte("x"), 100<<10)
	for i := 0; i < 50; i++ {
		whole(r, "edited", 0o644, chunk)
	}
	if out, _ := whole(r, "new", 0o644, bytes.Repeat([]byte("y"), 500<<10)); out != Written {
		t.Fatalf("a new file after conflicts: %v (received %d)", out, r.received)
	}
}

// I-1, B: a rewrite is admitted against the limit without its own earlier
// version (both sit on the host only until the rename).
func TestReceiverRewriteNeedsOneVersionOfRoom(t *testing.T) {
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	one := int64(entryCost + 3 + 12000)
	r.Limit = one + 100
	big := bytes.Repeat([]byte("b"), 12000)
	for i := 0; i < 3; i++ {
		if out, _ := whole(r, "big", 0o644, big); out != Written {
			t.Fatalf("big #%d: %v", i, out)
		}
	}
	if r.received != one {
		t.Fatalf("counted %d, want %d", r.received, one)
	}
}

// I-2: a directory the receiver made, deleted by the guest, goes; so does
// the way for a file of its name.
func TestReceiverDeleteMadeDir(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "hostdir"), 0o755)
	r, _ := newReceiver(t, root, nil)
	r.Dir("out", 0o755)
	if out, err := r.Delete("out"); err != nil || out != Written {
		t.Fatalf("delete of a made dir: %v %v", out, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "out")); !os.IsNotExist(err) {
		t.Fatalf("made dir still there: %v", err)
	}
	if out, _ := whole(r, "out", 0o644, []byte("x")); out != Written {
		t.Fatalf("file over it: %v", out)
	}
	if out, _ := r.Delete("hostdir"); out != Conflict {
		t.Fatalf("delete of a directory the receiver did not make: %v", out)
	}
}

// M-d: a made directory emptied by a file's delete stays (the guest still
// has it, and says when it does not).
func TestReceiverParentCleanupKeepsMadeDirs(t *testing.T) {
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	r.Dir("out", 0o755)
	whole(r, "out/a", 0o644, []byte("a"))
	r.Delete("out/a")
	if fi, err := os.Lstat(filepath.Join(root, "out")); err != nil || !fi.IsDir() {
		t.Fatalf("made dir removed with its last file: %v", err)
	}
}

// Final review of stage 3, M-a: SaveRecord writes only when the record moved.
func TestReceiverSaveRecordOnlyWhenDirty(t *testing.T) {
	r, _ := newReceiver(t, t.TempDir(), nil)
	p := filepath.Join(t.TempDir(), "record.json")
	whole(r, "a", 0o644, []byte("a"))
	r.SaveRecord(p)
	os.Remove(p)
	r.SaveRecord(p)
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("rewritten with nothing moved")
	}
	whole(r, "b", 0o644, []byte("b"))
	r.SaveRecord(p)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("not written after a move: %v", err)
	}
}
