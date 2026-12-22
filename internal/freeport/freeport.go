// Package freeport picks loopback ports for tests that have to name a port
// before the code under test binds it.
package freeport

import (
	"net"
	"syscall"
)

// TCP returns "127.0.0.1:port" for a TCP port that was free a moment ago.
//
// Each function holds syscall.ForkLock while its socket exists. A child forked
// by any other goroutine meanwhile has a copy of the socket until its exec, and
// that copy keeps the port bound after our Close: 244 of 3227 immediate listens
// on such a port failed with EADDRINUSE beside four goroutines running
// exec.Command, none of 45079 with the lock (UDP: 244 of 5551, 0 of 66267).
//
// Not for darwin: net's own socket setup read-locks ForkLock there, and a
// nested read lock deadlocks with a fork waiting for the write lock.
//
// Another process can still take the port before the caller binds it, so a
// caller that can choose again should.
func TCP() (string, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	return ln.Addr().String(), nil
}

// UDP is TCP for a UDP port.
func UDP() (string, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer c.Close()
	return c.LocalAddr().String(), nil
}
