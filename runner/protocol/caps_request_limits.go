package protocol

import (
	"time"
	"unicode/utf8"
)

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
	// CapsApproveScopeMax bounds an approval's CapsApproveScope stream (caps
	// approve --scope-for / --grant-condition): nearly four thousand task ids
	// across its overrides, plus the largest grant-conditions body (~4.2 KiB).
	CapsApproveScopeMax = 64 << 10
)

// How long a decided entry is kept (D6, D11 as amended 2026-12-10): it is
// removed on the first read after this long since it was decided, and a later
// refusal of the bit then asks again. A rejection is kept long enough that a
// task refused in a loop cannot re-ask soon; an approval only records that the
// bit was asked for, so it is kept longer for the record.
const (
	CapsRequestRejectedKeep = 30 * 24 * time.Hour
	CapsRequestApprovedKeep = 90 * 24 * time.Hour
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
