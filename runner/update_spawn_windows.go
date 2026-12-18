//go:build windows

package runner

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/on-keyday/agent-harness/runner/hostcmd"
)

const (
	updateDetachedProcess      = 0x00000008
	updateCreateBreakawayFromJ = 0x01000000
)

func spawnUpdateDefault(argv []string, logPath, unit string) (func() (int, error), error) {
	return spawnUpdateSession(argv, logPath, unit)
}

// spawnUpdateSession runs argv detached from the runner's console and process
// group and, where the job allows it, out of the runner's job, so it outlives
// the runner (build_and_restart_all.py --stop-first stops it).
func spawnUpdateSession(argv []string, logPath, _ string) (func() (int, error), error) {
	start := func(flags uint32) (*exec.Cmd, error) {
		cmd := hostcmd.Command(argv[0], argv[1:]...) // CREATE_NO_WINDOW, as every runner spawn
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.CreationFlags |= flags
		if logPath != "" {
			f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			cmd.Stdout, cmd.Stderr = f, f
		}
		return cmd, cmd.Start()
	}
	base := uint32(syscall.CREATE_NEW_PROCESS_GROUP | updateDetachedProcess)
	cmd, err := start(base | updateCreateBreakawayFromJ)
	if err != nil {
		// A job that does not allow breakaway refuses the flag: start it in
		// the job, where it may end with the runner.
		cmd, err = start(base)
		if err != nil {
			return nil, err
		}
	}
	return func() (int, error) { return exitCode(cmd.Wait()) }, nil
}
