//go:build linux

package main

import (
	"os"
	"regexp"
	"testing"
)

// The wrapper names the tap address for the agent table's injector URL
// (plan 2b ruling T4); it must be this package's tapHost.
func TestWrapperTapHostMatches(t *testing.T) {
	b, err := os.ReadFile("../../scripts/sandbox/agent-in-podman.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\s*fc_tap_host=([0-9.]+)\s*(#.*)?$`).FindSubmatch(b)
	if m == nil || string(m[1]) != tapHost {
		t.Fatalf("the wrapper's fc_tap_host is %q, sandbox-vm's tapHost %q", m, tapHost)
	}
}
