package cliopts

import (
	"strings"
	"testing"

	"github.com/on-keyday/objtrsf/objproto"
)

// A server URL is registered for this process's endpoints and never looked
// up, in every form a browser's location.host takes too.
func TestResolveServerCIDTakesAURL(t *testing.T) {
	for url, scheme := range map[string]string{
		"wss://harness.invalid/ws":        "wss",
		"wss://harness.invalid/team/a/ws": "wss",
		"ws://localhost:8539/ws":          "ws",
		"ws://192.0.2.1:8539/ws":          "ws",
		"wss://[2001:db8::1]:443/ws":      "wss",
	} {
		cid, err := ResolveServerCID(url)
		if err != nil {
			t.Errorf("%s: %v", url, err)
			continue
		}
		key, named := objproto.NamedFromAddrPort(cid.Addr)
		if cid.Transport != scheme || !named {
			t.Errorf("%s: got %s, want a named %s address", url, cid, scheme)
			continue
		}
		if _, ok := ServerURLs.Lookup(key); !ok {
			t.Errorf("%s: not registered in ServerURLs", url)
		}
	}
	for url, want := range map[string]string{
		"https://harness.invalid/ws": "scheme",
		"wss://harness.invalid":      "path",
	} {
		if _, err := ResolveServerCID(url); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want one naming the %s", url, err, want)
		}
	}
	t.Setenv("HARNESS_SERVER_CID", "wss://harness.invalid/ws")
	if cid, err := ResolveServerCID(""); err != nil || !cid.IsNamed() {
		t.Errorf("from the env: %v, %v", cid, err)
	}
}
