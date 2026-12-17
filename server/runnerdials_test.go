package server

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func dialTestKey(b byte) ed25519.PublicKey {
	k := make(ed25519.PublicKey, ed25519.PublicKeySize)
	for i := range k {
		k[i] = b
	}
	return k
}

func TestRunnerDialStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner-dials.json")
	st, err := LoadRunnerDialStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	a, err := st.Add(RunnerDialRecord{Candidates: []string{"ws:a.example:8540-*", "udp:a.example:8541-*"},
		Key: dialTestKey(1), Label: "aws-a", AddedAt: t0, AddedBy: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Add(RunnerDialRecord{Candidates: []string{"ws:b.example:8540-*"},
		Key: dialTestKey(2), AddedAt: t0.Add(time.Minute), AddedBy: "task:00112233445566778899aabbccddeeff"})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == 0 || b.ID == 0 || a.ID == b.ID {
		t.Fatalf("ids must be non-zero and distinct: %d %d", a.ID, b.ID)
	}
	re, err := LoadRunnerDialStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got := re.List()
	want := []RunnerDialRecord{a, b}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reloaded\n got %+v\nwant %+v", got, want)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v %v", fi.Mode(), err)
	}
}

func TestRunnerDialStoreUnparsableFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner-dials.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRunnerDialStore(path); err == nil {
		t.Fatal("an unparsable file must fail the load, not start empty")
	}
}

func TestRunnerDialStoreAbsentFileIsEmpty(t *testing.T) {
	st, err := LoadRunnerDialStore(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || len(st.List()) != 0 {
		t.Fatalf("absent file: %v, %d records", err, len(st.List()))
	}
}

func TestRunnerDialStoreRemoveByKey(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	for _, c := range []string{"ws:a:1-*", "ws:a:2-*"} {
		if _, err := st.Add(RunnerDialRecord{Candidates: []string{c}, Key: dialTestKey(1)}); err != nil {
			t.Fatal(err)
		}
	}
	keep, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:b:1-*"}, Key: dialTestKey(2)})
	removed := st.RemoveByKey(dialTestKey(1))
	if len(removed) != 2 {
		t.Fatalf("removed %d, want 2", len(removed))
	}
	if l := st.List(); len(l) != 1 || l[0].ID != keep.ID {
		t.Fatalf("left %+v", l)
	}
}

func TestRunnerDialStoreRemove(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	r, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:a:1-*"}, Key: dialTestKey(1)})
	if got, err := st.Remove(r.ID); err != nil || got.ID != r.ID {
		t.Fatalf("remove: %+v %v", got, err)
	}
	if _, err := st.Remove(r.ID); !errors.Is(err, ErrDialNotFound) {
		t.Fatalf("second remove: %v, want ErrDialNotFound", err)
	}
}

func TestRunnerDialStoreOwnerOfCandidate(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	r, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:a:1-*", "udp:a:2-*"}, Key: dialTestKey(1)})
	if id, ok := st.OwnerOfCandidate("udp:a:2-*", 0); !ok || id != r.ID {
		t.Fatalf("owner: %d %v", id, ok)
	}
	if _, ok := st.OwnerOfCandidate("udp:a:3-*", 0); ok {
		t.Fatal("no record has that text")
	}
}

// The same internal address can sit behind two different relays, so a candidate is owned
// by (via record, text), not by text alone.
func TestRunnerDialStoreOwnerOfCandidateKeysOnTheViaRecord(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	relayA, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1)})
	relayB, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.2:1-*"}, Key: dialTestKey(1)})
	via, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:7541-*"}, Key: dialTestKey(2), ViaRecord: relayA.ID})
	if id, ok := st.OwnerOfCandidate("ws:192.0.2.5:7541-*", relayA.ID); !ok || id != via.ID {
		t.Fatalf("same text, same via: %d %v", id, ok)
	}
	if _, ok := st.OwnerOfCandidate("ws:192.0.2.5:7541-*", relayB.ID); ok {
		t.Fatal("the same text behind another relay is another candidate")
	}
	if _, ok := st.OwnerOfCandidate("ws:192.0.2.5:7541-*", 0); ok {
		t.Fatal("the same text dialled directly is another candidate")
	}
}

func TestRunnerDialStoreViaRecordPersistsAndAnOldFileReadsAsNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner-dials.json")
	st, _ := LoadRunnerDialStore(path)
	relay, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1)})
	via, err := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:7541-*"}, Key: dialTestKey(2), ViaRecord: relay.ID})
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadRunnerDialStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := again.Get(via.ID); got.ViaRecord != relay.ID {
		t.Fatalf("ViaRecord after reload = %d, want %d", got.ViaRecord, relay.ID)
	}
	if got, _ := again.Get(relay.ID); got.ViaRecord != 0 {
		t.Fatalf("a direct record reloaded with via %d", got.ViaRecord)
	}
	raw, _ := os.ReadFile(path)
	if n := strings.Count(string(raw), "via_record"); n != 1 {
		t.Fatalf("via_record appears %d times in the file, want once (omitted when 0):\n%s", n, raw)
	}
	// A file written before the field existed.
	old := filepath.Join(t.TempDir(), "old.json")
	os.WriteFile(old, []byte(`[{"id":7,"candidates":["ws:a:1-*"],"key":"`+strings.Repeat("01", 32)+`","label":"","added_at":"2026-01-01T00:00:00Z","added_by":"operator"}]`), 0o600)
	st2, err := LoadRunnerDialStore(old)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st2.Get(7); got.ViaRecord != 0 {
		t.Fatalf("an old record reads with via %d", got.ViaRecord)
	}
}

func TestRunnerDialStoreDependentsOf(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	relay, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1)})
	a, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:1-*"}, Key: dialTestKey(2), ViaRecord: relay.ID})
	b, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.6:1-*"}, Key: dialTestKey(3), ViaRecord: relay.ID})
	st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.7:1-*"}, Key: dialTestKey(4)})
	got := st.DependentsOf(relay.ID)
	if len(got) != 2 || !((got[0] == a.ID && got[1] == b.ID) || (got[0] == b.ID && got[1] == a.ID)) {
		t.Fatalf("dependents = %v, want %d and %d", got, a.ID, b.ID)
	}
	if len(st.DependentsOf(a.ID)) != 0 {
		t.Fatal("a via record has no dependents")
	}
}

// Unenrolling the relay record's key removes the records that reach their runner through it:
// with the relay record gone they could never connect.
func TestRunnerDialStoreRemoveByKeyCascadesToDependents(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	relay, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1)})
	dep, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:1-*"}, Key: dialTestKey(2), ViaRecord: relay.ID})
	keep, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.9:1-*"}, Key: dialTestKey(3)})
	removed := st.RemoveByKey(dialTestKey(1))
	ids := map[uint32]bool{}
	for _, r := range removed {
		ids[r.ID] = true
	}
	if len(ids) != 2 || !ids[relay.ID] || !ids[dep.ID] {
		t.Fatalf("removed %v, want the relay %d and its dependent %d", ids, relay.ID, dep.ID)
	}
	if l := st.List(); len(l) != 1 || l[0].ID != keep.ID {
		t.Fatalf("left %+v", l)
	}
}

// The file is read at startup and a record there is trusted afterwards: kick walks the records
// that go through another, so a relay that is missing, is the record itself or closes a loop
// has to fail the load (as a bad key does), not reach that walk.
func TestRunnerDialStoreRefusesABrokenRelayInTheFile(t *testing.T) {
	key := strings.Repeat("00", 32)
	row := func(id, via uint32) string {
		v := ""
		if via != 0 {
			v = fmt.Sprintf(`,"via_record":%d`, via)
		}
		return fmt.Sprintf(`{"id":%d,"candidates":["ws:a:%d-*"],"key":"%s","label":"","added_at":"2026-12-18T00:00:00Z","added_by":"operator"%s}`, id, id, key, v)
	}
	load := func(rows ...string) error {
		path := filepath.Join(t.TempDir(), "runner-dials.json")
		if err := os.WriteFile(path, []byte("["+strings.Join(rows, ",")+"]"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadRunnerDialStore(path)
		return err
	}
	if err := load(row(1, 0), row(2, 1)); err != nil {
		t.Fatalf("a valid relay chain must load: %v", err)
	}
	for name, rows := range map[string][]string{
		"a relay that is not in the file": {row(2, 9)},
		"a record that is its own relay":  {row(2, 2)},
		"two records each the other's":    {row(2, 3), row(3, 2)},
		"a loop of three":                 {row(2, 3), row(3, 4), row(4, 2)},
	} {
		err := load(rows...)
		if err == nil || !strings.Contains(err.Error(), "via_record") {
			t.Errorf("%s: load = %v, want an error naming via_record", name, err)
		}
	}
}
