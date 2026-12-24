package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A parent P with one running and three finished children, one of which it
// was granted nothing special over; a peer X that P names for board_peer.
func influenceListing(t *testing.T) []protocol.TaskInfo {
	t.Helper()
	p := protocol.TaskInfo{Id: reachID(0x3f), Status: protocol.TaskStatus_Running,
		Capabilities: protocol.Capability_Cancel | protocol.Capability_BoardPeer | protocol.Capability_Notify,
		Overrides:    []protocol.ScopeOverride{{Caps: protocol.Capability_BoardPeer, Base: protocol.ScopeBase_None}}}
	p.Overrides[0].SetIds([]protocol.TaskID{reachID(0x99)})
	out := []protocol.TaskInfo{p, {Id: reachID(0x99), Status: protocol.TaskStatus_Detached}}
	for i, st := range []protocol.TaskStatus{protocol.TaskStatus_Running, protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed, protocol.TaskStatus_Succeeded} {
		out = append(out, protocol.TaskInfo{Id: reachID(byte(0xa0 + i)), CreatorTaskId: p.Id, Status: st, CreatedAt: uint64(i + 1)})
	}
	return out
}

func TestInfluenceGroupsFinishedOnly(t *testing.T) {
	in, err := BuildInfluence(influenceListing(t), reachHex(0x3f), 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if in.By.Count() != 0 || in.On.Count() != 5 || len(in.On.Groups) != 3 {
		t.Fatalf("by %+v\non %+v", in.By, in.On)
	}
	last := in.On.Groups[2]
	if len(last.Peers) != 3 || last.LinksText() != "cancel (parent)" {
		t.Errorf("finished group = %+v", last)
	}
	if last.Peers[0].ID != reachHex(0xa3) {
		t.Errorf("newest finished first: %s", last.Peers[0].ID)
	}
	if in.Untargeted != protocol.Capability_Notify {
		t.Errorf("untargeted = %v", in.Untargeted)
	}
}

func TestInfluenceText(t *testing.T) {
	text := func(id byte, focus protocol.Capability, complete bool) string {
		r, err := BuildReachReport(influenceListing(t), reachHex(id), focus, complete)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if err := WriteReachReport(&b, r, ReachAround); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	got := text(0x99, 0, true)
	for _, want := range []string{"acts on this task: 1\n", "board_peer (id)", "★ 99999999", "this task acts on: 0\n  (none)\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, PartialNote) || !strings.Contains(text(0x99, 0, false), PartialNote) {
		t.Error("the partial note belongs to a partial listing only")
	}
	if got := text(0x3f, protocol.Capability_BoardPeer, true); !strings.Contains(got, "(only board_peer)") || !strings.Contains(got, "this task acts on: 1\n") {
		t.Errorf("--cap board_peer:\n%s", got)
	}
}

func TestReachJSONActedOnBy(t *testing.T) {
	r, err := BuildReachReport(influenceListing(t), reachHex(0xa1), 0, true)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := WriteReachReport(&b, r, ReachJSON); err != nil {
		t.Fatal(err)
	}
	var got struct {
		By []influenceJSON `json:"acted_on_by"`
	}
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.By) != 1 || got.By[0].Task != reachHex(0x3f) || got.By[0].Links[0] != (influenceLinkJSON{Caps: "cancel", Via: "parent"}) {
		t.Errorf("acted_on_by = %+v", got.By)
	}
}
