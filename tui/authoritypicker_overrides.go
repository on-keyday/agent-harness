package tui

import (
	"encoding/hex"
	"fmt"
	"math/bits"
	"slices"
	"strings"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// Per-capability overrides in the authority picker: each one a section of
// rows — its capability bits (a bit another override holds is disabled: the
// server refuses overlapping masks), a base and exclude-self, the task ids,
// and its grant condition where one kind applies to every bit of the row
// (exec_run alone: a checklist of actions by name; forward bits and
// runner_admin: one typed row of HOST:PORT items, the list after "to:";
// runner_maint: a checklist of operations per connected runner; runner_view:
// a checklist of the connected runners it shows; spawn, resume and
// resume_exact: a checklist of the agent profiles the connected runners offer
// and a typed row of the args allowed; transcript_read: a checklist of the
// transcript stores). The WebUI's override rows have the same controls.
//
// What the picker must keep: an override the operator did not touch goes
// back exactly as it came, with its condition body — overrides travel with
// the scope under one presence bit, so a re-grant that dropped one would
// erase the target's rule, and one that sent a marker without its body would
// be refused (grant conditions C6, C7). Only a removed override disappears,
// and Removed names it for the result line.

// pickerOverride is one override as the picker edits it. orig / origCond are
// what the picker opened with; dirty says the controls now differ from them.
type pickerOverride struct {
	orig        protocol.ScopeOverride
	origCond    *protocol.GrantCondition
	dirty       bool
	caps        protocol.Capability
	base        protocol.ScopeBase
	excludeSelf bool
	selected    map[string]bool
	actions     []string // exec_run / exec_host: the checked action ids, in order
	to          string   // forward bits and runner_admin: the items after "to:" (HOST:PORT,…); "" = no condition
	agents      []string // spawn / resume / resume_exact: the checked agent profiles; transcript_read: the checked stores
	args        string   // spawn / resume / resume_exact: what follows "+args:" (ARG:ARG,…); "" = no arg allowed
	runnerOps   []string // runner_maint: the checked RUNNER:OP items, RUNNER a whole key or *; runner_view: the checked runners' whole keys
	// unknown: marked conditioned with no body in hand. It reaches nothing
	// (C7), so it is not editable here — an edit would drop the marker and
	// widen it; x removes it, --grant-condition sets one.
	unknown bool
}

// condKind is the condition kind that applies to every bit of caps: "actions"
// for the exec place bits only (exec_run, exec_host), "to" (a host_port_set) for the four
// forward place bits and runner_admin in any combination, "runners" (a
// runner_op_set) for runner_maint, "shown" (a runner_set) for runner_view,
// "agents" (an agent_set) for the bits that start an agent, "stores" (a
// store_set) for transcript_read, "" otherwise.
func condKind(caps protocol.Capability) string {
	switch {
	case caps != 0 && caps&^authority.ExecPlaceCaps == 0:
		return "actions"
	case caps != 0 && caps&^authority.ApplicableBits(protocol.ConditionKind_HostPortSet) == 0:
		return "to"
	case caps == protocol.Capability_RunnerMaint:
		return "runners"
	case caps == authority.RunnerViewCap:
		return "shown"
	case caps != 0 && caps&^authority.AgentStartCaps == 0:
		return "agents"
	case caps == protocol.Capability_TranscriptRead:
		return "stores"
	}
	return ""
}

// hasCondition is whether the row's controls hold a condition, a half-typed
// one included.
func (p *pickerOverride) hasCondition() bool {
	return len(p.actions) != 0 || len(p.runnerOps) != 0 || len(p.agents) != 0 ||
		strings.TrimSpace(p.to) != "" || strings.TrimSpace(p.args) != ""
}

func newPickerOverride(o protocol.ScopeOverride, conds []protocol.GrantCondition) pickerOverride {
	p := pickerOverride{orig: o, caps: o.Caps, base: o.Base, excludeSelf: o.ExcludeSelf(), selected: map[string]bool{}}
	for _, id := range o.Ids {
		p.selected[FormatTaskID(id)] = true
	}
	for i := range conds {
		if conds[i].Caps != o.Caps {
			continue
		}
		c := conds[i]
		p.origCond = &c
		if a := c.ActionSet(); a != nil {
			for _, id := range a.Actions {
				p.actions = append(p.actions, hex.EncodeToString(id.Id[:]))
			}
		}
		// A host and port condition, in whichever kind it arrived, loads as
		// its one full spelling. One that admits nothing has no item to show
		// and would go back unconditioned on the next edit: not editable.
		if w, err := authority.ConditionFromWire(c); err == nil && w.Kind == protocol.ConditionKind_HostPortSet {
			p.to = strings.TrimPrefix(w.Spec(), "to:")
			p.unknown = len(w.Pairs) == 0
		} else if err == nil && w.Kind == protocol.ConditionKind_RunnerOpSet {
			if p.unknown = len(w.Runners) == 0; !p.unknown {
				p.runnerOps = strings.Split(strings.TrimPrefix(w.Spec(), "runners:"), ",")
			}
		} else if err == nil && w.Kind == protocol.ConditionKind_RunnerSet {
			p.unknown = len(w.RunnerSet) == 0
			p.runnerOps = append([]string(nil), w.RunnerSet...)
		} else if err == nil && w.Kind == protocol.ConditionKind_AgentSet {
			p.unknown = len(w.Agents) == 0
			p.agents = append([]string(nil), w.Agents...)
			_, p.args, _ = strings.Cut(w.Spec(), "+args:")
		} else if err == nil && w.Kind == protocol.ConditionKind_StoreSet {
			p.unknown = len(w.Stores) == 0
			p.agents = append([]string(nil), w.Stores...)
		}
	}
	// A body this client cannot read is as good as none: it reaches nothing
	// (C7), and loading it as an empty field would send it back unconditioned
	// on the next edit.
	if p.origCond != nil {
		if _, err := authority.ConditionFromWire(*p.origCond); err != nil {
			p.unknown = true
		}
	}
	p.unknown = p.unknown || (o.Conditioned() && p.origCond == nil)
	return p
}

// wire is the override as the picker now holds it.
func (p *pickerOverride) wire() protocol.ScopeOverride {
	if !p.dirty {
		return p.orig
	}
	w := protocol.ScopeOverride{Caps: p.caps, Base: p.base}
	w.SetExcludeSelf(p.excludeSelf)
	var ids []protocol.TaskID
	for _, h := range selectedIDs(p.selected, p.base) {
		if id, err := ParseTaskID(h); err == nil {
			ids = append(ids, id)
		}
	}
	w.SetIds(ids)
	if c, _ := p.condition(); c != nil {
		w.SetConditioned(true)
	}
	return w
}

// condition is the override's grant condition body, nil when it has none; an
// error when the typed port list does not parse.
func (p *pickerOverride) condition() (*protocol.GrantCondition, error) {
	if !p.dirty {
		return p.origCond, nil
	}
	switch condKind(p.caps) {
	case "actions":
		if len(p.actions) == 0 {
			return nil, nil
		}
		g, err := verb.ParseGrantCondition(cli.CapsLabel(p.caps) + "=actions:" + strings.Join(p.actions, ","))
		return &g, err
	case "to":
		if strings.TrimSpace(p.to) == "" {
			return nil, nil
		}
		g, err := verb.ParseGrantCondition(cli.CapsLabel(p.caps) + "=to:" + p.to)
		if err != nil {
			return nil, err
		}
		return &g, nil
	case "runners", "shown":
		if len(p.runnerOps) == 0 {
			return nil, nil
		}
		g, err := verb.ParseGrantCondition(cli.CapsLabel(p.caps) + "=runners:" + strings.Join(p.runnerOps, ","))
		if err != nil {
			return nil, err
		}
		return &g, nil
	case "agents", "stores":
		args := strings.TrimSpace(p.args)
		if len(p.agents) == 0 {
			switch {
			case p.caps == protocol.Capability_Spawn:
				return nil, fmt.Errorf("spawn: check at least one agent, or remove the override (x) to allow every one")
			case args != "":
				return nil, fmt.Errorf("args are allowed for the checked agents: check at least one")
			}
			return nil, nil
		}
		names := make([]string, len(p.agents))
		for i, n := range p.agents {
			names[i] = authority.EscapeAgentText(n)
		}
		spec := cli.CapsLabel(p.caps) + "=agents:" + strings.Join(names, ",")
		if args != "" {
			spec += "+args:" + args
		}
		g, err := verb.ParseGrantCondition(spec)
		if err != nil {
			return nil, err
		}
		return &g, nil
	}
	return nil, nil
}

// runnerOpItem is a RUNNER:OP item, runnerOpParts its halves.
func runnerOpItem(runner, op string) string { return runner + ":" + op }

func runnerOpParts(item string) (runner, op string) {
	i := strings.LastIndex(item, ":")
	return item[:i], item[i+1:]
}

// toggleRunnerOp checks or unchecks item. Every operation (*) of a runner and
// a single one of the same runner replace each other: * covers the rest.
// A runner_view item is a runner alone and just goes on or off.
func (p *pickerOverride) toggleRunnerOp(item string) {
	if condKind(p.caps) == "shown" {
		if i := slices.Index(p.runnerOps, item); i >= 0 {
			p.runnerOps = slices.Delete(p.runnerOps, i, i+1)
		} else {
			p.runnerOps = append(p.runnerOps, item)
		}
		return
	}
	runner, op := runnerOpParts(item)
	var kept []string
	was := false
	for _, x := range p.runnerOps {
		r, o := runnerOpParts(x)
		switch {
		case x == item:
			was = true
		case r == runner && (op == authority.AnyOp || o == authority.AnyOp):
		default:
			kept = append(kept, x)
		}
	}
	if !was {
		kept = append(kept, item)
	}
	p.runnerOps = kept
}

// SetRunners hands the picker the runners its runner_maint and runner_view
// checklists show.
func (m *AuthorityPickerModel) SetRunners(rs []protocol.RunnerInfo) {
	m.runners = rs
	if m.open && m.mode != PickerModeParent {
		m.rebuildKeepCursor()
	}
}

// runnerOpRows is the checklist's items for one override: what each connected
// runner's machine offers (once per key: slots of one machine share it) and
// every operation, the same for any runner the scope reaches (*), and the
// checked items no connected runner accounts for.
func (m *AuthorityPickerModel) runnerOpRows(ov int, checked []string) []pickerRow {
	var rows []pickerRow
	listed := map[string]bool{}
	add := func(runner, name, op string) {
		item := runnerOpItem(runner, op)
		if listed[item] {
			return
		}
		listed[item] = true
		if op == authority.AnyOp {
			op = "every operation"
		}
		rows = append(rows, pickerRow{kind: rowOvRunner, ov: ov, idHex: item, label: name + ": " + op})
	}
	const anyName = "any runner the scope reaches"
	var names []string
	seenOp := map[string]bool{}
	keyName := map[string]string{}
	for _, r := range m.runners {
		if r.Key == ([32]byte{}) {
			continue
		}
		key := authority.RunnerKeyName(r.Key[:])
		keyName[key] = pickerRunnerName(r, key)
		add(key, keyName[key], authority.AnyOp)
		for _, op := range cli.RunnerMaintOps(r) {
			add(key, keyName[key], op)
			if !seenOp[op] {
				seenOp[op] = true
				names = append(names, op)
			}
		}
	}
	add(authority.AnyRunner, anyName, authority.AnyOp)
	for _, op := range names {
		add(authority.AnyRunner, anyName, op)
	}
	for _, item := range checked {
		runner, op := runnerOpParts(item)
		name := keyName[runner]
		switch {
		case runner == authority.AnyRunner:
			name = anyName
		case name == "":
			name = "not connected (" + runner[:8] + ")"
		}
		add(runner, name, op)
	}
	return rows
}

// shownRunnerRows is a runner_view override's checklist: each connected runner
// once per key, and the checked keys no connected runner accounts for.
func (m *AuthorityPickerModel) shownRunnerRows(ov int, checked []string) []pickerRow {
	var rows []pickerRow
	listed := map[string]bool{}
	add := func(key, name string) {
		if !listed[key] {
			listed[key] = true
			rows = append(rows, pickerRow{kind: rowOvRunner, ov: ov, idHex: key, label: name})
		}
	}
	for _, r := range m.runners {
		if r.Key == ([32]byte{}) {
			continue
		}
		key := authority.RunnerKeyName(r.Key[:])
		add(key, pickerRunnerName(r, key))
	}
	for _, key := range checked {
		add(key, "not connected ("+key[:8]+")")
	}
	return rows
}

// pickerRunnerName is a runner in a checklist: its enrollment label, or its
// host name without one, and its key's first 8 hex.
func pickerRunnerName(r protocol.RunnerInfo, key string) string {
	name := string(r.KeyLabel)
	if name == "" {
		name = string(r.Hostname)
	}
	return name + " (" + key[:8] + ")"
}

// agentRows is a condition checklist by name: offered, then the checked names
// nothing offers now.
func agentRows(ov int, offered, checked []string) []pickerRow {
	var rows []pickerRow
	listed := map[string]bool{}
	for _, n := range offered {
		if !listed[n] {
			listed[n] = true
			rows = append(rows, pickerRow{kind: rowOvAgent, ov: ov, idHex: n, label: n})
		}
	}
	for _, n := range checked {
		if !listed[n] {
			listed[n] = true
			rows = append(rows, pickerRow{kind: rowOvAgent, ov: ov, idHex: n, label: n + " (not offered by a connected runner)"})
		}
	}
	return rows
}

// agentsWarning is what ls would warn of on the grant as edited, "" for none.
func (m *AuthorityPickerModel) agentsWarning() string {
	ovs := m.Overrides()
	marked, err := verb.MarkGrantConditions(ovs, m.GrantConditions())
	if err != nil {
		return ""
	}
	w := cli.AgentsUnboundLabel(cli.AgentsUnbound(m.caps, m.scope(), marked))
	if w == "" {
		return ""
	}
	return "! " + w + " — held without an agents condition, so any agent can still be started through it"
}

// capSelectable is whether override ov may take bit: no other override holds
// it, and spawn stands alone — its override names no task and only carries its
// condition (agents-condition spec A7).
func (m *AuthorityPickerModel) capSelectable(ov int, bit protocol.Capability) bool {
	if m.claimedElsewhere(ov)&bit != 0 {
		return false
	}
	if ov < 0 || ov >= len(m.ovs) {
		return true
	}
	others := m.ovs[ov].caps &^ bit
	return others == 0 || (bit != protocol.Capability_Spawn && others&protocol.Capability_Spawn == 0)
}

// claimedElsewhere is every bit the other overrides hold, and in approve mode
// the bits the task's own overrides already narrow (the server refuses an
// approval's override meeting one).
func (m *AuthorityPickerModel) claimedElsewhere(ov int) protocol.Capability {
	c := m.approve.claimed
	for i := range m.ovs {
		if i != ov {
			c |= m.ovs[i].caps
		}
	}
	return c
}

// SetActionViews hands the picker the action list its checklists show.
func (m *AuthorityPickerModel) SetActionViews(v []cli.ActionView) {
	m.actionViews, m.actionErr = v, nil
	m.rebuildKeepCursor()
}

// SetActionViewsErr says the action list could not be read: the checklist
// then says so, rather than calling the condition's ids deleted.
func (m *AuthorityPickerModel) SetActionViewsErr(err error) {
	m.actionViews, m.actionErr = nil, err
	m.rebuildKeepCursor()
}

// AddOverride appends an empty override and puts the cursor on it.
func (m *AuthorityPickerModel) AddOverride() {
	m.ovs = append(m.ovs, pickerOverride{dirty: true, base: protocol.ScopeBase_Subtree, selected: map[string]bool{}})
	m.rebuildKeepCursor()
	for i, r := range m.rows {
		if r.kind == rowOvHead && r.ov == len(m.ovs)-1 {
			m.cursor = i
		}
	}
}

// RemoveOverride drops the override the cursor is in.
func (m *AuthorityPickerModel) RemoveOverride() {
	if len(m.rows) == 0 {
		return
	}
	r := m.rows[m.cursor]
	if !isOverrideRow(r.kind) || r.ov < 0 || r.ov >= len(m.ovs) {
		return
	}
	o := m.ovs[r.ov]
	if o.caps != 0 {
		m.removed = append(m.removed, cli.OverridesLabel([]protocol.ScopeOverride{o.wire()}))
	}
	m.ovs = append(m.ovs[:r.ov], m.ovs[r.ov+1:]...)
	m.rebuildKeepCursor()
}

// Removed names the overrides the operator removed, for the result line.
func (m *AuthorityPickerModel) Removed() []string { return m.removed }

// Problem is why the picker cannot be applied yet: a to: list that does not
// parse. "" when it can.
func (m *AuthorityPickerModel) Problem() string {
	for i := range m.ovs {
		if _, err := m.ovs[i].condition(); err != nil {
			return fmt.Sprintf("override %d: %v", i+1, err)
		}
	}
	return ""
}

func isOverrideRow(k pickerRowKind) bool {
	switch k {
	case rowOvHead, rowOvCap, rowOvBase, rowOvExcludeSelf, rowOvTask, rowOvAction, rowOvTo, rowOvRunner, rowOvAgent, rowOvArgs:
		return true
	}
	return false
}

// appendOverrides appends the overrides section: a heading, each override's
// rows, and the row that adds one.
func (m *AuthorityPickerModel) appendOverrides() {
	m.rows = append(m.rows, pickerRow{kind: rowSection, ov: -1,
		label: "— per-capability overrides: space toggles · x removes the override under the cursor —"})
	for i := range m.ovs {
		o := &m.ovs[i]
		m.rows = append(m.rows, pickerRow{kind: rowOvHead, ov: i})
		for _, c := range cli.CapsCatalog() {
			if c.Bit == 0 || protocol.Capability(c.Bit) == protocol.Capability_All {
				continue
			}
			// An approval's override narrows only bits it grants.
			if m.mode == PickerModeApprove && m.approve.bits&protocol.Capability(c.Bit) == 0 {
				continue
			}
			m.rows = append(m.rows, pickerRow{kind: rowOvCap, ov: i, label: c.Name, bit: protocol.Capability(c.Bit)})
		}
		// spawn names no task: its override has a condition and nothing else.
		spawn := o.caps == protocol.Capability_Spawn
		if !spawn {
			m.rows = append(m.rows, pickerRow{kind: rowOvBase, ov: i}, pickerRow{kind: rowOvExcludeSelf, ov: i,
				label: "exclude self (subtree→descendants; none→the empty set)"})
		}
		if !spawn && o.base != protocol.ScopeBase_Global {
			for _, t := range m.tasks {
				idHex := FormatTaskID(t.Id)
				if idHex == m.targetHex {
					continue
				}
				m.rows = append(m.rows, pickerRow{kind: rowOvTask, ov: i, idHex: idHex, label: idHex[:8] + " " + taskStatusStr(t.Status) + " " + taskAgentCell(t)})
			}
		}
		switch condKind(o.caps) {
		case "actions":
			known := map[string]string{}
			for _, v := range m.actionViews {
				known[v.ID] = v.Name
			}
			listed := map[string]bool{}
			for _, id := range o.actions {
				label := "deleted " + id[:8]
				if n, ok := known[id]; ok {
					label = n + " (" + id[:8] + ")"
				} else if m.actionErr != nil {
					label = id[:8] + " (action list unavailable)"
				}
				m.rows = append(m.rows, pickerRow{kind: rowOvAction, ov: i, idHex: id, label: label})
				listed[id] = true
			}
			for _, v := range m.actionViews {
				if !listed[v.ID] {
					m.rows = append(m.rows, pickerRow{kind: rowOvAction, ov: i, idHex: v.ID, label: v.Name + " (" + v.ID[:8] + ")"})
				}
			}
			switch {
			case m.actionErr != nil:
				m.rows = append(m.rows, pickerRow{kind: rowSection, ov: i, label: "  action list unavailable: " + m.actionErr.Error()})
			case len(m.actionViews) == 0 && len(o.actions) == 0:
				m.rows = append(m.rows, pickerRow{kind: rowSection, ov: -1, label: "  no actions — define one in Actions (M)"})
			}
		case "to":
			m.rows = append(m.rows, pickerRow{kind: rowOvTo, ov: i})
		case "runners":
			m.rows = append(m.rows, pickerRow{kind: rowSection, ov: -1,
				label: "  machines it may maintain: a named one is reached whatever the scope; none checked = no condition"})
			m.rows = append(m.rows, m.runnerOpRows(i, o.runnerOps)...)
		case "shown":
			m.rows = append(m.rows, pickerRow{kind: rowSection, ov: -1,
				label: "  runners it shows: only the checked ones; none checked = no condition, every runner"})
			m.rows = append(m.rows, m.shownRunnerRows(i, o.runnerOps)...)
		case "agents":
			label := "  agents it may start: only the checked ones; none checked = no condition, every agent"
			if spawn {
				label = "  agents it may start: only the checked ones (at least one)"
			}
			m.rows = append(m.rows, pickerRow{kind: rowSection, ov: -1, label: label})
			m.rows = append(m.rows, agentRows(i, uniqueAgentProfiles(m.runners), o.agents)...)
			m.rows = append(m.rows, pickerRow{kind: rowOvArgs, ov: i})
		case "stores":
			m.rows = append(m.rows, pickerRow{kind: rowSection, ov: -1,
				label: "  transcript stores it reads: only the checked ones; none checked = no condition, every store"})
			m.rows = append(m.rows, agentRows(i, transcriptproto.StoreKinds, o.agents)...)
		}
	}
	// A hint, not a toggle: adding grows the list, and space on every row in
	// turn must stay a walk that ends.
	m.rows = append(m.rows, pickerRow{kind: rowSection, ov: -1, label: "  o adds an override"})
}

// rebuildKeepCursor rebuilds the rows after an edit that changes which rows
// exist, leaving the cursor on the same row — found by what it is, not by
// index, since rows can appear above it (an action list arriving late) — or,
// when that row is gone, on the same index.
func (m *AuthorityPickerModel) rebuildKeepCursor() {
	at := m.cursor
	var was pickerRow
	had := at >= 0 && at < len(m.rows)
	if had {
		was = m.rows[at]
	}
	m.buildRows(m.tasks)
	if had {
		for i, r := range m.rows {
			if r.kind == was.kind && r.deleg == was.deleg && r.ov == was.ov && r.bit == was.bit &&
				r.idHex == was.idHex && r.label == was.label {
				m.cursor = i
				return
			}
		}
	}
	if at >= len(m.rows) {
		at = len(m.rows) - 1
	}
	if at < 0 {
		at = 0
	}
	m.cursor = at
}

// losesCondition is whether the row's condition cannot go with the bits next.
// It is never dropped for the operator: without it the same row grants more.
// Emptying the row leaves nothing to grant, so its condition goes with it.
func (p *pickerOverride) losesCondition(next protocol.Capability) bool {
	return next != 0 && condKind(p.caps) != condKind(next) && p.hasCondition()
}

// setCaps gives the row the bits next; the caller has asked losesCondition. A
// row of spawn alone names no task, and one that stops being that starts over
// at the default base.
func (p *pickerOverride) setCaps(next protocol.Capability) {
	was := p.caps
	p.caps = next
	if condKind(next) != condKind(was) {
		p.actions, p.to, p.runnerOps, p.agents, p.args = nil, "", nil, nil, ""
	}
	if spawn := protocol.Capability_Spawn; (was == spawn) != (next == spawn) {
		p.base, p.excludeSelf, p.selected = protocol.ScopeBase_None, false, map[string]bool{}
		if was == spawn {
			p.base = protocol.ScopeBase_Subtree
		}
	}
}

// allOverrideCaps is what A gives override ov: every bit its rows offer that
// no other override holds, without spawn where it could not stand beside the
// others; a row of spawn alone stays that. The new WebUI's [all] has the same
// rule (caps_model.js allChips).
func (m *AuthorityPickerModel) allOverrideCaps(ov int) protocol.Capability {
	const spawn = protocol.Capability_Spawn
	if m.ovs[ov].caps == spawn {
		return spawn
	}
	claimed := m.claimedElsewhere(ov)
	var free protocol.Capability
	for _, r := range m.rows {
		if r.kind == rowOvCap && r.ov == ov && claimed&r.bit == 0 {
			free |= r.bit
		}
	}
	if free&^spawn != 0 {
		free &^= spawn
	}
	return free
}

// setAllOverrideCaps is SetAllCaps on a row of override ov.
func (m *AuthorityPickerModel) setAllOverrideCaps(ov int, all bool) {
	if ov < 0 || ov >= len(m.ovs) {
		return
	}
	o := &m.ovs[ov]
	if o.unknown {
		m.refused = fmt.Sprintf("refused: override %d has a condition this client cannot read, so its capabilities are not edited here: x removes the override", ov+1)
		return
	}
	var next protocol.Capability
	if all {
		next = m.allOverrideCaps(ov)
	}
	if o.losesCondition(next) {
		m.refused = fmt.Sprintf("refused: override %d has a condition that not every capability can carry: put the others in another override (o), or clear the condition first", ov+1)
		return
	}
	switch {
	case next == 0 && all:
		m.note = fmt.Sprintf("override %d: other overrides hold every one", ov+1)
	case next == 0:
		m.note = fmt.Sprintf("override %d: none selected; apply drops it", ov+1)
	case next == protocol.Capability_Spawn:
		m.note = fmt.Sprintf("override %d: spawn only (it stands alone)", ov+1)
	default:
		m.note = fmt.Sprintf("override %d: %d selected, all it can hold", ov+1, bits.OnesCount64(uint64(next)))
	}
	if next == o.caps {
		return // untouched: it goes back exactly as it came
	}
	o.setCaps(next)
	o.dirty = true
	m.rebuildKeepCursor()
	// The edit can take the cursor's own row away (a condition's, spawn's
	// base); the row now at that index may belong to something else, which the
	// next A / N would then change.
	if r := m.rows[m.cursor]; isOverrideRow(r.kind) && r.ov == ov {
		return
	}
	for i, r := range m.rows {
		if r.kind == rowOvHead && r.ov == ov {
			m.cursor = i
		}
	}
}

// toggleOverride is Toggle on an override row.
func (m *AuthorityPickerModel) toggleOverride(r pickerRow) {
	if r.ov < 0 || r.ov >= len(m.ovs) {
		return
	}
	o := &m.ovs[r.ov]
	if o.unknown {
		return
	}
	switch r.kind {
	case rowOvCap:
		if !m.capSelectable(r.ov, r.bit) {
			return
		}
		next := o.caps ^ r.bit
		if o.losesCondition(next) {
			m.refused = fmt.Sprintf("refused: override %d has a condition that %s cannot carry: put %s in another override (o), or clear the condition first",
				r.ov+1, cli.CapsLabel(next), r.label)
			return
		}
		o.setCaps(next)
	case rowOvBase:
		switch o.base {
		case protocol.ScopeBase_Subtree:
			o.base = protocol.ScopeBase_None
		case protocol.ScopeBase_None:
			o.base = protocol.ScopeBase_Global
		default:
			o.base = protocol.ScopeBase_Subtree
		}
	case rowOvExcludeSelf:
		o.excludeSelf = !o.excludeSelf
	case rowOvTask:
		o.selected[r.idHex] = !o.selected[r.idHex]
	case rowOvAction:
		at := -1
		for i, id := range o.actions {
			if id == r.idHex {
				at = i
			}
		}
		if at >= 0 {
			o.actions = append(o.actions[:at], o.actions[at+1:]...)
		} else {
			o.actions = append(o.actions, r.idHex)
		}
	case rowOvRunner:
		o.toggleRunnerOp(r.idHex)
	case rowOvAgent:
		if i := slices.Index(o.agents, r.idHex); i >= 0 {
			o.agents = slices.Delete(o.agents, i, i+1)
		} else {
			o.agents = append(o.agents, r.idHex)
		}
	default:
		return
	}
	o.dirty = true
	m.rebuildKeepCursor()
}

// TypeText types ch into the to: list when the cursor is on its row,
// reporting whether it took it. There every printable rune is text — a host
// name has letters, which elsewhere in the picker are keys (j, k, x, o), and
// a port has digits, which elsewhere type a limit — so the caller offers
// runes here first; off that row nothing is taken.
func (m *AuthorityPickerModel) TypeText(ch rune) bool { return m.typeOnTo(ch, false) }

// typeOnTo edits the args: row (any printable ASCII but space; the parser says
// what does not fit) and the to: row: name and address characters ('.', '-', ':' and
// '[' ']' for IPv6, '/' for a range, '*' for every host or port), digits, and
// the ',' between items. Any other rune is swallowed, not a key.
func (m *AuthorityPickerModel) typeOnTo(ch rune, back bool) bool {
	if len(m.rows) == 0 {
		return false
	}
	r := m.rows[m.cursor]
	if (r.kind != rowOvTo && r.kind != rowOvArgs) || r.ov < 0 || r.ov >= len(m.ovs) {
		return false
	}
	o := &m.ovs[r.ov]
	if r.kind == rowOvArgs {
		switch {
		case o.unknown:
			return true
		case back:
			if o.args != "" {
				o.args = o.args[:len(o.args)-1]
			}
		case ch > ' ' && ch <= '~':
			o.args += string(ch)
		default:
			return true
		}
		o.dirty = true
		return true
	}
	switch {
	case o.unknown:
		return true
	case back:
		if o.to != "" {
			o.to = o.to[:len(o.to)-1]
		}
	case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9',
		strings.ContainsRune(".-,:/*[]", ch):
		o.to += string(ch)
	default:
		return true
	}
	o.dirty = true
	return true
}

// overrideLine renders an override row's checkbox and label.
func (m *AuthorityPickerModel) overrideLine(r pickerRow) string {
	if r.ov < 0 || r.ov >= len(m.ovs) {
		return "    " + r.label
	}
	o := &m.ovs[r.ov]
	box := func(on bool) string {
		if on {
			return "[x] "
		}
		return "[ ] "
	}
	switch r.kind {
	case rowOvHead:
		w := o.wire()
		head := fmt.Sprintf("override %d: caps=%s", r.ov+1, cli.CapsLabel(o.caps))
		if ov := cli.OverridesLabel([]protocol.ScopeOverride{w}); ov != "" {
			head = fmt.Sprintf("override %d: %s", r.ov+1, ov)
		}
		if c, err := o.condition(); err == nil && c != nil {
			if cw, err := authority.ConditionFromWire(*c); err == nil {
				head += " condition=" + cw.Label()
			}
		}
		if o.unknown {
			head += " condition=(unknown: reaches nothing; x removes it, --grant-condition sets one)"
		}
		return "    " + head
	case rowOvCap:
		return "  " + box(o.caps&r.bit == r.bit) + r.label
	case rowOvBase:
		bare := protocol.TaskScope{Base: o.base}
		bare.SetExcludeSelf(o.excludeSelf)
		return "      base: " + cli.ScopeLabel(bare)
	case rowOvExcludeSelf:
		return "  " + box(o.excludeSelf) + r.label
	case rowOvTask:
		return "  " + box(o.selected[r.idHex]) + r.label
	case rowOvAction:
		on := false
		for _, id := range o.actions {
			on = on || id == r.idHex
		}
		return "  " + box(on) + "action " + r.label
	case rowOvRunner:
		return "  " + box(slices.Contains(o.runnerOps, r.idHex)) + r.label
	case rowOvAgent:
		return "  " + box(slices.Contains(o.agents, r.idHex)) + r.label
	case rowOvArgs:
		return "      args: " + o.args + "▏ (the --agent-arg allowed, comma-separated; one sequence is ARG:ARG, so --model opus is --model:opus ; %XX for , : + % and space ; empty = none; ↑↓ to leave)"
	case rowOvTo:
		return "      to: " + o.to + "▏ (HOST:PORT, comma-separated; HOST = name, .domain, IP, [IPv6], ADDR/LEN or * ; PORT = P, P-Q or * ; empty = no condition; ↑↓ to leave)"
	}
	return "    " + r.label
}
