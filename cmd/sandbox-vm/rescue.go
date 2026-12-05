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

	"github.com/on-keyday/agent-harness/sandboxvm"
	"golang.org/x/sys/unix"
)

// rescueMain is `sandbox-vm rescue`, run by the reaper when a run ended
// without its final sync: it reads the worktree image out and keeps what did
// not reach the host. The image was written by the guest, so the reading
// happens in a private mount namespace (re-exec under unshare) into a tmpfs
// sized from the image's used blocks: a sparse file the guest made cannot be
// written out at its apparent size (review 3, I4).
func rescueMain(args []string) error {
	fs := flag.NewFlagSet("rescue", flag.ContinueOnError)
	disk := fs.String("disk", "", "the run's worktree image")
	recPath := fs.String("record", "", "the run's record.json")
	worktree := fs.String("worktree", "", "the host worktree")
	out := fs.String("out", "", "the rescue directory")
	writable := fs.String("writable", "", "comma-separated writable directories, relative")
	limit := fs.Int64("limit", 2<<30, "bytes")
	tmpfsSize := fs.Int64("inner-tmpfs-size", 0, "internal: set by the re-exec")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !filepath.IsAbs(*disk) || !filepath.IsAbs(*recPath) || !filepath.IsAbs(*worktree) || !filepath.IsAbs(*out) {
		return errors.New("--disk, --record, --worktree and --out must be absolute paths")
	}
	if *tmpfsSize == 0 {
		used, err := imageUsedBytes(*disk)
		if err != nil {
			return err
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		cmd := exec.Command("unshare", append([]string{"--user", "--map-root-user", "--mount", "--propagation", "private", self},
			append(os.Args[1:], "--inner-tmpfs-size", strconv.FormatInt(used+rescueMaxFile+64<<20, 10))...)...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd.Run()
	}
	b, err := os.ReadFile(*recPath)
	if err != nil {
		return err
	}
	var rec sandboxvm.Record
	if err := json.Unmarshal(b, &rec); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(*disk), "rescue-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := unix.Mount("tmpfs", tmp, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0700,size="+strconv.FormatInt(*tmpfsSize, 10)); err != nil {
		return fmt.Errorf("tmpfs: %w", err)
	}
	defer unix.Unmount(tmp, unix.MNT_DETACH)
	if err := os.MkdirAll(filepath.Dir(*out), 0o700); err != nil {
		return err
	}
	// From here this process (and debugfs, e2fsck) writes only the image's
	// directory and beside the rescue directory.
	if err := restrictWrites([]string{filepath.Dir(*disk), filepath.Dir(*out)}); err != nil {
		return err
	}
	// e2fsck: 0-2 corrected; 4 (left uncorrected) is still worth reading
	// out as it is; more is an operational failure (review 3, M2).
	if err := exec.Command("e2fsck", "-fy", *disk).Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() > 4 {
			return fmt.Errorf("e2fsck %s: %w", *disk, err)
		}
	}
	// debugfs writes holes out as zeros: each file is capped (RLIMIT_FSIZE,
	// SIGXFSZ ignored so a capped write fails instead of killing debugfs),
	// and the tmpfs holds the image's real data plus one capped file, so one
	// huge sparse file neither fills the host nor crowds out the rest. A file
	// over the cap is listed in skipped.txt by Rescue.
	signal.Ignore(syscall.SIGXFSZ)
	var old syscall.Rlimit
	syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old)
	syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: rescueMaxFile + 1, Max: old.Max})
	exec.Command("debugfs", "-R", "rdump / "+tmp, *disk).Run()
	syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old)
	// The image's directory modes come along (a 0000 or 0555 directory would
	// stop the scan or the cleanup) (review 3, M3).
	filepath.WalkDir(tmp, func(p string, d os.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			os.Chmod(p, 0o700)
		}
		return nil
	})
	var wr []string
	if *writable != "" {
		wr = strings.Split(*writable, ",")
	}
	n, err := sandboxvm.Rescue(tmp, *worktree, rec, *out, wr, *limit, rescueMaxFile)
	if n > 0 {
		fmt.Printf("rescued %d entr%s to %s\n", n, map[bool]string{true: "y", false: "ies"}[n == 1], *out)
	}
	return err
}

// rescueMaxFile is the largest single file a rescue keeps (plan ruling R9).
const rescueMaxFile = 256 << 20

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
