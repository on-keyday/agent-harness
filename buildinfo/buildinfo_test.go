package buildinfo

import "testing"

// The link-time stamp replaces Go's vcs.* as a SET, never field by field.
//
// Mixing is the specific way a build report lies: a stamped revision beside the
// vcs time reads as "commit X, committed at the time of Y", and beside the vcs
// modified bit it reports the dirtiness of a different tree — in this repo,
// literally the parent checkout, because a linked worktree's .git is a file and
// the toolchain walks past it. An earlier draft of Read() hardcoded
// Modified=false whenever a revision was stamped, which is the same class of
// lie with the answer written in.
func TestReadPrefersTheLinkTimeStampAsASet(t *testing.T) {
	origRev, origTime, origDirty := stampedRevision, stampedTime, stampedDirty
	t.Cleanup(func() { stampedRevision, stampedTime, stampedDirty = origRev, origTime, origDirty })

	stampedRevision = "2437993666f1dd7f0e35f39f194c2c5823643170"
	stampedTime = "2026-09-10T07:37:02+09:00"
	stampedDirty = "1"

	got := Read()
	if got.Revision != stampedRevision {
		t.Errorf("revision = %q, want the stamped one", got.Revision)
	}
	if got.Time != stampedTime {
		t.Errorf("time = %q, want the stamped one — a stamped revision beside a vcs time describes two trees", got.Time)
	}
	if !got.Modified {
		t.Error("modified = false with a dirty stamp: the binary would claim to match a commit it does not")
	}
	// Not stamped, so these still come from the build info of this test binary
	// — the fields the stamp has nothing to say about.
	if got.Go == "" {
		t.Error("go version should always be present in build info")
	}

	stampedDirty = ""
	if Read().Modified {
		t.Error("modified = true with a clean stamp")
	}
}

// With nothing stamped, Read is the plain vcs.* reader it started as. A `go
// build` with no Makefile involved must keep working, which is why the stamp is
// a preference and not a requirement.
func TestReadFallsBackToVCSSettings(t *testing.T) {
	origRev := stampedRevision
	stampedRevision = ""
	t.Cleanup(func() { stampedRevision = origRev })

	// A test binary carries no vcs.* (measured: `go test` records none), so the
	// assertion is about the SHAPE — the reader returns without inventing a
	// revision, and an empty one is a real answer callers must render as such.
	if got := Read(); got.Revision != "" && len(got.Revision) != 40 {
		t.Errorf("revision = %q: neither absent nor a full git sha", got.Revision)
	}
}

func stampFor(t *testing.T, rev, count, trunk string) {
	t.Helper()
	origRev, origCount, origTrunk := stampedRevision, stampedCount, stampedTrunk
	t.Cleanup(func() { stampedRevision, stampedCount, stampedTrunk = origRev, origCount, origTrunk })
	stampedRevision, stampedCount, stampedTrunk = rev, count, trunk
}

// The order is reported only when the build was stamped with all of it. A
// missing half is no order at all: a count with no trunk answer, or a trunk
// answer with no count, would be shown as a position nobody measured.
func TestReadReportsAnOrderOnlyWhenStamped(t *testing.T) {
	const rev = "2437993666f1dd7f0e35f39f194c2c5823643170"
	for _, tc := range []struct {
		name, rev, count, trunk string
		want                    *Order
	}{
		{"on the trunk", rev, "3974", "1", &Order{CommitCount: 3974, OnTrunk: true}},
		{"off the trunk", rev, "3975", "0", &Order{CommitCount: 3975, OnTrunk: false}},
		{"no count (shallow clone)", rev, "", "1", nil},
		{"no trunk ref", rev, "3974", "", nil},
		{"a count that is not a number", rev, "many", "1", nil},
		{"zero is not a count", rev, "0", "1", nil},
		{"nothing stamped", rev, "", "", nil},
		// The count describes the stamped tree; with no stamped revision the
		// revision is Go's, of another tree.
		{"no stamped revision", "", "3974", "1", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stampFor(t, tc.rev, tc.count, tc.trunk)
			got := Read().Order
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("order = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestLineNamesTheOrder(t *testing.T) {
	s := Stamp{Revision: "abc", Time: "2026-09-10T05:53:59Z", Order: &Order{CommitCount: 12, OnTrunk: true}}
	if got, want := s.Line("p"), "p abc  committed 2026-09-10T05:53:59Z  clean  commit #12 (on the trunk)"; got != want {
		t.Errorf("line = %q, want %q", got, want)
	}
	s.Order.OnTrunk = false
	if got, want := s.Line("p"), "p abc  committed 2026-09-10T05:53:59Z  clean  commit #12 (not on the trunk)"; got != want {
		t.Errorf("line = %q, want %q", got, want)
	}
	// Without an order the line is what it was.
	s.Order = nil
	if got, want := s.Line("p"), "p abc  committed 2026-09-10T05:53:59Z  clean"; got != want {
		t.Errorf("line = %q, want %q", got, want)
	}
}

func TestCommitUnix(t *testing.T) {
	if got := (Stamp{Time: "2026-09-10T05:53:59Z"}).CommitUnix(); got != 1789019639 {
		t.Errorf("unix = %d", got)
	}
	if got := (Stamp{Time: "2026-09-10T14:53:59+09:00"}).CommitUnix(); got != 1789019639 {
		t.Errorf("unix with an offset = %d", got)
	}
	if got := (Stamp{}).CommitUnix(); got != 0 {
		t.Errorf("unix of no time = %d, want 0", got)
	}
}
