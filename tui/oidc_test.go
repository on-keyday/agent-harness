package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func oidcApp(t *testing.T) (*App, func(string)) {
	t.Helper()
	a := New(Config{})
	a.width, a.height = 140, 40
	a.oidc.SetSize(140, 40)
	a.oidc.Open()
	b := &protocol.OIDCConfigBody{LoginTtlMs: 7 * 24 * 3600 * 1000}
	b.SetPublicUrl([]byte("https://h.example"))
	b.SetRedirectUri([]byte("https://h.example/oidc/callback"))
	p := protocol.OIDCProviderRow{}
	p.SetName([]byte("home"))
	p.SetIssuer([]byte("https://id.example"))
	p.SetClientId([]byte("harness"))
	p.SetScopes([]byte("openid email"))
	p.SetHasClientSecret(true)
	b.SetProviders([]protocol.OIDCProviderRow{p})
	a.oidc.setConfig(b)
	return a, func(s string) {
		if s == "enter" || s == "down" || s == "esc" {
			a.inOIDC(tea.KeyMsg{Type: map[string]tea.KeyType{"enter": tea.KeyEnter, "down": tea.KeyDown, "esc": tea.KeyEsc}[s]})
			return
		}
		for _, k := range keys(s) {
			a.inOIDC(k)
		}
	}
}

func TestOIDCScreenShowsTheConfiguration(t *testing.T) {
	a, _ := oidcApp(t)
	v := a.oidc.View()
	for _, want := range []string{"https://h.example/oidc/callback", "7d", "home", "https://id.example", "client secret set", "users=0", "openid,email"} {
		if !strings.Contains(v, want) {
			t.Errorf("the screen lacks %q:\n%s", want, v)
		}
	}
}

// The secret goes to the request and nowhere else: not to the screen, not to a
// command's words, and an empty box keeps the stored one.
func TestOIDCProviderFormKeepsTheSecretOffTheScreen(t *testing.T) {
	a, press := oidcApp(t)
	press("e")
	for range 6 {
		press("down")
	}
	press("enter")
	if a.oidc.secret != nil || a.oidc.set.Name != "home" || a.oidc.set.Scopes != "openid,email" || a.oidc.set.NoCheck {
		t.Fatalf("an unchanged form sent %+v, secret %v", a.oidc.set, a.oidc.secret)
	}
	press("esc")
	press("e")
	press("down")
	press("down")
	press("hunter2")
	if v := a.oidc.View(); strings.Contains(v, "hunter2") {
		t.Errorf("the screen shows the secret:\n%s", v)
	}
	for range 4 {
		press("down")
	}
	press("enter")
	if a.oidc.secret == nil || *a.oidc.secret != "hunter2" {
		t.Fatal("the typed secret was not sent")
	}
	a.oidcAnswered(RecordResultMsg{Verb: "oidc provider set", Text: "home"})
	if a.oidc.secret != nil {
		t.Error("the secret outlived the request")
	}
}

// Nothing that logs people out is sent with force before a y that follows the
// list of who they are.
func TestOIDCScreenAsksBeforeItLogsPeopleOut(t *testing.T) {
	a, press := oidcApp(t)
	press("x")
	if v := a.oidc.View(); !strings.Contains(v, "remove provider home?") {
		t.Fatalf("x asks nothing:\n%s", v)
	}
	press("y")
	u := protocol.OIDCProviderUser{Logins: 2}
	u.SetName([]byte("alice"))
	a.oidcAnswered(RecordResultMsg{Verb: "oidc provider rm", Err: errors.Join(&cli.OIDCAffected{Provider: "home", Users: []protocol.OIDCProviderUser{u}})})
	if v := a.oidc.View(); !strings.Contains(v, "alice (2 login(s))") || !strings.Contains(v, "do it anyway?") || a.oidc.rm.Force {
		t.Fatalf("force %v, screen:\n%s", a.oidc.rm.Force, v)
	}
	press("n")
	if a.oidc.rm.Force || a.oidc.mode != oidcList {
		t.Error("n did not leave the question")
	}
	press("x")
	press("y")
	a.oidcAnswered(RecordResultMsg{Verb: "oidc provider rm", Err: &cli.OIDCAffected{Users: []protocol.OIDCProviderUser{u}}})
	press("y")
	if !a.oidc.rm.Force {
		t.Error("y after the list did not force it")
	}
}
