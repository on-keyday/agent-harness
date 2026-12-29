package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The server row's Rev cell is the server's build, as a runner row's is the
// runner's, and its detail popup has the long form.
func TestServerRowShowsItsBuild(t *testing.T) {
	m := NewRunners()
	m.SetServer(cli.HostReading{Stats: hostReading(1000, 0), Age: time.Second})
	m.SetServerBuild("0123abcd+dirty", "0123abcdef DIRTY (the revision does not describe this binary)", nil)
	m.SetRows([]protocol.RunnerInfo{runnerWithHost(1, 9000, 0)})
	m.SetSize(revColumnMinWidth, 10)
	at := -1
	for i, c := range m.table.Columns() {
		if c.Title == "Rev" {
			at = i
		}
	}
	if at < 0 {
		t.Fatal("no Rev column")
	}
	if got := m.table.Rows()[0][at]; got != "0123abcd+dirty" {
		t.Errorf("server row Rev cell = %q", got)
	}
	d := formatServerHostDetail(m.ServerReading(), m.ServerBuildDetail(), m.ServerBuildOrderDetail(), nil)
	if !strings.Contains(d, "build:         0123abcdef DIRTY") {
		t.Errorf("server detail has no build line:\n%s", d)
	}
}

// A runner whose build is not the server's is marked in its Rev cell: the
// server is taken as the newest, so it is one still to update.
func TestRunnerRevCellMarksADifferentBuild(t *testing.T) {
	build := func(rev string) protocol.RunnerInfo {
		r := runnerWithHost(1, 9000, 0)
		var b protocol.RunnerBuild
		b.SetRevision([]byte(rev))
		r.SetBuildReported(true)
		r.SetBuild(b)
		return r
	}
	var sb protocol.RunnerBuild
	sb.SetRevision([]byte("3d35416e56599418"))
	m := NewRunners()
	m.SetServer(cli.HostReading{Stats: hostReading(1000, 0), Age: time.Second})
	m.SetServerBuild("3d35416e", "3d35416e56599418", &sb)
	same, old := build("3d35416e56599418"), build("724502adab5c0000")
	old.Id.Id[0] = 2
	m.SetRows([]protocol.RunnerInfo{same, old})
	m.SetSize(revColumnMinWidth, 10)
	at := -1
	for i, c := range m.table.Columns() {
		if c.Title == "Rev" {
			at = i
		}
	}
	rows := m.table.Rows()
	if got := rows[1][at]; got != "3d35416e" {
		t.Errorf("the server's build: %q", got)
	}
	if got := rows[2][at]; got != "≠724502ad" {
		t.Errorf("another build: %q", got)
	}
}

func testOrder(count uint32, onTrunk bool) *protocol.BuildOrder {
	var o protocol.BuildOrder
	o.SetStamped(true)
	o.SetOnTrunk(onTrunk)
	o.CommitCount = count
	o.CommitTime = 1789019639
	return &o
}

// With both builds placed in the history, the Rev cell leads with which way
// and by how many commits the runner stands from the server; the detail popup
// spells it out, and the server's popup carries the count it is measured from.
func TestRunnerRevCellSaysOlderNewerDiverged(t *testing.T) {
	orders := map[protocol.RunnerID]*protocol.BuildOrder{}
	runner := func(id byte, rev string, o *protocol.BuildOrder) protocol.RunnerInfo {
		r := runnerWithHost(1, 9000, 0)
		r.Id.Id[0] = id
		if rev != "" {
			var b protocol.RunnerBuild
			b.SetRevision([]byte(rev))
			r.SetBuildReported(true)
			r.SetBuild(b)
		}
		if o != nil {
			orders[r.Id] = o
		}
		return r
	}
	var sb protocol.RunnerBuild
	sb.SetRevision([]byte("3d35416e56599418"))
	rs := []protocol.RunnerInfo{
		runner(1, "3d35416e56599418", testOrder(100, true)),
		runner(2, "724502adab5c0000", testOrder(97, true)),
		runner(3, "aaaa1111bbbb2222", testOrder(102, true)),
		runner(4, "5555555555555555", testOrder(104, false)),
		runner(5, "99999999aaaaaaaa", nil),
		runner(6, "", nil), // reports no build
	}
	m := NewRunners()
	m.SetServer(cli.HostReading{Stats: hostReading(1000, 0), Age: time.Second})
	m.SetServerBuild("3d35416e", "3d35416e56599418", &sb)
	m.SetBuildOrders(testOrder(100, true), orders)
	m.SetRows(rs)
	m.SetSize(revColumnMinWidth, 12)
	at := -1
	for i, c := range m.table.Columns() {
		if c.Title == "Rev" {
			at = i
		}
	}
	rows := m.table.Rows()
	for i, want := range []string{"3d35416e", "↓3 724502ad", "↑2 aaaa1111", "≠55555555", "≠99999999", "unreported"} {
		if got := rows[i+1][at]; got != want {
			t.Errorf("runner %d: Rev cell %q, want %q", i+1, got, want)
		}
	}
	detail := func(i int) string {
		return formatRunnerDetailVs(rs[i], m.RunnerBuild(rs[i]), m.RunnerBuildRelation(rs[i]), nil)
	}
	for i, want := range []string{
		"vs server:     the server's build\n",
		"vs server:     3 commits older than the server's build\n",
		"vs server:     2 commits newer than the server's build\n",
		"vs server:     diverged from the server's build",
		"vs server:     not the server's build; which is older is not known",
		"vs server:     cannot be compared with the server's build\n",
	} {
		if d := detail(i); !strings.Contains(d, want) {
			t.Errorf("runner %d: detail lacks %q:\n%s", i+1, want, d)
		}
	}
	if d := detail(1); !strings.Contains(d, "build order:   commit #97 on the trunk, committed 2026-09-10T05:53:59Z\n") {
		t.Errorf("runner detail has no build order:\n%s", d)
	}
	if d := detail(3); !strings.Contains(d, "build order:   commit #104 not on the trunk") {
		t.Errorf("an off-trunk runner's detail:\n%s", d)
	}
	if d := detail(4); !strings.Contains(d, "build order:   not reported") {
		t.Errorf("a runner with no order:\n%s", d)
	}
	d := formatServerHostDetail(m.ServerReading(), m.ServerBuildDetail(), m.ServerBuildOrderDetail(), nil)
	if !strings.Contains(d, "build order:   commit #100 on the trunk, committed 2026-09-10T05:53:59Z\n") {
		t.Errorf("server detail has no build order:\n%s", d)
	}
	// A server with no order (older than the field, or not stamped): every
	// differing runner is "≠", none a direction.
	m.SetBuildOrders(nil, orders)
	rows = m.table.Rows()
	for i, want := range []string{"3d35416e", "≠724502ad", "≠aaaa1111", "≠55555555", "≠99999999", "unreported"} {
		if got := rows[i+1][at]; got != want {
			t.Errorf("no server order, runner %d: Rev cell %q, want %q", i+1, got, want)
		}
	}
	if d := formatServerHostDetail(m.ServerReading(), m.ServerBuildDetail(), m.ServerBuildOrderDetail(), nil); !strings.Contains(d, "build order:   not reported") {
		t.Errorf("server detail with no order:\n%s", d)
	}
	// The bare form, with nothing to compare: both lines still print.
	if d := formatRunnerDetail(rs[1], nil); !strings.Contains(d, "build order:   not reported") || !strings.Contains(d, "vs server:     cannot be compared") {
		t.Errorf("detail with no orders:\n%s", d)
	}
}
