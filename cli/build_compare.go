package cli

import (
	"bytes"
	"cmp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/buildinfo"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A runner's build against the server's (RunnerBuildVsServer). A revision
// carries no order, so which of two differing builds is the older one is
// known only when both were stamped with their place in the history
// (protocol.BuildOrder) and both were built from the trunk.
const (
	BuildSameAsServer = "same"
	// BuildOlderThanServer / BuildNewerThanServer: both builds are on the
	// trunk and their commit counts differ; BuildRelation.Commits is by how
	// many commits.
	BuildOlderThanServer = "older"
	BuildNewerThanServer = "newer"
	// BuildDivergedFromServer: both builds carry an order and neither is
	// behind the other on the trunk -- one of them was built from another
	// branch, or the counts are equal and the commits are not.
	BuildDivergedFromServer = "diverged"
	// BuildDiffersFromServer: not the server's build, and which is older is
	// not known -- a side carries no order (a runner or server from before
	// the field, a build not stamped with it), or the two differ only in a
	// dirty tree.
	BuildDiffersFromServer = "differs"
	// BuildUncomparable: either side did not report its build (older than
	// the field) or was built without VCS stamping.
	BuildUncomparable = "unknown"
)

// BuildRelation is a runner's build against the server's: Kind is one of the
// Build* constants, Commits the distance for older and newer (0 otherwise).
type BuildRelation struct {
	Kind    string
	Commits uint32
}

// Label is the short form every surface shows: "same", "3 older",
// "2 newer", "diverged", "differs", "unknown".
func (rel BuildRelation) Label() string {
	switch rel.Kind {
	case BuildOlderThanServer, BuildNewerThanServer:
		return strconv.FormatUint(uint64(rel.Commits), 10) + " " + rel.Kind
	}
	return rel.Kind
}

// Token is Label for a `key=value` row: no space ("3-older").
func (rel BuildRelation) Token() string {
	return strings.ReplaceAll(rel.Label(), " ", "-")
}

// Detail is the sentence a detail view shows.
func (rel BuildRelation) Detail() string {
	commits := func() string {
		if rel.Commits == 1 {
			return "1 commit"
		}
		return strconv.FormatUint(uint64(rel.Commits), 10) + " commits"
	}
	switch rel.Kind {
	case BuildSameAsServer:
		return "the server's build"
	case BuildOlderThanServer:
		return commits() + " older than the server's build"
	case BuildNewerThanServer:
		return commits() + " newer than the server's build"
	case BuildDivergedFromServer:
		return "diverged from the server's build (one of the two was built off the trunk, or they are different commits with the same commit count)"
	case BuildDiffersFromServer:
		return "not the server's build; which is older is not known (a build without its commit count, or the same commit with a dirty tree)"
	}
	return "cannot be compared with the server's build"
}

// Build is one machine's build as a listing reports it: its RunnerBuild and
// where that commit sits in the history. Reported is false (and B nil) for a
// machine that reported no build; Order is nil when none arrived (a runner or
// server from before the field) or the build was not stamped with one.
type Build struct {
	Reported bool
	B        *protocol.RunnerBuild
	Order    *protocol.BuildOrder
}

// stampedOrder is o when it is a stamped order, nil otherwise: an unstamped
// order and one that never arrived are the same answer to every reader.
func stampedOrder(o *protocol.BuildOrder) *protocol.BuildOrder {
	if o == nil || !o.Stamped() {
		return nil
	}
	return o
}

// BuildOrders is lr's orders: the server's, and each runner's by its id. An
// entry is nil (or missing) for a build with no stamped order, and both are
// empty for a listing from a server older than the field.
func BuildOrders(lr *protocol.ListResultBody) (server *protocol.BuildOrder, byRunner map[protocol.RunnerID]*protocol.BuildOrder) {
	byRunner = map[protocol.RunnerID]*protocol.BuildOrder{}
	if !lr.BuildOrdersPresent() {
		return nil, byRunner
	}
	server = stampedOrder(lr.ServerBuildOrder())
	orders := lr.RunnerBuildOrders()
	if orders == nil {
		return server, byRunner
	}
	// The wire pairs an order with its row by position. Two rows with one id
	// (not expected: an id is one process) would make the id name two orders,
	// so such an id gets none rather than the other row's.
	seen := map[protocol.RunnerID]int{}
	for _, r := range lr.Runners {
		seen[r.Id]++
	}
	for i := range *orders {
		if i >= len(lr.Runners) || seen[lr.Runners[i].Id] != 1 {
			continue
		}
		if o := stampedOrder(&(*orders)[i]); o != nil {
			byRunner[lr.Runners[i].Id] = o
		}
	}
	return server, byRunner
}

// BuildOfRunner is r's build with order (nil: none), for a surface that keeps
// the orders apart from the listing (BuildOrders).
func BuildOfRunner(r protocol.RunnerInfo, order *protocol.BuildOrder) Build {
	return Build{Reported: r.BuildReported(), B: r.Build(), Order: stampedOrder(order)}
}

// RunnerBuildIn is r's build in lr, r being one of lr's runners.
func RunnerBuildIn(r protocol.RunnerInfo, lr *protocol.ListResultBody) Build {
	_, byRunner := BuildOrders(lr)
	return BuildOfRunner(r, byRunner[r.Id])
}

// ServerBuildIn is the server's build in lr.
func ServerBuildIn(lr *protocol.ListResultBody) Build {
	server, _ := BuildOrders(lr)
	return Build{Reported: lr.ServerBuildPresent(), B: lr.ServerBuild(), Order: server}
}

// BuildOfStamp is a process's own build, from its buildinfo.Read(): a client
// comparing itself with the server it is connected to.
func BuildOfStamp(s buildinfo.Stamp) Build {
	b, o := protocol.BuildFromStamp(s), protocol.OrderFromStamp(s)
	return Build{Reported: true, B: &b, Order: stampedOrder(&o)}
}

// RevisionStr is the build as a short rev= (RunnerRevisionStr's form).
func (b Build) RevisionStr(hexLen int) string { return buildRevisionStr(b.Reported, b.B, hexLen) }

// RevisionDetail is its long form; who names the program.
func (b Build) RevisionDetail(who string) string { return buildRevisionDetail(b.Reported, b.B, who) }

// key is what two builds are compared by: the revision, and dirty (a dirty
// tree is not that commit); "" when there is nothing to compare.
func (b Build) key() string {
	if !b.Reported || b.B == nil || len(b.B.Revision) == 0 {
		return ""
	}
	if b.B.Dirty() {
		return string(b.B.Revision) + "+dirty"
	}
	return string(b.B.Revision)
}

// Vs is build b (a runner's) against the server's.
func (b Build) Vs(server Build) BuildRelation {
	bk, sk := b.key(), server.key()
	switch {
	case bk == "" || sk == "":
		return BuildRelation{Kind: BuildUncomparable}
	case bk == sk:
		return BuildRelation{Kind: BuildSameAsServer}
	}
	bo, so := b.Order, server.Order
	// The same commit, one tree dirty: no commit separates them, and no order
	// says which tree is the later one.
	if bo == nil || so == nil || string(b.B.Revision) == string(server.B.Revision) {
		return BuildRelation{Kind: BuildDiffersFromServer}
	}
	switch {
	case !bo.OnTrunk() || !so.OnTrunk() || bo.CommitCount == so.CommitCount:
		return BuildRelation{Kind: BuildDivergedFromServer}
	case bo.CommitCount < so.CommitCount:
		return BuildRelation{Kind: BuildOlderThanServer, Commits: so.CommitCount - bo.CommitCount}
	}
	return BuildRelation{Kind: BuildNewerThanServer, Commits: bo.CommitCount - so.CommitCount}
}

// RunnerBuildVsServer is r's build against the server's in lr: the
// relation's Kind.
func RunnerBuildVsServer(r protocol.RunnerInfo, lr *protocol.ListResultBody) string {
	return RunnerBuildRelation(r, lr).Kind
}

// RunnerBuildRelation is r's build against the server's in lr.
func RunnerBuildRelation(r protocol.RunnerInfo, lr *protocol.ListResultBody) BuildRelation {
	return RunnerBuildIn(r, lr).Vs(ServerBuildIn(lr))
}

// OrderDetail is the build's place in the history for a detail view:
// "commit #3974 on the trunk, committed 2026-12-22T01:02:03Z". A build that
// carries none says so.
func (b Build) OrderDetail() string {
	o := b.Order
	if o == nil {
		return "not reported (a build from before the field, or one not stamped with its commit count)"
	}
	where := "on the trunk"
	if !o.OnTrunk() {
		where = "not on the trunk"
	}
	out := "commit #" + strconv.FormatUint(uint64(o.CommitCount), 10) + " " + where
	if o.CommitTime != 0 {
		out += ", committed " + time.Unix(int64(o.CommitTime), 0).UTC().Format(time.RFC3339)
	}
	return out
}

// CommitToken is the build's order for a `key=value` row: "#3974" on the
// trunk, "#3975(off-trunk)" off it, "unknown" with none.
func (b Build) CommitToken() string {
	o := b.Order
	if o == nil {
		return "unknown"
	}
	out := "#" + strconv.FormatUint(uint64(o.CommitCount), 10)
	if !o.OnTrunk() {
		out += "(off-trunk)"
	}
	return out
}

// BuildGroup is the machines running one build: Rev as a short rev= (8 hex,
// or "unreported" / "unstamped"), Server when the server is among them
// (it is then listed first), Uncomparable for the builds nothing can be
// compared with.
type BuildGroup struct {
	Rev          string
	Server       bool
	Uncomparable bool
	Members      []string
	// Vs is the group's build against the server's: one relation for the
	// whole group, since its members run one build.
	Vs BuildRelation
}

// BuildGroups is the builds lr's machines run, one group per build: the
// server's first, then by how many machines run it, the uncomparable last.
// Members are "server" and then runner hostnames in order, and groups of one
// size follow their first member, so nothing moves while the machines and their
// builds stay the same, whatever order the listing came in.
func BuildGroups(lr *protocol.ListResultBody) []BuildGroup {
	byKey := map[string]*BuildGroup{}
	var order []string
	add := func(key, rev, member string, server bool, vs BuildRelation) {
		g, ok := byKey[key]
		if !ok {
			g = &BuildGroup{Rev: rev, Uncomparable: key == "" || key[0] == '!', Vs: vs}
			byKey[key] = g
			order = append(order, key)
		}
		g.Server = g.Server || server
		g.Members = append(g.Members, member)
	}
	// An uncomparable build groups by what it says ("!unreported",
	// "!unstamped"), apart from every real revision.
	keyOf := func(b Build, rev string) string {
		if k := b.key(); k != "" {
			return k
		}
		return "!" + rev
	}
	serverOrder, runnerOrders := BuildOrders(lr)
	server := Build{Reported: lr.ServerBuildPresent(), B: lr.ServerBuild(), Order: serverOrder}
	if lr.ServerBuildPresent() || ServerHostReading(lr).Reported() || lr.ServerMaintenancePresent() {
		rev := ServerRevisionStr(lr, 8)
		add(keyOf(server, rev), rev, "server", true, server.Vs(server))
	}
	runners := slices.Clone(lr.Runners)
	slices.SortFunc(runners, func(a, b protocol.RunnerInfo) int {
		return cmp.Or(bytes.Compare(a.Hostname, b.Hostname), bytes.Compare(a.Key[:], b.Key[:]),
			bytes.Compare(a.Id.Id[:], b.Id.Id[:]))
	})
	for _, r := range runners {
		rev := RunnerRevisionStr(r, 8)
		b := BuildOfRunner(r, runnerOrders[r.Id])
		// One commit can reach two machines with and without its order (one
		// built in a shallow clone, say), and then they stand differently to
		// the server: the relation is part of what a group is, so a machine
		// with no order is never listed under another's direction.
		vs := b.Vs(server)
		key := keyOf(b, rev)
		if vs.Kind != BuildSameAsServer {
			key += " " + vs.Token()
		}
		add(key, rev, string(r.Hostname), false, vs)
	}
	out := make([]BuildGroup, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Uncomparable != b.Uncomparable {
			return !a.Uncomparable
		}
		if a.Server != b.Server {
			return a.Server
		}
		return len(a.Members) > len(b.Members)
	})
	return out
}
