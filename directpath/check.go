package directpath

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

const (
	// CheckFor is how long an attempt sends checks.
	CheckFor = 5 * time.Second
	// checkSettle is how much longer the client waits, once a check of its own
	// was answered, for a quicker pair.
	checkSettle = 50 * time.Millisecond
	// maxChecksPerAddress is what one attempt sends to one address (S1). The
	// schedule below stays under it; an address learned late shares its ticks.
	maxChecksPerAddress = 15
	// TokenLife is how long an end answers the checks of an attempt, and the
	// runner takes a key exchange from an address that sent one.
	TokenLife = 2 * CheckFor
)

// checkAt is the time of tick n: 0, 50, 150, 350, 750 ms, then every 500 ms.
func checkAt(n int) time.Duration {
	if n < len(checkSchedule) {
		return checkSchedule[n]
	}
	return checkSchedule[len(checkSchedule)-1] + time.Duration(n-len(checkSchedule)+1)*500*time.Millisecond
}

var checkSchedule = []time.Duration{0, 50 * time.Millisecond, 150 * time.Millisecond, 350 * time.Millisecond, 750 * time.Millisecond}

// Path is a pair that answered.
type Path struct {
	Addr netip.AddrPort
	Kind protocol.CandidateKind
	RTT  time.Duration
}

// Checks is one end's part in one attempt.
type Checks struct {
	sock   *transport.UDPSocket
	token  objproto.PathToken
	events chan objproto.PathCheckEvent
	until  time.Time

	order []netip.AddrPort // whom it sends to; at most MaxPathCandidates
	kinds map[netip.AddrPort]protocol.CandidateKind
	sent  map[netip.AddrPort]int
	// Paths is every pair that answered, with its best round trip.
	Paths map[netip.AddrPort]Path
	// Heard says that a check of the other end arrived.
	Heard bool
}

// NewChecks begins to answer the checks of token on sock. theirs is what the
// other end named; own, this end's local addresses, keeps a socket from
// checking itself through an address both networks use.
func NewChecks(sock *transport.UDPSocket, token objproto.PathToken, theirs, own protocol.PathEnd) *Checks {
	c := &Checks{sock: sock, token: token, events: make(chan objproto.PathCheckEvent, 64), until: time.Now().Add(CheckFor),
		kinds: map[netip.AddrPort]protocol.CandidateKind{}, sent: map[netip.AddrPort]int{}, Paths: map[netip.AddrPort]Path{}}
	self := map[netip.AddrPort]bool{}
	for _, o := range own.Usable() {
		if o.Kind == protocol.CandidateKind_Local {
			self[o.AddrPort()] = true
		}
	}
	for _, t := range theirs.Usable() {
		if ap := t.AddrPort(); !self[ap] {
			c.order = append(c.order, ap)
			c.kinds[ap] = t.Kind
		}
	}
	sock.ExpectPathChecks(token, objproto.PathCheckConfig{Until: time.Now().Add(TokenLife), Answer: true, Events: c.events})
	return c
}

func (c *Checks) send(ap netip.AddrPort) {
	if c.sent[ap] < maxChecksPerAddress {
		c.sent[ap]++
		c.sock.SendPathCheck(ap, c.token) //nolint:errcheck // a lost one is repeated
	}
}

// Run sends checks until stop says so after an event, ctx ends, or CheckFor is
// over.
func (c *Checks) Run(ctx context.Context, stop func() bool) {
	ctx, cancel := context.WithDeadline(ctx, c.until)
	defer cancel()
	start := time.Now()
	for n := 0; ; {
		for _, ap := range c.order {
			c.send(ap)
		}
		n++
		next := time.NewTimer(time.Until(start.Add(checkAt(n))))
	tick:
		for {
			select {
			case <-ctx.Done():
				next.Stop()
				return
			case ev := <-c.events:
				c.note(ev)
				if stop() {
					next.Stop()
					return
				}
			case <-next.C:
				break tick
			}
		}
	}
}

func (c *Checks) note(ev objproto.PathCheckEvent) {
	if ev.Response {
		if p, ok := c.Paths[ev.Peer]; !ok || ev.RTT < p.RTT {
			c.Paths[ev.Peer] = Path{Addr: ev.Peer, Kind: c.kinds[ev.Peer], RTT: ev.RTT}
		}
		return
	}
	c.Heard = true
	// The other end's NAT gave this flow an address nobody could name before.
	if _, known := c.kinds[ev.Peer]; known || len(c.order) >= protocol.MaxPathCandidates || !protocol.UsablePathAddress(ev.Peer) {
		return
	}
	c.kinds[ev.Peer] = protocol.CandidateKind_Learned
	c.order = append(c.order, ev.Peer)
	c.send(ev.Peer)
}

// Pair is one address this end sent to, and how long its answer took.
type Pair struct {
	Path
	Answered bool
}

// Pairs is every address this end sent to, in the order it came to know them.
func (c *Checks) Pairs() []Pair {
	out := make([]Pair, 0, len(c.order))
	for _, ap := range c.order {
		p, ok := c.Paths[ap]
		if !ok {
			p = Path{Addr: ap, Kind: c.kinds[ap]}
		}
		out = append(out, Pair{p, ok})
	}
	return out
}

// Best is the quickest pair that answered.
func (c *Checks) Best() (best Path, ok bool) {
	for _, p := range c.Paths {
		if !ok || p.RTT < best.RTT {
			best, ok = p, true
		}
	}
	return best, ok
}

// Find is Run for the end that dials: it returns the quickest pair, checkSettle
// after the first one answered.
func (c *Checks) Find(ctx context.Context) (Path, bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	settling := false
	c.Run(ctx, func() bool {
		if !settling && len(c.Paths) > 0 {
			settling = true
			t := time.AfterFunc(checkSettle, cancel)
			context.AfterFunc(ctx, func() { t.Stop() })
		}
		return false
	})
	return c.Best()
}

// Explain says what an attempt had to go on, for one that found no path or a
// line that shows one. ours is the end that speaks.
func Explain(ours, theirs protocol.PathEnd) string {
	o, t := ours.Usable(), theirs.Usable()
	s := fmt.Sprintf("tried %d of ours x %d of theirs%s", len(o), len(t), kinds(o, t))
	for _, e := range []struct {
		who string
		end protocol.PathEnd
	}{{"this end", ours}, {"the runner", theirs}} {
		switch {
		case e.end.ObserversAsked == 0:
			s += "; " + e.who + " had no observer to ask for its outside address"
		case e.end.ObserversAnswered < e.end.ObserversAsked:
			s += fmt.Sprintf("; %d of %d observers answered %s", e.end.ObserversAnswered, e.end.ObserversAsked, e.who)
		}
	}
	return s + Ports(ours, theirs)
}

func kinds(o, t []protocol.PathCandidate) string {
	count := func(cs []protocol.PathCandidate) string {
		var n [2]int
		for _, c := range cs {
			if c.Kind < 2 {
				n[c.Kind]++
			}
		}
		var parts []string
		for k, v := range n {
			if v > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", v, protocol.CandidateKind(k)))
			}
		}
		if len(parts) == 0 {
			return "none"
		}
		return strings.Join(parts, "+")
	}
	return " (" + count(o) + " x " + count(t) + ")"
}

// Ports is what the observers saw of either end's NAT, as clauses to append;
// "" for nothing worth saying.
func Ports(ours, theirs protocol.PathEnd) string {
	s := ""
	if ours.Ports == protocol.ObservedPorts_Changes {
		s += "; this end's port changes per destination"
	}
	if theirs.Ports == protocol.ObservedPorts_Changes {
		s += "; the runner's port changes per destination"
	}
	return s
}
