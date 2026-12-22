//go:build unix

package runner

import "syscall"

// injectOpenFlags: O_NONBLOCK, so a FIFO opens at once and readInjected's Stat
// refuses it. It has no effect on reading a regular file.
const injectOpenFlags = syscall.O_NONBLOCK
