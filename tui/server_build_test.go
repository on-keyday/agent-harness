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
	d := formatServerHostDetail(m.ServerReading(), m.ServerBuildDetail(), nil)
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
