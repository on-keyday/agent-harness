package iplink

import (
	"fmt"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// followTimes are the waits of the MTU follower; tests shorten them.
type followTimes struct {
	tick   time.Duration // between two confirmations while packets go out
	retry  time.Duration // between two questions about one size that did not arrive
	answer time.Duration // for a report; it grows while none comes
	repeat time.Duration // between two copies of a question whose answer is late
	again  time.Duration // before a size that failed is tried again
}

var defaultFollowTimes = followTimes{tick: time.Second, retry: 300 * time.Millisecond, answer: time.Second,
	repeat: 20 * time.Millisecond, again: time.Minute}

const (
	maxAnswerWait = 8 * time.Second
	// failsNeeded questions in a row, each answered, must say a size did not
	// arrive. One lost packet says nothing about sizes.
	failsNeeded = 3
	// maxRepeats copies of one question clear the transport's queue of 32 twice.
	maxRepeats = 64
	// searchStep is how close the search comes to the limit.
	searchStep = 8
)

// FollowPath makes this end's device follow the path to the other end: up to
// what arrives there, and back down when that stops arriving. Idempotent. It
// ends with the link.
//
// Only the sender's own device matters for a direction. A kernel fits what it
// sends, its own or forwarded, to the MTU of the device it leaves by: it
// fragments IPv4 without DF, and answers EMSGSIZE or "fragmentation needed" for
// the rest. So nothing here writes an ICMP message, and the two ends need not
// have the same MTU.
//
// The transport's own search is not enough: its limit is one connection's, where
// splice has two, and it takes a minute to notice a path that carries only
// datagrams getting narrower.
func (l *Link) FollowPath() {
	l.followOnce.Do(func() {
		go (&follower{l: l, t: l.times, mtu: protocol.IpLinkBaseMTU, told: protocol.IpLinkBaseMTU}).run()
	})
}

type follower struct {
	l      *Link
	t      followTimes
	mtu    int // the device's
	told   int // the last one logged: not every step of a search
	limit  int // what the connection could carry when the search began
	hi     int // no larger size is worth asking about
	round  uint32
	answer time.Duration // how long to wait for one: grows while none comes
}

type verdict int

const (
	arrived verdict = iota
	missing         // the question crossed and the size did not
	unknown         // no answer: lost, or nobody there
)

func (f *follower) run() {
	f.answer = f.t.answer
	f.startSearch()
	size, fails := f.hi, 0
	searched, sent := time.Now(), uint64(0)
	left := 0 // f.hi of a search broken off to look at the size in use
	for {
		if f.capacity() < f.mtu && !f.set(max(f.capacity(), protocol.IpLinkBaseMTU)) {
			return
		}
		if c := f.capacity(); c > f.limit {
			f.startSearch()
			size, fails = f.hi, 0
		} else if c < f.hi {
			f.hi, size, fails = c, c, 0
		}
		searching := f.hi-f.mtu >= searchStep
		if !searching {
			f.tell("")
			size = f.mtu
		}
		if !searching && fails == 0 {
			if !f.sleep(f.t.tick) {
				return
			}
			n := f.l.sent.Load()
			busy := n != sent
			sent = n
			if busy && time.Since(searched) > f.t.again {
				f.startSearch()
				size, fails, searched = f.hi, 0, time.Now()
				continue
			}
			if !busy || f.mtu == protocol.IpLinkBaseMTU {
				continue // nothing at stake, or nowhere to fall
			}
		}
		switch f.ask(size) {
		case arrived:
			fails = 0
			if searching {
				if !f.set(size) {
					return
				}
				size, searched = (f.mtu+f.hi+1)/2, time.Now()
			} else if left > 0 {
				f.hi, left = left, 0
				size = (f.mtu + f.hi + 1) / 2
			}
			continue
		case unknown:
			if !f.sleep(f.t.retry) {
				return
			}
			continue
		}
		if searching && fails == 0 && f.mtu > protocol.IpLinkBaseMTU && f.ask(f.mtu) == missing {
			// Not the larger size: the one in use does not arrive either. That
			// is settled first; the search goes on if it turns out to arrive.
			left, f.hi, size, searching = f.hi, f.mtu, f.mtu, false
		}
		if fails++; fails < failsNeeded {
			if !f.sleep(f.t.retry) {
				return
			}
			continue
		}
		fails = 0
		if searching {
			f.hi = size - 1
			size, searched = (f.mtu+f.hi+1)/2, time.Now()
			continue
		}
		if !f.set(protocol.IpLinkBaseMTU) {
			return
		}
		f.tell(": longer packets stopped arriving")
		f.startSearch()
		left = 0
		size, searched = f.hi, time.Now()
	}
}

func (f *follower) startSearch() {
	f.limit = f.capacity()
	f.hi = f.limit
}

// capacity is the longest packet the connection takes right now.
func (f *follower) capacity() int {
	return min(f.l.send.MaxDatagramSize()-datagramOverhead, 65535)
}

func (f *follower) set(mtu int) bool {
	if mtu == f.mtu {
		return true
	}
	if err := f.l.dev.SetMTU(mtu); err != nil {
		if !f.l.closed.Load() {
			f.tell("")
			f.l.log(fmt.Sprintf("ip link: %s stays at mtu %d: %v", f.l.dev.Name(), f.mtu, err))
		}
		return false
	}
	f.mtu = mtu
	return true
}

func (f *follower) tell(why string) {
	if f.mtu != f.told {
		f.l.log(fmt.Sprintf("ip link: %s mtu %d -> %d%s", f.l.dev.Name(), f.told, f.mtu, why))
		f.told = f.mtu
	}
}

// ask sends one packet-sized probe and a small question after it.
func (f *follower) ask(size int) verdict {
	f.round++
	probe := protocol.IpLinkControl{Kind: protocol.IpLinkControlKind_Probe, Round: f.round}
	probe.Filler = make([]byte, size-len(probe.MustAppend(nil)))
	if f.l.sendControl(&probe) != nil {
		return unknown // this end dropped it, which says nothing about the path
	}
	question := protocol.IpLinkControl{Kind: protocol.IpLinkControlKind_Ask, Round: f.round}
	if f.l.sendControl(&question) != nil {
		return unknown
	}
	began := time.Now()
	timer := time.NewTimer(f.answer)
	defer timer.Stop()
	// An end or a server built on objtrsf before 7636434 takes one datagram off
	// its queue each time one is put on it or a timer fires, so what a burst
	// left there stays, and a question behind it waits for as many more.
	// Repeating it brings it out. The first report
	// of a round decides it; a later one says at least as much (Link.control).
	again := time.NewTimer(f.answer / 4)
	defer again.Stop()
	repeats := 0
	for {
		select {
		case r := <-f.l.reports:
			if r.Round != f.round {
				continue
			}
			f.answer = min(max(f.t.answer, 4*time.Since(began)), maxAnswerWait)
			if int(r.Largest) >= size {
				return arrived
			}
			return missing
		case <-again.C:
			_ = f.l.sendControl(&question)
			if repeats++; repeats < maxRepeats {
				again.Reset(f.t.repeat)
			}
		case <-timer.C:
			f.answer = min(2*f.answer, maxAnswerWait)
			return unknown
		case <-f.l.done:
			return unknown
		}
	}
}

// sleep reports false when the link was closed.
func (f *follower) sleep(d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-f.l.done:
		return false
	}
}

func (l *Link) sendControl(c *protocol.IpLinkControl) error {
	b, err := c.Append(nil)
	if err != nil {
		return err
	}
	if b, err = l.datagram(protocol.IpLinkFlow_Control, b); err != nil {
		return err
	}
	return l.send.SendDatagram(b)
}

// largestFor is the longest payload that came since the round before this one was
// asked about. A repeated question gets the first answer again, not what came
// since: that answer may have been lost, and a short one would read as a size
// that did not arrive.
func (l *Link) largestFor(round uint32) int64 {
	l.askedMu.Lock()
	defer l.askedMu.Unlock()
	if round != l.askedRound {
		l.askedRound, l.askedLargest = round, 0
	}
	l.askedLargest = max(l.askedLargest, l.largest.Swap(0))
	return l.askedLargest
}

// control handles one IpLinkControl from the other end.
func (l *Link) control(payload []byte) {
	var c protocol.IpLinkControl
	if c.DecodeExact(payload) != nil {
		return
	}
	switch c.Kind {
	case protocol.IpLinkControlKind_Ask:
		_ = l.sendControl(&protocol.IpLinkControl{Kind: protocol.IpLinkControlKind_Report, Round: c.Round,
			Largest: uint16(l.largestFor(c.Round))})
	case protocol.IpLinkControlKind_Report:
		select {
		case l.reports <- c:
		default:
		}
	}
	l.FollowPath() // the other end knows the format
}
