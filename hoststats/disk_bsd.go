//go:build darwin || freebsd

package hoststats

import "golang.org/x/sys/unix"

// statfsDisk is the filesystem holding path: its size and the bytes an
// unprivileged user may still write (Bavail, not Bfree). On these systems
// f_blocks is counted in f_bsize units; their Statfs_t has no f_frsize.
func statfsDisk(path string) (total, free uint64, ok bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	bs := uint64(st.Bsize)
	return uint64(st.Blocks) * bs, uint64(st.Bavail) * bs, true
}
