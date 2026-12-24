package authority

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The agent_set and store_set grant conditions
// (docs/superpowers/specs/2026-12-24-agents-condition-design.md): which agent
// profiles spawn / resume / resume_exact may start and with which args, and
// which transcript stores transcript_read reads. Both only narrow.

// AgentStartCaps are the bits an agent_set applies to: those that start an
// agent.
const AgentStartCaps = protocol.Capability_Spawn | protocol.Capability_Resume | protocol.Capability_ResumeExact

// Limits on an agent_set and a store_set.
const (
	MaxConditionAgents       = 8 // names, or store kinds
	MaxConditionArgSequences = 8
	MaxConditionSequenceArgs = 8
	// MaxConditionAgentBytes bounds the names and args of one condition
	// together, so a full request stays inside the body the server reads.
	MaxConditionAgentBytes = 1024
)

// AgentStart is what a start will run: the resolved profile, the caller's args
// and the prompt.
type AgentStart struct {
	Agent  string
	Args   []string
	Prompt string
}

// NewAgentSetCondition normalises an agent_set: names trimmed, without a
// Windows executable extension, sorted and unique; sequences sorted and unique.
// No names admits no start.
func NewAgentSetCondition(agents []string, sequences [][]string) (*Condition, error) {
	names := make([]string, 0, len(agents))
	for _, n := range agents {
		names = append(names, protocol.NormalizeAgentProfileName(strings.TrimSpace(n)))
	}
	c := &Condition{Kind: protocol.ConditionKind_AgentSet, Agents: normalizeHosts(names), ArgSequences: normalizeSequences(sequences)}
	if err := c.check(); err != nil {
		return nil, err
	}
	return c, nil
}

// NewStoreSetCondition normalises a store_set: kinds trimmed, sorted, unique.
// No kinds reads no store.
func NewStoreSetCondition(kinds []string) (*Condition, error) {
	set := make([]string, 0, len(kinds))
	for _, k := range kinds {
		set = append(set, strings.TrimSpace(k))
	}
	c := &Condition{Kind: protocol.ConditionKind_StoreSet, Stores: normalizeHosts(set)}
	if err := c.check(); err != nil {
		return nil, err
	}
	return c, nil
}

func normalizeSequences(in [][]string) [][]string {
	var out [][]string
	for _, s := range in {
		out = append(out, slices.Clone(s))
	}
	slices.SortFunc(out, slices.Compare[[]string])
	return slices.CompactFunc(out, slices.Equal[[]string])
}

func checkAgentNames(kind string, names []string) (size int, err error) {
	if len(names) > MaxConditionAgents {
		return 0, fmt.Errorf("%s names %d entries; at most %d", kind, len(names), MaxConditionAgents)
	}
	for _, n := range names {
		if n == "*" {
			return 0, fmt.Errorf("%s does not take *: every one is what the capability has without a condition", kind)
		}
		if n == "" || len(n) > 255 || !utf8.ValidString(n) {
			return 0, fmt.Errorf("%s name %q: want 1 to 255 bytes of UTF-8", kind, n)
		}
		size += len(n)
	}
	return size, nil
}

func checkAgentSet(names []string, sequences [][]string) error {
	size, err := checkAgentNames("agent_set", names)
	if err != nil {
		return err
	}
	if len(sequences) > MaxConditionArgSequences {
		return fmt.Errorf("agent_set allows %d arg sequences; at most %d", len(sequences), MaxConditionArgSequences)
	}
	for _, s := range sequences {
		if len(s) == 0 || len(s) > MaxConditionSequenceArgs {
			return fmt.Errorf("agent_set arg sequence of %d args; want 1 to %d", len(s), MaxConditionSequenceArgs)
		}
		for _, a := range s {
			// The stored form is JSON, which would alter other bytes.
			if a == "" || !utf8.ValidString(a) {
				return fmt.Errorf("agent_set arg %q: want non-empty UTF-8", a)
			}
			size += len(a)
		}
	}
	if size > MaxConditionAgentBytes {
		return fmt.Errorf("agent_set holds %d bytes of names and args; at most %d", size, MaxConditionAgentBytes)
	}
	return nil
}

// sequencesHold reports whether args is a concatenation of whole sequences,
// each used any number of times. No args always is.
func sequencesHold(sequences [][]string, args []string) bool {
	reach := make([]bool, len(args)+1)
	reach[0] = true
	for i := range args {
		if !reach[i] {
			continue
		}
		for _, s := range sequences {
			if len(s) > 0 && len(s) <= len(args)-i && slices.Equal(s, args[i:i+len(s)]) {
				reach[i+len(s)] = true
			}
		}
	}
	return reach[len(args)]
}

func (c *Condition) holdsAgent(name string) bool {
	return slices.Contains(c.Agents, protocol.NormalizeAgentProfileName(name))
}

// RefuseStart is why c does not admit the start, nil when it does. nil admits
// every start, a condition of any other kind none.
func (c *Condition) RefuseStart(st AgentStart) error {
	if c == nil {
		return nil
	}
	if c.Kind != protocol.ConditionKind_AgentSet {
		return errors.New("your condition on starting an agent cannot be read, so it admits none")
	}
	within := "; your condition is " + c.Label()
	switch {
	case st.Agent == "":
		return errors.New("the runner offers no agent name to check" + within)
	case !c.holdsAgent(st.Agent):
		return fmt.Errorf("agent %q is not one you may start%s", st.Agent, within)
	case !sequencesHold(c.ArgSequences, st.Args):
		return fmt.Errorf("agent args %q are not ones you may pass%s", st.Args, within)
	case strings.HasPrefix(st.Prompt, "-"):
		// The prompt is an argv item of its own, and the sandbox wrapper reads
		// its flags from any position.
		return errors.New("a prompt beginning with '-' could be read as an arg: begin it with a word" + within)
	}
	return nil
}

// RefuseCreate is why a task whose scope is s may not create one running st:
// what its condition on spawn does not admit. nil when it may.
func (s Scope) RefuseCreate(st AgentStart) error {
	return s.CondFor(protocol.Capability_Spawn).RefuseStart(st)
}

func (c *Condition) containsAgents(d *Condition) bool {
	for _, n := range d.Agents {
		if !c.holdsAgent(n) {
			return false
		}
	}
	for _, s := range d.ArgSequences {
		if !sequencesHold(c.ArgSequences, s) {
			return false
		}
	}
	return true
}

// meetAgents is an agent_set inside both c and d. The names meet exactly. The
// args both admit are not a list of sequences in general, so it keeps the
// sequences of either side the other admits: never wider than either.
func meetAgents(c, d *Condition) *Condition {
	out := &Condition{Kind: protocol.ConditionKind_AgentSet, Agents: meetNames(c.Agents, d.Agents)}
	var keep [][]string
	for _, s := range c.ArgSequences {
		if sequencesHold(d.ArgSequences, s) {
			keep = append(keep, s)
		}
	}
	for _, s := range d.ArgSequences {
		if sequencesHold(c.ArgSequences, s) {
			keep = append(keep, s)
		}
	}
	// Both sides may contribute, so the list can pass the limit: cut, which
	// only narrows, rather than keep a condition no writer could send back.
	out.ArgSequences = normalizeSequences(keep)
	if len(out.ArgSequences) > MaxConditionArgSequences {
		out.ArgSequences = out.ArgSequences[:MaxConditionArgSequences]
	}
	for out.check() != nil && len(out.ArgSequences) > 0 {
		out.ArgSequences = out.ArgSequences[:len(out.ArgSequences)-1]
	}
	return out
}

func meetNames(a, b []string) []string {
	var out []string
	for _, n := range a {
		if slices.Contains(b, n) {
			out = append(out, n)
		}
	}
	return out
}

// ReadableStores is the store kinds c lets its holder read: limited is false
// for no condition (every store). A condition of any other kind reads none.
func (c *Condition) ReadableStores() (kinds []string, limited bool) {
	if c == nil {
		return nil, false
	}
	if c.Kind != protocol.ConditionKind_StoreSet {
		return nil, true
	}
	return slices.Clone(c.Stores), true
}

// UnboundStartCaps is the start bits that make a condition on another start
// bit no bound: held without a condition while caps holds one with it. A
// holder kept from starting an agent through spawn starts it by resuming a
// task under it. A resume bit whose scope is empty starts nothing and is not
// counted; scope none without exclude-self still holds the task itself, which
// a schedule of its own can resume once it has ended. 0 when none or every held one is conditioned. It is a warning
// (warn=agents_unbound), never a refusal: the grant may mean it.
func UnboundStartCaps(caps protocol.Capability, s Scope) protocol.Capability {
	var bound, open protocol.Capability
	for _, bit := range []protocol.Capability{protocol.Capability_Spawn, protocol.Capability_Resume, protocol.Capability_ResumeExact} {
		switch {
		case caps&bit == 0 || (bit != protocol.Capability_Spawn && s.namesNoTask(bit)):
		case s.CondFor(bit) != nil:
			bound |= bit
		default:
			open |= bit
		}
	}
	if bound == 0 {
		return 0
	}
	return open
}

// namesNoTask reports whether bit's scope is empty, the task itself included.
func (s Scope) namesNoTask(bit protocol.Capability) bool {
	base, excludeSelf, ids := s.ForCap(bit)
	return base == protocol.ScopeBase_None && excludeSelf && len(ids) == 0
}

// The text form: "agents:NAME,…[+args:ARG:ARG,…]". Every byte outside
// [A-Za-z0-9._/=@-] of a name or an arg is written %XX, so the separators and
// a shell's characters never occur in one.

// EscapeAgentText is a name or an arg as the text form writes it.
func EscapeAgentText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', strings.IndexByte("._/=@-", ch) >= 0:
			b.WriteByte(ch)
		default:
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

func unescapeAgentText(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		var v byte
		if i+2 >= len(s) {
			return "", fmt.Errorf("%q: %% wants two hex digits (a literal %% is %%25)", s)
		}
		for _, h := range []byte(s[i+1 : i+3]) {
			switch {
			case h >= '0' && h <= '9':
				v = v<<4 | (h - '0')
			case h >= 'a' && h <= 'f':
				v = v<<4 | (h - 'a' + 10)
			case h >= 'A' && h <= 'F':
				v = v<<4 | (h - 'A' + 10)
			default:
				return "", fmt.Errorf("%q: %% wants two hex digits (a literal %% is %%25)", s)
			}
		}
		b.WriteByte(v)
		i += 2
	}
	return b.String(), nil
}

func agentNamesText(names []string) string {
	items := make([]string, len(names))
	for i, n := range names {
		items[i] = EscapeAgentText(n)
	}
	return "agents:" + strings.Join(items, ",")
}

func agentSetText(names []string, sequences [][]string) string {
	out := agentNamesText(names)
	if len(sequences) == 0 {
		return out
	}
	items := make([]string, len(sequences))
	for i, s := range sequences {
		args := make([]string, len(s))
		for j, a := range s {
			args[j] = EscapeAgentText(a)
		}
		items[i] = strings.Join(args, ":")
	}
	return out + "+args:" + strings.Join(items, ",")
}

func parseAgentNames(list string) ([]string, error) {
	var out []string
	for _, one := range strings.Split(list, ",") {
		n, err := unescapeAgentText(strings.TrimSpace(one))
		if err != nil {
			return nil, err
		}
		if n == "" {
			return nil, errors.New("agents: an empty name")
		}
		out = append(out, n)
	}
	return out, nil
}

// ParseAgentSet reads what follows "agents:" of a spawn / resume condition.
func ParseAgentSet(list string) (*Condition, error) {
	namesText, argsText, hasArgs := strings.Cut(list, "+args:")
	if strings.Contains(namesText, "+") {
		return nil, fmt.Errorf("agents: after '+' want args:ARG[:ARG…][,…] (a + in a name is %%2B)")
	}
	names, err := parseAgentNames(namesText)
	if err != nil {
		return nil, err
	}
	var sequences [][]string
	if hasArgs {
		for _, item := range strings.Split(argsText, ",") {
			var seq []string
			for _, one := range strings.Split(item, ":") {
				a, err := unescapeAgentText(one)
				if err != nil {
					return nil, err
				}
				if a == "" {
					return nil, fmt.Errorf("args: item %q: an empty arg (items are ARG or ARG:ARG…; a : inside an arg is %%3A)", item)
				}
				seq = append(seq, a)
			}
			sequences = append(sequences, seq)
		}
	}
	return NewAgentSetCondition(names, sequences)
}

// ParseStoreSet reads what follows "agents:" of a transcript_read condition.
func ParseStoreSet(list string) (*Condition, error) {
	if strings.Contains(list, "+") {
		return nil, errors.New("transcript_read=agents: takes store names only (claude, codex, …), no args")
	}
	kinds, err := parseAgentNames(list)
	if err != nil {
		return nil, err
	}
	return NewStoreSetCondition(kinds)
}

func agentNamesToWire(names []string) []protocol.AgentEntryName {
	out := make([]protocol.AgentEntryName, len(names))
	for i, n := range names {
		out[i].SetBytes([]byte(n))
	}
	return out
}

func agentNamesFromWire(names []protocol.AgentEntryName) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, string(n.Bytes))
	}
	return out
}

func agentSetToWire(c *Condition) protocol.AgentSetCondition {
	var w protocol.AgentSetCondition
	w.SetAgents(agentNamesToWire(c.Agents))
	seqs := make([]protocol.AgentArgSequence, len(c.ArgSequences))
	for i, s := range c.ArgSequences {
		args := make([]protocol.AgentEntryArg, len(s))
		for j, a := range s {
			args[j].SetData([]byte(a))
		}
		seqs[i].SetArgs(args)
	}
	w.SetSequences(seqs)
	return w
}

func agentSetFromWire(w *protocol.AgentSetCondition) (*Condition, error) {
	var seqs [][]string
	for _, s := range w.Sequences {
		args := make([]string, 0, len(s.Args))
		for _, a := range s.Args {
			args = append(args, string(a.Data))
		}
		seqs = append(seqs, args)
	}
	return NewAgentSetCondition(agentNamesFromWire(w.Agents), seqs)
}

// StoreSetToWire is store kinds as a request to a runner carries them.
func StoreSetToWire(kinds []string) protocol.StoreSetCondition {
	var w protocol.StoreSetCondition
	w.SetStores(agentNamesToWire(kinds))
	return w
}
