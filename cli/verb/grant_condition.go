package verb

import (
	"encoding/hex"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Grant conditions (docs/superpowers/specs/2026-11-26-grant-conditions-and-bound-enrollment-design.md,
// C4-C7, C9, C14 and its amendment of 2026-12-22): a condition bounds which
// object inside a target an override's bits reach. It attaches to one
// --scope-for override, the one whose capability list is exactly the
// condition's.
//
//	--grant-condition CAPS=actions:<32 hex>[,…]             exec_run, exec_host (server-defined actions)
//	--grant-condition CAPS=to:<host>:<p>[-<q>|*][,<host>:…]   forward_local, forward_local_host (the host and port the runner dials),
//	                                                        forward_remote, forward_remote_host (the address and port the runner binds),
//	                                                        runner_admin (dial-record candidates)
//	--grant-condition CAPS=runners:<runner>:<op>[,…]          runner_maint (a runner's machine and the operation on it)
//	--grant-condition runner_view=runners:<runner>[,…]        runner_view (the runners it shows; no operation)
//	--grant-condition CAPS=agents:<name>[,…][+args:<arg>[:<arg>…][,…]]
//	                                                        spawn (on --scope-for spawn=none), resume, resume_exact:
//	                                                        the agent profiles it starts, and the arg sequences it may pass
//	--grant-condition transcript_read=agents:<store>[,…]    transcript_read (the transcript stores it reads)
//
// <host> is a name, .domain, an address, a range ADDR/LEN (one holding ':' in
// brackets) or * for every host. Two shorter spellings write the same kind:
//
//	CAPS=ports:<p>[-<q>][,…]                 = to:*:<p>[-<q>],…
//	CAPS=hosts:<host>[,…][+ports:<p>[-<q>][,…]]  = to:<host>:<each span> for each host (every port without +ports:)
//
// <runner> is a key (64 hex), its first 8-63 hex, its enrollment label, or *
// for any runner the bit's scope reaches; <op> is an operation name or *.
// runner_view takes no * (without a condition it shows every runner) and its
// item is the runner alone, a ':' in it part of a label
// (2026-12-23-runner-view-condition-design.md, V9). The server turns a prefix or label into the key when it writes the grant
// (2026-12-22-runner-maint-bit-design.md, M4).
//
// ':' is accepted in place of '=' because that is how ConditionsLabel prints
// it, as --scope-for accepts the OverridesLabel spelling.

// GrantConditionHelp is the --grant-condition help line, shared by every verb
// that takes it.
const GrantConditionHelp = "bound which object a --scope-for override's capabilities reach, as CAPS=actions:ID,… (exec_run / exec_host), " +
	"runner_maint=runners:RUNNER:OP,… (the machines runner maint and runner update may be used on, and the operations; RUNNER is a runner key, its first 8+ hex or its label, " +
	"reached whatever the scope, or * for any runner the scope reaches; OP is a name such as update, or *), " +
	"runner_view=runners:RUNNER,… (the runners it shows, no operation and no *; the others are left out of ls, conns and every other answer about runners) or " +
	"CAPS=to:HOST:P[-Q],HOST:P,… (forward_local and forward_local_host: the host and port dialled; forward_remote and forward_remote_host: the address and port bound, 127.0.0.1 when the forward names none; " +
	"runner_admin: the dial-record candidates it may write). HOST is a name, .DOMAIN, an address, ADDR/LEN (in [ ] when it holds ':') or * for every host; " +
	"a name is never resolved, so a name entry admits names only and an address or range addresses only; the port may be * . " +
	"Short forms: CAPS=ports:P[-Q],… (= to:*:P…) and CAPS=hosts:HOST,…[+ports:P[-Q],…]. Quote a value holding * or [ . " +
	"CAPS=agents:NAME,…[+args:ARG:ARG,…] (spawn, resume, resume_exact: the agent profiles it may start. An --agent-arg is refused unless +args: writes it: " +
	"each item is one whole sequence, --model:opus for --model opus. A prompt beginning with '-' is refused. spawn's goes on --scope-for spawn=none; " +
	"condition resume and resume_exact too where they are held, or a resume starts any agent), " +
	"transcript_read=agents:STORE,… (the transcript stores it reads: claude, codex, …). " +
	"In a name or an arg write any byte outside A-Z a-z 0-9 . _ - / = @ as %XX. " +
	"CAPS must equal one --scope-for's list. Repeatable"

// grantConditionValue backs --grant-condition: the raw spellings in order,
// parsed by parseGrantConditionList.
var grantConditionValue = &CustomValue{
	New: func() flag.Value { return &stringList{} },
	Get: func(v flag.Value) any {
		if l, ok := v.(*stringList); ok {
			return []string(*l)
		}
		return []string(nil)
	},
}

// ParseGrantCondition parses one --grant-condition value. It refuses what the
// server would: a kind on a bit it does not apply to, a list over its limit, a
// backwards range; and port 0, which is written only as part of "*".
func ParseGrantCondition(str string) (protocol.GrantCondition, error) {
	fail := func(format string, args ...any) (protocol.GrantCondition, error) {
		return protocol.GrantCondition{}, fmt.Errorf("--grant-condition %q: %s", str, fmt.Sprintf(format, args...))
	}
	capsText, body, ok := strings.Cut(str, "=")
	if !ok {
		capsText, body, ok = strings.Cut(str, ":")
	}
	if !ok {
		return fail("want CAPS=to:HOST:P[-Q],…, CAPS=ports:P[-Q],…, CAPS=hosts:HOST,…[+ports:P[-Q],…], CAPS=actions:ID,…, runner_maint=runners:RUNNER:OP,…, runner_view=runners:RUNNER,… or CAPS=agents:NAME,…[+args:ARG,…]")
	}
	caps, err := ParseCaps(strings.TrimSpace(capsText))
	if err != nil {
		return fail("%v", err)
	}
	if caps == protocol.Capability_None {
		return fail("names no capability")
	}
	c, err := ParseConditionBody(caps, body)
	if err != nil {
		return fail("%v", err)
	}
	// The server's applicability rule, applied here so the mistake costs a
	// parse error rather than a round trip.
	if extra := caps &^ authority.ApplicableBits(c.Kind); extra != 0 {
		return fail("a %s condition does not apply to %s", c.Kind, CapsLabel(extra))
	}
	return c.ToWire(caps), nil
}

// ParseConditionBody parses what follows CAPS= : to:…, ports:…, hosts:…,
// actions:…, runners:… or agents:… . The three host and port spellings give one kind,
// host_port_set; runners: gives runner_set for runner_view (items RUNNER) and
// runner_op_set for any other caps (items RUNNER:OP); agents: gives store_set
// for transcript_read and agent_set for any other caps.
func ParseConditionBody(caps protocol.Capability, body string) (*authority.Condition, error) {
	kindWord, list, ok := strings.Cut(strings.TrimSpace(body), ":")
	if !ok || strings.TrimSpace(list) == "" {
		return nil, fmt.Errorf("want to:HOST:P[-Q],…, ports:P[-Q],…, hosts:HOST,…, actions:ID,…, runners:RUNNER:OP,… (for runner_view, runners:RUNNER,…) or agents:NAME,…[+args:ARG,…] after the capabilities")
	}
	switch kindWord {
	case "to":
		var pairs []authority.HostPorts
		for _, item := range strings.Split(list, ",") {
			pair, err := parseToItem(item)
			if err != nil {
				return nil, err
			}
			pairs = append(pairs, pair)
		}
		return authority.NewHostPortCondition(pairs)
	case "ports":
		spans, err := parseSpans(list)
		if err != nil {
			return nil, err
		}
		return authority.NewHostPortCondition([]authority.HostPorts{{Host: authority.AnyHost, Spans: spans}})
	case "hosts":
		// '+' joins the port bound, as it joins ids in a scope; never ';',
		// which an unquoted shell line would cut the grant at (every port).
		names, portList, hasPorts := strings.Cut(list, "+")
		spans := []authority.PortSpan{{Lo: 0, Hi: 65535}}
		if hasPorts {
			rest, ok := strings.CutPrefix(strings.TrimSpace(portList), "ports:")
			if !ok || strings.TrimSpace(rest) == "" {
				return nil, fmt.Errorf("after '+' want ports:P[-Q],…")
			}
			var err error
			if spans, err = parseSpans(rest); err != nil {
				return nil, err
			}
		}
		var pairs []authority.HostPorts
		for _, one := range strings.Split(names, ",") {
			// A hosts: entry is never "*": that is ports:, or to:*:… .
			host, err := authority.CanonicalHostEntry(strings.TrimSpace(one))
			if err != nil {
				return nil, err
			}
			pairs = append(pairs, authority.HostPorts{Host: host, Spans: spans})
		}
		return authority.NewHostPortCondition(pairs)
	case "actions":
		var ids [][16]byte
		for _, one := range strings.Split(list, ",") {
			raw, err := hex.DecodeString(strings.TrimSpace(one))
			if err != nil || len(raw) != 16 {
				return nil, fmt.Errorf("action id %q: want 32 hex characters", one)
			}
			ids = append(ids, [16]byte(raw))
		}
		return authority.NewCondition(protocol.ConditionKind_ActionSet, ids, nil, nil)
	case "runners":
		if caps == authority.RunnerViewCap {
			return authority.NewRunnerSetCondition(strings.Split(list, ","))
		}
		if caps&authority.RunnerViewCap != 0 {
			return nil, fmt.Errorf("runners: means RUNNER for runner_view and RUNNER:OP for runner_maint; give each its own --scope-for and --grant-condition")
		}
		var pairs []authority.RunnerOps
		for _, item := range strings.Split(list, ",") {
			// The operation follows the last ':', which no operation name
			// holds; a label may.
			item = strings.TrimSpace(item)
			i := strings.LastIndex(item, ":")
			if i <= 0 || i == len(item)-1 {
				return nil, fmt.Errorf("runners: item %q: want RUNNER:OP (one item per runner and operation: lab:update,lab:helpers; * for every operation)", item)
			}
			pairs = append(pairs, authority.RunnerOps{Runner: item[:i], Ops: []string{strings.TrimSpace(item[i+1:])}})
		}
		return authority.NewRunnerOpCondition(pairs)
	case "agents":
		if caps == protocol.Capability_TranscriptRead {
			return authority.ParseStoreSet(list)
		}
		if caps&protocol.Capability_TranscriptRead != 0 {
			return nil, fmt.Errorf("agents: means transcript stores for transcript_read and agent profiles for spawn, resume and resume_exact; give each its own --scope-for and --grant-condition")
		}
		return authority.ParseAgentSet(list)
	}
	return nil, fmt.Errorf("unknown condition kind %q (to, ports, hosts, actions, runners or agents)", kindWord)
}

// parseToItem is one to: item, HOST:SPAN. The host ends at the last ':', so
// an address or range that holds ':' is written in brackets ([::1]:22,
// [2001:db8::/32]:443); SPAN is P, P-Q or * for every port.
func parseToItem(item string) (authority.HostPorts, error) {
	item = strings.TrimSpace(item)
	i := strings.LastIndex(item, ":")
	if i <= 0 || i == len(item)-1 {
		return authority.HostPorts{}, fmt.Errorf("to: item %q: want HOST:PORT (one item per host and port: a:80,a:443,b:5432)", item)
	}
	host, portText := item[:i], strings.TrimSpace(item[i+1:])
	if strings.HasPrefix(host, "[") {
		end := strings.Index(host, "]")
		if end < 0 {
			return authority.HostPorts{}, fmt.Errorf("to: item %q: '[' without ']'", item)
		}
		// [ADDR/LEN] and [ADDR]/LEN both; nothing else may follow the ']',
		// or a slip ("[10.0.0.1]5") would read as another host.
		rest := host[end+1:]
		if rest != "" && !strings.HasPrefix(rest, "/") {
			return authority.HostPorts{}, fmt.Errorf("to: item %q: after ']' only /LEN may follow", item)
		}
		host = host[1:end] + rest
		if host == authority.AnyHost {
			return authority.HostPorts{}, fmt.Errorf("to: item %q: every host is written * without brackets", item)
		}
	} else if strings.Contains(host, ":") {
		return authority.HostPorts{}, fmt.Errorf("to: item %q: write an address holding ':' in brackets, [ADDR]:PORT", item)
	}
	if portText == "*" {
		return authority.HostPorts{Host: host, Spans: []authority.PortSpan{{Lo: 0, Hi: 65535}}}, nil
	}
	spans, err := parseSpans(portText)
	if err != nil {
		return authority.HostPorts{}, err
	}
	return authority.HostPorts{Host: host, Spans: spans}, nil
}

// parseSpans is a ports list: P or P-Q, comma-separated.
func parseSpans(list string) ([]authority.PortSpan, error) {
	var spans []authority.PortSpan
	for _, one := range strings.Split(list, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(one), "-")
		l, err := parsePort(lo)
		if err != nil {
			return nil, err
		}
		h := l
		if isRange {
			if h, err = parsePort(hi); err != nil {
				return nil, err
			}
		}
		if l > h {
			return nil, fmt.Errorf("port range %d-%d runs backwards", l, h)
		}
		spans = append(spans, authority.PortSpan{Lo: l, Hi: h})
	}
	return spans, nil
}

func parsePort(s string) (uint16, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 16)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("port %q: want 1..65535", s)
	}
	return uint16(n), nil
}

// ParseGrantConditionList is parseGrantConditionList for a caller outside the
// declaration (the wasm bridge, which receives the spellings from a form).
func ParseGrantConditionList(specs []string) ([]protocol.GrantCondition, error) {
	return parseGrantConditionList(specs)
}

// parseGrantConditionList is --grant-condition, repeatable: at most
// authority.MaxGrantConditions, at most one per capability list.
func parseGrantConditionList(specs []string) ([]protocol.GrantCondition, error) {
	var out []protocol.GrantCondition
	for _, one := range specs {
		c, err := ParseGrantCondition(one)
		if err != nil {
			return nil, err
		}
		for _, prev := range out {
			if prev.Caps == c.Caps {
				return nil, fmt.Errorf("--grant-condition: %s named twice; one condition per --scope-for", CapsLabel(c.Caps))
			}
		}
		out = append(out, c)
	}
	if len(out) > authority.MaxGrantConditions {
		return nil, fmt.Errorf("--grant-condition: %d given; at most %d", len(out), authority.MaxGrantConditions)
	}
	return out, nil
}

// spawnOverrideNeedsCondition refuses --scope-for spawn=none with no condition
// on spawn beside it: the override bounds nothing alone, and the server refuses
// it (authority.Validate). A value that does not parse is left to its parser.
func spawnOverrideNeedsCondition(scopeFor, conds []string) error {
	bare := false
	for _, one := range scopeFor {
		caps, _, err := ParseScopeFor(one)
		bare = bare || (err == nil && caps == protocol.Capability_Spawn)
	}
	for _, one := range conds {
		c, err := ParseGrantCondition(one)
		if err != nil || c.Caps == protocol.Capability_Spawn {
			bare = false
		}
	}
	if bare {
		return fmt.Errorf("--scope-for spawn=none bounds nothing by itself: spawn names no task. Write --grant-condition spawn=agents:NAME,… beside it to bound which agents it starts, or narrow resume / resume_exact")
	}
	return nil
}

// MarkGrantConditions returns a copy of overrides with the override each
// condition belongs to marked conditioned. Each condition's capability list
// must equal one override's exactly: a condition attaches to one --scope-for
// override, never to the base scope, and never to part of an override.
func MarkGrantConditions(overrides []protocol.ScopeOverride, conds []protocol.GrantCondition) ([]protocol.ScopeOverride, error) {
	out := append([]protocol.ScopeOverride(nil), overrides...)
	for _, c := range conds {
		i := -1
		for j, o := range out {
			if o.Caps == c.Caps {
				i = j
				break
			}
		}
		if i < 0 {
			return nil, fmt.Errorf("--grant-condition %s: no --scope-for names exactly %s; add --scope-for %s=<scope> (a condition attaches to one override)",
				CapsLabel(c.Caps), CapsLabel(c.Caps), CapsLabel(c.Caps))
		}
		out[i].SetConditioned(true)
	}
	return out, nil
}

// grantConditionFor is the body naming exactly caps, or nil.
func grantConditionFor(caps protocol.Capability, conds []protocol.GrantCondition) *authority.Condition {
	for _, c := range conds {
		if c.Caps == caps {
			if cond, err := authority.ConditionFromWire(c); err == nil {
				return cond
			}
			return &authority.Condition{}
		}
	}
	return nil
}

// conditionText is one conditioned override's condition: its body, or
// "(condition unknown)" when only the marker is in hand — a conditioned grant
// never reads as unconditioned (C7).
func conditionText(caps protocol.Capability, conds []protocol.GrantCondition) string {
	if c := grantConditionFor(caps, conds); c != nil {
		return c.Label()
	}
	return (&authority.Condition{}).Label()
}

// ConditionSpec is the condition on the override whose mask is exactly caps
// in its one full spelling (authority.Condition.Spec: a host and port
// condition always as "to:…"), for a form that loads it into controls;
// "(condition unknown)", which does not parse, when only the marker is in
// hand.
func ConditionSpec(caps protocol.Capability, conds []protocol.GrantCondition) string {
	if c := grantConditionFor(caps, conds); c != nil {
		return c.Spec()
	}
	return (&authority.Condition{}).Spec()
}

// ConditionsLabel renders the conditioned overrides as CAPS:CONDITION joined
// by spaces, the spelling --grant-condition accepts. Empty when none is
// conditioned. Printed beside OverridesLabel, which stays the pasteable
// --scope-for form.
func ConditionsLabel(overrides []protocol.ScopeOverride, conds []protocol.GrantCondition) string {
	var parts []string
	for _, o := range overrides {
		if o.Conditioned() {
			parts = append(parts, CapsLabel(o.Caps)+":"+conditionText(o.Caps, conds))
		}
	}
	return strings.Join(parts, " ")
}

// ConditionsByCap is the condition on each held capability, for machine
// readers beside scope_by_cap: a bit with no entry is unconditioned. Keyed per
// bit, as scope_by_cap is, so a forward_local condition does not read as
// covering forward_remote.
func ConditionsByCap(caps protocol.Capability, overrides []protocol.ScopeOverride, conds []protocol.GrantCondition) map[string]string {
	out := map[string]string{}
	for _, o := range overrides {
		if !o.Conditioned() {
			continue
		}
		text := conditionText(o.Caps, conds)
		for _, bit := range GrantableCaps() {
			if bit == protocol.Capability_None || bit == protocol.Capability_All {
				continue
			}
			if o.Caps&bit == bit && caps&bit == bit {
				out[bit.String()] = text
			}
		}
	}
	return out
}
