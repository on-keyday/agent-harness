package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// An ok open's error_msg is a warning, handed out once; a refusal's is not one.
func TestTakeOpenWarning(t *testing.T) {
	c := &Client{}
	r := protocol.OpenInteractiveResponse{Status: protocol.OpenInteractiveStatus_Ok}
	r.TaskId.Id[0] = 0xab
	id := "ab" + strings.Repeat("0", 30)
	r.SetErrorMsg([]byte("w"))
	c.KeepOpenWarning(&r)
	if got := c.TakeOpenWarning(id); got != "w" {
		t.Fatalf("got %q", got)
	}
	if got := c.TakeOpenWarning(id); got != "" {
		t.Fatalf("handed out twice: %q", got)
	}
	c.KeepOpenWarning(&r)
	quiet := protocol.OpenInteractiveResponse{Status: protocol.OpenInteractiveStatus_Ok, TaskId: r.TaskId}
	c.KeepOpenWarning(&quiet)
	if got := c.TakeOpenWarning(id); got != "" {
		t.Fatalf("an earlier open's warning outlived a later open: %q", got)
	}
	r.Status = protocol.OpenInteractiveStatus_ScopeNotPermitted
	c.KeepOpenWarning(&r)
	if got := c.TakeOpenWarning(id); got != "" {
		t.Fatalf("a refusal kept as a warning: %q", got)
	}
	if got := (*Client)(nil).TakeOpenWarning(id); got != "" {
		t.Fatal(got)
	}
}

// caps what-if warns, in text and JSON, of a condition and a range the asking
// task could not put back; the operator's preview of the same change does not.
func TestWhatIfWarnsOfAnUnrestorableCondition(t *testing.T) {
	cond, err := authority.NewCondition(protocol.ConditionKind_PortRange, nil, []authority.PortSpan{{Lo: 22, Hi: 22}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var p, c protocol.TaskInfo
	p.Id.Id[0], c.Id.Id[0] = 1, 2
	c.CreatorTaskId = p.Id
	p.Capabilities, c.Capabilities = protocol.Capability_Resume, protocol.Capability_ForwardLocal
	sc := authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: protocol.Capability_ForwardLocal, Base: protocol.ScopeBase_None, Cond: cond}}}
	pid, cid := "01"+strings.Repeat("0", 30), "02"+strings.Repeat("0", 30)
	for _, actor := range []string{pid, ""} {
		r, err := BuildWhatIf([]protocol.TaskInfo{p, c}, authority.Regrant{Actor: actor, Target: cid, Scope: &sc})
		if err != nil {
			t.Fatal(err)
		}
		var text, js bytes.Buffer
		if err := WriteWhatIf(&text, r, false); err != nil {
			t.Fatal(err)
		}
		if err := WriteWhatIf(&js, r, true); err != nil {
			t.Fatal(err)
		}
		want, wantJSON := "cannot undo this condition and range change", `"unrestorable_conditions":["forward_local (none) → ports:22"],"unrestorable_ranges":["forward_local range subtree → none"]`
		if actor == "" {
			wantJSON = `"unrestorable_conditions":[],"unrestorable_ranges":[]`
		}
		if strings.Contains(text.String(), want) != (actor != "") || !strings.Contains(js.String(), wantJSON) {
			t.Errorf("actor %q:\n%s%s", actor, text.String(), js.String())
		}
	}
}
