//go:build !windows

package hostspawn

import (
	"os"
	"syscall"

	"github.com/on-keyday/agent-harness/runner/hostcmd"
)

// Default runs argv as a transient user unit when a user manager answers
// (outside the caller's cgroup: a restart of the caller's own unit kills its
// cgroup), else in a session of its own.
func Default(argv []string, logPath, unit string) (func() (int, error), error) {
	if hostcmd.Command("systemctl", "--user", "show-environment").Run() == nil {
		sr := SystemdRunArgv(argv, logPath, unit)
		cmd := hostcmd.Command(sr[0], sr[1:]...)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return func() (int, error) { return ExitCode(cmd.Wait()) }, nil
	}
	return Session(argv, logPath, unit)
}

// Session runs argv in a new session, its output appended to
// logPath, so it outlives the process that started it.
func Session(argv []string, logPath, _ string) (func() (int, error), error) {
	cmd := hostcmd.Command(argv[0], argv[1:]...)
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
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
	return func() (int, error) { return ExitCode(cmd.Wait()) }, nil
}
