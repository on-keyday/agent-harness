//go:build !windows

package runner

import (
	"os"
	"os/exec"
	"syscall"
)

// spawnUpdateDefault runs the update as a transient user unit when a user
// manager answers (outside the runner's cgroup: a restart of the runner's own
// unit kills its cgroup), else in a session of its own.
func spawnUpdateDefault(argv []string, logPath, unit string) (func() (int, error), error) {
	if exec.Command("systemctl", "--user", "show-environment").Run() == nil {
		cmd := exec.Command(systemdRunArgv(argv, logPath, unit)[0], systemdRunArgv(argv, logPath, unit)[1:]...)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return func() (int, error) { return exitCode(cmd.Wait()) }, nil
	}
	return spawnUpdateSession(argv, logPath, unit)
}

// spawnUpdateSession runs argv in a new session, its output appended to
// logPath, so it outlives the process that started it.
func spawnUpdateSession(argv []string, logPath, _ string) (func() (int, error), error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if logPath != "" {
		f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return nil, err
		}
		defer f.Close() // the child holds its own descriptor
		cmd.Stdout, cmd.Stderr = f, f
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() (int, error) { return exitCode(cmd.Wait()) }, nil
}
