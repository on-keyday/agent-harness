//go:build !unix

package main

// The host pipe serves unix sockets to a podman container; the sandbox it
// belongs to exists on Linux only. The binary still builds everywhere
// `make build` runs.
func runHostPipe([]string) int {
	logf("FATAL host-pipe: only supported on unix")
	return 2
}
