package server

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// dataPlaneGrantTTL bounds how long an unredeemed grant stays usable. It does
// NOT bound a transfer: a push longer than this is ordinary, and the connection
// carrying it took its authorization at accept time.
const dataPlaneGrantTTL = 5 * time.Minute

// mintGrant produces the credential the runner will check.
//
// It names the REQUEST the caps check just passed, never a capability. The
// runner must not hold anything it could interpret as policy, so what crosses
// is a TaskControlKind — the enum that already names every client request — and
// a direction for the one kind that needs a sub-discriminator.
func mintGrant(
	kind protocol.TaskControlKind,
	dir protocol.FileTransferDirection,
	taskID protocol.TaskID,
	ttl time.Duration,
) protocol.DataPlaneGrant {
	g := protocol.DataPlaneGrant{
		TaskId:        taskID,
		ExpiresUnixMs: uint64(time.Now().Add(ttl).UnixMilli()),
		Kind:          kind,
	}
	if _, err := rand.Read(g.GrantId[:]); err != nil {
		// A process that cannot draw randomness would mint guessable grants
		// from here on, which is worse than stopping.
		panic(fmt.Sprintf("data plane: crypto/rand: %v", err))
	}
	if kind == protocol.TaskControlKind_OpenFileTransfer {
		g.SetDirection(dir)
	}
	return g
}

// randomSlotID draws the connection id the forwarded packets will carry.
// Collisions with either end's existing conn id are refused by the runner
// (slot_collision) and by SetProxy, so this only has to avoid the two ids it
// can see.
func randomSlotID(avoid ...uint16) uint16 {
	var b [2]byte
	for i := 0; i < 8; i++ {
		if _, err := rand.Read(b[:]); err != nil {
			panic(fmt.Sprintf("data plane: crypto/rand: %v", err))
		}
		id := binary.BigEndian.Uint16(b[:])
		if id == 0 {
			continue
		}
		clash := false
		for _, a := range avoid {
			if a == id {
				clash = true
				break
			}
		}
		if !clash {
			return id
		}
	}
	// Eight draws all clashing is not a condition worth a retry loop; the
	// caller surfaces this as an internal error.
	return 0
}

// negotiatedMTU is the packet size a client and a runner on the given
// transports must both use, or 0 when they can each keep their own.
//
// Only the server can compute this: it is the one party that sees both ends.
// The smaller of the two is the answer, and it is applied as the maximum as
// well, so neither end's PLPMTUD probes back above what the other can carry.
//
// relayed are the legs between relays, when the runner is behind some: a relay
// too passes a packet on as it is, so the smallest of all of them counts.
func negotiatedMTU(clientTransport, runnerTransport string, relayed ...string) uint16 {
	ci, _ := peer.MTUForTransport(clientTransport)
	same := true
	for _, t := range append([]string{runnerTransport}, relayed...) {
		same = same && t == clientTransport
		if m, _ := peer.MTUForTransport(t); m < ci {
			ci = m
		}
	}
	if same {
		return 0
	}
	if ci <= 0 || ci > 0xFFFF {
		return 0
	}
	return uint16(ci)
}

// dataPlaneRoute reports whether a client and a runner can be joined by packet
// forwarding rather than by splicing.
//
// Both transports are allowed. A mixed pair used to be refused because each end
// sizes packets from its OWN transport (peer.MTUForTransport) and forwarding
// re-emits them byte for byte, so a WebSocket end's 16 KB packets were past the
// datagram MTU on the UDP leg. negotiatedMTU removes that: the server picks the
// smaller size and both ends take it.
func dataPlaneRoute(clientCID, runnerCID objproto.ConnectionID) bool {
	return clientCID.Transport != "" && runnerCID.Transport != ""
}

// dataPlaneMTU is negotiatedMTU for every leg between a client and entry.
func dataPlaneMTU(clientCID objproto.ConnectionID, entry *RunnerEntry) uint16 {
	var relayed []string
	for e := entry; e.Via != nil; e = e.Via {
		relayed = append(relayed, e.ViaDialAddr.Transport)
	}
	return negotiatedMTU(clientCID.Transport, entry.Conn.ConnectionID().Transport, relayed...)
}

// directRefusal says why a client cannot dial entry's runner itself, or "".
func directRefusal(clientCID objproto.ConnectionID, entry *RunnerEntry) string {
	rc := entry.Conn.ConnectionID()
	switch {
	case entry.Via != nil:
		// The address on record is the relay's. A client sent there would reach
		// another runner, which knows nothing of the grant.
		return "the server reaches this runner through another one, whose address is the only one it has"
	case !dataPlaneDirectOK(clientCID, rc):
		return fmt.Sprintf("direct needs both ends on udp (client=%q runner=%q)", clientCID.Transport, rc.Transport)
	}
	return ""
}

// dataPlaneDirectOK reports whether this pair can skip the relay entirely and
// have the client dial the runner.
//
// Both ends must be on the SAME transport and it must be one a client can dial:
// udp. A WebSocket client is a browser or a client behind an HTTP path, and it
// cannot open a socket to a runner at all -- for those the relay is the only
// end-to-end route there is. Equality is required rather than merely "both
// dialable" because the two ends address each other directly here; there is no
// forwarder in the middle to translate.
func dataPlaneDirectOK(clientCID, runnerCID objproto.ConnectionID) bool {
	return clientCID.Transport == "udp" && runnerCID.Transport == "udp"
}

// directPath says how a data plane is to skip this process: not at all, by
// having the runner open its way to the client's control connection
// (punch_target, what a client or a runner from before direct_socket uses), or
// by an attempt both ends take part in (offer).
type directPath struct {
	direct bool
	offer  *protocol.DirectOffer
}

// setupDataPlane mints a grant, pushes it to the runner, and installs the
// forwarding entry that carries the client's packets to it.
//
// Order matters: the runner must be holding the grant before any packet can
// arrive redeeming it, and the forwarding entry must exist before the client is
// told to dial. A failure at either step leaves nothing behind that a later
// request could trip over — an unredeemed grant expires, and no proxy entry is
// installed unless the runner acknowledged.
func (s *Server) setupDataPlane(
	ctx context.Context,
	ep objproto.Endpoint,
	clientCID objproto.ConnectionID,
	entry *RunnerEntry,
	grant protocol.DataPlaneGrant,
	path directPath,
	requester string,
) (uint16, *protocol.DirectAnswer, error) {
	if ep == nil {
		return 0, nil, fmt.Errorf("data plane: no endpoint")
	}
	if entry == nil || entry.Conn == nil {
		return 0, nil, fmt.Errorf("data plane: runner offline")
	}
	runnerCID := entry.Conn.ConnectionID()
	slot := randomSlotID(clientCID.ID, runnerCID.ID)
	if slot == 0 {
		return 0, nil, fmt.Errorf("data plane: could not draw a slot id")
	}
	if path.offer != nil {
		answer, err := s.authorizeDirect(ctx, clientCID, entry, slot, grant, path.offer)
		if err != nil {
			return 0, nil, err
		}
		if grant.Kind != protocol.TaskControlKind_RegisterPortForward { // see below
			s.rememberGrant(hex.EncodeToString(grant.TaskId.Id[:]), issuedGrant{
				grantID: grant.GrantId, entry: entry, clientCID: clientCID, slot: slot, noProxy: true,
				issuedUnixMs: uint64(time.Now().UnixMilli()), requester: requester,
			})
		}
		return slot, answer, nil
	}

	req := protocol.AuthorizeDataPlaneRequest{SlotId: slot, Grant: grant}
	req.SetMtu(dataPlaneMTU(clientCID, entry))
	// The direct route needs the runner to open the return path first. A host
	// firewall drops an unsolicited inbound datagram even on a LAN with no NAT
	// -- measured, not assumed: three live runners refused a dial that then
	// completed in 33ms once this loop had run. The target must name the exact
	// socket the client will dial FROM, which is the one its control connection
	// already uses, at the slot this connection will carry.
	//
	// Ordering: the runner starts punching when it answers this, and the client
	// is not told to dial until that answer arrives, so the path is opening
	// before the first dial packet leaves.
	if path.direct {
		req.PunchTarget = protocol.ConnIDFromObjproto(
			objproto.NewConnectionID(clientCID.Transport, clientCID.Addr, slot))
	}
	resp, err := s.sendAuthorizeDataPlaneRequest(ctx, entry, req)
	if err != nil {
		return 0, nil, fmt.Errorf("data plane: authorize: %w", err)
	}
	if resp.Status != protocol.AuthorizeDataPlaneStatus_Ok {
		return 0, nil, fmt.Errorf("data plane: runner refused: %v", resp.Status)
	}

	// A runner behind relays is reached at the outermost one's address, and
	// each relay passes a slot on only once told to.
	hopsOK, walkErr, hopErrs := walkAndDispatchUpstreamHops(ctx, entry, slot, 0, s.registry.GetLiveByIdentity, s.sendEstablishRelayRequest, s.cfg.Logger)
	if walkErr != nil || !hopsOK {
		s.sendRevokeDataPlaneRequest(entry, grant.GrantId)
		if walkErr != nil {
			return 0, nil, fmt.Errorf("data plane: relays: %w", walkErr)
		}
		h := hopErrs[0]
		return 0, nil, fmt.Errorf("data plane: relay %s did not pass the slot on: status=%v err=%v", h.HopID, h.Status, h.Err)
	}

	owned := objproto.NewConnectionID(clientCID.Transport, clientCID.Addr, slot)
	allocate := objproto.NewConnectionID(runnerCID.Transport, runnerCID.Addr, slot)
	if err := ep.SetProxy(owned, allocate); err != nil {
		// The grant is already at the runner; it expires on its own, and the
		// client is answered with an error rather than a slot it cannot use.
		s.sendRevokeDataPlaneRequest(entry, grant.GrantId)
		return 0, nil, fmt.Errorf("data plane: SetProxy(%v, %v): %w", owned, allocate, err)
	}
	if grant.Kind == protocol.TaskControlKind_RegisterPortForward {
		// The forward's row holds it (portForward.plane) and its teardown ends
		// it. This record is pruned after dataPlaneRecordMaxAge, which a
		// forward outlives, and one that lost its record could not be ended.
		return slot, nil, nil
	}
	s.rememberGrant(hex.EncodeToString(grant.TaskId.Id[:]), issuedGrant{
		grantID:      grant.GrantId,
		entry:        entry,
		clientCID:    clientCID,
		slot:         slot,
		issuedUnixMs: uint64(time.Now().UnixMilli()),
		requester:    requester,
	})
	return slot, nil, nil
}

// endForwardPlane removes the forwarding entry of a port forward's data plane.
func (s *Server) endForwardPlane(clientCID objproto.ConnectionID, slot uint16) {
	if ep := s.dataPlaneEndpoint.Load(); ep != nil {
		(*ep).DeleteProxy(objproto.NewConnectionID(clientCID.Transport, clientCID.Addr, slot)) //nolint:errcheck
	}
}

// issuedGrant is what the server must remember to withdraw a grant later: who
// to tell, and which forwarding entry to remove.
type issuedGrant struct {
	grantID   [16]byte
	entry     *RunnerEntry
	clientCID objproto.ConnectionID
	slot      uint16
	// noProxy: a direct attempt's slot, which this process forwards nothing at.
	// The same number may be another grant's that it does.
	noProxy bool
	// issuedUnixMs is when this record was made, for the age floor. NOT the
	// grant's expiry: a transfer may legitimately outlive that, and pruning on
	// it would drop the record of one still running.
	issuedUnixMs uint64
	// requester is the principal whose request minted the grant (hex; "" for
	// the operator). The record is keyed by the grant's TARGET task; this is
	// the other half, so the requester's authority ending withdraws the grants
	// it minted (revokeDataPlaneForTask) and not only those into its own
	// worktree.
	requester string
}

// dataPlaneRecordMaxAge bounds the bookkeeping if a runner vanishes mid
// transfer and its finish message never arrives. It is deliberately far longer
// than any transfer: pruning at the GRANT's expiry instead would take the
// record of a transfer still running, and with it the server's ability to
// revoke that transfer -- which is the one thing a narrowing caps change
// promises. finishDataPlane is what normally removes an entry; this is only
// the floor under a runner that died without saying so.
const dataPlaneRecordMaxAge = time.Hour

// rememberGrant records an issued grant against its task, and drops records too
// old to belong to anything still running while it already holds the lock.
//
// Some pruning has to happen here: finishDataPlane covers the normal case, but
// a runner that dies mid transfer sends nothing, and without a floor the map
// grows by one per file operation for the life of the process, pinning a
// RunnerEntry with each.
func (s *Server) rememberGrant(taskIDHex string, g issuedGrant) {
	cutoff := uint64(time.Now().Add(-dataPlaneRecordMaxAge).UnixMilli())
	s.grantsMu.Lock()
	defer s.grantsMu.Unlock()
	if s.issuedGrants == nil {
		s.issuedGrants = make(map[string][]issuedGrant)
	}
	for task, gs := range s.issuedGrants {
		live := gs[:0]
		for _, e := range gs {
			if e.issuedUnixMs > cutoff {
				live = append(live, e)
			}
		}
		if len(live) == 0 {
			delete(s.issuedGrants, task)
			continue
		}
		s.issuedGrants[task] = live
	}
	s.issuedGrants[taskIDHex] = append(s.issuedGrants[taskIDHex], g)
}

// revokeDataPlaneForTask withdraws every grant issued for a task: those into
// its worktree (the records keyed by it) and those it requested as a principal
// into another task's (issuedGrant.requester). The second half is what an end
// of the requester's authority owes: a narrowing caps change, and a
// credential's revoke, expiry or re-key — without it a grant minted while the
// authority held stays redeemable for the rest of its TTL.
//
// All three parts of the revocation happen here: the forwarding entry goes, so
// no further packet crosses this process; the runner is told, because a client
// that can reach it without this process would otherwise keep going; and the
// grant's own TTL stays the backstop for a message that never lands.
func (s *Server) revokeDataPlaneForTask(taskIDHex string) int {
	s.grantsMu.Lock()
	grants := s.issuedGrants[taskIDHex]
	delete(s.issuedGrants, taskIDHex)
	for task, gs := range s.issuedGrants {
		kept := gs[:0]
		for _, g := range gs {
			if g.requester == taskIDHex {
				grants = append(grants, g)
			} else {
				kept = append(kept, g)
			}
		}
		if len(kept) == 0 {
			delete(s.issuedGrants, task)
		} else {
			s.issuedGrants[task] = kept
		}
	}
	s.grantsMu.Unlock()

	ep := s.dataPlaneEndpoint.Load()
	for _, g := range grants {
		if ep != nil && !g.noProxy {
			owned := objproto.NewConnectionID(g.clientCID.Transport, g.clientCID.Addr, g.slot)
			(*ep).DeleteProxy(owned) //nolint:errcheck
		}
		s.sendRevokeDataPlaneRequest(g.entry, g.grantID)
	}
	return len(grants)
}

// finishDataPlane drops everything this process holds for one grant, on the
// runner's word that the connection carrying it has ended.
//
// This is the primary reclaim path. The expiry pruning in rememberGrant and the
// objproto proxy TTL are the backstop for a runner that dies without saying
// anything, not the mechanism: without this the entry's lifetime is the TTL
// rather than the transfer's.
func (s *Server) finishDataPlane(by gate.RunnerDataPlaneReport, grantID [16]byte) {
	if !by.Covers(grantID) {
		return
	}
	var found *issuedGrant
	s.grantsMu.Lock()
	for task, gs := range s.issuedGrants {
		for i := range gs {
			if gs[i].grantID == grantID {
				g := gs[i]
				found = &g
				s.issuedGrants[task] = append(gs[:i], gs[i+1:]...)
				if len(s.issuedGrants[task]) == 0 {
					delete(s.issuedGrants, task)
				}
				break
			}
		}
		if found != nil {
			break
		}
	}
	s.grantsMu.Unlock()
	if found == nil {
		return
	}
	if ep := s.dataPlaneEndpoint.Load(); ep != nil && !found.noProxy {
		owned := objproto.NewConnectionID(found.clientCID.Transport, found.clientCID.Addr, found.slot)
		(*ep).DeleteProxy(owned) //nolint:errcheck
	}
}

// dpWaitKey names one AuthorizeDataPlane waiter: the runner's connection and
// the slot the request drew, which the response echoes (as relayWaitKey).
type dpWaitKey struct {
	conn objproto.ConnectionID
	slot uint16
}

// dpAnswer is what a waiter gets: the runner's response, or why there will be
// none it can read.
type dpAnswer struct {
	resp protocol.AuthorizeDataPlaneResponse
	err  error
}

// sendAuthorizeDataPlaneRequest pushes a grant to a runner and waits for its
// answer, matched by (runner connection, slot_id), so requests for different
// slots run side by side.
//
// A request for a slot already in flight to that runner is refused, where
// sendEstablishRelayRequest replaces the earlier waiter: slots are drawn at
// random here for unrelated clients, and the replacement would take the
// earlier request's answer as its own.
func (s *Server) sendAuthorizeDataPlaneRequest(
	ctx context.Context, entry *RunnerEntry, req protocol.AuthorizeDataPlaneRequest,
) (protocol.AuthorizeDataPlaneResponse, error) {
	if entry == nil || entry.Conn == nil {
		return protocol.AuthorizeDataPlaneResponse{}, fmt.Errorf("nil entry / Conn")
	}
	key := dpWaitKey{conn: entry.Conn.ConnectionID(), slot: req.SlotId}
	respCh := make(chan dpAnswer, 1)
	s.dpRespChMu.Lock()
	if _, taken := s.dpRespCh[key]; taken {
		s.dpRespChMu.Unlock()
		return protocol.AuthorizeDataPlaneResponse{}, fmt.Errorf("slot %d is already being authorized on this runner", req.SlotId)
	}
	if s.dpRespCh == nil {
		s.dpRespCh = make(map[dpWaitKey]chan dpAnswer)
	}
	s.dpRespCh[key] = respCh
	s.dpRespChMu.Unlock()
	defer func() {
		s.dpRespChMu.Lock()
		delete(s.dpRespCh, key)
		s.dpRespChMu.Unlock()
	}()

	var rr protocol.RunnerRequest
	rr.Kind = protocol.RunnerRequestType_AuthorizeDataPlane
	rr.SetAuthorizeDataPlane(req)
	if err := sendRunnerRequest(entry.Conn, &rr); err != nil {
		return protocol.AuthorizeDataPlaneResponse{}, fmt.Errorf("send AuthorizeDataPlane: %w", err)
	}
	select {
	case <-ctx.Done():
		return protocol.AuthorizeDataPlaneResponse{}, ctx.Err()
	case a := <-respCh:
		return a.resp, a.err
	}
}

// sendRevokeDataPlaneRequest is fire-and-forget. A revoke is idempotent on the
// runner and the grant's TTL is the backstop if it never lands, so there is
// nothing useful to do with a delivery failure here.
func (s *Server) sendRevokeDataPlaneRequest(entry *RunnerEntry, grantID [16]byte) {
	if entry == nil || entry.Conn == nil {
		return
	}
	var rr protocol.RunnerRequest
	rr.Kind = protocol.RunnerRequestType_RevokeDataPlane
	rr.SetRevokeDataPlane(protocol.RevokeDataPlaneRequest{GrantId: grantID})
	_ = sendRunnerRequest(entry.Conn, &rr)
}

// dataPlaneGrantRunner is the runner connection grant was issued on: the
// only connection whose data_plane_finished for it is acted on (B2).
func (s *Server) dataPlaneGrantRunner(grant [16]byte) (objproto.ConnectionID, bool) {
	s.grantsMu.Lock()
	defer s.grantsMu.Unlock()
	for _, gs := range s.issuedGrants {
		for _, g := range gs {
			if g.grantID == grant && g.entry != nil {
				return g.entry.ID, true
			}
		}
	}
	return objproto.ConnectionID{}, false
}

// deliverAuthorizeDataPlaneResponse routes a runner's answer back to the
// goroutine waiting on it, the mirror of deliverEstablishRelayResponse.
func (s *Server) deliverAuthorizeDataPlaneResponse(conn ConnHandle, resp protocol.AuthorizeDataPlaneResponse) {
	cid := conn.ConnectionID()
	s.dpRespChMu.Lock()
	ch, ok := s.dpRespCh[dpWaitKey{conn: cid, slot: resp.SlotId}]
	s.dpRespChMu.Unlock()
	if !ok {
		s.cfg.Logger.Warn("server: AuthorizeDataPlaneResponse without waiter",
			"runner", cid.String(), "slot_id", resp.SlotId, "status", resp.Status)
		return
	}
	select {
	case ch <- dpAnswer{resp: resp}:
	default:
	}
}

// failAuthorizeDataPlane ends every AuthorizeDataPlane wait on conn, because an
// answer from it did not decode. A runner from before the response carried
// slot_id answers so: which request it meant cannot be read, and none of its
// answers will decode, so the requests fail now rather than at their timeout.
// The client is told route_unavailable; the reason is in the server's log.
func (s *Server) failAuthorizeDataPlane(conn ConnHandle, err error) {
	cid := conn.ConnectionID()
	a := dpAnswer{err: fmt.Errorf("the runner's answer does not decode; it runs another build than this server, update and restart it: %w", err)}
	s.dpRespChMu.Lock()
	defer s.dpRespChMu.Unlock()
	for key, ch := range s.dpRespCh {
		if key.conn != cid {
			continue
		}
		select {
		case ch <- a:
		default:
		}
	}
}
