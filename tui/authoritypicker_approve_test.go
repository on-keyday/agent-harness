package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// caps approve --scope-for from J (issue 759a4d6c): s / S open the picker's
// approve mode on the row's bit / the task's pending bits.

func approveRows(task byte, bits ...protocol.Capability) []protocol.CapsRequestRow {
	var out []protocol.CapsRequestRow
	for _, b := range bits {
		r := protocol.CapsRequestRow{Bit: b, EntryState: protocol.CapsRequestState_Pending}
		r.TaskId.Id[0] = task
		out = append(out, r)
	}
	return out
}

func TestCapsRequestsSOpensTheApprovePicker(t *testing.T) {
	a := New(Config{})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.Update(CapsRequestListMsg{Rows: approveRows(0x44, protocol.Capability_ExecCowrite, protocol.Capability_Notify)})
	a.capsRequests.Open(a.width, a.overlayHeight())

	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if !a.authorityPicker.IsOpen() || a.authorityPicker.Mode() != PickerModeApprove {
		t.Fatal("s did not open the approve picker")
	}
	sel := a.capsRequests.Selected().Bit
	if got := a.authorityPicker.ApproveBits(); got != sel {
		t.Fatalf("s approves %#x, want the row's %#x", uint64(got), uint64(sel))
	}
	ovs := a.authorityPicker.Overrides()
	if len(ovs) != 1 || ovs[0].Caps != sel || ovs[0].Base != protocol.ScopeBase_None {
		t.Fatalf("opening override %+v, want the bit at base none", ovs)
	}
	for _, r := range a.authorityPicker.rows {
		if r.kind == rowOvCap && r.bit != sel {
			t.Fatalf("a cap row for %#x, which s does not approve", uint64(r.bit))
		}
	}
	if v := a.authorityPicker.View(); !strings.Contains(v, "enter approve") || !strings.Contains(v, "approve ") {
		t.Fatalf("view:\n%s", v)
	}
	// esc goes back to J, which stayed open.
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if a.authorityPicker.IsOpen() || !a.capsRequests.IsOpen() {
		t.Fatal("esc did not return to J")
	}

	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
	if got := a.authorityPicker.ApproveBits(); got != protocol.Capability_ExecCowrite|protocol.Capability_Notify {
		t.Fatalf("S approves %#x, want every pending bit of the task", uint64(got))
	}
	// x drops the override: enter is then a plain approval.
	rowOf(t, &a.authorityPicker, rowOvHead, 0, nil)
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if len(a.authorityPicker.Overrides()) != 0 {
		t.Fatal("x did not drop the override")
	}
	// Enter runs caps approve; with no client it says so, which proves the
	// verb (not a re-grant) ran.
	a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if a.authorityPicker.IsOpen() || !strings.Contains(a.cmdresult.View(), "caps approve: not connected") {
		t.Fatalf("enter did not run caps approve:\n%s", a.cmdresult.View())
	}
}

// A bit the task's own override already narrows cannot be put in an
// approval's override (the server refuses that); the picker says so.
func TestApprovePickerDisablesTheTasksOwnOverrideBits(t *testing.T) {
	var m AuthorityPickerModel
	m.SetSize(120, 40)
	target := protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{7}},
		Overrides: []protocol.ScopeOverride{{Caps: protocol.Capability_ExecCowrite, Base: protocol.ScopeBase_Global}}}
	m.OpenApprove(FormatTaskID(target.Id), &target, protocol.Capability_ExecCowrite|protocol.Capability_Notify, nil)
	if ovs := m.Overrides(); len(ovs) != 1 || ovs[0].Caps != protocol.Capability_Notify {
		t.Fatalf("opening override %+v, want notify only", ovs)
	}
	rowOf(t, &m, rowOvCap, 0, func(r pickerRow) bool { return r.bit == protocol.Capability_ExecCowrite })
	if !m.rowDisabled(m.rows[m.cursor]) {
		t.Fatal("the task's own override bit is selectable")
	}
	m.Toggle()
	if ovs := m.Overrides(); ovs[0].Caps != protocol.Capability_Notify {
		t.Fatalf("toggling a claimed bit changed the override: %+v", ovs)
	}
	if v := m.View(); !strings.Contains(v, "already narrowed by the task's own override") {
		t.Fatalf("view does not say why:\n%s", v)
	}
}
