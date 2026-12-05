//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// extractImage makes an image of tree beside a run dir and runs
// `sandbox-vm extract` on it.
func extractImage(t *testing.T, tree string, extra ...string) (out string, output []byte, err error) {
	t.Helper()
	staticTestBinary(t) // extract restricts every thread: a cgo-free binary
	for _, tool := range []string{"mkfs.ext4", "debugfs", "e2fsck", "dumpe2fs"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool)
		}
	}
	dir := t.TempDir()
	img := filepath.Join(dir, "run", "state.ext4")
	os.MkdirAll(filepath.Dir(img), 0o700)
	if o, err := exec.Command("sh", "-c", `truncate -s 64M "$2" && mkfs.ext4 -q -F -d "$1" "$2"`, "sh", tree, img).CombinedOutput(); err != nil {
		t.Fatalf("mkfs: %v %s", err, o)
	}
	out = filepath.Join(dir, "run", "state-tree")
	self, _ := os.Executable()
	cmd := exec.Command(self, append([]string{"extract", "--disk", img, "--out", out}, extra...)...)
	cmd.Env = append(os.Environ(), "SANDBOX_VM_TEST_MAIN=1")
	output, err = cmd.CombinedOutput()
	return out, output, err
}

func TestExtractTree(t *testing.T) {
	tree := t.TempDir()
	os.MkdirAll(filepath.Join(tree, ".claude", "projects", "p"), 0o700)
	os.WriteFile(filepath.Join(tree, ".claude", "projects", "p", "s.jsonl"), []byte("{}\n"), 0o600)
	os.Symlink("projects", filepath.Join(tree, ".claude", "link"))
	out, o, err := extractImage(t, tree)
	if err != nil {
		t.Fatalf("extract: %v\n%s", err, o)
	}
	if b, err := os.ReadFile(filepath.Join(out, ".claude", "projects", "p", "s.jsonl")); err != nil || string(b) != "{}\n" {
		t.Fatalf("file: %q %v", b, err)
	}
	if l, err := os.Readlink(filepath.Join(out, ".claude", "link")); err != nil || l != "projects" {
		t.Fatalf("link: %q %v", l, err)
	}
}

func TestExtractSkipsOversize(t *testing.T) {
	tree := t.TempDir()
	os.WriteFile(filepath.Join(tree, "small"), []byte("s"), 0o600)
	os.WriteFile(filepath.Join(tree, "big"), make([]byte, 20000), 0o600)
	out, o, err := extractImage(t, tree, "--max-file", "8192")
	if err != nil {
		t.Fatalf("extract: %v\n%s", err, o)
	}
	if _, err := os.Stat(filepath.Join(out, "big")); !os.IsNotExist(err) {
		t.Fatalf("a cut file was kept: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "skipped.txt")); !strings.Contains(string(b), "big") {
		t.Fatalf("skipped.txt: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "small")); string(b) != "s" {
		t.Fatalf("small: %q", b)
	}
}

func TestExtractRefusesExistingOut(t *testing.T) {
	tree := t.TempDir()
	os.WriteFile(filepath.Join(tree, "a"), []byte("a"), 0o600)
	staticTestBinary(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "exists")
	os.Mkdir(out, 0o700)
	self, _ := os.Executable()
	cmd := exec.Command(self, "extract", "--disk", filepath.Join(dir, "x.ext4"), "--out", out)
	cmd.Env = append(os.Environ(), "SANDBOX_VM_TEST_MAIN=1")
	if o, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("extract into an existing directory succeeded: %s", o)
	}
}
