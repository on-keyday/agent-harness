package authority

import (
	"fmt"
	"slices"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The runner_set grant condition
// (docs/superpowers/specs/2026-12-23-runner-view-condition-design.md): which
// runners runner_view shows, by enrollment key. Unlike runner_op_set it only
// narrows: a runner it names gains nothing the bit did not already show, so
// containment and overlap are those of plain sets.

// NewRunnerSetCondition normalises a runner_set: names trimmed, whole keys in
// lower case, sorted and unique. No names shows no runner.
func NewRunnerSetCondition(names []string) (*Condition, error) {
	set := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if low := strings.ToLower(n); isRunnerKeyName(low) {
			n = low
		}
		set = append(set, n)
	}
	c := &Condition{Kind: protocol.ConditionKind_RunnerSet, RunnerSet: normalizeHosts(set)}
	if err := c.check(); err != nil {
		return nil, err
	}
	return c, nil
}

func checkRunnerSet(names []string) error {
	if len(names) > MaxConditionRunners {
		return fmt.Errorf("runner_set names %d runners; at most %d", len(names), MaxConditionRunners)
	}
	for _, n := range names {
		if n == AnyRunner {
			return fmt.Errorf("runner_set does not take %s: every runner is what the capability shows without a condition", AnyRunner)
		}
		if n == "" || len(n) > 255 || strings.ContainsAny(n, ",\n") {
			return fmt.Errorf("runner_set runner %q: want a key (64 hex), a key prefix or an enrollment label", n)
		}
	}
	return nil
}

// AdmitsRunner reports whether c shows the runner key names (RunnerKeyName;
// "" for a runner that registered without one, which only no condition shows).
// nil admits every runner, a condition of any other kind none.
func (c *Condition) AdmitsRunner(key string) bool {
	if c == nil {
		return true
	}
	return c.Kind == protocol.ConditionKind_RunnerSet && key != "" && slices.Contains(c.RunnerSet, key)
}

// runnerSetText is a runner_set as the grammar writes it; short cuts a key to
// its first 16 hex, which is read back as a key prefix.
func runnerSetText(names []string, short bool) string {
	items := make([]string, len(names))
	for i, n := range names {
		if short && isRunnerKeyName(n) {
			n = n[:16]
		}
		items[i] = n
	}
	return "runners:" + strings.Join(items, ",")
}
