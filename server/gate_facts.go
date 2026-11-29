package server

import (
	"encoding/hex"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// gateFacts is the server state package gate reads, and the only
// gate.Facts implementation.
type gateFacts struct{ h *TaskHandler }

// LiveRecord is the task's record while a connection that proved credKey
// acts through it. A credential's liveness is read here, per request, not
// left to its status: an ended credential keeps its grant, and one whose
// expiry passed is still Active until the deadline watcher ends it
// (credential-tasks D8). The key comparison makes a re-key final for the old
// key (D18): the task stays live, so liveness alone would let a connection
// authenticated with the replaced key keep its authority. A connection that
// proved no key (zero) never matches a credential.
func (f gateFacts) LiveRecord(task protocol.TaskID, credKey [32]byte) (gate.Record, bool) {
	idHex := hex.EncodeToString(task.Id[:])
	t, ok := f.h.Tasks.Get(idHex)
	if !ok {
		return gate.Record{}, false
	}
	if t.Kind == protocol.TaskKind_Credential {
		cur, state, ok := f.h.Tasks.CredentialLive(idHex, time.Now())
		if !ok || state != CredentialLive || cur != credKey {
			return gate.Record{}, false
		}
	}
	return gate.Record{Grant: t.Grant(), Creator: t.CreatorTaskID}, true
}

func (f gateFacts) Children() map[string][]string { return childIndexOf(f.h.Tasks) }

func (f gateFacts) TaskExists(taskHex string) bool {
	_, ok := f.h.Tasks.Get(taskHex)
	return ok
}

// identityOf is who cid authenticated as; a connection whose handshake
// recorded nothing is gate.Identity{}, which holds nothing.
func (h *TaskHandler) identityOf(cid objproto.ConnectionID) gate.Identity {
	h.clientKindsMu.Lock()
	defer h.clientKindsMu.Unlock()
	return h.identities[cid]
}

// recordIdentity is the one write of a connection's identity. Only the
// handshake functions call it (RecordClientIdentity, RecordCredentialIdentity).
func (h *TaskHandler) recordIdentity(cid objproto.ConnectionID, id gate.Identity) {
	h.clientKindsMu.Lock()
	defer h.clientKindsMu.Unlock()
	if h.identities == nil {
		h.identities = make(map[objproto.ConnectionID]gate.Identity)
	}
	h.identities[cid] = id
}

// principalOf is cid's principal. Transitional: the check helpers in
// capabilities.go delegate through it until each handler takes its principal
// from the gate.
func (h *TaskHandler) principalOf(cid objproto.ConnectionID) gate.Principal {
	return gate.Resolve(gateFacts{h}, h.identityOf(cid))
}

// actorHex is the hex id of the task p acts as, "" for the operator and for
// no identity. Attribution and self-comparison only.
func actorHex(p gate.Principal) string {
	a := p.Actor()
	if a.Id == ([16]byte{}) {
		return ""
	}
	return hex.EncodeToString(a.Id[:])
}

// caller is a request's principal with the connection it arrived on, for a
// handler that also attributes by connection (its client kind, its log
// lines). Only its Principal decides anything.
type caller struct {
	gate.Principal
	cid objproto.ConnectionID
}

func callerOf(c *call) caller { return caller{c.Principal, c.Conn().ConnectionID()} }
