//go:build js

package connauth

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"syscall/js"
)

// CredentialFragmentKey is the URL fragment key a WebUI link carries its
// credential in: #cred=<task-id>:<seed>, beside the operator's #psk=.
const CredentialFragmentKey = "cred"

// ActiveCredential in the browser is the page's #cred=, nil when the fragment
// has no such key. As on the native build a credential that is named and
// unusable is an error, never a fall through to #psk=: a link meant to carry
// less than the operator's authority must not end up with it.
func ActiveCredential() (*Credential, error) {
	loc := js.Global().Get("location")
	if loc.IsUndefined() || loc.IsNull() {
		return nil, nil
	}
	return credentialFromFragment(loc.Get("hash").String())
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
