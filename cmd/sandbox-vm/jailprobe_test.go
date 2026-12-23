//go:build linux

package main

import (
	"debug/elf"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/on-keyday/agent-harness/internal/landlock"
)

// jailProbe runs inside `sandbox-vm jail` (the test binary as /probe, with
// SANDBOX_VM_TEST_PROBE=1) and tries what a compromised jailed program would:
// leave the chroot, connect to a unix socket outside, signal a host process.
// It prints one "name=result" line each.
func jailProbe() {
	// 1. the classic chroot escape: needs CAP_SYS_CHROOT.
	esc := "blocked"
	if err := unix.Chroot("/probe-dir"); err == nil {
		for i := 0; i < 64; i++ {
			unix.Chdir("..")
		}
		if unix.Chroot(".") == nil {
			if _, err := os.Stat(os.Getenv("PROBE_OUTSIDE")); err == nil {
				esc = "escaped"
			}
		}
	}
	fmt.Println("chroot_escape=" + esc)
	// 2. a unix socket created outside the jail, by its host path.
	sock := "blocked"
	if c, err := net.Dial("unix", os.Getenv("PROBE_SOCKET")); err == nil {
		c.Close()
		sock = "connected"
	}
	fmt.Println("outside_socket=" + sock)
	// 3. a host process of the same user.
	sig := "blocked"
	if pid, _ := strconv.Atoi(os.Getenv("PROBE_PID")); pid > 0 && unix.Kill(pid, 0) == nil {
		sig = "reachable"
	}
	fmt.Println("signal_host=" + sig)
	// 4. capabilities left.
	var hdr = unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	unix.Capget(&hdr, &data[0])
	fmt.Printf("caps_effective=%x%x\n", data[1].Effective, data[0].Effective)
	os.Exit(0)
}

func staticTestBinary(t *testing.T) string {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f, err := elf.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			t.Skip("a dynamically linked test binary cannot run in the jail; make test runs this with CGO_ENABLED=0")
		}
	}
	return self
}

func TestJailHoldsAgainstAProbe(t *testing.T) {
	self := staticTestBinary(t)
	if landlock.ABI() < 1 {
		t.Skip("no Landlock")
	}
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside-marker")
	os.WriteFile(outside, []byte("x"), 0o644)
	ln, err := net.Listen("unix", filepath.Join(dir, "host.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sleeper := exec.Command("sleep", "30")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer sleeper.Process.Kill()
	probeDir := t.TempDir()
	root := filepath.Join(t.TempDir(), "root")
	os.Mkdir(root, 0o700)
	cmd := exec.Command("unshare", "--user", "--map-root-user", "--mount", "--pid", "--fork", "--kill-child",
		"--propagation", "private", self, "jail", "--root", root,
		"--bind", self+":/probe:ro", "--bind", probeDir+":/probe-dir:ro", "--", "/probe")
	cmd.Env = append(os.Environ(), "SANDBOX_VM_TEST_MAIN=1", "SANDBOX_VM_TEST_PROBE=1",
		"PROBE_OUTSIDE="+outside, "PROBE_SOCKET="+filepath.Join(dir, "host.sock"),
		"PROBE_PID="+strconv.Itoa(sleeper.Process.Pid))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("jail: %v\n%s", err, out)
	}
	got := string(out)
	for _, want := range []string{"chroot_escape=blocked", "outside_socket=blocked", "signal_host=blocked", "caps_effective=00"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %s:\n%s", want, got)
		}
	}
	_ = syscall.Getpid
}
