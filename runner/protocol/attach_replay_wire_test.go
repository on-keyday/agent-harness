package protocol

import "testing"

// AttachSessionRequest.replay rides after replay_limit; ordinal 0 (ring) is
// the behaviour every client had before the field existed.
func TestAttachSessionRequestRoundTripsReplay(t *testing.T) {
	req := AttachSessionRequest{Mode: AttachMode_Control, ReplayLimit: 7, Replay: AttachReplay_Screen}
	var got AttachSessionRequest
	if err := got.DecodeExact(req.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if got.Replay != AttachReplay_Screen || got.ReplayLimit != 7 || got.Mode != AttachMode_Control {
		t.Fatalf("round trip = %+v", got)
	}
	if AttachReplay(0) != AttachReplay_Ring {
		t.Fatalf("ordinal 0 must be ring (today's behaviour)")
	}
}
