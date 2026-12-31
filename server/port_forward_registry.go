package server

import (
	"sort"
	"sync"
	"sync/atomic"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// portForward is one active port-forward registration (either -L or -R). The
// server creates the control stream; for -R it also pushes tagged
// PortForwardEvent records onto it (conn_notify per accepted connection,
// closed on teardown) and allocates a per-connection client data stream
// against clientCxn each time the runner reports a new accepted connection.
type portForward struct {
	forwardID uint64
	direction protocol.PortForwardDirection
	taskIDHex string
	runnerID  protocol.RunnerID // = TaskEntry.AssignedTo (an identity); re-finds the runner at teardown
	// runnerCID is the runner CONNECTION that holds this forward's runner-side
	// state -- the one that answered setup, or received the udp -L instruction.
	// Empty when the runner holds none (tcp -L, once prepareForwardPlace has its
	// answer). A runner's session state dies with its connection, so this, not
	// runnerID, is what decides that a forward has lost its far end. Read and
	// written through holder and setHolder: the row is published before a tcp
	// -L's is cleared.
	runnerCID atomic.Pointer[string]
	control   trsf.BidirectionalStream
	clientCxn ConnHandle
	clientCID objproto.ConnectionID
	clientGen uint64 // the connection generation that registered it
	run       uint32 // the task's run it was registered on (its reap is that run's end)
	caller    protocol.Caller
	// owner is what the registering client's own withdrawal (closing its
	// control stream, watchRemoteForwardControl) ends the forward with; set
	// from the registration's permit once the id is assigned, before the
	// watcher starts.
	owner      gate.ForwardOwner
	bindAddr   string
	bindPort   uint16
	targetHost string
	targetPort uint16
	// host: the runner's end is on its host (RegisterPortForwardRequest.host),
	// not where the task's agent runs.
	host bool
	// clientEndpoint records whether the client side of this forward is a real
	// socket or lives inside the client process. It changes nothing about the
	// byte path — it exists so the listing does not report a bind address that
	// was never bound.
	clientEndpoint protocol.ClientEndpointKind

	// What this forward carries and how it is carried. Both are stated by the
	// caller at registration and never changed after, so they need no lock.
	// protocol changes what the counters below MEAN — a udp row's conns_* count
	// flows — and route says whether this process is reading the bytes.
	protocolKind protocol.ForwardProtocol
	route        protocol.DataPlaneRoute
	// plane is the data plane that carries a forwarded or direct forward, nil
	// until its setup answered and on splice for good. Set after the row is
	// published, so a pointer swapped whole.
	plane atomic.Pointer[forwardPlane]
	// directPath is what the client said of the path a direct forward took
	// (direct_outcome), nil until it did.
	directPath atomic.Pointer[protocol.DirectOutcome]
	// link is the ip link's configuration, set exactly when protocolKind is
	// ip. Stated at registration and never changed, like the two above.
	link *protocol.IpLinkConfig

	// Datagram accounting, udp only. Kept apart from the byte counters because
	// they answer a different question: the bytes say how much crossed, these
	// say what did NOT and why. Each cause asks something different of the
	// operator, and all three are distinct from loss on the path.
	maxDatagramSize   atomic.Uint32
	droppedOversize   atomic.Uint64
	droppedCongestion atomic.Uint64
	droppedQueue      atomic.Uint64

	// Always-on traffic accounting. Atomics rather than the registry mutex:
	// these are written from the relay goroutines of every connection under
	// this forward, and a relay must never wait on a lock a listing holds.
	bytesToTarget   atomic.Uint64
	bytesFromTarget atomic.Uint64
	connsTotal      atomic.Uint64
	connsOpen       atomic.Int64
	lastActivityMs  atomic.Int64
	nextConnSeq     atomic.Uint64

	// Per-connection halves, for the conn_close record a tap receives. Its own
	// mutex, not the registry's: it is touched on every relayed chunk, and
	// taking the registry lock there would put every listing behind the
	// traffic.
	connMu sync.Mutex
	conns  map[uint64]connBytes

	// Taps reading this forward right now, and the count the listing reports so
	// a forward cannot be watched invisibly.
	tapMu sync.Mutex
	taps  []*forwardTap

	// Datagram sequence numbers per (flow, direction), datagram forwards only.
	// Counted whether or not a tap is attached, so a tap opened late starts at
	// the flow's real count -- the rule stream_offset follows for tcp. Pruned
	// by the stats sweeper once a flow goes idle: the server sees datagrams,
	// never a flow ending.
	dgSeqMu sync.Mutex
	dgSeq   map[dgSeqKey]*dgSeqEntry

	// What the stats sweep last published, so an unchanged forward costs a
	// comparison and no event.
	statsMu       sync.Mutex
	lastPublished publishedCounters
}

// forwardPlane is what the server set up for one forward's own connection.
type forwardPlane struct {
	slot uint16
	// noProxy: as issuedGrant.noProxy.
	noProxy bool
}

// readHere reports whether this process carries, and so reads and counts, the
// forward's bytes.
func (pf *portForward) readHere() bool { return pf.route == protocol.DataPlaneRoute_Splice }

// holder is the runner connection holding this forward's runner-side state, ""
// for none.
func (pf *portForward) holder() string {
	if p := pf.runnerCID.Load(); p != nil {
		return *p
	}
	return ""
}

func (pf *portForward) setHolder(cid string) { pf.runnerCID.Store(&cid) }

// portForwardRegistry maps server-assigned forwardId → registration. Safe for
// concurrent use. Lives on TaskHandler. It also tracks pending setup-result
// channels so a registration can block until the runner reports whether its
// setup (an -R bind, a link's tun) worked.
type portForwardRegistry struct {
	mu      sync.Mutex
	next    uint64
	m       map[uint64]*portForward
	pending map[uint64]chan setupResult
	// afterGet runs after every get, outside the lock. Tests only (nil in
	// production): it lets a test register a forward between a check's
	// lookup and the effect's, the race a permit closes (B1).
	afterGet func(id uint64, found bool)
}

// setupResult is the runner's answer to a forward's setup: whether it worked
// and, when it did not, the runner's own error text.
type setupResult struct {
	ok     bool
	detail string
}

func newPortForwardRegistry() *portForwardRegistry {
	return &portForwardRegistry{m: map[uint64]*portForward{}, pending: map[uint64]chan setupResult{}}
}

// addPending registers a buffered channel the registration waits on for the
// runner's setup result. Caller must removePending when done.
func (r *portForwardRegistry) addPending(id uint64) chan setupResult {
	ch := make(chan setupResult, 1)
	r.mu.Lock()
	r.pending[id] = ch
	r.mu.Unlock()
	return ch
}

func (r *portForwardRegistry) removePending(id uint64) {
	r.mu.Lock()
	delete(r.pending, id)
	r.mu.Unlock()
}

// signalSetup delivers a runner setup result to the waiting registration, if
// any. Non-blocking: a missing or already-signalled entry is a no-op.
func (r *portForwardRegistry) signalSetup(id uint64, ok bool, detail string) {
	r.mu.Lock()
	ch := r.pending[id]
	r.mu.Unlock()
	if ch != nil {
		select {
		case ch <- setupResult{ok: ok, detail: detail}:
		default:
		}
	}
}

// pforwards returns the handler's port-forward registry, creating it exactly
// once. Safe for concurrent callers: sync.Once serializes the init and
// establishes the happens-before so the subsequent field read is race-free.
func (h *TaskHandler) pforwards() *portForwardRegistry {
	h.portForwardsOnce.Do(func() {
		h.portForwards = newPortForwardRegistry()
	})
	return h.portForwards
}

// add assigns the next forwardId, stores pf under it, and returns the id.
func (r *portForwardRegistry) add(pf *portForward) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	pf.forwardID = r.next
	r.m[r.next] = pf
	return r.next
}

// remoteForwardInfo is a debug-dump snapshot of one registration.
type remoteForwardInfo struct {
	forwardID uint64
	direction protocol.PortForwardDirection
	taskIDHex string
	runnerID  protocol.RunnerID
	clientCID objproto.ConnectionID
}

// snapshot returns a copy of the active registrations for debug dumps.
func (r *portForwardRegistry) snapshot() []remoteForwardInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]remoteForwardInfo, 0, len(r.m))
	for _, pf := range r.m {
		var cid objproto.ConnectionID
		if pf.clientCxn != nil {
			cid = pf.clientCxn.ConnectionID()
		}
		out = append(out, remoteForwardInfo{forwardID: pf.forwardID, direction: pf.direction, taskIDHex: pf.taskIDHex, runnerID: pf.runnerID, clientCID: cid})
	}
	return out
}

// list returns the registrations ordered by forwardID (== creation order).
func (r *portForwardRegistry) list() []*portForward {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*portForward, 0, len(r.m))
	for _, pf := range r.m {
		out = append(out, pf)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].forwardID < out[j].forwardID })
	return out
}

func (r *portForwardRegistry) get(id uint64) (*portForward, bool) {
	r.mu.Lock()
	pf, ok := r.m[id]
	hook := r.afterGet
	r.mu.Unlock()
	if hook != nil {
		hook(id, ok)
	}
	return pf, ok
}

// remove drops the registration by covers, checked under the lock against
// the entry it removes: a forward by does not cover stays, and reads as
// absent to the caller.
func (r *portForwardRegistry) remove(by gate.ForwardEnd, id uint64) (*portForward, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pf, ok := r.m[id]
	if !ok || by == nil || !by.CoversForward(forwardFacts(pf)) {
		return nil, false
	}
	delete(r.m, id)
	return pf, true
}
