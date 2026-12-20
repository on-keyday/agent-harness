package gate

import (
	"bytes"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// recConn records what the gate sends and which requests it discarded, and
// in what order (events: "discard", "send").
type recConn struct {
	sent      [][]byte
	discarded int
	events    []string
}

func (c *recConn) SendMessage(b []byte) (int, uint64, error) {
	c.events = append(c.events, "send")
	c.sent = append(c.sent, append([]byte(nil), b...))
	return len(b), 0, nil
}

func (c *recConn) only(t *testing.T) protocol.TaskControlResponse {
	t.Helper()
	if len(c.sent) != 1 {
		t.Fatalf("%d messages sent, want 1", len(c.sent))
	}
	b := c.sent[0]
	if b[0] != byte(appwire.AppKind_TaskControl) {
		t.Fatalf("app kind %d", b[0])
	}
	var r protocol.TaskControlResponse
	if err := r.DecodeExact(b[1:]); err != nil {
		t.Fatal(err)
	}
	return r
}

// discardInto discards synchronously, then runs done (the server's hook does
// it off the receive loop when the request names a stream).
func discardInto(c *recConn, _ *protocol.TaskControlRequest, done func()) {
	c.discarded++
	c.events = append(c.events, "discard")
	if done != nil {
		done()
	}
}

type testRoutes = map[protocol.TaskControlKind]Route[*recConn]

// handled records whether a route's Handle ran.
type handled struct{ ran bool }

func (h *handled) handle(*Call[*recConn]) { h.ran = true }

func cancelReq(id protocol.TaskID) *protocol.TaskControlRequest {
	r := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Cancel, RequestId: 7}}
	r.SetCancel(protocol.CancelTask{TaskId: id})
	return r
}

func cancelRoute(h *handled) Route[*recConn] {
	return Route[*recConn]{
		Target: TaskTarget(func(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
			if b := r.Cancel(); b != nil {
				return b.TaskId, true
			}
			return protocol.TaskID{}, false
		}),
		OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
			resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_Cancel}
			resp.SetCancel(protocol.CancelStatus{Status: protocol.CancelResult_NoSuchTask})
			return resp
		},
		Handle: h.handle,
	}
}

func withCaps(f *fakeFacts, id protocol.TaskID, caps protocol.Capability) {
	t := f.tasks[hexOf(id)]
	t.rec.Grant.Caps = caps
	f.tasks[hexOf(id)] = t
}

func serve(f Facts, routes testRoutes, id Identity, req *protocol.TaskControlRequest) *recConn {
	c := &recConn{}
	NewRouter(f, routes, discardInto).Serve(c, id, req)
	return c
}

func TestUnroutedKindIsDroppedSilently(t *testing.T) {
	f, _, c, _, _ := family()
	conn := serve(f, testRoutes{}, TaskIdentity(c, noKey), cancelReq(c))
	if len(conn.sent) != 0 || conn.discarded != 0 {
		t.Fatalf("sent %d, discarded %d", len(conn.sent), conn.discarded)
	}
}

func TestMissingCentralBitIsDeniedWithItsReport(t *testing.T) {
	f, _, c, _, _ := family()
	withCaps(f, c, protocol.Capability_FileRead)
	h := &handled{}
	conn := serve(f, testRoutes{protocol.TaskControlKind_Cancel: cancelRoute(h)}, TaskIdentity(c, noKey), cancelReq(c))
	r := conn.only(t)
	pd := r.PermissionDenied()
	if r.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil || r.RequestId != 7 ||
		pd.RequestedKind != protocol.TaskControlKind_Cancel || pd.RequiredCap != protocol.Capability_Cancel {
		t.Fatalf("%+v", r)
	}
	if h.ran || conn.discarded != 1 {
		t.Fatalf("ran=%v discarded=%d", h.ran, conn.discarded)
	}
}

// exec kill names no clause's bit in a refusal: a missing exec_run answers
// not_found, so the refusal cannot confirm an exec exists (Report 0).
func TestReportZeroClauseAnswersOutOfReach(t *testing.T) {
	f, _, c, _, _ := family()
	withCaps(f, c, protocol.Capability_Cancel)
	h := &handled{}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ExecRunKill, RequestId: 9}}
	req.SetExecRunKill(protocol.ExecRunKillRequest{ExecId: 3})
	routes := testRoutes{protocol.TaskControlKind_ExecRunKill: {
		Target: Lookup(),
		OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
			resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ExecRunKill}
			resp.SetExecRunKill(protocol.ExecRunKillResponse{Status: protocol.ExecRunStatus_NotFound})
			return resp
		},
		Handle: h.handle,
	}}
	r := serve(f, routes, TaskIdentity(c, noKey), req).only(t)
	if r.Kind != protocol.TaskControlKind_ExecRunKill || r.RequestId != 9 || r.ExecRunKill().Status != protocol.ExecRunStatus_NotFound || h.ran {
		t.Fatalf("%+v ran=%v", r, h.ran)
	}
}

func openReq(attached, record bool) *protocol.TaskControlRequest {
	var oi protocol.OpenInteractiveRequest
	oi.SetDetached(!attached)
	if record {
		var ext protocol.OpenInteractiveExt
		ext.SetRecordSet(true)
		ext.SetRecord(true)
		oi.SetExtPresent(true)
		oi.SetExt(ext)
	}
	r := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenInteractive}}
	r.SetOpenInteractive(oi)
	return r
}

func TestDeferredClauseIsLeftToTheHandler(t *testing.T) {
	f, _, c, _, _ := family()
	withCaps(f, c, protocol.Capability_Spawn)
	h := &handled{}
	routes := testRoutes{protocol.TaskControlKind_OpenInteractive: {
		Target: Lookup(), Handle: h.handle,
		Deferred: []authority.ClauseID{authority.ClauseControlSeat, authority.ClauseRecordOn},
	}}
	conn := serve(f, routes, TaskIdentity(c, noKey), openReq(true, true))
	if !h.ran || len(conn.sent) != 0 {
		t.Fatalf("ran=%v sent=%d", h.ran, len(conn.sent))
	}
	// Without the deferral the control seat is the gate's.
	routes[protocol.TaskControlKind_OpenInteractive] = Route[*recConn]{Target: Lookup(), Handle: h.handle,
		Deferred: []authority.ClauseID{authority.ClauseRecordOn}}
	h.ran = false
	r := serve(f, routes, TaskIdentity(c, noKey), openReq(true, true)).only(t)
	if h.ran || r.PermissionDenied() == nil || r.PermissionDenied().RequiredCap != authority.AttachModeCap(protocol.AttachMode_Control) {
		t.Fatalf("%+v ran=%v", r, h.ran)
	}
}

func awaitReq(kind protocol.TaskControlKind, id protocol.TaskID, sink protocol.AwaitSink) *protocol.TaskControlRequest {
	r := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: kind}}
	if kind == protocol.TaskControlKind_AwaitIdle {
		r.SetAwaitIdle(protocol.AwaitIdleRequest{TaskId: id, Sink: sink})
	} else {
		r.SetAwaitProgress(protocol.AwaitProgressRequest{TaskId: id, Sink: sink})
	}
	return r
}

func awaitRoute(h *handled, spec func(TaskOf) TargetSpec) Route[*recConn] {
	return Route[*recConn]{
		Target: spec(func(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
			if b := r.AwaitIdle(); b != nil {
				return b.TaskId, true
			}
			if b := r.AwaitProgress(); b != nil {
				return b.TaskId, true
			}
			return protocol.TaskID{}, false
		}),
		OutOfReach: func(r *protocol.TaskControlRequest) protocol.TaskControlResponse {
			resp := protocol.TaskControlResponse{Kind: r.Header.Kind}
			if r.Header.Kind == protocol.TaskControlKind_AwaitIdle {
				resp.SetAwaitIdle(protocol.AwaitIdleResponse{Status: protocol.AwaitIdleStatus_NotFound})
			} else {
				resp.SetAwaitProgress(protocol.AwaitProgressResponse{Status: protocol.AwaitProgressStatus_NotFound})
			}
			return resp
		},
		Handle: h.handle,
	}
}

// Visibility comes first: a missing bit about a task the caller cannot see
// would say the task exists.
func TestVisibilityPrecedesClauses(t *testing.T) {
	f, _, c, _, u := family()
	withCaps(f, c, protocol.Capability_None)
	h := &handled{}
	routes := testRoutes{protocol.TaskControlKind_AwaitIdle: awaitRoute(h, VisibleTarget)}
	r := serve(f, routes, TaskIdentity(c, noKey), awaitReq(protocol.TaskControlKind_AwaitIdle, u, protocol.AwaitSink_Notify)).only(t)
	if r.Kind != protocol.TaskControlKind_AwaitIdle || h.ran {
		t.Fatalf("invisible target: %+v ran=%v, want out of reach", r, h.ran)
	}
	r = serve(f, routes, TaskIdentity(c, noKey), awaitReq(protocol.TaskControlKind_AwaitIdle, c, protocol.AwaitSink_Notify)).only(t)
	if r.PermissionDenied() == nil || r.PermissionDenied().RequiredCap != protocol.Capability_Notify {
		t.Fatalf("visible target without notify: %+v", r)
	}
}

func TestVisibleExistingTargetRefusesAMissingTask(t *testing.T) {
	f, _, c, _, _ := family()
	ghost := protocol.TaskID{Id: [16]byte{99}}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, VisIDs: []string{hexOf(ghost)}})
	h := &handled{}
	routes := testRoutes{protocol.TaskControlKind_AwaitProgress: awaitRoute(h, VisibleExistingTarget)}
	r := serve(f, routes, TaskIdentity(c, noKey), awaitReq(protocol.TaskControlKind_AwaitProgress, ghost, protocol.AwaitSink_Reply)).only(t)
	if r.Kind != protocol.TaskControlKind_AwaitProgress || h.ran {
		t.Fatalf("%+v ran=%v", r, h.ran)
	}
	routes[protocol.TaskControlKind_AwaitProgress] = awaitRoute(h, VisibleTarget)
	serve(f, routes, TaskIdentity(c, noKey), awaitReq(protocol.TaskControlKind_AwaitProgress, ghost, protocol.AwaitSink_Reply))
	if !h.ran {
		t.Fatal("VisibleTarget asked for existence")
	}
}

func TestClausesPrecedeTaskScope(t *testing.T) {
	f, _, c, _, u := family()
	h := &handled{}
	routes := testRoutes{protocol.TaskControlKind_Cancel: cancelRoute(h)}
	withCaps(f, c, protocol.Capability_FileRead)
	if r := serve(f, routes, TaskIdentity(c, noKey), cancelReq(u)).only(t); r.PermissionDenied() == nil {
		t.Fatalf("no bit, out of scope: %+v, want permission_denied", r)
	}
	withCaps(f, c, protocol.Capability_Cancel)
	r := serve(f, routes, TaskIdentity(c, noKey), cancelReq(u)).only(t)
	if r.Kind != protocol.TaskControlKind_Cancel || r.Cancel().Status != protocol.CancelResult_NoSuchTask || r.RequestId != 7 || h.ran {
		t.Fatalf("bit held, out of scope: %+v ran=%v", r, h.ran)
	}
	serve(f, routes, TaskIdentity(c, noKey), cancelReq(c))
	if !h.ran {
		t.Fatal("in scope: handler did not run")
	}
}

func forwardRoute(h *handled, spec func(TaskOf) TargetSpec) Route[*recConn] {
	return Route[*recConn]{
		Target: spec(func(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
			if b := r.OpenPortForward(); b != nil {
				return b.TaskId, true
			}
			return protocol.TaskID{}, false
		}),
		OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
			resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_OpenPortForward}
			resp.SetOpenPortForward(protocol.OpenPortForwardResponse{Status: protocol.OpenPortForwardStatus_NoSuchTask})
			return resp
		},
		Handle: h.handle,
	}
}

func TestConditionedBitPassesOnlyConditionedTarget(t *testing.T) {
	f, _, c, _, _ := family()
	cond, err := authority.NewCondition(protocol.ConditionKind_PortRange, nil, []authority.PortSpan{{Lo: 1, Hi: 2}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_ForwardLocal, Base: protocol.ScopeBase_Subtree, Cond: cond}}})
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenPortForward}}
	req.SetOpenPortForward(protocol.OpenPortForwardRequest{TaskId: c})
	h := &handled{}
	serve(f, testRoutes{protocol.TaskControlKind_OpenPortForward: forwardRoute(h, TaskTarget)}, TaskIdentity(c, noKey), req)
	if h.ran {
		t.Fatal("TaskTarget passed a conditioned bit")
	}
	serve(f, testRoutes{protocol.TaskControlKind_OpenPortForward: forwardRoute(h, ConditionedTarget)}, TaskIdentity(c, noKey), req)
	if !h.ran {
		t.Fatal("ConditionedTarget refused a conditioned bit in reach")
	}
}

// ListFiles is satisfied by either file bit and scoped by the one held.
func TestListFilesScopesThroughTheHeldBit(t *testing.T) {
	f, _, c, _, u := family()
	withCaps(f, c, protocol.Capability_FileWrite)
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Global, Overrides: []authority.ScopeOverride{
		{Caps: protocol.Capability_FileWrite, Base: protocol.ScopeBase_None}}})
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ListFiles}}
	req.SetListFiles(protocol.ListFilesRequest{TaskId: u})
	h := &handled{}
	routes := testRoutes{protocol.TaskControlKind_ListFiles: {
		Target: TaskTarget(func(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
			if b := r.ListFiles(); b != nil {
				return b.TaskId, true
			}
			return protocol.TaskID{}, false
		}),
		OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
			resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ListFiles}
			resp.SetListFiles(protocol.ListFilesResponse{Status: protocol.ListFilesStatus_NoSuchTask})
			return resp
		},
		Handle: h.handle,
	}}
	if r := serve(f, routes, TaskIdentity(c, noKey), req).only(t); r.Kind != protocol.TaskControlKind_ListFiles || h.ran {
		t.Fatalf("%+v ran=%v", r, h.ran)
	}
}

func TestCallTargetIsTheAdmittedTask(t *testing.T) {
	f, _, c, _, _ := family()
	var got string
	rt := cancelRoute(&handled{})
	rt.Handle = func(call *Call[*recConn]) { got = call.Target() }
	serve(f, testRoutes{protocol.TaskControlKind_Cancel: rt}, TaskIdentity(c, noKey), cancelReq(c))
	if got != hexOf(c) {
		t.Fatalf("Target() = %q, want %q", got, hexOf(c))
	}
}

func TestNewRouterRefusesIncompleteRoutes(t *testing.T) {
	ok := func() Route[*recConn] { return cancelRoute(&handled{}) }
	cases := map[string]testRoutes{
		"nil handle": {protocol.TaskControlKind_Cancel: func() Route[*recConn] { r := ok(); r.Handle = nil; return r }()},
		"zero target": {protocol.TaskControlKind_Cancel: func() Route[*recConn] {
			r := ok()
			r.Target = TargetSpec{}
			return r
		}()},
		"task target without out of reach": {protocol.TaskControlKind_Cancel: func() Route[*recConn] {
			r := ok()
			r.OutOfReach = nil
			return r
		}()},
		"report-0 clause without out of reach": {protocol.TaskControlKind_ExecRunKill: {Target: Lookup(), Handle: (&handled{}).handle}},
		"deferred clause the kind never needs": {protocol.TaskControlKind_Cancel: func() Route[*recConn] {
			r := ok()
			r.Deferred = []authority.ClauseID{authority.ClauseRecordOn}
			return r
		}()},
		"retired kind": {protocol.TaskControlKind_RetiredSubmit: {Target: Own(), Handle: (&handled{}).handle}},
	}
	for name, routes := range cases {
		t.Run(name, func(t *testing.T) {
			var kind string
			for k := range routes {
				kind = k.String()
			}
			defer func() {
				r := recover()
				if r == nil {
					t.Fatal("no panic")
				}
				if msg, _ := r.(string); !strings.Contains(msg, kind) {
					t.Fatalf("panic %v does not name %s", r, kind)
				}
			}()
			NewRouter(newFakeFacts(), routes, discardInto)
		})
	}
}

func TestEncodeDeniedMatchesTodaysBytes(t *testing.T) {
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_PermissionDenied, RequestId: 42}
	resp.SetPermissionDenied(protocol.PermissionDeniedResponse{RequestedKind: protocol.TaskControlKind_HostLog, RequiredCap: protocol.Capability_HostLog,
		RecordedCap: protocol.Capability_HostLog})
	want := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	if got := EncodeDenied(protocol.TaskControlKind_HostLog, 42, protocol.Capability_HostLog, protocol.Capability_HostLog); !bytes.Equal(got, want) {
		t.Fatalf("got %x\nwant %x", got, want)
	}
}

func TestTaskOfReadsTheRoutesIDFunction(t *testing.T) {
	_, _, c, _, _ := family()
	spec := cancelRoute(&handled{}).Target
	if id, ok := spec.TaskOf(cancelReq(c)); !ok || id != c {
		t.Fatalf("TaskOf = %v, %v", id, ok)
	}
	if _, ok := Lookup().TaskOf(cancelReq(c)); ok {
		t.Fatal("a Lookup target names a task")
	}
}

// A central clause is refused before the body is read, as the dispatch switch
// refused it before its kinds' nil-body checks.
func TestClauseRefusalPrecedesAnAbsentBody(t *testing.T) {
	f, _, c, _, _ := family()
	withCaps(f, c, protocol.Capability_None)
	h := &handled{}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Cancel, RequestId: 3}}
	r := serve(f, testRoutes{protocol.TaskControlKind_Cancel: cancelRoute(h)}, TaskIdentity(c, noKey), req).only(t)
	if r.PermissionDenied() == nil || h.ran {
		t.Fatalf("%+v ran=%v, want permission_denied", r, h.ran)
	}
	withCaps(f, c, protocol.Capability_Cancel)
	if conn := serve(f, testRoutes{protocol.TaskControlKind_Cancel: cancelRoute(h)}, TaskIdentity(c, noKey), req); len(conn.sent) != 0 || h.ran {
		t.Fatalf("absent body with the bit: sent %d ran=%v, want dropped", len(conn.sent), h.ran)
	}
}

// An out-of-reach answer is sent once the request's payload streams are
// discarded: the exec open answered so before the gate existed, and a client
// reading the answer finds its body already refused. A permission_denied
// answer does not wait (the central gate never did).
func TestOutOfReachIsSentAfterTheDiscard(t *testing.T) {
	f, _, c, _, u := family()
	h := &handled{}
	conn := serve(f, testRoutes{protocol.TaskControlKind_Cancel: cancelRoute(h)}, TaskIdentity(c, noKey), cancelReq(u))
	if len(conn.events) != 2 || conn.events[0] != "discard" || conn.events[1] != "send" {
		t.Fatalf("out of reach: events %v, want discard then send", conn.events)
	}
	var held func()
	r := NewRouter(f, testRoutes{protocol.TaskControlKind_Cancel: cancelRoute(h)}, func(c *recConn, _ *protocol.TaskControlRequest, done func()) {
		c.events = append(c.events, "discard")
		held = done
	})
	conn = &recConn{}
	r.Serve(conn, TaskIdentity(c, noKey), cancelReq(u))
	if len(conn.sent) != 0 || held == nil {
		t.Fatalf("answered before the discard finished: %v", conn.events)
	}
	held()
	if len(conn.sent) != 1 {
		t.Fatal("no answer once the discard finished")
	}
	withCaps(f, c, protocol.Capability_None)
	conn = &recConn{}
	held = nil
	r.Serve(conn, TaskIdentity(c, noKey), cancelReq(u))
	if len(conn.sent) != 1 || held != nil {
		t.Fatalf("permission_denied: sent %d, done passed %v; want sent at once, no done", len(conn.sent), held != nil)
	}
}
