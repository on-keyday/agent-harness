//go:build !js

package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

const idpSecret = "hunter2-client"

// startIdP is a provider that logs everybody in as alice@example.com at once.
func startIdP(t *testing.T) *httptest.Server {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	idp := httptest.NewServer(mux)
	t.Cleanup(idp.Close)
	answer := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, map[string]any{"issuer": idp.URL, "authorization_endpoint": idp.URL + "/auth", "token_endpoint": idp.URL + "/token",
			"jwks_uri": idp.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k", Algorithm: "RS256", Use: "sig"}}})
	})
	// The code is the nonce: the test drives one login at a time.
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {q.Get("nonce")}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_, secret, _ := r.BasicAuth()
		if secret == "" {
			secret = r.FormValue("client_secret")
		}
		if secret != idpSecret {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k"}}, nil)
		if err != nil {
			t.Error(err)
			return
		}
		claims, _ := json.Marshal(map[string]any{"iss": idp.URL, "sub": "alice-sub", "aud": "harness", "nonce": r.FormValue("code"),
			"email": "alice@example.com", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()})
		jws, err := signer.Sign(claims)
		if err != nil {
			t.Error(err)
			return
		}
		raw, _ := jws.CompactSerialize()
		answer(w, map[string]any{"access_token": "a", "token_type": "Bearer", "id_token": raw})
	})
	return idp
}

var loginCode = regexp.MustCompile(`<code[^>]*>([^<]+)</code>`)

// terminalLogin runs `login` with a person at both ends: they open the link in
// a browser, log in, and type the code back.
func terminalLogin(t *testing.T, ctx context.Context, target, file string) (cli.LoginResult, error) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inR.Close()
	// An invitation is typed, so that it is in no argument list.
	typed := ""
	if strings.Contains(target, "#invite=") {
		typed, target = target, "-"
	}
	go func() {
		defer inW.Close()
		if typed != "" {
			// Beside the reads below: login prints its question first.
			go io.WriteString(inW, typed+"\n")
		}
		sc := bufio.NewScanner(outR)
		if !sc.Scan() {
			return
		}
		go io.Copy(io.Discard, outR)
		_, after, _ := strings.Cut(sc.Text(), "Open in any browser:")
		link, err := url.Parse(strings.TrimSpace(after))
		if err != nil {
			t.Error(err)
			return
		}
		q, _ := url.ParseQuery(link.Fragment)
		jar, _ := cookiejar.New(nil)
		hc := &http.Client{Jar: jar}
		origin := link.Scheme + "://" + link.Host
		body, _ := json.Marshal(map[string]string{"provider": "home", "pubkey": q.Get("key"), "mode": "code", "invite": q.Get("invite")})
		req, _ := http.NewRequest(http.MethodPost, origin+"/oidc/start", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		resp, err := hc.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		var a struct{ URL string }
		_ = json.NewDecoder(resp.Body).Decode(&a)
		resp.Body.Close()
		if resp, err = hc.Get(a.URL); err != nil {
			t.Error(err)
			return
		}
		page, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if m := loginCode.FindSubmatch(page); m != nil {
			_, _ = io.WriteString(inW, string(m[1])+"\n")
		}
	}()
	r, err := cli.Login(ctx, target, file, inR, outW)
	outW.Close()
	return r, err
}

// The whole of a user without a key, from the words an operator types: the
// provider set on a running server, the invitation, the login in a terminal,
// what the login may do, and each thing that ends it while a connection is
// open on it.
func TestOIDCLoginEndToEnd(t *testing.T) {
	_, cid := startCredentialServer(t, "operator-secret")
	idp := startIdP(t)
	dir := t.TempDir()
	base := "http://" + cid.Addr.String()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	op, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatal(err)
	}
	defer op.Close()
	var said bytes.Buffer // everything any answer shows
	do := func(f func(io.Writer) error) string {
		t.Helper()
		var b bytes.Buffer
		if err := f(&b); err != nil {
			t.Fatal(err)
		}
		said.Write(b.Bytes())
		return b.String()
	}

	if _, err := terminalLogin(t, ctx, base, filepath.Join(dir, "early.cred")); err == nil || !strings.Contains(err.Error(), "offers no login") {
		t.Errorf("login with nothing configured: %v", err)
	}
	set, err := verb.ParseCmdOidcSet(verb.CLI, []string{"--public-url", base}, nil)
	if err != nil {
		t.Fatal(err)
	}
	do(func(w io.Writer) error { return cli.OIDCSetWith(ctx, op, set, w) })
	prov, err := verb.ParseCmdOidcProviderSet(verb.CLI, []string{"home", "--issuer", idp.URL, "--client-id", "harness"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	secret := idpSecret
	putProvider := func() string {
		return do(func(w io.Writer) error { return cli.OIDCProviderSetWith(ctx, op, prov, &secret, w) })
	}
	if out := putProvider(); !strings.Contains(out, base+"/oidc/callback") {
		t.Errorf("provider set does not name the redirect uri: %s", out)
	}

	add, err := verb.ParseCmdUserAdd(verb.CLI, []string{"alice", "--invite"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, err := cli.IssueCredential(ctx, op, add)
	if err != nil {
		t.Fatal(err)
	}
	if h.Cred != nil || h.Invite == nil || !strings.HasPrefix(h.Invite.URL, base+"/#invite=") {
		t.Fatalf("user add --invite: %+v", h)
	}
	n := 0
	login := func(target string) (string, error) {
		n++
		f := filepath.Join(dir, strings.Repeat("l", n)+".cred")
		_, err := terminalLogin(t, ctx, target, f)
		return f, err
	}
	dial := func(file string) (*cli.Client, error) {
		t.Setenv(connauth.CredentialFileEnv, file)
		defer t.Setenv(connauth.CredentialFileEnv, "")
		return cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	}
	if _, err := login(base); err == nil {
		t.Error("an identity nobody invited logged in")
	}
	file, err := login(h.Invite.URL)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("login file: %v %v", fi.Mode(), err)
	}
	al, err := dial(file)
	if err != nil {
		t.Fatal(err)
	}
	me, err := cli.WhoAmIWith(ctx, al)
	if err != nil || me.PrincipalTaskId != h.TaskID {
		t.Fatalf("the login is %x, want alice: %v", me.PrincipalTaskId.Id, err)
	}
	// What a user with a key may do, a user without one may too.
	cred, err := verb.ParseCmdCredentialNew(verb.CLI, []string{"--ttl", "1h", "--name", "ci"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.IssueCredential(ctx, al, cred); err != nil {
		t.Errorf("a user without a key issues no credential: %v", err)
	}
	if _, err := al.OIDCShow(ctx); err == nil {
		t.Error("a user read the providers' configuration")
	}
	al.Close()

	aliceID := hex.EncodeToString(h.TaskID.Id[:])
	var hit *cli.OIDCAffected
	rm := verb.OIDCProviderRmAction{Name: "home"}
	if err := cli.OIDCProviderRmWith(ctx, op, rm, io.Discard); !errors.As(err, &hit) || !strings.Contains(hit.List(), "alice") {
		t.Errorf("provider rm without --force: %v", err)
	}
	rm.Force = true
	ends := []struct {
		what  string
		end   func(own *cli.Client, file string) error
		again func() string // makes the user able to log in again; the target
	}{
		{"logout", func(own *cli.Client, file string) error {
			// No file is named here any more: it ends what the connection proved.
			return cli.LogoutWith(ctx, own, &said)
		}, func() string { return base }},
		{"user logins --end all", func(*cli.Client, string) error {
			return cli.UserLoginsWith(ctx, op, verb.UserLoginsAction{User: "alice", End: verb.AllLogins}, &said)
		}, func() string { return base }},
		{"user disable", func(*cli.Client, string) error {
			_, err := cli.UserDisable(ctx, op, "alice", false)
			return err
		}, func() string {
			do(func(w io.Writer) error { return cli.UserEnableWith(ctx, op, "alice", w) })
			return base
		}},
		{"oidc provider rm --force", func(*cli.Client, string) error { return cli.OIDCProviderRmWith(ctx, op, rm, &said) },
			func() string { putProvider(); return base }},
		{"user unlink", func(*cli.Client, string) error {
			return cli.UserUnlinkWith(ctx, op, verb.UserUnlinkAction{User: "alice", Issuer: "home"}, &said)
		}, func() string {
			inv, _, err := cli.UserInvite(ctx, op, aliceID)
			if err != nil {
				t.Fatal(err)
			}
			return inv.URL
		}},
	}
	for _, e := range ends {
		own, err := dial(file)
		if err != nil {
			t.Fatalf("before %s: %v", e.what, err)
		}
		if err := e.end(own, file); err != nil {
			t.Fatalf("%s: %v", e.what, err)
		}
		select {
		case <-own.Peer().Done():
		case <-time.After(5 * time.Second):
			t.Errorf("%s left the open connection up", e.what)
		}
		own.Close()
		if c, err := dial(file); err == nil {
			c.Close()
			t.Errorf("the login works after %s", e.what)
		}
		if file, err = login(e.again()); err != nil {
			t.Fatalf("log in again after %s: %v", e.what, err)
		}
	}

	do(func(w io.Writer) error { return cli.UserLsWith(ctx, op, true, w) })
	do(func(w io.Writer) error { return cli.UserLoginsWith(ctx, op, verb.UserLoginsAction{JSON: true}, w) })
	do(func(w io.Writer) error { return cli.OIDCLsWith(ctx, op, true, w) })
	if strings.Contains(said.String(), idpSecret) {
		t.Error("an answer shows the client secret")
	}
}

func TestLoginTTLTextIsWhatTheFlagTakes(t *testing.T) {
	for want, d := range map[string]time.Duration{"7d": 7 * 24 * time.Hour, "12h": 12 * time.Hour, "36h30m": 36*time.Hour + 30*time.Minute, "5m": 5 * time.Minute, "10m": 10 * time.Minute, "1h0m5s": time.Hour + 5*time.Second} {
		got := cli.LoginTTLText(uint64(d.Milliseconds()))
		if got != want {
			t.Errorf("LoginTTLText(%s) = %q, want %q", d, got, want)
		}
		if back, err := verb.ParseLoginTTL(got); err != nil || back != d {
			t.Errorf("--login-ttl %s is %s, %v", got, back, err)
		}
	}
}
