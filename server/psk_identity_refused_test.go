package server

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// A handshake the gate accepted but whose identity was not recorded
// (pskDispatchIdentity answered false) must leave the connection admitting
// nothing. The gate was already authed by then, and a connection with no
// principal recorded is the operator to callerCaps: a message pipelined behind
// the PskAuthRequest, still queued when the close starts, would otherwise be
// dispatched with the operator's authority.

func TestGateRefusedIdentityAdmitsNothing(t *testing.T) {
	g := newPSKGate()
	transcript := []byte("transcript")
	hello := buildPskAuthData(t, buildOperatorReq(nil, transcript))
	if _, _, accepted := g.Check(hello, transcript, func([]byte) {}); accepted == nil {
		t.Fatal("the gate refused an operator hello with no PSK configured")
	}
	g.RefuseIdentity()

	if g.Authed() {
		t.Error("the gate is still authed after its identity was refused")
	}
	tc := []byte{byte(appwire.AppKind_TaskControl), byte(protocol.TaskControlKind_CredentialIssue)}
	if g.AllowsMessage(tc) {
		t.Error("task control admitted after the identity was refused")
	}
	if g.AllowsMessage([]byte{byte(appwire.AppKind_Pubsub), 0}) {
		t.Error("pubsub admitted after the identity was refused")
	}
	isPSK, _, accepted := g.Check(hello, transcript, func([]byte) {})
	if isPSK || accepted != nil {
		t.Error("a second PskAuthRequest was taken as a second try")
	}
	if g.Authed() {
		t.Error("a second PskAuthRequest re-opened the gate")
	}
}

// The end-to-end falsifier: an agent the gate accepts and the recorder refuses
// (what a ticket revoked between the two is), with a credential issue pipelined
// right behind it. The recorder here first records the operator, the worst a
// connection could be left as, so a dispatched issue would succeed. Whether the receive loop
// hands the queued message over after the close is a random select, so the
// attempt is repeated; any one dispatch creates a credential task.
func TestPipelinedRequestBehindRefusedIdentityIsNotDispatched(t *testing.T) {
	ctx, e := startPubsubAuthzServer(t)
	rid, ticket := testRunnerID("refused"), [16]byte{7, 7}
	id := e.s.Tasks().Create("repo", "", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{}, "")
	boardRegisterTask(e.s.Board, rid, id, ticket, "", agentboard.NewConversation)
	e.s.dispatcher.RecordAgentIdentity = func(cid objproto.ConnectionID, conn ConnHandle, _ *protocol.AgentAuth) protocol.ClientHelloStatus {
		e.s.taskHandler.RecordOperatorIdentity(cid, conn, protocol.ClientSurface_Cli)
		return protocol.ClientHelloStatus_BadTicket
	}
	_, pub := newCredentialKey(t)
	issue := protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_CredentialIssue}}
	issue.SetCredentialIssue(protocol.CredentialIssueRequest{Pubkey: pub, TtlMs: uint64(time.Hour / time.Millisecond)})
	issueBytes := issue.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})

	const attempts = 40
	for i := 0; i < attempts; i++ {
		pc, err := cli.DialPeerConn(ctx, e.cid)
		if err != nil {
			t.Fatal(err)
		}
		pc.Start(ctx)
		transcript := pc.Connection().GetTranscript()
		req := buildAgentBinderReq(ticket, transcript, rid, taskIDFromHex(id))
		if _, _, err := pc.Connection().SendMessage(buildPskAuthData(t, req)); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 4; j++ {
			if _, _, err := pc.Connection().SendMessage(issueBytes); err != nil {
				break
			}
		}
		select {
		case <-pc.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("the server did not close a connection whose identity it refused")
		}
		pc.Close()
	}
	time.Sleep(300 * time.Millisecond) // past any dispatch still running
	for _, task := range e.s.Tasks().List(0) {
		if task.Kind == protocol.TaskKind_Credential {
			t.Fatalf("a request pipelined behind a refused identity was dispatched: credential %s was issued", task.ID)
		}
	}
}
