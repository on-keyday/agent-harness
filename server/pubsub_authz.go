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
// task — notifications only with a global visibility rank, and task events
// filtered per publish to the tasks its `ls` shows.
func (s *Server) authorizeJoin(id gate.Identity, topic string) pubsub.JoinGrant {
	if !id.Client() {
		return pubsub.JoinGrant{}
	}
	if topic == topics.Notifications() {
		// No snapshot verb to mirror, so refused rather than left silent.
		return pubsub.JoinGrant{Allow: s.seesEverythingAs(id)}
	}
	if strings.HasPrefix(topic, "task.") && strings.HasSuffix(topic, ".log") {
		// The retired task log (A3). Nothing publishes it; refusing the JOIN
		// ends an older `harness-cli logs -f` with an error instead of leaving
		// it waiting on a topic no one will write to.
		return pubsub.JoinGrant{}
	}
	// Everything else filters per publish (runners.status included: `watch`
	// joins it, and a confined `watch` gets no runner rows, as its `ls` does).
	return pubsub.JoinGrant{Allow: true}
}

// seesEverything is `ls`'s test for showing runners: an operator, or a caller
// whose visibility rank is global.
func (s *Server) seesEverything(cid objproto.ConnectionID) bool {
	return s.seesEverythingAs(s.taskHandler.identityOf(cid))
}

func (s *Server) seesEverythingAs(id gate.Identity) bool {
	all, _ := gate.Resolve(gateFacts{s.taskHandler}, id).VisibleSet()
	return all
}

// The per-publish filters of the status topics: whether the subscriber on
// subCID is told about one row. Each asks the predicate its listing asks — one
// predicate for the snapshot and the stream — so a subscriber cannot be told
// about a row its own listing would deny.

// connEventVisibleTo is ConnList's visible set: all for an operator and a
// global visibility rank, else the connections whose principal it shows.
func (s *Server) connEventVisibleTo(subCID objproto.ConnectionID, sc streamingConn) bool {
	all, allowed := gate.Resolve(gateFacts{s.taskHandler}, s.taskHandler.identityOf(subCID)).VisibleSet()
	if all {
		return true
	}
	return s.connInfoFor(sc, allowed, false) != nil
}

func (s *Server) forwardEventVisibleTo(subCID objproto.ConnectionID, pf *portForward) bool {
	return s.taskHandler.forwardVisibleTo(gate.Resolve(gateFacts{s.taskHandler}, s.taskHandler.identityOf(subCID)), pf)
}

func (s *Server) execEventVisibleTo(subCID objproto.ConnectionID, e *execRun) bool {
	return s.taskHandler.execVisibleTo(gate.Resolve(gateFacts{s.taskHandler}, s.taskHandler.identityOf(subCID)), e)
}
