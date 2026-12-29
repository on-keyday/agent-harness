package tui

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func runnerInfoWithBuild(rev string, dirty bool) protocol.RunnerInfo {
	r := protocol.RunnerInfo{Id: protocol.RunnerID{Id: [16]byte{1}}, Link: protocol.RunnerLink_DialRecord, LinkRecord: 0x3fa9c012}
	r.SetHostname([]byte("cloud"))
	r.SetBuildReported(true)
	var b protocol.RunnerBuild
	b.SetRevision([]byte(rev))
	b.SetDirty(dirty)
	r.SetBuild(b)
	return r
}

// The Rev column joins at its measured width, its widest value (<8 hex>+dirty)
// uncut and Link's still whole, and rows always carry as many cells as columns
// across a resize through the threshold.
func TestRunnerTableRevColumnAtItsThreshold(t *testing.T) {
	m := NewRunners()
	m.SetRows([]protocol.RunnerInfo{runnerInfoWithBuild("0123456789abcdef0123456789abcdef01234567", true)})
	for _, w := range []int{260, revColumnMinWidth - 1, revColumnMinWidth, 60, revColumnMinWidth + 40, 200} {
		m.SetSize(w, 10)
		cols, rows := m.table.Columns(), m.table.Rows()
		if len(rows[0]) != len(cols) {
			t.Fatalf("w=%d: %d cells against %d columns", w, len(rows[0]), len(cols))
		}
		at, link := -1, -1
		for i, c := range cols {
			switch c.Title {
			case "Rev":
				at = i
			case "Link":
				link = i
			}
		}
		if want := w >= revColumnMinWidth; (at >= 0) != want {
			t.Fatalf("w=%d: Rev column present=%v, want %v", w, at >= 0, want)
		}
		if at < 0 {
			continue
		}
		if rows[0][at] != "01234567+dirty" {
			t.Errorf("w=%d: Rev cell %q", w, rows[0][at])
		}
		if cols[at].Width < len("01234567+dirty") {
			t.Errorf("w=%d: Rev column %d cells, the widest value needs %d", w, cols[at].Width, len("01234567+dirty"))
		}
		if link < 0 || cols[link].Width < len("dial:3fa9c012") {
			t.Errorf("w=%d: Link column starved by Rev: %+v", w, cols)
		}
		if cols[at+1].Title != "Roots" {
			t.Errorf("w=%d: Rev sits before %q, want Roots", w, cols[at+1].Title)
		}
	}
}

func TestRunnerDetailShowsBuild(t *testing.T) {
	d := formatRunnerDetail(runnerInfoWithBuild("0123456789abcdef0123456789abcdef01234567", false), nil)
	if !strings.Contains(d, "build:         0123456789abcdef0123456789abcdef01234567\n") {
		t.Errorf("detail:\n%s", d)
	}
	if d := formatRunnerDetail(protocol.RunnerInfo{}, nil); !strings.Contains(d, "build:         unreported") {
		t.Errorf("detail of a runner from before the field:\n%s", d)
	}
}
