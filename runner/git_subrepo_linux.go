//go:build linux

package runner

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

// enterSubrepo returns the directory git is started in for the nested
// repository rel of root, and a function to call when git is done.
//
// On Linux that directory is a file descriptor, not a path. It is opened
// through an os.Root on root, which follows no symlink out of root, and git's
// working directory is then /proc/self/fd/<n>: git STARTS in the directory
// that was opened, whatever the agent has since put at the path. The child's
// chdir resolves the same descriptor because it runs before exec, while the
// parent's descriptors are still open in it. git then asks the kernel for its
// cwd as a path and works from that string, so this narrows the swap window
// to git's own start-up rather than closing it.
//
// Where /proc is not mounted this falls back to the check-again-then-use of
// the other platforms.
func enterSubrepo(root, rel string) (string, func(), error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", nil, err
	}
	defer r.Close()
	f, err := r.Open(filepath.Clean(rel))
	if err != nil {
		return "", nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.IsDir() {
		f.Close()
		return "", nil, errors.New("not a directory")
	}
	dir := "/proc/self/fd/" + strconv.Itoa(int(f.Fd()))
	if _, err := os.Stat(dir); err != nil {
		f.Close()
		return recheckSubrepo(root, rel)
	}
	if !hasGitEntry(dir) {
		f.Close()
		return "", nil, errors.New("no .git entry")
	}
	return dir, func() { f.Close() }, nil
}
