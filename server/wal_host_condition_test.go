package server

import (
	"encoding/json"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A host_set condition is stored in native JSON fields and read back equal;
// one this build cannot read replays as reaching nothing (C7).

func TestWALConditionHostSetRoundTrip(t *testing.T) {
	c, err := authority.NewCondition(protocol.ConditionKind_HostSet, nil,
		[]authority.PortSpan{{Lo: 8540, Hi: 8541}}, []string{".example.com", "vm1.other"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(conditionToWAL(c))
	if err != nil {
		t.Fatal(err)
	}
	var w WALCondition
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	if back := conditionFromWAL(&w); !back.Equal(c) {
		t.Fatalf("round trip = %s (stored %s), want %s", back.Label(), raw, c.Label())
	}
}

func TestWALConditionUnreadableHostSetReachesNothing(t *testing.T) {
	var w WALCondition
	if err := json.Unmarshal([]byte(`{"kind":3,"hosts":["bad host"]}`), &w); err != nil {
		t.Fatal(err)
	}
	if c := conditionFromWAL(&w); c == nil || c.Kind != 0 {
		t.Fatalf("an unreadable host_set replayed as %+v, want kind 0", c)
	}
}
