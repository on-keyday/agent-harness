package server

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

const testSecret = "do-not-show-this-secret"

type oidcAdmin struct {
	t   *testing.T
	h   *TaskHandler
	op  *fakeConn
	raw []byte // every answer and stream so far
}

func newOIDCAdmin(t *testing.T) *oidcAdmin {
	t.Helper()
	h := newTestHandler(t)
	h.Tasks.Logins, _ = LoadOIDCStore("")
	op := credTestConn()
	recordOperator(h, op.ConnectionID())
	return &oidcAdmin{t: t, h: h, op: op}
}

// send is one request on conn: the answer, and its stream when it has one.
func (a *oidcAdmin) send(conn *fakeConn, kind protocol.TaskControlKind, fill func(*protocol.TaskControlRequest)) (protocol.TaskControlResponse, []byte) {
	a.t.Helper()
	conn.sentMu.Lock()
	conn.sent = nil
	conn.sentMu.Unlock()
	conn.sendStreams = nil
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: kind, RequestId: 5}}
	fill(req)
	a.h.Handle(conn, encodeTaskControlRequest(a.t, req))
	resp, ok := awaitResponse(a.t, conn)
	if !ok {
		a.t.Fatalf("%v: no answer", kind)
	}
	a.raw = append(a.raw, resp.MustAppend(nil)...)
	var body []byte
	for _, s := range conn.sendStreams {
		<-s.done
		body = append(body, s.bytes...)
	}
	a.raw = append(a.raw, body...)
	return resp, body
}

func (a *oidcAdmin) config(r *protocol.OIDCResponse, body []byte, want protocol.OIDCStatus) *protocol.OIDCConfigBody {
	a.t.Helper()
	if r == nil || r.Status != want {
		a.t.Fatalf("answer %+v, want %v", r, want)
	}
	if len(body) == 0 {
		return nil
	}
	b := &protocol.OIDCConfigBody{}
	if err := b.DecodeExact(body); err != nil {
		a.t.Fatal(err)
	}
	return b
}

func (a *oidcAdmin) set(origin string, ttl time.Duration, want protocol.OIDCStatus) *protocol.OIDCConfigBody {
	a.t.Helper()
	resp, body := a.send(a.op, protocol.TaskControlKind_OidcSet, func(q *protocol.TaskControlRequest) {
		r := protocol.OIDCSetRequest{}
		if origin != "" {
			r.SetPublicUrlPresent(true)
			r.SetPublicUrl([]byte(origin))
		}
		if ttl != 0 {
			r.SetLoginTtlPresent(true)
			r.LoginTtlMs = ttlMs(ttl)
		}
		q.SetOidcSet(r)
	})
	return a.config(resp.OidcSet(), body, want)
}

func (a *oidcAdmin) provider(name, issuer string, check, force bool, want protocol.OIDCStatus) *protocol.OIDCConfigBody {
	a.t.Helper()
	resp, body := a.send(a.op, protocol.TaskControlKind_OidcProviderSet, func(q *protocol.TaskControlRequest) {
		r := protocol.OIDCProviderSetRequest{}
		r.SetName([]byte(name))
		r.SetIssuer([]byte(issuer))
		r.SetClientId([]byte("harness"))
		r.SetClientSecretPresent(true)
		r.SetClientSecret([]byte(testSecret))
		r.SetNoCheck(!check)
		r.SetForce(force)
		q.SetOidcProviderSet(r)
	})
	return a.config(resp.OidcProviderSet(), body, want)
}

func (a *oidcAdmin) removeProvider(name string, force bool, want protocol.OIDCStatus) *protocol.OIDCConfigBody {
	a.t.Helper()
	resp, body := a.send(a.op, protocol.TaskControlKind_OidcProviderRm, func(q *protocol.TaskControlRequest) {
		r := protocol.OIDCProviderRmRequest{}
		r.SetName([]byte(name))
		r.SetForce(force)
		q.SetOidcProviderRm(r)
	})
	return a.config(resp.OidcProviderRm(), body, want)
}

func (a *oidcAdmin) users(conn *fakeConn, user string) (protocol.UserLoginStatus, []protocol.UserLoginsRow) {
	a.t.Helper()
	resp, body := a.send(conn, protocol.TaskControlKind_UserLogins, func(q *protocol.TaskControlRequest) {
		r := protocol.UserLoginsRequest{}
		if user == "" {
			r.SetAll(true)
		} else {
			r.User = taskIDFromHex(user)
		}
		q.SetUserLogins(r)
	})
	b := &protocol.UserLoginsBody{}
	if len(body) > 0 {
		if err := b.DecodeExact(body); err != nil {
			a.t.Fatal(err)
		}
	}
	return resp.UserLogins().Status, b.Users
}

func (a *oidcAdmin) endLogin(conn *fakeConn, user, prefix string) protocol.UserLoginStatus {
	a.t.Helper()
	resp, _ := a.send(conn, protocol.TaskControlKind_UserLoginEnd, func(q *protocol.TaskControlRequest) {
		r := protocol.UserLoginEndRequest{User: taskIDFromHex(user)}
		r.SetKeyPrefix([]byte(prefix))
		q.SetUserLoginEnd(r)
	})
	return resp.UserLoginEnd().Status
}

func (a *oidcAdmin) invite(user string) *protocol.UserLoginResponse {
	a.t.Helper()
	resp, _ := a.send(a.op, protocol.TaskControlKind_UserInvite, func(q *protocol.TaskControlRequest) {
		q.SetUserInvite(protocol.UserIDRequest{User: taskIDFromHex(user)})
	})
	return resp.UserInvite()
}

func (a *oidcAdmin) unlink(user, issuer string) protocol.UserLoginStatus {
	a.t.Helper()
	resp, _ := a.send(a.op, protocol.TaskControlKind_UserUnlink, func(q *protocol.TaskControlRequest) {
		r := protocol.UserUnlinkRequest{User: taskIDFromHex(user)}
		r.SetIssuer([]byte(issuer))
		q.SetUserUnlink(r)
	})
	return resp.UserUnlink().Status
}

func (a *oidcAdmin) enable(user string) protocol.UserLoginStatus {
	a.t.Helper()
	resp, _ := a.send(a.op, protocol.TaskControlKind_UserEnable, func(q *protocol.TaskControlRequest) {
		q.SetUserEnable(protocol.UserIDRequest{User: taskIDFromHex(user)})
	})
	return resp.UserEnable().Status
}

// addKeyless adds a user without a key.
func (a *oidcAdmin) addKeyless(name string, pub [32]byte) *protocol.CredentialResponse {
	a.t.Helper()
	r := issueRequest(pub, 0, authority.UserDefaultCaps, authority.Scope{})
	r.SetName([]byte(name))
	r.SetUser(true)
	r.SetNoKey(true)
	out, _ := issue(a.t, a.h, a.op, r)
	return out
}

func (a *oidcAdmin) stored(name string) OIDCProvider {
	a.t.Helper()
	for _, p := range a.h.Tasks.Logins.snapshot().Providers {
		if p.Name == name {
			return p
		}
	}
	a.t.Fatalf("no provider %s", name)
	return OIDCProvider{}
}

func TestOIDCConfigurationIsChangedWhileRunning(t *testing.T) {
	a := newOIDCAdmin(t)
	if b := a.set("https://h.example", 48*time.Hour, protocol.OIDCStatus_Ok); string(b.PublicUrl) != "https://h.example" ||
		string(b.RedirectUri) != "https://h.example/oidc/callback" || b.LoginTtlMs != ttlMs(48*time.Hour) {
		t.Errorf("after set: %+v", b)
	}
	if b := a.set("", time.Hour, protocol.OIDCStatus_Ok); string(b.PublicUrl) != "https://h.example" {
		t.Error("setting the lifetime alone changed the public URL")
	}
	a.set("http://h.example", 0, protocol.OIDCStatus_Refused)
	a.set("", 1000*24*time.Hour, protocol.OIDCStatus_Refused)

	idp := newTestIdP(t, jose.RS256, "", testSecret, true)
	b := a.provider("corp", idp.issuer(), true, false, protocol.OIDCStatus_Ok)
	if len(b.Providers) != 1 || !b.Providers[0].HasClientSecret() || string(b.Providers[0].Scopes) != "openid email" {
		t.Errorf("after provider set: %+v", b.Providers)
	}
	// A path the server answers 404 for: nothing is stored unless told not to look.
	a.provider("other", idp.issuer()+"/nothing", true, false, protocol.OIDCStatus_CheckFailed)
	if n := len(a.h.Tasks.Logins.snapshot().Providers); n != 1 {
		t.Errorf("%d providers after a failed check, want 1", n)
	}
	a.provider("other", idp.issuer()+"/nothing", false, false, protocol.OIDCStatus_Ok)
	a.removeProvider("other", false, protocol.OIDCStatus_Ok)
	a.removeProvider("other", false, protocol.OIDCStatus_NoSuchProvider)

	if a.stored("corp").ClientSecret != testSecret {
		t.Error("the secret was not stored")
	}
	if bytes.Contains(a.raw, []byte(testSecret)) {
		t.Error("an answer holds the client secret")
	}
}

// Removing a provider names who loses a login, and does nothing until told so.
func TestOIDCProviderInUseIsRemovedOnlyByForce(t *testing.T) {
	a := newOIDCAdmin(t)
	a.set("https://h.example", 0, protocol.OIDCStatus_Ok)
	a.provider("corp", "https://idp.example", false, false, protocol.OIDCStatus_Ok)
	r := a.addKeyless("alice", [32]byte{})
	if r.Status != protocol.CredentialStatus_Ok {
		t.Fatalf("add: %v %s", r.Status, r.Message)
	}
	alice := hex.EncodeToString(r.TaskId.Id[:])
	bob := addUser(t, a.h, "bob") // has a key, and never linked
	key := login(t, a.h.Tasks.Logins, alice, a.stored("corp"), "s1", time.Now())

	check := func(b *protocol.OIDCConfigBody) {
		t.Helper()
		u := b.Providers[0].Users
		if len(u) != 1 || string(u[0].Name) != "alice" || u[0].Logins != 1 || !u[0].OnlyWayIn() {
			t.Errorf("affected users: %+v", u)
		}
	}
	check(a.removeProvider("corp", false, protocol.OIDCStatus_InUse))
	check(a.provider("corp", "https://elsewhere.example", false, false, protocol.OIDCStatus_InUse))
	if !a.h.Tasks.CredentialAccepts(alice, key, time.Now()) {
		t.Fatal("a refused removal ended the login")
	}
	a.provider("corp", "https://idp.example", false, false, protocol.OIDCStatus_Ok) // the same issuer: nobody loses anything
	if !a.h.Tasks.CredentialAccepts(alice, key, time.Now()) {
		t.Fatal("setting the same issuer again ended the login")
	}
	a.removeProvider("corp", true, protocol.OIDCStatus_Ok)
	if a.h.Tasks.CredentialAccepts(alice, key, time.Now()) {
		t.Error("the login outlived its provider")
	}
	_, rows := a.users(a.op, "")
	for _, row := range rows {
		id := hex.EncodeToString(row.User.Id[:])
		if row.NoWayIn() != (id == alice) || row.HasKey() != (id == bob) {
			t.Errorf("%s: no way in %v, has a key %v", id[:8], row.NoWayIn(), row.HasKey())
		}
	}
	if len(rows) != 2 {
		t.Errorf("%d rows, want both users", len(rows))
	}
}

func TestAUserWithoutAKeyIsInvited(t *testing.T) {
	a := newOIDCAdmin(t)
	if r := a.addKeyless("alice", [32]byte{}); r.Status != protocol.CredentialStatus_BadPubkey || !strings.Contains(string(r.Message), "public URL") {
		t.Errorf("before a provider is configured: %v %s", r.Status, r.Message)
	}
	a.set("https://h.example", 0, protocol.OIDCStatus_Ok)
	a.provider("corp", "https://idp.example", false, false, protocol.OIDCStatus_Ok)
	if r := a.addKeyless("alice", [32]byte{1}); r.Status != protocol.CredentialStatus_BadPubkey {
		t.Errorf("no key, and one given: %v", r.Status)
	}
	r := a.addKeyless("alice", [32]byte{})
	if r.Status != protocol.CredentialStatus_Ok {
		t.Fatalf("add: %v %s", r.Status, r.Message)
	}
	alice := hex.EncodeToString(r.TaskId.Id[:])
	if a.h.Tasks.CredentialAccepts(alice, [32]byte{}, time.Now()) {
		t.Fatal("the zero key logs in")
	}
	inv := a.invite(alice)
	secret, ok := strings.CutPrefix(string(inv.InviteUrl), "https://h.example/#invite=")
	if inv.Status != protocol.UserLoginStatus_Ok || !ok || inv.InviteExpiresAtUnixMs == 0 {
		t.Fatalf("invite: %+v", inv)
	}
	if _, rows := a.users(a.op, alice); rows[0].NoWayIn() || rows[0].InviteExpiresAtUnixMs != inv.InviteExpiresAtUnixMs {
		t.Errorf("an invited user: %+v", rows[0])
	}
	if got, err := a.h.Tasks.Logins.Identify("https://idp.example", "s1", "a@example.com", secret, time.Now()); err != nil || got != alice {
		t.Errorf("the invitation links %q (%v), want alice", got, err)
	}
	_, rows := a.users(a.op, alice)
	if len(rows) != 1 || len(rows[0].Links) != 1 || string(rows[0].Links[0].Provider) != "corp" || string(rows[0].Links[0].Email) != "a@example.com" {
		t.Errorf("rows after the login: %+v", rows)
	}
	if st := a.unlink(alice, "corp"); st != protocol.UserLoginStatus_Ok {
		t.Errorf("unlink by the provider's name: %v", st)
	}
	if st := a.unlink(alice, "corp"); st != protocol.UserLoginStatus_NotFound {
		t.Errorf("unlink again: %v", st)
	}
	if st := a.invite(plainTask(a.h)); st.Status != protocol.UserLoginStatus_NoSuchUser {
		t.Errorf("inviting a task: %v", st.Status)
	}
}

// A user lists and ends their own logins; their tasks and other users do not.
func TestAUserManagesOnlyTheirOwnLogins(t *testing.T) {
	a := newOIDCAdmin(t)
	a.set("https://h.example", 0, protocol.OIDCStatus_Ok)
	a.provider("corp", "https://idp.example", false, false, protocol.OIDCStatus_Ok)
	alice, bob := addUser(t, a.h, "alice"), addUser(t, a.h, "bob")
	now := time.Now()
	k1 := login(t, a.h.Tasks.Logins, alice, a.stored("corp"), "s1", now)
	k2 := login(t, a.h.Tasks.Logins, alice, a.stored("corp"), "s1b", now)
	kb := login(t, a.h.Tasks.Logins, bob, a.stored("corp"), "s2", now)
	conn := func(user string, key [32]byte, port int) *fakeConn {
		c := recordCredentialConn(t, a.h, taskIDFromHex(user), key, port)
		c.autoSendStreams = true
		return c
	}
	hers, his := conn(alice, k1, 41001), conn(bob, kb, 41002)
	task := a.h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), taskIDFromHex(alice), "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: authority.UserDefaultCaps}, "claude")
	agent := credTestConn()
	recordTask(t, a.h, agent.ConnectionID(), task)

	if st, rows := a.users(hers, ""); st != protocol.UserLoginStatus_Ok || len(rows) != 1 || len(rows[0].Logins) != 2 {
		t.Errorf("alice's own: %v %+v", st, rows)
	}
	if st, rows := a.users(agent, ""); st != protocol.UserLoginStatus_Ok || len(rows) != 0 {
		t.Errorf("her task sees %d rows (%v), want none", len(rows), st)
	}
	for who, c := range map[string]*fakeConn{"bob": his, "her task": agent} {
		if st, _ := a.users(c, alice); st != protocol.UserLoginStatus_NoSuchUser {
			t.Errorf("%s asks for alice: %v", who, st)
		}
		if st := a.endLogin(c, alice, ""); st != protocol.UserLoginStatus_NoSuchUser {
			t.Errorf("%s ends alice's logins: %v", who, st)
		}
	}
	if st := a.endLogin(hers, alice, strings.ToUpper(hex.EncodeToString(k2[:]))); st != protocol.UserLoginStatus_Ok {
		t.Errorf("alice ends one: %v", st)
	}
	if a.h.Tasks.CredentialAccepts(alice, k2, now) || !a.h.Tasks.CredentialAccepts(alice, k1, now) {
		t.Error("the named login did not end, or the other one did")
	}
	if st := a.endLogin(a.op, alice, ""); st != protocol.UserLoginStatus_Ok || a.h.Tasks.CredentialAccepts(alice, k1, now) {
		t.Errorf("the operator ends all of alice's: %v", st)
	}
	if !a.h.Tasks.CredentialAccepts(bob, kb, now) {
		t.Error("bob's login ended with alice's")
	}
}

func TestADisabledUserIsEnabledWithTheKeyTheyHad(t *testing.T) {
	a := newOIDCAdmin(t)
	alice := addUser(t, a.h, "alice")
	key := a.h.Tasks.Users()[0]
	rec, _ := a.h.Tasks.Get(alice)
	if st := a.enable(alice); st != protocol.UserLoginStatus_Refused {
		t.Errorf("enabling a live user: %v", st)
	}
	a.h.Tasks.Cancel(alice, protocol.EndReason_Cancelled, protocol.TaskID{})
	if a.h.Tasks.CredentialAccepts(alice, rec.CredentialPubKey, time.Now()) || !key.Live {
		t.Fatal("control: a disabled user's key still works")
	}
	if st := a.enable(alice); st != protocol.UserLoginStatus_Ok || !a.h.Tasks.CredentialAccepts(alice, rec.CredentialPubKey, time.Now()) {
		t.Errorf("after enable: %v, key accepted %v", st, a.h.Tasks.CredentialAccepts(alice, rec.CredentialPubKey, time.Now()))
	}
	// One with no key of their own comes back too, still without one.
	a.set("https://h.example", 0, protocol.OIDCStatus_Ok)
	a.provider("corp", "https://idp.example", false, false, protocol.OIDCStatus_Ok)
	r := a.addKeyless("carol", [32]byte{})
	carol := hex.EncodeToString(r.TaskId.Id[:])
	a.h.Tasks.Cancel(carol, protocol.EndReason_Cancelled, protocol.TaskID{})
	if st := a.enable(carol); st != protocol.UserLoginStatus_Ok {
		t.Errorf("enabling a user without a key: %v", st)
	}
	k := login(t, a.h.Tasks.Logins, carol, a.stored("corp"), "s1", time.Now())
	if !a.h.Tasks.CredentialAccepts(carol, k, time.Now()) || a.h.Tasks.CredentialAccepts(carol, [32]byte{}, time.Now()) {
		t.Error("carol's login does not work, or the zero key does")
	}
}

// A login past its end closes the connection open on it, with nothing asked of
// the server, and its key connects no more.
func TestLoginExpiryClosesItsConnection(t *testing.T) {
	ctx, e := startPubsubAuthzServer(t)
	// A user has a key of their own too; the login's end leaves that one.
	_, own := newCredentialKey(t)
	id, err := e.s.Tasks().CreateUser(protocol.OperatorOn(protocol.ClientSurface_Cli), authority.Grant{}, own, time.Time{}, "alice")
	must(t, err)
	o := e.s.cfg.OIDC
	p := provider(t, o, "a", "https://a.example")
	made := time.Now().Add(3*time.Second - loginTTLDefault)
	inv, _, err := o.Invite(id, time.Now())
	must(t, err)
	_, err = o.Identify(p.Issuer, "s1", "x@example.com", inv, time.Now())
	must(t, err)
	priv, k := newCredentialKey(t)
	_, err = o.AddLogin(id, p.Name, p.Revision, "s1", k, protocol.ClientSurface_Cli, made)
	must(t, err)
	c := e.dialCredential(ctx, t, taskIDFromHex(id), priv)
	if c.status != protocol.PskAuthStatus_Ok {
		t.Fatalf("a login before its end: %v", c.status)
	}
	wantClosed(t, c, 8*time.Second, "the login ended")
	if again := e.dialCredential(ctx, t, taskIDFromHex(id), priv); again.status == protocol.PskAuthStatus_Ok {
		t.Error("an expired login connected")
	}
}
