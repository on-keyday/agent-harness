// Package iplink carries whole IP packets between a tun device and a forward's
// datagram path. The client and the runner each hold one Link per ip forward:
// a packet read from the device goes out as a ForwardDatagram, and a
// ForwardDatagram's payload is written to the device.
//
// The pump never reads a packet; FollowPath sizes the device to the path beside
// it, with datagrams of its own. That is what makes stage 1 a transparent link
// rather than a hop, and what leaves room for a router at either end later.
package iplink

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Device is one packet per Read and one packet per Write -- what a tun opened
// with IFF_TUN|IFF_NO_PI is.
type Device interface {
	io.ReadWriteCloser
	Name() string
	SetMTU(mtu int) error
}

// Opener creates and configures a device with addr (this end's address and the
// shared prefix length) and mtu. OpenTun is the real one; tests pass their own.
type Opener func(addr netip.Prefix, mtu int) (Device, error)

// ErrNotLinux is what OpenTun answers on any other OS.
var ErrNotLinux = errors.New("ip links are Linux-only")

// Supported reports whether this build can open a tun at all, so a caller can
// refuse before it dials anything.
func Supported() bool { return runtime.GOOS == "linux" }

// Sender is what a link needs from the connection: the congestion-controlled
// datagram send and the size that fits one.
type Sender interface {
	SendDatagram(b []byte) error
	MaxDatagramSize() int
}

// Link is one end of an ip forward.
type Link struct {
	// Drops is what this end refused to send, by cause -- the per-hop
	// numbers a `forward ls --drops` asks each endpoint for.
	Drops protocol.ForwardDropCounters

	forwardID uint64
	dev       Device
	send      Sender
	closed    atomic.Bool
	done      chan struct{} // closed with the link

	log          func(string)
	times        followTimes
	askedMu      sync.Mutex // the other end's last question, and what it was told
	askedRound   uint32
	askedLargest int64

	followOnce sync.Once
	sent       atomic.Uint64 // packets read from the device
	largest    atomic.Int64  // the longest payload that arrived since the last report
	reports    chan protocol.IpLinkControl
}

// NewLink pairs a device with the connection a forward's datagrams cross. log
// is told each change of the device's MTU.
func NewLink(forwardID uint64, dev Device, send Sender, log func(string)) *Link {
	return &Link{forwardID: forwardID, dev: dev, send: send, log: log, done: make(chan struct{}),
		times: defaultFollowTimes, reports: make(chan protocol.IpLinkControl, 4)}
}

// datagramOverhead is what a packet's datagram adds to it.
var datagramOverhead = 1 + len((&protocol.ForwardDatagram{}).MustAppend(nil)) // 1: the AppKind byte

func (l *Link) datagram(flow protocol.IpLinkFlow, payload []byte) ([]byte, error) {
	dg := protocol.ForwardDatagram{ForwardId: l.forwardID, FlowId: uint32(flow), Payload: payload}
	return dg.Append([]byte{byte(appwire.AppKind_ForwardDatagram)})
}

// CheckSize reports why a link of this mtu cannot use the connection send: a
// full packet would not fit one datagram, and nothing below fragments, so
// small packets would cross and full ones vanish. Every end asks before its
// device is brought up.
func CheckSize(send Sender, mtu int) error {
	need := datagramOverhead + mtu
	if have := send.MaxDatagramSize(); have < need {
		return fmt.Errorf("ip link: a packet of mtu %d needs a %d-byte datagram, and this connection carries %d", mtu, need, have)
	}
	return nil
}

// Name is the device's kernel name (hlink0, ...).
func (l *Link) Name() string { return l.dev.Name() }

// Run carries packets from the device to the wire until the device fails or
// the link is closed. It returns nil when the link was closed or ctx ended --
// both are someone deciding to stop -- and the device's error otherwise.
//
// Each packet goes out on the CONGESTION-CONTROLLED send: an IP link is not a
// sender whose rate is bounded by construction, and a packet dropped because
// the window was closed is the loss the inner TCP is built to recover from.
func (l *Link) Run(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stop()
	buf := make([]byte, 65535)
	for {
		n, err := l.dev.Read(buf)
		if err != nil {
			if l.closed.Load() {
				return nil
			}
			return fmt.Errorf("tun read: %w", err)
		}
		if n == 0 {
			continue
		}
		l.sent.Add(1)
		b, err := l.datagram(protocol.IpLinkFlow_Packet, buf[:n])
		if err != nil {
			continue
		}
		if len(b) > l.send.MaxDatagramSize() {
			// No fragmentation anywhere below this. Counted here because the
			// server never sees a datagram refused on this leg.
			l.Drops.NoteOversize()
			continue
		}
		l.Drops.NoteSendError(l.send.SendDatagram(b))
	}
}

// Deliver takes one datagram that crossed the wire: a packet goes to the device.
// A flow this build does not know is dropped.
func (l *Link) Deliver(dg *protocol.ForwardDatagram) error {
	for n := int64(len(dg.Payload)); ; {
		was := l.largest.Load()
		if n <= was || l.largest.CompareAndSwap(was, n) {
			break
		}
	}
	switch protocol.IpLinkFlow(dg.FlowId) {
	case protocol.IpLinkFlow_Control:
		l.control(dg.Payload)
		return nil
	case protocol.IpLinkFlow_Packet:
	default:
		return nil
	}
	if _, err := l.dev.Write(dg.Payload); err != nil {
		if l.closed.Load() {
			return nil
		}
		return fmt.Errorf("tun write: %w", err)
	}
	return nil
}

// Close releases the device. Idempotent. It marks the link closed BEFORE
// closing the device, so the read that Close interrupts is reported as a stop
// rather than as a failure.
func (l *Link) Close() error {
	if l.closed.Swap(true) {
		return nil
	}
	close(l.done)
	return l.dev.Close()
}

// UpLine is the line each end logs when its device is up. The name is picked by
// the kernel and is not on the wire, so this is where an operator learns it.
func UpLine(name string, addr netip.Prefix, mtu int) string {
	return fmt.Sprintf("ip link: %s up, %s, mtu %d", name, addr, mtu)
}
