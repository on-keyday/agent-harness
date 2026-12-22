// Package buildinfo answers "which commit is this binary" for every process in
// the harness.
//
// It exists as a package rather than a helper inside harness-cli because the
// answer is now asked of two different processes: `harness-cli version` reports
// the local binary (the question a sandboxed agent had — its embedded skills
// can be several commits behind with nothing on its side to say so), and
// `whoami` reports the SERVER's, which is the question the fleet's deploy rule
// needs. Restarting the server first is only checkable if the server can be
// asked what it is running.
//
// It prefers a revision stamped at LINK time (see the Makefile) over Go's own
// vcs.* build settings, because in this repo those settings describe the wrong
// tree. Measured 2026-09-10, and the toolchain source says why: git's root
// marker is registered as a DIRECTORY (`{filename: ".git", isDir: true}`,
// cmd/go/internal/vcs/vcs.go:218) and `isVCSRoot` requires
// `fi.IsDir() == root.isDir` (:639), while a linked worktree's `.git` is a
// FILE. So `FromDir` walks straight past the worktree; a harness worktree lives
// at `<repo>/.harness-worktrees/<id>`, i.e. INSIDE the parent checkout, so it
// lands on the parent's real `.git` and stamps the PARENT's HEAD and the
// PARENT's status. A binary built from source at 24379936 in such a worktree
// reported ad55e3f5, "clean", with nothing to suggest otherwise — and a
// worktree placed outside the checkout gets no vcs.* at all.
//
// That is why the link-time stamp exists rather than being avoidable ceremony:
// almost everything here is built in a worktree, and the whole value of a
// reported revision is being able to trust it.
package buildinfo

import (
	"runtime/debug"
	"strconv"
	"time"
)

// stampedRevision / stampedTime / stampedDirty are set with -ldflags -X by
// `make build` (and therefore by `make release`), from the tree actually being
// built. Empty for anything built with a bare `go build`, which then falls back
// to Go's vcs.* settings with the caveat above.
//
// stampedDirty is "1" when the built tree has MODIFIED TRACKED files, computed
// with `--untracked-files=no` on purpose. Go's own vcs.modified counts
// untracked files, which makes it permanently true for a checkout that has
// accumulated leftovers — measured: one untracked file is enough — and a flag
// that never changes says nothing while still supplying the sentence "the
// revision does not describe this binary". Restricted to tracked changes it
// answers the question actually being asked: does this binary differ from the
// commit it claims.
//
// stampedCount / stampedTrunk place the commit in the repository's history,
// which a revision cannot (a hash carries no order). stampedCount is
// `git rev-list --count HEAD`, left empty in a shallow clone, where the count
// is of the clone and not of the history. stampedTrunk is "1" when the built
// commit is on the first-parent chain of the trunk branch, "0" when it is
// not, and empty when the checkout has no trunk ref to ask. Either one empty
// means no order: Read reports none and never derives one.
var (
	stampedRevision string
	stampedTime     string
	stampedDirty    string
	stampedCount    string
	stampedTrunk    string
)

// Stamp is what a binary can say about its own provenance. The JSON tags are
// the ones `harness-cli version --json` has always emitted; keep them.
type Stamp struct {
	Revision string `json:"revision"`
	Time     string `json:"time"`
	Modified bool   `json:"modified"`
	Module   string `json:"module,omitempty"`
	Go       string `json:"go,omitempty"`
	// Order is where Revision sits in the repository's history; nil when the
	// build was not stamped with it (a bare `go build`, a shallow clone, a
	// checkout with no trunk ref).
	Order *Order `json:"order,omitempty"`
}

// Order is a commit's place in the history. Of two builds that are both
// OnTrunk, the larger CommitCount is the later commit. A build that is not
// OnTrunk was made from another branch, and its count is not comparable with
// a trunk build's.
type Order struct {
	CommitCount uint32 `json:"commit_count"`
	OnTrunk     bool   `json:"on_trunk"`
}

// CommitUnix is Time in unix seconds, 0 when there is none or it does not
// parse.
func (s Stamp) CommitUnix() int64 {
	t, err := time.Parse(time.RFC3339, s.Time)
	if err != nil {
		return 0
	}
	return t.Unix()
}

func stampedOrder() *Order {
	n, err := strconv.ParseUint(stampedCount, 10, 32)
	if err != nil || n == 0 {
		return nil
	}
	if stampedTrunk != "0" && stampedTrunk != "1" {
		return nil
	}
	return &Order{CommitCount: uint32(n), OnTrunk: stampedTrunk == "1"}
}

// Read returns this binary's stamp. Every field is best-effort: a binary built
// with -buildvcs=false (which scripts/wire-skew-check.sh does deliberately, to
// build inside a detached worktree at all) carries no revision, and callers
// must render that as an explicit unknown rather than as an empty string —
// "no revision" and "revision you cannot see" read the same otherwise.
func Read() Stamp {
	var s Stamp
	info, ok := debug.ReadBuildInfo()
	if ok {
		s.Module = info.Main.Version
		s.Go = info.GoVersion
		for _, kv := range info.Settings {
			switch kv.Key {
			case "vcs.revision":
				s.Revision = kv.Value
			case "vcs.time":
				s.Time = kv.Value
			case "vcs.modified":
				s.Modified = kv.Value == "true"
			}
		}
	}
	// The link-time stamp wins, and it replaces the WHOLE SET rather than the
	// revision alone. Mixing is what makes a report lie: a stamped revision
	// beside the vcs time reads as "commit X, committed at the time of Y", and
	// beside the vcs modified bit it reports the dirtiness of a different tree
	// entirely. Every field here describes one tree or the other, never both.
	if stampedRevision != "" {
		s.Revision = stampedRevision
		s.Time = stampedTime
		s.Modified = stampedDirty == "1"
		// Only beside the stamped revision: Go's vcs.* settings carry no
		// count, and a count next to their revision would describe two trees.
		s.Order = stampedOrder()
	}
	return s
}

// Line is the one-line human form `<prog> version` prints: the revision first
// (the field compared against a repo you can see), then the commit time when
// known, then whether the tree was dirty -- an uncommitted build has no
// comparable revision, so that is spelled out rather than flagged.
func (s Stamp) Line(prog string) string {
	rev := s.Revision
	if rev == "" {
		rev = "unknown (built without VCS stamping)"
	}
	state := "clean"
	if s.Modified {
		state = "DIRTY (uncommitted changes; revision does not describe this binary)"
	}
	if s.Order != nil {
		where := "on the trunk"
		if !s.Order.OnTrunk {
			where = "not on the trunk"
		}
		state += "  commit #" + strconv.FormatUint(uint64(s.Order.CommitCount), 10) + " (" + where + ")"
	}
	if s.Time == "" {
		return prog + " " + rev + "  " + state
	}
	return prog + " " + rev + "  committed " + s.Time + "  " + state
}
