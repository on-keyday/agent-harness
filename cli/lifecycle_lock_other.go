//go:build !unix && !windows

package cli

import (
	"errors"
	"os"
)

// The browser build has no hooks and no files to lock.
func lockFile(*os.File) error { return errors.ErrUnsupported }

func unlockFile(*os.File) {}
