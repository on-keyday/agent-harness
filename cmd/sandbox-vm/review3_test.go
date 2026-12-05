//go:build linux

package main

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

func TestRelayFailedDeleteIsNotSynced(t *testing.T) { // review 3, I3
	if os.Getuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	wt := t.TempDir()
	os.WriteFile(filepath.Join(wt, "x"), []byte("x"), 0o644)
	rec, _ := sandboxvm.BuildRecord(wt)
	os.Chmod(wt, 0o555)
	t.Cleanup(func() { os.Chmod(wt, 0o755) })
	c := fakeGuest(t, func(g net.Conn) {
		b, _ := sandboxvm.SyncDelete{Path: "x"}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameSyncDelete, b)
		sandboxvm.WriteFrame(g, sandboxvm.FrameSyncDone, nil)
		e, _ := sandboxvm.Exit{}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameExit, e)
	})
	_, synced, err := relay(c, bytes.NewReader(nil), &bytes.Buffer{}, &bytes.Buffer{}, nil, &sandboxvm.Receiver{Worktree: wt, Record: rec})
	if synced && err == nil {
		t.Fatal("a delete that failed still counts as synced")
	}
}

func TestMkfsInodesFollowEntries(t *testing.T) { // review 3, I5
	if n := inodesFor(150151); n < 150151 {
		t.Fatalf("inodesFor(150151) = %d", n)
	}
	args := mkfsArgs("/src", "/img", 1000)
	if !strings.Contains(strings.Join(args, " "), "-N ") {
		t.Fatalf("mkfs args %v carry no -N", args)
	}
}

// TestRescueBoundedOnASparseFile: a guest-made sparse file must not be
// written out at its apparent size.
func TestRescueBoundedOnASparseFile(t *testing.T) { // review 3, I4
	staticTestBinary(t) // rescue restricts every thread: a cgo-free binary
	for _, tool := range []string{"mkfs.ext4", "debugfs", "e2fsck", "unshare"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool)
		}
	}
	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	os.Mkdir(wt, 0o755)
	os.WriteFile(filepath.Join(wt, "keep"), []byte("k"), 0o644)
	rec, _ := sandboxvm.BuildRecord(wt)
	recPath := filepath.Join(dir, "record.json")
	writeJSON(t, recPath, rec)
	guest := filepath.Join(dir, "guest")
	os.Mkdir(guest, 0o755)
	os.WriteFile(filepath.Join(guest, "keep"), []byte("k"), 0o644)
	os.WriteFile(filepath.Join(guest, "small"), []byte("work"), 0o644)
	f, _ := os.Create(filepath.Join(guest, "huge"))
	f.Truncate(1 << 30)
	f.Close()
	img := filepath.Join(dir, "run", "worktree.ext4")
	os.MkdirAll(filepath.Dir(img), 0o700)
	if out, err := exec.Command("sh", "-c", `truncate -s 256M "$2" && mkfs.ext4 -q -F -d "$1" "$2"`, "sh", guest, img).CombinedOutput(); err != nil {
		t.Fatalf("mkfs: %v %s", err, out)
	}
	out := filepath.Join(dir, "rescue", "t")
	self, _ := os.Executable()
	cmd := exec.Command(self, "rescue", "--disk", img, "--record", recPath, "--worktree", wt, "--out", out, "--limit", "1048576", "--max-file", "1048576")
	cmd.Env = append(os.Environ(), "SANDBOX_VM_TEST_MAIN=1")
	o, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(o), "limit") {
		t.Logf("rescue: %v %s", err, o)
	}
	if got, _ := os.ReadFile(filepath.Join(out, "small")); string(got) != "work" {
		t.Fatalf("small not rescued: %q\n%s", got, o)
	}
	var total int64
	filepath.Walk(filepath.Dir(img), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && p != img {
			total += fi.Size()
		}
		return nil
	})
	if total > 64<<20 {
		t.Fatalf("the rescue left %d bytes in the run dir", total)
	}
}

func writeJSON(t *testing.T, path string, v any) {
	b, err := jsonMarshal(v)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, b, 0o600)
}
