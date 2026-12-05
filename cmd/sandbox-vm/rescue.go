//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

// rescueMain is `sandbox-vm rescue`, run by the reaper when a run ended
// without its final sync: it replays the worktree image's journal (plan R7),
// reads the image out with debugfs and keeps what did not reach the host.
func rescueMain(args []string) error {
	fs := flag.NewFlagSet("rescue", flag.ContinueOnError)
	disk := fs.String("disk", "", "the run's worktree image")
	recPath := fs.String("record", "", "the run's record.json")
	worktree := fs.String("worktree", "", "the host worktree")
	out := fs.String("out", "", "the rescue directory")
	writable := fs.String("writable", "", "comma-separated writable directories, relative")
	limit := fs.Int64("limit", 2<<30, "bytes")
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
	tmp, err := os.MkdirTemp(filepath.Dir(*disk), "rescue-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.MkdirAll(filepath.Dir(*out), 0o700); err != nil {
		return err
	}
	// From here this process (and debugfs, e2fsck) writes only the image's
	// directory and beside the rescue directory.
	if err := restrictWrites([]string{filepath.Dir(*disk), filepath.Dir(*out)}); err != nil {
		return err
	}
	// e2fsck: 0 clean, 1 corrected, 2 corrected (reboot advised); more is a failure.
	if err := exec.Command("e2fsck", "-fy", *disk).Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() > 2 {
			return fmt.Errorf("e2fsck %s: %w", *disk, err)
		}
	}
	if o, err := exec.Command("debugfs", "-R", "rdump / "+tmp, *disk).CombinedOutput(); err != nil {
		return fmt.Errorf("debugfs rdump: %v: %s", err, o)
	}
	var wr []string
	if *writable != "" {
		wr = strings.Split(*writable, ",")
	}
	n, err := sandboxvm.Rescue(tmp, *worktree, rec, *out, wr, *limit)
	if n > 0 {
		fmt.Printf("rescued %d entr%s to %s\n", n, map[bool]string{true: "y", false: "ies"}[n == 1], *out)
	}
	return err
}
