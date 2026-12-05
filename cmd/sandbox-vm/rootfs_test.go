//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRootfsName(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	os.WriteFile(a, []byte("init-a"), 0o755)
	os.WriteFile(b, []byte("init-b"), 0o755)
	n1, err := rootfsName("sha256:0123456789abcdef0123", a)
	if err != nil {
		t.Fatal(err)
	}
	n2, _ := rootfsName("sha256:0123456789abcdef0123", a)
	n3, _ := rootfsName("sha256:fedcba9876543210ffff", a)
	n4, _ := rootfsName("sha256:0123456789abcdef0123", b)
	if n1 != n2 || n1 == n3 || n1 == n4 {
		t.Fatalf("names %q %q %q %q", n1, n2, n3, n4)
	}
	if !strings.HasPrefix(n1, "rootfs-0123456789ab-") || !strings.HasSuffix(n1, ".ext4") {
		t.Fatalf("name %q", n1)
	}
}

// stubTools puts podman / mkfs.ext4 stand-ins first on PATH; every mkfs call
// appends a line to the returned log.
func stubTools(t *testing.T) (string, string) {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "calls")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("podman", `case "$1" in
create) echo cid123 ;;
export) d=$(mktemp -d); mkdir -p "$d/sbin" "$d/bin"; echo x > "$d/bin/sh"; tar -C "$d" -cf - . ; rm -rf "$d" ;;
rm) ;;
ps) ;;
unshare) shift; exec "$@" ;;
*) echo "podman stub: $*" >&2; exit 1 ;;
esac
`)
	write("mkfs.ext4", `echo mkfs >> "`+log+`"; sleep 0.3; for a; do last=$a; done; echo image > "$last"
`)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return bin, log
}

func TestRootfsConcurrentBuildersShareOneImage(t *testing.T) {
	_, log := stubTools(t)
	cache := t.TempDir()
	initBin := filepath.Join(t.TempDir(), "init")
	os.WriteFile(initBin, []byte("init"), 0o755)
	self, _ := os.Executable()
	var wg sync.WaitGroup
	outs := make([]string, 2)
	for i := range outs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cmd := exec.Command(self, "rootfs", "--image", "sha256:0123456789abcdef0123", "--init", initBin, "--cache", cache)
			cmd.Env = append(os.Environ(), "SANDBOX_VM_TEST_MAIN=1")
			out, err := cmd.Output()
			if err != nil {
				t.Errorf("rootfs %d: %v", i, err)
			}
			outs[i] = strings.TrimSpace(string(out))
		}(i)
	}
	wg.Wait()
	if outs[0] == "" || outs[0] != outs[1] {
		t.Fatalf("paths %q %q", outs[0], outs[1])
	}
	calls, _ := os.ReadFile(log)
	if n := strings.Count(string(calls), "mkfs"); n != 1 {
		t.Fatalf("mkfs ran %d times, want 1", n)
	}
	entries, _ := os.ReadDir(cache)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") || strings.HasPrefix(e.Name(), "stage") {
			t.Fatalf("leftover %s", e.Name())
		}
	}
}
