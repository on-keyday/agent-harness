// Package harnessdirs names the directories the harness keeps in the user's
// home. Everything it keeps there is under a directory named harness: the
// user cache directory's harness/ and ~/.config/harness/ (the shell side's
// twin is scripts/harness_dirs.sh, which adds the state directory's).
// scripts/check_home_dirs.py refuses resolving those roots anywhere else, so
// a new file cannot land beside harness/ under a name of its own.
package harnessdirs

import (
	"fmt"
	"os"
	"path/filepath"
)

// Cache is <user cache dir>/harness: $XDG_CACHE_HOME (else ~/.cache) on
// Linux, %LOCALAPPDATA% on Windows, ~/Library/Caches on macOS. What is kept
// there can be rebuilt; a wipe costs only time.
func Cache() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("no user cache directory: %w", err)
	}
	return filepath.Join(dir, "harness"), nil
}

// Config is <home>/.config/harness on every OS, beside the other per-user
// files kept there (runner-key, server-key.pub, sandbox-claude-token). It
// deliberately does not follow XDG_CONFIG_HOME (os.UserConfigDir): a runner
// started by a systemd user unit and an agent's shell running --print-pubkey
// can disagree about that variable, and then the key that was enrolled is not
// the key the runner presents.
func Config() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home directory: %w", err)
	}
	return filepath.Join(home, ".config", "harness"), nil
}
