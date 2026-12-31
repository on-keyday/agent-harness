package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// The server's part in the direct route: it introduces a client and a runner
// that then find a path by themselves
// (docs/superpowers/specs/2026-12-31-direct-route-nat-traversal-design.md).

const (
	// directAttemptTTL is how long after prepare_direct the request, and the
	// outcome, may come. A forward's request waits for the place question of
	// its runner end in between.
	directAttemptTTL = time.Minute
	// directAttemptsPerConn bounds what one connection makes this process
	// remember.
	directAttemptsPerConn = 64
	// observerTokenTTL is how long an observer answers: both ends ask within
	// the first second.
	observerTokenTTL = 10 * time.Second
	// checkPathsWait bounds a runner_reach's wait for the runner, which answers
	// as soon as it has gathered its addresses.
	checkPathsWait = 5 * time.Second
	// maxDirectOutcomes bounds the outcomes kept; the oldest goes first.
	maxDirectOutcomes = 1024
)

// directAttempt is one prepare_direct, good for one request.
type directAttempt struct {
	client objproto.ConnectionID
	gen    uint64 // of that connection, so a reconnect on its id is another
	runner RunnerEntry
	made   time.Time
	used   bool
}

type directOutcomeKey struct {
	host   netip.Addr // the client's, as this server sees it
	runner protocol.RunnerID
}

type directOutcomeRecord struct {
	protocol.DirectOutcome
	at time.Time
}

type directAttempts struct {
	mu       sync.Mutex
	attempts map[[16]byte]*directAttempt
	outcomes map[directOutcomeKey]directOutcomeRecord

	seq     uint32
	waiting map[uint32]checkPathsWaiter
}

type checkPathsWaiter struct {
	conn objproto.ConnectionID
	ch   chan protocol.CheckPathsResponse // buffered: 1
}

func randomToken() (t [16]byte) {
	if _, err := rand.Read(t[:]); err != nil {
		panic(fmt.Sprintf("direct: crypto/rand: %v", err)) // as mintGrant
	}
	return t
}

// begin records an attempt; false when the connection has too many already.
func (d *directAttempts) begin(client objproto.ConnectionID, gen uint64, runner RunnerEntry, now time.Time) ([16]byte, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	mine := 0
	for id, a := range d.attempts {
		switch {
		case now.Sub(a.made) > directAttemptTTL:
			delete(d.attempts, id)
		case a.client == client:
			mine++
		}
	}
	if mine >= directAttemptsPerConn {
		return [16]byte{}, false
	}
	if d.attempts == nil {
		d.attempts = map[[16]byte]*directAttempt{}
	}
	id := randomToken()
	d.attempts[id] = &directAttempt{client: client, gen: gen, runner: runner, made: now}
	return id, true
}

// find is the live attempt id of this connection. The caller holds mu.
func (d *directAttempts) findLocked(id [16]byte, client objproto.ConnectionID, gen uint64, now time.Time) *directAttempt {
	a := d.attempts[id]
	if a == nil || a.client != client || a.gen != gen || now.Sub(a.made) > directAttemptTTL {
		return nil
	}
	return a
}

// take uses the attempt up for one request to its runner.
func (d *directAttempts) take(id [16]byte, client objproto.ConnectionID, gen uint64, now time.Time) (RunnerEntry, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a := d.findLocked(id, client, gen, now)
	if a == nil || a.used {
		return RunnerEntry{}, false
	}
	a.used = true
	return a.runner, true
}

// end records how a used attempt went and forgets it.
func (d *directAttempts) end(id [16]byte, client objproto.ConnectionID, gen uint64, o protocol.DirectOutcome, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	a := d.findLocked(id, client, gen, now)
	if a == nil || !a.used {
		return false
	}
	delete(d.attempts, id)
	if d.outcomes == nil {
		d.outcomes = map[directOutcomeKey]directOutcomeRecord{}
	}
	d.outcomes[directOutcomeKey{client.Addr.Addr().Unmap(), a.runner.Identity}] = directOutcomeRecord{o, now}
	if len(d.outcomes) > maxDirectOutcomes {
		var oldest directOutcomeKey
		var at time.Time
		for k, r := range d.outcomes {
			if at.IsZero() || r.at.Before(at) {
				oldest, at = k, r.at
			}
		}
		delete(d.outcomes, oldest)
	}
	return true
}

// last is the outcome a listing shows of runner to a reader at host: the
// reader's own host's, or the newest of any other.
func (d *directAttempts) last(runner protocol.RunnerID, host netip.Addr) (r directOutcomeRecord, from netip.Addr, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r, ok := d.outcomes[directOutcomeKey{host, runner}]; ok {
		return r, host, true
	}
	for k, o := range d.outcomes {
		if k.runner == runner && (!ok || o.at.After(r.at)) {
			r, from, ok = o, k.host, true
		}
	}
	return r, from, ok
}

func (d *directAttempts) wait(conn objproto.ConnectionID) (uint32, <-chan protocol.CheckPathsResponse) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	if d.waiting == nil {
		d.waiting = map[uint32]checkPathsWaiter{}
	}
	w := checkPathsWaiter{conn, make(chan protocol.CheckPathsResponse, 1)}
	d.waiting[d.seq] = w
	return d.seq, w.ch
}

func (d *directAttempts) forget(id uint32) {
	d.mu.Lock()
	delete(d.waiting, id)
	d.mu.Unlock()
}

func (d *directAttempts) awaits(conn objproto.ConnectionID, id uint32) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.waiting[id]
	return ok && w.conn == conn
}

func (d *directAttempts) deliver(r protocol.CheckPathsResponse) {
	d.mu.Lock()
	w, ok := d.waiting[r.RequestId]
	delete(d.waiting, r.RequestId)
	d.mu.Unlock()
	if ok {
		w.ch <- r
	}
}

// runnerForPrepare is the runner a prepare_direct names, for a caller who may
// name a route to it: the runner of a task in reach, or, for a runner by id,
// one that runs a task in reach (any runner for the operator).
func (h *TaskHandler) runnerForPrepare(p gate.Principal, req *protocol.PrepareDirectRequest) (RunnerEntry, protocol.PrepareDirectStatus) {
	if req.RunnerId.IsZero() {
		permit, ok := p.RequireRoute(hex.EncodeToString(req.TaskId.Id[:]))
		if !ok {
			return RunnerEntry{}, protocol.PrepareDirectStatus_NotFound
		}
		task, ok := taskFor(h, permit)
		if !ok {
			return RunnerEntry{}, protocol.PrepareDirectStatus_NotFound
		}
		// The runner a reading request is sent to; a writing one goes to the
		// task's own, which is the same while it is connected and refuses
		// otherwise.
		r, a := readRunnerOf(h, permit, task)
		if a == ReadOffline || a == ReadAmbiguous {
			return RunnerEntry{}, protocol.PrepareDirectStatus_RunnerOffline
		}
		return r, protocol.PrepareDirectStatus_Ok
	}
	if r, ok := h.runnerOnRoute(p, req.RunnerId); ok {
		return r, protocol.PrepareDirectStatus_Ok
	}
	return RunnerEntry{}, protocol.PrepareDirectStatus_NotFound
}

// servePrepareDirect begins a direct attempt: it tells the runner to find out
// its addresses, and the client whom to ask for its own. Nothing about the
// refusals is a permission_denied: the request that follows names its own bit.
func (h *TaskHandler) servePrepareDirect(c *call) {
	req, conn := c.Req(), c.Conn()
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_PrepareDirect, RequestId: req.Header.RequestId}
	resp.SetPrepareDirect(h.prepareDirect(conn, c.Principal, req.PrepareDirect()))
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

func (h *TaskHandler) prepareDirect(conn ConnHandle, p gate.Principal, req *protocol.PrepareDirectRequest) protocol.PrepareDirectResponse {
	runner, st := h.runnerForPrepare(p, req)
	out := protocol.PrepareDirectResponse{Status: st}
	if st != protocol.PrepareDirectStatus_Ok {
		return out
	}
	out.SetRefuseSplice(runner.DataRoutes.RefuseSplice)
	if m, ok := runner.Conn.(interface{ RTT() time.Duration }); ok {
		out.RunnerRttUs = uint32(min(m.RTT().Microseconds(), 1<<32-1))
	}
	switch {
	case runner.Conn == nil:
		out.Status = protocol.PrepareDirectStatus_RunnerOffline
		return out
	case runner.DataRoutes.RefuseDirect:
		out.Status = protocol.PrepareDirectStatus_Setting
		return out
	case !runner.DirectSocket:
		out.Status = protocol.PrepareDirectStatus_Build
		return out
	}
	cid := conn.ConnectionID()
	attempt, ok := h.direct.begin(cid, h.connGenFor(conn), runner, time.Now())
	if !ok {
		slog.Warn("direct: too many attempts of one connection", "conn", cid.String())
		out.Status = protocol.PrepareDirectStatus_TooManyAttempts
		return out
	}
	forClient, forRunner := h.pathObservers(runner)
	rr := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_GatherCandidates}
	g := protocol.GatherCandidatesRequest{Attempt: attempt}
	g.SetObservers(forRunner)
	rr.SetGatherCandidates(g)
	if err := sendRunnerRequest(runner.Conn, &rr); err != nil {
		slog.Warn("direct: gather_candidates not sent", "runner", runner.Identity.Hex(), "err", err)
		out.Status = protocol.PrepareDirectStatus_RunnerOffline
		return out
	}
	out.Attempt = attempt
	out.SetObservers(forClient)
	return out
}

// pathObservers tells every observer to answer, and returns whom the client
// and the runner are to ask, each with tokens of its own. The runner of the
// attempt observes for the client alone: it stands inside its own NAT, and it is
// the one observer that surely sees the client from where the client is dialed.
func (h *TaskHandler) pathObservers(target RunnerEntry) (forClient, forRunner []protocol.PathObserver) {
	// ask adds an observer to one end's list and returns the token it asks with;
	// a full list is left as it is.
	ask := func(to *[]protocol.PathObserver, host string, port uint16) []protocol.PathTokenValue {
		if len(*to) == protocol.MaxPathObservers {
			return nil
		}
		o := protocol.PathObserver{Port: port, Token: randomToken()}
		o.SetHost([]byte(host))
		*to = append(*to, o)
		return []protocol.PathTokenValue{{Token: o.Token}}
	}
	if h.ObserverPort != 0 && h.Endpoint != nil {
		cfg := objproto.PathCheckConfig{Until: time.Now().Add(observerTokenTTL), Answer: true}
		for _, t := range append(ask(&forClient, "", h.ObserverPort), ask(&forRunner, "", h.ObserverPort)...) {
			h.Endpoint.ExpectPathChecks(t.Token, cfg)
		}
	}
	for _, r := range append([]RunnerEntry{target}, h.observingRunners(target.Identity)...) {
		host, port, err := protocol.ParseObserver(r.Observer)
		if err != nil {
			continue // the target may offer none; SetDirectSocket refused a bad one
		}
		tokens := ask(&forClient, host, port)
		if r.Identity != target.Identity {
			tokens = append(tokens, ask(&forRunner, host, port)...)
		}
		if len(tokens) == 0 {
			break
		}
		rr := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_ExpectPathChecks}
		e := protocol.ExpectPathChecksRequest{ForMs: uint32(observerTokenTTL / time.Millisecond)}
		e.SetTokens(tokens)
		rr.SetExpectPathChecks(e)
		if err := sendRunnerRequest(r.Conn, &rr); err != nil {
			slog.Warn("direct: observer not told", "runner", r.Identity.Hex(), "err", err)
		}
	}
	return forClient, forRunner
}

var errUnknownAttempt = errors.New("the attempt is not known here: it was used, is older than a minute, or is another connection's; try again")

// takeAttempt uses up the attempt an offer names, which must have been
// prepared on this connection for this runner.
func (h *TaskHandler) takeAttempt(conn ConnHandle, offer *protocol.DirectOffer, runner *RunnerEntry) error {
	r, ok := h.direct.take(offer.Attempt, conn.ConnectionID(), h.connGenFor(conn), time.Now())
	if !ok || r.ID != runner.ID {
		return errUnknownAttempt
	}
	return nil
}

// serveRunnerReach has the runner of an attempt check the way to the client
// and carries nothing. What prepare_direct asked of the caller is asked again:
// its capabilities may have been narrowed since.
func (h *TaskHandler) serveRunnerReach(c *call) {
	req, conn := c.Req(), c.Conn()
	reply := func(r protocol.RunnerReachResponse) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RunnerReach, RequestId: req.Header.RequestId}
		resp.SetRunnerReach(r)
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	offer := req.RunnerReach().Offer
	was, ok := h.direct.take(offer.Attempt, conn.ConnectionID(), h.connGenFor(conn), time.Now())
	if !ok {
		reply(protocol.RunnerReachResponse{Status: protocol.RunnerReachStatus_UnknownAttempt})
		return
	}
	runner, ok := h.runnerOnRoute(c.Principal, was.Identity)
	if !ok || runner.ID != was.ID || runner.Conn == nil {
		reply(protocol.RunnerReachResponse{Status: protocol.RunnerReachStatus_RunnerOffline})
		return
	}
	id, answer := h.direct.wait(runner.ID)
	rr := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_CheckPaths}
	rr.SetCheckPaths(protocol.CheckPathsRequest{RequestId: id, Offer: offer})
	if err := sendRunnerRequest(runner.Conn, &rr); err != nil {
		h.direct.forget(id)
		reply(protocol.RunnerReachResponse{Status: protocol.RunnerReachStatus_RunnerOffline})
		return
	}
	// Off the dispatch goroutine: a client asks for many runners at once.
	go func() {
		defer h.direct.forget(id)
		t := time.NewTimer(checkPathsWait)
		defer t.Stop()
		select {
		case a := <-answer:
			if d := a.Direct(); a.Status == protocol.AuthorizeDataPlaneStatus_OkDirect && d != nil {
				reply(protocol.RunnerReachResponse{Status: protocol.RunnerReachStatus_Ok, Direct: *d})
				return
			}
			r := protocol.RunnerReachResponse{Status: protocol.RunnerReachStatus_Failed}
			if a.Status == protocol.AuthorizeDataPlaneStatus_RouteRefused {
				r.Status = protocol.RunnerReachStatus_Refused
			}
			r.SetDetail([]byte(a.Status.Say()))
			reply(r)
		case <-t.C:
			reply(protocol.RunnerReachResponse{Status: protocol.RunnerReachStatus_RunnerOffline})
		}
	}()
}

// serveDirectOutcome records what a client says became of its own attempt.
func (h *TaskHandler) serveDirectOutcome(c *call) {
	req, conn := c.Req(), c.Conn()
	o := req.DirectOutcome()
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_DirectOutcome, RequestId: req.Header.RequestId}
	var known uint8
	cid := conn.ConnectionID()
	if h.direct.end(o.Attempt, cid, h.connGenFor(conn), o.Outcome, time.Now()) {
		known = 1
		if pf, ok := h.directForwardOf(conn, o.ForwardId); ok && o.Outcome.Result == protocol.DirectResult_Ok {
			path := o.Outcome
			pf.directPath.Store(&path)
		}
	}
	resp.SetDirectOutcome(protocol.DirectOutcomeResponse{Known: known})
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

// fillDirect adds the last outcome of the direct route to one reader's rows:
// that of an attempt from the reader's own host, or the newest from another.
func (h *TaskHandler) fillDirect(rows []protocol.RunnerInfo, reader objproto.ConnectionID, operator bool) {
	now, host := time.Now(), reader.Addr.Addr().Unmap()
	for i := range rows {
		o, from, ok := h.direct.last(rows[i].Id, host)
		if !ok {
			continue
		}
		d := &rows[i].Direct
		d.SetOutcomePresent(true)
		d.SetSameHost(from == host)
		d.SetOutcome(o.DirectOutcome)
		d.SetOutcomeAgeMs(ageMs(now, o.at))
		if operator || from == host {
			d.SetFromHost([]byte(from.String()))
		}
	}
}

// observerPort is the port of the udp listener at addr, 0 for none. Port 0
// asks the system for one, which nobody can be told.
func observerPort(addr string) uint16 {
	if addr == "" {
		return 0
	}
	ap, err := connauth.UDPListenAddr(addr)
	if err != nil {
		return 0
	}
	return ap.Port()
}

// authorizeDirect hands the runner a grant and the client's addresses, and
// returns its own. Nothing is forwarded here, so no relay is told of the slot.
func (s *Server) authorizeDirect(ctx context.Context, clientCID objproto.ConnectionID, entry *RunnerEntry, slot uint16, grant protocol.DataPlaneGrant, offer *protocol.DirectOffer) (*protocol.DirectAnswer, error) {
	req := protocol.AuthorizeDataPlaneRequest{SlotId: slot, Grant: grant}
	req.SetDirectOfferPresent(true)
	req.SetDirectOffer(*offer)
	resp, err := s.sendAuthorizeDataPlaneRequest(ctx, entry, req)
	if err != nil {
		return nil, fmt.Errorf("data plane: authorize: %w", err)
	}
	d := resp.Direct()
	if resp.Status != protocol.AuthorizeDataPlaneStatus_OkDirect || d == nil || d.IsZero() {
		return nil, fmt.Errorf("the runner refused: %s", resp.Status.Say())
	}
	return d, nil
}
