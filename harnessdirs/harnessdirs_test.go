package harnessdirs

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestCacheIsHarnessUnderTheUserCacheDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME is read on Linux")
	}
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	got, err := Cache()
	if err != nil || got != filepath.Join(dir, "harness") {
		t.Fatalf("Cache() = %q, %v; want %q", got, err, filepath.Join(dir, "harness"))
	}
}

func TestConfigIgnoresXDGConfigHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "elsewhere"))
	got, err := Config()
	if want := filepath.Join(home, ".config", "harness"); err != nil || got != want {
		t.Fatalf("Config() = %q, %v; want %q", got, err, want)
	}
}

// State mirrors scripts/harness_dirs.sh: an absolute XDG_STATE_HOME, else
// <home>/.local/state (a relative value is ignored, as the XDG spec says).
func TestStateFollowsXDGStateHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	abs := filepath.Join(home, "st")
	for _, tc := range []struct{ xdg, want string }{
		{abs, filepath.Join(abs, "harness")},
		{"relative/st", filepath.Join(home, ".local", "state", "harness")},
		{"", filepath.Join(home, ".local", "state", "harness")},
	} {
		t.Setenv("XDG_STATE_HOME", tc.xdg)
		if got, err := State(); err != nil || got != tc.want {
			t.Errorf("XDG_STATE_HOME=%q: State() = %q, %v; want %q", tc.xdg, got, err, tc.want)
		}
	}
}

func TestGitUserConfigFollowsXDGConfigHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	if got, err := GitUserConfig(); err != nil || got != filepath.Join(home, ".config", "git") {
		t.Fatalf("GitUserConfig() = %q, %v", got, err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "x"))
	if got, err := GitUserConfig(); err != nil || got != filepath.Join(home, "x", "git") {
		t.Fatalf("GitUserConfig() = %q, %v", got, err)
	}
}
