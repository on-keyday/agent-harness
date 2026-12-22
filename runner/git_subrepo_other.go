//go:build !linux

package runner

// enterSubrepo returns the directory git is started in for the nested
// repository rel of root, and a function to call when git is done.
//
// Here it can only check again, immediately before git starts: a swap between
// this check and git's own chdir is still followed. Linux closes that by
// handing git a directory descriptor (git_subrepo_linux.go).
func enterSubrepo(root, rel string) (string, func(), error) {
	return recheckSubrepo(root, rel)
}
