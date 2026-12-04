package runner

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func okReply() chan connauth.PskAuthReply {
	ch := make(chan connauth.PskAuthReply, 1)
	ch <- connauth.PskAuthReply{Resp: protocol.PskAuthResponse{Status: protocol.PskAuthStatus_Ok}}
	return ch
}

// sentHello decodes the hello of the PskAuthRequest a sink was sent.
func sentHello(t *testing.T, f *fakeSink) protocol.RunnerHello {
	t.Helper()
	if len(f.sent) != 1 {
		t.Fatalf("%d messages sent, want 1", len(f.sent))
	}
	var req protocol.PskAuthRequest
	if err := req.DecodeExact(f.sent[0][1:]); err != nil {
		t.Fatalf("decode PskAuthRequest: %v", err)
	}
	return req.RunnerAuth().Hello
}

func TestHelloStreamedOverBudget(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	roots := make([]string, 20)
	for i := range roots {
		roots[i] = fmt.Sprintf("/home/someone/workspace/project-number-%02d", i)
	}
	cfg := Config{AllowedRoots: roots, MaxTasks: 4, RunnerKey: key, ControlBudgetOverride: 400}
	var f fakeSink
	if _, err := sendRunnerMergedHandshake(context.Background(), f.sink("udp", 400), []byte("tr"), cfg, okReply()); err != nil {
		t.Fatal(err)
	}
	hl := sentHello(t, &f)
	if !hl.BodyStreamed() || !hl.BodiesV2() {
		t.Fatalf("body_streamed=%v bodies_v2=%v", hl.BodyStreamed(), hl.BodiesV2())
	}
	if len(hl.AllowedRoots) != 0 || len(hl.AgentProfiles) != 0 || len(hl.Held.Tasks) != 0 || hl.RootModesPresent() {
		t.Fatal("the inline lists of a streamed hello are not empty")
	}
	if len(f.streams) != 1 || hl.BodyStreamId() == nil || *hl.BodyStreamId() != uint64(f.streams[0].id) {
		t.Fatal("the hello does not name the stream it made")
	}
	var b protocol.RunnerHelloBody
	if err := b.DecodeExact(f.streams[0].buf.Bytes()); err != nil {
		t.Fatalf("body: %v", err)
	}
	if len(b.AllowedRoots) != 20 || len(b.RootModes) != 20 {
		t.Fatalf("body has %d roots, %d modes; want 20", len(b.AllowedRoots), len(b.RootModes))
	}
}

func TestHelloInlineSetsBodiesV2(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	cfg := Config{AllowedRoots: []string{"/srv/repo"}, MaxTasks: 2, RunnerKey: key}
	var f fakeSink
	if _, err := sendRunnerMergedHandshake(context.Background(), f.sink("udp", 1169), []byte("tr"), cfg, okReply()); err != nil {
		t.Fatal(err)
	}
	hl := sentHello(t, &f)
	if hl.BodyStreamed() || !hl.BodiesV2() || len(hl.AllowedRoots) != 1 || len(f.streams) != 0 {
		t.Fatalf("body_streamed=%v bodies_v2=%v roots=%d streams=%d", hl.BodyStreamed(), hl.BodiesV2(), len(hl.AllowedRoots), len(f.streams))
	}
}

// heldThree arms a hold over three live children and reports each one's kill.
func heldThree(t *testing.T) (*TaskRegistry, []string, map[string]*bool) {
	t.Helper()
	reg := NewTaskRegistry()
	ids := []string{"70fbad4a6eb6f1e992be8a669f1bcefd", "c96af19d4f59ff295553120d402b84f0", "0123456789abcdef0123456789abcdef"}
	killed := map[string]*bool{}
	for _, id := range ids {
		k := false
		killed[id] = &k
		reg.put(id, heldEntry(killed[id]))
	}
	reg.arm(protocol.HoldID{}, time.Hour, ids, func() {})
	t.Cleanup(func() { reg.disarm() })
	return reg, ids, killed
}

func answer(t *testing.T, s *Session, r protocol.RunnerHelloResponse) {
	t.Helper()
	req := &protocol.RunnerRequest{Kind: protocol.RunnerRequestType_RunnerHelloResponse}
	req.SetRunnerHelloResponse(r)
	payload, err := req.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	dispatchRunnerRequest(context.Background(), s, nil, appwire.AppKind_RunnerControl, payload)
}

// Review Focus 1: the bitmap is read against the order the hello SENT, not a
// rebuild of the hold's map.
func TestBitmapReadAgainstTheSentOrder(t *testing.T) {
	reg, _, killed := heldThree(t)
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	var f fakeSink
	sentHeld, err := sendRunnerMergedHandshake(context.Background(), f.sink("udp", 1169), []byte("tr"),
		Config{RunnerKey: key, Tasks: reg}, okReply())
	if err != nil || len(sentHeld) != 3 {
		t.Fatalf("sentHeld %d err %v", len(sentHeld), err)
	}
	s := &Session{reg: reg, Now: time.Now, sentHeld: sentHeld}
	var r protocol.RunnerHelloResponse
	r.SetAcceptedBitmapPresent(true)
	r.SetAcceptedBitmap(protocol.EncodeAcceptedBitmap(3, func(i int) bool { return i == 2 }))
	answer(t, s, r)
	keep := hex.EncodeToString(sentHeld[2].Id[:])
	for id, k := range killed {
		if (id == keep) == *k {
			t.Errorf("task %s killed=%v; only %s is accepted", id, *k, keep)
		}
	}
}

// Review Focus 3: a declined answer keeps every child, bitmap or not.
func TestDeclinedBitmapKeepsChildren(t *testing.T) {
	reg, _, killed := heldThree(t)
	s := &Session{reg: reg, Now: time.Now}
	var r protocol.RunnerHelloResponse
	r.SetDeclined(true)
	r.SetAcceptedBitmapPresent(true)
	r.SetAcceptedBitmap(nil)
	answer(t, s, r)
	for id, k := range killed {
		if *k {
			t.Errorf("task %s was killed by a declined answer", id)
		}
	}
}
