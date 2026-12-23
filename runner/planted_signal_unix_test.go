//go:build unix

package runner

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

// plantedSignal returns a shell line that signals this process, and a function
// that reports, and clears, whether it has.
func plantedSignal(t *testing.T) (line string, seen func() bool) {
	ch := make(chan os.Signal, 64)
	signal.Notify(ch, syscall.SIGUSR2)
	t.Cleanup(func() { signal.Stop(ch) })
	return fmt.Sprintf("kill -USR2 %d", os.Getpid()), func() bool {
		// Sent before the script ended, handed over by the runtime a moment
		// later.
		got := false
		for {
			select {
			case <-ch:
				got = true
			case <-time.After(50 * time.Millisecond):
				return got
			}
		}
	}
}
