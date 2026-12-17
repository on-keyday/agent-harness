package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func linkedRunner(link protocol.RunnerLink, record uint32) protocol.RunnerInfo {
	r := makeRunnerInfo("cloud", protocol.RunnerStatus_Idle, 2, []string{"/r"}, 0)
	r.Link, r.LinkRecord = link, record
	return r
}

func TestListRunnerRowShowsLink(t *testing.T) {
	for _, render := range []func(*protocol.ListResultBody, interface{ Write([]byte) (int, error) }){
		func(lr *protocol.ListResultBody, w interface{ Write([]byte) (int, error) }) {
			renderList(lr, listWanted{}, w)
		},
		func(lr *protocol.ListResultBody, w interface{ Write([]byte) (int, error) }) {
			renderListTree(lr, listWanted{}, w)
		},
	} {
		lr := &protocol.ListResultBody{Runners: []protocol.RunnerInfo{
			linkedRunner(protocol.RunnerLink_DialRecord, 0x3fa9c012),
			linkedRunner(protocol.RunnerLink_DialedIn, 0),
		}}
		var out strings.Builder
		render(lr, &out)
		s := out.String()
		if !strings.Contains(s, "link=dial:3fa9c012") || !strings.Contains(s, "link=in") {
			t.Errorf("runner rows lack link=:\n%s", s)
		}
	}
}

func TestListRunnerJSONHasLinkFields(t *testing.T) {
	via := linkedRunner(protocol.RunnerLink_Via, 0)
	via.LinkVia.Id[0] = 0xab
	lr := &protocol.ListResultBody{Runners: []protocol.RunnerInfo{linkedRunner(protocol.RunnerLink_DialRecord, 0x3fa9c012), via}}
	var out strings.Builder
	renderListJSON(lr, listWanted{}, &out)
	var doc struct {
		Runners []map[string]any `json:"runners"`
	}
	if err := json.Unmarshal([]byte(out.String()), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if r := doc.Runners[0]; r["link"] != "dial_record" || r["link_record"] != "3fa9c012" || r["link_via"] != "" {
		t.Errorf("record runner: %v", r)
	}
	if r := doc.Runners[1]; r["link"] != "via" || r["link_record"] != "" || !strings.HasPrefix(r["link_via"].(string), "ab") || len(r["link_via"].(string)) != 32 {
		t.Errorf("via runner: %v", r)
	}
}

func TestListRunnerRowShowsLinkTarget(t *testing.T) {
	named := linkedRunner(protocol.RunnerLink_DialRecord, 0x3fa9c012)
	named.SetLinkTarget([]byte("wss://agent-1.example.com/ws"))
	plain := linkedRunner(protocol.RunnerLink_DialedIn, 0)
	for _, render := range []func(*protocol.ListResultBody, interface{ Write([]byte) (int, error) }){
		func(lr *protocol.ListResultBody, w interface{ Write([]byte) (int, error) }) {
			renderList(lr, listWanted{}, w)
		},
		func(lr *protocol.ListResultBody, w interface{ Write([]byte) (int, error) }) {
			renderListTree(lr, listWanted{}, w)
		},
	} {
		var out strings.Builder
		render(&protocol.ListResultBody{Runners: []protocol.RunnerInfo{named, plain}}, &out)
		lines := strings.Split(out.String(), "\n")
		var namedRow, plainRow string
		for _, l := range lines {
			if strings.Contains(l, "link=dial:") {
				namedRow = l
			}
			if strings.Contains(l, "link=in") {
				plainRow = l
			}
		}
		if !strings.Contains(namedRow, "target=wss://agent-1.example.com/ws") {
			t.Errorf("named row lacks target=: %q", namedRow)
		}
		if strings.Contains(plainRow, "target=") {
			t.Errorf("row without a link target prints target=: %q", plainRow)
		}
	}
	var out strings.Builder
	renderListJSON(&protocol.ListResultBody{Runners: []protocol.RunnerInfo{named, plain}}, listWanted{}, &out)
	var doc struct {
		Runners []map[string]any `json:"runners"`
	}
	if err := json.Unmarshal([]byte(out.String()), &doc); err != nil {
		t.Fatal(err)
	}
	if v, ok := doc.Runners[0]["link_target"]; !ok || v != "wss://agent-1.example.com/ws" {
		t.Errorf("named runner link_target = %v (present %v)", v, ok)
	}
	if v, ok := doc.Runners[1]["link_target"]; !ok || v != "" {
		t.Errorf("plain runner link_target = %v (present %v), want an empty string, not absent", v, ok)
	}
}

// A runner a dial record reached through another record's runner reads link=dial:<record>
// and names the relay; a one-shot via runner still reads link=via:<relay>, once.
func TestListRunnerShowsTheRelayOfARelayedRecordRunner(t *testing.T) {
	relayed := linkedRunner(protocol.RunnerLink_DialRecord, 0x3fa9c012)
	relayed.LinkVia.Id[0] = 0xab
	oneShot := linkedRunner(protocol.RunnerLink_Via, 0)
	oneShot.LinkVia.Id[0] = 0xcd
	direct := linkedRunner(protocol.RunnerLink_DialRecord, 0x00000007)
	lr := &protocol.ListResultBody{Runners: []protocol.RunnerInfo{relayed, oneShot, direct}}
	for name, render := range map[string]func(*strings.Builder){
		"list": func(o *strings.Builder) { renderList(lr, listWanted{}, o) },
		"tree": func(o *strings.Builder) { renderListTree(lr, listWanted{}, o) },
	} {
		var out strings.Builder
		render(&out)
		var relayedRow, oneShotRow, directRow string
		for _, l := range strings.Split(out.String(), "\n") {
			switch {
			case strings.Contains(l, "link=dial:3fa9c012"):
				relayedRow = l
			case strings.Contains(l, "link=via:"):
				oneShotRow = l
			case strings.Contains(l, "link=dial:00000007"):
				directRow = l
			}
		}
		if !strings.Contains(relayedRow, "relay=ab000000") {
			t.Errorf("%s: relayed record runner does not name its relay: %q", name, relayedRow)
		}
		if strings.Contains(oneShotRow, "relay=") || !strings.Contains(oneShotRow, "link=via:cd000000") {
			t.Errorf("%s: a one-shot via row changed: %q", name, oneShotRow)
		}
		if strings.Contains(directRow, "relay=") {
			t.Errorf("%s: a direct record runner shows a relay: %q", name, directRow)
		}
	}
	var js strings.Builder
	renderListJSON(lr, listWanted{}, &js)
	var doc struct {
		Runners []map[string]any `json:"runners"`
	}
	if err := json.Unmarshal([]byte(js.String()), &doc); err != nil {
		t.Fatal(err)
	}
	if v, _ := doc.Runners[0]["link_via"].(string); !strings.HasPrefix(v, "ab") || len(v) != 32 || doc.Runners[0]["link_record"] != "3fa9c012" {
		t.Errorf("relayed record runner json: %v", doc.Runners[0])
	}
	if doc.Runners[2]["link_via"] != "" {
		t.Errorf("direct record runner json: %v", doc.Runners[2])
	}
}
