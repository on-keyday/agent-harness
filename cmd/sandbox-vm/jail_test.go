//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/internal/landlock"
)

func TestJailArgsParse(t *testing.T) {
	s, err := parseJail([]string{"--root", "/tmp/r", "--bind", "/a:/x", "--bind", "/b:/y:ro", "--dev", "/dev/kvm:/dev/kvm",
		"--resolv", "10.0.2.2", "--", "/firecracker", "--no-api"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Root != "/tmp/r" || len(s.Binds) != 3 || !s.Binds[1].ReadOnly || !s.Binds[2].Dev || s.Resolv != "10.0.2.2" ||
		strings.Join(s.Argv, " ") != "/firecracker --no-api" {
		t.Fatalf("spec %+v", s)
	}
	for _, bad := range [][]string{
		{"--root", "rel", "--", "/p"},
		{"--root", "/r", "--bind", "a:/x", "--", "/p"},
		{"--root", "/r", "--bind", "/a:/x:/y:ro", "--", "/p"},
		{"--root", "/r", "--bind", "/a:x", "--", "/p"},
		{"--root", "/r"},
		{"--root", "/r", "--resolv", "not-an-ip", "--", "/p"},
	} {
		if _, err := parseJail(bad); err == nil {
			t.Errorf("parseJail(%q) accepted", bad)
		}
	}
}

func TestLandlockBlocksOutsideReads(t *testing.T) {
	if landlock.ABI() < 1 {
		t.Skip("no Landlock")
	}
	inside, outside := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(inside, "ok"), []byte("in"), 0o644)
	os.WriteFile(filepath.Join(outside, "secret"), []byte("out"), 0o644)
	self, _ := os.Executable()
	cmd := exec.Command(self, "-test.run=TestLandlockChild")
	cmd.Env = append(os.Environ(), "LANDLOCK_CHILD_IN="+inside, "LANDLOCK_CHILD_OUT="+outside)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
}

// TestLandlockChild runs only as the child of TestLandlockBlocksOutsideReads:
// it restricts itself to read-only access under one directory.
func TestLandlockChild(t *testing.T) {
	in, out := os.Getenv("LANDLOCK_CHILD_IN"), os.Getenv("LANDLOCK_CHILD_OUT")
	if in == "" {
		t.Skip("child only")
	}
	runtime.LockOSThread() // the restriction is the calling thread's
	if err := landlock.RestrictThread([]landlock.Rule{{Path: in, Access: landlock.Read}}, landlock.HandledFS(landlock.ABI()), landlock.Scoped(landlock.ABI())); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(filepath.Join(in, "ok")); err != nil {
		t.Fatalf("read inside: %v", err)
	}
	if _, err := os.ReadFile(filepath.Join(out, "secret")); err == nil {
		t.Fatal("read outside succeeded")
	}
	if err := os.WriteFile(filepath.Join(in, "w"), nil, 0o644); err == nil {
		t.Fatal("write inside a read-only rule succeeded")
	}
}
