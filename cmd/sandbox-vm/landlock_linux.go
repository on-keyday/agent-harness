package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Landlock access sets used here.
const (
	llRead  = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	llWrite = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM | unix.LANDLOCK_ACCESS_FS_REFER | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	llDev  = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	llUnix = unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX
)

// landlockABI is the kernel's Landlock ABI version, 0 when unavailable.
func landlockABI() int {
	v, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return 0
	}
	return int(v)
}

// llHandledFS is every filesystem right the kernel knows: by ABI up to
// IOCTL_DEV (ABI 5), then RESOLVE_UNIX (connecting to a pathname unix socket)
// when the kernel accepts it. Rights a kernel lacks are left out, so an older
// one still takes the ruleset.
func llHandledFS(abi int) uint64 {
	h := uint64(0x1fff) // ABI 1: EXECUTE .. MAKE_SYM
	if abi >= 2 {
		h |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		h |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 5 {
		h |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	if llAccepts(h | unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX) {
		h |= unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX
	}
	return h
}

// llAccepts reports whether the kernel takes a ruleset handling these rights.
func llAccepts(handled uint64) bool {
	attr := unix.LandlockRulesetAttr{Handled_access_fs: handled}
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), 8, 0)
	if e != 0 {
		return false
	}
	unix.Close(int(fd))
	return true
}

// llScoped is what a ruleset scopes on ABI >= 6: signals to, and abstract
// unix sockets of, processes outside the domain.
func llScoped(abi int) uint64 {
	if abi >= 6 {
		return unix.LANDLOCK_SCOPE_SIGNAL | unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET
	}
	return 0
}

// errCgoBuild: syscall.AllThreadsSyscall refuses in a binary that links cgo.
var errCgoBuild = fmt.Errorf("restricting every thread needs a binary built with CGO_ENABLED=0 (make build does)")

type llRule struct {
	Path   string
	Access uint64
}

// llRuleset builds a ruleset handling `handled` (and scoping `scoped`),
// allowing each rule's access (masked to handled) beneath its path. The
// caller owns the returned fd.
func llRuleset(rules []llRule, handled uint64, scoped ...uint64) (int, error) {
	attr := unix.LandlockRulesetAttr{Handled_access_fs: handled}
	// Only the fields in use are passed: older kernels take nothing larger.
	size := uintptr(8)
	if len(scoped) > 0 && scoped[0] != 0 {
		attr.Scoped = scoped[0]
		size = unsafe.Offsetof(attr.Scoped) + 8
	}
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), size, 0)
	if e != 0 {
		return -1, fmt.Errorf("landlock_create_ruleset: %w", e)
	}
	for _, r := range rules {
		pfd, err := unix.Open(r.Path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			unix.Close(int(fd))
			return -1, fmt.Errorf("landlock rule %s: %w", r.Path, err)
		}
		access := r.Access & handled
		if fi, err := os.Stat(r.Path); err == nil && !fi.IsDir() {
			// A rule on a file may carry only file rights.
			access &= unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
				unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV | unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX
		}
		pb := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(pfd)}
		_, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&pb)), 0, 0, 0)
		unix.Close(pfd)
		if e != 0 {
			unix.Close(int(fd))
			return -1, fmt.Errorf("landlock_add_rule %s: %w", r.Path, e)
		}
	}
	return int(fd), nil
}

// landlockRestrict confines the CALLING THREAD (and what it execs) to rules,
// and on ABI >= 6 scopes its signals and abstract sockets to its domain.
// no_new_privs is set first, as landlock_restrict_self requires.
func landlockRestrict(rules []llRule, handled uint64) error {
	abi := landlockABI()
	if abi < 1 {
		return fmt.Errorf("Landlock is not available on this kernel")
	}
	fd, err := llRuleset(rules, handled, llScoped(abi))
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(fd), 0, 0); e != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", e)
	}
	return nil
}

// restrictWrites confines every thread of this process (and what it later
// starts) to write only beneath paths; reads stay open. Spec §4.3: the code
// that turns guest messages into host files cannot write elsewhere in the
// home. Needs a cgo-free build (AllThreadsSyscall).
func restrictWrites(paths []string) error {
	abi := landlockABI()
	if abi < 1 {
		return fmt.Errorf("Landlock is not available on this kernel")
	}
	handled := llWrite & llHandledFS(abi)
	// /dev/null too: a child started without its own stdio gets it opened
	// for writing (os/exec), e2fsck and debugfs in `rescue`.
	rules := []llRule{{Path: os.DevNull, Access: handled}}
	for _, p := range paths {
		rules = append(rules, llRule{Path: p, Access: handled})
	}
	fd, err := llRuleset(rules, handled)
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
