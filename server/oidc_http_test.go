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

// pageCode is the code the redirect back to the WebUI carries, "" with none.
func pageCode(resp *http.Response) string {
	code, _ := strings.CutPrefix(resp.Header.Get("Location"), "/#login=")
	return code
}

func (f *oidcFixture) finish(code string, key ed25519.PrivateKey) (int, map[string]string) {
	return f.post(http.DefaultClient, "/oidc/finish", "", map[string]string{"code": code, "sig": hex.EncodeToString(connauth.SignLoginFinish(key, code))})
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
		pub, key, k := edKey(t)
		c := browser()
		if resp, body := f.run(c, name, oidcModePage, "", pub); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "No user") {
			t.Fatalf("%s: an identity nobody is linked to: %d %s", name, resp.StatusCode, body)
		}
		resp, _ := f.run(c, name, oidcModePage, f.invite(userA), pub)
		if resp.StatusCode != http.StatusSeeOther || pageCode(resp) == "" {
			t.Fatalf("%s: %d to %q", name, resp.StatusCode, resp.Header.Get("Location"))
		}
		if st, a := f.finish(pageCode(resp), key); st != http.StatusOK || a["user_id"] != userA {
			t.Fatalf("%s: finish: %d %v", name, st, a)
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
			f.h.starts, f.h.backs, f.h.ends = oidcRate{}, oidcRate{}, oidcRate{}
			p.tamper, p.signer = c.tamper, c.signer
			pub, key, k := edKey(t)
			resp, body := f.run(browser(), "a", oidcModePage, f.invite(userA), pub)
			if code := pageCode(resp); code != "" {
				f.finish(code, key)
			}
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
	finish := f.finish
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
	if resp, _ := f.visit(attacker, a["url"]); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("the same callback again: %d", resp.StatusCode)
	}
}

// A page on the same host can give the victim's browser the cookie of a login
// the attacker started. The victim's browser then gets the code, and nobody a
// login: the victim's page has no such key, and the attacker no code.
func TestOIDCPlantedCookieLinksNobodyAndLogsNobodyIn(t *testing.T) {
	f := newOIDCFixture(t)
	f.configure("a", newTestIdP(t, jose.RS256, "", "", true))
	for _, mode := range []string{oidcModePage, oidcModeCode} {
		pub, key, k := edKey(t)
		body := map[string]string{"provider": "a", "pubkey": hex.EncodeToString(pub), "mode": mode, "invite": f.invite(userA)}
		attacker, victim := browser(), browser()
		_, a := f.post(attacker, "/oidc/start", f.srv.URL, body)
		at, _ := url.Parse(f.srv.URL + "/oidc/")
		planted := attacker.Jar.Cookies(at)
		if len(planted) != 1 {
			t.Fatalf("cookies: %v", planted)
		}
		planted[0].Path = "/oidc/"
		victim.Jar.SetCookies(at, planted)
		resp, page := f.visit(victim, a["url"])
		code := pageCode(resp)
		if m := codeRE.FindStringSubmatch(page); m != nil {
			code = m[1]
		}
		if code == "" {
			t.Fatalf("%s: the plant did not take: %d %s", mode, resp.StatusCode, page)
		}
		if f.o.LoginValid(userA, k, time.Now()) || len(f.o.snapshot().Links) != 0 {
			t.Fatalf("%s: the callback alone logged in or linked", mode)
		}
		_, own, _ := edKey(t)
		if st, _ := f.finish(code, own); st != http.StatusForbidden {
			t.Fatalf("%s: the victim's own key: %d", mode, st)
		}
		if st, _ := f.finish(code, key); st != http.StatusForbidden || len(f.o.snapshot().Links) != 0 {
			t.Fatalf("%s: the code outlived it: %d", mode, st)
		}
	}
}

// A terminal's link and the WebUI, or two tabs, in one browser: the later one
// does not take the earlier one's place.
func TestOIDCTwoLoginsAtOnceInOneBrowser(t *testing.T) {
	f := newOIDCFixture(t)
	f.configure("a", newTestIdP(t, jose.RS256, "", "", true))
	_, err := f.o.Identify(f.o.snapshot().Providers[0].Issuer, "s1", "", f.invite(userA), time.Now())
	must(t, err)
	c := browser()
	var urls []string
	var keys []ed25519.PrivateKey
	for _, mode := range []string{oidcModeCode, oidcModePage} {
		pub, key, _ := edKey(t)
		_, a := f.post(c, "/oidc/start", f.srv.URL, map[string]string{"provider": "a", "pubkey": hex.EncodeToString(pub), "mode": mode})
		urls, keys = append(urls, a["url"]), append(keys, key)
	}
	at, _ := url.Parse(f.srv.URL + "/oidc/")
	for i, u := range urls {
		resp, page := f.visit(c, u)
		code := pageCode(resp)
		if m := codeRE.FindStringSubmatch(page); m != nil {
			code = m[1]
		}
		if st, a := f.finish(code, keys[i]); st != http.StatusOK {
			t.Errorf("login %d: callback %d, finish %d %v", i, resp.StatusCode, st, a)
		}
		if left := len(c.Jar.Cookies(at)); left != len(urls)-1-i {
			t.Errorf("after login %d the browser keeps %d cookies", i, left)
		}
	}
}

func TestOIDCPublicURLChangedMeanwhileSaysSo(t *testing.T) {
	f := newOIDCFixture(t)
	f.configure("a", newTestIdP(t, jose.RS256, "", "", true))
	pub, _, _ := edKey(t)
	c := browser()
	_, a := f.post(c, "/oidc/start", f.srv.URL, map[string]string{"provider": "a", "pubkey": hex.EncodeToString(pub), "mode": oidcModePage})
	other := "http://localhost:1"
	must(t, f.o.SetServer(&other, nil))
	// The provider still sends the browser to the address it was given.
	resp, body := f.visit(c, a["url"])
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "changed meanwhile") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

func TestOIDCRefusedLoginKeepsTheInvitation(t *testing.T) {
	f := newOIDCFixture(t)
	p := newTestIdP(t, jose.RS256, "", "", true)
	f.configure("a", p)
	prov := f.o.snapshot().Providers[0]
	_, err := f.o.Identify(prov.Issuer, "another", "", f.invite(userA), time.Now())
	must(t, err)
	for range maxLoginsPerUser {
		_, _, k := edKey(t)
		_, err := f.o.AddLogin(userA, "a", prov.Revision, "another", k, 0, time.Now())
		must(t, err)
	}
	pub, key, _ := edKey(t)
	resp, _ := f.run(browser(), "a", oidcModePage, f.invite(userA), pub)
	if st, a := f.finish(pageCode(resp), key); st != http.StatusForbidden || !strings.Contains(a["error"], "logins already") {
		t.Fatalf("one login too many: %d %v", st, a)
	}
	if st := f.o.snapshot(); len(st.Invites) != 1 || len(st.Links) != 1 {
		t.Fatalf("invitations %d, links %d", len(st.Invites), len(st.Links))
	}
}

func TestOIDCCallbacksAreLimited(t *testing.T) {
	f := newOIDCFixture(t)
	f.configure("a", newTestIdP(t, jose.RS256, "", "", true))
	now := time.Now()
	f.h.now = func() time.Time { return now }
	pub, _, _ := edKey(t)
	for i := range oidcPerAddr + 1 {
		f.h.starts = oidcRate{}
		resp, _ := f.run(browser(), "a", oidcModePage, "", pub)
		want := http.StatusForbidden // nobody is linked
		if i == oidcPerAddr {
			want = http.StatusTooManyRequests
		}
		if resp.StatusCode != want {
			t.Fatalf("callback %d: %d, want %d", i, resp.StatusCode, want)
		}
	}
}

// What the callback saw may be gone when the code comes back.
func TestOIDCFinishLooksAgain(t *testing.T) {
	f := newOIDCFixture(t)
	p := newTestIdP(t, jose.RS256, "", "", true)
	for name, change := range map[string]func(){
		"provider written again": func() { f.configure("a", p) },
		"user disabled":          func() { f.live = false },
		"nothing":                func() {},
	} {
		f.live = true
		f.configure("a", p)
		pub, key, k := edKey(t)
		resp, _ := f.run(browser(), "a", oidcModePage, f.invite(userB), pub)
		change()
		st, a := f.finish(pageCode(resp), key)
		if ok := name == "nothing"; (st == http.StatusOK) != ok || f.o.LoginValid(userB, k, time.Now()) != ok || (len(f.o.snapshot().Invites) == 0) != ok {
			t.Errorf("%s: %d %v", name, st, a)
		}
		must(t, f.o.ForgetUser(userB))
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
