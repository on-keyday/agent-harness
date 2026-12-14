//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// checkPushableLocal must decide without opening the source: os.Open on a
// FIFO blocks until a writer appears. A hang here fails the test by timeout.
func TestCheckPushableLocal(t *testing.T) {
	tmp := t.TempDir()
	reg := filepath.Join(tmp, "f.txt")
	if err := os.WriteFile(reg, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(reg, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(tmp, "myfifo")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		path    string
		wantErr string // "" = accepted
	}{
		{reg, ""},
		{link, ""}, // a link to a regular file pushes that file
		{tmp, "is a directory (use -r/--recursive)"},
		{fifo, "is not a regular file"},
		{filepath.Join(tmp, "missing"), "stat local"},
	} {
		err := checkPushableLocal(tc.path)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.path, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: err = %v, want containing %q", tc.path, err, tc.wantErr)
		}
	}
}
