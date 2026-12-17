//go:build unix

package main

// relay-link and relay-health: the guest-side half of the tunnel design
// (docs/superpowers/specs/2026-12-17-sandbox-relay-tunnel-design.md §4).
//
//	sandbox-connect-proxy relay-link --socket PATH --to unix:PATH [--parent-pid PID]
//	sandbox-connect-proxy relay-health --socket PATH [--timeout 5s]
//
// The sandbox wrapper starts one link per container. The container is given the link's socket,
// and the link, for EVERY connection it accepts, dials its target afresh and copies bytes both
// ways. A bare bind mount of the tunnel's socket would pin that socket's inode, and sshd makes a
// new socket each time the tunnel is re-made, so a container started before a reconnect would
// keep a socket with no listener for the rest of its life. The link's socket never changes while
// the container lives; only what it dials does. A dial that fails closes the client at once (a
// refused connection reaches the agent as a 5xx until the tunnel is back), it never holds it.
//
// The target is spelled unix:<absolute path> so that a tcp:<host>:<port> can join it later (the
// harness's own remote forward as the carrier) without a change to the wrapper.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// parseLinkTarget reads --to. Only unix:<absolute path> is supported.
func parseLinkTarget(s string) (network, addr string, err error) {
	rest, ok := strings.CutPrefix(s, "unix:")
	if !ok {
		return "", "", fmt.Errorf("--to %q: only unix:<absolute path> is supported (a tcp: target is not yet)", s)
	}
	if !filepath.IsAbs(rest) {
		return "", "", fmt.Errorf("--to %q: the path must be absolute", s)
	}
	return "unix", rest, nil
}

// linkDialTimeout bounds one dial of the target. A unix socket that is not there fails at once;
// the bound is for a listener that does not accept.
const linkDialTimeout = 3 * time.Second

func runRelayLink(args []string) int {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	return runRelayLinkWith(args, stop)
}

func runRelayLinkWith(args []string, stop <-chan os.Signal) int {
	fs := flag.NewFlagSet("relay-link", flag.ContinueOnError)
	sock := fs.String("socket", "", "unix socket to serve on")
	to := fs.String("to", "", "where each connection is dialed: unix:<absolute path>")
	ppid := fs.Int("parent-pid", 0, "exit once this pid is gone (absent or 0: serve until stopped)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *sock == "" || *to == "" {
		logf("FATAL relay-link: --socket and --to are required")
		return 2
	}
	network, addr, err := parseLinkTarget(*to)
	if err != nil {
		logf("FATAL relay-link: %v", err)
		return 2
	}
	if *ppid != 0 {
		// The wrapper starts this as a background job of a shell that may sit on the agent's
		// PTY: a ^C or a hangup meant for the agent must not end the link under it.
		signal.Ignore(syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT)
	}
	_ = os.Remove(*sock)
	ln, err := net.Listen("unix", *sock)
	if err != nil {
		logf("FATAL relay-link: listen %s: %v", *sock, err)
		return 1
	}
	// Reached through the bind mount by the container's proxy uid, a different host uid; access
	// is gated by the directories around it (the wrapper's 0700 one on the host side).
	if err := os.Chmod(*sock, 0o666); err != nil {
		logf("FATAL relay-link: chmod %s: %v", *sock, err)
		_ = ln.Close()
		return 1
	}
	done := make(chan int, 2)
	if *ppid != 0 {
		go func() {
			for syscall.Kill(*ppid, 0) == nil {
				time.Sleep(time.Second)
			}
			logf("relay-link: parent %d gone; exiting", *ppid)
			done <- 0
		}()
	}
	logf("relay-link: serving %s -> %s:%s", *sock, network, addr)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				done <- 1
				return
			}
			go linkConn(c, network, addr)
		}
	}()
	rc := 0
	select {
	case rc = <-done:
	case sig := <-stop:
		logf("relay-link: %v; exiting", sig)
	}
	_ = ln.Close()
	_ = os.Remove(*sock)
	return rc
}

// linkConn carries one connection: dial the target now, copy both ways, close both when either
// side ends.
func linkConn(client net.Conn, network, addr string) {
	defer client.Close()
	up, err := (&net.Dialer{Timeout: linkDialTimeout}).Dial(network, addr)
	if err != nil {
		logf("WARN relay-link: dial %s:%s: %v", network, addr, err)
		return
	}
	defer up.Close()
	var wg sync.WaitGroup
	wg.Add(2)
	pump := func(dst, src net.Conn) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		// Whichever side ends first ends the connection: an HTTP exchange has no half-open use here.
		_ = dst.Close()
		_ = src.Close()
	}
	go pump(up, client)
	go pump(client, up)
	wg.Wait()
}

// runRelayHealth asks the relay for relayHealthPath through a socket (the link's, in the wrapper):
// exit 0 on 200, 1 with the reason on stderr otherwise, 2 for a bad invocation.
func runRelayHealth(args []string) int {
	fs := flag.NewFlagSet("relay-health", flag.ContinueOnError)
	sock := fs.String("socket", "", "unix socket to ask")
	timeout := fs.Duration("timeout", 5*time.Second, "give up after this long")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *sock == "" {
		logf("FATAL relay-health: --socket is required")
		return 2
	}
	client := &http.Client{Timeout: *timeout, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", *sock)
		}}}
	resp, err := client.Get("http://relay" + relayHealthPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "relay-health: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "relay-health: %s answered %s\n", *sock, resp.Status)
		return 1
	}
	return 0
}
