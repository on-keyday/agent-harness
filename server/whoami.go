package server

import (
	"encoding/hex"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// handleWhoami answers whoami: what the server enforces for this connection.
func (h *TaskHandler) handleWhoami(c *call) {
	req := c.Req()
	conn := c.Conn()
	cid := conn.ConnectionID()
	// Self-introspection: report what the SERVER enforces for THIS
	// connection. No cap gate — the answer is the caller's own identity,
	// resolved from the connection principal (never from request bytes),
	// so an unprivileged (Capability_None) agent can still ask.
	pid := c.Actor()
	caps := c.Held().Caps()
	var creator protocol.TaskID
	// An operator has no principal task and therefore no stored scope; its
	// effective one is global, which is what scopeSet already answers.
	scope := authority.Scope{Base: protocol.ScopeBase_Global}
	// Likewise its delegation bound is unbounded, as its caps are all.
	delegCaps, delegScope := protocol.Capability_All, authority.Scope{Base: protocol.ScopeBase_Global}
	// The root's spawn limits are all unbounded, the zero values.
	var spawnDepth, maxDesc, room protocol.SpawnLimit
	var descendants uint32
	// 0 unless the principal is a credential task (credential-tasks).
	var credExpires uint64
	if !c.IsOperator() {
		delegCaps, delegScope = protocol.Capability_None, authority.Scope{Base: protocol.ScopeBase_None}
		if t, ok := h.ownTask(c.Principal); ok {
			creator = t.CreatorTaskID
			scope = t.Scope
			delegCaps, delegScope = t.DelegateCaps, t.DelegateScope
			spawnDepth, maxDesc = t.SpawnDepth, t.MaxDescendants
			descendants, room = h.ownSpawnStatus(c.Principal)
			if t.Kind == protocol.TaskKind_Credential {
				credExpires = unixNano(t.ExpiresAt)
			}
		}
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_Whoami, RequestId: req.Header.RequestId}
	w := protocol.WhoAmIResponse{
		PrincipalTaskId: pid,
		CreatorTaskId:   creator,
		Capabilities:    caps,
		Scope:           scope.ToWire(),
		Overrides:       scope.OverridesToWire(),
		OverridesLen:    uint8(len(scope.Overrides)),
		DelegateCaps:    delegCaps,
		DelegateScope:   delegScope.ToWire(),
		SpawnDepth:      spawnDepth,
		MaxDescendants:  maxDesc,
		Descendants:     descendants,
		SpawnRoom:       room,
		// Who THIS connection acts for, so a script can tell a credential
		// from an agent (both have a principal task), and its program.
		Caller:              h.lookupCaller(cid),
		CredentialExpiresAt: credExpires,
	}
	if pid.Id != ([16]byte{}) {
		w.ActionOverlap = authority.ActionOverlap(hex.EncodeToString(pid.Id[:]), caps, scope, h.childIndex())
	}
	// Which commit THIS server is running. Ungated with the rest of the
	// answer: a build id is not authority, and the caller who most needs it
	// is whoever is diagnosing a version skew — including a confined agent
	// whose own binary is bind-mounted and frozen.
	w.SetServerRevision([]byte(h.ServerRevision))
	w.SetServerDirty(h.ServerDirty)
	// Always sent, stamped or not: an unstamped build says so itself.
	w.SetServerOrderPresent(true)
	w.SetServerOrder(h.ServerOrder)
	if t, ok := h.ownTask(c.Principal); ok {
		w.Owner = t.Owner
		w.SetOwnerName([]byte(h.Tasks.UserName(t.Owner)))
	}
	resp.SetWhoami(w)
	out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	conn.SendMessage(out) //nolint:errcheck
}
