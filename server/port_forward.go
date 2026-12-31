package server

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// handleOpenPortForward mirrors handleOpenFileTransfer: it allocates a
// client/runner stream pair, forwards a RunnerOpenPortForward request, and
// splices the two streams. Unlike file transfer it uses spliceBidi
// (tear-down-on-either-close variant) because a TCP forward is not a
// guaranteed both-EOF request/response. The actual net.Dial happens on the
// runner. Local-forward only: -R registration goes through
// beginRegisterPortForward instead.
func (h *TaskHandler) handleOpenPortForward(p gate.Permit[gate.Condition], conn ConnHandle, req *protocol.OpenPortForwardRequest) protocol.OpenPortForwardResponse {
	errResp := func(s protocol.OpenPortForwardStatus) protocol.OpenPortForwardResponse {
		return protocol.OpenPortForwardResponse{Status: s}
	}
	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])
	if !p.Covers(taskIDHex, uint64(protocol.TaskControlKind_OpenPortForward)) {
		return errResp(protocol.OpenPortForwardStatus_NoSuchTask)
	}
	task, ok := taskFor(h, p)
	if !ok || (task.Status != protocol.TaskStatus_Running && task.Status != protocol.TaskStatus_Detached) {
		return errResp(protocol.OpenPortForwardStatus_NoSuchTask)
	}
	runner, ok := runnerOf(h, p, task)
	if !ok || runner.Conn == nil {
		return errResp(protocol.OpenPortForwardStatus_RunnerOffline)
	}
	// The registration these bytes belong to. Refused when it names nothing —
	// 0 included, which no caller in this tree sends and a version-skewed one
	// cannot reach (a short request fails to decode instead). A stream naming
	// no registration would be a forward no listing shows, no counter counts
	// and no `forward kill` can name.
	// So is one whose place is not its registration's: the open was admitted
	// through the bit its own flag names, and the row says the other.
	pf, ok := h.forwardForOpen(p, req.ForwardId)
	if !ok || pf.host != req.Host() {
		return errResp(protocol.OpenPortForwardStatus_NoSuchForward)
	}
	// Bytes this process would read, on a forward registered so that it does
	// not, or on a runner that has come to refuse them.
	if !pf.readHere() || runner.DataRoutes.RefuseSplice {
		resp := errResp(protocol.OpenPortForwardStatus_RouteUnavailable)
		resp.Routes = h.otherRoutes(conn, &runner, protocol.DataPlaneRoute_Splice, true)
		return resp
	}
	if conn == nil {
		slog.Error("port_forward: nil client conn (programmer error)")
		return errResp(protocol.OpenPortForwardStatus_InternalError)
	}
	clientStream := conn.CreateBidirectionalStream()
	if clientStream == nil {
		return errResp(protocol.OpenPortForwardStatus_InternalError)
	}
	runnerStream := runner.Conn.CreateBidirectionalStream()
	if runnerStream == nil {
		_ = clientStream.CloseBoth()
		return errResp(protocol.OpenPortForwardStatus_InternalError)
	}

	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_OpenPortForward}
	body := protocol.RunnerOpenPortForwardRequest{
		TaskId:    req.TaskId,
		StreamId:  uint64(runnerStream.ID()),
		Direction: protocol.PortForwardDirection_Local,
		// tcp, stated: this request is the PER-CONNECTION open, which only tcp
		// has. A udp forward is handed its standing instruction once, at
		// registration, and never reaches here.
		Protocol:   protocol.ForwardProtocol_Tcp,
		RemotePort: req.RemotePort,
	}
	body.SetHost(req.Host())
	body.SetAgentProfile([]byte(task.AgentProfile))
	body.SetRemoteHost(req.RemoteHost)
	rreq.SetOpenPortForward(body)
	if err := sendRunnerRequest(runner.Conn, &rreq); err != nil {
		_ = clientStream.CloseBoth()
		_ = runnerStream.CloseBoth()
		slog.Error("port_forward: send to runner failed", "task_id", taskIDHex, "err", err)
		return errResp(protocol.OpenPortForwardStatus_InternalError)
	}
	connSeq := pf.openConn()
	pf.tapConnOpen(connSeq, string(req.RemoteHost), req.RemotePort)
	go spliceBidiCounted(clientStream, runnerStream, taskIDHex, pf, connSeq)
	return protocol.OpenPortForwardResponse{
		Status:   protocol.OpenPortForwardStatus_Ok,
		StreamId: uint64(clientStream.ID()),
	}
}

// beginRegisterPortForward registers one forward; the answer carries its id plus
// the server-created control stream. A local registration's listener is already
// bound client-side; the runner is asked only whether its end can be where the
// task's agent runs (prepareForwardPlace), and not even that with host=1.
//
// finish is nil when the answer is ready. Otherwise the row is published, the
// answer is what finish returns, and finish waits for the runner: it must not
// run on the client's receive loop, which carries every other stream of that
// client. Publishing first is what has the client's disconnection find the row.
// req must own its bytes.
func (h *TaskHandler) beginRegisterPortForward(p gate.Permit[gate.Condition], conn ConnHandle, req *protocol.RegisterPortForwardRequest, cid objproto.ConnectionID) (_ protocol.RegisterPortForwardResponse, finish func() protocol.RegisterPortForwardResponse) {
	errResp := func(s protocol.OpenPortForwardStatus) protocol.RegisterPortForwardResponse {
		return protocol.RegisterPortForwardResponse{Status: s}
	}
	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])
	if !p.Covers(taskIDHex, uint64(protocol.TaskControlKind_RegisterPortForward)) {
		return errResp(protocol.OpenPortForwardStatus_NoSuchTask), nil
	}
	task, ok := taskFor(h, p)
	if !ok || (task.Status != protocol.TaskStatus_Running && task.Status != protocol.TaskStatus_Detached) {
		return errResp(protocol.OpenPortForwardStatus_NoSuchTask), nil
	}
	if conn == nil {
		slog.Error("port_forward: nil client conn (programmer error)")
		return errResp(protocol.OpenPortForwardStatus_InternalError), nil
	}
	// A route that cannot be taken is REFUSED, never quietly replaced by one
	// that can. Naming forwarded or direct is a request for THIS PROCESS not to
	// read the bytes, so substituting splice would hand over exactly what was
	// withheld — DataPlaneRoute's own comment makes that the rule for file
	// transfer and it is no different here.
	if resp, refused := h.forwardRouteRefusal(conn, p, task, req); refused {
		return resp, nil
	}
	pf := &portForward{
		direction:      req.Direction,
		taskIDHex:      taskIDHex,
		runnerID:       task.AssignedTo,
		clientCxn:      conn,
		clientCID:      cid,
		clientGen:      h.connGenFor(conn),
		run:            task.Run,
		caller:         h.lookupCaller(cid),
		bindAddr:       string(req.BindAddr),
		bindPort:       req.BindPort,
		targetHost:     string(req.TargetHost),
		targetPort:     req.TargetPort,
		clientEndpoint: req.ClientEndpoint,
		protocolKind:   req.Protocol,
		route:          req.Route,
		host:           req.Host(),
	}
	if !validForwardShape(req.Protocol, req.Direction) {
		slog.Warn("port_forward: protocol x direction pairing refused",
			"task_id", taskIDHex, "protocol", req.Protocol.String(), "direction", req.Direction)
		return errResp(protocol.OpenPortForwardStatus_InternalError), nil
	}
	if req.Protocol == protocol.ForwardProtocol_Ip {
		// A link's runner end is the host's under forward_link: a flag that
		// would change nothing is refused, not ignored (forward-place spec F9).
		if req.Host() {
			resp := errResp(protocol.OpenPortForwardStatus_InternalError)
			resp.SetDetail([]byte("host has no meaning on an ip link: its runner end is the runner's host"))
			return resp, nil
		}
		// Checked again here although the client checked first: a hand-built
		// request can skip the client, and the runner should not be asked to
		// bring up an interface no client could have asked for.
		link := req.Link()
		var err error
		if link == nil {
			err = errors.New("no link configuration")
		} else {
			err = link.Validate()
		}
		if err != nil {
			resp := errResp(protocol.OpenPortForwardStatus_InternalError)
			resp.SetDetail([]byte("invalid ip link: " + err.Error()))
			return resp, nil
		}
		cp := *link
		pf.link = &cp
	}
	// A runner-side listener whose accepted connections are answered by an
	// in-process handler on the client is a separate design (the browser as a
	// service endpoint). Refuse it rather than letting it half-work: the
	// runner's listener would bind and nothing would ever answer.
	// The PREDICATE, not equality with the bare member: a specifically-named
	// in-process kind would otherwise slip past this refusal and bind a runner
	// listener that nothing would ever answer.
	if req.Direction == protocol.PortForwardDirection_Remote &&
		req.ClientEndpoint.IsInProcess() {
		slog.Warn("port_forward: remote x in_process registration refused (unimplemented combination)",
			"task_id", taskIDHex)
		return errResp(protocol.OpenPortForwardStatus_InternalError), nil
	}
	if !pf.readHere() {
		runner, ok := runnerOf(h, p, task)
		if !ok || runner.Conn == nil {
			return errResp(protocol.OpenPortForwardStatus_RunnerOffline), nil
		}
		ctrl := conn.CreateBidirectionalStream()
		if ctrl == nil {
			return errResp(protocol.OpenPortForwardStatus_InternalError), nil
		}
		pf.control = ctrl
		pf.setHolder(runner.Conn.ConnectionID().String())
		h.pforwards().add(pf)
		return protocol.RegisterPortForwardResponse{}, func() protocol.RegisterPortForwardResponse {
			return h.finishPlaneForward(p, pf, req, runner, task.AgentProfile)
		}
	}
	// remote and link both wait for the runner's setup: an -R for its bind, a
	// link for its tun. A link that did not wait would leave the client's tun
	// up and silent whenever the runner's could not be created.
	if req.Direction == protocol.PortForwardDirection_Remote || req.Direction == protocol.PortForwardDirection_Link {
		runner, ok := runnerOf(h, p, task)
		if !ok || runner.Conn == nil {
			return errResp(protocol.OpenPortForwardStatus_RunnerOffline), nil
		}
		if pf.link != nil && !runner.DataRoutesKnown {
			// Built before links could follow the path, which came with that
			// report: it takes 1100 only. The other routes refuse such a runner.
			pf.link.Mtu = protocol.IpLinkBaseMTU
		}
		return h.beginRemoteForward(p, pf, req, runner, task.AgentProfile)
	}
	ctrl := conn.CreateBidirectionalStream()
	if ctrl == nil {
		return errResp(protocol.OpenPortForwardStatus_InternalError), nil
	}
	pf.control = ctrl
	// A udp -L needs the runner told NOW, because there is no per-connection
	// open to carry the target later: a flow begins when its first datagram
	// arrives, and by then the runner must already know where to send it.
	//
	// A runner end where the task's agent runs is asked about first, whatever
	// the protocol, so a refusal reaches the client now and not as a dead
	// connection later.
	//
	// The runner is resolved, and the holder recorded, BEFORE the row is
	// published: the holder is read by other goroutines from the moment add
	// returns, and one written later is one DropRunnerStateForwards could miss.
	var runner RunnerEntry
	udp := req.Protocol == protocol.ForwardProtocol_Udp
	if udp || !pf.host {
		r, ok := runnerOf(h, p, task)
		if !ok || r.Conn == nil {
			_ = ctrl.CloseBoth()
			return errResp(protocol.OpenPortForwardStatus_RunnerOffline), nil
		}
		runner = r
		pf.setHolder(r.Conn.ConnectionID().String())
	}
	h.pforwards().add(pf)
	finish = func() protocol.RegisterPortForwardResponse {
		return h.finishLocalForward(p, pf, req, runner, task.AgentProfile)
	}
	if pf.host {
		return finish(), nil // waits for nothing
	}
	return protocol.RegisterPortForwardResponse{}, finish
}

// finishLocalForward is the part of a -L registration after its row is
// published.
func (h *TaskHandler) finishLocalForward(p gate.Permit[gate.Condition], pf *portForward, req *protocol.RegisterPortForwardRequest, runner RunnerEntry, agentProfile string) protocol.RegisterPortForwardResponse {
	fid, ctrl := pf.forwardID, pf.control
	errResp := func(s protocol.OpenPortForwardStatus) protocol.RegisterPortForwardResponse {
		return protocol.RegisterPortForwardResponse{Status: s}
	}
	if !pf.host {
		if why := h.prepareForwardPlace(p, pf, req, runner, agentProfile); why != "" {
			h.pforwards().remove(gate.RegisteredBy(p, fid), fid)
			_ = ctrl.CloseBoth()
			resp := errResp(protocol.OpenPortForwardStatus_PlaceUnavailable)
			resp.SetDetail([]byte("runner: " + why))
			return resp
		}
	}
	if pf.protocolKind == protocol.ForwardProtocol_Udp {
		if err := h.sendUDPForwardInstruction(pf, req, runner, agentProfile); err != nil {
			h.pforwards().remove(gate.RegisteredBy(p, fid), fid)
			_ = ctrl.CloseBoth()
			slog.Error("udp forward: could not instruct the runner", "task_id", pf.taskIDHex, "err", err)
			return errResp(protocol.OpenPortForwardStatus_RunnerOffline)
		}
		// Torn down meanwhile: the close that sent may have reached the runner
		// before the instruction did.
		if !h.forwardRegistered(gate.RegisteredBy(p, fid), fid) {
			sendClosePortForward(runner.Conn, fid)
			return errResp(protocol.OpenPortForwardStatus_RunnerOffline)
		}
	}
	pf.owner = gate.RegisteredBy(p, fid)
	h.emitForwardEvent(protocol.StatusEventKind_ForwardRegistered, pf)
	go h.watchRemoteForwardControl(pf)
	return protocol.RegisterPortForwardResponse{
		Status:    protocol.OpenPortForwardStatus_Ok,
		ForwardId: fid,
		StreamId:  uint64(ctrl.ID()),
	}
}

// forwardRouteRefusal answers a registration whose route this client and the
// task's runner cannot take, with the routes that are left.
func (h *TaskHandler) forwardRouteRefusal(conn ConnHandle, p gate.Permit[gate.Condition], task TaskEntry, req *protocol.RegisterPortForwardRequest) (protocol.RegisterPortForwardResponse, bool) {
	runner, ok := runnerOf(h, p, task)
	if !ok || runner.Conn == nil {
		return protocol.RegisterPortForwardResponse{}, false // answered runner_offline where a runner is needed
	}
	refuse := func(why string, routes protocol.DataRoutes) (protocol.RegisterPortForwardResponse, bool) {
		slog.Info("port_forward: route refused", "task_id", hex.EncodeToString(req.TaskId.Id[:]),
			"route", req.Route.String(), "protocol", req.Protocol.String(), "why", why)
		resp := protocol.RegisterPortForwardResponse{Status: protocol.OpenPortForwardStatus_RouteUnavailable, Routes: routes}
		resp.SetDetail([]byte(why))
		return resp, true
	}
	routes := h.otherRoutes(conn, &runner, req.Route, true)
	client, rc := conn.ConnectionID(), runner.Conn.ConnectionID()
	switch {
	case runner.DataRoutes.Refuses(req.Route):
		return refuse(errRouteSetting.Error(), routes)
	case req.Route == protocol.DataPlaneRoute_Splice:
		return protocol.RegisterPortForwardResponse{}, false
	case !runner.DataRoutesKnown:
		return refuse("the runner has not said that it carries port forwards on any route but splice: update it, or try again if it has only just connected", routes)
	case !dataPlaneRoute(client, rc):
		return refuse("one end has no transport", routes)
	case req.Route == protocol.DataPlaneRoute_Direct && !(req.DirectOfferPresent() && runner.DirectSocket):
		if why := directRefusal(client, &runner); why != "" {
			return refuse(why, routes)
		}
	}
	return protocol.RegisterPortForwardResponse{}, false
}

// finishPlaneForward is the part of a forwarded or direct registration after
// its row is published: ask about the runner end's place, push the runner a
// grant that holds the whole registration, and tell the client where to open
// the connection that carries it. The runner brings its end up when that
// connection arrives, and reports a failure as forward_ended.
func (h *TaskHandler) finishPlaneForward(p gate.Permit[gate.Condition], pf *portForward, req *protocol.RegisterPortForwardRequest, runner RunnerEntry, agentProfile string) protocol.RegisterPortForwardResponse {
	fid, ctrl := pf.forwardID, pf.control
	fail := func(s protocol.OpenPortForwardStatus, detail string) protocol.RegisterPortForwardResponse {
		h.pforwards().remove(gate.RegisteredBy(p, fid), fid)
		h.endForwardPlane(pf)
		sendClosePortForward(runner.Conn, fid) // the grant, if it got there
		_ = ctrl.CloseBoth()
		resp := protocol.RegisterPortForwardResponse{Status: s}
		resp.SetDetail([]byte(detail))
		return resp
	}
	if !pf.host && pf.link == nil { // a link's runner end is always the host
		if why := h.prepareForwardPlace(p, pf, req, runner, agentProfile); why != "" {
			return fail(protocol.OpenPortForwardStatus_PlaceUnavailable, "runner: "+why)
		}
	}
	body := protocol.RunnerOpenPortForwardRequest{
		TaskId:     req.TaskId,
		Direction:  req.Direction,
		Protocol:   req.Protocol,
		BindPort:   req.BindPort,
		RemotePort: req.TargetPort,
		ForwardId:  fid,
	}
	body.SetHost(pf.host)
	body.SetAgentProfile([]byte(agentProfile))
	// The runner's own half of the address pair, and not the client's: a -L
	// dials the target, a -R listens on the bind address.
	if req.Direction == protocol.PortForwardDirection_Remote {
		body.SetBindAddr(req.BindAddr)
		body.RemotePort = 0
	} else {
		body.SetRemoteHost(req.TargetHost)
		body.BindPort = 0
	}
	if pf.link != nil {
		body.SetLink(*pf.link) // Protocol is ip, set above
	}
	grant := mintGrant(protocol.TaskControlKind_RegisterPortForward, 0, req.TaskId, dataPlaneGrantTTL)
	grant.SetForward(body)
	out, err := h.setupRoute(pf.clientCxn, &runner, grant, pf.route, req.DirectOffer())
	if err != nil {
		slog.Warn("port_forward: route not set up", "task_id", pf.taskIDHex, "fwd", fid, "err", err)
		resp := fail(protocol.OpenPortForwardStatus_RouteUnavailable, err.Error())
		resp.Routes = h.otherRoutes(pf.clientCxn, &runner, pf.route, true)
		return resp
	}
	pf.plane.Store(&forwardPlane{slot: out.Slot, noProxy: !out.Direct.IsZero()})
	// Torn down meanwhile (killed, the runner or the client gone): the close
	// that sent may have reached the runner before the grant did, and found no
	// plane here to remove.
	if !h.forwardRegistered(gate.RegisteredBy(p, fid), fid) {
		return fail(protocol.OpenPortForwardStatus_RunnerOffline, "")
	}
	pf.owner = gate.RegisteredBy(p, fid)
	h.emitForwardEvent(protocol.StatusEventKind_ForwardRegistered, pf)
	go h.watchRemoteForwardControl(pf)
	return protocol.RegisterPortForwardResponse{
		Status:    protocol.OpenPortForwardStatus_Ok,
		ForwardId: fid,
		StreamId:  uint64(ctrl.ID()),
		GrantId:   out.GrantID,
		SlotId:    out.Slot,
		Mtu:       out.MTU,
		RunnerCid: out.DialAt,
		Direct:    out.Direct,
	}
}

// prepareForwardPlace asks the runner whether pf's end can be where the task's
// agent runs, and returns why not, or "". pf is registered and names runner as
// its holder, which is what lets the runner's answer in; a tcp -L, whose
// connections are opened afresh on whatever connection the runner then has, is
// held by nobody afterwards.
func (h *TaskHandler) prepareForwardPlace(p gate.Permit[gate.Condition], pf *portForward, req *protocol.RegisterPortForwardRequest, runner RunnerEntry, agentProfile string) string {
	fid := pf.forwardID
	resultCh := h.pforwards().addPending(fid)
	defer h.pforwards().removePending(fid)
	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_PrepareForward}
	body := protocol.PrepareForwardRequest{TaskId: req.TaskId, ForwardId: fid}
	body.SetAgentProfile([]byte(agentProfile))
	rreq.SetPrepareForward(body)
	if err := sendRunnerRequest(runner.Conn, &rreq); err != nil {
		slog.Error("port_forward: send prepare request to runner failed", "task_id", pf.taskIDHex, "err", err)
		return "request not sent"
	}
	res := awaitSetup(resultCh)
	if !res.ok {
		return res.detail
	}
	if !pf.runnerHoldsState() {
		pf.setHolder("")
	}
	// Torn down meanwhile, as finishRemoteForward checks.
	if !h.forwardRegistered(gate.RegisteredBy(p, fid), fid) {
		return "connection ended during setup"
	}
	return ""
}

// awaitSetup waits for a runner's setup result, for remoteForwardBindTimeout.
func awaitSetup(ch <-chan setupResult) setupResult {
	select {
	case res := <-ch:
		return res
	case <-time.After(remoteForwardBindTimeout):
		return setupResult{detail: "no answer within " + remoteForwardBindTimeout.String()}
	}
}

// beginRemoteForward records the server-created control stream and publishes
// the row; finish, as in beginRegisterPortForward, asks the runner to set up its
// end -- open the listener for ssh -R, bring up the tun
// for an ip link -- waits for the answer, and returns the control stream id +
// assigned forwardId. For -R, per-connection data streams are created later in
// handleRemoteForwardConn when the runner reports an accepted connection.
func (h *TaskHandler) beginRemoteForward(p gate.Permit[gate.Condition], pf *portForward, req *protocol.RegisterPortForwardRequest, runner RunnerEntry, agentProfile string) (_ protocol.RegisterPortForwardResponse, finish func() protocol.RegisterPortForwardResponse) {
	// The server creates the control stream (matches the codebase pattern:
	// server creates, client picks up by id via WaitForBidirectionalStream).
	ctrl := pf.clientCxn.CreateBidirectionalStream()
	if ctrl == nil {
		return protocol.RegisterPortForwardResponse{Status: protocol.OpenPortForwardStatus_InternalError}, nil
	}
	pf.control = ctrl
	// The connection asked is the one that will hold the runner-side state.
	// Recorded before the row is published, so DropRunnerStateForwards sees it
	// even if that connection ends while setup is pending.
	pf.setHolder(runner.Conn.ConnectionID().String())
	h.pforwards().add(pf)
	return protocol.RegisterPortForwardResponse{}, func() protocol.RegisterPortForwardResponse {
		return h.finishRemoteForward(p, pf, req, runner, agentProfile)
	}
}

// finishRemoteForward has the runner set up its end and waits for the result.
func (h *TaskHandler) finishRemoteForward(p gate.Permit[gate.Condition], pf *portForward, req *protocol.RegisterPortForwardRequest, runner RunnerEntry, agentProfile string) protocol.RegisterPortForwardResponse {
	fid, ctrl := pf.forwardID, pf.control
	errResp := func(s protocol.OpenPortForwardStatus) protocol.RegisterPortForwardResponse {
		return protocol.RegisterPortForwardResponse{Status: s}
	}
	// Register the pending bind channel BEFORE sending, so a fast runner reply
	// isn't missed.
	resultCh := h.pforwards().addPending(fid)
	defer h.pforwards().removePending(fid)

	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_OpenPortForward}
	body := protocol.RunnerOpenPortForwardRequest{
		TaskId:    req.TaskId,
		Direction: req.Direction,
		// Carried through, because it decides WHICH listener the runner opens:
		// a udp -R binds a datagram socket and announces flows by their first
		// packet, where a tcp -R accepts and names a stream per connection.
		Protocol:  req.Protocol,
		BindPort:  req.BindPort,
		ForwardId: fid,
	}
	body.SetHost(pf.host)
	body.SetAgentProfile([]byte(agentProfile))
	body.SetBindAddr(req.BindAddr)
	if pf.link != nil {
		body.SetLink(*pf.link) // Protocol is ip, set above
	}
	rreq.SetOpenPortForward(body)
	if err := sendRunnerRequest(runner.Conn, &rreq); err != nil {
		h.pforwards().remove(gate.RegisteredBy(p, fid), fid)
		_ = ctrl.CloseBoth()
		slog.Error("port_forward: send listen request to runner failed", "task_id", pf.taskIDHex, "err", err)
		return errResp(protocol.OpenPortForwardStatus_InternalError)
	}

	// Wait for the runner to report whether its setup worked, so the client
	// learns success/failure instead of a silent no-op (e.g. port already in
	// use, no CAP_NET_ADMIN).
	res := awaitSetup(resultCh)
	// A row no longer registered was torn down while setup was pending --
	// its runner connection ended (runner_gone) or someone killed it. An ok
	// answer then would hand the client a forward nobody holds.
	if res.ok && !h.forwardRegistered(gate.RegisteredBy(p, fid), fid) {
		res = setupResult{detail: "connection ended during setup"}
	}
	if !res.ok {
		h.pforwards().remove(gate.RegisteredBy(p, fid), fid)
		_ = ctrl.CloseBoth()
		// In case the runner DID set up but the result was slow/lost, tell it
		// to release its end so nothing is left behind.
		sendClosePortForward(runner.Conn, fid)
		status := protocol.OpenPortForwardStatus_BindFailed
		if req.Direction == protocol.PortForwardDirection_Link {
			status = protocol.OpenPortForwardStatus_LinkFailed
		}
		resp := errResp(status)
		resp.SetDetail([]byte("runner: " + res.detail))
		return resp
	}

	// Announced only once the listener is known to have bound: a registration
	// that fails its bind is removed again below, and a registered/closed pair
	// for something that never existed is noise a subscriber has to filter.
	pf.owner = gate.RegisteredBy(p, fid)
	h.emitForwardEvent(protocol.StatusEventKind_ForwardRegistered, pf)
	// Tear the forward down when the client closes the control stream.
	go h.watchRemoteForwardControl(pf)
	return protocol.RegisterPortForwardResponse{
		Status:    protocol.OpenPortForwardStatus_Ok,
		StreamId:  uint64(ctrl.ID()),
		ForwardId: fid,
	}
}

// remoteForwardBindTimeout bounds how long registration waits for the runner's
// setup result before giving up with BindFailed / LinkFailed / PlaceUnavailable.
const remoteForwardBindTimeout = 5 * time.Second

// handleForwardSetupResult delivers a runner's setup result to the
// registration goroutine blocked in awaitSetup.
func (h *TaskHandler) handleForwardSetupResult(report gate.RunnerForwardReport, msg *protocol.ForwardSetupResult) {
	pf, ok := h.pforwards().get(msg.ForwardId)
	if !ok || !report.CoversForward(forwardFacts(pf)) {
		return
	}
	h.pforwards().signalSetup(msg.ForwardId, msg.Ok(), string(msg.Detail))
}

// validForwardShape is the one home of the protocol x direction pairing rule:
// tcp and udp go either way, and ip goes only as a link, which nothing else
// does.
func validForwardShape(p protocol.ForwardProtocol, d protocol.PortForwardDirection) bool {
	switch p {
	case protocol.ForwardProtocol_Tcp, protocol.ForwardProtocol_Udp:
		return d == protocol.PortForwardDirection_Local || d == protocol.PortForwardDirection_Remote
	case protocol.ForwardProtocol_Ip:
		return d == protocol.PortForwardDirection_Link
	}
	return false
}

// sendClosePortForward best-effort tells a runner to stop a remote-forward listener.
func sendClosePortForward(rc ConnHandle, forwardID uint64) {
	if rc == nil {
		return
	}
	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_ClosePortForward}
	rreq.SetClosePortForward(protocol.ClosePortForwardRequest{ForwardId: forwardID})
	_ = sendRunnerRequest(rc, &rreq)
}

// closePortForwardRepeats is when a ClosePortForward is sent again for a forward
// whose bytes do not come through here. The message is one datagram on a udp
// runner, nothing answers it, and on direct the runner is the only one that can
// end the connection. A repeat for an id it no longer has does nothing.
var closePortForwardRepeats = []time.Duration{time.Second, 5 * time.Second, 30 * time.Second}

func repeatClosePortForward(rc ConnHandle, forwardID uint64) {
	for _, d := range closePortForwardRepeats {
		time.AfterFunc(d, func() { sendClosePortForward(rc, forwardID) })
	}
}

// handleRemoteForwardConn fires when a runner reports a new connection accepted
// on a remote-forward listener. It picks up the runner-created data stream,
// allocates a client-side stream, splices the two, and notifies the client over
// the control stream so it dials its local target and picks up the stream by id.
func (h *TaskHandler) handleRemoteForwardConn(runnerConn ConnHandle, report gate.RunnerForwardReport, msg *protocol.RemoteForwardConn) {
	pf, ok := h.pforwards().get(msg.ForwardId)
	if !ok {
		return // registration gone; the runner stream will EOF and clean up
	}
	// Only the forward the runner's report was checked against (I9, B2).
	if !report.CoversForward(forwardFacts(pf)) || !pf.readHere() {
		return
	}
	runnerStream := peer.WaitForBidirectionalStream(context.Background(), runnerConn, trsf.StreamID(msg.StreamId))
	if runnerStream == nil {
		slog.Info("port_forward: runner data stream not visible", "fwd", msg.ForwardId, "runner_stream", msg.StreamId)
		return
	}
	clientStream := pf.clientCxn.CreateBidirectionalStream()
	if clientStream == nil {
		_ = runnerStream.CloseBoth()
		return
	}
	var ev protocol.PortForwardEvent
	ev.Kind = protocol.PortForwardEventKind_ConnNotify
	ev.SetConnNotify(protocol.RemoteForwardConnNotify{StreamId: uint64(clientStream.ID())})
	nb, err := ev.Append(nil)
	if err != nil {
		_ = clientStream.CloseBoth()
		_ = runnerStream.CloseBoth()
		return
	}
	if err := pf.control.AppendData(false, nb); err != nil {
		_ = clientStream.CloseBoth()
		_ = runnerStream.CloseBoth()
		return
	}
	connSeq := pf.openConn()
	pf.tapConnOpen(connSeq, pf.targetHost, pf.targetPort)
	go spliceBidiCounted(clientStream, runnerStream, pf.taskIDHex, pf, connSeq)
}

// pushPortForwardClosed tells the client to stop this forward. Sent as an
// explicit record — never as a bare stream close — so the client can tell
// "killed" apart from "the server went away" (which arrives as EOF).
func pushPortForwardClosed(pf *portForward, reason protocol.PortForwardCloseReason, detail string) {
	if pf == nil || pf.control == nil {
		return
	}
	var ev protocol.PortForwardEvent
	ev.Kind = protocol.PortForwardEventKind_Closed
	closed := protocol.PortForwardClosed{Reason: reason}
	closed.SetDetail([]byte(detail))
	ev.SetClosed(closed)
	b, err := ev.Append(nil)
	if err != nil {
		slog.Error("port_forward: encode closed event", "fwd", pf.forwardID, "err", err)
		return
	}
	if werr := pf.control.AppendData(false, b); werr != nil {
		slog.Info("port_forward: closed event not delivered", "fwd", pf.forwardID, "err", werr)
		// The registration is already removed by the caller by this point,
		// so a client that never saw the closed record would otherwise keep
		// forwarding through a forward the server no longer knows about.
		// CloseBoth at least gives it EOF so it tears down instead of
		// hanging forever.
		_ = pf.control.CloseBoth()
	}
}

// watchRemoteForwardControl tears the forward down when the client closes the
// control stream. The client never writes on it, so any read returning EOF or
// error means the client is gone: drop the registration and tell the runner to
// stop listening (no orphan listener left behind). Runs for both directions;
// for a local forward the runner was never contacted, so sendClosePortForward
// is only reached (and meaningful) for a remote registration.
func (h *TaskHandler) watchRemoteForwardControl(pf *portForward) {
	for {
		_, eof, err := pf.control.ReadDirect(4096)
		if eof || err != nil {
			break
		}
	}
	// notify=false: the client's own control stream just EOF'd (that's why
	// we're here), so it already knows it hung up — pushing a `closed`
	// record onto a stream the client has already walked away from would be
	// a no-op at best. The reason argument is unused on this path.
	h.teardownPortForward(pf.owner, pf, protocol.PortForwardCloseReason_Killed, "", false)
}

// sendUDPForwardInstruction tells the runner which target a udp forward dials.
//
// Sent once per registration rather than per connection, which is the whole
// shape difference between udp and tcp here: stream_id is 0 because there is no
// stream, and the runner keeps the target until a ClosePortForward arrives.
func (h *TaskHandler) sendUDPForwardInstruction(pf *portForward, req *protocol.RegisterPortForwardRequest, runner RunnerEntry, agentProfile string) error {
	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_OpenPortForward}
	body := protocol.RunnerOpenPortForwardRequest{
		TaskId:     req.TaskId,
		StreamId:   0,
		Direction:  protocol.PortForwardDirection_Local,
		Protocol:   protocol.ForwardProtocol_Udp,
		RemotePort: req.TargetPort,
		ForwardId:  pf.forwardID,
	}
	body.SetHost(pf.host)
	body.SetAgentProfile([]byte(agentProfile))
	body.SetRemoteHost(req.TargetHost)
	rreq.SetOpenPortForward(body)
	return sendRunnerRequest(runner.Conn, &rreq)
}
