package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A / N change what the cursor row edits and nothing else. Every case goes
// through the key handler.

func pressPickerRune(a *App, r rune) {
	a.inAuthorityPicker(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
}

func overrideOf(caps protocol.Capability, base protocol.ScopeBase) protocol.ScopeOverride {
	return protocol.ScopeOverride{Caps: caps, Base: base}
}

// pickerOn opens a re-grant of a task holding only notify, under ovs.
func pickerOn(ovs ...protocol.ScopeOverride) (*App, *AuthorityPickerModel) {
	a := &App{cmdresult: NewCmdResult()}
	m := &a.authorityPicker
	m.SetSize(80, 24)
	m.OpenRegrant(protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{1}},
		Capabilities: protocol.Capability_Notify, DelegateCaps: protocol.Capability_Cancel,
		Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}, Overrides: ovs}, nil)
	return a, m
}

const spawnBit = protocol.Capability_Spawn

func TestAllOnAnOverrideTakesOnlyWhatItCanHold(t *testing.T) {
	const every = protocol.Capability_All
	fileRead, cancel := protocol.Capability_FileRead, protocol.Capability_Cancel
	sub := protocol.ScopeBase_Subtree
	for _, tc := range []struct {
		name string
		ovs  []protocol.ScopeOverride
		at   int
		want protocol.Capability
	}{
		{"not what another override holds", []protocol.ScopeOverride{overrideOf(fileRead, sub), overrideOf(cancel, sub)}, 1, every &^ (fileRead | spawnBit)},
		{"an override of spawn stays that", []protocol.ScopeOverride{overrideOf(spawnBit, protocol.ScopeBase_None)}, 0, spawnBit},
		{"spawn held by another", []protocol.ScopeOverride{overrideOf(spawnBit, protocol.ScopeBase_None), overrideOf(cancel, sub)}, 1, every &^ spawnBit},
		{"an empty one: spawn cannot stand beside the rest", []protocol.ScopeOverride{overrideOf(0, sub)}, 0, every &^ spawnBit},
		{"only spawn is left", []protocol.ScopeOverride{overrideOf(every&^spawnBit, sub), overrideOf(0, sub)}, 1, spawnBit},
		{"nothing is left", []protocol.ScopeOverride{overrideOf(every&^spawnBit, sub), overrideOf(spawnBit, protocol.ScopeBase_None), overrideOf(0, sub)}, 2, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range []pickerRowKind{rowOvHead, rowOvCap} {
				a, m := pickerOn(tc.ovs...)
				rowOf(t, m, kind, tc.at, nil)
				pressPickerRune(a, 'A')
				if got := m.ovs[tc.at].caps; got != tc.want {
					t.Errorf("A gave %v, want %v", got, tc.want)
				}
				if m.caps != protocol.Capability_Notify || m.deleg.caps != protocol.Capability_Cancel {
					t.Errorf("A on an override changed the task (%v) or its bound (%v)", m.caps, m.deleg.caps)
				}
				for i := range tc.ovs {
					if i != tc.at && !reflect.DeepEqual(m.ovs[i].wire(), tc.ovs[i]) {
						t.Errorf("override %d changed: %+v", i+1, m.ovs[i].wire())
					}
				}
				if r := m.rows[m.cursor]; r.ov != tc.at || !isOverrideRow(r.kind) {
					t.Errorf("the cursor left the override: %+v", r)
				}
				if m.note == "" || m.refused != "" {
					t.Errorf("note %q, refused %q", m.note, m.refused)
				}
			}
		})
	}
}

func TestNoneOnAnOverrideEmptiesOnlyIt(t *testing.T) {
	keep := overrideOf(protocol.Capability_FileRead, protocol.ScopeBase_Global)
	a, m := pickerOn(keep, overrideOf(spawnBit, protocol.ScopeBase_None))
	rowOf(t, m, rowOvHead, 1, nil)
	pressPickerRune(a, 'N')
	if ovs := m.Overrides(); len(ovs) != 1 || !reflect.DeepEqual(ovs[0], keep) {
		t.Fatalf("overrides %+v, want only the other one", ovs)
	}
	if m.caps != protocol.Capability_Notify || m.deleg.caps != protocol.Capability_Cancel {
		t.Fatalf("N on an override changed the task (%v) or its bound (%v)", m.caps, m.deleg.caps)
	}
	if !strings.Contains(m.View(), "override 2: none selected; apply drops it") {
		t.Fatalf("the view does not say what N did:\n%s", m.View())
	}
}

// The controls: off an override A / N stay the section's, as before.
func TestAllNoneOffAnOverride(t *testing.T) {
	ov := overrideOf(protocol.Capability_FileRead, protocol.ScopeBase_Global)
	for _, tc := range []struct {
		name                         string
		kind                         pickerRowKind
		deleg                        bool
		capsA, delegA, capsN, delegN protocol.Capability
	}{
		{"task", rowBase, false, protocol.Capability_All, protocol.Capability_Cancel, 0, protocol.Capability_Cancel},
		{"delegation", rowBase, true, protocol.Capability_Notify, protocol.Capability_All, protocol.Capability_Notify, 0},
		{"below both sections", rowMaxDescendants, false, protocol.Capability_All, protocol.Capability_Cancel, 0, protocol.Capability_Cancel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, m := pickerOn(ov)
			rowOf(t, m, tc.kind, 0, func(r pickerRow) bool { return r.deleg == tc.deleg })
			pressPickerRune(a, 'A')
			if m.caps != tc.capsA || m.deleg.caps != tc.delegA {
				t.Errorf("A: caps %v, bound %v", m.caps, m.deleg.caps)
			}
			if v := m.View(); !strings.Contains(v, ": all selected") {
				t.Errorf("the view does not say what A did:\n%s", v)
			}
			pressPickerRune(a, 'N')
			if m.caps != tc.capsN || m.deleg.caps != tc.delegN {
				t.Errorf("N: caps %v, bound %v", m.caps, m.deleg.caps)
			}
			if ovs := m.Overrides(); len(ovs) != 1 || !reflect.DeepEqual(ovs[0], ov) {
				t.Errorf("the override changed: %+v", ovs)
			}
			a.inAuthorityPicker(tea.KeyMsg{Type: tea.KeyDown})
			if m.note != "" {
				t.Errorf("the note outlives the next key: %q", m.note)
			}
		})
	}
}

// x can leave the cursor on a heading. A there changed the whole task.
func TestAllOnAHeadingIsRefused(t *testing.T) {
	a, m := pickerOn(overrideOf(protocol.Capability_FileRead, protocol.ScopeBase_Subtree))
	rowOf(t, m, rowOvHead, 0, nil)
	pressPickerRune(a, 'x')
	if k := m.rows[m.cursor].kind; k != rowSection {
		t.Fatalf("the cursor is on kind %v; this case needs a heading", k)
	}
	for _, key := range "AN" {
		pressPickerRune(a, key)
		if m.caps != protocol.Capability_Notify || !strings.Contains(m.refused, "heading") {
			t.Fatalf("%c on a heading: caps %v, refused %q", key, m.caps, m.refused)
		}
	}
}

func TestAllThatLosesAConditionIsRefused(t *testing.T) {
	a := &App{cmdresult: NewCmdResult()}
	m := &a.authorityPicker
	m.SetSize(80, 24)
	target := conditionedTarget(t, protocol.Capability_ExecRun, "exec_run=actions:"+actA)
	m.OpenRegrant(target, nil)
	rowOf(t, m, rowOvBase, 0, nil)
	pressPickerRune(a, 'A')
	if !reflect.DeepEqual(m.Overrides(), target.Overrides) || !reflect.DeepEqual(m.GrantConditions(), target.GrantConditions) {
		t.Fatalf("the row changed: %+v %+v", m.Overrides(), m.GrantConditions())
	}
	v := m.View()
	if !strings.Contains(v, "refused: override 1 has a condition") || lipgloss.Height(v) > 24 {
		t.Fatalf("the view does not say why, or outgrows 24 lines:\n%s", v)
	}
	// The control: with the condition cleared the same key goes through.
	rowOf(t, m, rowOvAction, 0, nil)
	pressSpace(a)
	rowOf(t, m, rowOvBase, 0, nil)
	pressPickerRune(a, 'A')
	if got := m.ovs[0].caps; got != protocol.Capability_All&^spawnBit || m.refused != "" {
		t.Fatalf("no condition: caps %v, refused %q", got, m.refused)
	}
	if r := m.rows[m.cursor]; !isOverrideRow(r.kind) || r.ov != 0 {
		t.Fatalf("the cursor left the override: %+v", r)
	}

	// N empties the row, and the condition goes with it.
	m.OpenRegrant(target, nil)
	rowOf(t, m, rowOvAction, 0, nil)
	pressPickerRune(a, 'N')
	if len(m.Overrides()) != 0 || len(m.GrantConditions()) != 0 || m.refused != "" {
		t.Fatalf("N: %+v %+v, refused %q", m.Overrides(), m.GrantConditions(), m.refused)
	}
	if r := m.rows[m.cursor]; !isOverrideRow(r.kind) || r.ov != 0 {
		t.Fatalf("the cursor left the override: %+v", r)
	}
}

// Every bit its condition applies to is held already, so A changes nothing:
// the override and its body go back exactly as they came.
func TestAllOnAConditionedSpawnOverrideKeepsIt(t *testing.T) {
	a := &App{cmdresult: NewCmdResult()}
	m := &a.authorityPicker
	target := conditionedTarget(t, spawnBit, "spawn=agents:bash")
	target.Overrides[0].Base = protocol.ScopeBase_None
	m.OpenRegrant(target, nil)
	rowOf(t, m, rowOvHead, 0, nil)
	pressPickerRune(a, 'A')
	if m.ovs[0].dirty || m.refused != "" || !reflect.DeepEqual(m.GrantConditions(), target.GrantConditions) {
		t.Fatalf("dirty %v, refused %q, conditions %+v", m.ovs[0].dirty, m.refused, m.GrantConditions())
	}
}

// A condition this client has no body for: an edit would drop the marker.
func TestAllNoneOnAnUnreadableConditionIsRefused(t *testing.T) {
	ov := overrideOf(protocol.Capability_ExecRun, protocol.ScopeBase_Subtree)
	ov.SetConditioned(true)
	a, m := pickerOn(ov)
	rowOf(t, m, rowOvHead, 0, nil)
	for _, key := range "AN" {
		pressPickerRune(a, key)
		if ovs := m.Overrides(); len(ovs) != 1 || !reflect.DeepEqual(ovs[0], ov) || !strings.Contains(m.refused, "cannot read") {
			t.Fatalf("%c: %+v, refused %q", key, ovs, m.refused)
		}
	}
}

// Keys batched into one message: what A said does not outlive the next of them.
func TestAllNoneNoteInABurst(t *testing.T) {
	a, m := pickerOn(overrideOf(protocol.Capability_FileRead, protocol.ScopeBase_Subtree))
	rowOf(t, m, rowOvHead, 0, nil)
	a.inAuthorityPicker(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Ax")})
	if len(m.ovs) != 0 || m.note != "" {
		t.Fatalf("%d overrides, note %q", len(m.ovs), m.note)
	}
}

// On a typed row A and N are letters.
func TestAllNoneAreTextOnATypedRow(t *testing.T) {
	a, m := pickerOn(overrideOf(protocol.Capability_ForwardLocal, protocol.ScopeBase_Subtree))
	rowOf(t, m, rowOvTo, 0, nil)
	pressPickerRune(a, 'A')
	pressPickerRune(a, 'N')
	if m.ovs[0].to != "AN" || m.ovs[0].caps != protocol.Capability_ForwardLocal {
		t.Fatalf("to %q, caps %v", m.ovs[0].to, m.ovs[0].caps)
	}
}

// An approval's override takes only the bits being approved, less the ones the
// task's own overrides narrow, and keeps its base: it opened at the narrowest.
func TestAllInTheApprovePicker(t *testing.T) {
	a := &App{cmdresult: NewCmdResult()}
	m := &a.authorityPicker
	m.SetSize(80, 24)
	target := protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{7}},
		Overrides: []protocol.ScopeOverride{overrideOf(protocol.Capability_ExecCowrite, protocol.ScopeBase_Global)}}
	free := protocol.Capability_Notify | protocol.Capability_FileRead
	m.OpenApprove(FormatTaskID(target.Id), &target, protocol.Capability_ExecCowrite|spawnBit|free, nil)
	rowOf(t, m, rowOvHead, 0, nil)
	for _, want := range []struct {
		key  rune
		caps protocol.Capability
	}{{'A', free}, {'N', 0}, {'A', free}} {
		pressPickerRune(a, want.key)
		if o := m.ovs[0]; o.caps != want.caps || o.base != protocol.ScopeBase_None {
			t.Fatalf("%c: caps %v base %v, want %v at none", want.key, o.caps, o.base, want.caps)
		}
	}
}
