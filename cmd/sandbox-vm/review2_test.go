//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRootfsSweepsAnInterruptedBuild(t *testing.T) { // I4
	stubTools(t)
	cache := t.TempDir()
	os.MkdirAll(filepath.Join(cache, "stage-123/sbin"), 0o755)
	os.WriteFile(filepath.Join(cache, "rootfs-0123456789ab-000000000000.ext4.tmp"), []byte("half"), 0o600)
	initBin := filepath.Join(t.TempDir(), "init")
	os.WriteFile(initBin, []byte("init"), 0o755)
	self, _ := os.Executable()
	cmd := exec.Command(self, "rootfs", "--image", "sha256:0123456789abcdef0123", "--init", initBin, "--cache", cache)
	cmd.Env = append(os.Environ(), "SANDBOX_VM_TEST_MAIN=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, p := range []string{"stage-123", "rootfs-0123456789ab-000000000000.ext4.tmp"} {
		if _, err := os.Lstat(filepath.Join(cache, p)); err == nil {
			t.Errorf("%s left behind", p)
		}
	}
}
