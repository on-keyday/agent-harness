package connauth

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base32"
)

// loginFinishContext keeps this signature from being valid for any other use
// of the key, as credentialAuthContext does for the handshake's.
const loginFinishContext = "agent-harness login-finish v1\x00"

// SignLoginFinish proves, with the one-time code the browser showed, that the
// sender holds the key the OIDC login was started for (OIDC login design §6).
func SignLoginFinish(key ed25519.PrivateKey, code string) []byte {
	return ed25519.Sign(key, []byte(loginFinishContext+code))
}

func VerifyLoginFinish(pub ed25519.PublicKey, code string, sig []byte) bool {
	return len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, []byte(loginFinishContext+code), sig)
}

// LoginKeyCheck is the short form of a login key both the terminal and the
// browser show (oidcweb/login.js computes the same), so the person can see that
// they belong together. It is no protection of its own: the code is.
func LoginKeyCheck(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	s := base32.StdEncoding.EncodeToString(h[:5])
	return s[:4] + "-" + s[4:]
}
