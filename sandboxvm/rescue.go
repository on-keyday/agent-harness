//go:build unix

package sandboxvm

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Rescue keeps what a cancelled run had not synced (spec §4.6 "Cancel"):
// every path changed or deleted in guestTree (the worktree disk as debugfs
// rdump gives it) against rec whose guest version is not what the host
// worktree holds now (or the worktree is gone) goes to out, at its relative
// path; deleted paths the host still has are listed in out/deleted.txt. The
// same rules as the receiver hold: no .git, writable when set, symlinks only
// inside, nothing read through a link, limit bytes. out is made only when
// there is something to keep. It never writes into worktree.
//
// maxFile (when > 0) is the largest single file kept: the reader that made
// guestTree cut anything larger, so such a file is listed, not kept.
func Rescue(guestTree, worktree string, rec Record, out string, writable []string, limit, maxFile int64) (int, error) {
	changed, deleted, err := ChangedPaths(guestTree, rec)
	if err != nil {
		return 0, err
	}
	n := 0
	var copied int64
	var skipped []string
	ensure := func() error { return os.MkdirAll(out, 0o700) }
	for _, rel := range changed {
		if rel == "lost+found" || strings.HasPrefix(rel, "lost+found/") || (len(writable) > 0 && !underAny(rel, writable)) {
			continue
		}
		src := filepath.Join(guestTree, filepath.FromSlash(rel))
		dst := filepath.Join(out, filepath.FromSlash(rel))
		hostPath := filepath.Join(worktree, filepath.FromSlash(rel))
		fi, err := os.Lstat(src)
		if err != nil {
			continue
		}
		switch {
		case fi.IsDir():
			if hfi, err := os.Lstat(hostPath); err == nil && hfi.IsDir() {
				continue
			}
			if err := ensure(); err != nil {
				return n, err
			}
			if err := os.MkdirAll(dst, fi.Mode().Perm()|0o700); err != nil {
				return n, err
			}
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(src)
			if err != nil || symlinkTargetOK(rel, target) != nil {
				continue
			}
			if cur, err := os.Readlink(hostPath); err == nil && cur == target {
				continue
			}
			if err := ensure(); err != nil {
				return n, err
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return n, err
			}
			if err := os.Symlink(target, dst); err != nil {
				return n, err
			}
		case fi.Mode().IsRegular():
			gh, err := hashNoFollow(src)
			if err != nil {
				continue
			}
			if hh, err := hashNoFollow(hostPath); err == nil && hh == gh {
				continue
			}
			if (limit > 0 && copied+fi.Size() > limit) || (maxFile > 0 && fi.Size() > maxFile) {
				// Over what is left: listed, not kept; the rest goes on.
				skipped = append(skipped, rel)
				continue
			}
			copied += fi.Size()
			if err := ensure(); err != nil {
				return n, err
			}
			if err := copyNoFollow(src, dst, fi.Mode().Perm()); err != nil {
				return n, err
			}
		default:
			continue
		}
		n++
	}
	var gone []string
	for _, rel := range SortDeletes(deleted) {
		if len(writable) > 0 && !underAny(rel, writable) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(worktree, filepath.FromSlash(rel))); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		gone = append(gone, rel)
	}
	if len(skipped) > 0 {
		if err := ensure(); err != nil {
			return n, err
		}
		note := fmt.Sprintf("over the rescue's limits (%d bytes in all, %d per file), not kept:\n", limit, maxFile) + strings.Join(skipped, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(out, "skipped.txt"), []byte(note), 0o600); err != nil {
			return n, err
		}
		n += len(skipped)
	}
	if len(gone) > 0 {
		if err := ensure(); err != nil {
			return n, err
		}
		if err := os.WriteFile(filepath.Join(out, "deleted.txt"), []byte(strings.Join(gone, "\n")+"\n"), 0o600); err != nil {
			return n, err
		}
		n += len(gone)
	}
	return n, nil
}

func copyNoFollow(src, dst string, mode fs.FileMode) error {
	fd, err := unix.Open(src, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	in := os.NewFile(uintptr(fd), src)
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	outf, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode&0o777)
	if err != nil {
		return err
	}
	if _, err := io.Copy(outf, in); err != nil {
		outf.Close()
		return err
	}
	return outf.Close()
}
