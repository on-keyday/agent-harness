//go:build windows

package cli

import (
	"os"

	"golang.org/x/sys/windows"
)

// The locked byte lies far behind the content: a Windows lock is mandatory, and
// one over the content would refuse everybody else's reads.
func lockByte() *windows.Overlapped { return &windows.Overlapped{OffsetHigh: 1 << 30} }

// lockFile waits for an exclusive lock on f. The kernel drops it when the
// process ends, however it ends.
func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, lockByte())
}

func unlockFile(f *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, lockByte())
}
