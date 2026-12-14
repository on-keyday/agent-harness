package cli_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcript"
)

// The default leaves thinking out; --roles names exactly what it lists, and
// an unknown name is refused rather than matching nothing.
func TestParseTranscriptRoles(t *testing.T) {
	def, err := cli.ParseTranscriptRoles("")
	if err != nil || !def.Assistant() || !def.User() || !def.ToolUse() || !def.ToolResult() || def.Thinking() {
		t.Fatalf("default %+v %v", def, err)
	}
	r, err := cli.ParseTranscriptRoles("thinking, assistant")
	if err != nil || !r.Thinking() || !r.Assistant() || r.User() || r.ToolUse() || r.ToolResult() {
		t.Fatalf("thinking,assistant: %+v %v", r, err)
	}
	if _, err := cli.ParseTranscriptRoles("assistant,speech"); err == nil || !strings.Contains(err.Error(), "speech") {
		t.Fatalf("unknown role: %v", err)
	}
}

// --last, or no session, is the entries form; a file beside it, or --roles
// on a file fetch, is refused rather than one of them ignored.
func TestTranscriptLastMode(t *testing.T) {
	for _, tc := range []struct {
		last          uint16
		session, file string
		roles         string
		n             uint16
		entries, fail bool
	}{
		{0, "", "", "", 1, true, false},
		{5, "", "", "", 5, true, false},
		{3, "s", "", "user", 3, true, false},
		{0, "s", "", "", 0, false, false},
		{0, "s", "f", "", 0, false, false},
		{2, "s", "f", "", 0, false, true},
		{0, "s", "", "user", 0, false, true},
	} {
		n, entries, err := cli.TranscriptLastMode(tc.last, tc.session, tc.file, tc.roles)
		if n != tc.n || entries != tc.entries || (err != nil) != tc.fail {
			t.Errorf("%+v: n=%d entries=%v err=%v", tc, n, entries, err)
		}
	}
}

// Entries print under a line naming role, tool and time, a cut entry says so
// with its full size, and nothing the agent wrote can put a control
// character on the operator's terminal (the TUI prints the same text).
func TestRenderTranscriptMessages(t *testing.T) {
	var b protocol.TranscriptMessagesBody
	b.SetAgent([]byte("claude"))
	b.SetSession([]byte("s1"))
	mk := func(role protocol.TranscriptRole, name, text string, size uint64) protocol.TranscriptMessage {
		var m protocol.TranscriptMessage
		m.Role = role
		m.SetName([]byte(name))
		m.SetText([]byte(text))
		m.Size = size
		m.TimeNs = 1
		return m
	}
	b.SetMessages([]protocol.TranscriptMessage{
		mk(protocol.TranscriptRole_ToolUse, "bash", `{"command":"ls"}`, 16),
		mk(protocol.TranscriptRole_Assistant, "", "ok\x1b[8mhidden\x1b]0;pwned\x07\nline2", 33),
		mk(protocol.TranscriptRole_ToolResult, "bash", "head", 4096),
	})
	b.SetTruncated(true)
	b.TotalSize = 5000
	var out bytes.Buffer
	cli.RenderTranscriptMessages(&out, b, "")
	s := out.String()
	for _, want := range []string{"session claude s1", "── tool_use bash · ", "── assistant · ", "line2", "── tool_result bash", "cut: 4B of 4.0KiB", "note: the runner's transcript helper caps"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	for _, c := range s {
		if c != '\n' && c != '\t' && (c < 0x20 || (c >= 0x7f && c <= 0x9f)) {
			t.Fatalf("a control character %U reached the output: %q", c, s)
		}
	}
}

// The role names --roles accepts and the output prints are the helper's, in
// the wire enum's order: three places spell them (here, the runner, the
// helper), and each is pinned to the helper's list.
func TestTranscriptRoleNamesAreTheHelpers(t *testing.T) {
	for i, name := range transcript.Roles {
		if got := cli.TranscriptRoleName(protocol.TranscriptRole(i)); got != name {
			t.Errorf("role %d is %q here, %q in the helper", i, got, name)
		}
		if _, err := cli.ParseTranscriptRoles(name); err != nil {
			t.Errorf("--roles %s: %v", name, err)
		}
	}
	if got := cli.TranscriptRoleName(protocol.TranscriptRole(len(transcript.Roles))); got == "" || slices.Contains(transcript.Roles, got) {
		t.Errorf("a role past the helper's list reads %q", got)
	}
}
