//go:build unix

package sandboxvm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rescueFixture: a host worktree recorded at copy-in, and a guest tree (what
// debugfs rdump gives) that starts as a copy of it.
func rescueFixture(t *testing.T) (host, guest string, rec Record) {
	t.Helper()
	host, guest = t.TempDir(), t.TempDir()
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, root := range []string{host, guest} {
		write(t, filepath.Join(root, "keep"), "k", 0o644)
		write(t, filepath.Join(root, "gone"), "g", 0o644)
		write(t, filepath.Join(root, "sub/edit"), "e", 0o644)
		for _, p := range []string{"keep", "gone", "sub/edit"} {
			os.Chtimes(filepath.Join(root, p), old, old)
		}
	}
	rec, err := BuildRecord(host)
	if err != nil {
		t.Fatal(err)
	}
	return host, guest, rec
}

func TestRescueOnlyWhatDidNotArrive(t *testing.T) {
	host, guest, rec := rescueFixture(t)
	write(t, filepath.Join(guest, "sub/edit"), "edited in guest", 0o644)
	write(t, filepath.Join(guest, "new1"), "n1", 0o644)
	write(t, filepath.Join(guest, "new2"), "n2", 0o644)
	os.Remove(filepath.Join(guest, "gone"))
	write(t, filepath.Join(host, "new1"), "n1", 0o644) // already synced before the cancel
	out := filepath.Join(t.TempDir(), "rescue")
	n, err := Rescue(guest, host, rec, out, nil, 1<<30, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(out, "sub/edit")); string(got) != "edited in guest" {
		t.Fatalf("sub/edit = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(out, "new2")); string(got) != "n2" {
		t.Fatalf("new2 = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(out, "new1")); err == nil {
		t.Fatal("new1 already on the host was rescued again")
	}
	if got, _ := os.ReadFile(filepath.Join(out, "deleted.txt")); strings.TrimSpace(string(got)) != "gone" {
		t.Fatalf("deleted.txt = %q", got)
	}
	if n != 3 {
		t.Fatalf("n = %d, want 3 (sub/edit, new2, gone)", n)
	}
}

func TestRescueWorktreeGone(t *testing.T) {
	host, guest, rec := rescueFixture(t)
	write(t, filepath.Join(guest, "new"), "n", 0o644)
	os.RemoveAll(host)
	out := filepath.Join(t.TempDir(), "rescue")
	n, err := Rescue(guest, host, rec, out, nil, 1<<30, 0)
	if err != nil || n != 1 {
		t.Fatalf("n %d err %v", n, err)
	}
	if got, _ := os.ReadFile(filepath.Join(out, "new")); string(got) != "n" {
		t.Fatalf("new = %q", got)
	}
}

func TestRescueNothingMakesNoDir(t *testing.T) {
	host, guest, rec := rescueFixture(t)
	os.Mkdir(filepath.Join(guest, "lost+found"), 0o700) // mkfs.ext4's, if the guest's removal never reached the disk
	out := filepath.Join(t.TempDir(), "rescue")
	n, err := Rescue(guest, host, rec, out, nil, 1<<30, 0)
	if err != nil || n != 0 {
		t.Fatalf("n %d err %v", n, err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("rescue dir made for nothing: %v", err)
	}
}

func TestRescueRefusesEscapes(t *testing.T) {
	host, guest, rec := rescueFixture(t)
	outside := t.TempDir()
	write(t, filepath.Join(outside, "secret"), "s", 0o644)
	os.Symlink(outside, filepath.Join(guest, "evil"))
	os.Symlink("/etc/passwd", filepath.Join(guest, "abs"))
	os.Symlink("keep", filepath.Join(guest, "fine"))
	write(t, filepath.Join(guest, ".git/hooks/post-checkout"), "x", 0o755)
	out := filepath.Join(t.TempDir(), "rescue")
	if _, err := Rescue(guest, host, rec, out, nil, 1<<30, 0); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"evil", "abs", "evil/secret", ".git"} {
		if _, err := os.Lstat(filepath.Join(out, p)); err == nil {
			t.Errorf("%s was rescued", p)
		}
	}
	if target, err := os.Readlink(filepath.Join(out, "fine")); err != nil || target != "keep" {
		t.Errorf("an inside link was not rescued: %q %v", target, err)
	}
}

func TestRescueSkipsWhatIsOverTheLimit(t *testing.T) {
	host, guest, rec := rescueFixture(t)
	write(t, filepath.Join(guest, "a-big"), strings.Repeat("x", 100), 0o644)
	write(t, filepath.Join(guest, "b-small"), "s", 0o644)
	out := filepath.Join(t.TempDir(), "rescue")
	n, err := Rescue(guest, host, rec, out, nil, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("n = %d, want 2 (b-small kept, a-big listed)", n)
	}
	if got, _ := os.ReadFile(filepath.Join(out, "b-small")); string(got) != "s" {
		t.Fatalf("b-small = %q", got)
	}
	if note, _ := os.ReadFile(filepath.Join(out, "skipped.txt")); !strings.Contains(string(note), "a-big") {
		t.Fatalf("skipped.txt = %q", note)
	}
}
