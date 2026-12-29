package cli

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func limitOf(n uint32) protocol.SpawnLimit {
	var l protocol.SpawnLimit
	l.SetLimited(true)
	l.SetValue(n)
	return l
}

// Both wire builders carry the spawn limits and their presence bits.
func TestSessionOptsCarryLimits(t *testing.T) {
	opts := SessionOpts{
		GrantOpts: GrantOpts{SpawnDepth: new(limitOf(2)), MaxDescendants: new(limitOf(7))},
	}
	oi := buildOpenInteractiveRequest("/r", opts)
	if oi.Grant.SpawnDepth().Value() != 2 || !oi.Grant.SpawnDepth().Limited() || oi.Grant.MaxDescendants().Value() != 7 ||
		!oi.Grant.SpawnDepthPresent() || !oi.Grant.MaxDescendantsPresent() {
		t.Errorf("buildOpenInteractiveRequest lost the limits: %+v", oi)
	}
}
