package server

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// handleOpenFileTransfer fans the client's request out to the assigned
// runner and bridges the two trsf bidi streams. The actual file I/O
// happens entirely on the runner end; this function is a routing primitive.
//
// Status codes only cover what the server can determine without consulting
// the runner (no_such_task, runner_offline, internal_error). File-level
// errors (path_invalid, not_found, already_exists, io_error) arrive in-band
// via the FileTransferAck written by the runner over the spliced stream.
func (h *TaskHandler) handleOpenFileTransfer(conn ConnHandle, target gate.TaskPermit, req *protocol.OpenFileTransferRequest) protocol.OpenFileTransferResponse {
	errResp := func(s protocol.OpenFileTransferStatus) protocol.OpenFileTransferResponse {
		return protocol.OpenFileTransferResponse{Status: s}
	}
	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])
	task, ok := taskFor(h, target)
	// Detached is a non-terminal state for detachable interactive tasks
	// (the TUI/CLI client disconnected but the runner-side worktree is
	// still reachable). File ops must remain available so the user can
	// pull/push/ls without first re-attaching.
	if !ok || (task.Status != protocol.TaskStatus_Running && task.Status != protocol.TaskStatus_Detached) {
		return errResp(protocol.OpenFileTransferStatus_NoSuchTask)
	}
	runner, answer := fileTransferRunner(h, target, task, req.Direction)
	switch answer {
	case ReadOffline:
		return errResp(protocol.OpenFileTransferStatus_RunnerOffline)
	case ReadAmbiguous:
		return errResp(protocol.OpenFileTransferStatus_RunnerAmbiguous)
	}
	if conn == nil {
		slog.Error("file_transfer: nil client conn (programmer error)")
		return errResp(protocol.OpenFileTransferStatus_InternalError)
	}
	out, err := h.openDataPlane(conn, &runner,
		protocol.TaskControlKind_OpenFileTransfer, req.Direction, req.TaskId, req.Route, req.DirectOffer())
	if err != nil {
		slog.Warn("file_transfer: requested route unavailable", "task_id", taskIDHex, "err", err)
		resp := errResp(protocol.OpenFileTransferStatus_RouteUnavailable)
		resp.Routes = h.otherRoutes(conn, &runner, req.Route, false)
		return resp
	}
	if out != nil {
		return protocol.OpenFileTransferResponse{
			Status:     protocol.OpenFileTransferStatus_Ok,
			GrantId:    out.GrantID,
			SlotId:     out.Slot,
			Mtu:        out.MTU,
			RunnerCid:  out.DialAt,
			AnsweredBy: answeredBy(answer, runner),
			Direct:     out.Direct,
		}
	}

	clientStream := conn.CreateBidirectionalStream()
	if clientStream == nil {
		return errResp(protocol.OpenFileTransferStatus_InternalError)
	}
	runnerStream := runner.Conn.CreateBidirectionalStream()
	if runnerStream == nil {
		_ = clientStream.CloseBoth()
		return errResp(protocol.OpenFileTransferStatus_InternalError)
	}

	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_OpenFileTransfer}
	body := protocol.RunnerOpenFileTransferRequest{
		TaskId:       req.TaskId,
		StreamId:     uint64(runnerStream.ID()),
		Direction:    req.Direction,
		ExpectedSize: req.ExpectedSize,
		// The relay rebuilds the request field by field, so a field left out
		// here reaches the runner as zero and the range is silently ignored —
		// no error anywhere, just the whole file.
		Offset: req.Offset,
		Length: req.Length,
	}
	body.SetRelPath(req.RelPath)
	body.SetForce(req.Force())
	body.SetMkdirParents(req.MkdirParents())
	rreq.SetOpenFileTransfer(body)
	if err := sendRunnerRequest(runner.Conn, &rreq); err != nil {
		_ = clientStream.CloseBoth()
		_ = runnerStream.CloseBoth()
		slog.Error("file_transfer: send to runner failed", "task_id", taskIDHex, "err", err)
		return errResp(protocol.OpenFileTransferStatus_InternalError)
	}
	go spliceBidiHalfClose(clientStream, runnerStream, taskIDHex)
	return protocol.OpenFileTransferResponse{
		Status:     protocol.OpenFileTransferStatus_Ok,
		StreamId:   uint64(clientStream.ID()),
		AnsweredBy: answeredBy(answer, runner),
	}
}

// fileTransferRunner is the runner a file transfer in dir is sent to: for a
// direction that only reads the worktree, readRunnerOf's (the task's runner,
// or the one on its host once it restarted); for every other direction the
// task's own runner or none, since a write on another runner would land in
// a worktree that runner's agents may hold.
func fileTransferRunner(h *TaskHandler, target gate.TaskPermit, task TaskEntry, dir protocol.FileTransferDirection) (RunnerEntry, ReadAnswer) {
	if fileDirectionReads(dir) {
		return readRunnerOf(h, target, task)
	}
	runner, ok := runnerOf(h, target, task)
	if !ok || runner.Conn == nil {
		return RunnerEntry{}, ReadOffline
	}
	return runner, ReadOwn
}

// fileDirectionReads reports whether a transfer in d only reads the
// worktree. A direction this switch does not name writes, so one added later
// is never routed to another runner by default.
func fileDirectionReads(d protocol.FileTransferDirection) bool {
	switch d {
	case protocol.FileTransferDirection_Pull, protocol.FileTransferDirection_DirPull:
		return true
	}
	return false
}

// handleListFiles is identical in shape to handleOpenFileTransfer but uses
// the list_files RunnerRequest variant. The two are kept separate (rather
// than parameterized) because the request/response brgen types differ.
func (h *TaskHandler) handleListFiles(conn ConnHandle, target gate.TaskPermit, req *protocol.ListFilesRequest) protocol.ListFilesResponse {
	errResp := func(s protocol.ListFilesStatus) protocol.ListFilesResponse {
		return protocol.ListFilesResponse{Status: s}
	}
	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])
	task, ok := taskFor(h, target)
	// Detached is a non-terminal state for detachable interactive tasks
	// (the TUI/CLI client disconnected but the runner-side worktree is
	// still reachable). File ops must remain available so the user can
	// pull/push/ls without first re-attaching. See handleOpenFileTransfer.
	if !ok || (task.Status != protocol.TaskStatus_Running && task.Status != protocol.TaskStatus_Detached) {
		return errResp(protocol.ListFilesStatus_NoSuchTask)
	}
	// A listing only reads: the task's runner, or the one on its host.
	runner, answer := readRunnerOf(h, target, task)
	switch answer {
	case ReadOffline:
		return errResp(protocol.ListFilesStatus_RunnerOffline)
	case ReadAmbiguous:
		return errResp(protocol.ListFilesStatus_RunnerAmbiguous)
	}
	if conn == nil {
		slog.Error("list_files: nil client conn (programmer error)")
		return errResp(protocol.ListFilesStatus_InternalError)
	}
	out, err := h.openDataPlane(conn, &runner,
		protocol.TaskControlKind_ListFiles, 0, req.TaskId, req.Route, req.DirectOffer())
	if err != nil {
		slog.Warn("list_files: requested route unavailable", "task_id", taskIDHex, "err", err)
		resp := errResp(protocol.ListFilesStatus_RouteUnavailable)
		resp.Routes = h.otherRoutes(conn, &runner, req.Route, false)
		return resp
	}
	if out != nil {
		return protocol.ListFilesResponse{
			Status:     protocol.ListFilesStatus_Ok,
			GrantId:    out.GrantID,
			SlotId:     out.Slot,
			Mtu:        out.MTU,
			RunnerCid:  out.DialAt,
			AnsweredBy: answeredBy(answer, runner),
			Direct:     out.Direct,
		}
	}

	clientStream := conn.CreateBidirectionalStream()
	if clientStream == nil {
		return errResp(protocol.ListFilesStatus_InternalError)
	}
	runnerStream := runner.Conn.CreateBidirectionalStream()
	if runnerStream == nil {
		_ = clientStream.CloseBoth()
		return errResp(protocol.ListFilesStatus_InternalError)
	}

	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_ListFiles}
	body := protocol.RunnerListFilesRequest{
		TaskId:   req.TaskId,
		StreamId: uint64(runnerStream.ID()),
	}
	body.SetRelPath(req.RelPath)
	rreq.SetListFiles(body)
	if err := sendRunnerRequest(runner.Conn, &rreq); err != nil {
		_ = clientStream.CloseBoth()
		_ = runnerStream.CloseBoth()
		slog.Error("list_files: send to runner failed", "task_id", taskIDHex, "err", err)
		return errResp(protocol.ListFilesStatus_InternalError)
	}
	go spliceBidiHalfClose(clientStream, runnerStream, taskIDHex)
	return protocol.ListFilesResponse{
		Status:     protocol.ListFilesStatus_Ok,
		StreamId:   uint64(clientStream.ID()),
		AnsweredBy: answeredBy(answer, runner),
	}
}

// dataPlaneOutcome is what a non-splice route produced: the credential, the
// connection id the bytes will cross at, and where the client is to dial.
type dataPlaneOutcome struct {
	GrantID [16]uint8
	Slot    uint16
	// DialAt is zero for forwarded -- the client dials the server's own address
	// at Slot and the server relays. It names the runner for direct, which is
	// legal only because the runner has been punched toward this client.
	DialAt protocol.ConnID
	MTU    uint16
	// Direct is the runner's half of the attempt the request offered; DialAt
	// is then zero, since the client dials where a check was answered from.
	Direct protocol.DirectAnswer
}

// openDataPlane sets up the route the request NAMED.
//
//	(nil, nil)  splice: the caller does what it always did
//	(out, nil)  the named route is up
//	(nil, err)  the named route cannot be taken here, splice included when the
//	            runner's setting refuses it
//
// The third case is answered with route_unavailable, never by quietly splicing.
// A caller that named forwarded or direct asked for the server not to read
// these bytes; substituting the splice would hand over exactly what was
// withheld, and would do it silently. Retrying on another route is the caller's
// decision to make, which it cannot make if it is not told.
//
// This is the shape the earlier version got wrong: it collapsed "the route is
// not wanted" and "the route is not possible" into one false, so a transport
// mismatch, an absent endpoint and a runner refusal all came out as a splice
// nobody asked for.
func (h *TaskHandler) openDataPlane(
	conn ConnHandle,
	runner *RunnerEntry,
	kind protocol.TaskControlKind,
	dir protocol.FileTransferDirection,
	taskID protocol.TaskID,
	route protocol.DataPlaneRoute,
	offer *protocol.DirectOffer,
) (*dataPlaneOutcome, error) {
	if runner != nil && runner.DataRoutes.Refuses(route) {
		return nil, fmt.Errorf("route %v: %w", route, errRouteSetting)
	}
	if route == protocol.DataPlaneRoute_Splice {
		return nil, nil
	}
	return h.setupRoute(conn, runner, mintGrant(kind, dir, taskID, dataPlaneGrantTTL), route, offer)
}

// errRouteSetting: the runner's file_and_forward_routes refuses the route.
var errRouteSetting = errors.New("the runner's file_and_forward_routes setting refuses it")

// otherRoutes says which routes this client and runner could take instead of
// the refused one, for a route_unavailable (protocol.DataRoutes). forward is a
// port forward, which a runner from before the setting carries only spliced.
func (h *TaskHandler) otherRoutes(conn ConnHandle, runner *RunnerEntry, refused protocol.DataPlaneRoute, forward bool) protocol.DataRoutes {
	var d protocol.DataRoutes
	if runner == nil {
		return d
	}
	d.SetBySetting(runner.DataRoutes.Refuses(refused))
	d.SetSpliceOk(refused != protocol.DataPlaneRoute_Splice && !runner.DataRoutes.RefuseSplice)
	if conn == nil || runner.Conn == nil || h.SetupDataPlane == nil || (forward && !runner.DataRoutesKnown) {
		return d
	}
	client, rc := conn.ConnectionID(), runner.Conn.ConnectionID()
	d.SetForwardedOk(refused != protocol.DataPlaneRoute_Forwarded && dataPlaneRoute(client, rc))
	d.SetDirectOk(refused != protocol.DataPlaneRoute_Direct && (runner.DirectSocket && !isBrowser(h.lookupCaller(client)) || directRefusal(client, runner) == "") && !runner.DataRoutes.RefuseDirect)
	return d
}

// setupRoute pushes grant to the runner and opens the path route names,
// forwarded or direct; offer is a direct request's half of an attempt, nil from
// a client from before it.
func (h *TaskHandler) setupRoute(conn ConnHandle, runner *RunnerEntry, grant protocol.DataPlaneGrant, route protocol.DataPlaneRoute, offer *protocol.DirectOffer) (*dataPlaneOutcome, error) {
	if h.SetupDataPlane == nil {
		return nil, fmt.Errorf("route %v: this server has no data-plane endpoint", route)
	}
	if runner == nil || runner.Conn == nil {
		return nil, fmt.Errorf("route %v: runner offline", route)
	}
	clientCID := conn.ConnectionID()
	rc := runner.Conn.ConnectionID()
	if !dataPlaneRoute(clientCID, rc) {
		return nil, fmt.Errorf("route %v: one end has no transport (client=%q runner=%q)",
			route, clientCID.Transport, rc.Transport)
	}
	path := directPath{direct: route == protocol.DataPlaneRoute_Direct}
	if offer != nil {
		if !path.direct {
			return nil, fmt.Errorf("route %v: a direct offer came with it", route)
		}
		if err := h.takeAttempt(conn, offer, runner); err != nil {
			return nil, fmt.Errorf("route direct: %w", err)
		}
		path.offer = offer
	} else if path.direct {
		// Naming a transport pair that cannot dial is the common way to ask for
		// direct by mistake -- a browser, or a ws client against a udp runner --
		// so say which pair rather than just refusing.
		if why := directRefusal(clientCID, runner); why != "" {
			return nil, fmt.Errorf("route direct: %s", why)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), dataPlaneSetupTimeout)
	defer cancel()
	// The grant outlives this request by up to its TTL, so it is remembered
	// under who asked as well as under its target: the requester's authority
	// ending (a narrowing caps change, a credential's revoke, expiry or re-key)
	// must withdraw what it minted.
	slot, answer, err := h.SetupDataPlane(ctx, clientCID, runner, grant, path, h.principalHex(clientCID))
	if err != nil {
		return nil, fmt.Errorf("route %v: %w", route, err)
	}
	out := &dataPlaneOutcome{GrantID: grant.GrantId, Slot: slot}
	if answer != nil {
		out.Direct = *answer
		return out, nil
	}
	out.MTU = dataPlaneMTU(clientCID, runner)
	if path.direct {
		out.DialAt = protocol.ConnIDFromObjproto(rc)
	}
	return out, nil
}

// isBrowser: the caller is the WebUI, which has no udp socket.
func isBrowser(c protocol.Caller) bool { return c.Surface == protocol.ClientSurface_Webui }

// dataPlaneSetupTimeout bounds the runner round trip in openDataPlane. Short
// because exceeding it is now an answer the caller acts on, not a silent
// downgrade it never learns about.
const dataPlaneSetupTimeout = 5 * time.Second
