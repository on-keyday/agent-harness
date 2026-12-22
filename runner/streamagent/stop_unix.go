//go:build !windows

package streamagent

import (
	"os/exec"
	"syscall"
)

// stopGracefully makes a cancelled context SIGTERM the agent and SIGKILL it
// only after a grace (the WaitDelay RunClaude sets), instead of exec.CommandContext's bare SIGKILL. claude
// ends the tool processes it started in sessions of their own when it gets a
// signal it can handle, and strands them when it is killed (pillar A spec, F5).
func stopGracefully(cmd *exec.Cmd) {
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
}
