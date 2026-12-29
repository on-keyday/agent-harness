package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func (a *oidcAdmin) expiry(user string, ttl time.Duration) protocol.UserLoginStatus {
	a.t.Helper()
	resp, _ := a.send(a.op, protocol.TaskControlKind_UserExpiry, func(q *protocol.TaskControlRequest) {
		q.SetUserExpiry(protocol.UserExpiryRequest{User: taskIDFromHex(user), TtlMs: uint64(ttl / time.Millisecond)})
	})
	return resp.UserExpiry().Status
}

// lapse puts the user's expiry in the past, as time passing would.
func lapse(s *TaskStore, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[id].ExpiresAt = time.Now().Add(-time.Second)
}

func TestAnExpiredUserIsAsDisabled(t *testing.T) {
	a := newOIDCAdmin(t)
	s := a.h.Tasks
	alice, bob := addUser(t, a.h, "alice"), addUser(t, a.h, "bob")
	rec, _ := s.Get(alice)
	_, credPub := newCredentialKey(t)
	cred, err := s.CreateCredential(taskIDFromHex(alice), protocol.CallerOf(protocol.CallerKind_Credential), authority.Grant{Caps: protocol.Capability_Spawn}, credPub, time.Now().Add(time.Hour), "ci")
	if err != nil {
		t.Fatal(err)
	}
	if st := a.expiry(alice, time.Hour); st != protocol.UserLoginStatus_Ok {
		t.Fatalf("set an expiry: %v", st)
	}
	works := func(who string, want bool) {
		t.Helper()
		now := time.Now()
		if got := s.CredentialAccepts(alice, rec.CredentialPubKey, now); got != want {
			t.Errorf("%s: her key is accepted: %v", who, got)
		}
		if got := s.OwnerLive(taskIDFromHex(alice)); got != want {
			t.Errorf("%s: she may start things: %v", who, got)
		}
		wantCredentialState(t, s, cred, credPub, want)
	}
	works("before the expiry", true)

	// From the moment it passes, not from when the watcher ends the row.
	lapse(s, alice)
	works("past it", false)
	if st, _ := s.CredentialStateOf(alice, time.Now()); st != CredentialExpired {
		t.Errorf("her login is told %v, want expired", st)
	}
	due, _ := s.BackgroundDeadlines(time.Now().UnixNano())
	if len(due) != 1 || due[0].ID != alice {
		t.Fatalf("due: %+v, want alice alone (bob has no expiry)", due)
	}
	a.h.endDeadlineHit(due[0])
	if e, _ := s.Get(alice); e.Status != protocol.TaskStatus_Cancelled || e.EndReason != protocol.EndReason_Expired {
		t.Fatalf("the watcher left her %v (%v)", e.Status, e.EndReason)
	}
	works("ended", false)

	if st := a.enable(alice); st != protocol.UserLoginStatus_Refused {
		t.Errorf("enabled with an expiry that has passed: %v", st)
	}
	if st := a.expiry(alice, time.Hour); st != protocol.UserLoginStatus_Ok {
		t.Fatalf("extend: %v", st)
	}
	works("extended", true)

	// One disabled by hand is not brought back by a later expiry.
	s.Cancel(alice, protocol.EndReason_Cancelled, protocol.TaskID{})
	if st := a.expiry(alice, 0); st != protocol.UserLoginStatus_Ok {
		t.Fatalf("never: %v", st)
	}
	works("disabled by hand", false)
	if st := a.enable(alice); st != protocol.UserLoginStatus_Ok {
		t.Errorf("enable: %v", st)
	}
	works("enabled", true)
	if e, _ := s.Get(alice); !e.ExpiresAt.IsZero() {
		t.Errorf("enable gave her the expiry %v", e.ExpiresAt)
	}

	if st := a.expiry(alice, UserMaxTTL+time.Hour); st != protocol.UserLoginStatus_Refused {
		t.Errorf("past the bound: %v", st)
	}
	if st := a.expiry(cred, time.Hour); st != protocol.UserLoginStatus_NoSuchUser {
		t.Errorf("a credential's expiry: %v", st)
	}
	if !s.OwnerLive(taskIDFromHex(bob)) {
		t.Error("control: bob stopped with her")
	}
}

func TestARekeyKeepsAUsersExpiryUnlessGivenOne(t *testing.T) {
	a := newOIDCAdmin(t)
	alice := addUser(t, a.h, "alice")
	rekey := func(ttl time.Duration) protocol.CredentialStatus {
		t.Helper()
		_, pub := newCredentialKey(t)
		resp, _ := a.send(a.op, protocol.TaskControlKind_CredentialRekey, func(q *protocol.TaskControlRequest) {
			q.SetCredentialRekey(protocol.CredentialRekeyRequest{TaskId: taskIDFromHex(alice), Pubkey: pub, TtlMs: uint64(ttl / time.Millisecond)})
		})
		return resp.CredentialRekey().Status
	}
	a.expiry(alice, time.Hour)
	before, _ := a.h.Tasks.Get(alice)
	if st := rekey(0); st != protocol.CredentialStatus_Ok {
		t.Fatalf("re-key: %v", st)
	}
	if after, _ := a.h.Tasks.Get(alice); !after.ExpiresAt.Equal(before.ExpiresAt) || after.CredentialPubKey == before.CredentialPubKey {
		t.Errorf("a re-key moved the expiry from %v to %v", before.ExpiresAt, after.ExpiresAt)
	}
	lapse(a.h.Tasks, alice)
	if st := rekey(0); st != protocol.CredentialStatus_TtlInvalid {
		t.Errorf("re-key past the expiry: %v, want ttl_invalid", st)
	}
	if st := rekey(2 * time.Hour); st != protocol.CredentialStatus_Ok || !a.h.Tasks.OwnerLive(taskIDFromHex(alice)) {
		t.Errorf("re-key with a new expiry: %v", st)
	}
}

func TestAUsersExpiryOutlivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	w, err := OpenWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	a := newOIDCAdmin(t)
	a.h.Tasks.SetWAL(w)
	at := time.Now().Add(time.Hour)
	_, pub := newCredentialKey(t)
	bob, err := a.h.Tasks.CreateUser(protocol.OperatorOn(protocol.ClientSurface_Cli), authority.Grant{}, pub, at, "bob")
	if err != nil {
		t.Fatal(err)
	}
	alice := addUser(t, a.h, "alice")
	if got, _ := replayInto(t, path).Get(alice); !got.ExpiresAt.IsZero() {
		t.Errorf("a user without an expiry replays with %v", got.ExpiresAt)
	}
	a.expiry(alice, time.Hour)
	want, _ := a.h.Tasks.Get(alice)
	r := replayInto(t, path)
	if got, _ := r.Get(alice); want.ExpiresAt.IsZero() || !got.ExpiresAt.Equal(want.ExpiresAt) {
		t.Errorf("alice replays with %v, want %v", got.ExpiresAt, want.ExpiresAt)
	}
	if got, _ := r.Get(bob); !got.ExpiresAt.Equal(at) {
		t.Errorf("bob replays with %v, want %v", got.ExpiresAt, at)
	}
	a.expiry(alice, 0)
	if got, _ := replayInto(t, path).Get(alice); !got.ExpiresAt.IsZero() {
		t.Errorf("an expiry taken away replays as %v", got.ExpiresAt)
	}
}
