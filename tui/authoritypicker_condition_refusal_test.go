package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A capability edit that would lose an override's condition is refused: the
// same row without it grants more. Every case is driven through the key
// handler, and each refusal stands beside the edits that stay allowed.

func pressSpace(a *App) { a.inAuthorityPicker(tea.KeyMsg{Type: tea.KeySpace}) }

// conditionedTarget holds one override, caps=subtree under the condition cond.
func conditionedTarget(t *testing.T, caps protocol.Capability, cond string) protocol.TaskInfo {
	t.Helper()
	g, err := verb.ParseGrantCondition(cond)
	if err != nil {
		t.Fatal(err)
	}
	ov := protocol.ScopeOverride{Caps: caps, Base: protocol.ScopeBase_Subtree}
	ov.SetConditioned(true)
	return protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{1}}, Capabilities: protocol.Capability_All,
		Scope:     protocol.TaskScope{Base: protocol.ScopeBase_Subtree},
		Overrides: []protocol.ScopeOverride{ov}, GrantConditions: []protocol.GrantCondition{g}}
}

func TestCapEditThatLosesAConditionIsRefused(t *testing.T) {
	key := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		cond      string
		held, add protocol.Capability
		sameKind  protocol.Capability // a bit the condition also applies to, 0 for none
	}{
		{"forward_local=to:db.internal:5432", protocol.Capability_ForwardLocal, protocol.Capability_ForwardLink, protocol.Capability_RunnerAdmin},
		{"exec_run=actions:" + actA, protocol.Capability_ExecRun, protocol.Capability_FileRead, protocol.Capability_ExecHost},
		{"runner_view=runners:" + key, protocol.Capability_RunnerView, protocol.Capability_RunnerMaint, 0},
		{"runner_maint=runners:" + key + ":update", protocol.Capability_RunnerMaint, protocol.Capability_RunnerAdmin, 0},
		{"resume=agents:bash", protocol.Capability_Resume, protocol.Capability_Cancel, protocol.Capability_ResumeExact},
		{"transcript_read=agents:codex", protocol.Capability_TranscriptRead, protocol.Capability_FileRead, 0},
	} {
		t.Run(tc.cond, func(t *testing.T) {
			target := conditionedTarget(t, tc.held, tc.cond)
			a := &App{cmdresult: NewCmdResult()}
			m := &a.authorityPicker
			m.SetSize(80, 24)
			on := func(bit protocol.Capability) {
				rowOf(t, m, rowOvCap, 0, func(r pickerRow) bool { return r.bit == bit })
				pressSpace(a)
			}
			m.OpenRegrant(target, nil)
			on(tc.add)
			if !reflect.DeepEqual(m.Overrides(), target.Overrides) || !reflect.DeepEqual(m.GrantConditions(), target.GrantConditions) {
				t.Fatalf("the row changed: %+v %+v", m.Overrides(), m.GrantConditions())
			}
			v := m.View()
			if flat := strings.Join(strings.Fields(strings.ReplaceAll(v, "│", " ")), " "); !strings.Contains(flat, "override 1 has a condition") ||
				!strings.Contains(flat, "in another override (o), or clear the condition first") {
				t.Fatalf("the view does not say why, or cuts it:\n%s", v)
			}
			if h := lipgloss.Height(v); h > 24 {
				t.Errorf("the refusal makes the popup %d lines tall on 24", h)
			}
			a.inAuthorityPicker(tea.KeyMsg{Type: tea.KeyDown})
			if strings.Contains(m.View(), "has a condition") {
				t.Error("the refusal outlives the next key")
			}

			if tc.sameKind != 0 {
				on(tc.sameKind)
				if c := m.GrantConditions(); len(c) != 1 || c[0].Caps != tc.held|tc.sameKind || m.refused != "" {
					t.Errorf("a bit the condition applies to: %+v, refused %q", c, m.refused)
				}
				on(tc.sameKind)
			}

			// Emptying the row takes the condition with it, as before; then
			// there is none to lose and the bit goes in.
			on(tc.held)
			if len(m.Overrides()) != 0 || m.refused != "" {
				t.Errorf("emptying the row: %+v, refused %q", m.Overrides(), m.refused)
			}
			on(tc.held)
			on(tc.add)
			if ovs := m.Overrides(); len(ovs) != 1 || ovs[0].Caps != tc.held|tc.add || m.refused != "" {
				t.Errorf("a row with no condition: %+v, refused %q", ovs, m.refused)
			}
		})
	}
}

// What the message says to do works: with the condition cleared the bit goes in.
func TestCapEditAfterClearingTheCondition(t *testing.T) {
	a := &App{cmdresult: NewCmdResult()}
	m := &a.authorityPicker
	m.OpenRegrant(conditionedTarget(t, protocol.Capability_ExecRun, "exec_run=actions:"+actA), nil)
	rowOf(t, m, rowOvAction, 0, func(r pickerRow) bool { return r.idHex == actA })
	pressSpace(a)
	rowOf(t, m, rowOvCap, 0, func(r pickerRow) bool { return r.bit == protocol.Capability_FileRead })
	pressSpace(a)
	if ovs := m.Overrides(); len(ovs) != 1 || ovs[0].Caps != protocol.Capability_ExecRun|protocol.Capability_FileRead || m.refused != "" {
		t.Fatalf("overrides %+v, refused %q", ovs, m.refused)
	}
}

// The approval picker (J, s / S) edits its overrides with the same rows.
func TestApprovePickerRefusesLosingACondition(t *testing.T) {
	a := &App{cmdresult: NewCmdResult()}
	m := &a.authorityPicker
	m.SetSize(120, 40)
	target := protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{7}}}
	m.OpenApprove(FormatTaskID(target.Id), &target, protocol.Capability_ForwardLocal|protocol.Capability_FileRead, nil)
	fileRead := func(r pickerRow) bool { return r.bit == protocol.Capability_FileRead }
	rowOf(t, m, rowOvCap, 0, fileRead)
	pressSpace(a) // out: forward_local alone takes a condition
	rowOf(t, m, rowOvTo, 0, nil)
	a.inAuthorityPicker(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("db:5432")})
	rowOf(t, m, rowOvCap, 0, fileRead)
	pressSpace(a)
	if ovs := m.Overrides(); len(ovs) != 1 || ovs[0].Caps != protocol.Capability_ForwardLocal || len(m.GrantConditions()) != 1 {
		t.Fatalf("the condition was lost: %+v %+v", ovs, m.GrantConditions())
	}
	if !strings.Contains(m.View(), "has a condition") {
		t.Fatalf("the view does not say why:\n%s", m.View())
	}
}
