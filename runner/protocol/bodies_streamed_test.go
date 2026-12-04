package protocol

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// The bytes today's senders produce for the fixtures, taken at 0dde8523 before
// this change. G4 of docs/superpowers/specs/2026-12-04-runner-control-bodies-streamed-design.md:
// toward a peer that predates the change, every message is these bytes.
const (
	helloBytes0dde    = "010700000000000000000000000000000006686f73742d61056c696e757800040200062f772f6f6e6500062f772f74776f06636c61756465880106636c6175646509000000000000000000000000000000000100000000000000000000000000000000000000000000000000000000000000000000"
	responseBytes0dde = "070000000000000000000000000000000002000000000000000000000000000000000000000000000000000000000000000000"
	configBytes0dde   = "0004400200062f772f6f6e6500062f772f74776f00000003626164"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestStreamedFieldsAbsentByDefault(t *testing.T) {
	h, r, c := fixtureHello(), fixtureResponse(), fixtureConfig()
	for _, tc := range []struct {
		name string
		got  func() ([]byte, error)
		want string
	}{
		{"hello", func() ([]byte, error) { return h.Append(nil) }, helloBytes0dde},
		{"response", func() ([]byte, error) { return r.Append(nil) }, responseBytes0dde},
		{"config", func() ([]byte, error) { return c.Append(nil) }, configBytes0dde},
	} {
		got, err := tc.got()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, mustHex(t, tc.want)) {
			t.Errorf("%s: %x, want the bytes of 0dde8523", tc.name, got)
		}
	}
}

func TestHelloStreamIdTrails(t *testing.T) {
	h := fixtureHello()
	plain, _ := h.Append(nil)
	h.SetBodyStreamed(true)
	h.SetBodyStreamId(0x1122334455667788)
	b, err := h.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != len(plain)+8 {
		t.Fatalf("streamed hello is %d bytes, want %d", len(b), len(plain)+8)
	}
	var back RunnerHello
	if err := back.DecodeExact(b); err != nil {
		t.Fatal(err)
	}
	if id := back.BodyStreamId(); !back.BodyStreamed() || id == nil || *id != 0x1122334455667788 {
		t.Fatalf("decoded streamed=%v id=%v", back.BodyStreamed(), id)
	}

	c := fixtureConfig()
	plainC, _ := c.Append(nil)
	c.SetRootsStreamed(true)
	c.SetRootsStreamId(42)
	cb, err := c.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cb) != len(plainC)+8 {
		t.Fatalf("streamed config is %d bytes, want %d", len(cb), len(plainC)+8)
	}
	var backC RunnerConfig
	if err := backC.DecodeExact(cb); err != nil {
		t.Fatal(err)
	}
	if id := backC.RootsStreamId(); !backC.RootsStreamed() || id == nil || *id != 42 {
		t.Fatalf("decoded config streamed=%v id=%v", backC.RootsStreamed(), id)
	}
}

func TestRunnerHelloBodyRoundTrip(t *testing.T) {
	var b RunnerHelloBody
	roots, modes := reloadRoots(3, 30)
	b.SetAllowedRoots(roots)
	b.SetRootModes(modes)
	var p1, p2 AgentProfileName
	p1.SetName([]byte("claude"))
	p2.SetName([]byte("bash"))
	b.SetAgentProfiles([]AgentProfileName{p1, p2})
	b.Held.HoldId.Id[3] = 5
	held := make([]HeldTask, 2)
	held[1].TaskId.Id[0] = 0xaa
	held[1].Ticket[0] = 0xbb
	b.Held.SetTasks(held)
	enc, err := b.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	var back RunnerHelloBody
	if err := back.DecodeExact(enc); err != nil {
		t.Fatal(err)
	}
	if len(back.AllowedRoots) != 3 || string(back.AllowedRoots[2].Path) != string(roots[2].Path) ||
		len(back.RootModes) != 3 || back.RootModes[1].NoWorktree() != modes[1].NoWorktree() ||
		len(back.AgentProfiles) != 2 || string(back.AgentProfiles[1].Name) != "bash" ||
		back.Held.HoldId.Id[3] != 5 || len(back.Held.Tasks) != 2 ||
		back.Held.Tasks[1].TaskId.Id[0] != 0xaa || back.Held.Tasks[1].Ticket[0] != 0xbb {
		t.Fatalf("round trip lost fields: %+v", back)
	}
}

func TestHoldTasksAckStreamedRoundTrip(t *testing.T) {
	var m RunnerMessage
	m.Kind = RunnerMessageType_HoldTasksAckStreamed
	var a HoldTasksAckStreamed
	a.HoldId.Id[0] = 3
	a.TasksStreamId = 77
	if !m.SetHoldTasksAckStreamed(a) {
		t.Fatal("SetHoldTasksAckStreamed refused")
	}
	enc, err := m.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	var back RunnerMessage
	if err := back.DecodeExact(enc); err != nil {
		t.Fatal(err)
	}
	got := back.HoldTasksAckStreamed()
	if got == nil || got.HoldId.Id[0] != 3 || got.TasksStreamId != 77 {
		t.Fatalf("decoded %+v", got)
	}

	var l TaskIDList
	ids := make([]TaskID, 3)
	ids[2].Id[0] = 9
	l.SetTasks(ids)
	lb, _ := l.Append(nil)
	var backL TaskIDList
	if err := backL.DecodeExact(lb); err != nil || len(backL.Tasks) != 3 || backL.Tasks[2].Id[0] != 9 {
		t.Fatalf("TaskIDList round trip: %v %+v", err, backL)
	}

	var rb RootsBody
	roots, modes := reloadRoots(2, 40)
	rb.SetAllowedRoots(roots)
	rb.SetRootModes(modes)
	rbb, _ := rb.Append(nil)
	var backR RootsBody
	if err := backR.DecodeExact(rbb); err != nil || len(backR.AllowedRoots) != 2 || len(backR.RootModes) != 2 {
		t.Fatalf("RootsBody round trip: %v %+v", err, backR)
	}
}

func TestAcceptedBitmapOrder(t *testing.T) {
	acc := map[int]bool{0: true, 3: true, 9: true}
	bm := EncodeAcceptedBitmap(10, func(i int) bool { return acc[i] })
	if !bytes.Equal(bm, []byte{0x09, 0x02}) {
		t.Fatalf("bitmap %x, want 0902", bm)
	}
	got, ok := DecodeAcceptedBitmap(bm, 10)
	if !ok || len(got) != 10 {
		t.Fatalf("decode ok=%v len=%d", ok, len(got))
	}
	for i := range got {
		if got[i] != acc[i] {
			t.Fatalf("index %d: %v", i, got[i])
		}
	}
	if bm := EncodeAcceptedBitmap(0, func(int) bool { return true }); len(bm) != 0 {
		t.Fatalf("n=0: %x", bm)
	}
}

func TestAcceptedBitmapWrongLength(t *testing.T) {
	if _, ok := DecodeAcceptedBitmap([]byte{0xff}, 9); ok {
		t.Fatal("a 1-byte bitmap for 9 tasks was accepted")
	}
}

func TestAnswerWithFullBitmapFitsDatagram(t *testing.T) {
	var resp RunnerHelloResponse
	resp.YourRunnerId.Id[0] = 1
	resp.SetDeclined(false)
	resp.SetAcceptedBitmapPresent(true)
	resp.SetReadsStreamedBodies(true)
	resp.SetAcceptedBitmap(EncodeAcceptedBitmap(MaxRunnerTasks, func(int) bool { return true }))
	var rr RunnerRequest
	rr.Kind = RunnerRequestType_RunnerHelloResponse
	if !rr.SetRunnerHelloResponse(resp) {
		t.Fatal("SetRunnerHelloResponse refused")
	}
	b, err := rr.Append([]byte{0})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckControlMessage("udp", 1170, len(b)); err != nil {
		t.Fatal(err)
	}
}
