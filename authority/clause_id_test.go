package authority

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Every clause a request can need carries an ID: the server's gate names the
// clauses a handler checks itself (a route's deferred clauses) by ID, so a
// clause without one could not be deferred and would be checked in the wrong
// place.
func TestEveryClauseCarriesAnID(t *testing.T) {
	for k := protocol.TaskControlKind(0); k <= lastKind; k++ {
		for vi, r := range Variants(k) {
			for ci, c := range RequestNeed(r).Clauses {
				if c.ID == ClauseUnset {
					t.Errorf("%v variant %d clause %d (%v) has no ID", k, vi, ci, c.AnyOf)
				}
			}
		}
	}
	for _, a := range []bool{false, true} {
		for _, b := range []bool{false, true} {
			for _, c := range []bool{false, true} {
				for ci, cl := range SchedulePower(a, b, c) {
					if cl.ID == ClauseUnset {
						t.Errorf("SchedulePower(%v, %v, %v) clause %d has no ID", a, b, c, ci)
					}
				}
			}
		}
	}
	for v := 0; v < 256; v++ {
		for ci, cl := range ScheduleRunPower(protocol.ScheduleTaskState(v)) {
			if cl.ID == ClauseUnset {
				t.Errorf("ScheduleRunPower(%d) clause %d has no ID", v, ci)
			}
		}
	}
}

// An attached open that records needs spawn, the control seat and record on,
// in the order the server checks them, each under its own ID: the server
// defers the last two by ID, so a swapped ID would move a check.
func TestOpenClauseIDsInCheckOrder(t *testing.T) {
	oi := Variants(protocol.TaskControlKind_OpenInteractive)
	for _, r := range oi {
		o := r.OpenInteractive()
		if o.ResumeTaskId.Id != ([16]byte{}) || o.Detached() || !AsksRecord(&o.Run) {
			continue
		}
		got := RequestNeed(r).Clauses
		ids := []ClauseID{ClauseSpawnOrResume, ClauseControlSeat, ClauseRecordOn}
		if len(got) != len(ids) {
			t.Fatalf("attached recording open: %d clauses, want %d", len(got), len(ids))
		}
		for i, id := range ids {
			if got[i].ID != id {
				t.Errorf("attached recording open clause %d: ID %v, want %v", i, got[i].ID, id)
			}
		}
		if got[2].Report != 0 || got[2].AnyOf != RecordOnCap {
			t.Errorf("record clause = (%v, %v), want (%v, 0)", got[2].AnyOf, got[2].Report, RecordOnCap)
		}
	}
}
