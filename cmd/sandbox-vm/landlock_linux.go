package main

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/on-keyday/agent-harness/internal/landlock"
)

// errCgoBuild: syscall.AllThreadsSyscall refuses in a binary that links cgo.
var errCgoBuild = fmt.Errorf("restricting every thread needs a binary built with CGO_ENABLED=0 (make build does)")

// restrictWrites confines every thread of this process (and what it later
// starts) to write only beneath paths; reads stay open. Spec §4.3: the code
// that turns guest messages into host files cannot write elsewhere in the
// home. Needs a cgo-free build (AllThreadsSyscall).
func restrictWrites(paths []string) error {
	abi := landlock.ABI()
	if abi < 1 {
		return fmt.Errorf("Landlock is not available on this kernel")
	}
	handled := landlock.Write & landlock.HandledFS(abi)
	// /dev/null too: a child started without its own stdio gets it opened
	// for writing (os/exec), e2fsck and debugfs in `rescue`.
	rules := []landlock.Rule{{Path: os.DevNull, Access: handled}}
	for _, p := range paths {
		rules = append(rules, landlock.Rule{Path: p, Access: handled})
	}
	fd, err := landlock.NewRuleset(rules, handled)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if _, _, e := syscall.AllThreadsSyscall(unix.SYS_PRCTL, unix.PR_SET_NO_NEW_PRIVS, 1, 0); e != 0 {
		if e == syscall.ENOTSUP {
			return errCgoBuild
		}
		return fmt.Errorf("no_new_privs: %w", e)
	}
	if _, _, e := syscall.AllThreadsSyscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(fd), 0, 0); e != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", e)
	}
	return nil
}
