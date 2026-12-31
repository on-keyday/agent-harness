package authority

import (
	mbits "math/bits"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// everyClause is every clause RequestNeed, SchedulePower and ScheduleRunPower
// can produce.
func everyClause() []Clause {
	var out []Clause
	for k := protocol.TaskControlKind(0); k <= lastKind; k++ {
		for _, r := range Variants(k) {
			out = append(out, RequestNeed(r).Clauses...)
		}
	}
	for _, a := range []bool{false, true} {
		for _, b := range []bool{false, true} {
			for _, c := range []bool{false, true} {
				out = append(out, SchedulePower(a, b, c)...)
			}
		}
	}
	for s := 0; s < 256; s++ {
		out = append(out, ScheduleRunPower(protocol.ScheduleTaskState(s))...)
	}
	return out
}

// A new clause whose AnyOf holds several bits fails here until weakerFirst
// says which of them is the weakest.
func TestEveryClauseHasALeastBit(t *testing.T) {
	for _, c := range everyClause() {
		l := c.Least()
		if mbits.OnesCount64(uint64(l)) != 1 || c.AnyOf&l == 0 {
			t.Errorf("clause %d AnyOf=%#x: Least()=%#x, want one bit of AnyOf; add its family to weakerFirst", c.ID, uint64(c.AnyOf), uint64(l))
		}
	}
}

func TestLeastIsTheWeakestNotTheLowest(t *testing.T) {
	attach := func(m protocol.AttachMode) *protocol.TaskControlRequest {
		return req(protocol.TaskControlKind_AttachSession, func(r *protocol.TaskControlRequest) {
			r.SetAttach(protocol.AttachSessionRequest{Mode: m})
		})
	}
	clause := func(r *protocol.TaskControlRequest, id ClauseID) Clause {
		for _, c := range RequestNeed(r).Clauses {
			if c.ID == id {
				return c
			}
		}
		t.Fatalf("%s: no clause %d", r.Header.Kind, id)
		return Clause{}
	}
	for _, tc := range []struct {
		name string
		c    Clause
		want protocol.Capability
	}{
		// exec_control is 0x4, the lowest bit of the mask and the strongest.
		{"attach view", clause(attach(protocol.AttachMode_View), ClauseAttachMode), cView},
		{"attach cowrite", clause(attach(protocol.AttachMode_Cowrite), ClauseAttachMode), cCowrite},
		{"attach control", clause(attach(protocol.AttachMode_Control), ClauseAttachMode), cControl},
		{"exact resume", clause(open(protocol.TaskID{Id: [16]byte{1}}, true, true, false), ClauseSpawnOrResume), cExact},
		{"resume", clause(open(protocol.TaskID{Id: [16]byte{1}}, false, true, false), ClauseSpawnOrResume), cResume},
		{"list files", clause(reqOf(protocol.TaskControlKind_ListFiles), ClauseFileList), cRead},
		{"issue read", clause(reqOf(protocol.TaskControlKind_IssueShow), ClauseIssueRead), protocol.Capability_IssueView},
		{"issue landed", clause(reqOf(protocol.TaskControlKind_IssueLanded), ClauseIssueLanded), protocol.Capability_IssueEdit},
		{"bound schedule run", ScheduleRunPower(protocol.ScheduleTaskState_Bound)[0], cExact},
	} {
		if got := tc.c.Least(); got != tc.want {
			t.Errorf("%s: Least()=%#x, want %#x", tc.name, uint64(got), uint64(tc.want))
		}
	}
}

// A mask that mixes two families is not ranked: nothing here compares bits of
// different families.
func TestLeastRefusesAMixedMask(t *testing.T) {
	if got := leastOf(cView | cRead); got != 0 {
		t.Fatalf("leastOf(exec_view|file_read)=%#x, want 0", uint64(got))
	}
	if got := leastOf(0); got != 0 {
		t.Fatalf("leastOf(0)=%#x, want 0", uint64(got))
	}
}

// A site that knows only Report records LeastOfReport(Report); a clause
// whose Report is a bit other than its weakest would make that site ask for
// more than the clause needs.
func TestLeastOfReportIsLeast(t *testing.T) {
	for _, c := range everyClause() {
		if c.Report == 0 {
			continue
		}
		if got, want := LeastOfReport(c.Report), c.Least(); got != want {
			t.Errorf("clause %d Report=%#x AnyOf=%#x: LeastOfReport=%#x, Least=%#x", c.ID, uint64(c.Report), uint64(c.AnyOf), uint64(got), uint64(want))
		}
	}
}
