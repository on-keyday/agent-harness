package runner

import (
	"net/netip"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// TestProxyRequestTaskIDIsNotChecked: the runner no longer consults its task
// registry. A ProxyRequest's task_id is only claimed; the server authenticates
// what comes through, and a credential client on the host has a task id the
// runner never ran.
func TestProxyRequestTaskIDIsNotChecked(t *testing.T) {
	st := &proxyHandlerState{
		serverCID:     objproto.NewConnectionID("ws", netip.MustParseAddrPort("127.0.0.1:8539"), 1),
		hasServerConn: true,
	}
	var taskID protocol.TaskID
	taskID.Id[0] = 0xAA
	agentCID := objproto.NewConnectionID("ws", netip.MustParseAddrPort("127.0.0.1:55001"), 2)
	if got := st.validateProxyRequest(agentCID, taskID).Status; got != protocol.ProxyEstablishStatus_Ok {
		t.Fatalf("status = %v; want Ok for a task this runner does not run", got)
	}
}

// TestChainedRelaysForDifferentSlotsRunSideBySide: each answer reaches the
// request for the slot it names, whatever order they arrive in.
func TestChainedRelaysForDifferentSlotsRunSideBySide(t *testing.T) {
	var sess Session
	ch1, err := sess.BeginChainedRelay(1)
	if err != nil {
		t.Fatal(err)
	}
	ch2, err := sess.BeginChainedRelay(2)
	if err != nil {
		t.Fatalf("a second slot was refused while the first waits: %v", err)
	}
	if !sess.DeliverChainedRelayResponse(protocol.ChainedRelayResponse{Status: protocol.ChainedRelayStatus_HopSetupFailed, SlotId: 2}) {
		t.Fatal("answer for slot 2 found no waiter")
	}
	select {
	case r := <-ch1:
		t.Fatalf("slot 1 received slot 2's answer %v", r)
	default:
	}
	if r := <-ch2; r.Status != protocol.ChainedRelayStatus_HopSetupFailed {
		t.Fatalf("slot 2 got %v", r.Status)
	}
	if !sess.DeliverChainedRelayResponse(protocol.ChainedRelayResponse{Status: protocol.ChainedRelayStatus_Direct, SlotId: 1}) {
		t.Fatal("answer for slot 1 found no waiter")
	}
	if r := <-ch1; r.Status != protocol.ChainedRelayStatus_Direct {
		t.Fatalf("slot 1 got %v", r.Status)
	}
}

// TestEndChainedRelayDropsALateResponse: once a ceremony stops waiting, an
// answer for its slot has no waiter.
func TestEndChainedRelayDropsALateResponse(t *testing.T) {
	var sess Session
	if _, err := sess.BeginChainedRelay(3); err != nil {
		t.Fatal(err)
	}
	sess.EndChainedRelay(3)
	if sess.DeliverChainedRelayResponse(protocol.ChainedRelayResponse{Status: protocol.ChainedRelayStatus_Direct, SlotId: 3}) {
		t.Fatal("an answer after EndChainedRelay was delivered")
	}
}
