package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Every listing says who and from which program: one word on a text row, two
// keys in JSON, where the kind keeps meaning who.
func TestListingsSayWhoAndFromWhere(t *testing.T) {
	cred := protocol.Caller{Kind: protocol.CallerKind_Credential, Surface: protocol.ClientSurface_Webui}
	op := protocol.OperatorOn(protocol.ClientSurface_Tui)

	keys := func(t *testing.T, line string, want map[string]string) {
		t.Helper()
		var got map[string]any
		if err := json.Unmarshal([]byte(line), &got); err != nil {
			t.Fatalf("%v\n%s", err, line)
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s = %v, want %q in %s", k, got[k], v, line)
			}
		}
	}

	ti := protocol.TaskInfo{Origin: op, ResumedBy: cred}
	b, err := json.Marshal(newTaskJSON(&ti, nil))
	if err != nil {
		t.Fatal(err)
	}
	keys(t, string(b), map[string]string{"from": "operator", "from_surface": "tui", "resumed_by": "credential", "resumed_by_surface": "webui"})
	none, _ := json.Marshal(newTaskJSON(&protocol.TaskInfo{}, nil))
	keys(t, string(none), map[string]string{"from": "-", "from_surface": ""})
	if strings.Contains(string(none), "resumed_by") {
		t.Errorf("a task never resumed says resumed_by: %s", none)
	}

	ci := protocol.ConnInfo{Role: protocol.ConnRole_Credential, Surface: protocol.ClientSurface_Webui}
	ci.SetCid([]byte("ws:192.0.2.1:1-1"))
	keys(t, connInfoJSONLine(&ci), map[string]string{"role": "credential", "surface": "webui"})
	if l := connInfoTextLine(&ci); !strings.Contains(l, "credential/webui") {
		t.Errorf("conns row %q lacks credential/webui", l)
	}
	if c := topologyClients([]protocol.ConnInfo{ci}); len(c) != 1 || c[0].Conns[0].Label != "credential/webui" || c[0].Conns[0].Surface != "webui" {
		t.Errorf("topology clients = %+v", c)
	}

	w := protocol.AwaitIdleWatcherInfo{Origin: cred}
	keys(t, AwaitIdleWatcherJSONLine(&w), map[string]string{"origin_kind": "credential", "origin_surface": "webui"})
	e := protocol.ExecRunInfo{Origin: cred}
	keys(t, ExecRunInfoJSONLine(&e), map[string]string{"origin_kind": "credential", "origin_surface": "webui"})
	if o := ExecRunOrigin(&e); !strings.HasPrefix(o, "credential/webui") {
		t.Errorf("exec origin %q", o)
	}
	f := protocol.PortForwardInfo{Origin: op}
	if o := PortForwardOrigin(&f); !strings.HasPrefix(o, "tui") {
		t.Errorf("forward origin %q", o)
	}

	who := protocol.WhoAmIResponse{Caller: op}
	var text, j bytes.Buffer
	if err := WriteWhoAmI(&text, who, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text.String(), "surface=tui") {
		t.Errorf("whoami text lacks the surface: %s", text.String())
	}
	if err := WriteWhoAmI(&j, who, true); err != nil {
		t.Fatal(err)
	}
	keys(t, j.String(), map[string]string{"principal_kind": "", "surface": "tui"})
}
