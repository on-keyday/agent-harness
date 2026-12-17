//go:build !unix

package main

// The link and the health check serve and ask unix sockets for a podman container; the sandbox
// they belong to exists on Linux only. The binary still builds everywhere `make build` runs.
func runRelayLink([]string) int {
	logf("FATAL relay-link: only supported on unix")
	return 2
}

func runRelayHealth([]string) int {
	logf("FATAL relay-health: only supported on unix")
	return 2
}
