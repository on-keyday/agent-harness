//go:build linux

// sandbox-vm is the host side of the Firecracker sandbox runtime
// (agent-in-podman.sh --runtime=firecracker): it builds the network
// namespace, the disks and the VM for one task and relays its terminal and
// worktree changes. Subcommands:
//
//	sandbox-vm run --config FILE     the run (the wrapper execs this)
//	sandbox-vm rootfs --image ID --init PATH --cache DIR
//	sandbox-vm jail --root DIR [--bind ...] -- PROG ARGS
//	sandbox-vm netns-setup --proxy-port N
//	sandbox-vm rescue --disk IMG --record FILE --worktree DIR --out DIR
//	sandbox-vm extract --disk IMG --out DIR
//
// Design: docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sandbox-vm run|rootfs|jail|netns-setup|rescue|extract ...")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = runMain(os.Args[2:])
	case "rootfs":
		err = rootfsMain(os.Args[2:])
	case "jail":
		err = jailMain(os.Args[2:])
	case "rescue":
		err = rescueMain(os.Args[2:])
	case "extract":
		err = extractMain(os.Args[2:])
	case "netns-setup":
		err = netnsSetupMain(os.Args[2:])
	default:
		err = fmt.Errorf("unknown subcommand %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "sandbox-vm %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}
