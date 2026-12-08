package protocol

import "unicode/utf8"

// An issue's limits (docs/superpowers/specs/2026-12-09-issue-tracker-design.md,
// D11). Texts are counted in Unicode code points, the key in bytes. The client
// checks them before sending and the server checks them again; past any, the
// request is refused, never cut. The lengths on the wire are u16 bytes, and
// four UTF-8 bytes a code point still fit (TestIssueBodyFitsU16).
const (
	IssueTitleMax     = 256
	IssueBodyMax      = 4000
	IssueTextMax      = 1000 // one proposal, and the decision text
	IssueProposalsMax = 8
	IssueKeyMax       = 256 // bytes
)

// CheckIssueBody reports whether an IssueBody is within the limits: Ok, BadBody
// naming the field that is not valid UTF-8, or TooLong naming the field and its
// count (code points; bytes for key; entries for proposals). Parts whose
// presence bit is 0 are not checked.
func CheckIssueBody(b *IssueBody) (st IssueStatus, field string, count int) {
	for _, f := range []struct {
		name string
		v    *[]uint8
		max  int
	}{
		{"title", b.Title(), IssueTitleMax},
		{"body", b.Body(), IssueBodyMax},
		{"key", b.Key(), IssueKeyMax},
		{"text", b.Text(), IssueTextMax},
	} {
		if f.v == nil {
			continue
		}
		if !utf8.Valid(*f.v) {
			return IssueStatus_BadBody, f.name, 0
		}
		n := utf8.RuneCount(*f.v)
		if f.name == "key" {
			n = len(*f.v)
		}
		if n > f.max {
			return IssueStatus_TooLong, f.name, n
		}
	}
	if len(b.Proposals) > IssueProposalsMax {
		return IssueStatus_TooLong, "proposals", len(b.Proposals)
	}
	for _, p := range b.Proposals {
		if !utf8.Valid(p.Text) {
			return IssueStatus_BadBody, "proposal", 0
		}
		if n := utf8.RuneCount(p.Text); n > IssueTextMax {
			return IssueStatus_TooLong, "proposal", n
		}
	}
	return IssueStatus_Ok, "", 0
}
