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
	"golang.org/x/sys/unix"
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
		// Process.Wait, not cmd.Wait: cmd.Wait closes the StdoutPipe /
		// StderrPipe read ends once the process has exited, and the pumps in
		// runSession may not have read what it wrote yet ("it is incorrect to
		// call Wait before all reads from the pipe have completed"). The pumps
		// read to EOF themselves.
		p.Wait = func() int {
			st, err := cmd.Process.Wait()
			if err != nil {
				return -1
			}
			return statusCode(st.Sys().(syscall.WaitStatus))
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
	sy := newSyncer(send, m.Worktree, rec, m.SyncLimit)
	p, err := start(m)
	if err != nil {
		send(sandboxvm.FrameLog, []byte("sandbox-vm-init: cannot start the agent: "+err.Error()))
		if err := sy.final(); err != nil {
			return 127, err
		}
		return 127, sendExit(127)
	}
	// Live sync (stage 3): a round every interval until the final sync.
	stopRounds := make(chan struct{})
	roundsDone := make(chan struct{})
	go func() {
		defer close(roundsDone)
		if m.SyncInterval <= 0 {
			return
		}
		tick := time.NewTicker(time.Duration(m.SyncInterval) * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stopRounds:
				return
			case now := <-tick.C:
				select {
				case <-stopRounds: // a tick ready with the stop: no extra round (M-b)
					return
				default:
				}
				if sy.round(now) != nil {
					return // the host is gone; the final sync will say so
				}
			}
		}
	}()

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
	// Input goes through its own writer, so an agent that does not read its
	// stdin never holds up a Hangup or a size change behind it.
	input := make(chan []byte, 256)
	go func() {
		for b := range input {
			if b == nil {
				if p.Stdin != nil {
					p.Stdin.Close()
				}
				continue
			}
			if p.PTY != nil {
				p.PTY.Write(b)
			} else {
				p.Stdin.Write(b)
			}
		}
	}()
	go func() {
		defer close(input)
		for {
			t, b, err := sandboxvm.ReadFrame(conn)
			if err != nil {
				hang() // the host is gone: as good as a hangup
				return
			}
			switch t {
			case sandboxvm.FrameStdin:
				select {
				case input <- b:
				default: // the agent is not reading; what it would not take is dropped
				}
			case sandboxvm.FrameStdinEOF:
				select {
				case input <- nil:
				default:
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
		// Stop the agent before the scan, so what it writes on its way out is
		// in the sync and nothing is read half-written (review 3, I2): a
		// short grace for its hangup handler, then SIGKILL.
		syscall.Kill(-p.PID, syscall.SIGHUP)
		select {
		case code = <-exited:
		case <-time.After(300 * time.Millisecond):
			syscall.Kill(-p.PID, syscall.SIGKILL)
			select {
			case code = <-exited:
			case <-time.After(time.Second):
			}
		}
		waitTimeout(&outWG, 500*time.Millisecond)
	}
	close(stopRounds)
	if err := sy.final(); err != nil { // waits for a round in progress
		return code, err
	}
	<-roundsDone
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

// syncRequiresMount (set by PID 1) refuses a sync from a worktree that is
// not the mounted disk: an empty directory left by a failed mount would
// otherwise read as "the agent deleted everything" (review 2, C2).
var syncRequiresMount bool

// errTorn: a file changed while it was being sent.
var errTorn = errors.New("changed while being sent")

// errOverLimit: a file not sent because it does not fit the run's limit.
var errOverLimit = errors.New("over the run's sync limit")

// syncer sends the worktree's changes to the host, against a baseline that
// moves with what it sent: live rounds (stage 3) and then the final sync.
// Both take mu, so the final sync waits for a round in progress, and no
// round runs after it.
type syncer struct {
	mu      sync.Mutex
	root    string
	rec     sandboxvm.Record
	dirs    map[string]bool  // directories already sent (the record holds files only)
	charged map[string]int64 // bytes each path's last sent version counts against limit
	used    int64
	limit   int64
	over    map[string]bool // paths whose over-limit skip was logged
	closed  bool
	scanErr bool // a round's scan failure was logged
	send    func(sandboxvm.FrameType, []byte) error
	logf    func(string, ...any)
}

// quietFor is how long a file must be unmodified before a round sends it,
// so a file the agent is still writing waits (spec §4.6, D27).
const quietFor = 2 * time.Second

func newSyncer(send func(sandboxvm.FrameType, []byte) error, root string, rec sandboxvm.Record, limit int64) *syncer {
	return &syncer{root: root, rec: rec, dirs: map[string]bool{}, charged: map[string]int64{}, over: map[string]bool{},
		limit: limit, send: send,
		logf: func(f string, a ...any) { send(sandboxvm.FrameLog, []byte(fmt.Sprintf("sandbox-vm-init: "+f, a...))) }}
}

// round sends what changed and has been quiet for quietFor before now, then
// SyncRound. A file that changes while it is sent is left for the next round.
func (s *syncer) round(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if _, err := s.pass(now.Add(-quietFor)); err != nil {
		return err
	}
	return s.send(sandboxvm.FrameSyncRound, nil)
}

// final sends everything still different from the baseline, then SyncDone.
// SyncDone means everything arrived as it is on the disk: a scan error or a
// file that changed while it was sent ends the sync without it, and the
// host's reaper then rescues from the final disk.
func (s *syncer) final() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	complete, err := s.pass(time.Time{})
	if err != nil || !complete {
		return err
	}
	return s.send(sandboxvm.FrameSyncDone, nil)
}

// pass sends deletions first, deepest first (a path whose type changed is
// deleted, then made again), then what is new or changed, a directory before
// what it holds. With a non-zero cutoff it is a live round: files modified
// after cutoff wait, and a torn file is skipped; otherwise a torn file ends
// the pass incomplete. limit (when > 0) skips files the host would refuse,
// with one log line per path.
func (s *syncer) pass(cutoff time.Time) (complete bool, err error) {
	live := !cutoff.IsZero()
	// A live round says once that it cannot sync, so the operator sees the
	// live sync stopped (review of stage 3, M3).
	sayOnce := func(f string, a ...any) {
		if !live {
			s.logf(f, a...)
		} else if !s.scanErr {
			s.scanErr = true
			s.logf("live sync: "+f, a...)
		}
	}
	if syncRequiresMount && !isMountPoint(s.root) {
		sayOnce("%s is not the mounted worktree disk; nothing is synced", s.root)
		return false, nil
	}
	changed, deleted, err := sandboxvm.ChangedPaths(s.root, s.rec)
	if err != nil {
		sayOnce("scanning the worktree: %v; the sync is left to the rescue", err)
		return false, nil
	}
	// A directory a round sent and the agent removed: its delete too, so a
	// file can take its name on the host (final review of stage 3, I-2).
	for d := range s.dirs {
		// Gone, or no longer a directory (rmdir, then a file of its name).
		fi, err := os.Lstat(filepath.Join(s.root, filepath.FromSlash(d)))
		if errors.Is(err, os.ErrNotExist) || (err == nil && !fi.IsDir()) {
			deleted = append(deleted, d)
		}
	}
	for _, rel := range sandboxvm.SortDeletes(deleted) {
		b, err := sandboxvm.SyncDelete{Path: rel}.Encode()
		if err != nil {
			continue
		}
		if err := s.send(sandboxvm.FrameSyncDelete, b); err != nil {
			return false, err
		}
		delete(s.rec, rel)
		delete(s.dirs, rel)
		s.used -= s.charged[rel]
		delete(s.charged, rel)
	}
	sort.Strings(changed)
	for _, rel := range changed {
		full := filepath.Join(s.root, filepath.FromSlash(rel))
		fi, err := os.Lstat(full)
		if err != nil {
			continue // gone since the scan
		}
		if fi.IsDir() {
			if s.dirs[rel] {
				continue
			}
			if err := sendPath(s.send, s.root, rel, s.admit, s.logf); err != nil {
				return false, err
			}
			s.dirs[rel] = true
			continue
		}
		if live && fi.Mode().IsRegular() && fi.ModTime().After(cutoff) {
			continue // still being written, perhaps
		}
		// The baseline is taken before the send: a change made after it
		// shows as a difference next time; a change during it tears the send.
		prev, had := s.rec[rel]
		restore := func() {
			if had {
				s.rec[rel] = prev
			} else {
				delete(s.rec, rel)
			}
		}
		if err := s.rec.Note(s.root, rel); err != nil {
			if live {
				continue
			}
			// The final sync cannot vouch for a file it could not read
			// (review of stage 3, M4): left to the rescue.
			s.logf("%s: %v; the sync is left to the rescue", rel, err)
			return false, nil
		}
		if e, ok := s.rec[rel]; live && ok && e.MtimeNs > cutoff.UnixNano() {
			// Written between the quiet check and the note: a same-size
			// rewrite in that second would match this entry forever
			// (review of stage 3, I6). Next round.
			restore()
			continue
		}
		charged, used := s.charged[rel], s.used
		err = sendPath(s.send, s.root, rel, s.admit, s.logf)
		switch {
		case err == errOverLimit:
			// Not sent: the earlier baseline stays, so the file is tried
			// again when room frees (review of stage 3, I4).
			restore()
			continue
		case err == errTorn:
			// The host may hold the torn version (its last chunk arrived): a
			// baseline no file matches makes the next pass send the file
			// again, or its delete (review of stage 3, I2, M2).
			s.rec[rel] = sandboxvm.Entry{Path: rel, Size: -1}
			s.charged[rel], s.used = charged, used
			if live {
				continue
			}
			s.logf("%s %v; the sync is left to the rescue", rel, err)
			return false, nil
		case err != nil:
			return false, err
		}
	}
	return true, nil
}

// admit counts a file of size against limit, replacing what the path's
// earlier version counted; false (logged once per path) when it does not fit.
func (s *syncer) admit(rel string, size int64) bool {
	if s.limit <= 0 {
		return true
	}
	if s.used-s.charged[rel]+size > s.limit {
		if !s.over[rel] {
			s.over[rel] = true
			s.logf("%s (%d bytes) is over the run's sync limit; not synced", rel, size)
		}
		return false
	}
	s.used += size - s.charged[rel]
	s.charged[rel] = size
	return true
}

func isMountPoint(dir string) bool {
	var a, b unix.Stat_t
	if unix.Stat(dir, &a) != nil || unix.Stat(filepath.Dir(dir), &b) != nil {
		return false
	}
	return a.Dev != b.Dev
}

func sendPath(send func(sandboxvm.FrameType, []byte) error, root, rel string, admit func(string, int64) bool, logf func(string, ...any)) error {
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
		// O_NOFOLLOW|O_NONBLOCK and an fstat: a link or fifo swapped in since
		// the scan is not read through (review 2, M5).
		fd, err := unix.Open(full, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			return errTorn
		}
		f := os.NewFile(uintptr(fd), full)
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			return errTorn
		}
		if !admit(rel, st.Size()) {
			return errOverLimit
		}
		return sendOpenFile(send, f, rel, uint32(st.Mode().Perm()), st.Size())
	}
	return nil
}

// sendOpenFile sends size bytes of f in chunks. A file that is shorter than
// size, or whose size or mtime changed by the end, is torn: nothing is padded
// or cut, the caller abandons the sync.
func sendOpenFile(send func(sandboxvm.FrameType, []byte) error, f *os.File, rel string, mode uint32, size int64) error {
	before, err := f.Stat()
	if err != nil {
		return errTorn
	}
	chunk := make([]byte, sandboxvm.MaxFramePayload-64-len(rel))
	var off int64
	for first := true; first || off < size; first = false {
		n := int64(len(chunk))
		if size-off < n {
			n = size - off
		}
		if _, err := io.ReadFull(f, chunk[:n]); err != nil {
			return errTorn
		}
		b, err := sandboxvm.SyncFile{Path: rel, Mode: mode, Offset: uint64(off), Total: uint64(size), Data: chunk[:n]}.Encode()
		if err != nil {
			return nil
		}
		if err := send(sandboxvm.FrameSyncFile, b); err != nil {
			return err
		}
		off += n
	}
	after, err := f.Stat()
	if err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) || before.Size() != size {
		return errTorn
	}
	return nil
}
