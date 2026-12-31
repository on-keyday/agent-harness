package protocol

import (
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// The direct route's candidates and offers
// (docs/superpowers/specs/2026-12-31-direct-route-nat-traversal-design.md).

// MaxPathCandidates is how many addresses one end may name for one attempt,
// and how many the other end sends checks to, learned ones included.
const MaxPathCandidates = 8

// MaxPathObservers bounds the observers one end is told to ask: with this many
// a prepare_direct answer still fits a datagram (TestDirectMessagesFit).
const MaxPathObservers = 4

// MaxObserverLen bounds a roots file's observer: a host name of the longest
// legal length does not fit MaxPathObservers times into one datagram.
const MaxObserverLen = 128

// UsablePathAddress reports whether ap may be offered to, or tried by, the
// other end: loopback, link-local, multicast and unspecified addresses mean
// something else there, or nothing.
func UsablePathAddress(ap netip.AddrPort) bool {
	a := ap.Addr().Unmap()
	return a.IsValid() && ap.Port() != 0 && a.IsGlobalUnicast() && a != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

// NewPathCandidate is ap as a candidate; false for one UsablePathAddress
// refuses.
func NewPathCandidate(kind CandidateKind, ap netip.AddrPort) (PathCandidate, bool) {
	if !UsablePathAddress(ap) {
		return PathCandidate{}, false
	}
	c := PathCandidate{Kind: kind, Port: ap.Port()}
	c.SetIp(ap.Addr().Unmap().AsSlice())
	return c, true
}

// AddrPort is where the candidate says to send, invalid when it names no
// address.
func (p *PathCandidate) AddrPort() netip.AddrPort {
	a, ok := netip.AddrFromSlice(p.Ip)
	if !ok {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(a.Unmap(), p.Port)
}

// Usable is the candidates of a received end worth sending to: usable
// addresses, each once, at most MaxPathCandidates. A sender that names others
// is not believed about them.
func (p *PathEnd) Usable() []PathCandidate {
	var out []PathCandidate
	seen := map[netip.AddrPort]bool{}
	for _, c := range p.Candidates {
		ap := c.AddrPort()
		if len(out) == MaxPathCandidates || !UsablePathAddress(ap) || seen[ap] {
			continue
		}
		seen[ap] = true
		out = append(out, c)
	}
	return out
}

// IsZero reports an answer that carries no attempt.
func (d *DirectAnswer) IsZero() bool { return d.Token == [16]byte{} }

// RTT is the round trip of the check that found the path.
func (d *DirectOutcome) RTT() time.Duration { return time.Duration(d.RttUs) * time.Microsecond }

// Word is the outcome as a listing prints it, its age left to the caller:
// "ok(9ms)", "none", "failed".
func (d *DirectOutcome) Word() string {
	switch d.Result {
	case DirectResult_Ok:
		return "ok(" + PathRTT(d.RTT()) + ")"
	case DirectResult_NoPath:
		return "none"
	}
	return "failed"
}

// PathRTT is a round trip as every surface prints it: whole milliseconds, and
// a tenth below ten, so that one on a local network is not 0ms.
func PathRTT(d time.Duration) string {
	if d < 10*time.Millisecond {
		s := fmt.Sprintf("%.1f", float64(d.Microseconds())/1000)
		return strings.TrimSuffix(s, ".0") + "ms"
	}
	return fmt.Sprintf("%dms", d.Round(time.Millisecond).Milliseconds())
}

// ParseObserver checks the observer of a roots file: host:port, a name or an
// address others can reach.
func ParseObserver(s string) (host string, port uint16, err error) {
	if len(s) > MaxObserverLen {
		return "", 0, fmt.Errorf("%d bytes, at most %d", len(s), MaxObserverLen)
	}
	i := strings.LastIndexByte(s, ':')
	if i <= 0 {
		return "", 0, fmt.Errorf("%q, want host:port", s)
	}
	host = strings.TrimSuffix(strings.TrimPrefix(s[:i], "["), "]")
	var p uint64
	for _, c := range s[i+1:] {
		if c < '0' || c > '9' || p > 0xffff {
			return "", 0, fmt.Errorf("%q: the port is not a number from 1 to 65535", s)
		}
		p = p*10 + uint64(c-'0')
	}
	if p == 0 || p > 0xffff {
		return "", 0, fmt.Errorf("%q: the port is not a number from 1 to 65535", s)
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if a.IsUnspecified() || a.IsMulticast() {
			return "", 0, fmt.Errorf("%q is where to listen, not an address others can reach", s)
		}
	} else if strings.ContainsAny(host, ":/ []") || host == "" {
		return "", 0, fmt.Errorf("%q, want host:port", s)
	}
	return host, uint16(p), nil
}

// Say is an authorize status in words an operator can act on.
func (s AuthorizeDataPlaneStatus) Say() string {
	switch s {
	case AuthorizeDataPlaneStatus_RouteRefused:
		return "its file_and_forward_routes refuses the route"
	case AuthorizeDataPlaneStatus_UnknownAttempt:
		return "it does not know this attempt; try again"
	case AuthorizeDataPlaneStatus_TooManyAttempts:
		return "it is looking for as many direct paths as it does at once; try again"
	case AuthorizeDataPlaneStatus_NoDirectSocket:
		return "it could not open its udp socket; its log says why"
	}
	return s.String()
}
