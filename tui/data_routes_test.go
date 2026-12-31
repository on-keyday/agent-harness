package tui

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A runner that refuses a route is marked where runners are listed, and the
// file picker takes a route it does not refuse.
func TestRunnerThatRefusesARoute(t *testing.T) {
	for _, tc := range []struct {
		p     protocol.DataRoutePolicy
		mark  string
		route protocol.DataPlaneRoute
	}{
		{protocol.DataRoutesAny, "", protocol.DataPlaneRoute_Splice},
		{protocol.DataRoutesNoDirect, "[no-direct] ", protocol.DataPlaneRoute_Splice},
		{protocol.DataRoutesNoSplice, "[no-splice] ", protocol.DataPlaneRoute_Forwarded},
	} {
		r := rootsRunnerInfo(true, true)
		r.SetRefuseDirect(tc.p.RefuseDirect)
		r.SetRefuseSplice(tc.p.RefuseSplice)
		if got := runnerRefusedRoutes(r); got != tc.mark {
			t.Errorf("%v: mark %q", tc.p, got)
		}
		if d := formatRunnerDetail(r, nil); !strings.Contains(d, tc.p.String()) || !strings.Contains(strings.Join(strings.Fields(d), " "), protocol.DataRoutesOutOfScope) {
			t.Errorf("%v: detail\n%s", tc.p, d)
		}
		// The popup cuts a line it has no room for.
		_, d, _ := strings.Cut(formatRunnerDetail(r, nil), "file/forward routes")
		d, _, _ = strings.Cut(d, "machine:")
		for _, l := range strings.Split(d, "\n") {
			if len(l) > 76 {
				t.Errorf("%v: a line of %d: %s", tc.p, len(l), l)
			}
		}
		a := New(Config{})
		a.runners.rowRunners = []protocol.RunnerInfo{r}
		task := protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{7}}, AssignedTo: r.Id}
		a.tasks.SetRows([]protocol.TaskInfo{task}, a.runners.rowRunners)
		if got := a.widgetFileRoute(FormatTaskID(task.Id)); got != tc.route {
			t.Errorf("%v: the picker takes %v, want %v", tc.p, got, tc.route)
		}
	}
}
