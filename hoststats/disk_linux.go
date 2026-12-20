package hoststats

import "golang.org/x/sys/unix"

// statfsDisk is the filesystem holding path: its size and the bytes an
// unprivileged user may still write (Bavail, not Bfree, which counts the
// blocks reserved for root). Blocks are counted in f_frsize units, which is
// f_bsize on ext4/xfs/btrfs but not on every network or FUSE filesystem.
func statfsDisk(path string) (total, free uint64, ok bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	fs := uint64(st.Frsize)
	if fs == 0 {
		fs = uint64(st.Bsize)
	}
	return uint64(st.Blocks) * fs, uint64(st.Bavail) * fs, true
}

// statfsIsRAM reports a memory-backed filesystem: tmpfs, or ramfs.
func statfsIsRAM(path string) bool {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return false
	}
	return st.Type == unix.TMPFS_MAGIC || st.Type == unix.RAMFS_MAGIC
}
