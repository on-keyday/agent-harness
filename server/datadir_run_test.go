package server

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
)

// A data directory an older server left readable by others is private once the
// server is up, and what it held still loads.
func TestRun_MakesAnOldDataDirPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits")
	}
	dir := filepath.Join(t.TempDir(), "data")
	board, err := agentboard.OpenFileStore(filepath.Join(dir, "board"), 0)
	must(t, err)
	must(t, board.SetRetention("t", agentboard.Retention{Forever: true, SetAt: time.Now()}))
	must(t, board.Close())
	for _, n := range []string{"events.log", "held/x.frames", "logs/old.log"} {
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, n)), 0o755))
		must(t, os.WriteFile(filepath.Join(dir, n), nil, 0o644))
	}
	each := func(do func(path string, isDir bool)) {
		must(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil {
				do(p, d.IsDir())
			}
			return err
		}))
	}
	each(func(p string, isDir bool) {
		m := os.FileMode(0o644)
		if isDir {
			m = 0o755
		}
		must(t, os.Chmod(p, m))
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- New(Config{Addr: addr, DataDir: dir}).Run(ctx) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the server did not come up")
		}
	}
	seen := 0
	each(func(p string, isDir bool) {
		seen++
		fi, err := os.Stat(p)
		must(t, err)
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s: mode %v", p, fi.Mode())
		}
	})
	if seen < 8 {
		t.Fatalf("only %d entries seen", seen)
	}
	cancel()
	<-done
	board, err = agentboard.OpenFileStore(filepath.Join(dir, "board"), 0)
	must(t, err)
	defer board.Close()
	if ts, err := board.Load(10); err != nil || len(ts) != 1 || ts[0].Name != "t" {
		t.Fatalf("the board after it: %v, %v", ts, err)
	}
}
