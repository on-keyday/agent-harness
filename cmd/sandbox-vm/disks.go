//go:build linux

package main

import (
	"encoding/json"
	"fmt"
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
	if err := mkfs(c.Worktree, wtImg, used*2+1<<30, owner); err != nil {
		return "", "", nil, err
	}
	gitUsed, err := duBytes(c.GitCommon)
	if err != nil {
		return "", "", nil, err
	}
	gitImg = filepath.Join(c.RunDir, "git.ext4")
	if err := mkfs(c.GitCommon, gitImg, gitUsed*12/10+64<<20, owner); err != nil {
		return "", "", nil, err
	}
	return wtImg, gitImg, rec, nil
}

// mkfs makes an ext4 image of src whose root directory is owned as `owner`
// says (mkfs.ext4 -E root_owner), as the tree it stands for is on the host.
func mkfs(src, img string, size int64, owner string) error {
	if err := os.WriteFile(img, nil, 0o600); err != nil {
		return err
	}
	if err := os.Truncate(img, size); err != nil {
		return err
	}
	if out, err := exec.Command("mkfs.ext4", "-q", "-F", "-E", owner, "-d", src, img).CombinedOutput(); err != nil {
		return fmt.Errorf("mkfs.ext4 -d %s: %v: %s", src, err, out)
	}
	return nil
}

func duBytes(dir string) (int64, error) {
	out, err := exec.Command("du", "-sb", dir).Output()
	if err != nil {
		return 0, fmt.Errorf("du %s: %w", dir, err)
	}
	return strconv.ParseInt(strings.Fields(string(out))[0], 10, 64)
}
