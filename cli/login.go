//go:build !js

package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/harnessdirs"
)

// LoginResult is a login made on this host.
type LoginResult struct {
	File      string // holds the credential
	Server    string // the server's address, as --server-cid takes it
	ExpiresAt time.Time
}

// Login logs in through an identity provider (OIDC login design §6): the key is
// made here, the person carries the link to a browser and the code back. target
// is the server's https address, an invitation link, or - to ask for either; file "" is the default
// place, where a login replaces the one before it.
func Login(ctx context.Context, target, file string, in io.Reader, out io.Writer) (LoginResult, error) {
	return loginWith(ctx, &http.Client{Timeout: 30 * time.Second}, target, file, in, out)
}

func loginWith(ctx context.Context, hc *http.Client, target, file string, in io.Reader, out io.Writer) (res LoginResult, err error) {
	fail := func(err error) (LoginResult, error) { return LoginResult{}, fmt.Errorf("login: %w", err) }
	answers := bufio.NewReader(in)
	if target == "-" {
		fmt.Fprint(out, "The server's address or the invitation link: ")
		if target, err = answers.ReadString('\n'); err != nil && !errors.Is(err, io.EOF) {
			return fail(err)
		}
	}
	origin, invite, err := loginTarget(target)
	if err != nil {
		return fail(err)
	}
	var conf struct {
		PublicURL string   `json:"public_url"`
		Providers []string `json:"providers"`
	}
	if err := loginHTTP(ctx, hc, http.MethodGet, origin.String()+"/oidc/providers", nil, &conf); err != nil {
		if errors.Is(err, errLoginNotFound) {
			err = fmt.Errorf("%s offers no login through an identity provider (the operator sets it up with `oidc set` and `oidc provider set`)", origin)
		}
		return fail(err)
	}
	// Before anybody is sent to a browser: a file that cannot be written.
	var f *os.File
	if file != "" {
		if f, err = createSecretFile(file); err != nil {
			return fail(err)
		}
		defer func() {
			f.Close()
			if err != nil {
				os.Remove(file)
			}
		}()
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fail(err)
	}
	link := conf.PublicURL + "/oidc/login#key=" + hex.EncodeToString(pub)
	if invite != "" {
		link += "&invite=" + url.QueryEscape(invite)
	}
	fmt.Fprintf(out, "Open in any browser:  %s\nKey check: %s (the page shows the same)\nCode from the page: ", link, connauth.LoginKeyCheck(pub))
	code, rerr := answers.ReadString('\n')
	code = strings.TrimSpace(code)
	if code == "" {
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return fail(rerr)
		}
		return fail(errors.New("no code given; nothing was changed"))
	}
	var done struct {
		UserID    string    `json:"user_id"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := loginHTTP(ctx, hc, http.MethodPost, origin.String()+"/oidc/finish",
		map[string]string{"code": code, "sig": hex.EncodeToString(connauth.SignLoginFinish(priv, code))}, &done); err != nil {
		return fail(err)
	}
	tid, err := parseTaskIDHex(done.UserID)
	if err != nil {
		return fail(fmt.Errorf("the server answered no user: %w", err))
	}
	secret := connauth.Credential{TaskID: tid, Key: priv}.Secret() + "\n"
	if f != nil {
		if _, err := f.WriteString(secret); err != nil {
			return fail(err)
		}
	} else if file, err = writeDefaultLogin(origin.Host, secret); err != nil {
		return fail(err)
	}
	ws := *origin
	ws.Scheme, ws.Path = strings.Replace(origin.Scheme, "http", "ws", 1), "/ws"
	return LoginResult{File: file, Server: ws.String(), ExpiresAt: done.ExpiresAt}, nil
}

// LoginWith runs login.
func LoginWith(ctx context.Context, target, file string, in io.Reader, out io.Writer) error {
	r, err := Login(ctx, target, file, in, out)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "logged in until %s; the login is in %s\nuse it with:\n  export HARNESS_SERVER_CID=%s HARNESS_CREDENTIAL_FILE=%s\nend it with: harness-cli logout\n",
		r.ExpiresAt.Local().Format(time.RFC3339), r.File, r.Server, r.File)
	return nil
}

// loginTarget splits what the person gave into the server's origin and the
// invitation, if it is a link that has one.
func loginTarget(s string) (*url.URL, string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Host == "" {
		return nil, "", errors.New("want the server's address, https://HOST[:PORT], or an invitation link")
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, "", fmt.Errorf("%s: only https, or http to this machine", u.Scheme)
	}
	args, _ := url.ParseQuery(u.EscapedFragment())
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, args.Get("invite"), nil
}

var errLoginNotFound = errors.New("not found")

func loginHTTP(ctx context.Context, hc *http.Client, method, to string, body, answer any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, to, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusNotFound {
		return errLoginNotFound
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("the server answered %s", resp.Status)
	}
	if err := json.Unmarshal(b, answer); err != nil {
		return fmt.Errorf("%s is no harness login: %w", to, err)
	}
	return nil
}

// writeDefaultLogin puts secret in the login directory, replacing the host's
// last one.
func writeDefaultLogin(host, secret string) (string, error) {
	dir, err := harnessdirs.Config()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "login")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// CreateTemp makes it 0600.
	tmp, err := os.CreateTemp(dir, ".login-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // no longer there once renamed
	_, err = tmp.WriteString(secret)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, strings.NewReplacer(":", "_", "[", "", "]", "").Replace(host)+".cred")
	return path, os.Rename(tmp.Name(), path)
}
