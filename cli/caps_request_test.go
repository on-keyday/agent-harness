package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func capsRow(task byte, bit protocol.Capability, st protocol.CapsRequestState, decided time.Time) protocol.CapsRequestRow {
	r := protocol.CapsRequestRow{Bit: bit, EntryState: st}
	r.TaskId.Id[0] = task
	if !decided.IsZero() {
		r.DecidedAt = uint64(decided.UnixNano())
	}
	return r
}

// The default list is the pending entries; the counts of every state are
// printed whether or not the decided ones are listed, zero included.
func TestCapsRequestListShowsPendingUnlessAll(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	rows := []protocol.CapsRequestRow{
		capsRow(1, protocol.Capability_Notify, protocol.CapsRequestState_Pending, time.Time{}),
		capsRow(1, protocol.Capability_HostLog, protocol.CapsRequestState_Rejected, now.Add(-24*time.Hour)),
		capsRow(2, protocol.Capability_Cancel, protocol.CapsRequestState_Approved, now.Add(-time.Hour)),
	}
	def := CapsRequestListText(rows, 0, now, false)
	if !strings.Contains(def, "1 pending, 1 approved, 1 rejected (--all lists them), 0 dropped") {
		t.Fatalf("counts line:\n%s", def)
	}
	if strings.Contains(def, "host_log") || strings.Contains(def, "cancel") || !strings.Contains(def, "notify") {
		t.Fatalf("the default list shows a decided entry or misses the pending one:\n%s", def)
	}
	all := CapsRequestListText(rows, 0, now, true)
	if !strings.Contains(all, "(listed)") || !strings.Contains(all, "host_log") || !strings.Contains(all, "expires=in 29d") ||
		!strings.Contains(all, "expires=in 90d") {
		t.Fatalf("--all:\n%s", all)
	}

	var b bytes.Buffer
	if err := CapsRequestListJSON(&b, rows, 0, false, now); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Pending, Approved, Rejected int
		All                         bool
		Rows                        []struct {
			Bit       string `json:"bit"`
			ExpiresAt string `json:"expires_at"`
		}
	}
	if err := json.Unmarshal(b.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Pending != 1 || doc.Approved != 1 || doc.Rejected != 1 || doc.All || len(doc.Rows) != 1 || doc.Rows[0].ExpiresAt != "" {
		t.Fatalf("json: %s", b.String())
	}
}

func TestCapsRequestExpiryIsEmptyWhilePending(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	if e := CapsRequestExpiry(capsRow(1, protocol.Capability_Notify, protocol.CapsRequestState_Pending, time.Time{}), now); e != "" {
		t.Fatalf("pending expiry %q", e)
	}
	r := capsRow(1, protocol.Capability_Notify, protocol.CapsRequestState_Rejected, now.Add(-protocol.CapsRequestRejectedKeep+5*time.Hour))
	if e := CapsRequestExpiry(r, now); !strings.HasSuffix(e, "expires=in 5h") {
		t.Fatalf("expiry %q", e)
	}
}

func TestShortDaysRoundsUp(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30*24*time.Hour - time.Second: "30d",
		30 * 24 * time.Hour:           "30d",
		5 * time.Hour:                 "5h",
		5*time.Hour - time.Minute:     "5h",
		0:                             "0h",
	} {
		if got := shortDays(d); got != want {
			t.Errorf("shortDays(%v) = %q, want %q", d, got, want)
		}
	}
}
