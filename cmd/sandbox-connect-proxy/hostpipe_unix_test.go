//go:build unix

package main

import (
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// tcpUpstream listens on the host's loopback like the service behind a pipe.
func tcpUpstream(t *testing.T, handle func(net.Conn)) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handle(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// pipeFor serves a host pipe to port on a fresh unix socket and returns it.
func pipeFor(t *testing.T, port, max int) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "p.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go serveHostPipe(ln, port, max)
	return sock
}

func dialUnix(t *testing.T, sock string) *net.UnixConn {
	t.Helper()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c.(*net.UnixConn)
}

// readsEOF reports whether c reaches EOF (or a reset) within d.
func readsEOF(c net.Conn, d time.Duration) bool {
	_ = c.SetReadDeadline(time.Now().Add(d))
	_, err := c.Read(make([]byte, 1))
	if err == nil {
		return false
	}
	ne, ok := err.(net.Error)
	return !(ok && ne.Timeout())
}

func TestTunnelZeroIdleHasNoDeadline(t *testing.T) {
	a, aPeer := net.Pipe()
	b, bPeer := net.Pipe()
	go tunnel(aPeer, bPeer, 0, "t")
	go func() {
		time.Sleep(50 * time.Millisecond)
		a.Write([]byte("x"))
	}()
	buf := make([]byte, 1)
	_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(b, buf); err != nil || buf[0] != 'x' {
		t.Fatalf("read %q, %v: an idle of 0 must mean no deadline, not an immediate one", buf, err)
	}
	a.Close()
	b.Close()
}

func TestHostPipeCopiesBothWays(t *testing.T) {
	port := tcpUpstream(t, func(c net.Conn) { defer c.Close(); io.Copy(c, c) })
	c := dialUnix(t, pipeFor(t, port, 4))
	c.Write([]byte("ping"))
	buf := make([]byte, 4)
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("read %q, %v", buf, err)
	}
}

func TestHostPipeForwardsHalfClose(t *testing.T) {
	port := tcpUpstream(t, func(c net.Conn) {
		defer c.Close()
		io.Copy(io.Discard, c) // until the client's FIN arrives
		c.Write([]byte("done"))
	})
	c := dialUnix(t, pipeFor(t, port, 4))
	c.Write([]byte("request"))
	c.CloseWrite()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	b, err := io.ReadAll(c)
	if err != nil || string(b) != "done" {
		t.Fatalf("read %q, %v: the client's half-close must reach the upstream and the reply come back", b, err)
	}
}

func TestHostPipeClosesWhenDialFails(t *testing.T) {
	ln, _ := net.Listen("tcp4", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() // nothing listens there now
	c := dialUnix(t, pipeFor(t, port, 4))
	if !readsEOF(c, 2*time.Second) {
		t.Fatal("the pipe kept the connection open with no upstream")
	}
}

func TestHostPipeCapsConnections(t *testing.T) {
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	port := tcpUpstream(t, func(c net.Conn) { defer c.Close(); <-hold })
	sock := pipeFor(t, port, 1)
	first := dialUnix(t, sock)
	first.Write([]byte("x"))
	time.Sleep(100 * time.Millisecond) // the first connection holds the only slot
	second := dialUnix(t, sock)
	if !readsEOF(second, 2*time.Second) {
		t.Fatal("a connection over the cap was not closed")
	}
	if readsEOF(first, 200*time.Millisecond) {
		t.Fatal("the connection holding the slot was closed")
	}
}

func TestWatchParentReturnsWhenParentExits(t *testing.T) {
	cmd := exec.Command("sleep", "0.2")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait() // reap it, or kill(pid, 0) keeps finding the zombie
	done := make(chan struct{})
	go func() { watchParent(cmd.Process.Pid, 20*time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watchParent did not return after its parent exited")
	}
}
