package hostspawn

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The command outlives the runner: a helper process plays the runner (or the server), starts
// the command through the session spawn and exits at once.
func TestCommandOutlivesItsStarter(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the setsid spawn")
	}
	if os.Getenv("HOSTSPAWN_HELPER") != "" {
		_, err := Session([]string{"/bin/sh", "-c", "sleep 1; touch " + os.Getenv("HOSTSPAWN_HELPER")},
			filepath.Join(filepath.Dir(os.Getenv("HOSTSPAWN_HELPER")), "log"), "")
		if err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	mark := filepath.Join(t.TempDir(), "done")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCommandOutlivesItsStarter$")
	cmd.Env = append(os.Environ(), "HOSTSPAWN_HELPER="+mark)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("helper: %v %s", err, out)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(mark); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the command did not finish after the process that started it exited")
}

func TestSystemdRunArgv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("systemd-run: Linux only")
	}
	got := SystemdRunArgv([]string{"/bin/x", "a b"}, "/s/lab-s2.log", "harness-runner-update-lab-s2-7")
	// KillMode=process: what the command detaches (build_and_restart_all.py
	// --stop-first, restart.py's detached restart) outlives its exit; PATH is
	// the runner's, not the user manager's (review findings, 2026-12-19).
	want := []string{"systemd-run", "--user", "--collect", "--quiet", "--wait",
		"--unit=harness-runner-update-lab-s2-7", "--property=KillMode=process", "--setenv=PATH", "--same-dir",
		"--property=StandardOutput=append:/s/lab-s2.log",
		"--property=StandardError=append:/s/lab-s2.log",
		"--", "/bin/x", "a b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv\n %q\nwant\n %q", got, want)
	}
}

func TestUnitPart(t *testing.T) {
	if got := UnitPart("a b/c-d_e"); got != "a_b_c-d_e" {
		t.Fatalf("%q", got)
	}
}

// systemd refuses a relative StandardOutput=append: path ("Path ... is not
// absolute") and systemd-run exits 1 without starting anything: a server
// started with a relative --data-dir ran no server operation. The unit also
// starts in the caller's directory, as Session's child does.
func TestSystemdRunArgvIsRelativeToTheCaller(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	got := strings.Join(SystemdRunArgv([]string{"/bin/true"}, "data/maintenance/update.log", "u"), " ")
	want := "append:" + filepath.Join(dir, "data/maintenance/update.log")
	if !strings.Contains(got, "StandardOutput="+want) || !strings.Contains(got, "StandardError="+want) {
		t.Errorf("log path not made absolute (want %s): %s", want, got)
	}
	if !strings.Contains(got, " --same-dir ") {
		t.Errorf("no --same-dir: %s", got)
	}
}
