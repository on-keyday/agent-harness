//go:build linux

package main

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/on-keyday/agent-harness/sandboxvm"

	"github.com/on-keyday/agent-harness/internal/landlock"
)

func fakeGuest(t *testing.T, frames func(c net.Conn)) net.Conn {
	host, g := net.Pipe()
	go func() {
		// Drain what the host sends (stdin) so its writes never block.
		go func() {
			for {
				if _, _, err := sandboxvm.ReadFrame(g); err != nil {
					return
				}
			}
		}()
		frames(g)
	}()
	t.Cleanup(func() { host.Close(); g.Close() })
	return host
}

func TestRelayPipes(t *testing.T) {
	c := fakeGuest(t, func(g net.Conn) {
		sandboxvm.WriteFrame(g, sandboxvm.FrameStdout, []byte("out"))
		sandboxvm.WriteFrame(g, sandboxvm.FrameStderr, []byte("err"))
		sandboxvm.WriteFrame(g, sandboxvm.FrameSyncDone, nil)
		b, _ := sandboxvm.Exit{Code: 7}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameExit, b)
	})
	var out, errb bytes.Buffer
	recv := &sandboxvm.Receiver{Worktree: t.TempDir(), Record: sandboxvm.Record{}}
	code, synced, err := relay(c, bytes.NewReader(nil), &out, &errb, nil, recv)
	if err != nil || code != 7 || !synced || out.String() != "out" || errb.String() != "err" {
		t.Fatalf("code %d synced %v err %v out %q stderr %q", code, synced, err, out.String(), errb.String())
	}
}

func TestRelayAppliesSync(t *testing.T) {
	wt := t.TempDir()
	c := fakeGuest(t, func(g net.Conn) {
		b, _ := sandboxvm.SyncFile{Path: "made", Mode: 0o644, Total: 2, Data: []byte("hi")}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameSyncFile, b)
		sandboxvm.WriteFrame(g, sandboxvm.FrameSyncDone, nil)
		e, _ := sandboxvm.Exit{Code: 0}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameExit, e)
	})
	recv := &sandboxvm.Receiver{Worktree: wt, Record: sandboxvm.Record{}}
	_, synced, err := relay(c, bytes.NewReader(nil), &bytes.Buffer{}, &bytes.Buffer{}, nil, recv)
	if err != nil || !synced {
		t.Fatalf("synced %v err %v", synced, err)
	}
	if got, _ := os.ReadFile(filepath.Join(wt, "made")); string(got) != "hi" {
		t.Fatalf("made = %q", got)
	}
}

// A live round's end (stage 3) is not the final sync: the reaper must still
// rescue when no sync_done follows.
func TestRelaySyncRoundIsNotSynced(t *testing.T) {
	wt := t.TempDir()
	c := fakeGuest(t, func(g net.Conn) {
		b, _ := sandboxvm.SyncFile{Path: "made", Mode: 0o644, Total: 2, Data: []byte("hi")}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameSyncFile, b)
		sandboxvm.WriteFrame(g, sandboxvm.FrameSyncRound, nil)
		e, _ := sandboxvm.Exit{Code: 0}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameExit, e)
	})
	recv := &sandboxvm.Receiver{Worktree: wt, Record: sandboxvm.Record{}}
	_, synced, err := relay(c, bytes.NewReader(nil), &bytes.Buffer{}, &bytes.Buffer{}, nil, recv)
	if err != nil || synced {
		t.Fatalf("synced %v err %v", synced, err)
	}
	if got, _ := os.ReadFile(filepath.Join(wt, "made")); string(got) != "hi" {
		t.Fatalf("made = %q", got)
	}
}

// Review of stage 3, I5: each round saves the moving record where the
// reaper's rescue reads it.
func TestRelaySavesRecordOnRound(t *testing.T) {
	wt := t.TempDir()
	recPath := filepath.Join(t.TempDir(), "record.json")
	c := fakeGuest(t, func(g net.Conn) {
		b, _ := sandboxvm.SyncFile{Path: "made", Mode: 0o644, Total: 2, Data: []byte("hi")}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameSyncFile, b)
		sandboxvm.WriteFrame(g, sandboxvm.FrameSyncRound, nil)
		e, _ := sandboxvm.Exit{Code: 0}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameExit, e)
	})
	recv := &sandboxvm.Receiver{Worktree: wt, Record: sandboxvm.Record{}, RecordPath: recPath}
	if _, _, err := relay(c, bytes.NewReader(nil), &bytes.Buffer{}, &bytes.Buffer{}, nil, recv); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(recPath); err != nil || !bytes.Contains(b, []byte(`"made"`)) {
		t.Fatalf("record.json: %s %v", b, err)
	}
}

// M-c: a run that ends without its final sync still saves the record the
// rounds moved, for the rescue.
func TestRelaySavesRecordAtExitWithoutSyncDone(t *testing.T) {
	wt := t.TempDir()
	recPath := filepath.Join(t.TempDir(), "record.json")
	c := fakeGuest(t, func(g net.Conn) {
		b, _ := sandboxvm.SyncFile{Path: "made", Mode: 0o644, Total: 2, Data: []byte("hi")}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameSyncFile, b)
		e, _ := sandboxvm.Exit{Code: 0}.Encode()
		sandboxvm.WriteFrame(g, sandboxvm.FrameExit, e)
	})
	recv := &sandboxvm.Receiver{Worktree: wt, Record: sandboxvm.Record{}, RecordPath: recPath}
	if _, synced, err := relay(c, bytes.NewReader(nil), &bytes.Buffer{}, &bytes.Buffer{}, nil, recv); err != nil || synced {
		t.Fatalf("synced %v err %v", synced, err)
	}
	if b, err := os.ReadFile(recPath); err != nil || !bytes.Contains(b, []byte(`"made"`)) {
		t.Fatalf("record.json: %s %v", b, err)
	}
}

func TestRelayRefusesHostFrames(t *testing.T) {
	c := fakeGuest(t, func(g net.Conn) {
		sandboxvm.WriteFrame(g, sandboxvm.FrameManifest, []byte("{}"))
	})
	_, _, err := relay(c, bytes.NewReader(nil), &bytes.Buffer{}, &bytes.Buffer{}, nil, &sandboxvm.Receiver{Worktree: t.TempDir()})
	if err == nil {
		t.Fatal("a guest sending a Manifest frame was accepted")
	}
}

func TestRestrictWritesBlocksOutside(t *testing.T) {
	if landlock.ABI() < 1 {
		t.Skip("no Landlock")
	}
	in, out := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(out, "readable"), []byte("x"), 0o644)
	self, _ := os.Executable()
	cmd := exec.Command(self, "-test.run=TestRestrictWritesChild")
	cmd.Env = append(os.Environ(), "RW_CHILD_IN="+in, "RW_CHILD_OUT="+out)
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, b)
	}
	if bytes.Contains(b, []byte("child: cgo-skip")) {
		t.Skip("cgo test binary: make test runs this again with CGO_ENABLED=0")
	}
	if !bytes.Contains(b, []byte("child: restricted-ok")) {
		t.Fatalf("the child did not report its checks:\n%s", b)
	}
}

func TestRestrictWritesChild(t *testing.T) {
	in, out := os.Getenv("RW_CHILD_IN"), os.Getenv("RW_CHILD_OUT")
	if in == "" {
		t.Skip("child only")
	}
	if err := restrictWrites([]string{in}); err == errCgoBuild {
		fmt.Println("child: cgo-skip")
		t.Skip("cgo test binary")
	} else if err != nil {
		t.Fatal(err)
	}
	// Every thread is restricted: try from fresh goroutines too.
	done := make(chan error, 3)
	go func() { done <- os.WriteFile(filepath.Join(in, "w"), []byte("x"), 0o644) }()
	go func() {
		if err := os.WriteFile(filepath.Join(out, "w"), []byte("x"), 0o644); err == nil {
			done <- os.ErrInvalid
			return
		}
		done <- nil
	}()
	go func() { _, err := os.ReadFile(filepath.Join(out, "readable")); done <- err }()
	if err := exec.Command("true").Run(); err != nil { // a child's stdio is /dev/null, opened for writing
		t.Fatalf("a child cannot start: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	fmt.Println("child: restricted-ok")
}
