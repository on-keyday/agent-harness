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
	m.SetServerBuild("0123abcd+dirty", "0123abcdef DIRTY (the revision does not describe this binary)")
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
