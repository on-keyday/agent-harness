//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// progsMaxAge: a program disk unused for longer is removed by the next
// build (plan ruling S2). Each run sets its image's mtime at start, so an
// image a run started on within this window is never removed under it; an
// older run's firecracker has the image open, which unlinking leaves alone.
const progsMaxAge = 24 * time.Hour

// progsKey is the cache key of a set of programs: their order, guest paths,
// names in the image, modes and contents.
func progsKey(progs []Program) (string, error) {
	key, _, err := progsKeyDigests(progs)
	return key, err
}

// progsKeyDigests is progsKey and each program's content digest, which the
// build checks its copies against.
func progsKeyDigests(progs []Program) (string, [][]byte, error) {
	h := sha256.New()
	var digests [][]byte
	for _, p := range progs {
		fi, err := os.Stat(p.Host)
		if err != nil {
			return "", nil, err
		}
		_, d, err := programDigest(p.Host, "")
		if err != nil {
			return "", nil, err
		}
		digests = append(digests, d)
		fmt.Fprintf(h, "%s\x00%s\x00%o\x00%x\x00", p.Guest, filepath.Base(p.Host), uint32(fi.Mode()), d)
	}
	return hex.EncodeToString(h.Sum(nil)), digests, nil
}

// progsImage is the path of the read-only program disk for progs under
// cache, built when absent: program i at /<i>/<basename> (plan ruling S1).
// Builders serialize on <cache>/progs.lock; a build goes to <name>.building
// (not .tmp: the rootfs builder sweeps *.tmp under its own lock) and is
// renamed into place.
func progsImage(cache string, progs []Program, uid, gid int) (string, error) {
	key, digests, err := progsKeyDigests(progs)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return "", err
	}
	lock, err := os.OpenFile(filepath.Join(cache, "progs.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return "", err
	}
	name := "progs-" + key[:16]
	final := filepath.Join(cache, name+".ext4")
	if _, err := os.Stat(final); err != nil {
		if err := buildProgs(cache, name, final, progs, digests, uid, gid); err != nil {
			return "", err
		}
	}
	now := time.Now()
	if err := os.Chtimes(final, now, now); err != nil {
		return "", err
	}
	pruneProgs(cache, final, now)
	return final, nil
}

// buildProgs builds the image; a program whose copy is not the content the
// key was taken from (replaced in between, e.g. by a make build) fails the
// build, so no image holds other content than its name says.
func buildProgs(cache, name, final string, progs []Program, digests [][]byte, uid, gid int) error {
	// What an interrupted build left (its defers never ran); under the lock,
	// so no build is in progress.
	for _, pat := range []string{"progs-*.building", "progs-*.staging"} {
		left, _ := filepath.Glob(filepath.Join(cache, pat))
		for _, l := range left {
			os.RemoveAll(l)
		}
	}
	stage := filepath.Join(cache, name+".staging")
	tmp := filepath.Join(cache, name+".building")
	defer os.RemoveAll(stage)
	defer os.Remove(tmp)
	var used int64
	for i, p := range progs {
		dir := filepath.Join(stage, strconv.Itoa(i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		n, sum, err := programDigest(p.Host, filepath.Join(dir, filepath.Base(p.Host)))
		if err != nil {
			return err
		}
		if i >= len(digests) || !bytes.Equal(sum, digests[i]) {
			return fmt.Errorf("%s changed while the program disk was being built; start the task again", p.Host)
		}
		used += n
	}
	_, entries, err := treeUsage(stage)
	if err != nil {
		return err
	}
	owner := fmt.Sprintf("root_owner=%d:%d", uid, gid)
	if err := mkfs(stage, tmp, (used+int64(entries)*4096)*12/10+16<<20, owner, inodesFor(entries)); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

// programDigest is the digest of a program, a regular file or a directory
// (pi's package), and, with dst, copies it there in the same pass, so the
// digest is of what was copied. A file's digest is its content's sha256; a
// directory's covers each entry in lexical order: its relative path, type,
// permission bits, and its content's digest or its link target. A symlink
// must be relative and stay inside the tree (the guest sees no host path);
// any other kind of entry is refused.
func programDigest(src, dst string) (int64, []byte, error) {
	fi, err := os.Stat(src)
	if err != nil {
		return 0, nil, err
	}
	switch {
	case fi.Mode().IsRegular():
		return copyFileDigest(src, dst, fi.Mode().Perm())
	case fi.IsDir():
	default:
		return 0, nil, fmt.Errorf("%s is neither a regular file nor a directory", src)
	}
	h := sha256.New()
	var total int64
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out := ""
		if dst != "" {
			out = filepath.Join(dst, rel)
		}
		perm := info.Mode().Perm()
		switch {
		case d.IsDir():
			fmt.Fprintf(h, "%s\x00d\x00%o\n", rel, perm)
			if out != "" {
				if err := os.MkdirAll(out, 0o755); err != nil {
					return err
				}
				return os.Chmod(out, perm|0o700)
			}
		case info.Mode().IsRegular():
			n, sum, err := copyFileDigest(path, out, perm)
			if err != nil {
				return err
			}
			total += n
			fmt.Fprintf(h, "%s\x00f\x00%o\x00%x\n", rel, perm, sum)
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if c := filepath.Clean(filepath.Join(filepath.Dir(rel), target)); filepath.IsAbs(target) || c == ".." || strings.HasPrefix(c, "../") {
				return fmt.Errorf("%s: the link to %s leaves the tree", path, target)
			}
			fmt.Fprintf(h, "%s\x00l\x00%s\n", rel, target)
			if out != "" {
				return os.Symlink(target, out)
			}
		default:
			return fmt.Errorf("%s: not a file, directory or symlink", path)
		}
		return nil
	})
	return total, h.Sum(nil), err
}

// copyFileDigest is a file's content digest and, with dst, a copy of it with
// perm.
func copyFileDigest(src, dst string, perm fs.FileMode) (int64, []byte, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, nil, err
	}
	defer in.Close()
	h := sha256.New()
	var w io.Writer = h
	var out *os.File
	if dst != "" {
		if out, err = os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm); err != nil {
			return 0, nil, err
		}
		w = io.MultiWriter(out, h)
	}
	n, err := io.Copy(w, in)
	if out != nil {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Chmod(dst, perm)
		}
	}
	return n, h.Sum(nil), err
}

// pruneProgs removes the other program disks unused for progsMaxAge.
func pruneProgs(cache, keep string, now time.Time) {
	all, _ := filepath.Glob(filepath.Join(cache, "progs-*.ext4"))
	for _, p := range all {
		if p == keep {
			continue
		}
		if fi, err := os.Stat(p); err == nil && now.Sub(fi.ModTime()) > progsMaxAge {
			os.Remove(p)
		}
	}
}
