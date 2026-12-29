//go:build js

package connauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"syscall/js"
)

// CredentialFragmentKey is the URL fragment key a WebUI link carries its
// credential in: #cred=<task-id>:<seed>, beside the operator's #psk=.
const CredentialFragmentKey = "cred"

// StoredLoginKey is the localStorage key of the login this browser made through
// an identity provider: {"cred": "<task-id>:<seed>", "expires": <unix ms>}.
// webui/static/next/kernel/login_model.js writes it, once the server has
// accepted the key, and removes it on logout.
const StoredLoginKey = "harness.login"

// ActiveCredential in the browser is the page's #cred=, else, when the fragment
// carries no #psk= either, the login stored in this browser; nil when there is
// neither. What the link says wins, so an operator's link stays the operator's
// in a browser somebody logged in with. As on the native build a credential
// that is named and unusable is an error, never a fall through to #psk=: a link
// meant to carry less than the operator's authority must not end up with it.
func ActiveCredential() (*Credential, error) {
	loc := js.Global().Get("location")
	if loc.IsUndefined() || loc.IsNull() {
		return nil, nil
	}
	hash := loc.Get("hash").String()
	c, err := credentialFromFragment(hash)
	if c != nil || err != nil || namesOperator(hash) {
		return c, err
	}
	return storedLogin()
}

func namesOperator(hash string) bool {
	// By part: a psk= ParseQuery drops (a bad %-escape) is still one that was named.
	for _, p := range strings.Split(strings.TrimPrefix(hash, "#"), "&") {
		if v, ok := strings.CutPrefix(p, "psk="); ok && v != "" {
			return true
		}
	}
	return false
}

func storedLogin() (c *Credential, err error) {
	// Reading localStorage throws where site data is blocked: no login then.
	defer func() {
		if recover() != nil {
			c, err = nil, nil
		}
	}()
	v := js.Global().Get("localStorage").Call("getItem", StoredLoginKey)
	if v.Type() != js.TypeString {
		return nil, nil
	}
	var s struct {
		Cred string `json:"cred"`
	}
	if err := json.Unmarshal([]byte(v.String()), &s); err != nil {
		return nil, errors.New("the login stored in this browser cannot be read; log in again")
	}
	cred, err := ParseCredential(s.Cred)
	if err != nil {
		return nil, errors.New("the login stored in this browser cannot be read; log in again")
	}
	return &cred, nil
}

func credentialFromFragment(hash string) (*Credential, error) {
	// ParseQuery answers the pairs it could read beside its error, so a broken
	// pair elsewhere in the fragment does not hide a credential.
	vals, _ := url.ParseQuery(strings.TrimPrefix(hash, "#"))
	vs, ok := vals[CredentialFragmentKey]
	if !ok {
		// A cred= ParseQuery dropped (a bad %-escape) is still one that was named.
		for _, p := range strings.Split(strings.TrimPrefix(hash, "#"), "&") {
			if strings.HasPrefix(p, CredentialFragmentKey+"=") {
				return nil, errors.New("#cred=: not a valid URL value")
			}
		}
		return nil, nil
	}
	c, err := ParseCredential(vs[0])
	if err != nil {
		return nil, fmt.Errorf("#cred=: %w", err)
	}
	return &c, nil
}
