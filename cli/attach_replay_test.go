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

// A capped replay is cut at a frame, not a line, so its first line may be the
// tail of one the cap split. Both readers of an event stream drop exactly that
// one fragment: the chat's ReadLine and `session stream attach`.
func TestDropCapFragment(t *testing.T) {
	valid := []byte(`{"v":1,"kind":"event","event":{"kind":"text","text":"hi"}}` + "\n")
	frag := []byte(`ext","text":"hi"}}` + "\n")

	cut := true
	if !dropCapFragment(&cut, frag, nil) || cut {
		t.Fatalf("the first fragment of a capped replay must be dropped, once")
	}
	if dropCapFragment(&cut, frag, nil) {
		t.Fatalf("only the FIRST line may be dropped")
	}
	cut = true
	if dropCapFragment(&cut, valid, nil) || cut {
		t.Fatalf("a whole protocol line is kept even when it comes first")
	}
	cut = false
	if dropCapFragment(&cut, frag, nil) {
		t.Fatalf("an uncapped replay drops nothing")
	}
}
