package protocol

import "unicode/utf8"

// A notify's limits, in Unicode code points (spec
// 2026-12-01-notify-long-text-design.md, L1/L3/L4): the text matches Slack's
// recommended length and Discord's embed description, the title Discord's
// embed title. The client checks them before sending and the server checks
// them again; past either, the notify is refused, never cut (L2).
const (
	NotifyTextMax  = 4000
	NotifyTitleMax = 256
)

// NotifyBodyMax is the largest encoded NotifyBody within the limits: each
// length field and four UTF-8 bytes a code point. The server stops reading a
// body stream past it.
const NotifyBodyMax = 2 + 4*NotifyTitleMax + 2 + 4*NotifyTextMax

// CheckNotifyBody reports whether a title and text are within the limits:
// Accepted, BadBody naming the field that is not valid UTF-8, or TooLong
// naming the field and its count in code points.
func CheckNotifyBody(title, text []byte) (st NotifyStatus, field string, count int) {
	for _, f := range []struct {
		name string
		b    []byte
		max  int
	}{{"title", title, NotifyTitleMax}, {"text", text, NotifyTextMax}} {
		if !utf8.Valid(f.b) {
			return NotifyStatus_BadBody, f.name, 0
		}
		if n := utf8.RuneCount(f.b); n > f.max {
			return NotifyStatus_TooLong, f.name, n
		}
	}
	return NotifyStatus_Accepted, "", 0
}
