//go:build unix

package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestParseLinkTarget(t *testing.T) {
	if n, a, err := parseLinkTarget("unix:/run/user/1000/x.sock"); err != nil || n != "unix" || a != "/run/user/1000/x.sock" {
		t.Errorf("unix target: %q %q %v", n, a, err)
	}
	for _, bad := range []string{"", "unix:", "unix:relative/sock", "tcp:127.0.0.1:9", "/abs/path", "http://x"} {
		if _, _, err := parseLinkTarget(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// listenAnswering serves one-line answers ("<word>\n") on a unix socket at path until closed.
func listenAnswering(t *testing.T, path, word string) net.Listener {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.WriteString(c, word+"\n") }()
		}
	}()
	return ln
}

func readAnswer(t *testing.T, sock string) (string, error) {
	t.Helper()
	c, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	b, err := io.ReadAll(c)
	return string(b), err
}

func startLink(t *testing.T, target string, extra ...string) (sock string, done chan int, stop chan os.Signal) {
	t.Helper()
	sock = filepath.Join(shortTempDir(t), "link")
	done = make(chan int, 1)
	stop = make(chan os.Signal, 1)
	args := append([]string{"--socket", sock, "--to", "unix:" + target}, extra...)
	go func() { done <- runRelayLinkWith(args, stop) }()
	waitForSocket(t, sock)
	return sock, done, stop
}

// The reason a link exists and the socket is not simply bind-mounted: sshd makes a new socket
// each time the tunnel is re-made, and a mount pins the old inode. The link's own socket never
// changes while the container lives; only what it dials does.
func TestLinkFollowsATargetReplacedBetweenConnections(t *testing.T) {
	target := filepath.Join(shortTempDir(t), "g")
	a := listenAnswering(t, target, "a")
	sock, _, stop := startLink(t, target)
	defer func() { stop <- syscall.SIGTERM }()
	if got, err := readAnswer(t, sock); err != nil || got != "a\n" {
		t.Fatalf("first connection: %q %v", got, err)
	}
	a.Close()
	os.Remove(target) // the tunnel is re-made: the socket at G is another one
	b := listenAnswering(t, target, "b")
	defer b.Close()
	if got, err := readAnswer(t, sock); err != nil || got != "b\n" {
		t.Fatalf("second connection, after the target was replaced: %q %v; want the new listener's answer", got, err)
	}
}

// While the tunnel is down there is nothing at G: the agent's request must fail at once (a 5xx
// from the container's proxy), not hang until the tunnel returns.
func TestLinkRefusesQuicklyWhenTheTargetIsMissing(t *testing.T) {
	target := filepath.Join(shortTempDir(t), "missing")
	sock, _, stop := startLink(t, target)
	defer func() { stop <- syscall.SIGTERM }()
	t0 := time.Now()
	c, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		t.Fatalf("the link's own socket must accept: %v", err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := c.Read(make([]byte, 1))
	if n != 0 || err == nil {
		t.Fatalf("read %d bytes, %v; want the connection closed", n, err)
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("the connection was held for %v instead of being closed", time.Since(t0))
	}
}

func TestLinkExitsWithItsParent(t *testing.T) {
	parent := exec.Command("sleep", "30")
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() { parent.Wait(); close(reaped) }()
	target := filepath.Join(shortTempDir(t), "g")
	sock, done, _ := startLink(t, target, "--parent-pid", fmt.Sprint(parent.Process.Pid))
	select {
	case <-done:
		t.Fatal("the link ended while its parent was alive")
	case <-time.After(300 * time.Millisecond):
	}
	parent.Process.Kill()
	<-reaped
	select {
	case rc := <-done:
		if rc != 0 {
			t.Errorf("exit code once the parent is gone = %d, want 0", rc)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the link outlived its parent")
	}
	if _, err := os.Stat(sock); err == nil {
		t.Error("the link's socket was left behind")
	}
}

func TestRelayHealthExitCodes(t *testing.T) {
	serve := func(status int) string {
		sock := filepath.Join(shortTempDir(t), "h")
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != relayHealthPath {
				t.Errorf("asked for %q, want %q", r.URL.Path, relayHealthPath)
			}
			w.WriteHeader(status)
		})}
		go srv.Serve(ln)
		t.Cleanup(func() { srv.Close() })
		return sock
	}
	if rc := runRelayHealth([]string{"--socket", serve(200)}); rc != 0 {
		t.Errorf("200 -> exit %d, want 0", rc)
	}
	if rc := runRelayHealth([]string{"--socket", serve(503)}); rc != 1 {
		t.Errorf("503 -> exit %d, want 1", rc)
	}
	if rc := runRelayHealth([]string{"--socket", filepath.Join(shortTempDir(t), "none"), "--timeout", "1s"}); rc != 1 {
		t.Errorf("no listener -> exit %d, want 1", rc)
	}
	if rc := runRelayHealth([]string{}); rc != 2 {
		t.Errorf("no --socket -> exit %d, want 2", rc)
	}
}
