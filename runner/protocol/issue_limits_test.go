package protocol

import (
	"strings"
	"testing"
)

// issueBodyOf builds an IssueBody with a presence bit per named part, as the
// client does: an empty string leaves its part absent.
func issueBodyOf(title, body, key, text string, proposals ...string) *IssueBody {
	var b IssueBody
	if title != "" {
		b.SetTitlePresent(true)
		b.SetTitle([]byte(title))
	}
	if body != "" {
		b.SetBodyPresent(true)
		b.SetBody([]byte(body))
	}
	if key != "" {
		b.SetKeyPresent(true)
		b.SetKey([]byte(key))
	}
	if text != "" {
		b.SetTextPresent(true)
		b.SetText([]byte(text))
	}
	ps := make([]IssueText, len(proposals))
	for i, p := range proposals {
		ps[i].SetText([]byte(p))
	}
	b.SetProposals(ps)
	return &b
}

func TestCheckIssueBodyLimits(t *testing.T) {
	nine := make([]string, 9)
	eight := make([]string, 8)
	for i := range nine {
		nine[i] = "p"
	}
	for i := range eight {
		eight[i] = "p"
	}
	cases := []struct {
		name  string
		b     *IssueBody
		st    IssueStatus
		field string
		count int
	}{
		{"4000 four-byte body", issueBodyOf("t", strings.Repeat("😀", 4000), "", ""), IssueStatus_Ok, "", 0},
		{"4001 character body", issueBodyOf("t", strings.Repeat("a", 4001), "", ""), IssueStatus_TooLong, "body", 4001},
		{"256 character title", issueBodyOf(strings.Repeat("あ", 256), "", "", ""), IssueStatus_Ok, "", 0},
		{"257 character title", issueBodyOf(strings.Repeat("a", 257), "", "", ""), IssueStatus_TooLong, "title", 257},
		{"1000 character text", issueBodyOf("", "", "", strings.Repeat("😀", 1000)), IssueStatus_Ok, "", 0},
		{"1001 character text", issueBodyOf("", "", "", strings.Repeat("a", 1001)), IssueStatus_TooLong, "text", 1001},
		{"256 byte key", issueBodyOf("t", "", strings.Repeat("k", 256), ""), IssueStatus_Ok, "", 0},
		{"257 byte key", issueBodyOf("t", "", strings.Repeat("k", 257), ""), IssueStatus_TooLong, "key", 257},
		{"a key counts bytes, not characters", issueBodyOf("t", "", strings.Repeat("あ", 86), ""), IssueStatus_TooLong, "key", 258},
		{"8 proposals", issueBodyOf("t", "", "", "", eight...), IssueStatus_Ok, "", 0},
		{"9 proposals", issueBodyOf("t", "", "", "", nine...), IssueStatus_TooLong, "proposals", 9},
		{"1001 character proposal", issueBodyOf("t", "", "", "", strings.Repeat("a", 1001)), IssueStatus_TooLong, "proposal", 1001},
		{"invalid UTF-8 body", issueBodyOf("t", "\xff", "", ""), IssueStatus_BadBody, "body", 0},
		{"invalid UTF-8 title", issueBodyOf("\xff", "", "", ""), IssueStatus_BadBody, "title", 0},
		{"invalid UTF-8 proposal", issueBodyOf("t", "", "", "", "\xff"), IssueStatus_BadBody, "proposal", 0},
	}
	for _, c := range cases {
		st, field, count := CheckIssueBody(c.b)
		if st != c.st || field != c.field || count != c.count {
			t.Errorf("%s: CheckIssueBody = %v %q %d, want %v %q %d", c.name, st, field, count, c.st, c.field, c.count)
		}
	}
}

// The limits are in code points but the lengths on the wire are u16 bytes, so
// four UTF-8 bytes a code point must still fit.
func TestIssueBodyFitsU16(t *testing.T) {
	for name, max := range map[string]int{"body": IssueBodyMax, "text": IssueTextMax, "title": IssueTitleMax} {
		if 4*max > 0xffff {
			t.Errorf("%s: %d code points need %d bytes, over u16", name, max, 4*max)
		}
	}
	proposals := make([]string, IssueProposalsMax)
	for i := range proposals {
		proposals[i] = strings.Repeat("😀", IssueTextMax)
	}
	b := issueBodyOf(strings.Repeat("😀", IssueTitleMax), strings.Repeat("😀", IssueBodyMax),
		strings.Repeat("k", IssueKeyMax), strings.Repeat("😀", IssueTextMax), proposals...)
	if st, f, n := CheckIssueBody(b); st != IssueStatus_Ok {
		t.Fatalf("the largest body is refused: %v %q %d", st, f, n)
	}
	enc, err := b.EncodeCopy(nil)
	if err != nil {
		t.Fatal(err)
	}
	var got IssueBody
	if err := got.DecodeExact(enc); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := CheckIssueBody(&got); st != IssueStatus_Ok {
		t.Errorf("the decoded largest body no longer passes: %v", st)
	}
}
