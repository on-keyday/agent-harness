//go:build linux

package main

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

// guest runs runSession on one end of a pipe and returns the host end plus a
// channel with runSession's result.
func guest(t *testing.T, m sandboxvm.Manifest, rec ...sandboxvm.Record) (net.Conn, chan int) {
	t.Helper()
	host, g := net.Pipe()
	done := make(chan int, 1)
	go func() {
		r := sandboxvm.Record{}
		if len(rec) > 0 {
			r = rec[0]
		}
		code, err := runSession(g, m, r, startAgent)
		if err != nil {
			t.Errorf("runSession: %v", err)
		}
		g.Close()
		done <- code
	}()
	t.Cleanup(func() { host.Close() })
	return host, done
}

func manifest(t *testing.T, script string) sandboxvm.Manifest {
	t.Helper()
	wt := t.TempDir()
	return sandboxvm.Manifest{UID: os.Getuid(), GID: os.Getgid(), Home: wt, Cwd: wt, Worktree: wt,
		Env: []string{"PATH=/usr/bin:/bin"}, Argv: []string{"/bin/sh", "-c", script}}
}

type frame struct {
	t sandboxvm.FrameType
	p []byte
}

// collect reads frames until Exit (included) or a timeout.
func collect(t *testing.T, c net.Conn) []frame {
	t.Helper()
	var out []frame
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		typ, p, err := sandboxvm.ReadFrame(c)
		if err != nil {
			t.Fatalf("after %d frames: %v", len(out), err)
		}
		out = append(out, frame{typ, p})
		if typ == sandboxvm.FrameExit {
			return out
		}
	}
}

func joined(fs []frame, typ sandboxvm.FrameType) []byte {
	var b []byte
	for _, f := range fs {
		if f.t == typ {
			b = append(b, f.p...)
		}
	}
	return b
}

func exitCode(t *testing.T, fs []frame) int32 {
	var e sandboxvm.Exit
	if err := e.Decode(fs[len(fs)-1].p); err != nil {
		t.Fatal(err)
	}
	return e.Code
}

func TestSessionPipesModeIsByteClean(t *testing.T) {
	c, done := guest(t, manifest(t, `printf '{"a":1}\n'; printf err >&2; exit 3`))
	fs := collect(t, c)
	if got := joined(fs, sandboxvm.FrameStdout); string(got) != "{\"a\":1}\n" {
		t.Fatalf("stdout = %q", got)
	}
	if got := joined(fs, sandboxvm.FrameStderr); string(got) != "err" {
		t.Fatalf("stderr = %q", got)
	}
	if code := exitCode(t, fs); code != 3 {
		t.Fatalf("exit = %d, want 3", code)
	}
	if code := <-done; code != 3 {
		t.Fatalf("runSession returned %d", code)
	}
}

func TestSessionStdinEOF(t *testing.T) {
	c, _ := guest(t, manifest(t, `cat`))
	go func() {
		sandboxvm.WriteFrame(c, sandboxvm.FrameStdin, []byte("hi"))
		sandboxvm.WriteFrame(c, sandboxvm.FrameStdinEOF, nil)
	}()
	fs := collect(t, c)
	if got := joined(fs, sandboxvm.FrameStdout); string(got) != "hi" {
		t.Fatalf("stdout = %q", got)
	}
	if code := exitCode(t, fs); code != 0 {
		t.Fatalf("exit = %d", code)
	}
}

func TestSessionSyncsChangesBeforeExit(t *testing.T) {
	m := manifest(t, `echo new > new.txt; rm old.txt; mkdir emptydir`)
	if err := os.WriteFile(filepath.Join(m.Worktree, "old.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := sandboxvm.BuildRecord(m.Worktree)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := guest(t, m, rec)
	fs := collect(t, c)
	var order []string
	for _, f := range fs {
		switch f.t {
		case sandboxvm.FrameSyncFile:
			var s sandboxvm.SyncFile
			if err := s.Decode(f.p); err != nil {
				t.Fatal(err)
			}
			order = append(order, "file:"+s.Path+":"+string(s.Data))
		case sandboxvm.FrameSyncDelete:
			var s sandboxvm.SyncDelete
			s.Decode(f.p)
			order = append(order, "delete:"+s.Path)
		case sandboxvm.FrameSyncDir:
			var s sandboxvm.SyncDir
			s.Decode(f.p)
			order = append(order, "dir:"+s.Path)
		case sandboxvm.FrameSyncDone:
			order = append(order, "done")
		case sandboxvm.FrameExit:
			order = append(order, "exit")
		}
	}
	got := strings.Join(order, " ")
	for _, want := range []string{"file:new.txt:new\n", "delete:old.txt", "dir:emptydir"} {
		if !strings.Contains(got, want) {
			t.Fatalf("frames %q lack %q", got, want)
		}
	}
	if !strings.HasSuffix(got, "done exit") {
		t.Fatalf("frames %q do not end with done, exit", got)
	}
}

func TestSessionHangupSyncsAtOnce(t *testing.T) {
	m := manifest(t, `echo made > made.txt; exec sleep 60`)
	c, _ := guest(t, m)
	time.Sleep(300 * time.Millisecond)
	start := time.Now()
	go sandboxvm.WriteFrame(c, sandboxvm.FrameHangup, nil)
	fs := collect(t, c)
	var sawDone bool
	for _, f := range fs {
		if f.t == sandboxvm.FrameSyncDone {
			sawDone = true
		}
	}
	if !sawDone || !bytes.Contains(joinedSync(t, fs), []byte("made.txt")) {
		t.Fatalf("no sync of made.txt before exit: %v", fs)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("hangup to exit took %v", d)
	}
}

func joinedSync(t *testing.T, fs []frame) []byte {
	var b []byte
	for _, f := range fs {
		if f.t == sandboxvm.FrameSyncFile {
			var s sandboxvm.SyncFile
			if err := s.Decode(f.p); err != nil {
				t.Fatal(err)
			}
			b = append(b, s.Path...)
		}
	}
	return b
}

func TestSessionTTYWinsize(t *testing.T) {
	if _, err := os.Stat("/dev/ptmx"); err != nil {
		t.Skip("no /dev/ptmx")
	}
	m := manifest(t, `stty size`)
	m.TTY, m.Rows, m.Cols = true, 30, 100
	c, _ := guest(t, m)
	fs := collect(t, c)
	if got := joined(fs, sandboxvm.FrameStdout); !strings.Contains(string(got), "30 100") {
		t.Fatalf("stdout = %q, want the 30x100 size", got)
	}
}
