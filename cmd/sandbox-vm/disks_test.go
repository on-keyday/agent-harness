//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestMakeStateDiskOwner(t *testing.T) {
	for _, tool := range []string{"mkfs.ext4", "debugfs"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	c := testConfig()
	c.RunDir = t.TempDir()
	c.UID, c.GID = os.Getuid(), os.Getgid()
	c.StateDir = filepath.Join(t.TempDir(), "home")
	os.MkdirAll(filepath.Join(c.StateDir, ".claude"), 0o700)
	os.WriteFile(filepath.Join(c.StateDir, ".claude", "settings.json"), []byte("{}"), 0o600)
	img, err := makeStateDisk(c)
	if err != nil {
		t.Fatal(err)
	}
	if img != filepath.Join(c.RunDir, "state.ext4") {
		t.Fatalf("image at %s", img)
	}
	want := "User: " + strconv.Itoa(c.UID)
	for _, p := range []string{"/", "/.claude/settings.json"} {
		out, err := exec.Command("debugfs", "-R", "stat "+p, img).CombinedOutput()
		if err != nil || !strings.Contains(strings.Join(strings.Fields(string(out)), " "), want) {
			t.Fatalf("%s: %v\n%s", p, err, out)
		}
	}
}
