//go:build linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

// Findings of the interim review of Tasks 4-6, one test each.

func has(fs []frame, typ sandboxvm.FrameType) bool {
	for _, f := range fs {
		if f.t == typ {
			return true
		}
	}
	return false
}

func TestSyncRefusesDeletionsOffAMountPoint(t *testing.T) { // C2
	syncRequiresMount = true
	defer func() { syncRequiresMount = false }()
	m := manifest(t, `true`)
	os.WriteFile(filepath.Join(m.Worktree, "a.txt"), []byte("a"), 0o644)
	rec, _ := sandboxvm.BuildRecord(m.Worktree)
	os.Remove(filepath.Join(m.Worktree, "a.txt")) // as if the disk never mounted
	c, _ := guest(t, m, rec)
	fs := collect(t, c)
	if has(fs, sandboxvm.FrameSyncDelete) || has(fs, sandboxvm.FrameSyncDone) {
		t.Fatal("a worktree that is not the mounted disk was synced")
	}
	if !has(fs, sandboxvm.FrameLog) {
		t.Fatal("no log line")
	}
}

func TestSyncAbortsOnScanError(t *testing.T) { // I1
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	m := manifest(t, `mkdir closed && touch closed/x && chmod 000 closed`)
	t.Cleanup(func() { os.Chmod(filepath.Join(m.Worktree, "closed"), 0o755) })
	c, _ := guest(t, m)
	fs := collect(t, c)
	if has(fs, sandboxvm.FrameSyncDone) {
		t.Fatal("SyncDone after a scan that could not read the tree")
	}
}

func TestSendFileNeverPads(t *testing.T) { // I2
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	os.WriteFile(p, []byte("short"), 0o644)
	var sent int
	send := func(t sandboxvm.FrameType, b []byte) error { sent++; return nil }
	f, _ := os.Open(p)
	defer f.Close()
	if err := sendOpenFile(send, f, "f", 0o644, 100); err != errTorn {
		t.Fatalf("err = %v, want errTorn", err)
	}
}

func TestSyncSkipsOverLimit(t *testing.T) { // I3
	m := manifest(t, `head -c 100 /dev/zero > big; echo hi > small`)
	m.SyncLimit = 50
	c, _ := guest(t, m)
	fs := collect(t, c)
	var names []string
	for _, f := range fs {
		if f.t == sandboxvm.FrameSyncFile {
			var s sandboxvm.SyncFile
			s.Decode(f.p)
			names = append(names, s.Path)
		}
	}
	if len(names) != 1 || names[0] != "small" {
		t.Fatalf("synced %v, want only small", names)
	}
	if !has(fs, sandboxvm.FrameSyncDone) || !has(fs, sandboxvm.FrameLog) {
		t.Fatal("want SyncDone and a log line for the skipped file")
	}
}

func TestHangupNotStuckBehindStdin(t *testing.T) { // M2
	m := manifest(t, `exec sleep 60`) // never reads stdin
	c, _ := guest(t, m)
	go func() {
		chunk := bytes.Repeat([]byte("x"), 32<<10)
		for i := 0; i < 16; i++ { // 512 KiB: far more than a pipe holds
			sandboxvm.WriteFrame(c, sandboxvm.FrameStdin, chunk)
		}
		sandboxvm.WriteFrame(c, sandboxvm.FrameHangup, nil)
	}()
	start := time.Now()
	fs := collect(t, c)
	if !has(fs, sandboxvm.FrameSyncDone) {
		t.Fatal("no sync")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("hangup took %v behind unread stdin", d)
	}
}
