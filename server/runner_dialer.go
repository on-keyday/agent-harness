package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

// dialManager keeps every dial record's runner connected: one loop per record,
// dialing its candidates in order, waiting while the connection lives, and
// backing off between attempts
// (docs/superpowers/specs/2026-11-04-persistent-reverse-dial-and-runner-kick-design.md §1.2).
//
// A runner has one connection whoever dialed it. Two loops aimed at one runner
// would take it from each other forever, killing its tasks on every switch, so
// the manager tracks which record owns which connection and settles the
// conflict instead (D20): a record finding the runner already connected at its
// own address adopts the connection, or yields to the record that owns it; a
// record whose connection another record's displaced yields too.
type dialManager struct {
	cfg dialManagerConfig

	mu      sync.Mutex
	ctx     context.Context // set by Start
	loops   map[uint32]*dialLoop
	owner   map[objproto.ConnectionID]uint32 // live connection → the record holding it
	started bool

	// relayMu holds one lock per relay runner: a relayed dial holds the lock of every runner
	// its setup asks for a slot (dialViaRelay), so setups that share a runner go one at a time.
	relayMu map[protocol.RunnerID]*sync.Mutex
}

type dialManagerConfig struct {
	Store    *RunnerDialStore
	Keys     *RunnerKeyStore
	Registry *Registry
	// Dial makes one connection (Server.dialWithOrigin): ECDH + greeting, then
	// the ordinary connection path, which reports through origin.
	Dial func(ctx context.Context, cid objproto.ConnectionID, origin *DialOrigin) error
	// DialVia is Dial through a registered relay runner (Server.dialViaWithOrigin): the
	// path of a record that names another record's runner as its relay. nil = unsupported.
	DialVia func(ctx context.Context, target objproto.ConnectionID, via protocol.RunnerID, origin *DialOrigin) error
	// SetLink marks an ADOPTED connection's registry entry as this record's.
	SetLink func(cid objproto.ConnectionID, link protocol.RunnerLink, record uint32, target string)
	Logger  *slog.Logger

	// Defaults: cli.ResolveCandidate, a context-aware sleep, 500 ms, 30 s.
	Resolve        func(spec string) (objproto.ConnectionID, error)
	Sleep          func(ctx context.Context, d time.Duration) bool
	BackoffInitial time.Duration
	BackoffMax     time.Duration

	// OnStart, when set, runs as Start begins. Tests use it to check WHEN the
	// manager starts (after WAL replay), wherever Start is called from.
	OnStart func()
}

type dialLoop struct {
	rec  RunnerDialRecord
	stop chan struct{}

	// guarded by dialManager.mu
	state       protocol.RunnerDialState
	conn        objproto.ConnectionID
	hasConn     bool
	gone        chan struct{} // closed when the live connection ends
	runner      protocol.RunnerID
	answered    int // index of the candidate that answered; -1 none
	nextAttempt time.Time
	lastErr     string
	dupOf       uint32
	exited      bool
	// addrs are the candidates as the last attempt resolved them. Kick
	// matches a record by address against these, so it never resolves a
	// name itself (a stalled lookup would hold the kicking client's requests).
	addrs []objproto.ConnectionID
}

func newDialManager(cfg dialManagerConfig) *dialManager {
	if cfg.Resolve == nil {
		cfg.Resolve = connauth.ResolveCandidate
	}
	if cfg.Sleep == nil {
		cfg.Sleep = func(ctx context.Context, d time.Duration) bool {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return false
			case <-t.C:
				return true
			}
		}
	}
	if cfg.BackoffInitial == 0 {
		cfg.BackoffInitial = 500 * time.Millisecond
	}
	if cfg.BackoffMax == 0 {
		cfg.BackoffMax = 30 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &dialManager{cfg: cfg, loops: map[uint32]*dialLoop{}, owner: map[objproto.ConnectionID]uint32{},
		relayMu: map[protocol.RunnerID]*sync.Mutex{}}
}

// relayWaitPrefix starts the state text of a record waiting for its relay record's runner.
const relayWaitPrefix = "waiting for relay record "

// relayRunnerOf is the runner connected through record id, when there is one.
func (m *dialManager) relayRunnerOf(id uint32) (protocol.RunnerID, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.loops[id]
	if !ok || l.state != protocol.RunnerDialState_Connected || !l.hasConn {
		return protocol.RunnerID{}, false
	}
	return l.runner, true
}

// viaChain lists the runners e is relayed through, nearest first: e.Via, that runner's own
// Via, and so on; none for a runner that is not relayed. Each is the entry as it was when the
// runner below it registered. Via and Identity are written before an entry is added to the
// registry and never after, which is what lets this read them off a live entry.
func viaChain(e *RunnerEntry) []*RunnerEntry {
	var out []*RunnerEntry
	seen := map[*RunnerEntry]bool{e: true}
	for cur := e.Via; cur != nil && !seen[cur]; cur = cur.Via {
		seen[cur] = true
		out = append(out, cur)
	}
	return out
}

// relayHops is every runner a relayed dial through via asks for a slot: via itself and, when
// via is itself relayed, each runner above it (HandleWithViaOrigin walks the same entries),
// in the order of their ids and without repeats. That order is the order their locks are
// taken in, the same for every dial, so two dials whose chains share runners cannot each
// hold a lock the other waits for.
func (m *dialManager) relayHops(via protocol.RunnerID) []protocol.RunnerID {
	hops := []protocol.RunnerID{via}
	if e, ok := m.cfg.Registry.GetLiveByIdentity(via); ok {
		for _, up := range viaChain(e) {
			hops = append(hops, up.Identity)
		}
	}
	sort.Slice(hops, func(i, j int) bool { return bytes.Compare(hops[i].Id[:], hops[j].Id[:]) < 0 })
	return slices.Compact(hops)
}

// dialViaRelay is one relayed dial, made holding the lock of every runner its chain had when
// the dial began (a relay that re-registers while this waits for its turn is not locked
// again; the dial then goes through the new one). When this was written the server kept one EstablishRelay
// waiter per relay connection and a second request replaced the first; the waiter is now per
// (connection, slot), so what the locks still keep apart is two setups that drew the same
// 16-bit slot. A one-shot `server dial-runner --via` does not take them.
func (m *dialManager) dialViaRelay(ctx context.Context, l *dialLoop, via protocol.RunnerID, target objproto.ConnectionID, origin *DialOrigin) error {
	if m.cfg.DialVia == nil {
		return errors.New("this server cannot dial through a relay")
	}
	hops := m.relayHops(via)
	locks := make([]*sync.Mutex, len(hops))
	m.mu.Lock()
	for i, hop := range hops {
		mu, ok := m.relayMu[hop]
		if !ok {
			mu = &sync.Mutex{}
			m.relayMu[hop] = mu
		}
		locks[i] = mu
	}
	m.mu.Unlock()
	for _, mu := range locks {
		mu.Lock()
	}
	defer func() {
		for _, mu := range locks {
			mu.Unlock()
		}
	}()
	// The turn may have come after the record was removed (`runner dial rm`, kick): that
	// stops the re-dialing, so it must not dial now.
	if !m.current(l) {
		return errors.New("the record was removed while it waited for its turn")
	}
	return m.cfg.DialVia(ctx, target, via, origin)
}

// entryAddrMatches: is entry e at the address candidate cand names? A direct record's
// candidate is where the runner's connection came from (e.ID); a relayed entry's e.ID is
// the RELAY's own address plus a slot, so a direct record must not take it for the runner
// at that address (the relay's own record would adopt, or yield to, its guest's connection
// whenever the two share a key). A relayed record's candidate is the address the runner
// was dialed at through the relay (e.ViaDialAddr), and only a runner relayed by the relay
// runner this record last used is its own: the same internal address behind another relay
// is another runner. relay is that runner's identity, zero while the record has never seen
// its relay connect.
func entryAddrMatches(rec RunnerDialRecord, e RunnerEntry, cand objproto.ConnectionID, relay protocol.RunnerID) bool {
	if rec.ViaRecord != 0 {
		return e.Via != nil && !relay.IsZero() && e.Via.Identity == relay && sameAddr(e.ViaDialAddr, cand)
	}
	return e.Via == nil && sameAddr(e.ID, cand)
}

// lastRelayRunnerLocked is the runner last connected through record id (kept across a
// drop), or zero. m.mu held.
func (m *dialManager) lastRelayRunnerLocked(id uint32) protocol.RunnerID {
	if l, ok := m.loops[id]; ok && id != 0 {
		return l.runner
	}
	return protocol.RunnerID{}
}

// Start begins dialing every stored record. The server calls it once WAL
// replay is done: a runner registered before the held tasks are known would be
// told none of its children survive.
func (m *dialManager) Start(ctx context.Context) {
	if m.cfg.OnStart != nil {
		m.cfg.OnStart()
	}
	m.mu.Lock()
	m.ctx, m.started = ctx, true
	m.mu.Unlock()
	for _, rec := range m.cfg.Store.List() {
		m.Add(rec)
	}
}

// Add starts rec's loop (a no-op before Start, which starts every stored record,
// and for a record that already has one).
func (m *dialManager) Add(rec RunnerDialRecord) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.started {
		return
	}
	if _, ok := m.loops[rec.ID]; ok {
		return
	}
	l := &dialLoop{rec: rec, stop: make(chan struct{}), state: protocol.RunnerDialState_Dialing, answered: -1}
	m.loops[rec.ID] = l
	go m.run(m.ctx, l)
}

// Stop ends one record's loop and forgets it. Its live connection stays (D17),
// and stops naming the record: its link becomes dialed_out, which is what it
// is now — a connection the server made that no record holds.
func (m *dialManager) Stop(id uint32) {
	m.mu.Lock()
	l, ok := m.loops[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	close(l.stop)
	delete(m.loops, id)
	var held []objproto.ConnectionID
	for cid, owner := range m.owner {
		if owner == id {
			delete(m.owner, cid)
			held = append(held, cid)
		}
	}
	m.mu.Unlock()
	if m.cfg.SetLink != nil {
		for _, cid := range held {
			m.cfg.SetLink(cid, protocol.RunnerLink_DialedOut, 0, "")
		}
	}
}

// current reports whether l is still the live loop for its record.
func (m *dialManager) current(l *dialLoop) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loops[l.rec.ID] == l
}

func (m *dialManager) running(id uint32) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.loops[id]
	return ok && !l.exited
}

// onConnRemoved: a registry entry went away. If a record held that
// connection, its loop wakes.
func (m *dialManager) onConnRemoved(cid objproto.ConnectionID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.connGoneLocked(cid)
}

func (m *dialManager) connGoneLocked(cid objproto.ConnectionID) {
	id, ok := m.owner[cid]
	if !ok {
		return
	}
	delete(m.owner, cid)
	if l, ok := m.loops[id]; ok && l.hasConn && l.conn == cid {
		l.hasConn = false
		if l.gone != nil {
			close(l.gone)
			l.gone = nil
		}
	}
}

// sameAddr compares what identifies where a connection goes; the ID part is
// drawn at random per dial.
func sameAddr(a, b objproto.ConnectionID) bool {
	return a.Transport == b.Transport && a.Addr == b.Addr
}

// RecordsPointingAt names every record that would bring e back (spec §2 step
// 3): it holds e's connection, its last registration was e's identity, or one
// of its candidates resolves to e's address.
func (m *dialManager) RecordsPointingAt(e RunnerEntry) []uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var zero protocol.RunnerID
	var out []uint32
	for id, l := range m.loops {
		hit := l.hasConn && l.conn == e.ID || l.runner != zero && l.runner == e.Identity
		for _, a := range l.addrs {
			if hit {
				break
			}
			// An address is shared by every runner behind one NAT or proxy;
			// only the record's own key makes it this runner's (spec D11).
			hit = entryAddrMatches(l.rec, e, a, m.lastRelayRunnerLocked(l.rec.ViaRecord)) && l.rec.Key.Equal(e.Key)
		}
		if hit {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// States is the `runner dial ls` listing, in the store's order.
func (m *dialManager) States() []protocol.RunnerDialRow {
	m.mu.Lock()
	defer m.mu.Unlock()
	recs := make([]RunnerDialRecord, 0, len(m.loops))
	for _, l := range m.loops {
		recs = append(recs, l.rec)
	}
	sortDialRecords(recs)
	rows := make([]protocol.RunnerDialRow, 0, len(recs))
	for _, rec := range recs {
		l := m.loops[rec.ID]
		var r protocol.RunnerDialRow
		r.Id = rec.ID
		r.SetLabel([]byte(rec.Label))
		copy(r.Key[:], rec.Key)
		cs := make([]protocol.RunnerDialCandidate, len(rec.Candidates))
		for i, c := range rec.Candidates {
			cs[i].SetText([]byte(c))
		}
		r.SetCandidates(cs)
		r.DialState = l.state
		r.Runner = l.runner
		r.Answered = 0xff
		if l.state == protocol.RunnerDialState_Connected && l.answered >= 0 {
			r.Answered = uint8(l.answered)
		}
		if l.state == protocol.RunnerDialState_Waiting {
			r.NextAttemptUnixMs = uint64(l.nextAttempt.UnixMilli())
		}
		r.SetLastError([]byte(l.lastErr))
		r.AddedAtUnixMs = uint64(rec.AddedAt.UnixMilli())
		r.SetAddedBy([]byte(rec.AddedBy))
		r.DuplicateOf = l.dupOf
		r.ViaRecord = rec.ViaRecord
		rows = append(rows, r)
	}
	return rows
}

func (m *dialManager) set(l *dialLoop, f func()) {
	m.mu.Lock()
	f()
	m.mu.Unlock()
}

// alive reports whether l should keep going: not stopped, server not down,
// and not yielded to another record.
func (m *dialManager) alive(ctx context.Context, l *dialLoop) bool {
	select {
	case <-l.stop:
		return false
	case <-ctx.Done():
		return false
	default:
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return l.state != protocol.RunnerDialState_Duplicate
}

func (m *dialManager) run(ctx context.Context, l *dialLoop) {
	defer m.set(l, func() { l.exited = true })
	sleepCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-l.stop:
			cancel()
		case <-sleepCtx.Done():
		}
	}()

	backoff := m.cfg.BackoffInitial
	for m.alive(ctx, l) {
		connected, errText := m.attempt(ctx, sleepCtx, l)
		if connected {
			m.waitGone(sleepCtx, l)
			backoff = m.cfg.BackoffInitial
			errText = "connection ended"
		}
		if strings.HasPrefix(errText, relayWaitPrefix) {
			// Not a failure of this record: it is waiting for another to connect, so
			// it looks again soon rather than at the end of a doubled backoff.
			backoff = m.cfg.BackoffInitial
		}
		if !m.alive(ctx, l) {
			return
		}
		m.set(l, func() {
			l.state = protocol.RunnerDialState_Waiting
			l.nextAttempt = time.Now().Add(backoff)
			l.lastErr = errText
		})
		if !m.cfg.Sleep(sleepCtx, backoff) {
			return
		}
		backoff = min(backoff*2, m.cfg.BackoffMax)
	}
}

func (m *dialManager) waitGone(ctx context.Context, l *dialLoop) {
	m.mu.Lock()
	gone := l.gone
	m.mu.Unlock()
	if gone == nil {
		return
	}
	select {
	case <-gone:
	case <-ctx.Done():
	}
}

type resolvedCandidate struct {
	index int
	cid   objproto.ConnectionID
}

// attempt is one pass: adopt the runner if it is already here, else walk the
// candidates until one completes ECDH and see whether it registers.
// connected=true leaves l holding a live connection; otherwise errText says why.
//
// rootCtx is the SERVER's context and is what a dialed connection lives under;
// ctx is this loop's, ended by Stop. A connection must not die with the loop:
// `runner dial rm` stops re-dialing and leaves the runner connected (D17), and
// runner kick stops the loop before its leave has reached the runner.
func (m *dialManager) attempt(rootCtx, ctx context.Context, l *dialLoop) (connected bool, errText string) {
	rec := l.rec
	if _, ok := m.cfg.Keys.Lookup(rec.Key); !ok {
		return false, "key not enrolled"
	}
	var resolved []resolvedCandidate
	lastErr := ""
	for i, c := range rec.Candidates {
		cid, err := m.cfg.Resolve(c)
		if err != nil {
			lastErr = err.Error()
			continue
		}
		resolved = append(resolved, resolvedCandidate{i, cid})
	}
	addrs := make([]objproto.ConnectionID, len(resolved))
	for i, rc := range resolved {
		addrs[i] = rc.cid
	}
	m.set(l, func() { l.addrs = addrs })
	if len(resolved) == 0 {
		return false, lastErr
	}

	if adopted, yielded := m.adoptOrYield(l, resolved); yielded {
		return false, ""
	} else if adopted {
		return true, ""
	}

	var relay protocol.RunnerID
	if rec.ViaRecord != 0 {
		var ok bool
		if relay, ok = m.relayRunnerOf(rec.ViaRecord); !ok {
			return false, relayWaitPrefix + FormatDialRecordID(rec.ViaRecord)
		}
	}

	m.set(l, func() { l.state = protocol.RunnerDialState_Dialing })
	for _, rc := range resolved {
		att := newDialAttempt()
		origin := &DialOrigin{
			Link: protocol.RunnerLink_DialRecord, RecordID: rec.ID, ExpectKey: rec.Key,
			Candidate: rec.Candidates[rc.index],
			OnRegistered: func(id protocol.RunnerID) {
				if !m.current(l) {
					// The record was removed while this connection was
					// still registering: it must not claim the record.
					if e, ok := m.cfg.Registry.GetByIdentity(id); ok && m.cfg.SetLink != nil {
						m.cfg.SetLink(e.ID, protocol.RunnerLink_DialedOut, 0, "")
					}
				}
				att.registered(id)
			},
			OnRefused: att.refused,
			OnClosed: func() {
				att.closed()
				m.onConnRemoved(rc.cid)
			},
		}
		var dialErr error
		if rec.ViaRecord != 0 {
			dialErr = m.dialViaRelay(rootCtx, l, relay, rc.cid, origin)
		} else {
			dialErr = m.cfg.Dial(rootCtx, rc.cid, origin)
		}
		if dialErr != nil {
			lastErr = dialErr.Error()
			continue
		}
		// ECDH done: the walk ends here, whatever registration says.
		select {
		case id := <-att.regCh:
			cid := rc.cid
			if e, ok := m.cfg.Registry.GetByIdentity(id); ok {
				cid = e.ID // the registry's own id for the connection
			}
			m.connected(l, cid, rc.index, id)
			m.mu.Lock()
			// It may have ended between registering and here.
			if _, still := m.cfg.Registry.Get(cid); !still {
				m.connGoneLocked(cid)
			}
			m.mu.Unlock()
			m.cfg.Logger.Info("dial record connected", "record", FormatDialRecordID(rec.ID),
				"candidate", rec.Candidates[rc.index], "runner", id.Hex())
			return true, ""
		case reason := <-att.refCh:
			return false, reason
		case <-att.closeCh:
			return false, "closed before registering"
		case <-ctx.Done():
			return false, ""
		}
	}
	return false, lastErr
}

// adoptOrYield: is the runner already connected at one of this record's
// addresses on its key? Free → adopt it (D20); owned by another record → yield
// to that record, without dialing a runner it holds.
func (m *dialManager) adoptOrYield(l *dialLoop, resolved []resolvedCandidate) (adopted, yielded bool) {
	m.mu.Lock()
	relay := m.lastRelayRunnerLocked(l.rec.ViaRecord)
	m.mu.Unlock()
	for _, e := range m.cfg.Registry.List() {
		if !e.Key.Equal(l.rec.Key) {
			continue
		}
		for _, rc := range resolved {
			if !entryAddrMatches(l.rec, e, rc.cid, relay) {
				continue
			}
			m.mu.Lock()
			if other, owned := m.owner[e.ID]; owned && other != l.rec.ID {
				l.state = protocol.RunnerDialState_Duplicate
				l.dupOf = other
				m.mu.Unlock()
				m.cfg.Logger.Warn("dial record yields: another record holds this runner",
					"record", FormatDialRecordID(l.rec.ID), "holder", FormatDialRecordID(other))
				return false, true
			}
			m.mu.Unlock()
			// e.ID, not rc.cid: the candidate was just re-resolved with a fresh
			// random id, and only transport and address matched.
			m.connected(l, e.ID, rc.index, e.Identity)
			if m.cfg.SetLink != nil {
				m.cfg.SetLink(e.ID, protocol.RunnerLink_DialRecord, l.rec.ID, l.rec.Candidates[rc.index])
			}
			m.mu.Lock()
			// It may have gone between List and here.
			if _, still := m.cfg.Registry.Get(e.ID); !still {
				m.connGoneLocked(e.ID)
			}
			m.mu.Unlock()
			m.cfg.Logger.Info("dial record adopted a connected runner", "record", FormatDialRecordID(l.rec.ID),
				"runner", e.Identity.Hex())
			return true, false
		}
	}
	return false, false
}

// connected records that l holds rc's connection to runner id, and makes every
// OTHER record that last held this runner yield: its connection was displaced
// by this one, and dialing back would take the runner again (D20).
func (m *dialManager) connected(l *dialLoop, cid objproto.ConnectionID, index int, id protocol.RunnerID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l.state = protocol.RunnerDialState_Connected
	l.conn, l.hasConn, l.gone = cid, true, make(chan struct{})
	l.runner, l.answered, l.lastErr = id, index, ""
	if m.loops[l.rec.ID] != l {
		return // removed meanwhile: it owns nothing
	}
	m.owner[cid] = l.rec.ID
	for oid, o := range m.loops {
		if oid == l.rec.ID || o.runner != id || o.state == protocol.RunnerDialState_Duplicate {
			continue
		}
		o.state, o.dupOf = protocol.RunnerDialState_Duplicate, l.rec.ID
		m.cfg.Logger.Warn("dial record yields: its runner was taken by another record",
			"record", FormatDialRecordID(oid), "holder", FormatDialRecordID(l.rec.ID))
	}
}

// dialAttempt turns the origin callbacks into channels; each fires once.
type dialAttempt struct {
	regCh   chan protocol.RunnerID
	refCh   chan string
	closeCh chan struct{}
	once    sync.Once
}

func newDialAttempt() *dialAttempt {
	return &dialAttempt{regCh: make(chan protocol.RunnerID, 1), refCh: make(chan string, 1), closeCh: make(chan struct{})}
}

func (a *dialAttempt) registered(id protocol.RunnerID) {
	select {
	case a.regCh <- id:
	default:
	}
}

func (a *dialAttempt) refused(reason string) {
	select {
	case a.refCh <- reason:
	default:
	}
}

func (a *dialAttempt) closed() { a.once.Do(func() { close(a.closeCh) }) }

// FormatDialRecordID is how a record id is shown: 8 lower hex.
func FormatDialRecordID(id uint32) string {
	const hexdig = "0123456789abcdef"
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = hexdig[id&0xf]
		id >>= 4
	}
	return string(b)
}

// newWSTargets is the table a server's WebSocket leg resolves named addresses
// through, or nil when the server has no WebSocket leg.
func newWSTargets(cfg Config) *transport.WebSocketTargets {
	if cfg.Addr == "" {
		return nil
	}
	return transport.NewWebSocketTargets()
}

// resolveDialCandidate is a dial record's Resolve: a URL candidate is
// registered in targets and dialed at its named address; any other goes
// through cli.ResolveCandidate.
func resolveDialCandidate(targets *transport.WebSocketTargets) func(string) (objproto.ConnectionID, error) {
	return func(spec string) (objproto.ConnectionID, error) {
		if !connauth.IsURLCandidate(spec) {
			return connauth.ResolveCandidate(spec)
		}
		if targets == nil {
			return objproto.ConnectionID{}, fmt.Errorf("candidate %q: no WebSocket leg for a URL candidate", spec)
		}
		t, err := transport.ParseWebSocketTarget(spec)
		if err != nil {
			return objproto.ConnectionID{}, fmt.Errorf("candidate %q: %w", spec, err)
		}
		return objproto.NewRandomConnectionID(t.Transport(), targets.Register(t))
	}
}
