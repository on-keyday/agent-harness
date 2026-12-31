package authority

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Every later requirement a request can carry names itself, so the gate can
// type the permit that discharges it (authz gate spec §5.4).
func TestEveryLaterCarriesAnID(t *testing.T) {
	for k := protocol.TaskControlKind(0); k <= lastKind; k++ {
		for vi, r := range Variants(k) {
			for li, l := range RequestNeed(r).Later {
				if l.ID == LaterUnset {
					t.Errorf("%s variant %d later %d (%q): no ID", k, vi, li, l.What)
				}
			}
		}
	}
}

// One ID, one meaning: the display text and the ID agree everywhere.
func TestLaterIDMatchesWhat(t *testing.T) {
	want := map[LaterID]string{
		LaterScheduleBinding:  "schedule binding",
		LaterScheduleState:    "schedule state",
		LaterBoardReach:       "board reach",
		LaterForwardDirection: "forward direction",
		LaterRecordRetention:  "record retention",
		LaterGrantReach:       "grant reach",
		LaterRouteReach:       "route reach",
	}
	seen := map[LaterID]bool{}
	for k := protocol.TaskControlKind(0); k <= lastKind; k++ {
		for vi, r := range Variants(k) {
			for li, l := range RequestNeed(r).Later {
				seen[l.ID] = true
				if w, ok := want[l.ID]; !ok || w != l.What {
					t.Errorf("%s variant %d later %d: ID %d with What %q, want %q", k, vi, li, l.ID, l.What, w)
				}
			}
		}
	}
	for id, what := range want {
		if !seen[id] {
			t.Errorf("LaterID %d (%q) is never returned", id, what)
		}
	}
}
