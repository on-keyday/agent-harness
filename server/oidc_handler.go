package server

import (
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// The requests that configure login through an identity provider, and those that
// manage users' links and logins (2026-12-29-oidc-login-design.md §4, §5, §7).
// The operator sends them; a user may list and end their own logins. No
// capability stands in for that: whoever can add a provider can become any user.

func (h *TaskHandler) serveOIDC(c *call) {
	req, conn, id := c.Req(), c.Conn(), c.Req().Header.RequestId
	kind := req.Header.Kind
	reply := func(st protocol.OIDCStatus, msg string, body bool) {
		r := protocol.OIDCResponse{Status: st}
		r.SetMessage([]byte(msg))
		send := func(stream uint64) {
			r.StreamId = stream
			resp := protocol.TaskControlResponse{Kind: kind, RequestId: id}
			switch kind {
			case protocol.TaskControlKind_OidcShow:
				resp.SetOidcShow(r)
			case protocol.TaskControlKind_OidcSet:
				resp.SetOidcSet(r)
			case protocol.TaskControlKind_OidcProviderSet:
				resp.SetOidcProviderSet(r)
			case protocol.TaskControlKind_OidcProviderRm:
				resp.SetOidcProviderRm(r)
			}
			respondAgent(conn, resp)
		}
		if !body {
			send(0)
			return
		}
		respondWithBody(conn, kind.String(), h.oidcConfigBody(time.Now()), send)
	}
	switch {
	case !c.Principal.IsOperator():
		reply(protocol.OIDCStatus_OperatorOnly, "", false)
		return
	case h.Tasks.Logins == nil:
		reply(protocol.OIDCStatus_Refused, "this server keeps no logins", false)
		return
	}
	done := func(err error) {
		switch {
		case err == nil:
			slog.Info("oidc configuration changed", "by", kind.String())
			reply(protocol.OIDCStatus_Ok, "", true)
		case errors.Is(err, errDropsUsers):
			reply(protocol.OIDCStatus_InUse, err.Error(), true)
		case errors.Is(err, ErrNoProvider):
			reply(protocol.OIDCStatus_NoSuchProvider, err.Error(), false)
		default:
			reply(protocol.OIDCStatus_Refused, err.Error(), false)
		}
	}
	guard := func(force bool) dropGuard {
		if force {
			return nil
		}
		users, now := h.Tasks.Users(), time.Now()
		return func(s *oidcState, issuer string) error {
			for _, u := range s.usersOf(issuer, users, now) {
				if u.Logins > 0 || u.OnlyWayIn() {
					return errDropsUsers
				}
			}
			return nil
		}
	}
	switch kind {
	case protocol.TaskControlKind_OidcShow:
		reply(protocol.OIDCStatus_Ok, "", true)
	case protocol.TaskControlKind_OidcSet:
		r := req.OidcSet()
		if r == nil {
			return
		}
		var origin *string
		var ttl *time.Duration
		if r.PublicUrlPresent() {
			s := string(r.PublicUrl)
			origin = &s
		}
		if r.LoginTtlPresent() {
			// In milliseconds first: a huge value must not overflow into a short one.
			d := time.Duration(min(r.LoginTtlMs, uint64(2*CredentialMaxTTL/time.Millisecond))) * time.Millisecond
			ttl = &d
		}
		done(h.Tasks.Logins.SetServer(origin, ttl))
	case protocol.TaskControlKind_OidcProviderRm:
		if r := req.OidcProviderRm(); r != nil {
			done(h.Tasks.Logins.RemoveProvider(string(r.Name), guard(r.Force())))
		}
	case protocol.TaskControlKind_OidcProviderSet:
		r := req.OidcProviderSet()
		if r == nil {
			return
		}
		p, err := checkProvider(OIDCProvider{Name: string(r.Name), Issuer: string(r.Issuer), ClientID: string(r.ClientId), Scopes: strings.Fields(string(r.Scopes))})
		if err != nil {
			done(err)
			return
		}
		secret := secretChange{replace: r.ClientSecretPresent(), value: string(r.ClientSecret)}
		force, check := r.Force(), !r.NoCheck()
		// Off the receive loop: discovery waits on another host.
		go func() {
			if check {
				if _, err := discoverOIDC(&http.Client{Timeout: oidcIdPTimeout}, p); err != nil {
					reply(protocol.OIDCStatus_CheckFailed, clip(err.Error(), oidcMessageMax), false)
					return
				}
			}
			done(h.Tasks.Logins.SetProvider(p, secret, guard(force)))
		}()
	}
}

// oidcMessageMax bounds a message that quotes another host: an answer is one
// datagram.
const oidcMessageMax = 500

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func (h *TaskHandler) oidcConfigBody(now time.Time) *protocol.OIDCConfigBody {
	st, users := h.Tasks.Logins.snapshot(), h.Tasks.Users()
	b := &protocol.OIDCConfigBody{LoginTtlMs: uint64(st.ttl() / time.Millisecond)}
	b.SetPublicUrl([]byte(st.PublicURL))
	if st.PublicURL != "" {
		b.SetRedirectUri([]byte(st.PublicURL + oidcCallbackPath))
	}
	var rows []protocol.OIDCProviderRow
	for _, p := range st.Providers {
		row := protocol.OIDCProviderRow{}
		row.SetName([]byte(p.Name))
		row.SetIssuer([]byte(p.Issuer))
		row.SetClientId([]byte(p.ClientID))
		row.SetScopes([]byte(strings.Join(p.Scopes, " ")))
		row.SetHasClientSecret(p.ClientSecret != "")
		var linked []protocol.OIDCProviderUser
		for _, u := range st.usersOf(p.Issuer, users, now) {
			w := protocol.OIDCProviderUser{User: taskIDFromHex(u.ID), Logins: uint8(u.Logins)}
			w.SetName([]byte(u.Name))
			w.SetOnlyWayIn(u.OnlyWayIn())
			linked = append(linked, w)
		}
		row.SetUsers(linked)
		rows = append(rows, row)
	}
	b.SetProviders(rows)
	return b
}

func (h *TaskHandler) serveUserLogins(c *call) {
	req, conn := c.Req(), c.Conn()
	kind := req.Header.Kind
	send := func(r protocol.UserLoginResponse) {
		resp := protocol.TaskControlResponse{Kind: kind, RequestId: req.Header.RequestId}
		switch kind {
		case protocol.TaskControlKind_UserLogins:
			resp.SetUserLogins(r)
		case protocol.TaskControlKind_UserLoginEnd:
			resp.SetUserLoginEnd(r)
		case protocol.TaskControlKind_UserInvite:
			resp.SetUserInvite(r)
		case protocol.TaskControlKind_UserUnlink:
			resp.SetUserUnlink(r)
		case protocol.TaskControlKind_UserEnable:
			resp.SetUserEnable(r)
		case protocol.TaskControlKind_UserExpiry:
			resp.SetUserExpiry(r)
		}
		respondAgent(conn, resp)
	}
	answer := func(st protocol.UserLoginStatus, msg string) {
		r := protocol.UserLoginResponse{Status: st}
		r.SetMessage([]byte(msg))
		send(r)
	}
	done := func(err error) {
		switch {
		case err == nil:
			answer(protocol.UserLoginStatus_Ok, "")
		case errors.Is(err, ErrNoLogin), errors.Is(err, ErrNoLink):
			answer(protocol.UserLoginStatus_NotFound, err.Error())
		default:
			answer(protocol.UserLoginStatus_Refused, err.Error())
		}
	}
	p, logins := c.Principal, h.Tasks.Logins
	if logins == nil {
		answer(protocol.UserLoginStatus_Refused, "this server keeps no logins")
		return
	}
	actor := p.Actor()
	// self: the caller logged in as the user, which a task of the user is not.
	self := func(id protocol.TaskID) bool { return !p.IsOperator() && id == actor }
	find := func(id protocol.TaskID) (userRow, bool) {
		users := h.Tasks.Users()
		i := slices.IndexFunc(users, func(u userRow) bool { return u.ID == hex.EncodeToString(id.Id[:]) })
		if i < 0 {
			return userRow{}, false
		}
		return users[i], true
	}

	switch kind {
	case protocol.TaskControlKind_UserLogins:
		r := req.UserLogins()
		if r == nil {
			return
		}
		var rows []userRow
		for _, u := range h.Tasks.Users() {
			id := taskIDFromHex(u.ID)
			if (r.All() || r.User == id) && (p.IsOperator() || self(id)) {
				rows = append(rows, u)
			}
		}
		if !r.All() && len(rows) == 0 {
			answer(protocol.UserLoginStatus_NoSuchUser, "")
			return
		}
		respondWithBody(conn, "user_logins", userLoginsBody(logins.snapshot(), rows, time.Now()), func(stream uint64) {
			send(protocol.UserLoginResponse{Status: protocol.UserLoginStatus_Ok, StreamId: stream})
		})
	case protocol.TaskControlKind_UserLoginEnd:
		r := req.UserLoginEnd()
		if r == nil {
			return
		}
		u, ok := find(r.User)
		switch {
		case !ok || !p.IsOperator() && !self(r.User):
			answer(protocol.UserLoginStatus_NoSuchUser, "")
		case len(r.KeyPrefix) == 0:
			done(logins.EndLoginKeys(u.ID))
		default:
			done(logins.EndLogin(u.ID, strings.ToLower(string(r.KeyPrefix))))
		}
	default:
		var id protocol.TaskID
		switch kind {
		case protocol.TaskControlKind_UserInvite:
			if r := req.UserInvite(); r != nil {
				id = r.User
			}
		case protocol.TaskControlKind_UserEnable:
			if r := req.UserEnable(); r != nil {
				id = r.User
			}
		case protocol.TaskControlKind_UserExpiry:
			if r := req.UserExpiry(); r != nil {
				id = r.User
			}
		case protocol.TaskControlKind_UserUnlink:
			if r := req.UserUnlink(); r != nil {
				id = r.User
			}
		}
		if !p.IsOperator() {
			answer(protocol.UserLoginStatus_OperatorOnly, "")
			return
		}
		u, ok := find(id)
		if !ok {
			answer(protocol.UserLoginStatus_NoSuchUser, "")
			return
		}
		switch kind {
		case protocol.TaskControlKind_UserInvite:
			st := logins.snapshot()
			if why := st.unusable(); why != "" {
				answer(protocol.UserLoginStatus_Refused, why)
				return
			}
			if !u.Live {
				answer(protocol.UserLoginStatus_Refused, "the user is disabled or has expired: enable it first (user enable, or user expiry)")
				return
			}
			secret, expires, err := logins.Invite(u.ID, time.Now())
			if err != nil {
				done(err)
				return
			}
			slog.Info("user invited", "user", u.Name, "expires_at", expires)
			r := protocol.UserLoginResponse{Status: protocol.UserLoginStatus_Ok, InviteExpiresAtUnixMs: uint64(expires.UnixMilli())}
			r.SetInviteUrl([]byte(st.PublicURL + "/#invite=" + secret))
			send(r)
		case protocol.TaskControlKind_UserUnlink:
			issuer := string(req.UserUnlink().Issuer)
			for _, pr := range logins.snapshot().Providers {
				if pr.Name == issuer {
					issuer = pr.Issuer
				}
			}
			done(logins.Unlink(u.ID, issuer))
		case protocol.TaskControlKind_UserEnable:
			done(h.enableUser(p, u, time.Now()))
		case protocol.TaskControlKind_UserExpiry:
			done(h.setUserExpiry(p, u, req.UserExpiry().TtlMs, time.Now()))
		}
	}
}

// enableUser makes a disabled user live again, until the expiry it had.
func (h *TaskHandler) enableUser(p gate.Principal, u userRow, now time.Time) error {
	if u.Live {
		return errors.New("the user is not disabled")
	}
	permit, ok := p.RequireRekey(u.ID)
	if !ok {
		return ErrNoSuchTask
	}
	rec, ok := taskFor(h, permit)
	if !ok {
		return ErrNoSuchTask
	}
	if rec.expired(now) {
		return fmt.Errorf("the user expired at %s: set a new expiry (user expiry)", rec.ExpiresAt.Format(time.RFC3339))
	}
	return h.reviveUser(p, permit, u, rec.CredentialPubKey, rec.ExpiresAt)
}

// setUserExpiry moves or drops a user's expiry. It revives a user the expiry
// stopped, and not one disabled by hand.
func (h *TaskHandler) setUserExpiry(p gate.Principal, u userRow, ttlMs uint64, now time.Time) error {
	expiresAt, err := userExpiry(ttlMs, now)
	if err != nil {
		return err
	}
	permit, ok := p.RequireRekey(u.ID)
	if !ok {
		return ErrNoSuchTask
	}
	err = h.Tasks.SetUserExpiry(permit, u.ID, expiresAt)
	if errors.Is(err, ErrUserExpired) {
		rec, ok := taskFor(h, permit)
		if !ok {
			return ErrNoSuchTask
		}
		return h.reviveUser(p, permit, u, rec.CredentialPubKey, expiresAt)
	}
	if err == nil {
		slog.Info("user expiry changed", "user", u.Name, "expires_at", expiresAt)
	}
	return err
}

// reviveUser makes an ended user live again with the key it had, if any. The
// logins that ended with it stay ended.
func (h *TaskHandler) reviveUser(p gate.Principal, permit gate.Permit[gate.Rekey], u userRow, pub [32]byte, expiresAt time.Time) error {
	_, publish, err := h.rekeyLocked(permit, u.ID, pub, expiresAt, nil,
		AuthorityWrite{Source: protocol.AuthoritySource_Resume, Actor: p.Actor()})
	if err != nil {
		return err
	}
	publish()
	slog.Info("user enabled", "user", u.Name, "expires_at", expiresAt)
	return nil
}

func userLoginsBody(st oidcState, users []userRow, now time.Time) *protocol.UserLoginsBody {
	provider := map[string]string{}
	for _, p := range st.Providers {
		provider[p.Issuer] = p.Name
	}
	var rows []protocol.UserLoginsRow
	for _, u := range users {
		row := protocol.UserLoginsRow{User: taskIDFromHex(u.ID)}
		row.SetHasKey(u.HasKey)
		wayIn := u.HasKey || !u.Live
		var links []protocol.UserIdentityLink
		for _, l := range st.Links {
			if l.User != u.ID {
				continue
			}
			wayIn = wayIn || provider[l.Issuer] != ""
			w := protocol.UserIdentityLink{LinkedAtUnixMs: uint64(l.LinkedAt.UnixMilli())}
			w.SetProvider([]byte(provider[l.Issuer]))
			w.SetIssuer([]byte(l.Issuer))
			w.SetSubject([]byte(l.Subject))
			w.SetEmail([]byte(l.Email))
			links = append(links, w)
		}
		row.SetLinks(links)
		var keys []protocol.UserLoginKey
		for _, l := range st.Logins {
			if l.User != u.ID || !st.valid(l, now) {
				continue
			}
			w := protocol.UserLoginKey{Surface: l.Surface, CreatedAtUnixMs: uint64(l.CreatedAt.UnixMilli()), ExpiresAtUnixMs: uint64(l.ExpiresAt.UnixMilli())}
			_, _ = hex.Decode(w.Key[:], []byte(l.Key))
			w.SetProvider([]byte(provider[l.Issuer]))
			keys = append(keys, w)
		}
		row.SetLogins(keys)
		for _, i := range st.Invites {
			if i.User == u.ID && i.ExpiresAt.After(now) {
				row.InviteExpiresAtUnixMs, wayIn = uint64(i.ExpiresAt.UnixMilli()), true
			}
		}
		row.SetNoWayIn(!wayIn)
		rows = append(rows, row)
	}
	b := &protocol.UserLoginsBody{}
	b.SetUsers(rows)
	return b
}

// linkedUser is a user as it stands towards one issuer.
type linkedUser struct {
	userRow
	Logins   int  // that work now, through the issuer
	Elsewise bool // it has a link to another configured provider
}

// OnlyWayIn: without the issuer the user, who is live, could not log in.
func (u linkedUser) OnlyWayIn() bool { return u.Live && !u.HasKey && !u.Elsewise }

func (s *oidcState) usersOf(issuer string, users []userRow, now time.Time) []linkedUser {
	var out []linkedUser
	for _, u := range users {
		linked, l := false, linkedUser{userRow: u}
		for _, k := range s.Links {
			if k.User == u.ID {
				linked = linked || k.Issuer == issuer
				l.Elsewise = l.Elsewise || k.Issuer != issuer && s.hasIssuer(k.Issuer)
			}
		}
		if !linked {
			continue
		}
		for _, k := range s.Logins {
			if k.User == u.ID && k.Issuer == issuer && s.valid(k, now) {
				l.Logins++
			}
		}
		out = append(out, l)
	}
	return out
}

// unusable is why nobody can log in through a provider, "" when they can.
func (s *oidcState) unusable() string {
	switch {
	case s.PublicURL == "":
		return "no public URL is set: oidc set --public-url https://HOST"
	case len(s.Providers) == 0:
		return "no identity provider is configured: oidc provider set NAME --issuer URL --client-id ID"
	}
	return ""
}

var errDropsUsers = errors.New("users would lose their login")

// dropGuard may refuse a change that stops the logins through issuer.
type dropGuard func(s *oidcState, issuer string) error
