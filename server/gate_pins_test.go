package server

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// Refusal pins for every request kind, generated from authority.RequestNeed
// (spec 2026-11-29-authz-gate §8 V4). They were written green against the
// dispatch switch, before the gate's route table existed, so the route table
// had to answer every refusal as the switch did.

// gatePinDeferred are the clauses a handler checks itself, after a lookup or
// another answer; the gate does not check them first (spec D11, plan P-e).
var gatePinDeferred = map[protocol.TaskControlKind][]authority.ClauseID{
	protocol.TaskControlKind_OpenInteractive: {authority.ClauseControlSeat, authority.ClauseRecordOn},
	protocol.TaskControlKind_ScheduleCreate:  {authority.ClauseScheduleSpawn, authority.ClauseScheduleResume, authority.ClauseRecordOn},
	protocol.TaskControlKind_ScheduleEdit:    {authority.ClauseRecordOn},
	protocol.TaskControlKind_RecordKeep:      {authority.ClauseRecordKeep},
	protocol.TaskControlKind_RecordSwitch:    {authority.ClauseRecordSwitch},
}

// outOfReachWant is each task-bearing kind's own "no such …" answer, read off
// its handler: what an out-of-reach target, or a clause refused without naming
// a bit, is answered with.
var outOfReachWant = map[protocol.TaskControlKind]func(r *protocol.TaskControlResponse) bool{
	protocol.TaskControlKind_Cancel: func(r *protocol.TaskControlResponse) bool {
		return r.Cancel() != nil && r.Cancel().Status == protocol.CancelResult_NoSuchTask
	},
	protocol.TaskControlKind_OpenFileTransfer: func(r *protocol.TaskControlResponse) bool {
		return r.OpenFileTransfer() != nil && r.OpenFileTransfer().Status == protocol.OpenFileTransferStatus_NoSuchTask
	},
	protocol.TaskControlKind_ListFiles: func(r *protocol.TaskControlResponse) bool {
		return r.ListFiles() != nil && r.ListFiles().Status == protocol.ListFilesStatus_NoSuchTask
	},
	protocol.TaskControlKind_GitQuery: func(r *protocol.TaskControlResponse) bool {
		return r.GitQuery() != nil && r.GitQuery().Status == protocol.GitQueryStatus_NoSuchTask
	},
	protocol.TaskControlKind_AttachSession: func(r *protocol.TaskControlResponse) bool {
		return r.Attach() != nil && r.Attach().Status == protocol.AttachSessionStatus_NotFound
	},
	protocol.TaskControlKind_ProgressClear: func(r *protocol.TaskControlResponse) bool {
		return r.ProgressClear() != nil && r.ProgressClear().Status == protocol.ProgressSetStatus_NotFound
	},
	protocol.TaskControlKind_SessionMode: func(r *protocol.TaskControlResponse) bool {
		return r.SessionMode() != nil && r.SessionMode().Status == protocol.SessionModeStatus_NotFound
	},
	protocol.TaskControlKind_TranscriptList: func(r *protocol.TaskControlResponse) bool {
		return r.TranscriptList() != nil && r.TranscriptList().Status == protocol.TranscriptStatus_NoSuchTask
	},
	protocol.TaskControlKind_TranscriptGet: func(r *protocol.TaskControlResponse) bool {
		return r.TranscriptGet() != nil && r.TranscriptGet().Status == protocol.TranscriptStatus_NoSuchTask
	},
	protocol.TaskControlKind_TranscriptMessages: func(r *protocol.TaskControlResponse) bool {
		return r.TranscriptMessages() != nil && r.TranscriptMessages().Status == protocol.TranscriptStatus_NoSuchTask
	},
	protocol.TaskControlKind_TranscriptTiming: func(r *protocol.TaskControlResponse) bool {
		return r.TranscriptTiming() != nil && r.TranscriptTiming().Status == protocol.TranscriptStatus_NoSuchTask
	},
	protocol.TaskControlKind_TranscriptUsage: func(r *protocol.TaskControlResponse) bool {
		return r.TranscriptUsage() != nil && r.TranscriptUsage().Status == protocol.TranscriptStatus_NoSuchTask
	},
	protocol.TaskControlKind_RecordGet: func(r *protocol.TaskControlResponse) bool {
		return r.RecordGet() != nil && r.RecordGet().Status == protocol.RecordStatus_NotFound
	},
	protocol.TaskControlKind_RecordDelete: func(r *protocol.TaskControlResponse) bool {
		return r.RecordDelete() != nil && r.RecordDelete().Status == protocol.RecordStatus_NotFound
	},
	protocol.TaskControlKind_OpenExecRun: func(r *protocol.TaskControlResponse) bool {
		return r.OpenExecRun() != nil && r.OpenExecRun().Status == protocol.ExecRunStatus_NotFound
	},
	protocol.TaskControlKind_OpenPortForward: func(r *protocol.TaskControlResponse) bool {
		return r.OpenPortForward() != nil && r.OpenPortForward().Status == protocol.OpenPortForwardStatus_NoSuchTask
	},
	protocol.TaskControlKind_RegisterPortForward: func(r *protocol.TaskControlResponse) bool {
		return r.RegisterPortForward() != nil && r.RegisterPortForward().Status == protocol.OpenPortForwardStatus_NoSuchTask
	},
	protocol.TaskControlKind_AwaitIdle: func(r *protocol.TaskControlResponse) bool {
		return r.AwaitIdle() != nil && r.AwaitIdle().Status == protocol.AwaitIdleStatus_NotFound
	},
	protocol.TaskControlKind_AwaitProgress: func(r *protocol.TaskControlResponse) bool {
		return r.AwaitProgress() != nil && r.AwaitProgress().Status == protocol.AwaitProgressStatus_NotFound
	},
	protocol.TaskControlKind_ExecRunKill: func(r *protocol.TaskControlResponse) bool {
		return r.ExecRunKill() != nil && r.ExecRunKill().Status == protocol.ExecRunStatus_NotFound
	},
}

// withBody gives req a body of its kind if it has none, and points the body's
// task at target: authority.Variants sets only the fields RequestNeed reads,
// and a request with no body does not encode. The body's setter is found by
// trying each Set* method, which accepts only its own kind.
func withBody(t *testing.T, req *protocol.TaskControlRequest, target protocol.TaskID) *protocol.TaskControlRequest {
	t.Helper()
	return withBodyPointed(t, req, func(body reflect.Value) { pointBodyAt(body, target) })
}

// withBodyPointed is withBody with the caller's own way to name the target.
func withBodyPointed(t *testing.T, req *protocol.TaskControlRequest, point func(body reflect.Value)) *protocol.TaskControlRequest {
	t.Helper()
	out := *req
	rv := reflect.ValueOf(&out)
	for i := 0; i < rv.NumMethod(); i++ {
		m := rv.Type().Method(i)
		if !strings.HasPrefix(m.Name, "Set") || m.Type.NumIn() != 2 || m.Type.NumOut() != 1 ||
			m.Type.Out(0).Kind() != reflect.Bool || m.Type.In(1).Kind() != reflect.Struct {
			continue
		}
		// The current body, if the variant set one, else the zero body.
		body := reflect.New(m.Type.In(1)).Elem()
		if get := rv.MethodByName(strings.TrimPrefix(m.Name, "Set")); get.IsValid() && get.Type().NumIn() == 0 && get.Type().NumOut() == 1 {
			if cur := get.Call(nil)[0]; cur.Kind() == reflect.Pointer && !cur.IsNil() && cur.Elem().Type() == body.Type() {
				body.Set(cur.Elem())
			}
		}
		point(body)
		// A send's body must name its payload stream and a topic.
		if f := body.FieldByName("PayloadStreamId"); f.IsValid() && f.Kind() == reflect.Uint64 && f.Uint() == 0 {
			f.SetUint(7)
			if set := body.Addr().MethodByName("SetTopic"); set.IsValid() && body.FieldByName("Topic").Len() == 0 {
				set.Call([]reflect.Value{reflect.ValueOf([]byte("chat.0"))})
			}
		}
		probe := out
		if reflect.ValueOf(&probe).MethodByName(m.Name).Call([]reflect.Value{body})[0].Bool() {
			if oi := probe.OpenInteractive(); oi != nil && oi.Detached() {
				oi.SetInitialRows(24) // a detached open carries its size
				oi.SetInitialCols(80)
			}
			if _, err := probe.Append(nil); err == nil {
				return &probe
			}
		}
	}
	t.Fatalf("%v: no body setter accepts the kind", req.Header.Kind)
	return nil
}

// pointBodyAt sets a body's TaskId (or Ref.TaskId) to target.
func pointBodyAt(body reflect.Value, target protocol.TaskID) {
	tid := reflect.TypeOf(protocol.TaskID{})
	if f := body.FieldByName("TaskId"); f.IsValid() && f.Type() == tid && f.CanSet() {
		f.Set(reflect.ValueOf(target))
	}
	if ref := body.FieldByName("Ref"); ref.IsValid() && ref.Kind() == reflect.Struct {
		if f := ref.FieldByName("TaskId"); f.IsValid() && f.Type() == tid && f.CanSet() {
			f.Set(reflect.ValueOf(target))
		}
	}
}

// awaitResponse is conn's answer to the request, waiting for a handler that
// answers from its own goroutine. Past waitReceiveStream's 2s: an exec open
// refused out of reach answers once its never-sent body stream is given up on.
func awaitResponse(t *testing.T, conn *fakeConn) (protocol.TaskControlResponse, bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn.sentMu.Lock()
		n := len(conn.sent)
		conn.sentMu.Unlock()
		if n > 0 {
			return lastTaskControlResponse(t, conn), true
		}
		if time.Now().After(deadline) {
			return protocol.TaskControlResponse{}, false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

var gatePinPort = 20000

func gatePinCaller(t *testing.T, h *TaskHandler, g authority.Grant) (*fakeConn, protocol.TaskID) {
	t.Helper()
	gatePinPort++
	id := h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, g, "claude")
	conn := &fakeConn{id: objproto.MustParseConnectionID(fmt.Sprintf("ws:127.0.0.1:%d-1", gatePinPort)), autoSendStreams: true}
	recordTask(t, h, conn.ConnectionID(), id)
	return conn, hexToTaskID(t, id)
}

func TestEveryNonDeferredClauseRefusesAsToday(t *testing.T) {
	cases := 0
	for k := protocol.TaskControlKind(0); k <= protocol.TaskControlKind_HostLog; k++ {
		deferred := map[authority.ClauseID]bool{}
		for _, id := range gatePinDeferred[k] {
			deferred[id] = true
		}
		for vi, v := range authority.Variants(k) {
			need := authority.RequestNeed(v)
			if need.Class != authority.NeedBits {
				continue
			}
			for ci, cl := range need.Clauses {
				if deferred[cl.ID] {
					continue
				}
				name := fmt.Sprintf("%v/variant%d/clause%d", k, vi, ci)
				h := newTestHandler(t)
				conn, self := gatePinCaller(t, h, authority.Grant{Caps: protocol.Capability_All &^ cl.AnyOf,
					Scope: authority.Scope{Base: protocol.ScopeBase_Global}})
				req := withBody(t, v, self)
				req.Header.RequestId = 77
				h.Handle(conn, encodeTaskControlRequest(t, req))
				resp, ok := awaitResponse(t, conn)
				if !ok {
					t.Errorf("%s: no answer", name)
					continue
				}
				cases++
				if cl.Report == 0 {
					want, has := outOfReachWant[k]
					if !has || !want(&resp) || resp.RequestId != 77 {
						t.Errorf("%s: %+v, want the kind's out-of-reach answer", name, resp)
					}
					continue
				}
				pd := resp.PermissionDenied()
				if resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil || pd.RequestedKind != k ||
					pd.RequiredCap != cl.Report || resp.RequestId != 77 {
					t.Errorf("%s: %+v, want permission_denied %v", name, resp, cl.Report)
				}
			}
		}
	}
	if cases < 60 {
		t.Fatalf("only %d refusals pinned: the generator lost its kinds", cases)
	}
}

// taskBearingKinds are the kinds the route table admits by their named task.
var taskBearingKinds = []protocol.TaskControlKind{
	protocol.TaskControlKind_Cancel, protocol.TaskControlKind_OpenFileTransfer, protocol.TaskControlKind_ListFiles,
	protocol.TaskControlKind_GitQuery, protocol.TaskControlKind_AttachSession, protocol.TaskControlKind_ProgressClear,
	protocol.TaskControlKind_SessionMode, protocol.TaskControlKind_TranscriptList, protocol.TaskControlKind_TranscriptGet,
	protocol.TaskControlKind_TranscriptMessages, protocol.TaskControlKind_TranscriptTiming, protocol.TaskControlKind_TranscriptUsage,
	protocol.TaskControlKind_RecordGet, protocol.TaskControlKind_RecordDelete, protocol.TaskControlKind_OpenExecRun,
	protocol.TaskControlKind_OpenPortForward, protocol.TaskControlKind_RegisterPortForward,
	protocol.TaskControlKind_AwaitIdle, protocol.TaskControlKind_AwaitProgress,
}

// A caller holding every bit, whose scope and visibility are itself alone, is
// told a stranger's task does not exist, by each kind's own answer.
func TestTaskBearingKindsAnswerOutOfReachAsToday(t *testing.T) {
	for _, k := range taskBearingKinds {
		h := newTestHandler(t)
		stranger := h.Tasks.Create("/r", "s", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
			protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "claude")
		h.Tasks.tasks[stranger].Status = protocol.TaskStatus_Running
		conn, _ := gatePinCaller(t, h, authority.Grant{Caps: protocol.Capability_All,
			Scope: authority.Scope{Base: protocol.ScopeBase_None}})
		req := withBody(t, &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: k, RequestId: 5}}, hexToTaskID(t, stranger))
		h.Handle(conn, encodeTaskControlRequest(t, req))
		resp, ok := awaitResponse(t, conn)
		if !ok {
			t.Errorf("%v: no answer", k)
			continue
		}
		if !outOfReachWant[k](&resp) || resp.RequestId != 5 {
			t.Errorf("%v: %+v, want its out-of-reach answer", k, resp)
		}
	}
}
