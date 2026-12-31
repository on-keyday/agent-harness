package directpath

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

const (
	// gatherMax bounds the wait for observers, gatherAfterFirst what is left of
	// it once one answered: a dead observer must not hold up a transfer that
	// has a candidate, and one farther away may be the only one outside the NAT.
	gatherMax        = 700 * time.Millisecond
	gatherAfterFirst = 250 * time.Millisecond

	// maxObserved and maxLocal leave the other end room, among the
	// protocol.MaxPathCandidates it sends to, for the addresses it learns.
	maxObserved = 3
	maxLocal    = 3
)

var gatherSchedule = []time.Duration{0, 50 * time.Millisecond, 150 * time.Millisecond, 350 * time.Millisecond}

// Gather asks the observers which address sock's packets come from and returns
// this end's candidates. server is the address of this end's own connection to
// the server, and serverUDP whether that connection is udp: an observer without
// a host is the server.
func Gather(ctx context.Context, sock *transport.UDPSocket, observers []protocol.PathObserver, server netip.AddrPort, serverUDP bool) protocol.PathEnd {
	if len(observers) > protocol.MaxPathObservers {
		observers = observers[:protocol.MaxPathObservers]
	}
	ctx, cancel := context.WithTimeout(ctx, gatherMax)
	defer cancel()
	events := make(chan objproto.PathCheckEvent, 64)
	for _, o := range observers {
		sock.ExpectPathChecks(o.Token, objproto.PathCheckConfig{Until: time.Now().Add(2 * gatherMax), Events: events})
		defer sock.ForgetPathChecks(o.Token)
		go askObserver(ctx, sock, o, server, serverUDP)
	}
	answers := map[objproto.PathToken][]netip.AddrPort{}
	done := ctx.Done()
	var cut <-chan time.Time
wait:
	for len(answers) < len(observers) {
		select {
		case <-done:
			break wait
		case <-cut:
			break wait
		case ev := <-events:
			if !ev.Response {
				continue
			}
			if len(answers) == 0 {
				t := time.NewTimer(gatherAfterFirst)
				defer t.Stop()
				cut = t.C
			}
			if !slices.Contains(answers[ev.Token], ev.Observed) {
				answers[ev.Token] = append(answers[ev.Token], ev.Observed)
			}
		}
	}
	return pathEnd(observers, answers, localAddrs(server), sock.LocalPort())
}

func askObserver(ctx context.Context, sock *transport.UDPSocket, o protocol.PathObserver, server netip.AddrPort, serverUDP bool) {
	var to []netip.AddrPort
	switch {
	case len(o.Host) > 0:
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", string(o.Host))
		if err != nil {
			return
		}
		// One of each family: they are observed apart, and a second address of
		// one name says nothing more.
		var v4, v6 bool
		for _, ip := range ips {
			ip = ip.Unmap()
			if is4 := ip.Is4(); is4 && !v4 || !is4 && !v6 {
				v4, v6 = v4 || is4, v6 || !is4
				to = append(to, netip.AddrPortFrom(ip, o.Port))
			}
		}
	case serverUDP:
		to = []netip.AddrPort{server} // as this end reaches it, a mapped port included
	default:
		to = []netip.AddrPort{netip.AddrPortFrom(server.Addr(), o.Port)}
	}
	start := time.Now()
	for _, at := range gatherSchedule {
		if !sleepUntil(ctx, start.Add(at)) {
			return
		}
		for _, a := range to {
			sock.SendPathCheck(a, o.Token) //nolint:errcheck // a lost one is repeated
		}
	}
}

func sleepUntil(ctx context.Context, at time.Time) bool {
	t := time.NewTimer(time.Until(at))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// pathEnd turns what the observers said, and this host's own addresses, into
// the end a peer is told. An observed address that is an interface's own is
// that local candidate: no NAT stood between.
func pathEnd(observers []protocol.PathObserver, answers map[objproto.PathToken][]netip.AddrPort, local []netip.Addr, port uint16) protocol.PathEnd {
	end := protocol.PathEnd{ObserversAsked: uint8(len(observers)), ObserversAnswered: uint8(len(answers))}
	var cands []protocol.PathCandidate
	seen := map[netip.AddrPort]bool{}
	add := func(kind protocol.CandidateKind, ap netip.AddrPort) bool {
		c, ok := protocol.NewPathCandidate(kind, ap)
		if !ok || seen[ap] {
			return false
		}
		seen[ap] = true
		cands = append(cands, c)
		return true
	}
	// The ports two observers saw, compared within one family.
	ports := map[bool][]uint16{}
	n := 0
	for _, o := range observers { // in their order, not the answers'
		for _, ap := range answers[o.Token] {
			ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
			if slices.Contains(local, ap.Addr()) {
				continue
			}
			ports[ap.Addr().Is4()] = append(ports[ap.Addr().Is4()], ap.Port())
			if n < maxObserved && add(protocol.CandidateKind_Observed, ap) {
				n++
			}
		}
	}
	for _, p := range ports {
		switch {
		case len(slices.Compact(slices.Sorted(slices.Values(p)))) > 1:
			end.Ports = protocol.ObservedPorts_Changes
		case len(p) > 1 && end.Ports == protocol.ObservedPorts_Unknown:
			end.Ports = protocol.ObservedPorts_Same
		}
	}
	n = 0
	for _, a := range local {
		if n < maxLocal && add(protocol.CandidateKind_Local, netip.AddrPortFrom(a, port)) {
			n++
		}
	}
	end.SetCandidates(cands)
	return end
}

// localAddrs is this host's usable addresses, first the one it reaches the
// server from.
func localAddrs(server netip.AddrPort) []netip.Addr {
	var out []netip.Addr
	add := func(a netip.Addr) {
		a = a.Unmap().WithZone("")
		if protocol.UsablePathAddress(netip.AddrPortFrom(a, 1)) && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	if server.IsValid() {
		// Connecting a udp socket sends nothing; it asks the routing table.
		if c, err := net.Dial("udp", net.JoinHostPort(server.Addr().String(), strconv.Itoa(int(server.Port())))); err == nil {
			if u, ok := c.LocalAddr().(*net.UDPAddr); ok {
				add(u.AddrPort().Addr())
			}
			c.Close() //nolint:errcheck
		}
	}
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			if n, ok := a.(*net.IPNet); ok {
				if ip, ok := netip.AddrFromSlice(n.IP); ok {
					add(ip)
				}
			}
		}
	}
	return out
}
