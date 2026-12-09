package protocol

import "unicode/utf8"

// A caps request's limits (docs/superpowers/specs/2026-12-10-caps-request-design.md,
// D7 and D10), shared by the client, which checks before sending, and the
// server, which checks again. Past any, the request is refused, never cut.
const (
	// CapsRequestReasonMax is the reason's limit in code points; four UTF-8
	// bytes a code point still fit its u16 length.
	CapsRequestReasonMax = 500
	// CapsRequestPendingPerTask is how many pending entries one task may have.
	CapsRequestPendingPerTask = 8
	// CapsRequestMaxEntries is how many entries the server keeps in all.
	CapsRequestMaxEntries = 256
)

// CheckCapsRequestReason reports whether reason is within the limit: Ok, or
// BadReason with the reason's count in code points (0 when it is not UTF-8).
func CheckCapsRequestReason(reason []byte) (CapsRequestStatus, int) {
	if !utf8.Valid(reason) {
		return CapsRequestStatus_BadReason, 0
	}
	if n := utf8.RuneCount(reason); n > CapsRequestReasonMax {
		return CapsRequestStatus_BadReason, n
	}
	return CapsRequestStatus_Ok, 0
}
