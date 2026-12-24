package authority

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Grant conditions (docs/superpowers/specs/2026-11-26-grant-conditions-and-bound-enrollment-design.md,
// C4-C7, C9, C14): a condition on a ScopeOverride bounds WHICH OBJECT inside a
// target the override's bits reach — which action exec_run or exec_host may run, which port
// a forward may use. Attenuation is containment (C5): a child's condition must
// be inside its granter's for the same bit.

// Limits on one request's body (C6).
const (
	MaxGrantConditions  = 8
	MaxConditionActions = 32
	MaxConditionSpans   = 8 // per host_port_set pair
	MaxConditionPairs   = 8
)

// PortSpan is one inclusive port range, Lo <= Hi.
type PortSpan struct{ Lo, Hi uint16 }

// everyPort is the span a pair holds for every port ("*" in the grammar).
var everyPort = PortSpan{0, 65535}

// HostPorts is one pair of a host_port_set: the ports Host may be used with.
// Host is a canonical host entry (CanonicalHostEntry) or AnyHost.
type HostPorts struct {
	Host  string
	Spans []PortSpan // sorted and merged; a normalised pair has at least one
}

// Condition is one override's condition. A *Condition is never mutated after
// it is built, so overrides copied by value may share one.
//
// Kind 0 is a condition whose body is unknown: a marker that arrived without a
// body, or a stored record whose kind this build does not know. It allows
// nothing and contains nothing (C7), so it can never read as unconditioned.
//
// Kind is action_set, host_port_set, runner_op_set, runner_set, agent_set,
// store_set or 0. port_range and host_set are wire
// and stored spellings only: NewCondition builds the host_port_set that admits
// the same objects (C14's amendment of 2026-12-22).
type Condition struct {
	Kind    protocol.ConditionKind
	Actions [][16]byte  // action_set: sorted, unique
	Pairs   []HostPorts // host_port_set: sorted by Host, one pair per host; none admits nothing
	Runners []RunnerOps // runner_op_set: sorted by Runner, one pair per runner; none admits nothing
	// RunnerSet is a runner_set's runners: sorted, unique; none shows nothing.
	RunnerSet []string
	// Agents and ArgSequences are an agent_set's (agent_set.go): the profile
	// names, and the arg sequences a start's args are made of. Both sorted and
	// unique; no agents admits no start.
	Agents       []string
	ArgSequences [][]string
	// Stores is a store_set's store kinds: sorted, unique; none reads nothing.
	Stores []string
}

// Object is what an object-aware gate asks a condition about.
type Object struct {
	Kind   protocol.ConditionKind
	Action [16]byte
	Port   uint16
	// Host is a canonical name or address (CanonicalCandidateHost), or "" for
	// a host text with no canonical form, which only an AnyHost pair admits.
	Host string
}

// HostPortObject is the object a host_port_set is asked about for the host
// text and port a forward or a dial candidate names.
func HostPortObject(host string, port uint16) Object {
	canon, err := CanonicalCandidateHost(host)
	if err != nil {
		canon = ""
	}
	return Object{Kind: protocol.ConditionKind_HostPortSet, Host: canon, Port: port}
}

// ApplicableBits is the mask a condition kind may be attached to (C9, C14).
// port_range and host_set keep the bits they had: a body in one of those
// spellings, from a client built before host_port_set, is held to its old rule.
func ApplicableBits(k protocol.ConditionKind) protocol.Capability {
	switch k {
	case protocol.ConditionKind_ActionSet:
		return ExecPlaceCaps
	case protocol.ConditionKind_PortRange:
		return ForwardPortCaps
	case protocol.ConditionKind_HostSet:
		return protocol.Capability_RunnerAdmin
	case protocol.ConditionKind_HostPortSet:
		return ForwardPortCaps | protocol.Capability_RunnerAdmin
	case protocol.ConditionKind_RunnerOpSet:
		return protocol.Capability_RunnerMaint
	case protocol.ConditionKind_RunnerSet:
		return protocol.Capability_RunnerView
	case protocol.ConditionKind_AgentSet:
		return AgentStartCaps
	case protocol.ConditionKind_StoreSet:
		return protocol.Capability_TranscriptRead
	}
	return protocol.Capability_None
}

// NewCondition normalises an action_set, or a condition in one of the two
// spellings host_port_set replaced: port_range becomes the pair (AnyHost,
// spans), and host_set one pair per entry carrying its spans (every port when
// it has none). The result admits exactly what the old kind admitted; its Kind
// is host_port_set. A host_port_set itself is built by NewHostPortCondition.
func NewCondition(kind protocol.ConditionKind, actions [][16]byte, spans []PortSpan, hosts []string) (*Condition, error) {
	if kind != protocol.ConditionKind_HostSet && len(hosts) != 0 {
		return nil, fmt.Errorf("a %s condition carries host names", kind)
	}
	if kind == protocol.ConditionKind_ActionSet {
		if len(spans) != 0 {
			return nil, fmt.Errorf("an action_set condition carries port spans")
		}
		c := &Condition{Kind: kind, Actions: normalizeActions(actions)}
		if err := c.check(); err != nil {
			return nil, err
		}
		return c, nil
	}
	if kind != protocol.ConditionKind_PortRange && kind != protocol.ConditionKind_HostSet {
		return nil, fmt.Errorf("unknown condition kind %d", kind)
	}
	if len(actions) != 0 {
		return nil, fmt.Errorf("a %s condition carries action ids", kind)
	}
	for _, s := range spans {
		if s.Lo > s.Hi {
			return nil, fmt.Errorf("port span %d-%d: low end above high end", s.Lo, s.Hi)
		}
	}
	merged := mergeSpans(spans)
	if len(merged) > MaxConditionSpans {
		return nil, fmt.Errorf("%s names %d port spans; at most %d", kind, len(merged), MaxConditionSpans)
	}
	c := &Condition{Kind: protocol.ConditionKind_HostPortSet}
	if kind == protocol.ConditionKind_PortRange {
		// No spans admits nothing, as no pairs does.
		if len(merged) > 0 {
			c.Pairs = []HostPorts{{Host: AnyHost, Spans: merged}}
		}
		return c, nil
	}
	var entries []string
	for _, h := range hosts {
		e, err := CanonicalHostEntry(h)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	entries = normalizeHosts(entries)
	if len(entries) > MaxConditionHosts {
		return nil, fmt.Errorf("host_set names %d hosts; at most %d", len(entries), MaxConditionHosts)
	}
	if len(merged) == 0 {
		merged = []PortSpan{everyPort} // host_set: no spans = every port
	}
	for _, e := range entries {
		c.Pairs = append(c.Pairs, HostPorts{Host: e, Spans: append([]PortSpan(nil), merged...)})
	}
	return c, nil
}

// NewHostPortCondition normalises a host_port_set: each host canonical
// (CanonicalHostPortEntry), the spans of one host merged into one pair, pairs
// sorted by host. A pair with no spans admits nothing and is dropped; no
// pairs admits nothing. It refuses a backwards span and a list over its limit.
func NewHostPortCondition(pairs []HostPorts) (*Condition, error) {
	canon := make([]HostPorts, 0, len(pairs))
	for _, p := range pairs {
		h, err := CanonicalHostPortEntry(p.Host)
		if err != nil {
			return nil, err
		}
		for _, s := range p.Spans {
			if s.Lo > s.Hi {
				return nil, fmt.Errorf("port span %d-%d: low end above high end", s.Lo, s.Hi)
			}
		}
		canon = append(canon, HostPorts{Host: h, Spans: p.Spans})
	}
	c := &Condition{Kind: protocol.ConditionKind_HostPortSet, Pairs: normalizePairs(canon)}
	if err := c.check(); err != nil {
		return nil, err
	}
	return c, nil
}

// normalizePairs merges the spans of equal hosts into one pair each, drops a
// pair left with no span, and sorts by host.
func normalizePairs(in []HostPorts) []HostPorts {
	byHost := map[string][]PortSpan{}
	for _, p := range in {
		byHost[p.Host] = append(byHost[p.Host], p.Spans...)
	}
	var out []HostPorts
	for h, s := range byHost {
		if m := mergeSpans(s); len(m) > 0 {
			out = append(out, HostPorts{Host: h, Spans: m})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}

// check is the per-condition half of Validate: a known kind and the limits.
// Kind 0 passes: it is a state (body unknown), not something a writer sent.
func (c *Condition) check() error {
	switch c.Kind {
	case 0:
		return nil
	case protocol.ConditionKind_ActionSet:
		if len(c.Actions) > MaxConditionActions {
			return fmt.Errorf("action_set names %d actions; at most %d", len(c.Actions), MaxConditionActions)
		}
	case protocol.ConditionKind_HostPortSet:
		if len(c.Pairs) > MaxConditionPairs {
			return fmt.Errorf("host_port_set names %d hosts; at most %d", len(c.Pairs), MaxConditionPairs)
		}
		for _, p := range c.Pairs {
			if canon, err := CanonicalHostPortEntry(p.Host); err != nil || canon != p.Host {
				return fmt.Errorf("host_port_set host %q is not in canonical form", p.Host)
			}
			if len(p.Spans) > MaxConditionSpans {
				return fmt.Errorf("host_port_set names %d port spans for %s; at most %d", len(p.Spans), p.Host, MaxConditionSpans)
			}
			for _, s := range p.Spans {
				if s.Lo > s.Hi {
					return fmt.Errorf("port span %d-%d: low end above high end", s.Lo, s.Hi)
				}
			}
		}
	case protocol.ConditionKind_RunnerOpSet:
		return checkRunnerOps(c.Runners)
	case protocol.ConditionKind_RunnerSet:
		return checkRunnerSet(c.RunnerSet)
	case protocol.ConditionKind_AgentSet:
		return checkAgentSet(c.Agents, c.ArgSequences)
	case protocol.ConditionKind_StoreSet:
		_, err := checkAgentNames("store_set", c.Stores)
		return err
	default:
		return fmt.Errorf("unknown condition kind %d", c.Kind)
	}
	return nil
}

func normalizeActions(in [][16]byte) [][16]byte {
	if len(in) == 0 {
		return nil
	}
	out := append([][16]byte(nil), in...)
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i][:], out[j][:]) < 0 })
	w := 1
	for i := 1; i < len(out); i++ {
		if out[i] != out[w-1] {
			out[w] = out[i]
			w++
		}
	}
	return out[:w]
}

func normalizeHosts(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Strings(out)
	w := 1
	for i := 1; i < len(out); i++ {
		if out[i] != out[w-1] {
			out[w] = out[i]
			w++
		}
	}
	return out[:w]
}

func mergeSpans(in []PortSpan) []PortSpan {
	if len(in) == 0 {
		return nil
	}
	s := append([]PortSpan(nil), in...)
	sort.Slice(s, func(i, j int) bool { return s[i].Lo < s[j].Lo })
	out := []PortSpan{s[0]}
	for _, x := range s[1:] {
		last := &out[len(out)-1]
		if uint32(x.Lo) <= uint32(last.Hi)+1 {
			if x.Hi > last.Hi {
				last.Hi = x.Hi
			}
			continue
		}
		out = append(out, x)
	}
	return out
}

// spansHold reports whether one of spans holds port.
func spansHold(spans []PortSpan, port uint16) bool {
	for _, s := range spans {
		if s.Lo <= port && port <= s.Hi {
			return true
		}
	}
	return false
}

// spansInside reports whether every span of d lies inside one span of c. c is
// merged, so a span is inside c only if it is inside one of its spans.
func spansInside(c, d []PortSpan) bool {
	for _, x := range d {
		in := false
		for _, s := range c {
			if s.Lo <= x.Lo && x.Hi <= s.Hi {
				in = true
				break
			}
		}
		if !in {
			return false
		}
	}
	return true
}

// spansOverlap is the ports both lists hold, merged.
func spansOverlap(c, d []PortSpan) []PortSpan {
	var out []PortSpan
	for _, x := range c {
		for _, y := range d {
			lo, hi := max(x.Lo, y.Lo), min(x.Hi, y.Hi)
			if lo <= hi {
				out = append(out, PortSpan{lo, hi})
			}
		}
	}
	return mergeSpans(out)
}

// Allows reports whether the condition admits o. A nil condition is
// unconditioned and admits everything; kind 0 admits nothing. A runner_op_set
// is not asked here: what it admits depends on the scope beside it
// (gate.MaintReach). A runner_set is asked through AdmitsRunner, an agent_set
// through RefuseStart and a store_set through ReadableStores.
func (c *Condition) Allows(o Object) bool {
	if c == nil {
		return true
	}
	if c.Kind == 0 || c.Kind != o.Kind {
		return false
	}
	switch c.Kind {
	case protocol.ConditionKind_ActionSet:
		for _, a := range c.Actions {
			if a == o.Action {
				return true
			}
		}
	case protocol.ConditionKind_HostPortSet:
		for _, p := range c.Pairs {
			if hostEntryAdmits(p.Host, o.Host) && spansHold(p.Spans, o.Port) {
				return true
			}
		}
	}
	return false
}

// Contains reports whether every object d admits, c admits too. nil (no
// condition) contains everything and is contained only by nil; kind 0
// contains nothing and is contained only by nil.
//
// For a host_port_set a pair of d is contained when its spans lie inside the
// merged spans of the pairs of c whose host contains its host. Two hosts
// either nest or share nothing, so this is exact except where several address
// ranges of c together cover a wider range of d that none of them contains:
// that is answered false, which refuses a grant and never widens one.
func (c *Condition) Contains(d *Condition) bool {
	if c == nil {
		return true
	}
	if d == nil || c.Kind == 0 || d.Kind == 0 || c.Kind != d.Kind {
		return false
	}
	switch c.Kind {
	case protocol.ConditionKind_ActionSet:
		for _, a := range d.Actions {
			if !c.Allows(Object{Kind: c.Kind, Action: a}) {
				return false
			}
		}
		return true
	case protocol.ConditionKind_HostPortSet:
		for _, x := range d.Pairs {
			var cover []PortSpan
			for _, e := range c.Pairs {
				if hostEntryContains(e.Host, x.Host) {
					cover = append(cover, e.Spans...)
				}
			}
			if !spansInside(mergeSpans(cover), x.Spans) {
				return false
			}
		}
		return true
	case protocol.ConditionKind_RunnerOpSet:
		return c.containsRunnerOps(d)
	case protocol.ConditionKind_RunnerSet:
		for _, n := range d.RunnerSet {
			if !c.AdmitsRunner(n) {
				return false
			}
		}
		return true
	case protocol.ConditionKind_AgentSet:
		return c.containsAgents(d)
	case protocol.ConditionKind_StoreSet:
		return len(meetNames(d.Stores, c.Stores)) == len(d.Stores)
	}
	return false
}

// Intersect is the condition admitting what both admit. nil is the identity.
// Kind 0, or two different kinds, give kind 0 (admits nothing); an empty
// overlap keeps the kind with no members, which also admits nothing.
func (c *Condition) Intersect(d *Condition) *Condition {
	if c == nil {
		return d.Clone()
	}
	if d == nil {
		return c.Clone()
	}
	if c.Kind == 0 || d.Kind == 0 || c.Kind != d.Kind {
		return &Condition{}
	}
	out := &Condition{Kind: c.Kind}
	switch c.Kind {
	case protocol.ConditionKind_RunnerOpSet:
		return meetRunnerOps(c, true, d, true)
	case protocol.ConditionKind_AgentSet:
		return meetAgents(c, d)
	case protocol.ConditionKind_StoreSet:
		out.Stores = meetNames(c.Stores, d.Stores)
	case protocol.ConditionKind_RunnerSet:
		for _, n := range c.RunnerSet {
			if d.AdmitsRunner(n) {
				out.RunnerSet = append(out.RunnerSet, n)
			}
		}
	case protocol.ConditionKind_ActionSet:
		for _, a := range c.Actions {
			if d.Allows(Object{Kind: c.Kind, Action: a}) {
				out.Actions = append(out.Actions, a)
			}
		}
	case protocol.ConditionKind_HostPortSet:
		// Two hosts nest or share nothing: a pair of each side meets in the
		// narrower host, on the ports both hold.
		var meet []HostPorts
		for _, x := range c.Pairs {
			for _, y := range d.Pairs {
				var host string
				switch {
				case hostEntryContains(y.Host, x.Host):
					host = x.Host
				case hostEntryContains(x.Host, y.Host):
					host = y.Host
				default:
					continue
				}
				meet = append(meet, HostPorts{Host: host, Spans: spansOverlap(x.Spans, y.Spans)})
			}
		}
		out.Pairs = normalizePairs(meet)
	}
	return out
}

// Clone returns a copy that shares no slice with c.
func (c *Condition) Clone() *Condition {
	if c == nil {
		return nil
	}
	out := &Condition{Kind: c.Kind, Actions: append([][16]byte(nil), c.Actions...), RunnerSet: append([]string(nil), c.RunnerSet...),
		Agents: append([]string(nil), c.Agents...), Stores: append([]string(nil), c.Stores...)}
	for _, s := range c.ArgSequences {
		out.ArgSequences = append(out.ArgSequences, append([]string(nil), s...))
	}
	for _, p := range c.Pairs {
		out.Pairs = append(out.Pairs, HostPorts{Host: p.Host, Spans: append([]PortSpan(nil), p.Spans...)})
	}
	for _, p := range c.Runners {
		out.Runners = append(out.Runners, RunnerOps{Runner: p.Runner, Ops: append([]string(nil), p.Ops...)})
	}
	return out
}

// Equal reports whether the two are the same normalised condition. Two
// host_port_sets that admit the same objects through different pairs (a pair
// another pair already covers) are not equal.
func (c *Condition) Equal(d *Condition) bool { return c.key() == d.key() }

// key is a canonical string for grouping and comparing; "" for nil.
func (c *Condition) key() string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(strconv.Itoa(int(c.Kind)))
	for _, a := range c.Actions {
		b.WriteString(":" + hex.EncodeToString(a[:]))
	}
	for _, p := range c.Pairs {
		b.WriteString(";" + p.Host)
		for _, s := range p.Spans {
			fmt.Fprintf(&b, ":%d-%d", s.Lo, s.Hi)
		}
	}
	for _, p := range c.Runners {
		b.WriteString(";" + p.Runner + ":" + strings.Join(p.Ops, ":"))
	}
	for _, n := range c.RunnerSet {
		b.WriteString(";" + n)
	}
	// Escaped, so no separator occurs inside a name or an arg.
	switch c.Kind {
	case protocol.ConditionKind_AgentSet:
		b.WriteString(";" + agentSetText(c.Agents, c.ArgSequences))
	case protocol.ConditionKind_StoreSet:
		b.WriteString(";" + agentNamesText(c.Stores))
	}
	return b.String()
}

// Label renders the condition for display, in a spelling --grant-condition
// reads back: "actions:<hex>,…"; for a host_port_set the shortest of
// "ports:8000-8100,9000" (every host), "hosts:a,.b[+ports:…]" (no AnyHost pair
// and the same ports for every host) and Spec's "to:…"; for a runner_op_set
// and a runner_set "runners:…" with each key cut to 16 hex; "(condition unknown)"
// for kind 0. The two short forms hold no character a shell acts on; "to:"
// can hold '*' and '[' ']', which an unquoted shell word globs.
func (c *Condition) Label() string {
	if c == nil {
		return ""
	}
	if c.Kind == protocol.ConditionKind_HostPortSet {
		if short, ok := c.shorthand(); ok {
			return short
		}
	}
	if c.Kind == protocol.ConditionKind_RunnerOpSet {
		return runnerOpsText(c.Runners, true)
	}
	if c.Kind == protocol.ConditionKind_RunnerSet {
		return runnerSetText(c.RunnerSet, true)
	}
	return c.Spec()
}

// shorthand is the ports: or hosts: spelling of a host_port_set that has one.
func (c *Condition) shorthand() (string, bool) {
	if len(c.Pairs) == 0 {
		return "", false
	}
	spans := c.Pairs[0].Spans
	every := len(spans) == 1 && spans[0] == everyPort
	for _, s := range spans {
		// Port 0 is written only as part of "*", which the short forms lack.
		if s.Lo == 0 && !every {
			return "", false
		}
	}
	if len(c.Pairs) == 1 && c.Pairs[0].Host == AnyHost {
		if every {
			return "", false
		}
		return "ports:" + spansText(spans), true
	}
	hosts := make([]string, 0, len(c.Pairs))
	for _, p := range c.Pairs {
		if p.Host == AnyHost || !slices.Equal(p.Spans, spans) {
			return "", false
		}
		hosts = append(hosts, p.Host)
	}
	out := "hosts:" + strings.Join(hosts, ",")
	if !every {
		// '+', not ';': the label is pasted back into shells, where an
		// unquoted ';' would end the command and grant every port.
		out += "+ports:" + spansText(spans)
	}
	return out, true
}

// Spec renders the condition in its one full spelling, which forms load:
// for a host_port_set "to:HOST:SPAN,…", one item per host and span, an
// address or range holding ':' in brackets, every port as "*"; for a
// runner_op_set "runners:KEY:OP,…" and a runner_set "runners:KEY,…", with
// whole keys. Other kinds as Label ("agents:…" for an agent_set and a
// store_set).
func (c *Condition) Spec() string {
	if c == nil {
		return ""
	}
	switch c.Kind {
	case protocol.ConditionKind_ActionSet:
		parts := make([]string, 0, len(c.Actions))
		for _, a := range c.Actions {
			parts = append(parts, hex.EncodeToString(a[:]))
		}
		return "actions:" + strings.Join(parts, ",")
	case protocol.ConditionKind_HostPortSet:
		var items []string
		for _, p := range c.Pairs {
			host := p.Host
			if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
			for _, s := range p.Spans {
				items = append(items, host+":"+spanText(s))
			}
		}
		return "to:" + strings.Join(items, ",")
	case protocol.ConditionKind_RunnerOpSet:
		return runnerOpsText(c.Runners, false)
	case protocol.ConditionKind_RunnerSet:
		return runnerSetText(c.RunnerSet, false)
	case protocol.ConditionKind_AgentSet:
		return agentSetText(c.Agents, c.ArgSequences)
	case protocol.ConditionKind_StoreSet:
		return agentNamesText(c.Stores)
	}
	return "(condition unknown)"
}

// spanText is one span as the grammar writes it: P, P-Q, or "*" for every port.
func spanText(s PortSpan) string {
	switch {
	case s == everyPort:
		return "*"
	case s.Lo == s.Hi:
		return strconv.Itoa(int(s.Lo))
	}
	return fmt.Sprintf("%d-%d", s.Lo, s.Hi)
}

func spansText(spans []PortSpan) string {
	parts := make([]string, 0, len(spans))
	for _, s := range spans {
		parts = append(parts, spanText(s))
	}
	return strings.Join(parts, ",")
}

// CondFor is the condition on the override covering bit, or nil. The base
// clause carries none: a condition attaches to an override only.
func (s Scope) CondFor(bit protocol.Capability) *Condition {
	for _, o := range s.Overrides {
		if o.Caps&bit != 0 {
			return o.Cond
		}
	}
	return nil
}

// NamesAction reports whether any action_set condition in s lists id: s's
// holder is then one of the action's holders (C11), whose runs an edit of it
// changes.
func (s Scope) NamesAction(id [16]byte) bool {
	for _, o := range s.Overrides {
		if o.Cond == nil || o.Cond.Kind != protocol.ConditionKind_ActionSet {
			continue
		}
		for _, a := range o.Cond.Actions {
			if a == id {
				return true
			}
		}
	}
	return false
}

// validateCond is Validate's check of one override's condition.
func validateCond(o ScopeOverride) error {
	if o.Cond == nil {
		return nil
	}
	if err := o.Cond.check(); err != nil {
		return fmt.Errorf("condition on %s: %w", CapsLabel(o.Caps), err)
	}
	if o.Cond.Kind != 0 {
		if extra := o.Caps &^ ApplicableBits(o.Cond.Kind); extra != 0 {
			return fmt.Errorf("a %s condition does not apply to %s", o.Cond.Kind, CapsLabel(extra))
		}
	}
	return nil
}

// WiderConditionError is a child condition not contained in the granter's
// for the same bit (C5).
type WiderConditionError struct{ Caps protocol.Capability }

func (e *WiderConditionError) Error() string {
	return "the condition on " + CapsLabel(e.Caps) + " is wider than yours"
}

// widerPrefix marks Attenuate's offender string for a wider condition.
const widerPrefix = "wider condition: "

// applyConds rewrites s so that every exercised bit carries final(bit, the
// condition its entry carries now). An entry whose bits come out with
// different conditions is split by condition; a base-clause bit that comes
// out conditioned moves into an override with the base clause's rank,
// exclude_self and ids, since a condition attaches to an override only.
// Bits not exercised keep their entry's condition. A refusal from final
// returns the refused bit.
func applyConds(s Scope, exercised protocol.Capability, final func(bit protocol.Capability, cur *Condition) (*Condition, bool)) (Scope, protocol.Capability, bool) {
	type group struct {
		mask protocol.Capability
		cond *Condition
	}
	var refused protocol.Capability
	regroup := func(bits protocol.Capability, cur *Condition, keepNil bool) []group {
		var gs []group
		idx := map[string]int{}
		for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
			if bits&bit == 0 {
				continue
			}
			c := cur
			if exercised&bit != 0 {
				var ok bool
				if c, ok = final(bit, cur); !ok {
					refused = bit
					return nil
				}
			}
			if c == nil && !keepNil {
				continue
			}
			k := c.key()
			if i, ok := idx[k]; ok {
				gs[i].mask |= bit
				continue
			}
			idx[k] = len(gs)
			gs = append(gs, group{bit, c})
		}
		return gs
	}

	out := s
	out.Overrides = nil
	var overridden protocol.Capability
	for _, o := range s.Overrides {
		overridden |= o.Caps
		gs := regroup(o.Caps, o.Cond, true)
		if refused != 0 {
			return Scope{}, refused, false
		}
		for _, g := range gs {
			p := o
			p.Caps, p.Cond = g.mask, g.cond
			p.IDs = append([]string(nil), o.IDs...)
			out.Overrides = append(out.Overrides, p)
		}
	}
	gs := regroup(exercised&^overridden&^protocol.Capability_Spawn, nil, false)
	if exercised&^overridden&protocol.Capability_Spawn != 0 && refused == 0 {
		// A spawn override carries only its condition, in the one form
		// Validate accepts.
		c, ok := final(protocol.Capability_Spawn, nil)
		if !ok {
			refused = protocol.Capability_Spawn
		} else if c != nil {
			out.Overrides = append(out.Overrides, ScopeOverride{Caps: protocol.Capability_Spawn, Base: protocol.ScopeBase_None, Cond: c})
		}
	}
	if refused != 0 {
		return Scope{}, refused, false
	}
	for _, g := range gs {
		out.Overrides = append(out.Overrides, ScopeOverride{
			Caps: g.mask, Base: s.Base, ExcludeSelf: s.ExcludeSelf,
			IDs: append([]string(nil), s.IDs...), Cond: g.cond,
		})
	}
	return out, 0, true
}

// ConditionsFromWire attaches a request's bodies to the overrides
// ScopeFromWire marked (Cond kind 0). It refuses, whole: more than
// MaxGrantConditions bodies; a body whose mask is not exactly one marked
// override's; two bodies for one override; a runner entry resolve does
// not turn into a key; a body that does not normalise or
// whose kind does not apply to its bits; and a marked override left without a
// body (C6). A refused scope must not be used. resolve finds the runner key a
// label or key prefix names; a caller reading a grant the server already
// stored, which holds whole keys only, passes nil.
func ConditionsFromWire(body protocol.GrantConditions, s *Scope, resolve RunnerNamer) error {
	if len(body.Conditions) > MaxGrantConditions {
		return fmt.Errorf("%d grant conditions; at most %d", len(body.Conditions), MaxGrantConditions)
	}
	for _, w := range body.Conditions {
		i := -1
		for j, o := range s.Overrides {
			if o.Caps == w.Caps {
				i = j
				break
			}
		}
		if i < 0 || s.Overrides[i].Cond == nil {
			return fmt.Errorf("a grant condition names %s, which is not a conditioned --scope-for override", CapsLabel(w.Caps))
		}
		if s.Overrides[i].Cond.Kind != 0 {
			return fmt.Errorf("two grant conditions name %s", CapsLabel(w.Caps))
		}
		c, err := ConditionFromWire(w)
		if err != nil {
			return err
		}
		if resolve != nil {
			if c, err = c.ResolveRunners(resolve); err != nil {
				return fmt.Errorf("grant condition on %s: %w", CapsLabel(w.Caps), err)
			}
		}
		s.Overrides[i].Cond = c
	}
	for _, o := range s.Overrides {
		if o.Cond != nil && o.Cond.Kind == 0 {
			return fmt.Errorf("the override for %s is marked conditioned but no condition body names it", CapsLabel(o.Caps))
		}
	}
	return nil
}

// ConditionFromWire normalises one body and checks that its kind applies to
// every bit of its mask (C9). A port_range or host_set body is read as the
// host_port_set admitting the same objects, under the bits its own kind
// applies to.
func ConditionFromWire(w protocol.GrantCondition) (*Condition, error) {
	var c *Condition
	var err error
	if h := w.HostPortSet(); h != nil {
		pairs := make([]HostPorts, 0, len(h.Pairs))
		for _, p := range h.Pairs {
			hp := HostPorts{Host: string(p.Host.Bytes)}
			for _, sp := range p.Spans {
				hp.Spans = append(hp.Spans, PortSpan{sp.Lo, sp.Hi})
			}
			pairs = append(pairs, hp)
		}
		c, err = NewHostPortCondition(pairs)
	} else if ro := w.RunnerOpSet(); ro != nil {
		pairs := make([]RunnerOps, 0, len(ro.Pairs))
		for _, p := range ro.Pairs {
			x := RunnerOps{Runner: string(p.Runner.Bytes)}
			for _, op := range p.Ops {
				x.Ops = append(x.Ops, string(op.Name))
			}
			pairs = append(pairs, x)
		}
		c, err = NewRunnerOpCondition(pairs)
	} else if rs := w.RunnerSet(); rs != nil {
		names := make([]string, 0, len(rs.Runners))
		for _, n := range rs.Runners {
			names = append(names, string(n.Bytes))
		}
		c, err = NewRunnerSetCondition(names)
	} else if as := w.AgentSet(); as != nil {
		c, err = agentSetFromWire(as)
	} else if ss := w.StoreSet(); ss != nil {
		c, err = NewStoreSetCondition(agentNamesFromWire(ss.Stores))
	} else {
		var acts [][16]byte
		var spans []PortSpan
		var hosts []string
		if a := w.ActionSet(); a != nil {
			for _, id := range a.Actions {
				acts = append(acts, id.Id)
			}
		}
		if p := w.PortRange(); p != nil {
			for _, sp := range p.Spans {
				spans = append(spans, PortSpan{sp.Lo, sp.Hi})
			}
		}
		if h := w.HostSet(); h != nil {
			for _, e := range h.Entries {
				hosts = append(hosts, string(e.Bytes))
			}
			for _, sp := range h.Spans {
				spans = append(spans, PortSpan{sp.Lo, sp.Hi})
			}
		}
		c, err = NewCondition(w.Kind, acts, spans, hosts)
	}
	if err != nil {
		return nil, fmt.Errorf("grant condition on %s: %w", CapsLabel(w.Caps), err)
	}
	if extra := w.Caps &^ ApplicableBits(w.Kind); extra != 0 {
		return nil, fmt.Errorf("a %s condition does not apply to %s", w.Kind, CapsLabel(extra))
	}
	return c, nil
}

// ConditionsToWire is the bodies of s's conditioned overrides, for the
// streamed reads (TaskInfo, ScheduleDetail) and for a client's request. A kind
// 0 condition has no body to send: its override's marker alone says
// "conditioned, body unknown".
func (s Scope) ConditionsToWire() []protocol.GrantCondition {
	var out []protocol.GrantCondition
	for _, o := range s.Overrides {
		if o.Cond == nil || o.Cond.Kind == 0 {
			continue
		}
		out = append(out, o.Cond.ToWire(o.Caps))
	}
	return out
}

// ToWire encodes c as the body of the override whose mask is caps.
func (c *Condition) ToWire(caps protocol.Capability) protocol.GrantCondition {
	w := protocol.GrantCondition{Caps: caps, Kind: c.Kind}
	switch c.Kind {
	case protocol.ConditionKind_ActionSet:
		var a protocol.ActionSetCondition
		ids := make([]protocol.ActionID, 0, len(c.Actions))
		for _, id := range c.Actions {
			ids = append(ids, protocol.ActionID{Id: id})
		}
		a.SetActions(ids)
		w.SetActionSet(a)
	case protocol.ConditionKind_HostPortSet:
		var h protocol.HostPortSetCondition
		pairs := make([]protocol.HostPorts, len(c.Pairs))
		for i, p := range c.Pairs {
			pairs[i].Host.SetBytes([]byte(p.Host))
			spans := make([]protocol.PortSpan, 0, len(p.Spans))
			for _, s := range p.Spans {
				spans = append(spans, protocol.PortSpan{Lo: s.Lo, Hi: s.Hi})
			}
			pairs[i].SetSpans(spans)
		}
		h.SetPairs(pairs)
		w.SetHostPortSet(h)
	case protocol.ConditionKind_RunnerOpSet:
		var r protocol.RunnerOpSetCondition
		pairs := make([]protocol.RunnerOps, len(c.Runners))
		for i, p := range c.Runners {
			pairs[i].Runner.SetBytes([]byte(p.Runner))
			ops := make([]protocol.MaintenanceName, len(p.Ops))
			for j, op := range p.Ops {
				ops[j].SetName([]byte(op))
			}
			pairs[i].SetOps(ops)
		}
		r.SetPairs(pairs)
		w.SetRunnerOpSet(r)
	case protocol.ConditionKind_RunnerSet:
		var r protocol.RunnerSetCondition
		names := make([]protocol.RunnerEntryName, len(c.RunnerSet))
		for i, n := range c.RunnerSet {
			names[i].SetBytes([]byte(n))
		}
		r.SetRunners(names)
		w.SetRunnerSet(r)
	case protocol.ConditionKind_AgentSet:
		w.SetAgentSet(agentSetToWire(c))
	case protocol.ConditionKind_StoreSet:
		w.SetStoreSet(StoreSetToWire(c.Stores))
	}
	return w
}

// capsFromLabel inverts CapsLabel, for the offender string Attenuate returns.
func capsFromLabel(label string) protocol.Capability {
	var m protocol.Capability
	for _, part := range strings.Split(label, ",") {
		for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
			if bit.String() == part {
				m |= bit
			}
		}
	}
	return m
}
