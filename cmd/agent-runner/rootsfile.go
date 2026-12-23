package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// writeRootsFileUsage is how a roots file is made; a missing --roots-file
// names it, so whoever started the runner can make one without docs.
const writeRootsFileUsage = "agent-runner --roots <paths> [--no-worktree] [--force-inject-harness-settings] [--roots-remote-edit] --write-roots-file <file>"

// parseRootsFlag is --roots as it has always been read: comma-separated,
// each made absolute against the working directory, cleaned to '/'-paths.
func parseRootsFlag(s string) ([]string, error) {
	var out []string
	for _, r := range strings.Split(s, ",") {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		a, err := filepath.Abs(r)
		if err != nil {
			return nil, fmt.Errorf("--roots %q: %w", r, err)
		}
		// Wire is POSIX '/'-paths. Linux: ToSlash is no-op. Windows: converts
		// '\' separators (and lower-cased drive letters survive as-is). The
		// server treats wire paths as opaque POSIX strings (path package, not
		// path/filepath), so any OS-mismatch between server and runner stays
		// inside the runner binary.
		out = append(out, filepath.ToSlash(filepath.Clean(a)))
	}
	if len(out) < 1 {
		return nil, errors.New("--roots must contain at least one non-empty path")
	}
	return out, nil
}

// resolveRoots is the runner's roots: the --roots-file's, or --roots /
// --no-worktree / --force-inject-harness-settings as before. explicit holds
// the flags set on the command line (--roots has a default, so its value
// alone cannot say whether it was given).
func resolveRoots(c *mainConfig, explicit map[string]bool) (runner.RootsConfig, error) {
	if c.RootsFile == "" {
		paths, err := parseRootsFlag(c.Roots)
		if err != nil {
			return runner.RootsConfig{}, err
		}
		return runner.RootsConfig{Roots: runner.RootsFromFlags(paths, c.NoWorktree, c.ForceInjectHarnessSettings)}, nil
	}
	for _, conflict := range []struct {
		flag string
		set  bool
	}{
		{"--roots", explicit["roots"]},
		{"--no-worktree", c.NoWorktree},
		{"--force-inject-harness-settings", c.ForceInjectHarnessSettings},
	} {
		if conflict.set {
			return runner.RootsConfig{}, fmt.Errorf("%s and --roots-file contradict each other: the file names every root and its mode", conflict.flag)
		}
	}
	data, err := os.ReadFile(c.RootsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return runner.RootsConfig{}, fmt.Errorf("--roots-file %s does not exist; make one with: %s", c.RootsFile, writeRootsFileUsage)
	}
	if err != nil {
		return runner.RootsConfig{}, fmt.Errorf("--roots-file %s: %w", c.RootsFile, err)
	}
	rc, err := runner.ParseRootsConfig(data)
	if err != nil {
		return runner.RootsConfig{}, fmt.Errorf("--roots-file %s: %w", c.RootsFile, err)
	}
	return rc, nil
}

// writeRootsFileAction is --write-roots-file: the roots the flags describe,
// written as a roots file. It is the one writer (roots-file spec D9), and
// never overwrites: the file is the operator's once it exists.
func writeRootsFileAction(c *mainConfig, explicit map[string]bool) error {
	if c.RootsFile != "" {
		return errors.New("--write-roots-file writes the file --roots-file would read; give one of them")
	}
	if !explicit["roots"] {
		return fmt.Errorf("--write-roots-file needs --roots: %s", writeRootsFileUsage)
	}
	paths, err := parseRootsFlag(c.Roots)
	if err != nil {
		return err
	}
	rc := runner.RootsConfig{Roots: runner.RootsFromFlags(paths, c.NoWorktree, c.ForceInjectHarnessSettings)}
	// An explicit --max-tasks moves into the file, so the converted runner
	// needs no flag (roots-reload spec R8).
	if explicit["max-tasks"] {
		// This action exits before validate(): check here what the file's
		// reader would refuse, so no file is left that the runner will not start on.
		if c.MaxTasks < 1 || c.MaxTasks > protocol.MaxRunnerTasks {
			return fmt.Errorf("--max-tasks must be 1..%d, got %d", protocol.MaxRunnerTasks, c.MaxTasks)
		}
		rc.MaxTasks = c.MaxTasks
	}
	rc.RemoteEdit = c.RootsRemoteEdit
	data := runner.MarshalRootsConfig(rc)
	if err := os.MkdirAll(filepath.Dir(c.WriteRootsFile), 0o755); err != nil {
		return fmt.Errorf("--write-roots-file %s: %w", c.WriteRootsFile, err)
	}
	f, err := os.OpenFile(c.WriteRootsFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("--write-roots-file %s already exists; edit it instead", c.WriteRootsFile)
	}
	if err != nil {
		return fmt.Errorf("--write-roots-file %s: %w", c.WriteRootsFile, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("--write-roots-file %s: %w", c.WriteRootsFile, err)
	}
	return f.Close()
}
