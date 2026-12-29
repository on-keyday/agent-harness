package server

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/on-keyday/agent-harness/connauth"
)

// testIdP is a provider that logs in as sub at once. tamper changes the claims
// of the next token; signer, when set, signs it instead of the published key.
type testIdP struct {
	*httptest.Server
	alg    jose.SignatureAlgorithm
	key    crypto.Signer
	secret string
	pkce   bool
	sub    string
	tamper func(map[string]any)
	signer *jose.SigningKey
	codes  map[string]url.Values
	path   string
}

func newTestIdP(t *testing.T, alg jose.SignatureAlgorithm, path, secret string, pkce bool) *testIdP {
	t.Helper()
	p := &testIdP{alg: alg, secret: secret, pkce: pkce, sub: "s1", codes: map[string]url.Values{}, path: path}
	var err error
	if alg == jose.ES256 {
		p.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	} else {
		p.key, err = rsa.GenerateKey(rand.Reader, 2048)
	}
	must(t, err)
	mux := http.NewServeMux()
	mux.HandleFunc(path+"/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		doc := map[string]any{"issuer": p.issuer(), "authorization_endpoint": p.issuer() + "/auth", "token_endpoint": p.issuer() + "/token",
			"jwks_uri": p.issuer() + "/keys", "id_token_signing_alg_values_supported": []string{string(alg)}}
		if pkce {
			doc["code_challenge_methods_supported"] = []string{"S256"}
		}
		_ = json.NewEncoder(w).Encode(doc)
	})
	mux.HandleFunc(path+"/keys", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: p.key.Public(), KeyID: "k", Algorithm: string(alg), Use: "sig"}}})
	})
	mux.HandleFunc(path+"/auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		code, _ := newSecret()
		p.codes[code] = q
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
	})
	mux.HandleFunc(path+"/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		_, secret, _ := r.BasicAuth()
		if secret == "" {
			secret = r.Form.Get("client_secret")
		}
		q, ok := p.codes[r.Form.Get("code")]
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if !ok || secret != p.secret || pkce && base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		claims := map[string]any{"iss": p.issuer(), "sub": p.sub, "aud": "harness", "nonce": q.Get("nonce"), "email": p.sub + "@example.com",
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
		if p.tamper != nil {
			p.tamper(claims)
		}
		sk := jose.SigningKey{Algorithm: alg, Key: jose.JSONWebKey{Key: p.key, KeyID: "k"}}
		if p.signer != nil {
			sk = *p.signer
		}
		s, err := jose.NewSigner(sk, nil)
		if err != nil {
			t.Error(err)
			return
		}
		b, _ := json.Marshal(claims)
		jws, err := s.Sign(b)
		if err != nil {
			t.Error(err)
			return
		}
		raw, _ := jws.CompactSerialize()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "a", "token_type": "Bearer", "id_token": raw})
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

func (p *testIdP) issuer() string { return p.URL + p.path }

type oidcFixture struct {
	t    *testing.T
	o    *OIDCStore
	h    *oidcHTTP
	srv  *httptest.Server
	live bool
}

func newOIDCFixture(t *testing.T) *oidcFixture {
	t.Helper()
	f := &oidcFixture{t: t, live: true}
	f.o, _ = LoadOIDCStore("")
	h, err := newOIDCHTTP(f.o, func(string) bool { return f.live })
	must(t, err)
	f.h, f.srv = h, httptest.NewServer(h)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *oidcFixture) configure(name string, p *testIdP) {
	f.t.Helper()
	must(f.t, f.o.SetServer(&f.srv.URL, nil))
	must(f.t, f.o.SetProvider(OIDCProvider{Name: name, Issuer: p.issuer(), ClientID: "harness"}, secretChange{replace: true, value: p.secret}, nil))
}

func (f *oidcFixture) invite(user string) string {
	f.t.Helper()
	s, _, err := f.o.Invite(user, time.Now())
	must(f.t, err)
	return s
}

// browser keeps cookies and does not follow the redirect back to the WebUI.
func browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(r *http.Request, _ []*http.Request) error {
		if r.URL.Path == "/" {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

func (f *oidcFixture) post(c *http.Client, path, origin string, body any) (int, map[string]string) {
	f.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", f.srv.URL+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	resp, err := c.Do(req)
	must(f.t, err)
	defer resp.Body.Close()
	out := map[string]string{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// run is a whole browser login; it returns the last answer and its body.
func (f *oidcFixture) run(c *http.Client, provider, mode, invite string, pub ed25519.PublicKey) (*http.Response, string) {
	f.t.Helper()
	st, a := f.post(c, "/oidc/start", f.srv.URL, map[string]string{"provider": provider, "pubkey": hex.EncodeToString(pub), "mode": mode, "invite": invite})
	if st != http.StatusOK {
		f.t.Fatalf("start: %d %v", st, a)
	}
	return f.visit(c, a["url"])
}

func (f *oidcFixture) visit(c *http.Client, u string) (*http.Response, string) {
	f.t.Helper()
	resp, err := c.Get(u)
	must(f.t, err)
	defer resp.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return resp, b.String()
}

func edKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, [32]byte) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	return pub, priv, [32]byte(pub)
}

// Two providers that differ in algorithm, secret, PKCE and issuer path.
func TestOIDCLoginThroughUnlikeProviders(t *testing.T) {
	f := newOIDCFixture(t)
	f.configure("a", newTestIdP(t, jose.RS256, "", "", true))
	f.configure("b", newTestIdP(t, jose.ES256, "/realms/main", "hunter2", false))
	for _, name := range []string{"a", "b"} {
		pub, _, k := edKey(t)
		c := browser()
		if resp, body := f.run(c, name, oidcModePage, "", pub); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "No user") {
			t.Fatalf("%s: an identity nobody is linked to: %d %s", name, resp.StatusCode, body)
		}
		resp, _ := f.run(c, name, oidcModePage, f.invite(userA), pub)
		if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc, "/#login="+userA+".") {
			t.Fatalf("%s: %d to %q", name, resp.StatusCode, loc)
		}
		if !f.o.LoginValid(userA, k, time.Now()) {
			t.Fatalf("%s: the key does not work", name)
		}
	}
}

func TestOIDCEachTokenCheck(t *testing.T) {
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	f := newOIDCFixture(t)
	p := newTestIdP(t, jose.RS256, "", "", true)
	f.configure("a", p)
	set := func(k string, v any) func(map[string]any) { return func(c map[string]any) { c[k] = v } }
	cases := map[string]struct {
		tamper func(map[string]any)
		signer *jose.SigningKey
		ok     bool
	}{
		"untouched":      {ok: true},
		"azp ours":       {tamper: set("azp", "harness"), ok: true},
		"signature":      {signer: &jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: other, KeyID: "k"}}},
		"algorithm HMAC": {signer: &jose.SigningKey{Algorithm: jose.HS256, Key: bytes.Repeat([]byte{1}, 32)}},
		"iss":            {tamper: set("iss", "https://evil.example.com")},
		"aud":            {tamper: set("aud", "other")},
		"aud several":    {tamper: set("aud", []string{"harness", "other"})},
		"azp":            {tamper: set("azp", "other")},
		"exp":            {tamper: set("exp", time.Now().Add(-time.Hour).Unix())},
		"nonce":          {tamper: set("nonce", "other")},
		"nonce absent":   {tamper: func(c map[string]any) { delete(c, "nonce") }},
	}
	f.h.starts.minute = -1
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f.h.starts = oidcRate{}
			p.tamper, p.signer = c.tamper, c.signer
			pub, _, k := edKey(t)
			resp, body := f.run(browser(), "a", oidcModePage, f.invite(userA), pub)
			if got := f.o.LoginValid(userA, k, time.Now()); got != c.ok {
				t.Fatalf("logged in = %v, want %v (%d %s)", got, c.ok, resp.StatusCode, body)
			}
		})
	}
}

var codeRE = regexp.MustCompile(`<code id="code">([^<]+)</code>`)

func TestOIDCTerminalLoginNeedsTheCodeAndTheKey(t *testing.T) {
	f := newOIDCFixture(t)
	f.configure("a", newTestIdP(t, jose.RS256, "", "", true))
	attempt := func() (string, ed25519.PrivateKey, [32]byte) {
		pub, priv, k := edKey(t)
		_, body := f.run(browser(), "a", oidcModeCode, f.invite(userA), pub)
		m := codeRE.FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("no code: %s", body)
		}
		// What a sent link yields: the victim logged in, the key is not valid.
		if f.o.LoginValid(userA, k, time.Now()) {
			t.Fatal("the key works before the code was brought back")
		}
		return m[1], priv, k
	}
	finish := func(code string, key ed25519.PrivateKey) (int, map[string]string) {
		return f.post(http.DefaultClient, "/oidc/finish", "", map[string]string{"code": code, "sig": hex.EncodeToString(connauth.SignLoginFinish(key, code))})
	}
	code, key, k := attempt()
	st, a := finish(code, key)
	if st != http.StatusOK || a["user_id"] != userA || !f.o.LoginValid(userA, k, time.Now()) {
		t.Fatalf("finish: %d %v", st, a)
	}
	if st, _ := finish(code, key); st != http.StatusForbidden {
		t.Fatalf("a used code: %d", st)
	}
	code, key, k = attempt()
	_, wrong, _ := edKey(t)
	if st, _ := finish(code, wrong); st != http.StatusForbidden {
		t.Fatalf("another key: %d", st)
	}
	if st, _ := finish(code, key); st != http.StatusForbidden || f.o.LoginValid(userA, k, time.Now()) {
		t.Fatalf("the code survived a wrong key: %d", st)
	}
	code, key, k = attempt()
	f.h.now = func() time.Time { return time.Now().Add(oidcAttemptTTL) }
	if st, _ := finish(code, key); st != http.StatusForbidden || f.o.LoginValid(userA, k, time.Now()) {
		t.Fatalf("an expired code: %d", st)
	}
}

func TestOIDCLoginBelongsToTheBrowserThatStartedIt(t *testing.T) {
	f := newOIDCFixture(t)
	f.configure("a", newTestIdP(t, jose.RS256, "", "", true))
	pub, _, k := edKey(t)
	body := map[string]string{"provider": "a", "pubkey": hex.EncodeToString(pub), "mode": oidcModePage, "invite": f.invite(userA)}
	for _, origin := range []string{"", "https://evil.example.com"} {
		if st, _ := f.post(browser(), "/oidc/start", origin, body); st != http.StatusForbidden {
			t.Errorf("start from origin %q: %d", origin, st)
		}
	}
	attacker := browser()
	_, a := f.post(attacker, "/oidc/start", f.srv.URL, body)
	if resp, _ := f.visit(browser(), a["url"]); resp.StatusCode != http.StatusBadRequest || f.o.LoginValid(userA, k, time.Now()) {
		t.Fatalf("the victim's browser finished it: %d", resp.StatusCode)
	}
	if resp, _ := f.visit(attacker, a["url"]); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("control: the starting browser: %d", resp.StatusCode)
	}
}

func TestOIDCLoginRefusedWhenThingsChangedMeanwhile(t *testing.T) {
	f := newOIDCFixture(t)
	p := newTestIdP(t, jose.RS256, "", "", true)
	f.configure("a", p)
	pub, _, k := edKey(t)
	c := browser()
	_, a := f.post(c, "/oidc/start", f.srv.URL, map[string]string{"provider": "a", "pubkey": hex.EncodeToString(pub), "mode": oidcModePage, "invite": f.invite(userA)})
	f.configure("a", p)
	if resp, _ := f.visit(c, a["url"]); resp.StatusCode != http.StatusConflict {
		t.Fatalf("a provider written again: %d", resp.StatusCode)
	}
	f.live = false
	if resp, body := f.run(c, "a", oidcModePage, f.invite(userA), pub); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "disabled") {
		t.Fatalf("a disabled user: %d %s", resp.StatusCode, body)
	}
	if f.o.LoginValid(userA, k, time.Now()) {
		t.Fatal("a key works")
	}
}

func TestOIDCNotConfiguredAnswers404AndStartsAreLimited(t *testing.T) {
	f := newOIDCFixture(t)
	for _, path := range []string{"/oidc/providers", "/oidc/login", "/oidc/callback"} {
		if resp, _ := f.visit(browser(), f.srv.URL+path); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}
	f.configure("a", newTestIdP(t, jose.RS256, "", "hunter2", true))
	if resp, body := f.visit(browser(), f.srv.URL+"/oidc/providers"); resp.StatusCode != http.StatusOK || strings.Contains(body, "hunter2") {
		t.Errorf("providers: %d %s", resp.StatusCode, body)
	}
	pub, _, _ := edKey(t)
	now := time.Now()
	f.h.now = func() time.Time { return now }
	body := map[string]string{"provider": "a", "pubkey": hex.EncodeToString(pub), "mode": oidcModePage}
	for i := range oidcPerAddr {
		if st, a := f.post(browser(), "/oidc/start", f.srv.URL, body); st != http.StatusOK {
			t.Fatalf("start %d: %d %v", i, st, a)
		}
	}
	if st, _ := f.post(browser(), "/oidc/start", f.srv.URL, body); st != http.StatusTooManyRequests {
		t.Fatalf("one past the limit: %d", st)
	}
	now = now.Add(time.Minute)
	if st, _ := f.post(browser(), "/oidc/start", f.srv.URL, body); st != http.StatusOK {
		t.Fatalf("a minute later: %d", st)
	}
}
