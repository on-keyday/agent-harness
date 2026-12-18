package runner

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/harnessdirs"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// runner update, the runner's half (docs/superpowers/specs/2026-12-19-runner-update-design.md
// §4). The server names a target; this runner runs the argv its own roots file
// names for it, never a command from the request.

// updateSpawn starts argv detached from this process, its output appended to
// logPath, under the transient unit name unit where the spawn uses one; wait
// returns the command's exit code.
type updateSpawn func(argv []string, logPath, unit string) (wait func() (int, error), err error)

// spawnUpdate is the platform's spawn; a variable so tests see what it is given.
var spawnUpdate updateSpawn = spawnUpdateDefault

// setServerReadsUpdateTargets records that s's server reads update_targets and
// update_ended, while s is current.
func (r *TaskRegistry) setServerReadsUpdateTargets(s TaskSender) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.sender == s {
		r.readsUpdateTargets = true
	}
	r.mu.Unlock()
}

// sendUpdateMessage sends m once the current connection's hello is answered
// by a server that reads it; toward any other server it sends nothing and
// reports nothing wrong (that server has no use for it).
func (r *TaskRegistry) sendUpdateMessage(m protocol.RunnerMessage) error {
	data, err := m.Append([]byte{byte(appwire.AppKind_RunnerControl)})
	if err != nil {
		return err
	}
	r.mu.Lock()
	sender, ready, reads := r.sender, r.sender != nil && r.sender == r.answered, r.readsUpdateTargets
	r.mu.Unlock()
	if !ready {
		return ErrNoConnection
	}
	if !reads {
		return nil
	}
	return sendControlOn(sender, data)
}

// SendUpdateTargets tells the server which targets this runner's roots file
// can update; the list replaces the last one.
func (r *TaskRegistry) SendUpdateTargets(targets []string) error {
	names := make([]protocol.UpdateTargetName, 0, len(targets))
	for _, t := range targets {
		var n protocol.UpdateTargetName
		n.SetName([]byte(t))
		names = append(names, n)
	}
	var ut protocol.UpdateTargets
	ut.SetTargets(names)
	m := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_UpdateTargets}
	m.SetUpdateTargets(ut)
	return r.sendUpdateMessage(m)
}

// SendUpdateEnded reports an update this runner started.
func (r *TaskRegistry) SendUpdateEnded(e protocol.UpdateEnded) error {
	m := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_UpdateEnded}
	m.SetUpdateEnded(e)
	return r.sendUpdateMessage(m)
}

// handleRunUpdate runs the update a RunUpdateRequest names and reports how it
// ended. It waits for the command, so it runs on its own goroutine.
func (s *Session) handleRunUpdate(req *protocol.RunUpdateRequest) {
	log := s.logger()
	var cfg RootsConfig
	if s.rootsState != nil {
		cfg = s.rootsState.Load()
	}
	dir, err := harnessdirs.State()
	if err != nil {
		log.Error("runner update: no state directory", "err", err)
		dir = ""
	} else {
		dir = filepath.Join(dir, "runner-update")
	}
	ended := runUpdate(cfg, string(req.Target.Name), string(req.By), dir, spawnUpdate, log)
	if err := s.reg.SendUpdateEnded(ended); err != nil {
		log.Warn("runner update: end not reported", "target", string(req.Target.Name), "err", err)
	}
}

// runUpdate runs cfg's argv for target, output to <logDir>/<target>.log, and
// says how it ended.
func runUpdate(cfg RootsConfig, target, by, logDir string, spawn updateSpawn, log *slog.Logger) protocol.UpdateEnded {
	var ended protocol.UpdateEnded
	ended.Target.SetName([]byte(target))
	argv, ok := cfg.UpdateArgv(target)
	if !ok {
		log.Warn("runner update: the roots file names no such target", "target", target, "by", by)
		ended.Outcome = protocol.UpdateOutcome_NotConfigured
		return ended
	}
	logPath := ""
	if logDir != "" {
		if err := os.MkdirAll(logDir, 0o700); err != nil {
			log.Warn("runner update: log directory", "dir", logDir, "err", err)
		} else {
			logPath = filepath.Join(logDir, safeUnitPart(target)+".log")
			if f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
				fmt.Fprintf(f, "== %s run_update %s by %s: %s\n", time.Now().Format(time.RFC3339), target, by, strings.Join(argv, " "))
				f.Close()
			} else {
				log.Warn("runner update: log file", "path", logPath, "err", err)
				logPath = ""
			}
		}
	}
	ended.SetLogPath([]byte(logPath))
	log.Info("runner update: started", "target", target, "by", by, "argv", argv, "log", logPath)
	wait, err := spawn(argv, logPath, updateUnitName(target, time.Now().UnixNano()))
	if err != nil {
		log.Error("runner update: could not start", "target", target, "err", err)
		ended.Outcome = protocol.UpdateOutcome_SpawnFailed
		return ended
	}
	code, err := wait()
	ended.Outcome = protocol.UpdateOutcome_Exited
	ended.ExitCode = int32(code)
	log.Info("runner update: ended", "target", target, "exit", code, "err", err, "log", logPath)
	return ended
}

// updateUnitName is the transient unit an update runs as on Linux.
func updateUnitName(target string, n int64) string {
	return fmt.Sprintf("harness-runner-update-%s-%d", safeUnitPart(target), n)
}

// safeUnitPart keeps a target usable in a unit or file name.
func safeUnitPart(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
}

// systemdRunArgv runs argv as a transient user unit outside this process's
// cgroup, so a restart of the unit the runner runs in does not end it;
// --wait makes systemd-run's exit status the command's. KillMode=process
// leaves what the command detaches running after it exits (the default kills
// the unit's whole cgroup: build_and_restart_all.py --stop-first and
// restart.py's detached restart would die with it), and --setenv=PATH gives
// it the runner's PATH, not the user manager's.
func systemdRunArgv(argv []string, logPath, unit string) []string {
	out := []string{"systemd-run", "--user", "--collect", "--quiet", "--wait", "--unit=" + unit,
		"--property=KillMode=process", "--setenv=PATH"}
	if logPath != "" {
		out = append(out, "--property=StandardOutput=append:"+logPath, "--property=StandardError=append:"+logPath)
	}
	return append(append(out, "--"), argv...)
}

// exitCode is a finished command's exit status.
func exitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var ee interface{ ExitCode() int }
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return -1, err
}
