//go:build unix

package sandboxvm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Findings of the interim review of Tasks 2-3, one test each.

func TestReceiverSymlinkChainCannotEscape(t *testing.T) { // C1
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	r.Symlink("a/d/d/d/l", "../../../..")
	o, _ := r.Symlink("x", "a/d/d/d/l/../../../../../etc/hostname")
	if o == Written {
		if got, err := filepath.EvalSymlinks(filepath.Join(root, "x")); err == nil && !strings.HasPrefix(got, root) {
			t.Fatalf("x resolves to %s, outside the worktree", got)
		}
	}
	for _, target := range []string{"a/../../x", "./a", "a//b", "../.git/hooks", ".git/config"} {
		if o, _ := r.Symlink("sub/l3", target); o != Refused {
			t.Errorf("Symlink(sub/l3, %q) = %v, want Refused", target, o)
		}
	}
	if o, _ := r.Symlink("sub/l4", "../a"); o != Written {
		t.Errorf("one level up from sub/ = %v, want Written", o)
	}
	if o, _ := r.Symlink("l5", "../a"); o != Refused {
		t.Errorf("up from the top = %v, want Refused", o)
	}
}

func TestReceiverIdenticalCheckDoesNotFollowLinks(t *testing.T) { // I1
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	if err := os.Symlink("/dev/zero", filepath.Join(root, "z")); err != nil {
		t.Fatal(err)
	}
	done := make(chan Outcome, 1)
	go func() { o, _ := whole(r, "z", 0o644, []byte("x")); done <- o }()
	select {
	case o := <-done:
		if o != Conflict {
			t.Fatalf("over a host symlink: %v, want Conflict", o)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("File over a symlink to /dev/zero did not return")
	}
}

func TestReceiverLimitCountsEntries(t *testing.T) { // I2
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	r.Limit = 64 << 10
	var refused int
	for i := 0; i < 200; i++ {
		if o, _ := r.Dir(fmt.Sprintf("q/%d", i), 0o755); o == Refused {
			refused++
		}
	}
	if refused == 0 {
		t.Fatal("200 directories fit in a 64 KiB limit")
	}
	// At most one half-received file at a time: a second one opened gives
	// the first up (a live round's torn send, review of stage 3, C1), so no
	// stream of unfinished files piles up temp files.
	root2 := t.TempDir()
	r2, _ := newReceiver(t, root2, nil)
	if _, err := r2.File("a", 0o644, 0, 5, []byte("ab")); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.File("b", 0o644, 0, 5, []byte("ab")); err != nil {
		t.Fatal(err)
	}
	if tmps, _ := filepath.Glob(filepath.Join(root2, ".sandboxvm-sync-*")); len(tmps) != 1 || len(r2.partial) != 1 {
		t.Fatalf("half-received files: %v (%d partial)", tmps, len(r2.partial))
	}
}

func TestReceiverCloseDropsPartials(t *testing.T) { // I3
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	if _, err := r.File("half", 0o644, 0, 10, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	r.Close()
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
}

func TestBuildRecordSkipsUnreadable(t *testing.T) { // I4
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	write(t, filepath.Join(root, "ok"), "x", 0o644)
	write(t, filepath.Join(root, "secret"), "x", 0o000)
	os.Mkdir(filepath.Join(root, "closed"), 0o000)
	t.Cleanup(func() { os.Chmod(filepath.Join(root, "closed"), 0o755) })
	rec, skipped, err := BuildRecordSkipping(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rec["ok"]; !ok || len(rec) != 1 {
		t.Fatalf("record %v", rec)
	}
	if strings.Join(skipped, ",") != "closed,secret" {
		t.Fatalf("skipped %v", skipped)
	}
}

func TestTypeChangesSync(t *testing.T) { // I5
	root := t.TempDir()
	write(t, filepath.Join(root, "a"), "file", 0o644)
	write(t, filepath.Join(root, "d", "x"), "in dir", 0o644)
	r, _ := newReceiver(t, root, nil)
	guest := t.TempDir()
	write(t, filepath.Join(guest, "a", "x"), "now a dir", 0o644)
	write(t, filepath.Join(guest, "d"), "now a file", 0o644)
	changed, deleted, err := ChangedPaths(guest, r.Record)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(deleted, "a") || !contains(deleted, "d/x") || !contains(changed, "a") || !contains(changed, "d") {
		t.Fatalf("changed %v deleted %v", changed, deleted)
	}
	// The order the guest sends: deletes (deepest first), then creates.
	for _, p := range SortDeletes(deleted) {
		if o, _ := r.Delete(p); o != Written {
			t.Fatalf("Delete(%s) = %v", p, o)
		}
	}
	if o, _ := r.Dir("a", 0o755); o != Written {
		t.Fatalf("Dir(a) = %v", o)
	}
	if o, _ := whole(r, "a/x", 0o644, []byte("now a dir")); o != Written {
		t.Fatalf("File(a/x) = %v", o)
	}
	if o, _ := whole(r, "d", 0o644, []byte("now a file")); o != Written {
		t.Fatalf("File(d) = %v", o)
	}
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func TestRecordChunksRoundTrip(t *testing.T) { // I6
	rec := Record{}
	for i := 0; i < 20000; i++ {
		p := fmt.Sprintf("node_modules/pkg%05d/index.js", i)
		rec[p] = Entry{Path: p, Mode: 0o644, Size: int64(i), MtimeNs: 1e9, SHA256: strings.Repeat("ab", 32)}
	}
	chunks, err := EncodeRecordChunks(rec)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) < 2 {
		t.Fatalf("%d chunk(s) for a record this size", len(chunks))
	}
	var a RecordAssembler
	for _, c := range chunks {
		if len(c) > MaxFramePayload {
			t.Fatalf("chunk of %d bytes", len(c))
		}
		a.Add(c)
	}
	got, err := a.Record()
	if err != nil || len(got) != len(rec) {
		t.Fatalf("got %d entries, %v", len(got), err)
	}
	for _, e := range got {
		if e.SHA256 != "" {
			t.Fatal("the guest's copy carries hashes")
		}
	}
	b, _ := json.Marshal(Manifest{})
	if bytes.Contains(b, []byte("record")) {
		t.Fatal("the manifest still carries the record")
	}
}

func TestReceiverSymlinkTempDoesNotClobber(t *testing.T) { // M2
	root := t.TempDir()
	write(t, filepath.Join(root, ".sandboxvm-link-l"), "host's", 0o644)
	r, _ := newReceiver(t, root, nil)
	r.Symlink("l", "a")
	if got, err := os.ReadFile(filepath.Join(root, ".sandboxvm-link-l")); err != nil || string(got) != "host's" {
		t.Fatalf("host file clobbered: %q %v", got, err)
	}
}

func TestReceiverHostChmodIsAConflict(t *testing.T) { // M3
	root := t.TempDir()
	write(t, filepath.Join(root, "s.sh"), "x", 0o644)
	r, _ := newReceiver(t, root, nil)
	os.Chmod(filepath.Join(root, "s.sh"), 0o755)
	if o, _ := whole(r, "s.sh", 0o644, []byte("y")); o != Conflict {
		t.Fatalf("host chmod since copy-in: %v, want Conflict", o)
	}
}

func TestReceiverDirModeFloor(t *testing.T) { // M1
	root := t.TempDir()
	r, _ := newReceiver(t, root, nil)
	r.Dir("d", 0)
	if fi, err := os.Stat(filepath.Join(root, "d")); err != nil || fi.Mode().Perm()&0o700 != 0o700 {
		t.Fatalf("mode %v %v", fi.Mode().Perm(), err)
	}
	if o, _ := whole(r, "d/f", 0o4755, []byte("x")); o != Written {
		t.Fatalf("file under it: %v", o)
	}
	if fi, _ := os.Stat(filepath.Join(root, "d/f")); fi.Mode()&os.ModeSetuid != 0 {
		t.Fatal("setuid kept")
	}
}
