package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/pubsub"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/agent-harness/topics"
	"github.com/on-keyday/objtrsf/objproto"
)

// A runner that registered holds a runner identity (authz gate P4, P-1): the
// one the runner routes and pubsub ask about, recorded only once the
// registry accepted its hello.
func TestRunnerRegistrationRecordsRunnerIdentity(t *testing.T) {
	s := New(Config{})
	conn := &fakeConn{id: tcid("runner-ident")}
	rid := testRunnerID("runner-ident")
	msg := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_Hello}
	msg.SetHello(protocol.RunnerHello{Version: 1, MaxTasks: 1, RunnerId: rid})
	if got := s.taskHandler.identityOf(conn.ConnectionID()); got != (gate.Identity{}) {
		t.Fatalf("before the hello: %+v", got)
	}
	s.runnerHandler.Handle(conn, encodeRunnerMessage(t, msg))
	if got := s.taskHandler.identityOf(conn.ConnectionID()); got != gate.RunnerIdentity(rid) {
		t.Fatalf("after the hello: %+v, want the runner identity", got)
	}
}

// JOIN is decided by the subscriber's identity, not its role (P-2): a runner
// and no identity join nothing; the operator and a task are answered as
// before — notifications only with a global visible set, the retired task
// log never, every other topic filtered per publish.
func TestAuthorizeJoinByIdentity(t *testing.T) {
	s := New(Config{})
	h := s.taskHandler
	taskHex := addRunningTask(t, h, 0x31, "runner-1")
	confined := tcid("confined")
	recordTask(t, h, confined, taskHex)
	op := tcid("operator")
	recordOperator(h, op)

	logTopic := "task." + taskHex + ".log"
	cases := []struct {
		name  string
		id    gate.Identity
		allow map[string]bool
	}{
		{"none", gate.Identity{}, map[string]bool{}},
		{"runner", gate.RunnerIdentity(testRunnerID("r")), map[string]bool{}},
		{"operator", h.identityOf(op), map[string]bool{topics.Notifications(): true, topics.TasksStatus(): true, topics.RunnersStatus(): true}},
		{"confined task", h.identityOf(confined), map[string]bool{topics.TasksStatus(): true, topics.RunnersStatus(): true}},
	}
	for _, c := range cases {
		for _, topic := range []string{topics.Notifications(), topics.TasksStatus(), topics.RunnersStatus(), logTopic} {
			g := s.authorizeJoin(c.id, topic)
			if g.Allow != c.allow[topic] {
				t.Errorf("%s JOIN %s: allow = %v, want %v", c.name, topic, g.Allow, c.allow[topic])
			}
			if g.Publish {
				t.Errorf("%s JOIN %s: granted publish", c.name, topic)
			}
		}
	}
}

// joinAsConnection installs the JOIN decision handleConnection installs, for
// a test that subscribes without a handshake: the decision of the identity
// recorded for cid.
func joinAsConnection(s *Server, sub *pubsub.Subscriber, cid objproto.ConnectionID) *pubsub.Subscriber {
	sub.SetAuthorizer(func(topic string) pubsub.JoinGrant {
		return s.authorizeJoin(s.taskHandler.identityOf(cid), topic)
	})
	return sub
}
