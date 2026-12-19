package server

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

// fakeNet stands in for the network under a dialManager: a dial "succeeds" by
// registering a runner entry the way the RunnerHello handler would, including
// displacing a live entry of the same identity, and reports through the
// origin's callbacks.
type fakeNet struct {
	t   *testing.T
	m   *dialManager
	reg *Registry
	key ed25519.PublicKey

	mu       sync.Mutex
	calls    []string // transport:addr of every dial, in order
	fail     func(cid objproto.ConnectionID) error
	identity func(cid objproto.ConnectionID) protocol.RunnerID
	origins  map[objproto.ConnectionID]*DialOrigin
	links    map[objproto.ConnectionID]uint32 // SetLink(dial_record) calls
	targets  map[objproto.ConnectionID]string // the target text of every SetLink
	answered map[objproto.ConnectionID]string // DialOrigin.Candidate of every dial
	sleeps   []time.Duration

	// Dials through a relay runner (dialManagerConfig.DialVia).
	viaKey         ed25519.PublicKey                                                           // the key a relayed runner signs with; default key
	viaIdentity    func(target objproto.ConnectionID, via protocol.RunnerID) protocol.RunnerID // optional
	viaCalls       []viaCall
	viaDelay       time.Duration
	viaInFlight    int
	viaMaxInFlight int
	relaySlot      uint16
	// Per runner a setup asks for a slot (the relay and every runner above it): how many
	// setups are on it now, and the most there ever were.
	viaHopInFlight map[protocol.RunnerID]int
	viaHopMax      map[protocol.RunnerID]int
	// viaHold, when set, is called inside a relayed dial (counted as in flight) before it
	// registers anything: a test blocks there to hold a setup open.
	viaHold func(target objproto.ConnectionID)
}

type viaCall struct {
	target objproto.ConnectionID
	via    protocol.RunnerID
}

// pcid parses a literal ConnectionID (tcid hashes its label into a port, so
// it cannot name an address a candidate resolves to).
func pcid(t *testing.T, s string) objproto.ConnectionID {
	t.Helper()
	cid, err := objproto.ParseConnectionID(s, 0)
	if err != nil {
		t.Fatal(err)
	}
	return cid
}

func runnerIDOf(s string) protocol.RunnerID {
	var id protocol.RunnerID
	copy(id.Id[:], s)
	return id
}

func newFakeNet(t *testing.T, keys *RunnerKeyStore, store *RunnerDialStore, key ed25519.PublicKey) *fakeNet {
	n := &fakeNet{t: t, reg: NewRegistry(), key: key,
		origins: map[objproto.ConnectionID]*DialOrigin{}, links: map[objproto.ConnectionID]uint32{},
		targets: map[objproto.ConnectionID]string{}, answered: map[objproto.ConnectionID]string{},
		fail:           func(objproto.ConnectionID) error { return nil },
		identity:       func(objproto.ConnectionID) protocol.RunnerID { return runnerIDOf("one-runner") },
		viaHopInFlight: map[protocol.RunnerID]int{}, viaHopMax: map[protocol.RunnerID]int{},
	}
	n.m = newDialManager(dialManagerConfig{
		Store: store, Keys: keys, Registry: n.reg, Dial: n.dial, DialVia: n.dialVia,
		SetLink: func(cid objproto.ConnectionID, link protocol.RunnerLink, record uint32, target string) {
			n.mu.Lock()
			n.links[cid] = record
			n.targets[cid] = target
			n.mu.Unlock()
		},
		BackoffInitial: 20 * time.Millisecond, BackoffMax: 80 * time.Millisecond,
		Sleep: func(ctx context.Context, d time.Duration) bool {
			n.mu.Lock()
			n.sleeps = append(n.sleeps, d)
			n.mu.Unlock()
			select {
			case <-ctx.Done():
				return false
			case <-time.After(2 * time.Millisecond):
				return true
			}
		},
	})
	n.reg.OnRemove = func(id objproto.ConnectionID, _ RunnerEntry) { n.m.onConnRemoved(id) }
	return n
}

func (n *fakeNet) dial(_ context.Context, cid objproto.ConnectionID, o *DialOrigin) error {
	n.mu.Lock()
	n.calls = append(n.calls, cid.Transport+":"+cid.Addr.String())
	n.answered[cid] = o.Candidate
	fail, identity := n.fail, n.identity
	n.mu.Unlock()
	if err := fail(cid); err != nil {
		return err
	}
	id := identity(cid)
	if old, ok := n.reg.GetByIdentity(id); ok {
		n.drop(old.ID) // identity takeover: the older connection ends
	}
	if _, err := n.reg.Add(&RunnerEntry{ID: cid, Identity: id, Key: n.key, Conn: &fakeConn{id: cid},
		ActiveTasks: map[string]struct{}{}}); err != nil {
		n.t.Errorf("registry add: %v", err)
	}
	n.mu.Lock()
	n.origins[cid] = o
	n.mu.Unlock()
	go o.OnRegistered(id)
	return nil
}

// dialVia stands in for a dial through a relay runner: the relayed runner is registered
// under a slot address on the RELAY (not under its own address), carries Via and
// ViaDialAddr, and the record's origin is honoured the way the Hello handler honours it
// (ExpectKey first, then OnRegistered).
func (n *fakeNet) dialVia(_ context.Context, target objproto.ConnectionID, via protocol.RunnerID, o *DialOrigin) error {
	relay, ok := n.reg.GetLiveByIdentity(via)
	if !ok {
		return errors.New("the relay runner is not registered")
	}
	n.mu.Lock()
	n.viaCalls = append(n.viaCalls, viaCall{target, via})
	n.viaInFlight++
	n.viaMaxInFlight = max(n.viaMaxInFlight, n.viaInFlight)
	n.relaySlot++
	slot := objproto.NewConnectionID(relay.ID.Transport, relay.ID.Addr, n.relaySlot)
	hops := []protocol.RunnerID{relay.Identity}
	for _, up := range viaChain(relay) {
		hops = append(hops, up.Identity)
	}
	for _, h := range hops {
		n.viaHopInFlight[h]++
		n.viaHopMax[h] = max(n.viaHopMax[h], n.viaHopInFlight[h])
	}
	delay, fail, identity, key, hold := n.viaDelay, n.fail, n.identity, n.viaKey, n.viaHold
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		n.viaInFlight--
		for _, h := range hops {
			n.viaHopInFlight[h]--
		}
		n.mu.Unlock()
	}()
	time.Sleep(delay)
	if hold != nil {
		hold(target)
	}
	if err := fail(target); err != nil {
		return err
	}
	if key == nil {
		key = n.key
	}
	if o.ExpectKey != nil && !o.ExpectKey.Equal(key) {
		// In that order and apart, as the server does it: the refusal is reported while the
		// handler still has the connection, its close only once the handler has returned. Two
		// goroutines at once would let the loop's select take either first.
		go func() {
			o.OnRefused("key mismatch: the runner signs with another key")
			time.Sleep(20 * time.Millisecond)
			o.OnClosed()
		}()
		return nil
	}
	id := identity(target)
	if n.viaIdentity != nil {
		id = n.viaIdentity(target, via)
	}
	if old, ok := n.reg.GetByIdentity(id); ok {
		n.drop(old.ID)
	}
	if _, err := n.reg.Add(&RunnerEntry{ID: slot, Identity: id, Key: key, Conn: &fakeConn{id: slot},
		ActiveTasks: map[string]struct{}{}, Via: relay, ViaDialAddr: target}); err != nil {
		n.t.Errorf("registry add: %v", err)
	}
	n.mu.Lock()
	n.origins[slot] = o
	n.mu.Unlock()
	go o.OnRegistered(id)
	return nil
}

// dropWithDependents ends a relay runner's connection and, with it, every connection
// relayed through it — directly or through a runner that is — as a relay's WebSocket closing
// does (they all sit at the relay's remote address).
//
// The relay goes first and then, one at a time, whichever remaining connection is nearest to
// it, looked up afresh each time: a loop woken by its own drop may register again through a
// connection this has not reached yet, and that new connection has to go too.
func (n *fakeNet) dropWithDependents(relay protocol.RunnerID) {
	if e, ok := n.reg.GetByIdentity(relay); ok {
		n.drop(e.ID)
	}
	for {
		var next objproto.ConnectionID
		depth := 0
		for _, e := range n.reg.List() {
			chain := viaChain(&e)
			behind := false
			for _, up := range chain {
				behind = behind || up.Identity == relay
			}
			if behind && (depth == 0 || len(chain) < depth) {
				next, depth = e.ID, len(chain)
			}
		}
		if depth == 0 {
			return
		}
		n.drop(next)
	}
}

// drop ends a connection the way the server does: out of the registry, then
// the dialer's OnClosed.
func (n *fakeNet) drop(cid objproto.ConnectionID) {
	n.reg.Remove(cid)
	n.mu.Lock()
	o := n.origins[cid]
	delete(n.origins, cid)
	n.mu.Unlock()
	if o != nil && o.OnClosed != nil {
		go o.OnClosed()
	}
}

func (n *fakeNet) callCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.calls)
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func dialRow(m *dialManager, id uint32) protocol.RunnerDialRow {
	for _, r := range m.States() {
		if r.Id == id {
			return r
		}
	}
	return protocol.RunnerDialRow{}
}

type dialerFixture struct {
	n     *fakeNet
	store *RunnerDialStore
	key   ed25519.PublicKey
	ctx   context.Context
}

func newDialerFixture(t *testing.T) *dialerFixture {
	t.Helper()
	key, _, _ := ed25519.GenerateKey(nil)
	keys, _ := LoadRunnerKeyStore("", []RunnerKeyRecord{{Key: key}})
	store, _ := LoadRunnerDialStore("")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &dialerFixture{n: newFakeNet(t, keys, store, key), store: store, key: key, ctx: ctx}
}

func (f *dialerFixture) add(t *testing.T, cands ...string) RunnerDialRecord {
	t.Helper()
	rec, err := f.store.Add(RunnerDialRecord{Candidates: cands, Key: f.key})
	if err != nil {
		t.Fatal(err)
	}
	f.n.m.Add(rec)
	return rec
}

func TestDialerConnectsAndRedialsAfterDrop(t *testing.T) {
	f := newDialerFixture(t)
	f.n.m.Start(f.ctx)
	rec := f.add(t, "ws:127.0.0.1:9500-*")
	eventually(t, "connected", func() bool { return dialRow(f.n.m, rec.ID).DialState == protocol.RunnerDialState_Connected })
	first, _ := f.n.reg.GetByIdentity(runnerIDOf("one-runner"))
	f.n.drop(first.ID)
	eventually(t, "re-dialed after the drop", func() bool {
		e, ok := f.n.reg.GetByIdentity(runnerIDOf("one-runner"))
		return ok && e.ID != first.ID && dialRow(f.n.m, rec.ID).DialState == protocol.RunnerDialState_Connected
	})
}

func TestDialerBackoffResetsAfterSuccess(t *testing.T) {
	f := newDialerFixture(t)
	var mu sync.Mutex
	failures := 3
	f.n.fail = func(objproto.ConnectionID) error {
		mu.Lock()
		defer mu.Unlock()
		if failures > 0 {
			failures--
			return errors.New("refused")
		}
		return nil
	}
	f.n.m.Start(f.ctx)
	rec := f.add(t, "ws:127.0.0.1:9501-*")
	eventually(t, "connected", func() bool { return dialRow(f.n.m, rec.ID).DialState == protocol.RunnerDialState_Connected })
	e, _ := f.n.reg.GetByIdentity(runnerIDOf("one-runner"))
	f.n.drop(e.ID)
	eventually(t, "reconnected", func() bool { return f.n.callCount() >= 5 })
	f.n.mu.Lock()
	sleeps := append([]time.Duration(nil), f.n.sleeps...)
	f.n.mu.Unlock()
	want := []time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond, 20 * time.Millisecond}
	if len(sleeps) < len(want) || fmt.Sprint(sleeps[:len(want)]) != fmt.Sprint(want) {
		t.Fatalf("sleeps = %v, want prefix %v (doubling to the cap, reset after a success)", sleeps, want)
	}
}

func TestDialerWalksCandidatesInOrder(t *testing.T) {
	f := newDialerFixture(t)
	f.n.fail = func(cid objproto.ConnectionID) error {
		if cid.Addr.Port() == 9502 {
			return errors.New("dead")
		}
		return nil
	}
	f.n.m.Start(f.ctx)
	rec := f.add(t, "ws:127.0.0.1:9502-*", "ws:127.0.0.1:9503-*")
	eventually(t, "connected", func() bool { return dialRow(f.n.m, rec.ID).DialState == protocol.RunnerDialState_Connected })
	f.n.mu.Lock()
	calls := append([]string(nil), f.n.calls...)
	f.n.mu.Unlock()
	if len(calls) < 2 || calls[0] != "ws:127.0.0.1:9502" || calls[1] != "ws:127.0.0.1:9503" {
		t.Fatalf("calls %v, want 9502 then 9503", calls)
	}
	if r := dialRow(f.n.m, rec.ID); r.Answered != 1 {
		t.Fatalf("answered = %d, want 1", r.Answered)
	}
}

func TestDialerUnresolvableCandidateWaitsThenConnects(t *testing.T) {
	f := newDialerFixture(t)
	var mu sync.Mutex
	resolvable := false
	f.n.m.cfg.Resolve = func(spec string) (objproto.ConnectionID, error) {
		mu.Lock()
		defer mu.Unlock()
		if !resolvable {
			return objproto.ConnectionID{}, fmt.Errorf("candidate %q: no such host", spec)
		}
		return objproto.ParseConnectionID("ws:127.0.0.1:9504-*", objproto.ParseOption_AllowRandomID)
	}
	f.n.m.Start(f.ctx)
	rec := f.add(t, "ws:runner.example:9504-*")
	eventually(t, "waiting with the resolution error", func() bool {
		r := dialRow(f.n.m, rec.ID)
		return r.DialState == protocol.RunnerDialState_Waiting && strings.Contains(string(r.LastError), "runner.example")
	})
	mu.Lock()
	resolvable = true
	mu.Unlock()
	eventually(t, "connected once it resolves", func() bool { return dialRow(f.n.m, rec.ID).DialState == protocol.RunnerDialState_Connected })
}

func TestDialerAdoptsOneShotConnectionWithoutTouchingTasks(t *testing.T) {
	f := newDialerFixture(t)
	oneShot := pcid(t, "ws:127.0.0.1:9505-77")
	if _, err := f.n.reg.Add(&RunnerEntry{ID: oneShot, Identity: runnerIDOf("one-runner"), Key: f.key,
		Conn: &fakeConn{id: oneShot}, ActiveTasks: map[string]struct{}{"00112233445566778899aabbccddeeff": {}}}); err != nil {
		t.Fatal(err)
	}
	f.n.m.Start(f.ctx)
	rec := f.add(t, "ws:127.0.0.1:9505-*")
	eventually(t, "adopted", func() bool { return dialRow(f.n.m, rec.ID).DialState == protocol.RunnerDialState_Connected })
	if c := f.n.callCount(); c != 0 {
		t.Fatalf("%d dials; adopting must not dial", c)
	}
	f.n.mu.Lock()
	link := f.n.links[oneShot]
	f.n.mu.Unlock()
	if link != rec.ID {
		t.Fatalf("SetLink record = %d, want %d", link, rec.ID)
	}
	if e, ok := f.n.reg.Get(oneShot); !ok || len(e.ActiveTasks) != 1 {
		t.Fatal("the adopted connection or its task was disturbed")
	}
}

func TestSameAddressSecondRecordIsDuplicateWithoutDialing(t *testing.T) {
	f := newDialerFixture(t)
	f.n.m.Start(f.ctx)
	a := f.add(t, "ws:127.0.0.1:9506-*")
	eventually(t, "a connected", func() bool { return dialRow(f.n.m, a.ID).DialState == protocol.RunnerDialState_Connected })
	calls := f.n.callCount()
	b := f.add(t, "ws:127.0.0.1:9506-1") // same address, different text
	eventually(t, "b duplicate", func() bool { return dialRow(f.n.m, b.ID).DialState == protocol.RunnerDialState_Duplicate })
	if r := dialRow(f.n.m, b.ID); r.DuplicateOf != a.ID {
		t.Fatalf("duplicate_of = %d, want %d", r.DuplicateOf, a.ID)
	}
	if f.n.callCount() != calls {
		t.Fatal("the second record dialed a runner the first already holds")
	}
}

func TestRuntimeDuplicateStopsDialing(t *testing.T) {
	f := newDialerFixture(t)
	f.n.m.Start(f.ctx)
	// One runner reachable over two transports: the addresses differ, so the
	// adopt check cannot see it; the identity takeover does.
	a := f.add(t, "ws:127.0.0.1:9507-*")
	eventually(t, "a connected", func() bool { return dialRow(f.n.m, a.ID).DialState == protocol.RunnerDialState_Connected })
	b := f.add(t, "udp:127.0.0.1:9508-*")
	eventually(t, "one of them duplicate", func() bool {
		return dialRow(f.n.m, a.ID).DialState == protocol.RunnerDialState_Duplicate ||
			dialRow(f.n.m, b.ID).DialState == protocol.RunnerDialState_Duplicate
	})
	settled := f.n.callCount()
	time.Sleep(3 * 80 * time.Millisecond) // 3x the backoff cap
	if f.n.callCount() != settled {
		t.Fatalf("still switching: %d dials after settling at %d", f.n.callCount(), settled)
	}
}

func TestTwoSlotsOneKeyAreNotDuplicates(t *testing.T) {
	f := newDialerFixture(t)
	f.n.identity = func(cid objproto.ConnectionID) protocol.RunnerID {
		return runnerIDOf(fmt.Sprintf("slot-%d", cid.Addr.Port()))
	}
	f.n.m.Start(f.ctx)
	a := f.add(t, "ws:127.0.0.1:9509-*")
	b := f.add(t, "ws:127.0.0.1:9510-*")
	eventually(t, "both connected", func() bool {
		return dialRow(f.n.m, a.ID).DialState == protocol.RunnerDialState_Connected &&
			dialRow(f.n.m, b.ID).DialState == protocol.RunnerDialState_Connected
	})
}

func TestLoadedRecordWithUnknownKeyStaysAndReportsIt(t *testing.T) {
	f := newDialerFixture(t)
	stranger, _, _ := ed25519.GenerateKey(nil)
	rec, _ := f.store.Add(RunnerDialRecord{Candidates: []string{"ws:127.0.0.1:9511-*"}, Key: stranger})
	f.n.m.Start(f.ctx) // starts every stored record
	eventually(t, "waiting on the key", func() bool {
		r := dialRow(f.n.m, rec.ID)
		return r.DialState == protocol.RunnerDialState_Waiting && string(r.LastError) == "key not enrolled"
	})
	if f.n.callCount() != 0 {
		t.Fatal("dialed for a key that is not enrolled")
	}
	if _, ok := f.store.Get(rec.ID); !ok {
		t.Fatal("the record was deleted")
	}
}

func TestRemoveLeavesConnectionUp(t *testing.T) {
	f := newDialerFixture(t)
	f.n.m.Start(f.ctx)
	rec := f.add(t, "ws:127.0.0.1:9512-*")
	eventually(t, "connected", func() bool { return dialRow(f.n.m, rec.ID).DialState == protocol.RunnerDialState_Connected })
	e, _ := f.n.reg.GetByIdentity(runnerIDOf("one-runner"))
	f.n.m.Stop(rec.ID)
	if f.n.m.running(rec.ID) {
		t.Fatal("the loop still runs after Stop")
	}
	if _, ok := f.n.reg.Get(e.ID); !ok {
		t.Fatal("Stop closed the live connection")
	}
	calls := f.n.callCount()
	f.n.drop(e.ID)
	time.Sleep(100 * time.Millisecond)
	if f.n.callCount() != calls {
		t.Fatal("a stopped record dialed again")
	}
}

func TestRecordsPointingAt(t *testing.T) {
	f := newDialerFixture(t)
	f.n.m.Start(f.ctx)
	rec := f.add(t, "ws:127.0.0.1:9513-*")
	eventually(t, "connected", func() bool { return dialRow(f.n.m, rec.ID).DialState == protocol.RunnerDialState_Connected })
	e, _ := f.n.reg.GetByIdentity(runnerIDOf("one-runner"))
	if got := f.n.m.RecordsPointingAt(e); len(got) != 1 || got[0] != rec.ID {
		t.Fatalf("live connection: %v", got)
	}
	// A restarted runner: new identity, same port, not connected to the record.
	other := RunnerEntry{ID: pcid(t, "ws:127.0.0.1:9513-5"), Identity: runnerIDOf("restarted"), Key: f.key}
	if got := f.n.m.RecordsPointingAt(other); len(got) != 1 || got[0] != rec.ID {
		t.Fatalf("by address: %v", got)
	}
	stranger := RunnerEntry{ID: pcid(t, "ws:127.0.0.1:9999-5"), Identity: runnerIDOf("stranger")}
	if got := f.n.m.RecordsPointingAt(stranger); len(got) != 0 {
		t.Fatalf("a runner the record never named: %v", got)
	}
}

// The server loads runner-dials.json and dials it from serve — end to end over
// a real listen-mode runner.
func TestServerDialsStoredRecordAtStartup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	_, ka, _ := ed25519.GenerateKey(nil)
	keys, _ := LoadRunnerKeyStore("", []RunnerKeyRecord{{Key: ka.Public().(ed25519.PublicKey)}})
	dials, err := LoadRunnerDialStore(dir + "/runner-dials.json")
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := dials.Add(RunnerDialRecord{Candidates: []string{"ws:127.0.0.1:18671-*"}, Key: ka.Public().(ed25519.PublicKey)})
	f := newOriginFixtureWith(t, ctx, "18670", "18671", ka, Config{RunnerKeys: keys, RunnerDials: dials, DataDir: dir})
	e := f.waitRunner(t, "origin-runner")
	if info := toRunnerInfo(e); info.Link != protocol.RunnerLink_DialRecord || info.LinkRecord != rec.ID {
		t.Fatalf("link %v record %d, want dial_record %d", info.Link, info.LinkRecord, rec.ID)
	}
	f.s.kickConn(e.ID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if again, ok := f.s.registry.GetByIdentity(e.Identity); ok && again.ID != e.ID {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the record did not re-dial the runner after its connection was closed")
}

func TestResolveDialCandidateURL(t *testing.T) {
	targets := transport.NewWebSocketTargets()
	resolve := resolveDialCandidate(targets)
	a, err := resolve("wss://h/ws")
	if err != nil {
		t.Fatal(err)
	}
	b, err := resolve("wss://h/ws")
	if err != nil {
		t.Fatal(err)
	}
	key, named := objproto.NamedFromAddrPort(a.Addr)
	if a.Transport != "wss" || !named || a.Addr != b.Addr {
		t.Fatalf("resolve = %v then %v, want one named wss address", a, b)
	}
	if tg, ok := targets.Lookup(key); !ok || tg.String() != "wss://h/ws" {
		t.Fatalf("table holds %v, %v; want wss://h/ws", tg, ok)
	}
	ip, err := resolve("ws:127.0.0.1:9-*")
	if err != nil || ip.Transport != "ws" || ip.Addr.String() != "127.0.0.1:9" {
		t.Fatalf("IP candidate = %v, %v", ip, err)
	}
	if _, err := resolveDialCandidate(nil)("wss://h/ws"); err == nil {
		t.Fatal("URL candidate resolved on a server with no WebSocket leg")
	}
}

// Two runners reachable at one address (one NAT, one proxy) on different keys:
// kicking one must not take the other's record (spec D11).
func TestRecordsPointingAtRequiresKeyForAddressMatch(t *testing.T) {
	mineKey, _, _ := ed25519.GenerateKey(nil)
	theirKey, _, _ := ed25519.GenerateKey(nil)
	keys, _ := LoadRunnerKeyStore("", []RunnerKeyRecord{{Key: mineKey}, {Key: theirKey}})
	store, _ := LoadRunnerDialStore("")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	n := newFakeNet(t, keys, store, mineKey)
	n.fail = func(objproto.ConnectionID) error { return errTestRefused } // both wait, addresses resolved
	n.m.Start(ctx)
	var ids []uint32
	for _, k := range []ed25519.PublicKey{mineKey, theirKey} {
		rec, err := store.Add(RunnerDialRecord{Candidates: []string{"ws:127.0.0.1:9600-*"}, Key: k})
		if err != nil {
			t.Fatal(err)
		}
		n.m.Add(rec)
		ids = append(ids, rec.ID)
	}
	for _, id := range ids {
		eventually(t, "waiting", func() bool { return dialRow(n.m, id).DialState == protocol.RunnerDialState_Waiting })
	}
	e := RunnerEntry{ID: pcid(t, "ws:127.0.0.1:9600-5"), Identity: runnerIDOf("someone"), Key: mineKey}
	if got := n.m.RecordsPointingAt(e); len(got) != 1 || got[0] != ids[0] {
		t.Fatalf("RecordsPointingAt = %v, want only %d (the record on the runner's key)", got, ids[0])
	}
}

// A record's dial names the candidate it walked to; adoption and Stop set and
// clear the registry's link target (spec D12).
func TestDialRecordLinkTarget(t *testing.T) {
	f := newDialerFixture(t)
	f.n.fail = func(cid objproto.ConnectionID) error {
		if cid.Addr.Port() == 9700 {
			return errTestRefused
		}
		return nil
	}
	f.n.m.Start(f.ctx)
	rec := f.add(t, "ws:127.0.0.1:9700-*", "ws:127.0.0.1:9701-*")
	eventually(t, "connected", func() bool { return dialRow(f.n.m, rec.ID).DialState == protocol.RunnerDialState_Connected })
	e, _ := f.n.reg.GetByIdentity(runnerIDOf("one-runner"))
	f.n.mu.Lock()
	got := f.n.answered[e.ID]
	f.n.mu.Unlock()
	if got != "ws:127.0.0.1:9701-*" {
		t.Fatalf("DialOrigin.Candidate = %q, want the candidate that answered", got)
	}
	f.n.m.Stop(rec.ID)
	f.n.mu.Lock()
	cleared, ok := f.n.targets[e.ID]
	f.n.mu.Unlock()
	if !ok || cleared != "" {
		t.Fatalf("Stop: SetLink target = %q (called %v), want it cleared", cleared, ok)
	}
}

func TestAdoptionSetsLinkTarget(t *testing.T) {
	f := newDialerFixture(t)
	oneShot := pcid(t, "ws:127.0.0.1:9702-77")
	if _, err := f.n.reg.Add(&RunnerEntry{ID: oneShot, Identity: runnerIDOf("one-runner"), Key: f.key,
		Conn: &fakeConn{id: oneShot}, ActiveTasks: map[string]struct{}{}}); err != nil {
		t.Fatal(err)
	}
	f.n.m.Start(f.ctx)
	rec := f.add(t, "ws:127.0.0.1:9702-*")
	eventually(t, "adopted", func() bool { return dialRow(f.n.m, rec.ID).DialState == protocol.RunnerDialState_Connected })
	f.n.mu.Lock()
	got := f.n.targets[oneShot]
	f.n.mu.Unlock()
	if got != "ws:127.0.0.1:9702-*" {
		t.Fatalf("adoption SetLink target = %q, want the record's candidate", got)
	}
}

func TestRegistryLinkTargetReachesRunnerInfo(t *testing.T) {
	reg := NewRegistry()
	cid := pcid(t, "ws:127.0.0.1:9703-1")
	if _, err := reg.Add(&RunnerEntry{ID: cid, Identity: runnerIDOf("r"), Conn: &fakeConn{id: cid}, ActiveTasks: map[string]struct{}{}}); err != nil {
		t.Fatal(err)
	}
	reg.SetLink(cid, protocol.RunnerLink_DialRecord, 7, "wss://h/ws")
	e, _ := reg.Get(cid)
	if info := toRunnerInfo(e); string(info.LinkTarget) != "wss://h/ws" || info.LinkRecord != 7 {
		t.Fatalf("RunnerInfo link_target = %q record %d", info.LinkTarget, info.LinkRecord)
	}
	reg.SetLink(cid, protocol.RunnerLink_DialedOut, 0, "")
	e, _ = reg.Get(cid)
	if e.LinkTarget != "" {
		t.Fatalf("LinkTarget = %q after dialed_out", e.LinkTarget)
	}
}

// cid= in ls for a named runner pastes back into a by_conn_id selector.
func TestByConnIDSelectsNamedRunner(t *testing.T) {
	cid := objproto.NewConnectionID("wss", objproto.NamedAddrPort([8]byte{1, 2, 3}), 99)
	back, err := objproto.ParseConnectionID(cid.String(), objproto.ParseOption_ResolveAddr)
	if err != nil {
		t.Fatal(err)
	}
	var sel protocol.RunnerSelector
	sel.Kind = protocol.RunnerSelectorKind_ByConnId
	sel.SetConnId(protocol.ConnIDFromObjproto(back))
	if !selectorMatches(sel, &RunnerEntry{ID: cid}) {
		t.Fatalf("by_conn_id %s does not select the runner at %s", back, cid)
	}
}

// --- a record that reaches its runner through another record's runner ---
// (docs/superpowers/specs/2026-12-17-dial-record-via-record-design.md)

const (
	viaRelayCand  = "ws:127.0.0.1:9600-*"
	viaGuestCand  = "ws:192.0.2.5:7541-*"
	viaGuest2Cand = "ws:192.0.2.6:7541-*"
)

type viaFixture struct {
	*dialerFixture
	guestKey ed25519.PublicKey
	relayGen int
	gate     chan struct{} // closed once the relay may be dialed
}

// newViaFixture: a relay record's runner (key A) and guests (key B). The relay's identity is
// "relay-<generation>", so a test can make it come back as a different runner.
func newViaFixture(t *testing.T) *viaFixture {
	t.Helper()
	relayKey, _, _ := ed25519.GenerateKey(nil)
	guestKey, _, _ := ed25519.GenerateKey(nil)
	keys, _ := LoadRunnerKeyStore("", []RunnerKeyRecord{{Key: relayKey}, {Key: guestKey}})
	store, _ := LoadRunnerDialStore("")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f := &viaFixture{dialerFixture: &dialerFixture{n: newFakeNet(t, keys, store, relayKey), store: store, key: relayKey, ctx: ctx},
		guestKey: guestKey, relayGen: 1, gate: make(chan struct{})}
	f.n.viaKey = guestKey
	relayAddr := pcid(t, "ws:127.0.0.1:9600-1")
	f.n.identity = func(cid objproto.ConnectionID) protocol.RunnerID {
		switch {
		case sameAddr(cid, relayAddr):
			f.n.mu.Lock()
			defer f.n.mu.Unlock()
			return runnerIDOf(fmt.Sprintf("relay-%d", f.relayGen))
		case cid.Addr.Addr().String() == "192.0.2.6":
			return runnerIDOf("guest-2")
		}
		return runnerIDOf("guest-1")
	}
	f.n.fail = func(cid objproto.ConnectionID) error {
		if sameAddr(cid, relayAddr) {
			select {
			case <-f.gate:
			default:
				return errors.New("the relay is not reachable yet")
			}
		}
		return nil
	}
	return f
}

func (f *viaFixture) addVia(t *testing.T, via uint32, cands ...string) RunnerDialRecord {
	t.Helper()
	rec, err := f.store.Add(RunnerDialRecord{Candidates: cands, Key: f.guestKey, ViaRecord: via})
	if err != nil {
		t.Fatal(err)
	}
	f.n.m.Add(rec)
	return rec
}

func (f *viaFixture) viaCalls() []viaCall {
	f.n.mu.Lock()
	defer f.n.mu.Unlock()
	return append([]viaCall(nil), f.n.viaCalls...)
}

func (f *viaFixture) connected(id uint32) func() bool {
	return func() bool { return dialRow(f.n.m, id).DialState == protocol.RunnerDialState_Connected }
}

func TestViaRecordWaitsForItsRelayRecordThenRegistersThroughIt(t *testing.T) {
	f := newViaFixture(t)
	f.n.m.Start(f.ctx)
	relay := f.add(t, viaRelayCand)
	guest := f.addVia(t, relay.ID, viaGuestCand)
	want := "waiting for relay record " + FormatDialRecordID(relay.ID)
	eventually(t, "the via record says it waits for the relay record", func() bool {
		r := dialRow(f.n.m, guest.ID)
		return r.DialState == protocol.RunnerDialState_Waiting && strings.Contains(string(r.LastError), want)
	})
	if n := len(f.viaCalls()); n != 0 {
		t.Fatalf("%d dials through a relay that is not connected", n)
	}
	close(f.gate)
	eventually(t, "the relay record connects", f.connected(relay.ID))
	eventually(t, "the via record registers through it", f.connected(guest.ID))
	calls := f.viaCalls()
	if len(calls) != 1 || calls[0].via != runnerIDOf("relay-1") || calls[0].target.Addr.Addr().String() != "192.0.2.5" {
		t.Fatalf("via calls = %+v", calls)
	}
	// What the loop handed the connection layer is the RECORD's origin.
	var o *DialOrigin
	for _, got := range f.n.origins {
		if got.RecordID == guest.ID {
			o = got
		}
	}
	if o == nil || o.Link != protocol.RunnerLink_DialRecord || !o.ExpectKey.Equal(f.guestKey) || o.Candidate != viaGuestCand {
		t.Fatalf("origin = %+v", o)
	}
}

func TestViaRecordRefusedWhenTheRelayedRunnerSignsWithAnotherKey(t *testing.T) {
	f := newViaFixture(t)
	f.n.viaKey = f.key // not the record's key
	close(f.gate)
	f.n.m.Start(f.ctx)
	relay := f.add(t, viaRelayCand)
	guest := f.addVia(t, relay.ID, viaGuestCand)
	eventually(t, "the refusal reaches the record", func() bool {
		return strings.HasPrefix(string(dialRow(f.n.m, guest.ID).LastError), "key mismatch")
	})
	if _, ok := f.n.reg.GetByIdentity(runnerIDOf("guest-1")); ok {
		t.Fatal("a runner on the wrong key was registered through the relay")
	}
	if dialRow(f.n.m, guest.ID).DialState == protocol.RunnerDialState_Connected {
		t.Fatal("the record counts a refused runner as connected")
	}
}

func TestViaRecordRegistersAgainAfterItsRelayedConnectionEnds(t *testing.T) {
	f := newViaFixture(t)
	close(f.gate)
	f.n.m.Start(f.ctx)
	relay := f.add(t, viaRelayCand)
	guest := f.addVia(t, relay.ID, viaGuestCand)
	eventually(t, "connected", f.connected(guest.ID))
	e, _ := f.n.reg.GetByIdentity(runnerIDOf("guest-1"))
	f.n.drop(e.ID)
	eventually(t, "registered again", func() bool { return len(f.viaCalls()) == 2 && f.connected(guest.ID)() })
}

func TestViaRecordFollowsItsRelayToANewIdentity(t *testing.T) {
	f := newViaFixture(t)
	close(f.gate)
	f.n.m.Start(f.ctx)
	relay := f.add(t, viaRelayCand)
	guest := f.addVia(t, relay.ID, viaGuestCand)
	eventually(t, "connected", f.connected(guest.ID))
	// The relay runner restarts and comes back as a different runner; its connection takes
	// the relayed one with it.
	f.n.mu.Lock()
	f.relayGen = 2
	f.n.mu.Unlock()
	f.n.dropWithDependents(runnerIDOf("relay-1"))
	eventually(t, "registered through the NEW relay identity", func() bool {
		c := f.viaCalls()
		return len(c) >= 2 && c[len(c)-1].via == runnerIDOf("relay-2") && f.connected(guest.ID)()
	})
	for _, c := range f.viaCalls()[1:] {
		if c.via == runnerIDOf("relay-1") {
			t.Fatal("a relayed dial named the relay's OLD identity after it was gone")
		}
	}
}

func TestTwoViaRecordsThroughOneRelayBothRegister(t *testing.T) {
	f := newViaFixture(t)
	f.n.viaDelay = 40 * time.Millisecond // wide enough for two setups to overlap if nothing stops them
	close(f.gate)
	f.n.m.Start(f.ctx)
	relay := f.add(t, viaRelayCand)
	a := f.addVia(t, relay.ID, viaGuestCand)
	b := f.addVia(t, relay.ID, viaGuest2Cand)
	eventually(t, "both register", func() bool { return f.connected(a.ID)() && f.connected(b.ID)() })
	f.n.mu.Lock()
	most := f.n.viaMaxInFlight
	f.n.mu.Unlock()
	if most != 1 {
		t.Fatalf("%d relay setups ran at once through one relay; a second request supersedes the first", most)
	}
}

func TestViaRecordAdoptsARelayedRunnerAlreadyRegistered(t *testing.T) {
	f := newViaFixture(t)
	close(f.gate)
	f.n.m.Start(f.ctx)
	relay := f.add(t, viaRelayCand)
	eventually(t, "the relay connects", f.connected(relay.ID))
	relayEntry, _ := f.n.reg.GetByIdentity(runnerIDOf("relay-1"))
	slot := objproto.NewConnectionID(relayEntry.ID.Transport, relayEntry.ID.Addr, 77)
	if _, err := f.n.reg.Add(&RunnerEntry{ID: slot, Identity: runnerIDOf("guest-1"), Key: f.guestKey,
		Conn: &fakeConn{id: slot}, Via: &relayEntry, ViaDialAddr: pcid(t, "ws:192.0.2.5:7541-9"),
		ActiveTasks: map[string]struct{}{"00112233445566778899aabbccddeeff": {}}}); err != nil {
		t.Fatal(err)
	}
	guest := f.addVia(t, relay.ID, viaGuestCand)
	eventually(t, "adopted", f.connected(guest.ID))
	if n := len(f.viaCalls()); n != 0 {
		t.Fatalf("%d dials through the relay; adopting must not dial (it would displace the live runner)", n)
	}
	if e, ok := f.n.reg.Get(slot); !ok || len(e.ActiveTasks) != 1 {
		t.Fatal("the adopted connection or its task was disturbed")
	}
	f.n.mu.Lock()
	linked := f.n.links[slot]
	f.n.mu.Unlock()
	if linked != guest.ID {
		t.Fatalf("SetLink record = %d, want %d", linked, guest.ID)
	}
}

func TestRecordsPointingAtFindsARelayedEntryByItsCandidateAddress(t *testing.T) {
	f := newViaFixture(t)
	close(f.gate)
	f.n.m.Start(f.ctx)
	relay := f.add(t, viaRelayCand)
	guest := f.addVia(t, relay.ID, viaGuestCand)
	eventually(t, "connected", f.connected(guest.ID))
	relayEntry, _ := f.n.reg.GetByIdentity(runnerIDOf("relay-1"))
	// An entry the loop does not hold and whose identity it never saw, relayed through the
	// relay this record uses, dialed at this record's address: only the ADDRESS can say it
	// is this record's (its ID is the relay's address plus a slot).
	e := RunnerEntry{ID: objproto.NewConnectionID(relayEntry.ID.Transport, relayEntry.ID.Addr, 4242),
		Identity: runnerIDOf("someone-else"), Key: f.guestKey, Via: &relayEntry, ViaDialAddr: pcid(t, "ws:192.0.2.5:7541-9")}
	if got := f.n.m.RecordsPointingAt(e); len(got) != 1 || got[0] != guest.ID {
		t.Fatalf("RecordsPointingAt = %v, want [%d]: a relayed entry matches by the address it was dialed at, not its slot", got, guest.ID)
	}
	// The same address relayed through some OTHER runner is another runner.
	other := e
	other.Via = &RunnerEntry{ID: relayEntry.ID, Identity: runnerIDOf("a-different-relay")}
	if got := f.n.m.RecordsPointingAt(other); len(got) != 0 {
		t.Fatalf("RecordsPointingAt(behind another relay) = %v, want none", got)
	}
}

// The relay and its guest may sign with the same key (one key serves every slot of a user on a
// machine). Then the key tells them apart not at all, and an address match has to: a relayed
// entry sits under the relay's own address plus a slot, which a record for the RELAY must not
// take for its own runner.
func TestRelaysRecordIsNotTakenInByItsOwnGuestWhenTheyShareAKey(t *testing.T) {
	f := newViaFixture(t)
	f.guestKey, f.n.viaKey = f.key, f.key
	close(f.gate)
	f.n.m.Start(f.ctx)
	relay := f.add(t, viaRelayCand)
	guest := f.addVia(t, relay.ID, viaGuestCand)
	eventually(t, "both connected", func() bool { return f.connected(relay.ID)() && f.connected(guest.ID)() })
	g, _ := f.n.reg.GetByIdentity(runnerIDOf("guest-1"))
	if got := f.n.m.RecordsPointingAt(g); len(got) != 1 || got[0] != guest.ID {
		t.Fatalf("RecordsPointingAt(guest) = %v, want only %d: the relay's record must not point at its guest", got, guest.ID)
	}
	// The relay's connection ends but its guest's entry lingers (a UDP relay's inactivity
	// sweep, or a teardown race). The relay's record must dial its relay again, not decide
	// the lingering guest is its runner and yield to the guest's record for good.
	r, _ := f.n.reg.GetByIdentity(runnerIDOf("relay-1"))
	f.n.drop(r.ID)
	eventually(t, "the relay's record connects again", func() bool {
		return f.connected(relay.ID)() && f.n.callCount() >= 2
	})
	if row := dialRow(f.n.m, relay.ID); row.DialState == protocol.RunnerDialState_Duplicate || row.DuplicateOf != 0 {
		t.Fatalf("the relay's record yielded (state %v, duplicate_of %d) to its own guest's", row.DialState, row.DuplicateOf)
	}
}

// Two guests at the same internal address behind two different relays are two runners; a
// record for one must neither adopt nor yield to the other's connection.
func TestTheSameGuestAddressBehindTwoRelaysIsTwoRunners(t *testing.T) {
	f := newViaFixture(t)
	f.guestKey, f.n.viaKey = f.key, f.key
	close(f.gate)
	relayB := pcid(t, "ws:127.0.0.1:9601-1")
	relayA := pcid(t, "ws:127.0.0.1:9600-1")
	f.n.identity = func(cid objproto.ConnectionID) protocol.RunnerID {
		switch {
		case sameAddr(cid, relayA):
			return runnerIDOf("relay-a")
		case sameAddr(cid, relayB):
			return runnerIDOf("relay-b")
		}
		return runnerIDOf("direct")
	}
	f.n.viaIdentity = func(_ objproto.ConnectionID, via protocol.RunnerID) protocol.RunnerID {
		return runnerIDOf("guest-behind-" + string(via.Id[:7]))
	}
	f.n.m.Start(f.ctx)
	ra := f.add(t, viaRelayCand)
	rb := f.add(t, "ws:127.0.0.1:9601-*")
	ga := f.addVia(t, ra.ID, viaGuestCand)
	eventually(t, "the first guest connects", f.connected(ga.ID))
	gb := f.addVia(t, rb.ID, viaGuestCand) // the same candidate text, behind the other relay
	eventually(t, "the second guest connects through ITS relay", f.connected(gb.ID))
	if row := dialRow(f.n.m, gb.ID); row.DialState == protocol.RunnerDialState_Duplicate {
		t.Fatalf("the second guest's record yielded to the first's")
	}
	calls := f.viaCalls()
	if len(calls) != 2 || calls[0].via == calls[1].via {
		t.Fatalf("via calls = %+v, want one through each relay", calls)
	}
}

// A record removed while it waits its turn behind another setup through the same relay must
// not dial afterwards: `runner dial rm` stops the re-dialing.
func TestAViaRecordRemovedWhileQueuedBehindAnotherSetupDoesNotDial(t *testing.T) {
	f := newViaFixture(t)
	f.n.viaDelay = 150 * time.Millisecond
	close(f.gate)
	f.n.m.Start(f.ctx)
	relay := f.add(t, viaRelayCand)
	eventually(t, "the relay connects", f.connected(relay.ID))
	a := f.addVia(t, relay.ID, viaGuestCand)
	b := f.addVia(t, relay.ID, viaGuest2Cand)
	eventually(t, "one setup is in flight", func() bool { return len(f.viaCalls()) == 1 })
	queued := b.ID
	if f.viaCalls()[0].target.Addr.Addr().String() == "192.0.2.6" {
		queued = a.ID
	}
	f.n.m.Stop(queued)
	time.Sleep(500 * time.Millisecond)
	if n := len(f.viaCalls()); n != 1 {
		t.Fatalf("%d relayed dials; the record removed while queued dialed after all", n)
	}
}

// While a record waits for its relay record it looks again soon, not at the end of a doubled
// backoff: waiting for another record is not failing.
func TestViaRecordWaitsWithTheInitialBackoff(t *testing.T) {
	f := newViaFixture(t) // the relay is never reachable
	f.n.m.Start(f.ctx)
	relay := f.add(t, viaRelayCand)
	guest := f.addVia(t, relay.ID, viaGuestCand)
	eventually(t, "waiting for the relay record", func() bool {
		return strings.Contains(string(dialRow(f.n.m, guest.ID).LastError), "waiting for relay record")
	})
	time.Sleep(300 * time.Millisecond)
	// The relay record itself backs off (it fails); the via record's waits must all be the
	// initial one. Sleeps are recorded for every loop, so look at how many the via loop took.
	f.n.mu.Lock()
	defer f.n.mu.Unlock()
	short := 0
	for _, d := range f.n.sleeps {
		if d == 20*time.Millisecond { // BackoffInitial in the fake
			short++
		}
	}
	if short < 5 {
		t.Fatalf("only %d initial-length waits in 300 ms (sleeps %v): the via loop's backoff doubles", short, f.n.sleeps)
	}
}

// --- a chain of records: a record through a record that is itself relayed ---

const (
	chainMidCand  = viaGuestCand          // record b, through the relay record a
	chainLastCand = viaGuest2Cand         // record c, through b
	chainSideCand = "ws:192.0.2.7:7541-*" // record d, through a, beside b
)

// newChainFixture is newViaFixture with a third relayed address: the runner at 192.0.2.5 is
// "guest-1", at 192.0.2.6 "guest-2", at 192.0.2.7 "guest-3".
func newChainFixture(t *testing.T) *viaFixture {
	f := newViaFixture(t)
	two := f.n.identity
	f.n.identity = func(cid objproto.ConnectionID) protocol.RunnerID {
		if cid.Addr.Addr().String() == "192.0.2.7" {
			return runnerIDOf("guest-3")
		}
		return two(cid)
	}
	return f
}

func (f *viaFixture) lastErr(id uint32) string { return string(dialRow(f.n.m, id).LastError) }

// identitiesAbove names the runners the runner id is relayed through, nearest first.
func (f *viaFixture) identitiesAbove(id protocol.RunnerID) []string {
	e, ok := f.n.reg.GetLiveByIdentity(id)
	if !ok {
		return nil
	}
	var out []string
	for _, up := range viaChain(e) {
		out = append(out, strings.TrimRight(string(up.Identity.Id[:]), "\x00"))
	}
	return out
}

// Three records in a chain (a direct, b through a, c through b): each waits for ITS relay
// record, not for the first of the chain, and once the first connects they register one after
// the other, c through b's runner, which is itself relayed through a's.
func TestAChainOfThreeRecordsEachWaitsForItsOwnRelayThenRegistersThroughIt(t *testing.T) {
	f := newChainFixture(t)
	f.n.m.Start(f.ctx)
	a := f.add(t, viaRelayCand)
	b := f.addVia(t, a.ID, chainMidCand)
	c := f.addVia(t, b.ID, chainLastCand)
	eventually(t, "b waits for a and c waits for b", func() bool {
		return f.lastErr(b.ID) == relayWaitPrefix+FormatDialRecordID(a.ID) && f.lastErr(c.ID) == relayWaitPrefix+FormatDialRecordID(b.ID)
	})
	if n := len(f.viaCalls()); n != 0 {
		t.Fatalf("%d relayed dials while the first record of the chain has no runner", n)
	}
	close(f.gate)
	eventually(t, "all three connect", func() bool { return f.connected(a.ID)() && f.connected(b.ID)() && f.connected(c.ID)() })
	calls := f.viaCalls()
	if len(calls) != 2 || calls[0].via != runnerIDOf("relay-1") || calls[0].target.Addr.Addr().String() != "192.0.2.5" ||
		calls[1].via != runnerIDOf("guest-1") || calls[1].target.Addr.Addr().String() != "192.0.2.6" {
		t.Fatalf("relayed dials = %+v, want b's through a's runner, then c's through b's", calls)
	}
	if got := f.identitiesAbove(runnerIDOf("guest-2")); strings.Join(got, ",") != "guest-1,relay-1" {
		t.Fatalf("c's runner is relayed through %v, want guest-1 then relay-1", got)
	}
	// Every hold is its own: no record of the chain took another's runner for its own.
	for _, id := range []uint32{a.ID, b.ID, c.ID} {
		if row := dialRow(f.n.m, id); row.DuplicateOf != 0 {
			t.Fatalf("record %08x yielded to %08x", id, row.DuplicateOf)
		}
	}
}

// The first relay of a chain restarts and comes back as another runner; its connection takes
// both relayed ones with it. b registers through the new runner, and c through b's NEW
// connection, never through the entry b had before.
func TestAChainFollowsItsFirstRelayToANewIdentity(t *testing.T) {
	f := newChainFixture(t)
	close(f.gate)
	f.n.m.Start(f.ctx)
	a := f.add(t, viaRelayCand)
	b := f.addVia(t, a.ID, chainMidCand)
	c := f.addVia(t, b.ID, chainLastCand)
	eventually(t, "the chain connects", func() bool { return f.connected(b.ID)() && f.connected(c.ID)() })
	f.n.mu.Lock()
	f.relayGen = 2
	f.n.mu.Unlock()
	f.n.dropWithDependents(runnerIDOf("relay-1"))
	eventually(t, "c's runner is relayed through b's, and that through the new relay", func() bool {
		return f.connected(c.ID)() && strings.Join(f.identitiesAbove(runnerIDOf("guest-2")), ",") == "guest-1,relay-2"
	})
	for _, call := range f.viaCalls()[2:] {
		if call.via == runnerIDOf("relay-1") {
			t.Fatal("a relayed dial named the first relay's OLD identity after it was gone")
		}
	}
}

// Setups whose chains share a runner go one at a time: c's (through b's runner and, above it,
// a's) and d's (through a's runner alone) both ask a's runner for a slot. Locking only the
// runner a record names as its relay would let them run together.
func TestSetupsWhoseChainsShareARunnerGoOneAtATime(t *testing.T) {
	f := newChainFixture(t)
	close(f.gate)
	f.n.m.Start(f.ctx)
	a := f.add(t, viaRelayCand)
	b := f.addVia(t, a.ID, chainMidCand)
	eventually(t, "a and b connect", func() bool { return f.connected(a.ID)() && f.connected(b.ID)() })
	release := make(chan struct{})
	f.n.mu.Lock()
	f.n.viaHold = func(objproto.ConnectionID) { <-release }
	f.n.mu.Unlock()
	c := f.addVia(t, b.ID, chainLastCand)
	d := f.addVia(t, a.ID, chainSideCand)
	// b's own setup was the first relayed dial; one of c's and d's is the second.
	eventually(t, "one of the two setups is in flight", func() bool { return len(f.viaCalls()) >= 2 })
	time.Sleep(200 * time.Millisecond)
	if n := len(f.viaCalls()); n != 2 {
		t.Fatalf("%d relayed dials: the second setup started while the first held a's runner", n)
	}
	close(release)
	eventually(t, "both register", func() bool { return f.connected(c.ID)() && f.connected(d.ID)() })
	f.n.mu.Lock()
	defer f.n.mu.Unlock()
	for hop, most := range f.n.viaHopMax {
		if most != 1 {
			t.Fatalf("%d setups at once on runner %q", most, strings.TrimRight(string(hop.Id[:]), "\x00"))
		}
	}
}

// The locks are taken in the order of the runners' ids whatever order the chain has them in,
// and a runner that appears twice (an entry whose relay re-registered keeps the old entry
// above it) is locked once: a second Lock of the same mutex would never return.
func TestRelayHopsAreInIdOrderWithoutRepeats(t *testing.T) {
	f := newChainFixture(t)
	hex := func(ids []protocol.RunnerID) string {
		var out []string
		for _, id := range ids {
			out = append(out, strings.TrimRight(string(id.Id[:]), "\x00"))
		}
		return strings.Join(out, ",")
	}
	top := &RunnerEntry{ID: pcid(t, "ws:127.0.0.1:9700-1"), Identity: runnerIDOf("b-top"), ActiveTasks: map[string]struct{}{}}
	mid := &RunnerEntry{ID: pcid(t, "ws:127.0.0.1:9700-2"), Identity: runnerIDOf("z-mid"), Via: top, ActiveTasks: map[string]struct{}{}}
	// The same runner as top, as an older entry: what a stale Via leaves in a chain.
	again := &RunnerEntry{ID: pcid(t, "ws:127.0.0.1:9700-3"), Identity: runnerIDOf("b-top"), Via: mid}
	via := &RunnerEntry{ID: pcid(t, "ws:127.0.0.1:9700-4"), Identity: runnerIDOf("m-via"), Via: again, ActiveTasks: map[string]struct{}{}}
	if _, err := f.n.reg.Add(via); err != nil {
		t.Fatal(err)
	}
	if got := hex(f.n.m.relayHops(runnerIDOf("m-via"))); got != "b-top,m-via,z-mid" {
		t.Fatalf("relayHops = %s, want b-top,m-via,z-mid (chain order is m-via, b-top, z-mid, b-top)", got)
	}
	// A relay that is not registered is still locked itself.
	if got := hex(f.n.m.relayHops(runnerIDOf("nobody"))); got != "nobody" {
		t.Fatalf("relayHops(unregistered) = %s, want nobody", got)
	}
}

// The positive control of the test above: setups that share no runner are not held apart.
func TestSetupsThroughDifferentRelaysRunTogether(t *testing.T) {
	f := newChainFixture(t)
	close(f.gate)
	relayB := pcid(t, "ws:127.0.0.1:9601-1")
	one := f.n.identity
	f.n.identity = func(cid objproto.ConnectionID) protocol.RunnerID {
		if sameAddr(cid, relayB) {
			return runnerIDOf("relay-b")
		}
		return one(cid)
	}
	f.n.m.Start(f.ctx)
	ra := f.add(t, viaRelayCand)
	rb := f.add(t, "ws:127.0.0.1:9601-*")
	eventually(t, "both relays connect", func() bool { return f.connected(ra.ID)() && f.connected(rb.ID)() })
	release := make(chan struct{})
	f.n.mu.Lock()
	f.n.viaHold = func(objproto.ConnectionID) { <-release }
	f.n.mu.Unlock()
	x := f.addVia(t, ra.ID, chainMidCand)
	y := f.addVia(t, rb.ID, chainLastCand)
	eventually(t, "both setups are in flight at once", func() bool {
		f.n.mu.Lock()
		defer f.n.mu.Unlock()
		return f.n.viaInFlight == 2
	})
	close(release)
	eventually(t, "both register", func() bool { return f.connected(x.ID)() && f.connected(y.ID)() })
}

// A runner already registered through b's runner at c's address is c's: its record adopts it
// without dialing (a dial would displace it and end its tasks). The same address relayed
// through a's runner directly is another runner, which c neither adopts nor counts as its own.
func TestTheLastRecordOfAChainAdoptsOnlyARunnerRelayedThroughItsOwnRelay(t *testing.T) {
	f := newChainFixture(t)
	close(f.gate)
	f.n.m.Start(f.ctx)
	a := f.add(t, viaRelayCand)
	b := f.addVia(t, a.ID, chainMidCand)
	eventually(t, "a and b connect", func() bool { return f.connected(a.ID)() && f.connected(b.ID)() })
	aEntry, _ := f.n.reg.GetLiveByIdentity(runnerIDOf("relay-1"))
	bEntry, _ := f.n.reg.GetLiveByIdentity(runnerIDOf("guest-1"))
	dialedAt := pcid(t, "ws:192.0.2.6:7541-9")
	// Not c's: the same internal address, reached through a's runner and not through b's.
	foreign := objproto.NewConnectionID(aEntry.ID.Transport, aEntry.ID.Addr, 88)
	if _, err := f.n.reg.Add(&RunnerEntry{ID: foreign, Identity: runnerIDOf("behind-a"), Key: f.guestKey,
		Conn: &fakeConn{id: foreign}, Via: aEntry, ViaDialAddr: dialedAt, ActiveTasks: map[string]struct{}{}}); err != nil {
		t.Fatal(err)
	}
	// c's: relayed through b's runner, with a task on it.
	slot := objproto.NewConnectionID(bEntry.ID.Transport, bEntry.ID.Addr, 77)
	if _, err := f.n.reg.Add(&RunnerEntry{ID: slot, Identity: runnerIDOf("guest-2"), Key: f.guestKey,
		Conn: &fakeConn{id: slot}, Via: bEntry, ViaDialAddr: dialedAt,
		ActiveTasks: map[string]struct{}{"00112233445566778899aabbccddeeff": {}}}); err != nil {
		t.Fatal(err)
	}
	before := len(f.viaCalls())
	c := f.addVia(t, b.ID, chainLastCand)
	eventually(t, "c adopts", f.connected(c.ID))
	if n := len(f.viaCalls()) - before; n != 0 {
		t.Fatalf("%d relayed dials; adopting must not dial", n)
	}
	if row := dialRow(f.n.m, c.ID); row.Runner != runnerIDOf("guest-2") {
		t.Fatalf("c holds runner %q, want guest-2 (the one behind b's runner)", row.Runner.Id)
	}
	if e, ok := f.n.reg.Get(slot); !ok || len(e.ActiveTasks) != 1 {
		t.Fatal("the adopted connection or its task was disturbed")
	}
	fe, _ := f.n.reg.Get(foreign)
	if got := f.n.m.RecordsPointingAt(fe); len(got) != 0 {
		t.Fatalf("RecordsPointingAt(the runner behind a) = %v, want none", got)
	}
	ce, _ := f.n.reg.Get(slot)
	if got := f.n.m.RecordsPointingAt(ce); len(got) != 1 || got[0] != c.ID {
		t.Fatalf("RecordsPointingAt(c's runner) = %v, want only %d", got, c.ID)
	}
}
