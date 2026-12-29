package protocol

import (
	"bytes"
	"testing"
)

// The longest provider the server stores is configured by one datagram; 1170
// bytes is what a fresh udp path holds.
func TestOIDCProviderSetFitsOneDatagram(t *testing.T) {
	long := func(n int) []byte { return bytes.Repeat([]byte("x"), n) }
	r := OIDCProviderSetRequest{}
	r.SetName(long(32))
	r.SetIssuer(long(255))
	r.SetClientId(long(255))
	r.SetScopes(long(128))
	r.SetClientSecretPresent(true)
	r.SetClientSecret(long(255))
	q := TaskControlRequest{Header: TaskControlRequestHeader{Kind: TaskControlKind_OidcProviderSet}}
	q.SetOidcProviderSet(r)
	if err := CheckControlMessage("udp", 1170, len(q.MustAppend(nil))+1); err != nil { // + the AppKind byte
		t.Error(err)
	}
}
