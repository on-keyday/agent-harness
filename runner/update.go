package runner

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/harnessdirs"
	"github.com/on-keyday/agent-harness/runner/hostspawn"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// runner update, the runner's half (docs/superpowers/specs/2026-12-19-runner-update-design.md
// §4). The server names a target; this runner runs the argv its own roots file
// names for it, never a command from the request.

// spawnUpdate is the platform's detached spawn; a variable so tests see what
// it is given.
var spawnUpdate hostspawn.Spawn = hostspawn.Default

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

// setServerReadsMaintenanceTargets records that s's server reads
// maintenance_targets and maintenance_ended, while s is current.
func (r *TaskRegistry) setServerReadsMaintenanceTargets(s TaskSender) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.sender == s {
		r.readsMaintenanceTargets = true
	}
	r.mu.Unlock()
}

// setServerReadsHostTmp records that s's server reads HostStats.tmp_present,
// while s is current.
func (r *TaskRegistry) setServerReadsHostTmp(s TaskSender) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.sender == s {
		r.readsHostTmp = true
	}
	r.mu.Unlock()
}

// setServerReadsTaskExecPlace records that s's server reads
// RunnerMessageType.task_exec_place, while s is current.
func (r *TaskRegistry) setServerReadsTaskExecPlace(s TaskSender) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.sender == s {
		r.readsTaskExecPlace = true
	}
	r.mu.Unlock()
}

// setServerReadsTaskUsage records that s's server reads
// RunnerMessageType.task_usage, while s is current.
func (r *TaskRegistry) setServerReadsTaskUsage(s TaskSender) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.sender == s {
		r.readsTaskUsage = true
	}
	r.mu.Unlock()
}

// serverReadsTaskExecPlace reports whether the current connection's server
// said it reads a TaskExecPlace. A task starts only after the hello is
// answered, so there is no "not yet known" to wait out here.
func (r *TaskRegistry) serverReadsTaskExecPlace() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.readsTaskExecPlace
}

// serverReads is what the current connection's server said it reads, once
// its hello is answered; ready false before that.
func (r *TaskRegistry) serverReads() (sender TaskSender, ready, update, maintenance bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sender, r.sender != nil && r.sender == r.answered, r.readsUpdateTargets, r.readsMaintenanceTargets
}

// sendUpdateMessage sends m once the current connection's hello is answered,
// when reads (given what the server said it reads) is true; toward any other
// server it sends nothing and reports nothing wrong (that server has no use
// for it).
func (r *TaskRegistry) sendUpdateMessage(m protocol.RunnerMessage, reads func(update, maintenance bool) bool) error {
	data, err := m.Append([]byte{byte(appwire.AppKind_RunnerControl)})
	if err != nil {
		return err
	}
	sender, ready, update, maintenance := r.serverReads()
	if !ready {
		return ErrNoConnection
	}
	if !reads(update, maintenance) {
		return nil
	}
	return sendControlOn(sender, data)
}

func readsUpdate(update, _ bool) bool           { return update }
func readsMaintenance(_, maintenance bool) bool { return maintenance }

// SendMaintenanceTargets tells the server the roots file's entries, replacing
// the last list: as maintenance_targets to a server that reads it, else as
// update_targets with the "update" targets only (a server from before
// maintenance operations), else nothing.
func (r *TaskRegistry) SendMaintenanceTargets(entries []UpdateEntry) error {
	_, ready, update, maintenance := r.serverReads()
	if !ready {
		return ErrNoConnection
	}
	if !maintenance {
		if !update {
			return nil
		}
		var targets []string
		for _, e := range entries {
			if e.Name == protocol.DefaultMaintenanceName {
				targets = append(targets, e.Target)
			}
		}
		return r.SendUpdateTargets(targets)
	}
	list := make([]protocol.MaintenanceTarget, 0, len(entries))
	for _, e := range entries {
		var mt protocol.MaintenanceTarget
		mt.Target.SetName([]byte(e.Target))
		mt.Op.Name.SetName([]byte(e.Name))
		mt.Op.SetRestarts(e.Restarts)
		list = append(list, mt)
	}
	var mts protocol.MaintenanceTargets
	mts.SetEntries(list)
	m := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_MaintenanceTargets}
	m.SetMaintenanceTargets(mts)
	return r.sendUpdateMessage(m, readsMaintenance)
}

// SendMaintenanceEnded reports an operation this runner started.
func (r *TaskRegistry) SendMaintenanceEnded(e protocol.MaintenanceEnded) error {
	m := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_MaintenanceEnded}
	m.SetMaintenanceEnded(e)
	return r.sendUpdateMessage(m, readsMaintenance)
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
	return r.sendUpdateMessage(m, readsUpdate)
}

// SendUpdateEnded reports an update this runner started.
func (r *TaskRegistry) SendUpdateEnded(e protocol.UpdateEnded) error {
	m := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_UpdateEnded}
	m.SetUpdateEnded(e)
	return r.sendUpdateMessage(m, readsUpdate)
}

// maintenanceLogDir is <state>/harness/runner-update, "" when there is no
// state directory (the command then runs without a log file).
func (s *Session) maintenanceLogDir() string {
	dir, err := harnessdirs.State()
	if err != nil {
		s.logger().Error("runner maintenance: no state directory", "err", err)
		return ""
	}
	return filepath.Join(dir, "runner-update")
}

func (s *Session) rootsConfig() RootsConfig {
	if s.rootsState != nil {
		return s.rootsState.Load()
	}
	return RootsConfig{}
}

// handleRunUpdate runs the update a RunUpdateRequest names (a server from
// before maintenance operations: the operation "update") and reports how it
// ended. It waits for the command, so it runs on its own goroutine.
func (s *Session) handleRunUpdate(req *protocol.RunUpdateRequest) {
	ended := runUpdate(s.rootsConfig(), string(req.Target.Name), string(req.By), s.maintenanceLogDir(), spawnUpdate, s.logger())
	if err := s.reg.SendUpdateEnded(ended); err != nil {
		s.logger().Warn("runner update: end not reported", "target", string(req.Target.Name), "err", err)
	}
}

// handleRunMaintenance runs the operation a RunMaintenanceRequest names and
// reports how it ended, on its own goroutine as handleRunUpdate.
func (s *Session) handleRunMaintenance(req *protocol.RunMaintenanceRequest) {
	ended := runMaintenance(s.rootsConfig(), string(req.Target.Name), string(req.Name.Name), string(req.By),
		s.maintenanceLogDir(), spawnUpdate, s.logger())
	if err := s.reg.SendMaintenanceEnded(ended); err != nil {
		s.logger().Warn("runner maintenance: end not reported", "target", string(req.Target.Name),
			"name", string(req.Name.Name), "err", err)
	}
}

// opRun is how one operation ran: outcome, exit code, log path.
type opRun struct {
	outcome protocol.UpdateOutcome
	exit    int32
	logPath string
}

// runOp runs cfg's argv for (target, name), its output appended to logName in
// logDir after a header line naming verb, and says how it ended.
func runOp(cfg RootsConfig, target, name, by, logDir, logName, header, unit string, spawn hostspawn.Spawn, log *slog.Logger) opRun {
	argv, ok := cfg.MaintenanceArgv(target, name)
	if !ok {
		log.Warn("runner maintenance: the roots file names no such operation", "target", target, "name", name, "by", by)
		return opRun{outcome: protocol.UpdateOutcome_NotConfigured}
	}
	logPath := ""
	if logDir != "" {
		if err := os.MkdirAll(logDir, 0o700); err != nil {
			log.Warn("runner maintenance: log directory", "dir", logDir, "err", err)
		} else {
			logPath = filepath.Join(logDir, logName)
			if f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
				fmt.Fprintf(f, "== %s %s by %s: %s\n", time.Now().Format(time.RFC3339), header, by, strings.Join(argv, " "))
				f.Close()
			} else {
				log.Warn("runner maintenance: log file", "path", logPath, "err", err)
				logPath = ""
			}
		}
	}
	log.Info("runner maintenance: started", "target", target, "name", name, "by", by, "argv", argv, "log", logPath)
	wait, err := spawn(argv, logPath, unit)
	if err != nil {
		log.Error("runner maintenance: could not start", "target", target, "name", name, "err", err)
		return opRun{outcome: protocol.UpdateOutcome_SpawnFailed, logPath: logPath}
	}
	code, err := wait()
	log.Info("runner maintenance: ended", "target", target, "name", name, "exit", code, "err", err, "log", logPath)
	return opRun{outcome: protocol.UpdateOutcome_Exited, exit: int32(code), logPath: logPath}
}

// runUpdate runs cfg's "update" for target, output to <logDir>/<target>.log.
func runUpdate(cfg RootsConfig, target, by, logDir string, spawn hostspawn.Spawn, log *slog.Logger) protocol.UpdateEnded {
	r := runOp(cfg, target, protocol.DefaultMaintenanceName, by, logDir, hostspawn.UnitPart(target)+".log",
		"run_update "+target, updateUnitName(target, time.Now().UnixNano()), spawn, log)
	var ended protocol.UpdateEnded
	ended.Target.SetName([]byte(target))
	ended.Outcome, ended.ExitCode = r.outcome, r.exit
	ended.SetLogPath([]byte(r.logPath))
	return ended
}

// runMaintenance runs cfg's operation name for target. "update" keeps
// <target>.log, so the log an operator already reads stays where it was;
// another name writes <target>-<name>.log.
func runMaintenance(cfg RootsConfig, target, name, by, logDir string, spawn hostspawn.Spawn, log *slog.Logger) protocol.MaintenanceEnded {
	logName := hostspawn.UnitPart(target) + ".log"
	if name != protocol.DefaultMaintenanceName {
		logName = hostspawn.UnitPart(target) + "-" + hostspawn.UnitPart(name) + ".log"
	}
	unit := fmt.Sprintf("harness-runner-maint-%s-%s-%d", hostspawn.UnitPart(target), hostspawn.UnitPart(name), time.Now().UnixNano())
	r := runOp(cfg, target, name, by, logDir, logName, "run_maintenance "+target+" "+name, unit, spawn, log)
	var ended protocol.MaintenanceEnded
	ended.Target.SetName([]byte(target))
	ended.Name.SetName([]byte(name))
	ended.Outcome, ended.ExitCode = r.outcome, r.exit
	ended.SetLogPath([]byte(r.logPath))
	return ended
}

// updateUnitName is the transient unit an update runs as on Linux.
func updateUnitName(target string, n int64) string {
	return fmt.Sprintf("harness-runner-update-%s-%d", hostspawn.UnitPart(target), n)
}
