//go:build linux

package main

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

func TestHangupBeforeConnect(t *testing.T) {
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sigs := make(chan os.Signal, 1)
	go func() { time.Sleep(200 * time.Millisecond); sigs <- syscall.SIGHUP }()
	start := time.Now()
	conn, sig, err := waitGuest(ln, 30*time.Second, make(chan struct{}), sigs)
	if conn != nil || sig != syscall.SIGHUP || err != nil {
		t.Fatalf("conn %v sig %v err %v", conn, sig, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestRelayForwardsHangup(t *testing.T) {
	host, g := net.Pipe()
	defer host.Close()
	got := make(chan sandboxvm.FrameType, 8)
	go func() {
		for {
			typ, _, err := sandboxvm.ReadFrame(g)
			if err != nil {
				return
			}
			got <- typ
			if typ == sandboxvm.FrameHangup {
				sandboxvm.WriteFrame(g, sandboxvm.FrameSyncDone, nil)
				b, _ := sandboxvm.Exit{Code: 129}.Encode()
				sandboxvm.WriteFrame(g, sandboxvm.FrameExit, b)
			}
		}
	}()
	hang := make(chan struct{})
	go func() { time.Sleep(100 * time.Millisecond); close(hang) }()
	never, _ := net.Pipe() // a stdin that never yields
	code, synced, err := relay(host, never, &bytes.Buffer{}, &bytes.Buffer{}, nil, &sandboxvm.Receiver{Worktree: t.TempDir()}, hang)
	if err != nil || code != 129 || !synced {
		t.Fatalf("code %d synced %v err %v", code, synced, err)
	}
}
