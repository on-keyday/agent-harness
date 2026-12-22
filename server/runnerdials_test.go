package server

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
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
	if fi, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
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

func TestRunnerDialStoreRemoveIfNoDependents(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	r, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:a:1-*"}, Key: dialTestKey(1)})
	if got, deps, err := st.RemoveIfNoDependents(r.ID); err != nil || got.ID != r.ID || deps != nil {
		t.Fatalf("remove: %+v %v %v", got, deps, err)
	}
	if _, _, err := st.RemoveIfNoDependents(r.ID); !errors.Is(err, ErrDialNotFound) {
		t.Fatalf("second remove: %v, want ErrDialNotFound", err)
	}
}

func TestRunnerDialStoreAddCheckedRefusesADuplicateCandidate(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	if _, err := st.AddChecked(RunnerDialRecord{Candidates: []string{"ws:a:1-*", "udp:a:2-*"}, Key: dialTestKey(1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddChecked(RunnerDialRecord{Candidates: []string{"udp:a:2-*"}, Key: dialTestKey(2)}); !errors.Is(err, ErrDuplicateCandidate) {
		t.Fatalf("a candidate another record holds: %v, want ErrDuplicateCandidate", err)
	}
	if _, err := st.AddChecked(RunnerDialRecord{Candidates: []string{"udp:a:3-*"}, Key: dialTestKey(2)}); err != nil {
		t.Fatalf("a candidate no record holds: %v", err)
	}
	if n := len(st.List()); n != 2 {
		t.Fatalf("%d records, want 2 (the refused one is not stored)", n)
	}
}

// The same internal address can sit behind two different relays, so a candidate is owned
// by (via record, text), not by text alone.
func TestRunnerDialStoreAddCheckedDuplicateKeysOnTheViaRecord(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	relayA, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1)})
	relayB, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.2:1-*"}, Key: dialTestKey(1)})
	cand := []string{"ws:192.0.2.5:7541-*"}
	if _, err := st.AddChecked(RunnerDialRecord{Candidates: cand, Key: dialTestKey(2), ViaRecord: relayA.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddChecked(RunnerDialRecord{Candidates: cand, Key: dialTestKey(2), ViaRecord: relayA.ID}); !errors.Is(err, ErrDuplicateCandidate) {
		t.Fatalf("same text, same via: %v, want ErrDuplicateCandidate", err)
	}
	if _, err := st.AddChecked(RunnerDialRecord{Candidates: cand, Key: dialTestKey(2), ViaRecord: relayB.ID}); err != nil {
		t.Fatalf("the same text behind another relay is another candidate: %v", err)
	}
	if _, err := st.AddChecked(RunnerDialRecord{Candidates: cand, Key: dialTestKey(2)}); err != nil {
		t.Fatalf("the same text dialled directly is another candidate: %v", err)
	}
}

// A record's relay has to be a record; it may itself go through another, to any depth, and
// such a chain is written and read back as it was added.
func TestRunnerDialStoreAddCheckedAcceptsAChainOfRelays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner-dials.json")
	st, _ := LoadRunnerDialStore(path)
	if _, err := st.AddChecked(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:1-*"}, Key: dialTestKey(2), ViaRecord: 0xdeadbeef}); !errors.Is(err, ErrViaRecordNotFound) {
		t.Fatalf("a relay that is not a record: %v, want ErrViaRecordNotFound", err)
	}
	prev, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1)})
	chain := []uint32{prev.ID}
	for depth := 1; depth <= 4; depth++ {
		rec, err := st.AddChecked(RunnerDialRecord{Candidates: []string{fmt.Sprintf("ws:192.0.2.%d:1-*", depth)},
			Key: dialTestKey(byte(depth + 1)), ViaRecord: prev.ID})
		if err != nil {
			t.Fatalf("a record through %d relay record(s): %v", depth, err)
		}
		chain = append(chain, rec.ID)
		prev = rec
	}
	re, err := LoadRunnerDialStore(path)
	if err != nil {
		t.Fatalf("the chain does not load: %v", err)
	}
	for i := 1; i < len(chain); i++ {
		if got, _ := re.Get(chain[i]); got.ViaRecord != chain[i-1] {
			t.Fatalf("record %d of the chain reloaded with via %08x, want %08x", i, got.ViaRecord, chain[i-1])
		}
	}
}

// Add carries no policy, but it still refuses what would make the file unloadable.
func TestRunnerDialStoreAddRefusesAMissingRelay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner-dials.json")
	st, _ := LoadRunnerDialStore(path)
	if _, err := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:1-*"}, Key: dialTestKey(2), ViaRecord: 7}); !errors.Is(err, ErrViaRecordNotFound) {
		t.Fatalf("Add through a relay that is not a record: %v, want ErrViaRecordNotFound", err)
	}
	if _, err := LoadRunnerDialStore(path); err != nil {
		t.Fatal(err)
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

func TestRunnerDialStoreRemoveIfNoDependentsRefusesARelayInUse(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	t0 := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	relay, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1), AddedAt: t0})
	a, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:1-*"}, Key: dialTestKey(2), ViaRecord: relay.ID, AddedAt: t0.Add(time.Minute)})
	b, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.6:1-*"}, Key: dialTestKey(3), ViaRecord: relay.ID, AddedAt: t0.Add(2 * time.Minute)})
	st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.7:1-*"}, Key: dialTestKey(4)})
	_, deps, err := st.RemoveIfNoDependents(relay.ID)
	if !errors.Is(err, ErrDialHasDependents) || !reflect.DeepEqual(deps, []uint32{a.ID, b.ID}) {
		t.Fatalf("remove a relay in use: deps %v err %v, want [%d %d] ErrDialHasDependents", deps, err, a.ID, b.ID)
	}
	if _, ok := st.Get(relay.ID); !ok {
		t.Fatal("the refused relay left the store")
	}
	// Its dependents gone, the same call removes it.
	st.RemoveIfNoDependents(a.ID)
	st.RemoveIfNoDependents(b.ID)
	if _, _, err := st.RemoveIfNoDependents(relay.ID); err != nil {
		t.Fatalf("remove the relay once nothing names it: %v", err)
	}
}

func TestRunnerDialStoreRemoveWithDependents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner-dials.json")
	st, _ := LoadRunnerDialStore(path)
	relay, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1)})
	a, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:1-*"}, Key: dialTestKey(2), ViaRecord: relay.ID})
	deep, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.6:1-*"}, Key: dialTestKey(3), ViaRecord: a.ID})
	keep, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.7:1-*"}, Key: dialTestKey(4)})
	got, err := st.RemoveWithDependents(relay.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]uint32, len(got))
	for i, r := range got {
		ids[i] = r.ID
	}
	if len(ids) != 3 || ids[0] != relay.ID || !((ids[1] == a.ID && ids[2] == deep.ID) || (ids[1] == deep.ID && ids[2] == a.ID)) {
		t.Fatalf("removed %v, want %d first, then %d and %d", ids, relay.ID, a.ID, deep.ID)
	}
	re, err := LoadRunnerDialStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if l := re.List(); len(l) != 1 || l[0].ID != keep.ID {
		t.Fatalf("left on disk %+v, want only %d", l, keep.ID)
	}
	if _, err := st.RemoveWithDependents(relay.ID); !errors.Is(err, ErrDialNotFound) {
		t.Fatalf("again: %v, want ErrDialNotFound", err)
	}
}

func TestRunnerDialStoreRemoveWithDependentsRestoresOnWriteFailure(t *testing.T) {
	dir := t.TempDir()
	st, _ := LoadRunnerDialStore(filepath.Join(dir, "runner-dials.json"))
	relay, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1)})
	dep, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:1-*"}, Key: dialTestKey(2), ViaRecord: relay.ID})
	if err := os.Mkdir(filepath.Join(dir, "runner-dials.json.tmp"), 0o700); err != nil { // where the write starts
		t.Fatal(err)
	}
	if got, err := st.RemoveWithDependents(relay.ID); err == nil || got != nil {
		t.Fatalf("with an unwritable store: %v %v, want a write error and nothing removed", got, err)
	}
	for _, id := range []uint32{relay.ID, dep.ID} {
		if _, ok := st.Get(id); !ok {
			t.Fatalf("record %d left memory although the disk still has it", id)
		}
	}
}

// Every removal (rm, unenroll's RemoveByKey, kick's RemoveWithDependents) racing an add
// through the relay it removes must leave a file that loads: checking and changing under
// one hold of the store's lock is what keeps the add from landing behind the removal.
func TestRunnerDialStoreAddCheckedRacingEachRemovalLeavesALoadableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner-dials.json")
	st, _ := LoadRunnerDialStore(path)
	removals := map[string]func(relay uint32){
		"RemoveIfNoDependents": func(relay uint32) { st.RemoveIfNoDependents(relay) },
		"RemoveByKey":          func(uint32) { st.RemoveByKey(dialTestKey(1)) },
		"RemoveWithDependents": func(relay uint32) { st.RemoveWithDependents(relay) },
	}
	for name, remove := range removals {
		for i := 0; i < 200; i++ {
			relay, err := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1)})
			if err != nil {
				t.Fatal(err)
			}
			start := make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				st.AddChecked(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:1-*"}, Key: dialTestKey(2), ViaRecord: relay.ID})
			}()
			go func() { defer wg.Done(); <-start; remove(relay.ID) }()
			close(start)
			wg.Wait()
			if _, err := LoadRunnerDialStore(path); err != nil {
				t.Fatalf("%s, round %d: the file no longer loads: %v", name, i, err)
			}
			for _, r := range st.List() {
				st.RemoveWithDependents(r.ID)
			}
		}
	}
}

// In a chain of three (a <- b <- c) the middle record is a relay in use although it is itself
// relayed, and the last is not: rm takes the chain apart from its far end only.
func TestRunnerDialStoreRemoveIfNoDependentsInAChainOfThree(t *testing.T) {
	st, _ := LoadRunnerDialStore("")
	a, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:198.51.100.1:1-*"}, Key: dialTestKey(1)})
	b, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.5:1-*"}, Key: dialTestKey(2), ViaRecord: a.ID})
	c, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.6:1-*"}, Key: dialTestKey(3), ViaRecord: b.ID})
	if _, deps, err := st.RemoveIfNoDependents(b.ID); !errors.Is(err, ErrDialHasDependents) || !reflect.DeepEqual(deps, []uint32{c.ID}) {
		t.Fatalf("remove the middle record: deps %v err %v, want [%d] ErrDialHasDependents", deps, err, c.ID)
	}
	// What is listed is what names the record itself: c goes through b, not through a.
	if _, deps, err := st.RemoveIfNoDependents(a.ID); !errors.Is(err, ErrDialHasDependents) || !reflect.DeepEqual(deps, []uint32{b.ID}) {
		t.Fatalf("remove the first record: deps %v err %v, want [%d] ErrDialHasDependents", deps, err, b.ID)
	}
	if len(st.List()) != 3 {
		t.Fatalf("a refused removal changed the store: %+v", st.List())
	}
	for _, id := range []uint32{c.ID, b.ID, a.ID} {
		if _, _, err := st.RemoveIfNoDependents(id); err != nil {
			t.Fatalf("remove %08x from the far end inward: %v", id, err)
		}
	}
}

// Unenrolling a key takes every record behind its records, however many records away: from
// the first of a chain of four all four go, from the second the first stays, and a record
// beside the chain stays either way. The file still loads (no record left without its relay).
func TestRunnerDialStoreRemoveByKeyCascadesDownAChain(t *testing.T) {
	for _, c := range []struct {
		name    string
		key     byte
		removed int
	}{{"the first record's key", 1, 4}, {"the second record's key", 2, 3}, {"the last record's key", 4, 1}} {
		path := filepath.Join(t.TempDir(), "runner-dials.json")
		st, _ := LoadRunnerDialStore(path)
		var chain []RunnerDialRecord
		via := uint32(0)
		for i := 1; i <= 4; i++ {
			r, err := st.Add(RunnerDialRecord{Candidates: []string{fmt.Sprintf("ws:192.0.2.%d:1-*", i)}, Key: dialTestKey(byte(i)), ViaRecord: via})
			if err != nil {
				t.Fatal(err)
			}
			chain, via = append(chain, r), r.ID
		}
		beside, _ := st.Add(RunnerDialRecord{Candidates: []string{"ws:192.0.2.9:1-*"}, Key: dialTestKey(9)})
		got := map[uint32]bool{}
		for _, r := range st.RemoveByKey(dialTestKey(c.key)) {
			got[r.ID] = true
		}
		want := map[uint32]bool{}
		for _, r := range chain[4-c.removed:] {
			want[r.ID] = true
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: removed %v, want %v", c.name, got, want)
		}
		re, err := LoadRunnerDialStore(path)
		if err != nil {
			t.Fatalf("%s: the file no longer loads: %v", c.name, err)
		}
		if _, ok := re.Get(beside.ID); !ok || len(re.List()) != 5-c.removed {
			t.Errorf("%s: left %+v", c.name, re.List())
		}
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
