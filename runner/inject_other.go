//go:build !unix

package runner

// injectOpenFlags: nothing to add, there is no FIFO in the file system.
const injectOpenFlags = 0
