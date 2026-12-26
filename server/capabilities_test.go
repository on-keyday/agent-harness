package server

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

func TestHasCap(t *testing.T) {
	have := protocol.Capability_Spawn | protocol.Capability_FileRead
	if !hasCap(have, protocol.Capability_Spawn) {
		t.Error("spawn should be present")
	}
	if hasCap(have, protocol.Capability_FileWrite) {
		t.Error("file_write should be absent")
	}
}

// ---------------------------------------------------------------------------
// Task 3: callerCaps
// ---------------------------------------------------------------------------

// hexToTaskID decodes a 32-hex string returned by TaskStore.Create into a
// protocol.TaskID. Mirrors the inverse of hexTaskIDProto used in production.
func hexToTaskID(t *testing.T, idHex string) protocol.TaskID {
	t.Helper()
	raw, err := hex.DecodeString(idHex)
	if err != nil {
		t.Fatalf("hexToTaskID(%q): %v", idHex, err)
	}
	var tid protocol.TaskID
	copy(tid.Id[:], raw)
	return tid
}

func TestCallerCaps(t *testing.T) {
	h := newTestHandler(t)

	// Operator (no principal entry for this connID) → Capability_All.
	if got := pOf(h, asOperator(h, tcid("operator-conn"))).Held().Caps(); got != protocol.Capability_All {
		t.Fatalf("operator caps = %#x, want All (%#x)", got, protocol.Capability_All)
	}

	// Agent principal whose task exists → that task's stored caps.
	parentCaps := protocol.Capability_FileRead | protocol.Capability_Spawn
	agentTaskIDHex := h.Tasks.Create("repo", "p", protocol.TaskKind_Oneshot,
		protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: parentCaps, Scope: authority.Scope{}},

		"")

	tid := hexToTaskID(t, agentTaskIDHex)

	// Set the principal directly on the map (white-box; same package).
	h.recordIdentity(tcid("agent-conn"), h.connGenOf(tcid("agent-conn")), gate.TaskIdentity(tid, [32]byte{}))

	if got := pOf(h, tcid("agent-conn")).Held().Caps(); got != parentCaps {
		t.Fatalf("agent caps = %#x, want %#x", got, parentCaps)
	}

	// Agent principal whose task is missing → Capability_None.
	var missingTID protocol.TaskID
	missingTID.Id[0] = 0xFF // non-zero so it's not treated as operator
	h.recordIdentity(tcid("ghost-conn"), h.connGenOf(tcid("ghost-conn")), gate.TaskIdentity(missingTID, [32]byte{}))
	if got := pOf(h, tcid("ghost-conn")).Held().Caps(); got != protocol.Capability_None {
		t.Fatalf("ghost caps = %#x, want None (%#x)", got, protocol.Capability_None)
	}
}

// ---------------------------------------------------------------------------
// Task 3: spawn attenuation through an interactive open
// ---------------------------------------------------------------------------

func TestSpawnAttenuation(t *testing.T) {
	h := newTestHandler(t)
	now := time.Now()
	// Register a runner so the open can resolve a candidate and start on it.
	h.Registry.Add(&RunnerEntry{
		ID:               tcid("A"),
		Hostname:         "runner-a",
		AllowedRoots:     []string{"/x/repo"},
		MaxTasks:         4,
		ActiveTasks:      map[string]struct{}{},
		ConnectedAt:      now,
		LastTaskActivity: now,
		Conn:             newOpenableConn(t),
	})

	// Create the parent task with a limited cap set (Spawn + FileRead).
	parentCaps := protocol.Capability_Spawn | protocol.Capability_FileRead
	parentIDHex := h.Tasks.Create("/x/repo", "parent", protocol.TaskKind_Interactive,
		protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "A",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: parentCaps, Scope: authority.Scope{},
			// Unbounded, so this test pins caps ∩ requested alone; the bound
			// has its own tests in delegation_spawn_test.go.
			DelegateCaps: protocol.Capability_All, DelegateScope: authority.Scope{Base: protocol.ScopeBase_Global}},
		"")

	ptid := hexToTaskID(t, parentIDHex)

	// Wire the parent as the principal on "agent-conn".
	h.recordIdentity(tcid("agent-conn"), h.connGenOf(tcid("agent-conn")), gate.TaskIdentity(ptid, [32]byte{}))

	open := func(name string, cid objproto.ConnectionID, creator protocol.TaskID, requested protocol.Capability) (TaskEntry, protocol.OpenInteractiveResponse) {
		t.Helper()
		req := detachedOpen(0, 0)
		req.SetRepoPath([]byte("/x/repo"))
		req.RequestedCaps = requested
		resp, _ := h.handleOpenInteractive(pOf(h, cid), heldOf(h, cid, pOf(h, cid).Held().Caps()), nil, req, protocol.OperatorOn(protocol.ClientSurface_Cli), "")
		if resp.Status != protocol.OpenInteractiveStatus_Ok {
			return TaskEntry{}, resp
		}
		return taskOf(t, h, resp), resp
	}
	mustOpen := func(name string, cid objproto.ConnectionID, creator protocol.TaskID, requested protocol.Capability) TaskEntry {
		t.Helper()
		te, resp := open(name, cid, creator, requested)
		if resp.Status != protocol.OpenInteractiveStatus_Ok {
			t.Fatalf("%s status=%v want Ok (%s)", name, resp.Status, resp.ErrorMsg)
		}
		return te
	}
	// refuses: the open is refused with ScopeNotPermitted naming bit, and no
	// task is created.
	refuses := func(name string, cid objproto.ConnectionID, creator protocol.TaskID, requested protocol.Capability, bit string) {
		t.Helper()
		before := len(h.Tasks.List(0))
		_, resp := open(name, cid, creator, requested)
		if resp.Status != protocol.OpenInteractiveStatus_ScopeNotPermitted {
			t.Fatalf("%s status=%v want ScopeNotPermitted (%s)", name, resp.Status, resp.ErrorMsg)
		}
		if msg := string(resp.ErrorMsg); !strings.Contains(msg, bit) || !strings.Contains(msg, "not held by you") {
			t.Fatalf("%s message %q does not name %q as not held by you", name, msg, bit)
		}
		if got := len(h.Tasks.List(0)); got != before {
			t.Fatalf("%s: refused open created a task (%d -> %d)", name, before, got)
		}
	}

	// Case 1: request exactly the parent's set → child gets it; request
	// Capability_All → refused (it is not an implicit clamp any more).
	if c := mustOpen("case1", tcid("agent-conn"), ptid, parentCaps).Capabilities; c != parentCaps {
		t.Fatalf("child1 caps = %#x, want parent caps %#x", c, parentCaps)
	}
	refuses("case1-all", tcid("agent-conn"), ptid, protocol.Capability_All, "cancel")

	// Case 2: request a cap the parent does NOT hold → refused.
	refuses("case2", tcid("agent-conn"), ptid, protocol.Capability_FileWrite, "file_write")

	// Case 3: operator (connID not in principals) → child inherits full set.
	if c := mustOpen("case3", objproto.ConnectionID{}, protocol.TaskID{}, protocol.Capability_All).Capabilities; c != protocol.Capability_All {
		t.Fatalf("child3 caps = %#x, want All (operator creator)", c)
	}
}

// ---------------------------------------------------------------------------
// Task 4: Capability gate via authority.CentralCap + denyTaskControl
// ---------------------------------------------------------------------------

// lastTaskControlResponse decodes the last message sent on conn as a
// TaskControlResponse (stripping the leading AppKind byte).
func lastTaskControlResponse(t *testing.T, conn *fakeConn) protocol.TaskControlResponse {
	t.Helper()
	msgs := conn.Sent()
	if len(msgs) == 0 {
		t.Fatal("no messages sent")
	}
	raw := msgs[len(msgs)-1]
	if len(raw) < 2 {
		t.Fatalf("message too short: %d bytes", len(raw))
	}
	var resp protocol.TaskControlResponse
	if err := resp.DecodeExact(raw[1:]); err != nil {
		t.Fatalf("DecodeExact TaskControlResponse: %v", err)
	}
	return resp
}

// TestHandleDeniesWithoutCap: caller holds no caps, Cancel → PermissionDenied;
// victim task must NOT become Cancelled.
func TestHandleDeniesWithoutCap(t *testing.T) {
	h := newTestHandler(t)

	// Create the agent principal task holding NO caps.
	parentIDHex := h.Tasks.Create("repo", "p", protocol.TaskKind_Oneshot,
		protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{}},

		"")

	ptid := hexToTaskID(t, parentIDHex)

	// Wire a caller conn with a distinct CID.
	callerConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9600-1")}
	callerCID := callerConn.ConnectionID()
	h.recordIdentity(callerCID, h.connGenOf(callerCID), gate.TaskIdentity(ptid, [32]byte{}))

	// Victim task to attempt cancelling (with full caps — irrelevant; caller's caps are what matter).
	victimIDHex := h.Tasks.Create("repo", "v", protocol.TaskKind_Oneshot,
		protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},

		"")

	vtid := hexToTaskID(t, victimIDHex)

	// Build and encode a Cancel request targeting the victim.
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Cancel, RequestId: 7}}
	req.SetCancel(protocol.CancelTask{TaskId: vtid})
	h.Handle(callerConn, encodeTaskControlRequest(t, req))

	// Victim must NOT be Cancelled.
	if vt, ok := h.Tasks.Get(victimIDHex); ok && vt.Status == protocol.TaskStatus_Cancelled {
		t.Fatal("cancel executed despite missing Cancel cap")
	}

	// Response must be PermissionDenied with correct fields.
	resp := lastTaskControlResponse(t, callerConn)
	if resp.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Fatalf("resp.Kind = %v, want PermissionDenied", resp.Kind)
	}
	if resp.RequestId != 7 {
		t.Fatalf("resp.RequestId = %d, want 7", resp.RequestId)
	}
	pd := resp.PermissionDenied()
	if pd == nil {
		t.Fatal("PermissionDenied() returned nil")
	}
	if pd.RequiredCap != protocol.Capability_Cancel {
		t.Fatalf("pd.RequiredCap = %v, want Cancel", pd.RequiredCap)
	}
	if pd.RequestedKind != protocol.TaskControlKind_Cancel {
		t.Fatalf("pd.RequestedKind = %v, want Cancel", pd.RequestedKind)
	}
}

// TestHandleAllowsOperator: empty principals map → operator (Capability_All) →
// Cancel succeeds (victim becomes Cancelled, response Kind == Cancel).
func TestHandleAllowsOperator(t *testing.T) {
	h := newTestHandler(t)
	// No entry in h.principals → callerCaps returns Capability_All (operator).

	// Create a Running victim task.
	var rawID [16]byte
	rawID[0] = 0xBB
	victimIDHex := hex.EncodeToString(rawID[:])
	h.Tasks.mu.Lock()
	h.Tasks.tasks[victimIDHex] = &TaskEntry{
		ID:       victimIDHex,
		RepoPath: "/r",
		Status:   protocol.TaskStatus_Running,
	}
	h.Tasks.order = append(h.Tasks.order, victimIDHex)
	h.Tasks.mu.Unlock()

	var vtid protocol.TaskID
	vtid.Id = rawID

	operatorConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9601-1")}
	recordOperator(h, operatorConn.ConnectionID())
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Cancel, RequestId: 3}}
	req.SetCancel(protocol.CancelTask{TaskId: vtid})
	h.Handle(operatorConn, encodeTaskControlRequest(t, req))

	// Victim must be Cancelled.
	if vt, ok := h.Tasks.Get(victimIDHex); !ok || vt.Status != protocol.TaskStatus_Cancelled {
		t.Fatalf("expected victim Cancelled, got status=%v ok=%v", func() interface{} {
			if entry, ok2 := h.Tasks.Get(victimIDHex); ok2 {
				return entry.Status
			}
			return "not found"
		}(), ok)
	}

	// Response must be Cancel (not PermissionDenied).
	resp := lastTaskControlResponse(t, operatorConn)
	if resp.Kind != protocol.TaskControlKind_Cancel {
		t.Fatalf("resp.Kind = %v, want Cancel", resp.Kind)
	}
}

// ---------------------------------------------------------------------------
// Task 5: direction-dependent capability gate
// ---------------------------------------------------------------------------

// makeAgentConn creates a fakeConn wired as an agent principal holding the
// given caps, returning the conn and the handler.
func makeAgentConn(t *testing.T, caps protocol.Capability) (*TaskHandler, *fakeConn) {
	t.Helper()
	h := newTestHandler(t)
	parentIDHex := h.Tasks.Create("repo", "p", protocol.TaskKind_Oneshot,
		protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: caps, Scope: authority.Scope{}},

		"")

	ptid := hexToTaskID(t, parentIDHex)
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9700-1")}
	h.recordIdentity(conn.ConnectionID(), h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(ptid, [32]byte{}))
	return h, conn
}

// assertPermissionDenied checks that the last response is a PermissionDenied
// with the expected required capability and that the RequestId is echoed.
// linkRegisterRequest is an ip × link registration with a valid link: an ip
// request without one does not encode.
func linkRegisterRequest(t *testing.T) protocol.RegisterPortForwardRequest {
	t.Helper()
	r := protocol.RegisterPortForwardRequest{Direction: protocol.PortForwardDirection_Link, Protocol: protocol.ForwardProtocol_Ip}
	r.SetLink(testLinkConfig(t, "10.200.0.1/30", "10.200.0.2"))
	return r
}

func assertPermissionDenied(t *testing.T, conn *fakeConn, reqID uint32, wantCap protocol.Capability) {
	t.Helper()
	resp := lastTaskControlResponse(t, conn)
	if resp.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Fatalf("expected PermissionDenied, got %v", resp.Kind)
	}
	if resp.RequestId != reqID {
		t.Fatalf("RequestId = %d, want %d", resp.RequestId, reqID)
	}
	pd := resp.PermissionDenied()
	if pd == nil {
		t.Fatal("PermissionDenied() returned nil")
	}
	if pd.RequiredCap != wantCap {
		t.Fatalf("RequiredCap = %v, want %v", pd.RequiredCap, wantCap)
	}
}

// assertNotPermissionDenied checks that the last response is NOT PermissionDenied
// (the gate passed; the underlying handler may still return an error).
func assertNotPermissionDenied(t *testing.T, conn *fakeConn) {
	t.Helper()
	resp := lastTaskControlResponse(t, conn)
	if resp.Kind == protocol.TaskControlKind_PermissionDenied {
		t.Fatalf("gate rejected the request unexpectedly (PermissionDenied)")
	}
}

// TestDirectionGate covers the direction-dependent gate cases (originally
// Task 5) plus the fixed-cap OpenPortForward case added when the port-forward
// registration gate moved to RegisterPortForward (see cases 5-7).
func TestDirectionGate(t *testing.T) {
	// Case 1: Pull without FileRead → denied (RequiredCap=FileRead).
	t.Run("file_pull_no_read_denied", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_FileWrite) // has Write but not Read
		req := &protocol.TaskControlRequest{
			Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenFileTransfer, RequestId: 11},
		}
		req.SetOpenFileTransfer(protocol.OpenFileTransferRequest{
			Direction: protocol.FileTransferDirection_Pull,
		})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertPermissionDenied(t, conn, 11, protocol.Capability_FileRead)
	})

	// Case 2: Push without FileWrite → denied (RequiredCap=FileWrite).
	t.Run("file_push_no_write_denied", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_FileRead) // has Read but not Write
		req := &protocol.TaskControlRequest{
			Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenFileTransfer, RequestId: 12},
		}
		req.SetOpenFileTransfer(protocol.OpenFileTransferRequest{
			Direction: protocol.FileTransferDirection_Push,
		})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertPermissionDenied(t, conn, 12, protocol.Capability_FileWrite)
	})

	// Case 3: ListFiles with only FileWrite → ALLOWED (floor: either file cap suffices).
	t.Run("file_ls_with_write_allowed", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_FileWrite) // Write but no Read
		req := &protocol.TaskControlRequest{
			Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ListFiles, RequestId: 13},
		}
		req.SetListFiles(protocol.ListFilesRequest{})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertNotPermissionDenied(t, conn)
	})

	// Case 4: ListFiles with NEITHER file cap → denied (RequiredCap=FileRead as representative).
	t.Run("file_ls_no_caps_denied", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_Spawn) // has Spawn only
		req := &protocol.TaskControlRequest{
			Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ListFiles, RequestId: 14},
		}
		req.SetListFiles(protocol.ListFilesRequest{})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertPermissionDenied(t, conn, 14, protocol.Capability_FileRead)
	})

	// Case 5: register -L without ForwardLocal → denied (RequiredCap=ForwardLocal).
	// The direction-dependent gate lives on RegisterPortForward as of the
	// -R-onto-RegisterPortForward migration (OpenPortForward is now
	// unconditionally ForwardLocal; see forward_open_local_no_cap_denied below).
	t.Run("forward_local_no_cap_denied", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_FileRead) // has FileRead only
		req := &protocol.TaskControlRequest{
			Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RegisterPortForward, RequestId: 15},
		}
		req.SetRegisterPortForward(protocol.RegisterPortForwardRequest{
			Direction: protocol.PortForwardDirection_Local,
		})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertPermissionDenied(t, conn, 15, protocol.Capability_ForwardLocal)
	})

	// Case 6: register -R with only ForwardLocal → denied (RequiredCap=ForwardRemote).
	t.Run("forward_remote_only_local_denied", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_ForwardLocal) // has ForwardLocal but not ForwardRemote
		req := &protocol.TaskControlRequest{
			Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RegisterPortForward, RequestId: 16},
		}
		req.SetRegisterPortForward(protocol.RegisterPortForwardRequest{
			Direction: protocol.PortForwardDirection_Remote,
		})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertPermissionDenied(t, conn, 16, protocol.Capability_ForwardRemote)
	})

	// Case 7: per-connection OpenPortForward without ForwardLocal → denied.
	// OpenPortForward no longer carries a direction (it always means "open the
	// data stream for one accepted local-forward connection"), so its gate is a
	// fixed ForwardLocal requirement rather than direction-dependent.
	t.Run("forward_open_local_no_cap_denied", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_FileRead) // has FileRead only
		req := &protocol.TaskControlRequest{
			Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenPortForward, RequestId: 17},
		}
		req.SetOpenPortForward(protocol.OpenPortForwardRequest{})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertPermissionDenied(t, conn, 17, protocol.Capability_ForwardLocal)
	})

	// Cases 8 and 9: kill a forward of the caller's OWN task without the bit of
	// its direction → no_such_forward, the answer an unknown id gets, and the
	// forward stays. KillPortForward's request carries only a forward_id, so the
	// bit is known only after the registry lookup; a PermissionDenied naming it
	// would say the id is live (see case 11).
	t.Run("kill_local_no_cap_no_such_forward", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_FileRead) // has FileRead only
		ownTID := h.lookupPrincipal(conn.ConnectionID())
		ownHex := hex.EncodeToString(ownTID.Id[:])
		id := h.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: ownHex})
		req := &protocol.TaskControlRequest{
			Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_KillPortForward, RequestId: 18},
		}
		req.SetKillPortForward(protocol.KillPortForwardRequest{ForwardId: id})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertNoSuchForwardKept(t, h, conn, id)
	})

	t.Run("kill_remote_only_local_no_such_forward", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_ForwardLocal) // has ForwardLocal but not ForwardRemote
		ownTID := h.lookupPrincipal(conn.ConnectionID())
		ownHex := hex.EncodeToString(ownTID.Id[:])
		id := h.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Remote, taskIDHex: ownHex})
		req := &protocol.TaskControlRequest{
			Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_KillPortForward, RequestId: 19},
		}
		req.SetKillPortForward(protocol.KillPortForwardRequest{ForwardId: id})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertNoSuchForwardKept(t, h, conn, id)
	})

	// A link needs forward_link and nothing else. Holding both port-forward
	// directions must not open one: every task already holding both would gain
	// links the day this landed.
	t.Run("link_with_both_forward_bits_denied", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_ForwardLocal|protocol.Capability_ForwardRemote)
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RegisterPortForward, RequestId: 60}}
		req.SetRegisterPortForward(linkRegisterRequest(t))
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertPermissionDenied(t, conn, 60, protocol.Capability_ForwardLink)
	})
	t.Run("link_with_forward_link_passes_gate", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_ForwardLink)
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RegisterPortForward, RequestId: 61}}
		req.SetRegisterPortForward(linkRegisterRequest(t))
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertNotPermissionDenied(t, conn)
	})
	// Kill needs the bit create needs.
	t.Run("kill_link_with_both_forward_bits_no_such_forward", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_ForwardLocal|protocol.Capability_ForwardRemote)
		ownTID := h.lookupPrincipal(conn.ConnectionID())
		ownHex := hex.EncodeToString(ownTID.Id[:])
		id := h.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Link,
			protocolKind: protocol.ForwardProtocol_Ip, taskIDHex: ownHex})
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_KillPortForward, RequestId: 62}}
		req.SetKillPortForward(protocol.KillPortForwardRequest{ForwardId: id})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertNoSuchForwardKept(t, h, conn, id)
	})

	// Case 10: kill a Local forward the caller can see, WITH ForwardLocal →
	// gate passes AND the underlying kill actually succeeds (Ok), since the
	// forward is genuinely visible and correctly capped. Checking the final
	// status (not just "not denied") proves this reaches the real success path
	// rather than passing because some earlier branch silently swallowed it.
	t.Run("kill_local_with_cap_not_denied", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_ForwardLocal)
		ownTID := h.lookupPrincipal(conn.ConnectionID())
		ownHex := hex.EncodeToString(ownTID.Id[:])
		id := h.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: ownHex})
		req := &protocol.TaskControlRequest{
			Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_KillPortForward, RequestId: 20},
		}
		req.SetKillPortForward(protocol.KillPortForwardRequest{ForwardId: id})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		assertNotPermissionDenied(t, conn)
		resp := lastTaskControlResponse(t, conn)
		kr := resp.KillPortForward()
		if kr == nil || kr.Status != protocol.KillPortForwardStatus_Ok {
			t.Fatalf("status = %+v, want ok", kr)
		}
	})

	// Case 11: kill a forward OUTSIDE the caller's subtree, without the bit and
	// with it → no_such_forward, NOT PermissionDenied. This is the
	// enumeration-oracle guard itself: forward ids come from a dense next++
	// counter, so a distinguishable answer would let a confined caller learn
	// which ids are live.
	for name, caps := range map[string]protocol.Capability{"no_cap": protocol.Capability_None, "with_cap": protocol.Capability_ForwardLocal} {
		t.Run("kill_out_of_range_no_such_forward_"+name, func(t *testing.T) {
			h, conn := makeAgentConn(t, caps)
			id := h.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: "deadbeefdeadbeefdeadbeefdeadbeef"})
			req := &protocol.TaskControlRequest{
				Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_KillPortForward, RequestId: 21},
			}
			req.SetKillPortForward(protocol.KillPortForwardRequest{ForwardId: id})
			h.Handle(conn, encodeTaskControlRequest(t, req))
			assertNoSuchForwardKept(t, h, conn, id)
		})
	}
}

// assertNoSuchForwardKept: the last answer is KillPortForward's
// no_such_forward and forward id is still registered.
func assertNoSuchForwardKept(t *testing.T, h *TaskHandler, conn *fakeConn, id uint64) {
	t.Helper()
	resp := lastTaskControlResponse(t, conn)
	if kr := resp.KillPortForward(); kr == nil || kr.Status != protocol.KillPortForwardStatus_NoSuchForward {
		t.Errorf("answer %+v, want no_such_forward", resp)
	}
	if _, ok := h.pforwards().get(id); !ok {
		t.Error("the refused kill removed the forward")
	}
}

// ---------------------------------------------------------------------------
// Task 6: visibleToCaller + handleList subtree scoping
// ---------------------------------------------------------------------------

// TestVisibleSubtree verifies the BFS descendant set:
//   - caller B (no InfoGlobal) sees itself + child C, not sibling D.
//   - caller B with InfoGlobal → all=true.
func TestVisibleSubtree(t *testing.T) {
	h := newTestHandler(t)

	// B: has Spawn but no InfoGlobal; no parent.
	bHex := h.Tasks.Create("r", "B", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: authority.Scope{}},
		"")

	bTID := hexToTaskID(t, bHex)

	// C: child of B.
	cHex := h.Tasks.Create("r", "C", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		bTID, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{}},
		"")

	// D: sibling (no parent), unrelated to B.
	dHex := h.Tasks.Create("r", "D", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{}},
		"")

	h.recordIdentity(tcid("b-conn"), h.connGenOf(tcid("b-conn")), gate.TaskIdentity(bTID, [32]byte{}))

	// B lacks InfoGlobal → subtree only.
	all, allowed := pOf(h, tcid("b-conn")).VisibleSet()
	if all {
		t.Fatal("B lacks InfoGlobal; all should be false")
	}
	if !allowed[bHex] {
		t.Errorf("B should see itself; bHex=%s allowed=%v", bHex, allowed)
	}
	if !allowed[cHex] {
		t.Errorf("B should see child C; cHex=%s allowed=%v", cHex, allowed)
	}
	if allowed[dHex] {
		t.Errorf("B should NOT see sibling D; dHex=%s allowed=%v", dHex, allowed)
	}

	// Now widen B's VISIBILITY rank -> all=true. This used to be a capability
	// bit (info_global); it is an axis of the scope now, so the grant that
	// produces the same reach is vis_base = global.
	h.Tasks.mu.Lock()
	h.Tasks.tasks[bHex].Scope = authority.Scope{
		Base: protocol.ScopeBase_Subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_Global,
	}
	h.Tasks.mu.Unlock()

	all2, _ := pOf(h, tcid("b-conn")).VisibleSet()
	if !all2 {
		t.Fatal("B with vis_base=global should have all=true")
	}
}

// TestListFilteredToSubtree verifies that handleList (via h.Handle) returns
// only the caller's subtree for a confined caller and all tasks for an operator.
func TestListFilteredToSubtree(t *testing.T) {
	h := newTestHandler(t)

	// Create two root tasks (operator-created).
	aHex := h.Tasks.Create("r", "A", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: authority.Scope{}},
		"")

	_ = h.Tasks.Create("r", "B-root", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: authority.Scope{}},
		"")

	// Create a child of A.
	aTID := hexToTaskID(t, aHex)
	aChildHex := h.Tasks.Create("r", "A-child", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		aTID, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{}},
		"")

	// -- Case 1: confined caller (task A, no InfoGlobal) ---
	callerConn := &fakeConn{
		id:               objproto.MustParseConnectionID("ws:127.0.0.1:9810-1"),
		nextSendStreamID: 10,
	}
	h.recordIdentity(callerConn.ConnectionID(), h.connGenOf(callerConn.ConnectionID()), gate.TaskIdentity(aTID, [32]byte{}))

	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(defaultListQuery())
	h.Handle(callerConn, encodeTaskControlRequest(t, req))

	if len(callerConn.sendStreams) != 1 {
		t.Fatalf("confined caller: expected 1 send stream, got %d", len(callerConn.sendStreams))
	}
	body := decodeListBody(t, callerConn.sendStreams[0].bytes)
	if body.TasksLen != 2 {
		// A itself + A-child
		t.Errorf("confined caller: expected 2 tasks (A + A-child), got %d", body.TasksLen)
	}
	taskHexes := taskIDsFromBody(t, body)
	if !taskHexes[aHex] {
		t.Errorf("confined caller: A must be visible; hex=%s", aHex)
	}
	if !taskHexes[aChildHex] {
		t.Errorf("confined caller: A-child must be visible; hex=%s", aChildHex)
	}

	// -- Case 2: operator (no entry in principals) sees all 3 tasks ---
	operatorConn := &fakeConn{
		id:               objproto.MustParseConnectionID("ws:127.0.0.1:9810-2"),
		nextSendStreamID: 11,
	}
	recordOperator(h, operatorConn.ConnectionID())
	h.Handle(operatorConn, encodeTaskControlRequest(t, req))

	if len(operatorConn.sendStreams) != 1 {
		t.Fatalf("operator: expected 1 send stream, got %d", len(operatorConn.sendStreams))
	}
	opBody := decodeListBody(t, operatorConn.sendStreams[0].bytes)
	if opBody.TasksLen != 3 {
		t.Errorf("operator: expected 3 tasks, got %d", opBody.TasksLen)
	}
}

// TestListIncludesRedactedParent: `ls` / `session ls` grant a confined caller
// exactly ONE upward hop — its direct creator — and nothing above it. The
// parent row is redacted to lifecycle + liveness; the fields that describe
// where it runs and what it was asked to do are stripped. The ACCESS scope is
// unchanged: the caller still cannot act on the parent.
//
// Lineage: A (grandparent) → B (parent) → C (caller). S is unrelated.
func TestListIncludesRedactedParent(t *testing.T) {
	h := newTestHandler(t)

	aHex := h.Tasks.Create("/repo/a", "grandparent prompt", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
		"claude")

	bHex := h.Tasks.Create("/repo/b", "parent prompt", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent),
		hexToTaskID(t, aHex), "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
		"claude")

	bTID := hexToTaskID(t, bHex)
	// exec_view so the access assertion below tests SCOPE rather than the cap.
	cHex := h.Tasks.Create("/repo/c", "child prompt", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		bTID, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn | protocol.Capability_ExecView, Scope: authority.Scope{}},

		"claude")

	sHex := h.Tasks.Create("/repo/s", "stranger prompt", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
		"")

	// Give B a worktree + assigned runner so redaction has something to strip.
	h.Tasks.mu.Lock()
	h.Tasks.tasks[bHex].WorktreeDir = "/home/op/worktrees/b"
	h.Tasks.tasks[bHex].AssignedTo = testRunnerID("ws:127.0.0.1:8539-7")
	h.Tasks.tasks[bHex].ErrorMsg = []byte("boom in /home/op/worktrees/b")
	h.Tasks.tasks[bHex].Status = protocol.TaskStatus_Running
	h.Tasks.mu.Unlock()

	callerConn := &fakeConn{
		id:               objproto.MustParseConnectionID("ws:127.0.0.1:9830-1"),
		nextSendStreamID: 10,
	}
	h.recordIdentity(callerConn.ConnectionID(), h.connGenOf(callerConn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, cHex), [32]byte{}))

	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(defaultListQuery())
	h.Handle(callerConn, encodeTaskControlRequest(t, req))

	if len(callerConn.sendStreams) != 1 {
		t.Fatalf("expected 1 send stream, got %d", len(callerConn.sendStreams))
	}
	body := decodeListBody(t, callerConn.sendStreams[0].bytes)
	seen := taskIDsFromBody(t, body)
	if !seen[cHex] {
		t.Errorf("caller must see itself; hex=%s", cHex)
	}
	if !seen[bHex] {
		t.Errorf("caller must see its direct parent B; hex=%s", bHex)
	}
	if seen[aHex] {
		t.Errorf("the hop is ONE level: grandparent A must stay hidden; hex=%s", aHex)
	}
	if seen[sHex] {
		t.Errorf("unrelated task S must stay hidden; hex=%s", sHex)
	}
	if body.TasksLen != 2 {
		t.Errorf("expected exactly 2 tasks (self + parent), got %d", body.TasksLen)
	}

	var parent, self *protocol.TaskInfo
	for i := range body.Tasks {
		switch hex.EncodeToString(body.Tasks[i].Id.Id[:]) {
		case bHex:
			parent = &body.Tasks[i]
		case cHex:
			self = &body.Tasks[i]
		}
	}
	if parent == nil || self == nil {
		t.Fatal("both the parent row and the caller's own row must be present")
	}

	// Redacted on the parent row: location + content.
	for _, f := range []struct {
		name string
		got  string
	}{
		{"prompt", string(parent.Prompt)},
		{"repo_path", string(parent.RepoPath)},
		{"worktree_dir", string(parent.WorktreeDir)},
		{"error_message", string(parent.ErrorMessage)},
		{"agent_profile", string(parent.AgentProfile)},
	} {
		if f.got != "" {
			t.Errorf("parent row must redact %s; got %q", f.name, f.got)
		}
	}
	if !parent.AssignedTo.IsZero() {
		t.Errorf("parent row must redact assigned_to; got %s", parent.AssignedTo.Hex())
	}

	// Kept on the parent row: identity + lifecycle + liveness.
	if parent.Status != protocol.TaskStatus_Running {
		t.Errorf("parent row must keep status; got %v", parent.Status)
	}
	if parent.Kind != protocol.TaskKind_Interactive {
		t.Errorf("parent row must keep kind; got %v", parent.Kind)
	}
	if parent.CreatedAt == 0 {
		t.Error("parent row must keep created_at")
	}
	// Capabilities are NOT redacted: attenuation already tells the caller
	// caps_parent ⊇ caps_self, and a zeroed field would render as "none",
	// which is an outright false statement about the parent.
	if parent.Capabilities != protocol.Capability_All {
		t.Errorf("parent row must keep capabilities; got %v", parent.Capabilities)
	}

	// The caller's own row is untouched.
	if string(self.Prompt) != "child prompt" {
		t.Errorf("caller's own row must not be redacted; prompt=%q", string(self.Prompt))
	}
	if string(self.RepoPath) != "/repo/c" {
		t.Errorf("caller's own row must not be redacted; repo=%q", string(self.RepoPath))
	}

	// ACCESS scope unchanged: the caller holds exec_view, so this is the
	// SCOPE refusing the parent the list row made visible.
	if pOf(h, callerConn.ConnectionID()).Authorize(protocol.Capability_ExecView, bHex) {
		t.Error("the parent row's visibility widened the caller's exec_view scope to the parent")
	}
}

// TestListRunnersFollowRunnerView: ls's RUNNERS follow runner_view alone
// (runner-view spec D1, D3): a caller without the bit sees none, whatever its
// visibility of tasks, and is told they were withheld (D7); the operator and a
// confined holder of the bit see every runner.
func TestListRunnersFollowRunnerView(t *testing.T) {
	h := newTestHandler(t)

	// Register two runners so the global runner list is non-empty.
	runnerA := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:8539-91")}
	runnerB := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:8539-92")}
	h.Registry.Add(&RunnerEntry{
		ID:          runnerA.id,
		Hostname:    "host-a",
		MaxTasks:    2,
		ActiveTasks: map[string]struct{}{},
		Conn:        runnerA,
	})
	h.Registry.Add(&RunnerEntry{
		ID:          runnerB.id,
		Hostname:    "host-b",
		MaxTasks:    2,
		ActiveTasks: map[string]struct{}{},
		Conn:        runnerB,
	})

	aHex := h.Tasks.Create("r", "A", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: authority.Scope{}},
		"")
	aTID := hexToTaskID(t, aHex)

	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(defaultListQuery())
	port := 0
	listAs := func(asOperator bool) protocol.ListResultBody {
		t.Helper()
		port++
		c := &fakeConn{id: objproto.MustParseConnectionID(fmt.Sprintf("ws:127.0.0.1:%d-1", 9820+port)), nextSendStreamID: 10}
		if asOperator {
			recordOperator(h, c.ConnectionID())
		} else {
			h.recordIdentity(c.ConnectionID(), h.connGenOf(c.ConnectionID()), gate.TaskIdentity(aTID, [32]byte{}))
		}
		h.Handle(c, encodeTaskControlRequest(t, req))
		if len(c.sendStreams) != 1 {
			t.Fatalf("expected 1 send stream, got %d", len(c.sendStreams))
		}
		return decodeListBody(t, c.sendStreams[0].bytes)
	}
	check := func(who string, b protocol.ListResultBody, runners int, withheld bool) {
		t.Helper()
		if int(b.RunnersLen) != runners || b.RunnersWithheld() != withheld {
			t.Errorf("%s: %d runners, withheld=%v; want %d, withheld=%v", who, b.RunnersLen, b.RunnersWithheld(), runners, withheld)
		}
	}

	check("subtree task without runner_view", listAs(false), 0, true)
	check("operator", listAs(true), 2, false)

	// A global view of tasks no longer shows runners (D3).
	h.Tasks.tasks[aHex].Scope = authority.Scope{
		Base: protocol.ScopeBase_None, VisBasePresent: true, VisBase: protocol.ScopeBase_Global,
	}
	check("global-visibility task without runner_view", listAs(false), 0, true)

	// runner_view shows every runner to a confined task.
	h.Tasks.tasks[aHex].Scope = authority.Scope{}
	h.Tasks.tasks[aHex].Capabilities = protocol.Capability_Spawn | protocol.Capability_RunnerView
	check("subtree task with runner_view", listAs(false), 2, false)
}

// decodeListBody decodes a ListResultBody from raw bytes recorded on a send stream.
func decodeListBody(t *testing.T, raw []byte) protocol.ListResultBody {
	t.Helper()
	var body protocol.ListResultBody
	if err := body.DecodeExact(raw); err != nil {
		t.Fatalf("decodeListBody: %v", err)
	}
	return body
}

// taskIDsFromBody returns a set of task id hex strings from the body.
func taskIDsFromBody(t *testing.T, body protocol.ListResultBody) map[string]bool {
	t.Helper()
	out := make(map[string]bool)
	for _, ti := range body.Tasks {
		out[hex.EncodeToString(ti.Id.Id[:])] = true
	}
	return out
}

// ---------------------------------------------------------------------------
// Task 6: agentCallerCaps + TestTopicsGated
// ---------------------------------------------------------------------------

// makeTestAgentConn builds a *Server with tasks + board and an *agentConn
// with helloed=true and an identity backed by a task in s.tasks holding caps.
// The agentConn.state.Identity() TaskID will match the created task.
func makeTestAgentConn(t *testing.T, caps protocol.Capability) (*Server, *agentConn) {
	t.Helper()
	board := newTestBoard(t)
	tasks := NewTaskStore()

	// Create a task with the desired capability set.
	var protoTID protocol.TaskID
	protoTID.Id = [16]byte{0x10, 0x20, 0x30, 0x40}
	tidHex := hex.EncodeToString(protoTID.Id[:])
	tasks.mu.Lock()
	tasks.tasks[tidHex] = &TaskEntry{
		ID:           tidHex,
		RepoPath:     "r",
		Capabilities: caps,
	}
	tasks.order = append(tasks.order, tidHex)
	tasks.mu.Unlock()

	// Build agentboard RunnerID/TaskID and Attach to get a ConnState.
	var boardRID protocol.RunnerID
	boardRID.Id = [16]byte{1}

	var boardTID protocol.TaskID
	copy(boardTID.Id[:], protoTID.Id[:])

	state := board.Attach(boardRID, boardTID, "testhost", "")

	ac := &agentConn{
		state:   state,
		helloed: true,
	}

	s := &Server{
		Board:       board,
		tasks:       tasks,
		taskHandler: &TaskHandler{Tasks: tasks},
	}
	return s, ac
}

// TestBoardCallerCapsFollowItsRecord: a board caller holds its task record's
// bits, and a connection with no identity holds none. (The board's own
// agentCallerCaps went with the helpers it duplicated; the claim is the
// principal's now.)
func TestBoardCallerCapsFollowItsRecord(t *testing.T) {
	s, _ := makeTestAgentConn(t, protocol.Capability_Spawn|protocol.Capability_FileRead)
	cid := tcid("board-caller")
	s.taskHandler.recordIdentity(cid, s.taskHandler.connGenOf(cid), gate.TaskIdentity(protocol.TaskID{Id: [16]byte{0x10, 0x20, 0x30, 0x40}}, [32]byte{}))
	want := protocol.Capability_Spawn | protocol.Capability_FileRead
	if got := principal(t, s.taskHandler, cid).Held().Caps(); got != want {
		t.Fatalf("board caller holds %#x, want %#x", got, want)
	}
	if got := principal(t, s.taskHandler, tcid("no-identity")).Held().Caps(); got != protocol.Capability_None {
		t.Fatalf("no identity holds %#x, want none", got)
	}
}

// TestTopicsGated verifies the board_observe gate on board_topics FROM A TASK
// PRINCIPAL — the case the agent face used to answer with a status value of its
// own.
//
//   - caller without board_observe → PermissionDenied naming the bit.
//   - caller with it → rows, and retracted_count among them.
//
// The refusal must not be an empty list: zero topics is also the honest answer
// for an empty board, so a collapsed form makes a confined agent debugging
// "my messages aren't arriving" read the denial as "nobody is subscribed".
// PermissionDenied is what separates them now; the old path used
// ListTopicsStatus_Denied, and the two are the same statement on one frame
// family instead of two.
func TestTopicsGated(t *testing.T) {
	publishToBoard := func(t *testing.T, board *agentboard.Board) {
		t.Helper()
		var fromRID protocol.RunnerID
		fromRID.Id = [16]byte{2}
		var fromTID protocol.TaskID
		fromTID.Id[0] = 0xFF
		_, _, _ = board.Send("test.topic", []byte("hello"), fromRID, fromTID, "testhost", "", 0)
	}

	t.Run("no_board_observe_denied", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_Spawn) // no board_observe
		h.Board = newTestBoard(t)
		publishToBoard(t, h.Board)

		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardTopics, RequestId: 1}}
		req.SetBoardTopics(protocol.BoardTopicsRequest{})
		h.Handle(conn, encodeTaskControlRequest(t, req))

		assertPermissionDenied(t, conn, 1, protocol.Capability_BoardObserve)
	})

	t.Run("board_observe_sees_topics", func(t *testing.T) {
		h, conn := makeAgentConn(t, protocol.Capability_BoardObserve)
		conn.autoSendStreams = true
		h.Board = newTestBoard(t)
		publishToBoard(t, h.Board)

		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardTopics, RequestId: 2}}
		req.SetBoardTopics(protocol.BoardTopicsRequest{})
		h.Handle(conn, encodeTaskControlRequest(t, req))

		resp := lastTaskControlResponse(t, conn)
		if resp.Kind != protocol.TaskControlKind_BoardTopics {
			t.Fatalf("kind = %v, want board_topics", resp.Kind)
		}
		bt := resp.BoardTopics()
		if bt == nil {
			t.Fatal("no board_topics variant")
		}
		var body protocol.BoardTopicsBody
		conn.streamBody(t, bt.StreamId, &body)
		if len(body.Topics) == 0 {
			t.Fatalf("topics = %+v, want at least one", body.Topics)
		}
	})
}

// ---------------------------------------------------------------------------
// Task 2: TestResumeCapsOverride
// ---------------------------------------------------------------------------

// markTerminalForTest drives a task to a terminal state (Succeeded) by
// assigning then finishing it. Mirrors the pattern used in resume_test.go.
func markTerminalForTest(t *testing.T, h *TaskHandler, idHex string) {
	t.Helper()
	h.Tasks.Assign(idHex, testRunnerID("runner-x"), RunnerHost{}, "/wt/x", nil, false)
	h.Tasks.Finish(idHex, 0, nil)
	e, ok := h.Tasks.Get(idHex)
	if !ok {
		t.Fatalf("markTerminalForTest: task %q not found", idHex)
	}
	if e.Status != protocol.TaskStatus_Succeeded {
		t.Fatalf("markTerminalForTest: status = %v, want Succeeded", e.Status)
	}
}

// TestResumeCapsOverride covers:
//  1. operator override → caps replaced by intersect(All, requested) = requested.
//  2. plain resume (override=false) → caps UNCHANGED (regression guard).
//  3. limited agent override → caps = intersect(agentCaps, requested).
func TestResumeCapsOverride(t *testing.T) {
	// -----------------------------------------------------------------------
	// Case 1: operator override resume → caps replaced
	// -----------------------------------------------------------------------
	t.Run("operator_override_replaces_caps", func(t *testing.T) {
		h := newTestHandler(t)
		id := h.Tasks.Create("/r", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
			protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: authority.Scope{}},
			"")

		markTerminalForTest(t, h, id)

		// Operator caller: not in h.principals → callerCaps = Capability_All.
		// override=true, requested=FileRead → intersect(All, FileRead) = FileRead.
		if _, err := h.Tasks.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli), GrantUpdate{Caps: true, Scope: false, To: authority.Grant{Caps: protocol.Capability_All & protocol.Capability_FileRead, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		e, ok := h.Tasks.Get(id)
		if !ok {
			t.Fatalf("task %q not found after override resume", id)
		}
		if e.Capabilities != protocol.Capability_FileRead {
			t.Fatalf("override caps = %#x, want FileRead (%#x)", e.Capabilities, protocol.Capability_FileRead)
		}
	})

	// -----------------------------------------------------------------------
	// Case 2: plain resume (override=false) → caps unchanged
	// -----------------------------------------------------------------------
	t.Run("plain_resume_caps_unchanged", func(t *testing.T) {
		h := newTestHandler(t)
		wantCaps := protocol.Capability_Spawn | protocol.Capability_FileRead
		id := h.Tasks.Create("/r", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
			protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: wantCaps, Scope: authority.Scope{}},
			"")

		markTerminalForTest(t, h, id)

		// override=false → Capabilities must stay wantCaps regardless of newCaps arg.
		if _, err := h.Tasks.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli), GrantUpdate{Caps: false, Scope: false, To: authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		e, ok := h.Tasks.Get(id)
		if !ok {
			t.Fatalf("task %q not found after plain resume", id)
		}
		if e.Capabilities != wantCaps {
			t.Fatalf("plain resume changed caps to %#x, want %#x", e.Capabilities, wantCaps)
		}
	})

	// -----------------------------------------------------------------------
	// Case 3: limited agent override → caps = intersect(agentCaps, requested)
	// -----------------------------------------------------------------------
	t.Run("limited_agent_override_intersects", func(t *testing.T) {
		h := newTestHandler(t)

		// Create the agent task holding limited caps (Spawn + FileRead).
		agentCaps := protocol.Capability_Spawn | protocol.Capability_FileRead
		agentTaskIDHex := h.Tasks.Create("/r", "agent", protocol.TaskKind_Oneshot,
			protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
			protocol.RunnerSelector{}, nil, authority.Grant{Caps: agentCaps, Scope: authority.Scope{}},

			"")

		agentTID := hexToTaskID(t, agentTaskIDHex)

		// Create the target task (original caps = All).
		targetID := h.Tasks.Create("/r", "target", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
			protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{}},
			"")

		markTerminalForTest(t, h, targetID)

		// Wire the agent as a principal on a distinct conn.
		agentConnID := objproto.MustParseConnectionID("ws:127.0.0.1:9900-1")
		h.recordIdentity(agentConnID, h.connGenOf(agentConnID), gate.TaskIdentity(agentTID, [32]byte{}))

		// Agent requests All caps with override=true.
		// intersect(agentCaps, All) = agentCaps (agent cannot widen).
		callerCaps := pOf(h, agentConnID).Held().Caps()
		newCaps := callerCaps & protocol.Capability_All
		if _, err := h.Tasks.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), targetID, "", nil, protocol.RunnerSelector{}, "", protocol.CallerOf(protocol.CallerKind_Agent), GrantUpdate{Caps: true, Scope: false, To: authority.Grant{Caps: newCaps, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		e, ok := h.Tasks.Get(targetID)
		if !ok {
			t.Fatalf("task %q not found after agent override resume", targetID)
		}
		if e.Capabilities != agentCaps {
			t.Fatalf("agent override caps = %#x, want agentCaps %#x", e.Capabilities, agentCaps)
		}

		// Verify: agent requesting a cap it lacks → that cap is stripped.
		// FileWrite is NOT in agentCaps → intersect(agentCaps, FileWrite) = None.
		markTerminalForTest(t, h, targetID)
		newCaps2 := callerCaps & protocol.Capability_FileWrite
		if _, err := h.Tasks.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), targetID, "", nil, protocol.RunnerSelector{}, "", protocol.CallerOf(protocol.CallerKind_Agent), GrantUpdate{Caps: true, Scope: false, To: authority.Grant{Caps: newCaps2, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
			t.Fatalf("Resume2: %v", err)
		}
		e2, _ := h.Tasks.Get(targetID)
		if e2.Capabilities != protocol.Capability_None {
			t.Fatalf("agent lacked FileWrite; caps should be None, got %#x", e2.Capabilities)
		}
	})
}

func TestRequiredCap_BoardSubscribers(t *testing.T) {
	got, ok := authority.CentralCap(protocol.TaskControlKind_BoardSubscribers)
	if !ok {
		t.Fatal("board_subscribers missing from authority.CentralCap; an ungated kind is reachable by any helloed agent")
	}
	if got != protocol.Capability_BoardObserve {
		t.Errorf("cap = %v, want board_observe (matching board_topics / board_read)", got)
	}
}

// ---- scope resolution (spec §2 / §2a) ------------------------------------

// scopeFixture builds: P (root) → C (child of P) → G (grandchild of C), plus an
// unrelated task U. Returns the handler and the four id hexes.
func scopeFixture(t *testing.T) (h *TaskHandler, p, c, g, u string) {
	t.Helper()
	h = &TaskHandler{Tasks: NewTaskStore()}
	recordOperator(h, objproto.ConnectionID{})
	// Deliberately NOT Capability_All: a global visibility rank makes
	// visibleToCaller answer all=true and quietly voids every scope assertion
	// below. Tests that want it grant it explicitly.
	caps := protocol.Capability_All &^ protocol.Capability_BoardObserve
	mk := func(prompt string, creator protocol.TaskID) string {
		return h.Tasks.Create("/r", prompt, protocol.TaskKind_Oneshot,
			protocol.CallerOf(protocol.CallerKind_Agent), creator, "", protocol.RunnerSelector{},
			nil, authority.Grant{Caps: caps, Scope: authority.Scope{}},

			"")

	}
	p = mk("p", protocol.TaskID{})
	c = mk("c", hexToTaskID(t, p))
	g = mk("g", hexToTaskID(t, c))
	u = mk("u", protocol.TaskID{})
	return h, p, c, g, u
}

// bindPrincipal points a fake connection id at a task and returns the conn id.
func bindPrincipal(t *testing.T, h *TaskHandler, taskHex string) objproto.ConnectionID {
	t.Helper()
	cid := tcid("ws:127.0.0.1:9999-" + taskHex[:4])
	h.recordIdentity(cid, h.connGenOf(cid), gate.TaskIdentity(hexToTaskID(t, taskHex), [32]byte{}))
	return cid
}

func setScope(t *testing.T, h *TaskHandler, taskHex string, sc authority.Scope) {
	t.Helper()
	if _, ok := h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), taskHex, GrantUpdate{Caps: false, Scope: true, To: authority.Grant{Caps: 0, Scope: sc}}, AuthorityWrite{}); !ok {
		t.Fatalf("SetCaps on %s: task not found", taskHex)
	}
}

func TestScopeSetHonoursBaseAndIDs(t *testing.T) {
	h, p, c, g, u := scopeFixture(t)
	cid := bindPrincipal(t, h, c)

	// subtree (the default): self + descendants, not the parent, not a stranger.
	all, allowed := pOf(h, cid).ActionSet(protocol.Capability_Cancel)
	if all || !allowed[c] || !allowed[g] || allowed[p] || allowed[u] {
		t.Errorf("subtree: all=%v allowed=%v, want {c,g} only", all, allowed)
	}

	// none: self only. Descendants are NOT reachable.
	setScope(t, h, c, authority.Scope{Base: protocol.ScopeBase_None})
	all, allowed = pOf(h, cid).ActionSet(protocol.Capability_Cancel)
	if all || !allowed[c] || allowed[g] || allowed[p] || allowed[u] {
		t.Errorf("none: all=%v allowed=%v, want {c} only", all, allowed)
	}

	// none + ids: self plus exactly the named strangers.
	setScope(t, h, c, authority.Scope{Base: protocol.ScopeBase_None, IDs: []string{u}})
	all, allowed = pOf(h, cid).ActionSet(protocol.Capability_Cancel)
	if all || !allowed[c] || !allowed[u] || allowed[g] {
		t.Errorf("none+ids: all=%v allowed=%v, want {c,u}", all, allowed)
	}

	// subtree + ids: both.
	setScope(t, h, c, authority.Scope{Base: protocol.ScopeBase_Subtree, IDs: []string{u}})
	all, allowed = pOf(h, cid).ActionSet(protocol.Capability_Cancel)
	if all || !allowed[c] || !allowed[g] || !allowed[u] {
		t.Errorf("subtree+ids: all=%v allowed=%v, want {c,g,u}", all, allowed)
	}

	// global: everything, allowed nil.
	setScope(t, h, c, authority.Scope{Base: protocol.ScopeBase_Global})
	if all, allowed = pOf(h, cid).ActionSet(protocol.Capability_Cancel); !all || allowed != nil {
		t.Errorf("global: all=%v allowed=%v, want true/nil", all, allowed)
	}
}

func TestAuthorizeRequiresBothCapAndScope(t *testing.T) {
	h, _, c, _, u := scopeFixture(t)
	cid := bindPrincipal(t, h, c)

	// Cap held, target out of scope.
	if pOf(h, cid).Authorize(protocol.Capability_Cancel, u) {
		t.Error("authorized a stranger while scope is subtree")
	}
	// Target in scope, cap missing.
	h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), c, GrantUpdate{Caps: true, Scope: false, To: authority.Grant{Caps: protocol.Capability_FileRead, Scope: authority.Scope{}}}, AuthorityWrite{}) //nolint:errcheck
	if pOf(h, cid).Authorize(protocol.Capability_Cancel, c) {
		t.Error("authorized cancel without the cancel bit")
	}
	// Both.
	h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), c, GrantUpdate{Caps: true, Scope: false, To: authority.Grant{Caps: protocol.Capability_Cancel, Scope: authority.Scope{}}}, AuthorityWrite{}) //nolint:errcheck
	if !pOf(h, cid).Authorize(protocol.Capability_Cancel, c) {
		t.Error("denied a self-target with the cap held")
	}
	// Operator: no principal, everything.
	if !pOf(h, asOperator(h, objproto.MustParseConnectionID("ws:127.0.0.1:1-0"))).Authorize(protocol.Capability_Cancel, u) {
		t.Error("denied an operator")
	}
}

// A wide visibility rank widens what may be SEEN and must not widen what may
// be DONE. The base spec protected this by keeping info_global out of
// scopeSet; it is now a property of two fields of one value, which is the same
// asymmetry with the fence removed.
func TestVisBaseWidensVisibilityNotAction(t *testing.T) {
	h, _, c, _, u := scopeFixture(t)
	cid := bindPrincipal(t, h, c)
	h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), c, GrantUpdate{Caps: true, Scope: true, To: authority.Grant{Caps: protocol.Capability_Cancel, Scope: authority.Scope{
		Base: protocol.ScopeBase_Subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_Global,
	}}},

		AuthorityWrite{})

	if all, _ := pOf(h, cid).VisibleSet(); !all {
		t.Error("vis_base=global did not widen visibility")
	}
	if all, allowed := pOf(h, cid).ActionSet(protocol.Capability_Cancel); all || allowed[u] {
		t.Error("the visibility rank leaked into the ACTION set")
	}
	if pOf(h, cid).Authorize(protocol.Capability_Cancel, u) {
		t.Error("vis_base=global + cancel authorized a stranger")
	}
}

// Spec §2a: the LIST-only parent hop is justified by the creator relationship,
// so it survives the narrowest base — and never becomes an authorize target.
func TestParentHopSurvivesNoneBaseAndIsNotActionable(t *testing.T) {
	h, p, c, _, _ := scopeFixture(t)
	cid := bindPrincipal(t, h, c)
	setScope(t, h, c, authority.Scope{Base: protocol.ScopeBase_None})

	all, allowed, parentHex := pOf(h, cid).ListVisible()
	if all {
		t.Fatal("a scope=none caller should not see everything")
	}
	if parentHex != p {
		t.Errorf("parentHex = %q, want the creator %q", parentHex, p)
	}
	if allowed[p] {
		t.Error("the parent leaked into the ACCESS set")
	}
	if pOf(h, cid).Authorize(protocol.Capability_Cancel, p) {
		t.Error("the parent hop made the parent actionable")
	}
}

// An explicit ids:<parent> grant is the one way the parent becomes actionable,
// and then it is a full row rather than a redacted hop.
func TestParentInIDsIsActionableAndUnredacted(t *testing.T) {
	h, p, c, _, _ := scopeFixture(t)
	cid := bindPrincipal(t, h, c)
	setScope(t, h, c, authority.Scope{Base: protocol.ScopeBase_None, IDs: []string{p}})

	if !pOf(h, cid).Authorize(protocol.Capability_Cancel, p) {
		t.Error("an explicit ids:<parent> grant did not authorize the parent")
	}
	_, allowed, parentHex := pOf(h, cid).ListVisible()
	if !allowed[p] {
		t.Error("the parent is not in the ACCESS set despite being named")
	}
	if parentHex != "" {
		t.Errorf("parentHex = %q, want empty — the parent is already in allowed "+
			"so it must be listed unredacted, not as a hop", parentHex)
	}
}

// ---- per-capability resolution (2026-08-20 design §2, §4) -----------------

// An override binds the bit in its mask and nothing else, and it never narrows
// what ls shows. Both halves matter: the first is the feature, the second is
// the invariant that keeps a caller from acting on what it cannot see.
func TestScopeSetPerCapability(t *testing.T) {
	h, _, c, g, _ := scopeFixture(t)
	cid := bindPrincipal(t, h, c)
	setScope(t, h, c, authority.Scope{
		Base:      protocol.ScopeBase_Subtree,
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_Cancel, Base: protocol.ScopeBase_None}},
	})

	if _, allowed := pOf(h, cid).ActionSet(protocol.Capability_ExecView); !allowed[g] {
		t.Error("exec_view lost the grandchild; only cancel was overridden")
	}
	if _, allowed := pOf(h, cid).ActionSet(protocol.Capability_Cancel); allowed[g] {
		t.Error("cancel reached the grandchild despite an override of base none")
	}
	if _, allowed := pOf(h, cid).VisibleSet(); !allowed[g] {
		t.Error("visibility narrowed by an action override; overrides bind actions only")
	}
}

// exclude_self removes self from ONE action set. It must not remove self from
// visibility, and must not touch another capability.
func TestExcludeSelfIsPerCapabilityAndNeverHidesSelf(t *testing.T) {
	h, _, c, g, _ := scopeFixture(t)
	cid := bindPrincipal(t, h, c)
	setScope(t, h, c, authority.Scope{
		Base: protocol.ScopeBase_Subtree,
		Overrides: []authority.ScopeOverride{{
			Caps: protocol.Capability_ExecCowrite, Base: protocol.ScopeBase_Subtree, ExcludeSelf: true,
		}},
	})

	if _, allowed := pOf(h, cid).ActionSet(protocol.Capability_ExecCowrite); allowed[c] {
		t.Error("exec_cowrite still reaches self; exclude_self did not apply")
	}
	if _, allowed := pOf(h, cid).ActionSet(protocol.Capability_ExecCowrite); !allowed[g] {
		t.Error("exclude_self also dropped the descendants; it must remove self alone")
	}
	if _, allowed := pOf(h, cid).ActionSet(protocol.Capability_ExecView); !allowed[c] {
		t.Error("exec_view lost self; exclude_self must not leak to another bit")
	}
	if _, allowed := pOf(h, cid).VisibleSet(); !allowed[c] {
		t.Error("self vanished from ls; seeing your own row is orientation, not authority")
	}
}

// A granted id is a disclosed id: it joins the visible set without being
// repeated in vis_ids, which is what lets an override name targets outside the
// base while "never act on what ls denies" still holds.
func TestOverrideIDsAreVisible(t *testing.T) {
	h, _, c, _, u := scopeFixture(t)
	cid := bindPrincipal(t, h, c)
	setScope(t, h, c, authority.Scope{
		Base: protocol.ScopeBase_None, VisBasePresent: true, VisBase: protocol.ScopeBase_None,
		Overrides: []authority.ScopeOverride{{
			Caps: protocol.Capability_Cancel, Base: protocol.ScopeBase_None, IDs: []string{u},
		}},
	})

	if _, allowed := pOf(h, cid).ActionSet(protocol.Capability_Cancel); !allowed[u] {
		t.Error("cancel cannot reach the id its own override names")
	}
	if _, allowed := pOf(h, cid).ActionSet(protocol.Capability_ExecView); allowed[u] {
		t.Error("exec_view reached an id only cancel was granted")
	}
	if _, allowed := pOf(h, cid).VisibleSet(); !allowed[u] {
		t.Error("a granted id is not visible; it was disclosed by the granter and must be listed")
	}
}

// vis_ids are seen and never actionable -- the "watch this sibling, touch
// nothing" grant that otherwise needs an action id plus an override on every
// held bit, where one forgotten bit reaches it.
func TestVisIDsAreVisibleButNotActionable(t *testing.T) {
	h, _, c, _, u := scopeFixture(t)
	cid := bindPrincipal(t, h, c)
	setScope(t, h, c, authority.Scope{Base: protocol.ScopeBase_Subtree, VisIDs: []string{u}})

	if _, allowed := pOf(h, cid).VisibleSet(); !allowed[u] {
		t.Error("vis_ids target is not visible")
	}
	for _, bit := range []protocol.Capability{
		protocol.Capability_Cancel, protocol.Capability_ExecView, protocol.Capability_FileWrite,
	} {
		if _, allowed := pOf(h, cid).ActionSet(bit); allowed[u] {
			t.Errorf("%v reached a view-only target", bit)
		}
	}
}

// vis_base widens what may be SEEN without widening what may be DONE -- the
// asymmetry the base spec kept info_global out of scopeSet to protect, now a
// property of the value rather than a fence around a bit.
func TestVisBaseWidensSightNotAction(t *testing.T) {
	h, _, c, _, u := scopeFixture(t)
	cid := bindPrincipal(t, h, c)
	setScope(t, h, c, authority.Scope{
		Base: protocol.ScopeBase_Subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_Global,
	})

	if all, _ := pOf(h, cid).VisibleSet(); !all {
		t.Error("vis_base global did not widen visibility")
	}
	if all, allowed := pOf(h, cid).ActionSet(protocol.Capability_Cancel); all || allowed[u] {
		t.Errorf("cancel reached an unrelated task: all=%v allowed[u]=%v", all, allowed[u])
	}
}

// Attenuation applies per axis and per capability, and the clamp/refuse split
// is deliberate: ranks lower silently (the historical behaviour), ids refuse
// loudly (a dropped target is a scope the caller did not write).
func TestAttenuateScopePerCapability(t *testing.T) {
	h, _, c, g, u := scopeFixture(t)
	cid := bindPrincipal(t, h, c)
	setScope(t, h, c, authority.Scope{Base: protocol.ScopeBase_Subtree})

	// Rank: a child asking for global under a subtree parent is lowered.
	out, _, ok := h.attenuateScope(cid, authority.Scope{Base: protocol.ScopeBase_Global}, protocol.Capability_All)
	if !ok || out.Base != protocol.ScopeBase_Subtree {
		t.Errorf("base = %v ok = %v, want clamped to subtree", out.Base, ok)
	}

	// Rank, on the visibility axis too.
	out, _, ok = h.attenuateScope(cid, authority.Scope{
		Base: protocol.ScopeBase_Subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_Global,
	}, protocol.Capability_All)
	if !ok || out.VisBase != protocol.ScopeBase_Subtree {
		t.Errorf("vis_base = %v ok = %v, want clamped to subtree", out.VisBase, ok)
	}

	// Ids inside the parent's reach are kept.
	if _, off, ok := h.attenuateScope(cid, authority.Scope{
		Base: protocol.ScopeBase_Subtree, IDs: []string{g},
	}, protocol.Capability_All); !ok {
		t.Errorf("a descendant id was refused: %s", off)
	}

	// Ids outside it are refused, naming the offender rather than dropping it.
	if _, off, ok := h.attenuateScope(cid, authority.Scope{
		Base: protocol.ScopeBase_Subtree, IDs: []string{u},
	}, protocol.Capability_All); ok || off != u {
		t.Errorf("stranger id: ok = %v offender = %q, want refused naming %s", ok, off, u)
	}

	// An override naming a target the parent cannot reach FOR THAT BIT is
	// refused on that override alone.
	if _, _, ok := h.attenuateScope(cid, authority.Scope{
		Base:      protocol.ScopeBase_Subtree,
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_Cancel, Base: protocol.ScopeBase_None, IDs: []string{u}}},
	}, protocol.Capability_All); ok {
		t.Error("an override reached a stranger the parent cannot cancel")
	}
}

// An INCOHERENT value is refused as written, not clamped into something the
// caller never asked for. A merely wide one is not incoherent: an action rank
// above the visibility rank is a grant, and grants are the operator's call.
func TestAttenuateScopeRejectsIncoherentValues(t *testing.T) {
	h, _, c, _, _ := scopeFixture(t)
	cid := bindPrincipal(t, h, c)
	setScope(t, h, c, authority.Scope{Base: protocol.ScopeBase_Subtree})

	if _, _, ok := h.attenuateScope(cid, authority.Scope{Overrides: []authority.ScopeOverride{
		{Caps: protocol.Capability_Cancel}, {Caps: protocol.Capability_Cancel},
	}}, protocol.Capability_All); ok {
		t.Error("accepted intersecting override masks")
	}
	if _, _, ok := h.attenuateScope(cid, authority.Scope{
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_None}},
	}, protocol.Capability_All); ok {
		t.Error("accepted an empty override mask")
	}
	if _, _, ok := h.attenuateScope(cid, authority.Scope{VisBase: protocol.ScopeBase_Global}, protocol.Capability_All); ok {
		t.Error("accepted a vis_base with its presence bit clear")
	}

	// The shape the dropped rule refused: enumerate nothing, act on what you
	// are handed. Clamped against the parent, not rejected.
	out, _, ok := h.attenuateScope(cid, authority.Scope{
		Base: protocol.ScopeBase_None, VisBasePresent: true, VisBase: protocol.ScopeBase_None,
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_ExecView, Base: protocol.ScopeBase_Global}},
	}, protocol.Capability_All)
	if !ok {
		t.Fatal("refused an action rank above the visibility rank")
	}
	if out.VisRank() != protocol.ScopeBase_None {
		t.Errorf("visibility rank = %v, want none — the grant said enumerate nothing", out.VisRank())
	}
}

// ---- cascade (2026-08-20 design §10) --------------------------------------

// The scope half is ONE value gated by ONE bit, overrides included. This is
// pinned because the 2026-08-13 amendment exists precisely because both halves
// were once gated behind the caps bit, which silently reset a task's scope.
func TestResumeKeepsOverridesUnlessScopePresent(t *testing.T) {
	st := NewTaskStore()
	withOverride := authority.Scope{
		Base:      protocol.ScopeBase_Subtree,
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_Cancel, Base: protocol.ScopeBase_None}},
	}
	id := st.Create("/r", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: withOverride},

		"")

	st.Finish(id, 0, nil)

	// scopeOverride = false: the stored scope, overrides and all, is kept.
	if _, err := st.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "p2", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli), GrantUpdate{Caps: false, Scope: false, To: authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	got, _ := st.Get(id)
	if len(got.Scope.Overrides) != 1 {
		t.Fatalf("overrides = %+v, want the stored entry kept", got.Scope.Overrides)
	}

	// scopeOverride = true with an empty list: the only way to clear them, the
	// same shape as writing an empty ids list.
	st.Finish(id, 0, nil)
	if _, err := st.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "p3", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli), GrantUpdate{Caps: false, Scope: true, To: authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree}}}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	got, _ = st.Get(id)
	if len(got.Scope.Overrides) != 0 {
		t.Errorf("overrides = %+v, want cleared by an explicit empty scope", got.Scope.Overrides)
	}
}

// An override may name a bit the task does not hold. It sits inert — authorize
// denies on the missing capability before any scope is resolved — and becomes
// live the moment caps set grants the bit. That is deliberate: a grant
// template outlives the mask it was written for, and the direction is safe
// because an override can only ever narrow.
func TestOverrideForAnUnheldBitIsInertUntilGranted(t *testing.T) {
	h, _, c, g, _ := scopeFixture(t)
	cid := bindPrincipal(t, h, c)

	// Hold exec_view only, but carry an override for cancel as well.
	withOverride := authority.Scope{
		Base:      protocol.ScopeBase_Subtree,
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_Cancel, Base: protocol.ScopeBase_None}},
	}
	if _, ok := h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), c, GrantUpdate{Caps: true, Scope: true, To: authority.Grant{Caps: protocol.Capability_ExecView, Scope: withOverride}}, AuthorityWrite{}); !ok {
		t.Fatal("SetCaps: task not found")
	}

	// Inert: the denial is the missing capability, not the scope.
	if pOf(h, cid).Authorize(protocol.Capability_Cancel, g) {
		t.Error("authorized cancel without the bit")
	}
	if _, allowed := pOf(h, cid).ActionSet(protocol.Capability_ExecView); !allowed[g] {
		t.Error("the cancel override leaked onto exec_view")
	}
	// It is still STORED — an operator reading the task sees the standing rule.
	after, _ := h.Tasks.Get(c)
	if len(after.Scope.Overrides) != 1 {
		t.Fatalf("overrides = %+v, want the inert entry retained", after.Scope.Overrides)
	}

	// Granting the bit makes the standing override apply immediately, without
	// the operator having to restate it.
	if _, ok := h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), c, GrantUpdate{Caps: true, Scope: false, To: authority.Grant{Caps: protocol.Capability_ExecView | protocol.Capability_Cancel, Scope: authority.Scope{}}}, AuthorityWrite{}); !ok {
		t.Fatal("SetCaps: task not found")
	}
	if pOf(h, cid).Authorize(protocol.Capability_Cancel, g) {
		t.Error("cancel reached a descendant; the standing override should have narrowed it to none")
	}
	if !pOf(h, cid).Authorize(protocol.Capability_ExecView, g) {
		t.Error("exec_view lost the descendant it never had an override for")
	}
}

// set_caps had NO validation at all: operator identity was read as a licence to
// write anything, when it is only a licence to GRANT anything. That is how live
// tasks ended up carrying scopes the spawn path would have refused. A client
// cannot produce these — its own merge refuses them — so the gate has to be
// exercised on the server's side of the wire.
func TestSetCapsValidatesConsistencyNotWidth(t *testing.T) {
	for _, tc := range []struct {
		name  string
		scope authority.Scope
	}{
		{"intersecting masks", authority.Scope{Overrides: []authority.ScopeOverride{
			{Caps: protocol.Capability_Cancel | protocol.Capability_BoardPurge},
			{Caps: protocol.Capability_BoardPurge},
		}}},
		{"empty mask", authority.Scope{Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_None}}}},
		{"non-canonical vis_base", authority.Scope{VisBase: protocol.ScopeBase_Global}},
	} {
		if err := authority.Validate(tc.scope); err == nil {
			t.Errorf("%s: accepted, so set_caps would store an undefined value", tc.name)
		}
	}

	// Width is not incoherence. An operator may hand a task more than the
	// operator's own reach, and may hand it action past what it can enumerate.
	wide := authority.Scope{
		Base: protocol.ScopeBase_None, VisBasePresent: true, VisBase: protocol.ScopeBase_None,
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_ExecView, Base: protocol.ScopeBase_Global}},
	}
	if err := authority.Validate(wide); err != nil {
		t.Errorf("refused the board-driven observer shape: %v", err)
	}
}

// hasCap and hasAnyCap are the bit tests these tests read with. The server
// has none: its checks are gate.Principal's and gate.Held's.
func hasCap(have, want protocol.Capability) bool    { return have&want == want }
func hasAnyCap(have, want protocol.Capability) bool { return have&want != 0 }
