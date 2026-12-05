//go:build linux

package main

import (
	"os"
	"testing"
)

// The test binary doubles as sandbox-vm: with SANDBOX_VM_TEST_MAIN=1 it runs
// main, so tests exercise subcommands as separate processes.
func TestMain(m *testing.M) {
	if os.Getenv("SANDBOX_VM_TEST_PROBE") == "1" && len(os.Args) > 0 && os.Args[0] == "/probe" {
		jailProbe()
	}
	if os.Getenv("SANDBOX_VM_TEST_MAIN") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}
