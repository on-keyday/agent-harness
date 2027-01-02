package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// buildTestCID is a helper that returns a ConnectionID from a plain string,
// using the same format as the rest of the server package ("ws:host:port-id").
func buildTestCID(s string) objproto.ConnectionID {
	return objproto.MustParseConnectionID(s)
}

// addEntry adds a RunnerEntry directly to the registry for test setup.
func addEntry(reg *Registry, id objproto.ConnectionID, via *RunnerEntry, viaDialAddr objproto.ConnectionID) *RunnerEntry {
	e := &RunnerEntry{
		ID:          id,
		Via:         via,
		ViaDialAddr: viaDialAddr,
		ActiveTasks: make(map[string]struct{}),
	}
	reg.Add(e)
	// Return the live pointer that was stored (not a copy).
	livePtr, _ := reg.GetByConnectionID(id)
	return livePtr
}

// noopSendEstablishRelay is a stub that never gets called; fails the test if called.
func noopSendEstablishRelay(t *testing.T) func(context.Context, *RunnerEntry, protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error) {
	return func(_ context.Context, _ *RunnerEntry, _ protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error) {
		t.Helper()
		t.Fatal("SendEstablishRelay must not be called in this test")
		return protocol.EstablishRelayResponse{}, nil
	}
}

// okSendEstablishRelay is a stub that always returns Ok.
func okSendEstablishRelay() func(context.Context, *RunnerEntry, protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error) {
	return func(_ context.Context, _ *RunnerEntry, _ protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error) {
		return protocol.EstablishRelayResponse{Status: protocol.EstablishRelayStatus_Ok}, nil
	}
}

// TestChainedRelay_Direct: runner with Via==nil returns Direct without calling SendEstablishRelay.
func TestChainedRelay_Direct(t *testing.T) {
	reg := NewRegistry()
	// L has no Via.
	lCID := buildTestCID("ws:127.0.0.1:9001-1")
	addEntry(reg, lCID, nil, objproto.ConnectionID{})

	h := &ChainedRelayHandler{
		Logger:             slog.Default(),
		Registry:           reg,
		SendEstablishRelay: noopSendEstablishRelay(t),
		inFlight:           make(map[chainedRelayKey]struct{}),
	}

	conn := &fakeConn{id: lCID}
	resp := h.Handle(context.Background(), conn, protocol.RequestChainedRelay{SlotId: 42})
	if resp.Status != protocol.ChainedRelayStatus_Direct {
		t.Errorf("expected Direct, got %v", resp.Status)
	}
}

// TestChainedRelay_2Hop: L → P → server. SendEstablishRelay called once for P
// with Target=L.ViaDialAddr and SlotId=42.
func TestChainedRelay_2Hop(t *testing.T) {
	reg := NewRegistry()

	// P: directly registered (no Via).
	pCID := buildTestCID("ws:127.0.0.1:9002-1")
	pEntry := addEntry(reg, pCID, nil, objproto.ConnectionID{})

	// L.ViaDialAddr is the address P uses to forward to L.
	lDialAddr := buildTestCID("ws:10.0.0.1:8540-0")
	lCID := buildTestCID("ws:127.0.0.1:9002-2")
	addEntry(reg, lCID, pEntry, lDialAddr)

	var (
		callCount    int32
		calledEntry  *RunnerEntry
		calledSlot   uint16
		calledTarget protocol.ConnID
		mu           sync.Mutex
	)

	h := &ChainedRelayHandler{
		Logger:   slog.Default(),
		Registry: reg,
		SendEstablishRelay: func(_ context.Context, entry *RunnerEntry, req protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error) {
			mu.Lock()
			atomic.AddInt32(&callCount, 1)
			calledEntry = entry
			calledSlot = req.SlotId
			calledTarget = req.Target
			mu.Unlock()
			return protocol.EstablishRelayResponse{Status: protocol.EstablishRelayStatus_Ok}, nil
		},
		inFlight: make(map[chainedRelayKey]struct{}),
	}

	conn := &fakeConn{id: lCID}
	resp := h.Handle(context.Background(), conn, protocol.RequestChainedRelay{SlotId: 42})
	if resp.Status != protocol.ChainedRelayStatus_Ok {
		t.Fatalf("expected Ok, got %v", resp.Status)
	}
	if n := atomic.LoadInt32(&callCount); n != 1 {
		t.Errorf("expected SendEstablishRelay called 1 time, got %d", n)
	}
	if calledEntry != pEntry {
		t.Errorf("expected SendEstablishRelay called for P entry, got %v", calledEntry)
	}
	if calledSlot != 42 {
		t.Errorf("expected SlotId=42, got %d", calledSlot)
	}
	expectedTarget := protocol.ConnIDFromObjproto(lDialAddr)
	// ConnID contains slices — compare by encoded form.
	expectedBytes, _ := expectedTarget.Append(nil)
	calledBytes, _ := calledTarget.Append(nil)
	if !bytes.Equal(expectedBytes, calledBytes) {
		t.Errorf("expected Target=%v, got %v", expectedTarget, calledTarget)
	}
}

// TestChainedRelay_3Hop_Parallel: L → P → Q → server. Both P and Q receive
// an EstablishRelayRequest. Stubs delay 200ms each. Total time should be
// ~200ms (parallel), not ~400ms (sequential).
func TestChainedRelay_3Hop_Parallel(t *testing.T) {
	reg := NewRegistry()

	// Q: directly registered.
	qCID := buildTestCID("ws:127.0.0.1:9003-1")
	qEntry := addEntry(reg, qCID, nil, objproto.ConnectionID{})

	// P via Q. P.ViaDialAddr is what Q uses for SetProxy.allocate → P's addr.
	pDialAddr := buildTestCID("ws:10.0.0.2:8541-0")
	pCID := buildTestCID("ws:127.0.0.1:9003-2")
	pEntry := addEntry(reg, pCID, qEntry, pDialAddr)

	// L via P. L.ViaDialAddr is what P uses for SetProxy.allocate → L's addr.
	lDialAddr := buildTestCID("ws:10.0.0.3:8542-0")
	lCID := buildTestCID("ws:127.0.0.1:9003-3")
	addEntry(reg, lCID, pEntry, lDialAddr)

	var callCount int32

	h := &ChainedRelayHandler{
		Logger:     slog.Default(),
		Registry:   reg,
		HopTimeout: 5 * time.Second,
		SendEstablishRelay: func(_ context.Context, _ *RunnerEntry, _ protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error) {
			time.Sleep(200 * time.Millisecond)
			atomic.AddInt32(&callCount, 1)
			return protocol.EstablishRelayResponse{Status: protocol.EstablishRelayStatus_Ok}, nil
		},
		inFlight: make(map[chainedRelayKey]struct{}),
	}

	conn := &fakeConn{id: lCID}
	start := time.Now()
	resp := h.Handle(context.Background(), conn, protocol.RequestChainedRelay{SlotId: 7})
	elapsed := time.Since(start)

	if resp.Status != protocol.ChainedRelayStatus_Ok {
		t.Fatalf("expected Ok, got %v", resp.Status)
	}
	if n := atomic.LoadInt32(&callCount); n != 2 {
		t.Errorf("expected SendEstablishRelay called 2 times, got %d", n)
	}
	// Parallel: should complete in ~200ms, not ~400ms.
	if elapsed >= 350*time.Millisecond {
		t.Errorf("expected parallel dispatch (~200ms), but took %v (suggests sequential)", elapsed)
	}
}

// TestChainedRelay_HopFailure: 2-hop chain where the hop returns non-Ok.
// Handle should return HopSetupFailed.
func TestChainedRelay_HopFailure(t *testing.T) {
	reg := NewRegistry()

	pCID := buildTestCID("ws:127.0.0.1:9004-1")
	pEntry := addEntry(reg, pCID, nil, objproto.ConnectionID{})

	lDialAddr := buildTestCID("ws:10.0.0.1:8543-0")
	lCID := buildTestCID("ws:127.0.0.1:9004-2")
	addEntry(reg, lCID, pEntry, lDialAddr)

	h := &ChainedRelayHandler{
		Logger:   slog.Default(),
		Registry: reg,
		SendEstablishRelay: func(_ context.Context, _ *RunnerEntry, _ protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error) {
			return protocol.EstablishRelayResponse{Status: protocol.EstablishRelayStatus_SlotCollision}, nil
		},
		inFlight: make(map[chainedRelayKey]struct{}),
	}

	conn := &fakeConn{id: lCID}
	resp := h.Handle(context.Background(), conn, protocol.RequestChainedRelay{SlotId: 10})
	if resp.Status != protocol.ChainedRelayStatus_HopSetupFailed {
		t.Errorf("expected HopSetupFailed, got %v", resp.Status)
	}
}

// TestChainedRelay_LoopDetection: cyclic Via chain A ↔ B. Handle returns ChainUnwalkable.
func TestChainedRelay_LoopDetection(t *testing.T) {
	reg := NewRegistry()

	// Build two entries with a cycle: A.Via = B, B.Via = A.
	// We need to construct them as pointers before adding to the registry
	// so we can wire the cycle.
	dialAddrA := buildTestCID("ws:10.0.1.1:8550-0")
	dialAddrB := buildTestCID("ws:10.0.1.2:8551-0")

	aCID := buildTestCID("ws:127.0.0.1:9005-1")
	bCID := buildTestCID("ws:127.0.0.1:9005-2")

	entryA := &RunnerEntry{
		ID:          aCID,
		ActiveTasks: make(map[string]struct{}),
		ViaDialAddr: dialAddrA,
	}
	entryB := &RunnerEntry{
		ID:          bCID,
		ActiveTasks: make(map[string]struct{}),
		ViaDialAddr: dialAddrB,
	}
	// Create the cycle.
	entryA.Via = entryB
	entryB.Via = entryA

	reg.Add(entryA)
	reg.Add(entryB)

	h := &ChainedRelayHandler{
		Logger:             slog.Default(),
		Registry:           reg,
		SendEstablishRelay: noopSendEstablishRelay(t),
		inFlight:           make(map[chainedRelayKey]struct{}),
	}

	// Request from A — its Via chain loops through B → A → ...
	conn := &fakeConn{id: aCID}
	resp := h.Handle(context.Background(), conn, protocol.RequestChainedRelay{SlotId: 99})
	if resp.Status != protocol.ChainedRelayStatus_ChainUnwalkable {
		t.Errorf("expected ChainUnwalkable, got %v", resp.Status)
	}
}

// TestChainedRelay_3NodeCycle: cyclic Via chain A → B → C → A (3-node cycle).
// Handle returns ChainUnwalkable and SendEstablishRelay is never called.
func TestChainedRelay_3NodeCycle(t *testing.T) {
	reg := NewRegistry()

	dialAddrA := buildTestCID("ws:10.0.2.1:8560-0")
	dialAddrB := buildTestCID("ws:10.0.2.2:8561-0")
	dialAddrC := buildTestCID("ws:10.0.2.3:8562-0")

	aCID := buildTestCID("ws:127.0.0.1:9007-1")
	bCID := buildTestCID("ws:127.0.0.1:9007-2")
	cCID := buildTestCID("ws:127.0.0.1:9007-3")

	entryA := &RunnerEntry{
		ID:          aCID,
		ActiveTasks: make(map[string]struct{}),
		ViaDialAddr: dialAddrA,
	}
	entryB := &RunnerEntry{
		ID:          bCID,
		ActiveTasks: make(map[string]struct{}),
		ViaDialAddr: dialAddrB,
	}
	entryC := &RunnerEntry{
		ID:          cCID,
		ActiveTasks: make(map[string]struct{}),
		ViaDialAddr: dialAddrC,
	}
	// Wire 3-node cycle: A.Via=B, B.Via=C, C.Via=A.
	entryA.Via = entryB
	entryB.Via = entryC
	entryC.Via = entryA

	reg.Add(entryA)
	reg.Add(entryB)
	reg.Add(entryC)

	h := &ChainedRelayHandler{
		Logger:             slog.Default(),
		Registry:           reg,
		SendEstablishRelay: noopSendEstablishRelay(t),
		inFlight:           make(map[chainedRelayKey]struct{}),
	}

	// Request from A — its Via chain loops B → C → A → ...
	conn := &fakeConn{id: aCID}
	resp := h.Handle(context.Background(), conn, protocol.RequestChainedRelay{SlotId: 99})
	if resp.Status != protocol.ChainedRelayStatus_ChainUnwalkable {
		t.Errorf("expected ChainUnwalkable, got %v", resp.Status)
	}
}

// TestChainedRelay_AnotherInFlight: a second concurrent Handle for the SAME
// slot from the same runner returns AnotherInFlight immediately, while one for
// another slot proceeds alongside it. Every answer echoes its slot. After the
// first completes, a third call works normally.
func TestChainedRelay_AnotherInFlight(t *testing.T) {
	reg := NewRegistry()

	pCID := buildTestCID("ws:127.0.0.1:9006-1")
	pEntry := addEntry(reg, pCID, nil, objproto.ConnectionID{})

	lDialAddr := buildTestCID("ws:10.0.0.1:8560-0")
	lCID := buildTestCID("ws:127.0.0.1:9006-2")
	addEntry(reg, lCID, pEntry, lDialAddr)

	// blockCh holds the first Handle call until the test releases it.
	blockCh := make(chan struct{})
	var firstDone atomic.Bool

	h := &ChainedRelayHandler{
		Logger:   slog.Default(),
		Registry: reg,
		SendEstablishRelay: func(_ context.Context, _ *RunnerEntry, _ protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error) {
			<-blockCh // block until test releases
			return protocol.EstablishRelayResponse{Status: protocol.EstablishRelayStatus_Ok}, nil
		},
		inFlight: make(map[chainedRelayKey]struct{}),
	}

	conn := &fakeConn{id: lCID}

	// Start the first call in the background.
	firstRespCh := make(chan protocol.ChainedRelayResponse, 1)
	go func() {
		r := h.Handle(context.Background(), conn, protocol.RequestChainedRelay{SlotId: 1})
		firstDone.Store(true)
		firstRespCh <- r
	}()

	// Give the goroutine time to enter Handle and register in-flight.
	time.Sleep(20 * time.Millisecond)

	// Second call for the same slot from the same conn: AnotherInFlight, at once.
	second := h.Handle(context.Background(), conn, protocol.RequestChainedRelay{SlotId: 1})
	if second.Status != protocol.ChainedRelayStatus_AnotherInFlight || second.SlotId != 1 {
		t.Errorf("expected AnotherInFlight for slot 1, got %v for slot %d", second.Status, second.SlotId)
	}
	if firstDone.Load() {
		t.Error("first call should still be in flight when second is checked")
	}

	// A call for another slot is not refused: it walks the chain too.
	otherRespCh := make(chan protocol.ChainedRelayResponse, 1)
	go func() {
		otherRespCh <- h.Handle(context.Background(), conn, protocol.RequestChainedRelay{SlotId: 2})
	}()

	// Release both.
	close(blockCh)
	first := <-firstRespCh
	if first.Status != protocol.ChainedRelayStatus_Ok || first.SlotId != 1 {
		t.Errorf("expected Ok for slot 1 after release, got %v for slot %d", first.Status, first.SlotId)
	}
	other := <-otherRespCh
	if other.Status != protocol.ChainedRelayStatus_Ok || other.SlotId != 2 {
		t.Errorf("expected Ok for slot 2, got %v for slot %d", other.Status, other.SlotId)
	}

	// Third call should work now (no in-flight guard blocking it).
	// Wire a fresh stub that returns Ok immediately.
	h.SendEstablishRelay = okSendEstablishRelay()
	third := h.Handle(context.Background(), conn, protocol.RequestChainedRelay{SlotId: 3})
	if third.Status != protocol.ChainedRelayStatus_Ok {
		t.Errorf("expected Ok for third call, got %v", third.Status)
	}
}

// A relay that came back on a new connection is asked on that one. The runners
// behind it can keep their own connections through its reconnect, and their
// entries still hold the relay's old one.
func TestChainedRelay_RelayReconnected(t *testing.T) {
	named := func(s string) protocol.RunnerID { return makeProtoRunnerID(t, s) }
	add := func(reg *Registry, id string, who string, via *RunnerEntry, dialed string) *RunnerEntry {
		t.Helper()
		e := &RunnerEntry{ID: buildTestCID(id), Identity: named(who), Via: via}
		if dialed != "" {
			e.ViaDialAddr = buildTestCID(dialed)
		}
		if _, err := reg.Add(e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	ask := func(reg *Registry, l *RunnerEntry) (protocol.ChainedRelayStatus, map[objproto.ConnectionID]string) {
		t.Helper()
		var mu sync.Mutex
		asked := map[objproto.ConnectionID]string{}
		h := NewChainedRelayHandler(slog.Default(), reg, func(_ context.Context, e *RunnerEntry, req protocol.EstablishRelayRequest) (protocol.EstablishRelayResponse, error) {
			mu.Lock()
			asked[e.ID] = req.Target.ToObjproto().String()
			mu.Unlock()
			if _, connected := reg.Get(e.ID); !connected {
				return protocol.EstablishRelayResponse{}, errors.New("no active connection")
			}
			return protocol.EstablishRelayResponse{Status: protocol.EstablishRelayStatus_Ok}, nil
		})
		resp := h.Handle(context.Background(), &fakeConn{id: l.ID}, protocol.RequestChainedRelay{SlotId: 42})
		return resp.Status, asked
	}

	t.Run("one relay", func(t *testing.T) {
		reg := NewRegistry()
		old := add(reg, "ws:127.0.0.1:9002-1", "P", nil, "")
		l := add(reg, "ws:127.0.0.1:9002-2", "L", old, "ws:10.0.0.1:8540-0")
		reg.Remove(old.ID)
		now := add(reg, "ws:127.0.0.1:9002-3", "P", nil, "")
		status, asked := ask(reg, l)
		if status != protocol.ChainedRelayStatus_Ok || len(asked) != 1 || asked[now.ID] != l.ViaDialAddr.String() {
			t.Fatalf("status %v, asked %v; want ok, only %v, for %v", status, asked, now.ID, l.ViaDialAddr)
		}
	})

	// The way up continues from where the relay is now, not from where it was.
	t.Run("the relay is behind another one since", func(t *testing.T) {
		reg := NewRegistry()
		q := add(reg, "ws:127.0.0.1:9003-1", "Q", nil, "")
		old := add(reg, "ws:127.0.0.1:9002-1", "P", nil, "")
		l := add(reg, "ws:127.0.0.1:9002-2", "L", old, "ws:10.0.0.1:8540-0")
		reg.Remove(old.ID)
		now := add(reg, "ws:127.0.0.1:9003-3", "P", q, "ws:10.0.0.2:8540-0")
		status, asked := ask(reg, l)
		if status != protocol.ChainedRelayStatus_Ok || len(asked) != 2 ||
			asked[now.ID] != l.ViaDialAddr.String() || asked[q.ID] != now.ViaDialAddr.String() {
			t.Fatalf("status %v, asked %v", status, asked)
		}
	})

	t.Run("a relay that is gone fails the request", func(t *testing.T) {
		reg := NewRegistry()
		old := add(reg, "ws:127.0.0.1:9002-1", "P", nil, "")
		l := add(reg, "ws:127.0.0.1:9002-2", "L", old, "ws:10.0.0.1:8540-0")
		reg.Remove(old.ID)
		if status, _ := ask(reg, l); status != protocol.ChainedRelayStatus_HopSetupFailed {
			t.Fatalf("status %v, want hop_setup_failed", status)
		}
	})
}
