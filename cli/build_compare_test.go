package cli

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/buildinfo"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func runnerBuilt(host, rev string, dirty bool) protocol.RunnerInfo {
	r := protocol.RunnerInfo{}
	r.SetHostname([]byte(host))
	var b protocol.RunnerBuild
	b.SetRevision([]byte(rev))
	b.SetDirty(dirty)
	r.SetBuildReported(true)
	r.SetBuild(b)
	return r
}

const (
	revNew = "3d35416e56599418e518ea05e3a7f957dde7420d"
	revOld = "724502adab5c0000000000000000000000000000"
)

// A runner's build against the server's: the server is taken as the newest,
// so "differs" is what an operator looks for. A build either side did not
// report (or was not stamped with) cannot be compared.
func TestRunnerBuildVsServer(t *testing.T) {
	lr := serverBuildList(revNew, false)
	for _, tc := range []struct {
		r    protocol.RunnerInfo
		want string
	}{
		{runnerBuilt("a", revNew, false), BuildSameAsServer},
		{runnerBuilt("b", revOld, false), BuildDiffersFromServer},
		{runnerBuilt("c", revNew, true), BuildDiffersFromServer}, // a dirty tree is not that commit
		{runnerBuilt("d", "", false), BuildUncomparable},
		{protocol.RunnerInfo{}, BuildUncomparable},
	} {
		if got := RunnerBuildVsServer(tc.r, lr); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.r.Hostname, got, tc.want)
		}
	}
	if got := RunnerBuildVsServer(runnerBuilt("a", revNew, false), &protocol.ListResultBody{}); got != BuildUncomparable {
		t.Errorf("a server that did not report its build: %q", got)
	}
}

// The builds in use, one group per build: the server's first, then by how
// many machines run it; the uncomparable together at the end.
func TestBuildGroups(t *testing.T) {
	lr := serverBuildList(revNew, false)
	lr.Runners = []protocol.RunnerInfo{runnerBuilt("host-c", revOld, false), runnerBuilt("host-b", revNew, false),
		runnerBuilt("host-d", revOld, false), runnerBuilt("host-e", revNew, false), {Hostname: []byte("old")}}
	lr.RunnersLen = uint16(len(lr.Runners))
	want := []BuildGroup{
		{Rev: "3d35416e", Server: true, Members: []string{"server", "host-b", "host-e"}, Vs: BuildRelation{Kind: BuildSameAsServer}},
		{Rev: "724502ad", Members: []string{"host-c", "host-d"}, Vs: BuildRelation{Kind: BuildDiffersFromServer}},
		{Rev: "unreported", Uncomparable: true, Members: []string{"old"}, Vs: BuildRelation{Kind: BuildUncomparable}},
	}
	if got := BuildGroups(lr); !reflect.DeepEqual(got, want) {
		t.Errorf("groups\n %+v\nwant\n %+v", got, want)
	}
	if got := BuildGroups(&protocol.ListResultBody{}); len(got) != 0 {
		t.Errorf("an empty listing: %+v", got)
	}
}

// testOrder is a stamped BuildOrder; nil stands for a build with none.
func testOrder(count uint32, onTrunk bool) *protocol.BuildOrder {
	var o protocol.BuildOrder
	o.SetStamped(true)
	o.SetOnTrunk(onTrunk)
	o.CommitCount = count
	o.CommitTime = 1789019639
	return &o
}

// listed is one machine in a test listing: its build and its order (nil:
// none). unreported is a runner whose hello carried no build at all.
type listed struct {
	host       string
	rev        string
	dirty      bool
	order      *protocol.BuildOrder
	unreported bool
}

// listingOf is a listing as a server of this build sends it: the server's
// build, the runners with theirs, and every order at the end. server nil is a
// listing with no server build (and so no orders): a server from before both.
func listingOf(server *listed, runners ...listed) *protocol.ListResultBody {
	lr := &protocol.ListResultBody{}
	orders := make([]protocol.BuildOrder, len(runners))
	for i, m := range runners {
		r := protocol.RunnerInfo{}
		r.Id.Id[0] = byte(i + 1)
		r.SetHostname([]byte(m.host))
		if !m.unreported {
			var b protocol.RunnerBuild
			b.SetRevision([]byte(m.rev))
			b.SetDirty(m.dirty)
			r.SetBuildReported(true)
			r.SetBuild(b)
		}
		if m.order != nil {
			orders[i] = *m.order
		}
		lr.Runners = append(lr.Runners, r)
	}
	lr.RunnersLen = uint16(len(lr.Runners))
	if server == nil {
		return lr
	}
	var b protocol.RunnerBuild
	b.SetRevision([]byte(server.rev))
	b.SetDirty(server.dirty)
	lr.SetServerBuildPresent(true)
	lr.SetServerBuild(b)
	lr.SetBuildOrdersPresent(true)
	var so protocol.BuildOrder
	if server.order != nil {
		so = *server.order
	}
	lr.SetServerBuildOrder(so)
	lr.SetRunnerBuildOrders(orders)
	return lr
}

// withoutOrders is lr as a server from before the orders sends it: the same
// builds, nothing at the end.
func withoutOrders(lr *protocol.ListResultBody) *protocol.ListResultBody {
	lr.SetBuildOrdersPresent(false)
	return lr
}

const revSide = "5555555555555555555555555555555555555555"

// The relation of a runner's build to the server's, every case: which is
// older is said only when both builds carry their order and both are on the
// trunk. Everything short of that is diverged, differs or unknown -- never a
// direction nobody measured.
func TestRunnerBuildRelation(t *testing.T) {
	server := &listed{rev: revNew, order: testOrder(100, true)}
	for _, tc := range []struct {
		name   string
		lr     *protocol.ListResultBody
		want   BuildRelation
		label  string
		token  string
		detail string
	}{
		{"the same commit", listingOf(server, listed{rev: revNew, order: testOrder(100, true)}),
			BuildRelation{Kind: BuildSameAsServer}, "same", "same", "the server's build"},
		{"behind the server", listingOf(server, listed{rev: revOld, order: testOrder(97, true)}),
			BuildRelation{Kind: BuildOlderThanServer, Commits: 3}, "3 older", "3-older", "3 commits older than the server's build"},
		{"one behind", listingOf(server, listed{rev: revOld, order: testOrder(99, true)}),
			BuildRelation{Kind: BuildOlderThanServer, Commits: 1}, "1 older", "1-older", "1 commit older than the server's build"},
		{"ahead of the server", listingOf(server, listed{rev: revOld, order: testOrder(102, true)}),
			BuildRelation{Kind: BuildNewerThanServer, Commits: 2}, "2 newer", "2-newer", "2 commits newer than the server's build"},
		// A dirty tree is still placed by its commit; dirty is shown apart.
		{"behind and dirty", listingOf(server, listed{rev: revOld, dirty: true, order: testOrder(97, true)}),
			BuildRelation{Kind: BuildOlderThanServer, Commits: 3}, "3 older", "3-older", ""},
		{"the same count, another commit", listingOf(server, listed{rev: revSide, order: testOrder(100, true)}),
			BuildRelation{Kind: BuildDivergedFromServer}, "diverged", "diverged", ""},
		// Off the trunk the count is not comparable, larger or smaller.
		{"the runner off the trunk, larger count", listingOf(server, listed{rev: revSide, order: testOrder(103, false)}),
			BuildRelation{Kind: BuildDivergedFromServer}, "diverged", "diverged", ""},
		{"the runner off the trunk, smaller count", listingOf(server, listed{rev: revSide, order: testOrder(90, false)}),
			BuildRelation{Kind: BuildDivergedFromServer}, "diverged", "diverged", ""},
		{"the server off the trunk", listingOf(&listed{rev: revNew, order: testOrder(100, false)}, listed{rev: revOld, order: testOrder(97, true)}),
			BuildRelation{Kind: BuildDivergedFromServer}, "diverged", "diverged", ""},
		// Both off the trunk at one commit is still the same build.
		{"both off the trunk, one commit", listingOf(&listed{rev: revSide, order: testOrder(103, false)}, listed{rev: revSide, order: testOrder(103, false)}),
			BuildRelation{Kind: BuildSameAsServer}, "same", "same", ""},
		// One commit, one tree dirty: no commit count separates them.
		{"the same commit, dirty", listingOf(server, listed{rev: revNew, dirty: true, order: testOrder(100, true)}),
			BuildRelation{Kind: BuildDiffersFromServer}, "differs", "differs", ""},
		// An old runner: its hello carries the revision and no order.
		{"a runner without an order", listingOf(server, listed{rev: revOld}),
			BuildRelation{Kind: BuildDiffersFromServer}, "differs", "differs", ""},
		// A server whose build was not stamped with an order.
		{"a server without an order", listingOf(&listed{rev: revNew}, listed{rev: revOld, order: testOrder(97, true)}),
			BuildRelation{Kind: BuildDiffersFromServer}, "differs", "differs", ""},
		// A server from before the field: its listing ends where it did.
		{"an old server", withoutOrders(listingOf(server, listed{rev: revOld, order: testOrder(97, true)})),
			BuildRelation{Kind: BuildDiffersFromServer}, "differs", "differs", ""},
		// Equality needs no order.
		{"an old server, one commit", withoutOrders(listingOf(server, listed{rev: revNew})),
			BuildRelation{Kind: BuildSameAsServer}, "same", "same", ""},
		{"an unstamped runner", listingOf(server, listed{rev: ""}),
			BuildRelation{Kind: BuildUncomparable}, "unknown", "unknown", "cannot be compared with the server's build"},
		{"a runner that reports no build", listingOf(server, listed{unreported: true}),
			BuildRelation{Kind: BuildUncomparable}, "unknown", "unknown", ""},
		{"a server that reports no build", listingOf(nil, listed{rev: revOld}),
			BuildRelation{Kind: BuildUncomparable}, "unknown", "unknown", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Through the wire, as a client receives the listing.
			var lr protocol.ListResultBody
			if err := lr.DecodeExact(tc.lr.MustAppend(nil)); err != nil {
				t.Fatal(err)
			}
			got := RunnerBuildRelation(lr.Runners[0], &lr)
			if got != tc.want {
				t.Errorf("relation = %+v, want %+v", got, tc.want)
			}
			if got.Label() != tc.label || got.Token() != tc.token {
				t.Errorf("label %q token %q, want %q %q", got.Label(), got.Token(), tc.label, tc.token)
			}
			if tc.detail != "" && got.Detail() != tc.detail {
				t.Errorf("detail %q, want %q", got.Detail(), tc.detail)
			}
			if got.Detail() == "" {
				t.Error("no detail")
			}
			if RunnerBuildVsServer(lr.Runners[0], &lr) != tc.want.Kind {
				t.Errorf("RunnerBuildVsServer disagrees with the relation's kind")
			}
		})
	}
}

// An order belongs to the runner at the same place in the listing, and an
// unstamped entry is no order: the second runner's does not leak onto the
// first. Two rows with one id get none, not each other's.
func TestBuildOrdersAreMatchedByRow(t *testing.T) {
	lr := listingOf(&listed{rev: revNew, order: testOrder(100, true)},
		listed{host: "a", rev: revOld},
		listed{host: "b", rev: revOld, order: testOrder(97, true)},
		listed{host: "c", rev: revSide, order: testOrder(104, true)})
	server, byRunner := BuildOrders(lr)
	if server == nil || server.CommitCount != 100 {
		t.Fatalf("server order: %+v", server)
	}
	if len(byRunner) != 2 || byRunner[lr.Runners[0].Id] != nil || byRunner[lr.Runners[1].Id].CommitCount != 97 || byRunner[lr.Runners[2].Id].CommitCount != 104 {
		t.Fatalf("runner orders: %+v", byRunner)
	}
	for i, want := range []string{"differs", "3 older", "4 newer"} {
		if got := RunnerBuildRelation(lr.Runners[i], lr).Label(); got != want {
			t.Errorf("runner %d: %q, want %q", i, got, want)
		}
	}
	dup := listingOf(&listed{rev: revNew, order: testOrder(100, true)},
		listed{host: "a", rev: revOld},
		listed{host: "b", rev: revSide, order: testOrder(97, true)})
	dup.Runners[1].Id = dup.Runners[0].Id
	if _, m := BuildOrders(dup); len(m) != 0 {
		t.Errorf("two rows with one id: orders %+v, want none", m)
	}
	if got := RunnerBuildRelation(dup.Runners[0], dup).Label(); got != "differs" {
		t.Errorf("a row with no order sharing an id with a stamped one: %q, want differs", got)
	}
	if s, m := BuildOrders(withoutOrders(lr)); s != nil || len(m) != 0 {
		t.Errorf("a listing with no orders gave %+v %+v", s, m)
	}
}

func TestBuildOrderDetail(t *testing.T) {
	lr := listingOf(&listed{rev: revNew, order: testOrder(3974, true)},
		listed{rev: revOld, order: testOrder(3975, false)}, listed{rev: revOld}, listed{unreported: true})
	if got, want := ServerBuildIn(lr).OrderDetail(), "commit #3974 on the trunk, committed 2026-09-10T05:53:59Z"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := ServerBuildIn(lr).CommitToken(), "#3974"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	off := RunnerBuildIn(lr.Runners[0], lr)
	off.Order.CommitTime = 0
	if got, want := off.OrderDetail(), "commit #3975 not on the trunk"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := off.CommitToken(), "#3975(off-trunk)"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	for _, b := range []Build{RunnerBuildIn(lr.Runners[1], lr), RunnerBuildIn(lr.Runners[2], lr), ServerBuildIn(&protocol.ListResultBody{}), {}} {
		if got := b.OrderDetail(); !strings.HasPrefix(got, "not reported") {
			t.Errorf("a build with no order: %q", got)
		}
		if got := b.CommitToken(); got != "unknown" {
			t.Errorf("a build with no order: token %q", got)
		}
	}
}

// Each group carries how its build stands to the server's.
func TestBuildGroupsCarryTheRelation(t *testing.T) {
	lr := listingOf(&listed{rev: revNew, order: testOrder(100, true)},
		listed{host: "behind-1", rev: revOld, order: testOrder(97, true)},
		listed{host: "behind-2", rev: revOld, order: testOrder(97, true)},
		listed{host: "side", rev: revSide, order: testOrder(103, false)},
		listed{host: "current", rev: revNew, order: testOrder(100, true)})
	want := []BuildGroup{
		{Rev: "3d35416e", Server: true, Members: []string{"server", "current"}, Vs: BuildRelation{Kind: BuildSameAsServer}},
		{Rev: "724502ad", Members: []string{"behind-1", "behind-2"}, Vs: BuildRelation{Kind: BuildOlderThanServer, Commits: 3}},
		{Rev: "55555555", Members: []string{"side"}, Vs: BuildRelation{Kind: BuildDivergedFromServer}},
	}
	if got := BuildGroups(lr); !reflect.DeepEqual(got, want) {
		t.Errorf("groups\n %+v\nwant\n %+v", got, want)
	}
	// One commit on two machines, one stamped with its order and one not:
	// two groups, so the one with no order is not listed under a direction.
	lr = listingOf(&listed{rev: revNew, order: testOrder(100, true)},
		listed{host: "stamped", rev: revOld, order: testOrder(97, true)},
		listed{host: "bare", rev: revOld},
		listed{host: "stamped-2", rev: revOld, order: testOrder(97, true)})
	want = []BuildGroup{
		{Rev: "3d35416e", Server: true, Members: []string{"server"}, Vs: BuildRelation{Kind: BuildSameAsServer}},
		{Rev: "724502ad", Members: []string{"stamped", "stamped-2"}, Vs: BuildRelation{Kind: BuildOlderThanServer, Commits: 3}},
		{Rev: "724502ad", Members: []string{"bare"}, Vs: BuildRelation{Kind: BuildDiffersFromServer}},
	}
	if got := BuildGroups(lr); !reflect.DeepEqual(got, want) {
		t.Errorf("one commit, with and without its order\n %+v\nwant\n %+v", got, want)
	}
}

// ls rows say how each runner stands to the server, and the server line the
// count that is measured from; --json carries the same as values.
func TestLsShowsEachRunnersBuildAgainstTheServers(t *testing.T) {
	lr := listingOf(&listed{rev: revNew, order: testOrder(100, true)},
		listed{rev: revNew, order: testOrder(100, true)},
		listed{rev: revOld, order: testOrder(97, true)},
		listed{rev: revOld, order: testOrder(102, true)},
		listed{rev: revSide, order: testOrder(103, false)},
		listed{rev: revOld},
		listed{unreported: true})
	for name, render := range map[string]func(*strings.Builder){
		"flat": func(out *strings.Builder) { renderList(lr, listWanted{}, out) },
		"tree": func(out *strings.Builder) { renderListTree(lr, listWanted{}, out) },
	} {
		var out strings.Builder
		render(&out)
		var rows []string
		for _, line := range strings.Split(out.String(), "\n") {
			if i := strings.Index(line, "vs-server="); i >= 0 {
				rows = append(rows, strings.Fields(line[i:])[0])
			}
		}
		want := []string{"vs-server=same", "vs-server=3-older", "vs-server=2-newer", "vs-server=diverged", "vs-server=differs", "vs-server=unknown"}
		if !reflect.DeepEqual(rows, want) {
			t.Errorf("%s rows: %v, want %v\n%s", name, rows, want, out.String())
		}
		if !strings.Contains(out.String(), "  commit=#100\n") {
			t.Errorf("%s: the server line has no commit=#100:\n%s", name, out.String())
		}
	}
	// Off the trunk, and with no order: both said, neither elided.
	var out strings.Builder
	renderList(listingOf(&listed{rev: revSide, order: testOrder(103, false)}), listWanted{}, &out)
	if !strings.Contains(out.String(), "  commit=#103(off-trunk)\n") {
		t.Errorf("an off-trunk server:\n%s", out.String())
	}
	out.Reset()
	renderList(serverBuildList(revNew, false), listWanted{}, &out)
	if !strings.Contains(out.String(), "  commit=unknown\n") {
		t.Errorf("a server with no order:\n%s", out.String())
	}

	out.Reset()
	renderListJSON(lr, listWanted{}, &out)
	type orderJSON struct {
		CommitCount uint32 `json:"commit_count"`
		OnTrunk     bool   `json:"on_trunk"`
		CommitTime  uint64 `json:"commit_time"`
	}
	var doc struct {
		Runners []struct {
			Order   *orderJSON `json:"build_order"`
			Vs      *string    `json:"build_vs_server"`
			Commits *uint32    `json:"build_vs_server_commits"`
		} `json:"runners"`
		ServerBuild *struct {
			Order *orderJSON `json:"order"`
		} `json:"server_build"`
	}
	if err := json.Unmarshal([]byte(out.String()), &doc); err != nil {
		t.Fatal(err)
	}
	if o := doc.ServerBuild.Order; o == nil || o.CommitCount != 100 || !o.OnTrunk || o.CommitTime != 1789019639 {
		t.Errorf("server_build.order: %+v\n%s", o, out.String())
	}
	for i, want := range []struct {
		vs      string
		commits uint32
		order   bool
	}{{"same", 0, true}, {"older", 3, true}, {"newer", 2, true}, {"diverged", 0, true}, {"differs", 0, false}, {"unknown", 0, false}} {
		r := doc.Runners[i]
		// Always present: a zero distance and an absent order are both values.
		if r.Vs == nil || r.Commits == nil {
			t.Fatalf("runner %d: build_vs_server / build_vs_server_commits missing\n%s", i, out.String())
		}
		if *r.Vs != want.vs || *r.Commits != want.commits || (r.Order != nil) != want.order {
			t.Errorf("runner %d: vs=%q commits=%d order=%+v, want %+v", i, *r.Vs, *r.Commits, r.Order, want)
		}
	}
	if o := doc.Runners[3].Order; o.CommitCount != 103 || o.OnTrunk {
		t.Errorf("the off-trunk runner's order: %+v", o)
	}
	if !strings.Contains(out.String(), `"build_order":null`) {
		t.Errorf("an absent build_order is not null:\n%s", out.String())
	}
	out.Reset()
	renderListJSON(serverBuildList(revNew, false), listWanted{}, &out)
	if !strings.Contains(out.String(), `"order":null`) {
		t.Errorf("an absent server order is not null:\n%s", out.String())
	}
}

// whoami reports the server's place in the history on both forms, and an
// absent one as unknown / null: a server from before the field answers the
// shorter message, and one not stamped with an order says so.
func TestWriteWhoAmIReportsTheServerOrder(t *testing.T) {
	for _, operator := range []bool{true, false} {
		resp := protocol.WhoAmIResponse{Capabilities: protocol.Capability_Spawn}
		if !operator {
			resp.PrincipalTaskId = mkTaskID(0xab)
		}
		resp.SetServerRevision([]byte(revNew))
		check := func(what, text, js string) {
			t.Helper()
			var sb strings.Builder
			if err := WriteWhoAmI(&sb, resp, false); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(sb.String(), text) {
				t.Errorf("operator=%t, %s: %q lacks %q", operator, what, sb.String(), text)
			}
			sb.Reset()
			if err := WriteWhoAmI(&sb, resp, true); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(sb.String(), js) {
				t.Errorf("operator=%t, %s, JSON: %q lacks %q", operator, what, sb.String(), js)
			}
			var any map[string]any
			if err := json.Unmarshal([]byte(sb.String()), &any); err != nil {
				t.Errorf("whoami --json does not parse: %v\n%s", err, sb.String())
			}
		}
		check("a server from before the field", "server="+revNew+"  commit=unknown\n", `"server_order":null`)
		resp.SetServerOrderPresent(true)
		resp.SetServerOrder(protocol.BuildOrder{})
		check("a server not stamped with an order", "server="+revNew+"  commit=unknown\n", `"server_order":null`)
		resp.SetServerOrder(*testOrder(3974, true))
		check("a stamped server", "server="+revNew+"  commit=#3974\n", `"server_order":{"commit_count":3974,"on_trunk":true,"commit_time":1789019639}`)
	}
}

// The listing's order is a Go map's on an older server: neither the groups nor
// their members may follow it.
func TestBuildGroupsDoNotFollowTheListingOrder(t *testing.T) {
	rs := []protocol.RunnerInfo{runnerBuilt("host-a", revOld, false), runnerBuilt("host-b", strings.Repeat("a", 40), false),
		runnerBuilt("host-c", revNew, false), runnerBuilt("host-d", revNew, false)}
	groups := func(order ...int) []BuildGroup {
		lr := serverBuildList(revNew, false)
		for _, i := range order {
			lr.Runners = append(lr.Runners, rs[i])
		}
		lr.RunnersLen = uint16(len(lr.Runners))
		return BuildGroups(lr)
	}
	want := groups(0, 1, 2, 3)
	if len(want) != 3 || !reflect.DeepEqual(want[0].Members, []string{"server", "host-c", "host-d"}) || want[1].Members[0] != "host-a" {
		t.Fatalf("groups %+v", want)
	}
	for _, order := range [][]int{{3, 2, 1, 0}, {1, 3, 0, 2}} {
		if got := groups(order...); !reflect.DeepEqual(got, want) {
			t.Errorf("listed %v:\n %+v\nwant\n %+v", order, got, want)
		}
	}
}

// A client's own build stands to the server's as a runner's does.
func TestBuildOfStamp(t *testing.T) {
	lr := serverBuildList(revNew, false)
	lr.SetBuildOrdersPresent(true)
	lr.SetServerBuildOrder(*testOrder(10, true))
	b := BuildOfStamp(buildinfo.Stamp{Revision: revOld, Order: &buildinfo.Order{CommitCount: 7, OnTrunk: true}})
	if got := b.Vs(ServerBuildIn(lr)).Label(); got != "3 older" || b.RevisionStr(8) != "724502ad" {
		t.Errorf("%q %q", got, b.RevisionStr(8))
	}
	if b := BuildOfStamp(buildinfo.Stamp{}); b.RevisionStr(8) != "unstamped" || b.Vs(ServerBuildIn(lr)).Kind != BuildUncomparable || b.Order != nil {
		t.Errorf("unstamped: %+v", b)
	}
}
