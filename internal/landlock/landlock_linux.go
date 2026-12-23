// Package landlock holds the Landlock calls the harness's two confinements
// share: the Firecracker runtime's jail (cmd/sandbox-vm) and the git the runner
// starts on the host (runner/hostgit).
package landlock

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Access sets.
const (
	Read  = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	Write = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM | unix.LANDLOCK_ACCESS_FS_REFER | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	Dev  = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	Unix = unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX
)

// ABI is the kernel's Landlock ABI version, 0 when unavailable.
func ABI() int {
	v, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return 0
	}
	return int(v)
}

// HandledFS is every filesystem right the kernel knows: by ABI up to
// IOCTL_DEV (ABI 5), then RESOLVE_UNIX (connecting to a pathname unix socket)
// when the kernel accepts it. Rights a kernel lacks are left out, so an older
// one still takes the ruleset.
func HandledFS(abi int) uint64 {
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
	if accepts(h | unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX) {
		h |= unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX
	}
	return h
}

// accepts reports whether the kernel takes a ruleset handling these rights.
func accepts(handled uint64) bool {
	attr := unix.LandlockRulesetAttr{Handled_access_fs: handled}
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), 8, 0)
	if e != 0 {
		return false
	}
	unix.Close(int(fd))
	return true
}

// Scoped is what a ruleset scopes on ABI >= 6: signals to, and abstract
// unix sockets of, processes outside the domain.
func Scoped(abi int) uint64 {
	if abi >= 6 {
		return unix.LANDLOCK_SCOPE_SIGNAL | unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET
	}
	return 0
}

type Rule struct {
	Path   string
	Access uint64
}

// NewRuleset builds a ruleset handling `handled` (and scoping `scoped`),
// allowing each rule's access (masked to handled) beneath its path. The
// caller owns the returned fd.
func NewRuleset(rules []Rule, handled uint64, scoped ...uint64) (int, error) {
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

// RestrictThread confines the CALLING THREAD (and what it execs) to rules, and
// scopes what scoped names (Scoped, or 0 for nothing). no_new_privs is set
// first, as landlock_restrict_self requires.
func RestrictThread(rules []Rule, handled, scoped uint64) error {
	if ABI() < 1 {
		return fmt.Errorf("Landlock is not available on this kernel")
	}
	fd, err := NewRuleset(rules, handled, scoped)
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
