package protocol

import (
	"bytes"
	"testing"
)

// A dial record may name another record whose runner relays for it
// (docs/superpowers/specs/2026-12-17-dial-record-via-record-design.md). The id is
// appended to the add request and to the list row; 0 means no relay.

func TestRunnerDialAddRequestCarriesTheViaRecord(t *testing.T) {
	for _, via := range []uint32{0, 7, 0xdeadbeef} {
		in := RunnerDialAddRequest{ViaRecord: via}
		in.SetKeyPrefix([]byte("3f9c01ab"))
		in.SetLabel([]byte("guest"))
		c := RunnerDialCandidate{}
		c.SetText([]byte("ws:192.0.2.5:7541-*"))
		in.SetCandidates([]RunnerDialCandidate{c})
		enc, err := in.Append(nil)
		if err != nil {
			t.Fatalf("via %d: encode: %v", via, err)
		}
		var got RunnerDialAddRequest
		if _, err := got.Decode(enc); err != nil {
			t.Fatalf("via %d: decode: %v", via, err)
		}
		if got.ViaRecord != via {
			t.Errorf("ViaRecord = %d, want %d", got.ViaRecord, via)
		}
		if !bytes.Equal(got.KeyPrefix, []byte("3f9c01ab")) || len(got.Candidates) != 1 ||
			!bytes.Equal(got.Candidates[0].Text, []byte("ws:192.0.2.5:7541-*")) {
			t.Errorf("via %d: the rest of the request did not survive: %+v", via, got)
		}
	}
}

func TestRunnerDialRowCarriesTheViaRecord(t *testing.T) {
	for _, via := range []uint32{0, 9} {
		in := RunnerDialRow{Id: 3, ViaRecord: via}
		in.SetLabel([]byte("guest"))
		enc, err := in.Append(nil)
		if err != nil {
			t.Fatalf("via %d: encode: %v", via, err)
		}
		var got RunnerDialRow
		if _, err := got.Decode(enc); err != nil {
			t.Fatalf("via %d: decode: %v", via, err)
		}
		if got.ViaRecord != via || got.Id != 3 {
			t.Errorf("row = id %d via %d, want id 3 via %d", got.Id, got.ViaRecord, via)
		}
	}
}

func TestRunnerDialStatusesForViaRecordsFollowTheOldOnes(t *testing.T) {
	// Appended, so every number a client already knows keeps its meaning.
	if RunnerDialStatus_StoreFailed != 6 {
		t.Fatalf("store_failed moved to %d", RunnerDialStatus_StoreFailed)
	}
	seen := map[RunnerDialStatus]string{}
	for name, s := range map[string]RunnerDialStatus{
		"via_record_not_found":          RunnerDialStatus_ViaRecordNotFound,
		"via_record_has_via":            RunnerDialStatus_ViaRecordHasVia,
		"via_record_invalid_candidates": RunnerDialStatus_ViaRecordInvalidCandidates,
		"via_record_in_use":             RunnerDialStatus_ViaRecordInUse,
	} {
		if s <= RunnerDialStatus_StoreFailed {
			t.Errorf("%s = %d, want a number after store_failed", name, s)
		}
		if other, dup := seen[s]; dup {
			t.Errorf("%s and %s share %d", name, other, s)
		}
		seen[s] = name
		if s.String() == "" {
			t.Errorf("%s has no text", name)
		}
	}
}
