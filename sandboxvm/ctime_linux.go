//go:build linux

package sandboxvm

import (
	"io/fs"
	"syscall"
)

// ctimeNs is fi's status-change time: userspace cannot set it, so a rewrite
// that restores size and mtime still moves it.
func ctimeNs(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ctim.Nano()
	}
	return 0
}
