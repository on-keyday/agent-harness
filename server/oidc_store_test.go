package server

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

const (
	issuerA = "https://a.example.com"
	issuerB = "https://b.example.com/realms/main"
	userA   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	userB   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func loginKey(t *testing.T) (k [32]byte) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	copy(k[:], pub)
	return k
}

func provider(t *testing.T, o *OIDCStore, name, issuer string) OIDCProvider {
	t.Helper()
	must(t, o.SetProvider(OIDCProvider{Name: name, Issuer: issuer, ClientID: "harness"}, secretChange{}, nil))
	for _, p := range o.snapshot().Providers {
		if p.Name == name {
			return p
		}
	}
	t.Fatal("provider not stored")
	return OIDCProvider{}
}

// login invites user, links subject at p and adds a key.
func login(t *testing.T, o *OIDCStore, user string, p OIDCProvider, subject string, now time.Time) [32]byte {
	t.Helper()
	inv, _, err := o.Invite(user, now)
	must(t, err)
	got, err := o.Identify(p.Issuer, subject, "x@example.com", inv, now)
	must(t, err)
	if got != user {
		t.Fatalf("Identify = %s, want %s", got, user)
	}
	k := loginKey(t)
	_, err = o.AddLogin(user, p.Name, p.Revision, subject, k, protocol.ClientSurface(0), now)
	must(t, err)
	return k
}

func TestOIDCInviteWorksOnceAndForItsUserOnly(t *testing.T) {
	o, _ := LoadOIDCStore("")
	now := time.Now()
	a := provider(t, o, "a", issuerA)
	if _, err := o.Identify(a.Issuer, "s1", "", "", now); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("an unknown identity: %v", err)
	}
	inv, _, err := o.Invite(userA, now)
	must(t, err)
	if _, err := o.Identify(a.Issuer, "s1", "", inv, now.Add(inviteTTL)); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("an expired invitation: %v", err)
	}
	_, err = o.Identify(a.Issuer, "s1", "", inv, now)
	must(t, err)
	if _, err := o.Identify(a.Issuer, "s2", "", inv, now); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("a used invitation: %v", err)
	}
	if got, err := o.Identify(a.Issuer, "s1", "", "", now); err != nil || got != userA {
		t.Fatalf("the linked identity: %q, %v", got, err)
	}
	invB, _, err := o.Invite(userB, now)
	must(t, err)
	if _, err := o.Identify(a.Issuer, "s1", "", invB, now); !errors.Is(err, ErrLinkedToOther) {
		t.Fatalf("an identity of another user: %v", err)
	}
	old := invB
	invB, _, err = o.Invite(userB, now)
	must(t, err)
	if _, err := o.Identify(a.Issuer, "s3", "", old, now); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("a replaced invitation: %v", err)
	}
	_, err = o.Identify(a.Issuer, "s3", "", invB, now)
	must(t, err)
}

func TestOIDCLoginEndsWithEachThingItRestsOn(t *testing.T) {
	now := time.Now()
	for name, end := range map[string]func(o *OIDCStore, k [32]byte) error{
		"provider removed": func(o *OIDCStore, _ [32]byte) error { return o.RemoveProvider("a", nil) },
		"unlinked":         func(o *OIDCStore, _ [32]byte) error { return o.Unlink(userA, issuerA) },
		"user disabled":    func(o *OIDCStore, _ [32]byte) error { return o.EndLogins(userA) },
		"logged out":       func(o *OIDCStore, k [32]byte) error { return o.EndLogin(userA, hexKey(k)[:16]) },
	} {
		t.Run(name, func(t *testing.T) {
			o, _ := LoadOIDCStore("")
			a, b := provider(t, o, "a", issuerA), provider(t, o, "b", issuerB)
			k := login(t, o, userA, a, "s1", now)
			other := login(t, o, userB, b, "s1", now) // same sub, other issuer
			if !o.LoginValid(userA, k, now) || o.LoginValid(userB, k, now) {
				t.Fatal("the login is not its user's alone")
			}
			must(t, end(o, k))
			if o.LoginValid(userA, k, now) || len(o.LoginKeys(userA, now)) != 0 {
				t.Fatal("the login still works")
			}
			if !o.LoginValid(userB, other, now) {
				t.Fatal("another user's login ended too")
			}
		})
	}
}

func TestOIDCProviderPutBackRevivesLinksNotLogins(t *testing.T) {
	o, _ := LoadOIDCStore("")
	now := time.Now()
	k := login(t, o, userA, provider(t, o, "a", issuerA), "s1", now)
	must(t, o.RemoveProvider("a", nil))
	provider(t, o, "a", issuerA)
	if o.LoginValid(userA, k, now) {
		t.Fatal("the login came back")
	}
	if got, err := o.Identify(issuerA, "s1", "", "", now); err != nil || got != userA {
		t.Fatalf("the link did not: %q, %v", got, err)
	}
}

func TestOIDCIssuerChangedAndBackRevivesNoLogin(t *testing.T) {
	o, _ := LoadOIDCStore("")
	now := time.Now()
	k := login(t, o, userA, provider(t, o, "a", issuerA), "s1", now)
	provider(t, o, "a", "https://elsewhere.example.com")
	provider(t, o, "a", issuerA)
	if o.LoginValid(userA, k, now) {
		t.Fatal("the login came back")
	}
	if got, err := o.Identify(issuerA, "s1", "", "", now); err != nil || got != userA {
		t.Fatalf("the link did not: %q, %v", got, err)
	}
}

func TestOIDCExpiryIsWallClockTime(t *testing.T) {
	o, _ := LoadOIDCStore("")
	login(t, o, userA, provider(t, o, "a", issuerA), "s1", time.Now())
	_, inv, err := o.Invite(userB, time.Now())
	must(t, err)
	// A time with a monotonic reading prints it, and compares by it.
	for _, at := range []time.Time{o.snapshot().Logins[0].ExpiresAt, inv} {
		if strings.Contains(at.String(), "m=") {
			t.Errorf("%s stands still while the host is suspended", at)
		}
	}
}

func TestOIDCStartForgetsUsersWhoAreGone(t *testing.T) {
	o, _ := LoadOIDCStore("")
	login(t, o, userA, provider(t, o, "a", issuerA), "s1", time.Now())
	_, _, err := o.Invite(userB, time.Now())
	must(t, err)
	if got := o.Users(); len(got) != 2 {
		t.Fatalf("users: %v", got)
	}
	s := &Server{tasks: NewTaskStore(), cfg: Config{OIDC: o}}
	s.forgetPrunedUsers(o.Users())
	if got := o.Users(); len(got) != 0 {
		t.Fatalf("still recorded: %v", got)
	}
}

func TestOIDCShorterTTLCutsLoginsLongerExtendsNone(t *testing.T) {
	o, _ := LoadOIDCStore("")
	now := time.Now()
	a := provider(t, o, "a", issuerA)
	k := login(t, o, userA, a, "s1", now)
	set := func(d time.Duration) { t.Helper(); must(t, o.SetServer(nil, &d)) }
	if !o.LoginValid(userA, k, now.Add(loginTTLDefault-time.Second)) || o.LoginValid(userA, k, now.Add(loginTTLDefault)) {
		t.Fatal("the default lifetime is not 7 days")
	}
	set(time.Hour)
	if !o.LoginValid(userA, k, now.Add(59*time.Minute)) || o.LoginValid(userA, k, now.Add(time.Hour)) {
		t.Fatal("a shorter lifetime did not cut the login to an hour")
	}
	if got := o.NextExpiry(now); !got.Equal(now.Add(time.Hour)) {
		t.Fatalf("NextExpiry = %v", got)
	}
	set(30 * 24 * time.Hour)
	if o.LoginValid(userA, k, now.Add(time.Hour)) {
		t.Fatal("a longer lifetime extended the login")
	}
	for _, d := range []time.Duration{0, time.Minute, CredentialMaxTTL + time.Second} {
		if o.SetServer(nil, &d) == nil {
			t.Errorf("a lifetime of %s was accepted", d)
		}
	}
}

func TestOIDCSecretStaysWithItsIssuer(t *testing.T) {
	o, _ := LoadOIDCStore("")
	secret := func() string { return o.snapshot().Providers[0].ClientSecret }
	p := OIDCProvider{Name: "a", Issuer: issuerA, ClientID: "x"}
	must(t, o.SetProvider(p, secretChange{replace: true, value: "hunter2"}, nil))
	p.ClientID = "y"
	must(t, o.SetProvider(p, secretChange{}, nil))
	if secret() != "hunter2" {
		t.Fatal("an edit lost the secret")
	}
	p.Issuer = issuerB
	must(t, o.SetProvider(p, secretChange{}, nil))
	if secret() != "" {
		t.Fatal("the secret moved to another issuer")
	}
}

func TestOIDCLoginRefusedUnderAnotherRevision(t *testing.T) {
	o, _ := LoadOIDCStore("")
	now := time.Now()
	a := provider(t, o, "a", issuerA)
	login(t, o, userA, a, "s1", now)
	provider(t, o, "a", issuerA) // written again: a new revision
	if _, err := o.AddLogin(userA, "a", a.Revision, "s1", loginKey(t), 0, now); !errors.Is(err, ErrNoProvider) {
		t.Fatalf("a login begun before the change: %v", err)
	}
	if _, err := o.AddLogin(userA, "a", o.snapshot().Providers[0].Revision, "s1", [32]byte{}, 0, now); err == nil {
		t.Fatal("the all-zero key was accepted")
	}
}

func TestOIDCStoreRefusesBadConfiguration(t *testing.T) {
	o, _ := LoadOIDCStore("")
	provider(t, o, "a", issuerA)
	for _, p := range []OIDCProvider{
		{Name: "A", Issuer: issuerB, ClientID: "x"},
		{Name: "b", Issuer: "http://b.example.com", ClientID: "x"},
		{Name: "b", Issuer: issuerB},
		{Name: "b", Issuer: issuerB, ClientID: "x", Scopes: []string{"email"}},
		{Name: "b", Issuer: issuerA, ClientID: "x"},
	} {
		if o.SetProvider(p, secretChange{}, nil) == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	must(t, o.SetProvider(OIDCProvider{Name: "l", Issuer: "http://127.0.0.1:5556/dex", ClientID: "x"}, secretChange{}, nil))
	for raw, want := range map[string]string{
		"https://H.example.com/": "https://h.example.com", "http://localhost:8539": "http://localhost:8539",
		"http://h.example.com": "", "https://h.example.com/x": "", "https://u@h.example.com": "", "h.example.com": "",
		"https://h.example.com:443": "https://h.example.com", "http://127.0.0.1:80": "http://127.0.0.1", "https://h.example.com:80": "https://h.example.com:80",
		"https://[::1]:443": "https://[::1]", "https://例え.example.com": "",
	} {
		if got, err := normalizePublicURL(raw); got != want || (err == nil) != (want != "") {
			t.Errorf("normalizePublicURL(%q) = %q, %v", raw, got, err)
		}
	}
}

func TestOIDCStoreSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oidc.json")
	o, err := LoadOIDCStore(path)
	must(t, err)
	now := time.Now()
	k := login(t, o, userA, provider(t, o, "a", issuerA), "s1", now)
	inv, _, err := o.Invite(userB, now)
	must(t, err)
	data, err := os.ReadFile(path)
	must(t, err)
	if strings.Contains(string(data), inv) {
		t.Fatal("the invitation's secret is on disk")
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, %v", fi.Mode(), err)
	}
	o, err = LoadOIDCStore(path)
	must(t, err)
	if !o.LoginValid(userA, k, now) {
		t.Fatal("the login was lost")
	}
	if got, err := o.Identify(issuerA, "s2", "", inv, now); err != nil || got != userB {
		t.Fatalf("the invitation was lost: %q, %v", got, err)
	}
}

// The watcher of ended logins may look only after a login was both made and
// ended; the connection opened in between must still be closed.
func TestOIDCLoginEndedBeforeItWasLookedAtIsReported(t *testing.T) {
	o, _ := LoadOIDCStore("")
	p, now := provider(t, o, "a", "https://a.example"), time.Now()
	user := strings.Repeat("a1", 16)
	if got := o.TakeEnded(now); len(got) != 0 {
		t.Fatalf("ended with no login: %v", got)
	}
	login(t, o, user, p, "s1", now)
	must(t, o.EndLogins(user))
	if got := o.TakeEnded(now); len(got) != 1 || got[0] != user {
		t.Errorf("TakeEnded = %v, want the user", got)
	}
	if got := o.TakeEnded(now); len(got) != 0 {
		t.Errorf("reported twice: %v", got)
	}
}
