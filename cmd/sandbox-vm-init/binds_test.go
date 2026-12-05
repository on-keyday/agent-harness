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
	err := bindAll([]sandboxvm.Bind{{Src: "/run/sandbox-progs/0/harness-cli", Dst: dst}}, func(src, dst string) error {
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
	if err := bindAll([]sandboxvm.Bind{{Src: "/s", Dst: filepath.Join(root, "x")}}, func(string, string) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("error not returned: %v", err)
	}
}
