package server

import (
	"encoding/hex"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// B1 (spec I8, V3): KillPortForward used to look the forward up twice. When
// the first lookup missed, no bit was checked, and killPortForward's own
// lookup found a forward registered in between and killed it on visibility
// alone. The kill now touches only the forward its permit was checked
// against. The registration is injected between the two lookups through the
// registry's afterGet hook, so the race is deterministic.
func TestKillPortForwardKillsOnlyTheForwardItChecked(t *testing.T) {
	h, conn := makeAgentConn(t, protocol.Capability_FileRead) // no forward bit
	own := h.lookupPrincipal(conn.ConnectionID())
	ownHex := hex.EncodeToString(own.Id[:])
	reg := h.pforwards()
	const id = 1 // the id the next registration gets
	injected := false
	reg.afterGet = func(got uint64, found bool) {
		if got == id && !found && !injected {
			injected = true
			reg.add(&portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: ownHex})
		}
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_KillPortForward, RequestId: 5}}
	req.SetKillPortForward(protocol.KillPortForwardRequest{ForwardId: id})
	h.Handle(conn, encodeTaskControlRequest(t, req))
	reg.afterGet = nil

	if !injected {
		t.Fatal("the hook never injected the forward: the kill did not miss its first lookup")
	}
	resp := lastTaskControlResponse(t, conn)
	if kr := resp.KillPortForward(); kr == nil || kr.Status != protocol.KillPortForwardStatus_NoSuchForward {
		t.Errorf("answer %+v, want no_such_forward: the forward did not exist when it was checked", resp)
	}
	if _, still := reg.get(id); !still {
		t.Error("the forward registered after the check was killed by a caller holding no forward bit")
	}
}

// forwardPermit is the permit RequireForward gives p for forward id, or the
// zero permit when it refuses: how a test reaches killPortForward through the
// same check the request does.
func forwardPermit(p gate.Principal, id uint64) gate.Permit[gate.ForwardDirection] {
	pm, _ := p.RequireForward(id)
	return pm
}

// Review Focus 2: on takeover the old runner connection is still registered
// but displaced, and the forwards whose runner-side state lived on it end.
// While it is the current connection, nothing does.
func TestDisplacedRunnerEndsItsStateForwards(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	recordOperator(h, objproto.ConnectionID{})
	taskHex := addRunningTask(t, h, 0x73, "runner-1")
	oldConn, newConn := tcid("runner-old"), tcid("runner-new")
	h.Registry.Add(&RunnerEntry{ID: oldConn, Identity: testRunnerID("runner-1"), Conn: &fakeConn{id: oldConn}})
	ctrl := newRecordingBidiStream(1)
	pf := &portForward{direction: protocol.PortForwardDirection_Remote, protocolKind: protocol.ForwardProtocol_Tcp,
		taskIDHex: taskHex, runnerID: testRunnerID("runner-1"), control: ctrl}
	pf.setHolder(oldConn.String())
	id := h.pforwards().add(pf)

	h.DropRunnerStateForwards(oldConn)
	if _, ok := h.pforwards().get(id); !ok {
		t.Fatal("a forward was dropped while its runner connection is still the current one")
	}

	h.Registry.Add(&RunnerEntry{ID: newConn, Identity: testRunnerID("runner-1"), Conn: &fakeConn{id: newConn}})
	h.DropRunnerStateForwards(oldConn)
	if _, ok := h.pforwards().get(id); ok {
		t.Fatal("the displaced connection's forward survived")
	}
	if recs := closedRecords(t, ctrl); len(recs) != 1 || recs[0].Reason != protocol.PortForwardCloseReason_RunnerGone {
		t.Fatalf("closed records = %+v, want one runner_gone", recs)
	}
}

// Review Focus 3: a client that closes its control stream while its
// connection is still up (RunForward returning, Ctrl-C) ends its forward
// through the owner permit its registration stored; OnConnGone cannot, the
// connection still has its identity.
func TestClosedControlStreamEndsTheForwardOnALiveConnection(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	taskHex := addRunningTask(t, h, 0x74, "runner-1")
	clientCID := tcid("client-live")
	recordOperator(h, clientCID) // the connection is alive: it has its identity
	ctrl := newRecordingBidiStream(778)
	clientConn := &fakeConn{id: clientCID, nextBidi: ctrl}
	var tid protocol.TaskID
	copyHexToID(t, taskHex, &tid)
	req := &protocol.RegisterPortForwardRequest{TaskId: tid, Direction: protocol.PortForwardDirection_Local,
		TargetPort: 5432, BindPort: 18081}
	req.SetHost(true) // asks no runner
	cond := gate.TestPermit[gate.Condition](taskHex, 0)
	resp := h.handleRegisterPortForward(cond, clientConn, req, clientCID)
	if resp.Status != protocol.OpenPortForwardStatus_Ok {
		t.Fatalf("register: %v", resp.Status)
	}
	_ = ctrl.CloseBoth()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := h.pforwards().get(resp.ForwardId); !ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the forward survived its control stream's close on a live connection")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The internal teardowns act only on their fact: a reap of a task still
// running, and a drop for a connection that still has its identity, leave
// the forward registered.
func TestInternalTeardownRefusedWithoutItsFact(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	taskHex := addRunningTask(t, h, 0x75, "runner-1")
	clientCID := tcid("client-still-up")
	recordOperator(h, clientCID)
	pf := &portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: taskHex,
		control: newRecordingBidiStream(1), clientCxn: &fakeConn{nextStreamID: 1}, clientCID: clientCID}
	id := h.pforwards().add(pf)

	h.reapTaskPortForwards(taskHex)
	h.DropPortForwardsForConn(clientCID, 0)
	if _, ok := h.pforwards().get(id); !ok {
		t.Fatal("a forward was torn down without the fact its teardown is minted from")
	}
	h.ForgetIdentity(clientCID)
	h.DropPortForwardsForConn(clientCID, 0)
	if _, ok := h.pforwards().get(id); ok {
		t.Fatal("the connection's drop after its identity was forgotten left the forward")
	}
}

// Review Focus 1 at the unit level, in make test: a connection's end drops its
// forwards and execs. ConnectionEnded forgets the identity before the drops,
// whose permits are minted from the connection having none; in the other
// order every drop refuses and both outlive the connection. (The same
// property through a real client close is integration
// TestExecRunE2E/an_exec_ends_with_its_clients_connection.)
func TestConnectionEndedDropsWhatTheConnectionHeld(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	taskHex := addRunningTask(t, h, 0x76, "runner-1")
	cid := tcid("client-ending")
	recordOperator(h, cid)
	fid := h.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: taskHex,
		control: newRecordingBidiStream(1), clientCxn: &fakeConn{nextStreamID: 1}, clientCID: cid})
	eid := h.execs().add(&execRun{taskIDHex: taskHex, clientCID: cid, control: newRecordingBidiStream(2)})

	h.ConnectionEnded(cid, 0)

	if h.identityOf(cid) != (gate.Identity{}) {
		t.Error("the identity outlived the connection")
	}
	if _, ok := h.pforwards().get(fid); ok {
		t.Error("the connection's forward outlived it")
	}
	if _, ok := h.execs().get(eid); ok {
		t.Error("the connection's exec outlived it")
	}
}

// Review Focus 5 at the server: a kill permit for forward A, passed with
// forward B's id, ends nothing.
func TestKillPermitForOneForwardDoesNotKillAnother(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	recordOperator(h, objproto.ConnectionID{})
	taskHex := addRunningTask(t, h, 0x77, "runner-1")
	mk := func() uint64 {
		return h.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: taskHex,
			control: newRecordingBidiStream(1), clientCxn: &fakeConn{nextStreamID: 1}})
	}
	a, b := mk(), mk()
	forA := forwardPermit(pOf(h, objproto.ConnectionID{}), a)
	if st := h.killPortForward(forA, b); st != protocol.KillPortForwardStatus_NoSuchForward {
		t.Fatalf("A's permit on B: %v, want no_such_forward", st)
	}
	if _, ok := h.pforwards().get(b); !ok {
		t.Fatal("forward B was killed with A's permit")
	}
	if st := h.killPortForward(forA, a); st != protocol.KillPortForwardStatus_Ok {
		t.Fatalf("A's permit on A: %v, want ok", st)
	}
}

// L3: the registries remove only under a permit covering the entry, checked
// under their own lock.
func TestRegistryRemoveRefusesAnUncoveredEntry(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	fid := h.pforwards().add(&portForward{taskIDHex: "aa"})
	other := gate.EndForward(gate.TestPermit[gate.ForwardDirection]("bb", 0))
	if _, ok := h.pforwards().remove(other, fid); ok {
		t.Fatal("a forward permit for task bb removed task aa's forward")
	}
	if _, ok := h.pforwards().remove(nil, fid); ok {
		t.Fatal("a nil permit removed a forward")
	}
	if _, ok := h.pforwards().get(fid); !ok {
		t.Fatal("the forward is gone")
	}
	eid := h.execs().add(&execRun{taskIDHex: "aa"})
	if _, ok := h.execs().remove(gate.EndExec(gate.TestPermit[gate.ExecKill]("bb", 0)), eid); ok {
		t.Fatal("an exec permit for task bb removed task aa's exec")
	}
	if _, ok := h.execs().get(eid); !ok {
		t.Fatal("the exec is gone")
	}
}

// L4: a Condition permit names the kind that admitted it, so an exec open's
// permit does not register a forward on the same task.
func TestConditionPermitIsForItsKind(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	taskHex := addRunningTask(t, h, 0x78, "runner-1")
	cid := tcid("cond-kind")
	recordOperator(h, cid)
	var tid protocol.TaskID
	copyHexToID(t, taskHex, &tid)
	forExec := gate.TestPermit[gate.Condition](taskHex, uint64(protocol.TaskControlKind_OpenExecRun))
	req := &protocol.RegisterPortForwardRequest{TaskId: tid, Direction: protocol.PortForwardDirection_Local, TargetPort: 5432, BindPort: 18082}
	conn := &fakeConn{id: cid, nextBidi: newRecordingBidiStream(9)}
	if resp := h.handleRegisterPortForward(forExec, conn, req, cid); resp.Status != protocol.OpenPortForwardStatus_NoSuchTask {
		t.Fatalf("an exec open's Condition permit on a registration: %v, want no_such_task", resp.Status)
	}
}

// L2 (Review Focus 4): a client reconnecting on the same cid is a new
// generation. The old connection's teardown ends only the old generation's
// exec and forward, and leaves the new connection's identity and forward.
func TestReusedCIDTeardownEndsOnlyTheOldGeneration(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	taskHex := addRunningTask(t, h, 0x79, "runner-1")
	cid := tcid("reconnecting-client")
	old := h.ConnectionStarted(cid)
	recordOperator(h, cid)
	oldExec := h.execs().add(&execRun{taskIDHex: taskHex, clientCID: cid, clientGen: h.connGenOf(cid), control: newRecordingBidiStream(1)})
	oldFwd := h.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: taskHex,
		control: newRecordingBidiStream(2), clientCxn: &fakeConn{nextStreamID: 1}, clientCID: cid, clientGen: h.connGenOf(cid)})

	h.ConnectionStarted(cid) // the client reconnects before the old teardown runs
	recordOperator(h, cid)
	newFwd := h.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: taskHex,
		control: newRecordingBidiStream(3), clientCxn: &fakeConn{nextStreamID: 1}, clientCID: cid, clientGen: h.connGenOf(cid)})

	h.ConnectionEnded(cid, old)

	if _, ok := h.execs().get(oldExec); ok {
		t.Error("the old connection's exec outlived it")
	}
	if _, ok := h.pforwards().get(oldFwd); ok {
		t.Error("the old connection's forward outlived it")
	}
	if _, ok := h.pforwards().get(newFwd); !ok {
		t.Error("the new connection's forward was ended by the old one's teardown")
	}
	if !h.identityOf(cid).IsOperator() {
		t.Error("the old connection's teardown wiped the new connection's identity")
	}
}

// L1 (Review Focus 5): the task_ended reap runs after the store lock is
// released, so a resume can start the next run first. The reap still ends
// the forward registered on the run that ended, and leaves one registered on
// the new run. A forward registered through handleRegisterPortForward
// records the run it was registered on.
func TestResumeBeforeReapEndsThePreviousRunsForwards(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	taskHex := addRunningTask(t, h, 0x7a, "runner-1")
	setRun := func(run uint32) {
		h.Tasks.mu.Lock()
		h.Tasks.tasks[taskHex].Run = run
		h.Tasks.mu.Unlock()
	}
	setRun(1)
	cid := tcid("run-bound")
	recordOperator(h, cid)
	var tid protocol.TaskID
	copyHexToID(t, taskHex, &tid)
	reg := func(port uint16) uint64 {
		conn := &fakeConn{id: cid, nextBidi: newRecordingBidiStream(trsf.StreamID(port))}
		req := &protocol.RegisterPortForwardRequest{TaskId: tid, Direction: protocol.PortForwardDirection_Local, TargetPort: 5432, BindPort: port}
		req.SetHost(true) // asks no runner
		resp := h.handleRegisterPortForward(conditionPermit(req.TaskId), conn, req, cid)
		if resp.Status != protocol.OpenPortForwardStatus_Ok {
			t.Fatalf("register: %v", resp.Status)
		}
		return resp.ForwardId
	}
	run1 := reg(18083)
	setRun(2) // resumed: Running again, on run 2, before the reap
	run2 := reg(18084)

	h.reapTaskPortForwards(taskHex)

	if _, ok := h.pforwards().get(run1); ok {
		t.Error("the run-1 forward outlived its run")
	}
	if _, ok := h.pforwards().get(run2); !ok {
		t.Error("the run-2 forward was reaped with run 1")
	}
}

// Review after P2b Task 4, I1 and I2: the generation is the connection's
// own. A registration that arrives late on the old connection is recorded
// under the old generation (so the old teardown ends it), and the old
// teardown's exec drop does not refuse the new connection's execs.
func TestGenerationIsTheConnectionsOwn(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	taskHex := addRunningTask(t, h, 0x7c, "runner-1")
	cid := tcid("reconnecting-client-2")
	old := h.ConnectionStarted(cid)
	oldConn := genConn{fakeConn: &fakeConn{id: cid}, gen: old}
	newGen := h.ConnectionStarted(cid)
	if got := h.connGenFor(oldConn); got != old {
		t.Fatalf("the old connection's generation after a reconnect: %d, want its own %d (latest is %d)", got, old, newGen)
	}
	lateOld := h.execs().add(&execRun{taskIDHex: taskHex, clientCID: cid, clientGen: h.connGenFor(oldConn), control: newRecordingBidiStream(1)})
	h.ConnectionEnded(cid, old)
	if _, ok := h.execs().get(lateOld); ok {
		t.Error("an exec the old connection registered late outlived its teardown")
	}
	if id := h.execs().add(&execRun{taskIDHex: taskHex, clientCID: cid, clientGen: newGen, control: newRecordingBidiStream(2)}); id == 0 {
		t.Error("the old connection's drop refused the new connection's exec")
	}
}

// Final review of P2b, I-1: connection A ends, B reconnects on the same cid,
// and A's exec open, still in flight, registers under A's generation. It is
// refused, so nothing of A's outlives both teardowns.
func TestLateExecOfAnEndedGenerationIsRefusedAfterAReconnect(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	taskHex := addRunningTask(t, h, 0x7d, "runner-1")
	cid := tcid("reconnect-late")
	old := h.ConnectionStarted(cid)
	recordOperator(h, cid)
	h.ConnectionEnded(cid, old)
	h.ConnectionStarted(cid)
	recordOperator(h, cid)
	if late := h.execs().add(&execRun{taskIDHex: taskHex, clientCID: cid, clientGen: old, control: newRecordingBidiStream(1)}); late != 0 {
		t.Fatalf("exec %d registered under the ended generation %d after a reconnect", late, old)
	}
}
