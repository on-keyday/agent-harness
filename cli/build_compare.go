package cli

import (
	"sort"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A runner's build against the server's (RunnerBuildVsServer). The server is
// updated first, so it is taken as the newest: a runner that differs is one
// still to update. Only equality is known -- a revision carries no order --
// so "differs" does not say which is older.
const (
	BuildSameAsServer      = "same"
	BuildDiffersFromServer = "differs"
	// BuildUncomparable: either side did not report its build (older than
	// the field) or was built without VCS stamping.
	BuildUncomparable = "unknown"
)

// buildKey is what two builds are compared by: the revision, and dirty (a
// dirty tree is not that commit); "" when there is nothing to compare.
func buildKey(reported bool, b *protocol.RunnerBuild) string {
	if !reported || b == nil || len(b.Revision) == 0 {
		return ""
	}
	if b.Dirty() {
		return string(b.Revision) + "+dirty"
	}
	return string(b.Revision)
}

// RunnerBuildVsServer is r's build against the server's in lr.
func RunnerBuildVsServer(r protocol.RunnerInfo, lr *protocol.ListResultBody) string {
	return RunnerBuildVs(r, lr.ServerBuildPresent(), lr.ServerBuild())
}

// RunnerBuildVs is r's build against the server's build b (reported: the
// listing carried one), for a surface that keeps the server's build apart
// from the listing.
func RunnerBuildVs(r protocol.RunnerInfo, reported bool, b *protocol.RunnerBuild) string {
	rk, sk := buildKey(r.BuildReported(), r.Build()), buildKey(reported, b)
	switch {
	case rk == "" || sk == "":
		return BuildUncomparable
	case rk == sk:
		return BuildSameAsServer
	}
	return BuildDiffersFromServer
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
}

// BuildGroups is the builds lr's machines run, one group per build: the
// server's first, then by how many machines run it, the uncomparable last.
// Members are "server" and runner hostnames, in listing order.
func BuildGroups(lr *protocol.ListResultBody) []BuildGroup {
	byKey := map[string]*BuildGroup{}
	var order []string
	add := func(key, rev, member string, server bool) {
		g, ok := byKey[key]
		if !ok {
			g = &BuildGroup{Rev: rev, Uncomparable: key == "" || key[0] == '!'}
			byKey[key] = g
			order = append(order, key)
		}
		g.Server = g.Server || server
		g.Members = append(g.Members, member)
	}
	// An uncomparable build groups by what it says ("!unreported",
	// "!unstamped"), apart from every real revision.
	keyOf := func(reported bool, b *protocol.RunnerBuild, rev string) string {
		if k := buildKey(reported, b); k != "" {
			return k
		}
		return "!" + rev
	}
	if lr.ServerBuildPresent() || ServerHostReading(lr).Reported() || lr.ServerMaintenancePresent() {
		rev := ServerRevisionStr(lr, 8)
		add(keyOf(lr.ServerBuildPresent(), lr.ServerBuild(), rev), rev, "server", true)
	}
	for _, r := range lr.Runners {
		rev := RunnerRevisionStr(r, 8)
		add(keyOf(r.BuildReported(), r.Build(), rev), rev, string(r.Hostname), false)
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
