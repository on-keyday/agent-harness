//go:build !js

package cli

import (
	"io"
	"os"

	"github.com/on-keyday/agent-harness/vtgrid"
	agentexec "github.com/on-keyday/objtrsf/exec"
	"golang.org/x/term"
)

// RemoteShell hands this process's terminal to stream, the one way every
// attach and open does it. render draws the session through a local terminal
// model (vtgrid.Mirror) instead of splicing its output raw, for a terminal that
// mis-draws an app's relative updates
// (docs/superpowers/specs/2026-12-19-rendered-attach-design.md); input, raw
// mode, the window size, the detach key and the reset on the way out are the
// same either way.
func RemoteShell(stream *agentexec.CommandExecutionStream, render bool) error {
	if !render {
		return stream.RemoteShell()
	}
	return stream.RemoteShellWith(agentexec.ShellOptions{Output: func(stdout io.Writer) io.Writer {
		return vtgrid.NewMirror(stdout, vtgrid.MirrorOptions{
			TermSize: func() (int, int, bool) {
				c, r, err := term.GetSize(int(os.Stdout.Fd()))
				return c, r, err == nil
			},
			// Told only to a view attach (the control client owns the size).
			SessionSize: func() (int, int, bool) {
				r, c, ok := stream.LastWindowSize()
				return int(c), int(r), ok
			},
		})
	}})
}
