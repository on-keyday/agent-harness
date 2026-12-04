//go:build unix

package main

// host-pipe: the HOST half of HARNESS_SANDBOX_HOST_HTTP, started by
// agent-in-podman.sh for one container and gone with it.
//
//	sandbox-connect-proxy host-pipe --parent-pid PID --dir DIR --spec SPEC
//
// For each port of SPEC it serves DIR/PORT.sock, which the wrapper mounts into
// the container, and copies bytes between each connection there and
// tcp4 127.0.0.1:PORT on the host. It parses nothing: the bytes come from a
// sandbox that may be running a hijacked agent, and the HTTP handling (path
// limits included) stays in the container's proxy, so this process — outside
// the sandbox, as the host user — is a byte copy and no more.
//
// With --capture DIR it also writes the bytes of each direction of each
// connection, as they are forwarded, to DIR/PORT-N.up (sandbox -> host service)
// and DIR/PORT-N.down: a record of the traffic the agent inside cannot touch.
// Still no parsing: the same bytes go to the file and to the peer.
//
// No idle deadline: a local model can spend minutes on its prompt before the
// first byte of its answer. A peer that vanished without a FIN is caught by
// TCP keepalive on the host side.

import (
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"
)

const hostPipeMaxConns = 256

// teeConn writes what it reads to w before handing it on. A failed write
// fails the read, so a connection that was to be recorded does not go on
// unrecorded: tunnel then closes both sides.
type teeConn struct {
	net.Conn
	w io.Writer
}

func (c *teeConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		if _, werr := c.w.Write(p[:n]); werr != nil {
			return 0, fmt.Errorf("capture: %w", werr)
		}
	}
	return n, err
}

// CloseWrite keeps the half-close that tunnel forwards through the wrapper.
func (c *teeConn) CloseWrite() error {
	if cw, ok := c.Conn.(closeWriter); ok {
		return cw.CloseWrite()
	}
	return nil
}

// openCapture creates DIR/PORT-N.up and .down. O_EXCL: an existing file (left
// over, or planted) is never written through.
func openCapture(dir string, port int, n int64) (up, down *os.File, err error) {
	base := filepath.Join(dir, fmt.Sprintf("%d-%d", port, n))
	const flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if up, err = os.OpenFile(base+".up", flags, 0o600); err != nil {
		return nil, nil, err
	}
	if down, err = os.OpenFile(base+".down", flags, 0o600); err != nil {
		up.Close()
		return nil, nil, err
	}
	return up, down, nil
}

// serveHostPipe copies each connection on ln to and from tcp4
// 127.0.0.1:port, at most max at a time, recording into capture unless it is "".
func serveHostPipe(ln net.Listener, port int, max int, capture string) {
	var seq atomic.Int64
	slots := make(chan struct{}, max)
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for {
		conn, err := ln.Accept()
		if err != nil {
			logf("host-pipe %d: accept: %v — stopping", port, err)
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			logf("BUSY  host-pipe %d — %d connections already open", port, max)
			conn.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			defer conn.Close()
			up, err := (&net.Dialer{Timeout: dialTimeout}).Dial("tcp4", target)
			if err != nil {
				logf("FAIL  host-pipe %d (%v)", port, err)
				return
			}
			defer up.Close()
			keepAlive(up)
			var client, server net.Conn = conn, up
			if capture != "" {
				n := seq.Add(1)
				upF, downF, err := openCapture(capture, port, n)
				if err != nil {
					logf("FAIL  host-pipe %d capture: %v", port, err)
					return
				}
				defer upF.Close()
				defer downF.Close()
				logf("CAPTURE %d %d %s", port, n, time.Now().UTC().Format(time.RFC3339Nano))
				client, server = &teeConn{Conn: conn, w: upF}, &teeConn{Conn: up, w: downF}
			}
			tunnel(client, server, 0, "host-pipe:"+strconv.Itoa(port))
		}()
	}
}

// checkCaptureDir makes dir if needed and proves it writable, before any
// socket exists: a run asked to be recorded does not start unrecorded.
func checkCaptureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".probe-")
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

// watchParent returns once pid is gone.
func watchParent(pid int, every time.Duration) {
	for syscall.Kill(pid, 0) == nil {
		time.Sleep(every)
	}
}

func runHostPipe(args []string) int {
	fs := flag.NewFlagSet("host-pipe", flag.ContinueOnError)
	ppid := fs.Int("parent-pid", 0, "exit once this pid is gone")
	dir := fs.String("dir", "", "directory for the PORT.sock sockets")
	spec := fs.String("spec", "", "the normalised HARNESS_SANDBOX_HOST_HTTP value")
	capture := fs.String("capture", "", "record each connection's bytes under this directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *ppid == 0 || *dir == "" || *spec == "" {
		logf("FATAL host-pipe: --parent-pid, --dir and --spec are all required")
		return 2
	}
	ps, err := parseHostHTTP(*spec)
	if err != nil || len(ps) == 0 {
		logf("FATAL host-pipe: --spec %q: %v", *spec, err)
		return 2
	}
	if *capture != "" {
		if err := checkCaptureDir(*capture); err != nil {
			logf("FATAL host-pipe: --capture %s: %v", *capture, err)
			return 1
		}
		logf("host-pipe: capturing to %s", *capture)
	}
	// Started as a background job of a shell that may sit on the agent's PTY,
	// like the relay: a ^C or hangup meant for the agent must not end it.
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT)

	var socks []string
	cleanup := func() {
		for _, s := range socks {
			_ = os.Remove(s)
		}
	}
	for _, p := range ps {
		sock := hostHTTPSocket(*dir, p.Port)
		_ = os.Remove(sock)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			logf("FATAL host-pipe: listen %s: %v", sock, err)
			cleanup()
			return 1
		}
		socks = append(socks, sock)
		// Reached by the container's proxy uid, a different host uid; access
		// is gated by the directories around it (mktemp's 0700 here, the
		// proxy-uid-only directory in the container).
		if err := os.Chmod(sock, 0o666); err != nil {
			logf("FATAL host-pipe: chmod %s: %v", sock, err)
			cleanup()
			return 1
		}
		logf("host-pipe: serving %s -> 127.0.0.1:%d", sock, p.Port)
		go serveHostPipe(ln, p.Port, hostPipeMaxConns, *capture)
	}
	watchParent(*ppid, time.Second)
	logf("host-pipe: parent %d gone; exiting", *ppid)
	cleanup()
	return 0
}
