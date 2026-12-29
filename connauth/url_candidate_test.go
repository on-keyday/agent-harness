package connauth

import (
	"testing"

	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

// The page dials its server by the URL it was opened at, so every form a
// browser's location.host takes has to resolve, without a name lookup.
func TestResolveURLCandidate(t *testing.T) {
	for url, scheme := range map[string]string{
		"wss://harness.example/ws":   "wss",
		"ws://localhost:8539/ws":     "ws",
		"ws://192.0.2.1:8539/ws":     "ws",
		"wss://[2001:db8::1]:443/ws": "wss",
	} {
		targets := transport.NewWebSocketTargets()
		cid, err := ResolveURLCandidate(url, targets)
		if err != nil {
			t.Errorf("%s: %v", url, err)
			continue
		}
		key, named := objproto.NamedFromAddrPort(cid.Addr)
		if cid.Transport != scheme || !named {
			t.Errorf("%s: got %s, want a named %s address", url, cid, scheme)
			continue
		}
		if _, ok := targets.Lookup(key); !ok {
			t.Errorf("%s: not registered in the table", url)
		}
	}
	if _, err := ResolveURLCandidate("https://harness.example/ws", transport.NewWebSocketTargets()); err == nil {
		t.Error("an https URL was accepted")
	}
}
