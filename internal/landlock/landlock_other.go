//go:build !linux

package landlock

// ABI is 0: Landlock is Linux only.
func ABI() int { return 0 }
