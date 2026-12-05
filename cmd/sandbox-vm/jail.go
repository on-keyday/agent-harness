//go:build linux

package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// jailSpec is `sandbox-vm jail`'s arguments.
type jailSpec struct {
	Root   string
	Binds  []jailBind
	Resolv string
	Argv   []string
}

type jailBind struct {
	Src, Dst string
	ReadOnly bool
	Dev      bool
}

// parseJail reads: --root DIR [--bind SRC:DST[:ro]]... [--dev SRC:DST]...
// [--resolv IP] -- PROG ARGS...
func parseJail(args []string) (jailSpec, error) {
	var s jailSpec
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			s.Argv = args[i+1:]
			break
		}
		if i+1 >= len(args) {
			return s, fmt.Errorf("jail: %s needs a value", a)
		}
		v := args[i+1]
		i++
		switch a {
		case "--root":
			s.Root = v
		case "--resolv":
			if net.ParseIP(v) == nil {
				return s, fmt.Errorf("jail: --resolv %q is not an IP address", v)
			}
			s.Resolv = v
		case "--bind", "--dev":
			parts := strings.Split(v, ":")
			b := jailBind{Dev: a == "--dev"}
			switch {
			case len(parts) == 2:
			case len(parts) == 3 && parts[2] == "ro" && a == "--bind":
				b.ReadOnly = true
			default:
				return s, fmt.Errorf("jail: %s %q: want SRC:DST%s", a, v, map[bool]string{true: "", false: "[:ro]"}[b.Dev])
			}
			b.Src, b.Dst = parts[0], parts[1]
			if !filepath.IsAbs(b.Src) || !filepath.IsAbs(b.Dst) {
				return s, fmt.Errorf("jail: %s %q: both paths must be absolute", a, v)
			}
			s.Binds = append(s.Binds, b)
		default:
			return s, fmt.Errorf("jail: unknown option %s", a)
		}
	}
	if !filepath.IsAbs(s.Root) {
		return s, errors.New("jail: --root must be an absolute path")
	}
	if len(s.Argv) == 0 {
		return s, errors.New("jail: no program after --")
	}
	return s, nil
}

// jailMain confines and execs. It runs inside the run's user namespace, in a
// mount namespace of its own (`unshare --mount --propagation private`), so
// its mounts are invisible outside. The program sees only the binds; the
// tmpfs root is read-only once built; then chroot, no_new_privs and Landlock
// (read+exec on the jail, write on the rw binds, ioctl on the devices), all
// on this one locked thread, which execve then becomes. Spec §4.3.
func jailMain(args []string) error {
	s, err := parseJail(args)
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	if err := unix.Mount("tmpfs", s.Root, "tmpfs", unix.MS_NOSUID, "mode=0755"); err != nil {
		return fmt.Errorf("jail: tmpfs on %s: %w", s.Root, err)
	}
	for _, b := range s.Binds {
		dst := filepath.Join(s.Root, b.Dst)
		fi, err := os.Stat(b.Src)
		if err != nil {
			return fmt.Errorf("jail: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if fi.IsDir() {
			err = os.MkdirAll(dst, 0o755)
		} else {
			err = os.WriteFile(dst, nil, 0o600)
		}
		if err != nil {
			return err
		}
		if err := unix.Mount(b.Src, dst, "", unix.MS_BIND, ""); err != nil {
			return fmt.Errorf("jail: bind %s: %w", b.Src, err)
		}
		if b.ReadOnly {
			// In a user namespace the source mount's nosuid/nodev/noexec/atime
			// flags are locked: a remount must repeat them or it is refused.
			var st unix.Statfs_t
			if err := unix.Statfs(dst, &st); err != nil {
				return fmt.Errorf("jail: statfs %s: %w", dst, err)
			}
			locked := uintptr(st.Flags) & (unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC | unix.MS_NOATIME | unix.MS_NODIRATIME | unix.MS_RELATIME)
			if err := unix.Mount("", dst, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|locked, ""); err != nil {
				return fmt.Errorf("jail: read-only %s: %w", dst, err)
			}
		}
	}
	if s.Resolv != "" {
		if err := os.MkdirAll(filepath.Join(s.Root, "etc"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(s.Root, "etc/resolv.conf"), []byte("nameserver "+s.Resolv+"\n"), 0o644); err != nil {
			return err
		}
	}
	if err := unix.Mount("", s.Root, "", unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID, ""); err != nil {
		return fmt.Errorf("jail: read-only root: %w", err)
	}
	if err := unix.Chroot(s.Root); err != nil {
		return fmt.Errorf("jail: chroot: %w", err)
	}
	if err := unix.Chdir("/"); err != nil {
		return err
	}
	rules := []llRule{{Path: "/", Access: llRead}}
	for _, b := range s.Binds {
		switch {
		case b.Dev:
			rules = append(rules, llRule{Path: b.Dst, Access: llDev})
		case !b.ReadOnly:
			rules = append(rules, llRule{Path: b.Dst, Access: llRead | llWrite})
		}
	}
	if err := landlockRestrict(rules, llHandledFS(landlockABI())); err != nil {
		return fmt.Errorf("jail: %w", err)
	}
	return syscall.Exec(s.Argv[0], s.Argv, os.Environ())
}
