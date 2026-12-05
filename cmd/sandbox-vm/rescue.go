//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/on-keyday/agent-harness/sandboxvm"
	"golang.org/x/sys/unix"
)

// rescueMain is `sandbox-vm rescue`, run by the reaper when a run ended
// without its final sync: it reads the worktree image out and keeps what did
// not reach the host. The image was written by the guest, so the dump is
// bounded on disk, not in memory (final review, I-3): each file is capped
// (--max-file, RLIMIT_FSIZE with SIGXFSZ ignored, so a sparse file the guest
// made is not written out at its apparent size), free space is checked
// first, and a watchdog stops debugfs once the dump grows past the image's
// real data plus a margin. Any failure exits non-zero, and the reaper then
// keeps the image itself (I-1).
func rescueMain(args []string) error {
	fs := flag.NewFlagSet("rescue", flag.ContinueOnError)
	disk := fs.String("disk", "", "the run's worktree image")
	recPath := fs.String("record", "", "the run's record.json")
	worktree := fs.String("worktree", "", "the host worktree")
	out := fs.String("out", "", "the rescue directory")
	writable := fs.String("writable", "", "comma-separated writable directories, relative")
	limit := fs.Int64("limit", 2<<30, "bytes kept in all")
	maxFile := fs.Int64("max-file", 256<<20, "bytes kept per file (plan ruling R9)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !filepath.IsAbs(*disk) || !filepath.IsAbs(*recPath) || !filepath.IsAbs(*worktree) || !filepath.IsAbs(*out) {
		return errors.New("--disk, --record, --worktree and --out must be absolute paths")
	}
	b, err := os.ReadFile(*recPath)
	if err != nil {
		return err
	}
	var rec sandboxvm.Record
	if err := json.Unmarshal(b, &rec); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o700); err != nil {
		return err
	}
	tmp, cleanup, err := dumpImage(*disk, []string{filepath.Dir(*out)}, *maxFile)
	if err != nil {
		return err
	}
	defer cleanup()
	var wr []string
	if *writable != "" {
		wr = strings.Split(*writable, ",")
	}
	n, err := sandboxvm.Rescue(tmp, *worktree, rec, *out, wr, *limit, *maxFile)
	if n > 0 {
		fmt.Printf("rescued %d entr%s to %s\n", n, map[bool]string{true: "y", false: "ies"}[n == 1], *out)
	}
	return err
}

// imageUsedBytes is the image's used blocks (dumpe2fs -h): what the guest
// really wrote, sparse files counted by their blocks, not their size.
func imageUsedBytes(img string) (int64, error) {
	out, err := exec.Command("dumpe2fs", "-h", img).Output()
	if err != nil {
		return 0, fmt.Errorf("dumpe2fs %s: %w", img, err)
	}
	var count, free, size int64
	for _, l := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(k) {
		case "Block count":
			count = n
		case "Free blocks":
			free = n
		case "Block size":
			size = n
		}
	}
	if count == 0 || size == 0 {
		return 0, fmt.Errorf("dumpe2fs %s: no block counts", img)
	}
	return (count - free) * size, nil
}

// dumpImage reads an image the guest wrote out into a temporary directory
// beside it, bounded on disk (final review of stage 1, I-3): free space is
// checked first, each file is capped at maxFile (RLIMIT_FSIZE with SIGXFSZ
// ignored, so a sparse file is not written at its apparent size; a file
// that reached the cap is cut), and a watchdog stops debugfs once the dump
// grows past the image's real data plus a margin. From the call on, this
// process writes only beside the image and under writeTo (Landlock, for
// good). cleanup removes the directory.
func dumpImage(disk string, writeTo []string, maxFile int64) (string, func(), error) {
	fail := func(err error) (string, func(), error) { return "", nil, err }
	used, err := imageUsedBytes(disk)
	if err != nil {
		return fail(err)
	}
	budget := used + maxFile + 256<<20
	dir := filepath.Dir(disk)
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return fail(err)
	}
	avail := int64(st.Bavail) * int64(st.Bsize)
	if avail < budget+(1<<30) {
		return fail(fmt.Errorf("not enough free space beside %s for the dump (%d bytes free, %d needed)", disk, avail, budget+(1<<30)))
	}
	tmp, err := os.MkdirTemp(dir, "rescue-")
	if err != nil {
		return fail(err)
	}
	cleanup := func() {
		filepath.WalkDir(tmp, func(p string, d os.DirEntry, err error) error {
			if d != nil && d.IsDir() {
				os.Chmod(p, 0o700)
			}
			return nil
		})
		os.RemoveAll(tmp)
	}
	ok := false
	defer func() {
		if !ok {
			cleanup()
		}
	}()
	// From here this process (and debugfs, e2fsck) writes only the image's
	// directory and the caller's.
	if err := restrictWrites(append([]string{dir}, writeTo...)); err != nil {
		return "", nil, err
	}
	// e2fsck: 0-2 corrected; 4 (left uncorrected) is still worth reading
	// out as it is; more is an operational failure.
	if err := exec.Command("e2fsck", "-fy", disk).Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() > 4 {
			return fail(fmt.Errorf("e2fsck %s: %w", disk, err))
		}
	}
	signal.Ignore(syscall.SIGXFSZ)
	var old syscall.Rlimit
	syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old)
	syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: uint64(maxFile) + 1, Max: old.Max})
	dump := exec.Command("debugfs", "-R", "rdump / "+tmp, disk)
	err = dump.Start()
	syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old)
	if err != nil {
		return fail(err)
	}
	done := make(chan error, 1)
	go func() { done <- dump.Wait() }()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for waiting := true; waiting; {
		select {
		case err := <-done:
			if err != nil {
				return fail(fmt.Errorf("debugfs rdump: %w", err))
			}
			waiting = false
		case <-tick.C:
			var now unix.Statfs_t
			if unix.Statfs(dir, &now) == nil && avail-int64(now.Bavail)*int64(now.Bsize) > budget {
				dump.Process.Kill()
				<-done
				return fail(fmt.Errorf("the dump grew past %d bytes; stopped", budget))
			}
		}
	}
	// The image's directory modes come along (a 0000 or 0555 directory would
	// stop the scan or the cleanup).
	filepath.WalkDir(tmp, func(p string, d os.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			os.Chmod(p, 0o700)
		}
		return nil
	})
	ok = true
	return tmp, cleanup, nil
}
