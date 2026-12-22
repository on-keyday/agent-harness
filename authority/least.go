package authority

import (
	mbits "math/bits"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Least is the one bit to ask for when c fails: the weakest bit of AnyOf. It
// is what a caps request records for a refusal (issue 420c7cb1), and it is
// not Report. Report is what PermissionDenied has always named, and it can be
// a mask of alternatives (an attach in view mode reports
// exec_view|exec_cowrite|exec_control): granting the whole mask hands over
// more than the request needs.
//
// "Weakest" is not the lowest numeric bit. Bits were appended over time, so
// the attach family's strongest bit, exec_control, is its lowest (0x4).
// Within a family the order is written down in weakerFirst; a mask that no
// family covers answers 0, which TestEveryClauseHasALeastBit refuses.
func (c Clause) Least() protocol.Capability {
	return leastOf(c.AnyOf)
}

// LeastOfReport is Least for a refusal site that holds only what it reports
// (Report, or a later requirement's single bit), not the clause. It equals
// Least for every clause that reports a bit -- TestLeastOfReportIsLeast
// holds every clause to that -- because each Report is either the whole
// AnyOf or its weakest bit.
func LeastOfReport(report protocol.Capability) protocol.Capability {
	return leastOf(report)
}

func leastOf(anyOf protocol.Capability) protocol.Capability {
	if mbits.OnesCount64(uint64(anyOf)) == 1 {
		return anyOf
	}
	for _, family := range weakerFirst {
		var all protocol.Capability
		for _, b := range family {
			all |= b
		}
		if anyOf == 0 || anyOf&^all != 0 {
			continue
		}
		for _, b := range family {
			if anyOf&b != 0 {
				return b
			}
		}
	}
	return 0
}

// Bits is each defined capability bit of m, lowest first: a request for bits
// is recorded one entry per bit, and a bit past Capability_All is none.
func Bits(m protocol.Capability) []protocol.Capability {
	var out []protocol.Capability
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		if m&bit != 0 {
			out = append(out, bit)
		}
	}
	return out
}

// BitByName is the one defined bit CapsLabel spells name.
func BitByName(name string) (protocol.Capability, bool) {
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		if bit.String() == name {
			return bit, true
		}
	}
	return 0, false
}

// weakerFirst are the families of bits that appear together in one clause's
// AnyOf, each ordered from the weakest. Only bits inside one family are
// compared; nothing here ranks two bits of different families.
var weakerFirst = [][]protocol.Capability{
	// The attach modes are ranked by implication (control ⊇ cowrite ⊇ view):
	// AttachModeScopeCap names the same bit for each mode.
	{protocol.Capability_ExecView, protocol.Capability_ExecCowrite, protocol.Capability_ExecControl},
	// resume_exact resumes with the prompt the task already has; resume may
	// choose a new one.
	{protocol.Capability_ResumeExact, protocol.Capability_Resume},
	// ListFiles: reading is the weaker half of either file bit.
	{protocol.Capability_FileRead, protocol.Capability_FileWrite},
	// The tracker is read through any issue bit: issue_view only reads,
	// issue_edit also files and changes, issue_decide starts tasks.
	{protocol.Capability_IssueView, protocol.Capability_IssueEdit, protocol.Capability_IssueDecide},
	// The next two pairs are not ranked by implication: neither bit implies
	// the other. The first is the one the refusal has always named (Report),
	// the bit that grants less outside this request: exec_run reads actions
	// and runs them, action_admin also defines and deletes them for every
	// holder; record_persist keeps a record longer, record_delete removes it.
	// exec_host beside exec_run reads actions too (ActionList) and stops execs
	// (ExecRunKill); it runs on the host, exec_run at most where the task's
	// agent runs.
	{protocol.Capability_ExecRun, protocol.Capability_ExecHost, protocol.Capability_ActionAdmin},
	{protocol.Capability_RecordPersist, protocol.Capability_RecordDelete},
}
