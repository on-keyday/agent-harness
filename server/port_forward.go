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
// handleRegisterPortForward instead.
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
	pf, ok := h.forwardForOpen(p, req.ForwardId)
	if !ok {
		return errResp(protocol.OpenPortForwardStatus_NoSuchForward)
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

// handleRegisterPortForward registers one forward and returns its id plus the
// server-created control stream. Local registrations never contact the runner:
// the listener is already bound client-side, so only task liveness is checked.
func (h *TaskHandler) handleRegisterPortForward(p gate.Permit[gate.Condition], conn ConnHandle, req *protocol.RegisterPortForwardRequest, cid objproto.ConnectionID) protocol.RegisterPortForwardResponse {
	errResp := func(s protocol.OpenPortForwardStatus) protocol.RegisterPortForwardResponse {
		return protocol.RegisterPortForwardResponse{Status: s}
	}
	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])
	if !p.Covers(taskIDHex, uint64(protocol.TaskControlKind_RegisterPortForward)) {
		return errResp(protocol.OpenPortForwardStatus_NoSuchTask)
	}
	task, ok := taskFor(h, p)
	if !ok || (task.Status != protocol.TaskStatus_Running && task.Status != protocol.TaskStatus_Detached) {
		return errResp(protocol.OpenPortForwardStatus_NoSuchTask)
	}
	if conn == nil {
		slog.Error("port_forward: nil client conn (programmer error)")
		return errResp(protocol.OpenPortForwardStatus_InternalError)
	}
	// A route the schema accepts but no handler implements is REFUSED, never
	// quietly downgraded to one that works. Naming forwarded or direct is a
	// request for THIS PROCESS not to read the bytes, so substituting splice
	// would hand over exactly what was withheld — DataPlaneRoute's own comment
	// makes that the rule for file transfer and it is no different here. The
	// same refusal covers a protocol x route cell the schema carries and no
	// handler has landed yet, so a caller learns instead of getting a forward
	// that silently took another path.
	if req.Route != protocol.DataPlaneRoute_Splice {
		slog.Info("port_forward: route not implemented for port forwarding",
			"task_id", taskIDHex, "route", req.Route.String(), "protocol", req.Protocol.String())
		return errResp(protocol.OpenPortForwardStatus_RouteUnavailable)
	}
	pf := &portForward{
		direction:      req.Direction,
		taskIDHex:      taskIDHex,
		runnerID:       task.AssignedTo,
		clientCxn:      conn,
		clientCID:      cid,
		clientGen:      h.connGenFor(conn),
		run:            task.Run,
		clientKind:     h.lookupClientKind(cid),
		bindAddr:       string(req.BindAddr),
		bindPort:       req.BindPort,
		targetHost:     string(req.TargetHost),
		targetPort:     req.TargetPort,
		clientEndpoint: req.ClientEndpoint,
		protocolKind:   req.Protocol,
		route:          req.Route,
	}
	if !validForwardShape(req.Protocol, req.Direction) {
		slog.Warn("port_forward: protocol x direction pairing refused",
			"task_id", taskIDHex, "protocol", req.Protocol.String(), "direction", req.Direction)
		return errResp(protocol.OpenPortForwardStatus_InternalError)
	}
	if req.Protocol == protocol.ForwardProtocol_Ip {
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
			return resp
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
		return errResp(protocol.OpenPortForwardStatus_InternalError)
	}
	// remote and link both wait for the runner's setup: an -R for its bind, a
	// link for its tun. A link that did not wait would leave the client's tun
	// up and silent whenever the runner's could not be created.
	if req.Direction == protocol.PortForwardDirection_Remote || req.Direction == protocol.PortForwardDirection_Link {
		runner, ok := runnerOf(h, p, task)
		if !ok || runner.Conn == nil {
			return errResp(protocol.OpenPortForwardStatus_RunnerOffline)
		}
		return h.registerRemoteForward(p, pf, req, runner)
	}
	ctrl := conn.CreateBidirectionalStream()
	if ctrl == nil {
		return errResp(protocol.OpenPortForwardStatus_InternalError)
	}
	pf.control = ctrl
	// A udp -L needs the runner told NOW, because there is no per-connection
	// open to carry the target later: a flow begins when its first datagram
	// arrives, and by then the runner must already know where to send it.
	//
	// The runner is resolved, and the holder recorded, BEFORE the row is
	// published: runnerCID is read by other goroutines from the moment add
	// returns, and a holder written later is one DropRunnerStateForwards could
	// miss.
	var udpRunner RunnerEntry
	if req.Protocol == protocol.ForwardProtocol_Udp {
		r, ok := runnerOf(h, p, task)
		if !ok || r.Conn == nil {
			_ = ctrl.CloseBoth()
			return errResp(protocol.OpenPortForwardStatus_RunnerOffline)
		}
		udpRunner = r
		pf.runnerCID = r.Conn.ConnectionID().String()
	}
	fid := h.pforwards().add(pf)
	if req.Protocol == protocol.ForwardProtocol_Udp {
		if err := h.sendUDPForwardInstruction(pf, req, udpRunner); err != nil {
			h.pforwards().remove(gate.RegisteredBy(p, fid), fid)
			_ = ctrl.CloseBoth()
			slog.Error("udp forward: could not instruct the runner", "task_id", taskIDHex, "err", err)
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

// registerRemoteForward records the server-created control stream, asks the
// runner to set up its end -- open the listener for ssh -R, bring up the tun
// for an ip link -- waits for the answer, and returns the control stream id +
// assigned forwardId. For -R, per-connection data streams are created later in
// handleRemoteForwardConn when the runner reports an accepted connection.
func (h *TaskHandler) registerRemoteForward(p gate.Permit[gate.Condition], pf *portForward, req *protocol.RegisterPortForwardRequest, runner RunnerEntry) protocol.RegisterPortForwardResponse {
	errResp := func(s protocol.OpenPortForwardStatus) protocol.RegisterPortForwardResponse {
		return protocol.RegisterPortForwardResponse{Status: s}
	}
	// The server creates the control stream (matches the codebase pattern:
	// server creates, client picks up by id via WaitForBidirectionalStream).
	ctrl := pf.clientCxn.CreateBidirectionalStream()
	if ctrl == nil {
		return errResp(protocol.OpenPortForwardStatus_InternalError)
	}
	pf.control = ctrl
	// The connection asked is the one that will hold the runner-side state.
	// Recorded before the row is published, so DropRunnerStateForwards sees it
	// even if that connection ends while setup is pending.
	pf.runnerCID = runner.Conn.ConnectionID().String()
	fid := h.pforwards().add(pf)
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
	var res setupResult
	select {
	case res = <-resultCh:
	case <-time.After(remoteForwardBindTimeout):
		res.detail = "no answer within " + remoteForwardBindTimeout.String()
	}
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
// setup result before giving up with BindFailed / LinkFailed.
const remoteForwardBindTimeout = 5 * time.Second

// handleForwardSetupResult delivers a runner's setup result to the
// registration goroutine blocked in registerRemoteForward.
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
	if !report.CoversForward(forwardFacts(pf)) {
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
func (h *TaskHandler) sendUDPForwardInstruction(pf *portForward, req *protocol.RegisterPortForwardRequest, runner RunnerEntry) error {
	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_OpenPortForward}
	body := protocol.RunnerOpenPortForwardRequest{
		TaskId:     req.TaskId,
		StreamId:   0,
		Direction:  protocol.PortForwardDirection_Local,
		Protocol:   protocol.ForwardProtocol_Udp,
		RemotePort: req.TargetPort,
		ForwardId:  pf.forwardID,
	}
	body.SetRemoteHost(req.TargetHost)
	rreq.SetOpenPortForward(body)
	return sendRunnerRequest(runner.Conn, &rreq)
}
