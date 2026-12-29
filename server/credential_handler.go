package server

import (
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// The credential verbs (docs/superpowers/specs/2026-11-21-credential-tasks-design.md):
// issue creates a credential task from a public key (D13), re-key registers a
// new key and expiry on one (D18). Both need credential_issue, checked
// centrally (authority.CentralCap); the attenuation and the target gates are here.

// handleCredentialIssue / handleCredentialRekey read the request's grant
// conditions first (grant conditions C6), off the receive loop when a stream
// is named; req is the decoded frame, so an owned copy goes there.
func (h *TaskHandler) handleCredentialIssue(conn ConnHandle, requestID uint32, cid objproto.ConnectionID, p gate.Principal, req *protocol.CredentialIssueRequest) {
	own, err := ownCopy(req)
	if err != nil {
		discardStream(conn, req.GrantConditionsStreamId)
		h.sendCredential(conn, protocol.TaskControlKind_CredentialIssue, requestID, credentialRefusal(protocol.CredentialStatus_BadGrantConditions, "%s", err.Error()))
		return
	}
	withGrantConditions(conn, own.GrantConditionsStreamId, func(err error) {
		h.sendCredential(conn, protocol.TaskControlKind_CredentialIssue, requestID, credentialRefusal(protocol.CredentialStatus_BadGrantConditions, "%s", err.Error()))
	}, func(conds protocol.GrantConditions) {
		h.sendCredential(conn, protocol.TaskControlKind_CredentialIssue, requestID, h.credentialIssue(p, h.lookupCaller(cid), own, time.Now(), conds))
	})
}

func (h *TaskHandler) handleCredentialRekey(conn ConnHandle, requestID uint32, p gate.Principal, req *protocol.CredentialRekeyRequest) {
	own, err := ownCopy(req)
	if err != nil {
		discardStream(conn, req.GrantConditionsStreamId)
		h.sendCredential(conn, protocol.TaskControlKind_CredentialRekey, requestID, credentialRefusal(protocol.CredentialStatus_BadGrantConditions, "%s", err.Error()))
		return
	}
	withGrantConditions(conn, own.GrantConditionsStreamId, func(err error) {
		h.sendCredential(conn, protocol.TaskControlKind_CredentialRekey, requestID, credentialRefusal(protocol.CredentialStatus_BadGrantConditions, "%s", err.Error()))
	}, func(conds protocol.GrantConditions) {
		h.sendCredential(conn, protocol.TaskControlKind_CredentialRekey, requestID, h.credentialRekey(p, own, time.Now(), conds))
	})
}

func (h *TaskHandler) sendCredential(conn ConnHandle, kind protocol.TaskControlKind, requestID uint32, r protocol.CredentialResponse) {
	resp := protocol.TaskControlResponse{Kind: kind, RequestId: requestID}
	if kind == protocol.TaskControlKind_CredentialIssue {
		resp.SetCredentialIssue(r)
	} else {
		resp.SetCredentialRekey(r)
	}
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

func credentialRefusal(st protocol.CredentialStatus, format string, args ...any) protocol.CredentialResponse {
	r := protocol.CredentialResponse{Status: st}
	if format != "" {
		r.SetMessage([]byte(fmt.Sprintf(format, args...)))
	}
	return r
}

// credentialTTL is ttl_ms as a duration: required, and at most
// CredentialMaxTTL (D7). Compared in milliseconds, so a huge ttl_ms cannot
// overflow into a short Duration.
func credentialTTL(ms uint64) (time.Duration, *protocol.CredentialResponse) {
	if ms == 0 {
		r := credentialRefusal(protocol.CredentialStatus_TtlInvalid, "an expiry is required: pass a ttl")
		return 0, &r
	}
	if ms > uint64(CredentialMaxTTL/time.Millisecond) {
		r := credentialRefusal(protocol.CredentialStatus_TtlTooLong, "a ttl of %d ms exceeds the server's bound of %d days",
			ms, CredentialMaxTTL/(24*time.Hour))
		return 0, &r
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// credentialKeyRefusal is bad_pubkey for a key no credential may hold
// (credentialKeyUsable).
func credentialKeyRefusal(pub [32]byte) *protocol.CredentialResponse {
	if credentialKeyUsable(pub) {
		return nil
	}
	r := credentialRefusal(protocol.CredentialStatus_BadPubkey,
		"not a usable Ed25519 public key: off the curve, non-canonical, or of small order")
	return &r
}

// credentialNameMax bounds a task name (D21).
const credentialNameMax = 64

// credentialNameRefusal is bad_name for a name no task may carry: over
// credentialNameMax bytes, not UTF-8, or holding a C0, DEL or C1 control
// character. A name is the issuer's text and is printed in operators'
// terminals (ls, credential ls, a board message's sender), so it is refused
// here, as a progress line is (validateProgressText), not sanitized into
// something the issuer did not write.
func credentialNameRefusal(name []byte) *protocol.CredentialResponse {
	why := taskNameProblem(name)
	if why == "" {
		return nil
	}
	r := credentialRefusal(protocol.CredentialStatus_BadName, "%s", why)
	return &r
}

// maskedRefusal is masked_cap when a grant half the request writes names a
// bit no credential may hold (D14). Refused rather than masked: a typed grant
// either takes effect or errors. The store masks too, as the last line.
func maskedRefusal(caps protocol.Capability) *protocol.CredentialResponse {
	if m := caps & CredentialMaskedCaps; m != 0 {
		r := credentialRefusal(protocol.CredentialStatus_MaskedCap, "a credential can never hold %s", authority.CapsLabel(m))
		return &r
	}
	return nil
}

// issueGrantRequest / rekeyGrantRequest read the request as a grant request
// with its grant conditions on the scope it writes (an issue always does, a
// rekey behind scope_present). A refused body is a *BadGrantConditionsError.
func issueGrantRequest(req *protocol.CredentialIssueRequest, conds protocol.GrantConditions, namer authority.RunnerNamer) (grantRequest, error) {
	r := grantRequest{
		Caps: req.RequestedCaps, Scope: authority.ScopeFromWire(req.Scope, req.Overrides),
		DelegateCaps: req.DelegateCaps, DelegateScope: authority.ScopeFromWire(req.DelegateScope, nil),
		SpawnDepth: req.SpawnDepth, MaxDescendants: req.MaxDescendants,
	}
	if err := conditionsOnto(&r.Scope, conds, true, namer); err != nil {
		return grantRequest{}, err
	}
	return r, nil
}

func rekeyGrantRequest(req *protocol.CredentialRekeyRequest, conds protocol.GrantConditions, namer authority.RunnerNamer) (grantRequest, error) {
	r := grantRequest{
		Caps: req.RequestedCaps, Scope: authority.ScopeFromWire(req.Scope, req.Overrides),
		DelegateCaps: req.DelegateCaps, DelegateScope: authority.ScopeFromWire(req.DelegateScope, nil),
		CapsPresent: req.CapsPresent(), ScopePresent: req.ScopePresent(),
		DelegateCapsPresent: req.DelegateCapsPresent(), DelegateScopePresent: req.DelegateScopePresent(),
		SpawnDepth: req.SpawnDepth, MaxDescendants: req.MaxDescendants,
		SpawnDepthPresent: req.SpawnDepthPresent(), MaxDescendantsPresent: req.MaxDescendantsPresent(),
	}
	if err := conditionsOnto(&r.Scope, conds, req.ScopePresent(), namer); err != nil {
		return grantRequest{}, err
	}
	return r, nil
}

func credentialOK(id string, expiresAt time.Time) protocol.CredentialResponse {
	return protocol.CredentialResponse{Status: protocol.CredentialStatus_Ok, TaskId: taskIDFromHex(id), ExpiresAt: unixNano(expiresAt)}
}

// credentialIssue creates a credential task through the spawn grant path
// (D13): a child of the caller, holding at most what the caller may delegate
// within its scope, counted against its spawn limits. The expiry is the
// server's clock plus the ttl, never a client's absolute time.
func (h *TaskHandler) credentialIssue(p gate.Principal, origin protocol.Caller, req *protocol.CredentialIssueRequest, now time.Time, conds protocol.GrantConditions) protocol.CredentialResponse {
	if req.User() {
		return h.userAdd(p, origin, req, now, conds)
	}
	ttl, refusal := credentialTTL(req.TtlMs)
	if refusal != nil {
		return *refusal
	}
	if refusal := credentialKeyRefusal(req.Pubkey); refusal != nil {
		return *refusal
	}
	if refusal := credentialNameRefusal(req.Name); refusal != nil {
		return *refusal
	}
	if refusal := maskedRefusal(req.RequestedCaps | req.DelegateCaps); refusal != nil {
		return *refusal
	}
	greq, err := issueGrantRequest(req, conds, h.runnerNamer(p))
	if err != nil {
		return credentialRefusal(protocol.CredentialStatus_BadGrantConditions, "%s", err.Error())
	}
	u, err := h.grantFor(p.Granter(p.Held()), greq, grantBase{})
	if err != nil {
		return credentialRefusal(protocol.CredentialStatus_ScopeNotPermitted, "%s", err.Error())
	}
	expiresAt := now.Add(ttl)
	id, err := h.Tasks.CreateCredential(p.Actor(), origin, u.To, req.Pubkey, expiresAt, string(req.Name))
	if err != nil {
		return credentialRefusal(protocol.CredentialStatus_SpawnLimit, "%s", err.Error())
	}
	slog.Info("credential issued", "task", id, "caps", u.To.Caps.String(), "expires_at", expiresAt)
	return credentialOK(id, expiresAt)
}

// UserMaxTTL bounds a user's expiry: far enough for anybody, near enough that
// adding it to the clock cannot overflow.
const UserMaxTTL = 3650 * 24 * time.Hour

// userExpiry is when a user given ms from now stops; 0 = never.
func userExpiry(ms uint64, now time.Time) (time.Time, error) {
	switch {
	case ms == 0:
		return time.Time{}, nil
	case ms > uint64(UserMaxTTL/time.Millisecond):
		return time.Time{}, fmt.Errorf("a user's expiry is at most %d days ahead, or none", UserMaxTTL/(24*time.Hour))
	}
	return now.Add(time.Duration(ms) * time.Millisecond), nil
}

// ownedRefusal is the answer to a grant no task of a user may hold (users
// §4.2): masked_cap for a bit, scope_not_permitted for a global reach.
func ownedRefusal(caps, delegate protocol.Capability, scopes ...authority.Scope) *protocol.CredentialResponse {
	masked, why := ownedGrantProblem(caps, delegate, scopes...)
	if why == "" {
		return nil
	}
	st := protocol.CredentialStatus_ScopeNotPermitted
	if masked != 0 {
		st = protocol.CredentialStatus_MaskedCap
	}
	r := credentialRefusal(st, "%s", why)
	return &r
}

// userKeyRefusal: a user gets a usable key, or none and logs in through an
// identity provider, which must then be configured.
func (h *TaskHandler) userKeyRefusal(req *protocol.CredentialIssueRequest) *protocol.CredentialResponse {
	if !req.NoKey() {
		return credentialKeyRefusal(req.Pubkey)
	}
	why := ""
	switch {
	case req.Pubkey != [32]byte{}:
		why = "a user added without a key names one"
	case h.Tasks.Logins == nil:
		why = "this server keeps no logins"
	default:
		st := h.Tasks.Logins.snapshot()
		why = st.unusable()
	}
	if why == "" {
		return nil
	}
	r := credentialRefusal(protocol.CredentialStatus_BadPubkey, "%s", why)
	return &r
}

// userAdd is a credential_issue request that adds a user (users U1, U4): the
// operator's alone, a root that owns itself.
func (h *TaskHandler) userAdd(p gate.Principal, origin protocol.Caller, req *protocol.CredentialIssueRequest, now time.Time, conds protocol.GrantConditions) protocol.CredentialResponse {
	if !p.IsOperator() {
		return credentialRefusal(protocol.CredentialStatus_UserOperatorOnly, "only the operator adds a user")
	}
	expiresAt, err := userExpiry(req.TtlMs, now)
	if err != nil {
		return credentialRefusal(protocol.CredentialStatus_TtlTooLong, "%s", err.Error())
	}
	if refusal := h.userKeyRefusal(req); refusal != nil {
		return *refusal
	}
	if why := userNameProblem(string(req.Name)); why != "" {
		return credentialRefusal(protocol.CredentialStatus_BadName, "%s", why)
	}
	greq, err := issueGrantRequest(req, conds, h.runnerNamer(p))
	if err != nil {
		return credentialRefusal(protocol.CredentialStatus_BadGrantConditions, "%s", err.Error())
	}
	if refusal := ownedRefusal(greq.Caps, greq.DelegateCaps, greq.Scope, greq.DelegateScope); refusal != nil {
		return *refusal
	}
	u, err := h.grantFor(nil, greq, grantBase{})
	if err != nil {
		return credentialRefusal(protocol.CredentialStatus_ScopeNotPermitted, "%s", err.Error())
	}
	id, err := h.Tasks.CreateUser(origin, u.To, req.Pubkey, expiresAt, string(req.Name))
	switch {
	case errors.Is(err, ErrUserNameTaken):
		return credentialRefusal(protocol.CredentialStatus_UserNameTaken, "another user is named %s", req.Name)
	case err != nil:
		return credentialRefusal(protocol.CredentialStatus_BadName, "%s", err.Error())
	}
	slog.Info("user added", "task", id, "name", string(req.Name), "caps", u.To.Caps.String(), "expires_at", expiresAt)
	return credentialOK(id, expiresAt)
}

// credentialRekey is a credential's resume (D18): a new key and a new expiry
// under the same id, gated as issue rather than as resume. The caller must
// reach the credential through its credential_issue scope, must be its
// creator-tree ancestor (RequireRekey), and must be able to issue the
// credential's authority now — the recorded grant, or the narrowed one the
// request writes — so a re-key confers nothing a fresh issue would not.
func (h *TaskHandler) credentialRekey(p gate.Principal, req *protocol.CredentialRekeyRequest, now time.Time, conds protocol.GrantConditions) protocol.CredentialResponse {
	idHex := hex.EncodeToString(req.TaskId.Id[:])
	permit, ok := p.RequireRekey(idHex)
	if !ok {
		return credentialRefusal(protocol.CredentialStatus_NoSuchTask, "")
	}
	rec, ok := taskFor(h, permit)
	if !ok {
		return credentialRefusal(protocol.CredentialStatus_NoSuchTask, "")
	}
	if rec.Kind != protocol.TaskKind_Credential {
		return credentialRefusal(protocol.CredentialStatus_NotCredential, "task %s is a %s task, not a credential", short(idHex), rec.Kind)
	}
	var expiresAt time.Time
	if rec.IsUser {
		// The re-key makes a disabled user live again, so it is the operator's
		// (users U4). The user reaches its own row through its scope.
		if !p.IsOperator() {
			return credentialRefusal(protocol.CredentialStatus_UserOperatorOnly, "only the operator re-keys a user")
		}
		if expiresAt = rec.ExpiresAt; req.TtlMs != 0 {
			var err error
			if expiresAt, err = userExpiry(req.TtlMs, now); err != nil {
				return credentialRefusal(protocol.CredentialStatus_TtlTooLong, "%s", err.Error())
			}
		} else if rec.expired(now) {
			return credentialRefusal(protocol.CredentialStatus_TtlInvalid, "the user expired at %s: pass a new ttl, or set the expiry first", expiresAt.Format(time.RFC3339))
		}
	} else {
		ttl, refusal := credentialTTL(req.TtlMs)
		if refusal != nil {
			return *refusal
		}
		expiresAt = now.Add(ttl)
	}
	if refusal := credentialKeyRefusal(req.Pubkey); refusal != nil {
		return *refusal
	}
	if req.Pubkey == rec.CredentialPubKey {
		// A re-key always takes a new key: one replaced is never valid again.
		return credentialRefusal(protocol.CredentialStatus_BadPubkey, "the credential already holds this key; a re-key takes a new one")
	}
	var written protocol.Capability
	if req.CapsPresent() {
		written |= req.RequestedCaps
	}
	if req.DelegateCapsPresent() {
		written |= req.DelegateCaps
	}
	if !rec.IsUser {
		if refusal := maskedRefusal(written); refusal != nil {
			return *refusal
		}
	}

	greq, err := rekeyGrantRequest(req, conds, h.runnerNamer(p))
	if err != nil {
		return credentialRefusal(protocol.CredentialStatus_BadGrantConditions, "%s", err.Error())
	}
	if !isZeroOwner(rec.Owner) {
		if refusal := ownedRefusal(orZero(greq.CapsPresent, greq.Caps), orZero(greq.DelegateCapsPresent, greq.DelegateCaps),
			orZero(greq.ScopePresent, greq.Scope), orZero(greq.DelegateScopePresent, greq.DelegateScope)); refusal != nil {
			return *refusal
		}
	}
	g := p.Granter(p.Held())
	u, err := h.grantFor(g, greq, grantOnto(h, permit, idHex))
	if err != nil {
		return credentialRefusal(protocol.CredentialStatus_ScopeNotPermitted, "%s", err.Error())
	}
	// Issue-equivalence, over the authority the credential will hold.
	caps, scope := rec.Capabilities, rec.Scope
	if u.Caps {
		caps = u.To.Caps
	}
	if u.Scope {
		scope = u.To.Scope
	}
	if lacking := caps &^ g.ChildCaps(caps); lacking != 0 {
		return credentialRefusal(protocol.CredentialStatus_ScopeNotPermitted,
			"the credential holds %s, which you could not issue; narrow it with --caps", authority.CapsLabel(lacking))
	}
	issuable, err := g.ChildScope(scope, caps)
	if err != nil {
		return credentialRefusal(protocol.CredentialStatus_ScopeNotPermitted, "%s", err.Error())
	}
	if authority.IsNarrowing(caps, scope, caps, issuable) {
		return credentialRefusal(protocol.CredentialStatus_ScopeNotPermitted,
			"the credential's scope %s reaches further than you could issue (%s); narrow it with --scope", scope, issuable)
	}

	after, publish, err := h.rekeyLocked(permit, idHex, req.Pubkey, expiresAt, &u,
		AuthorityWrite{Source: protocol.AuthoritySource_Resume, Actor: p.Actor()})
	switch {
	case errors.Is(err, ErrNoSuchTask):
		return credentialRefusal(protocol.CredentialStatus_NoSuchTask, "")
	case errors.Is(err, ErrNotCredential):
		return credentialRefusal(protocol.CredentialStatus_NotCredential, "task %s is not a credential", short(idHex))
	case err != nil:
		return credentialRefusal(protocol.CredentialStatus_NoSuchTask, "%s", err.Error())
	}
	// Outside credentialMu: both write to the network (a subscriber's stream,
	// a wire close) and may wait on it.
	publish()
	// The old key's connections already hold nothing (principalRecord compares
	// the key per request); closing them tells their peers at once (D18: every
	// connection authenticated with it is closed). Only those: a connection
	// that proved the new key after the re-key stays open. OnCancel does not do
	// it here: a live credential's re-key is no cancel.
	closed := 0
	if h.DropStaleCredentialConns != nil {
		closed = h.DropStaleCredentialConns(idHex)
	}
	// So do the data-plane grants the old key's connections minted: each is
	// redeemable at the runner for its TTL with no connection behind it. All
	// of the credential's grants go, not only the old key's — the record does
	// not say which key asked, and one minted by the new key in the
	// microseconds since the re-key costs its holder a retry, not authority.
	if h.RevokeDataPlaneForTask != nil {
		closed += h.RevokeDataPlaneForTask(idHex)
	}
	slog.Info("credential re-keyed", "task", idHex, "caps", after.Capabilities.String(), "expires_at", expiresAt, "conns_closed", closed)
	return credentialOK(idHex, expiresAt)
}

// rekeyLocked is the part of a re-key ordered against a connection's
// acceptance (credentialMu): the store's re-key and the board revoke. A
// new-key handshake waits for both, so it never attaches to the old holder's
// board state, whose subscriptions and contacts the revoke drops (D10). The
// revoke follows the store's re-key, not the other way round: until the
// re-key the old key is live, and an old-key connection could build the state
// up again for the new holder to inherit. The store's publication is handed
// back to run after the unlock (RekeyCredentialDeferred).
func (h *TaskHandler) rekeyLocked(p gate.Permit[gate.Rekey], idHex string, pub [32]byte, expiresAt time.Time, u *GrantUpdate, by AuthorityWrite) (TaskEntry, func(), error) {
	h.credentialMu.Lock()
	defer h.credentialMu.Unlock()
	after, publish, err := h.Tasks.RekeyCredentialDeferred(p, idHex, pub, expiresAt, u, by)
	if err != nil {
		return after, publish, err
	}
	if h.afterCredentialRekeyStore != nil {
		h.afterCredentialRekeyStore()
	}
	boardRevokeCredential(h.Board, idHex)
	// A re-key replaces every key of the user, the ones logged in with too:
	// their connections would otherwise stay open with the board state gone.
	if after.IsUser && h.Tasks.Logins != nil {
		if err := h.Tasks.Logins.EndLogins(idHex); err != nil {
			slog.Error("user re-keyed, but their logins were not ended", "task", idHex, "err", err)
		}
	}
	return after, publish, nil
}

// credentialResumeRefusal is the answer every generic resume path gives a
// credential task: it has its own resume, the re-key, and none of them may
// queue it for a runner.
func credentialResumeRefusal(idHex string) string {
	return "a credential task is re-keyed, not resumed: credential rekey " + idHex
}
