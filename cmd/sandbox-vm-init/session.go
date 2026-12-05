//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/on-keyday/agent-harness/sandboxvm"
)

// agentProc is the started agent. PTY is set in TTY mode, Stdin/Stdout/Stderr
// otherwise. Wait returns its exit code (128+signal when killed); as PID 1 it
// is answered by the reaper (main.go), which also collects every orphan.
type agentProc struct {
	PID    int
	PTY    *os.File
	Stdin  io.WriteCloser
	Stdout io.Reader
	Stderr io.Reader
	Wait   func() int
}

// waitPID, when set (PID 1), answers agentProc.Wait instead of exec.Cmd.Wait,
// whose wait4 would race the reaper's wait4(-1).
var waitPID func(pid int) int

func statusCode(ws syscall.WaitStatus) int {
	if ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ws.ExitStatus()
}

// startAgent starts m.Argv as m.UID:m.GID in m.Cwd, in a process group (a
// session with a controlling terminal in TTY mode) of its own.
func startAgent(m sandboxvm.Manifest) (*agentProc, error) {
	if len(m.Argv) == 0 {
		return nil, errors.New("manifest has no argv")
	}
	cmd := exec.Command(m.Argv[0], m.Argv[1:]...)
	cmd.Dir = m.Cwd
	cmd.Env = m.Env
	if !hasEnv(m.Env, "HOME") {
		cmd.Env = append(cmd.Env, "HOME="+m.Home)
	}
	cred := &syscall.Credential{Uid: uint32(m.UID), Gid: uint32(m.GID), NoSetGroups: os.Getuid() != 0}
	p := &agentProc{}
	if m.TTY {
		f, err := pty.StartWithAttrs(cmd, &pty.Winsize{Rows: m.Rows, Cols: m.Cols},
			&syscall.SysProcAttr{Setsid: true, Setctty: true, Credential: cred})
		if err != nil {
			return nil, err
		}
		p.PTY = f
	} else {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: cred}
		var err error
		if p.Stdin, err = cmd.StdinPipe(); err != nil {
			return nil, err
		}
		if p.Stdout, err = cmd.StdoutPipe(); err != nil {
			return nil, err
		}
		if p.Stderr, err = cmd.StderrPipe(); err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
	}
	p.PID = cmd.Process.Pid
	if waitPID != nil {
		p.Wait = func() int { return waitPID(p.PID) }
	} else {
		p.Wait = func() int {
			cmd.Wait()
			return statusCode(cmd.ProcessState.Sys().(syscall.WaitStatus))
		}
	}
	return p, nil
}

func hasEnv(env []string, name string) bool {
	for _, e := range env {
		if strings.HasPrefix(e, name+"=") {
			return true
		}
	}
	return false
}

// runSession runs the agent and relays it over conn: its output out, the
// host's input, size changes and hangup in. When the agent ends, or at once
// on a hangup, it sends every change of the worktree (sync frames, then
// SyncDone) and finally Exit.
func runSession(conn io.ReadWriter, m sandboxvm.Manifest, rec sandboxvm.Record, start func(sandboxvm.Manifest) (*agentProc, error)) (int, error) {
	var wmu sync.Mutex
	send := func(t sandboxvm.FrameType, b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		return sandboxvm.WriteFrame(conn, t, b)
	}
	sendExit := func(code int) error {
		b, _ := sandboxvm.Exit{Code: int32(code)}.Encode()
		return send(sandboxvm.FrameExit, b)
	}
	p, err := start(m)
	if err != nil {
		send(sandboxvm.FrameLog, []byte("sandbox-vm-init: cannot start the agent: "+err.Error()))
		if err := syncOut(send, m.Worktree, rec); err != nil {
			return 127, err
		}
		return 127, sendExit(127)
	}

	var outWG sync.WaitGroup
	pump := func(r io.Reader, t sandboxvm.FrameType) {
		outWG.Add(1)
		go func() {
			defer outWG.Done()
			buf := make([]byte, 32<<10)
			for {
				n, err := r.Read(buf)
				if n > 0 && send(t, buf[:n]) != nil {
					return
				}
				if err != nil {
					return
				}
			}
		}()
	}
	if p.PTY != nil {
		pump(p.PTY, sandboxvm.FrameStdout)
	} else {
		pump(p.Stdout, sandboxvm.FrameStdout)
		pump(p.Stderr, sandboxvm.FrameStderr)
	}

	hangup := make(chan struct{})
	var once sync.Once
	hang := func() { once.Do(func() { close(hangup) }) }
	exited := make(chan int, 1)
	go func() { exited <- p.Wait() }()
	go func() {
		for {
			t, b, err := sandboxvm.ReadFrame(conn)
			if err != nil {
				hang() // the host is gone: as good as a hangup
				return
			}
			switch t {
			case sandboxvm.FrameStdin:
				if p.PTY != nil {
					p.PTY.Write(b)
				} else {
					p.Stdin.Write(b)
				}
			case sandboxvm.FrameStdinEOF:
				if p.Stdin != nil {
					p.Stdin.Close()
				}
			case sandboxvm.FrameWinsize:
				var w sandboxvm.Winsize
				if w.Decode(b) == nil && p.PTY != nil {
					pty.Setsize(p.PTY, &pty.Winsize{Rows: w.Rows, Cols: w.Cols})
				}
			case sandboxvm.FrameHangup:
				hang()
			}
		}
	}()

	code := -1
	select {
	case code = <-exited:
		waitTimeout(&outWG, 2*time.Second) // what it printed precedes the sync
	case <-hangup:
		syscall.Kill(-p.PID, syscall.SIGHUP)
	}
	if err := syncOut(send, m.Worktree, rec); err != nil {
		return code, err
	}
	if code < 0 {
		select {
		case code = <-exited:
		case <-time.After(500 * time.Millisecond):
			syscall.Kill(-p.PID, syscall.SIGKILL)
			code = 128 + int(syscall.SIGHUP)
		}
	}
	return code, sendExit(code)
}

func waitTimeout(wg *sync.WaitGroup, d time.Duration) {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
	}
}

// syncOut sends every change of worktree against rec, then SyncDone:
// deletions first, deepest first (a path whose type changed is deleted, then
// made again), then what is new or changed, a directory before what it holds.
func syncOut(send func(sandboxvm.FrameType, []byte) error, worktree string, rec sandboxvm.Record) error {
	changed, deleted, err := sandboxvm.ChangedPaths(worktree, rec)
	if err != nil {
		send(sandboxvm.FrameLog, []byte("sandbox-vm-init: scanning the worktree: "+err.Error()))
	}
	for _, rel := range sandboxvm.SortDeletes(deleted) {
		b, err := sandboxvm.SyncDelete{Path: rel}.Encode()
		if err != nil {
			continue
		}
		if err := send(sandboxvm.FrameSyncDelete, b); err != nil {
			return err
		}
	}
	sort.Strings(changed)
	for _, rel := range changed {
		if err := sendPath(send, worktree, rel); err != nil {
			return err
		}
	}
	return send(sandboxvm.FrameSyncDone, nil)
}

func sendPath(send func(sandboxvm.FrameType, []byte) error, root, rel string) error {
	full := filepath.Join(root, filepath.FromSlash(rel))
	fi, err := os.Lstat(full)
	if err != nil {
		return nil // gone since the scan
	}
	mode := uint32(fi.Mode().Perm())
	switch {
	case fi.IsDir():
		b, err := sandboxvm.SyncDir{Path: rel, Mode: mode}.Encode()
		if err != nil {
			return nil
		}
		return send(sandboxvm.FrameSyncDir, b)
	case fi.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return nil
		}
		b, err := sandboxvm.SyncSymlink{Path: rel, Target: target}.Encode()
		if err != nil {
			return nil
		}
		return send(sandboxvm.FrameSyncSymlink, b)
	case fi.Mode().IsRegular():
		return sendFile(send, full, rel, mode, fi.Size())
	}
	return nil
}

func sendFile(send func(sandboxvm.FrameType, []byte) error, full, rel string, mode uint32, size int64) error {
	f, err := os.Open(full)
	if err != nil {
		send(sandboxvm.FrameLog, []byte(fmt.Sprintf("sandbox-vm-init: cannot read %s: %v", rel, err)))
		return nil
	}
	defer f.Close()
	chunk := make([]byte, sandboxvm.MaxFramePayload-64-len(rel))
	var off int64
	for {
		n, rerr := io.ReadFull(f, chunk)
		if off+int64(n) > size {
			n = int(size - off) // the file grew since the scan; send what it had
		}
		b, err := sandboxvm.SyncFile{Path: rel, Mode: mode, Offset: uint64(off), Total: uint64(size), Data: chunk[:n]}.Encode()
		if err != nil {
			return nil
		}
		if err := send(sandboxvm.FrameSyncFile, b); err != nil {
			return err
		}
		off += int64(n)
		if off >= size || rerr != nil {
			if off < size { // it shrank: pad to the announced size so the host can finish it
				pad := make([]byte, min(int64(len(chunk)), size-off))
				for off < size {
					n := min(int64(len(pad)), size-off)
					b, _ := sandboxvm.SyncFile{Path: rel, Mode: mode, Offset: uint64(off), Total: uint64(size), Data: pad[:n]}.Encode()
					if err := send(sandboxvm.FrameSyncFile, b); err != nil {
						return err
					}
					off += n
				}
			}
			return nil
		}
	}
}
