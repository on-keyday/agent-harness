//go:build windows

package runner

import "os/exec"

// Windows has no process group to signal. A forward helper's own children see
// their stdin close and exit; only the entry itself is killed here.
func ownProcessGroup(*exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) { _ = cmd.Process.Kill() }
