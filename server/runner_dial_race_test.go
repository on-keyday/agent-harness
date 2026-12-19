package server

import (
	"crypto/ed25519"
	"encoding/hex"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// lastAnswer decodes the last message on conn without t.Fatal, so it may run off the
// test goroutine.
func lastAnswer(conn *fakeConn) (protocol.TaskControlResponse, bool) {
	var resp protocol.TaskControlResponse
	msgs := conn.Sent()
	return resp, len(msgs) > 0 && len(msgs[len(msgs)-1]) > 1 && resp.DecodeExact(msgs[len(msgs)-1][1:]) == nil
}

// A record added through a relay while that relay is removed — by `runner dial rm` or by
// unenrolling its key — must never leave runner-dials.json naming a relay it does not hold:
// LoadRunnerDialStore refuses such a file and the server does not start. Each round races
// the two requests on two connections (as two operators would) and reloads the file.
func TestRunnerDialAddViaRacingTheRelaysRemovalLeavesALoadableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner-dials.json")
	st, err := LoadRunnerDialStore(path)
	if err != nil {
		t.Fatal(err)
	}
	f := newDialVerbFixtureWithStore(t, st)
	op := keyVerbConn(f.h)
	adder, remover := keyVerbConn(f.h), keyVerbConn(f.h)
	relayKey, _, _ := ed25519.GenerateKey(nil)
	guestKey, _, _ := ed25519.GenerateKey(nil)
	relayHex, guestHex := hex.EncodeToString(relayKey), hex.EncodeToString(guestKey)
	f.enroll(t, op, guestKey, "")

	outcomes := map[string]int{}
	const rounds = 300
	for i := 0; i < rounds; i++ {
		byUnenroll := i%2 == 1
		if st := f.enroll(t, op, relayKey, ""); st != protocol.RunnerKeyStatus_Ok && st != protocol.RunnerKeyStatus_AlreadyEnrolled {
			t.Fatalf("round %d: enroll the relay's key: %v", i, st)
		}
		st, relay := dialAdd(t, f, op, relayHex, "", "ws:127.0.0.1:9000-*")
		if st != protocol.RunnerDialStatus_Ok {
			t.Fatalf("round %d: add the relay: %v", i, st)
		}

		addReq := encodeDialAddVia(t, guestHex, relay, "ws:192.0.2.5:7541-*")
		rmReq := encodeUnenroll(t, relayHex[:16])
		if !byUnenroll {
			req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerDialRemove, RequestId: 5}}
			req.SetRunnerDialRemove(protocol.RunnerDialRemoveRequest{Id: relay})
			rmReq = encodeTaskControlRequest(t, req)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		// One side, picked at random, starts up to 300µs late, so that across the rounds the
		// removal lands before, inside and after the add's path whatever the machine's speed
		// (with both starting together the same side tends to win every round).
		late := time.Duration(rand.IntN(300)) * time.Microsecond
		addLate := rand.IntN(2) == 0
		spin := func(d time.Duration) {
			for until := time.Now().Add(d); time.Now().Before(until); {
			}
		}
		go func() {
			defer wg.Done()
			<-start
			if addLate {
				spin(late)
			}
			f.h.Handle(adder, addReq)
		}()
		go func() {
			defer wg.Done()
			<-start
			if !addLate {
				spin(late)
			}
			f.h.Handle(remover, rmReq)
		}()
		close(start)
		wg.Wait()
		var addSt, rmSt protocol.RunnerDialStatus
		if resp, ok := lastAnswer(adder); !ok || resp.RunnerDialAdd() == nil {
			t.Fatalf("round %d: no runner_dial_add answer", i)
		} else {
			addSt = resp.RunnerDialAdd().Status
		}
		if !byUnenroll {
			if resp, ok := lastAnswer(remover); !ok || resp.RunnerDialRemove() == nil {
				t.Fatalf("round %d: no runner_dial_remove answer", i)
			} else {
				rmSt = resp.RunnerDialRemove().Status
			}
		}

		if _, err := LoadRunnerDialStore(path); err != nil {
			t.Fatalf("round %d (removed by %s; add answered %v, rm answered %v): the file no longer loads: %v",
				i, map[bool]string{false: "dial rm", true: "unenroll"}[byUnenroll], addSt, rmSt, err)
		}
		outcomes[map[bool]string{false: "rm ", true: "unenroll "}[byUnenroll]+addSt.String()+"/"+rmSt.String()]++
		// Nor may a dial loop outlive its record.
		for _, row := range f.h.Dials.States() {
			if _, ok := f.h.RunnerDials.Get(row.Id); !ok {
				t.Fatalf("round %d: a dial loop runs for record %08x, which the store no longer has", i, row.Id)
			}
		}

		// Back to an empty store for the next round, dependents first.
		for _, rec := range f.h.RunnerDials.List() {
			if rec.ViaRecord != 0 {
				dialRemove(t, f, op, rec.ID)
			}
		}
		for _, rec := range f.h.RunnerDials.List() {
			dialRemove(t, f, op, rec.ID)
		}
		if n := len(f.h.RunnerDials.List()); n != 0 {
			t.Fatalf("round %d: %d records left after cleanup", i, n)
		}
	}
	t.Logf("outcomes over %d rounds: %v", rounds, outcomes)
	// The race is only exercised if, for each removal, the add both won (ok) and lost
	// (via_record_not_found) in some round.
	for _, mode := range []string{"rm ", "unenroll "} {
		won, lost := 0, 0
		for k, n := range outcomes {
			if strings.HasPrefix(k, mode+protocol.RunnerDialStatus_Ok.String()+"/") {
				won += n
			}
			if strings.HasPrefix(k, mode+protocol.RunnerDialStatus_ViaRecordNotFound.String()+"/") {
				lost += n
			}
		}
		if won == 0 || lost == 0 {
			t.Errorf("%sraces: the add won %d and lost %d rounds; both orders must occur for the test to mean anything", mode, won, lost)
		}
	}
}

func encodeDialAddVia(t *testing.T, keyPrefix string, via uint32, cand string) []byte {
	r := protocol.RunnerDialAddRequest{ViaRecord: via}
	r.SetKeyPrefix([]byte(keyPrefix))
	var c protocol.RunnerDialCandidate
	c.SetText([]byte(cand))
	r.SetCandidates([]protocol.RunnerDialCandidate{c})
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerDialAdd, RequestId: 3}}
	req.SetRunnerDialAdd(r)
	return encodeTaskControlRequest(t, req)
}

func encodeUnenroll(t *testing.T, prefix string) []byte {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerUnenroll, RequestId: 2}}
	r := protocol.RunnerUnenrollRequest{}
	r.SetPrefix([]byte(prefix))
	req.SetRunnerUnenroll(r)
	return encodeTaskControlRequest(t, req)
}
