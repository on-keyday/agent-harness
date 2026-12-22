package authority

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The runner_op_set grant condition
// (docs/superpowers/specs/2026-12-22-runner-maint-bit-design.md): which
// runners' machines runner_maint reaches, and which maintenance operations of
// each. Unlike the other kinds it also ADDS reach: a runner it names by key is
// reached whatever the bit's scope, so every comparison of two such conditions
// has to know whether the scope beside each is global (coversCond,
// meetRunnerOps).

// AnyRunner is the runner entry for any runner the bit's scope reaches. It
// names no runner, so it adds no reach. AnyOp admits every operation.
const (
	AnyRunner = "*"
	AnyOp     = "*"
)

// Limits on a runner_op_set.
const (
	MaxConditionRunners   = 8
	MaxConditionRunnerOps = 8 // per runner
)

// RunnerOps is one pair of a runner_op_set: the operations Runner may be asked
// for. Runner is AnyRunner or a key as 64 lowercase hex; on a client's request
// it may still be a label or key prefix (ResolveRunners).
type RunnerOps struct {
	Runner string
	Ops    []string // sorted, unique; {AnyOp} when it holds AnyOp
}

// RunnerKeyName is a runner's public key as a runner_op_set names it.
func RunnerKeyName(key []byte) string { return hex.EncodeToString(key) }

func isRunnerKeyName(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// NewRunnerOpCondition normalises a runner_op_set: the operations of one
// runner merged into one pair, pairs sorted by runner. A pair with no
// operation admits nothing and is dropped.
func NewRunnerOpCondition(pairs []RunnerOps) (*Condition, error) {
	in := make([]RunnerOps, 0, len(pairs))
	for _, p := range pairs {
		name := strings.TrimSpace(p.Runner)
		if isRunnerKeyName(strings.ToLower(name)) {
			name = strings.ToLower(name)
		}
		in = append(in, RunnerOps{Runner: name, Ops: p.Ops})
	}
	c := &Condition{Kind: protocol.ConditionKind_RunnerOpSet, Runners: normalizeRunnerOps(in)}
	if err := c.check(); err != nil {
		return nil, err
	}
	return c, nil
}

func normalizeRunnerOps(in []RunnerOps) []RunnerOps {
	byRunner := map[string]map[string]bool{}
	for _, p := range in {
		if byRunner[p.Runner] == nil {
			byRunner[p.Runner] = map[string]bool{}
		}
		for _, op := range p.Ops {
			byRunner[p.Runner][op] = true
		}
	}
	var out []RunnerOps
	for runner, ops := range byRunner {
		if len(ops) == 0 {
			continue
		}
		p := RunnerOps{Runner: runner}
		if ops[AnyOp] {
			p.Ops = []string{AnyOp}
		} else {
			for op := range ops {
				p.Ops = append(p.Ops, op)
			}
			sort.Strings(p.Ops)
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Runner < out[j].Runner })
	return out
}

func checkRunnerOps(pairs []RunnerOps) error {
	if len(pairs) > MaxConditionRunners {
		return fmt.Errorf("runner_op_set names %d runners; at most %d", len(pairs), MaxConditionRunners)
	}
	for _, p := range pairs {
		if p.Runner == "" || len(p.Runner) > 255 || strings.ContainsAny(p.Runner, ",\n") {
			return fmt.Errorf("runner_op_set runner %q: want a key (64 hex), a key prefix, an enrollment label or %s", p.Runner, AnyRunner)
		}
		if len(p.Ops) > MaxConditionRunnerOps {
			return fmt.Errorf("runner_op_set names %d operations for %s; at most %d", len(p.Ops), p.Runner, MaxConditionRunnerOps)
		}
		for _, op := range p.Ops {
			if op != AnyOp && !protocol.ValidMaintenanceName(op) {
				return fmt.Errorf("maintenance operation %q: want %s, or 1-%d of [a-z0-9-] starting with a letter", op, AnyOp, protocol.MaxMaintenanceNameLen)
			}
		}
	}
	return nil
}

// RunnerNamer turns a runner entry of a condition of kind, a label or a key
// prefix, into the key it names. The kind decides which keys the writer of the
// grant may name (runner_maint's reach or runner_view's).
type RunnerNamer func(kind protocol.ConditionKind, text string) ([]byte, error)

// ResolveRunners is c with every runner entry a full key or AnyRunner:
// resolve is asked for each other text. Conditions that name no runner, and
// nil, come back as they are.
func (c *Condition) ResolveRunners(resolve RunnerNamer) (*Condition, error) {
	if c != nil && c.Kind == protocol.ConditionKind_RunnerSet {
		names := make([]string, 0, len(c.RunnerSet))
		for _, n := range c.RunnerSet {
			if !isRunnerKeyName(n) {
				key, err := resolve(c.Kind, n)
				if err != nil {
					return nil, err
				}
				n = RunnerKeyName(key)
			}
			names = append(names, n)
		}
		return NewRunnerSetCondition(names)
	}
	if c == nil || c.Kind != protocol.ConditionKind_RunnerOpSet {
		return c, nil
	}
	pairs := make([]RunnerOps, 0, len(c.Runners))
	for _, p := range c.Runners {
		if p.Runner != AnyRunner && !isRunnerKeyName(p.Runner) {
			key, err := resolve(c.Kind, p.Runner)
			if err != nil {
				return nil, err
			}
			p.Runner = RunnerKeyName(key)
		}
		pairs = append(pairs, p)
	}
	return NewRunnerOpCondition(pairs)
}

// RunnersResolved reports whether every runner entry is a full key or
// AnyRunner, the only forms a stored condition may hold.
func (c *Condition) RunnersResolved() bool {
	for _, p := range c.Runners {
		if p.Runner != AnyRunner && !isRunnerKeyName(p.Runner) {
			return false
		}
	}
	for _, n := range c.RunnerSet {
		if !isRunnerKeyName(n) {
			return false
		}
	}
	return true
}

// opsHold reports whether ops admits every one of want.
func opsHold(ops, want []string) bool {
	for _, w := range want {
		in := false
		for _, o := range ops {
			if o == AnyOp || o == w {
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

func opsMeet(a, b []string) []string {
	var out []string
	for _, x := range a {
		if opsHold(b, []string{x}) {
			out = append(out, x)
		}
	}
	for _, x := range b {
		if opsHold(a, []string{x}) {
			out = append(out, x)
		}
	}
	return out // normalizeRunnerOps removes the repeats
}

// opsOf is the operations c admits through the pair for runner alone. nil
// (unconditioned) admits every operation through AnyRunner and names no key.
func (c *Condition) opsOf(runner string) []string {
	if c == nil {
		if runner == AnyRunner {
			return []string{AnyOp}
		}
		return nil
	}
	if c.Kind != protocol.ConditionKind_RunnerOpSet {
		return nil
	}
	for _, p := range c.Runners {
		if p.Runner == runner {
			return p.Ops
		}
	}
	return nil
}

// NamedRunnerOps is the operations c admits on the runner key (RunnerKeyName)
// by naming it: reached whatever the bit's scope.
func (c *Condition) NamedRunnerOps(key string) []string {
	if key == AnyRunner {
		return nil
	}
	return c.opsOf(key)
}

// ScopedRunnerOps is the operations c admits on every runner the bit's scope
// reaches: every one when c is nil.
func (c *Condition) ScopedRunnerOps() []string { return c.opsOf(AnyRunner) }

// AdmitsOp reports whether ops, from NamedRunnerOps or ScopedRunnerOps, admits
// the operation name.
func AdmitsOp(ops []string, name string) bool { return opsHold(ops, []string{name}) }

func (c *Condition) containsRunnerOps(d *Condition) bool {
	for _, p := range d.Runners {
		if !opsHold(append(append([]string(nil), c.opsOf(p.Runner)...), c.opsOf(AnyRunner)...), p.Ops) {
			return false
		}
	}
	return true
}

// coversCond reports whether every object d admits for bit is inside what s
// reaches for it: containment (C5), plus the reach a named runner adds. A key
// d names is reached whatever the scope, so s covers it only when s reaches
// every runner (a global rank for bit) or names the same key itself. Without
// the second half a holder of runner_maint over its own subtree could hand a
// child a condition naming a runner it does not reach.
func (s Scope) coversCond(bit protocol.Capability, d *Condition) bool {
	c := s.CondFor(bit)
	if !c.Contains(d) {
		return false
	}
	if base, _, _ := s.ForCap(bit); base == protocol.ScopeBase_Global {
		return true
	}
	return c.coversNamed(d)
}

// coversNamed reports whether c itself names every runner d names, with its
// operations.
func (c *Condition) coversNamed(d *Condition) bool {
	if d == nil || d.Kind != protocol.ConditionKind_RunnerOpSet {
		return true
	}
	for _, p := range d.Runners {
		if p.Runner != AnyRunner && !opsHold(c.NamedRunnerOps(p.Runner), p.Ops) {
			return false
		}
	}
	return true
}

// meetRunnerOps is the runner_op_set admitting what both sides admit, each a
// condition (nil = unconditioned) beside a scope that is global or not. A key
// one side names survives where the other side names it too or reaches every
// runner; where the other reaches it only if its scope happens to, it is
// dropped: naming it there would add reach that side does not have. The two
// sides may name more together than one condition holds; what is over the
// limits is dropped too, since a stored condition over them would be read back
// as one that reaches nothing.
func meetRunnerOps(c *Condition, cGlobal bool, d *Condition, dGlobal bool) *Condition {
	var out []RunnerOps
	add := func(runner string, ops []string) {
		if len(ops) > 0 {
			out = append(out, RunnerOps{Runner: runner, Ops: ops})
		}
	}
	named := func(x, y *Condition, yGlobal bool) {
		if x == nil {
			return
		}
		for _, p := range x.Runners {
			if p.Runner == AnyRunner {
				continue
			}
			add(p.Runner, opsMeet(p.Ops, y.NamedRunnerOps(p.Runner)))
			if yGlobal {
				add(p.Runner, opsMeet(p.Ops, y.ScopedRunnerOps()))
			}
		}
	}
	named(c, d, dGlobal)
	named(d, c, cGlobal)
	add(AnyRunner, opsMeet(c.ScopedRunnerOps(), d.ScopedRunnerOps()))
	pairs := normalizeRunnerOps(out)
	pairs = pairs[:min(len(pairs), MaxConditionRunners)]
	for i := range pairs {
		pairs[i].Ops = pairs[i].Ops[:min(len(pairs[i].Ops), MaxConditionRunnerOps)]
	}
	return &Condition{Kind: protocol.ConditionKind_RunnerOpSet, Runners: pairs}
}

// clampCond is the condition a cascade leaves on bit: what child held (cur,
// beside childGlobal) inside what parent holds.
func clampCond(bit protocol.Capability, cur *Condition, childGlobal bool, parent Scope) *Condition {
	pc := parent.CondFor(bit)
	base, _, _ := parent.ForCap(bit)
	runnerOps := func(c *Condition) bool { return c != nil && c.Kind == protocol.ConditionKind_RunnerOpSet }
	readable := func(c *Condition) bool { return c == nil || c.Kind == protocol.ConditionKind_RunnerOpSet }
	if (runnerOps(cur) || runnerOps(pc)) && readable(cur) && readable(pc) {
		return meetRunnerOps(cur, childGlobal, pc, base == protocol.ScopeBase_Global)
	}
	if pc == nil {
		return cur
	}
	return cur.Intersect(pc)
}

// runnerOpsText is the items of a runner_op_set, RUNNER:OP each; short writes
// a key as its first 16 hex, as runner keys prints it, which is read back as a
// key prefix.
func runnerOpsText(pairs []RunnerOps, short bool) string {
	var items []string
	for _, p := range pairs {
		runner := p.Runner
		if short && isRunnerKeyName(runner) {
			runner = runner[:16]
		}
		for _, op := range p.Ops {
			items = append(items, runner+":"+op)
		}
	}
	return "runners:" + strings.Join(items, ",")
}
