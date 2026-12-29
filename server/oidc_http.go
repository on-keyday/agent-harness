package server

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The browser's part of an OIDC login (docs/superpowers/specs/2026-12-29-oidc-login-design.md
// §6). The server is the OIDC client: it sends the browser to the provider,
// exchanges the code and verifies the ID token. What comes out is a key, made
// by the client that asked, that logs its user in for a limited time.

//go:embed oidcweb
var oidcWeb embed.FS

var oidcPage = template.Must(template.ParseFS(oidcWeb, "oidcweb/page.html"))

const (
	oidcCookie       = "harness_oidc"
	oidcAttemptTTL   = 10 * time.Minute
	oidcMaxBody      = 8 << 10
	oidcMaxCodes     = 64
	oidcIdPTimeout   = 10 * time.Second
	oidcPerAddr      = 10 // starts, callbacks and finishes, each a minute from one address
	oidcTotal        = 60 // and from all together
	oidcCallbackPath = "/oidc/callback"

	oidcModePage = "page"
	oidcModeCode = "code"
)

// oidcAttempt is a login the browser has begun. It travels in the browser's own
// cookie, sealed, so an unfinished login costs the server nothing.
type oidcAttempt struct {
	State, Nonce, Verifier string
	Provider               string
	Revision               uint64
	Pub                    string // hex
	Mode                   string
	Invite                 string
	Expires                time.Time
}

// oidcCode is a verified identity waiting for the client that started the login
// to bring the code back. Nothing is linked and no key works before that: the
// cookie proves that this server made the attempt, not that this browser asked
// for it, since a page on the same host may have set it.
type oidcCode struct {
	provider, issuer, subject, email string
	revision                         uint64
	invite                           string
	pub                              [32]byte
	surface                          protocol.ClientSurface
	expires                          time.Time
}

type oidcProviderClient struct {
	revision uint64
	provider *oidc.Provider
	pkce     bool
}

type oidcHTTP struct {
	store    *OIDCStore
	userLive func(user string) bool
	now      func() time.Time
	http     *http.Client
	seal     cipher.AEAD

	mu      sync.Mutex
	clients map[string]oidcProviderClient // by provider name
	codes   map[string]oidcCode           // by the code's hash
	used    map[string]time.Time          // the attempts whose callback came, by state, until they expire
	starts  oidcRate
	backs   oidcRate
	ends    oidcRate
}

func newOIDCHTTP(store *OIDCStore, userLive func(string) bool) (*oidcHTTP, error) {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &oidcHTTP{store: store, userLive: userLive, now: time.Now, seal: seal,
		http:    &http.Client{Timeout: oidcIdPTimeout},
		clients: map[string]oidcProviderClient{}, codes: map[string]oidcCode{}, used: map[string]time.Time{}}, nil
}

// oidcRate counts requests in the current minute.
type oidcRate struct {
	minute int64
	total  int
	addrs  map[string]int
}

func (r *oidcRate) allow(remote string, now time.Time) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	if m := now.Unix() / 60; r.addrs == nil || m != r.minute {
		*r = oidcRate{minute: m, addrs: map[string]int{}}
	}
	if r.total >= oidcTotal || r.addrs[host] >= oidcPerAddr {
		return false
	}
	r.total++
	r.addrs[host]++
	return true
}

func (h *oidcHTTP) allow(r *oidcRate, req *http.Request) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return r.allow(req.RemoteAddr, h.now())
}

func (h *oidcHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	st := h.store.snapshot()
	if st.PublicURL == "" || len(st.Providers) == 0 {
		http.NotFound(w, r)
		return
	}
	hd := w.Header()
	hd.Set("Cache-Control", "no-store")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	r.Body = http.MaxBytesReader(w, r.Body, oidcMaxBody)
	switch r.Method + " " + r.URL.Path {
	case "GET /oidc/providers":
		names := []string{}
		for _, p := range st.Providers {
			names = append(names, p.Name)
		}
		writeOIDCJSON(w, http.StatusOK, map[string]any{"public_url": st.PublicURL, "providers": names})
	case "GET /oidc/login":
		h.page(w, http.StatusOK, oidcPageData{Login: true})
	case "GET /oidc/login.js", "GET /oidc/page.css":
		http.ServeFileFS(w, r, oidcWeb, "oidcweb/"+strings.TrimPrefix(r.URL.Path, "/oidc/"))
	case "POST /oidc/start":
		h.start(w, r, st)
	case "GET " + oidcCallbackPath:
		h.callback(w, r, st)
	case "POST /oidc/finish":
		h.finish(w, r)
	default:
		http.NotFound(w, r)
	}
}

type oidcPageData struct {
	Login   bool   // the page a CLI's link opens
	Code    string // the one-time code to carry back
	Problem string
}

func (h *oidcHTTP) page(w http.ResponseWriter, status int, d oidcPageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = oidcPage.Execute(w, d)
}

func (h *oidcHTTP) problem(w http.ResponseWriter, status int, text string) {
	h.page(w, status, oidcPageData{Problem: text})
}

func writeOIDCJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oidcError(w http.ResponseWriter, status int, text string) {
	writeOIDCJSON(w, status, map[string]string{"error": text})
}

// readOIDCJSON: the content type is one a cross-origin page cannot send without
// a preflight, which nothing here answers.
func readOIDCJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); ct != "application/json" {
		oidcError(w, http.StatusUnsupportedMediaType, "want application/json")
		return false
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		oidcError(w, http.StatusBadRequest, "bad request body")
		return false
	}
	return true
}

func parseLoginKey(s string) (pub [32]byte, ok bool) {
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != len(pub) {
		return pub, false
	}
	copy(pub[:], raw)
	return pub, credentialKeyUsable(pub)
}

// start answers with the provider's URL for the browser to go to. Only the
// page itself may ask (the Origin check): a link that could start a login for a
// key somebody else holds would give them the login.
func (h *oidcHTTP) start(w http.ResponseWriter, r *http.Request, st oidcState) {
	if r.Header.Get("Origin") != st.PublicURL {
		oidcError(w, http.StatusForbidden, "a login starts at "+st.PublicURL)
		return
	}
	if !h.allow(&h.starts, r) {
		oidcError(w, http.StatusTooManyRequests, "too many logins started; try again in a minute")
		return
	}
	var req struct{ Provider, Pubkey, Mode, Invite string }
	if !readOIDCJSON(w, r, &req) {
		return
	}
	pub, ok := parseLoginKey(req.Pubkey)
	if !ok || (req.Mode != oidcModePage && req.Mode != oidcModeCode) || len(req.Invite) > 64 {
		oidcError(w, http.StatusBadRequest, "bad key, mode or invitation")
		return
	}
	i := slices.IndexFunc(st.Providers, func(p OIDCProvider) bool { return p.Name == req.Provider })
	if i < 0 {
		oidcError(w, http.StatusNotFound, "no such provider")
		return
	}
	p := st.Providers[i]
	client, err := h.client(p)
	if err != nil {
		slog.Warn("oidc: provider not usable", "provider", p.Name, "err", err)
		oidcError(w, http.StatusBadGateway, "the identity provider cannot be reached")
		return
	}
	state, err1 := newSecret()
	nonce, err2 := newSecret()
	if err := errors.Join(err1, err2); err != nil {
		oidcError(w, http.StatusInternalServerError, "internal error")
		return
	}
	a := oidcAttempt{State: state, Nonce: nonce, Provider: p.Name, Revision: p.Revision,
		Pub: hex.EncodeToString(pub[:]), Mode: req.Mode, Invite: req.Invite, Expires: h.now().Add(oidcAttemptTTL)}
	opts := []oauth2.AuthCodeOption{oidc.Nonce(nonce)}
	if client.pkce {
		a.Verifier = oauth2.GenerateVerifier()
		opts = append(opts, oauth2.S256ChallengeOption(a.Verifier))
	}
	h.setCookie(w, st, h.sealAttempt(a), int(oidcAttemptTTL/time.Second))
	writeOIDCJSON(w, http.StatusOK, map[string]string{"url": h.oauth(p, client, st).AuthCodeURL(state, opts...)})
}

func (h *oidcHTTP) setCookie(w http.ResponseWriter, st oidcState, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: value, Path: "/oidc/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(st.PublicURL, "https://")})
}

func (h *oidcHTTP) sealAttempt(a oidcAttempt) string {
	b, _ := json.Marshal(a) // strings, a number and a time: cannot fail
	return base64.RawURLEncoding.EncodeToString(h.seal.Seal(nil, nil, b, []byte(oidcCookie)))
}

func (h *oidcHTTP) openAttempt(r *http.Request) (a oidcAttempt, ok bool) {
	c, err := r.Cookie(oidcCookie)
	if err != nil {
		return a, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return a, false
	}
	b, err := h.seal.Open(nil, nil, raw, []byte(oidcCookie))
	if err != nil || json.Unmarshal(b, &a) != nil {
		return a, false
	}
	return a, a.Expires.After(h.now())
}

func (h *oidcHTTP) oauth(p OIDCProvider, c oidcProviderClient, st oidcState) *oauth2.Config {
	return &oauth2.Config{ClientID: p.ClientID, ClientSecret: p.ClientSecret, Endpoint: c.provider.Endpoint(),
		RedirectURL: st.PublicURL + oidcCallbackPath, Scopes: p.Scopes}
}

// client is p's discovery document and keys, fetched once per revision of p.
func (h *oidcHTTP) client(p OIDCProvider) (oidcProviderClient, error) {
	h.mu.Lock()
	c, ok := h.clients[p.Name]
	h.mu.Unlock()
	if ok && c.revision == p.Revision {
		return c, nil
	}
	c, err := discoverOIDC(h.http, p)
	if err != nil {
		return c, err
	}
	h.mu.Lock()
	h.clients[p.Name] = c
	h.mu.Unlock()
	return c, nil
}

// discoverOIDC reads p's discovery document. go-oidc refuses one that names
// another issuer. The context is not a request's: go-oidc keeps it for the key
// fetches that follow, and the client's timeout bounds each.
func discoverOIDC(hc *http.Client, p OIDCProvider) (oidcProviderClient, error) {
	prov, err := oidc.NewProvider(oidc.ClientContext(context.Background(), hc), p.Issuer)
	if err != nil {
		return oidcProviderClient{}, err
	}
	var doc struct {
		JWKS    string   `json:"jwks_uri"`
		Methods []string `json:"code_challenge_methods_supported"`
	}
	if err := prov.Claims(&doc); err != nil {
		return oidcProviderClient{}, err
	}
	ep := prov.Endpoint()
	for _, raw := range []string{ep.AuthURL, ep.TokenURL, doc.JWKS} {
		u, err := url.Parse(raw)
		if err != nil {
			return oidcProviderClient{}, errors.New("the discovery document names an endpoint that is not a URL")
		}
		u.RawQuery = ""
		if _, err := httpsOrLoopback(u.String()); err != nil {
			return oidcProviderClient{}, errors.New("the discovery document names an endpoint that is not https")
		}
	}
	return oidcProviderClient{revision: p.Revision, provider: prov, pkce: slices.Contains(doc.Methods, "S256")}, nil
}

const oidcNotLinked = "No user of this harness is linked to that account. Ask the operator for an invitation."

func (h *oidcHTTP) callback(w http.ResponseWriter, r *http.Request, st oidcState) {
	a, ok := h.openAttempt(r)
	h.setCookie(w, st, "", -1)
	q := r.URL.Query()
	if !ok || subtle.ConstantTimeCompare([]byte(a.State), []byte(q.Get("state"))) != 1 {
		h.problem(w, http.StatusBadRequest, "This login was not started in this browser, or it took too long. Start it again.")
		return
	}
	// Each callback makes this server ask the provider with its client secret.
	if !h.allow(&h.backs, r) {
		h.problem(w, http.StatusTooManyRequests, "Too many logins at once. Start it again in a minute.")
		return
	}
	if !h.useAttempt(a) {
		h.problem(w, http.StatusBadRequest, "This login was finished already. Start it again.")
		return
	}
	i := slices.IndexFunc(st.Providers, func(p OIDCProvider) bool { return p.Name == a.Provider && p.Revision == a.Revision })
	if i < 0 {
		h.problem(w, http.StatusConflict, "The identity provider's configuration changed meanwhile. Start the login again.")
		return
	}
	p := st.Providers[i]
	if q.Get("code") == "" {
		slog.Info("oidc: the provider refused a login", "provider", p.Name, "error", q.Get("error"))
		h.problem(w, http.StatusForbidden, "The identity provider did not log you in.")
		return
	}
	subject, email, err := h.verify(r.Context(), st, p, a, q.Get("code"))
	if err != nil {
		slog.Warn("oidc: login refused", "provider", p.Name, "err", err)
		h.problem(w, http.StatusForbidden, "The identity provider's answer could not be verified.")
		return
	}
	now := h.now()
	user, err := h.store.WouldIdentify(p.Issuer, subject, email, a.Invite, now)
	if err != nil {
		slog.Info("oidc: no user for an identity", "issuer", p.Issuer, "sub", subject, "reason", err)
		text := oidcNotLinked
		if !errors.Is(err, ErrNotLinked) {
			text = "The invitation was not accepted: " + err.Error() + "."
		}
		h.problem(w, http.StatusForbidden, text)
		return
	}
	if !h.userLive(user) {
		h.problem(w, http.StatusForbidden, "This user is disabled.")
		return
	}
	pub, _ := parseLoginKey(a.Pub)
	c := oidcCode{provider: p.Name, issuer: p.Issuer, revision: p.Revision, subject: subject, email: email, invite: a.Invite,
		pub: pub, surface: protocol.ClientSurface_Cli, expires: now.Add(oidcAttemptTTL)}
	if a.Mode == oidcModePage {
		c.surface = protocol.ClientSurface_Webui
	}
	code, err := h.addCode(c)
	if err != nil {
		h.problem(w, http.StatusServiceUnavailable, "Too many logins are waiting to be finished. Try again later.")
		return
	}
	if a.Mode == oidcModePage {
		// The page finishes at once. The code works once, and only signed with
		// the key of the tab that started the login.
		http.Redirect(w, r, "/#login="+code, http.StatusSeeOther)
		return
	}
	h.page(w, http.StatusOK, oidcPageData{Code: code})
}

// verify exchanges code and checks the ID token. go-oidc checks the signature
// (the provider's asymmetric algorithms only), iss, aud and exp, and leaves
// nonce and azp to its caller.
func (h *oidcHTTP) verify(ctx context.Context, st oidcState, p OIDCProvider, a oidcAttempt, code string) (subject, email string, err error) {
	client, err := h.client(p)
	if err != nil {
		return "", "", err
	}
	ctx = oidc.ClientContext(ctx, h.http)
	var opts []oauth2.AuthCodeOption
	if a.Verifier != "" {
		opts = append(opts, oauth2.VerifierOption(a.Verifier))
	}
	tok, err := h.oauth(p, client, st).Exchange(ctx, code, opts...)
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) {
			// Not the body: it is the provider's, and may repeat the request.
			return "", "", errors.New("the token endpoint refused the code: " + re.ErrorCode)
		}
		return "", "", err
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return "", "", errors.New("the token answer has no ID token")
	}
	id, err := client.provider.Verifier(&oidc.Config{ClientID: p.ClientID, Now: h.now}).Verify(ctx, raw)
	if err != nil {
		return "", "", err
	}
	if id.Nonce == "" || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(a.Nonce)) != 1 {
		return "", "", errors.New("the ID token carries another nonce")
	}
	var c struct {
		AZP   string `json:"azp"`
		Email string `json:"email"`
	}
	if err := id.Claims(&c); err != nil {
		return "", "", err
	}
	if c.AZP != "" && c.AZP != p.ClientID || c.AZP == "" && len(id.Audience) > 1 {
		return "", "", errors.New("the ID token was issued to another client")
	}
	if id.Subject == "" || len(id.Subject) > 255 {
		return "", "", errors.New("the ID token has no usable subject")
	}
	if len(c.Email) > 254 {
		c.Email = ""
	}
	return id.Subject, c.Email, nil
}

// useAttempt marks a's callback as taken; false when it was before.
func (h *oidcHTTP) useAttempt(a oidcAttempt) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for state, expires := range h.used {
		if !expires.After(h.now()) {
			delete(h.used, state)
		}
	}
	if _, ok := h.used[a.State]; ok {
		return false
	}
	h.used[a.State] = a.Expires
	return true
}

func (h *oidcHTTP) addCode(c oidcCode) (string, error) {
	code, err := newSecret()
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, old := range h.codes {
		if !old.expires.After(h.now()) {
			delete(h.codes, k)
		}
	}
	if len(h.codes) >= oidcMaxCodes {
		return "", errors.New("too many codes")
	}
	h.codes[hashSecret(code)] = c
	return code, nil
}

// finish makes a client's key valid: it brings the code, which the page took
// from its address and a terminal's user carried over from the browser, signed
// with the key the login was started for. A code is used up
// by the first attempt, a wrong signature included.
func (h *oidcHTTP) finish(w http.ResponseWriter, r *http.Request) {
	if !h.allow(&h.ends, r) {
		oidcError(w, http.StatusTooManyRequests, "too many attempts; try again in a minute")
		return
	}
	var req struct{ Code, Sig string }
	if !readOIDCJSON(w, r, &req) {
		return
	}
	sig, err := hex.DecodeString(req.Sig)
	if err != nil {
		oidcError(w, http.StatusBadRequest, "bad signature encoding")
		return
	}
	hash := hashSecret(req.Code)
	h.mu.Lock()
	c, ok := h.codes[hash]
	delete(h.codes, hash)
	h.mu.Unlock()
	now := h.now()
	if !ok || !c.expires.After(now) || !connauth.VerifyLoginFinish(ed25519.PublicKey(c.pub[:]), req.Code, sig) {
		oidcError(w, http.StatusForbidden, "the code is wrong, used or expired; start the login again")
		return
	}
	user, expires, err := h.logIn(c, now)
	if err != nil {
		oidcError(w, http.StatusForbidden, err.Error())
		return
	}
	writeOIDCJSON(w, http.StatusOK, map[string]any{"user_id": user, "expires_at": expires.UTC()})
}

func (h *oidcHTTP) logIn(c oidcCode, now time.Time) (user string, expires time.Time, err error) {
	// All of it may have changed since the callback looked. The provider first:
	// an invitation is not to be used up on one that is gone.
	st := h.store.snapshot()
	if !slices.ContainsFunc(st.Providers, func(p OIDCProvider) bool { return p.Name == c.provider && p.Revision == c.revision }) {
		return "", expires, errors.New("the identity provider's configuration changed meanwhile; start the login again")
	}
	if user, err = h.store.WouldIdentify(c.issuer, c.subject, c.email, c.invite, now); err != nil {
		return "", expires, err
	}
	if !h.userLive(user) {
		return "", expires, errors.New("this user is disabled")
	}
	if user, err = h.store.Identify(c.issuer, c.subject, c.email, c.invite, now); err != nil {
		return "", expires, err
	}
	expires, err = h.store.AddLogin(user, c.provider, c.revision, c.subject, c.pub, c.surface, now)
	return user, expires, err
}
