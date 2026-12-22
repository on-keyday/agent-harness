//go:build unix

package cli

import (
	"errors"
	"os"
	"syscall"
)

// lockFile waits for an exclusive lock on f. The kernel drops it when the
// process ends, however it ends.
func lockFile(f *os.File) error {
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

func unlockFile(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
