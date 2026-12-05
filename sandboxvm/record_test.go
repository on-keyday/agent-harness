//go:build unix

package sandboxvm

import (
	"net"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

func TestBuildRecordSkipsSpecialFiles(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a.txt"), "a", 0o644)
	write(t, filepath.Join(root, ".git"), "gitdir: /elsewhere\n", 0o644)
	write(t, filepath.Join(root, "sub", ".git", "config"), "x", 0o644)
	if err := syscall.Mkfifo(filepath.Join(root, "fifo"), 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(root, "sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Symlink("a.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	rec, err := BuildRecord(root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for p := range rec {
		got = append(got, p)
	}
	sort.Strings(got)
	if want := []string{"a.txt", "link"}; !equal(got, want) {
		t.Fatalf("record paths = %v, want %v", got, want)
	}
	if rec["link"].Link != "a.txt" || rec["a.txt"].SHA256 == "" {
		t.Fatalf("entries = %+v", rec)
	}
	if rec["a.txt"].MtimeNs%int64(time.Second) != 0 {
		t.Fatalf("mtime not truncated to the second: %d", rec["a.txt"].MtimeNs)
	}
}

func TestChangedPaths(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"keep", "mod", "del", "chmod"} {
		write(t, filepath.Join(root, n), n, 0o644)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, n := range []string{"keep", "mod", "del", "chmod"} {
		if err := os.Chtimes(filepath.Join(root, n), old, old); err != nil {
			t.Fatal(err)
		}
	}
	rec, err := BuildRecord(root)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "mod"), "modified", 0o644)
	write(t, filepath.Join(root, "new"), "n", 0o644)
	if err := os.Remove(filepath.Join(root, "del")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "chmod"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	changed, deleted, err := ChangedPaths(root, rec)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(changed)
	if want := []string{"chmod", "emptydir", "mod", "new"}; !equal(changed, want) {
		t.Fatalf("changed = %v, want %v", changed, want)
	}
	if want := []string{"del"}; !equal(deleted, want) {
		t.Fatalf("deleted = %v, want %v", deleted, want)
	}
}

func equal(a, b []string) bool {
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

func TestRecordNote(t *testing.T) {
	root := t.TempDir()
	rec := Record{}
	os.WriteFile(filepath.Join(root, "f"), []byte("abc"), 0o640)
	if err := rec.Note(root, "f"); err != nil {
		t.Fatal(err)
	}
	if e, ok := rec["f"]; !ok || e.Size != 3 || e.Mode != 0o640 {
		t.Fatalf("entry %+v %v", e, ok)
	}
	os.Remove(filepath.Join(root, "f"))
	if err := rec.Note(root, "f"); err != nil {
		t.Fatal(err)
	}
	if _, ok := rec["f"]; ok {
		t.Fatal("a removed path is still recorded")
	}
}

// Final review of stage 3, I-3: a same-size rewrite that keeps its mtime
// (npm's fixed 1985 mtime, cp -p, tar x) still shows once the guest noted
// the path, by its ctime; the copy-in record carries none.
func TestChangedPathsCtimeAfterNote(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "package.json")
	os.WriteFile(p, []byte("1.0.0"), 0o644)
	fixed := time.Date(1985, 10, 26, 8, 15, 0, 0, time.UTC)
	os.Chtimes(p, fixed, fixed)
	base, _ := BuildRecord(root)
	if base["package.json"].CtimeNs != 0 {
		t.Fatal("the copy-in record carries a ctime")
	}
	rec := Record{}
	rec.Note(root, "package.json")
	time.Sleep(20 * time.Millisecond)
	os.WriteFile(p, []byte("1.0.1"), 0o644)
	os.Chtimes(p, fixed, fixed)
	changed, _, err := ChangedPaths(root, rec)
	if err != nil || len(changed) != 1 {
		t.Fatalf("changed %v %v", changed, err)
	}
}
