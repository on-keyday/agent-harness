package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// directShell is a call of objtrsf's RemoteShell on some stream: a receiver
// other than this package (cli.RemoteShell is the call every site makes).
var directShell = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\.RemoteShell(With)?\(`)

// Every attach hands the terminal to a session through RemoteShell(stream,
// render), so the rendered attach reaches every site and none keeps the raw
// splice by calling objtrsf directly (rendered-attach plan, Task 3).
func TestOnlyRemoteShellCallsObjtrsfsRemoteShell(t *testing.T) {
	var bad []string
	for _, dir := range []string{".", "../tui"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") || filepath.Base(f) == "remote_shell_native.go" {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range directShell.FindAllStringSubmatch(string(b), -1) {
				if m[1] != "cli" {
					bad = append(bad, f+": "+m[0])
				}
			}
		}
	}
	if len(bad) > 0 {
		t.Fatalf("these call objtrsf's RemoteShell directly; call cli.RemoteShell(stream, render): %v", bad)
	}
}
