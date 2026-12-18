//go:build !js

package cli

// SPIKE — throwaway, NOT FOR LANDING (docs/superpowers/specs/2026-12-19-rendered-attach-design.md §7).
// HARNESS_SPIKE_RENDER=1 makes `session attach` draw the session through
// vtgrid instead of splicing it raw. Input is spliced raw as before.

import (
	"os"
	"time"

	"github.com/on-keyday/agent-harness/vtgrid"
	agentexec "github.com/on-keyday/objtrsf/exec"
	"golang.org/x/term"
)

func spikeRenderWanted() bool { return os.Getenv("HARNESS_SPIKE_RENDER") == "1" }

func spikeRenderShell(stream *agentexec.CommandExecutionStream) error {
	in := int(os.Stdin.Fd())
	old, err := term.MakeRaw(in)
	if err != nil {
		return err
	}
	defer term.Restore(in, old)
	outFd := int(os.Stdout.Fd())
	cols, rows, err := term.GetSize(outFd)
	if err != nil || cols <= 0 || rows <= 0 {
		cols, rows = 80, 24
	}
	_ = stream.SetTerminalWindowSize(uint16(rows), uint16(cols), 0, 0)
	m := vtgrid.NewSpikeMirror(os.Stdout, cols, rows)
	stop := make(chan struct{})
	go func() {
		tick := time.NewTicker(300 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				c, r, err := term.GetSize(outFd)
				if err == nil && c > 0 && r > 0 && (c != cols || r != rows) {
					cols, rows = c, r
					_ = stream.SetTerminalWindowSize(uint16(r), uint16(c), 0, 0)
					m.Resize(c, r)
				}
			}
		}
	}()
	err = stream.PumpTerminalIO(os.Stdin, m)
	close(stop)
	m.Close()
	agentexec.WriteTerminalReset(os.Stdout)
	return err
}
