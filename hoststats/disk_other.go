//go:build !linux && !darwin && !freebsd && !windows

package hoststats

// No statfs this package reads (Statfs_t differs on the other BSDs, Solaris
// has none in x/sys/unix): the disk stays absent.
func statfsDisk(string) (uint64, uint64, bool) { return 0, 0, false }
