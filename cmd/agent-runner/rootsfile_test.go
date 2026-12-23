package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func rootsCfg(roots, file string, noWorktree, force bool) *mainConfig {
	c := newMainConfig()
	c.Roots = roots
	c.RootsFile = file
	c.NoWorktree = noWorktree
	c.ForceInjectHarnessSettings = force
	return c
}

func TestRootsFileConflictsWithRootFlags(t *testing.T) {
	file := filepath.Join(t.TempDir(), "roots.json")
	if err := os.WriteFile(file, []byte(`{"roots":[{"path":"/a"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		explicit map[string]bool
		cfg      *mainConfig
	}{
		{"--roots", map[string]bool{"roots": true}, rootsCfg("/b", file, false, false)},
		{"--no-worktree", nil, rootsCfg(".", file, true, false)},
		{"--force-inject-harness-settings", nil, rootsCfg(".", file, false, true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resolveRoots(tc.cfg, tc.explicit)
			if err == nil || !strings.Contains(err.Error(), tc.name) || !strings.Contains(err.Error(), "--roots-file") {
				t.Fatalf("err = %v, want a refusal naming %s and --roots-file", err, tc.name)
			}
		})
	}
}

func TestMissingRootsFileNamesTheWriter(t *testing.T) {
	file := filepath.Join(t.TempDir(), "nope.json")
	_, err := resolveRoots(rootsCfg(".", file, false, false), nil)
	want := "agent-runner --roots <paths> [--no-worktree] [--force-inject-harness-settings] [--roots-remote-edit] --write-roots-file"
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), file) {
		t.Fatalf("err = %v, want it to name %s and %q", err, file, want)
	}
}

// absRoot is p as --roots makes it: on Windows /a is C:/a, on the drive of the
// working directory.
func absRoot(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(abs)
}

func TestRootsFromFlagsUnchanged(t *testing.T) {
	got, err := resolveRoots(rootsCfg("/a, /b/", "", true, true), map[string]bool{"roots": true})
	want := []runner.Root{{Path: absRoot(t, "/a"), Worktree: false, Inject: true}, {Path: absRoot(t, "/b"), Worktree: false, Inject: true}}
	if err != nil || fmt.Sprint(got.Roots) != fmt.Sprint(want) {
		t.Fatalf("roots = %+v, %v; want %+v", got, err, want)
	}
}

func TestWriteRootsFileRoundTrip(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sub", "roots.json")
	c := rootsCfg("/a,/b", "", true, false)
	c.WriteRootsFile = file
	if err := writeRootsFileAction(c, map[string]bool{"roots": true}); err != nil {
		t.Fatalf("write: %v", err)
	}
	back, err := resolveRoots(rootsCfg(".", file, false, false), nil)
	want := runner.RootsFromFlags([]string{absRoot(t, "/a"), absRoot(t, "/b")}, true, false)
	if err != nil || fmt.Sprint(back.Roots) != fmt.Sprint(want) {
		t.Fatalf("read back %+v, %v; want %+v", back, err, want)
	}
	if err := writeRootsFileAction(c, map[string]bool{"roots": true}); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Fatalf("second write over the file: %v, want a refusal", err)
	}
}

func TestWriteRootsFileNeedsRoots(t *testing.T) {
	c := rootsCfg(".", "", false, false)
	c.WriteRootsFile = filepath.Join(t.TempDir(), "roots.json")
	if err := writeRootsFileAction(c, nil); err == nil || !strings.Contains(err.Error(), "--roots") {
		t.Fatalf("err = %v, want a refusal naming --roots", err)
	}
	c.RootsFile = "/x.json"
	if err := writeRootsFileAction(c, map[string]bool{"roots": true}); err == nil || !strings.Contains(err.Error(), "--roots-file") {
		t.Fatalf("err = %v, want a refusal of --roots-file with --write-roots-file", err)
	}
}

// Roots-reload spec R8: --max-tasks given explicitly is written into the file.
func TestWriteRootsFileWritesMaxTasks(t *testing.T) {
	dir := t.TempDir()
	with := filepath.Join(dir, "with.json")
	c := rootsCfg("/a", "", false, false)
	c.WriteRootsFile, c.MaxTasks = with, 6
	if err := writeRootsFileAction(c, map[string]bool{"roots": true, "max-tasks": true}); err != nil {
		t.Fatal(err)
	}
	back, err := resolveRoots(rootsCfg(".", with, false, false), nil)
	if err != nil || back.MaxTasks != 6 {
		t.Fatalf("explicit --max-tasks: %+v %v", back, err)
	}
	without := filepath.Join(dir, "without.json")
	c = rootsCfg("/a", "", false, false)
	c.WriteRootsFile, c.MaxTasks = without, 6
	if err := writeRootsFileAction(c, map[string]bool{"roots": true}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(without); strings.Contains(string(b), "max_tasks") {
		t.Fatalf("--max-tasks not given, yet written: %s", b)
	}
}

// The writer refuses a max_tasks its own reader would refuse, rather than
// leave a file the runner will not start on.
func TestWriteRootsFileRefusesMaxTasksOutOfRange(t *testing.T) {
	for _, n := range []int{0, protocol.MaxRunnerTasks + 1} {
		out := filepath.Join(t.TempDir(), "roots.json")
		c := rootsCfg("/a", "", false, false)
		c.WriteRootsFile, c.MaxTasks = out, n
		err := writeRootsFileAction(c, map[string]bool{"roots": true, "max-tasks": true})
		if err == nil || !strings.Contains(err.Error(), "--max-tasks") {
			t.Fatalf("max-tasks %d: err = %v", n, err)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("max-tasks %d: a file was written (%v)", n, err)
		}
	}
}

// --roots-remote-edit writes the key that lets a client change the file, and
// without it the file does not agree to that.
func TestWriteRootsFileRemoteEdit(t *testing.T) {
	for _, on := range []bool{true, false} {
		file := filepath.Join(t.TempDir(), "roots.json")
		c := rootsCfg("/a", "", false, false)
		c.WriteRootsFile, c.RootsRemoteEdit = file, on
		if err := writeRootsFileAction(c, map[string]bool{"roots": true}); err != nil {
			t.Fatal(err)
		}
		back, err := resolveRoots(rootsCfg(".", file, false, false), nil)
		b, _ := os.ReadFile(file)
		if err != nil || back.RemoteEdit != on || strings.Contains(string(b), "remote_edit") != on {
			t.Fatalf("remote edit %v: %+v %v\n%s", on, back, err, b)
		}
	}
}
