package tui

import (
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The authority picker's approve mode: `caps approve <task> --caps BITS
// --scope-for …` from the caps-request modal (J: s for the row's bit, S for
// the task's pending bits). Only the override rows of the re-grant are shown,
// their capability rows limited to the bits being approved, because the
// approval writes nothing else: each override is ADDED to the task's scope,
// and a bit no override names takes the task's own scope. It opens with one
// override holding every approvable bit at base none -- the narrowest start;
// x drops it, and enter then approves on the task's scope as `a` / `A` do.

// pickerApproval is the approval PickerModeApprove makes.
type pickerApproval struct {
	bits protocol.Capability // approved by enter (--caps)
	// claimed are the bits the task's own overrides already narrow: an
	// approval's override may not meet them (caps set rewrites those).
	claimed protocol.Capability
	// scope is the task's scope as ls prints it, "" when the task is not in
	// the listing the picker was given.
	scope string
}

// OpenApprove opens the picker as the scope of an approval of bits on the
// task taskHex. target is that task's row, nil when the listing lacks it.
func (m *AuthorityPickerModel) OpenApprove(taskHex string, target *protocol.TaskInfo, bits protocol.Capability, tasks []protocol.TaskInfo) {
	m.reset(PickerModeApprove, 0, protocol.TaskScope{})
	m.targetHex = taskHex
	m.approve.bits = bits
	if target != nil {
		m.approve.scope = cli.ScopeLabel(target.Scope)
		if ov := cli.OverridesLabel(target.Overrides); ov != "" {
			m.approve.scope += " +" + ov
		}
		for _, o := range target.Overrides {
			m.approve.claimed |= o.Caps
		}
	}
	m.ovs = []pickerOverride{{dirty: true, caps: bits &^ m.approve.claimed, base: protocol.ScopeBase_None, selected: map[string]bool{}}}
	m.buildRows(tasks)
	m.Move(1) // off the heading, onto the override's first row
}

// ApproveBits are the bits enter approves (PickerModeApprove).
func (m *AuthorityPickerModel) ApproveBits() protocol.Capability { return m.approve.bits }

func (m *AuthorityPickerModel) appendApproveHead() {
	scope := m.approve.scope
	if scope == "" {
		scope = "(not in the task listing)"
	}
	m.rows = append(m.rows,
		pickerRow{kind: rowSection, ov: -1, label: "the task's scope: " + scope},
		pickerRow{kind: rowSection, ov: -1, label: "each override below is added beside it; a bit no override names takes it"})
	if m.approve.claimed&m.approve.bits != 0 {
		m.rows = append(m.rows, pickerRow{kind: rowSection, ov: -1,
			label: "already narrowed by the task's own override (caps set rewrites it): " + cli.CapsLabel(m.approve.claimed&m.approve.bits)})
	}
}

func (m *AuthorityPickerModel) approveFooter() string {
	sf := cli.OverridesLabel(m.Overrides())
	if sf == "" {
		sf = "(none: the task's scope)"
	}
	return "space toggle · o/x add/drop override · enter approve · esc back · scope-for " + sf
}
