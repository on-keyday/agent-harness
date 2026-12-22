// Package testsh runs the tests' fake agents and hooks, which are POSIX shell
// scripts, on Windows too. Windows starts no script by its #! line, so there a
// script is an argument of the sh.exe that comes with Git for Windows.
package testsh

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// NoShell starts the skip reason of a test that found no sh on Windows. The
// Windows CI job fails on it (scripts/go_test_report.py): the runner has one.
const NoShell = "no sh on PATH"

// Shell is a POSIX shell to start directly: /bin/sh, or on Windows the sh on
// PATH. A Windows machine without one skips the test.
func Shell(t testing.TB) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return "/bin/sh"
	}
	p, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("%s (Git for Windows has one in usr\\bin): %v", NoShell, err)
	}
	return p
}

// Script is the argv that runs the script at path: the script itself, or on
// Windows sh and the script.
func Script(t testing.TB, path string) []string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return []string{path}
	}
	return []string{Shell(t), filepath.ToSlash(path)}
}

// Word is path as one word of a shell script. Unquoted, a Windows path loses
// its backslashes.
func Word(path string) string {
	return "'" + strings.ReplaceAll(filepath.ToSlash(path), "'", `'\''`) + "'"
}
