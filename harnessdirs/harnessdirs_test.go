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
