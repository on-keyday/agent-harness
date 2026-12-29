package tui

import (
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

var (
	actA = strings.Repeat("a1", 16)
	actB = strings.Repeat("b2", 16)
	gone = strings.Repeat("dd", 16)
)

func actionID(t *testing.T, hexID string) protocol.ActionID {
	t.Helper()
	id, err := ParseTaskID(hexID) // 16 bytes of hex, as an action id is
	if err != nil {
		t.Fatal(err)
	}
	return protocol.ActionID{Id: id.Id}
}

func actionCond(t *testing.T, caps protocol.Capability, ids ...string) protocol.GrantCondition {
	t.Helper()
	g := protocol.GrantCondition{Caps: caps, Kind: protocol.ConditionKind_ActionSet}
	var set protocol.ActionSetCondition
	for _, id := range ids {
		set.Actions = append(set.Actions, actionID(t, id))
	}
	set.ActionsLen = uint8(len(set.Actions))
	g.SetActionSet(set)
	return g
}

// twoOverrides is a target holding a conditioned exec_run override and a
// plain cancel override.
func twoOverrides(t *testing.T) protocol.TaskInfo {
	run := protocol.ScopeOverride{Caps: protocol.Capability_ExecRun, Base: protocol.ScopeBase_Subtree}
	run.SetConditioned(true)
	cancel := protocol.ScopeOverride{Caps: protocol.Capability_Cancel, Base: protocol.ScopeBase_None}
	return protocol.TaskInfo{
		Id: protocol.TaskID{Id: [16]byte{1}}, Capabilities: protocol.Capability_All,
		Scope:           protocol.TaskScope{Base: protocol.ScopeBase_Subtree},
		Overrides:       []protocol.ScopeOverride{run, cancel},
		GrantConditions: []protocol.GrantCondition{actionCond(t, protocol.Capability_ExecRun, actA)},
	}
}

// rowOf puts the cursor on the first row of kind k in override ov (and, for
// a cap row, the bit; for an action row, the id).
func rowOf(t *testing.T, m *AuthorityPickerModel, k pickerRowKind, ov int, match func(pickerRow) bool) {
	t.Helper()
	for i, r := range m.rows {
		if r.kind == k && r.ov == ov && (match == nil || match(r)) {
			m.cursor = i
			return
		}
	}
	t.Fatalf("no row of kind %v in override %d", k, ov)
}

func TestRegrantKeepsUntouchedOverrideAndBody(t *testing.T) {
	target := twoOverrides(t)
	var m AuthorityPickerModel
	m.OpenRegrant(target, []protocol.TaskInfo{target})
	rowOf(t, &m, rowOvBase, 1, nil) // the cancel override: none -> global
	m.Toggle()
	got := m.Overrides()
	if len(got) != 2 || !reflect.DeepEqual(got[0], target.Overrides[0]) {
		t.Fatalf("the untouched conditioned override must go back as it came:\n%+v\nwant\n%+v", got, target.Overrides[0])
	}
	if got[1].Caps != protocol.Capability_Cancel || got[1].Base != protocol.ScopeBase_Global {
		t.Fatalf("the edited override: %+v", got[1])
	}
	if conds := m.GrantConditions(); len(conds) != 1 || !reflect.DeepEqual(conds[0], target.GrantConditions[0]) {
		t.Fatalf("its condition body must go back as it came: %+v", conds)
	}
}

func TestRemovingAnOverrideDropsOnlyIt(t *testing.T) {
	target := twoOverrides(t)
	var m AuthorityPickerModel
	m.OpenRegrant(target, []protocol.TaskInfo{target})
	rowOf(t, &m, rowOvHead, 1, nil)
	m.RemoveOverride()
	got := m.Overrides()
	if len(got) != 1 || got[0].Caps != protocol.Capability_ExecRun || len(m.GrantConditions()) != 1 {
		t.Fatalf("only the cancel override should be gone: %+v", got)
	}
	if r := m.Removed(); len(r) != 1 || !strings.Contains(r[0], "cancel") {
		t.Fatalf("the removal is named for the result line: %v", r)
	}
}

func TestClaimedBitNotSelectableInAnotherRow(t *testing.T) {
	target := twoOverrides(t)
	var m AuthorityPickerModel
	m.OpenRegrant(target, []protocol.TaskInfo{target})
	rowOf(t, &m, rowOvCap, 1, func(r pickerRow) bool { return r.bit == protocol.Capability_ExecRun })
	if !m.rowDisabled(m.rows[m.cursor]) {
		t.Fatal("exec_run belongs to override 1; it must be disabled in override 2")
	}
	m.Toggle()
	if m.Overrides()[1].Caps&protocol.Capability_ExecRun != 0 {
		t.Fatal("a claimed bit was toggled on in a second override")
	}
}

func TestConditionChecklistForExecRunRow(t *testing.T) {
	target := twoOverrides(t)
	target.GrantConditions = []protocol.GrantCondition{actionCond(t, protocol.Capability_ExecRun, gone)}
	var m AuthorityPickerModel
	m.OpenRegrant(target, []protocol.TaskInfo{target})
	m.SetActionViews([]cli.ActionView{{ID: actA, Name: "deploy"}, {ID: actB, Name: "build"}})
	var labels []string
	for _, r := range m.rows {
		if r.kind == rowOvAction && r.ov == 0 {
			labels = append(labels, r.label)
		}
	}
	if len(labels) != 3 || !strings.Contains(labels[0], "deleted "+gone[:8]) || !strings.Contains(labels[1], "deploy") {
		t.Fatalf("checklist rows: %q", labels)
	}
	// check deploy: the condition becomes {deploy, gone}, in the shared
	// parser's normalised order (the server's)
	rowOf(t, &m, rowOvAction, 0, func(r pickerRow) bool { return r.idHex == actA })
	m.Toggle()
	conds := m.GrantConditions()
	if len(conds) != 1 || conds[0].ActionSet() == nil || len(conds[0].ActionSet().Actions) != 2 ||
		conds[0].ActionSet().Actions[0] != actionID(t, actA) || conds[0].ActionSet().Actions[1] != actionID(t, gone) {
		t.Fatalf("condition after checking deploy: %+v", conds)
	}
	if ov := m.Overrides(); !ov[0].Conditioned() {
		t.Fatal("the edited exec_run override must stay marked conditioned")
	}
	// a forward_local override shows the to: text row, a mixed one none
	m.AddOverride()
	n := len(m.ovs) - 1
	rowOf(t, &m, rowOvCap, n, func(r pickerRow) bool { return r.bit == protocol.Capability_ForwardLocal })
	m.Toggle()
	hasPorts := func() bool {
		for _, r := range m.rows {
			if r.kind == rowOvTo && r.ov == n {
				return true
			}
		}
		return false
	}
	if !hasPorts() {
		t.Fatal("a forward_local override offers the to: condition")
	}
	rowOf(t, &m, rowOvCap, n, func(r pickerRow) bool { return r.bit == protocol.Capability_Cancel })
	m.Toggle() // cancel is claimed by override 2: toggling must be refused
	rowOf(t, &m, rowOvCap, n, func(r pickerRow) bool { return r.bit == protocol.Capability_Notify })
	m.Toggle() // a mixed row takes no condition
	if hasPorts() {
		t.Fatal("a mixed override must not offer a condition")
	}
}

func TestToConditionIsTypedAndChecked(t *testing.T) {
	var m AuthorityPickerModel
	m.OpenSession(Authority{Caps: protocol.Capability_All, Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}}, nil)
	m.AddOverride()
	rowOf(t, &m, rowOvCap, 0, func(r pickerRow) bool { return r.bit == protocol.Capability_ForwardLocal })
	m.Toggle()
	rowOf(t, &m, rowOvTo, 0, nil)
	// Digits reach the row through TypeDigit too (a key handler that offers
	// a digit to the limit rows first must not lose it).
	for _, r := range "*:8000-8100,*:22,db.Internal:5432" {
		if r >= '0' && r <= '9' {
			m.TypeDigit(r)
		} else if !m.TypeText(r) {
			t.Fatalf("the to: row refused %q", r)
		}
	}
	if p := m.Problem(); p != "" {
		t.Fatalf("a valid list: %s", p)
	}
	conds := m.GrantConditions()
	if len(conds) != 1 || conds[0].HostPortSet() == nil || len(conds[0].HostPortSet().Pairs) != 2 {
		t.Fatalf("to: condition: %+v", conds)
	}
	c, err := authority.ConditionFromWire(conds[0])
	if err != nil || c.Spec() != "to:*:22,*:8000-8100,db.internal:5432" {
		t.Fatalf("to: condition = %v, %v", c, err)
	}
	m.TypeText('-')
	m.TypeText('-')
	if m.Problem() == "" {
		t.Fatal("a malformed range must be reported before apply")
	}
	m.Backspace()
	m.Backspace()
	if p := m.Problem(); p != "" {
		t.Fatalf("backspace must edit the to: row: %s", p)
	}
}

// The session defaults edit overrides too, and what the picker built reaches
// the spawn request through the App's authority.
func TestSessionDefaultsEditOverrides(t *testing.T) {
	a := &App{cmdresult: NewCmdResult(), sessionCaps: protocol.Capability_All,
		sessionScope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}}
	a.authorityPicker.OpenSession(a.authority(), nil)
	a.authorityPicker.SetActionViews([]cli.ActionView{{ID: actA, Name: "deploy"}})
	a.authorityPicker.AddOverride()
	rowOf(t, &a.authorityPicker, rowOvCap, 0, func(r pickerRow) bool { return r.bit == protocol.Capability_ExecRun })
	a.authorityPicker.Toggle()
	rowOf(t, &a.authorityPicker, rowOvAction, 0, func(r pickerRow) bool { return r.idHex == actA })
	a.authorityPicker.Toggle()
	a.inAuthorityPicker(keyEnter)
	au := a.authority()
	if len(au.Overrides) != 1 || au.Overrides[0].Caps != protocol.Capability_ExecRun || !au.Overrides[0].Conditioned() ||
		len(au.GrantConditions) != 1 || au.GrantConditions[0].ActionSet() == nil {
		t.Fatalf("session authority: overrides=%+v conds=%+v", au.Overrides, au.GrantConditions)
	}
}

// A runner_admin override takes its condition on the same to: row a forward
// does; a condition written hosts:…+ports:… loads as its to: items, and the
// row takes letters as text.
func TestPickerHostsConditionRoundTrip(t *testing.T) {
	admin := protocol.ScopeOverride{Caps: protocol.Capability_RunnerAdmin, Base: protocol.ScopeBase_Global}
	admin.SetConditioned(true)
	g, err := verb.ParseGrantCondition("runner_admin=hosts:.example.com+ports:8540-8541")
	if err != nil {
		t.Fatal(err)
	}
	p := newPickerOverride(admin, []protocol.GrantCondition{g})
	if p.to != ".example.com:8540-8541" {
		t.Fatalf("loaded to: %q", p.to)
	}
	pairs := func(c *protocol.GrantCondition) []protocol.HostPorts {
		if c == nil || c.HostPortSet() == nil {
			return nil
		}
		return c.HostPortSet().Pairs
	}
	p.dirty = true
	if c, err := p.condition(); err != nil || len(pairs(c)) != 1 || len(pairs(c)[0].Spans) != 1 ||
		pairs(c)[0].Spans[0] != (protocol.PortSpan{Lo: 8540, Hi: 8541}) {
		t.Fatalf("condition() = %+v, %v", c, err)
	}
	p.to = ".example.com:*"
	if c, err := p.condition(); err != nil || len(pairs(c)) != 1 || pairs(c)[0].Spans[0] != (protocol.PortSpan{Lo: 0, Hi: 65535}) {
		t.Fatalf("a name with * must be every port: %+v, %v", c, err)
	}
	p.to = ""
	if c, err := p.condition(); err != nil || c != nil {
		t.Fatalf("no items must be unconditioned: %+v, %v", c, err)
	}
	p.to = "10.0.0.1:22,[2001:db8::/32]:22"
	if c, err := p.condition(); err != nil || len(pairs(c)) != 2 {
		t.Fatalf("an address and a range on the to: row: %+v, %v", c, err)
	}
	p.to = "10.0.0.1/24:22"
	if _, err := p.condition(); err == nil {
		t.Fatal("a range with host bits set must be refused")
	}

	var m AuthorityPickerModel
	m.OpenSession(Authority{Caps: protocol.Capability_All, Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}}, nil)
	m.AddOverride()
	rowOf(t, &m, rowOvCap, 0, func(r pickerRow) bool { return r.bit == protocol.Capability_RunnerAdmin })
	m.Toggle()
	rowOf(t, &m, rowOvTo, 0, nil)
	for _, r := range "vm1.Example.com:8540-8541,.b.example:8540-8541,[2001:db8::/32]:8540-8541" {
		if !m.TypeText(r) {
			t.Fatalf("the to: row refused %q", r)
		}
	}
	if p := m.Problem(); p != "" {
		t.Fatalf("a valid condition: %s", p)
	}
	conds := m.GrantConditions()
	if len(conds) != 1 || len(pairs(&conds[0])) != 3 {
		t.Fatalf("to: condition: %+v", conds)
	}
	for _, hp := range pairs(&conds[0]) {
		if len(hp.Spans) != 1 || hp.Spans[0] != (protocol.PortSpan{Lo: 8540, Hi: 8541}) {
			t.Fatalf("to: condition: %+v", conds)
		}
	}
	// The same condition has the short spelling the detail views print.
	if c, err := authority.ConditionFromWire(conds[0]); err != nil || c.Label() != "hosts:.b.example,2001:db8::/32,vm1.example.com+ports:8540-8541" {
		t.Fatalf("label = %v, %v", c, err)
	}
	rowOf(t, &m, rowOvCap, 0, func(r pickerRow) bool { return r.bit == protocol.Capability_RunnerAdmin })
	if m.TypeText('j') {
		t.Fatal("off the to: row a letter must stay a key")
	}
}

// One override may hold a forward bit and runner_admin under one condition:
// host_port_set applies to all three.
func TestPickerToConditionSpansForwardAndRunnerAdmin(t *testing.T) {
	var m AuthorityPickerModel
	m.OpenSession(Authority{Caps: protocol.Capability_All, Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}}, nil)
	m.AddOverride()
	for _, bit := range []protocol.Capability{protocol.Capability_ForwardRemote, protocol.Capability_RunnerAdmin} {
		rowOf(t, &m, rowOvCap, 0, func(r pickerRow) bool { return r.bit == bit })
		m.Toggle()
	}
	rowOf(t, &m, rowOvTo, 0, nil)
	for _, r := range "127.0.0.0/8:9000" {
		m.TypeText(r)
	}
	conds := m.GrantConditions()
	if p := m.Problem(); p != "" || len(conds) != 1 || conds[0].Caps != protocol.Capability_ForwardRemote|protocol.Capability_RunnerAdmin {
		t.Fatalf("problem %q, conditions %+v", p, conds)
	}
}

// A condition that admits nothing has no item to show: loaded as an empty
// row it would go back unconditioned on the next edit, so it is not editable.
func TestPickerEmptyToConditionIsNotEditable(t *testing.T) {
	fwd := protocol.ScopeOverride{Caps: protocol.Capability_ForwardLocal, Base: protocol.ScopeBase_Global}
	fwd.SetConditioned(true)
	empty, err := authority.NewHostPortCondition(nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := newPickerOverride(fwd, []protocol.GrantCondition{empty.ToWire(fwd.Caps)}); !p.unknown {
		t.Fatal("a condition admitting nothing must load as not editable")
	}
}

// A host_set body the client cannot read is "condition unknown": not editable,
// never sent back unconditioned (C7; final review).
func TestPickerUnreadableHostsBodyIsUnknown(t *testing.T) {
	admin := protocol.ScopeOverride{Caps: protocol.Capability_RunnerAdmin, Base: protocol.ScopeBase_Global}
	admin.SetConditioned(true)
	g := protocol.GrantCondition{Caps: protocol.Capability_RunnerAdmin, Kind: protocol.ConditionKind_HostSet}
	var h protocol.HostSetCondition
	var e protocol.HostEntry
	e.SetBytes([]byte("not a host"))
	h.SetEntries([]protocol.HostEntry{e})
	g.SetHostSet(h)
	if p := newPickerOverride(admin, []protocol.GrantCondition{g}); !p.unknown {
		t.Fatal("an unreadable hosts body must load as unknown, not as an empty (unconditioned) field")
	}
}

// A runner_maint override offers the connected machines' operations as a
// checklist; what is checked, and an unlisted item it was opened with, is what
// it sends (runner-maint-bit spec §7).
func TestRunnerConditionChecklist(t *testing.T) {
	key, gone := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	r := protocol.RunnerInfo{}
	raw, _ := hex.DecodeString(key)
	copy(r.Key[:], raw)
	r.SetHostname([]byte("host-1"))
	var info protocol.MaintenanceInfo
	op := protocol.MaintenanceOp{}
	op.Name.SetName([]byte("update"))
	info.SetOps([]protocol.MaintenanceOp{op})
	r.SetMaintenancePresent(true)
	r.SetMaintenance(info)

	var m AuthorityPickerModel
	m.SetRunners([]protocol.RunnerInfo{r, r}) // two slots of one machine
	m.OpenSession(Authority{Caps: protocol.Capability_All, Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}}, nil)
	m.AddOverride()
	rowOf(t, &m, rowOvCap, 0, func(r pickerRow) bool { return r.bit == protocol.Capability_RunnerMaint })
	m.Toggle()
	items := func() (out []string) {
		for _, r := range m.rows {
			if r.kind == rowOvRunner {
				out = append(out, r.idHex)
			}
		}
		return
	}
	if got := strings.Join(items(), " "); strings.Count(got, key+":update") != 1 || strings.Count(got, key+":*") != 1 || !strings.Contains(got, "*:update") {
		t.Fatalf("rows %q", got)
	}
	toggle := func(item string) {
		rowOf(t, &m, rowOvRunner, 0, func(r pickerRow) bool { return r.idHex == item })
		m.Toggle()
	}
	spec := func() string {
		conds := m.GrantConditions()
		if len(conds) == 0 {
			return ""
		}
		c, err := authority.ConditionFromWire(conds[0])
		if err != nil {
			t.Fatal(err)
		}
		return c.Spec()
	}
	toggle(key + ":update")
	if got := spec(); got != "runners:"+key+":update" {
		t.Fatalf("one operation: %q", got)
	}
	toggle(key + ":*")
	if got := spec(); got != "runners:"+key+":*" {
		t.Fatalf("every operation replaces the single one: %q", got)
	}
	toggle(key + ":*")
	if got := spec(); got != "" {
		t.Fatalf("nothing checked is no condition, got %q", got)
	}

	// Opened on a task whose condition names a runner that is not connected.
	g, err := verb.ParseGrantCondition("runner_maint=runners:" + gone + ":update")
	if err != nil {
		t.Fatal(err)
	}
	ov := protocol.ScopeOverride{Caps: protocol.Capability_RunnerMaint, Base: protocol.ScopeBase_None}
	ov.SetConditioned(true)
	m.OpenRegrant(protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{1}}, Capabilities: protocol.Capability_All,
		Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}, Overrides: []protocol.ScopeOverride{ov},
		GrantConditions: []protocol.GrantCondition{g}}, nil)
	if got := spec(); got != "runners:"+gone+":update" {
		t.Fatalf("an unconnected runner's item was dropped: %q", got)
	}
	toggle(key + ":update")
	if got := spec(); got != "runners:"+key+":update,"+gone+":update" {
		t.Fatalf("beside it: %q", got)
	}
}

// A runner_view override offers the connected runners, once per key, and a
// checked one that is gone; nothing checked is no condition (runner-view
// condition spec §6).
func TestShownRunnersChecklist(t *testing.T) {
	key, gone := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	r := protocol.RunnerInfo{}
	raw, _ := hex.DecodeString(key)
	copy(r.Key[:], raw)
	r.SetHostname([]byte("host-1"))

	var m AuthorityPickerModel
	m.SetRunners([]protocol.RunnerInfo{r, r, {}}) // two slots of one machine, one without a key
	g, err := verb.ParseGrantCondition("runner_view=runners:" + gone)
	if err != nil {
		t.Fatal(err)
	}
	ov := protocol.ScopeOverride{Caps: protocol.Capability_RunnerView, Base: protocol.ScopeBase_None}
	ov.SetConditioned(true)
	open := func(g protocol.GrantCondition) {
		m.OpenRegrant(protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{1}}, Capabilities: protocol.Capability_All,
			Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}, Overrides: []protocol.ScopeOverride{ov},
			GrantConditions: []protocol.GrantCondition{g}}, nil)
	}
	open(g)
	var items []string
	for _, r := range m.rows {
		if r.kind == rowOvRunner {
			items = append(items, r.idHex)
		}
	}
	if strings.Join(items, " ") != key+" "+gone {
		t.Fatalf("rows %q", items)
	}
	spec := func() string {
		conds := m.GrantConditions()
		if len(conds) == 0 {
			return ""
		}
		c, err := authority.ConditionFromWire(conds[0])
		if err != nil {
			t.Fatal(err)
		}
		return c.Spec()
	}
	toggle := func(item string) {
		rowOf(t, &m, rowOvRunner, 0, func(r pickerRow) bool { return r.idHex == item })
		m.Toggle()
	}
	if got := spec(); got != "runners:"+gone {
		t.Fatalf("opened: %q", got)
	}
	toggle(key)
	if got := spec(); got != "runners:"+key+","+gone {
		t.Fatalf("beside it: %q", got)
	}
	toggle(gone)
	if got := spec(); got != "runners:"+key {
		t.Fatalf("one taken off: %q", got)
	}
	toggle(key)
	if got := spec(); got != "" {
		t.Fatalf("nothing checked: %q", got)
	}

	// One naming no runner shows none, and is not loaded as "no condition".
	none, err := authority.NewRunnerSetCondition(nil)
	if err != nil {
		t.Fatal(err)
	}
	open(none.ToWire(protocol.Capability_RunnerView))
	if !m.ovs[0].unknown {
		t.Error("a condition that shows no runner loaded as an empty checklist")
	}
}

// The strip and the overview mark a runner list the grant limits.
func TestLimitedRunnerListIsMarked(t *testing.T) {
	for _, limited := range []bool{false, true} {
		if got := strings.Contains(tableStrip(focusTasks, focusTasks, nil, false, limited), "(limited)"); got != limited {
			t.Errorf("strip, limited=%v: %v", limited, got)
		}
		found := false
		for _, r := range overviewRows(cli.BuildOverview(cli.OverviewInput{RunnersLimited: limited}, time.Now()), false, false) {
			found = found || strings.Contains(r.text, cli.RunnersLimitedNote)
		}
		if found != limited {
			t.Errorf("overview, limited=%v: %v", limited, found)
		}
	}
}

// spawn's row: agents as a checklist of what the connected runners offer, the
// args typed, no base or ids; and the warning while resume is left open.
func TestAgentsConditionInThePicker(t *testing.T) {
	var r protocol.RunnerInfo
	profiles := []string{"sandbox-claude", "bash"}
	ps := make([]protocol.AgentProfileName, len(profiles))
	for i, p := range profiles {
		ps[i].SetName([]byte(p))
	}
	r.AgentProfiles = ps
	var m AuthorityPickerModel
	m.SetRunners([]protocol.RunnerInfo{r})
	m.OpenSession(Authority{Caps: protocol.Capability_Spawn | protocol.Capability_Resume, Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}}, nil)
	m.AddOverride()
	setCap := func(ov int, bit protocol.Capability) {
		rowOf(t, &m, rowOvCap, ov, func(r pickerRow) bool { return r.bit == bit })
		m.Toggle()
	}
	setCap(0, protocol.Capability_Spawn)
	has := func(k pickerRowKind) bool {
		for _, r := range m.rows {
			if r.kind == k && r.ov == 0 {
				return true
			}
		}
		return false
	}
	if has(rowOvBase) || has(rowOvTask) || !has(rowOvAgent) || !has(rowOvArgs) {
		t.Fatalf("spawn's rows: base=%v task=%v agent=%v args=%v", has(rowOvBase), has(rowOvTask), has(rowOvAgent), has(rowOvArgs))
	}
	if m.Problem() == "" {
		t.Error("a spawn override with no agent checked must say so: the server refuses it")
	}
	setCap(0, protocol.Capability_Cancel) // spawn stands alone
	if got := m.Overrides(); len(got) != 1 || got[0].Caps != protocol.Capability_Spawn {
		t.Fatalf("cancel joined spawn's override: %+v", got)
	}
	rowOf(t, &m, rowOvAgent, 0, func(r pickerRow) bool { return r.idHex == "bash" })
	m.Toggle()
	rowOf(t, &m, rowOvArgs, 0, nil)
	for _, ch := range "--model:opus,-v" {
		if !m.TypeText(ch) {
			t.Fatalf("the args row refused %q", ch)
		}
	}
	if p := m.Problem(); p != "" {
		t.Fatalf("a complete condition: %s", p)
	}
	spec := func(i int) string {
		conds := m.GrantConditions()
		if len(conds) <= i {
			return ""
		}
		c, err := authority.ConditionFromWire(conds[i])
		if err != nil {
			t.Fatal(err)
		}
		return conds[i].Caps.String() + "=" + c.Spec()
	}
	if got := spec(0); got != "spawn=agents:bash+args:--model:opus,-v" {
		t.Fatalf("condition %q", got)
	}
	warned := func() bool {
		for _, r := range m.rows {
			if strings.Contains(r.label, "warn=agents_unbound:resume") {
				return true
			}
		}
		return false
	}
	if !warned() {
		t.Error("resume is open beside a conditioned spawn and the picker does not say so")
	}
	m.AddOverride()
	setCap(1, protocol.Capability_Resume)
	rowOf(t, &m, rowOvAgent, 1, func(r pickerRow) bool { return r.idHex == "bash" })
	m.Toggle()
	if got := spec(1); got != "resume=agents:bash" {
		t.Errorf("resume's condition %q", got)
	}
	if warned() {
		t.Error("both conditioned, and the picker still warns")
	}

	// Opened on a recorded grant: the names nothing offers now stay checked.
	g, err := verb.ParseGrantCondition("spawn=agents:gone+args:-v")
	if err != nil {
		t.Fatal(err)
	}
	ov := protocol.ScopeOverride{Caps: protocol.Capability_Spawn, Base: protocol.ScopeBase_None}
	ov.SetConditioned(true)
	m.OpenRegrant(protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{1}}, Capabilities: protocol.Capability_Spawn,
		Overrides: []protocol.ScopeOverride{ov}, GrantConditions: []protocol.GrantCondition{g}}, nil)
	rowOf(t, &m, rowOvAgent, 0, func(r pickerRow) bool { return r.idHex == "bash" })
	m.Toggle()
	if got := spec(0); got != "spawn=agents:bash,gone+args:-v" {
		t.Errorf("reopened and one added: %q", got)
	}
}

func TestStoresConditionInThePicker(t *testing.T) {
	var m AuthorityPickerModel
	m.OpenSession(Authority{Caps: protocol.Capability_TranscriptRead, Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}}, nil)
	m.AddOverride()
	rowOf(t, &m, rowOvCap, 0, func(r pickerRow) bool { return r.bit == protocol.Capability_TranscriptRead })
	m.Toggle()
	var offered []string
	for _, r := range m.rows {
		if r.kind == rowOvAgent {
			offered = append(offered, r.idHex)
		}
		if r.kind == rowOvArgs {
			t.Error("a store takes no args")
		}
	}
	if !reflect.DeepEqual(offered, transcriptproto.StoreKinds) {
		t.Errorf("offered %q", offered)
	}
	rowOf(t, &m, rowOvAgent, 0, func(r pickerRow) bool { return r.idHex == "codex" })
	m.Toggle()
	conds := m.GrantConditions()
	if len(conds) != 1 || conds[0].StoreSet() == nil || m.Problem() != "" {
		t.Fatalf("conditions %+v, problem %q", conds, m.Problem())
	}
}

func TestFormatTaskDetailAgentsUnbound(t *testing.T) {
	ov := protocol.ScopeOverride{Caps: protocol.Capability_Spawn, Base: protocol.ScopeBase_None}
	ov.SetConditioned(true)
	task := protocol.TaskInfo{Capabilities: protocol.Capability_Spawn | protocol.Capability_Resume, Overrides: []protocol.ScopeOverride{ov}}
	if got := formatTaskDetail(task, nil, nil, nil); !strings.Contains(got, "warn=agents_unbound:resume") {
		t.Errorf("detail lacks the warning:\n%s", got)
	}
	task.Capabilities = protocol.Capability_Spawn
	if got := formatTaskDetail(task, nil, nil, nil); strings.Contains(got, "agents_unbound") {
		t.Errorf("only spawn held, yet a warning:\n%s", got)
	}
}

// A re-grant's result says the warning its read-back found, and nothing else.
func TestSetCapsResultShowsTheWarning(t *testing.T) {
	for _, warn := range []string{"warn=agents_unbound:resume", ""} {
		a := New(Config{})
		caps := protocol.Capability_Spawn
		m, _ := a.Update(SetCapsResultMsg{Opts: cli.SetCapsOpts{TaskID: strings.Repeat("ab", 16), GrantOpts: cli.GrantOpts{Caps: &caps}}, Warn: warn})
		got := m.(*App).cmdresult.View()
		if !strings.Contains(got, "caps set abababab: caps=spawn") || strings.Contains(got, "agents_unbound:resume") != (warn != "") {
			t.Errorf("warn %q:\n%s", warn, got)
		}
	}
}
