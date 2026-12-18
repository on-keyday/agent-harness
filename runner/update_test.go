package runner

import (
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// runner update, the runner's half (runner-update plan, Task 3).

func updateCfg(t *testing.T) RootsConfig {
	t.Helper()
	c, err := ParseRootsConfig([]byte(`{"roots":[{"path":"/r"}],"update":[
		{"target":"self","argv":["/bin/sh","-c","exit 3"]},
		{"target":"lab-s2","argv":["/bin/echo","lab"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRunUpdateRunsTheConfiguredArgvForTheTarget(t *testing.T) {
	var got []string
	spawn := func(argv []string, logPath, unit string) (func() (int, error), error) {
		got = argv
		return func() (int, error) { return 0, nil }, nil
	}
	ended := runUpdate(updateCfg(t), "lab-s2", "operator", t.TempDir(), spawn, slog.Default())
	if !reflect.DeepEqual(got, []string{"/bin/echo", "lab"}) {
		t.Fatalf("spawned %q, want the file's argv", got)
	}
	if ended.Outcome != protocol.UpdateOutcome_Exited || ended.ExitCode != 0 {
		t.Fatalf("ended %+v", ended)
	}
}

func TestRunUpdateUnknownTargetReportsNotConfigured(t *testing.T) {
	spawned := false
	spawn := func([]string, string, string) (func() (int, error), error) {
		spawned = true
		return nil, nil
	}
	ended := runUpdate(updateCfg(t), "g1", "operator", t.TempDir(), spawn, slog.Default())
	if spawned || ended.Outcome != protocol.UpdateOutcome_NotConfigured || string(ended.Target.Name) != "g1" {
		t.Fatalf("spawned %v, ended %+v", spawned, ended)
	}
}

func TestRunUpdateSpawnFailureIsReported(t *testing.T) {
	spawn := func([]string, string, string) (func() (int, error), error) { return nil, errors.New("no") }
	if ended := runUpdate(updateCfg(t), "self", "operator", t.TempDir(), spawn, slog.Default()); ended.Outcome != protocol.UpdateOutcome_SpawnFailed {
		t.Fatalf("ended %+v", ended)
	}
}

func TestRunUpdateReportsTheExitCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the setsid spawn")
	}
	dir := t.TempDir()
	ended := runUpdate(updateCfg(t), "self", "operator", dir, spawnUpdateSession, slog.Default())
	if ended.Outcome != protocol.UpdateOutcome_Exited || ended.ExitCode != 3 {
		t.Fatalf("ended %+v, want exited 3", ended)
	}
	log, err := os.ReadFile(string(ended.LogPath))
	if err != nil || !strings.Contains(string(log), "run_update self by operator") {
		t.Fatalf("log %q, %v", log, err)
	}
	if filepath.Dir(string(ended.LogPath)) != dir {
		t.Fatalf("log at %s, want under %s", ended.LogPath, dir)
	}
}

// The command outlives the runner: a helper process plays the runner, starts
// the command through the session spawn and exits at once.
func TestUpdateCommandOutlivesTheRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the setsid spawn")
	}
	if os.Getenv("RUNNER_UPDATE_HELPER") != "" {
		_, err := spawnUpdateSession([]string{"/bin/sh", "-c", "sleep 1; touch " + os.Getenv("RUNNER_UPDATE_HELPER")},
			filepath.Join(filepath.Dir(os.Getenv("RUNNER_UPDATE_HELPER")), "log"), "")
		if err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	mark := filepath.Join(t.TempDir(), "done")
	cmd := exec.Command(os.Args[0], "-test.run=^TestUpdateCommandOutlivesTheRunner$")
	cmd.Env = append(os.Environ(), "RUNNER_UPDATE_HELPER="+mark)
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
	got := systemdRunArgv([]string{"/bin/x", "a b"}, "/s/lab-s2.log", "harness-runner-update-lab-s2-7")
	// KillMode=process: what the command detaches (build_and_restart_all.py
	// --stop-first, restart.py's detached restart) outlives its exit; PATH is
	// the runner's, not the user manager's (review findings, 2026-12-19).
	want := []string{"systemd-run", "--user", "--collect", "--quiet", "--wait",
		"--unit=harness-runner-update-lab-s2-7", "--property=KillMode=process", "--setenv=PATH",
		"--property=StandardOutput=append:/s/lab-s2.log",
		"--property=StandardError=append:/s/lab-s2.log",
		"--", "/bin/x", "a b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv\n %q\nwant\n %q", got, want)
	}
	if u := updateUnitName("a b/c", 9); u != "harness-runner-update-a_b_c-9" {
		t.Fatalf("unit name %q", u)
	}
}

// The targets go only toward a server that said it reads them, and only once
// the hello is answered.
func TestTargetsAreSentAfterAnAnswerThatReadsThem(t *testing.T) {
	reg := NewTaskRegistry()
	ms := &mockSender{}
	reg.setSender(ms)
	reg.markHelloSeen(ms)
	if err := reg.SendUpdateTargets([]string{"self"}); err != nil || len(ms.sent) != 0 {
		t.Fatalf("toward a server that does not read them: err %v, sent %d", err, len(ms.sent))
	}
	reg.setServerReadsUpdateTargets(ms)
	if err := reg.SendUpdateTargets([]string{"self", "lab-s2"}); err != nil || len(ms.sent) != 1 {
		t.Fatalf("after: err %v, sent %d", err, len(ms.sent))
	}
	var m protocol.RunnerMessage
	if err := m.DecodeExact(ms.sent[0][1:]); err != nil || m.UpdateTargets() == nil || len(m.UpdateTargets().Targets) != 2 {
		t.Fatalf("decode %+v %v", m.UpdateTargets(), err)
	}
	next := &mockSender{}
	reg.setSender(next) // a reconnect starts unknown
	reg.markHelloSeen(next)
	if err := reg.SendUpdateTargets([]string{"self"}); err != nil || len(next.sent) != 0 {
		t.Fatalf("a new connection before its answer said so: err %v, sent %d", err, len(next.sent))
	}
}

// The watcher sends the targets with every report: after the answer
// (OnConnected) and after each reread.
func TestWatcherReportsTheTargets(t *testing.T) {
	state := NewRootsState(updateCfg(t), 1)
	var sent [][]string
	w := NewRootsWatcher("/nonexistent", state, func(protocol.RunnerConfig) error { return nil }, slog.Default())
	w.SendTargets = func(ts []string) error { sent = append(sent, ts); return nil }
	w.OnConnected()
	if len(sent) != 1 || !reflect.DeepEqual(sent[0], []string{"self", "lab-s2"}) {
		t.Fatalf("sent %q", sent)
	}
}
