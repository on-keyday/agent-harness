//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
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
		f, err := os.Open(p.Host)
		if err != nil {
			return "", nil, err
		}
		ch := sha256.New()
		_, err = io.Copy(ch, f)
		f.Close()
		if err != nil {
			return "", nil, err
		}
		digests = append(digests, ch.Sum(nil))
		fmt.Fprintf(h, "%s\x00%s\x00%o\x00%x\x00", p.Guest, filepath.Base(p.Host), fi.Mode().Perm(), ch.Sum(nil))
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
		n, sum, err := copyProgram(p.Host, filepath.Join(dir, filepath.Base(p.Host)))
		if err != nil {
			return err
		}
		if i >= len(digests) || !bytes.Equal(sum, digests[i]) {
			return fmt.Errorf("%s changed while the program disk was being built; start the task again", p.Host)
		}
		used += n
	}
	owner := fmt.Sprintf("root_owner=%d:%d", uid, gid)
	if err := mkfs(stage, tmp, used*12/10+16<<20, owner, inodesFor(2*len(progs))); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

// copyProgram copies a regular file with its permission bits, and returns
// the digest of the bytes it copied.
func copyProgram(src, dst string) (int64, []byte, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, nil, err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return 0, nil, err
	}
	if !fi.Mode().IsRegular() {
		return 0, nil, fmt.Errorf("%s is not a regular file", src)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm())
	if err != nil {
		return 0, nil, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(dst, fi.Mode().Perm())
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
