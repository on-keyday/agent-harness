package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func hostReading(load1 uint32, ageMs uint64) *protocol.HostStats {
	var hs protocol.HostStats
	hs.CpuCount = 4
	hs.SetLoadPresent(true)
	hs.SetLoad1Milli(load1)
	hs.SetLoad5Milli(0)
	hs.SetLoad15Milli(0)
	hs.SetMemPresent(true)
	hs.SetMemTotal(100)
	hs.SetMemAvailable(50)
	return &hs
}

func runnerWithHost(id byte, load1 uint32, ageMs uint64) protocol.RunnerInfo {
	r := protocol.RunnerInfo{Id: protocol.RunnerID{Id: [16]byte{id}}}
	r.SetHostname([]byte("h"))
	r.SetHostStatsPresent(true)
	r.SetHostStats(*hostReading(load1, ageMs))
	r.SetHostStatsAgeMs(ageMs)
	return r
}

// The machine column joins at hostColumnMinWidth, after Tasks, with every row
// (the server's included) one cell per column across the threshold.
func TestRunnerTableHostColumnAtItsThreshold(t *testing.T) {
	m := NewRunners()
	m.SetServer(cli.HostReading{Stats: hostReading(1000, 0), Age: time.Second})
	m.SetRows([]protocol.RunnerInfo{runnerWithHost(1, 9000, 0)})
	for _, w := range []int{200, hostColumnMinWidth - 1, hostColumnMinWidth, 60, idColumnMinWidth, keyColumnMinWidth, linkColumnMinWidth, revColumnMinWidth} {
		m.SetSize(w, 10)
		cols, rows := m.table.Columns(), m.table.Rows()
		for i, row := range rows {
			if len(row) != len(cols) {
				t.Fatalf("w=%d row %d: %d cells against %d columns", w, i, len(row), len(cols))
			}
		}
		at := -1
		for i, c := range cols {
			if c.Title == cli.HostCellTitle {
				at = i
			}
		}
		if want := w >= hostColumnMinWidth; (at >= 0) != want {
			t.Fatalf("w=%d: machine column present=%v, want %v", w, at >= 0, want)
		}
		if at < 0 {
			continue
		}
		if cols[at-1].Title != "Tasks" {
			t.Errorf("w=%d: machine column after %q, want Tasks", w, cols[at-1].Title)
		}
		if rows[1][at] != "9.00!/4 - 50% - -" {
			t.Errorf("w=%d: runner cell %q", w, rows[1][at])
		}
		if cols[at].Width < len("1.20/8 23/100% 87% 74% 64%") {
			t.Errorf("w=%d: machine column %d cells, the common value needs %d", w, cols[at].Width, len("1.20/8 23/100% 87% 74% 64%"))
		}
		if w == hostColumnMinWidth {
			for _, c := range cols {
				if c.Title == "ID" && c.Width < 6 {
					t.Errorf("at the threshold the machine column starves ID to %d cells", c.Width)
				}
			}
		}
	}
}

// The server's reading is the first row; selection and the detail popup step
// over it, and without a reading there is no server row at all.
func TestRunnerTableServerRow(t *testing.T) {
	m := NewRunners()
	m.SetSize(120, 10)
	m.SetRows([]protocol.RunnerInfo{runnerWithHost(1, 1000, 0), runnerWithHost(2, 1000, 0)})
	if n := len(m.table.Rows()); n != 2 || m.SelectedServer() {
		t.Fatalf("no server reading: %d rows, server selected %v", n, m.SelectedServer())
	}
	m.SetServer(cli.HostReading{Stats: hostReading(1000, 0)})
	rows := m.table.Rows()
	if len(rows) != 3 || rows[0][0] != "server" {
		t.Fatalf("server row: %v", rows)
	}
	m.table.SetCursor(0)
	if !m.SelectedServer() || m.SelectedRunner() != nil {
		t.Fatal("cursor on the server row selects a runner")
	}
	m.table.SetCursor(2)
	if r := m.SelectedRunner(); m.SelectedServer() || r == nil || r.Id.Id[0] != 2 {
		t.Fatalf("cursor on row 2 selects %+v", r)
	}
	d := formatServerHostDetail(m.ServerReading(), "", "", nil)
	if !strings.Contains(d, "machine:") || !strings.Contains(d, "load:") || !strings.Contains(d, "disk:          n/a") {
		t.Errorf("server detail:\n%s", d)
	}
}

// The runner detail carries the reading, stale said in words.
func TestRunnerDetailShowsMachine(t *testing.T) {
	d := formatRunnerDetail(runnerWithHost(1, 9000, 120_000), nil)
	for _, want := range []string{"machine:       read 2m0s ago -- STALE", "load:          9.00 0.00 0.00", "HIGH", "memory:        "} {
		if !strings.Contains(d, want) {
			t.Errorf("detail lacks %q:\n%s", want, d)
		}
	}
	r := runnerWithHost(1, 9000, 0)
	r.SetMachineKindPresent(true)
	r.SetMachineKind(protocol.MachineKind_Kvm)
	if d := formatRunnerDetail(r, nil); !strings.Contains(d, "vm:            yes, KVM") {
		t.Errorf("detail lacks the VM's kind:\n%s", d)
	}
	if d := formatRunnerDetail(protocol.RunnerInfo{}, nil); !strings.Contains(d, "machine:       unreported") {
		t.Errorf("no reading must say unreported:\n%s", d)
	}
}

// Readings publish no event, so the TUI refetches while the runners table is
// shown and the snapshot is a reading interval old -- and not otherwise.
func TestRunnerStatsRefreshTrigger(t *testing.T) {
	a := New(Config{})
	now := time.Now()
	a.snapshotAt = now.Add(-runnerStatsRefresh)
	a.focus = focusRunners
	if a.needsRunnerStatsRefresh(now) {
		t.Fatal("refresh with no client")
	}
	a.client = &cli.Client{}
	a.connected = true
	if !a.needsRunnerStatsRefresh(now) {
		t.Fatal("no refresh with the runners shown and an old snapshot")
	}
	if a.needsRunnerStatsRefresh(now.Add(-time.Second)) {
		t.Fatal("refresh before the interval")
	}
	a.focus, a.lastTable = focusTasks, focusTasks
	if a.needsRunnerStatsRefresh(now) {
		t.Fatal("refresh while the tasks table is shown")
	}
	a.focus, a.lastTable = focusRunners, focusRunners
	a.connected = false
	if a.needsRunnerStatsRefresh(now) {
		t.Fatal("refresh while disconnected")
	}
}
