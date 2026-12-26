package server

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// newDialVerbFixture: the key-verb fixture plus a dial store and a manager
// whose dials always fail, so a test sees the handler's decisions and none of
// the network.
func newDialVerbFixture(t *testing.T) *keyVerbFixture {
	t.Helper()
	st, _ := LoadRunnerDialStore("")
	return newDialVerbFixtureWithStore(t, st)
}

func newDialVerbFixtureWithStore(t *testing.T, st *RunnerDialStore) *keyVerbFixture {
	t.Helper()
	f := newKeyVerbFixture(t)
	f.h.RunnerDials = st
	f.h.DialLegs = func(transport string) bool { return transport == "ws" }
	f.h.Dials = newDialManager(dialManagerConfig{
		Store: f.h.RunnerDials, Keys: f.keys, Registry: f.h.Registry,
		Dial: func(context.Context, objproto.ConnectionID, *DialOrigin) error {
			return errors.New("no network in this test")
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f.h.Dials.Start(ctx)
	return f
}

func dialAdd(t *testing.T, f *keyVerbFixture, conn *fakeConn, keyPrefix, label string, cands ...string) (protocol.RunnerDialStatus, uint32) {
	t.Helper()
	return dialAddVia(t, f, conn, keyPrefix, label, 0, cands...)
}

func dialAddVia(t *testing.T, f *keyVerbFixture, conn *fakeConn, keyPrefix, label string, via uint32, cands ...string) (protocol.RunnerDialStatus, uint32) {
	t.Helper()
	r := protocol.RunnerDialAddRequest{ViaRecord: via}
	r.SetKeyPrefix([]byte(keyPrefix))
	r.SetLabel([]byte(label))
	cs := make([]protocol.RunnerDialCandidate, len(cands))
	for i, c := range cands {
		cs[i].SetText([]byte(c))
	}
	r.SetCandidates(cs)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerDialAdd, RequestId: 3}}
	req.SetRunnerDialAdd(r)
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	resp := lastTaskControlResponse(t, conn)
	a := resp.RunnerDialAdd()
	if a == nil {
		t.Fatalf("no runner_dial_add answer: %v", resp.Kind)
	}
	return a.Status, a.Id
}

func TestRunnerDialAddValidates(t *testing.T) {
	f := newDialVerbFixture(t)
	op := keyVerbConn(f.h)
	k1, _, _ := ed25519.GenerateKey(nil)
	k2 := append(ed25519.PublicKey(nil), k1...)
	k2[31] ^= 1 // shares a long prefix with k1
	for _, k := range []ed25519.PublicKey{k1, k2} {
		if st := f.enroll(t, op, k, ""); st != protocol.RunnerKeyStatus_Ok {
			t.Fatalf("enroll: %v", st)
		}
	}
	full := hex.EncodeToString(k1)
	long := strings.Repeat("x", 65)
	nine := make([]string, 9)
	for i := range nine {
		nine[i] = "ws:127.0.0.1:" + itoa(9000+i) + "-*"
	}
	big := make([]string, 3)
	for i := range big { // 3 x ~200 bytes > 512
		big[i] = "ws:" + strings.Repeat("h", 190) + ".example:" + itoa(9000+i) + "-*"
	}
	cases := []struct {
		name   string
		prefix string
		label  string
		cands  []string
		want   protocol.RunnerDialStatus
	}{
		{"no candidates", full, "", nil, protocol.RunnerDialStatus_InvalidCandidates},
		{"nine candidates", full, "", nine, protocol.RunnerDialStatus_InvalidCandidates},
		{"over 512 bytes", full, "", big, protocol.RunnerDialStatus_InvalidCandidates},
		{"label over 64", full, long, []string{"ws:127.0.0.1:9100-*"}, protocol.RunnerDialStatus_InvalidCandidates},
		{"unparsable", full, "", []string{"not-a-cid"}, protocol.RunnerDialStatus_InvalidCandidates},
		{"unknown key", "00000000", "", []string{"ws:127.0.0.1:9101-*"}, protocol.RunnerDialStatus_KeyNotFound},
		{"short prefix", full[:7], "", []string{"ws:127.0.0.1:9102-*"}, protocol.RunnerDialStatus_KeyNotFound},
		{"ambiguous key", full[:62], "", []string{"ws:127.0.0.1:9103-*"}, protocol.RunnerDialStatus_AmbiguousKey},
	}
	for _, c := range cases {
		if st, _ := dialAdd(t, f, op, c.prefix, c.label, c.cands...); st != c.want {
			t.Errorf("%s: %v, want %v", c.name, st, c.want)
		}
	}
	if n := len(f.h.RunnerDials.List()); n != 0 {
		t.Fatalf("%d records stored by refused adds", n)
	}

	st, id := dialAdd(t, f, op, full, "aws", "ws:runner.example:8540-*", "ws:127.0.0.1:8540-*")
	if st != protocol.RunnerDialStatus_Ok || id == 0 {
		t.Fatalf("ok add: %v id=%d", st, id)
	}
	rec, ok := f.h.RunnerDials.Get(id)
	if !ok || rec.Label != "aws" || !rec.Key.Equal(k1) || rec.AddedBy != "operator" || len(rec.Candidates) != 2 {
		t.Fatalf("stored %+v", rec)
	}
	if st, _ := dialAdd(t, f, op, full, "", "ws:127.0.0.1:8540-*"); st != protocol.RunnerDialStatus_DuplicateCandidate {
		t.Fatalf("same candidate text again: %v, want duplicate_candidate", st)
	}
}

func TestRunnerDialAddRefusesTransportWithoutLeg(t *testing.T) {
	f := newDialVerbFixture(t)
	op := keyVerbConn(f.h)
	k, _, _ := ed25519.GenerateKey(nil)
	f.enroll(t, op, k, "")
	if st, _ := dialAdd(t, f, op, hex.EncodeToString(k), "", "udp:127.0.0.1:8541-*"); st != protocol.RunnerDialStatus_InvalidCandidates {
		t.Fatalf("udp candidate on a ws-only server: %v, want invalid_candidates", st)
	}
}

func TestRunnerDialCapabilities(t *testing.T) {
	for _, k := range []protocol.TaskControlKind{protocol.TaskControlKind_RunnerDialAdd,
		protocol.TaskControlKind_RunnerDialList, protocol.TaskControlKind_RunnerDialRemove} {
		if got := requiredCapOf(k); got != protocol.Capability_RunnerAdmin {
			t.Errorf("%v gated on %v, want runner_admin", k, got)
		}
	}
	f := newDialVerbFixture(t)
	op := keyVerbConn(f.h)
	k, _, _ := ed25519.GenerateKey(nil)
	f.enroll(t, op, k, "")
	// A task holding runner_enroll but not runner_admin is refused.
	agent := keyVerbConn(f.h)
	tid := f.h.Tasks.Create("r", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_RunnerEnroll}, "")
	f.h.recordIdentity(agent.ConnectionID(), f.h.connGenOf(agent.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, tid), [32]byte{}))
	r := protocol.RunnerDialAddRequest{}
	r.SetKeyPrefix([]byte(hex.EncodeToString(k)))
	r.SetCandidates([]protocol.RunnerDialCandidate{{}})
	r.Candidates[0].SetText([]byte("ws:127.0.0.1:9200-*"))
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerDialAdd, RequestId: 1}}
	req.SetRunnerDialAdd(r)
	f.h.Handle(agent, encodeTaskControlRequest(t, req))
	if resp := lastTaskControlResponse(t, agent); resp.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Fatalf("runner_enroll alone added a dial record: %v", resp.Kind)
	}
	if n := len(f.h.RunnerDials.List()); n != 0 {
		t.Fatal("the record was stored despite the denial")
	}
}

func dialList(t *testing.T, f *keyVerbFixture, conn *fakeConn) []protocol.RunnerDialRow {
	t.Helper()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerDialList, RequestId: 4}}
	req.SetRunnerDialList(protocol.RunnerDialListRequest{})
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	resp := lastTaskControlResponse(t, conn)
	l := resp.RunnerDialList()
	if l == nil {
		t.Fatalf("no runner_dial_list answer: %v", resp.Kind)
	}
	var body protocol.RunnerDialListBody
	if err := body.DecodeExact(conn.sendStreamBytes(t, l.StreamId)); err != nil {
		t.Fatal(err)
	}
	return body.Rows
}

func TestRunnerDialListAndRemove(t *testing.T) {
	f := newDialVerbFixture(t)
	op := keyVerbConn(f.h)
	k, _, _ := ed25519.GenerateKey(nil)
	f.enroll(t, op, k, "")
	_, id := dialAdd(t, f, op, hex.EncodeToString(k), "aws", "ws:127.0.0.1:9300-*")
	rows := dialList(t, f, op)
	if len(rows) != 1 || rows[0].Id != id || string(rows[0].Label) != "aws" || string(rows[0].AddedBy) != "operator" {
		t.Fatalf("rows %+v", rows)
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerDialRemove, RequestId: 5}}
	req.SetRunnerDialRemove(protocol.RunnerDialRemoveRequest{Id: id})
	removeStatus := func() protocol.RunnerDialStatus {
		f.h.Handle(op, encodeTaskControlRequest(t, req))
		resp := lastTaskControlResponse(t, op)
		r := resp.RunnerDialRemove()
		if r == nil {
			t.Fatalf("no runner_dial_remove answer: %v", resp.Kind)
		}
		return r.Status
	}
	if st := removeStatus(); st != protocol.RunnerDialStatus_Ok {
		t.Fatalf("remove: %v", st)
	}
	if st := removeStatus(); st != protocol.RunnerDialStatus_NotFound {
		t.Fatalf("second remove: %v", st)
	}
	if rows := dialList(t, f, op); len(rows) != 0 {
		t.Fatalf("after remove: %+v", rows)
	}
}

func TestUnenrollRemovesBoundRecords(t *testing.T) {
	f := newDialVerbFixture(t)
	op := keyVerbConn(f.h)
	k, _, _ := ed25519.GenerateKey(nil)
	other, _, _ := ed25519.GenerateKey(nil)
	f.enroll(t, op, k, "")
	f.enroll(t, op, other, "")
	_, a := dialAdd(t, f, op, hex.EncodeToString(k), "", "ws:127.0.0.1:9400-*")
	_, b := dialAdd(t, f, op, hex.EncodeToString(k), "", "ws:127.0.0.1:9401-*")
	_, keep := dialAdd(t, f, op, hex.EncodeToString(other), "", "ws:127.0.0.1:9402-*")
	st, body := f.unenroll(t, op, hex.EncodeToString(k)[:8], false)
	if st != protocol.RunnerKeyStatus_Ok || body == nil {
		t.Fatalf("unenroll: %v", st)
	}
	got := map[uint32]bool{}
	for _, id := range body.RemovedDials {
		got[id] = true
	}
	if len(got) != 2 || !got[a] || !got[b] {
		t.Fatalf("removed_dials = %v, want %d and %d", body.RemovedDials, a, b)
	}
	if l := f.h.RunnerDials.List(); len(l) != 1 || l[0].ID != keep {
		t.Fatalf("left %+v", l)
	}
	if f.h.Dials.running(a) || f.h.Dials.running(b) {
		t.Fatal("the removed records' loops still run")
	}
}

func TestRunnerDialAddStoresCanonicalURL(t *testing.T) {
	f := newDialVerbFixture(t)
	f.h.DialLegs = func(tr string) bool { return tr == "ws" || tr == "wss" }
	op := keyVerbConn(f.h)
	k, _, _ := ed25519.GenerateKey(nil)
	f.enroll(t, op, k, "")
	full := hex.EncodeToString(k)
	st, id := dialAdd(t, f, op, full, "", "WSS://Agent-1.Example.COM:443/ws")
	if st != protocol.RunnerDialStatus_Ok {
		t.Fatalf("URL add: %v", st)
	}
	rec, _ := f.h.RunnerDials.Get(id)
	if len(rec.Candidates) != 1 || rec.Candidates[0] != "wss://agent-1.example.com/ws" {
		t.Fatalf("stored %q, want the canonical wss://agent-1.example.com/ws", rec.Candidates)
	}
	if st, _ := dialAdd(t, f, op, full, "", "wss://agent-1.example.com:443/ws"); st != protocol.RunnerDialStatus_DuplicateCandidate {
		t.Fatalf("another spelling of the same URL: %v, want duplicate_candidate", st)
	}
	if st, _ := dialAdd(t, f, op, full, "", "wss://agent-2.example.com/ws?token=x"); st != protocol.RunnerDialStatus_InvalidCandidates {
		t.Fatalf("URL with a query: %v, want invalid_candidates", st)
	}
	f.h.DialLegs = func(tr string) bool { return tr == "udp" }
	if st, _ := dialAdd(t, f, op, full, "", "wss://agent-3.example.com/ws"); st != protocol.RunnerDialStatus_InvalidCandidates {
		t.Fatalf("URL on a server with no WebSocket leg: %v, want invalid_candidates", st)
	}
}

func TestDialLegsWSS(t *testing.T) {
	for _, c := range []struct {
		cfg  Config
		want bool
	}{
		{Config{Addr: "127.0.0.1:0"}, true},
		{Config{UDPAddr: "127.0.0.1:0"}, false},
	} {
		s := New(c.cfg)
		if got := s.taskHandler.DialLegs("wss"); got != c.want {
			t.Errorf("Addr=%q: DialLegs(wss) = %v, want %v", c.cfg.Addr, got, c.want)
		}
		if got := s.taskHandler.DialLegs("ws"); got != c.want {
			t.Errorf("Addr=%q: DialLegs(ws) = %v, want %v", c.cfg.Addr, got, c.want)
		}
		if (s.wsTargets != nil) != c.want {
			t.Errorf("Addr=%q: wsTargets = %v, want present=%v", c.cfg.Addr, s.wsTargets, c.want)
		}
	}
}

func dialRemove(t *testing.T, f *keyVerbFixture, conn *fakeConn, id uint32) protocol.RunnerDialStatus {
	t.Helper()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerDialRemove, RequestId: 5}}
	req.SetRunnerDialRemove(protocol.RunnerDialRemoveRequest{Id: id})
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	resp := lastTaskControlResponse(t, conn)
	r := resp.RunnerDialRemove()
	if r == nil {
		t.Fatal("no runner_dial_remove answer")
	}
	return r.Status
}

// A record may name another record whose runner relays for it
// (docs/superpowers/specs/2026-12-17-dial-record-via-record-design.md).
func TestRunnerDialAddViaRecord(t *testing.T) {
	f := newDialVerbFixture(t)
	op := keyVerbConn(f.h)
	relayKey, _, _ := ed25519.GenerateKey(nil)
	guestKey, _, _ := ed25519.GenerateKey(nil)
	f.enroll(t, op, relayKey, "")
	f.enroll(t, op, guestKey, "")
	relayHex, guestHex := hex.EncodeToString(relayKey), hex.EncodeToString(guestKey)
	_, relay := dialAdd(t, f, op, relayHex, "relay", "ws:127.0.0.1:9000-*")

	// The server's own dial legs are the wrong endpoint for a relayed candidate: with none
	// at all the add still succeeds.
	f.h.DialLegs = func(string) bool { return false }
	st, via := dialAddVia(t, f, op, guestHex, "guest", relay, "ws:192.0.2.5:7541-*")
	if st != protocol.RunnerDialStatus_Ok {
		t.Fatalf("add via a record: %v", st)
	}
	if rec, _ := f.h.RunnerDials.Get(via); rec.ViaRecord != relay {
		t.Fatalf("stored ViaRecord = %d, want %d", rec.ViaRecord, relay)
	}
	f.h.DialLegs = func(tr string) bool { return tr == "ws" }

	for _, c := range []struct {
		name string
		via  uint32
		cand string
		want protocol.RunnerDialStatus
	}{
		{"no such record", 0xdeadbeef, "ws:192.0.2.6:1-*", protocol.RunnerDialStatus_ViaRecordNotFound},
		// A relayed record may be a relay itself (a chain): the same candidate rules hold there.
		{"a host name behind a relayed record", via, "ws:runner.example:1-*", protocol.RunnerDialStatus_ViaRecordInvalidCandidates},
		{"a host name", relay, "ws:runner.example:1-*", protocol.RunnerDialStatus_ViaRecordInvalidCandidates},
		{"a URL", relay, "wss://agent.example.com/ws", protocol.RunnerDialStatus_ViaRecordInvalidCandidates},
		// The id of a relayed candidate is the slot it takes on the relay; a fixed one would
		// give two records the same slot.
		{"a fixed id", relay, "ws:192.0.2.7:7541-7", protocol.RunnerDialStatus_ViaRecordInvalidCandidates},
		{"the same text under the same relay", relay, "ws:192.0.2.5:7541-*", protocol.RunnerDialStatus_DuplicateCandidate},
	} {
		if got, _ := dialAddVia(t, f, op, guestHex, "", c.via, c.cand); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// The same text dialled directly, or behind another relay, is another candidate.
	if got, _ := dialAdd(t, f, op, guestHex, "", "ws:192.0.2.5:7541-*"); got != protocol.RunnerDialStatus_Ok {
		t.Errorf("the same text dialled directly: %v, want ok", got)
	}
}

func TestRunnerDialRemoveRefusedWhileOthersNameItAsTheirRelay(t *testing.T) {
	f := newDialVerbFixture(t)
	op := keyVerbConn(f.h)
	k, _, _ := ed25519.GenerateKey(nil)
	f.enroll(t, op, k, "")
	hexk := hex.EncodeToString(k)
	_, relay := dialAdd(t, f, op, hexk, "relay", "ws:127.0.0.1:9000-*")
	_, dep := dialAddVia(t, f, op, hexk, "dep", relay, "ws:192.0.2.5:7541-*")
	if st := dialRemove(t, f, op, relay); st != protocol.RunnerDialStatus_ViaRecordInUse {
		t.Fatalf("remove a depended-on record: %v, want via_record_in_use", st)
	}
	if _, ok := f.h.RunnerDials.Get(relay); !ok {
		t.Fatal("the relay record was removed despite the refusal")
	}
	if st := dialRemove(t, f, op, dep); st != protocol.RunnerDialStatus_Ok {
		t.Fatalf("remove the dependent: %v", st)
	}
	if st := dialRemove(t, f, op, relay); st != protocol.RunnerDialStatus_Ok {
		t.Fatalf("remove the relay once nothing names it: %v", st)
	}
}

func TestUnenrollOfTheRelaysKeyRemovesItsDependentsAndListsThem(t *testing.T) {
	f := newDialVerbFixture(t)
	op := keyVerbConn(f.h)
	relayKey, _, _ := ed25519.GenerateKey(nil)
	guestKey, _, _ := ed25519.GenerateKey(nil)
	f.enroll(t, op, relayKey, "")
	f.enroll(t, op, guestKey, "")
	_, relay := dialAdd(t, f, op, hex.EncodeToString(relayKey), "", "ws:127.0.0.1:9000-*")
	_, dep := dialAddVia(t, f, op, hex.EncodeToString(guestKey), "", relay, "ws:192.0.2.5:7541-*")
	st, body := f.unenroll(t, op, hex.EncodeToString(relayKey)[:8], false)
	if st != protocol.RunnerKeyStatus_Ok || body == nil {
		t.Fatalf("unenroll: %v", st)
	}
	got := map[uint32]bool{}
	for _, id := range body.RemovedDials {
		got[id] = true
	}
	if len(got) != 2 || !got[relay] || !got[dep] {
		t.Fatalf("removed_dials = %v, want the relay %d and its dependent %d", body.RemovedDials, relay, dep)
	}
	if f.h.Dials.running(dep) {
		t.Fatal("the dependent's loop still runs")
	}
}

// A chain of relay records has no depth limit: the verb accepts a record through a relayed
// record, and one through that. (Until 2026-12-20 the second add answered via_record_has_via;
// the status keeps its number on the wire and this server no longer returns it.)
func TestRunnerDialAddAcceptsARecordThroughARelayedRecord(t *testing.T) {
	f := newDialVerbFixture(t)
	op := keyVerbConn(f.h)
	k, _, _ := ed25519.GenerateKey(nil)
	f.enroll(t, op, k, "")
	hexk := hex.EncodeToString(k)
	_, via := dialAdd(t, f, op, hexk, "a", "ws:127.0.0.1:9000-*")
	for i, cand := range []string{"ws:192.0.2.5:7541-*", "ws:192.0.2.6:7541-*", "ws:192.0.2.7:7541-*"} {
		st, id := dialAddVia(t, f, op, hexk, "", via, cand)
		if st != protocol.RunnerDialStatus_Ok {
			t.Fatalf("a record through %d relay record(s): %v, want ok", i+1, st)
		}
		if rec, _ := f.h.RunnerDials.Get(id); rec.ViaRecord != via {
			t.Fatalf("stored ViaRecord = %08x, want %08x", rec.ViaRecord, via)
		}
		if !f.h.Dials.running(id) {
			t.Fatalf("the record through %d relay record(s) has no loop", i+1)
		}
		via = id
	}
}

// In a chain a <- b <- c, rm refuses the middle record as it refuses the first (c names b),
// and unenrolling a's key removes all three and lists them.
func TestRemoveAndUnenrollInAChainOfThree(t *testing.T) {
	f := newDialVerbFixture(t)
	op := keyVerbConn(f.h)
	var hexes []string
	for i := 0; i < 3; i++ {
		k, _, _ := ed25519.GenerateKey(nil)
		f.enroll(t, op, k, "")
		hexes = append(hexes, hex.EncodeToString(k))
	}
	_, a := dialAdd(t, f, op, hexes[0], "a", "ws:127.0.0.1:9000-*")
	_, b := dialAddVia(t, f, op, hexes[1], "b", a, "ws:192.0.2.5:7541-*")
	_, c := dialAddVia(t, f, op, hexes[2], "c", b, "ws:192.0.2.6:7541-*")
	for _, id := range []uint32{a, b} {
		if st := dialRemove(t, f, op, id); st != protocol.RunnerDialStatus_ViaRecordInUse {
			t.Fatalf("remove %08x, which a record goes through: %v, want via_record_in_use", id, st)
		}
	}
	for _, id := range []uint32{a, b, c} {
		if !f.h.Dials.running(id) {
			t.Fatalf("a refused removal stopped the loop of %08x", id)
		}
	}
	st, body := f.unenroll(t, op, hexes[0][:8], false)
	if st != protocol.RunnerKeyStatus_Ok || body == nil {
		t.Fatalf("unenroll: %v", st)
	}
	got := map[uint32]bool{}
	for _, id := range body.RemovedDials {
		got[id] = true
	}
	if len(got) != 3 || !got[a] || !got[b] || !got[c] {
		t.Fatalf("removed_dials = %v, want %08x, %08x and %08x", body.RemovedDials, a, b, c)
	}
	for _, id := range []uint32{a, b, c} {
		if f.h.Dials.running(id) {
			t.Fatalf("the loop of %08x still runs", id)
		}
	}
}
