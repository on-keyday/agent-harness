//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

// makeDisks records the worktree and makes the run's two disks from it and
// from the git common dir (mkfs.ext4 -d, as the user, so files keep the
// user's uid). The record is saved for the reaper's rescue.
func makeDisks(c RunConfig) (wtImg, gitImg string, rec sandboxvm.Record, err error) {
	rec, skipped, err := sandboxvm.BuildRecordSkipping(c.Worktree)
	if err != nil {
		return "", "", nil, fmt.Errorf("recording the worktree: %w", err)
	}
	if len(skipped) > 0 {
		// mkfs.ext4 -d cannot copy what it cannot read either.
		return "", "", nil, fmt.Errorf("the worktree has entries the user cannot read: %s", strings.Join(skipped, ", "))
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return "", "", nil, err
	}
	if err := os.WriteFile(filepath.Join(c.RunDir, "record.json"), b, 0o600); err != nil {
		return "", "", nil, err
	}
	var used int64
	for _, e := range rec {
		used += e.Size + 4096
	}
	wtImg = filepath.Join(c.RunDir, "worktree.ext4")
	owner := fmt.Sprintf("root_owner=%d:%d", c.UID, c.GID)
	if err := mkfs(c.Worktree, wtImg, used*2+1<<30, owner, inodesFor(len(rec))); err != nil {
		return "", "", nil, err
	}
	gitUsed, gitEntries, err := treeUsage(c.GitCommon)
	if err != nil {
		return "", "", nil, err
	}
	gitImg = filepath.Join(c.RunDir, "git.ext4")
	if err := mkfs(c.GitCommon, gitImg, gitUsed*12/10+64<<20, owner, inodesFor(gitEntries)); err != nil {
		return "", "", nil, err
	}
	return wtImg, gitImg, rec, nil
}

// inodesFor is the inode count for an image holding n entries: mkfs's
// default ratio (one per 16 KiB) runs out on a tree of many small files
// (measured: 150k empty files in the R4-sized image), and the guest makes
// more.
func inodesFor(n int) int { return n*12/10 + 16384 }

func mkfsArgs(src, img string, inodes int, extra ...string) []string {
	args := []string{"-q", "-F", "-N", strconv.Itoa(inodes)}
	for _, e := range extra {
		args = append(args, "-E", e)
	}
	return append(args, "-d", src, img)
}

// mkfs makes an ext4 image of src whose root directory is owned as `owner`
// says (mkfs.ext4 -E root_owner), as the tree it stands for is on the host.
func mkfs(src, img string, size int64, owner string, inodes int) error {
	if err := os.WriteFile(img, nil, 0o600); err != nil {
		return err
	}
	if err := os.Truncate(img, size); err != nil {
		return err
	}
	if out, err := exec.Command("mkfs.ext4", mkfsArgs(src, img, inodes, owner)...).CombinedOutput(); err != nil {
		return fmt.Errorf("mkfs.ext4 -d %s: %v: %s", src, err, out)
	}
	return nil
}

// treeUsage is a tree's block usage (not apparent size: many small loose
// objects take a block each) and its entry count.
func treeUsage(dir string) (int64, int, error) {
	out, err := exec.Command("du", "-sB1", dir).Output()
	if err != nil {
		return 0, 0, fmt.Errorf("du %s: %w", dir, err)
	}
	used, err := strconv.ParseInt(strings.Fields(string(out))[0], 10, 64)
	if err != nil {
		return 0, 0, err
	}
	n := 0
	filepath.WalkDir(dir, func(string, fs.DirEntry, error) error { n++; return nil })
	return used, n, nil
}

// makeStateDisk makes the state disk from the staged home (StateDir), owned
// by the user from its root down, sized like the worktree's: what the stage
// holds, twice, plus 1 GiB, sparse.
func makeStateDisk(c RunConfig) (string, error) {
	used, entries, err := treeUsage(c.StateDir)
	if err != nil {
		return "", err
	}
	img := filepath.Join(c.RunDir, "state.ext4")
	owner := fmt.Sprintf("root_owner=%d:%d", c.UID, c.GID)
	if err := mkfs(c.StateDir, img, used*2+1<<30, owner, inodesFor(entries)); err != nil {
		return "", err
	}
	return img, nil
}
