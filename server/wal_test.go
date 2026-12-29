package server

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestWALAppendAndReadBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.log")
	w, err := OpenWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	must(t, w.Write(WALEvent{Type: "task_created", TaskID: "abc", RepoPath: "/r", Prompt: "p"}))
	must(t, w.Write(WALEvent{Type: "task_assigned", TaskID: "abc", RunnerID: "r1", WorktreeDir: "/wt"}))
	must(t, w.Close())

	events, _, err := ReadWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("len=%d", len(events))
	}
	if events[0].TaskID != "abc" || events[1].WorktreeDir != "/wt" {
		t.Fatalf("got %+v", events)
	}
	// each event has Ts > 0
	for i, ev := range events {
		if ev.Ts == 0 {
			t.Fatalf("event[%d] missing Ts", i)
		}
	}
}

func TestReadWALMissingFile(t *testing.T) {
	events, _, err := ReadWAL(filepath.Join(t.TempDir(), "nope.log"))
	if err != nil {
		t.Fatal(err)
	}
	if events != nil {
		t.Fatalf("expected nil events, got %v", events)
	}
}

func TestWALReplayRestoresSelectorAndBoundRunner(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "events.log")
	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	sel := protocol.RunnerSelector{Kind: protocol.RunnerSelectorKind_ByHostname}
	var hn protocol.Hostname
	hn.SetName([]byte("host1"))
	sel.SetHostname(hn)
	if err := wal.Write(WALEvent{
		Type:          "task_created",
		TaskID:        "abc",
		Ts:            time.Now().UnixNano(),
		RepoPath:      "/x/repo",
		BoundRunnerID: "runner-A",
		Selector:      sel,
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	wal.Close() //nolint:errcheck

	events, _, err := ReadWAL(walPath)
	if err != nil {
		t.Fatalf("ReadWAL: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	e := events[0]
	if e.BoundRunnerID != "runner-A" {
		t.Fatalf("BoundRunnerID=%q want runner-A", e.BoundRunnerID)
	}
	if e.Selector.Kind != protocol.RunnerSelectorKind_ByHostname {
		t.Fatalf("Selector.Kind=%v want ByHostname", e.Selector.Kind)
	}
	// Verify the hostname payload survived the round-trip.
	hn2 := e.Selector.Hostname()
	if hn2 == nil || string(hn2.Name) != "host1" {
		t.Fatalf("Hostname lost in round-trip: %+v", hn2)
	}
}

func TestWALConcurrentWrite(t *testing.T) {
	// 4 goroutines, 25 writes each = 100 total. After Close + ReadWAL, count == 100, no JSON errors.
	dir := t.TempDir()
	path := filepath.Join(dir, "events.log")
	w, _ := OpenWAL(path)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				w.Write(WALEvent{Type: "task_created", TaskID: fmt.Sprintf("g%d-%d", id, i)}) //nolint:errcheck
			}
		}(g)
	}
	wg.Wait()
	w.Close() //nolint:errcheck
	events, _, err := ReadWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 100 {
		t.Fatalf("got %d, want 100", len(events))
	}
}

// WALEvent is copied field-by-field into and out of walEventJSON by hand
// (MarshalJSON / UnmarshalJSON). Nothing makes the compiler notice when a new
// field is added to one struct and forgotten in the other three places — the
// field just round-trips as its zero, exactly the failure toTaskInfo shipped
// twice and that mapper_completeness_test.go now guards against.
//
// This fills every field of WALEvent, round-trips it through JSON, and asserts
// nothing came back zero. Add a field and forget a copy → red.
func TestWALEventJSONRoundTripCopiesEveryField(t *testing.T) {
	ec := int32(7)
	// A RunnerSelector whose kind names an arm but carries no payload panics the
	// encoder ("invalid union type"), so build the arm the way the replay test
	// above does rather than leaving it half-set.
	sel := protocol.RunnerSelector{Kind: protocol.RunnerSelectorKind_ByHostname}
	var hn protocol.Hostname
	hn.SetName([]byte("host1"))
	sel.SetHostname(hn)
	in := WALEvent{
		Type:       "task_created",
		TaskID:     "00112233445566778899aabbccddeeff",
		RunnerID:   "ws:127.0.0.1:8539-1",
		RepoPath:   "/repo",
		Prompt:     "do it",
		Kind:       uint8(protocol.TaskKind_Interactive),
		OriginKind: uint8(protocol.CallerKind_Operator), OriginSurface: uint8(protocol.ClientSurface_Tui),
		ResumedByKind: uint8(protocol.CallerKind_Agent), ResumedBySurface: uint8(protocol.ClientSurface_Cli),
		CreatorTaskID: "ffeeddccbbaa99887766554433221100",
		Capabilities:  uint64(protocol.Capability_Spawn),
		ScopeBase:     uint8(protocol.ScopeBase_None),
		ScopeIDs:      []string{"00112233445566778899aabbccddeeff"},
		// The axes added later. Non-zero on purpose: the pre-change reading is
		// each one's ZERO value, so a codec that dropped one would still pass
		// against a record that only set base and ids.
		ScopeVisBase:        uint8(protocol.ScopeBase_Global),
		ScopeVisBasePresent: true,
		ScopeExcludeSelf:    true,
		ScopeVisIDs:         []string{"ffeeddccbbaa99887766554433221100"},
		ScopeOverrides: []WALScopeOverride{{
			Caps: uint64(protocol.Capability_Cancel), Base: uint8(protocol.ScopeBase_None),
			ExcludeSelf: true, IDs: []string{"00112233445566778899aabbccddeeff"},
			Cond: &WALCondition{Kind: uint8(protocol.ConditionKind_ActionSet), Actions: []string{"0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a"},
				Spans: [][2]uint16{{1, 2}}},
		}},
		AgentProfile:                "codex",
		ResumeConversation:          true,
		SkillsInjected:              true,
		WorktreeDir:                 "/wt",
		ExecRunPlace:                uint8(protocol.ExecRunPlace_Sandbox),
		Usage:                       []UsageRow{{Host: "h", Agent: "claude", State: 1, ReadAt: 9, Total: UsageCounts{Input: 1}, Cost: &UsageCost{MicroUSD: 2}}},
		ExitCode:                    &ec,
		DiffInfo:                    []byte("diff"),
		BoundRunnerID:               "ws:127.0.0.1:8539-1",
		Reason:                      "boom",
		ExtraArgs:                   []string{"--flag"},
		HoldID:                      "0f0e0d0c0b0a09080706050403020100",
		HoldDeadlineNs:              1234567891,
		AuthoritySource:             uint8(protocol.AuthoritySource_Cascade),
		AuthorityActor:              "00112233445566778899aabbccddeeff",
		AuthorityAt:                 1234567892,
		ParentChangedBy:             "ffeeddccbbaa99887766554433221101",
		ParentChangedAt:             1234567897,
		DelegateCaps:                uint64(protocol.Capability_FileRead),
		DelegateScopeBase:           uint8(protocol.ScopeBase_None),
		DelegateScopeVisBase:        uint8(protocol.ScopeBase_Global),
		DelegateScopeVisBasePresent: true,
		DelegateScopeExcludeSelf:    true,
		DelegateScopeIDs:            []string{"00112233445566778899aabbccddeeff"},
		DelegateScopeVisIDs:         []string{"ffeeddccbbaa99887766554433221100"},
		SpawnDepth:                  2,
		SpawnDepthLimited:           true,
		MaxDescendants:              5,
		MaxDescendantsLimited:       true,
		RunMode:                     uint8(protocol.RunMode_Background),
		TurnEnd:                     uint8(protocol.TurnEndSignal_Quiet),
		DeadlineMs:                  3600000,
		QuietMs:                     300000,
		BlockedMs:                   60000,
		QueueTimeoutMs:              120000,
		Rows:                        40,
		Cols:                        120,
		QueueDeadlineNs:             1234567893,
		DeadlineNs:                  1234567894,
		SwitchedAtNs:                1234567895,
		EndReason:                   uint8(protocol.EndReason_Deadline),
		CancelledBy:                 "ffeeddccbbaa99887766554433221100",
		Run:                         5,
		Record:                      true,
		Oneshot:                     true,
		NoPTY:                       true,
		Mode:                        &WorkMode{NoWorktree: true, Inject: true},
		Layout:                      &LayoutChoice{Worktree: new(bool)},
		CredentialPubKey:            "0101010101010101010101010101010101010101010101010101010101010101",
		ExpiresAtNs:                 1234567896,
		Name:                        "nightly",
		RunnerKey:                   "0202020202020202020202020202020202020202020202020202020202020202",
		RunnerHostname:              "box",
		RunnerIsolated:              true,
		Owner:                       "03030303030303030303030303030303",
		IsUser:                      true,
		Ts:                          1234567890,
		Selector:                    sel,
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got WALEvent
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	rv := reflect.ValueOf(got)
	rt := rv.Type()
	// SelectorMigrated is DERIVED from the record rather than stored in it, so
	// a faithful round trip is exactly what leaves it false: this event's
	// selector is a current-schema by_hostname and needed no legacy path. It is
	// the only exemption, it is by name rather than by tag (Selector also
	// carries `json:"-"` and IS persisted, via SelectorB64), and the positive
	// half is pinned separately by
	// TestLegacyByRunnerIdSelectorMigratesToByConnId.
	for i := 0; i < rv.NumField(); i++ {
		if rt.Field(i).Name == "SelectorMigrated" {
			if got.SelectorMigrated {
				t.Error("a current-schema selector was reported as migrated")
			}
			continue
		}
		if rv.Field(i).IsZero() {
			t.Errorf("WALEvent.%s is ZERO after a JSON round trip — a copy was "+
				"forgotten in walEventJSON, MarshalJSON or UnmarshalJSON", rt.Field(i).Name)
		}
	}
	if got.ScopeBase != uint8(protocol.ScopeBase_None) || len(got.ScopeIDs) != 1 {
		t.Errorf("scope = base %d ids %v, want none + one id", got.ScopeBase, got.ScopeIDs)
	}
	// The reflect sweep stops at the top level; the override's condition is
	// one level down.
	if !reflect.DeepEqual(got.ScopeOverrides, in.ScopeOverrides) {
		t.Errorf("scope overrides = %+v, want %+v", got.ScopeOverrides, in.ScopeOverrides)
	}
}

// A record written before scopes existed has neither key. It must replay as
// subtree — the pre-change behaviour — not as the strictest setting.
func TestLegacyWALRecordReplaysAsSubtree(t *testing.T) {
	var got WALEvent
	if err := json.Unmarshal([]byte(`{"type":"task_caps_changed","task_id":"aa","capabilities":1}`), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.ScopeBase != 0 {
		t.Fatalf("ScopeBase = %d, want 0", got.ScopeBase)
	}
	s := scopeFromWAL(got)
	if s.Base != protocol.ScopeBase_Subtree || len(s.IDs) != 0 {
		t.Fatalf("legacy scope = %+v, want subtree with no ids", s)
	}
	// Every axis added later must read back as the pre-change behaviour from a
	// record that carries none of its keys.
	if s.VisBasePresent || s.ExcludeSelf || len(s.VisIDs) != 0 || len(s.Overrides) != 0 {
		t.Fatalf("legacy record gained an axis it never had: %+v", s)
	}
}

// The one non-zero migration: the legacy bit implied global task visibility,
// so a record carrying it replays with the rank that reproduces that reach --
// and keeps the bit, because replay may add what a record implies and must
// remove nothing.
func TestLegacyBoardObserveRecordGainsGlobalVisibility(t *testing.T) {
	ev := WALEvent{
		Type:         "task_created",
		TaskID:       "aa112233445566778899aabbccddeeff",
		Capabilities: uint64(protocol.Capability_BoardObserve | protocol.Capability_Cancel),
		ScopeBase:    uint8(protocol.ScopeBase_None),
	}
	s := scopeFromWAL(ev)
	if s.VisRank() != protocol.ScopeBase_Global {
		t.Errorf("VisRank = %v, want global", s.VisRank())
	}
	if s.Base != protocol.ScopeBase_None {
		t.Errorf("Base = %v, want none — the migration widens sight, never action", s.Base)
	}
	if protocol.Capability(ev.Capabilities)&protocol.Capability_BoardObserve == 0 {
		t.Error("the record's own mask was mutated; migration must not clear a bit")
	}
}

// A task explicitly granted a visibility rank keeps the one it was given: the
// migration fires on !VisBasePresent, so it cannot overwrite a deliberate
// narrowing made after the axis existed.
func TestMigrationDoesNotOverwriteAnExplicitRank(t *testing.T) {
	ev := WALEvent{
		Type:                "task_caps_changed",
		Capabilities:        uint64(protocol.Capability_BoardObserve),
		ScopeBase:           uint8(protocol.ScopeBase_Subtree),
		ScopeVisBasePresent: true,
		ScopeVisBase:        uint8(protocol.ScopeBase_Subtree),
	}
	if got := scopeFromWAL(ev).VisRank(); got != protocol.ScopeBase_Subtree {
		t.Errorf("VisRank = %v, want subtree — an explicit rank must survive", got)
	}
}

// applyScopeToWAL and scopeFromWAL are one projection in two directions; a field
// carried by one and dropped by the other replays as a different authority.
func TestScopeWALRoundTripCarriesEveryAxis(t *testing.T) {
	id := "00112233445566778899aabbccddeeff"
	in := authority.Scope{
		Base: protocol.ScopeBase_None, IDs: []string{id},
		VisBase: protocol.ScopeBase_Subtree, VisBasePresent: true,
		ExcludeSelf: true, VisIDs: []string{"aabbccddeeff00112233445566778899"},
		Overrides: []authority.ScopeOverride{{
			Caps: protocol.Capability_Cancel | protocol.Capability_FileWrite,
			Base: protocol.ScopeBase_None, ExcludeSelf: true, IDs: []string{id},
		}},
	}
	var ev WALEvent
	applyScopeToWAL(in, &ev)

	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back WALEvent
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := scopeFromWAL(back)

	if got.Base != in.Base || got.VisBase != in.VisBase || !got.VisBasePresent || !got.ExcludeSelf {
		t.Errorf("axes lost: %+v", got)
	}
	if len(got.VisIDs) != 1 || len(got.IDs) != 1 {
		t.Errorf("id lists lost: ids=%v vis_ids=%v", got.IDs, got.VisIDs)
	}
	if len(got.Overrides) != 1 || got.Overrides[0].Caps != in.Overrides[0].Caps ||
		!got.Overrides[0].ExcludeSelf || len(got.Overrides[0].IDs) != 1 {
		t.Errorf("override lost: %+v", got.Overrides)
	}
}

// A bit appended to the Capability enum widens `all`, but a task recorded
// before the bit existed was granted the old `all` mask, and replay keeps the
// number it stored: the appended bit changes no existing grant.
func TestWALReplay_OldAllMaskLacksBoardPersist(t *testing.T) {
	s := NewTaskStore()
	id := "0123456789abcdef0123456789abcdef"
	s.ReplayEvents([]WALEvent{{Type: "task_created", TaskID: id, Capabilities: 0xffffff, Ts: 1}})
	e, ok := s.Get(id)
	if !ok {
		t.Fatal("replayed task missing")
	}
	if e.Capabilities&protocol.Capability_BoardPersist != 0 {
		t.Fatalf("caps %#x gained board_persist on replay", uint64(e.Capabilities))
	}
	if e.Capabilities&protocol.Capability_RunnerEnroll == 0 {
		t.Fatalf("caps %#x lost runner_enroll, which the old all mask held", uint64(e.Capabilities))
	}
}

// board_member was appended after all widened to 0x1ffffff: a task recorded
// with that mask keeps the number and does not gain the new bit.
func TestWALReplay_OldAllMaskLacksBoardMember(t *testing.T) {
	s := NewTaskStore()
	id := "1123456789abcdef0123456789abcdef"
	s.ReplayEvents([]WALEvent{{Type: "task_created", TaskID: id, Capabilities: 0x1ffffff, Ts: 1}})
	e, ok := s.Get(id)
	if !ok {
		t.Fatal("replayed task missing")
	}
	if e.Capabilities&protocol.Capability_BoardMember != 0 {
		t.Fatalf("caps %#x gained board_member on replay", uint64(e.Capabilities))
	}
	if e.Capabilities&protocol.Capability_BoardPersist == 0 {
		t.Fatalf("caps %#x lost board_persist, which the old all mask held", uint64(e.Capabilities))
	}
}

// record_delete and record_persist were appended after all widened to
// 0x3ffffff: a task recorded with that mask keeps the number and gains
// neither (pillar A, A1).
func TestWALReplay_OldAllMaskLacksRecordBits(t *testing.T) {
	s := NewTaskStore()
	id := "2123456789abcdef0123456789abcdef"
	s.ReplayEvents([]WALEvent{{Type: "task_created", TaskID: id, Capabilities: 0x3ffffff, Ts: 1}})
	e, ok := s.Get(id)
	if !ok {
		t.Fatal("replayed task missing")
	}
	if e.Capabilities&(protocol.Capability_RecordDelete|protocol.Capability_RecordPersist) != 0 {
		t.Fatalf("caps %#x gained a record bit on replay", uint64(e.Capabilities))
	}
	if e.Capabilities&protocol.Capability_BoardMember == 0 {
		t.Fatalf("caps %#x lost board_member, which the old all mask held", uint64(e.Capabilities))
	}
}

// A task granted `all` before pillar B holds the number 0xfffffff: replay must
// not hand it transcript_read, which that mask never named.
func TestWALReplay_OldAllMaskLacksTranscriptRead(t *testing.T) {
	s := NewTaskStore()
	id := "3123456789abcdef0123456789abcdef"
	s.ReplayEvents([]WALEvent{{Type: "task_created", TaskID: id, Capabilities: 0xfffffff, Ts: 1}})
	e, ok := s.Get(id)
	if !ok {
		t.Fatal("replayed task missing")
	}
	if e.Capabilities&protocol.Capability_TranscriptRead != 0 {
		t.Fatalf("caps %#x gained transcript_read on replay", uint64(e.Capabilities))
	}
	if e.Capabilities&protocol.Capability_RecordPersist == 0 {
		t.Fatalf("caps %#x lost record_persist, which the old all mask held", uint64(e.Capabilities))
	}
}
