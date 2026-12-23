package server

import (
	"strings"

	"github.com/on-keyday/agent-harness/pubsub"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/agent-harness/topics"
	"github.com/on-keyday/objtrsf/objproto"
)

// authorizeJoin decides one pubsub JOIN for a connection that authenticated
// as id (spec 2026-10-27-pubsub-authorization; authz gate P4, P-2).
//
// Decided by the identity, not the handshake role. A runner identity and no
// identity join nothing: a runner's one topic, its task's log, was retired in
// A3 (A-D30), and a connection whose handshake recorded nothing holds nothing.
// No connection is granted Publish, so nothing a subscriber writes on its
// stream reaches a topic; every topic's publisher is the server.
//
// A credential connection joins under the client's rules (credential-tasks
// D10): it has a principal task, so the visibility helpers answer for that
// task — notifications only with notify_view, filtered per publish to the tasks
// in its scope, and task events to the tasks its `ls` shows.
func (s *Server) authorizeJoin(id gate.Identity, topic string) pubsub.JoinGrant {
	if !id.Client() {
		return pubsub.JoinGrant{}
	}
	if topic == topics.Notifications() {
		// No snapshot verb to mirror, so refused rather than left silent.
		return pubsub.JoinGrant{Allow: s.notifyViewAs(id).Held()}
	}
	if strings.HasPrefix(topic, "task.") && strings.HasSuffix(topic, ".log") {
		// The retired task log (A3). Nothing publishes it; refusing the JOIN
		// ends an older `harness-cli logs -f` with an error instead of leaving
		// it waiting on a topic no one will write to.
		return pubsub.JoinGrant{}
	}
	// Everything else filters per publish (runners.status included: `watch`
	// joins it, and a `watch` gets the runner rows its runner view shows, as
	// its `ls` does).
	return pubsub.JoinGrant{Allow: true}
}

// seesRunner is `ls`'s test for showing a runner, asked per publish of
// runners.status: the same gate value runnersFor takes (runner_view), of the
// key the event's runner registered with.
func (s *Server) seesRunner(cid objproto.ConnectionID, key []byte) bool {
	return s.runnerViewAs(s.taskHandler.identityOf(cid)).Shows(key)
}

func (s *Server) runnerViewAs(id gate.Identity) gate.RunnerView {
	return gate.Resolve(gateFacts{s.taskHandler}, id).RunnerView()
}

// notifyView is what of the notifications topic the subscriber on cid may
// read (notify_view and its scope). The JOIN, each publish and the backlog
// replay ask this one value, so none can show what another withholds.
func (s *Server) notifyView(cid objproto.ConnectionID) gate.NotifyView {
	return s.notifyViewAs(s.taskHandler.identityOf(cid))
}

func (s *Server) notifyViewAs(id gate.Identity) gate.NotifyView {
	return gate.Resolve(gateFacts{s.taskHandler}, id).NotifyView()
}

// The per-publish filters of the status topics: whether the subscriber on
// subCID is told about one row. Each asks the predicate its listing asks — one
// predicate for the snapshot and the stream — so a subscriber cannot be told
// about a row its own listing would deny.

// connEventVisibleTo is ConnList's rule for one row: connViewOf the
// subscriber, asked of the connection the event is about.
func (s *Server) connEventVisibleTo(subCID objproto.ConnectionID, sc streamingConn) bool {
	return s.connInfoFor(sc, connViewOf(gate.Resolve(gateFacts{s.taskHandler}, s.taskHandler.identityOf(subCID)))) != nil
}

func (s *Server) forwardEventVisibleTo(subCID objproto.ConnectionID, pf *portForward) bool {
	return s.taskHandler.forwardVisibleTo(gate.Resolve(gateFacts{s.taskHandler}, s.taskHandler.identityOf(subCID)), pf)
}

func (s *Server) execEventVisibleTo(subCID objproto.ConnectionID, e *execRun) bool {
	return s.taskHandler.execVisibleTo(gate.Resolve(gateFacts{s.taskHandler}, s.taskHandler.identityOf(subCID)), e)
}
