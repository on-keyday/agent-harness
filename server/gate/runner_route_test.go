package gate

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

type runnerConn struct{ id objproto.ConnectionID }

func (c runnerConn) ConnectionID() objproto.ConnectionID { return c.id }

// recordingRoutes routes every kind it is given to one handler that records
// what the Router handed it.
type routed struct {
	kind    protocol.RunnerMessageType
	forward RunnerForwardReport
	exec    RunnerExecReport
	task    RunnerTaskReport
	grant   RunnerDataPlaneReport
}

func runnerRouterFor(f Facts, names map[protocol.RunnerMessageType]func(*protocol.RunnerMessage) Owned, got *[]routed) *RunnerRouter[runnerConn] {
	routes := map[protocol.RunnerMessageType]RunnerRoute[runnerConn]{}
	for k, n := range names {
		routes[k] = RunnerRoute[runnerConn]{Names: n, Handle: func(c *RunnerCall[runnerConn]) {
			*got = append(*got, routed{c.Msg().Kind, c.ForwardReport(), c.ExecReport(), c.TaskReport(), c.DataPlaneReport()})
		}}
	}
	return NewRunnerRouter(f, routes)
}

func TestRunnerRouterChecksTheOwner(t *testing.T) {
	f := newFakeFacts()
	a, b := runnerConn{objproto.MustParseConnectionID("ws:127.0.0.1:9300-1")}, runnerConn{objproto.MustParseConnectionID("ws:127.0.0.1:9300-2")}
	task := protocol.TaskID{Id: [16]byte{0x71}}
	rA := protocol.RunnerID{Id: [16]byte{0xa}}
	f.rf.owns[a.id.String()+"|"+hexOf(task)] = true
	f.forwards[5] = ForwardFacts{ID: 5, TaskHex: hexOf(task), RunnerCID: a.id.String()}
	f.execs[6] = ExecFacts{ID: 6, TaskHex: hexOf(task), RunnerID: rA}
	f.runners[a.id] = rA
	ended := protocol.TaskID{Id: [16]byte{0x72}} // owned by nobody now, run last on rA
	f.rf.last[hexOf(ended)] = rA
	grant := [16]byte{0xd1}
	f.rf.grants[grant] = a.id
	f.rf.awaited[awaitKey(a.id, AnswerEstablishRelay, 0)] = true

	var got []routed
	r := runnerRouterFor(f, map[protocol.RunnerMessageType]func(*protocol.RunnerMessage) Owned{
		protocol.RunnerMessageType_TaskStarted:            func(*protocol.RunnerMessage) Owned { return OwnedTask(task) },
		protocol.RunnerMessageType_TaskUsage:              func(*protocol.RunnerMessage) Owned { return OwnedRanTask(ended) },
		protocol.RunnerMessageType_ForwardEnded:           func(*protocol.RunnerMessage) Owned { return OwnedForward(5) },
		protocol.RunnerMessageType_ExecRunFinished:        func(*protocol.RunnerMessage) Owned { return OwnedExec(6) },
		protocol.RunnerMessageType_DataPlaneFinished:      func(*protocol.RunnerMessage) Owned { return OwnedDataPlane(grant) },
		protocol.RunnerMessageType_EstablishRelayResponse: func(*protocol.RunnerMessage) Owned { return AnswersRequest(AnswerEstablishRelay, 0) },
		protocol.RunnerMessageType_Hello:                  func(*protocol.RunnerMessage) Owned { return Self() },
		protocol.RunnerMessageType_Heartbeat:              func(*protocol.RunnerMessage) Owned { return Dead() },
		protocol.RunnerMessageType_TaskAccepted:           func(*protocol.RunnerMessage) Owned { return Owned{} },
	}, &got)
	kinds := []protocol.RunnerMessageType{protocol.RunnerMessageType_TaskStarted, protocol.RunnerMessageType_ForwardEnded,
		protocol.RunnerMessageType_ExecRunFinished, protocol.RunnerMessageType_DataPlaneFinished,
		protocol.RunnerMessageType_EstablishRelayResponse, protocol.RunnerMessageType_TaskUsage}
	for _, k := range kinds {
		r.Serve(b, &protocol.RunnerMessage{Kind: k})
	}
	r.Serve(b, &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_Heartbeat})
	r.Serve(b, &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_TaskAccepted}) // names nothing
	if len(got) != 0 {
		t.Fatalf("messages from a runner that owns nothing were handled: %+v", got)
	}
	for _, k := range kinds {
		r.Serve(a, &protocol.RunnerMessage{Kind: k})
	}
	if len(got) != len(kinds) {
		t.Fatalf("the owner's messages: %d handled, want %d", len(got), len(kinds))
	}
	if !got[1].forward.CoversForward(f.forwards[5]) || got[1].forward.CoversForward(ForwardFacts{ID: 9, RunnerCID: a.id.String()}) {
		t.Error("forward_ended's report does not cover exactly its forward")
	}
	if !got[2].exec.CoversExec(f.execs[6]) || got[2].exec.CoversExec(ExecFacts{ID: 7}) {
		t.Error("exec_run_finished's report does not cover exactly its exec")
	}
	if !got[0].task.Covers(hexOf(task)) || got[0].task.Covers("other") {
		t.Error("the task report does not cover exactly its task")
	}
	if !got[3].grant.Covers(grant) || got[3].grant.Covers([16]byte{1}) {
		t.Error("the data-plane report does not cover exactly its grant")
	}
	if !got[5].task.Covers(hexOf(ended)) || got[5].task.Covers(hexOf(task)) {
		t.Error("the ended task's report does not cover exactly it")
	}
	// Self is the sender alone: always handled.
	r.Serve(b, &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_Hello})
	if len(got) != len(kinds)+1 {
		t.Error("a Self message was not handled")
	}
	// A zero report covers nothing.
	var zero routed
	if zero.forward.CoversForward(f.forwards[5]) || zero.exec.CoversExec(f.execs[6]) || zero.task.Covers(hexOf(task)) || zero.grant.Covers(grant) {
		t.Error("a zero report covers something")
	}
}

func TestAcceptAnswer(t *testing.T) {
	f := newFakeFacts()
	a, b := objproto.MustParseConnectionID("ws:127.0.0.1:9301-1"), objproto.MustParseConnectionID("ws:127.0.0.1:9301-2")
	f.rf.awaited[awaitKey(a, AnswerTelemetry, 4)] = true
	if !AcceptAnswer(f, a, AnswerTelemetry, 4) || AcceptAnswer(f, b, AnswerTelemetry, 4) || AcceptAnswer(f, a, AnswerTelemetry, 5) {
		t.Error("AcceptAnswer does not follow the awaited (connection, request)")
	}
}

func TestNewRunnerRouterRefusesAnIncompleteRoute(t *testing.T) {
	for name, rt := range map[string]RunnerRoute[runnerConn]{
		"nil Names":  {Handle: func(*RunnerCall[runnerConn]) {}},
		"nil Handle": {Names: func(*protocol.RunnerMessage) Owned { return Self() }},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			NewRunnerRouter(newFakeFacts(), map[protocol.RunnerMessageType]RunnerRoute[runnerConn]{protocol.RunnerMessageType_Hello: rt})
		}()
	}
}
