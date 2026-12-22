package runner

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// The runner injects files (settings.go, agentskill.go) with the host's rights
// into a tree that a task's agent wrote, on a resume or without a worktree, or
// that a repository's author committed. A link in that tree must not carry a
// write, or a read that is then written back, out of it. So the writers hold
// an os.Root on the tree and name every file relative to it:
//
//   - A directory link on the way is followed when it is relative and stays
//     inside: projects commit them (.claude/skills -> ../.agents/skills), and
//     what lands behind one is the harness's own fixed file names. One that
//     leads out, or is absolute wherever it points (every Windows junction
//     is), is refused.
//   - The file itself is never written into. writeInjected renames a new file
//     over the name, which replaces a link, or a second hard link to a file
//     elsewhere, and leaves what it pointed at alone.
//
// A refusal costs what is behind the link and nothing else: one runtime's
// file, one skill, or all of a linked skills directory. The task starts without
// it and the runner logs it (handleOpenExec): the write that would have been
// unsafe did not happen, and failing the start instead would let an agent make
// its own task unresumable by leaving a link behind.

// maxMergedFile bounds a settings file the runner merges into. The agent picks
// the size, and reading a huge sparse file would exhaust the runner's memory.
const maxMergedFile = 16 << 20

// readInjected returns the bytes of an existing file of at most limit bytes,
// following a relative link that stays inside root; one that leads out is an
// error, and not fs.ErrNotExist even when nothing is there. Only a regular
// file is read, and injectOpenFlags keeps the open from waiting on a FIFO.
func readInjected(root *os.Root, rel string, limit int64) ([]byte, error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|injectOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", rel)
	}
	if fi.Size() > limit {
		return nil, fmt.Errorf("%s: %d bytes, more than %d", rel, fi.Size(), limit)
	}
	return io.ReadAll(io.LimitReader(f, limit))
}

// writeInjected makes rel, and the directories above it, hold data: it writes
// a new file beside it and renames that over the name. An existing file's
// permissions are kept, a link's target's included, from before the data is in
// the new file: merged settings may hold secrets. A file that already reads as data is left as
// it is, so a resume that changes nothing touches nothing.
func writeInjected(root *os.Root, rel string, data []byte) error {
	if old, err := readInjected(root, rel, int64(len(data))); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return err
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(rel), ".harness-tmp-"+hex.EncodeToString(id[:]))
	perm := fs.FileMode(0o644)
	old, statErr := root.Stat(rel)
	keep := statErr == nil && old.Mode().IsRegular()
	if keep {
		perm = 0o600
	}
	// O_EXCL also refuses a link planted at the temporary name.
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if keep {
		err = f.Chmod(old.Mode().Perm())
	}
	if err == nil {
		_, err = f.Write(data)
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = root.Rename(tmp, rel)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

// writeInjectedIfAbsent writes rel only when nothing has that name. A link
// counts as something, dangling or not: it is the project's, and writing would
// create the file it points at.
func writeInjectedIfAbsent(root *os.Root, rel string, data []byte) error {
	if _, err := root.Lstat(rel); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return writeInjected(root, rel, data)
}
