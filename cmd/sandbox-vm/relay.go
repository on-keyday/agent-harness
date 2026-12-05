//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

// relay carries one run: stdin and size changes to the guest; the agent's
// output, log lines and the sync from it, the sync into recv. It returns at
// the guest's Exit frame. synced reports that SyncDone arrived with every
// change applied (or refused/conflicted, which is logged): the reaper then
// has nothing to rescue. A frame the guest may not send ends the relay with
// an error. hangup, when it fires, is passed on as a Hangup frame.
func relay(conn net.Conn, stdin io.Reader, stdout, stderr io.Writer, winch <-chan [2]uint16, recv *sandboxvm.Receiver, hangup ...<-chan struct{}) (int, bool, error) {
	var wmu sync.Mutex
	send := func(t sandboxvm.FrameType, b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		return sandboxvm.WriteFrame(conn, t, b)
	}
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := stdin.Read(buf)
			if n > 0 && send(sandboxvm.FrameStdin, buf[:n]) != nil {
				return
			}
			if err != nil {
				send(sandboxvm.FrameStdinEOF, nil)
				return
			}
		}
	}()
	if winch != nil {
		go func() {
			for sz := range winch {
				b, _ := sandboxvm.Winsize{Rows: sz[0], Cols: sz[1]}.Encode()
				if send(sandboxvm.FrameWinsize, b) != nil {
					return
				}
			}
		}()
	}
	for _, h := range hangup {
		go func(h <-chan struct{}) {
			<-h
			send(sandboxvm.FrameHangup, nil)
		}(h)
	}
	defer recv.Close()
	synced := false
	// A run that ends without its final sync leaves the rescue to compare
	// against what the rounds brought (final review of stage 3, M-c).
	defer func() {
		if !synced && recv.RecordPath != "" {
			recv.SaveRecord(recv.RecordPath)
		}
	}()
	for {
		t, b, err := sandboxvm.ReadFrame(conn)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("the guest closed the connection before its exit code")
			}
			return -1, synced, err
		}
		switch t {
		case sandboxvm.FrameStdout:
			stdout.Write(b)
		case sandboxvm.FrameStderr:
			stderr.Write(b)
		case sandboxvm.FrameLog:
			fmt.Fprintf(stderr, "[sandbox-vm] %s\n", b)
		case sandboxvm.FrameSyncFile:
			var s sandboxvm.SyncFile
			if err := s.Decode(b); err != nil {
				return -1, false, err
			}
			if _, err := recv.File(s.Path, s.Mode, int64(s.Offset), int64(s.Total), s.Data); err != nil {
				return -1, false, err
			}
		case sandboxvm.FrameSyncSymlink:
			var s sandboxvm.SyncSymlink
			if err := s.Decode(b); err != nil {
				return -1, false, err
			}
			if _, err := recv.Symlink(s.Path, s.Target); err != nil {
				return -1, false, err
			}
		case sandboxvm.FrameSyncDir:
			var s sandboxvm.SyncDir
			if err := s.Decode(b); err != nil {
				return -1, false, err
			}
			if _, err := recv.Dir(s.Path, s.Mode); err != nil {
				return -1, false, err
			}
		case sandboxvm.FrameSyncDelete:
			var s sandboxvm.SyncDelete
			if err := s.Decode(b); err != nil {
				return -1, false, err
			}
			if _, err := recv.Delete(s.Path); err != nil {
				return -1, false, err
			}
		case sandboxvm.FrameSyncDone:
			synced = true
		case sandboxvm.FrameSyncRound:
			// One live round (stage 3): applied as it came; the final sync is
			// still to come, and only it makes the rescue unnecessary. The
			// rescue then compares against what the rounds brought.
			if recv.RecordPath != "" {
				if err := recv.SaveRecord(recv.RecordPath); err != nil {
					fmt.Fprintf(stderr, "[sandbox-vm] saving the sync record: %v\n", err)
				}
			}
		case sandboxvm.FrameExit:
			var e sandboxvm.Exit
			if err := e.Decode(b); err != nil {
				return -1, synced, err
			}
			return int(e.Code), synced, nil
		default:
			return -1, false, fmt.Errorf("the guest sent a %v frame, which only the host sends", t)
		}
	}
}
