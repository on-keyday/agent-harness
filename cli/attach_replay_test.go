package cli

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A low-bandwidth client asks for the screen alone whatever the call site's
// own limit, and sends GridPaneReplayLimit with it: that is the bound an
// event-stream session, which has no screen, falls back to.
func TestReplayFor(t *testing.T) {
	for _, tc := range []struct {
		low   bool
		limit uint32
		want  Replay
	}{
		{false, 0, FullReplay},
		{false, 131072, Replay{Mode: protocol.AttachReplay_Ring, Limit: 131072}},
		{true, 0, Replay{Mode: protocol.AttachReplay_Screen, Limit: GridPaneReplayLimit}},
		{true, 131072, Replay{Mode: protocol.AttachReplay_Screen, Limit: GridPaneReplayLimit}},
	} {
		if got := ReplayFor(tc.low, tc.limit); got != tc.want {
			t.Errorf("ReplayFor(%v, %d) = %+v, want %+v", tc.low, tc.limit, got, tc.want)
		}
	}
	if FullReplay != (Replay{Mode: protocol.AttachReplay_Ring}) {
		t.Errorf("FullReplay = %+v", FullReplay)
	}
}
