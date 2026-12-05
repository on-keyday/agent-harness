//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

func TestBindAllCreatesTargets(t *testing.T) {
	root := t.TempDir()
	dst := filepath.Join(root, "usr/local/bin/harness-cli")
	var got [][2]string
	err := bindAll([]sandboxvm.Bind{{Src: "/run/sandbox-progs/0/harness-cli", Dst: dst}}, func(string) bool { return false }, func(src, dst string) error {
		got = append(got, [2]string{src, dst})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dst); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("target not made: %v", err)
	}
	if len(got) != 1 || got[0] != [2]string{"/run/sandbox-progs/0/harness-cli", dst} {
		t.Fatalf("mounts %v", got)
	}
	boom := errors.New("boom")
	if err := bindAll([]sandboxvm.Bind{{Src: "/s", Dst: filepath.Join(root, "x")}}, func(string) bool { return false }, func(string, string) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("error not returned: %v", err)
	}
}

func TestBindAllDirectory(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "home/u/.nvm/pkg")
	called := false
	err := bindAll([]sandboxvm.Bind{{Src: "/run/sandbox-progs/0/pkg", Dst: dst}}, func(string) bool { return true },
		func(string, string) error { called = true; return nil })
	if err != nil || !called {
		t.Fatalf("err %v called %v", err, called)
	}
	if fi, err := os.Stat(dst); err != nil || !fi.IsDir() {
		t.Fatalf("directory target not made: %v %v", fi, err)
	}
}
