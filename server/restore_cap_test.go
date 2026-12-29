package server

import (
	"encoding/hex"
	"slices"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// restoreCaller wires a principal task holding caps and returns its conn plus
// its own TaskID, so a test can put a target inside the caller's scope.
func restoreCaller(t *testing.T, h *TaskHandler, caps protocol.Capability, port string) (*fakeConn, protocol.TaskID) {
	t.Helper()
	return restoreCallerScoped(t, h, authority.Grant{Caps: caps, Scope: authority.DefaultScope()}, port)
}

// restoreCallerScoped is restoreCaller with the whole grant given.
func restoreCallerScoped(t *testing.T, h *TaskHandler, g authority.Grant, port string) (*fakeConn, protocol.TaskID) {
	t.Helper()
	idHex := h.Tasks.Create("repo", "p", protocol.TaskKind_Oneshot,
		protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, g, "")

	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:" + port + "-1")}
	tid := hexToTaskID(t, idHex)
	h.recordIdentity(conn.ConnectionID(), h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(tid, [32]byte{}))
	return conn, tid
}

func restoreRequest(t *testing.T, listOnly uint8, ids ...protocol.TaskID) []byte {
	t.Helper()
	rr := protocol.RestoreTasksRequest{ListOnly: listOnly}
	if len(ids) > 0 && !rr.SetTaskIds(ids) {
		t.Fatal("SetTaskIds refused")
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RestoreTasks, RequestId: 11}}
	req.SetRestoreTasks(rr)
	return encodeTaskControlRequest(t, req)
}

// Scope answers WHICH tasks and never WHETHER, so the scope filter alone let a
// caller whose prune had been revoked put records back -- which is the control
// the revocation was for. Observed live: prune answered permission denied and
// restore, at the same moment on the same caps, answered "2 restored".
func TestRestoreDeniedWithoutPruneCap(t *testing.T) {
	h := newTestHandler(t)
	called := false
	h.RestoreFn = func([]string, *protocol.TaskID) ([]string, []string, []string) {
		called = true
		return nil, nil, nil
	}
	// Everything EXCEPT prune, so the denial cannot be read as "holds nothing".
	conn, _ := restoreCaller(t, h, protocol.Capability_All&^protocol.Capability_Prune, "9701")

	h.Handle(conn, restoreRequest(t, 0, protocol.TaskID{Id: [16]uint8{1}}))

	if called {
		t.Fatal("RestoreFn ran without the prune capability")
	}
	resp := lastTaskControlResponse(t, conn)
	if resp.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Fatalf("resp.Kind = %v, want PermissionDenied", resp.Kind)
	}
	pd := resp.PermissionDenied()
	if pd == nil {
		t.Fatal("PermissionDenied() returned nil")
	}
	if pd.RequiredCap != protocol.Capability_Prune {
		t.Fatalf("RequiredCap = %v, want Prune", pd.RequiredCap)
	}
	if pd.RequestedKind != protocol.TaskControlKind_RestoreTasks {
		t.Fatalf("RequestedKind = %v, want RestoreTasks", pd.RequestedKind)
	}
	if resp.RequestId != 11 {
		t.Fatalf("RequestId = %d, want 11", resp.RequestId)
	}
}

// The listing answers with ids, repo paths and prompts of tasks `ls` no longer
// shows, so it takes the bit a restore takes. A caller that cannot restore has
// no use for the ids: with no bit, a task whose visibility was none read every
// pruned task in prune's action scope.
func TestRestoreListDeniedWithoutPruneCap(t *testing.T) {
	for name, scope := range map[string]authority.Scope{
		"default scope":           authority.DefaultScope(),
		"visibility none, global": {Base: protocol.ScopeBase_Global, VisBase: protocol.ScopeBase_None, VisBasePresent: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHandler(t)
			called := false
			h.RestorableFn = func() ([]Restorable, protocol.RestoreWALStatus) {
				called = true
				return nil, protocol.RestoreWALStatus_Ok
			}
			// Everything EXCEPT prune, so the denial names that bit alone.
			conn, _ := restoreCallerScoped(t, h, authority.Grant{
				Caps: protocol.Capability_All &^ protocol.Capability_Prune, Scope: scope}, "9702")

			h.Handle(conn, restoreRequest(t, 1))

			if called {
				t.Error("the WAL was read for a caller without the prune capability")
			}
			resp := lastTaskControlResponse(t, conn)
			pd := resp.PermissionDenied()
			if resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil {
				t.Fatalf("resp.Kind = %v, want PermissionDenied", resp.Kind)
			}
			if pd.RequiredCap != protocol.Capability_Prune || pd.RequestedKind != protocol.TaskControlKind_RestoreTasks {
				t.Fatalf("denial = %+v, want prune for RestoreTasks", pd)
			}
		})
	}
}

// With prune, the rows are the ones in prune's ACTION scope and visibility
// plays no part: a visibility of none with prune global lists every pruned
// task, and a visibility of global with prune over the subtree lists only the
// caller's own.
func TestRestoreListFollowsPruneScopeNotVisibility(t *testing.T) {
	const strangerHex = "5000000000000000000000000000005e"
	const childHex = "c000000000000000000000000000000d"
	for _, tc := range []struct {
		name  string
		scope authority.Scope
		want  []string
	}{
		{"visibility none, prune global", authority.Scope{Base: protocol.ScopeBase_None,
			Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_Prune, Base: protocol.ScopeBase_Global}}},
			[]string{strangerHex, childHex}},
		{"visibility global, prune subtree", authority.Scope{Base: protocol.ScopeBase_Subtree,
			VisBase: protocol.ScopeBase_Global, VisBasePresent: true}, []string{childHex}},
		{"prune none", authority.Scope{Base: protocol.ScopeBase_None}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHandler(t)
			conn, caller := restoreCallerScoped(t, h, authority.Grant{Caps: protocol.Capability_Prune, Scope: tc.scope}, "9704")
			h.RestoreEventsFn = func() []WALEvent {
				return []WALEvent{
					{Type: "task_created", TaskID: strangerHex},
					{Type: "task_created", TaskID: childHex, CreatorTaskID: hex.EncodeToString(caller.Id[:])},
				}
			}
			h.RestorableFn = func() ([]Restorable, protocol.RestoreWALStatus) {
				return []Restorable{{TaskID: strangerHex}, {TaskID: childHex}}, protocol.RestoreWALStatus_Ok
			}

			h.Handle(conn, restoreRequest(t, 1))

			resp := lastTaskControlResponse(t, conn)
			body := resp.RestoreTasks()
			if body == nil {
				t.Fatalf("resp.Kind = %v, want RestoreTasks", resp.Kind)
			}
			var got []string
			for i := range body.Candidates {
				got = append(got, hex.EncodeToString(body.Candidates[i].TaskId.Id[:]))
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("listed %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRestoreProceedsWithPruneCap(t *testing.T) {
	h := newTestHandler(t)
	var got []string
	h.RestoreFn = func(ids []string, _ *protocol.TaskID) ([]string, []string, []string) {
		got = ids
		return ids, nil, nil
	}
	conn, caller := restoreCaller(t, h, protocol.Capability_Prune, "9703")
	// In the caller's own subtree: the scope filter drops a stranger's id
	// before RestoreFn sees it, which would hide whether the CAP gate passed.
	targetHex := h.Tasks.Create("repo", "child", protocol.TaskKind_Oneshot,
		protocol.CallerOf(protocol.CallerKind_Agent), caller, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_None, Scope: authority.DefaultScope()},

		"")

	h.Handle(conn, restoreRequest(t, 0, hexToTaskID(t, targetHex)))

	if len(got) != 1 {
		t.Fatalf("RestoreFn saw %v, want the one id", got)
	}
	resp := lastTaskControlResponse(t, conn)
	if resp.Kind != protocol.TaskControlKind_RestoreTasks {
		t.Fatalf("resp.Kind = %v, want RestoreTasks", resp.Kind)
	}
	if r := resp.RestoreTasks(); r == nil || r.Restored != 1 {
		t.Fatalf("restored count wrong: %+v", r)
	}
}
